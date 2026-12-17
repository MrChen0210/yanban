//! Orca 式 Rust 多 Agent 编排器。
//!
//! 中心化总控（Orchestrator 单点调度）+ 每 worker 独立 git worktree + 子进程
//! CLI（codex exec --json，NDJSON 流式）+ inbox 只追加 + 依赖 DAG 状态机 +
//! decision gate + 稳定句柄（worker-<run_id>-<task_id>）。
//!
//! 语义分层：Run（命名空间+收件箱）/ Task（工作项+DAG）/ Dispatch（一次尝试，
//! 完成权威）/ Message（inbox 邮件）/ Gate（阻塞式人审）。

pub mod codex_cli;
pub mod dispatch;
pub mod handle;
pub mod inbox;
pub mod run;
pub mod store;
pub mod worker;
pub mod worktree;

use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use std::time::Instant;

use serde::{Deserialize, Serialize};

pub use codex_cli::CodexCliExecutor;
pub use handle::{worker_window_label, AgentHandle, AgentKind, RunId, TaskId};
pub use inbox::{Inbox, Message, MessageKind};
pub use run::{
    default_timeout_secs, can_transition, DoneStatus, Gate, Run, RunStatus, TaskNode, TaskSpec,
    TaskState, Verdict, VerifyRule, WorkerDone,
};
pub use store::{git_head, RunStore};
pub use worker::{WorkerExecutor, WorkerHandle, WorkerPoll};
pub use worktree::{WorktreeLease, WorktreeManager};

pub(crate) fn now_ms() -> u64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}

/// 派发回执：句柄 + 是否复用了已有 worktree/进程。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct DispatchReceipt {
    pub handle: AgentHandle,
    pub task_id: TaskId,
    pub reused: bool,
}

/// inbox 分页。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct InboxPage {
    pub messages: Vec<Message>,
    pub cursor: u64,
}

/// Run 汇总结果（collect）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RunResult {
    pub run_id: RunId,
    pub status: String,
    pub passed: bool,
    pub tasks: Vec<TaskOutcome>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskOutcome {
    pub task_id: TaskId,
    pub title: String,
    pub state: String,
    pub verdict_passed: Option<bool>,
    pub summary: Option<String>,
}

/// 任务视图（UI 渲染用，序列化字符串状态避免前端枚举耦合）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskView {
    pub task_id: TaskId,
    pub title: String,
    pub prompt: String,
    pub depends_on: Vec<TaskId>,
    pub state: String,
    pub gate: String,
    pub base_commit: String,
    pub branch: String,
    pub worktree: Option<String>,
    pub timeout_secs: u64,
    pub keep_worktree: bool,
    pub dispatch_count: u32,
    pub exit_code: Option<i32>,
    pub commit: Option<String>,
    pub summary: Option<String>,
    pub reason: Option<String>,
    pub verdict_passed: Option<bool>,
    pub awaiting_gate: bool,
    pub window_label: String,
}

/// Run 视图。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RunView {
    pub run_id: RunId,
    pub goal: String,
    pub repo_root: String,
    pub base_commit: String,
    pub status: String,
    pub inbox_cursor: u64,
    pub tasks: Vec<TaskView>,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

impl RunView {
    pub fn from_run(run: &Run) -> Self {
        RunView {
            run_id: run.run_id.clone(),
            goal: run.goal.clone(),
            repo_root: run.repo_root.display().to_string(),
            base_commit: run.base_commit.clone(),
            status: run.status_str(),
            inbox_cursor: run.inbox_cursor,
            tasks: run.tasks.iter().map(task_view).collect(),
            created_at_ms: run.created_at_ms,
            updated_at_ms: run.updated_at_ms,
        }
    }
}

fn task_view(task: &TaskNode) -> TaskView {
    TaskView {
        task_id: task.task_id,
        title: task.title.clone(),
        prompt: task.prompt.clone(),
        depends_on: task.depends_on.clone(),
        state: task.state.key().to_string(),
        gate: match task.gate {
            Gate::Auto => "auto".to_string(),
            Gate::Manual => "manual".to_string(),
        },
        base_commit: task.base_commit.clone(),
        branch: task.branch.clone(),
        worktree: task.worktree.as_ref().map(|p| p.display().to_string()),
        timeout_secs: task.timeout_secs,
        keep_worktree: task.keep_worktree,
        dispatch_count: task.dispatch_count,
        exit_code: task.result.as_ref().and_then(|r| r.exit_code),
        commit: task.result.as_ref().and_then(|r| r.commit.clone()),
        summary: task.result.as_ref().map(|r| r.summary.clone()),
        reason: task.result.as_ref().and_then(|r| r.reason.clone()),
        verdict_passed: task.verdict.as_ref().map(|v| v.passed),
        awaiting_gate: task.awaiting_gate(),
        window_label: worker_window_label(&task.run_id, task.task_id),
    }
}

/// 调度事件（tick 返回，桌面据此开窗/流式/发通知）。
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum OrchEvent {
    Dispatched { handle: AgentHandle },
    Stream { run_id: RunId, task_id: TaskId, line: String },
    WorkerDone { run_id: RunId, task_id: TaskId, status: DoneStatus, exit_code: Option<i32>, reason: Option<String> },
    StateChanged { run_id: RunId, task_id: TaskId, state: String },
    RunUpdated { run_id: RunId, status: String },
}

/// 编排器内部可变状态（单写者，Mutex 保护）。
pub(crate) struct Inner {
    pub runs: HashMap<RunId, Run>,
    pub workers: HashMap<(RunId, TaskId), WorkerHandle>,
    pub deadlines: HashMap<(RunId, TaskId), Instant>,
}

/// 编排器门面。`WorkerExecutor` 可注入（默认 CodexCliExecutor）。
pub struct Orchestrator {
    pub(crate) store: RunStore,
    pub(crate) executor: Arc<dyn WorkerExecutor>,
    pub(crate) inner: Mutex<Inner>,
}

impl Orchestrator {
    /// 用默认 CodexCliExecutor 打开（data_dir = 用户数据目录根）。
    pub fn open(data_dir: impl Into<std::path::PathBuf>) -> std::io::Result<Self> {
        Self::open_with(data_dir, Arc::new(CodexCliExecutor::from_env()))
    }

    /// 注入自定义执行器（测试 / 未来其它 CLI）。
    pub fn open_with(
        data_dir: impl Into<std::path::PathBuf>,
        executor: Arc<dyn WorkerExecutor>,
    ) -> std::io::Result<Self> {
        let root = data_dir.into().join("orchestration-v1");
        let store = RunStore::open(root)?;
        Ok(Orchestrator {
            store,
            executor,
            inner: Mutex::new(Inner { runs: HashMap::new(), workers: HashMap::new(), deadlines: HashMap::new() }),
        })
    }

    pub fn store(&self) -> &RunStore {
        &self.store
    }

    /// 从磁盘加载（或复用缓存）某个 run。
    pub(crate) fn ensure_loaded(inner: &mut Inner, store: &RunStore, run_id: &str) -> Result<(), String> {
        if inner.runs.contains_key(run_id) {
            return Ok(());
        }
        let run = store.load(run_id).map_err(|e| format!("读取 run {run_id} 失败：{e}"))?;
        inner.runs.insert(run_id.to_string(), run);
        Ok(())
    }

    pub(crate) fn persist(inner: &mut Inner, store: &RunStore, run_id: &str) -> Result<(), String> {
        if let Some(run) = inner.runs.get(run_id) {
            store.save(run).map_err(|e| format!("保存 run {run_id} 失败：{e}"))?;
        }
        Ok(())
    }

    /// 创建 Run（读取 repo 当前 HEAD 作为 base_commit）。
    pub fn create_run(&self, goal: &str, repo_root: &std::path::Path) -> Result<RunView, String> {
        if goal.trim().is_empty() {
            return Err("Run 目标不能为空".into());
        }
        let head = git_head(repo_root);
        let mut inner = self.inner.lock().unwrap();
        let run = self
            .store
            .create_run(goal, repo_root, &head, now_ms())
            .map_err(|e| format!("创建 run 失败：{e}"))?;
        let view = RunView::from_run(&run);
        inner.runs.insert(run.run_id.clone(), run);
        Ok(view)
    }

    /// 追加任务。
    pub fn add_task(&self, run_id: &str, spec: TaskSpec) -> Result<TaskId, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = now_ms();
        let task_id = {
            let run = inner.runs.get_mut(run_id).unwrap();
            run.add_task(spec, now)?
        };
        {
            let run = inner.runs.get_mut(run_id).unwrap();
            run.resolve_ready(now);
            run.recompute_status(now);
        }
        Self::persist(&mut inner, &self.store, run_id)?;
        Ok(task_id)
    }

    /// 快照（只读，不推进状态机）。
    pub fn snapshot(&self, run_id: &str) -> Result<RunView, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        Ok(RunView::from_run(inner.runs.get(run_id).unwrap()))
    }

    /// 列出所有 run 的快照。
    pub fn list_runs(&self) -> Result<Vec<RunView>, String> {
        let ids = self.store.list().map_err(|e| format!("列出 run 失败：{e}"))?;
        let mut inner = self.inner.lock().unwrap();
        let mut out = Vec::new();
        for id in ids {
            Self::ensure_loaded(&mut inner, &self.store, &id)?;
            out.push(RunView::from_run(inner.runs.get(&id).unwrap()));
        }
        Ok(out)
    }

    /// 增量读 inbox：返回 `seq > cursor` 的消息与新 cursor。
    pub fn poll_inbox(&self, run_id: &str, cursor: u64) -> Result<(Vec<Message>, u64), String> {
        let inbox = self.store.inbox(run_id);
        let messages = inbox.read_from(cursor).map_err(|e| format!("读取 inbox 失败：{e}"))?;
        let new_cursor = messages.last().map(|m| m.seq).unwrap_or(cursor);
        // 记录 run.inbox_cursor（供 UI 展示），但消费权在调用方。
        let mut inner = self.inner.lock().unwrap();
        if let Ok(()) = Self::ensure_loaded(&mut inner, &self.store, run_id) {
            if let Some(run) = inner.runs.get_mut(run_id) {
                if new_cursor > run.inbox_cursor {
                    run.inbox_cursor = new_cursor;
                    let _ = Self::persist(&mut inner, &self.store, run_id);
                }
            }
        }
        Ok((messages, new_cursor))
    }

    /// 人工验收（V 层，确定性规则优先）。
    pub fn verify_task(&self, run_id: &str, task_id: TaskId) -> Result<Verdict, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = now_ms();
        let verdict = {
            let run = inner.runs.get(run_id).ok_or("run 不存在")?;
            let task = run.task(task_id).ok_or(format!("任务 {task_id} 不存在"))?;
            evaluate_verify(task, now)
        };
        if let Some(run) = inner.runs.get_mut(run_id) {
            if let Some(task) = run.task_mut(task_id) {
                task.verdict = Some(verdict.clone());
                task.updated_at_ms = now;
            }
            run.updated_at_ms = now;
        }
        Self::persist(&mut inner, &self.store, run_id)?;
        Ok(verdict)
    }

    /// 汇总结果。
    pub fn collect(&self, run_id: &str) -> Result<RunResult, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let run = inner.runs.get(run_id).ok_or("run 不存在")?;
        let tasks: Vec<TaskOutcome> = run
            .tasks
            .iter()
            .map(|t| TaskOutcome {
                task_id: t.task_id,
                title: t.title.clone(),
                state: t.state.key().to_string(),
                verdict_passed: t.verdict.as_ref().map(|v| v.passed),
                summary: t.result.as_ref().map(|r| r.summary.clone()),
            })
            .collect();
        let passed = !tasks.is_empty()
            && tasks.iter().all(|t| t.state == "done")
            && tasks.iter().all(|t| t.verdict_passed.unwrap_or(true));
        Ok(RunResult { run_id: run_id.to_string(), status: run.status_str(), passed, tasks })
    }

    /// 向运行中的 worker「寻址/追问」（一次性 codex exec 会返回显式错误）。
    pub fn send_to_worker(&self, run_id: &str, task_id: TaskId, text: &str) -> Result<(), String> {
        let mut inner = self.inner.lock().unwrap();
        match inner.workers.get_mut(&(run_id.to_string(), task_id)) {
            Some(handle) => handle.write_prompt(text),
            None => Err(format!("任务 {task_id} 当前没有运行中的 worker")),
        }
    }
}

/// 拼装稳定的 task prompt：固定前缀（run 目标/任务标题/约束）+ 依赖摘要（尾部）。
/// 前缀字节稳定，便于未来接 LLM 时复用与缓存。
pub fn build_task_prompt(run: &Run, task: &TaskNode) -> String {
    let mut out = String::new();
    out.push_str("# 研伴 worker 任务\n");
    out.push_str(&format!("Run 目标：{}\n", run.goal));
    out.push_str(&format!("任务：{}（#{}）\n", task.title, task.task_id));
    out.push_str("约束：仅在本 worktree 内修改文件；不要访问本目录之外的路径；完成后简要报告改动。\n");
    if !task.depends_on.is_empty() {
        out.push_str("依赖产物摘要：\n");
        for dep in &task.depends_on {
            if let Some(node) = run.task(*dep) {
                let summary = node
                    .result
                    .as_ref()
                    .map(|r| r.summary.clone())
                    .unwrap_or_else(|| "（无摘要）".to_string());
                out.push_str(&format!("- #{} {}：{}\n", dep, node.title, summary));
            }
        }
    }
    out.push_str("----\n");
    out.push_str(&task.prompt);
    out
}

/// 依据 VerifyRule 做确定性验收判定。
fn evaluate_verify(task: &TaskNode, now: u64) -> Verdict {
    let Some(worktree) = task.worktree.as_ref() else {
        return Verdict {
            passed: false,
            rule: "no_worktree".into(),
            detail: "任务尚无 worktree（未派发或已清理）".into(),
            verified_at_ms: now,
        };
    };
    match &task.verify_rule() {
        VerifyRule::FilesExist(files) => {
            let mut failures = Vec::new();
            for (path, contains) in files {
                let full = worktree.join(path);
                if !full.exists() {
                    failures.push(format!("缺少文件 {path}"));
                    continue;
                }
                if let Some(expected) = contains {
                    match std::fs::read_to_string(&full) {
                        Ok(content) => {
                            if !content.contains(expected) {
                                failures.push(format!("文件 {path} 未包含期望内容"));
                            }
                        }
                        Err(e) => failures.push(format!("读取 {path} 失败：{e}")),
                    }
                }
            }
            Verdict {
                passed: failures.is_empty(),
                rule: "files_exist".into(),
                detail: if failures.is_empty() { "所有期望文件存在且内容匹配".into() } else { failures.join("；") },
                verified_at_ms: now,
            }
        }
        VerifyRule::NonEmptyCommit => {
            let produced = task
                .result
                .as_ref()
                .map(|r| !r.changed_files.is_empty() || r.commit.as_deref().map(|c| c != task.base_commit).unwrap_or(false))
                .unwrap_or(false);
            Verdict {
                passed: produced,
                rule: "non_empty_commit".into(),
                detail: if produced { "worktree 产生改动/提交".into() } else { "worktree 无改动也无新提交".into() },
                verified_at_ms: now,
            }
        }
        VerifyRule::Manual => Verdict {
            passed: false,
            rule: "manual".into(),
            detail: "该任务声明为人工验收，需总控确认".into(),
            verified_at_ms: now,
        },
    }
}
