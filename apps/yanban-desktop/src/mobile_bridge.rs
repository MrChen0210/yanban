//! 手机伴侣云端互通：项目/对话/产物/设备上行、桌面设备心跳与手机任务执行。
//! 失败静默重试，不阻塞 UI；状态通过 mobile_sync_status 如实返回。

use crate::Services;
use serde::Serialize;
use std::collections::BTreeSet;
use std::sync::{Mutex, OnceLock};
use std::time::Duration;
use tauri::{AppHandle, Emitter, Manager};
use yanban_core::artifacts::ArtifactStore;
use yanban_core::auth::AuthProvider;
use yanban_core::mobile_sync::{
    artifact_item, conversation_item, device_item, project_item, truncate_utf16, MsyncItem, Mtask,
    CONVERSATION_LIMIT, MTASK_RESULT_MAX_UTF16,
};
use yanban_core::task6::now_ms;

const SYNC_TICK_MS: u64 = 5_000;
const FULL_SYNC_PERIOD_MS: u64 = 5 * 60 * 1000;
const DEBOUNCE_MS: u64 = 3_000;
const DEVICE_HEARTBEAT_MS: u64 = 60_000;
const TASK_POLL_PERIOD_MS: u64 = 30_000;
const TASK_TIMEOUT_MS: u64 = 30 * 60 * 1000;

#[derive(Clone, Debug, Default, Serialize)]
pub struct MobileSyncStatus {
    pub logged_in: bool,
    pub syncing: bool,
    pub last_sync_ms: u64,
    pub last_error: String,
    pub synced_items: usize,
    pub last_poll_ms: u64,
    pub last_task_note: String,
}

fn status_slot() -> &'static Mutex<MobileSyncStatus> {
    static SLOT: OnceLock<Mutex<MobileSyncStatus>> = OnceLock::new();
    SLOT.get_or_init(|| Mutex::new(MobileSyncStatus::default()))
}

pub fn status_snapshot() -> MobileSyncStatus {
    status_slot().lock().map(|guard| guard.clone()).unwrap_or_default()
}

fn update_status(change: impl FnOnce(&mut MobileSyncStatus)) {
    if let Ok(mut guard) = status_slot().lock() {
        change(&mut guard);
    }
}

#[tauri::command]
pub fn mobile_sync_status() -> MobileSyncStatus {
    status_snapshot()
}

fn device_name() -> String {
    std::env::var("COMPUTERNAME")
        .ok()
        .filter(|name| !name.trim().is_empty())
        .unwrap_or_else(|| "本机电脑".into())
}

fn platform_label() -> String {
    format!("{} {}", std::env::consts::OS, std::env::consts::ARCH)
}

fn current_device_item(now: u64) -> MsyncItem {
    device_item("local-desktop", &device_name(), &platform_label(), yanban_core::VERSION, now)
}

fn compute_signature(session: &crate::session::DesktopSession, artifacts: &ArtifactStore) -> String {
    let session_sig = session.change_signature().unwrap_or_default();
    let artifacts_sig = artifacts.change_signature().unwrap_or_default();
    yanban_core::crypto::sha256_hex(format!("{session_sig}|{artifacts_sig}").as_bytes())
}

fn build_sync_items(
    session: &crate::session::DesktopSession,
    artifacts: &ArtifactStore,
    device: &MsyncItem,
) -> Vec<MsyncItem> {
    let mut items = vec![device.clone()];
    if let Ok(projects) = session.projects() {
        for project in projects {
            items.push(project_item(&project));
        }
    }
    if let Ok(snapshot) = session.snapshot() {
        let mut tasks = snapshot.tasks.into_iter().filter(|task| !task.archived).collect::<Vec<_>>();
        tasks.sort_by(|a, b| b.updated_at_ms.cmp(&a.updated_at_ms).then_with(|| b.id.cmp(&a.id)));
        for task in tasks.into_iter().take(CONVERSATION_LIMIT) {
            if let Ok(thread) = session.thread(task.id) {
                items.push(conversation_item(&thread));
            }
        }
    }
    if let Ok(list) = artifacts.list() {
        for artifact in list.into_iter().filter(|artifact| !artifact.trashed) {
            items.push(artifact_item(&artifact));
        }
    }
    items
}

async fn push_items(
    provider: &std::sync::Arc<dyn AuthProvider>,
    token: &str,
    items: &[MsyncItem],
) -> Result<usize, String> {
    let mut accepted = 0usize;
    for chunk in items.chunks(20) {
        let result = provider
            .msync_push(token, chunk.to_vec())
            .await
            .map_err(|error| error.user_message())?;
        accepted += result.accepted;
    }
    Ok(accepted)
}

async fn full_sync(
    auth: &std::sync::Arc<crate::auth_ipc::AuthService>,
    session: &std::sync::Arc<crate::session::DesktopSession>,
    artifacts: &std::sync::Arc<ArtifactStore>,
    device: &MsyncItem,
    now: u64,
) {
    update_status(|status| status.syncing = true);
    let result = async {
        let (token, _) = auth.access().await.map_err(|error| error.user_message())?;
        let items = build_sync_items(session, artifacts, device);
        let provider = auth.provider();
        push_items(&provider, &token, &items).await
    }
    .await;
    match result {
        Ok(accepted) => update_status(|status| {
            status.syncing = false;
            status.last_sync_ms = now;
            status.last_error.clear();
            status.synced_items = accepted;
        }),
        Err(error) => update_status(|status| {
            status.syncing = false;
            status.last_error = error;
        }),
    }
}

async fn push_device_heartbeat(auth: &std::sync::Arc<crate::auth_ipc::AuthService>, device: &MsyncItem, now: u64) {
    let result = async {
        let (token, _) = auth.access().await.map_err(|error| error.user_message())?;
        let provider = auth.provider();
        push_items(&provider, &token, std::slice::from_ref(device)).await
    }
    .await;
    match result {
        Ok(_) => update_status(|status| status.last_error.clear()),
        Err(error) => update_status(|status| status.last_error = error),
    }
    let _ = now;
}

async fn handle_claimed_task(app: AppHandle, task: Mtask) {
    let auth = {
        let services = app.state::<Services>();
        services.auth.clone()
    };
    let provider = auth.provider();
    let running_token = match auth.access().await {
        Ok((token, _)) => token,
        Err(error) => {
            update_status(|status| status.last_task_note = format!("手机任务未执行：{}", error.user_message()));
            return;
        }
    };
    if let Err(error) = provider.mtask_update(&running_token, &task.task_id, "running", "").await {
        update_status(|status| status.last_task_note = format!("回传任务开始状态失败：{}", error.user_message()));
    }
    update_status(|status| status.last_task_note = format!("正在执行手机任务：{}", task.title));
    let outcome = execute_mobile_task(&app, &task).await;
    let (status, payload) = match outcome {
        Ok(summary) => ("done", truncate_utf16(&summary, MTASK_RESULT_MAX_UTF16)),
        Err(reason) => ("failed", truncate_utf16(&reason, MTASK_RESULT_MAX_UTF16)),
    };
    let token = match auth.access().await {
        Ok((token, _)) => token,
        Err(error) => {
            update_status(|status| status.last_task_note = format!("任务已结束但回传登录失效：{}", error.user_message()));
            return;
        }
    };
    match provider.mtask_update(&token, &task.task_id, status, &payload).await {
        Ok(_) => update_status(|state| {
            state.last_task_note = if status == "done" {
                format!("手机任务已完成：{}", task.title)
            } else {
                format!("手机任务执行失败：{}", task.title)
            };
        }),
        Err(error) => update_status(|state| state.last_task_note = format!("回传任务结果失败：{}", error.user_message())),
    }
    let _ = app.emit("task-updated", ());
    crate::session_changed(&app);
}

async fn execute_mobile_task(app: &AppHandle, task: &Mtask) -> Result<String, String> {
    if task.content.trim().is_empty() {
        return Err("任务内容为空，未执行".into());
    }
    let (
        session,
        channel_id,
        model,
        effort,
        selection,
        extra_context,
        personal_notices,
        project_id,
        title,
        before_ids,
    ) = {
        let services = app.state::<Services>();
        let (channel_id, model, effort) = crate::resolve_channel(&services, "", None, None)?;
        let selection = services.eco.snapshot().map(|snapshot| snapshot.selection).unwrap_or_default();
        let projects = services.session.projects().unwrap_or_default();
        let project_id = if !task.project_sync_id.trim().is_empty()
            && projects.iter().any(|project| project.id == task.project_sync_id)
        {
            task.project_sync_id.clone()
        } else {
            "default-project".to_string()
        };
        let context_project = Some(project_id.as_str());
        let personal_budget = crate::task6_ipc::personal_budget_for_model(&services, &channel_id, &model);
        let personal_context = crate::task6_ipc::task_system_context(&services, context_project, personal_budget)?;
        let personal_notices = personal_context.notices;
        let mut extra_context = personal_context.text;
        extra_context.push_str(&services.eco.auto_context(&selection, &[], &task.content)?);
        if let Ok(block) = services.eco.skill_directives(&selection, &[], &task.content) {
            extra_context.push_str(&block);
        }
        let mem_local = services.executor.models.settings.get().map(|prefs| prefs.mem_local).unwrap_or(false);
        if let Ok(block) = services.knowledge.context_block(&task.content, context_project, mem_local, 5) {
            extra_context.push_str(&block);
        }
        let before_ids = services
            .session
            .snapshot()
            .map(|snapshot| snapshot.tasks.into_iter().map(|task| task.id).collect::<BTreeSet<u64>>())
            .unwrap_or_default();
        let title: String = task.title.trim().chars().take(80).collect();
        (
            services.session.clone(),
            channel_id,
            model,
            effort,
            selection,
            extra_context,
            personal_notices,
            project_id,
            title,
            before_ids,
        )
    };
    let mut snapshot = session.submit_configured(
        crate::session::SubmitRequest {
            text: task.content.clone(),
            attachments: Vec::new(),
            selection,
            library_item_ids: Vec::new(),
            channel_id,
            model,
            extra_context,
            start_new: true,
            background: true,
            schedule_id: None,
            task_id: None,
        },
        effort,
    )?;
    let task_id = snapshot
        .tasks
        .iter()
        .map(|entry| entry.id)
        .filter(|id| !before_ids.contains(id))
        .max()
        .ok_or_else(|| "任务提交未生成新任务".to_string())?;
    if !title.is_empty() {
        if let Ok(renamed) = session.rename(task_id, &title) {
            snapshot = renamed;
        }
    }
    if project_id != "default-project" {
        if let Ok(moved) = session.set_task_project(task_id, &project_id) {
            snapshot = moved;
        }
    }
    if let Some(current_task_id) = snapshot.tasks.iter().find(|entry| entry.id == task_id).map(|entry| entry.id) {
        if !personal_notices.is_empty() {
            let _ = app.emit(
                "yanban://personal/context-notice",
                serde_json::json!({ "task_id": current_task_id, "notices": personal_notices }),
            );
        }
        crate::knowledge_ipc::watch_task_for_ingest(app.clone(), current_task_id);
    }
    let _ = app.emit("task-updated", ());
    crate::session_changed(app);
    let deadline = now_ms() + TASK_TIMEOUT_MS;
    loop {
        tokio::time::sleep(Duration::from_millis(1000)).await;
        let snapshot = session.snapshot()?;
        let Some(summary) = snapshot.tasks.iter().find(|entry| entry.id == task_id) else {
            return Err("任务记录已不存在".into());
        };
        match summary.state.as_str() {
            "done" => {
                let thread = session.thread(task_id)?;
                let text = thread
                    .messages
                    .iter()
                    .rev()
                    .find(|message| message.role == "assistant")
                    .map(|message| message.text.clone())
                    .unwrap_or_default();
                return Ok(if text.trim().is_empty() { "任务已完成（无文本回复）".into() } else { text });
            }
            "failed" | "interrupted" => {
                let detail = session
                    .thread(task_id)
                    .ok()
                    .and_then(|thread| {
                        thread
                            .messages
                            .iter()
                            .rev()
                            .find(|message| message.role == "error" || message.role == "assistant")
                            .map(|message| message.text.clone())
                    })
                    .unwrap_or_default();
                return Err(if detail.trim().is_empty() {
                    format!("任务{}", summary.state_label)
                } else {
                    detail
                });
            }
            _ => {}
        }
        if now_ms() > deadline {
            let _ = session.cancel(task_id);
            return Err("任务执行超时（30 分钟），已取消".into());
        }
    }
}

async fn tick(
    app: &AppHandle,
    last_full_sync_ms: &mut u64,
    last_device_ms: &mut u64,
    last_poll_ms: &mut u64,
    last_signature: &mut String,
    pending_signature: &mut Option<(String, u64)>,
) {
    let now = now_ms();
    let (auth, session, artifacts, logged_in, model_ready) = {
        let services = app.state::<Services>();
        let logged_in = services.auth.is_logged_in();
        let model_ready = crate::resolve_channel(&services, "", None, None).is_ok();
        (
            services.auth.clone(),
            services.session.clone(),
            services.artifacts.clone(),
            logged_in,
            model_ready,
        )
    };
    update_status(|status| status.logged_in = logged_in);
    if !logged_in {
        *last_full_sync_ms = 0;
        *last_device_ms = 0;
        *last_poll_ms = 0;
        pending_signature.take();
        update_status(|status| status.last_task_note = "未登录：手机任务保持等待".into());
        return;
    }
    let device = current_device_item(now);
    if *last_device_ms == 0 || now.saturating_sub(*last_device_ms) >= DEVICE_HEARTBEAT_MS {
        push_device_heartbeat(&auth, &device, now).await;
        *last_device_ms = now;
    }
    let signature = compute_signature(&session, &artifacts);
    if let Some((pending, _)) = pending_signature.as_ref() {
        if pending != &signature {
            *pending_signature = Some((signature.clone(), now));
        }
    } else if signature != *last_signature {
        *pending_signature = Some((signature.clone(), now));
    }
    let changed_due = pending_signature
        .as_ref()
        .is_some_and(|(pending, since)| pending == &signature && now.saturating_sub(*since) >= DEBOUNCE_MS);
    let periodic_due = *last_full_sync_ms == 0 || now.saturating_sub(*last_full_sync_ms) >= FULL_SYNC_PERIOD_MS;
    if periodic_due || changed_due {
        full_sync(&auth, &session, &artifacts, &device, now).await;
        let succeeded = status_snapshot().last_error.is_empty();
        if succeeded {
            *last_full_sync_ms = now;
            *last_signature = signature;
            *pending_signature = None;
        }
    }
    if *last_poll_ms == 0 || now.saturating_sub(*last_poll_ms) >= TASK_POLL_PERIOD_MS {
        *last_poll_ms = now;
        update_status(|status| status.last_poll_ms = now);
        if !model_ready {
            update_status(|status| status.last_task_note = "未配置可用模型：手机任务保持等待".into());
            return;
        }
        let token = match auth.access().await {
            Ok((token, _)) => token,
            Err(error) => {
                update_status(|status| status.last_task_note = format!("拉取手机任务失败：{}", error.user_message()));
                return;
            }
        };
        let provider = auth.provider();
        match provider.mtask_poll(&token, &device_name()).await {
            Ok(list) => {
                if list.items.is_empty() {
                    if !status_snapshot().last_task_note.starts_with("正在执行") {
                        update_status(|status| status.last_task_note = "桌面在线，暂无待执行手机任务".into());
                    }
                } else {
                    for task in list.items {
                        let handle = app.clone();
                        tauri::async_runtime::spawn(async move { handle_claimed_task(handle, task).await });
                    }
                }
            }
            Err(error) => update_status(|status| status.last_task_note = format!("拉取手机任务失败：{}", error.user_message())),
        }
    }
}

pub fn start(app: AppHandle) {
    tauri::async_runtime::spawn(async move {
        let mut last_full_sync_ms = 0u64;
        let mut last_device_ms = 0u64;
        let mut last_poll_ms = 0u64;
        let mut last_signature = String::new();
        let mut pending_signature: Option<(String, u64)> = None;
        loop {
            tick(
                &app,
                &mut last_full_sync_ms,
                &mut last_device_ms,
                &mut last_poll_ms,
                &mut last_signature,
                &mut pending_signature,
            )
            .await;
            tokio::time::sleep(Duration::from_millis(SYNC_TICK_MS)).await;
        }
    });
}
