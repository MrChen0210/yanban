//! 任务20 IPC：B43 向量、B45 项目分工、B46/B47 输入增强后端、B12 定时本体、模型互调。
use crate::Services;
use base64::{engine::general_purpose::STANDARD, Engine as _};
use serde_json::{json, Value};
use std::sync::atomic::Ordering;
use std::sync::OnceLock;
use tauri::Emitter;
use yanban_core::task20::{DispatchGate, DispatchRequest, ProjectRole, Task20Store};

fn store(services: &Services) -> Result<Task20Store, String> { Task20Store::open(&services.data_dir) }
fn gate() -> &'static DispatchGate { static GATE: OnceLock<DispatchGate> = OnceLock::new(); GATE.get_or_init(DispatchGate::default) }
fn decode(data: &str) -> Result<Vec<u8>, String> {
    if data.len() > 140 * 1024 * 1024 { return Err("附件超过单文件 100MB 上限".into()); }
    STANDARD.decode(data).map_err(|_| "附件编码无效".to_string())
}

#[tauri::command]
pub fn attachment_add(name: String, base64: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let bytes = decode(&base64)?;
    Ok(serde_json::to_value(store(&services)?.attachment_add(&name, &bytes)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_role_set(project_id: String, role: String, provider: String, model_id: String, expert_id: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let store = store(&services)?;
    store.set_role(&ProjectRole { project_id: project_id.clone(), role, provider, model_id, expert_id: expert_id.unwrap_or_default() })?;
    Ok(serde_json::to_value(store.roles(&project_id)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_role_list(project_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(serde_json::to_value(store(&services)?.roles(&project_id)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_role_delete(project_id: String, role: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let store = store(&services)?; store.delete_role(&project_id, &role)?;
    Ok(serde_json::to_value(store.roles(&project_id)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_file_add(project_id: String, name: String, base64: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let bytes = decode(&base64)?;
    Ok(serde_json::to_value(store(&services)?.add_project_file(&project_id, &name, &bytes)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_file_list(project_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(serde_json::to_value(store(&services)?.project_files(&project_id)?).unwrap_or_default())
}
#[tauri::command]
pub fn project_context_get(project_id: String, task: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let store = store(&services)?;
    Ok(json!({ "context": store.project_context(&project_id, &task, 24_000)?, "roles": store.roles(&project_id)? }))
}

/// 任务23 B45：按项目角色分工真实派发一次模型调用（使用分工中的通道/模型）。
#[tauri::command]
pub async fn project_role_dispatch(project_id: String, role: String, task: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let store = store(&services)?;
    let route = store.route_role(&project_id, &role)?.ok_or_else(|| format!("项目「{project_id}」未配置角色「{role}」的分工"))?;
    let system = if route.expert_id.trim().is_empty() {
        format!("你是研伴项目「{project_id}」的{}角色执行者。只完成分配的任务，输出可核查结果。", role)
    } else {
        let catalog = yanban_core::ecosystem::EcosystemStore::from_snapshot(services.eco.snapshot()?)?;
        let expert = catalog.expert(&route.expert_id).ok_or_else(|| format!("分工引用的专家 {} 不存在", route.expert_id))?;
        format!("{}", expert.system_prompt)
    };
    let result = services.executor.complete_prompt_for(&route.provider, &route.model_id, &system, &task).await?;
    Ok(json!({ "project_id": project_id, "role": role, "provider": route.provider, "model": route.model_id, "result": result }))
}

#[tauri::command]
pub fn schedule_create_v2(name: String, prompt: String, timezone: Option<String>, cron: Option<String>, interval_ms: Option<u64>, run_at_ms: Option<u64>, model_ref: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let snapshot = services.session.snapshot()?;
    let selection = yanban_core::ecosystem::Selection { expert_id: snapshot.expert_id.clone(), skill_ids: snapshot.skill_ids.clone(), connector_ids: snapshot.connector_ids.clone() };
    let now = yanban_core::task20::now_ms();
    let timezone = timezone.filter(|value| !value.trim().is_empty())
        .or_else(|| std::env::var("YANBAN_SCHEDULE_TIMEZONE").ok().filter(|value| !value.trim().is_empty()))
        .unwrap_or_else(|| "Asia/Shanghai".into());
    let job = services.eco.update(|eco| eco.add_schedule_v2(name, "default-project".into(), prompt, timezone,
        cron.unwrap_or_default(), interval_ms.unwrap_or(0), run_at_ms.unwrap_or(now + 60_000), model_ref.unwrap_or_default(),
        selection, snapshot.library_item_ids.clone(), now, yanban_core::task20::local_tz_offset_min()))?;
    let _ = services.app.emit("schedule-updated", ());
    Ok(serde_json::to_value(job).unwrap_or_default())
}
#[tauri::command]
pub fn schedule_update_plan(schedule_id: String, cron: Option<String>, interval_ms: Option<u64>, run_at_ms: Option<u64>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let now = yanban_core::task20::now_ms();
    let job = services.eco.update(|eco| eco.update_schedule_plan(&schedule_id, cron.unwrap_or_default(), interval_ms.unwrap_or(0), run_at_ms.unwrap_or(0), now, yanban_core::task20::local_tz_offset_min()))?;
    let _ = services.app.emit("schedule-updated", ());
    Ok(serde_json::to_value(job).unwrap_or_default())
}
#[tauri::command]
pub fn schedule_runs_list(schedule_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(serde_json::to_value(store(&services)?.schedule_runs(&schedule_id)?).unwrap_or_default())
}

#[tauri::command]
pub fn knowledge_vector_rebuild(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let count = services.knowledge.rebuild_vector_index()?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(json!({ "indexed_chunks": count, "vector_enabled": true }))
}
#[tauri::command]
pub fn knowledge_vector_disable(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.knowledge.disable_vector_index()?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(json!({ "vector_enabled": false }))
}

/// 模型互调：主模型派子模型。闸门校验后真调用目标模型，结果回填并标注，
/// 用量按目标模型分别记账（记录含 input/output token 估算与真实调用）。
#[tauri::command]
pub async fn model_dispatch_subtask(root_id: String, parent_id: Option<String>, parent_depth: u8,
    main_channel: String, main_model: String, to_channel: String, to_model: String,
    task: String, approved: Option<bool>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let registry = services.executor.models.snapshot()?;
    let connected: Vec<(String, String)> = registry.channels.iter().filter(|c| c.usable())
        .flat_map(|c| c.models.iter().map(move |m| (c.id.clone(), m.id.clone()))).collect();
    gate().set_connected(connected);
    let permission_mode = services.executor.models.settings.get().map(|s| s.permission_mode).unwrap_or_else(|_| "full_access".into());
    let req = DispatchRequest { root_id: root_id.clone(), parent_id, parent_depth, main_channel, main_model: main_model.clone(),
        from_model: main_model, to_channel: to_channel.clone(), to_model: to_model.clone(), task: task.clone(),
        permission_mode, approved: approved.unwrap_or(false) };
    let (record, cancel) = gate().begin(&req)?;
    let _ = services.app.emit("yanban://model-dispatch", json!({ "record": record, "phase": "started" }));
    let redacted = gate().redacted_task(&task)?;
    let system = "你是研伴的子模型，只完成派给你的子任务，输出结果供主模型汇总。";
    let result = services.executor.complete_prompt_for(&to_channel, &to_model, system, &redacted).await;
    if cancel.load(Ordering::SeqCst) {
        let finished = gate().finish(&record.id, "", false)?;
        let _ = services.app.emit("yanban://model-dispatch", json!({ "record": finished, "phase": "cancelled" }));
        return Err("子任务已取消，结果不回填".into());
    }
    match result {
        Ok(text) => {
            let finished = gate().finish(&record.id, &text, true)?;
            let _ = services.app.emit("yanban://model-dispatch", json!({ "record": finished, "phase": "done" }));
            Ok(json!({ "record": finished, "result": text, "usage_by_model": gate().usage_by_model(&root_id) }))
        }
        Err(error) => { let _ = gate().finish(&record.id, "", false); Err(error) }
    }
}
#[tauri::command]
pub fn model_dispatch_cancel(dispatch_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate().cancel(&dispatch_id)?;
    let _ = services.app.emit("yanban://model-dispatch", json!({ "id": dispatch_id, "phase": "cancelled" }));
    Ok(json!({ "cancelled": true }))
}
#[tauri::command]
pub fn model_dispatch_records(root_id: String) -> Result<Value, String> {
    Ok(json!({ "records": gate().records(&root_id), "usage_by_model": gate().usage_by_model(&root_id), "connected": gate().connected_list() }))
}
#[tauri::command]
pub fn context_window_for(model: String) -> Value {
    match yanban_core::task20::known_context_window(&model) {
        Some(window) => json!({ "model": model, "window_tokens": window, "window_label": yanban_core::task20::fmt_tokens(window) }),
        None => json!({ "model": model, "window_tokens": null, "window_label": null }),
    }
}
