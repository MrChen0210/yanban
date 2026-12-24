//! Shared Tauri adapters. The same commands and permission checks serve the UI and the paired controller.
use super::*;
use crate::assistant::{self, AssistantStore, CustomAssistant};
use serde::de::DeserializeOwned;
use serde_json::{json, Value};
use tauri::{AppHandle, Manager};
use yanban_core::collaboration::CollaborationStore;
use yanban_core::pairing::{control, vault::Vault, Handler, Host, LOCAL_PORT};

struct Pairing {
    host: std::sync::OnceLock<Result<Arc<Host>, String>>,
    assistants: std::sync::OnceLock<Result<Arc<AssistantStore>, String>>,
    collaboration: std::sync::OnceLock<Result<Arc<CollaborationStore>, String>>,
}
impl Pairing {
    fn host(&self) -> Result<&Arc<Host>, String> {
        self.host
            .get()
            .ok_or("配对服务启动中")?
            .as_ref()
            .map_err(Clone::clone)
    }
    fn assistants(&self) -> Result<&Arc<AssistantStore>, String> {
        self.assistants
            .get()
            .ok_or("助理服务启动中")?
            .as_ref()
            .map_err(Clone::clone)
    }
    fn collaboration(&self) -> Result<&Arc<CollaborationStore>, String> {
        self.collaboration
            .get()
            .ok_or("协作服务启动中")?
            .as_ref()
            .map_err(Clone::clone)
    }
}
pub fn setup(app: &AppHandle) {
    app.manage(Pairing {
        host: std::sync::OnceLock::new(),
        assistants: std::sync::OnceLock::new(),
        collaboration: std::sync::OnceLock::new(),
    });
    let app = app.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let controller = app.clone();
        let handler: Handler = Arc::new(move |method, args, caller| {
            let app = controller.clone();
            Box::pin(async move { route(&app, &method, args, caller).await })
        });
        let init = || {
            #[cfg(target_os = "android")]
            let vault: Box<dyn Vault> = Box::new(crate::credentials::PairVault);
            #[cfg(not(target_os = "android"))]
            let vault: Box<dyn Vault> = Box::new(yanban_core::pairing::vault::FileVault(
                updates::data_dir(&app)?.join("pairing-v1/binding.bin"),
            ));
            let port = std::env::var("YANBAN_PAIR_PORT")
                .ok()
                .and_then(|p| p.parse::<u16>().ok())
                .filter(|p| *p >= 1024)
                .unwrap_or(LOCAL_PORT);
            Host::new(vault, port, handler)
        };
        let assistants = (|| {
            #[cfg(target_os = "android")]
            let vault: Box<dyn Vault> = Box::new(crate::credentials::AssistantVault);
            #[cfg(not(target_os = "android"))]
            let vault: Box<dyn Vault> = Box::new(yanban_core::pairing::vault::FileVault(
                updates::data_dir(&app)?.join("assistant-v1/state.bin"),
            ));
            AssistantStore::open(vault)
        })();
        let collaboration = updates::data_dir(&app)
            .and_then(|dir| CollaborationStore::open(dir.join("collaboration-v1/state.json")))
            .map(Arc::new);
        let _ = app.state::<Pairing>().collaboration.set(collaboration);
        let result = init();
        if let Ok(h) = &result {
            tauri::async_runtime::spawn(h.clone().start());
        }
        let _ = app.state::<Pairing>().host.set(result);
        let _ = app.state::<Pairing>().assistants.set(assistants);
    });
}

fn normalized_kind(name: &str) -> &'static str {
    let lower = name.to_lowercase();
    if lower.contains("muse") {
        "muse"
    } else if lower.contains("dot") {
        "dot"
    } else if lower.contains("小豆") || lower.contains("xiaodou") {
        "xiaodou"
    } else {
        "custom"
    }
}

async fn assistant_snapshot(app: &AppHandle) -> Result<Value, String> {
    let pairing = app.state::<Pairing>();
    let host = pairing.host()?.clone();
    let store = pairing.assistants()?.clone();
    let status = host.status();
    let bound = status.get("bound").cloned().filter(|value| !value.is_null());
    let bound_name = bound
        .as_ref()
        .and_then(|value| value["assistant"].as_str())
        .map(str::to_string);
    let custom_config = store.custom_config();
    let (custom_connected, custom_tools) = store.custom_status().await;
    let host_names = host.binding_names();
    let host_active = host.binding_name();
    // A built-in assistant being effective supersedes a custom MCP assistant.
    if host_active.is_some() && store.custom_active() {
        let _ = store.set_custom_active(false);
    }
    let custom_active = host_active.is_none() && store.custom_active() && custom_connected;
    let active_id = host_active
        .as_deref()
        .map(normalized_kind)
        .map(str::to_string)
        .or_else(|| custom_active.then(|| "custom".to_string()));
    let mut assistants = Vec::new();
    for (id, name) in [("muse", "Muse"), ("dot", "Dot"), ("xiaodou", "小豆")] {
        let connected = host_names.iter().any(|binding| normalized_kind(binding) == id);
        let active = active_id.as_deref() == Some(id);
        assistants.push(json!({
            "id": id,
            "name": name,
            "kind": "builtin",
            "transport": "pairing",
            "connected": connected,
            "active": active,
            "status": if connected {
                if active { "已连接 · 当前生效" } else { "已连接 · 未生效" }
            } else { "未连接" },
            "detail": if connected {
                if active { "当前生效；系统自动切换，无需手动操作" } else { "已连接；发起任务时系统自动切换为生效" }
            } else { "点击连接生成配对码" }
        }));
    }
    let custom_name = custom_config
        .as_ref()
        .map(|config| config.name.clone())
        .or_else(|| bound_name.clone().filter(|_| normalized_kind(bound_name.as_deref().unwrap_or("")) == "custom"))
        .unwrap_or_else(|| "自定义助理（MCP）".into());
    let custom_connected_effective = custom_connected;
    assistants.push(json!({
        "id": "custom",
        "name": custom_name,
        "kind": "custom",
        "transport": custom_config.as_ref().map(|config| config.transport.clone()).unwrap_or_else(|| "http".into()),
        "connected": custom_connected_effective,
        "active": custom_active,
        "status": if custom_connected_effective {
            if custom_active { "已连接 · 当前生效".to_string() } else { "已连接 · 未生效".to_string() }
        } else if custom_config.is_some() { "已配置 · 未连接".to_string() } else { "未连接".to_string() },
        "detail": if custom_config.is_some() { "标准 MCP 客户端（HTTP）；系统自动切换生效" } else { "添加标准 MCP（HTTP）助理" },
        "tools": custom_tools
    }));
    let any_connected = assistants
        .iter()
        .any(|assistant| assistant["connected"].as_bool() == Some(true));
    Ok(json!({
        "assistants": assistants,
        "permissions": store.permissions_json(),
        "any_connected": any_connected,
        "active_id": active_id,
        "active_assistant": host_active.or_else(|| custom_active.then(|| "custom".to_string())),
        "bindings": status.get("bindings").cloned().unwrap_or_else(|| json!([])),
        "bound": bound,
        "collaboration": pairing.collaboration().map(|c| c.snapshot()).unwrap_or_else(|_| json!({"active": null, "tasks": [], "events": [], "shared_memory": []}))
    }))
}

#[tauri::command]
pub async fn assistant_list(app: AppHandle) -> Result<Value, String> {
    assistant_snapshot(&app).await
}

#[tauri::command]
pub async fn assistant_connect(
    app: AppHandle,
    id: String,
    config: Option<CustomAssistant>,
    relay: Option<String>,
    assistant: Option<String>,
) -> Result<Value, String> {
    if id == "custom" {
        let config = config.ok_or("请填写自定义助理 MCP 配置")?;
        let store = app.state::<Pairing>().assistants()?.clone();
        let host = app.state::<Pairing>().host()?.clone();
        let tools = store.connect_custom(config).await?;
        // A newly connected custom assistant automatically becomes effective.
        host.deactivate()?;
        if let Ok(c) = app.state::<Pairing>().collaboration() {
            let _ = c.auto_activate("custom", "自定义助理连接");
        }
        let _ = app.emit("assistant-changed", ());
        return Ok(json!({"assistant": "custom", "kind": "mcp", "connected": true, "active": true, "tools": tools}));
    }
    if !matches!(id.as_str(), "muse" | "dot" | "xiaodou") {
        return Err("未知助理".into());
    }
    let default_name = match id.as_str() {
        "muse" => "Muse",
        "dot" => "Dot",
        "xiaodou" => "小豆",
        _ => "助理",
    };
    let invite = app.state::<Pairing>().host()?.invite_for(
        relay.as_deref(),
        assistant.as_deref().filter(|name| !name.trim().is_empty()).or(Some(default_name)),
    )?;
    Ok(json!({"assistant": id, "kind": "pairing", "invite": invite}))
}

#[tauri::command]
pub async fn assistant_activate(app: AppHandle, id: String) -> Result<Value, String> {
    // 1.3.2 多助理协作：生效切换由系统自动完成，不提供手动切换。
    let _ = id;
    assistant_snapshot(&app).await
}

#[tauri::command]
pub async fn collaboration_state(app: AppHandle) -> Result<Value, String> {
    Ok(app.state::<Pairing>().collaboration()?.snapshot())
}

/// 主人在助理协作小房间发消息/分配任务：from 固定「主人」，助理用
/// collab_message_list 读到后执行；to 可点名某个助理，空为群发。
#[tauri::command]
pub async fn collab_room_send(app: AppHandle, text: String, to: Option<String>) -> Result<Value, String> {
    let collab = app.state::<Pairing>().collaboration()?.clone();
    let result = collab.message_send("主人", to.as_deref().unwrap_or(""), &text)?;
    let _ = app.emit("assistant-changed", ());
    Ok(result)
}

#[tauri::command]
pub async fn assistant_revoke(app: AppHandle, id: String) -> Result<Value, String> {
    let pairing = app.state::<Pairing>();
    let host = pairing.host()?.clone();
    let store = pairing.assistants()?.clone();
    if id == "custom" {
        store.revoke_custom().await?;
    } else {
        let target = host
            .binding_names()
            .into_iter()
            .find(|name| normalized_kind(name) == id);
        if let Some(name) = target {
            host.revoke_assistant(&name)?;
        }
        // Revoking the effective assistant never promotes another connection.
        let _ = store.set_custom_active(false);
    }
    let _ = app.emit("assistant-changed", ());
    assistant_snapshot(&app).await
}

#[tauri::command]
pub async fn assistant_permissions_get(app: AppHandle) -> Result<Value, String> {
    let snapshot = assistant_snapshot(&app).await?;
    Ok(json!({
        "permissions": snapshot["permissions"],
        "any_connected": snapshot["any_connected"]
    }))
}

#[tauri::command]
pub async fn assistant_permissions_set(
    app: AppHandle,
    key: String,
    enabled: bool,
) -> Result<Value, String> {
    let store = app.state::<Pairing>().assistants()?.clone();
    let permissions = store.set_permission(&key, enabled)?;
    let _ = app.emit("assistant-changed", ());
    Ok(json!({"permissions": permissions}))
}

#[tauri::command]
pub async fn assistant_mcp_tools(app: AppHandle) -> Result<Value, String> {
    let store = app.state::<Pairing>().assistants()?.clone();
    let (connected, tools) = store.custom_status().await;
    Ok(json!({"connected": connected, "tools": tools}))
}

#[tauri::command]
pub async fn assistant_mcp_call(app: AppHandle, tool: String, args: Value) -> Result<Value, String> {
    let store = app.state::<Pairing>().assistants()?.clone();
    if let Ok(host) = app.state::<Pairing>().host() {
        if let Some(active) = host.binding_name() {
            return Err(format!("当前生效的是「{active}」；自定义助理发起协作任务时系统会自动切换，请稍后重试。"));
        }
    }
    store.call_custom(&tool, args).await
}

#[tauri::command]
pub fn pairing_status(app: AppHandle) -> Result<Value, String> {
    Ok(app.state::<Pairing>().host()?.status())
}
#[tauri::command]
pub fn pairing_begin(app: AppHandle, relay: Option<String>, assistant: Option<String>) -> Result<Value, String> {
    app.state::<Pairing>().host()?.invite_for(relay.as_deref(), assistant.as_deref())
}
#[tauri::command]
pub fn pairing_approve(app: AppHandle, allow: bool) -> Result<Value, String> {
    let result = app.state::<Pairing>().host()?.approve(allow)?;
    let _ = app.emit("assistant-changed", ());
    Ok(result)
}
#[tauri::command]
pub async fn pairing_clear(app: AppHandle, unbind: bool) -> Result<(), String> {
    let host = app.state::<Pairing>().host()?.clone();
    tauri::async_runtime::spawn_blocking(move || host.clear(unbind))
        .await
        .map_err(|_| "无法撤销配对")?
}
async fn route(app: &AppHandle, method: &str, args: Value, caller: Option<String>) -> Result<Value, String> {
    if let Some(permission) = assistant::permission_for_method(method, &args) {
        app.state::<Pairing>()
            .assistants()?
            .check_permission(permission)?;
    }
    // 协作方法：真实任务锁、交接复验、共享记忆，全部落盘并显示在协作窗口。
    if method.starts_with("collab_") {
        let who = caller.clone().ok_or("未识别助理身份")?;
        let collab = app.state::<Pairing>().collaboration()?.clone();
        let _ = collab.auto_activate(&who, "助理发起协作");
        let result = match method {
            "collab_status" => Ok(collab.snapshot()),
            "collab_task_start" => collab.task_start(
                &who,
                args["title"].as_str().unwrap_or(""),
                args["resources"].as_array().map(|a| a.iter().filter_map(|v| v.as_str().map(str::to_string)).collect()).unwrap_or_default(),
            ),
            "collab_task_handoff" => collab.task_handoff(&who, args["task_id"].as_str().unwrap_or(""), args["reviewer"].as_str().unwrap_or(""), args["message"].as_str().unwrap_or("")),
            "collab_task_confirm" => collab.task_confirm(&who, args["task_id"].as_str().unwrap_or(""), args["passed"].as_bool().unwrap_or(false), args["message"].as_str().unwrap_or("")),
            "collab_task_complete" => collab.task_complete(&who, args["task_id"].as_str().unwrap_or(""), args["message"].as_str().unwrap_or("")),
            "collab_memory_write" => collab.memory_write(&who, args["text"].as_str().unwrap_or("")),
            "collab_memory_read" => Ok(json!({"shared_memory": collab.snapshot()["shared_memory"].clone()})),
            "collab_message_send" => collab.message_send(&who, args["to"].as_str().unwrap_or(""), args["text"].as_str().unwrap_or("")),
            "collab_message_list" => Ok(collab.message_list(args["since_id"].as_u64().unwrap_or(0), args["limit"].as_u64().unwrap_or(50) as usize)),
            _ => Err("未知协作操作".into()),
        };
        if let Ok(value) = &result {
            // 交接/退回后同步配对层生效助理（系统自动切换）。
            if let Some(active) = value["active"].as_str() {
                if let Ok(host) = app.state::<Pairing>().host() {
                    let _ = host.activate_assistant(active);
                }
            }
            let _ = app.emit("assistant-changed", ());
        }
        return result;
    }
    if let Some(who) = caller.as_deref() {
        if let Ok(collab) = app.state::<Pairing>().collaboration() {
            let _ = collab.auto_activate(who, "助理发起调用");
        }
    }
    let s = app.state::<Services>();
    match method {
        "status" => Ok(
            json!({"protocol":"yanban-pair/1","version":core::VERSION,"platform":std::env::consts::OS,"concurrency":"unlimited","window_readable":app.get_webview_window("main").is_some(),"access":"application","collaboration":{"methods":["collab_status","collab_task_start","collab_task_handoff","collab_task_confirm","collab_task_complete","collab_memory_write","collab_memory_read","collab_message_send","collab_message_list"],"room":"助理接入后自动进入小房间，可用 collab_message_send/list 群聊互发消息","active_switch":"automatic","resource_conflict":"queue"}}),
        ),
        "list_windows" => {
            let snap = s.session.snapshot()?;
            Ok(
                json!({"tasks":snap.tasks,"projects":snap.recent,"counts":snap.counts,"current_task_id":snap.current_task_id,"concurrency":"unlimited"}),
            )
        }
        "new_window" | "send_instruction" => {
            let r = control::submit(
                &s.session,
                &s.eco,
                &s.executor.models,
                method == "new_window",
                args,
            )?;
            let _ = app.emit("task-updated", ());
            Ok(r)
        }
        "read_result" | "wait_complete" => {
            let mut args = args;
            if method == "wait_complete" {
                // 云端普通调用约 20 秒超时：wait_complete 改短轮询，单次最多等 12 秒，
                // 超时返回仍在运行状态（不误报失败），调用方重复调用续等。
                let want = args["timeout_ms"].as_u64().unwrap_or(12000);
                args["timeout_ms"] = json!(want.min(12000));
            }
            control::read(&s.session, &args, method == "wait_complete").await
        }
        "update_status" => {
            let st = crate::updates::update_status(app.state::<crate::updates::Updates>());
            Ok(serde_json::to_value(st).unwrap_or_default())
        }
        "update_check" => {
            // 助理触发更新前先确认：返回版本/发布说明/状态，确认无误再 download+install。
            let st = crate::updates::check_update(app.clone(), app.state::<crate::updates::Updates>()).await?;
            Ok(json!({"status": serde_json::to_value(&st).unwrap_or_default(),
                "confirm_before_install": "请核对 available_version 与 release_notes，确认后调用 update_download，下载校验完成再以 confirm=true 与 version 调用 update_install"}))
        }
        "update_download" => {
            let app2 = app.clone();
            tauri::async_runtime::spawn(async move {
                let _ = crate::updates::download_update(app2.clone(), app2.state::<crate::updates::Updates>()).await;
            });
            Ok(json!({"downloading": true, "hint": "用 update_status 轮询，phase=pending_restart 表示下载且哈希校验完成"}))
        }
        "update_install" => {
            if args["confirm"].as_bool() != Some(true) {
                return Err("更新前须先确认：请先 update_check 核对版本与发布说明，确认无误后带 confirm=true 与 version 再调用".into());
            }
            let st = crate::updates::update_status(app.state::<crate::updates::Updates>());
            let want = args["version"].as_str().unwrap_or("");
            if st.available_version.as_deref() != Some(want) || want.is_empty() {
                return Err(format!("待更新版本与确认版本不符（当前待更新 {:?}，确认 {want}），已停止", st.available_version));
            }
            crate::updates::install_update(app.clone(), app.state::<crate::updates::Updates>()).await?;
            Ok(json!({"installing": true, "version": want, "via": "系统更新服务（所有用户档）或本机助手（仅为我档）"}))
        }
        "list_actions" => {
            let mut v = actions(app, None, json!({})).await?;
            if let Some(list) = v["actions"].as_array_mut() {
                for (name, params) in [
                    ("collab_status", vec![]),
                    ("collab_task_start", vec!["title", "resources"]),
                    ("collab_task_handoff", vec!["task_id", "reviewer", "message"]),
                    ("collab_task_confirm", vec!["task_id", "passed", "message"]),
                    ("collab_task_complete", vec!["task_id", "message"]),
                    ("collab_memory_write", vec!["text"]),
                    ("collab_memory_read", vec![]),
                    ("collab_message_send", vec!["text", "to"]),
                    ("collab_message_list", vec!["since_id", "limit"]),
                    ("update_status", vec![]),
                    ("update_check", vec![]),
                    ("update_download", vec![]),
                    ("update_install", vec!["confirm", "version"]),
                ] {
                    list.push(json!({"action": name, "permission": crate::assistant::permission_for_method(name, &json!({})).unwrap_or("view"), "params": params.iter().map(|p| param_meta(name, p)).collect::<Vec<_>>()}));
                }
            }
            Ok(v)
        }
        "action" => {
            let name = args["action"].as_str().ok_or("需要操作名")?;
            let value = args["params"].clone();
            if !value.is_object() {
                return Err("params 须为对象".into());
            }
            // 协作方法也注册进 action 操作表（远程助理经 action 调用 collab_*）。
            let result = if name.starts_with("collab_") || name.starts_with("update_") {
                Box::pin(route(app, name, value, caller.clone())).await?
            } else {
                actions(app, Some(name), value).await?
            };
            let _ = app.emit("paired-action", name);
            Ok(result)
        }
        _ => Err("未知配对操作".into()),
    }
}
fn field<T: DeserializeOwned>(value: &Value, key: &str) -> Result<T, String> {
    serde_json::from_value(value[key].clone()).map_err(|_| format!("请检查 {key} 参数"))
}
fn encode<T: Serialize>(value: T) -> Result<Value, String> {
    serde_json::to_value(value).map_err(|_| "无法编码操作结果".into())
}
fn param_optional(action: &str, name: &str) -> bool {
    matches!(
        (action, name),
        ("retry_generation", "channel_id" | "model")
            | (
                "dispatch_subtask",
                "channel_id"
                    | "model"
                    | "expert_id"
                    | "skill_ids"
                    | "connector_ids"
                    | "library_item_ids"
            )
            | ("set_connector_policy", "tool" | "enabled")
            | ("set_skill_enabled", "agent")
            | ("import_local_expert", "previous")
            | ("search_library_hits", "limit")
            | ("import_library_item", "path" | "project_id")
    )
}
fn param_type(action: &str, name: &str) -> &'static str {
    match (action, name) {
        ("query_experts", "query") => "object",
        ("save_references", "value") | ("export_bibtex", "value") => "array",
        ("citation_target", "value") => "object",
        ("p1_action", "value") => "any",
        _ => match name {
            "task_id" | "parent_task_id" | "message_index" | "limit" | "index" | "x" | "y"
            | "run_at_ms" => "integer",
            "enabled" | "pinned" | "archived" | "passed" | "selected" | "header" => "boolean",
            "skill_ids" | "connector_ids" | "library_item_ids" | "rows" | "bytes" => "array",
            "args" | "config" | "draft" | "expert" | "selection" | "team" => "object",
            "value" => "any",
            _ => "string",
        },
    }
}
fn param_meta(action: &str, name: &str) -> Value {
    json!({
        "name": name,
        "type": param_type(action, name),
        "required": !param_optional(action, name)
    })
}
async fn actions(app: &AppHandle, name: Option<&str>, p: Value) -> Result<Value, String> {
    use super::{
        generation_ipc::*, models_ipc::*, productivity_ipc::*, usage_ipc::*, workbench_ipc::*,
    };
    let s = app.state::<Services>();
    macro_rules! get {
        ($id:ident) => {
            field(&p, stringify!($id))?
        };
    }
    // A single explicit registry supplies both discovery and dispatch. No arbitrary IPC or JS execution.
    macro_rules! registry {($($action:ident($($arg:ident),*) => $body:expr),* $(,)?)=>{{
        match name {
            None=>Ok(json!({"actions":[$(json!({"action":stringify!($action),"permission":crate::assistant::permission_for_action(stringify!($action)),"params":[$(param_meta(stringify!($action),stringify!($arg))),*]})),*],
                "workbench":["search","branch","auto_name","star","sop_team","template_save","template_render","preview","stage","hunk","apply","rollback","plan_create","plan_save_dag","plan_start","plan_pause","plan_approve","plan_replan","knowledge_chunks","knowledge_search","research","translate_prompt","image_generate","estimate","options","terminal","session_export","config_export","config_import","backup","restore_stage","diagnostics"],
                "platform":["voice","autostart","shortcut","notification"]})),
            $(Some(stringify!($action))=>encode($body),)*
            _=>Err("未开放的操作，请先查看 list_actions".into())
        }
    }}}
    registry! {
        session_state()=>session_state(s)?,new_task()=>new_task(s)?,select_task(task_id)=>select_task(get!(task_id),s)?,
        recent_action(action)=>recent_action(get!(action),s)?,pause_task(task_id)=>pause_task(get!(task_id),s)?,resume_task(task_id)=>resume_task(get!(task_id),s)?,cancel_task(task_id)=>cancel_task(get!(task_id),s)?,
        stop_generation(task_id)=>stop_generation(get!(task_id),s)?,compress_context(task_id)=>compress_context(get!(task_id),s)?,
        retry_generation(task_id,channel_id,model)=>{let channel:Option<String>=get!(channel_id);let effort=channel.as_deref().map(control::effort);retry_generation(get!(task_id),channel,get!(model),effort,s)?},
        switch_task_model(task_id,channel_id,model)=>{let channel:String=get!(channel_id);let effort=control::effort(&channel);switch_task_model(get!(task_id),channel,get!(model),Some(effort),s)?},
        dispatch_subtask(parent_task_id,prompt,channel_id,model,expert_id,skill_ids,connector_ids,library_item_ids)=>{let channel:Option<String>=get!(channel_id);let effort=channel.as_deref().map(control::effort);dispatch_subtask(get!(parent_task_id),get!(prompt),channel,get!(model),effort,None,get!(expert_id),get!(skill_ids),get!(connector_ids),get!(library_item_ids),s)?},
        verdict(task_id,passed,reason)=>{let reason:String=get!(reason);if reason.trim().is_empty()||reason.chars().count()>2000{return Err("请填写验收理由".into())}s.session.set_verdict(get!(task_id),get!(passed),&reason,"paired-assistant")?},
        rename_task(task_id,title)=>rename_task(get!(task_id),get!(title),s)?,pin_task(task_id,pinned)=>pin_task(get!(task_id),get!(pinned),s)?,archive_task(task_id,archived)=>archive_task(get!(task_id),get!(archived),s)?,delete_task(task_id)=>delete_task(get!(task_id),s)?,rollback_task(task_id,message_index)=>rollback_task(get!(task_id),get!(message_index),s)?,
        preferences()=>preferences(s)?.portable(),
        set_preference(key,value)=>{let key:String=get!(key);let mut prefs=preferences(s.clone())?;match key.as_str(){
            "appearance"=>prefs.appearance=get!(value),"text_size"=>prefs.text_size=get!(value),"send_shortcut"=>prefs.send_shortcut=get!(value),"timeout_seconds"=>prefs.timeout_seconds=get!(value),"show_quick_actions"=>prefs.show_quick_actions=get!(value),_=>return Err("未知偏好".into())}
            prefs.validate()?;let theme=match prefs.appearance.as_str(){"dark"=>Some(tauri::Theme::Dark),"light"=>Some(tauri::Theme::Light),_=>None};app.get_webview_window("main").ok_or("主窗口不可用")?.set_theme(theme).map_err(|_|"设置外观失败")?;s.executor.models.settings.save(prefs)?.portable()},
        set_channel_enabled(channel_id,enabled)=>{let id:String=get!(channel_id);let mut prefs=preferences(s.clone())?;
            if !s.executor.models.snapshot()?.channels.iter().any(|c|c.id==id){return Err("未知模型通道".into())}
            prefs.channels.entry(id).or_default().enabled=get!(enabled);s.executor.models.settings.save(prefs)?;discover_models(s).await?},
        set_default_model(channel_id,model)=>{let c:String=get!(channel_id);let m:String=get!(model);let e=control::effort(&c);s.executor.models.validate(&c,&m,Some(&e))?;let mut v=preferences(s.clone())?;v.default_channel=c;v.default_model=m;v.default_effort=Some(e);s.executor.models.settings.save(v)?.portable()},
        model_registry()=>model_registry(s)?,discover_models()=>discover_models(s).await?,
        test_model_connection(channel_id,model)=>{let c:String=get!(channel_id);let e=control::effort(&c);test_model_connection(c,get!(model),Some(e),s)?},
        magpie_state()=>magpie_state(s)?,import_magpie(config_json)=>import_magpie(get!(config_json),s).await?,verify_magpie()=>verify_magpie(s).await?,
        usage_snapshot()=>usage_snapshot(s)?,refresh_usage()=>refresh_usage(s).await?,
        ecosystem()=>s.eco.snapshot()?,set_ecosystem_selection(expert_id,skill_ids,connector_ids)=>set_ecosystem_selection(get!(expert_id),get!(skill_ids),get!(connector_ids),s)?,
        skill_library()=>skill_library(s)?,set_skill_enabled(skill_id,agent,enabled)=>set_skill_enabled(get!(skill_id),get!(agent),get!(enabled),s)?,select_agent_skill(skill_id,agent,selected)=>select_agent_skill(get!(skill_id),get!(agent),get!(selected),s)?,
        install_skill_file(filename,bytes)=>install_skill_file(get!(filename),get!(bytes),s).await?,install_skill_git(url,subdirectory)=>install_skill_git(get!(url),get!(subdirectory),s).await?,install_skill_path(path)=>install_skill_path(get!(path),s).await?,update_all_skills()=>update_all_skills(s).await?,uninstall_skill(skill_id,force)=>uninstall_skill(get!(skill_id),get!(force),s)?,
        query_experts(query)=>query_experts(get!(query),s)?,expert_detail(expert_id)=>expert_detail(get!(expert_id),s)?,expert_sample()=>experts_ipc::expert_sample(),summon_expert(expert_id)=>summon_expert(get!(expert_id),s).await?,select_expert(expert_id)=>select_expert(get!(expert_id),s)?,
        scan_local_experts(root)=>experts_ipc::scan_local_experts(get!(root),s).await?,preview_local_expert(directory,persona)=>experts_ipc::preview_local_expert(get!(directory),get!(persona),s).await?,import_local_expert(directory,persona,sha256,previous)=>experts_ipc::import_local_expert(get!(directory),get!(persona),get!(sha256),get!(previous),s).await?,
        import_expert(filename,bytes)=>import_expert(get!(filename),get!(bytes),s)?,import_expert_path(path)=>import_expert_path(get!(path),s)?,save_expert(expert)=>save_expert(get!(expert),s)?,delete_expert(expert_id)=>delete_expert(get!(expert_id),s)?,export_expert(expert_id)=>export_expert(get!(expert_id),s)?,export_expert_file(expert_id,path)=>export_expert_file(get!(expert_id),get!(path),s)?,save_expert_team(team)=>save_expert_team(get!(team),s)?,delete_expert_team(team_id)=>delete_expert_team(get!(team_id),s)?,start_expert_team(team,goal)=>start_expert_team(get!(team),get!(goal),s).await?,
        connector_directory()=>connector_directory(s)?,save_connector(config)=>save_connector(get!(config),s).await?,connect_connector(connector_id)=>connect_connector(get!(connector_id),s).await?,disconnect_connector(connector_id)=>disconnect_connector(get!(connector_id),s).await?,delete_connector(connector_id)=>delete_connector(get!(connector_id),s).await?,
        set_connector_policy(scope,key,connector_id,tool,enabled)=>set_connector_policy(get!(scope),get!(key),get!(connector_id),get!(tool),get!(enabled),s)?,call_connector_tool(connector_id,tool,args)=>call_connector_tool(get!(connector_id),get!(tool),get!(args),None,s).await?,
        probe_filesystem(path)=>probe_filesystem(get!(path),s)?,list_library(query)=>list_library(get!(query),s)?,search_library_hits(query,limit)=>{let limit:Option<usize>=get!(limit);search_library_hits(get!(query),limit,s)?},import_library_item(name,text,path,project_id)=>{let path:Option<String>=get!(path);let project_id:Option<String>=get!(project_id);import_library_item(get!(name),get!(text),path,project_id,s)?},delete_library_item(item_id)=>delete_library_item(get!(item_id),s)?,
        list_scheduled_tasks()=>list_scheduled_tasks(s)?,add_scheduled_task(prompt,timezone,run_at_ms,selection,library_item_ids)=>add_scheduled_task(get!(prompt),get!(timezone),get!(run_at_ms),get!(selection),get!(library_item_ids),s)?,set_scheduled_task_enabled(schedule_id,enabled)=>set_scheduled_task_enabled(get!(schedule_id),get!(enabled),s)?,delete_scheduled_task(schedule_id)=>delete_scheduled_task(get!(schedule_id),s)?,
        artifact_list()=>serde_json::to_value(s.artifacts.list()?).map_err(|_|"无法编码产物列表")?,
        artifact_read(artifact_id)=>{let id:String=get!(artifact_id);serde_json::to_value(s.artifacts.get(&id)?).map_err(|_|"无法编码产物")?},
        artifact_create(title,kind,content,note)=>{let title:String=get!(title);let kind:String=get!(kind);let content:String=get!(content);let note:String=get!(note);serde_json::to_value(s.artifacts.create(&kind,&title,"助理",None,&content,&note,"助理")?).map_err(|_|"无法编码产物")?},
        artifact_update(artifact_id,content,note)=>{let id:String=get!(artifact_id);let content:String=get!(content);let note:String=get!(note);serde_json::to_value(s.artifacts.save_version(&id,&content,&note,"助理",None)?).map_err(|_|"无法编码产物")?},
        p1_state()=>p1_state(s)?,p1_action(action,value)=>p1_action(get!(action),get!(value),s).await?,p1_platform(action,enabled)=>p1_platform(get!(action),get!(enabled),s).await?,
        read_document(name,base64)=>read_document(get!(name),get!(base64)).await?,generate_document(format,draft)=>generate_document(get!(format),get!(draft)).await?,edit_document(name,base64,from,to)=>edit_document(get!(name),get!(base64),get!(from),get!(to)).await?,analyze_data(rows,x,y,kind,header)=>analyze_data(get!(rows),get!(x),get!(y),get!(kind),get!(header))?,
        search_references(query,kind)=>search_references(get!(query),get!(kind)).await?,fetch_source(url)=>fetch_source(get!(url)).await?,saved_references()=>saved_references(s)?,save_references(value)=>save_references(get!(value),s)?,export_bibtex(value)=>export_bibtex(get!(value)),citation_target(value,index)=>citation_target(get!(value),get!(index))?,provider_presets()=>provider_presets(),verify_provider_model(id,model)=>verify_provider_model(get!(id),get!(model),s).await?,prepare_image(name,base64)=>prepare_image(get!(name),get!(base64))?,save_generated_file(name,base64)=>save_generated_file(get!(name),get!(base64),s)?,open_source_url(url)=>open_source_url(get!(url)).await?,
        update_status()=>update_status(app.state()),check_update()=>check_update(app.clone(),app.state()).await?,download_update()=>download_update(app.clone(),app.state()).await?,install_update()=>install_update(app.clone(),app.state()).await?,
    }
}
