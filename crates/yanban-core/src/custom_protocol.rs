//! Five-protocol adaptation for user-defined providers.
//!
//! Mechanism researched from yetone/magpie (MIT): a provider account carries a
//! wire protocol, model catalogue pulls and per-model probes are real network
//! calls, and the gateway translates OpenAI Chat / OpenAI Responses / Anthropic
//! / Gemini / System One shapes into one internal request. This module is an
//! independent Rust implementation, not a copy of the Go source. See
//! docs/MAGPIE-NOTICE.md for the retained MIT notice.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::time::Duration;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum ApiProtocol {
    #[serde(rename = "openai_chat")]
    OpenAiChat,
    #[serde(rename = "openai_responses")]
    OpenAiResponses,
    #[serde(rename = "anthropic")]
    Anthropic,
    #[serde(rename = "gemini")]
    Gemini,
    #[serde(rename = "system_one")]
    SystemOne,
}
impl ApiProtocol {
    pub fn parse(value: &str) -> Result<Self, String> {
        match value.trim().to_ascii_lowercase().as_str() {
            "openai_chat" | "openai" | "chat" => Ok(Self::OpenAiChat),
            "openai_responses" | "responses" => Ok(Self::OpenAiResponses),
            "anthropic" | "anthropic_compatible" => Ok(Self::Anthropic),
            "gemini" | "gemini_compatible" => Ok(Self::Gemini),
            "system_one" | "systemone" | "system-one" => Ok(Self::SystemOne),
            _ => Err("未知协议：请选择 OpenAI 兼容 / OpenAI Responses / Anthropic 兼容 / Gemini 兼容 / System One".into()),
        }
    }
    pub fn key(&self) -> &'static str {
        match self {
            Self::OpenAiChat => "openai_chat",
            Self::OpenAiResponses => "openai_responses",
            Self::Anthropic => "anthropic",
            Self::Gemini => "gemini",
            Self::SystemOne => "system_one",
        }
    }
    pub fn label(&self) -> &'static str {
        match self {
            Self::OpenAiChat => "OpenAI 兼容",
            Self::OpenAiResponses => "OpenAI Responses",
            Self::Anthropic => "Anthropic 兼容",
            Self::Gemini => "Gemini 兼容",
            Self::SystemOne => "System One",
        }
    }
    pub fn all() -> [Self; 5] {
        [Self::OpenAiChat, Self::OpenAiResponses, Self::Anthropic, Self::Gemini, Self::SystemOne]
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub struct ProviderModel {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub context_window: Option<u64>,
    #[serde(default)]
    pub max_output: Option<u64>,
    #[serde(default)]
    pub brand_icon: String,
    #[serde(default)]
    pub thinking_levels: Vec<String>,
    #[serde(default)]
    pub default_thinking_level: Option<String>,
}

/// 自定义供应商模型思考等级：来源目录报告的优先；未报告时按模型家族
/// 实际能力给英文档位（调用时真传 reasoning_effort / thinkingLevel /
/// thinking budget），未知家族不硬编。
pub fn thinking_levels_for(model_id: &str, row: Option<&Value>) -> (Vec<String>, Option<String>) {
    if let Some(row) = row {
        let mut levels: Vec<String> = Vec::new();
        let mut push = |value: &str| {
            let value = value.trim();
            if !value.is_empty() && value.len() <= 64 && !levels.iter().any(|item| item == value) {
                levels.push(value.to_string());
            }
        };
        for key in ["reasoning_levels", "supported_reasoning_levels", "supportedReasoningEfforts", "reasoning_efforts", "thinking_levels"] {
            if let Some(items) = row[key].as_array() {
                for item in items.iter().take(32) {
                    if let Some(value) = item.as_str().or_else(|| item["effort"].as_str()).or_else(|| item["reasoningEffort"].as_str()).or_else(|| item["value"].as_str()) {
                        push(value);
                    }
                }
            }
        }
        if !levels.is_empty() {
            let default = row["defaultReasoningEffort"].as_str()
                .or_else(|| row["default_effort"].as_str())
                .or_else(|| row["default_thinking_level"].as_str())
                .filter(|value| levels.iter().any(|item| item == value))
                .map(str::to_string)
                .or_else(|| levels.iter().find(|item| *item == "high").cloned())
                .or_else(|| levels.get(levels.len() / 2).cloned());
            return (levels, default);
        }
    }
    let id = model_id.to_ascii_lowercase();
    let family: (&[&str], &str) = if id.contains("deepseek") {
        (&["none", "low", "high", "max"], "high")
    } else if id.contains("claude") || id.contains("opus") || id.contains("sonnet") || id.contains("haiku") {
        (&["low", "medium", "high", "xhigh", "max"], "high")
    } else if id.contains("gemini") {
        (&["minimal", "low", "medium", "high"], "medium")
    } else if id.contains("gpt-5") || id.contains("gpt5") || id.contains("codex") || id.starts_with("o1") || id.starts_with("o3") || id.starts_with("o4") || id.contains("/o3") || id.contains("/o4") {
        (&["minimal", "low", "medium", "high", "xhigh"], "medium")
    } else if id.contains("grok") {
        (&["low", "high"], "high")
    } else if ["qwen", "kimi", "moonshot", "glm", "minimax", "doubao", "hunyuan", "ernie", "seed-"].iter().any(|needle| id.contains(needle)) {
        (&["low", "medium", "high"], "medium")
    } else {
        return (Vec::new(), None);
    };
    (family.0.iter().map(|value| value.to_string()).collect(), Some(family.1.to_string()))
}

#[derive(Clone, Debug, Serialize)]
pub struct ProtocolAttempt {
    pub protocol: String,
    pub label: String,
    pub ok: bool,
    pub message: String,
    pub latency_ms: u64,
}
#[derive(Clone, Debug, Serialize)]
pub struct DetectReport {
    pub detected: Option<String>,
    pub attempts: Vec<ProtocolAttempt>,
    pub models: Vec<ProviderModel>,
}
#[derive(Clone, Debug, Serialize)]
pub struct ModelProbe {
    pub model: String,
    pub ok: bool,
    pub message: String,
    pub latency_ms: u64,
}
#[derive(Clone, Debug, Serialize)]
pub struct BalanceReport {
    pub ok: bool,
    pub status: u16,
    pub message: String,
    pub balance: Option<f64>,
    pub currency: Option<String>,
}
#[derive(Clone, Debug, Default)]
pub struct ChatOptions {
    pub streaming: bool,
    pub max_output_tokens: u64,
    pub context_window: u64,
    pub route_errors: String,
}

fn client(seconds: u64) -> Result<reqwest::Client, String> {
    crate::productivity::network(reqwest::Client::builder())
        .connect_timeout(Duration::from_secs(4))
        .timeout(Duration::from_secs(seconds))
        .http1_only()
        .build()
        .map_err(|_| "无法创建自定义提供方客户端".into())
}
fn network_error(error: &reqwest::Error) -> String {
    if error.is_timeout() {
        "连接超时".into()
    } else if error.is_connect() {
        "无法建立连接".into()
    } else {
        "网络错误或 TLS 验证失败".into()
    }
}
fn trim_base(base: &str) -> Result<String, String> {
    let value = base.trim().trim_end_matches('/');
    if value.len() < 8 || value.len() > 512 || value.chars().any(char::is_control) {
        return Err("Base URL 长度无效".into());
    }
    let url = reqwest::Url::parse(value).map_err(|_| "Base URL 无效")?;
    if url.username() != "" || url.password().is_some() || url.query().is_some() || url.fragment().is_some() {
        return Err("Base URL 不能内联凭据、查询参数或片段".into());
    }
    if url.scheme() != "https" && url.scheme() != "http" {
        return Err("Base URL 必须以 http:// 或 https:// 开头".into());
    }
    Ok(value.to_string())
}
fn join(base: &str, path: &str) -> String {
    format!("{}/{}", base.trim_end_matches('/'), path.trim_start_matches('/'))
}
fn gemini_base(base: &str) -> String {
    let base = base.trim_end_matches('/');
    if base.contains("/v1beta") || base.contains("/v1") {
        base.to_string()
    } else {
        format!("{base}/v1beta")
    }
}
fn anthropic_base(base: &str) -> String {
    let base = base.trim_end_matches('/');
    if base.contains("/v1") || base.ends_with("/messages") {
        base.to_string()
    } else {
        format!("{base}/v1")
    }
}
fn auth_headers(mut request: reqwest::RequestBuilder, protocol: ApiProtocol, key: Option<&str>) -> reqwest::RequestBuilder {
    let Some(key) = key.map(str::trim).filter(|key| !key.is_empty()) else { return request };
    match protocol {
        ApiProtocol::Anthropic => {
            request = request.header("x-api-key", key).header("anthropic-version", "2023-06-01");
        }
        ApiProtocol::Gemini => {}
        _ => {
            request = request.bearer_auth(key);
        }
    }
    request
}
fn gemini_key(key: Option<&str>) -> String {
    key.map(str::trim).filter(|key| !key.is_empty()).map(|key| format!("?key={}", urlencode(key))).unwrap_or_default()
}
fn urlencode(value: &str) -> String {
    value
        .bytes()
        .map(|byte| match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => (byte as char).to_string(),
            _ => format!("%{byte:02X}"),
        })
        .collect()
}
fn read_json_value(value: &Value, keys: &[&str]) -> Option<u64> {
    keys.iter().find_map(|key| value.get(*key).and_then(Value::as_u64))
}
fn parse_openai_models(value: &Value) -> Vec<ProviderModel> {
    let rows = value["data"].as_array().or_else(|| value["models"].as_array()).or_else(|| value.as_array());
    let mut out = Vec::new();
    for row in rows.into_iter().flatten().take(256) {
        let Some(id) = row["id"].as_str().or_else(|| row.as_str()) else { continue };
        if id.is_empty() || id.len() > 256 || id.chars().any(char::is_control) {
            continue;
        }
        let name = row["display_name"].as_str().or_else(|| row["displayName"].as_str()).or_else(|| row["name"].as_str()).unwrap_or(id);
        let provider = row["owned_by"].as_str().or_else(|| row["provider"].as_str()).unwrap_or("");
        out.push(ProviderModel {
            id: id.into(),
            name: name.into(),
            context_window: read_json_value(row, &["context_window", "context_length", "max_input_tokens", "inputTokenLimit"]),
            max_output: read_json_value(row, &["max_output_tokens", "max_output", "outputTokenLimit"]),
            brand_icon: crate::model_registry::brand_icon_for(provider, id, name, row["brand_icon"].as_str().or_else(|| row["icon"].as_str())),
            thinking_levels: thinking_levels_for(id, Some(row)).0,
            default_thinking_level: thinking_levels_for(id, Some(row)).1,
        });
        if out.len() >= 256 {
            break;
        }
    }
    let mut seen = std::collections::BTreeSet::new();
    out.retain(|model| seen.insert(model.id.clone()));
    out
}
fn parse_anthropic_models(value: &Value) -> Vec<ProviderModel> {
    let mut out = Vec::new();
    for row in value["data"].as_array().into_iter().flatten().take(256) {
        let Some(id) = row["id"].as_str() else { continue };
        if id.is_empty() || id.len() > 256 || id.chars().any(char::is_control) {
            continue;
        }
        let name = row["display_name"].as_str().or_else(|| row["displayName"].as_str()).unwrap_or(id);
        out.push(ProviderModel { id: id.into(), name: name.into(), context_window: read_json_value(row, &["context_window", "max_input_tokens", "inputTokenLimit"]), max_output: read_json_value(row, &["max_output_tokens"]), brand_icon: crate::model_registry::brand_icon_for("anthropic", id, name, None), thinking_levels: thinking_levels_for(id, Some(row)).0, default_thinking_level: thinking_levels_for(id, Some(row)).1 });
    }
    out
}
fn parse_gemini_models(value: &Value) -> Vec<ProviderModel> {
    let mut out = Vec::new();
    for row in value["models"].as_array().into_iter().flatten().take(256) {
        let Some(name) = row["name"].as_str() else { continue };
        let id = name.strip_prefix("models/").unwrap_or(name);
        if id.is_empty() || id.len() > 256 || id.chars().any(char::is_control) {
            continue;
        }
        let display = row["displayName"].as_str().or_else(|| row["display_name"].as_str()).unwrap_or(id);
        out.push(ProviderModel { id: id.into(), name: display.into(), context_window: read_json_value(row, &["inputTokenLimit", "context_window"]), max_output: read_json_value(row, &["outputTokenLimit"]), brand_icon: crate::model_registry::brand_icon_for("gemini", id, display, None), thinking_levels: thinking_levels_for(id, Some(row)).0, default_thinking_level: thinking_levels_for(id, Some(row)).1 });
        if out.len() >= 256 {
            break;
        }
    }
    out
}
async fn read_json(mut response: reqwest::Response) -> Result<Value, String> {
    let status = response.status();
    let mut bytes = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(|_| "读取响应失败")? {
        if bytes.len() + chunk.len() > 4 * 1024 * 1024 {
            return Err("响应超过 4MiB 上限".into());
        }
        bytes.extend_from_slice(&chunk);
    }
    if !status.is_success() {
        return Err(format!("HTTP {}（响应正文不回显）", status.as_u16()));
    }
    serde_json::from_slice(&bytes).map_err(|_| "返回内容不是有效 JSON".into())
}
/// Real `GET /models` (or protocol equivalent) model catalogue pull.
pub async fn fetch_models(base_url: &str, protocol: ApiProtocol, key: Option<&str>) -> Result<Vec<ProviderModel>, String> {
    let base = trim_base(base_url)?;
    let client = client(10)?;
    let (url, request) = match protocol {
        ApiProtocol::OpenAiChat | ApiProtocol::OpenAiResponses | ApiProtocol::SystemOne => {
            let url = join(&base, "models");
            (url.clone(), auth_headers(client.get(&url), protocol, key))
        }
        ApiProtocol::Anthropic => {
            let base = anthropic_base(&base);
            let url = join(&base, "models");
            (url.clone(), auth_headers(client.get(&url), protocol, key))
        }
        ApiProtocol::Gemini => {
            let base = gemini_base(&base);
            let url = format!("{}{}", join(&base, "models"), gemini_key(key));
            (url.clone(), client.get(&url))
        }
    };
    let _ = url;
    let response = request.send().await.map_err(|error| network_error(&error))?;
    let status = response.status();
    if status.as_u16() == 401 || status.as_u16() == 403 {
        return Err("API Key 无效或未授权（HTTP 401/403）".into());
    }
    let value = read_json(response).await?;
    let models = match protocol {
        ApiProtocol::Anthropic => parse_anthropic_models(&value),
        ApiProtocol::Gemini => parse_gemini_models(&value),
        _ => parse_openai_models(&value),
    };
    if models.is_empty() {
        return Err("服务未返回模型目录".into());
    }
    Ok(models)
}

fn openai_chat_body(model: &str, messages: Vec<Value>, effort: Option<&str>, tools: &Value, streaming: bool, max_output: u64) -> Value {
    let mut body = json!({"model":model,"messages":messages,"stream":streaming});
    if streaming {
        body["stream_options"] = json!({"include_usage": true});
    }
    if tools.as_array().is_some_and(|items| !items.is_empty()) {
        body["tools"] = tools.clone();
    }
    if let Some(effort) = effort.filter(|effort| !effort.is_empty()) {
        body["reasoning_effort"] = json!(effort);
    }
    if max_output > 0 {
        body["max_tokens"] = json!(max_output);
    }
    body
}
fn convert_responses_body(body: &Value) -> Value {
    let text = crate::tool_loop::text(body).unwrap_or_default();
    let tool_calls = crate::tool_loop::calls(body).into_iter().map(|call| {
        json!({
            "id": call["call_id"],
            "type": "function",
            "function": {"name": call["name"], "arguments": call["arguments"]}
        })
    }).collect::<Vec<_>>();
    let reasoning = body["reasoning"]["summary"].as_str().unwrap_or("").to_string();
    json!({
        "choices": [{
            "message": {
                "role": "assistant",
                "content": text,
                "reasoning_content": reasoning,
                "tool_calls": tool_calls
            },
            "finish_reason": if body["output"].as_array().is_some_and(|items| items.iter().any(|item| item["type"] == "function_call")) { "tool_calls" } else { "stop" }
        }],
        "usage": body["usage"].clone()
    })
}
fn data_uri_parts(url: &str) -> Option<(&str, &str)> {
    let rest = url.strip_prefix("data:")?;
    let (mime, data) = rest.split_once(";base64,")?;
    if mime.starts_with("image/") && !data.is_empty() { Some((mime, data)) } else { None }
}
fn anthropic_message_parts(messages: Vec<Value>) -> (Option<String>, Vec<Value>) {
    let mut system: Vec<String> = Vec::new();
    let mut output: Vec<Value> = Vec::new();
    for message in messages {
        let role = message["role"].as_str().unwrap_or("user");
        if role == "system" {
            if let Some(text) = message["content"].as_str() {
                system.push(text.to_string());
            }
            continue;
        }
        if role == "tool" {
            output.push(json!({"role":"user","content":[{"type":"tool_result","tool_use_id":message["tool_call_id"],"content":message["content"].as_str().unwrap_or("")}]}));
            continue;
        }
        if role == "assistant" {
            let mut parts = Vec::new();
            if let Some(text) = message["content"].as_str().filter(|text| !text.is_empty()) {
                parts.push(json!({"type":"text","text":text}));
            }
            if let Some(calls) = message["tool_calls"].as_array() {
                for call in calls {
                    let arguments = call["function"]["arguments"].as_str().unwrap_or("{}");
                    parts.push(json!({"type":"tool_use","id":call["id"],"name":call["function"]["name"],"input":serde_json::from_str::<Value>(arguments).unwrap_or_else(|_| json!({}))}));
                }
            }
            output.push(json!({"role":"assistant","content":parts}));
            continue;
        }
        let content = match &message["content"] {
            Value::String(text) => json!(text),
            Value::Array(parts) => Value::Array(parts.iter().filter_map(|part| {
                if part["type"] == "text" { Some(json!({"type":"text","text":part["text"]})) }
                else if part["type"] == "image_url" {
                    // Anthropic 视觉格式：base64 source，不能把图片 part 静默丢掉
                    let url = part["image_url"]["url"].as_str().unwrap_or("");
                    data_uri_parts(url).map(|(mime, data)| json!({"type":"image","source":{"type":"base64","media_type":mime,"data":data}}))
                } else { None }
            }).collect()),
            _ => json!(message["content"].as_str().unwrap_or("")),
        };
        output.push(json!({"role":"user","content":content}));
    }
    (if system.is_empty() { None } else { Some(system.join("\n\n")) }, output)
}
fn anthropic_tools(tools: &Value) -> Value {
    Value::Array(tools.as_array().into_iter().flatten().filter_map(|tool| {
        let function = tool.get("function").unwrap_or(tool);
        Some(json!({
            "name": function["name"],
            "description": function["description"].as_str().unwrap_or(""),
            "input_schema": function["parameters"].clone()
        }))
    }).collect())
}
fn anthropic_body(model: &str, messages: Vec<Value>, effort: Option<&str>, tools: &Value, streaming: bool, max_output: u64) -> Value {
    let (system, messages) = anthropic_message_parts(messages);
    let mut body = json!({"model":model,"max_tokens":if max_output > 0 { max_output } else { 4096 },"messages":messages,"stream":streaming});
    if let Some(system) = system {
        body["system"] = json!(system);
    }
    if tools.as_array().is_some_and(|items| !items.is_empty()) {
        body["tools"] = anthropic_tools(tools);
    }
    if let Some(effort) = effort.filter(|effort| !effort.is_empty() && *effort != "none") {
        let budget = match effort {
            "minimal" => 1024,
            "low" => 2048,
            "medium" => 8192,
            "high" => 16384,
            "xhigh" => 32768,
            "max" => 65536,
            _ => (max_output / 2).max(1024),
        };
        body["thinking"] = json!({"type":"enabled","budget_tokens":budget});
        if body["max_tokens"].as_u64().unwrap_or(0) <= budget {
            body["max_tokens"] = json!(budget + 4096);
        }
    }
    body
}
fn gemini_contents(messages: Vec<Value>) -> (Option<Value>, Vec<Value>) {
    let mut system: Vec<String> = Vec::new();
    let mut contents: Vec<Value> = Vec::new();
    let mut tool_names: std::collections::BTreeMap<String, String> = std::collections::BTreeMap::new();
    for message in messages {
        let role = message["role"].as_str().unwrap_or("user");
        if role == "system" {
            if let Some(text) = message["content"].as_str() {
                system.push(text.to_string());
            }
            continue;
        }
        if role == "tool" {
            let name = message["tool_call_id"].as_str().and_then(|id| tool_names.get(id).cloned()).unwrap_or_else(|| "tool".into());
            let text = message["content"].as_str().unwrap_or("");
            let parsed = serde_json::from_str::<Value>(text).unwrap_or_else(|_| json!({"content": text}));
            contents.push(json!({"role":"user","parts":[{"functionResponse":{"name":name,"response":parsed}}]}));
            continue;
        }
        if role == "assistant" {
            let mut parts = Vec::new();
            if let Some(text) = message["content"].as_str().filter(|text| !text.is_empty()) {
                parts.push(json!({"text":text}));
            }
            if let Some(calls) = message["tool_calls"].as_array() {
                for call in calls {
                    let name = call["function"]["name"].as_str().unwrap_or("tool");
                    if let Some(id) = call["id"].as_str() {
                        tool_names.insert(id.to_string(), name.to_string());
                    }
                    let arguments = call["function"]["arguments"].as_str().unwrap_or("{}");
                    let args = serde_json::from_str::<Value>(arguments).unwrap_or_else(|_| json!({}));
                    parts.push(json!({"functionCall":{"name":name,"args":args}}));
                }
            }
            contents.push(json!({"role":"model","parts":parts}));
            continue;
        }
        // Gemini 视觉格式：inlineData；content 为 parts 数组时逐 part 转换，不丢图片
        let parts: Vec<Value> = match &message["content"] {
            Value::Array(parts) => parts.iter().filter_map(|part| {
                if part["type"] == "text" { Some(json!({"text": part["text"]})) }
                else if part["type"] == "image_url" {
                    let url = part["image_url"]["url"].as_str().unwrap_or("");
                    data_uri_parts(url).map(|(mime, data)| json!({"inlineData":{"mimeType":mime,"data":data}}))
                } else { None }
            }).collect(),
            _ => vec![json!({"text": message["content"].as_str().unwrap_or("")})],
        };
        contents.push(json!({"role":"user","parts":parts}));
    }
    let system = if system.is_empty() { None } else { Some(json!({"parts":[{"text":system.join("\n\n")}]})) };
    (system, contents)
}
fn gemini_body(model: &str, messages: Vec<Value>, effort: Option<&str>, tools: &Value, max_output: u64) -> Value {
    let (system, contents) = gemini_contents(messages);
    let mut body = json!({"contents":contents});
    if let Some(system) = system {
        body["systemInstruction"] = system;
    }
    if tools.as_array().is_some_and(|items| !items.is_empty()) {
        body["tools"] = json!([{ "functionDeclarations": tools.as_array().unwrap().iter().filter_map(|tool| {
            let function = tool.get("function").unwrap_or(tool);
            Some(json!({"name":function["name"],"description":function["description"].as_str().unwrap_or(""),"parameters":function["parameters"]}))
        }).collect::<Vec<_>>() }]);
    }
    let mut config = json!({});
    if max_output > 0 {
        config["maxOutputTokens"] = json!(max_output);
    }
    if let Some(effort) = effort.filter(|effort| !effort.is_empty()) {
        config["thinkingLevel"] = json!(effort);
    }
    if config.as_object().is_some_and(|object| !object.is_empty()) {
        body["generationConfig"] = config;
    }
    let _ = model;
    body
}
fn publish_delta(publish: &mut impl FnMut(crate::generation::Delta) -> Result<(), String>, text: &str, reasoning: &str) -> Result<(), String> {
    if text.is_empty() && reasoning.is_empty() {
        return Ok(());
    }
    publish(crate::generation::Delta { text: text.into(), reasoning: reasoning.into() })
}
async fn read_anthropic_response(mut response: reqwest::Response, mut publish: impl FnMut(crate::generation::Delta) -> Result<(), String>) -> Result<Value, String> {
    let status = response.status();
    let streaming = response.headers().get("content-type").and_then(|value| value.to_str().ok()).is_some_and(|value| value.starts_with("text/event-stream"));
    if !status.is_success() {
        return Err(format!("模型调用 HTTP {}（响应正文不回显）", status.as_u16()));
    }
    if !streaming {
        let value = read_json(response).await?;
        let text = value["content"].as_array().into_iter().flatten().filter(|part| part["type"] == "text").filter_map(|part| part["text"].as_str()).collect::<Vec<_>>().join("");
        let tool_calls = value["content"].as_array().into_iter().flatten().filter(|part| part["type"] == "tool_use").map(|part| json!({"id":part["id"],"type":"function","function":{"name":part["name"],"arguments":part["input"].to_string()}})).collect::<Vec<_>>();
        publish_delta(&mut publish, &text, "")?;
        return Ok(json!({"choices":[{"message":{"role":"assistant","content":text,"tool_calls":tool_calls},"finish_reason":if value["stop_reason"] == "tool_use" {"tool_calls"} else {"stop"}}],"usage":value["usage"].clone()}));
    }
    let mut pending: Vec<u8> = Vec::new();
    let mut total = 0usize;
    let mut text = String::new();
    let mut reasoning = String::new();
    let mut calls: std::collections::BTreeMap<u64, Value> = std::collections::BTreeMap::new();
    let mut terminal = false;
    let mut usage = Value::Null;
    while let Some(chunk) = response.chunk().await.map_err(|_| "读取响应流失败")? {
        total += chunk.len();
        if total > 4 * 1024 * 1024 {
            return Err("模型响应超过 4MiB 上限".into());
        }
        pending.extend_from_slice(&chunk);
        loop {
            let Some(position) = pending.windows(2).position(|window| window == b"\n\n") else { break };
            let event = pending.drain(..position + 2).collect::<Vec<_>>();
            let Ok(event) = std::str::from_utf8(&event) else { continue };
            let data = event.lines().filter_map(|line| line.strip_prefix("data:")).map(str::trim_start).collect::<Vec<_>>().join("\n");
            if data.is_empty() || data == "[DONE]" {
                continue;
            }
            let Ok(value) = serde_json::from_str::<Value>(&data) else { continue };
            match value["type"].as_str().unwrap_or("") {
                "message_start" => {
                    usage = value["message"]["usage"].clone();
                }
                "content_block_start" => {
                    let index = value["index"].as_u64().unwrap_or(0);
                    if value["content_block"]["type"] == "tool_use" {
                        calls.insert(index, json!({"id":value["content_block"]["id"],"type":"function","function":{"name":value["content_block"]["name"],"arguments":""}}));
                    }
                }
                "content_block_delta" => {
                    let index = value["index"].as_u64().unwrap_or(0);
                    let delta = &value["delta"];
                    if let Some(value) = delta["text"].as_str() {
                        text.push_str(value);
                        publish_delta(&mut publish, value, "")?;
                    } else if let Some(value) = delta["thinking"].as_str() {
                        reasoning.push_str(value);
                        publish_delta(&mut publish, "", value)?;
                    } else if let Some(value) = delta["partial_json"].as_str() {
                        if let Some(call) = calls.get_mut(&index) {
                            let current = call["function"]["arguments"].as_str().unwrap_or("");
                            call["function"]["arguments"] = json!(format!("{current}{value}"));
                        }
                    }
                }
                "message_delta" => {
                    if !value["usage"].is_null() {
                        usage = value["usage"].clone();
                    }
                    terminal = true;
                }
                "message_stop" => terminal = true,
                "error" => return Err("Anthropic 响应失败（诊断不回显）".into()),
                _ => {}
            }
        }
    }
    if !terminal {
        return Err("模型响应流在完成前结束，请重试".into());
    }
    let tool_calls = calls.into_values().collect::<Vec<_>>();
    Ok(json!({"choices":[{"message":{"role":"assistant","content":text,"reasoning_content":reasoning,"tool_calls":tool_calls},"finish_reason":if tool_calls.is_empty() {"stop"} else {"tool_calls"}}],"usage":usage}))
}
async fn read_gemini_response(mut response: reqwest::Response, mut publish: impl FnMut(crate::generation::Delta) -> Result<(), String>) -> Result<Value, String> {
    let status = response.status();
    let streaming = response.headers().get("content-type").and_then(|value| value.to_str().ok()).is_some_and(|value| value.starts_with("text/event-stream"));
    if !status.is_success() {
        return Err(format!("模型调用 HTTP {}（响应正文不回显）", status.as_u16()));
    }
    let mut text = String::new();
    let mut reasoning = String::new();
    let mut tool_calls: Vec<Value> = Vec::new();
    let mut usage = Value::Null;
    let mut terminal = false;
    let mut apply = |value: &Value, text: &mut String, reasoning: &mut String, tool_calls: &mut Vec<Value>| -> Result<(), String> {
        if let Some(parts) = value["candidates"][0]["content"]["parts"].as_array() {
            for part in parts {
                if part["thought"].as_bool() == Some(true) {
                    if let Some(chunk) = part["text"].as_str() {
                        reasoning.push_str(chunk);
                        publish_delta(&mut publish, "", chunk)?;
                    }
                } else if let Some(chunk) = part["text"].as_str() {
                    text.push_str(chunk);
                    publish_delta(&mut publish, chunk, "")?;
                } else if part["functionCall"].is_object() {
                    let id = format!("call-{}", tool_calls.len());
                    tool_calls.push(json!({"id":id,"type":"function","function":{"name":part["functionCall"]["name"],"arguments":part["functionCall"]["args"].to_string()}}));
                }
            }
        }
        if !value["usageMetadata"].is_null() {
            usage = json!({"prompt_tokens":value["usageMetadata"]["promptTokenCount"],"completion_tokens":value["usageMetadata"]["candidatesTokenCount"],"total_tokens":value["usageMetadata"]["totalTokenCount"]});
        }
        if value["candidates"][0]["finishReason"].is_string() {
            terminal = true;
        }
        Ok(())
    };
    if !streaming {
        let value = read_json(response).await?;
        apply(&value, &mut text, &mut reasoning, &mut tool_calls)?;
        terminal = true;
    } else {
        let mut pending: Vec<u8> = Vec::new();
        let mut total = 0usize;
        while let Some(chunk) = response.chunk().await.map_err(|_| "读取响应流失败")? {
            total += chunk.len();
            if total > 4 * 1024 * 1024 {
                return Err("模型响应超过 4MiB 上限".into());
            }
            pending.extend_from_slice(&chunk);
            loop {
                let Some(position) = pending.windows(2).position(|window| window == b"\n\n") else { break };
                let event = pending.drain(..position + 2).collect::<Vec<_>>();
                let Ok(event) = std::str::from_utf8(&event) else { continue };
                let data = event.lines().filter_map(|line| line.strip_prefix("data:")).map(str::trim_start).collect::<Vec<_>>().join("\n");
                if data.is_empty() || data == "[DONE]" {
                    continue;
                }
                let Ok(value) = serde_json::from_str::<Value>(&data) else { continue };
                apply(&value, &mut text, &mut reasoning, &mut tool_calls)?;
            }
        }
    }
    if !terminal {
        return Err("模型响应流在完成前结束，请重试".into());
    }
    Ok(json!({"choices":[{"message":{"role":"assistant","content":text,"reasoning_content":reasoning,"tool_calls":tool_calls},"finish_reason":if tool_calls.is_empty() {"stop"} else {"tool_calls"}}],"usage":usage}))
}

/// One real model round-trip through the chosen protocol. The returned value is
/// normalized to the OpenAI Chat shape so the shared tool loop can consume it.
pub async fn chat(
    base_url: &str,
    protocol: ApiProtocol,
    key: Option<&str>,
    model: &str,
    effort: Option<&str>,
    input: &Value,
    tools: &Value,
    options: &ChatOptions,
    publish: impl FnMut(crate::generation::Delta) -> Result<(), String>,
) -> Result<Value, String> {
    let base = trim_base(base_url)?;
    let messages = crate::tool_loop::chat_input(input)?;
    crate::usage::safe_url(&base).map_err(|_| "模型地址无效")?;
    let streaming = options.streaming;
    match protocol {
        ApiProtocol::OpenAiChat | ApiProtocol::SystemOne => {
            let body = openai_chat_body(model, messages, effort, tools, streaming, options.max_output_tokens);
            let request = auth_headers(client(240)?.post(join(&base, "chat/completions")).json(&body), protocol, key);
            let response = request.send().await.map_err(|error| network_error(&error))?;
            crate::generation::read_response(response, crate::generation::Protocol::Chat, publish).await
        }
        ApiProtocol::OpenAiResponses => {
            let responses_input = crate::tool_loop::responses_input(&Value::Array(messages))?;
            let mut body = json!({"model":model,"input":responses_input,"stream":streaming});
            if let Some(effort) = effort.filter(|effort| !effort.is_empty()) {
                body["reasoning"] = json!({"effort":effort});
            }
            if options.max_output_tokens > 0 {
                body["max_output_tokens"] = json!(options.max_output_tokens);
            }
            if tools.as_array().is_some_and(|items| !items.is_empty()) {
                body["tools"] = tools.clone();
            }
            let request = auth_headers(client(240)?.post(join(&base, "responses")).json(&body), protocol, key);
            let response = request.send().await.map_err(|error| network_error(&error))?;
            let value = crate::generation::read_response(response, crate::generation::Protocol::Responses, publish).await?;
            Ok(convert_responses_body(&value))
        }
        ApiProtocol::Anthropic => {
            let base = anthropic_base(&base);
            let body = anthropic_body(model, messages, effort, tools, streaming, options.max_output_tokens);
            let request = auth_headers(client(240)?.post(join(&base, "messages")).json(&body), protocol, key)
                .header("accept", if streaming { "text/event-stream" } else { "application/json" });
            let response = request.send().await.map_err(|error| network_error(&error))?;
            read_anthropic_response(response, publish).await
        }
        ApiProtocol::Gemini => {
            let base = gemini_base(&base);
            let action = if streaming { "streamGenerateContent" } else { "generateContent" };
            let query = if streaming { format!("?alt=sse&key={}", key.map(urlencode).unwrap_or_default()) } else { gemini_key(key) };
            let url = format!("{}/models/{}:{}{}", base, model.trim_start_matches("models/"), action, query);
            let body = gemini_body(model, messages, effort, tools, options.max_output_tokens);
            let response = client(240)?.post(url).json(&body).send().await.map_err(|error| network_error(&error))?;
            read_gemini_response(response, publish).await
        }
    }
}
/// Small real completion probe used by protocol detection and per-model testing.
pub async fn probe_model(base_url: &str, protocol: ApiProtocol, key: Option<&str>, model: &str) -> Result<String, String> {
    if model.trim().is_empty() || model.len() > 256 || model.chars().any(char::is_control) {
        return Err("模型 ID 无效".into());
    }
    let options = ChatOptions { streaming: false, max_output_tokens: 16, context_window: 0, route_errors: "fail".into() };
    let input = json!([{"role":"user","content":"Reply with OK"}]);
    let value = chat(base_url, protocol, key, model, None, &input, &json!([]), &options, |_| Ok(())).await?;
    let text = value["choices"][0]["message"]["content"].as_str().unwrap_or("");
    if text.trim().is_empty() && value["choices"][0]["message"]["tool_calls"].as_array().map_or(true, |items| items.is_empty()) {
        return Err("来源没有返回可核对的回复".into());
    }
    Ok(text.trim().chars().take(80).collect())
}
/// Real protocol detection: try catalogue pulls first, then a trial-model probe.
pub async fn detect(base_url: &str, key: Option<&str>, trial_model: &str) -> DetectReport {
    let mut attempts = Vec::new();
    let mut models = Vec::new();
    let mut detected = None;
    for protocol in ApiProtocol::all() {
        let started = std::time::Instant::now();
        let mut message: String;
        let mut catalogue_ok = false;
        match fetch_models(base_url, protocol, key).await {
            Ok(list) => {
                catalogue_ok = true;
                message = format!("目录接口返回 {} 个模型", list.len());
                if detected.is_none() {
                    models = list;
                }
            }
            Err(error) => message = error,
        }
        let mut probe_ok: Option<Result<String, String>> = None;
        if !trial_model.trim().is_empty() {
            let outcome = probe_model(base_url, protocol, key, trial_model).await;
            match &outcome {
                Ok(text) => {
                    message = if text.is_empty() { "试用模型请求成功".into() } else { format!("试用模型请求成功：{}", text.chars().take(40).collect::<String>()) };
                }
                Err(error) if !catalogue_ok => message = format!("{message}；试用请求：{error}"),
                Err(_) => {}
            }
            probe_ok = Some(outcome);
        }
        let ok = if probe_ok.is_some() { probe_ok.as_ref().is_some_and(Result::is_ok) } else { catalogue_ok };
        attempts.push(ProtocolAttempt { protocol: protocol.key().into(), label: protocol.label().into(), ok, message, latency_ms: started.elapsed().as_millis() as u64 });
        if ok && detected.is_none() {
            detected = Some(protocol.key().to_string());
        }
    }
    DetectReport { detected, attempts, models }
}
/// Query a provider's balance endpoint (GET or POST), returning only a compact
/// summary so account payloads never flood logs or screenshots.
pub async fn balance(url: &str, method: &str, key: Option<&str>) -> Result<BalanceReport, String> {
    let url = reqwest::Url::parse(url.trim()).map_err(|_| "余额查询地址无效")?;
    crate::usage::safe_url(url.as_str()).map_err(|_| "余额查询地址无效；禁止内联凭据")?;
    let client = client(15)?;
    let request = match method.to_ascii_uppercase().as_str() {
        "POST" => client.post(url).json(&json!({})),
        _ => client.get(url),
    };
    let request = auth_headers(request, ApiProtocol::OpenAiChat, key);
    let value = read_json(request.send().await.map_err(|error| network_error(&error))?).await?;
    let number = |value: &Value| value.as_f64().or_else(|| value.as_str().and_then(|text| text.parse::<f64>().ok()));
    let balance = ["balance", "total_balance", "remaining", "credit", "available"]
        .iter()
        .find_map(|key| number(&value[*key]))
        .or_else(|| value["data"].as_array().and_then(|rows| rows.iter().find_map(|row| ["balance", "total_balance", "remaining"].iter().find_map(|key| number(&row[*key])))));
    let currency = value["currency"].as_str().or_else(|| value["data"]["currency"].as_str()).map(str::to_string);
    let message = match balance {
        Some(balance) => format!("余额 {} {}", balance, currency.as_deref().unwrap_or("")),
        None => "余额接口返回成功，但未包含可识别的余额字段".into(),
    };
    Ok(BalanceReport { ok: true, status: 200, message, balance, currency })
}
/// Apply the provider rate card to a source-reported cost. Free-for-me wins;
/// package billing is treated as prepaid (no per-call charge).
pub fn apply_multipliers(cost: f64, price_multiplier: f64, recharge_discount: f64, free_for_me: bool, billing_mode: &str, time_multiplier: &str, minute_of_day: u32) -> f64 {
    if free_for_me || !cost.is_finite() || cost <= 0.0 {
        return 0.0;
    }
    if billing_mode == "package" {
        return 0.0;
    }
    let mut multiplier = price_multiplier.max(0.0);
    if multiplier == 0.0 {
        multiplier = 1.0;
    }
    let discount = recharge_discount.max(0.0);
    let discount = if discount == 0.0 { 1.0 } else { discount / 10.0 };
    let period = time_period_multiplier(time_multiplier, minute_of_day).unwrap_or(1.0);
    cost * multiplier * discount * period
}
pub fn time_period_multiplier(spec: &str, minute_of_day: u32) -> Option<f64> {
    for line in spec.lines() {
        let Some((window, multiplier)) = line.trim().split_once('=') else { continue };
        let Some((start, end)) = window.trim().split_once('-') else { continue };
        let parse = |text: &str| -> Option<u32> {
            let (hour, minute) = text.trim().split_once(':')?;
            Some(hour.parse::<u32>().ok()? * 60 + minute.parse::<u32>().ok()?)
        };
        let (Some(start), Some(end)) = (parse(start), parse(end)) else { continue };
        let Ok(multiplier) = multiplier.trim().parse::<f64>() else { continue };
        let in_window = if start <= end { minute_of_day >= start && minute_of_day < end } else { minute_of_day >= start || minute_of_day < end };
        if in_window {
            return Some(multiplier);
        }
    }
    None
}
pub fn parse_token_size(value: &str) -> Option<u64> {
    let text = value.trim();
    if text.is_empty() {
        return None;
    }
    let (number, multiplier) = if let Some(number) = text.strip_suffix(['K', 'k']) {
        (number, 1024u64)
    } else if let Some(number) = text.strip_suffix(['M', 'm']) {
        (number, 1024u64 * 1024)
    } else {
        (text, 1u64)
    };
    number.trim().parse::<u64>().ok().and_then(|number| number.checked_mul(multiplier))
}
pub fn per_model_context(spec: &str, model: &str) -> Option<u64> {
    for line in spec.lines() {
        let Some((name, value)) = line.trim().split_once('=') else { continue };
        if name.trim() == model {
            return parse_token_size(value);
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn custom_model_thinking_levels_family_and_source() {
        let (levels, default) = thinking_levels_for("deepseek-v4.1-flash-1214", None);
        assert_eq!(levels, ["none", "low", "high", "max"]);
        assert_eq!(default.as_deref(), Some("high"));
        let row = json!({"id":"deepseek-v4.1-flash-1214","reasoning_levels":["low","max"],"default_effort":"max"});
        let (levels, default) = thinking_levels_for("deepseek-v4.1-flash-1214", Some(&row));
        assert_eq!(levels, ["low", "max"]);
        assert_eq!(default.as_deref(), Some("max"));
        assert!(thinking_levels_for("unknown-model-xyz", None).0.is_empty());
        let body = openai_chat_body("deepseek-v4.1-flash-1214", vec![], Some("max"), &json!([]), false, 0);
        assert_eq!(body["reasoning_effort"], "max");
    }
    #[test]
    fn protocol_keys_roundtrip() {
        for protocol in ApiProtocol::all() {
            assert_eq!(ApiProtocol::parse(protocol.key()).unwrap(), protocol);
        }
        assert!(ApiProtocol::parse("unknown").is_err());
    }
    #[test]
    fn token_sizes_and_period_multipliers() {
        assert_eq!(parse_token_size("128K"), Some(131072));
        assert_eq!(parse_token_size("1M"), Some(1048576));
        assert_eq!(parse_token_size("8192"), Some(8192));
        assert_eq!(per_model_context("a=128K\nb=200K", "b"), Some(204800));
        let spec = "00:00-08:00=0.8\n08:00-24:00=1.2";
        assert_eq!(time_period_multiplier(spec, 60), Some(0.8));
        assert_eq!(time_period_multiplier(spec, 600), Some(1.2));
        assert_eq!(time_period_multiplier(spec, 24), Some(0.8));
        assert_eq!(time_period_multiplier("", 0), None);
    }
    #[test]
    fn rate_card_multipliers_and_free_mode() {
        assert!((apply_multipliers(10.0, 1.5, 8.0, false, "auto", "", 0) - 12.0).abs() < 1e-9);
        assert_eq!(apply_multipliers(10.0, 1.5, 8.0, true, "auto", "", 0), 0.0);
        assert_eq!(apply_multipliers(10.0, 1.5, 8.0, false, "package", "", 0), 0.0);
        assert!((apply_multipliers(10.0, 1.0, 10.0, false, "paygo", "00:00-24:00=0.5", 1) - 5.0).abs() < 1e-9);
    }
    #[test]
    fn catalogue_parsers_keep_source_fields() {
        let openai = json!({"data":[{"id":"a/b","display_name":"B","context_window":1000000,"max_output_tokens":128000,"owned_by":"a"}]});
        let models = parse_openai_models(&openai);
        assert_eq!(models[0].id, "a/b");
        assert_eq!(models[0].context_window, Some(1000000));
        assert_eq!(models[0].max_output, Some(128000));
        let anthropic = json!({"data":[{"id":"claude-x","display_name":"Claude X"}]});
        assert_eq!(parse_anthropic_models(&anthropic)[0].name, "Claude X");
        let gemini = json!({"models":[{"name":"models/gemini-x","displayName":"Gemini X","inputTokenLimit":1048576,"outputTokenLimit":65536}]});
        let models = parse_gemini_models(&gemini);
        assert_eq!(models[0].id, "gemini-x");
        assert_eq!(models[0].context_window, Some(1048576));
    }
    #[test]
    fn anthropic_and_gemini_bodies_carry_real_image_bytes() {
        let messages = vec![json!({"role":"user","content":[
            {"type":"text","text":"读图"},
            {"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]})];
        let anthropic = anthropic_body("m", messages.clone(), None, &json!([]), false, 0);
        assert_eq!(anthropic["messages"][0]["content"][1]["type"], "image");
        assert_eq!(anthropic["messages"][0]["content"][1]["source"]["media_type"], "image/png");
        assert_eq!(anthropic["messages"][0]["content"][1]["source"]["data"], "iVBORw0KGgo=");
        let gemini = gemini_body("m", messages, None, &json!([]), 0);
        assert_eq!(gemini["contents"][0]["parts"][1]["inlineData"]["mimeType"], "image/png");
        assert_eq!(gemini["contents"][0]["parts"][1]["inlineData"]["data"], "iVBORw0KGgo=");
    }
    #[test]
    fn responses_body_is_normalized_to_chat_tool_calls() {
        let body = json!({"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]},{"type":"function_call","call_id":"c1","name":"f","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}});
        let normalized = convert_responses_body(&body);
        assert_eq!(normalized["choices"][0]["message"]["content"], "hello");
        assert_eq!(normalized["choices"][0]["message"]["tool_calls"][0]["id"], "c1");
        assert_eq!(normalized["choices"][0]["finish_reason"], "tool_calls");
    }
    #[test]
    fn anthropic_and_gemini_bodies_convert_tools_and_roles() {
        let messages = vec![
            json!({"role":"system","content":"sys"}),
            json!({"role":"user","content":"hi"}),
            json!({"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"read","arguments":"{\"path\":\"x\"}"}}]}),
            json!({"role":"tool","tool_call_id":"t1","content":"ok"}),
        ];
        let body = anthropic_body("m", messages.clone(), None, &json!([]), true, 128);
        assert_eq!(body["system"], "sys");
        assert_eq!(body["messages"][1]["content"][0]["type"], "tool_use");
        assert_eq!(body["messages"][2]["content"][0]["type"], "tool_result");
        let body = gemini_body("m", messages, None, &json!([]), 128);
        assert_eq!(body["contents"][1]["role"], "model");
        assert_eq!(body["contents"][2]["parts"][0]["functionResponse"]["name"], "read");
    }
}
