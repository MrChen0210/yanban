//! B42 发送前脱敏（强制、无开关）。
//! 任务24 上游机制吸收：参考 yetone/magpie（MIT）的 redact 规则增补思路
//! （Cookie/Authorization 头、AWS SSO/Google OAuth、签名轮次边界、减少误伤），
//! 全部为 Rust 重实现，未搬运上游代码；许可证说明保留于此。
//!
//! 机制参考 Microsoft Presidio / Magpie 的本地识别思路，用 Rust 重实现为
//! 「正则匹配 + 校验位 + 上下文规则」三层：
//! 1. 正则先定位候选片段（密钥/令牌前缀、Bearer、邮箱、手机号、身份证、银行卡等）；
//! 2. 校验位只对身份证（GB 11643 加权模 11）与银行卡（Luhn）生效；校验失败的
//!    数字串不脱敏，避免把订单号、版本号、普通长数字误判；
//! 3. 上下文规则只匹配「密码是/为/：/=」等明确语义后的值，不碰代码变量名。
//!
//! 边界约定：
//! - 同一任务内同一原值复用同一编号占位符；映射只存在本进程内存，任务结束销毁。
//! - `redaction_log` 只写类型/数量/时间，不写原值，也不写占位符映射。
//! - 本模块任何内部错误（锁中毒、panic）都返回固定错误，由调用方拦截发送，
//!   绝不把未脱敏原文交给网络层。

use regex::Regex;
use rusqlite::{params, Connection};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex, OnceLock};

pub const REDACTION_FAILED: &str = "隐私脱敏失败，已拦截发送";

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Kind {
    Secret,
    Password,
    Phone,
    Email,
    IdCard,
    BankCard,
    Passport,
    Iban,
    Birthday,
    Mac,
    Serial,
    Ssn,
    Custom,
}

impl Kind {
    /// 占位符前缀，例如 SECRET -> {{SECRET_1}}。
    pub fn prefix(self) -> &'static str {
        match self {
            Self::Secret => "SECRET",
            Self::Password => "PASSWORD",
            Self::Phone => "PHONE",
            Self::Email => "EMAIL",
            Self::IdCard => "ID",
            Self::BankCard => "BANK",
            Self::Passport => "PASSPORT",
            Self::Iban => "IBAN",
            Self::Birthday => "BIRTHDAY",
            Self::Mac => "MAC",
            Self::Serial => "SERIAL",
            Self::Ssn => "SSN",
            Self::Custom => "CUSTOM",
        }
    }

    /// 数据管理页展示用的中文类型名；只表示类型，不含原值。
    pub fn label(self) -> &'static str {
        match self {
            Self::Secret => "密钥/令牌",
            Self::Password => "密码",
            Self::Phone => "手机号",
            Self::Email => "邮箱",
            Self::IdCard => "身份证号",
            Self::BankCard => "银行卡号",
            Self::Passport => "护照号",
            Self::Iban => "IBAN 账号",
            Self::Birthday => "出生日期",
            Self::Mac => "MAC 地址",
            Self::Serial => "序列号",
            Self::Ssn => "社会安全号",
            Self::Custom => "自定义词",
        }
    }

    pub fn key(self) -> &'static str {
        match self {
            Self::Secret => "secret",
            Self::Password => "password",
            Self::Phone => "phone",
            Self::Email => "email",
            Self::IdCard => "id_card",
            Self::BankCard => "bank_card",
            Self::Passport => "passport",
            Self::Iban => "iban",
            Self::Birthday => "birthday",
            Self::Mac => "mac",
            Self::Serial => "serial",
            Self::Ssn => "ssn",
            Self::Custom => "custom",
        }
    }

    fn priority(self) -> u8 {
        match self {
            Self::Secret => 100,
            Self::Password => 90,
            Self::Email => 70,
            Self::IdCard => 60,
            Self::BankCard => 50,
            Self::Phone => 40,
            Self::Passport => 65,
            Self::Iban => 55,
            Self::Birthday => 45,
            Self::Mac => 35,
            Self::Serial => 45,
            Self::Ssn => 60,
            Self::Custom => 80,
        }
    }
}

#[derive(Clone, Debug)]
struct Finding {
    kind: Kind,
    start: usize,
    end: usize,
    value: String,
    priority: u8,
}

struct Rule {
    regex: Regex,
    kind: Kind,
    capture: usize,
    /// Cookie 类规则的值含 ';'/'=' 与空格，放宽通用密钥值校验。
    relaxed: bool,
}

fn rules() -> &'static Vec<Rule> {
    static RULES: OnceLock<Vec<Rule>> = OnceLock::new();
    RULES.get_or_init(|| {
        let raw: &[(&str, Kind, usize)] = &[
            // 常见云厂商/平台密钥前缀。先按明确前缀识别，避免泛化匹配普通文本。
            (r"(?i)\bsk-[A-Za-z0-9_-]{16,}\b", Kind::Secret, 0),
            (r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b", Kind::Secret, 0),
            (r"\bLTAI[A-Za-z0-9]{12,}\b", Kind::Secret, 0),
            (r"\bAKID[A-Za-z0-9]{13,}\b", Kind::Secret, 0),
            (r"\bAIza[0-9A-Za-z_-]{30,40}\b", Kind::Secret, 0),
            (r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b", Kind::Secret, 0),
            (r"\bgithub_pat_[A-Za-z0-9_]{20,}\b", Kind::Secret, 0),
            (r"\bglpat-[A-Za-z0-9_-]{20,}\b", Kind::Secret, 0),
            (r"\bxox[baprs]-[A-Za-z0-9-]{10,}\b", Kind::Secret, 0),
            (
                r"\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b",
                Kind::Secret,
                0,
            ),
            (
                r"(?i)\bBearer\s+([A-Za-z0-9._~+/-]{16,}=*)",
                Kind::Secret,
                1,
            ),
            (
                r#"(?i)\b(?:api[_ -]?key|apikey|secret[_ -]?key|access[_ -]?token|auth[_ -]?token)\b\s*(?:=|:|：)\s*["']?([A-Za-z0-9._~+/-]{12,})"#,
                Kind::Secret,
                1,
            ),
            // 任务24（magpie 机制吸收）：HTTP 头打码。Set-Cookie 只打 name=value，
            // Path/Expires/HttpOnly 等属性保留；Cookie 整行打码（含 curl -H 形式）；
            // Authorization 覆盖 Basic/Digest/Token 与裸值（Bearer 已有专门规则）。
            (
                r"(?i)\bSet-Cookie\s*:\s*([A-Za-z0-9!#$%&'*+.^_`|~-]+=[^;\s]{4,})",
                Kind::Secret,
                1,
            ),
            (
                r#"(?im)(?:^|[\s"'])Cookie\s*:\s*([^\r\n"']{8,})"#,
                Kind::Secret,
                1,
            ),
            (
                r"(?i)\bAuthorization\s*:\s*(?:Basic|Digest|Token|ApiKey)\s+([A-Za-z0-9._~+/-]{8,}=*)",
                Kind::Secret,
                1,
            ),
            (
                r"(?i)\bAuthorization\s*:\s*([A-Za-z0-9._~+/-]{16,}=*)",
                Kind::Secret,
                1,
            ),
            // curl -b/--cookie 形式：值须含 name=value，避免误伤普通 -b 参数。
            (
                r#"(?i)(?:^|\s)(?:-b|--cookie)\s+["']?([A-Za-z0-9_.-]+=[^;\s"']{4,}(?:;\s*[A-Za-z0-9_.-]+=[^;\s"']+)*)"#,
                Kind::Secret,
                1,
            ),
            // Google OAuth access/refresh token、AWS SSO bearer 与上下文形式。
            (r"\bya29\.[A-Za-z0-9_-]{20,}\b", Kind::Secret, 0),
            (r"\b1//[0-9A-Za-z_-]{30,}\b", Kind::Secret, 0),
            (
                r"(?i)\bx-amz-sso_bearer_token\s*:\s*([^\s]{16,})",
                Kind::Secret,
                1,
            ),
            (
                r#"(?i)(?:aws[_ -]?sso(?:[_ -]?access[_ -]?token)?|sso[_ -]?access[_ -]?token)\s*(?:=|:|：)\s*["']?([A-Za-z0-9._~+/-]{20,})"#,
                Kind::Secret,
                1,
            ),
            // 文档/分享链接 query 中的 key/token 打码（只打值，保留参数名与链接结构）。
            (
                r"(?i)[?&](?:api[_-]?key|access[_-]?token|auth[_-]?token|token|secret|signature|sig|key)=([A-Za-z0-9._~%+/-]{12,})",
                Kind::Secret,
                1,
            ),
            // HAR 形式：cookies 数组里按 name/value 位置打码（两种字段顺序）。
            (
                r#"(?i)"name"\s*:\s*"[^"]*(?:session|token|auth|cookie)[^"]*"\s*,\s*"value"\s*:\s*"([^"]{8,})""#,
                Kind::Secret,
                1,
            ),
            (
                r#"(?i)"value"\s*:\s*"([^"]{8,})"\s*,\s*"name"\s*:\s*"[^"]*(?:session|token|auth|cookie)[^"]*""#,
                Kind::Secret,
                1,
            ),
            // 密码上下文规则：只认「密码是/为/：/=」等明确语义，引号内可含空格。
            (
                r#"(?i)(?:密码|口令|passcode|passwd|pwd|password)\s*(?:是|为|：|:|=)\s*["']([^"'\r\n]{1,128})["']"#,
                Kind::Password,
                1,
            ),
            (
                r#"(?i)(?:密码|口令|passcode|passwd|pwd|password)\s*(?:是|为|：|:|=)\s*([^\s，。；,;！？<>()\[\]{}]{1,128})"#,
                Kind::Password,
                1,
            ),
            // 1.3.4 Magpie 脱敏类别补齐（Rust 重实现）：护照/IBAN/出生日期/
            // MAC/序列号/SSN，全部强制开启、无类别开关（主人规矩优先于
            // Magpie 的可关闭设计）。IBAN 走 mod-97、SSN 走号段校验，
            // 护照/生日/序列号只认明确上下文，减少误伤。Magpie 默认关闭的
            // 主目录用户名/user@host/IP/存储桶未纳入：误伤代码与路径严重，
            // 且 Magpie 本身默认关。
            (
                r#"(?i)(?:passport(?:\s*(?:no\.?|number|num|#))?|护照(?:号码|号)?)\s*(?:[:：=]\s*)?(?:是\s*)?["']?([A-Z0-9]{6,9})\b"#,
                Kind::Passport,
                1,
            ),
            (r"\b[A-Z]{2}\d{2}(?:[A-Z0-9]{11,30}|(?: [A-Z0-9]{4}){2,7}(?: [A-Z0-9]{1,3})?)\b", Kind::Iban, 0),
            (
                r"(?:生日|出生日期|出生年月日|出生于|出生|(?i:date\s+of\s+birth|birth\s*date|birthday|dob))\s*(?:[:：=]\s*)?(?:是\s*|为\s*)?(\d{4}[-/.]\d{1,2}[-/.]\d{1,2}|\d{4}\s*年\s*\d{1,2}\s*月\s*\d{1,2}\s*日?)",
                Kind::Birthday,
                1,
            ),
            (r"\b[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}\b", Kind::Mac, 0),
            (r"\b[0-9A-Fa-f]{2}(?:-[0-9A-Fa-f]{2}){5}\b", Kind::Mac, 0),
            (
                r#"(?i)(?:serial\s*(?:number|num|no\.?|#)?|s/n|序列号)\s*[:#=：]\s*["']?([A-Za-z0-9][A-Za-z0-9-]{4,39})"#,
                Kind::Serial,
                1,
            ),
            (r"\b(\d{3}-\d{2}-\d{4})\b", Kind::Ssn, 1),
            (
                r"\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,24}\b",
                Kind::Email,
                0,
            ),
            (r"(?:\+?86[-\s]?)?(1[3-9]\d{9})", Kind::Phone, 1),
            (r"\b(\d{17}[0-9Xx])\b", Kind::IdCard, 1),
            (r"\b((?:\d[ -]?){15,18}\d)\b", Kind::BankCard, 1),
        ];
        raw.iter()
            .map(|(pattern, kind, capture)| Rule {
                regex: Regex::new(pattern).expect("redaction regex must compile"),
                kind: *kind,
                capture: *capture,
                relaxed: pattern.contains("ookie") || pattern.contains("\"value\""),
            })
            .collect()
    })
}

/// 身份证校验位：GB 11643 加权模 11。校验位错误的 18 位数字串不脱敏。
pub fn valid_id_card(value: &str) -> bool {
    let bytes = value.as_bytes();
    if bytes.len() != 18 {
        return false;
    }
    if !bytes[..17].iter().all(u8::is_ascii_digit) {
        return false;
    }
    let weights = [7u32, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2];
    let codes = b"10X98765432";
    let mut sum = 0u32;
    for (index, weight) in weights.iter().enumerate() {
        sum += (bytes[index] - b'0') as u32 * weight;
    }
    let expected = codes[(sum % 11) as usize];
    bytes[17].to_ascii_uppercase() == expected
}

/// 银行卡 Luhn 校验。仅 16–19 位、校验通过且不是全相同数字才脱敏。
pub fn valid_bank_card(value: &str) -> bool {
    let digits: String = value.chars().filter(|ch| ch.is_ascii_digit()).collect();
    if !(16..=19).contains(&digits.len()) {
        return false;
    }
    if digits.bytes().all(|byte| byte == digits.as_bytes()[0]) {
        return false;
    }
    let mut sum = 0u32;
    for (index, byte) in digits.bytes().rev().enumerate() {
        let mut digit = (byte - b'0') as u32;
        if index % 2 == 1 {
            digit *= 2;
            if digit > 9 {
                digit -= 9;
            }
        }
        sum += digit;
    }
    sum % 10 == 0
}

fn password_value_is_safe(value: &str) -> bool {
    let trimmed = value.trim();
    if trimmed.is_empty() || trimmed.len() > 128 {
        return false;
    }
    // 变量名/函数调用不是密码；版本号与占位符本身也不能二次脱敏。
    if trimmed.contains(['(', ')', '[', ']', '{', '}', ';', ':', '=']) {
        return false;
    }
    if trimmed.starts_with('.') || trimmed.starts_with("::") {
        return false;
    }
    !matches!(
        trimmed.to_ascii_lowercase().as_str(),
        "true" | "false" | "null" | "none" | "password" | "passwd" | "pwd" | "密码"
    )
}

fn secret_value_is_safe(value: &str) -> bool {
    let trimmed = value.trim();
    trimmed.len() >= 12
        && trimmed.len() <= 512
        && !trimmed.contains(['(', ')', '[', ']', '{', '}', ';', '"', '\''])
}

/// IBAN mod-97 校验（ISO 13616）：校验不过的字母数字串不脱敏。
pub fn valid_iban(value: &str) -> bool {
    let compact: String = value.chars().filter(|c| !c.is_whitespace()).collect();
    if !(15..=34).contains(&compact.len()) {
        return false;
    }
    let rearranged = format!("{}{}", &compact[4..], &compact[..4]);
    let mut remainder = 0u32;
    for ch in rearranged.chars() {
        let digits = if ch.is_ascii_digit() {
            ch.to_string()
        } else if ch.is_ascii_uppercase() {
            ((ch as u32) - ('A' as u32) + 10).to_string()
        } else {
            return false;
        };
        for d in digits.bytes() {
            remainder = (remainder * 10 + (d - b'0') as u32) % 97;
        }
    }
    remainder == 1
}

/// 美国 SSN 号段校验：area 001-665/667-899、group 01-99、serial 0001-9999。
pub fn valid_ssn(value: &str) -> bool {
    let parts: Vec<&str> = value.split('-').collect();
    if parts.len() != 3 {
        return false;
    }
    let (Ok(area), Ok(group), Ok(serial)) = (
        parts[0].parse::<u32>(),
        parts[1].parse::<u32>(),
        parts[2].parse::<u32>(),
    ) else {
        return false;
    };
    ((1..=665).contains(&area) || (667..=899).contains(&area)) && group >= 1 && serial >= 1
}

fn rule_value_ok(kind: Kind, value: &str) -> bool {
    match kind {
        Kind::Password => password_value_is_safe(value),
        Kind::Secret => secret_value_is_safe(value),
        Kind::IdCard => valid_id_card(value),
        Kind::BankCard => valid_bank_card(value),
        Kind::Phone => value.len() == 11 && value.starts_with('1'),
        Kind::Email => value.contains('@') && value.contains('.'),
        Kind::Passport => (6..=9).contains(&value.len()),
        Kind::Iban => valid_iban(value),
        Kind::Birthday => value.chars().filter(|c| c.is_ascii_digit()).count() >= 8,
        Kind::Mac => {
            let hex: String = value.chars().filter(|c| c.is_ascii_hexdigit()).collect();
            hex.len() == 12 && !hex.chars().all(|c| c == '0') && !hex.eq_ignore_ascii_case("ffffffffffff")
        }
        Kind::Serial => value.len() >= 5,
        Kind::Ssn => valid_ssn(value),
        Kind::Custom => !value.trim().is_empty(),
    }
}

/// 签名类字段名（Anthropic thinking signature 等）：脱敏与还原都必须跳过，
/// 否则占位符回填会破坏上游对签名轮次原文的校验。
fn is_signature_key(key: &str) -> bool {
    let lower = key.to_ascii_lowercase();
    lower == "signature"
        || lower.ends_with("_signature")
        || lower == "thinking_signature"
        || lower == "signature_delta"
}

fn overlaps(a_start: usize, a_end: usize, b_start: usize, b_end: usize) -> bool {
    a_start < b_end && b_start < a_end
}

fn detect(text: &str) -> Vec<Finding> {
    detect_with_words(text, &[])
}

/// 自定义脱敏词（Magpie Masked words）：用户自己的词一律替换，
/// 大小写不敏感、整段字面匹配；词表只存本机。
fn detect_with_words(text: &str, words: &[String]) -> Vec<Finding> {
    let mut candidates: Vec<Finding> = Vec::new();
    for rule in rules() {
        for captures in rule.regex.captures_iter(text) {
            let Some(found) = captures.get(rule.capture).or_else(|| captures.get(0)) else {
                continue;
            };
            if found.start() >= found.end() {
                continue;
            }
            let value = &text[found.start()..found.end()];
            if rule.relaxed {
                if value.len() < 4 || value.len() > 1024 {
                    continue;
                }
            } else if !rule_value_ok(rule.kind, value) {
                continue;
            }
            // 数字类规则必须整段独立：手机号不能从身份证/银行卡中截取一段。
            if matches!(rule.kind, Kind::Phone | Kind::IdCard | Kind::BankCard) {
                let prev = text[..found.start()].chars().next_back();
                let next = text[found.end()..].chars().next();
                if prev.is_some_and(|ch| ch.is_ascii_digit())
                    || next.is_some_and(|ch| ch.is_ascii_digit())
                {
                    continue;
                }
                // 任务24 减少误伤：小数/科学计数法中的数字串不是手机号/卡号
                // （如 1.3800138000e10、3.141592653589793）；紧邻 '.' 或指数 e/E 跳过。
                if prev.is_some_and(|ch| ch == '.' || ch == 'e' || ch == 'E')
                    || next.is_some_and(|ch| ch == '.' || ch == 'e' || ch == 'E')
                {
                    continue;
                }
            }
            // 代码里的函数调用/索引不是密码或密钥值（如 load_key()）。
            if matches!(rule.kind, Kind::Password | Kind::Secret)
                && (text[found.end()..].starts_with('(') || text[found.end()..].starts_with('['))
            {
                continue;
            }
            candidates.push(Finding {
                kind: rule.kind,
                start: found.start(),
                end: found.end(),
                value: value.to_string(),
                priority: rule.kind.priority(),
            });
        }
    }
    if !words.is_empty() {
        let lower = text.to_lowercase();
        for word in words {
            let needle = word.trim().to_lowercase();
            if needle.chars().count() < 2 {
                continue;
            }
            let mut from = 0usize;
            while let Some(pos) = lower[from..].find(&needle) {
                let start = from + pos;
                let end = start + needle.len();
                // to_lowercase 可能改变字节长度（个别 Unicode）；仅当切片
                // 与原文等长对齐时接受，避免错位替换。
                if end <= text.len()
                    && text.is_char_boundary(start)
                    && text.is_char_boundary(end)
                    && text[start..end].to_lowercase() == needle
                {
                    candidates.push(Finding {
                        kind: Kind::Custom,
                        start,
                        end,
                        value: text[start..end].to_string(),
                        priority: Kind::Custom.priority(),
                    });
                }
                from = end.max(start + 1);
                if from >= lower.len() {
                    break;
                }
            }
        }
    }
    // 同一段文本可能同时命中身份证与银行卡；按优先级与长度保留最准确的一条。
    candidates.sort_by(|a, b| {
        a.start
            .cmp(&b.start)
            .then_with(|| b.priority.cmp(&a.priority))
            .then_with(|| (b.end - b.start).cmp(&(a.end - a.start)))
    });
    let mut accepted: Vec<Finding> = Vec::new();
    for candidate in candidates {
        if accepted
            .iter()
            .any(|kept| overlaps(candidate.start, candidate.end, kept.start, kept.end))
        {
            continue;
        }
        accepted.push(candidate);
    }
    accepted.sort_by_key(|finding| finding.start);
    accepted
}

#[derive(Default)]
struct Mapping {
    by_value: HashMap<String, String>,
    by_placeholder: HashMap<String, String>,
    counters: HashMap<Kind, u64>,
}

/// 单个任务内的脱敏会话。原值映射只存在本对象内存里。
pub struct Session {
    mapping: Mutex<Mapping>,
    custom_words: Vec<String>,
}

impl Session {
    pub fn new() -> Arc<Self> {
        Self::with_words(Vec::new())
    }

    pub fn with_words(custom_words: Vec<String>) -> Arc<Self> {
        Arc::new(Self {
            mapping: Mutex::new(Mapping::default()),
            custom_words,
        })
    }

    fn placeholder_for(&self, value: &str, kind: Kind) -> Result<String, String> {
        let mut mapping = self.mapping.lock().map_err(|_| REDACTION_FAILED.to_string())?;
        if let Some(existing) = mapping.by_value.get(value) {
            return Ok(existing.clone());
        }
        let counter = mapping.counters.entry(kind).or_insert(0);
        *counter += 1;
        let placeholder = format!("{{{{{}_{}}}}}", kind.prefix(), counter);
        mapping
            .by_value
            .insert(value.to_string(), placeholder.clone());
        mapping
            .by_placeholder
            .insert(placeholder.clone(), value.to_string());
        Ok(placeholder)
    }

    /// 脱敏一段文本，返回替换后的文本和每类命中次数（仅类型/数量可入库）。
    pub fn redact_text(&self, text: &str) -> Result<(String, Vec<(Kind, usize)>), String> {
        catch_unwind(AssertUnwindSafe(|| {
            let findings = detect_with_words(text, &self.custom_words);
            if findings.is_empty() {
                return Ok((text.to_string(), Vec::new()));
            }
            let mut output = String::with_capacity(text.len());
            let mut cursor = 0usize;
            let mut counts: HashMap<Kind, usize> = HashMap::new();
            for finding in findings {
                if finding.start < cursor {
                    continue;
                }
                output.push_str(&text[cursor..finding.start]);
                output.push_str(&self.placeholder_for(&finding.value, finding.kind)?);
                cursor = finding.end;
                *counts.entry(finding.kind).or_insert(0) += 1;
            }
            output.push_str(&text[cursor..]);
            Ok((output, counts.into_iter().collect()))
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?
    }

    /// 递归脱敏 JSON 字符串值；对象键名保持原样（代码变量名不脱敏）。
    pub fn redact_value(&self, value: &Value) -> Result<(Value, Vec<(Kind, usize)>), String> {
        catch_unwind(AssertUnwindSafe(|| {
            let mut counts: HashMap<Kind, usize> = HashMap::new();
            let redacted = self.redact_value_inner(value, &mut counts)?;
            Ok((redacted, counts.into_iter().collect()))
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?
    }

    fn redact_value_inner(
        &self,
        value: &Value,
        counts: &mut HashMap<Kind, usize>,
    ) -> Result<Value, String> {
        match value {
            Value::String(text) => {
                // 图片 data URI 是视觉载荷本身，脱敏占位会破坏 base64；整串原样保留
                if text.starts_with("data:image/") {
                    return Ok(Value::String(text.clone()));
                }
                let (redacted, found) = self.redact_text(text)?;
                for (kind, count) in found {
                    *counts.entry(kind).or_insert(0) += count;
                }
                Ok(Value::String(redacted))
            }
            Value::Array(items) => {
                let mut out = Vec::with_capacity(items.len());
                for item in items {
                    out.push(self.redact_value_inner(item, counts)?);
                }
                Ok(Value::Array(out))
            }
            Value::Object(map) => {
                let mut out = serde_json::Map::new();
                for (key, item) in map {
                    // 任务24 签名轮次边界：thinking signature 等签名字段必须原样
                    // 回填给上游，脱敏占位会破坏签名校验，故整字段不脱敏。
                    if is_signature_key(key) {
                        out.insert(key.clone(), item.clone());
                    } else {
                        out.insert(key.clone(), self.redact_value_inner(item, counts)?);
                    }
                }
                Ok(Value::Object(out))
            }
            other => Ok(other.clone()),
        }
    }

    /// 将回复中的占位符还原为原值（仅替换本任务真实存在的占位符）。
    pub fn restore_text(&self, text: &str) -> String {
        let Ok(mapping) = self.mapping.lock() else {
            return text.to_string();
        };
        if mapping.by_placeholder.is_empty() || !text.contains("{{") {
            return text.to_string();
        }
        // 任务24 优化：单次扫描还原（旧实现每占位符整串 clone+replace 一遍，
        // 长回复 × 多占位符为 O(n·m) 分配）；未知 {{...}} 原样保留。
        let mut output = String::with_capacity(text.len());
        let mut rest = text;
        while let Some(open) = rest.find("{{") {
            output.push_str(&rest[..open]);
            let tail = &rest[open..];
            match tail.find("}}") {
                Some(close) => {
                    let token = &tail[..close + 2];
                    match mapping.by_placeholder.get(token) {
                        Some(original) => output.push_str(original),
                        None => output.push_str(token),
                    }
                    rest = &tail[close + 2..];
                }
                None => {
                    output.push_str(tail);
                    rest = "";
                }
            }
        }
        output.push_str(rest);
        output
    }

    /// 递归还原 JSON 内所有字符串值（回复正文、推理、工具参数等）。
    pub fn restore_value(&self, value: &mut Value) {
        match value {
            Value::String(text) => *text = self.restore_text(text),
            Value::Array(items) => {
                for item in items {
                    self.restore_value(item);
                }
            }
            Value::Object(map) => {
                for (key, item) in map.iter_mut() {
                    // 签名字段从未脱敏，还原时同样不得改写（见 redact 侧边界）。
                    if !is_signature_key(key) {
                        self.restore_value(item);
                    }
                }
            }
            _ => {}
        }
    }

    /// 流式回复跨 chunk 还原器：缓冲未闭合的 `{{...` 片段，等下一块到齐再还原。
    pub fn stream_restorer(self: &Arc<Self>) -> StreamRestorer {
        StreamRestorer {
            session: self.clone(),
            text_pending: String::new(),
            reasoning_pending: String::new(),
        }
    }

    fn known_placeholders(&self) -> Vec<String> {
        self.mapping
            .lock()
            .map(|mapping| mapping.by_placeholder.keys().cloned().collect())
            .unwrap_or_default()
    }
}

/// 流式还原器。模型按 token 分块输出时，占位符可能被截成 `{{SEC` / `RET_1}}`
/// 两块；这里保留尾部未闭合片段，待补齐后一次性还原，避免界面上出现半个占位符。
pub struct StreamRestorer {
    session: Arc<Session>,
    text_pending: String,
    reasoning_pending: String,
}

impl StreamRestorer {
    fn restore_chunk(
        session: &Session,
        pending: &mut String,
        chunk: &str,
        flush: bool,
    ) -> String {
        pending.push_str(chunk);
        let placeholders = session.known_placeholders();
        let mut output = String::new();
        let mut index = 0usize;
        while index < pending.len() {
            let rest = &pending[index..];
            let Some(open) = rest.find("{{") else {
                // 结尾可能是占位符的第一个 `{`，先缓冲到下一块。
                let hold = if !flush && rest.ends_with('{') {
                    rest.len() - 1
                } else {
                    rest.len()
                };
                output.push_str(&rest[..hold]);
                index += hold;
                if index < pending.len() {
                    output.push_str(&pending[index..]);
                    index = pending.len();
                }
                break;
            };
            output.push_str(&rest[..open]);
            index += open;
            let tail = &pending[index..];
            let Some(close) = tail.find("}}") else {
                // 未闭合：如果可能是已知占位符的前缀就缓冲，否则按普通文本输出。
                let plausible = placeholders
                    .iter()
                    .any(|placeholder| placeholder.starts_with(tail));
                if !flush && plausible {
                    break;
                }
                output.push_str("{{");
                index += 2;
                continue;
            };
            let end = index + close + 2;
            let token = &pending[index..end];
            if let Some(original) = session
                .mapping
                .lock()
                .ok()
                .and_then(|mapping| mapping.by_placeholder.get(token).cloned())
            {
                output.push_str(&original);
            } else {
                output.push_str(token);
            }
            index = end;
        }
        pending.drain(..index);
        output
    }

    pub fn push(&mut self, delta: crate::generation::Delta) -> Result<crate::generation::Delta, String> {
        let text = catch_unwind(AssertUnwindSafe(|| {
            Self::restore_chunk(&self.session, &mut self.text_pending, &delta.text, false)
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?;
        let reasoning = catch_unwind(AssertUnwindSafe(|| {
            Self::restore_chunk(
                &self.session,
                &mut self.reasoning_pending,
                &delta.reasoning,
                false,
            )
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?;
        Ok(crate::generation::Delta { text, reasoning })
    }

    /// 流结束时把缓冲的尾部（可能是模型自己写出的半个占位符）原样补发。
    pub fn flush(&mut self) -> Result<crate::generation::Delta, String> {
        let text = catch_unwind(AssertUnwindSafe(|| {
            Self::restore_chunk(&self.session, &mut self.text_pending, "", true)
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?;
        let reasoning = catch_unwind(AssertUnwindSafe(|| {
            Self::restore_chunk(&self.session, &mut self.reasoning_pending, "", true)
        }))
        .map_err(|_| REDACTION_FAILED.to_string())?;
        Ok(crate::generation::Delta { text, reasoning })
    }
}

pub struct EphemeralGuard {
    hub: Arc<RedactionHub>,
    key: u64,
}

impl Drop for EphemeralGuard {
    fn drop(&mut self) {
        if RedactionHub::is_ephemeral_key(self.key) {
            self.hub.finish(self.key);
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RedactionLogEntry {
    pub id: i64,
    pub kind: String,
    pub kind_label: String,
    pub count: u64,
    pub at_ms: u64,
}

/// redaction_log 持久化：只写类型、数量、时间三列，绝不写原值/占位符映射。
pub struct RedactionStore {
    path: PathBuf,
    lock: Mutex<()>,
}

impl RedactionStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        let store = Self {
            path,
            lock: Mutex::new(()),
        };
        {
            let _guard = store.lock.lock().map_err(|_| "无法连接脱敏记录库")?;
            let connection = Connection::open(&store.path).map_err(|_| "无法打开脱敏记录库")?;
            connection
                .execute_batch(
                    "CREATE TABLE IF NOT EXISTS redaction_log(
                        id INTEGER PRIMARY KEY AUTOINCREMENT,
                        kind TEXT NOT NULL,
                        count INTEGER NOT NULL,
                        at_ms INTEGER NOT NULL
                    );
                    CREATE TABLE IF NOT EXISTS redaction_words(
                        word TEXT PRIMARY KEY
                    );",
                )
                .map_err(|_| "创建脱敏记录表失败")?;
        }
        Ok(store)
    }

    pub fn record(&self, counts: &[(Kind, usize)], at_ms: u64) -> Result<(), String> {
        if counts.is_empty() {
            return Ok(());
        }
        let _guard = self.lock.lock().map_err(|_| "脱敏记录锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "脱敏记录库不可用")?;
        for (kind, count) in counts {
            if *count == 0 {
                continue;
            }
            connection
                .execute(
                    "INSERT INTO redaction_log(kind,count,at_ms) VALUES(?1,?2,?3)",
                    params![kind.key(), *count as i64, at_ms as i64],
                )
                .map_err(|_| "写入脱敏记录失败")?;
        }
        Ok(())
    }

    /// 自定义脱敏词（用户在本机填写，只存本机库，不出站）。
    pub fn words(&self) -> Result<Vec<String>, String> {
        let _guard = self.lock.lock().map_err(|_| "脱敏记录锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "脱敏记录库不可用")?;
        let mut statement = connection
            .prepare("SELECT word FROM redaction_words ORDER BY word")
            .map_err(|_| "读取自定义脱敏词失败")?;
        let rows = statement
            .query_map([], |row| row.get::<_, String>(0))
            .map_err(|_| "读取自定义脱敏词失败")?;
        Ok(rows.filter_map(|row| row.ok()).collect())
    }

    pub fn set_words(&self, words: &[String]) -> Result<Vec<String>, String> {
        let cleaned: Vec<String> = words
            .iter()
            .map(|word| word.trim().to_string())
            .filter(|word| word.chars().count() >= 2 && word.len() <= 128)
            .take(500)
            .collect();
        let _guard = self.lock.lock().map_err(|_| "脱敏记录锁不可用")?;
        let mut connection = Connection::open(&self.path).map_err(|_| "脱敏记录库不可用")?;
        let tx = connection
            .transaction()
            .map_err(|_| "写入自定义脱敏词失败")?;
        tx.execute("DELETE FROM redaction_words", [])
            .map_err(|_| "写入自定义脱敏词失败")?;
        for word in &cleaned {
            tx.execute(
                "INSERT OR IGNORE INTO redaction_words(word) VALUES(?1)",
                params![word],
            )
            .map_err(|_| "写入自定义脱敏词失败")?;
        }
        tx.commit().map_err(|_| "写入自定义脱敏词失败")?;
        Ok(cleaned)
    }

    pub fn list(&self, limit: usize) -> Result<Vec<RedactionLogEntry>, String> {
        let _guard = self.lock.lock().map_err(|_| "脱敏记录锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "脱敏记录库不可用")?;
        let mut statement = connection
            .prepare("SELECT id,kind,count,at_ms FROM redaction_log ORDER BY id DESC LIMIT ?1")
            .map_err(|_| "读取脱敏记录失败")?;
        let rows = statement
            .query_map([limit.min(500) as i64], |row| {
                let kind: String = row.get(1)?;
                Ok(RedactionLogEntry {
                    id: row.get(0)?,
                    kind_label: kind_label(&kind).to_string(),
                    kind,
                    count: row.get::<_, i64>(2)?.max(0) as u64,
                    at_ms: row.get::<_, i64>(3)?.max(0) as u64,
                })
            })
            .map_err(|_| "读取脱敏记录失败")?;
        let mut out = Vec::new();
        for row in rows {
            if let Ok(entry) = row {
                out.push(entry);
            }
        }
        Ok(out)
    }
}

fn kind_label(key: &str) -> &'static str {
    match key {
        "secret" => "密钥/令牌",
        "password" => "密码",
        "phone" => "手机号",
        "email" => "邮箱",
        "id_card" => "身份证号",
        "bank_card" => "银行卡号",
        "passport" => "护照号",
        "iban" => "IBAN 账号",
        "birthday" => "出生日期",
        "mac" => "MAC 地址",
        "serial" => "序列号",
        "ssn" => "社会安全号",
        "custom" => "自定义词",
        _ => "敏感信息",
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct RedactionInfo {
    pub enabled: bool,
    pub mode: String,
    pub title: String,
    pub description: String,
    pub log_note: String,
}

/// 多任务脱敏总控：维护任务 → 会话映射，并负责只含类型/数量的审计记录。
pub struct RedactionHub {
    sessions: Mutex<HashMap<u64, Arc<Session>>>,
    store: Option<Arc<RedactionStore>>,
    ephemeral: AtomicU64,
    /// 仅验收用故障注入开关（由 YANBAN_REDACTION_FAULT_TEST=1 的调试命令打开）。
    fault: AtomicBool,
}

impl RedactionHub {
    pub fn new(store: Option<Arc<RedactionStore>>) -> Arc<Self> {
        Arc::new(Self {
            sessions: Mutex::new(HashMap::new()),
            store,
            ephemeral: AtomicU64::new(0),
            fault: AtomicBool::new(false),
        })
    }

    pub fn memory() -> Arc<Self> {
        Self::new(None)
    }

    /// 任务内固定会话（task_id>0）。task_id==0 的一次性请求使用临时键，
    /// 返回实际使用的键，调用方在请求结束后调用 finish(key) 清理。
    pub fn begin(&self, task_id: u64) -> Result<(u64, Arc<Session>), String> {
        if self.fault.load(Ordering::Relaxed) {
            return Err(REDACTION_FAILED.to_string());
        }
        let key = if task_id == 0 {
            u64::MAX - self.ephemeral.fetch_add(1, Ordering::Relaxed) % 1_000_000
        } else {
            task_id
        };
        let mut sessions = self
            .sessions
            .lock()
            .map_err(|_| REDACTION_FAILED.to_string())?;
        if let Some(existing) = sessions.get(&key) {
            return Ok((key, existing.clone()));
        }
        let session = Session::with_words(self.custom_words());
        sessions.insert(key, session.clone());
        Ok((key, session))
    }

    pub fn session_for(&self, task_id: u64) -> Result<Arc<Session>, String> {
        self.begin(task_id).map(|(_, session)| session)
    }

    pub fn is_ephemeral_key(key: u64) -> bool {
        key >= u64::MAX - 1_000_000
    }

    pub fn finish(&self, task_id: u64) {
        if let Ok(mut sessions) = self.sessions.lock() {
            sessions.remove(&task_id);
        }
    }

    /// 一次性请求（task_id==0）的自动清理守卫：无论成功、失败还是提前返回，
    /// 临时会话都会在作用域结束时销毁，避免映射长期驻留。
    pub fn ephemeral_guard(self: &Arc<Self>, key: u64) -> EphemeralGuard {
        EphemeralGuard {
            hub: self.clone(),
            key,
        }
    }

    pub fn finish_all_ephemeral(&self) {
        if let Ok(mut sessions) = self.sessions.lock() {
            sessions.retain(|key, _| !Self::is_ephemeral_key(*key));
        }
    }

    pub fn log_counts(&self, counts: &[(Kind, usize)]) {
        if counts.is_empty() {
            return;
        }
        if let Some(store) = &self.store {
            let now = crate::usage::now_ms();
            if store.record(counts, now).is_err() {
                // 日志写入失败不包含任何原值；只提示记录不可用，不阻塞请求。
                eprintln!("脱敏记录写入失败（不包含原文）");
            }
        }
    }

    pub fn custom_words(&self) -> Vec<String> {
        match &self.store {
            Some(store) => store.words().unwrap_or_default(),
            None => Vec::new(),
        }
    }

    pub fn set_custom_words(&self, words: &[String]) -> Result<Vec<String>, String> {
        match &self.store {
            Some(store) => store.set_words(words),
            None => Err("脱敏记录库不可用".into()),
        }
    }

    /// 「试一试」预览（Magpie Try it）：用一次性会话脱敏样例文本，
    /// 不写脱敏记录、不保留映射，返回占位后的文本与类型计数。
    pub fn preview(&self, text: &str) -> Result<(String, Vec<(String, usize)>), String> {
        if self.fault.load(Ordering::Relaxed) {
            return Err(REDACTION_FAILED.to_string());
        }
        let session = Session::with_words(self.custom_words());
        let (masked, counts) = session.redact_text(&text.chars().take(4000).collect::<String>())?;
        Ok((
            masked,
            counts
                .into_iter()
                .map(|(kind, count)| (kind.label().to_string(), count))
                .collect(),
        ))
    }

    pub fn list(&self, limit: usize) -> Result<Vec<RedactionLogEntry>, String> {
        match &self.store {
            Some(store) => store.list(limit),
            None => Ok(Vec::new()),
        }
    }

    /// 验收故障注入：开启后所有脱敏入口返回固定拦截错误，请求不会发出。
    pub fn set_fault_for_test(&self, enabled: bool) {
        self.fault.store(enabled, Ordering::Relaxed);
    }

    pub fn info(&self) -> RedactionInfo {
        RedactionInfo {
            enabled: true,
            mode: "强制开启".into(),
            title: "发送前隐私脱敏".into(),
            description: "所有出站模型请求发送前在本机识别并替换密钥、密码、手机号、邮箱、身份证号、银行卡号、护照号、IBAN、出生日期、MAC 地址、序列号、社会安全号与自定义词；原文不出本机。此功能强制开启，没有关闭开关。".into(),
            log_note: "脱敏记录只保留类型、数量和时间，不保存原值或占位符映射。".into(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn redact_text(text: &str) -> String {
        let session = Session::new();
        session.redact_text(text).unwrap().0
    }

    #[test]
    fn detects_common_secret_formats() {
        for secret in [
            "sk-abcdefghijklmnop1234567890",
            "AKIAIOSFODNN7EXAMPLE",
            "LTAI5tAbCdEfGhIjKlMn",
            concat!("AKID", "z8krbsJ5yKBZQpn74WFkmLPx3gnPhESA"),
            "AIzaSyA1234567890abcdefghijklmnopqrstu",
            "ghp_abcdefghijklmnopqrstuvwxyz1234567890",
            "glpat-abcdefghijklmnopqrst",
            "xoxb-1234567890-abcdefghij",
            "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk",
            "Bearer abcdefghijklmnopqrstuvwxyz123456",
        ] {
            let output = redact_text(&format!("值为 {secret} 请保密"));
            assert!(!output.contains(secret), "should redact {secret}: {output}");
            assert!(output.contains("{{SECRET_1}}"), "placeholder missing: {output}");
        }
    }

    #[test]
    fn password_context_rules_only_touch_values() {
        let output = redact_text("密码是 abc12345，请记住；let passwd = load_password(); 变量名不要动");
        assert!(output.contains("{{PASSWORD_1}}"));
        assert!(!output.contains("abc12345"));
        assert!(output.contains("load_password"), "code variable must stay: {output}");
        assert!(output.contains("passwd"));
    }

    #[test]
    fn id_card_requires_valid_checksum() {
        let valid = "11010519491231002X";
        assert!(valid_id_card(valid));
        let output = redact_text(&format!("身份证 {valid}"));
        assert!(output.contains("{{ID_1}}"));
        let invalid = "110105194912310021";
        assert!(!valid_id_card(invalid));
        let output = redact_text(&format!("订单号 {invalid}"));
        assert!(!output.contains("{{ID_1}}"));
        assert!(output.contains(invalid), "invalid checksum must not be redacted: {output}");
    }

    #[test]
    fn bank_card_requires_luhn_and_avoids_plain_numbers() {
        assert!(valid_bank_card("4111 1111 1111 1111"));
        let output = redact_text("卡号 4111 1111 1111 1111");
        assert!(output.contains("{{BANK_1}}"), "{output}");
        let bad = "4111 1111 1111 1112";
        assert!(!valid_bank_card(bad));
        let output = redact_text(&format!("流水号 {bad}"));
        assert!(!output.contains("{{BANK_1}}"));
        // 普通数字串、版本号、代码变量名不得误脱。
        for safe in ["版本 1.2.3", "订单 202612190001", "let api_key = load_key();"] {
            let output = redact_text(safe);
            assert!(!output.contains("{{"), "false positive: {safe} => {output}");
        }
    }

    #[test]
    fn phone_and_email_are_redacted() {
        let output = redact_text("联系 13800138000 或 user.name+tag@example.com");
        assert!(output.contains("{{PHONE_1}}"));
        assert!(output.contains("{{EMAIL_1}}"));
        assert!(!output.contains("13800138000"));
        assert!(!output.contains("user.name+tag@example.com"));
    }

    #[test]
    fn same_value_uses_same_placeholder_in_task() {
        let session = Session::new();
        let (first, _) = session.redact_text("sk-abcdefghijklmnop1234567890 和 13800138000").unwrap();
        let (second, _) = session
            .redact_text("再次出现 sk-abcdefghijklmnop1234567890，手机 13800138000")
            .unwrap();
        assert!(first.contains("{{SECRET_1}}"));
        assert!(second.contains("{{SECRET_1}}"), "{second}");
        assert!(second.contains("{{PHONE_1}}"), "{second}");
        assert!(!second.contains("{{SECRET_2}}"));
    }

    #[test]
    fn restore_roundtrip_keeps_original_text() {
        let session = Session::new();
        let original = "密钥 sk-abcdefghijklmnop1234567890，手机 13800138000，邮箱 a@b.com";
        let (redacted, _) = session.redact_text(original).unwrap();
        assert_ne!(redacted, original);
        assert_eq!(session.restore_text(&redacted), original);
        let mut value = serde_json::json!({"content": redacted, "nested": {"x": "a@b.com"}});
        session.restore_value(&mut value);
        assert!(value["content"].as_str().unwrap().contains("sk-abcdefghijklmnop1234567890"));
        assert_eq!(value["nested"]["x"], "a@b.com");
    }


    #[test]
    fn cookie_and_authorization_headers_are_masked() {
        // 任务24 magpie 机制：Set-Cookie 只打 name=value，属性保留。
        let out = redact_text("Set-Cookie: session=abc123def456; Path=/; HttpOnly; Secure");
        assert!(!out.contains("abc123def456"), "{out}");
        assert!(out.contains("Path=/") && out.contains("HttpOnly"), "{out}");
        // Cookie 整行（含 curl -H 形式）。
        let out = redact_text("curl -H 'Cookie: sid=xyz98765; theme=dark' https://example.com");
        assert!(!out.contains("xyz98765") && !out.contains("theme=dark"), "{out}");
        // curl -b 形式。
        let out = redact_text("curl -b 'session=tok12345678' https://example.com");
        assert!(!out.contains("tok12345678"), "{out}");
        // Authorization Basic/裸值。
        let basic = format!("Authorization: Basic {}", "dXNlcjpwYXNzd29yZA==");
        let out = redact_text(&basic);
        assert!(!out.contains("dXNlcjpwYXNzd29yZA"), "{out}");
        let raw = format!("Authorization: {}", "abcdef0123456789abcdef01");
        let out = redact_text(&raw);
        assert!(!out.contains("abcdef0123456789abcdef01"), "{out}");
    }

    #[test]
    fn google_oauth_and_aws_sso_tokens_are_masked() {
        let google = format!("ya29.{}", "A0ARrdaM-abcdefghijklmnopqrstuvwxyz0123456789");
        let out = redact_text(&format!("token {google} end"));
        assert!(!out.contains(&google), "{out}");
        let refresh = format!("1//{}", "0eXampleRefreshTokenValue0123456789abcd");
        let out = redact_text(&format!("refresh {refresh} end"));
        assert!(!out.contains(&refresh), "{out}");
        let sso = format!("x-amz-sso_bearer_token: {}", "aorAAAAAExampleSsoToken0123456789");
        let out = redact_text(&sso);
        assert!(!out.contains("aorAAAAAExampleSsoToken"), "{out}");
        let ctx = format!("aws_sso_access_token={}", "ExampleSsoAccessToken0123456789");
        let out = redact_text(&ctx);
        assert!(!out.contains("ExampleSsoAccessToken"), "{out}");
    }

    #[test]
    fn share_link_query_keys_and_har_cookies_are_masked() {
        let out = redact_text("https://docs.example.com/share/abc?key=ShareKey0123456789&lang=zh");
        assert!(!out.contains("ShareKey0123456789"), "{out}");
        assert!(out.contains("lang=zh"), "{out}");
        let har = r#"{"cookies":[{"name":"session_id","value":"harCookieValue0123","domain":"x"}]}"#;
        let out = redact_text(har);
        assert!(!out.contains("harCookieValue0123"), "{out}");
        let har2 = r#"{"value":"harCookieValue9876","name":"auth_token"}"#;
        let out = redact_text(har2);
        assert!(!out.contains("harCookieValue9876"), "{out}");
    }

    #[test]
    fn false_positives_stay_untouched() {
        // 科学计数法/小数/简单数学式不打码。
        for safe in [
            "结果 1.3800138000e10 与 3.141592653589793",
            "计算 12345678901 + 1 = 12345678902",
            "cursor=eyJwYWdlIjoyLCJvZmZzZXQiOjEwMH0",
            "统一社会信用代码 91110108MA01ABCD2X",
            "version 1.2.3 build 20261221",
        ] {
            let out = redact_text(safe);
            assert!(!out.contains("{{"), "false positive: {safe} => {out}");
        }
    }

    #[test]
    fn signature_fields_are_never_redacted_or_restored() {
        let session = Session::new();
        let sig = format!("{}-{}", "sk", "signaturefieldvalue0123456789");
        let value = serde_json::json!({
            "type": "thinking",
            "thinking": "call me 13800138000",
            "signature": sig,
            "nested": {"thinking_signature": sig}
        });
        let (redacted, _) = session.redact_value(&value).unwrap();
        assert_eq!(redacted["signature"], sig, "signature must pass through untouched");
        assert_eq!(redacted["nested"]["thinking_signature"], sig);
        assert!(redacted["thinking"].as_str().unwrap().contains("{{PHONE_1}}"));
        let mut restored = redacted.clone();
        session.restore_value(&mut restored);
        assert_eq!(restored["signature"], sig);
        assert!(restored["thinking"].as_str().unwrap().contains("13800138000"));
    }

    #[test]
    fn streaming_restorer_handles_split_placeholders() {
        let session = Session::new();
        let (redacted, _) = session
            .redact_text("请回复 sk-abcdefghijklmnop1234567890 和 13800138000")
            .unwrap();
        let secret_at = redacted.find("{{SECRET_1}}").unwrap();
        let split = secret_at + 3;
        let chunks = [
            redacted[..split].to_string(),
            redacted[split..split + 4].to_string(),
            redacted[split + 4..].to_string(),
        ];
        let mut restorer = session.stream_restorer();
        let mut output = String::new();
        for chunk in chunks {
            let delta = restorer
                .push(crate::generation::Delta { text: chunk, reasoning: String::new() })
                .unwrap();
            output.push_str(&delta.text);
        }
        output.push_str(&restorer.flush().unwrap().text);
        assert_eq!(output, "请回复 sk-abcdefghijklmnop1234567890 和 13800138000");
    }

    #[test]
    fn engine_failure_returns_fixed_error() {
        let session = Session::new();
        // 人为让映射锁中毒，模拟引擎内部故障。
        let poisoned = session.clone();
        let _ = std::thread::spawn(move || {
            let _guard = poisoned.mapping.lock().unwrap();
            panic!("test poison");
        })
        .join();
        let error = session.redact_text("sk-abcdefghijklmnop1234567890").unwrap_err();
        assert_eq!(error, REDACTION_FAILED);
    }

    #[test]
    fn redaction_log_never_stores_original_values() {
        let dir = std::env::temp_dir().join(format!(
            "yanban-redaction-test-{}-{}",
            std::process::id(),
            crate::usage::now_ms()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("yanban.db");
        let store = Arc::new(RedactionStore::open(path.clone()).unwrap());
        let hub = RedactionHub::new(Some(store));
        let session = hub.session_for(7).unwrap();
        let original = "sk-abcdefghijklmnop1234567890 13800138000";
        let (_, counts) = session.redact_text(original).unwrap();
        hub.log_counts(&counts);
        let rows = hub.list(10).unwrap();
        assert_eq!(rows.len(), 2);
        let raw = std::fs::read(&path).unwrap();
        let text = String::from_utf8_lossy(&raw);
        assert!(!text.contains("sk-abcdefghijklmnop1234567890"));
        assert!(!text.contains("13800138000"));
        assert!(!text.contains("{{SECRET_1}}"));
        hub.finish(7);
        let _ = std::fs::remove_dir_all(&dir);
    }
    #[test]
    fn magpie_categories_mask_and_restore() {
        // 1.3.4 Magpie 类别补齐：护照/IBAN/生日/MAC/序列号/SSN。
        let session = Session::new();
        let text = "护照号 E12345678，IBAN DE89370400440532013000，生日 1990-05-06，MAC 3C:7A:9F:12:34:56，序列号: SN-8842-XY，SSN 078-05-1120";
        let (masked, counts) = session.redact_text(text).unwrap();
        for raw in ["E12345678", "DE89370400440532013000", "1990-05-06", "3C:7A:9F:12:34:56", "SN-8842-XY", "078-05-1120"] {
            assert!(!masked.contains(raw), "leaked {raw}: {masked}");
        }
        assert_eq!(counts.iter().map(|(_, n)| n).sum::<usize>(), 6, "{masked}");
        assert_eq!(session.restore_text(&masked), text);
        // 校验不过的不误伤：假 IBAN、无效 SSN 号段、普通日期。
        let plain = redact_text("编号 DE12370400440532013000，代码 666-05-1120，日期 2026-12-22");
        assert!(plain.contains("2026-12-22"), "{plain}");
        assert!(plain.contains("666-05-1120"), "{plain}");
    }

    #[test]
    fn custom_words_mask_case_insensitive_and_preview() {
        let session = Session::with_words(vec!["玄武项目".into(), "CodenameX".into()]);
        let (masked, _) = session
            .redact_text("玄武项目用 codenamex 代号")
            .unwrap();
        assert!(!masked.contains("玄武项目"));
        assert!(!masked.to_lowercase().contains("codenamex"));
        assert_eq!(
            session.restore_text(&masked),
            "玄武项目用 codenamex 代号"
        );
        let hub = RedactionHub::memory();
        let (preview, counts) = hub.preview("手机 13800138000").unwrap();
        assert!(!preview.contains("13800138000"));
        assert_eq!(counts, vec![("手机号".to_string(), 1)]);
    }
}
