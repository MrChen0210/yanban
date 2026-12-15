//! Shared shell glue: Rust owns all policy; JS renders status and invokes commands.
use std::{path::PathBuf, sync::Arc};
use tauri::{Emitter, Manager};
use yanban_core::update::{self, install, Config, Phase, Status, Updater};

pub struct Updates {
    pub probe_pending: std::sync::atomic::AtomicBool,
    pub engine: Arc<Updater>,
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
            engine.fail(e);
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
            s.engine.fail(e.clone());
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
        let current = std::env::current_exe().map_err(|_| "当前构件路径不可用")?;
        let dir = current.parent().ok_or("当前安装目录不可用")?;
        let probe = dir.join(format!(".yanban-{}", yanban_core::crypto::random_hex(8)?));
        std::fs::File::create_new(&probe)
            .map_err(|_| "此位置需要管理员权限。请以管理员身份运行研伴，再点击重启并更新。")?;
        std::fs::remove_file(probe).map_err(|_| "安装目录无法替换文件")?;
        let trust = s.engine.config.as_ref().ok_or("通道未配置")?.trust.clone();
        install::prepare(
            &s.engine.root,
            &s.data,
            &current,
            yanban_core::VERSION,
            r,
            trust,
            path,
        )?;
        let helper = s.engine.root.join("install-helper.exe");
        if std::fs::copy(&current, &helper).is_err() {
            let _ = std::fs::remove_file(s.engine.root.join("transaction.json"));
            return Err("安装助手创建失败".into());
        }
        s.engine.change(|j| j.status.phase = Phase::Installing)?;
        use std::os::windows::process::CommandExt;
        if std::process::Command::new(helper)
            .arg("--update-helper")
            .arg(s.engine.root.join("transaction.json"))
            .arg(std::process::id().to_string())
            .creation_flags(0x08000000)
            .spawn()
            .is_err()
        {
            let _ = std::fs::remove_file(s.engine.root.join("transaction.json"));
            s.engine
                .change(|j| j.status.phase = Phase::PendingRestart)?;
            return Err("安装助手启动失败".into());
        }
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
                s.engine.fail(e.clone());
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
    let candidate = current.clone();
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
        update::verify::runtime_check(&m, &endpoint, &token, &candidate, &previous, &data)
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
