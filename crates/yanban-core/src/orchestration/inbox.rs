//! Inbox：只追加的 JSONL 邮件队列 + cursor 增量读。
//!
//! 每条消息一行 JSON，`seq` 单调递增（从 1 开始）。`read_from(cursor)` 返回
//! `seq > cursor` 的消息，cursor 语义 = 「已消费到的最后一个 seq」。追加时
//! 立即 flush + sync_all，保证崩溃后不丢已上报的 worker_done。

use serde::{Deserialize, Serialize};
use std::fs::{File, OpenOptions};
use std::io::{BufRead, BufReader, Write};
use std::path::{Path, PathBuf};

use super::handle::{AgentHandle, RunId, TaskId};

/// 消息类型。
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum MessageKind {
    WorkerDone,
    Status,
    Note,
}

/// inbox 邮件。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Message {
    pub seq: u64,
    pub run_id: RunId,
    pub task_id: TaskId,
    pub from: AgentHandle,
    pub kind: MessageKind,
    pub payload: serde_json::Value,
    pub at_ms: u64,
}

/// 文件支撑的 inbox。多进程只读安全；写入由单写者（Orchestrator）保证。
pub struct Inbox {
    path: PathBuf,
}

impl Inbox {
    pub fn open(path: impl Into<PathBuf>) -> Self {
        Inbox { path: path.into() }
    }

    pub fn path(&self) -> &Path {
        &self.path
    }

    /// 读取全部消息（用于恢复/计数）；不存在文件视为空。
    pub fn read_all(&self) -> std::io::Result<Vec<Message>> {
        let file = match File::open(&self.path) {
            Ok(f) => f,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
            Err(e) => return Err(e),
        };
        let mut out = Vec::new();
        for line in BufReader::new(file).lines() {
            let line = line?;
            let trimmed = line.trim();
            if trimmed.is_empty() {
                continue;
            }
            match serde_json::from_str::<Message>(trimmed) {
                Ok(msg) => out.push(msg),
                // 尾部半行（崩溃残留）跳过，不 panic。
                Err(_) => continue,
            }
        }
        Ok(out)
    }

    /// 当前已写入的最大 seq（空为 0）。
    pub fn cursor(&self) -> std::io::Result<u64> {
        Ok(self.read_all()?.iter().map(|m| m.seq).max().unwrap_or(0))
    }

    /// 追加一条消息，自动分配 seq（= 现有最大 seq + 1），fsync 后返回该 seq。
    pub fn append(&self, mut msg: Message) -> std::io::Result<u64> {
        if let Some(parent) = self.path.parent() {
            std::fs::create_dir_all(parent)?;
        }
        let next = self.cursor()? + 1;
        msg.seq = next;
        let mut file = OpenOptions::new().create(true).append(true).open(&self.path)?;
        let line = serde_json::to_string(&msg).map_err(std::io::Error::other)?;
        file.write_all(line.as_bytes())?;
        file.write_all(b"\n")?;
        file.flush()?;
        file.sync_all()?;
        Ok(next)
    }

    /// 增量读：返回 `seq > cursor` 的消息，按 seq 升序。
    pub fn read_from(&self, cursor: u64) -> std::io::Result<Vec<Message>> {
        let mut all = self.read_all()?;
        all.retain(|m| m.seq > cursor);
        all.sort_by_key(|m| m.seq);
        Ok(all)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn tmp_path(tag: &str) -> PathBuf {
        let nanos = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_nanos();
        std::env::temp_dir().join(format!("yanban-inbox-{tag}-{nanos}.jsonl"))
    }

    fn msg(run: &str, task: TaskId, at: u64) -> Message {
        Message {
            seq: 0,
            run_id: run.to_string(),
            task_id: task,
            from: AgentHandle::worker(run, task),
            kind: MessageKind::WorkerDone,
            payload: serde_json::json!({"status":"ok","exit_code":0}),
            at_ms: at,
        }
    }

    #[test]
    fn cursor_incremental_read_returns_only_new_messages() {
        let path = tmp_path("cursor");
        let inbox = Inbox::open(&path);
        assert_eq!(inbox.append(msg("run-1", 1, 10)).unwrap(), 1);
        assert_eq!(inbox.append(msg("run-1", 2, 20)).unwrap(), 2);
        assert_eq!(inbox.cursor().unwrap(), 2);

        let first = inbox.read_from(0).unwrap();
        assert_eq!(first.len(), 2);
        assert_eq!(first[0].seq, 1);
        assert_eq!(first[1].seq, 2);

        // 消费到 seq 1 后，只应拿到 seq 2。
        let next = inbox.read_from(1).unwrap();
        assert_eq!(next.len(), 1);
        assert_eq!(next[0].seq, 2);
        assert_eq!(next[0].task_id, 2);

        // 再追加一条，从 cursor=2 读只拿到新的一条。
        assert_eq!(inbox.append(msg("run-1", 3, 30)).unwrap(), 3);
        let third = inbox.read_from(2).unwrap();
        assert_eq!(third.len(), 1);
        assert_eq!(third[0].seq, 3);

        // 全部消费完后 read_from(3) 为空。
        assert!(inbox.read_from(3).unwrap().is_empty());
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn missing_inbox_reads_as_empty() {
        let path = tmp_path("missing");
        let inbox = Inbox::open(&path);
        assert!(inbox.read_from(0).unwrap().is_empty());
        assert_eq!(inbox.cursor().unwrap(), 0);
    }
}
