//! Plugin registry IPC: upload manifest -> validate -> install real skills ->
//! remove -> tools/skills disappear from the task tool set.
use super::*;
use yanban_core::plugins::{PluginStore, PluginView};

#[tauri::command]
pub fn plugin_view(services: tauri::State<'_, Services>) -> Result<PluginView, String> {
    Ok(services.plugins.lock().map_err(|_| "插件注册表不可用")?.view())
}

#[tauri::command]
pub async fn plugin_upload(filename: String, bytes: Vec<u8>, services: tauri::State<'_, Services>) -> Result<PluginView, String> {
    let manifest = PluginStore::manifest_from_bytes(&filename, &bytes)?;
    PluginStore::validate_manifest(&manifest)?;
    let skills = PluginStore::skills_from_manifest(&manifest)?;
    let eco = services.eco.clone();
    let manifest_for_install = manifest.clone();
    let installed = tauri::async_runtime::spawn_blocking(move || {
        let mut installed_ids: Vec<String> = Vec::new();
        for skill in &skills {
            let pairs = vec![("SKILL.md".to_string(), skill.markdown().into_bytes())];
            let item = match eco.skills.import_folder(&pairs, ecosystem::now_ms()) {
                Ok(item) => item,
                Err(error) => {
                    for id in &installed_ids {
                        if let Ok(item) = eco.update(|s| s.uninstall_skill(id.as_str())) {
                            let _ = eco.skills.remove_package(&item);
                        }
                    }
                    return Err(error);
                }
            };
            let id = item.skill.id.clone();
            if let Err(error) = eco.update(|s| s.install_skill(item, false)) {
                for id in &installed_ids {
                    if let Ok(item) = eco.update(|s| s.uninstall_skill(id)) {
                        let _ = eco.skills.remove_package(&item);
                    }
                }
                return Err(error);
            }
            installed_ids.push(id);
        }
        Ok::<Vec<String>, String>(installed_ids)
    })
    .await
    .map_err(|_| "插件安装任务失败")??;
    let mut store = services.plugins.lock().map_err(|_| "插件注册表不可用")?;
    if let Err(error) = store.record_install(&manifest_for_install, installed.clone(), ecosystem::now_ms()) {
        // Roll back skills if the registry rejected the duplicate.
        for id in installed {
            if let Ok(item) = services.eco.update(|s| s.uninstall_skill(id.as_str())) {
                let _ = services.eco.skills.remove_package(&item);
            }
        }
        return Err(error);
    }
    store.archive_manifest(&manifest_for_install.id, &manifest_for_install)?;
    let view = store.view();
    drop(store);
    let _ = services.app.emit("ecosystem-updated", ());
    Ok(view)
}

#[tauri::command]
pub fn plugin_remove(plugin_id: String, services: tauri::State<'_, Services>) -> Result<PluginView, String> {
    let mut store = services.plugins.lock().map_err(|_| "插件注册表不可用")?;
    let record = store.remove(&plugin_id)?;
    for id in &record.skill_ids {
        if let Ok(item) = services.eco.update(|s| s.uninstall_skill(id)) {
            // 本地改过的副本保留在技能库目录中，不随插件移除被静默删除。
            let _ = services.eco.skills.remove_package_guarded(&item, false);
        }
    }
    store.remove_archive(&plugin_id);
    let view = store.view();
    drop(store);
    let _ = services.app.emit("ecosystem-updated", ());
    Ok(view)
}
