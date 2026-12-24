//! 手机伴侣同步载荷构造：项目/对话/产物/设备元数据与文本截断规则。
//! 只上行元数据与文本，不上行密钥、通道配置或本地路径。

use crate::artifacts::ArtifactView;
use crate::session_store::{ProjectView, ThreadView};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

pub const CONVERSATION_LIMIT: usize = 50;
pub const CONVERSATION_MESSAGE_LIMIT: usize = 100;
pub const MESSAGE_CONTENT_MAX_BYTES: usize = 8 * 1024;
pub const ARTIFACT_CONTENT_MAX_BYTES: usize = 64 * 1024;
pub const MSYNC_PAYLOAD_MAX_BYTES: usize = 128 * 1024;
pub const MTASK_RESULT_MAX_UTF16: usize = 16_000;

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MsyncItem {
    pub kind: String,
    pub sync_id: String,
    pub payload: String,
    pub updated_at_ms: u64,
    #[serde(default)]
    pub deleted: bool,
}

impl MsyncItem {
    pub fn new(kind: &str, sync_id: impl Into<String>, payload: String, updated_at_ms: u64) -> Self {
        Self {
            kind: kind.to_string(),
            sync_id: sync_id.into(),
            payload,
            updated_at_ms,
            deleted: false,
        }
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MsyncPushResult {
    #[serde(default)]
    pub accepted: usize,
    #[serde(default)]
    pub synced_at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MsyncPullItem {
    pub kind: String,
    pub sync_id: String,
    pub payload: String,
    #[serde(default)]
    pub updated_at_ms: u64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MsyncPull {
    #[serde(default)]
    pub items: Vec<MsyncPullItem>,
    #[serde(default)]
    pub server_time_ms: u64,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct Mtask {
    #[serde(default)]
    pub task_id: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub project_sync_id: String,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub result: String,
    #[serde(default)]
    pub created_at_ms: u64,
    #[serde(default)]
    pub updated_at_ms: u64,
    #[serde(default)]
    pub claimed_at_ms: u64,
    #[serde(default)]
    pub started_at_ms: u64,
    #[serde(default)]
    pub finished_at_ms: u64,
    #[serde(default)]
    pub device: String,
    /// 手机选的模型："channel|model" 或纯 model_id，空=桌面默认（TASK142）。
    #[serde(default)]
    pub model: String,
    #[serde(default)]
    pub conversation_sync_id: String,
    /// "task" | "followup"（追问原对话）。
    #[serde(default)]
    pub task_kind: String,
    #[serde(default)]
    pub thinking: String,
    #[serde(default)]
    pub permission: String,
    #[serde(default)]
    pub approval_id: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MtaskList {
    #[serde(default)]
    pub items: Vec<Mtask>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MtaskUpdateResult {
    pub task: Mtask,
}

pub fn truncate_utf8(value: &str, max_bytes: usize) -> (String, bool) {
    if value.len() <= max_bytes {
        return (value.to_string(), false);
    }
    let mut end = max_bytes;
    while end > 0 && !value.is_char_boundary(end) {
        end -= 1;
    }
    (value[..end].to_string(), true)
}

pub fn truncate_utf16(value: &str, max_units: usize) -> String {
    if value.encode_utf16().count() <= max_units {
        return value.to_string();
    }
    let mut used = 0usize;
    let mut out = String::new();
    for ch in value.chars() {
        let units = ch.len_utf16();
        if used + units > max_units {
            break;
        }
        out.push(ch);
        used += units;
    }
    out
}

pub fn project_item(project: &ProjectView) -> MsyncItem {
    let payload = json!({
        "name": project.name,
        "description": project.description,
        "task_count": project.task_count,
        "created_at_ms": project.created_at_ms,
        "updated_at_ms": project.updated_at_ms
    });
    MsyncItem::new("project", project.id.clone(), payload.to_string(), project.updated_at_ms)
}

pub fn device_item(device_id: &str, name: &str, platform: &str, app_version: &str, last_seen_ms: u64) -> MsyncItem {
    let payload = json!({
        "name": name,
        "platform": platform,
        "app_version": app_version,
        "last_seen_ms": last_seen_ms
    });
    MsyncItem::new("device", device_id, payload.to_string(), last_seen_ms)
}

pub fn conversation_item(thread: &ThreadView) -> MsyncItem {
    let task = &thread.task;
    let start = thread.messages.len().saturating_sub(CONVERSATION_MESSAGE_LIMIT);
    let base = &thread.messages[start..];
    let mut offset = 0usize;
    loop {
        let messages: Vec<Value> = base[offset..]
            .iter()
            .map(|message| {
                let (content, truncated) = truncate_utf8(&message.text, MESSAGE_CONTENT_MAX_BYTES);
                json!({
                    "role": message.role,
                    "content": content,
                    "created_at_ms": message.created_at_ms,
                    "truncated": truncated
                })
            })
            .collect();
        let payload = json!({
            "task_id": task.id,
            "title": task.title,
            "project_sync_id": task.project_id,
            "state": task.state,
            "model": task.model,
            "channel_id": task.channel_id,
            "pinned": task.pinned,
            "unread": task.unread,
            "inbox_state": task.inbox_state,
            "created_at_ms": task.created_at_ms,
            "updated_at_ms": task.updated_at_ms,
            "messages": messages
        });
        let text = payload.to_string();
        if text.len() <= MSYNC_PAYLOAD_MAX_BYTES || offset + 1 >= base.len() {
            return MsyncItem::new("conversation", format!("task-{}", task.id), text, task.updated_at_ms);
        }
        // 总载荷受 128KiB 限制时从最旧消息开始丢弃，保留最近的对话内容。
        offset += 1;
    }
}

/// 手机模型选择上行（TASK142）：sync_id 与 payload.model_id 均为
/// "channel|model"，桌面领取任务时据此选通道与模型；不含任何密钥。
pub fn model_item(channel_id: &str, channel_name: &str, model_id: &str, model_name: &str, updated_at_ms: u64) -> MsyncItem {
    let sync_id = format!("{channel_id}|{model_id}");
    let payload = json!({
        "model_id": sync_id,
        "name": if model_name.trim().is_empty() { model_id } else { model_name },
        "channel_id": channel_id,
        "channel_name": channel_name
    });
    MsyncItem::new("model", sync_id, payload.to_string(), updated_at_ms)
}

/// 待审批上报（TASK142）：手机经 mapproval_decide 写回同一记录，
/// 桌面 msync_pull(kinds=["approval"]) 读回直批结果。
pub fn approval_item(
    request_id: &str,
    title: &str,
    detail: &str,
    task_id: &str,
    conversation_sync_id: &str,
    created_at_ms: u64,
) -> MsyncItem {
    let payload = json!({
        "title": title,
        "detail": detail,
        "task_id": task_id,
        "conversation_sync_id": conversation_sync_id,
        "status": "pending",
        "created_at_ms": created_at_ms
    });
    MsyncItem::new("approval", request_id, payload.to_string(), created_at_ms)
}

pub fn artifact_item(artifact: &ArtifactView) -> MsyncItem {
    let latest = artifact.versions.iter().max_by_key(|version| version.version);
    let raw = latest.map(|version| version.content.as_str()).unwrap_or("");
    let mut limit = ARTIFACT_CONTENT_MAX_BYTES;
    loop {
        let (content, truncated) = truncate_utf8(raw, limit);
        let payload = json!({
            "title": artifact.title,
            "type": artifact.kind,
            "favorite": artifact.star,
            "version": latest.map(|version| version.version).unwrap_or(0),
            "content": content,
            "truncated": truncated,
            "updated_at_ms": artifact.updatedAt
        });
        let text = payload.to_string();
        if text.len() <= MSYNC_PAYLOAD_MAX_BYTES || limit == 0 {
            return MsyncItem::new("artifact", artifact.id.clone(), text, artifact.updatedAt);
        }
        let excess = text.len() - MSYNC_PAYLOAD_MAX_BYTES;
        limit = limit.saturating_sub(excess.max(1));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::artifacts::{ArtifactVersionView, ArtifactView};
    use crate::ecosystem::Selection;
    use crate::session_store::{Message, TaskSummary, ThreadView};

    fn task_summary(id: u64, updated_at_ms: u64) -> TaskSummary {
        TaskSummary {
            project_id: "default-project".into(),
            group_id: None,
            unread: false,
            created_at_ms: 1,
            updated_at_ms,
            reasoning_effort: None,
            pending_effort: None,
            id,
            title: "示例对话".into(),
            state: "done".into(),
            state_label: "已完成".into(),
            started_at_ms: Some(1),
            finished_at_ms: Some(updated_at_ms),
            duration_ms: None,
            channel_id: "magpie".into(),
            model: "m".into(),
            pending_channel_id: None,
            pending_model: None,
            parent_task_id: None,
            depth: 0,
            pinned: false,
            archived: false,
            inbox_state: String::new(),
            snoozed_until_ms: 0,
            verdict: None,
            acceptance_for: None,
            team_run: None,
            system_prompt: String::new(),
            auto_resumed: false,
        }
    }

    fn message(index: usize, role: &str, text: String, at: u64) -> Message {
        Message {
            reasoning: String::new(),
            role: role.into(),
            text,
            attachments: Vec::new(),
            input_text: String::new(),
            created_at_ms: at,
            index,
        }
    }

    fn artifact(versions: Vec<ArtifactVersionView>) -> ArtifactView {
        ArtifactView {
            id: "art-1".into(),
            title: "示例产物".into(),
            kind: "doc".into(),
            source: "task-1".into(),
            star: false,
            shared: false,
            createdAt: 1,
            updatedAt: 9,
            trashed: false,
            inKb: false,
            versions,
            shareDays: 30,
            shareCodeOn: false,
            shareCode: String::new(),
            shareUrl: String::new(),
            shareExpiresAt: 0,
            shareConfigured: false,
        }
    }

    #[test]
    fn truncation_respects_utf8_boundaries_and_utf16_limits() {
        let text = "你好世界";
        let (cut, truncated) = truncate_utf8(text, 7);
        assert!(truncated);
        assert_eq!(cut, "你好");
        assert!(cut.len() <= 7);
        assert_eq!(truncate_utf8(text, 12), (text.to_string(), false));
        assert_eq!(truncate_utf16("😀😀😀", 4), "😀😀");
        assert_eq!(truncate_utf16("abc", 5), "abc");
    }

    #[test]
    fn conversation_keeps_latest_100_messages_and_truncates_each_content() {
        let messages: Vec<Message> = (0..105)
            .map(|index| message(index, "user", if index == 104 { "长".repeat(3000) } else { format!("m{index}") }, index as u64))
            .collect();
        let thread = ThreadView {
            task: task_summary(7, 1234),
            messages,
            selection: Selection::default(),
            library_item_ids: Vec::new(),
        };
        let item = conversation_item(&thread);
        assert_eq!(item.kind, "conversation");
        assert_eq!(item.sync_id, "task-7");
        assert_eq!(item.updated_at_ms, 1234);
        let payload: Value = serde_json::from_str(&item.payload).unwrap();
        let list = payload["messages"].as_array().unwrap();
        assert_eq!(list.len(), 100);
        assert_eq!(list[0]["content"], "m5");
        let last = list.last().unwrap();
        assert_eq!(last["truncated"], true);
        assert!(last["content"].as_str().unwrap().len() <= MESSAGE_CONTENT_MAX_BYTES);
    }

    #[test]
    fn oversized_conversation_and_artifact_payloads_stay_within_128kib() {
        let messages: Vec<Message> = (0..100)
            .map(|index| message(index, "user", "长".repeat(3000), index as u64))
            .collect();
        let thread = ThreadView {
            task: task_summary(9, 99),
            messages,
            selection: Selection::default(),
            library_item_ids: Vec::new(),
        };
        let item = conversation_item(&thread);
        assert!(item.payload.len() <= MSYNC_PAYLOAD_MAX_BYTES);
        let payload: Value = serde_json::from_str(&item.payload).unwrap();
        let list = payload["messages"].as_array().unwrap();
        assert!(!list.is_empty());
        assert_eq!(list.last().unwrap()["created_at_ms"], 99u64);

        let view = artifact(vec![ArtifactVersionView {
            version: 1,
            note: String::new(),
            origin: "agent".into(),
            at: 1,
            content: "\u{0001}".repeat(ARTIFACT_CONTENT_MAX_BYTES),
            size_bytes: 1,
            source_message_seq: None,
        }]);
        let artifact = artifact_item(&view);
        assert!(artifact.payload.len() <= MSYNC_PAYLOAD_MAX_BYTES);
        let payload: Value = serde_json::from_str(&artifact.payload).unwrap();
        assert_eq!(payload["truncated"], true);
    }

    #[test]
    fn artifact_uses_latest_version_and_marks_truncated() {
        let view = artifact(vec![
            ArtifactVersionView { version: 1, note: String::new(), origin: "agent".into(), at: 1, content: "旧".into(), size_bytes: 3, source_message_seq: None },
            ArtifactVersionView { version: 2, note: String::new(), origin: "agent".into(), at: 2, content: "x".repeat(ARTIFACT_CONTENT_MAX_BYTES + 10), size_bytes: 1, source_message_seq: None },
        ]);
        let item = artifact_item(&view);
        assert_eq!(item.kind, "artifact");
        assert_eq!(item.sync_id, "art-1");
        let payload: Value = serde_json::from_str(&item.payload).unwrap();
        assert_eq!(payload["version"], 2);
        assert_eq!(payload["truncated"], true);
        assert_eq!(payload["type"], "doc");
        assert!(payload["content"].as_str().unwrap().len() <= ARTIFACT_CONTENT_MAX_BYTES);
    }

    #[test]
    fn project_and_device_payloads_contain_only_safe_metadata() {
        let project = ProjectView {
            id: "p1".into(),
            name: "示例项目".into(),
            description: "说明".into(),
            instructions: "不应上行".into(),
            created_at_ms: 1,
            updated_at_ms: 2,
            task_count: 3,
        };
        let item = project_item(&project);
        let payload: Value = serde_json::from_str(&item.payload).unwrap();
        assert_eq!(payload["name"], "示例项目");
        assert!(payload.get("instructions").is_none());
        let device = device_item("local-desktop", "本机", "Windows x86_64", "1.3.10", 99);
        let payload: Value = serde_json::from_str(&device.payload).unwrap();
        assert_eq!(payload["app_version"], "1.3.10");
        assert_eq!(payload["last_seen_ms"], 99);
        let model = model_item("magpie:codearts", "CodeArts", "deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash", 42);
        assert_eq!(model.kind, "model");
        assert_eq!(model.sync_id, "magpie:codearts|deepseek-v4.1-flash-1017");
        let payload: Value = serde_json::from_str(&model.payload).unwrap();
        assert_eq!(payload["model_id"], "magpie:codearts|deepseek-v4.1-flash-1017");
        assert_eq!(payload["name"], "DeepSeek V4.1 Flash");
        let approval = approval_item("req-1", "写文件确认", "将写入 a.txt", "7", "task-7", 99);
        assert_eq!(approval.kind, "approval");
        let payload: Value = serde_json::from_str(&approval.payload).unwrap();
        assert_eq!(payload["status"], "pending");
        assert_eq!(payload["conversation_sync_id"], "task-7");
        for key in payload.as_object().unwrap().keys() {
            let lower = key.to_lowercase();
            for marker in ["password", "token", "secret", "api_key", "apikey", "credential", "openid", "private_key", "authorization"] {
                assert!(!lower.contains(marker), "unexpected forbidden key {key}");
            }
        }
    }
}
