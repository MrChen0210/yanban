//! 任务21：可靠性 / 记忆准头 / 速度 / token 明细。
//! 断点续跑逐步落盘、通道断开自动切备用、子任务单独重试、改文件快照回滚、
//! 心跳看门狗；记忆三层（事实/偏好/临时）带来源时间、冲突待确认、召回可见
//! 可删改、定期去重；列表本地缓存；token 明细细到每任务每子模型。
//! 成本费用/预算提醒/按成本派模型已取消，本模块不做。
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::path::{Path, PathBuf};
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as u64
}
fn sha256_hex(bytes: &[u8]) -> String {
    let mut h = Sha256::new(); h.update(bytes);
    h.finalize().iter().map(|b| format!("{b:02x}")).collect()
}
fn atomic_write(path: &Path, bytes: &[u8]) -> Result<(), String> {
    if let Some(p) = path.parent() { std::fs::create_dir_all(p).map_err(|e| format!("创建目录失败：{e}"))?; }
    let tmp = path.with_extension(format!("tmp-{}", std::process::id()));
    std::fs::write(&tmp, bytes).map_err(|e| format!("写入失败：{e}"))?;
    std::fs::rename(&tmp, path).map_err(|e| format!("落盘失败：{e}"))
}

// ---------- 断点续跑：逐步落盘 ----------
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct Checkpoint {
    pub task_key: String,
    pub title: String,
    pub step_index: u64,
    pub step_name: String,
    pub state_json: String,
    pub status: String, // running | done | failed | interrupted
    pub updated_at_ms: u64,
}

// ---------- 子任务单独重试 ----------
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct SubtaskState {
    pub run_key: String,
    pub subtask_key: String,
    pub status: String, // pending | running | done | failed
    pub attempts: u64,
    pub last_error: String,
    pub result: String,
    pub updated_at_ms: u64,
}

// ---------- 心跳看门狗 ----------
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct Heartbeat {
    pub key: String,
    pub label: String,
    pub last_beat_ms: u64,
    pub deadline_ms: u64,
    pub status: String, // alive | stalled | done
    pub restart_count: u64,
    pub note: String,
}

// ---------- 文件快照回滚 ----------
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct FileSnapshot {
    pub id: i64,
    pub path: String,
    pub backup_path: String,
    pub sha256: String,
    pub bytes: u64,
    pub existed: bool,
    pub label: String,
    pub created_at_ms: u64,
    pub restored_at_ms: u64,
}

/// 改文件前自动快照：原文件不存在也记录（回滚即删除新建文件）。
pub fn snapshot_file(store: &Task21Store, path: &Path, label: &str) -> Result<FileSnapshot, String> {
    let existed = path.is_file();
    let bytes = if existed { std::fs::read(path).map_err(|e| format!("读取待快照文件失败：{e}"))? } else { Vec::new() };
    let hash = sha256_hex(&bytes);
    let backup = store.snapshot_dir.join(format!("{}-{}.bak", now_ms(), &hash[..16]));
    if existed { atomic_write(&backup, &bytes)?; }
    store.insert_snapshot(path, &backup, &hash, bytes.len() as u64, existed, label)
}
pub fn rollback_snapshot(store: &Task21Store, id: i64) -> Result<FileSnapshot, String> {
    let snap = store.snapshot(id)?;
    let target = PathBuf::from(&snap.path);
    if snap.existed {
        let bytes = std::fs::read(&snap.backup_path).map_err(|e| format!("快照备份不可读：{e}"))?;
        if sha256_hex(&bytes) != snap.sha256 { return Err("快照校验失败，拒绝回滚".into()); }
        atomic_write(&target, &bytes)?;
    } else if target.exists() {
        std::fs::remove_file(&target).map_err(|e| format!("回滚删除新建文件失败：{e}"))?;
    }
    store.mark_restored(id)
}

// ---------- 通道断开自动切备用 ----------
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct ChannelCandidate { pub channel_id: String, pub model: String }
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct FallbackOutcome {
    pub used_channel: String,
    pub used_model: String,
    pub switched: bool,
    pub attempts: Vec<String>,
    pub notice: String,
}
/// 依次尝试候选通道；首选失败自动切备用并生成提示。全部失败返回汇总错误。
pub fn run_with_fallback<T, F: FnMut(&ChannelCandidate) -> Result<T, String>>(
    candidates: &[ChannelCandidate], mut call: F,
) -> Result<(T, FallbackOutcome), String> {
    if candidates.is_empty() { return Err("没有可用的模型通道".into()); }
    let mut attempts = Vec::new();
    let mut last_err = String::new();
    for (i, c) in candidates.iter().enumerate() {
        match call(c) {
            Ok(v) => {
                let switched = i > 0;
                let notice = if switched {
                    format!("主通道 {} / {} 不可用，已自动切换备用通道 {} / {}", candidates[0].channel_id, candidates[0].model, c.channel_id, c.model)
                } else { String::new() };
                return Ok((v, FallbackOutcome { used_channel: c.channel_id.clone(), used_model: c.model.clone(), switched, attempts, notice }));
            }
            Err(e) => { attempts.push(format!("{} / {}：{}", c.channel_id, c.model, e)); last_err = e; }
        }
    }
    Err(format!("全部通道不可用（{} 个）：{}", candidates.len(), last_err))
}

// ---------- 记忆三层 ----------
pub const LAYER_FACT: &str = "fact";
pub const LAYER_PREFERENCE: &str = "preference";
pub const LAYER_TEMP: &str = "temp";
pub fn layer_label(layer: &str) -> &'static str {
    match layer { LAYER_PREFERENCE => "偏好", LAYER_TEMP => "临时上下文", _ => "事实" }
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct LayeredMemory {
    pub id: i64,
    pub content: String,
    pub source: String,
    pub level: String,
    pub layer: String,
    pub layer_label: String,
    pub memory_key: String,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
    pub expires_at_ms: u64,
    pub pending: bool,
    pub conflict_group: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RecallHit { pub memory: LayeredMemory, pub score: f64, pub reason: String }

// ---------- token 明细（每任务 / 每子模型） ----------
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UsageDetailEvent {
    pub channel_id: String,
    pub model: String,
    pub task_key: String,
    pub subtask_key: String,
    pub agent_label: String,
    pub input_tokens: Option<u64>,
    pub output_tokens: Option<u64>,
    pub cache_read_tokens: Option<u64>,
    pub cache_write_tokens: Option<u64>,
    pub reasoning_tokens: Option<u64>,
    pub first_token_ms: Option<u64>,
    pub duration_ms: u64,
    pub success: bool,
    pub at_ms: u64,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UsageDetailRow {
    pub key: String,
    pub channel_id: String,
    pub model: String,
    pub task_key: String,
    pub subtask_key: String,
    pub agent_label: String,
    pub requests: u64,
    pub failed: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub cache_read_tokens: u64,
    pub cache_write_tokens: u64,
    pub reasoning_tokens: u64,
    pub total_tokens: u64,
    pub reported_requests: u64,
    pub avg_first_token_ms: Option<u64>,
    pub last_at_ms: u64,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UsageDetail {
    pub range: String,
    pub requests: u64,
    pub total_tokens: u64,
    /// None=来源未报告缓存；Some(0)=明确报告零命中，两者不能混
    pub cache_read_tokens: Option<u64>,
    pub cache_write_tokens: u64,
    pub reasoning_tokens: u64,
    pub by_model: Vec<UsageDetailRow>,
    pub by_task: Vec<UsageDetailRow>,
    pub by_subtask: Vec<UsageDetailRow>,
    pub source: String,
}

// ---------- 列表本地缓存（专家/技能/连接器） ----------
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ListCacheMeta {
    pub name: String,
    pub count: usize,
    pub sha256: String,
    pub cached_at_ms: u64,
    pub age_ms: u64,
    pub stale: bool,
}
pub const LIST_CACHE_TTL_MS: u64 = 10 * 60 * 1000;

pub struct Task21Store {
    db_path: PathBuf,
    pub snapshot_dir: PathBuf,
    cache_dir: PathBuf,
    lock: Mutex<()>,
}

impl Task21Store {
    pub fn open(data_dir: &Path) -> Result<Self, String> {
        std::fs::create_dir_all(data_dir).map_err(|e| format!("创建数据目录失败：{e}"))?;
        let store = Self {
            db_path: data_dir.join("yanban.db"),
            snapshot_dir: data_dir.join("file-snapshots"),
            cache_dir: data_dir.join("list-cache"),
            lock: Mutex::new(()),
        };
        std::fs::create_dir_all(&store.snapshot_dir).ok();
        std::fs::create_dir_all(&store.cache_dir).ok();
        let conn = store.conn()?;
        conn.execute_batch(
            "CREATE TABLE IF NOT EXISTS task_checkpoints(
                task_key TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '',
                step_index INTEGER NOT NULL DEFAULT 0, step_name TEXT NOT NULL DEFAULT '',
                state_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'running',
                updated_at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE TABLE IF NOT EXISTS subtask_states(
                run_key TEXT NOT NULL, subtask_key TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0,
                last_error TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '',
                updated_at_ms INTEGER NOT NULL DEFAULT 0,
                PRIMARY KEY(run_key, subtask_key));
             CREATE TABLE IF NOT EXISTS heartbeats(
                key TEXT PRIMARY KEY, label TEXT NOT NULL DEFAULT '',
                last_beat_ms INTEGER NOT NULL DEFAULT 0, deadline_ms INTEGER NOT NULL DEFAULT 60000,
                status TEXT NOT NULL DEFAULT 'alive', restart_count INTEGER NOT NULL DEFAULT 0,
                note TEXT NOT NULL DEFAULT '');
             CREATE TABLE IF NOT EXISTS file_snapshots(
                id INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL,
                backup_path TEXT NOT NULL DEFAULT '', sha256 TEXT NOT NULL DEFAULT '',
                bytes INTEGER NOT NULL DEFAULT 0, existed INTEGER NOT NULL DEFAULT 1,
                label TEXT NOT NULL DEFAULT '', created_at_ms INTEGER NOT NULL DEFAULT 0,
                restored_at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE TABLE IF NOT EXISTS channel_switch_events(
                id INTEGER PRIMARY KEY AUTOINCREMENT, from_channel TEXT NOT NULL DEFAULT '',
                to_channel TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
                reason TEXT NOT NULL DEFAULT '', at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE TABLE IF NOT EXISTS memory_recall_log(
                id INTEGER PRIMARY KEY AUTOINCREMENT, conversation_key TEXT NOT NULL DEFAULT '',
                query TEXT NOT NULL DEFAULT '', memory_ids TEXT NOT NULL DEFAULT '[]',
                at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE TABLE IF NOT EXISTS usage_detail_events(
                id INTEGER PRIMARY KEY AUTOINCREMENT, channel_id TEXT NOT NULL DEFAULT '',
                model TEXT NOT NULL DEFAULT '', task_key TEXT NOT NULL DEFAULT '',
                subtask_key TEXT NOT NULL DEFAULT '', agent_label TEXT NOT NULL DEFAULT '',
                input_tokens INTEGER, output_tokens INTEGER,
                cache_read_tokens INTEGER, cache_write_tokens INTEGER, reasoning_tokens INTEGER,
                first_token_ms INTEGER, duration_ms INTEGER NOT NULL DEFAULT 0,
                success INTEGER NOT NULL DEFAULT 1, at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE INDEX IF NOT EXISTS usage_detail_at ON usage_detail_events(at_ms);
             CREATE TABLE IF NOT EXISTS memories(
                id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL,
                source TEXT NOT NULL DEFAULT 'manual', level TEXT NOT NULL DEFAULT 'user',
                project_id TEXT NOT NULL DEFAULT '', updated_at_ms INTEGER NOT NULL DEFAULT 0);
             CREATE TABLE IF NOT EXISTS task21_meta(
                key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');",
        ).map_err(|e| format!("初始化任务21表失败：{e}"))?;
        // 记忆三层增量列（旧库兼容）
        let mut cols = std::collections::BTreeSet::new();
        {
            let mut st = conn.prepare("PRAGMA table_info(memories)").map_err(|e| e.to_string())?;
            let rows = st.query_map([], |r| r.get::<_, String>(1)).map_err(|e| e.to_string())?;
            for r in rows.flatten() { cols.insert(r); }
        }
        for (name, ddl) in [
            ("layer", "ALTER TABLE memories ADD COLUMN layer TEXT NOT NULL DEFAULT 'fact'"),
            ("memory_key", "ALTER TABLE memories ADD COLUMN memory_key TEXT NOT NULL DEFAULT ''"),
            ("created_at_ms", "ALTER TABLE memories ADD COLUMN created_at_ms INTEGER NOT NULL DEFAULT 0"),
            ("expires_at_ms", "ALTER TABLE memories ADD COLUMN expires_at_ms INTEGER NOT NULL DEFAULT 0"),
            ("pending", "ALTER TABLE memories ADD COLUMN pending INTEGER NOT NULL DEFAULT 0"),
            ("conflict_group", "ALTER TABLE memories ADD COLUMN conflict_group TEXT NOT NULL DEFAULT ''"),
            ("deleted", "ALTER TABLE memories ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0"),
        ] {
            if !cols.contains(name) { conn.execute(ddl, []).map_err(|e| format!("升级记忆表失败：{e}"))?; }
        }
        conn.execute("UPDATE memories SET created_at_ms=updated_at_ms WHERE created_at_ms=0", []).ok();
        Ok(store)
    }
    fn conn(&self) -> Result<Connection, String> {
        let c = Connection::open(&self.db_path).map_err(|e| format!("打开数据库失败：{e}"))?;
        c.execute_batch("PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;").ok();
        Ok(c)
    }

    // ----- 断点续跑 -----
    pub fn checkpoint_save(&self, cp: &Checkpoint) -> Result<Checkpoint, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let mut cp = cp.clone(); cp.updated_at_ms = now_ms();
        self.conn()?.execute(
            "INSERT INTO task_checkpoints(task_key,title,step_index,step_name,state_json,status,updated_at_ms)
             VALUES(?1,?2,?3,?4,?5,?6,?7) ON CONFLICT(task_key) DO UPDATE SET
             title=excluded.title,step_index=excluded.step_index,step_name=excluded.step_name,
             state_json=excluded.state_json,status=excluded.status,updated_at_ms=excluded.updated_at_ms",
            params![cp.task_key, cp.title, cp.step_index as i64, cp.step_name, cp.state_json, cp.status, cp.updated_at_ms as i64],
        ).map_err(|e| format!("保存断点失败：{e}"))?;
        Ok(cp)
    }
    pub fn checkpoint_get(&self, task_key: &str) -> Result<Option<Checkpoint>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.query_row(
            "SELECT task_key,title,step_index,step_name,state_json,status,updated_at_ms FROM task_checkpoints WHERE task_key=?1",
            params![task_key],
            |r| Ok(Checkpoint { task_key: r.get(0)?, title: r.get(1)?, step_index: r.get::<_, i64>(2)? as u64,
                step_name: r.get(3)?, state_json: r.get(4)?, status: r.get(5)?, updated_at_ms: r.get::<_, i64>(6)? as u64 }),
        ).optional().map_err(|e| e.to_string())
    }
    /// 启动时把仍标 running 的断点标为 interrupted 并列出，供续跑。
    pub fn checkpoints_interrupted(&self) -> Result<Vec<Checkpoint>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        conn.execute("UPDATE task_checkpoints SET status='interrupted' WHERE status='running'", []).map_err(|e| e.to_string())?;
        let mut st = conn.prepare("SELECT task_key,title,step_index,step_name,state_json,status,updated_at_ms FROM task_checkpoints WHERE status='interrupted' ORDER BY updated_at_ms DESC").map_err(|e| e.to_string())?;
        let rows = st.query_map([], |r| Ok(Checkpoint { task_key: r.get(0)?, title: r.get(1)?, step_index: r.get::<_, i64>(2)? as u64,
            step_name: r.get(3)?, state_json: r.get(4)?, status: r.get(5)?, updated_at_ms: r.get::<_, i64>(6)? as u64 })).map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    pub fn checkpoint_done(&self, task_key: &str) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.execute("UPDATE task_checkpoints SET status='done',updated_at_ms=?2 WHERE task_key=?1",
            params![task_key, now_ms() as i64]).map_err(|e| e.to_string())?;
        Ok(())
    }

    // ----- 子任务单独重试 -----
    pub fn subtask_set(&self, s: &SubtaskState) -> Result<SubtaskState, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let mut s = s.clone(); s.updated_at_ms = now_ms();
        self.conn()?.execute(
            "INSERT INTO subtask_states(run_key,subtask_key,status,attempts,last_error,result,updated_at_ms)
             VALUES(?1,?2,?3,?4,?5,?6,?7) ON CONFLICT(run_key,subtask_key) DO UPDATE SET
             status=excluded.status,attempts=excluded.attempts,last_error=excluded.last_error,
             result=excluded.result,updated_at_ms=excluded.updated_at_ms",
            params![s.run_key, s.subtask_key, s.status, s.attempts as i64, s.last_error, s.result, s.updated_at_ms as i64],
        ).map_err(|e| e.to_string())?;
        Ok(s)
    }
    pub fn subtasks(&self, run_key: &str) -> Result<Vec<SubtaskState>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare("SELECT run_key,subtask_key,status,attempts,last_error,result,updated_at_ms FROM subtask_states WHERE run_key=?1 ORDER BY subtask_key").map_err(|e| e.to_string())?;
        let rows = st.query_map(params![run_key], |r| Ok(SubtaskState { run_key: r.get(0)?, subtask_key: r.get(1)?,
            status: r.get(2)?, attempts: r.get::<_, i64>(3)? as u64, last_error: r.get(4)?, result: r.get(5)?,
            updated_at_ms: r.get::<_, i64>(6)? as u64 })).map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    /// 只重试失败的那一个子任务：其余子任务状态/结果原样保留。
    pub fn subtask_retry<F: FnMut(u64) -> Result<String, String>>(
        &self, run_key: &str, subtask_key: &str, mut run: F,
    ) -> Result<SubtaskState, String> {
        let all = self.subtasks(run_key)?;
        let cur = all.iter().find(|s| s.subtask_key == subtask_key).cloned()
            .ok_or_else(|| format!("找不到子任务 {subtask_key}"))?;
        if cur.status != "failed" { return Err(format!("只有失败的子任务可以单独重试（当前：{}）", cur.status)); }
        let attempt = cur.attempts + 1;
        self.subtask_set(&SubtaskState { status: "running".into(), attempts: attempt, ..cur.clone() })?;
        match run(attempt) {
            Ok(result) => self.subtask_set(&SubtaskState { status: "done".into(), attempts: attempt, last_error: String::new(), result, ..cur }),
            Err(e) => self.subtask_set(&SubtaskState { status: "failed".into(), attempts: attempt, last_error: e, ..cur }),
        }
    }

    // ----- 心跳看门狗 -----
    pub fn heartbeat_beat(&self, key: &str, label: &str, deadline_ms: u64) -> Result<Heartbeat, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        conn.execute(
            "INSERT INTO heartbeats(key,label,last_beat_ms,deadline_ms,status,note) VALUES(?1,?2,?3,?4,'alive','')
             ON CONFLICT(key) DO UPDATE SET label=excluded.label,last_beat_ms=excluded.last_beat_ms,
             deadline_ms=excluded.deadline_ms,status='alive',note=''",
            params![key, label, now_ms() as i64, deadline_ms.max(1000) as i64],
        ).map_err(|e| e.to_string())?;
        drop(conn); drop(_g);
        self.heartbeat_get(key)?.ok_or_else(|| "心跳记录丢失".into())
    }
    pub fn heartbeat_get(&self, key: &str) -> Result<Option<Heartbeat>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.query_row("SELECT key,label,last_beat_ms,deadline_ms,status,restart_count,note FROM heartbeats WHERE key=?1",
            params![key], |r| Ok(Heartbeat { key: r.get(0)?, label: r.get(1)?, last_beat_ms: r.get::<_, i64>(2)? as u64,
                deadline_ms: r.get::<_, i64>(3)? as u64, status: r.get(4)?, restart_count: r.get::<_, i64>(5)? as u64, note: r.get(6)? }))
            .optional().map_err(|e| e.to_string())
    }
    pub fn heartbeats(&self) -> Result<Vec<Heartbeat>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare("SELECT key,label,last_beat_ms,deadline_ms,status,restart_count,note FROM heartbeats ORDER BY key").map_err(|e| e.to_string())?;
        let rows = st.query_map([], |r| Ok(Heartbeat { key: r.get(0)?, label: r.get(1)?, last_beat_ms: r.get::<_, i64>(2)? as u64,
            deadline_ms: r.get::<_, i64>(3)? as u64, status: r.get(4)?, restart_count: r.get::<_, i64>(5)? as u64, note: r.get(6)? })).map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    /// 看门狗巡检：超期未心跳标 stalled、restart_count+1、写明卡点；返回本轮触发列表。
    pub fn watchdog_check(&self, now: u64) -> Result<Vec<Heartbeat>, String> {
        let mut triggered = Vec::new();
        for hb in self.heartbeats()? {
            if hb.status == "alive" && now.saturating_sub(hb.last_beat_ms) > hb.deadline_ms {
                let note = format!("{} 已 {}ms 无心跳（期限 {}ms），判定卡死并请求拉起；卡点：最后心跳后无进展上报",
                    hb.label, now.saturating_sub(hb.last_beat_ms), hb.deadline_ms);
                {
                    let _g = self.lock.lock().map_err(|_| "锁不可用")?;
                    self.conn()?.execute("UPDATE heartbeats SET status='stalled',restart_count=restart_count+1,note=?2 WHERE key=?1",
                        params![hb.key, note]).map_err(|e| e.to_string())?;
                }
                if let Some(h) = self.heartbeat_get(&hb.key)? { triggered.push(h); }
            }
        }
        Ok(triggered)
    }
    pub fn heartbeat_done(&self, key: &str) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.execute("UPDATE heartbeats SET status='done',note='' WHERE key=?1", params![key]).map_err(|e| e.to_string())?;
        Ok(())
    }

    // ----- 文件快照 -----
    fn insert_snapshot(&self, path: &Path, backup: &Path, hash: &str, bytes: u64, existed: bool, label: &str) -> Result<FileSnapshot, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        conn.execute("INSERT INTO file_snapshots(path,backup_path,sha256,bytes,existed,label,created_at_ms) VALUES(?1,?2,?3,?4,?5,?6,?7)",
            params![path.display().to_string(), backup.display().to_string(), hash, bytes as i64, existed as i64, label, now_ms() as i64])
            .map_err(|e| e.to_string())?;
        let id = conn.last_insert_rowid();
        drop(conn); drop(_g);
        self.snapshot(id)
    }
    pub fn snapshot(&self, id: i64) -> Result<FileSnapshot, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.query_row("SELECT id,path,backup_path,sha256,bytes,existed,label,created_at_ms,restored_at_ms FROM file_snapshots WHERE id=?1",
            params![id], snap_row).optional().map_err(|e| e.to_string())?
            .ok_or_else(|| format!("找不到快照 {id}"))
    }
    pub fn snapshots(&self, limit: usize) -> Result<Vec<FileSnapshot>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare("SELECT id,path,backup_path,sha256,bytes,existed,label,created_at_ms,restored_at_ms FROM file_snapshots ORDER BY id DESC LIMIT ?1").map_err(|e| e.to_string())?;
        let rows = st.query_map(params![limit.clamp(1, 200) as i64], snap_row).map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    fn mark_restored(&self, id: i64) -> Result<FileSnapshot, String> {
        {
            let _g = self.lock.lock().map_err(|_| "锁不可用")?;
            self.conn()?.execute("UPDATE file_snapshots SET restored_at_ms=?2 WHERE id=?1", params![id, now_ms() as i64]).map_err(|e| e.to_string())?;
        }
        self.snapshot(id)
    }

    // ----- 通道切换事件 -----
    pub fn record_channel_switch(&self, from: &str, to: &str, model: &str, reason: &str) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.execute("INSERT INTO channel_switch_events(from_channel,to_channel,model,reason,at_ms) VALUES(?1,?2,?3,?4,?5)",
            params![from, to, model, reason, now_ms() as i64]).map_err(|e| e.to_string())?;
        Ok(())
    }
    pub fn channel_switches(&self, limit: usize) -> Result<Vec<serde_json::Value>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare("SELECT from_channel,to_channel,model,reason,at_ms FROM channel_switch_events ORDER BY id DESC LIMIT ?1").map_err(|e| e.to_string())?;
        let rows = st.query_map(params![limit.clamp(1, 100) as i64], |r| Ok(serde_json::json!({
            "from_channel": r.get::<_, String>(0)?, "to_channel": r.get::<_, String>(1)?,
            "model": r.get::<_, String>(2)?, "reason": r.get::<_, String>(3)?, "at_ms": r.get::<_, i64>(4)? })))
            .map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }

    // ----- 记忆三层 -----
    fn memory_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<LayeredMemory> {
        let layer: String = r.get(5)?;
        Ok(LayeredMemory { id: r.get(0)?, content: r.get(1)?, source: r.get(2)?, level: r.get(3)?,
            layer_label: layer_label(&layer).into(), layer, memory_key: r.get(6)?,
            created_at_ms: r.get::<_, i64>(7)? as u64, updated_at_ms: r.get::<_, i64>(8)? as u64,
            expires_at_ms: r.get::<_, i64>(9)? as u64, pending: r.get::<_, i64>(10)? != 0, conflict_group: r.get(11)? })
    }
    const MEM_COLS: &'static str = "id,content,source,level,project_id,layer,memory_key,created_at_ms,updated_at_ms,expires_at_ms,pending,conflict_group";
    /// 写入三层记忆。同 memory_key 内容不同 => 新压旧：新条生效，
    /// 旧条标 pending 待确认（不静默覆盖、不删除），等用户裁决。
    pub fn memory_add_layered(&self, content: &str, source: &str, layer: &str, memory_key: &str, ttl_ms: u64)
        -> Result<LayeredMemory, String> {
        let layer = match layer { LAYER_PREFERENCE | LAYER_TEMP => layer, _ => LAYER_FACT };
        let now = now_ms();
        let expires = if layer == LAYER_TEMP { now + if ttl_ms == 0 { 24 * 3600 * 1000 } else { ttl_ms } } else { 0 };
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut conflict_group = String::new();
        if !memory_key.trim().is_empty() {
            let olds: Vec<(i64, String)> = {
                let mut st = conn.prepare("SELECT id,content FROM memories WHERE memory_key=?1 AND deleted=0 AND pending=0")
                    .map_err(|e| e.to_string())?;
                let rows = st.query_map(params![memory_key], |r| Ok((r.get::<_, i64>(0)?, r.get::<_, String>(1)?)))
                    .map_err(|e| e.to_string())?;
                rows.flatten().collect()
            };
            let differing: Vec<i64> = olds.iter().filter(|(_, c)| c.trim() != content.trim()).map(|(id, _)| *id).collect();
            if !differing.is_empty() {
                conflict_group = format!("mem-{memory_key}-{now}");
                for id in differing {
                    conn.execute("UPDATE memories SET pending=1,conflict_group=?2 WHERE id=?1",
                        params![id, conflict_group]).map_err(|e| e.to_string())?;
                }
            }
        }
        conn.execute(
            "INSERT INTO memories(content,source,level,project_id,updated_at_ms,layer,memory_key,created_at_ms,expires_at_ms,pending,conflict_group,deleted)
             VALUES(?1,?2,'user','',?3,?4,?5,?3,?6,0,?7,0)",
            params![content, source, now as i64, layer, memory_key, expires as i64, conflict_group],
        ).map_err(|e| format!("保存记忆失败：{e}"))?;
        let id = conn.last_insert_rowid();
        drop(conn); drop(_g);
        self.memory_get(id)?.ok_or_else(|| "记忆写入后读不到".into())
    }
    pub fn memory_get(&self, id: i64) -> Result<Option<LayeredMemory>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.query_row(&format!("SELECT {} FROM memories WHERE id=?1", Self::MEM_COLS),
            params![id], Self::memory_row).optional().map_err(|e| e.to_string())
    }
    pub fn memories_layered(&self, layer: Option<&str>) -> Result<Vec<LayeredMemory>, String> {
        self.memory_purge_expired()?;
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let sql = format!("SELECT {} FROM memories WHERE deleted=0 {} ORDER BY pending DESC, updated_at_ms DESC LIMIT 500",
            Self::MEM_COLS, if layer.is_some() { "AND layer=?1" } else { "" });
        let mut st = conn.prepare(&sql).map_err(|e| e.to_string())?;
        let rows: Vec<_> = if let Some(l) = layer {
            st.query_map(params![l], Self::memory_row).map_err(|e| e.to_string())?.collect()
        } else {
            st.query_map([], Self::memory_row).map_err(|e| e.to_string())?.collect()
        };
        rows.into_iter().collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    /// 召回：按查询词重叠打分，只召回生效（非 pending、未过期）记忆，
    /// 并把用了哪几条记入 recall_log，对话里可展开查看。
    pub fn memory_recall(&self, conversation_key: &str, query: &str, limit: usize) -> Result<Vec<RecallHit>, String> {
        let all = self.memories_layered(None)?;
        let terms = tokenize(query);
        let mut hits: Vec<RecallHit> = all.into_iter().filter(|m| !m.pending).filter_map(|m| {
            let mt = tokenize(&m.content);
            if terms.is_empty() || mt.is_empty() { return None; }
            let hit = terms.iter().filter(|t| mt.contains(t)).count();
            if hit == 0 { return None; }
            let score = hit as f64 / terms.len() as f64;
            Some(RecallHit { reason: format!("命中 {hit}/{} 个查询词 · {} · 来源 {}", terms.len(), m.layer_label, m.source), memory: m, score })
        }).collect();
        // 任务24 ECC instinct 机制：召回（SessionStart 注入）前按内容去重，
        // 同一记忆只注入一次；分数非有限值的条目不参与排名。
        hits.retain(|hit| hit.score.is_finite());
        hits.sort_by(|a, b| b.score.partial_cmp(&a.score).unwrap_or(std::cmp::Ordering::Equal)
            .then(b.memory.updated_at_ms.cmp(&a.memory.updated_at_ms)));
        let mut seen_content = std::collections::HashSet::new();
        hits.retain(|hit| seen_content.insert(hit.memory.content.trim().to_string()));
        hits.truncate(limit.clamp(1, 50));
        let ids: Vec<i64> = hits.iter().map(|h| h.memory.id).collect();
        {
            let _g = self.lock.lock().map_err(|_| "锁不可用")?;
            self.conn()?.execute("INSERT INTO memory_recall_log(conversation_key,query,memory_ids,at_ms) VALUES(?1,?2,?3,?4)",
                params![conversation_key, query, serde_json::to_string(&ids).unwrap_or_default(), now_ms() as i64])
                .map_err(|e| e.to_string())?;
        }
        Ok(hits)
    }
    pub fn memory_recall_log(&self, conversation_key: &str, limit: usize) -> Result<Vec<serde_json::Value>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare("SELECT query,memory_ids,at_ms FROM memory_recall_log WHERE conversation_key=?1 ORDER BY id DESC LIMIT ?2").map_err(|e| e.to_string())?;
        let rows = st.query_map(params![conversation_key, limit.clamp(1, 50) as i64], |r| Ok(serde_json::json!({
            "query": r.get::<_, String>(0)?,
            "memory_ids": serde_json::from_str::<serde_json::Value>(&r.get::<_, String>(1)?).unwrap_or_default(),
            "at_ms": r.get::<_, i64>(2)? }))).map_err(|e| e.to_string())?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|e| e.to_string())
    }
    /// 用户删改立即生效（软删 + 更新时间）。
    pub fn memory_update_layered(&self, id: i64, content: &str, layer: &str) -> Result<LayeredMemory, String> {
        let layer = match layer { LAYER_PREFERENCE | LAYER_TEMP => layer, _ => LAYER_FACT };
        {
            let _g = self.lock.lock().map_err(|_| "锁不可用")?;
            let n = self.conn()?.execute("UPDATE memories SET content=?2,layer=?3,updated_at_ms=?4 WHERE id=?1 AND deleted=0",
                params![id, content, layer, now_ms() as i64]).map_err(|e| e.to_string())?;
            if n == 0 { return Err("记忆不存在".into()); }
        }
        self.memory_get(id)?.ok_or_else(|| "记忆不存在".into())
    }
    pub fn memory_delete_layered(&self, id: i64) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let n = self.conn()?.execute("UPDATE memories SET deleted=1,updated_at_ms=?2 WHERE id=?1",
            params![id, now_ms() as i64]).map_err(|e| e.to_string())?;
        if n == 0 { return Err("记忆不存在".into()); }
        Ok(())
    }
    /// 冲突裁决：保留选中的一条，同组其余软删。
    pub fn memory_resolve_conflict(&self, keep_id: i64) -> Result<(), String> {
        let keep = self.memory_get(keep_id)?.ok_or("记忆不存在")?;
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        if !keep.conflict_group.is_empty() {
            conn.execute("UPDATE memories SET deleted=1 WHERE conflict_group=?1 AND id<>?2",
                params![keep.conflict_group, keep_id]).map_err(|e| e.to_string())?;
        }
        conn.execute("UPDATE memories SET pending=0,conflict_group='',updated_at_ms=?2 WHERE id=?1",
            params![keep_id, now_ms() as i64]).map_err(|e| e.to_string())?;
        Ok(())
    }
    pub fn memory_purge_expired(&self) -> Result<usize, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        Ok(self.conn()?.execute("UPDATE memories SET deleted=1 WHERE layer='temp' AND expires_at_ms>0 AND expires_at_ms<?1 AND deleted=0",
            params![now_ms() as i64]).map_err(|e| e.to_string())?)
    }
    /// 定期去重：同层同 key 或内容高度相似只留最新，返回移除数。
    pub fn memory_dedupe(&self) -> Result<usize, String> {
        let all = self.memories_layered(None)?;
        let mut kept: Vec<LayeredMemory> = Vec::new();
        let mut removed = 0usize;
        for m in all { // 已按更新时间倒序，最新在前
            if m.pending { kept.push(m); continue; }
            let dup = kept.iter().any(|k| !k.pending && k.layer == m.layer && (
                (!m.memory_key.is_empty() && k.memory_key == m.memory_key && k.content.trim() == m.content.trim())
                || jaccard(&k.content, &m.content) >= 0.92));
            if dup { self.memory_delete_layered(m.id)?; removed += 1; } else { kept.push(m); }
        }
        Ok(removed)
    }

    /// ECC 经验抽取去重用：同内容（忽略首尾空白）的生效记忆是否已存在。
    pub fn memory_contains_active_content(&self, content: &str) -> Result<bool, String> {
        let wanted = content.trim();
        if wanted.is_empty() { return Ok(true); }
        Ok(self.memories_layered(None)?.iter().any(|m| m.content.trim() == wanted))
    }

    // ----- 每日维护状态（记忆去重 + 过期清理）-----
    pub fn meta_get(&self, key: &str) -> Result<Option<String>, String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.query_row("SELECT value FROM task21_meta WHERE key=?1", params![key], |r| r.get(0))
            .optional().map_err(|e| format!("读取任务21状态失败：{e}"))
    }
    pub fn meta_set(&self, key: &str, value: &str) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        self.conn()?.execute("INSERT INTO task21_meta(key,value) VALUES(?1,?2) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            params![key, value]).map_err(|e| format!("保存任务21状态失败：{e}"))?;
        Ok(())
    }
    /// 每日维护是否到期：从未运行、超过 24 小时、或本地日期已变且已过 03:00。
    pub fn memory_maintenance_due(&self, now: u64) -> bool {
        let last = self.meta_get("memory_maintenance_last_ms").ok().flatten().and_then(|v| v.parse::<u64>().ok()).unwrap_or(0);
        if last == 0 || now.saturating_sub(last) >= 24 * 60 * 60 * 1000 { return true; }
        use chrono::{Local, TimeZone, Timelike};
        let Some(now_dt) = Local.timestamp_millis_opt(now.min(i64::MAX as u64) as i64).single() else { return false; };
        let last_dt = Local.timestamp_millis_opt(last.min(i64::MAX as u64) as i64).single();
        let today = now_dt.format("%Y-%m-%d").to_string();
        let last_day = last_dt.map(|d| d.format("%Y-%m-%d").to_string()).unwrap_or_default();
        today != last_day && now_dt.hour() >= 3
    }
    /// 执行一次每日维护并落盘 last-run 与结果（重启后可见）。
    pub fn memory_maintenance_run(&self, now: u64) -> Result<serde_json::Value, String> {
        let removed = self.memory_dedupe()?;
        let purged = self.memory_purge_expired()?;
        let result = serde_json::json!({
            "last_run_ms": now, "removed": removed, "expired_purged": purged,
            "status": "ok", "source": "记忆去重 + 临时层过期清理"
        });
        self.meta_set("memory_maintenance_last_ms", &now.to_string())?;
        self.meta_set("memory_maintenance_last_result", &serde_json::to_string(&result).unwrap_or_default())?;
        Ok(result)
    }
    pub fn memory_maintenance_status(&self) -> serde_json::Value {
        let last = self.meta_get("memory_maintenance_last_ms").ok().flatten().and_then(|v| v.parse::<u64>().ok()).unwrap_or(0);
        let result = self.meta_get("memory_maintenance_last_result").ok().flatten()
            .and_then(|v| serde_json::from_str::<serde_json::Value>(&v).ok()).unwrap_or(serde_json::Value::Null);
        serde_json::json!({ "last_run_ms": last, "last_result": result })
    }

    // ----- token 明细 -----
    pub fn usage_detail_record(&self, e: &UsageDetailEvent) -> Result<(), String> {
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let at = if e.at_ms == 0 { now_ms() } else { e.at_ms };
        self.conn()?.execute(
            "INSERT INTO usage_detail_events(channel_id,model,task_key,subtask_key,agent_label,input_tokens,output_tokens,
             cache_read_tokens,cache_write_tokens,reasoning_tokens,first_token_ms,duration_ms,success,at_ms)
             VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14)",
            params![e.channel_id, e.model, e.task_key, e.subtask_key, e.agent_label,
                e.input_tokens.map(|v| v as i64), e.output_tokens.map(|v| v as i64),
                e.cache_read_tokens.map(|v| v as i64), e.cache_write_tokens.map(|v| v as i64),
                e.reasoning_tokens.map(|v| v as i64), e.first_token_ms.map(|v| v as i64),
                e.duration_ms as i64, e.success as i64, at as i64],
        ).map_err(|e| e.to_string())?;
        Ok(())
    }
    pub fn usage_detail(&self, range: &str) -> Result<UsageDetail, String> {
        let now = now_ms();
        let start = match range {
            "24h" => now.saturating_sub(86_400_000),
            "7d" => now.saturating_sub(7 * 86_400_000),
            "30d" => now.saturating_sub(30 * 86_400_000),
            "all" => 0,
            _ => now.saturating_sub(86_400_000),
        };
        let _g = self.lock.lock().map_err(|_| "锁不可用")?;
        let conn = self.conn()?;
        let mut st = conn.prepare(
            "SELECT channel_id,model,task_key,subtask_key,agent_label,input_tokens,output_tokens,
             cache_read_tokens,cache_write_tokens,reasoning_tokens,first_token_ms,success,at_ms
             FROM usage_detail_events WHERE at_ms>=?1 ORDER BY at_ms").map_err(|e| e.to_string())?;
        let rows = st.query_map(params![start as i64], |r| Ok((
            r.get::<_, String>(0)?, r.get::<_, String>(1)?, r.get::<_, String>(2)?,
            r.get::<_, String>(3)?, r.get::<_, String>(4)?,
            r.get::<_, Option<i64>>(5)?, r.get::<_, Option<i64>>(6)?,
            r.get::<_, Option<i64>>(7)?, r.get::<_, Option<i64>>(8)?,
            r.get::<_, Option<i64>>(9)?, r.get::<_, Option<i64>>(10)?,
            r.get::<_, i64>(11)? != 0, r.get::<_, i64>(12)? as u64,
        ))).map_err(|e| e.to_string())?;
        let mut detail = UsageDetail { range: range.into(),
            source: "本机 usage_detail_events · 每任务/每子模型真实记账".into(), ..Default::default() };
        let mut by_model: BTreeMap<String, UsageDetailRow> = BTreeMap::new();
        let mut by_task: BTreeMap<String, UsageDetailRow> = BTreeMap::new();
        let mut by_sub: BTreeMap<String, UsageDetailRow> = BTreeMap::new();
        let mut ft: BTreeMap<String, (u64, u64)> = BTreeMap::new();
        for row in rows.flatten() {
            let (ch, model, task, sub, agent, input, output, cr, cw, reasoning, first, ok, at) = row;
            let u = |v: Option<i64>| v.unwrap_or(0).max(0) as u64;
            let cr_reported = cr.is_some();
            let (input, output, cr, cw, reasoning) = (u(input), u(output), u(cr), u(cw), u(reasoning));
            let reported = input + output + cr + cw + reasoning > 0;
            detail.requests += 1;
            detail.total_tokens += input + output + reasoning;
            if cr_reported { detail.cache_read_tokens = Some(detail.cache_read_tokens.unwrap_or(0) + cr); }
            detail.cache_write_tokens += cw;
            detail.reasoning_tokens += reasoning;
            let mut add = |map: &mut BTreeMap<String, UsageDetailRow>, key: String, ftkey: String| {
                let r = map.entry(key.clone()).or_default();
                r.key = key; r.channel_id = ch.clone(); r.model = model.clone();
                r.task_key = task.clone(); r.subtask_key = sub.clone(); r.agent_label = agent.clone();
                r.requests += 1; if !ok { r.failed += 1; }
                r.input_tokens += input; r.output_tokens += output;
                r.cache_read_tokens += cr; r.cache_write_tokens += cw; r.reasoning_tokens += reasoning;
                r.total_tokens += input + output + reasoning;
                if reported { r.reported_requests += 1; }
                r.last_at_ms = r.last_at_ms.max(at);
                if let Some(f) = first { let e = ft.entry(ftkey).or_default(); e.0 += f.max(0) as u64; e.1 += 1; }
            };
            add(&mut by_model, format!("{ch}/{model}"), format!("m:{ch}/{model}"));
            if !task.is_empty() { add(&mut by_task, task.clone(), format!("t:{task}")); }
            if !sub.is_empty() { add(&mut by_sub, format!("{task}/{sub}"), format!("s:{task}/{sub}")); }
        }
        let finish = |map: BTreeMap<String, UsageDetailRow>, prefix: &str, ft: &BTreeMap<String, (u64, u64)>| {
            let mut v: Vec<UsageDetailRow> = map.into_values().map(|mut r| {
                if let Some((sum, n)) = ft.get(&format!("{prefix}{}", r.key)) {
                    if *n > 0 { r.avg_first_token_ms = Some(sum / n); }
                } r
            }).collect();
            v.sort_by(|a, b| b.total_tokens.cmp(&a.total_tokens).then(b.requests.cmp(&a.requests)));
            v
        };
        detail.by_model = finish(by_model, "m:", &ft);
        detail.by_task = finish(by_task, "t:", &ft);
        detail.by_subtask = finish(by_sub, "s:", &ft);
        Ok(detail)
    }

    // ----- 列表本地缓存 -----
    pub fn list_cache_put(&self, name: &str, items_json: &str) -> Result<ListCacheMeta, String> {
        let value: serde_json::Value = serde_json::from_str(items_json).map_err(|e| format!("列表数据无效：{e}"))?;
        let count = value.as_array().map(|a| a.len()).unwrap_or(0);
        let meta = ListCacheMeta { name: name.into(), count, sha256: sha256_hex(items_json.as_bytes()),
            cached_at_ms: now_ms(), age_ms: 0, stale: false };
        atomic_write(&self.cache_dir.join(format!("{name}.json")), items_json.as_bytes())?;
        atomic_write(&self.cache_dir.join(format!("{name}.meta.json")),
            serde_json::to_string(&meta).unwrap_or_default().as_bytes())?;
        Ok(meta)
    }
    pub fn list_cache_get(&self, name: &str) -> Result<Option<(String, ListCacheMeta)>, String> {
        let data_path = self.cache_dir.join(format!("{name}.json"));
        let meta_path = self.cache_dir.join(format!("{name}.meta.json"));
        if !data_path.is_file() || !meta_path.is_file() { return Ok(None); }
        let data = std::fs::read_to_string(&data_path).map_err(|e| e.to_string())?;
        let mut meta: ListCacheMeta = serde_json::from_str(
            &std::fs::read_to_string(&meta_path).map_err(|e| e.to_string())?).map_err(|e| e.to_string())?;
        if sha256_hex(data.as_bytes()) != meta.sha256 { return Ok(None); } // 损坏缓存不冒充
        meta.age_ms = now_ms().saturating_sub(meta.cached_at_ms);
        meta.stale = meta.age_ms > LIST_CACHE_TTL_MS;
        Ok(Some((data, meta)))
    }
}

fn snap_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<FileSnapshot> {
    Ok(FileSnapshot { id: r.get(0)?, path: r.get(1)?, backup_path: r.get(2)?, sha256: r.get(3)?,
        bytes: r.get::<_, i64>(4)? as u64, existed: r.get::<_, i64>(5)? != 0, label: r.get(6)?,
        created_at_ms: r.get::<_, i64>(7)? as u64, restored_at_ms: r.get::<_, i64>(8)? as u64 })
}
fn tokenize(text: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut cur = String::new();
    for ch in text.chars() {
        if ch.is_alphanumeric() { cur.push(ch.to_ascii_lowercase()); }
        else if !cur.is_empty() { out.push(std::mem::take(&mut cur)); }
    }
    if !cur.is_empty() { out.push(cur); }
    // 中文按单字+双字切分，保证无空格查询可召回
    let han: Vec<char> = text.chars().filter(|c| ('\u{4e00}'..='\u{9fff}').contains(c)).collect();
    for w in han.windows(2) { out.push(w.iter().collect()); }
    out.sort(); out.dedup(); out
}
fn jaccard(a: &str, b: &str) -> f64 {
    let (ta, tb) = (tokenize(a), tokenize(b));
    if ta.is_empty() || tb.is_empty() { return 0.0; }
    let inter = ta.iter().filter(|t| tb.contains(t)).count() as f64;
    inter / (ta.len() + tb.len() - inter as usize) as f64
}

/// 首字延迟计时：状态先行后，从发出到首个增量到达的毫秒数。
#[derive(Clone, Debug, Default)]
pub struct FirstTokenTimer { started_ms: u64, first_ms: Option<u64> }
impl FirstTokenTimer {
    pub fn start() -> Self { Self { started_ms: now_ms(), first_ms: None } }
    pub fn mark_first(&mut self) -> u64 {
        if self.first_ms.is_none() { self.first_ms = Some(now_ms().saturating_sub(self.started_ms)); }
        self.first_ms.unwrap_or(0)
    }
    pub fn elapsed(&self) -> u64 { now_ms().saturating_sub(self.started_ms) }
}

// ---------- ECC 持续学习：运行时经验抽取 ----------
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct EccExtractedItem {
    pub content: String,
    pub layer: String,
    pub memory_key: String,
}

/// 只对含明确偏好/经验/规则信号的消息抽取；纯闲聊、寒暄不触发。
pub fn ecc_should_extract(prompt: &str) -> bool {
    let text = prompt.trim();
    if text.chars().count() < 8 { return false; }
    let lower = text.to_lowercase();
    const SIGNALS: &[&str] = &[
        "记住", "以后", "每次", "偏好", "我喜欢", "我不喜欢", "我习惯", "经验", "教训", "踩坑",
        "最佳实践", "规范", "约定", "请按", "总是", "不要", "务必", "流程", "固定", "按照",
        "remember", "preference", "always", "never", "workflow", "lesson",
    ];
    if SIGNALS.iter().any(|word| lower.contains(word)) {
        // 纯寒暄即使包含“以后”等词也先排除。
        const CHAT: &[&str] = &["你好", "您好", "早上好", "晚上好", "在吗", "谢谢", "再见", "天气"];
        let chat_only = CHAT.iter().any(|word| lower.contains(word)) && text.chars().count() < 24;
        return !chat_only;
    }
    // 有实际代码/任务经验但未用偏好词的，也要抽取（按 continuous-learning 语义）。
    crate::builtin_packs::looks_like_code_work(text) && text.chars().count() >= 32
}

/// 解析模型返回的 JSON 数组；容忍 ```json 围栏与前后解释文字。
pub fn parse_ecc_items(text: &str) -> Vec<EccExtractedItem> {
    let Some(start) = text.find('[') else { return Vec::new(); };
    let Some(end) = text.rfind(']') else { return Vec::new(); };
    if end <= start { return Vec::new(); }
    let Ok(value) = serde_json::from_str::<serde_json::Value>(&text[start..=end]) else { return Vec::new(); };
    let mut out = Vec::new();
    for item in value.as_array().into_iter().flatten() {
        let content = item.get("content").and_then(|v| v.as_str()).unwrap_or("").trim();
        if content.is_empty() || content.chars().count() > 2000 { continue; }
        let layer = match item.get("layer").and_then(|v| v.as_str()).unwrap_or("fact") {
            "preference" | "偏好" => LAYER_PREFERENCE,
            "temp" | "temporary" | "临时" => LAYER_TEMP,
            _ => LAYER_FACT,
        };
        let memory_key = item.get("memory_key").and_then(|v| v.as_str()).unwrap_or("").trim().chars().take(80).collect::<String>();
        out.push(EccExtractedItem { content: content.chars().take(2000).collect(), layer: layer.into(), memory_key });
    }
    out
}

/// 模型不可用时的确定性兜底：只提取带偏好/规则信号的句子，不编造。
pub fn ecc_fallback_items(prompt: &str) -> Vec<EccExtractedItem> {
    const SIGNALS: &[&str] = &["记住", "以后", "每次", "偏好", "我喜欢", "我不喜欢", "我习惯", "请按", "总是", "不要", "务必"];
    let mut out = Vec::new();
    for sentence in prompt.replace('\n', "。").split(['。', '！', '？', ';', '；']) {
        let s = sentence.trim();
        if s.chars().count() < 4 || s.chars().count() > 600 { continue; }
        if SIGNALS.iter().any(|word| s.contains(word)) {
            out.push(EccExtractedItem { content: s.to_string(), layer: LAYER_PREFERENCE.into(), memory_key: String::new() });
        }
        if out.len() >= 6 { break; }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    fn temp_store(tag: &str) -> (PathBuf, Task21Store) {
        let dir = std::env::temp_dir().join(format!("yanban-t21-{tag}-{}-{}", std::process::id(), now_ms()));
        let store = Task21Store::open(&dir).unwrap();
        (dir, store)
    }
    #[test]
    fn checkpoint_resume_after_restart() {
        let (dir, store) = temp_store("cp");
        store.checkpoint_save(&Checkpoint { task_key: "t1".into(), title: "长任务".into(), step_index: 3,
            step_name: "写文件".into(), state_json: "{\"done\":[1,2,3]}".into(), status: "running".into(), updated_at_ms: 0 }).unwrap();
        drop(store);
        let store2 = Task21Store::open(&dir).unwrap(); // 模拟杀进程重开
        let interrupted = store2.checkpoints_interrupted().unwrap();
        assert_eq!(interrupted.len(), 1);
        assert_eq!(interrupted[0].step_index, 3);
        assert!(interrupted[0].state_json.contains("\"done\""));
        let _ = std::fs::remove_dir_all(&dir);
    }
    #[test]
    fn fallback_switches_and_subtask_retry_only_failed() {
        let cands = vec![ChannelCandidate { channel_id: "bad".into(), model: "m1".into() },
                         ChannelCandidate { channel_id: "magpie:x".into(), model: "m2".into() }];
        let (v, out) = run_with_fallback(&cands, |c| {
            if c.channel_id == "bad" { Err("连接断开".into()) } else { Ok("ok".to_string()) }
        }).unwrap();
        assert_eq!(v, "ok"); assert!(out.switched); assert!(out.notice.contains("自动切换"));
        let (dir, store) = temp_store("sub");
        for (k, st, res) in [("a", "done", "A结果"), ("b", "failed", "")] {
            store.subtask_set(&SubtaskState { run_key: "r1".into(), subtask_key: k.into(), status: st.into(),
                attempts: 1, last_error: String::new(), result: res.into(), updated_at_ms: 0 }).unwrap();
        }
        let retried = store.subtask_retry("r1", "b", |attempt| Ok(format!("B第{attempt}次成功"))).unwrap();
        assert_eq!(retried.status, "done"); assert_eq!(retried.attempts, 2);
        let all = store.subtasks("r1").unwrap();
        assert_eq!(all[0].result, "A结果"); assert_eq!(all[0].attempts, 1); // a 未被重跑
        assert!(store.subtask_retry("r1", "a", |_| Ok("x".into())).is_err());
        let _ = std::fs::remove_dir_all(&dir);
    }
    #[test]
    fn snapshot_rollback_and_watchdog() {
        let (dir, store) = temp_store("snap");
        let file = dir.join("doc.txt");
        std::fs::write(&file, "原始内容").unwrap();
        let snap = snapshot_file(&store, &file, "改前快照").unwrap();
        std::fs::write(&file, "被改坏了").unwrap();
        rollback_snapshot(&store, snap.id).unwrap();
        assert_eq!(std::fs::read_to_string(&file).unwrap(), "原始内容");
        let new_file = dir.join("new.txt");
        let snap2 = snapshot_file(&store, &new_file, "新建前").unwrap();
        std::fs::write(&new_file, "新建").unwrap();
        rollback_snapshot(&store, snap2.id).unwrap();
        assert!(!new_file.exists());
        store.heartbeat_beat("job1", "长任务", 1000).unwrap();
        let triggered = store.watchdog_check(now_ms() + 5000).unwrap();
        assert_eq!(triggered.len(), 1);
        assert_eq!(triggered[0].status, "stalled");
        assert_eq!(triggered[0].restart_count, 1);
        assert!(triggered[0].note.contains("卡死"));
        assert!(store.watchdog_check(now_ms() + 9000).unwrap().is_empty()); // 不重复触发
        let _ = std::fs::remove_dir_all(&dir);
    }
    #[test]
    fn memory_layers_conflict_recall_dedupe_usage_detail() {
        let (dir, store) = temp_store("mem");
        store.memory_add_layered("用户研究地下水氟", "对话", LAYER_FACT, "research", 0).unwrap();
        let pref = store.memory_add_layered("回复要简洁", "设置", LAYER_PREFERENCE, "style", 0).unwrap();
        assert_eq!(pref.layer_label, "偏好");
        // 冲突：同 key 不同内容，新压旧、旧待确认
        store.memory_add_layered("用户研究土壤氮", "对话", LAYER_FACT, "research", 0).unwrap();
        let all = store.memories_layered(None).unwrap();
        let pending: Vec<_> = all.iter().filter(|m| m.pending).collect();
        assert_eq!(pending.len(), 1);
        assert!(pending[0].content.contains("地下水氟"));
        // 召回只用生效条并记录
        let hits = store.memory_recall("conv1", "土壤氮研究", 5).unwrap();
        assert!(hits.iter().any(|h| h.memory.content.contains("土壤氮")));
        assert!(!hits.iter().any(|h| h.memory.pending));
        assert_eq!(store.memory_recall_log("conv1", 5).unwrap().len(), 1);
        // 裁决保留新条
        let keep = all.iter().find(|m| m.content.contains("土壤氮")).unwrap().id;
        store.memory_resolve_conflict(keep).unwrap();
        assert!(store.memories_layered(None).unwrap().iter().all(|m| !m.pending));
        // 临时层过期清理
        store.memory_add_layered("临时上下文一条", "对话", LAYER_TEMP, "", 1).unwrap();
        std::thread::sleep(std::time::Duration::from_millis(5));
        assert_eq!(store.memory_purge_expired().unwrap(), 1);
        // 去重
        store.memory_add_layered("回复要简洁", "设置", LAYER_PREFERENCE, "style", 0).unwrap();
        assert!(store.memory_dedupe().unwrap() >= 1);
        // 删改立即生效（去重后保留的是最新一条，重新取）
        let pref_now = store.memories_layered(Some(LAYER_PREFERENCE)).unwrap().into_iter()
            .find(|m| m.content == "回复要简洁").unwrap();
        store.memory_update_layered(pref_now.id, "回复要详细", LAYER_PREFERENCE).unwrap();
        assert_eq!(store.memory_get(pref_now.id).unwrap().unwrap().content, "回复要详细");
        store.memory_delete_layered(pref_now.id).unwrap();
        assert!(store.memories_layered(None).unwrap().iter().all(|m| m.id != pref_now.id));
        let _ = pref;
        // token 明细分别记账
        for (model, sub, input, cr, reasoning) in [("m-main", "", 100, 40, 10), ("m-sub", "s1", 50, 0, 5)] {
            store.usage_detail_record(&UsageDetailEvent { channel_id: "magpie:x".into(), model: model.into(),
                task_key: "task-1".into(), subtask_key: sub.into(), agent_label: "子模型".into(),
                input_tokens: Some(input), output_tokens: Some(20), cache_read_tokens: Some(cr),
                cache_write_tokens: Some(0), reasoning_tokens: Some(reasoning),
                first_token_ms: Some(300), duration_ms: 900, success: true, at_ms: 0 }).unwrap();
        }
        let detail = store.usage_detail("all").unwrap();
        assert_eq!(detail.by_model.len(), 2);
        assert_eq!(detail.by_task[0].requests, 2);
        assert_eq!(detail.by_subtask.len(), 1);
        assert_eq!(detail.cache_read_tokens, Some(40));
        assert_eq!(detail.reasoning_tokens, 15);
        assert_eq!(detail.by_model[0].avg_first_token_ms, Some(300));
        // 列表缓存
        store.list_cache_put("experts", "[{\"id\":\"e1\"},{\"id\":\"e2\"}]").unwrap();
        let (_, meta) = store.list_cache_get("experts").unwrap().unwrap();
        assert_eq!(meta.count, 2); assert!(!meta.stale);
        let _ = std::fs::remove_dir_all(&dir);
    }
    #[test]
    fn ecc_extraction_gates_and_dedupes_and_daily_maintenance_records() {
        assert!(ecc_should_extract("请记住：以后回复我都要先给结论，再展开细节。"));
        assert!(!ecc_should_extract("今天天气怎么样"));
        assert!(!ecc_should_extract("你好呀"));
        let parsed = parse_ecc_items("说明\n```json\n[{\"content\":\"用户偏好先给结论\",\"layer\":\"preference\",\"memory_key\":\"reply-style\"}]\n```");
        assert_eq!(parsed.len(), 1);
        assert_eq!(parsed[0].layer, LAYER_PREFERENCE);
        let fallback = ecc_fallback_items("记住：以后先给结论。别的没了。");
        assert!(fallback.iter().any(|item| item.content.contains("先给结论")));
        let (dir, store) = temp_store("ecc");
        let item = &parsed[0];
        assert!(!store.memory_contains_active_content(&item.content).unwrap());
        store.memory_add_layered(&item.content, "ECC/持续学习 · 会话 #1", &item.layer, &item.memory_key, 0).unwrap();
        assert!(store.memory_contains_active_content(&item.content).unwrap());
        // 重复发送不重复落：调用方用该判定跳过。
        let (dir2, store2) = temp_store("maint");
        store2.memory_add_layered("重复记忆内容", "手动", LAYER_FACT, "", 0).unwrap();
        store2.memory_add_layered("重复记忆内容", "手动", LAYER_FACT, "", 0).unwrap();
        assert!(store2.memory_maintenance_due(1_000));
        let report = store2.memory_maintenance_run(1_000).unwrap();
        assert!(report["removed"].as_u64().unwrap() >= 1);
        assert!(!store2.memory_maintenance_due(2_000));
        let status = store2.memory_maintenance_status();
        assert_eq!(status["last_run_ms"], 1_000);
        let _ = std::fs::remove_dir_all(&dir);
        let _ = std::fs::remove_dir_all(&dir2);
    }
}
