use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::sync::{Arc, Mutex};
use tokio::sync::Mutex as AsyncMutex;
use yanban_core::connectors::{Config as ConnectorConfig, Tool};
use yanban_core::mcp::Client;
use yanban_core::pairing::vault::Vault;

pub const PERMISSIONS: [(&str, &str); 6] = [
    ("view", "查看状态和任务"),
    ("dispatch", "新建派发任务"),
    ("model", "选择智能体和模型"),
    ("tools", "调用专家、技能与连接器"),
    ("library", "读写资料库"),
    ("schedule", "设定时任务"),
];

#[derive(Clone, Serialize, Deserialize)]
pub struct PermissionSet {
    #[serde(default = "on")]
    pub view: bool,
    #[serde(default = "on")]
    pub dispatch: bool,
    #[serde(default = "on")]
    pub model: bool,
    #[serde(default = "on")]
    pub tools: bool,
    #[serde(default = "on")]
    pub library: bool,
    #[serde(default = "on")]
    pub schedule: bool,
}

fn on() -> bool {
    true
}

impl Default for PermissionSet {
    fn default() -> Self {
        Self {
            view: true,
            dispatch: true,
            model: true,
            tools: true,
            library: true,
            schedule: true,
        }
    }
}

impl PermissionSet {
    pub fn get(&self, key: &str) -> Option<bool> {
        match key {
            "view" => Some(self.view),
            "dispatch" => Some(self.dispatch),
            "model" => Some(self.model),
            "tools" => Some(self.tools),
            "library" => Some(self.library),
            "schedule" => Some(self.schedule),
            _ => None,
        }
    }

    pub fn set(&mut self, key: &str, enabled: bool) -> Result<(), String> {
        match key {
            "view" => self.view = enabled,
            "dispatch" => self.dispatch = enabled,
            "model" => self.model = enabled,
            "tools" => self.tools = enabled,
            "library" => self.library = enabled,
            "schedule" => self.schedule = enabled,
            _ => return Err("未知接口权限".into()),
        }
        Ok(())
    }

    pub fn to_json(&self) -> Value {
        let mut map = serde_json::Map::new();
        for (key, label) in PERMISSIONS {
            map.insert(
                key.into(),
                json!({"enabled": self.get(key).unwrap_or(true), "label": label}),
            );
        }
        Value::Object(map)
    }
}

#[derive(Clone, Serialize, Deserialize)]
pub struct CustomAssistant {
    pub name: String,
    pub transport: String,
    #[serde(default)]
    pub command: String,
    #[serde(default)]
    pub args: Vec<String>,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub token: Option<String>,
}

#[derive(Clone, Serialize, Deserialize, Default)]
struct Stored {
    #[serde(default)]
    permissions: PermissionSet,
    #[serde(default)]
    custom: Option<CustomAssistant>,
    #[serde(default)]
    custom_active: bool,
}

struct CustomRuntime {
    client: Client,
    tools: Vec<Tool>,
}

pub struct AssistantStore {
    vault: Box<dyn Vault>,
    state: Mutex<Stored>,
    runtime: AsyncMutex<Option<CustomRuntime>>,
}

impl AssistantStore {
    pub fn open(vault: Box<dyn Vault>) -> Result<Arc<Self>, String> {
        let stored = match vault.read()? {
            Some(bytes) => {
                serde_json::from_slice(&bytes).map_err(|_| "助理配置损坏，请删除后重新连接")?
            }
            None => Stored::default(),
        };
        Ok(Arc::new(Self {
            vault,
            state: Mutex::new(stored),
            runtime: AsyncMutex::new(None),
        }))
    }

    fn persist(&self, stored: &Stored) -> Result<(), String> {
        self.vault
            .write(&serde_json::to_vec(stored).map_err(|_| "助理配置保存失败")?)
    }

    pub fn permissions_json(&self) -> Value {
        self.state.lock().unwrap().permissions.to_json()
    }

    pub fn permissions(&self) -> PermissionSet {
        self.state.lock().unwrap().permissions.clone()
    }

    pub fn set_permission(&self, key: &str, enabled: bool) -> Result<Value, String> {
        let mut state = self.state.lock().unwrap();
        state.permissions.set(key, enabled)?;
        self.persist(&state)?;
        Ok(state.permissions.to_json())
    }

    pub fn custom_config(&self) -> Option<CustomAssistant> {
        self.state.lock().unwrap().custom.clone()
    }

    pub fn custom_active(&self) -> bool {
        self.state.lock().unwrap().custom_active
    }

    pub fn set_custom_active(&self, active: bool) -> Result<(), String> {
        let mut state = self.state.lock().unwrap();
        if state.custom_active != active {
            state.custom_active = active;
            self.persist(&state)?;
        }
        Ok(())
    }

    pub async fn custom_status(&self) -> (bool, Vec<String>) {
        let runtime = self.runtime.lock().await;
        match runtime.as_ref() {
            Some(item) => (
                true,
                item.tools.iter().map(|tool| tool.name.clone()).collect(),
            ),
            None => (false, vec![]),
        }
    }

    pub async fn connect_custom(&self, config: CustomAssistant) -> Result<Vec<String>, String> {
        let name = config.name.trim();
        if name.is_empty() || name.chars().count() > 48 || name.chars().any(char::is_control) {
            return Err("请填写 1–48 个字符的自定义助理名称".into());
        }
        if config.transport != "stdio" && config.transport != "http" {
            return Err("自定义助理连接方式应为 stdio 或 HTTP".into());
        }
        if config.transport == "stdio" && config.command.trim().is_empty() {
            return Err("请填写 MCP 启动命令".into());
        }
        if config.transport == "http" && config.url.trim().is_empty() {
            return Err("请填写 MCP HTTP 地址".into());
        }
        let validated = CustomAssistant {
            name: name.to_string(),
            transport: config.transport.clone(),
            command: config.command.trim().to_string(),
            args: config.args.clone(),
            url: config.url.trim().to_string(),
            token: config.token.clone(),
        };
        let connector = ConnectorConfig {
            id: "assistant-custom".into(),
            name: validated.name.clone(),
            transport: validated.transport.clone(),
            command: validated.command.clone(),
            args: validated.args.clone(),
            url: validated.url.clone(),
            env_refs: Default::default(),
            auth_ref: None,
            root: String::new(),
            public_only: false,
            timeout_ms: 30_000,
        };
        let (client, tools) = Client::connect(&connector, &[], validated.token.clone())
            .await
            .map_err(|error| format!("自定义 MCP 助理连接失败：{error}"))?;
        let names = tools.iter().map(|tool| tool.name.clone()).collect::<Vec<_>>();
        {
            let mut state = self.state.lock().unwrap();
            state.custom = Some(validated);
            state.custom_active = true;
            self.persist(&state)?;
        }
        *self.runtime.lock().await = Some(CustomRuntime { client, tools });
        Ok(names)
    }

    pub async fn call_custom(&self, tool: &str, args: Value) -> Result<Value, String> {
        if !self.custom_active() {
            return Err("自定义助理未生效：请先在研伴「设置·助理」中将自定义助理设为生效后再调用。".into());
        }
        let mut runtime = self.runtime.lock().await;
        let item = runtime
            .as_mut()
            .ok_or("自定义助理未连接，请先连接")?;
        if !item.tools.iter().any(|available| available.name == tool) {
            return Err("未知的自定义助理工具".into());
        }
        item.client
            .request("tools/call", json!({"name":tool,"arguments":args}))
            .await
    }

    pub async fn revoke_custom(&self) -> Result<(), String> {
        *self.runtime.lock().await = None;
        let mut state = self.state.lock().unwrap();
        state.custom_active = false;
        if state.custom.take().is_some() {
            self.persist(&state)?;
        }
        Ok(())
    }

    pub fn check_permission(&self, key: &str) -> Result<(), String> {
        let label = PERMISSIONS
            .iter()
            .find(|(name, _)| *name == key)
            .map(|(_, label)| *label)
            .ok_or("未知接口权限")?;
        let set = self.permissions();
        if set.get(key) == Some(false) {
            return Err(format!(
                "接口权限「{label}」已关闭，此操作被拒绝。请在研伴「设置 → 助理 → 接口权限」中开启后重试。"
            ));
        }
        Ok(())
    }
}

pub fn permission_for_method(method: &str, args: &Value) -> Option<&'static str> {
    match method {
        "status" | "list_windows" | "read_result" | "wait_complete" | "list_actions" | "collab_status" | "collab_memory_read" => Some("view"),
        "collab_task_start" | "collab_task_handoff" | "collab_task_confirm" | "collab_task_complete" | "collab_memory_write" => Some("dispatch"),
        "new_window" | "send_instruction" => Some("dispatch"),
        "action" => Some(
            args["action"]
                .as_str()
                .map(permission_for_action)
                .unwrap_or("view"),
        ),
        _ => None,
    }
}

pub fn permission_for_action(action: &str) -> &'static str {
    match action {
        "new_task" | "dispatch_subtask" | "start_expert_team" | "pause_task" | "resume_task"
        | "cancel_task" | "stop_generation" | "rename_task" | "pin_task" | "archive_task"
        | "delete_task" | "rollback_task" | "verdict" => "dispatch",
        "switch_task_model" | "retry_generation" | "set_default_model" | "set_channel_enabled"
        | "test_model_connection" | "select_expert" | "set_ecosystem_selection" => "model",
        "query_experts" | "expert_detail" | "expert_sample" | "summon_expert"
        | "skill_library" | "install_skill_file" | "install_skill_git" | "install_skill_path"
        | "update_all_skills" | "uninstall_skill" | "set_skill_enabled" | "select_agent_skill"
        | "connector_directory" | "save_connector" | "connect_connector" | "disconnect_connector"
        | "delete_connector" | "set_connector_policy" | "call_connector_tool"
        | "probe_filesystem" | "p1_action" => "tools",
        "list_library" | "search_library_hits" | "import_library_item" | "delete_library_item"
        | "read_document" | "generate_document" | "edit_document"
        | "artifact_list" | "artifact_read" | "artifact_create" | "artifact_update" => "library",
        "list_scheduled_tasks" | "add_scheduled_task" | "set_scheduled_task_enabled"
        | "delete_scheduled_task" => "schedule",
        _ => "view",
    }
}
