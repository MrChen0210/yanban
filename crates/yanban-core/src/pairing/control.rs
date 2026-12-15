//! Task and window policy shared by both platform shells.
use super::*;
use crate::{
    ecosystem_store::DesktopEcosystem,
    model_registry::Hub,
    session_store::{DesktopSession, SubmitRequest},
};
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Dispatch {
    request_id: String,
    prompt: String,
    task_id: Option<u64>,
    channel_id: Option<String>,
    model: Option<String>,
    expert_id: Option<String>,
    skill_ids: Option<Vec<String>>,
    connector_ids: Option<Vec<String>>,
    library_item_ids: Option<Vec<String>>,
}
pub fn effort(channel: &str) -> String {
    // The Xingchi catalog calls its fixed max Responses mode “persistent”.
    if channel == "xingchi" {
        "persistent"
    } else {
        "max"
    }
    .into()
}
pub fn submit(
    session: &DesktopSession,
    eco: &DesktopEcosystem,
    models: &Hub,
    new: bool,
    input: Value,
) -> Result<Value> {
    let digest = crate::crypto::sha256_hex(input.to_string().as_bytes());
    let d: Dispatch =
        serde_json::from_value(input).map_err(|_| "请提供 request_id、prompt 和正确的窗口参数")?;
    if new != d.task_id.is_none()
        || d.request_id.trim().is_empty()
        || d.request_id.len() > 128
        || d.prompt.len() > 256 * 1024
    {
        return Err("指令或窗口参数无效".into());
    }
    let thread = d.task_id.map(|id| session.thread(id)).transpose()?;
    let prefs = models.settings.get()?;
    let mut selection = match &thread {
        Some(t) => t.selection.clone(),
        None => eco.snapshot()?.selection,
    };
    if let Some(v) = d.expert_id {
        selection.expert_id = v
    }
    if let Some(v) = d.skill_ids {
        selection.skill_ids = v
    }
    if let Some(v) = d.connector_ids {
        selection.connector_ids = v
    }
    let library_item_ids = d.library_item_ids.unwrap_or_else(|| {
        thread
            .as_ref()
            .map(|t| t.library_item_ids.clone())
            .unwrap_or_default()
    });
    let channel_id = d.channel_id.unwrap_or_else(|| {
        thread
            .as_ref()
            .map(|t| t.task.channel_id.clone())
            .unwrap_or(prefs.default_channel)
    });
    let model = d.model.unwrap_or_else(|| {
        thread
            .as_ref()
            .map(|t| t.task.model.clone())
            .unwrap_or(prefs.default_model)
    });
    let effort = effort(&channel_id);
    models.validate(&channel_id, &model, Some(&effort))?;
    let extra_context = eco.task_context(&selection, &library_item_ids)?;
    let (id, duplicate) = session.submit_paired(
        SubmitRequest {
            text: d.prompt,
            attachments: vec![],
            selection,
            library_item_ids,
            channel_id,
            model,
            extra_context,
            start_new: new,
            background: false,
            schedule_id: None,
            task_id: d.task_id,
        },
        effort,
        &d.request_id,
        digest,
    )?;
    Ok(json!({"task_id":id,"duplicate":duplicate,"request_id":d.request_id}))
}
pub async fn read(session: &DesktopSession, args: &Value, wait: bool) -> Result<Value> {
    let id = args["task_id"].as_u64().ok_or("需要 task_id")?;
    let limit = args["timeout_ms"].as_u64().unwrap_or(30000);
    if wait && !(1..=300000).contains(&limit) {
        return Err("等待时长应为 1–300000 毫秒".into());
    }
    let until = tokio::time::Instant::now() + Duration::from_millis(if wait { limit } else { 0 });
    loop {
        let t = session.thread(id)?;
        let running = matches!(t.task.state.as_str(), "queued" | "running");
        if !wait || !running || tokio::time::Instant::now() >= until {
            return Ok(
                json!({"task":t.task,"messages":t.messages,"selection":t.selection,"library_item_ids":t.library_item_ids,"timed_out":wait&&running}),
            );
        }
        tokio::time::sleep_until(
            until.min(tokio::time::Instant::now() + Duration::from_millis(250)),
        )
        .await;
    }
}
