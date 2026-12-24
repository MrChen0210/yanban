//! 手机伴侣云端互通：项目/对话/产物/设备上行、桌面设备心跳与手机任务执行。
//! 失败静默重试，不阻塞 UI；状态通过 mobile_sync_status 如实返回。

use crate::Services;
use serde::Serialize;
use std::collections::{BTreeSet, HashMap};
use std::sync::{Mutex, OnceLock};
use std::time::Duration;
use tauri::{AppHandle, Emitter, Manager};
use yanban_core::artifacts::ArtifactStore;
use yanban_core::auth::AuthProvider;
use yanban_core::mobile_sync::{
    approval_item, artifact_item, conversation_item, device_item, model_item, project_item,
    truncate_utf16, MsyncItem, Mtask, CONVERSATION_LIMIT, MTASK_RESULT_MAX_UTF16,
};
use yanban_core::task6::now_ms;

const SYNC_TICK_MS: u64 = 5_000;
const FULL_SYNC_PERIOD_MS: u64 = 5 * 60 * 1000;
const DEBOUNCE_MS: u64 = 3_000;
const DEVICE_HEARTBEAT_MS: u64 = 60_000;
const TASK_POLL_PERIOD_MS: u64 = 30_000;
const TASK_TIMEOUT_MS: u64 = 30 * 60 * 1000;
/// 手机取消哨兵：执行循环识别后停执行，且不覆盖云端 cancelled。
const CANCELLED_BY_PHONE: &str = "__cancelled_by_phone__";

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

/// 上次在云端见到的项目 sync_id -> updated_at_ms。云端 pull 不返回
/// deleted 记录，手机删除靠「曾见到、现在消失且本地未再改」判定，
/// 避免桌面全量上行把手机删掉的项目复活（TASK142）。
fn known_cloud_projects() -> &'static Mutex<HashMap<String, u64>> {
    static SLOT: OnceLock<Mutex<HashMap<String, u64>>> = OnceLock::new();
    SLOT.get_or_init(|| Mutex::new(HashMap::new()))
}

/// 已见云端项目集落盘（TASK143 自检修复）：只存内存时桌面重启后
/// 手机已删项目会被全量上行复活；落盘后重启仍能判定删除。
fn known_projects_path(app: &AppHandle) -> std::path::PathBuf {
    app.state::<Services>().data_dir.join("mobile-bridge-known-projects.json")
}

fn load_known_projects(app: &AppHandle) {
    let Ok(text) = std::fs::read_to_string(known_projects_path(app)) else { return };
    let Ok(map) = serde_json::from_str::<HashMap<String, u64>>(&text) else { return };
    if let Ok(mut guard) = known_cloud_projects().lock() {
        if guard.is_empty() {
            *guard = map;
        }
    }
}

fn save_known_projects(app: &AppHandle, map: &HashMap<String, u64>) {
    if let Ok(text) = serde_json::to_string(map) {
        let _ = std::fs::write(known_projects_path(app), text);
    }
}

/// 已上报云端的审批 request_id -> 上报状态，防重复覆盖手机决定。
fn reported_approvals() -> &'static Mutex<HashMap<String, String>> {
    static SLOT: OnceLock<Mutex<HashMap<String, String>>> = OnceLock::new();
    SLOT.get_or_init(|| Mutex::new(HashMap::new()))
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
    models: &[MsyncItem],
) -> Vec<MsyncItem> {
    let mut items = vec![device.clone()];
    items.extend(models.iter().cloned());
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

/// 可用通道的模型上行（kind=model），供手机选模型；不含密钥。
fn model_items(app: &AppHandle, now: u64) -> Vec<MsyncItem> {
    let services = app.state::<Services>();
    let Ok(snapshot) = services.executor.models.snapshot() else { return Vec::new() };
    let mut items = Vec::new();
    for channel in snapshot.channels.iter().filter(|channel| channel.usable()) {
        for model in &channel.models {
            items.push(model_item(&channel.id, &channel.name, &model.id, &model.name, now));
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
        match provider.msync_push(token, chunk.to_vec()).await {
            Ok(result) => accepted += result.accepted,
            Err(error) => {
                // 旧版云函数只认 project/conversation/artifact/device，
                // model/approval 等新 kind 会整批被拒（TASK143 自检）：
                // 降级去掉新 kind 重试，保证基础同步不被拖死；
                // 云函数升级后自动恢复全量上行。
                let message = error.user_message();
                let legacy: Vec<MsyncItem> = chunk
                    .iter()
                    .filter(|item| matches!(item.kind.as_str(), "project" | "conversation" | "artifact" | "device"))
                    .cloned()
                    .collect();
                if legacy.len() == chunk.len() {
                    return Err(message);
                }
                if !legacy.is_empty() {
                    let result = provider
                        .msync_push(token, legacy)
                        .await
                        .map_err(|error| error.user_message())?;
                    accepted += result.accepted;
                }
            }
        }
    }
    Ok(accepted)
}

async fn full_sync(
    app: &AppHandle,
    auth: &std::sync::Arc<crate::auth_ipc::AuthService>,
    session: &std::sync::Arc<crate::session::DesktopSession>,
    artifacts: &std::sync::Arc<ArtifactStore>,
    device: &MsyncItem,
    now: u64,
) {
    update_status(|status| status.syncing = true);
    let result = async {
        let (token, _) = auth.access().await.map_err(|error| error.user_message())?;
        let provider = auth.provider();
        // 先拉云端合并（手机新建/改名/删除项目、产物收藏），再上行，
        // 否则全量 push 会覆盖手机刚做的改动（TASK142）。
        merge_remote(app, &provider, &token, session, artifacts).await;
        let models = model_items(app, now);
        let items = build_sync_items(session, artifacts, device, &models);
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

/// 拉云端 project/artifact 合并进本地（TASK142 双向合并）：
/// - 手机新建项目（本地没有）按原 sync_id 建到桌面；
/// - 手机改名（云端 updated_at 更新）覆盖本地名称/描述；
/// - 手机删除（曾在云端见到、现消失且本地未再改）删本地，不复活；
/// - 手机收藏产物（payload.favorite 与本地不同且云端更新）应用到本地。
async fn merge_remote(
    app: &AppHandle,
    provider: &std::sync::Arc<dyn AuthProvider>,
    token: &str,
    session: &std::sync::Arc<crate::session::DesktopSession>,
    artifacts: &std::sync::Arc<ArtifactStore>,
) {
    load_known_projects(app);
    let kinds = vec!["project".to_string(), "artifact".to_string()];
    let Ok(pull) = provider.msync_pull(token, Some(kinds), None).await else { return };
    let mut cloud_projects: HashMap<String, u64> = HashMap::new();
    let local_artifacts: HashMap<String, (bool, u64)> = artifacts
        .list()
        .map(|list| list.into_iter().map(|a| (a.id.clone(), (a.star, a.updatedAt))).collect())
        .unwrap_or_default();
    for item in &pull.items {
        let payload: serde_json::Value = serde_json::from_str(&item.payload).unwrap_or_default();
        match item.kind.as_str() {
            "project" => {
                cloud_projects.insert(item.sync_id.clone(), item.updated_at_ms);
                let name = payload["name"].as_str().unwrap_or_default();
                let description = payload["description"].as_str().unwrap_or_default();
                let _ = session.project_apply_remote(&item.sync_id, name, description, item.updated_at_ms);
            }
            "artifact" => {
                if let Some(favorite) = payload["favorite"].as_bool() {
                    if let Some((star, updated_at)) = local_artifacts.get(&item.sync_id) {
                        if *star != favorite && item.updated_at_ms >= *updated_at {
                            let _ = artifacts.favorite(&item.sync_id, favorite);
                        }
                    }
                }
            }
            _ => {}
        }
    }
    // 手机删除判定：上次云端有、这次没有，且本地 updated_at 未超过
    // 上次云端时间（本地没在删除后又改过）才删本地。
    let previous: HashMap<String, u64> = known_cloud_projects()
        .lock()
        .map(|guard| guard.clone())
        .unwrap_or_default();
    if !previous.is_empty() {
        if let Ok(projects) = session.projects() {
            for project in projects {
                if project.id == "default-project" || cloud_projects.contains_key(&project.id) {
                    continue;
                }
                if let Some(seen_at) = previous.get(&project.id) {
                    if project.updated_at_ms <= *seen_at {
                        let _ = session.project_delete(&project.id);
                    }
                }
            }
        }
    }
    save_known_projects(app, &cloud_projects);
    if let Ok(mut guard) = known_cloud_projects().lock() {
        *guard = cloud_projects;
    }
}

/// 待审批上报 + 手机直批结果接收（TASK142）：
/// 先 pull approval 决定并执行（once/session=允许，reject=拒绝），
/// 再把仍待审批的请求上报云端；本地已处理的发 tombstone 清理。
async fn sync_approvals(
    app: &AppHandle,
    provider: &std::sync::Arc<dyn AuthProvider>,
    token: &str,
) {
    let (permissions, session) = {
        let services = app.state::<Services>();
        (services.eco.permissions.clone(), services.session.clone())
    };
    if let Ok(pull) = provider.msync_pull(token, Some(vec!["approval".to_string()]), None).await {
        for item in &pull.items {
            let payload: serde_json::Value = serde_json::from_str(&item.payload).unwrap_or_default();
            let status = payload["status"].as_str().unwrap_or_default();
            let allow = match status {
                "approved_once" | "approved_session" => Some(true),
                "rejected" => Some(false),
                _ => None,
            };
            if let Some(allow) = allow {
                match permissions.respond(&item.sync_id, allow) {
                    Ok(()) => {
                        update_status(|state| {
                            state.last_task_note = if allow {
                                "手机已批准待审批操作，继续执行".into()
                            } else {
                                "手机已拒绝待审批操作".into()
                            };
                        });
                        // 立即发 tombstone 清手机列表，不等下一轮重复 respond。
                        let mut tombstone = approval_item(&item.sync_id, "", "", "", "", now_ms());
                        tombstone.deleted = true;
                        let _ = push_items(provider, token, std::slice::from_ref(&tombstone)).await;
                        if let Ok(mut guard) = reported_approvals().lock() {
                            guard.remove(&item.sync_id);
                        }
                    }
                    Err(_) => {
                        // 本地已处理/已过期：发 tombstone，避免手机列表残留。
                        let mut tombstone = approval_item(&item.sync_id, "", "", "", "", now_ms());
                        tombstone.deleted = true;
                        let _ = push_items(provider, token, std::slice::from_ref(&tombstone)).await;
                        if let Ok(mut guard) = reported_approvals().lock() {
                            guard.remove(&item.sync_id);
                        }
                    }
                }
            }
        }
    }
    let pending = permissions.pending_views();
    let pending_ids: BTreeSet<String> = pending.iter().map(|view| view.request_id.clone()).collect();
    let mut to_push: Vec<MsyncItem> = Vec::new();
    for view in &pending {
        let already = reported_approvals()
            .lock()
            .map(|guard| guard.get(&view.request_id).map(|status| status == "pending").unwrap_or(false))
            .unwrap_or(false);
        if already {
            continue;
        }
        let task_title = view
            .task_id
            .parse::<u64>()
            .ok()
            .and_then(|id| session.thread(id).ok())
            .map(|thread| thread.task.title)
            .unwrap_or_default();
        let title = if task_title.is_empty() {
            format!("{} 请求确认", view.tool)
        } else {
            format!("「{task_title}」请求确认")
        };
        let detail = if view.summary.trim().is_empty() {
            format!("{}/{}", view.connector, view.tool)
        } else {
            view.summary.clone()
        };
        let conversation_sync_id = if view.task_id.trim().is_empty() {
            String::new()
        } else {
            format!("task-{}", view.task_id.trim())
        };
        to_push.push(approval_item(
            &view.request_id,
            &title,
            &detail,
            &view.task_id,
            &conversation_sync_id,
            view.requested_at_ms,
        ));
        if let Ok(mut guard) = reported_approvals().lock() {
            guard.insert(view.request_id.clone(), "pending".into());
        }
    }
    // 本地已答复（桌面点了允许/拒绝）的上报清理 tombstone。
    let stale: Vec<String> = reported_approvals()
        .lock()
        .map(|guard| {
            guard
                .iter()
                .filter(|(id, status)| status.as_str() == "pending" && !pending_ids.contains(*id))
                .map(|(id, _)| id.clone())
                .collect()
        })
        .unwrap_or_default();
    for id in stale {
        let mut tombstone = approval_item(&id, "", "", "", "", now_ms());
        tombstone.deleted = true;
        to_push.push(tombstone);
        if let Ok(mut guard) = reported_approvals().lock() {
            guard.remove(&id);
        }
    }
    if !to_push.is_empty() {
        let _ = push_items(provider, token, &to_push).await;
    }
}

/// 查手机任务在云端的当前状态（取消检测）。
async fn cloud_task_status(
    provider: &std::sync::Arc<dyn AuthProvider>,
    token: &str,
    task_id: &str,
) -> Option<String> {
    let list = provider.mtask_list(token, 100).await.ok()?;
    list.items
        .into_iter()
        .find(|item| item.task_id == task_id)
        .map(|item| item.status)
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
    if cloud_task_status(&provider, &running_token, &task.task_id).await.as_deref() == Some("cancelled") {
        update_status(|status| status.last_task_note = format!("手机任务已取消，未执行：{}", task.title));
        return;
    }
    if let Err(error) = provider.mtask_update(&running_token, &task.task_id, "running", "").await {
        update_status(|status| status.last_task_note = format!("回传任务开始状态失败：{}", error.user_message()));
    }
    update_status(|status| status.last_task_note = format!("正在执行手机任务：{}", task.title));
    let outcome = execute_mobile_task(&app, &task).await;
    if matches!(&outcome, Err(reason) if reason == CANCELLED_BY_PHONE) {
        update_status(|status| status.last_task_note = format!("手机任务已取消，已停止执行：{}", task.title));
        let _ = app.emit("task-updated", ());
        crate::session_changed(&app);
        return;
    }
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
        followup_task_id,
    ) = {
        let services = app.state::<Services>();
        // 按手机选的模型执行（TASK142）："channel|model" 或纯 model_id；
        // 空或已失效时回退桌面默认（resolve_channel 内部校验目录）。
        let (want_channel, want_model) = match task.model.trim().split_once('|') {
            Some((channel, model)) => (channel.trim().to_string(), Some(model.trim().to_string())),
            None if !task.model.trim().is_empty() => (String::new(), Some(task.model.trim().to_string())),
            None => (String::new(), None),
        };
        let want_effort = match task.thinking.trim() {
            "low" | "medium" | "high" | "max" => Some(task.thinking.trim().to_string()),
            _ => None,
        };
        let (channel_id, model, effort) =
            crate::resolve_channel(&services, &want_channel, want_model, want_effort)
                .or_else(|_| crate::resolve_channel(&services, "", None, None))?;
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
        // 追问在原对话续跑（TASK142）：conversation_sync_id="task-<id>"。
        let followup_task_id = if task.task_kind == "followup" {
            task.conversation_sync_id
                .trim()
                .strip_prefix("task-")
                .and_then(|raw| raw.parse::<u64>().ok())
                .filter(|id| {
                    services
                        .session
                        .snapshot()
                        .map(|snapshot| snapshot.tasks.iter().any(|entry| entry.id == *id && !entry.archived))
                        .unwrap_or(false)
                })
        } else {
            None
        };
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
            followup_task_id,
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
            start_new: followup_task_id.is_none(),
            background: true,
            schedule_id: None,
            task_id: followup_task_id,
        },
        effort,
    )?;
    let task_id = match followup_task_id {
        Some(id) => id,
        None => snapshot
            .tasks
            .iter()
            .map(|entry| entry.id)
            .filter(|id| !before_ids.contains(id))
            .max()
            .ok_or_else(|| "任务提交未生成新任务".to_string())?,
    };
    if followup_task_id.is_none() && !title.is_empty() {
        if let Ok(renamed) = session.rename(task_id, &title) {
            snapshot = renamed;
        }
    }
    if followup_task_id.is_none() && project_id != "default-project" {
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
    let mut last_cloud_check_ms = 0u64;
    let mut waiting_approval_id = String::new();
    loop {
        tokio::time::sleep(Duration::from_millis(1000)).await;
        // 每 5 秒查云端取消 + 待审批状态（TASK142）：手机取消后停执行
        // 且不覆盖 cancelled；待审批时回传 waiting_approval+approval_id。
        if now_ms().saturating_sub(last_cloud_check_ms) >= 5_000 {
            last_cloud_check_ms = now_ms();
            let (auth, permissions) = {
                let services = app.state::<Services>();
                (services.auth.clone(), services.eco.permissions.clone())
            };
            if let Ok((token, _)) = auth.access().await {
                let provider = auth.provider();
                if cloud_task_status(&provider, &token, &task.task_id).await.as_deref() == Some("cancelled") {
                    let _ = session.cancel(task_id);
                    return Err(CANCELLED_BY_PHONE.into());
                }
                let pending_approval = permissions
                    .pending_views()
                    .into_iter()
                    .find(|view| view.task_id == task_id.to_string());
                match pending_approval {
                    Some(view) if waiting_approval_id != view.request_id => {
                        waiting_approval_id = view.request_id.clone();
                        let _ = provider
                            .mtask_update_ex(&token, &task.task_id, "waiting_approval", "", &view.request_id)
                            .await;
                    }
                    None if !waiting_approval_id.is_empty() => {
                        waiting_approval_id.clear();
                        let _ = provider.mtask_update(&token, &task.task_id, "running", "").await;
                    }
                    _ => {}
                }
            }
        }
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
    last_approval_ms: &mut u64,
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
    if *last_approval_ms == 0 || now.saturating_sub(*last_approval_ms) >= 5_000 {
        *last_approval_ms = now;
        if let Ok((token, _)) = auth.access().await {
            let provider = auth.provider();
            sync_approvals(app, &provider, &token).await;
        }
    }
    let device = current_device_item(now);
    if *last_device_ms == 0 || now.saturating_sub(*last_device_ms) >= DEVICE_HEARTBEAT_MS {
        push_device_heartbeat(&auth, &device, now).await;
        *last_device_ms = now;
    }
    // 模型列表变化也要触发同步（否则新通道模型最长等 5 分钟周期）。
    let model_sig = model_items(app, 0)
        .iter()
        .map(|item| item.sync_id.clone())
        .collect::<Vec<_>>()
        .join(",");
    let signature = format!("{}|{model_sig}", compute_signature(&session, &artifacts));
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
        full_sync(app, &auth, &session, &artifacts, &device, now).await;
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
        let mut last_approval_ms = 0u64;
        loop {
            tick(
                &app,
                &mut last_full_sync_ms,
                &mut last_device_ms,
                &mut last_poll_ms,
                &mut last_signature,
                &mut pending_signature,
                &mut last_approval_ms,
            )
            .await;
            tokio::time::sleep(Duration::from_millis(SYNC_TICK_MS)).await;
        }
    });
}
