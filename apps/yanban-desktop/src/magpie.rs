use serde::Serialize;
use std::fs;
use std::io::Write;
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};
use yanban_core::magpie::{parse_config_json, validate_base_url, validate_config, is_loopback_url, MagpieConfig, MagpieSnapshot, MagpieStatus, ProbeResult, MAGPIE_SCHEMA_VERSION};

static MAGPIE_SEQUENCE: AtomicU64 = AtomicU64::new(1);

#[derive(Serialize)]
pub struct ProbeView {
    pub ok: bool,
    pub message: String,
    pub at_ms: u64,
    pub models: Vec<String>,
}

#[derive(Serialize)]
pub struct MagpieView {
    pub schema_version: u32,
    pub status: String,
    pub status_label: String,
    pub configured: bool,
    pub name: String,
    pub base_url: String,
    pub models: Vec<String>,
    pub loopback: bool,
    pub api_key_env: Option<String>,
    pub api_key_env_set: bool,
    pub last_probe: Option<ProbeView>,
}

pub struct DesktopMagpie {
    snapshot: Mutex<MagpieSnapshot>,
    directory: PathBuf,
}

impl DesktopMagpie {
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        fs::create_dir_all(&directory).map_err(|error| format!("创建 Magpie 数据目录失败：{}", error.kind()))?;
        let mut paths = fs::read_dir(&directory)
            .map_err(|error| format!("读取 Magpie 数据目录失败：{}", error.kind()))?
            .filter_map(Result::ok)
            .map(|entry| entry.path())
            .filter(|path| {
                path.extension().is_some_and(|extension| extension == "json")
                    && path.file_name().and_then(|name| name.to_str()).is_some_and(|name| name.starts_with("magpie-"))
            })
            .collect::<Vec<_>>();
        paths.sort();
        let mut loaded = None;
        for path in paths.iter().rev().take(4) {
            if let Ok(bytes) = fs::read(path) {
                if let Ok(snapshot) = serde_json::from_slice::<MagpieSnapshot>(&bytes) {
                    if snapshot.schema_version != MAGPIE_SCHEMA_VERSION {
                        return Err(format!("Magpie 导入数据版本 {} 暂不支持；原始快照已保留。", snapshot.schema_version));
                    }
                    if snapshot.validate().is_ok() {
                        loaded = Some(snapshot);
                        break;
                    }
                }
            }
        }
        Ok(Self { snapshot: Mutex::new(loaded.unwrap_or_default()), directory })
    }

    pub fn view(&self, now_ms: u64) -> Result<MagpieView, String> {
        let snapshot = self.snapshot.lock().map_err(|_| "Magpie 状态不可用")?.clone();
        let status = snapshot.status(now_ms);
        let config = snapshot.config.clone();
        Ok(MagpieView {
            schema_version: snapshot.schema_version,
            status: match status {
                MagpieStatus::Unconfigured => "unconfigured",
                MagpieStatus::ImportedUnverified => "unverified",
                MagpieStatus::Available => "available",
                MagpieStatus::Unavailable => "unavailable",
            }
            .into(),
            status_label: status.label().into(),
            configured: config.is_some(),
            name: config.as_ref().map(|config| config.name.clone()).unwrap_or_default(),
            base_url: config.as_ref().map(|config| config.base_url.clone()).unwrap_or_default(),
            models: config.as_ref().map(|config| config.models.clone()).unwrap_or_default(),
            loopback: config.as_ref().map(|config| is_loopback_url(&config.base_url)).unwrap_or(true),
            api_key_env: config.as_ref().and_then(|config| config.api_key_env.clone()),
            api_key_env_set: config
                .as_ref()
                .and_then(|config| config.api_key_env.as_ref())
                .map(|name| std::env::var(name).map(|value| !value.is_empty()).unwrap_or(false))
                .unwrap_or(false),
            last_probe: snapshot.last_probe.map(|probe| ProbeView {
                ok: probe.ok,
                message: probe.message,
                at_ms: probe.at_ms,
                models: probe.models,
            }),
        })
    }

    pub fn config(&self) -> Result<Option<MagpieConfig>, String> {
        Ok(self.snapshot.lock().map_err(|_| "Magpie 状态不可用")?.config.clone())
    }

    /// Strict JSON import retained for tests / callers that already carry models.
    #[allow(dead_code)]
    pub fn import(&self, json: &str, now_ms: u64) -> Result<MagpieView, String> {
        let config = parse_config_json(json)?;
        self.apply_config(config, now_ms)
    }

    /// Import an already-parsed configuration (models may have been filled from
    /// the gateway catalogue after [`parse_import_json`]). The final config must
    /// still pass full validation, so an empty channel is never persisted.
    pub fn import_config(&self, config: MagpieConfig, now_ms: u64) -> Result<MagpieView, String> {
        validate_config(&config)?;
        self.apply_config(config, now_ms)
    }

    fn apply_config(&self, config: MagpieConfig, now_ms: u64) -> Result<MagpieView, String> {
        let mut guard = self.snapshot.lock().map_err(|_| "Magpie 状态不可用")?;
        let mut next = guard.clone();
        next.config = Some(config);
        next.last_probe = None;
        next.revision += 1;
        next.schema_version = MAGPIE_SCHEMA_VERSION;
        self.persist(&next)?;
        *guard = next;
        drop(guard);
        self.view(now_ms)
    }

    pub fn record_probe(&self, result: ProbeResult) -> Result<MagpieView, String> {
        let mut guard = self.snapshot.lock().map_err(|_| "Magpie 状态不可用")?;
        let mut next = guard.clone();
        next.last_probe = Some(result.clone());
        next.revision += 1;
        self.persist(&next)?;
        *guard = next;
        drop(guard);
        self.view(result.at_ms)
    }

    fn persist(&self, snapshot: &MagpieSnapshot) -> Result<(), String> {
        let bytes = serde_json::to_vec(snapshot).map_err(|error| format!("序列化 Magpie 数据失败：{error}"))?;
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        let sequence = MAGPIE_SEQUENCE.fetch_add(1, Ordering::Relaxed);
        let stem = format!("magpie-{stamp:032x}-{}-{sequence:016x}", std::process::id());
        let temp = self.directory.join(format!("{stem}.tmp"));
        let final_path = self.directory.join(format!("{stem}.json"));
        let result = (|| {
            let mut file = fs::OpenOptions::new()
                .write(true)
                .create_new(true)
                .open(&temp)
                .map_err(|error| format!("创建 Magpie 快照失败：{}", error.kind()))?;
            file.write_all(&bytes).map_err(|error| format!("写入 Magpie 快照失败：{}", error.kind()))?;
            file.sync_all().map_err(|error| format!("同步 Magpie 快照失败：{}", error.kind()))?;
            fs::rename(&temp, &final_path).map_err(|error| format!("提交 Magpie 快照失败：{}", error.kind()))?;
            Ok(())
        })();
        if result.is_err() {
            let _ = fs::remove_file(&temp);
            return result;
        }
        let mut snapshots = fs::read_dir(&self.directory)
            .map_err(|error| format!("读取 Magpie 快照列表失败：{}", error.kind()))?
            .filter_map(Result::ok)
            .map(|entry| entry.path())
            .filter(|path| path.extension().is_some_and(|extension| extension == "json"))
            .collect::<Vec<_>>();
        snapshots.sort();
        for old in snapshots.iter().take(snapshots.len().saturating_sub(4)) {
            let _ = fs::remove_file(old);
        }
        Ok(())
    }
}

/// Validate a base URL for a probe without touching credentials.
pub fn checked_base_url(base_url: &str) -> Result<String, String> {
    validate_base_url(base_url)?;
    Ok(base_url.trim_end_matches('/').to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn import_persists_only_sanitized_metadata_and_survives_reopen() {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        let directory = std::env::temp_dir().join(format!("yanban-magpie-test-{stamp:x}"));
        let store = DesktopMagpie::open(directory.clone()).unwrap();
        let view = store
            .import(
                r#"{"name":"本机 Magpie","base_url":"http://127.0.0.1:3425/v1","models":["workbuddy/deepseek-v4.1-flash"]}"#,
                1_000,
            )
            .unwrap();
        assert_eq!(view.status, "unverified");
        assert_eq!(view.models, vec!["workbuddy/deepseek-v4.1-flash"]);
        assert!(view.loopback);
        drop(store);
        let reopened = DesktopMagpie::open(directory.clone()).unwrap();
        let view = reopened.view(2_000).unwrap();
        assert_eq!(view.name, "本机 Magpie");
        let files = fs::read_dir(&directory).unwrap().filter_map(Result::ok).count();
        assert!(files >= 1);
        for entry in fs::read_dir(&directory).unwrap().filter_map(Result::ok) {
            let text = fs::read_to_string(entry.path()).unwrap();
            assert!(!text.contains("sk-"));
            assert!(!text.contains("api_key\":"));
        }
        std::fs::remove_dir_all(directory).ok();
    }

    #[test]
    fn probe_failure_is_reported_honestly() {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        let directory = std::env::temp_dir().join(format!("yanban-magpie-test-{stamp:x}"));
        let store = DesktopMagpie::open(directory.clone()).unwrap();
        store
            .import(r#"{"name":"m","base_url":"http://127.0.0.1:9/v1","models":["a"]}"#, 1_000)
            .unwrap();
        let view = store
            .record_probe(ProbeResult { ok: false, message: "connection refused".into(), at_ms: 2_000, models: vec![] })
            .unwrap();
        assert_eq!(view.status, "unavailable");
        assert_eq!(view.status_label, "不可用");
        std::fs::remove_dir_all(directory).ok();
    }

    /// Import with an empty `models` list must auto-fill from the gateway's
    /// `GET {base}/models` catalogue, persist the fetched ids, and survive a reopen.
    #[tokio::test]
    async fn empty_models_are_filled_from_mock_gateway_and_persisted() {
        use std::io::{Read, Write};
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        listener.set_nonblocking(true).unwrap();
        let addr = listener.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let start = std::time::Instant::now();
            let mut served = 0;
            while served < 1 && start.elapsed() < std::time::Duration::from_secs(10) {
                match listener.accept() {
                    Ok((mut stream, _)) => {
                        stream.set_nonblocking(false).ok();
                        let _ = stream.set_read_timeout(Some(std::time::Duration::from_secs(2)));
                        let mut buf = [0u8; 2048];
                        let _ = stream.read(&mut buf);
                        let body = r#"{"object":"list","data":[{"id":"codearts/deepseek-v4.1-flash-1017"},{"id":"codex/gpt-6.2-sol"}]}"#;
                        let response = format!(
                            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                            body.len(),
                            body
                        );
                        let _ = stream.write_all(response.as_bytes());
                        served += 1;
                    }
                    Err(ref error) if error.kind() == std::io::ErrorKind::WouldBlock => {
                        std::thread::sleep(std::time::Duration::from_millis(10));
                    }
                    Err(_) => break,
                }
            }
        });
        let base = format!("http://{addr}/v1");
        let mut config =
            yanban_core::magpie::parse_import_json(&format!(r#"{{"name":"本机 Magpie","base_url":"{base}"}}"#))
                .unwrap();
        assert!(config.models.is_empty());
        let models = yanban_core::magpie::fetch_gateway_models(&base, None).await.unwrap();
        assert_eq!(models, vec!["codearts/deepseek-v4.1-flash-1017", "codex/gpt-6.2-sol"]);
        config.models = models;

        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        let directory = std::env::temp_dir().join(format!("yanban-magpie-fill-{stamp:x}"));
        let store = DesktopMagpie::open(directory.clone()).unwrap();
        let view = store.import_config(config, 1_000).unwrap();
        assert_eq!(view.status, "unverified");
        assert_eq!(view.models.len(), 2);
        drop(store);
        let reopened = DesktopMagpie::open(directory.clone()).unwrap();
        assert_eq!(reopened.view(2_000).unwrap().models.len(), 2);
        server.join().ok();
        std::fs::remove_dir_all(directory).ok();
    }
}

