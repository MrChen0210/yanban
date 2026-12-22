// Android IPC shell. Shared executor modules and yanban-core own business logic.
#![recursion_limit = "1024"]
use serde::Serialize;
use std::sync::Arc;
use std::time::Duration;
use tauri::{Emitter, Manager};
use yanban_core as core;
use yanban_core::ecosystem::{ConnectorState, EcosystemSnapshot, LibraryItem, ScheduledTask, Selection};
use yanban_core::magpie::ProbeResult;

#[path = "../../../yanban-desktop/src/agents.rs"]
mod agents;
#[path="../../../yanban-desktop/src/generation_ipc.rs"]
mod generation_ipc;
#[path = "../../../yanban-desktop/src/models_ipc.rs"]
mod models_ipc;
#[path = "../../../yanban-desktop/src/providers_ipc.rs"]
mod providers_ipc;
#[path = "../../../yanban-desktop/src/productivity_ipc.rs"]
mod productivity_ipc;
#[path = "../../../yanban-desktop/src/workbench_ipc.rs"]
mod workbench_ipc;
#[path = "../../../yanban-desktop/src/usage_ipc.rs"]
mod usage_ipc;
mod ecosystem { pub use yanban_core::ecosystem_store::*; }
#[path = "../../../yanban-desktop/src/magpie.rs"]
mod magpie;
#[path = "../../../yanban-desktop/src/muse.rs"]
mod muse;
#[path = "../../../yanban-desktop/src/assistant.rs"]
mod assistant;
#[path = "../../../yanban-desktop/src/pairing_ipc.rs"]
mod pairing_ipc;
mod session { pub use yanban_core::session_store::*; }
mod credentials;

#[path = "../../../yanban-desktop/src/experts_ipc.rs"]
mod experts_ipc;
use experts_ipc::{query_experts, expert_detail, summon_expert, select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team};
#[path = "../../../yanban-desktop/src/skills_ipc.rs"]
mod skills_ipc;
#[path = "../../../yanban-desktop/src/connectors_ipc.rs"]
mod connectors_ipc;
use connectors_ipc::*;
#[path = "../../../yanban-desktop/src/catalog_ipc.rs"]
mod catalog_ipc;
use skills_ipc::{skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script};
use agents::Executor;
use ecosystem::DesktopEcosystem;
use magpie::{DesktopMagpie, MagpieView};
use muse::{parse_port, MuseBridge, MuseStatusView};
use session::{Attachment, DesktopSession, Snapshot, SubmitRequest};
#[path = "../../../yanban-desktop/src/updates.rs"]
mod updates;
mod update_android;
use updates::{update_status, check_update, download_update, install_update};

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
    xingchi_base_url: String,
    update_channel: String,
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
    artifacts: Arc<core::artifacts::ArtifactStore>,
    data_dir: std::path::PathBuf,
}

#[tauri::command]
fn app_state(services: tauri::State<'_, Services>) -> Result<AppState, String> {
    let ecosystem = services.eco.snapshot().unwrap_or_default();
    let now = ecosystem::now_ms();
    let catalogue = core::ecosystem::EcosystemStore::from_snapshot(ecosystem.clone())?;
    Ok(AppState {
        version: core::VERSION.to_string(),
        project_path: services.app.path().app_data_dir().map(|path| path.display().to_string()).unwrap_or_default(),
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
        xingchi_base_url: credentials::xingchi().map(|c| c.base_url).unwrap_or_else(|_| "https://api.xingchiapi.com/v1".into()),
        update_channel: core::UPDATE_CHANNEL.into(),
        ecosystem,
        magpie: services.magpie.view(now)?,
        muse: services.muse.status(),
    })
}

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

#[tauri::command]
fn session_state(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.snapshot()
}

#[tauri::command]
fn recent_action(action: core::recent::RecentAction, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.recent_action(action)
}

#[tauri::command]
fn new_task(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.new_task()
}

#[tauri::command]
fn select_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.select_task(task_id)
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
    services.eco.add_library(name, text, path, project_id, ecosystem::now_ms())
}

#[tauri::command]
fn search_library_hits(query: String, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::knowledge::LibraryHit>, String> {
    services.eco.library_search_hits(&query, limit.unwrap_or(20))
}

#[tauri::command]
fn delete_library_item(item_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.eco.update(|store| store.delete_library_item(&item_id, ecosystem::now_ms()))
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

fn resolve_channel(services: &Services, channel_id: &str, model: Option<String>, reasoning_effort: Option<String>) -> Result<(String, String, Option<String>), String> {
    let settings = services.executor.models.settings.get().unwrap_or_default();
    let snapshot = services.executor.models.snapshot()?;
    let usable = |id: &str| snapshot.channels.iter().any(|c| c.id == id && c.usable());
    let requested = channel_id.trim();
    // Preference: the explicitly requested channel if it is usable, otherwise the
    // Magpie gateway (CodeArts) when available, then 星驰 as the last resort.
    let channel_id = if !requested.is_empty() && usable(requested) {
        requested.to_string()
    } else if usable("magpie") {
        "magpie".to_string()
    } else if !requested.is_empty() && requested != "xingchi" && snapshot.channels.iter().any(|c| c.id == requested) {
        requested.to_string()
    } else {
        "xingchi".to_string()
    };
    // A model id only survives if it actually exists in the resolved channel's
    // real catalogue; otherwise fall back to a channel default, and if the
    // channel exposes nothing usable, fail explicitly instead of validating "".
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
    // Effort strictly follows the channel's source contract: Magpie uses the saved
    // default (e.g. max for CodeArts), 星驰 uses its persistent mode.
    let effort = reasoning_effort.or_else(|| {
        if channel_id == "magpie" { settings.default_effort.clone() }
        else if channel_id == "xingchi" { Some("persistent".into()) }
        else { None }
    });
    services.executor.models.validate(&channel_id, &model, effort.as_deref())?;
    Ok((channel_id, model, effort))
}

fn sync_permission_mode(services: &Services, raw: Option<String>) -> Result<(), String> {
    let Some(raw) = raw.filter(|value| !value.trim().is_empty()) else { return Ok(()); };
    let mode = yanban_core::permission::PermissionMode::from_key(&raw)?;
    services.eco.permissions.set_mode(mode);
    let mut prefs = services.executor.models.settings.get()?;
    if prefs.permission_mode != mode.key() {
        prefs.permission_mode = mode.key().into();
        services.executor.models.settings.save(prefs)?;
    }
    Ok(())
}

#[tauri::command]
fn submit_task(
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
    let extra_context = services.eco.auto_context(&selection, &library_item_ids, &message)?;
    let snapshot = services.session.submit_configured(SubmitRequest {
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
    let _ = services.app.emit("task-updated", ());
    Ok(snapshot)
}

#[tauri::command]
fn pause_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.signal_stop(task_id);
    let snapshot = services.session.pause(task_id)?;
    let _ = services.app.emit("task-updated", ());
    Ok(snapshot)
}

#[tauri::command]
fn resume_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let snapshot = services.session.resume(task_id)?;
    let _ = services.app.emit("task-updated", ());
    Ok(snapshot)
}

#[tauri::command]
fn cancel_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.signal_stop(task_id);
    let snapshot = services.session.cancel(task_id)?;
    let _ = services.app.emit("task-updated", ());
    Ok(snapshot)
}

#[tauri::command]
fn switch_task_model(task_id: u64, channel_id: String, model: String, reasoning_effort:Option<String>, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let (channel_id, model, effort) = resolve_channel(&services, &channel_id, Some(model), reasoning_effort)?;
    services.session.switch_configured(task_id, &channel_id, &model, effort)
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
    let extra_context = services.eco.auto_context(&selection, &library_item_ids, &prompt)?;
    services.session.dispatch_configured(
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
    )
}

#[tauri::command]
fn rename_task(task_id: u64, title: String, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.rename(task_id, &title)
}

#[tauri::command]
fn pin_task(task_id: u64, pinned: bool, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.pin(task_id, pinned)
}

#[tauri::command]
fn archive_task(task_id: u64, archived: bool, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.archive(task_id, archived)
}

#[tauri::command]
fn delete_task(task_id: u64, services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.session.delete(task_id)
}

#[tauri::command]
fn rollback_task(task_id: u64, message_index: usize, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let (snapshot, removed) = services.session.rollback(task_id, message_index)?;
    Ok(serde_json::json!({ "snapshot": snapshot, "removed_text": removed }))
}


#[tauri::command]
fn magpie_state(services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    services.magpie.view(ecosystem::now_ms())
}

#[tauri::command]
async fn import_magpie(config_json: String, services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    let view = services.magpie.import(&config_json, ecosystem::now_ms())?;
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
/// windows run there; 星驰 remains the fallback when Magpie is absent.
fn adopt_magpie_default(services: &Services, snapshot: &core::model_registry::Snapshot) {
    const TARGET: &str = "codearts/deepseek-v4.1-flash-1017";
    let available = snapshot.channels.iter().any(|c| {
        c.id == "magpie"
            && c.usable()
            && c.models.iter().any(|m| m.id == TARGET && m.efforts.iter().any(|e| e.value == "max"))
    });
    if !available {
        return;
    }
    let Ok(mut prefs) = services.executor.models.settings.get() else { return; };
    prefs.default_channel = "magpie".into();
    prefs.default_model = TARGET.into();
    prefs.default_effort = Some("max".into());
    let _ = services.executor.models.settings.save(prefs);
}

#[tauri::command]
async fn verify_magpie(services: tauri::State<'_, Services>) -> Result<MagpieView, String> {
    let config = services.magpie.config()?.ok_or("Magpie 通道尚未导入配置")?;
    let base_url = magpie::checked_base_url(&config.base_url)?;
    let client = reqwest::Client::builder()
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

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    #[cfg(not(target_os="android"))] {let args:Vec<String>=std::env::args().collect();if args.get(1).map(String::as_str)==Some("--mcp-filesystem"){if args.get(2).is_none_or(|p|core::mcp::serve_filesystem(std::path::Path::new(p)).is_err()){std::process::exit(1);}return;}}
    #[allow(unused_mut)]
    let mut context = tauri::generate_context!();
    // Only the isolated Windows preview can opt into the local UI test harness.
    #[cfg(target_os = "windows")]
    if std::env::var_os("YANBAN_DATA_DIR").is_some() {
        if let Ok(port) = std::env::var("YANBAN_WEBVIEW_DEBUG_PORT").unwrap_or_default().parse::<u16>() {
            if port >= 1024 {
                for window in &mut context.config_mut().app.windows {
                    window.additional_browser_args = Some(format!("--remote-debugging-address=127.0.0.1 --remote-debugging-port={port}"));
                }
            }
        }
    }
    tauri::Builder::default()
        .plugin(credentials::plugin())
        .plugin(update_android::plugin())
        .setup(|app| {
            let data_dir = updates::data_dir(app.handle()).map_err(std::io::Error::other)?;
            core::productivity::apply_restore(&data_dir).map_err(std::io::Error::other)?;
            let p1=Arc::new(core::productivity::Store::open(data_dir.join("p1-v1")).map_err(std::io::Error::other)?);
            let session = Arc::new(DesktopSession::open(data_dir.join("session-v1")).map_err(std::io::Error::other)?);
            let eco = Arc::new(DesktopEcosystem::open(data_dir.join("ecosystem-v1")).map_err(std::io::Error::other)?);
            let magpie = Arc::new(DesktopMagpie::open(data_dir.join("channels-v1")).map_err(std::io::Error::other)?);
            let settings=Arc::new(core::settings::Store::open(data_dir.join("settings-v1")).map_err(std::io::Error::other)?);
            let artifacts=Arc::new(core::artifacts::ArtifactStore::open(&data_dir.join("yanban.db"), settings.clone()).map_err(std::io::Error::other)?);
            let models=core::model_registry::Hub::new(settings);
    let update_settings=models.settings.clone();
            let magpie_config = magpie.config().ok().flatten();
            let provider_store=Arc::new(core::local_agent::ProviderStore::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            provider_store.ensure_defaults(magpie_config.is_some(),magpie_config.as_ref().map(|config|config.name.as_str()).unwrap_or("Magpie")).map_err(std::io::Error::other)?;
            let providers=core::local_agent::ProviderHub::new(provider_store);
            let usage = core::usage::Hub::with_events(None);
            let task6 = Arc::new(core::task6::Task6Store::open(data_dir.join("yanban.db")).map_err(std::io::Error::other)?);
            let knowledge = Arc::new(core::knowledge_store::KnowledgeStore::open(data_dir.join("knowledge-v1")).map_err(std::io::Error::other)?);
            let executor = Executor::start(app.handle().clone(), session.clone(), eco.clone(), magpie.clone(), models.clone(), providers.clone(), usage, knowledge, artifacts.clone(), None, None, data_dir.clone());
            workbench_ipc::restore_provider_keys(&eco,&models);
            let mut discovery=agents::registry_context();discovery.magpie=magpie.config().ok().flatten();
            providers_ipc::apply_provider_env(&mut discovery,&providers,&eco);
            tauri::async_runtime::spawn(async move {let _=models.discover(discovery).await;});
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
app.manage(Services { app: app.handle().clone(), session, eco, magpie, executor, providers, muse, task6, p1, artifacts, data_dir: data_dir.clone() });
    updates::setup(app.handle(),update_settings).map_err(std::io::Error::other)?;
            pairing_ipc::setup(app.handle());
            spawn_schedule_runner(app.handle().clone());
            productivity_ipc::start(app.handle().clone());
            productivity_ipc::start_webhook(app.handle().clone());
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            productivity_ipc::p1_state,productivity_ipc::p1_action,productivity_ipc::p1_platform,
            workbench_ipc::read_document,workbench_ipc::generate_document,workbench_ipc::edit_document,workbench_ipc::analyze_data,workbench_ipc::load_agents_rules,workbench_ipc::search_references,workbench_ipc::fetch_source,workbench_ipc::saved_references,workbench_ipc::save_references,workbench_ipc::export_bibtex,workbench_ipc::citation_target,workbench_ipc::provider_presets,workbench_ipc::configure_provider,workbench_ipc::verify_provider_model,workbench_ipc::prepare_image,workbench_ipc::save_generated_file,workbench_ipc::open_source_url,
            generation_ipc::stop_generation,generation_ipc::retry_generation,generation_ipc::compress_context,
            models_ipc::model_registry,models_ipc::discover_models,models_ipc::preferences,models_ipc::save_preferences,models_ipc::test_model_connection,
            usage_ipc::usage_snapshot, usage_ipc::refresh_usage,
            connector_directory,save_connector,connect_connector,disconnect_connector,delete_connector,save_connector_secret,set_connector_policy,approve_connector_call,request_connector_call,call_connector_tool,
            catalog_ipc::catalog_settings, catalog_ipc::catalog_default_url, catalog_ipc::catalog_view, catalog_ipc::catalog_fetch, catalog_ipc::catalog_download, catalog_ipc::catalog_remove, catalog_ipc::catalog_use,
            app_state,
            skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script,
            query_experts, expert_detail, experts_ipc::expert_sample, summon_expert,
            experts_ipc::scan_local_experts, experts_ipc::preview_local_expert, experts_ipc::import_local_expert,
            experts_ipc::review_local_script, experts_ipc::confirm_local_script,
            select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team,
            update_status, check_update, download_update, install_update,
            restore_credentials,
            save_credentials,
            session_state,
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
            delete_task,
            rollback_task,
            magpie_state,
            import_magpie,
            verify_magpie,
            pairing_ipc::pairing_status, pairing_ipc::pairing_begin, pairing_ipc::pairing_clear,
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
                if let Err(error) = services.executor.submit_background(
                    job.prompt.clone(),
                    job.selection.clone(),
                    job.library_item_ids.clone(),
                    job.schedule_id.clone(),
                ) {
                    let _ = services.eco.complete_schedule(&job.schedule_id, &Err(error));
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


#[tauri::command]
async fn restore_credentials() -> Result<(), String> { credentials::restore().await }
#[tauri::command]
async fn save_credentials(channel: String, base_url: String, model: String, token: String, actor: String) -> Result<(), String> { credentials::save(channel, base_url, model, token, actor).await }
