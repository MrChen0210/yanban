#[cfg(target_os = "android")]
static NATIVE: std::sync::OnceLock<tauri::plugin::PluginHandle<tauri::Wry>> =
    std::sync::OnceLock::new();
pub fn plugin() -> tauri::plugin::TauriPlugin<tauri::Wry> {
    tauri::plugin::Builder::new("yanban-update")
        .setup(|_app, _api| {
            #[cfg(target_os = "android")]
            NATIVE
                .set(_api.register_android_plugin("cn.yanban.app", "UpdatePlugin")?)
                .map_err(|_| std::io::Error::other("更新插件重复初始化"))?;
            Ok(())
        })
        .build()
}
#[cfg(target_os = "android")]
pub async fn install(path: &std::path::Path, version: &str) -> Result<(), String> {
    let _: serde_json::Value = NATIVE
        .get()
        .ok_or("系统安装器未就绪")?
        .run_mobile_plugin_async(
            "install",
            serde_json::json!({"path":path.display().to_string(),"version":version}),
        )
        .await
        .map_err(|_| "系统安装未确认 / 权限未授予".to_string())?;
    Ok(())
}
