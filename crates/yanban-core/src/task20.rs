//! 任务20：模型互调闸门、定时计划计算、项目文件/分工、附件、
//! 上下文窗口口径与本地向量嵌入（Rust 实现，不依赖云端）。
use rusqlite::{params, Connection, OptionalExtension};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{SystemTime, UNIX_EPOCH};

pub fn now_ms() -> u64 { SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0) }

/* ---------- 上下文窗口：每模型实际数值，K/M 显示，无标准/超长滑杆 ---------- */
pub fn known_context_window(model: &str) -> Option<usize> {
    let m = model.to_lowercase();
    let has = |s: &str| m.contains(s);
    if has("deepseek") { return Some(1_048_576); }
    if has("gemini") { return Some(1_048_576); }
    if has("glm-4.7") || has("glm-5") { return Some(202_752); }
    if has("grok") { return Some(256_000); }
    if has("haiku") { return Some(200_000); }
    if has("fable") || has("opus-5") || has("sonnet-5") || has("opus 5") || has("sonnet 5") { return Some(1_000_000); }
    if has("opus") || has("sonnet") || has("claude") { return Some(200_000); }
    if has("gpt-5") { return Some(1_050_000); }
    if has("gpt-4") { return Some(128_000); }
    None
}
pub fn fmt_tokens(v: usize) -> String {
    if v >= 1_000_000 { let x = v as f64 / 1_000_000.0; if (x - x.round()).abs() < 0.01 { format!("{}M", x.round() as u64) } else { format!("{x:.2}M").trim_end_matches('0').trim_end_matches('.').to_string() + "" } }
    else if v >= 1_000 { let x = v as f64 / 1_000.0; if (x - x.round()).abs() < 0.05 { format!("{}K", x.round() as u64) } else { format!("{x:.1}K") } }
    else { v.to_string() }
}

/* ---------- 定时计划：cron(5段) / 间隔 / 一次性，休眠补偿口径 ---------- */
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum SchedulePlan { Once { run_at_ms: u64 }, Interval { every_ms: u64 }, Cron { expr: String } }

fn cron_field(field: &str, min: i64, max: i64) -> Result<HashSet<i64>, String> {
    let mut out = HashSet::new();
    for part in field.split(',') {
        let (range, step) = match part.split_once('/') { Some((r, s)) => (r, s.parse::<i64>().map_err(|_| "cron 步长无效")?), None => (part, 1) };
        if step <= 0 { return Err("cron 步长须为正".into()); }
        let (lo, hi) = if range == "*" { (min, max) } else if let Some((a, b)) = range.split_once('-') {
            (a.parse::<i64>().map_err(|_| "cron 范围无效")?, b.parse::<i64>().map_err(|_| "cron 范围无效")?)
        } else { let v = range.parse::<i64>().map_err(|_| "cron 数值无效")?; (v, v) };
        if lo < min || hi > max || lo > hi { return Err(format!("cron 数值超出 {min}-{max}")); }
        let mut v = lo; while v <= hi { out.insert(v); v += step; }
    }
    if out.is_empty() { return Err("cron 字段为空".into()); }
    Ok(out)
}
/// 当前系统本地时区偏移（分钟，东为正）。使用系统本地时钟，不写死东八区。
pub fn local_tz_offset_min() -> i64 {
    chrono::Local::now().offset().local_minus_utc() as i64 / 60
}

/// 解析 schedule.timezone：支持 IANA 常用时区名、固定偏移（UTC+8 / GMT-5 / +08:00）。
/// 解析不了返回 None，由调用方回退本地时区并如实标注。
pub fn timezone_offset_min(name: &str) -> Option<i64> {
    let raw = name.trim();
    if raw.is_empty() { return None; }
    let lower = raw.to_ascii_lowercase();
    // 固定偏移写法：UTC+8 / UTC-05:30 / GMT+0800 / +08:00
    for prefix in ["utc", "gmt"] {
        if let Some(rest) = lower.strip_prefix(prefix) {
            let rest = rest.trim();
            return parse_offset(rest);
        }
    }
    if lower.starts_with('+') || lower.starts_with('-') { if let Some(v) = parse_offset(&lower) { return Some(v); } }
    // 常用 IANA 名称（固定偏移；未列出的返回 None 并回退本地）
    let fixed = match lower.as_str() {
        "asia/shanghai" | "asia/chongqing" | "asia/harbin" | "asia/hong_kong" | "asia/macau" | "asia/taipei" | "prc" | "asia/singapore" => 480,
        "asia/tokyo" | "asia/seoul" | "asia/pyongyang" => 540,
        "asia/kolkata" | "asia/calcutta" => 330,
        "asia/dubai" | "asia/muscat" => 240,
        "asia/bangkok" | "asia/jakarta" | "asia/ho_chi_minh" => 420,
        "australia/sydney" | "australia/melbourne" => 600,
        "pacific/auckland" => 720,
        "europe/london" => 0,
        "europe/paris" | "europe/berlin" | "europe/rome" | "europe/madrid" | "europe/amsterdam" | "europe/brussels" => 60,
        "europe/moscow" | "europe/istanbul" => 180,
        "america/new_york" | "america/toronto" => -300,
        "america/chicago" => -360,
        "america/denver" => -420,
        "america/los_angeles" | "america/vancouver" => -480,
        "america/anchorage" => -540,
        "america/sao_paulo" => -180,
        "utc" | "etc/utc" | "gmt" | "etc/gmt" => 0,
        _ => return None,
    };
    Some(fixed)
}

fn parse_offset(raw: &str) -> Option<i64> {
    let text = raw.trim();
    if text.is_empty() { return Some(0); }
    let (sign, body) = match text.as_bytes().first() {
        Some(b'+') => (1i64, &text[1..]),
        Some(b'-') => (-1i64, &text[1..]),
        _ => (1i64, text),
    };
    let body = body.trim();
    if body.is_empty() { return Some(0); }
    let (hours, minutes) = if let Some((h, m)) = body.split_once(':') {
        (h.parse::<i64>().ok()?, m.parse::<i64>().ok()?)
    } else if body.len() == 4 && body.chars().all(|c| c.is_ascii_digit()) {
        (body[..2].parse::<i64>().ok()?, body[2..].parse::<i64>().ok()?)
    } else {
        (body.parse::<i64>().ok()?, 0)
    };
    if !(0..=14).contains(&hours) || !(0..=59).contains(&minutes) { return None; }
    Some(sign * (hours * 60 + minutes))
}

/// 解析时区并返回 (偏移分钟, 是否解析成功)。失败时回退真实本地时区。
pub fn resolve_timezone(name: &str) -> (i64, bool) {
    match timezone_offset_min(name) {
        Some(offset) => (offset, true),
        None => (local_tz_offset_min(), false),
    }
}

/// 本地时区偏移（分钟，东为正）。cron 按本地墙钟计算；调用方传真实偏移。
pub fn cron_next_ms(expr: &str, after_ms: u64, tz_offset_min: i64) -> Result<u64, String> {
    let f: Vec<&str> = expr.split_whitespace().collect();
    if f.len() != 5 { return Err("cron 须为 5 段：分 时 日 月 周".into()); }
    let minute = cron_field(f[0], 0, 59)?; let hour = cron_field(f[1], 0, 23)?;
    let dom = cron_field(f[2], 1, 31)?; let month = cron_field(f[3], 1, 12)?;
    let mut dow = cron_field(f[4], 0, 7)?; if dow.remove(&7) { dow.insert(0); }
    let dom_any = f[2] == "*"; let dow_any = f[4] == "*";
    // 从下一分钟起逐分钟找（最长约 1 年），本地时间 = UTC + offset
    let offset_ms = tz_offset_min * 60_000;
    let mut t = ((after_ms as i64 + offset_ms) / 60_000 + 1) * 60_000 - offset_ms;
    for _ in 0..(366 * 24 * 60) {
        let local = t + offset_ms;
        let days = local.div_euclid(86_400_000); let tod = local.rem_euclid(86_400_000);
        let (y, mo, d) = civil_from_days(days);
        let _ = y;
        let wd = (days + 4).rem_euclid(7); // 1970-01-01 周四
        let day_ok = if dom_any && dow_any { true } else if dom_any { dow.contains(&wd) } else if dow_any { dom.contains(&d) } else { dom.contains(&d) || dow.contains(&wd) };
        if month.contains(&mo) && day_ok && hour.contains(&(tod / 3_600_000)) && minute.contains(&((tod % 3_600_000) / 60_000)) {
            return Ok(t as u64);
        }
        t += 60_000;
    }
    Err("cron 一年内无下次运行时间".into())
}
fn civil_from_days(z: i64) -> (i64, i64, i64) {
    let z = z + 719_468; let era = z.div_euclid(146_097); let doe = z.rem_euclid(146_097);
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe + era * 400; let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153; let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    (if m <= 2 { y + 1 } else { y }, m, d)
}
pub fn plan_next_ms(plan: &SchedulePlan, after_ms: u64, tz_offset_min: i64) -> Result<Option<u64>, String> {
    match plan {
        SchedulePlan::Once { run_at_ms } => Ok(if *run_at_ms > after_ms { Some(*run_at_ms) } else { None }),
        SchedulePlan::Interval { every_ms } => { if *every_ms < 1_000 { return Err("间隔至少 1 秒".into()); } Ok(Some(after_ms + every_ms)) }
        SchedulePlan::Cron { expr } => cron_next_ms(expr, after_ms, tz_offset_min).map(Some),
    }
}
/// 休眠唤醒补偿：错过的一次性补跑并标注；周期只补最近一次（返回是否补跑+标注）。
pub fn missed_compensation(plan: &SchedulePlan, next_run_ms: u64, now: u64) -> Option<&'static str> {
    if next_run_ms > now { return None; }
    match plan { SchedulePlan::Once { .. } => Some("休眠错过，已补跑"), _ => Some("休眠错过周期，仅补最近一次") }
}

/* ---------- 模型互调闸门 ---------- */
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct DispatchRecord {
    pub id: String, pub root_id: String, pub parent_id: Option<String>,
    pub from_model: String, pub to_channel: String, pub to_model: String,
    pub depth: u8, pub summary: String, pub status: String,
    pub started_at_ms: u64, pub finished_at_ms: Option<u64>,
    pub input_tokens: usize, pub output_tokens: usize, pub annotation: String,
}
#[derive(Clone, Debug)]
pub struct DispatchRequest {
    pub root_id: String, pub parent_id: Option<String>, pub parent_depth: u8,
    pub main_channel: String, pub main_model: String,
    pub from_model: String, pub to_channel: String, pub to_model: String,
    pub task: String, pub permission_mode: String, pub approved: bool,
}
pub struct DispatchGate {
    connected: Mutex<HashSet<String>>, // "channel/model"
    mains: Mutex<HashMap<String, String>>, // root -> channel/model（唯一主模型，定死）
    records: Mutex<Vec<DispatchRecord>>,
    cancels: Mutex<HashMap<String, Arc<AtomicBool>>>,
    pub max_depth: u8, pub max_dispatches: usize, pub token_budget: usize,
    seq: AtomicU64,
}
impl Default for DispatchGate { fn default() -> Self { Self::new(2, 32, 2_000_000) } }
impl DispatchGate {
    pub fn new(max_depth: u8, max_dispatches: usize, token_budget: usize) -> Self {
        Self { connected: Mutex::new(HashSet::new()), mains: Mutex::new(HashMap::new()), records: Mutex::new(Vec::new()), cancels: Mutex::new(HashMap::new()), max_depth: max_depth.min(2), max_dispatches, token_budget, seq: AtomicU64::new(1) }
    }
    pub fn set_connected(&self, items: impl IntoIterator<Item = (String, String)>) {
        *self.connected.lock().unwrap() = items.into_iter().map(|(c, m)| format!("{c}/{m}")).collect();
    }
    pub fn connected_list(&self) -> Vec<String> { let mut v: Vec<_> = self.connected.lock().unwrap().iter().cloned().collect(); v.sort(); v }
    /// 校验并登记一次派活。返回记录与取消令牌；监督档未批准直接拒绝（由 UI 弹窗后带 approved 重发）。
    pub fn begin(&self, req: &DispatchRequest) -> Result<(DispatchRecord, Arc<AtomicBool>), String> {
        if req.task.trim().is_empty() { return Err("子任务说明不能为空".into()); }
        let main_key = format!("{}/{}", req.main_channel, req.main_model);
        { let mut mains = self.mains.lock().unwrap();
          match mains.get(&req.root_id) { Some(existing) if existing != &main_key => return Err(format!("一个任务只能有一个主模型（已定为 {existing}），运行中不可更换")), Some(_) => {}, None => { mains.insert(req.root_id.clone(), main_key); } } }
        let target = format!("{}/{}", req.to_channel, req.to_model);
        if !self.connected.lock().unwrap().contains(&target) {
            return Err(format!("目标模型 {target} 未接通，已拒绝。可选已接通模型：{}", self.connected_list().join("、")));
        }
        let depth = req.parent_depth + 1;
        if depth > self.max_depth { return Err(format!("已达嵌套上限 {} 层（主0/子1/孙2），超限派活被拒", self.max_depth)); }
        // 同层不直接互调：父级必须是祖先链上的节点（parent_id 指向已登记记录或根）
        if let Some(parent) = &req.parent_id {
            let records = self.records.lock().unwrap();
            if parent != &req.root_id {
                let p = records.iter().find(|r| &r.id == parent).ok_or("同层子模型不能直接互调，须经父级转发（父级记录不存在）")?;
                if p.depth != req.parent_depth { return Err("同层子模型不能直接互调，须经父级转发".into()); }
            }
        }
        match req.permission_mode.as_str() {
            "supervised" if !req.approved => return Err("监督模式：派活须先经用户确认".into()),
            "supervised" | "accept_edits" | "auto" | "full_access" => {}
            other => return Err(format!("未知权限档 {other}")),
        }
        let (count, used) = { let records = self.records.lock().unwrap();
            (records.iter().filter(|r| r.root_id == req.root_id).count(),
             records.iter().filter(|r| r.root_id == req.root_id).map(|r| r.input_tokens + r.output_tokens).sum::<usize>()) };
        if count >= self.max_dispatches { return Err(format!("已达单任务派活次数上限 {}", self.max_dispatches)); }
        if used >= self.token_budget { return Err(format!("已达单任务用量预算上限 {} token", self.token_budget)); }
        // 脱敏：派活上下文同样过 B42，映射只在本调用内存
        let session = crate::redaction::Session::new();
        let (redacted, _) = session.redact_text(&req.task)?;
        let id = format!("dispatch-{}", self.seq.fetch_add(1, Ordering::SeqCst));
        let summary: String = redacted.chars().take(80).collect();
        let record = DispatchRecord { id: id.clone(), root_id: req.root_id.clone(), parent_id: req.parent_id.clone(),
            from_model: req.from_model.clone(), to_channel: req.to_channel.clone(), to_model: req.to_model.clone(),
            depth, summary: summary.clone(), status: "running".into(), started_at_ms: now_ms(), finished_at_ms: None,
            input_tokens: redacted.chars().count(), output_tokens: 0,
            annotation: format!("{} 派给 {}：{}", req.from_model, req.to_model, summary) };
        self.records.lock().unwrap().push(record.clone());
        let cancel = Arc::new(AtomicBool::new(false));
        self.cancels.lock().unwrap().insert(id, cancel.clone());
        Ok((record, cancel))
    }
    pub fn redacted_task(&self, task: &str) -> Result<String, String> {
        Ok(crate::redaction::Session::new().redact_text(task)?.0)
    }
    pub fn cancel(&self, id: &str) -> Result<(), String> {
        let flag = self.cancels.lock().unwrap().get(id).cloned().ok_or("找不到进行中的子任务")?;
        flag.store(true, Ordering::SeqCst);
        if let Some(r) = self.records.lock().unwrap().iter_mut().find(|r| r.id == id) { r.status = "cancelled".into(); r.finished_at_ms = Some(now_ms()); }
        Ok(())
    }
    pub fn finish(&self, id: &str, output: &str, ok: bool) -> Result<DispatchRecord, String> {
        let mut records = self.records.lock().unwrap();
        let r = records.iter_mut().find(|r| r.id == id).ok_or("派活记录不存在")?;
        if r.status == "cancelled" { return Ok(r.clone()); } // 取消后结果不回填
        r.status = if ok { "done".into() } else { "failed".into() };
        r.output_tokens = output.chars().count(); r.finished_at_ms = Some(now_ms());
        Ok(r.clone())
    }
    pub fn records(&self, root_id: &str) -> Vec<DispatchRecord> {
        self.records.lock().unwrap().iter().filter(|r| r.root_id == root_id).cloned().collect()
    }
    /// 分别记账：按目标模型汇总 token。
    pub fn usage_by_model(&self, root_id: &str) -> BTreeMap<String, (usize, usize, usize)> {
        let mut out: BTreeMap<String, (usize, usize, usize)> = BTreeMap::new();
        for r in self.records(root_id) { let e = out.entry(format!("{}/{}", r.to_channel, r.to_model)).or_default(); e.0 += 1; e.1 += r.input_tokens; e.2 += r.output_tokens; }
        out
    }
}

/* ---------- 本地向量嵌入（Rust：字符 n-gram 哈希 + 概念同义映射，384 维） ---------- */
pub const EMBED_DIM: usize = 384;
const CONCEPTS: &[(&str, &[&str])] = &[
    ("地下水", &["含水层", "潜水", "承压水", "井水", "groundwater", "aquifer"]),
    ("氟", &["氟化物", "fluoride", "含氟"]),
    ("土壤", &["土样", "soil", "耕作层"]),
    ("污染", &["污染物", "超标", "contamination", "pollution"]),
    ("检索", &["搜索", "查找", "召回", "search", "retrieval"]),
    ("向量", &["嵌入", "embedding", "vector"]),
    ("模型", &["model", "大模型"]),
    ("定时", &["计划任务", "schedule", "cron"]),
    ("知识库", &["资料库", "knowledge"]),
    ("水文", &["水文地质", "hydrogeology", "水化学"]),
    ("实验", &["试验", "experiment", "浸提"]),
    ("浓度", &["含量", "concentration"]),
    ("健康", &["饮水安全", "health"]),
    ("报告", &["论文", "report", "paper"]),
];
fn hash_bucket(s: &str) -> usize {
    hash_bucket_bytes(s.bytes())
}
fn hash_bucket_bytes(bytes: impl Iterator<Item = u8>) -> usize {
    let mut h: u64 = 0xcbf29ce484222325;
    for b in bytes { h ^= b as u64; h = h.wrapping_mul(0x100000001b3); }
    (h % EMBED_DIM as u64) as usize
}
/// 与 hash_bucket(&chars.collect::<String>()) 等价，但零分配（任务24 热点优化：
/// 旧实现每个字符 n-gram 都 collect 一个 String）。
fn hash_bucket_chars(chars: &[char]) -> usize {
    let mut h: u64 = 0xcbf29ce484222325;
    let mut buf = [0u8; 4];
    for ch in chars {
        for b in ch.encode_utf8(&mut buf).bytes() {
            h ^= b as u64;
            h = h.wrapping_mul(0x100000001b3);
        }
    }
    (h % EMBED_DIM as u64) as usize
}
pub fn embed_text(text: &str) -> Vec<f32> {
    let lower = text.to_lowercase();
    let chars: Vec<char> = lower.chars().filter(|c| !c.is_whitespace()).collect();
    let mut v = vec![0f32; EMBED_DIM];
    for n in [2usize, 3] {
        for w in chars.windows(n) { v[hash_bucket_chars(w)] += 1.0; }
    }
    for word in lower.split(|c: char| !c.is_alphanumeric()) { if word.len() > 1 { v[hash_bucket(word)] += 2.0; } }
    // 概念同义：命中任一说法都点亮概念维，使无关键词的语义近问能召回
    for (concept, aliases) in CONCEPTS {
        // 别名表已是小写（中文无大小写），不再每次调用 to_lowercase 分配。
        if lower.contains(concept) || aliases.iter().any(|a| lower.contains(a)) {
            v[hash_bucket(&format!("concept:{concept}"))] += 6.0;
        }
    }
    let norm = v.iter().map(|x| x * x).sum::<f32>().sqrt();
    if norm > 0.0 { for x in &mut v { *x /= norm; } }
    v
}
pub fn cosine(a: &[f32], b: &[f32]) -> f32 { a.iter().zip(b).map(|(x, y)| x * y).sum() }
pub fn vector_to_blob(v: &[f32]) -> Vec<u8> { v.iter().flat_map(|x| x.to_le_bytes()).collect() }
pub fn blob_to_vector(b: &[u8]) -> Vec<f32> { b.chunks_exact(4).map(|c| f32::from_le_bytes([c[0], c[1], c[2], c[3]])).collect() }
/// 归一化向量与 BLOB 的点积，零分配（旧路径每行 blob_to_vector 分配 Vec<f32>）。
pub fn dot_blob(q: &[f32], b: &[u8]) -> f32 {
    q.iter().zip(b.chunks_exact(4))
        .map(|(x, c)| x * f32::from_le_bytes([c[0], c[1], c[2], c[3]]))
        .sum()
}
/// RRF 融合两路排名（返回 id -> 融合分）。
pub fn rrf_fuse(a: &[String], b: &[String], k: f64) -> Vec<(String, f64)> {
    let mut scores: HashMap<String, f64> = HashMap::new();
    for (i, id) in a.iter().enumerate() { *scores.entry(id.clone()).or_default() += 1.0 / (k + i as f64 + 1.0); }
    for (i, id) in b.iter().enumerate() { *scores.entry(id.clone()).or_default() += 1.0 / (k + i as f64 + 1.0); }
    let mut out: Vec<_> = scores.into_iter().collect();
    out.sort_by(|x, y| y.1.total_cmp(&x.1).then(x.0.cmp(&y.0)));
    out
}

/* ---------- 项目文件与模型分工 + 附件（SQLite 落盘） ---------- */
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ProjectRole { pub project_id: String, pub role: String, pub provider: String, pub model_id: String, pub expert_id: String }
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ProjectFile { pub id: String, pub project_id: String, pub name: String, pub path: String, pub sha256: String, pub size_bytes: u64, pub text: String }
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct AttachmentView { pub id: String, pub name: String, pub path: String, pub sha256: String, pub size_bytes: u64, pub kind: String, pub text: String, pub deduplicated: bool }
pub const ATTACHMENT_MAX_BYTES: u64 = 100 * 1024 * 1024;

pub struct Task20Store { db: PathBuf, attach_dir: PathBuf }
impl Task20Store {
    pub fn open(data_dir: &Path) -> Result<Self, String> {
        std::fs::create_dir_all(data_dir).map_err(|_| "创建数据目录失败")?;
        let store = Self { db: data_dir.join("task20.db"), attach_dir: data_dir.join("attachments") };
        std::fs::create_dir_all(&store.attach_dir).map_err(|_| "创建附件目录失败")?;
        let c = store.conn()?;
        c.execute_batch("CREATE TABLE IF NOT EXISTS project_roles(project_id TEXT,role TEXT,provider TEXT,model_id TEXT,expert_id TEXT,PRIMARY KEY(project_id,role));
            CREATE TABLE IF NOT EXISTS project_files(id TEXT PRIMARY KEY,project_id TEXT,name TEXT,path TEXT,sha256 TEXT,size_bytes INTEGER,text TEXT);
            CREATE TABLE IF NOT EXISTS attachments(id TEXT PRIMARY KEY,name TEXT,path TEXT,sha256 TEXT UNIQUE,size_bytes INTEGER,kind TEXT,text TEXT);
            CREATE TABLE IF NOT EXISTS schedule_runs(id INTEGER PRIMARY KEY AUTOINCREMENT,schedule_id TEXT,started_at_ms INTEGER,finished_at_ms INTEGER,status TEXT,note TEXT);")
            .map_err(|_| "初始化任务20数据表失败")?;
        Ok(store)
    }
    fn conn(&self) -> Result<Connection, String> { Connection::open(&self.db).map_err(|_| "打开任务20数据库失败".to_string()) }

    pub fn set_role(&self, role: &ProjectRole) -> Result<(), String> {
        if role.project_id.trim().is_empty() || role.role.trim().is_empty() { return Err("项目与角色不能为空".into()); }
        self.conn()?.execute("INSERT INTO project_roles VALUES(?1,?2,?3,?4,?5) ON CONFLICT(project_id,role) DO UPDATE SET provider=excluded.provider,model_id=excluded.model_id,expert_id=excluded.expert_id",
            params![role.project_id, role.role, role.provider, role.model_id, role.expert_id]).map_err(|_| "保存项目分工失败")?;
        Ok(())
    }
    pub fn roles(&self, project_id: &str) -> Result<Vec<ProjectRole>, String> {
        let c = self.conn()?; let mut st = c.prepare("SELECT project_id,role,provider,model_id,expert_id FROM project_roles WHERE project_id=?1 ORDER BY role").map_err(|_| "读取项目分工失败")?;
        let rows = st.query_map([project_id], |r| Ok(ProjectRole { project_id: r.get(0)?, role: r.get(1)?, provider: r.get(2)?, model_id: r.get(3)?, expert_id: r.get(4)? })).map_err(|_| "读取项目分工失败")?;
        rows.collect::<Result<_, _>>().map_err(|_| "读取项目分工失败".into())
    }
    pub fn delete_role(&self, project_id: &str, role: &str) -> Result<(), String> {
        self.conn()?.execute("DELETE FROM project_roles WHERE project_id=?1 AND role=?2", params![project_id, role]).map_err(|_| "删除项目分工失败")?; Ok(())
    }
    /// 按角色路由；无分工返回 None（调用方用当前模型）。
    pub fn route_role(&self, project_id: &str, role: &str) -> Result<Option<ProjectRole>, String> {
        Ok(self.roles(project_id)?.into_iter().find(|r| r.role == role))
    }
    pub fn add_project_file(&self, project_id: &str, name: &str, bytes: &[u8]) -> Result<ProjectFile, String> {
        let att = self.attachment_add(name, bytes)?;
        let id = format!("pf-{}", &att.sha256[..16]);
        self.conn()?.execute("INSERT INTO project_files VALUES(?1,?2,?3,?4,?5,?6,?7) ON CONFLICT(id) DO UPDATE SET project_id=excluded.project_id,name=excluded.name,text=excluded.text",
            params![id, project_id, name, att.path, att.sha256, att.size_bytes as i64, att.text]).map_err(|_| "保存项目文件失败")?;
        Ok(ProjectFile { id, project_id: project_id.into(), name: name.into(), path: att.path, sha256: att.sha256, size_bytes: att.size_bytes, text: att.text })
    }
    pub fn project_files(&self, project_id: &str) -> Result<Vec<ProjectFile>, String> {
        let c = self.conn()?; let mut st = c.prepare("SELECT id,project_id,name,path,sha256,size_bytes,text FROM project_files WHERE project_id=?1 ORDER BY name").map_err(|_| "读取项目文件失败")?;
        let rows = st.query_map([project_id], |r| Ok(ProjectFile { id: r.get(0)?, project_id: r.get(1)?, name: r.get(2)?, path: r.get(3)?, sha256: r.get(4)?, size_bytes: r.get::<_, i64>(5)? as u64, text: r.get(6)? })).map_err(|_| "读取项目文件失败")?;
        rows.collect::<Result<_, _>>().map_err(|_| "读取项目文件失败".into())
    }
    /// 建任务自动带入：按与任务文本相关性排序，超限截取并标注。
    pub fn project_context(&self, project_id: &str, task: &str, max_chars: usize) -> Result<String, String> {
        let mut files = self.project_files(project_id)?;
        let q = embed_text(task);
        // 任务24 热点优化：每文件只嵌入一次（旧比较器在排序中 O(n log n) 次重嵌全文）。
        let mut scored: Vec<(f32, ProjectFile)> = files.drain(..)
            .map(|file| (cosine(&q, &embed_text(&file.text)), file))
            .collect();
        scored.sort_by(|a, b| b.0.total_cmp(&a.0));
        let files: Vec<ProjectFile> = scored.into_iter().map(|(_, file)| file).collect();
        let mut out = String::new(); let mut truncated = false;
        for f in &files {
            // 项目文件图片不把 base64 内嵌进上下文文本；普通对话图片附件走视觉载荷
            let shown = if f.text.contains(crate::vision::PREFIX) { format!("【图片文件 {}，普通对话中作为图片附件发送时模型才能看到原图】", f.name) } else { f.text.clone() };
            let block = format!("\n【项目文件 {}】\n{}", f.name, shown);
            if out.chars().count() + block.chars().count() > max_chars {
                let room = max_chars.saturating_sub(out.chars().count());
                if room > 40 { out.push_str(&block.chars().take(room).collect::<String>()); }
                truncated = true; break;
            }
            out.push_str(&block);
        }
        if truncated { out.push_str("\n（项目文件超限，已按相关性截取）"); }
        Ok(out)
    }
    /// B47 统一附件入口：复制附件目录、哈希去重、100MB 上限、类型提取。
    pub fn attachment_add(&self, name: &str, bytes: &[u8]) -> Result<AttachmentView, String> {
        if bytes.len() as u64 > ATTACHMENT_MAX_BYTES { return Err(format!("附件超过单文件 100MB 上限（{} 字节）", bytes.len())); }
        if name.trim().is_empty() { return Err("附件名不能为空".into()); }
        let sha = hex::encode(Sha256::digest(bytes));
        let kind = attachment_kind(name, bytes)?;
        // 图片附件必须带真实视觉载荷（vision 信封），不能只给模型一段描述文字；
        // 不支持的格式/超限在添加时明确拦截，不假装已发送给视觉模型。
        let image_text = if kind == "image" {
            Some(crate::vision::image_data(name, bytes).map_err(|e| format!("图片附件无法发送给视觉模型：{e}（支持 PNG/JPEG/WebP，单张不超过 4MiB）"))?)
        } else { None };
        let c = self.conn()?;
        if let Ok(existing) = c.query_row("SELECT id,name,path,size_bytes,kind,text FROM attachments WHERE sha256=?1", [&sha],
            |r| Ok(AttachmentView { id: r.get(0)?, name: r.get(1)?, path: r.get(2)?, sha256: sha.clone(), size_bytes: r.get::<_, i64>(3)? as u64, kind: r.get(4)?, text: r.get(5)?, deduplicated: true })) {
            // 旧记录图片 text 可能只是描述文字，命中去重时用本次字节重新生成视觉载荷
            let mut existing = existing;
            if let Some(text) = image_text { existing.text = text; }
            return Ok(existing);
        }
        let safe: String = name.chars().map(|ch| if ch.is_alphanumeric() || "._-".contains(ch) { ch } else { '_' }).collect();
        let path = self.attach_dir.join(format!("{}-{}", &sha[..16], safe));
        std::fs::write(&path, bytes).map_err(|_| "写入附件目录失败")?;
        let text = image_text.unwrap_or_else(|| extract_text(name, bytes, &kind));
        let id = format!("att-{}", &sha[..16]);
        c.execute("INSERT INTO attachments VALUES(?1,?2,?3,?4,?5,?6,?7)",
            params![id, name, path.display().to_string(), sha, bytes.len() as i64, kind, text]).map_err(|_| "登记附件失败")?;
        Ok(AttachmentView { id, name: name.into(), path: path.display().to_string(), sha256: sha, size_bytes: bytes.len() as u64, kind, text, deduplicated: false })
    }
    pub fn record_schedule_run(&self, schedule_id: &str, started: u64, finished: Option<u64>, status: &str, note: &str) -> Result<(), String> {
        self.conn()?.execute("INSERT INTO schedule_runs(schedule_id,started_at_ms,finished_at_ms,status,note) VALUES(?1,?2,?3,?4,?5)",
            params![schedule_id, started as i64, finished.map(|v| v as i64), status, note]).map_err(|_| "记录定时运行失败")?; Ok(())
    }
    /// 任务23 B12：runner 在领取任务时写 started 行，返回运行记录 id。
    pub fn schedule_run_begin(&self, schedule_id: &str, started: u64) -> Result<i64, String> {
        let c = self.conn()?;
        c.execute("INSERT INTO schedule_runs(schedule_id,started_at_ms,finished_at_ms,status,note) VALUES(?1,?2,NULL,'running','已领取，等待模型执行')",
            params![schedule_id, started as i64]).map_err(|_| "记录定时运行开始失败")?;
        Ok(c.last_insert_rowid())
    }
    /// 任务23 B12：完成/失败时回填最近一条 running 记录的 finished/status/note。
    pub fn schedule_run_finish(&self, schedule_id: &str, finished: u64, status: &str, note: &str) -> Result<(), String> {
        let c = self.conn()?;
        let id: Option<i64> = c.query_row("SELECT id FROM schedule_runs WHERE schedule_id=?1 AND finished_at_ms IS NULL ORDER BY id DESC LIMIT 1",
            params![schedule_id], |r| r.get(0)).optional().map_err(|_| "读取定时运行记录失败")?;
        if let Some(id) = id {
            c.execute("UPDATE schedule_runs SET finished_at_ms=?2,status=?3,note=?4 WHERE id=?1",
                params![id, finished as i64, status, note]).map_err(|_| "更新定时运行记录失败")?;
        } else {
            c.execute("INSERT INTO schedule_runs(schedule_id,started_at_ms,finished_at_ms,status,note) VALUES(?1,?2,?2,?3,?4)",
                params![schedule_id, finished as i64, status, note]).map_err(|_| "记录定时运行失败")?;
        }
        Ok(())
    }
    pub fn schedule_runs(&self, schedule_id: &str) -> Result<Vec<serde_json::Value>, String> {
        let c = self.conn()?; let mut st = c.prepare("SELECT started_at_ms,finished_at_ms,status,note FROM schedule_runs WHERE schedule_id=?1 ORDER BY id DESC LIMIT 50").map_err(|_| "读取定时运行记录失败")?;
        let rows = st.query_map([schedule_id], |r| Ok(serde_json::json!({"started_at_ms": r.get::<_, i64>(0)?, "finished_at_ms": r.get::<_, Option<i64>>(1)?, "status": r.get::<_, String>(2)?, "note": r.get::<_, String>(3)?}))).map_err(|_| "读取定时运行记录失败")?;
        rows.collect::<Result<_, _>>().map_err(|_| "读取定时运行记录失败".into())
    }
}
mod hex { pub fn encode(bytes: impl AsRef<[u8]>) -> String { bytes.as_ref().iter().map(|b| format!("{b:02x}")).collect() } }

pub fn attachment_kind(name: &str, bytes: &[u8]) -> Result<String, String> {
    let ext = Path::new(name).extension().and_then(|e| e.to_str()).unwrap_or("").to_lowercase();
    let kind = match ext.as_str() {
        "txt" | "md" | "csv" | "json" | "log" | "rs" | "py" | "js" | "ts" | "html" | "xml" | "yaml" | "yml" | "toml" => "text",
        "pdf" => "pdf", "docx" | "xlsx" | "pptx" => "office",
        "png" | "jpg" | "jpeg" | "gif" | "webp" | "bmp" => "image",
        _ => {
            if bytes.starts_with(b"%PDF") { "pdf" }
            else if bytes.starts_with(&[0x89, b'P', b'N', b'G']) || bytes.starts_with(&[0xFF, 0xD8]) { "image" }
            else if std::str::from_utf8(bytes).is_ok() { "text" }
            else { return Err(format!("不支持的附件类型：{name}（支持文本/PDF/Office/图片）")); }
        }
    };
    Ok(kind.into())
}
pub fn extract_text(name: &str, bytes: &[u8], kind: &str) -> String {
    match kind {
        "text" => String::from_utf8_lossy(bytes).chars().take(200_000).collect(),
        "image" => crate::vision::image_data(name, bytes).unwrap_or_else(|e| format!("【图片附件 {name} 无法发送给视觉模型：{e}】")),
        "pdf" | "office" => crate::documents::read(name, bytes).map(|d| d.text().chars().take(200_000).collect()).unwrap_or_else(|e| format!("【{name} 文本提取失败：{e}，原文件已存附件目录】")),
        _ => String::new(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn req(depth: u8, to: &str, mode: &str, approved: bool) -> DispatchRequest {
        DispatchRequest { root_id: "root1".into(), parent_id: None, parent_depth: depth, main_channel: "magpie".into(), main_model: "main-m".into(),
            from_model: "main-m".into(), to_channel: "magpie".into(), to_model: to.into(), task: "查资料".into(), permission_mode: mode.into(), approved }
    }
    #[test] fn dispatch_gates() {
        let gate = DispatchGate::new(2, 3, 1_000_000);
        gate.set_connected([("magpie".into(), "sub-m".into())]);
        assert!(gate.begin(&req(0, "乱填模型", "full_access", true)).unwrap_err().contains("未接通"));
        assert!(gate.begin(&req(2, "sub-m", "full_access", true)).unwrap_err().contains("嵌套上限"));
        assert!(gate.begin(&req(0, "sub-m", "supervised", false)).unwrap_err().contains("监督"));
        let (child, _) = gate.begin(&req(0, "sub-m", "supervised", true)).unwrap();
        assert_eq!(child.depth, 1);
        let mut grand = req(1, "sub-m", "full_access", true); grand.parent_id = Some(child.id.clone()); grand.from_model = "sub-m".into();
        let (g, flag) = gate.begin(&grand).unwrap(); assert_eq!(g.depth, 2);
        // 主模型唯一
        let mut other = req(0, "sub-m", "full_access", true); other.main_model = "另一主模型".into();
        assert!(gate.begin(&other).unwrap_err().contains("只能有一个主模型"));
        // 取消后不回填
        gate.cancel(&g.id).unwrap(); assert!(!flag.load(Ordering::SeqCst) == false);
        assert_eq!(gate.finish(&g.id, "迟到结果", true).unwrap().status, "cancelled");
        // 次数上限（已登记2次，上限3）
        gate.begin(&req(0, "sub-m", "full_access", true)).unwrap();
        assert!(gate.begin(&req(0, "sub-m", "full_access", true)).unwrap_err().contains("次数上限"));
        assert_eq!(gate.usage_by_model("root1")["magpie/sub-m"].0, 3);
    }
    #[test] fn cron_and_interval() {
        // 2026-12-21 00:00 UTC = 1766275200000? 用已知锚点：1970-01-01 00:00 UTC 周四
        let next = cron_next_ms("30 8 * * *", 0, 0).unwrap();
        assert_eq!(next, (8 * 60 + 30) * 60_000);
        let mon = cron_next_ms("0 9 * * 1", 0, 0).unwrap(); // 下个周一 09:00（1月5日）
        assert_eq!(mon, (4 * 24 * 60 + 9 * 60) * 60_000);
        assert!(cron_next_ms("99 * * * *", 0, 0).is_err());
        assert_eq!(plan_next_ms(&SchedulePlan::Interval { every_ms: 60_000 }, 1000, 0).unwrap(), Some(61_000));
        assert!(missed_compensation(&SchedulePlan::Interval { every_ms: 1000 }, 500, 1000).unwrap().contains("休眠错过周期，仅补最近一次"));
    }
    #[test] fn cron_offsets_real_timezone() {
        // 同一 UTC 时刻：东八区 08:30 = UTC 00:30；西五区 08:30 = UTC 13:30。
        let east = cron_next_ms("30 8 * * *", 0, 480).unwrap();
        let west = cron_next_ms("30 8 * * *", 0, -300).unwrap();
        assert_eq!(east, 30 * 60_000);
        assert_eq!(west, (13 * 60 + 30) * 60_000);
        assert_eq!(plan_next_ms(&SchedulePlan::Cron { expr: "0 9 * * *".into() }, east, 480).unwrap(), Some(60 * 60_000));
        assert_eq!(timezone_offset_min("Asia/Shanghai"), Some(480));
        assert_eq!(timezone_offset_min("UTC+08:00"), Some(480));
        assert_eq!(timezone_offset_min("GMT-05:30"), Some(-330));
        assert_eq!(timezone_offset_min("America/Los_Angeles"), Some(-480));
        assert!(timezone_offset_min("Not/AZone").is_none());
        let (offset, parsed) = resolve_timezone("Not/AZone");
        assert!(!parsed);
        assert_eq!(offset, local_tz_offset_min());
    }
    #[test] fn vector_semantic_and_rrf() {
        let doc = embed_text("含水层中氟化物含量偏高，长期饮用影响健康");
        let q = embed_text("地下水含氟对饮水安全有什么影响");
        let other = embed_text("今天股票市场大涨，科技股领涨");
        assert!(cosine(&q, &doc) > cosine(&q, &other), "{} vs {}", cosine(&q, &doc), cosine(&q, &other));
        let fused = rrf_fuse(&["a".into(), "b".into()], &["b".into(), "c".into()], 60.0);
        assert_eq!(fused[0].0, "b");
    }
    #[test] fn store_roles_files_attachments() {
        let dir = std::env::temp_dir().join(format!("yanban-t20-{}", now_ms()));
        let store = Task20Store::open(&dir).unwrap();
        store.set_role(&ProjectRole { project_id: "p1".into(), role: "查资料".into(), provider: "magpie".into(), model_id: "sub-m".into(), expert_id: String::new() }).unwrap();
        assert_eq!(store.route_role("p1", "查资料").unwrap().unwrap().model_id, "sub-m");
        assert!(store.route_role("p1", "写作").unwrap().is_none());
        let f = store.add_project_file("p1", "说明.md", "地下水氟含量数据".as_bytes()).unwrap();
        assert!(store.project_context("p1", "地下水", 1000).unwrap().contains("说明.md"));
        let again = store.attachment_add("说明.md", "地下水氟含量数据".as_bytes()).unwrap();
        assert!(again.deduplicated && again.sha256 == f.sha256);
        assert!(store.attachment_add("x.bin", &[0u8, 159, 146, 150]).is_err());
        // 图片附件带真实视觉载荷（信封含 base64 原图），不是一段描述文字
        let mut png = b"\x89PNG\r\n\x1a\n".to_vec(); png.extend([0u8; 8]); png.extend(10u32.to_be_bytes()); png.extend(20u32.to_be_bytes());
        let img = store.attachment_add("图.png", &png).unwrap();
        assert_eq!(img.kind, "image");
        assert!(img.text.contains(crate::vision::PREFIX) && img.text.contains("data:image/png;base64,"), "图片须带视觉载荷");
        let content = crate::vision::content(&img.text).unwrap();
        assert_eq!(content[0]["type"], "image_url");
        // 不支持的格式明确拦截，不假装发送成功
        assert!(store.attachment_add("图.gif", b"GIF89a123456").unwrap_err().contains("无法发送给视觉模型"));
        assert_eq!(known_context_window("codearts/deepseek-v4.1-flash-1017"), Some(1_048_576));
        assert_eq!(fmt_tokens(1_048_576), "1.05M"); assert_eq!(fmt_tokens(256_000), "256K");
        let _ = std::fs::remove_dir_all(dir);
    }
}
