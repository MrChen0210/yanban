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
            tokio::time::sleep(Duration::from_secs(6 * 3600)).await;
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

#[tauri::command]
pub async fn install_update(app: tauri::AppHandle, s: tauri::State<'_, Updates>) -> Result<(), String> {
    let (release, artifact) = match s.engine.validated_artifact() {
        Ok(value) => value,
        Err(error) => {
            let _ = s.engine.fail("checksum", error.clone());
            let _ = app.emit("update-status", s.engine.status());
            return Err(error);
        }
    };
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
        s.engine.mark_installing()?;
        let _ = app.emit("update-status", s.engine.status());
        use std::os::windows::process::CommandExt;
        let helper = s.engine.root.join("install-helper.exe");
        let _ = std::fs::remove_file(&helper);
        if std::fs::copy(&current, &helper).is_err() {
            let _ = s.engine.change_phase_pending();
            let _ = app.emit("update-status", s.engine.status());
            return Err("安装助手创建失败".into());
        }
        if std::process::Command::new(&helper)
            .arg("--update-helper")
            .arg(&artifact)
            .arg(std::process::id().to_string())
            .arg(&dir)
            .creation_flags(0x08000000)
            .spawn()
            .is_err()
        {
            let _ = s.engine.change_phase_pending();
            let _ = app.emit("update-status", s.engine.status());
            return Err("安装助手启动失败".into());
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
pub fn run_update_helper(setup: &Path, pid: u32, dir: &Path) -> Result<(), String> {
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
    let deadline = std::time::Instant::now() + Duration::from_secs(90);
    while process_alive(pid) && std::time::Instant::now() < deadline {
        std::thread::sleep(Duration::from_millis(200));
    }
    if process_alive(pid) {
        write_log("parent still alive after 90s; starting setup anyway");
    }
    use std::os::windows::process::CommandExt;
    let scope_arg = upgrade_scope_arg(dir);
    write_log(&format!("setup scope {scope_arg}"));
    let output = std::process::Command::new(setup)
        .args(["--silent", scope_arg, "--upgrade", "--no-launch", "--no-desktop", "--no-start-menu"])
        .arg("--dir")
        .arg(dir)
        .creation_flags(0x08000000)
        .output();
    let launch = dir.join("yanban-desktop.exe");
    match output {
        Ok(output) if output.status.success() => {
            write_log("setup completed; launching new version");
            std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn()
                .map_err(|error| {
                    write_log(&format!("launch failed: {error}"));
                    "重启研伴失败".to_string()
                })?;
            Ok(())
        }
        Ok(output) => {
            let stderr = String::from_utf8_lossy(&output.stderr);
            let stdout = String::from_utf8_lossy(&output.stdout);
            write_log(&format!(
                "setup failed exit={} stdout={} stderr={}",
                output.status.code().unwrap_or(-1),
                stdout.trim(),
                stderr.trim()
            ));
            let _ = std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn();
            Err(format!(
                "安装程序失败（退出码 {}），已尝试恢复研伴",
                output.status.code().unwrap_or(-1)
            ))
        }
        Err(error) => {
            write_log(&format!("setup spawn failed: {error}"));
            let _ = std::process::Command::new(&launch)
                .current_dir(dir)
                .spawn();
            Err("安装程序启动失败，已尝试恢复研伴".into())
        }
    }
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
}
