//! Task 8 orchestration IPC: real planner/model execution wiring for the shared
//! orchestration core plus the Tauri commands used by the minimal GUI panel.
use crate::Services;
use serde::Serialize;
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::path::PathBuf;
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant};
use tauri::Emitter;
use yanban_core::local_agent::{probe_kind, CliProbe};
use yanban_core::model_registry::{Channel, DiscoveryContext, Hub};
use yanban_core::orchestration::{
    Assignee, DispatchTarget, ModelAgentRequest, OrchestrationManager, OrchestrationRun, PlannerInfo,
    PlannedRun, PlannedTask, RunListItem,
};
use yanban_core::usage::Hub as UsageHub;

const CLI_PROBE_TTL: Duration = Duration::from_secs(60);

fn probe_cache() -> &'static Mutex<Option<(Instant, Vec<CliProbe>)>> {
    static CACHE: OnceLock<Mutex<Option<(Instant, Vec<CliProbe>)>>> = OnceLock::new();
    CACHE.get_or_init(|| Mutex::new(None))
}

fn discovery_context(
    magpie: &Arc<crate::magpie::DesktopMagpie>,
    providers: &Arc<yanban_core::local_agent::ProviderHub>,
    eco: &Arc<crate::ecosystem::DesktopEcosystem>,
) -> DiscoveryContext {
    let mut context = crate::agents::registry_context();
    context.magpie = magpie.config().ok().flatten();
    crate::providers_ipc::apply_provider_env(&mut context, providers, eco);
    context
}

pub fn build_manager(
    data_dir: PathBuf,
    models: Arc<Hub>,
    usage: Arc<UsageHub>,
    eco: Arc<crate::ecosystem::DesktopEcosystem>,
    magpie: Arc<crate::magpie::DesktopMagpie>,
    providers: Arc<yanban_core::local_agent::ProviderHub>,
) -> OrchestrationManager {
    let planner_models = models.clone();
    let planner_usage = usage.clone();
    let planner_magpie = magpie.clone();
    let planner_providers = providers.clone();
    let planner_eco = eco.clone();
    let planner: yanban_core::orchestration::Planner = Arc::new(move |goal, targets| {
        let models = planner_models.clone();
        let usage = planner_usage.clone();
        let magpie = planner_magpie.clone();
        let providers = planner_providers.clone();
        let eco = planner_eco.clone();
        Box::pin(async move {
            let _ = crate::models_ipc::ensure_local_magpie(&magpie).await;
            let context = discovery_context(&magpie, &providers, &eco);
            plan_goal(&models, &usage, context, &goal, &targets).await
        })
    });

    let agent_models = models.clone();
    let agent_usage = usage.clone();
    let agent_magpie = magpie.clone();
    let agent_providers = providers.clone();
    let agent_eco = eco.clone();
    let model_agent: yanban_core::orchestration::ModelAgent = Arc::new(move |request: ModelAgentRequest| {
        let models = agent_models.clone();
        let usage = agent_usage.clone();
        let magpie = agent_magpie.clone();
        let providers = agent_providers.clone();
        let eco = agent_eco.clone();
        Box::pin(async move {
            let _ = crate::models_ipc::ensure_local_magpie(&magpie).await;
            let context = discovery_context(&magpie, &providers, &eco);
            run_model_agent(&models, &usage, context, request).await
        })
    });

    let gate = eco.connectors.permissions.clone();
    OrchestrationManager::new(data_dir.join("orchestration"), planner, model_agent, gate)
}

async fn plan_goal(
    models: &Arc<Hub>,
    usage: &Arc<UsageHub>,
    context: DiscoveryContext,
    goal: &str,
    targets: &[DispatchTarget],
) -> Result<PlannedRun, String> {
    models.ensure_fresh(context.clone()).await?;
    let snapshot = models.snapshot()?;
    let candidates: Vec<&Channel> = snapshot
        .channels
        .iter()
        .filter(|channel| channel.usable() && channel.kind != "cli" && !channel.models.is_empty())
        .collect();
    if candidates.is_empty() {
        return Err("没有可用的模型通道，无法调用总控模型拆解目标".into());
    }
    let channel = candidates
        .iter()
        .find(|channel| channel.id.starts_with("magpie:") && channel.models.iter().any(|model| model.id.contains("deepseek")))
        .copied()
        .or_else(|| candidates.iter().find(|channel| channel.id.starts_with("magpie:")).copied())
        .unwrap_or(candidates[0]);
    let model = channel
        .models
        .iter()
        .find(|model| model.id.contains("deepseek-v4.1-flash") || model.id == "workbuddy/deepseek-v4.1-flash")
        .or_else(|| channel.models.first())
        .ok_or("模型通道没有可用模型")?;
    let effort = model.default_effort.clone().or_else(|| model.efforts.first().map(|effort| effort.value.clone()));

    let available: Vec<&DispatchTarget> = targets.iter().filter(|target| target.available).collect();
    if available.is_empty() {
        return Err("没有可用派发目标（未识别到 CLI，也没有可用模型通道）".into());
    }
    let target_lines = available
        .iter()
        .map(|target| format!("- {}：{}（类型 {}，状态 {}）", target.id, target.name, target.kind, target.status))
        .collect::<Vec<_>>()
        .join("\n");
    let role_lines = available.iter().filter(|target| target.id.starts_with("role:"))
        .map(|target| format!("- 项目分工 {} → {}（{} / {}）", target.id.trim_start_matches("role:"), target.name, target.channel_id.clone().unwrap_or_default(), target.model.clone().unwrap_or_default()))
        .collect::<Vec<_>>().join("\n");
    let system = "你是研伴多智能体编排器的总控规划器。只输出一个 JSON 对象，不要 markdown 代码块，不要解释。\n\
结构：{\"tasks\":[{\"id\":\"t1\",\"title\":\"简短标题\",\"instruction\":\"完整可执行的说明\",\"acceptance\":\"可验证的验收标准\",\"dependencies\":[],\"assignee\":\"目标 id\",\"expert_hint\":\"需要的专家角色关键词\"}]}。\n\
硬性规则：\n\
1) 只为实际改动的文件/模块建任务，不要创建分析、汇总、验收、lint 之类的额外任务；\n\
2) 修改不同文件且互不依赖时 dependencies 必须为空，绝不能添加前置分析依赖；\n\
3) 只有用户目标明确要求先后顺序时才使用 dependencies；\n\
4) 任务数量按实际改动单元，最多 5 个；\n\
5) assignee 必须从给定目标 id 中选择，优先把需要写文件/代码的任务派给已安装的 CLI 目标；\n\
6) 所有 id 用 t1、t2 等小写字母数字组合；dependencies 只能引用已定义的任务；\n\
7) 用户说「把某个文件改为某内容」时是修改该文件的内容，不是重命名文件；除非用户明确要求重命名。\n\
8) 若配置了项目分工，任务角色与分工角色匹配时 assignee 必须选择对应的 role:<角色> 目标，不得改用其他模型。";
    let user = format!(
        "目标：{goal}\n\n可用派发目标：\n{target_lines}\n{}\n\n请输出严格 JSON。",
        if role_lines.is_empty() { String::new() } else { format!("\n项目分工（优先按角色派发）：\n{role_lines}") }
    );
    let input = json!([
        {"role": "system", "content": system},
        {"role": "user", "content": user}
    ]);
    let text = models
        .execute(&channel.id, &model.id, effort.as_deref(), &input, context, 0, usage)
        .await?;
    let json_text = extract_json_object(&text).ok_or_else(|| {
        format!(
            "总控模型没有返回 JSON 任务计划：{}",
            yanban_core::orchestration::sanitize_error(&text)
        )
    })?;
    let value: Value = serde_json::from_str(&json_text).map_err(|_| "总控模型返回的 JSON 无法解析")?;
    let items = value
        .get("tasks")
        .and_then(Value::as_array)
        .ok_or("总控模型返回的 JSON 缺少 tasks 数组")?;
    let mut tasks = Vec::new();
    for item in items {
        let dependencies = item
            .get("dependencies")
            .and_then(Value::as_array)
            .map(|values| values.iter().filter_map(|value| value.as_str()).map(str::to_string).collect())
            .unwrap_or_default();
        tasks.push(PlannedTask {
            id: item.get("id").and_then(Value::as_str).unwrap_or("").trim().to_string(),
            title: item.get("title").and_then(Value::as_str).unwrap_or("").trim().to_string(),
            instruction: item.get("instruction").and_then(Value::as_str).unwrap_or("").trim().to_string(),
            acceptance: item.get("acceptance").and_then(Value::as_str).unwrap_or("").trim().to_string(),
            dependencies,
            assignee: item
                .get("assignee")
                .and_then(Value::as_str)
                .map(str::to_string)
                .or_else(|| available.first().map(|target| target.id.clone()))
                .unwrap_or_default(),
            expert_hint: item.get("expert_hint").and_then(Value::as_str).unwrap_or("").to_string(),
        });
    }
    Ok(PlannedRun {
        tasks,
        planner: PlannerInfo {
            channel_id: channel.id.clone(),
            model: model.id.clone(),
            provider: if channel.provider.is_empty() { channel.id.clone() } else { channel.provider.clone() },
        },
    })
}

async fn run_model_agent(
    models: &Arc<Hub>,
    usage: &Arc<UsageHub>,
    context: DiscoveryContext,
    request: ModelAgentRequest,
) -> Result<String, String> {
    let system = "你是研伴内置编码智能体。你在一个独立工作目录中执行一个子任务。\
只输出一个 JSON 对象，不要 markdown 代码块，不要解释。结构：\
{\"files\":[{\"path\":\"相对工作目录的路径\",\"content\":\"完整文件内容\"}],\"summary\":\"实际改动说明\"}。\
要求：只修改完成子任务所需的文件；路径必须是相对路径且不能包含 ..；content 必须是完整文件内容，换行和引号必须按 JSON 规则转义。\
如果子任务明确要求创建或修改文件（例如 .md/.txt/代码文件），files 必须至少包含一项且内容完整；纯信息/核对任务 files 可以为空数组。";
    let user = format!("工作目录：{}\n\n子任务要求：\n{}\n\n请只输出严格 JSON；需要创建文件时把完整文件内容放进 files。", request.workdir, request.prompt);
    let input = json!([
        {"role": "system", "content": system},
        {"role": "user", "content": user}
    ]);
    models
        .execute(
            &request.channel_id,
            &request.model,
            request.reasoning_effort.as_deref(),
            &input,
            context,
            0,
            usage,
        )
        .await
}

fn extract_json_object(text: &str) -> Option<String> {
    let start = text.find('{')?;
    let mut depth = 0i32;
    let mut in_string = false;
    let mut escaped = false;
    for (index, ch) in text[start..].char_indices() {
        if in_string {
            if escaped {
                escaped = false;
            } else if ch == '\\' {
                escaped = true;
            } else if ch == '"' {
                in_string = false;
            }
            continue;
        }
        match ch {
            '"' => in_string = true,
            '{' => depth += 1,
            '}' => {
                depth -= 1;
                if depth == 0 {
                    return Some(text[start..start + index + 1].to_string());
                }
            }
            _ => {}
        }
    }
    None
}

async fn probe_cli_cached(services: &Services) -> Vec<CliProbe> {
    if let Ok(cache) = probe_cache().lock() {
        if let Some((at, probes)) = cache.as_ref() {
            if at.elapsed() < CLI_PROBE_TTL {
                return probes.clone();
            }
        }
    }
    let kinds = ["codex", "claude", "opencode", "antigravity"];
    let mut work = tokio::task::JoinSet::new();
    for kind in kinds {
        let env = services.providers.runtime_env(kind);
        let kind_owned = kind.to_string();
        work.spawn(async move { probe_kind(&kind_owned, "", &env).await });
    }
    let mut probes = Vec::new();
    while let Some(result) = work.join_next().await {
        if let Ok(probe) = result {
            probes.push(probe);
        }
    }
    probes.sort_by(|a, b| a.kind.cmp(&b.kind));
    if let Ok(mut cache) = probe_cache().lock() {
        *cache = Some((Instant::now(), probes.clone()));
    }
    probes
}

pub async fn build_targets(services: &Services) -> Vec<DispatchTarget> {
    let _ = crate::models_ipc::ensure_local_magpie(&services.magpie).await;
    let mut model_targets = Vec::new();
    let snapshot = match services.executor.models.ensure_fresh(crate::models_ipc::context(services)).await {
        Ok(snapshot) => snapshot,
        Err(_) => services.executor.models.snapshot().unwrap_or_default(),
    };
    for channel in snapshot.channels.iter().filter(|channel| channel.usable() && channel.kind != "cli") {
        for model in &channel.models {
            let effort = model.default_effort.clone().or_else(|| model.efforts.first().map(|effort| effort.value.clone()));
            model_targets.push(DispatchTarget {
                id: format!("model:{}:{}", channel.id, model.id),
                kind: "model".into(),
                name: format!("内置智能体 · {} / {}", channel.name, if model.name.is_empty() { &model.id } else { &model.name }),
                available: true,
                status: "available".into(),
                detail: format!("通道 {} 已连接，模型 {} 可用", channel.id, model.id),
                executable: None,
                channel_id: Some(channel.id.clone()),
                model: Some(model.id.clone()),
                reasoning_effort: effort,
                provider_override: None,
                env: BTreeMap::new(),
            });
        }
    }
    let magpie_model = model_targets
        .iter()
        .find(|target| target.model.as_deref().is_some_and(|model| model.contains("codearts/")))
        .or_else(|| model_targets.iter().find(|target| target.channel_id.as_deref().is_some_and(|id| id.starts_with("magpie:"))))
        .cloned();
    let probes = probe_cli_cached(services).await;
    let mut cli_targets = Vec::new();
    for probe in probes {
        let env = services.providers.runtime_env(&probe.kind);
        let installed = probe.installed && probe.executable.is_some();
        let model = match probe.kind.as_str() {
            "codex" => magpie_model.as_ref().and_then(|target| target.model.clone()).or_else(|| probe.models.first().map(|model| model.id.clone())),
            _ => probe.models.first().map(|model| model.id.clone()),
        };
        let provider_override = if probe.kind == "codex" && magpie_model.is_some() {
            Some("magpie".to_string())
        } else {
            None
        };
        let available = installed
            && (provider_override.is_some() || probe.status == "available");
        let detail = if available {
            if provider_override.is_some() {
                format!("CLI 已安装；使用 Magpie 网关模型 {}", model.clone().unwrap_or_default())
            } else if let Some(version) = &probe.version {
                format!("CLI 已安装（{version}）")
            } else {
                "CLI 已安装".into()
            }
        } else if !installed {
            "未安装".into()
        } else {
            format!("{}：{}", probe.status, probe.detail)
        };
        cli_targets.push(DispatchTarget {
            id: probe.kind.clone(),
            kind: probe.kind.clone(),
            name: probe.name.clone(),
            available,
            status: if available { "available".into() } else { probe.status.clone() },
            detail,
            executable: probe.executable.clone(),
            channel_id: probe.models.first().and_then(|model| model.channel_id.clone()),
            model,
            reasoning_effort: probe.models.first().and_then(|model| model.default_thinking_level.clone()),
            provider_override,
            env,
        });
    }
    cli_targets.sort_by_key(|target| match target.kind.as_str() {
        "codex" => 0,
        "claude" => 1,
        "opencode" => 2,
        "antigravity" => 3,
        _ => 4,
    });
    cli_targets.extend(model_targets);
    cli_targets
}

/// 任务23 B45：把项目角色分工映射为可派发目标，编排规划器按角色选择模型。
pub fn build_role_targets(services: &Services, project_id: &str) -> Vec<DispatchTarget> {
    let Ok(store) = yanban_core::task20::Task20Store::open(&services.data_dir) else { return Vec::new(); };
    let Ok(roles) = store.roles(project_id) else { return Vec::new(); };
    let registry = services.executor.models.snapshot().unwrap_or_default();
    roles.into_iter().map(|role| {
        let channel = registry.channels.iter().find(|channel| channel.id == role.provider && channel.usable()
            && channel.models.iter().any(|model| model.id == role.model_id));
        let available = channel.is_some();
        DispatchTarget {
            id: format!("role:{}", role.role),
            kind: "model".into(),
            name: format!("项目分工 · {}", role.role),
            available,
            status: if available { "available".into() } else { "unavailable".into() },
            detail: format!("角色 {} → 通道 {} / 模型 {}{}", role.role, role.provider, role.model_id,
                if available { "" } else { "（该通道/模型当前不可用）" }),
            executable: None,
            channel_id: Some(role.provider),
            model: Some(role.model_id),
            reasoning_effort: None,
            provider_override: None,
            env: BTreeMap::new(),
        }
    }).collect()
}

#[derive(Serialize)]
pub struct AgentList {
    pub targets: Vec<DispatchTarget>,
    pub checked_at_ms: u64,
}

#[tauri::command]
pub async fn orchestration_agents(services: tauri::State<'_, Services>) -> Result<AgentList, String> {
    let targets = build_targets(&services).await;
    Ok(AgentList { targets, checked_at_ms: yanban_core::orchestration::now_ms() })
}

#[tauri::command]
pub async fn orchestration_run_create(
    goal: String,
    project_dir: Option<String>,
    project_id: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<OrchestrationRun, String> {
    let mut targets = build_targets(&services).await;
    if let Some(project_id) = project_id.filter(|value| !value.trim().is_empty()) {
        targets.extend(build_role_targets(&services, &project_id));
    }
    let project = project_dir
        .filter(|value| !value.trim().is_empty())
        .unwrap_or_else(|| {
            std::env::current_dir()
                .map(|path| path.display().to_string())
                .unwrap_or_default()
        });
    let permission_mode = services.eco.permissions.mode().key().to_string();
    services
        .orchestration
        .create_run(goal, project, targets, permission_mode)
        .await
}

#[tauri::command]
pub fn orchestration_run_get(run_id: u64, services: tauri::State<'_, Services>) -> Result<OrchestrationRun, String> {
    services.orchestration.get_run(run_id)
}

#[tauri::command]
pub fn orchestration_run_list(services: tauri::State<'_, Services>) -> Result<Vec<RunListItem>, String> {
    Ok(services.orchestration.list_runs())
}

#[tauri::command]
pub async fn orchestration_task_retry(run_id: u64, task_id: String, services: tauri::State<'_, Services>) -> Result<OrchestrationRun, String> {
    services.orchestration.retry_task(run_id, &task_id).await
}

#[tauri::command]
pub async fn orchestration_task_reassign(
    run_id: u64,
    task_id: String,
    target_id: String,
    services: tauri::State<'_, Services>,
) -> Result<OrchestrationRun, String> {
    let targets = build_targets(&services).await;
    let target = targets
        .iter()
        .find(|target| target.id == target_id)
        .cloned()
        .or_else(|| targets.iter().find(|target| target.kind == target_id).cloned())
        .unwrap_or(DispatchTarget {
            id: target_id.clone(),
            kind: target_id.clone(),
            name: target_id,
            available: false,
            status: "not_found".into(),
            detail: "未找到该智能体/模型".into(),
            executable: None,
            channel_id: None,
            model: None,
            reasoning_effort: None,
            provider_override: None,
            env: BTreeMap::new(),
        });
    services.orchestration.reassign_task(run_id, &task_id, &target).await
}

#[tauri::command]
pub fn orchestration_task_kill(run_id: u64, task_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.orchestration.kill_task(run_id, &task_id)
}

pub fn forward_events(app: tauri::AppHandle, manager: OrchestrationManager) {
    tauri::async_runtime::spawn(async move {
        let mut receiver = manager.subscribe();
        while let Ok(event) = receiver.recv().await {
            let _ = app.emit("yanban://orchestration/progress", event);
        }
    });
}

#[allow(dead_code)]
fn _assignee_label(assignee: &Assignee) -> String {
    assignee.name.clone()
}
