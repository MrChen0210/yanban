//! 桌面端编排器 IPC：Tauri 命令 + worker 独立窗口 + 后台调度引擎。
//!
//! * `orchestration_*` 命令暴露 Run/Task 的创建、派发、快照、inbox、gate、取消、
//!   追问给前端总控面板。
//! * `orchestration_dispatch` 在派发后异步创建独立 worker 窗口
//!   （`WebviewWindowBuilder` + `worker.html?run=..&task=..`）。窗口 label 稳定为
//!   `worker-<run_id>-<task_id>`，重启后依 run.json 可重建。
//! * 后台引擎循环周期 tick 每个 run：拉流 → emit `worker-stream`；完成 → emit
//!   `worker-done`；依赖变化 → emit `orchestration-updated`；并 dispatch_ready
//!   推进 DAG（受并发 3 限制）。

use serde::Serialize;
use tauri::{AppHandle, Emitter, Manager, State};

use yanban_core::orchestration::{
    AgentHandle, DispatchReceipt, InboxPage, OrchEvent, Orchestrator, RunView, TaskId, TaskSpec, Verdict,
};

use crate::Services;

#[derive(Serialize, Clone)]
struct WorkerStreamPayload {
    run_id: String,
    task_id: u64,
    line: String,
}

#[derive(Serialize, Clone)]
struct WorkerDonePayload {
    run_id: String,
    task_id: u64,
    status: String,
    exit_code: Option<i32>,
    reason: Option<String>,
}

fn orchestrator<'a>(services: &'a State<'_, Services>) -> &'a Orchestrator {
    &services.orchestrator
}

#[tauri::command]
pub fn orchestration_create_run(goal: String, repo_path: String, services: State<'_, Services>) -> Result<RunView, String> {
    let view = orchestrator(&services).create_run(&goal, std::path::Path::new(&repo_path))?;
    let _ = services.app.emit("orchestration-updated", &view.run_id);
    Ok(view)
}

#[tauri::command]
pub fn orchestration_add_task(run_id: String, spec: TaskSpec, services: State<'_, Services>) -> Result<TaskId, String> {
    let task_id = orchestrator(&services).add_task(&run_id, spec)?;
    let _ = services.app.emit("orchestration-updated", &run_id);
    Ok(task_id)
}

#[tauri::command]
pub fn orchestration_dispatch(
    run_id: String,
    task_id: u64,
    app: AppHandle,
    services: State<'_, Services>,
) -> Result<DispatchReceipt, String> {
    let noop = |_h: &AgentHandle| Ok(());
    let receipt = orchestrator(&services).dispatch(&run_id, task_id, &noop)?;
    // 窗口创建放到异步运行时（同步命令里建 WebView 在 Windows 会死锁）。
    let handle = receipt.handle.clone();
    let app_for_window = app.clone();
    tauri::async_runtime::spawn(async move {
        if let Err(error) = open_worker_window(&app_for_window, &handle) {
            crate::diag::log(format!("open worker window failed: {error}"));
        }
    });
    let _ = app.emit("orchestration-updated", &run_id);
    Ok(receipt)
}

#[tauri::command]
pub fn orchestration_snapshot(run_id: String, services: State<'_, Services>) -> Result<RunView, String> {
    orchestrator(&services).snapshot(&run_id)
}

#[tauri::command]
pub fn orchestration_list_runs(services: State<'_, Services>) -> Result<Vec<RunView>, String> {
    orchestrator(&services).list_runs()
}

#[tauri::command]
pub fn orchestration_inbox(run_id: String, cursor: u64, services: State<'_, Services>) -> Result<InboxPage, String> {
    let (messages, cursor) = orchestrator(&services).poll_inbox(&run_id, cursor)?;
    Ok(InboxPage { messages, cursor })
}

#[tauri::command]
pub fn orchestration_gate(run_id: String, task_id: u64, approve: bool, note: String, services: State<'_, Services>) -> Result<RunView, String> {
    let view = orchestrator(&services).gate(&run_id, task_id, approve, &note)?;
    let _ = services.app.emit("orchestration-updated", &run_id);
    Ok(view)
}

#[tauri::command]
pub fn orchestration_cancel(run_id: String, task_id: u64, services: State<'_, Services>) -> Result<RunView, String> {
    let view = orchestrator(&services).cancel_task(&run_id, task_id)?;
    let _ = services.app.emit("orchestration-updated", &run_id);
    Ok(view)
}

#[tauri::command]
pub fn orchestration_send(run_id: String, task_id: u64, text: String, services: State<'_, Services>) -> Result<(), String> {
    orchestrator(&services).send_to_worker(&run_id, task_id, &text)
}

#[tauri::command]
pub fn orchestration_verify(run_id: String, task_id: u64, services: State<'_, Services>) -> Result<Verdict, String> {
    orchestrator(&services).verify_task(&run_id, task_id)
}

/// 创建（或聚焦）worker 终端窗口。label 稳定 = `worker-<run_id>-<task_id>`。
pub fn open_worker_window(app: &AppHandle, handle: &AgentHandle) -> Result<(), String> {
    if let Some(existing) = app.get_webview_window(&handle.window_label) {
        let _ = existing.show();
        let _ = existing.unminimize();
        let _ = existing.set_focus();
        return Ok(());
    }
    let url = format!("worker.html?run={}&task={}", handle.run_id, handle.task_id);
    let window = tauri::WebviewWindowBuilder::new(app, &handle.window_label, tauri::WebviewUrl::App(url.into()))
        .title(format!("Worker · 任务 {}", handle.task_id))
        .inner_size(760.0, 560.0)
        .min_inner_size(420.0, 300.0)
        .build()
        .map_err(|e| format!("创建 worker 窗口失败：{e}"))?;
    let _ = window.set_focus();
    Ok(())
}

/// 后台调度引擎：周期 tick 所有 run，派发 Ready 任务、开窗、转发事件。
pub fn spawn_engine(app: AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(std::time::Duration::from_millis(1200)).await;
            let runs = {
                let services = app.state::<Services>();
                services.orchestrator.list_runs().unwrap_or_default()
            };
            for run in runs {
                let run_id = run.run_id.clone();

                // 1) 状态机推进 + 事件转发。
                let events = {
                    let services = app.state::<Services>();
                    services.orchestrator.tick(&run_id).unwrap_or_default()
                };
                let mut changed = false;
                for event in events {
                    match event {
                        OrchEvent::Stream { run_id, task_id, line } => {
                            let _ = app.emit(
                                "worker-stream",
                                WorkerStreamPayload { run_id, task_id, line },
                            );
                        }
                        OrchEvent::WorkerDone { run_id, task_id, status, exit_code, reason } => {
                            let _ = app.emit(
                                "worker-done",
                                WorkerDonePayload {
                                    run_id,
                                    task_id,
                                    status: format!("{status:?}").to_lowercase(),
                                    exit_code,
                                    reason,
                                },
                            );
                            changed = true;
                        }
                        OrchEvent::StateChanged { .. } | OrchEvent::RunUpdated { .. } | OrchEvent::Dispatched { .. } => {
                            changed = true;
                        }
                    }
                }

                // 2) 派发 Ready 任务，并在异步上下文里开窗。
                let dispatch_targets = {
                    let services = app.state::<Services>();
                    services
                        .orchestrator
                        .snapshot(&run_id)
                        .map(|v| v.tasks.into_iter().filter(|t| t.state == "ready").map(|t| t.task_id).collect::<Vec<_>>())
                        .unwrap_or_default()
                };
                for task_id in dispatch_targets {
                    let noop = |_h: &AgentHandle| Ok(());
                    let receipt = {
                        let services = app.state::<Services>();
                        services.orchestrator.dispatch(&run_id, task_id, &noop)
                    };
                    if let Ok(receipt) = receipt {
                        changed = true;
                        if let Err(error) = open_worker_window(&app, &receipt.handle) {
                            crate::diag::log(format!("engine open worker window failed: {error}"));
                        }
                    }
                }

                if changed {
                    let _ = app.emit("orchestration-updated", &run_id);
                }
            }
        }
    });
}
