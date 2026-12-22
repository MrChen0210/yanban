//! Magpie channel import (independent from the Xingchi direct channel).
//!
//! Only connection metadata is stored: base URL, model IDs and the *name* of an
//! environment variable that holds an optional API key. Plaintext keys are
//! rejected at import time, so they can never end up in logs, screenshots or
//! synchronized snapshots.

use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::path::PathBuf;
use std::time::Duration;

pub const MAGPIE_SCHEMA_VERSION: u32 = 1;
pub const MAX_MODELS: usize = 64;
/// Default loopback gateway used by the bundled Magpie runtime.
pub const DEFAULT_MAGPIE_BASE: &str = "http://127.0.0.1:3425/v1";

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct MagpieConfig {
    /// Display label for this imported channel (e.g. "本机 Magpie").
    pub name: String,
    /// OpenAI-compatible base URL, e.g. http://127.0.0.1:3425/v1
    pub base_url: String,
    /// Model IDs advertised by the gateway. May be empty on import, in which
    /// case the gateway's `GET {base}/models` catalogue is fetched to fill it.
    #[serde(default)]
    pub models: Vec<String>,
    /// Name of the environment variable holding an optional key. The value is
    /// read at request time and never persisted.
    #[serde(default)]
    pub api_key_env: Option<String>,
}

/// Suggested configuration produced by probing local Magpie gateways.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct MagpieSuggestion {
    pub found: bool,
    pub base_url: String,
    #[serde(default)]
    pub models: Vec<String>,
    pub source: String,
    pub message: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ProbeResult {
    pub ok: bool,
    pub message: String,
    pub at_ms: u64,
    #[serde(default)]
    pub models: Vec<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct MagpieSnapshot {
    pub schema_version: u32,
    #[serde(default)]
    pub config: Option<MagpieConfig>,
    #[serde(default)]
    pub last_probe: Option<ProbeResult>,
    #[serde(default)]
    pub revision: u64,
}

impl Default for MagpieSnapshot {
    fn default() -> Self {
        Self { schema_version: MAGPIE_SCHEMA_VERSION, config: None, last_probe: None, revision: 0 }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum MagpieStatus {
    Unconfigured,
    ImportedUnverified,
    Available,
    Unavailable,
}

impl MagpieStatus {
    pub fn label(self) -> &'static str {
        match self {
            Self::Unconfigured => "未配置",
            Self::ImportedUnverified => "已导入未验证",
            Self::Available => "可用",
            Self::Unavailable => "不可用",
        }
    }
}

impl MagpieSnapshot {
    /// Probe results older than this are shown as "imported but unverified"
    /// instead of claiming the gateway is still reachable.
    pub const PROBE_TTL_MS: u64 = 10 * 60 * 1000;

    pub fn status(&self, now_ms: u64) -> MagpieStatus {
        match (&self.config, &self.last_probe) {
            (None, _) => MagpieStatus::Unconfigured,
            (Some(_), None) => MagpieStatus::ImportedUnverified,
            (Some(_), Some(probe)) => {
                if now_ms.saturating_sub(probe.at_ms) > Self::PROBE_TTL_MS {
                    MagpieStatus::ImportedUnverified
                } else if probe.ok {
                    MagpieStatus::Available
                } else {
                    MagpieStatus::Unavailable
                }
            }
        }
    }

    pub fn validate(&self) -> Result<(), String> {
        if self.schema_version != MAGPIE_SCHEMA_VERSION {
            return Err(format!("不支持的 Magpie 导入数据版本 {}", self.schema_version));
        }
        if let Some(config) = &self.config {
            validate_config(config)?;
        }
        Ok(())
    }
}

pub fn parse_config_json(json: &str) -> Result<MagpieConfig, String> {
    let trimmed = json.trim();
    if trimmed.is_empty() {
        return Err("请填写 Magpie 配置文件（JSON）或地址与模型清单".into());
    }
    let config: MagpieConfig = serde_json::from_str(trimmed)
        .map_err(|error| format!("Magpie 配置解析失败：{error}；不允许内联密钥字段，请使用 api_key_env"))?;
    validate_config(&config)?;
    Ok(config)
}

/// Parse an import payload that is allowed to omit the model list (`models: []`
/// or absent). The desktop import fills it from `GET {base}/models` and then
/// calls [`validate_config`], so an unknown catalogue never silently imports as
/// an empty channel.
pub fn parse_import_json(json: &str) -> Result<MagpieConfig, String> {
    let trimmed = json.trim();
    if trimmed.is_empty() {
        return Err("请填写 Magpie 配置文件（JSON）或地址与模型清单".into());
    }
    let config: MagpieConfig = serde_json::from_str(trimmed)
        .map_err(|error| format!("Magpie 配置解析失败：{error}；不允许内联密钥字段，请使用 api_key_env"))?;
    validate_import(&config)?;
    Ok(config)
}

/// Validate everything except the "at least one model" requirement.
pub fn validate_import(config: &MagpieConfig) -> Result<(), String> {
    let name = config.name.trim();
    if name.is_empty() || name.chars().count() > 64 || name.chars().any(char::is_control) {
        return Err("Magpie 通道名称必须为 1 至 64 个可见字符".into());
    }
    validate_base_url(&config.base_url)?;
    if config.models.len() > MAX_MODELS {
        return Err(format!("Magpie 模型数量不能超过 {MAX_MODELS} 个"));
    }
    let mut seen = std::collections::BTreeSet::new();
    for model in &config.models {
        let model = model.trim();
        if model.is_empty() || model.len() > 160 || model.chars().any(char::is_control) {
            return Err("Magpie 模型 ID 必须为 1 至 160 个可见字符".into());
        }
        if !seen.insert(model.to_string()) {
            return Err(format!("Magpie 模型清单包含重复项：{model}"));
        }
    }
    if let Some(env) = &config.api_key_env {
        let env = env.trim();
        if env.is_empty() || env.len() > 64 || !env.bytes().all(|byte| byte.is_ascii_alphanumeric() || byte == b'_') {
            return Err("api_key_env 必须是环境变量名（字母、数字、下划线）".into());
        }
    }
    Ok(())
}

pub fn validate_config(config: &MagpieConfig) -> Result<(), String> {
    validate_import(config)?;
    if config.models.is_empty() {
        return Err("Magpie 模型清单不能为空".into());
    }
    Ok(())
}

/// Ordered candidate gateway base URLs to probe on this machine. Pure and
/// testable: it never performs network I/O. The default loopback gateway is
/// always first, followed by any `addr` recorded in a Magpie `gateway.json`.
pub fn candidate_bases() -> Vec<(String, String)> {
    let mut out = vec![("默认 127.0.0.1:3425".to_string(), DEFAULT_MAGPIE_BASE.to_string())];
    let mut roots: Vec<(PathBuf, String)> = Vec::new();
    if let Some(home) = std::env::var_os("MAGPIE_HOME") {
        roots.push((PathBuf::from(home), "MAGPIE_HOME".to_string()));
    }
    if let Some(appdata) = std::env::var_os("APPDATA") {
        roots.push((PathBuf::from(appdata).join("magpie"), "%APPDATA%/magpie".to_string()));
    }
    #[cfg(windows)]
    if let Some(local) = std::env::var_os("LOCALAPPDATA") {
        roots.push((
            PathBuf::from(local).join("Programs").join("magpie"),
            "%LOCALAPPDATA%/Programs/magpie".to_string(),
        ));
    }
    roots.push((PathBuf::from("D:/MagpieData/magpie"), "D:/MagpieData/magpie".to_string()));
    for (root, label) in roots {
        for rel in ["config/gateway.json", "gateway.json", "config.json"] {
            let path = root.join(rel);
            let Ok(bytes) = std::fs::read(&path) else { continue };
            if bytes.len() > 16 * 1024 {
                continue;
            }
            let Ok(value) = serde_json::from_slice::<Value>(&bytes) else { continue };
            let Some(addr) = value["addr"].as_str() else { continue };
            let Ok(sock) = addr.parse::<std::net::SocketAddr>() else { continue };
            if !sock.ip().is_loopback() {
                continue;
            }
            let base = format!("http://{sock}/v1");
            if !out.iter().any(|(_, existing)| existing == &base) {
                out.push((format!("{label}/{rel}"), base));
            }
        }
    }
    out
}

/// Fetch the gateway's advertised model IDs from `GET {base}/models`
/// (OpenAI `data[].id`). Bounded timeout; returns a diagnostic string on error.
pub async fn fetch_gateway_models(base_url: &str, key: Option<&str>) -> Result<Vec<String>, String> {
    validate_base_url(base_url)?;
    let url = format!("{}/models", base_url.trim_end_matches('/'));
    let builder = if is_loopback_url(base_url) { reqwest::Client::builder().no_proxy() } else { crate::productivity::network(reqwest::Client::builder()) };
    let client = builder
        .connect_timeout(Duration::from_secs(2))
        .timeout(Duration::from_secs(6))
        .build()
        .map_err(|_| "无法创建 Magpie 探测客户端".to_string())?;
    let mut request = client.get(&url).header("Accept", "application/json");
    if let Some(key) = key.filter(|k| !k.is_empty()) {
        request = request.bearer_auth(key);
    }
    let response = request.send().await.map_err(|error| {
        if error.is_timeout() {
            "连接超时".to_string()
        } else if error.is_connect() {
            "无法建立连接".to_string()
        } else {
            "网络错误".to_string()
        }
    })?;
    let status = response.status();
    if !status.is_success() {
        return Err(format!("HTTP {}", status.as_u16()));
    }
    let value: Value = response
        .json()
        .await
        .map_err(|_| "网关响应不是有效 JSON".to_string())?;
    let mut models: Vec<String> = value["data"]
        .as_array()
        .map(|rows| {
            rows.iter()
                .filter_map(|row| row["id"].as_str().map(str::to_string))
                .filter(|id| !id.is_empty() && id.len() <= 160 && !id.chars().any(char::is_control))
                .take(MAX_MODELS)
                .collect()
        })
        .unwrap_or_default();
    models.dedup();
    Ok(models)
}

/// Full model metadata returned by the gateway catalogue. Thinking levels keep
/// the gateway's original English names and order; no local mapping is applied.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct GatewayModel {
    pub provider: String,
    pub model_id: String,
    pub display_name: String,
    pub brand_icon: String,
    pub thinking_levels: Vec<String>,
    pub default_thinking_level: Option<String>,
    pub supports_fast: bool,
    #[serde(default)]
    pub account_label: Option<String>,
    /// Whether this row is imported by default. Only same-account local-CLI
    /// duplicates turn this false; missing evidence always imports.
    #[serde(default = "default_true")]
    pub default_import: bool,
    #[serde(default)]
    pub dedupe_note: String,
}
fn default_true()->bool{true}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct GatewayAccount {
    pub provider: String,
    pub label: String,
    pub user: String,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct GatewayCatalog {
    pub base_url: String,
    pub models: Vec<GatewayModel>,
    pub accounts: Vec<GatewayAccount>,
}
/// Evidence collected from a locally installed CLI. `configured` means the
/// CLI reports a working login; `account` is only set when the CLI itself
/// returns a verifiable account identifier.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct LocalCliEvidence {
    pub cli: String,
    pub installed: bool,
    pub configured: bool,
    pub account: Option<String>,
    pub evidence: String,
}
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum GatewayError {
    Unreachable(String),
    Unauthorized,
    Http(u16),
    Invalid(String),
}
impl GatewayError {
    pub fn message(&self)->String{
        match self {
            Self::Unreachable(reason)=>format!("地址不可达：{reason}"),
            Self::Unauthorized=>"API Key 无效或未被 Magpie 授权（HTTP 401/403）".into(),
            Self::Http(code)=>format!("Magpie 返回 HTTP {code}"),
            Self::Invalid(reason)=>format!("Magpie 响应无效：{reason}"),
        }
    }
}
fn gateway_supports_fast(v:&Value)->bool{
    for key in ["supports_fast","supportsFast","fast","fast_mode"]{if let Some(b)=v[key].as_bool(){return b;}}
    v["capabilities"]["fast"].as_bool().or_else(||v["capabilities"]["supports_fast"].as_bool()).unwrap_or(false)
}
fn gateway_levels(v:&Value)->Vec<String>{
    let mut out:Vec<String>=Vec::new();
    let add=|out:&mut Vec<String>,value:&str|{let value=value.trim();if !value.is_empty()&&value.len()<=64&&!value.chars().any(char::is_control)&&!out.iter().any(|x|x==value){out.push(value.to_string());}};
    if let Some(rows)=v["reasoning_levels"].as_array(){for row in rows{if let Some(s)=row.as_str(){add(&mut out,s);}}}
    if out.is_empty(){if let Some(rows)=v["supported_reasoning_levels"].as_array(){for row in rows{if let Some(s)=row["effort"].as_str().or_else(||row.as_str()){add(&mut out,s);}}}}
    out
}
pub fn parse_gateway_models(value:&Value)->Vec<GatewayModel>{
    let rows=value["data"].as_array().or_else(||value["models"].as_array()).or_else(||value.as_array());
    let mut out=Vec::new();
    for row in rows.into_iter().flatten().take(MAX_MODELS){
        let Some(id)=row["id"].as_str().or_else(||row.as_str()) else{continue};
        if id.is_empty()||id.len()>160||id.chars().any(char::is_control){continue;}
        let provider=row["provider"].as_str().or_else(||row["owned_by"].as_str()).or_else(||id.split_once('/').map(|(p,_)|p)).unwrap_or("").to_string();
        let display=row["display_name"].as_str().or_else(||row["displayName"].as_str()).unwrap_or(id).to_string();
        let mut levels=gateway_levels(row);
        let default=row["default_reasoning_effort"].as_str().or_else(||row["default_thinking_level"].as_str()).or_else(||row["default_effort"].as_str()).filter(|d|levels.iter().any(|v|v==d)).map(str::to_string);
        if levels.is_empty(){levels=Vec::new();}
        let brand=crate::model_registry::brand_icon_for(&provider,id,&display,row["brand_icon"].as_str().or_else(||row["icon"].as_str()).filter(|s|!s.contains(':')));
        let account_label=row["account_label"].as_str().or_else(||row["account"].as_str()).or_else(||row["label"].as_str()).map(str::to_string);
        out.push(GatewayModel{provider,model_id:id.to_string(),display_name:display,brand_icon:brand,thinking_levels:levels,default_thinking_level:default,supports_fast:gateway_supports_fast(row),account_label,default_import:true,dedupe_note:String::new()});
        if out.len()>=MAX_MODELS{break;}
    }
    out
}
fn cli_for_provider(provider:&str)->Option<&'static str>{
    match provider.to_ascii_lowercase().as_str(){
        "codex"|"openai"|"chatgpt"|"openai-codex"|"codex-cli"=>Some("codex"),
        "claude"|"anthropic"|"claude-code"=>Some("claude"),
        "antigravity"|"agy"=>Some("agy"),
        "opencode"=>Some("opencode"),
        _=>None,
    }
}
fn same_account(local:&str,remote:&str)->bool{
    let normalize=|s:&str|s.trim().to_ascii_lowercase();
    let (l,r)=(normalize(local),normalize(remote));
    !l.is_empty()&&!r.is_empty()&&l==r
}
/// Apply the owner's import rule using only verifiable evidence:
/// installed + configured local CLI and an exactly matching account identifier
/// => default uncheck. Any missing evidence keeps the model checked and states
/// the reason, never guessing that accounts differ.
pub fn apply_import_rules(models:&mut [GatewayModel],evidence:&[LocalCliEvidence]){
    for model in models.iter_mut(){
        let Some(cli)=cli_for_provider(&model.provider) else{model.default_import=true;model.dedupe_note="无对应本地 CLI，正常导入".into();continue;};
        let Some(local)=evidence.iter().find(|e|e.cli==cli) else{model.default_import=true;model.dedupe_note=format!("未获得本地 {cli} 探测结果，按未去重导入");continue;};
        if !local.installed{model.default_import=true;model.dedupe_note=format!("本地未安装 {cli}，正常导入");continue;}
        if !local.configured{model.default_import=true;model.dedupe_note=format!("本地 {cli} 已安装但未配置成功，正常导入");continue;}
        match (local.account.as_deref(),model.account_label.as_deref()){
            (Some(l),Some(r)) if same_account(l,r)=>{model.default_import=false;model.dedupe_note=format!("本地 {cli} 已接通且账号相同（{r}），默认不导入");}
            (Some(_),Some(r))=>{model.default_import=true;model.dedupe_note=format!("本地 {cli} 已接通但账号不同（Magpie：{r}），正常导入");}
            _=>{model.default_import=true;model.dedupe_note=format!("本地 {cli} 已接通，但账号证据不足（{}），按未去重导入",local.evidence);}
        }
    }
}
async fn gateway_json(base_url:&str,path:&str,key:Option<&str>)->Result<Value,GatewayError>{
    validate_base_url(base_url).map_err(GatewayError::Invalid)?;
    let url=format!("{}{}",base_url.trim_end_matches('/'),path);
    let builder=if is_loopback_url(base_url){reqwest::Client::builder().no_proxy()}else{crate::productivity::network(reqwest::Client::builder())};
    let client=builder.connect_timeout(Duration::from_secs(2)).timeout(Duration::from_secs(8)).build().map_err(|_|GatewayError::Unreachable("无法创建客户端".into()))?;
    let mut request=client.get(&url).header("Accept","application/json");
    if let Some(key)=key.filter(|k|!k.is_empty()){request=request.bearer_auth(key);}
    let response=request.send().await.map_err(|e|GatewayError::Unreachable(if e.is_timeout(){"连接超时".into()}else if e.is_connect(){"无法建立连接".into()}else{"网络错误".into()}))?;
    let status=response.status();
    if matches!(status.as_u16(),401|403){return Err(GatewayError::Unauthorized);}
    if !status.is_success(){return Err(GatewayError::Http(status.as_u16()));}
    response.json::<Value>().await.map_err(|_|GatewayError::Invalid("不是有效JSON".into()))
}
/// Fetch the full gateway catalogue and account list. Keeps provider, display
/// name, original reasoning levels and Fast capability; fills import defaults.
pub async fn fetch_gateway_catalog(base_url:&str,key:Option<&str>)->Result<GatewayCatalog,GatewayError>{
    let models_value=gateway_json(base_url,"/models",key).await?;
    let models=parse_gateway_models(&models_value);
    if models.is_empty(){return Err(GatewayError::Invalid("模型列表为空".into()));}
    let accounts=match gateway_json(base_url,"/magpie/accounts",key).await{
        Ok(value)=>value["data"].as_array().map(|rows|rows.iter().take(64).filter_map(|row|{
            let provider=row["provider"].as_str()?.to_string();
            let label=row["label"].as_str().or_else(||row["user"].as_str()).unwrap_or("").to_string();
            let user=row["user"].as_str().or_else(||row["label"].as_str()).unwrap_or("").to_string();
            Some(GatewayAccount{provider,label,user})
        }).collect()).unwrap_or_default(),
        Err(_)=>Vec::new(),
    };
    Ok(GatewayCatalog{base_url:base_url.trim_end_matches('/').to_string(),models,accounts})
}
/// Probe every candidate gateway and return the first reachable one with a
/// non-empty model catalogue. Never invents a connection: a failed probe yields
/// `found: false` with the per-candidate reasons.
pub async fn discover_gateway() -> MagpieSuggestion {
    let mut reasons: Vec<String> = Vec::new();
    for (source, base) in candidate_bases() {
        match fetch_gateway_models(&base, None).await {
            Ok(models) if !models.is_empty() => {
                return MagpieSuggestion {
                    found: true,
                    base_url: base,
                    message: format!("检测成功：{source} 返回 {} 个模型", models.len()),
                    models,
                    source,
                };
            }
            Ok(_) => reasons.push(format!("{source} [{base}]：返回 0 个模型")),
            Err(error) => reasons.push(format!("{source} [{base}]：{error}")),
        }
    }
    MagpieSuggestion {
        found: false,
        base_url: DEFAULT_MAGPIE_BASE.to_string(),
        models: Vec::new(),
        source: "未发现".to_string(),
        message: format!("未检测到可用的本机 Magpie 网关：{}", reasons.join("；")),
    }
}

/// Like [`discover_gateway`] but returns the full catalogue (brands, thinking
/// levels, accounts). The first reachable gateway wins; failed candidates are
/// reported in the error instead of being silently treated as empty.
pub async fn discover_gateway_catalog() -> Result<(GatewayCatalog, String), String> {
    let mut reasons=Vec::new();
    for (source,base) in candidate_bases(){
        match fetch_gateway_catalog(&base,None).await{
            Ok(catalog)=>return Ok((catalog,source)),
            Err(error)=>reasons.push(format!("{source} [{base}]：{}",error.message())),
        }
    }
    Err(format!("未检测到可用的本机 Magpie 网关：{}",reasons.join("；")))
}
pub fn validate_base_url(base_url: &str) -> Result<(), String> {
    let url = base_url.trim();
    if url.len() < 8 || url.len() > 512 {
        return Err("Magpie 地址长度无效".into());
    }
    if url.chars().any(char::is_whitespace) || url.chars().any(char::is_control) {
        return Err("Magpie 地址不能包含空白或控制字符".into());
    }
    let rest = url
        .strip_prefix("http://")
        .or_else(|| url.strip_prefix("https://"))
        .ok_or("Magpie 地址必须以 http:// 或 https:// 开头")?;
    let authority = rest.split('/').next().unwrap_or("");
    if authority.is_empty() || !authority.contains(|c: char| c.is_ascii_alphanumeric()) {
        return Err("Magpie 地址缺少有效主机名".into());
    }
    if rest.split('/').count() > 1 && !rest.contains("/v1") && !rest.contains("/v1/") {
        // Not an error: some gateways mount the OpenAI API on another prefix.
    }
    Ok(())
}

pub fn is_loopback_url(base_url: &str) -> bool {
    let url = base_url.trim();
    let rest = url.strip_prefix("http://").or_else(|| url.strip_prefix("https://")).unwrap_or(url);
    let authority = rest.split('/').next().unwrap_or("");
    let host = authority.rsplit('@').next().unwrap_or(authority);
    let host = if let Some(stripped) = host.strip_prefix('[') {
        stripped.split(']').next().unwrap_or("")
    } else {
        host.split(':').next().unwrap_or("")
    };
    matches!(host, "127.0.0.1" | "localhost" | "::1")
}

#[cfg(test)]
mod tests {
    use super::*;

    const VALID: &str = r#"{"name":"本机 Magpie","base_url":"http://127.0.0.1:3425/v1","models":["workbuddy/deepseek-v4.1-flash"]}"#;

    #[test]
    fn valid_config_is_parsed_and_normalized() {
        let config = parse_config_json(VALID).unwrap();
        assert_eq!(config.base_url, "http://127.0.0.1:3425/v1");
        assert_eq!(config.models.len(), 1);
        assert!(config.api_key_env.is_none());
        assert!(is_loopback_url(&config.base_url));
    }

    #[test]
    fn inline_keys_are_rejected() {
        let json = r#"{"name":"m","base_url":"http://127.0.0.1:3425/v1","models":["a"],"api_key":"sk-secret"}"#;
        let error = parse_config_json(json).unwrap_err();
        assert!(error.contains("api_key"));
        assert!(!error.contains("sk-secret"));
    }

    #[test]
    fn invalid_urls_and_empty_models_are_rejected() {
        for json in [
            r#"{"name":"m","base_url":"ftp://127.0.0.1:1/v1","models":["a"]}"#,
            r#"{"name":"m","base_url":"http:///v1","models":["a"]}"#,
            r#"{"name":"m","base_url":"http://127.0.0.1:3425/v1","models":[]}"#,
            r#"{"name":"m","base_url":"http://127.0.0.1:3425/v1","models":["a","a"]}"#,
            r#"{"name":"","base_url":"http://127.0.0.1:3425/v1","models":["a"]}"#,
            r#"{"name":"m","base_url":"http://127.0.0.1:3425/v1","models":["a"],"api_key_env":"bad-env-name!"}"#,
        ] {
            assert!(parse_config_json(json).is_err(), "should reject {json}");
        }
    }

    #[test]
    fn status_is_honest_about_stale_or_failed_probes() {
        let mut snapshot = MagpieSnapshot::default();
        assert_eq!(snapshot.status(0), MagpieStatus::Unconfigured);
        snapshot.config = Some(parse_config_json(VALID).unwrap());
        assert_eq!(snapshot.status(0), MagpieStatus::ImportedUnverified);
        snapshot.last_probe = Some(ProbeResult { ok: true, message: "200 OK".into(), at_ms: 1_000, models: vec!["a".into()] });
        assert_eq!(snapshot.status(2_000), MagpieStatus::Available);
        assert_eq!(snapshot.status(1_000 + MagpieSnapshot::PROBE_TTL_MS + 1), MagpieStatus::ImportedUnverified);
        snapshot.last_probe = Some(ProbeResult { ok: false, message: "connection refused".into(), at_ms: 2_000, models: vec![] });
        assert_eq!(snapshot.status(2_100), MagpieStatus::Unavailable);
        assert!(snapshot.validate().is_ok());
    }

    #[test]
    fn loopback_detection_does_not_accept_public_hosts() {
        assert!(is_loopback_url("http://127.0.0.1:3425/v1"));
        assert!(is_loopback_url("http://localhost:3425/v1"));
        assert!(is_loopback_url("http://[::1]:3425/v1"));
        assert!(!is_loopback_url("http://10.0.0.5:3425/v1"));
        assert!(!is_loopback_url("https://example.com/v1"));
    }

    #[test]
    fn import_allows_empty_models_but_final_config_requires_them() {
        // Omitted model list parses for import (to be filled from GET /models).
        let import = parse_import_json(
            r#"{"name":"本机 Magpie","base_url":"http://127.0.0.1:3425/v1"}"#,
        )
        .unwrap();
        assert!(import.models.is_empty());
        assert!(parse_import_json(VALID).unwrap().models.len() == 1);
        // A finished config must still carry at least one model.
        assert!(validate_config(&import).is_err());
        // Inline keys are rejected on the import path too.
        let error = parse_import_json(
            r#"{"name":"m","base_url":"http://127.0.0.1:3425/v1","api_key":"sk-secret"}"#,
        )
        .unwrap_err();
        assert!(error.contains("api_key"));
        assert!(!error.contains("sk-secret"));
    }

    #[test]
    fn candidate_bases_start_with_default_loopback_gateway() {
        let bases = candidate_bases();
        assert_eq!(bases[0].1, DEFAULT_MAGPIE_BASE);
        assert!(bases.iter().all(|(_, base)| is_loopback_url(base)));
    }

    fn gateway_model(provider: &str, account: Option<&str>) -> GatewayModel {
        GatewayModel {
            provider: provider.into(),
            model_id: format!("{provider}/m1"),
            display_name: "M1".into(),
            brand_icon: "openai".into(),
            thinking_levels: vec!["low".into(), "high".into()],
            default_thinking_level: Some("high".into()),
            supports_fast: false,
            account_label: account.map(str::to_string),
            default_import: true,
            dedupe_note: String::new(),
        }
    }

    #[test]
    fn import_rules_only_skip_with_exactly_matching_account_evidence() {
        let mut models = vec![gateway_model("codex", Some("297***51@qq.com"))];
        apply_import_rules(&mut models, &[LocalCliEvidence {
            cli: "codex".into(), installed: true, configured: true,
            account: Some("297***51@qq.com".into()), evidence: "codex login status".into(),
        }]);
        assert!(!models[0].default_import);
        assert!(models[0].dedupe_note.contains("账号相同"));

        let mut different = vec![gateway_model("codex", Some("other@example.com"))];
        apply_import_rules(&mut different, &[LocalCliEvidence {
            cli: "codex".into(), installed: true, configured: true,
            account: Some("297***51@qq.com".into()), evidence: "codex login status".into(),
        }]);
        assert!(different[0].default_import);
        assert!(different[0].dedupe_note.contains("账号不同"));
    }

    #[test]
    fn import_rules_do_not_guess_when_evidence_is_missing() {
        let mut models = vec![gateway_model("codex", Some("297***51@qq.com"))];
        apply_import_rules(&mut models, &[LocalCliEvidence {
            cli: "codex".into(), installed: true, configured: true,
            account: None, evidence: "登录状态未返回账号".into(),
        }]);
        assert!(models[0].default_import, "missing account evidence must not dedupe");
        assert!(models[0].dedupe_note.contains("证据不足"));

        let mut not_installed = vec![gateway_model("codex", Some("297***51@qq.com"))];
        apply_import_rules(&mut not_installed, &[LocalCliEvidence {
            cli: "codex".into(), installed: false, configured: false,
            account: None, evidence: "not found".into(),
        }]);
        assert!(not_installed[0].default_import);
        assert!(not_installed[0].dedupe_note.contains("未安装"));

        let mut no_cli = vec![gateway_model("codearts", None)];
        apply_import_rules(&mut no_cli, &[]);
        assert!(no_cli[0].default_import);
    }

    #[test]
    fn gateway_model_parses_original_levels_and_brands() {
        let value = serde_json::json!({"data":[{
            "id":"codearts/deepseek-v4.1-flash-1017",
            "display_name":"DeepSeek V4.1 Flash 1017",
            "owned_by":"codearts",
            "reasoning_levels":["none","low","medium","high","xhigh","max"],
            "supported_reasoning_levels":[{"effort":"none"},{"effort":"low"}]
        },{
            "id":"workbuddy/deepseek-v4.1-flash",
            "display_name":"DeepSeek V4.1 Flash",
            "owned_by":"workbuddy",
            "reasoning_levels":["none","low","high","max"]
        }]});
        let models = parse_gateway_models(&value);
        assert_eq!(models[0].provider, "codearts");
        assert_eq!(models[0].brand_icon, "codearts");
        assert_eq!(models[0].thinking_levels, ["none","low","medium","high","xhigh","max"]);
        assert_eq!(models[1].provider, "workbuddy");
        // The model's own brand (DeepSeek) wins over the serving provider's
        // house mark, so multi-brand Magpie rows are visually distinct.
        assert_eq!(models[1].brand_icon, "deepseek");
        assert_eq!(models[1].thinking_levels, ["none","low","high","max"]);
    }
}
