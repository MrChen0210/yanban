//! Loopback-only WebSocket bridge for the packaged browser extension. A row is
//! only reported as installed/connected after a real extension heartbeat with a
//! valid pairing token arrives; the status falls back after the heartbeat stops.

use crate::pairing::vault::{FileVault, Vault};
use crate::ws::{read_http_request, respond_http, WsStream};
use serde::Serialize;
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tokio::net::TcpListener;

pub const HEARTBEAT_TIMEOUT_MS: u64 = 8_000;
pub const EXTENSION_DIR_NAME: &str = "yanban-browser-bridge";
const CONFIG_FILE: &str = "browser-bridge-v1/bridge.bin";
const MANIFEST: &str = include_str!("../../../extensions/yanban-browser-bridge/manifest.json");
const BACKGROUND: &str = include_str!("../../../extensions/yanban-browser-bridge/background.js");
const README: &str = include_str!("../../../extensions/yanban-browser-bridge/README.md");

pub type Notifier = Arc<dyn Fn(Value) + Send + Sync>;

#[derive(Clone, Serialize)]
pub struct ExtensionClient {
    pub browser: String,
    pub version: String,
    pub tab_title: String,
    pub last_seen_ms: u64,
}

struct LiveClient {
    view: ExtensionClient,
    connection: String,
}

struct State {
    port: u16,
    token: String,
    clients: BTreeMap<String, LiveClient>,
}

pub struct ExtensionBridge {
    state: Arc<Mutex<State>>,
    data_dir: PathBuf,
    notifier: Option<Notifier>,
    generation: Arc<AtomicU64>,
    listener: Mutex<Option<std::thread::JoinHandle<()>>>,
    started_at_ms: u64,
}

fn free_port() -> Result<u16, String> {
    let listener = std::net::TcpListener::bind(("127.0.0.1", 0)).map_err(|_| "无法分配本地扩展桥端口")?;
    listener.local_addr().map(|address| address.port()).map_err(|_| "无法读取扩展桥端口".to_string())
}

fn load_config(data_dir: &Path) -> Result<(u16, String), String> {
    std::fs::create_dir_all(data_dir.join("browser-bridge-v1")).map_err(|_| "无法创建扩展桥目录")?;
    let vault = FileVault(data_dir.join(CONFIG_FILE));
    if let Some(bytes) = vault.read()? {
        if let Ok(value) = serde_json::from_slice::<Value>(&bytes) {
            if let (Some(port), Some(token)) = (value["port"].as_u64(), value["token"].as_str()) {
                if (1024..=65535).contains(&port) && token.len() == 64 {
                    return Ok((port as u16, token.to_string()));
                }
            }
        }
    }
    let token = crate::crypto::random_hex(32)?;
    let port = free_port()?;
    let value = json!({"port": port, "token": token});
    vault.write(serde_json::to_vec(&value).map_err(|_| "扩展桥配置编码失败")?.as_slice())?;
    Ok((port, token))
}

fn save_config(data_dir: &Path, port: u16, token: &str) -> Result<(), String> {
    let vault = FileVault(data_dir.join(CONFIG_FILE));
    vault.write(serde_json::to_vec(&json!({"port":port,"token":token})).map_err(|_| "扩展桥配置编码失败")?.as_slice())
}

fn normalize_browser(value: &str) -> Option<&'static str> {
    let lower = value.to_ascii_lowercase();
    if lower.contains("edg") || lower.contains("edge") {
        Some("edge")
    } else if lower.contains("qq") {
        Some("qq")
    } else if lower.contains("chrome") || lower.contains("chromium") || lower.contains("google") {
        Some("chrome")
    } else {
        None
    }
}

fn display_name(browser: &str) -> &'static str {
    match browser {
        "edge" => "Edge",
        "qq" => "QQ",
        _ => "Chrome",
    }
}

impl ExtensionBridge {
    pub fn start(data_dir: PathBuf, notifier: Option<Notifier>) -> Result<Arc<Self>, String> {
        let (mut port, token) = load_config(&data_dir)?;
        let listener = match std::net::TcpListener::bind(("127.0.0.1", port)) {
            Ok(listener) => listener,
            Err(_) => {
                port = free_port()?;
                save_config(&data_dir, port, &token)?;
                std::net::TcpListener::bind(("127.0.0.1", port)).map_err(|_| "无法监听扩展桥端口")?
            }
        };
        listener.set_nonblocking(true).map_err(|_| "无法配置扩展桥监听")?;
        let state = Arc::new(Mutex::new(State { port, token, clients: BTreeMap::new() }));
        let bridge = Arc::new(Self {
            state,
            data_dir,
            notifier,
            generation: Arc::new(AtomicU64::new(0)),
            listener: Mutex::new(None),
            started_at_ms: crate::task6::now_ms(),
        });
        bridge.refresh_installed_config();
        bridge.spawn_listener(listener)?;
        bridge.log(&format!("bridge started on 127.0.0.1:{port}"));
        let reaper = bridge.clone();
        tauri_spawn(async move {
            loop {
                tokio::time::sleep(Duration::from_secs(2)).await;
                reaper.reap();
            }
        });
        Ok(bridge)
    }

    fn spawn_listener(self: &Arc<Self>, listener: std::net::TcpListener) -> Result<(), String> {
        let host = self.clone();
        let generation = self.generation.load(Ordering::SeqCst);
        let handle = std::thread::Builder::new()
            .name("yanban-browser-bridge".into())
            .spawn(move || {
                let Ok(runtime) = tokio::runtime::Builder::new_current_thread().enable_all().build() else { return; };
                runtime.block_on(async move {
                    let Ok(listener) = TcpListener::from_std(listener) else { return; };
                    loop {
                        if host.generation.load(Ordering::SeqCst) != generation {
                            break;
                        }
                        match tokio::time::timeout(Duration::from_millis(250), listener.accept()).await {
                            Ok(Ok((stream, _))) => {
                                let task_host = host.clone();
                                tauri_spawn(async move { let _ = task_host.serve(stream).await; });
                            }
                            Ok(Err(_)) => tokio::time::sleep(Duration::from_millis(100)).await,
                            Err(_) => {}
                        }
                    }
                });
            })
            .map_err(|_| "无法启动扩展桥监听线程")?;
        if let Ok(mut slot) = self.listener.lock() {
            if let Some(previous) = slot.replace(handle) {
                let _ = previous.join();
            }
        }
        Ok(())
    }

    pub fn log_path(&self) -> PathBuf {
        self.data_dir.join("bridge.log")
    }

    fn log(&self, message: &str) {
        let _ = std::fs::create_dir_all(&self.data_dir);
        if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(self.log_path()) {
            let _ = writeln!(file, "{} {message}", crate::task6::now_ms());
        }
    }

    pub fn restart(self: &Arc<Self>) -> Result<Value, String> {
        self.log("restart requested");
        self.generation.fetch_add(1, Ordering::SeqCst);
        if let Some(handle) = self.listener.lock().ok().and_then(|mut slot| slot.take()) {
            let _ = handle.join();
        }
        if let Ok(mut state) = self.state.lock() {
            state.clients.clear();
        }
        let (mut port, token) = {
            let state = self.state.lock().map_err(|_| "扩展桥状态不可用")?;
            (state.port, state.token.clone())
        };
        let listener = match std::net::TcpListener::bind(("127.0.0.1", port)) {
            Ok(listener) => listener,
            Err(_) => {
                port = free_port()?;
                save_config(&self.data_dir, port, &token)?;
                if let Ok(mut state) = self.state.lock() {
                    state.port = port;
                }
                std::net::TcpListener::bind(("127.0.0.1", port)).map_err(|_| "无法重新监听扩展桥端口")?
            }
        };
        listener.set_nonblocking(true).map_err(|_| "无法配置扩展桥监听")?;
        self.refresh_installed_config();
        self.spawn_listener(listener)?;
        self.log(&format!("bridge restarted on 127.0.0.1:{port}"));
        self.notify();
        Ok(self.status_json())
    }

    pub fn install_dir(&self) -> PathBuf {
        self.data_dir.join("extensions").join(EXTENSION_DIR_NAME)
    }

    fn refresh_installed_config(&self) {
        let Ok(state) = self.state.lock() else { return; };
        let dir = self.data_dir.join("extensions").join(EXTENSION_DIR_NAME);
        if dir.exists() {
            let _ = std::fs::write(dir.join("config.js"), config_script(state.port, &state.token));
        }
    }

    fn reap(&self) {
        let mut changed = false;
        if let Ok(mut state) = self.state.lock() {
            let now = crate::task6::now_ms();
            let before = state.clients.len();
            state
                .clients
                .retain(|_, client| now.saturating_sub(client.view.last_seen_ms) <= HEARTBEAT_TIMEOUT_MS);
            changed = state.clients.len() != before;
        }
        if changed {
            self.notify();
        }
    }

    fn notify(&self) {
        if let Some(notifier) = &self.notifier {
            notifier(self.status_json());
        }
    }

    pub fn status_json(&self) -> Value {
        let state = match self.state.lock() {
            Ok(state) => state,
            Err(_) => return json!({"port":0,"rows":[],"timeout_ms":HEARTBEAT_TIMEOUT_MS}),
        };
        let now = crate::task6::now_ms();
        let rows = ["chrome", "edge", "qq"]
            .into_iter()
            .map(|browser| {
                let client = state.clients.get(browser).filter(|client| now.saturating_sub(client.view.last_seen_ms) <= HEARTBEAT_TIMEOUT_MS);
                json!({
                    "id": browser,
                    "name": display_name(browser),
                    "connected": client.is_some(),
                    "tab_title": client.map(|client| client.view.tab_title.clone()).unwrap_or_default(),
                    "version": client.map(|client| client.view.version.clone()).unwrap_or_default(),
                    "last_seen_ms": client.map(|client| client.view.last_seen_ms),
                })
            })
            .collect::<Vec<_>>();
        json!({
            "port": state.port,
            "rows": rows,
            "timeout_ms": HEARTBEAT_TIMEOUT_MS,
            "started_at_ms": self.started_at_ms,
            "install_dir": self.install_dir().display().to_string(),
            "log_path": self.log_path().display().to_string()
        })
    }

    async fn serve(self: Arc<Self>, mut stream: tokio::net::TcpStream) -> Result<(), String> {
        let request = read_http_request(&mut stream, 5000).await?;
        let expected = self.state.lock().map_err(|_| "扩展桥状态不可用")?.token.clone();
        let supplied = request.query_param("token").unwrap_or_default();
        if supplied != expected {
            respond_http(&mut stream, "401 Unauthorized", "{\"error\":\"invalid token\"}").await?;
            return Ok(());
        }
        if !request.path.split('?').next().unwrap_or("").starts_with("/bridge") {
            respond_http(&mut stream, "404 Not Found", "{\"error\":\"unknown path\"}").await?;
            return Ok(());
        }
        let mut ws = WsStream::accept(stream, &request).await?;
        let connection = crate::crypto::random_hex(8)?;
        loop {
            let text = match ws.read_text().await {
                Ok(text) => text,
                Err(_) => break,
            };
            let Ok(message) = serde_json::from_str::<Value>(&text) else { continue };
            let kind = message["browser"]
                .as_str()
                .and_then(normalize_browser)
                .or_else(|| message["user_agent"].as_str().and_then(normalize_browser));
            let Some(browser) = kind else { continue };
            let now = crate::task6::now_ms();
            let view = ExtensionClient {
                browser: browser.into(),
                version: message["version"].as_str().unwrap_or_default().chars().take(40).collect(),
                tab_title: message["tab_title"].as_str().unwrap_or_default().chars().take(200).collect(),
                last_seen_ms: now,
            };
            let is_new = if let Ok(mut state) = self.state.lock() {
                state.clients.insert(browser.into(), LiveClient { view, connection: connection.clone() }).is_none()
            } else {
                false
            };
            if is_new {
                self.log(&format!("client connected: {browser}"));
            }
            self.notify();
            if message["type"].as_str() == Some("hello") {
                let _ = ws.write_text(&json!({"type":"welcome","bridge":"yanban-browser-bridge","version":1}).to_string()).await;
            }
        }
        if let Ok(mut state) = self.state.lock() {
            let remove = state
                .clients
                .values()
                .filter(|client| client.connection == connection)
                .map(|client| client.view.browser.clone())
                .collect::<Vec<_>>();
            for browser in remove {
                state.clients.remove(&browser);
                self.log(&format!("client disconnected: {browser}"));
            }
        }
        self.notify();
        let _ = ws.close().await;
        Ok(())
    }

    pub fn install(&self) -> Result<Value, String> {
        let (port, token) = {
            let state = self.state.lock().map_err(|_| "扩展桥状态不可用")?;
            (state.port, state.token.clone())
        };
        let dir = self.data_dir.join("extensions").join(EXTENSION_DIR_NAME);
        std::fs::create_dir_all(&dir).map_err(|_| "无法创建扩展安装目录")?;
        std::fs::write(dir.join("manifest.json"), MANIFEST).map_err(|_| "写入扩展 manifest 失败")?;
        std::fs::write(dir.join("background.js"), BACKGROUND).map_err(|_| "写入扩展后台脚本失败")?;
        std::fs::write(dir.join("README.md"), README).map_err(|_| "写入扩展说明失败")?;
        std::fs::write(dir.join("config.js"), config_script(port, &token)).map_err(|_| "写入扩展桥配置失败")?;
        let source = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../extensions").join(EXTENSION_DIR_NAME);
        let source = std::fs::canonicalize(&source).unwrap_or(source);
        Ok(json!({
            "path": dir.display().to_string(),
            "source_path": source.display().to_string(),
            "source_available": source.exists(),
            "port": port,
            "files": ["manifest.json", "background.js", "config.js", "README.md"],
            "steps": [
                "打开 Chrome / Edge / QQ 浏览器的扩展管理页并开启「开发者模式」",
                "选择「加载已解压的扩展程序」，指向上方安装路径",
                "扩展启动后会连接本机桥并发送心跳，状态显示「已连接」才表示安装成功"
            ]
        }))
    }
}

fn config_script(port: u16, token: &str) -> String {
    format!(
        "// Generated by Yanban. Do not commit or share this file.\nself.YANBAN_BRIDGE = {};\n",
        json!({"port": port, "token": token, "bridge_version": 1})
    )
}

fn tauri_spawn<F: std::future::Future<Output = ()> + Send + 'static>(future: F) {
    if let Ok(handle) = tokio::runtime::Handle::try_current() {
        handle.spawn(future);
    } else {
        std::thread::spawn(move || {
            let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build();
            if let Ok(runtime) = runtime {
                runtime.block_on(future);
            }
        });
    }
}
