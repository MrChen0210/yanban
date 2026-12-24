//! Task 12: real account auth (CloudBase HTTP trigger), local profile/avatar,
//! email verification requests, WeChat scene polling and incremental memory sync.
//!
//! Secrets: refresh tokens are only persisted through Windows DPAPI; access
//! tokens live in memory. Nothing here ever logs token or password material.

use crate::credentials;
use crate::Services;
use base64::Engine;
use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tauri::{AppHandle, Emitter};
use yanban_core::auth::{
    validate_account, validate_email, validate_password, AuthError, AuthErrorKind, AuthProvider,
    AuthSession, AuthUser, CloudAuthProvider, EmailRequestResult, LoginScene, MissingAuthProvider, ProfilePatch,
    DEFAULT_AUTH_ENDPOINT,
    WechatPoll,
};
use yanban_core::memory_sync::{MemorySyncState, RemoteMemoryItem};
use yanban_core::settings::Settings;
use yanban_core::task6::{now_ms, Task6Store};

const SESSION_FILE: &str = "auth-session-v1.json";
const PROFILE_FILE: &str = "profile-v1.json";
const ONBOARDING_FILE: &str = "onboarding-v1.json";
const MAX_AVATAR_BYTES: u64 = 10 * 1024 * 1024;

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
struct StoredSession {
    #[serde(default)]
    schema_version: u32,
    #[serde(default)]
    endpoint: String,
    #[serde(default)]
    refresh_ciphertext_hex: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
struct ProfileCache {
    #[serde(default)]
    schema_version: u32,
    #[serde(default)]
    local_nickname: String,
    #[serde(default)]
    nickname_updated_ms: u64,
    #[serde(default)]
    email_masked: String,
    #[serde(default)]
    email_verified: bool,
    #[serde(default)]
    pending_email_masked: String,
    #[serde(default)]
    phone_masked: String,
    #[serde(default)]
    password_set: bool,
    #[serde(default)]
    wechat_bound: bool,
    #[serde(default)]
    account: String,
    #[serde(default)]
    avatar_origin: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct OnboardingState {
    #[serde(default)]
    login_done: bool,
    #[serde(default)]
    assistant_done: bool,
    #[serde(default)]
    model_done: bool,
    #[serde(default)]
    skipped: Vec<String>,
}

#[derive(Clone, Debug)]
struct AuthState {
    access_token: String,
    refresh_token: String,
    expires_at_ms: u64,
    user: AuthUser,
}

#[derive(Clone, Debug, Default)]
struct SceneRuntime {
    scene: Option<LoginScene>,
    status: String,
    message: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct MemorySyncStatus {
    pub enabled: bool,
    pub logged_in: bool,
    pub syncing: bool,
    pub last_sync_ms: u64,
    pub revision: u64,
    pub pending_conflicts: usize,
    pub last_error: String,
}

impl Default for MemorySyncStatus {
    fn default() -> Self {
        Self { enabled: true, logged_in: false, syncing: false, last_sync_ms: 0, revision: 0, pending_conflicts: 0, last_error: String::new() }
    }
}

#[derive(Clone, Serialize)]
pub struct AuthSessionView {
    pub logged_in: bool,
    pub endpoint_configured: bool,
    pub user: Option<AuthUser>,
    pub nickname: String,
    pub email_masked: String,
    pub avatar_path: String,
    pub avatar_hash: String,
    pub notice: String,
    pub last_error: String,
}

#[derive(Serialize)]
pub struct ProfileMutation {
    pub settings: Settings,
    pub cloud_synced: bool,
    pub message: String,
}

#[derive(Serialize)]
pub struct AvatarResult {
    pub path: String,
    pub hash: String,
    pub size_bytes: u64,
    pub data_url: String,
    pub cloud_synced: bool,
    pub message: String,
}

#[derive(Serialize)]
pub struct EmailChangeView {
    pub masked_email: String,
    pub message: String,
    pub pending: bool,
}

#[derive(Serialize)]
pub struct WechatStartView {
    pub qr_scene: String,
    pub expires: u64,
    pub expires_at_ms: u64,
    pub qr_image: Option<String>,
    pub message: String,
}

pub struct AuthService {
    app: AppHandle,
    data_dir: PathBuf,
    settings: Arc<yanban_core::settings::Store>,
    task6: Arc<Task6Store>,
    provider: Arc<dyn AuthProvider>,
    endpoint: String,
    endpoint_configured: bool,
    state: Mutex<Option<AuthState>>,
    scene: Mutex<SceneRuntime>,
    sync_lock: tokio::sync::Mutex<()>,
    sync_status: Mutex<MemorySyncStatus>,
    last_error: Mutex<String>,
    onboarding_lock: Mutex<()>,
}

fn read_json<T: for<'de> Deserialize<'de> + Default>(path: &Path) -> T {
    std::fs::read(path)
        .ok()
        .filter(|bytes| bytes.len() < 512 * 1024)
        .and_then(|bytes| serde_json::from_slice::<T>(&bytes).ok())
        .unwrap_or_default()
}

fn write_json<T: Serialize>(path: &Path, value: &T) -> Result<(), String> {
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent).map_err(|_| "创建配置目录失败")?;
    }
    let bytes = serde_json::to_vec_pretty(value).map_err(|_| "编码配置失败")?;
    let tmp = path.with_extension("next");
    std::fs::write(&tmp, bytes).map_err(|_| "写入配置失败")?;
    #[cfg(windows)]
    if path.exists() {
        std::fs::remove_file(path).map_err(|_| "替换配置失败")?;
    }
    std::fs::rename(&tmp, path).map_err(|_| "提交配置失败".to_string())
}

fn hex_encode(bytes: &[u8]) -> String {
    bytes.iter().map(|byte| format!("{byte:02x}")).collect()
}

fn hex_decode(value: &str) -> Result<Vec<u8>, String> {
    if value.is_empty() || value.len() % 2 != 0 || value.len() > 128 * 1024 {
        return Err("认证凭据格式无效".into());
    }
    value.as_bytes().chunks_exact(2).map(|pair| {
        let digit = |byte: u8| match byte {
            b'0'..=b'9' => Some(byte - b'0'),
            b'a'..=b'f' => Some(byte - b'a' + 10),
            b'A'..=b'F' => Some(byte - b'A' + 10),
            _ => None,
        };
        Ok((digit(pair[0]).ok_or("认证凭据格式无效")? << 4) | digit(pair[1]).ok_or("认证凭据格式无效")?)
    }).collect()
}

impl AuthService {
    pub fn new(app: AppHandle, data_dir: PathBuf, settings: Arc<yanban_core::settings::Store>, task6: Arc<Task6Store>) -> Arc<Self> {
        // 端点优先级：环境变量 > 数据目录 auth-endpoint.txt > 内置默认入口。
        // 普通用户无需任何配置即可微信扫码/账号密码登录；覆盖值无效时回落内置入口，
        // 不把内部变量名或部署路径暴露给用户。
        let candidates = [
            std::env::var("YANBAN_AUTH_ENDPOINT").ok().filter(|value| !value.trim().is_empty()),
            std::fs::read_to_string(data_dir.join("auth-endpoint.txt")).ok()
                .map(|value| value.trim().to_string()).filter(|value| !value.is_empty()),
            Some(DEFAULT_AUTH_ENDPOINT.to_string()),
        ];
        let mut endpoint = None;
        let mut provider: Arc<dyn AuthProvider> = Arc::new(MissingAuthProvider);
        let mut endpoint_configured = false;
        for candidate in candidates.into_iter().flatten() {
            match CloudAuthProvider::new(&candidate) {
                Ok(cloud) => {
                    endpoint = Some(candidate);
                    provider = Arc::new(cloud);
                    endpoint_configured = true;
                    break;
                }
                Err(error) => eprintln!("登录服务地址无效，已回落内置入口：{}", error.user_message()),
            }
        }
        Arc::new(Self {
            app,
            data_dir,
            settings,
            task6,
            provider,
            endpoint: endpoint.clone().unwrap_or_default(),
            endpoint_configured,
            state: Mutex::new(None),
            scene: Mutex::new(SceneRuntime { status: "idle".into(), ..Default::default() }),
            sync_lock: tokio::sync::Mutex::new(()),
            sync_status: Mutex::new(MemorySyncStatus::default()),
            last_error: Mutex::new(String::new()),
            onboarding_lock: Mutex::new(()),
        })
    }

    pub fn start_background(self: &Arc<Self>) {
        let service = self.clone();
        tauri::async_runtime::spawn(async move {
            service.restore_session().await;
            if service.is_logged_in() && service.settings.get().map(|prefs| prefs.mem_cloud).unwrap_or(false) {
                let _ = service.sync_memories_now().await;
            }
            loop {
                tokio::time::sleep(Duration::from_secs(60)).await;
                let enabled = service.settings.get().map(|prefs| prefs.mem_cloud).unwrap_or(false);
                if enabled && service.is_logged_in() {
                    let _ = service.sync_memories_now().await;
                }
            }
        });
    }

    fn path(&self, name: &str) -> PathBuf { self.data_dir.join(name) }
    fn profile(&self) -> ProfileCache { read_json(&self.path(PROFILE_FILE)) }
    fn save_profile(&self, cache: &ProfileCache) -> Result<(), String> { write_json(&self.path(PROFILE_FILE), cache) }
    fn onboarding(&self) -> OnboardingState { read_json(&self.path(ONBOARDING_FILE)) }

    pub fn is_logged_in(&self) -> bool {
        self.state.lock().ok().and_then(|state| state.as_ref().map(|_| true)).unwrap_or(false)
    }

    pub(crate) fn provider(&self) -> Arc<dyn AuthProvider> {
        self.provider.clone()
    }

    pub fn endpoint_configured(&self) -> bool {
        self.endpoint_configured && !self.endpoint.trim().is_empty()
    }

    /// CloudBase credentials for artifact sharing. Returns the configured auth
    /// HTTP endpoint and a short-lived access token; never logs either value.
    pub async fn share_credentials(&self) -> Result<(String, String), String> {
        if self.endpoint.trim().is_empty() {
            return Err("分享服务暂时不可用，请稍后重试".into());
        }
        if !self.is_logged_in() {
            return Err("请先登录研伴账号后再分享".into());
        }
        let (token, _user) = self.access().await.map_err(|error| error.user_message())?;
        Ok((self.endpoint.clone(), token))
    }

    pub fn current_account_hash(&self) -> Option<String> {
        self.state.lock().ok().and_then(|state| state.as_ref().map(|state| yanban_core::crypto::sha256_hex(state.user.id.as_bytes()))).map(|hash| hash[..16].to_string())
    }

    pub fn visibility(&self) -> (bool, Option<String>) {
        (self.is_logged_in(), self.current_account_hash())
    }

    fn remember_error(&self, error: &AuthError) {
        if let Ok(mut slot) = self.last_error.lock() {
            *slot = error.user_message();
        }
    }

    fn session_view(&self, notice: impl Into<String>) -> AuthSessionView {
        let settings = self.settings.get().unwrap_or_default();
        let (logged_in, user) = self.state.lock().ok().and_then(|state| state.as_ref().map(|state| (true, Some(state.user.clone())))).unwrap_or((false, None));
        AuthSessionView {
            logged_in,
            endpoint_configured: self.endpoint_configured,
            user,
            nickname: settings.nickname,
            email_masked: settings.email,
            avatar_path: settings.avatar_path,
            avatar_hash: settings.avatar_hash,
            notice: notice.into(),
            last_error: self.last_error.lock().map(|value| value.clone()).unwrap_or_default(),
        }
    }

    fn emit_session(&self, notice: impl Into<String>) {
        let _ = self.app.emit("yanban://auth/session", self.session_view(notice));
    }

    fn emit_sync(&self) {
        if let Ok(status) = self.sync_status.lock() {
            let _ = self.app.emit("yanban://memory/sync", status.clone());
        }
    }

    async fn store_session(&self, session: AuthSession) -> Result<Option<String>, String> {
        if session.refresh_token.trim().is_empty() || session.access_token.trim().is_empty() {
            return Err("云端返回的会话令牌为空".into());
        }
        let ciphertext = credentials::protect_secret(session.refresh_token.as_bytes())?;
        let stored = StoredSession {
            schema_version: 1,
            endpoint: String::new(),
            refresh_ciphertext_hex: hex_encode(&ciphertext),
        };
        write_json(&self.path(SESSION_FILE), &stored)?;
        {
            let mut state = self.state.lock().map_err(|_| "认证状态锁不可用")?;
            *state = Some(AuthState {
                access_token: session.access_token,
                refresh_token: session.refresh_token,
                expires_at_ms: session.expires_at_ms,
                user: session.user,
            });
        }
        let notice = self.apply_cloud_profile().await?;
        self.emit_session(notice.clone().unwrap_or_default());
        Ok(notice)
    }

    async fn restore_session(&self) {
        let stored: StoredSession = read_json(&self.path(SESSION_FILE));
        if stored.refresh_ciphertext_hex.is_empty() {
            return;
        }
        if !self.endpoint_configured {
            self.remember_error(&AuthError::not_configured());
            return;
        }
        let refresh_token = match hex_decode(&stored.refresh_ciphertext_hex).and_then(|bytes| credentials::unprotect_secret(&bytes)).and_then(|bytes| String::from_utf8(bytes).map_err(|_| "认证凭据解码失败".to_string())) {
            Ok(token) => token,
            Err(error) => {
                eprintln!("恢复登录状态失败：{error}");
                return;
            }
        };
        match self.provider.refresh(&refresh_token).await {
            Ok(session) => { let _ = self.store_session(session).await; }
            Err(error) => {
                if matches!(error.kind, AuthErrorKind::SessionExpired | AuthErrorKind::WrongPassword) {
                    let _ = std::fs::remove_file(self.path(SESSION_FILE));
                }
                self.remember_error(&error);
                self.emit_session(String::new());
            }
        }
    }

    pub(crate) async fn access(&self) -> Result<(String, AuthUser), AuthError> {
        let snapshot = {
            let state = self.state.lock().map_err(|_| AuthError::new(AuthErrorKind::Other, "认证状态锁不可用"))?;
            state.clone()
        };
        let Some(mut state) = snapshot else {
            return Err(AuthError::new(AuthErrorKind::SessionExpired, "未登录"));
        };
        if state.expires_at_ms > now_ms() + 60_000 {
            return Ok((state.access_token, state.user));
        }
        match self.provider.refresh(&state.refresh_token).await {
            Ok(session) => {
                let user = session.user.clone();
                let access = session.access_token.clone();
                if let Err(error) = self.store_session(session).await {
                    return Err(AuthError::new(AuthErrorKind::Other, error));
                }
                state.access_token = access;
                state.user = user.clone();
                Ok((state.access_token, user))
            }
            Err(error) => {
                if matches!(error.kind, AuthErrorKind::SessionExpired) {
                    if let Ok(mut slot) = self.state.lock() { *slot = None; }
                    let _ = std::fs::remove_file(self.path(SESSION_FILE));
                    self.emit_session("登录已过期，请重新登录");
                }
                Err(error)
            }
        }
    }

    /// Apply cloud profile to local settings. Cloud-newer nickname wins and the
    /// user is told; local-newer nickname is pushed to the cloud.
    async fn apply_cloud_profile(&self) -> Result<Option<String>, String> {
        let (user, token) = {
            let user = self.state.lock().ok().and_then(|state| state.as_ref().map(|state| state.user.clone()));
            let token = self.state.lock().ok().and_then(|state| state.as_ref().map(|state| state.access_token.clone()));
            match (user, token) { (Some(user), Some(token)) => (user, token), _ => return Ok(None) }
        };
        let mut cache = self.profile();
        if cache.schema_version == 0 { cache.schema_version = 1; }
        let mut notice = None;
        let mut settings = self.settings.get().unwrap_or_default();
        if cache.local_nickname.is_empty() {
            cache.local_nickname = settings.nickname.clone();
        }
        let cloud_nickname = user.nickname.trim();
        if !cloud_nickname.is_empty() && settings.nickname != cloud_nickname {
            if cache.nickname_updated_ms > user.updated_at_ms {
                match self.provider.profile_update(&token, ProfilePatch { nickname: Some(settings.nickname.clone()), avatar_ref: None, avatar_hash: None }).await {
                    Ok(updated) => {
                        if let Ok(mut state) = self.state.lock() { if let Some(state) = state.as_mut() { state.user = updated.clone(); } }
                        cache.nickname_updated_ms = updated.updated_at_ms.max(now_ms());
                    }
                    Err(error) => notice = Some(format!("本机昵称尚未同步到云端：{}", error.user_message())),
                }
            } else {
                settings.nickname = cloud_nickname.to_string();
                cache.local_nickname = cloud_nickname.to_string();
                cache.nickname_updated_ms = user.updated_at_ms;
                notice = Some(format!("云端昵称较新，已采用「{cloud_nickname}」"));
            }
        }
        settings.email = user.email_masked.clone();
        cache.email_masked = user.email_masked.clone();
        cache.email_verified = user.email_verified;
        cache.pending_email_masked = String::new();
        cache.phone_masked = user.phone_masked.clone();
        cache.password_set = user.password_set;
        cache.wechat_bound = user.wechat_bound;
        cache.account = user.account.clone();
        if !user.avatar_hash.is_empty() && user.avatar_hash != settings.avatar_hash {
            match self.provider.avatar_download(&token).await {
                Ok(download) => {
                    let bytes = base64::engine::general_purpose::STANDARD.decode(download.bytes_base64.as_bytes()).map_err(|_| "云端头像编码无效")?;
                    let saved = self.save_avatar_bytes(&download.extension, &bytes)?;
                    settings.avatar_path = saved.path;
                    settings.avatar_hash = saved.hash;
                    cache.avatar_origin = "cloud".into();
                }
                Err(error) => notice = Some(format!("云端头像下载失败：{}", error.user_message())),
            }
        } else if user.avatar_hash.is_empty() && !settings.avatar_hash.is_empty() && user.avatar_ref.is_empty() {
            let bytes = std::fs::read(self.data_dir.join(&settings.avatar_path)).unwrap_or_default();
            let extension = settings.avatar_path.rsplit('.').next().unwrap_or("png").to_string();
            if !bytes.is_empty() {
                match self.provider.avatar_upload(&token, &extension, &settings.avatar_hash, bytes).await {
                    Ok(updated) => {
                        if let Ok(mut state) = self.state.lock() { if let Some(state) = state.as_mut() { state.user = updated; } }
                        cache.avatar_origin = "local".into();
                    }
                    Err(error) => notice = Some(format!("本机头像尚未同步到云端：{}", error.user_message())),
                }
            }
        }
        if let Ok(saved) = self.save_settings(settings) { let _ = saved; }
        self.save_profile(&cache)?;
        Ok(notice)
    }

    fn save_settings(&self, next: Settings) -> Result<Settings, String> {
        let mut attempt = 0;
        loop {
            match self.settings.save(next.clone()) {
                Ok(saved) => return Ok(saved),
                Err(error) if error.contains("修改") && attempt < 2 => {
                    attempt += 1;
                    let latest = self.settings.get()?;
                    let mut merged = latest;
                    merged.nickname = next.nickname.clone();
                    merged.email = next.email.clone();
                    merged.avatar_path = next.avatar_path.clone();
                    merged.avatar_hash = next.avatar_hash.clone();
                    return self.settings.save(merged);
                }
                Err(error) => return Err(error),
            }
        }
    }

    fn save_avatar_bytes(&self, extension: &str, bytes: &[u8]) -> Result<AvatarResult, String> {
        use image::{ImageFormat, imageops::FilterType};
        let ext = match extension.to_ascii_lowercase().as_str() {
            "png" => "png",
            "jpg" | "jpeg" => "jpg",
            other => return Err(format!("头像格式不支持：.{other}（仅支持 PNG/JPG）")),
        };
        if bytes.is_empty() { return Err("头像文件为空".into()); }
        if bytes.len() as u64 > MAX_AVATAR_BYTES { return Err("头像图片超过 10MB，请选择更小的图片".into()); }
        let image = image::load_from_memory(bytes).map_err(|_| "无法解析图片，请选择有效的 PNG/JPG 文件")?;
        let (width, height) = (image.width(), image.height());
        if width == 0 || height == 0 { return Err("图片尺寸无效".into()); }
        let side = width.min(height);
        let x = (width - side) / 2;
        let y = (height - side) / 2;
        let cropped = image.crop_imm(x, y, side, side).resize_exact(512, 512, FilterType::Lanczos3);
        let mut output = Vec::new();
        let format = if ext == "png" { ImageFormat::Png } else { ImageFormat::Jpeg };
        cropped.write_to(&mut std::io::Cursor::new(&mut output), format).map_err(|_| "保存头像图片失败")?;
        let hash = yanban_core::crypto::sha256_hex(&output);
        let relative = format!("avatars/avatar.{ext}");
        let absolute = self.data_dir.join(&relative);
        if let Some(parent) = absolute.parent() { std::fs::create_dir_all(parent).map_err(|_| "创建头像目录失败")?; }
        std::fs::write(&absolute, &output).map_err(|_| "写入头像文件失败")?;
        let mut settings = self.settings.get()?;
        settings.avatar_path = relative.clone();
        settings.avatar_hash = hash.clone();
        self.save_settings(settings)?;
        let mime = if ext == "png" { "image/png" } else { "image/jpeg" };
        let data_url = format!("data:{mime};base64,{}", base64::engine::general_purpose::STANDARD.encode(&output));
        Ok(AvatarResult { path: relative, hash, size_bytes: output.len() as u64, data_url, cloud_synced: false, message: "头像已保存到本机".into() })
    }

    fn avatar_data_url(&self) -> Option<String> {
        let settings = self.settings.get().ok()?;
        if settings.avatar_path.is_empty() { return None; }
        let path = self.data_dir.join(&settings.avatar_path);
        let bytes = std::fs::read(path).ok()?;
        let mime = if settings.avatar_path.ends_with(".png") { "image/png" } else { "image/jpeg" };
        Some(format!("data:{mime};base64,{}", base64::engine::general_purpose::STANDARD.encode(bytes)))
    }

    async fn push_avatar(&self, avatar: &AvatarResult) -> Result<bool, String> {
        if !self.is_logged_in() { return Ok(false); }
        let (token, _) = self.access().await.map_err(|error| error.user_message())?;
        let extension = avatar.path.rsplit('.').next().unwrap_or("png");
        let bytes = std::fs::read(self.data_dir.join(&avatar.path)).map_err(|_| "读取头像文件失败")?;
        match self.provider.avatar_upload(&token, extension, &avatar.hash, bytes).await {
            Ok(user) => {
                if let Ok(mut state) = self.state.lock() { if let Some(state) = state.as_mut() { state.user = user.clone(); } }
                let mut cache = self.profile();
                cache.avatar_origin = "local".into();
                let _ = self.save_profile(&cache);
                Ok(true)
            }
            Err(error) => Err(format!("头像已保存在本机，但云端同步失败：{}", error.user_message())),
        }
    }

    pub async fn sync_memories_now(&self) -> Result<MemorySyncStatus, String> {
        let settings = self.settings.get()?;
        let mut status = self.sync_status.lock().map(|value| value.clone()).unwrap_or_default();
        status.enabled = settings.mem_cloud;
        status.logged_in = self.is_logged_in();
        if !settings.mem_cloud {
            status.syncing = false;
            status.last_error = String::new();
            self.store_sync_status(status.clone())?;
            return Ok(status);
        }
        if !self.is_logged_in() {
            status.syncing = false;
            status.last_error = "未登录：登录后同步".into();
            self.store_sync_status(status.clone())?;
            return Ok(status);
        }
        let _guard = self.sync_lock.lock().await;
        if let Ok(mut slot) = self.sync_status.lock() { slot.syncing = true; }
        self.emit_sync();
        let account_hash = self.current_account_hash().ok_or("未登录")?;
        let state_dir = self.data_dir.join("memory-sync-v1");
        let state_path = state_dir.join(format!("{account_hash}.json"));
        let mut sync_state = MemorySyncState::load(&state_path);
        if sync_state.account_hash != account_hash { sync_state = MemorySyncState { account_hash: account_hash.clone(), version: 1, ..Default::default() }; }
        let result = async {
            let (token, _) = self.access().await.map_err(|error| error.user_message())?;
            let mut merged = None;
            loop {
                let pull = self.provider.memory_pull(&token, sync_state.last_revision).await.map_err(|error| error.user_message())?;
                let page = pull.items.len();
                merged = Some(self.task6.merge_remote_memories(pull.items, &account_hash)?);
                let before = sync_state.last_revision;
                sync_state.last_revision = sync_state.last_revision.max(pull.revision);
                // 满页（1000）说明还有积压：继续拉下一页，不能标最新跳过。
                if page < 1000 || sync_state.last_revision == before { break; }
            }
            let mut pushed = 0usize;
            loop {
                let dirty = self.task6.dirty_memory_items(&account_hash, 200)?;
                if dirty.is_empty() { break; }
                let outcome = self.provider.memory_push(&token, dirty).await.map_err(|error| error.user_message())?;
                let accepted_count = outcome.accepted.len();
                let conflict_count = outcome.conflicts.len();
                for accepted in &outcome.accepted {
                    self.task6.mark_memory_synced(&accepted.sync_id, accepted.revision, &account_hash)?;
                }
                if conflict_count > 0 {
                    let conflicts: Vec<RemoteMemoryItem> = outcome.conflicts.into_iter().map(|item| item.remote).collect();
                    let _ = self.task6.merge_remote_memories(conflicts, &account_hash)?;
                }
                sync_state.last_revision = sync_state.last_revision.max(outcome.revision);
                pushed += accepted_count;
                if accepted_count == 0 { break; }
                if pushed > 2000 { break; }
            }
            Ok::<_, String>(merged.ok_or("同步未执行")?)
        }.await;
        let mut status = self.sync_status.lock().map(|value| value.clone()).unwrap_or_default();
        status.enabled = true;
        status.logged_in = true;
        status.syncing = false;
        match &result {
            Ok(_) => {
                sync_state.last_sync_ms = now_ms();
                sync_state.last_error.clear();
                status.last_sync_ms = sync_state.last_sync_ms;
                status.revision = sync_state.last_revision;
                status.last_error.clear();
            }
            Err(error) => {
                sync_state.last_sync_ms = now_ms();
                sync_state.last_error = error.clone();
                status.last_sync_ms = sync_state.last_sync_ms;
                status.last_error = error.clone();
            }
        }
        status.pending_conflicts = self.task6.pending_conflict_count(Some(&account_hash)).unwrap_or(0);
        let _ = sync_state.save(&state_path);
        self.store_sync_status(status.clone())?;
        self.emit_sync();
        result.map(|_| status)
    }

    fn store_sync_status(&self, status: MemorySyncStatus) -> Result<(), String> {
        *self.sync_status.lock().map_err(|_| "同步状态锁不可用")? = status;
        Ok(())
    }

    pub fn kick_sync(self: &Arc<Self>) {
        let service = self.clone();
        tauri::async_runtime::spawn(async move {
            let _ = service.sync_memories_now().await;
        });
    }

    /// 任务23：用量客户端上行。沿用 auth_ipc 的 endpoint 与 Bearer 凭据模式；
    /// 离线时本机 usage_events 即队列，不丢数据；失败原因写入状态文件。
    pub async fn upload_usage_now(&self) -> Result<yanban_core::usage_upload::UsageUploadReport, String> {
        if !self.endpoint_configured() {
            return Err("用量同步暂时不可用，本机已保留离线队列".into());
        }
        let (token, _) = self.access().await.map_err(|error| error.user_message())?;
        yanban_core::usage_upload::flush(&self.data_dir, &self.data_dir.join("yanban.db"), &self.endpoint, &token, "yanban-desktop").await
    }
    pub fn usage_upload_status(&self) -> yanban_core::usage_upload::UsageUploadState {
        yanban_core::usage_upload::state(&self.data_dir, &self.data_dir.join("yanban.db"))
    }

    pub fn auth_status(&self) -> MemorySyncStatus {
        let mut status = self.sync_status.lock().map(|value| value.clone()).unwrap_or_default();
        let enabled = self.settings.get().map(|prefs| prefs.mem_cloud).unwrap_or(true);
        status.enabled = enabled;
        status.logged_in = self.is_logged_in();
        status.pending_conflicts = self.task6.pending_conflict_count(self.current_account_hash().as_deref()).unwrap_or(0);
        status
    }

    fn start_wechat_poll(self: &Arc<Self>, scene: String, poll_token: String, expires_at_ms: u64) {
        let service = self.clone();
        tauri::async_runtime::spawn(async move {
            loop {
                tokio::time::sleep(Duration::from_millis(1200)).await;
                if now_ms() > expires_at_ms + 3_000 {
                    if let Ok(mut runtime) = service.scene.lock() {
                        runtime.status = "expired".into();
                        runtime.message = "二维码已过期，请刷新后重新扫码".into();
                    }
                    let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "expired", "message": "二维码已过期，请刷新后重新扫码" }));
                    return;
                }
                match service.provider.wechat_poll(&scene, &poll_token).await {
                    Ok(WechatPoll::Pending) => {}
                    Ok(WechatPoll::Confirmed { session }) => {
                        if let Ok(mut runtime) = service.scene.lock() {
                            runtime.status = "confirmed".into();
                            runtime.message = "微信确认成功".into();
                        }
                        match service.store_session(session).await {
                            Ok(_) => {
                                service.kick_sync();
                                let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "confirmed", "message": "微信登录成功" }));
                            }
                            Err(error) => { let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "error", "message": error })); }
                        }
                        return;
                    }
                    Ok(WechatPoll::Expired) => {
                        if let Ok(mut runtime) = service.scene.lock() { runtime.status = "expired".into(); runtime.message = "二维码已过期".into(); }
                        let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "expired", "message": "二维码已过期，请刷新后重新扫码" }));
                        return;
                    }
                    Ok(WechatPoll::Used) => {
                        if let Ok(mut runtime) = service.scene.lock() { runtime.status = "used".into(); runtime.message = "二维码已被使用".into(); }
                        let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "used", "message": "二维码已被使用，请刷新后重新扫码" }));
                        return;
                    }
                    Err(error) => {
                        let message = error.user_message();
                        if let Ok(mut runtime) = service.scene.lock() { runtime.message = message.clone(); }
                        let _ = service.app.emit("yanban://auth/wechat", serde_json::json!({ "status": "error", "message": message }));
                        return;
                    }
                }
            }
        });
    }
}

#[tauri::command]
pub async fn auth_register(account: String, password: String, nickname: Option<String>, services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    validate_account(&account).map_err(|error| error.user_message())?;
    validate_password(&password).map_err(|error| error.user_message())?;
    let session = services.auth.provider.register(account.trim(), &password, nickname.as_deref().unwrap_or("研伴用户")).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    let notice = services.auth.store_session(session).await?;
    services.auth.kick_sync();
    Ok(services.auth.session_view(notice.unwrap_or_else(|| "注册成功，已自动登录".into())))
}

#[tauri::command]
pub async fn auth_login_password(account: String, password: String, services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    validate_account(&account).map_err(|error| error.user_message())?;
    let session = services.auth.provider.login_password(account.trim(), &password).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    let notice = services.auth.store_session(session).await?;
    services.auth.kick_sync();
    Ok(services.auth.session_view(notice.unwrap_or_else(|| "登录成功".into())))
}

#[tauri::command]
pub fn auth_session(services: tauri::State<'_, Services>) -> AuthSessionView {
    services.auth.session_view(String::new())
}

#[tauri::command]
pub async fn auth_logout(services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    let token = services.auth.state.lock().ok().and_then(|state| state.as_ref().map(|state| state.access_token.clone()));
    if let Some(token) = token {
        let _ = services.auth.provider.logout(&token).await;
    }
    if let Ok(mut state) = services.auth.state.lock() { *state = None; }
    let _ = std::fs::remove_file(services.auth.path(SESSION_FILE));
    let cache = services.auth.profile();
    let mut settings = services.settings_get()?;
    if !cache.local_nickname.trim().is_empty() { settings.nickname = cache.local_nickname.clone(); }
    settings.email = String::new();
    if cache.avatar_origin == "cloud" { settings.avatar_path = String::new(); settings.avatar_hash = String::new(); }
    let _ = services.auth.save_settings(settings)?;
    let mut cleared = cache;
    cleared.email_masked = String::new();
    cleared.email_verified = false;
    cleared.phone_masked = String::new();
    cleared.password_set = false;
    cleared.wechat_bound = false;
    cleared.account = String::new();
    cleared.pending_email_masked = String::new();
    cleared.avatar_origin = String::new();
    let _ = services.auth.save_profile(&cleared);
    services.auth.emit_session("已退出登录，云端数据已隐藏");
    Ok(services.auth.session_view("已退出登录，云端数据已隐藏"))
}

#[tauri::command]
pub async fn auth_login_wechat_start(services: tauri::State<'_, Services>) -> Result<WechatStartView, String> {
    let scene = services.auth.provider.wechat_scene().await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    let runtime_scene = LoginScene::new(scene.qr_scene.clone(), scene.poll_token.clone(), now_ms(), scene.expires_at_ms).map_err(|error| error.user_message())?;
    {
        let mut runtime = services.auth.scene.lock().map_err(|_| "二维码状态锁不可用")?;
        runtime.scene = Some(runtime_scene);
        runtime.status = "pending".into();
        runtime.message = scene.qr_error.clone().unwrap_or_default();
    }
    services.auth.start_wechat_poll(scene.qr_scene.clone(), scene.poll_token.clone(), scene.expires_at_ms);
    Ok(WechatStartView {
        qr_scene: scene.qr_scene,
        expires: scene.expires_at_ms,
        expires_at_ms: scene.expires_at_ms,
        qr_image: scene.qr_image,
        message: scene.qr_error.unwrap_or_else(|| "请使用微信扫描小程序码并在小程序内确认登录".into()),
    })
}

#[tauri::command]
pub fn auth_login_wechat_status(services: tauri::State<'_, Services>) -> serde_json::Value {
    let runtime = services.auth.scene.lock().map(|value| value.clone()).unwrap_or_default();
    serde_json::json!({
        "status": runtime.status,
        "message": runtime.message,
        "expires_at_ms": runtime.scene.as_ref().map(|scene| scene.expires_at_ms).unwrap_or(0)
    })
}

#[tauri::command]
pub fn profile_avatar_data(services: tauri::State<'_, Services>) -> Option<String> {
    services.auth.avatar_data_url()
}

#[tauri::command]
pub async fn profile_set_avatar(path: String, services: tauri::State<'_, Services>) -> Result<AvatarResult, String> {
    let meta = std::fs::metadata(&path).map_err(|_| "无法读取所选图片")?;
    if meta.len() > MAX_AVATAR_BYTES { return Err("头像图片超过 10MB，请选择更小的图片".into()); }
    let bytes = std::fs::read(&path).map_err(|_| "无法读取所选图片")?;
    let extension = Path::new(&path).extension().and_then(|value| value.to_str()).unwrap_or("").to_string();
    let mut result = services.auth.save_avatar_bytes(&extension, &bytes)?;
    if services.auth.is_logged_in() {
        match services.auth.push_avatar(&result).await {
            Ok(true) => { result.cloud_synced = true; result.message = "头像已保存并同步到云端".into(); }
            Ok(false) => {}
            Err(error) => result.message = error,
        }
    } else {
        result.message = "头像已保存在本机；登录后自动同步".into();
    }
    let _ = services.app.emit("yanban://profile/changed", ());
    Ok(result)
}

#[tauri::command]
pub async fn profile_set_avatar_bytes(filename: String, bytes: Vec<u8>, services: tauri::State<'_, Services>) -> Result<AvatarResult, String> {
    if bytes.len() as u64 > MAX_AVATAR_BYTES { return Err("头像图片超过 10MB，请选择更小的图片".into()); }
    let extension = Path::new(&filename).extension().and_then(|value| value.to_str()).unwrap_or("").to_string();
    let mut result = services.auth.save_avatar_bytes(&extension, &bytes)?;
    if services.auth.is_logged_in() {
        match services.auth.push_avatar(&result).await {
            Ok(true) => { result.cloud_synced = true; result.message = "头像已保存并同步到云端".into(); }
            Ok(false) => {}
            Err(error) => result.message = error,
        }
    } else {
        result.message = "头像已保存在本机；登录后自动同步".into();
    }
    let _ = services.app.emit("yanban://profile/changed", ());
    Ok(result)
}

#[tauri::command]
pub async fn profile_set_nickname(nickname: String, services: tauri::State<'_, Services>) -> Result<ProfileMutation, String> {
    let nickname = nickname.trim();
    if nickname.is_empty() || nickname.chars().count() > 60 || nickname.chars().any(char::is_control) {
        return Err("昵称须为 1–60 个可见字符".into());
    }
    let mut settings = services.settings_get()?;
    settings.nickname = nickname.to_string();
    let saved = services.auth.save_settings(settings)?;
    let mut cache = services.auth.profile();
    cache.local_nickname = nickname.to_string();
    cache.nickname_updated_ms = now_ms();
    let _ = services.auth.save_profile(&cache);
    let mut cloud_synced = false;
    let mut message = "昵称已在本机生效".to_string();
    if services.auth.is_logged_in() {
        match services.auth.access().await {
            Ok((token, _)) => match services.auth.provider.profile_update(&token, ProfilePatch { nickname: Some(nickname.into()), avatar_ref: None, avatar_hash: None }).await {
                Ok(user) => {
                    if let Ok(mut state) = services.auth.state.lock() { if let Some(state) = state.as_mut() { state.user = user.clone(); } }
                    cache.nickname_updated_ms = user.updated_at_ms.max(now_ms());
                    let _ = services.auth.save_profile(&cache);
                    cloud_synced = true;
                    message = "昵称已保存并同步到云端".into();
                }
                Err(error) => message = format!("昵称已在本机生效，云端同步失败：{}", error.user_message()),
            },
            Err(error) => message = format!("昵称已在本机生效，云端同步失败：{}", error.user_message()),
        }
    }
    let _ = services.app.emit("yanban://profile/changed", ());
    Ok(ProfileMutation { settings: saved, cloud_synced, message })
}

#[tauri::command]
pub async fn profile_email_change(email: String, services: tauri::State<'_, Services>) -> Result<EmailChangeView, String> {
    validate_email(&email).map_err(|error| error.user_message())?;
    if !services.auth.is_logged_in() {
        return Err("请先登录后再修改邮箱".into());
    }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let result: EmailRequestResult = services.auth.provider.email_request(&token, email.trim()).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    let mut cache = services.auth.profile();
    cache.pending_email_masked = result.masked_email.clone();
    let _ = services.auth.save_profile(&cache);
    Ok(EmailChangeView { masked_email: result.masked_email, message: result.message, pending: true })
}

#[tauri::command]
pub async fn profile_email_code_request(email: String, services: tauri::State<'_, Services>) -> Result<EmailChangeView, String> {
    validate_email(&email).map_err(|error| error.user_message())?;
    if !services.auth.is_logged_in() {
        return Err("请先登录后再绑定邮箱".into());
    }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let result = services.auth.provider.email_code_request(&token, email.trim()).await
        .map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    Ok(EmailChangeView { masked_email: result.masked_email, message: result.message, pending: true })
}

#[tauri::command]
pub async fn profile_email_code_verify(code: String, services: tauri::State<'_, Services>) -> Result<EmailChangeView, String> {
    if !services.auth.is_logged_in() {
        return Err("请先登录后再绑定邮箱".into());
    }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let result = services.auth.provider.email_code_verify(&token, code.trim()).await
        .map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    Ok(EmailChangeView { masked_email: result.email_masked, message: "邮箱绑定成功".into(), pending: false })
}

#[tauri::command]
pub async fn profile_phone_change(phone: String, password: String, services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    let phone = phone.trim();
    if phone.len() < 6 || phone.len() > 24 || phone.chars().any(char::is_control) { return Err("手机号格式不正确".into()); }
    if !services.auth.is_logged_in() { return Err("请先登录后再更换手机号".into()); }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let user = services.auth.provider.phone_change(&token, phone, &password).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    let mut cache = services.auth.profile();
    cache.phone_masked = user.phone_masked.clone();
    cache.account = user.account.clone();
    let _ = services.auth.save_profile(&cache);
    if let Ok(mut state) = services.auth.state.lock() { if let Some(state) = state.as_mut() { state.user = user; } }
    services.auth.emit_session("手机号已更新");
    Ok(services.auth.session_view("手机号已更新"))
}

#[tauri::command]
pub async fn profile_wechat_unbind(account: String, password: String, services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    if !services.auth.is_logged_in() { return Err("请先登录后再解绑微信".into()); }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let user = services.auth.provider.wechat_unbind(&token, account.trim(), &password).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    if let Ok(mut state) = services.auth.state.lock() { if let Some(state) = state.as_mut() { state.user = user.clone(); } }
    let mut cache = services.auth.profile();
    cache.wechat_bound = false;
    let _ = services.auth.save_profile(&cache);
    services.auth.emit_session("微信已解绑");
    Ok(services.auth.session_view("微信已解绑"))
}

#[tauri::command]
pub async fn auth_account_bind_password(account: String, password: String, services: tauri::State<'_, Services>) -> Result<AuthSessionView, String> {
    validate_account(&account).map_err(|error| error.user_message())?;
    validate_password(&password).map_err(|error| error.user_message())?;
    if !services.auth.is_logged_in() { return Err("请先登录后再设置账号密码".into()); }
    let (token, _) = services.auth.access().await.map_err(|error| error.user_message())?;
    let user = services.auth.provider.account_bind_password(&token, account.trim(), &password).await.map_err(|error| { services.auth.remember_error(&error); error.user_message() })?;
    if let Ok(mut state) = services.auth.state.lock() { if let Some(state) = state.as_mut() { state.user = user.clone(); } }
    let mut cache = services.auth.profile();
    cache.password_set = true;
    cache.account = user.account.clone();
    let _ = services.auth.save_profile(&cache);
    services.auth.emit_session("账号密码已设置");
    Ok(services.auth.session_view("账号密码已设置，可放心解绑微信"))
}

#[tauri::command]
pub fn memory_sync_status(services: tauri::State<'_, Services>) -> MemorySyncStatus {
    services.auth.auth_status()
}

#[tauri::command]
pub async fn memory_sync_now(services: tauri::State<'_, Services>) -> Result<MemorySyncStatus, String> {
    services.auth.sync_memories_now().await
}

#[tauri::command]
pub fn memory_conflict_resolve(id: i64, services: tauri::State<'_, Services>) -> Result<MemorySyncStatus, String> {
    services.task6.resolve_memory_conflict(id)?;
    let service = services.auth.clone();
    service.kick_sync();
    Ok(service.auth_status())
}

#[tauri::command]
pub fn memory_sync_kick(services: tauri::State<'_, Services>) {
    services.auth.kick_sync();
}

#[tauri::command]
pub fn onboarding_get(services: tauri::State<'_, Services>) -> OnboardingState {
    let _guard = services.auth.onboarding_lock.lock().ok();
    services.auth.onboarding()
}

#[tauri::command]
pub fn onboarding_mark(stage: String, services: tauri::State<'_, Services>) -> Result<OnboardingState, String> {
    let _guard = services.auth.onboarding_lock.lock().map_err(|_| "引导状态锁不可用")?;
    let mut state = services.auth.onboarding();
    match stage.as_str() {
        "login" => { state.login_done = true; state.skipped.retain(|item| item != "login"); }
        "assistant" => { state.assistant_done = true; state.skipped.retain(|item| item != "assistant"); }
        "model" => { state.model_done = true; state.skipped.retain(|item| item != "model"); }
        other => return Err(format!("未知引导阶段：{other}")),
    }
    write_json(&services.auth.path(ONBOARDING_FILE), &state)?;
    Ok(state)
}

/// 跳过某个引导阶段：记录到 skipped[] 并视为完成，重启后不再重复弹出。
#[tauri::command]
pub fn onboarding_skip(stage: String, services: tauri::State<'_, Services>) -> Result<OnboardingState, String> {
    let _guard = services.auth.onboarding_lock.lock().map_err(|_| "引导状态锁不可用")?;
    let mut state = services.auth.onboarding();
    match stage.as_str() {
        "login" => state.login_done = true,
        "assistant" => state.assistant_done = true,
        "model" => state.model_done = true,
        other => return Err(format!("未知引导阶段：{other}")),
    }
    if !state.skipped.iter().any(|item| item == &stage) {
        state.skipped.push(stage);
    }
    write_json(&services.auth.path(ONBOARDING_FILE), &state)?;
    Ok(state)
}

/// 设置里「重新运行新手引导」：清空全部阶段与跳过记录。
#[tauri::command]
pub fn onboarding_restart(services: tauri::State<'_, Services>) -> Result<OnboardingState, String> {
    let _guard = services.auth.onboarding_lock.lock().map_err(|_| "引导状态锁不可用")?;
    let state = OnboardingState::default();
    write_json(&services.auth.path(ONBOARDING_FILE), &state)?;
    Ok(state)
}

#[tauri::command]
pub async fn usage_upload_now(services: tauri::State<'_, Services>) -> Result<yanban_core::usage_upload::UsageUploadReport, String> {
    services.auth.upload_usage_now().await
}

#[tauri::command]
pub fn usage_upload_status(services: tauri::State<'_, Services>) -> yanban_core::usage_upload::UsageUploadState {
    services.auth.usage_upload_status()
}

impl Services {
    fn settings_get(&self) -> Result<Settings, String> { self.executor.models.settings.get() }
}

/// Used by memory commands elsewhere to trigger background sync.
pub fn kick_sync_for(services: &Services) {
    services.auth.kick_sync();
}

/// Used by task-time context builder to keep cloud rows of other accounts hidden.
pub fn memory_visibility(services: &Services) -> (bool, Option<String>) {
    services.auth.visibility()
}
