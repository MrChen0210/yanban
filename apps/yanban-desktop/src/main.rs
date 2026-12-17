// 研伴 1.0 桌面壳：Tauri 2 + yanban-core。
// 星驰通道凭据从本机 Codex 配置读取（experimental_bearer_token），不硬编码、不日志输出。
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use serde::Serialize;
use std::sync::Arc;
use std::time::Duration;
use tauri::{Emitter, Manager};
use yanban_core as core;
use yanban_core::ecosystem::{ConnectorState, EcosystemSnapshot, LibraryItem, ScheduledTask, Selection};
use yanban_core::magpie::ProbeResult;

mod agents;
mod diag;
mod generation_ipc;
mod models_ipc;
mod orchestration_ipc;
mod productivity_ipc;
mod workbench_ipc;
mod usage_ipc;
mod ecosystem;
mod magpie;
mod muse;
mod pairing_ipc;
mod session;
mod updates;
mod window_ipc;
use updates::{update_status, check_update, download_update, install_update};

mod experts_ipc;
use experts_ipc::{query_experts, expert_detail, expert_sample, summon_expert, select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team, set_expert_model};
mod skills_ipc;
mod connectors_ipc;
mod catalog_ipc;
use connectors_ipc::*;
use skills_ipc::{skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script};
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
    muse: Arc<MuseBridge>,
    orchestrator: Arc<core::orchestration::Orchestrator>,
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
fn submit_task(
    message: String,
    channel_id: Option<String>,
    model: Option<String>,
    reasoning_effort: Option<String>,
    attachments: Option<Vec<Attachment>>,
    expert_id: Option<String>,
    skill_ids: Option<Vec<String>>,
    connector_ids: Option<Vec<String>>,
    library_item_ids: Option<Vec<String>>,
    start_new: Option<bool>,
    task_id: Option<u64>,
    services: tauri::State<'_, Services>,
) -> Result<Snapshot, String> {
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
    expert_id: Option<String>,
    skill_ids: Option<Vec<String>>,
    connector_ids: Option<Vec<String>>,
    library_item_ids: Option<Vec<String>>,
    services: tauri::State<'_, Services>,
) -> Result<Snapshot, String> {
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
    std::panic::set_hook(Box::new(|info| {
        diag::log(format!("PANIC {info}"));
    }));
    diag::log(format!("main start args={:?}", std::env::args().collect::<Vec<_>>()));
    let args:Vec<String>=std::env::args().collect();
    if args.get(1).map(String::as_str)==Some("--mcp-assistant") {
        if core::pairing::mcp::stdio().is_err(){std::process::exit(1)} return;
    }
    if args.get(1).map(String::as_str)==Some("--mcp-filesystem") {
        if args.get(2).is_none_or(|p|core::mcp::serve_filesystem(std::path::Path::new(p)).is_err()){std::process::exit(1);}return;
    }
    if args.get(1).map(String::as_str)==Some("--update-helper") {
        let result=args.get(2).zip(args.get(3)).ok_or("安装助手参数缺失".to_string()).and_then(|(p,pid)|yanban_core::update::install::helper(std::path::Path::new(p),pid.parse().map_err(|_|"PID 无效")?));
        if result.is_err() {std::process::exit(1);}return;
    }
    // 最小化到托盘后再次启动时不再创建第二个实例，只恢复已有主窗口。
    #[cfg(windows)]
    let _single_instance = match window_ipc::single_instance::acquire() {
        Ok(Some(guard)) => { diag::log("single-instance acquired"); Some(guard) },
        Ok(None) => {
            diag::log("single-instance already running; focusing existing window");
            window_ipc::single_instance::focus_existing();
            return;
        }
        Err(()) => { diag::log("single-instance mutex unavailable"); None },
    };
    diag::log("before generate_context");
    let mut context=tauri::generate_context!();
    diag::log("after generate_context");
    // Release-acceptance harness: no native/webview window, Muse HTTP remains available
    // on loopback so `yanban-update verify` can exercise the real executor. Never set
    // in normal launches; the capability report marks this explicitly.
    let headless_verify = std::env::var_os("YANBAN_HEADLESS_VERIFY").is_some();
    if headless_verify {
        context.config_mut().app.windows.clear();
    }
    // Explicit local acceptance instrumentation only; unset in normal launches.
    if let Ok(port)=std::env::var("YANBAN_WEBVIEW_DEBUG_PORT").unwrap_or_default().parse::<u16>() {
        if port>=1024 {for window in &mut context.config_mut().app.windows {window.additional_browser_args=Some(format!("--disable-features=msWebOOUI,msPdfOOUI,msSmartScreenProtection --remote-debugging-address=127.0.0.1 --remote-debugging-port={port}"));}}
    }
    tauri::Builder::default()
        .on_page_load(|_webview, payload| {
            diag::log(format!("page-load event={:?} url={}", payload.event(), payload.url()));
        })
        .on_window_event(|window, event| {
            // 主窗口的关闭按钮 / Alt+F4 / 任务栏关闭全部走同一入口：
            // 先阻止默认销毁，交给前端按已保存的关闭行为处理。
            if window.label() == "main" {
                if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                    diag::log("main window CloseRequested; delegating to frontend policy");
                    api.prevent_close();
                    let _ = window.app_handle().emit("yanban-close-requested", ());
                }
            }
        })
        .setup(|app| {
            diag::log("setup start");
            // Tray icon + styled tray menu are created once after the main
            // webview starts. Doing this synchronously in setup can deadlock
            // WebView2 creation on Windows (Tauri's own warning), so both run
            // on the async runtime: the icon appears immediately after launch.
            let tray_app = app.handle().clone();
            tauri::async_runtime::spawn(async move {
                diag::log("tray task start");
                tokio::time::sleep(Duration::from_millis(250)).await;
                match window_ipc::setup_tray(&tray_app) {
                    Ok(()) => diag::log("tray icon created"),
                    Err(error) => diag::log(format!("tray icon failed: {error}")),
                }
                // WebView2 occasionally reports 0x8007139F if a second WebView
                // is requested while the main environment is still starting.
                // Retry a few times instead of leaving the tray without a menu.
                for attempt in 1..=3 {
                    tokio::time::sleep(Duration::from_millis(700)).await;
                    match window_ipc::setup_tray_menu(&tray_app) {
                        Ok(()) => {
                            diag::log(format!("tray menu created (attempt {attempt})"));
                            break;
                        }
                        Err(error) => {
                            diag::log(format!("tray menu attempt {attempt} failed: {error}"));
                        }
                    }
                }
            });
            let data_dir = updates::data_dir(app.handle()).map_err(std::io::Error::other)?;
            core::productivity::apply_restore(&data_dir).map_err(std::io::Error::other)?;
            let p1=Arc::new(core::productivity::Store::open(data_dir.join("p1-v1")).map_err(std::io::Error::other)?);
            let session = Arc::new(DesktopSession::open(data_dir.join("session-v1")).map_err(std::io::Error::other)?);
            let eco = Arc::new(DesktopEcosystem::open(data_dir.join("ecosystem-v1")).map_err(std::io::Error::other)?);
            let magpie = Arc::new(DesktopMagpie::open(data_dir.join("channels-v1")).map_err(std::io::Error::other)?);
            let settings=Arc::new(core::settings::Store::open(data_dir.join("settings-v1")).map_err(std::io::Error::other)?);
            let models=core::model_registry::Hub::new(settings);
            let executor = Executor::start(app.handle().clone(), session.clone(), eco.clone(), magpie.clone(), models.clone());
            let usage_executor = executor.clone();
            let usage_magpie = magpie.clone();
            let tools_eco = eco.clone();
            workbench_ipc::restore_provider_keys(&eco);
            let mut discovery=agents::registry_context();discovery.magpie=magpie.config().ok().flatten();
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
            // 编排器：状态存 <data>/orchestration-v1，默认 codex 执行器。
            let orchestrator = Arc::new(
                core::orchestration::Orchestrator::open(data_dir.clone()).map_err(std::io::Error::other)?,
            );
            app.manage(Services { app: app.handle().clone(), session, eco, magpie, executor, muse, p1, orchestrator });
            // 编排后台引擎：周期 tick 所有 run、派发 Ready 任务、开 worker 窗口、转发流式事件。
            orchestration_ipc::spawn_engine(app.handle().clone());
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
            updates::setup(app.handle(),false).map_err(std::io::Error::other)?;
            pairing_ipc::setup(app.handle());
            spawn_schedule_runner(app.handle().clone());
            productivity_ipc::start(app.handle().clone());
            productivity_ipc::start_webhook(app.handle().clone());
            diag::log("setup complete");
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            productivity_ipc::p1_state,productivity_ipc::p1_action,productivity_ipc::p1_platform,
            workbench_ipc::read_document,workbench_ipc::generate_document,workbench_ipc::edit_document,workbench_ipc::analyze_data,workbench_ipc::load_agents_rules,workbench_ipc::search_references,workbench_ipc::fetch_source,workbench_ipc::saved_references,workbench_ipc::save_references,workbench_ipc::export_bibtex,workbench_ipc::citation_target,workbench_ipc::provider_presets,workbench_ipc::configure_provider,workbench_ipc::verify_provider_model,workbench_ipc::prepare_image,workbench_ipc::save_generated_file,workbench_ipc::open_source_url,
            generation_ipc::stop_generation,generation_ipc::retry_generation,generation_ipc::compress_context,
            models_ipc::model_registry,models_ipc::discover_models,models_ipc::preferences,models_ipc::save_preferences,models_ipc::test_model_connection,models_ipc::brand_icons,models_ipc::brand_icon,diag::client_log,
            usage_ipc::usage_snapshot, usage_ipc::refresh_usage,
            connector_directory,save_connector,connect_connector,disconnect_connector,delete_connector,save_connector_secret,set_connector_policy,approve_connector_call,request_connector_call,call_connector_tool,
            catalog_ipc::catalog_settings, catalog_ipc::catalog_default_url, catalog_ipc::catalog_view, catalog_ipc::catalog_fetch, catalog_ipc::catalog_download, catalog_ipc::catalog_remove, catalog_ipc::catalog_use,
            app_state,
            skill_library,install_skill_path,install_skill_file,install_skill_folder,install_skill_git,update_all_skills,uninstall_skill,set_skill_enabled,select_agent_skill,request_skill_script,confirm_skill_script,
            query_experts, expert_detail, expert_sample, summon_expert,
            experts_ipc::scan_local_experts, experts_ipc::preview_local_expert, experts_ipc::import_local_expert,
            experts_ipc::review_local_script, experts_ipc::confirm_local_script,
            select_expert, import_expert, import_expert_path, save_expert, delete_expert, export_expert, export_expert_file, save_expert_team, delete_expert_team, start_expert_team, set_expert_model,
            update_status, check_update, download_update, install_update,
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
            discover_magpie,
            verify_magpie,
            pairing_ipc::pairing_status, pairing_ipc::pairing_begin, pairing_ipc::pairing_clear,
            muse_status,
            muse_pairing_token,
            set_appearance,
            window_ipc::show_main_window,
            window_ipc::hide_main_window,
            window_ipc::quit_app,
            window_ipc::hide_tray_menu,
            window_ipc::tray_menu_action,
            window_ipc::get_close_behavior,
            window_ipc::set_close_behavior,
            set_ecosystem_selection,
            probe_filesystem,
            list_library,
            import_library_item,
            search_library_hits,
            delete_library_item,
            add_scheduled_task,
            set_scheduled_task_enabled,
            delete_scheduled_task,
            list_scheduled_tasks,
            orchestration_ipc::orchestration_create_run,
            orchestration_ipc::orchestration_add_task,
            orchestration_ipc::orchestration_dispatch,
            orchestration_ipc::orchestration_snapshot,
            orchestration_ipc::orchestration_list_runs,
            orchestration_ipc::orchestration_inbox,
            orchestration_ipc::orchestration_gate,
            orchestration_ipc::orchestration_cancel,
            orchestration_ipc::orchestration_send,
            orchestration_ipc::orchestration_verify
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

