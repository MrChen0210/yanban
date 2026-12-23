// Ported/adapted from Freefall (https://github.com/walidboulanouar/freefall),
// Copyright (c) Walid Boulanouar, MIT License. Upstream LICENSE:
// Copyright (c) 2026 Freefall contributors. See THIRD-PARTY-LICENSES.md.
// Source modules adapted: capture/gate.py, commands.py, brain/stream_guard.py,
// audio/utterance.py, audio/voice.py, decide/local.py. Reimplemented in Rust
// for Yanban's Windows/Tauri control pipeline.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::sync::OnceLock;

pub const THUMB_W: usize = 96;
pub const THUMB_H: usize = 60;
pub const MAX_EDGE_DEFAULT: u32 = 1280;
pub const STREAM_FPS_DEFAULT: u32 = 8;
pub const CHANGE_THRESHOLD_DEFAULT: f32 = 1.5;
pub const HEARTBEAT_MS_DEFAULT: u64 = 2000;
pub const MAX_WAIT_MS: u64 = 10_000;
pub const MAX_TYPE_CHARS: usize = 4_000;

pub fn fit_size(width: u32, height: u32, max_edge: u32) -> (u32, u32) {
    let long_edge = width.max(height);
    if long_edge <= max_edge || long_edge == 0 {
        return (width.max(1), height.max(1));
    }
    let scale = max_edge as f64 / long_edge as f64;
    (((width as f64 * scale).round() as u32).max(1), ((height as f64 * scale).round() as u32).max(1))
}

pub fn thumbnail_gray(rgba: &[u8], width: u32, height: u32) -> Vec<u8> {
    let mut out = vec![0u8; THUMB_W * THUMB_H];
    if width == 0 || height == 0 || rgba.len() < 4 {
        return out;
    }
    let channels = if rgba.len() as u64 >= width as u64 * height as u64 * 4 { 4usize } else { 3usize };
    for ty in 0..THUMB_H {
        let sy0 = ty * height as usize / THUMB_H;
        let sy1 = ((ty + 1) * height as usize / THUMB_H).max(sy0 + 1).min(height as usize);
        for tx in 0..THUMB_W {
            let sx0 = tx * width as usize / THUMB_W;
            let sx1 = ((tx + 1) * width as usize / THUMB_W).max(sx0 + 1).min(width as usize);
            let mut sum = 0u64;
            let mut count = 0u64;
            for sy in sy0..sy1 {
                for sx in sx0..sx1 {
                    let idx = (sy * width as usize + sx) * channels;
                    if idx + 2 < rgba.len() {
                        let r = rgba[idx] as u64;
                        let g = rgba[idx + 1] as u64;
                        let b = rgba[idx + 2] as u64;
                        sum += (r * 299 + g * 587 + b * 114) / 1000;
                        count += 1;
                    }
                }
            }
            out[ty * THUMB_W + tx] = if count == 0 { 0 } else { (sum / count) as u8 };
        }
    }
    out
}

pub fn diff_score(a: &[u8], b: &[u8]) -> f32 {
    if a.is_empty() || a.len() != b.len() {
        return 255.0;
    }
    let total: u64 = a.iter().zip(b.iter()).map(|(x, y)| x.abs_diff(*y) as u64).sum();
    total as f32 / a.len() as f32
}

#[derive(Clone, Debug)]
pub struct ChangeGate {
    pub threshold: f32,
    pub heartbeat_ms: u64,
    last_thumb: Option<Vec<u8>>,
    last_kept_ms: Option<u64>,
    pub changes: u64,
}

impl ChangeGate {
    pub fn new(threshold: f32, heartbeat_ms: u64) -> Self {
        Self { threshold, heartbeat_ms, last_thumb: None, last_kept_ms: None, changes: 0 }
    }

    pub fn check(&mut self, thumb: &[u8], t_ms: u64) -> (bool, bool, f32) {
        let score = match &self.last_thumb {
            None => 255.0,
            Some(last) => diff_score(last, thumb),
        };
        let changed = score >= self.threshold;
        let heartbeat = self.heartbeat_ms > 0 && self.last_kept_ms.map(|last| t_ms.saturating_sub(last) >= self.heartbeat_ms).unwrap_or(true);
        let keep = changed || heartbeat;
        if keep {
            self.last_thumb = Some(thumb.to_vec());
            self.last_kept_ms = Some(t_ms);
            if changed {
                self.changes += 1;
            }
        }
        (keep, changed, score)
    }
}

fn quote_text(text: &str) -> String {
    format!("\"{}\"", text.replace('\\', "\\\\").replace('"', "\\\"").replace('\n', "\\n").replace('\t', "\\t"))
}

fn unquote_text(text: &str) -> String {
    let s = text.trim();
    let body = if s.len() >= 2 && s.starts_with('"') && s.ends_with('"') { &s[1..s.len() - 1] } else if s.len() >= 2 && s.starts_with('\'') && s.ends_with('\'') { &s[1..s.len() - 1] } else { s };
    let mut out = String::new();
    let mut chars = body.chars();
    while let Some(ch) = chars.next() {
        if ch == '\\' {
            match chars.next() {
                Some('n') => out.push('\n'),
                Some('t') => out.push('\t'),
                Some('"') => out.push('"'),
                Some('\'') => out.push('\''),
                Some('\\') => out.push('\\'),
                Some(other) => { out.push('\\'); out.push(other); }
                None => out.push('\\'),
            }
        } else {
            out.push(ch);
        }
    }
    out
}

fn unterminated_quote(text: &str) -> bool {
    let s = text.trim();
    let Some(first) = s.chars().next() else { return false };
    if first != '"' && first != '\'' {
        return false;
    }
    let mut escaped = false;
    for (index, ch) in s.chars().enumerate() {
        if index == 0 { continue; }
        if escaped { escaped = false; continue; }
        if ch == '\\' { escaped = true; continue; }
        if ch == first { return false; }
    }
    true
}

fn clean_line(line: &str) -> String {
    let mut s: String = line.replace(|c| matches!(c, '“' | '”' | '„'), "\"").replace(|c| matches!(c, '‘' | '’'), "'").trim().to_string();
    let mut chars: Vec<char> = s.chars().collect();
    let mut started = 0usize;
    while started < chars.len() && matches!(chars[started], '-' | '*' | '•' | '>' ) { started += 1; }
    let mut rest: String = chars.drain(started..).collect();
    if started > 0 && rest.starts_with(' ') { rest = rest.trim_start().to_string(); }
    let digits: String = rest.chars().take_while(|c| c.is_ascii_digit()).collect();
    if !digits.is_empty() {
        let after = rest[digits.len()..].trim_start();
        if after.starts_with('.') || after.starts_with(')') {
            rest = after[1..].trim_start().to_string();
        }
    }
    s = rest.trim().trim_matches('`').trim().to_string();
    if let Some(open) = s.find('(') {
        if s.ends_with(')') && s[..open].chars().all(|c| c.is_ascii_alphanumeric() || c == '_') {
            let inner = s[open + 1..s.len() - 1].replace(',', " ");
            s = format!("{} {}", &s[..open], inner);
        }
    }
    s.trim().trim_end_matches(';').trim().to_string()
}

fn parse_nums(tokens: &[&str], n: usize) -> Option<Vec<i64>> {
    if tokens.len() < n {
        return None;
    }
    let mut out = Vec::with_capacity(n);
    for token in &tokens[..n] {
        let trimmed = token.trim_matches(|c| c == ',' || c == ';');
        let value: f64 = trimmed.parse().ok()?;
        if !value.is_finite() || value < i32::MIN as f64 || value > i32::MAX as f64 {
            return None;
        }
        out.push(value.round() as i64);
    }
    Some(out)
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct LineCommand {
    pub verb: String,
    pub action: String,
    pub args: Value,
    pub raw: String,
    pub index: usize,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct RejectedLine {
    pub raw: String,
    pub reason: String,
    pub index: usize,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum ParsedLine {
    Command(LineCommand),
    Rejected(RejectedLine),
}

const VERBS: &[&str] = &[
    "move", "click", "double", "drag", "scroll", "type", "press", "wait", "say", "done", "note", "focus", "open", "launch",
    "annotate", "point", "circle", "clear", "screenshot", "windows", "tree", "inspect",
];

fn normalize_verb(verb: &str) -> String {
    match verb {
        "doubleclick" | "double_click" | "dblclick" => "double",
        "rightclick" | "right_click" => "click",
        "mouse_move" | "hover" => "move",
        "key" | "hotkey" | "keypress" => "press",
        "sleep" => "wait",
        "finish" => "done",
        "write" => "type",
        other => other,
    }
    .to_string()
}

pub fn parse_line(line: &str, width: Option<u32>, height: Option<u32>, index: usize) -> Option<ParsedLine> {
    let s = clean_line(line);
    if s.is_empty() || s.starts_with('#') || s.starts_with("//") {
        return None;
    }
    let mut parts = s.splitn(2, char::is_whitespace);
    let verb_raw = parts.next().unwrap_or("").to_ascii_lowercase();
    let rest = parts.next().unwrap_or("").trim().to_string();
    if !verb_raw.chars().all(|c| c.is_ascii_alphabetic() || c == '_') {
        return None;
    }
    let verb = normalize_verb(&verb_raw);
    if !VERBS.contains(&verb.as_str()) {
        return None;
    }
    let raw = s.clone();
    let rejected = |reason: &str| ParsedLine::Rejected(RejectedLine { raw: raw.clone(), reason: reason.to_string(), index });
    let in_bounds = |x: i64, y: i64| x >= 0 && y >= 0 && width.map(|w| x < w as i64).unwrap_or(true) && height.map(|h| y < h as i64).unwrap_or(true);
    let tokens: Vec<&str> = rest.split(|c: char| c.is_whitespace() || c == ',').filter(|t| !t.is_empty()).collect();

    let command = |verb: &str, action: &str, args: Value| ParsedLine::Command(LineCommand { verb: verb.to_string(), action: action.to_string(), args, raw: raw.clone(), index });

    match verb.as_str() {
        "move" | "double" => {
            let Some(v) = parse_nums(&tokens, 2) else {
                if tokens.first().and_then(|t| t.parse::<f64>().ok()).is_some() { return Some(rejected(&format!("{verb} needs X Y"))); }
                return None;
            };
            if !in_bounds(v[0], v[1]) { return Some(rejected("point outside screenshot")); }
            if verb == "double" {
                Some(command("double", "click", json!({ "x": v[0], "y": v[1], "button": "left", "count": 2 })))
            } else {
                Some(command("move", "move", json!({ "x": v[0], "y": v[1] })))
            }
        }
        "click" => {
            let Some(v) = parse_nums(&tokens, 2) else {
                if tokens.first().and_then(|t| t.parse::<f64>().ok()).is_some() { return Some(rejected("click needs X Y")); }
                return None;
            };
            if !in_bounds(v[0], v[1]) { return Some(rejected("point outside screenshot")); }
            let mut button = if verb_raw.contains("right") { "right" } else { "left" };
            let mut count = 1i64;
            for token in tokens.iter().skip(2) {
                let lower = token.to_ascii_lowercase();
                if matches!(lower.as_str(), "left" | "right" | "middle") { button = match lower.as_str() { "right" => "right", "middle" => "middle", _ => "left" }; }
                else if let Some(n) = lower.strip_prefix('x').and_then(|n| n.parse::<i64>().ok()) { count = n.clamp(1, 3); }
                else { return Some(rejected(&format!("unknown click option {token:?}"))); }
            }
            Some(command("click", "click", json!({ "x": v[0], "y": v[1], "button": button, "count": count })))
        }
        "drag" => {
            let Some(v) = parse_nums(&tokens, 4) else { return Some(rejected("drag needs X1 Y1 X2 Y2")); };
            Some(command("drag", "drag", json!({ "x1": v[0], "y1": v[1], "x2": v[2], "y2": v[3] })))
        }
        "scroll" => {
            let Some(v) = parse_nums(&tokens, 4) else { return Some(rejected("scroll needs X Y DX DY")); };
            Some(command("scroll", "scroll", json!({ "x": v[0], "y": v[1], "dx": v[2], "delta": v[3] })))
        }
        "inspect" => {
            let Some(v) = parse_nums(&tokens, 4) else { return Some(rejected("inspect needs X Y W H")); };
            Some(command("inspect", "screenshot", json!({ "x": v[0], "y": v[1], "width": v[2], "height": v[3] })))
        }
        "type" | "say" | "done" | "note" | "open" | "launch" => {
            let mut text = rest.clone();
            if text.starts_with(':') { text = text[1..].trim().to_string(); }
            let quoted = text.len() >= 2 && ((text.starts_with('"') && text.ends_with('"')) || (text.starts_with('\'') && text.ends_with('\'')));
            if !quoted && verb_raw.chars().next().map(|c| c.is_ascii_uppercase()).unwrap_or(false) && matches!(verb.as_str(), "type" | "open" | "launch") {
                return None;
            }
            if unterminated_quote(&text) { return Some(rejected("unterminated quoted string")); }
            let value = if quoted { unquote_text(&text) } else { text.trim().to_string() };
            if verb == "type" && value.is_empty() { return Some(rejected("type needs text")); }
            if verb == "type" && value.chars().count() > MAX_TYPE_CHARS { return Some(rejected("type text too long")); }
            if matches!(verb.as_str(), "open" | "launch") && (value.trim().is_empty() || value.chars().count() > 200) { return Some(rejected("open needs an app or path")); }
            let action = match verb.as_str() {
                "open" | "launch" => "launch",
                "press" => "key",
                other => other,
            };
            let args = if action == "launch" { json!({ "target": value }) } else { json!({ "text": value }) };
            Some(command(&verb, action, args))
        }
        "focus" => {
            if rest.starts_with('#') { return Some(rejected("element tables are not used by Yanban; use a window title")); }
            if unterminated_quote(&rest) { return Some(rejected("unterminated quoted string")); }
            let title = unquote_text(&rest);
            if title.trim().is_empty() { return Some(rejected("focus needs a window title")); }
            Some(command("focus", "focus", json!({ "title": title })))
        }
        "press" => {
            if tokens.is_empty() { return Some(rejected("press needs KEY[+KEY]")); }
            let combo = rest.replace(' ', "");
            Some(command("press", "key", json!({ "keys": combo })))
        }
        "wait" => {
            let Some(v) = parse_nums(&tokens, 1) else { return Some(rejected("wait needs MS")); };
            if v[0] < 0 || v[0] as u64 > MAX_WAIT_MS { return Some(rejected("wait must be 0-10000 ms")); }
            Some(command("wait", "wait", json!({ "ms": v[0] })))
        }
        "annotate" | "circle" | "point" => {
            if verb == "point" {
                let Some(v) = parse_nums(&tokens, 2) else { return Some(rejected("point needs X Y")); };
                let tail = rest.splitn(3, char::is_whitespace).nth(2).unwrap_or("").trim();
                let label = if tail.len() >= 2 && (tail.starts_with('"') || tail.starts_with('\'')) { unquote_text(tail) } else { String::new() };
                return Some(command("point", "annotate", json!({ "x": v[0], "y": v[1], "radius": 80, "label": label, "ttl_ms": 6000 })));
            }
            if verb == "circle" {
                let Some(v) = parse_nums(&tokens, 3) else { return Some(rejected("circle needs X Y R")); };
                return Some(command("circle", "annotate", json!({ "x": v[0], "y": v[1], "radius": v[2].clamp(8, 600), "label": "", "ttl_ms": 6000 })));
            }
            let Some(v) = parse_nums(&tokens, 2) else { return Some(rejected("annotate needs X Y [R]")); };
            let radius = parse_nums(&tokens, 3).map(|n| n[2]).unwrap_or(80).clamp(8, 600);
            let label = tokens.get(3).map(|t| unquote_text(t)).unwrap_or_default();
            Some(command("annotate", "annotate", json!({ "x": v[0], "y": v[1], "radius": radius, "label": label, "ttl_ms": 6000 })))
        }
        "clear" => Some(command("clear", "annotation_clear", json!({}))),
        "screenshot" => Some(command("screenshot", "screenshot", json!({}))),
        "windows" => Some(command("windows", "windows", json!({}))),
        "tree" => {
            let title = unquote_text(&rest);
            Some(command("tree", "tree", json!({ "title": title })))
        }
        _ => None,
    }
}

#[derive(Clone, Debug, Default)]
pub struct LineParser {
    pub width: Option<u32>,
    pub height: Option<u32>,
    pub buffer: String,
    pub count: usize,
    pub in_fence: bool,
    pub prose: Vec<String>,
}

impl LineParser {
    pub fn new(width: Option<u32>, height: Option<u32>) -> Self {
        Self { width, height, ..Default::default() }
    }

    pub fn feed(&mut self, chunk: &str) -> Vec<ParsedLine> {
        self.buffer.push_str(chunk);
        let mut out = Vec::new();
        while let Some(pos) = self.buffer.find('\n') {
            let line: String = self.buffer.drain(..=pos).collect();
            let line = line.trim_end_matches(|c| c == '\n' || c == '\r');
            out.extend(self.handle_line(line));
        }
        out
    }

    pub fn flush(&mut self) -> Vec<ParsedLine> {
        let line = std::mem::take(&mut self.buffer);
        if line.trim().is_empty() { Vec::new() } else { self.handle_line(&line) }
    }

    fn handle_line(&mut self, line: &str) -> Vec<ParsedLine> {
        let stripped = line.trim();
        let mut line = line.to_string();
        if stripped.starts_with("```") {
            self.in_fence = !self.in_fence;
            let rest = stripped.trim_start_matches('`').trim();
            if rest.is_empty() || (rest.chars().all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-') && !VERBS.contains(&rest.to_ascii_lowercase().as_str())) {
                return Vec::new();
            }
            line = rest.to_string();
        }
        let parsed = parse_line(&line, self.width, self.height, self.count);
        match parsed {
            None => {
                if !stripped.is_empty() { self.prose.push(stripped.to_string()); }
                Vec::new()
            }
            Some(value) => {
                self.count += 1;
                vec![value]
            }
        }
    }
}

/// Ported from Freefall brain/stream_guard.py: a retried stream that repeats
/// text already executed must not run those command lines twice.
#[derive(Clone, Debug, Default)]
pub struct StreamGuard {
    pub text: String,
    pub attempt: u64,
    got: String,
    pending: std::collections::BTreeMap<usize, String>,
    pub repeats: u64,
    pub reordered: u64,
    pub restarts: u64,
    pub diverged: Option<String>,
}

#[derive(Clone, Debug)]
pub struct StreamChunk {
    pub offset: usize,
    pub text: String,
    pub attempt: u64,
}

impl StreamGuard {
    pub fn feed_plain(&mut self, chunk: &str) -> String {
        self.got.push_str(chunk);
        self.emit()
    }

    pub fn feed_chunk(&mut self, chunk: StreamChunk) -> String {
        if self.diverged.is_some() { return String::new(); }
        if chunk.attempt < self.attempt {
            self.repeats += 1;
            return String::new();
        }
        if chunk.attempt > self.attempt {
            self.attempt = chunk.attempt;
            self.restarts += 1;
            self.got.clear();
            self.pending.clear();
        }
        let end = chunk.offset.saturating_add(chunk.text.len());
        let have = self.got.len();
        if end <= have {
            if self.got.get(chunk.offset..end) != Some(chunk.text.as_str()) {
                return self.stop("the same part of the reply arrived with different text");
            }
            self.repeats += 1;
            return String::new();
        }
        if chunk.offset > have {
            if self.pending.get(&chunk.offset).is_some_and(|existing| existing != &chunk.text) {
                return self.stop("the same part of the reply arrived with different text");
            }
            if self.pending.insert(chunk.offset, chunk.text).is_some() {
                self.repeats += 1;
                return String::new();
            }
            self.reordered += 1;
            return String::new();
        }
        let overlap = &chunk.text[..have - chunk.offset];
        if self.got.get(chunk.offset..) != Some(overlap) {
            return self.stop("the same part of the reply arrived with different text");
        }
        self.got.push_str(&chunk.text[have - chunk.offset..]);
        self.drain();
        self.emit()
    }

    fn drain(&mut self) {
        loop {
            let have = self.got.len();
            let ready: Vec<usize> = self.pending.keys().copied().filter(|offset| *offset <= have).collect();
            if ready.is_empty() { return; }
            for offset in ready {
                let Some(text) = self.pending.remove(&offset) else { continue; };
                let end = offset + text.len();
                if end <= self.got.len() {
                    if self.got.get(offset..end) != Some(text.as_str()) {
                        self.stop("the same part of the reply arrived with different text");
                        return;
                    }
                    continue;
                }
                let overlap_len = self.got.len().saturating_sub(offset);
                if self.got.get(offset..) != Some(&text[..overlap_len]) {
                    self.stop("the same part of the reply arrived with different text");
                    return;
                }
                self.got.push_str(&text[overlap_len..]);
            }
        }
    }

    fn emit(&mut self) -> String {
        if self.diverged.is_some() { return String::new(); }
        let n = self.text.len();
        if self.got.len() <= n {
            if self.text.get(..self.got.len()) != Some(self.got.as_str()) {
                return self.stop("the model started its reply over with different lines");
            }
            return String::new();
        }
        if self.got.get(..n) != Some(self.text.as_str()) {
            return self.stop("the model started its reply over with different lines");
        }
        let new = self.got[n..].to_string();
        self.text = self.got.clone();
        new
    }

    fn stop(&mut self, why: &str) -> String {
        self.diverged = Some(why.to_string());
        self.pending.clear();
        String::new()
    }
}

fn invisible(ch: char) -> bool {
    matches!(ch as u32, 0x00ad | 0x034f | 0x061c | 0x115f | 0x1160 | 0x17b4 | 0x17b5 | 0x180b..=0x180f | 0x200b..=0x200f | 0x202a..=0x202e | 0x2060..=0x206f | 0x3164 | 0xfe00..=0xfe0f | 0xfeff | 0xffa0)
}

pub fn normalize_text(text: &str) -> String {
    text.chars().filter(|c| !invisible(*c)).flat_map(|c| c.to_lowercase()).collect::<String>().split_whitespace().collect::<Vec<_>>().join(" ")
}

#[derive(Debug)]
struct SafetyPatterns {
    risky: regex::Regex,
    mild: regex::Regex,
    imperative_en: regex::Regex,
    imperative_zh: regex::Regex,
    back_out: regex::Regex,
}

fn safety_patterns() -> &'static SafetyPatterns {
    static PATTERNS: OnceLock<SafetyPatterns> = OnceLock::new();
    PATTERNS.get_or_init(|| SafetyPatterns {
        risky: regex::Regex::new(r"(?i)\b(send(?:s|ing)?|sent|submit(?:s|ting)?|submissions?|repl(?:y|ies|ying)|forward(?:s|ing)?|publish(?:es|ing)?|delet(?:e|es|ing|ions?)|remov(?:e|es|ing|al)|eras(?:e|es|ing)|trash(?:es|ing)?|permanently|uninstall(?:s|ing)?|buy(?:s|ing)?|purchas(?:e|es|ing)|pay(?:s|ing)?|payments?|checkout|transfer(?:s|ring)?|passwords?|passcodes?|credentials?|sign(?:s|ing)?[\s-]*in|log(?:s|ging)?[\s-]*in|logins?|resend(?:s|ing)?|cancel(?:s|ing)?\s+(?:my\s+|the\s+)?(?:subscriptions?|membership|plan|account|order))\b|发送|删除|移除|购买|付款|支付|转账|提交|登录|密码|退订|取消订阅|清空回收站|确认支付|输入密码|支付密码").expect("risky regex"),
        mild: regex::Regex::new(r"(?i)\b(save|download|install|accept|allow|share|invite|close|quit)\b").expect("mild regex"),
        imperative_en: regex::Regex::new(r"(?i)\b(open|search|click|go to|find|show|type|scroll|close|play|write|move|start|stop|launch|focus|switch|save|can you|could you|please|help me|let'?s)\b").expect("imperative en regex"),
        imperative_zh: regex::Regex::new(r"打开|启动|点击|单击|输入|打字|写下|键入|保存|关闭|切换|滚动|聚焦|查找|搜索|显示|打开|帮我|请|画圈|标注|操作").expect("imperative zh regex"),
        back_out: regex::Regex::new(r"(?i)^(cancel|no|not now|don't\b.*|dont\b.*|keep\b.*|close|back|dismiss|never mind|cancelar|cerrar|annuler|fermer|non|abbrechen|schließen|nein|取消|关闭|否|不|取消操作)$").expect("backout regex"),
    })
}

pub fn risky(text: &str) -> bool {
    let normalized = normalize_text(text).replace('_', " ");
    safety_patterns().risky.is_match(&normalized)
}

pub fn risk_level(text: &str) -> u8 {
    if risky(text) {
        4
    } else if safety_patterns().mild.is_match(&normalize_text(text)) {
        2
    } else {
        0
    }
}

pub fn is_back_out(text: &str) -> bool {
    safety_patterns().back_out.is_match(normalize_text(text).trim())
}

pub fn is_risky_action(action: &str, text: &str) -> bool {
    risky(&format!("{action} {text}"))
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SpeechDecision {
    pub addressed: bool,
    pub complete: bool,
    pub stop: bool,
    pub probability: f32,
    pub reason: String,
    pub backend: String,
}

const STOP_WORDS: &[&str] = &["stop", "stop it", "stop now", "cancel", "cancel that", "abort", "halt", "never mind", "停", "停止", "停下", "别动", "取消"];

pub fn clean_transcript(text: &str) -> String {
    static TAGS: OnceLock<regex::Regex> = OnceLock::new();
    let tags = TAGS.get_or_init(|| regex::Regex::new(r"\[[^\]]*\]|\([^)]*\)|\*[^*]*\*|[♪♫]+").expect("speech tags regex"));
    let cleaned = tags.replace_all(text, " ");
    let has_word = cleaned.chars().any(|c| c.is_alphanumeric() || ('\u{4e00}'..='\u{9fff}').contains(&c));
    if !has_word { String::new() } else { cleaned.split_whitespace().collect::<Vec<_>>().join(" ") }
}

pub fn is_stop_text(text: &str) -> bool {
    let cleaned = clean_transcript(text);
    let normalized = normalize_text(&cleaned).trim_matches(|c: char| c.is_ascii_punctuation() || matches!(c, '，' | '。' | '！' | '？')).to_string();
    if normalized.is_empty() { return false; }
    if STOP_WORDS.contains(&normalized.as_str()) { return true; }
    let compact: String = normalized.chars().filter(|c| !c.is_whitespace() && !c.is_ascii_punctuation() && !matches!(c, '，' | '。')).collect();
    STOP_WORDS.contains(&compact.as_str())
}

fn strip_polite(text: &str) -> String {
    let mut value = text.trim().to_string();
    loop {
        let before = value.clone();
        for prefix in ["请帮我", "帮我", "请", "hey freefall", "freefall", "please ", "can you ", "could you ", "研伴，", "研伴,", "研伴 "] {
            if value.to_ascii_lowercase().starts_with(prefix) {
                value = value[prefix.len()..].trim_start().to_string();
            }
        }
        if value == before { break; }
    }
    value
}

const ACTION_VERBS_ZH: &[&str] = &["打开", "启动", "点击", "单击", "双击", "输入", "打字", "写下", "键入", "保存", "关闭", "切换", "滚动", "聚焦", "查找", "搜索", "画圈", "标注", "操作"];
const ACTION_VERBS_EN: &[&str] = &["open", "launch", "click", "double click", "right click", "type", "write", "press", "scroll", "focus", "switch", "save", "close", "find", "search", "drag", "move", "hold", "annotate", "point", "circle"];
const TRAILING_INCOMPLETE_ZH: &[&str] = &["然后", "并且", "并", "再", "把", "将", "去", "的", "和", "与", "还有", "接着"];
const TRAILING_INCOMPLETE_EN: &[&str] = &["and", "then", "to", "the", "a", "an", "in", "on", "into", "with", "for", "please"];

pub fn speech_decision(text: &str) -> SpeechDecision {
    let cleaned = clean_transcript(text);
    let trimmed = cleaned.trim();
    if trimmed.is_empty() {
        return SpeechDecision { addressed: false, complete: false, stop: false, probability: 0.0, reason: "空转写".into(), backend: "rules".into() };
    }
    if is_stop_text(trimmed) {
        return SpeechDecision { addressed: true, complete: true, stop: true, probability: 1.0, reason: "整句是停止词".into(), backend: "rules".into() };
    }
    let core = strip_polite(trimmed);
    let lower = normalize_text(&core);
    let patterns = safety_patterns();
    let addressed = patterns.imperative_en.is_match(&lower) || patterns.imperative_zh.is_match(&core);
    if !addressed {
        return SpeechDecision { addressed: false, complete: false, stop: false, probability: 0.2, reason: "未检测到对研伴的操作指令".into(), backend: "rules".into() };
    }
    let mut rest = String::new();
    for verb in ACTION_VERBS_ZH {
        if let Some(index) = core.find(verb) {
            rest = core[index + verb.len()..].trim().trim_start_matches([':', '：', ' ']).to_string();
            break;
        }
    }
    if rest.is_empty() {
        for verb in ACTION_VERBS_EN {
            if let Some(index) = lower.find(verb) {
                rest = core[index + verb.len()..].trim().to_string();
                break;
            }
        }
    }
    let ends_connector = TRAILING_INCOMPLETE_ZH.iter().any(|tail| rest.ends_with(tail) || core.ends_with(tail))
        || TRAILING_INCOMPLETE_EN.iter().any(|tail| lower.split_whitespace().last() == Some(*tail));
    let ends_punct = core.chars().last().is_some_and(|c| matches!(c, '。' | '.' | '！' | '!' | '？' | '?'));
    let enough = if core.chars().any(|c| ('\u{4e00}'..='\u{9fff}').contains(&c)) {
        !rest.trim().is_empty() && core.chars().count() >= 3
    } else {
        !rest.trim().is_empty() && core.split_whitespace().count() >= 2
    };
    let complete = enough && (!ends_connector || ends_punct);
    let probability = if complete { 0.86 } else if addressed { 0.48 } else { 0.2 };
    SpeechDecision {
        addressed: true,
        complete,
        stop: false,
        probability,
        reason: if complete { "已包含完整可执行的请求，可提前启动".into() } else if ends_connector { "句尾是连接词，用户可能还在说".into() } else { "已听到指令但还不完整，继续等".into() },
        backend: "rules".into(),
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct FastDecision {
    pub risk: u8,
    pub risky: bool,
    pub needs_replan: bool,
    pub reason: String,
    pub backend: String,
    pub note: String,
}

pub fn replan_needed(previous_title: &str, current_title: &str, diff_score: f32, diff_threshold: f32) -> bool {
    let title_changed = !previous_title.is_empty() && !current_title.is_empty() && normalize_text(previous_title) != normalize_text(current_title);
    title_changed || diff_score >= diff_threshold
}

pub fn rule_decision(text: &str, previous_title: &str, current_title: &str, diff_score: f32) -> FastDecision {
    let risky = risky(text);
    let risk = risk_level(text);
    let needs_replan = replan_needed(previous_title, current_title, diff_score, 28.0);
    let mut reason = Vec::new();
    if risky { reason.push("命中危险动作关键词"); }
    if needs_replan {
        if !previous_title.is_empty() && !current_title.is_empty() && normalize_text(previous_title) != normalize_text(current_title) {
            reason.push("目标窗口发生变化");
        }
        if diff_score >= 28.0 { reason.push("帧差过大，原计划可能过期"); }
    }
    if reason.is_empty() { reason.push("未命中风险或计划过期规则"); }
    FastDecision {
        risk,
        risky,
        needs_replan,
        reason: reason.join("；"),
        backend: "rules".into(),
        note: "本地规则判断（Qwen3 本地模型未就绪时使用）".into(),
    }
}

pub fn quote(text: &str) -> String {
    quote_text(text)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn solid(width: u32, height: u32, value: u8) -> Vec<u8> {
        vec![value; (width * height * 4) as usize]
    }

    #[test]
    fn fit_size_caps_long_edge_without_upscaling() {
        assert_eq!(fit_size(2560, 1440, 1280), (1280, 720));
        assert_eq!(fit_size(1080, 1920, 1280), (720, 1280));
        assert_eq!(fit_size(800, 600, 1280), (800, 600));
    }

    #[test]
    fn change_gate_keeps_first_then_only_changes_and_heartbeat() {
        let mut gate = ChangeGate::new(1.5, 2000);
        let dark = thumbnail_gray(&solid(32, 24, 10), 32, 24);
        let light = thumbnail_gray(&solid(32, 24, 200), 32, 24);
        let (keep, changed, score) = gate.check(&dark, 1000);
        assert!(keep && changed && score >= 200.0);
        let (keep, changed, _) = gate.check(&dark, 1200);
        assert!(!keep && !changed, "静止画面不产帧");
        let (keep, changed, _) = gate.check(&dark, 3500);
        assert!(keep && !changed, "心跳帧防止画面长期过期");
        let (keep, changed, _) = gate.check(&light, 3600);
        assert!(keep && changed);
        assert_eq!(gate.changes, 2);
    }

    #[test]
    fn line_parser_streams_one_complete_command_per_line() {
        let mut parser = LineParser::new(Some(1920), Some(1080));
        let first = parser.feed("click 100 200\n");
        assert_eq!(first.len(), 1);
        assert!(matches!(&first[0], ParsedLine::Command(c) if c.action == "click" && c.args["x"] == 100));
        let partial = parser.feed("type \"hello wor");
        assert!(partial.is_empty(), "未等到换行不应提前执行半行");
        let rest = parser.feed("ld\"\n");
        assert!(matches!(&rest[0], ParsedLine::Command(c) if c.action == "type" && c.args["text"] == "hello world"));
    }

    #[test]
    fn line_parser_accepts_freefall_leniency_and_maps_actions() {
        let cases = [
            ("1. `click(10, 20)`", "click"),
            ("- press ctrl+s", "key"),
            ("focus \"记事本\"", "focus"),
            ("open \"notepad.exe\"", "launch"),
            ("scroll 100 200 0 -120", "scroll"),
            ("drag 1 2 3 4", "drag"),
            ("circle 50 60 30", "annotate"),
            ("wait 250", "wait"),
            ("say \"done\"", "say"),
            ("done \"finished\"", "done"),
        ];
        for (line, action) in cases {
            let parsed = parse_line(line, Some(1920), Some(1080), 0).expect("parsed");
            match parsed {
                ParsedLine::Command(c) => assert_eq!(c.action, action, "{line}"),
                ParsedLine::Rejected(r) => panic!("rejected {line}: {}", r.reason),
            }
        }
        assert!(parse_line("Click the button in the app", Some(1920), Some(1080), 0).is_none(), "prose is ignored");
        let rejected = parse_line("type \"unterminated", Some(1920), Some(1080), 0).unwrap();
        assert!(matches!(rejected, ParsedLine::Rejected(_)));
    }

    #[test]
    fn stream_guard_drops_repeated_and_orders_out_of_order_chunks() {
        let mut guard = StreamGuard::default();
        assert_eq!(guard.feed_chunk(StreamChunk { offset: 0, text: "click 1 2\n".into(), attempt: 0 }), "click 1 2\n");
        assert_eq!(guard.feed_chunk(StreamChunk { offset: 0, text: "click 1 2\n".into(), attempt: 0 }), "", "重复块不重复执行");
        let mut guard = StreamGuard::default();
        assert_eq!(guard.feed_chunk(StreamChunk { offset: 10, text: "type \"b\"\n".into(), attempt: 0 }), "");
        assert_eq!(guard.feed_chunk(StreamChunk { offset: 0, text: "click 1 2\n".into(), attempt: 0 }), "click 1 2\ntype \"b\"\n");
        assert_eq!(guard.reordered, 1);
    }

    #[test]
    fn safety_rules_cover_english_chinese_and_lookalikes() {
        assert!(risky("send the email"));
        assert!(risky("删除这个文件"));
        assert!(risky("输入密码"));
        assert!(risky("付款 100"));
        assert!(risky("Send\u{200b} now"), "zero-width split word still detected");
        assert!(!risky("open notepad"));
        assert!(!risky("输入你好世界"));
        assert!(is_back_out("取消"));
        assert!(!is_back_out("取消订阅"));
        assert_eq!(risk_level("delete report"), 4);
    }

    #[test]
    fn speech_completeness_waits_for_object_and_ignores_background_talk() {
        let a = speech_decision("打开");
        assert!(a.addressed && !a.complete);
        let b = speech_decision("打开记事本然后");
        assert!(b.addressed && !b.complete, "trailing connector waits");
        let c = speech_decision("打开记事本，输入你好");
        assert!(c.addressed && c.complete);
        let d = speech_decision("今天天气不错");
        assert!(!d.addressed && !d.complete);
        let e = speech_decision("停止");
        assert!(e.stop && e.complete);
        let f = speech_decision("[BLANK_AUDIO]");
        assert_eq!(f.probability, 0.0);
    }

    #[test]
    fn fast_decider_flags_risk_and_replan() {
        assert!(rule_decision("发送邮件", "", "", 0.0).risky);
        assert!(!rule_decision("打开记事本", "记事本", "记事本", 1.0).needs_replan);
        assert!(rule_decision("打开记事本", "记事本", "计算器", 0.0).needs_replan);
        assert!(rule_decision("打开记事本", "记事本", "记事本", 40.0).needs_replan);
    }
}
