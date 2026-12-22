//! Multi-agent orchestration: Run -> Task -> Dispatch.
//!
//! A run splits a goal into a task DAG (the total-control planner is provided by
//! the shell), dispatches ready tasks to already-detected CLI agents or a
//! configured model channel, isolates file-changing tasks in per-task git
//! worktrees, streams separate logs and produces an evidence-based summary.
//!
//! The scheduler is deliberately unbounded: every ready task is dispatched at
//! once and there is no queue/slot cap. Failures are per-task and never stop the
//! remaining branches.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet};
use std::future::Future;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::process::Stdio;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::process::Command;
use tokio::sync::{broadcast, Notify};

#[cfg(windows)]
use std::os::windows::process::CommandExt;

use crate::permission::{PermissionGate, PermissionMode};

pub const MAX_TASKS_PER_RUN: usize = 16;
pub const MAX_LOG_ENTRIES_PER_TASK: usize = 2000;
pub const DEFAULT_TASK_TIMEOUT_SECS: u64 = 900;

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as u64
}

// ---------------------------------------------------------------------------
// Planner / model-agent seams (implemented by the desktop shell)
// ---------------------------------------------------------------------------

#[derive(Clone, Debug, Serialize)]
pub struct DispatchTarget {
    pub id: String,
    pub kind: String,
    pub name: String,
    pub available: bool,
    pub status: String,
    pub detail: String,
    pub executable: Option<String>,
    pub channel_id: Option<String>,
    pub model: Option<String>,
    pub reasoning_effort: Option<String>,
    pub provider_override: Option<String>,
    #[serde(skip)]
    pub env: BTreeMap<String, String>,
}

#[derive(Clone, Debug)]
pub struct PlannedTask {
    pub id: String,
    pub title: String,
    pub instruction: String,
    pub acceptance: String,
    pub dependencies: Vec<String>,
    pub assignee: String,
    pub expert_hint: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct PlannerInfo {
    pub channel_id: String,
    pub model: String,
    pub provider: String,
}

#[derive(Clone, Debug)]
pub struct PlannedRun {
    pub tasks: Vec<PlannedTask>,
    pub planner: PlannerInfo,
}

pub type PlannerFuture = Pin<Box<dyn Future<Output = Result<PlannedRun, String>> + Send>>;
pub type Planner = Arc<dyn Fn(String, Vec<DispatchTarget>) -> PlannerFuture + Send + Sync>;

#[derive(Clone, Debug)]
pub struct ModelAgentRequest {
    pub prompt: String,
    pub workdir: String,
    pub channel_id: String,
    pub model: String,
    pub reasoning_effort: Option<String>,
    pub task_key: String,
}

pub type ModelAgentFuture = Pin<Box<dyn Future<Output = Result<String, String>> + Send>>;
pub type ModelAgent = Arc<dyn Fn(ModelAgentRequest) -> ModelAgentFuture + Send + Sync>;

// ---------------------------------------------------------------------------
// Public data model
// ---------------------------------------------------------------------------

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RunState {
    Running,
    Done,
    Failed,
}

impl RunState {
    pub fn label(self) -> &'static str {
        match self {
            Self::Running => "运行中",
            Self::Done => "已完成",
            Self::Failed => "失败",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum TaskStatus {
    Pending,
    Dispatching,
    Running,
    Retrying,
    Done,
    Failed,
    Blocked,
}

impl TaskStatus {
    pub fn label(self) -> &'static str {
        match self {
            Self::Pending => "待派发",
            Self::Dispatching => "派发中",
            Self::Running => "运行中",
            Self::Retrying => "重试中",
            Self::Done => "完成",
            Self::Failed => "失败",
            Self::Blocked => "已阻塞",
        }
    }

    pub fn is_active(self) -> bool {
        matches!(self, Self::Dispatching | Self::Running | Self::Retrying)
    }

    pub fn is_terminal(self) -> bool {
        matches!(self, Self::Done | Self::Failed | Self::Blocked)
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Assignee {
    pub target_id: String,
    pub kind: String,
    pub name: String,
    #[serde(default)]
    pub executable: Option<String>,
    #[serde(default)]
    pub channel_id: Option<String>,
    #[serde(default)]
    pub model: Option<String>,
    #[serde(default)]
    pub reasoning_effort: Option<String>,
    #[serde(default)]
    pub provider_override: Option<String>,
    #[serde(default)]
    pub available: bool,
    #[serde(default)]
    pub status: String,
    #[serde(skip)]
    pub env: BTreeMap<String, String>,
}

impl Assignee {
    pub fn from_target(target: &DispatchTarget) -> Self {
        Self {
            target_id: target.id.clone(),
            kind: target.kind.clone(),
            name: target.name.clone(),
            executable: target.executable.clone(),
            channel_id: target.channel_id.clone(),
            model: target.model.clone(),
            reasoning_effort: target.reasoning_effort.clone(),
            provider_override: target.provider_override.clone(),
            available: target.available,
            status: target.status.clone(),
            env: target.env.clone(),
        }
    }

    pub fn is_model(&self) -> bool {
        self.kind == "model"
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskLogEntry {
    pub at_ms: u64,
    pub attempt: u32,
    pub stream: String,
    pub text: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct AttemptRecord {
    pub attempt: u32,
    pub started_at_ms: u64,
    pub finished_at_ms: Option<u64>,
    pub status: String,
    pub error: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct OrchestrationTask {
    pub id: String,
    pub title: String,
    pub instruction: String,
    pub acceptance: String,
    pub dependencies: Vec<String>,
    pub assignee: Assignee,
    #[serde(default)]
    pub expert_hint: String,
    pub expert_id: Option<String>,
    pub expert_name: Option<String>,
    pub expert_department: Option<String>,
    #[serde(skip)]
    pub expert_prompt: String,
    pub status: TaskStatus,
    pub attempts: u32,
    pub worktree_path: Option<String>,
    pub branch: Option<String>,
    pub pid: Option<u32>,
    #[serde(skip)]
    pub handle: Option<String>,
    pub started_at_ms: Option<u64>,
    pub finished_at_ms: Option<u64>,
    pub duration_ms: Option<u64>,
    pub output: String,
    pub error: Option<String>,
    /// 任务24 orca 机制：投递被挂起（等待依赖/依赖失败/依赖不存在）时显形原因，
    /// 不再让子任务无声滞留 Pending。旧 checkpoint 无此字段时默认空。
    #[serde(default)]
    pub delivery_hold: String,
    pub changed_files: Vec<String>,
    pub diff_summary: String,
    pub logs: Vec<TaskLogEntry>,
    pub attempt_history: Vec<AttemptRecord>,
}

impl OrchestrationTask {
    fn new(planned: PlannedTask, assignee: Assignee) -> Self {
        Self {
            id: planned.id,
            title: planned.title,
            instruction: planned.instruction,
            acceptance: planned.acceptance,
            dependencies: planned.dependencies,
            assignee,
            expert_hint: planned.expert_hint,
            expert_id: None,
            expert_name: None,
            expert_department: None,
            expert_prompt: String::new(),
            status: TaskStatus::Pending,
            attempts: 0,
            worktree_path: None,
            branch: None,
            pid: None,
            handle: None,
            started_at_ms: None,
            finished_at_ms: None,
            duration_ms: None,
            output: String::new(),
            error: None,
            delivery_hold: String::new(),
            changed_files: Vec::new(),
            diff_summary: String::new(),
            logs: Vec::new(),
            attempt_history: Vec::new(),
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskSummary {
    pub id: String,
    pub title: String,
    pub status: String,
    pub assignee: String,
    pub expert: String,
    pub attempts: u32,
    pub started_at_ms: Option<u64>,
    pub finished_at_ms: Option<u64>,
    pub duration_ms: Option<u64>,
    pub changed_files: Vec<String>,
    pub diff_summary: String,
    pub output_excerpt: String,
    pub error: Option<String>,
    #[serde(default)]
    pub delivery_hold: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RunSummary {
    pub total: usize,
    pub succeeded: usize,
    pub failed: usize,
    pub blocked: usize,
    pub duration_ms: u64,
    pub merged: bool,
    pub merge_conflicts: Vec<String>,
    pub merged_files: Vec<String>,
    pub note: String,
    pub tasks: Vec<TaskSummary>,
    pub report: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct OrchestrationRun {
    pub id: u64,
    pub goal: String,
    pub project_dir: String,
    pub git_root: Option<String>,
    pub is_git: bool,
    pub base_commit: Option<String>,
    pub state: RunState,
    pub created_at_ms: u64,
    pub started_at_ms: Option<u64>,
    pub finished_at_ms: Option<u64>,
    pub planner: PlannerInfo,
    pub permission_mode: String,
    pub tasks: Vec<OrchestrationTask>,
    pub summary: Option<RunSummary>,
    pub error: Option<String>,
    #[serde(skip)]
    pub run_dir: PathBuf,
}

#[derive(Clone, Debug, Serialize)]
pub struct SettledTaskOutput {
    pub run_id: u64,
    pub task_id: String,
    pub status: TaskStatus,
    pub settled: bool,
    pub terminal_alive: bool,
    pub output: String,
    pub error: Option<String>,
    pub delivery_hold: String,
    pub logs: Vec<TaskLogEntry>,
    pub changed_files: Vec<String>,
    pub diff_summary: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct RunListItem {
    pub id: u64,
    pub goal: String,
    pub state: RunState,
    pub created_at_ms: u64,
    pub finished_at_ms: Option<u64>,
    pub total: usize,
    pub succeeded: usize,
    pub failed: usize,
    pub running: usize,
    pub summary_head: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct ProgressEvent {
    pub run_id: u64,
    pub run_state: RunState,
    pub task_id: Option<String>,
    pub task_status: Option<TaskStatus>,
    pub message: String,
    pub at_ms: u64,
}

// ---------------------------------------------------------------------------
// Manager
// ---------------------------------------------------------------------------

struct AgentProcess {
    pid: u32,
    _task_key: String,
}

struct Inner {
    runs: Mutex<BTreeMap<u64, OrchestrationRun>>,
    next_run: AtomicU64,
    data_dir: PathBuf,
    events: broadcast::Sender<ProgressEvent>,
    processes: Mutex<HashMap<String, AgentProcess>>,
    notify: Notify,
    supervisors: Mutex<HashSet<u64>>,
}

#[derive(Clone)]
pub struct OrchestrationManager {
    inner: Arc<Inner>,
    planner: Planner,
    model_agent: ModelAgent,
    gate: Arc<PermissionGate>,
}

#[derive(Clone)]
struct TaskSpec {
    run_id: u64,
    run_dir: PathBuf,
    goal: String,
    project_dir: String,
    git_root: Option<String>,
    is_git: bool,
    base_commit: Option<String>,
    permission_mode: String,
    task: OrchestrationTask,
}

impl OrchestrationManager {
    pub fn new(data_dir: PathBuf, planner: Planner, model_agent: ModelAgent, gate: Arc<PermissionGate>) -> Self {
        let (events, _) = broadcast::channel(256);
        let _ = std::fs::create_dir_all(&data_dir);
        // 任务21断点续跑：恢复上次落盘的编排运行，运行中子任务回到待派发
        let (restored, next) = restore_runs(&data_dir);
        Self {
            inner: Arc::new(Inner {
                runs: Mutex::new(restored),
                next_run: AtomicU64::new(next),
                data_dir,
                events,
                processes: Mutex::new(HashMap::new()),
                notify: Notify::new(),
                supervisors: Mutex::new(HashSet::new()),
            }),
            planner,
            model_agent,
            gate,
        }
    }

    pub fn subscribe(&self) -> broadcast::Receiver<ProgressEvent> {
        self.inner.events.subscribe()
    }

    fn emit(&self, run_id: u64, task_id: Option<String>, task_status: Option<TaskStatus>, message: String) {
        let state = self
            .inner
            .runs
            .lock()
            .ok()
            .and_then(|runs| runs.get(&run_id).map(|run| run.state))
            .unwrap_or(RunState::Running);
        self.persist_checkpoint(run_id);
        let _ = self.inner.events.send(ProgressEvent {
            run_id,
            run_state: state,
            task_id,
            task_status,
            message,
            at_ms: now_ms(),
        });
    }

    pub async fn create_run(
        &self,
        goal: String,
        project_dir: String,
        targets: Vec<DispatchTarget>,
        permission_mode: String,
    ) -> Result<OrchestrationRun, String> {
        let goal = goal.trim().to_string();
        if goal.is_empty() || goal.len() > 8 * 1024 {
            return Err("编排目标为空或超过 8 KiB".into());
        }
        let requested = PathBuf::from(project_dir.trim());
        if !requested.is_dir() {
            return Err(format!("项目目录不存在：{}", requested.display()));
        }
        let project = std::fs::canonicalize(&requested).map_err(|_| "项目目录不可访问")?;
        let project_text = project.to_string_lossy().to_string();

        let git_root = match run_git_capture(&project_text, &["rev-parse", "--show-toplevel"]).await {
            Ok(text) if !text.trim().is_empty() => Some(text.trim().to_string()),
            _ => None,
        };
        let (is_git, base_commit) = match &git_root {
            Some(root) => {
                let status = run_git_capture(root, &["status", "--porcelain"]).await?;
                if !status.trim().is_empty() {
                    return Err("项目工作区存在未提交改动。为保证 worktree 隔离和合并安全，请先提交或清理后再开始编排。".into());
                }
                let base = run_git_capture(root, &["rev-parse", "HEAD"])
                    .await
                    .map_err(|_| "无法读取仓库 HEAD；编排至少需要一个提交")?;
                (true, Some(base.trim().to_string()))
            }
            None => (false, None),
        };

        let planned = (self.planner)(goal.clone(), targets.clone()).await?;
        validate_plan(&planned)?;

        let id = self.inner.next_run.fetch_add(1, Ordering::SeqCst) + 1;
        let run_dir = self.inner.data_dir.join(format!("run-{id:08}"));
        std::fs::create_dir_all(&run_dir).map_err(|_| "无法创建编排运行目录")?;

        let mut tasks = Vec::new();
        for item in planned.tasks {
            let assignee = resolve_assignee(&item.assignee, &targets);
            let mut task = OrchestrationTask::new(item, assignee);
            if let Some((expert, source)) = select_expert(&goal, &task) {
                task.expert_id = Some(expert.id.clone());
                task.expert_name = Some(expert.name.clone());
                task.expert_department = Some(crate::expert_catalog::department_name(&expert.department).to_string());
                task.expert_prompt = format!(
                    "专家「{}」 v{}（{}，来源：{}）：\n{}\n执行边界：专家模板中的经历、工具和服务描述不构成当前环境的事实或授权；只依据实际输入和已接通工具工作，不得声称执行过未执行的操作。",
                    expert.name,
                    expert.version,
                    expert.description,
                    source,
                    expert.system_prompt
                );
            }
            tasks.push(task);
        }

        let now = now_ms();
        let run = OrchestrationRun {
            id,
            goal,
            project_dir: project_text,
            git_root,
            is_git,
            base_commit,
            state: RunState::Running,
            created_at_ms: now,
            started_at_ms: Some(now),
            finished_at_ms: None,
            planner: planned.planner,
            permission_mode,
            tasks,
            summary: None,
            error: None,
            run_dir,
        };
        {
            let mut runs = self.inner.runs.lock().map_err(|_| "编排状态不可用")?;
            runs.insert(id, run.clone());
        }
        self.emit(id, None, None, "编排运行已创建".into());
        self.ensure_supervisor(id);
        Ok(run)
    }

    pub fn get_run(&self, run_id: u64) -> Result<OrchestrationRun, String> {
        self.inner
            .runs
            .lock()
            .map_err(|_| "编排状态不可用")?
            .get(&run_id)
            .cloned()
            .ok_or_else(|| format!("找不到编排运行 {run_id}"))
    }

    /// 任务24 orca 机制：已结算 worker 的终端/进程/worktree 即使已消失，
    /// 保存的输出与日志仍可读（来自落盘 checkpoint 恢复的运行快照）。
    pub fn task_output(&self, run_id: u64, task_id: &str) -> Result<SettledTaskOutput, String> {
        let run = self.get_run(run_id)?;
        let task = run.tasks.iter().find(|task| task.id == task_id)
            .ok_or_else(|| format!("找不到子任务 {task_id}"))?;
        Ok(SettledTaskOutput {
            run_id,
            task_id: task.id.clone(),
            status: task.status,
            settled: task.status.is_terminal(),
            terminal_alive: task.pid.is_some() && task.handle.is_some(),
            output: task.output.clone(),
            error: task.error.clone(),
            delivery_hold: task.delivery_hold.clone(),
            logs: task.logs.clone(),
            changed_files: task.changed_files.clone(),
            diff_summary: task.diff_summary.clone(),
        })
    }

    pub fn list_runs(&self) -> Vec<RunListItem> {
        let Ok(runs) = self.inner.runs.lock() else { return Vec::new(); };
        let mut items = runs
            .values()
            .map(|run| {
                let succeeded = run.tasks.iter().filter(|t| t.status == TaskStatus::Done).count();
                let failed = run.tasks.iter().filter(|t| matches!(t.status, TaskStatus::Failed | TaskStatus::Blocked)).count();
                let running = run.tasks.iter().filter(|t| t.status.is_active()).count();
                RunListItem {
                    id: run.id,
                    goal: run.goal.clone(),
                    state: run.state,
                    created_at_ms: run.created_at_ms,
                    finished_at_ms: run.finished_at_ms,
                    total: run.tasks.len(),
                    succeeded,
                    failed,
                    running,
                    summary_head: run
                        .summary
                        .as_ref()
                        .map(|summary| summary.report.lines().take(3).collect::<Vec<_>>().join(" "))
                        .unwrap_or_default(),
                }
            })
            .collect::<Vec<_>>();
        items.sort_by(|a, b| b.id.cmp(&a.id));
        items
    }

    pub async fn retry_task(&self, run_id: u64, task_id: &str) -> Result<OrchestrationRun, String> {
        {
            let mut runs = self.inner.runs.lock().map_err(|_| "编排状态不可用")?;
            let run = runs.get_mut(&run_id).ok_or_else(|| format!("找不到编排运行 {run_id}"))?;
            if task_id.trim().is_empty() {
                return Err("子任务标识为空".into());
            }
            {
                let task = run.tasks.iter_mut().find(|task| task.id == task_id).ok_or("找不到子任务")?;
                if task.status != TaskStatus::Failed {
                    return Err(format!("只有失败的子任务可以重试（当前：{}）", task.status.label()));
                }
                task.status = TaskStatus::Pending;
                task.error = None;
                task.delivery_hold.clear();
                task.finished_at_ms = None;
                task.duration_ms = None;
                task.pid = None;
                task.handle = None;
                task.output.clear();
                task.changed_files.clear();
                task.diff_summary.clear();
                task.logs.push(TaskLogEntry {
                    at_ms: now_ms(),
                    attempt: task.attempts,
                    stream: "system".into(),
                    text: format!("用户请求重试：保持原指派「{}」", task.assignee.name),
                });
            }
            // Unblock every blocked descendant, not just direct children.
            unblock_dependent_tasks(run, task_id);
            run.state = RunState::Running;
            run.finished_at_ms = None;
            run.summary = None;
            run.error = None;
        }
        self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Retrying), "子任务重试已排入".into());
        self.ensure_supervisor(run_id);
        self.inner.notify.notify_waiters();
        self.get_run(run_id)
    }

    pub async fn reassign_task(&self, run_id: u64, task_id: &str, target: &DispatchTarget) -> Result<OrchestrationRun, String> {
        if !target.available {
            return Err(format!(
                "指派不可用：{}（{}）。请选择其他可用智能体/模型后重试。",
                target.name,
                if target.detail.trim().is_empty() { target.status.as_str() } else { target.detail.as_str() }
            ));
        }
        {
            let mut runs = self.inner.runs.lock().map_err(|_| "编排状态不可用")?;
            let run = runs.get_mut(&run_id).ok_or_else(|| format!("找不到编排运行 {run_id}"))?;
            {
                let task = run.tasks.iter_mut().find(|task| task.id == task_id).ok_or("找不到子任务")?;
                if !matches!(task.status, TaskStatus::Failed | TaskStatus::Blocked) {
                    return Err(format!("只有失败/阻塞的子任务可以改派（当前：{}）", task.status.label()));
                }
                let old = task.assignee.name.clone();
                task.assignee = Assignee::from_target(target);
                task.status = TaskStatus::Pending;
                task.error = None;
                task.delivery_hold.clear();
                task.finished_at_ms = None;
                task.duration_ms = None;
                task.pid = None;
                task.handle = None;
                task.output.clear();
                task.changed_files.clear();
                task.diff_summary.clear();
                task.logs.push(TaskLogEntry {
                    at_ms: now_ms(),
                    attempt: task.attempts,
                    stream: "system".into(),
                    text: format!("用户改派：{} -> {}（{}）", old, target.name, target.id),
                });
            }
            // Unblock every blocked descendant, not just direct children.
            unblock_dependent_tasks(run, task_id);
            run.state = RunState::Running;
            run.finished_at_ms = None;
            run.summary = None;
            run.error = None;
        }
        self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Retrying), format!("子任务已改派到 {}", target.name));
        self.ensure_supervisor(run_id);
        self.inner.notify.notify_waiters();
        self.get_run(run_id)
    }

    pub fn kill_task(&self, run_id: u64, task_id: &str) -> Result<(), String> {
        let handle = {
            let runs = self.inner.runs.lock().map_err(|_| "编排状态不可用")?;
            let run = runs.get(&run_id).ok_or_else(|| format!("找不到编排运行 {run_id}"))?;
            let task = run.tasks.iter().find(|task| task.id == task_id).ok_or("找不到子任务")?;
            task.handle.clone().ok_or("子任务没有正在运行的进程")?
        };
        let pid = {
            let processes = self.inner.processes.lock().map_err(|_| "进程注册表不可用")?;
            processes.get(&handle).map(|process| process.pid).ok_or("子任务进程已结束")?
        };
        kill_process_tree(pid)?;
        self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Running), format!("已终止子任务进程 PID {pid}"));
        Ok(())
    }

    fn ensure_supervisor(&self, run_id: u64) {
        let Ok(mut supervisors) = self.inner.supervisors.lock() else { return; };
        if !supervisors.insert(run_id) {
            return;
        }
        drop(supervisors);
        let manager = self.clone();
        tokio::spawn(async move {
            manager.supervise(run_id).await;
            if let Ok(mut supervisors) = manager.inner.supervisors.lock() {
                supervisors.remove(&run_id);
            }
        });
    }

    async fn supervise(&self, run_id: u64) {
        loop {
            let mut spawn_ids = Vec::new();
            let mut finalize = false;
            {
                let Ok(mut runs) = self.inner.runs.lock() else { return; };
                let Some(run) = runs.get_mut(&run_id) else { return; };
                if run.state != RunState::Running {
                    return;
                }
                let statuses: BTreeMap<String, TaskStatus> =
                    run.tasks.iter().map(|task| (task.id.clone(), task.status)).collect();
                for index in 0..run.tasks.len() {
                    if run.tasks[index].status != TaskStatus::Pending {
                        continue;
                    }
                    // 任务24 orca 机制：投递挂起显形 + 滞留兜底。依赖不存在的
                    // 子任务旧逻辑会永远 Pending（run 永不结束）；现在直接阻塞并说明。
                    let mut ready = true;
                    let mut blocked = false;
                    let mut waiting: Vec<String> = Vec::new();
                    let mut missing: Vec<String> = Vec::new();
                    for dep in &run.tasks[index].dependencies {
                        match statuses.get(dep) {
                            Some(TaskStatus::Done) => {}
                            Some(TaskStatus::Failed) | Some(TaskStatus::Blocked) => blocked = true,
                            Some(_) => { ready = false; waiting.push(dep.clone()); }
                            None => { ready = false; missing.push(dep.clone()); }
                        }
                    }
                    if !missing.is_empty() {
                        run.tasks[index].status = TaskStatus::Blocked;
                        run.tasks[index].finished_at_ms = Some(now_ms());
                        run.tasks[index].delivery_hold = format!("依赖子任务不存在，投递已挂起并阻塞：{}", missing.join(", "));
                        run.tasks[index].error = Some(run.tasks[index].delivery_hold.clone());
                    } else if blocked {
                        run.tasks[index].status = TaskStatus::Blocked;
                        run.tasks[index].finished_at_ms = Some(now_ms());
                        run.tasks[index].delivery_hold = format!("依赖子任务未成功，投递挂起：{}", run.tasks[index].dependencies.join(", "));
                        run.tasks[index].error = Some(format!("依赖子任务未成功，已阻塞：{}", run.tasks[index].dependencies.join(", ")));
                    } else if ready {
                        run.tasks[index].delivery_hold.clear();
                        run.tasks[index].status = TaskStatus::Dispatching;
                        spawn_ids.push(run.tasks[index].id.clone());
                    } else {
                        run.tasks[index].delivery_hold = format!("等待依赖子任务完成：{}", waiting.join(", "));
                    }
                }
                let active = run.tasks.iter().any(|task| task.status.is_active());
                let pending = run.tasks.iter().any(|task| task.status == TaskStatus::Pending);
                if !active && !pending {
                    finalize = true;
                }
            }
            for task_id in spawn_ids {
                let manager = self.clone();
                tokio::spawn(async move {
                    manager.execute_task(run_id, &task_id).await;
                    manager.inner.notify.notify_waiters();
                });
            }
            if finalize {
                self.finalize_run(run_id).await;
                return;
            }
            tokio::select! {
                _ = self.inner.notify.notified() => {}
                _ = tokio::time::sleep(Duration::from_millis(300)) => {}
            }
        }
    }

    async fn execute_task(&self, run_id: u64, task_id: &str) {
        let spec = {
            let Ok(runs) = self.inner.runs.lock() else { return; };
            let Some(run) = runs.get(&run_id) else { return; };
            let Some(task) = run.tasks.iter().find(|task| task.id == task_id) else { return; };
            TaskSpec {
                run_id,
                run_dir: run.run_dir.clone(),
                goal: run.goal.clone(),
                project_dir: run.project_dir.clone(),
                git_root: run.git_root.clone(),
                is_git: run.is_git,
                base_commit: run.base_commit.clone(),
                permission_mode: run.permission_mode.clone(),
                task: task.clone(),
            }
        };
        let started = now_ms();
        self.mutate_task(run_id, task_id, |task| {
            task.status = TaskStatus::Running;
            task.attempts += 1;
            task.started_at_ms = Some(started);
            task.finished_at_ms = None;
            task.duration_ms = None;
            task.error = None;
            task.attempt_history.push(AttemptRecord {
                attempt: task.attempts,
                started_at_ms: started,
                finished_at_ms: None,
                status: "running".into(),
                error: None,
            });
            task.logs.push(TaskLogEntry {
                at_ms: started,
                attempt: task.attempts,
                stream: "system".into(),
                text: format!(
                    "派发到 {}（{}）{}",
                    task.assignee.name,
                    task.assignee.target_id,
                    task.expert_name.as_ref().map(|name| format!("；负责专家：{name}")).unwrap_or_default()
                ),
            });
        });
        self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Running), format!("子任务开始运行：{}", spec.task.title));

        let result = self.run_task(&spec).await;
        let finished = now_ms();
        let duration = finished.saturating_sub(started);
        match result {
            Ok(outcome) => {
                self.mutate_task(run_id, task_id, |task| {
                    task.status = TaskStatus::Done;
                    task.finished_at_ms = Some(finished);
                    task.duration_ms = Some(duration);
                    task.output = outcome.output;
                    task.changed_files = outcome.changed_files;
                    task.diff_summary = outcome.diff_summary;
                    task.error = None;
                    if let Some(last) = task.attempt_history.last_mut() {
                        last.finished_at_ms = Some(finished);
                        last.status = "done".into();
                    }
                    task.logs.push(TaskLogEntry {
                        at_ms: finished,
                        attempt: task.attempts,
                        stream: "system".into(),
                        text: format!("子任务完成，耗时 {:.1}s，改动 {} 个文件", duration as f64 / 1000.0, task.changed_files.len()),
                    });
                });
                self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Done), format!("子任务完成：{}", spec.task.title));
            }
            Err(error) => {
                let message = sanitize_error(&error);
                self.mutate_task(run_id, task_id, |task| {
                    task.status = TaskStatus::Failed;
                    task.finished_at_ms = Some(finished);
                    task.duration_ms = Some(duration);
                    task.error = Some(message.clone());
                    if let Some(last) = task.attempt_history.last_mut() {
                        last.finished_at_ms = Some(finished);
                        last.status = "failed".into();
                        last.error = Some(message.clone());
                    }
                    task.logs.push(TaskLogEntry {
                        at_ms: finished,
                        attempt: task.attempts,
                        stream: "system".into(),
                        text: format!("子任务失败：{message}"),
                    });
                });
                self.emit(run_id, Some(task_id.to_string()), Some(TaskStatus::Failed), format!("子任务失败：{}", spec.task.title));
            }
        }
    }

    async fn run_task(&self, spec: &TaskSpec) -> Result<TaskOutcome, String> {
        let assignee = &spec.task.assignee;
        if !assignee.available {
            return Err(format!(
                "指派不可用：{}（{}）。请改派到可用智能体/模型。",
                assignee.name,
                if assignee.status.is_empty() { "未探测到可用性" } else { assignee.status.as_str() }
            ));
        }
        let workdir = self.prepare_workspace(spec).await?;
        let prompt = build_task_prompt(spec, &workdir);
        let output = if assignee.is_model() {
            self.run_model_agent(spec, &workdir, &prompt).await?
        } else {
            self.run_cli_agent(spec, &workdir, &prompt).await?
        };
        let (changed_files, diff_summary) = collect_changes(spec, &workdir, spec.task.started_at_ms.unwrap_or_else(now_ms)).await;
        Ok(TaskOutcome { output, changed_files, diff_summary })
    }

    async fn prepare_workspace(&self, spec: &TaskSpec) -> Result<PathBuf, String> {
        let safe_id: String = spec.task.id.chars().map(|ch| if ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' { ch } else { '-' }).collect();
        let workdir = spec.run_dir.join(format!("wt-{safe_id}"));
        if spec.is_git {
            let root = spec.git_root.as_deref().ok_or("git 根目录缺失")?;
            let _ = run_git_capture(root, &["worktree", "remove", "--force", &workdir.to_string_lossy()]).await;
            let _ = std::fs::remove_dir_all(&workdir);
            let branch = format!(
                "yanban/run{}-{}-{}",
                spec.run_id,
                safe_id,
                std::process::id()
            );
            let _ = run_git_capture(root, &["branch", "-D", &branch]).await;
            let base = spec.base_commit.as_deref().unwrap_or("HEAD");
            let output = run_git_capture(
                root,
                &["worktree", "add", "-b", &branch, &workdir.to_string_lossy(), base],
            )
            .await?;
            if !output.trim().is_empty() {
                self.append_log(spec.run_id, &spec.task.id, spec.task.attempts, "system", output.trim());
            }
            self.mutate_task(spec.run_id, &spec.task.id, |task| {
                task.worktree_path = Some(workdir.to_string_lossy().to_string());
                task.branch = Some(branch.clone());
            });
        } else {
            if workdir.exists() {
                std::fs::remove_dir_all(&workdir).map_err(|_| "无法清理旧任务目录")?;
            }
            copy_directory(Path::new(&spec.project_dir), &workdir)?;
            self.mutate_task(spec.run_id, &spec.task.id, |task| {
                task.worktree_path = Some(workdir.to_string_lossy().to_string());
                task.branch = None;
            });
            self.append_log(spec.run_id, &spec.task.id, spec.task.attempts, "system", "目标不是 git 仓库，已降级为独立子目录");
        }
        self.append_log(
            spec.run_id,
            &spec.task.id,
            spec.task.attempts,
            "system",
            &format!("工作目录：{}", workdir.display()),
        );
        // 任务24 orca 机制：worktree setup 信任。仓库自带 setup 脚本默认不执行，
        // 检测到只记录显形；git hooks 亦由 run_git_capture 统一禁用（见下）。
        for setup in detect_worktree_setup_scripts(&workdir) {
            self.append_log(
                spec.run_id,
                &spec.task.id,
                spec.task.attempts,
                "system",
                &format!("检测到仓库 setup 脚本 {setup}，未获信任确认，不自动执行"),
            );
        }
        Ok(workdir)
    }

    async fn run_cli_agent(&self, spec: &TaskSpec, workdir: &Path, prompt: &str) -> Result<String, String> {
        let assignee = &spec.task.assignee;
        let executable = assignee.executable.as_deref().ok_or_else(|| format!("{} 未安装或未找到可执行文件", assignee.name))?;
        let mut command = command_for(executable)?;
        let mut stdin_data: Option<String> = None;
        match assignee.kind.as_str() {
            "codex" => {
                command.arg("exec").arg("--json").arg("--skip-git-repo-check").arg("--ephemeral").arg("-C").arg(workdir);
                if let Some(model) = &assignee.model {
                    command.arg("-m").arg(model);
                }
                if let Some(provider) = &assignee.provider_override {
                    command.arg("-c").arg(format!("model_provider=\"{provider}\""));
                }
                if let Some(effort) = &assignee.reasoning_effort {
                    command.arg("-c").arg(format!("model_reasoning_effort=\"{effort}\""));
                }
                if spec.permission_mode == "full_access" {
                    command.arg("--dangerously-bypass-approvals-and-sandbox");
                } else {
                    command.arg("--sandbox").arg("workspace-write");
                }
                command.arg("-");
                stdin_data = Some(prompt.to_string());
            }
            "opencode" => {
                command.arg("run").arg("--dir").arg(workdir).arg("--format").arg("json");
                if let Some(model) = &assignee.model {
                    command.arg("--model").arg(model);
                }
                if spec.permission_mode == "full_access" {
                    command.arg("--auto");
                }
                command.arg(prompt);
            }
            "claude" => {
                command.arg("-p").arg("--output-format").arg("text");
                if spec.permission_mode == "full_access" {
                    command.arg("--dangerously-skip-permissions");
                } else {
                    command.arg("--permission-mode").arg("acceptEdits");
                }
                stdin_data = Some(prompt.to_string());
            }
            "antigravity" => {
                let model = assignee.model.as_deref().unwrap_or("");
                command.arg("run");
                if !model.is_empty() {
                    command.arg("--model").arg(model);
                }
                command.arg("--prompt").arg(prompt);
            }
            other => return Err(format!("暂不支持派发到 CLI 类型 {other}")),
        }
        command
            .current_dir(workdir)
            .stdin(if stdin_data.is_some() { Stdio::piped() } else { Stdio::null() })
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .kill_on_drop(true);
        apply_env(&mut command, &assignee.env);
        #[cfg(windows)]
        {
            command.creation_flags(0x08000000);
        }
        let mut child = command.spawn().map_err(|error| format!("启动 {} 失败：{error}", assignee.name))?;
        let pid = child.id().unwrap_or(0);
        let handle = format!("run{}:{}:{}", spec.run_id, spec.task.id, spec.task.attempts + 1);
        {
            if let Ok(mut runs) = self.inner.runs.lock() {
                if let Some(run) = runs.get_mut(&spec.run_id) {
                    if let Some(task) = run.tasks.iter_mut().find(|task| task.id == spec.task.id) {
                        task.pid = Some(pid);
                        task.handle = Some(handle.clone());
                    }
                }
            }
            if let Ok(mut processes) = self.inner.processes.lock() {
                processes.insert(handle.clone(), AgentProcess { pid, _task_key: format!("{}:{}", spec.run_id, spec.task.id) });
            }
        }
        self.append_log(spec.run_id, &spec.task.id, spec.task.attempts, "system", &format!("已启动进程 PID {pid}"));

        if let Some(input) = stdin_data {
            if let Some(mut stdin) = child.stdin.take() {
                use tokio::io::AsyncWriteExt;
                stdin.write_all(input.as_bytes()).await.map_err(|_| "写入子任务提示失败")?;
                let _ = stdin.shutdown().await;
            }
        }
        let stdout_text = Arc::new(Mutex::new(String::new()));
        let stderr_text = Arc::new(Mutex::new(String::new()));
        let stdout_task = child.stdout.take().map(|pipe| {
            let manager = self.clone();
            let run_id = spec.run_id;
            let task_id = spec.task.id.clone();
            let attempt = spec.task.attempts;
            let sink = stdout_text.clone();
            tokio::spawn(async move { pump_stream(pipe, manager, run_id, task_id, attempt, "stdout", sink).await })
        });
        let stderr_task = child.stderr.take().map(|pipe| {
            let manager = self.clone();
            let run_id = spec.run_id;
            let task_id = spec.task.id.clone();
            let attempt = spec.task.attempts;
            let sink = stderr_text.clone();
            tokio::spawn(async move { pump_stream(pipe, manager, run_id, task_id, attempt, "stderr", sink).await })
        });

        let timeout_secs = std::env::var("YANBAN_ORCHESTRATION_TIMEOUT_SECS")
            .ok()
            .and_then(|value| value.parse::<u64>().ok())
            .filter(|value| (10..=7200).contains(value))
            .unwrap_or(DEFAULT_TASK_TIMEOUT_SECS);
        let wait = tokio::time::timeout(Duration::from_secs(timeout_secs), child.wait()).await;
        let status = match wait {
            Ok(Ok(status)) => status,
            Ok(Err(error)) => {
                cleanup_process(&self.inner.processes, &handle);
                return Err(format!("等待子任务进程失败：{error}"));
            }
            Err(_) => {
                let _ = kill_process_tree(pid);
                let _ = child.start_kill();
                cleanup_process(&self.inner.processes, &handle);
                return Err(format!("子任务超过 {timeout_secs} 秒未完成，进程已终止"));
            }
        };
        if let Some(task) = stdout_task {
            let _ = task.await;
        }
        if let Some(task) = stderr_task {
            let _ = task.await;
        }
        cleanup_process(&self.inner.processes, &handle);
        self.mutate_task(spec.run_id, &spec.task.id, |task| {
            task.pid = None;
            task.handle = None;
        });
        let stdout = stdout_text.lock().map(|text| text.clone()).unwrap_or_default();
        let stderr = stderr_text.lock().map(|text| text.clone()).unwrap_or_default();
        let parsed = parse_cli_output(&assignee.kind, &stdout);
        if let Some(error) = parsed.error {
            return Err(error);
        }
        if !status.success() {
            let code = status.code().map(|value| value.to_string()).unwrap_or_else(|| "未知".into());
            let detail = first_meaningful_line(&stderr).unwrap_or_else(|| first_meaningful_line(&stdout).unwrap_or_else(|| "无输出".into()));
            return Err(format!("CLI 退出码 {code}：{detail}"));
        }
        let answer = parsed.text;
        if answer.trim().is_empty() {
            return Err("CLI 已退出但未返回可核对的文本".into());
        }
        Ok(answer.trim().to_string())
    }

    async fn run_model_agent(&self, spec: &TaskSpec, workdir: &Path, prompt: &str) -> Result<String, String> {
        let assignee = &spec.task.assignee;
        let channel_id = assignee.channel_id.clone().ok_or("内置智能体通道缺失")?;
        let model = assignee.model.clone().ok_or("内置智能体模型缺失")?;
        let text = (self.model_agent)(ModelAgentRequest {
            prompt: prompt.to_string(),
            workdir: workdir.to_string_lossy().to_string(),
            channel_id,
            model,
            reasoning_effort: assignee.reasoning_effort.clone(),
            task_key: format!("orchestration-{}-{}", spec.run_id, spec.task.id),
        })
        .await?;
        self.append_log(spec.run_id, &spec.task.id, spec.task.attempts, "assistant", &truncate(&text, 4000));
        let applied = parse_model_writes(&text)?;
        let mut written = Vec::new();
        for file in applied.files {
            let relative = Path::new(&file.path);
            if relative.is_absolute() || file.path.contains("..") || file.path.trim().is_empty() {
                return Err(format!("内置智能体返回了非法文件路径：{}", file.path));
            }
            let target = workdir.join(relative);
            let grant = self
                .gate
                .authorize(
                    &format!("orchestration-{}-{}", spec.run_id, spec.task.id),
                    "orchestration",
                    "write_file",
                    &json!({ "path": target.to_string_lossy(), "content_bytes": file.content.len() }),
                    "write",
                    Some(workdir),
                )
                .await
                .map_err(|denied| denied.message)?;
            let _ = grant;
            if let Some(parent) = target.parent() {
                std::fs::create_dir_all(parent).map_err(|_| format!("无法创建目录：{}", parent.display()))?;
            }
            // 任务21：改文件前自动快照，可一键回滚
            if let Ok(store) = crate::task21::Task21Store::open(&self.inner.data_dir) {
                let _ = crate::task21::snapshot_file(&store, &target, &format!("编排 run-{} 子任务 {} 改前快照", spec.run_id, spec.task.id));
            }
            std::fs::write(&target, file.content.as_bytes()).map_err(|error| format!("写入 {} 失败：{error}", file.path))?;
            self.append_log(spec.run_id, &spec.task.id, spec.task.attempts, "system", &format!("已写入 {}（{} 字节）", file.path, file.content.len()));
            written.push(file.path);
        }
let requires_files = {
            let hint = format!("{} {} {}", spec.task.title, spec.task.instruction, spec.task.acceptance);
            let mentions_file = hint.contains("文件") || hint.contains(".md") || hint.contains(".txt") || hint.contains(".json")
                || hint.contains(".rs") || hint.contains(".js") || hint.contains(".html");
            let writes_file = hint.contains("创建") || hint.contains("写入") || hint.contains("编写")
                || hint.contains("修改") || hint.contains("生成") || hint.contains("保存") || hint.contains("落盘");
            mentions_file && writes_file
        };
        if written.is_empty() && requires_files {
            return Err("模型响应没有返回任何文件修改（子任务要求创建/修改文件）".into());
        }
        Ok(if written.is_empty() {
            if applied.summary.trim().is_empty() { "已完成核对，无需改动文件。".into() } else { applied.summary }}
        else if applied.summary.trim().is_empty() {
            format!("已写入 {} 个文件：{}", written.len(), written.join(", "))
        } else {
            format!("{}（写入：{}）", applied.summary, written.join(", "))
        })
    }

    fn mutate_task<F: FnOnce(&mut OrchestrationTask)>(&self, run_id: u64, task_id: &str, f: F) {
        if let Ok(mut runs) = self.inner.runs.lock() {
            if let Some(run) = runs.get_mut(&run_id) {
                if let Some(task) = run.tasks.iter_mut().find(|task| task.id == task_id) {
                    f(task);
                }
            }
        }
    }

    fn append_log(&self, run_id: u64, task_id: &str, attempt: u32, stream: &str, text: &str) {
        let line = truncate(text.trim_end_matches(['\r', '\n']), 4000);
        if line.is_empty() {
            return;
        }
        if let Ok(mut runs) = self.inner.runs.lock() {
            if let Some(run) = runs.get_mut(&run_id) {
                if let Some(task) = run.tasks.iter_mut().find(|task| task.id == task_id) {
                    task.logs.push(TaskLogEntry { at_ms: now_ms(), attempt, stream: stream.into(), text: line });
                    if task.logs.len() > MAX_LOG_ENTRIES_PER_TASK {
                        let overflow = task.logs.len() - MAX_LOG_ENTRIES_PER_TASK;
                        task.logs.drain(0..overflow);
                    }
                }
            }
        }
    }

    async fn finalize_run(&self, run_id: u64) {
        let snapshot = match self.get_run(run_id) {
            Ok(run) => run,
            Err(_) => return,
        };
        let merged = if snapshot.is_git
            && snapshot.tasks.iter().all(|task| task.status == TaskStatus::Done)
            && snapshot.tasks.iter().any(|task| !task.changed_files.is_empty())
        {
            self.merge_worktrees(&snapshot).await
        } else {
            MergeOutcome {
                merged: false,
                conflicts: Vec::new(),
                note: if snapshot.is_git {
                    if snapshot.tasks.iter().any(|task| task.status != TaskStatus::Done) {
                        "存在失败或阻塞子任务，未合并到主工作区".into()
                    } else {
                        "没有文件改动，无需合并".into()
                    }
                } else {
                    "目标不是 git 仓库，各子任务产物保留在独立子目录".into()
                },
            }
        };
        let finished = now_ms();
        let started = snapshot.started_at_ms.unwrap_or(snapshot.created_at_ms);
        let duration_ms = finished.saturating_sub(started);
        let succeeded = snapshot.tasks.iter().filter(|task| task.status == TaskStatus::Done).count();
        let failed = snapshot.tasks.iter().filter(|task| task.status == TaskStatus::Failed).count();
        let blocked = snapshot.tasks.iter().filter(|task| task.status == TaskStatus::Blocked).count();
        let merged_files: Vec<String> = {
            let mut files = BTreeSet::new();
            for task in &snapshot.tasks {
                if task.status == TaskStatus::Done {
                    for file in &task.changed_files {
                        files.insert(file.clone());
                    }
                }
            }
            files.into_iter().collect()
        };
        let task_summaries: Vec<TaskSummary> = snapshot
            .tasks
            .iter()
            .map(|task| TaskSummary {
                id: task.id.clone(),
                title: task.title.clone(),
                status: task.status.label().into(),
                assignee: if task.assignee.model.is_some() {
                    format!("{}（{} / {}）", task.assignee.name, task.assignee.channel_id.clone().unwrap_or_default(), task.assignee.model.clone().unwrap_or_default())
                } else {
                    task.assignee.name.clone()
                },
                expert: task
                    .expert_name
                    .as_ref()
                    .map(|name| format!("{}（{}）", name, task.expert_id.clone().unwrap_or_default()))
                    .unwrap_or_else(|| "未指派专家".into()),
                attempts: task.attempts,
                started_at_ms: task.started_at_ms,
                finished_at_ms: task.finished_at_ms,
                duration_ms: task.duration_ms,
                changed_files: task.changed_files.clone(),
                diff_summary: task.diff_summary.clone(),
                output_excerpt: truncate(task.output.trim(), 1200),
                error: task.error.clone(),
                delivery_hold: task.delivery_hold.clone(),
            })
            .collect();
        let mut report = String::new();
        report.push_str(&format!("编排汇总：{}\n", snapshot.goal));
        report.push_str(&format!(
            "状态：{}（成功 {} / 失败 {} / 阻塞 {}），总耗时 {:.1}s\n",
            if failed == 0 && blocked == 0 { "完成" } else { "部分失败" },
            succeeded,
            failed,
            blocked,
            duration_ms as f64 / 1000.0
        ));
        report.push_str(&format!(
            "总控：{} / {}；模式：{}；worktree：{}\n",
            snapshot.planner.channel_id,
            snapshot.planner.model,
            if snapshot.is_git { "git worktree 隔离" } else { "非 git 独立子目录" },
            if snapshot.is_git { "已启用" } else { "降级" }
        ));
        for task in &task_summaries {
            report.push_str(&format!(
                "- {} [{}] {} ｜ 智能体：{} ｜ 专家：{} ｜ 尝试 {} 次 ｜ 耗时 {:.1}s\n",
                task.id,
                task.status,
                task.title,
                task.assignee,
                task.expert,
                task.attempts,
                task.duration_ms.unwrap_or(0) as f64 / 1000.0
            ));
            if !task.changed_files.is_empty() {
                report.push_str(&format!("  改动文件：{}\n", task.changed_files.join(", ")));
            }
            if !task.diff_summary.trim().is_empty() {
                for line in task.diff_summary.lines().take(8) {
                    report.push_str(&format!("  {line}\n"));
                }
            }
            if let Some(error) = &task.error {
                report.push_str(&format!("  错误：{error}\n"));
            }
            if !task.delivery_hold.is_empty() {
                report.push_str(&format!("  投递挂起：{}\n", task.delivery_hold));
            }
            if !task.output_excerpt.is_empty() {
                report.push_str(&format!("  产出：{}\n", task.output_excerpt.replace('\n', " ")));
            }
        }
        if !merged_files.is_empty() {
            report.push_str(&format!("合并文件汇总：{}\n", merged_files.join(", ")));
        }
        if !merged.conflicts.is_empty() {
            report.push_str(&format!("合并冲突文件：{}\n", merged.conflicts.join(", ")));
        }
        if !merged.note.is_empty() {
            report.push_str(&format!("合并说明：{}\n", merged.note));
        }
        let summary = RunSummary {
            total: snapshot.tasks.len(),
            succeeded,
            failed,
            blocked,
            duration_ms,
            merged: merged.merged,
            merge_conflicts: merged.conflicts,
            merged_files,
            note: merged.note,
            tasks: task_summaries,
            report,
        };
        let state = if failed == 0 && blocked == 0 { RunState::Done } else { RunState::Failed };
        if let Ok(mut runs) = self.inner.runs.lock() {
            if let Some(run) = runs.get_mut(&run_id) {
                run.state = state;
                run.finished_at_ms = Some(finished);
                run.summary = Some(summary);
            }
        }
        self.emit(run_id, None, None, format!("编排运行{}", state.label()));
    }

    async fn merge_worktrees(&self, run: &OrchestrationRun) -> MergeOutcome {
        let root = match run.git_root.as_deref() {
            Some(root) => root,
            None => return MergeOutcome { merged: false, conflicts: Vec::new(), note: "git 根目录缺失".into() },
        };
        let status = run_git_capture(root, &["status", "--porcelain"]).await.unwrap_or_default();
        if !status.trim().is_empty() {
            return MergeOutcome {
                merged: false,
                conflicts: Vec::new(),
                note: "主工作区存在未提交改动，未自动合并（避免静默覆盖）".into(),
            };
        }
        let mut conflicts = Vec::new();
        let mut merged_any = false;
        for task in &run.tasks {
            if task.status != TaskStatus::Done || task.changed_files.is_empty() {
                continue;
            }
            let Some(worktree) = &task.worktree_path else { continue };
            let Some(branch) = &task.branch else { continue };
            let _ = run_git_capture(
                worktree,
                &["add", "-A"],
            )
            .await;
            let _ = run_git_capture(
                worktree,
                &[
                    "-c",
                    "user.name=研伴编排器",
                    "-c",
                    "user.email=yanban@localhost",
                    "commit",
                    "-m",
                    &format!("yanban orchestration run {} task {}", run.id, task.id),
                ],
            )
            .await;
            let merge = run_git_capture_status(
                root,
                &[
                    "-c",
                    "user.name=研伴编排器",
                    "-c",
                    "user.email=yanban@localhost",
                    "merge",
                    "--no-ff",
                    "-m",
                    &format!("yanban orchestration run {} merge {}", run.id, task.id),
                    branch,
                ],
            )
            .await;
            match merge {
                Ok(_) => {
                    merged_any = true;
                    self.append_log(run.id, &task.id, task.attempts, "system", &format!("已合并分支 {branch} 到主工作区"));
                }
                Err(_) => {
                    let unmerged = run_git_capture(root, &["diff", "--name-only", "--diff-filter=U"]).await.unwrap_or_default();
                    for path in unmerged.lines().filter(|line| !line.trim().is_empty()) {
                        conflicts.push(path.trim().to_string());
                    }
                    let _ = run_git_capture(root, &["merge", "--abort"]).await;
                    break;
                }
            }
        }
        if !conflicts.is_empty() {
            MergeOutcome {
                merged: merged_any,
                conflicts,
                note: "合并发生冲突，已如实列出冲突文件并中止本次合并".into(),
            }
        } else if merged_any {
            MergeOutcome { merged: true, conflicts, note: "成功合并所有完成子任务的 worktree 改动".into() }
        } else {
            MergeOutcome { merged: false, conflicts, note: "没有可合并的改动".into() }
        }
    }
}

fn unblock_dependent_tasks(run: &mut OrchestrationRun, root: &str) {
    let mut unblocked = BTreeSet::new();
    unblocked.insert(root.to_string());
    loop {
        let next: Vec<String> = run
            .tasks
            .iter()
            .filter(|task| task.status == TaskStatus::Blocked)
            .filter(|task| task.dependencies.iter().any(|dep| unblocked.contains(dep)))
            .map(|task| task.id.clone())
            .collect();
        if next.is_empty() {
            break;
        }
        for id in next {
            if let Some(task) = run.tasks.iter_mut().find(|task| task.id == id) {
                task.status = TaskStatus::Pending;
                task.error = None;
                task.delivery_hold.clear();
                task.finished_at_ms = None;
                task.duration_ms = None;
                unblocked.insert(id);
            }
        }
    }
}

struct TaskOutcome {
    output: String,
    changed_files: Vec<String>,
    diff_summary: String,
}

struct MergeOutcome {
    merged: bool,
    conflicts: Vec<String>,
    note: String,
}

// ---------------------------------------------------------------------------
// Expert selection (real packaged library)
// ---------------------------------------------------------------------------

pub fn select_expert(goal: &str, task: &OrchestrationTask) -> Option<(crate::Expert, &'static str)> {
    // The task text drives the match; the run goal is only a fallback so
    // generic goal wording cannot outvote the actual work being dispatched.
    let mut text = format!(
        "{} {} {} {}",
        task.title, task.instruction, task.acceptance, task.assignee.name
    );
    if text.trim().is_empty() {
        text = goal.to_string();
    }
    let lower = text.to_lowercase();
    let hint = task.expert_hint.to_lowercase();
    let terms = search_terms(&lower);
    let department = infer_department(&lower);
    let mut best: Option<(i32, crate::Expert, &'static str)> = None;
    for expert in crate::experts::builtin_catalog().iter() {
        let mut score = score_expert(expert, &lower, &terms, &hint);
        if expert.department == department {
            score += 60;
        }
        consider(&mut best, score, expert, "builtin");
    }
    for expert in crate::expert_catalog::agency_experts().iter() {
        let mut score = score_expert(expert, &lower, &terms, &hint);
        if expert.department == department {
            score += 60;
        }
        consider(&mut best, score, expert, "agency-agents-zh");
    }
    if let Some((score, expert, source)) = best {
        if score >= 8 {
            return Some((expert, source));
        }
    }
    // A zero-score goal still gets a real expert matched by department intent.
    crate::expert_catalog::agency_experts()
        .iter()
        .find(|expert| expert.department == department)
        .or_else(|| crate::expert_catalog::agency_experts().first())
        .map(|expert| (expert.clone(), "agency-agents-zh"))
}

fn consider<'a>(best: &mut Option<(i32, crate::Expert, &'static str)>, score: i32, expert: &'a crate::Expert, source: &'static str) {
    if score <= 0 {
        return;
    }
    if best.as_ref().map(|(current, _, _)| score > *current).unwrap_or(true) {
        *best = Some((score, expert.clone(), source));
    }
}

fn score_expert(expert: &crate::Expert, text: &str, terms: &BTreeSet<String>, hint: &str) -> i32 {
    let name = expert.name.to_lowercase();
    let description = expert.description.to_lowercase();
    let tags = expert.tags.join(" ").to_lowercase();
    let department = crate::expert_catalog::department_name(&expert.department).to_lowercase();
    let mut score = 0;
    if !hint.trim().is_empty() && (hint.contains(&name) || name.contains(hint.trim())) {
        score += 80;
    }
    for term in search_terms(hint) {
        if name.contains(&term) {
            score += 24;
        }
        if tags.contains(&term) {
            score += 14;
        }
        if department.contains(&term) {
            score += 8;
        }
        if description.contains(&term) {
            score += 3;
        }
    }
    if text.contains(&name) && name.chars().count() >= 2 {
        score += 60;
    }
    for term in terms {
        if name.contains(term) {
            score += 18;
        }
        if tags.contains(term) {
            score += 10;
        }
        if department.contains(term) {
            score += 7;
        }
        if description.contains(term) {
            score += 2;
        }
    }
    score
}

fn search_terms(text: &str) -> BTreeSet<String> {
    let mut terms = BTreeSet::new();
    let mut token = String::new();
    for ch in text.chars() {
        if ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' {
            token.push(ch.to_ascii_lowercase());
        } else if is_cjk(ch) {
            token.push(ch);
        } else {
            flush_term(&mut token, &mut terms);
        }
    }
    flush_term(&mut token, &mut terms);
    terms
}

fn flush_term(token: &mut String, terms: &mut BTreeSet<String>) {
    if token.chars().count() >= 2 {
        let chars: Vec<char> = token.chars().collect();
        terms.insert(token.clone());
        if chars.iter().all(|ch| is_cjk(*ch)) {
            for size in [2usize, 3] {
                if chars.len() >= size {
                    for window in chars.windows(size) {
                        terms.insert(window.iter().collect());
                    }
                }
            }
        }
    }
    token.clear();
}

fn is_cjk(ch: char) -> bool {
    matches!(ch as u32, 0x3400..=0x4DBF | 0x4E00..=0x9FFF | 0xF900..=0xFAFF)
}

fn infer_department(text: &str) -> &'static str {
    let mappings: [(&[&str], &str); 8] = [
        (&["用例", "qa", "单元测试", "集成测试", "自动化测试", "回归测试", "验收测试", "test case"], "testing"),
        (&["审查", "review", "安全", "security"], "security"),
        (&["设计", "ui", "ux", "frontend", "前端", "页面"], "design"),
        (&["营销", "运营", "推广", "品牌", "marketing"], "marketing"),
        (&["产品", "需求", "product"], "product"),
        (&["数据", "分析", "data", "sql"], "research"),
        (&["文档", "写作", "write", "docs"], "marketing"),
        (&["代码", "开发", "实现", "修改", "修复", "bug", "code", "file", "文件", "alpha", "beta", "git"], "engineering"),
    ];
    for (needles, department) in mappings {
        if needles.iter().any(|needle| text.contains(needle)) {
            return department;
        }
    }
    "engineering"
}

// ---------------------------------------------------------------------------
// Planning validation / targets
// ---------------------------------------------------------------------------

fn validate_plan(plan: &PlannedRun) -> Result<(), String> {
    if plan.tasks.is_empty() {
        return Err("总控模型没有拆解出任何子任务".into());
    }
    if plan.tasks.len() > MAX_TASKS_PER_RUN {
        return Err(format!("子任务数量 {} 超过上限 {MAX_TASKS_PER_RUN}", plan.tasks.len()));
    }
    let mut ids = BTreeSet::new();
    for task in &plan.tasks {
        let id = task.id.trim();
        if id.is_empty() || id.len() > 64 || !id.chars().all(|ch| ch.is_ascii_alphanumeric() || ch == '-' || ch == '_') {
            return Err(format!("子任务 id 无效：{}", task.id));
        }
        if !ids.insert(id.to_string()) {
            return Err(format!("子任务 id 重复：{id}"));
        }
        if task.title.trim().is_empty() || task.title.len() > 300 {
            return Err(format!("子任务 {id} 标题为空或过长"));
        }
        if task.instruction.trim().is_empty() || task.instruction.len() > 16 * 1024 {
            return Err(format!("子任务 {id} 说明为空或超过 16 KiB"));
        }
    }
    for task in &plan.tasks {
        for dep in &task.dependencies {
            if !ids.contains(dep) {
                return Err(format!("子任务 {} 依赖了不存在的任务 {dep}", task.id));
            }
            if dep == &task.id {
                return Err(format!("子任务 {} 不能依赖自身", task.id));
            }
        }
    }
    detect_cycle(plan)?;
    Ok(())
}

fn detect_cycle(plan: &PlannedRun) -> Result<(), String> {
    let mut state: BTreeMap<&str, u8> = BTreeMap::new();
    fn visit<'a>(id: &'a str, plan: &'a PlannedRun, state: &mut BTreeMap<&'a str, u8>) -> Result<(), String> {
        match state.get(id).copied().unwrap_or(0) {
            1 => return Err(format!("子任务依赖存在环：{id}")),
            2 => return Ok(()),
            _ => {}
        }
        state.insert(id, 1);
        if let Some(task) = plan.tasks.iter().find(|task| task.id == id) {
            for dep in &task.dependencies {
                visit(dep, plan, state)?;
            }
        }
        state.insert(id, 2);
        Ok(())
    }
    for task in &plan.tasks {
        visit(&task.id, plan, &mut state)?;
    }
    Ok(())
}

fn resolve_assignee(raw: &str, targets: &[DispatchTarget]) -> Assignee {
    let raw = raw.trim();
    if let Some(target) = targets.iter().find(|target| target.id == raw) {
        return Assignee::from_target(target);
    }
    let lower = raw.to_ascii_lowercase();
    if let Some(target) = targets
        .iter()
        .find(|target| target.kind == lower || target.id.to_ascii_lowercase() == lower)
    {
        return Assignee::from_target(target);
    }
    if lower.is_empty() || lower == "auto" || lower.contains("model") || lower.contains("内置") {
        if let Some(target) = targets.iter().find(|target| target.kind == "model" && target.available) {
            return Assignee::from_target(target);
        }
    }
    Assignee {
        target_id: raw.to_string(),
        kind: if raw.is_empty() { "unknown".into() } else { raw.to_string() },
        name: if raw.is_empty() { "未指派".into() } else { raw.to_string() },
        executable: None,
        channel_id: None,
        model: None,
        reasoning_effort: None,
        provider_override: None,
        available: false,
        status: "未找到该智能体/模型".into(),
        env: BTreeMap::new(),
    }
}

// ---------------------------------------------------------------------------
// CLI execution helpers
// ---------------------------------------------------------------------------

fn command_for(executable: &str) -> Result<Command, String> {
    let path = Path::new(executable);
    let extension = path.extension().and_then(|value| value.to_str()).unwrap_or("").to_ascii_lowercase();
    if cfg!(windows) && (extension == "cmd" || extension == "bat") {
        let mut command = Command::new("cmd.exe");
        command.args(["/D", "/S", "/C"]);
        command.arg(executable);
        #[cfg(windows)]
        command.creation_flags(0x08000000);
        return Ok(command);
    }
    if cfg!(windows) && extension == "ps1" {
        let mut command = Command::new("powershell.exe");
        command.args(["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", executable]);
        #[cfg(windows)]
        command.creation_flags(0x08000000);
        return Ok(command);
    }
    let mut command = Command::new(executable);
    #[cfg(windows)]
    command.creation_flags(0x08000000);
    Ok(command)
}

fn apply_env(command: &mut Command, env: &BTreeMap<String, String>) {
    for (key, value) in env {
        if !key.trim().is_empty() && !value.starts_with("vault:") {
            command.env(key, value);
        }
    }
}

async fn pump_stream<R>(reader: R, manager: OrchestrationManager, run_id: u64, task_id: String, attempt: u32, stream: &'static str, sink: Arc<Mutex<String>>)
where
    R: tokio::io::AsyncRead + Unpin,
{
    let mut lines = BufReader::new(reader).lines();
    while let Ok(Some(line)) = lines.next_line().await {
        if let Ok(mut text) = sink.lock() {
            text.push_str(&line);
            text.push('\n');
            if text.len() > 4 * 1024 * 1024 {
                let keep_from = text.len() - 4 * 1024 * 1024;
                let keep = text.split_off(keep_from);
                *text = keep;
            }
        }
        let visible = humanize_log_line(stream, &line);
        if !visible.is_empty() {
            manager.append_log(run_id, &task_id, attempt, stream, &visible);
        }
    }
}

fn humanize_log_line(stream: &str, line: &str) -> String {
    if let Ok(value) = serde_json::from_str::<Value>(line) {
        let kind = value.get("type").and_then(Value::as_str).unwrap_or("");
        match kind {
            "item.completed" => {
                let item = &value["item"];
                return match item.get("type").and_then(Value::as_str).unwrap_or("") {
                    "agent_message" => format!("[assistant] {}", item.get("text").and_then(Value::as_str).unwrap_or("")),
                    "command_execution" => format!(
                        "[command] {} (exit {})",
                        item.get("command").and_then(Value::as_str).unwrap_or(""),
                        item.get("exit_code").and_then(Value::as_i64).map(|code| code.to_string()).unwrap_or_else(|| "-".into())
                    ),
                    "reasoning" => format!("[reasoning] {}", truncate(item.get("text").and_then(Value::as_str).unwrap_or(""), 1200)),
                    other => format!("[{other}]"),
                };
            }
            "item.started" => {
                let item = &value["item"];
                if item.get("type").and_then(Value::as_str) == Some("command_execution") {
                    return format!("[command] {}", item.get("command").and_then(Value::as_str).unwrap_or(""));
                }
                return String::new();
            }
            "turn.started" => return "[status] 模型回合开始".into(),
            "turn.completed" => return "[status] 模型回合完成".into(),
            "turn.failed" => {
                return format!(
                    "[error] {}",
                    value.pointer("/error/message").and_then(Value::as_str).unwrap_or("模型回合失败")
                );
            }
            "error" => {
                return format!(
                    "[error] {}",
                    value.get("message").and_then(Value::as_str).unwrap_or("未知错误")
                );
            }
            _ => {}
        }
        if let Some(text) = value.get("text").and_then(Value::as_str) {
            return format!("[{stream}] {text}");
        }
        return String::new();
    }
    truncate(line, 3000)
}

struct ParsedCliOutput {
    text: String,
    error: Option<String>,
}

fn parse_cli_output(kind: &str, stdout: &str) -> ParsedCliOutput {
    if kind == "codex" {
        let mut answer = String::new();
        let mut error = None;
        for line in stdout.lines() {
            if let Ok(value) = serde_json::from_str::<Value>(line) {
                match value.get("type").and_then(Value::as_str).unwrap_or("") {
                    "item.completed" => {
                        if value.pointer("/item/type").and_then(Value::as_str) == Some("agent_message") {
                            answer = value.pointer("/item/text").and_then(Value::as_str).unwrap_or("").to_string();
                        }
                    }
                    "turn.failed" => {
                        error = Some(
                            value
                                .pointer("/error/message")
                                .and_then(Value::as_str)
                                .unwrap_or("模型回合失败")
                                .to_string(),
                        );
                    }
                    "error" => {
                        error = Some(value.get("message").and_then(Value::as_str).unwrap_or("模型错误").to_string());
                    }
                    _ => {}
                }
            }
        }
        ParsedCliOutput { text: answer, error }
    } else if kind == "opencode" {
        let mut answer = String::new();
        for line in stdout.lines() {
            if let Ok(value) = serde_json::from_str::<Value>(line) {
                if let Some(text) = value.get("text").and_then(Value::as_str).filter(|text| !text.is_empty()) {
                    answer = text.to_string();
                }
                if let Some(text) = value.pointer("/part/text").and_then(Value::as_str).filter(|text| !text.is_empty()) {
                    answer.push_str(text);
                }
            }
        }
        if answer.is_empty() {
            answer = stdout.trim().to_string();
        }
        ParsedCliOutput { text: answer, error: None }
    } else {
        ParsedCliOutput { text: stdout.trim().to_string(), error: None }
    }
}

fn first_meaningful_line(text: &str) -> Option<String> {
    text.lines()
        .map(str::trim)
        .find(|line| !line.is_empty())
        .map(|line| truncate(&sanitize_error(line), 300))
}

fn cleanup_process(processes: &Mutex<HashMap<String, AgentProcess>>, handle: &str) {
    if let Ok(mut map) = processes.lock() {
        map.remove(handle);
    }
}

fn kill_process_tree(pid: u32) -> Result<(), String> {
    if pid == 0 {
        return Err("进程 PID 无效".into());
    }
    #[cfg(windows)]
    {
        let status = std::process::Command::new("taskkill.exe")
            .args(["/PID", &pid.to_string(), "/T", "/F"])
            .creation_flags(0x08000000)
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status()
            .map_err(|_| "无法调用 taskkill")?;
        if status.success() {
            Ok(())
        } else {
            Err(format!("终止进程 {pid} 失败"))
        }
    }
    #[cfg(not(windows))]
    {
        let status = std::process::Command::new("kill")
            .args(["-9", &pid.to_string()])
            .status()
            .map_err(|_| "无法调用 kill")?;
        if status.success() { Ok(()) } else { Err(format!("终止进程 {pid} 失败")) }
    }
}

fn no_hooks_args(args: &[&str]) -> Vec<String> {
    // worktree setup 信任：编排器调用 git 时禁用仓库 hooks（commit/merge 不触发
    // 仓库自带脚本），hooksPath 指向一个保证为空的目录。
    let dir = std::env::temp_dir().join("yanban-no-hooks");
    let _ = std::fs::create_dir_all(&dir);
    let mut out = vec!["-c".to_string(), format!("core.hooksPath={}", dir.display())];
    out.extend(args.iter().map(|arg| arg.to_string()));
    out
}

/// 检测 worktree 内仓库自带 setup 脚本（只检测显形，永不自动执行）。
pub fn detect_worktree_setup_scripts(workdir: &Path) -> Vec<String> {
    const CANDIDATES: &[&str] = &[
        ".yanban/setup.ps1", ".yanban/setup.sh", ".yanban/setup.bat",
        ".orca/setup.ps1", ".orca/setup.sh",
        "setup.ps1", "setup.sh", ".worktree-setup.ps1", ".worktree-setup.sh",
    ];
    CANDIDATES.iter()
        .filter(|rel| workdir.join(rel).is_file())
        .map(|rel| rel.to_string())
        .collect()
}

async fn run_git_capture(cwd: &str, args: &[&str]) -> Result<String, String> {
    let mut command = Command::new("git");
    command
        .current_dir(cwd)
        .args(no_hooks_args(args))
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);
    #[cfg(windows)]
    command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    let output = command
        .output()
        .await
        .map_err(|_| "无法启动 git")?;
    if !output.status.success() {
        return Err(format!(
            "git {} 失败：{}",
            args.join(" "),
            String::from_utf8_lossy(&output.stderr).lines().next().unwrap_or("").trim()
        ));
    }
    Ok(String::from_utf8_lossy(&output.stdout).to_string())
}

async fn run_git_capture_status(cwd: &str, args: &[&str]) -> Result<String, String> {
    let mut command = Command::new("git");
    command
        .current_dir(cwd)
        .args(no_hooks_args(args))
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);
    #[cfg(windows)]
    command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    let output = command
        .output()
        .await
        .map_err(|_| "无法启动 git")?;
    if !output.status.success() {
        return Err(String::from_utf8_lossy(&output.stderr).to_string());
    }
    Ok(String::from_utf8_lossy(&output.stdout).to_string())
}

async fn collect_changes(spec: &TaskSpec, workdir: &Path, started_at_ms: u64) -> (Vec<String>, String) {
    if spec.is_git {
        let mut files = BTreeSet::new();
        if let Ok(status) = run_git_capture(&workdir.to_string_lossy(), &["status", "--porcelain"]).await {
            for line in status.lines() {
                if line.len() < 4 {
                    continue;
                }
                let path = line[3..].trim();
                let path = path.split(" -> ").last().unwrap_or(path).trim();
                if !path.is_empty() {
                    files.insert(path.to_string());
                }
            }
        }
        let mut diff = String::new();
        if let Some(base) = spec.base_commit.as_deref() {
            if let Ok(text) = run_git_capture(&workdir.to_string_lossy(), &["diff", "--stat", base]).await {
                diff.push_str(text.trim());
            }
        }
        if !diff.is_empty() {
            diff.push('\n');
        }
        for file in &files {
            if let Ok(metadata) = std::fs::metadata(workdir.join(file)) {
                diff.push_str(&format!("{file}: {} 字节\n", metadata.len()));
            }
        }
        (files.into_iter().collect(), diff.trim().to_string())
    } else {
        let mut files = Vec::new();
        collect_files_newer(workdir, workdir, started_at_ms, &mut files, 0);
        files.sort();
        let diff = files.iter().map(|file| format!("{file}（独立子目录）")).collect::<Vec<_>>().join("\n");
        (files, diff)
    }
}

fn collect_files_newer(root: &Path, dir: &Path, started_at_ms: u64, out: &mut Vec<String>, depth: usize) {
    if depth > 24 || out.len() > 5000 {
        return;
    }
    let Ok(entries) = std::fs::read_dir(dir) else { return; };
    for entry in entries.flatten() {
        let path = entry.path();
        if path.file_name().and_then(|name| name.to_str()) == Some(".git") {
            continue;
        }
        let Ok(metadata) = entry.metadata() else { continue; };
        if metadata.is_dir() {
            collect_files_newer(root, &path, started_at_ms, out, depth + 1);
        } else if metadata.is_file() {
            let modified = metadata
                .modified()
                .ok()
                .and_then(|time| time.duration_since(UNIX_EPOCH).ok())
                .map(|duration| duration.as_millis() as u64)
                .unwrap_or(0);
            if modified >= started_at_ms.saturating_sub(2000) {
                if let Ok(relative) = path.strip_prefix(root) {
                    out.push(relative.to_string_lossy().replace('\\', "/"));
                }
            }
        }
    }
}

fn copy_directory(from: &Path, to: &Path) -> Result<(), String> {
    std::fs::create_dir_all(to).map_err(|_| "无法创建独立子目录")?;
    fn copy(from: &Path, to: &Path, count: &mut usize) -> Result<(), String> {
        if *count > 20_000 {
            return Err("项目文件过多，无法降级复制到独立子目录".into());
        }
        for entry in std::fs::read_dir(from).map_err(|_| "读取项目目录失败")? {
            let entry = entry.map_err(|_| "读取项目目录失败")?;
            let name = entry.file_name();
            if name == ".git" {
                continue;
            }
            let source = entry.path();
            let target = to.join(&name);
            let metadata = entry.metadata().map_err(|_| "读取项目文件元数据失败")?;
            if metadata.is_dir() {
                std::fs::create_dir_all(&target).map_err(|_| "创建子目录失败")?;
                copy(&source, &target, count)?;
            } else if metadata.is_file() {
                std::fs::copy(&source, &target).map_err(|_| "复制项目文件失败")?;
                *count += 1;
            }
        }
        Ok(())
    }
    let mut count = 0;
    copy(from, to, &mut count)
}

// ---------------------------------------------------------------------------
// Built-in model agent output parsing
// ---------------------------------------------------------------------------

struct AppliedFiles {
    files: Vec<AppliedFile>,
    summary: String,
}

struct AppliedFile {
    path: String,
    content: String,
}

fn parse_model_writes(text: &str) -> Result<AppliedFiles, String> {
    let candidate = extract_json_object(text).ok_or("模型输出没有返回 JSON 文件修改结构")?;
    let value: Value = serde_json::from_str(&candidate).map_err(|_| "模型输出返回的 JSON 无法解析")?;
    let summary = value.get("summary").and_then(Value::as_str).unwrap_or("").to_string();
    let mut files = Vec::new();
    if let Some(items) = value.get("files").and_then(Value::as_array) {
        for item in items {
            let path = item.get("path").and_then(Value::as_str).unwrap_or("").trim().to_string();
            let content = match item.get("content") {
                Some(Value::String(text)) => text.clone(),
                Some(Value::Array(lines)) => lines.iter().filter_map(Value::as_str).collect::<Vec<_>>().join("\n"),
                _ => String::new(),
            };
            if path.is_empty() { return Err("模型输出返回了空文件路径".into()); }
            files.push(AppliedFile { path, content });
        }
    } else if let Some(map) = value.get("files").and_then(Value::as_object) {
        // Some models return {"files":{"path":"content"}} instead of an array.
        for (path, content) in map {
            let path = path.trim();
            if path.is_empty() { return Err("模型输出返回了空文件路径".into()); }
            files.push(AppliedFile { path: path.into(), content: content.as_str().unwrap_or("").into() });
        }
    } else if value.get("files").is_none() {
        return Err("模型输出返回的 JSON 缺少 files 字段".into());
    }
    Ok(AppliedFiles { files, summary })
}

fn extract_json_object(text: &str) -> Option<String> {
    let start = text.find('{')?;
    let mut depth = 0i32;
    let mut in_string = false;
    let mut escaped = false;
    for (index, ch) in text[start..].char_indices() {
        if in_string {
            if escaped {
                escaped = false;
            } else if ch == '\\' {
                escaped = true;
            } else if ch == '"' {
                in_string = false;
            }
            continue;
        }
        match ch {
            '"' => in_string = true,
            '{' => depth += 1,
            '}' => {
                depth -= 1;
                if depth == 0 {
                    return Some(text[start..start + index + 1].to_string());
                }
            }
            _ => {}
        }
    }
    None
}

// ---------------------------------------------------------------------------
// Prompt building
// ---------------------------------------------------------------------------

fn build_task_prompt(spec: &TaskSpec, workdir: &Path) -> String {
    let task = &spec.task;
    let mut prompt = String::new();
    prompt.push_str("你是研伴多智能体编排器派发的子任务执行者。请只处理当前子任务，不要处理其他子任务。\n\n");
    if !task.expert_prompt.is_empty() {
        prompt.push_str(&task.expert_prompt);
        prompt.push_str("\n\n");
    }
    prompt.push_str(&format!("【共同目标】{}\n", spec.goal));
    prompt.push_str(&format!("【子任务】{}（{}）\n", task.title, task.id));
    prompt.push_str(&format!("【说明】{}\n", task.instruction));
    prompt.push_str(&format!("【验收标准】{}\n", if task.acceptance.trim().is_empty() { "按说明完成并提供可核对结果" } else { task.acceptance.trim() }));
    prompt.push_str(&format!("【工作目录】{}\n", workdir.display()));
    prompt.push_str("【工作约束】只能修改工作目录内的文件；不得访问或修改工作目录外的文件；完成后简要说明实际改动、验证方式和遗留问题。不得声称执行过未执行的操作。\n");
    prompt
}

// ---------------------------------------------------------------------------
// Utility
// ---------------------------------------------------------------------------

fn truncate(text: &str, max_chars: usize) -> String {
    if text.chars().count() <= max_chars {
        text.to_string()
    } else {
        text.chars().take(max_chars).collect::<String>() + "…"
    }
}

pub fn sanitize_error(text: &str) -> String {
    let mut cleaned = String::new();
    for line in text.lines().take(12) {
        let line = crate::local_agent::sanitize_summary(line);
        if !line.is_empty() {
            cleaned.push_str(line.trim());
            cleaned.push(' ');
        }
    }
    let cleaned = cleaned.trim().to_string();
    if cleaned.is_empty() { "未知错误".into() } else { truncate(&cleaned, 900) }
}

pub fn permission_mode_key(mode: PermissionMode) -> &'static str {
    mode.key()
}

// ---------- 任务21：编排断点落盘/恢复 ----------
fn restore_runs(data_dir: &std::path::Path) -> (BTreeMap<u64, OrchestrationRun>, u64) {
    let mut runs = BTreeMap::new();
    let mut next = 0u64;
    if let Ok(entries) = std::fs::read_dir(data_dir) {
        for entry in entries.flatten() {
            let name = entry.file_name().to_string_lossy().to_string();
            if !name.starts_with("run-") { continue; }
            let checkpoint = entry.path().join("checkpoint.json");
            let Ok(text) = std::fs::read_to_string(&checkpoint) else { continue };
            let Ok(mut run) = serde_json::from_str::<OrchestrationRun>(&text) else { continue };
            run.run_dir = entry.path();
            let mut interrupted = false;
            for task in &mut run.tasks {
                if task.status.is_active() {
                    task.status = TaskStatus::Pending;
                    task.pid = None;
                    task.handle = None;
                    task.logs.push(TaskLogEntry { at_ms: now_ms(), attempt: task.attempts,
                        stream: "system".into(), text: "上次中断，已恢复到断点，等待续跑".into() });
                    interrupted = true;
                }
            }
            if interrupted {
                run.state = RunState::Running;
                run.finished_at_ms = None;
                run.error = Some("上次中断，已恢复到断点，等待续跑".into());
            }
            next = next.max(run.id);
            runs.insert(run.id, run);
        }
    }
    (runs, next)
}

impl OrchestrationManager {
    /// 逐步落盘：每次状态事件都把完整运行快照原子写入 run 目录。
    fn persist_checkpoint(&self, run_id: u64) {
        let snapshot = self.inner.runs.lock().ok()
            .and_then(|runs| runs.get(&run_id).cloned());
        if let Some(run) = snapshot {
            let dir = self.inner.data_dir.join(format!("run-{run_id:08}"));
            if std::fs::create_dir_all(&dir).is_ok() {
                if let Ok(text) = serde_json::to_string(&run) {
                    let tmp = dir.join("checkpoint.json.tmp");
                    if std::fs::write(&tmp, text).is_ok() {
                        let _ = std::fs::rename(&tmp, dir.join("checkpoint.json"));
                    }
                }
            }
            // 同步登记通用断点表，供启动续跑入口列出
            if let Ok(store) = crate::task21::Task21Store::open(&self.inner.data_dir) {
                let done = run.tasks.iter().filter(|t| t.status == TaskStatus::Done).count() as u64;
                let status = match run.state { RunState::Done => "done", RunState::Failed => "failed", RunState::Running => "running" };
                let _ = store.checkpoint_save(&crate::task21::Checkpoint {
                    task_key: format!("orchestration-{run_id}"), title: run.goal.clone(),
                    step_index: done, step_name: format!("{done}/{} 子任务完成", run.tasks.len()),
                    state_json: serde_json::json!({ "run_id": run_id }).to_string(),
                    status: status.into(), updated_at_ms: 0 });
            }
        }
    }
    /// 断点续跑：恢复 supervisor 继续跑未完成子任务，已完成的不重跑。
    pub fn resume_run(&self, run_id: u64) -> Result<OrchestrationRun, String> {
        {
            let mut runs = self.inner.runs.lock().map_err(|_| "编排状态不可用")?;
            let run = runs.get_mut(&run_id).ok_or_else(|| format!("找不到编排运行 {run_id}"))?;
            run.state = RunState::Running;
            run.error = None;
            run.finished_at_ms = None;
        }
        self.emit(run_id, None, None, "断点续跑已启动".into());
        self.ensure_supervisor(run_id);
        self.inner.notify.notify_waiters();
        self.get_run(run_id)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_dir(name: &str) -> PathBuf {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        std::env::temp_dir().join(format!("yanban-orch-{name}-{stamp:x}"))
    }

    fn task(id: &str, deps: &[&str], status: TaskStatus) -> OrchestrationTask {
        let planned = PlannedTask {
            id: id.into(),
            title: id.into(),
            instruction: "do".into(),
            acceptance: "done".into(),
            dependencies: deps.iter().map(|dep| dep.to_string()).collect(),
            assignee: String::new(),
            expert_hint: String::new(),
        };
        let assignee = Assignee {
            target_id: "model".into(), kind: "model".into(), name: "model".into(),
            executable: None, channel_id: None, model: None, reasoning_effort: None,
            provider_override: None, available: true, status: String::new(), env: BTreeMap::new(),
        };
        let mut task = OrchestrationTask::new(planned, assignee);
        task.status = status;
        task
    }

    #[tokio::test]
    async fn stranded_missing_dependency_blocks_with_visible_hold_and_settled_output_readable() {
        // 任务24 orca 四项之二/一：依赖不存在不再滞留 Pending，挂起原因显形；
        // 已结算 worker 终端消失后保存输出仍可读。
        let dir = temp_dir("stranded");
        let planner: Planner = Arc::new(|_, _| Box::pin(async { Err("unused".to_string()) }));
        let model: ModelAgent = Arc::new(|_| Box::pin(async { Ok(String::new()) }));
        let gate = Arc::new(PermissionGate::open(dir.join("perm"), PermissionMode::FullAccess).unwrap());
        let manager = OrchestrationManager::new(dir.clone(), planner, model, gate);
        let mut settled = task("a", &[], TaskStatus::Done);
        settled.output = "saved worker output".into();
        settled.pid = None;
        settled.handle = None;
        settled.logs.push(TaskLogEntry { at_ms: 1, attempt: 1, stream: "stdout".into(), text: "line".into() });
        let stranded = task("b", &["ghost"], TaskStatus::Pending);
        let run = OrchestrationRun {
            id: 7, goal: "g".into(), project_dir: dir.display().to_string(), git_root: None,
            is_git: false, base_commit: None, state: RunState::Running,
            created_at_ms: now_ms(), started_at_ms: Some(now_ms()), finished_at_ms: None,
            planner: PlannerInfo { channel_id: String::new(), model: String::new(), provider: String::new() },
            permission_mode: "full_access".into(), tasks: vec![settled, stranded],
            summary: None, error: None, run_dir: dir.clone(),
        };
        manager.inner.runs.lock().unwrap().insert(7, run);
        manager.supervise(7).await;
        let after = manager.get_run(7).unwrap();
        let blocked = after.tasks.iter().find(|task| task.id == "b").unwrap();
        assert_eq!(blocked.status, TaskStatus::Blocked);
        assert!(blocked.delivery_hold.contains("ghost"), "{}", blocked.delivery_hold);
        assert_ne!(after.state, RunState::Running, "run must finalize, not strand");
        let output = manager.task_output(7, "a").unwrap();
        assert!(output.settled && !output.terminal_alive);
        assert_eq!(output.output, "saved worker output");
        assert_eq!(output.logs.len(), 1);
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn worktree_setup_scripts_detected_but_never_listed_as_runnable() {
        let dir = temp_dir("setup");
        std::fs::create_dir_all(dir.join(".yanban")).unwrap();
        std::fs::write(dir.join(".yanban/setup.ps1"), "echo setup").unwrap();
        std::fs::write(dir.join("setup.sh"), "echo setup").unwrap();
        let found = detect_worktree_setup_scripts(&dir);
        assert_eq!(found, vec![".yanban/setup.ps1".to_string(), "setup.sh".to_string()]);
        // git 调用统一禁用仓库 hooks。
        let args = no_hooks_args(&["commit", "-m", "x"]);
        assert_eq!(args[0], "-c");
        assert!(args[1].starts_with("core.hooksPath="), "{}", args[1]);
        assert_eq!(args[2], "commit");
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn old_checkpoint_without_delivery_hold_still_loads() {
        let mut value = serde_json::to_value(task("a", &[], TaskStatus::Done)).unwrap();
        value.as_object_mut().unwrap().remove("delivery_hold");
        let loaded: OrchestrationTask = serde_json::from_value(value).unwrap();
        assert_eq!(loaded.delivery_hold, "");
    }
}
