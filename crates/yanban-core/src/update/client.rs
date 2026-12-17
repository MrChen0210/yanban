use super::{gate::atomic_json, now_ms, protocol::*};
use serde::{Deserialize, Serialize};
use std::{
    fs::{self, OpenOptions},
    io::Write,
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    time::Duration,
};

/// Bound on the manifest body (defence in depth; manifests are ~3.5 KiB).
const MANIFEST_MAX: usize = 256 * 1024;

#[allow(dead_code)]
fn is_production(url: &str) -> bool {
    validate_production_url(url).is_ok()
}

fn classify_net(error: &reqwest::Error) -> String {
    if error.is_timeout() {
        "连接超时".into()
    } else if error.is_connect() {
        "无法建立连接".into()
    } else if error.is_redirect() {
        "重定向被拒绝".into()
    } else {
        "网络错误".into()
    }
}

/// Map a low-level update failure (its detail string) to the single user-facing
/// sentence defined by the design error table (§11.3). Deterministic mapping of
/// structured signals (HTTP status / connection class / validation stage) to a
/// canned message — never surfaced raw to the UI.
pub fn user_message(detail: &str) -> &'static str {
    let d = detail;
    if d.contains("HTTP 404") {
        "未找到更新清单（可能尚未发布）"
    } else if d.contains("HTTP 5") {
        "更新服务器暂时不可用"
    } else if d.contains("无法建立连接") || d.contains("无法连接") || d.contains("DNS") {
        "无法连接更新服务器，请检查网络"
    } else if d.contains("超时") || d.contains("timeout") {
        "检查更新超时，请稍后重试"
    } else if d.contains("平台缺包") {
        "当前平台暂无更新包"
    } else if d.contains("SHA") || d.contains("散列") || d.contains("hash") {
        "下载文件校验失败，已删除重下"
    } else if d.contains("签名")
        || d.contains("证明")
        || d.contains("清单")
        || d.contains("校验")
        || d.contains("SSH")
        || d.contains("Muse")
    {
        "更新校验失败，已拒绝（联系发布者）"
    } else {
        "更新失败，请稍后重试"
    }
}

/// Append a detailed, timestamped diagnostic line to `updates-v1/update.log`.
/// The user only ever sees `Status.error` (one sentence); the URL / HTTP code /
/// underlying error that explain *why* live here for support and auditing.
pub fn log_update(root: &Path, detail: &str) {
    let _ = fs::create_dir_all(root);
    let line = format!("[{}] {}\n", now_ms(), detail.replace('\n', " | "));
    if let Ok(mut f) = OpenOptions::new()
        .create(true)
        .append(true)
        .open(root.join("update.log"))
    {
        let _ = f.write_all(line.as_bytes());
        let _ = f.sync_data();
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum Phase {
    Idle,
    Checking,
    Latest,
    Available,
    Downloading,
    Verifying,
    PendingRestart,
    PendingSystem,
    Installing,
    PostRestart,
    Complete,
    RollingBack,
    RolledBack,
    Failed,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Status {
    pub current_version: String,
    pub channel: String,
    pub platform: String,
    pub phase: Phase,
    pub available_version: Option<String>,
    pub downloaded: u64,
    pub total: u64,
    pub retries: u32,
    pub release_notes: String,
    pub error: Option<String>,
    pub automatic: bool,
    pub preview: bool,
}
#[derive(Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Config {
    pub endpoint: String,
    pub trust: Trust,
}
/// Production verification keys (public only). The matching private keys are
/// provisioned separately and are never embedded in product builds.
pub const PRODUCTION_RELEASE_PUBLIC_KEY: &str =
    "c29b95791ab1a39fd5500150063ceff313f814b8bb75c856966ed09651a95719";
pub const PRODUCTION_MUSE_PUBLIC_KEY: &str =
    "f920df0505ee4ceb2d50774de9acb092972b202145559d7ecd15217c81207bf7";
pub const PRODUCTION_SSH_PUBLIC_KEY: &str =
    "304dfb73324a1e34b333ebb81bce6b74cc95feca78d7e5d8cdb6a4e2f244d16c";
pub fn production_config() -> Config {
    Config {
        endpoint: PRODUCTION_UPDATE_ENDPOINT.into(),
        trust: Trust {
            release_public_key: PRODUCTION_RELEASE_PUBLIC_KEY.into(),
            muse_public_key: PRODUCTION_MUSE_PUBLIC_KEY.into(),
            ssh_attestation_public_key: PRODUCTION_SSH_PUBLIC_KEY.into(),
        },
    }
}
#[derive(Clone, Serialize, Deserialize)]
pub struct Journal {
    pub status: Status,
    pub release: Option<Release>,
}
pub struct Updater {
    pub root: PathBuf,
    pub config: Option<Config>,
    state: Mutex<Journal>,
    busy: std::sync::atomic::AtomicBool,
}
struct Busy<'a>(&'a std::sync::atomic::AtomicBool);
impl Drop for Busy<'_> {
    fn drop(&mut self) {
        self.0.store(false, std::sync::atomic::Ordering::SeqCst);
    }
}
impl Updater {
    pub fn open(
        root: PathBuf,
        config: Option<Config>,
        platform: &str,
        current: &str,
        preview: bool,
    ) -> Result<Arc<Self>> {
        version(current)?;
        fs::create_dir_all(&root).map_err(|_| "无法创建更新缓存")?;
        if let Some(c) = &config {
            validate_channel_url(&c.endpoint)?;
            unhex::<32>(&c.trust.release_public_key)?;
            unhex::<32>(&c.trust.muse_public_key)?;
        }
        let state_path = root.join("state.json");
        let mut journal: Journal = if state_path.exists() {
            serde_json::from_slice(&fs::read(&state_path).map_err(|_| "更新日志不可读")?)
                .map_err(|_| "更新日志损坏，需修复")?
        } else {
            Journal {
                status: Status {
                    current_version: current.into(),
                    channel: crate::UPDATE_CHANNEL.into(),
                    platform: platform.into(),
                    phase: Phase::Idle,
                    available_version: None,
                    downloaded: 0,
                    total: 0,
                    retries: 0,
                    release_notes: String::new(),
                    error: None,
                    automatic: true,
                    preview,
                },
                release: None,
            }
        };
        if journal.status.platform != platform {
            return Err("更新缓存平台不符".into());
        }
        if platform == "android"
            && journal.status.phase == Phase::PendingSystem
            && journal.status.available_version.as_deref() == Some(current)
        {
            let release = journal.release.as_ref().ok_or("安装记录缺失")?;
            let trust = &config.as_ref().ok_or("安装信任根缺失")?.trust;
            validate_release(release, trust, now_ms(), false)?;
            journal.status.phase = Phase::Complete;
        }
        journal.status.current_version = current.into();
        journal.status.automatic = config.is_some();
        journal.status.preview = preview;
        if matches!(
            journal.status.phase,
            Phase::Checking | Phase::Downloading | Phase::Verifying
        ) {
            journal.status.phase = Phase::Failed;
            journal.status.error = Some("上次检查 / 下载被中断，可断点重试".into());
        }
        let updater = Arc::new(Self {
            root,
            config,
            state: Mutex::new(journal),
            busy: std::sync::atomic::AtomicBool::new(false),
        });
        // Pending binaries are always revalidated at install, including after process death.
        updater.change(|_| {})?;
        Ok(updater)
    }
    pub fn status(&self) -> Status {
        self.state.lock().unwrap().status.clone()
    }
    pub fn journal(&self) -> Journal {
        self.state.lock().unwrap().clone()
    }
    pub fn change(&self, edit: impl FnOnce(&mut Journal)) -> Result<()> {
        let mut j = self.state.lock().map_err(|_| "更新状态不可用")?;
        edit(&mut j);
        atomic_json(&self.root.join("state.json"), &*j)
    }
    fn acquire(&self) -> Result<Busy<'_>> {
        self.busy
            .compare_exchange(
                false,
                true,
                std::sync::atomic::Ordering::SeqCst,
                std::sync::atomic::Ordering::SeqCst,
            )
            .map_err(|_| "更新正在进行")?;
        Ok(Busy(&self.busy))
    }
    /// Record a failure: `Status.error` gets the one user-facing sentence;
    /// `detail` (URL / HTTP code / underlying error) is appended to the log.
    pub fn fail(&self, user: String, detail: String) {
        log_update(&self.root, &detail);
        let _ = self.change(|j| {
            j.status.phase = Phase::Failed;
            j.status.error = Some(user);
        });
    }
    fn http(&self) -> Result<reqwest::Client> {
        reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::custom(|attempt| {
                if attempt.previous().len() > 6 {
                    return attempt.error("重定向次数过多");
                }
                let next = attempt.url();
                let allowed_target = next.scheme() == "https"
                    && next.username().is_empty()
                    && next.password().is_none()
                    && next.fragment().is_none()
                    && next.host_str().is_some_and(|host| {
                        // GitHub Release downloads 302 to release-assets.githubusercontent.com.
                        host == "github.com" || host.ends_with(".githubusercontent.com")
                    });
                // Only the pinned official GitHub release origin may redirect, and
                // only to GitHub / GitHub asset HTTPS hosts. Local test channels
                // keep their no-redirect behaviour.
                let pinned_origin = attempt
                    .previous()
                    .first()
                    .is_some_and(|initial| validate_production_url(initial.as_str()).is_ok());
                if allowed_target && pinned_origin {
                    attempt.follow()
                } else {
                    attempt.error("禁止的更新重定向")
                }
            }))
            .connect_timeout(Duration::from_secs(5))
            .timeout(Duration::from_secs(90))
            .user_agent(format!("yanban-updater/{}", crate::VERSION))
            .build()
            .map_err(|_| "更新网络初始化失败".into())
    }

    /// Read a bounded byte body from `url`. `accept` selects the media type and
    /// `max` bounds the size (defence in depth; manifests are ~3.5 KiB).
    async fn fetch_bytes(&self, url: &str, secs: u64, accept: &str, max: usize) -> Result<Vec<u8>> {
        let mut response = self
            .http()?
            .get(url)
            .timeout(Duration::from_secs(secs))
            .header("Accept", accept)
            .send()
            .await
            .map_err(|e| format!("{}: {e}", classify_net(&e)))?;
        let status = response.status();
        if !status.is_success() {
            return Err(format!("HTTP {}", status.as_u16()));
        }
        let mut bytes = Vec::new();
        while let Some(chunk) = response.chunk().await.map_err(|_| "读取中断".to_string())? {
            if bytes.len() + chunk.len() > max {
                return Err("响应过大".into());
            }
            bytes.extend_from_slice(&chunk);
        }
        Ok(bytes)
    }

    /// Fetch the release manifest from the single official endpoint, once.
    /// There is no API resolution, no mirror fallback and no internal retry:
    /// on failure the caller surfaces a one-line error and logs the detail, and
    /// the next hourly/automatic cycle can try again.
    async fn fetch_manifest(&self, endpoint: &str) -> Result<Vec<u8>> {
        let accept = "application/octet-stream, application/json";
        self.fetch_bytes(endpoint, 15, accept, MANIFEST_MAX)
            .await
            .map_err(|e| format!("GET {endpoint} 失败：{e}"))
    }
    pub async fn check(&self) -> Result<Status> {
        let _busy = self.acquire()?;
        if matches!(
            self.status().phase,
            Phase::Installing | Phase::PostRestart | Phase::PendingRestart | Phase::PendingSystem
        ) {
            return Ok(self.status());
        }
        self.change(|j| {
            j.status.phase = Phase::Checking;
            j.status.error = None;
        })?;
        let result = self.check_inner().await;
        if let Err(e) = &result {
            self.fail(user_message(e).to_string(), e.clone());
        }
        result
    }
    async fn check_inner(&self) -> Result<Status> {
        let config = self
            .config
            .as_ref()
            .ok_or("尚未配置经过 Muse 验证的更新通道")?;
        let bytes = self.fetch_manifest(&config.endpoint).await?;
        let release: Release =
            serde_json::from_slice(&bytes).map_err(|_| "更新清单格式 / Muse 证明缺失")?;
        validate_release(&release, &config.trust, now_ms(), false)?;
        self.reject_failed_release(&release)?;
        let current = self.status().current_version;
        if version(&current)? < version(&release.manifest.payload.min_compatible_version)? {
            return Err("当前版本低于最低兼容版本，请先安装兼容版本".into());
        }
        let is_new = newer(&release.manifest.payload.version, &current)?;
        self.change(|j| {
            if j.release.as_ref().map(|r| &r.manifest.signature)
                != Some(&release.manifest.signature)
            {
                j.status.downloaded = 0;
                j.status.retries = 0;
            }
            j.status.phase = if is_new {
                Phase::Available
            } else {
                Phase::Latest
            };
            j.status.available_version = is_new.then(|| release.manifest.payload.version.clone());
            j.status.total = release
                .manifest
                .payload
                .artifacts
                .get(&j.status.platform)
                .map(|a| a.size)
                .unwrap_or(0);
            j.status.release_notes = release.manifest.payload.release_notes.clone();
            j.release = Some(release);
        })?;
        Ok(self.status())
    }
    pub fn artifact_path(&self) -> Result<PathBuf> {
        let j = self.journal();
        let r = j.release.ok_or("尚无候选更新")?;
        let a = r
            .manifest
            .payload
            .artifacts
            .get(&j.status.platform)
            .ok_or("平台缺包")?;
        Ok(self.root.join(format!("{}.part", a.sha256)))
    }
    pub fn validated_artifact(&self) -> Result<(Release, PathBuf)> {
        let r = self.journal().release.ok_or("没有待安装更新")?;
        self.reject_failed_release(&r)?;
        let trust = &self.config.as_ref().ok_or("更新通道未配置")?.trust;
        validate_release(&r, trust, now_ms(), false)?;
        let current = version(&self.status().current_version)?;
        if current < version(&r.manifest.payload.min_compatible_version)?
            || !newer(&r.manifest.payload.version, &current.to_string())?
        {
            return Err("待安装版本已失效，请重新检查更新".into());
        }
        let path = self.artifact_path()?;
        verify_artifact(&r.manifest.payload, &self.status().platform, &path, trust)?;
        Ok((r, path))
    }
    pub async fn download(&self) -> Result<Status> {
        let _busy = self.acquire()?;
        let result = self.download_inner().await;
        if let Err(e) = &result {
            self.fail(user_message(e).to_string(), e.clone());
        }
        result
    }
    async fn download_inner(&self) -> Result<Status> {
        let r = self.journal().release.ok_or("请先检查更新")?;
        self.reject_failed_release(&r)?;
        let config = self.config.as_ref().ok_or("更新通道未配置")?;
        validate_release(&r, &config.trust, now_ms(), false)?;
        if !newer(&r.manifest.payload.version, &self.status().current_version)? {
            return Err("已是最新版本".into());
        }
        let a = r
            .manifest
            .payload
            .artifacts
            .get(&self.status().platform)
            .cloned()
            .ok_or("平台缺包")?;
        let path = self.artifact_path()?;
        self.change(|j| {
            j.status.phase = Phase::Downloading;
            j.status.error = None;
        })?;
        // Single official artifact URL, single attempt. Range resume is still
        // honoured from any `.part` left by a previous interrupted run; a failed
        // attempt returns immediately (the next hourly/automatic cycle retries).
        if let Err(e) = self.download_attempt(&a, &path, &a.url).await {
            let _ = self.change(|j| {
                j.status.retries = j.status.retries.saturating_add(1);
            });
            return Err(format!("GET {} 失败：{e}", a.url));
        }
        self.change(|j| j.status.phase = Phase::Verifying)?;
        if let Err(e) = verify_artifact(
            &r.manifest.payload,
            &self.status().platform,
            &path,
            &config.trust,
        ) {
            let _ = fs::remove_file(path);
            return Err(e);
        }
        self.change(|j| j.status.phase = Phase::PendingRestart)?;
        Ok(self.status())
    }
    pub fn reject_failed_release(&self, release: &Release) -> Result<()> {
        let marker = self.root.join("rolled-back.json");
        if marker.exists() {
            let value: serde_json::Value =
                serde_json::from_slice(&fs::read(marker).map_err(|_| "回滚拒绝记录不可读")?)
                    .map_err(|_| "回滚拒绝记录损坏，需修复")?;
            let rejected = value["failed_version"].as_str();
            let cached = self.journal().status.available_version;
            if rejected == Some(release.manifest.payload.version.as_str())
                || (rejected.is_none()
                    && cached.as_deref() == Some(release.manifest.payload.version.as_str()))
            {
                return Err(
                    "此版本曾重启验证失败，已停止更新；等待修复后的新版本和新 Muse 证明".into(),
                );
            }
        }
        Ok(())
    }
    async fn download_attempt(&self, a: &Artifact, path: &Path, url: &str) -> Result<()> {
        let mut offset = fs::metadata(path).map(|m| m.len()).unwrap_or(0);
        if offset > a.size {
            fs::remove_file(path).map_err(|_| "缓存不可重置")?;
            offset = 0;
        }
        if offset == a.size {
            return Ok(());
        }
        let mut request = self
            .http()?
            .get(url)
            .header("Accept-Encoding", "identity");
        if offset > 0 {
            request = request.header("Range", format!("bytes={offset}-"));
        }
        let mut response = request
            .send()
            .await
            .map_err(|_| "下载连接失败 / 超时（保留断点）")?;
        if response.status() == 206 {
            let expected = format!("bytes {offset}-{} /{}", a.size - 1, a.size).replace(" /", "/");
            if response
                .headers()
                .get("content-range")
                .and_then(|v| v.to_str().ok())
                != Some(expected.as_str())
            {
                return Err("下载断点 Content-Range 不匹配".into());
            }
        } else if response.status() == 200 {
            offset = 0;
        } else {
            return Err(format!("下载失败：HTTP {}", response.status().as_u16()));
        }
        let mut file = OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(offset == 0)
            .append(offset > 0)
            .open(path)
            .map_err(|_| "缓存不可写")?;
        let mut received = offset;
        let mut saved = offset;
        while let Some(chunk) = response
            .chunk()
            .await
            .map_err(|_| "下载中断（保留断点，可重试）")?
        {
            if received + chunk.len() as u64 > a.size {
                return Err("下载超过声明大小".into());
            }
            file.write_all(&chunk).map_err(|_| "下载写入失败")?;
            received += chunk.len() as u64;
            if received - saved > 256 * 1024 || received == a.size {
                self.change(|j| j.status.downloaded = received)?;
                saved = received;
            }
        }
        file.sync_all().map_err(|_| "下载落盘失败")?;
        if received != a.size {
            return Err("下载不完整（保留断点，可重试）".into());
        }
        Ok(())
    }
}

#[cfg(test)]
mod transport_tests {
    use super::*;

    #[test]
    fn production_gate_matches_channel_rules() {
        assert!(is_production(PRODUCTION_UPDATE_ENDPOINT));
        assert!(!is_production("http://127.0.0.1:3481/stable.json"));
        // The official endpoint is the single production source; local test
        // channels are loopback only.
        assert_eq!(
            PRODUCTION_UPDATE_ENDPOINT,
            "https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json"
        );
    }

    #[test]
    fn user_message_maps_error_categories_to_one_sentence() {
        assert_eq!(
            user_message("GET https://x 失败：HTTP 404"),
            "未找到更新清单（可能尚未发布）"
        );
        assert_eq!(
            user_message("GET https://x 失败：HTTP 503"),
            "更新服务器暂时不可用"
        );
        assert_eq!(
            user_message("GET https://x 失败：无法建立连接: error sending request"),
            "无法连接更新服务器，请检查网络"
        );
        assert_eq!(
            user_message("GET https://x 失败：连接超时: operation timed out"),
            "检查更新超时，请稍后重试"
        );
        assert_eq!(
            user_message("平台缺包"),
            "当前平台暂无更新包"
        );
        assert_eq!(
            user_message("构件大小 / SHA-256 校验失败，已拒绝安装"),
            "下载文件校验失败，已删除重下"
        );
        assert_eq!(
            user_message("Muse 四项验证未全部通过，禁止推送"),
            "更新校验失败，已拒绝（联系发布者）"
        );
        // Every mapped message is a single sentence (no raw URL / status leak).
        for detail in ["HTTP 404", "HTTP 500", "无法建立连接", "超时", "平台缺包", "签名失败"] {
            let msg = user_message(detail);
            assert!(!msg.contains("http"), "leaked url in {msg}");
            assert!(!msg.contains("HTTP "), "leaked status in {msg}");
        }
    }

    #[test]
    fn log_update_appends_timestamped_detail() {
        let root = std::env::temp_dir().join(format!(
            "yanban-update-log-{}-{}",
            std::process::id(),
            crate::crypto::random_hex(6).unwrap()
        ));
        std::fs::create_dir_all(&root).unwrap();
        log_update(&root, "GET https://example/stable.json 失败：HTTP 500\nboom");
        log_update(&root, "second line");
        let text = std::fs::read_to_string(root.join("update.log")).unwrap();
        assert!(text.contains("GET https://example/stable.json 失败：HTTP 500"));
        assert!(text.contains("second line"));
        // Newlines inside a detail are flattened so each record is one line.
        assert_eq!(text.lines().count(), 2);
        std::fs::remove_dir_all(root).ok();
    }
}
