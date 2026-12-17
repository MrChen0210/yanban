//! Shared shell glue: Rust owns all policy; JS renders status and invokes commands.
use std::{path::PathBuf, sync::Arc};
use tauri::{Emitter, Manager};
use yanban_core::update::{self, install, Config, Phase, Status, Updater};

pub struct Updates {
    pub probe_pending: std::sync::atomic::AtomicBool,
    pub engine: Arc<Updater>,
    // Used by the Android installer path; the Windows setup-install path uses the
    // current executable's directory. Kept for both targets.
    #[allow(dead_code)]
    pub data: PathBuf,
}
pub fn data_dir(app: &tauri::AppHandle) -> Result<PathBuf, String> {
    if let Some(dir) = std::env::var_os("YANBAN_DATA_DIR") {
        return Ok(PathBuf::from(dir));
    }
    app.path()
        .app_data_dir()
        .map_err(|_| "应用数据目录不可用".into())
}
pub fn setup(app: &tauri::AppHandle, preview: bool) -> Result<(), String> {
    let data = data_dir(app)?;
    let root = std::env::var_os("YANBAN_UPDATE_ROOT")
        .map(PathBuf::from)
        .unwrap_or_else(|| data.join("updates-v1"));
    // Resolution order: an explicit YANBAN_UPDATE_CONFIG (a missing file
    // disables updates for isolated tests), the local data override used by
    // local-test drills, then the built-in official GitHub Release channel.
    let env_path = std::env::var_os("YANBAN_UPDATE_CONFIG").map(PathBuf::from);
    let data_path = data.join("update-channel.json");
    let config: Option<Config> = if let Some(path) = env_path {
        if path.exists() {
            Some(serde_json::from_slice(&std::fs::read(&path).map_err(|_| "更新配置不可读")?)
                .map_err(|_| "更新配置无效")?)
        } else {
            None
        }
    } else if data_path.exists() {
        Some(serde_json::from_slice(&std::fs::read(&data_path).map_err(|_| "更新配置不可读")?)
            .map_err(|_| "更新配置无效")?)
    } else {
        Some(update::production_config())
    };
    let platform = if cfg!(target_os = "android") {
        "android"
    } else {
        "windows"
    };
    let engine = Updater::open(root, config, platform, yanban_core::VERSION, preview)?;
    app.manage(Updates {
        probe_pending: std::sync::atomic::AtomicBool::new(false),
        engine: engine.clone(),
        data,
    });
    let a = app.clone();
    tauri::async_runtime::spawn(async move {
        if let Err(e) = post_restart(&a, &engine).await {
            engine.fail(update::user_message(&e).to_string(), e);
            // Keep the diagnostic visible while the helper restores the previous build.
            let _ = a.emit("update-status", engine.status());
            return;
        }
        if engine.config.is_some()
            && !matches!(
                engine.status().phase,
                Phase::Complete
                    | Phase::RolledBack
                    | Phase::PostRestart
                    | Phase::Installing
                    | Phase::PendingRestart
                    | Phase::PendingSystem
            )
        {
            automatic(&a, &engine).await;
        }
        let _ = a.emit("update-status", engine.status());
        // Hourly checks have bounded per-request/download deadlines.
        loop {
            tokio::time::sleep(std::time::Duration::from_secs(3600)).await;
            if engine.config.is_some() {
                automatic(&a, &engine).await;
            }
        }
    });
    Ok(())
}
async fn automatic(app: &tauri::AppHandle, engine: &Updater) {
    if let Ok(s) = engine.check().await {
        let _ = app.emit("update-status", &s);
        if s.phase == Phase::Available {
            let _ = engine.download().await;
        }
    }
    let _ = app.emit("update-status", engine.status());
}
#[tauri::command]
pub fn update_status(s: tauri::State<'_, Updates>) -> Status {
    s.engine.status()
}
#[tauri::command]
pub async fn check_update(
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<Status, String> {
    let engine = s.engine.clone();
    let result = engine.check().await;
    let _ = app.emit("update-status", engine.status());
    result
}
#[tauri::command]
pub async fn download_update(
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<Status, String> {
    let engine = s.engine.clone();
    let result = engine.download().await;
    let _ = app.emit("update-status", engine.status());
    result
}
#[tauri::command]
pub async fn install_update(
    app: tauri::AppHandle,
    s: tauri::State<'_, Updates>,
) -> Result<(), String> {
    if s.engine.status().phase != Phase::PendingRestart
        && s.engine.status().phase != Phase::PendingSystem
    {
        return Err("更新尚未完成校验".into());
    }
    let (r, path) = match s.engine.validated_artifact() {
        Ok(v) => v,
        Err(e) => {
            s.engine.fail(update::user_message(&e).to_string(), e.clone());
            return Err(e);
        }
    };
    #[cfg(not(target_os = "android"))]
    {
        // Never interrupt active/queued model work.
        let services = app.state::<crate::Services>();
        let snap = services.session.snapshot()?;
        if snap.counts.running > 0 || snap.counts.queued > 0 {
            return Err("请等待运行和排队任务完成后重启".into());
        }
        // The SHA/signature-validated Windows artifact is the setup installer.
        let current = std::env::current_exe().map_err(|_| "当前构件路径不可用")?;
        let dir = current.parent().ok_or("当前安装目录不可用")?.to_owned();
        // Decide install scope from where this executable lives: under Program
        // Files we need an all-users (UAC-elevated) update; a per-user dir uses
        // the current user. The setup handles the UAC prompt itself.
        let dir_text = dir.to_string_lossy().to_lowercase();
        let under_program_files = [
            std::env::var("ProgramFiles").ok(),
            std::env::var("ProgramFiles(x86)").ok(),
        ]
        .into_iter()
        .flatten()
        .any(|pf| {
            let pf = pf.trim_end_matches(['\\', '/']).to_lowercase();
            !pf.is_empty() && dir_text.starts_with(&pf)
        });
        // For a per-user install, confirm we can write before touching anything.
        // For an all-users (Program Files) install we must NOT probe: the running
        // app is not elevated, and setup raises UAC when applying the update.
        if !under_program_files {
            let probe = dir.join(format!(".yanban-{}", yanban_core::crypto::random_hex(8)?));
            std::fs::File::create_new(&probe)
                .map_err(|_| "此位置需要管理员权限。请以管理员身份运行研伴，再点击重启并更新。")?;
            std::fs::remove_file(&probe).map_err(|_| "安装目录无法替换文件")?;
        }
        // Stage the verified installer under a stable .exe name inside the update
        // cache (writable), then run it silently against the install directory.
        let setup_exe = s
            .engine
            .root
            .join(format!("yanban-{}-setup.exe", r.manifest.payload.version));
        std::fs::copy(&path, &setup_exe).map_err(|_| "安装包暂存失败")?;
        if yanban_core::update::hash_file(&setup_exe)?
            != r.manifest.payload.artifacts["windows"].sha256
        {
            return Err("安装包暂存校验失败".into());
        }
        // Record intent so the next launch can confirm the new version installed.
        update::gate::atomic_json(
            &s.engine.root.join("setup-pending.json"),
            &serde_json::json!({
                "version": r.manifest.payload.version,
                "setup_sha256": r.manifest.payload.artifacts["windows"].sha256,
            }),
        )?;
        let log = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(s.engine.root.join("setup-install.log"))
            .ok();
        let log_err = log.as_ref().and_then(|f| f.try_clone().ok());
        s.engine.change(|j| j.status.phase = Phase::Installing)?;
        use std::os::windows::process::CommandExt;
        // In-place silent update into the current directory: `--update` overwrites
        // the existing install (no empty-dir check), `--no-launch` avoids relaunch,
        // and `--wait-pid` lets setup wait for this process to exit so it can
        // replace the running executable.
        let scope_flag = if under_program_files {
            "--all-users"
        } else {
            "--current-user"
        };
        let mut cmd = std::process::Command::new(&setup_exe);
        cmd.arg("--silent")
            .arg("--no-launch")
            .arg("--update")
            .arg(scope_flag)
            .arg("--dir")
            .arg(&dir)
            .arg("--no-desktop")
            .arg("--no-start-menu")
            .arg("--wait-pid")
            .arg(std::process::id().to_string())
            .current_dir(&dir)
            .creation_flags(0x08000000);
        if let Some(f) = log {
            cmd.stdout(f);
        }
        if let Some(f) = log_err {
            cmd.stderr(f);
        }
        let mut child = match cmd.spawn() {
            Ok(child) => child,
            Err(e) => {
                let _ = std::fs::remove_file(s.engine.root.join("setup-pending.json"));
                s.engine.change(|j| j.status.phase = Phase::PendingRestart)?;
                return Err(format!("安装包启动失败：{e}"));
            }
        };
        // Give the installer a brief window to fail fast (bad args / missing
        // privilege) so we can keep this session alive instead of exiting into
        // a failed install. If it is still running after the grace period we
        // assume a real install and exit so it can replace this executable.
        let deadline = tokio::time::Instant::now() + tokio::time::Duration::from_millis(1500);
        while tokio::time::Instant::now() < deadline {
            match child.try_wait() {
                Ok(Some(status)) if status.success() => break,
                Ok(Some(status)) => {
                    let _ = std::fs::remove_file(s.engine.root.join("setup-pending.json"));
                    s.engine.change(|j| j.status.phase = Phase::PendingRestart)?;
                    let msg = format!(
                        "安装未完成，请检查安装包或管理员权限后重试（退出码 {:?}，详见 update.log / setup-install.log）",
                        status.code()
                    );
                    update::log_update(&s.engine.root, &msg);
                    s.engine.change(|j| j.status.error = Some(
                        "安装未完成，请重试或手动运行安装包".into(),
                    ))?;
                    return Err(msg);
                }
                _ => {}
            }
            tokio::time::sleep(tokio::time::Duration::from_millis(100)).await;
        }
        // Installer is running (or already finished successfully). Exit so the
        // setup can replace the running executable; next launch confirms version.
        app.exit(0);
        Ok(())
    }
    #[cfg(target_os = "android")]
    {
        update::install::backup_data(&s.data, &s.engine.root.join("data-backup"))?;
        s.engine.change(|j| j.status.phase = Phase::PendingSystem)?;
        match crate::update_android::install(&path, &r.manifest.payload.version).await {
            Ok(()) => Ok(()),
            Err(e) => {
                s.engine.fail(update::user_message(&e).to_string(), e.clone());
                Err(e)
            }
        }
    }
}
async fn post_restart(app: &tauri::AppHandle, engine: &Updater) -> Result<(), String> {
    let tx_path = engine.root.join("transaction.json");
    if engine.root.join("rolled-back.json").exists() {
        engine.change(|j| {
            j.status.phase = Phase::RolledBack;
            j.status.error = Some("候选重启验证失败，已恢复上一版和数据".into());
        })?;
        return Ok(());
    }
    // setup-installer update path: confirm on the next launch that the running
    // version matches the version we asked the silent installer to apply.
    let setup_pending = engine.root.join("setup-pending.json");
    if setup_pending.exists() {
        let wanted = std::fs::read(&setup_pending)
            .ok()
            .and_then(|b| serde_json::from_slice::<serde_json::Value>(&b).ok())
            .and_then(|v| v["version"].as_str().map(str::to_string));
        let matches = wanted.as_deref() == Some(yanban_core::VERSION);
        let _ = std::fs::remove_file(&setup_pending);
        if matches {
            #[cfg(windows)]
            {
                let exe = std::env::current_exe().map_err(|_| "运行路径无效")?;
                install::refresh_registration(&exe, yanban_core::VERSION)?;
            }
            engine.change(|j| {
                j.status.phase = Phase::Complete;
                j.status.error = None;
            })?;
        } else {
            engine.change(|j| {
                j.status.phase = Phase::Failed;
                j.status.error = Some("安装未生效，请重试或手动运行安装包".into());
            })?;
        }
        return Ok(());
    }
    if !tx_path.exists() {
        return Ok(());
    }
    let tx: install::Transaction =
        serde_json::from_slice(&std::fs::read(&tx_path).map_err(|_| "安装事务不可读")?)
            .map_err(|_| "安装事务无效")?;
    let trust = &engine.config.as_ref().ok_or("重启验证缺少受信通道")?.trust;
    update::validate_release(&tx.release, trust, update::now_ms(), false)?;
    if tx.version != yanban_core::VERSION || tx.release.manifest.payload.version != tx.version {
        return Err("运行版本与安装事务不符".into());
    }
    engine.change(|j| j.status.phase = Phase::PostRestart)?;
    let current = std::env::current_exe().map_err(|_| "运行路径无效")?;
    if current != tx.current || tx.root != engine.root || tx.data_dir != data_dir(app)? {
        return Err("更新位置不匹配".into());
    }
    update::verify_artifact(&tx.release.manifest.payload, "windows", &current, trust)?;
    // Post-restart policy checks use the same signed Muse route and real model dispatch.
    // This performs no channel mutation and emits no new publication proof.
    let payload = current.clone();
    let data = data_dir(app)?;
    let token = data.join("muse-v1/token");
    let m = tx.release.manifest.payload.clone();
    let previous = tx.previous.clone();
    let endpoint = format!(
        "http://127.0.0.1:{}",
        std::env::var("YANBAN_MUSE_PORT").unwrap_or_else(|_| "3471".into())
    );
    // The startup probe checks local data, window and authenticated dispatch. Android artifact
    // belongs to the publication verifier and is not redownloaded during Windows restart.
    app.state::<Updates>()
        .probe_pending
        .store(true, std::sync::atomic::Ordering::Release);
    let proof = tauri::async_runtime::spawn_blocking(move || {
        update::verify::runtime_check(&m, &endpoint, &token, &payload, &previous, &data)
    })
    .await
    .map_err(|_| "重启检查执行失败")??;
    #[cfg(windows)]
    install::refresh_registration(&tx.current, yanban_core::VERSION)?;
    update::gate::atomic_json(&engine.root.join("restart-ok.json"), &proof)?;
    engine.change(|j| j.status.phase = Phase::Complete)?;
    let _ = std::fs::remove_file(tx_path);
    Ok(())
}
