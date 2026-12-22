//! Bounded incremental model events, public errors and portable reply state.
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::BTreeMap;

pub const RESPONSE_LIMIT: usize = 4 * 1024 * 1024;
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Generation {
    pub attempt: u64,
    pub status: String,
    pub text: String,
    pub reasoning: String,
    pub message_index: Option<usize>,
    pub sequence: u64,
}
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ContextState { pub before: usize, pub summary: String }
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ContextUsage {
    pub estimated_tokens: usize,
    pub source: String,
    pub capacity: Option<usize>,
    pub compressed_messages: usize,
    pub recommend_compression: bool,
}

/// Five-category context accounting used by the composer ring and the 278px
/// context panel. One Chinese character is treated as one token (conservative).
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct ContextBreakdown {
    pub system_tokens: usize,
    pub tools_tokens: usize,
    pub conversation_tokens: usize,
    pub connectors_tokens: usize,
    pub skills_tokens: usize,
    pub total_tokens: usize,
    pub window_tokens: Option<usize>,
    pub extended: bool,
    pub extended_available: bool,
    pub compacted_summary: String,
    pub compacted_count: usize,
    pub recommend_compression: bool,
}
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Failure {
    pub category: String,
    pub title: String,
    pub message: String,
    pub retryable: bool,
    pub suggestion: String,
    pub retry_after_seconds: Option<u64>,
}
impl Failure {
    pub fn classify(status: Option<u16>, detail: &str) -> Self {
        if let Some(encoded) = detail.strip_prefix("yb-error:").filter(|_|status.is_none()) {
            if let Ok(value) = serde_json::from_str(encoded) { return value; }
        }
        let lower = detail.to_lowercase();
        let has = |words: &[&str]| words.iter().any(|w| lower.contains(w));
        let (category, title, message, retryable, suggestion) = if detail.contains("隐私脱敏失败") {
            ("redaction", "隐私脱敏失败", "隐私脱敏失败，已拦截发送。", false, "本机脱敏引擎不可用，已阻止请求发出；请重启应用后重试。")
        } else if has(&["session limit", "conversation limit", "context_length", "context window", "会话上限", "上下文超", "maximum context"]) {
            ("session_limit", "会话已达上限", "当前会话或上下文超过来源限制。", true, "先压缩上下文，或新建对话；也可在模型选择器切换已配置通道。")
        } else if has(&["quota", "insufficient", "credit", "balance", "billing", "额度", "余额"]) {
            ("quota", "额度不足", "当前通道可用额度不足。", true, "在来源账户检查额度，或在模型选择器切换其他已配置通道后重试。")
        } else if status == Some(429) || has(&["rate_limit", "rate limit", "限流"]) {
            ("rate_limit", "请求受限", "来源暂时限制请求频率。", true, "等待重置后重试，或在模型选择器切换已配置通道。")
        } else if matches!(status, Some(400 | 401 | 403 | 404 | 422)) || has(&["配置", "授权", "密钥", "等级", "模型不存在", "未导入", "not configured"]) {
            ("configuration", "需要检查配置", "模型、权限或通道配置未满足请求条件。", true, "打开设置检查地址、模型与授权，重新探测后重试；不会自动切换通道。")
        } else if status.is_some_and(|s| s >= 500) || has(&["timeout", "超时", "超过", "网络", "连接", "stream", "响应流", "读取响应", "未完成", "请求失败", "transport", "tls"]) {
            ("network", "网络或服务异常", "请求中断或超时，已收到的回复保留。", true, "检查网络后重试，或切换已配置通道；超时不会当作成功。")
        } else {
            ("unknown", "回复未完成", "请求未能完成，已收到的回复保留。", true, "重试本轮；持续失败时检查连接器或通道配置。")
        };
        Self { category: category.into(), title: title.into(), message: message.into(), retryable, suggestion: suggestion.into(), retry_after_seconds: None }
    }
    pub fn encoded(&self) -> String { format!("yb-error:{}", serde_json::to_string(self).unwrap_or_default()) }
}
#[derive(Clone, Debug, Default)]
pub struct Delta { pub text: String, pub reasoning: String }
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Protocol { Responses, Chat }
pub struct Decoder {
    protocol: Protocol, pending: Vec<u8>, total: usize,
    pub text: String, pub reasoning: String,
    body: Option<Value>, calls: BTreeMap<u64, Value>, usage: Value, terminal: bool,
}
impl Decoder {
    pub fn new(protocol: Protocol) -> Self { Self { protocol, pending: vec![], total: 0, text: String::new(), reasoning: String::new(), body: None, calls: BTreeMap::new(), usage: Value::Null, terminal: false } }
    pub fn feed(&mut self, bytes: &[u8], mut publish: impl FnMut(Delta) -> Result<(), String>) -> Result<(), String> {
        self.total += bytes.len();
        if self.total > RESPONSE_LIMIT { return Err("模型响应超过4MiB上限".into()); }
        self.pending.extend_from_slice(bytes);
        loop {
            let Some((at, width)) = [self.pending.windows(2).position(|w| w == b"\n\n").map(|n|(n,2)),self.pending.windows(4).position(|w|w==b"\r\n\r\n").map(|n|(n,4))].into_iter().flatten().min_by_key(|v|v.0) else { break; };
            let event = self.pending.drain(..at+width).collect::<Vec<_>>();
            let event = std::str::from_utf8(&event).map_err(|_|"模型流不是有效UTF-8")?;
            let data = event.lines().filter_map(|l| l.strip_prefix("data:")).map(str::trim_start).collect::<Vec<_>>().join("\n");
            if data.is_empty() || data == "[DONE]" { continue; }
            let v: Value = serde_json::from_str(&data).map_err(|_|"模型流JSON无效")?;
            let mut d = Delta::default();
            if self.protocol == Protocol::Responses {
                match v["type"].as_str().unwrap_or("") {
                    "response.output_text.delta" => d.text = v["delta"].as_str().unwrap_or("").into(),
                    "response.reasoning_summary_text.delta" | "response.reasoning_text.delta" => d.reasoning = v["delta"].as_str().unwrap_or("").into(),
                    "response.completed" => { self.terminal = true; self.body = Some(v["response"].clone()); },
                    "response.failed" | "response.incomplete" | "error" => return Err(Failure::classify(None, &v.to_string()).encoded()),
                    _ => {}
                }
            } else {
                if v.get("error").is_some() { return Err(Failure::classify(None, &v.to_string()).encoded()); }
                if !v["usage"].is_null() { self.usage = v["usage"].clone(); }
                let choice = &v["choices"][0]; let delta = &choice["delta"];
                d.text = delta["content"].as_str().unwrap_or("").into();
                d.reasoning = delta["reasoning_content"].as_str().or_else(||delta["reasoning"].as_str()).unwrap_or("").into();
                if let Some(calls) = delta["tool_calls"].as_array() { for call in calls {
                    let index=call["index"].as_u64().ok_or("工具流缺少索引")?;
                    if index >= 16 { return Err("单轮工具调用超过16个".into()); }
                    let item=self.calls.entry(index).or_insert_with(||json!({"id":"","type":"function","function":{"name":"","arguments":""}}));
                    for (target,source) in [("/id","/id"),("/function/name","/function/name"),("/function/arguments","/function/arguments")] {
                        if let Some(s)=call.pointer(source).and_then(Value::as_str) { let value=item.pointer_mut(target).unwrap(); *value=format!("{}{s}",value.as_str().unwrap_or("")).into(); }
                    }
                }}
                if let Some(reason)=choice["finish_reason"].as_str() {
                    if !["stop","tool_calls"].contains(&reason) { return Err(Failure::classify(None,"响应未完成").encoded()); }
                    self.terminal=true;
                }
            }
            if !d.text.is_empty() || !d.reasoning.is_empty() {
                self.text.push_str(&d.text); self.reasoning.push_str(&d.reasoning); publish(d)?;
            }
        }
        Ok(())
    }
    pub fn finish(self) -> Result<Value, String> {
        if !self.terminal || !self.pending.iter().all(u8::is_ascii_whitespace) { return Err("模型响应流在完成前结束，请重试".into()); }
        if self.protocol == Protocol::Responses { self.body.ok_or("模型缺少完成事件".into()) } else {
            Ok(json!({"choices":[{"message":{"role":"assistant","content":self.text,"tool_calls":self.calls.into_values().collect::<Vec<_>>(),"reasoning_content":self.reasoning}}],"usage":self.usage}))
        }
    }
}
pub async fn read_response(mut response: reqwest::Response, protocol: Protocol, mut publish: impl FnMut(Delta)->Result<(),String>) -> Result<Value,String> {
    let status=response.status();
    if !status.is_success() {
        let retry=response.headers().get("retry-after").and_then(|s|s.to_str().ok()).and_then(|s|s.parse::<u64>().ok());
        let mut bytes=vec![];
        while let Some(chunk)=response.chunk().await.map_err(|_|"读取响应失败")? { if bytes.len()+chunk.len()>RESPONSE_LIMIT { break; } bytes.extend_from_slice(&chunk); }
        let mut error=Failure::classify(Some(status.as_u16()), &String::from_utf8_lossy(&bytes)); error.retry_after_seconds=retry; return Err(error.encoded());
    }
    let streaming=response.headers().get("content-type").and_then(|s|s.to_str().ok()).is_some_and(|s|s.starts_with("text/event-stream"));
    let mut decoder=Decoder::new(protocol);let mut bytes=vec![];
    while let Some(chunk)=response.chunk().await.map_err(|_|"读取响应流失败，已保留部分回复")? {
        if streaming { decoder.feed(&chunk, &mut publish)?; } else { if bytes.len()+chunk.len()>RESPONSE_LIMIT{return Err("模型响应超过4MiB上限".into());}bytes.extend_from_slice(&chunk); }
    }
    if streaming { decoder.finish() } else {
        let value:Value=serde_json::from_slice(&bytes).map_err(|_|"模型返回不是有效JSON")?;
        let text=if protocol==Protocol::Responses {crate::tool_loop::text(&value).unwrap_or_default()}else{value["choices"][0]["message"]["content"].as_str().unwrap_or("").into()};
        publish(Delta{text,reasoning:if protocol==Protocol::Chat{value["choices"][0]["message"]["reasoning_content"].as_str().unwrap_or("").into()}else{String::new()}})?;Ok(value)
    }
}
