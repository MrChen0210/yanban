//! Task 18 agent page + computer control + voice IPC.
//!
//! Every option in this module is backed by a real effect: settings are saved
//! through the shared preference store, the blocklist lives in SQLite, screen
//! capture and input injection call Win32, speech recognition/synthesis use the
//! installed Windows offline engines, and voice-model downloads are resumable
//! HTTP transfers with size/SHA-256 validation.
use crate::Services;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;
use tauri::{Emitter, Manager};
use yanban_core::control::{
    control_mode_label, is_dangerous_action, BlockedApp, ControlBlocklist, ControlTarget, CONTROL_COMPONENT_VERSION, CONTROL_MODES,
};

static CONTROL_STOP: AtomicBool = AtomicBool::new(false);
static CONFIRM_SEQUENCE: AtomicU64 = AtomicU64::new(1);

pub(crate) fn control_stopped() -> bool {
    CONTROL_STOP.load(Ordering::SeqCst)
}

#[tauri::command]
pub fn control_stream_stop() -> bool {
    CONTROL_STOP.store(true, Ordering::SeqCst);
    crate::control_native::set_control_session(false);
    crate::control_stream::stop_stream();
    release_modifiers();
    true
}

#[derive(Clone, Debug)]
struct PendingAction {
    action: String,
    args: Value,
    reason: String,
}

fn pending_store() -> &'static Mutex<HashMap<String, PendingAction>> {
    static STORE: OnceLock<Mutex<HashMap<String, PendingAction>>> = OnceLock::new();
    STORE.get_or_init(|| Mutex::new(HashMap::new()))
}

fn team_run_map() -> &'static Mutex<HashMap<u64, u64>> {
    static MAP: OnceLock<Mutex<HashMap<u64, u64>>> = OnceLock::new();
    MAP.get_or_init(|| Mutex::new(HashMap::new()))
}

pub fn register_team_run(task_id: u64, run_id: u64) {
    if let Ok(mut map) = team_run_map().lock() { map.insert(task_id, run_id); }
}

pub fn lookup_team_run(task_id: u64) -> Option<u64> {
    team_run_map().lock().ok().and_then(|map| map.get(&task_id).copied())
}

#[derive(Clone, Debug, Serialize)]
pub struct ControlStatus {
    pub enabled: bool,
    pub authorized: bool,
    pub mode: String,
    pub mode_label: String,
    pub modes: Vec<ModeOption>,
    pub component_version: String,
    pub blocklist_count: usize,
    pub screen_width: i32,
    pub screen_height: i32,
    pub capture_engine: String,
    pub tree_engine: String,
    pub paused: bool,
    pub owner_input_events: u64,
    pub injected_input_events: u64,
    pub annotation_count: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct ModeOption {
    pub id: String,
    pub label: String,
}

fn control_modes() -> Vec<ModeOption> {
    CONTROL_MODES.iter().map(|mode| ModeOption { id: (*mode).into(), label: control_mode_label(mode).into() }).collect()
}

fn save_preferences(mut settings: yanban_core::settings::Settings, services: &tauri::State<'_, Services>, window: &tauri::Window) -> Result<yanban_core::settings::Settings, String> {
    settings.validate()?;
    crate::models_ipc::save_preferences(settings, services.clone(), window.clone())
}

#[tauri::command]
pub fn agent_control_status(services: tauri::State<'_, Services>) -> Result<ControlStatus, String> {
    let prefs = services.executor.models.settings.get()?;
    let (width, height) = screen_size();
    let annotation = crate::control_native::annotations_state();
    Ok(ControlStatus {
        enabled: prefs.agent_control,
        authorized: prefs.agent_control_authorized,
        mode: prefs.agent_control_mode.clone(),
        mode_label: control_mode_label(&prefs.agent_control_mode).into(),
        modes: control_modes(),
        component_version: CONTROL_COMPONENT_VERSION.into(),
        blocklist_count: services.control_blocklist.count()?,
        screen_width: width,
        screen_height: height,
        capture_engine: "windows_graphics_capture（失败时明示回退 GDI）".into(),
        tree_engine: "UI Automation（失败时明示回退 Win32）".into(),
        paused: crate::control_native::is_paused(),
        owner_input_events: crate::control_native::OWNER_INPUT_EVENTS.load(std::sync::atomic::Ordering::Relaxed),
        injected_input_events: crate::control_native::INJECTED_INPUT_EVENTS.load(std::sync::atomic::Ordering::Relaxed),
        annotation_count: annotation["active"].as_u64().unwrap_or(0),
    })
}

#[tauri::command]
pub fn control_tool_available(services: tauri::State<'_, Services>) -> Result<bool, String> {
    let prefs = services.executor.models.settings.get()?;
    Ok(prefs.agent_control && prefs.agent_control_authorized)
}

#[tauri::command]
pub fn control_pause_status() -> Value {
    crate::control_native::pause_status()
}

#[tauri::command]
pub fn control_resume() -> Value {
    crate::control_native::resume();
    crate::control_native::pause_status()
}

#[tauri::command]
pub fn control_pause() -> Value {
    crate::control_native::pause_manual();
    crate::control_native::pause_status()
}

#[tauri::command]
pub fn agent_control_authorize(enabled: bool, window: tauri::Window, services: tauri::State<'_, Services>) -> Result<ControlStatus, String> {
    let mut prefs = services.executor.models.settings.get()?;
    prefs.agent_control = enabled;
    prefs.agent_control_authorized = enabled;
    save_preferences(prefs, &services, &window)?;
    if enabled {
        CONTROL_STOP.store(false, Ordering::SeqCst);
        crate::control_native::set_control_session(true);
        crate::control_native::spawn_owner_input_watcher(services.app.clone());
        crate::control_stream::start_stream(services.app.clone());
    } else {
        crate::control_native::set_control_session(false);
        crate::control_stream::stop_stream();
    }
    agent_control_status(services)
}

#[tauri::command]
pub fn agent_control_set_mode(mode: String, window: tauri::Window, services: tauri::State<'_, Services>) -> Result<ControlStatus, String> {
    if !CONTROL_MODES.contains(&mode.as_str()) { return Err("电脑操控模式无效".into()); }
    let mut prefs = services.executor.models.settings.get()?;
    prefs.agent_control_mode = mode;
    save_preferences(prefs, &services, &window)?;
    agent_control_status(services)
}

#[tauri::command]
pub fn control_stop(services: tauri::State<'_, Services>) -> Result<(), String> {
    CONTROL_STOP.store(true, Ordering::SeqCst);
    crate::control_native::set_control_session(false);
    crate::control_stream::stop_stream();
    release_modifiers();
    let _ = services.app.emit("yanban://control/stopped", json!({ "reason": "manual" }));
    Ok(())
}

#[tauri::command]
pub fn control_clear_stop(services: tauri::State<'_, Services>) -> Result<(), String> {
    CONTROL_STOP.store(false, Ordering::SeqCst);
    crate::control_native::resume();
    let prefs = services.executor.models.settings.get()?;
    if prefs.agent_control && prefs.agent_control_authorized {
        crate::control_native::set_control_session(true);
        crate::control_stream::start_stream(services.app.clone());
    }
    Ok(())
}

#[tauri::command]
pub fn control_annotate(x: i32, y: i32, radius: i32, label: Option<String>, ttl_ms: Option<u64>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    ensure_control(&services)?;
    let mode = services.executor.models.settings.get()?.agent_control_mode;
    if !matches!(mode.as_str(), "plan_only" | "explain") {
        return Err("只有「只规划」或「只讲解画圈」模式会显示屏幕标注".into());
    }
    if crate::control_native::is_paused() { return Err("用户已接管鼠标键盘，操控已暂停".into()); }
    crate::control_native::annotate(x, y, radius, label.as_deref().unwrap_or(""), ttl_ms.unwrap_or(6000))
}

#[tauri::command]
pub fn control_annotation_state() -> Value {
    crate::control_native::annotations_state()
}

#[tauri::command]
pub fn control_annotation_clear() -> Value {
    crate::control_native::clear_annotations();
    crate::control_native::annotations_state()
}

/// B26 voice-command pipeline. The text here is exactly the recognizer output
/// (or the typed fallback entered in the same voice composer), so the entry
/// point matches the microphone path. Commands execute through the same
/// control actions and safety gates as model tool calls.
#[tauri::command]
pub fn control_voice_command(text: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let prefs = services.executor.models.settings.get()?;
    if !prefs.agent_control || !prefs.agent_control_authorized {
        return Ok(json!({ "handled": false, "reason": "电脑操控开关已关闭，控制工具不可用" }));
    }
    if CONTROL_STOP.load(Ordering::SeqCst) {
        return Err("电脑操控已停止（Esc 全停）".into());
    }
    if crate::control_native::is_paused() {
        return Err("用户已接管鼠标键盘，电脑操控已暂停".into());
    }
    let mode = prefs.agent_control_mode;
    if matches!(mode.as_str(), "plan_only" | "explain") {
        return Ok(json!({ "handled": false, "plan_only": true, "reason": if mode == "plan_only" { "只规划模式不执行操作" } else { "只讲解模式不执行操作" } }));
    }
    let mut remaining = text.trim().to_string();
    if remaining.is_empty() { return Ok(json!({ "handled": false, "reason": "语音文本为空" })); }
    let mut steps: Vec<Value> = Vec::new();
    let mut launched = false;
    for keyword in ["打开记事本", "启动记事本", "打开notepad", "启动notepad"] {
        if let Some(index) = remaining.to_lowercase().find(keyword) {
            let result = run_control_action(&services, "launch", &json!({ "target": "notepad.exe" }))?;
            steps.push(json!({ "step": "launch", "result": result }));
            launched = true;
            remaining = format!("{}{}", &remaining[..index], &remaining[index + keyword.len()..]);
            break;
        }
    }
    if launched {
        std::thread::sleep(Duration::from_millis(1200));
        let title = list_windows()?.into_iter().find(|window| window.title.to_lowercase().contains("记事本") || window.title.to_lowercase().contains("notepad")).map(|window| window.title).unwrap_or_else(|| "记事本".into());
        if mode == "full" {
            let _ = run_control_action(&services, "focus", &json!({ "title": title }));
        }
        steps.push(json!({ "step": "focus", "title": title }));
    }
    let type_keywords = ["输入", "打字", "写下", "键入"];
    if let Some((index, keyword)) = type_keywords.iter().find_map(|keyword| remaining.find(keyword).map(|index| (index, *keyword))) {
        let rest = remaining[index + keyword.len()..].to_string();
        let end = ["然后保存到", "然后保存", "并保存到", "并保存", "保存到", "保存"]
            .iter()
            .filter_map(|marker| rest.find(marker))
            .min()
            .unwrap_or(rest.len());
        let content = rest[..end].trim().trim_matches(|ch| matches!(ch, '，' | ',' | '。' | '.' | '；' | ';' | ' ')).to_string();
        if !content.is_empty() {
            if is_dangerous_action("type", &content) {
                let token = format!("ctl-{}", CONFIRM_SEQUENCE.fetch_add(1, Ordering::SeqCst));
                let reason = "发送、删除、付款或密码输入前必须由用户确认".to_string();
                pending_store().lock().map_err(|_| "确认状态不可用")?.insert(token.clone(), PendingAction { action: "type".into(), args: json!({ "text": content }), reason: reason.clone() });
                return Ok(json!({ "handled": true, "status": "confirmation_required", "token": token, "reason": reason, "steps": steps }));
            }
            let result = run_control_action(&services, "type", &json!({ "text": content, "title": "记事本" }))?;
            steps.push(json!({ "step": "type", "text": content, "result": result }));
        }
    }
    let save_index = ["保存到", "保存为", "另存为"].iter().find_map(|marker| remaining.find(marker).map(|index| (index, *marker)));
    if let Some((index, marker)) = save_index {
        let mut target = remaining[index + marker.len()..].trim().trim_matches(|ch| matches!(ch, '，' | ',' | '。' | '.' | ' ')).to_string();
        if target.is_empty() { return Err("保存命令缺少目标路径".into()); }
        if target.chars().any(char::is_control) || target.contains("..") { return Err("保存路径无效".into()); }
        if mode != "full" { return Err("后台模式不能操作保存对话框，请切换到「真鼠标键盘」模式".into()); }
        let title = list_windows()?.into_iter().find(|window| window.title.to_lowercase().contains("记事本") || window.title.to_lowercase().contains("notepad")).map(|window| window.title).ok_or("没有找到记事本窗口")?;
        run_control_action(&services, "focus", &json!({ "title": title }))?;
        std::thread::sleep(Duration::from_millis(300));
        send_key_combo("ctrl+s")?;
        std::thread::sleep(Duration::from_millis(1200));
        let target_path = PathBuf::from(&target);
        if let Some(parent) = target_path.parent() { let _ = std::fs::create_dir_all(parent); }
        type_text(&target)?;
        std::thread::sleep(Duration::from_millis(300));
        send_key_combo("enter")?;
        std::thread::sleep(Duration::from_millis(1200));
        if !target_path.is_file() {
            send_key_combo("enter")?;
            std::thread::sleep(Duration::from_millis(1000));
        }
        if !target_path.is_file() { return Err(format!("保存后没有找到文件：{target}")); }
        steps.push(json!({ "step": "save", "path": target, "exists": true, "bytes": std::fs::metadata(&target_path).map(|meta| meta.len()).unwrap_or(0) }));
    } else if remaining.contains("保存") {
        if mode != "full" { return Err("后台模式不能操作保存对话框，请切换到「真鼠标键盘」模式".into()); }
        send_key_combo("ctrl+s")?;
        std::thread::sleep(Duration::from_millis(1000));
        send_key_combo("enter")?;
        steps.push(json!({ "step": "save", "path": "", "dialog": "已按保存快捷键并确认" }));
    }
    Ok(json!({ "handled": !steps.is_empty(), "mode": mode, "steps": steps }))
}

#[tauri::command]
pub fn control_blocklist_list(services: tauri::State<'_, Services>) -> Result<Vec<BlockedApp>, String> {
    services.control_blocklist.list()
}

#[tauri::command]
pub fn control_blocklist_add(app_name: String, exe_path: String, services: tauri::State<'_, Services>) -> Result<BlockedApp, String> {
    services.control_blocklist.add(&app_name, &exe_path, yanban_core::task6::now_ms())
}

#[tauri::command]
pub fn control_blocklist_remove(id: i64, services: tauri::State<'_, Services>) -> Result<bool, String> {
    services.control_blocklist.remove(id)
}

#[tauri::command]
pub async fn control_pick_exe() -> Result<String, String> {
    tauri::async_runtime::spawn_blocking(pick_executable)
        .await
        .map_err(|error| format!("文件选择器异常：{error}"))?
}

#[tauri::command]
pub fn control_windows() -> Result<Vec<ControlTarget>, String> { list_windows() }

#[tauri::command]
pub fn control_foreground() -> Result<ControlTarget, String> { foreground_window() }

#[tauri::command]
pub fn control_screenshot(services: tauri::State<'_, Services>) -> Result<Value, String> {
    ensure_control(&services)?;
    let path = services.data_dir.join("control").join(format!("screen-{}.png", yanban_core::task6::now_ms()));
    if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建截图目录")?; }
    let (width, height, engine, fallback_reason) = crate::control_native::capture_screen_png(&path)?;
    Ok(json!({ "path": path.display().to_string(), "width": width, "height": height, "engine": engine, "fallback_reason": fallback_reason }))
}

#[tauri::command]
pub fn control_window_tree(title: String) -> Result<Value, String> {
    crate::control_native::window_tree_uia(&title)
}

#[tauri::command]
pub fn control_execute(action: String, args: Option<Value>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let args = args.unwrap_or_else(|| json!({}));
    execute_control_request(&services, &action, &args)
}

pub(crate) fn execute_control_request(services: &Services, action: &str, args: &Value) -> Result<Value, String> {
    ensure_control_ref(services)?;
    if let Some(blocked) = blocked_target_for_ref(services, action, args)? {
        return Err(format!("已禁止研伴操作「{}」（{}），本次请求被拒绝", blocked.app_name, blocked.exe_path));
    }
    let text = args.to_string();
    if is_dangerous_action(action, &text) {
        let token = format!("ctl-{}", CONFIRM_SEQUENCE.fetch_add(1, Ordering::SeqCst));
        let reason = if action == "type" || action == "key" { "发送、删除、付款或密码输入前必须由用户确认" } else { "该操作属于危险动作，需要用户确认" };
        pending_store().lock().map_err(|_| "确认状态不可用")?.insert(token.clone(), PendingAction { action: action.to_string(), args: args.clone(), reason: reason.into() });
        return Ok(json!({ "status": "confirmation_required", "token": token, "reason": reason }));
    }
    Ok(json!({ "status": "done", "result": run_control_action(services, action, args)? }))
}

#[tauri::command]
pub fn control_confirm(token: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    ensure_control(&services)?;
    let pending = pending_store().lock().map_err(|_| "确认状态不可用")?.remove(&token).ok_or("确认已失效，请重新发起")?;
    Ok(json!({ "status": "done", "result": run_control_action(&services, &pending.action, &pending.args)? }))
}

#[tauri::command]
pub fn control_cancel(token: String) -> Result<bool, String> {
    Ok(pending_store().lock().map_err(|_| "确认状态不可用")?.remove(&token).is_some())
}

#[tauri::command]
pub fn control_pending_count() -> Result<usize, String> {
    Ok(pending_store().lock().map_err(|_| "确认状态不可用")?.len())
}

fn ensure_control(services: &tauri::State<'_, Services>) -> Result<(), String> {
    ensure_control_ref(services)
}

fn ensure_control_ref(services: &Services) -> Result<(), String> {
    let prefs = services.executor.models.settings.get()?;
    if !prefs.agent_control || !prefs.agent_control_authorized {
        return Err("电脑应用操控未开启或尚未完成系统授权确认".into());
    }
    if CONTROL_STOP.load(Ordering::SeqCst) {
        return Err("电脑操控已停止（Esc 全停），请重新开始后再试".into());
    }
    if crate::control_native::is_paused() {
        return Err("用户已接管鼠标键盘，电脑操控已暂停；恢复后才会继续执行".into());
    }
    Ok(())
}

fn blocked_target_for(services: &tauri::State<'_, Services>, action: &str, args: &Value) -> Result<Option<BlockedApp>, String> {
    blocked_target_for_ref(services, action, args)
}

fn blocked_target_for_ref(services: &Services, action: &str, args: &Value) -> Result<Option<BlockedApp>, String> {
    let app_name = args["app_name"].as_str().or_else(|| args["app"].as_str()).unwrap_or("");
    let exe_path = args["exe_path"].as_str().unwrap_or("");
    let mut title = args["title"].as_str().unwrap_or("").to_string();
    if matches!(action, "type" | "key" | "click" | "scroll" | "drag" | "move") && title.is_empty() {
        if let Ok(foreground) = foreground_window() { title = foreground.title; }
    }
    services.control_blocklist.find_match(app_name, exe_path, &title)
}

fn run_control_action(services: &Services, action: &str, args: &Value) -> Result<Value, String> {
    if CONTROL_STOP.load(Ordering::SeqCst) { return Err("电脑操控已停止（Esc 全停）".into()); }
    if crate::control_native::is_paused() { return Err("用户已接管鼠标键盘，电脑操控已暂停；恢复后才会继续执行".into()); }
    let mode = services.executor.models.settings.get()?.agent_control_mode;
    let read_only = matches!(action, "screenshot" | "windows" | "tree" | "annotation_state");
    if matches!(mode.as_str(), "plan_only" | "explain") && !read_only && action != "annotate" {
        return Err(if mode == "plan_only" {
            "当前为「只规划」模式：只指出位置和规划步骤，不执行任何操作".into()
        } else {
            "当前为「只讲解画圈」模式：只讲解并标注，不执行任何操作".into()
        });
    }
    match action {
        "launch" => {
            let target = args["target"].as_str().or_else(|| args["exe_path"].as_str()).ok_or("缺少要启动的应用")?;
            let path = resolve_executable(target)?;
            if let Some(blocked) = services.control_blocklist.find_match("", &path, "")? {
                return Err(format!("已禁止研伴操作「{}」，本次启动请求被拒绝", blocked.app_name));
            }
            std::process::Command::new(&path).spawn().map_err(|error| format!("启动应用失败：{error}"))?;
            Ok(json!({ "launched": path, "mode": mode }))
        }
        "focus" => {
            let title = args["title"].as_str().ok_or("缺少窗口标题")?;
            let target = list_windows()?.into_iter().find(|window| window.title.to_lowercase().contains(&title.to_lowercase())).ok_or("没有找到匹配的窗口")?;
            if let Some(blocked) = services.control_blocklist.find_match("", &target.exe_path, &target.title)? {
                return Err(format!("已禁止研伴操作「{}」，本次聚焦请求被拒绝", blocked.app_name));
            }
            if mode == "background" {
                return Ok(json!({ "focused": target.title, "foreground": false, "mode": "background", "note": "后台模式不抢占前台，后续按键/点击直接投递到该窗口" }));
            }
            focus_window(&target)?;
            Ok(json!({ "focused": target.title, "foreground": true, "mode": mode }))
        }
        "type" => {
            let text = args["text"].as_str().ok_or("缺少要输入的文字")?;
            if text.chars().count() > 20_000 { return Err("输入文字过长".into()); }
            if mode == "background" {
                let title = args["title"].as_str().map(str::to_string).or_else(|| foreground_window().ok().map(|window| window.title)).ok_or("后台模式需要指定目标窗口标题")?;
                if let Some(blocked) = services.control_blocklist.find_match("", "", &title)? {
                    return Err(format!("已禁止研伴操作「{}」，本次输入被拒绝", blocked.app_name));
                }
                crate::control_native::background_type(&title, text)?;
                return Ok(json!({ "typed_chars": text.chars().count(), "mode": "background", "window": title, "foreground": false }));
            }
            type_text(text)?;
            Ok(json!({ "typed_chars": text.chars().count(), "mode": "full" }))
        }
        "key" => {
            let keys = args["keys"].as_str().ok_or("缺少按键")?;
            if mode == "background" {
                let title = args["title"].as_str().map(str::to_string).or_else(|| foreground_window().ok().map(|window| window.title)).ok_or("后台模式需要指定目标窗口标题")?;
                if let Some(blocked) = services.control_blocklist.find_match("", "", &title)? {
                    return Err(format!("已禁止研伴操作「{}」，本次按键被拒绝", blocked.app_name));
                }
                crate::control_native::background_key(&title, keys)?;
                return Ok(json!({ "keys": keys, "mode": "background", "window": title }));
            }
            send_key_combo(keys)?;
            Ok(json!({ "keys": keys, "mode": "full" }))
        }
        "click" => {
            let x = args["x"].as_i64().ok_or("缺少 x")? as i32;
            let y = args["y"].as_i64().ok_or("缺少 y")? as i32;
            let button = args["button"].as_str().unwrap_or("left");
            let count = args["count"].as_i64().unwrap_or(1).clamp(1, 3) as usize;
            if mode == "background" {
                let title = args["title"].as_str().map(str::to_string).or_else(|| foreground_window().ok().map(|window| window.title)).ok_or("后台模式需要指定目标窗口标题")?;
                if let Some(blocked) = services.control_blocklist.find_match("", "", &title)? {
                    return Err(format!("已禁止研伴操作「{}」，本次点击被拒绝", blocked.app_name));
                }
                for _ in 0..count { crate::control_native::background_click(&title, x, y, button)?; }
                return Ok(json!({ "clicked": [x, y], "button": button, "count": count, "mode": "background", "window": title, "coords": "client" }));
            }
            for _ in 0..count { click_at(x, y, button)?; }
            Ok(json!({ "clicked": [x, y], "button": button, "count": count, "mode": "full", "coords": "screen" }))
        }
        "move" => {
            let x = args["x"].as_i64().ok_or("缺少 x")? as i32;
            let y = args["y"].as_i64().ok_or("缺少 y")? as i32;
            if mode == "background" {
                return Ok(json!({ "moved": [x, y], "mode": "background", "note": "后台模式不移动物理鼠标" }));
            }
            move_mouse(x, y)?;
            Ok(json!({ "moved": [x, y], "mode": "full" }))
        }
        "drag" => {
            let x1 = args["x1"].as_i64().ok_or("缺少 x1")? as i32;
            let y1 = args["y1"].as_i64().ok_or("缺少 y1")? as i32;
            let x2 = args["x2"].as_i64().ok_or("缺少 x2")? as i32;
            let y2 = args["y2"].as_i64().ok_or("缺少 y2")? as i32;
            if mode == "background" {
                return Err("后台模式不支持拖动，请切换到「真鼠标键盘」模式".into());
            }
            drag_mouse(x1, y1, x2, y2)?;
            Ok(json!({ "dragged": [x1, y1, x2, y2], "mode": "full" }))
        }
        "scroll" => {
            let delta = args["delta"].as_i64().unwrap_or(0) as i32;
            if mode == "background" {
                let title = args["title"].as_str().map(str::to_string).or_else(|| foreground_window().ok().map(|window| window.title)).ok_or("后台模式需要指定目标窗口标题")?;
                if let Some(blocked) = services.control_blocklist.find_match("", "", &title)? {
                    return Err(format!("已禁止研伴操作「{}」，本次滚动被拒绝", blocked.app_name));
                }
                crate::control_native::background_scroll(&title, delta)?;
                return Ok(json!({ "delta": delta, "mode": "background", "window": title }));
            }
            scroll(delta)?;
            Ok(json!({ "delta": delta, "mode": "full" }))
        }
        "annotate" => {
            let x = args["x"].as_i64().ok_or("缺少标注 x")? as i32;
            let y = args["y"].as_i64().ok_or("缺少标注 y")? as i32;
            let radius = args["radius"].as_i64().unwrap_or(80) as i32;
            crate::control_native::annotate(x, y, radius, args["label"].as_str().unwrap_or(""), args["ttl_ms"].as_u64().unwrap_or(6000))
        }
        "annotation_state" => Ok(crate::control_native::annotations_state()),
        "annotation_clear" => {
            crate::control_native::clear_annotations();
            Ok(crate::control_native::annotations_state())
        }
        "screenshot" => {
            let path = services.data_dir.join("control").join(format!("screen-{}.png", yanban_core::task6::now_ms()));
            if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建截图目录")?; }
            let (width, height, engine, fallback_reason) = crate::control_native::capture_screen_png(&path)?;
            Ok(json!({ "path": path.display().to_string(), "width": width, "height": height, "engine": engine, "fallback_reason": fallback_reason }))
        }
        "windows" => Ok(json!({ "windows": list_windows()? })),
        "tree" => {
            let title = args["title"].as_str().unwrap_or("");
            crate::control_native::window_tree_uia(title)
        }
        _ => Err(format!("未知电脑操控动作：{action}")),
    }
}

pub fn spawn_control_watcher(app: tauri::AppHandle) {
    crate::control_native::spawn_owner_input_watcher(app.clone());
    std::thread::spawn(move || loop {
        if is_escape_pressed() {
            if !CONTROL_STOP.swap(true, Ordering::SeqCst) {
                release_modifiers();
                crate::control_native::set_control_session(false);
                crate::control_stream::stop_stream();
                let _ = app.emit("yanban://control/stopped", json!({ "reason": "escape" }));
            }
            while is_escape_pressed() { std::thread::sleep(Duration::from_millis(80)); }
        }
        std::thread::sleep(Duration::from_millis(60));
    });
}

/* ---------- context usage ring / panel ---------- */

#[tauri::command]
pub fn context_detail(task_id: u64, services: tauri::State<'_, Services>) -> Result<yanban_core::generation::ContextBreakdown, String> {
    let mut detail = services.session.context_detail(task_id)?;
    if let Ok(snapshot) = services.session.thread(task_id) {
        if let Ok(registry) = services.executor.models.snapshot() {
            if let Some(channel) = registry.channels.iter().find(|channel| channel.id == snapshot.task.channel_id) {
                if let Some(model) = channel.models.iter().find(|model| model.id == snapshot.task.model) {
                    detail.window_tokens = model.context_window.map(|window| window as usize);
                }
            }
        }
    }
    if detail.window_tokens.is_none() {
        if let Ok(snapshot) = services.session.thread(task_id) {
            detail.window_tokens = yanban_core::task20::known_context_window(&snapshot.task.model);
        }
    }
    detail.extended = false; detail.extended_available = false;
    Ok(detail)
}

#[tauri::command]
pub fn context_extended_set(task_id: u64, enabled: bool, services: tauri::State<'_, Services>) -> Result<yanban_core::session_store::Snapshot, String> {
    services.session.set_context_extended(task_id, enabled)
}

#[tauri::command]
pub async fn context_compact(task_id: u64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    compact_task(&services, task_id).await
}

pub async fn compact_task(services: &Services, task_id: u64) -> Result<Value, String> {
    let (before, total, lines) = services.session.compaction_source(task_id)?;
    let thread = services.session.thread(task_id)?;
    if before == 0 || lines.len() < 2 {
        return Err("暂无可压缩的较早消息，至少保留最近4条完整消息".into());
    }
    let mut source = String::new();
    for (role, text) in lines {
        let part: String = text.chars().take(1800).collect();
        source.push_str(&format!("{role}：{part}\n"));
        if source.chars().count() > 24_000 { source.push_str("（其余早期消息已省略）\n"); break; }
    }
    let system = "你是研伴的上下文压缩器。把旧对话压缩成可供模型继续工作的摘要，必须保留结论、决定、文件引用、未完成事项和用户明确偏好；不要编造。只输出摘要正文。";
    let prompt = format!("请压缩以下较早对话（当前共 {total} 条消息，压缩前 {before} 条）：\n\n{source}");
    let summary = services.executor.complete_prompt_for(&thread.task.channel_id, &thread.task.model, system, &prompt).await?;
    let summary = summary.trim();
    if summary.is_empty() { return Err("模型返回空摘要".into()); }
    let snapshot = services.session.apply_compaction(task_id, before, summary.to_string())?;
    let _ = services.app.emit("yanban://context/compacted", json!({ "task_id": task_id, "before": before, "summary": summary }));
    Ok(json!({ "task_id": task_id, "before": before, "summary": summary, "snapshot": snapshot }))
}

#[tauri::command]
pub fn context_compaction_get(task_id: u64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let thread = services.session.thread(task_id)?;
    let detail = services.session.context_detail(task_id)?;
    Ok(json!({
        "task_id": task_id,
        "compacted_summary": detail.compacted_summary,
        "compacted_count": detail.compacted_count,
        "messages": thread.messages.len(),
    }))
}

/* ---------- B23 team management ---------- */

#[tauri::command]
pub fn agent_team_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let prefs = services.executor.models.settings.get()?;
    Ok(json!({
        "enabled": prefs.agent_team,
        "complex_rule": "复杂任务（多文件/多步骤）由总控模型拆出≥2个子任务时自动走编排；专家团任务不受影响。",
        "runs": services.orchestration.list_runs().len(),
    }))
}

#[tauri::command]
pub async fn agent_team_cancel(task_id: u64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let run_id = crate::agents::lookup_team_run(task_id);
    crate::agents::request_team_cancel(task_id);
    let mut killed = 0usize;
    if let Some(run_id) = run_id {
        if let Ok(run) = services.orchestration.get_run(run_id) {
            for task in run.tasks.iter().filter(|task| task.status.is_active()) {
                if services.orchestration.kill_task(run_id, &task.id).is_ok() { killed += 1; }
            }
        }
    }
    let _ = services.app.emit("yanban://agent/team-plan", json!({ "task_id": task_id, "cancelled": true }));
    Ok(json!({ "cancelled": true, "killed_tasks": killed }))
}

/* ---------- B25 scope copy ---------- */

#[tauri::command]
pub fn agent_search_scope(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let prefs = services.executor.models.settings.get()?;
    let cards = services.eco.connectors.view("default", "1")?.cards;
    let connected = cards.iter().filter(|card| card.status == yanban_core::connectors::Status::Connected).map(|card| card.entry.name.clone()).collect::<Vec<_>>();
    Ok(json!({
        "enabled": prefs.agent_search,
        "scope": "本地知识库、资料库与当前已连接的连接器",
        "connected": connected,
        "privacy": "本地索引只保存在本机、不出本机；连接器内容按该连接器的授权范围访问。",
        "skipped_rule": "未连接的来源会被跳过并标注原因。",
    }))
}

/* ---------- B40/B41 voice ---------- */

#[derive(Clone, Debug, Serialize)]
pub struct VoicePresetView {
    pub id: String,
    pub label: String,
    pub description: String,
    pub installed_voice: String,
    pub available: bool,
}

#[derive(Clone, Debug, Serialize)]
pub struct VoiceStatus {
    pub mode: String,
    pub voice_id: String,
    pub rate: f64,
    pub presets: Vec<VoicePresetView>,
    pub installed_voices: Vec<String>,
    pub recognition_available: bool,
    pub recognition_names: Vec<String>,
    pub recognition_engine: String,
    pub recognition_note: String,
    pub tts_engine: String,
    pub tts_engine_note: String,
    pub model: yanban_core::voice_model::VoiceModelStatus,
    pub default_voice_label: String,
}

fn powershell(script: &str) -> std::process::Command {
    let mut command = std::process::Command::new("powershell");
    command.args(["-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script]);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    command
}

// Installed SAPI voices/recognizers do not change while the app runs; cache
// the PowerShell enumeration per process instead of re-running it on every
// voice_status call (settings open, voice open, each voice_set).
fn sapi_voices() -> Vec<String> {
    static CACHE: std::sync::OnceLock<Vec<String>> = std::sync::OnceLock::new();
    CACHE.get_or_init(|| {
        let output = powershell("Add-Type -AssemblyName System.Speech; $s=New-Object System.Speech.Synthesis.SpeechSynthesizer; $s.GetInstalledVoices() | ForEach-Object { $_.VoiceInfo.Name }; $s.Dispose()").output();
        match output {
            Ok(output) => String::from_utf8_lossy(&output.stdout).lines().map(str::trim).filter(|line| !line.is_empty()).map(str::to_string).collect(),
            Err(_) => Vec::new(),
        }
    }).clone()
}

fn recognition_names() -> Vec<String> {
    static CACHE: std::sync::OnceLock<Vec<String>> = std::sync::OnceLock::new();
    CACHE.get_or_init(|| {
        let output = powershell("Add-Type -AssemblyName System.Speech; [System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers() | ForEach-Object { $_.Name }").output();
        match output {
            Ok(output) => String::from_utf8_lossy(&output.stdout).lines().map(str::trim).filter(|line| !line.is_empty()).map(str::to_string).collect(),
            Err(_) => Vec::new(),
        }
    }).clone()
}

fn has_cjk(text: &str) -> bool {
    text.chars().any(|ch| ('\u{4e00}'..='\u{9fff}').contains(&ch))
}

fn voice_for_preset(preset: &str, voices: &[String], text: &str) -> String {
    let zh = voices.iter().find(|voice| voice.to_lowercase().contains("huihui") || voice.to_lowercase().contains("chinese") || voice.to_lowercase().contains("zh")).cloned();
    let en = voices.iter().find(|voice| voice.to_lowercase().contains("zira") || voice.to_lowercase().contains("english")).cloned();
    if has_cjk(text) {
        return zh.or_else(|| voices.first().cloned()).unwrap_or_default();
    }
    match preset {
        "english_female" => en.or_else(|| zh.clone()).or_else(|| voices.first().cloned()).unwrap_or_default(),
        _ => zh.or_else(|| voices.first().cloned()).unwrap_or_default(),
    }
}

#[tauri::command]
pub fn voice_status(services: tauri::State<'_, Services>) -> Result<VoiceStatus, String> {
    let prefs = services.executor.models.settings.get()?;
    let voices = sapi_voices();
    let recognition = recognition_names();
    let presets = yanban_core::agent_page::VOICE_PRESETS.iter().map(|preset| {
        let installed = voice_for_preset(preset.id, &voices, "");
        VoicePresetView { id: preset.id.into(), label: preset.label.into(), description: preset.description.into(), available: !installed.is_empty(), installed_voice: installed }
    }).collect();
    let mut model = services.voice_model.status();
    let (cli, cli_note) = crate::voice_engine::find_cli(&services.data_dir);
    let (tts_engine, tts_engine_note) = if model.ready && cli.is_some() {
        ("voxcpm2".to_string(), format!("VoxCPM2 本地推理（{}，离线合成）", crate::voice_engine::ENGINE_NAME))
    } else if model.ready {
        ("unavailable".to_string(), cli_note)
    } else {
        ("sapi_fallback".to_string(), "VoxCPM2 模型未下载，当前回退 Windows 系统语音（SAPI）；下载模型并安装推理引擎后使用本地 VoxCPM2".to_string())
    };
    model.engine_note = tts_engine_note.clone();
    let recognition_engine = if recognition.is_empty() {
        "未检测到系统语音识别".to_string()
    } else {
        "Windows 系统语音识别（离线）".to_string()
    };
    let recognition_note = if recognition.is_empty() {
        "本机没有可用的系统语音识别组件；可使用打字兜底。".to_string()
    } else {
        format!("实测可用：{}；已选择系统识别，不需要额外下载 Whisper 小模型。", recognition.join("、"))
    };
    Ok(VoiceStatus {
        mode: prefs.voice_mode,
        voice_id: prefs.voice_voice_id,
        rate: prefs.voice_rate,
        presets,
        installed_voices: voices,
        recognition_available: !recognition.is_empty(),
        recognition_names: recognition,
        recognition_engine,
        recognition_note,
        tts_engine,
        tts_engine_note,
        model,
        default_voice_label: "VoxCPM2 · 生活静姐".into(),
    })
}

#[tauri::command]
pub fn voice_set(mode: Option<String>, voice_id: Option<String>, rate: Option<f64>, window: tauri::Window, services: tauri::State<'_, Services>) -> Result<VoiceStatus, String> {
    let mut prefs = services.executor.models.settings.get()?;
    if let Some(mode) = mode {
        if !["hands", "ptt"].contains(&mode.as_str()) { return Err("语音说话方式无效".into()); }
        prefs.voice_mode = mode;
    }
    if let Some(voice_id) = voice_id {
        if yanban_core::agent_page::voice_preset(&voice_id).is_none() { return Err("语音音色不存在".into()); }
        prefs.voice_voice_id = voice_id;
    }
    if let Some(rate) = rate {
        if !yanban_core::agent_page::VOICE_RATES.contains(&rate) { return Err("语音语速仅支持 0.75/1/1.25/1.5".into()); }
        prefs.voice_rate = rate;
    }
    save_preferences(prefs, &services, &window)?;
    voice_status(services)
}

#[derive(Serialize)]
pub struct TtsResult {
    pub path: String,
    pub base64: String,
    pub mime: String,
    pub size: usize,
    pub voice: String,
    pub rate: f64,
    pub engine: String,
    pub engine_note: String,
    pub duration_ms: u64,
}

#[tauri::command]
pub fn voice_tts(text: String, services: tauri::State<'_, Services>) -> Result<TtsResult, String> {
    let prefs = services.executor.models.settings.get()?;
    synthesize(&services, &text, &prefs.voice_voice_id, prefs.voice_rate)
}

#[tauri::command]
pub fn voice_preview(text: Option<String>, services: tauri::State<'_, Services>) -> Result<TtsResult, String> {
    let prefs = services.executor.models.settings.get()?;
    let text = text.unwrap_or_else(|| "你好，我在。今天想聊点什么？".into());
    synthesize(&services, &text, &prefs.voice_voice_id, prefs.voice_rate)
}

fn run_sapi_synthesis(text: &str, voice: &str, rate_step: i32, out: &Path) -> Result<(), String> {
    let dir = out.parent().ok_or("语音输出目录无效")?;
    std::fs::create_dir_all(dir).map_err(|_| "无法创建语音目录")?;
    let script = dir.join("tts.ps1");
    let script_text = "Add-Type -AssemblyName System.Speech\n$s=New-Object System.Speech.Synthesis.SpeechSynthesizer\nif($env:YANBAN_TTS_VOICE){try{$s.SelectVoice($env:YANBAN_TTS_VOICE)}catch{}}\n$s.Rate=[int]$env:YANBAN_TTS_RATE\n$s.SetOutputToWaveFile($env:YANBAN_TTS_OUT)\n$s.Speak($env:YANBAN_TTS_TEXT)\n$s.Dispose()\n";
    if !script.is_file() { std::fs::write(&script, script_text).map_err(|_| "无法准备语音合成脚本")?; }
    let mut command = powershell(&format!("& '{}'", script.display()));
    command.env("YANBAN_TTS_TEXT", text).env("YANBAN_TTS_VOICE", voice).env("YANBAN_TTS_RATE", rate_step.to_string()).env("YANBAN_TTS_OUT", out);
    let output = command.output().map_err(|_| "无法启动系统语音合成")?;
    if !output.status.success() || !out.is_file() {
        let error = String::from_utf8_lossy(&output.stderr);
        return Err(format!("语音合成失败：{}", error.trim().chars().take(200).collect::<String>()));
    }
    Ok(())
}

fn synthesize(services: &tauri::State<'_, Services>, text: &str, preset: &str, rate: f64) -> Result<TtsResult, String> {
    let text = text.trim();
    if text.is_empty() { return Err("没有可合成的文字".into()); }
    if text.chars().count() > 2000 { return Err("单次语音合成最多 2000 字".into()); }
    let model = services.voice_model.status();
    if model.ready {
        let (cli, cli_note) = crate::voice_engine::find_cli(&services.data_dir);
        let Some(cli) = cli else { return Err(cli_note); };
        return synthesize_voxcpm(services, &cli, &model, text, preset, rate);
    }
    let voices = sapi_voices();
    if voices.is_empty() { return Err("本机没有可用的离线语音".into()); }
    let mut voice = voice_for_preset(preset, &voices, text);
    let rate_step = match rate { 0.75 => -3, 1.0 => 0, 1.25 => 2, 1.5 => 4, _ => 0 };
    let dir = services.data_dir.join("voice");
    let out = dir.join(format!("tts-{}.wav", yanban_core::task6::now_ms()));
    run_sapi_synthesis(text, &voice, rate_step, &out)?;
    let mut bytes = std::fs::read(&out).map_err(|_| "无法读取合成音频")?;
    if bytes.len() < 2000 {
        let fallback = voice_for_preset("life_jiejie", &voices, text);
        if !fallback.is_empty() && fallback != voice {
            voice = fallback;
            run_sapi_synthesis(text, &voice, rate_step, &out)?;
            bytes = std::fs::read(&out).map_err(|_| "无法读取合成音频")?;
        }
    }
    if bytes.len() < 2000 { return Err("系统语音合成返回空音频（音色可能不支持该语言）".into()); }
    use base64::Engine;
    let encoded = base64::engine::general_purpose::STANDARD.encode(&bytes);
    let duration_ms = crate::voice_engine::parse_wav_bytes(&bytes).map(|audio| (audio.pcm.len() as u64 * 1000) / audio.sample_rate.max(1) as u64).unwrap_or(0);
    Ok(TtsResult {
        path: out.display().to_string(),
        base64: encoded,
        mime: "audio/wav".into(),
        size: bytes.len(),
        voice,
        rate,
        engine: "sapi_fallback".to_string(),
        engine_note: "VoxCPM2 模型未下载，实际使用 Windows 系统语音（SAPI）".to_string(),
        duration_ms,
    })
}

fn synthesize_voxcpm(
    services: &tauri::State<'_, Services>,
    cli: &Path,
    model: &yanban_core::voice_model::VoiceModelStatus,
    text: &str,
    preset: &str,
    rate: f64,
) -> Result<TtsResult, String> {
    let dir = services.data_dir.join("voice-models");
    let base = model.files.iter().find(|file| file.id == "baselm").map(|file| dir.join(&file.file_name)).ok_or("VoxCPM2 BaseLM 模型文件缺失")?;
    let acoustic = model.files.iter().find(|file| file.id == "acoustic").map(|file| dir.join(&file.file_name)).ok_or("VoxCPM2 Acoustic 模型文件缺失")?;
    if !base.is_file() || !acoustic.is_file() { return Err("VoxCPM2 模型文件不完整，请重新下载".into()); }
    let out = services.data_dir.join("voice").join(format!("voxcpm-{}.wav", yanban_core::task6::now_ms()));
    if let Some(parent) = out.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建语音目录")?; }
    let seed = crate::voice_engine::seed_for_preset(preset);
    let mut last_error = String::new();
    let mut audio = None;
    for attempt in 0..2 {
        let attempt_seed = seed.wrapping_add(attempt * 1000);
        if let Err(error) = crate::voice_engine::run_cli(cli, &base, &acoustic, text, &out, attempt_seed, Duration::from_secs(900)) {
            last_error = error;
            continue;
        }
        let parsed = match crate::voice_engine::parse_wav(&out) { Ok(audio) => audio, Err(error) => { last_error = error; continue; } };
        let parsed = crate::voice_engine::trim_silence(parsed);
        if !crate::voice_engine::plausible_duration(&parsed, text) {
            last_error = format!("VoxCPM2 输出时长异常（{} 秒）", parsed.pcm.len() as f64 / parsed.sample_rate.max(1) as f64);
            continue;
        }
        match crate::voice_engine::normalize(parsed) {
            Ok(normalized) => { audio = Some(normalized); break; }
            Err(error) => { last_error = error; }
        }
    }
    let Some(audio) = audio else { return Err(if last_error.is_empty() { "VoxCPM2 推理没有产生可用音频".into() } else { last_error }); };
    let audio = crate::voice_engine::stretch(&audio, rate)?;
    crate::voice_engine::write_wav(&out, &audio)?;
    let bytes = std::fs::read(&out).map_err(|_| "无法读取合成音频")?;
    if bytes.len() < 2000 { return Err("VoxCPM2 合成返回空音频".into()); }
    use base64::Engine;
    let encoded = base64::engine::general_purpose::STANDARD.encode(&bytes);
    let label = yanban_core::agent_page::voice_preset(preset).map(|preset| preset.label.to_string()).unwrap_or_else(|| "生活静姐".into());
    let duration_ms = (audio.pcm.len() as u64 * 1000) / audio.sample_rate.max(1) as u64;
    Ok(TtsResult {
        path: out.display().to_string(),
        base64: encoded,
        mime: "audio/wav".into(),
        size: bytes.len(),
        voice: format!("VoxCPM2 · {label}"),
        rate,
        engine: "voxcpm2".to_string(),
        engine_note: format!("VoxCPM2 本地推理（{}，离线合成）", crate::voice_engine::ENGINE_NAME),
        duration_ms,
    })
}

#[derive(Default)]
pub struct SttState {
    child: Mutex<Option<std::process::Child>>,
    generation: AtomicU64,
}

impl SttState {
    pub fn new() -> Self { Self::default() }
}

#[cfg(windows)]
fn has_microphone() -> bool {
    unsafe { windows_sys::Win32::Media::Audio::waveInGetNumDevs() > 0 }
}
#[cfg(not(windows))]
fn has_microphone() -> bool { false }

#[tauri::command]
pub fn voice_stt_start(app: tauri::AppHandle, state: tauri::State<'_, Arc<SttState>>) -> Result<Value, String> {
    if !has_microphone() {
        let reason = "未检测到麦克风或音频输入设备；可在下方打字继续";
        let _ = app.emit("yanban://voice/stt", json!({ "status": "error", "reason": reason }));
        return Err(reason.into());
    }
    let mut slot = state.child.lock().map_err(|_| "语音识别状态不可用")?;
    if slot.as_mut().is_some_and(|child| child.try_wait().ok().flatten().is_none()) {
        return Ok(json!({ "running": true }));
    }
    let generation = state.generation.fetch_add(1, Ordering::SeqCst) + 1;
    let script = "Add-Type -AssemblyName System.Speech\n[Console]::OutputEncoding=[Text.Encoding]::UTF8\n$rec=New-Object System.Speech.Recognition.SpeechRecognitionEngine\n$rec.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))\n$rec.SetInputToDefaultAudioDevice()\n$rec.add_SpeechHypothesized({param($s,$e) if($e.Result -and $e.Result.Text){[Console]::Out.WriteLine('PARTIAL:'+[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($e.Result.Text)));[Console]::Out.Flush()}})\n$rec.add_SpeechRecognized({param($s,$e) if($e.Result -and $e.Result.Text){[Console]::Out.WriteLine('RESULT:'+[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($e.Result.Text)));[Console]::Out.Flush()}})\n[Console]::Out.WriteLine('READY')\n[Console]::Out.Flush()\n$rec.RecognizeAsync([System.Speech.Recognition.RecognizeMode]::Multiple)\nwhile($true){Start-Sleep -Milliseconds 100}\n";
    let mut command = powershell(script);
    command.stdout(std::process::Stdio::piped()).stderr(std::process::Stdio::piped());
    let mut child = command.spawn().map_err(|_| "无法启动系统语音识别")?;
    let stdout = child.stdout.take();
    let stderr = child.stderr.take();
    *slot = Some(child);
    drop(slot);
    let app_stdout = app.clone();
    if let Some(stdout) = stdout {
        std::thread::spawn(move || {
            use std::io::BufRead;
            let reader = std::io::BufReader::new(stdout);
            for line in reader.lines().map_while(Result::ok) {
                let line = line.trim().to_string();
                if line == "READY" { let _ = app_stdout.emit("yanban://voice/stt", json!({ "status": "ready" })); }
                else if let Some(encoded) = line.strip_prefix("PARTIAL:") {
                    use base64::Engine;
                    if let Ok(bytes) = base64::engine::general_purpose::STANDARD.decode(encoded) {
                        if let Ok(text) = String::from_utf8(bytes) {
                            let _ = app_stdout.emit("yanban://voice/stt", json!({ "status": "partial", "text": text, "engine": "windows_system", "partial": true }));
                        }
                    }
                }
                else if let Some(encoded) = line.strip_prefix("RESULT:") {
                    use base64::Engine;
                    if let Ok(bytes) = base64::engine::general_purpose::STANDARD.decode(encoded) {
                        if let Ok(text) = String::from_utf8(bytes) {
                            let _ = app_stdout.emit("yanban://voice/stt", json!({ "status": "result", "text": text, "engine": "windows_system" }));
                        }
                    }
                }
            }
            let _ = app_stdout.emit("yanban://voice/stt", json!({ "status": "ended", "generation": generation }));
        });
    }
    let app_stderr = app.clone();
    if let Some(stderr) = stderr {
        std::thread::spawn(move || {
            use std::io::Read;
            let mut reader = stderr;
            let mut text = String::new();
            let _ = reader.read_to_string(&mut text);
            let lower = text.to_lowercase();
            let reason = if lower.contains("no audio") || lower.contains("default audio") || lower.contains("audio device") || lower.contains("0x80004005") {
                "未检测到麦克风或音频输入设备；可在下方打字继续".to_string()
            } else {
                format!("系统语音识别不可用：{}", text.trim().chars().take(200).collect::<String>())
            };
            let _ = app_stderr.emit("yanban://voice/stt", json!({ "status": "error", "reason": reason }));
        });
    }
    Ok(json!({ "running": true, "generation": generation }))
}

#[tauri::command]
pub fn voice_stt_stop(state: tauri::State<'_, Arc<SttState>>) -> Result<bool, String> {
    let mut slot = state.child.lock().map_err(|_| "语音识别状态不可用")?;
    if let Some(mut child) = slot.take() {
        let _ = child.kill();
        let _ = child.wait();
        Ok(true)
    } else { Ok(false) }
}

#[tauri::command]
pub fn voice_stt_transcribe(path: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let path = PathBuf::from(path);
    let text = crate::voice_engine::transcribe_wav(&path, Duration::from_secs(180))?;
    let _ = services.app.emit("yanban://voice/stt", json!({ "status": "result", "text": text, "engine": "windows_system", "source": "wav" }));
    Ok(json!({ "text": text, "engine": "windows_system", "recognition": "Windows 系统语音识别（离线）", "source": path.display().to_string() }))
}

#[tauri::command]
pub fn voice_engine_info(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let model = services.voice_model.status();
    let (cli, note) = crate::voice_engine::find_cli(&services.data_dir);
    let recognition = recognition_names();
    Ok(json!({
        "recognition_engine": if recognition.is_empty() { "none" } else { "windows_system" },
        "recognition_names": recognition,
        "recognition_note": if recognition.is_empty() { "未检测到系统语音识别组件" } else { "已实测选择 Windows 系统语音识别，无需下载 Whisper 小模型" },
        "tts_engine": if model.ready && cli.is_some() { "voxcpm2" } else { "sapi_fallback" },
        "voxcpm2_ready": model.ready,
        "voxcpm2_cli": cli.map(|path| path.display().to_string()).unwrap_or_default(),
        "voxcpm2_cli_note": note,
        "engine": crate::voice_engine::ENGINE_NAME,
    }))
}

#[tauri::command]
pub fn voice_open_mic_settings() -> Result<(), String> {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        std::process::Command::new("cmd")
            .args(["/C", "start", "", "ms-settings:privacy-microphone"])
            .creation_flags(0x08000000)
            .spawn()
            .map_err(|error| format!("无法打开系统麦克风设置：{error}"))?;
        Ok(())
    }
    #[cfg(not(windows))]
    { Err("仅支持 Windows".into()) }
}

#[tauri::command]
pub fn voice_model_status(services: tauri::State<'_, Services>) -> Result<yanban_core::voice_model::VoiceModelStatus, String> {
    let mut status = services.voice_model.status();
    let (cli, note) = crate::voice_engine::find_cli(&services.data_dir);
    status.engine_note = if status.ready && cli.is_some() {
        format!("VoxCPM2 本地推理（{}，离线合成）", crate::voice_engine::ENGINE_NAME)
    } else if status.ready {
        note
    } else {
        "VoxCPM2 模型未下载，当前回退 Windows 系统语音（SAPI）；下载模型并安装推理引擎后使用本地 VoxCPM2".into()
    };
    Ok(status)
}

#[tauri::command]
pub fn voice_model_download(services: tauri::State<'_, Services>) -> Result<yanban_core::voice_model::VoiceModelStatus, String> {
    services.voice_model.start_download()
}

#[tauri::command]
pub fn voice_model_cancel(services: tauri::State<'_, Services>) -> Result<yanban_core::voice_model::VoiceModelStatus, String> {
    Ok(services.voice_model.cancel())
}

#[tauri::command]
pub fn voice_model_delete(services: tauri::State<'_, Services>) -> Result<yanban_core::voice_model::VoiceModelStatus, String> {
    services.voice_model.delete()
}

/* ---------- Windows implementation ---------- */

#[cfg(windows)]
pub(crate) fn screen_size() -> (i32, i32) {
    use windows_sys::Win32::UI::WindowsAndMessaging::{GetSystemMetrics, SM_CXSCREEN, SM_CYSCREEN};
    unsafe { (GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)) }
}
#[cfg(not(windows))]
pub(crate) fn screen_size() -> (i32, i32) { (0, 0) }

#[cfg(windows)]
pub(crate) fn list_windows() -> Result<Vec<ControlTarget>, String> {
    use windows_sys::Win32::Foundation::{CloseHandle, HWND, LPARAM, TRUE};
    use windows_sys::Win32::System::Threading::{OpenProcess, QueryFullProcessImageNameW, PROCESS_QUERY_LIMITED_INFORMATION};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        EnumWindows, GetWindowTextLengthW, GetWindowTextW, GetWindowThreadProcessId, IsWindowVisible,
    };
    unsafe extern "system" fn callback(hwnd: HWND, lparam: LPARAM) -> i32 {
        if IsWindowVisible(hwnd) == 0 { return TRUE; }
        let length = GetWindowTextLengthW(hwnd);
        if length <= 0 { return TRUE; }
        let mut title = vec![0u16; length as usize + 1];
        let written = GetWindowTextW(hwnd, title.as_mut_ptr(), title.len() as i32);
        if written <= 0 { return TRUE; }
        let title = String::from_utf16_lossy(&title[..written as usize]);
        if title.trim().is_empty() { return TRUE; }
        let mut process_id = 0u32;
        GetWindowThreadProcessId(hwnd, &mut process_id);
        let handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, process_id);
        let mut path_buffer = vec![0u16; 32768];
        let mut path_len = path_buffer.len() as u32;
        let exe_path = if !handle.is_null() {
            let ok = QueryFullProcessImageNameW(handle, 0, path_buffer.as_mut_ptr(), &mut path_len);
            CloseHandle(handle);
            if ok != 0 { String::from_utf16_lossy(&path_buffer[..path_len as usize]) } else { String::new() }
        } else { String::new() };
        let exe_name = exe_path.rsplit(['\\', '/']).next().unwrap_or("").to_string();
        let target = ControlTarget { title, exe_path, exe_name, process_id };
        let list = &mut *(lparam as *mut Vec<ControlTarget>);
        if list.len() < 400 { list.push(target); }
        TRUE
    }
    let mut windows: Vec<ControlTarget> = Vec::new();
    unsafe { EnumWindows(Some(callback), &mut windows as *mut Vec<ControlTarget> as LPARAM); }
    windows.sort_by(|a, b| a.title.to_lowercase().cmp(&b.title.to_lowercase()));
    Ok(windows)
}
#[cfg(not(windows))]
fn list_windows() -> Result<Vec<ControlTarget>, String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
pub(crate) fn foreground_window() -> Result<ControlTarget, String> {
    use windows_sys::Win32::Foundation::{CloseHandle, HWND};
    use windows_sys::Win32::System::Threading::{OpenProcess, QueryFullProcessImageNameW, PROCESS_QUERY_LIMITED_INFORMATION};
    use windows_sys::Win32::UI::WindowsAndMessaging::{GetForegroundWindow, GetWindowTextLengthW, GetWindowTextW, GetWindowThreadProcessId};
    unsafe {
        let hwnd: HWND = GetForegroundWindow();
        if hwnd.is_null() { return Err("没有前台窗口".into()); }
        let length = GetWindowTextLengthW(hwnd);
        let mut title = vec![0u16; length.max(0) as usize + 1];
        let written = GetWindowTextW(hwnd, title.as_mut_ptr(), title.len() as i32);
        let title = String::from_utf16_lossy(&title[..written.max(0) as usize]);
        let mut process_id = 0u32;
        GetWindowThreadProcessId(hwnd, &mut process_id);
        let handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, process_id);
        let mut path_buffer = vec![0u16; 32768];
        let mut path_len = path_buffer.len() as u32;
        let exe_path = if !handle.is_null() {
            let ok = QueryFullProcessImageNameW(handle, 0, path_buffer.as_mut_ptr(), &mut path_len);
            CloseHandle(handle);
            if ok != 0 { String::from_utf16_lossy(&path_buffer[..path_len as usize]) } else { String::new() }
        } else { String::new() };
        let exe_name = exe_path.rsplit(['\\', '/']).next().unwrap_or("").to_string();
        Ok(ControlTarget { title, exe_path, exe_name, process_id })
    }
}
#[cfg(not(windows))]
fn foreground_window() -> Result<ControlTarget, String> { Err("电脑操控仅支持 Windows".into()) }



#[cfg(windows)]
fn resolve_executable(target: &str) -> Result<String, String> {
    let raw = target.trim();
    if raw.is_empty() || raw.chars().any(char::is_control) { return Err("应用路径无效".into()); }
    let direct = PathBuf::from(raw);
    if direct.is_file() { return Ok(direct.display().to_string()); }
    let candidates = if raw.to_lowercase().ends_with(".exe") { vec![raw.to_string()] } else { vec![format!("{raw}.exe"), raw.to_string()] };
    let path_env = std::env::var("PATH").unwrap_or_default();
    for candidate in &candidates {
        for dir in path_env.split(';').filter(|dir| !dir.trim().is_empty()) {
            let path = Path::new(dir).join(candidate);
            if path.is_file() { return Ok(path.display().to_string()); }
        }
    }
    for root in ["C:\\Windows\\System32", "C:\\Windows", "C:\\Program Files", "C:\\Program Files (x86)"] {
        let path = Path::new(root).join(&candidates[0]);
        if path.is_file() { return Ok(path.display().to_string()); }
    }
    Err(format!("找不到可执行文件：{raw}"))
}
#[cfg(not(windows))]
fn resolve_executable(_target: &str) -> Result<String, String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn focus_window(target: &ControlTarget) -> Result<(), String> {
    use windows_sys::Win32::Foundation::{HWND, LPARAM};
    use windows_sys::Win32::System::Threading::{AttachThreadInput, GetCurrentThreadId};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        BringWindowToTop, EnumWindows, GetForegroundWindow, GetWindowThreadProcessId, IsIconic, SwitchToThisWindow,
        SetForegroundWindow, ShowWindow, SW_RESTORE,
    };
    unsafe extern "system" fn find(hwnd: HWND, lparam: LPARAM) -> i32 {
        use windows_sys::Win32::UI::WindowsAndMessaging::{GetWindowTextLengthW, GetWindowTextW};
        let length = GetWindowTextLengthW(hwnd);
        if length > 0 {
            let mut text = vec![0u16; length as usize + 1];
            let written = GetWindowTextW(hwnd, text.as_mut_ptr(), text.len() as i32);
            let value = String::from_utf16_lossy(&text[..written.max(0) as usize]);
            let pair = &mut *(lparam as *mut (String, Option<isize>));
            if value == pair.0 { pair.1 = Some(hwnd as isize); return 0; }
        }
        windows_sys::Win32::Foundation::TRUE
    }
    let mut pair: (String, Option<isize>) = (target.title.clone(), None);
    unsafe { EnumWindows(Some(find), &mut pair as *mut (String, Option<isize>) as LPARAM); }
    let hwnd = pair.1.ok_or("窗口已关闭")? as HWND;
    unsafe {
        if IsIconic(hwnd) != 0 { ShowWindow(hwnd, SW_RESTORE); }
        let foreground = GetForegroundWindow();
        let foreground_thread = if foreground.is_null() { 0 } else { GetWindowThreadProcessId(foreground, std::ptr::null_mut()) };
        let current_thread = GetCurrentThreadId();
        let attached = foreground_thread != 0 && foreground_thread != current_thread && AttachThreadInput(current_thread, foreground_thread, 1) != 0;
        let _ = BringWindowToTop(hwnd);
        SwitchToThisWindow(hwnd, 1);
        let mut focused = SetForegroundWindow(hwnd) != 0 && GetForegroundWindow() == hwnd;
        if attached { AttachThreadInput(current_thread, foreground_thread, 0); }
        if !focused {
            use windows_sys::Win32::UI::Input::KeyboardAndMouse::{keybd_event, KEYEVENTF_KEYUP, VK_MENU};
            keybd_event(VK_MENU as u8, 0, 0, 0);
            focused = SetForegroundWindow(hwnd) != 0 && GetForegroundWindow() == hwnd;
            keybd_event(VK_MENU as u8, 0, KEYEVENTF_KEYUP, 0);
        }
        if !focused { return Err("系统拒绝聚焦该窗口".into()); }
    }
    Ok(())
}
#[cfg(not(windows))]
fn focus_window(_target: &ControlTarget) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn type_text(text: &str) -> Result<(), String> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{SendInput, INPUT, INPUT_KEYBOARD, KEYBDINPUT, KEYEVENTF_KEYUP, KEYEVENTF_UNICODE};
    for unit in text.encode_utf16() {
        let mut down: INPUT = unsafe { std::mem::zeroed() };
        down.r#type = INPUT_KEYBOARD;
        down.Anonymous.ki = KEYBDINPUT { wVk: 0, wScan: unit, dwFlags: KEYEVENTF_UNICODE, time: 0, dwExtraInfo: 0 };
        let mut up = down;
        up.Anonymous.ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
        let inputs = [down, up];
        let sent = unsafe { SendInput(2, inputs.as_ptr(), std::mem::size_of::<INPUT>() as i32) };
        if sent != 2 { return Err("键盘输入被系统拒绝".into()); }
        std::thread::sleep(Duration::from_millis(2));
    }
    Ok(())
}
#[cfg(not(windows))]
fn type_text(_text: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn key_vk(name: &str) -> Option<u16> {
    let lower = name.trim().to_lowercase();
    Some(match lower.as_str() {
        "ctrl" | "control" => 0x11, "shift" => 0x10, "alt" => 0x12, "win" => 0x5B,
        "enter" | "return" => 0x0D, "tab" => 0x09, "esc" | "escape" => 0x1B, "space" => 0x20,
        "backspace" => 0x08, "delete" | "del" => 0x2E, "home" => 0x24, "end" => 0x23,
        "pageup" => 0x21, "pagedown" => 0x22, "up" => 0x26, "down" => 0x28, "left" => 0x25, "right" => 0x27,
        "f1" => 0x70, "f2" => 0x71, "f3" => 0x72, "f4" => 0x73, "f5" => 0x74, "f6" => 0x75,
        "f7" => 0x76, "f8" => 0x77, "f9" => 0x78, "f10" => 0x79, "f11" => 0x7A, "f12" => 0x7B,
        other => {
            let mut chars = other.chars();
            let ch = chars.next()?;
            if chars.next().is_some() { return None; }
            if ch.is_ascii_alphabetic() { ch.to_ascii_uppercase() as u16 }
            else if ch.is_ascii_digit() { ch as u16 }
            else { return None; }
        }
    })
}

#[cfg(windows)]
fn send_key_combo(keys: &str) -> Result<(), String> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{SendInput, INPUT, INPUT_KEYBOARD, KEYBDINPUT, KEYEVENTF_KEYUP};
    let parts = keys.split('+').map(str::trim).filter(|part| !part.is_empty()).collect::<Vec<_>>();
    if parts.is_empty() { return Err("按键为空".into()); }
    let vks = parts.iter().map(|part| key_vk(part).ok_or_else(|| format!("不支持的按键：{part}"))).collect::<Result<Vec<_>, _>>()?;
    let mut press = Vec::new();
    for vk in &vks {
        let mut input: INPUT = unsafe { std::mem::zeroed() };
        input.r#type = INPUT_KEYBOARD;
        input.Anonymous.ki = KEYBDINPUT { wVk: *vk, wScan: 0, dwFlags: 0, time: 0, dwExtraInfo: 0 };
        press.push(input);
    }
    let mut release = Vec::new();
    for vk in vks.iter().rev() {
        let mut input: INPUT = unsafe { std::mem::zeroed() };
        input.r#type = INPUT_KEYBOARD;
        input.Anonymous.ki = KEYBDINPUT { wVk: *vk, wScan: 0, dwFlags: KEYEVENTF_KEYUP, time: 0, dwExtraInfo: 0 };
        release.push(input);
    }
    let sent = unsafe { SendInput(press.len() as u32, press.as_ptr(), std::mem::size_of::<INPUT>() as i32) };
    if sent != press.len() as u32 { return Err("按键注入被系统拒绝".into()); }
    // Keep the key held long enough for the global Esc watcher (60 ms poll)
    // and for real apps that debounce very short synthetic presses.
    std::thread::sleep(Duration::from_millis(80));
    let sent = unsafe { SendInput(release.len() as u32, release.as_ptr(), std::mem::size_of::<INPUT>() as i32) };
    if sent != release.len() as u32 { return Err("按键释放被系统拒绝".into()); }
    Ok(())
}
#[cfg(not(windows))]
fn send_key_combo(_keys: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn move_mouse(x: i32, y: i32) -> Result<(), String> {
    use windows_sys::Win32::UI::WindowsAndMessaging::SetCursorPos;
    unsafe {
        if SetCursorPos(x, y) == 0 { return Err("移动鼠标失败".into()); }
    }
    Ok(())
}
#[cfg(not(windows))]
fn move_mouse(_x: i32, _y: i32) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn drag_mouse(x1: i32, y1: i32, x2: i32, y2: i32) -> Result<(), String> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{SendInput, INPUT, INPUT_MOUSE, MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP, MOUSEINPUT};
    use windows_sys::Win32::UI::WindowsAndMessaging::SetCursorPos;
    unsafe {
        if SetCursorPos(x1, y1) == 0 { return Err("移动鼠标失败".into()); }
        let mut down: INPUT = std::mem::zeroed();
        down.r#type = INPUT_MOUSE;
        down.Anonymous.mi = MOUSEINPUT { dx: 0, dy: 0, mouseData: 0, dwFlags: MOUSEEVENTF_LEFTDOWN, time: 0, dwExtraInfo: 0 };
        if SendInput(1, &down, std::mem::size_of::<INPUT>() as i32) != 1 { return Err("鼠标按下被系统拒绝".into()); }
        let steps = 12;
        for step in 1..=steps {
            let x = x1 + (x2 - x1) * step / steps;
            let y = y1 + (y2 - y1) * step / steps;
            let _ = SetCursorPos(x, y);
            std::thread::sleep(Duration::from_millis(12));
        }
        let mut up: INPUT = std::mem::zeroed();
        up.r#type = INPUT_MOUSE;
        up.Anonymous.mi = MOUSEINPUT { dx: 0, dy: 0, mouseData: 0, dwFlags: MOUSEEVENTF_LEFTUP, time: 0, dwExtraInfo: 0 };
        if SendInput(1, &up, std::mem::size_of::<INPUT>() as i32) != 1 { return Err("鼠标释放被系统拒绝".into()); }
    }
    Ok(())
}
#[cfg(not(windows))]
fn drag_mouse(_x1: i32, _y1: i32, _x2: i32, _y2: i32) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn click_at(x: i32, y: i32, button: &str) -> Result<(), String> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
        SendInput, INPUT, INPUT_MOUSE, MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP, MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP, MOUSEINPUT,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::SetCursorPos;
    unsafe {
        if SetCursorPos(x, y) == 0 { return Err("移动鼠标失败".into()); }
        let (down_flag, up_flag) = if button == "right" { (MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP) } else { (MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP) };
        let mut down: INPUT = std::mem::zeroed();
        down.r#type = INPUT_MOUSE;
        down.Anonymous.mi = MOUSEINPUT { dx: 0, dy: 0, mouseData: 0, dwFlags: down_flag, time: 0, dwExtraInfo: 0 };
        let mut up: INPUT = std::mem::zeroed();
        up.r#type = INPUT_MOUSE;
        up.Anonymous.mi = MOUSEINPUT { dx: 0, dy: 0, mouseData: 0, dwFlags: up_flag, time: 0, dwExtraInfo: 0 };
        let inputs = [down, up];
        if SendInput(2, inputs.as_ptr(), std::mem::size_of::<INPUT>() as i32) != 2 { return Err("鼠标点击被系统拒绝".into()); }
    }
    Ok(())
}
#[cfg(not(windows))]
fn click_at(_x: i32, _y: i32, _button: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn scroll(delta: i32) -> Result<(), String> {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{SendInput, INPUT, INPUT_MOUSE, MOUSEEVENTF_WHEEL, MOUSEINPUT};
    unsafe {
        let mut input: INPUT = std::mem::zeroed();
        input.r#type = INPUT_MOUSE;
        input.Anonymous.mi = MOUSEINPUT { dx: 0, dy: 0, mouseData: delta as u32, dwFlags: MOUSEEVENTF_WHEEL, time: 0, dwExtraInfo: 0 };
        if SendInput(1, &input, std::mem::size_of::<INPUT>() as i32) != 1 { return Err("滚轮输入被系统拒绝".into()); }
    }
    Ok(())
}
#[cfg(not(windows))]
fn scroll(_delta: i32) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
fn release_modifiers() {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{SendInput, INPUT, INPUT_KEYBOARD, KEYBDINPUT, KEYEVENTF_KEYUP};
    for vk in [0x11u16, 0x10, 0x12, 0x5B] {
        unsafe {
            let mut input: INPUT = std::mem::zeroed();
            input.r#type = INPUT_KEYBOARD;
            input.Anonymous.ki = KEYBDINPUT { wVk: vk, wScan: 0, dwFlags: KEYEVENTF_KEYUP, time: 0, dwExtraInfo: 0 };
            SendInput(1, &input, std::mem::size_of::<INPUT>() as i32);
        }
    }
}
#[cfg(not(windows))]
fn release_modifiers() {}

#[cfg(windows)]
fn is_escape_pressed() -> bool {
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{GetAsyncKeyState, VK_ESCAPE};
    unsafe { (GetAsyncKeyState(VK_ESCAPE as i32) & 0x8000u16 as i16) != 0 }
}
#[cfg(not(windows))]
fn is_escape_pressed() -> bool { false }

#[cfg(windows)]
fn pick_executable() -> Result<String, String> {
    use windows_sys::Win32::UI::Controls::Dialogs::{
        GetOpenFileNameW, OFN_EXPLORER, OFN_FILEMUSTEXIST, OFN_NOCHANGEDIR, OFN_PATHMUSTEXIST, OPENFILENAMEW,
    };
    let mut buffer = vec![0u16; 32_768];
    let filter: Vec<u16> = "可执行文件 (*.exe)\0*.exe\0所有文件 (*.*)\0*.*\0\0".encode_utf16().collect();
    let title: Vec<u16> = "选择要禁止研伴操作的应用\0".encode_utf16().collect();
    let mut dialog: OPENFILENAMEW = unsafe { std::mem::zeroed() };
    dialog.lStructSize = std::mem::size_of::<OPENFILENAMEW>() as u32;
    dialog.lpstrFilter = filter.as_ptr();
    dialog.lpstrFile = buffer.as_mut_ptr();
    dialog.nMaxFile = buffer.len() as u32;
    dialog.lpstrTitle = title.as_ptr();
    dialog.Flags = OFN_FILEMUSTEXIST | OFN_PATHMUSTEXIST | OFN_EXPLORER | OFN_NOCHANGEDIR;
    let accepted = unsafe { GetOpenFileNameW(&mut dialog) };
    if accepted == 0 {
        return Err("未选择应用".into());
    }
    let length = buffer.iter().position(|&unit| unit == 0).unwrap_or(buffer.len());
    let path = String::from_utf16_lossy(&buffer[..length]);
    if path.trim().is_empty() { return Err("未选择应用".into()); }
    Ok(path)
}
#[cfg(not(windows))]
fn pick_executable() -> Result<String, String> { Err("电脑操控仅支持 Windows".into()) }

pub fn new_voice_model(data_dir: &Path, app: tauri::AppHandle) -> Arc<yanban_core::voice_model::VoiceModelManager> {
    let sink: yanban_core::voice_model::VoiceProgressSink = Arc::new(move |progress| {
        let _ = app.emit("yanban://voice-model/progress", progress);
    });
    Arc::new(yanban_core::voice_model::VoiceModelManager::new(data_dir.to_path_buf(), Some(sink)))
}

pub fn new_blocklist(data_dir: &Path) -> Result<ControlBlocklist, String> {
    ControlBlocklist::open(&data_dir.join("yanban.db"))
}

/// Model tool bridge for B26. The tool is only exposed while the switch and the
/// explicit system authorization are both on.
pub struct ComputerHost {
    app: tauri::AppHandle,
}

impl ComputerHost {
    pub fn new(app: tauri::AppHandle) -> Self { Self { app } }
}

impl crate::agents::ComputerToolHost for ComputerHost {
    fn available(&self) -> bool {
        let services = self.app.state::<Services>();
        services.executor.models.settings.get().map(|prefs| prefs.agent_control && prefs.agent_control_authorized).unwrap_or(false)
    }
    fn call_tool<'a>(&'a self, _name: &'a str, args: serde_json::Value)
        -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<serde_json::Value, String>> + Send + 'a>>
    {
        let app = self.app.clone();
        Box::pin(async move {
            let services = app.state::<Services>();
            let action = args["action"].as_str().unwrap_or("").to_string();
            if action.is_empty() { return Err("缺少电脑操控动作".into()); }
            run_control_action(&services, &action, &args)
        })
    }
}
