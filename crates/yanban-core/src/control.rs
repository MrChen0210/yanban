//! B26/B27 computer-control shared data layer: the persistent application
//! blocklist and the safety classifier used before every control action.
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use std::path::Path;
use std::sync::Mutex;

/// Version of the built-in Rust computer-control component. The agent page
/// shows this value; it is never a fabricated third-party plugin version.
pub const CONTROL_COMPONENT_VERSION: &str = env!("CARGO_PKG_VERSION");

pub const CONTROL_MODES: [&str; 4] = ["plan_only", "background", "full", "explain"];

pub fn control_mode_label(mode: &str) -> &'static str {
    match mode {
        "plan_only" => "只规划",
        "background" => "后台",
        "full" => "真鼠标键盘",
        "explain" => "只讲解画圈",
        _ => "只规划",
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct BlockedApp {
    pub id: i64,
    pub app_name: String,
    pub exe_path: String,
    pub added_at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ControlTarget {
    pub title: String,
    pub exe_path: String,
    pub exe_name: String,
    pub process_id: u32,
}

pub struct ControlBlocklist {
    connection: Mutex<Connection>,
}

impl ControlBlocklist {
    pub fn open(path: &Path) -> Result<Self, String> {
        let connection = Connection::open(path).map_err(|_| "无法打开电脑操控禁止列表数据库")?;
        connection
            .execute_batch(
                "PRAGMA journal_mode=WAL;
                 CREATE TABLE IF NOT EXISTS control_blocklist(
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    app_name TEXT NOT NULL,
                    exe_path TEXT NOT NULL,
                    added_at INTEGER NOT NULL
                 );
                 CREATE UNIQUE INDEX IF NOT EXISTS control_blocklist_path ON control_blocklist(lower(exe_path));
                 CREATE UNIQUE INDEX IF NOT EXISTS control_blocklist_name ON control_blocklist(lower(app_name));",
            )
            .map_err(|_| "无法初始化电脑操控禁止列表")?;
        Ok(Self { connection: Mutex::new(connection) })
    }

    pub fn list(&self) -> Result<Vec<BlockedApp>, String> {
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        let mut statement = connection
            .prepare("SELECT id, app_name, exe_path, added_at FROM control_blocklist ORDER BY id DESC")
            .map_err(|_| "无法读取禁止列表")?;
        let rows = statement
            .query_map([], |row| {
                Ok(BlockedApp {
                    id: row.get(0)?,
                    app_name: row.get(1)?,
                    exe_path: row.get(2)?,
                    added_at_ms: row.get::<_, i64>(3)? as u64,
                })
            })
            .map_err(|_| "无法读取禁止列表")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "无法读取禁止列表".into())
    }

    pub fn add(&self, app_name: &str, exe_path: &str, added_at_ms: u64) -> Result<BlockedApp, String> {
        let name = app_name.trim();
        let path = exe_path.trim();
        if name.is_empty() || name.chars().count() > 80 || name.chars().any(char::is_control) {
            return Err("应用名称无效".into());
        }
        if path.is_empty() || path.len() > 1024 || path.chars().any(char::is_control) {
            return Err("应用路径无效".into());
        }
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        connection
            .execute(
                "INSERT INTO control_blocklist(app_name, exe_path, added_at) VALUES(?1, ?2, ?3)",
                params![name, path, added_at_ms as i64],
            )
            .map_err(|error| {
                let message: String = if format!("{error}").to_lowercase().contains("unique") {
                    "该应用已在禁止列表中".into()
                } else {
                    "无法写入禁止列表".into()
                };
                message
            })?;
        let id = connection.last_insert_rowid();
        Ok(BlockedApp { id, app_name: name.into(), exe_path: path.into(), added_at_ms })
    }

    pub fn remove(&self, id: i64) -> Result<bool, String> {
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        let removed = connection
            .execute("DELETE FROM control_blocklist WHERE id=?1", params![id])
            .map_err(|_| "无法移除禁止应用")?;
        Ok(removed > 0)
    }

    pub fn find_match(&self, app_name: &str, exe_path: &str, window_title: &str) -> Result<Option<BlockedApp>, String> {
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        let mut statement = connection
            .prepare("SELECT id, app_name, exe_path, added_at FROM control_blocklist")
            .map_err(|_| "无法读取禁止列表")?;
        let rows = statement
            .query_map([], |row| {
                Ok(BlockedApp {
                    id: row.get(0)?,
                    app_name: row.get(1)?,
                    exe_path: row.get(2)?,
                    added_at_ms: row.get::<_, i64>(3)? as u64,
                })
            })
            .map_err(|_| "无法读取禁止列表")?;
        let path_lower = exe_path.replace('/', "\\").to_lowercase();
        let title_lower = window_title.to_lowercase();
        let name_lower = app_name.to_lowercase();
        for row in rows {
            let row = row.map_err(|_| "无法读取禁止列表")?;
            let blocked_path = row.exe_path.replace('/', "\\").to_lowercase();
            let blocked_name = row.app_name.to_lowercase();
            if (!path_lower.is_empty() && path_lower == blocked_path)
                || (!title_lower.is_empty() && (title_lower.contains(&blocked_name) || title_lower.contains(&exe_file_stem(&blocked_path))))
                || (!name_lower.is_empty() && name_lower == blocked_name)
            {
                return Ok(Some(row));
            }
        }
        Ok(None)
    }

    pub fn count(&self) -> Result<usize, String> {
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        connection
            .query_row("SELECT COUNT(*) FROM control_blocklist", [], |row| row.get::<_, i64>(0))
            .map(|value| value as usize)
            .map_err(|_| "无法读取禁止列表".into())
    }

    pub fn get(&self, id: i64) -> Result<Option<BlockedApp>, String> {
        let connection = self.connection.lock().map_err(|_| "禁止列表状态不可用")?;
        connection
            .query_row("SELECT id, app_name, exe_path, added_at FROM control_blocklist WHERE id=?1", params![id], |row| {
                Ok(BlockedApp { id: row.get(0)?, app_name: row.get(1)?, exe_path: row.get(2)?, added_at_ms: row.get::<_, i64>(3)? as u64 })
            })
            .optional()
            .map_err(|_| "无法读取禁止列表".into())
    }
}

fn exe_file_stem(path: &str) -> String {
    path.rsplit(['\\', '/'])
        .next()
        .unwrap_or(path)
        .trim_end_matches(".exe")
        .to_lowercase()
}

/// B26 safety gate: send/delete/payment/password input always needs an explicit
/// user confirmation, independent of the permission mode.
pub fn is_dangerous_action(action: &str, text: &str) -> bool {
    let haystack = format!("{} {}", action, text).to_lowercase();
    [
        "send", "submit", "delete", "remove", "pay", "purchase", "checkout", "transfer", "password", "密码", "发送", "删除", "付款", "支付", "转账", "购买", "确认支付", "输入密码",
    ]
    .iter()
    .any(|word| haystack.contains(word))
        || crate::control_stream::is_risky_action(action, text)
}
