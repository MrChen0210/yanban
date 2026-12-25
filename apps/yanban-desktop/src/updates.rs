//! Shell glue for task 15: official GitHub release channel, tray-aware exit,
//! What's New persistence and B35 about/help/diagnostics.
use serde::Serialize;
use std::{
    path::{Path, PathBuf},
    sync::Arc,
    time::Duration,
};
use tauri::{Emitter, Manager};
use yanban_core::diagnostics::DiagnosticsBundle;
use yanban_core::settings::Store as SettingsStore;
use yanban_core::update::auto::{
    AutoConfig, AutoStatus, AutoUpdater, PendingWhatsNew, ProxySetting, PRODUCTION_MANIFEST,
};

pub struct Updates {
    pub engine: Arc<AutoUpdater>,
    pub data: PathBuf,
    pub settings: Arc<SettingsStore>,
}

#[derive(Clone, Serialize)]
pub struct TrayInfo {
    pub exists: bool,
    pub tooltip: String,
    pub menu_items: Vec<String>,
}

pub fn data_dir(app: &tauri::AppHandle) -> Result<PathBuf, String> {
    if let Some(dir) = std::env::var_os("YANBAN_DATA_DIR") {
        return Ok(PathBuf::from(dir));
    }
    app.path()
        .app_data_dir()
        .map_err(|_| "应用数据目录不可用".into())
}

fn update_config(data: &Path) -> Result<Option<AutoConfig>, String> {
    if let Some(path) = std::env::var_os("YANBAN_UPDATE_CONFIG").map(PathBuf::from) {
        if !path.exists() {
            return Ok(None);
        }
        return serde_json::from_slice(&std::fs::read(&path).map_err(|_| "更新配置不可读")?)
            .map(Some)
            .map_err(|_| "更新配置无效".into());
    }
    let path = data.join("update-channel.json");
    if path.exists() {
        return serde_json::from_slice(&std::fs::read(&path).map_err(|_| "更新配置不可读")?)
            .map(Some)
            .map_err(|_| "更新配置无效".into());
    }
    Ok(Some(AutoConfig {
        endpoint: PRODUCTION_MANIFEST.into(),
        environment: "production".into(),
    }))
}

fn proxy_of(settings: &SettingsStore) -> ProxySetting {
    let prefs = settings.get().unwrap_or_default();
    match prefs.proxy_mode.as_str() {
        "system" => {
            let proxy = crate::models_ipc::read_system_proxy();
            if proxy.trim().is_empty() { ProxySetting::System } else { ProxySetting::Manual(proxy) }
        }
        "manual" => ProxySetting::Manual(prefs.proxy_url),
        _ => ProxySetting::Direct,
    }
}

fn append_log(root: &Path, message: &str) {
    let _ = std::fs::create_dir_all(root);
    let line = format!(
        "{} {}\n",
        chrono::Local::now().format("%Y-%m-%d %H:%M:%S"),
        message
    );
    use std::io::Write;
    if let Ok(mut file) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(root.join("update.log"))
    {
        let _ = file.write_all(line.as_bytes());
    }
}

pub fn setup(app: &tauri::AppHandle, settings: Arc<SettingsStore>) -> Result<(), String> {
    let data = data_dir(app)?;
    let root = std::env::var_os("YANBAN_UPDATE_ROOT")
        .map(PathBuf::from)
        .unwrap_or_else(|| data.join("updates-v2"));
    let config = update_config(&data)?;
    let platform = if cfg!(target_os = "android") {
        "android"
    } else {
        "windows"
    };
    let engine = AutoUpdater::open(root.clone(), config, platform, yanban_core::VERSION)?;
    if let Ok(current) = std::env::current_exe() {
        engine.set_installed_exe(current.clone());
        // 差分补丁替换留的旧版备份：新版成功启动后清理（延迟删，启动即崩还能手动回滚）。
        if let Some(dir) = current.parent() {
            let backup = dir.join("yanban-desktop.exe.bak");
            if backup.exists() {
                std::thread::spawn(move || {
                    std::thread::sleep(Duration::from_secs(15));
                    let _ = std::fs::remove_file(&backup);
                });
            }
        }
    }
    // Surface a failed restart-update in the UI instead of silently leaving
    // the restart icon: the helper drops this marker before relaunching.
    let marker = root.join("helper-failure.txt");
    if let Ok(message) = std::fs::read_to_string(&marker) {
        let _ = std::fs::remove_file(&marker);
        engine.note_install_failure(message.trim());
        append_log(&root, "上次重启更新失败已提示用户");
    }
    app.manage(Updates {
        engine: engine.clone(),
        data: data.clone(),
        settings: settings.clone(),
    });
    let a = app.clone();
    let startup_settings = settings.clone();
    let startup_engine = engine.clone();
    tauri::async_runtime::spawn(async move {
        // 打开后约 3 秒自动检索；失败只发一次状态，不循环重试刷屏。
        tokio::time::sleep(Duration::from_secs(3)).await;
        if startup_engine.config.is_some() {
            let proxy = proxy_of(&startup_settings);
            match startup_engine.check(&proxy).await {
                Ok(status) => {
                    append_log(
                        &startup_engine.root,
                        &format!(
                            "自动检查：{:?} {}",
                            status.phase,
                            status.available_version.as_deref().unwrap_or("")
                        ),
                    );
                }
                Err(error) => {
                    append_log(&startup_engine.root, &format!("自动检查失败：{error}"));
                }
            }
            let _ = a.emit("update-status", startup_engine.status());
        }
        loop {
            tokio::time::sleep(Duration::from_secs(3600)).await;
            if startup_engine.config.is_some() {
                let proxy = proxy_of(&startup_settings);
                let _ = startup_engine.check(&proxy).await;
                let _ = a.emit("update-status", startup_engine.status());
            }
        }
    });
    Ok(())
}

#[tauri::command]
pub fn update_status(s: tauri::State<'_, Updates>) -> AutoStatus {
    s.engine.status()
}

#[tauri::command]
pub async fn check_update(
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<AutoStatus, String> {
    let engine = s.engine.clone();
    let settings = s.settings.clone();
    let result = engine.check(&proxy_of(&settings)).await;
    match &result {
        Ok(status) => append_log(
            &engine.root,
            &format!(
                "手动检查：{:?} {}",
                status.phase,
                status.available_version.as_deref().unwrap_or("")
            ),
        ),
        Err(error) => append_log(&engine.root, &format!("手动检查失败：{error}")),
    }
    let _ = app.emit("update-status", engine.status());
    result
}

#[tauri::command]
pub async fn download_update(
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<AutoStatus, String> {
    let engine = s.engine.clone();
    let settings = s.settings.clone();
    let result = engine.download(&proxy_of(&settings)).await;
    match &result {
        Ok(status) => append_log(&engine.root, &format!("下载完成：{:?}", status.phase)),
        Err(error) => append_log(&engine.root, &format!("下载失败：{error}")),
    }
    let _ = app.emit("update-status", engine.status());
    result
}

fn ensure_exe_artifact(path: &Path) -> Result<(), String> {
    let has_exe = path
        .extension()
        .and_then(|ext| ext.to_str())
        .is_some_and(|ext| ext.eq_ignore_ascii_case("exe"));
    if !has_exe {
        return Err(format!("拒绝启动非 .exe 安装包：{}", path.display()));
    }
    let meta = std::fs::metadata(path).map_err(|error| format!("安装包不可用：{error}"))?;
    if !meta.is_file() || meta.len() == 0 {
        return Err("安装包为空或不可用，点重试继续".into());
    }
    Ok(())
}

#[tauri::command]
pub async fn install_update(app: tauri::AppHandle, s: tauri::State<'_, Updates>) -> Result<(), String> {
    let (release, artifact) = match s.engine.validated_artifact() {
        Ok(value) => value,
        Err(error) => {
            let kind = if error.contains("校验") { "checksum" } else { "download" };
            let _ = s.engine.fail(kind, error.clone());
            let _ = app.emit("update-status", s.engine.status());
            return Err(error);
        }
    };
    if let Err(error) = ensure_exe_artifact(&artifact) {
        let _ = s.engine.change_phase_pending();
        s.engine.note_install_failure(&error);
        let _ = app.emit("update-status", s.engine.status());
        return Err(error);
    }
    #[cfg(not(target_os = "android"))]
    {
        let services = app.state::<crate::Services>();
        let snapshot = services.session.snapshot()?;
        if snapshot.counts.running > 0 {
            return Err("请等待运行中的任务完成后再重启更新".into());
        }
        let current = std::env::current_exe().map_err(|_| "当前构件路径不可用")?;
        let dir = current.parent().ok_or("当前安装目录不可用")?.to_path_buf();
        s.engine.write_pending_whats_new(&release)?;
        if upgrade_scope_arg(&dir) == "--all-users" {
            // 所有用户档只走系统更新服务（不弹 UAC、无兜底）：写 pending 触发计划任务，
            // 服务按官方清单验哈希后静默升级；激活失败明确报错可重试。
            return install_via_update_service(&app, &s, &release, &artifact, &dir);
        }
        s.engine.mark_installing()?;
        let _ = app.emit("update-status", s.engine.status());
        use std::os::windows::process::CommandExt;
        // 唯一名避开上一轮还在跑的安装助手文件锁（os error 32 同根因）。
        let _ = std::fs::remove_file(s.engine.root.join("install-helper.exe"));
        let helper = watcher_path(&s.engine.root, &attempt_suffix());
        if let Err(error) = std::fs::copy(&current, &helper) {
            let message = human_io_error("安装助手创建失败", &error);
            let _ = s.engine.change_phase_pending();
            s.engine.note_install_failure(&message);
            let _ = app.emit("update-status", s.engine.status());
            return Err(message);
        }
        if let Err(error) = std::process::Command::new(&helper)
            .arg("--update-helper")
            .arg(&artifact)
            .arg(std::process::id().to_string())
            .arg(&dir)
            .arg(&release.artifact_kind)
            .creation_flags(0x08000000)
            .spawn()
        {
            let message = human_io_error("安装助手启动失败", &error);
            let _ = s.engine.change_phase_pending();
            s.engine.note_install_failure(&message);
            let _ = app.emit("update-status", s.engine.status());
            return Err(message);
        }
        std::thread::spawn(move || {
            std::thread::sleep(Duration::from_millis(220));
            app.exit(0);
        });
        Ok(())
    }
    #[cfg(target_os = "android")]
    {
        let _ = (app, artifact);
        Err("Android 自动安装尚未接入".into())
    }
}

#[tauri::command]
pub fn whatsnew_current(s: tauri::State<'_, Updates>) -> Option<PendingWhatsNew> {
    let dismissed = s
        .settings
        .get()
        .map(|prefs| prefs.whats_new_dismissed)
        .unwrap_or_default();
    s.engine.whatsinfo(&dismissed)
}

/// 主动查看入口（设置·关于）：不看已看记录，返回最近一次更新的日志。
#[tauri::command]
pub fn whatsnew_latest(s: tauri::State<'_, Updates>) -> Option<PendingWhatsNew> {
    s.engine.pending_whats_new()
}

#[tauri::command]
pub fn whatsnew_dismiss(version: String, s: tauri::State<'_, Updates>) -> Result<(), String> {
    let pending = s.engine.pending_whats_new().ok_or("没有待关闭的更新日志")?;
    if pending.version != version {
        return Err("更新日志版本不匹配".into());
    }
    let mut prefs = s.settings.get()?;
    prefs.whats_new_dismissed = version;
    s.settings.save(prefs)?;
    Ok(())
}

fn allowed_external(url: &str) -> bool {
    reqwest::Url::parse(url).ok().is_some_and(|url| {
        url.scheme() == "https"
            && matches!(url.host_str(), Some("github.com"))
            && url.username().is_empty()
            && url.password().is_none()
    })
}

#[tauri::command]
pub fn open_external_url(url: String) -> Result<(), String> {
    if !allowed_external(&url) {
        return Err("只能打开 GitHub 官方链接".into());
    }
    if std::env::var_os("YANBAN_ACCEPTANCE_NO_OPEN").is_some() {
        return Ok(());
    }
    use std::os::windows::process::CommandExt;
    std::process::Command::new("cmd")
        .args(["/C", "start", "", &url])
        .creation_flags(0x08000000)
        .spawn()
        .map_err(|error| format!("打开链接失败：{error}"))?;
    Ok(())
}

#[tauri::command]
pub async fn open_help(app: tauri::AppHandle) -> Result<(), String> {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.set_focus();
    }
    let _ = app.emit("yanban://help/open", ());
    Ok(())
}

#[tauri::command]
pub fn support_diagnostics(
    services: tauri::State<'_, crate::Services>,
) -> Result<DiagnosticsBundle, String> {
    yanban_core::diagnostics::create_bundle(
        &services.data_dir,
        yanban_core::VERSION,
        yanban_core::UPDATE_CHANNEL,
        &services.executor.models.redaction,
    )
}

#[tauri::command]
pub fn reveal_diagnostics(path: String, services: tauri::State<'_, crate::Services>) -> Result<(), String> {
    let path = PathBuf::from(path);
    let root = services.data_dir.join("diagnostics");
    let canonical_root = root.canonicalize().unwrap_or(root.clone());
    let canonical = path.canonicalize().map_err(|_| "诊断包不存在")?;
    if !canonical.starts_with(&canonical_root) {
        return Err("诊断包路径无效".into());
    }
    std::process::Command::new("explorer")
        .arg(format!("/select,{}", canonical.display()))
        .spawn()
        .map_err(|error| format!("打开诊断包位置失败：{error}"))?;
    Ok(())
}

#[tauri::command]
pub fn open_feedback() -> Result<(), String> {
    open_external_url("https://github.com/MrChen0210/yanban/issues/new".into())
}

#[tauri::command]
pub fn tray_info(app: tauri::AppHandle) -> TrayInfo {
    let exists = app.tray_by_id("yanban").is_some();
    TrayInfo {
        exists,
        tooltip: "研伴".into(),
        menu_items: vec!["打开研伴".into(), "退出".into()],
    }
}

/// Native close-choice handler. Persisting a preference must succeed before
/// the window hides/exits; otherwise the frontend keeps the dialog open and
/// rolls its control back to the previous value.
#[tauri::command]
pub fn window_close_choice(
    action: String,
    remember: bool,
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<(), String> {
    let target = match action.as_str() {
        "tray" => "tray",
        "quit" => "quit",
        _ => return Err("关闭方式无效".into()),
    };
    if remember {
        let mut prefs = s.settings.get()?;
        prefs.close_behavior = target.into();
        s.settings
            .save(prefs)
            .map_err(|error| format!("保存关闭偏好失败：{error}"))?;
    }
    if target == "quit" {
        app.exit(0);
    } else {
        let window = app.get_webview_window("main").ok_or("主窗口不可用")?;
        window.hide().map_err(|error| format!("最小化到托盘失败：{error}"))?;
    }
    Ok(())
}

fn process_alive(pid: u32) -> bool {
    let mut command = std::process::Command::new("tasklist");
    command.args(["/FI", &format!("PID eq {pid}"), "/NH"]);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    }
    let output = command.output();
    match output {
        Ok(output) => {
            let text = String::from_utf8_lossy(&output.stdout);
            text.contains(&pid.to_string())
        }
        Err(_) => false,
    }
}

/// Picks the setup scope flag for an in-place upgrade of `dir`.
///
/// The default install is machine scope under Program Files; passing
/// `--current-user` there never elevates and the silent install fails
/// writing into the protected directory (the 1.3.2 "正在重启更新…" hang).
/// Machine installs (recorded in install.json) and any directory under a
/// protected root (Program Files / ProgramData / Windows) must go through
/// `--all-users` so setup elevates via UAC; plain user directories keep
/// `--current-user` and never prompt.
fn upgrade_scope_arg(dir: &Path) -> &'static str {
    let recorded_machine = std::fs::read(dir.join("install.json"))
        .ok()
        .and_then(|bytes| serde_json::from_slice::<serde_json::Value>(&bytes).ok())
        .and_then(|value| {
            value
                .get("scope")
                .and_then(|scope| scope.as_str())
                .map(|scope| scope.eq_ignore_ascii_case("machine"))
        })
        .unwrap_or(false);
    if recorded_machine || dir_needs_admin(dir) {
        "--all-users"
    } else {
        "--current-user"
    }
}

fn dir_needs_admin(dir: &Path) -> bool {
    for var in ["ProgramFiles", "ProgramFiles(x86)", "ProgramData", "SystemRoot"] {
        if let Some(root) = std::env::var_os(var) {
            let root = PathBuf::from(root);
            if !root.as_os_str().is_empty() && path_starts_with(dir, &root) {
                return true;
            }
        }
    }
    // Fallback when the environment is stripped: match well-known protected
    // folder names as whole path components (any drive).
    dir.components().any(|component| {
        let name = component.as_os_str().to_string_lossy();
        name.eq_ignore_ascii_case("Program Files")
            || name.eq_ignore_ascii_case("Program Files (x86)")
            || name.eq_ignore_ascii_case("ProgramData")
            || name.eq_ignore_ascii_case("Windows")
    })
}

fn path_starts_with(path: &Path, root: &Path) -> bool {
    let mut path_parts = path.components();
    for root_part in root.components() {
        match path_parts.next() {
            Some(part)
                if part
                    .as_os_str()
                    .to_string_lossy()
                    .eq_ignore_ascii_case(&root_part.as_os_str().to_string_lossy()) => {}
            _ => return false,
        }
    }
    true
}

/// Runs in the detached helper process after the UI exits. The setup package is
/// installed silently into the current directory, then the new executable is
/// started with the same environment (data dir/proxy/debug port preserved).
pub fn run_update_helper(setup: &Path, pid: u32, dir: &Path, kind: &str) -> Result<(), String> {
    let log = setup
        .parent()
        .map(|parent| parent.join("helper.log"))
        .unwrap_or_else(|| PathBuf::from("helper.log"));
    let mut write_log = |message: &str| {
        use std::io::Write;
        let line = format!(
            "{} {}\n",
            chrono::Local::now().format("%Y-%m-%d %H:%M:%S"),
            message
        );
        if let Ok(mut file) = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(&log)
        {
            let _ = file.write_all(line.as_bytes());
        }
    };
    write_log(&format!(
        "helper start setup={} pid={} dir={}",
        setup.display(),
        pid,
        dir.display()
    ));
    let fail_marker = setup
        .parent()
        .map(|parent| parent.join("helper-failure.txt"));
    if let Err(error) = ensure_exe_artifact(setup) {
        let message = format!("上次重启更新未完成：{error}，可点击重试");
        write_log(&format!("refuse to launch non-installer artifact: {error}"));
        if let Some(marker) = &fail_marker {
            let _ = std::fs::write(marker, &message);
        }
        let _ = std::process::Command::new(dir.join("yanban-desktop.exe"))
            .current_dir(dir)
            .spawn();
        return Err(message);
    }
    let deadline = std::time::Instant::now() + Duration::from_secs(90);
    while process_alive(pid) && std::time::Instant::now() < deadline {
        std::thread::sleep(Duration::from_millis(200));
    }
    if process_alive(pid) {
        write_log("parent still alive after 90s; starting setup anyway");
    }
    if kind == "patch" {
        // 仅为我档差分补丁：setup 参数是已还原验哈希的新版主程序。
        // 旧 exe 备份后替换，失败回滚并拉起旧版；新版启动成功后删备份。
        let desktop = dir.join("yanban-desktop.exe");
        let backup = dir.join("yanban-desktop.exe.bak");
        let _ = std::fs::remove_file(&backup);
        let outcome = (|| -> Result<(), String> {
            std::fs::rename(&desktop, &backup).map_err(|e| format!("备份旧版失败：{e}"))?;
            let staged = std::fs::read(setup).map_err(|e| format!("读取新版失败：{e}"))?;
            std::fs::write(&desktop, &staged).map_err(|e| format!("替换主程序失败：{e}"))?;
            Ok(())
        })();
        match outcome {
            Ok(()) => {
                // 同步卸载入口版本号（仅为我档 HKCU；所有用户档由更新服务写 HKLM）。
                #[cfg(windows)]
                {
                    use winreg::enums::*;
                    let hkcu = winreg::RegKey::predef(HKEY_CURRENT_USER);
                    if let Ok(key) = hkcu.open_subkey_with_flags(
                        r"Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app",
                        KEY_WRITE,
                    ) {
                        if let Some(version) = setup
                            .parent()
                            .and_then(|p| std::fs::read(p.join("state-v2.json")).ok())
                            .and_then(|b| serde_json::from_slice::<serde_json::Value>(&b).ok())
                            .and_then(|v| {
                                v["status"]["available_version"]
                                    .as_str()
                                    .map(str::to_string)
                            })
                        {
                            let _ = key.set_value("DisplayVersion", &version);
                        }
                    }
                }
                write_log("patch applied; launching new version");
                if let Some(marker) = &fail_marker {
                    let _ = std::fs::remove_file(marker);
                }
                let _ = std::process::Command::new(&desktop).current_dir(dir).spawn();
                return Ok(());
            }
            Err(error) => {
                let _ = std::fs::remove_file(&desktop);
                let _ = std::fs::rename(&backup, &desktop);
                let message = format!("上次重启更新未完成：{error}，已回滚旧版，可点击重试");
                write_log(&message);
                if let Some(marker) = &fail_marker {
                    let _ = std::fs::write(marker, &message);
                }
                let _ = std::process::Command::new(&desktop).current_dir(dir).spawn();
                return Err(message);
            }
        }
    }
    let scope_arg = upgrade_scope_arg(dir);
    write_log(&format!("setup scope {scope_arg}"));
    // Launch setup through ShellExecuteExW, never CreateProcess: an unsigned
    // *setup.exe without an asInvoker manifest is caught by Windows installer
    // detection, and CreateProcess then fails with ERROR_ELEVATION_REQUIRED
    // (740) without showing UAC -- the owner\'s 1.3.3 restart loop. The shell
    // path either starts it directly (manifest present) or prompts once.
    // Machine scope still elevates inside setup via its own runas call.
    let params = format!(
        "--silent {scope_arg} --upgrade --no-launch --no-desktop --no-start-menu --dir \"{}\"",
        dir.display()
    );
    let result = shell_execute_wait(setup, &params, 600_000);
    let launch = dir.join("yanban-desktop.exe");
    match result {
        Ok(0) => {
            write_log("setup completed; launching new version");
            if let Some(marker) = &fail_marker {
                let _ = std::fs::remove_file(marker);
            }
            std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn()
                .map_err(|error| {
                    write_log(&format!("launch failed: {error}"));
                    "重启研伴失败".to_string()
                })?;
            Ok(())
        }
        Ok(code) => {
            let message = format!(
                "上次重启更新未完成：安装程序退出码 {code}（若取消了管理员确认，请重试并点「是」），可点击重试"
            );
            write_log(&format!("setup failed exit={code}"));
            if let Some(marker) = &fail_marker {
                let _ = std::fs::write(marker, &message);
            }
            let _ = std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn();
            Err(message)
        }
        Err(error) => {
            let message = format!("上次重启更新未完成：安装程序启动失败（{error}），可点击重试");
            write_log(&format!("setup spawn failed: {error}"));
            if let Some(marker) = &fail_marker {
                let _ = std::fs::write(marker, &message);
            }
            let _ = std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn();
            Err(message)
        }
    }
}

/// Translates a ShellExecuteExW failure into a human-readable message. Never
/// reports ERROR_SUCCESS (0) as success: a null process handle is a failure
/// even when the system error code is 0.
fn describe_shell_error(code: i32, os_message: &str) -> String {
    match code {
        0 => "系统未能启动安装程序（未取得进程句柄，错误码 0）".into(),
        2 | 3 => format!("找不到安装程序文件（错误码 {code}）"),
        5 => "系统拒绝启动安装程序（拒绝访问，错误码 5）".into(),
        740 => "启动安装程序需要管理员权限，请点「是」允许（错误码 740）".into(),
        1155 => format!("系统未能打开安装程序（没有可用的打开方式，错误码 {code}）"),
        _ => {
            let detail = os_message.trim();
            let detail = if detail.is_empty() || detail.contains("操作成功完成") {
                "未知错误"
            } else {
                detail
            };
            format!("启动安装程序失败（错误码 {code}：{detail}）")
        }
    }
}

/// ShellExecuteExW + wait + exit code. Returns the child exit code.
#[cfg(windows)]
fn shell_execute_wait(exe: &Path, params: &str, timeout_ms: u32) -> Result<i32, String> {
    use std::os::windows::ffi::OsStrExt;
    use windows_sys::Win32::Foundation::CloseHandle;
    use windows_sys::Win32::System::Threading::{GetExitCodeProcess, WaitForSingleObject};
    use windows_sys::Win32::UI::Shell::{ShellExecuteExW, SEE_MASK_NOCLOSEPROCESS, SHELLEXECUTEINFOW};
    use windows_sys::Win32::UI::WindowsAndMessaging::SW_HIDE;
    let wide = |text: &std::ffi::OsStr| {
        text.encode_wide().chain(Some(0)).collect::<Vec<u16>>()
    };
    let verb = wide(std::ffi::OsStr::new("open"));
    let file = wide(exe.as_os_str());
    let args = wide(std::ffi::OsStr::new(params));
    unsafe {
        let mut info = SHELLEXECUTEINFOW {
            cbSize: std::mem::size_of::<SHELLEXECUTEINFOW>() as u32,
            fMask: SEE_MASK_NOCLOSEPROCESS,
            lpVerb: verb.as_ptr(),
            lpFile: file.as_ptr(),
            lpParameters: args.as_ptr(),
            nShow: SW_HIDE,
            ..Default::default()
        };
        let launched = ShellExecuteExW(&mut info);
        if launched == 0 {
            let error = std::io::Error::last_os_error();
            let code = error.raw_os_error().unwrap_or(0);
            return Err(describe_shell_error(code, &error.to_string()));
        }
        if info.hProcess.is_null() {
            return Err("系统未能启动安装程序（未取得进程句柄）".into());
        }
        let done = WaitForSingleObject(info.hProcess, timeout_ms) == 0;
        let mut code: u32 = 1;
        let read = GetExitCodeProcess(info.hProcess, &mut code) != 0;
        CloseHandle(info.hProcess);
        if !done {
            return Err("安装程序超时".into());
        }
        if !read {
            return Err("无法读取安装程序退出码".into());
        }
        Ok(code as i32)
    }
}

#[cfg(not(windows))]
fn shell_execute_wait(_exe: &Path, _params: &str, _timeout_ms: u32) -> Result<i32, String> {
    Err("仅 Windows 支持".into())
}

#[cfg(test)]
mod scope_tests {
    use super::*;

    fn temp_dir(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("yanban-scope-{tag}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn machine_record_and_program_files_use_all_users() {
        let dir = temp_dir("machine");
        std::fs::write(
            dir.join("install.json"),
            br#"{"scope":"Machine","desktop":true,"start":true}"#,
        )
        .unwrap();
        assert_eq!(upgrade_scope_arg(&dir), "--all-users");
        let _ = std::fs::remove_dir_all(&dir);
        assert_eq!(
            upgrade_scope_arg(Path::new(r"C:\Program Files\Yanban")),
            "--all-users"
        );
        assert_eq!(
            upgrade_scope_arg(Path::new(r"D:\Program Files (x86)\Yanban")),
            "--all-users"
        );
    }

    #[test]
    fn helper_refuses_non_exe_artifacts() {
        let dir = temp_dir("artifact");
        let part = dir.join("setup.part");
        std::fs::write(&part, b"payload").unwrap();
        assert!(ensure_exe_artifact(&part).unwrap_err().contains("非 .exe"));
        let exe = dir.join("setup.exe");
        std::fs::write(&exe, b"payload").unwrap();
        assert!(ensure_exe_artifact(&exe).is_ok());
        assert!(ensure_exe_artifact(&dir.join("missing.exe")).is_err());
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn shell_error_zero_is_never_reported_as_success() {
        let message = describe_shell_error(0, "操作成功完成。");
        assert!(!message.contains("操作成功完成"), "{message}");
        assert!(message.contains("未能启动"), "{message}");
        assert!(describe_shell_error(740, "需要提升的权限").contains("管理员"));
        assert!(describe_shell_error(5, "拒绝访问").contains("拒绝访问"));
    }

    #[test]
    fn user_install_uses_current_user() {
        let dir = temp_dir("user");
        std::fs::write(
            dir.join("install.json"),
            br#"{"scope":"User","desktop":false,"start":false}"#,
        )
        .unwrap();
        assert_eq!(upgrade_scope_arg(&dir), "--current-user");
        let _ = std::fs::remove_dir_all(&dir);
        assert_eq!(
            upgrade_scope_arg(Path::new(r"C:\Users\chen\AppData\Local\Programs\Yanban")),
            "--current-user"
        );
    }

    #[test]
    fn watcher_names_unique_per_attempt_and_errors_human() {
        // 占用场景：旧守望文件被进程握住时，新尝试必须换名而不是覆盖固定名。
        let root = Path::new(r"C:\data\updates");
        let a = watcher_path(root, "111-1000");
        let b = watcher_path(root, "111-2000");
        assert_ne!(a, b);
        assert!(a.to_string_lossy().ends_with(".exe"));
        assert_ne!(attempt_suffix(), String::new());
        // os error 32 文案说人话，不甩原始错误码。
        let locked = std::io::Error::from_raw_os_error(32);
        let message = human_io_error("更新守望创建失败", &locked);
        assert!(message.contains("正被占用"), "{message}");
        assert!(message.contains("点重试继续"), "{message}");
        assert!(!message.contains("os error"), "{message}");
        let denied = std::io::Error::from_raw_os_error(5);
        assert!(human_io_error("更新包暂存失败", &denied).contains("没有写入权限"));
    }
}

/// 每次安装尝试用唯一后缀文件名（pid+毫秒时间戳）。
/// 根因（1.3.14 主人实机 os error 32）：守望进程最长轮询 10 分钟，
/// 上一次尝试的 install-helper.exe 还在运行时，固定名删除被忽略、
/// 覆盖拷贝撞上运行中 exe 的文件锁。唯一名从根上避开占用，
/// 旧守望文件只做尽力清理，删不掉不影响本次。
fn attempt_suffix() -> String {
    let ms = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0);
    format!("{}-{ms}", std::process::id())
}

fn watcher_path(root: &Path, suffix: &str) -> PathBuf {
    root.join(format!("install-helper-{suffix}.exe"))
}

/// 错误文案说人话：不把 os error 原文甩给用户，只给原因类别+重试入口。
fn human_io_error(action: &str, error: &std::io::Error) -> String {
    let reason = match error.raw_os_error() {
        Some(32) | Some(33) => "相关文件正被占用",
        Some(5) => "没有写入权限",
        Some(28) => "磁盘空间不足",
        _ => "系统暂时无法完成这一步",
    };
    format!("{action}：{reason}，点重试继续")
}

/// 写文件带短重试：更新服务可能正读 pending/result，瞬时占用不直接报错。
fn write_with_retry(path: &Path, bytes: &[u8]) -> std::io::Result<()> {
    let mut last: Option<std::io::Error> = None;
    for attempt in 0..5 {
        match std::fs::write(path, bytes) {
            Ok(()) => return Ok(()),
            Err(e) => {
                last = Some(e);
                if attempt < 4 {
                    std::thread::sleep(Duration::from_millis(200));
                }
            }
        }
    }
    Err(last.expect("write retry keeps last error"))
}

fn update_data_dir() -> Result<PathBuf, String> {
    let base = std::env::var_os("ProgramData").map(PathBuf::from).ok_or("ProgramData 不可用")?;
    Ok(base.join("Yanban"))
}

fn install_via_update_service(
    app: &tauri::AppHandle,
    s: &tauri::State<'_, Updates>,
    release: &yanban_core::update::auto::PreparedRelease,
    artifact: &Path,
    dir: &Path,
) -> Result<(), String> {
    let fail = |message: String| -> String {
        let _ = s.engine.change_phase_pending();
        s.engine.note_install_failure(&message);
        let _ = app.emit("update-status", s.engine.status());
        message
    };
    let sha = release.sha256.clone().ok_or_else(|| fail("缺少已校验的 SHA-256，无法确认更新包".into()))?;
    let data = update_data_dir().map_err(fail)?;
    let updates_dir = data.join("updates");
    std::fs::create_dir_all(&updates_dir)
        .map_err(|e| fail(human_io_error("更新目录不可用", &e)))?;
    // 暂存包同样用唯一名：上一轮服务可能还握着固定名文件句柄。
    let suffix = attempt_suffix();
    let staged = if release.artifact_kind == "patch" {
        updates_dir.join(format!("Yanban-{}-desktop-{suffix}.exe", release.version))
    } else {
        updates_dir.join(format!("Yanban-{}-setup-{suffix}.exe", release.version))
    };
    std::fs::copy(artifact, &staged)
        .map_err(|e| fail(human_io_error("更新包暂存失败", &e)))?;
    let _ = std::fs::remove_file(data.join("update-result.json"));
    let pending = serde_json::json!({
        "version": release.version,
        "sha256": sha,
        "setup": staged.to_string_lossy(),
        "dir": dir.to_string_lossy(),
        "pid": std::process::id(),
        "kind": release.artifact_kind,
        "asset": release.artifact_name,
    });
    write_with_retry(
        &data.join("update-pending.json"),
        &serde_json::to_vec(&pending).unwrap_or_default(),
    )
    .map_err(|e| fail(human_io_error("更新请求写入失败", &e)))?;
    // 守望进程：等服务写 result，成功后拉起新版；失败把错误留给下次启动界面显示。
    let current = std::env::current_exe().map_err(|_| fail("当前构件路径不可用".into()))?;
    // 旧固定名守望尽力清理（还在跑就删不掉，无妨）；本次用唯一名，
    // 不再覆盖运行中的守望 exe（os error 32 根因）。
    let _ = std::fs::remove_file(s.engine.root.join("install-helper.exe"));
    let watcher = watcher_path(&s.engine.root, &suffix);
    std::fs::copy(&current, &watcher)
        .map_err(|e| fail(human_io_error("更新守望创建失败", &e)))?;
    use std::os::windows::process::CommandExt;
    std::process::Command::new(&watcher)
        .arg("--update-watcher")
        .arg(data.join("update-result.json"))
        .arg(dir)
        .creation_flags(0x08000000)
        .spawn()
        .map_err(|e| fail(human_io_error("更新守望启动失败", &e)))?;
    let status = std::process::Command::new("schtasks")
        .args(["/run", "/tn", "YanbanUpdateService"])
        .creation_flags(0x08000000)
        .status();
    match status {
        Ok(st) if st.success() => {}
        _ => {
            return Err(fail(
                "系统更新服务激活失败：未找到 YanbanUpdateService。请重新运行安装包修复（所有用户安装）后点重试；更新不会改走管理员弹窗。".into(),
            ));
        }
    }
    s.engine.mark_installing()?;
    let _ = app.emit("update-status", s.engine.status());
    let app2 = app.clone();
    std::thread::spawn(move || {
        std::thread::sleep(Duration::from_millis(220));
        app2.exit(0);
    });
    Ok(())
}

/// 守望进程：轮询更新服务 result，成功拉起新版研伴，失败静默退出（错误已落盘）。
pub fn run_update_watcher(result_path: &Path, dir: &Path) -> Result<(), String> {
    for _ in 0..1200 {
        if let Ok(bytes) = std::fs::read(result_path) {
            if let Ok(value) = serde_json::from_slice::<serde_json::Value>(&bytes) {
                if value["ok"].as_bool() == Some(true) {
                    let exe = dir.join("yanban-desktop.exe");
                    let _ = std::process::Command::new(&exe).current_dir(dir).spawn();
                }
                return Ok(());
            }
        }
        std::thread::sleep(Duration::from_millis(500));
    }
    Ok(())
}
