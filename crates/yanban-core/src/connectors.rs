//! Independent connector contracts. Service names identify interoperable APIs; no vendor UI code.
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::BTreeMap;

pub const SCHEMA: u32 = 1;
pub const PROTOCOL: &str = "2025-11-25";
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Status {
    Unconfigured,
    PendingAuth,
    Connecting,
    Connected,
    Disabled,
    Unavailable,
    NotInstalled,
    NotLoggedIn,
    Blocked,
    PendingIntegration,
    Unknown,
    Error,
}
impl Status {
    pub fn label(&self) -> &str {
        match self {
            Self::Unconfigured => "未配置",
            Self::PendingAuth => "待授权",
            Self::Connecting => "连接中",
            Self::Connected => "已连接",
            Self::Disabled => "已停用",
            Self::Unavailable => "不可用",
            Self::NotInstalled => "未安装",
            Self::NotLoggedIn => "未登录",
            Self::Blocked => "受限",
            Self::PendingIntegration => "待接入",
            Self::Unknown => "未知",
            Self::Error => "错误",
        }
    }
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Entry {
    pub id: String,
    pub name: String,
    pub category: String,
    pub description: String,
    pub official_url: String,
    pub guide: String,
    pub api_status: String,
    pub available: bool,
    /// 接入就绪度：ready（内置适配器）/ byo_mcp（用户自带官方 MCP）/ pending_integration（待接入）/ unavailable（无可用官方接口）。
    pub readiness: String,
}
pub fn catalog() -> Vec<Entry> {
    [
      ("tencent-docs","腾讯文档","办公","在线文档与表格","https://docs.qq.com/open/","官方开放生态与 OAuth；需要开发者应用及用户授权。研伴尚未内置腾讯文档官方接入（无应用资格/OAuth 回调），暂为「待接入」；可配置已获准的 MCP 地址，使用本机安全引用。","官方开放生态已核实；待接入：无应用/授权，未内置读取用户文档",true,"pending_integration"),
      ("qq-mail","QQ 邮箱","办公","邮件读取、搜索与整理","https://wx.mail.qq.com/","WorkBuddy 官方列有此条目，其扫码授权属于 WorkBuddy 应用，研伴不能复用。需本应用官方接入资格或自有 MCP 邮件服务；未授权前不读取邮件，暂为「待接入」。","官方邮箱服务存在；待接入：研伴尚无应用 OAuth 资格，默认未配置",true,"pending_integration"),
      ("netease-mail","网易邮箱","办公","邮件搜索与整理","https://mail.163.com/","当前不内置网易邮箱 OAuth/IMAP 凭据。研伴尚未内置官方接入，暂为「待接入」；可使用组织审核的 MCP 邮件服务与本机安全凭据引用，连接状态以实际握手和工具发现为准。","待接入：无内置 OAuth/IMAP；未握手保持未配置",true,"pending_integration"),
      ("xiaodou-mcp","小豆 MCP","资料库","其他资料库配对入口","","服务地址和授权由用户或组织提供。研伴只保存安全引用，连接状态以真实握手和工具发现为准。","目录项已加入；未提供地址时保持未配置",true,"byo_mcp"),
      ("lexiang","腾讯乐享","办公","企业知识库检索","https://lexiangla.com/","需企业知识库账号、租户权限及官方 MCP/应用授权；使用组织提供的地址和安全引用。无账号时不连接。","WorkBuddy 官方连接器目录已核实；需企业授权",true,"byo_mcp"),
      ("tapd","TAPD","办公","项目需求、缺陷与任务查询","https://www.tapd.cn/help/view#1120003271001000002","需 TAPD 企业管理员开通 API 账号及权限。接入企业提供的 MCP 服务，凭据通过环境变量引用，不复用 WorkBuddy 授权。","官方开放 API 入口及 WorkBuddy 目录条目已核实；需企业账号",true,"byo_mcp"),
      ("tencent-drive","腾讯网盘","办公","云端文件与团队资料","https://pan.tencent.com/","需确认具体网盘产品的企业账号、应用资格与官方接口。当前没有研伴可用的授权服务，不模拟扫码登录。","WorkBuddy 目录存在此条目；本应用无可验证授权服务，不可用",false,"unavailable"),
      ("tencent-meeting","腾讯会议","办公","会议、录制与纪要","https://meeting.tencent.com/","官方 Skill/开放平台需个人 Token 或企业应用授权；将授权 MCP 地址及环境变量引用填入配置。","官方授权接入说明已核实；无个人/企业资格不连接",true,"byo_mcp"),
      ("wecom","企业微信","办公","企业应用与群机器人","https://developer.work.weixin.qq.com/document/path/90664","管理员创建企业应用或群机器人，按官方权限接入 MCP。Webhook URL 是密钥，必须放入安全引用，禁止粘贴到地址字段。发送消息逐次确认。","官方应用/机器人 API 已核实；需管理员或群资格",true,"byo_mcp"),
      ("qq","QQ","沟通","QQ 开放平台机器人","https://q.qq.com/wiki/","仅官方审核的机器人应用与授权场景；不提供个人 QQ 聊天记录或模拟登录。当前没有合格应用，标记不可用。","机器人开放平台存在；当前无应用资格，不支持个人聊天读取",false,"unavailable"),
      ("yuanbao","腾讯元宝","办公","腾讯元宝账号能力","https://yuanbao.tencent.com/","本次公开资料未核实可供第三方通用调用的元宝账号 API。不可用；不使用逆向接口、Cookie 或模拟登录。混元 API 与元宝账号不是同一服务。","未核实通用官方账号 API；不可用",false,"unavailable"),
      ("tencent-cloud","腾讯云","云服务","云 API 与官方 MCP 生态","https://cloud.tencent.com/document/product/1278","为子账号授予最小只读 CAM 权限，配置官方/自有 MCP 服务，SecretId/SecretKey 仅以环境变量引用传递；创建/删除云资源需分别确认。","官方云 API 3.0 已核实；需要 CAM 账号及服务权限",true,"byo_mcp"),
      ("filesystem","本地文件","本地","工作文件夹内列目录、读文件；写入与删除分别确认","https://modelcontextprotocol.io/specification/2025-11-25/server/tools","选择工作文件夹后测试连接。路径、链接和敏感文件均经 Rust 沙箱校验；模型只能调用已启用的工具。","内置 Rust MCP 服务，无需账号",true,"ready"),
      ("git","Git","开发","读取本机仓库与多分支信息（只读，本地 Git 卡与 GitHub 卡分开）","https://git-scm.com/docs","选择本机 Git 工作树后进行真实探测：真实检测仓库、当前分支与工作区状态。仅提供只读分支/当前分支/工作区状态工具，未连接时不显示工具，不提供 push 等破坏性操作。","本机 Git 连接器；状态与分支来自实际探测",true,"ready"),
      ("github","GitHub","开发","仓库、Issue、PR 只读查询（远端，与本地 Git 卡分开）","https://docs.github.com/en/rest","可保存细粒度只读 Token（系统加密，不回显），或按 GitHub 官方 OAuth 应用流程获取授权。无凭据时显示「受限」：启用公开只读模式仅访问公共仓库，不能访问私有数据。","官方 REST API；独立 Rust 只读适配，参考 github/github-mcp-server（MIT）；无凭据标记受限",true,"ready"),
    ].into_iter().map(|(id,name,category,description,official_url,guide,api_status,available,readiness)|Entry{id:id.into(),name:name.into(),category:category.into(),description:description.into(),official_url:official_url.into(),guide:guide.into(),api_status:api_status.into(),available,readiness:readiness.into()}).collect()
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Config {
    pub id: String,
    pub name: String,
    pub transport: String,
    #[serde(default)]
    pub command: String,
    #[serde(default)]
    pub args: Vec<String>,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub env_refs: BTreeMap<String, String>,
    #[serde(default)]
    pub auth_ref: Option<String>,
    #[serde(default)]
    pub root: String,
    #[serde(default)]
    pub public_only: bool,
    #[serde(default = "default_timeout")]
    pub timeout_ms: u64,
}
fn default_timeout() -> u64 {
    15_000
}
impl Config {
    pub fn builtin(id: &str) -> Self {
        Self {
            id: id.into(),
            name: catalog()
                .iter()
                .find(|e| e.id == id)
                .map(|e| e.name.clone())
                .unwrap_or(id.into()),
            transport: if id == "filesystem" {
                "builtin"
            } else if id == "github" {
                "github"
            } else if id == "git" {
                "git"
            } else {
                "http"
            }
            .into(),
            command: String::new(),
            args: vec![],
            url: String::new(),
            env_refs: BTreeMap::new(),
            auth_ref: None,
            root: String::new(),
            public_only: false,
            timeout_ms: default_timeout(),
        }
    }
    pub fn validate(&self) -> Result<(), String> {
        if !valid_id(&self.id)
            || self.name.is_empty()
            || self.name.len() > 128
            || self.args.len() > 32
            || !(100..=60000).contains(&self.timeout_ms)
        {
            return Err("连接器 ID、名称、参数数量或超时无效（100–60000ms）".into());
        }
        if self.id == "filesystem" && self.transport != "builtin"
            || self.id == "git" && self.transport != "git"
            || self.id == "github" && self.transport != "github"
        {
            return Err("内置连接器传输不可替换".into());
        }
        if !catalog().iter().any(|e| e.id == self.id) && !self.id.starts_with("custom-") {
            return Err("自定义连接器 ID 必须以 custom- 开头".into());
        }
        for (k, v) in &self.env_refs {
            if !env_name(k) || !valid_ref(v) {
                return Err("环境变量必须使用 env:名称 或 vault:引用".into());
            }
        }
        if self.auth_ref.as_ref().is_some_and(|s| !valid_ref(s)) {
            return Err("鉴权必须使用安全引用".into());
        }
        match self.transport.as_str() {
            "builtin" if self.id == "filesystem" => {
                if self.root.is_empty() {
                    return Err("请选择工作文件夹".into());
                }
            }
            "git" if self.id == "git" => {
                if !std::path::Path::new(&self.root).is_absolute()
                    || self.root.len() > 4096
                    || self.root.chars().any(char::is_control)
                {
                    return Err("请填写 Git 工作树根目录的绝对路径".into());
                }
            }
            "github" if self.id == "github" => {}
            "http" => validate_url(&self.url)?,
            "stdio" => {
                if self.command.is_empty()
                    || self.command.len() > 1024
                    || self.command.contains(['\r', '\n'])
                {
                    return Err("请填写直接执行的命令（不经 shell）".into());
                }
            }
            _ => return Err("支持 builtin/git/github/stdio/http 传输".into()),
        }
        if self
            .args
            .iter()
            .any(|s| s.len() > 4096 || s.contains(['\r', '\n']) || looks_secret(s))
            || looks_secret(&self.command)
        {
            return Err("命令参数不能包含密钥；请使用环境变量引用".into());
        }
        Ok(())
    }
}
pub fn valid_id(s: &str) -> bool {
    !s.is_empty()
        && s.len() <= 80
        && s.bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
}
pub fn env_name(s: &str) -> bool {
    !s.is_empty() && s.len() <= 128 && s.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_')
}
pub fn valid_ref(s: &str) -> bool {
    s.strip_prefix("env:").is_some_and(env_name) || s.strip_prefix("vault:").is_some_and(valid_id)
}
pub fn looks_secret(s: &str) -> bool {
    [
        "ghp_",
        "github_pat_",
        "Bearer ",
        "sk-",
        "access_token=",
        "secret=",
        "password=",
        "key=",
    ]
    .iter()
    .any(|p| s.contains(p))
}
pub fn validate_url(s: &str) -> Result<(), String> {
    let u = reqwest::Url::parse(s).map_err(|_| "MCP 地址无效")?;
    if !u.username().is_empty()
        || u.password().is_some()
        || u.query().is_some()
        || u.fragment().is_some()
        || !(u.scheme() == "https"
            || u.scheme() == "http"
                && [Some("127.0.0.1"), Some("localhost"), Some("[::1]")].contains(&u.host_str()))
    {
        return Err("MCP 仅接受 HTTPS 或本机 HTTP；地址中不能带凭据、查询或片段".into());
    }
    Ok(())
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Tool {
    pub name: String,
    pub description: String,
    #[serde(rename = "inputSchema")]
    pub input_schema: Value,
    #[serde(default)]
    pub annotations: Value,
}
impl Tool {
    pub fn risk(&self) -> &str {
        if self.annotations["readOnlyHint"] == true {
            "read"
        } else if self.annotations["destructiveHint"] == false {
            "write"
        } else {
            "destructive"
        }
    }
}
pub fn local_tools() -> Vec<Tool> {
    vec![
        tool(
            "list_directory",
            "列出工作文件夹内目录，最多200项",
            json!({"path":{"type":"string"}}),
            &["path"],
            "read",
        ),
        tool(
            "read_file",
            "读取工作文件夹内 UTF-8 文件，最多128KiB",
            json!({"path":{"type":"string"}}),
            &["path"],
            "read",
        ),
        tool(
            "write_file",
            "创建或替换工作文件夹内文件；必须单独批准本次写操作",
            json!({"path":{"type":"string"},"content":{"type":"string"}}),
            &["path", "content"],
            "write",
        ),
        tool(
            "delete_file",
            "删除工作文件夹内文件；必须单独批准本次破坏性操作",
            json!({"path":{"type":"string"}}),
            &["path"],
            "destructive",
        ),
    ]
}
pub fn git_tools() -> Vec<Tool> {
    vec![
        tool("list_branches", "列出本机 Git 工作树的本地与远程分支，只读", json!({"include_remote":{"type":"boolean"}}), &[], "read"),
        tool("current_branch", "读取当前检出分支，只读", json!({}), &[], "read"),
        tool("repository_status", "读取工作区状态摘要，不返回文件内容，只读", json!({}), &[], "read"),
    ]
}
pub fn github_tools() -> Vec<Tool> {
    [
        "get_repository",
        "list_issues",
        "get_issue",
        "list_pull_requests",
        "get_pull_request",
        "list_branches",
    ]
    .iter()
    .map(|n| {
        let mut p = json!({"owner":{"type":"string"},"repo":{"type":"string"}});
        let mut r = vec!["owner", "repo"];
        if *n == "get_issue" || *n == "get_pull_request" {
            p["number"] = json!({"type":"integer","minimum":1});
            r.push("number");
        }
        if *n == "list_branches" {
            p["per_page"] = json!({"type":"integer","minimum":1,"maximum":100});
            p["page"] = json!({"type":"integer","minimum":1});
        }
        tool(
            n,
            if *n == "list_branches" { "GitHub 官方只读分支分页；单次最多100条" } else { "GitHub 官方 API 只读查询；公开模式不提供私有数据" },
            p,
            &r,
            "read",
        )
    })
    .collect()
}
fn tool(name: &str, description: &str, properties: Value, required: &[&str], risk: &str) -> Tool {
    Tool {
        name: name.into(),
        description: description.into(),
        input_schema: json!({"type":"object","properties":properties,"required":required,"additionalProperties":false}),
        annotations: json!({"readOnlyHint":risk=="read","destructiveHint":risk=="destructive"}),
    }
}
#[derive(Clone, Default, Debug, Serialize, Deserialize)]
pub struct Rule {
    pub enabled: Option<bool>,
    #[serde(default)]
    pub tools: BTreeMap<String, bool>,
}
#[derive(Clone, Default, Debug, Serialize, Deserialize)]
pub struct Policy {
    #[serde(default)]
    pub global: BTreeMap<String, Rule>,
    #[serde(default)]
    pub projects: BTreeMap<String, BTreeMap<String, Rule>>,
    #[serde(default)]
    pub tasks: BTreeMap<String, BTreeMap<String, Rule>>,
}
impl Policy {
    pub fn enabled(&self, id: &str, tool: Option<&str>, project: &str, task: &str) -> bool {
        let mut enabled = true;
        let mut tool_on = true;
        for rule in [
            self.global.get(id),
            self.projects.get(project).and_then(|m| m.get(id)),
            self.tasks.get(task).and_then(|m| m.get(id)),
        ]
        .into_iter()
        .flatten()
        {
            if let Some(e) = rule.enabled {
                enabled = e;
            }
            if let Some(t) = tool {
                if let Some(e) = rule.tools.get(t) {
                    tool_on = *e;
                }
            }
        }
        enabled && tool_on
    }
    pub fn set(
        &mut self,
        scope: &str,
        key: &str,
        id: &str,
        tool: Option<String>,
        enabled: Option<bool>,
    ) -> Result<(), String> {
        if key.len() > 128 {
            return Err("作用域 ID 太长".into());
        }
        let map = match scope {
            "global" => &mut self.global,
            "project" if !key.is_empty() => self.projects.entry(key.into()).or_default(),
            "task" if !key.is_empty() => self.tasks.entry(key.into()).or_default(),
            _ => return Err("作用域必须为全局、项目或具体任务".into()),
        };
        let r = map.entry(id.into()).or_default();
        if let Some(t) = tool {
            if t.len() > 128 {
                return Err("工具名过长".into());
            }
            if let Some(e) = enabled {
                r.tools.insert(t, e);
            } else {
                r.tools.remove(&t);
            }
        } else {
            r.enabled = enabled;
        }
        Ok(())
    }
}
#[derive(Clone, Serialize, Deserialize)]
pub struct Saved {
    pub schema_version: u32,
    pub configs: Vec<Config>,
    pub policy: Policy,
    #[serde(default)]
    pub last_used: BTreeMap<String, u64>,
}
impl Default for Saved {
    fn default() -> Self {
        Self {
            schema_version: SCHEMA,
            configs: vec![],
            policy: Policy::default(),
            last_used: BTreeMap::new(),
        }
    }
}
impl Saved {
    pub fn portable(&self) -> Self {
        Self {
            schema_version: SCHEMA,
            configs: vec![],
            policy: self.policy.clone(),
            last_used: self.last_used.clone(),
        }
    }
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Trace {
    pub task_id: String,
    pub call_id: String,
    pub connector_id: String,
    pub tool: String,
    pub status: String,
    pub elapsed_ms: u64,
    pub result_bytes: usize,
    pub result_sha256: String,
    pub at_ms: u64,
}
