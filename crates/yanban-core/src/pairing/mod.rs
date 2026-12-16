//! Shared, opt-in Yanban pairing. One active controller per installation, independent of Muse v1.
pub mod control;
pub mod mcp;
pub mod relay;
pub mod vault;
pub mod wss;
mod wire;
#[cfg(test)]
mod tests;
use crate::{
    crypto::{random_bytes, sha256},
    update::now_ms,
};
use base64::{engine::general_purpose::STANDARD, Engine};
use data_encoding::BASE32_NOPAD;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    future::Future,
    pin::Pin,
    sync::{Arc, Mutex},
    time::Duration,
};
use tokio::{
    net::{TcpListener, TcpStream},
    sync::{watch, Semaphore},
    time::{sleep, timeout},
};
use vault::Vault;
use wire::{tag, Channel};

pub type Result<T> = std::result::Result<T, String>;
type Tag = [u8; 16];
type Key = [u8; 32];
pub const LOCAL_PORT: u16 = 3472;
pub type Handler =
    Arc<dyn Fn(String, Value) -> Pin<Box<dyn Future<Output = Result<Value>> + Send>> + Send + Sync>;
const INVALID: &str = "配对码已失效或授权已撤销";
const TTL: u64 = 180_000;

#[derive(Clone, Serialize, Deserialize, PartialEq)]
struct Link {
    key: Key,
    relay: Option<String>,
    port: u16,
}
#[derive(Clone, Serialize, Deserialize)]
struct Binding {
    link: Link,
    assistant: String,
    since: u64,
}
#[derive(Clone)]
struct Invite {
    link: Link,
    expires: u64,
}
#[derive(Default)]
struct State {
    invite: Option<Invite>,
    binding: Option<Binding>,
    ready: Vec<Tag>,
    last_seen: Option<u64>,
    local: bool,
}
pub struct Host {
    state: Mutex<State>,
    vault: Box<dyn Vault>,
    port: u16,
    change: watch::Sender<()>,
    slots: Arc<Semaphore>,
    handler: Handler,
}

fn address(value: &str) -> Result<String> {
    let trimmed = value.trim();
    // 兼容 wss://host[:port]/path 中继地址。
    if trimmed.starts_with("wss://") {
        return Ok(wss::WssUrl::parse(trimmed)?.canonical());
    }
    let error = "中继地址应为 主机名:端口";
    let (host, p) = value.trim().rsplit_once(':').ok_or(error)?;
    let port = p.parse::<u16>().map_err(|_| error)?;
    if host.is_empty()
        || host.len() > 253
        || port == 0
        || !host.split('.').all(|s| {
            !s.is_empty()
                && s.len() <= 63
                && s.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'-')
        })
    {
        return Err(error.into());
    }
    Ok(format!("{host}:{port}"))
}
fn pretty(code: &str) -> String {
    code.as_bytes()
        .chunks(4)
        .map(|v| std::str::from_utf8(v).unwrap())
        .collect::<Vec<_>>()
        .join("-")
}
fn code_key(code: &str) -> Result<Key> {
    let c = code.replace(['-', ' '], "").to_ascii_uppercase();
    if c.len() != 24 || BASE32_NOPAD.decode(c.as_bytes()).is_err() {
        return Err("请提供完整的 24 位配对码或扫码内容".into());
    }
    Ok(sha256(format!("yanban/invite/v1/{c}").as_bytes()))
}
impl State {
    fn links(&self) -> impl Iterator<Item = &Link> {
        self.invite
            .iter()
            .filter(|x| x.expires > now_ms())
            .map(|x| &x.link)
            .chain(self.binding.iter().map(|x| &x.link))
    }
    fn revoke_expired(&mut self) {
        if self.invite.as_ref().is_some_and(|i| now_ms() >= i.expires) {
            self.invite = None;
        }
    }
}
impl Host {
    pub fn new(vault: Box<dyn Vault>, port: u16, handler: Handler) -> Result<Arc<Self>> {
        let binding: Option<Binding> = match vault.read()? {
            None => None,
            Some(b) => serde_json::from_slice(&b).map_err(|_| "配对记录损坏，请在本机重置配对")?,
        };
        Ok(Arc::new(Self {
            state: Mutex::new(State {
                binding,
                ..Default::default()
            }),
            vault,
            port,
            change: watch::channel(()).0,
            slots: Arc::new(Semaphore::new(24)),
            handler,
        }))
    }
    pub fn status(&self) -> Value {
        let mut s = self.state.lock().unwrap();
        s.revoke_expired();
        let online = |l: &Link| {
            if l.relay.is_some() {
                s.ready.contains(&tag(&l.key))
            } else {
                s.local
            }
        };
        json!({"schema_version":1,"local_port":self.port,"local_ready":s.local,"last_seen_ms":s.last_seen,
            "default_relay":std::env::var("YANBAN_RELAY").ok().and_then(|x|address(&x).ok()).or_else(||option_env!("YANBAN_DEFAULT_RELAY").and_then(|x|address(x).ok())),
            "pending":s.invite.as_ref().map(|x|json!({"expires_ms":x.expires,"ready":online(&x.link),"relay":x.link.relay})),
            "bound":s.binding.as_ref().map(|x|json!({"assistant":x.assistant,"since_ms":x.since,"relay":x.link.relay,"ready":online(&x.link)}))})
    }
    pub fn invite(&self, relay: Option<&str>) -> Result<Value> {
        let relay = relay.map(address).transpose()?;
        if relay.is_none() && !self.state.lock().unwrap().local {
            return Err("本机配对端口不可用，请检查端口占用".into());
        }
        let code = BASE32_NOPAD.encode(&random_bytes(15)?);
        let link = Link {
            key: code_key(&code)?,
            relay,
            port: self.port,
        };
        let expires = now_ms() + TTL;
        let uri = format!(
            "yanban://pair/v1?port={}{}#{}",
            self.port,
            link.relay
                .as_ref()
                .map(|a| format!("&relay={a}"))
                .unwrap_or_default(),
            code
        );
        let svg = qrcode::QrCode::new(uri.as_bytes())
            .map_err(|_| "二维码生成失败")?
            .render::<qrcode::render::svg::Color>()
            .min_dimensions(300, 300)
            .build();
        self.state.lock().unwrap().invite = Some(Invite { link, expires });
        self.change.send_replace(());
        Ok(
            json!({"code":pretty(&code),"qr":format!("data:image/svg+xml;base64,{}",STANDARD.encode(svg)),"expires_ms":expires}),
        )
    }
    fn save(&self, b: Option<&Binding>) -> Result<()> {
        self.vault
            .write(&serde_json::to_vec(&b).map_err(|_| "配对存储失败")?)
    }
    pub fn clear(&self, unbind: bool) -> Result<()> {
        let mut s = self.state.lock().unwrap();
        if unbind {
            self.save(None)?;
            s.binding = None;
            s.last_seen = None;
        }
        s.invite = None;
        self.change.send_replace(());
        Ok(())
    }
    fn confirm(&self, link: &Link, request: &Value) -> Result<Value> {
        let name = request["assistant"].as_str().unwrap_or_default().trim();
        if name.is_empty()
            || name.chars().count() > 48
            || name.chars().any(char::is_control)
            || request["confirm"] != true
        {
            return Err("请在助理侧确认全功能访问并提供助理名称".into());
        }
        let mut s = self.state.lock().unwrap();
        s.revoke_expired();
        if !s.invite.as_ref().is_some_and(|i| i.link == *link) {
            return Err(INVALID.into());
        }
        let mut paired = link.clone();
        getrandom::fill(&mut paired.key).map_err(|_| "系统随机数失败")?;
        let b = Binding {
            link: paired,
            assistant: name.into(),
            since: now_ms(),
        };
        self.save(Some(&b))?;
        let reply = json!({"key":b.link.key,"assistant":name,"since_ms":b.since});
        s.binding = Some(b);
        s.invite = None;
        s.last_seen = Some(now_ms());
        self.change.send_replace(());
        Ok(reply)
    }
    fn authorized(&self, l: &Link) -> bool {
        self.state
            .lock()
            .unwrap()
            .binding
            .as_ref()
            .is_some_and(|b| b.link == *l)
    }
    async fn handle(&self, l: &Link, req: Value) -> Result<Value> {
        let method = req["name"].as_str().ok_or("缺少工具名")?;
        let args = req["arguments"].clone();
        if !args.is_object() {
            return Err("工具参数无效".into());
        }
        if method == "pair" {
            return self.confirm(l, &args);
        }
        let mut changes = self.change.subscribe();
        {
            let mut s = self.state.lock().unwrap();
            if !s.binding.as_ref().is_some_and(|b| b.link == *l) {
                return Err(INVALID.into());
            }
            s.last_seen = Some(now_ms());
        }
        let work = (self.handler)(method.into(), args);
        tokio::pin!(work);
        loop {
            tokio::select! {biased;
                _=changes.changed()=>if !self.authorized(l){return Err(INVALID.into())},
                r=&mut work=>return if self.authorized(l){r}else{Err(INVALID.into())},
            }
        }
    }
    async fn serve(self: Arc<Self>, mut socket: TcpStream, remote: Option<Tag>) -> Result<()> {
        let _slot = self.slots.try_acquire().map_err(|_| "连接过多")?;
        let (mut wire, link, req) = timeout(Duration::from_secs(8), async {
            let id = if let Some(id) = remote {
                id
            } else {
                let (hosting, id) = relay::parse(&mut socket).await?;
                if hosting {
                    return Err(INVALID.to_owned());
                }
                id
            };
            let link = self
                .state
                .lock()
                .unwrap()
                .links()
                .find(|l| tag(&l.key) == id && l.relay.is_some() == remote.is_some())
                .cloned()
                .ok_or(INVALID)?;
            let mut wire = Channel::open(socket, &link.key, false).await?;
            let req = wire.receive().await?;
            Ok((wire, link, req))
        })
        .await
        .map_err(|_| INVALID)??;
        let result = timeout(Duration::from_secs(310), self.handle(&link, req))
            .await
            .unwrap_or_else(|_| Err("操作超时，请先查询状态".into()));
        let res = match result {
            Ok(v) => json!({"result":v}),
            Err(e) => json!({"error":e}),
        };
        timeout(Duration::from_secs(10), wire.send(&res))
            .await
            .map_err(|_| INVALID)?
    }
    async fn listen_relay(
        self: Arc<Self>,
        id: Tag,
        addr: String,
        mut changes: watch::Receiver<()>,
    ) {
        loop {
            let join = timeout(Duration::from_secs(6), relay::join(&addr, id, true));
            let Ok(Ok(mut s)) = (tokio::select! {_=changes.changed()=>break,r=join=>r}) else {
                tokio::select! {_=changes.changed()=>break,_=sleep(Duration::from_secs(2))=>continue}
            };
            self.state.lock().unwrap().ready.push(id);
            let matched = tokio::select! {_=changes.changed()=>None,r=timeout(Duration::from_secs(28),relay::matched(&mut s))=>Some(r)};
            self.state.lock().unwrap().ready.retain(|v| *v != id);
            match matched {
                None => break,
                Some(Ok(Ok(()))) => {
                    let host = self.clone();
                    tokio::spawn(async move {
                        let _ = host.serve(s, Some(id)).await;
                    });
                }
                _ => (),
            }
        }
    }
    pub async fn start(self: Arc<Self>) {
        if let Ok(listener) = TcpListener::bind(("127.0.0.1", self.port)).await {
            self.state.lock().unwrap().local = true;
            let host = self.clone();
            tokio::spawn(async move {
                while let Ok((socket, _)) = listener.accept().await {
                    let h = host.clone();
                    tokio::spawn(async move {
                        let _ = h.serve(socket, None).await;
                    });
                }
                host.state.lock().unwrap().local = false;
            });
        }
        let mut changes = self.change.subscribe();
        loop {
            changes.borrow_and_update();
            let expiry = {
                let mut s = self.state.lock().unwrap();
                s.revoke_expired();
                for l in s.links() {
                    if let Some(addr) = &l.relay {
                        tokio::spawn(self.clone().listen_relay(
                            tag(&l.key),
                            addr.clone(),
                            changes.clone(),
                        ));
                    }
                }
                s.invite.as_ref().map(|v| v.expires)
            };
            if let Some(ms) = expiry {
                tokio::select! {_=changes.changed()=>(),_=sleep(Duration::from_millis(ms.saturating_sub(now_ms())))=>{self.change.send_replace(());}}
            } else {
                let _ = changes.changed().await;
            }
        }
    }
}
