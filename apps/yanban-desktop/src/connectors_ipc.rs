//! IPC only: shared Rust hub owns connector behavior on both platforms.
use super::*;
use yanban_core::connector_store::View;
use yanban_core::connectors::Config;
fn current(services: &Services) -> String {
    services
        .session
        .snapshot()
        .ok()
        .and_then(|s| s.current_task_id)
        .map(|id| id.to_string())
        .unwrap_or_default()
}
#[tauri::command]
pub fn connector_directory(services: tauri::State<'_, Services>) -> Result<View, String> {
    services
        .eco
        .connectors
        .view("default-project", &current(&services))
}
#[tauri::command]
pub async fn save_connector(
    config: Config,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    services.eco.connectors.save(config).await
}
#[tauri::command]
pub async fn connect_connector(
    connector_id: String,
    services: tauri::State<'_, Services>,
) -> Result<String, String> {
    let r = services.eco.connectors.connect(&connector_id).await;
    let _ = services.app.emit("connector-updated", ());
    r
}
#[tauri::command]
pub async fn disconnect_connector(
    connector_id: String,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    services.eco.connectors.disconnect(&connector_id).await
}
#[tauri::command]
pub async fn delete_connector(
    connector_id: String,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    services.eco.connectors.delete(&connector_id).await?;
    #[cfg(target_os="android")]
    crate::credentials::delete_connector(&connector_id).await?;
    services.eco.update(|s| {
        let mut selection = s.snapshot().selection;
        selection.connector_ids.retain(|c| c != &connector_id);
        s.set_selection(selection)
    })
}
#[tauri::command]
pub async fn save_connector_secret(
    connector_id: String,
    secret: String,
    services: tauri::State<'_, Services>,
) -> Result<String, String> {
    #[cfg(target_os = "android")]
    {
        crate::credentials::save_connector(&connector_id, &secret).await?;
        return Ok(format!(
            "env:YANBAN_CONNECTOR_{}",
            connector_id.replace('-', "_").to_uppercase()
        ));
    }
    #[cfg(not(target_os = "android"))]
    services.eco.connectors.save_secret(&connector_id, &secret)
}
#[tauri::command]
pub fn set_connector_policy(
    scope: String,
    key: String,
    connector_id: String,
    tool: Option<String>,
    enabled: Option<bool>,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    services
        .eco
        .connectors
        .policy(&scope, &key, &connector_id, tool, enabled)
}
#[tauri::command]
pub fn approve_connector_call(
    token: String,
    allow: bool,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    services.eco.connectors.approve(&token, allow)
}
#[tauri::command]
pub fn request_connector_call(
    connector_id: String,
    tool: String,
    args: serde_json::Value,
    services: tauri::State<'_, Services>,
) -> Result<core::connector_store::Approval, String> {
    let task = current(&services);
    let risk = services
        .eco
        .connectors
        .tools(&[connector_id.clone()], "default-project", &task)
        .iter()
        .find(|(_, t)| t.name == tool)
        .map(|(_, t)| t.risk().to_string())
        .ok_or("工具未连接或已停用")?;
    services
        .eco
        .connectors
        .request_approval(&connector_id, &tool, args, &task, &risk)
}
#[tauri::command]
pub async fn call_connector_tool(
    connector_id: String,
    tool: String,
    args: serde_json::Value,
    approval: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<serde_json::Value, String> {
    services
        .eco
        .connectors
        .call(
            &connector_id,
            &tool,
            args,
            "default-project",
            &current(&services),
            "manual-test",
            approval.as_deref(),
        )
        .await
}
pub fn infos(services: &Services) -> Vec<ConnectorInfo> {
    services
        .eco
        .connectors
        .view("default-project", &current(services))
        .map(|v| {
            v.cards
                .into_iter()
                .map(|c| ConnectorInfo {
                    id: c.entry.id,
                    name: c.entry.name,
                    kind: c
                        .config
                        .as_ref()
                        .map(|c| c.transport.clone())
                        .unwrap_or("mcp".into()),
                    status: c.status.label().into(),
                })
                .collect()
        })
        .unwrap_or_default()
}
