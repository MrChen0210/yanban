//! 任务21 IPC：可靠性（断点/备用通道/子任务重试/快照/看门狗）、
//! 记忆三层、列表缓存、token 明细。成本相关不做（用户已取消）。
use crate::Services;
use serde_json::{json, Value};
use tauri::{Emitter, Manager};
use yanban_core::task21::{
    rollback_snapshot, run_with_fallback, snapshot_file, ChannelCandidate, Checkpoint,
    SubtaskState, Task21Store, UsageDetailEvent,
};

fn store(services: &Services) -> Result<Task21Store, String> { Task21Store::open(&services.data_dir) }
fn v<T: serde::Serialize>(x: T) -> Value { serde_json::to_value(x).unwrap_or_default() }

#[tauri::command]
pub fn reliability_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    Ok(json!({
        "interrupted": v(s.checkpoints_interrupted()?),
        "heartbeats": v(s.heartbeats()?),
        "snapshots": v(s.snapshots(20)?),
        "channel_switches": s.channel_switches(20)?,
    }))
}
#[tauri::command]
pub fn checkpoint_save(task_key: String, title: String, step_index: u64, step_name: String,
    state_json: String, status: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.checkpoint_save(&Checkpoint { task_key, title, step_index, step_name,
        state_json, status: status.unwrap_or_else(|| "running".into()), updated_at_ms: 0 })?))
}
#[tauri::command]
pub fn checkpoint_resume(task_key: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let cp = s.checkpoint_get(&task_key)?.ok_or("找不到断点记录")?;
    // 编排运行断点：恢复 supervisor 继续跑未完成子任务
    if let Some(run_id) = task_key.strip_prefix("orchestration-").and_then(|x| x.parse::<u64>().ok()) {
        services.orchestration.resume_run(run_id)?;
    }
    Ok(v(cp))
}
#[tauri::command]
pub fn checkpoint_done(task_key: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    store(&services)?.checkpoint_done(&task_key)
}

/// 通道断开自动切备用：candidates 首选在前，失败依次切备用并提示+落事件。
#[tauri::command]
pub async fn model_call_with_fallback(candidates: Vec<ChannelCandidate>, system: String, prompt: String,
    task_key: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let started = std::time::Instant::now();
    let mut results: Vec<Result<String, String>> = Vec::new();
    // 先真调用首选，失败再逐个真调用备用（不预演、不假装）
    let mut outcome = None;
    let mut text = String::new();
    let mut attempts = Vec::new();
    for (i, c) in candidates.iter().enumerate() {
        match services.executor.complete_prompt_for(&c.channel_id, &c.model, &system, &prompt).await {
            Ok(t) => {
                text = t;
                outcome = Some((i, c.clone()));
                break;
            }
            Err(e) => attempts.push(format!("{} / {}：{}", c.channel_id, c.model, e)),
        }
    }
    let Some((idx, used)) = outcome else {
        return Err(format!("全部通道不可用：{}", attempts.join("；")));
    };
    let switched = idx > 0;
    let notice = if switched {
        format!("主通道 {} / {} 不可用，已自动切换备用通道 {} / {}",
            candidates[0].channel_id, candidates[0].model, used.channel_id, used.model)
    } else { String::new() };
    if switched {
        let _ = s.record_channel_switch(&candidates[0].channel_id, &used.channel_id, &used.model, &attempts.join("；"));
        let _ = services.app.emit("yanban://channel-switched", json!({ "notice": notice }));
    }
    let _ = s.usage_detail_record(&UsageDetailEvent {
        channel_id: used.channel_id.clone(), model: used.model.clone(),
        task_key: task_key.unwrap_or_default(), agent_label: "主模型".into(),
        input_tokens: Some((prompt.chars().count() / 2).max(1) as u64),
        output_tokens: Some((text.chars().count() / 2).max(1) as u64),
        duration_ms: started.elapsed().as_millis() as u64, success: true, ..Default::default()
    });
    results.clear();
    Ok(json!({ "text": text, "used_channel": used.channel_id, "used_model": used.model,
        "switched": switched, "attempts": attempts, "notice": notice }))
}

#[tauri::command]
pub fn subtask_states(run_key: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.subtasks(&run_key)?))
}
#[tauri::command]
pub async fn subtask_retry_model(run_key: String, subtask_key: String, channel_id: String, model: String,
    prompt: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let all = s.subtasks(&run_key)?;
    let cur = all.iter().find(|x| x.subtask_key == subtask_key).cloned().ok_or("找不到子任务")?;
    if cur.status != "failed" { return Err(format!("只有失败的子任务可以单独重试（当前：{}）", cur.status)); }
    let attempt = cur.attempts + 1;
    s.subtask_set(&SubtaskState { status: "running".into(), attempts: attempt, ..cur.clone() })?;
    let started = std::time::Instant::now();
    match services.executor.complete_prompt_for(&channel_id, &model,
        "你是研伴的子模型，只完成派给你的子任务。", &prompt).await {
        Ok(text) => {
            let _ = s.usage_detail_record(&UsageDetailEvent { channel_id: channel_id.clone(), model: model.clone(),
                task_key: run_key.clone(), subtask_key: subtask_key.clone(), agent_label: "子模型".into(),
                input_tokens: Some((prompt.chars().count() / 2).max(1) as u64),
                output_tokens: Some((text.chars().count() / 2).max(1) as u64),
                duration_ms: started.elapsed().as_millis() as u64, success: true, ..Default::default() });
            Ok(v(s.subtask_set(&SubtaskState { status: "done".into(), attempts: attempt,
                last_error: String::new(), result: text, ..cur })?))
        }
        Err(e) => Ok(v(s.subtask_set(&SubtaskState { status: "failed".into(), attempts: attempt,
            last_error: e, ..cur })?)),
    }
}

#[tauri::command]
pub fn file_snapshot_create(path: String, label: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(snapshot_file(&store(&services)?, std::path::Path::new(&path), &label.unwrap_or_else(|| "手动快照".into()))?))
}
#[tauri::command]
pub fn file_snapshot_list(services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.snapshots(50)?))
}
#[tauri::command]
pub fn file_snapshot_rollback(id: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(rollback_snapshot(&store(&services)?, id)?))
}

#[tauri::command]
pub fn heartbeat_beat(key: String, label: String, deadline_ms: Option<u64>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.heartbeat_beat(&key, &label, deadline_ms.unwrap_or(60_000))?))
}
#[tauri::command]
pub fn watchdog_check(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let triggered = s.watchdog_check(yanban_core::task21::now_ms())?;
    for hb in &triggered {
        let _ = services.app.emit("yanban://watchdog", json!({ "heartbeat": v(hb), "note": hb.note }));
    }
    Ok(json!({ "triggered": v(triggered), "heartbeats": v(s.heartbeats()?) }))
}

// ----- 记忆三层 -----
#[tauri::command]
pub fn memory_layered_list(layer: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.memories_layered(layer.as_deref().filter(|l| !l.is_empty()))?))
}
#[tauri::command]
pub fn memory_layered_add(content: String, source: Option<String>, layer: String,
    memory_key: Option<String>, ttl_ms: Option<u64>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.memory_add_layered(&content, &source.unwrap_or_else(|| "手动".into()),
        &layer, &memory_key.unwrap_or_default(), ttl_ms.unwrap_or(0))?))
}
#[tauri::command]
pub fn memory_recall(conversation_key: String, query: String, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.memory_recall(&conversation_key, &query, limit.unwrap_or(8))?))
}
#[tauri::command]
pub fn memory_recall_log(conversation_key: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.memory_recall_log(&conversation_key, 20)?))
}
#[tauri::command]
pub fn memory_layered_update(id: i64, content: String, layer: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.memory_update_layered(id, &content, &layer)?))
}
#[tauri::command]
pub fn memory_layered_delete(id: i64, services: tauri::State<'_, Services>) -> Result<(), String> {
    store(&services)?.memory_delete_layered(id)
}
#[tauri::command]
pub fn memory_conflict_keep(id: i64, services: tauri::State<'_, Services>) -> Result<(), String> {
    store(&services)?.memory_resolve_conflict(id)
}
#[tauri::command]
pub fn memory_dedupe_run(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    Ok(json!({ "removed": s.memory_dedupe()?, "expired_purged": s.memory_purge_expired()? }))
}

/// 每日记忆维护：去重 + 过期清理，last-run 落盘；启动时逾期补跑。
pub fn spawn_memory_maintenance_scheduler(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(std::time::Duration::from_secs(30)).await;
            let now = yanban_core::task21::now_ms();
            let result = {
                let services = app.state::<Services>();
                match store(&services) {
                    Ok(s) if s.memory_maintenance_due(now) => Some(s.memory_maintenance_run(now)),
                    _ => None,
                }
            };
            if let Some(result) = result {
                match result {
                    Ok(report) => { let _ = tauri::Emitter::emit(&app, "yanban://memory/maintenance", report); }
                    Err(error) => { let _ = tauri::Emitter::emit(&app, "yanban://memory/maintenance-failed", error); }
                }
            }
        }
    });
}

#[tauri::command]
pub fn memory_maintenance_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(store(&services)?.memory_maintenance_status())
}

#[tauri::command]
pub fn memory_maintenance_run(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let report = s.memory_maintenance_run(yanban_core::task21::now_ms())?;
    let _ = services.app.emit("yanban://memory/maintenance", report.clone());
    Ok(report)
}

// ----- token 明细 -----
#[tauri::command]
pub fn usage_detail(range: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(v(store(&services)?.usage_detail(&range.unwrap_or_else(|| "today".into()))?))
}

// ----- 列表本地缓存：专家/技能/连接器先读缓存秒开，后台刷新回写 -----
#[tauri::command]
pub fn list_cache_warm(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let s = store(&services)?;
    let ecosystem = services.eco.snapshot().unwrap_or_default();
    let catalogue = yanban_core::ecosystem::EcosystemStore::from_snapshot(ecosystem)?;
    let experts = serde_json::to_string(&catalogue.expert_cards()).unwrap_or_else(|_| "[]".into());
    let skills = serde_json::to_string(&catalogue.skills()).unwrap_or_else(|_| "[]".into());
    let task_key = services.session.snapshot().ok().and_then(|s| s.current_task_id).map(|id| id.to_string()).unwrap_or_default();
    let connectors = match services.eco.connectors.view("default-project", &task_key) {
        Ok(view) => serde_json::to_string(&view).unwrap_or_else(|_| "{}".into()),
        Err(_) => "{}".into(),
    };
    Ok(json!({
        "experts": v(s.list_cache_put("experts", &experts)?),
        "skills": v(s.list_cache_put("skills", &skills)?),
        "connectors": v(s.list_cache_put("connectors", &connectors)?),
    }))
}
#[tauri::command]
pub fn list_cache_get(name: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    match store(&services)?.list_cache_get(&name)? {
        Some((data, meta)) => Ok(json!({ "hit": true, "meta": v(meta),
            "items": serde_json::from_str::<Value>(&data).unwrap_or_default() })),
        None => Ok(json!({ "hit": false, "meta": Value::Null, "items": [] })),
    }
}

// 保持 run_with_fallback 在桌面侧可达（probe/后续编排复用同一逻辑）
#[allow(dead_code)]
fn _fallback_link(c: &[ChannelCandidate]) -> Result<(String, yanban_core::task21::FallbackOutcome), String> {
    run_with_fallback(c, |_| Err("未调用".into()))
}
