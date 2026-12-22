//! Local expert packages are data. Only explicit previews read content and only a
//! digest-matched import changes the device's ecosystem. Never load plugin runtimes.
use crate::{
    ecosystem::{EcosystemSnapshot, EcosystemStore},
    skills::{hash, safe_path, InstalledSkill, Skill, SkillSource},
    Expert,
};
use base64::{engine::general_purpose::STANDARD, Engine};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    collections::{BTreeMap, BTreeSet},
    fs,
    io::Read,
    path::{Path, PathBuf},
};

const MANIFESTS: [&str; 4] = [
    ".workbuddy-plugin/plugin.json",
    ".codebuddy-plugin/plugin.json",
    ".claude-plugin/plugin.json",
    "plugin.json",
];
const DOC: usize = 64 * 1024;
type Files = BTreeMap<String, Vec<u8>>;
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct Script {
    pub path: String,
    pub sha256: String,
    pub supported: bool,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct Registration {
    pub plugin: String,
    pub role: String,
    pub version: String,
    pub sha256: String,
    pub avatar: Option<String>,
    pub directory: String,
    pub skill_ids: Vec<String>,
    pub scripts: Vec<Script>,
    pub installed_ms: u64,
    pub updated_ms: u64,
}
#[derive(Clone, Serialize)]
pub struct Entry {
    pub name: String,
    pub plugin: String,
    pub role: String,
    pub description: String,
    pub version: String,
    pub directory: String,
    pub persona: String,
    pub source: String,
    pub installed: Option<RegistrationSummary>,
}
#[derive(Clone, Serialize)]
pub struct RegistrationSummary {
    pub version: String,
    pub sha256: String,
}
#[derive(Default, Serialize)]
pub struct Scan {
    pub entries: Vec<Entry>,
    pub skipped: usize,
    pub limited: bool,
    pub roots: usize,
}
#[derive(Serialize)]
pub struct Preview {
    pub expert: Expert,
    pub registration: Registration,
    pub skills: Vec<Skill>,
    pub manifest: Value,
    pub previous: Option<RegistrationSummary>,
    pub status: String,
}

fn clean_root(dir: &Path) -> Result<(), String> {
    if !dir.is_absolute()
        || dir
            .components()
            .any(|c| matches!(c, std::path::Component::ParentDir))
    {
        return Err("请提供本机专家目录的完整路径".into());
    }
    #[cfg(windows)]
    if !matches!(dir.components().next(),Some(std::path::Component::Prefix(p)) if matches!(p.kind(),std::path::Prefix::Disk(_)))
    {
        return Err("只读取本地盘符路径".into());
    }
    for p in dir.ancestors() {
        if p.file_name()
            .is_some_and(|s| s.eq_ignore_ascii_case(".codex") || s.eq_ignore_ascii_case(".git"))
        {
            return Err("不读取配置目录".into());
        }
        check(p)?;
    }
    Ok(())
}
fn check(p: &Path) -> Result<fs::Metadata, String> {
    let m = fs::symlink_metadata(p).map_err(|_| "本地文件不可读")?;
    #[cfg(windows)]
    {
        use std::os::windows::fs::MetadataExt;
        if m.file_attributes() & 0x400 != 0 {
            return Err("不支持重解析点".into());
        }
    }
    if m.is_symlink() || (!m.is_file() && !m.is_dir()) {
        return Err("不支持链接或特殊文件".into());
    }
    Ok(m)
}
fn read(dir: &Path, path: &str, max: usize) -> Result<Vec<u8>, String> {
    safe_path(path)?;
    let mut p = dir.to_path_buf();
    for part in path.split('/') {
        p.push(part);
        check(&p)?;
    }
    let m = check(&p)?;
    if !m.is_file() || m.len() > max as u64 {
        return Err(format!("文件类型或大小超限 · {path}"));
    }
    let mut out = vec![];
    fs::File::open(&p)
        .map_err(|_| "打开文件失败")?
        .take((max + 1) as u64)
        .read_to_end(&mut out)
        .map_err(|_| "读取失败")?;
    if out.len() > max {
        return Err("读取超限".into());
    }
    Ok(out)
}
fn utf8(bytes: &[u8]) -> Result<&str, String> {
    Ok(std::str::from_utf8(bytes)
        .map_err(|_| "专家文件必须是 UTF-8")?
        .trim_start_matches('\u{feff}'))
}
fn local(v: &Value) -> Option<&str> {
    v.as_str()
        .or_else(|| v.get("zh")?.as_str())
        .or_else(|| v.get("zh-CN")?.as_str())
        .or_else(|| v.get("en")?.as_str())
        .filter(|s| !s.trim().is_empty())
}
fn value<'a>(v: &'a Value, keys: &[&str]) -> Option<&'a str> {
    keys.iter().find_map(|k| local(&v[*k]))
}
fn md(bytes: &[u8]) -> Result<(Value, String), String> {
    let text = utf8(bytes)?.replace("\r\n", "\n");
    let mut meta = serde_json::json!({});
    let body = if let Some(rest) = text.strip_prefix("---\n") {
        let (head, body) = rest.split_once("\n---\n").ok_or("人设元数据缺少结束行")?;
        let mut lines = head.lines().peekable();
        while let Some(line) = lines.next() {
            if line.starts_with(char::is_whitespace) {
                continue;
            }
            let Some((k, v)) = line.split_once(':') else {
                continue;
            };
            let v = v.trim();
            if ![
                "name",
                "displayName",
                "description",
                "version",
                "avatar",
                "quickPrompts",
                "skills",
                "shortcuts",
            ]
            .contains(&k)
            {
                continue;
            }
            if !meta[k].is_null() {
                return Err("人设元数据字段重复".into());
            }
            if v.starts_with(['|', '>']) || v.is_empty() {
                let mut parts = vec![];
                while lines
                    .peek()
                    .is_some_and(|s| s.starts_with(char::is_whitespace) || s.trim().is_empty())
                {
                    let part = lines.next().unwrap().trim();
                    if !part.is_empty() {
                        parts.push(part.trim_start_matches("- "))
                    }
                }
                meta[k] = if ["quickPrompts", "skills", "shortcuts"].contains(&k) {
                    serde_json::json!(parts)
                } else {
                    Value::String(parts.join(" "))
                };
            } else {
                meta[k] = serde_json::from_str(v)
                    .unwrap_or_else(|_| Value::String(v.trim_matches('\'').into()));
            }
        }
        body
    } else {
        &text
    };
    let prompt = body.trim();
    if prompt.is_empty()
        || prompt.len() > 48 * 1024
        || prompt.contains("<yanban-skills>")
        || prompt.contains("</yanban-skills>")
    {
        return Err("人设或技能为空、超过 48 KiB 或含保留标识".into());
    }
    Ok((meta, prompt.into()))
}
fn paths(v: &Value) -> Vec<String> {
    let list = match v {
        Value::Array(a) => a.iter().collect::<Vec<_>>(),
        Value::Null => vec![],
        _ => vec![v],
    };
    list.into_iter()
        .filter_map(|x| local(x).or_else(|| value(x, &["path", "file", "name"])))
        .map(|x| x.trim_start_matches("./").to_string())
        .collect()
}
fn role_of(p: &str) -> &str {
    let p = p.strip_suffix("/SKILL.md").unwrap_or(p);
    p.rsplit('/').next().unwrap_or(p).trim_end_matches(".md")
}
fn label(dir: &Path) -> String {
    dir.file_name()
        .unwrap_or_default()
        .to_string_lossy()
        .into_owned()
}
fn read_manifest(dir: &Path) -> Result<(Option<String>, Value), String> {
    for f in MANIFESTS {
        if dir.join(f).try_exists().unwrap_or(true) {
            let bytes = read(dir, f, DOC)?;
            let m: Value = serde_json::from_str(utf8(&bytes)?).map_err(|_| "plugin.json 无效")?;
            if !m.is_object() {
                return Err("清单必须是对象".into());
            }
            return Ok((Some(f.into()), m));
        }
    }
    Ok((None, serde_json::json!({})))
}
fn identity(plugin: &str, role: &str) -> String {
    format!(
        "custom-local-{}",
        &hash(format!("{}\0{}", plugin.to_lowercase(), role.to_lowercase()).as_bytes())[..24]
    )
}
fn prior(s: &EcosystemSnapshot, id: &str) -> Option<RegistrationSummary> {
    s.local_experts.get(id).map(|r| RegistrationSummary {
        sha256: r.sha256.clone(),
        version: r.version.clone(),
    })
}
fn persona_paths(dir: &Path, m: &Value) -> Result<BTreeSet<String>, String> {
    let mut results = BTreeSet::new();
    for key in ["agents", "experts", "promptFile", "agent", "personaFile"] {
        for p in paths(&m[key]) {
            safe_path(&p)?;
            if p.ends_with(".md") {
                results.insert(p);
            }
        }
    }
    for sub in ["agents", "experts"] {
        let d = dir.join(sub);
        if !d.exists() {
            continue;
        }
        check(&d)?;
        for entry in fs::read_dir(d)
            .map_err(|_| "无法读取专家目录")?
            .take(128)
            .flatten()
        {
            let f = entry.path();
            let name = label(&f);
            safe_path(&name)?;
            let meta = check(&f)?;
            if meta.is_file() && name.ends_with(".md") {
                results.insert(format!("{sub}/{name}"));
            } else if meta.is_dir() && f.join("SKILL.md").is_file() {
                results.insert(format!("{sub}/{name}/SKILL.md"));
            }
        }
    }
    for file in [
        "EXPERT.md",
        "persona.md",
        "prompt.md",
        "AGENT.md",
        "SOUL.md",
    ] {
        if dir.join(file).is_file() {
            results.insert(file.into());
        }
    }
    if results.is_empty()
        && value(m, &["systemPrompt", "system_prompt", "persona", "prompt"]).is_some()
    {
        results.insert("@inline".into());
    }
    if results.is_empty() && dir.join("SKILL.md").is_file() {
        results.insert("SKILL.md".into());
    }
    Ok(results)
}
fn entry(
    dir: &Path,
    m: &Value,
    p: &str,
    meta: &Value,
    source: &str,
    s: &EcosystemSnapshot,
) -> Entry {
    let plugin = value(m, &["name", "id"])
        .map(str::to_owned)
        .unwrap_or_else(|| label(dir));
    let role = if p.contains('/') { role_of(p) } else { &plugin };
    let id = identity(&plugin, role);
    let name = value(meta, &["displayName"])
        .or_else(|| value(m, &["displayName", "title"]))
        .or_else(|| value(meta, &["name"]))
        .unwrap_or(role);
    Entry {
        name: name.into(),
        plugin: plugin.clone(),
        role: role.into(),
        description: value(meta, &["description"])
            .or_else(|| value(m, &["description"]))
            .unwrap_or(name)
            .into(),
        version: value(m, &["version"])
            .or_else(|| value(meta, &["version"]))
            .unwrap_or("1.0.0")
            .into(),
        directory: dir.to_string_lossy().into(),
        persona: p.into(),
        source: source.into(),
        installed: prior(s, &id),
    }
}
fn walk(
    dir: &Path,
    depth: usize,
    source: &str,
    s: &EcosystemSnapshot,
    out: &mut Scan,
    budget: &mut usize,
) {
    if *budget == 0 || out.entries.len() >= 1200 {
        out.limited = true;
        return;
    }
    *budget -= 1;
    if check(dir).is_err() {
        out.skipped += 1;
        return;
    }
    let Ok((manifest, m)) = read_manifest(dir) else {
        out.skipped += 1;
        return;
    };
    let direct = manifest.is_some()
        || [
            "SKILL.md",
            "EXPERT.md",
            "persona.md",
            "prompt.md",
            "SOUL.md",
            "AGENT.md",
        ]
        .iter()
        .any(|f| dir.join(f).is_file())
        || dir.join("agents").is_dir();
    if direct {
        let Ok(personas) = persona_paths(dir, &m) else {
            out.skipped += 1;
            return;
        };
        for p in personas {
            let meta = if p == "@inline" {
                Value::Null
            } else {
                match read(dir, &p, DOC).and_then(|b| md(&b)) {
                    Ok((meta, _)) => meta,
                    Err(_) => {
                        out.skipped += 1;
                        continue;
                    }
                }
            };
            out.entries.push(entry(dir, &m, &p, &meta, source, s));
        }
        return;
    }
    if depth == 0 {
        return;
    }
    let Ok(items) = fs::read_dir(dir) else {
        out.skipped += 1;
        return;
    };
    for item in items.take(2049).flatten() {
        let path = item.path();
        let name = label(&path);
        if name.starts_with('.')
            || [
                "node_modules",
                "scripts",
                "skills",
                "assets",
                "avatars",
                ".git",
                "target",
                "build",
                "logs",
                "data",
            ]
            .contains(&name.as_str())
        {
            continue;
        }
        if item.file_type().is_ok_and(|t| t.is_dir()) {
            if *budget == 0 {
                out.limited = true;
                break;
            }
            walk(&path, depth - 1, source, s, out, budget);
        }
    }
}
fn index(dir: &Path, out: &mut Scan, s: &EcosystemSnapshot) {
    let Ok(bytes) = read(dir, "manifest.json", 4 * 1024 * 1024) else {
        return;
    };
    let Ok(j) = serde_json::from_slice::<Value>(&bytes) else {
        return;
    };
    let list = match &j["experts"] {
        Value::Array(a) => a.iter().collect::<Vec<_>>(),
        Value::Object(o) => o.values().collect(),
        _ => return,
    };
    for e in list.into_iter().take(1000) {
        let Some(name) = value(e, &["displayName", "name", "id"]) else {
            continue;
        };
        let plugin = value(e, &["plugin", "agentName", "id"]).unwrap_or(name);
        let role = value(e, &["agentName", "id"]).unwrap_or(plugin);
        if out
            .entries
            .iter()
            .any(|r| r.plugin == plugin && r.role == role)
        {
            continue;
        }
        out.entries.push(Entry {
            name: name.into(),
            plugin: plugin.into(),
            role: role.into(),
            version: value(e, &["version"]).unwrap_or("—").into(),
            description: value(e, &["description", "profession"])
                .unwrap_or("")
                .into(),
            directory: String::new(),
            persona: String::new(),
            source: "仅索引 · 缺少本地文件".into(),
            installed: prior(s, &identity(plugin, role)),
        });
    }
}
pub fn scan(root: &str, s: &EcosystemSnapshot) -> Result<Scan, String> {
    let mut out = Scan::default();
    let mut roots = Vec::new();
    let mut budget = 6000;
    if root.trim().is_empty() {
        if let Some(home) = std::env::var_os("USERPROFILE").or_else(|| std::env::var_os("HOME")) {
            for base in [
                PathBuf::from(&home).join(".workbuddy"),
                PathBuf::from(&home).join("WorkBuddy"),
            ] {
                for path in [
                    "experts",
                    "my-experts",
                    "plugins/marketplaces/my-experts",
                    "plugins/cache",
                    "plugins",
                    "app/cache/experts",
                ] {
                    let p = base.join(path);
                    if p.is_dir() {
                        roots.push((p, path))
                    }
                }
                if let Ok(entries) = fs::read_dir(&base) {
                    for item in entries.take(256).flatten() {
                        if label(&item.path()).starts_with("user-")
                            || label(&item.path()).len() == 36
                        {
                            for sub in ["experts", "my-experts", "plugins"] {
                                let p = item.path().join(sub);
                                if p.is_dir() {
                                    roots.push((p, sub));
                                }
                            }
                        }
                    }
                }
            }
        }
    } else {
        let p = PathBuf::from(root.trim());
        clean_root(&p)?;
        if !p.is_dir() {
            return Err("请选择专家或插件目录".into());
        }
        roots.push((p, "指定目录"));
    }
    for (dir, source) in &roots {
        if clean_root(dir).is_err() {
            out.skipped += 1;
            continue;
        }
        out.roots += 1;
        walk(
            dir,
            if *source == "plugins" { 1 } else { 6 },
            source,
            s,
            &mut out,
            &mut budget,
        );
    }
    let mut seen = BTreeSet::new();
    out.entries
        .retain(|e| seen.insert((e.directory.clone(), e.persona.clone())));
    for (dir, _) in &roots {
        if clean_root(dir).is_ok() {
            index(dir, &mut out, s)
        }
    }
    out.entries.sort_by_key(|r| {
        (
            r.directory.is_empty(),
            r.installed.is_none(),
            r.name.clone(),
        )
    });
    Ok(out)
}

fn subfiles(dir: &Path, sub: &str, depth: usize, out: &mut BTreeSet<String>) -> Result<(), String> {
    safe_path(sub)?;
    let folder = dir.join(sub);
    if !folder.exists() {
        return Ok(());
    }
    let mut path = dir.to_path_buf();
    for part in sub.split('/') {
        path.push(part);
        check(&path)?;
    }
    if depth == 0 || out.len() > 256 {
        return Err("插件目录层级或文件数量超限".into());
    }
    for item in fs::read_dir(folder)
        .map_err(|_| "读取插件子目录失败")?
        .take(257)
    {
        let f = item.map_err(|_| "目录项不可读")?.path();
        let file = format!("{sub}/{}", label(&f));
        safe_path(&file)?;
        if check(&f)?.is_dir() {
            subfiles(dir, &file, depth - 1, out)?;
        } else {
            out.insert(file);
            if out.len() > 256 {
                return Err("文件超过 256 项".into());
            }
        }
    }
    Ok(())
}
fn take(dir: &Path, files: &mut Files, path: &str, limit: usize) -> Result<Vec<u8>, String> {
    let b = read(dir, path, limit)?;
    if files.len() >= 256 || files.values().map(Vec::len).sum::<usize>() + b.len() > 4 * 1024 * 1024
    {
        return Err("专家包读取超过限额".into());
    }
    files.insert(path.into(), b.clone());
    Ok(b)
}
fn image(dir: &Path, m: &Value, meta: &Value, files: &mut Files) -> Result<Option<String>, String> {
    fn get(v: &Value) -> Option<&str> {
        value(v, &["avatar", "icon", "avatarPath"])
    }
    let p = get(meta).or_else(|| get(m)).or_else(|| {
        ["avatar.png", "avatar.jpg", "icon.png", "assets/avatar.png"]
            .into_iter()
            .find(|p| dir.join(p).is_file())
    });
    let Some(p) = p else { return Ok(None) };
    let p = p.trim_start_matches("./");
    if p.contains("://") || p.starts_with("data:") || !p.contains('.') {
        return Ok(None);
    }
    safe_path(p)?;
    if !dir.join(p).is_file() {
        return Ok(None);
    }
    let b = take(dir, files, p, 512 * 1024)?;
    let kind = if b.starts_with(b"\x89PNG\r\n\x1a\n") {
        "png"
    } else if b.starts_with(&[255, 216, 255]) {
        "jpeg"
    } else if b.starts_with(b"RIFF") && b.get(8..12) == Some(b"WEBP") {
        "webp"
    } else {
        return Ok(None);
    };
    Ok(Some(format!(
        "data:image/{kind};base64,{}",
        STANDARD.encode(b)
    )))
}
fn add_shortcut(out: &mut Vec<String>, s: &str) -> Result<(), String> {
    let text = s.split_whitespace().collect::<Vec<_>>().join(" ");
    if text.is_empty() || out.contains(&text) {
        return Ok(());
    }
    if text.len() > 1024 || out.len() >= 12 {
        return Err("快捷指令超过 12 项或单项超过 1024 字节".into());
    }
    out.push(text);
    Ok(())
}
fn prompts(dir: &Path, m: &Value, meta: &Value, files: &mut Files) -> Result<Vec<String>, String> {
    let mut out = vec![];
    for v in [m, meta] {
        for k in [
            "quickPrompts",
            "quickCommands",
            "shortcuts",
            "exampleQuestions",
            "suggestedPrompts",
            "defaultInitPrompt",
            "commands",
        ] {
            let list = match &v[k] {
                Value::Array(a) => a.iter().collect::<Vec<_>>(),
                Value::Null => continue,
                x => vec![x],
            };
            for x in list {
                if let Some(s) =
                    local(x).or_else(|| value(x, &["prompt", "text", "content", "instruction"]))
                {
                    if k == "commands" {
                        if !s.ends_with(".md") {
                            continue;
                        }
                        let p = s.trim_start_matches("./");
                        let (_, text) = md(&take(dir, files, p, DOC)?)?;
                        add_shortcut(&mut out, &text)?;
                    } else {
                        add_shortcut(&mut out, s)?;
                    }
                }
            }
        }
    }
    let mut commands = BTreeSet::new();
    subfiles(dir, "commands", 2, &mut commands)?;
    for p in commands.into_iter().filter(|s| s.ends_with(".md")) {
        let (_, text) = md(&take(dir, files, &p, DOC)?)?;
        add_shortcut(&mut out, &text)?;
    }
    Ok(out)
}
fn collect_skills(
    dir: &Path,
    m: &Value,
    meta: &Value,
    id: &str,
    files: &mut Files,
) -> Result<(Vec<Skill>, Vec<Script>), String> {
    let mut paths_set = BTreeSet::new();
    let mut scripts = BTreeSet::new();
    subfiles(dir, "scripts", 6, &mut scripts)?;
    for p in paths(&m["scripts"]) {
        safe_path(&p)?;
        if dir.join(&p).is_dir() {
            subfiles(dir, &p, 6, &mut scripts)?;
        } else {
            scripts.insert(p);
        }
    }
    for path in paths(&m["skills"])
        .into_iter()
        .chain(paths(&meta["skills"]))
    {
        safe_path(&path)?;
        let path = if !path.contains('/') && path != "skills" && path != "SKILL.md" {
            format!("skills/{path}")
        } else {
            path
        };
        if path == "skills" {
            continue;
        }
        let file = if path.ends_with(".md") {
            path
        } else {
            format!("{path}/SKILL.md")
        };
        paths_set.insert(file);
    }
    if dir.join("skills").is_dir() {
        check(&dir.join("skills"))?;
        for item in fs::read_dir(dir.join("skills"))
            .map_err(|_| "技能目录不可读")?
            .take(101)
            .flatten()
        {
            let f = item.path();
            if check(&f)?.is_dir() && f.join("SKILL.md").is_file() {
                paths_set.insert(format!("skills/{}/SKILL.md", label(&f)));
            }
        }
    }
    if paths_set.len() > 100 {
        return Err("单个专家最多关联 100 个技能".into());
    }
    let mut converted = vec![];
    for p in paths_set {
        let (info, body) = md(&take(dir, files, &p, DOC)?)?;
        let name = value(&info, &["displayName", "name"]).unwrap_or(role_of(&p));
        let desc = value(&info, &["description"]).unwrap_or(name);
        let skill = Skill {
            id: format!("local-{}", &hash(format!("{id}/{p}").as_bytes())[..24]),
            name: name.into(),
            description: desc.into(),
            trigger: desc.into(),
            version: version(value(&info, &["version"]).unwrap_or("1.0.0")),
            instructions: body,
            category: "本地专家".into(),
            original_name: String::new(),
            license: String::new(),
            scripts: vec![],
            resources: vec![],
            builtin: false,
        };
        skill.validate()?;
        converted.push(skill);
        if let Some((d, _)) = p.rsplit_once('/') {
            subfiles(dir, &format!("{d}/scripts"), 6, &mut scripts)?;
        }
    }
    let mut found = vec![];
    for p in scripts {
        let ext = p.rsplit('.').next().unwrap_or_default();
        if ![
            "rhai", "py", "ps1", "sh", "js", "mjs", "cjs", "bat", "cmd", "rb", "ts", "lua",
        ]
        .contains(&ext.to_ascii_lowercase().as_str())
        {
            continue;
        }
        let bytes = take(dir, files, &p, 512 * 1024)?;
        utf8(&bytes)?;
        let digest = hash(&bytes);
        found.push(Script {
            supported: p.ends_with(".rhai") && bytes.len() <= DOC,
            path: p,
            sha256: digest,
        });
    }
    Ok((converted, found))
}
fn version(s: &str) -> String {
    let s = s.trim_start_matches('v');
    semver::Version::parse(s)
        .map(|v| v.to_string())
        .unwrap_or_else(|_| "0.0.0-local".into())
}
/// Read a package-bundled LICENSE so the import is marked by the real license
/// rather than a guess. Anything without an explicit permissive license stays
/// personal-only and is never exported into a public pack.
fn license_notice(dir: &Path) -> String {
    for name in ["LICENSE", "LICENSE.md", "LICENSE.txt", "License", "license"] {
        if !dir.join(name).is_file() {
            continue;
        }
        if let Ok(bytes) = read(dir, name, DOC) {
            let text = String::from_utf8_lossy(&bytes);
            let short = text.trim().chars().take(2000).map(|c| if c.is_control() && c != '\n' && c != '\r' && c != '\t' { ' ' } else { c }).collect::<String>();
            if !short.trim().is_empty() {
                return format!("随包 LICENSE：\n{}", short.trim());
            }
        }
    }
    "仅限本机个人使用，权利归原作者所有；未随包声明开源许可，不进入公开专家包。".into()
}
pub fn preview(dir: &Path, persona: &str, s: &EcosystemSnapshot) -> Result<Preview, String> {
    clean_root(dir)?;
    let (manifest, m) = read_manifest(dir)?;
    let mut files = Files::new();
    if let Some(path) = manifest.as_ref() {
        let raw = take(dir, &mut files, path, DOC)?;
        if serde_json::from_str::<Value>(utf8(&raw)?).ok().as_ref() != Some(&m) {
            return Err("清单已变化，请重试".into());
        }
    }
    if !persona_paths(dir, &m)?.contains(persona) {
        return Err("未找到此包声明的专家".into());
    }
    let (meta, prompt) = if persona == "@inline" {
        (
            Value::Null,
            value(&m, &["systemPrompt", "system_prompt", "persona", "prompt"])
                .ok_or("未提供人设")?
                .to_string(),
        )
    } else {
        md(&take(dir, &mut files, persona, DOC)?)?
    };
    if prompt.contains("<yanban-skills>") || prompt.contains("</yanban-skills>") {
        return Err("人设包含保留标识".into());
    }
    let entry = entry(dir, &m, persona, &meta, "", s);
    let id = identity(&entry.plugin, &entry.role);
    let avatar = image(dir, &m, &meta, &mut files)?;
    let shortcuts = prompts(dir, &m, &meta, &mut files)?;
    let (skills, scripts) = collect_skills(dir, &m, &meta, &id, &mut files)?;
    let manifest = serde_json::json!({"file":manifest,"name":entry.plugin,"version":entry.version,"agent":persona,"description":entry.description,"skills":skills.iter().map(|s|&s.name).collect::<Vec<_>>(),"scripts":scripts.iter().map(|s|&s.path).collect::<Vec<_>>()});
    let fingerprint: Vec<_> = files.iter().map(|(p, v)| (p, hash(v))).collect();
    let sha256 = hash(&serde_json::to_vec(&(&id, &fingerprint)).map_err(|_| "指纹计算失败")?);
    let expert = Expert {
        id: id.clone(),
        name: entry.name,
        description: entry.description,
        system_prompt: prompt,
        default_skills: vec![],
        default_connectors: vec![],
        example_questions: shortcuts,
        tags: vec!["本地导入".into()],
        version: version(&entry.version),
        builtin: false,
        emoji: "".into(),
        color: "blue".into(),
        department: "custom".into(),
        source: Some(crate::experts::ExpertSource {
            package: "local-plugin".into(),
            url: "local-only".into(),
            revision: sha256.clone(),
            path: format!("{}/{}", entry.plugin, persona),
            license_notice: license_notice(dir),
        }),
    };
    expert.validate()?;
    if skills
        .iter()
        .map(|s| s.instructions.len() + s.trigger.len() + s.description.len() + s.name.len() + 100)
        .sum::<usize>()
        > 255 * 1024
    {
        return Err("技能正文合计超过上下文限额".into());
    }
    let previous = prior(s, &id);
    let status = match &previous {
        None => "new",
        Some(old) if old.sha256 == sha256 => "current",
        Some(old) if old.version == entry.version => "changed",
        Some(old)
            if semver::Version::parse(&expert.version).ok()
                < semver::Version::parse(&version(&old.version)).ok() =>
        {
            "older"
        }
        Some(_) => "update",
    }
    .into();
    let registration = Registration {
        plugin: entry.plugin,
        role: entry.role,
        version: entry.version,
        sha256,
        avatar,
        directory: entry.directory,
        skill_ids: skills.iter().map(|x| x.id.clone()).collect(),
        scripts,
        installed_ms: 0,
        updated_ms: 0,
    };
    Ok(Preview {
        expert,
        registration,
        skills,
        manifest,
        previous,
        status,
    })
}

pub fn import(
    store: &mut EcosystemStore,
    p: Preview,
    expected: &str,
    replacing: Option<&str>,
    now: u64,
) -> Result<Expert, String> {
    // Check both ends of the preview while holding the ecosystem write lock.
    let id = &p.expert.id;
    let old = store.snapshot.local_experts.get(id).cloned();
    if expected != p.registration.sha256 || old.as_ref().map(|r| r.sha256.as_str()) != replacing {
        return Err("源文件或已安装版本发生变化，请重新预览".into());
    }
    if old.as_ref().is_some_and(|r| r.sha256 == expected) {
        return Ok(p.expert);
    }
    if let Some(prev) = &old {
        if semver::Version::parse(&p.expert.version).ok()
            < semver::Version::parse(&version(&prev.version)).ok()
        {
            return Err("检测到旧版本，已保留本机版本".into());
        }
    }
    let mut next = store.clone();
    let mut reg = p.registration;
    reg.installed_ms = old.as_ref().map(|r| r.installed_ms).unwrap_or(now);
    reg.updated_ms = now;
    next.snapshot.local_experts.remove(id);
    if let Some(prev) = &old {
        for skill in &prev.skill_ids {
            if !reg.skill_ids.contains(skill) {
                next.uninstall_skill(skill)?;
            }
        }
    }
    next.save_expert(p.expert.clone(), old.is_some())?;
    for skill in p.skills {
        let digest = hash(skill.markdown().as_bytes());
        let replace = old
            .as_ref()
            .is_some_and(|r| r.skill_ids.contains(&skill.id));
        let item = InstalledSkill {
            skill,
            source: SkillSource {
                kind: "local-expert".into(),
                location: String::new(),
                revision: expected.to_string(),
                subdirectory: id.clone(),
                local_repo: String::new(),
            },
            content_sha256: digest,
            files: vec![],
            installed_at_ms: reg.installed_ms,
            updated_at_ms: now,
        };
        next.install_skill(item, replace)?;
    }
    next.snapshot.local_experts.insert(id.clone(), reg);
    validate_registry(&next.snapshot)?;
    *store = next;
    Ok(p.expert)
}
pub(crate) fn validate_registry(s: &EcosystemSnapshot) -> Result<(), String> {
    let mut seen = BTreeSet::new();
    for (id, r) in &s.local_experts {
        if &identity(&r.plugin, &r.role) != id
            || !s.custom_experts.iter().any(|e| {
                &e.id == id
                    && e.source
                        .as_ref()
                        .is_some_and(|v| v.package == "local-plugin" && v.revision == r.sha256)
            })
        {
            return Err("本地专家记录不匹配".into());
        }
        if r.avatar.as_ref().is_some_and(|v| {
            !["png", "jpeg", "webp"]
                .iter()
                .any(|t| v.starts_with(&format!("data:image/{t};base64,")))
        }) {
            return Err("本地头像格式无效".into());
        }
        for skill in &r.skill_ids {
            if !seen.insert(skill)
                || !s.installed_skills.iter().any(|i| {
                    &i.skill.id == skill
                        && i.source.kind == "local-expert"
                        && i.source.subdirectory == *id
                        && i.source.revision == r.sha256
                        && i.skill.scripts.is_empty()
                })
            {
                return Err("关联技能缺失或来源冲突".into());
            }
        }
    }
    Ok(())
}
pub(crate) fn exclude_private(s: &mut EcosystemSnapshot) {
    let local = std::mem::take(&mut s.local_experts);
    let ids: BTreeSet<_> = local
        .values()
        .flat_map(|r| r.skill_ids.iter().cloned())
        .collect();
    s.custom_experts.retain(|e| !local.contains_key(&e.id));
    s.expert_last_used_at_ms
        .retain(|id, _| !local.contains_key(id));
    s.expert_models.retain(|id, _| !local.contains_key(id));
    s.custom_teams.retain(|t| {
        !t.members
            .iter()
            .chain([&t.leader])
            .any(|m| local.contains_key(&m.expert_id))
    });
    s.installed_skills.retain(|i| !ids.contains(&i.skill.id));
    s.schedules.retain(|j| {
        !local.contains_key(&j.selection.expert_id)
            && !j.selection.skill_ids.iter().any(|k| ids.contains(k))
    });
    if local.contains_key(&s.selection.expert_id) {
        s.selection = Default::default()
    }
    s.selection.skill_ids.retain(|k| !ids.contains(k));
    for k in ids {
        s.skill_policy.remove(&k)
    }
    for id in local.keys() {
        let key = format!("expert:{id}");
        s.skill_policy.disabled_agents.remove(&key);
        s.skill_policy.selected_agents.remove(&key);
    }
}
// Only a user-requested script can be considered, never a hook or an agent response.
// The source file is referenced in place. No executable is copied on import.
fn script_text(s: &EcosystemSnapshot, id: &str, path: &str) -> Result<(String, String), String> {
    let r = s.local_experts.get(id).ok_or("本地专家不存在")?;
    let script = r
        .scripts
        .iter()
        .find(|a| a.path == path && a.supported)
        .ok_or("只支持受限 Rhai 脚本")?;
    if !path.ends_with(".rhai") {
        return Err("没有此脚本语言的受限沙箱".into());
    }
    let dir = Path::new(&r.directory);
    clean_root(dir)?;
    let b = read(dir, path, DOC)?;
    if hash(&b) != script.sha256 {
        return Err("脚本已变化，请重新预览专家".into());
    }
    Ok((utf8(&b)?.into(), format!("{}:{}", r.sha256, script.sha256)))
}
#[derive(Serialize)]
pub struct Review {
    pub confirmation: String,
    pub preview: String,
    pub sha256: String,
}
struct Grant {
    id: String,
    path: String,
    binding: String,
    created: std::time::Instant,
}
#[derive(Default)]
pub struct ScriptReviews(std::sync::Mutex<BTreeMap<String, Grant>>);
impl ScriptReviews {
    pub fn request(
        &self,
        s: &EcosystemSnapshot,
        id: String,
        path: String,
    ) -> Result<Review, String> {
        let (preview, binding) = script_text(s, &id, &path)?;
        let confirmation = crate::crypto::random_hex(16)?;
        let mut pending = self.0.lock().map_err(|_| "确认状态不可用")?;
        pending.retain(|_, g| g.created.elapsed().as_secs() < 60);
        if pending.len() >= 16 {
            return Err("待确认脚本过多".into());
        }
        pending.insert(
            confirmation.clone(),
            Grant {
                id,
                path,
                binding,
                created: std::time::Instant::now(),
            },
        );
        Ok(Review {
            confirmation,
            sha256: hash(preview.as_bytes()),
            preview,
        })
    }
    pub fn confirm(
        &self,
        s: &EcosystemSnapshot,
        confirmation: &str,
        allow: bool,
    ) -> Result<String, String> {
        let g = self
            .0
            .lock()
            .map_err(|_| "确认状态不可用")?
            .remove(confirmation)
            .ok_or("请先查看脚本并确认")?;
        if !allow || g.created.elapsed().as_secs() >= 60 {
            return Err("已取消或确认已过期".into());
        }
        let (text, binding) = script_text(s, &g.id, &g.path)?;
        if binding != g.binding {
            return Err("专家或脚本已变更，请重新确认".into());
        }
        crate::skill_store::SkillLibrary::eval_sandboxed(&text)
    }
}
#[cfg(test)]
mod tests;
