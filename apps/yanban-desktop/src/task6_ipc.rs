//! Task 6 settings/projects/memories/data-management Tauri commands.
use crate::Services;
use serde::Serialize;
use serde_json::json;
use tauri::Emitter;
use yanban_core::session_store::{ProjectView, Snapshot};
use yanban_core::settings::Settings;
use yanban_core::task6::{ClearLog, MemoryRecord, ProjectRecord, Task6Store};

#[derive(Serialize)]
pub struct ProjectMutation {
    pub project: Option<ProjectView>,
    pub snapshot: Snapshot,
}

use yanban_core::task6::EconomySelection as EconomyResult;

fn project_record(project: &ProjectView) -> ProjectRecord {
    ProjectRecord {
        id: project.id.clone(), name: project.name.clone(), description: project.description.clone(),
        instructions: project.instructions.clone(), created_at_ms: project.created_at_ms, updated_at_ms: project.updated_at_ms,
    }
}

fn sync_project(services: &Services, project: &ProjectView) -> Result<(), String> {
    services.task6.upsert_project(&project_record(project))
}

fn notify_projects(services: &Services) {
    let _ = services.app.emit("yanban://project/changed", ());
    crate::session_changed(&services.app);
}

/// Mirror project rows between the session snapshot (task foreign keys) and the
/// SQLite `projects` table (durable store/export) at startup.
pub fn bootstrap_projects(session: &yanban_core::session_store::DesktopSession, store: &Task6Store) -> Result<(), String> {
    for project in session.projects()? {
        if project.id == "default-project" { continue; }
        store.upsert_project(&project_record(&project))?;
    }
    for record in store.list_projects()? {
        session.ensure_project(&record.id, &record.name, &record.description, &record.instructions, record.created_at_ms, record.updated_at_ms)?;
    }
    Ok(())
}

/// B25 统一搜索工具：开关关闭时不可用；只查询本地知识库/资料库，
/// 已连接连接器列为可用来源，未连接来源跳过并标注原因。
#[tauri::command]
pub fn agent_search(query: String, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let prefs = services.executor.models.settings.get()?;
    if !prefs.agent_search {
        return Err("Agent全应用搜索已关闭，统一搜索工具不可用".into());
    }
    let q = query.trim();
    if q.is_empty() {
        return Err("请输入搜索关键词".into());
    }
    let knowledge = services.knowledge.search(q, limit.unwrap_or(20), None, true)?;
    let cards = services.eco.connectors.view("default", "1")?.cards;
    let mut sources = Vec::new();
    let mut skipped = Vec::new();
    for card in cards {
        let item = json!({"id": card.entry.id, "name": card.entry.name, "status": card.status.label()});
        if card.status == yanban_core::connectors::Status::Connected {
            sources.push(item);
        } else if card.entry.available && card.entry.readiness != "unavailable" {
            skipped.push(json!({"id": card.entry.id, "name": card.entry.name, "reason": card.message}));
        }
    }
    Ok(json!({
        "query": q,
        "scope": "本地知识库/资料库 + 已连接连接器",
        "privacy": "本地索引保存在本机、不出本机；连接器内容按该连接器的授权范围访问",
        "hits": knowledge.hits,
        "vector_enabled": knowledge.vector_enabled,
        "connectors": sources,
        "skipped": skipped
    }))
}

#[tauri::command]
pub fn preferences_get(services: tauri::State<'_, Services>) -> Result<Settings, String> {
    services.executor.models.settings.get()
}

#[tauri::command]
pub fn preferences_set(value: Settings, services: tauri::State<'_, Services>, window: tauri::Window) -> Result<Settings, String> {
    let data_dir = services.data_dir.clone();
    let device = services.device.clone();
    let saved = crate::models_ipc::save_preferences(value, services, window)?;
    let _ = std::fs::write(data_dir.join("long-term-memory.md"), saved.long_term_memory.as_bytes());
    device.sync_enabled()?;
    Ok(saved)
}

#[tauri::command]
pub fn project_list(services: tauri::State<'_, Services>) -> Result<Vec<ProjectView>, String> {
    let projects = services.session.projects()?;
    for project in &projects {
        if project.id != "default-project" { sync_project(&services, project)?; }
    }
    Ok(projects)
}

#[tauri::command]
pub fn project_create(name: String, description: Option<String>, instructions: Option<String>, services: tauri::State<'_, Services>) -> Result<ProjectMutation, String> {
    let (project, snapshot) = services.session.project_create(&name, description.as_deref().unwrap_or(""), instructions.as_deref().unwrap_or(""))?;
    sync_project(&services, &project)?;
    notify_projects(&services);
    Ok(ProjectMutation { project: Some(project), snapshot })
}

#[tauri::command]
pub fn project_rename(id: String, name: String, services: tauri::State<'_, Services>) -> Result<ProjectMutation, String> {
    let (project, snapshot) = services.session.project_update(&id, Some(name), None, None)?;
    sync_project(&services, &project)?;
    notify_projects(&services);
    Ok(ProjectMutation { project: Some(project), snapshot })
}

#[tauri::command]
pub fn project_update(id: String, name: Option<String>, description: Option<String>, instructions: Option<String>, services: tauri::State<'_, Services>) -> Result<ProjectMutation, String> {
    let (project, snapshot) = services.session.project_update(&id, name, description, instructions)?;
    sync_project(&services, &project)?;
    notify_projects(&services);
    Ok(ProjectMutation { project: Some(project), snapshot })
}

#[tauri::command]
pub fn project_delete(id: String, services: tauri::State<'_, Services>) -> Result<ProjectMutation, String> {
    if id == "default-project" { return Err("默认项目不能删除".into()); }
    let snapshot = services.session.project_delete(&id)?;
    services.task6.delete_project(&id)?;
    notify_projects(&services);
    Ok(ProjectMutation { project: None, snapshot })
}

#[tauri::command]
pub fn memory_list(services: tauri::State<'_, Services>) -> Result<Vec<MemoryRecord>, String> {
    let (logged_in, account_hash) = crate::auth_ipc::memory_visibility(&services);
    services.task6.list_memories_visible(logged_in, account_hash.as_deref())
}

#[tauri::command]
pub fn memory_add(content: String, source: Option<String>, level: Option<String>, project_id: Option<String>, services: tauri::State<'_, Services>) -> Result<MemoryRecord, String> {
    let source = source.as_deref().unwrap_or("manual");
    let level = level.as_deref().unwrap_or("user");
    let project = project_id.as_deref().unwrap_or("");
    let record = services.task6.add_memory(&content, source, level, project)?;
    let _ = services.knowledge.add_memory_item(&record.content, &record.level, &record.project_id, &record.source, 0, 1.0);
    crate::auth_ipc::kick_sync_for(&services);
    Ok(record)
}

#[tauri::command]
pub fn memory_import(lines: Vec<String>, services: tauri::State<'_, Services>) -> Result<Vec<MemoryRecord>, String> {
    let saved = services.task6.import_memories(&lines, "import")?;
    for record in &saved {
        let _ = services.knowledge.add_memory_item(&record.content, &record.level, &record.project_id, &record.source, 0, 1.0);
    }
    crate::auth_ipc::kick_sync_for(&services);
    Ok(saved)
}

#[tauri::command]
pub fn memory_update(id: i64, content: String, services: tauri::State<'_, Services>) -> Result<MemoryRecord, String> {
    let old = services.task6.get_memory(id)?;
    let record = services.task6.update_memory(id, &content)?;
    if let Some(old) = old {
        if old.content != record.content {
            for item in services.knowledge.list_items(&old.content, 100).unwrap_or_default() {
                if item.kind == "memory" && item.content == old.content {
                    let _ = services.knowledge.delete_item(&item.item_id);
                }
            }
            let _ = services.knowledge.add_memory_item(&record.content, &record.level, &record.project_id, &record.source, 0, 1.0);
        }
    }
    crate::auth_ipc::kick_sync_for(&services);
    Ok(record)
}

#[tauri::command]
pub fn memory_delete(id: i64, services: tauri::State<'_, Services>) -> Result<(), String> {
    let old = services.task6.get_memory(id)?;
    services.task6.delete_memory(id)?;
    if let Some(old) = old {
        for item in services.knowledge.list_items(&old.content, 100).unwrap_or_default() {
            if item.kind == "memory" && item.content == old.content {
                let _ = services.knowledge.delete_item(&item.item_id);
            }
        }
    }
    crate::auth_ipc::kick_sync_for(&services);
    Ok(())
}

#[tauri::command]
pub fn data_export(services: tauri::State<'_, Services>) -> Result<String, String> {
    services.task6.checkpoint()?;
    let path = yanban_core::transfer::export_package(&services.data_dir, &services.data_dir.join("exports"))?;
    Ok(path.display().to_string())
}

#[tauri::command]
pub async fn data_export_dialog(default_file_name: String, services: tauri::State<'_, Services>) -> Result<String, String> {
    services.task6.checkpoint()?;
    let data_dir = services.data_dir.clone();
    let trimmed = default_file_name.trim();
    let name = if trimmed.is_empty() {
        "研伴备份.zip".to_string()
    } else if trimmed.to_lowercase().ends_with(".zip") {
        trimmed.to_string()
    } else {
        format!("{trimmed}.zip")
    };
    let chosen = tauri::async_runtime::spawn_blocking(move || crate::artifacts_ipc::save_file_dialog(&name, "zip"))
        .await
        .map_err(|_| "保存对话框不可用")??;
    let exported = yanban_core::transfer::export_package(&data_dir, &data_dir.join("exports"))?;
    let written = std::fs::copy(&exported, &chosen).map(|_| ()).map_err(|_| "写入导出文件失败".to_string());
    let _ = std::fs::remove_file(&exported);
    written?;
    Ok(chosen)
}

#[tauri::command]
pub fn data_clear(confirm: bool, services: tauri::State<'_, Services>) -> Result<ClearLog, String> {
    if !confirm { return Err("清除全部数据需要二次确认".into()); }
    let removed_memories = services.task6.list_memories()?.len();
    let removed_projects = services.task6.list_projects()?.iter().filter(|project| project.id != "default-project").count();
    let (removed_tasks, _) = services.session.clear_all()?;
    services.task6.clear_memories()?;
    services.task6.clear_projects_except_default()?;
    let record = ClearLog {
        path: services.data_dir.join("logs").join("data-clear.log").display().to_string(),
        removed_tasks, removed_memories, removed_projects, at_ms: yanban_core::task6::now_ms(),
    };
    yanban_core::task6::append_clear_log(&services.data_dir, &record)?;
    let _ = services.app.emit("yanban://data/cleared", ());
    crate::session_changed(&services.app);
    Ok(record)
}

#[tauri::command]
pub fn agent_control_request(app: String, action: Option<String>, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let app = app.trim();
    if app.is_empty() { return Err("请指定要操作的应用".into()); }
    let preferences = services.executor.models.settings.get()?;
    if !preferences.agent_control || !preferences.agent_control_authorized {
        return Err("电脑应用操控未开启或尚未完成系统授权确认，请在设置 → 智能体中开启".into());
    }
    if preferences.agent_blocked_apps.iter().any(|blocked| blocked.eq_ignore_ascii_case(app)) {
        return Err(format!("已禁止研伴操作「{}」，本次{}请求被拒绝", app, action.as_deref().unwrap_or("操控")));
    }
    if let Some(blocked) = services.control_blocklist.find_match(app, "", "")? {
        return Err(format!("已禁止研伴操作「{}」（{}），本次{}请求被拒绝", blocked.app_name, blocked.exe_path, action.as_deref().unwrap_or("操控")));
    }
    Err("电脑操控请通过任务工具或语音指令发起；本接口不再接受无目标路径的直接请求".into())
}

#[tauri::command]
pub fn economy_apply(services: tauri::State<'_, Services>) -> Result<EconomyResult, String> {
    let mut preferences = services.executor.models.settings.get()?;
    let result = yanban_core::task6::pick_economy_default(&services.executor.models, &mut preferences)?;
    if result.changed {
        if !preferences.agent_economy { preferences.agent_economy = true; }
        services.executor.models.settings.save(preferences)?;
    }
    Ok(result)
}

pub struct PersonalContextResult {
    pub text: String,
    pub notices: Vec<String>,
}

/// Personal-context budget in characters. The local accounting treats one
/// character as one token (conservative for Chinese) and reserves a quarter of
/// the window plus the base prompt for the conversation and the reply.
pub fn personal_budget_for_model(services: &Services, channel_id: &str, model_id: &str) -> Option<usize> {
    let snapshot = services.executor.models.snapshot().ok()?;
    let channel = snapshot.channels.iter().find(|channel| channel.id == channel_id)?;
    let model = channel.models.iter().find(|model| model.id == model_id)?;
    let window = model.context_window? as usize;
    let base = yanban_core::prompt::BASE_PROMPT.chars().count();
    let reserve = window / 4;
    Some(window.saturating_sub(base + reserve).max(2_000))
}

/// Compose the task-time personalization/project context in the fixed B17
/// order: persona → call/name → style → instructions → project instructions →
/// memory. Truncation happens memory-first, then persona; instructions are
/// never truncated and the caller emits the notices into the conversation.
pub fn task_system_context(services: &Services, project_id: Option<&str>, budget_chars: Option<usize>) -> Result<PersonalContextResult, String> {
    let preferences = services.executor.models.settings.get()?;
    let project = project_id
        .filter(|id| !id.is_empty() && *id != "default-project")
        .and_then(|id| services.session.project(id).ok().flatten());
    let (logged_in, account_hash) = crate::auth_ipc::memory_visibility(services);
    let local_memories = if preferences.mem_local {
        services.task6.prompt_context_visible(project_id, logged_in, account_hash.as_deref())?
    } else {
        String::new()
    };
    let project_pair = project.as_ref().map(|project| (project.name.as_str(), project.instructions.as_str()));
    let result = yanban_core::personal::build_personal_context(
        &preferences.pers_persona,
        &preferences.pers_call,
        &preferences.pers_name,
        &preferences.pers_style,
        &preferences.pers_instruction,
        project_pair,
        &preferences.long_term_memory,
        &local_memories,
        budget_chars,
    );
    Ok(PersonalContextResult { text: result.text, notices: result.notices })
}
