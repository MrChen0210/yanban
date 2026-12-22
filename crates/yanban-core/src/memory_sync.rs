//! 云端记忆同步的纯逻辑层：字段白名单、增量合并与冲突判定。
//!
//! 同步载荷只允许下列字段；任何密钥/令牌/凭据字段都会被拒绝，保证密码、
//! refresh token、API Key 等永不进入同步链路。

use serde::{Deserialize, Serialize};

pub const SYNC_FIELDS: [&str; 8] =
    ["sync_id", "content", "source", "level", "project_id", "updated_at_ms", "deleted", "base_revision"];

const FORBIDDEN_FIELD_MARKERS: [&str; 9] =
    ["password", "token", "secret", "api_key", "apikey", "credential", "openid", "private_key", "authorization"];

/// 上行单条记录。字段与 `SYNC_FIELDS` 一一对应，编译期就是白名单结构。
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemorySyncItem {
    pub sync_id: String,
    pub content: String,
    pub source: String,
    pub level: String,
    pub project_id: String,
    pub updated_at_ms: u64,
    #[serde(default)]
    pub deleted: bool,
    #[serde(default)]
    pub base_revision: u64,
}

/// 下行/冲突单条记录，多一个云端 revision。
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct RemoteMemoryItem {
    pub sync_id: String,
    pub content: String,
    pub source: String,
    pub level: String,
    pub project_id: String,
    pub updated_at_ms: u64,
    #[serde(default)]
    pub deleted: bool,
    pub revision: u64,
}

impl MemorySyncItem {
    pub fn from_local(
        sync_id: impl Into<String>,
        content: impl Into<String>,
        source: impl Into<String>,
        level: impl Into<String>,
        project_id: impl Into<String>,
        updated_at_ms: u64,
        deleted: bool,
        base_revision: u64,
    ) -> Self {
        Self {
            sync_id: sync_id.into(),
            content: content.into(),
            source: source.into(),
            level: level.into(),
            project_id: project_id.into(),
            updated_at_ms,
            deleted,
            base_revision,
        }
    }

    pub fn validate(&self) -> Result<(), String> {
        if self.sync_id.trim().is_empty() || self.sync_id.len() > 64 || self.sync_id.chars().any(char::is_control) {
            return Err("记忆同步 ID 无效".into());
        }
        if self.content.len() > 64 * 1024 {
            return Err("单条记忆超过 64KiB，拒绝同步".into());
        }
        if self.source.len() > 200 || self.level.len() > 32 || self.project_id.len() > 128 {
            return Err("记忆同步元数据超长".into());
        }
        Ok(())
    }
}

/// 字段白名单校验：递归检查对象键名，任何疑似密钥字段直接拒绝。
pub fn ensure_payload_safe(value: &serde_json::Value) -> Result<(), String> {
    match value {
        serde_json::Value::Object(map) => {
            for (key, child) in map {
                let lower = key.to_ascii_lowercase();
                if FORBIDDEN_FIELD_MARKERS.iter().any(|marker| lower.contains(marker)) {
                    return Err(format!("同步载荷包含禁止字段：{key}"));
                }
                if !SYNC_FIELDS.contains(&key.as_str()) && !matches!(key.as_str(), "items" | "revision" | "since_revision" | "accepted" | "conflicts") {
                    return Err(format!("同步载荷包含白名单外字段：{key}"));
                }
                ensure_payload_safe(child)?;
            }
            Ok(())
        }
        serde_json::Value::Array(items) => {
            for item in items {
                ensure_payload_safe(item)?;
            }
            Ok(())
        }
        _ => Ok(()),
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LocalMemorySnapshot {
    pub id: i64,
    pub sync_id: String,
    pub content: String,
    pub source: String,
    pub level: String,
    pub project_id: String,
    pub updated_at_ms: u64,
    pub remote_revision: u64,
    pub dirty: bool,
    pub deleted: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct RemoteConflict {
    pub local_id: i64,
    pub remote: RemoteMemoryItem,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct MergePlan {
    pub insert: Vec<RemoteMemoryItem>,
    pub replace: Vec<RemoteMemoryItem>,
    pub conflicts: Vec<RemoteConflict>,
    pub identical: usize,
    pub superseded: usize,
}

/// 同 id 双改时保留两份；本地干净且云端更新时直接采用云端。
pub fn plan_merge(local: &[LocalMemorySnapshot], remote: Vec<RemoteMemoryItem>) -> MergePlan {
    let mut plan = MergePlan::default();
    for item in remote {
        let Some(current) = local.iter().find(|entry| entry.sync_id == item.sync_id) else {
            plan.insert.push(item);
            continue;
        };
        let same_content = current.content == item.content && current.deleted == item.deleted;
        if item.revision < current.remote_revision {
            plan.superseded += 1;
            continue;
        }
        if same_content {
            if item.revision > current.remote_revision {
                plan.replace.push(item);
            } else {
                plan.identical += 1;
            }
            continue;
        }
        if current.dirty {
            plan.conflicts.push(RemoteConflict { local_id: current.id, remote: item });
        } else {
            plan.replace.push(item);
        }
    }
    plan
}

pub const SYNC_STATE_VERSION: u32 = 1;

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemorySyncState {
    pub version: u32,
    pub account_hash: String,
    pub last_revision: u64,
    pub last_sync_ms: u64,
    #[serde(default)]
    pub last_error: String,
}

impl MemorySyncState {
    pub fn load(path: &std::path::Path) -> Self {
        match std::fs::read(path) {
            Ok(bytes) if bytes.len() < 64 * 1024 => serde_json::from_slice::<Self>(&bytes).unwrap_or_default(),
            _ => Self::default(),
        }
    }

    pub fn save(&self, path: &std::path::Path) -> Result<(), String> {
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).map_err(|_| "创建记忆同步状态目录失败")?;
        }
        let bytes = serde_json::to_vec_pretty(self).map_err(|_| "编码记忆同步状态失败")?;
        let tmp = path.with_extension("tmp");
        std::fs::write(&tmp, bytes).map_err(|_| "写入记忆同步状态失败")?;
        #[cfg(windows)]
        if path.exists() {
            std::fs::remove_file(path).map_err(|_| "替换记忆同步状态失败")?;
        }
        std::fs::rename(&tmp, path).map_err(|_| "提交记忆同步状态失败")?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn local(id: i64, sync_id: &str, content: &str, revision: u64, dirty: bool) -> LocalMemorySnapshot {
        LocalMemorySnapshot {
            id,
            sync_id: sync_id.into(),
            content: content.into(),
            source: "manual".into(),
            level: "user".into(),
            project_id: String::new(),
            updated_at_ms: 100,
            remote_revision: revision,
            dirty,
            deleted: false,
        }
    }

    fn remote(sync_id: &str, content: &str, revision: u64) -> RemoteMemoryItem {
        RemoteMemoryItem {
            sync_id: sync_id.into(),
            content: content.into(),
            source: "manual".into(),
            level: "user".into(),
            project_id: String::new(),
            updated_at_ms: 200,
            deleted: false,
            revision,
        }
    }

    #[test]
    fn clean_local_accepts_newer_remote_and_ignores_older() {
        let local_rows = vec![local(1, "m1", "old", 2, false)];
        let plan = plan_merge(&local_rows, vec![remote("m1", "new", 3)]);
        assert_eq!(plan.replace.len(), 1);
        assert_eq!(plan.replace[0].content, "new");
        let plan = plan_merge(&local_rows, vec![remote("m1", "stale", 1)]);
        assert_eq!(plan.superseded, 1);
        assert!(plan.replace.is_empty());
    }

    #[test]
    fn dirty_local_and_changed_remote_keeps_both_as_conflict() {
        let local_rows = vec![local(7, "m1", "local edit", 5, true)];
        let plan = plan_merge(&local_rows, vec![remote("m1", "cloud edit", 6)]);
        assert_eq!(plan.conflicts.len(), 1);
        assert_eq!(plan.conflicts[0].local_id, 7);
        assert_eq!(plan.conflicts[0].remote.content, "cloud edit");
        assert!(plan.replace.is_empty());
    }

    #[test]
    fn same_content_dirty_row_is_just_marked_clean() {
        let local_rows = vec![local(7, "m1", "same", 5, true)];
        let plan = plan_merge(&local_rows, vec![remote("m1", "same", 6)]);
        assert_eq!(plan.replace.len(), 1);
        assert!(plan.conflicts.is_empty());
    }

    #[test]
    fn whitelist_rejects_secret_fields_and_unknown_fields() {
        let good = serde_json::json!([{
            "sync_id":"m1","content":"hello","source":"manual","level":"user","project_id":"",
            "updated_at_ms":1,"deleted":false,"base_revision":0
        }]);
        assert!(ensure_payload_safe(&good).is_ok());
        let secret = serde_json::json!([{ "sync_id":"m1", "refresh_token":"leak" }]);
        assert!(ensure_payload_safe(&secret).is_err());
        let unknown = serde_json::json!([{ "sync_id":"m1", "extra":"x" }]);
        assert!(ensure_payload_safe(&unknown).is_err());
        assert!(ensure_payload_safe(&serde_json::json!([{ "api_key":"x" }])).is_err());
    }
}
