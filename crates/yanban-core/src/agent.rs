//! Multi-agent scheduling core shared by the desktop shell and (future) Android.
//!
//! Rules:
//! * at most `MAX_CONCURRENT_TASKS` tasks are `running` at once, across windows,
//!   projects, parent tasks and subtasks;
//! * extra submissions wait in a single FIFO queue and are promoted in submit
//!   order whenever a slot is released by completion, failure, pause or cancel;
//! * a paused task never occupies a slot and is re-queued in its original order;
//! * cancel/interrupt and failure keep the task and its messages for recovery;
//! * a task may dispatch subtasks at most `MAX_DISPATCH_DEPTH` levels deep;
//! * a model switch made while queued/running/paused applies to the next round
//!   of that task and is reported separately from the model actually running.

use serde::{Deserialize, Serialize};

pub const MAX_CONCURRENT_TASKS: usize = 3;
pub const MAX_DISPATCH_DEPTH: u8 = 2;
pub const AGENT_SCHEMA_VERSION: u32 = 1;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum TaskState {
    Queued,
    Running,
    Paused,
    Done,
    Failed,
    Interrupted,
}

impl TaskState {
    pub fn key(self) -> &'static str {
        match self {
            Self::Queued => "queued",
            Self::Running => "running",
            Self::Paused => "paused",
            Self::Done => "done",
            Self::Failed => "failed",
            Self::Interrupted => "interrupted",
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Queued => "排队中",
            Self::Running => "运行中",
            Self::Paused => "已暂停",
            Self::Done => "已完成",
            Self::Failed => "失败",
            Self::Interrupted => "已中断",
        }
    }

    pub fn is_terminal(self) -> bool {
        matches!(self, Self::Done | Self::Failed | Self::Interrupted)
    }

    pub fn is_active(self) -> bool {
        matches!(self, Self::Queued | Self::Running | Self::Paused)
    }
}

impl<'de> Deserialize<'de> for TaskState {
    /// Accepts the canonical snake_case keys and the legacy (schema 1) Chinese
    /// status strings so old snapshots stay readable after an upgrade.
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let raw = String::deserialize(deserializer)?;
        Ok(match raw.as_str() {
            "queued" => Self::Queued,
            "running" => Self::Running,
            "paused" => Self::Paused,
            "done" => Self::Done,
            "failed" => Self::Failed,
            "interrupted" => Self::Interrupted,
            other => {
                let text = other.trim();
                if text.starts_with("已中断") || text.contains("中断") {
                    Self::Interrupted
                } else if text.starts_with("已暂停") {
                    Self::Paused
                } else if text.starts_with("已完成") || text == "完成" {
                    Self::Done
                } else if text.starts_with("未完成") || text.starts_with("失败") {
                    Self::Failed
                } else if text.starts_with("正在") || text.starts_with("进行中") || text == "运行中" {
                    Self::Running
                } else {
                    Self::Queued
                }
            }
        })
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ModelSwitch {
    pub from_channel: String,
    pub from_model: String,
    pub to_channel: String,
    pub to_model: String,
    pub at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Verdict {
    pub passed: bool,
    pub reason: String,
    pub at_ms: u64,
    pub by: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AgentTask {
    #[serde(default)] pub reasoning_effort: Option<String>,
    #[serde(default)] pub pending_effort: Option<String>,
    pub task_id: u64,
    pub order: u64,
    #[serde(default)]
    pub parent_task_id: Option<u64>,
    #[serde(default)]
    pub depth: u8,
    pub state: TaskState,
    pub channel_id: String,
    pub model: String,
    /// Model selected for the next round while the current round keeps running.
    #[serde(default)]
    pub pending_channel_id: Option<String>,
    #[serde(default)]
    pub pending_model: Option<String>,
    #[serde(default)]
    pub model_switches: Vec<ModelSwitch>,
    #[serde(default)]
    pub verdict: Option<Verdict>,
    #[serde(default)]
    pub acceptance_for: Option<u64>,
    pub created_at_ms: u64,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct TaskCounts {
    pub running: usize,
    pub queued: usize,
    pub paused: usize,
    pub done: usize,
    pub failed: usize,
    pub interrupted: usize,
}

#[derive(Debug, Clone)]
pub struct AgentScheduler {
    tasks: Vec<AgentTask>,
    next_id: u64,
    next_order: u64,
}

impl Default for AgentScheduler {
    fn default() -> Self {
        Self { tasks: Vec::new(), next_id: 0, next_order: 0 }
    }
}

impl AgentScheduler {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn tasks(&self) -> &[AgentTask] {
        &self.tasks
    }

    /// Highest allocated id (the next submit returns `peek_next_id + 1`).
    pub fn peek_next_id(&self) -> u64 {
        self.next_id
    }

    /// Keep id allocation above a value restored from a snapshot.
    pub fn reserve_id(&mut self, next_id: u64) {
        if next_id > self.next_id {
            self.next_id = next_id;
        }
    }

    pub fn task(&self, id: u64) -> Option<&AgentTask> {
        self.tasks.iter().find(|task| task.task_id == id)
    }

    pub fn task_mut(&mut self, id: u64) -> Option<&mut AgentTask> {
        self.tasks.iter_mut().find(|task| task.task_id == id)
    }

    pub fn running_count(&self) -> usize {
        self.tasks.iter().filter(|task| task.state == TaskState::Running).count()
    }

    pub fn counts(&self) -> TaskCounts {
        let mut counts = TaskCounts::default();
        for task in &self.tasks {
            match task.state {
                TaskState::Queued => counts.queued += 1,
                TaskState::Running => counts.running += 1,
                TaskState::Paused => counts.paused += 1,
                TaskState::Done => counts.done += 1,
                TaskState::Failed => counts.failed += 1,
                TaskState::Interrupted => counts.interrupted += 1,
            }
        }
        counts
    }

    /// Admit a task. A free slot starts it immediately, otherwise it queues.
    pub fn submit(&mut self, channel_id: &str, model: &str, now_ms: u64) -> u64 {
        let id = self.allocate();
        let state = if self.running_count() < MAX_CONCURRENT_TASKS { TaskState::Running } else { TaskState::Queued };
        self.tasks.push(AgentTask {
            reasoning_effort: (channel_id=="xingchi").then(||"persistent".into()), pending_effort: None,
            task_id: id,
            order: self.next_order,
            parent_task_id: None,
            depth: 0,
            state,
            channel_id: channel_id.to_string(),
            model: model.to_string(),
            pending_channel_id: None,
            pending_model: None,
            model_switches: Vec::new(),
            verdict: None,
            acceptance_for: None,
            created_at_ms: now_ms,
        });
        self.next_order += 1;
        id
    }

    /// Create a subtask for `parent_id`. Depth is the number of dispatch hops;
    /// a task at `MAX_DISPATCH_DEPTH` cannot dispatch further.
    pub fn dispatch(&mut self, parent_id: u64, channel_id: &str, model: &str, now_ms: u64, acceptance_for: Option<u64>) -> Result<u64, String> {
        let (depth, parent_state) = {
            let parent = self.task(parent_id).ok_or("找不到派发方任务")?;
            (parent.depth, parent.state)
        };
        if parent_state.is_active() {
            return Err("派发方任务正在运行或暂停，请等待本轮完成后再派发子任务".into());
        }
        if depth >= MAX_DISPATCH_DEPTH {
            return Err(format!("已达到最大派发深度 {MAX_DISPATCH_DEPTH} 层，不能继续派发子任务"));
        }
        let id = self.submit(channel_id, model, now_ms);
        if let Some(task) = self.task_mut(id) {
            task.parent_task_id = Some(parent_id);
            task.depth = depth + 1;
            task.acceptance_for = acceptance_for;
        }
        Ok(id)
    }

    fn allocate(&mut self) -> u64 {
        self.next_id += 1;
        self.next_id
    }

    /// Release a slot and promote queued tasks in submission order.
    fn promote(&mut self) {
        while self.running_count() < MAX_CONCURRENT_TASKS {
            let next = self
                .tasks
                .iter()
                .filter(|task| task.state == TaskState::Queued)
                .min_by_key(|task| (task.order, task.task_id))
                .map(|task| task.task_id);
            match next {
                Some(id) => {
                    if let Some(task) = self.task_mut(id) {
                        task.state = TaskState::Running;
                    }
                }
                None => break,
            }
        }
    }

    pub fn pause(&mut self, id: u64) -> Result<TaskState, String> {
        let task = self.task_mut(id).ok_or("找不到任务")?;
        match task.state {
            TaskState::Running | TaskState::Queued => {
                task.state = TaskState::Paused;
            }
            other => return Err(format!("{} 状态不能暂停", other.label())),
        }
        self.promote();
        Ok(TaskState::Paused)
    }

    /// Resume re-enters the queue at the original submission position; if a slot
    /// is free it starts immediately. Already appended messages are never replayed.
    pub fn resume(&mut self, id: u64) -> Result<TaskState, String> {
        {
            let task = self.task_mut(id).ok_or("找不到任务")?;
            if task.state != TaskState::Paused {
                return Err(format!("{} 状态不能恢复", task.state.label()));
            }
            task.state = TaskState::Queued;
        }
        self.promote();
        Ok(self.task(id).map(|task| task.state).unwrap_or(TaskState::Queued))
    }

    pub fn cancel(&mut self, id: u64) -> Result<TaskState, String> {
        {
            let task = self.task_mut(id).ok_or("找不到任务")?;
            match task.state {
                TaskState::Queued | TaskState::Running | TaskState::Paused => {
                    task.state = TaskState::Interrupted;
                }
                other => return Err(format!("{} 状态不能取消", other.label())),
            }
        }
        self.promote();
        Ok(TaskState::Interrupted)
    }

    /// Complete a running task. Results arriving after pause/cancel are ignored.
    pub fn finish(&mut self, id: u64, ok: bool) -> Result<TaskState, String> {
        {
            let task = self.task_mut(id).ok_or("找不到任务")?;
            if task.state != TaskState::Running {
                return Err(format!("{} 状态不能结束本轮", task.state.label()));
            }
            task.state = if ok { TaskState::Done } else { TaskState::Failed };
        }
        self.promote();
        Ok(self.task(id).map(|task| task.state).unwrap_or(TaskState::Done))
    }

    /// Re-open a terminal task for a new user/follow-up round. It re-enters the
    /// normal queue (never bypassing the concurrency limit).
    pub fn reopen(&mut self, id: u64) -> Result<TaskState, String> {
        {
            let task = self.task_mut(id).ok_or("找不到任务")?;
            if !task.state.is_terminal() {
                return Err(format!("{} 状态不能开始新一轮", task.state.label()));
            }
            task.state = TaskState::Queued;
        }
        self.promote();
        Ok(self.task(id).map(|task| task.state).unwrap_or(TaskState::Queued))
    }

    /// Re-open a finished dispatcher task for an acceptance round.
    pub fn reopen_for_acceptance(&mut self, id: u64, child_id: u64) -> Result<TaskState, String> {
        if !self.task(id).map(|task| task.state.is_terminal()).unwrap_or(false) {
            return Err("只有已结束的派发方任务才能进入验收轮".into());
        }
        self.reopen(id)?;
        if let Some(task) = self.task_mut(id) {
            task.acceptance_for = Some(child_id);
        }
        Ok(self.task(id).map(|task| task.state).unwrap_or(TaskState::Queued))
    }

    /// Switch a task to another channel/model. While the task is active the
    /// switch is stored as pending and only the next round uses it.
    pub fn switch_model(&mut self, id: u64, channel_id: &str, model: &str, now_ms: u64) -> Result<bool, String> {
        if channel_id.trim().is_empty() || model.trim().is_empty() {
            return Err("模型切换必须同时指定通道与模型".into());
        }
        let task = self.task_mut(id).ok_or("找不到任务")?;
        if !task.state.is_active() {
            return Err(format!("{} 状态不能切换模型", task.state.label()));
        }
        let pending = task.state == TaskState::Running;
        task.model_switches.push(ModelSwitch {
            from_channel: task.channel_id.clone(),
            from_model: task.model.clone(),
            to_channel: channel_id.to_string(),
            to_model: model.to_string(),
            at_ms: now_ms,
        });
        if pending {
            task.pending_channel_id = Some(channel_id.to_string());
            task.pending_model = Some(model.to_string());
        } else {
            task.channel_id = channel_id.to_string();
            task.model = model.to_string();
            task.pending_channel_id = None;
            task.pending_model = None;
        }
        Ok(pending)
    }

    /// Called by the executor when a round actually starts. Applies any pending
    /// switch so the new model is used for this round only.
    pub fn begin_round(&mut self, id: u64) -> Result<(String, String), String> {
        let task = self.task_mut(id).ok_or("找不到任务")?;
        if task.state != TaskState::Running {
            return Err("任务不在运行状态".into());
        }
        if let (Some(channel), Some(model)) = (task.pending_channel_id.take(), task.pending_model.take()) {
            task.channel_id = channel;
            task.model = model;
        }
        Ok((task.channel_id.clone(), task.model.clone()))
    }

    /// Model actually used by the current/last round (pending switch excluded).
    pub fn active_model(&self, id: u64) -> Option<(&str, &str)> {
        self.task(id).map(|task| (task.channel_id.as_str(), task.model.as_str()))
    }

    pub fn set_verdict(&mut self, id: u64, passed: bool, reason: &str, by: &str, now_ms: u64) -> Result<(), String> {
        let task = self.task_mut(id).ok_or("找不到任务")?;
        task.verdict = Some(Verdict { passed, reason: reason.to_string(), at_ms: now_ms, by: by.to_string() });
        Ok(())
    }

    /// Restore scheduler state from a session snapshot.
    pub fn restore(tasks: Vec<AgentTask>) -> Self {
        let next_id = tasks.iter().map(|task| task.task_id).max().unwrap_or(0);
        let next_order = tasks.iter().map(|task| task.order).max().map(|order| order + 1).unwrap_or(0);
        Self { tasks, next_id, next_order }
    }

    /// After a restart no request is actually in flight: running tasks are
    /// reported as interrupted instead of silently looking alive.
    pub fn mark_restarted_tasks_interrupted(&mut self) {
        for task in &mut self.tasks {
            if matches!(task.state, TaskState::Running | TaskState::Queued) {
                task.state = TaskState::Interrupted;
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn scheduler_with(count: usize) -> (AgentScheduler, Vec<u64>) {
        let mut scheduler = AgentScheduler::new();
        let ids = (0..count).map(|index| scheduler.submit("xingchi", "gpt-6.1-sol", index as u64)).collect();
        (scheduler, ids)
    }

    #[test]
    fn fourth_task_queues_and_completion_promotes_in_order() {
        let (mut scheduler, ids) = scheduler_with(4);
        assert_eq!(scheduler.running_count(), 3);
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Queued);
        scheduler.finish(ids[0], true).unwrap();
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Running);
        assert_eq!(scheduler.counts().done, 1);
        assert_eq!(scheduler.counts().queued, 0);
    }

    #[test]
    fn pause_releases_a_slot_and_resume_requeues_in_original_order() {
        let (mut scheduler, ids) = scheduler_with(5);
        // ids[0..3] running, ids[3], ids[4] queued.
        scheduler.pause(ids[0]).unwrap();
        // The freed slot is filled immediately by the first queued task.
        assert_eq!(scheduler.counts().running, 3);
        assert_eq!(scheduler.counts().paused, 1);
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Running);
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Paused);
        // Pausing a queued task does not consume a slot either.
        scheduler.pause(ids[4]).unwrap();
        assert_eq!(scheduler.counts().running, 3);
        // All three slots are busy, so the resumed task re-enters the queue at
        // its original order instead of exceeding the limit.
        scheduler.resume(ids[0]).unwrap();
        assert_eq!(scheduler.counts().running, 3);
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Queued);
        assert_eq!(scheduler.task(ids[4]).unwrap().state, TaskState::Paused);
        scheduler.finish(ids[1], true).unwrap();
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Running);
    }

    #[test]
    fn failure_releases_a_slot_without_losing_the_task() {
        let (mut scheduler, ids) = scheduler_with(4);
        scheduler.finish(ids[0], false).unwrap();
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Failed);
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Running);
        assert_eq!(scheduler.counts().running, 3);
        assert!(scheduler.task(ids[0]).is_some());
    }

    #[test]
    fn cancel_interrupts_and_releases_slots() {
        let (mut scheduler, ids) = scheduler_with(4);
        scheduler.cancel(ids[1]).unwrap();
        assert_eq!(scheduler.task(ids[1]).unwrap().state, TaskState::Interrupted);
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Running);
        assert_eq!(scheduler.cancel(ids[1]).unwrap_err().contains("不能取消"), true);
    }

    #[test]
    fn model_switch_applies_to_next_round_while_running() {
        let (mut scheduler, ids) = scheduler_with(1);
        let pending = scheduler.switch_model(ids[0], "magpie", "workbuddy/deepseek-v4.1-flash", 10).unwrap();
        assert!(pending);
        assert_eq!(scheduler.active_model(ids[0]), Some(("xingchi", "gpt-6.1-sol")));
        let (channel, model) = scheduler.begin_round(ids[0]).unwrap();
        assert_eq!((channel.as_str(), model.as_str()), ("magpie", "workbuddy/deepseek-v4.1-flash"));
        assert_eq!(scheduler.task(ids[0]).unwrap().model_switches.len(), 1);
        // A second begin_round does not undo the applied switch.
        assert_eq!(scheduler.begin_round(ids[0]).unwrap().1, "workbuddy/deepseek-v4.1-flash");
    }

    #[test]
    fn model_switch_on_queued_task_applies_before_start() {
        let (mut scheduler, ids) = scheduler_with(4);
        assert!(!scheduler.switch_model(ids[3], "magpie", "m", 10).unwrap());
        scheduler.finish(ids[0], true).unwrap();
        let (channel, model) = scheduler.begin_round(ids[3]).unwrap();
        assert_eq!((channel.as_str(), model.as_str()), ("magpie", "m"));
    }

    #[test]
    fn finished_task_cannot_switch_or_pause() {
        let (mut scheduler, ids) = scheduler_with(1);
        scheduler.finish(ids[0], true).unwrap();
        assert!(scheduler.switch_model(ids[0], "magpie", "m", 10).is_err());
        assert!(scheduler.pause(ids[0]).is_err());
        assert!(scheduler.resume(ids[0]).is_err());
        assert!(scheduler.finish(ids[0], true).is_err());
    }

    #[test]
    fn dispatch_depth_is_limited_to_two_layers() {
        let mut scheduler = AgentScheduler::new();
        let root = scheduler.submit("xingchi", "gpt-6.1-sol", 1);
        scheduler.finish(root, true).unwrap();
        let child = scheduler.dispatch(root, "magpie", "m", 2, None).unwrap();
        scheduler.finish(child, true).unwrap();
        let grandchild = scheduler.dispatch(child, "xingchi", "gpt-6.1-sol", 3, None).unwrap();
        assert_eq!(scheduler.task(grandchild).unwrap().depth, 2);
        scheduler.finish(grandchild, true).unwrap();
        let error = scheduler.dispatch(grandchild, "magpie", "m", 4, None).unwrap_err();
        assert!(error.contains("最大派发深度"));
        // Dispatching from an active task is rejected instead of bypassing the queue.
        let active = scheduler.submit("xingchi", "gpt-6.1-sol", 5);
        assert!(scheduler.dispatch(active, "magpie", "m", 6, None).is_err());
    }

    #[test]
    fn acceptance_reopen_respects_concurrency_limit() {
        let (mut scheduler, ids) = scheduler_with(3);
        scheduler.finish(ids[0], true).unwrap();
        let child = scheduler.dispatch(ids[0], "magpie", "m", 10, None).unwrap();
        scheduler.finish(child, true).unwrap();
        scheduler.reopen_for_acceptance(ids[0], child).unwrap();
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Running);
        assert_eq!(scheduler.task(ids[0]).unwrap().acceptance_for, Some(child));
        scheduler.set_verdict(ids[0], true, "子任务回复符合要求", "app", 11).unwrap();
        assert!(scheduler.task(ids[0]).unwrap().verdict.as_ref().unwrap().passed);
    }

    #[test]
    fn restart_marks_inflight_tasks_interrupted() {
        let (mut scheduler, ids) = scheduler_with(4);
        scheduler.mark_restarted_tasks_interrupted();
        assert_eq!(scheduler.task(ids[0]).unwrap().state, TaskState::Interrupted);
        assert_eq!(scheduler.task(ids[3]).unwrap().state, TaskState::Interrupted);
        assert_eq!(scheduler.counts().running, 0);
    }
}







