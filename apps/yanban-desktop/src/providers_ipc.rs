use crate::Services;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use tauri::Emitter;
use yanban_core::local_agent::{
    provider_definition, provider_definitions as all_provider_definitions, run_env_probe, status_label,
    ProviderDefinition, ProviderEnvEntry, ProviderHub, ProviderInstance, ProviderModel, ProviderSnapshot,
};

#[derive(Clone, Debug, Deserialize)]
pub struct EnvInput {
    pub key: String,
    pub value: String,
    #[serde(default)]
    pub secret: bool,
}

#[derive(Serialize)]
pub struct EnvAuditRow {
    pub key: String,
    pub secret: bool,
    pub stored_kind: String,
    pub value: String,
}

#[derive(Serialize)]
pub struct EnvCheckView {
    pub ok: bool,
    pub key: String,
    pub masked: String,
    pub message: String,
}

fn is_secret_key(key: &str) -> bool {
    let upper = key.to_ascii_uppercase();
    ["KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH"]
        .iter()
        .any(|needle| upper.contains(needle))
}

pub fn resolved_env(hub: &ProviderHub, eco: &crate::ecosystem::DesktopEcosystem, kind: &str) -> BTreeMap<String, String> {
    let mut env = hub.runtime_env(kind);
    for entry in hub.store().env_for_kind(kind) {
        if entry.value.starts_with("vault:") {
            if let Ok(value) = eco.connectors.resolve(&entry.value) {
                if !value.is_empty() {
                    env.insert(entry.key, value);
                }
            }
        }
    }
    env
}

pub fn apply_provider_env(
    context: &mut yanban_core::model_registry::DiscoveryContext,
    hub: &ProviderHub,
    eco: &crate::ecosystem::DesktopEcosystem,
) {
    for kind in ["codex", "claude", "antigravity", "workbuddy", "magpie"] {
        let env = resolved_env(hub, eco, kind);
        if !env.is_empty() {
            context.provider_env.insert(kind.to_string(), env);
        }
    }
}

fn instance_for(hub: &ProviderHub, instance_id: &str) -> Result<ProviderInstance, String> {
    if let Some(instance) = hub.store().get(instance_id)? {
        return Ok(instance);
    }
    if let Some(definition) = provider_definition(instance_id) {
        return Ok(ProviderInstance::new(&definition.kind, &definition.name, &definition.kind));
    }
    Err("提供方实例不存在".into())
}

fn apply_env_input(
    services: &Services,
    instance: &mut ProviderInstance,
    input: &[EnvInput],
) -> Result<(), String> {
    let existing = instance.env.clone();
    let mut next = Vec::new();
    for row in input {
        let key = row.key.trim().to_string();
        if key.is_empty() {
            return Err("环境变量名不能为空".into());
        }
        let previous = existing.iter().find(|entry| entry.key == key);
        let value = row.value.trim().to_string();
        if value == "••••••" || value.is_empty() {
            if let Some(previous) = previous {
                next.push(previous.clone());
                continue;
            }
            if value.is_empty() {
                continue;
            }
        }
        if value.starts_with("vault:") {
            next.push(ProviderEnvEntry { key, value, secret: true });
            continue;
        }
        let secret = row.secret || is_secret_key(&key);
        if secret {
            let reference = format!("provider-{instance_id}-{key}", instance_id = instance.instance_id);
            services.eco.connectors.save_secret(&reference, &value)?;
            next.push(ProviderEnvEntry { key, value: format!("vault:{reference}"), secret: true });
        } else {
            next.push(ProviderEnvEntry { key, value, secret: false });
        }
    }
    instance.env = next;
    Ok(())
}

fn magpie_models(services: &Services) -> Result<Vec<ProviderModel>, String> {
    let catalog = services.executor.models.catalog()?;
    let mut result = Vec::new();
    let mut seen = std::collections::BTreeSet::new();
    for channel in catalog.channels.iter().filter(|channel| channel.id == "magpie" || channel.id.starts_with("magpie:")) {
        for model in &channel.models {
            if !seen.insert(model.model_id.clone()) {
                continue;
            }
            result.push(ProviderModel {
                provider: model.provider.clone(),
                id: model.model_id.clone(),
                name: model.display_name.clone(),
                thinking_levels: model.thinking_levels.clone(),
                thinking_descriptions: model.thinking_descriptions.clone(),
                default_thinking_level: model.default_thinking_level.clone(),
                brand_icon: model.brand_icon.clone(),
                supports_fast: model.supports_fast,
                channel_id: Some(channel.id.clone()),
            });
        }
    }
    Ok(result)
}

async fn snapshot(services: &Services, force: bool) -> Result<ProviderSnapshot, String> {
    let mut snapshot = services.providers.snapshot(force).await?;
    let magpie = services.magpie.view(crate::ecosystem::now_ms())?;
    let models = magpie_models(services).unwrap_or_default();
    for provider in &mut snapshot.providers {
        if provider.kind != "magpie" {
            continue;
        }
        let configured = magpie.configured;
        if !provider.persisted && configured {
            provider.enabled = true;
        }
        if !provider.enabled {
            provider.status = "disabled".into();
            provider.status_label = "Disabled".into();
            provider.detail = format!("已禁用。{}", magpie.status_label);
            provider.models = models.clone();
            provider.models_source = "Magpie GET /v1/models（真实目录）".into();
            provider.failure = None;
            provider.executable = None;
            provider.executable_kind = "gateway".into();
            provider.path_source = "Magpie 网关，无本地可执行文件要求".into();
            continue;
        }
        provider.models = models.clone();
        provider.models_source = "Magpie GET /v1/models（真实目录）".into();
        provider.failure = None;
        provider.executable = None;
        provider.executable_kind = "gateway".into();
        provider.path_source = "Magpie 网关，无本地可执行文件要求".into();
        provider.version = None;
        if !configured {
            provider.status = "unavailable".into();
            provider.status_label = "Unavailable".into();
            provider.detail = "Magpie 尚未配置：请在添加提供方向导中连接本机或远程 Magpie".into();
        } else if !models.is_empty() {
            provider.status = "available".into();
            provider.status_label = "Available".into();
            provider.detail = format!("已连接 {}，真实目录 {} 个模型", magpie.base_url, models.len());
        } else {
            provider.status = "command_failed".into();
            provider.status_label = status_label("command_failed", true).into();
            provider.detail = format!("Magpie 已配置但未读取到模型：{}", magpie.status_label);
        }
    }
    let mut prefs = services.executor.models.settings.get()?;
    let mut changed = false;
    for provider in &snapshot.providers {
        let Some(definition) = provider_definition(&provider.kind) else { continue };
        if provider.kind == "magpie" {
            let entry = prefs.channels.entry("magpie".into()).or_default();
            if entry.enabled != provider.enabled {
                entry.enabled = provider.enabled;
                changed = true;
            }
            if let Ok(current) = services.executor.models.snapshot() {
                for channel in current.channels.iter().filter(|channel| channel.id.starts_with("magpie:")) {
                    let entry = prefs.channels.entry(channel.id.clone()).or_default();
                    if entry.enabled != provider.enabled {
                        entry.enabled = provider.enabled;
                        changed = true;
                    }
                }
            }
        } else if let Some(channel_id) = definition.channel_id {
            let entry = prefs.channels.entry(channel_id).or_default();
            if entry.enabled != provider.enabled {
                entry.enabled = provider.enabled;
                changed = true;
            }
        }
    }
    if changed {
        services.executor.models.settings.save(prefs)?;
    }
    Ok(snapshot)
}

fn sync_channel(services: &Services, kind: &str, enabled: bool) -> Result<(), String> {
    let mut prefs = services.executor.models.settings.get()?;
    if kind == "magpie" {
        for id in ["magpie".to_string()] {
            prefs.channels.entry(id).or_default().enabled = enabled;
        }
        let magpie_ids = services
            .executor
            .models
            .snapshot()
            .map(|snapshot| {
                snapshot
                    .channels
                    .iter()
                    .filter(|channel| channel.id.starts_with("magpie:"))
                    .map(|channel| channel.id.clone())
                    .collect::<Vec<_>>()
            })
            .unwrap_or_default();
        for id in magpie_ids {
            prefs.channels.entry(id).or_default().enabled = enabled;
        }
    } else if let Some(definition) = provider_definition(kind) {
        if let Some(channel_id) = definition.channel_id {
            prefs.channels.entry(channel_id).or_default().enabled = enabled;
        }
    }
    services.executor.models.settings.save(prefs)?;
    let _ = services.app.emit("yanban://provider/changed", ());
    Ok(())
}

#[tauri::command]
pub fn provider_definitions() -> Vec<ProviderDefinition> {
    all_provider_definitions()
}

#[tauri::command]
pub async fn provider_list(force: Option<bool>, services: tauri::State<'_, Services>) -> Result<ProviderSnapshot, String> {
    snapshot(&services, force.unwrap_or(false)).await
}

#[tauri::command]
pub async fn provider_probe(instance_id: Option<String>, force: Option<bool>, services: tauri::State<'_, Services>) -> Result<ProviderSnapshot, String> {
    if let Some(instance_id) = instance_id {
        services.providers.invalidate(&instance_id);
    }
    snapshot(&services, force.unwrap_or(true)).await
}

#[tauri::command]
pub async fn provider_toggle(instance_id: String, enabled: bool, services: tauri::State<'_, Services>) -> Result<ProviderSnapshot, String> {
    let mut instance = instance_for(&services.providers, &instance_id)?;
    instance.enabled = enabled;
    services.providers.store().upsert(&instance)?;
    sync_channel(&services, &instance.kind, enabled)?;
    snapshot(&services, false).await
}

#[tauri::command]
pub async fn provider_update(
    instance_id: String,
    label: Option<String>,
    accent_color: Option<String>,
    env: Option<Vec<EnvInput>>,
    executable: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<ProviderSnapshot, String> {
    let mut instance = instance_for(&services.providers, &instance_id)?;
    if let Some(label) = label.filter(|value| !value.trim().is_empty()) {
        instance.label = label.trim().to_string();
    }
    if let Some(color) = accent_color.filter(|value| !value.trim().is_empty()) {
        instance.accent_color = color.trim().to_string();
    }
    if let Some(executable) = executable {
        instance.executable = executable.trim().to_string();
    }
    if let Some(env) = env {
        apply_env_input(&services, &mut instance, &env)?;
    }
    services.providers.store().upsert(&instance)?;
    services.providers.invalidate(&instance_id);
    snapshot(&services, false).await
}

#[tauri::command]
pub async fn provider_add(
    kind: String,
    label: String,
    instance_id: String,
    accent_color: Option<String>,
    env: Option<Vec<EnvInput>>,
    executable: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<ProviderSnapshot, String> {
    let definition = provider_definition(&kind).ok_or("未知提供方类型")?;
    let existing = services.providers.store().get(&instance_id)?;
    if existing.is_some() && instance_id != kind {
        return Err("实例 ID 已存在".into());
    }
    let mut instance = existing.unwrap_or_else(|| ProviderInstance::new(&kind, if label.trim().is_empty() { &definition.name } else { label.trim() }, &instance_id));
    instance.kind = kind.clone();
    if !label.trim().is_empty() {
        instance.label = label.trim().to_string();
    }
    if let Some(color) = accent_color.filter(|value| !value.trim().is_empty()) {
        instance.accent_color = color.trim().to_string();
    }
    if let Some(executable) = executable {
        instance.executable = executable.trim().to_string();
    }
    if let Some(env) = env {
        apply_env_input(&services, &mut instance, &env)?;
    }
    instance.enabled = true;
    services.providers.store().upsert(&instance)?;
    sync_channel(&services, &kind, instance.enabled)?;
    snapshot(&services, false).await
}

#[tauri::command]
pub async fn provider_remove(instance_id: String, services: tauri::State<'_, Services>) -> Result<ProviderSnapshot, String> {
    let instance = instance_for(&services.providers, &instance_id)?;
    if provider_definition(&instance_id).is_some() {
        let mut disabled = instance;
        disabled.enabled = false;
        services.providers.store().upsert(&disabled)?;
        sync_channel(&services, &disabled.kind, false)?;
    } else {
        services.providers.store().remove(&instance_id)?;
        sync_channel(&services, &instance.kind, false)?;
    }
    services.providers.invalidate(&instance_id);
    snapshot(&services, false).await
}

#[tauri::command]
pub async fn provider_env_check(
    instance_id: String,
    key: String,
    services: tauri::State<'_, Services>,
) -> Result<EnvCheckView, String> {
    let instance = instance_for(&services.providers, &instance_id)?;
    let env = resolved_env(&services.providers, &services.eco, &instance.kind);
    match run_env_probe(&key, &env).await {
        Ok(value) => Ok(EnvCheckView {
            ok: !value.is_empty(),
            key,
            masked: yanban_core::local_agent::mask_value(&value),
            message: if value.is_empty() { "子进程未读到该环境变量".into() } else { "子进程已读到该环境变量（值脱敏）".into() },
        }),
        Err(message) => Ok(EnvCheckView { ok: false, key, masked: String::new(), message }),
    }
}

#[tauri::command]
pub fn provider_env_audit(instance_id: String, services: tauri::State<'_, Services>) -> Result<Vec<EnvAuditRow>, String> {
    let instance = instance_for(&services.providers, &instance_id)?;
    Ok(instance
        .env
        .into_iter()
        .map(|entry| {
            let vault = entry.secret || entry.value.starts_with("vault:");
            EnvAuditRow {
                key: entry.key,
                secret: vault,
                stored_kind: if vault { "vault".into() } else { "plain".into() },
                value: if vault { "••••••".into() } else { entry.value },
            }
        })
        .collect())
}

#[tauri::command]
pub async fn cli_probe_all(services: tauri::State<'_, Services>) -> Result<Vec<yanban_core::local_agent::CliProbe>, String> {
    Ok(services.providers.probe_cli_targets().await)
}



/// 引导页真安装：只走各 CLI 官方 npm 包；无官方自动安装方式的如实报错。
#[tauri::command]
pub async fn cli_install(kind: String, services: tauri::State<'_, Services>) -> Result<yanban_core::local_agent::CliProbe, String> {
    let package = match kind.as_str() {
        "codex" => "@openai/codex",
        "claude" => "@anthropic-ai/claude-code",
        "opencode" => "opencode-ai",
        "antigravity" => return Err("Antigravity 暂不支持自动安装，请手动安装后点「重新检测」".into()),
        _ => return Err("该智能体暂不支持自动安装".into()),
    };
    let npm = if cfg!(windows) { "npm.cmd" } else { "npm" };
    let mut install_command = tokio::process::Command::new(npm);
    install_command
        .args(["install", "-g", package])
        .stdin(std::process::Stdio::null());
    #[cfg(windows)]
    install_command.creation_flags(0x08000000); // CREATE_NO_WINDOW：后台安装不弹黑窗
    let output = tokio::time::timeout(
        std::time::Duration::from_secs(600),
        install_command.output(),
    )
    .await
    .map_err(|_| "安装超时，请检查网络后重试".to_string())?
    .map_err(|_| "未检测到 Node.js / npm，无法自动安装；请先安装 Node.js 后重试".to_string())?;
    if !output.status.success() {
        let stderr = String::from_utf8_lossy(&output.stderr);
        let tail: String = stderr.lines().rev().take(3).collect::<Vec<_>>().into_iter().rev().collect::<Vec<_>>().join(" ");
        return Err(format!("安装失败：{}", tail.trim()));
    }
    services.providers.invalidate(&kind);
    let env = services.providers.runtime_env(&kind);
    Ok(yanban_core::local_agent::probe_kind(&kind, "", &env).await)
}

/// 引导页真登录：在可见终端里启动该 CLI 自己的登录流程，前端轮询探针回检。
#[tauri::command]
pub async fn cli_login(kind: String, services: tauri::State<'_, Services>) -> Result<String, String> {
    let env = services.providers.runtime_env(&kind);
    let probe = yanban_core::local_agent::probe_kind(&kind, "", &env).await;
    let exe = probe.executable.ok_or("尚未检测到该智能体，请先安装")?;
    let args: &[&str] = match kind.as_str() {
        "codex" => &["login"],
        "claude" => &["auth", "login"],
        "opencode" => &["auth", "login"],
        "antigravity" => &[],
        _ => return Err("该智能体暂不支持从研伴发起登录".into()),
    };
    #[cfg(windows)]
    {
        let mut command = std::process::Command::new("cmd");
        command.args(["/C", "start", "", "cmd", "/k", &exe]);
        command.args(args);
        command.spawn().map_err(|e| format!("无法打开登录终端：{e}"))?;
    }
    #[cfg(not(windows))]
    {
        std::process::Command::new(&exe)
            .args(args)
            .spawn()
            .map_err(|e| format!("无法启动登录：{e}"))?;
    }
    Ok("已打开登录终端，请按提示完成登录".into())
}
