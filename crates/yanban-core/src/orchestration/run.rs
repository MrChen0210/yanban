//! Run / TaskNode / 状态机与依赖求解。
//!
//! 这是编排器的纯数据与规则层（无 I/O），便于单元测试依赖 DAG、状态转移、
//! 打转检测等确定性逻辑。所有时间戳由调用方以 `now_ms` 传入，保持可重放。

use serde::{Deserialize, Serialize};
use std::path::PathBuf;

use super::handle::{RunId, TaskId};

/// Run 生命周期。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RunStatus {
    Planning,
    Running,
    Succeeded,
    Failed,
    Cancelled,
}

impl RunStatus {
    pub fn is_terminal(self) -> bool {
        matches!(self, RunStatus::Succeeded | RunStatus::Failed | RunStatus::Cancelled)
    }

    pub fn key(self) -> &'static str {
        match self {
            RunStatus::Planning => "planning",
            RunStatus::Running => "running",
            RunStatus::Succeeded => "succeeded",
            RunStatus::Failed => "failed",
            RunStatus::Cancelled => "cancelled",
        }
    }
}

/// Task 状态机。`Dispatched`=已派发/worker 运行中的锚点；`Running` 由 executor
/// 首次确认进程存活时进入；`Blocked` 表示上游失败导致不可达。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum TaskState {
    Pending,
    Ready,
    Dispatched,
    Running,
    Blocked,
    Done,
    Failed,
    Skipped,
    Interrupted,
}

impl TaskState {
    pub fn is_terminal(self) -> bool {
        matches!(self, TaskState::Done | TaskState::Failed | TaskState::Skipped)
    }

    pub fn is_active(self) -> bool {
        matches!(self, TaskState::Dispatched | TaskState::Running)
    }

    pub fn key(self) -> &'static str {
        match self {
            TaskState::Pending => "pending",
            TaskState::Ready => "ready",
            TaskState::Dispatched => "dispatched",
            TaskState::Running => "running",
            TaskState::Blocked => "blocked",
            TaskState::Done => "done",
            TaskState::Failed => "failed",
            TaskState::Skipped => "skipped",
            TaskState::Interrupted => "interrupted",
        }
    }
}

/// 合法状态转移表。任何不在表内的转移都应显式报错，绝不静默穿越。
pub fn can_transition(from: TaskState, to: TaskState) -> bool {
    use TaskState::*;
    if from == to {
        return true;
    }
    match from {
        Pending => matches!(to, Ready | Blocked | Skipped),
        Ready => matches!(to, Dispatched | Blocked | Skipped | Interrupted),
        Dispatched => matches!(to, Running | Done | Failed | Interrupted | Blocked),
        Running => matches!(to, Done | Failed | Interrupted),
        // 重派：中断后可回到 Ready 重新入队；或最终判失败。
        Interrupted => matches!(to, Ready | Failed | Skipped),
        // Blocked 一旦上游确认失败即终局；也允许人工跳过。
        Blocked => matches!(to, Failed | Skipped),
        // 终态不再迁出（除同名幂等）。
        Done | Failed | Skipped => false,
    }
}

/// decision gate：auto=worker 完成即推进；manual=需总控 `gate(approve)`。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Gate {
    Auto,
    Manual,
}

impl Default for Gate {
    fn default() -> Self {
        Gate::Auto
    }
}

/// 验收规则：确定性优先。FilesExist 逐文件（可要求包含子串）；NonEmptyCommit
/// 要求 worktree 产生 commit 或改动；Manual 需人工。
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "kind", content = "value")]
pub enum VerifyRule {
    FilesExist(Vec<(String, Option<String>)>),
    NonEmptyCommit,
    Manual,
}

impl Default for VerifyRule {
    fn default() -> Self {
        VerifyRule::NonEmptyCommit
    }
}

/// worker 结束状态。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum DoneStatus {
    Ok,
    Failed,
    Timeout,
}

/// worker 上报（待采信结论；verified 默认 false，经 V 层核对后置 true）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct WorkerDone {
    pub run_id: RunId,
    pub task_id: TaskId,
    pub status: DoneStatus,
    pub exit_code: Option<i32>,
    pub summary: String,
    pub commit: Option<String>,
    #[serde(default)]
    pub changed_files: Vec<String>,
    pub log_ref: String,
    pub reason: Option<String>,
    pub at_ms: u64,
    #[serde(default)]
    pub verified: bool,
}

/// 确定性验收结论。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Verdict {
    pub passed: bool,
    pub rule: String,
    pub detail: String,
    pub verified_at_ms: u64,
}

/// 单个任务节点（持久化进 run.json）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskNode {
    pub task_id: TaskId,
    pub run_id: RunId,
    pub title: String,
    pub prompt: String,
    #[serde(default)]
    pub depends_on: Vec<TaskId>,
    pub state: TaskState,
    #[serde(default)]
    pub gate: Gate,
    #[serde(default)]
    pub base_commit: String,
    #[serde(default)]
    pub branch: String,
    #[serde(default)]
    pub worktree: Option<PathBuf>,
    #[serde(default = "default_timeout_secs")]
    pub timeout_secs: u64,
    #[serde(default)]
    pub keep_worktree: bool,
    #[serde(default)]
    pub result: Option<WorkerDone>,
    #[serde(default)]
    pub verdict: Option<Verdict>,
    #[serde(default)]
    pub dispatch_count: u32,
    /// manual gate 的审批结果：None=未决；Some(true)=放行；Some(false)=拒绝。
    #[serde(default)]
    pub gate_approved: Option<bool>,
    /// 验收规则（从 TaskSpec 落盘，供 verify_task 使用）。
    #[serde(default)]
    pub verify: VerifyRule,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

pub fn default_timeout_secs() -> u64 {
    900
}

impl TaskNode {
    /// 是否「worker 已完成、正等 manual gate 审批」。
    pub fn awaiting_gate(&self) -> bool {
        self.gate == Gate::Manual
            && self.state == TaskState::Dispatched
            && self.result.is_some()
            && self.gate_approved.is_none()
    }

    /// 验收规则副本（供 verify_task 使用）。
    pub fn verify_rule(&self) -> VerifyRule {
        self.verify.clone()
    }

    /// 校验式状态转移：非法转移返回 Err 文本，不修改自身。
    pub fn transition(&mut self, to: TaskState, now_ms: u64) -> Result<(), String> {
        if !can_transition(self.state, to) {
            return Err(format!(
                "任务 {} 非法状态转移：{} -> {}",
                self.task_id,
                self.state.key(),
                to.key()
            ));
        }
        self.state = to;
        self.updated_at_ms = now_ms;
        Ok(())
    }
}

/// 任务创建规格（IPC / CLI / 测试注入）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TaskSpec {
    #[serde(default)]
    pub title: String,
    pub prompt: String,
    #[serde(default)]
    pub depends_on: Vec<TaskId>,
    #[serde(default)]
    pub gate: Gate,
    #[serde(default = "default_timeout_secs")]
    pub timeout_secs: u64,
    #[serde(default)]
    pub keep_worktree: bool,
    #[serde(default)]
    pub verify: VerifyRule,
}

/// 一次编排总目标（持久化进 run.json）。
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Run {
    pub run_id: RunId,
    pub goal: String,
    pub repo_root: PathBuf,
    #[serde(default)]
    pub base_commit: String,
    pub status: RunStatus,
    #[serde(default)]
    pub tasks: Vec<TaskNode>,
    #[serde(default)]
    pub inbox_cursor: u64,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}

impl Run {
    pub fn new(run_id: RunId, goal: &str, repo_root: PathBuf, base_commit: &str, now_ms: u64) -> Self {
        Run {
            run_id,
            goal: goal.to_string(),
            repo_root,
            base_commit: base_commit.to_string(),
            status: RunStatus::Planning,
            tasks: Vec::new(),
            inbox_cursor: 0,
            created_at_ms: now_ms,
            updated_at_ms: now_ms,
        }
    }

    pub fn next_task_id(&self) -> TaskId {
        self.tasks.iter().map(|t| t.task_id).max().unwrap_or(0) + 1
    }

    pub fn task(&self, task_id: TaskId) -> Option<&TaskNode> {
        self.tasks.iter().find(|t| t.task_id == task_id)
    }

    pub fn task_mut(&mut self, task_id: TaskId) -> Option<&mut TaskNode> {
        self.tasks.iter_mut().find(|t| t.task_id == task_id)
    }

    pub fn status_str(&self) -> String {
        self.status.key().to_string()
    }

    /// 依规格追加任务。校验依赖存在且无自依赖，初始 state=Pending。
    pub fn add_task(&mut self, spec: TaskSpec, now_ms: u64) -> Result<TaskId, String> {
        if spec.prompt.trim().is_empty() {
            return Err("任务 prompt 不能为空".into());
        }
        let task_id = self.next_task_id();
        for dep in &spec.depends_on {
            if *dep == task_id {
                return Err("任务不能依赖自身".into());
            }
            if self.task(*dep).is_none() {
                return Err(format!("依赖的任务 {dep} 不存在"));
            }
        }
        let title = if spec.title.trim().is_empty() {
            format!("任务 {task_id}")
        } else {
            spec.title
        };
        let node = TaskNode {
            task_id,
            run_id: self.run_id.clone(),
            title,
            prompt: spec.prompt,
            depends_on: spec.depends_on,
            state: TaskState::Pending,
            gate: spec.gate,
            base_commit: String::new(),
            branch: String::new(),
            worktree: None,
            timeout_secs: spec.timeout_secs.max(1),
            keep_worktree: spec.keep_worktree,
            result: None,
            verdict: None,
            dispatch_count: 0,
            gate_approved: None,
            verify: spec.verify,
            created_at_ms: now_ms,
            updated_at_ms: now_ms,
        };
        self.tasks.push(node);
        self.updated_at_ms = now_ms;
        Ok(task_id)
    }

    /// 依赖求解：把 Pending 任务按上游结果推进到 Ready / Blocked。
    ///
    /// * 所有依赖 Done 且无 Blocked/Failed/Skipped 上游、且自身非 awaiting_gate -> Ready
    /// * 任一依赖进入不可达（Failed/Blocked/Skipped）-> Blocked
    ///
    /// 返回发生变化的 (task_id, new_state) 列表，供上层生成事件。
    pub fn resolve_ready(&mut self, now_ms: u64) -> Vec<(TaskId, TaskState)> {
        let mut changes = Vec::new();
        // 预先快照依赖状态，避免借用冲突。
        let snap: Vec<(TaskId, TaskState, Vec<TaskId>)> = self
            .tasks
            .iter()
            .map(|t| (t.task_id, t.state, t.depends_on.clone()))
            .collect();
        let state_of = |id: TaskId| snap.iter().find(|(tid, _, _)| *tid == id).map(|(_, s, _)| *s);
        for task in &mut self.tasks {
            if task.state != TaskState::Pending {
                continue;
            }
            let mut all_done = true;
            let mut unreachable = false;
            for dep in &task.depends_on {
                match state_of(*dep) {
                    Some(TaskState::Done) => {}
                    Some(TaskState::Failed) | Some(TaskState::Blocked) | Some(TaskState::Skipped) => {
                        unreachable = true;
                    }
                    // 依赖仍在进行/pending -> 尚未就绪
                    _ => all_done = false,
                }
            }
            let next = if unreachable {
                Some(TaskState::Blocked)
            } else if all_done {
                Some(TaskState::Ready)
            } else {
                None
            };
            if let Some(next) = next {
                if can_transition(task.state, next) {
                    task.state = next;
                    task.updated_at_ms = now_ms;
                    changes.push((task.task_id, next));
                }
            }
        }
        if !changes.is_empty() {
            self.updated_at_ms = now_ms;
        }
        changes
    }

    /// 依赖变更后，把下游依赖它的 Pending 任务重算（如 gate 拒绝后传播 Blocked）。
    pub fn propagate_blocked(&mut self, now_ms: u64) -> Vec<(TaskId, TaskState)> {
        self.resolve_ready(now_ms)
    }

    /// 是否有活跃（未终态）任务。
    pub fn has_active(&self) -> bool {
        self.tasks.iter().any(|t| !t.state.is_terminal())
    }

    /// 依据任务状态汇总 Run 状态。
    pub fn recompute_status(&mut self, now_ms: u64) {
        if self.tasks.is_empty() {
            self.status = RunStatus::Planning;
            return;
        }
        if self.status == RunStatus::Cancelled {
            return;
        }
        let any_failed = self
            .tasks
            .iter()
            .any(|t| matches!(t.state, TaskState::Failed | TaskState::Blocked));
        let all_terminal = self.tasks.iter().all(|t| t.state.is_terminal());
        if any_failed {
            // 只有当没有活跃任务在收尾时才整体判失败（避免误杀仍在跑的独立分支）。
            if all_terminal {
                self.status = RunStatus::Failed;
            } else {
                self.status = RunStatus::Running;
            }
        } else if all_terminal {
            self.status = RunStatus::Succeeded;
        } else if self.tasks.iter().all(|t| t.state == TaskState::Pending) {
            self.status = RunStatus::Planning;
        } else {
            self.status = RunStatus::Running;
        }
        self.updated_at_ms = now_ms;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::path::PathBuf;

    fn run_with_tasks() -> Run {
        Run::new("run-t".into(), "目标".into(), PathBuf::from("/tmp/repo"), "base", 0)
    }

    fn spec(title: &str, deps: Vec<TaskId>) -> TaskSpec {
        TaskSpec {
            title: title.into(),
            prompt: format!("do {title}"),
            depends_on: deps,
            gate: Gate::Auto,
            timeout_secs: 60,
            keep_worktree: false,
            verify: VerifyRule::NonEmptyCommit,
        }
    }

    #[test]
    fn dependency_dag_advances_only_when_upstream_done() {
        let mut run = run_with_tasks();
        let a = run.add_task(spec("A", vec![]), 1).unwrap();
        let b = run.add_task(spec("B", vec![a]), 2).unwrap();
        let c = run.add_task(spec("C", vec![b]), 3).unwrap();

        let changes = run.resolve_ready(10);
        assert_eq!(changes, vec![(a, TaskState::Ready)]);
        assert_eq!(run.task(b).unwrap().state, TaskState::Pending);
        assert_eq!(run.task(c).unwrap().state, TaskState::Pending);

        run.task_mut(a).unwrap().state = TaskState::Done;
        let changes = run.resolve_ready(20);
        assert_eq!(changes, vec![(b, TaskState::Ready)]);
        assert_eq!(run.task(c).unwrap().state, TaskState::Pending);

        run.task_mut(b).unwrap().state = TaskState::Done;
        run.resolve_ready(30);
        assert_eq!(run.task(c).unwrap().state, TaskState::Ready);
    }

    #[test]
    fn failed_upstream_blocks_downstream() {
        let mut run = run_with_tasks();
        let a = run.add_task(spec("A", vec![]), 1).unwrap();
        let b = run.add_task(spec("B", vec![a]), 2).unwrap();
        run.task_mut(a).unwrap().state = TaskState::Failed;
        let changes = run.resolve_ready(10);
        assert_eq!(changes, vec![(b, TaskState::Blocked)]);
    }

    #[test]
    fn illegal_transition_is_rejected() {
        assert!(!can_transition(TaskState::Done, TaskState::Ready));
        assert!(!can_transition(TaskState::Failed, TaskState::Dispatched));
        assert!(can_transition(TaskState::Pending, TaskState::Ready));
        assert!(can_transition(TaskState::Ready, TaskState::Dispatched));

        let mut run = run_with_tasks();
        let a = run.add_task(spec("A", vec![]), 1).unwrap();
        let node = run.task_mut(a).unwrap();
        // Pending -> Dispatched 非法（必须先 Ready）。
        assert!(node.transition(TaskState::Dispatched, 2).is_err());
        assert_eq!(node.state, TaskState::Pending);
        // 合法路径。
        node.transition(TaskState::Ready, 3).unwrap();
        node.transition(TaskState::Dispatched, 4).unwrap();
        assert_eq!(node.state, TaskState::Dispatched);
    }

    #[test]
    fn add_task_rejects_missing_dependency_and_empty_prompt() {
        let mut run = run_with_tasks();
        let mut bad = spec("X", vec![999]);
        assert!(run.add_task(bad.clone(), 1).is_err());
        bad.prompt = "  ".into();
        assert!(run.add_task(bad, 1).is_err());
    }

    #[test]
    fn run_status_tracks_terminal_tasks() {
        let mut run = run_with_tasks();
        let a = run.add_task(spec("A", vec![]), 1).unwrap();
        run.resolve_ready(2);
        run.task_mut(a).unwrap().state = TaskState::Done;
        run.recompute_status(3);
        assert_eq!(run.status, RunStatus::Succeeded);

        let mut run2 = run_with_tasks();
        let b = run2.add_task(spec("B", vec![]), 1).unwrap();
        run2.task_mut(b).unwrap().state = TaskState::Failed;
        run2.recompute_status(2);
        assert_eq!(run2.status, RunStatus::Failed);
    }
}
