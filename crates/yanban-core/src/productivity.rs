//! Portable P1 state and guarded local operations. UI shells only pass requests.
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{
    collections::{BTreeMap, BTreeSet},
    fs,
    path::{Component, Path, PathBuf},
    sync::{Mutex, OnceLock, RwLock},
};
pub fn now() -> u64 {
    crate::model_registry::now()
}
fn hash(b: &[u8]) -> String {
    crate::skills::hash(b)
}
fn id(prefix: &str) -> String {
    let mut b = [0u8; 16];
    getrandom::fill(&mut b).expect("OS random unavailable");
    format!(
        "{prefix}-{}",
        b.iter().map(|v| format!("{v:02x}")).collect::<String>()
    )
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Template {
    pub id: String,
    pub name: String,
    pub body: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Star {
    pub task_id: u64,
    pub message_index: usize,
    pub sha256: String,
    pub excerpt: String,
    pub at_ms: u64,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Audit {
    pub id: String,
    pub at_ms: u64,
    pub action: String,
    pub target: String,
    pub result: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Hunk {
    pub index: usize,
    pub before: String,
    pub after: String,
    pub accepted: Option<bool>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Change {
    pub id: String,
    pub path: String,
    pub base_hash: String,
    pub original: Option<String>,
    pub proposed: String,
    pub hunks: Vec<Hunk>,
    pub applied: bool,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Checkpoint {
    pub id: String,
    pub path: String,
    pub original: Option<String>,
    pub written_hash: String,
    pub at_ms: u64,
    pub restored: bool,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Step {
    pub id: String,
    pub title: String,
    pub prompt: String,
    pub depends_on: Vec<String>,
    pub confirmation: bool,
    pub approved: bool,
    pub state: String,
    pub task_id: Option<u64>,
    pub result: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Plan {
    pub id: String,
    pub title: String,
    pub revision: u64,
    pub mode: String,
    pub active: bool,
    pub steps: Vec<Step>,
    pub updated_at_ms: u64,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct Options {
    pub proxy: String,
    pub temperature: Option<f64>,
    pub top_p: Option<f64>,
    pub max_output_tokens: Option<u32>,
    pub notifications: bool,
    pub reduced_motion: bool,
    pub high_contrast: bool,
    pub input_estimate: bool,
    pub shortcut: bool,
    pub autostart: bool,
    pub tool_parallel: bool,
}
impl Default for Options {
    fn default() -> Self {
        Self {
            proxy: String::new(),
            temperature: None,
            top_p: None,
            max_output_tokens: None,
            notifications: false,
            reduced_motion: false,
            high_contrast: false,
            input_estimate: true,
            shortcut: false,
            autostart: false,
            tool_parallel: true,
        }
    }
}
impl Options {
    pub fn validate(&self) -> Result<(), String> {
        if !self.proxy.is_empty() {
            let u = reqwest::Url::parse(&self.proxy).map_err(|_| "代理地址无效")?;
            if !["http", "https"].contains(&u.scheme())
                || u.host_str().is_none()
                || !u.username().is_empty()
                || u.password().is_some()
                || u.query().is_some()
                || u.fragment().is_some()
                || u.path() != "/"
            {
                return Err("代理须为无凭据HTTP(S)主机与端口".into());
            }
        }
        if self
            .temperature
            .is_some_and(|x| !x.is_finite() || !(0.0..=2.0).contains(&x))
            || self
                .top_p
                .is_some_and(|x| !x.is_finite() || !(0.01..=1.0).contains(&x))
            || self
                .max_output_tokens
                .is_some_and(|x| !(16..=32768).contains(&x))
        {
            return Err("模型参数超出范围".into());
        }
        Ok(())
    }
}
static RUNTIME: OnceLock<RwLock<Options>> = OnceLock::new();
pub fn runtime_options() -> Options {
    RUNTIME
        .get_or_init(|| RwLock::new(Options::default()))
        .read()
        .map(|x| x.clone())
        .unwrap_or_default()
}
pub fn set_runtime(value: Options) {
    if let Ok(mut r) = RUNTIME
        .get_or_init(|| RwLock::new(Options::default()))
        .write()
    {
        *r = value;
    }
}
pub fn random_key() -> Result<String, String> {
    let mut b = [0u8; 32];
    getrandom::fill(&mut b).map_err(|_| "系统随机源不可用")?;
    Ok(crate::crypto::sha256_hex(&b))
}
pub fn verify_webhook(
    key: &str,
    stamp: &str,
    nonce: &str,
    signature: &str,
    body: &[u8],
    store: &Store,
) -> Result<(), String> {
    let time = stamp.parse::<u64>().map_err(|_| "签名时间无效")?;
    if now().abs_diff(time) > 60000
        || nonce.len() < 16
        || nonce.len() > 128
        || !nonce.chars().all(|c| c.is_ascii_alphanumeric() || c == '-')
    {
        return Err("签名过期或nonce无效".into());
    }
    let mut message = format!("{stamp}\n{nonce}\n").into_bytes();
    message.extend_from_slice(body);
    let expected = crate::crypto::hmac_sha256_hex(key.as_bytes(), &message);
    if !crate::crypto::constant_time_eq(expected.as_bytes(), signature.as_bytes()) {
        return Err("签名无效".into());
    }
    store.update(|s| {
        if s.webhook_replays.iter().any(|n| n == nonce) {
            return Err("拒绝重复Webhook".into());
        }
        s.webhook_replays.push(nonce.into());
        if s.webhook_replays.len() > 1000 {
            s.webhook_replays.remove(0);
        }
        Ok(())
    })
}
pub fn network(builder: reqwest::ClientBuilder) -> reqwest::ClientBuilder {
    let p = runtime_options().proxy;
    if p.is_empty() {
        // Direct mode must not silently inherit system/user proxy environment
        // variables; B07 is explicit about the selected proxy mode.
        builder.no_proxy()
    } else {
        match reqwest::Proxy::all(p) {
            Ok(p) => builder.proxy(p),
            Err(_) => builder.no_proxy(),
        }
    }
}
pub fn parameters(body: &mut Value, responses: bool) {
    let p = runtime_options();
    if let Some(v) = p.temperature {
        body["temperature"] = json!(v);
    }
    if let Some(v) = p.top_p {
        body["top_p"] = json!(v);
    }
    if let Some(v) = p.max_output_tokens {
        body[if responses {
            "max_output_tokens"
        } else {
            "max_tokens"
        }] = json!(v);
    }
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct State {
    pub schema_version: u32,
    pub revision: u64,
    pub templates: Vec<Template>,
    pub stars: Vec<Star>,
    pub changes: Vec<Change>,
    pub checkpoints: Vec<Checkpoint>,
    pub plans: Vec<Plan>,
    pub audit: Vec<Audit>,
    pub options: Options,
    pub webhook_replays: Vec<String>,
}
impl Default for State {
    fn default() -> Self {
        Self {
            schema_version: 1,
            revision: 0,
            templates: vec![
                Template {
                    id: "research".into(),
                    name: "研究问题".into(),
                    body: "请研究{{主题}}，区分证据、推断和未确认信息，并给出来源。".into(),
                },
                Template {
                    id: "review".into(),
                    name: "方案评审".into(),
                    body: "请评审{{方案}}：目标、约束、风险、实施步骤与验收条件。".into(),
                },
            ],
            stars: vec![],
            changes: vec![],
            checkpoints: vec![],
            plans: vec![],
            audit: vec![],
            options: Options::default(),
            webhook_replays: vec![],
        }
    }
}
impl State {
    pub fn validate(&self) -> Result<(), String> {
        if self.schema_version != 1
            || self.templates.len() > 100
            || self.stars.len() > 1000
            || self.plans.len() > 100
            || self.changes.len() > 50
            || self.checkpoints.len() > 100
            || self.audit.len() > 1000
        {
            return Err("P1数据版本或条数无效".into());
        }
        self.options.validate()?;
        for t in &self.templates {
            if t.id.len() > 100
                || t.name.trim().is_empty()
                || t.name.len() > 200
                || t.body.len() > 32768
            {
                return Err("模板无效".into());
            }
        }
        for p in &self.plans {
            validate_plan(p)?;
        }
        Ok(())
    }
    pub fn log(&mut self, action: &str, target: &str, result: &str) {
        self.audit.push(Audit {
            id: id("audit"),
            at_ms: now(),
            action: action.into(),
            target: target.chars().take(160).collect(),
            result: result.chars().take(200).collect(),
        });
        if self.audit.len() > 1000 {
            self.audit.remove(0);
        }
    }
}
pub struct Store {
    directory: PathBuf,
    value: Mutex<State>,
    pub recovered: bool,
}
impl Store {
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        fs::create_dir_all(&directory).map_err(|_| "P1目录不可写")?;
        let dest = directory.join("state.json");
        let mut recovered = false;
        let value = if dest.exists() {
            match load(&dest) {
                Ok(v) => v,
                Err(_) => {
                    let v = load(&directory.join("state.backup.json"))?;
                    recovered = true;
                    v
                }
            }
        } else if directory.join("state.backup.json").exists() {
            recovered = true;
            load(&directory.join("state.backup.json"))?
        } else {
            State::default()
        };
        set_runtime(value.options.clone());
        Ok(Self {
            directory,
            value: Mutex::new(value),
            recovered,
        })
    }
    pub fn get(&self) -> Result<State, String> {
        Ok(self.value.lock().map_err(|_| "P1锁不可用")?.clone())
    }
    pub fn update<T>(&self, f: impl FnOnce(&mut State) -> Result<T, String>) -> Result<T, String> {
        let mut guard = self.value.lock().map_err(|_| "P1锁不可用")?;
        let mut next = guard.clone();
        let result = f(&mut next)?;
        next.revision += 1;
        next.validate()?;
        let b = serde_json::to_vec_pretty(&next).map_err(|_| "P1编码失败")?;
        if b.len() > 16 * 1024 * 1024 {
            return Err("P1快照超过16MiB".into());
        }
        atomic(&self.directory.join("state.json"), &b)?;
        set_runtime(next.options.clone());
        *guard = next;
        Ok(result)
    }
    pub fn log(&self, a: &str, t: &str, r: &str) {
        let _ = self.update(|s| {
            s.log(a, t, r);
            Ok(())
        });
    }
}
fn load(p: &Path) -> Result<State, String> {
    if fs::metadata(p).map_err(|_| "P1备份不可读")?.len() > 16 * 1024 * 1024 {
        return Err("P1快照过大".into());
    }
    let v: State = serde_json::from_slice(&fs::read(p).map_err(|_| "P1文件不可读")?)
        .map_err(|_| "P1快照与备份损坏；原数据保留")?;
    v.validate()?;
    Ok(v)
}
pub fn atomic(path: &Path, b: &[u8]) -> Result<(), String> {
    let parent = path.parent().ok_or("写入目录无效")?;
    fs::create_dir_all(parent).map_err(|_| "创建目录失败")?;
    let next = path.with_extension(format!("{}.next", id("save")));
    use std::io::Write;
    let result = (|| -> Result<(), String> {
        let mut f = fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&next)
            .map_err(|_| "创建临时文件失败")?;
        f.write_all(b)
            .and_then(|_| f.sync_all())
            .map_err(|_| "持久化失败")?;
        drop(f);
        if path.exists() {
            fs::copy(path, path.with_extension("backup.json")).map_err(|_| "保存回滚备份失败")?;
        }
        #[cfg(windows)]
        if path.exists() {
            fs::remove_file(path).map_err(|_| "替换文件失败")?;
        }
        fs::rename(&next, path).map_err(|_| "提交文件失败".to_string())?;
        Ok(())
    })();
    // A failed atomic write must never leave its temporary staging file behind.
    if result.is_err() {
        let _ = fs::remove_file(&next);
    }
    result
}
pub fn render_template(body: &str, vars: &BTreeMap<String, String>) -> Result<String, String> {
    let mut text = body.to_string();
    for (k, v) in vars {
        if k.is_empty() || k.len() > 100 || v.len() > 32768 {
            return Err("模板变量无效".into());
        }
        text = text.replace(&format!("{{{{{k}}}}}"), v);
    }
    if text.contains("{{") || text.len() > 32768 {
        return Err("请填写全部模板变量；成稿不得超过32KiB".into());
    }
    Ok(text)
}
pub fn estimate(s: &str) -> usize {
    let wide = s.chars().filter(|c| !c.is_ascii()).count();
    wide + (s.len()
        - s.chars()
            .filter(|c| !c.is_ascii())
            .map(char::len_utf8)
            .sum::<usize>())
    .div_ceil(4)
}
// Only regular relative files in the selected sandbox. Reparse points are never traversed.
pub fn resolve(root: &Path, relative: &str) -> Result<PathBuf, String> {
    if relative.is_empty()
        || relative.len() > 240
        || relative.contains(['\\', ':'])
        || relative.chars().any(char::is_control)
    {
        return Err("路径无效".into());
    }
    let rel = Path::new(relative);
    if rel.is_absolute() || rel.components().any(|c| !matches!(c, Component::Normal(_))) {
        return Err("只能访问沙箱内相对文件".into());
    }
    let base = root.canonicalize().map_err(|_| "沙箱根不可读")?;
    let mut p = base.clone();
    for c in rel.components() {
        p.push(c);
        if let Ok(m) = fs::symlink_metadata(&p) {
            #[cfg(windows)]
            {
                use std::os::windows::fs::MetadataExt;
                if m.file_attributes() & 0x400 != 0 {
                    return Err("沙箱拒绝重解析点".into());
                }
            }
            if m.file_type().is_symlink() {
                return Err("沙箱拒绝符号链接".into());
            }
            if !p
                .canonicalize()
                .map_err(|_| "路径不可读")?
                .starts_with(&base)
            {
                return Err("文件越过沙箱".into());
            }
        }
    }
    Ok(p)
}
fn content(path: &Path) -> Result<Option<String>, String> {
    if !path.exists() {
        return Ok(None);
    }
    let m = fs::metadata(path).map_err(|_| "文件不可读")?;
    if !m.is_file() || m.len() > 512 * 1024 {
        return Err("仅支持512KiB内UTF-8普通文件".into());
    }
    fs::read_to_string(path)
        .map(Some)
        .map_err(|_| "文件不是UTF-8文本".into())
}
pub fn preview(root: &Path, path: &str) -> Result<Value, String> {
    let p = resolve(root, path)?;
    let text = content(&p)?.ok_or("文件不存在")?;
    Ok(
        json!({"path":path,"sha256":hash(text.as_bytes()),"bytes":text.len(),"text":text,"kind":Path::new(path).extension().and_then(|s|s.to_str()).unwrap_or("text")}),
    )
}
pub fn stage(s: &mut State, root: &Path, path: &str, proposed: &str) -> Result<Change, String> {
    if proposed.len() > 512 * 1024 {
        return Err("新内容超过512KiB".into());
    }
    let p = resolve(root, path)?;
    let original = content(&p)?;
    let old = original.as_deref().unwrap_or("");
    let a = old.split_inclusive('\n').collect::<Vec<_>>();
    let b = proposed.split_inclusive('\n').collect::<Vec<_>>();
    let mut hunks = vec![];
    let mut i = 0;
    while i < a.len().max(b.len()) {
        if a.get(i) == b.get(i) {
            i += 1;
            continue;
        }
        let start = i;
        let (mut before, mut after) = (String::new(), String::new());
        while i < a.len().max(b.len()) && a.get(i) != b.get(i) {
            before.push_str(a.get(i).copied().unwrap_or(""));
            after.push_str(b.get(i).copied().unwrap_or(""));
            i += 1;
        }
        hunks.push(Hunk {
            index: start,
            before,
            after,
            accepted: None,
        });
    }
    if hunks.is_empty() {
        return Err("文件内容相同".into());
    }
    let change = Change {
        id: id("diff"),
        path: path.into(),
        base_hash: hash(old.as_bytes()),
        original,
        proposed: proposed.into(),
        hunks,
        applied: false,
    };
    s.changes.retain(|c| !c.applied);
    s.changes.push(change.clone());
    s.log("diff_staged", path, "pending");
    Ok(change)
}
pub fn apply(s: &mut State, root: &Path, change_id: &str) -> Result<Checkpoint, String> {
    // Reject before touching the working file: writing first and only then
    // discovering the checkpoint cap is exceeded would leave the file changed
    // with no rollback record.
    if s.checkpoints.len() >= 100 {
        return Err("检查点数量已达上限（100），请先回滚或清理后再应用".into());
    }
    let c = s
        .changes
        .iter_mut()
        .find(|c| c.id == change_id)
        .ok_or("Diff不存在")?;
    if c.applied || c.hunks.iter().any(|h| h.accepted.is_none()) {
        return Err("请逐段确认或拒绝全部差异".into());
    }
    let p = resolve(root, &c.path)?;
    let actual = content(&p)?;
    if actual != c.original {
        return Err("文件已变化，请重新生成Diff".into());
    }
    let lines = c
        .original
        .as_deref()
        .unwrap_or("")
        .split_inclusive('\n')
        .collect::<Vec<_>>();
    let mut result = String::new();
    let mut at = 0;
    for h in &c.hunks {
        for l in &lines[at..h.index.min(lines.len())] {
            result.push_str(l);
        }
        result.push_str(if h.accepted == Some(true) {
            &h.after
        } else {
            &h.before
        });
        at = (h.index + h.before.split_inclusive('\n').count()).min(lines.len());
    }
    for l in &lines[at..] {
        result.push_str(l);
    }
    atomic(&p, result.as_bytes())?;
    let checkpoint = Checkpoint {
        id: id("checkpoint"),
        path: c.path.clone(),
        original: c.original.clone(),
        written_hash: hash(result.as_bytes()),
        at_ms: now(),
        restored: false,
    };
    c.applied = true;
    s.checkpoints.push(checkpoint.clone());
    s.log("file_applied", &checkpoint.path, "checkpoint_saved");
    Ok(checkpoint)
}
pub fn rollback(s: &mut State, root: &Path, key: &str) -> Result<(), String> {
    let c = s
        .checkpoints
        .iter_mut()
        .find(|c| c.id == key)
        .ok_or("检查点不存在")?;
    let p = resolve(root, &c.path)?;
    let actual = content(&p)?.ok_or("当前文件缺失")?;
    if c.restored || hash(actual.as_bytes()) != c.written_hash {
        return Err("文件在检查点后已改变，拒绝覆盖".into());
    }
    if let Some(text) = &c.original {
        atomic(&p, text.as_bytes())?;
    } else {
        fs::remove_file(p).map_err(|_| "移除新增文件失败")?;
    }
    c.restored = true;
    let path = c.path.clone();
    s.log("checkpoint_rollback", &path, "restored");
    Ok(())
}
pub fn new_plan(title: &str, lines: &str, mode: &str) -> Result<Plan, String> {
    let mut steps = vec![];
    for (i, l) in lines.lines().filter(|l| !l.trim().is_empty()).enumerate() {
        let confirmation = l.trim().starts_with('?');
        let prompt = l.trim().trim_start_matches('?').trim();
        steps.push(Step {
            id: format!("step-{}", i + 1),
            title: prompt.chars().take(80).collect(),
            prompt: prompt.into(),
            depends_on: if i > 0 && mode == "serial" {
                vec![format!("step-{i}")]
            } else {
                vec![]
            },
            confirmation,
            approved: false,
            state: "pending".into(),
            task_id: None,
            result: String::new(),
        });
    }
    let p = Plan {
        id: id("plan"),
        title: title.into(),
        revision: 1,
        mode: mode.into(),
        active: false,
        steps,
        updated_at_ms: now(),
    };
    validate_plan(&p)?;
    Ok(p)
}
pub fn validate_plan(p: &Plan) -> Result<(), String> {
    if p.title.is_empty()
        || p.title.len() > 300
        || p.steps.is_empty()
        || p.steps.len() > 32
        || !["serial", "parallel", "dag"].contains(&p.mode.as_str())
    {
        return Err("计划需1–32步，调度为serial/parallel/dag".into());
    }
    let ids = p
        .steps
        .iter()
        .map(|s| s.id.as_str())
        .collect::<BTreeSet<_>>();
    if ids.len() != p.steps.len() {
        return Err("步骤ID重复".into());
    }
    let mut visited = BTreeSet::new();
    for s in &p.steps {
        if s.id.len() > 100
            || s.prompt.is_empty()
            || s.prompt.len() > 32768
            || !["pending", "running", "done", "failed", "cancelled"].contains(&s.state.as_str())
            || s.depends_on.iter().any(|d| !ids.contains(d.as_str()))
        {
            return Err("步骤内容或依赖无效".into());
        }
    }
    loop {
        let before = visited.len();
        for s in &p.steps {
            if s.depends_on.iter().all(|d| visited.contains(d)) {
                visited.insert(s.id.clone());
            }
        }
        if before == visited.len() {
            break;
        }
    }
    if visited.len() != ids.len() {
        return Err("DAG存在环".into());
    }
    Ok(())
}
pub fn ready(p: &Plan) -> Vec<String> {
    if !p.active || p.steps.iter().any(|s| s.state == "failed") {
        return vec![];
    }
    let running = p.steps.iter().filter(|s| s.state == "running").count();
    let limit: usize = if p.mode == "serial" { 1 } else { 3 };
    p.steps
        .iter()
        .filter(|s| {
            s.state == "pending"
                && (!s.confirmation || s.approved)
                && s.depends_on
                    .iter()
                    .all(|d| p.steps.iter().any(|v| &v.id == d && v.state == "done"))
        })
        .take(limit.saturating_sub(running))
        .map(|s| s.id.clone())
        .collect()
}
pub fn replan(p: &mut Plan, lines: &str) -> Result<(), String> {
    if p.steps.iter().any(|s| s.state == "running") {
        return Err("请等待运行步骤完成后重规划".into());
    }
    let mut tail = new_plan(&p.title, lines, &p.mode)?.steps;
    let completed = p
        .steps
        .iter()
        .filter(|s| s.state == "done")
        .cloned()
        .collect::<Vec<_>>();
    let offset = p.revision + 1;
    for s in &mut tail {
        s.id = format!("r{offset}-{}", s.id);
        for d in &mut s.depends_on {
            *d = format!("r{offset}-{d}");
        }
    }
    if let Some(last) = completed.last() {
        for s in &mut tail {
            if s.depends_on.is_empty() {
                s.depends_on.push(last.id.clone());
            }
        }
    }
    p.steps = completed.into_iter().chain(tail).collect();
    p.revision += 1;
    p.updated_at_ms = now();
    validate_plan(p)
}
pub fn sop() -> Value {
    json!([{ "id":"research","name":"研究与复核","lines":"界定问题与检索范围\n收集并核对来源\n?确认来源与研究范围\n整理证据与反例\n输出结论与待核验项","experts":["general","researcher","reviewer"]},{"id":"delivery","name":"方案交付评审","lines":"梳理需求与验收清单\n设计实现方案\n?确认方案\n执行并记录结果\n独立审查与验收","experts":["general","coder","reviewer"]}])
}
pub fn export_thread(thread: &crate::session_store::ThreadView) -> String {
    let mut out = format!("# {}\n\n", thread.task.title);
    for m in &thread.messages {
        out += &format!("## {} · {}\n\n{}\n\n", m.role, m.created_at_ms, m.text);
    }
    out
}
pub async fn terminal(root: &Path, command: &str) -> Result<Value, String> {
    if command.len() > 300 || command.contains(['\n', '\r', ';', '|', '&', '>', '<', ' ']) {
        return Err("终端拒绝脚本、重定向与命令链".into());
    }
    let args = command.split_whitespace().collect::<Vec<_>>();
    let started = std::time::Instant::now();
    let output=match args.as_slice(){["pwd"]=>root.canonicalize().map_err(|_|"目录不可读")?.to_string_lossy().into_owned(),["help"]=>"pwd / ls / cat <相对路径> / hash <相对路径> / git --version / cargo --version。仅只读白名单，无通用shell与任意执行。".into(),["ls"]=>{let mut rows=vec![];for e in fs::read_dir(root).map_err(|_|"目录不可读")?.take(200){let e=e.map_err(|_|"目录枚举失败")?;rows.push(e.file_name().to_string_lossy().into_owned());}rows.sort();rows.join("\n")},["cat",path]=>content(&resolve(root,path)?)?.ok_or("文件不存在")?,["hash",path]=>hash(content(&resolve(root,path)?)?.ok_or("文件不存在")?.as_bytes()),[program,"--version"] if ["git","cargo"].contains(program)=>{
 let mut cmd=tokio::process::Command::new(program);cmd.arg("--version").current_dir(root).kill_on_drop(true).env_clear();for k in ["PATH","SystemRoot","WINDIR","TEMP","TMP","RUSTUP_HOME","CARGO_HOME"]{if let Some(v)=std::env::var_os(k){cmd.env(k,v);}}
 #[cfg(windows)]cmd.creation_flags(0x08000000);
 let result=tokio::time::timeout(std::time::Duration::from_secs(10),cmd.output()).await.map_err(|_|"终端命令超过10秒")?.map_err(|_|"命令不可用")?;if !result.status.success(){return Err("命令返回失败".into());}String::from_utf8_lossy(&result.stdout).chars().take(65536).collect()},_=>return Err("命令不在只读沙箱白名单；输入help查看".into())};
    if output.len() > 65536 {
        return Err("终端输出超过64KiB".into());
    }
    Ok(
        json!({"command":command,"output":output,"exit_code":0,"elapsed_ms":started.elapsed().as_millis(),"timeout_seconds":10,"sandbox":"readonly_allowlist"}),
    )
}
fn backup_path(name: &str) -> bool {
    let p = Path::new(name);
    if name
        .chars()
        .any(|c| c == char::from(92) || c == char::from(58))
        || p.components().any(|c| !matches!(c, Component::Normal(_)))
    {
        return false;
    }
    if [
        "settings-v1/settings-v1.json",
        "references-v1.json",
        "p1-v1/state.json",
    ]
    .contains(&name)
    {
        return true;
    }
    let parts = name.split('/').collect::<Vec<_>>();
    parts.len() == 2
        && ["session-v1", "ecosystem-v1"].contains(&parts[0])
        && parts[1].ends_with(".json")
        && parts[1].starts_with(if parts[0] == "session-v1" {
            "session-"
        } else {
            "state-"
        })
}
pub fn backup(root: &Path) -> Result<Value, String> {
    let mut files = serde_json::Map::new();
    for (dir, prefix) in [("session-v1", "session-"), ("ecosystem-v1", "state-")] {
        let folder = root.join(dir);
        if folder.exists() {
            let mut paths = fs::read_dir(&folder)
                .map_err(|_| "备份枚举失败")?
                .filter_map(Result::ok)
                .map(|e| e.path())
                .filter(|p| {
                    p.file_name()
                        .and_then(|s| s.to_str())
                        .is_some_and(|s| s.starts_with(prefix) && s.ends_with(".json"))
                })
                .collect::<Vec<_>>();
            paths.sort();
            if let Some(p) = paths.last() {
                let name = format!("{dir}/{}", p.file_name().unwrap().to_string_lossy());
                files.insert(name, backup_entry(p)?);
            }
        }
    }
    for name in [
        "settings-v1/settings-v1.json",
        "references-v1.json",
        "p1-v1/state.json",
    ] {
        let path = root.join(name);
        if path.exists() {
            files.insert(name.into(), backup_entry(&path)?);
        }
    }
    let v = json!({"schema_version":1,"version":crate::VERSION,"at_ms":now(),"files":files,"scope":"本地会话/资料元数据/设置/引用/P1；不含凭据、SSH、连接器授权、技能包或沙箱文件"});
    validate_backup(&v)?;
    Ok(v)
}
fn backup_entry(p: &Path) -> Result<Value, String> {
    let bytes = fs::read(p).map_err(|_| "备份读取失败")?;
    if bytes.len() > 64 * 1024 * 1024 {
        return Err("备份单文件超过64MiB".into());
    }
    let text = String::from_utf8(bytes).map_err(|_| "备份文件非UTF8")?;
    Ok(json!({"sha256":hash(text.as_bytes()),"text":text}))
}
pub fn validate_backup(v: &Value) -> Result<(), String> {
    if v["schema_version"] != 1 {
        return Err("备份版本无效".into());
    }
    let files = v["files"].as_object().ok_or("备份缺少文件")?;
    if files.is_empty() || files.len() > 5 || v.to_string().len() > 96 * 1024 * 1024 {
        return Err("备份范围或体积无效".into());
    }
    let mut types = BTreeSet::new();
    for (name, entry) in files {
        if !backup_path(name) || !types.insert(name.split('/').next().unwrap_or(name)) {
            return Err("备份路径越界或类型重复".into());
        }
        let text = entry["text"].as_str().ok_or("备份缺少正文")?;
        if entry["sha256"] != hash(text.as_bytes()) {
            return Err("备份散列不匹配".into());
        }
        if name.starts_with("session-v1/") {
            let data: crate::session::SessionSnapshot =
                serde_json::from_str(text).map_err(|_| "会话备份无效")?;
            data.validate()?;
        } else if name.starts_with("ecosystem-v1/") {
            let data: crate::ecosystem::EcosystemSnapshot =
                serde_json::from_str(text).map_err(|_| "资料备份无效")?;
            crate::ecosystem::EcosystemStore::from_snapshot(data)?;
        } else if name.starts_with("settings-v1/") {
            let data: crate::settings::Settings =
                serde_json::from_str(text).map_err(|_| "设置备份无效")?;
            data.validate()?;
        } else if name.starts_with("p1-v1/") {
            let data: State = serde_json::from_str(text).map_err(|_| "P1备份无效")?;
            data.validate()?;
        } else {
            let data: Vec<crate::research::Citation> =
                serde_json::from_str(text).map_err(|_| "引用备份无效")?;
            if data.len() > 500 {
                return Err("引用条目过多".into());
            }
        }
    }
    Ok(())
}
pub fn stage_restore(root: &Path, v: &Value) -> Result<(), String> {
    validate_backup(v)?;
    atomic(
        &root.join("restore-pending.json"),
        &serde_json::to_vec(v).map_err(|_| "备份编码失败")?,
    )
}
pub fn apply_restore(root: &Path) -> Result<(), String> {
    let pending = root.join("restore-pending.json");
    if !pending.exists() {
        return Ok(());
    }
    if fs::metadata(&pending).map_err(|_| "恢复不可读")?.len() > 96 * 1024 * 1024 {
        return Err("恢复包过大".into());
    }
    let v: Value = serde_json::from_slice(&fs::read(&pending).map_err(|_| "恢复不可读")?)
        .map_err(|_| "恢复包无效")?;
    validate_backup(&v)?;
    let archive = root.join(format!("before-restore-{}", now()));
    fs::create_dir_all(&archive).map_err(|_| "恢复前备份目录失败")?;
    for (name, entry) in v["files"].as_object().unwrap() {
        let text = entry["text"].as_str().unwrap();
        let directory = name.split('/').next().unwrap_or(name);
        if ["session-v1", "ecosystem-v1"].contains(&directory) {
            // The restored snapshot must be what `open()` actually loads. Both
            // loaders pick the lexicographically-newest valid file, so instead of
            // writing back the old filename (which a newer on-disk snapshot would
            // overshadow) we (1) move every existing snapshot in this directory
            // into the pre-restore archive — retrievable, never deleted — and then
            // (2) drop the restored content in as a fresh, newest snapshot.
            let dir = root.join(directory);
            fs::create_dir_all(&dir).map_err(|_| "恢复目录创建失败")?;
            let prefix = if directory == "session-v1" { "session-" } else { "state-" };
            let backup_dir = archive.join(directory);
            fs::create_dir_all(&backup_dir).map_err(|_| "恢复前备份失败")?;
            // On-disk snapshots are named `{prefix}{stamp:032x}-{pid}-{seq}.json`
            // where the stamp is epoch *nanoseconds* (see session_store/ecosystem_store
            // persist). Track the largest existing stamp so the restored snapshot can be
            // given a strictly greater one and thus be the file `open()` loads — even if
            // some old snapshot could not be archived for any reason.
            let mut max_stamp: u128 = 0;
            for e in fs::read_dir(&dir).map_err(|_| "恢复枚举失败")?.filter_map(Result::ok) {
                let n = e.file_name().to_string_lossy().into_owned();
                if n.starts_with(prefix) && n.ends_with(".json") {
                    if let Some(rest) = n.strip_prefix(prefix) {
                        if let Some(hex) = rest.split('-').next() {
                            if hex.len() == 32 {
                                if let Ok(v) = u128::from_str_radix(hex, 16) {
                                    max_stamp = max_stamp.max(v);
                                }
                            }
                        }
                    }
                    fs::rename(e.path(), backup_dir.join(&n)).map_err(|_| "保留旧快照失败")?;
                }
            }
            let now_nanos = std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|d| d.as_nanos())
                .unwrap_or(0);
            let fresh_stamp = now_nanos.max(max_stamp.saturating_add(1));
            let fresh = format!("{prefix}{fresh_stamp:032x}-restore.json");
            atomic(&dir.join(fresh), text.as_bytes())?;
        } else {
            let target = root.join(name);
            if target.exists() {
                let dest = archive.join(name);
                fs::create_dir_all(dest.parent().unwrap()).map_err(|_| "保留目录失败")?;
                fs::rename(&target, &dest).map_err(|_| "保留旧文件失败")?;
            }
            atomic(&target, text.as_bytes())?;
        }
    }
    fs::rename(pending, archive.join("restored-package.json")).map_err(|_| "恢复提交失败".into())
}
