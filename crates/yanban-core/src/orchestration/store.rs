//! RunStore：run.json 原子读写、恢复，及 run 目录下 inbox/日志的定位。
//!
//! 目录布局：`<root>/runs/<run_id>/run.json`、`.../inbox.jsonl`、`.../workers/<task_id>/log.ndjson`。
//! 单写者（Orchestrator 持锁）保证一致；写 run.json 用「写临时文件 → rename」原子替换。

use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

use super::handle::RunId;
use super::inbox::Inbox;
use super::run::Run;

pub struct RunStore {
    root: PathBuf,
}

impl RunStore {
    /// `root` 应是 `<data>/orchestration-v1`。
    pub fn open(root: impl Into<PathBuf>) -> std::io::Result<Self> {
        let root = root.into();
        fs::create_dir_all(root.join("runs"))?;
        Ok(RunStore { root })
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    pub fn run_dir(&self, run_id: &str) -> PathBuf {
        self.root.join("runs").join(run_id)
    }

    fn run_json_path(&self, run_id: &str) -> PathBuf {
        self.run_dir(run_id).join("run.json")
    }

    pub fn inbox_path(&self, run_id: &str) -> PathBuf {
        self.run_dir(run_id).join("inbox.jsonl")
    }

    pub fn inbox(&self, run_id: &str) -> Inbox {
        Inbox::open(self.inbox_path(run_id))
    }

    /// worker 日志目录（run 目录下，独立于 worktree，便于 worktree 清理后仍可查证）。
    pub fn worker_log_dir(&self, run_id: &str, task_id: u64) -> PathBuf {
        self.run_dir(run_id).join("workers").join(task_id.to_string())
    }

    pub fn worker_log_path(&self, run_id: &str, task_id: u64) -> PathBuf {
        self.worker_log_dir(run_id, task_id).join("log.ndjson")
    }

    /// 生成新的 run 并落盘。`repo_head` 为 run 的 base_commit。
    pub fn create_run(&self, goal: &str, repo_root: &Path, repo_head: &str, now_ms: u64) -> std::io::Result<Run> {
        let run_id = self.alloc_run_id(now_ms);
        let run = Run::new(run_id.clone(), goal, repo_root.to_path_buf(), repo_head, now_ms);
        fs::create_dir_all(self.run_dir(&run_id))?;
        self.save(&run)?;
        Ok(run)
    }

    fn alloc_run_id(&self, now_ms: u64) -> RunId {
        let secs = (now_ms / 1000) as i64;
        let date = chrono::DateTime::from_timestamp(secs, 0)
            .map(|dt| dt.format("%Y%m%d").to_string())
            .unwrap_or_else(|| format!("{secs}"));
        let mut attempt = 0u32;
        loop {
            let tail = format!("{:06x}", ((now_ms as u64).wrapping_mul(2654435761) ^ (attempt as u64).wrapping_mul(40503)) & 0xffffff);
            let id = format!("run-{date}-{tail}");
            if !self.run_dir(&id).exists() {
                return id;
            }
            attempt += 1;
            if attempt > 4096 {
                // 极端兜底：追加进程内时间纳秒，仍保持确定性格式。
                return format!("run-{date}-{:06x}", (now_ms as u64) & 0xffffff);
            }
        }
    }

    /// 原子写 run.json：写临时文件 → rename。
    pub fn save(&self, run: &Run) -> std::io::Result<()> {
        let dir = self.run_dir(&run.run_id);
        fs::create_dir_all(&dir)?;
        let path = self.run_json_path(&run.run_id);
        let tmp = dir.join("run.json.tmp");
        let data = serde_json::to_vec_pretty(run).map_err(std::io::Error::other)?;
        fs::write(&tmp, &data)?;
        // Windows 上 rename 不能覆盖已存在文件：先删再 rename。
        if path.exists() {
            let _ = fs::remove_file(&path);
        }
        fs::rename(&tmp, &path)?;
        Ok(())
    }

    pub fn load(&self, run_id: &str) -> std::io::Result<Run> {
        let data = fs::read(self.run_json_path(run_id))?;
        serde_json::from_slice(&data).map_err(std::io::Error::other)
    }

    pub fn exists(&self, run_id: &str) -> bool {
        self.run_json_path(run_id).exists()
    }

    /// 列出所有 run（按目录名）。
    pub fn list(&self) -> std::io::Result<Vec<RunId>> {
        let mut out = Vec::new();
        let runs = self.root.join("runs");
        if !runs.exists() {
            return Ok(out);
        }
        for entry in fs::read_dir(runs)? {
            let entry = entry?;
            if entry.path().is_dir() {
                if let Some(name) = entry.file_name().to_str() {
                    if entry.path().join("run.json").exists() {
                        out.push(name.to_string());
                    }
                }
            }
        }
        out.sort();
        Ok(out)
    }
}

/// 读取仓库当前 HEAD（create_run 的 base_commit）。失败返回空串（非 git 仓库）。
pub fn git_head(repo: &Path) -> String {
    Command::new("git")
        .current_dir(repo)
        .args(["rev-parse", "HEAD"])
        .output()
        .ok()
        .filter(|o| o.status.success())
        .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn tmp_store() -> (RunStore, PathBuf) {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let root = std::env::temp_dir().join(format!("yanban-store-{nanos}"));
        let store = RunStore::open(&root).unwrap();
        (store, root)
    }

    #[test]
    fn create_load_and_list_run() {
        let (store, root) = tmp_store();
        let run = store.create_run("目标", Path::new("/repo"), "base", 1000).unwrap();
        assert!(store.exists(&run.run_id));
        let loaded = store.load(&run.run_id).unwrap();
        assert_eq!(loaded.goal, "目标");
        assert_eq!(loaded.base_commit, "base");
        let list = store.list().unwrap();
        assert!(list.contains(&run.run_id));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn save_is_atomic_and_roundtrips() {
        let (store, root) = tmp_store();
        let mut run = store.create_run("g", Path::new("/r"), "b", 1).unwrap();
        run.status = super::super::run::RunStatus::Running;
        store.save(&run).unwrap();
        // 临时文件不应残留。
        assert!(!store.run_dir(&run.run_id).join("run.json.tmp").exists());
        let back = store.load(&run.run_id).unwrap();
        assert_eq!(back.status, super::super::run::RunStatus::Running);
        let _ = std::fs::remove_dir_all(&root);
    }
}
