//! Provider icon discovery in the spirit of yetone/magpie `internal/provider/favicon.go`
//! (`FaviconFor`), independently rewritten in Rust.
//!
//! Order of attempts:
//! 1. new-api / one-api panel `/api/status` logo (stock panel logo ignored);
//! 2. for the Base URL host and each parent domain (api.deepseek.com -> deepseek.com):
//!    homepage `<link rel="icon"/apple-touch-icon>` (SVG first, smallest size >= 64),
//!    then `/favicon.ico`;
//! 3. a deterministic name-initial colour tile so the caller never dead-ends.
//!
//! See `docs/MAGPIE-NOTICE.md` and `THIRD-PARTY-LICENSES.md` for the MIT notice.

use base64::{engine::general_purpose::STANDARD, Engine};
use regex::Regex;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::sync::OnceLock;
use std::time::{Duration, Instant};

pub const ICON_MAX_BYTES: usize = 512 * 1024;
pub const PAGE_MAX_BYTES: usize = 1024 * 1024;
const REQUEST_TIMEOUT: Duration = Duration::from_secs(6);
const TOTAL_BUDGET: Duration = Duration::from_secs(20);
const TILE_COLORS: [&str; 12] = [
    "#3D5A80", "#2F7A63", "#7A5AA6", "#B45F3C", "#2E6F9E", "#8A6D1F",
    "#A64D6B", "#4B6B8A", "#3C7A89", "#6A5ACD", "#2F855A", "#9B4F96",
];
const TWO_PART_SUFFIXES: [&str; 12] = [
    "com.cn", "net.cn", "org.cn", "gov.cn", "com.hk", "com.tw",
    "com.au", "co.uk", "co.jp", "co.kr", "com.sg", "com.br",
];

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct IconResult {
    /// Always present: either a fetched image data URL or a generated SVG tile.
    pub data_url: String,
    /// link / favicon / panel-logo / user-url / tile
    pub source: String,
    pub content_type: String,
    pub is_tile: bool,
    pub letter: String,
    pub color: String,
    pub message: String,
    #[serde(default)]
    pub tried: Vec<String>,
    #[serde(default)]
    pub resolved_url: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct IconLink {
    pub url: String,
    pub is_svg: bool,
    pub size: Option<u32>,
    pub rel: String,
}

fn link_tag_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"(?is)<link\b[^>]*>").expect("link regex"))
}

fn attr_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r#"(?is)([a-zA-Z_:][a-zA-Z0-9_:.\-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))"#).expect("attr regex")
    })
}

fn html_unescape(value: &str) -> String {
    value
        .replace("&amp;", "&")
        .replace("&quot;", "\"")
        .replace("&#39;", "'")
        .replace("&lt;", "<")
        .replace("&gt;", ">")
}

fn parse_attrs(tag: &str) -> HashMap<String, String> {
    let mut attrs = HashMap::new();
    for capture in attr_re().captures_iter(tag) {
        let key = capture[1].to_ascii_lowercase();
        let value = capture
            .get(2)
            .or_else(|| capture.get(3))
            .or_else(|| capture.get(4))
            .map(|m| html_unescape(m.as_str()))
            .unwrap_or_default();
        attrs.insert(key, value);
    }
    attrs
}

fn parse_sizes(value: &str) -> Option<u32> {
    let mut best: Option<u32> = None;
    for token in value.split_whitespace() {
        if token.eq_ignore_ascii_case("any") {
            continue;
        }
        let lower = token.to_ascii_lowercase();
        let Some((width, height)) = lower.split_once('x') else { continue };
        let Ok(width) = width.parse::<u32>() else { continue };
        let Ok(height) = height.parse::<u32>() else { continue };
        let edge = width.max(height);
        if edge > 0 {
            best = Some(best.map_or(edge, |current| current.max(edge)));
        }
    }
    best
}

fn is_icon_rel(rel: &str) -> bool {
    rel.split_whitespace().any(|token| {
        let token = token.to_ascii_lowercase();
        token == "icon" || token.starts_with("apple-touch-icon") || token == "mask-icon"
    })
}

/// Extract homepage icon link candidates, resolved against the page URL.
pub fn parse_icon_links(html: &str, page_url: &reqwest::Url) -> Vec<IconLink> {
    let mut links: Vec<IconLink> = Vec::new();
    for found in link_tag_re().find_iter(html) {
        let attrs = parse_attrs(found.as_str());
        let rel = attrs.get("rel").cloned().unwrap_or_default();
        if !is_icon_rel(&rel) {
            continue;
        }
        let Some(href) = attrs.get("href").map(|value| value.trim()).filter(|value| !value.is_empty()) else { continue };
        let lower = href.to_ascii_lowercase();
        if lower.starts_with("data:") || lower.starts_with("javascript:") {
            continue;
        }
        let Ok(mut resolved) = page_url.join(href) else { continue };
        if resolved.scheme() != "http" && resolved.scheme() != "https" {
            continue;
        }
        resolved.set_fragment(None);
        let path = lower.split(['?', '#']).next().unwrap_or("");
        let type_svg = attrs.get("type").is_some_and(|value| value.to_ascii_lowercase().contains("svg"));
        let is_svg = type_svg || path.ends_with(".svg");
        if links.iter().any(|existing| existing.url == resolved.as_str()) {
            continue;
        }
        links.push(IconLink {
            url: resolved.to_string(),
            is_svg,
            size: attrs.get("sizes").and_then(|value| parse_sizes(value)),
            rel,
        });
    }
    links
}

/// SVG first; among sized icons the smallest >= 64; otherwise largest / first.
pub fn choose_icon_link(links: &[IconLink]) -> Option<&IconLink> {
    let svgs: Vec<&IconLink> = links.iter().filter(|link| link.is_svg).collect();
    if !svgs.is_empty() {
        if let Some(best) = svgs.iter().filter(|link| link.size.is_some_and(|size| size >= 64)).min_by_key(|link| link.size.unwrap()) {
            return Some(*best);
        }
        return Some(svgs[0]);
    }
    if let Some(best) = links.iter().filter(|link| link.size.is_some_and(|size| size >= 64)).min_by_key(|link| link.size.unwrap()) {
        return Some(best);
    }
    if let Some(best) = links.iter().filter(|link| link.size.is_some()).max_by_key(|link| link.size.unwrap()) {
        return Some(best);
    }
    links.first()
}

/// Progressive host candidates: `api.deepseek.com` -> `["api.deepseek.com", "deepseek.com"]`.
pub fn host_candidates(host: &str) -> Vec<String> {
    let host = host.trim().trim_matches('.').to_ascii_lowercase();
    if host.is_empty() {
        return Vec::new();
    }
    if host.parse::<std::net::IpAddr>().is_ok() || host == "localhost" || !host.contains('.') {
        return vec![host];
    }
    let labels: Vec<&str> = host.split('.').filter(|label| !label.is_empty()).collect();
    if labels.len() <= 2 {
        return vec![host];
    }
    let last_two = format!("{}.{}", labels[labels.len() - 2], labels[labels.len() - 1]);
    let suffix_labels = if TWO_PART_SUFFIXES.contains(&last_two.as_str()) { 2 } else { 1 };
    let min_labels = suffix_labels + 1;
    let mut out = Vec::new();
    if labels.len() < min_labels {
        return vec![host];
    }
    for start in 0..=labels.len() - min_labels {
        let candidate = labels[start..].join(".");
        if !out.contains(&candidate) {
            out.push(candidate);
        }
    }
    out
}

/// Origin URLs for the Base URL host and each stripped parent host.
pub fn candidate_origins(parsed: &reqwest::Url) -> Vec<reqwest::Url> {
    let Some(host) = parsed.host_str() else { return Vec::new() };
    let mut out = Vec::new();
    for candidate in host_candidates(host) {
        let mut url = parsed.clone();
        if url.set_host(Some(&candidate)).is_err() {
            continue;
        }
        url.set_path("/");
        url.set_query(None);
        url.set_fragment(None);
        if !out.iter().any(|existing: &reqwest::Url| existing.as_str() == url.as_str()) {
            out.push(url);
        }
    }
    out
}

fn normalize_url(raw: &str) -> Option<reqwest::Url> {
    let raw = raw.trim();
    if raw.is_empty() {
        return None;
    }
    let candidate = if raw.starts_with("//") {
        format!("https:{raw}")
    } else if raw.contains("://") {
        raw.to_string()
    } else {
        format!("https://{raw}")
    };
    let parsed = reqwest::Url::parse(&candidate).ok()?;
    if parsed.scheme() == "http" || parsed.scheme() == "https" {
        Some(parsed)
    } else {
        None
    }
}

fn is_image_path(url: &reqwest::Url) -> bool {
    let path = url.path().to_ascii_lowercase();
    [".ico", ".png", ".svg", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp"]
        .iter()
        .any(|extension| path.ends_with(extension))
}

fn sniff_image_mime(bytes: &[u8]) -> Option<&'static str> {
    if bytes.starts_with(b"\x89PNG\r\n\x1a\n") {
        return Some("image/png");
    }
    if bytes.starts_with(b"\x00\x00\x01\x00") {
        return Some("image/x-icon");
    }
    if bytes.starts_with(b"\xFF\xD8\xFF") {
        return Some("image/jpeg");
    }
    if bytes.starts_with(b"GIF87a") || bytes.starts_with(b"GIF89a") {
        return Some("image/gif");
    }
    if bytes.len() >= 12 && &bytes[0..4] == b"RIFF" && &bytes[8..12] == b"WEBP" {
        return Some("image/webp");
    }
    if bytes.starts_with(b"BM") {
        return Some("image/bmp");
    }
    let text = String::from_utf8_lossy(&bytes[..bytes.len().min(4096)]);
    let text = text.trim_start_matches('\u{feff}').trim_start();
    let head = text.get(..text.len().min(512)).unwrap_or(text).to_ascii_lowercase();
    if (head.starts_with("<svg") || head.starts_with("<?xml")) && head.contains("<svg") {
        return Some("image/svg+xml");
    }
    None
}

fn accepted_image_mime(content_type: &str, bytes: &[u8]) -> Option<String> {
    if bytes.is_empty() || bytes.len() > ICON_MAX_BYTES {
        return None;
    }
    let head = String::from_utf8_lossy(&bytes[..bytes.len().min(512)]).to_ascii_lowercase();
    if head.trim_start().starts_with("<!doctype html") || head.trim_start().starts_with("<html") {
        return None;
    }
    let declared = content_type.split(';').next().unwrap_or("").trim().to_ascii_lowercase();
    let normalized = match declared.as_str() {
        "image/ico" | "image/vnd.microsoft.icon" | "image/x-icon" => "image/x-icon",
        "image/jpg" => "image/jpeg",
        other => other,
    };
    const ALLOWED: [&str; 11] = [
        "image/png", "image/x-icon", "image/svg+xml", "image/jpeg", "image/gif",
        "image/webp", "image/avif", "image/bmp", "image/tiff", "image/vnd.microsoft.icon", "image/ico",
    ];
    if declared.starts_with("image/") && ALLOWED.contains(&normalized) {
        return Some(normalized.to_string());
    }
    sniff_image_mime(bytes).map(str::to_string)
}

fn tile_letter(name: &str, fallback_host: &str) -> String {
    let clean_name = name.trim();
    let source = if clean_name.is_empty() { fallback_host.trim() } else { clean_name };
    let first = source.chars().find(|ch| !ch.is_whitespace()).unwrap_or('?');
    let upper: String = first.to_uppercase().collect();
    let trimmed = upper.trim();
    if trimmed.is_empty() {
        "?".into()
    } else {
        trimmed.chars().next().unwrap_or('?').to_string()
    }
}

fn tile_color(seed: &str) -> &'static str {
    let mut hash: u32 = 0x811c9dc5;
    for byte in seed.trim().to_lowercase().bytes() {
        hash ^= byte as u32;
        hash = hash.wrapping_mul(0x0100_0193);
    }
    TILE_COLORS[(hash as usize) % TILE_COLORS.len()]
}

fn xml_escape(value: &str) -> String {
    value
        .replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
        .replace('"', "&quot;")
        .replace('\'', "&apos;")
}

fn tile_svg(letter: &str, color: &str) -> String {
    format!(
        r##"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64"><rect width="64" height="64" rx="14" fill="{color}"/><text x="32" y="43" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="32" font-weight="600" fill="#ffffff">{letter}</text></svg>"##,
        color = color,
        letter = xml_escape(letter)
    )
}

/// Deterministic coloured initial tile (always succeeds).
pub fn tile_result(name: &str, fallback_host: &str, message: &str, tried: Vec<String>) -> IconResult {
    let seed = if name.trim().is_empty() { fallback_host.trim() } else { name.trim() };
    let letter = tile_letter(name, fallback_host);
    let color = tile_color(if seed.is_empty() { "yanban" } else { seed });
    let data_url = format!("data:image/svg+xml;base64,{}", STANDARD.encode(tile_svg(&letter, color).as_bytes()));
    IconResult {
        data_url,
        source: "tile".into(),
        content_type: "image/svg+xml".into(),
        is_tile: true,
        letter,
        color: color.to_string(),
        message: message.into(),
        tried,
        resolved_url: None,
    }
}

fn image_result(data_url: String, source: &str, content_type: String, resolved_url: Option<String>, name: &str, host: &str, message: &str, tried: Vec<String>) -> IconResult {
    let seed = if name.trim().is_empty() { host.trim() } else { name.trim() };
    let letter = tile_letter(name, host);
    let color = tile_color(if seed.is_empty() { "yanban" } else { seed });
    IconResult {
        data_url,
        source: source.into(),
        content_type,
        is_tile: false,
        letter,
        color: color.to_string(),
        message: message.into(),
        tried,
        resolved_url,
    }
}

fn build_client() -> Option<reqwest::Client> {
    crate::productivity::network(reqwest::Client::builder())
        .connect_timeout(Duration::from_secs(4))
        .timeout(REQUEST_TIMEOUT)
        .redirect(reqwest::redirect::Policy::limited(8))
        .build()
        .ok()
}

struct Fetched {
    content_type: String,
    bytes: Vec<u8>,
    final_url: String,
}

async fn fetch_capped(client: &reqwest::Client, url: &str, max_bytes: usize, deadline: Instant) -> Result<Fetched, String> {
    let now = Instant::now();
    if now >= deadline {
        return Err("总超时".into());
    }
    let remaining = deadline.saturating_duration_since(now).min(REQUEST_TIMEOUT);
    if remaining.is_zero() {
        return Err("总超时".into());
    }
    let response = client.get(url).timeout(remaining).send().await.map_err(|error| if error.is_timeout() { "超时".to_string() } else { "网络错误".to_string() })?;
    let status = response.status();
    let final_url = response.url().to_string();
    let content_type = response
        .headers()
        .get("content-type")
        .and_then(|value| value.to_str().ok())
        .unwrap_or("")
        .to_ascii_lowercase();
    if !status.is_success() {
        return Err(format!("HTTP {}", status.as_u16()));
    }
    if let Some(length) = response.content_length() {
        if length > max_bytes as u64 {
            return Err("超过大小上限".into());
        }
    }
    let mut response = response;
    let mut bytes = Vec::new();
    while let Some(chunk) = response.chunk().await.map_err(|error| if error.is_timeout() { "读取超时".to_string() } else { "读取失败".to_string() })? {
        if bytes.len() + chunk.len() > max_bytes {
            return Err("超过大小上限".into());
        }
        bytes.extend_from_slice(&chunk);
    }
    Ok(Fetched { content_type, bytes, final_url })
}

fn note_try(tried: &mut Vec<String>, url: &str, reason: &str) {
    if tried.len() < 48 {
        tried.push(format!("{url} -> {reason}"));
    }
}

async fn try_download_icon(client: &reqwest::Client, url: &str, source: &str, name: &str, host_seed: &str, deadline: Instant, tried: &mut Vec<String>) -> Option<IconResult> {
    if url.starts_with("data:image/") {
        if url.len() > ICON_MAX_BYTES * 2 {
            note_try(tried, "<data-url>", "超过大小上限");
            return None;
        }
        let content_type = url.trim_start_matches("data:").split([';', ',']).next().unwrap_or("image/png").to_string();
        return Some(image_result(url.to_string(), source, content_type, None, name, host_seed, "已获取图标", tried.clone()));
    }
    match fetch_capped(client, url, ICON_MAX_BYTES, deadline).await {
        Ok(fetched) => {
            if let Some(mime) = accepted_image_mime(&fetched.content_type, &fetched.bytes) {
                let data_url = format!("data:{mime};base64,{}", STANDARD.encode(&fetched.bytes));
                return Some(image_result(data_url, source, mime, Some(fetched.final_url), name, host_seed, "已获取站点图标", tried.clone()));
            }
            note_try(tried, url, &format!("非图片类型({})", if fetched.content_type.is_empty() { "未知" } else { &fetched.content_type }));
            None
        }
        Err(reason) => {
            note_try(tried, url, &reason);
            None
        }
    }
}

fn is_default_panel_logo(logo: &str) -> bool {
    let lower = logo.trim().to_ascii_lowercase();
    if lower.is_empty() {
        return true;
    }
    matches!(
        lower.as_str(),
        "/logo.png" | "logo.png" | "/logo.svg" | "logo.svg" | "/favicon.ico" | "favicon.ico" | "/favicon.png" | "favicon.png"
    )
}

enum PanelLookup {
    NotPanel,
    DefaultLogo,
    Logo(String),
}

async fn lookup_panel_logo(client: &reqwest::Client, origin: &reqwest::Url, deadline: Instant, tried: &mut Vec<String>) -> PanelLookup {
    let Ok(mut status_url) = origin.join("/api/status") else { return PanelLookup::NotPanel };
    status_url.set_fragment(None);
    let url_text = status_url.to_string();
    match fetch_capped(client, &url_text, PAGE_MAX_BYTES, deadline).await {
        Ok(fetched) => {
            let Ok(value) = serde_json::from_slice::<serde_json::Value>(&fetched.bytes) else {
                note_try(tried, &url_text, "不是 JSON");
                return PanelLookup::NotPanel;
            };
            let data_object = value.get("data").and_then(|data| data.as_object());
            let is_panel = data_object.is_some_and(|object| {
                object.contains_key("logo") || object.contains_key("system_name") || (object.contains_key("version") && value.get("success").is_some())
            }) || (value.get("logo").is_some() && value.get("success").is_some());
            if !is_panel {
                note_try(tried, &url_text, "不是 new-api/one-api 面板");
                return PanelLookup::NotPanel;
            }
            let logo = data_object
                .and_then(|object| object.get("logo"))
                .or_else(|| value.get("logo"))
                .and_then(|logo| logo.as_str())
                .unwrap_or("")
                .trim()
                .to_string();
            if is_default_panel_logo(&logo) {
                note_try(tried, &url_text, &format!("面板默认图标忽略({})", if logo.is_empty() { "空" } else { &logo }));
                return PanelLookup::DefaultLogo;
            }
            if logo.starts_with("data:image/") {
                return PanelLookup::Logo(logo);
            }
            let resolved = if logo.contains("://") || logo.starts_with("//") {
                normalize_url(&logo)
            } else {
                origin.join(&logo).ok()
            };
            match resolved {
                Some(url) if url.scheme() == "http" || url.scheme() == "https" => PanelLookup::Logo(url.to_string()),
                _ => {
                    note_try(tried, &url_text, "logo 地址无效");
                    PanelLookup::DefaultLogo
                }
            }
        }
        Err(reason) => {
            note_try(tried, &url_text, &reason);
            PanelLookup::NotPanel
        }
    }
}

async fn discover_on_site(client: &reqwest::Client, seed: &reqwest::Url, seed_as_homepage: bool, name: &str, deadline: Instant, tried: &mut Vec<String>) -> Option<IconResult> {
    let host_seed = seed.host_str().unwrap_or("").to_string();
    let origins = candidate_origins(seed);
    let Some(first_origin) = origins.first() else { return None };

    match lookup_panel_logo(client, first_origin, deadline, tried).await {
        PanelLookup::DefaultLogo => {
            return Some(tile_result(
                name,
                &host_seed,
                "面板未配置自定义 logo（默认面板图标不使用），已用名称首字母彩色字砖兜底；可手动填写图标 URL 或官网地址重试",
                tried.clone(),
            ));
        }
        PanelLookup::Logo(logo_url) => {
            if let Some(result) = try_download_icon(client, &logo_url, "panel-logo", name, &host_seed, deadline, tried).await {
                return Some(result);
            }
        }
        PanelLookup::NotPanel => {}
    }

    for (index, origin) in origins.iter().enumerate() {
        let homepage = if index == 0 && seed_as_homepage {
            seed.clone()
        } else {
            origin.clone()
        };
        let mut homepage_url = homepage.clone();
        homepage_url.set_fragment(None);
        let page_url_text = homepage_url.to_string();
        match fetch_capped(client, &page_url_text, PAGE_MAX_BYTES, deadline).await {
            Ok(fetched) => {
                if let Some(mime) = accepted_image_mime(&fetched.content_type, &fetched.bytes) {
                    let data_url = format!("data:{mime};base64,{}", STANDARD.encode(&fetched.bytes));
                    return Some(image_result(data_url, "user-url", mime, Some(fetched.final_url), name, &host_seed, "已获取图标", tried.clone()));
                }
                let html = String::from_utf8_lossy(&fetched.bytes);
                let links = parse_icon_links(&html, &homepage_url);
                if links.is_empty() {
                    note_try(tried, &page_url_text, "主页无 icon 链接");
                }
                let mut ordered: Vec<IconLink> = Vec::new();
                let mut remaining = links;
                while let Some(picked) = choose_icon_link(&remaining).cloned() {
                    if let Some(position) = remaining.iter().position(|link| link.url == picked.url) {
                        remaining.remove(position);
                    }
                    ordered.push(picked);
                }
                for link in ordered {
                    if let Some(result) = try_download_icon(client, &link.url, "link", name, &host_seed, deadline, tried).await {
                        return Some(result);
                    }
                }
            }
            Err(reason) => {
                note_try(tried, &page_url_text, &reason);
            }
        }
        for path in ["/favicon.ico", "/favicon.png"] {
            let Ok(favicon) = origin.join(path) else { continue };
            if let Some(result) = try_download_icon(client, favicon.as_str(), "favicon", name, &host_seed, deadline, tried).await {
                return Some(result);
            }
        }
        if Instant::now() >= deadline {
            break;
        }
    }
    None
}

/// Resolve a provider icon following the Magpie mechanism.
///
/// `icon_url` is an explicit image URL; `website` is an explicit site/homepage
/// URL; both fall back to `base_url` when absent/invalid. The function never
/// errors for an unreachable site: it returns a deterministic letter tile with
/// a manual-entry hint instead of a dead-end error.
pub async fn fetch_icon(base_url: &str, icon_url: Option<&str>, website: Option<&str>, name: &str) -> IconResult {
    let mut tried: Vec<String> = Vec::new();
    let base_parsed = normalize_url(base_url);
    let host_seed = base_parsed.as_ref().and_then(|url| url.host_str()).unwrap_or("").to_string();
    let Some(client) = build_client() else {
        return tile_result(name, &host_seed, "无法创建图标客户端，已用名称首字母彩色字砖兜底；可手动填写图标 URL 或官网地址重试", tried);
    };
    let deadline = Instant::now() + TOTAL_BUDGET;

    if let Some(raw_icon) = icon_url.map(str::trim).filter(|value| !value.is_empty()) {
        if let Some(parsed) = normalize_url(raw_icon) {
            if is_image_path(&parsed) {
                if let Some(result) = try_download_icon(&client, parsed.as_str(), "user-url", name, &host_seed, deadline, &mut tried).await {
                    return result;
                }
            }
            if let Some(result) = discover_on_site(&client, &parsed, !is_image_path(&parsed), name, deadline, &mut tried).await {
                return result;
            }
        } else if raw_icon.starts_with("data:image/") {
            if let Some(result) = try_download_icon(&client, raw_icon, "user-url", name, &host_seed, deadline, &mut tried).await {
                return result;
            }
        } else {
            note_try(&mut tried, raw_icon, "图标地址无效");
        }
    }

    if let Some(raw_site) = website.map(str::trim).filter(|value| !value.is_empty()) {
        if let Some(parsed) = normalize_url(raw_site) {
            if is_image_path(&parsed) {
                if let Some(result) = try_download_icon(&client, parsed.as_str(), "user-url", name, &host_seed, deadline, &mut tried).await {
                    return result;
                }
            }
            if let Some(result) = discover_on_site(&client, &parsed, true, name, deadline, &mut tried).await {
                return result;
            }
        } else {
            note_try(&mut tried, raw_site, "官网地址无效");
        }
    }

    if let Some(parsed) = base_parsed {
        if let Some(result) = discover_on_site(&client, &parsed, false, name, deadline, &mut tried).await {
            return result;
        }
    }

    tile_result(
        name,
        &host_seed,
        "未找到可用站点图标，已用名称首字母彩色字砖兜底；可手动填写图标 URL 或官网地址重试",
        tried,
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::BTreeMap;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    fn png_bytes() -> Vec<u8> {
        let mut bytes = vec![0x89, b'P', b'N', b'G', 0x0D, 0x0A, 0x1A, 0x0A];
        bytes.extend_from_slice(&[0, 0, 0, 13, b'I', b'H', b'D', b'R', 0, 0, 0, 1, 0, 0, 0, 1]);
        bytes
    }

    fn svg_bytes() -> &'static [u8] {
        br##"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" fill="#123456"/></svg>"##
    }

    struct MockResponse {
        status: u16,
        content_type: &'static str,
        body: Vec<u8>,
    }
    impl MockResponse {
        fn ok(content_type: &'static str, body: impl Into<Vec<u8>>) -> Self {
            Self { status: 200, content_type, body: body.into() }
        }
        fn not_found() -> Self {
            Self { status: 404, content_type: "text/plain", body: b"not found".to_vec() }
        }
    }

    async fn start_server(routes: BTreeMap<String, MockResponse>) -> (String, tokio::sync::oneshot::Sender<()>) {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let (shutdown_tx, mut shutdown_rx) = tokio::sync::oneshot::channel::<()>();
        tokio::spawn(async move {
            loop {
                tokio::select! {
                    _ = &mut shutdown_rx => { break; }
                    accepted = listener.accept() => {
                        let Ok((mut socket, _)) = accepted else { break };
                        let routes = routes.clone();
                        tokio::spawn(async move {
                            let mut buffer = vec![0u8; 8192];
                            let Ok(read) = socket.read(&mut buffer).await else { return };
                            if read == 0 { return; }
                            let request = String::from_utf8_lossy(&buffer[..read]);
                            let path = request.lines().next().and_then(|line| line.split_whitespace().nth(1)).unwrap_or("/").to_string();
                            let response = routes.get(&path).cloned().unwrap_or_else(MockResponse::not_found);
                            let head = format!(
                                "HTTP/1.1 {} {}\r\nContent-Type: {}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                                response.status,
                                if response.status == 200 { "OK" } else { "Not Found" },
                                response.content_type,
                                response.body.len()
                            );
                            let _ = socket.write_all(head.as_bytes()).await;
                            let _ = socket.write_all(&response.body).await;
                        });
                    }
                }
            }
        });
        (format!("http://{}", addr), shutdown_tx)
    }
    impl Clone for MockResponse {
        fn clone(&self) -> Self {
            Self { status: self.status, content_type: self.content_type, body: self.body.clone() }
        }
    }

    #[test]
    fn subdomains_are_stripped_progressively_to_apex() {
        assert_eq!(host_candidates("api.deepseek.com"), vec!["api.deepseek.com", "deepseek.com"]);
        assert_eq!(host_candidates("a.b.example.com"), vec!["a.b.example.com", "b.example.com", "example.com"]);
        assert_eq!(host_candidates("api.example.com.cn"), vec!["api.example.com.cn", "example.com.cn"]);
        assert_eq!(host_candidates("127.0.0.1"), vec!["127.0.0.1"]);
        assert_eq!(host_candidates("localhost"), vec!["localhost"]);
        let parsed = reqwest::Url::parse("https://api.deepseek.com/v1/chat").unwrap();
        let origins: Vec<String> = candidate_origins(&parsed).into_iter().map(|url| url.to_string()).collect();
        assert_eq!(origins, vec!["https://api.deepseek.com/", "https://deepseek.com/"]);
    }

    #[test]
    fn link_picker_prefers_svg_then_smallest_ge_64() {
        let base = reqwest::Url::parse("https://example.com/app").unwrap();
        let html = r#"
            <link rel="stylesheet" href="/app.css">
            <link rel="icon" sizes="32x32" href="/i-32.png" type="image/png">
            <link rel="icon" sizes="128x128" href="/i-128.png" type="image/png">
            <link rel="shortcut icon" sizes="64x64" href="/i-64.png" type="image/png">
            <link rel="apple-touch-icon" sizes="180x180" href="/apple.png">
        "#;
        let links = parse_icon_links(html, &base);
        assert_eq!(links.iter().map(|link| link.url.as_str()).collect::<Vec<_>>(), vec![
            "https://example.com/i-32.png",
            "https://example.com/i-128.png",
            "https://example.com/i-64.png",
            "https://example.com/apple.png",
        ]);
        assert_eq!(choose_icon_link(&links).unwrap().url, "https://example.com/i-64.png");

        let with_svg = r#"
            <link rel="icon" sizes="64x64" href="/i-64.png" type="image/png">
            <link rel="icon" sizes="512x512" href="/logo.svg" type="image/svg+xml">
        "#;
        let links = parse_icon_links(with_svg, &base);
        let picked = choose_icon_link(&links).unwrap();
        assert_eq!(picked.url, "https://example.com/logo.svg");
        assert!(picked.is_svg);

        let svg_multi = r#"
            <link rel="icon" sizes="512x512" href="/big.svg" type="image/svg+xml">
            <link rel="icon" sizes="64x64" href="/small.svg" type="image/svg+xml">
        "#;
        let links = parse_icon_links(svg_multi, &base);
        assert_eq!(choose_icon_link(&links).unwrap().url, "https://example.com/small.svg");
    }

    #[test]
    fn tile_is_deterministic_coloured_initial() {
        let first = tile_result("DeepSeek 中转", "api.deepseek.com", "兜底", vec![]);
        let second = tile_result("DeepSeek 中转", "api.deepseek.com", "兜底", vec![]);
        assert_eq!(first.source, "tile");
        assert!(first.is_tile);
        assert_eq!(first.letter, "D");
        assert_eq!(first.color, second.color);
        assert!(first.data_url.starts_with("data:image/svg+xml;base64,"));
        let raw = STANDARD.decode(first.data_url.split_once(',').unwrap().1).unwrap();
        let svg = String::from_utf8(raw).unwrap();
        assert!(svg.contains(">D</text>"));
        assert!(svg.contains(first.color.as_str()));
        assert_eq!(tile_result("", "api.example.com", "兜底", vec![]).letter, "A");
        assert_eq!(tile_result("", "", "兜底", vec![]).letter, "?");
    }

    #[tokio::test]
    async fn homepage_links_are_ran_by_size_and_svg_priority() {
        let mut routes = BTreeMap::new();
        let png = png_bytes();
        routes.insert("/".into(), MockResponse::ok("text/html; charset=utf-8", r#"<html><head>
            <link rel="icon" sizes="32x32" href="/i-32.png" type="image/png">
            <link rel="icon" sizes="128x128" href="/i-128.png" type="image/png">
            <link rel="icon" sizes="64x64" href="/i-64.png" type="image/png">
            </head></html>"#.as_bytes().to_vec()));
        routes.insert("/i-32.png".into(), MockResponse::ok("image/png", png.clone()));
        routes.insert("/i-128.png".into(), MockResponse::ok("image/png", png.clone()));
        routes.insert("/i-64.png".into(), MockResponse::ok("image/png", png.clone()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&format!("{base}/v1"), None, None, "测试站").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "link");
        assert!(!result.is_tile);
        assert_eq!(result.resolved_url.as_deref(), Some(format!("{base}/i-64.png").as_str()));
    }

    #[tokio::test]
    async fn svg_link_wins_over_larger_png_and_falls_back_to_favicon_ico() {
        let mut routes = BTreeMap::new();
        routes.insert("/".into(), MockResponse::ok("text/html", r#"<html><head>
            <link rel="icon" sizes="256x256" href="/big.png" type="image/png">
            <link rel="icon" sizes="64x64" href="/mark.svg" type="image/svg+xml">
            </head></html>"#.as_bytes().to_vec()));
        routes.insert("/big.png".into(), MockResponse::ok("image/png", png_bytes()));
        routes.insert("/mark.svg".into(), MockResponse::ok("image/svg+xml", svg_bytes().to_vec()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&base, None, None, "SVG站").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "link");
        assert_eq!(result.content_type, "image/svg+xml");
        assert_eq!(result.resolved_url.as_deref(), Some(format!("{base}/mark.svg").as_str()));

        let mut routes = BTreeMap::new();
        routes.insert("/".into(), MockResponse::ok("text/html", "<html><head></head></html>".as_bytes().to_vec()));
        routes.insert("/favicon.ico".into(), MockResponse::ok("image/x-icon", b"\x00\x00\x01\x00".to_vec()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&format!("{base}/v1"), None, None, "ICO站").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "favicon");
        assert_eq!(result.content_type, "image/x-icon");
        assert_eq!(result.resolved_url.as_deref(), Some(format!("{base}/favicon.ico").as_str()));
    }

    #[tokio::test]
    async fn panel_status_logo_is_used_and_stock_logo_falls_back_to_tile() {
        let mut routes = BTreeMap::new();
        routes.insert("/api/status".into(), MockResponse::ok("application/json", r#"{"success":true,"message":"","data":{"version":"v1.0.0","system_name":"我的面板","logo":"/custom-logo.png"}}"#.as_bytes().to_vec()));
        routes.insert("/custom-logo.png".into(), MockResponse::ok("image/png", png_bytes()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&format!("{base}/v1"), None, None, "面板站").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "panel-logo");
        assert!(!result.is_tile);
        assert_eq!(result.resolved_url.as_deref(), Some(format!("{base}/custom-logo.png").as_str()));

        let mut routes = BTreeMap::new();
        routes.insert("/api/status".into(), MockResponse::ok("application/json", r#"{"success":true,"message":"","data":{"system_name":"New API","logo":"/logo.png"}}"#.as_bytes().to_vec()));
        routes.insert("/".into(), MockResponse::ok("text/html", r#"<html><head><link rel="icon" href="/favicon.ico"></head></html>"#.as_bytes().to_vec()));
        routes.insert("/favicon.ico".into(), MockResponse::ok("image/x-icon", b"\x00\x00\x01\x00".to_vec()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&format!("{base}/v1"), None, None, "默认面板").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "tile");
        assert!(result.is_tile);
        assert_eq!(result.letter, "默");
        assert!(result.message.contains("面板默认图标") || result.message.contains("彩色字砖"));
        assert!(result.tried.iter().any(|item| item.contains("面板默认图标忽略")));
    }

    #[tokio::test]
    async fn all_failures_return_tile_with_manual_hint_and_explicit_website_works() {
        let mut routes = BTreeMap::new();
        routes.insert("/".into(), MockResponse::ok("text/html", "<html></html>".as_bytes().to_vec()));
        routes.insert("/favicon.ico".into(), MockResponse::not_found());
        routes.insert("/favicon.png".into(), MockResponse::not_found());
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon(&format!("{base}/v1"), None, None, "无图标站").await;
        let _ = shutdown.send(());
        assert_eq!(result.source, "tile");
        assert!(result.is_tile);
        assert!(result.message.contains("图标 URL") && result.message.contains("官网"));
        assert!(result.data_url.starts_with("data:image/svg+xml;base64,"));

        let mut routes = BTreeMap::new();
        routes.insert("/".into(), MockResponse::ok("text/html", r#"<html><head><link rel="icon" href="/site.ico"></head></html>"#.as_bytes().to_vec()));
        routes.insert("/site.ico".into(), MockResponse::ok("image/x-icon", b"\x00\x00\x01\x00".to_vec()));
        let (base, shutdown) = start_server(routes).await;
        let result = fetch_icon("https://api.invalid.example/v1", Some(&format!("{base}/site.ico")), Some(&base), "官网站").await;
        let _ = shutdown.send(());
        assert!(!result.is_tile);
        assert!(result.source == "link" || result.source == "user-url" || result.source == "favicon");
    }
}
