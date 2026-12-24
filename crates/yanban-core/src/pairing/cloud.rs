//! CloudBase HTTP mailbox relay. Both peers actively poll the same HTTPS endpoint;
//! every byte carried in a frame is Noise ciphertext produced by `wire::Channel`.
use super::wire::Channel;
use super::{Result, Tag};
use base64::{engine::general_purpose::STANDARD, Engine};
use serde_json::{json, Value};
use std::io;
use std::pin::Pin;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, OnceLock};
use std::task::{Context, Poll};
use std::time::Duration;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, DuplexStream, ReadBuf};
use tokio::sync::Notify;
use tokio::task::JoinHandle;

/// 默认云端信箱中继地址（CloudBase HTTP 触发器）。
pub const DEFAULT_RELAY: &str = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth";
const CHUNK: usize = 24 * 1024;
const POLL_INTERVAL: Duration = Duration::from_millis(140);

pub fn is_cloud(address: &str) -> bool {
    address.starts_with("https://")
}

pub fn box_id(tag: &Tag) -> String {
    tag.iter().map(|b| format!("{b:02x}")).collect()
}

fn client() -> Result<reqwest::Client> {
    static CLIENT: OnceLock<reqwest::Client> = OnceLock::new();
    if let Some(c) = CLIENT.get() {
        return Ok(c.clone());
    }
    let built = reqwest::Client::builder()
        .timeout(Duration::from_secs(15))
        .build()
        .map_err(|_| "云端中继客户端初始化失败".to_string())?;
    let _ = CLIENT.set(built.clone());
    Ok(built)
}

async fn call(address: &str, body: Value) -> Result<Value> {
    let response = client()?
        .post(address)
        .json(&body)
        .send()
        .await
        .map_err(|e| format!("中继不可达：云端中继连接失败（{}）", e.without_url()))?;
    let status = response.status();
    let value: Value = response.json().await.map_err(|_| "中继不可达：云端中继返回格式无效")?;
    if !status.is_success() || value["ok"].as_bool() == Some(false) {
        let message = value["error"]["message"]
            .as_str()
            .or_else(|| value["message"].as_str())
            .unwrap_or("云端中继拒绝了本次请求");
        return Err(format!("云端中继失败：{message}"));
    }
    Ok(value["data"].clone())
}

#[derive(Clone, Debug)]
pub struct Frame {
    pub id: String,
    pub data: String,
    pub sid: String,
    pub seq: u64,
}

fn parse_frames(data: &Value) -> Vec<Frame> {
    let mut frames: Vec<Frame> = data["frames"]
        .as_array()
        .map(|items| {
            items
                .iter()
                .filter_map(|item| {
                    Some(Frame {
                        id: item["id"].as_str()?.to_string(),
                        data: item["data"].as_str()?.to_string(),
                        sid: item["sid"].as_str().unwrap_or("").to_string(),
                        seq: item["seq"].as_u64().unwrap_or(0),
                    })
                })
                .collect()
        })
        .unwrap_or_default();
    frames.sort_by_key(|f| (f.sid.clone(), f.seq));
    frames
}

pub async fn claim(address: &str, box_hex: &str, side: &str) -> Result<bool> {
    let data = call(
        address,
        json!({"action": "relay_claim", "box": box_hex, "side": side}),
    )
    .await?;
    Ok(data["peer_online"].as_bool().unwrap_or(false))
}

pub async fn ping(address: &str, box_hex: &str, side: &str) -> Result<bool> {
    let data = call(
        address,
        json!({"action": "relay_ping", "box": box_hex, "side": side}),
    )
    .await?;
    Ok(data["peer_online"].as_bool().unwrap_or(false))
}

pub async fn poll(address: &str, box_hex: &str, side: &str) -> Result<Vec<Frame>> {
    let data = call(
        address,
        json!({"action": "relay_poll", "box": box_hex, "side": side}),
    )
    .await?;
    Ok(parse_frames(&data))
}

pub async fn ack(address: &str, box_hex: &str, ids: &[String]) -> Result<()> {
    if ids.is_empty() {
        return Ok(());
    }
    call(
        address,
        json!({"action": "relay_ack", "box": box_hex, "ids": ids}),
    )
    .await?;
    Ok(())
}

pub async fn put(address: &str, box_hex: &str, side: &str, sid: &str, seq: u64, chunk: &[u8]) -> Result<()> {
    call(
        address,
        json!({
            "action": "relay_put",
            "box": box_hex,
            "from": side,
            "sid": sid,
            "seq": seq,
            "data": STANDARD.encode(chunk),
        }),
    )
    .await?;
    Ok(())
}

fn route_body(action: &str, route_hash: &str, box_hex: &str) -> Value {
    json!({"action": action, "route_hash": route_hash, "box": box_hex})
}

pub async fn route_register(
    address: &str,
    route_hash: &str,
    box_hex: &str,
    expires: u64,
    bound: bool,
    assistant: &str,
) -> Result<()> {
    let mut body = route_body("mcp_route_register", route_hash, box_hex);
    body["bound"] = json!(bound);
    if bound {
        body["assistant"] = json!(assistant);
    } else {
        body["expires"] = json!(expires);
    }
    call(address, body).await?;
    Ok(())
}

pub async fn route_bind(address: &str, route_hash: &str, box_hex: &str, assistant: &str) -> Result<()> {
    let mut body = route_body("mcp_route_bind", route_hash, box_hex);
    body["assistant"] = json!(assistant);
    call(address, body).await?;
    Ok(())
}

pub async fn route_revoke(address: &str, route_hash: &str, box_hex: &str) -> Result<()> {
    call(address, route_body("mcp_route_revoke", route_hash, box_hex))
        .await?;
    Ok(())
}

pub struct CloudStream {
    rx: DuplexStream,
    written: Arc<AtomicU64>,
    flushed: Arc<AtomicU64>,
    notify: Arc<Notify>,
    tasks: Vec<JoinHandle<()>>,
}

impl CloudStream {
    /// Wait until every byte handed to the Noise channel has been stored in the
    /// cloud mailbox (used before dropping the host-side response stream).
    pub async fn flush_cloud(&self, limit: Duration) -> Result<()> {
        let target = self.written.load(Ordering::SeqCst);
        if self.flushed.load(Ordering::SeqCst) >= target {
            return Ok(());
        }
        let deadline = tokio::time::Instant::now() + limit;
        loop {
            let notified = self.notify.notified();
            if self.flushed.load(Ordering::SeqCst) >= target {
                return Ok(());
            }
            if tokio::time::timeout_at(deadline, notified).await.is_err() {
                return Err("云端中继发送超时".into());
            }
        }
    }
}

impl Drop for CloudStream {
    fn drop(&mut self) {
        for task in self.tasks.drain(..) {
            task.abort();
        }
    }
}

impl AsyncRead for CloudStream {
    fn poll_read(mut self: Pin<&mut Self>, cx: &mut Context<'_>, buf: &mut ReadBuf<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.rx).poll_read(cx, buf)
    }
}

impl AsyncWrite for CloudStream {
    fn poll_write(mut self: Pin<&mut Self>, cx: &mut Context<'_>, buf: &[u8]) -> Poll<io::Result<usize>> {
        match Pin::new(&mut self.rx).poll_write(cx, buf) {
            Poll::Ready(Ok(n)) => {
                if n > 0 {
                    self.written.fetch_add(n as u64, Ordering::SeqCst);
                }
                Poll::Ready(Ok(n))
            }
            other => other,
        }
    }
    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.rx).poll_flush(cx)
    }
    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.rx).poll_shutdown(cx)
    }
}

/// Build a duplex-backed stream that relays bytes through the cloud mailbox.
/// `initial` contains frames already fetched and acknowledged by the caller.
pub fn stream(address: &str, box_hex: &str, side: &str, sid: &str, initial: Vec<Frame>) -> CloudStream {
    let (rx, pump) = tokio::io::duplex(512 * 1024);
    let (mut pump_r, mut pump_w) = tokio::io::split(pump);
    let written = Arc::new(AtomicU64::new(0));
    let flushed = Arc::new(AtomicU64::new(0));
    let notify = Arc::new(Notify::new());

    let address_out = address.to_string();
    let box_out = box_hex.to_string();
    let side_out = side.to_string();
    let sid_out = sid.to_string();
    let flushed_out = flushed.clone();
    let notify_out = notify.clone();
    let outbound = tokio::spawn(async move {
        let mut seq = 0u64;
        let mut buf = vec![0u8; CHUNK];
        loop {
            let n = match pump_r.read(&mut buf).await {
                Ok(0) | Err(_) => break,
                Ok(n) => n,
            };
            seq += 1;
            if put(&address_out, &box_out, &side_out, &sid_out, seq, &buf[..n]).await.is_err() {
                // Retry once on transient network failures, then give up.
                tokio::time::sleep(Duration::from_millis(120)).await;
                seq += 1;
                if put(&address_out, &box_out, &side_out, &sid_out, seq, &buf[..n]).await.is_err() {
                    break;
                }
            }
            flushed_out.fetch_add(n as u64, Ordering::SeqCst);
            notify_out.notify_one();
        }
    });

    let address_in = address.to_string();
    let box_in = box_hex.to_string();
    let side_in = side.to_string();
    let sid_in = sid.to_string();
    let inbound = tokio::spawn(async move {
        for frame in initial {
            if frame.sid != sid_in {
                continue;
            }
            if let Ok(bytes) = STANDARD.decode(frame.data.as_bytes()) {
                if pump_w.write_all(&bytes).await.is_err() {
                    return;
                }
            }
        }
        loop {
            match poll(&address_in, &box_in, &side_in).await {
                Ok(frames) => {
                    let mut ids = Vec::new();
                    let mut failed = false;
                    for frame in frames.into_iter().filter(|f| f.sid == sid_in) {
                        if let Ok(bytes) = STANDARD.decode(frame.data.as_bytes()) {
                            if pump_w.write_all(&bytes).await.is_err() {
                                failed = true;
                                break;
                            }
                            ids.push(frame.id);
                        } else {
                            ids.push(frame.id);
                        }
                    }
                    if !ids.is_empty() {
                        let _ = ack(&address_in, &box_in, &ids).await;
                    }
                    if failed {
                        return;
                    }
                    tokio::time::sleep(POLL_INTERVAL).await;
                }
                Err(_) => {
                    tokio::time::sleep(Duration::from_millis(300)).await;
                }
            }
        }
    });

    CloudStream {
        rx,
        written,
        flushed,
        notify,
        tasks: vec![outbound, inbound],
    }
}

/// Client side: confirm the host is online through its mailbox presence, then
/// open one fresh Noise channel over the mailbox.
pub async fn connect(address: &str, tag: &Tag, key: &[u8; 32]) -> Result<Channel<CloudStream>> {
    let box_hex = box_id(tag);
    // Clear stale response frames from any previous interrupted session.
    if let Ok(frames) = poll(address, &box_hex, "c").await {
        let ids: Vec<String> = frames.into_iter().map(|f| f.id).collect();
        let _ = ack(address, &box_hex, &ids).await;
    }
    let mut online = false;
    for attempt in 0..10 {
        match claim(address, &box_hex, "c").await {
            Ok(peer) => {
                if peer {
                    online = true;
                    break;
                }
            }
            Err(error) if error.starts_with("中继不可达") => return Err(error),
            Err(_) => {}
        }
        if attempt < 9 {
            tokio::time::sleep(Duration::from_millis(320)).await;
        }
    }
    if !online {
        return Err("中继已连接，但对端不在线".into());
    }
    let sid = crate::crypto::random_hex(8)?;
    let stream = stream(address, &box_hex, "c", &sid, Vec::new());
    Channel::open(stream, key, true).await
}
