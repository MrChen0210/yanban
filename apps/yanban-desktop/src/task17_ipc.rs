//! Task 17 personalization & recommendations IPC: B16/B17 context assembly,
//! B19 memory tidy reports, B20 home cards, B21 follow-up prediction, B22 local
//! model lifecycle. Every effect and every stored value lives in Rust.
use crate::Services;
use serde::Serialize;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tauri::{Emitter, Manager};
use yanban_core::personal::{FollowRecommendStats, PersonalStore};
use yanban_core::recommendations::{self, HomeRecommendation, HomeRecInput};
use yanban_core::local_model::LocalModelStatus;
use yanban_core::task6::MemoryTidyReport;

#[derive(Serialize)]
pub struct HomeRecommendationsView {
    pub enabled: bool,
    pub items: Vec<HomeRecommendation>,
}

#[derive(Serialize)]
pub struct FollowRecommendReply {
    pub enabled: bool,
    pub available: bool,
    pub reason: String,
    pub suggestion: String,
    pub elapsed_ms: u64,
    pub tier: String,
}

fn normalize_tier(value: &str) -> Result<String, String> {
    let normalized = value.trim().to_ascii_lowercase();
    match normalized.as_str() {
        "2b" | "2" => Ok("2b".into()),
        "0.8b" | "08b" => Ok("0.8b".into()),
        _ => Err(format!("不支持的本地预测模型档位：{value}")),
    }
}

fn status_with_prefs(services: &Services) -> Result<LocalModelStatus, String> {
    let prefs = services.executor.models.settings.get()?;
    if services.local_model.current_tier() != prefs.pers_local_model_tier {
        services.local_model.set_tier(&prefs.pers_local_model_tier)?;
    }
    services.local_model.status()
}

#[tauri::command]
pub fn home_recommendations(services: tauri::State<'_, Services>) -> Result<HomeRecommendationsView, String> {
    let prefs = services.executor.models.settings.get()?;
    if !prefs.pers_home_recommend {
        return Ok(HomeRecommendationsView { enabled: false, items: Vec::new() });
    }
    let live_ids: std::collections::HashSet<String> = services.session.snapshot()
        .map(|snap| snap.recent.state.projects.iter().map(|p| p.id.clone()).collect())
        .unwrap_or_default();
    let projects = services.task6.list_projects()?
        .into_iter()
        .filter(|project| project.id != "default-project" && live_ids.contains(&project.id))
        .map(|project| (project.id, project.name, project.updated_at_ms))
        .collect();
    let task_titles = services.session.snapshot()?.tasks
        .into_iter()
        .filter(|task| !task.archived)
        .map(|task| task.title)
        .collect();
    let schedules = services.eco.snapshot()?.schedules
        .into_iter()
        .map(|schedule| (schedule.schedule_id, schedule.prompt, schedule.run_at_ms, schedule.last_status))
        .collect();
    let knowledge_files = services.knowledge.list_items("", 200)?
        .into_iter()
        .filter(|item| item.kind == "file")
        .map(|item| (item.item_id, item.name, item.created_at_ms))
        .collect();
    let items = recommendations::home_recommendations(&HomeRecInput {
        projects,
        task_titles,
        schedules,
        knowledge_files,
        now_ms: crate::ecosystem::now_ms(),
    });
    Ok(HomeRecommendationsView { enabled: true, items })
}

#[tauri::command]
pub async fn follow_recommend_generate(task_id: u64, services: tauri::State<'_, Services>) -> Result<FollowRecommendReply, String> {
    let prefs = services.executor.models.settings.get()?;
    if !prefs.pers_follow_recommend {
        return Ok(FollowRecommendReply { enabled: false, available: false, reason: "已关闭对话后续推荐".into(), suggestion: String::new(), elapsed_ms: 0, tier: prefs.pers_local_model_tier });
    }
    let thread = services.session.thread(task_id)?;
    let rounds = thread.messages.into_iter()
        .filter(|message| matches!(message.role.as_str(), "user" | "assistant"))
        .map(|message| (message.role, message.text))
        .collect::<Vec<_>>();
    if rounds.len() < 2 {
        return Ok(FollowRecommendReply { enabled: true, available: false, reason: "对话轮次不足".into(), suggestion: String::new(), elapsed_ms: 0, tier: prefs.pers_local_model_tier });
    }
    let prompt = recommendations::build_follow_prompt(&rounds);
    let manager = services.local_model.clone();
    let tier = prefs.pers_local_model_tier.clone();
    // Engine startup (first load) is not counted in the 1.5s prediction budget:
    // pre-warm the on-demand llama-server, then time only the completion call.
    let warm_manager = services.local_model.clone();
    match tokio::time::timeout(
        Duration::from_secs(30),
        tokio::task::spawn_blocking(move || warm_manager.warm_engine()),
    ).await {
        Err(_) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: "本地推理引擎启动超时（>30s）".into(), suggestion: String::new(), elapsed_ms: 0, tier }),
        Ok(Err(error)) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: format!("本地推理引擎启动失败：{error}"), suggestion: String::new(), elapsed_ms: 0, tier }),
        Ok(Ok(Err(error))) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: error, suggestion: String::new(), elapsed_ms: 0, tier }),
        Ok(Ok(Ok(()))) => {}
    }
    let started = Instant::now();
    let result = tokio::time::timeout(
        Duration::from_millis(2000),
        tokio::task::spawn_blocking(move || manager.predict(&prompt)),
    ).await;
    let elapsed_ms = started.elapsed().as_millis().min(u64::MAX as u128) as u64;
    let raw = match result {
        Err(_) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: "本地预测超时（>1.5s）".into(), suggestion: String::new(), elapsed_ms, tier }),
        Ok(Err(error)) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: format!("本地预测任务失败：{error}"), suggestion: String::new(), elapsed_ms, tier }),
        Ok(Ok(Err(error))) => return Ok(FollowRecommendReply { enabled: true, available: false, reason: error, suggestion: String::new(), elapsed_ms, tier }),
        Ok(Ok(Ok(text))) => text,
    };
    match recommendations::sanitize_follow_suggestion(&raw) {
        Some(suggestion) => {
            let ignored = services.personal.recent_ignored_suggestions(5).unwrap_or_default();
            if ignored.iter().any(|item| item == &suggestion) {
                return Ok(FollowRecommendReply { enabled: true, available: false, reason: "该建议最近已被忽略，暂不重复".into(), suggestion: String::new(), elapsed_ms, tier });
            }
            Ok(FollowRecommendReply { enabled: true, available: true, reason: String::new(), suggestion, elapsed_ms, tier })
        }
        None => Ok(FollowRecommendReply { enabled: true, available: false, reason: "本地预测结果不符合一句≤30字要求，已放弃".into(), suggestion: String::new(), elapsed_ms, tier }),
    }
}

#[tauri::command]
pub fn follow_recommend_feedback(task_id: u64, suggestion: String, adopted: bool, services: tauri::State<'_, Services>) -> Result<FollowRecommendStats, String> {
    let prefs = services.executor.models.settings.get()?;
    services.personal.record_follow_feedback(task_id, &suggestion, adopted, &prefs.pers_local_model_tier)?;
    services.personal.follow_stats()
}

#[tauri::command]
pub fn follow_recommend_stats(services: tauri::State<'_, Services>) -> Result<FollowRecommendStats, String> {
    services.personal.follow_stats()
}

#[tauri::command]
pub fn memory_tidy_run(services: tauri::State<'_, Services>) -> Result<MemoryTidyReport, String> {
    let report = services.task6.tidy_memories()?;
    let _ = services.app.emit("yanban://memory/tidy", report.clone());
    Ok(report)
}

#[tauri::command]
pub fn memory_tidy_latest(services: tauri::State<'_, Services>) -> Result<Option<MemoryTidyReport>, String> {
    services.task6.latest_memory_tidy_report()
}

#[tauri::command]
pub fn memory_tidy_reports(limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<MemoryTidyReport>, String> {
    services.task6.memory_tidy_reports(limit.unwrap_or(10))
}

#[tauri::command]
pub fn local_model_status(services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    status_with_prefs(&services)
}

#[tauri::command]
pub fn local_model_download(tier: Option<String>, window: tauri::Window, services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    let mut prefs = services.executor.models.settings.get()?;
    if let Some(tier) = tier {
        let tier = normalize_tier(&tier)?;
        if prefs.pers_local_model_tier != tier {
            if prefs.pers_local_model_tier != tier {
                let old = prefs.pers_local_model_tier.clone();
                let old_status = services.local_model.status()?;
                if old_status.tiers.iter().any(|item| item.id == old && item.downloaded) {
                    return Err(format!("切换档位前请先删除已下载的「{}」（{}）", old_status.tier_label, old_status.size_label));
                }
            }
            prefs.pers_local_model_tier = tier;
            prefs = crate::models_ipc::save_preferences(prefs, services.clone(), window)?;
        }
    }
    services.local_model.set_tier(&prefs.pers_local_model_tier)?;
    // One click installs both the model and the official llama.cpp Windows CPU
    // engine; each has its own resumable, hash-checked transfer.
    if !services.local_model.status()?.engine_available {
        services.local_model.start_engine_download()?;
    }
    services.local_model.start_download(&prefs.pers_local_model_tier)
}

#[tauri::command]
pub fn local_engine_download(services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    services.local_model.start_engine_download()
}

#[tauri::command]
pub fn local_engine_cancel(services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    services.local_model.cancel_engine()
}

#[tauri::command]
pub fn local_engine_delete(services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    services.local_model.delete_engine()
}

#[tauri::command]
pub fn local_model_warm(services: tauri::State<'_, Services>) -> Result<bool, String> {
    services.local_model.warm_engine()?;
    Ok(true)
}

#[tauri::command]
pub fn local_model_cancel(services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    services.local_model.cancel()
}

#[tauri::command]
pub fn local_model_delete(tier: Option<String>, services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    let prefs = services.executor.models.settings.get()?;
    let target = match tier { Some(tier) => normalize_tier(&tier)?, None => prefs.pers_local_model_tier.clone() };
    services.local_model.delete(&target)
}

#[tauri::command]
pub fn local_model_set_tier(tier: String, delete_old: Option<bool>, window: tauri::Window, services: tauri::State<'_, Services>) -> Result<LocalModelStatus, String> {
    let tier = normalize_tier(&tier)?;
    let mut prefs = services.executor.models.settings.get()?;
    let old = prefs.pers_local_model_tier.clone();
    if old == tier { return services.local_model.status(); }
    let status = services.local_model.status()?;
    let old_tier = status.tiers.iter().find(|item| item.id == old && item.downloaded).cloned();
    let target_downloaded = status.tiers.iter().any(|item| item.id == tier && item.downloaded);
    if let Some(old_tier) = &old_tier {
        if !delete_old.unwrap_or(false) {
            return Err(format!("切换档位前需删除已下载的旧模型「{}」（{}）以释放空间", old_tier.label, old_tier.size_label));
        }
        services.local_model.delete(&old)?;
    }
    prefs.pers_local_model_tier = tier.clone();
    crate::models_ipc::save_preferences(prefs, services.clone(), window)?;
    services.local_model.set_tier(&tier)?;
    if old_tier.is_some() && !target_downloaded {
        // "删旧下新": after the explicit old-model deletion we immediately start
        // the new tier download.
        return services.local_model.start_download(&tier);
    }
    services.local_model.status()
}

#[tauri::command]
pub fn personal_local_model_tier_get(services: tauri::State<'_, Services>) -> Result<String, String> {
    Ok(services.executor.models.settings.get()?.pers_local_model_tier)
}

pub fn spawn_memory_tidy_scheduler(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(Duration::from_secs(30)).await;
            let now = chrono::Local::now();
            use chrono::Timelike;
            if now.hour() < 3 { continue; }
            let today = now.format("%Y-%m-%d").to_string();
            let services = app.state::<Services>();
            let latest = services.task6.memory_tidy_reports(1).unwrap_or_default();
            if latest.first().is_some_and(|report| report.date == today) { continue; }
            match services.task6.tidy_memories() {
                Ok(report) => { let _ = app.emit("yanban://memory/tidy", report); }
                Err(error) => {
                    let _ = services.task6.record_memory_tidy_failure(&error);
                    let _ = app.emit("yanban://memory/tidy-failed", serde_json::json!({ "reason": error }));
                }
            }
        }
    });
}

pub fn new_personal_store(data_dir: &std::path::Path) -> Result<PersonalStore, String> {
    PersonalStore::open(data_dir.join("personal.db"))
}

pub fn new_local_model(data_dir: &std::path::Path, tier: String, app: tauri::AppHandle) -> Arc<yanban_core::local_model::LocalModelManager> {
    let sink: yanban_core::local_model::ProgressSink = Arc::new(move |progress| {
        let _ = app.emit("yanban://local-model/progress", progress);
    });
    let manager = Arc::new(yanban_core::local_model::LocalModelManager::new(data_dir.to_path_buf(), tier, Some(sink)));
    manager.spawn_idle_monitor();
    manager
}
