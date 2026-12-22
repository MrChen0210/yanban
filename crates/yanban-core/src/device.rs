//! Durable device registry backed by the application SQLite database. Metadata
//! is queryable by the settings page; the long-term device key is sealed with the
//! OS protection layer and never stored as plaintext.

use crate::pairing::vault::{seal_bytes, unseal_bytes};
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::PathBuf;
use std::sync::Mutex;

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct DeviceRecord {
    pub id: String,
    pub name: String,
    pub kind: String,
    pub platform: String,
    pub paired_at_ms: u64,
    pub last_seen_ms: u64,
    pub relay: String,
}

pub struct DeviceStore {
    connection: Mutex<Connection>,
}

impl DeviceStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).map_err(|_| "无法创建设备数据目录")?;
        }
        let connection = Connection::open(&path).map_err(|_| "无法打开设备数据库")?;
        connection
            .execute_batch(
                "PRAGMA journal_mode=WAL;
                 CREATE TABLE IF NOT EXISTS devices(
                     id TEXT PRIMARY KEY,
                     name TEXT NOT NULL,
                     kind TEXT NOT NULL,
                     platform TEXT NOT NULL,
                     paired_at_ms INTEGER NOT NULL,
                     last_seen_ms INTEGER NOT NULL,
                     relay TEXT NOT NULL DEFAULT '',
                     tag TEXT NOT NULL UNIQUE,
                     key_sealed BLOB NOT NULL,
                     revoked_at_ms INTEGER
                 );
                 CREATE INDEX IF NOT EXISTS devices_tag ON devices(tag);",
            )
            .map_err(|_| "初始化设备表失败")?;
        Ok(Self { connection: Mutex::new(connection) })
    }

    pub fn add(
        &self,
        name: &str,
        kind: &str,
        platform: &str,
        relay: &str,
        tag: &str,
        key: &[u8; 32],
    ) -> Result<DeviceRecord, String> {
        let name = name.trim();
        if name.is_empty() || name.chars().count() > 48 || name.chars().any(char::is_control) {
            return Err("设备名称须为 1–48 个字符".into());
        }
        if !matches!(kind, "phone" | "tablet" | "server" | "desktop" | "other") {
            return Err("设备类型无效".into());
        }
        if platform.chars().count() > 80 || platform.chars().any(char::is_control) {
            return Err("设备平台信息无效".into());
        }
        let id = crate::crypto::random_hex(12)?;
        let now = crate::task6::now_ms();
        let sealed = seal_bytes(key)?;
        let record = DeviceRecord {
            id: id.clone(),
            name: name.into(),
            kind: kind.into(),
            platform: platform.into(),
            paired_at_ms: now,
            last_seen_ms: now,
            relay: relay.into(),
        };
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        connection
            .execute(
                "INSERT INTO devices(id,name,kind,platform,paired_at_ms,last_seen_ms,relay,tag,key_sealed)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)",
                params![
                    record.id,
                    record.name,
                    record.kind,
                    record.platform,
                    record.paired_at_ms as i64,
                    record.last_seen_ms as i64,
                    record.relay,
                    tag,
                    sealed
                ],
            )
            .map_err(|_| "写入设备注册表失败")?;
        Ok(record)
    }

    pub fn list(&self) -> Result<Vec<DeviceRecord>, String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        let mut statement = connection
            .prepare("SELECT id,name,kind,platform,paired_at_ms,last_seen_ms,relay FROM devices WHERE revoked_at_ms IS NULL ORDER BY paired_at_ms DESC")
            .map_err(|_| "读取设备列表失败")?;
        let rows = statement
            .query_map([], |row| {
                Ok(DeviceRecord {
                    id: row.get(0)?,
                    name: row.get(1)?,
                    kind: row.get(2)?,
                    platform: row.get(3)?,
                    paired_at_ms: row.get::<_, i64>(4)? as u64,
                    last_seen_ms: row.get::<_, i64>(5)? as u64,
                    relay: row.get(6)?,
                })
            })
            .map_err(|_| "读取设备列表失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取设备列表失败".to_string())
    }

    pub fn find_by_tag(&self, tag: &str) -> Result<Option<(DeviceRecord, [u8; 32])>, String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        let row = connection
            .query_row(
                "SELECT id,name,kind,platform,paired_at_ms,last_seen_ms,relay,key_sealed FROM devices WHERE tag=?1 AND revoked_at_ms IS NULL",
                params![tag],
                |row| {
                    Ok((
                        DeviceRecord {
                            id: row.get(0)?,
                            name: row.get(1)?,
                            kind: row.get(2)?,
                            platform: row.get(3)?,
                            paired_at_ms: row.get::<_, i64>(4)? as u64,
                            last_seen_ms: row.get::<_, i64>(5)? as u64,
                            relay: row.get(6)?,
                        },
                        row.get::<_, Vec<u8>>(7)?,
                    ))
                },
            )
            .optional()
            .map_err(|_| "读取设备凭据失败")?;
        let Some((record, sealed)) = row else { return Ok(None) };
        let key = unseal_bytes(&sealed)?;
        if key.len() != 32 {
            return Err("设备凭据损坏".into());
        }
        let mut result = [0u8; 32];
        result.copy_from_slice(&key);
        Ok(Some((record, result)))
    }

    pub fn tag_for_record(&self, id: &str) -> Result<Option<String>, String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        connection
            .query_row(
                "SELECT tag FROM devices WHERE id=?1 AND revoked_at_ms IS NULL",
                params![id],
                |row| row.get::<_, String>(0),
            )
            .optional()
            .map_err(|_| "读取设备路由标识失败".into())
    }

    pub fn touch(&self, tag: &str) -> Result<(), String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        connection
            .execute(
                "UPDATE devices SET last_seen_ms=?1 WHERE tag=?2 AND revoked_at_ms IS NULL",
                params![crate::task6::now_ms() as i64, tag],
            )
            .map_err(|_| "更新设备心跳失败")?;
        Ok(())
    }

    pub fn revoke(&self, id: &str) -> Result<bool, String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        let changed = connection
            .execute(
                "UPDATE devices SET revoked_at_ms=?1 WHERE id=?2 AND revoked_at_ms IS NULL",
                params![crate::task6::now_ms() as i64, id],
            )
            .map_err(|_| "撤销设备失败")?;
        Ok(changed > 0)
    }

    pub fn is_revoked(&self, id: &str) -> Result<bool, String> {
        let connection = self.connection.lock().map_err(|_| "设备数据锁不可用")?;
        let value: Option<i64> = connection
            .query_row("SELECT revoked_at_ms FROM devices WHERE id=?1", params![id], |row| row.get(0))
            .optional()
            .map_err(|_| "读取设备状态失败")?
            .flatten();
        Ok(value.is_some())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_db(name: &str) -> PathBuf {
        let stamp = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos();
        std::env::temp_dir().join(format!("yanban-device-{name}-{stamp}.db"))
    }

    #[test]
    fn device_registry_persists_and_revokes() {
        let path = temp_db("registry");
        let store = DeviceStore::open(path.clone()).unwrap();
        let key = [7u8; 32];
        let tag = "aabbccdd00112233";
        let record = store.add("Pixel 9", "phone", "Android 15", "127.0.0.1:3473", tag, &key).unwrap();
        assert_eq!(store.list().unwrap().len(), 1);
        let (found, loaded) = store.find_by_tag(tag).unwrap().unwrap();
        assert_eq!(found.name, "Pixel 9");
        assert_eq!(loaded, key);
        assert!(store.revoke(&record.id).unwrap());
        assert!(store.find_by_tag(tag).unwrap().is_none());
        assert!(store.is_revoked(&record.id).unwrap());
        let reopened = DeviceStore::open(path.clone()).unwrap();
        assert!(reopened.list().unwrap().is_empty());
        let _ = std::fs::remove_file(path);
    }
}
