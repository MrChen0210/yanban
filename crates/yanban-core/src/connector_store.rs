//! Shared device-local persistence, policy, approvals and bounded execution.
use crate::{connectors::*, mcp, permission::{PermissionGate, PermissionMode}};
use serde::Serialize;
use serde_json::{json, Value};
use std::{
    collections::BTreeMap,
    path::PathBuf,
    sync::{Arc, Mutex},
    time::Duration,
};
use tokio::sync::{Mutex as AsyncMutex, Semaphore};
#[derive(Clone, Serialize)]
pub struct Card {
    #[serde(flatten)]
    pub entry: Entry,
    pub status: Status,
    pub message: String,
    pub config: Option<Config>,
    pub tools: Vec<Tool>,
    pub last_used_at_ms: Option<u64>,
}
#[derive(Serialize)]
pub struct View {
    pub schema_version: u32,
    pub cards: Vec<Card>,
    pub policy: Policy,
    pub traces: Vec<Trace>,
    pub approvals: Vec<Approval>,
    pub project_id: String,
    pub task_id: String,
}
#[derive(Clone, Serialize)]
pub struct Approval {
    pub token: String,
    pub task_id: String,
    pub connector_id: String,
    pub tool: String,
    pub risk: String,
    pub preview: String,
    pub expires_at_ms: u64,
    #[serde(skip)]
    pub args: Value,
    #[serde(skip)]
    pub decision: Option<bool>,
}
#[derive(Clone, Default)]
struct Live {
    status: Option<Status>,
    message: String,
    tools: Vec<Tool>,
}
pub struct ConnectorHub {
    directory: PathBuf,
    pub permissions: Arc<PermissionGate>,
    saved: Mutex<Saved>,
    live: Mutex<BTreeMap<String, Live>>,
    clients: AsyncMutex<BTreeMap<String, Arc<AsyncMutex<mcp::Client>>>>,
    approvals: Mutex<Vec<Approval>>,
    traces: Mutex<Vec<Trace>>,
    reads: Semaphore,
    writes: Semaphore,
}
impl ConnectorHub {
    /// Tests and standalone tools get a full-access gate unless they pass an
    /// explicit one; the desktop shell always uses `open_with_permissions`.
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        let permissions = Arc::new(PermissionGate::open(directory.join("permission-v1"), PermissionMode::FullAccess)?);
        Self::open_with_permissions(directory, permissions)
    }
    pub fn open_with_permissions(directory: PathBuf, permissions: Arc<PermissionGate>) -> Result<Self, String> {
        std::fs::create_dir_all(&directory).map_err(|_| "连接器目录不可写")?;
        let path = directory.join("config.json");
        let saved = if path.exists() {
            let b = std::fs::read(&path).map_err(|_| "连接器配置不可读")?;
            if b.len() > 1024 * 1024 {
                return Err("连接器配置超限".into());
            }
            let s: Saved = serde_json::from_slice(&b).map_err(|_| "连接器配置无效，原文件保留")?;
            if s.schema_version != SCHEMA {
                return Err("连接器版本不支持".into());
            }
            for c in &s.configs {
                c.validate()?;
            }
            s
        } else {
            Saved::default()
        };
        Ok(Self {
            directory,
            permissions,
            saved: Mutex::new(saved),
            live: Mutex::new(BTreeMap::new()),
            clients: AsyncMutex::new(BTreeMap::new()),
            approvals: Mutex::new(vec![]),
            traces: Mutex::new(vec![]),
            reads: Semaphore::new(3),
            writes: Semaphore::new(1),
        })
    }
    fn lock(&self) -> Result<std::sync::MutexGuard<'_, Saved>, String> {
        self.saved.lock().map_err(|_| "连接器状态不可用".into())
    }
    fn persist(&self, s: &Saved) -> Result<(), String> {
        let b = serde_json::to_vec_pretty(s).map_err(|_| "配置编码失败")?;
        let tmp = self.directory.join("config.tmp");
        std::fs::write(&tmp, b).map_err(|_| "配置写入失败")?;
        std::fs::rename(tmp, self.directory.join("config.json")).map_err(|_| "配置提交失败".into())
    }
    pub fn config(&self, id: &str) -> Result<Config, String> {
        self.lock()?
            .configs
            .iter()
            .find(|c| c.id == id)
            .cloned()
            .ok_or("未配置，请先连接并配置".into())
    }
    pub async fn save(&self, c: Config) -> Result<(), String> {
        c.validate()?;
        let shield = crate::agent_shield::scan_connector_config(&c);
        if shield.verdict == "block" {
            return Err(crate::agent_shield::message(&shield));
        }
        self.disconnect(&c.id).await?;
        let mut s = self.lock()?;
        let mut next = s.clone();
        next.configs.retain(|v| v.id != c.id);
        if next.configs.len() >= 64 {
            return Err("连接器最多64项".into());
        }
        let id = c.id.clone();
        next.configs.push(c);
        self.persist(&next)?;
        *s = next;
        drop(s);
        self.set_live(
            &id,
            Status::PendingAuth,
            "配置已保存，连接前需实际验证",
            None,
        );
        Ok(())
    }
    pub async fn delete(&self, id: &str) -> Result<(), String> {
        if !valid_id(id) {
            return Err("连接器 ID 无效".into());
        }
        self.disconnect(id).await?;
        let mut s = self.lock()?;
        let mut next = s.clone();
        next.configs.retain(|c| c.id != id);
        next.policy.global.remove(id);
        for map in next
            .policy
            .projects
            .values_mut()
            .chain(next.policy.tasks.values_mut())
        {
            map.remove(id);
        }
        next.last_used.remove(id);
        self.persist(&next)?;
        *s = next;
        drop(s);
        self.live.lock().map_err(|_| "状态锁")?.remove(id);
        let p = self.directory.join(format!("{id}.vault"));
        if p.exists() {
            std::fs::remove_file(p).map_err(|_| "无法删除安全凭据")?;
        }
        Ok(())
    }
    pub async fn disconnect(&self, id: &str) -> Result<(), String> {
        if !valid_id(id) {
            return Err("连接器 ID 无效".into());
        }
        self.clients.lock().await.remove(id);
        self.set_live(id, Status::Disabled, "连接已断开；重新连接会再次验证", None);
        if let Ok(mut a) = self.approvals.lock() {
            for p in a.iter_mut().filter(|p| p.connector_id == id) {
                p.decision = Some(false);
            }
        }
        Ok(())
    }
    fn set_live(&self, id: &str, status: Status, message: &str, tools: Option<Vec<Tool>>) {
        if let Ok(mut live) = self.live.lock() {
            let l = live.entry(id.into()).or_default();
            l.status = Some(status);
            l.message = message.into();
            if let Some(t) = tools {
                l.tools = t;
            }
        }
    }
    pub fn view(&self, project: &str, task: &str) -> Result<View, String> {
        let s = self.lock()?;
        let live = self.live.lock().map_err(|_| "状态锁")?;
        let mut entries = catalog();
        for c in &s.configs {
            if !entries.iter().any(|e| e.id == c.id) {
                entries.push(Entry {
                    id: c.id.clone(),
                    name: c.name.clone(),
                    category: "自定义".into(),
                    description: "自定义 MCP 服务器".into(),
                    official_url: String::new(),
                    guide: "请先确认服务来源、权限及参数。未标只读的工具逐次确认。".into(),
                    api_status: "由用户提供 MCP 服务；测试成功才记已连接".into(),
                    available: true,
                    readiness: "byo_mcp".into(),
                });
            }
        }
        let cards = entries
            .into_iter()
            .map(|entry| {
                let c = s.configs.iter().find(|c| c.id == entry.id).cloned();
                let l = live.get(&entry.id).cloned().unwrap_or_default();
                // 真实状态：优先体现不可用/待接入；其次作用域停用；再次连接实测状态；
                // 最后按配置推断默认态（GitHub 无凭据显式标记「受限」，绝不伪造已连接）。
                let (status, message) = if !entry.available || entry.readiness == "unavailable" {
                    (
                        Status::Unavailable,
                        if entry.api_status.contains("暂未支持") {
                            entry.api_status.clone()
                        } else {
                            live_message(&l).unwrap_or_else(|| entry.api_status.clone())
                        },
                    )
                } else if entry.readiness == "pending_integration" && c.is_none() {
                    (
                        Status::PendingIntegration,
                        live_message(&l).unwrap_or_else(|| {
                            "待接入：需官方应用授权（OAuth/IMAP）或已获准的 MCP 地址；研伴尚未内置该平台接入，暂不能读取数据，不伪造连接。"
                                .into()
                        }),
                    )
                } else if !s.policy.enabled(&entry.id, None, project, task) {
                    (Status::Disabled, "已在当前作用范围停用".into())
                } else if let Some(status) = l.status {
                    (status, l.message.clone())
                } else if let Some(cfg) = &c {
                    if entry.id == "github" && cfg.auth_ref.is_none() && !cfg.public_only {
                        (
                            Status::Blocked,
                            "受限：GitHub 未配置只读凭据。请保存细粒度只读 Token，或启用公开只读模式后测试连接；未授权前不访问数据。"
                                .into(),
                        )
                    } else {
                        (Status::PendingAuth, "配置已保存，连接前需实际验证".into())
                    }
                } else if entry.id == "github" {
                    (
                        Status::Blocked,
                        "受限：GitHub 未配置只读凭据（无 Token 且未开公开只读模式）。可保存只读 Token，或启用公开只读模式后测试连接。"
                            .into(),
                    )
                } else {
                    (Status::Unconfigured, "未配置：连接并配置后才可使用".into())
                };
                // 只有真正连通后才展示工具；未连接不预置任何工具，避免「假可用」。
                let tools = if status != Status::Connected {
                    vec![]
                } else if !l.tools.is_empty() {
                    l.tools.clone()
                } else {
                    match entry.id.as_str() {
                        "filesystem" => local_tools(),
                        "github" => github_tools(),
                        "git" => git_tools(),
                        _ => vec![],
                    }
                };
                Card {
                    last_used_at_ms: s.last_used.get(&entry.id).copied(),
                    entry,
                    status,
                    message,
                    config: c,
                    tools,
                }
            })
            .collect();
        Ok(View {
            schema_version: SCHEMA,
            cards,
            policy: s.policy.clone(),
            traces: self.traces.lock().map_err(|_| "审计锁")?.clone(),
            approvals: self
                .approvals
                .lock()
                .map_err(|_| "授权锁")?
                .iter()
                .filter(|a| a.decision.is_none() && a.expires_at_ms > now())
                .cloned()
                .collect(),
            project_id: project.into(),
            task_id: task.into(),
        })
    }
    pub fn policy(
        &self,
        scope: &str,
        key: &str,
        id: &str,
        tool: Option<String>,
        enabled: Option<bool>,
    ) -> Result<(), String> {
        let mut s = self.lock()?;
        let mut next = s.clone();
        next.policy.set(scope, key, id, tool, enabled)?;
        self.persist(&next)?;
        *s = next;
        Ok(())
    }
    pub async fn connect(&self, id: &str) -> Result<String, String> {
        let entry = catalog().into_iter().find(|e| e.id == id);
        if entry.as_ref().is_some_and(|e| !e.available || e.readiness == "unavailable") {
            self.set_live(id, Status::Unavailable, "当前无可用官方接入资格/接口", None);
            return Err("此服务当前不可用，请查看接入指引".into());
        }
        // 腾讯文档/QQ 邮箱/网易邮箱等 P0：研伴未内置官方接入，无用户自有 MCP 配置时明确「待接入」，不伪造连接。
        if entry.as_ref().is_some_and(|e| e.readiness == "pending_integration")
            && self.lock()?.configs.iter().all(|c| c.id != id)
        {
            self.set_live(
                id,
                Status::PendingIntegration,
                "待接入：需官方应用授权或已获准的 MCP 地址；研伴尚未内置该平台接入，未伪造连接。",
                None,
            );
            return Err("该平台待接入：研伴尚未内置腾讯文档/QQ 邮箱/网易邮箱官方接入，请查看接入指引；如已有已获准的 MCP 服务，可在配置中填入地址后测试。".into());
        }
        let c = self.config(id)?;
        let shield = crate::agent_shield::scan_connector_config(&c);
        if shield.verdict == "block" {
            self.set_live(id, Status::Blocked, &crate::agent_shield::message(&shield), None);
            return Err(crate::agent_shield::message(&shield));
        }
        self.set_live(id, Status::Connecting, "正在握手并发现真实工具", None);
        let result =
            tokio::time::timeout(Duration::from_millis(c.timeout_ms), self.connect_inner(&c))
                .await
                .unwrap_or(Err("连接超时；可重试".into()));
        match result {
            Ok((client, tools, message)) => {
                if let Some(client) = client {
                    self.clients
                        .lock()
                        .await
                        .insert(id.into(), Arc::new(AsyncMutex::new(client)));
                }
                self.set_live(id, Status::Connected, &message, Some(tools));
                Ok(message)
            }
            Err(e) => {
                self.clients.lock().await.remove(id);
                // 依据真实错误归类状态：GitHub 缺凭据→受限；令牌失效→未登录；Git 未安装→未安装；其余缺配置→待授权；否则错误。
                let status = if id == "github"
                    && (e.contains("未配置") || e.contains("凭据"))
                    && !e.contains("401")
                    && !e.contains("授权失效")
                {
                    Status::Blocked
                } else if id == "github" && (e.contains("401") || e.contains("授权失效") || e.contains("权限不足")) {
                    Status::NotLoggedIn
                } else if e.contains("Git 命令不可用") || e.contains("Git 安装") {
                    Status::NotInstalled
                } else if e.contains("未配置") || e.contains("引用") {
                    Status::PendingAuth
                } else {
                    Status::Error
                };
                self.set_live(id, status, &e, None);
                Err(e)
            }
        }
    }
    async fn connect_inner(
        &self,
        c: &Config,
    ) -> Result<(Option<mcp::Client>, Vec<Tool>, String), String> {
        if c.transport == "github" {
            let token = self.token(c)?;
            if token.is_none() && !c.public_only {
                return Err("GitHub 未配置：请保存安全凭据或明确选择公开只读模式".into());
            }
            mcp::github_get(
                if c.public_only {
                    "repos/rust-lang/rust"
                } else {
                    "user"
                },
                token.as_deref(),
            )
            .await?;
            return Ok((
                None,
                github_tools(),
                if c.public_only {
                    if token.is_some(){"公开只读已验证；使用安全凭据配额，未授权写入"}else{"公开只读已验证；未授权私有仓库，受匿名限流"}
                } else {
                    "GitHub 身份已通过官方 API 验证；工具只读"
                }
                .into(),
            ));
        }
        if c.transport == "builtin" {
            std::fs::read_dir(&c.root).map_err(|_| "工作文件夹不可读")?;
            #[cfg(target_os = "android")]
            return Ok((
                None,
                local_tools(),
                "Rust 内置 MCP 已握手（设备工作目录）".into(),
            ));
            #[cfg(not(target_os = "android"))]
            {
                let mut cc = c.clone();
                cc.transport = "stdio".into();
                cc.command = std::env::current_exe()
                    .map_err(|_| "应用路径不可用")?
                    .to_string_lossy()
                    .into();
                cc.args = vec!["--mcp-filesystem".into(), c.root.clone()];
                let (client, tools) = mcp::Client::connect(&cc, &[], None).await?;
                return Ok((
                    Some(client),
                    tools,
                    "MCP stdio 握手、tools/list 与工作文件夹探测成功".into(),
                ));
            }
        }
        if c.transport == "git" {
            std::fs::metadata(&c.root).map_err(|_| "Git 工作树不可读")?;
            let probe = crate::mcp::git_probe(std::path::Path::new(&c.root)).await?;
            return Ok((None, git_tools(), probe));
        }
        let env = c
            .env_refs
            .iter()
            .map(|(k, r)| Ok((k.clone(), self.resolve(r)?)))
            .collect::<Result<Vec<_>, String>>()?;
        let (client, tools) = mcp::Client::connect(c, &env, self.token(c)?).await?;
        Ok((Some(client), tools, "MCP 握手与工具发现成功".into()))
    }
    fn token(&self, c: &Config) -> Result<Option<String>, String> {
        if c.public_only {
            return Ok(None);
        }
        c.auth_ref.as_ref().map(|r| self.resolve(r)).transpose()
    }
    pub fn resolve(&self, r: &str) -> Result<String, String> {
        if let Some(n) = r.strip_prefix("env:") {
            return std::env::var(n)
                .ok()
                .filter(|s| !s.is_empty())
                .ok_or("安全引用未配置（环境变量）".into());
        }
        if let Some(id) = r.strip_prefix("vault:") {
            if !valid_id(id){return Err("无效凭据引用".into());}
            let b = std::fs::read(self.directory.join(format!("{id}.vault")))
                .map_err(|_| "安全引用未配置（凭据库）")?;
            return unprotect(&b);
        }
        Err("无效安全引用".into())
    }
    pub fn save_secret(&self, id: &str, secret: &str) -> Result<String, String> {
        if !valid_id(id)
            || secret.is_empty()
            || secret.len() > 16384
            || secret.contains(['\r', '\n'])
        {
            return Err("凭据格式无效".into());
        }
        let b = protect(secret.as_bytes())?;
        let path=self.directory.join(format!("{id}.vault"));
        let temp=self.directory.join(format!("{id}.vault.tmp"));
        std::fs::write(&temp,b).map_err(|_| "安全凭据保存失败")?;
        #[cfg(windows)]
        {use std::os::windows::ffi::OsStrExt;
         #[link(name="kernel32")]extern "system"{fn MoveFileExW(a:*const u16,b:*const u16,flags:u32)->i32;}
         let a=temp.as_os_str().encode_wide().chain(Some(0)).collect::<Vec<_>>();let b=path.as_os_str().encode_wide().chain(Some(0)).collect::<Vec<_>>();
         if unsafe{MoveFileExW(a.as_ptr(),b.as_ptr(),1|8)}==0{let _=std::fs::remove_file(&temp);return Err("安全凭据提交失败".into());}}
        #[cfg(not(windows))]std::fs::rename(&temp,&path).map_err(|_|"安全凭据提交失败")?;
        Ok(format!("vault:{id}"))
    }
    pub fn tools(&self, ids: &[String], project: &str, task: &str) -> Vec<(String, Tool)> {
        let Ok(v) = self.view(project, task) else {
            return vec![];
        };
        v.cards
            .into_iter()
            .filter(|c| c.status == Status::Connected && ids.contains(&c.entry.id))
            .flat_map(|c| {
                let id = c.entry.id;
                c.tools
                    .into_iter()
                    .filter(|t| v.policy.enabled(&id, Some(&t.name), project, task))
                    .map(|t| (id.clone(), t))
                    .collect::<Vec<_>>()
            })
            .collect()
    }
    pub fn revoke_task(&self, task: &str) {
        self.permissions.cancel_task(task);
        if let Ok(mut all) = self.approvals.lock() {
            for a in all.iter_mut().filter(|a| a.task_id == task) {
                a.decision = Some(false);
            }
        }
    }
    pub fn approve(&self, token: &str, allow: bool) -> Result<(), String> {
        let mut a = self.approvals.lock().map_err(|_| "授权状态不可用")?;
        let a = a
            .iter_mut()
            .find(|a| a.token == token && a.decision.is_none() && a.expires_at_ms > now())
            .ok_or("本次确认已使用或过期")?;
        a.decision = Some(allow);
        Ok(())
    }
    pub fn request_approval(
        &self,
        id: &str,
        tool: &str,
        args: Value,
        task: &str,
        risk: &str,
    ) -> Result<Approval, String> {
        let mut random = [0u8; 24];
        getrandom::fill(&mut random).map_err(|_| "随机数不可用")?;
        let token = random
            .iter()
            .map(|b| format!("{b:02x}"))
            .collect::<String>();
        let a = Approval {
            token,
            task_id: task.into(),
            connector_id: id.into(),
            tool: tool.into(),
            risk: risk.into(),
            preview: format!(
                "{}；参数 SHA256 {}；目标 {}",
                if risk == "write" {
                    "本次写操作"
                } else {
                    "本次破坏性操作（可能不可恢复）"
                },
                crate::skills::hash(args.to_string().as_bytes()),
                args["path"]
                    .as_str()
                    .filter(|s| !looks_secret(s))
                    .unwrap_or("外部服务：完整参数仅保留内存")
            ),
            expires_at_ms: now() + 60000,
            args,
            decision: None,
        };
        let mut all = self.approvals.lock().map_err(|_| "授权锁")?;
        all.retain(|a| a.expires_at_ms > now());
        if all.len() >= 32 {
            return Err("待确认操作过多".into());
        }
        all.push(a.clone());
        Ok(a)
    }
    pub async fn call(
        &self,
        id: &str,
        tool: &str,
        args: Value,
        project: &str,
        task: &str,
        call_id: &str,
        approval: Option<&str>,
    ) -> Result<Value, String> {
        self.call_internal(id, tool, args, project, task, call_id, approval, false).await
    }
    #[allow(clippy::too_many_arguments)]
    async fn call_internal(
        &self,
        id: &str,
        tool: &str,
        args: Value,
        project: &str,
        task: &str,
        call_id: &str,
        approval: Option<&str>,
        permission_approved: bool,
    ) -> Result<Value, String> {
        let t = self
            .tools(&[id.into()], project, task)
            .into_iter()
            .find(|(_, t)| t.name == tool)
            .ok_or("连接器未连接、已停用或工具未启用")?
            .1;
        validate_args(&t, &args)?;
        if !permission_approved && t.risk() != "read" {
            let token = approval.ok_or("写与破坏性操作必须分别确认本次调用")?;
            let mut all = self.approvals.lock().map_err(|_| "授权锁")?;
            let pos = all
                .iter()
                .position(|a| {
                    a.token == token
                        && a.connector_id == id
                        && a.tool == tool
                        && a.task_id == task
                        && a.args == args
                        && a.decision == Some(true)
                        && a.expires_at_ms > now()
                })
                .ok_or("确认无效、已用、过期或参数不匹配")?;
            all.remove(pos);
        }
        let cfg = self.config(id)?;
        let start = std::time::Instant::now();
        let result = tokio::time::timeout(Duration::from_millis(cfg.timeout_ms), async {
            let _read = if t.risk() == "read" {
                Some(self.reads.acquire().await.map_err(|_| "读取调度关闭")?)
            } else {
                None
            };
            let _write = if t.risk() != "read" {
                Some(self.writes.acquire().await.map_err(|_| "写调度关闭")?)
            } else {
                None
            };
            if !self
                .tools(&[id.into()], project, task)
                .iter()
                .any(|(_, t)| t.name == tool)
            {
                return Err("执行前策略已变更，拒绝调用".into());
            }
            if cfg.transport == "builtin" && tool == "run_command" {
                let command = args.get("command").and_then(Value::as_str).ok_or("command 必须是字符串")?.to_string();
                let cwd = args.get("cwd").and_then(Value::as_str).map(str::to_string);
                return mcp::run_command_async(std::path::Path::new(&cfg.root), &command, cwd.as_deref()).await;
            }
            if cfg.transport == "github" {
                return mcp::github_call(tool, &args, self.token(&cfg)?.as_deref()).await;
            }
            if cfg.transport == "git" {
                return mcp::git_call(std::path::Path::new(&cfg.root), tool, &args).await;
            }
            #[cfg(target_os = "android")]
            if cfg.transport == "builtin" {
                return mcp::local_call(std::path::Path::new(&cfg.root), tool, &args);
            }
            let client = self
                .clients
                .lock()
                .await
                .get(id)
                .cloned()
                .ok_or("MCP 已断开，请重新连接")?;
            let result = client
                .lock()
                .await
                .request("tools/call", json!({"name":tool,"arguments":args}))
                .await;
            result
        })
        .await
        .unwrap_or(Err("工具调用超时；连接已丢弃，可测试连接后重试".into()));
        let result = result.map(|v| self.redact(&cfg, v));
        let raw = result.as_ref().map(|v| v.to_string()).unwrap_or_default();
        let trace = Trace {
            task_id: task.into(),
            call_id: call_id.into(),
            connector_id: id.into(),
            tool: tool.into(),
            status: if result.as_ref().is_ok_and(|v| v["isError"] != true) {
                "ok"
            } else {
                "error"
            }
            .into(),
            elapsed_ms: start.elapsed().as_millis() as u64,
            result_bytes: raw.len(),
            result_sha256: crate::skills::hash(raw.as_bytes()),
            at_ms: now(),
        };
        self.record(trace);
        if result.is_err() {
            self.clients.lock().await.remove(id);
            self.set_live(id, Status::Error, "调用失败/超时；测试连接可恢复", None);
        } else {
            let mut s = self.lock()?;
            s.last_used.insert(id.into(), now());
            self.persist(&s)?;
        }
        result
    }
    fn redact(&self, c: &Config, v: Value) -> Value {
        let mut text = v.to_string();
        for r in c.env_refs.values().chain(c.auth_ref.iter()) {
            if let Ok(secret) = self.resolve(r) {
                if secret.len() >= 4 {
                    text = text.replace(&secret, "[REDACTED]");
                }
            }
        }
        serde_json::from_str(&text).unwrap_or(
            json!({"isError":true,"content":[{"type":"text","text":"结果包含敏感数据，已隐藏"}]}),
        )
    }
    fn record(&self, t: Trace) {
        if let Ok(mut all) = self.traces.lock() {
            all.push(t.clone());
            if all.len() > 100 {
                all.remove(0);
            }
        }
        if let Ok(mut f) = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(self.directory.join("tool-audit.jsonl"))
        {
            use std::io::Write;
            let _ = writeln!(f, "{}", serde_json::to_string(&t).unwrap_or_default());
        }
    }
    pub async fn model_call(
        &self,
        id: &str,
        tool: &str,
        args: Value,
        project: &str,
        task: &str,
        call_id: &str,
    ) -> Value {
        let found = self
            .tools(&[id.into()], project, task)
            .into_iter()
            .find(|(_, t)| t.name == tool);
        let risk = found.as_ref().map(|(_, t)| t.risk().to_string()).unwrap_or("read".into());
        let root = self.config(id).ok().map(|config| PathBuf::from(config.root));
        let allowed = self
            .permissions
            .authorize(task, id, tool, &args, &risk, root.as_deref())
            .await;
        if let Err(denied) = allowed {
            return json!({"isError":true,"content":[{"type":"text","text":denied.message}],"permission_denied":true});
        }
        match self
            .call_internal(id, tool, args, project, task, call_id, None, true)
            .await
        {
            Ok(v) => v,
            Err(e) => json!({"isError":true,"content":[{"type":"text","text":e}]}),
        }
    }
}
pub fn validate_args(t: &Tool, args: &Value) -> Result<(), String> {
    let o = args.as_object().ok_or("工具参数必须是对象")?;
    if args.to_string().len() > 160 * 1024 {
        return Err("工具参数超限".into());
    }
    if let Some(r) = t.input_schema["required"].as_array() {
        for k in r.iter().filter_map(Value::as_str) {
            if !o.contains_key(k) {
                return Err("缺少必需工具参数".into());
            }
        }
    }
    for (k, v) in o {
        let schema = &t.input_schema["properties"][k];
        if schema.is_null() && t.input_schema["additionalProperties"] == false {
            return Err("未知工具参数".into());
        }
        let ok = match schema["type"].as_str() {
            Some("string") => v.is_string(),
            Some("integer") => v.is_i64() || v.is_u64(),
            Some("boolean") => v.is_boolean(),
            Some("object") => v.is_object(),
            Some("array") => v.is_array(),
            _ => true,
        };
        if !ok {
            return Err("工具参数类型不匹配".into());
        }
    }
    Ok(())
}
pub fn now() -> u64 {
    crate::ecosystem_store::now_ms()
}
/// 实测状态附带的消息（若为空则无），供目录卡状态推导复用。
fn live_message(l: &Live) -> Option<String> {
    if l.message.trim().is_empty() {
        None
    } else {
        Some(l.message.clone())
    }
}
#[cfg(windows)]
fn protect(b: &[u8]) -> Result<Vec<u8>, String> {
    dpapi(b, false)
}
#[cfg(windows)]
fn unprotect(b: &[u8]) -> Result<String, String> {
    String::from_utf8(dpapi(b, true)?).map_err(|_| "安全凭据解码失败".into())
}
#[cfg(not(windows))]
fn protect(_b: &[u8]) -> Result<Vec<u8>, String> {
    Err("此平台请使用系统安全存储引用".into())
}
#[cfg(not(windows))]
fn unprotect(_b: &[u8]) -> Result<String, String> {
    Err("此平台使用系统安全存储引用".into())
}
#[cfg(windows)]
fn dpapi(b: &[u8], decrypt: bool) -> Result<Vec<u8>, String> {
    #[repr(C)]
    struct Blob {
        len: u32,
        data: *mut u8,
    }
    #[link(name = "crypt32")]
    unsafe extern "system" {
        fn CryptProtectData(
            i: *const Blob,
            d: *const u16,
            e: *const Blob,
            r: *mut u8,
            p: *mut u8,
            f: u32,
            o: *mut Blob,
        ) -> i32;
        fn CryptUnprotectData(
            i: *const Blob,
            d: *mut *mut u16,
            e: *const Blob,
            r: *mut u8,
            p: *mut u8,
            f: u32,
            o: *mut Blob,
        ) -> i32;
    }
    #[link(name = "kernel32")]
    unsafe extern "system" {
        fn LocalFree(p: *mut u8) -> *mut u8;
    }
    let input = Blob {
        len: b.len() as u32,
        data: b.as_ptr() as *mut u8,
    };
    let mut output = Blob {
        len: 0,
        data: std::ptr::null_mut(),
    };
    unsafe {
        let ok = if decrypt {
            CryptUnprotectData(
                &input,
                std::ptr::null_mut(),
                std::ptr::null(),
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                1,
                &mut output,
            )
        } else {
            CryptProtectData(
                &input,
                std::ptr::null(),
                std::ptr::null(),
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                1,
                &mut output,
            )
        };
        if ok == 0 {
            return Err("Windows 系统凭据加解密失败".into());
        }
        let out = std::slice::from_raw_parts(output.data, output.len as usize).to_vec();
        LocalFree(output.data);
        Ok(out)
    }
}
