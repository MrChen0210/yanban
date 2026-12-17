//! 派发与调度：并发许可（复用 MAX_CONCURRENT_TASKS=3）、worktree、executor、
//! 事件生成、超时/打转/取消与 decision gate。
//!
//! `tick` 是纯状态机推进（拉流、应用 worker_done、超时、依赖求解），不直接
//! 开窗；真正拉起 worker 的是 `dispatch` / `dispatch_ready`，由上层（桌面引擎
//! 或 CLI）驱动，并把 `on_window` 回调用于打开/复用 worker 窗口。

use std::time::{Duration, Instant};

use super::handle::AgentHandle;
use super::inbox::{Message, MessageKind};
use super::run::{DoneStatus, Gate, TaskState, WorkerDone};
use super::worker::WorkerPoll;
use super::worktree::WorktreeManager;
use super::{build_task_prompt, DispatchReceipt, Inner, OrchEvent, Orchestrator, RunView, TaskId};
use crate::agent::MAX_CONCURRENT_TASKS;

enum PollOutcome {
    Done(WorkerDone),
    Failed(String),
    Timeout,
}

impl Orchestrator {
    /// 派发单个任务到独立 worktree + worker 子进程。幂等：已派发则复用。
    pub fn dispatch(
        &self,
        run_id: &str,
        task_id: TaskId,
        on_window: &dyn Fn(&AgentHandle) -> Result<(), String>,
    ) -> Result<DispatchReceipt, String> {
        let (receipt, handle) = {
            let mut inner = self.inner.lock().unwrap();
            self.spawn_task(&mut inner, run_id, task_id)?
        };
        on_window(&handle)?;
        Ok(receipt)
    }

    /// 派发当前所有 Ready 任务（受全局并发 3 限制），返回成功派发的回执。
    pub fn dispatch_ready(
        &self,
        run_id: &str,
        on_window: &dyn Fn(&AgentHandle) -> Result<(), String>,
    ) -> Result<Vec<DispatchReceipt>, String> {
        let mut receipts = Vec::new();
        let mut handles = Vec::new();
        {
            let mut inner = self.inner.lock().unwrap();
            Self::ensure_loaded(&mut inner, &self.store, run_id)?;
            let ready: Vec<TaskId> = {
                let run = inner.runs.get(run_id).ok_or("run 不存在")?;
                run.tasks.iter().filter(|t| t.state == TaskState::Ready).map(|t| t.task_id).collect()
            };
            for tid in ready {
                if inner.workers.len() >= MAX_CONCURRENT_TASKS {
                    break;
                }
                match self.spawn_task(&mut inner, run_id, tid) {
                    Ok((receipt, handle)) => {
                        receipts.push(receipt);
                        handles.push(handle);
                    }
                    Err(_) => continue, // 单个失败不阻断其它可派发任务
                }
            }
        }
        for handle in &handles {
            on_window(handle)?;
        }
        Ok(receipts)
    }

    /// 内部：真正拉起 worker（调用方持锁）。返回 (回执, 句柄)。
    fn spawn_task(
        &self,
        inner: &mut Inner,
        run_id: &str,
        task_id: TaskId,
    ) -> Result<(DispatchReceipt, AgentHandle), String> {
        Self::ensure_loaded(inner, &self.store, run_id)?;
        let key = (run_id.to_string(), task_id);

        // 幂等复用：已有活动 worker。
        if inner.workers.contains_key(&key) {
            let handle = AgentHandle::worker(run_id, task_id);
            return Ok((DispatchReceipt { handle: handle.clone(), task_id, reused: true }, handle));
        }
        if inner.workers.len() >= MAX_CONCURRENT_TASKS {
            return Err(format!("并发已达上限 {MAX_CONCURRENT_TASKS}，任务 {task_id} 需排队"));
        }

        let now = super::now_ms();
        let (repo_root, run_base) = {
            let run = inner.runs.get(run_id).ok_or("run 不存在")?;
            (run.repo_root.clone(), run.base_commit.clone())
        };
        // 校验状态 + 收集依赖分支（仅单依赖时从该分支派生，保证线性链可见上游产物）。
        let (task_clone, dep_branch) = {
            let run = inner.runs.get(run_id).ok_or("run 不存在")?;
            let task = run.task(task_id).ok_or(format!("任务 {task_id} 不存在"))?;
            if task.awaiting_gate() {
                return Err(format!("任务 {task_id} 正在等待 gate 审批，不可重复派发"));
            }
            if !matches!(task.state, TaskState::Ready | TaskState::Interrupted) {
                return Err(format!("任务 {task_id} 当前状态 {} 不可派发（需 ready）", task.state.key()));
            }
            let mut dep_branch = None;
            if task.depends_on.len() == 1 {
                let dep = task.depends_on[0];
                if let Some(node) = run.task(dep) {
                    if node.state == TaskState::Done {
                        dep_branch = Some(WorktreeManager::branch_name(run_id, dep));
                    }
                }
            }
            (task.clone(), dep_branch)
        };

        let from = dep_branch.unwrap_or(run_base.clone());
        let wm = WorktreeManager::new(&repo_root, run_base.clone());
        let mut lease = wm.create(run_id, task_id, &from)?;
        lease.log_dir = self.store.worker_log_dir(run_id, task_id);

        // 稳定 prompt（前缀固定 + 依赖摘要尾部）。
        let mut prompt_node = task_clone.clone();
        prompt_node.prompt = {
            let run = inner.runs.get(run_id).unwrap();
            build_task_prompt(run, &task_clone)
        };

        // 拉子进程。
        let handle = self.executor.spawn(&prompt_node, &lease)?;

        // 更新任务字段与状态。
        {
            let run = inner.runs.get_mut(run_id).unwrap();
            let task = run.task_mut(task_id).unwrap();
            if task.state == TaskState::Interrupted {
                task.transition(TaskState::Ready, now)?;
            }
            task.transition(TaskState::Dispatched, now)?;
            task.base_commit = lease.base_commit.clone();
            task.branch = lease.branch.clone();
            task.worktree = Some(lease.path.clone());
            task.dispatch_count += 1;
            task.gate_approved = None;
        }
        inner.workers.insert(key.clone(), handle);
        inner
            .deadlines
            .insert(key, Instant::now() + Duration::from_secs(task_clone.timeout_secs.max(1)));
        Self::persist(inner, &self.store, run_id)?;

        let agent_handle = AgentHandle::worker(run_id, task_id);
        Ok((DispatchReceipt { handle: agent_handle.clone(), task_id, reused: false }, agent_handle))
    }

    /// 状态机推进：拉流 → 应用 worker_done → 超时 → 打转 → 依赖求解 → Run 状态。
    pub fn tick(&self, run_id: &str) -> Result<Vec<OrchEvent>, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = super::now_ms();
        let mut events = Vec::new();

        let keys: Vec<(String, TaskId)> =
            inner.workers.keys().filter(|(r, _)| r == run_id).cloned().collect();

        // 1) 拉流（流式 NDJSON 行）。
        for key in &keys {
            if let Some(h) = inner.workers.get_mut(key) {
                while let Some(line) = h.try_recv_line() {
                    events.push(OrchEvent::Stream { run_id: run_id.to_string(), task_id: key.1, line });
                }
            }
        }

        // 2) 轮询进程状态。
        let mut finished: Vec<((String, TaskId), PollOutcome)> = Vec::new();
        for key in &keys {
            if let Some(h) = inner.workers.get_mut(key) {
                match h.poll() {
                    Ok(WorkerPoll::Running) => {}
                    Ok(WorkerPoll::Done(done)) => finished.push((key.clone(), PollOutcome::Done(done))),
                    Ok(WorkerPoll::Failed { reason }) => finished.push((key.clone(), PollOutcome::Failed(reason))),
                    Err(e) => finished.push((key.clone(), PollOutcome::Failed(e))),
                }
            }
        }
        for (key, _) in &finished {
            inner.workers.remove(key);
            inner.deadlines.remove(key);
        }

        // 3) 超时：kill 并判 Failed(timeout)。
        let mut timedout: Vec<(String, TaskId)> = Vec::new();
        for key in &keys {
            if let Some(deadline) = inner.deadlines.get(key) {
                if Instant::now() >= *deadline && inner.workers.contains_key(key) {
                    if let Some(h) = inner.workers.get_mut(key) {
                        let _ = h.kill();
                    }
                    timedout.push(key.clone());
                }
            }
        }
        for key in &timedout {
            inner.workers.remove(key);
            inner.deadlines.remove(key);
            finished.push((key.clone(), PollOutcome::Timeout));
        }

        // 4) 应用结束结果：写 inbox + 更新任务状态。
        for ((_, tid), outcome) in finished {
            let done = match outcome {
                PollOutcome::Done(d) => d,
                PollOutcome::Failed(reason) => WorkerDone {
                    run_id: run_id.to_string(),
                    task_id: tid,
                    status: DoneStatus::Failed,
                    exit_code: None,
                    summary: String::new(),
                    commit: None,
                    changed_files: Vec::new(),
                    log_ref: format!("workers/{tid}/log.ndjson"),
                    reason: Some(reason),
                    at_ms: now,
                    verified: false,
                },
                PollOutcome::Timeout => WorkerDone {
                    run_id: run_id.to_string(),
                    task_id: tid,
                    status: DoneStatus::Timeout,
                    exit_code: None,
                    summary: String::from("worker 墙钟超时被终止"),
                    commit: None,
                    changed_files: Vec::new(),
                    log_ref: format!("workers/{tid}/log.ndjson"),
                    reason: Some("超时：超过任务 timeout_secs，已 kill 子进程".into()),
                    at_ms: now,
                    verified: false,
                },
            };

            // 写 inbox（只追加、fsync）。
            let inbox = self.store.inbox(run_id);
            let payload = serde_json::to_value(&done).unwrap_or(serde_json::json!({}));
            let message = Message {
                seq: 0,
                run_id: run_id.to_string(),
                task_id: tid,
                from: AgentHandle::worker(run_id, tid),
                kind: MessageKind::WorkerDone,
                payload,
                at_ms: now,
            };
            let _ = inbox.append(message);

            let gate = inner
                .runs
                .get(run_id)
                .and_then(|r| r.task(tid))
                .map(|t| t.gate)
                .unwrap_or(Gate::Auto);
            let mut new_state = None;
            {
                let run = inner.runs.get_mut(run_id).ok_or("run 不存在")?;
                let task = run.task_mut(tid).ok_or(format!("任务 {tid} 不存在"))?;
                task.result = Some(done.clone());
                task.updated_at_ms = now;
                if done.status == DoneStatus::Ok {
                    if gate == Gate::Manual {
                        // 保持 Dispatched，等待 gate 审批（awaiting_gate）。
                        task.gate_approved = None;
                    } else {
                        task.transition(TaskState::Done, now).ok();
                        new_state = Some(TaskState::Done);
                    }
                } else {
                    task.transition(TaskState::Failed, now).ok();
                    new_state = Some(TaskState::Failed);
                }
            }
            events.push(OrchEvent::WorkerDone {
                run_id: run_id.to_string(),
                task_id: tid,
                status: done.status,
                exit_code: done.exit_code,
                reason: done.reason.clone(),
            });
            if let Some(state) = new_state {
                events.push(OrchEvent::StateChanged { run_id: run_id.to_string(), task_id: tid, state: state.key().into() });
            }
            let _ = Self::persist(&mut inner, &self.store, run_id);
        }

        // 5) 打转检测：同一任务重复派发达 3 次仍无终态且当前无活动 worker -> Failed。
        {
            let mut spin_failed = Vec::new();
            if let Some(run) = inner.runs.get(run_id) {
                for task in &run.tasks {
                    if !task.state.is_terminal()
                        && task.dispatch_count >= 3
                        && !inner.workers.contains_key(&(run_id.to_string(), task.task_id))
                    {
                        spin_failed.push(task.task_id);
                    }
                }
            }
            for tid in spin_failed {
                if let Some(run) = inner.runs.get_mut(run_id) {
                    if let Some(task) = run.task_mut(tid) {
                        let _ = task.transition(TaskState::Failed, now);
                        task.updated_at_ms = now;
                        if task.result.is_none() {
                            task.result = Some(WorkerDone {
                                run_id: run_id.to_string(),
                                task_id: tid,
                                status: DoneStatus::Failed,
                                exit_code: None,
                                summary: String::new(),
                                commit: None,
                                changed_files: Vec::new(),
                                log_ref: format!("workers/{tid}/log.ndjson"),
                                reason: Some("打转：连续派发 3 次无状态推进，判定卡死".into()),
                                at_ms: now,
                                verified: false,
                            });
                        }
                    }
                }
                events.push(OrchEvent::StateChanged { run_id: run_id.to_string(), task_id: tid, state: TaskState::Failed.key().into() });
            }
        }

        // 6) 仍存活的 worker 对应任务置 Running（首次确认进程存活）。
        let running_keys: Vec<TaskId> =
            inner.workers.keys().filter(|(r, _)| r == run_id).map(|(_, t)| *t).collect();
        if !running_keys.is_empty() {
            if let Some(run) = inner.runs.get_mut(run_id) {
                for tid in running_keys {
                    if let Some(task) = run.task_mut(tid) {
                        if task.state == TaskState::Dispatched && !task.awaiting_gate() {
                            let _ = task.transition(TaskState::Running, now);
                        }
                    }
                }
            }
        }

        // 7) 依赖求解 + Run 状态。
        let changes = inner.runs.get_mut(run_id).map(|r| r.resolve_ready(now)).unwrap_or_default();
        for (tid, state) in changes {
            events.push(OrchEvent::StateChanged { run_id: run_id.to_string(), task_id: tid, state: state.key().into() });
        }
        if let Some(run) = inner.runs.get_mut(run_id) {
            run.recompute_status(now);
        }
        Self::persist(&mut inner, &self.store, run_id)?;

        if let Some(run) = inner.runs.get(run_id) {
            events.push(OrchEvent::RunUpdated { run_id: run_id.to_string(), status: run.status_str() });
        }
        Ok(events)
    }

    /// decision gate：对等待审批的 manual 任务放行/拒绝，并推进依赖。
    pub fn gate(&self, run_id: &str, task_id: TaskId, approve: bool, note: &str) -> Result<RunView, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = super::now_ms();
        {
            let run = inner.runs.get_mut(run_id).ok_or("run 不存在")?;
            let task = run.task_mut(task_id).ok_or(format!("任务 {task_id} 不存在"))?;
            if !task.awaiting_gate() {
                return Err(format!("任务 {task_id} 不在待审批状态（gate=manual 且 worker 已完成）"));
            }
            task.gate_approved = Some(approve);
            task.updated_at_ms = now;
            if approve {
                task.transition(TaskState::Done, now)?;
            } else {
                task.transition(TaskState::Failed, now)?;
                if let Some(result) = task.result.as_mut() {
                    result.reason = Some(if note.trim().is_empty() { "总控拒绝放行".into() } else { note.to_string() });
                }
            }
        }
        {
            let run = inner.runs.get_mut(run_id).unwrap();
            run.resolve_ready(now);
            run.recompute_status(now);
            let view = RunView::from_run(run);
            Self::persist(&mut inner, &self.store, run_id)?;
            Ok(view)
        }
    }

    /// 取消任务：kill 子进程并置 Interrupted（pending 则跳过），下游转 Blocked。
    pub fn cancel_task(&self, run_id: &str, task_id: TaskId) -> Result<RunView, String> {        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = super::now_ms();
        let key = (run_id.to_string(), task_id);
        if let Some(handle) = inner.workers.get_mut(&key) {
            let _ = handle.kill();
        }
        inner.workers.remove(&key);
        inner.deadlines.remove(&key);
        {
            let run = inner.runs.get_mut(run_id).ok_or("run 不存在")?;
            let task = run.task_mut(task_id).ok_or(format!("任务 {task_id} 不存在"))?;
            if task.state.is_terminal() {
                return Err(format!("任务 {task_id} 已结束，无法取消"));
            }
            let target = match task.state {
                TaskState::Pending => TaskState::Skipped,
                _ => TaskState::Interrupted,
            };
            task.transition(target, now)?;
            task.updated_at_ms = now;
        }
        // 记一条 status 邮件便于审计。
        let _ = self.store.inbox(run_id).append(Message {
            seq: 0,
            run_id: run_id.to_string(),
            task_id,
            from: AgentHandle::orchestrator(run_id),
            kind: MessageKind::Status,
            payload: serde_json::json!({"cancelled": true, "task_id": task_id}),
            at_ms: now,
        });
        {
            let run = inner.runs.get_mut(run_id).unwrap();
            run.resolve_ready(now);
            run.recompute_status(now);
            let view = RunView::from_run(run);
            Self::persist(&mut inner, &self.store, run_id)?;
            Ok(view)
        }
    }

    /// 应用一条外部 worker_done（外部 worker 汇报 / CLI 补录 / 恢复重放）：
    /// 写 inbox + 落任务状态 + 推进依赖。与 tick 内部应用等价，但不需要活进程。
    pub fn apply_worker_done(&self, run_id: &str, done: WorkerDone) -> Result<RunView, String> {
        let mut inner = self.inner.lock().unwrap();
        Self::ensure_loaded(&mut inner, &self.store, run_id)?;
        let now = super::now_ms();
        let tid = done.task_id;

        let inbox = self.store.inbox(run_id);
        let payload = serde_json::to_value(&done).unwrap_or(serde_json::json!({}));
        let _ = inbox.append(Message {
            seq: 0,
            run_id: run_id.to_string(),
            task_id: tid,
            from: AgentHandle::worker(run_id, tid),
            kind: MessageKind::WorkerDone,
            payload,
            at_ms: now,
        });

        {
            let run = inner.runs.get_mut(run_id).ok_or("run 不存在")?;
            let task = run.task_mut(tid).ok_or(format!("任务 {tid} 不存在"))?;
            if task.state.is_terminal() {
                return Err(format!("任务 {tid} 已结束，忽略重复 worker_done"));
            }
            // 若任务尚未进入分派态，先合法地走到 Dispatched。
            if !task.state.is_active() {
                let _ = task.transition(TaskState::Ready, now);
                let _ = task.transition(TaskState::Dispatched, now);
            }
            task.result = Some(done.clone());
            task.updated_at_ms = now;
            if done.status == DoneStatus::Ok {
                if task.gate == Gate::Manual {
                    task.gate_approved = None; // 等待 gate 审批
                } else {
                    let _ = task.transition(TaskState::Done, now);
                }
            } else {
                let _ = task.transition(TaskState::Failed, now);
            }
        }
        let run = inner.runs.get_mut(run_id).unwrap();
        run.resolve_ready(now);
        run.recompute_status(now);
        let view = RunView::from_run(run);
        Self::persist(&mut inner, &self.store, run_id)?;
        Ok(view)
    }
}
