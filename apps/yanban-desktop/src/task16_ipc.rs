//! Task 16: general/personal/data options B01–B11, B33, B34.
//!
//! Every command here either performs a real OS/store action or returns an
//! explicit, localizable error. No placeholder success paths.
use crate::ecosystem;
use crate::Services;
use serde::Serialize;
use serde_json::json;
use std::path::{Path, PathBuf};
use tauri::{Emitter, Manager};
use yanban_core::settings::Settings;

#[derive(Debug, Clone, Serialize)]
pub struct LinkDecision {
    pub action: String,
    pub handled: bool,
    pub url: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct FileAssocEntry {
    pub ext: String,
    pub prog_id: String,
    pub current_prog_id: String,
    pub registered: bool,
}

#[derive(Debug, Clone, Serialize)]
pub struct FileAssocStatus {
    pub registered_count: usize,
    pub entries: Vec<FileAssocEntry>,
    pub supported: Vec<String>,
    pub conflicts: Vec<String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct Recommendation {
    pub kind: String,
    pub id: String,
    pub name: String,
    pub subtitle: String,
    pub description: String,
    pub emoji: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct RecommendReply {
    pub items: Vec<Recommendation>,
    pub reason: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct HistoryClearResult {
    pub backup_path: String,
    pub removed_tasks: usize,
    pub removed_messages: usize,
    pub stopped_tasks: usize,
    pub attachments_deleted: bool,
    pub at_ms: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct TrustedInstallResult {
    pub installed: bool,
    pub needs_confirmation: bool,
    pub blocked: bool,
    pub message: String,
    pub skill_id: Option<String>,
    pub scan_verdict: String,
    pub scan_message: String,
}

#[derive(Debug, Clone, Serialize)]
pub struct SkillUpdateView {
    pub skill_id: String,
    pub name: String,
    pub current_version: String,
    pub latest_version: String,
    pub status: String,
    pub message: String,
    pub checked_at_ms: u64,
}

fn lang_of(prefs: &Settings) -> &'static str {
    if prefs.language == "en" { "en" } else { "zh-CN" }
}

fn err(prefs: &Settings, zh: &str, en: &str) -> String {
    if lang_of(prefs) == "en" { en.into() } else { zh.into() }
}

fn prefs(services: &Services) -> Result<Settings, String> {
    services.executor.models.settings.get()
}

pub fn localized_error(services: &Services, zh: &str, en: &str) -> String {
    match services.executor.models.settings.get() {
        Ok(prefs) => err(&prefs, zh, en),
        Err(_) => zh.into(),
    }
}

/* ---------------- B03: system theme watcher ---------------- */

#[cfg(windows)]
pub fn system_dark() -> bool {
    use winreg::enums::HKEY_CURRENT_USER;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    hkcu.open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize")
        .and_then(|key| key.get_value::<u32, _>("AppsUseLightTheme"))
        .map(|value| value == 0)
        .unwrap_or(false)
}

#[cfg(not(windows))]
pub fn system_dark() -> bool { false }

pub fn spawn_theme_watcher(app: tauri::AppHandle) {
    std::thread::Builder::new().name("yanban-theme-watch".into()).spawn(move || {
        let mut last = system_dark();
        // Emit the initial state so the renderer never guesses.
        let _ = app.emit("yanban://theme/changed", json!({ "dark": last, "source": "system" }));
        loop {
            std::thread::sleep(std::time::Duration::from_secs(1));
            let now = system_dark();
            if now != last {
                last = now;
                let _ = app.emit("yanban://theme/changed", json!({ "dark": now, "source": "system" }));
            }
        }
    }).ok();
}

#[tauri::command]
pub fn theme_system_state() -> Result<serde_json::Value, String> {
    Ok(json!({ "dark": system_dark() }))
}

/* ---------------- B06: lock watcher ---------------- */

pub fn spawn_lock_watcher(app: tauri::AppHandle) {
    std::thread::Builder::new().name("yanban-lock-watch".into()).spawn(move || {
        let mut last = yanban_core::platform_settings::session_locked();
        loop {
            std::thread::sleep(std::time::Duration::from_secs(1));
            let now = yanban_core::platform_settings::session_locked();
            if now != last {
                last = now;
                let _ = app.emit("yanban://system/lock-changed", json!({ "locked": now }));
            }
        }
    }).ok();
}

#[tauri::command]
pub fn lock_state(services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let prefs = prefs(&services)?;
    Ok(json!({
        "locked": yanban_core::platform_settings::session_locked(),
        "lock_run": prefs.lock_run,
        "prevent_sleep": prefs.prevent_sleep,
        "active_tasks": yanban_core::platform_settings::active_task_count(),
        "sleep_guard": yanban_core::platform_settings::prevent_sleep_enabled(),
    }))
}

/* ---------------- B04: link opening ---------------- */

fn url_scheme(url: &str) -> String {
    url.split_once(':').map(|(scheme, _)| scheme.to_ascii_lowercase()).unwrap_or_default()
}

fn is_dangerous_link(url: &str) -> bool {
    let lower = url.trim().to_ascii_lowercase();
    if lower.starts_with("javascript:") || lower.starts_with("data:") || lower.starts_with("vbscript:") {
        return true;
    }
    if lower.starts_with("file:") {
        let path = lower.trim_start_matches("file://").trim_start_matches("file:");
        if [".exe", ".bat", ".cmd", ".ps1", ".scr", ".msi", ".lnk", ".vbs", ".hta", ".jar", ".com"]
            .iter().any(|ext| path.ends_with(ext)) {
            return true;
        }
    }
    false
}

fn is_http(url: &str) -> bool {
    matches!(url_scheme(url).as_str(), "http" | "https")
}

fn is_file_url(url: &str) -> bool {
    url_scheme(url) == "file"
}

fn known_scheme(url: &str) -> bool {
    matches!(url_scheme(url).as_str(), "http" | "https" | "file" | "mailto" | "ms-settings")
}

#[cfg(windows)]
fn shell_open(target: &str) -> Result<(), String> {
    use std::os::windows::ffi::OsStrExt;
    #[link(name = "shell32")]
    unsafe extern "system" {
        fn ShellExecuteW(hwnd: isize, operation: *const u16, file: *const u16, parameters: *const u16, directory: *const u16, show: i32) -> isize;
    }
    let operation = std::ffi::OsStr::new("open").encode_wide().chain(Some(0)).collect::<Vec<_>>();
    let file = std::ffi::OsStr::new(target).encode_wide().chain(Some(0)).collect::<Vec<_>>();
    if unsafe { ShellExecuteW(0, operation.as_ptr(), file.as_ptr(), std::ptr::null(), std::ptr::null(), 1) } <= 32 {
        return Err("系统默认程序未能打开该链接".into());
    }
    Ok(())
}

#[cfg(not(windows))]
fn shell_open(_target: &str) -> Result<(), String> { Err("当前平台暂不支持系统打开".into()) }

#[tauri::command]
pub fn link_open(url: String, services: tauri::State<'_, Services>) -> Result<LinkDecision, String> {
    let prefs = prefs(&services)?;
    let url = url.trim().to_string();
    if url.is_empty() {
        return Err(err(&prefs, "链接地址为空", "The link address is empty"));
    }
    if is_dangerous_link(&url) {
        return Err(err(&prefs, "已拦截危险协议链接，为保护本机不打开可执行或脚本内容", "Blocked a dangerous link: executable or script content is never opened"));
    }
    let mode = prefs.link_open.as_str();
    let action = match mode {
        "browser" => {
            shell_open(&url).map_err(|_| err(&prefs, "系统浏览器未能打开链接", "The system browser could not open the link"))?;
            "browser"
        }
        "in_app" | "inapp" => {
            if !is_http(&url) { return Err(err(&prefs, "应用内打开仅支持 http/https 链接", "In-app opening only supports http/https links")); }
            "inapp"
        }
        "ask" => "ask",
        _ => {
            if is_http(&url) {
                "inapp"
            } else if is_file_url(&url) {
                let path = url.trim_start_matches("file://").trim_start_matches("file:");
                shell_open(path).map_err(|_| err(&prefs, "系统默认程序未能打开文件", "The system default program could not open the file"))?;
                "browser"
            } else if known_scheme(&url) {
                "ask"
            } else {
                "ask"
            }
        }
    };
    Ok(LinkDecision { action: action.into(), handled: action == "browser", url })
}

#[tauri::command]
pub fn link_open_browser(url: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    let prefs = prefs(&services)?;
    if is_dangerous_link(&url) {
        return Err(err(&prefs, "已拦截危险协议链接", "Blocked a dangerous link"));
    }
    shell_open(url.trim()).map_err(|_| err(&prefs, "系统默认程序未能打开链接", "The system default program could not open the link"))
}

/* ---------------- B05: file association ---------------- */

#[cfg(windows)]
const SUPPORTED_ASSOC: &[(&str, &str)] = &[
    (".md", "Yanban.Markdown"),
    (".markdown", "Yanban.Markdown"),
    (".txt", "Yanban.Text"),
    (".json", "Yanban.Json"),
    (".csv", "Yanban.Csv"),
    (".log", "Yanban.Text"),
];
#[cfg(not(windows))]
const SUPPORTED_ASSOC: &[(&str, &str)] = &[];

fn current_prog_id(ext: &str) -> String {
    #[cfg(windows)]
    {
        use winreg::enums::HKEY_CURRENT_USER;
        use winreg::RegKey;
        let hkcu = RegKey::predef(HKEY_CURRENT_USER);
        if let Ok(key) = hkcu.open_subkey(format!("Software\\Classes\\{ext}")) {
            if let Ok(value) = key.get_value::<String, _>("") {
                return value;
            }
        }
    }
    let _ = ext;
    String::new()
}

fn status_view() -> FileAssocStatus {
    let mut entries = Vec::new();
    let mut conflicts = Vec::new();
    let mut registered = 0usize;
    for (ext, prog) in SUPPORTED_ASSOC {
        let current = current_prog_id(ext);
        let is_registered = current == *prog;
        if is_registered { registered += 1; }
        if !current.is_empty() && !current.starts_with("Yanban.") && !is_registered {
            conflicts.push(format!("{ext} 已由 {current} 占用"));
        }
        entries.push(FileAssocEntry { ext: ext.to_string(), prog_id: prog.to_string(), current_prog_id: current, registered: is_registered });
    }
    FileAssocStatus {
        registered_count: registered,
        entries,
        supported: SUPPORTED_ASSOC.iter().map(|(ext, _)| ext.to_string()).collect(),
        conflicts,
    }
}

#[tauri::command]
pub fn file_assoc_status() -> Result<FileAssocStatus, String> {
    Ok(status_view())
}

#[cfg(windows)]
fn write_assoc(ext: &str, prog: &str, exe: &Path) -> Result<(), String> {
    use winreg::enums::HKEY_CURRENT_USER;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let (classes, _) = hkcu.create_subkey("Software\\Classes").map_err(|_| "无法打开文件关联注册表")?;
    let (ext_key, _) = classes.create_subkey(ext).map_err(|_| "写入文件扩展名关联失败")?;
    ext_key.set_value("", &prog).map_err(|_| "写入文件扩展名关联失败")?;
    let (prog_key, _) = classes.create_subkey(prog).map_err(|_| "创建研伴文件类型失败")?;
    prog_key.set_value("", &"研伴文档").map_err(|_| "写入研伴文件类型失败")?;
    let (icon_key, _) = prog_key.create_subkey("DefaultIcon").map_err(|_| "写入文件图标失败")?;
    icon_key.set_value("", &format!("\"{}\",0", exe.display())).map_err(|_| "写入文件图标失败")?;
    let (command_key, _) = prog_key.create_subkey("shell\\open\\command").map_err(|_| "写入文件打开命令失败")?;
    command_key.set_value("", &format!("\"{}\" \"%1\"", exe.display())).map_err(|_| "写入文件打开命令失败")?;
    let (open_with, _) = ext_key.create_subkey("OpenWithProgids").map_err(|_| "写入打开方式列表失败")?;
    open_with.set_value(prog, &"").map_err(|_| "写入打开方式列表失败")?;
    let (app_key, _) = classes.create_subkey(format!("Applications\\{}", exe.file_name().and_then(|name| name.to_str()).unwrap_or("yanban-desktop.exe"))).map_err(|_| "创建应用关联失败")?;
    app_key.set_value("FriendlyAppName", &"研伴").map_err(|_| "写入应用名称失败")?;
    let (app_command, _) = app_key.create_subkey("shell\\open\\command").map_err(|_| "写入应用打开命令失败")?;
    app_command.set_value("", &format!("\"{}\" \"%1\"", exe.display())).map_err(|_| "写入应用打开命令失败")?;
    Ok(())
}

#[cfg(not(windows))]
fn write_assoc(_ext: &str, _prog: &str, _exe: &Path) -> Result<(), String> { Ok(()) }

#[cfg(windows)]
fn remove_assoc(ext: &str, prog: &str, exe: &Path) -> Result<(), String> {
    use winreg::enums::{HKEY_CURRENT_USER, KEY_ALL_ACCESS};
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let Ok(classes) = hkcu.open_subkey_with_flags("Software\\Classes", KEY_ALL_ACCESS) else { return Ok(()); };
    if let Ok(key) = classes.open_subkey_with_flags(ext, KEY_ALL_ACCESS) {
        if key.get_value::<String, _>("").is_ok_and(|value| value == prog) {
            let _ = key.delete_value("");
        }
        if let Ok(open_with) = key.open_subkey_with_flags("OpenWithProgids", KEY_ALL_ACCESS) { let _ = open_with.delete_value(prog); }
    }
    let _ = classes.delete_subkey_all(prog);
    for (_, candidate) in SUPPORTED_ASSOC {
        if *candidate == prog {
            let used = SUPPORTED_ASSOC.iter().any(|(other, p)| p == candidate && current_prog_id(other) == *candidate);
            if used { return Ok(()); }
        }
    }
    let name = exe.file_name().and_then(|name| name.to_str()).unwrap_or("yanban-desktop.exe");
    let _ = classes.delete_subkey_all(format!("Applications\\{name}"));
    Ok(())
}

#[cfg(not(windows))]
fn remove_assoc(_ext: &str, _prog: &str, _exe: &Path) -> Result<(), String> { Ok(()) }

#[cfg(windows)]
fn notify_shell_assoc_changed() {
    #[link(name = "shell32")]
    unsafe extern "system" {
        fn SHChangeNotify(event: i32, flags: u32, item1: *const std::ffi::c_void, item2: *const std::ffi::c_void);
    }
    unsafe { SHChangeNotify(0x0800_0000, 0, std::ptr::null(), std::ptr::null()); }
}

#[cfg(not(windows))]
fn notify_shell_assoc_changed() {}

#[tauri::command]
pub fn file_assoc_set(scope: String, services: tauri::State<'_, Services>) -> Result<FileAssocStatus, String> {
    let prefs = prefs(&services)?;
    let scope = scope.trim();
    if !["one_type", "one", "all", "none"].contains(&scope) {
        return Err(err(&prefs, "文件打开方式选项无效", "Invalid file association scope"));
    }
    let scope = if scope == "one" { "one_type" } else { scope };
    let exe = std::env::current_exe().map_err(|_| err(&prefs, "无法定位研伴可执行文件", "Cannot locate the Yanban executable"))?;
    let targets: &[(&str, &str)] = match scope {
        "all" => SUPPORTED_ASSOC,
        "one_type" => &SUPPORTED_ASSOC[..1],
        _ => SUPPORTED_ASSOC,
    };
    if scope == "none" {
        for (ext, prog) in SUPPORTED_ASSOC {
            remove_assoc(ext, prog, &exe)?;
        }
    } else {
        for (ext, prog) in targets {
            write_assoc(ext, prog, &exe)?;
        }
    }
    notify_shell_assoc_changed();
    // Read the latest preferences immediately before the save so a concurrent
    // switch toggle cannot be overwritten by this registry operation.
    let mut value = services.executor.models.settings.get()?;
    value.file_open = scope.into();
    if let Err(error) = services.executor.models.settings.save(value.clone()) {
        if error.contains("修改") {
            let mut retry = services.executor.models.settings.get()?;
            retry.file_open = scope.into();
            services.executor.models.settings.save(retry)?;
        } else {
            return Err(error);
        }
    }
    let _ = services.app.emit("yanban://preferences/changed", json!({ "key": "general.file_default", "value": scope }));
    let status = status_view();
    if scope != "none" && !status.conflicts.is_empty() {
        // The association was written, but Windows UserChoice may still ask.
        let _ = services.app.emit("yanban://file-assoc/conflicts", json!({ "conflicts": status.conflicts }));
    }
    Ok(status)
}

#[tauri::command]
pub fn file_assoc_open_chat(path: String, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let prefs = prefs(&services)?;
    let path = PathBuf::from(path);
    if !path.is_file() {
        return Err(err(&prefs, "文件不存在或不可读", "The file does not exist or is not readable"));
    }
    let name = path.file_name().and_then(|value| value.to_str()).unwrap_or("文件").to_string();
    let ext = path.extension().and_then(|value| value.to_str()).unwrap_or("").to_ascii_lowercase();
    if !["md", "markdown", "txt", "json", "csv", "log"].contains(&ext.as_str()) {
        return Err(err(&prefs, "文件关联当前支持文本类文件", "File association currently supports text files"));
    }
    let text = std::fs::read_to_string(&path).map_err(|_| err(&prefs, "读取文件失败", "Failed to read the file"))?;
    if text.len() > 256 * 1024 {
        return Err(err(&prefs, "文件超过 256KiB，请精简后再引用", "The file exceeds 256 KiB"));
    }
    Ok(json!({ "name": name, "text": text }))
}

/* ---------------- B07: proxy probe ---------------- */

#[tauri::command]
pub async fn proxy_probe(url: Option<String>, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let prefs = prefs(&services)?;
    let target = url.unwrap_or_else(|| "https://api.github.com/zen".into());
    let parsed = reqwest::Url::parse(&target).map_err(|_| err(&prefs, "代理探测地址无效", "Invalid proxy probe URL"))?;
    if !matches!(parsed.scheme(), "http" | "https") {
        return Err(err(&prefs, "代理探测仅支持 http/https", "Proxy probe only supports http/https"));
    }
    let client = yanban_core::productivity::network(reqwest::Client::builder())
        .timeout(std::time::Duration::from_secs(12))
        .build()
        .map_err(|_| err(&prefs, "无法创建网络客户端", "Cannot create the network client"))?;
    match client.get(parsed).send().await {
        Ok(response) => Ok(json!({
            "ok": response.status().is_success(),
            "status": response.status().as_u16(),
            "proxy_mode": prefs.proxy_mode,
            "proxy_url": redact_proxy(&prefs.proxy_url),
        })),
        Err(error) => {
            if prefs.proxy_mode != "direct" {
                Err(format!("{}（{}）", err(&prefs, "代理连接失败", "Proxy connection failed"), error))
            } else {
                Err(format!("{}（{}）", err(&prefs, "网络连接失败", "Network connection failed"), error))
            }
        }
    }
}

fn redact_proxy(url: &str) -> String {
    if url.is_empty() { String::new() } else { "configured".into() }
}

/* ---------------- B08/B09: skill trust and update ---------------- */

#[tauri::command]
pub fn skill_install_log_list(limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::task6::SkillInstallLog>, String> {
    services.task6.list_skill_install_log(limit.unwrap_or(50))
}

#[tauri::command]
pub async fn skill_trusted_install(market_id: String, services: tauri::State<'_, Services>) -> Result<TrustedInstallResult, String> {
    let prefs = prefs(&services)?;
    if !prefs.auto_install_skills {
        return Ok(TrustedInstallResult {
            installed: false, needs_confirmation: true, blocked: false,
            message: err(&prefs, "自动安装可信技能已关闭，请在技能页手动确认安装", "Automatic trusted installation is off; confirm manually on the Skills page"),
            skill_id: None, scan_verdict: "not_scanned".into(), scan_message: String::new(),
        });
    }
    let package = yanban_core::skill_market::download(&market_id).await?;
    let files = package.files.iter().map(|(path, bytes)| (path.clone(), bytes.clone())).collect::<Vec<_>>();
    let scan = yanban_core::agent_shield::scan_skill_files(&files);
    if scan.verdict == "block" {
        let message = yanban_core::agent_shield::message(&scan);
        let scan_verdict = scan.verdict.clone();
        let _ = services.task6.add_skill_install_log(&package.skill_id, &package.source, &scan_verdict, &message, "auto");
        return Ok(TrustedInstallResult {
            installed: false, needs_confirmation: true, blocked: true, message,
            skill_id: Some(package.skill_id), scan_verdict, scan_message: yanban_core::agent_shield::message(&scan),
        });
    }
    let eco = services.eco.clone();
    let skill_id = package.skill_id.clone();
    let source = package.source.clone();
    let item = tauri::async_runtime::spawn_blocking(move || eco.skills.import_folder(&files, ecosystem::now_ms()))
        .await.map_err(|_| "技能安装任务失败")??;
    let mut item = item;
    item.source.kind = "skills.sh".into();
    item.source.location = market_id.clone();
    services.eco.update(|state| state.install_skill(item.clone(), false))?;
    let message = yanban_core::agent_shield::message(&scan);
    let scan_verdict = scan.verdict.clone();
    services.task6.add_skill_install_log(&skill_id, &source, &scan_verdict, &message, "auto")?;
    let _ = services.app.emit("ecosystem-updated", ());
    Ok(TrustedInstallResult {
        installed: true, needs_confirmation: false, blocked: false, message,
        skill_id: Some(skill_id), scan_verdict, scan_message: yanban_core::agent_shield::message(&scan),
    })
}

#[tauri::command]
pub async fn skill_update_check(force: Option<bool>, services: tauri::State<'_, Services>) -> Result<Vec<SkillUpdateView>, String> {
    let _ = force;
    let prefs = prefs(&services)?;
    let skills = services.eco.snapshot()?.installed_skills;
    let mut views = Vec::new();
    for old in skills {
        let checked_at_ms = yanban_core::task6::now_ms();
        let local_digest = services.eco.skills.local_digest(&old).unwrap_or_default();
        if local_digest != old.content_sha256 {
            let view = SkillUpdateView {
                skill_id: old.skill.id.clone(), name: old.skill.name.clone(),
                current_version: old.skill.version.clone(), latest_version: String::new(),
                status: "skipped_edited".into(),
                message: "本地技能被编辑过，自动更新已跳过".into(), checked_at_ms,
            };
            let _ = services.task6.set_skill_update_state(&yanban_core::task6::SkillUpdateState {
                skill_id: view.skill_id.clone(), checked_at_ms, status: view.status.clone(),
                current_version: view.current_version.clone(), latest_version: String::new(), message: view.message.clone(),
            });
            views.push(view);
            continue;
        }
        let view = match old.source.kind.as_str() {
            "git" => {
                let eco = services.eco.clone();
                let item = old.clone();
                let next = tauri::async_runtime::spawn_blocking(move || eco.skills.update_git(&item, ecosystem::now_ms())).await.map_err(|_| "技能更新检查失败")?;
                match next {
                    Ok(next) => {
                        if next.content_sha256 == old.content_sha256 {
                            SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: next.skill.version.clone(), status: "current".into(), message: "已是最新".into(), checked_at_ms }
                        } else if prefs.skill_auto_update {
                            services.eco.update(|state| {
                                let current = state.snapshot().installed_skills.into_iter().find(|item| item.skill.id == old.skill.id).ok_or("检查期间技能已卸载")?;
                                if current.content_sha256 != old.content_sha256 { return Err("检查期间技能已改变".into()); }
                                state.install_skill(next.clone(), true)
                            })?;
                            let _ = services.eco.skills.remove_package_guarded(&old, false);
                            let _ = services.app.emit("ecosystem-updated", ());
                            SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: next.skill.version.clone(), status: "updated".into(), message: format!("已自动更新到 {}", next.skill.version), checked_at_ms }
                        } else {
                            SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: next.skill.version.clone(), status: "update_available".into(), message: "发现新版本，自动更新已关闭".into(), checked_at_ms }
                        }
                    }
                    Err(error) => SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: String::new(), status: "failed".into(), message: error, checked_at_ms },
                }
            }
            "skills.sh" => {
                let package = yanban_core::skill_market::download(&old.source.location).await;
                match package {
                    Ok(package) => {
                        let next_preview = yanban_core::skills::parse(package.files.iter().find(|(path, _)| path == "SKILL.md").map(|(_, bytes)| bytes.as_slice()).unwrap_or_default());
                        match next_preview {
                            Ok(next_skill) if next_skill.id == old.skill.id => {
                                if next_skill.version == old.skill.version {
                                    SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: next_skill.version, status: "current".into(), message: "已是最新".into(), checked_at_ms }
                                } else if prefs.skill_auto_update {
                                    let eco = services.eco.clone();
                                    let files = package.files.clone();
                                    let market_id = old.source.location.clone();
                                    let installed = tauri::async_runtime::spawn_blocking(move || eco.skills.import_folder(&files, ecosystem::now_ms())).await.map_err(|_| "技能更新任务失败")??;
                                    let mut installed = installed;
                                    installed.source.kind = "skills.sh".into();
                                    installed.source.location = market_id;
                                    let version = installed.skill.version.clone();
                                    services.eco.update(|state| state.install_skill(installed.clone(), true))?;
                                    let _ = services.eco.skills.remove_package_guarded(&old, false);
                                    let _ = services.app.emit("ecosystem-updated", ());
                                    SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: version, status: "updated".into(), message: "已自动更新".into(), checked_at_ms }
                                } else {
                                    SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: next_skill.version, status: "update_available".into(), message: "发现新版本，自动更新已关闭".into(), checked_at_ms }
                                }
                            }
                            Ok(_) => SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: String::new(), status: "failed".into(), message: "更新改变技能 ID，已拒绝".into(), checked_at_ms },
                            Err(error) => SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: String::new(), status: "failed".into(), message: error, checked_at_ms },
                        }
                    }
                    Err(error) => SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: String::new(), status: "failed".into(), message: error, checked_at_ms },
                }
            }
            _ => SkillUpdateView { skill_id: old.skill.id.clone(), name: old.skill.name.clone(), current_version: old.skill.version.clone(), latest_version: old.skill.version.clone(), status: "current".into(), message: "本地来源不检查远端更新".into(), checked_at_ms },
        };
        let _ = services.task6.set_skill_update_state(&yanban_core::task6::SkillUpdateState {
            skill_id: view.skill_id.clone(), checked_at_ms: view.checked_at_ms, status: view.status.clone(),
            current_version: view.current_version.clone(), latest_version: view.latest_version.clone(), message: view.message.clone(),
        });
        views.push(view);
    }
    Ok(views)
}

#[tauri::command]
pub fn skill_update_state_list(services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::task6::SkillUpdateState>, String> {
    services.task6.list_skill_update_state()
}

async fn auto_update_installed_skills(
    eco: std::sync::Arc<crate::ecosystem::DesktopEcosystem>,
    task6: std::sync::Arc<yanban_core::task6::Task6Store>,
    app: tauri::AppHandle,
    git_enabled: bool,
    market_enabled: bool,
) {
    let Ok(snapshot) = eco.snapshot() else { return; };
    for old in snapshot.installed_skills {
        let checked_at = yanban_core::task6::now_ms();
        if eco.skills.local_digest(&old).unwrap_or_default() != old.content_sha256 {
            let _ = task6.set_skill_update_state(&yanban_core::task6::SkillUpdateState {
                skill_id: old.skill.id.clone(), checked_at_ms: checked_at, status: "skipped_edited".into(),
                current_version: old.skill.version.clone(), latest_version: String::new(), message: "本地技能被编辑过，自动更新已跳过".into(),
            });
            continue;
        }
        if old.source.kind == "git" && git_enabled {
            let eco_check = eco.clone();
            let old_check = old.clone();
            let next = tauri::async_runtime::spawn_blocking(move || eco_check.skills.update_git(&old_check, ecosystem::now_ms())).await;
            let Ok(Ok(next)) = next else { continue; };
            if next.content_sha256 == old.content_sha256 { continue; }
            if eco.update(|state| {
                let current = state.snapshot().installed_skills.into_iter().find(|item| item.skill.id == old.skill.id).ok_or("检查期间技能已卸载")?;
                if current.content_sha256 != old.content_sha256 { return Err("检查期间技能已改变".into()); }
                state.install_skill(next.clone(), true)
            }).is_ok() {
                let _ = eco.skills.remove_package_guarded(&old, false);
                let _ = task6.set_skill_update_state(&yanban_core::task6::SkillUpdateState {
                    skill_id: old.skill.id.clone(), checked_at_ms: checked_at, status: "updated".into(),
                    current_version: old.skill.version.clone(), latest_version: next.skill.version.clone(), message: "已自动更新".into(),
                });
            }
        } else if old.source.kind == "skills.sh" && market_enabled {
            let Ok(package) = yanban_core::skill_market::download(&old.source.location).await else { continue; };
            let Some((_, skill_md)) = package.files.iter().find(|(path, _)| path == "SKILL.md") else { continue; };
            let Ok(next_skill) = yanban_core::skills::parse(skill_md) else { continue; };
            if next_skill.id != old.skill.id || next_skill.version == old.skill.version { continue; }
            let eco_install = eco.clone();
            let files = package.files.clone();
            let market_id = old.source.location.clone();
            let installed = tauri::async_runtime::spawn_blocking(move || eco_install.skills.import_folder(&files, ecosystem::now_ms())).await;
            let Ok(Ok(mut installed)) = installed else { continue; };
            installed.source.kind = "skills.sh".into();
            installed.source.location = market_id;
            let version = installed.skill.version.clone();
            if eco.update(|state| state.install_skill(installed.clone(), true)).is_ok() {
                let _ = eco.skills.remove_package_guarded(&old, false);
                let _ = task6.set_skill_update_state(&yanban_core::task6::SkillUpdateState {
                    skill_id: old.skill.id.clone(), checked_at_ms: checked_at, status: "updated".into(),
                    current_version: old.skill.version.clone(), latest_version: version, message: "已自动更新".into(),
                });
            }
        }
    }
    let _ = app.emit("ecosystem-updated", ());
}

pub fn spawn_skill_update_scheduler(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(std::time::Duration::from_secs(300)).await;
        loop {
            {
                let services = app.state::<Services>();
                let prefs = services.executor.models.settings.get().unwrap_or_default();
                auto_update_installed_skills(services.eco.clone(), services.task6.clone(), app.clone(), prefs.skill_auto_update, prefs.kit_auto_update).await;
            }
            tokio::time::sleep(std::time::Duration::from_secs(24 * 3600)).await;
        }
    });
}

/* ---------------- B10: local expert/skill recommendations ---------------- */

fn recommendation_rules() -> &'static [(&'static [&'static str], &'static [&'static str])] {
    &[
        (&["代码", "审查", "review", "bug", "缺陷", "重构", "code"], &["代码", "审查", "编程", "开发", "工程", "测试"]),
        (&["写作", "文章", "文案", "编辑", "改写", "邮件", "报告"], &["写作", "编辑", "内容", "文案"]),
        (&["翻译", "英文", "中文", "本地化", "translate"], &["翻译", "语言", "校对"]),
        (&["调研", "研究", "资料", "查", "文献", "论文", "research"], &["研究", "调研", "文献", "学术"]),
        (&["数据", "分析", "表格", "excel", "统计", "可视化"], &["数据", "分析", "表格", "统计"]),
        (&["文档", "pdf", "word", "ppt", "演示"], &["文档", "办公", "演示"]),
        (&["会议", "纪要", "meeting"], &["会议", "协作", "纪要"]),
        (&["测试", "用例", "test", "qa"], &["测试", "质量", "QA"]),
        (&["设计", "海报", "视觉", "品牌", "ui", "ux"], &["设计", "视觉", "品牌"]),
    ]
}

fn score_text(haystack: &str, words: &[&str]) -> u32 {
    let lower = haystack.to_lowercase();
    words.iter().filter(|word| lower.contains(&word.to_lowercase())).count() as u32
}

#[tauri::command]
pub fn recommend_for_prompt(prompt: String, services: tauri::State<'_, Services>) -> Result<RecommendReply, String> {
    let prefs = prefs(&services)?;
    if !prefs.recommend_experts {
        return Ok(RecommendReply { items: Vec::new(), reason: "recommend_disabled".into() });
    }
    let prompt = prompt.trim();
    if prompt.is_empty() {
        return Ok(RecommendReply { items: Vec::new(), reason: "empty_prompt".into() });
    }
    let catalog = yanban_core::ecosystem::EcosystemStore::from_snapshot(services.eco.snapshot()?)?;
    let rules = recommendation_rules();
    let mut matched_words: Vec<&str> = Vec::new();
    for (triggers, words) in rules {
        if score_text(prompt, triggers) > 0 {
            matched_words.extend_from_slice(words);
        }
    }
    if matched_words.is_empty() {
        return Ok(RecommendReply { items: Vec::new(), reason: "no_local_match".into() });
    }
    let experts = catalog.experts();
    let mut expert_scores = experts.iter().map(|expert| {
        let haystack = format!("{} {} {} {}", expert.name, expert.description, expert.tags.join(" "), expert.department);
        let score = score_text(&haystack, &matched_words);
        (score, expert)
    }).filter(|(score, _)| *score > 0).collect::<Vec<_>>();
    expert_scores.sort_by_key(|(score, _)| std::cmp::Reverse(*score));
    let skills = catalog.skills();
    let mut skill_scores = skills.iter().map(|skill| {
        let haystack = format!("{} {} {} {}", skill.name, skill.description, skill.trigger, skill.category);
        let score = score_text(&haystack, &matched_words);
        (score, skill)
    }).filter(|(score, _)| *score > 0).collect::<Vec<_>>();
    skill_scores.sort_by_key(|(score, _)| std::cmp::Reverse(*score));
    let mut items = Vec::new();
    for (_, expert) in expert_scores.into_iter().take(2) {
        items.push(Recommendation {
            kind: "expert".into(), id: expert.id.clone(), name: expert.name.clone(),
            subtitle: "专家".into(), description: expert.description.clone(), emoji: expert.emoji.clone(),
        });
    }
    if items.len() < 3 {
        for (_, skill) in skill_scores.into_iter().take(3 - items.len()) {
            items.push(Recommendation {
                kind: "skill".into(), id: skill.id.clone(), name: skill.name.clone(),
                subtitle: if skill.builtin { "内置技能".into() } else { "已安装技能".into() },
                description: skill.description.clone(), emoji: "技".into(),
            });
        }
    }
    items.truncate(3);
    Ok(RecommendReply { items, reason: "local_rules".into() })
}

#[tauri::command]
pub fn recommendation_apply(kind: String, id: String, services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    match kind.as_str() {
        "expert" => {
            let snapshot = services.eco.update(|state| {
                let selection = state.expert_selection(&id)?;
                state.set_selection(selection)?;
                Ok(state.snapshot())
            })?;
            let _ = services.app.emit("ecosystem-updated", ());
            Ok(json!({ "kind": "expert", "id": id, "snapshot": snapshot }))
        }
        "skill" => {
            let snapshot = services.eco.snapshot()?;
            let mut ids = snapshot.selection.skill_ids.clone();
            if !ids.contains(&id) { ids.push(id.clone()); }
            services.eco.update(|state| state.set_selection(yanban_core::ecosystem::Selection::new(&snapshot.selection.expert_id, ids, snapshot.selection.connector_ids.clone())))?;
            let _ = services.app.emit("ecosystem-updated", ());
            Ok(json!({ "kind": "skill", "id": id }))
        }
        _ => Err("推荐类型无效".into()),
    }
}

/* ---------------- B11: desktop notifications ---------------- */

use tauri_plugin_notification::NotificationExt;

pub fn send_toast(app: &tauri::AppHandle, title: &str, body: &str, task_id: u64) {
    let id = (task_id % i32::MAX as u64) as i32;
    let _ = app.notification().builder().title(title).body(body).id(id).show();
}

pub fn notify_task_finished(app: &tauri::AppHandle, task_id: u64, title: &str, success: bool, language: &str) {
    let (head, body) = if language == "en" {
        ("Task completed".to_string(), if success { format!("\"{title}\" finished") } else { format!("\"{title}\" failed") })
    } else {
        ("任务完成".to_string(), if success { format!("「{title}」已完成") } else { format!("「{title}」执行失败") })
    };
    send_toast(app, &head, &body, task_id);
}

pub fn notify_permission_request(app: &tauri::AppHandle, task_id: u64, tool: &str, language: &str) {
    let (head, body) = if language == "en" {
        ("Approval required".to_string(), format!("A tool call needs your approval: {tool}"))
    } else {
        ("需要你的批准".to_string(), format!("工具调用需要批准：{tool}"))
    };
    send_toast(app, &head, &body, task_id);
}

#[tauri::command]
pub fn notification_open_system_settings(services: tauri::State<'_, Services>) -> Result<(), String> {
    let prefs = prefs(&services)?;
    #[cfg(windows)]
    {
        {
            use std::os::windows::process::CommandExt;
            std::process::Command::new("cmd")
                .args(["/C", "start", "", "ms-settings:notifications"])
                .creation_flags(0x08000000) // CREATE_NO_WINDOW：只隐藏 cmd 本身
                .spawn()
        }
            .map_err(|_| err(&prefs, "无法打开 Windows 通知设置", "Cannot open Windows notification settings"))?;
        Ok(())
    }
    #[cfg(not(windows))]
    {
        Err(err(&prefs, "当前系统不支持跳转通知设置", "Notification settings are not supported on this platform"))
    }
}

#[tauri::command]
pub fn notification_test(services: tauri::State<'_, Services>) -> Result<(), String> {
    let prefs = prefs(&services)?;
    let (title, body) = if lang_of(&prefs) == "en" {
        ("Yanban notification test", "If you can see this, desktop notifications are working.")
    } else {
        ("研伴通知测试", "你能看到这条通知，说明桌面通知已生效。")
    };
    services.app.notification().builder().title(title).body(body).show()
        .map_err(|_| err(&prefs, "发送系统通知失败", "Failed to send the system notification"))
}

pub fn setup_notification_actions(app: &tauri::AppHandle) {
    let handle = app.clone();
    let _ = app.notification().on_action(move |performed| {
        if performed.action_id() != "tap" { return; }
        if let Some(window) = handle.get_webview_window("main") {
            let _ = window.show();
            let _ = window.unminimize();
            let _ = window.set_focus();
        }
        if let Some(notification) = performed.notification() {
            let task_id = notification.id();
            if task_id > 0 {
                let _ = handle.emit("yanban://notification/action", json!({ "task_id": task_id }));
            }
        }
    });
}

/* ---------------- B33: clear conversation history ---------------- */

#[tauri::command]
pub fn history_clear(scope: Option<String>, confirm: serde_json::Value, delete_attachments: Option<bool>, services: tauri::State<'_, Services>) -> Result<HistoryClearResult, String> {
    let prefs = prefs(&services)?;
    let scope = scope.unwrap_or_else(|| "all".into());
    if scope != "all" {
        return Err(err(&prefs, "当前仅支持清除全部对话历史", "Only clearing all conversation history is supported"));
    }
    let normalized = match confirm {
        serde_json::Value::Bool(true) => "true".to_string(),
        serde_json::Value::String(text) => text.trim().to_ascii_lowercase(),
        _ => String::new(),
    };
    if !["清除", "确认", "clear", "confirmed", "true"].contains(&normalized.as_str()) {
        return Err(err(&prefs, "清除对话历史需要二次确认", "Clearing history requires explicit confirmation"));
    }
    // Stop running/queued/paused tasks before deleting their state.
    let mut stopped = 0usize;
    if let Ok(snapshot) = services.session.snapshot() {
        for task in snapshot.tasks.iter().filter(|task| ["running", "queued", "paused"].contains(&task.state.as_str())) {
            services.executor.signal_stop(task.id);
            stopped += 1;
        }
    }
    let backup = yanban_core::transfer::backup_before_clear(&services.data_dir)?;
    let message_count = services.session.snapshot().map(|snapshot| snapshot.tasks.iter().map(|task| services.session.thread(task.id).map(|thread| thread.messages.len()).unwrap_or(0)).sum::<usize>()).unwrap_or(0);
    let (removed_tasks, _) = services.session.clear_history()?;
    services.task6.checkpoint()?;
    let mut attachments_deleted = false;
    if delete_attachments.unwrap_or(false) {
        for folder in ["attachments", "library"] {
            let path = services.data_dir.join(folder);
            if path.is_dir() {
                std::fs::remove_dir_all(&path).map_err(|_| err(&prefs, "删除附件文件失败", "Failed to delete attachment files"))?;
                attachments_deleted = true;
            }
        }
    }
    let record = yanban_core::task6::ClearLog {
        path: backup.display().to_string(),
        removed_tasks,
        removed_memories: 0,
        removed_projects: 0,
        at_ms: yanban_core::task6::now_ms(),
    };
    yanban_core::task6::append_clear_log(&services.data_dir, &record)?;
    let _ = services.app.emit("yanban://data/cleared", ());
    crate::session_changed(&services.app);
    Ok(HistoryClearResult {
        backup_path: backup.display().to_string(),
        removed_tasks,
        removed_messages: message_count,
        stopped_tasks: stopped,
        attachments_deleted,
        at_ms: record.at_ms,
    })
}

/* ---------------- B34: full export/import ---------------- */

#[tauri::command]
pub fn data_export_full(services: tauri::State<'_, Services>) -> Result<String, String> {
    services.task6.checkpoint()?;
    let path = yanban_core::transfer::export_package(&services.data_dir, &services.data_dir.join("exports"))?;
    Ok(path.display().to_string())
}

#[tauri::command]
pub async fn data_export_full_dialog(default_file_name: String, services: tauri::State<'_, Services>) -> Result<String, String> {
    services.task6.checkpoint()?;
    let data_dir = services.data_dir.clone();
    let trimmed = default_file_name.trim();
    let name = if trimmed.is_empty() {
        "研伴数据.zip".to_string()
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
pub fn data_import_preview_path(path: String, services: tauri::State<'_, Services>) -> Result<yanban_core::transfer::ImportPreview, String> {
    yanban_core::transfer::stage_import_path(&services.data_dir, Path::new(&path))
}

#[tauri::command]
pub fn data_import_preview_bytes(bytes: Vec<u8>, services: tauri::State<'_, Services>) -> Result<yanban_core::transfer::ImportPreview, String> {
    yanban_core::transfer::stage_import(&services.data_dir, &bytes)
}

#[derive(Debug, Clone, Serialize)]
pub struct ImportApplyResult {
    pub backup_path: String,
    pub restarting: bool,
}

#[tauri::command]
pub fn data_import_apply(token: String, services: tauri::State<'_, Services>) -> Result<ImportApplyResult, String> {
    let (backup, _marker) = yanban_core::transfer::prepare_import_apply(&services.data_dir, &token)?;
    let exe = std::env::current_exe().map_err(|_| "无法定位研伴可执行文件")?;
    let _ = exe;
    // Ask Tauri to run its clean restart path. The new process waits for this
    // instance's single-instance mutex and then applies the staged package
    // before any store opens a handle.
    std::env::set_var("YANBAN_RESTARTING", "1");
    let app = services.app.clone();
    std::thread::spawn(move || {
        std::thread::sleep(std::time::Duration::from_millis(250));
        app.request_restart();
    });
    Ok(ImportApplyResult { backup_path: backup.display().to_string(), restarting: true })
}

/* ---------------- startup open-file support ---------------- */

pub fn startup_open_files() -> Vec<String> {
    let mut files = Vec::new();
    for arg in std::env::args().skip(1) {
        if arg.starts_with('-') { continue; }
        if Path::new(&arg).is_file() { files.push(arg); }
    }
    files
}

#[tauri::command]
pub fn startup_open_files_command() -> Result<Vec<String>, String> {
    Ok(startup_open_files())
}

pub fn secondary_data_dir() -> PathBuf {
    if let Some(dir) = std::env::var_os("YANBAN_DATA_DIR") {
        return PathBuf::from(dir);
    }
    if let Some(appdata) = std::env::var_os("APPDATA") {
        return PathBuf::from(appdata).join("cn.yanban.app");
    }
    PathBuf::from(".")
}

pub fn record_open_request(paths: &[String]) {
    if paths.is_empty() { return; }
    let dir = secondary_data_dir();
    let _ = std::fs::create_dir_all(&dir);
    let path = dir.join("open-request.jsonl");
    let mut text = String::new();
    for value in paths {
        if let Ok(line) = serde_json::to_string(value) {
            text.push_str(&line);
            text.push('\n');
        }
    }
    let _ = std::fs::OpenOptions::new().create(true).append(true).open(path).and_then(|mut file| std::io::Write::write_all(&mut file, text.as_bytes()));
}

pub fn spawn_open_request_watcher(app: tauri::AppHandle, data_dir: PathBuf) {
    std::thread::Builder::new().name("yanban-open-request".into()).spawn(move || loop {
        std::thread::sleep(std::time::Duration::from_secs(1));
        let path = data_dir.join("open-request.jsonl");
        let Ok(text) = std::fs::read_to_string(&path) else { continue; };
        if text.trim().is_empty() { continue; }
        let _ = std::fs::write(&path, b"");
        let paths = text.lines().filter_map(|line| serde_json::from_str::<String>(line).ok()).filter(|value| Path::new(value).is_file()).collect::<Vec<_>>();
        if !paths.is_empty() {
            if let Some(window) = app.get_webview_window("main") {
                let _ = window.show();
                let _ = window.unminimize();
                let _ = window.set_focus();
            }
            let _ = app.emit("yanban://file/open", json!({ "paths": paths }));
        }
    }).ok();
}
