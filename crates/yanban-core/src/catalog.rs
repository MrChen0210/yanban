//! 云端目录层 + 按需下载层（专家 / 技能 / 连接器）。
//!
//! 设计目标（第 4 项）：内置不作为唯一来源，改为「目录层 + 用到才下载 + 注入层」。
//! 本模块只负责**确定性**的数据处理与文件/网络 I/O：
//!   - 目录清单（`CatalogManifest` / `CatalogEntry`）的解析与字段校验；
//!   - 许可白名单过滤：无许可 / 非白名单 license 的专家不得进入 public 目录；
//!   - 按需下载（流式、SHA-256 校验、原子 rename、Range 断点续传、失败重试、
//!     缓存命中直接返回、并发同一 entry 加锁去重）。
//!
//! 真正的「注入」在 IPC 层复用现有 store 完成（专家 -> `experts::import_markdown`
//! + `EcosystemStore::save_expert`；技能 -> `SkillLibrary::import_bytes`；
//! 连接器 -> `connectors::Config` + `ConnectorHub::save`）。本模块提供
//! `expert_from_cached` / `connector_config` 等纯函数辅助，避免在本层耦合运行时状态。

use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::{
    collections::{BTreeMap, BTreeSet},
    fs,
    io::{Read, Write},
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    time::Duration,
};

/// 目录清单 schema 版本。解析时严格校验，未知版本拒绝。
pub const CATALOG_SCHEMA: u32 = 1;
/// 目录清单最大字节数（防止超大 payload）。
pub const MAX_MANIFEST_BYTES: usize = 4 * 1024 * 1024;
/// 单个条目载荷最大字节数（64 MiB）。
pub const MAX_ENTRY_BYTES: u64 = 64 * 1024 * 1024;
/// 单次操作最多重试次数（含首次）。≥2 次重试是硬性要求。
pub const MAX_ATTEMPTS: usize = 3;
/// 默认目录 URL（GitHub Release 相对约定，随版本发布 catalog-v1.json）。
pub const DEFAULT_CATALOG_URL: &str =
    "https://github.com/MrChen0210/yanban/releases/latest/download/catalog-v1.json";

/// 允许进入公开目录的开源许可白名单（大小写不敏感；支持 `MIT OR Apache-2.0` 这类表达式）。
pub const ALLOWED_LICENSES: &[&str] = &[
    "MIT",
    "Apache-2.0",
    "BSD-2-Clause",
    "BSD-3-Clause",
    "ISC",
    "MPL-2.0",
    "0BSD",
    "CC0-1.0",
    "Unlicense",
    "Zlib",
];

/// 许可是否在白名单内。空许可返回 false（因此无许可专家不会进入 public 目录）。
pub fn license_allowed(license: &str) -> bool {
    let token_ok = |tok: &str| {
        let t = tok
            .trim()
            .trim_start_matches('(')
            .trim_end_matches(')')
            .trim();
        !t.is_empty() && ALLOWED_LICENSES.iter().any(|a| a.eq_ignore_ascii_case(t))
    };
    license
        .split(|c: char| c.is_whitespace() || c == '/' || c == '|' || c == '+' || c == '(' || c == ')')
        .any(token_ok)
}

/// 目录条目种类。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum CatalogKind {
    Expert,
    Skill,
    Connector,
}

impl CatalogKind {
    pub fn as_str(&self) -> &'static str {
        match self {
            CatalogKind::Expert => "expert",
            CatalogKind::Skill => "skill",
            CatalogKind::Connector => "connector",
        }
    }
    fn parse(s: &str) -> Option<Self> {
        match s {
            "expert" => Some(CatalogKind::Expert),
            "skill" => Some(CatalogKind::Skill),
            "connector" => Some(CatalogKind::Connector),
            _ => None,
        }
    }
}

fn default_visibility() -> String {
    "public".into()
}

/// 一条目录条目。字段按第 4 项清单约定；`visibility` 即清单里的 public/personal。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CatalogEntry {
    pub id: String,
    /// expert | skill | connector
    pub kind: String,
    pub name: String,
    pub description: String,
    #[serde(default)]
    pub category: String,
    pub version: String,
    #[serde(default)]
    pub license: String,
    pub download_url: String,
    pub sha256: String,
    pub size: u64,
    /// 解包/注入时使用的相对入口（如 `foo.md` / `foo/SKILL.md`）。
    pub entry: String,
    /// public | personal。personal 条目需登录（个人包账号门控）。
    #[serde(default = "default_visibility")]
    pub visibility: String,
    /// 连接器专用：可选的内联连接器配置 JSON（映射到 `connectors::Config`）。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub connector: Option<Value>,
}

impl CatalogEntry {
    pub fn kind(&self) -> Option<CatalogKind> {
        CatalogKind::parse(&self.kind)
    }

    /// 结构校验。所有字段在这里做确定性检查（不可用时返回可读错误）。
    pub fn validate(&self) -> Result<(), String> {
        if !valid_id(&self.id) {
            return Err(format!(
                "条目 ID 无效（需 1–120 位字母/数字/-/_）：{}",
                self.id
            ));
        }
        if self.kind().is_none() {
            return Err(format!("条目 {} 类型无效（expert|skill|connector）", self.id));
        }
        if self.name.trim().is_empty() || self.name.len() > 200 {
            return Err(format!("条目 {} 名称缺失或过长", self.id));
        }
        if self.description.len() > 4096 {
            return Err(format!("条目 {} 描述过长", self.id));
        }
        if self.category.len() > 80 {
            return Err(format!("条目 {} 分类过长", self.id));
        }
        semver::Version::parse(&self.version)
            .map_err(|_| format!("条目 {} 版本不是语义化版本：{}", self.id, self.version))?;
        validate_catalog_url(&self.download_url)?;
        if self.sha256.len() != 64 || !self.sha256.bytes().all(|b| b.is_ascii_hexdigit()) {
            return Err(format!("条目 {} SHA256 必须为 64 位十六进制", self.id));
        }
        if self.size == 0 || self.size > MAX_ENTRY_BYTES {
            return Err(format!(
                "条目 {} 大小无效（1–{} 字节）",
                self.id, MAX_ENTRY_BYTES
            ));
        }
        if !safe_rel(&self.entry) {
            return Err(format!("条目 {} 入口路径无效或不安全", self.id));
        }
        if self.visibility != "public" && self.visibility != "personal" {
            return Err(format!("条目 {} 可见性须为 public 或 personal", self.id));
        }
        if let Some(c) = &self.connector {
            if !c.is_object() {
                return Err(format!("条目 {} 的连接器配置必须是 JSON 对象", self.id));
            }
        }
        Ok(())
    }

    /// 是否可作为公开条目出现在 public 目录：可见性 public 且许可在白名单。
    pub fn is_public(&self) -> bool {
        self.visibility == "public" && license_allowed(&self.license)
    }

    /// 是否 personal（需账号门控）。
    pub fn is_personal(&self) -> bool {
        self.visibility == "personal"
    }
}

/// 目录清单。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CatalogManifest {
    pub schema_version: u32,
    #[serde(default)]
    pub generated_at: String,
    #[serde(default)]
    pub catalog_version: String,
    pub entries: Vec<CatalogEntry>,
}

impl CatalogManifest {
    /// 解析并校验整份清单。schema 版本/字段/URL/sha/size 均在此校验。
    pub fn parse(bytes: &[u8]) -> Result<Self, String> {
        if bytes.is_empty() {
            return Err("目录清单为空".into());
        }
        if bytes.len() > MAX_MANIFEST_BYTES {
            return Err("目录清单超过大小上限".into());
        }
        let manifest: CatalogManifest =
            serde_json::from_slice(bytes).map_err(|e| format!("目录清单 JSON 无效：{e}"))?;
        if manifest.schema_version != CATALOG_SCHEMA {
            return Err(format!(
                "目录清单版本不支持：{}（期望 {}）",
                manifest.schema_version, CATALOG_SCHEMA
            ));
        }
        if manifest.entries.len() > 5000 {
            return Err("目录条目数量过多".into());
        }
        let mut seen = BTreeSet::new();
        for entry in &manifest.entries {
            entry.validate()?;
            if !seen.insert(entry.id.clone()) {
                return Err(format!("目录条目 ID 重复：{}", entry.id));
            }
        }
        Ok(manifest)
    }

    /// 只保留可公开的条目（许可白名单 + public 可见性）。
    pub fn public_entries(&self) -> Vec<&CatalogEntry> {
        self.entries.iter().filter(|e| e.is_public()).collect()
    }

    pub fn find(&self, id: &str) -> Option<&CatalogEntry> {
        self.entries.iter().find(|e| e.id == id)
    }
}

fn valid_id(s: &str) -> bool {
    !s.is_empty()
        && s.len() <= 120
        && s.bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
}

/// 相对入口路径校验：拒绝绝对路径、`..`、空段和控制字符。
fn safe_rel(s: &str) -> bool {
    if s.is_empty() || s.len() > 4096 || s.starts_with('/') || s.contains('\\') {
        return false;
    }
    if s.chars().any(|c| c.is_control()) {
        return false;
    }
    s.split('/').all(|seg| !seg.is_empty() && seg != "." && seg != "..")
}

/// 目录下载 URL 校验：仅 https，或本机回环 http（用于本地测试/镜像）；不得带凭据/查询/片段。
pub fn validate_catalog_url(s: &str) -> Result<(), String> {
    let u = reqwest::Url::parse(s).map_err(|_| "目录下载地址无效".to_string())?;
    let loopback = matches!(u.host_str(), Some("127.0.0.1") | Some("localhost") | Some("[::1]"));
    let scheme_ok = u.scheme() == "https" || (u.scheme() == "http" && loopback);
    if !scheme_ok {
        return Err("目录下载地址仅支持 HTTPS，或本机回环 HTTP".into());
    }
    if !u.username().is_empty() || u.password().is_some() {
        return Err("目录下载地址不能包含凭据".into());
    }
    if u.query().is_some() || u.fragment().is_some() {
        return Err("目录下载地址不能包含查询或片段".into());
    }
    if u.host_str().is_none() {
        return Err("目录下载地址缺少主机".into());
    }
    Ok(())
}

/// 对字节计算小写十六进制 SHA-256。
pub fn sha256_hex(bytes: &[u8]) -> String {
    let mut hasher = Sha256::new();
    hasher.update(bytes);
    hasher.finalize().iter().map(|b| format!("{b:02x}")).collect()
}

fn sha256_file(path: &Path) -> Result<String, String> {
    let mut file = fs::File::open(path).map_err(|_| "无法读取待校验文件")?;
    let mut hasher = Sha256::new();
    let mut buf = [0u8; 64 * 1024];
    loop {
        let n = file.read(&mut buf).map_err(|_| "读取校验文件失败")?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
    }
    Ok(hasher.finalize().iter().map(|b| format!("{b:02x}")).collect())
}

fn net_error(e: &reqwest::Error) -> String {
    if e.is_timeout() {
        "连接超时".into()
    } else if e.is_connect() {
        "无法建立连接".into()
    } else if e.is_redirect() {
        "重定向被拒绝".into()
    } else if e.is_decode() {
        "响应解码失败".into()
    } else {
        "网络错误".into()
    }
}

/// 下载状态（供 UI 展示真实状态，未下载/下载中/已下载/失败）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum DownloadState {
    Absent,
    Partial,
    Downloaded,
}

/// 目录下载缓存：root 下 `blobs/<sha256>` 存放完整载荷，`<sha256>.part` 为断点续传临时文件，
/// `manifest.json` 为最近一次成功获取的清单（离线兜底）。
pub struct CatalogStore {
    root: PathBuf,
    locks: Mutex<BTreeMap<String, Arc<Mutex<()>>>>,
    manifest: Mutex<Option<CatalogManifest>>,
}

impl CatalogStore {
    pub fn open(root: PathBuf) -> Result<Self, String> {
        fs::create_dir_all(root.join("blobs")).map_err(|_| "创建目录缓存失败")?;
        let manifest = fs::read(root.join("manifest.json"))
            .ok()
            .and_then(|b| CatalogManifest::parse(&b).ok());
        Ok(Self {
            root,
            locks: Mutex::new(BTreeMap::new()),
            manifest: Mutex::new(manifest),
        })
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    fn client(&self) -> Result<reqwest::blocking::Client, String> {
        reqwest::blocking::Client::builder()
            .connect_timeout(Duration::from_secs(8))
            .timeout(Duration::from_secs(60))
            .redirect(reqwest::redirect::Policy::limited(5))
            .user_agent("Yanban/1.0 catalog (local user request)")
            .build()
            .map_err(|_| "无法创建目录客户端".into())
    }

    fn blob_path(&self, entry: &CatalogEntry) -> PathBuf {
        self.root.join("blobs").join(&entry.sha256)
    }

    fn part_path(&self, entry: &CatalogEntry) -> PathBuf {
        self.root
            .join("blobs")
            .join(format!("{}.part", entry.sha256))
    }

    fn lock_for(&self, key: &str) -> Arc<Mutex<()>> {
        let mut locks = self.locks.lock().unwrap_or_else(|e| e.into_inner());
        locks
            .entry(key.to_string())
            .or_insert_with(|| Arc::new(Mutex::new(())))
            .clone()
    }

    /// 当前缓存状态（确定性：按文件存在性与大小判断）。
    pub fn state(&self, entry: &CatalogEntry) -> DownloadState {
        let blob = self.blob_path(entry);
        if let Ok(meta) = fs::metadata(&blob) {
            if meta.len() == entry.size {
                return DownloadState::Downloaded;
            }
        }
        if fs::metadata(self.part_path(entry)).is_ok() {
            return DownloadState::Partial;
        }
        DownloadState::Absent
    }

    /// 缓存命中：完整载荷已存在且大小一致。
    pub fn is_cached(&self, entry: &CatalogEntry) -> bool {
        self.state(entry) == DownloadState::Downloaded
    }

    /// 已缓存载荷路径（若命中）。
    pub fn cached_path(&self, entry: &CatalogEntry) -> Option<PathBuf> {
        self.is_cached(entry).then(|| self.blob_path(entry))
    }

    /// 读取已缓存载荷（未下载则报错，绝不返回伪造数据）。
    pub fn read_cached(&self, entry: &CatalogEntry) -> Result<Vec<u8>, String> {
        let path = self
            .cached_path(entry)
            .ok_or_else(|| format!("条目 {} 尚未下载", entry.id))?;
        fs::read(path).map_err(|_| "读取缓存载荷失败".into())
    }

    /// 移除缓存（完整载荷与断点临时文件）。
    pub fn remove(&self, entry: &CatalogEntry) -> Result<(), String> {
        let _guard = self.lock_for(&entry.sha256);
        let blob = self.blob_path(entry);
        if blob.exists() {
            fs::remove_file(&blob).map_err(|_| "删除缓存载荷失败")?;
        }
        let part = self.part_path(entry);
        if part.exists() {
            fs::remove_file(&part).map_err(|_| "删除断点文件失败")?;
        }
        Ok(())
    }

    /// 按需下载一条 entry 到缓存。缓存命中直接返回路径，不重复下载。
    ///
    /// - 流式下载到临时文件，逐块写入；
    /// - 已有 `.part` 且小于 size 时用 HTTP Range 断点续传；
    /// - 完整后校验 size 与 SHA-256，通过后原子 rename 到 `blobs/<sha256>`；
    /// - 失败最多重试 `MAX_ATTEMPTS-1` 次；
    /// - 并发同一 entry（按 sha256）串行化，去重。
    pub fn download(&self, entry: &CatalogEntry) -> Result<PathBuf, String> {
        entry.validate()?;
        // 并发去重：同 sha256 的下载串行执行。
        let lock = self.lock_for(&entry.sha256);
        let _guard = lock.lock().map_err(|_| "下载锁不可用")?;
        let dest = self.blob_path(entry);
        if self.is_cached(entry) {
            return Ok(dest);
        }
        fs::create_dir_all(dest.parent().unwrap_or(&self.root))
            .map_err(|_| "创建缓存目录失败")?;
        let part = self.part_path(entry);
        let mut last_err = String::from("下载未开始");
        for attempt in 0..MAX_ATTEMPTS {
            match self.try_download(entry, &part) {
                Ok(()) => {
                    last_err.clear();
                    break;
                }
                Err(e) => {
                    last_err = e;
                    if attempt + 1 < MAX_ATTEMPTS {
                        std::thread::sleep(Duration::from_millis(200 * (attempt as u64 + 1)));
                    }
                }
            }
        }
        if !last_err.is_empty() {
            return Err(format!("下载失败（已重试 {} 次）：{}", MAX_ATTEMPTS, last_err));
        }
        // 校验大小与 SHA-256。
        let len = fs::metadata(&part)
            .map_err(|_| "下载文件缺失")?
            .len();
        if len != entry.size {
            let _ = fs::remove_file(&part);
            return Err(format!("下载大小不符：期望 {} 实际 {}", entry.size, len));
        }
        let digest = sha256_file(&part)?;
        if !digest.eq_ignore_ascii_case(&entry.sha256) {
            let _ = fs::remove_file(&part);
            return Err(format!(
                "SHA256 校验失败：期望 {} 实际 {}",
                entry.sha256, digest
            ));
        }
        fs::rename(&part, &dest).map_err(|_| "提交缓存文件失败")?;
        Ok(dest)
    }

    fn try_download(&self, entry: &CatalogEntry, part: &Path) -> Result<(), String> {
        let mut existing = fs::metadata(part).map(|m| m.len()).unwrap_or(0);
        if existing > entry.size {
            // 临时文件比声明还大，说明之前的响应污染了它：重来。
            let _ = fs::remove_file(part);
            existing = 0;
        }
        if existing == entry.size {
            return Ok(());
        }
        let client = self.client()?;
        let mut request = client.get(&entry.download_url);
        if existing > 0 {
            request = request.header(reqwest::header::RANGE, format!("bytes={existing}-"));
        }
        let mut response = request.send().map_err(|e| net_error(&e))?;
        let status = response.status();
        let append = existing > 0 && status == reqwest::StatusCode::PARTIAL_CONTENT;
        if !append && !status.is_success() {
            return Err(format!("下载失败：HTTP {}", status.as_u16()));
        }
        if let Some(len) = response.content_length() {
            let base = if append { existing } else { 0 };
            if base + len > entry.size {
                return Err("服务器返回内容超过声明大小".into());
            }
        }
        let mut file = fs::OpenOptions::new()
            .create(true)
            .write(true)
            .append(append)
            .truncate(!append)
            .open(part)
            .map_err(|_| "创建下载临时文件失败")?;
        let mut written = if append { existing } else { 0 };
        let mut buf = [0u8; 64 * 1024];
        loop {
            let n = response.read(&mut buf).map_err(|_| "读取下载数据中断".to_string())?;
            if n == 0 {
                break;
            }
            written += n as u64;
            if written > entry.size {
                return Err("下载内容超过声明大小".into());
            }
            file.write_all(&buf[..n]).map_err(|_| "写入下载文件失败")?;
        }
        file.sync_all().ok();
        if written != entry.size {
            return Err(format!("下载未完成：{}/{} 字节", written, entry.size));
        }
        Ok(())
    }

    /// 获取并校验目录清单（带超时/重试）。成功后写 `manifest.json` 供离线兜底。
    pub fn fetch_manifest(&self, url: &str) -> Result<CatalogManifest, String> {
        validate_catalog_url(url)?;
        let mut last_err = String::from("目录获取未开始");
        for attempt in 0..MAX_ATTEMPTS {
            match self.fetch_manifest_once(url) {
                Ok(manifest) => {
                    self.save_manifest(&manifest);
                    *self.manifest.lock().unwrap_or_else(|e| e.into_inner()) =
                        Some(manifest.clone());
                    return Ok(manifest);
                }
                Err(e) => {
                    last_err = e;
                    if attempt + 1 < MAX_ATTEMPTS {
                        std::thread::sleep(Duration::from_millis(200 * (attempt as u64 + 1)));
                    }
                }
            }
        }
        Err(format!(
            "目录不可达（已重试 {} 次）：{}",
            MAX_ATTEMPTS, last_err
        ))
    }

    fn fetch_manifest_once(&self, url: &str) -> Result<CatalogManifest, String> {
        let client = self.client()?;
        let response = client.get(url).send().map_err(|e| net_error(&e))?;
        if !response.status().is_success() {
            return Err(format!("目录不可达：HTTP {}", response.status().as_u16()));
        }
        if response
            .content_length()
            .is_some_and(|l| l > MAX_MANIFEST_BYTES as u64)
        {
            return Err("目录清单过大".into());
        }
        let mut bytes = Vec::new();
        response
            .take(MAX_MANIFEST_BYTES as u64 + 1)
            .read_to_end(&mut bytes)
            .map_err(|_| "读取目录清单失败".to_string())?;
        if bytes.len() > MAX_MANIFEST_BYTES {
            return Err("目录清单过大".into());
        }
        CatalogManifest::parse(&bytes)
    }

    fn save_manifest(&self, manifest: &CatalogManifest) {
        if let Ok(bytes) = serde_json::to_vec_pretty(manifest) {
            let _ = fs::write(self.root.join("manifest.json"), bytes);
        }
    }

    /// 离线兜底：返回最近一次成功获取并落盘的清单（可能存在旧缓存）。
    pub fn cached_manifest(&self) -> Option<CatalogManifest> {
        self.manifest
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }
}

/// 把本模块下载到的专家 `.md` 解析为 `Expert`（复用现有 `import_markdown`，不重写解析）。
/// 仅做纯解析+校验，持久化由调用方（IPC 层）完成。
pub fn expert_from_bytes(filename: &str, bytes: &[u8]) -> Result<crate::experts::Expert, String> {
    crate::experts::import_markdown(filename, bytes)
}

/// 把条目内联的连接器配置 JSON 解析为 `connectors::Config` 并校验（确定性字段映射）。
/// 未提供或结构不支持时返回可读的「待接入」错误。
pub fn connector_config(entry: &CatalogEntry) -> Result<crate::connectors::Config, String> {
    let raw = entry
        .connector
        .as_ref()
        .ok_or_else(|| format!("连接器条目 {} 未提供内联配置，暂标记待接入", entry.id))?;
    let config: crate::connectors::Config = serde_json::from_value(raw.clone())
        .map_err(|e| format!("连接器配置无法映射到 Config：{e}"))?;
    config.validate()?;
    Ok(config)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn entry(license: &str, visibility: &str) -> CatalogEntry {
        CatalogEntry {
            id: "custom-demo".into(),
            kind: "expert".into(),
            name: "示例".into(),
            description: "描述".into(),
            category: "engineering".into(),
            version: "1.0.0".into(),
            license: license.into(),
            download_url: "https://example.com/a.md".into(),
            sha256: "a".repeat(64),
            size: 10,
            entry: "a.md".into(),
            visibility: visibility.into(),
            connector: None,
        }
    }

    #[test]
    fn license_whitelist() {
        assert!(license_allowed("MIT"));
        assert!(license_allowed("MIT OR Apache-2.0"));
        assert!(license_allowed("apache-2.0"));
        assert!(!license_allowed(""));
        assert!(!license_allowed("GPL-3.0"));
        assert!(!license_allowed("Proprietary"));
    }

    #[test]
    fn public_filtering_excludes_non_whitelisted_and_personal() {
        let manifest = CatalogManifest {
            schema_version: CATALOG_SCHEMA,
            generated_at: String::new(),
            catalog_version: String::new(),
            entries: vec![
                entry("MIT", "public"),
                entry("GPL-3.0", "public"),
                entry("", "public"),
                entry("MIT", "personal"),
            ],
        };
        let public = manifest.public_entries();
        assert_eq!(public.len(), 1);
        assert!(public[0].is_public());
    }

    #[test]
    fn entry_field_validation() {
        let mut e = entry("MIT", "public");
        e.validate().unwrap();
        e.sha256 = "xyz".into();
        assert!(e.validate().is_err());
        let mut e2 = entry("MIT", "public");
        e2.download_url = "ftp://example.com/a".into();
        assert!(e2.validate().is_err());
        let mut e3 = entry("MIT", "public");
        e3.entry = "../escape".into();
        assert!(e3.validate().is_err());
        let mut e4 = entry("MIT", "public");
        e4.visibility = "secret".into();
        assert!(e4.validate().is_err());
    }

    #[test]
    fn loopback_http_allowed_public_https_only() {
        assert!(validate_catalog_url("http://127.0.0.1:8080/catalog.json").is_ok());
        assert!(validate_catalog_url("https://github.com/x/y").is_ok());
        assert!(validate_catalog_url("http://example.com/a").is_err());
        assert!(validate_catalog_url(&format!("https://user:{}@example.com/a", "p")).is_err());
    }
}
