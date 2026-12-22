//! Task 6 local data layer: SQLite `projects` mirror and `memories` table,
//! plus data export/clear helpers used by the desktop data-management page.
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

pub fn now_ms() -> u64 { SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis().min(u64::MAX as u128) as u64 }

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct ProjectRecord {
    pub id: String,
    pub name: String,
    pub description: String,
    pub instructions: String,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct MemoryRecord {
    pub id: i64,
    pub content: String,
    pub source: String,
    pub level: String,
    pub project_id: String,
    pub updated_at_ms: u64,
    #[serde(default)]
    pub sync_id: String,
    #[serde(default)]
    pub remote_revision: u64,
    #[serde(default)]
    pub pending: bool,
    #[serde(default)]
    pub owner: String,
    #[serde(default)]
    pub account_hash: String,
    #[serde(default)]
    pub deleted: bool,
}

/// B19 nightly memory tidy report. `added` counts memories created or edited
/// since the previous report, `merged` counts near-duplicates merged away and
/// `removed` counts exact duplicates removed. `status` is `ok` or `failed`.
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryTidyReport {
    pub id: i64,
    pub date: String,
    pub at_ms: u64,
    pub summary: String,
    pub added: usize,
    pub merged: usize,
    pub removed: usize,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub reason: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SkillInstallLog {
    pub id: i64,
    pub skill_id: String,
    pub source: String,
    pub scan_verdict: String,
    pub scan_message: String,
    pub mode: String,
    pub at_ms: i64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SkillUpdateState {
    pub skill_id: String,
    pub checked_at_ms: u64,
    pub status: String,
    pub current_version: String,
    pub latest_version: String,
    pub message: String,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct MemoryMergeReport {
    pub inserted: usize,
    pub replaced: usize,
    pub conflicts: usize,
    pub identical: usize,
    pub superseded: usize,
}

#[derive(Clone, Debug, Serialize)]
pub struct EconomySelection {
    pub changed: bool,
    pub channel_id: String,
    pub model: String,
    pub message: String,
}

/// Pick the cheapest available real model from the live catalogue and make it
/// the default. Only used when the user switches economy mode on.
pub fn pick_economy_default(models: &crate::model_registry::Hub, preferences: &mut crate::settings::Settings) -> Result<EconomySelection, String> {
    let snapshot = models.snapshot()?;
    let mut best: Option<(u32, String, String, Option<String>)> = None;
    for channel in snapshot.channels.iter().filter(|channel| channel.usable()) {
        for model in &channel.models {
            let haystack = format!("{} {} {}", channel.id, model.id, model.name).to_lowercase();
            let mut score = 0u32;
            if channel.id.starts_with("magpie:") { score += 100; }
            if channel.id == "magpie:codearts" { score += 60; }
            if haystack.contains("flash") { score += 50; }
            if haystack.contains("mini") { score += 40; }
            if haystack.contains("lite") { score += 35; }
            if haystack.contains("deepseek") { score += 30; }
            if haystack.contains("haiku") { score += 20; }
            if haystack.contains("turbo") { score += 10; }
            if channel.id.starts_with("magpie") { score += 20; }
            if best.as_ref().is_none_or(|(current, _, _, _)| score > *current) {
                best = Some((score, channel.id.clone(), model.id.clone(), model.default_effort.clone()));
            }
        }
    }
    let Some((score, channel_id, model, effort)) = best.filter(|(score, _, _, _)| *score > 0) else {
        return Ok(EconomySelection { changed: false, channel_id: preferences.default_channel.clone(), model: preferences.default_model.clone(), message: "未找到可用低价通道，保持当前默认模型".into() });
    };
    let _ = score;
    if preferences.default_channel == channel_id && preferences.default_model == model {
        return Ok(EconomySelection { changed: false, channel_id, model, message: "默认模型已经是低价通道".into() });
    }
    preferences.default_channel = channel_id.clone();
    preferences.default_model = model.clone();
    preferences.default_effort = effort;
    Ok(EconomySelection { changed: true, channel_id: channel_id.clone(), model: model.clone(), message: format!("经济模式已切换默认模型到 {} · {}", channel_id, model) })
}

pub struct Task6Store {
    connection: Mutex<Connection>,
}

impl Task6Store {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        if let Some(parent) = path.parent() { fs::create_dir_all(parent).map_err(|_| "无法创建数据目录")?; }
        let connection = Connection::open(&path).map_err(|_| "无法打开本地数据数据库")?;
        connection.execute_batch(
            "PRAGMA journal_mode=WAL;
             CREATE TABLE IF NOT EXISTS projects(
                 id TEXT PRIMARY KEY,
                 name TEXT NOT NULL,
                 description TEXT NOT NULL DEFAULT '',
                 instructions TEXT NOT NULL DEFAULT '',
                 created_at_ms INTEGER NOT NULL,
                 updated_at_ms INTEGER NOT NULL
             );
             CREATE TABLE IF NOT EXISTS memories(
                 id INTEGER PRIMARY KEY AUTOINCREMENT,
                 content TEXT NOT NULL,
                 source TEXT NOT NULL DEFAULT 'manual',
                 level TEXT NOT NULL DEFAULT 'user',
                 project_id TEXT NOT NULL DEFAULT '',
                 updated_at_ms INTEGER NOT NULL
             );
             CREATE INDEX IF NOT EXISTS memories_level ON memories(level, project_id);
             CREATE TABLE IF NOT EXISTS skill_install_log(
                 id INTEGER PRIMARY KEY AUTOINCREMENT,
                 skill_id TEXT NOT NULL,
                 source TEXT NOT NULL DEFAULT '',
                 scan_verdict TEXT NOT NULL DEFAULT '',
                 scan_message TEXT NOT NULL DEFAULT '',
                 mode TEXT NOT NULL DEFAULT 'manual',
                 at_ms INTEGER NOT NULL
             );
             CREATE TABLE IF NOT EXISTS skill_update_state(
                 skill_id TEXT PRIMARY KEY,
                 checked_at_ms INTEGER NOT NULL DEFAULT 0,
                 status TEXT NOT NULL DEFAULT 'unknown',
                 current_version TEXT NOT NULL DEFAULT '',
                 latest_version TEXT NOT NULL DEFAULT '',
                 message TEXT NOT NULL DEFAULT ''
             );
             CREATE TABLE IF NOT EXISTS memory_tidy_reports(
                 id INTEGER PRIMARY KEY AUTOINCREMENT,
                 date TEXT NOT NULL,
                 at_ms INTEGER NOT NULL,
                 summary TEXT NOT NULL,
                 added INTEGER NOT NULL DEFAULT 0,
                 merged INTEGER NOT NULL DEFAULT 0,
                 removed INTEGER NOT NULL DEFAULT 0,
                 status TEXT NOT NULL DEFAULT 'ok',
                 reason TEXT NOT NULL DEFAULT ''
             );"
        ).map_err(|_| "初始化本地数据表失败")?;
        let store = Self { connection: Mutex::new(connection) };
        store.ensure_sync_schema()?;
        Ok(store)
    }

    /// Additive migration for task 12 cloud sync columns; existing task 6–10
    /// databases keep working without a destructive rebuild.
    fn ensure_sync_schema(&self) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut existing = std::collections::BTreeSet::new();
        {
            let mut statement = connection.prepare("PRAGMA table_info(memories)").map_err(|_| "读取记忆表结构失败")?;
            let rows = statement.query_map([], |row| row.get::<_, String>(1)).map_err(|_| "读取记忆表结构失败")?;
            for row in rows {
                if let Ok(name) = row { existing.insert(name); }
            }
        }
        for (name, ddl) in [
            ("sync_id", "ALTER TABLE memories ADD COLUMN sync_id TEXT NOT NULL DEFAULT ''"),
            ("remote_revision", "ALTER TABLE memories ADD COLUMN remote_revision INTEGER NOT NULL DEFAULT 0"),
            ("dirty", "ALTER TABLE memories ADD COLUMN dirty INTEGER NOT NULL DEFAULT 0"),
            ("deleted", "ALTER TABLE memories ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0"),
            ("pending", "ALTER TABLE memories ADD COLUMN pending INTEGER NOT NULL DEFAULT 0"),
            ("conflict_group", "ALTER TABLE memories ADD COLUMN conflict_group TEXT NOT NULL DEFAULT ''"),
            ("owner", "ALTER TABLE memories ADD COLUMN owner TEXT NOT NULL DEFAULT 'local'"),
            ("account_hash", "ALTER TABLE memories ADD COLUMN account_hash TEXT NOT NULL DEFAULT ''"),
        ] {
            if existing.contains(name) { continue; }
            connection.execute(ddl, []).map_err(|_| "升级记忆表结构失败")?;
        }
        connection.execute("DROP INDEX IF EXISTS memories_sync_unique", []).map_err(|_| "清理记忆同步旧索引失败")?;
        connection.execute("CREATE INDEX IF NOT EXISTS memories_sync_id ON memories(sync_id)", []).map_err(|_| "创建记忆同步索引失败")?;
        Ok(())
    }

    pub fn upsert_project(&self, project: &ProjectRecord) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "INSERT INTO projects(id,name,description,instructions,created_at_ms,updated_at_ms)
             VALUES(?1,?2,?3,?4,?5,?6)
             ON CONFLICT(id) DO UPDATE SET name=excluded.name,description=excluded.description,instructions=excluded.instructions,updated_at_ms=excluded.updated_at_ms",
            params![project.id, project.name, project.description, project.instructions, project.created_at_ms as i64, project.updated_at_ms as i64],
        ).map_err(|_| "保存项目失败")?;
        Ok(())
    }

    pub fn delete_project(&self, id: &str) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute("DELETE FROM projects WHERE id=?1", params![id]).map_err(|_| "删除项目失败")?;
        connection.execute("DELETE FROM memories WHERE level='project' AND project_id=?1", params![id]).map_err(|_| "清理项目记忆失败")?;
        Ok(())
    }

    pub fn list_projects(&self) -> Result<Vec<ProjectRecord>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare("SELECT id,name,description,instructions,created_at_ms,updated_at_ms FROM projects ORDER BY updated_at_ms DESC").map_err(|_| "读取项目失败")?;
        let rows = statement.query_map([], |row| Ok(ProjectRecord {
            id: row.get(0)?, name: row.get(1)?, description: row.get(2)?, instructions: row.get(3)?,
            created_at_ms: row.get::<_,i64>(4)? as u64, updated_at_ms: row.get::<_,i64>(5)? as u64,
        })).map_err(|_| "读取项目失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取项目失败".to_string())
    }

    const MEMORY_COLUMNS: &'static str = "id,content,source,level,project_id,updated_at_ms,sync_id,remote_revision,pending,owner,account_hash,deleted";

    fn memory_from_row(row: &rusqlite::Row<'_>) -> rusqlite::Result<MemoryRecord> {
        Ok(MemoryRecord {
            id: row.get(0)?,
            content: row.get(1)?,
            source: row.get(2)?,
            level: row.get(3)?,
            project_id: row.get(4)?,
            updated_at_ms: row.get::<_, i64>(5)? as u64,
            sync_id: row.get(6)?,
            remote_revision: row.get::<_, i64>(7)? as u64,
            pending: row.get::<_, i64>(8)? != 0,
            owner: row.get(9)?,
            account_hash: row.get(10)?,
            deleted: row.get::<_, i64>(11)? != 0,
        })
    }

    pub fn list_memories(&self) -> Result<Vec<MemoryRecord>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let sql = format!("SELECT {} FROM memories WHERE deleted=0 ORDER BY updated_at_ms DESC,id DESC", Self::MEMORY_COLUMNS);
        let mut statement = connection.prepare(&sql).map_err(|_| "读取记忆失败")?;
        let rows = statement.query_map([], |row| Self::memory_from_row(row)).map_err(|_| "读取记忆失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取记忆失败".to_string())
    }

    /// UI-visible rows: local memories always, cloud-pulled rows only for the
    /// currently logged-in account. Logged out must never show cached cloud data.
    pub fn list_memories_visible(&self, logged_in: bool, account_hash: Option<&str>) -> Result<Vec<MemoryRecord>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let (sql, args): (String, Vec<Box<dyn rusqlite::ToSql>>) = if logged_in {
            (
                format!("SELECT {} FROM memories WHERE deleted=0 AND (owner='local' OR (owner='cloud' AND account_hash=?1)) ORDER BY updated_at_ms DESC,id DESC", Self::MEMORY_COLUMNS),
                vec![Box::new(account_hash.unwrap_or("").to_string())],
            )
        } else {
            (
                format!("SELECT {} FROM memories WHERE deleted=0 AND owner='local' ORDER BY updated_at_ms DESC,id DESC", Self::MEMORY_COLUMNS),
                Vec::new(),
            )
        };
        let mut statement = connection.prepare(&sql).map_err(|_| "读取记忆失败")?;
        let params_ref: Vec<&dyn rusqlite::ToSql> = args.iter().map(|value| value.as_ref()).collect();
        let rows = statement.query_map(params_ref.as_slice(), |row| Self::memory_from_row(row)).map_err(|_| "读取记忆失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取记忆失败".to_string())
    }

    pub fn all_memory_snapshots(&self) -> Result<Vec<crate::memory_sync::LocalMemorySnapshot>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare("SELECT id,sync_id,content,source,level,project_id,updated_at_ms,remote_revision,dirty,deleted FROM memories").map_err(|_| "读取记忆同步状态失败")?;
        let rows = statement.query_map([], |row| Ok(crate::memory_sync::LocalMemorySnapshot {
            id: row.get(0)?,
            sync_id: row.get(1)?,
            content: row.get(2)?,
            source: row.get(3)?,
            level: row.get(4)?,
            project_id: row.get(5)?,
            updated_at_ms: row.get::<_, i64>(6)? as u64,
            remote_revision: row.get::<_, i64>(7)? as u64,
            dirty: row.get::<_, i64>(8)? != 0,
            deleted: row.get::<_, i64>(9)? != 0,
        })).map_err(|_| "读取记忆同步状态失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取记忆同步状态失败".to_string())
    }

    pub fn add_memory(&self, content: &str, source: &str, level: &str, project_id: &str) -> Result<MemoryRecord, String> {
        let content = content.trim();
        if content.is_empty() || content.chars().count() > 4000 || content.chars().any(|c| c == '\u{0}') { return Err("记忆内容须为 1–4000 个字符".into()); }
        if level != "user" && level != "project" { return Err("记忆层级无效".into()); }
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let stamp = now_ms();
        let sync_id = crate::crypto::random_hex(16)?;
        connection.execute("INSERT INTO memories(content,source,level,project_id,updated_at_ms,sync_id,dirty,owner) VALUES(?1,?2,?3,?4,?5,?6,1,'local')",
            params![content, source, level, project_id, stamp as i64, sync_id]).map_err(|_| "保存记忆失败")?;
        Ok(MemoryRecord { id: connection.last_insert_rowid(), content: content.into(), source: source.into(), level: level.into(), project_id: project_id.into(), updated_at_ms: stamp, sync_id, remote_revision: 0, pending: false, owner: "local".into(), account_hash: String::new(), deleted: false })
    }

    pub fn import_memories(&self, lines: &[String], source: &str) -> Result<Vec<MemoryRecord>, String> {
        let mut saved = Vec::new();
        for line in lines {
            let line = line.trim();
            if line.is_empty() { continue; }
            saved.push(self.add_memory(line, source, "user", "")?);
            if saved.len() >= 500 { break; }
        }
        if saved.is_empty() { return Err("没有可导入的记忆内容".into()); }
        Ok(saved)
    }

    pub fn get_memory(&self, id: i64) -> Result<Option<MemoryRecord>, String> {
        let connection = self.connection.lock().map_err(|_| "数据库不可用")?;
        let sql = format!("SELECT {} FROM memories WHERE id=?1", Self::MEMORY_COLUMNS);
        connection
            .query_row(&sql, params![id], |row| Self::memory_from_row(row))
            .optional()
            .map_err(|_| "读取记忆失败".to_string())
    }

    pub fn update_memory(&self, id: i64, content: &str) -> Result<MemoryRecord, String> {
        let content = content.trim();
        if content.is_empty() || content.chars().count() > 4000 { return Err("记忆内容须为 1–4000 个字符".into()); }
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let stamp = now_ms();
        let changed = connection.execute("UPDATE memories SET content=?1,updated_at_ms=?2,dirty=1,deleted=0 WHERE id=?3", params![content, stamp as i64, id]).map_err(|_| "更新记忆失败")?;
        if changed == 0 { return Err("记忆不存在".into()); }
        let sql = format!("SELECT {} FROM memories WHERE id=?1", Self::MEMORY_COLUMNS);
        let record = connection.query_row(&sql, params![id], |row| Self::memory_from_row(row)).optional().map_err(|_| "读取记忆失败")?.ok_or("记忆不存在")?;
        Ok(record)
    }

    pub fn delete_memory(&self, id: i64) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute("UPDATE memories SET deleted=1,updated_at_ms=?1,dirty=1 WHERE id=?2", params![now_ms() as i64, id]).map_err(|_| "删除记忆失败")?;
        Ok(())
    }

    pub fn add_skill_install_log(&self, skill_id: &str, source: &str, scan_verdict: &str, scan_message: &str, mode: &str) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "INSERT INTO skill_install_log(skill_id,source,scan_verdict,scan_message,mode,at_ms) VALUES(?1,?2,?3,?4,?5,?6)",
            params![skill_id, source, scan_verdict, scan_message, mode, now_ms() as i64],
        ).map_err(|_| "写入技能安装记录失败")?;
        Ok(())
    }

    pub fn list_skill_install_log(&self, limit: usize) -> Result<Vec<SkillInstallLog>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare(
            "SELECT id,skill_id,source,scan_verdict,scan_message,mode,at_ms FROM skill_install_log ORDER BY id DESC LIMIT ?1"
        ).map_err(|_| "读取技能安装记录失败")?;
        let rows = statement.query_map(params![limit.clamp(1, 500) as i64], |row| Ok(SkillInstallLog {
            id: row.get(0)?, skill_id: row.get(1)?, source: row.get(2)?, scan_verdict: row.get(3)?,
            scan_message: row.get(4)?, mode: row.get(5)?, at_ms: row.get(6)?,
        })).map_err(|_| "读取技能安装记录失败")?;
        Ok(rows.filter_map(Result::ok).collect())
    }

    pub fn set_skill_update_state(&self, state: &SkillUpdateState) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "INSERT INTO skill_update_state(skill_id,checked_at_ms,status,current_version,latest_version,message)
             VALUES(?1,?2,?3,?4,?5,?6)
             ON CONFLICT(skill_id) DO UPDATE SET checked_at_ms=excluded.checked_at_ms,status=excluded.status,
             current_version=excluded.current_version,latest_version=excluded.latest_version,message=excluded.message",
            params![state.skill_id, state.checked_at_ms as i64, state.status, state.current_version, state.latest_version, state.message],
        ).map_err(|_| "写入技能更新状态失败")?;
        Ok(())
    }

    pub fn list_skill_update_state(&self) -> Result<Vec<SkillUpdateState>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare(
            "SELECT skill_id,checked_at_ms,status,current_version,latest_version,message FROM skill_update_state ORDER BY skill_id"
        ).map_err(|_| "读取技能更新状态失败")?;
        let rows = statement.query_map([], |row| Ok(SkillUpdateState {
            skill_id: row.get(0)?, checked_at_ms: row.get(1)?, status: row.get(2)?,
            current_version: row.get(3)?, latest_version: row.get(4)?, message: row.get(5)?,
        })).map_err(|_| "读取技能更新状态失败")?;
        Ok(rows.filter_map(Result::ok).collect())
    }

    pub fn clear_memories(&self) -> Result<usize, String> {
        let connection = self.connection.lock().map_err(|_| "数据库不可用")?;
        Ok(connection.execute("DELETE FROM memories", []).map_err(|_| "清空记忆失败")?)
    }

    /// Merge a cloud pull into local SQLite. Identical ids changed on both sides
    /// keep two copies, both marked pending for explicit user resolution.
    pub fn merge_remote_memories(&self, remote: Vec<crate::memory_sync::RemoteMemoryItem>, account_hash: &str) -> Result<MemoryMergeReport, String> {
        let snapshots = self.all_memory_snapshots()?;
        let plan = crate::memory_sync::plan_merge(&snapshots, remote);
        let mut report = MemoryMergeReport { identical: plan.identical, superseded: plan.superseded, ..Default::default() };
        let mut connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let transaction = connection.transaction().map_err(|_| "开始记忆合并事务失败")?;
        for item in &plan.insert {
            transaction.execute(
                "INSERT INTO memories(content,source,level,project_id,updated_at_ms,sync_id,remote_revision,pending,owner,account_hash,deleted,dirty)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,0,'cloud',?8,?9,0)",
                params![item.content, item.source, item.level, item.project_id, item.updated_at_ms as i64, item.sync_id, item.revision as i64, account_hash, item.deleted as i64],
            ).map_err(|_| "写入云端记忆失败")?;
            report.inserted += 1;
        }
        for item in &plan.replace {
            transaction.execute(
                "UPDATE memories SET content=?1,source=?2,level=?3,project_id=?4,updated_at_ms=?5,remote_revision=?6,deleted=?7,dirty=0 WHERE sync_id=?8",
                params![item.content, item.source, item.level, item.project_id, item.updated_at_ms as i64, item.revision as i64, item.deleted as i64, item.sync_id],
            ).map_err(|_| "更新记忆失败")?;
            report.replaced += 1;
        }
        for conflict in &plan.conflicts {
            let group = crate::crypto::random_hex(8)?;
            transaction.execute("UPDATE memories SET pending=1,conflict_group=?1 WHERE id=?2", params![group, conflict.local_id]).map_err(|_| "标记记忆冲突失败")?;
            let exists: Option<i64> = transaction.query_row(
                "SELECT id FROM memories WHERE sync_id=?1 AND owner='cloud' AND pending=1 AND remote_revision=?2",
                params![conflict.remote.sync_id, conflict.remote.revision as i64],
                |row| row.get(0),
            ).optional().map_err(|_| "检查记忆冲突失败")?;
            if exists.is_none() {
                transaction.execute(
                    "INSERT INTO memories(content,source,level,project_id,updated_at_ms,sync_id,remote_revision,pending,conflict_group,owner,account_hash,deleted,dirty)
                     VALUES(?1,?2,?3,?4,?5,?6,?7,1,?8,'cloud',?9,?10,0)",
                    params![conflict.remote.content, conflict.remote.source, conflict.remote.level, conflict.remote.project_id, conflict.remote.updated_at_ms as i64, conflict.remote.sync_id, conflict.remote.revision as i64, group, account_hash, conflict.remote.deleted as i64],
                ).map_err(|_| "保留云端冲突副本失败")?;
            }
            report.conflicts += 1;
        }
        transaction.commit().map_err(|_| "提交记忆合并失败")?;
        Ok(report)
    }

    /// The user explicitly picked one copy of a conflict. Everything else in
    /// the same conflict group is discarded; a kept local copy is queued for push.
    pub fn resolve_memory_conflict(&self, id: i64) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let (group, owner, revision): (String, String, i64) = connection.query_row(
            "SELECT conflict_group,owner,remote_revision FROM memories WHERE id=?1",
            params![id],
            |row| Ok((row.get(0)?, row.get(1)?, row.get::<_, i64>(2)?)),
        ).optional().map_err(|_| "读取记忆冲突失败")?.ok_or("记忆不存在")?;
        if group.is_empty() { return Err("该记忆不在待确认冲突中".into()); }
        let max_revision: i64 = connection.query_row(
            "SELECT COALESCE(MAX(remote_revision),0) FROM memories WHERE conflict_group=?1",
            params![group],
            |row| row.get(0),
        ).map_err(|_| "读取记忆冲突版本失败")?;
        connection.execute("DELETE FROM memories WHERE conflict_group=?1 AND id<>?2", params![group, id]).map_err(|_| "清理冲突副本失败")?;
        let dirty = if owner == "local" { 1 } else { 0 };
        connection.execute(
            "UPDATE memories SET pending=0,conflict_group='',remote_revision=?1,dirty=?2,deleted=0 WHERE id=?3",
            params![max_revision.max(revision), dirty, id],
        ).map_err(|_| "确认记忆版本失败")?;
        Ok(())
    }

    pub fn pending_conflict_count(&self, account_hash: Option<&str>) -> Result<usize, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let count: i64 = match account_hash {
            Some(hash) => connection.query_row(
                "SELECT COUNT(*) FROM memories WHERE pending=1 AND (owner='local' OR account_hash=?1)",
                params![hash], |row| row.get(0),
            ),
            None => connection.query_row("SELECT COUNT(*) FROM memories WHERE pending=1 AND owner='local'", [], |row| row.get(0)),
        }.map_err(|_| "统计待确认记忆失败")?;
        Ok(count as usize)
    }

    /// Dirty rows eligible for upload to the current account.
    pub fn dirty_memory_items(&self, account_hash: &str, limit: usize) -> Result<Vec<crate::memory_sync::MemorySyncItem>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare(
            "SELECT sync_id,content,source,level,project_id,updated_at_ms,deleted,remote_revision FROM memories
             WHERE dirty=1 AND (owner='local' OR (owner='cloud' AND account_hash=?1)) AND (account_hash='' OR account_hash=?1) AND sync_id<>'' LIMIT ?2",
        ).map_err(|_| "读取待同步记忆失败")?;
        let rows = statement.query_map(params![account_hash, limit as i64], |row| Ok(crate::memory_sync::MemorySyncItem {
            sync_id: row.get(0)?,
            content: row.get(1)?,
            source: row.get(2)?,
            level: row.get(3)?,
            project_id: row.get(4)?,
            updated_at_ms: row.get::<_, i64>(5)? as u64,
            deleted: row.get::<_, i64>(6)? != 0,
            base_revision: row.get::<_, i64>(7)? as u64,
        })).map_err(|_| "读取待同步记忆失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取待同步记忆失败".to_string())
    }

    pub fn mark_memory_synced(&self, sync_id: &str, revision: u64, account_hash: &str) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "UPDATE memories SET remote_revision=?1,dirty=0,account_hash=?2 WHERE sync_id=?3",
            params![revision as i64, account_hash, sync_id],
        ).map_err(|_| "标记记忆已同步失败")?;
        Ok(())
    }

    pub fn prompt_context_visible(&self, project_id: Option<&str>, logged_in: bool, account_hash: Option<&str>) -> Result<String, String> {
        let memories = self.list_memories_visible(logged_in, account_hash)?;
        let mut relevant: Vec<&MemoryRecord> = memories.iter().filter(|memory| match memory.level.as_str() {
            "user" => true,
            "project" => project_id.is_some_and(|id| !id.is_empty() && memory.project_id == id),
            _ => false,
        }).collect();
        relevant.truncate(80);
        if relevant.is_empty() { return Ok(String::new()); }
        let mut text = String::from("\n<yanban-memories>\n以下是从本地记忆库检索到的长期记忆；仅在相关时使用并注明来源，不得编造未列出的内容：\n");
        for memory in relevant {
            text.push_str(&format!(
                "- [{}] {}（来源：{}，更新：{}）\n",
                if memory.level=="project" { "项目" } else { "用户" },
                memory.content,
                if memory.source.trim().is_empty() { "本地记忆" } else { memory.source.trim() },
                crate::knowledge_store::format_ms(memory.updated_at_ms)
            ));
        }
        text.push_str("</yanban-memories>\n");
        Ok(text)
    }

    /// Remove exact and near-duplicate local memories, keeping the oldest row.
    /// Used by the daily knowledge organiser; only index/row data is changed.
    pub fn dedupe_memories(&self) -> Result<usize, String> {
        let memories = self.list_memories()?;
        let mut removed = 0usize;
        let mut kept: Vec<MemoryRecord> = Vec::new();
        for memory in memories.into_iter().rev() {
            let duplicate = kept.iter().any(|existing| {
                let same_level = existing.level == memory.level && existing.project_id == memory.project_id;
                same_level && crate::knowledge_store::text_similarity(&existing.content, &memory.content) >= 0.92
            });
            if duplicate {
                self.delete_memory(memory.id)?;
                removed += 1;
            } else {
                kept.push(memory);
            }
        }
        Ok(removed)
    }

    fn latest_tidy_at(&self) -> Result<Option<u64>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection
            .query_row("SELECT at_ms FROM memory_tidy_reports WHERE status='ok' ORDER BY at_ms DESC,id DESC LIMIT 1", [], |row| row.get::<_, i64>(0))
            .optional()
            .map(|value| value.map(|value| value as u64))
            .map_err(|_| "读取最近整理时间失败".to_string())
    }

    /// B19 manual/nightly tidy: merges exact and near-duplicate local memories
    /// without deleting unrelated memories. The report is written even when the
    /// result is empty so the memory page can always show the last tidy time.
    pub fn tidy_memories(&self) -> Result<MemoryTidyReport, String> {
        let before = self.list_memories()?;
        let latest = self.latest_tidy_at()?.unwrap_or(0);
        let added = before.iter().filter(|memory| memory.updated_at_ms > latest).count();
        let mut kept: Vec<MemoryRecord> = Vec::new();
        let mut exact_removed = 0usize;
        let mut merged = 0usize;
        for memory in before.iter().rev() {
            let normalized = memory.content.trim().to_lowercase();
            let exact = kept.iter().any(|existing| {
                existing.level == memory.level
                    && existing.project_id == memory.project_id
                    && existing.content.trim().to_lowercase() == normalized
            });
            if exact {
                self.delete_memory(memory.id)?;
                exact_removed += 1;
                continue;
            }
            let near = kept.iter().any(|existing| {
                existing.level == memory.level
                    && existing.project_id == memory.project_id
                    && crate::knowledge_store::text_similarity(&existing.content, &memory.content) >= 0.92
            });
            if near {
                self.delete_memory(memory.id)?;
                merged += 1;
                continue;
            }
            kept.push(memory.clone());
        }
        let after_count = self.list_memories()?.len();
        let date = chrono::Local::now().format("%Y-%m-%d").to_string();
        let at_ms = now_ms();
        let summary = format!(
            "整理完成：新增/更新 {added} 条，合并 {merged} 条，移除重复 {exact_removed} 条，当前共 {after_count} 条。整理不删除原始记忆以外的内容。"
        );
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "INSERT INTO memory_tidy_reports(date,at_ms,summary,added,merged,removed,status,reason) VALUES(?1,?2,?3,?4,?5,?6,'ok','')",
            params![date, at_ms as i64, summary, added as i64, merged as i64, exact_removed as i64],
        ).map_err(|_| "保存整理报告失败")?;
        let id = connection.last_insert_rowid();
        Ok(MemoryTidyReport { id, date, at_ms, summary, added, merged, removed: exact_removed, status: "ok".into(), reason: String::new() })
    }

    /// Record a failed tidy attempt so the next nightly run retries and the UI
    /// can explain why the last report is missing. Original memories are never
    /// touched by a failure path.
    pub fn record_memory_tidy_failure(&self, reason: &str) -> Result<MemoryTidyReport, String> {
        let date = chrono::Local::now().format("%Y-%m-%d").to_string();
        let at_ms = now_ms();
        let summary = format!("整理失败：{reason}。原记忆未删除，将在次日重试。");
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute(
            "INSERT INTO memory_tidy_reports(date,at_ms,summary,added,merged,removed,status,reason) VALUES(?1,?2,?3,0,0,0,'failed',?4)",
            params![date, at_ms as i64, summary, reason],
        ).map_err(|_| "保存整理失败报告失败")?;
        let id = connection.last_insert_rowid();
        Ok(MemoryTidyReport { id, date, at_ms, summary, added: 0, merged: 0, removed: 0, status: "failed".into(), reason: reason.into() })
    }

    pub fn memory_tidy_reports(&self, limit: usize) -> Result<Vec<MemoryTidyReport>, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        let mut statement = connection.prepare(
            "SELECT id,date,at_ms,summary,added,merged,removed,status,reason FROM memory_tidy_reports ORDER BY at_ms DESC,id DESC LIMIT ?1"
        ).map_err(|_| "读取整理报告失败")?;
        let rows = statement.query_map(params![limit.clamp(1, 100) as i64], |row| Ok(MemoryTidyReport {
            id: row.get(0)?,
            date: row.get(1)?,
            at_ms: row.get::<_, i64>(2)? as u64,
            summary: row.get(3)?,
            added: row.get::<_, i64>(4)? as usize,
            merged: row.get::<_, i64>(5)? as usize,
            removed: row.get::<_, i64>(6)? as usize,
            status: row.get(7)?,
            reason: row.get(8)?,
        })).map_err(|_| "读取整理报告失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取整理报告失败".to_string())
    }

    pub fn latest_memory_tidy_report(&self) -> Result<Option<MemoryTidyReport>, String> {
        Ok(self.memory_tidy_reports(1)?.into_iter().next())
    }

    pub fn clear_projects_except_default(&self) -> Result<usize, String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        Ok(connection.execute("DELETE FROM projects WHERE id<>'default-project'", []).map_err(|_| "清空项目失败")?)
    }

    /// Flush the WAL so the exported `yanban.db` contains every committed row.
    pub fn checkpoint(&self) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "本地数据锁不可用")?;
        connection.execute_batch("PRAGMA wal_checkpoint(TRUNCATE);").map_err(|_| "SQLite 检查点失败")?;
        Ok(())
    }

    /// Memories injected into task system prompts. Local switch off means the
    /// caller never invokes this method.
    pub fn prompt_context(&self, project_id: Option<&str>) -> Result<String, String> {
        let memories = self.list_memories()?;
        let mut relevant: Vec<&MemoryRecord> = memories.iter().filter(|memory| match memory.level.as_str() {
            "user" => true,
            "project" => project_id.is_some_and(|id| !id.is_empty() && memory.project_id == id),
            _ => false,
        }).collect();
        relevant.truncate(80);
        if relevant.is_empty() { return Ok(String::new()); }
        let mut text = String::from("\n<yanban-memories>\n以下是从本地记忆库检索到的长期记忆；仅在相关时使用并注明来源，不得编造未列出的内容：\n");
        for memory in relevant {
            text.push_str(&format!(
                "- [{}] {}（来源：{}，更新：{}）\n",
                if memory.level=="project" { "项目" } else { "用户" },
                memory.content,
                if memory.source.trim().is_empty() { "本地记忆" } else { memory.source.trim() },
                crate::knowledge_store::format_ms(memory.updated_at_ms)
            ));
        }
        text.push_str("</yanban-memories>\n");
        Ok(text)
    }
}

pub fn export_data_zip(data_dir: &Path) -> Result<PathBuf, String> {
    let exports = data_dir.join("exports");
    fs::create_dir_all(&exports).map_err(|_| "无法创建导出目录")?;
    let stamp = now_ms();
    let destination = exports.join(format!("yanban-export-{stamp}.zip"));
    let file = fs::File::create(&destination).map_err(|_| "无法创建导出文件")?;
    let mut zip = zip::ZipWriter::new(file);
    let options = zip::write::SimpleFileOptions::default().compression_method(zip::CompressionMethod::Deflated);
    zip.start_file("manifest.json", options).map_err(|_| "写导出清单失败")?;
    let manifest = serde_json::json!({
        "app": "研伴", "version": crate::VERSION, "exported_at_ms": stamp,
        "contains": ["SQLite yanban.db", "settings", "conversations", "attachments"]
    });
    zip.write_all(serde_json::to_string_pretty(&manifest).map_err(|_| "导出清单序列化失败")?.as_bytes()).map_err(|_| "写导出清单失败")?;
    let mut total: u64 = 0;
    add_directory_to_zip(&mut zip, data_dir, data_dir, &exports, &mut total, options)?;
    zip.finish().map_err(|_| "完成导出文件失败")?;
    Ok(destination)
}

fn add_directory_to_zip(zip: &mut zip::ZipWriter<fs::File>, root: &Path, directory: &Path, skip: &Path, total: &mut u64, options: zip::write::SimpleFileOptions) -> Result<(), String> {
    let mut entries = fs::read_dir(directory).map_err(|_| "读取导出目录失败")?.filter_map(Result::ok).collect::<Vec<_>>();
    entries.sort_by_key(|entry| entry.file_name());
    for entry in entries {
        let path = entry.path();
        if path == skip { continue; }
        let Ok(metadata) = entry.metadata() else { continue; };
        let relative = path.strip_prefix(root).map_err(|_| "导出路径无效")?.to_string_lossy().replace('\\', "/");
        if metadata.is_dir() {
            if relative == "updates-v1" || relative == "catalog-cache-v1" || relative == "pairing-v1" || relative == "muse-v1" { continue; }
            add_directory_to_zip(zip, root, &path, skip, total, options)?;
        } else if metadata.is_file() {
            let name = entry.file_name().to_string_lossy().to_string();
            if name.ends_with("-wal") || name.ends_with("-shm") || name.ends_with(".tmp") { continue; }
            // Credential material never leaves the machine inside a data export.
            if name == "token" || name.ends_with(".key") || name.ends_with(".vault") { continue; }
            if metadata.len() > 256 * 1024 * 1024 { continue; }
            *total = total.saturating_add(metadata.len());
            if *total > 1024 * 1024 * 1024 { return Err("导出数据超过 1GiB，已中止".into()); }
            zip.start_file(relative, options).map_err(|_| "写导出条目失败")?;
            let bytes = fs::read(&path).map_err(|_| "读取导出文件失败")?;
            zip.write_all(&bytes).map_err(|_| "写导出文件失败")?;
        }
    }
    Ok(())
}

#[derive(Debug, Clone, Serialize)]
pub struct ClearLog {
    pub path: String,
    pub removed_tasks: usize,
    pub removed_memories: usize,
    pub removed_projects: usize,
    pub at_ms: u64,
}

pub fn append_clear_log(data_dir: &Path, entry: &ClearLog) -> Result<(), String> {
    let logs = data_dir.join("logs");
    fs::create_dir_all(&logs).map_err(|_| "无法创建日志目录")?;
    let path = logs.join("data-clear.log");
    let line = format!("{} tasks={} memories={} projects={}\n", entry.at_ms, entry.removed_tasks, entry.removed_memories, entry.removed_projects);
    let mut file = fs::OpenOptions::new().create(true).append(true).open(&path).map_err(|_| "无法写入清理日志")?;
    file.write_all(line.as_bytes()).map_err(|_| "无法写入清理日志")?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_file(name: &str) -> PathBuf {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_nanos();
        std::env::temp_dir().join(format!("yanban-task6-{name}-{stamp}.db"))
    }

    #[test]
    fn memories_import_edit_delete_and_prompt_context_are_real() {
        let path = temp_file("mem");
        let store = Task6Store::open(path.clone()).unwrap();
        let saved = store.import_memories(&["称呼用户为主人".into(), "项目用蓝色主题".into()], "manual").unwrap();
        assert_eq!(saved.len(), 2);
        assert_eq!(store.list_memories().unwrap().len(), 2);
        let updated = store.update_memory(saved[0].id, "称呼用户为老板").unwrap();
        assert_eq!(updated.content, "称呼用户为老板");
        store.delete_memory(saved[1].id).unwrap();
        let context = store.prompt_context(None).unwrap();
        assert!(context.contains("称呼用户为老板"));
        assert_eq!(store.list_memories().unwrap().len(), 1);
        drop(store);
        let reopened = Task6Store::open(path.clone()).unwrap();
        assert_eq!(reopened.list_memories().unwrap().len(), 1);
        let _ = fs::remove_file(path);
    }

    #[test]
    fn cloud_merge_keeps_conflicting_copies_pending_and_resolves_explicitly() {
        let path = temp_file("conflict");
        let store = Task6Store::open(path.clone()).unwrap();
        let local = store.add_memory("本地版本", "manual", "user", "").unwrap();
        assert!(!local.sync_id.is_empty());
        let remote = crate::memory_sync::RemoteMemoryItem {
            sync_id: local.sync_id.clone(), content: "云端版本".into(), source: "cloud".into(),
            level: "user".into(), project_id: String::new(), updated_at_ms: local.updated_at_ms + 1,
            deleted: false, revision: 1,
        };
        let report = store.merge_remote_memories(vec![remote], "acct-hash").unwrap();
        assert_eq!(report.conflicts, 1);
        let pending = store.list_memories_visible(true, Some("acct-hash")).unwrap();
        assert_eq!(pending.len(), 2);
        assert!(pending.iter().all(|row| row.pending));
        let keep = pending.iter().find(|row| row.content == "本地版本").unwrap();
        store.resolve_memory_conflict(keep.id).unwrap();
        let resolved = store.list_memories_visible(true, Some("acct-hash")).unwrap();
        assert_eq!(resolved.len(), 1);
        assert_eq!(resolved[0].content, "本地版本");
        assert!(!resolved[0].pending);
        assert_eq!(store.pending_conflict_count(Some("acct-hash")).unwrap(), 0);
        drop(store);
        let _ = fs::remove_file(path);
    }

    #[test]
    fn cloud_rows_are_hidden_when_logged_out_and_for_other_accounts() {
        let path = temp_file("visibility");
        let store = Task6Store::open(path.clone()).unwrap();
        store.add_memory("本机记忆", "manual", "user", "").unwrap();
        let remote = crate::memory_sync::RemoteMemoryItem {
            sync_id: "cloud-sync-1".into(), content: "账号A云端记忆".into(), source: "cloud".into(),
            level: "user".into(), project_id: String::new(), updated_at_ms: 10, deleted: false, revision: 1,
        };
        store.merge_remote_memories(vec![remote], "account-a").unwrap();
        let logged_out = store.list_memories_visible(false, None).unwrap();
        assert!(logged_out.iter().all(|row| row.content == "本机记忆"));
        let account_b = store.list_memories_visible(true, Some("account-b")).unwrap();
        assert!(!account_b.iter().any(|row| row.content.contains("账号A")));
        let account_a = store.list_memories_visible(true, Some("account-a")).unwrap();
        assert!(account_a.iter().any(|row| row.content.contains("账号A")));
        drop(store);
        let _ = fs::remove_file(path);
    }

    #[test]
    fn project_mirror_roundtrips_and_export_zip_contains_database() {
        let dir = std::env::temp_dir().join(format!("yanban-task6-export-{}", SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_nanos()));
        fs::create_dir_all(&dir).unwrap();
        fs::create_dir_all(dir.join("settings-v1")).unwrap();
        fs::write(dir.join("settings-v1").join("settings-v1.json"), br#"{"schema_version":1}"#).unwrap();
        let store = Task6Store::open(dir.join("yanban.db")).unwrap();
        let project = ProjectRecord { id: "project-1".into(), name: "研伴".into(), description: "d".into(), instructions: "回答只用一句话".into(), created_at_ms: 1, updated_at_ms: 2 };
        store.upsert_project(&project).unwrap();
        assert_eq!(store.list_projects().unwrap(), vec![project]);
        let zip_path = export_data_zip(&dir).unwrap();
        let bytes = fs::read(&zip_path).unwrap();
        let mut archive = zip::ZipArchive::new(std::io::Cursor::new(bytes)).unwrap();
        assert!(archive.by_name("yanban.db").is_ok());
        assert!(archive.by_name("settings-v1/settings-v1.json").is_ok());
        let _ = fs::remove_dir_all(dir);
    }
}
