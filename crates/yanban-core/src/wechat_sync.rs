//! 微信云同步（可代码完成部分）。
//!
//! 该模块只负责“账号隔离 + 加密信封 + 本地同步状态 + 云客户端接口”这些可离线
//! 验证的确定性部分。真实的微信小程序登录、云开发托管、WSS 443 证书部署与真机
//! 验证明确标记为「待接入」，不在此处伪造。
//!
//! 设计要点：
//! * 账号隔离：`AccountId` 的 openid 原文只在内存中用于派生，从不落盘、不写日志；
//!   对外只暴露派生出的 `account_hash`（命名空间 ID）。不同微信账号的命名空间在
//!   物理路径、信封 AAD、合并三处都被隔离，绝不跨账号合并或解密。
//! * 密钥不明文：同步密钥由账号标识在内存中派生（HMAC-SHA256），仅用于 AEAD；
//!   信封里没有密钥明文；`Debug` 实现也不打印密钥。
//! * 冲突策略：同账号按 revision 合并，跨账号拒绝；同 revision 但内容不同标注为
//!   冲突，策略可选 `KeepNewer`（保留较新）或 `KeepBoth`（两份都留）。

use crate::crypto::{constant_time_eq, hmac_sha256, random_bytes, sha256};
use crate::update::now_ms;
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use chacha20poly1305::{
    aead::{Aead, KeyInit, Payload},
    ChaCha20Poly1305, Key, Nonce,
};
use serde::{Deserialize, Serialize};
use std::{
    collections::BTreeMap,
    fmt,
    future::Future,
    path::{Path, PathBuf},
    pin::Pin,
};

pub type Result<T> = std::result::Result<T, String>;
pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;

/// 信封协议版本。写入与校验都用它，升级需带迁移。
pub const ENVELOPE_VERSION: u32 = 1;
/// 单个同步状态文件的记录数量上限（防止畸形输入撑爆内存）。
pub const MAX_RECORDS: usize = 4096;
/// 单个同步状态文件字节上限。
pub const MAX_BYTES: usize = 4 * 1024 * 1024;

// ---------------------------------------------------------------------------
// 账号与命名空间
// ---------------------------------------------------------------------------

/// 微信账号身份。
///
/// `raw`（openid 或 unionid）只在内存中用于派生命名空间与密钥；不实现序列化，
/// 不写日志、不落盘。`Debug` 仅输出 `account_hash`。
#[derive(Clone)]
pub struct AccountId {
    raw: String,
}

impl AccountId {
    /// 用微信 openid/unionid 构造。非法输入直接拒绝，不做猜测。
    pub fn new(raw: impl Into<String>) -> Result<Self> {
        let raw = raw.into();
        let trimmed = raw.trim();
        if trimmed.is_empty() || trimmed.len() > 256 {
            return Err("微信账号标识无效（openid/unionid 不能为空且不超过 256 字节）".into());
        }
        if trimmed.chars().any(char::is_control) {
            return Err("微信账号标识包含非法控制字符".into());
        }
        Ok(Self { raw: trimmed.to_string() })
    }

    /// 可展示、可落盘的账号哈希（命名空间 ID）。等价于对该账号做不可逆摘要，
    /// 无法还原出 openid。用于目录名、信封 `account_hash` 与合并校验。
    pub fn hash(&self) -> String {
        let digest = sha256(format!("yanban/wechat/account-hash/v1/{}", self.raw).as_bytes());
        digest.iter().take(16).map(|b| format!("{b:02x}")).collect()
    }

    /// 派生的 AEAD 主密钥（32 字节，仅内存）。不落盘、不进日志。
    fn sync_key(&self) -> [u8; 32] {
        hmac_sha256(
            format!("yanban/wechat/sync-key/v1/{}", self.raw).as_bytes(),
            b"yanban-wechat-sync",
        )
    }

    fn cipher(&self) -> Result<ChaCha20Poly1305> {
        let key: Key = self.sync_key().into();
        ChaCha20Poly1305::new_from_slice(&key).map_err(|_| "同步密钥派生失败".to_string())
    }

    /// 隔离命名空间：不同账号得到不同的 `SyncNamespace`。
    pub fn namespace(&self) -> SyncNamespace {
        SyncNamespace { account_hash: self.hash() }
    }
}

impl fmt::Debug for AccountId {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // 绝不打印 openid 原文，只暴露派生的 hash。
        write!(f, "AccountId({})", self.hash())
    }
}

/// 账号隔离命名空间。构造后即固定 account_hash，跨账号不可混用。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SyncNamespace {
    account_hash: String,
}

impl SyncNamespace {
    pub fn account_hash(&self) -> &str {
        &self.account_hash
    }

    /// 该命名空间在给定根目录下的物理子目录。
    pub fn dir(&self, root: impl AsRef<Path>) -> PathBuf {
        root.as_ref().join(&self.account_hash)
    }
}

// ---------------------------------------------------------------------------
// 加密信封
// ---------------------------------------------------------------------------

/// 加密信封。字段均为非敏感元数据 + 密文，绝不含明文密钥。
#[derive(Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct SyncEnvelope {
    pub version: u32,
    /// 派生账号哈希；解密时必须与本地账号一致，否则拒绝（跨账号硬隔离）。
    pub account_hash: String,
    /// 12 字节 nonce（hex），每次加密随机，不复用。
    pub nonce: String,
    /// base64 密文（含 Poly1305 tag）。
    pub ciphertext: String,
    /// 创建时间（毫秒）。
    pub created_at: u64,
}

impl fmt::Debug for SyncEnvelope {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // 只暴露元数据与密文长度，避免意外把明文/密钥打进日志。
        f.debug_struct("SyncEnvelope")
            .field("version", &self.version)
            .field("account_hash", &self.account_hash)
            .field("nonce", &self.nonce)
            .field("ciphertext_len", &self.ciphertext.len())
            .field("created_at", &self.created_at)
            .finish()
    }
}

/// AAD：把账号哈希与协议版本绑定进密文认证，防止跨账号或降级重放。
fn envelope_aad(account_hash: &str, version: u32) -> Vec<u8> {
    format!("yanban/wechat/envelope/v1|{account_hash}|v{version}").into_bytes()
}

fn seal_with(cipher: &ChaCha20Poly1305, account_hash: &str, plaintext: &[u8]) -> Result<SyncEnvelope> {
    let nonce_bytes = random_bytes(12)?;
    let nonce_arr: [u8; 12] = nonce_bytes
        .as_slice()
        .try_into()
        .map_err(|_| "生成随机 nonce 失败".to_string())?;
    let nonce = Nonce::from(nonce_arr);
    let aad = envelope_aad(account_hash, ENVELOPE_VERSION);
    let ciphertext = cipher
        .encrypt(&nonce, Payload { msg: plaintext, aad: &aad })
        .map_err(|_| "加密同步数据失败".to_string())?;
    Ok(SyncEnvelope {
        version: ENVELOPE_VERSION,
        account_hash: account_hash.to_string(),
        nonce: to_hex(&nonce_bytes),
        ciphertext: B64.encode(ciphertext),
        created_at: now_ms(),
    })
}

fn open_with(cipher: &ChaCha20Poly1305, expected_hash: &str, env: &SyncEnvelope) -> Result<Vec<u8>> {
    if env.version != ENVELOPE_VERSION {
        return Err(format!("不支持的同步信封版本：{}", env.version));
    }
    // 常量时间比较避免账号哈希侧信道；不等即拒绝，绝不尝试跨账号解密。
    if !constant_time_eq(env.account_hash.as_bytes(), expected_hash.as_bytes()) {
        return Err("账号不匹配：拒绝跨账号解密".into());
    }
    let nonce_bytes = from_hex(&env.nonce)?;
    if nonce_bytes.len() != 12 {
        return Err("同步信封 nonce 长度无效".into());
    }
    let nonce_arr: [u8; 12] = nonce_bytes
        .as_slice()
        .try_into()
        .map_err(|_| "同步信封 nonce 长度无效".to_string())?;
    let nonce = Nonce::from(nonce_arr);
    let ciphertext = B64
        .decode(env.ciphertext.as_bytes())
        .map_err(|_| "同步信封密文编码无效".to_string())?;
    let aad = envelope_aad(&env.account_hash, env.version);
    cipher
        .decrypt(&nonce, Payload { msg: &ciphertext, aad: &aad })
        .map_err(|_| "同步信封解密失败：账号不符或数据被篡改".to_string())
}

impl SyncEnvelope {
    /// 用账号密钥封装明文，返回加密信封。
    pub fn seal(account: &AccountId, plaintext: &[u8]) -> Result<Self> {
        seal_with(&account.cipher()?, &account.hash(), plaintext)
    }

    /// 解封。版本不符、账号不符、AAD 不符或密文被篡改都会失败。
    pub fn open(&self, account: &AccountId) -> Result<Vec<u8>> {
        open_with(&account.cipher()?, &account.hash(), self)
    }
}

// ---------------------------------------------------------------------------
// 同步记录与合并策略
// ---------------------------------------------------------------------------

/// 单条同步记录：逻辑键 + revision + 加密信封。
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct SyncRecord {
    pub key: String,
    pub revision: u64,
    pub envelope: SyncEnvelope,
}

/// 同 revision 冲突时的处理策略。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ConflictPolicy {
    /// 保留较新（比较 created_at；相同时保留本机既有记录）。
    KeepNewer,
    /// 两份都留：把远端记录以 `key#conflict-<rev>` 另存，避免丢数据。
    KeepBoth,
}

/// 合并结果统计。
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct MergeOutcome {
    pub inserted: usize,
    pub replaced: usize,
    pub identical: usize,
    pub superseded: usize,
    /// 同 revision 但内容不同的冲突键。
    pub conflicts: Vec<String>,
    /// `KeepBoth` 下另存的冲突键。
    pub kept_both: Vec<String>,
}

// ---------------------------------------------------------------------------
// 本地同步状态存储
// ---------------------------------------------------------------------------

#[derive(Serialize, Deserialize)]
struct SyncDocument {
    version: u32,
    account_hash: String,
    revision: u64,
    records: BTreeMap<String, SyncRecord>,
}

impl SyncDocument {
    fn empty(account_hash: &str) -> Self {
        Self {
            version: ENVELOPE_VERSION,
            account_hash: account_hash.to_string(),
            revision: 0,
            records: BTreeMap::new(),
        }
    }
}

/// 本地同步状态文件。按账号哈希分目录隔离，原子写、上限校验、重启保留。
///
/// `account` 持有内存中的 openid 以派生密钥；它不会被序列化，磁盘上只见 hash。
pub struct SyncStore {
    root: PathBuf,
    namespace: SyncNamespace,
    cipher: ChaCha20Poly1305,
    max_records: usize,
    max_bytes: usize,
    doc: SyncDocument,
}

impl SyncStore {
    /// 打开（或首次创建）某账号在本地的同步状态。若磁盘上的状态属于其他账号，
    /// 直接拒绝载入（账号隔离）。
    pub fn open(root: impl Into<PathBuf>, account: AccountId) -> Result<Self> {
        Self::with_limits(root, account, MAX_RECORDS, MAX_BYTES)
    }

    /// 带上限参数的构造（测试用可收紧上限）。
    pub fn with_limits(
        root: impl Into<PathBuf>,
        account: AccountId,
        max_records: usize,
        max_bytes: usize,
    ) -> Result<Self> {
        if max_records == 0 || max_bytes == 0 {
            return Err("同步存储上限必须为正".into());
        }
        let namespace = account.namespace();
        let cipher = account.cipher()?;
        let root = root.into();
        let path = namespace.dir(&root).join("sync.json");
        let doc = match std::fs::read(&path) {
            Ok(bytes) => {
                if bytes.len() > max_bytes {
                    return Err("本地同步状态文件超过大小上限".into());
                }
                let doc: SyncDocument =
                    serde_json::from_slice(&bytes).map_err(|_| "本地同步状态损坏".to_string())?;
                if doc.account_hash != namespace.account_hash() {
                    return Err("本地同步状态属于其他微信账号，已隔离拒绝载入".into());
                }
                doc
            }
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
                SyncDocument::empty(namespace.account_hash())
            }
            Err(_) => return Err("无法读取本地同步状态".into()),
        };
        Ok(Self { root, namespace, cipher, max_records, max_bytes, doc })
    }

    pub fn account_hash(&self) -> &str {
        self.namespace.account_hash()
    }

    pub fn namespace(&self) -> &SyncNamespace {
        &self.namespace
    }

    /// 当前文档 revision（单调递增）。
    pub fn revision(&self) -> u64 {
        self.doc.revision
    }

    pub fn len(&self) -> usize {
        self.doc.records.len()
    }

    pub fn is_empty(&self) -> bool {
        self.doc.records.is_empty()
    }

    pub fn get(&self, key: &str) -> Option<&SyncRecord> {
        self.doc.records.get(key)
    }

    /// 返回按 key 排序的全部记录快照（用于推送）。
    pub fn snapshot(&self) -> Vec<SyncRecord> {
        self.doc.records.values().cloned().collect()
    }

    /// 用本账号密钥解密一条本地记录（安全取回明文）。
    pub fn reveal(&self, key: &str) -> Result<Vec<u8>> {
        let rec = self.doc.records.get(key).ok_or_else(|| format!("同步记录不存在：{key}"))?;
        open_with(&self.cipher, self.namespace.account_hash(), &rec.envelope)
    }

    /// 写入/更新一条记录：用本账号密钥加密明文，revision 递增。
    pub fn put(&mut self, key: &str, plaintext: &[u8]) -> Result<u64> {
        let key = key.trim();
        if key.is_empty() || key.len() > 200 || key.chars().any(char::is_control) {
            return Err("同步键无效".into());
        }
        if !self.doc.records.contains_key(key) && self.doc.records.len() >= self.max_records {
            return Err("同步记录数量超过上限".into());
        }
        let revision = self.doc.revision.saturating_add(1);
        let envelope = seal_with(&self.cipher, self.namespace.account_hash(), plaintext)?;
        self.doc
            .records
            .insert(key.to_string(), SyncRecord { key: key.to_string(), revision, envelope });
        self.doc.revision = revision;
        Ok(revision)
    }

    /// 合并远端记录。跨账号（任意一条信封 account_hash 不属于本账号）立即拒绝，
    /// 不做部分写入。同账号按 revision 合并，冲突按策略处理。
    pub fn merge(&mut self, incoming: Vec<SyncRecord>, policy: ConflictPolicy) -> Result<MergeOutcome> {
        // 先整体校验：任一信封跨账号 / 无法用本账号密钥校验 → 整体拒绝，保证原子语义。
        for rec in &incoming {
            if !constant_time_eq(
                rec.envelope.account_hash.as_bytes(),
                self.namespace.account_hash().as_bytes(),
            ) {
                return Err(format!("跨账号同步被拒绝：记录 {} 属于其他微信账号", rec.key));
            }
            open_with(&self.cipher, self.namespace.account_hash(), &rec.envelope)
                .map_err(|_| format!("同步记录 {} 无法用本账号密钥校验", rec.key))?;
        }

        let mut outcome = MergeOutcome::default();
        for rec in incoming {
            match self.doc.records.get(&rec.key) {
                None => {
                    self.doc.revision = self.doc.revision.max(rec.revision);
                    self.doc.records.insert(rec.key.clone(), rec);
                    outcome.inserted += 1;
                }
                Some(existing) => {
                    if rec.revision > existing.revision {
                        self.doc.revision = self.doc.revision.max(rec.revision);
                        self.doc.records.insert(rec.key.clone(), rec);
                        outcome.replaced += 1;
                    } else if rec.revision < existing.revision {
                        outcome.superseded += 1;
                    } else if existing.envelope == rec.envelope && existing.key == rec.key {
                        outcome.identical += 1;
                    } else {
                        // 同 revision、内容不同 → 冲突。
                        outcome.conflicts.push(rec.key.clone());
                        match policy {
                            ConflictPolicy::KeepNewer => {
                                if rec.envelope.created_at > existing.envelope.created_at {
                                    self.doc.records.insert(rec.key.clone(), rec);
                                }
                                outcome.replaced += 1;
                            }
                            ConflictPolicy::KeepBoth => {
                                let alias = format!("{}#conflict-{}", rec.key, rec.revision);
                                let mut kept = rec.clone();
                                kept.key = alias.clone();
                                if self.doc.records.len() < self.max_records {
                                    self.doc.revision = self.doc.revision.max(rec.revision);
                                    self.doc.records.insert(alias.clone(), kept);
                                    outcome.kept_both.push(alias);
                                }
                            }
                        }
                    }
                }
            }
        }
        Ok(outcome)
    }

    /// 原子落盘：临时文件 + fsync + rename；超上限拒绝。
    pub fn flush(&self) -> Result<()> {
        if self.doc.records.len() > self.max_records {
            return Err("同步记录数量超过上限，拒绝写入".into());
        }
        let bytes = serde_json::to_vec(&self.doc).map_err(|_| "序列化本地同步状态失败".to_string())?;
        if bytes.len() > self.max_bytes {
            return Err("本地同步状态超过大小上限，拒绝写入".into());
        }
        atomic_write(&self.root, &self.namespace, &bytes)
    }
}

fn atomic_write(root: &Path, namespace: &SyncNamespace, bytes: &[u8]) -> Result<()> {
    use std::io::Write;
    let dir = namespace.dir(root);
    std::fs::create_dir_all(&dir).map_err(|_| "创建同步目录失败".to_string())?;
    let path = dir.join("sync.json");
    let tmp = dir.join(format!(".sync-{}.tmp", crate::crypto::random_hex(8)?));
    let mut opts = std::fs::OpenOptions::new();
    opts.write(true).create_new(true);
    let mut file = opts.open(&tmp).map_err(|_| "创建同步临时文件失败".to_string())?;
    let result = file.write_all(bytes).and_then(|_| file.sync_all());
    drop(file);
    if result.and_then(|_| std::fs::rename(&tmp, &path)).is_err() {
        let _ = std::fs::remove_file(&tmp);
        return Err("写入本地同步状态失败".into());
    }
    Ok(())
}

// ---------------------------------------------------------------------------
// 云客户端接口 + 本地 Mock 云
// ---------------------------------------------------------------------------

/// 云同步客户端接口。真实实现（微信云开发 / 云托管）待接入。
pub trait CloudClient: Send + Sync {
    fn push<'a>(&'a self, records: Vec<SyncRecord>) -> BoxFuture<'a, Result<()>>;
    fn pull<'a>(&'a self, since_revision: Option<u64>) -> BoxFuture<'a, Result<Vec<SyncRecord>>>;
}

/// 本地演练/测试用云客户端——**不是**真实微信云，绝不冒充真实登录或云端存储。
pub struct LocalMockCloud {
    records: std::sync::Mutex<BTreeMap<String, SyncRecord>>,
    fail_next: std::sync::atomic::AtomicUsize,
    pushes: std::sync::atomic::AtomicUsize,
}

impl Default for LocalMockCloud {
    fn default() -> Self {
        Self::new()
    }
}

impl LocalMockCloud {
    pub fn new() -> Self {
        Self {
            records: std::sync::Mutex::new(BTreeMap::new()),
            fail_next: std::sync::atomic::AtomicUsize::new(0),
            pushes: std::sync::atomic::AtomicUsize::new(0),
        }
    }

    /// 让接下来的 `n` 次 push 失败，用于验证重试逻辑。
    pub fn fail_next(&self, n: usize) {
        self.fail_next.store(n, std::sync::atomic::Ordering::SeqCst);
    }

    pub fn push_count(&self) -> usize {
        self.pushes.load(std::sync::atomic::Ordering::SeqCst)
    }

    pub fn record_count(&self) -> usize {
        self.records.lock().unwrap().len()
    }
}

impl CloudClient for LocalMockCloud {
    fn push<'a>(&'a self, records: Vec<SyncRecord>) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            self.pushes.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
            let remaining = self.fail_next.load(std::sync::atomic::Ordering::SeqCst);
            if remaining > 0 {
                self.fail_next.store(remaining - 1, std::sync::atomic::Ordering::SeqCst);
                return Err("模拟云服务暂时不可用".into());
            }
            let mut guard = self.records.lock().unwrap();
            for rec in records {
                let replace = guard.get(&rec.key).map_or(true, |cur| rec.revision >= cur.revision);
                if replace {
                    guard.insert(rec.key.clone(), rec);
                }
            }
            Ok(())
        })
    }

    fn pull<'a>(&'a self, since_revision: Option<u64>) -> BoxFuture<'a, Result<Vec<SyncRecord>>> {
        Box::pin(async move {
            let since = since_revision.unwrap_or(0);
            let guard = self.records.lock().unwrap();
            Ok(guard.values().filter(|r| r.revision > since).cloned().collect())
        })
    }
}

/// 带重试的推送：`attempts` 至少为 1。全部失败时返回最后一次错误。
pub async fn push_with_retry(
    client: &dyn CloudClient,
    records: Vec<SyncRecord>,
    attempts: u32,
) -> Result<()> {
    let attempts = attempts.max(1);
    let mut last = String::from("未尝试推送");
    for _ in 0..attempts {
        match client.push(records.clone()).await {
            Ok(()) => return Ok(()),
            Err(e) => last = e,
        }
    }
    Err(format!("云同步推送失败（重试 {attempts} 次）：{last}"))
}

/// 把本地快照推送到云（带重试）。
pub async fn sync_up(store: &SyncStore, client: &dyn CloudClient, attempts: u32) -> Result<()> {
    push_with_retry(client, store.snapshot(), attempts).await
}

/// 从云拉取增量并合并本地（跨账号会拒绝）。
pub async fn sync_down(
    store: &mut SyncStore,
    client: &dyn CloudClient,
    policy: ConflictPolicy,
) -> Result<MergeOutcome> {
    let since = Some(store.revision());
    let incoming = client.pull(since).await?;
    store.merge(incoming, policy)
}

// ---------------------------------------------------------------------------
// 工具函数
// ---------------------------------------------------------------------------

fn to_hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

fn from_hex(s: &str) -> Result<Vec<u8>> {
    if s.len() % 2 != 0 {
        return Err("十六进制编码无效".into());
    }
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len() / 2);
    for pair in bytes.chunks(2) {
        let hi = (pair[0] as char).to_digit(16).ok_or_else(|| "十六进制编码无效".to_string())?;
        let lo = (pair[1] as char).to_digit(16).ok_or_else(|| "十六进制编码无效".to_string())?;
        out.push((hi * 16 + lo) as u8);
    }
    Ok(out)
}
