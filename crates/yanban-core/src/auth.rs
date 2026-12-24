//! 账号登录与 CloudBase 认证接口层。
//!
//! 桌面端只依赖本模块的 `AuthProvider` trait；真实实现 `CloudAuthProvider`
//! 通过 CloudBase HTTP 触发器调用 `yanbanAuth` 云函数。云端未配置/未部署/网络
//! 不可达时全部如实报错，绝不伪造登录成功。

use crate::memory_sync::{MemorySyncItem, RemoteMemoryItem};
use crate::mobile_sync::{MsyncItem, MsyncPull, MsyncPushResult, MtaskList, MtaskUpdateResult};
use serde::{Deserialize, Serialize};
use std::fmt;
use std::future::Future;
use std::pin::Pin;
use std::time::Duration;

/// 内置云端登录服务入口（yanbanAuth 云函数 HTTP 触发器）。
/// 普通用户开箱即用；环境变量 YANBAN_AUTH_ENDPOINT 或数据目录
/// auth-endpoint.txt 仍可覆盖（自托管/调试）。
pub const DEFAULT_AUTH_ENDPOINT: &str =
    "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth";

pub type BoxFuture<'a, T> = Pin<Box<dyn Future<Output = T> + Send + 'a>>;
pub type Result<T> = std::result::Result<T, AuthError>;

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AuthErrorKind {
    NotConfigured,
    Network,
    NotDeployed,
    Server,
    Protocol,
    AccountNotFound,
    WrongPassword,
    AccountExists,
    SceneExpired,
    SceneUsed,
    ScenePending,
    SessionExpired,
    PasswordNotSet,
    EmailServiceUnavailable,
    EmailTokenExpired,
    EmailTokenUsed,
    Other,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct AuthError {
    pub kind: AuthErrorKind,
    pub message: String,
}

impl AuthError {
    pub fn new(kind: AuthErrorKind, message: impl Into<String>) -> Self {
        Self { kind, message: message.into() }
    }
    pub fn not_configured() -> Self {
        Self::new(
            AuthErrorKind::NotConfigured,
            "登录服务暂时不可用，请稍后重试",
        )
    }
    /// 面向界面的中文错误。每个失败原因都不同，方便用户区分。
    pub fn user_message(&self) -> String {
        match self.kind {
            AuthErrorKind::NotConfigured | AuthErrorKind::NotDeployed | AuthErrorKind::Server => {
                "登录服务暂时不可用，请稍后重试".into()
            }
            AuthErrorKind::Network => "无法连接登录服务，请检查网络连接后重试".into(),
            AuthErrorKind::Protocol => "登录服务返回异常，请稍后重试".into(),
            AuthErrorKind::AccountNotFound => "账号不存在，请确认账号或先注册".into(),
            AuthErrorKind::WrongPassword => "密码错误，请重新输入".into(),
            AuthErrorKind::AccountExists => "该账号已被注册，请直接登录".into(),
            AuthErrorKind::SceneExpired => "二维码已过期，请点击刷新后重新扫码".into(),
            AuthErrorKind::SceneUsed => "二维码已被使用，请刷新生成新的二维码".into(),
            AuthErrorKind::ScenePending => "尚未在微信小程序中确认登录".into(),
            AuthErrorKind::SessionExpired => "登录已过期，请重新登录".into(),
            AuthErrorKind::PasswordNotSet => "当前账号还没有设置账号密码，请先设置以防解绑后无法登录".into(),
            AuthErrorKind::EmailServiceUnavailable => "验证邮件发送失败，请稍后重试".into(),
            AuthErrorKind::EmailTokenExpired => "邮件验证链接已过期，请重新发送".into(),
            AuthErrorKind::EmailTokenUsed => "邮件验证链接已使用，请重新发送".into(),
            AuthErrorKind::Other => self.message.clone(),
        }
    }
}

impl fmt::Display for AuthError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.user_message())
    }
}

impl std::error::Error for AuthError {}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct AuthUser {
    pub id: String,
    pub account: String,
    pub nickname: String,
    pub email_masked: String,
    pub email_verified: bool,
    pub phone_masked: String,
    pub password_set: bool,
    pub wechat_bound: bool,
    pub avatar_ref: String,
    pub avatar_hash: String,
    pub updated_at_ms: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct AuthSession {
    pub access_token: String,
    pub refresh_token: String,
    pub expires_at_ms: u64,
    pub user: AuthUser,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct WechatScene {
    pub qr_scene: String,
    pub poll_token: String,
    pub expires_at_ms: u64,
    #[serde(default)]
    pub qr_image: Option<String>,
    #[serde(default)]
    pub qr_error: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum WechatPoll {
    Pending,
    Confirmed { session: AuthSession },
    Expired,
    Used,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct ProfilePatch {
    #[serde(default)]
    pub nickname: Option<String>,
    #[serde(default)]
    pub avatar_ref: Option<String>,
    #[serde(default)]
    pub avatar_hash: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct EmailRequestResult {
    pub masked_email: String,
    pub message: String,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct EmailConfirmResult {
    pub email_masked: String,
    pub verified: bool,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryPull {
    pub revision: u64,
    pub items: Vec<RemoteMemoryItem>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryPushResult {
    pub revision: u64,
    #[serde(default)]
    pub accepted: Vec<MemoryAccepted>,
    #[serde(default)]
    pub conflicts: Vec<MemoryConflict>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryAccepted {
    pub sync_id: String,
    pub revision: u64,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryConflict {
    #[serde(flatten)]
    pub remote: RemoteMemoryItem,
}

/// 账号认证提供方抽象。桌面端只通过它访问云端，禁止写死假成功。
pub trait AuthProvider: Send + Sync {
    fn register<'a>(&'a self, account: &'a str, password: &'a str, nickname: &'a str) -> BoxFuture<'a, Result<AuthSession>>;
    fn login_password<'a>(&'a self, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthSession>>;
    fn wechat_scene<'a>(&'a self) -> BoxFuture<'a, Result<WechatScene>>;
    fn wechat_poll<'a>(&'a self, scene: &'a str, poll_token: &'a str) -> BoxFuture<'a, Result<WechatPoll>>;
    fn refresh<'a>(&'a self, refresh_token: &'a str) -> BoxFuture<'a, Result<AuthSession>>;
    fn logout<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<()>>;
    fn session<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<AuthUser>>;
    fn profile_update<'a>(&'a self, access_token: &'a str, patch: ProfilePatch) -> BoxFuture<'a, Result<AuthUser>>;
    fn avatar_upload<'a>(&'a self, access_token: &'a str, extension: &'a str, sha256: &'a str, bytes: Vec<u8>) -> BoxFuture<'a, Result<AuthUser>>;
    fn avatar_download<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<AvatarDownload>>;
    fn email_request<'a>(&'a self, access_token: &'a str, email: &'a str) -> BoxFuture<'a, Result<EmailRequestResult>>;
    fn email_code_request<'a>(&'a self, _access_token: &'a str, _email: &'a str) -> BoxFuture<'a, Result<EmailRequestResult>> { Box::pin(async { Err(AuthError::not_configured()) }) }
    fn email_code_verify<'a>(&'a self, _access_token: &'a str, _code: &'a str) -> BoxFuture<'a, Result<EmailConfirmResult>> { Box::pin(async { Err(AuthError::not_configured()) }) }
    fn phone_change<'a>(&'a self, access_token: &'a str, phone: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>>;
    fn wechat_unbind<'a>(&'a self, access_token: &'a str, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>>;
    fn account_bind_password<'a>(&'a self, access_token: &'a str, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>>;
    fn memory_pull<'a>(&'a self, access_token: &'a str, since_revision: u64) -> BoxFuture<'a, Result<MemoryPull>>;
    fn memory_push<'a>(&'a self, access_token: &'a str, items: Vec<MemorySyncItem>) -> BoxFuture<'a, Result<MemoryPushResult>>;
    fn msync_push<'a>(&'a self, access_token: &'a str, items: Vec<MsyncItem>) -> BoxFuture<'a, Result<MsyncPushResult>>;
    fn msync_pull<'a>(&'a self, access_token: &'a str, kinds: Option<Vec<String>>, since_ms: Option<u64>) -> BoxFuture<'a, Result<MsyncPull>>;
    fn mtask_poll<'a>(&'a self, access_token: &'a str, device: &'a str) -> BoxFuture<'a, Result<MtaskList>>;
    fn mtask_update<'a>(&'a self, access_token: &'a str, task_id: &'a str, status: &'a str, result: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>>;
    /// 查手机任务当前状态（取消检测用，TASK142）。
    fn mtask_list<'a>(&'a self, access_token: &'a str, limit: u32) -> BoxFuture<'a, Result<MtaskList>>;
    /// 带 approval_id 的状态回传（waiting_approval 时关联审批项）。
    fn mtask_update_ex<'a>(&'a self, access_token: &'a str, task_id: &'a str, status: &'a str, result: &'a str, approval_id: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>>;
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct AvatarDownload {
    pub extension: String,
    pub sha256: String,
    pub bytes_base64: String,
}

/// 未配置云端时的占位实现：所有操作如实失败。
pub struct MissingAuthProvider;

impl MissingAuthProvider {
    fn err<T>() -> Result<T> {
        Err(AuthError::not_configured())
    }
}

impl AuthProvider for MissingAuthProvider {
    fn register<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<AuthSession>> { Box::pin(async { Self::err() }) }
    fn login_password<'a>(&'a self, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<AuthSession>> { Box::pin(async { Self::err() }) }
    fn wechat_scene<'a>(&'a self) -> BoxFuture<'a, Result<WechatScene>> { Box::pin(async { Self::err() }) }
    fn wechat_poll<'a>(&'a self, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<WechatPoll>> { Box::pin(async { Self::err() }) }
    fn refresh<'a>(&'a self, _: &'a str) -> BoxFuture<'a, Result<AuthSession>> { Box::pin(async { Self::err() }) }
    fn logout<'a>(&'a self, _: &'a str) -> BoxFuture<'a, Result<()>> { Box::pin(async { Self::err() }) }
    fn session<'a>(&'a self, _: &'a str) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn profile_update<'a>(&'a self, _: &'a str, _: ProfilePatch) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn avatar_upload<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str, _: Vec<u8>) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn avatar_download<'a>(&'a self, _: &'a str) -> BoxFuture<'a, Result<AvatarDownload>> { Box::pin(async { Self::err() }) }
    fn email_request<'a>(&'a self, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<EmailRequestResult>> { Box::pin(async { Self::err() }) }
    fn phone_change<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn wechat_unbind<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn account_bind_password<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<AuthUser>> { Box::pin(async { Self::err() }) }
    fn memory_pull<'a>(&'a self, _: &'a str, _: u64) -> BoxFuture<'a, Result<MemoryPull>> { Box::pin(async { Self::err() }) }
    fn memory_push<'a>(&'a self, _: &'a str, _: Vec<MemorySyncItem>) -> BoxFuture<'a, Result<MemoryPushResult>> { Box::pin(async { Self::err() }) }
    fn msync_push<'a>(&'a self, _: &'a str, _: Vec<MsyncItem>) -> BoxFuture<'a, Result<MsyncPushResult>> { Box::pin(async { Self::err() }) }
    fn msync_pull<'a>(&'a self, _: &'a str, _: Option<Vec<String>>, _: Option<u64>) -> BoxFuture<'a, Result<MsyncPull>> { Box::pin(async { Self::err() }) }
    fn mtask_poll<'a>(&'a self, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<MtaskList>> { Box::pin(async { Self::err() }) }
    fn mtask_update<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>> { Box::pin(async { Self::err() }) }
    fn mtask_list<'a>(&'a self, _: &'a str, _: u32) -> BoxFuture<'a, Result<MtaskList>> { Box::pin(async { Self::err() }) }
    fn mtask_update_ex<'a>(&'a self, _: &'a str, _: &'a str, _: &'a str, _: &'a str, _: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>> { Box::pin(async { Self::err() }) }
}

/// 真实 CloudBase HTTP 触发器客户端。
#[derive(Clone)]
pub struct CloudAuthProvider {
    endpoint: String,
    client: reqwest::Client,
}

impl CloudAuthProvider {
    pub fn new(endpoint: impl Into<String>) -> Result<Self> {
        let endpoint = endpoint.into().trim().trim_end_matches('/').to_string();
        let url = reqwest::Url::parse(&endpoint)
            .map_err(|_| AuthError::new(AuthErrorKind::NotConfigured, "登录服务地址无效"))?;
        if url.scheme() != "https" && !(url.scheme() == "http" && matches!(url.host_str(), Some("127.0.0.1") | Some("localhost"))) {
            return Err(AuthError::new(AuthErrorKind::NotConfigured, "登录服务地址必须使用 HTTPS"));
        }
        let client = crate::productivity::network(reqwest::Client::builder())
            .timeout(Duration::from_secs(10))
            .build()
            .map_err(|_| AuthError::new(AuthErrorKind::Network, "创建云端登录客户端失败"))?;
        Ok(Self { endpoint, client })
    }

    async fn call(&self, action: &str, mut payload: serde_json::Value, token: Option<&str>) -> Result<serde_json::Value> {
        if let serde_json::Value::Object(map) = &mut payload {
            map.insert("action".into(), serde_json::Value::String(action.into()));
            // CloudBase HTTP 网关不透传 Authorization 头到云函数 event，
            // 访问令牌必须同时放进 body 的 access_token 字段（2026-12-21 云端真验结论）。
            if let Some(token) = token {
                map.insert("access_token".into(), serde_json::Value::String(token.into()));
            }
        }
        let mut request = self.client.post(&self.endpoint).json(&payload);
        if let Some(token) = token {
            request = request.bearer_auth(token);
        }
        let response = match request.send().await {
            Ok(response) => response,
            Err(error) if error.is_timeout() => return Err(AuthError::new(AuthErrorKind::Network, "连接云端登录服务超时")),
            Err(error) if error.is_connect() => return Err(AuthError::new(AuthErrorKind::Network, "无法连接云端登录服务")),
            Err(_) => return Err(AuthError::new(AuthErrorKind::Network, "请求云端登录服务失败")),
        };
        let status = response.status();
        if status == reqwest::StatusCode::NOT_FOUND {
            return Err(AuthError::new(AuthErrorKind::NotDeployed, "登录服务暂时不可用"));
        }
        let body: serde_json::Value = response.json().await.map_err(|_| {
            if status.is_success() {
                AuthError::new(AuthErrorKind::Protocol, "响应不是有效 JSON")
            } else {
                AuthError::new(AuthErrorKind::Server, format!("HTTP {status}"))
            }
        })?;
        if body.get("ok").and_then(|value| value.as_bool()) == Some(true) {
            return Ok(body.get("data").cloned().unwrap_or(serde_json::Value::Null));
        }
        let code = body.get("error").and_then(|error| error.get("code")).and_then(|value| value.as_str()).unwrap_or("");
        let message = body.get("error").and_then(|error| error.get("message")).and_then(|value| value.as_str()).unwrap_or("云端返回未知错误");
        Err(map_cloud_error(code, message, status.as_u16()))
    }

    async fn call_as<T: for<'de> Deserialize<'de>>(&self, action: &str, payload: serde_json::Value, token: Option<&str>) -> Result<T> {
        let data = self.call(action, payload, token).await?;
        serde_json::from_value(data).map_err(|error| AuthError::new(AuthErrorKind::Protocol, format!("字段不匹配：{error}")))
    }
}

fn map_cloud_error(code: &str, message: &str, status: u16) -> AuthError {
    let kind = match code {
        "ACCOUNT_NOT_FOUND" => AuthErrorKind::AccountNotFound,
        "WRONG_PASSWORD" => AuthErrorKind::WrongPassword,
        "ACCOUNT_EXISTS" => AuthErrorKind::AccountExists,
        "SCENE_EXPIRED" => AuthErrorKind::SceneExpired,
        "SCENE_USED" => AuthErrorKind::SceneUsed,
        "SCENE_PENDING" => AuthErrorKind::ScenePending,
        "SESSION_EXPIRED" | "INVALID_TOKEN" => AuthErrorKind::SessionExpired,
        "PASSWORD_NOT_SET" => AuthErrorKind::PasswordNotSet,
        "EMAIL_NOT_CONFIGURED" | "EMAIL_SEND_FAILED" => AuthErrorKind::EmailServiceUnavailable,
        "EMAIL_TOKEN_EXPIRED" => AuthErrorKind::EmailTokenExpired,
        "EMAIL_TOKEN_USED" => AuthErrorKind::EmailTokenUsed,
        "NOT_FOUND" if status == 404 => AuthErrorKind::NotDeployed,
        _ if status >= 500 => AuthErrorKind::Server,
        _ => AuthErrorKind::Other,
    };
    AuthError::new(kind, message.to_string())
}

impl AuthProvider for CloudAuthProvider {
    fn register<'a>(&'a self, account: &'a str, password: &'a str, nickname: &'a str) -> BoxFuture<'a, Result<AuthSession>> {
        Box::pin(async move {
            self.call_as("register", serde_json::json!({ "account": account, "password": password, "nickname": nickname }), None).await
        })
    }
    fn login_password<'a>(&'a self, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthSession>> {
        Box::pin(async move {
            self.call_as("login_password", serde_json::json!({ "account": account, "password": password }), None).await
        })
    }
    fn wechat_scene<'a>(&'a self) -> BoxFuture<'a, Result<WechatScene>> {
        Box::pin(async move { self.call_as("wechat_scene_create", serde_json::json!({}), None).await })
    }
    fn wechat_poll<'a>(&'a self, scene: &'a str, poll_token: &'a str) -> BoxFuture<'a, Result<WechatPoll>> {
        Box::pin(async move {
            self.call_as("wechat_poll", serde_json::json!({ "qr_scene": scene, "poll_token": poll_token }), None).await
        })
    }
    fn refresh<'a>(&'a self, refresh_token: &'a str) -> BoxFuture<'a, Result<AuthSession>> {
        Box::pin(async move {
            self.call_as("refresh", serde_json::json!({ "refresh_token": refresh_token }), None).await
        })
    }
    fn logout<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<()>> {
        Box::pin(async move {
            self.call("logout", serde_json::json!({}), Some(access_token)).await.map(|_| ())
        })
    }
    fn session<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move { self.call_as("session", serde_json::json!({}), Some(access_token)).await })
    }
    fn profile_update<'a>(&'a self, access_token: &'a str, patch: ProfilePatch) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move {
            self.call_as("profile_update", serde_json::to_value(patch).unwrap_or_default(), Some(access_token)).await
        })
    }
    fn avatar_upload<'a>(&'a self, access_token: &'a str, extension: &'a str, sha256: &'a str, bytes: Vec<u8>) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move {
            use base64::Engine;
            let bytes_base64 = base64::engine::general_purpose::STANDARD.encode(bytes);
            self.call_as(
                "avatar_upload",
                serde_json::json!({ "extension": extension, "sha256": sha256, "bytes_base64": bytes_base64 }),
                Some(access_token),
            ).await
        })
    }
    fn avatar_download<'a>(&'a self, access_token: &'a str) -> BoxFuture<'a, Result<AvatarDownload>> {
        Box::pin(async move { self.call_as("avatar_download", serde_json::json!({}), Some(access_token)).await })
    }
    fn email_request<'a>(&'a self, access_token: &'a str, email: &'a str) -> BoxFuture<'a, Result<EmailRequestResult>> {
        Box::pin(async move {
            self.call_as("email_request", serde_json::json!({ "email": email }), Some(access_token)).await
        })
    }
fn email_code_request<'a>(&'a self, access_token: &'a str, email: &'a str) -> BoxFuture<'a, Result<EmailRequestResult>> {
        Box::pin(async move {
            self.call_as("email_code_request", serde_json::json!({ "email": email }), Some(access_token)).await
        })
    }
fn email_code_verify<'a>(&'a self, access_token: &'a str, code: &'a str) -> BoxFuture<'a, Result<EmailConfirmResult>> {
        Box::pin(async move {
            self.call_as("email_code_verify", serde_json::json!({ "code": code }), Some(access_token)).await
        })
    }
    fn phone_change<'a>(&'a self, access_token: &'a str, phone: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move {
            self.call_as("phone_change", serde_json::json!({ "phone": phone, "password": password }), Some(access_token)).await
        })
    }
    fn wechat_unbind<'a>(&'a self, access_token: &'a str, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move {
            self.call_as("wechat_unbind", serde_json::json!({ "account": account, "password": password }), Some(access_token)).await
        })
    }
    fn account_bind_password<'a>(&'a self, access_token: &'a str, account: &'a str, password: &'a str) -> BoxFuture<'a, Result<AuthUser>> {
        Box::pin(async move {
            self.call_as("account_bind_password", serde_json::json!({ "account": account, "password": password }), Some(access_token)).await
        })
    }
    fn memory_pull<'a>(&'a self, access_token: &'a str, since_revision: u64) -> BoxFuture<'a, Result<MemoryPull>> {
        Box::pin(async move {
            self.call_as("memory_pull", serde_json::json!({ "since_revision": since_revision }), Some(access_token)).await
        })
    }
    fn memory_push<'a>(&'a self, access_token: &'a str, items: Vec<MemorySyncItem>) -> BoxFuture<'a, Result<MemoryPushResult>> {
        Box::pin(async move {
            crate::memory_sync::ensure_payload_safe(&serde_json::to_value(&items).unwrap_or_default())
                .map_err(|message| AuthError::new(AuthErrorKind::Protocol, message))?;
            self.call_as("memory_push", serde_json::json!({ "items": items }), Some(access_token)).await
        })
    }
    fn msync_push<'a>(&'a self, access_token: &'a str, items: Vec<MsyncItem>) -> BoxFuture<'a, Result<MsyncPushResult>> {
        Box::pin(async move {
            self.call_as("msync_push", serde_json::json!({ "items": items }), Some(access_token)).await
        })
    }
    fn msync_pull<'a>(&'a self, access_token: &'a str, kinds: Option<Vec<String>>, since_ms: Option<u64>) -> BoxFuture<'a, Result<MsyncPull>> {
        Box::pin(async move {
            let mut payload = serde_json::json!({});
            if let Some(kinds) = kinds {
                payload["kinds"] = serde_json::json!(kinds);
            }
            if let Some(since_ms) = since_ms {
                payload["since_ms"] = serde_json::json!(since_ms);
            }
            self.call_as("msync_pull", payload, Some(access_token)).await
        })
    }
    fn mtask_poll<'a>(&'a self, access_token: &'a str, device: &'a str) -> BoxFuture<'a, Result<MtaskList>> {
        Box::pin(async move {
            self.call_as("mtask_poll", serde_json::json!({ "device": device }), Some(access_token)).await
        })
    }
    fn mtask_update<'a>(&'a self, access_token: &'a str, task_id: &'a str, status: &'a str, result: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>> {
        Box::pin(async move {
            self.call_as(
                "mtask_update",
                serde_json::json!({ "task_id": task_id, "status": status, "result": result }),
                Some(access_token),
            ).await
        })
    }
    fn mtask_list<'a>(&'a self, access_token: &'a str, limit: u32) -> BoxFuture<'a, Result<MtaskList>> {
        Box::pin(async move {
            self.call_as("mtask_list", serde_json::json!({ "limit": limit }), Some(access_token)).await
        })
    }
    fn mtask_update_ex<'a>(&'a self, access_token: &'a str, task_id: &'a str, status: &'a str, result: &'a str, approval_id: &'a str) -> BoxFuture<'a, Result<MtaskUpdateResult>> {
        Box::pin(async move {
            self.call_as(
                "mtask_update",
                serde_json::json!({ "task_id": task_id, "status": status, "result": result, "approval_id": approval_id }),
                Some(access_token),
            ).await
        })
    }
}

// ---------------------------------------------------------------------------
// 本地状态机
// ---------------------------------------------------------------------------

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SceneStatus {
    Pending,
    Confirmed,
    Expired,
    Used,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LoginScene {
    pub qr_scene: String,
    pub poll_token: String,
    pub created_at_ms: u64,
    pub expires_at_ms: u64,
    pub status: SceneStatus,
}

impl LoginScene {
    pub fn new(qr_scene: impl Into<String>, poll_token: impl Into<String>, now_ms: u64, expires_at_ms: u64) -> Result<Self> {
        let scene = LoginScene {
            qr_scene: qr_scene.into(),
            poll_token: poll_token.into(),
            created_at_ms: now_ms,
            expires_at_ms,
            status: SceneStatus::Pending,
        };
        scene.validate()?;
        Ok(scene)
    }

    fn validate(&self) -> Result<()> {
        if self.qr_scene.trim().is_empty() || self.qr_scene.len() > 64 || self.qr_scene.chars().any(char::is_control) {
            return Err(AuthError::new(AuthErrorKind::Other, "二维码 scene 无效"));
        }
        if self.poll_token.len() < 16 || self.poll_token.chars().any(char::is_control) {
            return Err(AuthError::new(AuthErrorKind::Other, "二维码轮询令牌无效"));
        }
        if self.expires_at_ms <= self.created_at_ms {
            return Err(AuthError::new(AuthErrorKind::Other, "二维码有效期无效"));
        }
        Ok(())
    }

    pub fn status_at(&self, now_ms: u64) -> SceneStatus {
        if self.status == SceneStatus::Used {
            return SceneStatus::Used;
        }
        if self.status == SceneStatus::Confirmed {
            return SceneStatus::Confirmed;
        }
        if now_ms >= self.expires_at_ms {
            return SceneStatus::Expired;
        }
        SceneStatus::Pending
    }

    pub fn confirm(&mut self, now_ms: u64) -> Result<()> {
        match self.status_at(now_ms) {
            SceneStatus::Pending => { self.status = SceneStatus::Confirmed; Ok(()) }
            SceneStatus::Expired => Err(AuthError::new(AuthErrorKind::SceneExpired, "二维码已过期")),
            SceneStatus::Used => Err(AuthError::new(AuthErrorKind::SceneUsed, "二维码已使用")),
            SceneStatus::Confirmed => Ok(()),
        }
    }

    /// 确认后兑换一次会话；兑换后状态永久变为 Used，防止重放。
    pub fn take(&mut self, now_ms: u64) -> Result<()> {
        match self.status_at(now_ms) {
            SceneStatus::Confirmed => { self.status = SceneStatus::Used; Ok(()) }
            SceneStatus::Pending => Err(AuthError::new(AuthErrorKind::ScenePending, "尚未确认")),
            SceneStatus::Expired => Err(AuthError::new(AuthErrorKind::SceneExpired, "二维码已过期")),
            SceneStatus::Used => Err(AuthError::new(AuthErrorKind::SceneUsed, "二维码已使用")),
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "state", rename_all = "snake_case")]
pub enum EmailVerification {
    None,
    Pending { email_masked: String, token_hash: String, expires_at_ms: u64 },
    Verified { email_masked: String },
}

impl Default for EmailVerification {
    fn default() -> Self { EmailVerification::None }
}

impl EmailVerification {
    pub fn begin(email_masked: impl Into<String>, token_hash: impl Into<String>, now_ms: u64, ttl_ms: u64) -> Result<Self> {
        let masked = email_masked.into();
        let hash = token_hash.into();
        if masked.trim().is_empty() || hash.len() != 64 {
            return Err(AuthError::new(AuthErrorKind::Other, "邮箱验证状态参数无效"));
        }
        Ok(EmailVerification::Pending { email_masked: masked, token_hash: hash, expires_at_ms: now_ms.saturating_add(ttl_ms.max(1)) })
    }

    pub fn confirm(&self, token_hash: &str, now_ms: u64) -> Result<Self> {
        match self {
            EmailVerification::None => Err(AuthError::new(AuthErrorKind::EmailTokenExpired, "没有待验证的邮箱")),
            EmailVerification::Verified { .. } => Err(AuthError::new(AuthErrorKind::EmailTokenUsed, "邮箱已验证")),
            EmailVerification::Pending { email_masked, token_hash: expected, expires_at_ms } => {
                if now_ms >= *expires_at_ms {
                    return Err(AuthError::new(AuthErrorKind::EmailTokenExpired, "验证链接已过期"));
                }
                if !crate::crypto::constant_time_eq(expected.as_bytes(), token_hash.as_bytes()) {
                    return Err(AuthError::new(AuthErrorKind::Other, "验证令牌不匹配"));
                }
                Ok(EmailVerification::Verified { email_masked: email_masked.clone() })
            }
        }
    }
}

pub fn mask_email(email: &str) -> String {
    let trimmed = email.trim();
    let Some((local, domain)) = trimmed.split_once('@') else { return String::new(); };
    let first = local.chars().next().unwrap_or('*');
    let stars = "*".repeat(local.chars().count().saturating_sub(1).clamp(1, 4));
    format!("{first}{stars}@{domain}")
}

pub fn validate_email(email: &str) -> Result<()> {
    let value = email.trim();
    if value.len() < 5 || value.len() > 254 || value.chars().any(char::is_control) || !value.contains('@') {
        return Err(AuthError::new(AuthErrorKind::Other, "邮箱格式不正确"));
    }
    let (local, domain) = value.split_once('@').unwrap();
    if local.is_empty() || domain.is_empty() || !domain.contains('.') || domain.starts_with('.') || domain.ends_with('.') {
        return Err(AuthError::new(AuthErrorKind::Other, "邮箱格式不正确"));
    }
    Ok(())
}

pub fn validate_account(account: &str) -> Result<()> {
    let value = account.trim();
    if value.len() < 4 || value.len() > 64 || value.chars().any(char::is_control) {
        return Err(AuthError::new(AuthErrorKind::Other, "账号须为 4–64 个可见字符"));
    }
    Ok(())
}

pub fn validate_password(password: &str) -> Result<()> {
    if password.chars().count() < 8 || password.len() > 256 {
        return Err(AuthError::new(AuthErrorKind::Other, "密码至少 8 位"));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn scene_state_machine_pending_confirmed_expired_used() {
        let mut scene = LoginScene::new("scene-abc", "poll-token-0123456789", 1_000, 2_000).unwrap();
        assert_eq!(scene.status_at(1_500), SceneStatus::Pending);
        assert!(matches!(scene.take(1_500), Err(e) if e.kind == AuthErrorKind::ScenePending));
        scene.confirm(1_500).unwrap();
        assert_eq!(scene.status_at(1_500), SceneStatus::Confirmed);
        scene.take(1_500).unwrap();
        assert_eq!(scene.status_at(1_500), SceneStatus::Used);
        assert!(matches!(scene.take(1_500), Err(e) if e.kind == AuthErrorKind::SceneUsed));
        let mut expired = LoginScene::new("scene-exp", "poll-token-0123456789", 1_000, 2_000).unwrap();
        assert_eq!(expired.status_at(2_001), SceneStatus::Expired);
        assert!(matches!(expired.confirm(2_001), Err(e) if e.kind == AuthErrorKind::SceneExpired));
    }

    #[test]
    fn email_verification_state_machine_requires_token_and_expiry() {
        let hash = crate::crypto::sha256_hex(b"token-1");
        let pending = EmailVerification::begin("a****@example.com", hash.clone(), 100, 50).unwrap();
        assert!(pending.confirm(&hash, 120).is_ok());
        assert!(matches!(pending.confirm(&hash, 160), Err(e) if e.kind == AuthErrorKind::EmailTokenExpired));
        assert!(matches!(pending.confirm(&crate::crypto::sha256_hex(b"other"), 120), Err(e) if e.kind == AuthErrorKind::Other));
        let verified = pending.confirm(&hash, 120).unwrap();
        assert!(matches!(verified.confirm(&hash, 120), Err(e) if e.kind == AuthErrorKind::EmailTokenUsed));
    }

    #[test]
    fn masking_and_validation_are_sane() {
        assert_eq!(mask_email("zhangsan@example.com"), "z****@example.com");
        assert!(validate_email("zhangsan@example.com").is_ok());
        assert!(validate_email("bad").is_err());
        assert!(validate_account("user01").is_ok());
        assert!(validate_password("12345678").is_ok());
        assert!(validate_password("1234567").is_err());
    }

    #[test]
    fn cloud_http_errors_are_classified_apart() {
        use std::io::{Read, Write};
        use std::net::TcpListener;

        fn serve_once(status: &str, body: &str) -> String {
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let address = listener.local_addr().unwrap();
            let status = status.to_string();
            let body = body.to_string();
            std::thread::spawn(move || {
                if let Ok((mut stream, _)) = listener.accept() {
                    let mut buffer = [0u8; 4096];
                    let _ = stream.read(&mut buffer);
                    let response = format!("HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
                    let _ = stream.write_all(response.as_bytes());
                }
            });
            format!("http://{address}/yanbanAuth")
        }

        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        let not_deployed = CloudAuthProvider::new(serve_once("404 Not Found", "")).unwrap();
        assert_eq!(runtime.block_on(not_deployed.wechat_scene()).unwrap_err().kind, AuthErrorKind::NotDeployed);

        let wrong = CloudAuthProvider::new(serve_once("400 Bad Request", r#"{"ok":false,"error":{"code":"WRONG_PASSWORD","message":"密码错误"}}"#)).unwrap();
        assert_eq!(runtime.block_on(wrong.login_password("demo", "password8")).unwrap_err().kind, AuthErrorKind::WrongPassword);

        let unreachable = CloudAuthProvider::new("http://127.0.0.1:1/yanbanAuth").unwrap();
        assert_eq!(runtime.block_on(unreachable.wechat_scene()).unwrap_err().kind, AuthErrorKind::Network);

        assert!(AuthError::new(AuthErrorKind::AccountNotFound, "").user_message().contains("账号不存在"));
        assert!(AuthError::new(AuthErrorKind::SceneExpired, "").user_message().contains("过期"));
        assert!(AuthError::new(AuthErrorKind::Network, "无法连接").user_message().starts_with("无法连接登录服务"));
    }

    #[test]
    fn missing_provider_never_fakes_success() {
        let provider = MissingAuthProvider;
        let error = tauri_runtime_block(provider.login_password("demo", "password8"));
        assert_eq!(error.kind, AuthErrorKind::NotConfigured);
        assert!(DEFAULT_AUTH_ENDPOINT.starts_with("https://"));
        assert!(!error.user_message().contains("YANBAN_AUTH_ENDPOINT"));
    }

    fn tauri_runtime_block<T>(future: BoxFuture<'_, Result<T>>) -> AuthError {
        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        match runtime.block_on(future) {
            Ok(_) => panic!("预期失败但成功返回"),
            Err(error) => error,
        }
    }
}
