//! Loopback-only Muse control channel.
//!
//! Binds 127.0.0.1 only (independent from the old 100.64.0.1:3426 master), and
//! every /v1 request must carry a valid HMAC-SHA256 signature, a fresh timestamp
//! and a single-use nonce. The HTTP server is intentionally tiny and synchronous
//! so it cannot block the Tauri UI thread; responses state schema and limits so a
//! controller can verify compatibility before dispatching work.

use crate::agents::{default_xingchi_model, Executor};
use crate::magpie::DesktopMagpie;
use crate::session::{DesktopSession, SubmitRequest};
use serde::Serialize;
use std::collections::{HashMap, VecDeque};
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tauri::{AppHandle, Emitter, Manager};
use yanban_core::crypto::random_hex;
use yanban_core::ecosystem::Selection;
use yanban_core::muse::{
    MuseAuth, MuseAuthError, MUSE_HEADER_NONCE, MUSE_HEADER_SIGNATURE, MUSE_HEADER_TIMESTAMP, MUSE_PROTOCOL,
    MUSE_TIME_WINDOW_MS,
};

pub const MUSE_PORT_DEFAULT: u16 = 3471;
const MAX_REQUEST_BYTES: usize = 1024 * 1024;

pub struct HttpRequest {
    pub method: String,
    pub path: String,
    pub headers: HashMap<String, String>,
    pub body: Vec<u8>,
}

pub struct HttpResponse {
    pub status: u16,
    pub body: String,
}

impl HttpResponse {
    fn json(status: u16, body: serde_json::Value) -> Self {
        Self { status, body: body.to_string() }
    }

    fn error(status: u16, code: &str, message: &str) -> Self {
        Self::json(status, serde_json::json!({ "error": code, "message": message }))
    }
}

#[derive(Serialize, Clone)]
pub struct AuditEntry {
    pub at_ms: u64,
    pub method: String,
    pub path: String,
    pub operation: String,
    pub ok: bool,
    pub status: u16,
    pub task_id: Option<u64>,
}

#[derive(Serialize)]
pub struct MuseStatusView {
    pub enabled: bool,
    pub listening: bool,
    pub loopback_only: bool,
    pub port: u16,
    pub protocol: String,
    pub connected: bool,
    pub last_auth_at_ms: Option<u64>,
    pub token_configured: bool,
    pub token_path: String,
    pub pairing: String,
    pub recent: Vec<AuditEntry>,
    pub last_error: Option<String>,
}

pub struct MuseBridge {
    auth: MuseAuth,
    token: String,
    token_path: PathBuf,
    session: Arc<DesktopSession>,
    eco: Arc<crate::ecosystem::DesktopEcosystem>,
    magpie: Arc<DesktopMagpie>,
    exec: Arc<Executor>,
    app: AppHandle,
    audit: Mutex<VecDeque<AuditEntry>>,
    audit_path: PathBuf,
    last_auth_ms: AtomicU64,
    listening: AtomicBool,
    last_error: Mutex<Option<String>>,
    port: AtomicU64,
}

pub fn authorize(auth: &MuseAuth, request: &HttpRequest, now_ms: u64) -> Result<(), MuseAuthError> {
    auth.verify(
        &request.method,
        request.path.split('?').next().unwrap_or(&request.path),
        request.headers.get(MUSE_HEADER_TIMESTAMP).map(String::as_str),
        request.headers.get(MUSE_HEADER_NONCE).map(String::as_str),
        request.headers.get(MUSE_HEADER_SIGNATURE).map(String::as_str),
        &request.body,
        now_ms,
    )
}

impl MuseBridge {
    pub fn new(
        app: AppHandle,
        session: Arc<DesktopSession>,
        eco: Arc<crate::ecosystem::DesktopEcosystem>,
        magpie: Arc<DesktopMagpie>,
        exec: Arc<Executor>,
        directory: PathBuf,
    ) -> Result<Arc<Self>, String> {
        std::fs::create_dir_all(&directory).map_err(|error| format!("创建 Muse 数据目录失败：{}", error.kind()))?;
        let token_path = directory.join("token");
        let token = if token_path.exists() {
            std::fs::read_to_string(&token_path).map_err(|error| format!("读取 Muse 配对令牌失败：{}", error.kind()))?.trim().to_string()
        } else {
            let token = random_hex(32)?;
            let mut file = std::fs::OpenOptions::new()
                .write(true)
                .create_new(true)
                .open(&token_path)
                .map_err(|error| format!("创建 Muse 配对令牌失败：{}", error.kind()))?;
            file.write_all(token.as_bytes()).map_err(|error| format!("写入 Muse 配对令牌失败：{}", error.kind()))?;
            token
        };
        if token.len() < 32 {
            return Err("Muse 配对令牌长度不足，请删除后重新生成".into());
        }
        let audit_path = directory.join("audit.jsonl");
        Ok(Arc::new(Self {
            auth: MuseAuth::new(token.clone()),
            token,
            token_path,
            session,
            eco,
            magpie,
            exec,
            app,
            audit: Mutex::new(VecDeque::new()),
            audit_path,
            last_auth_ms: AtomicU64::new(0),
            listening: AtomicBool::new(false),
            last_error: Mutex::new(None),
            port: AtomicU64::new(MUSE_PORT_DEFAULT as u64),
        }))
    }

    pub fn status(&self) -> MuseStatusView {
        let now = now_ms();
        let last = self.last_auth_ms.load(Ordering::Relaxed);
        MuseStatusView {
            enabled: true,
            listening: self.listening.load(Ordering::Relaxed),
            loopback_only: true,
            port: self.port.load(Ordering::Relaxed) as u16,
            protocol: MUSE_PROTOCOL.into(),
            connected: last > 0 && now.saturating_sub(last) <= 5 * 60 * 1000,
            last_auth_at_ms: (last > 0).then_some(last),
            token_configured: !self.token.is_empty(),
            token_path: self.token_path.display().to_string(),
            pairing: "本机回环 + HMAC-SHA256；请求头 x-muse-timestamp / x-muse-nonce / x-muse-signature；令牌只保存在本机文件，不显示在截图中".into(),
            recent: self.audit.lock().map(|audit| audit.iter().cloned().collect()).unwrap_or_default(),
            last_error: self.last_error.lock().ok().and_then(|error| error.clone()),
        }
    }

    /// Only used by the settings "copy pairing token" button. Never rendered.
    pub fn pairing_token(&self) -> String {
        self.token.clone()
    }

    pub fn port(&self) -> u16 {
        self.port.load(Ordering::Relaxed) as u16
    }

    pub fn start(self: &Arc<Self>, port: u16) {
        self.port.store(port as u64, Ordering::Relaxed);
        match TcpListener::bind(("127.0.0.1", port)) {
            Ok(listener) => {
                self.listening.store(true, Ordering::Relaxed);
                if let Ok(mut error) = self.last_error.lock() {
                    *error = None;
                }
                let bridge = self.clone();
                std::thread::spawn(move || {
                    for stream in listener.incoming() {
                        let Ok(stream) = stream else { continue; };
                        let bridge = bridge.clone();
                        std::thread::spawn(move || {
                            let _ = bridge.serve(stream);
                        });
                    }
                });
            }
            Err(error) => {
                self.listening.store(false, Ordering::Relaxed);
                if let Ok(mut slot) = self.last_error.lock() {
                    *slot = Some(format!("127.0.0.1:{port} 监听失败：{error}"));
                }
            }
        }
    }

    fn serve(&self, mut stream: TcpStream) -> std::io::Result<()> {
        stream.set_read_timeout(Some(Duration::from_secs(8)))?;
        stream.set_write_timeout(Some(Duration::from_secs(8)))?;
        let request = match read_request(&mut stream) {
            Ok(request) => request,
            Err(error) => {
                let response = HttpResponse::error(400, "bad_request", &error.to_string());
                return write_response(&mut stream, &response);
            }
        };
        let response = self.handle(&request);
        write_response(&mut stream, &response)
    }

    fn handle(&self, request: &HttpRequest) -> HttpResponse {
        let path = request.path.split('?').next().unwrap_or(&request.path).to_string();
        let method = request.method.to_ascii_uppercase();
        let operation = operation_name(&method, &path);
        let task_id = path
            .split('/')
            .collect::<Vec<_>>()
            .get(2)
            .and_then(|segment| segment.parse::<u64>().ok());
        let now = now_ms();
        if let Err(error) = authorize(&self.auth, request, now) {
            self.record(AuditEntry { at_ms: now, method, path, operation: format!("denied:{}", error.code()), ok: false, status: 401, task_id });
            return HttpResponse::error(401, error.code(), error.message());
        }
        self.last_auth_ms.store(now, Ordering::Relaxed);
        let response = self.route(&method, &path, &request.body);
        self.record(AuditEntry { at_ms: now, method, path, operation, ok: response.status < 400, status: response.status, task_id });
        response
    }

    fn route(&self, method: &str, path: &str, body: &[u8]) -> HttpResponse {
        let parts = path.trim_matches('/').split('/').collect::<Vec<_>>();
        match (method, parts.as_slice()) {
            ("GET", ["v1", "capabilities"]) => HttpResponse::json(200, self.capabilities()),
            ("POST", ["v1", "update-probe"]) => {
                // Only accept one fixed-format challenge during a verified restart.
                let Ok(v)=parse_json(body) else {return HttpResponse::error(400,"bad_request","验证标记无效")};
                let marker=v["marker"].as_str().unwrap_or_default();
                if !marker.strip_prefix("YB-RESTART-").is_some_and(|s|s.len()==8 && s.bytes().all(|b|b.is_ascii_hexdigit())) {
                    return HttpResponse::error(400,"bad_request","验证标记无效");
                }
                let Some(state)=self.app.try_state::<crate::updates::Updates>() else {return HttpResponse::error(409,"not_ready","未进入重启验证")};
                if state.engine.status().phase!=yanban_core::update::Phase::PostRestart
                    || !state.probe_pending.swap(false,Ordering::AcqRel) {
                    return HttpResponse::error(409,"not_ready","未进入重启验证");
                }
                let reply=tauri::async_runtime::block_on(async {
                    tokio::time::timeout(Duration::from_secs(23),crate::agents::restart_probe(marker)).await
                });
                match reply {
                    Ok(Ok(text)) if text.trim()==marker=>HttpResponse::json(200,serde_json::json!({"model":yanban_core::update::verify::PROBE_MODEL,"effort":"max","reply":text.trim()})),
                    _=>HttpResponse::error(503,"probe_failed","星驰验证超时或回传不匹配"),
                }
            }
            ("GET", ["v1", "threads"]) => match self.session.snapshot() {
                Ok(snapshot) => HttpResponse::json(200, serde_json::json!({
                    "counts": snapshot.counts,
                    "max_concurrent": snapshot.max_concurrent,
                    "max_dispatch_depth": snapshot.max_depth,
                    "current_task_id": snapshot.current_task_id,
                    "tasks": snapshot.tasks,
                })),
                Err(error) => HttpResponse::error(409, "state_error", &error),
            },
            ("GET", ["v1", "threads", id]) => match id.parse::<u64>() {
                Ok(id) => match self.session.thread(id) {
                    Ok(thread) => HttpResponse::json(200, serde_json::json!({
                        "task": thread.task,
                        "messages": thread.messages,
                        "selection": thread.selection,
                        "library_item_ids": thread.library_item_ids,
                    })),
                    Err(error) => HttpResponse::error(404, "not_found", &error),
                },
                Err(_) => HttpResponse::error(400, "bad_request", "任务 ID 无效"),
            },
            ("POST", ["v1", "threads"]) => self.create(body),
            ("POST", ["v1", "threads", id, action]) => match id.parse::<u64>() {
                Ok(id) => match *action {
                    "messages" => self.send(id, body),
                    "model" => self.switch_model(id, body),
                    "pause" => self.simple(id, body, "pause"),
                    "resume" => self.simple(id, body, "resume"),
                    "cancel" => self.simple(id, body, "cancel"),
                    "verdict" => self.verdict(id, body),
                    "dispatch" => self.dispatch(id, body),
                    _ => HttpResponse::error(404, "not_found", "未知 Muse 操作"),
                },
                Err(_) => HttpResponse::error(400, "bad_request", "任务 ID 无效"),
            },
            _ => HttpResponse::error(404, "not_found", "未知 Muse 路径"),
        }
    }

    fn capabilities(&self) -> serde_json::Value {
        serde_json::json!({
            "protocol": MUSE_PROTOCOL,
            "app_version": yanban_core::VERSION,
            "executable_sha256": std::env::current_exe().ok().and_then(|p|yanban_core::update::hash_file(&p).ok()),
            "window_readable": std::env::var_os("YANBAN_HEADLESS_VERIFY").is_some()
                || self.app.get_webview_window("main").is_some_and(|w|w.title().is_ok()),
            "session_schema": yanban_core::session::SESSION_SCHEMA_VERSION,
            "abilities": ["capabilities", "threads.list", "threads.read", "threads.create", "threads.send", "threads.switch_model", "threads.pause", "threads.resume", "threads.cancel", "threads.verdict", "threads.dispatch"],
            "limits": { "max_concurrent": yanban_core::MAX_CONCURRENT_TASKS, "max_dispatch_depth": yanban_core::MAX_DISPATCH_DEPTH },
            "signing": {
                "algorithm": "hmac-sha256",
                "canonical": "METHOD\\nPATH\\nTIMESTAMP_MS\\nNONCE\\nBODY",
                "headers": [MUSE_HEADER_TIMESTAMP, MUSE_HEADER_NONCE, MUSE_HEADER_SIGNATURE],
                "window_ms": MUSE_TIME_WINDOW_MS,
                "nonce_reuse": "rejected"
            },
            "transport": { "bind": "127.0.0.1", "port": self.port(), "loopback_only": true },
        })
    }

    fn create(&self, body: &[u8]) -> HttpResponse {
        let value = match parse_json(body) {
            Ok(value) => value,
            Err(response) => return response,
        };
        let prompt = value.get("prompt").and_then(|value| value.as_str()).unwrap_or("");
        let (selection, library_ids) = match selection_from(&value) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        let (channel_id, model) = match self.channel_and_model(&value) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        let extra = match self.eco.task_context(&selection, &library_ids) {
            Ok(context) => context,
            Err(error) => return HttpResponse::error(400, "bad_request", &error),
        };
        let effort = requested_effort(&value, &channel_id);
        match self.session.submit_configured(SubmitRequest {
            text: prompt.to_string(),
            attachments: Vec::new(),
            selection,
            library_item_ids: library_ids,
            channel_id,
            model,
            extra_context: extra,
            start_new: true,
            background: false,
            schedule_id: None,
            task_id: None,
        }, effort) {
            Ok(snapshot) => {
                let _ = self.app.emit("task-updated", ());
                HttpResponse::json(200, serde_json::json!({
                    "task_id": snapshot.current_task_id,
                    "state": snapshot.state,
                    "counts": snapshot.counts,
                }))
            }
            Err(error) => HttpResponse::error(409, "state_error", &error),
        }
    }

    fn send(&self, id: u64, body: &[u8]) -> HttpResponse {
        let value = match parse_json(body) {
            Ok(value) => value,
            Err(response) => return response,
        };
        let text = value.get("text").and_then(|value| value.as_str()).unwrap_or("");
        let thread = match self.session.thread(id) {
            Ok(thread) => thread,
            Err(error) => return HttpResponse::error(404, "not_found", &error),
        };
        let (channel_id, model) = match self.channel_and_model_for(&value, Some((thread.task.channel_id.clone(), thread.task.model.clone()))) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        let extra = match self.eco.task_context(&thread.selection, &thread.library_item_ids) {
            Ok(context) => context,
            Err(error) => return HttpResponse::error(400, "bad_request", &error),
        };
        let effort = requested_effort(&value, &channel_id);
        match self.session.submit_configured(SubmitRequest {
            text: text.to_string(),
            attachments: Vec::new(),
            selection: thread.selection,
            library_item_ids: thread.library_item_ids,
            channel_id,
            model,
            extra_context: extra,
            start_new: false,
            background: false,
            schedule_id: None,
            task_id: Some(id),
        }, effort) {
            Ok(snapshot) => {
                let _ = self.app.emit("task-updated", ());
                HttpResponse::json(200, serde_json::json!({ "task_id": id, "counts": snapshot.counts }))
            }
            Err(error) => HttpResponse::error(409, "state_error", &error),
        }
    }

    fn switch_model(&self, id: u64, body: &[u8]) -> HttpResponse {
        let value = match parse_json(body) {
            Ok(value) => value,
            Err(response) => return response,
        };
        let (channel_id, model) = match self.channel_and_model(&value) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        match self.session.switch_model(id, &channel_id, &model) {
            Ok(snapshot) => {
                let _ = self.app.emit("task-updated", ());
                HttpResponse::json(200, serde_json::json!({
                    "task_id": id,
                    "channel_id": channel_id,
                    "model": model,
                    "applies_to": "next_round",
                    "pending_model": snapshot.pending_model,
                }))
            }
            Err(error) => HttpResponse::error(409, "state_error", &error),
        }
    }

    fn simple(&self, id: u64, _body: &[u8], action: &str) -> HttpResponse {
        if action == "pause" || action == "cancel" {
            self.exec.signal_stop(id);
        }
        let result = match action {
            "pause" => self.session.pause(id),
            "resume" => self.session.resume(id),
            _ => self.session.cancel(id),
        };
        match result {
            Ok(snapshot) => {
                let _ = self.app.emit("task-updated", ());
                HttpResponse::json(200, serde_json::json!({ "task_id": id, "action": action, "counts": snapshot.counts }))
            }
            Err(error) => HttpResponse::error(409, "state_error", &error),
        }
    }

    fn verdict(&self, id: u64, body: &[u8]) -> HttpResponse {
        let value = match parse_json(body) {
            Ok(value) => value,
            Err(response) => return response,
        };
        let passed = value.get("passed").and_then(|value| value.as_bool()).unwrap_or(false);
        let reason = value.get("reason").and_then(|value| value.as_str()).unwrap_or("");
        if reason.trim().is_empty() || reason.chars().count() > 2000 {
            return HttpResponse::error(400, "bad_request", "验收理由必须为 1 至 2000 个字符");
        }
        match self.session.set_verdict(id, passed, reason, "muse") {
            Ok(_) => {
                let _ = self.app.emit("task-updated", ());
                HttpResponse::json(200, serde_json::json!({ "task_id": id, "passed": passed }))
            }
            Err(error) => HttpResponse::error(404, "not_found", &error),
        }
    }

    fn dispatch(&self, parent_id: u64, body: &[u8]) -> HttpResponse {
        let value = match parse_json(body) {
            Ok(value) => value,
            Err(response) => return response,
        };
        let prompt = value.get("prompt").and_then(|value| value.as_str()).unwrap_or("");
        let (selection, library_ids) = match selection_from(&value) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        let (channel_id, model) = match self.channel_and_model(&value) {
            Ok(pair) => pair,
            Err(message) => return HttpResponse::error(400, "bad_request", &message),
        };
        let extra = match self.eco.task_context(&selection, &library_ids) {
            Ok(context) => context,
            Err(error) => return HttpResponse::error(400, "bad_request", &error),
        };
        match self.session.dispatch(parent_id, SubmitRequest {
            text: prompt.to_string(),
            attachments: Vec::new(),
            selection,
            library_item_ids: library_ids,
            channel_id,
            model,
            extra_context: extra,
            start_new: true,
            background: false,
            schedule_id: None,
            task_id: None,
        }) {
            Ok(snapshot) => {
                let _ = self.app.emit("task-updated", ());
                let child = snapshot.tasks.iter().find(|task| task.parent_task_id == Some(parent_id)).map(|task| task.id);
                HttpResponse::json(200, serde_json::json!({ "parent_task_id": parent_id, "task_id": child }))
            }
            Err(error) => HttpResponse::error(409, "state_error", &error),
        }
    }

    fn channel_and_model(&self, value: &serde_json::Value) -> Result<(String, String), String> {
        self.channel_and_model_for(value, None)
    }

    fn channel_and_model_for(&self, value: &serde_json::Value, fallback: Option<(String, String)>) -> Result<(String, String), String> {
        let channel_id = value
            .get("channel_id")
            .and_then(|value| value.as_str())
            .map(str::to_string)
            .or_else(|| fallback.as_ref().map(|(channel, _)| channel.clone()))
            .unwrap_or_else(|| "xingchi".into());
        let requested = value
            .get("model")
            .and_then(|value| value.as_str())
            .filter(|model| !model.trim().is_empty())
            .map(str::to_string)
            .or_else(|| fallback.as_ref().map(|(_, model)| model.clone()).filter(|model| !model.is_empty()));
        match channel_id.as_str() {
            "xingchi" => {
                let model = requested.unwrap_or_else(default_xingchi_model);
                if model.trim().is_empty() {
                    return Err("星驰通道缺少模型".into());
                }
                Ok(("xingchi".into(), model))
            }
            "codex-cli" => {
                let model = requested.unwrap_or_else(default_xingchi_model);
                if model.trim().is_empty() {
                    return Err("Codex CLI 通道缺少模型".into());
                }
                Ok(("codex-cli".into(), model))
            }
            "magpie" => {
                let config = self.magpie.config()?.ok_or("Magpie 通道尚未导入，请先在设置中导入配置")?;
                let model = requested.unwrap_or_else(|| config.models.first().cloned().unwrap_or_default());
                if model.is_empty() {
                    return Err("Magpie 通道缺少模型".into());
                }
                if !config.models.iter().any(|candidate| candidate == &model) {
                    return Err(format!("模型 {model} 不在 Magpie 导入清单中"));
                }
                Ok(("magpie".into(), model))
            }
            other => Err(format!("不支持的通道：{other}")),
        }
    }

    fn record(&self, entry: AuditEntry) {
        if let Ok(mut audit) = self.audit.lock() {
            audit.push_front(entry.clone());
            while audit.len() > 30 {
                audit.pop_back();
            }
        }
        if let Ok(line) = serde_json::to_string(&entry) {
            if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(&self.audit_path) {
                let _ = file.write_all(format!("{line}\n").as_bytes());
            }
        }
    }
}

fn parse_json(body: &[u8]) -> Result<serde_json::Value, HttpResponse> {
    if body.is_empty() {
        return Ok(serde_json::json!({}));
    }
    serde_json::from_slice(body).map_err(|_| HttpResponse::error(400, "bad_request", "请求体必须是有效 JSON"))
}

fn requested_effort(value: &serde_json::Value, channel: &str) -> Option<String> {
    let explicit = value
        .get("reasoning_effort")
        .and_then(|value| value.as_str())
        .filter(|effort| !effort.trim().is_empty())
        .map(str::to_string);
    match channel {
        // Xingchi task records keep the shared persistent label; its executor
        // sends the actual max reasoning effort to the configured model.
        "xingchi" => None,
        "codex-cli" => Some(explicit.unwrap_or_else(|| "max".into())),
        _ => explicit,
    }
}

fn selection_from(value: &serde_json::Value) -> Result<(Selection, Vec<String>), String> {
    let expert_id = value.get("expert_id").and_then(|value| value.as_str()).unwrap_or("general").to_string();
    let strings = |key: &str| -> Vec<String> {
        value
            .get(key)
            .and_then(|value| value.as_array())
            .map(|items| items.iter().filter_map(|item| item.as_str().map(str::to_string)).collect())
            .unwrap_or_default()
    };
    let skill_ids = strings("skill_ids");
    let connector_ids = strings("connector_ids");
    let library_ids = strings("library_item_ids");
    Ok((Selection { expert_id, skill_ids, connector_ids }, library_ids))
}

fn operation_name(method: &str, path: &str) -> String {
    let parts = path.trim_matches('/').split('/').collect::<Vec<_>>();
    match (method, parts.as_slice()) {
        (_, ["v1", "capabilities"]) => "capabilities".into(),
        ("GET", ["v1", "threads"]) => "threads.list".into(),
        ("GET", ["v1", "threads", _]) => "threads.read".into(),
        ("POST", ["v1", "threads"]) => "threads.create".into(),
        ("POST", ["v1", "threads", _, action]) => format!("threads.{action}"),
        _ => "unknown".into(),
    }
}

fn read_request(stream: &mut TcpStream) -> std::io::Result<HttpRequest> {
    let mut buffer = Vec::new();
    let mut chunk = [0u8; 4096];
    let header_end = loop {
        if let Some(position) = find_header_end(&buffer) {
            break position;
        }
        if buffer.len() > 64 * 1024 {
            return Err(std::io::Error::new(std::io::ErrorKind::InvalidData, "请求头过大"));
        }
        let read = stream.read(&mut chunk)?;
        if read == 0 {
            return Err(std::io::Error::new(std::io::ErrorKind::UnexpectedEof, "连接提前关闭"));
        }
        buffer.extend_from_slice(&chunk[..read]);
    };
    let head = String::from_utf8_lossy(&buffer[..header_end]).to_string();
    let mut lines = head.split("\r\n");
    let request_line = lines.next().unwrap_or("");
    let mut parts = request_line.split_whitespace();
    let method = parts.next().unwrap_or("").to_string();
    let path = parts.next().unwrap_or("/").to_string();
    if method.is_empty() || !path.starts_with('/') {
        return Err(std::io::Error::new(std::io::ErrorKind::InvalidData, "请求行无效"));
    }
    let mut headers = HashMap::new();
    for line in lines {
        if let Some((name, value)) = line.split_once(':') {
            headers.insert(name.trim().to_ascii_lowercase(), value.trim().to_string());
        }
    }
    let content_length = headers
        .get("content-length")
        .and_then(|value| value.parse::<usize>().ok())
        .unwrap_or(0);
    if content_length > MAX_REQUEST_BYTES {
        return Err(std::io::Error::new(std::io::ErrorKind::InvalidData, "请求体过大"));
    }
    let body_start = header_end + 4;
    let mut body = buffer.get(body_start..).map(|slice| slice.to_vec()).unwrap_or_default();
    while body.len() < content_length {
        let read = stream.read(&mut chunk)?;
        if read == 0 {
            break;
        }
        body.extend_from_slice(&chunk[..read]);
    }
    body.truncate(content_length);
    Ok(HttpRequest { method, path, headers, body })
}

fn find_header_end(buffer: &[u8]) -> Option<usize> {
    buffer.windows(4).position(|window| window == b"\r\n\r\n")
}

fn write_response(stream: &mut TcpStream, response: &HttpResponse) -> std::io::Result<()> {
    let reason = match response.status {
        200 => "OK",
        400 => "Bad Request",
        401 => "Unauthorized",
        404 => "Not Found",
        409 => "Conflict",
        _ => "Error",
    };
    let head = format!(
        "HTTP/1.1 {} {}\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: {}\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n",
        response.status,
        reason,
        response.body.as_bytes().len()
    );
    stream.write_all(head.as_bytes())?;
    stream.write_all(response.body.as_bytes())?;
    stream.flush()
}

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis().min(u64::MAX as u128) as u64
}

pub fn parse_port(value: Option<&str>) -> u16 {
    value
        .and_then(|value| value.trim().parse::<u16>().ok())
        .filter(|port| *port >= 1024)
        .unwrap_or(MUSE_PORT_DEFAULT)
}

#[cfg(test)]
mod tests {
    use super::*;
    use yanban_core::muse::MuseAuthError;

    fn request_without_signature() -> HttpRequest {
        HttpRequest {
            method: "POST".into(),
            path: "/v1/threads".into(),
            headers: HashMap::new(),
            body: b"{\"prompt\":\"hello\"}".to_vec(),
        }
    }

    #[test]
    fn unsigned_requests_are_rejected_by_the_auth_gate() {
        let auth = MuseAuth::new("0123456789abcdef0123456789abcdef".into());
        assert_eq!(authorize(&auth, &request_without_signature(), 1_000), Err(MuseAuthError::MissingSignature));
    }

    #[test]
    fn parse_port_uses_only_safe_explicit_values() {
        assert_eq!(parse_port(None), MUSE_PORT_DEFAULT);
        assert_eq!(parse_port(Some("3472")), 3472);
        assert_eq!(parse_port(Some("80")), MUSE_PORT_DEFAULT);
        assert_eq!(parse_port(Some("not-a-port")), MUSE_PORT_DEFAULT);
    }

    #[test]
    fn thread_route_operation_names_are_metadata_only() {
        assert_eq!(operation_name("POST", "/v1/threads/7/messages"), "threads.messages");
        assert_eq!(operation_name("GET", "/v1/threads/7"), "threads.read");
        assert_eq!(operation_name("POST", "/v1/threads"), "threads.create");
    }

    #[test]
    fn selection_body_falls_back_to_shared_defaults() {
        let (selection, library) = selection_from(&serde_json::json!({"prompt":"x"})).unwrap();
        assert_eq!(selection.expert_id, "general");
        assert!(selection.skill_ids.is_empty());
        assert!(library.is_empty());
        let (selection, library) = selection_from(&serde_json::json!({
            "expert_id":"coder",
            "skill_ids":["code-review"],
            "connector_ids":["filesystem"],
            "library_item_ids":["item-1"]
        }))
        .unwrap();
        assert_eq!(selection.expert_id, "coder");
        assert_eq!(selection.connector_ids, vec!["filesystem"]);
        assert_eq!(library, vec!["item-1"]);
    }
}

