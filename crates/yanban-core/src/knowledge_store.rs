//! Local-first knowledge base: SQLite FTS5 BM25 + optional vector fusion,
//! provenance-tagged retrieval, watched-folder indexing, conversation facts,
//! conflict confirmation and daily organisation reports.
//!
//! The module never invents index state: when a local embedding model or an
//! OCR engine is not available the status API reports it explicitly and search
//! falls back to lexical FTS5 only.

use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

pub const KNOWLEDGE_SCHEMA_VERSION: u32 = 1;
const MAX_ITEM_CHARS: usize = 2 * 1024 * 1024;
const MAX_CHUNK_CHARS: usize = 800;
const CHUNK_OVERLAP: usize = 120;
const MAX_FILE_BYTES: u64 = 32 * 1024 * 1024;
const MAX_WATCH_FILES: usize = 50_000;
const DEFAULT_ORGANIZE_TIME: &str = "09:00";

pub fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis()
        .min(u64::MAX as u128) as u64
}

fn fnv1a64(bytes: &[u8]) -> String {
    let hash = bytes.iter().fold(0xcbf29ce484222325u64, |hash, byte| {
        (hash ^ u64::from(*byte)).wrapping_mul(0x100000001b3)
    });
    format!("fnv1a64:{hash:016x}")
}

fn item_id_for(prefix: &str, key: &str) -> String {
    format!("{prefix}-{}", fnv1a64(key.as_bytes()).trim_start_matches("fnv1a64:"))
}

fn is_cjk(c: char) -> bool {
    matches!(c as u32, 0x3400..=0x4DBF | 0x4E00..=0x9FFF | 0xF900..=0xFAFF)
}

/// Lexical tokens used both for indexing and querying. CJK text is expanded to
/// character bigrams so FTS5 can match partial phrases; ASCII words are kept.
pub fn lexical_terms(text: &str) -> Vec<String> {
    let lower = text.to_lowercase();
    let mut out = BTreeSet::new();
    let mut word = String::new();
    let mut cjk = String::new();
    let flush_word = |word: &mut String, out: &mut BTreeSet<String>| {
        if word.chars().count() >= 2 {
            out.insert(word.clone());
        }
        word.clear();
    };
    let flush_cjk = |cjk: &mut String, out: &mut BTreeSet<String>| {
        let chars = cjk.chars().collect::<Vec<_>>();
        if chars.len() <= 8 && chars.len() >= 2 {
            out.insert(chars.iter().collect());
        }
        for window in chars.windows(2) {
            out.insert(window.iter().collect());
        }
        cjk.clear();
    };
    for c in lower.chars() {
        if is_cjk(c) {
            flush_word(&mut word, &mut out);
            cjk.push(c);
        } else if c.is_alphanumeric() {
            flush_cjk(&mut cjk, &mut out);
            word.push(c);
        } else {
            flush_word(&mut word, &mut out);
            flush_cjk(&mut cjk, &mut out);
        }
    }
    flush_word(&mut word, &mut out);
    flush_cjk(&mut cjk, &mut out);
    out.into_iter().take(256).collect()
}

fn search_text(text: &str) -> String {
    lexical_terms(text).join(" ")
}

fn flatten_text(text: &str) -> String {
    text.split_whitespace().collect::<Vec<_>>().join(" ")
}

fn display_path(path: &Path) -> String {
    let text = path.to_string_lossy();
    text.strip_prefix(r"\\?\").unwrap_or(&text).to_string()
}

pub fn snippet_of(text: &str, max_chars: usize) -> String {
    let flat = flatten_text(text);
    if flat.chars().count() > max_chars {
        let mut out = flat.chars().take(max_chars).collect::<String>();
        out.push('…');
        out
    } else {
        flat
    }
}

fn split_chunks(text: &str) -> Vec<(usize, usize, String)> {
    let chars = text.chars().collect::<Vec<_>>();
    if chars.is_empty() {
        return Vec::new();
    }
    let mut out = Vec::new();
    let mut start = 0usize;
    while start < chars.len() {
        let end = (start + MAX_CHUNK_CHARS).min(chars.len());
        let chunk = chars[start..end].iter().collect::<String>();
        out.push((start, end, chunk));
        if end == chars.len() {
            break;
        }
        start = end.saturating_sub(CHUNK_OVERLAP);
    }
    out
}

fn normalize_content(text: &str) -> String {
    text.chars()
        .filter(|c| !c.is_whitespace() && !matches!(c, '。' | '，' | ',' | '.' | '；' | ';' | '！' | '!' | '？' | '?' | '：' | ':' | '「' | '」' | '"' | '\''))
        .flat_map(char::to_lowercase)
        .collect()
}

fn bigram_set(text: &str) -> BTreeSet<String> {
    let chars = normalize_content(text).chars().collect::<Vec<_>>();
    chars.windows(2).map(|w| w.iter().collect()).collect()
}

pub fn text_similarity(a: &str, b: &str) -> f64 {
    if a.trim() == b.trim() {
        return 1.0;
    }
    let left = bigram_set(a);
    let right = bigram_set(b);
    if left.is_empty() || right.is_empty() {
        return 0.0;
    }
    let intersection = left.intersection(&right).count() as f64;
    let union = left.union(&right).count() as f64;
    intersection / union
}

const VALUE_MARKERS: &[&str] = &["改为", "改成", "设置为", "设为", "采用", "使用", "默认是", "默认", "定为", "定在", "是", "为", "用", "叫"];

fn value_tail(text: &str) -> Option<String> {
    let normalized = flatten_text(text);
    for marker in VALUE_MARKERS {
        if let Some(index) = normalized.find(marker) {
            let mut tail = normalized[index + marker.len()..].trim().to_string();
            tail = tail.trim_matches(|c: char| matches!(c, '。' | '，' | ',' | '.' | '；' | ';' | '！' | '!' | '？' | '?' | ' ')).to_string();
            if tail.chars().count() >= 1 {
                return Some(tail);
            }
        }
    }
    None
}

fn subject_tail(text: &str) -> Option<String> {
    let normalized = flatten_text(text);
    for marker in VALUE_MARKERS {
        if let Some(index) = normalized.find(marker) {
            let mut subject = normalized[..index].trim().trim_matches(|c: char| matches!(c, '，' | ',' | '。' | '.' | ' ')).to_string();
            for filler in ["我们决定以后", "我们决定", "决定以后", "以后", "决定", "默认"] {
                subject = subject.replace(filler, "");
            }
            subject = subject.trim_end_matches("统一").trim().to_string();
            if subject.chars().count() >= 2 {
                return Some(subject);
            }
        }
    }
    None
}

/// Conservative fact/sentence extractor used when a model is unavailable.
/// It only keeps explicit, self-contained statements from actual text; it never
/// invents content.
pub fn extract_fact_candidates(user_text: &str, assistant_text: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut seen = BTreeSet::new();
    let strong = ["决定", "约定", "以后", "记住", "采用", "改为", "改成", "默认", "偏好", "喜欢", "结论", "定在", "统一用", "项目事实"];
    for source in [user_text, assistant_text] {
        let mut sentence = String::new();
        for c in source.chars().chain(std::iter::once('。')) {
            if matches!(c, '。' | '！' | '？' | '!' | '?' | '；' | ';' | '\n') {
                let text = sentence.trim().trim_matches(|c: char| matches!(c, '，' | ',' | ' ')).to_string();
                sentence.clear();
                if text.chars().count() < 6 || text.chars().count() > 400 {
                    continue;
                }
                if text.ends_with('？') || text.ends_with('?') || text.contains("吗") {
                    continue;
                }
                if strong.iter().any(|keyword| text.contains(keyword)) && seen.insert(normalize_content(&text)) {
                    out.push(text.to_string());
                }
                continue;
            }
            sentence.push(c);
        }
    }
    out.truncate(12);
    out
}

/// Heuristic conflict detection: same topic/predicate subject, different value.
pub fn facts_conflict(old: &str, new: &str) -> bool {
    if normalize_content(old) == normalize_content(new) {
        return false;
    }
    let similarity = text_similarity(old, new);
    let old_value = value_tail(old);
    let new_value = value_tail(new);
    let old_subject = subject_tail(old);
    let new_subject = subject_tail(new);
    if let (Some(a), Some(b)) = (old_subject.as_deref(), new_subject.as_deref()) {
        let same_topic = text_similarity(a, b) >= 0.6 || normalize_content(a) == normalize_content(b);
        if same_topic {
            if let (Some(x), Some(y)) = (old_value.as_deref(), new_value.as_deref()) {
                return text_similarity(x, y) < 0.75;
            }
        }
    }
    match (&old_value, &new_value) {
        (Some(a), Some(b)) => {
            let value_overlap = text_similarity(a, b);
            similarity >= 0.25 && value_overlap < 0.75
        }
        _ => similarity >= 0.72,
    }
}

fn extract_entities(text: &str) -> BTreeSet<String> {
    let mut entities = BTreeSet::new();
    let lower = text.to_lowercase();
    let stop = ["我们", "你们", "他们", "这个", "那个", "可以", "就是", "以及", "没有", "什么", "如果", "因为", "所以", "然后", "但是", "已经", "还是", "一个", "这些", "那些", "自己", "现在", "以后", "需要", "进行", "使用"];
    let mut cjk = String::new();
    let mut word = String::new();
    let flush_cjk = |run: &mut String, entities: &mut BTreeSet<String>| {
        let chars = run.chars().collect::<Vec<_>>();
        let text = chars.iter().collect::<String>();
        if chars.len() >= 2 && chars.len() <= 12 && !stop.contains(&text.as_str()) {
            entities.insert(text.clone());
        }
        for window in chars.windows(2) {
            let gram = window.iter().collect::<String>();
            if !stop.contains(&gram.as_str()) {
                entities.insert(gram);
            }
        }
        run.clear();
    };
    let flush_word = |run: &mut String, entities: &mut BTreeSet<String>| {
        if run.chars().count() >= 3 && run.chars().all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_') {
            entities.insert(run.clone());
        }
        run.clear();
    };
    for c in lower.chars() {
        if is_cjk(c) {
            flush_word(&mut word, &mut entities);
            cjk.push(c);
        } else if c.is_alphanumeric() || c == '-' || c == '_' {
            flush_cjk(&mut cjk, &mut entities);
            word.push(c);
        } else {
            flush_word(&mut word, &mut entities);
            flush_cjk(&mut cjk, &mut entities);
        }
    }
    flush_word(&mut word, &mut entities);
    flush_cjk(&mut cjk, &mut entities);
    entities.into_iter().take(80).collect()
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct KnowledgeItemView {
    pub item_id: String,
    pub kind: String,
    pub name: String,
    pub source: String,
    pub path: String,
    pub project_id: String,
    pub category: String,
    pub level: String,
    pub snippet: String,
    pub content: String,
    pub status: String,
    pub confidence: f64,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
    pub source_time_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct KnowledgeHit {
    pub item_id: String,
    pub chunk_id: String,
    pub name: String,
    pub source: String,
    pub path: String,
    pub kind: String,
    pub category: String,
    pub snippet: String,
    pub score: f64,
    pub lexical: f64,
    pub vector: f64,
    pub fusion: f64,
    pub layer: String,
    pub source_time_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct KnowledgeSearchResult {
    pub query: String,
    pub vector_enabled: bool,
    pub vector_reason: String,
    pub method: String,
    pub hits: Vec<KnowledgeHit>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct WatchFolderView {
    pub id: String,
    pub path: String,
    pub recursive: bool,
    pub file_count: usize,
    pub indexed_count: usize,
    pub error_count: usize,
    pub last_scan_ms: u64,
    pub last_error: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct WatchedFileView {
    pub file_id: String,
    pub folder_id: String,
    pub rel_path: String,
    pub name: String,
    pub ext: String,
    pub size: u64,
    pub mtime_ms: u64,
    pub status: String,
    pub error: String,
    pub indexed_at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct EmbeddingModelView {
    pub id: String,
    pub name: String,
    pub size_bytes: u64,
    pub size_label: String,
    pub url: String,
    pub downloaded: bool,
    pub path: String,
    pub sha256: String,
    pub runtime_ready: bool,
    /// 当前真实推理引擎：onnx / ngram / not_ready。
    pub engine: String,
    pub note: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct KnowledgeStatusView {
    pub schema_version: u32,
    pub fts5: bool,
    pub item_count: usize,
    pub chunk_count: usize,
    pub file_count: usize,
    pub memory_item_count: usize,
    pub vector_enabled: bool,
    pub vector_reason: String,
    pub vector_engine: String,
    pub embedding_models: Vec<EmbeddingModelView>,
    pub watched_folders: Vec<WatchFolderView>,
    pub pending_conflicts: usize,
    pub auto_ingest: bool,
    pub organize_time: String,
    pub last_report: Option<OrganizeReportView>,
    pub last_ingest_status: String,
    pub last_ingest_reason: String,
    pub last_ingest_at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct IngestLogView {
    pub id: i64,
    pub task_id: u64,
    pub status: String,
    pub reason: String,
    pub facts_added: usize,
    pub at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize, Default)]
pub struct OrganizeStats {
    pub duplicates_removed: usize,
    pub merged: usize,
    pub summaries_created: usize,
    pub entities_indexed: usize,
    pub relations_indexed: usize,
    pub expired_removed: usize,
    pub memories_merged: usize,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct OrganizeReportView {
    pub id: i64,
    pub trigger: String,
    pub at_ms: u64,
    pub stats: OrganizeStats,
    pub summary: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ConflictView {
    pub id: i64,
    pub old_kind: String,
    pub old_item_id: String,
    pub old_memory_id: i64,
    pub old_text: String,
    pub new_content: String,
    pub source: String,
    pub level: String,
    pub project_id: String,
    pub status: String,
    pub created_at_ms: u64,
    pub resolved_at_ms: u64,
}

pub struct KnowledgeStore {
    connection: Mutex<Connection>,
    directory: PathBuf,
    /// ONNX 嵌入器惰性缓存；模型/运行时未就绪时保持 None，调用方回退 n-gram。
    embedder: Mutex<Option<std::sync::Arc<crate::onnx_embed::OnnxEmbedder>>>,
}

impl KnowledgeStore {
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        fs::create_dir_all(&directory).map_err(|_| "无法创建知识库目录".to_string())?;
        register_sqlite_vec();
        let connection = Connection::open(directory.join("knowledge.db")).map_err(|_| "无法打开知识库数据库".to_string())?;
        connection
            .execute_batch(
                "PRAGMA journal_mode=WAL;
                 PRAGMA synchronous=NORMAL;
                 CREATE TABLE IF NOT EXISTS knowledge_meta(key TEXT PRIMARY KEY,value TEXT NOT NULL);
                 CREATE TABLE IF NOT EXISTS knowledge_items(
                    item_id TEXT PRIMARY KEY,
                    kind TEXT NOT NULL,
                    name TEXT NOT NULL,
                    source TEXT NOT NULL DEFAULT '',
                    path TEXT NOT NULL DEFAULT '',
                    project_id TEXT NOT NULL DEFAULT '',
                    category TEXT NOT NULL DEFAULT '',
                    level TEXT NOT NULL DEFAULT 'user',
                    content TEXT NOT NULL,
                    content_hash TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'active',
                    confidence REAL NOT NULL DEFAULT 1.0,
                    folder_id TEXT NOT NULL DEFAULT '',
                    source_time_ms INTEGER NOT NULL DEFAULT 0,
                    created_at_ms INTEGER NOT NULL,
                    updated_at_ms INTEGER NOT NULL,
                    deleted_at_ms INTEGER
                 );
                 CREATE INDEX IF NOT EXISTS knowledge_items_updated ON knowledge_items(updated_at_ms DESC);
                 CREATE TABLE IF NOT EXISTS knowledge_chunks(
                    chunk_id TEXT PRIMARY KEY,
                    item_id TEXT NOT NULL,
                    seq INTEGER NOT NULL,
                    text TEXT NOT NULL,
                    search_text TEXT NOT NULL,
                    start_char INTEGER NOT NULL DEFAULT 0,
                    end_char INTEGER NOT NULL DEFAULT 0,
                    sha256 TEXT NOT NULL DEFAULT ''
                 );
                 CREATE INDEX IF NOT EXISTS knowledge_chunks_item ON knowledge_chunks(item_id);
                 CREATE TABLE IF NOT EXISTS knowledge_entities(
                    entity TEXT NOT NULL,
                    item_id TEXT NOT NULL,
                    weight INTEGER NOT NULL DEFAULT 1,
                    PRIMARY KEY(entity,item_id)
                 );
                 CREATE TABLE IF NOT EXISTS knowledge_relations(
                    left_entity TEXT NOT NULL,
                    right_entity TEXT NOT NULL,
                    item_id TEXT NOT NULL,
                    weight INTEGER NOT NULL DEFAULT 1,
                    PRIMARY KEY(left_entity,right_entity,item_id)
                 );
                 CREATE TABLE IF NOT EXISTS watched_folders(
                    folder_id TEXT PRIMARY KEY,
                    path TEXT NOT NULL,
                    recursive INTEGER NOT NULL DEFAULT 1,
                    added_at_ms INTEGER NOT NULL,
                    last_scan_ms INTEGER NOT NULL DEFAULT 0,
                    last_error TEXT NOT NULL DEFAULT ''
                 );
                 CREATE TABLE IF NOT EXISTS watched_files(
                    file_id TEXT PRIMARY KEY,
                    folder_id TEXT NOT NULL,
                    abs_path TEXT NOT NULL,
                    rel_path TEXT NOT NULL,
                    name TEXT NOT NULL,
                    ext TEXT NOT NULL DEFAULT '',
                    size INTEGER NOT NULL DEFAULT 0,
                    mtime_ms INTEGER NOT NULL DEFAULT 0,
                    sha256 TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'pending',
                    error TEXT NOT NULL DEFAULT '',
                    item_id TEXT NOT NULL DEFAULT '',
                    indexed_at_ms INTEGER NOT NULL DEFAULT 0
                 );
                 CREATE INDEX IF NOT EXISTS watched_files_folder ON watched_files(folder_id);
                 CREATE TABLE IF NOT EXISTS knowledge_conflicts(
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    old_kind TEXT NOT NULL DEFAULT '',
                    old_item_id TEXT NOT NULL DEFAULT '',
                    old_memory_id INTEGER NOT NULL DEFAULT 0,
                    old_text TEXT NOT NULL DEFAULT '',
                    new_content TEXT NOT NULL,
                    source TEXT NOT NULL DEFAULT '',
                    level TEXT NOT NULL DEFAULT 'user',
                    project_id TEXT NOT NULL DEFAULT '',
                    status TEXT NOT NULL DEFAULT 'pending',
                    created_at_ms INTEGER NOT NULL,
                    resolved_at_ms INTEGER NOT NULL DEFAULT 0
                 );
                 CREATE TABLE IF NOT EXISTS knowledge_reports(
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    trigger TEXT NOT NULL,
                    at_ms INTEGER NOT NULL,
                    stats TEXT NOT NULL,
                    summary TEXT NOT NULL
                 );
                 CREATE TABLE IF NOT EXISTS knowledge_vectors(
                    chunk_id TEXT PRIMARY KEY,
                    vector BLOB NOT NULL,
                    dim INTEGER NOT NULL,
                    model_id TEXT NOT NULL
                 );
                 CREATE TABLE IF NOT EXISTS knowledge_ingest_log(
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    task_id INTEGER NOT NULL,
                    status TEXT NOT NULL,
                    reason TEXT NOT NULL DEFAULT '',
                    facts_added INTEGER NOT NULL DEFAULT 0,
                    at_ms INTEGER NOT NULL
                 );",
            )
            .map_err(|error| format!("初始化知识库表失败：{error}"))?;
        let fts5 = connection
            .execute_batch(
                "CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_fts USING fts5(chunk_id UNINDEXED,item_id UNINDEXED,search_text);",
            )
            .is_ok();
        let store = Self { connection: Mutex::new(connection), directory, embedder: Mutex::new(None) };
        store.set_meta("schema_version", &KNOWLEDGE_SCHEMA_VERSION.to_string())?;
        store.set_meta("fts5", if fts5 { "1" } else { "0" })?;
        if store.get_meta("organize_time")?.is_none() {
            store.set_meta("organize_time", DEFAULT_ORGANIZE_TIME)?;
        }
        if store.get_meta("auto_ingest")?.is_none() {
            store.set_meta("auto_ingest", "1")?;
        }
        Ok(store)
    }

    fn connection(&self) -> Result<std::sync::MutexGuard<'_, Connection>, String> {
        self.connection.lock().map_err(|_| "知识库状态不可用".to_string())
    }

    pub fn directory(&self) -> &Path {
        &self.directory
    }

    fn get_meta(&self, key: &str) -> Result<Option<String>, String> {
        let connection = self.connection()?;
        connection
            .query_row("SELECT value FROM knowledge_meta WHERE key=?1", params![key], |row| row.get(0))
            .optional()
            .map_err(|_| "读取知识库配置失败".to_string())
    }

    fn set_meta(&self, key: &str, value: &str) -> Result<(), String> {
        let connection = self.connection()?;
        connection
            .execute("INSERT INTO knowledge_meta(key,value) VALUES(?1,?2) ON CONFLICT(key) DO UPDATE SET value=excluded.value", params![key, value])
            .map_err(|_| "保存知识库配置失败".to_string())?;
        Ok(())
    }

    pub fn fts5_enabled(&self) -> bool {
        self.get_meta("fts5").ok().flatten().as_deref() == Some("1")
    }

    pub fn auto_ingest(&self) -> bool {
        self.get_meta("auto_ingest").ok().flatten().as_deref() != Some("0")
    }

    pub fn set_auto_ingest(&self, enabled: bool) -> Result<(), String> {
        self.set_meta("auto_ingest", if enabled { "1" } else { "0" })
    }

    pub fn organize_time(&self) -> String {
        self.get_meta("organize_time").ok().flatten().unwrap_or_else(|| DEFAULT_ORGANIZE_TIME.to_string())
    }

    pub fn set_organize_time(&self, value: &str) -> Result<(), String> {
        let trimmed = value.trim();
        let mut parts = trimmed.split(':');
        let hour = parts.next().and_then(|v| v.parse::<u32>().ok()).ok_or("时间格式不对，请填 09:00 这样")?;
        let minute = parts.next().and_then(|v| v.parse::<u32>().ok()).ok_or("时间格式不对，请填 09:00 这样")?;
        if parts.next().is_some() || hour > 23 || minute > 59 || trimmed.len() != 5 {
            return Err("时间格式不对，请填 09:00 这样（00:00–23:59）".into());
        }
        self.set_meta("organize_time", &format!("{hour:02}:{minute:02}"))
    }

    fn delete_chunks(&self, item_id: &str) -> Result<(), String> {
        let connection = self.connection()?;
        connection.execute("DELETE FROM knowledge_fts WHERE item_id=?1", params![item_id]).map_err(|_| "删除全文索引失败")?;
        connection.execute("DELETE FROM knowledge_chunks WHERE item_id=?1", params![item_id]).map_err(|_| "删除知识分块失败")?;
        connection.execute("DELETE FROM knowledge_vectors WHERE chunk_id NOT IN (SELECT chunk_id FROM knowledge_chunks)", []).ok();
        Ok(())
    }

    fn index_chunks(&self, item_id: &str, content: &str) -> Result<(), String> {
        self.delete_chunks(item_id)?;
        let fts5 = self.fts5_enabled();
        let connection = self.connection()?;
        for (seq, (start, end, text)) in split_chunks(content).into_iter().enumerate() {
            let chunk_id = format!("{item_id}#{seq}");
            let search = search_text(&text);
            connection
                .execute(
                    "INSERT INTO knowledge_chunks(chunk_id,item_id,seq,text,search_text,start_char,end_char,sha256) VALUES(?1,?2,?3,?4,?5,?6,?7,?8)",
                    params![chunk_id, item_id, seq as i64, text, search, start as i64, end as i64, crate::skills::hash(text.as_bytes())],
                )
                .map_err(|_| "写入知识分块失败")?;
            if fts5 {
                let _ = connection.execute(
                    "INSERT INTO knowledge_fts(chunk_id,item_id,search_text) VALUES(?1,?2,?3)",
                    params![chunk_id, item_id, search],
                );
            }
        }
        Ok(())
    }

    fn rebuild_entities(&self, item_id: &str, content: &str) -> Result<(), String> {
        let connection = self.connection()?;
        connection.execute("DELETE FROM knowledge_entities WHERE item_id=?1", params![item_id]).ok();
        connection.execute("DELETE FROM knowledge_relations WHERE item_id=?1", params![item_id]).ok();
        let entities = extract_entities(content);
        for entity in &entities {
            connection.execute("INSERT OR REPLACE INTO knowledge_entities(entity,item_id,weight) VALUES(?1,?2,1)", params![entity, item_id]).ok();
        }
        let list = entities.iter().take(16).collect::<Vec<_>>();
        for i in 0..list.len() {
            for j in (i + 1)..list.len() {
                let (left, right) = if list[i] < list[j] { (list[i], list[j]) } else { (list[j], list[i]) };
                connection.execute("INSERT OR REPLACE INTO knowledge_relations(left_entity,right_entity,item_id,weight) VALUES(?1,?2,?3,1)", params![left, right, item_id]).ok();
            }
        }
        Ok(())
    }

    #[allow(clippy::too_many_arguments)]
    fn write_item(
        &self,
        item_id: &str,
        kind: &str,
        name: &str,
        source: &str,
        path: &str,
        project_id: &str,
        category: &str,
        level: &str,
        content: &str,
        folder_id: &str,
        source_time_ms: u64,
        confidence: f64,
    ) -> Result<KnowledgeItemView, String> {
        if name.trim().is_empty() || name.chars().count() > 512 {
            return Err("知识条目名称须为 1–512 字符".into());
        }
        if content.trim().is_empty() || content.chars().count() > MAX_ITEM_CHARS {
            return Err("知识条目内容须为 1–2097152 字符".into());
        }
        if let Some((line, kind)) = crate::ecosystem::detect_secret(content) {
            return Err(format!("第{line}行疑似{kind}，为避免密钥进入知识库已拒绝；请移除后重试。"));
        }
        let now = now_ms();
        let hash = crate::skills::hash(content.as_bytes());
        let connection = self.connection()?;
        let existing: Option<(i64, String)> = connection
            .query_row("SELECT created_at_ms,content_hash FROM knowledge_items WHERE item_id=?1", params![item_id], |row| Ok((row.get(0)?, row.get(1)?)))
            .optional()
            .map_err(|_| "读取知识条目失败")?;
        let created = existing.as_ref().map(|(at, _)| *at as u64).unwrap_or(now);
        connection
            .execute(
                "INSERT INTO knowledge_items(item_id,kind,name,source,path,project_id,category,level,content,content_hash,status,confidence,folder_id,source_time_ms,created_at_ms,updated_at_ms,deleted_at_ms)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,'active',?11,?12,?13,?14,?15,NULL)
                 ON CONFLICT(item_id) DO UPDATE SET kind=excluded.kind,name=excluded.name,source=excluded.source,path=excluded.path,project_id=excluded.project_id,category=excluded.category,level=excluded.level,content=excluded.content,content_hash=excluded.content_hash,status='active',confidence=excluded.confidence,folder_id=excluded.folder_id,source_time_ms=excluded.source_time_ms,updated_at_ms=excluded.updated_at_ms,deleted_at_ms=NULL",
                params![item_id, kind, name.trim(), source.trim(), path.trim(), project_id.trim(), category.trim(), level, content, hash, confidence, folder_id, source_time_ms as i64, created as i64, now as i64],
            )
            .map_err(|error| format!("写入知识条目失败：{error}"))?;
        drop(connection);
        self.index_chunks(item_id, content)?;
        self.rebuild_entities(item_id, content)?;
        Ok(KnowledgeItemView {
            item_id: item_id.to_string(),
            kind: kind.to_string(),
            name: name.trim().to_string(),
            source: source.trim().to_string(),
            path: path.trim().to_string(),
            project_id: project_id.trim().to_string(),
            category: category.trim().to_string(),
            level: level.to_string(),
            snippet: snippet_of(content, 180),
            content: content.to_string(),
            status: "已索引".into(),
            confidence,
            created_at_ms: created,
            updated_at_ms: now,
            source_time_ms,
        })
    }

    pub fn add_manual_item(&self, name: &str, content: &str, level: &str, project_id: &str) -> Result<KnowledgeItemView, String> {
        if level != "user" && level != "project" {
            return Err("知识层级须为 user 或 project".into());
        }
        let stamp = now_ms();
        let id = item_id_for("manual", &format!("{name}|{content}|{stamp}"));
        self.write_item(&id, "manual", name, "手动添加", "", project_id, "资料", level, content, "", now_ms(), 1.0)
    }

    pub fn add_memory_item(&self, content: &str, level: &str, project_id: &str, source: &str, _task_id: u64, confidence: f64) -> Result<KnowledgeItemView, String> {
        // 任务24 ECC instinct 机制：置信度先校验再入库/参与排名，
        // 非有限值拒绝，越界值钳制到 0..=1，避免污染召回排序。
        if !confidence.is_finite() { return Err("记忆置信度无效".into()); }
        let confidence = confidence.clamp(0.0, 1.0);
        let id = item_id_for("memory", &format!("{source}|{content}"));
        self.write_item(&id, "memory", &snippet_of(content, 40), source, "", project_id, "记忆", level, content, "", now_ms(), confidence)
    }

    pub fn upsert_conversation_item(&self, task_id: u64, title: &str, project_id: &str, content: &str, at_ms: u64) -> Result<KnowledgeItemView, String> {
        let id = format!("conversation-{task_id}");
        let fallback = format!("对话 #{task_id}");
        let name = if title.trim().is_empty() { fallback.as_str() } else { title };
        self.write_item(&id, "conversation", name, &format!("对话 #{task_id}"), "", project_id, "对话", "user", content, "", at_ms, 0.8)
    }

    pub fn add_library_item(&self, item_id: &str, name: &str, source: &str, path: &str, category: &str, content: &str, at_ms: u64) -> Result<KnowledgeItemView, String> {
        self.write_item(item_id, "file", name, source, path, "", category, "user", content, "", at_ms, 1.0)
    }

    pub fn delete_item(&self, item_id: &str) -> Result<(), String> {
        self.delete_chunks(item_id)?;
        let connection = self.connection()?;
        connection.execute("UPDATE knowledge_items SET deleted_at_ms=?2,updated_at_ms=?2 WHERE item_id=?1", params![item_id, now_ms() as i64]).map_err(|_| "删除知识条目失败")?;
        Ok(())
    }

    /// 删除对话时一并真删其自动入库条目（分块/向量/全文索引/实体全清，重启不复活）。
    pub fn delete_conversation_item(&self, task_id: u64) -> Result<(), String> {
        self.hard_delete_item(&format!("conversation-{task_id}"))
    }

    fn hard_delete_item(&self, item_id: &str) -> Result<(), String> {
        self.delete_chunks(item_id)?;
        let connection = self.connection()?;
        connection.execute("DELETE FROM knowledge_entities WHERE item_id=?1", params![item_id]).ok();
        connection.execute("DELETE FROM knowledge_relations WHERE item_id=?1", params![item_id]).ok();
        connection.execute("DELETE FROM knowledge_items WHERE item_id=?1", params![item_id]).map_err(|_| "删除知识条目失败")?;
        Ok(())
    }

    /// 启动清理：已删除对话的历史孤儿条目一律清除；现存与归档对话保留。
    pub fn purge_orphan_conversation_items(&self, existing_task_ids: &[u64]) -> Result<usize, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare("SELECT item_id FROM knowledge_items WHERE kind='conversation'")
            .map_err(|_| "无法读取对话知识条目")?;
        let ids = statement
            .query_map([], |row| row.get::<_, String>(0))
            .map_err(|_| "无法读取对话知识条目")?
            .collect::<Result<Vec<_>, _>>()
            .map_err(|_| "对话知识条目行损坏")?;
        drop(statement);
        drop(connection);
        let mut removed = 0;
        for item_id in ids {
            let keep = item_id
                .strip_prefix("conversation-")
                .and_then(|rest| rest.parse::<u64>().ok())
                .map(|task_id| existing_task_ids.contains(&task_id))
                .unwrap_or(false);
            if !keep {
                self.hard_delete_item(&item_id)?;
                removed += 1;
            }
        }
        Ok(removed)
    }

    pub fn get_item(&self, item_id: &str) -> Result<Option<KnowledgeItemView>, String> {
        let connection = self.connection()?;
        connection
            .query_row(
                "SELECT item_id,kind,name,source,path,project_id,category,level,content,status,confidence,created_at_ms,updated_at_ms,source_time_ms FROM knowledge_items WHERE item_id=?1 AND deleted_at_ms IS NULL",
                params![item_id],
                |row| {
                    let content: String = row.get(8)?;
                    Ok(KnowledgeItemView {
                        item_id: row.get(0)?,
                        kind: row.get(1)?,
                        name: row.get(2)?,
                        source: row.get(3)?,
                        path: row.get(4)?,
                        project_id: row.get(5)?,
                        category: row.get(6)?,
                        level: row.get(7)?,
                        snippet: snippet_of(&content, 180),
                        content,
                        status: row.get(9)?,
                        confidence: row.get(10)?,
                        created_at_ms: row.get::<_, i64>(11)? as u64,
                        updated_at_ms: row.get::<_, i64>(12)? as u64,
                        source_time_ms: row.get::<_, i64>(13)? as u64,
                    })
                },
            )
            .optional()
            .map_err(|_| "读取知识条目失败".to_string())
    }

    pub fn list_items(&self, query: &str, limit: usize) -> Result<Vec<KnowledgeItemView>, String> {
        let connection = self.connection()?;
        let query = query.trim();
        let limit = limit.clamp(1, 500) as i64;
        let mut statement = connection
            .prepare(
                "SELECT item_id,kind,name,source,path,project_id,category,level,content,status,confidence,created_at_ms,updated_at_ms,source_time_ms
                 FROM knowledge_items WHERE deleted_at_ms IS NULL
                   AND (?1='' OR name LIKE '%'||?1||'%' OR content LIKE '%'||?1||'%' OR source LIKE '%'||?1||'%' OR path LIKE '%'||?1||'%')
                 ORDER BY updated_at_ms DESC, item_id LIMIT ?2",
            )
            .map_err(|_| "读取知识列表失败")?;
        let rows = statement
            .query_map(params![query, limit], |row| {
                let content: String = row.get(8)?;
                Ok(KnowledgeItemView {
                    item_id: row.get(0)?,
                    kind: row.get(1)?,
                    name: row.get(2)?,
                    source: row.get(3)?,
                    path: row.get(4)?,
                    project_id: row.get(5)?,
                    category: row.get(6)?,
                    level: row.get(7)?,
                    snippet: snippet_of(&content, 180),
                    content,
                    status: row.get(9)?,
                    confidence: row.get(10)?,
                    created_at_ms: row.get::<_, i64>(11)? as u64,
                    updated_at_ms: row.get::<_, i64>(12)? as u64,
                    source_time_ms: row.get::<_, i64>(13)? as u64,
                })
            })
            .map_err(|_| "读取知识列表失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取知识列表失败".to_string())
    }

    fn lexical_rank(&self, query: &str, limit: usize) -> Result<Vec<(String, f64)>, String> {
        let terms = lexical_terms(query);
        if terms.is_empty() {
            return Ok(Vec::new());
        }
        if self.fts5_enabled() {
            let tokens = terms.iter().take(64).map(|term| format!("\"{}\"", term.replace('"', ""))).collect::<Vec<_>>();
            {
                let expression = tokens.join(" AND ");
                let maybe_rows = {
                    let connection = self.connection()?;
                    let mut statement = match connection.prepare(
                        "SELECT f.chunk_id,i.item_id,bm25(knowledge_fts) FROM knowledge_fts f JOIN knowledge_items i ON i.item_id=f.item_id WHERE knowledge_fts MATCH ?1 AND i.deleted_at_ms IS NULL ORDER BY bm25(knowledge_fts) LIMIT ?2",
                    ) {
                        Ok(statement) => statement,
                        Err(_) => return self.like_rank(query, limit),
                    };
                    let rows = statement
                        .query_map(params![expression, (limit * 4).max(32) as i64], |row| {
                            Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, f64>(2)?))
                        })
                        .map_err(|_| "全文检索失败".to_string())?;
                    rows.flatten().collect::<Vec<_>>()
                };
                if !maybe_rows.is_empty() {
                    let mut per_item: BTreeMap<String, f64> = BTreeMap::new();
                    for (_, item, score) in maybe_rows {
                        let entry = per_item.entry(item).or_insert(0.0);
                        let score = -score;
                        if score > *entry {
                            *entry = score;
                        }
                    }
                    let mut ranked = per_item.into_iter().collect::<Vec<_>>();
                    ranked.sort_by(|a, b| b.1.total_cmp(&a.1));
                    return Ok(ranked.into_iter().take(limit).collect());
                }
            }
        }
        self.like_rank(query, limit)
    }

    fn like_rank(&self, query: &str, limit: usize) -> Result<Vec<(String, f64)>, String> {
        let connection = self.connection()?;
        let terms = lexical_terms(query);
        let mut statement = connection
            .prepare("SELECT c.chunk_id,c.item_id,c.text FROM knowledge_chunks c JOIN knowledge_items i ON i.item_id=c.item_id WHERE i.deleted_at_ms IS NULL LIMIT 20000")
            .map_err(|_| "读取知识分块失败")?;
        let rows = statement
            .query_map([], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, String>(2)?)))
            .map_err(|_| "读取知识分块失败")?;
        let mut per_item: BTreeMap<String, f64> = BTreeMap::new();
        for row in rows.flatten() {
            let text = row.2.to_lowercase();
            let hits = terms.iter().filter(|term| text.contains(term.as_str())).count();
            if hits == terms.len().max(1) {
                let score = hits as f64 / terms.len().max(1) as f64;
                let entry = per_item.entry(row.1).or_insert(0.0);
                if score > *entry {
                    *entry = score;
                }
            }
        }
        let mut ranked = per_item.into_iter().collect::<Vec<_>>();
        ranked.sort_by(|a, b| b.1.total_cmp(&a.1));
        Ok(ranked.into_iter().take(limit).collect())
    }

    fn vector_ready(&self) -> bool {
        self.get_meta("embedding_ready").ok().flatten().as_deref() == Some("1")
    }

    fn vector_reason(&self) -> String {
        if self.vector_ready() {
            return if self.active_embedding_engine() == "onnx" {
                "本地向量检索已启用：BGE/GTE ONNX 神经嵌入（tract-onnx 真推理），与 BM25 经 RRF 融合；向量存放在 SQLite BLOB，余弦距离由静态链接的 sqlite-vec（vec_distance_cosine）在 SQL 内计算；离线可用。".into()
            } else {
                "本地向量检索已启用：当前为 Rust 本地 n-gram 384 维嵌入（ONNX 模型/运行时未就绪，如实标注），与 BM25 经 RRF 融合；离线可用。".into()
            };
        }
        match self.get_meta("embedding_model_id").ok().flatten() {
            Some(id) if !id.is_empty() => format!("向量未启用：本地嵌入模型 {id} 已下载，点「启用向量」建索引后开启；{}。", self.get_meta("embedding_engine_error").ok().flatten().filter(|v| !v.is_empty()).unwrap_or_else(|| "ONNX 运行时未就绪时回退 Rust n-gram".into())),
            _ => "向量未启用：未启用本地向量索引；全文检索（SQLite FTS5 BM25）独立可用。启用后与 BM25 经 RRF 融合".into(),
        }
    }

    pub fn search(&self, query: &str, limit: usize, project_id: Option<&str>, include_conversation: bool) -> Result<KnowledgeSearchResult, String> {
        let query = query.trim();
        if query.is_empty() || query.len() > 1000 {
            return Err("查询须为 1–1000 字节".into());
        }
        let limit = limit.clamp(1, 50);
        let (chunks_results, _) = self.search_chunks(query, limit, project_id, include_conversation)?;
        let vector_enabled = self.vector_ready();
        let mut hits = Vec::new();
        for (rank, (chunk_id, item_id, lexical, vector, text)) in chunks_results.into_iter().enumerate() {
            let meta = {
                let connection = self.connection()?;
                connection
                    .query_row(
                        "SELECT i.name,i.source,i.path,i.kind,i.category,i.source_time_ms FROM knowledge_items i WHERE i.item_id=?1 AND i.deleted_at_ms IS NULL",
                        params![item_id],
                        |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, String>(2)?, row.get::<_, String>(3)?, row.get::<_, String>(4)?, row.get::<_, i64>(5)?)),
                    )
                    .optional()
                    .map_err(|_| "读取命中出处失败")?
            };
            let Some((name, source, path, kind, category, source_time_ms)) = meta else { continue; };
            let fusion = 1.0 / (61.0 + rank as f64);
            let coverage = {
                let lower = text.to_lowercase();
                let terms = lexical_terms(query);
                terms.iter().filter(|term| lower.contains(term.as_str())).count() as f64 / terms.len().max(1) as f64
            };
            let entity_match = self.item_entity_match(&item_id, query)?;
            let layer = if entity_match { "实体" } else { "主题" };
            let entity_boost = if entity_match { 0.8 } else { 0.0 };
            hits.push(KnowledgeHit {
                item_id: item_id.clone(),
                chunk_id,
                name,
                source,
                path,
                kind,
                category,
                snippet: snippet_of(&text, 260),
                score: coverage * 2.0 + fusion * 100.0 + lexical + vector * 2.0 + entity_boost,
                lexical,
                vector,
                fusion,
                layer: layer.into(),
                source_time_ms: source_time_ms as u64,
            });
        }
        hits.sort_by(|a, b| b.score.total_cmp(&a.score).then(a.item_id.cmp(&b.item_id)));
        hits.truncate(limit);
        let method = if vector_enabled {
            "SQLite FTS5 BM25 + 本地向量余弦 → RRF 融合".to_string()
        } else {
            "SQLite FTS5 BM25（向量未启用，未伪称混合检索）".to_string()
        };
        Ok(KnowledgeSearchResult { query: query.into(), vector_enabled, vector_reason: self.vector_reason(), method, hits })
    }

    fn item_entity_match(&self, item_id: &str, query: &str) -> Result<bool, String> {
        let terms = lexical_terms(query);
        if terms.is_empty() {
            return Ok(false);
        }
        let connection = self.connection()?;
        let mut statement = connection.prepare("SELECT entity FROM knowledge_entities WHERE item_id=?1").map_err(|_| "读取知识实体失败")?;
        let rows = statement.query_map(params![item_id], |row| row.get::<_, String>(0)).map_err(|_| "读取知识实体失败")?;
        let entities = rows.flatten().collect::<Vec<String>>();
        Ok(entities.iter().any(|entity| terms.iter().any(|term| entity.contains(term.as_str()) || term.contains(entity))))
    }

    #[allow(clippy::type_complexity)]
    fn search_chunks(&self, query: &str, limit: usize, project_id: Option<&str>, include_conversation: bool) -> Result<(Vec<(String, String, f64, f64, String)>, String), String> {
        let lexical_ranked = self.lexical_rank(query, limit * 4)?;
        let vector_ranked = if self.vector_ready() {
            self.vector_rank(query, limit * 4).unwrap_or_else(|error| { let _ = self.set_meta("embedding_engine_error", &error); Vec::new() })
        } else { Vec::new() };
        let lexical_map: std::collections::HashMap<String, f64> = lexical_ranked.iter().cloned().collect();
        let vector_map: std::collections::HashMap<String, f64> = vector_ranked.iter().cloned().collect();
        let fused = crate::task20::rrf_fuse(
            &lexical_ranked.iter().map(|(id, _)| id.clone()).collect::<Vec<_>>(),
            &vector_ranked.iter().map(|(id, _)| id.clone()).collect::<Vec<_>>(), 60.0);
        let ranked: Vec<(String, f64)> = fused.into_iter().map(|(id, score)| (id, score * 100.0)).collect();
        let allowed = self.allowed_items(project_id, include_conversation)?;
        let connection = self.connection()?;
        let mut out = Vec::new();
        for (item_id, lexical) in ranked {
            if !allowed.contains(&item_id) {
                continue;
            }
            let best: Option<(String, String)> = connection
                .query_row(
                    "SELECT chunk_id,text FROM knowledge_chunks WHERE item_id=?1 ORDER BY seq LIMIT 1",
                    params![item_id],
                    |row| Ok((row.get(0)?, row.get(1)?)),
                )
                .optional()
                .map_err(|_| "读取知识分块失败")?;
            let Some((chunk_id, text)) = best else { continue; };
            // Pick the chunk with most query-term hits when available.
            let terms = lexical_terms(query);
            let mut best_chunk = (chunk_id, text);
            let mut statement = connection.prepare("SELECT chunk_id,text FROM knowledge_chunks WHERE item_id=?1").map_err(|_| "读取知识分块失败")?;
            let rows = statement.query_map(params![item_id], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))).map_err(|_| "读取知识分块失败")?;
            let mut best_hits = terms.iter().filter(|term| best_chunk.1.to_lowercase().contains(term.as_str())).count();
            for row in rows.flatten() {
                let hits = terms.iter().filter(|term| row.1.to_lowercase().contains(term.as_str())).count();
                if hits > best_hits {
                    best_hits = hits;
                    best_chunk = row;
                }
            }
            let vector = vector_map.get(&item_id).copied().unwrap_or(0.0);
            let lexical = lexical_map.get(&item_id).copied().unwrap_or(lexical);
            out.push((best_chunk.0, item_id, lexical, vector, best_chunk.1));
            if out.len() >= limit * 4 {
                break;
            }
        }
        drop(connection);
        Ok((out, self.vector_reason()))
    }

    fn allowed_items(&self, project_id: Option<&str>, include_conversation: bool) -> Result<HashSet<String>, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare("SELECT item_id,kind,level,project_id FROM knowledge_items WHERE deleted_at_ms IS NULL")
            .map_err(|_| "读取知识条目失败")?;
        let rows = statement
            .query_map([], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, String>(2)?, row.get::<_, String>(3)?)))
            .map_err(|_| "读取知识条目失败")?;
        let mut allowed = HashSet::new();
        for row in rows.flatten() {
            let (item_id, kind, level, item_project) = row;
            if !include_conversation && matches!(kind.as_str(), "conversation" | "memory") {
                continue;
            }
            if level == "project" {
                if let Some(project) = project_id.filter(|value| !value.is_empty()) {
                    if item_project == project {
                        allowed.insert(item_id);
                    }
                }
            } else {
                allowed.insert(item_id);
            }
        }
        Ok(allowed)
    }

    /// Context block injected into a task. Files/manual entries are always
    /// eligible; conversation-derived memory is only included when the local
    /// memory switch is on and auto-ingest is enabled.
    pub fn context_block(&self, query: &str, project_id: Option<&str>, include_conversation: bool, limit: usize) -> Result<String, String> {
        if query.trim().is_empty() {
            return Ok(String::new());
        }
        let result = self.search(query, limit, project_id, include_conversation)?;
        if result.hits.is_empty() {
            return Ok(String::new());
        }
        let mut out = String::from("\n<yanban-知识库检索>\n以下为本地知识库中与当前问题相关的片段。引用时必须写明《名称》（来源），不得凭空编造出处。\n");
        for (index, hit) in result.hits.iter().enumerate() {
            let time = if hit.source_time_ms > 0 {
                format!("，时间 {}", format_ms(hit.source_time_ms))
            } else {
                String::new()
            };
            out.push_str(&format!(
                "[知识{}] 《{}》（来源：{}，类型：{}，层级：{}{}）\n{}\n",
                index + 1,
                hit.name,
                if hit.source.is_empty() { "本地知识库" } else { &hit.source },
                hit.kind,
                if hit.kind == "file" { "文件" } else { "知识" },
                time,
                hit.snippet
            ));
        }
        out.push_str(&format!("检索方式：{}。\n</yanban-知识库检索>", result.method));
        Ok(out)
    }

    /* ---------- watched folders ---------- */

    pub fn add_folder(&self, path: &str) -> Result<WatchFolderView, String> {
        let trimmed = path.trim();
        if trimmed.is_empty() {
            return Err("请提供要监听的文件夹路径".into());
        }
        let canonical = fs::canonicalize(trimmed).map_err(|error| format!("文件夹不可访问：{}", error.kind()))?;
        if !canonical.is_dir() {
            return Err("指定路径不是文件夹".into());
        }
        let id = item_id_for("folder", &canonical.to_string_lossy());
        {
            let connection = self.connection()?;
            connection
                .execute(
                    "INSERT INTO watched_folders(folder_id,path,recursive,added_at_ms) VALUES(?1,?2,1,?3) ON CONFLICT(folder_id) DO UPDATE SET path=excluded.path",
                    params![id, display_path(&canonical), now_ms() as i64],
                )
                .map_err(|_| "保存监听文件夹失败")?;
        }
        self.scan_folder(&id)?;
        self.folder_view(&id)?.ok_or_else(|| "监听文件夹保存后读取失败".into())
    }

    pub fn remove_folder(&self, folder_id: &str) -> Result<(), String> {
        let items = {
            let connection = self.connection()?;
            let mut statement = connection.prepare("SELECT item_id FROM knowledge_items WHERE folder_id=?1 AND deleted_at_ms IS NULL").map_err(|_| "读取文件夹条目失败")?;
            let rows = statement.query_map(params![folder_id], |row| row.get::<_, String>(0)).map_err(|_| "读取文件夹条目失败")?;
            rows.flatten().collect::<Vec<_>>()
        };
        for item in items {
            self.delete_item(&item)?;
        }
        let connection = self.connection()?;
        connection.execute("DELETE FROM watched_files WHERE folder_id=?1", params![folder_id]).map_err(|_| "删除监听文件记录失败")?;
        connection.execute("DELETE FROM watched_folders WHERE folder_id=?1", params![folder_id]).map_err(|_| "删除监听文件夹失败")?;
        Ok(())
    }

    pub fn folders(&self) -> Result<Vec<WatchFolderView>, String> {
        let ids = {
            let connection = self.connection()?;
            let mut statement = connection.prepare("SELECT folder_id FROM watched_folders ORDER BY added_at_ms").map_err(|_| "读取监听文件夹失败")?;
            let rows = statement.query_map([], |row| row.get::<_, String>(0)).map_err(|_| "读取监听文件夹失败")?;
            rows.flatten().collect::<Vec<_>>()
        };
        let mut out = Vec::new();
        for id in ids {
            if let Some(view) = self.folder_view(&id)? {
                out.push(view);
            }
        }
        Ok(out)
    }

    fn folder_view(&self, folder_id: &str) -> Result<Option<WatchFolderView>, String> {
        let connection = self.connection()?;
        let folder = connection
            .query_row("SELECT folder_id,path,recursive,last_scan_ms,last_error FROM watched_folders WHERE folder_id=?1", params![folder_id], |row| {
                Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, i64>(2)?, row.get::<_, i64>(3)?, row.get::<_, String>(4)?))
            })
            .optional()
            .map_err(|_| "读取监听文件夹失败")?;
        let Some((id, path, recursive, last_scan_ms, last_error)) = folder else { return Ok(None); };
        let file_count: i64 = connection.query_row("SELECT COUNT(*) FROM watched_files WHERE folder_id=?1", params![folder_id], |row| row.get(0)).map_err(|_| "统计监听文件失败")?;
        let indexed_count: i64 = connection.query_row("SELECT COUNT(*) FROM watched_files WHERE folder_id=?1 AND status='indexed'", params![folder_id], |row| row.get(0)).map_err(|_| "统计监听文件失败")?;
        let error_count: i64 = connection.query_row("SELECT COUNT(*) FROM watched_files WHERE folder_id=?1 AND status IN ('error','ocr_unavailable','unsupported')", params![folder_id], |row| row.get(0)).map_err(|_| "统计监听文件失败")?;
        Ok(Some(WatchFolderView { id, path, recursive: recursive != 0, file_count: file_count as usize, indexed_count: indexed_count as usize, error_count: error_count as usize, last_scan_ms: last_scan_ms as u64, last_error }))
    }

    pub fn watched_files(&self, folder_id: Option<&str>) -> Result<Vec<WatchedFileView>, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare(
                "SELECT file_id,folder_id,rel_path,name,ext,size,mtime_ms,status,error,indexed_at_ms FROM watched_files
                 WHERE ?1='' OR folder_id=?1 ORDER BY rel_path LIMIT 5000",
            )
            .map_err(|_| "读取监听文件失败")?;
        let rows = statement
            .query_map(params![folder_id.unwrap_or("")], |row| {
                Ok(WatchedFileView {
                    file_id: row.get(0)?,
                    folder_id: row.get(1)?,
                    rel_path: row.get(2)?,
                    name: row.get(3)?,
                    ext: row.get(4)?,
                    size: row.get::<_, i64>(5)? as u64,
                    mtime_ms: row.get::<_, i64>(6)? as u64,
                    status: row.get(7)?,
                    error: row.get(8)?,
                    indexed_at_ms: row.get::<_, i64>(9)? as u64,
                })
            })
            .map_err(|_| "读取监听文件失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取监听文件失败".to_string())
    }

    pub fn scan_folder(&self, folder_id: &str) -> Result<usize, String> {
        let (root, recursive) = {
            let connection = self.connection()?;
            connection
                .query_row("SELECT path,recursive FROM watched_folders WHERE folder_id=?1", params![folder_id], |row| Ok((row.get::<_, String>(0)?, row.get::<_, i64>(1)?)))
                .optional()
                .map_err(|_| "读取监听文件夹失败")?
                .ok_or("找不到监听文件夹")?
        };
        let root_path = fs::canonicalize(&root).map_err(|_| "监听文件夹已不可访问")?;
        let mut queue = vec![(root_path.clone(), String::new(), 0u32)];
        let mut seen = HashSet::new();
        let mut files = Vec::new();
        while let Some((path, rel, depth)) = queue.pop() {
            if files.len() >= MAX_WATCH_FILES {
                break;
            }
            let Ok(entries) = fs::read_dir(&path) else { continue; };
            for entry in entries.flatten() {
                let file_type = match entry.file_type() { Ok(value) => value, Err(_) => continue };
                if file_type.is_symlink() { continue; }
                let child = entry.path();
                let rel_child = if rel.is_empty() { entry.file_name().to_string_lossy().to_string() } else { format!("{rel}/{}", entry.file_name().to_string_lossy()) };
                if file_type.is_dir() {
                    if recursive != 0 && depth < 32 { queue.push((child, rel_child, depth + 1)); }
                } else if file_type.is_file() {
                    files.push((child, rel_child));
                }
            }
        }
        let mut indexed = 0usize;
        for (path, rel) in &files {
            let Ok(canonical) = fs::canonicalize(path) else { continue; };
            if !canonical.starts_with(&root_path) { continue; }
            let name = canonical.file_name().map(|v| v.to_string_lossy().to_string()).unwrap_or_default();
            let ext = name.rsplit('.').next().unwrap_or("").to_ascii_lowercase();
            let Ok(metadata) = fs::metadata(&canonical) else { continue; };
            let size = metadata.len();
            let mtime_ms = metadata.modified().ok().and_then(|time| time.duration_since(UNIX_EPOCH).ok()).map(|d| d.as_millis() as u64).unwrap_or(0);
            let file_id = item_id_for("file", &canonical.to_string_lossy());
            seen.insert(file_id.clone());
            let supported = matches!(ext.as_str(), "md" | "markdown" | "txt" | "pdf" | "docx" | "xlsx" | "xls" | "xlsb" | "ods" | "pptx" | "csv");
            let image = matches!(ext.as_str(), "png" | "jpg" | "jpeg" | "webp" | "bmp" | "tif" | "tiff");
            if !supported && !image {
                self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "unsupported", "不支持的扩展名，未提取", "").ok();
                continue;
            }
            if size > MAX_FILE_BYTES {
                self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "error", "文件超过32MiB，未索引", "").ok();
                continue;
            }
            if image {
                self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "ocr_unavailable", "未检测到OCR引擎，图片文字未提取", "").ok();
                continue;
            }
            let bytes = match fs::read(&canonical) {
                Ok(value) => value,
                Err(error) => {
                    self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "error", &format!("读取失败：{}", error.kind()), "").ok();
                    continue;
                }
            };
            let hash = crate::skills::hash(&bytes);
            let previous = {
                let connection = self.connection()?;
                connection
                    .query_row("SELECT sha256,status,item_id FROM watched_files WHERE file_id=?1", params![file_id], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, String>(2)?)))
                    .optional()
                    .map_err(|_| "读取监听文件记录失败")?
            };
            if let Some((old_hash, status, item_id)) = &previous {
                if old_hash == &hash && status == "indexed" && !item_id.is_empty() {
                    self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "indexed", "", item_id).ok();
                    continue;
                }
            }
            let document = match crate::documents::read(&name, &bytes) {
                Ok(value) => value,
                Err(error) => {
                    if let Some((_, _, item_id)) = &previous {
                        if !item_id.is_empty() { self.delete_item(item_id).ok(); }
                    }
                    self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "error", &format!("提取失败：{error}"), "").ok();
                    continue;
                }
            };
            let text = document.text();
            if text.trim().is_empty() {
                self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "error", "未提取到文本", "").ok();
                continue;
            }
            let item_id = item_id_for("file", &canonical.to_string_lossy());
            let category = crate::ecosystem::classify_category(&name, rel, "imported-folder");
            self.write_item(&item_id, "file", &name, &root, &display_path(&canonical), "", &category, "user", &text, folder_id, mtime_ms, 1.0)?;
            self.record_watched_file(&file_id, folder_id, &canonical, rel, &name, &ext, size, mtime_ms, "indexed", "", &item_id).ok();
            indexed += 1;
        }
        // Remove index rows for files that disappeared from the folder.
        let gone = {
            let connection = self.connection()?;
            let mut statement = connection.prepare("SELECT file_id,item_id FROM watched_files WHERE folder_id=?1").map_err(|_| "读取监听文件失败")?;
            let rows = statement.query_map(params![folder_id], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))).map_err(|_| "读取监听文件失败")?;
            rows.flatten().filter(|row| !seen.contains(&row.0)).collect::<Vec<_>>()
        };
        for row in gone {
            if !row.1.is_empty() {
                self.delete_item(&row.1).ok();
            }
            let connection = self.connection()?;
            connection.execute("DELETE FROM watched_files WHERE file_id=?1", params![row.0]).ok();
        }
        {
            let connection = self.connection()?;
            connection.execute("UPDATE watched_folders SET last_scan_ms=?2,last_error='' WHERE folder_id=?1", params![folder_id, now_ms() as i64]).ok();
        }
        Ok(indexed)
    }

    #[allow(clippy::too_many_arguments)]
    fn record_watched_file(&self, file_id: &str, folder_id: &str, path: &Path, rel: &str, name: &str, ext: &str, size: u64, mtime_ms: u64, status: &str, error: &str, item_id: &str) -> Result<(), String> {
        let connection = self.connection()?;
        connection
            .execute(
                "INSERT INTO watched_files(file_id,folder_id,abs_path,rel_path,name,ext,size,mtime_ms,sha256,status,error,item_id,indexed_at_ms)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,'',?9,?10,?11,?12)
                 ON CONFLICT(file_id) DO UPDATE SET folder_id=excluded.folder_id,abs_path=excluded.abs_path,rel_path=excluded.rel_path,name=excluded.name,ext=excluded.ext,size=excluded.size,mtime_ms=excluded.mtime_ms,status=excluded.status,error=excluded.error,item_id=excluded.item_id,indexed_at_ms=excluded.indexed_at_ms",
                params![file_id, folder_id, display_path(path), rel, name, ext, size as i64, mtime_ms as i64, status, error, item_id, now_ms() as i64],
            )
            .map_err(|_| "写入监听文件记录失败")?;
        Ok(())
    }

    /* ---------- conflicts ---------- */

    pub fn add_conflict(&self, old_kind: &str, old_item_id: &str, old_memory_id: i64, old_text: &str, new_content: &str, source: &str, level: &str, project_id: &str) -> Result<i64, String> {
        let connection = self.connection()?;
        connection
            .execute(
                "INSERT INTO knowledge_conflicts(old_kind,old_item_id,old_memory_id,old_text,new_content,source,level,project_id,status,created_at_ms) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,'pending',?9)",
                params![old_kind, old_item_id, old_memory_id, old_text, new_content, source, level, project_id, now_ms() as i64],
            )
            .map_err(|_| "写入待确认冲突失败")?;
        Ok(connection.last_insert_rowid())
    }

    pub fn conflicts(&self, include_resolved: bool) -> Result<Vec<ConflictView>, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare(
                "SELECT id,old_kind,old_item_id,old_memory_id,old_text,new_content,source,level,project_id,status,created_at_ms,resolved_at_ms
                 FROM knowledge_conflicts WHERE ?1=1 OR status='pending' ORDER BY created_at_ms DESC LIMIT 500",
            )
            .map_err(|_| "读取待确认冲突失败")?;
        let rows = statement
            .query_map(params![if include_resolved { 1 } else { 0 }], |row| {
                Ok(ConflictView {
                    id: row.get(0)?,
                    old_kind: row.get(1)?,
                    old_item_id: row.get(2)?,
                    old_memory_id: row.get(3)?,
                    old_text: row.get(4)?,
                    new_content: row.get(5)?,
                    source: row.get(6)?,
                    level: row.get(7)?,
                    project_id: row.get(8)?,
                    status: row.get(9)?,
                    created_at_ms: row.get::<_, i64>(10)? as u64,
                    resolved_at_ms: row.get::<_, i64>(11)? as u64,
                })
            })
            .map_err(|_| "读取待确认冲突失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取待确认冲突失败".to_string())
    }

    pub fn conflict(&self, id: i64) -> Result<Option<ConflictView>, String> {
        Ok(self.conflicts(true)?.into_iter().find(|item| item.id == id))
    }

    pub fn resolve_conflict(&self, id: i64, keep_new: bool) -> Result<(), String> {
        let connection = self.connection()?;
        let changed = connection
            .execute(
                "UPDATE knowledge_conflicts SET status=?2,resolved_at_ms=?3 WHERE id=?1 AND status='pending'",
                params![id, if keep_new { "kept_new" } else { "kept_old" }, now_ms() as i64],
            )
            .map_err(|_| "保存冲突处理结果失败")?;
        if changed == 0 {
            return Err("冲突不存在或已处理".into());
        }
        Ok(())
    }

    /* ---------- organisation ---------- */

    pub fn organize(&self, trigger: &str) -> Result<OrganizeReportView, String> {
        let mut stats = OrganizeStats::default();
        let items = self.list_items("", 500)?;
        let mut exact: HashMap<String, String> = HashMap::new();
        let mut removed = HashSet::new();
        for item in &items {
            if item.kind == "summary" {
                continue;
            }
            let key = normalize_content(&item.content);
            if let Some(_older) = exact.get(&key) {
                self.delete_item(&item.item_id)?;
                removed.insert(item.item_id.clone());
                stats.duplicates_removed += 1;
            } else {
                exact.insert(key, item.item_id.clone());
            }
        }
        let remaining = items.iter().filter(|item| !removed.contains(&item.item_id)).cloned().collect::<Vec<_>>();
        let mut merged_into: HashMap<String, String> = HashMap::new();
        for i in 0..remaining.len() {
            if removed.contains(&remaining[i].item_id) {
                continue;
            }
            for j in (i + 1)..remaining.len() {
                if removed.contains(&remaining[j].item_id) || remaining[i].kind != remaining[j].kind {
                    continue;
                }
                if remaining[i].kind == "file" {
                    continue;
                }
                let score = text_similarity(&remaining[i].content, &remaining[j].content);
                if score >= 0.86 && remaining[i].content.chars().count() + remaining[j].content.chars().count() < MAX_ITEM_CHARS {
                    let keep = if remaining[i].content.chars().count() >= remaining[j].content.chars().count() { &remaining[i] } else { &remaining[j] };
                    let drop = if keep.item_id == remaining[i].item_id { &remaining[j] } else { &remaining[i] };
                    if merged_into.contains_key(&drop.item_id) || drop.item_id == keep.item_id {
                        continue;
                    }
                    merged_into.insert(drop.item_id.clone(), keep.item_id.clone());
                    self.delete_item(&drop.item_id)?;
                    removed.insert(drop.item_id.clone());
                    stats.merged += 1;
                }
            }
        }
        // Rebuild entity/relation index over the surviving items.
        for item in self.list_items("", 500)? {
            if item.kind == "summary" {
                continue;
            }
            self.rebuild_entities(&item.item_id, &item.content)?;
        }
        let connection = self.connection()?;
        stats.entities_indexed = connection.query_row("SELECT COUNT(DISTINCT entity) FROM knowledge_entities", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        stats.relations_indexed = connection.query_row("SELECT COUNT(*) FROM knowledge_relations", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        drop(connection);
        // Topic summaries (extractive, never invented).
        let mut groups: BTreeMap<String, Vec<KnowledgeItemView>> = BTreeMap::new();
        for item in self.list_items("", 500)? {
            if item.kind == "summary" {
                continue;
            }
            let topic = if !item.category.is_empty() { format!("{} · {}", if item.project_id.is_empty() { "默认" } else { &item.project_id }, item.category) } else if !item.project_id.is_empty() { item.project_id.clone() } else { "通用知识".into() };
            groups.entry(topic).or_default().push(item);
        }
        for (topic, group) in groups {
            if group.len() < 2 {
                continue;
            }
            let name = format!("摘要：{topic}");
            let already = self.list_items(&name, 50)?.into_iter().any(|item| item.kind == "summary" && item.name == name);
            if already {
                continue;
            }
            let summary = group.iter().take(10).map(|item| format!("《{}》{}", item.name, snippet_of(&item.content, 160))).collect::<Vec<_>>().join("\n");
            let id = item_id_for("summary", &format!("{topic}|{}", now_ms()));
            self.write_item(&id, "summary", &name, "每日整理自动生成", "", group[0].project_id.as_str(), "摘要", "user", &summary, "", now_ms(), 0.9)?;
            stats.summaries_created += 1;
        }
        // Expired low-value entries (only auto-extracted memory; originals are never touched).
        let cutoff = now_ms().saturating_sub(90 * 24 * 60 * 60 * 1000);
        let expired = self
            .list_items("", 500)?
            .into_iter()
            .filter(|item| item.kind == "memory" && item.confidence < 0.35 && item.updated_at_ms < cutoff)
            .map(|item| item.item_id)
            .collect::<Vec<_>>();
        for item_id in expired {
            self.delete_item(&item_id)?;
            stats.expired_removed += 1;
        }
        let summary = format!(
            "去重 {} 条，合并 {} 条，生成摘要 {} 条，实体 {} 个，关系 {} 条，清理过期 {} 条。整理只动索引与摘要，不删除原文件。",
            stats.duplicates_removed, stats.merged, stats.summaries_created, stats.entities_indexed, stats.relations_indexed, stats.expired_removed
        );
        let report = self.insert_report(trigger, &stats, &summary)?;
        self.set_meta("last_organize_date", &local_date_key())?;
        Ok(report)
    }

    fn insert_report(&self, trigger: &str, stats: &OrganizeStats, summary: &str) -> Result<OrganizeReportView, String> {
        let at = now_ms();
        let stats_json = serde_json::to_string(stats).map_err(|_| "整理报告序列化失败")?;
        let connection = self.connection()?;
        connection
            .execute("INSERT INTO knowledge_reports(trigger,at_ms,stats,summary) VALUES(?1,?2,?3,?4)", params![trigger, at as i64, stats_json, summary])
            .map_err(|_| "保存整理报告失败")?;
        let id = connection.last_insert_rowid();
        Ok(OrganizeReportView { id, trigger: trigger.into(), at_ms: at, stats: stats.clone(), summary: summary.into() })
    }

    pub fn reports(&self, limit: usize) -> Result<Vec<OrganizeReportView>, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare("SELECT id,trigger,at_ms,stats,summary FROM knowledge_reports ORDER BY at_ms DESC,id DESC LIMIT ?1")
            .map_err(|_| "读取整理报告失败")?;
        let rows = statement
            .query_map(params![limit.clamp(1, 100) as i64], |row| {
                let stats_text: String = row.get(3)?;
                let stats = serde_json::from_str::<OrganizeStats>(&stats_text).unwrap_or_default();
                Ok(OrganizeReportView { id: row.get(0)?, trigger: row.get(1)?, at_ms: row.get::<_, i64>(2)? as u64, stats, summary: row.get(4)? })
            })
            .map_err(|_| "读取整理报告失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取整理报告失败".to_string())
    }

    pub fn last_report(&self) -> Option<OrganizeReportView> {
        self.reports(1).ok().and_then(|mut rows| rows.pop())
    }

    /// Called by the desktop scheduler. The caller passes the current local
    /// HH:MM and date key; this method only fires once per day after the
    /// configured time.
    pub fn auto_organize_due(&self, current_hhmm: &str, date_key: &str) -> bool {
        let configured = self.organize_time();
        let last = self.get_meta("last_organize_date").ok().flatten().unwrap_or_default();
        current_hhmm >= configured.as_str() && last != date_key
    }

    pub fn mark_auto_organize(&self, date_key: &str) -> Result<(), String> {
        self.set_meta("last_organize_date", date_key)
    }

    /* ---------- embedding model management ---------- */

    /// 当前真实向量引擎：onnx（BGE/GTE 神经推理）或 ngram（Rust 本地 n-gram）。
    fn active_embedding_engine(&self) -> String {
        self.get_meta("embedding_engine").ok().flatten().filter(|value| !value.is_empty()).unwrap_or_else(|| "ngram".into())
    }

    /// 惰性加载 ONNX 嵌入器；模型或 vocab.txt/运行时任一缺失都返回 None，由调用方回退。
    fn onnx_embedder(&self) -> Option<std::sync::Arc<crate::onnx_embed::OnnxEmbedder>> {
        let id = self.get_meta("embedding_model_id").ok().flatten().unwrap_or_default();
        if id.is_empty() || id == "rust-local-384" { return None; }
        let model_path = self.get_meta("embedding_model_path").ok().flatten().map(PathBuf::from)?;
        if !model_path.is_file() { return None; }
        let vocab = model_path.parent()?.join("vocab.txt");
        if !vocab.is_file() { let _ = self.set_meta("embedding_engine_error", "缺少 tokenizer vocab.txt（需与模型同目录下载）"); return None; }
        if let Ok(cache) = self.embedder.lock() {
            if let Some(engine) = cache.as_ref() { return Some(engine.clone()); }
        }
        match crate::onnx_embed::OnnxEmbedder::load(&model_path, &vocab) {
            Ok(engine) => {
                let engine = std::sync::Arc::new(engine);
                if let Ok(mut cache) = self.embedder.lock() { *cache = Some(engine.clone()); }
                let _ = self.set_meta("embedding_engine_error", "");
                Some(engine)
            }
            Err(error) => {
                let _ = self.set_meta("embedding_engine_error", &error);
                None
            }
        }
    }

    fn active_engine_label(&self) -> String {
        if self.onnx_embedder().is_some() { "onnx".into() } else { "ngram".into() }
    }

    pub fn embedding_models(&self) -> Vec<EmbeddingModelView> {
        let model_dir = self.directory.join("models");
        let downloaded_id = self.get_meta("embedding_model_id").ok().flatten().unwrap_or_default();
        let active = self.active_engine_label();
        let mut out = Vec::new();
        for def in embedding_catalog() {
            let meta_path = self.get_meta("embedding_model_path").ok().flatten().map(PathBuf::from);
            let path = if downloaded_id == def.id { meta_path.clone().unwrap_or_else(|| model_dir.join(def.id).join("model.onnx")) } else { model_dir.join(def.id).join("model.onnx") };
            let downloaded = downloaded_id == def.id && path.exists();
            let sha = self.get_meta("embedding_model_sha256").ok().flatten().unwrap_or_default();
            let engine = if downloaded { active.clone() } else { "not_ready".into() };
            let note = if downloaded && engine == "onnx" {
                "ONNX 神经嵌入已启用：模型下载后校验 SHA256，tokenizer 使用 vocab.txt，检索走神经向量。".into()
            } else if downloaded {
                format!("模型已下载，但 ONNX 运行时未就绪：{}；当前如实回退 Rust n-gram。", self.get_meta("embedding_engine_error").ok().flatten().filter(|v| !v.is_empty()).unwrap_or_else(|| "模型或 vocab.txt 缺失/加载失败".into()))
            } else {
                "下载前显示大小；下载后校验 SHA256 并自动建本地向量索引；模型/vocab 未就绪时回退 Rust n-gram，如实标注。".into()
            };
            out.push(EmbeddingModelView {
                id: def.id.to_string(),
                name: def.name.to_string(),
                size_bytes: def.size_bytes,
                size_label: format!("约 {:.0} MB", def.size_bytes as f64 / 1024.0 / 1024.0),
                url: def.url.to_string(),
                downloaded,
                path: path.display().to_string(),
                sha256: if downloaded { sha } else { String::new() },
                runtime_ready: self.vector_ready(),
                engine,
                note: note.into(),
            });
        }
        out
    }

    /// 安装包内置语义模型开箱注册：已有用户下载/选择的模型不覆盖；
    /// 内置模型文件就位时登记并建索引，语义搜索默认可用。
    pub fn register_builtin_embedding(&self, model_path: &Path) -> Result<bool, String> {
        let current = self.get_meta("embedding_model_id")?.unwrap_or_default();
        if !current.is_empty() {
            // 已登记但文件被删（如旧安装目录）时允许内置模型接管。
            let existing = self.get_meta("embedding_model_path")?.map(PathBuf::from);
            if existing.as_ref().is_some_and(|path| path.is_file()) {
                if !self.vector_ready() { self.rebuild_vector_index()?; }
                return Ok(false);
            }
        }
        if !model_path.is_file() || !model_path.parent().is_some_and(|dir| dir.join("vocab.txt").is_file()) {
            return Ok(false);
        }
        self.set_embedding_downloaded("bge-small-zh-v1.5", model_path, "builtin")?;
        Ok(true)
    }

    pub fn set_embedding_downloaded(&self, id: &str, path: &Path, sha256: &str) -> Result<(), String> {
        self.set_meta("embedding_model_id", id)?;
        self.set_meta("embedding_model_path", &path.display().to_string())?;
        self.set_meta("embedding_model_sha256", sha256)?;
        self.set_meta("embedding_engine_error", "")?;
        if let Ok(mut cache) = self.embedder.lock() { *cache = None; }
        self.rebuild_vector_index()?;
        Ok(())
    }

    /// 增量/全量建本地向量索引（任务20 B43）：为全部知识分块生成向量落
    /// knowledge_vectors，返回已索引分块数。换模型/删模型须重建或回退全文。
    pub fn rebuild_vector_index(&self) -> Result<usize, String> {
        let chunks: Vec<(String, String)> = {
            let connection = self.connection()?;
            let mut statement = connection.prepare("SELECT c.chunk_id,c.text FROM knowledge_chunks c JOIN knowledge_items i ON i.item_id=c.item_id WHERE i.deleted_at_ms IS NULL").map_err(|_| "读取知识分块失败")?;
            let rows = statement.query_map([], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?))).map_err(|_| "读取知识分块失败")?;
            rows.flatten().collect()
        };
        let model_id = self.get_meta("embedding_model_id")?.filter(|v| !v.is_empty()).unwrap_or_else(|| "rust-local-384".into());
        let count = chunks.len();
        // 优先 ONNX 神经嵌入；模型/vocab/运行时任一失败则整批回退 n-gram，绝不混用不同维度。
        let engine = self.onnx_embedder();
        let mut vectors: Vec<Vec<f32>> = Vec::with_capacity(count);
        let mut using_engine = "ngram";
        if let Some(engine) = &engine {
            let mut ok = true;
            for (_chunk_id, text) in &chunks {
                match engine.embed(text) { Ok(vector) => vectors.push(vector), Err(error) => { let _ = self.set_meta("embedding_engine_error", &error); ok = false; break; } }
            }
            if ok && vectors.len() == count { using_engine = "onnx"; }
        }
        if using_engine == "ngram" {
            vectors = chunks.iter().map(|(_, text)| crate::task20::embed_text(text)).collect();
        }
        {
            // 任务24 优化：整批写入一个事务 + 预编译语句（旧实现逐行 autocommit）。
            let mut connection = self.connection()?;
            let tx = connection.transaction().map_err(|_| "开启向量索引事务失败")?;
            tx.execute("DELETE FROM knowledge_vectors", []).map_err(|_| "清理旧向量索引失败")?;
            {
                let mut insert = tx.prepare("INSERT INTO knowledge_vectors(chunk_id,vector,dim,model_id) VALUES(?1,?2,?3,?4)")
                    .map_err(|_| "准备向量写入失败")?;
                let stored_model = if using_engine == "onnx" { model_id.as_str() } else { "rust-local-384" };
                for ((chunk_id, _), vector) in chunks.iter().zip(vectors.iter()) {
                    let dim = vector.len().max(1);
                    insert.execute(params![chunk_id, crate::task20::vector_to_blob(vector), dim as i64, stored_model])
                        .map_err(|_| "写入向量索引失败")?;
                }
            }
            tx.commit().map_err(|_| "提交向量索引失败")?;
        }
        self.set_meta("embedding_engine", using_engine)?;
        self.set_meta("embedding_ready", "1")?;
        self.set_meta("vector_indexed_chunks", &count.to_string())?;
        Ok(count)
    }
    pub fn disable_vector_index(&self) -> Result<(), String> {
        { let connection = self.connection()?; connection.execute("DELETE FROM knowledge_vectors", []).map_err(|_| "清理向量索引失败")?; }
        self.set_meta("embedding_ready", "0")
    }
    pub fn vector_indexed_chunks(&self) -> usize {
        self.get_meta("vector_indexed_chunks").ok().flatten().and_then(|v| v.parse().ok()).unwrap_or(0)
    }
    fn vector_rank(&self, query: &str, limit: usize) -> Result<Vec<(String, f64)>, String> {
        let engine = if self.active_embedding_engine() == "onnx" { self.onnx_embedder() } else { None };
        let q = match &engine {
            Some(engine) => engine.embed(query)?,
            None => crate::task20::embed_text(query),
        };
        let connection = self.connection()?;
        // 任务24 sqlite-vec 真接：余弦距离在 SQL 内由 vec_distance_cosine 计算，
        // 不再把每行 BLOB 拉回进程分配 Vec<f32>；函数不可用时回退零分配 dot_blob。
        let q_blob = crate::task20::vector_to_blob(&q);
        let sql_rows: Option<Vec<(String, f64)>> = (|| {
            let mut statement = connection.prepare(
                "SELECT c.item_id, 1.0 - vec_distance_cosine(v.vector, ?1)                  FROM knowledge_vectors v                  JOIN knowledge_chunks c ON c.chunk_id=v.chunk_id                  JOIN knowledge_items i ON i.item_id=c.item_id                  WHERE i.deleted_at_ms IS NULL AND v.dim = ?2",
            ).ok()?;
            let rows = statement.query_map(params![q_blob, q.len() as i64], |row| {
                Ok((row.get::<_, String>(0)?, row.get::<_, f64>(1)?))
            }).ok()?;
            Some(rows.flatten().collect())
        })();
        let mut per_item: std::collections::BTreeMap<String, f64> = std::collections::BTreeMap::new();
        match sql_rows {
            Some(rows) => {
                for (item_id, score) in rows {
                    if score > 0.05 { let e = per_item.entry(item_id).or_insert(0.0); if score > *e { *e = score; } }
                }
            }
            None => {
                let mut statement = connection.prepare("SELECT c.item_id,v.vector,v.dim FROM knowledge_vectors v JOIN knowledge_chunks c ON c.chunk_id=v.chunk_id JOIN knowledge_items i ON i.item_id=c.item_id WHERE i.deleted_at_ms IS NULL").map_err(|_| "读取向量索引失败")?;
                let rows = statement.query_map([], |row| Ok((row.get::<_, String>(0)?, row.get::<_, Vec<u8>>(1)?, row.get::<_, i64>(2)?))).map_err(|_| "读取向量索引失败")?;
                for row in rows.flatten() {
                    if row.2 as usize != q.len() { continue; }
                    let score = crate::task20::dot_blob(&q, &row.1) as f64;
                    if score > 0.05 { let e = per_item.entry(row.0).or_insert(0.0); if score > *e { *e = score; } }
                }
            }
        }
        let mut ranked: Vec<_> = per_item.into_iter().collect();
        ranked.sort_by(|a, b| b.1.total_cmp(&a.1));
        Ok(ranked.into_iter().take(limit).collect())
    }

    pub fn clear_embedding(&self, id: &str) -> Result<(), String> {
        if let Some(current) = self.get_meta("embedding_model_id")? {
            if current == id {
                let path = self.get_meta("embedding_model_path")?.unwrap_or_default();
                if !path.is_empty() {
                    let _ = fs::remove_file(path);
                }
                self.set_meta("embedding_model_id", "")?;
                self.set_meta("embedding_model_path", "")?;
                self.set_meta("embedding_model_sha256", "")?;
                self.set_meta("embedding_engine", "")?;
                self.set_meta("embedding_engine_error", "")?;
                if let Ok(mut cache) = self.embedder.lock() { *cache = None; }
                self.disable_vector_index()?;
            }
        }
        Ok(())
    }

    pub fn set_folder_error(&self, folder_id: &str, error: &str) -> Result<(), String> {
        let connection = self.connection()?;
        connection
            .execute("UPDATE watched_folders SET last_error=?2,last_scan_ms=?3 WHERE folder_id=?1", params![folder_id, error, now_ms() as i64])
            .map_err(|_| "更新监听文件夹状态失败")?;
        Ok(())
    }

    pub fn log_ingest(&self, task_id: u64, status: &str, reason: &str, facts_added: usize) -> Result<(), String> {
        let connection = self.connection()?;
        connection
            .execute(
                "INSERT INTO knowledge_ingest_log(task_id,status,reason,facts_added,at_ms) VALUES(?1,?2,?3,?4,?5)",
                params![task_id as i64, status, reason, facts_added as i64, now_ms() as i64],
            )
            .map_err(|_| "记录对话入库日志失败")?;
        Ok(())
    }

    pub fn ingest_logs(&self, limit: usize) -> Result<Vec<IngestLogView>, String> {
        let connection = self.connection()?;
        let mut statement = connection
            .prepare("SELECT id,task_id,status,reason,facts_added,at_ms FROM knowledge_ingest_log ORDER BY at_ms DESC,id DESC LIMIT ?1")
            .map_err(|_| "读取对话入库日志失败")?;
        let rows = statement
            .query_map(params![limit.clamp(1, 100) as i64], |row| {
                Ok(IngestLogView {
                    id: row.get(0)?,
                    task_id: row.get::<_, i64>(1)? as u64,
                    status: row.get(2)?,
                    reason: row.get(3)?,
                    facts_added: row.get::<_, i64>(4)? as usize,
                    at_ms: row.get::<_, i64>(5)? as u64,
                })
            })
            .map_err(|_| "读取对话入库日志失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取对话入库日志失败".to_string())
    }

    pub fn status(&self) -> Result<KnowledgeStatusView, String> {
        let connection = self.connection()?;
        let item_count = connection.query_row("SELECT COUNT(*) FROM knowledge_items WHERE deleted_at_ms IS NULL", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        let chunk_count = connection.query_row("SELECT COUNT(*) FROM knowledge_chunks c JOIN knowledge_items i ON i.item_id=c.item_id WHERE i.deleted_at_ms IS NULL", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        let file_count = connection.query_row("SELECT COUNT(*) FROM watched_files", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        let memory_item_count = connection.query_row("SELECT COUNT(*) FROM knowledge_items WHERE deleted_at_ms IS NULL AND kind='memory'", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        let pending_conflicts = connection.query_row("SELECT COUNT(*) FROM knowledge_conflicts WHERE status='pending'", [], |row| row.get::<_, i64>(0)).unwrap_or(0) as usize;
        let last_ingest = connection
            .query_row("SELECT status,reason,at_ms FROM knowledge_ingest_log ORDER BY at_ms DESC,id DESC LIMIT 1", [], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?, row.get::<_, i64>(2)?)))
            .optional()
            .ok()
            .flatten();
        drop(connection);
        Ok(KnowledgeStatusView {
            schema_version: KNOWLEDGE_SCHEMA_VERSION,
            fts5: self.fts5_enabled(),
            item_count,
            chunk_count,
            file_count,
            memory_item_count,
            vector_enabled: self.vector_ready(),
            vector_reason: self.vector_reason(),
            vector_engine: if self.vector_ready() { self.active_embedding_engine() } else { "none".into() },
            embedding_models: self.embedding_models(),
            watched_folders: self.folders()?,
            pending_conflicts,
            auto_ingest: self.auto_ingest(),
            organize_time: self.organize_time(),
            last_report: self.last_report(),
            last_ingest_status: last_ingest.as_ref().map(|v| v.0.clone()).unwrap_or_default(),
            last_ingest_reason: last_ingest.as_ref().map(|v| v.1.clone()).unwrap_or_default(),
            last_ingest_at_ms: last_ingest.map(|v| v.2 as u64).unwrap_or(0),
        })
    }
}

pub fn local_date_key() -> String {
    use chrono::Datelike;
    let now = chrono::Local::now();
    format!("{:04}-{:02}-{:02}", now.year(), now.month(), now.day())
}

pub fn local_hhmm() -> String {
    use chrono::Timelike;
    let now = chrono::Local::now();
    format!("{:02}:{:02}", now.hour(), now.minute())
}

pub fn format_ms(ms: u64) -> String {
    use chrono::TimeZone;
    match chrono::Local.timestamp_millis_opt(ms as i64).single() {
        Some(value) => value.format("%Y-%m-%d %H:%M").to_string(),
        None => String::new(),
    }
}

struct EmbeddingDef {
    id: &'static str,
    name: &'static str,
    size_bytes: u64,
    url: &'static str,
    vocab_url: &'static str,
}

/// 任务24 sqlite-vec（asg017/sqlite-vec，MIT/Apache-2.0）静态注册：
/// 进程内只注册一次，之后所有新连接可用 vec_* 函数；无运行时扩展文件、
/// 不需动态加载，Windows 构建走 cc 编译 C  amalgamation 静态链接。
pub fn register_sqlite_vec() {
    static REGISTER: std::sync::Once = std::sync::Once::new();
    REGISTER.call_once(|| unsafe {
        rusqlite::ffi::sqlite3_auto_extension(Some(std::mem::transmute(
            sqlite_vec::sqlite3_vec_init as *const (),
        )));
    });
}

/// sqlite-vec 是否已在当前进程可用（供状态如实标注与测试）。
pub fn sqlite_vec_version() -> Option<String> {
    register_sqlite_vec();
    let connection = Connection::open_in_memory().ok()?;
    connection
        .query_row("SELECT vec_version()", [], |row| row.get::<_, String>(0))
        .ok()
}

fn embedding_catalog() -> &'static [EmbeddingDef] {
    &[
        EmbeddingDef { id: "bge-small-zh-v1.5", name: "BGE Small 中文 v1.5（内置语义搜索模型）", size_bytes: 94_851_877, url: "https://huggingface.co/Xenova/bge-small-zh-v1.5/resolve/main/onnx/model.onnx", vocab_url: "https://huggingface.co/Xenova/bge-small-zh-v1.5/resolve/main/vocab.txt" },
    ]
}

pub fn embedding_vocab_url(id: &str) -> Option<String> {
    embedding_catalog().iter().find(|def| def.id == id).map(|def| def.vocab_url.to_string())
}

pub fn embedding_definition(id: &str) -> Option<(String, String, u64, PathBuf)> {
    embedding_catalog().iter().find(|def| def.id == id).map(|def| (def.name.to_string(), def.url.to_string(), def.size_bytes, PathBuf::from(def.id)))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_dir(name: &str) -> PathBuf {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        std::env::temp_dir().join(format!("yanban-knowledge-{name}-{stamp:x}"))
    }

    #[test]
    fn sqlite_vec_distance_matches_dot_blob_and_ranks() {
        // 任务24 sqlite-vec 真接：vec_version 可用、SQL 余弦与进程内点积一致、
        // 向量检索经 SQL 路径能召回相关条目。
        let version = sqlite_vec_version().expect("sqlite-vec must register");
        assert!(!version.is_empty());
        let dir = temp_dir("sqlite-vec");
        let store = KnowledgeStore::open(dir.clone()).unwrap();
        store.add_manual_item("地下水氟.md", "地下水氟浓度与含水层水文地球化学过程有关。", "user", "").unwrap();
        store.add_manual_item("菜谱.md", "番茄炒蛋需要鸡蛋和番茄，少许盐。", "user", "").unwrap();
        let indexed = store.rebuild_vector_index().unwrap();
        assert!(indexed >= 2);
        let ranked = store.vector_rank("地下水氟", 5).unwrap();
        assert!(!ranked.is_empty(), "vector rank empty");
        let top = store.get_item(&ranked[0].0).unwrap().unwrap();
        assert_eq!(top.name, "地下水氟.md");
        // SQL 距离与 dot_blob 数值一致（同一归一化向量）。
        let q = crate::task20::embed_text("地下水氟");
        let blob = crate::task20::vector_to_blob(&q);
        let connection = store.connection().unwrap();
        let sql_score: f64 = connection.query_row(
            "SELECT 1.0 - vec_distance_cosine(?1, ?1)", params![blob], |row| row.get(0)).unwrap();
        assert!((sql_score - 1.0).abs() < 1e-5, "{sql_score}");
        assert!((crate::task20::dot_blob(&q, &blob) - 1.0).abs() < 1e-5);
        drop(connection);
        drop(store);
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn chinese_and_english_full_text_search_carry_provenance() {
        let dir = temp_dir("search");
        let store = KnowledgeStore::open(dir.clone()).unwrap();
        assert!(store.fts5_enabled(), "bundled SQLite must provide FTS5");
        store.add_manual_item("发布说明.md", "研伴知识库使用 BM25 全文检索，支持中文片段与出处标注。", "user", "").unwrap();
        store.add_manual_item("weather.txt", "Today is sunny and unrelated to release notes.", "user", "").unwrap();
        let result = store.search("知识库 检索", 5, None, true).unwrap();
        assert!(!result.hits.is_empty());
        assert_eq!(result.hits[0].name, "发布说明.md");
        assert!(result.hits[0].source.contains("手动"));
        assert!(!result.vector_enabled);
        assert!(result.vector_reason.contains("向量未启用"));
        drop(store);
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn folder_scan_updates_and_removes_index_entries() {
        let dir = temp_dir("folder");
        let watched = dir.join("watched");
        fs::create_dir_all(&watched).unwrap();
        let note = watched.join("notes.md");
        fs::write(&note, "第一版只包含苹果与香蕉的说明。").unwrap();
        let store = KnowledgeStore::open(dir.join("db")).unwrap();
        let folder = store.add_folder(watched.to_str().unwrap()).unwrap();
        let hits = store.search("苹果", 5, None, true).unwrap();
        assert!(hits.hits.iter().any(|hit| hit.name == "notes.md"));
        fs::write(&note, "第二版改成樱桃与葡萄的说明。").unwrap();
        store.scan_folder(&folder.id).unwrap();
        assert!(store.search("苹果", 5, None, true).unwrap().hits.is_empty());
        assert!(!store.search("樱桃", 5, None, true).unwrap().hits.is_empty());
        fs::remove_file(&note).unwrap();
        store.scan_folder(&folder.id).unwrap();
        assert!(store.search("樱桃", 5, None, true).unwrap().hits.is_empty());
        drop(store);
        std::fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn extraction_conflicts_and_organise_report_are_real() {
        let dir = temp_dir("organize");
        let store = KnowledgeStore::open(dir.clone()).unwrap();
        assert!(facts_conflict("项目主色是蓝色", "项目主色改为绿色"));
        assert!(facts_conflict("我们决定以后项目主色统一使用黛蓝色，这个约定请记住", "项目主色改为绿色，之前的黛蓝色作废"));
        assert!(!facts_conflict("项目主色是蓝色", "项目主色是蓝色"));
        let facts = extract_fact_candidates("我们决定以后默认使用中文回复。", "");
        assert_eq!(facts.len(), 1);
        let first = store.add_memory_item("项目主色是蓝色", "project", "proj", "对话 #1", 1, 1.0).unwrap();
        store.add_conflict("memory", "", 1, &first.content, "项目主色改为绿色", "对话 #2", "project", "proj").unwrap();
        assert_eq!(store.conflicts(false).unwrap().len(), 1);
        store.add_manual_item("重复条目", "同一条内容用于去重测试。", "user", "").unwrap();
        store.add_manual_item("重复条目二", "同一条内容用于去重测试。", "user", "").unwrap();
        let report = store.organize("手动").unwrap();
        assert!(report.stats.duplicates_removed >= 1);
        assert_eq!(store.reports(5).unwrap().len(), 1);
        drop(store);
        std::fs::remove_dir_all(dir).unwrap();
    }
}
