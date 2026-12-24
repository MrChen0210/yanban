//! Real local CLI agent detection and provider instance persistence.
//!
//! A provider instance is stored in SQLite (`providers` table). CLI probing is
//! isolated here so the settings page and the model registry share one real
//! source of truth for version, sign-in state, failure class and model catalog.
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::process::Command;

pub const PROVIDER_CACHE_TTL_MS: u64 = 60_000;
const OUTPUT_LIMIT: u64 = 4 * 1024 * 1024;

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as u64
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ProviderDefinition {
    pub kind: String,
    pub name: String,
    pub binary: String,
    pub extra_binaries: Vec<String>,
    pub channel_id: Option<String>,
    pub icon: String,
    pub accent_color: String,
    pub folded: bool,
    pub early_access: bool,
    pub cli: bool,
}

fn definition(
    kind: &str,
    name: &str,
    binary: &str,
    extra_binaries: &[&str],
    channel_id: Option<&str>,
    icon: &str,
    accent_color: &str,
    cli: bool,
) -> ProviderDefinition {
    ProviderDefinition {
        kind: kind.into(),
        name: name.into(),
        binary: binary.into(),
        extra_binaries: extra_binaries.iter().map(|value| (*value).into()).collect(),
        channel_id: channel_id.map(str::to_string),
        icon: icon.into(),
        accent_color: accent_color.into(),
        folded: false,
        early_access: false,
        cli,
    }
}

pub fn provider_definitions() -> Vec<ProviderDefinition> {
    let mut list = vec![
        definition("codex", "Codex", "codex", &[], Some("codex-cli"), "codex", "#111827", true),
        definition("claude", "Claude", "claude", &["claude-code"], Some("claude-code"), "claude", "#D97757", true),
        definition("grok", "Grok Build", "grok", &[], None, "grok", "#000000", true),
        definition("fx", "fx", "fx", &[], None, "fx", "#0E7C6B", true),
        definition("opencode", "OpenCode", "opencode", &[], None, "opencode", "#2E6BE6", true),
        definition("antigravity", "Antigravity", "antigravity", &["agy"], Some("antigravity-agy"), "antigravity", "#4285F4", true),
        definition("kiro", "Kiro", "kiro", &[], None, "kiro", "#7C3AED", true),
        definition("muse", "Muse Code", "muse", &[], None, "muse", "#5B8DD9", true),
        definition("pi", "Pi", "pi", &[], None, "pi", "#7C3AED", true),
        definition("magpie", "Magpie", "magpie", &[], Some("magpie"), "magpie", "#16283F", false),
    ];
    if let Some(item) = list.iter_mut().find(|item| item.kind == "fx") {
        item.folded = true;
    }
    if let Some(item) = list.iter_mut().find(|item| item.kind == "kiro") {
        item.folded = true;
        item.early_access = true;
    }
    list
}

pub fn cli_definitions() -> Vec<ProviderDefinition> {
    let mut list = provider_definitions();
    list.retain(|item| item.cli);
    list.push(definition("workbuddy", "WorkBuddy", "workbuddy", &[], Some("workbuddy"), "workbuddy", "#2E6BE6", false));
    list
}

pub fn provider_definition(kind: &str) -> Option<ProviderDefinition> {
    provider_definitions().into_iter().find(|item| item.kind == kind)
}

pub fn channel_provider_kind(channel_id: &str) -> Option<&'static str> {
    match channel_id {
        "codex-cli" => Some("codex"),
        "claude-code" => Some("claude"),
        "antigravity-agy" => Some("antigravity"),
        "workbuddy" => Some("workbuddy"),
        id if id == "magpie" || id.starts_with("magpie:") => Some("magpie"),
        _ => None,
    }
}

pub fn default_enabled(kind: &str) -> bool {
    matches!(kind, "codex" | "claude" | "opencode" | "muse" | "pi")
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct ProviderEnvEntry {
    pub key: String,
    pub value: String,
    #[serde(default)]
    pub secret: bool,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct ProviderInstance {
    pub kind: String,
    pub label: String,
    pub instance_id: String,
    pub accent_color: String,
    pub env: Vec<ProviderEnvEntry>,
    pub enabled: bool,
    pub executable: String,
}

impl ProviderInstance {
    pub fn new(kind: &str, label: &str, instance_id: &str) -> Self {
        let definition = provider_definition(kind);
        Self {
            kind: kind.into(),
            label: label.into(),
            instance_id: instance_id.into(),
            accent_color: definition.map(|item| item.accent_color).unwrap_or_else(|| "#1F1F1F".into()),
            env: Vec::new(),
            enabled: default_enabled(kind),
            executable: String::new(),
        }
    }
}

pub struct ProviderStore {
    connection: Mutex<rusqlite::Connection>,
}

impl ProviderStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).map_err(|_| "无法创建数据库目录")?;
        }
        let connection = rusqlite::Connection::open(&path).map_err(|_| "无法打开 providers 数据库")?;
        connection
            .execute_batch(
                "PRAGMA journal_mode=WAL;
                 PRAGMA busy_timeout=5000;
                 CREATE TABLE IF NOT EXISTS providers(
                   kind TEXT NOT NULL,
                   label TEXT NOT NULL,
                   instance_id TEXT NOT NULL PRIMARY KEY,
                   accent_color TEXT NOT NULL DEFAULT '',
                   env TEXT NOT NULL DEFAULT '[]',
                   enabled INTEGER NOT NULL DEFAULT 0,
                   executable TEXT NOT NULL DEFAULT '',
                   updated_at_ms INTEGER NOT NULL DEFAULT 0
                 );
                 CREATE TABLE IF NOT EXISTS probe_cache(
                   instance_id TEXT NOT NULL PRIMARY KEY,
                   probe TEXT NOT NULL,
                   at_ms INTEGER NOT NULL DEFAULT 0
                 );",
            )
            .map_err(|_| "无法初始化 providers 表")?;
        Ok(Self { connection: Mutex::new(connection) })
    }

    pub fn list(&self) -> Result<Vec<ProviderInstance>, String> {
        let connection = self.connection.lock().map_err(|_| "providers 数据库锁不可用")?;
        let mut statement = connection
            .prepare("SELECT kind,label,instance_id,accent_color,env,enabled,executable FROM providers ORDER BY rowid")
            .map_err(|_| "无法读取 providers 表")?;
        let rows = statement
            .query_map([], |row| {
                let env_text: String = row.get(4)?;
                let env = serde_json::from_str::<Vec<ProviderEnvEntry>>(&env_text).unwrap_or_default();
                Ok(ProviderInstance {
                    kind: row.get(0)?,
                    label: row.get(1)?,
                    instance_id: row.get(2)?,
                    accent_color: row.get(3)?,
                    env,
                    enabled: row.get::<_, i64>(5)? != 0,
                    executable: row.get(6)?,
                })
            })
            .map_err(|_| "无法读取 providers 表")?;
        let mut result = Vec::new();
        for row in rows {
            result.push(row.map_err(|_| "providers 行损坏")?);
        }
        Ok(result)
    }

    pub fn get(&self, instance_id: &str) -> Result<Option<ProviderInstance>, String> {
        Ok(self.list()?.into_iter().find(|item| item.instance_id == instance_id))
    }

    pub fn upsert(&self, instance: &ProviderInstance) -> Result<(), String> {
        validate_instance(instance)?;
        let env = serde_json::to_string(&instance.env).map_err(|_| "环境变量序列化失败")?;
        let connection = self.connection.lock().map_err(|_| "providers 数据库锁不可用")?;
        connection
            .execute(
                "INSERT INTO providers(kind,label,instance_id,accent_color,env,enabled,executable,updated_at_ms)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8)
                 ON CONFLICT(instance_id) DO UPDATE SET
                   kind=excluded.kind,label=excluded.label,accent_color=excluded.accent_color,
                   env=excluded.env,enabled=excluded.enabled,executable=excluded.executable,
                   updated_at_ms=excluded.updated_at_ms",
                rusqlite::params![
                    instance.kind,
                    instance.label,
                    instance.instance_id,
                    instance.accent_color,
                    env,
                    if instance.enabled { 1i64 } else { 0i64 },
                    instance.executable,
                    now_ms() as i64
                ],
            )
            .map_err(|_| "无法保存提供方实例")?;
        Ok(())
    }

    pub fn remove(&self, instance_id: &str) -> Result<bool, String> {
        let connection = self.connection.lock().map_err(|_| "providers 数据库锁不可用")?;
        Ok(connection
            .execute("DELETE FROM providers WHERE instance_id=?1", [instance_id])
            .map(|rows| rows > 0)
            .map_err(|_| "无法删除提供方实例")?)
    }

    pub fn probe_cache_get(&self, instance_id: &str) -> Option<CliProbe> {
        let connection = self.connection.lock().ok()?;
        let text: String = connection
            .query_row("SELECT probe FROM probe_cache WHERE instance_id=?1", [instance_id], |row| row.get(0))
            .ok()?;
        serde_json::from_str(&text).ok()
    }

    pub fn probe_cache_put(&self, instance_id: &str, probe: &CliProbe) {
        if let Ok(text) = serde_json::to_string(probe) {
            if let Ok(connection) = self.connection.lock() {
                let _ = connection.execute(
                    "INSERT INTO probe_cache(instance_id,probe,at_ms) VALUES(?1,?2,?3)
                     ON CONFLICT(instance_id) DO UPDATE SET probe=excluded.probe,at_ms=excluded.at_ms",
                    rusqlite::params![instance_id, text, now_ms() as i64],
                );
            }
        }
    }

    pub fn ensure_defaults(&self, magpie_configured: bool, magpie_label: &str) -> Result<(), String> {
        for definition in provider_definitions() {
            if definition.kind == "magpie" && !magpie_configured {
                continue;
            }
            if self.get(&definition.kind)?.is_some() {
                continue;
            }
            let mut instance = ProviderInstance::new(&definition.kind, &definition.name, &definition.kind);
            if definition.kind == "magpie" {
                instance.label = if magpie_label.is_empty() { "Magpie".into() } else { magpie_label.into() };
                instance.enabled = true;
            }
            self.upsert(&instance)?;
        }
        Ok(())
    }

    pub fn env_for_kind(&self, kind: &str) -> Vec<ProviderEnvEntry> {
        self.list()
            .unwrap_or_default()
            .into_iter()
            .filter(|item| item.kind == kind)
            .flat_map(|item| item.env)
            .collect()
    }
}

fn validate_instance(instance: &ProviderInstance) -> Result<(), String> {
    if instance.kind.trim().is_empty() || instance.kind.len() > 40 {
        return Err("提供方类型无效".into());
    }
    if instance.instance_id.trim().is_empty() || instance.instance_id.len() > 64
        || !instance.instance_id.chars().all(|ch| ch.is_ascii_alphanumeric() || ch == '-' || ch == '_')
        || instance.instance_id.starts_with(|ch: char| ch.is_ascii_digit())
    {
        return Err("实例 ID 仅允许字母、数字、- 和 _，且不能以数字开头".into());
    }
    if instance.label.trim().is_empty() || instance.label.len() > 80 || instance.label.chars().any(char::is_control) {
        return Err("显示名称无效".into());
    }
    if instance.accent_color.len() > 30 || instance.accent_color.chars().any(char::is_control) {
        return Err("强调色无效".into());
    }
    if instance.executable.len() > 2048 || instance.executable.chars().any(char::is_control) {
        return Err("可执行文件路径无效".into());
    }
    if instance.env.len() > 64 {
        return Err("环境变量数量超过上限".into());
    }
    let mut keys = BTreeSet::new();
    for entry in &instance.env {
        let key = entry.key.trim();
        if key.is_empty() || key.len() > 128 || !key.chars().all(|ch| ch.is_ascii_alphanumeric() || ch == '_')
            || key.starts_with(|ch: char| ch.is_ascii_digit())
        {
            return Err("环境变量名无效".into());
        }
        if !keys.insert(key.to_string()) {
            return Err("环境变量名重复".into());
        }
        if entry.value.len() > 16 * 1024 {
            return Err("环境变量值超过上限".into());
        }
    }
    Ok(())
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum ProbeFailure {
    NotInstalled,
    NotLoggedIn,
    Timeout { operation: String },
    CommandFailed { code: Option<i32>, stderr_summary: String },
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ProviderModel {
    pub provider: String,
    pub id: String,
    pub name: String,
    pub thinking_levels: Vec<String>,
    pub thinking_descriptions: Vec<String>,
    pub default_thinking_level: Option<String>,
    pub brand_icon: String,
    pub supports_fast: bool,
    pub channel_id: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct CliProbe {
    pub kind: String,
    pub name: String,
    pub installed: bool,
    pub executable: Option<String>,
    pub executable_kind: String,
    pub path_source: String,
    pub version: Option<String>,
    pub login: String,
    pub status: String,
    pub detail: String,
    pub models_source: String,
    pub models: Vec<ProviderModel>,
    pub failure: Option<ProbeFailure>,
    pub checked_at_ms: u64,
}

impl CliProbe {
    fn base(kind: &str, name: &str) -> Self {
        Self {
            kind: kind.into(),
            name: name.into(),
            installed: false,
            executable: None,
            executable_kind: String::new(),
            path_source: String::new(),
            version: None,
            login: "unknown".into(),
            status: "not_found".into(),
            detail: String::new(),
            models_source: String::new(),
            models: Vec::new(),
            failure: None,
            checked_at_ms: now_ms(),
        }
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct ProviderView {
    pub kind: String,
    pub name: String,
    pub label: String,
    pub instance_id: String,
    pub accent_color: String,
    pub icon: String,
    pub folded: bool,
    pub early_access: bool,
    pub enabled: bool,
    pub persisted: bool,
    pub executable: Option<String>,
    pub executable_kind: String,
    pub path_source: String,
    pub version: Option<String>,
    pub status: String,
    pub status_label: String,
    pub detail: String,
    pub login: String,
    pub models_source: String,
    pub models: Vec<ProviderModel>,
    pub env: Vec<ProviderEnvEntry>,
    pub failure: Option<ProbeFailure>,
    pub checked_at_ms: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct ProviderSnapshot {
    pub schema_version: u32,
    pub checked_at_ms: u64,
    pub ttl_ms: u64,
    pub providers: Vec<ProviderView>,
}

pub fn status_label(status: &str, enabled: bool) -> &'static str {
    if !enabled {
        return "Disabled";
    }
    match status {
        "available" => "Available",
        "not_found" => "Not found",
        "not_logged_in" => "Not logged in",
        "timeout" => "Timed out",
        "command_failed" => "Needs attention",
        "installed_unchecked" => "Installed · Sign-in not checked",
        "unsupported" | "unavailable" => "Unavailable",
        "checking" => "Checking provider status",
        _ => "Needs attention",
    }
}

pub fn sanitize_summary(text: &str) -> String {
    let first = text
        .lines()
        .map(str::trim)
        .find(|line| !line.is_empty())
        .unwrap_or("");
    let mut cleaned = String::new();
    let mut token = String::new();
    let flush = |token: &mut String, cleaned: &mut String| {
        if token.len() >= 20 && token.chars().all(|ch| ch.is_ascii_alphanumeric() || ch == '-' || ch == '_') {
            cleaned.push_str("<masked>");
        } else {
            cleaned.push_str(token);
        }
        token.clear();
    };
    for ch in first.chars().take(300) {
        if ch.is_whitespace() || ch == '$' || ch == '=' {
            flush(&mut token, &mut cleaned);
            cleaned.push(ch);
        } else if !ch.is_control() {
            token.push(ch);
        }
    }
    flush(&mut token, &mut cleaned);
    cleaned.chars().take(180).collect()
}

#[derive(Clone, Debug)]
struct ProcessOutput {
    code: Option<i32>,
    stdout: String,
    stderr: String,
}

#[derive(Clone, Debug)]
#[allow(dead_code)]
enum RunFailure {
    Spawn,
    Timeout(String),
    Exit(ProcessOutput),
}

fn shell_command(path: &str, args: &[String]) -> Command {
    let extension = Path::new(path)
        .extension()
        .and_then(|value| value.to_str())
        .unwrap_or("")
        .to_ascii_lowercase();
    if cfg!(windows) && (extension == "cmd" || extension == "bat") {
        let mut line = format!("\"{}\"", path);
        for arg in args {
            line.push(' ');
            line.push_str(&quote_cmd_arg(arg));
        }
        let mut command = Command::new("cmd.exe");
        command.args(["/D", "/S", "/C", &line]);
        hide_console(&mut command);
        return command;
    }
    if cfg!(windows) && extension == "ps1" {
        let mut command = Command::new("powershell.exe");
        command.args(["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path]);
        command.args(args);
        hide_console(&mut command);
        return command;
    }
    let mut command = Command::new(path);
    command.args(args);
    hide_console(&mut command);
    command
}

#[cfg(windows)]
fn hide_console(command: &mut Command) {
    command.creation_flags(0x08000000); // CREATE_NO_WINDOW
}
#[cfg(not(windows))]
fn hide_console(_command: &mut Command) {}

fn quote_cmd_arg(value: &str) -> String {
    if value.is_empty() {
        return "\"\"".into();
    }
    if value.chars().all(|ch| ch.is_ascii_alphanumeric() || matches!(ch, '-' | '_' | '.' | '/' | ':' | '\\' | '=')) {
        value.into()
    } else {
        format!("\"{}\"", value.replace('"', ""))
    }
}

fn apply_env(command: &mut Command, env: &BTreeMap<String, String>) {
    for (key, value) in env {
        command.env(key, value);
    }
}

async fn run_command(
    path: &str,
    args: &[String],
    stdin: Option<&[u8]>,
    limit: Duration,
    env: &BTreeMap<String, String>,
) -> Result<ProcessOutput, RunFailure> {
    let mut command = shell_command(path, args);
    command
        .current_dir(std::env::temp_dir())
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);
    apply_env(&mut command, env);
    #[cfg(windows)]
    {
        command.creation_flags(0x08000000);
    }
    let mut child = command.spawn().map_err(|_| RunFailure::Spawn)?;
    let tree = ProcessTree(child.id());
    let result = tokio::time::timeout(limit, async {
        let mut input = child.stdin.take().ok_or_else(|| RunFailure::Spawn)?;
        if let Some(bytes) = stdin {
            input.write_all(bytes).await.map_err(|_| RunFailure::Spawn)?;
        }
        drop(input);
        let mut stdout = Vec::new();
        let mut stderr = Vec::new();
        if let Some(pipe) = child.stdout.take() {
            pipe.take(OUTPUT_LIMIT + 1)
                .read_to_end(&mut stdout)
                .await
                .map_err(|_| RunFailure::Spawn)?;
        }
        if let Some(pipe) = child.stderr.take() {
            pipe.take(OUTPUT_LIMIT + 1)
                .read_to_end(&mut stderr)
                .await
                .map_err(|_| RunFailure::Spawn)?;
        }
        let status = child.wait().await.map_err(|_| RunFailure::Spawn)?;
        if stdout.len() as u64 > OUTPUT_LIMIT || stderr.len() as u64 > OUTPUT_LIMIT {
            return Err(RunFailure::Timeout("输出超过上限".into()));
        }
        Ok(ProcessOutput {
            code: status.code(),
            stdout: String::from_utf8_lossy(&stdout).to_string(),
            stderr: String::from_utf8_lossy(&stderr).to_string(),
        })
    })
    .await;
    let result = match result {
        Ok(Ok(output)) => {
            if output.code.unwrap_or(1) == 0 {
                Ok(output)
            } else {
                Err(RunFailure::Exit(output))
            }
        }
        Ok(Err(error)) => Err(error),
        Err(_) => Err(RunFailure::Timeout("命令执行超时".into())),
    };
    drop(tree);
    result
}

struct ProcessTree(Option<u32>);

impl Drop for ProcessTree {
    fn drop(&mut self) {
        #[cfg(windows)]
        if let Some(id) = self.0 {
            use std::os::windows::process::CommandExt;
            let _ = std::process::Command::new("taskkill.exe")
                .args(["/PID", &id.to_string(), "/T", "/F"])
                .creation_flags(0x08000000)
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status();
        }
    }
}

fn executable_kind(path: &Path) -> String {
    match path.extension().and_then(|value| value.to_str()).unwrap_or("").to_ascii_lowercase().as_str() {
        "exe" => "exe",
        "cmd" | "bat" => "cmd-shim",
        "ps1" => "ps1-shim",
        _ => "file",
    }
    .into()
}

fn known_install_dirs() -> Vec<PathBuf> {
    let mut dirs = Vec::new();
    let mut push = |path: PathBuf| {
        if path.is_dir() && !dirs.contains(&path) {
            dirs.push(path);
        }
    };
    if let Some(appdata) = std::env::var_os("APPDATA") {
        push(PathBuf::from(&appdata).join("npm"));
    }
    if let Some(local) = std::env::var_os("LOCALAPPDATA") {
        push(PathBuf::from(&local).join("npm"));
        push(PathBuf::from(&local).join("Programs"));
        push(PathBuf::from(&local).join("Programs").join("WorkBuddy"));
        push(PathBuf::from(&local).join("Programs").join("Claude"));
        push(PathBuf::from(&local).join("Programs").join("Antigravity"));
    }
    if let Some(home) = std::env::var_os("USERPROFILE") {
        let home = PathBuf::from(home);
        push(home.join(".local").join("bin"));
        push(home.join(".claude").join("local"));
        push(home.join(".codex").join("bin"));
        push(home.join(".opencode").join("bin"));
        push(home.join(".antigravity").join("bin"));
        push(home.join(".gemini").join("antigravity"));
        push(home.join(".kiro").join("bin"));
    }
    for root in std::env::split_paths(&std::env::var_os("PATH").unwrap_or_default()) {
        push(root);
    }
    for root in ["C:\\Program Files", "C:\\Program Files (x86)", "D:\\Program Files", "D:\\Program Files (x86)"] {
        push(PathBuf::from(root));
    }
    dirs
}

fn resolve_shim_native(dir: &Path, name: &str, definition: &ProviderDefinition) -> Option<PathBuf> {
    if definition.kind == "codex" {
        let native = dir.join("node_modules/@openai/codex/node_modules/@openai/codex-win32-x64/vendor/x86_64-pc-windows-msvc/bin/codex.exe");
        if native.is_file() {
            return Some(native);
        }
    }
    if definition.kind == "opencode" {
        let native = dir.join("node_modules/opencode-ai/bin/opencode.exe");
        if native.is_file() {
            return Some(native);
        }
    }
    let ps1 = dir.join(format!("{name}.ps1"));
    let text = std::fs::read_to_string(ps1).ok()?;
    for line in text.lines() {
        let Some(index) = line.find("node_modules") else { continue };
        let tail = &line[index..];
        let target = tail
            .split(|ch: char| ch == '"' || ch == '\'' || ch == ' ' || ch == ')')
            .next()
            .unwrap_or("");
        if target.to_ascii_lowercase().ends_with(".exe") {
            let path = dir.join(target.replace('/', "\\"));
            if path.is_file() {
                return Some(path);
            }
        }
    }
    None
}

fn find_provider_executable(definition: &ProviderDefinition, manual: &str) -> Option<(PathBuf, String)> {
    if !manual.trim().is_empty() {
        let path = PathBuf::from(manual.trim());
        if path.is_absolute() && path.is_file() {
            return Some((path, "手动指定".into()));
        }
        return None;
    }
    let names = std::iter::once(definition.binary.clone())
        .chain(definition.extra_binaries.iter().cloned())
        .collect::<Vec<_>>();
    let extensions: Vec<&str> = if cfg!(windows) { vec!["exe", "cmd", "bat", "ps1"] } else { vec![""] };
    for dir in known_install_dirs() {
        for name in &names {
            for extension in &extensions {
                let candidate = if extension.is_empty() { dir.join(name) } else { dir.join(format!("{name}.{extension}")) };
                if candidate.is_file() {
                    if *extension == "cmd" || *extension == "ps1" {
                        if let Some(native) = resolve_shim_native(&dir, name, definition) {
                            return Some((native, "PATH/已知安装目录自动发现（已解析垫片到真实可执行文件）".into()));
                        }
                    }
                    return Some((candidate, "PATH/已知安装目录自动发现".into()));
                }
            }
        }
        if definition.kind == "workbuddy" {
            let candidate = dir.join("WorkBuddy").join("WorkBuddy.exe");
            if candidate.is_file() {
                return Some((candidate, "已知桌面安装目录".into()));
            }
        }
    }
    if definition.kind == "workbuddy" {
        for root in ["D:\\Program Files", "C:\\Program Files"] {
            let candidate = PathBuf::from(root).join("WorkBuddy").join("WorkBuddy.exe");
            if candidate.is_file() {
                return Some((candidate, "已知桌面安装目录".into()));
            }
        }
    }
    None
}

pub fn parse_version(text: &str) -> Option<String> {
    for raw in text.split(|ch: char| ch.is_whitespace() || ch == ',' || ch == '(' || ch == ')' || ch == ';') {
        let token = raw.trim().trim_start_matches('v').trim_start_matches('V');
        if token.is_empty() || !token.chars().next().is_some_and(|ch| ch.is_ascii_digit()) || !token.contains('.') {
            continue;
        }
        if token.chars().all(|ch| ch.is_ascii_digit() || ch == '.' || ch == '-' || ch == '+') {
            return Some(token.to_string());
        }
    }
    None
}

fn command_failure(output: &ProcessOutput) -> ProbeFailure {
    ProbeFailure::CommandFailed {
        code: output.code,
        stderr_summary: sanitize_summary(if output.stderr.trim().is_empty() { &output.stdout } else { &output.stderr }),
    }
}

async fn run_version(path: &str, env: &BTreeMap<String, String>) -> Result<String, ProbeFailure> {
    let args = vec!["--version".to_string()];
    match run_command(path, &args, None, Duration::from_secs(2), env).await {
        Ok(output) => parse_version(&format!("{} {}", output.stdout, output.stderr))
            .ok_or_else(|| ProbeFailure::CommandFailed { code: output.code, stderr_summary: "未解析出版本号".into() }),
        Err(RunFailure::Spawn) => Err(ProbeFailure::CommandFailed { code: None, stderr_summary: "无法启动".into() }),
        Err(RunFailure::Timeout(_)) => Err(ProbeFailure::Timeout { operation: "--version".into() }),
        Err(RunFailure::Exit(output)) => Err(command_failure(&output)),
    }
}

async fn run_text(
    path: &str,
    args: &[&str],
    timeout: Duration,
    env: &BTreeMap<String, String>,
    operation: &str,
) -> Result<String, ProbeFailure> {
    let args = args.iter().map(|value| (*value).to_string()).collect::<Vec<_>>();
    match run_command(path, &args, None, timeout, env).await {
        Ok(output) => Ok(format!("{}\n{}", output.stdout, output.stderr)),
        Err(RunFailure::Spawn) => Err(ProbeFailure::CommandFailed { code: None, stderr_summary: "无法启动".into() }),
        Err(RunFailure::Timeout(_)) => Err(ProbeFailure::Timeout { operation: operation.into() }),
        Err(RunFailure::Exit(output)) => Err(command_failure(&output)),
    }
}

async fn run_text_allow_exit(
    path: &str,
    args: &[&str],
    timeout: Duration,
    env: &BTreeMap<String, String>,
    operation: &str,
) -> Result<String, ProbeFailure> {
    let args = args.iter().map(|value| (*value).to_string()).collect::<Vec<_>>();
    match run_command(path, &args, None, timeout, env).await {
        Ok(output) | Err(RunFailure::Exit(output)) => Ok(format!("{}\n{}", output.stdout, output.stderr)),
        Err(RunFailure::Spawn) => Err(ProbeFailure::CommandFailed { code: None, stderr_summary: "无法启动".into() }),
        Err(RunFailure::Timeout(_)) => Err(ProbeFailure::Timeout { operation: operation.into() }),
    }
}

fn model_from_parts(
    provider: &str,
    id: &str,
    name: &str,
    levels: Vec<(String, String)>,
    default: Option<String>,
    supports_fast: bool,
    channel_id: Option<String>,
) -> ProviderModel {
    let brand = crate::model_registry::brand_icon_for(provider, id, name, None);
    ProviderModel {
        provider: provider.into(),
        id: id.into(),
        name: if name.is_empty() { id.into() } else { name.into() },
        thinking_levels: levels.iter().map(|(value, _)| value.clone()).collect(),
        thinking_descriptions: levels.into_iter().map(|(_, description)| description).collect(),
        default_thinking_level: default,
        brand_icon: brand,
        supports_fast,
        channel_id,
    }
}

fn parse_json_model_list(value: &serde_json::Value, provider: &str, channel_id: Option<String>) -> Vec<ProviderModel> {
    let items = value
        .as_array()
        .cloned()
        .or_else(|| value["models"].as_array().cloned())
        .or_else(|| value["data"].as_array().cloned())
        .unwrap_or_default();
    let mut result = Vec::new();
    let mut seen = BTreeSet::new();
    for item in items.into_iter().take(512) {
        let id = item
            .as_str()
            .map(str::to_string)
            .or_else(|| item["id"].as_str().map(str::to_string))
            .or_else(|| item["slug"].as_str().map(str::to_string))
            .or_else(|| item["model"].as_str().map(str::to_string));
        let Some(id) = id else { continue };
        if id.is_empty() || id.len() > 256 || !seen.insert(id.clone()) {
            continue;
        }
        if item["visibility"].as_str() == Some("hide") {
            continue;
        }
        let name = item["display_name"]
            .as_str()
            .or_else(|| item["displayName"].as_str())
            .or_else(|| item["name"].as_str())
            .unwrap_or(&id)
            .to_string();
        let mut levels = Vec::new();
        if let Some(raw_levels) = item["supported_reasoning_levels"]
            .as_array()
            .or_else(|| item["supportedReasoningEfforts"].as_array())
        {
            for level in raw_levels.iter().take(32) {
                let value = level["effort"]
                    .as_str()
                    .or_else(|| level["reasoningEffort"].as_str())
                    .or_else(|| level.as_str());
                if let Some(value) = value {
                    levels.push((value.to_string(), level["description"].as_str().unwrap_or("").to_string()));
                }
            }
        }
        let default = item["default_reasoning_level"]
            .as_str()
            .or_else(|| item["defaultReasoningEffort"].as_str())
            .filter(|value| levels.iter().any(|(level, _)| level == value))
            .map(str::to_string);
        let supports_fast = item["additional_speed_tiers"]
            .as_array()
            .is_some_and(|values| values.iter().any(|value| value.as_str() == Some("fast")))
            || item["supports_fast"].as_bool().unwrap_or(false);
        result.push(model_from_parts(provider, &id, &name, levels, default, supports_fast, channel_id.clone()));
    }
    result
}

fn strip_ansi(text: &str) -> String {
    let mut result = String::new();
    let mut chars = text.chars().peekable();
    while let Some(ch) = chars.next() {
        if ch == '\u{1b}' {
            if chars.peek() == Some(&'[') {
                chars.next();
                while let Some(next) = chars.next() {
                    if next.is_ascii_alphabetic() {
                        break;
                    }
                }
                continue;
            }
        }
        result.push(ch);
    }
    result
}

pub fn parse_opencode_models(output: &str, channel_id: Option<String>) -> Vec<ProviderModel> {
    let text = strip_ansi(output).replace('\r', "");
    let lines = text.lines().collect::<Vec<_>>();
    let mut result = Vec::new();
    let mut seen = BTreeSet::new();
    let mut index = 0;
    while index < lines.len() {
        let line = lines[index].trim();
        if line.is_empty()
            || line.starts_with('{')
            || line.starts_with('[')
            || line.starts_with("opencode ")
            || !line.contains('/')
            || !line.chars().all(|ch| ch.is_ascii_alphanumeric() || matches!(ch, '-' | '_' | '.' | '/' | ':'))
        {
            index += 1;
            continue;
        }
        let id = line.to_string();
        let mut depth = 0i32;
        let mut collected = String::new();
        let mut cursor = index + 1;
        let mut started = false;
        while cursor < lines.len() {
            let candidate = lines[cursor].trim();
            if !started {
                if candidate.starts_with('{') {
                    started = true;
                } else {
                    break;
                }
            }
            if started {
                collected.push_str(candidate);
                collected.push('\n');
                for ch in candidate.chars() {
                    if ch == '{' {
                        depth += 1;
                    } else if ch == '}' {
                        depth -= 1;
                    }
                }
                if depth <= 0 {
                    break;
                }
            }
            cursor += 1;
        }
        if started && !seen.contains(&id) {
            if let Ok(value) = serde_json::from_str::<serde_json::Value>(&collected) {
                let name = value["name"].as_str().unwrap_or(&id).to_string();
                let provider = value["providerID"].as_str().unwrap_or(&id).to_string();
                let mut levels = Vec::new();
                if let Some(variants) = value["variants"].as_object() {
                    let mut seen_levels = BTreeSet::new();
                    for (key, variant) in variants {
                        let level = variant["reasoningEffort"].as_str().unwrap_or(key);
                        if seen_levels.insert(level.to_string()) {
                            levels.push((level.to_string(), String::new()));
                        }
                    }
                }
                let supports_fast = value["additional_speed_tiers"]
                    .as_array()
                    .is_some_and(|values| values.iter().any(|value| value.as_str() == Some("fast")));
                result.push(model_from_parts(&provider, &id, &name, levels, None, supports_fast, channel_id.clone()));
                seen.insert(id.clone());
            }
        }
        index = if cursor > index { cursor + 1 } else { index + 1 };
    }
    result
}

fn read_codex_cache(channel_id: Option<String>) -> Option<Vec<ProviderModel>> {
    let home = std::env::var_os("USERPROFILE").or_else(|| std::env::var_os("HOME"))?;
    let path = PathBuf::from(home).join(".codex").join("models_cache.json");
    let text = std::fs::read_to_string(path).ok()?;
    let value = serde_json::from_str::<serde_json::Value>(&text).ok()?;
    let models = parse_json_model_list(&value, "openai", channel_id);
    if models.is_empty() { None } else { Some(models) }
}

async fn codex_models(path: &str, env: &BTreeMap<String, String>, channel_id: Option<String>) -> Result<(Vec<ProviderModel>, String), ProbeFailure> {
    let mut last_error = None;
    for attempt in 0..1 {
        let args = vec!["debug".to_string(), "models".to_string(), "--bundled".to_string()];
        match run_command(path, &args, None, Duration::from_secs(4), env).await {
            Ok(output) => {
                let text = strip_ansi(&output.stdout);
                if let Ok(value) = serde_json::from_str::<serde_json::Value>(text.trim()) {
                    let models = parse_json_model_list(&value, "openai", channel_id.clone());
                    if !models.is_empty() {
                        return Ok((models, "codex debug models --bundled（官方 CLI 目录）".into()));
                    }
                }
                last_error = Some(ProbeFailure::CommandFailed { code: output.code, stderr_summary: "Codex 未返回可解析的模型目录".into() });
            }
            Err(RunFailure::Timeout(_)) => {
                last_error = Some(ProbeFailure::Timeout { operation: "codex debug models".into() });
            }
            Err(RunFailure::Spawn) => {
                last_error = Some(ProbeFailure::CommandFailed { code: None, stderr_summary: "无法启动 Codex".into() });
            }
            Err(RunFailure::Exit(output)) => {
                last_error = Some(command_failure(&output));
            }
        }
        if attempt == 0 {
            tokio::time::sleep(Duration::from_millis(400)).await;
        }
    }
    if let Some(models) = read_codex_cache(channel_id.clone()) {
        return Ok((models, "~/.codex/models_cache.json（官方 CLI 缓存）".into()));
    }
    Err(last_error.unwrap_or(ProbeFailure::CommandFailed { code: None, stderr_summary: "Codex 模型目录不可用".into() }))
}

fn claude_models(channel_id: Option<String>) -> Option<Vec<ProviderModel>> {
    let home = std::env::var_os("USERPROFILE").or_else(|| std::env::var_os("HOME"))?;
    let candidates = [
        PathBuf::from(&home).join(".claude").join("models.json"),
        PathBuf::from(&home).join(".claude").join("models_cache.json"),
        PathBuf::from(&home).join(".claude.json"),
    ];
    for candidate in candidates {
        let Ok(text) = std::fs::read_to_string(candidate) else { continue };
        if text.len() > OUTPUT_LIMIT as usize {
            continue;
        }
        if let Ok(value) = serde_json::from_str::<serde_json::Value>(&text) {
            let models = parse_json_model_list(&value, "claude", channel_id.clone());
            if !models.is_empty() {
                return Some(models);
            }
            if let Some(models) = value["models"].as_object() {
                let parsed = models
                    .keys()
                    .filter(|id| id.len() <= 256)
                    .map(|id| model_from_parts("claude", id, id, Vec::new(), None, false, channel_id.clone()))
                    .collect::<Vec<_>>();
                if !parsed.is_empty() {
                    return Some(parsed);
                }
            }
        }
    }
    None
}

async fn probe_codex(path: &str, env: &BTreeMap<String, String>, channel_id: Option<String>) -> CliProbe {
    let mut probe = CliProbe::base("codex", "Codex");
    probe.installed = true;
    let (login_result, models_result) = tokio::join!(
        run_text_allow_exit(path, &["login", "status"], Duration::from_secs(2), env, "codex login status"),
        codex_models(path, env, channel_id)
    );
    probe.login = match login_result {
        Ok(text) => {
            let lower = text.to_ascii_lowercase();
            if lower.contains("not logged in") || lower.contains("未登录") || lower.contains("please log in") {
                "not_logged_in".into()
            } else if lower.contains("logged in") || lower.contains("signed in") || lower.contains("account") {
                "logged_in".into()
            } else {
                "unknown".into()
            }
        }
        Err(_) => "unknown".into(),
    };
    match models_result {
        Ok((models, source)) => {
            probe.models = models;
            probe.models_source = source;
            probe.status = if probe.login == "not_logged_in" {
                "not_logged_in".into()
            } else {
                "available".into()
            };
            probe.detail = if probe.login == "not_logged_in" {
                "CLI 报告未登录；以上模型目录来自 Codex 官方目录".into()
            } else {
                format!("已读取 {} 个真实模型", probe.models.len())
            };
            if probe.login == "not_logged_in" {
                probe.failure = Some(ProbeFailure::NotLoggedIn);
            }
        }
        Err(failure) => {
            probe.status = match &failure {
                ProbeFailure::Timeout { .. } => "timeout".into(),
                _ => "command_failed".into(),
            };
            probe.detail = format!("模型目录探测失败：{}", failure_detail(&failure));
            probe.failure = Some(failure);
        }
    }
    probe
}

fn failure_detail(failure: &ProbeFailure) -> String {
    match failure {
        ProbeFailure::NotInstalled => "未安装".into(),
        ProbeFailure::NotLoggedIn => "未登录".into(),
        ProbeFailure::Timeout { operation } => format!("{operation} 超时"),
        ProbeFailure::CommandFailed { code, stderr_summary } => {
            if let Some(code) = code {
                format!("退出码 {code}：{stderr_summary}")
            } else {
                stderr_summary.clone()
            }
        }
    }
}

async fn probe_opencode(path: &str, env: &BTreeMap<String, String>, channel_id: Option<String>) -> CliProbe {
    let mut probe = CliProbe::base("opencode", "OpenCode");
    probe.installed = true;
    let models_future = async {
        let mut last_failure = None;
        for attempt in 0..2 {
            match run_text(path, &["models", "--verbose"], Duration::from_secs(4), env, "opencode models").await {
                Ok(text) => {
                    let models = parse_opencode_models(&text, channel_id.clone());
                    if !models.is_empty() {
                        return Ok(models);
                    }
                    last_failure = Some(ProbeFailure::CommandFailed { code: None, stderr_summary: "OpenCode 未返回模型".into() });
                }
                Err(failure) => last_failure = Some(failure),
            }
            if attempt == 0 {
                tokio::time::sleep(Duration::from_millis(400)).await;
            }
        }
        Err(last_failure.unwrap_or(ProbeFailure::CommandFailed { code: None, stderr_summary: "OpenCode 模型目录不可用".into() }))
    };
    let (auth_result, models_result) = tokio::join!(
        run_text_allow_exit(path, &["auth", "list"], Duration::from_secs(2), env, "opencode auth list"),
        models_future
    );
    match auth_result {
        Ok(text) => {
            let lower = text.to_ascii_lowercase();
            if lower.contains("0 credentials") || lower.contains("no credentials") {
                probe.login = "not_logged_in".into();
            } else if lower.contains("credentials") {
                probe.login = "logged_in".into();
            } else {
                probe.login = "unknown".into();
            }
        }
        Err(_) => probe.login = "unknown".into(),
    }
    match models_result {
        Ok(models) => {
            probe.models = models;
            probe.models_source = "opencode models --verbose（官方目录）".into();
            probe.status = if probe.login == "not_logged_in" { "not_logged_in".into() } else { "available".into() };
            probe.detail = format!("已读取 {} 个真实模型", probe.models.len());
            if probe.login == "not_logged_in" {
                probe.failure = Some(ProbeFailure::NotLoggedIn);
                probe.detail = "CLI 凭据列表为 0；模型目录来自 OpenCode 官方目录".into();
            }
            return probe;
        }
        Err(failure) => {
            probe.status = match &failure {
                ProbeFailure::Timeout { .. } => "timeout".into(),
                _ => "command_failed".into(),
            };
            probe.detail = format!("模型目录探测失败：{}", failure_detail(&failure));
            probe.failure = Some(failure);
        }
    }
    probe
}
async fn probe_antigravity(path: &str, env: &BTreeMap<String, String>, channel_id: Option<String>) -> CliProbe {
    let mut probe = CliProbe::base("antigravity", "Antigravity");
    probe.installed = true;
    let (whoami_result, models_result) = tokio::join!(
        run_text_allow_exit(path, &["whoami"], Duration::from_secs(2), env, "agy whoami"),
        run_text(path, &["models"], Duration::from_secs(4), env, "agy models")
    );
    match whoami_result {
        Ok(text) => {
            let lower = text.to_ascii_lowercase();
            probe.login = if lower.contains("not logged") || lower.contains("未登录") {
                "not_logged_in".into()
            } else if text.trim().is_empty() {
                "unknown".into()
            } else {
                "logged_in".into()
            };
        }
        Err(_) => probe.login = "unknown".into(),
    }
    match models_result {
        Ok(text) => {
            let models = crate::model_registry::parse_agy_models(&text)
                .into_iter()
                .map(|model| ProviderModel {
                    provider: "antigravity".into(),
                    id: model.id,
                    name: model.name,
                    thinking_levels: model.efforts.iter().map(|effort| effort.value.clone()).collect(),
                    thinking_descriptions: model.efforts.iter().map(|effort| effort.description.clone()).collect(),
                    default_thinking_level: model.default_effort,
                    brand_icon: model.brand_icon,
                    supports_fast: model.supports_fast,
                    channel_id: channel_id.clone(),
                })
                .collect::<Vec<_>>();
            if models.is_empty() {
                probe.status = "command_failed".into();
                probe.detail = "agy models 未返回可识别模型".into();
                probe.failure = Some(ProbeFailure::CommandFailed { code: None, stderr_summary: probe.detail.clone() });
            } else {
                probe.models = models;
                probe.models_source = "agy models（官方目录）".into();
                probe.status = if probe.login == "not_logged_in" { "not_logged_in".into() } else { "available".into() };
                probe.detail = format!("已读取 {} 个真实模型", probe.models.len());
                if probe.login == "not_logged_in" {
                    probe.failure = Some(ProbeFailure::NotLoggedIn);
                }
            }
        }
        Err(failure) => {
            probe.status = match &failure {
                ProbeFailure::Timeout { .. } => "timeout".into(),
                _ => "command_failed".into(),
            };
            probe.detail = format!("模型目录探测失败：{}", failure_detail(&failure));
            probe.failure = Some(failure);
        }
    }
    probe
}

fn probe_workbuddy(path: &str) -> CliProbe {
    let mut probe = CliProbe::base("workbuddy", "WorkBuddy");
    probe.installed = true;
    let home = std::env::var_os("USERPROFILE").or_else(|| std::env::var_os("HOME")).map(PathBuf::from);
    if let Some(home) = &home {
        let info = home.join(".workbuddy").join("auth").join("workbuddy-desktop.info");
        if info.is_file() {
            probe.login = "logged_in".into();
        } else if home.join(".workbuddy").is_dir() {
            probe.login = "not_logged_in".into();
        }
        let version_file = home.join(".workbuddy").join("last-launch.json");
        if let Ok(text) = std::fs::read_to_string(version_file) {
            if let Ok(value) = serde_json::from_str::<serde_json::Value>(&text) {
                probe.version = value["version"].as_str().map(str::to_string);
            }
        }
        let models_file = home.join(".workbuddy").join("models.json");
        if let Ok(text) = std::fs::read_to_string(models_file) {
            if let Ok(value) = serde_json::from_str::<serde_json::Value>(&text) {
                let models = parse_json_model_list(&value, "workbuddy", Some("workbuddy".into()));
                if !models.is_empty() {
                    probe.models = models;
                    probe.models_source = "~/.workbuddy/models.json".into();
                }
            }
        }
    }
    if probe.version.is_none() {
        probe.version = run_version_blocking(path);
    }
    if probe.models.is_empty() {
        probe.status = "unavailable".into();
        probe.detail = if probe.login == "logged_in" {
            "WorkBuddy 桌面端已安装并检测到登录态；未提供可核验的 CLI 模型目录".into()
        } else {
            "已发现 WorkBuddy 桌面端；未发现 CLI 模型目录".into()
        };
    } else {
        probe.status = "available".into();
        probe.detail = format!("已读取 {} 个真实模型", probe.models.len());
    }
    probe
}

fn run_version_blocking(path: &str) -> Option<String> {
    let mut command = std::process::Command::new(path);
    command.arg("--version").stdin(Stdio::null()).stdout(Stdio::piped()).stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    let output = command.output().ok()?;
    parse_version(&format!("{} {}", String::from_utf8_lossy(&output.stdout), String::from_utf8_lossy(&output.stderr)))
}

async fn probe_generic(
    kind: &str,
    name: &str,
    path: &str,
    env: &BTreeMap<String, String>,
) -> CliProbe {
    let mut probe = CliProbe::base(kind, name);
    probe.installed = true;
    match run_version(path, env).await {
        Ok(version) => {
            probe.version = Some(version);
            probe.status = "installed_unchecked".into();
            probe.detail = "CLI 已安装；该工具没有可核验的登录/模型目录接缝".into();
        }
        Err(failure) => {
            probe.status = match &failure {
                ProbeFailure::Timeout { .. } => "timeout".into(),
                _ => "command_failed".into(),
            };
            probe.detail = format!("版本探测失败：{}", failure_detail(&failure));
            probe.failure = Some(failure);
        }
    }
    probe
}

pub async fn probe_kind(
    kind: &str,
    executable_override: &str,
    env: &BTreeMap<String, String>,
) -> CliProbe {
    let definition = cli_definitions()
        .into_iter()
        .find(|item| item.kind == kind)
        .or_else(|| provider_definition(kind));
    let Some(definition) = definition else {
        let mut probe = CliProbe::base(kind, kind);
        probe.status = "unsupported".into();
        probe.detail = "未知提供方类型".into();
        return probe;
    };
    let channel_id = definition.channel_id.clone();
    let Some((path, source)) = find_provider_executable(&definition, executable_override) else {
        let mut probe = CliProbe::base(kind, &definition.name);
        probe.status = "not_found".into();
        probe.detail = if kind == "workbuddy" {
            "未检测到 WorkBuddy 安装（未找到可执行文件）".into()
        } else {
            "未找到可执行文件".into()
        };
        probe.failure = Some(ProbeFailure::NotInstalled);
        probe.path_source = "PATH/已知安装目录均未发现".into();
        return probe;
    };
    let path_text = path.to_string_lossy().to_string();
    let mut probe = match kind {
        "codex" | "claude" | "antigravity" | "opencode" => {
            let mut base = CliProbe::base(kind, &definition.name);
            base.installed = true;
            match run_version(&path_text, env).await {
                Ok(version) => base.version = Some(version),
                Err(failure) => {
                    base.status = match &failure {
                        ProbeFailure::Timeout { .. } => "timeout".into(),
                        _ => "command_failed".into(),
                    };
                    base.detail = format!("版本探测失败：{}", failure_detail(&failure));
                    base.failure = Some(failure);
                    base.executable = Some(path_text);
                    base.executable_kind = executable_kind(&path);
                    base.path_source = source;
                    return base;
                }
            }
            let detected_version = base.version.clone();
            let mut probed = match kind {
                "codex" => probe_codex(&path_text, env, channel_id).await,
                "opencode" => probe_opencode(&path_text, env, channel_id).await,
                "antigravity" => probe_antigravity(&path_text, env, channel_id).await,
                _ => {
                    let models = claude_models(channel_id.clone()).unwrap_or_default();
                    let login = match run_text_allow_exit(&path_text, &["auth", "status"], Duration::from_secs(2), env, "claude auth status").await {
                        Ok(text) => {
                            let lower = text.to_ascii_lowercase();
                            if lower.contains("not logged") || lower.contains("未登录") { "not_logged_in" }
                            else if lower.contains("logged") || lower.contains("signed") { "logged_in" }
                            else { "unknown" }
                        }
                        Err(_) => "unknown",
                    };
                    let mut item = base;
                    item.login = login.into();
                    if !models.is_empty() {
                        item.models = models;
                        item.models_source = "Claude Code 官方模型缓存".into();
                        item.status = if login == "not_logged_in" { "not_logged_in".into() } else { "available".into() };
                        item.detail = format!("已读取 {} 个真实模型", item.models.len());
                    } else if login == "not_logged_in" {
                        item.status = "not_logged_in".into();
                        item.detail = "Claude Code 报告未登录".into();
                        item.failure = Some(ProbeFailure::NotLoggedIn);
                    } else {
                        item.status = "installed_unchecked".into();
                        item.detail = "Claude Code 已安装；未读取到官方模型目录".into();
                    }
                    item
                }
            };
            if probed.version.is_none() {
                probed.version = detected_version;
            }
            probed
        }
        "workbuddy" => probe_workbuddy(&path_text),
        _ => probe_generic(kind, &definition.name, &path_text, env).await,
    };
    probe.executable = Some(path_text);
    probe.executable_kind = executable_kind(&path);
    probe.path_source = source;
    probe.checked_at_ms = now_ms();
    if probe.detail.is_empty() {
        probe.detail = "探测完成".into();
    }
    probe
}

#[derive(Clone)]
struct CachedProbe {
    probe: CliProbe,
    at_ms: u64,
}

pub struct ProviderHub {
    store: Arc<ProviderStore>,
    cache: Mutex<BTreeMap<String, CachedProbe>>,
}

impl ProviderHub {
    pub fn new(store: Arc<ProviderStore>) -> Arc<Self> {
        Arc::new(Self { store, cache: Mutex::new(BTreeMap::new()) })
    }

    pub fn store(&self) -> &Arc<ProviderStore> {
        &self.store
    }

    pub fn invalidate(&self, instance_id: &str) {
        if let Ok(mut cache) = self.cache.lock() {
            cache.remove(instance_id);
        }
    }

    pub async fn probe_instance(&self, instance: &ProviderInstance, force: bool) -> CliProbe {
        if !force {
            if let Ok(cache) = self.cache.lock() {
                if let Some(cached) = cache.get(&instance.instance_id) {
                    if now_ms().saturating_sub(cached.at_ms) <= PROVIDER_CACHE_TTL_MS {
                        return cached.probe.clone();
                    }
                }
            }
            // 落盘缓存先显：上次探测结果立即返回，调用方后台 force 刷新
            if let Some(cached) = self.store.probe_cache_get(&instance.instance_id) {
                if let Ok(mut cache) = self.cache.lock() {
                    cache.insert(instance.instance_id.clone(), CachedProbe { probe: cached.clone(), at_ms: now_ms() });
                }
                return cached;
            }
        }
        let env = self.runtime_env(&instance.kind);
        let probe = probe_kind(&instance.kind, &instance.executable, &env).await;
        if let Ok(mut cache) = self.cache.lock() {
            cache.insert(instance.instance_id.clone(), CachedProbe { probe: probe.clone(), at_ms: now_ms() });
        }
        self.store.probe_cache_put(&instance.instance_id, &probe);
        probe
    }

    pub fn runtime_env(&self, kind: &str) -> BTreeMap<String, String> {
        let mut map = BTreeMap::new();
        for entry in self.store.env_for_kind(kind) {
            if entry.key.trim().is_empty() || entry.value.starts_with("vault:") {
                continue;
            }
            map.insert(entry.key, entry.value);
        }
        map
    }

    pub async fn snapshot(self: &Arc<Self>, force: bool) -> Result<ProviderSnapshot, String> {
        let stored = self.store.list()?;
        let definitions = provider_definitions();
        let mut ordered = Vec::new();
        for definition in &definitions {
            let instance = stored
                .iter()
                .find(|item| item.instance_id == definition.kind)
                .cloned()
                .unwrap_or_else(|| ProviderInstance::new(&definition.kind, &definition.name, &definition.kind));
            ordered.push((definition.clone(), instance, stored.iter().any(|item| item.instance_id == definition.kind)));
        }
        let mut extras = stored
            .iter()
            .filter(|item| !definitions.iter().any(|definition| definition.kind == item.instance_id))
            .cloned()
            .collect::<Vec<_>>();
        extras.sort_by(|left, right| left.instance_id.cmp(&right.instance_id));

        let mut work = tokio::task::JoinSet::new();
        for (definition, instance, persisted) in ordered {
            let hub = self.clone();
            work.spawn(async move { build_view(hub, definition, instance, persisted, force).await });
        }
        for instance in extras {
            let definition = provider_definition(&instance.kind).unwrap_or_else(|| ProviderDefinition {
                kind: instance.kind.clone(),
                name: instance.label.clone(),
                binary: String::new(),
                extra_binaries: Vec::new(),
                channel_id: None,
                icon: "cloud".into(),
                accent_color: instance.accent_color.clone(),
                folded: false,
                early_access: false,
                cli: true,
            });
            let hub = self.clone();
            work.spawn(async move { build_view(hub, definition, instance, true, force).await });
        }
        let mut providers = Vec::new();
        while let Some(result) = work.join_next().await {
            if let Ok(view) = result {
                providers.push(view);
            }
        }
        providers.sort_by_key(|view| {
            let order = provider_definitions()
                .iter()
                .position(|definition| definition.kind == view.kind)
                .unwrap_or(100);
            let extra = if view.persisted && view.instance_id == view.kind { 0 } else { 1 };
            (if view.kind == "magpie" { 1000 } else { order }, extra, view.instance_id.clone())
        });
        Ok(ProviderSnapshot {
            schema_version: 1,
            checked_at_ms: now_ms(),
            ttl_ms: PROVIDER_CACHE_TTL_MS,
            providers,
        })
    }

    pub async fn probe_cli_targets(&self) -> Vec<CliProbe> {
        let targets = ["codex", "claude", "antigravity", "opencode", "workbuddy"];
        let mut work = tokio::task::JoinSet::new();
        for kind in targets {
            let env = self.runtime_env(kind);
            work.spawn(async move { probe_kind(kind, "", &env).await });
        }
        let mut result = Vec::new();
        while let Some(item) = work.join_next().await {
            if let Ok(probe) = item {
                result.push(probe);
            }
        }
        result.sort_by_key(|probe| targets.iter().position(|kind| kind == &probe.kind).unwrap_or(100));
        result
    }
}

async fn build_view(
    hub: Arc<ProviderHub>,
    definition: ProviderDefinition,
    instance: ProviderInstance,
    persisted: bool,
    force: bool,
) -> ProviderView {
    let mut probe = hub.probe_instance(&instance, force).await;
    if !definition.cli {
        probe.status = "unavailable".into();
        probe.detail = "Magpie 通道状态由 Magpie 连接结果提供".into();
        probe.models.clear();
    }
    let enabled = instance.enabled;
    let status = if !enabled && probe.installed { "disabled".to_string() } else { probe.status.clone() };
    let status_label = if status == "disabled" { "Disabled".to_string() } else { status_label(&status, true).to_string() };
    let mut env = instance.env.iter().map(|entry| ProviderEnvEntry {
        key: entry.key.clone(),
        value: if entry.secret || entry.value.starts_with("vault:") { "••••••".into() } else { entry.value.clone() },
        secret: entry.secret || entry.value.starts_with("vault:"),
    }).collect::<Vec<_>>();
    env.sort_by(|left, right| left.key.cmp(&right.key));
    ProviderView {
        kind: definition.kind.clone(),
        name: definition.name.clone(),
        label: if instance.label.is_empty() { definition.name.clone() } else { instance.label.clone() },
        instance_id: instance.instance_id.clone(),
        accent_color: if instance.accent_color.is_empty() { definition.accent_color.clone() } else { instance.accent_color.clone() },
        icon: definition.icon.clone(),
        folded: definition.folded,
        early_access: definition.early_access,
        enabled,
        persisted,
        executable: probe.executable.clone(),
        executable_kind: probe.executable_kind.clone(),
        path_source: probe.path_source.clone(),
        version: probe.version.clone(),
        status: status.clone(),
        status_label,
        detail: if enabled { probe.detail.clone() } else { format!("已禁用。{}", probe.detail) },
        login: probe.login.clone(),
        models_source: probe.models_source.clone(),
        models: probe.models.clone(),
        env,
        failure: probe.failure.clone(),
        checked_at_ms: probe.checked_at_ms,
    }
}

pub async fn run_env_probe(
    key: &str,
    env: &BTreeMap<String, String>,
) -> Result<String, String> {
    if cfg!(windows) {
        let line = format!("echo %{}%", key);
        let args = vec!["/D".to_string(), "/C".to_string(), line];
        match run_command("C:\\Windows\\System32\\cmd.exe", &args, None, Duration::from_secs(5), env).await {
            Ok(output) => Ok(output.stdout.trim().to_string()),
            Err(RunFailure::Timeout(_)) => Err("环境变量检查超时".into()),
            Err(RunFailure::Spawn) => Err("无法启动环境变量检查进程".into()),
            Err(RunFailure::Exit(output)) => Err(format!("环境变量检查退出码 {:?}", output.code)),
        }
    } else {
        let args = vec!["-c".to_string(), format!("printf '%s' \"${}\"", key)];
        match run_command("/bin/sh", &args, None, Duration::from_secs(5), env).await {
            Ok(output) => Ok(output.stdout.trim().to_string()),
            Err(_) => Err("环境变量检查失败".into()),
        }
    }
}

pub fn mask_value(value: &str) -> String {
    let count = value.chars().count();
    if count == 0 {
        return String::new();
    }
    if count <= 4 {
        return "•".repeat(count);
    }
    let head: String = value.chars().take(2).collect();
    let tail: String = value.chars().rev().take(2).collect::<String>().chars().rev().collect();
    format!("{head}{}{tail}", "•".repeat((count - 4).min(8)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn provider_order_and_flags_match_task_spec() {
        let kinds = provider_definitions().into_iter().map(|item| item.kind).collect::<Vec<_>>();
        assert_eq!(kinds, ["codex", "claude", "grok", "fx", "opencode", "antigravity", "kiro", "muse", "pi", "magpie"]);
        let fx = provider_definition("fx").unwrap();
        assert!(fx.folded);
        let kiro = provider_definition("kiro").unwrap();
        assert!(kiro.folded && kiro.early_access);
    }

    #[test]
    fn provider_store_roundtrips_env_and_toggle() {
        let dir = std::env::temp_dir().join(format!("yanban-provider-store-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let store = ProviderStore::open(dir.join("yanban.db")).unwrap();
        let mut instance = ProviderInstance::new("pi", "Pi Test", "pi-test");
        instance.env = vec![ProviderEnvEntry { key: "TASK4_TEST_KEY".into(), value: "task4-ok".into(), secret: false }];
        instance.enabled = true;
        store.upsert(&instance).unwrap();
        let loaded = store.get("pi-test").unwrap().unwrap();
        assert_eq!(loaded.env[0].value, "task4-ok");
        assert!(loaded.enabled);
        assert!(store.remove("pi-test").unwrap());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn parse_versions_from_real_cli_outputs() {
        assert_eq!(parse_version("codex-cli 0.177.4").as_deref(), Some("0.177.4"));
        assert_eq!(parse_version("1.19.6").as_deref(), Some("1.19.6"));
        assert_eq!(parse_version("v5.13.1 build").as_deref(), Some("5.13.1"));
    }

    #[test]
    fn opencode_verbose_parser_reads_variants() {
        let sample = "opencode/deepseek-v4.1-flash-free\n{\n  \"id\": \"deepseek-v4.1-flash-free\",\n  \"providerID\": \"opencode\",\n  \"name\": \"DeepSeek V4.1 Flash 1214 Free\",\n  \"variants\": {\n    \"low\": {\"reasoningEffort\": \"low\"},\n    \"high\": {\"reasoningEffort\": \"high\"},\n    \"max\": {\"reasoningEffort\": \"max\"}\n  }\n}\n";
        let models = parse_opencode_models(sample, None);
        assert_eq!(models.len(), 1);
        assert_eq!(models[0].id, "opencode/deepseek-v4.1-flash-free");
        assert_eq!(models[0].thinking_levels, ["low", "high", "max"]);
        assert_eq!(models[0].name, "DeepSeek V4.1 Flash 1214 Free");
    }

    #[test]
    fn json_catalog_parser_skips_hidden_and_preserves_levels() {
        let value = serde_json::json!({"models":[
            {"slug":"visible","display_name":"Visible","visibility":"list","supported_reasoning_levels":[{"effort":"low"},{"effort":"max"}]},
            {"slug":"hidden","display_name":"Hidden","visibility":"hide","supported_reasoning_levels":[{"effort":"high"}]}
        ]});
        let models = parse_json_model_list(&value, "openai", None);
        assert_eq!(models.len(), 1);
        assert_eq!(models[0].thinking_levels, ["low", "max"]);
    }

    #[test]
    fn failure_classes_are_distinct() {
        assert_eq!(status_label("not_found", true), "Not found");
        assert_eq!(status_label("not_logged_in", true), "Not logged in");
        assert_eq!(status_label("timeout", true), "Timed out");
        assert_eq!(status_label("installed_unchecked", true), "Installed · Sign-in not checked");
        assert_eq!(status_label("available", false), "Disabled");
        assert_ne!(format!("{:?}", ProbeFailure::NotInstalled), format!("{:?}", ProbeFailure::NotLoggedIn));
    }

    #[test]
    fn masks_secret_values_without_leaking() {
        assert_eq!(mask_value("sk-task4-secret"), "sk••••••••et");
        assert_eq!(mask_value("abc"), "•••");
    }

    #[tokio::test]
    async fn timeout_is_classified_and_diagnostics_masked() {
        let empty = BTreeMap::new();
        let output = run_text("C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe", &["-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 20"], Duration::from_millis(250), &empty, "sleep").await;
        assert!(matches!(output, Err(ProbeFailure::Timeout { .. })));
        let output = run_text("C:\\Windows\\System32\\cmd.exe", &["/D", "/C", "echo secretvalue12345678901234567890 1>&2 & exit 3"], Duration::from_secs(5), &empty, "echo").await;
        match output {
            Err(ProbeFailure::CommandFailed { code, stderr_summary }) => {
                assert_eq!(code, Some(3));
                assert!(!stderr_summary.contains("secretvalue12345678901234567890"));
            }
            other => panic!("expected command failed, got {other:?}"),
        }
    }

    #[tokio::test]
    async fn env_is_merged_into_child_process() {
        let mut env = BTreeMap::new();
        env.insert("TASK4_ENV_KEY".to_string(), "task4-ok".to_string());
        let value = run_env_probe("TASK4_ENV_KEY", &env).await.unwrap();
        assert_eq!(value, "task4-ok");
        let args = vec!["/D".to_string(), "/C".to_string(), "echo %TASK4_ENV_KEY%".to_string()];
        let via_shared_runner = crate::model_registry::run_with_env(
            "C:\\Windows\\System32\\cmd.exe",
            &args,
            None,
            Duration::from_secs(5),
            &env,
        ).await.unwrap();
        assert!(via_shared_runner.contains("task4-ok"));
    }

    #[test]
    fn channel_mapping_matches_provider_kinds() {
        assert_eq!(channel_provider_kind("codex-cli"), Some("codex"));
        assert_eq!(channel_provider_kind("magpie:codearts"), Some("magpie"));
        assert_eq!(channel_provider_kind("xingchi"), None);
    }
}
