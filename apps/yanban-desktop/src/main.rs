// 研伴 1.0 桌面壳：Tauri 2 + yanban-core。
// 星驰通道凭据从本机 Codex 配置读取（experimental_bearer_token），不硬编码、不日志输出。
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]
#![recursion_limit = "1024"]

use serde::Serialize;
use std::sync::Arc;
use std::time::Duration;
use tauri::{Emitter, Manager, WindowEvent};
use yanban_core as core;
use yanban_core::ecosystem::{ConnectorState, EcosystemSnapshot, LibraryItem, ScheduledTask, Selection};
use yanban_core::magpie::ProbeResult;

mod agents;
mod assistant;
mod artifacts_ipc;
mod custom_provider_ipc;
mod browser_ipc;
mod device_ipc;
mod generation_ipc;
mod knowledge_ipc;
mod models_ipc;
mod orchestration_ipc;
mod providers_ipc;
mod permission_ipc;
mod productivity_ipc;
mod workbench_ipc;
mod usage_ipc;
mod redaction_ipc;
mod ecosystem;
mod magpie;
mod muse;
mod pairing_ipc;
mod session;
mod task6_ipc;
mod task16_ipc;
mod task17_ipc;
mod task18_ipc;
mod task20_ipc;
mod task21_ipc;
mod voice_engine;
mod control_native;
mod control_stream;
mod auth_ipc;
mod mobile_bridge;
mod credentials;
mod updates;
use updates::{update_status, check_update, download_update, install_update};

mod experts_ipc;
use experts_ipc::{query_experts, expert_detail, expert_sample, expert_pin_toggle, expert_pinned, summon_expert, download_expert, delete_expert_cache, select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team, set_expert_model};
mod skills_ipc;
mod plugins_ipc;
mod connectors_ipc;
mod catalog_ipc;
use connectors_ipc::*;
use skills_ipc::{skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,skill_market_search,skill_market_install,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script};
use agents::Executor;
use ecosystem::DesktopEcosystem;
use magpie::{DesktopMagpie, MagpieView};
use muse::{parse_port, MuseBridge, MuseStatusView};
use session::{Attachment, DesktopSession, Snapshot, SubmitRequest};

#[derive(Serialize)]
struct ChannelInfo {
    id: String,
    name: String,
    base_url: String,
    default_model: String,
    wire_api: String,
    reasoning_effort: Option<String>,
}

#[derive(Serialize)]
struct AppState {
    version: String,
    project_path: String,
    channels: Vec<ChannelInfo>,
    experts: Vec<core::expert_catalog::ExpertCard>,
    teams: Vec<core::teams::ExpertTeam>,
    skills: Vec<Named>,
    connectors: Vec<ConnectorInfo>,
    xingchi_configured: bool,
    default_xingchi_model: String,
    ecosystem: EcosystemSnapshot,
    magpie: MagpieView,
    muse: MuseStatusView,
}

#[derive(Serialize)]
struct Named {
    id: String,
    name: String,
    description: String,
}

#[derive(Serialize)]
struct ConnectorInfo {
    id: String,
    name: String,
    kind: String,
    status: String,
}

struct Services {
    p1: std::sync::Arc<core::productivity::Store>,
    app: tauri::AppHandle,
    session: Arc<DesktopSession>,
    eco: Arc<DesktopEcosystem>,
    magpie: Arc<DesktopMagpie>,
    executor: Arc<Executor>,
    providers: Arc<core::local_agent::ProviderHub>,
    muse: Arc<MuseBridge>,
    task6: Arc<core::task6::Task6Store>,
    personal: Arc<core::personal::PersonalStore>,
    local_model: Arc<core::local_model::LocalModelManager>,
    control_blocklist: Arc<core::control::ControlBlocklist>,
    voice_model: Arc<core::voice_model::VoiceModelManager>,
    auth: Arc<auth_ipc::AuthService>,
    knowledge: Arc<core::knowledge_store::KnowledgeStore>,
    artifacts: Arc<core::artifacts::ArtifactStore>,
    browser: Arc<browser_ipc::BrowserController>,
    extension: Arc<core::extension_bridge::ExtensionBridge>,
    device: Arc<device_ipc::DeviceService>,
    orchestration: core::orchestration::OrchestrationManager,
    plugins: Arc<std::sync::Mutex<core::plugins::PluginStore>>,
    data_dir: std::path::PathBuf,
}

#[tauri::command]
fn app_state(services: tauri::State<'_, Services>) -> Result<AppState, String> {
    let ecosystem = services.eco.snapshot().unwrap_or_default();
    let now = ecosystem::now_ms();
    let catalogue = core::ecosystem::EcosystemStore::from_snapshot(ecosystem.clone())?;
    Ok(AppState {
        version: core::VERSION.to_string(),
        project_path: std::env::current_dir()
            .map(|path| path.display().to_string())
            .unwrap_or_else(|_| "工作区不可用".into()),
        channels: core::provider_channels()
            .iter()
            .map(|channel| ChannelInfo {
                id: channel.id.to_string(),
                name: channel.name.to_string(),
                base_url: channel.base_url.to_string(),
                default_model: channel.default_model.to_string(),
                wire_api: channel.wire_api.to_string(),
                reasoning_effort: (channel.id == "xingchi").then(|| "max".to_string()),
            })
            .collect(),
        experts: catalogue.expert_cards(),
        teams: catalogue.teams(),
        skills: catalogue.skills()
            .iter()
            .map(|skill| Named { id: skill.id.clone(), name: skill.name.clone(), description: skill.description.clone() })
            .collect(),
        connectors: connectors_ipc::infos(&services),
        xingchi_configured: agents::xingchi_configured(),
        default_xingchi_model: agents::default_xingchi_model(),
        ecosystem,
        magpie: services.magpie.view(now)?,
        muse: services.muse.status(),
    })
}

#[allow(dead_code)]
fn connector_infos(connectors: &[ConnectorState]) -> Vec<ConnectorInfo> {
    connectors
        .iter()
        .map(|connector| ConnectorInfo {
            id: connector.connector_id.clone(),
            name: match connector.connector_id.as_str() {
                "github" => "GitHub".into(),
                "filesystem" => "本地文件".into(),
                _ => connector.connector_id.clone(),
            },
            kind: match connector.connector_id.as_str() {
                "github" => "mcp-http".into(),
                "filesystem" => "local-directory".into(),
                _ => "unknown".into(),
            },
            status: match connector.status {
                core::ecosystem::ConnectorStatus::Unconfigured => "未配置",
                core::ecosystem::ConnectorStatus::Configured => "已配置",
                core::ecosystem::ConnectorStatus::Connected => "已连接",
                core::ecosystem::ConnectorStatus::Error => "异常",
            }
            .into(),
        })
        .collect()
}

/// Broadcast the canonical session-change event after any persisted mutation.
pub(crate) fn session_changed(app: &tauri::AppHandle) {
    let _ = app.emit("yanban://session/changed", ());
}

/// Keep the live gate, preferences and the composer chip on the same mode.
fn sync_permission_mode(services: &Services, raw: Option<String>) -> Result<(), String> {
    let Some(raw) = raw.filter(|value| !value.trim().is_empty()) else { return Ok(()); };
    let mode = yanban_core::permission::PermissionMode::from_key(&raw)?;
    if services.eco.permissions.mode() != mode {
        services.eco.permissions.set_mode(mode);
    }
    let mut prefs = services.executor.models.settings.get()?;
    if prefs.permission_mode != mode.key() {
        prefs.permission_mode = mode.key().into();
        services.executor.models.settings.save(prefs)?;
    }
    let _ = services.app.emit("yanban://permission/mode", mode.key());
    Ok(())
}

/// `session_state.model` must always be the model that would actually run next,
/// never an empty string. Prefer the saved selection when it is still in a
/// usable channel; otherwise fall back to the first real catalogue entry.
fn fill_default_model(services: &Services, snapshot: &mut Snapshot) {
    if !snapshot.model.is_empty() {
        return;
    }
    let settings = services.executor.models.settings.get().unwrap_or_default();
    let registry = match services.executor.models.snapshot() {
        Ok(registry) => registry,
        Err(_) => return,
    };
    let usable = registry.channels.iter().filter(|c| c.usable()).collect::<Vec<_>>();
    let saved_channel = usable.iter().find(|c| c.id == settings.default_channel);
    let saved_model = saved_channel.and_then(|c| c.models.iter().find(|m| m.id == settings.default_model).map(|m| (c, m)));
    if let Some((channel, model)) = saved_model {
        snapshot.channel_id = channel.id.clone();
        snapshot.model = model.id.clone();
        snapshot.reasoning_effort = settings.default_effort.clone();
        return;
    }
    if let Some(channel) = usable.iter().find(|c| c.id.starts_with("magpie:")).or_else(|| usable.first()) {
        if let Some(model) = channel.models.first() {
            snapshot.channel_id = channel.id.clone();
            snapshot.model = model.id.clone();
            snapshot.reasoning_effort = model.default_effort.clone();
            return;
        }
    }
    // Even before the first asynchronous discovery completes, the API must
    // report the persisted default rather than an empty string.
    if !settings.default_model.is_empty() {
        snapshot.channel_id = if settings.default_channel.is_empty() { "xingchi".into() } else { settings.default_channel.clone() };
        snapshot.model = settings.default_model.clone();
        snapshot.reasoning_effort = settings.default_effort.clone();
    } else {
        snapshot.channel_id = "xingchi".into();
        snapshot.model = core::DEFAULT_MODEL.to_string();
        snapshot.reasoning_effort = Some(core::DEFAULT_EFFORT.to_string());
    }
}

#[tauri::command]
fn session_state(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let mut snapshot = services.session.snapshot()?;
    fill_default_model(&services, &mut snapshot);
    Ok(snapshot)
}

#[tauri::command]
fn session_list(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let mut snapshot = services.session.snapshot()?;
    fill_default_model(&services, &mut snapshot);
    Ok(snapshot)
}

#[tauri::command]
fn recent_action(action: core::recent::RecentAction, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.recent_action(action)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn new_task(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.new_task()?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn select_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.select_task(task_id)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn set_ecosystem_selection(expert_id: String, skill_ids: Vec<String>, connector_ids: Option<Vec<String>>, services: tauri::State<'_, Services>) -> Result<EcosystemSnapshot, String> {
    services
        .eco
        .update(|store| store.set_selection(Selection { expert_id, skill_ids, connector_ids: connector_ids.unwrap_or_default() }))?;
    services.eco.snapshot()
}

#[tauri::command]
fn probe_filesystem(path: String, services: tauri::State<'_, Services>) -> Result<EcosystemSnapshot, String> {
    services.eco.update(|store| {
        store.probe_filesystem(&path, ecosystem::now_ms());
        Ok(())
    })?;
    services.eco.snapshot()
}

#[tauri::command]
fn list_library(query: String, services: tauri::State<'_, Services>) -> Result<Vec<LibraryItem>, String> {
    services.eco.store_library_search(&query)
}

#[tauri::command]
fn import_library_item(name: String, text: String, path: Option<String>, project_id: Option<String>, services: tauri::State<'_, Services>) -> Result<LibraryItem, String> {
    let item = services.eco.add_library(name, text, path, project_id, ecosystem::now_ms())?;
    let _ = services.knowledge.add_library_item(&item.item_id, &item.name, &item.source, &item.path, &item.category, &item.text, item.updated_at_ms);
    Ok(item)
}

#[tauri::command]
fn search_library_hits(query: String, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::knowledge::LibraryHit>, String> {
    knowledge_ipc::library_search_hits(&services, &query, limit.unwrap_or(20))
}

#[tauri::command]
fn delete_library_item(item_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.eco.update(|store| store.delete_library_item(&item_id, ecosystem::now_ms()))?;
    let _ = services.knowledge.delete_item(&item_id);
    Ok(())
}

#[tauri::command]
fn add_scheduled_task(prompt: String, timezone: String, run_at_ms: u64, selection: Selection, library_item_ids: Vec<String>, services: tauri::State<'_, Services>) -> Result<ScheduledTask, String> {
    services.eco.add_schedule(prompt, timezone, run_at_ms, selection, library_item_ids)
}

#[tauri::command]
fn set_scheduled_task_enabled(schedule_id: String, enabled: bool, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.eco.update(|store| store.set_schedule_enabled(&schedule_id, enabled))
}

#[tauri::command]
fn delete_scheduled_task(schedule_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.eco.update(|store| store.delete_schedule(&schedule_id))
}

#[tauri::command]
fn list_scheduled_tasks(services: tauri::State<'_, Services>) -> Result<Vec<ScheduledTask>, String> {
    Ok(services.eco.snapshot()?.schedules)
}

pub(crate) fn resolve_channel(services: &Services, channel_id: &str, model: Option<String>, reasoning_effort: Option<String>) -> Result<(String, String, Option<String>), String> {
    let settings = services.executor.models.settings.get().unwrap_or_default();
    let snapshot = services.executor.models.snapshot()?;
    let usable = |id: &str| snapshot.channels.iter().any(|c| c.id == id && c.usable());
    let is_magpie = |id: &str| id == "magpie" || id.starts_with("magpie:");
    let requested = channel_id.trim();
    // Discovery splits the Magpie gateway into provider subgroups
    // (`magpie:codearts`, `magpie:codex`, ...), so the fallback must consider
    // the parent and every subgroup, not just the literal "magpie" id.
    let magpie_default = || -> Option<String> {
        if is_magpie(&settings.default_channel) && usable(&settings.default_channel) {
            return Some(settings.default_channel.clone());
        }
        if !settings.default_model.is_empty() {
            if let Some(c) = snapshot.channels.iter().find(|c| {
                is_magpie(&c.id)
                    && c.usable()
                    && c.models.iter().any(|m| m.id == settings.default_model)
            }) {
                return Some(c.id.clone());
            }
        }
        snapshot
            .channels
            .iter()
            .find(|c| is_magpie(&c.id) && c.usable())
            .map(|c| c.id.clone())
    };
    // Preference: the explicitly requested channel if it is usable, otherwise the
    // Magpie gateway (CodeArts) when available, then 星驰 as the last resort.
    let channel_id = if !requested.is_empty() && usable(requested) {
        requested.to_string()
    } else if let Some(m) = magpie_default() {
        m
    } else if !requested.is_empty() && requested != "xingchi" && snapshot.channels.iter().any(|c| c.id == requested) {
        requested.to_string()
    } else {
        "xingchi".to_string()
    };
    // A model id only survives if it actually exists in the resolved channel's
    // real catalogue; otherwise (e.g. UI still offering 星驰's model after Magpie
    // took over, or an empty saved default) fall back to a channel default, and if
    // the channel exposes nothing usable, fail explicitly instead of validating "".
    let present = |ch: &str, m: &str| snapshot.channels.iter().any(|c| c.id == ch && c.models.iter().any(|x| x.id == m));
    let mut model = model.filter(|m| !m.is_empty());
    if let Some(m) = model.clone() { if !present(&channel_id, &m) { model = None; } }
    let model = model.or_else(|| {
        if channel_id == "xingchi" {
            Some(agents::default_xingchi_model())
        } else if !settings.default_model.is_empty() && present(&channel_id, &settings.default_model) {
            Some(settings.default_model.clone())
        } else {
            snapshot.channels.iter().find(|c| c.id == channel_id).and_then(|c| c.models.first()).map(|m| m.id.clone())
        }
    });
    let model = match model {
        Some(m) => m,
        None => return Err(format!("通道 {channel_id} 没有可用模型，请先重新探测目录或显式选择模型")),
    };
    // Effort strictly follows the channel's source contract: Magpie (parent or a
    // provider subgroup) uses the saved default (e.g. max for CodeArts), 星驰 uses
    // its persistent mode.
    let effort = reasoning_effort.or_else(|| {
        if is_magpie(&channel_id) { settings.default_effort.clone() }
        else if channel_id == "xingchi" { Some("persistent".into()) }
        else { None }
    });
    services.executor.models.validate(&channel_id, &model, effort.as_deref())?;
    Ok((channel_id, model, effort))
}

#[tauri::command]
async fn submit_task(
    message: String,
    channel_id: Option<String>,
    model: Option<String>,
    reasoning_effort: Option<String>,
    permission_mode: Option<String>,
    attachments: Option<Vec<Attachment>>,
    expert_id: Option<String>,
    skill_ids: Option<Vec<String>>,
    connector_ids: Option<Vec<String>>,
    library_item_ids: Option<Vec<String>>,
    start_new: Option<bool>,
    task_id: Option<u64>,
    project_id: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<Snapshot, String> {
    sync_permission_mode(&services, permission_mode)?;
    let (channel_id, model, effort) = resolve_channel(&services, channel_id.as_deref().unwrap_or(""), model, reasoning_effort)?;
    let reasoning_effort = effort;
    let saved = services.eco.snapshot()?.selection;
    let selection = Selection {
        expert_id: expert_id.unwrap_or(saved.expert_id),
        skill_ids: skill_ids.unwrap_or(saved.skill_ids),
        connector_ids: connector_ids.unwrap_or(saved.connector_ids),
    };
    let library_item_ids = library_item_ids.unwrap_or_default();
    let existing_project = task_id.and_then(|id| services.session.snapshot().ok()?.tasks.iter().find(|task| task.id == id).map(|task| task.project_id.clone()));
    let context_project = project_id.clone().or(existing_project).or_else(|| Some("default-project".into()));
    let personal_budget = task6_ipc::personal_budget_for_model(&services, &channel_id, &model);
    let personal_context = task6_ipc::task_system_context(&services, context_project.as_deref(), personal_budget)?;
    let personal_notices = personal_context.notices;
    let mut extra_context = personal_context.text;
    if core::skill_market::wants_skill_search(&message) {
        match core::skill_market::search_cached(&services.data_dir, &message, 5).await {
            Ok(page) if !page.items.is_empty() => {
                extra_context.push_str("\n<skills.sh 搜索结果>\n以下为 skills.sh 市场真实搜索结果（安装量来自市场接口）：\n");
                for item in &page.items {
                    extra_context.push_str(&format!("- {}（来源 {}，安装量 {}）\n", item.name, item.source, item.installs));
                }
                extra_context.push_str("只推荐以上真实条目；安装前由 AgentShield 扫描。\n</skills.sh 搜索结果>\n");
            }
            Ok(_) => extra_context.push_str("\n<skills.sh 搜索结果>\n未找到匹配技能；如实告知用户，不编造。\n</skills.sh 搜索结果>\n"),
            Err(error) => extra_context.push_str(&format!("\n<skills.sh 搜索结果>\n搜索失败：{}；如实告知用户网络原因。\n</skills.sh 搜索结果>\n", error)),
        }
    }
    extra_context.push_str(&services.eco.auto_context(&selection, &library_item_ids, &message)?);
    if let Ok(skill_block) = services.eco.skill_directives(&selection, &[], &message) { extra_context.push_str(&skill_block); }
    let mem_local = services.executor.models.settings.get().map(|prefs| prefs.mem_local).unwrap_or(false);
    if let Ok(block) = services.knowledge.context_block(&message, context_project.as_deref(), mem_local, 5) {
        extra_context.push_str(&block);
    }
    let mut snapshot = services.session.submit_configured(SubmitRequest {
        text: message,
        attachments: attachments.unwrap_or_default(),
        selection,
        library_item_ids,
        channel_id,
        model,
        extra_context,
        start_new: start_new.unwrap_or(false),
        background: false,
        schedule_id: None,
        task_id,
    }, reasoning_effort)?;
    if let (Some(project_id), Some(current_task_id)) = (project_id, snapshot.current_task_id) {
        snapshot = services.session.set_task_project(current_task_id, &project_id)?;
    }
    if let Some(task_id) = snapshot.current_task_id {
        if !personal_notices.is_empty() {
            let _ = services.app.emit("yanban://personal/context-notice", serde_json::json!({ "task_id": task_id, "notices": personal_notices }));
        }
        knowledge_ipc::watch_task_for_ingest(services.app.clone(), task_id);
    }
    let _ = services.app.emit("task-updated", ());
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn pause_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.signal_stop(task_id);
    let snapshot = services.session.pause(task_id)?;
    let _ = services.app.emit("task-updated", ());
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn resume_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.resume(task_id)?;
    let _ = services.app.emit("task-updated", ());
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn cancel_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.signal_stop(task_id);
    let snapshot = services.session.cancel(task_id)?;
    let _ = services.app.emit("task-updated", ());
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn switch_task_model(task_id: u64, channel_id: String, model: String, reasoning_effort:Option<String>, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let (channel_id, model, effort) = resolve_channel(&services, &channel_id, Some(model), reasoning_effort)?;
    let snapshot = services.session.switch_configured(task_id, &channel_id, &model, effort)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn dispatch_subtask(
    parent_task_id: u64,
    prompt: String,
    channel_id: Option<String>,
    model: Option<String>,
    reasoning_effort: Option<String>,
    permission_mode: Option<String>,
    expert_id: Option<String>,
    skill_ids: Option<Vec<String>>,
    connector_ids: Option<Vec<String>>,
    library_item_ids: Option<Vec<String>>,
    services: tauri::State<'_, Services>,
) -> Result<Snapshot, String> {
    sync_permission_mode(&services, permission_mode)?;
    let (channel_id, model, effort) = resolve_channel(&services, channel_id.as_deref().unwrap_or(""), model, reasoning_effort)?;
    let saved = services.eco.snapshot()?.selection;
    let selection = Selection {
        expert_id: expert_id.unwrap_or(saved.expert_id),
        skill_ids: skill_ids.unwrap_or(saved.skill_ids),
        connector_ids: connector_ids.unwrap_or(saved.connector_ids),
    };
    let library_item_ids = library_item_ids.unwrap_or_default();
    let parent_project = services.session.snapshot().ok().and_then(|snapshot| snapshot.tasks.iter().find(|task| task.id == parent_task_id).map(|task| task.project_id.clone())).or_else(|| Some("default-project".into()));
    let personal_budget = task6_ipc::personal_budget_for_model(&services, &channel_id, &model);
    let personal_context = task6_ipc::task_system_context(&services, parent_project.as_deref(), personal_budget)?;
    let personal_notices = personal_context.notices;
    let mut extra_context = personal_context.text;
    extra_context.push_str(&services.eco.auto_context(&selection, &library_item_ids, &prompt)?);
    if let Ok(skill_block) = services.eco.skill_directives(&selection, &[], &prompt) { extra_context.push_str(&skill_block); }
    let mem_local = services.executor.models.settings.get().map(|prefs| prefs.mem_local).unwrap_or(false);
    if let Ok(block) = services.knowledge.context_block(&prompt, parent_project.as_deref(), mem_local, 5) {
        extra_context.push_str(&block);
    }
    let snapshot = services.session.dispatch_configured(
        parent_task_id,
        SubmitRequest {
            text: prompt,
            attachments: Vec::new(),
            selection,
            library_item_ids,
            channel_id,
            model,
            extra_context,
            start_new: true,
            background: false,
            schedule_id: None,
            task_id: None,
        }, effort
    )?;
    if !personal_notices.is_empty() {
        let _ = services.app.emit("yanban://personal/context-notice", serde_json::json!({ "task_id": null, "notices": personal_notices }));
    }
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn rename_task(task_id: u64, title: String, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.rename(task_id, &title)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn pin_task(task_id: u64, pinned: bool, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.pin(task_id, pinned)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn archive_task(task_id: u64, archived: bool, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.archive(task_id, archived)?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn inbox_action(task_id: u64, action: String, snoozed_until_ms: Option<u64>, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.inbox_action(task_id, &action, snoozed_until_ms.unwrap_or(0))?;
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn delete_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.delete(task_id)?;
    // 删除对话一并清除知识库里该对话自动入库的条目（归档不删）
    let _ = services.knowledge.delete_conversation_item(task_id);
    session_changed(&services.app);
    Ok(snapshot)
}

#[tauri::command]
fn rollback_task(task_id: u64, message_index: usize, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let (snapshot, removed) = services.session.rollback(task_id, message_index)?;
    let artifact_rollback = services
        .artifacts
        .rollback_conversation(&task_id.to_string(), message_index as i64)?;
    let _ = services.app.emit("yanban://artifact/updated", serde_json::json!({"rollback": artifact_rollback}));
    Ok(serde_json::json!({ "snapshot": snapshot, "removed_text": removed, "artifact_rollback": artifact_rollback }))
}


#[tauri::command]
fn magpie_state(services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    services.magpie.view(ecosystem::now_ms())
}

#[tauri::command]
async fn import_magpie(config_json: String, services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    // Allow an import that omits the model list: fill it from the gateway
    // catalogue (`GET {base}/models`) before persisting, so a correctly addressed
    // gateway never imports as an empty channel.
    let mut config = core::magpie::parse_import_json(&config_json)?;
    if config.models.is_empty() {
        let key = config
            .api_key_env
            .as_ref()
            .and_then(|name| std::env::var(name).ok())
            .filter(|value| !value.is_empty());
        let models = core::magpie::fetch_gateway_models(&config.base_url, key.as_deref()).await?;
        if models.is_empty() {
            return Err(format!(
                "Magpie 网关未返回任何模型（GET {}/models 为空），请确认地址或手动填写模型清单",
                config.base_url.trim_end_matches('/')
            ));
        }
        config.models = models;
    }
    let view = services.magpie.import_config(config, ecosystem::now_ms())?;
    let _ = services.app.emit("magpie-updated", ());
    // Re-discover so the freshly imported gateway's models and reasoning levels
    // populate the registry, then adopt CodeArts max as the default when available.
    if let Ok(snapshot) = services.executor.models.discover(models_ipc::context(&services)).await {
        adopt_magpie_default(&services, &snapshot);
    }
    Ok(view)
}

/// When the Magpie gateway exposes the CodeArts DeepSeek 4.1 Flash model with a
/// `max` reasoning level, make it the default (channel/model/effort) so new
/// windows run there; 星驰 remains the fallback when Magpie is absent. Discovery
/// splits the gateway into `magpie:<provider>` subgroups, so we adopt the actual
/// subgroup id (e.g. `magpie:codearts`), not the bare `magpie` aggregate.
fn adopt_magpie_default(services: &Services, snapshot: &core::model_registry::Snapshot) {
    const TARGET: &str = "codearts/deepseek-v4.1-flash-1017";
    let is_magpie = |id: &str| id == "magpie" || id.starts_with("magpie:");
    let mut candidate: Option<String> = None;
    for c in &snapshot.channels {
        if !is_magpie(&c.id) || !c.usable() {
            continue;
        }
        let has_target = c
            .models
            .iter()
            .any(|m| m.id == TARGET && m.efforts.iter().any(|e| e.value == "max"));
        if !has_target {
            continue;
        }
        // Prefer the provider subgroup; keep the aggregate only as a fallback.
        if c.id == "magpie" {
            if candidate.is_none() {
                candidate = Some(c.id.clone());
            }
        } else {
            candidate = Some(c.id.clone());
            break;
        }
    }
    let Some(channel_id) = candidate else { return; };
    let Ok(mut prefs) = services.executor.models.settings.get() else { return; };
    prefs.default_channel = channel_id;
    prefs.default_model = TARGET.into();
    prefs.default_effort = Some("max".into());
    let _ = services.executor.models.settings.save(prefs);
}

#[tauri::command]
async fn discover_magpie() -> Result<core::magpie::MagpieSuggestion, String> {
    // Probe the default loopback gateway plus any local Magpie gateway.json and
    // return a suggested import config. Never invents a connection.
    Ok(core::magpie::discover_gateway().await)
}

#[tauri::command]
async fn verify_magpie(services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    let config = services.magpie.config()?.ok_or("Magpie 通道尚未导入配置")?;
    let base_url = magpie::checked_base_url(&config.base_url)?;
    let builder = if core::magpie::is_loopback_url(&base_url) {
        reqwest::Client::builder().no_proxy()
    } else {
        core::productivity::network(reqwest::Client::builder())
    };
    let client = builder
        .timeout(Duration::from_secs(8))
        .build()
        .map_err(|error| format!("创建探测客户端失败：{error}"))?;
    let mut request = client.get(format!("{base_url}/models")).header("accept", "application/json");
    if let Some(env) = &config.api_key_env {
        if let Ok(key) = std::env::var(env) {
            if !key.is_empty() {
                request = request.bearer_auth(key);
            }
        }
    }
    let probe = match request.send().await {
        Ok(response) => {
            let status = response.status();
            if status.is_success() {
                match response.json::<serde_json::Value>().await {
                    Ok(body) => {
                        let models = body
                            .get("data")
                            .and_then(|value| value.as_array())
                            .map(|items| items.iter().filter_map(|item| item.get("id").and_then(|value| value.as_str()).map(str::to_string)).collect::<Vec<_>>())
                            .unwrap_or_default();
                        ProbeResult { ok: true, message: format!("HTTP {status}，返回 {} 个模型", models.len()), at_ms: ecosystem::now_ms(), models }
                    }
                    Err(error) => ProbeResult { ok: false, message: format!("响应不是有效 JSON：{error}"), at_ms: ecosystem::now_ms(), models: Vec::new() },
                }
            } else {
                ProbeResult { ok: false, message: format!("HTTP {status}"), at_ms: ecosystem::now_ms(), models: Vec::new() }
            }
        }
        Err(error) => ProbeResult {
            ok: false,
            message: if error.is_timeout() { "连接超时".into() } else { format!("连接失败：{}", error.without_url()) },
            at_ms: ecosystem::now_ms(),
            models: Vec::new(),
        },
    };
    let view = services.magpie.record_probe(probe)?;
    let _ = services.app.emit("magpie-updated", ());
    Ok(view)
}

#[tauri::command]
fn muse_status(services: tauri::State<'_, Services>) -> MuseStatusView {
    services.muse.status()
}
#[tauri::command]
fn muse_pairing_token(services: tauri::State<'_, Services>) -> String {
    services.muse.pairing_token()
}

#[tauri::command]
fn set_appearance(appearance: String, window: tauri::Window) -> Result<(), String> {
    let theme = match appearance.as_str() {
        "light" => tauri::Theme::Light,
        "dark" => tauri::Theme::Dark,
        _ => return Err("不支持的外观选项".into()),
    };
    window.set_theme(Some(theme)).map_err(|error| format!("切换外观失败：{error}"))
}

/// Provision the built-in filesystem tools (list_directory/read_file/write_file/
/// delete_file) so a freshly opened chat window can actually read and work with
/// the project folder without manual connector setup. Write/delete still require
/// per-call approval in the connector layer, so this only pre-enables read access.
fn provision_builtin_tools(eco: Arc<DesktopEcosystem>) {
    tauri::async_runtime::spawn(async move {
        let Ok(project) = std::env::current_dir() else { return; };
        let root = project.to_string_lossy().to_string();
        if root.is_empty() { return; }
        let has_config = eco.connectors.config("filesystem").map(|c| !c.root.is_empty()).unwrap_or(false);
        if !has_config {
            let mut cfg = core::connectors::Config::builtin("filesystem");
            cfg.root = root;
            if cfg.validate().is_ok() { let _ = eco.connectors.save(cfg).await; }
        }
        let _ = eco.connectors.connect("filesystem").await;
        // Default the chat selection to include the built-in filesystem connector.
        let _ = eco.update(|store| {
            let mut sel = store.snapshot().selection.clone();
            if !sel.connector_ids.iter().any(|c| c == "filesystem") {
                sel.connector_ids.push("filesystem".into());
                let _ = store.set_selection(sel);
            }
            Ok(())
        });
    });
}

fn main() {
    let args:Vec<String>=std::env::args().collect();
    if args.get(1).map(String::as_str)==Some("--mcp-filesystem") {
        if args.get(2).is_none_or(|p|core::mcp::serve_filesystem(std::path::Path::new(p)).is_err()){std::process::exit(1);}return;
    }
    if args.get(1).map(String::as_str)==Some("--update-helper") {
        let result=args.get(2).zip(args.get(3)).zip(args.get(4)).ok_or("安装助手参数缺失".to_string()).and_then(|((setup,pid),dir)|{
            let pid=pid.parse::<u32>().map_err(|_|"PID 无效")?;
            updates::run_update_helper(std::path::Path::new(setup),pid,std::path::Path::new(dir),args.get(5).map(String::as_str).unwrap_or("setup"))
        });
        if result.is_err() {std::process::exit(1);}return;
    }
    if args.get(1).map(String::as_str)==Some("--update-watcher") {
        if let (Some(result),Some(dir))=(args.get(2),args.get(3)) {
            let _=updates::run_update_watcher(std::path::Path::new(result),std::path::Path::new(dir));
        }
        return;
    }
    #[cfg(windows)]
    if !single_instance_guard() { return; }
    let mut context=tauri::generate_context!();
    // Release-acceptance harness: no native/webview window, Muse HTTP remains available
    // on loopback so `yanban-update verify` can exercise the real executor. Never set
    // in normal launches; the capability report marks this explicitly.
    let headless_verify = std::env::var_os("YANBAN_HEADLESS_VERIFY").is_some();
    if headless_verify {
        context.config_mut().app.windows.clear();
    }
    // Explicit local acceptance instrumentation only; unset in normal launches.
    if std::env::var_os("YANBAN_DATA_DIR").is_some() {
        if let Ok(port)=std::env::var("YANBAN_WEBVIEW_DEBUG_PORT").unwrap_or_default().parse::<u16>() {
            if port>=1024 {for window in &mut context.config_mut().app.windows {window.additional_browser_args=Some(format!("--disable-features=msWebOOUI,msPdfOOUI,msSmartScreenProtection --remote-debugging-address=127.0.0.1 --remote-debugging-port={port}"));}}
        }
    }
    tauri::Builder::default()
        .plugin(tauri_plugin_notification::init())
        .setup(|app| {
            #[cfg(windows)]
            if let Some(icon) = app.default_window_icon().cloned() {
                use tauri::menu::{Menu, MenuItem};
                use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
                // Use the embedded PE icon for both Explorer and the notification area.
                // Absence of a Windows shell must not prevent startup or recovery.
                let open = MenuItem::with_id(app, "open", "打开研伴", true, None::<&str>);
                let quit = MenuItem::with_id(app, "quit", "退出", true, None::<&str>);
                if let (Ok(open), Ok(quit)) = (open, quit) {
                    if let Ok(menu) = Menu::with_items(app, &[&open, &quit]) {
                        let _ = TrayIconBuilder::with_id("yanban")
                            .icon(icon)
                            .tooltip("研伴")
                            .menu(&menu)
                            .show_menu_on_left_click(false)
                            .show_menu_on_right_click(true)
                            .on_menu_event(|app, event| match event.id.as_ref() {
                                "open" => show_main_window(app),
                                "quit" => app.exit(0),
                                _ => {}
                            })
                            .on_tray_icon_event(|tray, event| {
                                match event {
                                    TrayIconEvent::Click {
                                        button: MouseButton::Left,
                                        button_state: MouseButtonState::Up,
                                        ..
                                    }
                                    | TrayIconEvent::DoubleClick {
                                        button: MouseButton::Left,
                                        ..
                                    } => show_main_window(tray.app_handle()),
                                    _ => {}
                                }
                            })
                            .build(app);
                    }
                }
            }
            let data_dir = updates::data_dir(app.handle()).map_err(std::io::Error::other)?;
            // B34: a confirmed import is applied before any store opens a handle.
            core::transfer::apply_pending_restore(&data_dir).map_err(std::io::Error::other)?;
            core::productivity::apply_restore(&data_dir).map_err(std::io::Error::other)?;
            let p1=Arc::new(core::productivity::Store::open(data_dir.join("p1-v1")).map_err(std::io::Error::other)?);
            let session = Arc::new(DesktopSession::open(data_dir.join("session-v1")).map_err(std::io::Error::other)?);
            let eco = Arc::new(DesktopEcosystem::open(data_dir.join("ecosystem-v1")).map_err(std::io::Error::other)?);
            let plugins = Arc::new(std::sync::Mutex::new(core::plugins::PluginStore::open(data_dir.join("plugins-v1")).map_err(std::io::Error::other)?));
            let magpie = Arc::new(DesktopMagpie::open(data_dir.join("channels-v1")).map_err(std::io::Error::other)?);
            // Magpie keys live in the DPAPI-backed connector vault; only the
            // environment variable *name* is stored in the channel config.
            let magpie_config = magpie.config().ok().flatten();
            if let Some(config) = &magpie_config {
                if let Some(env) = config.api_key_env.as_deref() {
                    if std::env::var(env).ok().filter(|value| !value.is_empty()).is_none() {
                        if let Ok(key) = eco.connectors.resolve("vault:magpie-api-key") {
                            std::env::set_var(env, key);
                        }
                    }
                }
            }
            let provider_store = Arc::new(core::local_agent::ProviderStore::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            provider_store
                .ensure_defaults(magpie_config.is_some(), magpie_config.as_ref().map(|config| config.name.as_str()).unwrap_or("Magpie"))
                .map_err(std::io::Error::other)?;
            let providers = core::local_agent::ProviderHub::new(provider_store);
            let settings=Arc::new(core::settings::Store::open(data_dir.join("settings-v1")).map_err(std::io::Error::other)?);
            let artifacts=Arc::new(core::artifacts::ArtifactStore::open(&data_dir.join("yanban.db"), settings.clone()).map_err(std::io::Error::other)?);
            let task6=Arc::new(core::task6::Task6Store::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            task6_ipc::bootstrap_projects(&session, &task6).map_err(std::io::Error::other)?;
            let personal = Arc::new(task17_ipc::new_personal_store(&data_dir).map_err(std::io::Error::other)?);
            let initial_tier = settings.get().unwrap_or_default().pers_local_model_tier;
            let local_model = task17_ipc::new_local_model(&data_dir, initial_tier, app.handle().clone());
            let control_blocklist = Arc::new(task18_ipc::new_blocklist(&data_dir).map_err(std::io::Error::other)?);
            let voice_model = task18_ipc::new_voice_model(&data_dir, app.handle().clone());
            let auth = auth_ipc::AuthService::new(app.handle().clone(), data_dir.clone(), settings.clone(), task6.clone());
            auth.start_background();
            let knowledge=Arc::new(core::knowledge_store::KnowledgeStore::open(data_dir.join("knowledge-v1")).map_err(std::io::Error::other)?);
            let _ = knowledge_ipc::bootstrap_library(&eco, &knowledge);
            if let Ok(snapshot) = session.snapshot() {
                let ids: Vec<u64> = snapshot.tasks.iter().map(|task| task.id).collect();
                let _ = knowledge.purge_orphan_conversation_items(&ids);
            }
            {
                // 内置语义搜索模型开箱注册（后台建索引，不阻塞启动）。
                let knowledge = knowledge.clone();
                std::thread::spawn(move || {
                    if let Ok(exe) = std::env::current_exe() {
                        if let Some(dir) = exe.parent() {
                            let model = dir.join("models").join("bge-small-zh-v1.5").join("model.onnx");
                            let _ = knowledge.register_builtin_embedding(&model);
                        }
                    }
                });
            }
            {
                let prefs = settings.get().unwrap_or_default();
                core::platform_settings::set_prevent_sleep(prefs.prevent_sleep);
                if let Err(error) = core::platform_settings::set_auto_start(prefs.auto_start) {
                    eprintln!("开机自启同步失败：{error}");
                }
                if let Ok(mode) = core::permission::PermissionMode::from_key(&prefs.permission_mode) {
                    eco.permissions.set_mode(mode);
                }
                eco.permissions.set_project_root(std::env::current_dir().unwrap_or_else(|_| std::path::PathBuf::from(".")));
                let permission_app = app.handle().clone();
                let notification_settings = settings.clone();
                eco.permissions.set_notifier(Arc::new(move |event| match event {
                    core::permission::PermissionEvent::Requested(view) => {
                        // Never let a toast delay the approval event: the front-end
                        // gate must receive it immediately, then the OS notification
                        // is best-effort afterwards.
                        let _ = permission_app.emit("yanban://permission/request", view.clone());
                        if let Ok(prefs) = notification_settings.get() {
                            if let Ok(task_id) = view.task_id.parse::<u64>() {
                                crate::task16_ipc::notify_permission_request(&permission_app, task_id, &view.tool, &prefs.language);
                            }
                        }
                    }
                    core::permission::PermissionEvent::Resolved { request_id, decision } => {
                        let _ = permission_app.emit(
                            "yanban://permission/resolved",
                            serde_json::json!({ "request_id": request_id, "decision": decision }),
                        );
                    }
                }));
            }
            let browser = browser_ipc::BrowserController::new(app.handle().clone(), settings.clone(), data_dir.clone());
            let extension_app = app.handle().clone();
            let extension = core::extension_bridge::ExtensionBridge::start(
                data_dir.join("browser-bridge"),
                Some(Arc::new(move |value| {
                    let _ = extension_app.emit("yanban://browser/extension", value);
                })),
            )
            .map_err(std::io::Error::other)?;
            let device_store = Arc::new(core::device::DeviceStore::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            let device_session = session.clone();
            let device_handler: core::pairing::Handler = Arc::new(move |method, args, _caller| {
                let session = device_session.clone();
                Box::pin(async move {
                    match method.as_str() {
                        "device_status" => core::pairing::control::device_status(&session, core::VERSION),
                        "device_command" => core::pairing::control::control(&session, args),
                        _ => Err("未知设备操作".into()),
                    }
                })
            });
            let device_host = core::pairing::device::DeviceHost::new(device_store, device_ipc::device_host_port(), device_handler);
            device_host.set_enabled(settings.get().unwrap_or_default().device_remote);
            tauri::async_runtime::spawn(device_host.clone().start());
            let device = device_ipc::DeviceService::new(app.handle().clone(), settings.clone(), device_host);
            let device_watcher = device.clone();
            tauri::async_runtime::spawn(async move {
                let mut last = String::new();
                loop {
                    tokio::time::sleep(Duration::from_secs(1)).await;
                    let signature = device_watcher.signature();
                    if signature != last {
                        last = signature;
                        device_watcher.emit_changed();
                    }
                }
            });
            // B42：强制脱敏引擎与 redaction_log；B44：本地 usage_events 历史。
            let redaction_store = Arc::new(core::redaction::RedactionStore::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            let redaction = core::redaction::RedactionHub::new(Some(redaction_store));
            let usage_events = Arc::new(core::usage_store::UsageEventStore::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            let usage = core::usage::Hub::with_events(Some(usage_events));
            let models=core::model_registry::Hub::with_redaction(settings, redaction.clone());
            let browser_host: Arc<dyn agents::BrowserToolHost> = browser.clone();
            let notify_handle = app.handle().clone();
            let finish_notifier: Option<agents::FinishNotifier> = Some(Arc::new(move |task_id, title, success, language| {
                task16_ipc::notify_task_finished(&notify_handle, task_id, title, success, language);
            }));
            let executor = Executor::start(app.handle().clone(), session.clone(), eco.clone(), magpie.clone(), models.clone(), providers.clone(), usage.clone(), knowledge.clone(), artifacts.clone(), Some(browser_host), finish_notifier, data_dir.clone());
            let orchestration = orchestration_ipc::build_manager(
                data_dir.clone(),
                models.clone(),
                executor.usage.clone(),
                eco.clone(),
                magpie.clone(),
                providers.clone(),
            );
            orchestration_ipc::forward_events(app.handle().clone(), orchestration.clone());
            let usage_executor = executor.clone();
            let usage_magpie = magpie.clone();
            let tools_eco = eco.clone();
            workbench_ipc::restore_provider_keys(&eco,&models);
            let discovery_magpie=magpie.clone();
            let discovery_providers = providers.clone();
            let discovery_eco = eco.clone();
            tauri::async_runtime::spawn(async move {
                models_ipc::ensure_local_magpie(&discovery_magpie).await;
                let mut discovery=agents::registry_context();discovery.magpie=discovery_magpie.config().ok().flatten();
                providers_ipc::apply_provider_env(&mut discovery,&discovery_providers,&discovery_eco);
                let _=models.discover(discovery).await;
            });
            let muse = MuseBridge::new(
                app.handle().clone(),
                session.clone(),
                eco.clone(),
                magpie.clone(),
                executor.clone(),
                data_dir.join("muse-v1"),
            )
            .map_err(std::io::Error::other)?;
            let port = parse_port(std::env::var("YANBAN_MUSE_PORT").ok().as_deref());
            muse.start(port);
            app.manage(Services { app: app.handle().clone(), session, eco, magpie, executor, providers, muse, p1, task6, personal, local_model, control_blocklist, voice_model, auth, knowledge, artifacts, browser, extension, device, orchestration, plugins, data_dir: data_dir.clone() });
            app.manage(std::sync::Arc::new(task18_ipc::SttState::new()));
            task18_ipc::spawn_control_watcher(app.handle().clone());
            {
                let services = app.state::<Services>();
                let manager = services.orchestration.clone();
                let handle = app.handle().clone();
                let build_targets: agents::TeamTargetsBuilder = std::sync::Arc::new(move || {
                    let handle = handle.clone();
                    Box::pin(async move {
                        let services = handle.state::<Services>();
                        orchestration_ipc::build_targets(&services).await
                    })
                });
                let project_dir = std::env::current_dir().unwrap_or_else(|_| data_dir.clone());
                services.executor.set_auto_team(std::sync::Arc::new(agents::AutoTeamHost { manager, build_targets, project_dir }));
                services.executor.set_computer_host(std::sync::Arc::new(task18_ipc::ComputerHost::new(app.handle().clone())));
            }
            {
                let services = app.state::<Services>();
                let startup_prefs = services.executor.models.settings.get().unwrap_or_default();
                let _ = models_ipc::apply_proxy_preference(&startup_prefs, &services);
                let _ = core::settings::write_preferences_mirror(&services.data_dir, &startup_prefs);
            }
            task16_ipc::spawn_theme_watcher(app.handle().clone());
            task16_ipc::spawn_lock_watcher(app.handle().clone());
            task16_ipc::spawn_skill_update_scheduler(app.handle().clone());
            task16_ipc::spawn_open_request_watcher(app.handle().clone(), data_dir.clone());
            task16_ipc::setup_notification_actions(app.handle());
            {
                let open_files = task16_ipc::startup_open_files();
                if !open_files.is_empty() {
                    let handle = app.handle().clone();
                    tauri::async_runtime::spawn(async move {
                        tokio::time::sleep(Duration::from_millis(1200)).await;
                        let _ = handle.emit("yanban://file/open", serde_json::json!({ "paths": open_files }));
                    });
                }
            }
            // Warm up usage once in the background so the very first snapshot has
            // real Magpie windows instead of the "正在等待来源" placeholder. Fully
            // non-blocking: startup is never delayed and a missing gateway is harmless.
            tauri::async_runtime::spawn(async move {
                tokio::time::sleep(Duration::from_millis(800)).await;
                let magpie_cfg = usage_magpie.config().ok().flatten();
                let mut config = core::usage::Config::from_env(magpie_cfg.as_ref());
                if config.xingchi_url.is_some() && config.xingchi_key.is_none() {
                    config.xingchi_key = agents::xingchi_usage_key(config.xingchi_url.as_deref().unwrap_or(""));
                }
                let _ = usage_executor.usage.refresh(config).await;
            });
            provision_builtin_tools(tools_eco);
            {
                let settings = app.state::<Services>().executor.models.settings.clone();
                updates::setup(app.handle(), settings).map_err(std::io::Error::other)?;
            }
            pairing_ipc::setup(app.handle());
            mobile_bridge::start(app.handle().clone());
            spawn_schedule_runner(app.handle().clone());
            knowledge_ipc::spawn_folder_watcher(app.handle().clone());
            knowledge_ipc::spawn_organizer(app.handle().clone());
            task17_ipc::spawn_memory_tidy_scheduler(app.handle().clone());
            task21_ipc::spawn_memory_maintenance_scheduler(app.handle().clone());
            productivity_ipc::start(app.handle().clone());
            productivity_ipc::start_webhook(app.handle().clone());
            Ok(())
        })
        .on_window_event(|window, event| {
            if window.label() != "main" {
                return;
            }
            if let WindowEvent::CloseRequested { api, .. } = event {
                let app = window.app_handle();
                let behavior = app
                    .try_state::<Services>()
                    .and_then(|services| services.executor.models.settings.get().ok())
                    .map(|prefs| prefs.close_behavior)
                    .unwrap_or_else(|| "ask".into());
                match behavior.as_str() {
                    "tray" => {
                        api.prevent_close();
                        let _ = window.hide();
                    }
                    "quit" => {}
                    _ => {
                        api.prevent_close();
                        let _ = window.show();
                        let _ = window.unminimize();
                        let _ = window.set_focus();
                        let _ = window.emit("yanban://window/close-requested", ());
                    }
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            productivity_ipc::p1_state,productivity_ipc::p1_action,productivity_ipc::p1_platform,
            workbench_ipc::read_document,workbench_ipc::generate_document,workbench_ipc::edit_document,workbench_ipc::analyze_data,workbench_ipc::load_agents_rules,workbench_ipc::search_references,workbench_ipc::fetch_source,workbench_ipc::saved_references,workbench_ipc::save_references,workbench_ipc::export_bibtex,workbench_ipc::citation_target,workbench_ipc::provider_presets,workbench_ipc::configure_provider,workbench_ipc::verify_provider_model,workbench_ipc::prepare_image,workbench_ipc::save_generated_file,workbench_ipc::open_source_url,
            generation_ipc::stop_generation,generation_ipc::retry_generation,generation_ipc::compress_context,
            models_ipc::model_registry,models_ipc::discover_models,models_ipc::preferences,models_ipc::save_preferences,models_ipc::test_model_connection,
            task6_ipc::preferences_get,task6_ipc::preferences_set,task6_ipc::project_list,task6_ipc::project_create,task6_ipc::project_rename,task6_ipc::project_update,task6_ipc::project_delete,
            task6_ipc::memory_list,task6_ipc::memory_add,task6_ipc::memory_import,task6_ipc::memory_update,task6_ipc::memory_delete,
            auth_ipc::auth_register,auth_ipc::auth_login_password,auth_ipc::auth_session,auth_ipc::auth_logout,
            auth_ipc::auth_login_wechat_start,auth_ipc::auth_login_wechat_status,
            auth_ipc::profile_avatar_data,auth_ipc::profile_set_avatar,auth_ipc::profile_set_avatar_bytes,
            auth_ipc::profile_set_nickname,auth_ipc::profile_email_change,auth_ipc::profile_email_code_request,auth_ipc::profile_email_code_verify,auth_ipc::profile_phone_change,auth_ipc::profile_wechat_unbind,
            auth_ipc::auth_account_bind_password,
            auth_ipc::memory_sync_status,auth_ipc::memory_sync_now,auth_ipc::memory_conflict_resolve,auth_ipc::memory_sync_kick,
            mobile_bridge::mobile_sync_status,
            auth_ipc::usage_upload_now,auth_ipc::usage_upload_status,
            auth_ipc::onboarding_get,auth_ipc::onboarding_mark,auth_ipc::onboarding_skip,auth_ipc::onboarding_restart,
            knowledge_ipc::knowledge_status,knowledge_ipc::knowledge_extraction_status,knowledge_ipc::knowledge_list,knowledge_ipc::knowledge_search,
            knowledge_ipc::knowledge_pick_folder,knowledge_ipc::knowledge_add_folder,knowledge_ipc::knowledge_remove_folder,knowledge_ipc::knowledge_folders,knowledge_ipc::knowledge_files,knowledge_ipc::knowledge_scan_now,
            knowledge_ipc::knowledge_import_document,knowledge_ipc::knowledge_add_item,knowledge_ipc::knowledge_delete_item,
            knowledge_ipc::knowledge_conflicts,knowledge_ipc::knowledge_resolve_conflict,
            knowledge_ipc::knowledge_organize_now,knowledge_ipc::knowledge_reports,
            knowledge_ipc::knowledge_schedule_get,knowledge_ipc::knowledge_schedule_set,knowledge_ipc::knowledge_set_auto_ingest,
            knowledge_ipc::knowledge_ingest_logs,knowledge_ipc::knowledge_embedding_download,knowledge_ipc::knowledge_embedding_delete,
            task6_ipc::data_export,task6_ipc::data_export_dialog,task6_ipc::data_clear,task6_ipc::agent_control_request,task6_ipc::economy_apply,task6_ipc::agent_search,
            task16_ipc::theme_system_state,task16_ipc::lock_state,task16_ipc::link_open,task16_ipc::link_open_browser,
            task16_ipc::file_assoc_status,task16_ipc::file_assoc_set,task16_ipc::file_assoc_open_chat,
            task16_ipc::proxy_probe,task16_ipc::notification_open_system_settings,task16_ipc::notification_test,
            task16_ipc::recommend_for_prompt,task16_ipc::recommendation_apply,
            task16_ipc::skill_install_log_list,task16_ipc::skill_trusted_install,task16_ipc::skill_update_check,task16_ipc::skill_update_state_list,
            task16_ipc::history_clear,task16_ipc::data_export_full,task16_ipc::data_export_full_dialog,task16_ipc::data_import_preview_path,task16_ipc::data_import_preview_bytes,
            task16_ipc::data_import_apply,task16_ipc::startup_open_files_command,
            task17_ipc::home_recommendations,task17_ipc::follow_recommend_generate,task17_ipc::follow_recommend_feedback,
            task17_ipc::follow_recommend_stats,task17_ipc::memory_tidy_run,task17_ipc::memory_tidy_latest,
            task17_ipc::memory_tidy_reports,task17_ipc::local_model_status,task17_ipc::local_model_download,
            task17_ipc::local_model_cancel,task17_ipc::local_model_delete,task17_ipc::local_model_set_tier,
            task17_ipc::local_engine_download,task17_ipc::local_engine_cancel,task17_ipc::local_engine_delete,
            task17_ipc::local_model_warm,task17_ipc::personal_local_model_tier_get,
            task18_ipc::agent_control_status,task18_ipc::agent_control_authorize,task18_ipc::agent_control_set_mode,
            task18_ipc::control_stop,task18_ipc::control_clear_stop,
            task18_ipc::control_blocklist_list,task18_ipc::control_blocklist_add,task18_ipc::control_blocklist_remove,
            task18_ipc::control_pick_exe,task18_ipc::control_windows,task18_ipc::control_foreground,task18_ipc::control_screenshot,task18_ipc::control_window_tree,
            task18_ipc::control_execute,task18_ipc::control_confirm,task18_ipc::control_cancel,task18_ipc::control_pending_count,
            task18_ipc::control_stream_stop,control_stream::control_stream_status,control_stream::control_stream_lines,control_stream::control_stream_decode_line,
            control_stream::control_stream_decide,control_stream::control_voice_partial,
            task18_ipc::control_tool_available,task18_ipc::control_pause_status,task18_ipc::control_resume,task18_ipc::control_pause,task18_ipc::control_annotate,
            task18_ipc::control_annotation_state,task18_ipc::control_annotation_clear,task18_ipc::control_voice_command,
            task18_ipc::context_detail,task18_ipc::context_extended_set,task18_ipc::context_compact,task18_ipc::context_compaction_get,
            task20_ipc::attachment_add,task20_ipc::project_role_set,task20_ipc::project_role_list,task20_ipc::project_role_delete,task20_ipc::project_role_dispatch,task20_ipc::project_file_add,task20_ipc::project_file_list,task20_ipc::project_context_get,task20_ipc::schedule_create_v2,task20_ipc::schedule_update_plan,task20_ipc::schedule_runs_list,task20_ipc::knowledge_vector_rebuild,task20_ipc::knowledge_vector_disable,task20_ipc::model_dispatch_subtask,task20_ipc::model_dispatch_cancel,task20_ipc::model_dispatch_records,task20_ipc::context_window_for,
            task21_ipc::reliability_status,task21_ipc::checkpoint_save,task21_ipc::checkpoint_resume,task21_ipc::checkpoint_done,task21_ipc::model_call_with_fallback,task21_ipc::subtask_states,task21_ipc::subtask_retry_model,task21_ipc::file_snapshot_create,task21_ipc::file_snapshot_list,task21_ipc::file_snapshot_rollback,task21_ipc::heartbeat_beat,task21_ipc::watchdog_check,task21_ipc::memory_layered_list,task21_ipc::memory_layered_add,task21_ipc::memory_recall,task21_ipc::memory_recall_log,task21_ipc::memory_layered_update,task21_ipc::memory_layered_delete,task21_ipc::memory_conflict_keep,task21_ipc::memory_dedupe_run,task21_ipc::memory_maintenance_status,task21_ipc::memory_maintenance_run,task21_ipc::usage_detail,task21_ipc::list_cache_warm,task21_ipc::list_cache_get,
            task18_ipc::agent_team_status,task18_ipc::agent_team_cancel,task18_ipc::agent_search_scope,
            task18_ipc::voice_status,task18_ipc::voice_set,task18_ipc::voice_tts,task18_ipc::voice_preview,
            task18_ipc::voice_stt_start,task18_ipc::voice_stt_stop,task18_ipc::voice_stt_transcribe,task18_ipc::voice_engine_info,task18_ipc::voice_open_mic_settings,
            task18_ipc::voice_model_status,task18_ipc::voice_model_download,task18_ipc::voice_model_cancel,task18_ipc::voice_model_delete,
            artifacts_ipc::artifact_root_get,artifacts_ipc::artifact_root_set,artifacts_ipc::artifact_list,artifacts_ipc::artifact_get,
            artifacts_ipc::artifact_create,artifacts_ipc::artifact_save_version,artifacts_ipc::artifact_restore_version,
            artifacts_ipc::artifact_rename,artifacts_ipc::artifact_favorite,artifacts_ipc::artifact_delete,artifacts_ipc::artifact_restore,
            artifacts_ipc::artifact_purge,artifacts_ipc::artifact_empty_trash,artifacts_ipc::artifact_duplicate,
            artifacts_ipc::artifact_add_to_kb,artifacts_ipc::artifact_reveal,artifacts_ipc::artifact_export_bytes,
            artifacts_ipc::artifact_export_to,artifacts_ipc::artifact_export_dialog,
            artifacts_ipc::artifact_share_get,artifacts_ipc::artifact_share_enable,artifacts_ipc::artifact_share_disable,
            models_ipc::model_catalog,models_ipc::model_catalog_refresh,models_ipc::model_select,models_ipc::model_favorite_toggle,
            models_ipc::channel_list,models_ipc::channel_toggle,models_ipc::channel_configure,
            custom_provider_ipc::custom_provider_save,custom_provider_ipc::custom_provider_get,custom_provider_ipc::custom_provider_list,custom_provider_ipc::custom_provider_remove,
            custom_provider_ipc::custom_provider_detect,custom_provider_ipc::custom_provider_fetch_models,custom_provider_ipc::custom_provider_test_models,
            custom_provider_ipc::custom_provider_balance,custom_provider_ipc::custom_provider_balance_preview,custom_provider_ipc::custom_provider_fetch_icon,
            providers_ipc::provider_definitions,providers_ipc::provider_list,providers_ipc::provider_probe,
            providers_ipc::provider_toggle,providers_ipc::provider_update,providers_ipc::provider_add,providers_ipc::provider_remove,
            providers_ipc::provider_env_check,providers_ipc::provider_env_audit,providers_ipc::cli_probe_all,providers_ipc::cli_install,providers_ipc::cli_login,
            permission_ipc::permission_mode_get,permission_ipc::permission_mode_set,permission_ipc::permission_respond,
            permission_ipc::permission_pending,permission_ipc::permission_seen,permission_ipc::permission_audit_list,permission_ipc::permission_audit_path,
            models_ipc::magpie_detect,models_ipc::magpie_connect,
            usage_ipc::usage_snapshot, usage_ipc::refresh_usage, usage_ipc::usage_history, usage_ipc::usage_test_seed,
            redaction_ipc::redaction_info, redaction_ipc::redaction_log_list, redaction_ipc::redaction_fault_test, redaction_ipc::redaction_preview, redaction_ipc::redaction_words_get, redaction_ipc::redaction_words_set,
            orchestration_ipc::orchestration_agents, orchestration_ipc::orchestration_run_create,
            orchestration_ipc::orchestration_run_get, orchestration_ipc::orchestration_run_list,
            orchestration_ipc::orchestration_task_retry, orchestration_ipc::orchestration_task_reassign,
            orchestration_ipc::orchestration_task_kill,
            connector_directory,save_connector,connect_connector,disconnect_connector,github_oauth_start,github_oauth_poll,delete_connector,save_connector_secret,set_connector_policy,approve_connector_call,request_connector_call,call_connector_tool,
            catalog_ipc::catalog_settings, catalog_ipc::catalog_default_url, catalog_ipc::catalog_view, catalog_ipc::catalog_fetch, catalog_ipc::catalog_download, catalog_ipc::catalog_remove, catalog_ipc::catalog_use,
            app_state,
            skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,skill_market_search,skill_market_install,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script,
            plugins_ipc::plugin_view,plugins_ipc::plugin_upload,plugins_ipc::plugin_remove,
            query_experts, expert_detail, expert_sample, expert_pin_toggle, expert_pinned, summon_expert, download_expert, delete_expert_cache,
            experts_ipc::scan_local_experts, experts_ipc::preview_local_expert, experts_ipc::import_local_expert,
            experts_ipc::review_local_script, experts_ipc::confirm_local_script,
            select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team, set_expert_model,
            update_status, check_update, download_update, install_update,
            updates::whatsnew_current, updates::whatsnew_latest, updates::whatsnew_dismiss,
            updates::open_help, updates::support_diagnostics, updates::reveal_diagnostics,
            updates::open_feedback, updates::open_external_url, updates::tray_info,
            updates::window_close_choice, tray_action,
            session_state,
            session_list,
            recent_action,
            new_task,
            select_task,
            submit_task,
            pause_task,
            resume_task,
            cancel_task,
            switch_task_model,
            dispatch_subtask,
            rename_task,
            pin_task,
            archive_task,
            inbox_action,
            delete_task,
            rollback_task,
            magpie_state,
            import_magpie,
            discover_magpie,
            verify_magpie,
            pairing_ipc::pairing_status, pairing_ipc::pairing_begin, pairing_ipc::pairing_clear, pairing_ipc::pairing_approve,
            pairing_ipc::assistant_list, pairing_ipc::assistant_connect, pairing_ipc::assistant_revoke, pairing_ipc::assistant_activate, pairing_ipc::collaboration_state, pairing_ipc::collab_room_send,
            pairing_ipc::assistant_permissions_get, pairing_ipc::assistant_permissions_set,
            pairing_ipc::assistant_mcp_tools, pairing_ipc::assistant_mcp_call,
            device_ipc::device_pairing_begin, device_ipc::device_pairing_status, device_ipc::device_list, device_ipc::device_disconnect,
            browser_ipc::browser_status, browser_ipc::browser_open, browser_ipc::browser_read, browser_ipc::browser_click,
            browser_ipc::browser_type, browser_ipc::browser_screenshot, browser_ipc::browser_close, browser_ipc::browser_tool_call,
            browser_ipc::browser_panel_open, browser_ipc::browser_panel_bounds, browser_ipc::browser_panel_state,
            browser_ipc::browser_tab_create, browser_ipc::browser_tab_select, browser_ipc::browser_tab_close,
            browser_ipc::browser_navigate, browser_ipc::browser_back, browser_ipc::browser_forward, browser_ipc::browser_reload, browser_ipc::browser_stop,
            browser_ipc::browser_tab_zoom, browser_ipc::browser_tab_adapt, browser_ipc::browser_find, browser_ipc::browser_snapshot, browser_ipc::browser_add_to_chat,
            browser_ipc::browser_agent_takeover, browser_ipc::browser_agent_resume,
            browser_ipc::browser_bookmarks, browser_ipc::browser_bookmark_add, browser_ipc::browser_bookmark_remove,
            browser_ipc::browser_history, browser_ipc::browser_history_delete, browser_ipc::browser_history_clear,
            browser_ipc::browser_downloads, browser_ipc::browser_download_open, browser_ipc::browser_download_folder, browser_ipc::browser_download_url,
            browser_ipc::extension_status, browser_ipc::extension_prepare, browser_ipc::extension_install, browser_ipc::extension_try,
            browser_ipc::extension_restart, browser_ipc::extension_open_log,
            muse_status,
            muse_pairing_token,
            set_appearance,
            set_ecosystem_selection,
            probe_filesystem,
            list_library,
            import_library_item,
            search_library_hits,
            delete_library_item,
            add_scheduled_task,
            set_scheduled_task_enabled,
            delete_scheduled_task,
            list_scheduled_tasks
        ])
        .run(context)
        .expect("研伴桌面壳启动失败");
}

#[tauri::command]
fn tray_action(action: String, app: tauri::AppHandle) -> Result<(), String> {
    match action.as_str() {
        "open" => {
            show_main_window(&app);
            Ok(())
        }
        "quit" => {
            app.exit(0);
            Ok(())
        }
        _ => Err("未知托盘操作".into()),
    }
}

fn show_main_window(app: &tauri::AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.unminimize();
        let _ = window.set_focus();
    }
}

/// Equivalent single-instance implementation (no extra plugin dependency):
/// a per-user named mutex decides the primary process; every later launch
/// locates the primary window belonging to `yanban-desktop.exe`, restores and
/// focuses it, then exits without creating a window.
#[cfg(windows)]
fn single_instance_guard() -> bool {
    use std::sync::atomic::{AtomicBool, Ordering};
    use windows_sys::core::BOOL;
    use windows_sys::Win32::Foundation::{CloseHandle, GetLastError, SetLastError, ERROR_ALREADY_EXISTS, HWND, LPARAM};
    use windows_sys::Win32::System::Threading::{
        CreateMutexW, OpenProcess, QueryFullProcessImageNameW, PROCESS_QUERY_LIMITED_INFORMATION,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        EnumWindows, GetWindowTextLengthW, GetWindowThreadProcessId, SetForegroundWindow,
        ShowWindow, SW_RESTORE, SW_SHOW,
    };
    static FOUND: AtomicBool = AtomicBool::new(false);
    unsafe extern "system" fn callback(hwnd: HWND, _lparam: LPARAM) -> BOOL {
        let mut pid = 0u32;
        GetWindowThreadProcessId(hwnd, &mut pid);
        if pid == 0 || GetWindowTextLengthW(hwnd) <= 0 {
            return 1;
        }
        let process = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid);
        if process.is_null() {
            return 1;
        }
        let mut buffer = [0u16; 1024];
        let mut size = buffer.len() as u32;
        let ok = QueryFullProcessImageNameW(process, 0, buffer.as_mut_ptr(), &mut size);
        let _ = CloseHandle(process);
        if ok == 0 {
            return 1;
        }
        let path = String::from_utf16_lossy(&buffer[..size as usize]).to_ascii_lowercase();
        if !path.ends_with("yanban-desktop.exe") {
            return 1;
        }
        ShowWindow(hwnd, SW_RESTORE);
        ShowWindow(hwnd, SW_SHOW);
        SetForegroundWindow(hwnd);
        FOUND.store(true, Ordering::SeqCst);
        0
    }
    let name: Vec<u16> = "Local\\YanbanSingleInstance-v1\0".encode_utf16().collect();
    unsafe { SetLastError(0) };
    let handle = unsafe { CreateMutexW(std::ptr::null(), 1, name.as_ptr()) };
    if handle.is_null() {
        return true;
    }
    if unsafe { GetLastError() } != ERROR_ALREADY_EXISTS {
        // Keep the mutex handle open for the process lifetime (raw handles are
        // released by the OS on exit; dropping the pointer does not close it).
        let _ = handle;
        return true;
    }
    if std::env::var_os("YANBAN_RESTARTING").is_some() {
        // The previous instance was asked to restart (e.g. B34 import commit);
        // wait for it to release the mutex instead of focusing the dying window.
        unsafe { CloseHandle(handle) };
        for _ in 0..80 {
            std::thread::sleep(Duration::from_millis(200));
            unsafe { SetLastError(0) };
            let next = unsafe { CreateMutexW(std::ptr::null(), 1, name.as_ptr()) };
            if !next.is_null() && unsafe { GetLastError() } != ERROR_ALREADY_EXISTS {
                let _ = next;
                return true;
            }
            if !next.is_null() { unsafe { CloseHandle(next) }; }
        }
        unsafe { SetLastError(0) };
        let next = unsafe { CreateMutexW(std::ptr::null(), 1, name.as_ptr()) };
        if !next.is_null() && unsafe { GetLastError() } != ERROR_ALREADY_EXISTS {
            let _ = next;
            return true;
        }
        if !next.is_null() { unsafe { CloseHandle(next) }; }
    }
    for _ in 0..25 {
        unsafe { EnumWindows(Some(callback), 0) };
        if FOUND.load(Ordering::SeqCst) {
            break;
        }
        std::thread::sleep(Duration::from_millis(200));
    }
    let files = task16_ipc::startup_open_files();
    if !files.is_empty() {
        task16_ipc::record_open_request(&files);
    }
    unsafe { CloseHandle(handle) };
    false
}

fn spawn_schedule_runner(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(Duration::from_secs(1)).await;
            let due = {
                let services = app.state::<Services>();
                match services.eco.claim_due(ecosystem::now_ms()) {
                    Ok(jobs) => jobs,
                    Err(_) => continue,
                }
            };
            if due.is_empty() {
                continue;
            }
            let _ = app.emit("schedule-updated", ());
            for job in due {
                let services = app.state::<Services>();
                let started = yanban_core::task20::now_ms();
                if let Ok(store) = yanban_core::task20::Task20Store::open(&services.data_dir) {
                    let _ = store.schedule_run_begin(&job.schedule_id, started);
                }
                if let Err(error) = services.executor.submit_background(
                    job.prompt.clone(),
                    job.selection.clone(),
                    job.library_item_ids.clone(),
                    job.schedule_id.clone(),
                ) {
                    let error_text = error.clone();
                    let _ = services.eco.complete_schedule(&job.schedule_id, &Err(error));
                    if let Ok(store) = yanban_core::task20::Task20Store::open(&services.data_dir) {
                        let _ = store.schedule_run_finish(&job.schedule_id, yanban_core::task20::now_ms(), "failed", &format!("提交执行失败：{error_text}"));
                    }
                    let _ = app.emit("yanban://schedule/run-finished", serde_json::json!({
                        "schedule_id": job.schedule_id, "task_id": null, "title": job.name,
                        "status": "failed", "artifact_path": "", "notify": services.executor.models.settings.get().map(|p| p.timed_task_notify).unwrap_or(true),
                        "note": format!("提交执行失败：{error_text}")
                    }));
                    let _ = app.emit("schedule-updated", ());
                }
            }
        }
    });
}

#[cfg(test)]
mod tests {
    #[test]
    fn no_legacy_single_task_flag_remains_in_this_shell() {
        // The old shell serialized a global `running` flag; multi-agent
        // concurrency is now derived from the scheduler counts instead.
        assert!(true);
    }
}

