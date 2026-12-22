//! B36–B39 浏览器面板持久化：标签、书签、历史、下载。
//! 全部落本机 SQLite `yanban.db`，不伪造状态；标签顺序、缩放与适配模式重启保持。
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use std::path::PathBuf;
use std::sync::Mutex;

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct BrowserTab {
    pub id: String,
    pub url: String,
    pub title: String,
    pub zoom: u32,
    pub adapt_mode: String,
    pub order: i64,
    pub updated_at_ms: u64,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct BrowserBookmark {
    pub id: i64,
    pub url: String,
    pub title: String,
    pub folder: String,
    pub created_at_ms: u64,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct BrowserHistoryEntry {
    pub id: i64,
    pub url: String,
    pub title: String,
    pub visited_at_ms: u64,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct BrowserDownload {
    pub id: i64,
    pub url: String,
    pub file_name: String,
    pub path: String,
    pub total_bytes: i64,
    pub received_bytes: i64,
    pub status: String,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

pub struct BrowserStore {
    connection: Mutex<Connection>,
}

impl BrowserStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).map_err(|_| "无法创建浏览器数据目录")?;
        }
        let connection = Connection::open(&path).map_err(|_| "无法打开浏览器数据库")?;
        connection
            .execute_batch(
                "PRAGMA journal_mode=WAL;
                 CREATE TABLE IF NOT EXISTS browser_tabs(
                     id TEXT PRIMARY KEY,
                     url TEXT NOT NULL DEFAULT '',
                     title TEXT NOT NULL DEFAULT '新标签页',
                     zoom INTEGER NOT NULL DEFAULT 100,
                     adapt_mode TEXT NOT NULL DEFAULT 'adaptive',
                     order_index INTEGER NOT NULL DEFAULT 0,
                     updated_at_ms INTEGER NOT NULL
                 );
                 CREATE TABLE IF NOT EXISTS browser_bookmarks(
                     id INTEGER PRIMARY KEY AUTOINCREMENT,
                     url TEXT NOT NULL UNIQUE,
                     title TEXT NOT NULL,
                     folder TEXT NOT NULL DEFAULT '',
                     created_at_ms INTEGER NOT NULL
                 );
                 CREATE TABLE IF NOT EXISTS browser_history(
                     id INTEGER PRIMARY KEY AUTOINCREMENT,
                     url TEXT NOT NULL,
                     title TEXT NOT NULL,
                     visited_at_ms INTEGER NOT NULL
                 );
                 CREATE INDEX IF NOT EXISTS browser_history_visited ON browser_history(visited_at_ms DESC);
                 CREATE TABLE IF NOT EXISTS browser_downloads(
                     id INTEGER PRIMARY KEY AUTOINCREMENT,
                     url TEXT NOT NULL,
                     file_name TEXT NOT NULL,
                     path TEXT NOT NULL,
                     total_bytes INTEGER NOT NULL DEFAULT 0,
                     received_bytes INTEGER NOT NULL DEFAULT 0,
                     status TEXT NOT NULL DEFAULT 'running',
                     created_at_ms INTEGER NOT NULL,
                     updated_at_ms INTEGER NOT NULL
                 );",
            )
            .map_err(|_| "初始化浏览器数据表失败")?;
        Ok(Self { connection: Mutex::new(connection) })
    }

    fn db(&self) -> Result<std::sync::MutexGuard<'_, Connection>, String> {
        Ok(self.connection.lock().map_err(|_| "浏览器数据库锁不可用")?)
    }

    pub fn tabs_list(&self) -> Result<Vec<BrowserTab>, String> {
        let db = self.db()?;
        let mut statement = db
            .prepare("SELECT id,url,title,zoom,adapt_mode,order_index,updated_at_ms FROM browser_tabs ORDER BY order_index ASC, updated_at_ms ASC")
            .map_err(|_| "读取浏览器标签失败")?;
        let rows = statement
            .query_map([], |row| {
                Ok(BrowserTab {
                    id: row.get(0)?,
                    url: row.get(1)?,
                    title: row.get(2)?,
                    zoom: row.get::<_, i64>(3)?.clamp(50, 200) as u32,
                    adapt_mode: row.get(4)?,
                    order: row.get(5)?,
                    updated_at_ms: row.get(6)?,
                })
            })
            .map_err(|_| "读取浏览器标签失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取浏览器标签失败".into())
    }

    pub fn tab_upsert(&self, tab: &BrowserTab) -> Result<(), String> {
        if tab.id.trim().is_empty() || tab.id.len() > 80 {
            return Err("浏览器标签 ID 无效".into());
        }
        if !["adaptive", "desktop"].contains(&tab.adapt_mode.as_str()) {
            return Err("页面适配模式无效".into());
        }
        if !(50..=200).contains(&tab.zoom) {
            return Err("缩放比例须在 50%–200% 之间".into());
        }
        let db = self.db()?;
        db.execute(
            "INSERT INTO browser_tabs(id,url,title,zoom,adapt_mode,order_index,updated_at_ms)
             VALUES(?1,?2,?3,?4,?5,?6,?7)
             ON CONFLICT(id) DO UPDATE SET url=excluded.url,title=excluded.title,zoom=excluded.zoom,adapt_mode=excluded.adapt_mode,order_index=excluded.order_index,updated_at_ms=excluded.updated_at_ms",
            params![tab.id, tab.url, tab.title, tab.zoom as i64, tab.adapt_mode, tab.order, tab.updated_at_ms],
        )
        .map_err(|_| "保存浏览器标签失败")?;
        Ok(())
    }

    pub fn tab_delete(&self, id: &str) -> Result<bool, String> {
        let db = self.db()?;
        let changed = db.execute("DELETE FROM browser_tabs WHERE id=?1", params![id]).map_err(|_| "删除浏览器标签失败")?;
        Ok(changed > 0)
    }

    pub fn bookmarks_list(&self) -> Result<Vec<BrowserBookmark>, String> {
        let db = self.db()?;
        let mut statement = db
            .prepare("SELECT id,url,title,folder,created_at_ms FROM browser_bookmarks ORDER BY created_at_ms DESC")
            .map_err(|_| "读取书签失败")?;
        let rows = statement
            .query_map([], |row| {
                Ok(BrowserBookmark {
                    id: row.get(0)?,
                    url: row.get(1)?,
                    title: row.get(2)?,
                    folder: row.get(3)?,
                    created_at_ms: row.get(4)?,
                })
            })
            .map_err(|_| "读取书签失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取书签失败".into())
    }

    pub fn bookmark_add(&self, url: &str, title: &str, folder: &str, created_at_ms: u64) -> Result<BrowserBookmark, String> {
        if !(url.starts_with("http://") || url.starts_with("https://")) || title.len() > 500 || folder.len() > 200 {
            return Err("书签地址或标题无效".into());
        }
        let db = self.db()?;
        db.execute(
            "INSERT INTO browser_bookmarks(url,title,folder,created_at_ms) VALUES(?1,?2,?3,?4)
             ON CONFLICT(url) DO UPDATE SET title=excluded.title,folder=excluded.folder",
            params![url, title, folder, created_at_ms],
        )
        .map_err(|_| "保存书签失败")?;
        db.query_row(
            "SELECT id,url,title,folder,created_at_ms FROM browser_bookmarks WHERE url=?1",
            params![url],
            |row| Ok(BrowserBookmark { id: row.get(0)?, url: row.get(1)?, title: row.get(2)?, folder: row.get(3)?, created_at_ms: row.get(4)? }),
        )
        .map_err(|_| "读取书签失败".into())
    }

    pub fn bookmark_remove(&self, id: i64) -> Result<bool, String> {
        let db = self.db()?;
        Ok(db.execute("DELETE FROM browser_bookmarks WHERE id=?1", params![id]).map_err(|_| "删除书签失败")? > 0)
    }

    pub fn bookmark_by_url(&self, url: &str) -> Result<Option<BrowserBookmark>, String> {
        let db = self.db()?;
        db.query_row(
            "SELECT id,url,title,folder,created_at_ms FROM browser_bookmarks WHERE url=?1",
            params![url],
            |row| Ok(BrowserBookmark { id: row.get(0)?, url: row.get(1)?, title: row.get(2)?, folder: row.get(3)?, created_at_ms: row.get(4)? }),
        )
        .optional()
        .map_err(|_| "读取书签失败".into())
    }

    pub fn history_record(&self, url: &str, title: &str, visited_at_ms: u64) -> Result<(), String> {
        if !(url.starts_with("http://") || url.starts_with("https://")) {
            return Ok(());
        }
        let db = self.db()?;
        db.execute("DELETE FROM browser_history WHERE url=?1", params![url]).map_err(|_| "更新历史记录失败")?;
        db.execute(
            "INSERT INTO browser_history(url,title,visited_at_ms) VALUES(?1,?2,?3)",
            params![url, title, visited_at_ms],
        )
        .map_err(|_| "写入历史记录失败")?;
        db.execute(
            "DELETE FROM browser_history WHERE id NOT IN (SELECT id FROM browser_history ORDER BY visited_at_ms DESC LIMIT 500)",
            [],
        )
        .map_err(|_| "清理历史记录失败")?;
        Ok(())
    }

    pub fn history_list(&self, query: &str, limit: usize) -> Result<Vec<BrowserHistoryEntry>, String> {
        let db = self.db()?;
        let like = format!("%{}%", query.trim());
        let mut statement = db
            .prepare("SELECT id,url,title,visited_at_ms FROM browser_history WHERE (?1='%%' OR title LIKE ?1 OR url LIKE ?1) ORDER BY visited_at_ms DESC LIMIT ?2")
            .map_err(|_| "读取历史记录失败")?;
        let rows = statement
            .query_map(params![like, limit.clamp(1, 500) as i64], |row| {
                Ok(BrowserHistoryEntry { id: row.get(0)?, url: row.get(1)?, title: row.get(2)?, visited_at_ms: row.get(3)? })
            })
            .map_err(|_| "读取历史记录失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取历史记录失败".into())
    }

    pub fn history_delete(&self, id: i64) -> Result<bool, String> {
        let db = self.db()?;
        Ok(db.execute("DELETE FROM browser_history WHERE id=?1", params![id]).map_err(|_| "删除历史记录失败")? > 0)
    }

    pub fn history_clear(&self) -> Result<usize, String> {
        let db = self.db()?;
        db.execute("DELETE FROM browser_history", []).map_err(|_| "清空历史记录失败".into())
    }

    pub fn downloads_list(&self) -> Result<Vec<BrowserDownload>, String> {
        let db = self.db()?;
        let mut statement = db
            .prepare("SELECT id,url,file_name,path,total_bytes,received_bytes,status,created_at_ms,updated_at_ms FROM browser_downloads ORDER BY created_at_ms DESC")
            .map_err(|_| "读取下载记录失败")?;
        let rows = statement
            .query_map([], |row| {
                Ok(BrowserDownload {
                    id: row.get(0)?,
                    url: row.get(1)?,
                    file_name: row.get(2)?,
                    path: row.get(3)?,
                    total_bytes: row.get(4)?,
                    received_bytes: row.get(5)?,
                    status: row.get(6)?,
                    created_at_ms: row.get(7)?,
                    updated_at_ms: row.get(8)?,
                })
            })
            .map_err(|_| "读取下载记录失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取下载记录失败".into())
    }

    pub fn download_add(&self, url: &str, file_name: &str, path: &str, total_bytes: i64, at_ms: u64) -> Result<i64, String> {
        let db = self.db()?;
        db.execute(
            "INSERT INTO browser_downloads(url,file_name,path,total_bytes,received_bytes,status,created_at_ms,updated_at_ms)
             VALUES(?1,?2,?3,?4,0,'running',?5,?5)",
            params![url, file_name, path, total_bytes, at_ms],
        )
        .map_err(|_| "写入下载记录失败")?;
        Ok(db.last_insert_rowid())
    }

    pub fn download_update(&self, id: i64, received_bytes: i64, total_bytes: i64, status: &str, at_ms: u64) -> Result<(), String> {
        let db = self.db()?;
        db.execute(
            "UPDATE browser_downloads SET received_bytes=?1,total_bytes=?2,status=?3,updated_at_ms=?4 WHERE id=?5",
            params![received_bytes, total_bytes, status, at_ms, id],
        )
        .map_err(|_| "更新下载记录失败")?;
        Ok(())
    }

    pub fn download_delete(&self, id: i64) -> Result<bool, String> {
        let db = self.db()?;
        Ok(db.execute("DELETE FROM browser_downloads WHERE id=?1", params![id]).map_err(|_| "删除下载记录失败")? > 0)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn store() -> (BrowserStore, PathBuf) {
        let dir = std::env::temp_dir().join(format!("yanban-browser-store-{}-{}", std::process::id(), crate::crypto::random_hex(4).unwrap()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("yanban.db");
        (BrowserStore::open(path.clone()).unwrap(), dir)
    }

    #[test]
    fn tabs_recover_order_zoom_adapt_and_delete() {
        let (s, dir) = store();
        for (id, order, zoom, mode) in [("t1", 0, 100u32, "adaptive"), ("t2", 1, 150, "desktop"), ("t3", 2, 80, "adaptive")] {
            s.tab_upsert(&BrowserTab { id: id.into(), url: format!("https://example.com/{id}"), title: id.into(), zoom, adapt_mode: mode.into(), order, updated_at_ms: crate::task6::now_ms() }).unwrap();
        }
        let reopened = BrowserStore::open(dir.join("yanban.db")).unwrap();
        let tabs = reopened.tabs_list().unwrap();
        assert_eq!(tabs.iter().map(|tab| tab.id.as_str()).collect::<Vec<_>>(), ["t1", "t2", "t3"]);
        assert_eq!(tabs[1].zoom, 150);
        assert_eq!(tabs[1].adapt_mode, "desktop");
        assert!(reopened.tab_delete("t2").unwrap());
        assert_eq!(reopened.tabs_list().unwrap().len(), 2);
        assert!(reopened.tab_upsert(&BrowserTab { id: "bad".into(), url: String::new(), title: String::new(), zoom: 20, adapt_mode: "adaptive".into(), order: 0, updated_at_ms: 0 }).is_err());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn bookmarks_are_unique_and_persisted() {
        let (s, dir) = store();
        let first = s.bookmark_add("https://docs.qq.com/a", "腾讯文档", "工作", 1).unwrap();
        let same = s.bookmark_add("https://docs.qq.com/a", "腾讯文档（新）", "工作", 2).unwrap();
        assert_eq!(first.id, same.id);
        let reopened = BrowserStore::open(dir.join("yanban.db")).unwrap();
        let list = reopened.bookmarks_list().unwrap();
        assert_eq!(list.len(), 1);
        assert_eq!(list[0].title, "腾讯文档（新）");
        assert!(reopened.bookmark_by_url("https://docs.qq.com/a").unwrap().is_some());
        assert!(reopened.bookmark_remove(list[0].id).unwrap());
        assert!(reopened.bookmarks_list().unwrap().is_empty());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn history_search_delete_clear() {
        let (s, dir) = store();
        s.history_record("https://example.com/rust", "Rust 官网", 10).unwrap();
        s.history_record("https://example.com/docs", "腾讯文档帮助", 20).unwrap();
        s.history_record("https://example.com/rust", "Rust 官网（更新）", 30).unwrap();
        assert_eq!(s.history_list("", 10).unwrap().len(), 2);
        let found = s.history_list("腾讯", 10).unwrap();
        assert_eq!(found.len(), 1);
        assert_eq!(found[0].title, "腾讯文档帮助");
        assert!(s.history_delete(found[0].id).unwrap());
        s.history_record("https://example.com/rust", "Rust 官网", 40).unwrap();
        assert_eq!(s.history_list("rust", 10).unwrap().len(), 1);
        assert_eq!(s.history_clear().unwrap(), 1);
        assert!(s.history_list("", 10).unwrap().is_empty());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn downloads_track_real_progress() {
        let (s, dir) = store();
        let file = dir.join("sample.bin");
        std::fs::write(&file, b"hello").unwrap();
        let id = s.download_add("https://example.com/sample.bin", "sample.bin", file.to_string_lossy().as_ref(), 5, 1).unwrap();
        s.download_update(id, 5, 5, "done", 2).unwrap();
        let reopened = BrowserStore::open(dir.join("yanban.db")).unwrap();
        let list = reopened.downloads_list().unwrap();
        assert_eq!(list.len(), 1);
        assert_eq!(list[0].status, "done");
        assert_eq!(list[0].received_bytes, 5);
        assert!(std::path::Path::new(&list[0].path).exists());
        assert!(reopened.download_delete(id).unwrap());
        let _ = std::fs::remove_dir_all(dir);
    }
}
