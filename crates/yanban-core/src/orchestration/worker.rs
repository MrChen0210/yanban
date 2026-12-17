//! WorkerExecutor trait 与 WorkerHandle：持有子进程、日志流与退出状态。
//!
//! WorkerHandle 用后台线程把子进程 stdout 逐行读入通道，`try_recv_line` 把原始
//! NDJSON 行流式吐给窗口；`poll` 汇总退出码 / 最后消息 / git 改动，产出
//! `WorkerPoll::{Running,Done,Failed}`。子进程 stderr 落到 `<log>.stderr`。

use std::collections::VecDeque;
use std::fs::OpenOptions;
use std::io::{BufRead, BufReader, Write};
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::mpsc::{self, Receiver, TryRecvError};
use std::thread::JoinHandle;

use super::handle::{RunId, TaskId};
use super::run::{DoneStatus, TaskNode, WorkerDone};
use super::worktree::WorktreeLease;

/// worker 执行器：可注入（codex / 未来其它 CLI）。spawn 只负责拉起子进程。
pub trait WorkerExecutor: Send + Sync {
    fn spawn(&self, task: &TaskNode, lease: &WorktreeLease) -> Result<WorkerHandle, String>;
}

/// 一次轮询结果。
pub enum WorkerPoll {
    Running,
    Done(WorkerDone),
    Failed { reason: String },
}

/// 持有一个运行中的 worker。
pub struct WorkerHandle {
    pub run_id: RunId,
    pub task_id: TaskId,
    pub worktree: PathBuf,
    pub base_commit: String,
    pub log_ref: String,
    pub started_at_ms: u64,

    child: Child,
    stdin: Option<std::process::ChildStdin>,
    rx: Option<Receiver<String>>,
    reader: Option<JoinHandle<()>>,
    pending: VecDeque<String>,
    eof: bool,
    finished: bool,
    final_message: String,
    saw_turn_completed: bool,
    exit_code: Option<i32>,
    stderr_path: PathBuf,
}

impl WorkerHandle {
    /// 从已构建好的 Command 启动作业；stdout 走流式通道，stderr 落文件。
    pub fn spawn(
        run_id: &str,
        task: &TaskNode,
        lease: &WorktreeLease,
        log_path: PathBuf,
        mut command: Command,
    ) -> Result<WorkerHandle, String> {
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).map_err(|e| format!("创建日志目录失败：{e}"))?;
        }
        let stderr_path = log_path.with_extension("stderr");
        let stderr_file = OpenOptions::new()
            .create(true)
            .append(true)
            .open(&stderr_path)
            .map_err(|e| format!("打开 stderr 日志失败：{e}"))?;

        command.stdout(Stdio::piped()).stderr(Stdio::from(stderr_file)).stdin(Stdio::null());
        let mut child = command.spawn().map_err(|e| format!("启动 worker 子进程失败：{e}"))?;

        let stdout = child.stdout.take().ok_or("无法获取 worker stdout")?;
        let (tx, rx) = mpsc::channel::<String>();
        let log_for_thread = log_path.clone();
        let reader = std::thread::spawn(move || {
            let mut log = OpenOptions::new().create(true).append(true).open(&log_for_thread).ok();
            let reader = BufReader::new(stdout);
            for line in reader.lines() {
                match line {
                    Ok(l) => {
                        if let Some(f) = log.as_mut() {
                            let _ = f.write_all(l.as_bytes());
                            let _ = f.write_all(b"\n");
                            let _ = f.flush();
                        }
                        if tx.send(l).is_err() {
                            break;
                        }
                    }
                    Err(_) => break,
                }
            }
        });

        let log_ref = format!("workers/{}/log.ndjson", task.task_id);
        Ok(WorkerHandle {
            run_id: run_id.to_string(),
            task_id: task.task_id,
            worktree: lease.path.clone(),
            base_commit: lease.base_commit.clone(),
            log_ref,
            started_at_ms: now_ms(),
            child,
            stdin: None,
            rx: Some(rx),
            reader: Some(reader),
            pending: VecDeque::new(),
            eof: false,
            finished: false,
            final_message: String::new(),
            saw_turn_completed: false,
            exit_code: None,
            stderr_path,
        })
    }

    /// 从通道补充到 pending，并更新解析状态（最后消息 / turn 完成）。
    fn fill(&mut self) {
        if self.eof {
            return;
        }
        let mut collected: Vec<String> = Vec::new();
        let mut disconnected = false;
        if let Some(rx) = &self.rx {
            loop {
                match rx.try_recv() {
                    Ok(line) => collected.push(line),
                    Err(TryRecvError::Empty) => break,
                    Err(TryRecvError::Disconnected) => {
                        disconnected = true;
                        break;
                    }
                }
            }
        }
        for line in collected {
            self.ingest(&line);
            self.pending.push_back(line);
        }
        if disconnected {
            self.eof = true;
        }
    }

    /// 解析一行 NDJSON：抓取最终 agent_message 与 turn.completed；未知事件透传不 panic。
    fn ingest(&mut self, line: &str) {
        let Ok(value) = serde_json::from_str::<serde_json::Value>(line) else { return };
        let ty = value.get("type").and_then(|v| v.as_str()).unwrap_or("");
        match ty {
            "item.completed" => {
                if let Some(item) = value.get("item") {
                    let item_type = item.get("type").and_then(|v| v.as_str()).unwrap_or("");
                    if item_type == "agent_message" {
                        if let Some(text) = item.get("text").and_then(|v| v.as_str()) {
                            self.final_message = text.to_string();
                        }
                    }
                }
            }
            "turn.completed" => {
                self.saw_turn_completed = true;
            }
            // "turn.failed" / "error" / 其它未知事件：仅记录，不 panic。
            "turn.failed" => {
                if let Some(err) = value.get("error").and_then(|e| e.get("message")).and_then(|v| v.as_str()) {
                    self.final_message = err.to_string();
                }
            }
            _ => {}
        }
    }

    /// 取出一行原始 NDJSON（流给窗口）。无新行时返回 None。
    pub fn try_recv_line(&mut self) -> Option<String> {
        self.fill();
        self.pending.pop_front()
    }

    /// 轮询：Running 或一次性收敛到 Done/Failed（含 git 改动汇总）。
    pub fn poll(&mut self) -> Result<WorkerPoll, String> {
        self.fill();
        if self.finished {
            return Ok(WorkerPoll::Running);
        }
        // 进程可能已退出但 reader 尚未读到 EOF：优先 try_wait。
        match self.child.try_wait() {
            Ok(Some(status)) => {
                self.exit_code = status.code();
                return Ok(self.finalize());
            }
            Ok(None) => {}
            Err(e) => return Err(format!("轮询 worker 进程失败：{e}")),
        }
        if self.eof {
            // stdout 已 EOF：wait 收割退出码。
            let status = self.child.wait().map_err(|e| format!("等待 worker 退出失败：{e}"))?;
            self.exit_code = status.code();
            return Ok(self.finalize());
        }
        Ok(WorkerPoll::Running)
    }

    fn finalize(&mut self) -> WorkerPoll {
        self.finished = true;
        if let Some(handle) = self.reader.take() {
            let _ = handle.join();
        }
        self.fill();

        let (changed_files, commit) = self.git_summary();
        let stderr_tail = read_tail(&self.stderr_path, 1200);
        let ok = self.exit_code == Some(0) && (self.saw_turn_completed || !self.final_message.is_empty());

        let summary = if self.final_message.trim().is_empty() {
            if let Some(code) = self.exit_code {
                format!("worker 退出码 {code}")
            } else {
                "worker 结束（无最终消息）".to_string()
            }
        } else {
            truncate(&self.final_message, 4000)
        };

        if ok {
            WorkerPoll::Done(WorkerDone {
                run_id: self.run_id.clone(),
                task_id: self.task_id,
                status: DoneStatus::Ok,
                exit_code: self.exit_code,
                summary,
                commit,
                changed_files,
                log_ref: self.log_ref.clone(),
                reason: None,
                at_ms: now_ms(),
                verified: false,
            })
        } else {
            // 优先用 codex 的最终错误消息（turn.failed/agent_message），其次 stderr 尾部。
            let reason = if !self.final_message.trim().is_empty() {
                format!("退出码 {:?}：{}", self.exit_code, truncate(&self.final_message, 600))
            } else if !stderr_tail.trim().is_empty() {
                format!("退出码 {:?}：{}", self.exit_code, stderr_tail)
            } else {
                format!("退出码 {:?}，未收到 turn.completed", self.exit_code)
            };
            // 仍然返回一个 failed 型 WorkerDone 供 inbox 落地，但这里用 Failed 分支。
            let _ = WorkerDone {
                run_id: self.run_id.clone(),
                task_id: self.task_id,
                status: DoneStatus::Failed,
                exit_code: self.exit_code,
                summary,
                commit,
                changed_files,
                log_ref: self.log_ref.clone(),
                reason: Some(reason.clone()),
                at_ms: now_ms(),
                verified: false,
            };
            WorkerPoll::Failed { reason }
        }
    }

    /// 采集 worktree 的当前 HEAD 与未提交改动（真实读 git，不采信 worker 自述）。
    fn git_summary(&self) -> (Vec<String>, Option<String>) {
        let commit = Command::new("git")
            .current_dir(&self.worktree)
            .args(["rev-parse", "HEAD"])
            .output()
            .ok()
            .filter(|o| o.status.success())
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .filter(|s| !s.is_empty());
        let changed = Command::new("git")
            .current_dir(&self.worktree)
            .args(["status", "--porcelain"])
            .output()
            .ok()
            .filter(|o| o.status.success())
            .map(|o| {
                String::from_utf8_lossy(&o.stdout)
                    .lines()
                    .filter_map(|l| l.get(3..).map(|s| s.trim().to_string()))
                    .filter(|s| !s.is_empty())
                    .collect::<Vec<_>>()
            })
            .unwrap_or_default();
        (changed, commit)
    }

    /// 「寻址/追问」：一次性 codex exec 会话不支持中途 stdin 追加，显式报错。
    pub fn write_prompt(&mut self, _text: &str) -> Result<(), String> {
        if self.finished {
            return Err("worker 已结束，无法写入".into());
        }
        match self.stdin.as_mut() {
            Some(stdin) => {
                use std::io::Write as _;
                stdin.write_all(_text.as_bytes()).map_err(|e| format!("写入 worker stdin 失败：{e}"))?;
                stdin.write_all(b"\n").map_err(|e| format!("写入 worker stdin 失败：{e}"))?;
                Ok(())
            }
            None => Err("当前 worker 为一次性 codex exec 会话，不支持中途追加输入；如需继续请新建任务".into()),
        }
    }

    /// 立即杀掉子进程（取消/超时）。
    pub fn kill(&mut self) -> Result<(), String> {
        let _ = self.child.kill();
        let _ = self.child.wait();
        Ok(())
    }
}

fn now_ms() -> u64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}

fn truncate(text: &str, max: usize) -> String {
    if text.chars().count() <= max {
        text.to_string()
    } else {
        let truncated: String = text.chars().take(max).collect();
        format!("{truncated}…")
    }
}

/// 读取文件尾部 max 字节（stderr 证据）。
fn read_tail(path: &PathBuf, max: usize) -> String {
    let Ok(content) = std::fs::read_to_string(path) else { return String::new() };
    if content.len() <= max {
        content
    } else {
        content[content.len() - max..].to_string()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::orchestration::run::{Gate, TaskState, VerifyRule};
    use crate::orchestration::worktree::WorktreeLease;

    fn dummy_task(id: TaskId) -> TaskNode {
        TaskNode {
            task_id: id,
            run_id: "run-w".into(),
            title: "t".into(),
            prompt: "p".into(),
            depends_on: vec![],
            state: TaskState::Dispatched,
            gate: Gate::Auto,
            base_commit: String::new(),
            branch: String::new(),
            worktree: None,
            timeout_secs: 30,
            keep_worktree: false,
            result: None,
            verdict: None,
            dispatch_count: 1,
            gate_approved: None,
            verify: VerifyRule::NonEmptyCommit,
            created_at_ms: 0,
            updated_at_ms: 0,
        }
    }

    #[test]
    fn worker_handle_streams_and_reports_done() {
        let nanos = now_ms();
        let workdir = std::env::temp_dir().join(format!("yanban-worker-{nanos}"));
        std::fs::create_dir_all(&workdir).unwrap();
        let lease = WorktreeLease {
            path: workdir.clone(),
            branch: "b".into(),
            base_commit: "base".into(),
            created_at_ms: 0,
            log_dir: workdir.clone(),
        };
        // 用一个会打印两行 NDJSON 的 fixture 文件 + `cmd /C type`：验证流式 + 退出码解析。
        let fixture = workdir.join("fixture.ndjson");
        std::fs::write(
            &fixture,
            "{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"hello\"}}\n{\"type\":\"turn.completed\"}\n",
        )
        .unwrap();
        let mut cmd = Command::new("cmd");
        cmd.args(["/C", "type", &fixture.to_string_lossy().to_string()]);
        let log = workdir.join("log.ndjson");
        let mut handle = WorkerHandle::spawn("run-w", &dummy_task(1), &lease, log, cmd).unwrap();
        // 轮询直到结束。
        let mut status = None;
        for _ in 0..200 {
            while handle.try_recv_line().is_some() {}
            match handle.poll().unwrap() {
                WorkerPoll::Running => std::thread::sleep(std::time::Duration::from_millis(20)),
                other => {
                    status = Some(other);
                    break;
                }
            }
        }
        match status.expect("worker 未在超时内结束") {
            WorkerPoll::Done(done) => {
                assert_eq!(done.status, DoneStatus::Ok);
                assert!(done.summary.contains("hello"));
            }
            WorkerPoll::Failed { reason } => panic!("不应失败：{reason}"),
            WorkerPoll::Running => unreachable!(),
        }
        let _ = std::fs::remove_dir_all(&workdir);
    }
}
