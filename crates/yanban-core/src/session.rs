//! Cross-platform conversation history snapshot shared by desktop and Android.
//!
//! Schema history:
//! * v1 – status strings, single active request, no channel/parent metadata.
//! * v2 – canonical `TaskState`, channel/model, subtask parent/depth, verdicts,
//!        pin/archive/rename flags. v1 snapshots are still readable: missing
//!        fields fall back to defaults and legacy Chinese status strings are
//!        mapped by `TaskState`'s deserializer. The snapshot is rewritten as v2
//!        on the next persisted mutation, and unsupported newer versions are
//!        rejected without deleting the original file.
//! * v3 – frozen expert system prompt and team run/member mapping. v1/v2 default
//!        these fields; since 1.3.4 interrupted teams auto-resume on restart.
//! * v8 – per-round start/finish timestamps so the recent list can show the real
//!        running duration instead of inventing one in the UI.

use crate::agent::{TaskState, Verdict, MAX_DISPATCH_DEPTH};
use crate::ecosystem::Selection;
use serde::{Deserialize, Serialize};
use std::collections::BTreeSet;

pub const SESSION_SCHEMA_VERSION: u32 = 8;
pub const SESSION_MIN_SCHEMA_VERSION: u32 = 1;
/// Keep recent conversation tasks bounded so the rolling snapshot stays small.
pub const MAX_SESSION_TASKS: usize = 100;
/// Hard ceiling for one persisted session snapshot (64 MiB).
pub const MAX_SESSION_SNAPSHOT_BYTES: usize = 64 * 1024 * 1024;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ChatMessage {
    #[serde(default)]
    pub reasoning: String,
    /// user | assistant | system | error
    pub role: String,
    /// Text rendered in the conversation column.
    pub text: String,
    #[serde(default)]
    pub attachments: Vec<String>,
    /// Full text sent to the model (attachments + task directives + library context).
    /// Hidden from the UI but persisted so a restarted task can continue with its original context.
    #[serde(default)]
    pub input_text: String,
    pub created_at_ms: u64,
}

pub fn default_channel() -> String {
    "xingchi".into()
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SessionTask {
    #[serde(default)]
    pub generation: crate::generation::Generation,
    #[serde(default)]
    pub context: crate::generation::ContextState,
    #[serde(default)]
    pub failure: Option<crate::generation::Failure>,
    #[serde(default)] pub unread: bool,
    #[serde(default)] pub group_id: Option<String>,
    #[serde(default)] pub reasoning_effort: Option<String>,
    #[serde(default)] pub pending_effort: Option<String>,
    #[serde(default)] pub pending_channel_id: Option<String>,
    #[serde(default)] pub pending_model: Option<String>,
    pub task_id: u64,
    pub project_id: String,
    pub title: String,
    pub status: TaskState,
    #[serde(default = "default_channel")]
    pub channel_id: String,
    #[serde(default)]
    pub model: String,
    #[serde(default)]
    pub parent_task_id: Option<u64>,
    #[serde(default)]
    pub depth: u8,
    #[serde(default)]
    pub verdict: Option<Verdict>,
    #[serde(default)]
    pub acceptance_for: Option<u64>,
    #[serde(default)]
    pub pinned: bool,
    #[serde(default)]
    pub archived_at_ms: Option<u64>,
    /// 收件箱状态：""=活跃 / "snoozed"=稍后 / "settled"=已处理（TASK142）。
    #[serde(default)]
    pub inbox_state: String,
    #[serde(default)]
    pub snoozed_until_ms: u64,
    #[serde(default)]
    pub title_override: Option<String>,
    #[serde(default)]
    pub schedule_id: Option<String>,
    #[serde(default)]
    pub system_prompt: String,
    #[serde(default)]
    pub team_run: Option<crate::teams::TeamRun>,
    /// B24 model-generated compaction summary; the original messages remain in
    /// `messages` and this field is only injected into the model context.
    #[serde(default)]
    pub compacted_summary: String,
    /// Number of earliest messages covered by `compacted_summary`.
    #[serde(default)]
    pub compacted_count: usize,
    /// Real token accounting for the context-ring five categories.
    #[serde(default)]
    pub context_system_tokens: usize,
    #[serde(default)]
    pub context_tools_tokens: usize,
    #[serde(default)]
    pub context_connectors_tokens: usize,
    #[serde(default)]
    pub context_skills_tokens: usize,
    #[serde(default)]
    pub context_extended: bool,
    /// 1.3.4：上次退出时任务在运行、重开后已自动恢复续跑。
    #[serde(default)]
    pub auto_resumed: bool,
    pub selection: Selection,
    pub library_item_ids: Vec<String>,
    pub messages: Vec<ChatMessage>,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
    pub revision: u64,
    /// When the current/last model round started (None for legacy records).
    #[serde(default)]
    pub started_at_ms: Option<u64>,
    /// When the current/last model round finished (success, failure or stop).
    #[serde(default)]
    pub finished_at_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SessionSnapshot {
    /// Bounded idempotency history. Only hashes and task ids, no prompts or pairing keys.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub paired_requests: Vec<(String, String, u64)>,
    #[serde(default)] pub recent: crate::recent::RecentState,
    pub schema_version: u32,
    pub next_task_id: u64,
    pub current_task_id: Option<u64>,
    pub tasks: Vec<SessionTask>,
}

impl Default for SessionSnapshot {
    fn default() -> Self {
        Self {
            paired_requests: Vec::new(),
            recent: crate::recent::RecentState::default(),
            schema_version: SESSION_SCHEMA_VERSION,
            next_task_id: 0,
            current_task_id: None,
            tasks: Vec::new(),
        }
    }
}

impl SessionSnapshot {
    pub fn validate(&self) -> Result<(), String> {
        if self.schema_version < SESSION_MIN_SCHEMA_VERSION || self.schema_version > SESSION_SCHEMA_VERSION {
            return Err(format!("不支持的会话数据版本 {}；原始快照已保留。", self.schema_version));
        }
        let mut ids = BTreeSet::new();
        self.recent.validate()?;
        for task in &self.tasks {
            if task.context.before>task.messages.len()||task.context.summary.len()>8192||task.generation.text.len()+task.generation.reasoning.len()>crate::generation::RESPONSE_LIMIT||task.generation.message_index.is_some_and(|i|i>=task.messages.len())||!["","streaming","stopped","failed","completed"].contains(&task.generation.status.as_str()) {return Err("回复状态或压缩边界无效".into());}
            if task.compacted_summary.len()>32768 {return Err("压缩摘要边界无效".into());}
            if self.schema_version >= 5 {
                if !self.recent.projects.iter().any(|p| p.id == task.project_id) { return Err("对话引用了不存在的项目".into()); }
                if task.group_id.as_ref().is_some_and(|id| !self.recent.groups.iter().any(|g| &g.id == id && g.project_id == task.project_id)) { return Err("对话分组与项目不一致".into()); }
            }
            if !ids.insert(task.task_id) {
                return Err("会话任务 ID 重复，快照已拒绝。".into());
            }
        }
        if let Some(current) = self.current_task_id {
            if !ids.contains(&current) {
                return Err("当前会话任务不在快照中，快照已拒绝。".into());
            }
        }
        for task in &self.tasks {
            if task.depth > MAX_DISPATCH_DEPTH {
                return Err(format!("任务 {} 的派发深度 {} 超过上限 {}", task.task_id, task.depth, MAX_DISPATCH_DEPTH));
            }
            if let Some(run)=&task.team_run {
                if run.member_task_ids.len()!=run.team.members.len() || run.member_task_ids.len()<2 || run.member_task_ids.iter().collect::<BTreeSet<_>>().len()!=run.member_task_ids.len() { return Err("专家团成员映射无效".into()); }
                if !["members","acceptance","complete","interrupted"].contains(&run.phase.as_str()) { return Err("专家团运行阶段无效".into()); }
                for id in &run.member_task_ids {
                    if !self.tasks.iter().any(|member|member.task_id==*id && member.parent_task_id==Some(task.task_id)) { return Err("专家团成员任务引用无效".into()); }
                }
            }
            if let Some(parent) = task.parent_task_id {
                let parent_task = self
                    .tasks
                    .iter()
                    .find(|candidate| candidate.task_id == parent)
                    .ok_or_else(|| format!("任务 {} 引用了不存在的派发方任务 {}", task.task_id, parent))?;
                if task.depth != parent_task.depth + 1 {
                    return Err(format!("任务 {} 的派发深度与父任务不一致", task.task_id));
                }
            }
        }
        Ok(())
    }

    /// Upgrade an accepted older snapshot to the current schema version.
    pub fn upgraded(mut self) -> Self {
        for task in &mut self.tasks{task.system_prompt=task.system_prompt.replace("当前仅作状态记录，未向模型提供工具调用","仅实际连接且策略允许的工具可调用；选择本身不构成授权");if task.compacted_count>task.messages.len(){task.compacted_count=0;task.compacted_summary.clear();task.context=Default::default();}}
        if self.schema_version < 5 {
            for task in &self.tasks { self.recent.retain_legacy_project(&task.project_id); }
        }
        self.schema_version = SESSION_SCHEMA_VERSION;
        self
    }
}

/// Build a task title with the same rule used by the desktop UI (22 chars + ellipsis).
pub fn title_from(text: &str) -> String {
    let text = text.trim();
    let title: String = text.chars().take(22).collect();
    if text.chars().count() > 22 { format!("{title}…") } else { title }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::agent::Verdict;

    fn sample_task() -> SessionTask {
        SessionTask {
            generation: Default::default(), context: Default::default(), failure: None,
            unread: false, group_id: None,
            reasoning_effort:Some("max".into()),pending_effort:None,pending_channel_id:None,pending_model:None,
            task_id: 1,
            project_id: "default-project".into(),
            title: "示例任务".into(),
            status: TaskState::Done,
            channel_id: "xingchi".into(),
            model: "gpt-6.1-sol".into(),
            parent_task_id: None,
            depth: 0,
            verdict: Some(Verdict { passed: true, reason: "符合要求".into(), at_ms: 5, by: "app".into() }),
            acceptance_for: None,
            pinned: true,
            archived_at_ms: None,
            inbox_state: String::new(),
            snoozed_until_ms: 0,
            title_override: None,
            schedule_id: None,
            system_prompt: String::new(),
            team_run: None,
            compacted_summary: String::new(),
            compacted_count: 0,
            context_system_tokens: 0,
            context_tools_tokens: 0,
            context_connectors_tokens: 0,
            context_skills_tokens: 0,
            context_extended: false,
            auto_resumed: false,
            selection: Selection::default(),
            library_item_ids: Vec::new(),
            messages: vec![ChatMessage { reasoning:String::new(),role: "user".into(), text: "你好".into(), attachments: Vec::new(), input_text: "你好上下文".into(), created_at_ms: 1 }],
            created_at_ms: 1,
            updated_at_ms: 2,
            revision: 1,
            started_at_ms: Some(1),
            finished_at_ms: Some(2),
        }
    }

    #[test]
    fn snapshot_roundtrip_keeps_schema_and_messages() {
        let snapshot = SessionSnapshot {
            paired_requests: Vec::new(),
            recent: crate::recent::RecentState::default(),
            schema_version: SESSION_SCHEMA_VERSION,
            next_task_id: 2,
            current_task_id: Some(1),
            tasks: vec![sample_task()],
        };
        let text = serde_json::to_string(&snapshot).unwrap();
        let restored: SessionSnapshot = serde_json::from_str(&text).unwrap();
        assert_eq!(restored.schema_version, SESSION_SCHEMA_VERSION);
        assert_eq!(restored.tasks[0].messages[0].input_text, "你好上下文");
        assert_eq!(restored.tasks[0].status, TaskState::Done);
        assert_eq!(restored.tasks[0].verdict.as_ref().unwrap().reason, "符合要求");
        assert!(restored.validate().is_ok());
    }

    #[test]
    fn schema_1_snapshot_with_legacy_status_is_readable_and_upgraded() {
        let legacy = r#"{
            "schema_version": 1,
            "next_task_id": 2,
            "current_task_id": 1,
            "tasks": [{
                "task_id": 1,
                "project_id": "default-project",
                "title": "旧任务",
                "status": "正在等待星驰回复",
                "selection": {"expert_id": "general", "skill_ids": []},
                "library_item_ids": [],
                "messages": [],
                "created_at_ms": 1,
                "updated_at_ms": 2,
                "revision": 1
            }]
        }"#;
        let snapshot: SessionSnapshot = serde_json::from_str(legacy).unwrap();
        assert_eq!(snapshot.schema_version, 1);
        assert_eq!(snapshot.tasks[0].status, TaskState::Running);
        assert_eq!(snapshot.tasks[0].channel_id, "xingchi");
        assert_eq!(snapshot.tasks[0].model, "");
        assert!(snapshot.validate().is_ok());
        let upgraded = snapshot.upgraded();
        assert_eq!(upgraded.schema_version, SESSION_SCHEMA_VERSION);
    }

    #[test]
    fn schema_version_and_duplicate_ids_are_rejected() {
        let mut snapshot = SessionSnapshot::default();
        snapshot.schema_version = SESSION_SCHEMA_VERSION + 1;
        assert!(snapshot.validate().is_err());
        let mut snapshot = SessionSnapshot::default();
        snapshot.tasks.push(sample_task());
        snapshot.tasks.push(snapshot.tasks[0].clone());
        assert!(snapshot.validate().is_err());
    }

    #[test]
    fn invalid_parent_depth_is_rejected() {
        let mut child = sample_task();
        child.task_id = 2;
        child.parent_task_id = Some(1);
        child.depth = 2;
        let parent = sample_task();
        let snapshot = SessionSnapshot { paired_requests: Vec::new(), recent: Default::default(), schema_version: SESSION_SCHEMA_VERSION, next_task_id: 3, current_task_id: None, tasks: vec![parent, child] };
        assert!(snapshot.validate().is_err());
        let mut deep = sample_task();
        deep.depth = MAX_DISPATCH_DEPTH + 1;
        let snapshot = SessionSnapshot { paired_requests: Vec::new(), recent: Default::default(), schema_version: SESSION_SCHEMA_VERSION, next_task_id: 2, current_task_id: None, tasks: vec![deep] };
        assert!(snapshot.validate().is_err());
    }

    #[test]
    fn title_rule_matches_desktop_ui() {
        assert_eq!(title_from("短标题"), "短标题");
        assert_eq!(title_from(&"字".repeat(30)).chars().count(), 23);
    }
}


