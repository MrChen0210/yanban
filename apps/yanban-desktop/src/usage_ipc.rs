//! Platform glue; aggregation, timeouts, statistics and normalization live in core.
use crate::Services;
use yanban_core::usage::{Config, Snapshot};
use yanban_core::usage_store::UsageHistory;
#[tauri::command]
pub fn usage_snapshot(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    services.executor.usage.snapshot()
}
#[tauri::command]
pub fn usage_history(range: Option<String>, services: tauri::State<'_, Services>) -> Result<UsageHistory, String> {
    let range = range.unwrap_or_else(|| "today".into());
    services.executor.usage.history(&range)
}

/// 仅验收环境启用的历史数据播种口；用于验证今天/7 天/30 天/全部真实重算。
/// 写入的是真实 SQLite usage_events 行，界面渲染路径与正常调用完全一致。
#[tauri::command]
pub fn usage_test_seed(
    channel_id: String,
    model: String,
    at_ms: u64,
    requests: u64,
    total_tokens: u64,
    services: tauri::State<'_, Services>,
) -> Result<(), String> {
    if std::env::var("YANBAN_USAGE_TEST_SEED").as_deref() != Ok("1") {
        return Err("未启用用量历史播种".into());
    }
    for index in 0..requests.min(1000) {
        services.executor.usage.seed_event_for_test(yanban_core::usage_store::NewUsageEvent {
            channel_id: channel_id.clone(),
            model: model.clone(),
            task_id: None,
            input_tokens: Some(total_tokens / requests.max(1)),
            output_tokens: Some(0),
            total_tokens: Some(total_tokens / requests.max(1)),
            success: true,
            duration_ms: 1,
            at_ms: at_ms.saturating_add(index),
        })?;
    }
    Ok(())
}
fn custom_balance_config(services: &Services) -> Vec<yanban_core::usage::CustomBalanceEndpoint> {
    let Ok(prefs) = services.executor.models.settings.get() else { return Vec::new() };
    prefs
        .custom_channels
        .iter()
        .map(|cp| {
            let key = if cp.key_env.is_empty() {
                None
            } else {
                std::env::var(&cp.key_env)
                    .ok()
                    .filter(|value| !value.is_empty())
                    .or_else(|| {
                        services
                            .eco
                            .connectors
                            .resolve(&format!("custom-provider-{}-key", cp.id))
                            .ok()
                            .filter(|value| !value.is_empty())
                    })
            };
            yanban_core::usage::CustomBalanceEndpoint {
                id: cp.id.clone(),
                name: cp.name.clone(),
                icon: if cp.icon.is_empty() { "cloud".into() } else { cp.icon.clone() },
                url: cp.balance_url.clone(),
                method: if cp.balance_method.is_empty() { "GET".into() } else { cp.balance_method.clone() },
                key,
            }
        })
        .collect()
}
#[tauri::command]
pub async fn refresh_usage(services: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    let magpie = services.magpie.config()?;
    let mut config = Config::from_env(magpie.as_ref());
    config.custom_providers = custom_balance_config(&services);
    if config.xingchi_url.is_some() && config.xingchi_key.is_none() {
        config.xingchi_key =
            crate::agents::xingchi_usage_key(config.xingchi_url.as_deref().unwrap_or(""));
    }
    services.executor.usage.refresh(config).await
}
