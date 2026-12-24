//! Full-field custom provider commands. Secrets stay in the local credential
//! vault; only an environment-variable name reaches preferences.

use crate::Services;
use serde::{Deserialize, Serialize};
use tauri::Emitter;

#[derive(Clone, Debug, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CustomProviderInput {
    pub id: String,
    pub name: String,
    pub protocol: String,
    pub endpoint: String,
    pub key_name: String,
    pub icon: String,
    pub trial_model: String,
    /// Comma or newline separated model IDs from the form.
    pub models: String,
    pub route_errors: String,
    pub streaming: bool,
    pub context_window: String,
    pub context_windows: String,
    pub max_output: String,
    pub price_multiplier: f64,
    pub recharge_discount: f64,
    pub free_for_me: bool,
    pub billing_mode: String,
    pub time_multiplier: String,
    pub balance_url: String,
    pub balance_method: String,
    pub extra_endpoints: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct CustomProviderView {
    pub id: String,
    pub name: String,
    pub protocol: String,
    pub protocol_label: String,
    pub endpoint: String,
    pub key_name: String,
    pub has_key: bool,
    pub key_masked: String,
    pub icon: String,
    pub trial_model: String,
    pub models: Vec<String>,
    pub route_errors: String,
    pub streaming: bool,
    pub context_window: String,
    pub context_windows: String,
    pub max_output: String,
    pub price_multiplier: f64,
    pub recharge_discount: f64,
    pub free_for_me: bool,
    pub billing_mode: String,
    pub time_multiplier: String,
    pub balance_url: String,
    pub balance_method: String,
    pub extra_endpoints: String,
    pub usable: bool,
}

fn split_models(text: &str) -> Vec<String> {
    let mut seen = std::collections::BTreeSet::new();
    text.split([',', '，', '\n', '\r'])
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .filter(|value| seen.insert(value.to_string()))
        .map(str::to_string)
        .collect()
}

fn slug(name: &str) -> String {
    let mut value = String::new();
    let mut dash = false;
    for ch in name.trim().to_ascii_lowercase().chars() {
        if ch.is_ascii_alphanumeric() {
            value.push(ch);
            dash = false;
        } else if !dash && !value.is_empty() {
            value.push('-');
            dash = true;
        }
        if value.len() >= 48 {
            break;
        }
    }
    let value = value.trim_end_matches('-').to_string();
    if value.is_empty() {
        return "custom-provider".into();
    }
    if value.starts_with(|ch: char| ch.is_ascii_digit()) {
        format!("p-{value}")
    } else {
        value
    }
}

fn env_name(id: &str) -> String {
    format!("YANBAN_CUSTOM_{}_KEY", id.to_ascii_uppercase().replace(['-', ':'], "_"))
}

fn resolve_key(services: &Services, cp: &yanban_core::settings::CustomProvider) -> Option<String> {
    if cp.key_env.is_empty() {
        return None;
    }
    std::env::var(&cp.key_env).ok().filter(|value| !value.is_empty()).or_else(|| {
        services.eco.connectors.resolve(&format!("custom-provider-{}-key", cp.id)).ok().filter(|value| !value.is_empty())
    })
}

fn view(services: &Services, cp: &yanban_core::settings::CustomProvider) -> CustomProviderView {
    let key = resolve_key(services, cp);
    let protocol = yanban_core::custom_protocol::ApiProtocol::parse(&cp.protocol).ok();
    let channel = services.executor.models.snapshot().ok().and_then(|snapshot| snapshot.channels.into_iter().find(|channel| channel.id == cp.id));
    CustomProviderView {
        id: cp.id.clone(),
        name: cp.name.clone(),
        protocol: cp.protocol.clone(),
        protocol_label: protocol.map(|protocol| protocol.label().to_string()).unwrap_or_else(|| cp.protocol.clone()),
        endpoint: cp.endpoint.clone(),
        key_name: cp.key_name.clone(),
        has_key: key.is_some(),
        key_masked: key.map(|key| yanban_core::local_agent::mask_value(&key)).unwrap_or_default(),
        icon: cp.icon.clone(),
        trial_model: cp.trial_model.clone(),
        models: cp.models.clone(),
        route_errors: cp.route_errors.clone(),
        streaming: cp.streaming,
        context_window: cp.context_window.clone(),
        context_windows: cp.context_windows.clone(),
        max_output: cp.max_output.clone(),
        price_multiplier: cp.price_multiplier,
        recharge_discount: cp.recharge_discount,
        free_for_me: cp.free_for_me,
        billing_mode: cp.billing_mode.clone(),
        time_multiplier: cp.time_multiplier.clone(),
        balance_url: cp.balance_url.clone(),
        balance_method: cp.balance_method.clone(),
        extra_endpoints: cp.extra_endpoints.clone(),
        usable: channel.map(|channel| channel.usable()).unwrap_or(false),
    }
}

fn to_provider(input: &CustomProviderInput, existing: Option<&yanban_core::settings::CustomProvider>) -> Result<yanban_core::settings::CustomProvider, String> {
    let mut id = input.id.trim().to_string();
    if id.is_empty() {
        id = slug(&input.name);
    }
    if id.len() > 64 || !id.chars().all(|ch| ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' || ch == ':') || id.starts_with(|ch: char| ch.is_ascii_digit()) {
        return Err("自定义提供方标识无效（仅字母数字-_：，且不以数字开头）".into());
    }
    let protocol = yanban_core::custom_protocol::ApiProtocol::parse(&input.protocol)?;
    let models = split_models(&input.models);
    Ok(yanban_core::settings::CustomProvider {
        id: id.clone(),
        name: input.name.trim().to_string(),
        kind: "chat".into(),
        protocol: protocol.key().into(),
        endpoint: input.endpoint.trim().to_string(),
        key_env: existing.map(|cp| cp.key_env.clone()).unwrap_or_default(),
        key_name: input.key_name.trim().to_string(),
        icon: input.icon.trim().to_string(),
        trial_model: input.trial_model.trim().to_string(),
        models,
        route_errors: input.route_errors.trim().to_string(),
        streaming: input.streaming,
        context_window: input.context_window.trim().to_string(),
        context_windows: input.context_windows.clone(),
        max_output: input.max_output.trim().to_string(),
        price_multiplier: input.price_multiplier,
        recharge_discount: input.recharge_discount,
        free_for_me: input.free_for_me,
        billing_mode: input.billing_mode.trim().to_string(),
        time_multiplier: input.time_multiplier.clone(),
        balance_url: input.balance_url.trim().to_string(),
        balance_method: input.balance_method.trim().to_uppercase(),
        extra_endpoints: input.extra_endpoints.clone(),
    })
}

fn apply_secret(services: &Services, cp: &mut yanban_core::settings::CustomProvider, api_key: Option<&str>) -> Result<(), String> {
    let Some(api_key) = api_key.map(str::trim).filter(|value| !value.is_empty() && *value != "••••••") else { return Ok(()) };
    services.eco.connectors.save_secret(&format!("custom-provider-{}-key", cp.id), api_key)?;
    cp.key_env = env_name(&cp.id);
    std::env::set_var(&cp.key_env, api_key);
    Ok(())
}

fn validate_standalone(cp: &yanban_core::settings::CustomProvider) -> Result<(), String> {
    let mut settings = yanban_core::settings::Settings::default();
    settings.custom_channels.push(cp.clone());
    settings.validate()
}

#[tauri::command]
pub async fn custom_provider_save(mut provider: CustomProviderInput, api_key: Option<String>, services: tauri::State<'_, Services>) -> Result<CustomProviderView, String> {
    if provider.price_multiplier == 0.0 { provider.price_multiplier = 1.0; }
    if provider.recharge_discount == 0.0 { provider.recharge_discount = 10.0; }
    if provider.billing_mode.is_empty() { provider.billing_mode = "auto".into(); }
    if provider.route_errors.is_empty() { provider.route_errors = "retry".into(); }
    if provider.balance_method.is_empty() { provider.balance_method = "GET".into(); }
    if provider.context_window.is_empty() { provider.context_window = "128K".into(); }
    if provider.max_output.is_empty() { provider.max_output = "8K".into(); }
    let mut prefs = services.executor.models.settings.get()?;
    let existing = prefs.custom_channels.iter().find(|cp| cp.id == provider.id.trim()).cloned();
    let mut cp = to_provider(&provider, existing.as_ref())?;
    if existing.is_none() {
        let base = cp.id.clone();
        let mut index = 2;
        while prefs.custom_channels.iter().any(|other| other.id == cp.id) {
            cp.id = format!("{base}-{index}");
            index += 1;
        }
    }
    apply_secret(&services, &mut cp, api_key.as_deref())?;
    validate_standalone(&cp)?;
    if existing.is_some() {
        if let Some(slot) = prefs.custom_channels.iter_mut().find(|other| other.id == cp.id) {
            *slot = cp.clone();
        }
    } else {
        prefs.custom_channels.push(cp.clone());
    }
    prefs.channels.entry(cp.id.clone()).or_default().enabled = true;
    services.executor.models.settings.save(prefs)?;
    services.executor.models.discover(crate::models_ipc::context(&services)).await?;
    let _ = services.app.emit("yanban://provider/changed", ());
    Ok(view(&services, &cp))
}

#[tauri::command]
pub fn custom_provider_get(id: String, services: tauri::State<'_, Services>) -> Result<CustomProviderView, String> {
    let prefs = services.executor.models.settings.get()?;
    let cp = prefs.custom_channels.iter().find(|cp| cp.id == id).ok_or("自定义提供方不存在")?;
    Ok(view(&services, cp))
}

#[tauri::command]
pub fn custom_provider_list(services: tauri::State<'_, Services>) -> Result<Vec<CustomProviderView>, String> {
    let prefs = services.executor.models.settings.get()?;
    Ok(prefs.custom_channels.iter().map(|cp| view(&services, cp)).collect())
}

#[tauri::command]
pub async fn custom_provider_remove(id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    let mut prefs = services.executor.models.settings.get()?;
    let before = prefs.custom_channels.len();
    prefs.custom_channels.retain(|cp| cp.id != id);
    if prefs.custom_channels.len() == before {
        return Err("自定义供应商不存在或已删除".into());
    }
    prefs.channels.remove(&id);
    if prefs.default_channel == id {
        prefs.default_channel = "xingchi".into();
    }
    prefs.favorite_models.retain(|fav| fav.channel_id != id);
    services.executor.models.settings.save(prefs)?;
    let _ = services.eco.connectors.save_secret(&format!("custom-provider-{id}-key"), "");
    // 删除已落盘；重新探测放后台，避免不可达端点拖住删除返回、界面迟迟不消失。
    let executor = services.executor.clone();
    let app = services.app.clone();
    let ctx = crate::models_ipc::context(&services);
    tauri::async_runtime::spawn(async move {
        let _ = executor.models.discover(ctx).await;
        let _ = app.emit("yanban://provider/changed", ());
    });
    Ok(())
}


fn key_for(services: &Services, provider_id: Option<&str>, api_key: Option<String>) -> Option<String> {
    let given = api_key.map(|k| k.trim().to_string()).filter(|k| !k.is_empty() && k != "••••••");
    if given.is_some() { return given; }
    // 重开已保存的自定义模型时密钥框留空：带已存密钥获取/检测，不误报不可用。
    let id = provider_id.map(str::trim).filter(|v| !v.is_empty())?;
    let prefs = services.executor.models.settings.get().ok()?;
    let cp = prefs.custom_channels.iter().find(|cp| cp.id == id)?;
    resolve_key(services, cp)
}

#[derive(Serialize)]
pub struct DetectView {
    pub detected: Option<String>,
    pub detected_label: Option<String>,
    pub attempts: Vec<yanban_core::custom_protocol::ProtocolAttempt>,
    pub models: Vec<yanban_core::custom_protocol::ProviderModel>,
}

#[tauri::command]
pub async fn custom_provider_detect(base_url: String, api_key: Option<String>, trial_model: Option<String>, provider_id: Option<String>, services: tauri::State<'_, Services>) -> Result<DetectView, String> {
    let key = key_for(&services, provider_id.as_deref(), api_key);
    let report = yanban_core::custom_protocol::detect(&base_url, key.as_deref(), trial_model.as_deref().unwrap_or("")).await;
    let detected_label = report.detected.as_deref().and_then(|key| yanban_core::custom_protocol::ApiProtocol::parse(key).ok()).map(|protocol| protocol.label().to_string());
    Ok(DetectView { detected: report.detected, detected_label, attempts: report.attempts, models: report.models })
}

#[derive(Serialize)]
pub struct FetchModelsView {
    pub protocol: String,
    pub protocol_label: String,
    pub models: Vec<yanban_core::custom_protocol::ProviderModel>,
    pub message: String,
}

#[tauri::command]
pub async fn custom_provider_fetch_models(base_url: String, protocol: String, api_key: Option<String>, provider_id: Option<String>, services: tauri::State<'_, Services>) -> Result<FetchModelsView, String> {
    let protocol = yanban_core::custom_protocol::ApiProtocol::parse(&protocol)?;
    let key = key_for(&services, provider_id.as_deref(), api_key);
    let models = yanban_core::custom_protocol::fetch_models(&base_url, protocol, key.as_deref()).await?;
    let message = format!("{} 目录接口返回 {} 个模型", protocol.label(), models.len());
    Ok(FetchModelsView { protocol: protocol.key().into(), protocol_label: protocol.label().into(), models, message })
}

#[tauri::command]
pub async fn custom_provider_test_models(base_url: String, protocol: String, api_key: Option<String>, models: Vec<String>, provider_id: Option<String>, services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::custom_protocol::ModelProbe>, String> {
    let key = key_for(&services, provider_id.as_deref(), api_key);
    let protocol = yanban_core::custom_protocol::ApiProtocol::parse(&protocol)?;
    if models.len() > 64 {
        return Err("一次最多逐个检测 64 个模型".into());
    }
    let mut results = Vec::new();
    for model in models {
        let started = std::time::Instant::now();
        let result = yanban_core::custom_protocol::probe_model(&base_url, protocol, key.as_deref(), &model).await;
        results.push(yanban_core::custom_protocol::ModelProbe {
            model,
            ok: result.is_ok(),
            message: match result { Ok(text) if text.is_empty() => "请求成功".into(), Ok(text) => format!("请求成功：{text}"), Err(error) => error },
            latency_ms: started.elapsed().as_millis() as u64,
        });
    }
    Ok(results)
}

#[tauri::command]
pub async fn custom_provider_balance(id: String, services: tauri::State<'_, Services>) -> Result<yanban_core::custom_protocol::BalanceReport, String> {
    let prefs = services.executor.models.settings.get()?;
    let cp = prefs.custom_channels.iter().find(|cp| cp.id == id).ok_or("自定义提供方不存在")?;
    if cp.balance_url.trim().is_empty() {
        return Err("此自定义提供方未配置余额查询地址".into());
    }
    let key = resolve_key(&services, cp);
    yanban_core::custom_protocol::balance(&cp.balance_url, &cp.balance_method, key.as_deref()).await
}

#[tauri::command]
pub async fn custom_provider_balance_preview(url: String, method: String, api_key: Option<String>) -> Result<yanban_core::custom_protocol::BalanceReport, String> {
    yanban_core::custom_protocol::balance(&url, &method, api_key.as_deref()).await
}

#[tauri::command]
pub async fn custom_provider_fetch_icon(base_url: String, icon_url: Option<String>, website: Option<String>, name: Option<String>) -> Result<yanban_core::provider_icon::IconResult, String> {
    Ok(yanban_core::provider_icon::fetch_icon(
        &base_url,
        icon_url.as_deref(),
        website.as_deref(),
        name.as_deref().unwrap_or(""),
    ).await)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn checked_models_only_are_persisted() {
        let input = CustomProviderInput {
            name: "测试中转".into(),
            protocol: "openai_chat".into(),
            endpoint: "https://api.example.com/v1".into(),
            icon: "cloud".into(),
            models: "deepseek-chat, claude-sonnet, deepseek-chat".into(),
            ..Default::default()
        };
        let cp = to_provider(&input, None).unwrap();
        assert_eq!(cp.models, vec!["deepseek-chat", "claude-sonnet"]);
        assert!(!cp.models.iter().any(|model| model == "unchecked-model"));
    }

    #[test]
    fn split_models_accepts_checked_rows_and_manual_entries() {
        assert_eq!(split_models(" a , b\n c ，d "), vec!["a", "b", "c", "d"]);
        assert_eq!(split_models(""), Vec::<String>::new());
    }
}
