//! Built-in browser tool contract and a real Chrome DevTools Protocol (CDP)
//! client. The desktop shell owns the WebView2 window; this module only speaks
//! CDP to the loopback debugging endpoint that window exposes.

use crate::connectors::Tool;
use crate::ws::WsStream;
use serde_json::{json, Value};
use std::path::Path;
use std::time::Duration;
use tokio::time::sleep;

pub const CONNECTOR_ID: &str = "browser";
const CONNECT_TIMEOUT_MS: u64 = 15_000;

fn tool(name: &str, description: &str, properties: Value, required: &[&str], risk: &str) -> Tool {
    let schema = json!({
        "type": "object",
        "properties": properties,
        "required": required,
        "additionalProperties": false
    });
    let annotations = match risk {
        "read" => json!({"readOnlyHint": true}),
        "write" => json!({"readOnlyHint": false, "destructiveHint": false}),
        _ => json!({"readOnlyHint": false, "destructiveHint": true}),
    };
    Tool { name: name.into(), description: description.into(), input_schema: schema, annotations }
}

pub fn tools() -> Vec<Tool> {
    vec![
        tool(
            "browser_open",
            "在内置浏览器窗口中打开一个真实网页（仅支持 http/https）",
            json!({"url": {"type": "string"}}),
            &["url"],
            "write",
        ),
        tool(
            "browser_read",
            "读取内置浏览器当前页面的标题与正文文本",
            json!({}),
            &[],
            "read",
        ),
        tool(
            "browser_snapshot",
            "读取当前页面并返回结构化快照：元素编号、标签、可访问名称与正文；遇到扫码/验证码/二次验证会返回 handoff=true 并停下",
            json!({}),
            &[],
            "read",
        ),
        tool(
            "browser_click",
            "点击内置浏览器页面元素：优先使用 browser_snapshot 返回的 snapshot_id，也可用 CSS 选择器",
            json!({"snapshot_id": {"type": "integer", "minimum": 1},"selector": {"type": "string"}}),
            &[],
            "write",
        ),
        tool(
            "browser_type",
            "点击并聚焦页面元素后输入文本",
            json!({"selector": {"type": "string"}, "text": {"type": "string"}}),
            &["selector", "text"],
            "write",
        ),
        tool(
            "browser_screenshot",
            "截取内置浏览器当前页面并保存 PNG 文件，返回真实文件路径",
            json!({}),
            &[],
            "read",
        ),
    ]
}

pub fn tool_by_name(name: &str) -> Option<Tool> {
    tools().into_iter().find(|tool| tool.name == name)
}

pub fn tool_risk(name: &str) -> &'static str {
    match name {
        "browser_read" | "browser_snapshot" | "browser_screenshot" => "read",
        _ => "write",
    }
}

#[derive(Clone, Debug)]
pub struct CdpTarget {
    pub id: String,
    pub url: String,
    pub ws_url: String,
}

pub async fn targets(port: u16) -> Result<Vec<CdpTarget>, String> {
    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(3))
        .build()
        .map_err(|_| "创建 CDP 客户端失败")?;
    let response = client
        .get(format!("http://127.0.0.1:{port}/json/list"))
        .send()
        .await
        .map_err(|_| "内置浏览器调试端口未就绪")?;
    let value: Value = response.json().await.map_err(|_| "CDP 目标列表不是 JSON")?;
    let mut result = Vec::new();
    if let Some(items) = value.as_array() {
        for item in items {
            if item["type"].as_str() != Some("page") {
                continue;
            }
            let Some(ws_url) = item["webSocketDebuggerUrl"].as_str() else { continue };
            result.push(CdpTarget {
                id: item["id"].as_str().unwrap_or_default().to_string(),
                url: item["url"].as_str().unwrap_or_default().to_string(),
                ws_url: ws_url.to_string(),
            });
        }
    }
    Ok(result)
}

pub async fn wait_target(port: u16, timeout_ms: u64) -> Result<CdpTarget, String> {
    let deadline = tokio::time::Instant::now() + Duration::from_millis(timeout_ms);
    loop {
        match targets(port).await {
            Ok(list) if !list.is_empty() => return Ok(list[0].clone()),
            _ => {}
        }
        if tokio::time::Instant::now() >= deadline {
            return Err("内置浏览器窗口未在限定时间内提供 CDP 页面目标".into());
        }
        sleep(Duration::from_millis(250)).await;
    }
}

pub struct CdpPage {
    ws: WsStream,
    next_id: u64,
}

impl CdpPage {
    pub async fn connect(port: u16) -> Result<Self, String> {
        let target = wait_target(port, CONNECT_TIMEOUT_MS).await?;
        let ws = WsStream::connect(&target.ws_url).await?;
        Ok(Self { ws, next_id: 0 })
    }

    pub async fn call(&mut self, method: &str, params: Value) -> Result<Value, String> {
        self.next_id += 1;
        let id = self.next_id;
        let message = json!({"id": id, "method": method, "params": params});
        self.ws.write_text(&message.to_string()).await?;
        loop {
            let text = self.ws.read_text().await?;
            let value: Value = serde_json::from_str(&text).map_err(|_| "CDP 响应不是 JSON")?;
            if value["id"].as_u64() != Some(id) {
                continue;
            }
            if let Some(error) = value.get("error") {
                return Err(format!("CDP {method} 失败：{error}"));
            }
            return Ok(value.get("result").cloned().unwrap_or(Value::Null));
        }
    }

    pub async fn evaluate(&mut self, expression: &str) -> Result<Value, String> {
        let result = self
            .call(
                "Runtime.evaluate",
                json!({"expression": expression, "returnByValue": true, "awaitPromise": true, "userGesture": true}),
            )
            .await?;
        if let Some(exception) = result.get("exceptionDetails") {
            return Err(format!("页面脚本执行失败：{exception}"));
        }
        Ok(result.get("result").and_then(|value| value.get("value")).cloned().unwrap_or(Value::Null))
    }

    pub async fn wait_ready(&mut self) -> Result<Value, String> {
        let deadline = tokio::time::Instant::now() + Duration::from_secs(20);
        let mut last: Value;
        loop {
            match self
                .evaluate("(() => ({ready: document.readyState, title: document.title, url: location.href, text: (document.body ? document.body.innerText : '').slice(0, 64)}))()")
                .await
            {
                Ok(value) => {
                    last = value.clone();
                    if value["ready"].as_str() == Some("complete") || value["ready"].as_str() == Some("interactive") {
                        return Ok(value);
                    }
                }
                Err(error) => last = json!({"error": error}),
            }
            if tokio::time::Instant::now() >= deadline {
                return Err(format!("页面加载超时：{last}"));
            }
            sleep(Duration::from_millis(200)).await;
        }
    }

    pub async fn navigate(&mut self, url: &str) -> Result<Value, String> {
        let result = self.call("Page.navigate", json!({"url": url})).await?;
        if let Some(error) = result.get("errorText").and_then(Value::as_str) {
            return Err(format!("打开页面失败：{error}"));
        }
        self.wait_ready().await
    }
}

pub async fn read_page(port: u16) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let value = page
        .evaluate("(() => ({title: document.title, url: location.href, text: (document.body ? document.body.innerText : '').slice(0, 262144)}))()")
        .await?;
    Ok(value)
}

pub async fn navigate(port: u16, url: &str) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let ready = page.navigate(url).await?;
    let after = page
        .evaluate("(() => ({title: document.title, url: location.href, text: (document.body ? document.body.innerText : '').slice(0, 262144)}))()")
        .await?;
    Ok(json!({"ready": ready, "title": after["title"], "url": after["url"], "text": after["text"]}))
}

pub async fn click(port: u16, selector: &str) -> Result<Value, String> {
    let selector_json = serde_json::to_string(selector).map_err(|_| "选择器编码失败")?;
    let mut page = CdpPage::connect(port).await?;
    let rect = page
        .evaluate(&format!(
            "(() => {{ const el = document.querySelector({selector_json}); if (!el) return {{ok:false,error:'未找到元素'}}; el.scrollIntoView({{block:'center',inline:'center'}}); const r = el.getBoundingClientRect(); return {{ok:true,x:r.x + r.width/2,y:r.y + r.height/2,tag:el.tagName,label:(el.innerText||el.value||'').slice(0,120)}}; }})()"
        ))
        .await?;
    if rect["ok"].as_bool() != Some(true) {
        return Err(rect["error"].as_str().unwrap_or("未找到点击目标").to_string());
    }
    let x = rect["x"].as_f64().unwrap_or(0.0);
    let y = rect["y"].as_f64().unwrap_or(0.0);
    page.call("Input.dispatchMouseEvent", json!({"type":"mouseMoved","x":x,"y":y})).await?;
    page.call("Input.dispatchMouseEvent", json!({"type":"mousePressed","x":x,"y":y,"button":"left","clickCount":1})).await?;
    page.call("Input.dispatchMouseEvent", json!({"type":"mouseReleased","x":x,"y":y,"button":"left","clickCount":1})).await?;
    Ok(json!({"ok": true, "tag": rect["tag"], "label": rect["label"], "x": x, "y": y}))
}

pub async fn type_text(port: u16, selector: &str, text: &str) -> Result<Value, String> {
    let selector_json = serde_json::to_string(selector).map_err(|_| "选择器编码失败")?;
    let text_json = serde_json::to_string(text).map_err(|_| "文本编码失败")?;
    let mut page = CdpPage::connect(port).await?;
    let focused = page
        .evaluate(&format!(
            "(() => {{ const el = document.querySelector({selector_json}); if (!el) return {{ok:false,error:'未找到元素'}}; el.scrollIntoView({{block:'center'}}); el.focus(); if ('value' in el) {{ el.value = ''; el.dispatchEvent(new Event('input', {{bubbles:true}})); }} return {{ok:true,tag:el.tagName}}; }})()"
        ))
        .await?;
    if focused["ok"].as_bool() != Some(true) {
        return Err(focused["error"].as_str().unwrap_or("未找到输入目标").to_string());
    }
    page.call("Input.insertText", json!({"text": text})).await?;
    page.evaluate(&format!(
        "(() => {{ const el = document.querySelector({selector_json}); if (el && el.tagName === 'INPUT' || el && el.tagName === 'TEXTAREA') el.dispatchEvent(new Event('change', {{bubbles:true}})); const value = el ? (el.value || '') : ''; return {{ok:true,value:value,text:{text_json}}}; }})()"
    ))
    .await?;
    Ok(json!({"ok": true, "tag": focused["tag"], "text": text}))
}

pub async fn screenshot(port: u16, path: &Path) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let result = page
        .call("Page.captureScreenshot", json!({"format":"png","fromSurface":true,"captureBeyondViewport":false}))
        .await?;
    let data = result["data"].as_str().ok_or("截图未返回数据")?;
    use base64::{engine::general_purpose::STANDARD, Engine};
    let bytes = STANDARD.decode(data).map_err(|_| "截图 Base64 解码失败")?;
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent).map_err(|_| "无法创建截图目录")?;
    }
    std::fs::write(path, &bytes).map_err(|_| "无法写入截图文件")?;
    Ok(json!({"path": path.display().to_string(), "bytes": bytes.len()}))
}

// ---------- B36–B39：面板导航、页内查找、Snapshot ----------
pub async fn navigation_state(port: u16) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let history = page.call("Page.getNavigationHistory", json!({})).await?;
    let current = history["currentIndex"].as_i64().unwrap_or(0);
    Ok(json!({
        "current": current,
        "can_back": current > 0,
        "can_forward": current + 1 < history["entries"].as_array().map(|rows| rows.len() as i64).unwrap_or(0),
        "entries": history["entries"]
    }))
}

pub async fn go_back(port: u16) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let history = page.call("Page.getNavigationHistory", json!({})).await?;
    let current = history["currentIndex"].as_i64().unwrap_or(0);
    if current <= 0 {
        return Ok(json!({"ok": false, "reason": "已经是最早一页"}));
    }
    let entry_id = history["entries"][(current - 1) as usize]["id"].as_i64().ok_or("历史记录缺少条目")?;
    page.call("Page.navigateToHistoryEntry", json!({"entryId": entry_id})).await?;
    let after = page.wait_ready().await?;
    Ok(json!({"ok": true, "title": after["title"], "url": after["url"]}))
}

pub async fn go_forward(port: u16) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    let history = page.call("Page.getNavigationHistory", json!({})).await?;
    let current = history["currentIndex"].as_i64().unwrap_or(0);
    let total = history["entries"].as_array().map(|rows| rows.len() as i64).unwrap_or(0);
    if current + 1 >= total {
        return Ok(json!({"ok": false, "reason": "已经是最新一页"}));
    }
    let entry_id = history["entries"][(current + 1) as usize]["id"].as_i64().ok_or("历史记录缺少条目")?;
    page.call("Page.navigateToHistoryEntry", json!({"entryId": entry_id})).await?;
    let after = page.wait_ready().await?;
    Ok(json!({"ok": true, "title": after["title"], "url": after["url"]}))
}

pub async fn reload(port: u16, ignore_cache: bool) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    page.call("Page.reload", json!({"ignoreCache": ignore_cache})).await?;
    let after = page.wait_ready().await?;
    Ok(json!({"ok": true, "title": after["title"], "url": after["url"]}))
}

pub async fn stop_loading(port: u16) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    page.call("Page.stopLoading", json!({})).await?;
    Ok(json!({"ok": true}))
}

pub async fn evaluate(port: u16, expression: &str) -> Result<Value, String> {
    let mut page = CdpPage::connect(port).await?;
    page.evaluate(expression).await
}
/// B36 地址栏规则：URL 直达；非 URL 关键词走 Bing 干净搜索页（不是 Bing 主页）。
pub fn resolve_address(input: &str) -> String {
    let value = input.trim();
    if value.is_empty() {
        return String::new();
    }
    if value.starts_with("http://") || value.starts_with("https://") {
        return value.to_string();
    }
    let looks_like_domain = !value.contains(char::is_whitespace)
        && value.contains('.')
        && value.rsplit('.').next().map(|tail| tail.len() >= 2 && tail.chars().all(|ch| ch.is_ascii_alphabetic())).unwrap_or(false);
    if looks_like_domain {
        format!("https://{value}")
    } else {
        format!("https://www.bing.com/search?q={}", urlencoding(value))
    }
}

pub fn display_host(url: &str) -> String {
    let without_scheme = url.split("://").nth(1).unwrap_or(url);
    without_scheme.split(['/', '?', '#']).next().unwrap_or(without_scheme).trim_start_matches("www.").to_string()
}

fn urlencoding(value: &str) -> String {
    let mut out = String::new();
    for byte in value.as_bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'.' | b'_' | b'~' => out.push(*byte as char),
            b' ' => out.push_str("%20"),
            _ => out.push_str(&format!("%{byte:02X}")),
        }
    }
    out
}

#[cfg(test)]
mod resolve_tests {
    use super::{display_host, resolve_address};
    #[test]
    fn address_bar_rules_are_real_and_bing_is_clean_search() {
        assert_eq!(resolve_address("https://example.com/a?b=1"), "https://example.com/a?b=1");
        assert_eq!(resolve_address("example.com"), "https://example.com");
        assert_eq!(resolve_address("研伴 浏览器 测试"), "https://www.bing.com/search?q=%E7%A0%94%E4%BC%B4%20%E6%B5%8F%E8%A7%88%E5%99%A8%20%E6%B5%8B%E8%AF%95");
        assert!(!resolve_address("天气").contains("bing.com/?"), "关键词必须走 /search 而不是主页");
        assert_eq!(display_host("https://www.example.com/x"), "example.com");
    }
}