//! Permission modes, centralized tool risk rules, approval gate and audit log.
//!
//! Every model-invoked tool call goes through [`PermissionGate::authorize`]
//! before it is executed. The rule table below is deliberately data-driven and
//! never trusts the model's own risk description: command text, file paths and
//! tool names are inspected directly.

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::{BTreeSet, HashMap};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::sync::oneshot;

/// A pending approval that receives no answer is rejected after this long.
pub const DEFAULT_PERMISSION_TIMEOUT_MS: u64 = 60_000;
/// Optional environment override used by acceptance tests (100ms–5min).
pub const PERMISSION_TIMEOUT_ENV: &str = "YANBAN_PERMISSION_TIMEOUT_MS";
pub const PERMISSION_AUDIT_FILE: &str = "permission-audit.jsonl";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum PermissionMode {
    Supervised,
    AcceptEdits,
    Auto,
    FullAccess,
}

impl Default for PermissionMode {
    fn default() -> Self {
        Self::FullAccess
    }
}

impl PermissionMode {
    pub const ALL: [PermissionMode; 4] = [
        PermissionMode::Supervised,
        PermissionMode::AcceptEdits,
        PermissionMode::Auto,
        PermissionMode::FullAccess,
    ];

    pub fn key(self) -> &'static str {
        match self {
            Self::Supervised => "supervised",
            Self::AcceptEdits => "accept_edits",
            Self::Auto => "auto",
            Self::FullAccess => "full_access",
        }
    }

    pub fn label(self) -> &'static str {
        match self {
            Self::Supervised => "监督",
            Self::AcceptEdits => "自动接受编辑",
            Self::Auto => "自动",
            Self::FullAccess => "完全访问",
        }
    }

    pub fn description(self) -> &'static str {
        match self {
            Self::Supervised => "执行命令和修改文件前询问。",
            Self::AcceptEdits => "自动批准编辑，其他操作前询问。",
            Self::Auto => "支持此模式的提供方会自动批准常规操作，其他提供方仍会询问。",
            Self::FullAccess => "允许执行命令和编辑，无需确认。",
        }
    }

    pub fn from_key(value: &str) -> Result<Self, String> {
        match value.trim().to_ascii_lowercase().replace(['-', ' '], "_").as_str() {
            "supervised" | "supervise" | "监督" => Ok(Self::Supervised),
            "accept_edits" | "acceptedits" | "accept_edit" | "自动接受编辑" => Ok(Self::AcceptEdits),
            "auto" | "自动" => Ok(Self::Auto),
            "full_access" | "fullaccess" | "full" | "完全访问" => Ok(Self::FullAccess),
            _ => Err(format!("未知权限模式：{value}")),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ToolCategory {
    ReadOnly,
    Edit,
    Command,
    Delete,
    Network,
    Other,
}

impl ToolCategory {
    pub fn key(self) -> &'static str {
        match self {
            Self::ReadOnly => "read_only",
            Self::Edit => "edit",
            Self::Command => "command",
            Self::Delete => "delete",
            Self::Network => "network",
            Self::Other => "other",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DangerKind {
    Delete,
    Format,
    Shutdown,
    Registry,
    NetworkEgress,
    SystemWrite,
    OutsideProject,
    Destructive,
}

impl DangerKind {
    pub fn key(self) -> &'static str {
        match self {
            Self::Delete => "delete",
            Self::Format => "format",
            Self::Shutdown => "shutdown",
            Self::Registry => "registry",
            Self::NetworkEgress => "network_egress",
            Self::SystemWrite => "system_write",
            Self::OutsideProject => "outside_project",
            Self::Destructive => "destructive",
        }
    }
}

#[derive(Debug, Clone)]
pub struct Classification {
    pub category: ToolCategory,
    pub dangers: BTreeSet<DangerKind>,
    pub rule: String,
}

impl Classification {
    fn danger_keys(&self) -> Vec<String> {
        self.dangers.iter().map(|d| d.key().to_string()).collect()
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PermissionRequestView {
    pub request_id: String,
    pub task_id: String,
    pub connector: String,
    pub tool: String,
    pub mode: String,
    pub mode_label: String,
    pub category: String,
    pub dangers: Vec<String>,
    pub summary: String,
    pub rule: String,
    pub timeout_ms: u64,
    pub requested_at_ms: u64,
    pub expires_at_ms: u64,
    /// 任务24 orca 机制（ask 提醒时机）：请求真正被界面显示（协调者读到）
    /// 的时刻；未显示前不发未答提醒，避免队列里还没轮到的请求先催人。
    #[serde(default)]
    pub seen_at_ms: Option<u64>,
    /// 未答提醒时刻 = 显示时刻 + timeout/2；未显示时为 None。
    #[serde(default)]
    pub reminder_at_ms: Option<u64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AuditRecord {
    pub at_ms: u64,
    pub requested_at_ms: u64,
    pub task_id: String,
    pub connector: String,
    pub tool: String,
    pub summary: String,
    pub mode: String,
    pub mode_label: String,
    pub category: String,
    pub dangers: Vec<String>,
    pub rule: String,
    /// auto_allow / user_approved / user_denied / timeout_denied / cancelled
    pub decision: String,
}

#[derive(Debug, Clone)]
pub enum PermissionEvent {
    Requested(PermissionRequestView),
    Resolved { request_id: String, decision: String },
}

type Notifier = Arc<dyn Fn(PermissionEvent) + Send + Sync>;

struct PendingApproval {
    task_id: String,
    view: PermissionRequestView,
    /// Some(true) = approved, Some(false) = rejected, None = task cancelled.
    sender: Option<oneshot::Sender<Option<bool>>>,
}

#[derive(Debug, Clone)]
pub struct PermissionGrant {
    pub mode: PermissionMode,
    pub decision: String,
}

#[derive(Debug, Clone)]
pub struct PermissionDenied {
    pub message: String,
    pub decision: String,
    pub request_id: Option<String>,
}

pub struct PermissionGate {
    mode: Mutex<PermissionMode>,
    project_root: Mutex<PathBuf>,
    pending: Mutex<HashMap<String, PendingApproval>>,
    notifier: Mutex<Option<Notifier>>,
    recent: Mutex<Vec<AuditRecord>>,
    audit_path: PathBuf,
    timeout_ms: AtomicU64,
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

fn timeout_from_env() -> u64 {
    std::env::var(PERMISSION_TIMEOUT_ENV)
        .ok()
        .and_then(|value| value.trim().parse::<u64>().ok())
        .filter(|value| (100..=300_000).contains(value))
        .unwrap_or(DEFAULT_PERMISSION_TIMEOUT_MS)
}

fn request_id() -> Result<String, String> {
    let mut bytes = [0u8; 24];
    getrandom::fill(&mut bytes).map_err(|_| "无法生成权限请求标识".to_string())?;
    Ok(bytes.iter().map(|b| format!("{b:02x}")).collect())
}

impl PermissionGate {
    pub fn open(directory: PathBuf, mode: PermissionMode) -> Result<Self, String> {
        std::fs::create_dir_all(&directory).map_err(|_| "权限数据目录不可写")?;
        Ok(Self {
            mode: Mutex::new(mode),
            project_root: Mutex::new(std::env::current_dir().unwrap_or_else(|_| PathBuf::from("."))),
            pending: Mutex::new(HashMap::new()),
            notifier: Mutex::new(None),
            recent: Mutex::new(Vec::new()),
            audit_path: directory.join(PERMISSION_AUDIT_FILE),
            timeout_ms: AtomicU64::new(timeout_from_env()),
        })
    }

    pub fn mode(&self) -> PermissionMode {
        self.mode.lock().map(|m| *m).unwrap_or_default()
    }

    pub fn set_mode(&self, mode: PermissionMode) {
        if let Ok(mut current) = self.mode.lock() {
            *current = mode;
        }
    }

    pub fn set_project_root(&self, root: PathBuf) {
        if let Ok(mut current) = self.project_root.lock() {
            *current = root;
        }
    }

    pub fn project_root(&self) -> PathBuf {
        self.project_root.lock().map(|p| p.clone()).unwrap_or_else(|_| PathBuf::from("."))
    }

    pub fn set_notifier(&self, notifier: Notifier) {
        if let Ok(mut current) = self.notifier.lock() {
            *current = Some(notifier);
        }
    }

    pub fn timeout_ms(&self) -> u64 {
        self.timeout_ms.load(Ordering::Relaxed)
    }

    pub fn set_timeout_ms(&self, value: u64) {
        self.timeout_ms.store(value.max(1), Ordering::Relaxed);
    }

    pub fn audit_path(&self) -> PathBuf {
        self.audit_path.clone()
    }

    fn emit(&self, event: PermissionEvent) {
        if let Ok(notifier) = self.notifier.lock() {
            if let Some(notify) = notifier.as_ref() {
                notify(event);
            }
        }
    }

    fn record(&self, record: AuditRecord) {
        if let Ok(mut recent) = self.recent.lock() {
            recent.push(record.clone());
            if recent.len() > 500 {
                recent.remove(0);
            }
        }
        if let Ok(line) = serde_json::to_string(&record) {
            if let Ok(mut file) = std::fs::OpenOptions::new()
                .create(true)
                .append(true)
                .open(&self.audit_path)
            {
                use std::io::Write;
                let _ = writeln!(file, "{line}");
            }
        }
    }

    pub fn audit_list(&self, limit: usize) -> Result<Vec<AuditRecord>, String> {
        let limit = limit.clamp(1, 1000);
        let mut records = Vec::new();
        if let Ok(text) = std::fs::read_to_string(&self.audit_path) {
            for line in text.lines().rev() {
                if records.len() >= limit {
                    break;
                }
                if let Ok(record) = serde_json::from_str::<AuditRecord>(line) {
                    records.push(record);
                }
            }
        }
        if records.is_empty() {
            if let Ok(recent) = self.recent.lock() {
                records.extend(recent.iter().rev().take(limit).cloned());
            }
        }
        Ok(records)
    }

    /// 界面真正显示该请求时调用：记录 seen 并排定未答提醒（timeout/2 后）。
    pub fn mark_seen(&self, request_id: &str) -> Result<PermissionRequestView, String> {
        let mut pending = self.pending.lock().map_err(|_| "权限请求状态不可用")?;
        let entry = pending.get_mut(request_id).ok_or("本次权限请求已过期或已处理")?;
        if entry.view.seen_at_ms.is_none() {
            let seen = now_ms();
            entry.view.seen_at_ms = Some(seen);
            entry.view.reminder_at_ms = Some(seen.saturating_add((entry.view.timeout_ms / 2).max(1)));
        }
        Ok(entry.view.clone())
    }

    /// 已显示且到达提醒时刻、仍未答复的请求（未显示的永不提醒）。
    pub fn reminders_due(&self, now: u64) -> Vec<PermissionRequestView> {
        self.pending_views().into_iter()
            .filter(|view| view.reminder_at_ms.is_some_and(|at| now >= at && now < view.expires_at_ms))
            .collect()
    }

    pub fn pending_views(&self) -> Vec<PermissionRequestView> {
        let Ok(pending) = self.pending.lock() else { return Vec::new(); };
        let mut views: Vec<_> = pending.values().map(|p| p.view.clone()).collect();
        views.sort_by_key(|view| view.requested_at_ms);
        views
    }

    pub fn respond(&self, request_id: &str, allow: bool) -> Result<(), String> {
        let request = {
            let mut pending = self.pending.lock().map_err(|_| "权限请求状态不可用")?;
            pending.remove(request_id)
        };
        let Some(mut request) = request else {
            return Err("本次权限请求已过期或已处理".into());
        };
        if let Some(sender) = request.sender.take() {
            let _ = sender.send(Some(allow));
        }
        let decision = if allow { "user_approved" } else { "user_denied" };
        self.emit(PermissionEvent::Resolved { request_id: request_id.to_string(), decision: decision.into() });
        Ok(())
    }

    pub fn cancel_task(&self, task_id: &str) -> usize {
        let removed = {
            let Ok(mut pending) = self.pending.lock() else { return 0; };
            let ids: Vec<String> = pending
                .values()
                .filter(|p| p.task_id == task_id)
                .map(|p| p.view.request_id.clone())
                .collect();
            ids.into_iter()
                .filter_map(|id| pending.remove(&id))
                .collect::<Vec<_>>()
        };
        let count = removed.len();
        for mut request in removed {
            if let Some(sender) = request.sender.take() {
                let _ = sender.send(None);
            }
            self.emit(PermissionEvent::Resolved { request_id: request.view.request_id, decision: "cancelled".into() });
        }
        count
    }

    /// Classify and, when required by the active mode, wait for the user.
    pub async fn authorize(
        &self,
        task_id: &str,
        connector: &str,
        tool: &str,
        args: &Value,
        risk: &str,
        root: Option<&Path>,
    ) -> Result<PermissionGrant, PermissionDenied> {
        let mode = self.mode();
        let project = self.project_root();
        let classification = classify_tool(connector, tool, args, risk, root, Some(project.as_path()));
        let summary = summarize_args(tool, args);
        let requested_at_ms = now_ms();
        let requires = requires_approval(mode, &classification);
        if !requires {
            self.record(AuditRecord {
                at_ms: requested_at_ms,
                requested_at_ms,
                task_id: task_id.into(),
                connector: connector.into(),
                tool: tool.into(),
                summary,
                mode: mode.key().into(),
                mode_label: mode.label().into(),
                category: classification.category.key().into(),
                dangers: classification.danger_keys(),
                rule: classification.rule.clone(),
                decision: "auto_allow".into(),
            });
            return Ok(PermissionGrant { mode, decision: "auto_allow".into() });
        }

        let id = request_id().map_err(|message| PermissionDenied { message, decision: "denied".into(), request_id: None })?;
        let timeout_ms = self.timeout_ms();
        let view = PermissionRequestView {
            request_id: id.clone(),
            task_id: task_id.into(),
            connector: connector.into(),
            tool: tool.into(),
            mode: mode.key().into(),
            mode_label: mode.label().into(),
            category: classification.category.key().into(),
            dangers: classification.danger_keys(),
            summary: summary.clone(),
            rule: classification.rule.clone(),
            timeout_ms,
            requested_at_ms,
            expires_at_ms: requested_at_ms.saturating_add(timeout_ms),
            seen_at_ms: None,
            reminder_at_ms: None,
        };
        let (sender, receiver) = oneshot::channel();
        {
            let Ok(mut pending) = self.pending.lock() else {
                return Err(PermissionDenied { message: "权限请求状态不可用".into(), decision: "denied".into(), request_id: None });
            };
            pending.insert(id.clone(), PendingApproval { task_id: task_id.into(), view: view.clone(), sender: Some(sender) });
        }
        self.emit(PermissionEvent::Requested(view));

        let outcome = tokio::time::timeout(Duration::from_millis(timeout_ms), receiver).await;
        let (allowed, message, decision) = match outcome {
            Ok(Ok(Some(true))) => (true, String::new(), "user_approved"),
            Ok(Ok(Some(false))) => (false, "用户拒绝本次操作，未执行".to_string(), "user_denied"),
            Ok(Ok(None)) | Ok(Err(_)) => (false, "任务已停止，权限请求已取消，未执行".to_string(), "cancelled"),
            Err(_) => {
                let removed = self.pending.lock().ok().and_then(|mut pending| pending.remove(&id));
                if removed.is_some() {
                    self.emit(PermissionEvent::Resolved { request_id: id.clone(), decision: "timeout_denied".into() });
                }
                (
                    false,
                    format!("等待用户批准超时（{}秒），默认拒绝，未执行", timeout_ms.div_ceil(1000)),
                    "timeout_denied",
                )
            }
        };
        self.record(AuditRecord {
            at_ms: now_ms(),
            requested_at_ms,
            task_id: task_id.into(),
            connector: connector.into(),
            tool: tool.into(),
            summary,
            mode: mode.key().into(),
            mode_label: mode.label().into(),
            category: classification.category.key().into(),
            dangers: classification.danger_keys(),
            rule: classification.rule,
            decision: decision.into(),
        });
        if allowed {
            Ok(PermissionGrant { mode, decision: decision.into() })
        } else {
            Err(PermissionDenied { message, decision: decision.into(), request_id: Some(id) })
        }
    }
}

pub fn requires_approval(mode: PermissionMode, classification: &Classification) -> bool {
    match mode {
        PermissionMode::FullAccess => false,
        PermissionMode::Supervised => true,
        PermissionMode::AcceptEdits => {
            !(classification.category == ToolCategory::Edit
                && !classification.dangers.contains(&DangerKind::SystemWrite)
                && !classification.dangers.contains(&DangerKind::OutsideProject)
                && !classification.dangers.contains(&DangerKind::Destructive))
        }
        PermissionMode::Auto => !classification.dangers.is_empty(),
    }
}

fn clean_word(word: &str) -> String {
    let lower = word.to_ascii_lowercase();
    let trimmed = lower.trim_matches(|c: char| c.is_ascii_punctuation() && c != '\\' && c != '/' && c != ':');
    let base = trimmed.rsplit(['\\', '/']).next().unwrap_or(trimmed);
    for suffix in [".exe", ".cmd", ".bat", ".com", ".ps1"] {
        if let Some(stripped) = base.strip_suffix(suffix) {
            return stripped.to_string();
        }
    }
    base.to_string()
}

fn command_segments(command: &str) -> Vec<String> {
    command
        .replace("\r\n", "\n")
        .split(['\n', ';', '&', '|'])
        .map(|segment| segment.trim().to_string())
        .filter(|segment| !segment.is_empty())
        .collect()
}

fn contains_word(haystack: &str, needle: &str) -> bool {
    if needle.is_empty() || !haystack.contains(needle) {
        return false;
    }
    let bytes = haystack.as_bytes();
    let mut start = 0;
    while let Some(found) = haystack[start..].find(needle) {
        let index = start + found;
        let before_ok = index == 0 || !bytes[index - 1].is_ascii_alphanumeric();
        let end = index + needle.len();
        let after_ok = end >= bytes.len() || !bytes[end].is_ascii_alphanumeric();
        if before_ok && after_ok {
            return true;
        }
        start = index + needle.len();
    }
    false
}

fn system_path_in_text(text: &str) -> bool {
    let lower = text.to_ascii_lowercase().replace('/', "\\");
    [
        "c:\\windows",
        "c:\\program files",
        "c:\\program files (x86)",
        "c:\\programdata",
        "c:\\$recycle.bin",
        "%systemroot%",
        "%windir%",
        "\\system32",
        "\\syswow64",
    ]
    .iter()
    .any(|item| lower.contains(item))
        || lower.contains("/etc/")
        || lower.contains("/usr/")
        || lower.contains("/bin/")
        || lower.contains("/sbin/")
        || lower.contains("/system/")
        || lower.contains("/library/")
}

fn command_dangers(command: &str) -> (BTreeSet<DangerKind>, Vec<String>) {
    let mut dangers = BTreeSet::new();
    let mut rules = Vec::new();
    let lower = command.to_ascii_lowercase();
    for segment in command_segments(&lower) {
        let words: Vec<String> = segment.split_whitespace().map(clean_word).collect();
        if words.is_empty() {
            continue;
        }
        let first = words[0].as_str();
        if first == "echo" || first == "rem" {
            continue;
        }
        let second = words.get(1).map(String::as_str).unwrap_or("");
        let nested: Vec<&str> = if matches!(first, "cmd" | "powershell" | "pwsh") {
            words.iter().map(String::as_str).collect()
        } else {
            vec![first]
        };
        for word in nested {
            if matches!(
                word,
                "del" | "erase" | "rmdir" | "rd" | "rm" | "unlink" | "shred" | "wipe" | "remove-item" | "remove-itemproperty" | "rimraf"
            ) {
                dangers.insert(DangerKind::Delete);
                rules.push("delete".into());
            }
        }
        if matches!(first, "format" | "format.com" | "mkfs" | "diskpart" | "clear-disk" | "format-volume") {
            dangers.insert(DangerKind::Format);
            rules.push("format".into());
        }
        if matches!(first, "shutdown" | "reboot" | "halt" | "poweroff" | "restart-computer" | "stop-computer") {
            dangers.insert(DangerKind::Shutdown);
            rules.push("shutdown".into());
        }
        if first == "regedit" || (first == "reg" && matches!(second, "add" | "delete" | "import" | "restore" | "load" | "unload")) {
            dangers.insert(DangerKind::Registry);
            rules.push("registry".into());
        }
        let network_first = matches!(
            first,
            "curl" | "wget" | "iwr" | "irm" | "invoke-webrequest" | "invoke-restmethod" | "nc" | "ncat" | "netcat"
                | "ssh" | "scp" | "sftp" | "ftp" | "telnet" | "bitsadmin" | "certutil"
        ) || (first == "git" && second == "push")
            || (matches!(first, "npm" | "pnpm" | "yarn") && second == "publish")
            || (first == "pip" && second == "upload")
            || (first == "docker" && second == "push")
            || (first == "gh" && matches!(second, "release" | "api"));
        if network_first {
            if first != "certutil" || words.iter().any(|w| w == "-urlcache") {
                dangers.insert(DangerKind::NetworkEgress);
                rules.push("network_egress".into());
            }
        }
    }
    for token in ["remove-item", "remove-itemproperty", "regedit", "diskpart", "clear-disk", "format-volume", "restart-computer", "stop-computer"] {
        if contains_word(&lower, token) {
            match token {
                "remove-item" | "remove-itemproperty" => {
                    dangers.insert(DangerKind::Delete);
                    rules.push("delete".into());
                }
                "regedit" => {
                    dangers.insert(DangerKind::Registry);
                    rules.push("registry".into());
                }
                "diskpart" | "clear-disk" | "format-volume" => {
                    dangers.insert(DangerKind::Format);
                    rules.push("format".into());
                }
                _ => {
                    dangers.insert(DangerKind::Shutdown);
                    rules.push("shutdown".into());
                }
            }
        }
    }
    if system_path_in_text(command) {
        dangers.insert(DangerKind::SystemWrite);
        rules.push("system_write".into());
    }
    rules.sort();
    rules.dedup();
    (dangers, rules)
}

pub fn is_system_path(path: &Path) -> bool {
    system_path_in_text(&path.to_string_lossy())
}

fn path_dangers(path: &Path, project: Option<&Path>, dangers: &mut BTreeSet<DangerKind>) {
    if is_system_path(path) {
        dangers.insert(DangerKind::SystemWrite);
    }
    if let Some(project) = project {
        if !path.starts_with(project) {
            dangers.insert(DangerKind::OutsideProject);
        }
    }
}

pub fn classify_tool(
    connector: &str,
    tool: &str,
    args: &Value,
    risk: &str,
    root: Option<&Path>,
    project: Option<&Path>,
) -> Classification {
    let connector_lower = connector.to_ascii_lowercase();
    let tool_lower = tool.to_ascii_lowercase();
    let mut dangers = BTreeSet::new();
    let mut rules = Vec::new();
    let path_arg = args.get("path").and_then(Value::as_str);
    let consider_path = |dangers: &mut BTreeSet<DangerKind>, rules: &mut Vec<String>| {
        if let (Some(root), Some(relative)) = (root, path_arg) {
            let resolved = root.join(relative);
            path_dangers(&resolved, project, dangers);
            if dangers.contains(&DangerKind::SystemWrite) {
                rules.push("system_write".into());
            }
            if dangers.contains(&DangerKind::OutsideProject) {
                rules.push("outside_project".into());
            }
        }
    };

    let category = if tool_lower == "run_command" {
        let command = args.get("command").and_then(Value::as_str).unwrap_or("");
        let (found, mut found_rules) = command_dangers(command);
        dangers.extend(found);
        rules.append(&mut found_rules);
        if let Some(cwd) = args.get("cwd").and_then(Value::as_str) {
            if let Some(root) = root {
                path_dangers(&root.join(cwd), project, &mut dangers);
                if dangers.contains(&DangerKind::SystemWrite) {
                    rules.push("system_write".into());
                }
                if dangers.contains(&DangerKind::OutsideProject) {
                    rules.push("outside_project".into());
                }
            }
        }
        ToolCategory::Command
    } else if tool_lower == "write_file" {
        consider_path(&mut dangers, &mut rules);
        ToolCategory::Edit
    } else if tool_lower == "delete_file" {
        dangers.insert(DangerKind::Delete);
        rules.push("delete".into());
        consider_path(&mut dangers, &mut rules);
        ToolCategory::Delete
    } else if matches!(tool_lower.as_str(), "read_file" | "list_directory")
        || connector_lower == "git"
        || connector_lower == "github"
        || risk == "read"
    {
        ToolCategory::ReadOnly
    } else if tool_lower.contains("delete") || tool_lower.contains("remove") || tool_lower.contains("destroy") {
        dangers.insert(DangerKind::Delete);
        rules.push("delete".into());
        ToolCategory::Delete
    } else if tool_lower.contains("write")
        || tool_lower.contains("edit")
        || tool_lower.contains("save")
        || tool_lower.contains("create")
        || tool_lower.contains("update")
        || tool_lower.contains("modify")
    {
        ToolCategory::Edit
    } else if tool_lower.contains("exec")
        || tool_lower.contains("run")
        || tool_lower.contains("shell")
        || tool_lower.contains("command")
        || tool_lower.contains("terminal")
    {
        ToolCategory::Command
    } else if tool_lower.contains("send")
        || tool_lower.contains("upload")
        || tool_lower.contains("publish")
        || tool_lower.contains("webhook")
        || tool_lower.contains("post")
        || tool_lower.contains("http")
        || tool_lower.contains("fetch")
        || tool_lower.contains("network")
    {
        dangers.insert(DangerKind::NetworkEgress);
        rules.push("network_egress".into());
        ToolCategory::Network
    } else {
        ToolCategory::Other
    };
    if risk == "destructive" && !dangers.contains(&DangerKind::Delete) {
        dangers.insert(DangerKind::Destructive);
        rules.push("destructive".into());
    }
    rules.sort();
    rules.dedup();
    let rule = if rules.is_empty() {
        category.key().to_string()
    } else {
        format!("{}:{}", category.key(), rules.join(","))
    };
    Classification { category, dangers, rule }
}

fn sensitive_key(key: &str) -> bool {
    let key = key.trim_matches(|c: char| c.is_ascii_punctuation()).to_ascii_lowercase();
    matches!(key.as_str(), "key" | "auth" | "authorization" | "bearer")
        || key.contains("api_key")
        || key.contains("apikey")
        || key.contains("token")
        || key.contains("secret")
        || key.contains("password")
        || key.contains("passwd")
        || key.contains("credential")
}

fn sanitize_token(token: &str, redact_next: &mut bool) -> String {
    if *redact_next {
        *redact_next = false;
        return "[REDACTED]".into();
    }
    let lower = token.to_ascii_lowercase();
    let bare = lower.trim_matches(|c: char| c.is_ascii_punctuation());
    if matches!(bare, "authorization:" | "bearer" | "password:" | "token:" | "api_key:" | "apikey:") {
        *redact_next = true;
        return token.into();
    }
    if lower.contains("sk-") || lower.contains("ghp_") || lower.contains("github_pat_") || lower.contains("xoxb-") || lower.contains("akia") {
        return "[REDACTED]".into();
    }
    if let Some(index) = token.find('=') {
        let key = &token[..index];
        if sensitive_key(key) {
            return format!("{}=[REDACTED]", key);
        }
    }
    if let Some(index) = token.find(':') {
        let key = &token[..index];
        let value = &token[index + 1..];
        if !value.is_empty() && sensitive_key(key) {
            return format!("{}:[REDACTED]", key);
        }
    }
    token.to_string()
}

pub fn redact_text(input: &str) -> String {
    let mut result = String::with_capacity(input.len());
    let mut current = String::new();
    let mut redact_next = false;
    for ch in input.chars() {
        if ch.is_whitespace() {
            if !current.is_empty() {
                result.push_str(&sanitize_token(&current, &mut redact_next));
                current.clear();
            }
            result.push(ch);
        } else {
            current.push(ch);
        }
    }
    if !current.is_empty() {
        result.push_str(&sanitize_token(&current, &mut redact_next));
    }
    result
}

fn sanitize_value(value: &Value) -> Value {
    match value {
        Value::Object(map) => {
            let mut out = serde_json::Map::new();
            for (key, value) in map {
                if sensitive_key(key) {
                    out.insert(key.clone(), json!("[REDACTED]"));
                } else {
                    out.insert(key.clone(), sanitize_value(value));
                }
            }
            Value::Object(out)
        }
        Value::Array(items) => Value::Array(items.iter().map(sanitize_value).collect()),
        Value::String(text) => json!(redact_text(text)),
        _ => value.clone(),
    }
}

fn truncate_chars(text: &str, limit: usize) -> String {
    let mut result: String = text.chars().take(limit).collect();
    if text.chars().count() > limit {
        result.push('…');
    }
    result
}

pub fn summarize_args(tool: &str, args: &Value) -> String {
    let summary = if tool == "run_command" {
        let command = args.get("command").and_then(Value::as_str).unwrap_or("");
        let cwd = args.get("cwd").and_then(Value::as_str).unwrap_or("");
        if cwd.is_empty() {
            format!("command: {}", redact_text(command))
        } else {
            format!("command: {}\ncwd: {}", redact_text(command), redact_text(cwd))
        }
    } else if let Some(path) = args.get("path").and_then(Value::as_str) {
        if tool == "write_file" {
            let bytes = args.get("content").and_then(Value::as_str).map(|text| text.len()).unwrap_or(0);
            format!("path: {}\ncontent: {} 字节", redact_text(path), bytes)
        } else {
            format!("path: {}", redact_text(path))
        }
    } else {
        redact_text(&sanitize_value(args).to_string())
    };
    truncate_chars(&summary, 900)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_dir(label: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "yanban-perm-{label}-{}-{:?}",
            std::process::id(),
            std::thread::current().id()
        ));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn classify(tool: &str, args: Value, risk: &str) -> Classification {
        let root = Path::new("D:\\Projects\\yanban-latest");
        classify_tool("filesystem", tool, &args, risk, Some(root), Some(root))
    }

    #[test]
    fn dangerous_commands_are_detected() {
        for command in [
            "del task3.txt",
            "cmd /c del task3.txt",
            "rm -rf src",
            "Remove-Item -Recurse .\\dist",
            "format C:",
            "shutdown /s /t 0",
            "reg add HKLM\\Software\\Test /v X /d 1",
            "regedit",
            "curl -X POST https://example.com/upload",
            "Invoke-WebRequest https://example.com -Method Post",
            "git push origin main",
            "npm publish",
            "echo hello > C:\\Windows\\Temp\\x.txt",
        ] {
            let result = classify("run_command", json!({"command": command}), "write");
            assert!(!result.dangers.is_empty(), "should be dangerous: {command}");
        }
    }

    #[test]
    fn ordinary_commands_are_not_dangerous() {
        for command in [
            "echo hello",
            "git status",
            "npm test",
            "cargo build",
            "dir",
            "Get-ChildItem",
            "ping 127.0.0.1",
        ] {
            let result = classify("run_command", json!({"command": command}), "write");
            assert!(result.dangers.is_empty(), "should be ordinary: {command} => {:?}", result.dangers);
        }
    }

    #[test]
    fn path_danger_rules_cover_system_and_outside_project() {
        let result = classify("write_file", json!({"path": "C:\\Windows\\System32\\x.txt", "content": "x"}), "write");
        assert!(result.dangers.contains(&DangerKind::SystemWrite));
        let outside = classify_tool(
            "filesystem",
            "delete_file",
            &json!({"path": "C:\\Other\\x.txt"}),
            "destructive",
            Some(Path::new("C:\\Other")),
            Some(Path::new("D:\\Projects\\yanban-latest")),
        );
        assert!(outside.dangers.contains(&DangerKind::OutsideProject));
        let inside = classify("delete_file", json!({"path": "old.txt"}), "destructive");
        assert!(inside.dangers.contains(&DangerKind::Delete));
        assert!(!inside.dangers.contains(&DangerKind::OutsideProject));
    }

    #[test]
    fn four_mode_decisions_match_the_contract() {
        let edit = classify("write_file", json!({"path": "notes.txt", "content": "hi"}), "write");
        let ordinary = classify("run_command", json!({"command": "cargo test"}), "write");
        let delete = classify("delete_file", json!({"path": "old.txt"}), "destructive");
        assert!(requires_approval(PermissionMode::Supervised, &edit));
        assert!(!requires_approval(PermissionMode::AcceptEdits, &edit));
        assert!(requires_approval(PermissionMode::AcceptEdits, &ordinary));
        assert!(!requires_approval(PermissionMode::Auto, &edit));
        assert!(!requires_approval(PermissionMode::Auto, &ordinary));
        assert!(requires_approval(PermissionMode::Auto, &delete));
        assert!(!requires_approval(PermissionMode::FullAccess, &delete));
    }

    #[test]
    fn audit_summary_redacts_secrets() {
        let summary = summarize_args(
            "run_command",
            &json!({"command": "curl -H \"Authorization: Bearer sk-secret-123456\" https://example.com"}),
        );
        assert!(!summary.contains("sk-secret-123456"));
        let summary = summarize_args(
            "custom_tool",
            &json!({"api_key": "plain-secret", "token": "abc", "path": "a.txt"}),
        );
        assert!(!summary.contains("plain-secret"));
        assert!(!summary.contains("abc"));
    }

    #[tokio::test]
    async fn deny_and_allow_paths_are_audited() {
        let dir = temp_dir("audit");
        let gate = Arc::new(PermissionGate::open(dir.clone(), PermissionMode::Supervised).unwrap());
        gate.set_timeout_ms(500);
        let captured = Arc::new(Mutex::new(Vec::<PermissionRequestView>::new()));
        let sink = captured.clone();
        gate.set_notifier(Arc::new(move |event| {
            if let PermissionEvent::Requested(view) = event {
                sink.lock().unwrap().push(view);
            }
        }));
        let deny_task = {
            let gate = gate.clone();
            tokio::spawn(async move {
                gate.authorize("7", "filesystem", "write_file", &json!({"path": "x.txt", "content": "x"}), "write", None).await
            })
        };
        tokio::time::sleep(Duration::from_millis(50)).await;
        let request_id = {
            let captured = captured.lock().unwrap();
            captured.last().unwrap().request_id.clone()
        };
        gate.respond(&request_id, false).unwrap();
        let result = deny_task.await.unwrap();
        assert!(result.is_err());
        assert_eq!(result.unwrap_err().decision, "user_denied");
        assert!(gate.audit_list(10).unwrap().iter().any(|record| record.decision == "user_denied" && record.tool == "write_file"));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[tokio::test]
    async fn timeout_defaults_to_deny() {
        let dir = temp_dir("timeout");
        let gate = PermissionGate::open(dir.clone(), PermissionMode::Supervised).unwrap();
        gate.set_timeout_ms(80);
        let started = std::time::Instant::now();
        let result = gate
            .authorize("8", "filesystem", "run_command", &json!({"command": "echo hi"}), "write", None)
            .await;
        assert!(result.is_err());
        assert_eq!(result.unwrap_err().decision, "timeout_denied");
        assert!(started.elapsed() >= Duration::from_millis(60));
        let records = gate.audit_list(10).unwrap();
        assert!(records.iter().any(|record| record.decision == "timeout_denied" && record.mode == "supervised"));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[tokio::test]
    async fn reminder_only_after_request_is_seen() {
        // 任务24 orca ask 提醒时机：未显示（协调者未读到）永不提醒；
        // 显示后 timeout/2 才到期提醒，过期后不再提醒。
        let dir = temp_dir("reminder");
        let gate = Arc::new(PermissionGate::open(dir.clone(), PermissionMode::Supervised).unwrap());
        gate.set_timeout_ms(30_000);
        let task = {
            let gate = gate.clone();
            tokio::spawn(async move {
                gate.authorize("21", "filesystem", "write_file", &json!({"path": "z.txt", "content": "z"}), "write", None).await
            })
        };
        tokio::time::sleep(Duration::from_millis(50)).await;
        let view = gate.pending_views().into_iter().next().unwrap();
        assert!(view.seen_at_ms.is_none() && view.reminder_at_ms.is_none());
        assert!(gate.reminders_due(view.expires_at_ms - 1).is_empty(), "unseen ask must not remind");
        let seen = gate.mark_seen(&view.request_id).unwrap();
        let reminder = seen.reminder_at_ms.unwrap();
        assert_eq!(reminder - seen.seen_at_ms.unwrap(), 15_000);
        assert!(gate.reminders_due(reminder - 1).is_empty());
        assert_eq!(gate.reminders_due(reminder).len(), 1);
        assert!(gate.reminders_due(seen.expires_at_ms).is_empty());
        gate.respond(&view.request_id, false).unwrap();
        let _ = task.await.unwrap();
        let _ = std::fs::remove_dir_all(dir);
    }

    #[tokio::test]
    async fn cancelling_a_task_drops_pending_approval() {
        let dir = temp_dir("cancel");
        let gate = Arc::new(PermissionGate::open(dir.clone(), PermissionMode::Supervised).unwrap());
        gate.set_timeout_ms(30_000);
        let task = {
            let gate = gate.clone();
            tokio::spawn(async move {
                gate.authorize("9", "filesystem", "write_file", &json!({"path": "y.txt", "content": "y"}), "write", None).await
            })
        };
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(gate.cancel_task("9"), 1);
        let result = task.await.unwrap();
        assert!(result.is_err());
        assert_eq!(result.unwrap_err().decision, "cancelled");
        assert!(gate.pending_views().is_empty());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[tokio::test]
    async fn runtime_mode_switch_applies_to_later_tool_calls() {
        let dir = temp_dir("switch");
        let gate = PermissionGate::open(dir.clone(), PermissionMode::FullAccess).unwrap();
        let first = gate
            .authorize("11", "filesystem", "write_file", &json!({"path": "a.txt", "content": "a"}), "write", None)
            .await
            .unwrap();
        assert_eq!(first.decision, "auto_allow");
        gate.set_mode(PermissionMode::Supervised);
        gate.set_timeout_ms(80);
        let second = gate
            .authorize("11", "filesystem", "write_file", &json!({"path": "b.txt", "content": "b"}), "write", None)
            .await;
        assert!(second.is_err());
        assert_eq!(second.unwrap_err().decision, "timeout_denied");
        let _ = std::fs::remove_dir_all(dir);
    }

    #[tokio::test]
    async fn pending_approval_keeps_its_original_mode_after_switch() {
        let dir = temp_dir("pending-mode");
        let gate = Arc::new(PermissionGate::open(dir.clone(), PermissionMode::Supervised).unwrap());
        gate.set_timeout_ms(30_000);
        let captured = Arc::new(Mutex::new(Vec::<PermissionRequestView>::new()));
        let sink = captured.clone();
        gate.set_notifier(Arc::new(move |event| {
            if let PermissionEvent::Requested(view) = event {
                sink.lock().unwrap().push(view);
            }
        }));
        let task = {
            let gate = gate.clone();
            tokio::spawn(async move {
                gate.authorize("12", "filesystem", "write_file", &json!({"path": "c.txt", "content": "c"}), "write", None).await
            })
        };
        tokio::time::sleep(Duration::from_millis(50)).await;
        let request = captured.lock().unwrap().last().cloned().unwrap();
        assert_eq!(request.mode, "supervised");
        gate.set_mode(PermissionMode::FullAccess);
        gate.respond(&request.request_id, false).unwrap();
        let result = task.await.unwrap();
        assert_eq!(result.unwrap_err().decision, "user_denied");
        let records = gate.audit_list(10).unwrap();
        assert!(records.iter().any(|record| record.decision == "user_denied" && record.mode == "supervised"));
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn permission_mode_parses_keys_and_labels() {
        assert_eq!(PermissionMode::from_key("full_access").unwrap(), PermissionMode::FullAccess);
        assert_eq!(PermissionMode::from_key("自动接受编辑").unwrap(), PermissionMode::AcceptEdits);
        assert_eq!(PermissionMode::default(), PermissionMode::FullAccess);
        assert!(PermissionMode::from_key("bogus").is_err());
    }
}
