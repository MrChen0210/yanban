//! Platform glue; aggregation, timeouts, statistics and normalization live in core.
use crate::Services;
use yanban_core::usage::{Config, Snapshot};
#[tauri::command]
pub fn usage_snapshot(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.usage.snapshot()
}
#[tauri::command]
pub async fn refresh_usage(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let magpie = services.magpie.config()?;
    let mut config = Config::from_env(magpie.as_ref());
    if config.xingchi_url.is_some() && config.xingchi_key.is_none() {
        config.xingchi_key =
            crate::agents::xingchi_usage_key(config.xingchi_url.as_deref().unwrap_or(""));
    }
    services.executor.usage.refresh(config).await
}
