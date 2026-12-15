//! Read-only quota aggregation and measured requests. Shared by Windows/Android.
//! Absence is never zero; account allowances never become per-model allowances.
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    collections::BTreeMap,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

pub const SCHEMA_VERSION: u32 = 1;
pub const REFRESH_MS: u64 = 60_000;
pub const STALE_MS: u64 = 300_000;
const MAX_BODY: usize = 4 * 1024 * 1024;

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum State {
    Known,
    Partial,
    Unknown,
    Stale,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Bucket {
    pub id: String,
    pub label: String,
    pub model: Option<String>,
    pub used: Option<f64>,
    pub remaining: Option<f64>,
    pub total: Option<f64>,
    pub unit: String,
    pub remaining_percent: Option<f64>,
    pub resets_at_ms: Option<u64>,
    pub updated_at_ms: Option<u64>,
    pub checked_at_ms: u64,
    pub source: String,
    pub state: State,
    pub reason: String,
    pub severity: String,
}
impl Bucket {
    pub fn unknown(id: &str, label: &str, source: &str, reason: &str, now: u64) -> Self {
        Self {
            id: id.into(),
            label: label.into(),
            model: None,
            used: None,
            remaining: None,
            total: None,
            unit: String::new(),
            remaining_percent: None,
            resets_at_ms: None,
            updated_at_ms: None,
            checked_at_ms: now,
            source: source.into(),
            state: State::Unknown,
            reason: reason.into(),
            severity: "unknown".into(),
        }
    }
    pub fn normalize(&mut self, now: u64) {
        for x in [&mut self.used, &mut self.remaining, &mut self.total] {
            if x.is_some_and(|v| !v.is_finite() || v < 0.) {
                *x = None;
            }
        }
        if self
            .remaining_percent
            .is_some_and(|v| !v.is_finite() || !(0.0..=100.0).contains(&v))
        {
            self.remaining_percent = None;
        }
        if let (Some(total), Some(used)) = (self.total, self.used) {
            if self.remaining.is_none() {
                self.remaining = Some((total - used).max(0.));
            }
        }
        if let (Some(total), Some(left)) = (self.total, self.remaining) {
            if self.used.is_none() && left <= total {
                self.used = Some(total - left);
            }
            if total > 0. && self.remaining_percent.is_none() {
                self.remaining_percent = Some((left / total * 100.).clamp(0., 100.));
            }
        }
        self.state = if self.used.is_none()
            && self.remaining.is_none()
            && self.total.is_none()
            && self.remaining_percent.is_none()
        {
            State::Unknown
        } else if self.remaining_percent.is_some() {
            State::Known
        } else {
            State::Partial
        };
        if self.state != State::Unknown
            && (self
                .updated_at_ms
                .is_some_and(|t| now.saturating_sub(t) > STALE_MS)
                || self.resets_at_ms.is_some_and(|t| t <= now))
        {
            self.state = State::Stale;
            self.reason = "数据已过期，等待来源更新；不能视为当前可用额度".into();
        }
        self.severity = if self.state == State::Stale {
            "stale"
        } else {
            match self.remaining_percent {
                Some(p) if p <= 10. => "critical",
                Some(p) if p <= 20. => "warning",
                Some(_) => "normal",
                None => "unknown",
            }
        }
        .into();
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Measured {
    pub channel_id: String,
    pub model: String,
    pub task_id: Option<u64>,
    pub requests: u64,
    pub succeeded: u64,
    pub failed: u64,
    pub duration_ms: u64,
    pub reported_requests: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub total_tokens: u64,
    pub updated_at_ms: u64,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ModelUsage {
    pub model: String,
    pub requests: Option<u64>,
    pub tokens: Option<u64>,
    pub source: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Group {
    pub id: String,
    pub name: String,
    pub note: String,
    pub buckets: Vec<Bucket>,
    pub models: Vec<ModelUsage>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Snapshot {
    pub schema_version: u32,
    pub version: String,
    pub checked_at_ms: u64,
    pub elapsed_ms: u64,
    pub auto_refresh_ms: u64,
    pub timeout_ms: u64,
    pub groups: Vec<Group>,
    pub session_started_at_ms: u64,
    pub measured: Vec<Measured>,
}
pub struct Hub {
    snapshot: Mutex<Snapshot>,
    measured: Mutex<BTreeMap<String, Measured>>,
    refreshing: tokio::sync::Mutex<()>,
}
pub fn now_ms() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}
impl Hub {
    pub fn new() -> Arc<Self> {
        let now = now_ms();
        Arc::new(Self {
            snapshot: Mutex::new(Snapshot {
                schema_version: SCHEMA_VERSION,
                version: crate::VERSION.into(),
                checked_at_ms: 0,
                elapsed_ms: 0,
                auto_refresh_ms: REFRESH_MS,
                timeout_ms: 8_000,
                groups: presets(now),
                session_started_at_ms: now,
                measured: vec![],
            }),
            measured: Mutex::new(BTreeMap::new()),
            refreshing: tokio::sync::Mutex::new(()),
        })
    }
    pub fn snapshot(&self) -> Result<Snapshot, String> {
        let mut s = self.snapshot.lock().map_err(|_| "用量状态不可用")?.clone();
        for g in &mut s.groups {
            for b in &mut g.buckets {
                b.normalize(now_ms());
            }
        }
        s.measured = self
            .measured
            .lock()
            .map_err(|_| "会话统计不可用")?
            .values()
            .cloned()
            .collect();
        Ok(s)
    }
    pub fn begin(self: &Arc<Self>, channel: &str, model: &str, task: Option<u64>) -> RequestGuard {
        RequestGuard {
            hub: self.clone(),
            channel: channel.into(),
            model: model.into(),
            task,
            started: Instant::now(),
            tokens: None,
            success: false,
        }
    }
    /// Serializes concurrent refreshes and joins their result; no overlapping probes.
    pub async fn refresh(&self, config: Config) -> Result<Snapshot, String> {
        let Ok(_guard) = self.refreshing.try_lock() else {
            let _wait = self.refreshing.lock().await;
            return self.snapshot();
        };
        let start = Instant::now();
        let now = now_ms();
        let mut groups = presets(now);
        let (upstream, magpie, deepseek, ollama, studio, xingchi) = tokio::join!(
            optional_json(config.upstream.as_deref(), config.upstream_key.as_deref()),
            magpie_probe(&config.magpie_url),
            optional_json(
                config.deepseek_url.as_deref(),
                config.deepseek_key.as_deref()
            ),
            get_json(&config.ollama_url, None),
            get_json(&config.studio_url, None),
            optional_json(config.xingchi_url.as_deref(), config.xingchi_key.as_deref())
        );
        // First collect fallback sources, then overlay the explicitly configured 研伴 interface.
        apply_magpie(&mut groups, magpie, now);
        apply_deepseek(&mut groups, deepseek, config.deepseek_key.is_some(), now);
        apply_local(&mut groups, ollama, studio);
        if !config.magpie_models.is_empty() {
            let g = group_mut(&mut groups, "magpie");
            for model in config.magpie_models.iter().take(64) {
                if !g.models.iter().any(|m| &m.model == model) {
                    g.models.push(ModelUsage {
                        model: safe_label(model),
                        requests: None,
                        tokens: None,
                        source: "Magpie 导入模型清单；未报告用量".into(),
                    });
                }
            }
        }
        if config.xingchi_url.is_some() {
            let g = group_mut(&mut groups, "xingchi");
            g.buckets = match xingchi {
                Ok(Some(v)) => parse_normalized_buckets(&v, "星驰已配置用量接口", now),
                Err(e) => vec![Bucket::unknown(
                    "xingchi",
                    "账户额度",
                    "星驰已配置用量接口",
                    e.label(),
                    now,
                )],
                _ => vec![],
            };
            if g.buckets.is_empty() {
                g.buckets.push(Bucket::unknown(
                    "xingchi",
                    "账户额度",
                    "星驰已配置用量接口",
                    "接口未报告可识别的额度字段",
                    now,
                ));
            }
        }
        if config.upstream.is_some() {
            match upstream {
                Ok(Some(v)) => overlay(&mut groups, &v, now),
                Err(e) => {
                    let b = Bucket::unknown(
                        "yanban-source",
                        "研伴接口",
                        "研伴用量接口",
                        e.label(),
                        now,
                    );
                    group_mut(&mut groups, "xingchi").buckets.push(b);
                }
                _ => {}
            }
        }
        let mut s = self.snapshot.lock().map_err(|_| "用量状态不可用")?;
        s.groups = groups;
        s.checked_at_ms = now_ms();
        s.elapsed_ms = start.elapsed().as_millis() as u64;
        drop(s);
        self.snapshot()
    }
}
pub struct RequestGuard {
    hub: Arc<Hub>,
    channel: String,
    model: String,
    task: Option<u64>,
    started: Instant,
    tokens: Option<(u64, u64, u64)>,
    success: bool,
}
impl RequestGuard {
    pub fn complete(&mut self, body: Option<&Value>, success: bool) {
        self.success = success;
        self.tokens = body.and_then(|b| b.get("usage")).and_then(|u| {
            let input = u
                .get("input_tokens")
                .or_else(|| u.get("prompt_tokens"))
                .and_then(Value::as_u64)?;
            let output = u
                .get("output_tokens")
                .or_else(|| u.get("completion_tokens"))
                .and_then(Value::as_u64)?;
            let total = u
                .get("total_tokens")
                .and_then(Value::as_u64)
                .unwrap_or(input.saturating_add(output));
            Some((input, output, total))
        });
    }
}
impl Drop for RequestGuard {
    fn drop(&mut self) {
        if let Ok(mut stats) = self.hub.measured.lock() {
            let key = format!("{}|{}|{:?}", self.channel, self.model, self.task);
            let m = stats.entry(key).or_insert_with(|| Measured {
                channel_id: self.channel.clone(),
                model: safe_label(&self.model),
                task_id: self.task,
                ..Default::default()
            });
            m.requests += 1;
            m.duration_ms += self.started.elapsed().as_millis() as u64;
            m.updated_at_ms = now_ms();
            if self.success {
                m.succeeded += 1;
            } else {
                m.failed += 1;
            }
            if let Some((i, o, t)) = self.tokens {
                m.reported_requests += 1;
                m.input_tokens = m.input_tokens.saturating_add(i);
                m.output_tokens = m.output_tokens.saturating_add(o);
                m.total_tokens = m.total_tokens.saturating_add(t);
            }
        }
    }
}
#[derive(Default)]
pub struct Config {
    pub upstream: Option<String>,
    pub upstream_key: Option<String>,
    pub magpie_url: String,
    pub magpie_models: Vec<String>,
    pub xingchi_url: Option<String>,
    pub xingchi_key: Option<String>,
    pub deepseek_url: Option<String>,
    pub deepseek_key: Option<String>,
    pub ollama_url: String,
    pub studio_url: String,
}
// No Debug/Serialize: keys are memory-only, never returned to UI or diagnostics.
impl Config {
    pub fn from_env(magpie: Option<&crate::magpie::MagpieConfig>) -> Self {
        let env = |n| std::env::var(n).ok().filter(|s| !s.trim().is_empty());
        let magpie_url = env("YANBAN_USAGE_MAGPIE_URL")
            .or_else(|| {
                magpie.map(|m| {
                    m.base_url
                        .trim_end_matches("/v1")
                        .trim_end_matches('/')
                        .to_string()
                })
            })
            .unwrap_or_else(discover_magpie);
        let deepseek_key = env("DEEPSEEK_API_KEY");
        Self {
            upstream: env("YANBAN_USAGE_URL"),
            upstream_key: env("YANBAN_USAGE_KEY"),
            magpie_url,
            magpie_models: magpie.map(|m| m.models.clone()).unwrap_or_default(),
            xingchi_url: env("YANBAN_XINGCHI_USAGE_URL"),
            xingchi_key: env("YANBAN_XINGCHI_USAGE_KEY"),
            deepseek_url: deepseek_key
                .as_ref()
                .map(|_| "https://api.deepseek.com/user/balance".into()),
            deepseek_key,
            ollama_url: env("YANBAN_USAGE_OLLAMA_URL")
                .unwrap_or_else(|| "http://127.0.0.1:11434/api/tags".into()),
            studio_url: env("YANBAN_USAGE_STUDIO_URL")
                .unwrap_or_else(|| "http://127.0.0.1:1234/v1/models".into()),
        }
    }
}
fn discover_magpie() -> String {
    // Only a bounded gateway descriptor, never providers.json/logins.json.
    let paths = std::env::var_os("MAGPIE_HOME")
        .map(std::path::PathBuf::from)
        .into_iter()
        .chain(std::env::var_os("APPDATA").map(|p| std::path::PathBuf::from(p).join("magpie")))
        .chain(if cfg!(windows) {
            Some(std::path::PathBuf::from("D:/MagpieData/magpie"))
        } else {
            None
        });
    for root in paths {
        let p = root.join("config/gateway.json");
        if std::fs::metadata(&p).is_ok_and(|m| m.len() <= 16384) {
            if let Ok(bytes) = std::fs::read(&p) {
                if let Ok(v) = serde_json::from_slice::<Value>(&bytes) {
                    if let Some(addr) = v["addr"].as_str() {
                        if let Ok(a) = addr.parse::<std::net::SocketAddr>() {
                            if a.ip().is_loopback() {
                                return format!("http://{a}");
                            }
                        }
                    }
                }
            }
        }
    }
    "http://127.0.0.1:3425".into()
}
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum FetchError {
    Timeout,
    Unavailable,
    Auth,
    Invalid,
    Unsupported,
}
impl FetchError {
    pub fn label(self) -> &'static str {
        match self {
            Self::Timeout => "读取超时，额度未知，可刷新重试",
            Self::Unavailable => "来源暂不可达，额度未知",
            Self::Auth => "来源未授权，额度未知",
            Self::Invalid => "来源数据无效，额度未知",
            Self::Unsupported => "来源未提供额度接口，额度未知",
        }
    }
}
pub fn safe_url(url: &str) -> Result<reqwest::Url, FetchError> {
    let u = reqwest::Url::parse(url).map_err(|_| FetchError::Invalid)?;
    if !u.username().is_empty()
        || u.password().is_some()
        || u.query().is_some()
        || u.fragment().is_some()
    {
        return Err(FetchError::Invalid);
    }
    let loopback = u.host_str().is_some_and(|h| {
        h == "localhost"
            || h.trim_matches(['[', ']'])
                .parse::<std::net::IpAddr>()
                .is_ok_and(|ip| ip.is_loopback())
    });
    if u.scheme() != "https" && !(u.scheme() == "http" && loopback) {
        return Err(FetchError::Invalid);
    }
    Ok(u)
}
pub async fn get_json(url: &str, key: Option<&str>) -> Result<Value, FetchError> {
    let url = safe_url(url)?;
    tokio::time::timeout(Duration::from_secs(8), async {
        let client = reqwest::Client::builder()
            .http1_only()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(Duration::from_secs(2))
            .timeout(Duration::from_secs(8))
            .build()
            .map_err(|_| FetchError::Unavailable)?;
        let mut req = client.get(url).header("Accept", "application/json");
        if let Some(k) = key {
            req = req.bearer_auth(k);
        }
        let mut r = req.send().await.map_err(|e| {
            if e.is_timeout() {
                FetchError::Timeout
            } else {
                FetchError::Unavailable
            }
        })?;
        match r.status().as_u16() {
            401 | 403 => return Err(FetchError::Auth),
            404 | 405 => return Err(FetchError::Unsupported),
            200..=299 => {}
            _ => return Err(FetchError::Unavailable),
        }
        if r.content_length().is_some_and(|n| n > MAX_BODY as u64) {
            return Err(FetchError::Invalid);
        }
        let mut bytes = Vec::new();
        while let Some(chunk) = r.chunk().await.map_err(|_| FetchError::Unavailable)? {
            if bytes.len() + chunk.len() > MAX_BODY {
                return Err(FetchError::Invalid);
            }
            bytes.extend_from_slice(&chunk);
        }
        serde_json::from_slice(&bytes).map_err(|_| FetchError::Invalid)
    })
    .await
    .map_err(|_| FetchError::Timeout)?
}
async fn optional_json(url: Option<&str>, key: Option<&str>) -> Result<Option<Value>, FetchError> {
    match url {
        Some(u) => get_json(u, key).await.map(Some),
        None => Ok(None),
    }
}
type MagpieResult = (
    Result<Value, FetchError>,
    Result<Value, FetchError>,
    Result<Value, FetchError>,
);
async fn magpie_probe(url: &str) -> MagpieResult {
    let base = url.trim_end_matches('/');
    let quotas = format!("{base}/v1/magpie/quotas");
    let usage = format!("{base}/v1/magpie/usage");
    let models = format!("{base}/v1/models");
    tokio::join!(
        get_json(&quotas, None),
        get_json(&usage, None),
        get_json(&models, None)
    )
}
fn safe_label(s: &str) -> String {
    if s.contains('@') || s.contains("Bearer ") || s.contains("sk-") || s.contains("://") {
        return "已隐藏敏感标识".into();
    }
    s.chars().filter(|c| !c.is_control()).take(100).collect()
}
fn number(v: &Value) -> Option<f64> {
    v.as_f64()
        .or_else(|| v.as_str()?.parse().ok())
        .filter(|n| n.is_finite() && *n >= 0.)
}
fn timestamp(v: &Value) -> Option<u64> {
    if let Some(n) = v.as_u64() {
        return Some(if n < 100_000_000_000 { n * 1000 } else { n });
    }
    chrono::DateTime::parse_from_rfc3339(v.as_str()?)
        .ok()
        .and_then(|d| u64::try_from(d.timestamp_millis()).ok())
}
fn group_mut<'a>(g: &'a mut [Group], id: &str) -> &'a mut Group {
    g.iter_mut()
        .find(|g| g.id == id)
        .expect("known preset group")
}
fn presets(now: u64) -> Vec<Group> {
    let specs = [
        (
            "xingchi",
            "星驰直连",
            "gpt-6.3-astra · persistent；额度不等于本地 token 统计",
            "账户额度",
            "星驰 / 研伴接口",
            "尚未配置可核验的用量接口；模型调用成功不代表额度已知",
        ),
        (
            "magpie",
            "Magpie",
            "账户额度与各模型用量分别列出，避免重复计算共享池",
            "账户额度",
            "Magpie /v1/magpie/quotas",
            "正在等待来源",
        ),
        (
            "chatgpt-codex",
            "ChatGPT / Codex",
            "订阅额度和 API 额度不同；不读取浏览器登录态",
            "订阅额度",
            "研伴接口 / Magpie codex",
            "未获得订阅额度来源或授权",
        ),
        (
            "antigravity",
            "Antigravity",
            "仅采用来源报告的模型窗口",
            "模型额度",
            "研伴接口 / Magpie antigravity",
            "未获得可核验的模型额度来源",
        ),
        (
            "deepseek",
            "DeepSeek",
            "余额单独显示；不推算总充值与已用金额",
            "账户余额",
            "DeepSeek GET /user/balance",
            "未配置 DEEPSEEK_API_KEY",
        ),
        (
            "domestic",
            "国产供应商",
            "预设仅代表可显示的供应商，未接入额度不填数值",
            "供应商额度",
            "研伴接口 / Magpie",
            "尚未接入",
        ),
        (
            "local",
            "本地模型",
            "模型列表来自本机服务；未计量不代表无限额度",
            "运行额度",
            "Ollama / LM Studio",
            "本地服务没有账户额度接口",
        ),
    ];
    specs
        .into_iter()
        .map(|(id, name, note, label, source, reason)| Group {
            id: id.into(),
            name: name.into(),
            note: note.into(),
            buckets: if id == "domestic" {
                [
                    "阿里云百炼 / 通义",
                    "火山方舟 / 豆包",
                    "智谱 GLM",
                    "月之暗面 Kimi",
                    "MiniMax",
                    "腾讯混元",
                    "百度千帆",
                    "硅基流动",
                ]
                .iter()
                .enumerate()
                .map(|(i, n)| Bucket::unknown(&format!("domestic-{i}"), n, source, reason, now))
                .collect()
            } else {
                vec![Bucket::unknown(id, label, source, reason, now)]
            },
            models: vec![],
        })
        .collect()
}
fn provider_group(provider: &str) -> &'static str {
    match provider
        .to_lowercase()
        .replace(['_', '-', ' '], "")
        .as_str()
    {
        "xingchi" | "星驰" => "xingchi",
        "codex" | "chatgpt" | "openaicodex" => "chatgpt-codex",
        "antigravity" | "agy" => "antigravity",
        "deepseek" => "deepseek",
        "alibaba" | "qwen" | "dashscope" | "doubao" | "volcengine" | "zhipu" | "glm" | "kimi"
        | "moonshot" | "minimax" | "tencent" | "hunyuan" | "baidu" | "siliconflow" => "domestic",
        _ => "magpie",
    }
}
fn apply_magpie(groups: &mut [Group], (quotas, usage, models): MagpieResult, now: u64) {
    match quotas {
        Ok(v) => {
            let rows = v["data"].as_array();
            let mut count = 0;
            if let Some(rows) = rows {
                for (a, row) in rows.iter().take(100).enumerate() {
                    let Some(provider) = row["provider"].as_str() else {
                        continue;
                    };
                    let id = provider_group(provider);
                    let g = group_mut(groups, id);
                    if id != "domestic"
                        && g.buckets.iter().all(|b| {
                            b.state == State::Unknown && b.source != "Magpie /v1/magpie/quotas"
                        })
                    {
                        g.buckets.clear();
                    }
                    if g.buckets.len() == 1 && g.buckets[0].id == "magpie" {
                        g.buckets.clear();
                    }
                    let failed = row["readError"].as_str().is_some_and(|s| !s.is_empty())
                        || row["readDeferred"].as_bool() == Some(true);
                    if let Some(windows) = row["windows"].as_array() {
                        for (i, w) in windows.iter().take(32).enumerate() {
                            let label = format!(
                                "{} · {}",
                                safe_label(provider),
                                safe_label(w["name"].as_str().unwrap_or("额度窗口"))
                            );
                            let mut b = Bucket::unknown(
                                &format!("magpie-{a}-{i}"),
                                &label,
                                "Magpie /v1/magpie/quotas",
                                "来源未报告数值",
                                now,
                            );
                            b.updated_at_ms =
                                timestamp(&row["readAt"]).or_else(|| timestamp(&row["asOf"]));
                            b.resets_at_ms = timestamp(&w["resetsAt"]);
                            if !failed {
                                b.used = number(&w["amount"]);
                                b.total = number(&w["limit"]);
                                b.unit = safe_label(w["unit"].as_str().unwrap_or(""));
                                b.remaining_percent = number(&w["remaining"]).or_else(|| {
                                    number(&w["used"]).filter(|p| *p <= 100.).map(|p| 100. - p)
                                });
                                if b.total.is_some() && b.used.is_none() {
                                    b.used = b
                                        .total
                                        .zip(b.remaining_percent)
                                        .map(|(t, p)| t * (100. - p) / 100.);
                                }
                                if b.unit.is_empty() && b.remaining_percent.is_some() {
                                    b.unit = "%".into();
                                    b.total = Some(100.);
                                    b.remaining = b.remaining_percent;
                                    b.used = b.remaining_percent.map(|p| 100. - p);
                                }
                            } else {
                                b.reason = "来源报告读取失败或延迟，额度未知".into();
                            }
                            b.normalize(now);
                            if b.state != State::Unknown && b.state != State::Stale {
                                b.reason = "来源报告的账户窗口；共享池不会复制到各模型".into();
                            }
                            g.buckets.push(b);
                            count += 1;
                        }
                    }
                }
            }
            let g = group_mut(groups, "magpie");
            if count == 0 {
                g.buckets = vec![Bucket::unknown(
                    "magpie",
                    "账户额度",
                    "Magpie /v1/magpie/quotas",
                    "接口未报告额度窗口",
                    now,
                )];
            }
        }
        Err(e) => {
            group_mut(groups, "magpie").buckets = vec![Bucket::unknown(
                "magpie",
                "账户额度",
                "Magpie /v1/magpie/quotas",
                e.label(),
                now,
            )]
        }
    }
    let g = group_mut(groups, "magpie");
    if let Ok(v) = usage {
        if let Some(rows) = v["models"].as_array() {
            for row in rows.iter().take(500) {
                if let Some(model) = row["id"].as_str().or_else(|| row["model"].as_str()) {
                    let tokens = ["input", "output", "cache_read", "cache_write"]
                        .iter()
                        .map(|k| row[*k].as_u64())
                        .collect::<Option<Vec<_>>>()
                        .map(|n| n.into_iter().fold(0u64, u64::saturating_add));
                    g.models.push(ModelUsage {
                        model: safe_label(model),
                        requests: row["calls"].as_u64(),
                        tokens,
                        source: "Magpie /v1/magpie/usage · 网关累计，非本次会话".into(),
                    });
                }
            }
        }
    }
    if let Ok(v) = models {
        if let Some(rows) = v["data"].as_array() {
            for row in rows.iter().take(500) {
                if let Some(id) = row["id"].as_str() {
                    let id = safe_label(id);
                    if !g.models.iter().any(|m| m.model == id) {
                        g.models.push(ModelUsage {
                            model: id,
                            requests: None,
                            tokens: None,
                            source: "Magpie /v1/models · 仅模型目录，额度未知".into(),
                        });
                    }
                }
            }
        }
    }
}
fn apply_deepseek(
    groups: &mut [Group],
    result: Result<Option<Value>, FetchError>,
    configured: bool,
    now: u64,
) {
    if !configured {
        return;
    }
    let g = group_mut(groups, "deepseek");
    match result {
        Ok(Some(v)) => {
            if let Some(rows) = v["balance_infos"]
                .as_array()
                .filter(|_| v["is_available"].is_boolean())
            {
                g.buckets = rows
                    .iter()
                    .take(8)
                    .enumerate()
                    .map(|(i, r)| {
                        let mut b = Bucket::unknown(
                            &format!("balance-{i}"),
                            "账户余额",
                            "DeepSeek GET /user/balance",
                            "接口只报告余额；已用、总量和重置时间未知",
                            now,
                        );
                        b.remaining = number(&r["total_balance"]);
                        b.unit = match r["currency"].as_str() {
                            Some("CNY") => "CNY",
                            Some("USD") => "USD",
                            _ => "余额",
                        }
                        .into();
                        b.updated_at_ms = Some(now);
                        b.normalize(now);
                        if matches!(b.state, State::Known | State::Partial) {
                            b.reason = "采用来源已报告字段；其余数值保持未知".into();
                        }
                        b
                    })
                    .collect();
            }
        }
        Err(e) => {
            g.buckets = vec![Bucket::unknown(
                "deepseek",
                "账户余额",
                "DeepSeek GET /user/balance",
                e.label(),
                now,
            )]
        }
        _ => {}
    }
}
fn apply_local(
    groups: &mut [Group],
    ollama: Result<Value, FetchError>,
    studio: Result<Value, FetchError>,
) {
    let g = group_mut(groups, "local");
    for (r, key, id, source) in [
        (ollama, "models", "name", "Ollama /api/tags"),
        (studio, "data", "id", "LM Studio /v1/models"),
    ] {
        if let Ok(v) = r {
            if let Some(rows) = v[key].as_array() {
                for row in rows.iter().take(256) {
                    if let Some(n) = row[id].as_str() {
                        g.models.push(ModelUsage {
                            model: safe_label(n),
                            requests: None,
                            tokens: None,
                            source: source.into(),
                        });
                    }
                }
            }
        }
    }
}
fn parse_normalized_buckets(v: &Value, source: &str, now: u64) -> Vec<Bucket> {
    v["buckets"]
        .as_array()
        .map(|rows| {
            rows.iter()
                .take(256)
                .enumerate()
                .map(|(i, r)| {
                    let mut b = Bucket::unknown(
                        &format!("normalized-{i}"),
                        &safe_label(r["label"].as_str().unwrap_or("额度窗口")),
                        source,
                        "来源字段未报告",
                        now,
                    );
                    b.model = r["model"].as_str().map(safe_label);
                    b.used = number(&r["used"]);
                    b.remaining = number(&r["remaining"]);
                    b.total = number(&r["total"]);
                    b.unit = safe_label(r["unit"].as_str().unwrap_or(""));
                    b.remaining_percent = number(&r["remaining_percent"]);
                    b.updated_at_ms = timestamp(&r["updated_at_ms"]);
                    b.resets_at_ms = timestamp(&r["resets_at_ms"]);
                    // An upstream unknown/failed state invalidates any leftover numeric fields.
                    if matches!(r["state"].as_str(), Some("unknown" | "error")) {
                        b.used = None;
                        b.remaining = None;
                        b.total = None;
                        b.remaining_percent = None;
                    }
                    b.normalize(now);
                    if matches!(b.state, State::Known | State::Partial) {
                        b.reason = "采用来源已报告字段；其余数值保持未知".into();
                    }
                    b
                })
                .collect()
        })
        .unwrap_or_default()
}
fn overlay(groups: &mut [Group], v: &Value, now: u64) {
    if v["schema_version"].as_u64() != Some(SCHEMA_VERSION as u64) {
        group_mut(groups, "xingchi").buckets.push(Bucket::unknown(
            "yanban-invalid",
            "研伴接口",
            "研伴用量接口",
            "不支持的用量契约版本",
            now,
        ));
        return;
    }
    if let Some(rows) = v["groups"].as_array() {
        for row in rows.iter().take(32) {
            if let Some(g) = groups
                .iter_mut()
                .find(|g| Some(g.id.as_str()) == row["id"].as_str())
            {
                let buckets = parse_normalized_buckets(row, "研伴用量接口（优先）", now);
                if !buckets.is_empty() {
                    g.buckets = buckets;
                }
            }
        }
    }
}

#[cfg(test)]
#[path = "usage_tests.rs"]
mod tests;
