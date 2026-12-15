//! Magpie channel import (independent from the Xingchi direct channel).
//!
//! Only connection metadata is stored: base URL, model IDs and the *name* of an
//! environment variable that holds an optional API key. Plaintext keys are
//! rejected at import time, so they can never end up in logs, screenshots or
//! synchronized snapshots.

use serde::{Deserialize, Serialize};

pub const MAGPIE_SCHEMA_VERSION: u32 = 1;
pub const MAX_MODELS: usize = 64;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct MagpieConfig {
    /// Display label for this imported channel (e.g. "本机 Magpie").
    pub name: String,
    /// OpenAI-compatible base URL, e.g. http://127.0.0.1:3425/v1
    pub base_url: String,
    /// Model IDs advertised by the gateway. At least one is required.
    pub models: Vec<String>,
    /// Name of the environment variable holding an optional key. The value is
    /// read at request time and never persisted.
    #[serde(default)]
    pub api_key_env: Option<String>,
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

pub fn validate_config(config: &MagpieConfig) -> Result<(), String> {
    let name = config.name.trim();
    if name.is_empty() || name.chars().count() > 64 || name.chars().any(char::is_control) {
        return Err("Magpie 通道名称必须为 1 至 64 个可见字符".into());
    }
    validate_base_url(&config.base_url)?;
    if config.models.is_empty() {
        return Err("Magpie 模型清单不能为空".into());
    }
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
}
