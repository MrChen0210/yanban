//! Tauri glue only; discovery, preferences and CLI execution are shared Rust.
use crate::Services;
use serde::Serialize;
use std::time::Duration;
use tauri::Emitter;
use yanban_core::magpie::{GatewayAccount, GatewayCatalog, GatewayError, GatewayModel, LocalCliEvidence, MagpieConfig, MagpieSuggestion};
use yanban_core::model_registry::{CatalogChannel, DiscoveryContext, ModelCatalog, Snapshot};
use yanban_core::settings::{FavoriteModel, Settings};

pub fn context(s: &Services) -> DiscoveryContext {
    let mut c = crate::agents::registry_context();
    c.magpie = s.magpie.config().ok().flatten();
    crate::providers_ipc::apply_provider_env(&mut c, &s.providers, &s.eco);
    c
}

/// Probe the documented local Magpie gateway and import it when the user has no
/// saved Magpie config yet. Only a real `/v1/models` response is accepted; a
/// missing or empty gateway leaves the channel unconfigured.
pub async fn ensure_local_magpie(magpie: &crate::magpie::DesktopMagpie) -> Option<MagpieConfig> {
    if let Ok(Some(config)) = magpie.config() {
        return Some(config);
    }
    let MagpieSuggestion { found, base_url, models, .. } = yanban_core::magpie::discover_gateway().await;
    if !found || models.is_empty() {
        return None;
    }
    let config = MagpieConfig { name: "本机 Magpie".into(), base_url, models, api_key_env: None };
    magpie.import_config(config.clone(), crate::ecosystem::now_ms()).ok().map(|_| config)
}

pub async fn ensure_catalog(s: &Services) -> Result<ModelCatalog, String> {
    ensure_local_magpie(&s.magpie).await;
    s.executor.models.ensure_fresh(context(s)).await?;
    s.executor.models.catalog()
}

#[tauri::command]
pub fn model_registry(s: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    s.executor.models.snapshot()
}

#[tauri::command]
pub async fn model_catalog(s: tauri::State<'_, Services>) -> Result<ModelCatalog, String> {
    ensure_catalog(&s).await
}

#[tauri::command]
pub async fn model_catalog_refresh(s: tauri::State<'_, Services>) -> Result<ModelCatalog, String> {
    ensure_local_magpie(&s.magpie).await;
    s.executor.models.discover(context(&s)).await?;
    s.executor.models.catalog()
}

#[tauri::command]
pub async fn discover_models(s: tauri::State<'_, Services>) -> Result<Snapshot, String> {
    ensure_local_magpie(&s.magpie).await;
    s.executor.models.discover(context(&s)).await
}

#[tauri::command]
pub fn preferences(s: tauri::State<'_, Services>) -> Result<Settings, String> {
    s.executor.models.settings.get()
}

#[tauri::command]
pub fn save_preferences(mut value: Settings, s: tauri::State<'_, Services>, window: tauri::Window) -> Result<Settings, String> {
    value.validate()?;
    let previous = s.executor.models.settings.get()?;
    let theme = match value.appearance.as_str() {
        "dark" => Some(tauri::Theme::Dark),
        "light" => Some(tauri::Theme::Light),
        _ => None,
    };
    window.set_theme(theme).map_err(|_| "设置窗口外观失败")?;
    if !previous.agent_economy && value.agent_economy {
        let _ = yanban_core::task6::pick_economy_default(&s.executor.models, &mut value)?;
    }
    yanban_core::platform_settings::set_auto_start(value.auto_start)?;
    yanban_core::platform_settings::set_prevent_sleep(value.prevent_sleep);
    apply_proxy_preference(&value, &s)?;
    let saved = s.executor.models.settings.save(value)?;
    let _ = yanban_core::settings::write_preferences_mirror(&s.data_dir, &saved);
    let _ = s.app.emit("yanban://preferences/changed", serde_json::json!({ "key": "*", "revision": saved.revision }));
    Ok(saved)
}

#[cfg(windows)]
pub fn read_system_proxy() -> String {
    use winreg::enums::HKEY_CURRENT_USER;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let Ok(key) = hkcu.open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Internet Settings") else { return String::new(); };
    let enabled = key.get_value::<u32, _>("ProxyEnable").unwrap_or(0) != 0;
    if !enabled { return String::new(); }
    let server = key.get_value::<String, _>("ProxyServer").unwrap_or_default();
    if server.trim().is_empty() { return String::new(); }
    let server = server.trim();
    // WinINET accepts either host:port or a per-scheme list.
    let chosen = server
        .split(';')
        .find_map(|part| part.trim().strip_prefix("https=").or_else(|| part.trim().strip_prefix("http=")))
        .unwrap_or(server);
    if chosen.contains("://") { chosen.into() } else { format!("http://{chosen}") }
}

#[cfg(not(windows))]
pub fn read_system_proxy() -> String {
    std::env::var("HTTPS_PROXY").ok().or_else(|| std::env::var("HTTP_PROXY").ok()).unwrap_or_default()
}

pub fn apply_proxy_preference(value: &Settings, s: &Services) -> Result<(), String> {
    let proxy = match value.proxy_mode.as_str() {
        "system" => read_system_proxy(),
        "manual" => value.proxy_url.trim().to_string(),
        _ => String::new(),
    };
    if value.proxy_mode == "manual" {
        std::env::set_var("YANBAN_PROXY_URL", &proxy);
    } else {
        std::env::remove_var("YANBAN_PROXY_URL");
    }
    s.p1.update(|state| {
        state.options.proxy = proxy.clone();
        state.log("proxy", "current_user", if proxy.is_empty() { "direct" } else { "configured" });
        Ok(())
    })?;
    Ok(())
}

/// Persist the picker selection exactly as the user saw it. Thinking level and
/// speed are validated against that model's real source catalogue.
#[tauri::command]
pub async fn model_select(
    provider: String,
    model_id: String,
    thinking_level: Option<String>,
    speed: Option<String>,
    s: tauri::State<'_, Services>,
) -> Result<Settings, String> {
    let catalog = ensure_catalog(&s).await?;
    let channel = catalog.channels.iter().find(|c| c.id == provider).ok_or("未知模型通道")?;
    if !channel.usable {
        return Err(format!("{}：{}。{}", channel.name, channel.detail, channel.guidance));
    }
    let model = channel.models.iter().find(|m| m.model_id == model_id).ok_or("模型不在此通道真实目录中，请刷新目录后重试")?;
    let level = thinking_level.filter(|v| !v.is_empty());
    if let Some(level) = level.as_deref() {
        if !model.thinking_levels.iter().any(|v| v == level) {
            return Err("此模型来源未报告该思考等级".into());
        }
    } else if !model.thinking_levels.is_empty() {
        return Err("请选择来源提供的思考等级".into());
    }
    let speed = speed.unwrap_or_else(|| "standard".into()).to_ascii_lowercase();
    if speed != "standard" && speed != "fast" {
        return Err("速度选项无效".into());
    }
    if speed == "fast" && !model.supports_fast {
        return Err("此模型来源不支持 Fast 模式".into());
    }
    let mut prefs = s.executor.models.settings.get()?;
    prefs.default_channel = provider;
    prefs.default_model = model_id;
    prefs.default_effort = level;
    prefs.default_speed = speed;
    s.executor.models.settings.save(prefs)
}

#[tauri::command]
pub fn model_favorite_toggle(provider: String, model_id: String, s: tauri::State<'_, Services>) -> Result<Settings, String> {
    if provider.trim().is_empty() || provider.len() > 80 || provider.chars().any(char::is_control) {
        return Err("收藏模型的通道标识无效".into());
    }
    if model_id.trim().is_empty() || model_id.len() > 200 || model_id.chars().any(char::is_control) {
        return Err("收藏模型标识无效".into());
    }
    let mut prefs = s.executor.models.settings.get()?;
    if let Some(index) = prefs.favorite_models.iter().position(|f| f.channel_id == provider && f.model == model_id) {
        prefs.favorite_models.remove(index);
    } else {
        prefs.favorite_models.push(FavoriteModel { channel_id: provider, model: model_id });
    }
    s.executor.models.settings.save(prefs)
}

#[tauri::command]
pub async fn channel_list(s: tauri::State<'_, Services>) -> Result<Vec<CatalogChannel>, String> {
    Ok(ensure_catalog(&s).await?.channels)
}

#[tauri::command]
pub async fn channel_toggle(channel_id: String, enabled: bool, s: tauri::State<'_, Services>) -> Result<Vec<CatalogChannel>, String> {
    let catalog = ensure_catalog(&s).await?;
    if !catalog.channels.iter().any(|c| c.id == channel_id) {
        return Err("通道不存在".into());
    }
    let mut prefs = s.executor.models.settings.get()?;
    let entry = prefs.channels.entry(channel_id).or_default();
    entry.enabled = enabled;
    s.executor.models.settings.save(prefs)?;
    Ok(s.executor.models.catalog()?.channels)
}

#[tauri::command]
pub async fn channel_configure(
    channel_id: String,
    enabled: Option<bool>,
    endpoint: Option<String>,
    executable: Option<String>,
    key_env: Option<String>,
    api_key: Option<String>,
    s: tauri::State<'_, Services>,
) -> Result<Vec<CatalogChannel>, String> {
    let catalog = ensure_catalog(&s).await?;
    if !catalog.channels.iter().any(|c| c.id == channel_id) {
        return Err("通道不存在".into());
    }
    let mut prefs = s.executor.models.settings.get()?;
    let entry = prefs.channels.entry(channel_id.clone()).or_default();
    if let Some(enabled) = enabled {
        entry.enabled = enabled;
    }
    if let Some(endpoint) = endpoint {
        entry.endpoint = endpoint.trim().to_string();
    }
    if let Some(executable) = executable {
        entry.executable = executable.trim().to_string();
    }
    if let Some(key_env) = key_env {
        entry.key_env = key_env.trim().to_string();
    }
    if let Some(api_key) = api_key.filter(|key| !key.is_empty()) {
        if channel_id.contains(':') {
            return Err("Magpie 子通道请通过 Magpie 连接配置密钥".into());
        }
        let env = format!("YANBAN_{}_KEY", channel_id.to_ascii_uppercase().replace(['-', ':'], "_"));
        s.eco.connectors.save_secret(&format!("channel-{channel_id}-key"), &api_key)?;
        std::env::set_var(&env, api_key);
        entry.key_env = env;
    }
    s.executor.models.settings.save(prefs)?;
    Ok(s.executor.models.catalog()?.channels)
}

#[derive(Serialize)]
pub struct MagpieDetectView {
    pub found: bool,
    pub message: String,
    pub source: String,
    pub base_url: String,
    pub models: Vec<GatewayModel>,
    pub accounts: Vec<GatewayAccount>,
}

#[derive(Serialize)]
pub struct MagpieConnectView {
    pub connected: bool,
    pub message: String,
    pub base_url: String,
    pub models: Vec<GatewayModel>,
    pub accounts: Vec<GatewayAccount>,
    pub imported_count: usize,
    pub dedupe_notes: Vec<String>,
}

fn normalize_gateway_addr(addr: &str) -> Result<String, String> {
    let mut value = addr.trim().to_string();
    if value.is_empty() {
        return Err("请填写 Magpie 地址".into());
    }
    if !value.starts_with("http://") && !value.starts_with("https://") {
        value = format!("http://{value}");
    }
    let url = reqwest::Url::parse(&value).map_err(|_| "Magpie 地址无效")?;
    if url.username() != "" || url.password().is_some() || url.query().is_some() || url.fragment().is_some() {
        return Err("Magpie 地址不能内联凭据、查询参数或片段".into());
    }
    let loopback = url.host_str().is_some_and(|host| {
        host == "localhost"
            || host.trim_matches(['[', ']']).parse::<std::net::IpAddr>().is_ok_and(|ip| ip.is_loopback())
    });
    if url.scheme() != "https" && !(url.scheme() == "http" && loopback) {
        return Err("远程 Magpie 必须使用 HTTPS；本机回环地址可使用 HTTP".into());
    }
    let mut base = value.trim_end_matches('/').to_string();
    if url.path().is_empty() || url.path() == "/" {
        base.push_str("/v1");
    }
    Ok(base)
}

async fn probe_cli(cli: &str, binaries: &[&str], status_args: &[&str]) -> LocalCliEvidence {
    let path = binaries.iter().find_map(|name| yanban_core::model_registry::find_executable(name, ""));
    let Some(path) = path else {
        return LocalCliEvidence { cli: cli.into(), installed: false, configured: false, account: None, evidence: "未找到可执行文件".into() };
    };
    let output = tokio::time::timeout(Duration::from_secs(5), async {
        let mut command = if cfg!(windows) && path.to_ascii_lowercase().ends_with(".cmd") {
            let mut c = tokio::process::Command::new("cmd.exe");
            c.args(["/D", "/S", "/C", path.as_str()]);
            c
        } else {
            tokio::process::Command::new(&path)
        };
        command.args(status_args).stdin(std::process::Stdio::null()).stdout(std::process::Stdio::piped()).stderr(std::process::Stdio::piped());
        #[cfg(windows)]
        {
            command.creation_flags(0x08000000);
        }
        command.output().await
    }).await;
    let Ok(Ok(output)) = output else {
        return LocalCliEvidence { cli: cli.into(), installed: true, configured: false, account: None, evidence: "状态命令超时或无法启动".into() };
    };
    let text = format!("{} {}", String::from_utf8_lossy(&output.stdout), String::from_utf8_lossy(&output.stderr));
    let lower = text.to_ascii_lowercase();
    let logged_out = lower.contains("not logged in") || lower.contains("请先登录") || lower.contains("sign in") && !lower.contains("signed in");
    let configured = !logged_out && (lower.contains("logged in") || lower.contains("signed in") || output.status.success());
    let account = text
        .split(|c: char| c.is_whitespace() || c == '<' || c == '>' || c == '"' || c == '\'' || c == ',' || c == ';')
        .find(|token| token.contains('@') && token.len() >= 5 && token.len() <= 200)
        .map(|token| token.trim().to_string());
    LocalCliEvidence {
        cli: cli.into(),
        installed: true,
        configured,
        account,
        evidence: if configured { "CLI 状态命令报告已登录" } else { "CLI 状态命令报告未登录或未返回账号" }.into(),
    }
}

async fn local_cli_evidence() -> Vec<LocalCliEvidence> {
    let (codex, claude, agy, opencode) = tokio::join!(
        probe_cli("codex", &["codex"], &["login", "status"]),
        probe_cli("claude", &["claude"], &["auth", "status"]),
        probe_cli("agy", &["agy"], &["whoami"]),
        probe_cli("opencode", &["opencode"], &["auth", "list"])
    );
    vec![codex, claude, agy, opencode]
}

fn present_catalog(catalog: GatewayCatalog, source: String, local: &[LocalCliEvidence], message: String) -> MagpieDetectView {
    let mut models = catalog.models;
    yanban_core::magpie::apply_import_rules(&mut models, local);
    MagpieDetectView { found: true, message, source, base_url: catalog.base_url, models, accounts: catalog.accounts }
}

#[tauri::command]
pub async fn magpie_detect() -> Result<MagpieDetectView, String> {
    let local = local_cli_evidence().await;
    match yanban_core::magpie::discover_gateway_catalog().await {
        Ok((catalog, source)) => {
            let message = format!("检测成功：{source} 返回 {} 个模型", catalog.models.len());
            Ok(present_catalog(catalog, source, &local, message))
        }
        Err(message) => Ok(MagpieDetectView { found: false, message, source: "未发现".into(), base_url: yanban_core::magpie::DEFAULT_MAGPIE_BASE.into(), models: Vec::new(), accounts: Vec::new() }),
    }
}

#[tauri::command]
pub async fn magpie_connect(addr: String, key: Option<String>, s: tauri::State<'_, Services>) -> Result<MagpieConnectView, String> {
    let base_url = normalize_gateway_addr(&addr)?;
    let key = key.unwrap_or_default();
    let key = key.trim();
    let existing_key = s
        .magpie
        .config()?
        .and_then(|config| config.api_key_env)
        .and_then(|name| std::env::var(name).ok())
        .filter(|value| !value.is_empty());
    let request_key = if key.is_empty() { existing_key.clone() } else { Some(key.to_string()) };
    let catalog = match yanban_core::magpie::fetch_gateway_catalog(&base_url, request_key.as_deref()).await {
        Ok(catalog) => catalog,
        Err(GatewayError::Unauthorized) => {
            return Err(if key.is_empty() {
                "Magpie 拒绝访问：需要 API Key（HTTP 401/403）".into()
            } else {
                "Magpie API Key 错误或未授权（HTTP 401/403）".into()
            })
        }
        Err(GatewayError::Unreachable(reason)) => return Err(format!("Magpie 地址不可达：{reason}")),
        Err(error) => return Err(error.message()),
    };
    let local = local_cli_evidence().await;
    let mut models = catalog.models;
    yanban_core::magpie::apply_import_rules(&mut models, &local);
    let imported: Vec<&GatewayModel> = models.iter().filter(|m| m.default_import).collect();
    if imported.is_empty() {
        return Err("所有模型都被判为与本地 CLI 同账号重复，未导入任何模型".into());
    }
    let key_env = if let Some(key) = request_key.as_deref().filter(|key| !key.is_empty()) {
        s.eco.connectors.save_secret("magpie-api-key", key)?;
        let env = "YANBAN_MAGPIE_API_KEY".to_string();
        std::env::set_var(&env, key);
        Some(env)
    } else {
        None
    };
    let config = MagpieConfig {
        name: if yanban_core::magpie::is_loopback_url(&base_url) { "本机 Magpie".into() } else { "远程 Magpie".into() },
        base_url: base_url.clone(),
        models: imported.iter().map(|m| m.model_id.clone()).collect(),
        api_key_env: key_env,
    };
    let view = s.magpie.import_config(config, crate::ecosystem::now_ms())?;
    let _ = s.app.emit("magpie-updated", ());
    let _ = s.executor.models.discover(context(&s)).await;
    Ok(MagpieConnectView {
        connected: true,
        message: format!("连接成功，导入 {} 个模型", imported.len()),
        base_url: view.base_url,
        dedupe_notes: models.iter().filter(|m| !m.dedupe_note.is_empty()).map(|m| format!("{}：{}", m.display_name, m.dedupe_note)).collect(),
        imported_count: imported.len(),
        models,
        accounts: catalog.accounts,
    })
}

#[tauri::command]
pub fn test_model_connection(channel_id: String, model: String, reasoning_effort: Option<String>, s: tauri::State<'_, Services>) -> Result<crate::session::Snapshot, String> {
    s.executor.models.validate(&channel_id, &model, reasoning_effort.as_deref())?;
    s.session.submit_configured(crate::session::SubmitRequest {
        text: "请只回复：测试成功".into(),
        attachments: vec![],
        selection: Default::default(),
        library_item_ids: vec![],
        channel_id,
        model,
        extra_context: String::new(),
        start_new: true,
        background: false,
        schedule_id: None,
        task_id: None,
    }, reasoning_effort)
}
