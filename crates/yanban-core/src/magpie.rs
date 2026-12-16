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
    let client = reqwest::Client::builder()
        .no_proxy()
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
}
