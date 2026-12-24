//! Versioned, non-secret preferences shared by both platform shells.
use serde::{Deserialize, Serialize};
use std::{collections::BTreeMap, fs, path::PathBuf, sync::Mutex};

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct ChannelPreference {
    pub enabled: bool,
    pub executable: String,
    pub endpoint: String,
    pub key_env: String,
}
fn default_protocol() -> String { "openai_chat".into() }
fn default_route_errors() -> String { "retry".into() }
fn default_context_window() -> String { "128K".into() }
fn default_max_output() -> String { "8K".into() }
fn default_multiplier() -> f64 { 1.0 }
fn default_billing_mode() -> String { "auto".into() }
fn default_balance_method() -> String { "GET".into() }
/// A user-defined provider with the full Magpie-style field set. Only an
/// endpoint and an environment-variable *name* are stored; the secret itself
/// never enters the config (it is read from the environment / credential vault).
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(default, deny_unknown_fields)]
pub struct CustomProvider {
    pub id: String,
    pub name: String,
    /// Channel kind kept for compatibility: custom providers execute as "chat".
    pub kind: String,
    /// Wire protocol: openai_chat / openai_responses / anthropic / gemini / system_one.
    #[serde(default = "default_protocol")]
    pub protocol: String,
    pub endpoint: String,
    pub key_env: String,
    /// Optional human-readable key name (never a secret).
    #[serde(default)]
    pub key_name: String,
    /// Icon key from the built-in palette, or "file:<name>" for an uploaded/fetched icon.
    pub icon: String,
    /// Trial model used by protocol detection and quick probes.
    #[serde(default)]
    pub trial_model: String,
    /// Manually maintained model IDs in addition to the fetched catalogue.
    #[serde(default)]
    pub models: Vec<String>,
    /// Route error handling: retry / fail.
    #[serde(default = "default_route_errors")]
    pub route_errors: String,
    #[serde(default = "default_true")]
    pub streaming: bool,
    /// Context window default, e.g. 128K; per-model overrides live in context_windows.
    #[serde(default = "default_context_window")]
    pub context_window: String,
    /// Per-model context overrides, one `model=128K` per line.
    #[serde(default)]
    pub context_windows: String,
    #[serde(default = "default_max_output")]
    pub max_output: String,
    #[serde(default = "default_multiplier")]
    pub price_multiplier: f64,
    #[serde(default = "default_multiplier")]
    pub recharge_discount: f64,
    #[serde(default)]
    pub free_for_me: bool,
    #[serde(default = "default_billing_mode")]
    pub billing_mode: String,
    /// Time-period multipliers, one `HH:mm-HH:mm=0.8` per line.
    #[serde(default)]
    pub time_multiplier: String,
    #[serde(default)]
    pub balance_url: String,
    #[serde(default = "default_balance_method")]
    pub balance_method: String,
    /// Extra endpoint overrides, one `name=path` per line.
    #[serde(default)]
    pub extra_endpoints: String,
}
impl Default for CustomProvider {
    fn default() -> Self {
        Self {
            id: String::new(), name: String::new(), kind: "chat".into(),
            protocol: default_protocol(), endpoint: String::new(), key_env: String::new(),
            key_name: String::new(), icon: String::new(), trial_model: String::new(),
            models: Vec::new(), route_errors: default_route_errors(), streaming: true,
            context_window: default_context_window(), context_windows: String::new(),
            max_output: default_max_output(), price_multiplier: 1.0, recharge_discount: 1.0,
            free_for_me: false, billing_mode: default_billing_mode(), time_multiplier: String::new(),
            balance_url: String::new(), balance_method: default_balance_method(), extra_endpoints: String::new(),
        }
    }
}
pub const CUSTOM_PROTOCOLS: [&str; 5] = ["openai_chat", "openai_responses", "anthropic", "gemini", "system_one"];
/// A pinned "favorite" model in the provider picker. Stores only the channel id
/// and model id (never a secret). Favorites are advisory shortcuts: the picker
/// still validates the model against the live catalogue before use.
#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct FavoriteModel {
    pub channel_id: String,
    pub model: String,
}
fn default_speed() -> String { "standard".into() }
fn default_permission_mode() -> String { "full_access".into() }
fn default_language() -> String { "zh-CN".into() }
fn default_accent() -> String { "dai".into() }
fn default_font_scale() -> u8 { 2 }
fn default_link_open() -> String { "smart".into() }
fn default_file_open() -> String { "one_type".into() }
fn default_lock_run() -> String { "off".into() }
fn default_true() -> bool { true }
fn default_proxy_mode() -> String { "direct".into() }
fn default_sound() -> String { "crisp".into() }
fn default_nickname() -> String { String::new() }
fn default_pers_call() -> String { String::new() }
fn default_pers_name() -> String { "研伴".into() }
fn default_pers_style() -> String { "default".into() }
fn default_local_model_tier() -> String { "2b".into() }
fn default_agent_control_mode() -> String { "plan_only".into() }
fn default_control_stream_fps() -> u32 { 8 }
fn default_control_stream_max_edge() -> u32 { 1280 }
fn default_voice_mode() -> String { "hands".into() }
fn default_voice_id() -> String { "life_jiejie".into() }
fn default_voice_rate() -> f64 { 1.0 }
fn default_flow_queue() -> String { "queue".into() }
fn default_flow_display() -> String { "concise".into() }
fn default_remote_plugin_version() -> String { crate::REMOTE_PLUGIN_COMPONENT_VERSION.into() }
fn default_close_behavior() -> String { "ask".into() }
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(default, deny_unknown_fields)]
pub struct Settings {
    pub schema_version: u32,
    pub revision: u64,
    pub appearance: String,
    pub text_size: String,
    pub send_shortcut: String,
    pub show_quick_actions: bool,
    /// Simplified UI mode: the composer/provider picker hide advanced controls
    /// (reasoning-effort selector, quick actions) and run with sensible defaults.
    pub simple_mode: bool,
    /// User-pinned provider models, shown first in the model picker.
    pub favorite_models: Vec<FavoriteModel>,
    /// 置顶专家 id（专家页置顶优先、其后最近使用排序）。
    #[serde(default)]
    pub pinned_experts: Vec<String>,
    pub timeout_seconds: u64,
    pub default_channel: String,
    pub default_model: String,
    pub default_effort: Option<String>,
    /// "standard" or "fast"; fast is only accepted when the selected model's
    /// catalogue entry explicitly supports it.
    #[serde(default = "default_speed")]
    pub default_speed: String,
    /// Permission mode key: supervised / accept_edits / auto / full_access.
    /// Prototype default is full access (用户确认后可按需调整).
    #[serde(default = "default_permission_mode")]
    pub permission_mode: String,
    #[serde(default = "default_language")]
    pub language: String,
    #[serde(default = "default_accent")]
    pub accent: String,
    #[serde(default = "default_font_scale")]
    pub font_scale: u8,
    #[serde(default = "default_link_open")]
    pub link_open: String,
    #[serde(default = "default_file_open")]
    pub file_open: String,
    #[serde(default = "default_lock_run")]
    pub lock_run: String,
    #[serde(default = "default_true")]
    pub prevent_sleep: bool,
    #[serde(default)]
    pub auto_start: bool,
    #[serde(default = "default_proxy_mode")]
    pub proxy_mode: String,
    #[serde(default)]
    pub proxy_url: String,
    #[serde(default)]
    pub auto_install_skills: bool,
    #[serde(default = "default_true")]
    pub skill_auto_update: bool,
    #[serde(default = "default_true")]
    pub kit_auto_update: bool,
    #[serde(default = "default_true")]
    pub recommend_experts: bool,
    #[serde(default = "default_sound")]
    pub notification_sound: String,
    #[serde(default = "default_true")]
    pub timed_task_notify: bool,
    #[serde(default = "default_nickname")]
    pub nickname: String,
    #[serde(default)]
    pub email: String,
    /// Local avatar file relative to the app data directory plus its SHA-256.
    #[serde(default)]
    pub avatar_path: String,
    #[serde(default)]
    pub avatar_hash: String,
    #[serde(default = "default_pers_call")]
    pub pers_call: String,
    #[serde(default = "default_pers_name")]
    pub pers_name: String,
    #[serde(default = "default_pers_style")]
    pub pers_style: String,
    #[serde(default = "default_true")]
    pub pers_home_recommend: bool,
    #[serde(default = "default_true")]
    pub pers_follow_recommend: bool,
    /// B22 local prediction model tier: `2b` (default) or `0.8b`.
    #[serde(default = "default_local_model_tier")]
    pub pers_local_model_tier: String,
    #[serde(default)]
    pub pers_instruction: String,
    #[serde(default)]
    pub pers_persona: String,
    #[serde(default)]
    pub long_term_memory: String,
    #[serde(default = "default_true")]
    pub mem_cloud: bool,
    #[serde(default = "default_true")]
    pub mem_local: bool,
    #[serde(default = "default_true")]
    pub agent_team: bool,
    #[serde(default = "default_true")]
    pub agent_economy: bool,
    #[serde(default = "default_true")]
    pub agent_search: bool,
    #[serde(default)]
    pub agent_control: bool,
    /// Explicit system-authorization acknowledgement for computer control.
    #[serde(default)]
    pub agent_control_authorized: bool,
    /// Computer-control mode: plan_only / background / full / explain.
    #[serde(default = "default_agent_control_mode")]
    pub agent_control_mode: String,
    /// Streaming capture target frames per second (5-10 recommended, 1-15 allowed).
    #[serde(default = "default_control_stream_fps")]
    pub agent_control_stream_fps: u32,
    /// Streaming capture long-edge cap in pixels (640-1920).
    #[serde(default = "default_control_stream_max_edge")]
    pub agent_control_stream_max_edge: u32,
    #[serde(default)]
    pub agent_blocked_apps: Vec<String>,
    /// B40 speaking mode: hands (hands-free) or ptt (push-to-talk).
    #[serde(default = "default_voice_mode")]
    pub voice_mode: String,
    /// B41 preset voice id. Default is the owner-selected 生活静姐.
    #[serde(default = "default_voice_id")]
    pub voice_voice_id: String,
    /// B41 speech rate: 0.75 / 1 / 1.25 / 1.5.
    #[serde(default = "default_voice_rate")]
    pub voice_rate: f64,
    #[serde(default = "default_true")]
    pub flow_welcome: bool,
    #[serde(default)]
    pub flow_file_diff: bool,
    #[serde(default = "default_flow_queue")]
    pub flow_queue: String,
    #[serde(default = "default_flow_display")]
    pub flow_display: String,
    /// Built-in browser and external-extension capability switch.
    #[serde(default = "default_true")]
    pub browser_plugin: bool,
    /// Restore the last browser tabs after restart (default on).
    #[serde(default = "default_true")]
    pub browser_restore_tabs: bool,
    /// Whether new mobile-device pairings are allowed.
    #[serde(default = "default_true")]
    pub device_remote: bool,
    /// Remote-control Beta plugin switch, persisted across restarts.
    #[serde(default = "default_true")]
    pub remote_plugin: bool,
    #[serde(default = "default_remote_plugin_version")]
    pub remote_plugin_version: String,
    /// 关闭按钮行为：ask（每次询问）/ tray（最小化到托盘）/ quit（直接关闭）。
    #[serde(default = "default_close_behavior")]
    pub close_behavior: String,
    /// 已勾选「不再提示」的 What's New 版本号；为空表示从未勾选。
    #[serde(default)]
    pub whats_new_dismissed: String,
    /// 产物内容文件的工作文件夹根目录；为空时使用 Documents/Yanban/Workspace。
    #[serde(default)]
    pub artifacts_root: String,
    pub channels: BTreeMap<String, ChannelPreference>,
    pub custom_channels: Vec<CustomProvider>,
}
impl Default for Settings {
    fn default() -> Self {         Self { schema_version:1,revision:0,appearance:"light".into(),text_size:"normal".into(),send_shortcut:"enter".into(),show_quick_actions:true,simple_mode:false,favorite_models:Vec::new(),pinned_experts:Vec::new(),timeout_seconds:120,default_channel:"xingchi".into(),default_model:crate::DEFAULT_MODEL.into(),default_effort:Some(crate::DEFAULT_EFFORT.into()),default_speed:"standard".into(),permission_mode:"full_access".into(),language:"zh-CN".into(),accent:"dai".into(),font_scale:2,link_open:"smart".into(),file_open:"one_type".into(),lock_run:"off".into(),prevent_sleep:true,auto_start:false,proxy_mode:"direct".into(),proxy_url:String::new(),auto_install_skills:false,skill_auto_update:true,kit_auto_update:true,recommend_experts:true,notification_sound:"crisp".into(),timed_task_notify:true,nickname:String::new(),email:String::new(),avatar_path:String::new(),avatar_hash:String::new(),pers_call:String::new(),pers_name:"研伴".into(),pers_style:"default".into(),pers_home_recommend:true,pers_follow_recommend:true,pers_local_model_tier:"2b".into(),pers_instruction:String::new(),pers_persona:String::new(),long_term_memory:String::new(),mem_cloud:true,mem_local:true,agent_team:true,agent_economy:true,agent_search:true,agent_control:false,agent_control_authorized:false,agent_control_mode:"plan_only".into(),agent_control_stream_fps:8,agent_control_stream_max_edge:1280,agent_blocked_apps:Vec::new(),voice_mode:"hands".into(),voice_voice_id:"life_jiejie".into(),voice_rate:1.0,flow_welcome:true,flow_file_diff:false,flow_queue:"queue".into(),flow_display:"concise".into(),browser_plugin:true,browser_restore_tabs:true,device_remote:true,remote_plugin:true,remote_plugin_version:crate::REMOTE_PLUGIN_COMPONENT_VERSION.into(),close_behavior:"ask".into(),whats_new_dismissed:String::new(),artifacts_root:String::new(),channels:BTreeMap::new(),custom_channels:Vec::new() } }
}
impl Settings {
    pub fn validate(&self) -> Result<(),String> {
        if self.schema_version!=1 { return Err("不支持的设置版本，保留原数据".into()); }
        if !["light","dark","system"].contains(&self.appearance.as_str()) || !["normal","large"].contains(&self.text_size.as_str()) || !["enter","ctrl_enter"].contains(&self.send_shortcut.as_str()) {return Err("设置选项无效".into());}
        if !["standard","fast"].contains(&self.default_speed.as_str()) {return Err("速度选项无效".into());}
        crate::permission::PermissionMode::from_key(&self.permission_mode)?;
        if !["zh-CN","en"].contains(&self.language.as_str()) {return Err("语言选项无效".into());}
        if !["dai","lake","pine","crimson","amber","violet"].contains(&self.accent.as_str()) {return Err("强调色选项无效".into());}
        if !(1..=6).contains(&self.font_scale) {return Err("字体大小须在 1–6 档之间".into());}
        if !["smart","browser","in_app","inapp","ask"].contains(&self.link_open.as_str()) {return Err("链接打开方式无效".into());}
        if !["one_type","one","all","none"].contains(&self.file_open.as_str()) {return Err("文件打开方式无效".into());}
        if !["off","allow"].contains(&self.lock_run.as_str()) {return Err("锁屏运行选项无效".into());}
        if !["direct","system","manual"].contains(&self.proxy_mode.as_str()) {return Err("网络代理选项无效".into());}
        if self.proxy_mode=="manual" { validate_proxy_url(&self.proxy_url)?; }
        if self.proxy_url.len()>2048 {return Err("代理地址过长".into());}
        if !["off","crisp","soft","bell"].contains(&self.notification_sound.as_str()) {return Err("通知提示音选项无效".into());}
        if !crate::personal::STYLE_VALUES.contains(&self.pers_style.as_str()) {return Err("回复风格选项无效".into());}
        if !["2b","0.8b"].contains(&self.pers_local_model_tier.as_str()) {return Err("本地预测模型档位无效".into());}
        if !["queue","immediate"].contains(&self.flow_queue.as_str()) {return Err("队列发送方式无效".into());}
        if !["concise","detailed"].contains(&self.flow_display.as_str()) {return Err("对话过程展示方式无效".into());}
        if self.remote_plugin_version.trim().is_empty() || self.remote_plugin_version.chars().count()>40 || self.remote_plugin_version.chars().any(char::is_control) {return Err("远程控制插件版本无效".into());}
        if !["ask","tray","quit"].contains(&self.close_behavior.as_str()) { return Err("关闭按钮行为选项无效".into()); }
        if !self.whats_new_dismissed.is_empty() && semver::Version::parse(&self.whats_new_dismissed).is_err() { return Err("不再提示的版本号无效".into()); }
        if self.artifacts_root.len()>2048 || self.artifacts_root.chars().any(|c|c.is_control()) { return Err("产物位置无效".into()); }
        if !self.artifacts_root.trim().is_empty() {
            let path=std::path::Path::new(self.artifacts_root.trim());
            if !path.is_absolute() { return Err("产物位置请填写绝对路径".into()); }
        }
        for text in [&self.nickname,&self.email,&self.pers_call,&self.pers_name] {
            if text.chars().count()>120 || text.chars().any(char::is_control) {return Err("个人资料字段无效".into());}
        }
        if self.avatar_path.len()>512 || self.avatar_path.contains("..") || (self.avatar_path.contains(['/', '\\']) && !self.avatar_path.replace('\\', "/").starts_with("avatars/")) {
            return Err("头像路径无效".into());
        }
        if !self.avatar_hash.is_empty() && (self.avatar_hash.len()!=64 || !self.avatar_hash.chars().all(|c| c.is_ascii_hexdigit() || c.is_ascii_uppercase())) {
            return Err("头像哈希无效".into());
        }
        crate::personal::validate_personal_texts(self)?;
        if !["plan_only","background","full","explain"].contains(&self.agent_control_mode.as_str()) {return Err("电脑操控模式无效".into());}
        if !(1..=15).contains(&self.agent_control_stream_fps) {return Err("电脑操控流式帧率需在 1-15 之间".into());}
        if !(640..=1920).contains(&self.agent_control_stream_max_edge) {return Err("电脑操控流式分辨率长边需在 640-1920 之间".into());}
        if !["hands","ptt"].contains(&self.voice_mode.as_str()) {return Err("语音说话方式无效".into());}
        if self.voice_voice_id.trim().is_empty() || self.voice_voice_id.chars().count()>80 || self.voice_voice_id.chars().any(char::is_control) {return Err("语音音色标识无效".into());}
        if ![0.75,1.0,1.25,1.5].contains(&self.voice_rate) {return Err("语音语速仅支持 0.75/1/1.25/1.5".into());}
        if self.agent_blocked_apps.len()>64 {return Err("禁止应用最多 64 个".into());}
        let mut app_seen=std::collections::BTreeSet::new();
        for app in &self.agent_blocked_apps {
            let app=app.trim();
            if app.is_empty() || app.chars().count()>80 || app.chars().any(char::is_control) {return Err("禁止应用名称无效".into());}
            if !app_seen.insert(app.to_lowercase()) {return Err("禁止应用重复".into());}
        }
        if !(10..=300).contains(&self.timeout_seconds) {return Err("任务超时须在10–300秒之间".into());}
        if self.channels.len()>64 {return Err("通道数量超过上限".into());}
        for (id,c) in &self.channels {
            if id.len()>128 || c.executable.len()>2048 || c.executable.chars().any(char::is_control) {return Err("通道路径无效".into());}
            if !c.endpoint.is_empty(){crate::usage::safe_url(&c.endpoint).map_err(|_|"模型地址无效；禁止内联凭据/查询密钥")?;}
            if !c.key_env.is_empty() && (c.key_env.len()>128 || !c.key_env.chars().all(|x|x.is_ascii_alphanumeric()||x=='_') || c.key_env.starts_with(|x:char|x.is_ascii_digit())) {return Err("只填写凭据环境变量名，不能填写密钥".into());}
        }
        if self.custom_channels.len()>32 {return Err("自定义提供方数量超过上限".into());}
        if self.favorite_models.len()>32 {return Err("模型收藏数量超过上限".into());}
        let mut fav_seen=std::collections::BTreeSet::new();
        for f in &self.favorite_models {
            if f.channel_id.trim().is_empty() || f.channel_id.len()>80 || f.channel_id.chars().any(char::is_control) {return Err("收藏模型的通道标识无效".into());}
            if f.model.trim().is_empty() || f.model.len()>200 || f.model.chars().any(char::is_control) {return Err("收藏模型标识无效".into());}
            if !fav_seen.insert((f.channel_id.clone(), f.model.clone())) {return Err("收藏模型重复".into());}
        }
        let mut seen=std::collections::BTreeSet::new();
        for cp in &self.custom_channels {
            if cp.id.is_empty() || cp.id.len()>64 || !cp.id.chars().all(|x|x.is_ascii_alphanumeric()||x=='-'||x=='_'||x==':') || cp.id.starts_with(|x:char|x.is_ascii_digit()) {return Err("自定义提供方标识无效（仅字母数字-_：，且不以数字开头）".into());}
            if cp.id=="xingchi"||cp.id=="magpie"||cp.id.starts_with("magpie:") {return Err("自定义提供方标识与内置通道冲突".into());}
            if !seen.insert(cp.id.clone()) {return Err("自定义提供方标识重复".into());}
            if cp.name.trim().is_empty() || cp.name.len()>80 || cp.name.chars().any(char::is_control) {return Err("自定义提供方名称无效".into());}
            if cp.kind!="chat" {return Err("自定义提供方目前仅支持 chat 类型".into());}
            if !CUSTOM_PROTOCOLS.contains(&cp.protocol.as_str()) {return Err("自定义提供方协议无效".into());}
            if cp.icon.len()>800*1024 || cp.icon.chars().any(char::is_control) {return Err("自定义提供方图标无效或超过 800KiB".into());}
            if cp.endpoint.is_empty(){return Err("自定义提供方需填写 API 地址".into());}
            crate::usage::safe_url(&cp.endpoint).map_err(|_|"模型地址无效；禁止内联凭据/查询密钥")?;
            if !cp.key_env.is_empty() && (cp.key_env.len()>128 || !cp.key_env.chars().all(|x|x.is_ascii_alphanumeric()||x=='_') || cp.key_env.starts_with(|x:char|x.is_ascii_digit())) {return Err("只填写凭据环境变量名，不能填写密钥".into());}
            if cp.key_name.chars().count()>80 || cp.key_name.chars().any(char::is_control) {return Err("密钥名称无效".into());}
            if cp.trial_model.len()>256 || cp.trial_model.chars().any(char::is_control) {return Err("试用模型ID无效".into());}
            if cp.models.len()>128 {return Err("自定义提供方模型最多 128 个".into());}
            let mut model_seen=std::collections::BTreeSet::new();
            for model in &cp.models {
                let model=model.trim();
                if model.is_empty() || model.len()>256 || model.chars().any(char::is_control) {return Err("自定义提供方模型ID无效".into());}
                if !model_seen.insert(model.to_string()) {return Err("自定义提供方模型ID重复".into());}
            }
            if !["retry","fail"].contains(&cp.route_errors.as_str()) {return Err("路由错误处理选项无效".into());}
            if !["auto","package","paygo"].contains(&cp.billing_mode.as_str()) {return Err("计费方式无效".into());}
            if !["GET","POST"].contains(&cp.balance_method.as_str()) {return Err("余额查询方式须为 GET 或 POST".into());}
            if !cp.balance_url.is_empty(){crate::usage::safe_url(&cp.balance_url).map_err(|_|"余额查询地址无效；禁止内联凭据/查询密钥")?;}
            for text in [&cp.context_window,&cp.max_output,&cp.context_windows,&cp.time_multiplier,&cp.extra_endpoints] {
                if text.len()>16*1024 || text.chars().any(|c|c.is_control()&&c!='\n'&&c!='\r'&&c!='\t') {return Err("高级配置文本无效或超过 16KiB".into());}
            }
            if !cp.price_multiplier.is_finite() || !(0.0..=1000.0).contains(&cp.price_multiplier) {return Err("价格倍率须在 0–1000 之间".into());}
            if !cp.recharge_discount.is_finite() || !(0.0..=100.0).contains(&cp.recharge_discount) {return Err("充值折扣须在 0–100 之间".into());}
        }
        Ok(())
    }
    pub fn portable(&self)->Self {let mut p=self.clone();for c in p.channels.values_mut(){c.executable.clear();c.key_env.clear();c.endpoint.clear();}for cp in p.custom_channels.iter_mut(){cp.endpoint.clear();cp.key_env.clear();cp.balance_url.clear();}p}
}
/// B07 manual proxy validation. Accepts explicit http/https/socks5 endpoints and
/// rejects inline credentials so secrets never land in preferences.json.
pub fn validate_proxy_url(value:&str)->Result<(),String>{
    let text=value.trim();
    if text.is_empty(){return Err("手动代理模式下请填写代理地址".into());}
    if text.len()>2048{return Err("代理地址过长".into());}
    let url=reqwest::Url::parse(text).map_err(|_|"代理地址格式无效，请填写如 http://127.0.0.1:7890")?;
    let scheme=url.scheme().to_ascii_lowercase();
    if !["http","https","socks5","socks5h"].contains(&scheme.as_str()){return Err("代理地址仅支持 http/https/socks5".into());}
    if url.host_str().is_none(){return Err("代理地址缺少主机名".into());}
    if url.port().is_none(){return Err("代理地址需包含端口，如 http://127.0.0.1:7890".into());}
    if url.query().is_some()||url.fragment().is_some(){return Err("代理地址不能包含查询或片段".into());}
    if !url.username().is_empty()||url.password().is_some(){return Err("代理地址不能内联账号密码".to_string());}
    Ok(())
}
pub struct Store { value:Mutex<Settings>, directory:PathBuf }
impl Store {
    pub fn open(directory:PathBuf)->Result<Self,String>{
        fs::create_dir_all(&directory).map_err(|_|"无法创建设置目录")?;
        let path=directory.join("settings-v1.json");
        let recover=directory.join("settings-backup.json");
        let value=if path.exists()||recover.exists(){let b=fs::read(if path.exists(){path}else{recover}).map_err(|_|"无法读取设置")?;if b.len()>8*1024*1024{return Err("设置文件超过上限".into());}let mut v:Settings=serde_json::from_slice(&b).map_err(|_|"设置文件损坏，保留原数据")?;if v.default_channel=="xingchi"&&v.default_model=="gpt-6.1-sol"{v.default_model="gpt-6.3-astra".into();v.default_effort=Some(crate::DEFAULT_EFFORT.into());}else if v.default_channel=="xingchi"&&v.default_model==crate::DEFAULT_MODEL&&v.default_effort.as_deref()==Some("max"){v.default_effort=Some(crate::DEFAULT_EFFORT.into());}v.validate()?;v}else{Settings::default()};
        Ok(Self{value:Mutex::new(value),directory})
    }
    pub fn get(&self)->Result<Settings,String>{Ok(self.value.lock().map_err(|_|"设置锁不可用")?.clone())}
    pub fn save(&self,mut value:Settings)->Result<Settings,String>{
        value.validate()?;
        // Acceptance-only fault injection for the close-preference rollback path.
        if std::env::var_os("YANBAN_SETTINGS_FAIL_WRITE").is_some() { return Err("写入设置失败（测试注入）".into()); }
        let mut guard=self.value.lock().map_err(|_|"设置锁不可用")?;
        if value.revision!=guard.revision{return Err("设置已被另一操作修改，请刷新后重试".into());}value.revision+=1;
        let next=self.directory.join("settings-next.json");let dest=self.directory.join("settings-v1.json");
        fs::write(&next,serde_json::to_vec_pretty(&value).map_err(|_|"设置序列化失败")?).map_err(|_|"写入设置失败")?;
        // Keep a recovery copy on platforms where rename cannot replace a file.
        if dest.exists(){fs::copy(&dest,self.directory.join("settings-backup.json")).map_err(|_|"设置备份失败")?;}
        #[cfg(windows)] { if dest.exists(){fs::remove_file(&dest).map_err(|_|"设置替换失败")?;} }
        fs::rename(&next,&dest).map_err(|_|"设置提交失败")?;*guard=value.clone();Ok(value)
    }
}
/// Shared B01/B07/B08 flat key mirror used by desktop and mobile shells.
pub fn write_preferences_mirror(data_dir: &std::path::Path, settings: &Settings) -> Result<(), String> {
    let mirror = serde_json::json!({
        "general.lang": settings.language,
        "general.theme": settings.appearance,
        "general.font_step": settings.font_scale.saturating_sub(1),
        "general.link_open": if settings.link_open == "in_app" { "inapp" } else { settings.link_open.as_str() },
        "general.file_default": if settings.file_open == "one_type" { "one" } else { settings.file_open.as_str() },
        "general.lock_run": settings.lock_run,
        "general.prevent_sleep": settings.prevent_sleep,
        "general.auto_start": settings.auto_start,
        "general.proxy_mode": settings.proxy_mode,
        "general.proxy_url": settings.proxy_url,
        "general.auto_install_trusted": settings.auto_install_skills,
        "general.skill_auto_update": settings.skill_auto_update,
        "general.kit_auto_update": settings.kit_auto_update,
        "general.recommend": settings.recommend_experts,
        "general.notification_sound": settings.notification_sound,
        "general.timed_notify": settings.timed_task_notify,
        "appearance.accent": settings.accent,
        "profile.nickname": settings.nickname,
        "personal.style": settings.pers_style,
        "personal.home_rec": settings.pers_home_recommend,
        "personal.follow_rec": settings.pers_follow_recommend,
        "personal.local_model_tier": settings.pers_local_model_tier,
        "agent.team": settings.agent_team,
        "agent.economy": settings.agent_economy,
        "agent.search": settings.agent_search,
        "agent.control": settings.agent_control,
        "agent.control_mode": settings.agent_control_mode,
        "voice.mode": settings.voice_mode,
        "voice.voice_id": settings.voice_voice_id,
        "voice.rate": settings.voice_rate,
        "flow.welcome": settings.flow_welcome,
        "flow.file_diff": settings.flow_file_diff,
        "flow.queue": settings.flow_queue,
        "flow.display": settings.flow_display,
        "browser.plugin": settings.browser_plugin,
        "device.remote": settings.device_remote,
        "close_behavior": settings.close_behavior,
    });
    std::fs::create_dir_all(data_dir).map_err(|_| "无法创建偏好目录")?;
    let path = data_dir.join("preferences.json");
    let next = data_dir.join("preferences.next.json");
    std::fs::write(&next, serde_json::to_vec_pretty(&mirror).map_err(|_| "偏好镜像序列化失败")?).map_err(|_| "写入偏好镜像失败")?;
    if path.exists() { let _ = std::fs::remove_file(&path); }
    std::fs::rename(&next, &path).map_err(|_| "提交偏好镜像失败")?;
    Ok(())
}

#[cfg(test)] mod tests {
    use super::*;
    #[test] fn preferences_reopen_and_revision_conflict(){let d=std::env::temp_dir().join(format!("yanban-settings-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();v.appearance="dark".into();let saved=s.save(v.clone()).unwrap();assert!(s.save(v).is_err());assert_eq!(Store::open(d.clone()).unwrap().get().unwrap(),saved);fs::remove_dir_all(d).unwrap();}
    #[test] fn secrets_and_unbounded_timeout_are_rejected(){let mut v=Settings::default();v.timeout_seconds=301;assert!(v.validate().is_err());v.timeout_seconds=120;v.channels.insert("x".into(),ChannelPreference{endpoint:"https://user:secret@example.org/v1".into(),..Default::default()});assert!(v.validate().is_err());}
    #[test] fn portable_settings_drop_machine_bindings(){let mut v=Settings::default();v.channels.insert("x".into(),ChannelPreference{executable:"C:/cli.exe".into(),key_env:"PRIVATE_KEY".into(),..Default::default()});let p=v.portable();assert!(p.channels["x"].executable.is_empty());assert!(p.channels["x"].key_env.is_empty());}
    #[test] fn default_xingchi_model_migrates_without_touching_custom_choices(){let d=std::env::temp_dir().join(format!("yanban-model-migration-{}",std::process::id()));fs::create_dir_all(&d).unwrap();let mut old=Settings::default();old.default_model="gpt-6.1-sol".into();fs::write(d.join("settings-v1.json"),serde_json::to_vec(&old).unwrap()).unwrap();assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().default_model,crate::DEFAULT_MODEL);let mut custom=old;custom.default_model="gpt-custom".into();fs::write(d.join("settings-v1.json"),serde_json::to_vec(&custom).unwrap()).unwrap();assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().default_model,"gpt-custom");fs::remove_dir_all(d).unwrap();}
    #[test] fn permission_mode_defaults_to_full_access_and_roundtrips(){
        assert_eq!(Settings::default().permission_mode,"full_access");
        let legacy:Settings=serde_json::from_str(r#"{"schema_version":1}"#).unwrap();
        assert_eq!(legacy.permission_mode,"full_access");
        let d=std::env::temp_dir().join(format!("yanban-permission-settings-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();
        v.permission_mode="supervised".into();let saved=s.save(v).unwrap();assert_eq!(saved.permission_mode,"supervised");
        assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().permission_mode,"supervised");
        let mut bad=Settings::default();bad.permission_mode="whatever".into();assert!(bad.validate().is_err());fs::remove_dir_all(d).unwrap();
    }
    #[test] fn task6_extended_settings_default_validate_and_roundtrip(){
        let defaults=Settings::default();
        assert_eq!(defaults.font_scale,2);
        assert!(defaults.prevent_sleep);
        assert!(defaults.mem_local);
        assert!(defaults.flow_welcome);
        assert_eq!(defaults.flow_queue,"queue");
        assert_eq!(defaults.flow_display,"concise");
        assert!(defaults.browser_plugin);
        assert!(defaults.device_remote);
        assert!(defaults.remote_plugin);
        assert_eq!(defaults.remote_plugin_version,"1.1.0.98");
        assert_eq!(defaults.pers_local_model_tier,"2b");
        assert!(defaults.validate().is_ok());
        let mut bad=defaults.clone();bad.font_scale=7;assert!(bad.validate().is_err());
        let mut bad=defaults.clone();bad.flow_queue="later".into();assert!(bad.validate().is_err());
        let d=std::env::temp_dir().join(format!("yanban-task6-settings-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();
        v.language="en".into();v.accent="pine".into();v.font_scale=6;v.pers_call="老板".into();v.flow_queue="immediate".into();v.agent_blocked_apps=vec!["微信".into(),"浏览器".into()];
        v.browser_plugin=false;v.device_remote=false;v.remote_plugin=false;v.remote_plugin_version="1.2.3.4".into();
        v.pers_local_model_tier="0.8b".into();
        let saved=s.save(v).unwrap();
        let reopened=Store::open(d.clone()).unwrap().get().unwrap();
        assert_eq!(reopened,saved);
        assert_eq!(reopened.pers_local_model_tier,"0.8b");
        assert_eq!(reopened.pers_call,"老板");
        assert_eq!(reopened.agent_blocked_apps.len(),2);
        assert!(!reopened.browser_plugin);
        assert!(!reopened.device_remote);
        assert!(!reopened.remote_plugin);
        assert_eq!(reopened.remote_plugin_version,"1.2.3.4");
        fs::remove_dir_all(d).unwrap();
    }

    #[test] fn close_behavior_three_states_and_whats_new_dismissal_persist(){
        let d=std::env::temp_dir().join(format!("yanban-close-prefs-{}",std::process::id()));
        let s=Store::open(d.clone()).unwrap();
        let mut v=s.get().unwrap();
        assert_eq!(v.close_behavior,"ask");
        v.close_behavior="tray".into();
        v.whats_new_dismissed="1.2.0".into();
        let saved=s.save(v.clone()).unwrap();
        assert_eq!(saved.close_behavior,"tray");
        let reopened=Store::open(d.clone()).unwrap().get().unwrap();
        assert_eq!(reopened.close_behavior,"tray");
        assert_eq!(reopened.whats_new_dismissed,"1.2.0");
        let mut v=reopened;v.close_behavior="quit".into();let saved=s.save(v).unwrap();
        assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().close_behavior,"quit");
        assert_eq!(saved.close_behavior,"quit");
        let mut bad=Settings::default();bad.close_behavior="minimize".into();assert!(bad.validate().is_err());
        let mut bad=Settings::default();bad.whats_new_dismissed="v1.2".into();assert!(bad.validate().is_err());
        fs::remove_dir_all(d).unwrap();
    }

    #[test] fn custom_provider_full_fields_validate_and_roundtrip(){
        let mut cp=CustomProvider::default();
        cp.id="full-custom".into();cp.name="全字段".into();cp.endpoint="http://127.0.0.1:9999/v1".into();
        cp.protocol="anthropic".into();cp.models=vec!["claude-x".into()];cp.trial_model="claude-x".into();
        cp.context_window="256K".into();cp.context_windows="claude-x=400K".into();cp.max_output="32K".into();
        cp.price_multiplier=1.35;cp.recharge_discount=9.5;cp.billing_mode="paygo".into();cp.time_multiplier="00:00-08:00=0.9".into();
        cp.balance_url="https://api.example.com/balance".into();cp.balance_method="POST".into();cp.route_errors="retry".into();cp.extra_endpoints="models=/models".into();
        let mut v=Settings::default();v.custom_channels.push(cp.clone());assert!(v.validate().is_ok());
        let d=std::env::temp_dir().join(format!("yanban-full-custom-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut saved=s.get().unwrap();
        saved.custom_channels.push(cp.clone());saved.channels.insert("full-custom".into(),ChannelPreference{enabled:true,..Default::default()});s.save(saved).unwrap();
        let reopened=Store::open(d.clone()).unwrap().get().unwrap();
        assert_eq!(reopened.custom_channels[0],cp);
        assert_eq!(reopened.custom_channels[0].price_multiplier,1.35);
        assert_eq!(reopened.custom_channels[0].balance_method,"POST");
        let portable=reopened.portable();assert!(portable.custom_channels[0].endpoint.is_empty());assert!(portable.custom_channels[0].balance_url.is_empty());assert_eq!(portable.custom_channels[0].price_multiplier,1.35);
        let mut bad=cp.clone();bad.protocol="unknown".into();let mut v=Settings::default();v.custom_channels.push(bad);assert!(v.validate().is_err());
        let mut bad=cp;bad.balance_method="PUT".into();let mut v=Settings::default();v.custom_channels.push(bad);assert!(v.validate().is_err());
        fs::remove_dir_all(d).unwrap();
    }

    #[test] fn manual_proxy_validates_persists_and_rejects_bad_input(){
        assert!(validate_proxy_url("http://127.0.0.1:7890").is_ok());
        assert!(validate_proxy_url("socks5://127.0.0.1:1080").is_ok());
        for bad in ["","127.0.0.1:7890","ftp://127.0.0.1:21","http://127.0.0.1","http://u:p@127.0.0.1:7890","http://127.0.0.1:7890?x=1"] {
            assert!(validate_proxy_url(bad).is_err(),"{bad}");
        }
        let mut v=Settings::default();
        v.proxy_mode="manual".into();v.proxy_url="  ".into();assert!(v.validate().is_err());
        v.proxy_url="http://127.0.0.1:7890".into();assert!(v.validate().is_ok());
        let d=std::env::temp_dir().join(format!("yanban-proxy-settings-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();
        let saved=s.save(v).unwrap();assert_eq!(saved.proxy_mode,"manual");assert_eq!(saved.proxy_url,"http://127.0.0.1:7890");
        let reopened=Store::open(d.clone()).unwrap().get().unwrap();
        assert_eq!(reopened.proxy_mode,"manual");assert_eq!(reopened.proxy_url,"http://127.0.0.1:7890");
        fs::remove_dir_all(d).unwrap();
    }
    #[test] fn favorites_and_simple_mode_roundtrip_and_validate(){
        // Old JSON without the new fields still loads (defaults fill in).
        let legacy:Settings=serde_json::from_str(r#"{"schema_version":1}"#).unwrap();
        assert!(!legacy.simple_mode);
        assert!(legacy.favorite_models.is_empty());
        // Valid favorites/simple mode persist through save/get.
        let d=std::env::temp_dir().join(format!("yanban-favorites-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();
        v.simple_mode=true;v.favorite_models=vec![FavoriteModel{channel_id:"magpie".into(),model:"codearts/deepseek-v4.1-flash-1017".into()}];
        let saved=s.save(v).unwrap();assert!(saved.simple_mode);assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().favorite_models.len(),1);fs::remove_dir_all(d).unwrap();
        // Invalid / duplicate favorites are rejected.
        let mut bad=Settings::default();bad.favorite_models=vec![FavoriteModel{channel_id:"".into(),model:"m".into()}];assert!(bad.validate().is_err());
        let mut dup=Settings::default();let f=FavoriteModel{channel_id:"magpie".into(),model:"m".into()};dup.favorite_models=vec![f.clone(),f];assert!(dup.validate().is_err());
    }
}
