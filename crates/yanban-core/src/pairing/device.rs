//! Device pairing built on the same one-time code + Noise + relay protocol as
//! assistant pairing. The difference from [`super::Host`] is a durable SQLite
//! device registry with one long-term key per device, so multiple devices can be
//! listed and individually revoked.

use super::{qr_data_uri, relay, short_pair_code, wire::Channel, Handler, Result};
use crate::device::{DeviceRecord, DeviceStore};
use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Arc, Mutex,
};
use tokio::{
    net::{TcpListener, TcpStream},
    sync::{watch, Semaphore},
    time::{sleep, timeout, Duration},
};
use tokio::io::AsyncWriteExt;

const INVALID: &str = "设备凭据已撤销或无效";
const TTL: u64 = 180_000;
const MAX_ATTEMPTS: u32 = 5;

struct Invite {
    key: [u8; 32],
    relay: Option<String>,
    expires: u64,
    attempts: u32,
}

#[derive(Default)]
struct State {
    invite: Option<Invite>,
    ready: Vec<[u8; 16]>,
    local: bool,
}

pub struct DeviceHost {
    store: Arc<DeviceStore>,
    state: Mutex<State>,
    port: u16,
    change: watch::Sender<()>,
    slots: Arc<Semaphore>,
    handler: Handler,
    enabled: AtomicBool,
}

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}

fn unhex(value: &str) -> Result<Vec<u8>> {
    let value = value.trim();
    if value.len() % 2 != 0 {
        return Err("凭据格式无效".into());
    }
    let mut out = Vec::with_capacity(value.len() / 2);
    for index in (0..value.len()).step_by(2) {
        out.push(u8::from_str_radix(&value[index..index + 2], 16).map_err(|_| "凭据格式无效")?);
    }
    Ok(out)
}

fn device_code_key(code: &str) -> Result<[u8; 32]> {
    let normalized = code.replace(['-', ' '], "").to_ascii_uppercase();
    if normalized.len() != 6 || !normalized.bytes().all(|byte| byte.is_ascii_alphanumeric()) {
        return Err("设备配对码应为 6 位字母数字".into());
    }
    Ok(crate::crypto::sha256(format!("yanban/device/invite/v1/{normalized}").as_bytes()))
}

impl State {
    fn revoke_expired(&mut self) {
        if self.invite.as_ref().is_some_and(|invite| crate::task6::now_ms() >= invite.expires) {
            self.invite = None;
        }
    }
}

impl DeviceHost {
    pub fn new(store: Arc<DeviceStore>, port: u16, handler: Handler) -> Arc<Self> {
        Arc::new(Self {
            store,
            state: Mutex::new(State::default()),
            port,
            change: watch::channel(()).0,
            slots: Arc::new(Semaphore::new(32)),
            handler,
            enabled: AtomicBool::new(true),
        })
    }

    pub fn set_enabled(&self, enabled: bool) {
        self.enabled.store(enabled, Ordering::Relaxed);
        if !enabled {
            let mut state = self.state.lock().unwrap();
            state.invite = None;
        }
        self.change.send_replace(());
    }

    pub fn enabled(&self) -> bool {
        self.enabled.load(Ordering::Relaxed)
    }

    pub fn store(&self) -> &Arc<DeviceStore> {
        &self.store
    }

    pub fn status(&self) -> Value {
        let mut state = self.state.lock().unwrap();
        state.revoke_expired();
        let online = |invite: &Invite| invite.relay.is_some() && state.ready.contains(&super::wire::tag(&invite.key));
        json!({
            "enabled": self.enabled(),
            "local_port": self.port,
            "local_ready": state.local,
            "pending": state.invite.as_ref().map(|invite| json!({
                "expires_ms": invite.expires,
                "relay": invite.relay,
                "ready": online(invite)
            }))
        })
    }

    pub fn invite(&self, relay: Option<&str>) -> Result<Value> {
        if !self.enabled() {
            return Err("允许移动设备远程连接已关闭，无法生成配对码".into());
        }
        let relay = relay.map(super::address).transpose()?;
        if relay.is_none() && !self.state.lock().unwrap().local {
            return Err("本机设备配对端口不可用，请检查端口占用".into());
        }
        let code = short_pair_code(6)?;
        let key = device_code_key(&code)?;
        let expires = crate::task6::now_ms() + TTL;
        let qr_content = format!("YANBAN:{code}");
        let qr = qr_data_uri(&qr_content)?;
        self.state.lock().unwrap().invite = Some(Invite { key, relay, expires, attempts: 0 });
        self.change.send_replace(());
        Ok(json!({"code": code, "qr": qr, "qr_content": qr_content, "expires_ms": expires}))
    }

    pub fn revoke(&self, id: &str) -> Result<bool> {
        let changed = self.store.revoke(id)?;
        self.change.send_replace(());
        Ok(changed)
    }

    pub fn list(&self) -> Result<Vec<DeviceRecord>> {
        self.store.list()
    }

    fn confirm(&self, tag: &[u8; 16], request: &Value) -> Result<Value> {
        if !self.enabled() {
            return Err("允许移动设备远程连接已关闭，新设备配对被拒绝".into());
        }
        let name = request["name"].as_str().unwrap_or_default().trim();
        let kind = request["kind"].as_str().unwrap_or("phone").trim();
        let platform = request["platform"].as_str().unwrap_or_default().trim();
        if name.is_empty() {
            return Err("请在设备侧提供设备名称".into());
        }
        if request["confirm"] != true {
            return Err("请在设备侧确认配对请求".into());
        }
        let mut state = self.state.lock().unwrap();
        state.revoke_expired();
        let Some(invite) = state.invite.as_ref() else {
            return Err(INVALID.into());
        };
        if super::wire::tag(&invite.key) != *tag {
            return Err(INVALID.into());
        }
        if invite.attempts >= MAX_ATTEMPTS {
            state.invite = None;
            return Err("配对尝试次数过多，请重新生成配对码".into());
        }
        let mut key = [0u8; 32];
        getrandom::fill(&mut key).map_err(|_| "系统随机数失败")?;
        let tag_hex = hex(&super::wire::tag(&key));
        let relay = invite.relay.clone().unwrap_or_default();
        let record = self.store.add(name, kind, platform, &relay, &tag_hex, &key)?;
        state.invite = None;
        state.ready.clear();
        self.change.send_replace(());
        Ok(json!({"paired": true, "device": record, "key": hex(&key)}))
    }

    async fn handle(&self, tag: &[u8; 16], request: Value) -> Result<Value> {
        let method = request["name"].as_str().ok_or("缺少设备操作名")?;
        let args = request["arguments"].clone();
        if method == "pair" {
            return self.confirm(tag, &args);
        }
        let Some((device, _key)) = self.store.find_by_tag(&hex(tag))? else {
            return Err(INVALID.into());
        };
        let mut changes = self.change.subscribe();
        let work = (self.handler)(method.into(), args, None);
        tokio::pin!(work);
        loop {
            tokio::select! {biased;
                _=changes.changed()=>{
                    if self.store.is_revoked(&device.id)? { return Err(INVALID.into()); }
                },
                result=&mut work=>{
                    let result = result?;
                    if self.store.is_revoked(&device.id)? { return Err(INVALID.into()); }
                    self.store.touch(&hex(tag))?;
                    return Ok(result);
                },
            }
        }
    }

    async fn serve(self: Arc<Self>, mut socket: TcpStream, remote: Option<[u8; 16]>) -> Result<()> {
        let _slot = self.slots.try_acquire().map_err(|_| "连接过多")?;
        let (mut wire, tag, request) = timeout(Duration::from_secs(8), async {
            let tag = if let Some(tag) = remote {
                tag
            } else {
                let (hosting, tag) = relay::parse(&mut socket).await?;
                if hosting {
                    return Err(INVALID.to_owned());
                }
                tag
            };
            let key = {
                let state = self.state.lock().unwrap();
                match state.invite.as_ref().filter(|invite| super::wire::tag(&invite.key) == tag) {
                    Some(invite) => invite.key,
                    None => self.store.find_by_tag(&hex(&tag))?.map(|(_, key)| key).ok_or(INVALID)?,
                }
            };
            let mut wire = Channel::open(socket, &key, false).await?;
            let request = wire.receive().await?;
            Ok::<_, String>((wire, tag, request))
        })
        .await
        .map_err(|_| INVALID)??;
        let result = timeout(Duration::from_secs(310), self.handle(&tag, request))
            .await
            .unwrap_or_else(|_| Err("操作超时，请先查询状态".into()));
        let reply = match result {
            Ok(value) => json!({"result": value}),
            Err(error) => json!({"error": error}),
        };
        timeout(Duration::from_secs(10), wire.send(&reply))
            .await
            .map_err(|_| INVALID)?
    }

    async fn listen_relay(self: Arc<Self>, tag: [u8; 16], address: String, mut changes: watch::Receiver<()>) {
        loop {
            let join = timeout(Duration::from_secs(6), relay::join(&address, tag, true));
            let Ok(Ok(mut socket)) = (tokio::select! {_=changes.changed()=>break,r=join=>r}) else {
                tokio::select! {_=changes.changed()=>break,_=sleep(Duration::from_secs(2))=>continue}
            };
            self.state.lock().unwrap().ready.push(tag);
            let matched = tokio::select! {_=changes.changed()=>None,r=timeout(Duration::from_secs(28),relay::matched(&mut socket))=>Some(r)};
            self.state.lock().unwrap().ready.retain(|value| *value != tag);
            match matched {
                None => break,
                Some(Ok(Ok(()))) => {
                    let host = self.clone();
                    tokio::spawn(async move { let _ = host.serve(socket, Some(tag)).await; });
                }
                _ => {}
            }
        }
    }

    pub async fn start(self: Arc<Self>) {
        if let Ok(listener) = TcpListener::bind(("127.0.0.1", self.port)).await {
            self.state.lock().unwrap().local = true;
            let host = self.clone();
            tokio::spawn(async move {
                while let Ok((socket, _)) = listener.accept().await {
                    let host = host.clone();
                    tokio::spawn(async move { let _ = host.serve(socket, None).await; });
                }
                host.state.lock().unwrap().local = false;
            });
        }
        let mut changes = self.change.subscribe();
        loop {
            changes.borrow_and_update();
            let expiry = {
                let mut state = self.state.lock().unwrap();
                state.revoke_expired();
                if let Some(invite) = &state.invite {
                    if let Some(address) = &invite.relay {
                        tokio::spawn(self.clone().listen_relay(
                            super::wire::tag(&invite.key),
                            address.clone(),
                            changes.clone(),
                        ));
                    }
                }
                for device in self.store.list().unwrap_or_default() {
                    if device.relay.is_empty() { continue; }
                    if let Some(tag) = self.store.tag_for_record(&device.id).ok().flatten() {
                        if let Ok(bytes) = unhex(&tag) {
                            if bytes.len() == 16 {
                                let mut tag_bytes = [0u8; 16];
                                tag_bytes.copy_from_slice(&bytes);
                                tokio::spawn(self.clone().listen_relay(tag_bytes, device.relay.clone(), changes.clone()));
                            }
                        }
                    }
                }
                state.invite.as_ref().map(|invite| invite.expires)
            };
            if let Some(expires) = expiry {
                tokio::select! {_=changes.changed()=>(),_=sleep(Duration::from_millis(expires.saturating_sub(crate::task6::now_ms())))=>{self.change.send_replace(());}}
            } else {
                let _ = changes.changed().await;
            }
        }
    }
}

/// Pair over the loopback device port using the real pairing code, Noise channel
/// and protocol envelope. Returns the same reply the host produced (including the
/// long-term key) so a test client can make follow-up calls.
pub async fn pair_local(port: u16, code: &str, name: &str, kind: &str, platform: &str) -> Result<Value> {
    let key = device_code_key(code)?;
    let mut socket = TcpStream::connect(("127.0.0.1", port))
        .await
        .map_err(|_| "无法连接本机设备配对端口")?;
    relay::header(&mut socket, false, super::wire::tag(&key)).await?;
    socket.flush().await.ok();
    let mut channel = Channel::open(socket, &key, true).await?;
    channel
        .send(&json!({"name":"pair","arguments":{"name":name,"kind":kind,"platform":platform,"confirm":true}}))
        .await?;
    let reply = channel.receive().await?;
    if let Some(error) = reply["error"].as_str() {
        return Err(error.into());
    }
    Ok(reply["result"].clone())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_db() -> std::path::PathBuf {
        let stamp = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos();
        std::env::temp_dir().join(format!("yanban-device-host-{stamp}.db"))
    }

    #[tokio::test]
    async fn device_pair_call_and_revoke_loopback() {
        let port_probe = std::net::TcpListener::bind(("127.0.0.1", 0)).unwrap();
        let port = port_probe.local_addr().unwrap().port();
        drop(port_probe);
        let store = Arc::new(DeviceStore::open(temp_db()).unwrap());
        let handler: Handler = Arc::new(|_, args, _| Box::pin(async move { Ok(json!({"echo": args})) }));
        let host = DeviceHost::new(store.clone(), port, handler);
        let task = tokio::spawn(host.clone().start());
        for _ in 0..40 {
            if host.status()["local_ready"].as_bool() == Some(true) { break; }
            sleep(Duration::from_millis(50)).await;
        }
        let invite = host.invite(None).unwrap();
        let code = invite["code"].as_str().unwrap();
        let paired = pair_local(port, code, "Pixel 9", "phone", "Android 15").await.unwrap();
        let key = paired["key"].as_str().unwrap();
        let id = paired["device"]["id"].as_str().unwrap();
        let reply = call_local(port, key, "device_status", json!({})).await.unwrap();
        assert_eq!(reply["echo"]["x"], Value::Null);
        assert!(host.revoke(id).unwrap());
        let denied = call_local(port, key, "device_status", json!({})).await.unwrap_err();
        assert!(denied.contains("撤销") || denied.contains("无效"), "{denied}");
        assert!(host.list().unwrap().is_empty());
        task.abort();
    }
}

pub async fn call_local(port: u16, key_hex: &str, method: &str, arguments: Value) -> Result<Value> {
    let bytes = unhex(key_hex)?;
    if bytes.len() != 32 {
        return Err("设备长期凭据长度无效".into());
    }
    let mut key = [0u8; 32];
    key.copy_from_slice(&bytes);
    let mut socket = TcpStream::connect(("127.0.0.1", port))
        .await
        .map_err(|_| "无法连接本机设备端口")?;
    relay::header(&mut socket, false, super::wire::tag(&key)).await?;
    socket.flush().await.ok();
    let mut channel = Channel::open(socket, &key, true).await?;
    channel.send(&json!({"name":method,"arguments":arguments})).await?;
    let reply = channel.receive().await?;
    if let Some(error) = reply["error"].as_str() {
        return Err(error.into());
    }
    Ok(reply["result"].clone())
}

/// Same protocol but through the pairing relay, proving the remote-device path
/// shares the existing relay rather than inventing a second transport.
pub async fn pair_relay(relay_address: &str, code: &str, name: &str, kind: &str, platform: &str) -> Result<Value> {
    let key = device_code_key(code)?;
    let socket = relay::join(relay_address, super::wire::tag(&key), false).await?;
    let mut channel = Channel::open(socket, &key, true).await?;
    channel
        .send(&json!({"name":"pair","arguments":{"name":name,"kind":kind,"platform":platform,"confirm":true}}))
        .await?;
    let reply = channel.receive().await?;
    if let Some(error) = reply["error"].as_str() {
        return Err(error.into());
    }
    Ok(reply["result"].clone())
}

pub async fn call_relay(relay_address: &str, key_hex: &str, method: &str, arguments: Value) -> Result<Value> {
    let bytes = unhex(key_hex)?;
    if bytes.len() != 32 {
        return Err("设备长期凭据长度无效".into());
    }
    let mut key = [0u8; 32];
    key.copy_from_slice(&bytes);
    let socket = relay::join(relay_address, super::wire::tag(&key), false).await?;
    let mut channel = Channel::open(socket, &key, true).await?;
    channel.send(&json!({"name":method,"arguments":arguments})).await?;
    let reply = channel.receive().await?;
    if let Some(error) = reply["error"].as_str() {
        return Err(error.into());
    }
    Ok(reply["result"].clone())
}
