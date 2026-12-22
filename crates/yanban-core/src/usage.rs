//! Read-only quota aggregation and measured requests. Shared by Windows/Android.
//! 任务24：兼容 yetone/magpie（MIT）新版 usage API——非法参数返回 400 并指明
//! 参数、summary 增加缓存命中率、quota group 非正限额读作无限；研伴只发无参
//! GET（不触发参数校验），400 映射为明确的参数拒绝而非笼统不可达。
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
    /// Bundled lobehub icon key for the source/provider brand.
    #[serde(default)]
    pub brand_icon: String,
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
            brand_icon: String::new(),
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
    #[serde(default)]
    pub brand_icon: String,
    pub requests: Option<u64>,
    pub tokens: Option<u64>,
    pub source: String,
    /// Account-shared quota window associated with the model's provider, when
    /// the source reports one. Kept explicitly labelled as shared, never as a
    /// dedicated per-model allowance.
    #[serde(default)]
    pub used: Option<f64>,
    #[serde(default)]
    pub limit: Option<f64>,
    #[serde(default)]
    pub unit: String,
    #[serde(default)]
    pub remaining_percent: Option<f64>,
    #[serde(default)]
    pub resets_at_ms: Option<u64>,
    #[serde(default)]
    pub quota_label: String,
    /// 新版 Magpie usage summary 的缓存命中率（0..=1 或百分数原样保留），旧版无此字段。
    #[serde(default)]
    pub cache_hit_rate: Option<f64>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct TodayUsage {
    pub label: String,
    pub calls: Option<u64>,
    pub errors: Option<u64>,
    pub input_tokens: Option<u64>,
    pub output_tokens: Option<u64>,
    pub total_tokens: Option<u64>,
    pub cost: Option<f64>,
    pub credits: Option<f64>,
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
    /// Today's totals as reported by the source's own daily series. Absent
    /// fields remain None, never 0.
    #[serde(default)]
    pub today: Option<TodayUsage>,
    pub session_started_at_ms: u64,
    pub measured: Vec<Measured>,
}
pub struct Hub {
    snapshot: Mutex<Snapshot>,
    measured: Mutex<BTreeMap<String, Measured>>,
    refreshing: tokio::sync::Mutex<()>,
    /// B44 本地用量历史：每次真实模型调用结束后落一条 usage_events。
    events: Option<Arc<crate::usage_store::UsageEventStore>>,
}
pub fn now_ms() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}
impl Hub {
    pub fn new() -> Arc<Self> {
        Self::with_events(None)
    }
    /// 带 usage_events 持久化的 Hub；桌面壳传入 `yanban.db`，移动端/测试可只保留内存。
    pub fn with_events(events: Option<Arc<crate::usage_store::UsageEventStore>>) -> Arc<Self> {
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
                today: None,
                session_started_at_ms: now,
                measured: vec![],
            }),
            measured: Mutex::new(BTreeMap::new()),
            refreshing: tokio::sync::Mutex::new(()),
            events,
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
    /// B44 本地用量历史（usage_events 真实行按时间范围重算）。
    pub fn history(&self, range: &str) -> Result<crate::usage_store::UsageHistory, String> {
        let now = now_ms();
        match &self.events {
            Some(store) => store.history(range, now),
            None => Ok(crate::usage_store::UsageHistory {
                range: range.into(),
                range_label: match range {
                    "24h" => "24 小时",
                    "7d" => "7 天",
                    "30d" => "30 天",
                    "all" => "全部",
                    _ => "今天",
                }
                .into(),
                start_ms: 0,
                end_ms: now,
                requests: 0,
                success: 0,
                failed: 0,
                input_tokens: 0,
                output_tokens: 0,
                total_tokens: 0,
                reported_requests: 0,
                channels: Vec::new(), models: Vec::new(), tasks: Vec::new(),
                series: Vec::new(),
                has_data: false,
                source: "本机 usage_events · 尚未接入持久化".into(),
            }),
        }
    }
    /// 验收专用：向真实 usage_events 表写入历史行，用于验证时间范围重算。
    /// 生产界面没有任何调用入口；仅在验收脚本设置环境变量后由调试命令使用。
    pub fn seed_event_for_test(&self, event: crate::usage_store::NewUsageEvent) -> Result<(), String> {
        match &self.events {
            Some(store) => store.record(&event),
            None => Err("用量历史未接入持久化".into()),
        }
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
        let today = apply_magpie(&mut groups, magpie, now);
        apply_deepseek(&mut groups, deepseek, config.deepseek_key.is_some(), now);
        apply_local(&mut groups, ollama, studio);
        if !config.magpie_models.is_empty() {
            let g = group_mut(&mut groups, "magpie");
            for model in config.magpie_models.iter().take(64) {
                if !g.models.iter().any(|m| &m.model == model) {
                    g.models.push(ModelUsage {
                        model: safe_label(model),
                        brand_icon: provider_icon(model.split_once('/').map(|(p,_)|p).unwrap_or("")),
                        requests: None,
                        tokens: None,
                        source: "Magpie 导入模型清单；未报告用量".into(),
                        used: None,
                        limit: None,
                        unit: String::new(),
                        remaining_percent: None,
                        resets_at_ms: None,
                        quota_label: String::new(),
                        cache_hit_rate: None,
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
        apply_codex_cli(&mut groups, probe_codex_cli(now), now);
        for cp in config.custom_providers.iter().take(16) {
            groups.push(custom_group(cp, now).await);
        }
        let mut s = self.snapshot.lock().map_err(|_| "用量状态不可用")?;
        s.groups = groups;
        s.today = today;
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
        let duration_ms = self.started.elapsed().as_millis() as u64;
        if let Ok(mut stats) = self.hub.measured.lock() {
            let key = format!("{}|{}|{:?}", self.channel, self.model, self.task);
            let m = stats.entry(key).or_insert_with(|| Measured {
                channel_id: self.channel.clone(),
                model: safe_label(&self.model),
                task_id: self.task,
                ..Default::default()
            });
            m.requests += 1;
            m.duration_ms += duration_ms;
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
        // B44：真实模型请求（含失败/取消）落一条本地用量历史，不写提示词与密钥。
        if let Some(events) = &self.hub.events {
            let event = crate::usage_store::NewUsageEvent {
                channel_id: self.channel.clone(),
                model: safe_label(&self.model),
                task_id: self.task,
                input_tokens: self.tokens.map(|(input, _, _)| input),
                output_tokens: self.tokens.map(|(_, output, _)| output),
                total_tokens: self.tokens.map(|(_, _, total)| total),
                success: self.success,
                duration_ms,
                at_ms: now_ms(),
            };
            if events.record(&event).is_err() {
                eprintln!("用量事件写入失败（不含提示词与密钥）");
            }
        }
    }
}
/// 自定义供应商余额查询配置。密钥只在内存中，不进入快照或日志。
#[derive(Clone)]
pub struct CustomBalanceEndpoint {
    pub id: String,
    pub name: String,
    pub icon: String,
    pub url: String,
    pub method: String,
    pub key: Option<String>,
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
    /// 自定义供应商余额接口（B44/B48）：有地址就真实查询，没有就显示“暂无数据”。
    pub custom_providers: Vec<CustomBalanceEndpoint>,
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
            custom_providers: Vec::new(),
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
    /// 新版 Magpie usage API 对非法 window/参数返回 400 并指明参数。
    BadRequest,
}
impl FetchError {
    pub fn label(self) -> &'static str {
        match self {
            Self::Timeout => "读取超时，额度未知，可刷新重试",
            Self::Unavailable => "来源暂不可达，额度未知",
            Self::Auth => "来源未授权，额度未知",
            Self::Invalid => "来源数据无效，额度未知",
            Self::Unsupported => "来源未提供额度接口，额度未知",
            Self::BadRequest => "来源拒绝请求参数（400），额度未知",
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
            400 => return Err(FetchError::BadRequest),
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
fn apply_magpie(groups: &mut [Group], (quotas, usage, models): MagpieResult, now: u64) -> Option<TodayUsage> {
    let mut provider_quotas: BTreeMap<String, (Option<f64>, Option<f64>, String, Option<u64>, Option<f64>, String)> = BTreeMap::new();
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
                            // Codex/ChatGPT 的 Magpie 额度按 5 小时/7 天双窗口口径展示；
                            // 其他供应商保留来源原始窗口名，不硬套双窗口。
                            let raw_name = w["name"].as_str().unwrap_or("额度窗口");
                            let normalized = if matches!(provider.to_ascii_lowercase().as_str(), "codex" | "openai" | "chatgpt" | "openai-codex") {
                                let lower = raw_name.to_ascii_lowercase();
                                if lower == "primary" || lower.contains("5h") || lower.contains("5 hour") || raw_name.contains("5 小时") || raw_name.contains("5小时") {
                                    "5 小时"
                                } else if lower == "secondary" || lower.contains("7d") || lower.contains("7 day") || lower.contains("week") || raw_name.contains("7 天") || raw_name.contains("7天") {
                                    "7 天"
                                } else {
                                    raw_name
                                }
                            } else {
                                raw_name
                            };
                            let label = format!(
                                "{} · {}",
                                safe_label(provider),
                                safe_label(normalized)
                            );
                            let mut b = Bucket::unknown(
                                &format!("magpie-{a}-{i}"),
                                &label,
                                "Magpie /v1/magpie/quotas",
                                "来源未报告数值",
                                now,
                            );
                            b.brand_icon = provider_icon(provider);
                            b.updated_at_ms =
                                timestamp(&row["readAt"]).or_else(|| timestamp(&row["asOf"]));
                            b.resets_at_ms = timestamp(&w["resetsAt"]);
                            if !failed {
                                b.used = number(&w["amount"]);
                                // 新版 Magpie：quota group 非正限额读作无限，不显示为 0 总量。
                                b.total = number(&w["limit"]).filter(|limit| *limit > 0.);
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
                            if b.state != State::Unknown && b.state != State::Stale {
                                let entry = provider_quotas.entry(provider.to_string()).or_insert((None,None,String::new(),None,None,String::new()));
                                let weight = b.total.unwrap_or(0.);
                                let existing_weight = entry.1.unwrap_or(0.);
                                if weight >= existing_weight {
                                    *entry = (b.used, b.total, b.unit.clone(), b.resets_at_ms, b.remaining_percent, b.label.clone());
                                }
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
    if let Ok(ref v) = usage {
        if let Some(rows) = v["models"].as_array() {
            for row in rows.iter().take(500) {
                if let Some(model) = row["id"].as_str().or_else(|| row["model"].as_str()) {
                    let display = row["name"].as_str().unwrap_or(model);
                    let provider = row["provider"].as_str().or_else(|| model.split_once('/').map(|(p,_)|p)).unwrap_or("");
                    let tokens = ["input", "output", "cache_read", "cache_write"]
                        .iter()
                        .map(|k| row[*k].as_u64())
                        .collect::<Option<Vec<_>>>()
                        .map(|n| n.into_iter().fold(0u64, u64::saturating_add));
                    let quota = provider_quotas.get(provider).cloned().unwrap_or_default();
                    g.models.push(ModelUsage {
                        model: safe_label(display),
                        brand_icon: provider_icon(provider),
                        requests: row["calls"].as_u64(),
                        tokens,
                        source: "Magpie /v1/magpie/usage · 网关累计，非本次会话".into(),
                        used: quota.0,
                        limit: quota.1,
                        unit: quota.2,
                        resets_at_ms: quota.3,
                        remaining_percent: quota.4,
                        quota_label: if quota.5.is_empty() { format!("{} · 账户共享窗口", safe_label(provider)) } else { format!("{} · 账户共享窗口", quota.5) },
                        cache_hit_rate: cache_hit_rate(row),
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
                        let provider = row["provider"].as_str().or_else(|| row["owned_by"].as_str()).or_else(|| id.split_once('/').map(|(p,_)|p)).unwrap_or("");
                        let display = row["display_name"].as_str().unwrap_or(&id);
                        let quota = provider_quotas.get(provider).cloned().unwrap_or_default();
                        g.models.push(ModelUsage {
                            model: safe_label(display),
                            brand_icon: provider_icon(provider),
                            requests: None,
                            tokens: None,
                            source: "Magpie /v1/models · 仅模型目录，额度未知".into(),
                            used: quota.0,
                            limit: quota.1,
                            unit: quota.2,
                            resets_at_ms: quota.3,
                            remaining_percent: quota.4,
                            quota_label: if quota.5.is_empty() { format!("{} · 账户共享窗口", safe_label(provider)) } else { format!("{} · 账户共享窗口", quota.5) },
                            cache_hit_rate: None,
                        });
                    }
                }
            }
        }
    }
    let today = if let Ok(v) = usage { today_from_usage(&v, now) } else { None };
    today
}
/// 新版 Magpie usage 行的缓存命中率：兼容 cache_hit_rate / cacheHitRate /
/// summary.cache_hit_rate 三种位置；无字段（旧版）返回 None，不编造。
fn cache_hit_rate(row: &Value) -> Option<f64> {
    number(&row["cache_hit_rate"])
        .or_else(|| number(&row["cacheHitRate"]))
        .or_else(|| number(&row["summary"]["cache_hit_rate"]))
        .or_else(|| number(&row["summary"]["cacheHitRate"]))
}
fn provider_icon(provider:&str)->String{
    crate::model_registry::brand_icon_for(provider,provider,provider,None)
}
fn sum_numbers(v:&Value,keys:&[&str])->Option<u64>{
    keys.iter().map(|k|v[*k].as_u64()).collect::<Option<Vec<_>>>().map(|n|n.into_iter().fold(0u64,u64::saturating_add))
}
fn today_from_usage(v:&Value,now:u64)->Option<TodayUsage>{
    let rows=v["series"].as_array()?;
    let now_utc=chrono::DateTime::<chrono::Utc>::from_timestamp((now/1000) as i64,0)?;
    let cn=chrono::FixedOffset::east_opt(8*3600)?;
    let today_label=now_utc.with_timezone(&cn).format("%Y-%m-%d").to_string();
    let row=rows.iter().rev().find(|row|{
        row["time"].as_str().and_then(|s|chrono::DateTime::parse_from_rfc3339(s).ok())
            .map(|t|t.with_timezone(&cn).format("%Y-%m-%d").to_string()==today_label).unwrap_or(false)
    })?;
    let total=sum_numbers(row,&["input","output","cache_read","cache_write"]);
    Some(TodayUsage{
        label:row["label"].as_str().map(str::to_string).unwrap_or(today_label),
        calls:row["calls"].as_u64(),
        errors:row["errors"].as_u64(),
        input_tokens:row["input"].as_u64(),
        output_tokens:row["output"].as_u64(),
        total_tokens:total,
        cost:row["cost"].as_f64(),
        credits:row["credits"].as_f64(),
        source:"Magpie /v1/magpie/usage · series 当日分桶".into(),
    })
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
                            brand_icon: provider_icon(if source.contains("Ollama") { "ollama" } else { "lmstudio" }),
                            requests: None,
                            tokens: None,
                            source: source.into(),
                            used: None,
                            limit: None,
                            unit: String::new(),
                            remaining_percent: None,
                            resets_at_ms: None,
                            quota_label: String::new(),
                            cache_hit_rate: None,
                        });
                    }
                }
            }
        }
    }
}
/// 本机 Codex CLI 的用量记录。Codex CLI 会把每次真实调用的 token_usage_record
/// 和最近一次 rate_limits 写入 ~/.codex/sessions 下的 JSONL；这里只读本机文件，
/// 不访问网络、不读取登录凭据，也绝不上传。找不到记录时明确返回空数据。
#[derive(Clone, Debug, Default)]
struct CliWindow {
    label: String,
    used_percent: Option<f64>,
    resets_at_ms: Option<u64>,
}
#[derive(Clone, Debug, Default)]
struct CodexCliProbe {
    available: bool,
    requests_today: u64,
    input_today: u64,
    output_today: u64,
    total_today: u64,
    last_at_ms: u64,
    windows: Vec<CliWindow>,
}
fn local_midnight(now_ms: u64) -> u64 {
    use chrono::{Local, TimeZone};
    let Some(now) = Local.timestamp_millis_opt(now_ms.min(i64::MAX as u64) as i64).single() else {
        return now_ms.saturating_sub(24 * 60 * 60 * 1000);
    };
    now.date_naive()
        .and_hms_opt(0, 0, 0)
        .and_then(|value| Local.from_local_datetime(&value).single())
        .map(|value| value.timestamp_millis().max(0) as u64)
        .unwrap_or_else(|| now_ms.saturating_sub(24 * 60 * 60 * 1000))
}
fn codex_home() -> Option<std::path::PathBuf> {
    if let Some(home) = std::env::var_os("CODEX_HOME") {
        return Some(std::path::PathBuf::from(home));
    }
    std::env::var_os("USERPROFILE")
        .or_else(|| std::env::var_os("HOME"))
        .map(|home| std::path::PathBuf::from(home).join(".codex"))
}
fn parse_epoch_ms(value: &Value) -> Option<u64> {
    if let Some(n) = value.as_u64() {
        return Some(if n < 100_000_000_000 { n * 1000 } else { n });
    }
    if let Some(n) = value.as_f64() {
        let n = n as u64;
        return Some(if n < 100_000_000_000 { n * 1000 } else { n });
    }
    chrono::DateTime::parse_from_rfc3339(value.as_str()?)
        .ok()
        .and_then(|time| u64::try_from(time.timestamp_millis()).ok())
}
fn probe_codex_cli(now: u64) -> CodexCliProbe {
    use std::io::BufRead;
    let Some(home) = codex_home() else { return CodexCliProbe::default() };
    let sessions = home.join("sessions");
    if !sessions.is_dir() {
        return CodexCliProbe::default();
    }
    let cutoff = now.saturating_sub(48 * 60 * 60 * 1000);
    let mut files = Vec::new();
    let mut stack = vec![sessions];
    while let Some(dir) = stack.pop() {
        let Ok(entries) = std::fs::read_dir(&dir) else { continue };
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                stack.push(path);
            } else if path.extension().and_then(|value| value.to_str()) == Some("jsonl") {
                if let Ok(meta) = entry.metadata() {
                    let modified = meta
                        .modified()
                        .ok()
                        .and_then(|time| time.duration_since(std::time::UNIX_EPOCH).ok())
                        .map(|duration| duration.as_millis() as u64)
                        .unwrap_or(0);
                    if modified >= cutoff || meta.len() <= 8 * 1024 * 1024 {
                        files.push((modified, path));
                    }
                }
            }
        }
    }
    files.sort_by(|a, b| b.0.cmp(&a.0));
    let today_start = local_midnight(now);
    let mut probe = CodexCliProbe { available: true, ..Default::default() };
    let mut latest_rate_limits: Option<Value> = None;
    let mut bytes_budget = 96usize * 1024 * 1024;
    for (modified, path) in files.into_iter().take(200) {
        if modified < cutoff {
            continue;
        }
        let Ok(file) = std::fs::File::open(&path) else { continue };
        let reader = std::io::BufReader::new(file);
        for line in reader.lines().map_while(Result::ok) {
            if bytes_budget < line.len() {
                break;
            }
            bytes_budget -= line.len();
            let interesting = line.contains("token_usage_record") || line.contains("rate_limits");
            if !interesting {
                continue;
            }
            let Ok(value) = serde_json::from_str::<Value>(&line) else { continue };
            let at = value
                .get("timestamp")
                .and_then(parse_epoch_ms)
                .unwrap_or_default();
            if value.get("type").and_then(Value::as_str) == Some("token_usage_record") {
                if at >= today_start && at <= now {
                    probe.requests_today += 1;
                    probe.last_at_ms = probe.last_at_ms.max(at);
                    let usage = &value["payload"]["usage"];
                    probe.input_today += usage["input_tokens"].as_u64().unwrap_or(0);
                    probe.output_today += usage["output_tokens"].as_u64().unwrap_or(0);
                    probe.total_today += usage["total_tokens"].as_u64().unwrap_or(0);
                }
            }
            if let Some(limits) = value.pointer("/payload/rate_limits") {
                if !limits.is_null() && (latest_rate_limits.is_none() || at >= now.saturating_sub(7 * 24 * 60 * 60 * 1000)) {
                    latest_rate_limits = Some(limits.clone());
                }
            }
        }
        if bytes_budget == 0 {
            break;
        }
    }
    if let Some(limits) = latest_rate_limits {
        for (key, label) in [("primary", "5 小时"), ("secondary", "7 天")] {
            let Some(window) = limits.get(key).filter(|value| !value.is_null()) else { continue };
            let used = ["used_percent", "usedPercent", "used"]
                .iter()
                .find_map(|name| window[*name].as_f64())
                .filter(|value| (0.0..=100.0).contains(value));
            let resets = window
                .get("resets_at")
                .and_then(parse_epoch_ms)
                .or_else(|| {
                    window
                        .get("resets_in_seconds")
                        .and_then(Value::as_u64)
                        .map(|seconds| now.saturating_add(seconds * 1000))
                });
            if used.is_some() || resets.is_some() {
                probe.windows.push(CliWindow {
                    label: label.into(),
                    used_percent: used,
                    resets_at_ms: resets,
                });
            }
        }
    }
    probe
}
fn apply_codex_cli(groups: &mut Vec<Group>, probe: CodexCliProbe, now: u64) {
    if !probe.available {
        return;
    }
    let mut buckets = Vec::new();
    for window in &probe.windows {
        let mut bucket = Bucket::unknown(
            &format!("cli-codex-{}", window.label.replace(' ', "-")),
            &format!("Codex CLI · {}", window.label),
            "~/.codex/sessions · rate_limits",
            "来源未报告该窗口数值（暂无数据）",
            now,
        );
        bucket.brand_icon = "openai".into();
        bucket.resets_at_ms = window.resets_at_ms;
        if let Some(used) = window.used_percent {
            bucket.used = Some(used);
            bucket.total = Some(100.);
            bucket.remaining = Some((100. - used).max(0.));
            bucket.remaining_percent = Some((100. - used).clamp(0., 100.));
            bucket.unit = "%".into();
            bucket.updated_at_ms = Some(now);
            bucket.reason = "Codex CLI 本机 rate_limits 实际报告".into();
        }
        bucket.normalize(now);
        buckets.push(bucket);
    }
    if buckets.is_empty() {
        buckets.push(Bucket::unknown(
            "cli-codex",
            "本机 CLI 用量",
            "~/.codex/sessions",
            if probe.requests_today > 0 { "仅统计到真实调用记录，额度窗口暂无数据" } else { "未找到 Codex CLI 会话用量记录（暂无数据）" },
            now,
        ));
    }
    groups.push(Group {
        id: "cli-codex".into(),
        name: "ChatGPT · Codex CLI（本机）".into(),
        note: "读取 Codex CLI 自己的会话记录：今天真实调用次数与 token，额度窗口来自其 rate_limits".into(),
        buckets,
        models: if probe.requests_today > 0 {
            vec![ModelUsage {
                model: "Codex CLI 今日".into(),
                brand_icon: "openai".into(),
                requests: Some(probe.requests_today),
                tokens: Some(probe.total_today),
                source: format!("~/.codex/sessions · 输入 {} / 输出 {} tokens", probe.input_today, probe.output_today),
                used: None,
                limit: None,
                unit: String::new(),
                remaining_percent: None,
                resets_at_ms: None,
                quota_label: String::new(),
                cache_hit_rate: None,
            }]
        } else {
            Vec::new()
        },
    });
}

/// B44：自定义供应商卡的唯一数据源是其配置的余额查询接口。
/// 未配置地址、接口不支持或读取失败都显示“暂无数据”，不编造百分比和重置时间。
async fn custom_group(endpoint: &CustomBalanceEndpoint, now: u64) -> Group {
    let mut buckets = Vec::new();
    if endpoint.url.trim().is_empty() {
        let mut bucket = Bucket::unknown(
            &format!("custom-{}-missing", safe_label(&endpoint.id)),
            "账户余额",
            "自定义供应商余额查询",
            "未配置余额查询地址（暂无数据）",
            now,
        );
        bucket.brand_icon = endpoint.icon.clone();
        buckets.push(bucket);
    } else {
        let report = tokio::time::timeout(
            Duration::from_secs(8),
            crate::custom_protocol::balance(&endpoint.url, &endpoint.method, endpoint.key.as_deref()),
        )
        .await;
        let mut bucket = Bucket::unknown(
            &format!("custom-{}", safe_label(&endpoint.id)),
            "账户余额",
            "自定义供应商余额查询",
            "暂无数据",
            now,
        );
        bucket.brand_icon = endpoint.icon.clone();
        match report {
            Ok(Ok(report)) => {
                if let Some(balance) = report.balance {
                    bucket.remaining = Some(balance.max(0.0));
                    bucket.unit = report.currency.unwrap_or_else(|| "余额".into());
                    bucket.updated_at_ms = Some(now);
                    bucket.normalize(now);
                    if matches!(bucket.state, State::Known | State::Partial) {
                        bucket.reason = "采用自定义供应商余额接口返回的真实字段".into();
                    }
                } else {
                    bucket.reason = "余额接口返回成功，但未报告可识别的余额字段（暂无数据）".into();
                }
            }
            Ok(Err(error)) => bucket.reason = format!("{error}（暂无数据）"),
            Err(_) => bucket.reason = "余额查询超时（暂无数据）".into(),
        }
        buckets.push(bucket);
    }
    Group {
        id: format!("custom:{}", endpoint.id),
        name: endpoint.name.clone(),
        note: "自定义供应商 · 只显示其余额查询接口实际返回的字段".into(),
        buckets,
        models: Vec::new(),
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
