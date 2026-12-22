//! 任务23：用量 CloudBase 客户端上行（离线不丢、失败如实记录）。
//!
//! 本模块只负责客户端：从本机 `usage_events` 按自增 id 取增量事件，POST 到
//! `YANBAN_AUTH_ENDPOINT` 同一 HTTP 触发器（action=usage_upload），Bearer 鉴权。
//! 云端集合/接口未部署时不会伪造成功：失败会保留本地队列并在状态里记录原因。
//! 上行内容只有通道、模型、token/请求数与时间，不含提示词、回复正文或凭据。
use crate::usage_store::{NewUsageEvent, UsageEventStore};
use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};
use std::time::Duration;

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UsageUploadState {
    pub schema_version: u32,
    pub cursor: i64,
    pub uploaded_events: u64,
    pub pending_events: u64,
    pub last_success_ms: u64,
    pub last_attempt_ms: u64,
    pub last_error: String,
    pub endpoint_configured: bool,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct UploadedEvent {
    pub id: i64,
    pub channel_id: String,
    pub model: String,
    pub task_id: Option<u64>,
    pub input_tokens: Option<u64>,
    pub output_tokens: Option<u64>,
    pub total_tokens: Option<u64>,
    pub success: bool,
    pub duration_ms: u64,
    pub at_ms: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct UsageUploadReport {
    pub attempted: usize,
    pub accepted: u64,
    pub pending_events: u64,
    pub cursor: i64,
    pub status: String,
}

fn now_ms() -> u64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|value| value.as_millis() as u64).unwrap_or(0)
}

fn state_path(data_dir: &Path) -> PathBuf { data_dir.join("usage-upload-v1").join("state.json") }

pub fn state(data_dir: &Path, db_path: &Path) -> UsageUploadState {
    let mut state = std::fs::read_to_string(state_path(data_dir)).ok()
        .and_then(|text| serde_json::from_str::<UsageUploadState>(&text).ok())
        .unwrap_or_default();
    state.schema_version = 1;
    if let Ok(store) = UsageEventStore::open(db_path.to_path_buf()) {
        state.pending_events = store.pending_after(state.cursor).unwrap_or(0);
    }
    state
}

fn save_state(data_dir: &Path, state: &UsageUploadState) -> Result<(), String> {
    let path = state_path(data_dir);
    if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建用量上行目录")?; }
    let tmp = path.with_extension(format!("tmp-{}", std::process::id()));
    std::fs::write(&tmp, serde_json::to_vec(state).map_err(|_| "无法序列化用量上行状态")?).map_err(|_| "无法写入用量上行状态")?;
    std::fs::rename(&tmp, &path).map_err(|_| "无法提交用量上行状态")?;
    Ok(())
}

fn client() -> Result<reqwest::Client, String> {
    crate::productivity::network(reqwest::Client::builder())
        .user_agent("yanban/1.1 usage-upload")
        .timeout(Duration::from_secs(10))
        .build()
        .map_err(|_| "无法创建用量上行客户端".into())
}

/// 上传一批：成功推进 cursor；失败保留 cursor（离线队列不丢），状态落盘后可重试。
pub async fn flush(data_dir: &Path, db_path: &Path, endpoint: &str, token: &str, client_label: &str) -> Result<UsageUploadReport, String> {
    let endpoint = endpoint.trim();
    let mut state = state(data_dir, db_path);
    state.endpoint_configured = !endpoint.is_empty();
    state.last_attempt_ms = now_ms();
    if endpoint.is_empty() { state.last_error = "用量同步暂时不可用，本机已保留离线队列".into(); let _ = save_state(data_dir, &state); return Err(state.last_error.clone()); }
    if token.trim().is_empty() { state.last_error = "未登录或缺少访问令牌，无法上行；本机已保留离线队列".into(); let _ = save_state(data_dir, &state); return Err(state.last_error.clone()); }
    let store = UsageEventStore::open(db_path.to_path_buf())?;
    let events = store.events_after(state.cursor, 100)?;
    state.pending_events = store.pending_after(state.cursor)?;
    if events.is_empty() {
        state.last_error.clear();
        let _ = save_state(data_dir, &state);
        return Ok(UsageUploadReport { attempted: 0, accepted: 0, pending_events: 0, cursor: state.cursor, status: "idle".into() });
    }
    let payload_events: Vec<UploadedEvent> = events.iter().map(|(id, event)| UploadedEvent {
        id: *id, channel_id: event.channel_id.clone(), model: event.model.clone(), task_id: event.task_id,
        input_tokens: event.input_tokens, output_tokens: event.output_tokens, total_tokens: event.total_tokens,
        success: event.success, duration_ms: event.duration_ms, at_ms: event.at_ms,
    }).collect();
    let last_id = events.iter().map(|(id, _)| *id).max().unwrap_or(state.cursor);
    let body = serde_json::json!({
        "action": "usage_upload",
        // CloudBase HTTP 网关不透传 Authorization 头，令牌必须同时放 body。
        "access_token": token.trim(),
        "schema_version": 1,
        "client": client_label,
        "events": payload_events,
    });
    let response = client()?.post(endpoint).bearer_auth(token.trim()).json(&body).send().await;
    match response {
        Ok(response) if response.status().is_success() => {
            let value = response.json::<serde_json::Value>().await.unwrap_or_else(|_| serde_json::json!({"ok": true}));
            if value.get("ok").and_then(|v| v.as_bool()) == Some(false) {
                let message = value.get("error").and_then(|v| v.get("message")).and_then(|v| v.as_str()).unwrap_or("云端拒绝用量上行");
                state.last_error = format!("云端拒绝：{message}");
                state.pending_events = store.pending_after(state.cursor)?;
                let _ = save_state(data_dir, &state);
                return Err(state.last_error.clone());
            }
            state.cursor = last_id;
            state.uploaded_events = state.uploaded_events.saturating_add(events.len() as u64);
            state.pending_events = store.pending_after(state.cursor)?;
            state.last_success_ms = now_ms();
            state.last_error.clear();
            let _ = save_state(data_dir, &state);
            let accepted = value.get("accepted").and_then(|v| v.as_u64()).unwrap_or(events.len() as u64);
            Ok(UsageUploadReport { attempted: events.len(), accepted, pending_events: state.pending_events, cursor: state.cursor, status: "uploaded".into() })
        }
        Ok(response) => {
            state.last_error = format!("用量同步暂时不可用（HTTP {}），本机已保留离线队列", response.status());
            state.pending_events = store.pending_after(state.cursor)?;
            let _ = save_state(data_dir, &state);
            Err(state.last_error.clone())
        }
        Err(error) => {
            state.last_error = format!("网络不可达：{error}；本机已保留离线队列");
            state.pending_events = store.pending_after(state.cursor)?;
            let _ = save_state(data_dir, &state);
            Err(state.last_error.clone())
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Read, Write};
    use std::net::TcpListener;

    fn temp_dir(tag: &str) -> PathBuf {
        std::env::temp_dir().join(format!("yanban-usage-upload-{tag}-{}-{}", std::process::id(), now_ms()))
    }

    #[test]
    fn uploads_incrementally_with_bearer_and_keeps_offline_queue_on_failure() {
        let dir = temp_dir("ok");
        std::fs::create_dir_all(&dir).unwrap();
        let db = dir.join("yanban.db");
        let store = UsageEventStore::open(db.clone()).unwrap();
        for index in 0..2 {
            store.record(&NewUsageEvent { channel_id: "magpie:codearts".into(), model: "deepseek".into(), task_id: Some(index + 1),
                input_tokens: Some(10), output_tokens: Some(5), total_tokens: Some(15), success: true, duration_ms: 100, at_ms: now_ms() }).unwrap();
        }
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let captured = std::sync::Arc::new(std::sync::Mutex::new(String::new()));
        let sink = captured.clone();
        let server = std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let mut buf = [0u8; 8192];
            let size = stream.read(&mut buf).unwrap();
            let text = String::from_utf8_lossy(&buf[..size]).to_string();
            let body_start = text.find("\r\n\r\n").map(|index| index + 4).unwrap_or(0);
            let length = text.lines().find_map(|line| line.to_ascii_lowercase().strip_prefix("content-length:").map(|value| value.trim().parse::<usize>().unwrap_or(0))).unwrap_or(0);
            let mut body = text[body_start..].to_string();
            while body.len() < length {
                let read = stream.read(&mut buf).unwrap();
                if read == 0 { break; }
                body.push_str(&String::from_utf8_lossy(&buf[..read]));
            }
            *sink.lock().unwrap() = format!("{text}{body}");
            let response = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 28\r\nConnection: close\r\n\r\n{\"ok\":true,\"accepted\":2}";
            stream.write_all(response.as_bytes()).unwrap();
        });
        let endpoint = format!("http://{addr}/yanbanAuth");
        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        let report = runtime.block_on(flush(&dir, &db, &endpoint, "test-token", "yanban-desktop-test")).unwrap();
        assert_eq!(report.accepted, 2);
        assert_eq!(report.pending_events, 0);
        server.join().unwrap();
        let request = captured.lock().unwrap().clone();
        assert!(request.contains("Authorization: Bearer test-token") || request.contains("authorization: Bearer test-token"));
        assert!(request.contains("\"action\":\"usage_upload\""));
        assert!(request.contains("\"events\""));
        // TTL 内/无新事件不再发送；再次调用直接 idle。
        let idle = runtime.block_on(flush(&dir, &db, &endpoint, "test-token", "yanban-desktop-test")).unwrap();
        assert_eq!(idle.attempted, 0);
        // 失败路径：保留本地队列并记录错误。
        store.record(&NewUsageEvent { channel_id: "magpie".into(), model: "m".into(), task_id: None, input_tokens: Some(1), output_tokens: Some(1), total_tokens: Some(2), success: true, duration_ms: 1, at_ms: now_ms() }).unwrap();
        let failed = runtime.block_on(flush(&dir, &db, "http://127.0.0.1:1/yanbanAuth", "test-token", "yanban-desktop-test"));
        assert!(failed.is_err());
        let state = state(&dir, &db);
        assert_eq!(state.pending_events, 1);
        assert!(!state.last_error.is_empty());
        let _ = std::fs::remove_dir_all(&dir);
    }
}
