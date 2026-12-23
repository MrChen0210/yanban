//! 产物（Artifacts）持久化：SQLite 元数据 + 可配置工作文件夹内的内容文件。
//!
//! 内容文件统一落在 `<Workspace>/Artifacts/<产物 id>/v<版本>.<扩展名>`，数据库只存
//! 相对路径、SHA-256 与字节数。根目录来自 preferences 的 `artifacts_root`，
//! 默认 `Documents/Yanban/Workspace`（磁盘路径全英文），绝不写死 AppData。删除先进入回收站保留 30 天。

use crate::settings::Store as SettingsStore;
use rusqlite::{params, Connection, OptionalExtension};
use serde::Serialize;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

pub const KINDS: [&str; 6] = ["doc", "sheet", "chart", "web", "code", "slides"];
pub const MAX_CONTENT_BYTES: usize = 8 * 1024 * 1024;
pub const TRASH_RETENTION_MS: u64 = 30 * 24 * 60 * 60 * 1000;

#[derive(Clone, Debug, Serialize)]
pub struct ArtifactVersionView {
    pub version: i64,
    pub note: String,
    pub origin: String,
    pub at: u64,
    pub content: String,
    pub size_bytes: u64,
    pub source_message_seq: Option<i64>,
}

#[derive(Clone, Debug, Serialize)]
pub struct ArtifactView {
    pub id: String,
    pub title: String,
    #[serde(rename = "type")]
    pub kind: String,
    /// 前端兼容字段：IPC 层会替换为来源对话标题；核心层保留会话 id。
    pub source: String,
    pub star: bool,
    pub shared: bool,
    pub createdAt: u64,
    pub updatedAt: u64,
    pub trashed: bool,
    pub inKb: bool,
    pub versions: Vec<ArtifactVersionView>,
    pub shareDays: u32,
    pub shareCodeOn: bool,
    pub shareCode: String,
    pub shareUrl: String,
    pub shareExpiresAt: u64,
    pub shareConfigured: bool,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct ShareState {
    pub enabled: bool,
    pub days: u32,
    pub code_on: bool,
    pub code: String,
    pub url: String,
    pub token: String,
    pub created_at: u64,
    pub expires_at: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct ArtifactRollback {
    pub affected: usize,
    pub versions_removed: usize,
    pub artifacts_trashed: usize,
}

#[derive(Clone, Debug, Serialize)]
pub struct ArtifactRootView {
    pub base: String,
    pub artifacts_dir: String,
    pub configurable: bool,
}

struct VersionRow {
    version: i64,
    note: String,
    origin: String,
    created_at: u64,
    relative_path: String,
    size_bytes: u64,
    source_message_seq: Option<i64>,
}

struct ShareRow {
    enabled: bool,
    days: u32,
    code_on: bool,
    code: String,
    url: String,
    token: String,
    created_at: u64,
    expires_at: u64,
}

pub struct ArtifactStore {
    db: Mutex<Connection>,
    settings: Arc<SettingsStore>,
}

fn now_ms() -> u64 {
    crate::task6::now_ms()
}

fn ext_for(kind: &str) -> &'static str {
    match kind {
        "doc" | "slides" => "md",
        "sheet" => "tsv",
        "chart" => "json",
        "web" => "html",
        "code" => "txt",
        _ => "txt",
    }
}

fn normalize_kind(kind: &str) -> Result<&'static str, String> {
    let value = kind.trim().to_ascii_lowercase();
    KINDS
        .iter()
        .copied()
        .find(|item| *item == value)
        .ok_or_else(|| "产物类型无效".to_string())
}

fn validate_title(title: &str) -> Result<String, String> {
    let title = title.trim();
    if title.is_empty() {
        return Err("产物名称不能为空".into());
    }
    if title.chars().count() > 120 {
        return Err("产物名称最多 120 个字符".into());
    }
    if title.chars().any(char::is_control) {
        return Err("产物名称包含无效字符".into());
    }
    Ok(title.to_string())
}

fn validate_content(content: &str) -> Result<(), String> {
    if content.len() > MAX_CONTENT_BYTES {
        return Err("产物内容超过 8MiB 上限".into());
    }
    Ok(())
}

fn safe_component(value: &str) -> String {
    value
        .chars()
        .map(|ch| {
            if ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' {
                ch
            } else {
                '-'
            }
        })
        .collect()
}

/// On-disk folder names stay ASCII for tool compatibility; UI copy remains Chinese.
const ARTIFACTS_SUBDIR: &str = "Artifacts";
const LEGACY_ARTIFACTS_SUBDIR: &str = "产物";

fn default_work_folder() -> PathBuf {
    if let Some(profile) = std::env::var_os("USERPROFILE") {
        PathBuf::from(profile).join("Documents").join("Yanban").join("Workspace")
    } else {
        std::env::current_dir().unwrap_or_else(|_| PathBuf::from(".")).join("Yanban").join("Workspace")
    }
}

fn legacy_default_work_folder() -> PathBuf {
    if let Some(profile) = std::env::var_os("USERPROFILE") {
        PathBuf::from(profile).join("Documents").join("研伴").join("工作文件夹")
    } else {
        std::env::current_dir().unwrap_or_else(|_| PathBuf::from(".")).join("研伴").join("工作文件夹")
    }
}

fn copy_dir(from: &Path, to: &Path) -> Result<(), String> {
    fs::create_dir_all(to).map_err(|_| "无法创建新的产物位置")?;
    for entry in fs::read_dir(from).map_err(|_| "无法读取原产物目录")? {
        let entry = entry.map_err(|_| "无法读取原产物目录")?;
        let target = to.join(entry.file_name());
        let file_type = entry.file_type().map_err(|_| "无法读取原产物文件")?;
        if file_type.is_dir() {
            copy_dir(&entry.path(), &target)?;
        } else if file_type.is_file() {
            fs::copy(entry.path(), &target).map_err(|_| "复制产物文件失败")?;
        }
    }
    Ok(())
}

impl ArtifactStore {
    pub fn open(db_path: &Path, settings: Arc<SettingsStore>) -> Result<Self, String> {
        if let Some(parent) = db_path.parent() {
            fs::create_dir_all(parent).map_err(|_| "无法创建产物数据库目录")?;
        }
        let connection = Connection::open(db_path).map_err(|_| "无法打开产物数据库")?;
        connection
            .busy_timeout(std::time::Duration::from_secs(5))
            .map_err(|_| "无法设置产物数据库超时")?;
        let _: String = connection
            .query_row("PRAGMA journal_mode=WAL", [], |row| row.get(0))
            .unwrap_or_default();
        connection
            .execute_batch(
                "CREATE TABLE IF NOT EXISTS artifacts (
                    id TEXT PRIMARY KEY,
                    title TEXT NOT NULL,
                    kind TEXT NOT NULL,
                    source_conversation_id TEXT NOT NULL DEFAULT '',
                    source_message_seq INTEGER,
                    current_version INTEGER NOT NULL DEFAULT 1,
                    favorite INTEGER NOT NULL DEFAULT 0,
                    deleted_at INTEGER,
                    created_at INTEGER NOT NULL,
                    updated_at INTEGER NOT NULL,
                    in_kb INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE IF NOT EXISTS artifact_versions (
                    artifact_id TEXT NOT NULL,
                    version INTEGER NOT NULL,
                    relative_path TEXT NOT NULL,
                    content_hash TEXT NOT NULL,
                    size_bytes INTEGER NOT NULL,
                    created_at INTEGER NOT NULL,
                    origin TEXT NOT NULL,
                    note TEXT NOT NULL DEFAULT '',
                    source_message_seq INTEGER,
                    PRIMARY KEY (artifact_id, version)
                );
                CREATE TABLE IF NOT EXISTS artifact_shares (
                    artifact_id TEXT PRIMARY KEY,
                    enabled INTEGER NOT NULL DEFAULT 0,
                    days INTEGER NOT NULL DEFAULT 30,
                    code_on INTEGER NOT NULL DEFAULT 0,
                    code TEXT NOT NULL DEFAULT '',
                    url TEXT NOT NULL DEFAULT '',
                    token TEXT NOT NULL DEFAULT '',
                    created_at INTEGER NOT NULL DEFAULT 0,
                    expires_at INTEGER NOT NULL DEFAULT 0
                );
                CREATE INDEX IF NOT EXISTS idx_artifacts_updated ON artifacts(updated_at DESC);
                CREATE INDEX IF NOT EXISTS idx_artifact_versions_lookup ON artifact_versions(artifact_id, version);",
            )
            .map_err(|_| "无法初始化产物数据库")?;
        Ok(Self { db: Mutex::new(connection), settings })
    }

    fn db(&self) -> Result<std::sync::MutexGuard<'_, Connection>, String> {
        self.db.lock().map_err(|_| "产物数据库状态不可用".to_string())
    }

    pub fn root_base(&self) -> Result<PathBuf, String> {
        if let Some(value) = std::env::var_os("YANBAN_ARTIFACT_ROOT") {
            let text = value.to_string_lossy().trim().to_string();
            if !text.is_empty() {
                return Ok(PathBuf::from(text));
            }
        }
        let prefs = self.settings.get()?;
        let raw = prefs.artifacts_root.trim();
        if raw.is_empty() {
            Ok(default_work_folder())
        } else {
            Ok(PathBuf::from(raw))
        }
    }

    pub fn artifacts_dir(&self) -> Result<PathBuf, String> {
        let base = self.root_base()?;
        let dir = base.join(ARTIFACTS_SUBDIR);
        if !dir.exists() {
            // One-time migration from the legacy Chinese folder names.
            let mut candidates = vec![base.join(LEGACY_ARTIFACTS_SUBDIR)];
            if base == default_work_folder() {
                candidates.push(legacy_default_work_folder().join(LEGACY_ARTIFACTS_SUBDIR));
            }
            for legacy in candidates {
                if legacy.is_dir() {
                    copy_dir(&legacy, &dir)?;
                    break;
                }
            }
        }
        Ok(dir)
    }

    pub fn root_view(&self) -> Result<ArtifactRootView, String> {
        let base = self.root_base()?;
        let artifacts_dir = self.artifacts_dir()?;
        Ok(ArtifactRootView {
            base: base.display().to_string(),
            artifacts_dir: artifacts_dir.display().to_string(),
            configurable: true,
        })
    }

    pub fn set_root(&self, raw: &str) -> Result<ArtifactRootView, String> {
        let raw = raw.trim();
        if raw.is_empty() {
            return Err("产物位置不能为空".into());
        }
        let path = PathBuf::from(raw);
        if !path.is_absolute() {
            return Err("产物位置请填写绝对路径".into());
        }
        if raw.chars().any(|ch| ch.is_control()) {
            return Err("产物位置包含无效字符".into());
        }
        let new_dir = path.join(ARTIFACTS_SUBDIR);
        fs::create_dir_all(&new_dir).map_err(|_| "新的产物位置不可写")?;
        let old_dir = self.artifacts_dir()?;
        if old_dir != new_dir && old_dir.exists() {
            copy_dir(&old_dir, &new_dir)?;
        }
        let mut prefs = self.settings.get()?;
        prefs.artifacts_root = path.display().to_string();
        prefs.validate()?;
        self.settings.save(prefs)?;
        self.root_view()
    }

    fn file_path(&self, relative: &str) -> Result<PathBuf, String> {
        if relative.is_empty() || relative.contains("..") {
            return Err("产物文件路径无效".into());
        }
        Ok(self.artifacts_dir()?.join(relative))
    }

    fn write_version_file(&self, artifact_id: &str, version: i64, kind: &str, content: &str) -> Result<(String, String, u64), String> {
        let dir = self.artifacts_dir()?.join(safe_component(artifact_id));
        fs::create_dir_all(&dir).map_err(|_| "无法创建产物文件目录")?;
        let relative = format!("{}/v{}.{}", safe_component(artifact_id), version, ext_for(kind));
        let target = dir.join(format!("v{}.{}", version, ext_for(kind)));
        let temp = dir.join(format!(".v{}.{}.tmp", version, ext_for(kind)));
        fs::write(&temp, content.as_bytes()).map_err(|_| "写入产物文件失败")?;
        if target.exists() {
            fs::remove_file(&target).map_err(|_| "覆盖旧产物文件失败")?;
        }
        fs::rename(&temp, &target).map_err(|_| "保存产物文件失败")?;
        let hash = crate::skills::hash(content.as_bytes());
        Ok((relative, hash, content.len() as u64))
    }

    fn versions_of(&self, artifact_id: &str) -> Result<Vec<ArtifactVersionView>, String> {
        let rows = {
            let db = self.db()?;
            let mut statement = db
                .prepare("SELECT version, note, origin, created_at, relative_path, size_bytes, source_message_seq FROM artifact_versions WHERE artifact_id=?1 ORDER BY version ASC")
                .map_err(|_| "读取产物版本失败")?;
            let rows = statement
                .query_map([artifact_id], |row| {
                    Ok(VersionRow {
                        version: row.get(0)?,
                        note: row.get(1)?,
                        origin: row.get(2)?,
                        created_at: row.get(3)?,
                        relative_path: row.get(4)?,
                        size_bytes: row.get(5)?,
                        source_message_seq: row.get(6)?,
                    })
                })
                .map_err(|_| "读取产物版本失败")?
                .collect::<Result<Vec<_>, _>>()
                .map_err(|_| "读取产物版本失败")?;
            rows
        };
        let mut versions = Vec::with_capacity(rows.len());
        for row in rows {
            let path = self.file_path(&row.relative_path)?;
            let content = fs::read_to_string(&path).map_err(|_| format!("产物版本文件缺失或不可读：{}", row.relative_path))?;
            versions.push(ArtifactVersionView {
                version: row.version,
                note: row.note,
                origin: row.origin,
                at: row.created_at,
                content,
                size_bytes: row.size_bytes,
                source_message_seq: row.source_message_seq,
            });
        }
        Ok(versions)
    }

    fn share_of(&self, artifact_id: &str) -> Result<ShareState, String> {
        let db = self.db()?;
        let row = db
            .query_row(
                "SELECT enabled, days, code_on, code, url, token, created_at, expires_at FROM artifact_shares WHERE artifact_id=?1",
                [artifact_id],
                |row| {
                    Ok(ShareRow {
                        enabled: row.get(0)?,
                        days: row.get(1)?,
                        code_on: row.get(2)?,
                        code: row.get(3)?,
                        url: row.get(4)?,
                        token: row.get(5)?,
                        created_at: row.get(6)?,
                        expires_at: row.get(7)?,
                    })
                },
            )
            .optional()
            .map_err(|_| "读取产物分享状态失败")?;
        Ok(match row {
            Some(row) => ShareState {
                enabled: row.enabled,
                days: row.days,
                code_on: row.code_on,
                code: row.code,
                url: row.url,
                token: row.token,
                created_at: row.created_at,
                expires_at: row.expires_at,
            },
            None => ShareState { days: 30, ..Default::default() },
        })
    }

    fn view(&self, id: &str) -> Result<ArtifactView, String> {
        let db = self.db()?;
        let row = db
            .query_row(
                "SELECT id, title, kind, source_conversation_id, favorite, deleted_at, created_at, updated_at, in_kb FROM artifacts WHERE id=?1",
                [id],
                |row| {
                    Ok((
                        row.get::<_, String>(0)?,
                        row.get::<_, String>(1)?,
                        row.get::<_, String>(2)?,
                        row.get::<_, String>(3)?,
                        row.get::<_, i64>(4)? != 0,
                        row.get::<_, Option<i64>>(5)?,
                        row.get::<_, u64>(6)?,
                        row.get::<_, u64>(7)?,
                        row.get::<_, i64>(8)? != 0,
                    ))
                },
            )
            .optional()
            .map_err(|_| "读取产物失败")?
            .ok_or_else(|| "找不到这个产物".to_string())?;
        drop(db);
        let versions = self.versions_of(id)?;
        let share = self.share_of(id)?;
        Ok(ArtifactView {
            id: row.0,
            title: row.1,
            kind: row.2,
            source: row.3,
            star: row.4,
            shared: share.enabled,
            createdAt: row.6,
            updatedAt: row.7,
            trashed: row.5.is_some(),
            inKb: row.8,
            versions,
            shareDays: share.days,
            shareCodeOn: share.code_on,
            shareCode: share.code,
            shareConfigured: !share.url.is_empty(),
            shareUrl: share.url,
            shareExpiresAt: share.expires_at,
        })
    }

    pub fn list(&self) -> Result<Vec<ArtifactView>, String> {
        self.purge_expired()?;
        let ids = {
            let db = self.db()?;
            let mut statement = db
                .prepare("SELECT id FROM artifacts ORDER BY updated_at DESC")
                .map_err(|_| "读取产物列表失败")?;
            let ids = statement
                .query_map([], |row| row.get::<_, String>(0))
                .map_err(|_| "读取产物列表失败")?
                .collect::<Result<Vec<_>, _>>()
                .map_err(|_| "读取产物列表失败")?;
            ids
        };
        let mut items = Vec::with_capacity(ids.len());
        for id in ids {
            items.push(self.view(&id)?);
        }
        Ok(items)
    }

    pub fn get(&self, id: &str) -> Result<ArtifactView, String> {
        self.view(id)
    }

    /// Lightweight change fingerprint for background sync; never reads content files.
    pub fn change_signature(&self) -> Result<String, String> {
        let db = self.db()?;
        let mut statement = db
            .prepare("SELECT id, updated_at, COALESCE(deleted_at, 0) FROM artifacts ORDER BY id")
            .map_err(|_| "读取产物变更指纹失败")?;
        let rows = statement
            .query_map([], |row| {
                Ok(format!("{}:{}:{}", row.get::<_, String>(0)?, row.get::<_, u64>(1)?, row.get::<_, i64>(2)?))
            })
            .map_err(|_| "读取产物变更指纹失败")?
            .collect::<Result<Vec<_>, _>>()
            .map_err(|_| "读取产物变更指纹失败")?;
        Ok(crate::crypto::sha256_hex(rows.join("|").as_bytes()))
    }

    pub fn create(
        &self,
        kind: &str,
        title: &str,
        source_conversation_id: &str,
        source_message_seq: Option<i64>,
        content: &str,
        note: &str,
        origin: &str,
    ) -> Result<ArtifactView, String> {
        let kind = normalize_kind(kind)?;
        let title = validate_title(title)?;
        validate_content(content)?;
        let id = format!("art-{}-{}", now_ms(), crate::crypto::random_hex(8)?);
        let now = now_ms();
        let (relative, hash, size) = self.write_version_file(&id, 1, kind, content)?;
        {
            let db = self.db()?;
            db.execute(
                "INSERT INTO artifacts (id,title,kind,source_conversation_id,source_message_seq,current_version,favorite,deleted_at,created_at,updated_at,in_kb) VALUES (?1,?2,?3,?4,?5,1,0,NULL,?6,?6,0)",
                params![id, title, kind, source_conversation_id, source_message_seq, now],
            )
            .map_err(|_| "保存产物失败")?;
            db.execute(
                "INSERT INTO artifact_versions (artifact_id,version,relative_path,content_hash,size_bytes,created_at,origin,note,source_message_seq) VALUES (?1,1,?2,?3,?4,?5,?6,?7,?8)",
                params![id, relative, hash, size as i64, now, origin, note, source_message_seq],
            )
            .map_err(|_| "保存产物版本失败")?;
        }
        self.view(&id)
    }

    pub fn save_version(
        &self,
        id: &str,
        content: &str,
        note: &str,
        origin: &str,
        source_message_seq: Option<i64>,
    ) -> Result<ArtifactView, String> {
        validate_content(content)?;
        let (kind, next) = {
            let db = self.db()?;
            let (kind, current) = db
                .query_row("SELECT kind,current_version FROM artifacts WHERE id=?1", [id], |row| {
                    Ok((row.get::<_, String>(0)?, row.get::<_, i64>(1)?))
                })
                .optional()
                .map_err(|_| "读取产物失败")?
                .ok_or_else(|| "找不到这个产物".to_string())?;
            (kind, current + 1)
        };
        let (relative, hash, size) = self.write_version_file(id, next, &kind, content)?;
        let now = now_ms();
        {
            let db = self.db()?;
            db.execute(
                "INSERT INTO artifact_versions (artifact_id,version,relative_path,content_hash,size_bytes,created_at,origin,note,source_message_seq) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9)",
                params![id, next, relative, hash, size as i64, now, origin, note, source_message_seq],
            )
            .map_err(|_| "保存产物版本失败")?;
            db.execute(
                "UPDATE artifacts SET current_version=?1,updated_at=?2,in_kb=0 WHERE id=?3",
                params![next, now, id],
            )
            .map_err(|_| "更新产物失败")?;
        }
        self.view(id)
    }

    pub fn restore_version(&self, id: &str, version: i64) -> Result<ArtifactView, String> {
        let content = {
            let db = self.db()?;
            db.query_row(
                "SELECT relative_path FROM artifact_versions WHERE artifact_id=?1 AND version=?2",
                params![id, version],
                |row| row.get::<_, String>(0),
            )
            .optional()
            .map_err(|_| "读取产物版本失败")?
            .ok_or_else(|| "找不到这个产物版本".to_string())?
        };
        let path = self.file_path(&content)?;
        let content = fs::read_to_string(&path).map_err(|_| "产物版本文件不可读")?;
        self.save_version(id, &content, &format!("恢复自版本 {}", version), "恢复历史版本", None)
    }

    pub fn rename(&self, id: &str, title: &str) -> Result<ArtifactView, String> {
        let title = validate_title(title)?;
        let changed = self
            .db()?
            .execute("UPDATE artifacts SET title=?1,updated_at=?2 WHERE id=?3", params![title, now_ms(), id])
            .map_err(|_| "重命名产物失败")?;
        if changed == 0 {
            return Err("找不到这个产物".into());
        }
        self.view(id)
    }

    pub fn favorite(&self, id: &str, favorite: bool) -> Result<ArtifactView, String> {
        let changed = self
            .db()?
            .execute(
                "UPDATE artifacts SET favorite=?1,updated_at=?2 WHERE id=?3",
                params![favorite as i64, now_ms(), id],
            )
            .map_err(|_| "更新收藏失败")?;
        if changed == 0 {
            return Err("找不到这个产物".into());
        }
        self.view(id)
    }

    pub fn set_in_kb(&self, id: &str, in_kb: bool) -> Result<ArtifactView, String> {
        let changed = self
            .db()?
            .execute("UPDATE artifacts SET in_kb=?1 WHERE id=?2", params![in_kb as i64, id])
            .map_err(|_| "更新知识库状态失败")?;
        if changed == 0 {
            return Err("找不到这个产物".into());
        }
        self.view(id)
    }

    pub fn delete(&self, id: &str) -> Result<ArtifactView, String> {
        let changed = self
            .db()?
            .execute(
                "UPDATE artifacts SET deleted_at=?1,updated_at=?1 WHERE id=?2",
                params![now_ms(), id],
            )
            .map_err(|_| "移到回收站失败")?;
        if changed == 0 {
            return Err("找不到这个产物".into());
        }
        self.share_disable(id)?;
        self.view(id)
    }

    pub fn restore(&self, id: &str) -> Result<ArtifactView, String> {
        let changed = self
            .db()?
            .execute("UPDATE artifacts SET deleted_at=NULL,updated_at=?1 WHERE id=?2", params![now_ms(), id])
            .map_err(|_| "恢复产物失败")?;
        if changed == 0 {
            return Err("找不到这个产物".into());
        }
        self.view(id)
    }

    fn delete_files_for(&self, id: &str) -> Result<(), String> {
        let dir = self.artifacts_dir()?.join(safe_component(id));
        if dir.exists() {
            fs::remove_dir_all(&dir).map_err(|_| "删除产物文件失败，未彻底删除")?;
        }
        Ok(())
    }

    pub fn purge(&self, id: &str) -> Result<(), String> {
        let exists = self
            .db()?
            .query_row("SELECT id FROM artifacts WHERE id=?1", [id], |row| row.get::<_, String>(0))
            .optional()
            .map_err(|_| "读取产物失败")?
            .is_some();
        if !exists {
            return Err("找不到这个产物".into());
        }
        self.delete_files_for(id)?;
        let mut db = self.db()?;
        let tx = db.transaction().map_err(|_| "删除产物事务失败")?;
        tx.execute("DELETE FROM artifact_versions WHERE artifact_id=?1", [id])
            .map_err(|_| "删除产物版本失败")?;
        tx.execute("DELETE FROM artifact_shares WHERE artifact_id=?1", [id])
            .map_err(|_| "删除产物分享失败")?;
        tx.execute("DELETE FROM artifacts WHERE id=?1", [id])
            .map_err(|_| "删除产物记录失败")?;
        tx.commit().map_err(|_| "提交删除失败")?;
        Ok(())
    }

    pub fn empty_trash(&self) -> Result<usize, String> {
        let ids = {
            let db = self.db()?;
            let mut statement = db
                .prepare("SELECT id FROM artifacts WHERE deleted_at IS NOT NULL")
                .map_err(|_| "读取回收站失败")?;
            let ids = statement
                .query_map([], |row| row.get::<_, String>(0))
                .map_err(|_| "读取回收站失败")?
                .collect::<Result<Vec<_>, _>>()
                .map_err(|_| "读取回收站失败")?;
            ids
        };
        for id in &ids {
            self.purge(id)?;
        }
        Ok(ids.len())
    }

    pub fn purge_expired(&self) -> Result<usize, String> {
        let cutoff = now_ms().saturating_sub(TRASH_RETENTION_MS);
        let ids = {
            let db = self.db()?;
            let mut statement = db
                .prepare("SELECT id FROM artifacts WHERE deleted_at IS NOT NULL AND deleted_at < ?1")
                .map_err(|_| "读取过期产物失败")?;
            let ids = statement
                .query_map([cutoff as i64], |row| row.get::<_, String>(0))
                .map_err(|_| "读取过期产物失败")?
                .collect::<Result<Vec<_>, _>>()
                .map_err(|_| "读取过期产物失败")?;
            ids
        };
        for id in &ids {
            self.purge(id)?;
        }
        Ok(ids.len())
    }

    pub fn duplicate(&self, id: &str) -> Result<ArtifactView, String> {
        let original = self.view(id)?;
        let latest = original.versions.last().ok_or("产物没有可复制的版本")?;
        let title = format!("{} 副本", original.title);
        self.create(
            &original.kind,
            &title,
            "",
            None,
            &latest.content,
            "复制一份",
            "复制",
        )
    }

    /// 回退/编辑共用：删除截断点之后的产物版本；若产物仅存在于截断点之后，
    /// 移到回收站而不是静默消失。返回受影响数量供界面提示。
    pub fn rollback_conversation(&self, conversation_id: &str, cutoff_seq: i64) -> Result<ArtifactRollback, String> {
        let artifacts = self.list()?;
        let mut affected = 0usize;
        let mut versions_removed = 0usize;
        let mut artifacts_trashed = 0usize;
        for artifact in artifacts {
            if artifact.source != conversation_id {
                continue;
            }
            let doomed: Vec<&ArtifactVersionView> = artifact
                .versions
                .iter()
                .filter(|version| version.source_message_seq.is_some_and(|seq| seq >= cutoff_seq))
                .collect();
            if doomed.is_empty() {
                continue;
            }
            affected += 1;
            let remaining: Vec<&ArtifactVersionView> = artifact
                .versions
                .iter()
                .filter(|version| !version.source_message_seq.is_some_and(|seq| seq >= cutoff_seq))
                .collect();
            {
                let mut db = self.db()?;
                let tx = db.transaction().map_err(|_| "回退产物事务失败")?;
                for version in &doomed {
                    if let Ok((relative,)) = tx.query_row(
                        "SELECT relative_path FROM artifact_versions WHERE artifact_id=?1 AND version=?2",
                        params![artifact.id, version.version],
                        |row| Ok((row.get::<_, String>(0)?,)),
                    ) {
                        let path = self.file_path(&relative)?;
                        let _ = fs::remove_file(path);
                    }
                    tx.execute(
                        "DELETE FROM artifact_versions WHERE artifact_id=?1 AND version=?2",
                        params![artifact.id, version.version],
                    )
                    .map_err(|_| "删除回退的产物版本失败")?;
                    versions_removed += 1;
                }
                if let Some(latest) = remaining.last() {
                    tx.execute(
                        "UPDATE artifacts SET current_version=?1,updated_at=?2 WHERE id=?3",
                        params![latest.version, now_ms(), artifact.id],
                    )
                    .map_err(|_| "更新回退后的产物版本失败")?;
                } else {
                    tx.execute(
                        "UPDATE artifacts SET deleted_at=?1,updated_at=?1 WHERE id=?2",
                        params![now_ms(), artifact.id],
                    )
                    .map_err(|_| "移入回收站失败")?;
                    artifacts_trashed += 1;
                }
                tx.commit().map_err(|_| "提交回退失败")?;
            }
        }
        Ok(ArtifactRollback { affected, versions_removed, artifacts_trashed })
    }

    pub fn share_disable(&self, id: &str) -> Result<(), String> {
        let changed = self
            .db()?
            .execute(
                "UPDATE artifact_shares SET enabled=0,url='',token='',expires_at=0 WHERE artifact_id=?1",
                [id],
            )
            .map_err(|_| "关闭分享失败")?;
        let _ = changed;
        Ok(())
    }

    #[allow(clippy::too_many_arguments)]
    pub fn share_apply(
        &self,
        id: &str,
        days: u32,
        code_on: bool,
        code: &str,
        url: &str,
        token: &str,
        expires_at: u64,
    ) -> Result<ArtifactView, String> {
        if !matches!(days, 0 | 7 | 30) {
            return Err("分享有效期仅支持 7 天、30 天或长期".into());
        }
        if code_on && (code.chars().count() != 4 || !code.chars().all(|ch| ch.is_ascii_alphanumeric())) {
            return Err("提取码须为 4 位字母或数字".into());
        }
        if url.trim().is_empty() || token.trim().is_empty() {
            return Err("CloudBase 未返回有效分享链接，本次未开启分享".into());
        }
        let now = now_ms();
        let db = self.db()?;
        db.execute(
            "INSERT INTO artifact_shares (artifact_id,enabled,days,code_on,code,url,token,created_at,expires_at)
             VALUES (?1,1,?2,?3,?4,?5,?6,?7,?8)
             ON CONFLICT(artifact_id) DO UPDATE SET enabled=1,days=excluded.days,code_on=excluded.code_on,code=excluded.code,url=excluded.url,token=excluded.token,created_at=excluded.created_at,expires_at=excluded.expires_at",
            params![id, days, code_on as i64, code, url, token, now, expires_at as i64],
        )
        .map_err(|_| "保存分享状态失败")?;
        drop(db);
        self.view(id)
    }

    pub fn current_content(&self, id: &str, version: Option<i64>) -> Result<(String, i64), String> {
        let artifact = self.view(id)?;
        let chosen = match version {
            Some(version) => artifact
                .versions
                .iter()
                .find(|item| item.version == version)
                .ok_or_else(|| "找不到这个产物版本".to_string())?,
            None => artifact.versions.last().ok_or("产物没有可导出的版本")?,
        };
        Ok((chosen.content.clone(), chosen.version))
    }

    pub fn current_file(&self, id: &str, version: Option<i64>) -> Result<PathBuf, String> {
        let version = match version {
            Some(version) => version,
            None => self
                .view(id)?
                .versions
                .last()
                .map(|item| item.version)
                .ok_or("产物没有可导出的版本")?,
        };
        let relative = {
            let db = self.db()?;
            db.query_row(
                "SELECT relative_path FROM artifact_versions WHERE artifact_id=?1 AND version=?2",
                params![id, version],
                |row| row.get::<_, String>(0),
            )
            .optional()
            .map_err(|_| "读取产物路径失败")?
            .ok_or_else(|| "找不到这个产物版本".to_string())?
        };
        self.file_path(&relative)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::settings::{Settings, Store};
    use std::time::{SystemTime, UNIX_EPOCH};

    fn fixture() -> (ArtifactStore, PathBuf) {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_nanos();
        let root = std::env::temp_dir().join(format!("yanban-artifacts-test-{}", stamp));
        std::fs::create_dir_all(&root).unwrap();
        let settings = Arc::new(Store::open(root.join("settings")).unwrap());
        let mut prefs: Settings = settings.get().unwrap();
        prefs.artifacts_root = root.join("work").display().to_string();
        settings.save(prefs).unwrap();
        let store = ArtifactStore::open(&root.join("yanban.db"), settings).unwrap();
        (store, root)
    }

    #[test]
    fn create_saves_file_and_version() {
        let (store, root) = fixture();
        let artifact = store.create("doc", "地下水分析", "7", Some(3), "# 标题\n\n正文", "初版", "对话生成").unwrap();
        assert_eq!(artifact.versions.len(), 1);
        assert_eq!(artifact.source, "7");
        let file = store.current_file(&artifact.id, None).unwrap();
        assert!(file.starts_with(root.join("work").join("Artifacts")));
        assert_eq!(std::fs::read_to_string(file).unwrap(), "# 标题\n\n正文");
    }

    #[test]
    fn save_and_restore_version_keeps_history() {
        let (store, _root) = fixture();
        let artifact = store.create("sheet", "实验清单", "", None, "a\tb", "初版", "手动").unwrap();
        let saved = store.save_version(&artifact.id, "a\tb\n1\t2", "补数据", "手动编辑", None).unwrap();
        assert_eq!(saved.versions.len(), 2);
        let restored = store.restore_version(&artifact.id, 1).unwrap();
        assert_eq!(restored.versions.len(), 3);
        assert_eq!(restored.versions.last().unwrap().note, "恢复自版本 1");
    }

    #[test]
    fn delete_keeps_trash_until_purge() {
        let (store, _root) = fixture();
        let artifact = store.create("chart", "图表", "", None, "{}", "初版", "手动").unwrap();
        let trashed = store.delete(&artifact.id).unwrap();
        assert!(trashed.trashed);
        let restored = store.restore(&artifact.id).unwrap();
        assert!(!restored.trashed);
        store.purge(&artifact.id).unwrap();
        assert!(store.get(&artifact.id).is_err());
    }

    #[test]
    fn rollback_removes_versions_after_cutoff() {
        let (store, _root) = fixture();
        let artifact = store.create("doc", "回退测试", "42", Some(1), "v1", "初版", "对话生成").unwrap();
        store.save_version(&artifact.id, "v2", "第二版", "对话生成", Some(4)).unwrap();
        let result = store.rollback_conversation("42", 3).unwrap();
        assert_eq!(result.affected, 1);
        assert_eq!(result.versions_removed, 1);
        let after = store.get(&artifact.id).unwrap();
        assert_eq!(after.versions.len(), 1);
    }

    #[test]
    fn share_apply_requires_real_url() {
        let (store, _root) = fixture();
        let artifact = store.create("web", "网页", "", None, "<html></html>", "初版", "手动").unwrap();
        assert!(store.share_apply(&artifact.id, 7, false, "", "", "", 0).is_err());
        let shared = store
            .share_apply(&artifact.id, 7, true, "AB12", "https://example.com/s/1", "tok", now_ms() + 1000)
            .unwrap();
        assert!(shared.shared);
        assert_eq!(shared.shareCode, "AB12");
        store.share_disable(&artifact.id).unwrap();
        assert!(!store.get(&artifact.id).unwrap().shared);
    }
}
