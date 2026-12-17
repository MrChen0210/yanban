//! WorktreeManager：每个 task 一份独立 git worktree + 分支，目录级隔离。
//!
//! 布局：`<repo>/.yanban-worktrees/run-<run_id>/<task_id>`，分支
//! `yanban/<run_id>/task-<task_id>`。创建幂等（已存在则复用），恢复安全。

use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};
use std::process::Command;

use super::handle::TaskId;

/// 一份 worktree 租约（持久化在 run.json 的 TaskNode 里）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct WorktreeLease {
    pub path: PathBuf,
    pub branch: String,
    pub base_commit: String,
    pub created_at_ms: u64,
    /// worker 日志目录（由 Orchestrator 指向 run 目录下的 workers/<task_id>/）。
    #[serde(default)]
    pub log_dir: PathBuf,
}

pub struct WorktreeManager {
    repo: PathBuf,
    base: String,
}

/// 运行一个 git 命令并返回 stdout（失败返回含 stderr 的 Err）。
fn git(cwd: &Path, args: &[&str]) -> Result<String, String> {
    let output = Command::new("git")
        .current_dir(cwd)
        .args(args)
        .output()
        .map_err(|e| format!("无法启动 git：{e}"))?;
    if !output.status.success() {
        return Err(format!(
            "git {} 失败：{}",
            args.join(" "),
            String::from_utf8_lossy(&output.stderr).trim()
        ));
    }
    Ok(String::from_utf8_lossy(&output.stdout).trim().to_string())
}

impl WorktreeManager {
    pub fn new(repo: impl Into<PathBuf>, base_commit: impl Into<String>) -> Self {
        WorktreeManager { repo: repo.into(), base: base_commit.into() }
    }

    pub fn repo(&self) -> &Path {
        &self.repo
    }

    /// worktree 根目录（便于清理/查看）。
    pub fn worktree_root(&self, run_id: &str) -> PathBuf {
        self.repo.join(".yanban-worktrees").join(format!("run-{run_id}"))
    }

    /// 确定性 lease 路径：`<repo>/.yanban-worktrees/run-<run_id>/<task_id>`。
    pub fn lease_path(&self, run_id: &str, task_id: TaskId) -> PathBuf {
        self.worktree_root(run_id).join(task_id.to_string())
    }

    /// 分支名：`yanban/<run_id>/task-<task_id>`。
    pub fn branch_name(run_id: &str, task_id: TaskId) -> String {
        format!("yanban/{run_id}/task-{task_id}")
    }

    fn branch_exists(&self, branch: &str) -> bool {
        Command::new("git")
            .current_dir(&self.repo)
            .args(["rev-parse", "--verify", "--quiet", &format!("refs/heads/{branch}")])
            .output()
            .map(|o| o.status.success())
            .unwrap_or(false)
    }

    /// 创建（或复用）task 的 worktree。
    ///
    /// `from_commit_or_branch`：依赖任务的合并点/分支或 run 的 base_commit；
    /// 传空串则用仓库当前 HEAD。已存在同路径 worktree 直接复用（幂等），
    /// 已存在同分支但路径丢失则 checkout 该分支。
    pub fn create(&self, run_id: &str, task_id: TaskId, from_commit_or_branch: &str) -> Result<WorktreeLease, String> {
        let path = self.lease_path(run_id, task_id);
        let branch = Self::branch_name(run_id, task_id);
        let base: &str = if from_commit_or_branch.trim().is_empty() {
            if self.base.trim().is_empty() {
                "HEAD"
            } else {
                self.base.as_str()
            }
        } else {
            from_commit_or_branch.trim()
        };
        let path_str = path.to_string_lossy().to_string();

        // 幂等复用：路径已存在且是有效 worktree。
        if path.exists() && path.join(".git").exists() {
            let commit = git(&path, &["rev-parse", "HEAD"]).unwrap_or_default();
            return Ok(WorktreeLease { path, branch, base_commit: commit, created_at_ms: now_ms(), log_dir: PathBuf::new() });
        }
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).map_err(|e| format!("创建 worktree 父目录失败：{e}"))?;
        }
        // 分支已存在 -> 直接 checkout 到新 worktree；否则 -b 新建。
        if self.branch_exists(&branch) {
            git(&self.repo, &["worktree", "add", &path_str, &branch])?;
        } else {
            git(&self.repo, &["worktree", "add", "-b", &branch, &path_str, base])?;
        }
        let commit = git(&path, &["rev-parse", "HEAD"]).unwrap_or_default();
        Ok(WorktreeLease { path, branch, base_commit: commit, created_at_ms: now_ms(), log_dir: PathBuf::new() })
    }

    /// 移除 worktree；`keep_branch=true` 保留分支（后续依赖可从该分支派生）。
    pub fn remove(&self, lease: &WorktreeLease, keep_branch: bool) -> Result<(), String> {
        let path_str = lease.path.to_string_lossy().to_string();
        // 强制移除（worker 可能留下未跟踪文件）。
        let _ = git(&self.repo, &["worktree", "remove", "--force", &path_str]);
        // 允许路径已被外部删除的情况：兜底 prune。
        let _ = git(&self.repo, &["worktree", "prune"]);
        if !keep_branch {
            let _ = git(&self.repo, &["branch", "-D", &lease.branch]);
        }
        Ok(())
    }

    /// 清理失效的 worktree 注册（指向已删除路径）。
    pub fn prune(&self) -> Result<(), String> {
        git(&self.repo, &["worktree", "prune"]).map(|_| ())
    }
}

fn now_ms() -> u64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn init_repo() -> PathBuf {
        let nanos = now_ms();
        let dir = std::env::temp_dir().join(format!("yanban-wt-{nanos}"));
        std::fs::create_dir_all(&dir).unwrap();
        let run = |args: &[&str]| {
            let ok = Command::new("git").current_dir(&dir).args(args).output().map(|o| o.status.success()).unwrap_or(false);
            assert!(ok, "git {:?} 失败", args);
        };
        run(&["init", "-q"]);
        run(&["config", "user.email", "t@t.com"]);
        run(&["config", "user.name", "T"]);
        std::fs::write(dir.join("a.txt"), "x").unwrap();
        run(&["add", "-A"]);
        run(&["commit", "-qm", "init"]);
        dir
    }

    #[test]
    fn lease_path_is_deterministic() {
        let wm = WorktreeManager::new("/repo", "base");
        let p = wm.lease_path("run-x", 2);
        assert!(p.ends_with("run-run-x/2") || p.ends_with("run-run-x\\2"));
        assert_eq!(WorktreeManager::branch_name("run-x", 2), "yanban/run-x/task-2");
    }

    #[test]
    fn create_and_remove_real_worktree() {
        let repo = init_repo();
        let wm = WorktreeManager::new(&repo, "");
        let lease = wm.create("run-t", 1, "").unwrap();
        assert!(lease.path.join(".git").exists());
        assert!(lease.path.join("a.txt").exists());
        // 幂等复用：再次创建同 path 返回同一路径。
        let again = wm.create("run-t", 1, "").unwrap();
        assert_eq!(again.path, lease.path);
        // worker 产物只落在 worktree，不污染主工作树。
        std::fs::write(lease.path.join("hello.txt"), "hi").unwrap();
        assert!(lease.path.join("hello.txt").exists());
        assert!(!repo.join("hello.txt").exists());
        wm.remove(&lease, false).unwrap();
        assert!(!lease.path.exists());
        let _ = std::fs::remove_dir_all(&repo);
    }
}
