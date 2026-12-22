//! Permission mode, approval response and audit query commands.
use crate::Services;
use serde::Serialize;
use yanban_core::permission::{AuditRecord, PermissionMode, PermissionRequestView};

#[derive(Serialize)]
pub struct PermissionOption {
    pub key: String,
    pub label: String,
    pub description: String,
}

#[derive(Serialize)]
pub struct PermissionModeView {
    pub mode: String,
    pub label: String,
    pub timeout_ms: u64,
    pub options: Vec<PermissionOption>,
}

fn view(services: &Services) -> PermissionModeView {
    let mode = services.eco.permissions.mode();
    PermissionModeView {
        mode: mode.key().into(),
        label: mode.label().into(),
        timeout_ms: services.eco.permissions.timeout_ms(),
        options: PermissionMode::ALL
            .iter()
            .map(|mode| PermissionOption {
                key: mode.key().into(),
                label: mode.label().into(),
                description: mode.description().into(),
            })
            .collect(),
    }
}

fn sync_preference(services: &Services, mode: PermissionMode) -> Result<(), String> {
    let mut prefs = services.executor.models.settings.get()?;
    if prefs.permission_mode != mode.key() {
        prefs.permission_mode = mode.key().into();
        services.executor.models.settings.save(prefs)?;
    }
    services.eco.permissions.set_mode(mode);
    Ok(())
}

#[tauri::command]
pub fn permission_mode_get(services: tauri::State<'_, Services>) -> Result<PermissionModeView, String> {
    Ok(view(&services))
}

#[tauri::command]
pub fn permission_mode_set(mode: String, services: tauri::State<'_, Services>) -> Result<PermissionModeView, String> {
    let parsed = PermissionMode::from_key(&mode)?;
    sync_preference(&services, parsed)?;
    let current = view(&services);
    let _ = tauri::Emitter::emit(&services.app, "yanban://permission/mode", current.mode.clone());
    Ok(current)
}

#[tauri::command]
pub fn permission_respond(request_id: String, allow: bool, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.eco.permissions.respond(&request_id, allow)
}

#[tauri::command]
pub fn permission_seen(request_id: String, services: tauri::State<'_, Services>) -> Result<PermissionRequestView, String> {
    services.eco.permissions.mark_seen(&request_id)
}

#[tauri::command]
pub fn permission_pending(services: tauri::State<'_, Services>) -> Result<Vec<PermissionRequestView>, String> {
    Ok(services.eco.permissions.pending_views())
}

#[tauri::command]
pub fn permission_audit_list(limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<AuditRecord>, String> {
    services.eco.permissions.audit_list(limit.unwrap_or(100))
}

#[tauri::command]
pub fn permission_audit_path(services: tauri::State<'_, Services>) -> Result<String, String> {
    Ok(services.eco.permissions.audit_path().display().to_string())
}
