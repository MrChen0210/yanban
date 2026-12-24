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

// GitHub 官方 OAuth 设备流：不填 Token，浏览器打开 github.com/login/device
// 输入授权码完成授权；令牌只存系统凭据库。需研伴 GitHub OAuth App 的
// client_id（环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID），未配置时明确报错，
// 不伪装可授权（可改用公开只读模式或自备只读 Token）。
fn github_oauth_client_id() -> Result<String, String> {
    std::env::var("YANBAN_GITHUB_OAUTH_CLIENT_ID")
        .ok()
        .map(|v| v.trim().to_string())
        .filter(|v| !v.is_empty())
        .ok_or_else(|| "研伴尚未配置 GitHub OAuth 应用（缺 client_id），暂时不能官方授权登录；可先用公开只读模式，或在配置里填只读 Token".to_string())
}

#[derive(serde::Serialize)]
pub struct GithubOauthStart {
    pub user_code: String,
    pub verification_uri: String,
    pub device_code: String,
    pub interval: u64,
    pub expires_in: u64,
}

#[tauri::command]
pub async fn github_oauth_start() -> Result<GithubOauthStart, String> {
    let client_id = github_oauth_client_id()?;
    let client = yanban_core::productivity::network(reqwest::Client::builder())
        .build()
        .map_err(|_| "网络客户端初始化失败")?;
    let value: serde_json::Value = client
        .post("https://github.com/login/device/code")
        .header("Accept", "application/json")
        .form(&[("client_id", client_id.as_str()), ("scope", "read:user repo")])
        .send()
        .await
        .map_err(|e| format!("请求 GitHub 授权码失败：{e}"))?
        .json()
        .await
        .map_err(|e| format!("解析 GitHub 授权响应失败：{e}"))?;
    let user_code = value["user_code"].as_str().unwrap_or_default().to_string();
    let device_code = value["device_code"].as_str().unwrap_or_default().to_string();
    if user_code.is_empty() || device_code.is_empty() {
        return Err(format!("GitHub 未返回授权码：{}", value["error_description"].as_str().unwrap_or("未知错误")));
    }
    let verification_uri = value["verification_uri"].as_str().unwrap_or("https://github.com/login/device").to_string();
    #[cfg(target_os = "windows")]
    {
        let _ = std::process::Command::new("rundll32").args(["url.dll,FileProtocolHandler", &verification_uri]).spawn();
    }
    Ok(GithubOauthStart {
        user_code,
        verification_uri,
        device_code,
        interval: value["interval"].as_u64().unwrap_or(5),
        expires_in: value["expires_in"].as_u64().unwrap_or(900),
    })
}

#[tauri::command]
pub async fn github_oauth_poll(
    device_code: String,
    interval: u64,
    expires_in: u64,
    services: tauri::State<'_, Services>,
) -> Result<String, String> {
    let client_id = github_oauth_client_id()?;
    let client = yanban_core::productivity::network(reqwest::Client::builder())
        .build()
        .map_err(|_| "网络客户端初始化失败")?;
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(expires_in.min(900));
    let mut wait = interval.clamp(5, 30);
    loop {
        if std::time::Instant::now() > deadline {
            return Err("授权码已过期，请重新点官方授权登录".into());
        }
        tokio::time::sleep(std::time::Duration::from_secs(wait)).await;
        let value: serde_json::Value = client
            .post("https://github.com/login/oauth/access_token")
            .header("Accept", "application/json")
            .form(&[
                ("client_id", client_id.as_str()),
                ("device_code", device_code.as_str()),
                ("grant_type", "urn:ietf:params:oauth:grant-type:device_code"),
            ])
            .send()
            .await
            .map_err(|e| format!("轮询 GitHub 授权失败：{e}"))?
            .json()
            .await
            .map_err(|e| format!("解析 GitHub 授权响应失败：{e}"))?;
        if let Some(token) = value["access_token"].as_str().filter(|t| !t.is_empty()) {
            let auth_ref = services.eco.connectors.save_secret("github", token)?;
            let mut config = yanban_core::connectors::Config::builtin("github");
            config.auth_ref = Some(auth_ref);
            config.public_only = false;
            services.eco.connectors.save(config).await?;
            let message = services.eco.connectors.connect("github").await?;
            let _ = services.app.emit("connector-updated", ());
            return Ok(message);
        }
        match value["error"].as_str().unwrap_or_default() {
            "authorization_pending" => continue,
            "slow_down" => { wait = (wait + 5).min(60); continue; }
            "expired_token" => return Err("授权码已过期，请重新点官方授权登录".into()),
            "access_denied" => return Err("你在 GitHub 拒绝了授权".into()),
            other => return Err(format!("GitHub 授权失败：{}", if other.is_empty() { "未知错误" } else { other })),
        }
    }
}
