//! Simple, auditable release channel for the desktop shell (plan 7.2).
//!
//! Production reads the official GitHub Releases API. When the release ships
//! `update-stable.json` (the current signed format is supported), it is used
//! for notes/version and its signatures are verified. When the manifest asset
//! is absent, the official release asset list is used together with
//! `SHA256SUMS.txt`, which is the documented fallback for releases that missed
//! the manifest. Local drills use a loopback JSON manifest; production channels
//! always use official GitHub addresses with no third-party transport fallback.

use super::{
    gate::atomic_json,
    now_ms,
    protocol::{
        hash_bytes, hash_file, validate_production_url, validate_release, Release, ReleaseNotes,
        Trust,
    },
};
type Result<T, E = String> = std::result::Result<T, E>;
use serde::{Deserialize, Serialize};
use std::{
    fs,
    io::Write,
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex,
    },
    time::Duration,
};

pub const GITHUB_API_LATEST: &str =
    "https://api.github.com/repos/MrChen0210/yanban/releases/latest";
pub const PRODUCTION_MANIFEST: &str =
    "https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json";
pub const PRODUCTION_SUMS: &str =
    "https://github.com/MrChen0210/yanban/releases/latest/download/SHA256SUMS.txt";
pub const MAX_SETUP: u64 = 1024 * 1024 * 1024;
pub const MAX_MANIFEST_BYTES: usize = 512 * 1024;
pub const MAX_SUMS_BYTES: usize = 128 * 1024;

impl ReleaseNotes {
    pub fn is_empty(&self) -> bool {
        self.new.is_empty() && self.improved.is_empty() && self.fixed.is_empty()
    }
    pub fn plain_text(&self) -> String {
        let mut lines = Vec::new();
        for (label, items) in [
            ("新功能", &self.new),
            ("优化", &self.improved),
            ("修复", &self.fixed),
        ] {
            if items.is_empty() {
                continue;
            }
            lines.push(format!("{label}："));
            for item in items {
                lines.push(format!("· {item}"));
            }
        }
        lines.join("\n")
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SimpleAsset {
    pub name: String,
    pub url: String,
    pub size: u64,
    #[serde(default)]
    pub sha256: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SimpleManifest {
    pub schema_version: u32,
    pub version: String,
    #[serde(default)]
    pub published_at: String,
    #[serde(default)]
    pub release_notes: ReleaseNotes,
    #[serde(default)]
    pub full_changelog_url: String,
    pub windows: SimpleAsset,
    #[serde(default)]
    pub sha256sums_url: String,
}

fn is_hex64(value: &str) -> bool {
    value.len() == 64 && value.bytes().all(|b| b.is_ascii_hexdigit())
}

fn validate_notes(notes: &ReleaseNotes) -> Result<(), String> {
    let mut total = 0usize;
    for item in notes
        .new
        .iter()
        .chain(notes.improved.iter())
        .chain(notes.fixed.iter())
    {
        let text = item.trim();
        if text.is_empty() || text.chars().count() > 500 || text.chars().any(char::is_control) {
            return Err("更新日志条目无效".into());
        }
        total += text.len();
    }
    if total > 32 * 1024 || notes.new.len() + notes.improved.len() + notes.fixed.len() > 100 {
        return Err("更新日志内容过长".into());
    }
    Ok(())
}

fn is_loopback_http(value: &str) -> bool {
    reqwest::Url::parse(value).ok().is_some_and(|url| {
        url.scheme() == "http"
            && matches!(url.host_str(), Some("127.0.0.1" | "localhost" | "[::1]" | "::1"))
            && url.username().is_empty()
            && url.password().is_none()
            && url.fragment().is_none()
    })
}

pub fn validate_asset_url(value: &str, environment: &str) -> Result<(), String> {
    if environment == "local-test" {
        if is_loopback_http(value) {
            return Ok(());
        }
        return Err("本地测试更新地址必须为回环 HTTP".into());
    }
    validate_production_url(value).or_else(|_| {
        let url = reqwest::Url::parse(value).map_err(|_| "更新地址无效")?;
        let ok = url.scheme() == "https"
            && url.host_str() == Some("api.github.com")
            && url.username().is_empty()
            && url.password().is_none()
            && url.fragment().is_none()
            && url
                .path()
                .starts_with("/repos/MrChen0210/yanban/releases/assets/");
        if ok {
            Ok(())
        } else {
            Err("正式更新地址必须为 GitHub 官方 Release / API 地址".into())
        }
    })
}

pub fn parse_simple_manifest(bytes: &[u8], environment: &str) -> Result<SimpleManifest, String> {
    let manifest: SimpleManifest =
        serde_json::from_slice(bytes).map_err(|_| "更新清单格式错误".to_string())?;
    if manifest.schema_version != 1 {
        return Err("更新清单版本不受支持".into());
    }
    if semver::Version::parse(&manifest.version).is_err() {
        return Err("更新清单版本号无效".into());
    }
    if manifest.windows.name.trim().is_empty()
        || manifest.windows.size == 0
        || manifest.windows.size > MAX_SETUP
        || !manifest.windows.name.to_ascii_lowercase().ends_with(".exe")
    {
        return Err("更新安装包信息无效".into());
    }
    if !manifest.windows.sha256.is_empty() && !is_hex64(&manifest.windows.sha256) {
        return Err("更新安装包哈希格式无效".into());
    }
    validate_asset_url(&manifest.windows.url, environment)?;
    if !manifest.sha256sums_url.is_empty() {
        validate_asset_url(&manifest.sha256sums_url, environment)?;
    }
    validate_notes(&manifest.release_notes)?;
    if !manifest.full_changelog_url.is_empty() && !is_loopback_http(&manifest.full_changelog_url) {
        validate_production_url(&manifest.full_changelog_url)
            .map_err(|_| "完整更新日志地址无效".to_string())?;
    }
    Ok(manifest)
}

/// Parse a `SHA256SUMS.txt` line for `file_name` (GNU or BSD `*` prefix).
pub fn parse_sha256sums(text: &str, file_name: &str) -> Option<String> {
    for line in text.lines() {
        let line = line.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        let mut parts = line.split_whitespace();
        let Some(hash) = parts.next() else { continue };
        let Some(name) = parts.next() else { continue };
        let name = name.trim_start_matches('*');
        if name == file_name && is_hex64(hash) {
            return Some(hash.to_ascii_lowercase());
        }
    }
    None
}

pub fn verify_sha256(path: &Path, expected: &str) -> Result<(), String> {
    if !is_hex64(expected) {
        return Err("SHA256SUMS 中的校验和格式无效".into());
    }
    let actual = hash_file(path)?;
    if actual.eq_ignore_ascii_case(expected) {
        Ok(())
    } else {
        Err("更新包校验失败：SHA-256 不匹配，已拒绝安装".into())
    }
}

/// Convert release-note markdown text into the three What's New sections.
pub fn notes_from_text(text: &str) -> ReleaseNotes {
    let mut notes = ReleaseNotes::default();
    let mut section = 0u8;
    for raw in text.lines() {
        let line = raw.trim();
        if line.is_empty() {
            continue;
        }
        if line.starts_with('#') {
            let heading = line.trim_start_matches('#').trim();
            if heading.contains("新功能") || heading.contains("新增") || heading.contains("重点") {
                section = 1;
            } else if heading.contains("优化") || heading.contains("改进") {
                section = 2;
            } else if heading.contains("修复") {
                section = 3;
            } else if heading.contains("资产")
                || heading.contains("校验")
                || heading.contains("验证")
                || heading.contains("状态说明")
                || heading.contains("已知限制")
                || heading.contains("安装说明")
                || heading.contains("协议")
            {
                // 状态/限制/安装/协议不是修复项，不进 What's New 的修复栏
                section = 0;
            }
            continue;
        }
        let bullet = line
            .strip_prefix("- ")
            .or_else(|| line.strip_prefix("* "))
            .or_else(|| line.strip_prefix("• "))
            .unwrap_or(line)
            .trim();
        if bullet.is_empty() {
            continue;
        }
        let target = match section {
            2 => &mut notes.improved,
            3 => &mut notes.fixed,
            1 => &mut notes.new,
            _ => continue,
        };
        if target.len() < 40 {
            target.push(bullet.to_string());
        }
    }
    if notes.is_empty() {
        if let Some(first) = text
            .lines()
            .map(str::trim)
            .find(|line| !line.is_empty() && !line.starts_with('#'))
        {
            notes.new.push(first.to_string());
        }
    }
    notes
}

pub fn should_show_whats_new(pending_version: &str, current: &str, dismissed: &str) -> bool {
    pending_version == current && pending_version != dismissed
}

pub fn release_date_from_ms(ms: u64) -> String {
    chrono::DateTime::<chrono::Utc>::from_timestamp_millis(ms as i64)
        .map(|date| date.format("%Y-%m-%d").to_string())
        .unwrap_or_default()
}

fn file_name_of(url: &str) -> Option<String> {
    reqwest::Url::parse(url)
        .ok()?
        .path_segments()?
        .last()
        .map(str::to_string)
}

fn classify_network(error: &reqwest::Error) -> String {
    if error.is_timeout() {
        "网络连接超时".into()
    } else if error.is_connect() {
        "网络连接失败（断网或代理不可用）".into()
    } else {
        "网络错误".into()
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum AutoPhase {
    Idle,
    Checking,
    Latest,
    Available,
    Downloading,
    Verifying,
    PendingRestart,
    Installing,
    Complete,
    Failed,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct AutoStatus {
    pub current_version: String,
    pub channel: String,
    pub platform: String,
    pub phase: AutoPhase,
    pub available_version: Option<String>,
    pub downloaded: u64,
    pub total: u64,
    pub release_notes: String,
    pub notes: ReleaseNotes,
    pub published_at: String,
    pub full_changelog_url: String,
    pub error: Option<String>,
    pub error_kind: Option<String>,
    pub automatic: bool,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct AutoConfig {
    pub endpoint: String,
    #[serde(default = "default_environment")]
    pub environment: String,
}

fn default_environment() -> String {
    "production".into()
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct PendingWhatsNew {
    pub version: String,
    pub published_at: String,
    pub notes: ReleaseNotes,
    pub full_changelog_url: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct PreparedRelease {
    pub version: String,
    pub notes: ReleaseNotes,
    pub release_notes_text: String,
    pub published_at: String,
    pub full_changelog_url: String,
    pub setup_name: String,
    pub setup_size: u64,
    pub setup_urls: Vec<String>,
    pub sums_urls: Vec<String>,
    pub sha256: Option<String>,
    /// Present when the release shipped a signed `update-stable.json`.
    pub signed: Option<Release>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
struct Journal {
    status: AutoStatus,
    release: Option<PreparedRelease>,
}

struct Busy<'a>(&'a AtomicBool);

impl Drop for Busy<'_> {
    fn drop(&mut self) {
        self.0.store(false, Ordering::SeqCst);
    }
}

#[derive(Clone, Debug)]
pub enum ProxySetting {
    Direct,
    System,
    Manual(String),
}

struct FetchError {
    kind: &'static str,
    message: String,
}

impl FetchError {
    fn new(kind: &'static str, message: impl Into<String>) -> Self {
        Self {
            kind,
            message: message.into(),
        }
    }
}

pub struct AutoUpdater {
    pub root: PathBuf,
    pub config: Option<AutoConfig>,
    platform: String,
    journal: Mutex<Journal>,
    busy: AtomicBool,
}

impl AutoUpdater {
    pub fn open(
        root: PathBuf,
        config: Option<AutoConfig>,
        platform: &str,
        current: &str,
    ) -> Result<Arc<Self>> {
        semver::Version::parse(current).map_err(|_| "当前版本号无效")?;
        fs::create_dir_all(&root).map_err(|_| "无法创建更新缓存")?;
        if let Some(config) = &config {
            if config.environment == "local-test" {
                if !is_loopback_http(&config.endpoint) {
                    return Err("本地测试更新清单必须为回环 HTTP".into());
                }
            } else if config.environment != "production" {
                return Err("更新环境无效".into());
            }
        }
        let state_path = root.join("state-v2.json");
        let mut journal: Journal = if state_path.exists() {
            serde_json::from_slice(&fs::read(&state_path).map_err(|_| "更新日志不可读")?)
                .unwrap_or_else(|_| Self::fresh(current, platform, config.is_some()))
        } else {
            Self::fresh(current, platform, config.is_some())
        };
        if journal.status.platform != platform {
            journal = Self::fresh(current, platform, config.is_some());
        }
        journal.status.current_version = current.into();
        journal.status.automatic = config.is_some();
        journal.status.downloaded = 0;
        if matches!(
            journal.status.phase,
            AutoPhase::Checking | AutoPhase::Downloading | AutoPhase::Verifying
        ) {
            journal.status.phase = AutoPhase::Failed;
            journal.status.error = Some("上次检查或下载被中断，可重新检查".into());
            journal.status.error_kind = Some("interrupted".into());
        }
        if journal.status.phase == AutoPhase::Installing {
            if journal.status.available_version.as_deref() == Some(current) {
                journal.status.phase = AutoPhase::Complete;
                journal.status.available_version = None;
                journal.status.error = None;
                journal.status.error_kind = None;
            } else {
                // The previous install attempt never landed (helper failed,
                // UAC declined, power loss). Leaving Installing in place
                // wedges the updater forever: check() early-returns and the
                // UI has no retry path. Recover to a retryable state.
                let artifact_ok = journal.release.as_ref().is_some_and(|release| {
                    release.sha256.as_deref().is_some_and(|expected| {
                        verify_sha256(&root.join("setup.part"), expected).is_ok()
                            || verify_sha256(&root.join("setup.exe"), expected).is_ok()
                    })
                });
                if artifact_ok {
                    let size = journal
                        .release
                        .as_ref()
                        .map(|release| release.setup_size)
                        .unwrap_or(0);
                    journal.status.phase = AutoPhase::PendingRestart;
                    journal.status.downloaded = size;
                    journal.status.total = size;
                    journal.status.error = Some("上次重启更新未完成，可点击重试".into());
                    journal.status.error_kind = Some("interrupted".into());
                } else {
                    journal.status.phase = AutoPhase::Failed;
                    journal.status.error = Some("上次重启更新未完成，可重新下载".into());
                    journal.status.error_kind = Some("interrupted".into());
                }
            }
        }
        if journal.status.phase == AutoPhase::Complete {
            journal.status.available_version = None;
        }
        let updater = Arc::new(Self {
            root,
            config,
            platform: platform.into(),
            journal: Mutex::new(journal),
            busy: AtomicBool::new(false),
        });
        updater.persist()?;
        Ok(updater)
    }

    fn fresh(current: &str, platform: &str, automatic: bool) -> Journal {
        Journal {
            status: AutoStatus {
                current_version: current.into(),
                channel: crate::UPDATE_CHANNEL.into(),
                platform: platform.into(),
                phase: AutoPhase::Idle,
                available_version: None,
                downloaded: 0,
                total: 0,
                release_notes: String::new(),
                notes: ReleaseNotes::default(),
                published_at: String::new(),
                full_changelog_url: String::new(),
                error: None,
                error_kind: None,
                automatic,
            },
            release: None,
        }
    }

    pub fn status(&self) -> AutoStatus {
        self.journal.lock().unwrap_or_else(|e| e.into_inner()).status.clone()
    }

    fn journal(&self) -> Journal {
        self.journal.lock().unwrap_or_else(|e| e.into_inner()).clone()
    }

    fn persist(&self) -> Result<()> {
        let journal = self.journal();
        atomic_json(&self.root.join("state-v2.json"), &journal)
    }

    fn edit(&self, f: impl FnOnce(&mut Journal)) -> Result<()> {
        {
            let mut journal = self
                .journal
                .lock()
                .map_err(|_| "更新状态不可用".to_string())?;
            f(&mut journal);
        }
        self.persist()
    }

    pub fn fail(&self, kind: &str, message: impl Into<String>) {
        let message = message.into();
        let _ = self.edit(|journal| {
            journal.status.phase = AutoPhase::Failed;
            journal.status.error = Some(message);
            journal.status.error_kind = Some(kind.into());
            journal.status.downloaded = 0;
        });
    }

    fn acquire(&self) -> Result<Busy<'_>> {
        self.busy
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .map_err(|_| "更新正在进行".to_string())?;
        Ok(Busy(&self.busy))
    }

    fn client(&self, proxy: &ProxySetting) -> Result<reqwest::Client> {
        let mut builder = reqwest::Client::builder()
            .connect_timeout(Duration::from_secs(10))
            .timeout(Duration::from_secs(180))
            .user_agent(format!("yanban-updater/{}", crate::VERSION))
            .redirect(reqwest::redirect::Policy::custom(|attempt| {
                if attempt.previous().len() > 8 {
                    return attempt.error("重定向次数过多");
                }
                let allowed = attempt.url().scheme() == "https"
                    && attempt
                        .url()
                        .host_str()
                        .is_some_and(|host| {
                            host == "github.com"
                                || host == "api.github.com"
                                || host.ends_with(".githubusercontent.com")
                                || host == "objects.githubusercontent.com"
                        });
                if allowed {
                    attempt.follow()
                } else {
                    attempt.error("禁止的更新重定向")
                }
            }));
        match proxy {
            ProxySetting::Direct => {
                builder = builder.no_proxy();
            }
            ProxySetting::System => {}
            ProxySetting::Manual(url) => {
                let url = url.trim();
                if !url.is_empty() {
                    builder = builder.proxy(
                        reqwest::Proxy::all(url).map_err(|_| "代理地址无效".to_string())?,
                    );
                }
            }
        }
        builder.build().map_err(|_| "更新网络初始化失败".into())
    }

    async fn fetch_bytes(
        &self,
        proxy: &ProxySetting,
        url: &str,
        max: usize,
        accept: &str,
    ) -> Result<Vec<u8>, FetchError> {
        let response = self
            .client(proxy)
            .map_err(|e| FetchError::new("network", e))?
            .get(url)
            .header("Accept", accept)
            .send()
            .await
            .map_err(|error| FetchError::new("network", classify_network(&error)))?;
        let status = response.status();
        if status == reqwest::StatusCode::NOT_FOUND {
            return Err(FetchError::new(
                "manifest_missing",
                format!("更新清单缺失（HTTP 404）：{url}"),
            ));
        }
        if !status.is_success() {
            return Err(FetchError::new(
                "network",
                format!("更新服务器返回 HTTP {}", status.as_u16()),
            ));
        }
        let mut bytes = Vec::new();
        let mut response = response;
        while let Some(chunk) = response
            .chunk()
            .await
            .map_err(|_| FetchError::new("network", "读取更新响应中断"))?
        {
            if bytes.len() + chunk.len() > max {
                return Err(FetchError::new("manifest_invalid", "更新响应过大"));
            }
            bytes.extend_from_slice(&chunk);
        }
        Ok(bytes)
    }

    async fn fetch_text(
        &self,
        proxy: &ProxySetting,
        url: &str,
        max: usize,
    ) -> Result<String, FetchError> {
        let bytes = self.fetch_bytes(proxy, url, max, "text/plain").await?;
        String::from_utf8(bytes)
            .map_err(|_| FetchError::new("manifest_invalid", "更新响应不是 UTF-8 文本"))
    }

    async fn fetch_release(
        &self,
        proxy: &ProxySetting,
    ) -> Result<PreparedRelease, FetchError> {
        let config = self
            .config
            .as_ref()
            .ok_or_else(|| FetchError::new("disabled", "尚未配置更新通道"))?;
        if config.environment == "local-test" {
            let bytes = self
                .fetch_bytes(
                    proxy,
                    &config.endpoint,
                    MAX_MANIFEST_BYTES,
                    "application/json",
                )
                .await?;
            let manifest = parse_simple_manifest(&bytes, "local-test")
                .map_err(|e| FetchError::new("manifest_invalid", e))?;
            let sums_url = if manifest.sha256sums_url.is_empty() {
                sibling_url(&config.endpoint, "SHA256SUMS.txt")
            } else {
                manifest.sha256sums_url.clone()
            };
            return Ok(PreparedRelease {
                version: manifest.version,
                notes: manifest.release_notes.clone(),
                release_notes_text: manifest.release_notes.plain_text(),
                published_at: manifest.published_at,
                full_changelog_url: manifest.full_changelog_url,
                setup_name: manifest.windows.name,
                setup_size: manifest.windows.size,
                setup_urls: vec![manifest.windows.url],
                sums_urls: vec![sums_url],
                sha256: (!manifest.windows.sha256.is_empty()).then_some(manifest.windows.sha256),
                signed: None,
            });
        }
        // Production: official GitHub Releases API first. If it is temporarily
        // unavailable, try the canonical /latest/download manifest once.
        match self.fetch_github_release(proxy).await {
            Ok(release) => Ok(release),
            Err(api_error) => {
                let direct = self
                    .fetch_bytes(proxy, PRODUCTION_MANIFEST, MAX_MANIFEST_BYTES, "application/json")
                    .await;
                match direct {
                    Ok(bytes) => self
                        .release_from_bytes(
                            proxy,
                            &bytes,
                            None,
                            vec![PRODUCTION_SUMS.to_string()],
                        )
                        .await
                        .map_err(|error| {
                            if error.kind == "manifest_invalid" && api_error.kind == "network" {
                                FetchError::new("manifest_invalid", error.message)
                            } else {
                                error
                            }
                        }),
                    Err(direct_error) => {
                        if direct_error.kind == "manifest_missing" || api_error.kind == "network" {
                            Err(direct_error)
                        } else {
                            Err(api_error)
                        }
                    }
                }
            }
        }
    }

    async fn fetch_github_release(
        &self,
        proxy: &ProxySetting,
    ) -> Result<PreparedRelease, FetchError> {
        let bytes = self
            .fetch_bytes(proxy, GITHUB_API_LATEST, 1024 * 1024, "application/vnd.github+json")
            .await?;
        let release: ApiRelease = serde_json::from_slice(&bytes)
            .map_err(|_| FetchError::new("manifest_invalid", "GitHub Release 响应格式错误"))?;
        let version = release
            .tag_name
            .trim()
            .trim_start_matches('v')
            .to_string();
        semver::Version::parse(&version)
            .map_err(|_| FetchError::new("manifest_invalid", "GitHub Release 标签版本号无效"))?;
        let setup = release
            .assets
            .iter()
            .find(|asset| {
                let name = asset.name.to_ascii_lowercase();
                name.ends_with(".exe") && name.contains("setup")
            })
            .or_else(|| {
                release
                    .assets
                    .iter()
                    .find(|asset| asset.name.to_ascii_lowercase().ends_with(".exe"))
            })
            .ok_or_else(|| {
                FetchError::new(
                    "manifest_missing",
                    "GitHub Release 资产列表缺少 Windows setup 安装包",
                )
            })?;
        if setup.size == 0 || setup.size > MAX_SETUP {
            return Err(FetchError::new("manifest_invalid", "安装包大小无效"));
        }
        let sums = release
            .assets
            .iter()
            .find(|asset| asset.name.eq_ignore_ascii_case("SHA256SUMS.txt"));
        let manifest_asset = release
            .assets
            .iter()
            .find(|asset| asset.name.eq_ignore_ascii_case("update-stable.json"));
        let mut setup_urls = vec![setup.url.clone()];
        if !setup.browser_download_url.is_empty() {
            setup_urls.push(setup.browser_download_url.clone());
        }
        let sums_urls = sums
            .map(|asset| {
                let mut urls = vec![asset.url.clone()];
                if !asset.browser_download_url.is_empty() {
                    urls.push(asset.browser_download_url.clone());
                }
                urls
            })
            .unwrap_or_else(|| vec![PRODUCTION_SUMS.to_string()]);
        let release_page = format!(
            "https://github.com/MrChen0210/yanban/releases/tag/{}",
            release.tag_name.trim()
        );
        if let Some(manifest_asset) = manifest_asset {
            let bytes = self
                .fetch_bytes(
                    proxy,
                    &manifest_asset.url,
                    MAX_MANIFEST_BYTES,
                    "application/octet-stream",
                )
                .await?;
            return self
                .release_from_bytes(proxy, &bytes, Some(&release), sums_urls.clone())
                .await
                .map_err(|error| {
                    FetchError::new("manifest_invalid", format!("更新清单校验失败：{}", error.message))
                });
        }
        // Root-cause fix for releases that missed update-stable.json: use the
        // official asset list plus SHA256SUMS.txt. The release body supplies the
        // What's New text and the tag supplies the version.
        let sums = sums.ok_or_else(|| {
            FetchError::new(
                "checksum_missing",
                "GitHub Release 缺少 SHA256SUMS.txt，无法校验安装包",
            )
        })?;
        let sums_text = self
            .fetch_text(proxy, &sums.url, MAX_SUMS_BYTES)
            .await?;
        let sha256 = parse_sha256sums(&sums_text, &setup.name).ok_or_else(|| {
            FetchError::new(
                "checksum_missing",
                format!("SHA256SUMS.txt 中缺少 {}", setup.name),
            )
        })?;
        let notes = notes_from_text(release.body.as_deref().unwrap_or_default());
        let published_at = release
            .published_at
            .as_deref()
            .and_then(|value| value.get(..10))
            .unwrap_or_default()
            .to_string();
        Ok(PreparedRelease {
            version,
            notes: notes.clone(),
            release_notes_text: notes.plain_text(),
            published_at,
            full_changelog_url: release_page,
            setup_name: setup.name.clone(),
            setup_size: setup.size,
            setup_urls,
            sums_urls,
            sha256: Some(sha256),
            signed: None,
        })
    }

    async fn release_from_bytes(
        &self,
        proxy: &ProxySetting,
        bytes: &[u8],
        api: Option<&ApiRelease>,
        sums_urls: Vec<String>,
    ) -> Result<PreparedRelease, FetchError> {
        let mut legacy_error: Option<String> = None;
        if let Ok(release) = serde_json::from_slice::<Release>(bytes) {
            let trust: Trust = super::client::production_config().trust;
            match validate_release(&release, &trust, now_ms(), false) {
                Ok(()) => {
                let manifest = &release.manifest.payload;
                let artifact = manifest
                    .artifacts
                    .get("windows")
                    .ok_or_else(|| FetchError::new("manifest_invalid", "更新清单缺少 Windows 安装包"))?;
                let artifact_name = file_name_of(&artifact.url).unwrap_or_default();
                let mut urls = Vec::new();
                let mut name = artifact_name.clone();
                let mut size = artifact.size;
                if let Some(api) = api {
                    let asset = api
                        .assets
                        .iter()
                        .find(|asset| asset.name == artifact_name)
                        .or_else(|| {
                            api.assets.iter().find(|asset| {
                                let lower = asset.name.to_ascii_lowercase();
                                lower.ends_with(".exe") && lower.contains("setup")
                            })
                        });
                    if let Some(asset) = asset {
                        name = asset.name.clone();
                        size = asset.size;
                        urls.push(asset.url.clone());
                        if !asset.browser_download_url.is_empty() {
                            urls.push(asset.browser_download_url.clone());
                        }
                    }
                }
                urls.push(artifact.url.clone());
                let notes = manifest
                    .release_notes_sections
                    .clone()
                    .unwrap_or_else(|| notes_from_text(&manifest.release_notes));
                let full = manifest
                    .full_changelog_url
                    .clone()
                    .filter(|value| !value.trim().is_empty())
                    .unwrap_or_else(|| {
                        format!(
                            "https://github.com/MrChen0210/yanban/releases/tag/v{}",
                            manifest.version
                        )
                    });
                return Ok(PreparedRelease {
                    version: manifest.version.clone(),
                    notes: notes.clone(),
                    release_notes_text: if notes.is_empty() {
                        manifest.release_notes.clone()
                    } else {
                        notes.plain_text()
                    },
                    published_at: release_date_from_ms(manifest.published_at_ms),
                    full_changelog_url: full,
                    setup_name: name,
                    setup_size: size,
                    setup_urls: urls,
                    sums_urls,
                    sha256: Some(artifact.sha256.clone()),
                    signed: Some(release),
                });
                }
                Err(error) => legacy_error = Some(error),
            }
        }
        if let Some(error) = legacy_error {
            return Err(FetchError::new(
                "manifest_invalid",
                format!("更新清单签名校验失败：{error}"),
            ));
        }
        let manifest = parse_simple_manifest(bytes, "production")
            .map_err(|error| FetchError::new("manifest_invalid", error))?;
        if let Some(api) = api {
            let asset = api
                .assets
                .iter()
                .find(|asset| asset.name == manifest.windows.name);
            let mut urls = Vec::new();
            let mut size = manifest.windows.size;
            if let Some(asset) = asset {
                size = asset.size;
                urls.push(asset.url.clone());
                if !asset.browser_download_url.is_empty() {
                    urls.push(asset.browser_download_url.clone());
                }
            }
            urls.push(manifest.windows.url.clone());
            return Ok(PreparedRelease {
                version: manifest.version,
                notes: manifest.release_notes.clone(),
                release_notes_text: manifest.release_notes.plain_text(),
                published_at: manifest.published_at,
                full_changelog_url: manifest.full_changelog_url,
                setup_name: manifest.windows.name,
                setup_size: size,
                setup_urls: urls,
                sums_urls,
                sha256: (!manifest.windows.sha256.is_empty()).then_some(manifest.windows.sha256),
                signed: None,
            });
        }
        let _ = proxy;
        Err(FetchError::new(
            "manifest_invalid",
            "更新清单格式错误或签名校验失败",
        ))
    }

    pub async fn check(&self, proxy: &ProxySetting) -> Result<AutoStatus, String> {
        let _busy = self.acquire()?;
        if matches!(
            self.status().phase,
            AutoPhase::Installing | AutoPhase::PendingRestart
        ) {
            return Ok(self.status());
        }
        let _ = self.edit(|journal| {
            journal.status.phase = AutoPhase::Checking;
            journal.status.error = None;
            journal.status.error_kind = None;
        });
        match self.fetch_release(proxy).await {
            Ok(release) => {
                let current = self.status().current_version;
                let is_new = crate::update::protocol::newer(&release.version, &current)
                    .map_err(|e| {
                        self.fail("manifest_invalid", e.clone());
                        e
                    })?;
                let _ = self.edit(|journal| {
                    journal.status.phase = if is_new {
                        AutoPhase::Available
                    } else {
                        AutoPhase::Latest
                    };
                    journal.status.available_version =
                        is_new.then(|| release.version.clone());
                    journal.status.total = release.setup_size;
                    journal.status.downloaded = 0;
                    journal.status.release_notes = release.release_notes_text.clone();
                    journal.status.notes = release.notes.clone();
                    journal.status.published_at = release.published_at.clone();
                    journal.status.full_changelog_url = release.full_changelog_url.clone();
                    journal.status.error = None;
                    journal.status.error_kind = None;
                    journal.release = Some(release);
                });
                Ok(self.status())
            }
            Err(error) => {
                self.fail(error.kind, &error.message);
                Err(error.message)
            }
        }
    }

    pub async fn download(&self, proxy: &ProxySetting) -> Result<AutoStatus, String> {
        let _busy = self.acquire()?;
        let result = self.download_inner(proxy).await;
        if let Err(message) = &result {
            if let Ok(journal) = self.journal.lock().map(|j| j.status.error_kind.clone()) {
                let kind = journal.unwrap_or_else(|| {
                    if message.contains("校验") || message.contains("SHA-256") {
                        "checksum_mismatch".into()
                    } else if message.contains("SHA256SUMS") {
                        "checksum_missing".into()
                    } else if message.contains("下载")
                        || message.contains("连接")
                        || message.contains("中断")
                    {
                        "network".into()
                    } else {
                        "download".into()
                    }
                });
                self.fail(&kind, message.clone());
            }
        }
        result
    }

    async fn download_inner(&self, proxy: &ProxySetting) -> Result<AutoStatus, String> {
        let release = self
            .journal()
            .release
            .ok_or_else(|| "请先检查更新".to_string())?;
        if !crate::update::protocol::newer(&release.version, &self.status().current_version)
            .unwrap_or(false)
        {
            return Err("已是最新版本".into());
        }
        let _ = self.edit(|journal| {
            journal.status.phase = AutoPhase::Downloading;
            journal.status.error = None;
            journal.status.error_kind = None;
            journal.status.downloaded = 0;
        });
        let mut sums_error = None;
        let mut expected: Option<String> = None;
        for url in &release.sums_urls {
            match self.fetch_text(proxy, url, MAX_SUMS_BYTES).await {
                Ok(text) => {
                    expected = parse_sha256sums(&text, &release.setup_name);
                    if expected.is_none() {
                        sums_error = Some(format!(
                            "SHA256SUMS.txt 中缺少 {}",
                            release.setup_name
                        ));
                    }
                    break;
                }
                Err(error) => sums_error = Some(error.message),
            }
        }
        let expected = expected.ok_or_else(|| {
            let message = sums_error.unwrap_or_else(|| "SHA256SUMS.txt 不可用".into());
            String::from(message)
        })?;
        if let Some(declared) = &release.sha256 {
            if !declared.eq_ignore_ascii_case(&expected) {
                let message = "更新清单与 SHA256SUMS.txt 的校验和不一致，已拒绝安装".to_string();
                let _ = self.edit(|journal| {
                    journal.status.error_kind = Some("checksum_mismatch".into());
                });
                return Err(message);
            }
        }
        let path = self.partial_path();
        // Leftover .part from an interrupted attempt is discarded and fetched
        // again: an incomplete temporary file is never reused as an installer.
        if path.exists() {
            let _ = fs::remove_file(&path);
        }
        let mut last_error = String::new();
        let mut downloaded = false;
        for url in &release.setup_urls {
            match self
                .stream_download(proxy, url, &path, release.setup_size)
                .await
            {
                Ok(()) => {
                    downloaded = true;
                    break;
                }
                Err(message) => last_error = message,
            }
        }
        if !downloaded {
            return Err(if last_error.is_empty() {
                "更新包下载失败".into()
            } else {
                last_error
            });
        }
        let _ = self.edit(|journal| journal.status.phase = AutoPhase::Verifying);
        if let Err(error) = verify_sha256(&path, &expected) {
            let _ = fs::remove_file(&path);
            let _ = self.edit(|journal| {
                journal.status.error_kind = Some("checksum_mismatch".into());
            });
            return Err(error);
        }
        if let Some(signed) = &release.signed {
            let trust = super::client::production_config().trust;
            if let Err(error) = validate_release(signed, &trust, now_ms(), false) {
                let _ = fs::remove_file(&path);
                return Err(format!("更新签名校验失败：{error}"));
            }
        }
        let final_path = self.final_artifact_path();
        if final_path.exists() {
            let _ = fs::remove_file(&final_path);
        }
        fs::rename(&path, &final_path)
            .map_err(|_| "安装包改名失败，点重试继续".to_string())?;
        let _ = self.edit(|journal| {
            journal.status.phase = AutoPhase::PendingRestart;
            journal.status.downloaded = release.setup_size;
            journal.status.total = release.setup_size;
            if let Some(release) = journal.release.as_mut() {
                release.sha256 = Some(expected.clone());
            }
        });
        Ok(self.status())
    }

    async fn stream_download(
        &self,
        proxy: &ProxySetting,
        url: &str,
        path: &Path,
        total: u64,
    ) -> Result<(), String> {
        let mut response = self
            .client(proxy)?
            .get(url)
            .header("Accept", "application/octet-stream")
            .send()
            .await
            .map_err(|error| classify_network(&error))?;
        if !response.status().is_success() {
            return Err(format!("下载失败：HTTP {}", response.status().as_u16()));
        }
        if let Some(length) = response.content_length() {
            if length != total {
                return Err(format!(
                    "更新包大小与清单不一致（服务器 {length} 字节，清单 {total} 字节），已停止下载"
                ));
            }
        }
        let mut file = fs::File::create(path).map_err(|_| "更新缓存不可写")?;
        let mut received = 0u64;
        let mut saved = 0u64;
        while let Some(chunk) = response
            .chunk()
            .await
            .map_err(|_| "下载中断，点重试继续")?
        {
            if received + chunk.len() as u64 > total {
                return Err("下载超过清单声明大小，已停止下载".into());
            }
            file.write_all(&chunk).map_err(|_| "下载写入失败，点重试继续")?;
            received += chunk.len() as u64;
            if received - saved >= 256 * 1024 || received == total {
                let _ = self.edit(|journal| journal.status.downloaded = received);
                saved = received;
            }
        }
        file.sync_all().map_err(|_| "下载落盘失败，点重试继续")?;
        if received != total {
            return Err(format!(
                "下载没完成（已收到 {received} / {total} 字节），点重试继续"
            ));
        }
        Ok(())
    }

    pub fn artifact_path(&self) -> PathBuf {
        self.partial_path()
    }

    fn partial_path(&self) -> PathBuf {
        self.root.join("setup.part")
    }

    fn final_artifact_path(&self) -> PathBuf {
        self.root.join("setup.exe")
    }

    pub fn validated_artifact(&self) -> Result<(PreparedRelease, PathBuf), String> {
        let journal = self.journal();
        if journal.status.phase != AutoPhase::PendingRestart {
            return Err("更新尚未完成校验，请等待下载完成后重试".into());
        }
        let release = journal.release.ok_or("没有待安装更新")?;
        let expected = release.sha256.as_deref().ok_or("缺少已校验的 SHA-256")?;
        let final_path = self.final_artifact_path();
        if final_path.is_file() {
            if verify_sha256(&final_path, expected).is_ok() {
                return Ok((release, final_path));
            }
            let _ = fs::remove_file(&final_path);
        }
        let part = self.partial_path();
        if !part.is_file() {
            return Err("安装包尚未下载完成，点重试继续下载".into());
        }
        verify_sha256(&part, expected)?;
        if final_path.exists() {
            fs::remove_file(&final_path).map_err(|_| "旧安装包无法替换，点重试继续")?;
        }
        fs::rename(&part, &final_path).map_err(|_| "安装包改名失败，点重试继续")?;
        Ok((release, final_path))
    }

    pub fn mark_installing(&self) -> Result<(), String> {
        self.edit(|journal| {
            journal.status.phase = AutoPhase::Installing;
            journal.status.error = None;
            journal.status.error_kind = None;
        })
    }

    /// Record why the last restart-update failed while keeping the
    /// downloaded artifact retryable (PendingRestart), so the UI can show
    /// the reason instead of a bare restart icon.
    pub fn note_install_failure(&self, message: &str) {
        if message.is_empty() {
            return;
        }
        let message = message.to_string();
        let _ = self.edit(|journal| {
            if journal.status.phase == AutoPhase::PendingRestart
                || journal.status.phase == AutoPhase::Failed
            {
                journal.status.error = Some(message);
                journal.status.error_kind = Some("install_failed".into());
            }
        });
    }

    pub fn change_phase_pending(&self) -> Result<(), String> {
        self.edit(|journal| {
            journal.status.phase = AutoPhase::PendingRestart;
        })
    }

    pub fn pending_whats_new_path(&self) -> PathBuf {
        self.root.join("pending-whatsnew.json")
    }

    pub fn write_pending_whats_new(&self, release: &PreparedRelease) -> Result<(), String> {
        let pending = PendingWhatsNew {
            version: release.version.clone(),
            published_at: release.published_at.clone(),
            notes: release.notes.clone(),
            full_changelog_url: release.full_changelog_url.clone(),
        };
        atomic_json(&self.pending_whats_new_path(), &pending)
    }

    pub fn pending_whats_new(&self) -> Option<PendingWhatsNew> {
        let bytes = fs::read(self.pending_whats_new_path()).ok()?;
        serde_json::from_slice(&bytes).ok()
    }

    pub fn whatsinfo(&self, dismissed: &str) -> Option<PendingWhatsNew> {
        let pending = self.pending_whats_new()?;
        if should_show_whats_new(
            &pending.version,
            &self.status().current_version,
            dismissed,
        ) {
            Some(pending)
        } else {
            None
        }
    }
}

fn sibling_url(base: &str, file: &str) -> String {
    let mut url = reqwest::Url::parse(base).ok();
    if let Some(url) = &mut url {
        let mut segments: Vec<String> = url
            .path_segments()
            .map(|items| items.map(str::to_string).collect())
            .unwrap_or_default();
        if let Some(last) = segments.last_mut() {
            *last = file.to_string();
        }
        url.set_path(&segments.join("/"));
        return url.to_string();
    }
    format!("{}/{}", base.trim_end_matches('/'), file)
}

#[derive(Clone, Debug, Deserialize)]
struct ApiRelease {
    tag_name: String,
    #[serde(default)]
    body: Option<String>,
    #[serde(default)]
    published_at: Option<String>,
    #[serde(default)]
    assets: Vec<ApiAsset>,
}

#[derive(Clone, Debug, Deserialize)]
struct ApiAsset {
    name: String,
    size: u64,
    url: String,
    #[serde(default)]
    browser_download_url: String,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn semver_comparison_detects_newer_releases() {
        assert!(crate::update::protocol::newer("1.2.0", "1.1.0").unwrap());
        assert!(!crate::update::protocol::newer("1.1.0", "1.1.0").unwrap());
        assert!(!crate::update::protocol::newer("1.0.9", "1.1.0").unwrap());
        assert!(crate::update::protocol::newer("1.2.0-beta.2", "1.2.0-beta.1").unwrap());
    }

    #[test]
    fn manifest_parsing_and_validation() {
        let json = serde_json::json!({
            "schema_version": 1,
            "version": "1.2.0",
            "published_at": "2026-12-17",
            "release_notes": {
                "new": ["新增自动更新"],
                "improved": ["优化检查"],
                "fixed": ["修复托盘"]
            },
            "full_changelog_url": "https://github.com/MrChen0210/yanban/releases/tag/v1.2.0",
            "windows": {
                "name": "yanban-1.2.0-setup.exe",
                "url": "http://127.0.0.1:3481/yanban-1.2.0-setup.exe",
                "size": 100
            },
            "sha256sums_url": "http://127.0.0.1:3481/SHA256SUMS.txt"
        });
        let manifest = parse_simple_manifest(
            serde_json::to_vec(&json).unwrap().as_slice(),
            "local-test",
        )
        .unwrap();
        assert_eq!(manifest.version, "1.2.0");
        assert_eq!(manifest.release_notes.new.len(), 1);
        let mut bad = json.clone();
        bad["schema_version"] = serde_json::json!(2);
        assert!(parse_simple_manifest(serde_json::to_vec(&bad).unwrap().as_slice(), "local-test").is_err());
        let mut bad = json;
        bad["windows"]["url"] = serde_json::json!("https://example.com/setup.exe");
        assert!(parse_simple_manifest(serde_json::to_vec(&bad).unwrap().as_slice(), "local-test").is_err());
    }

    #[test]
    fn production_asset_urls_reject_non_official_hosts() {
        assert!(validate_asset_url(
            "https://github.com/MrChen0210/yanban/releases/download/v1.2.0/yanban-1.2.0-setup.exe",
            "production"
        )
        .is_ok());
        assert!(validate_asset_url(
            "https://api.github.com/repos/MrChen0210/yanban/releases/assets/1",
            "production"
        )
        .is_ok());
        for bad in [
            "https://example.com/setup.exe",
            "https://proxy.example.com/https://github.com/MrChen0210/yanban/releases/download/v1.2.0/setup.exe",
            "https://api.github.com/repos/other/repo/releases/assets/1",
            "http://github.com/MrChen0210/yanban/releases/download/v1.2.0/setup.exe",
        ] {
            assert!(validate_asset_url(bad, "production").is_err(), "{bad}");
        }
        assert!(validate_asset_url("https://example.com/setup.exe", "local-test").is_err());
    }

    #[test]
    fn sha256_mismatch_is_rejected() {
        let dir = std::env::temp_dir().join(format!("yanban-sha-{}", std::process::id()));
        fs::create_dir_all(&dir).unwrap();
        let file = dir.join("setup.exe");
        fs::write(&file, b"payload").unwrap();
        let good = hash_bytes(b"payload");
        assert!(verify_sha256(&file, &good).is_ok());
        assert!(verify_sha256(&file, &"0".repeat(64)).unwrap_err().contains("校验失败"));
        assert_eq!(parse_sha256sums(&format!("{good} *setup.exe\n"), "setup.exe"), Some(good));
        assert_eq!(parse_sha256sums("bad  other.exe", "setup.exe"), None);
        fs::remove_dir_all(dir).unwrap();
    }

    fn installing_journal(available: &str, sha256: Option<String>) -> Journal {
        Journal {
            status: AutoStatus {
                current_version: "1.3.2".into(),
                channel: "stable".into(),
                platform: "windows".into(),
                phase: AutoPhase::Installing,
                available_version: Some(available.into()),
                downloaded: 0,
                total: 7,
                release_notes: String::new(),
                notes: ReleaseNotes { new: vec![], improved: vec![], fixed: vec![] },
                published_at: String::new(),
                full_changelog_url: String::new(),
                error: None,
                error_kind: None,
                automatic: true,
            },
            release: Some(PreparedRelease {
                version: available.into(),
                notes: ReleaseNotes { new: vec![], improved: vec![], fixed: vec![] },
                release_notes_text: String::new(),
                published_at: String::new(),
                full_changelog_url: String::new(),
                setup_name: "yanban-setup.exe".into(),
                setup_size: 7,
                setup_urls: vec![],
                sums_urls: vec![],
                sha256,
                signed: None,
            }),
        }
    }

    fn open_with_journal(tag: &str, journal: &Journal, artifact: Option<&[u8]>) -> (PathBuf, AutoStatus) {
        let root = std::env::temp_dir().join(format!("yanban-recover-{tag}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(&root).unwrap();
        fs::write(root.join("state-v2.json"), serde_json::to_vec(journal).unwrap()).unwrap();
        if let Some(bytes) = artifact {
            fs::write(root.join("setup.part"), bytes).unwrap();
        }
        let updater = AutoUpdater::open(root.clone(), None, "windows", "1.3.2").unwrap();
        (root, updater.status())
    }

    #[test]
    fn installing_recovery_with_valid_artifact_returns_to_pending_restart() {
        let journal = installing_journal("1.3.3", Some(hash_bytes(b"payload")));
        let (root, status) = open_with_journal("pending", &journal, Some(b"payload"));
        assert_eq!(status.phase, AutoPhase::PendingRestart);
        assert_eq!(status.available_version.as_deref(), Some("1.3.3"));
        assert_eq!(status.downloaded, 7);
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn installing_recovery_without_valid_artifact_fails_retryable() {
        // Artifact missing entirely.
        let journal = installing_journal("1.3.3", Some(hash_bytes(b"payload")));
        let (root, status) = open_with_journal("missing", &journal, None);
        assert_eq!(status.phase, AutoPhase::Failed);
        assert_eq!(status.available_version.as_deref(), Some("1.3.3"));
        fs::remove_dir_all(root).unwrap();
        // Artifact present but corrupted.
        let (root, status) = open_with_journal("corrupt", &journal, Some(b"tampered!"));
        assert_eq!(status.phase, AutoPhase::Failed);
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn installing_recovery_when_version_landed_completes() {
        let journal = installing_journal("1.3.2", Some(hash_bytes(b"payload")));
        let (root, status) = open_with_journal("complete", &journal, Some(b"payload"));
        assert_eq!(status.phase, AutoPhase::Complete);
        assert_eq!(status.available_version, None);
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn whats_new_dismissal_and_notes_parsing() {
        assert!(should_show_whats_new("1.2.0", "1.2.0", ""));
        assert!(!should_show_whats_new("1.2.0", "1.2.0", "1.2.0"));
        assert!(!should_show_whats_new("1.2.0", "1.1.0", ""));
        let notes = notes_from_text("## 新功能\n- 托盘\n- 单实例\n## 优化\n- 启动速度\n## 修复\n- 空白窗口\n");
        assert_eq!(notes.new, vec!["托盘", "单实例"]);
        assert_eq!(notes.improved, vec!["启动速度"]);
        assert_eq!(notes.fixed, vec!["空白窗口"]);
        // 状态说明/已知限制/协议不是修复项，不得混进 fixed
        let notes = notes_from_text(
            "## 修复\n- 卡死\n## 状态说明\n- 手机版尚未发布\n## 已知限制\n- 设备连接即将推出\n协议：MITNC-1.0\n",
        );
        assert_eq!(notes.fixed, vec!["卡死"]);
    }

    fn pending_journal_with_urls(version: &str, sha: &str, size: u64, base: &str) -> Journal {
        let mut journal = installing_journal(version, Some(sha.into()));
        journal.status.phase = AutoPhase::Available;
        journal.status.total = size;
        let release = journal.release.as_mut().unwrap();
        release.setup_name = "setup.exe".into();
        release.setup_size = size;
        release.setup_urls = vec![format!("{base}/setup.exe")];
        release.sums_urls = vec![format!("{base}/SHA256SUMS.txt")];
        journal
    }

    fn open_pending(tag: &str, journal: &Journal, files: &[(&str, &[u8])]) -> (PathBuf, Arc<AutoUpdater>) {
        let root = std::env::temp_dir().join(format!("yanban-state-{tag}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(&root).unwrap();
        fs::write(root.join("state-v2.json"), serde_json::to_vec(journal).unwrap()).unwrap();
        for (name, bytes) in files {
            fs::write(root.join(name), bytes).unwrap();
        }
        let updater = AutoUpdater::open(root.clone(), None, "windows", "1.3.2").unwrap();
        (root, updater)
    }

    #[test]
    fn unfinished_download_is_never_launchable() {
        let sha = hash_bytes(b"payload");
        let journal = pending_journal_with_urls("1.3.3", &sha, 7, "http://127.0.0.1:1");
        // Phase is not PendingRestart even though a .part exists.
        let (root, updater) = open_pending("unfinished", &journal, &[("setup.part", b"payload")]);
        assert_eq!(updater.status().phase, AutoPhase::Available);
        let error = updater.validated_artifact().unwrap_err();
        assert!(error.contains("尚未完成校验"), "{error}");
        assert!(!root.join("setup.exe").exists());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn hash_mismatch_never_produces_exe() {
        let journal = pending_journal_with_urls("1.3.3", &hash_bytes(b"expected"), 7, "http://127.0.0.1:1");
        let mut journal = journal;
        journal.status.phase = AutoPhase::PendingRestart;
        let (root, updater) = open_pending("badhash", &journal, &[("setup.part", b"tampered")]);
        let error = updater.validated_artifact().unwrap_err();
        assert!(error.contains("校验失败"), "{error}");
        assert!(!root.join("setup.exe").exists());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn validated_artifact_renames_part_to_exe() {
        let sha = hash_bytes(b"payload");
        let mut journal = pending_journal_with_urls("1.3.3", &sha, 7, "http://127.0.0.1:1");
        journal.status.phase = AutoPhase::PendingRestart;
        let (root, updater) = open_pending("rename", &journal, &[("setup.part", b"payload")]);
        let (_release, path) = updater.validated_artifact().unwrap();
        assert_eq!(path, root.join("setup.exe"));
        assert!(path.is_file());
        assert!(!root.join("setup.part").exists());
        // A retry reuses the validated .exe.
        let (_release, again) = updater.validated_artifact().unwrap();
        assert_eq!(again, path);
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn leftover_part_with_stale_exe_is_replaced_after_verification() {
        let sha = hash_bytes(b"payload");
        let mut journal = pending_journal_with_urls("1.3.3", &sha, 7, "http://127.0.0.1:1");
        journal.status.phase = AutoPhase::PendingRestart;
        let (root, updater) = open_pending(
            "stale",
            &journal,
            &[("setup.part", b"payload"), ("setup.exe", b"stale")],
        );
        let (_release, path) = updater.validated_artifact().unwrap();
        assert_eq!(fs::read(&path).unwrap(), b"payload");
        assert!(!root.join("setup.part").exists());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn leftover_corrupt_part_is_rejected_without_opening() {
        let sha = hash_bytes(b"payload");
        let mut journal = pending_journal_with_urls("1.3.3", &sha, 7, "http://127.0.0.1:1");
        journal.status.phase = AutoPhase::PendingRestart;
        let (root, updater) = open_pending("corruptpart", &journal, &[("setup.part", b"truncat")]);
        assert!(updater.validated_artifact().is_err());
        assert!(!root.join("setup.exe").exists());
        fs::remove_dir_all(root).unwrap();
    }

    fn serve_once(listener: std::net::TcpListener, responses: Vec<Vec<u8>>) {
        use std::io::{Read, Write};
        let _ = listener.set_nonblocking(true);
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        let mut index = 0usize;
        while index < responses.len() && std::time::Instant::now() < deadline {
            let Ok((mut stream, _)) = listener.accept() else {
                std::thread::sleep(Duration::from_millis(10));
                continue;
            };
            let _ = stream.set_nonblocking(false);
            let mut buffer = [0u8; 4096];
            let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
            let _ = stream.read(&mut buffer);
            let _ = stream.write_all(&responses[index]);
            let _ = stream.flush();
            drop(stream);
            index += 1;
        }
    }

    #[test]
    fn interrupted_download_stays_failed_and_retryable() {
        let payload = b"0123456789";
        let sha = hash_bytes(payload);
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let base = format!("http://{addr}");
        let sums = format!("{sha} *setup.exe\n");
        let responses = vec![
            format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                sums.len(),
                sums
            )
            .into_bytes(),
            // Declares 10 bytes but sends only 4 then closes mid-body.
            b"HTTP/1.1 200 OK\r\nContent-Length: 10\r\nConnection: close\r\n\r\n0123".to_vec(),
        ];
        let server = std::thread::spawn(move || serve_once(listener, responses));
        let journal = pending_journal_with_urls("1.3.3", &sha, 10, &base);
        let (root, updater) = open_pending("interrupted", &journal, &[]);
        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        let result = runtime.block_on(updater.download(&ProxySetting::Direct));
        server.join().unwrap();
        let error = result.unwrap_err();
        assert!(error.contains("重试") || error.contains("中断"), "{error}");
        assert_eq!(updater.status().phase, AutoPhase::Failed);
        assert!(updater.validated_artifact().is_err());
        assert!(!root.join("setup.exe").exists());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn checksum_mismatch_download_is_rejected_and_not_launchable() {
        let sha = hash_bytes(b"expected");
        let body = b"tampered";
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let base = format!("http://{addr}");
        let sums = format!("{sha} *setup.exe\n");
        let responses = vec![
            format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                sums.len(),
                sums
            )
            .into_bytes(),
            format!(
                "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                body.len()
            )
            .into_bytes()
            .into_iter()
            .chain(body.iter().copied())
            .collect(),
        ];
        let server = std::thread::spawn(move || serve_once(listener, responses));
        let journal = pending_journal_with_urls("1.3.3", &sha, body.len() as u64, &base);
        let (root, updater) = open_pending("mismatch", &journal, &[]);
        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        let error = runtime.block_on(updater.download(&ProxySetting::Direct)).unwrap_err();
        server.join().unwrap();
        assert!(error.contains("校验失败"), "{error}");
        assert_eq!(updater.status().phase, AutoPhase::Failed);
        assert!(updater.validated_artifact().is_err());
        assert!(!root.join("setup.exe").exists());
        assert!(!root.join("setup.part").exists());
        fs::remove_dir_all(root).unwrap();
    }
}
