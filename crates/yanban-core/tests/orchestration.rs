//! Task 8 orchestration core tests: real git worktrees, real topology, real
//! parallel scheduling, failure isolation, retry and expert selection.
use serde_json::json;
use std::collections::BTreeMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use yanban_core::orchestration::*;
use yanban_core::permission::{PermissionGate, PermissionMode};

fn temp_dir(tag: &str) -> PathBuf {
    static COUNTER: AtomicUsize = AtomicUsize::new(0);
    let sequence = COUNTER.fetch_add(1, Ordering::SeqCst);
    let dir = std::env::temp_dir().join(format!(
        "yanban-orch-{tag}-{}-{}-{}",
        std::process::id(),
        SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_nanos(),
        sequence
    ));
    std::fs::create_dir_all(&dir).unwrap();
    dir
}

fn git(repo: &Path, args: &[&str]) {
    let status = std::process::Command::new("git")
        .current_dir(repo)
        .args(args)
        .status()
        .expect("git command");
    assert!(status.success(), "git {:?} failed", args);
}

fn init_repo(files: &[(&str, &str)]) -> PathBuf {
    let repo = temp_dir("repo");
    git(&repo, &["init", "-q"]);
    git(&repo, &["config", "user.email", "test@yanban.local"]);
    git(&repo, &["config", "user.name", "Yanban Test"]);
    for (name, content) in files {
        std::fs::write(repo.join(name), content).unwrap();
    }
    git(&repo, &["add", "."]);
    git(&repo, &["commit", "-q", "-m", "base"]);
    repo
}

fn target() -> DispatchTarget {
    DispatchTarget {
        id: "model:test:test-model".into(),
        kind: "model".into(),
        name: "测试内置智能体".into(),
        available: true,
        status: "available".into(),
        detail: "test".into(),
        executable: None,
        channel_id: Some("test".into()),
        model: Some("test-model".into()),
        reasoning_effort: None,
        provider_override: None,
        env: BTreeMap::new(),
    }
}

fn planner(tasks: Vec<PlannedTask>) -> Planner {
    Arc::new(move |_goal, _targets| {
        let tasks = tasks.clone();
        Box::pin(async move {
            Ok(PlannedRun {
                tasks,
                planner: PlannerInfo { channel_id: "test".into(), model: "test-model".into(), provider: "test".into() },
            })
        })
    })
}

fn task(id: &str, title: &str, dependencies: Vec<String>) -> PlannedTask {
    PlannedTask {
        id: id.into(),
        title: title.into(),
        instruction: title.into(),
        acceptance: "文件内容正确".into(),
        dependencies,
        assignee: "model:test:test-model".into(),
        expert_hint: String::new(),
    }
}

async fn wait_terminal(manager: &OrchestrationManager, id: u64) -> OrchestrationRun {
    let started = std::time::Instant::now();
    loop {
        let run = manager.get_run(id).unwrap();
        if run.state != RunState::Running {
            return run;
        }
        assert!(started.elapsed() < Duration::from_secs(120), "run did not finish: {run:?}");
        tokio::time::sleep(Duration::from_millis(40)).await;
    }
}

#[tokio::test]
async fn parallel_tasks_use_separate_worktrees_and_summarize_both_files() {
    let repo = init_repo(&[("alpha.txt", "value=old-alpha\n"), ("beta.txt", "value=old-beta\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let agent: ModelAgent = Arc::new(|request: ModelAgentRequest| {
        Box::pin(async move {
            tokio::time::sleep(Duration::from_millis(350)).await;
            let (path, content) = if request.workdir.contains("wt-t1") {
                ("alpha.txt", "value=new-alpha")
            } else {
                ("beta.txt", "value=new-beta")
            };
            Ok(json!({
                "files": [{"path": path, "content": content}],
                "summary": format!("写入 {path}")
            }).to_string())
        })
    });
    let tasks = vec![task("t1", "修改 alpha", vec![]), task("t2", "修改 beta", vec![])];
    let manager = OrchestrationManager::new(data, planner(tasks), agent, gate);
    let run = manager.create_run("并行修改两个文件".into(), repo.to_string_lossy().to_string(), vec![target()], "full_access".into()).await.unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    assert_eq!(run.tasks.len(), 2);
    let t1 = &run.tasks[0];
    let t2 = &run.tasks[1];
    assert!(t1.worktree_path.is_some() && t2.worktree_path.is_some());
    assert_ne!(t1.worktree_path, t2.worktree_path);
    assert!(Path::new(t1.worktree_path.as_ref().unwrap()).exists());
    assert_eq!(t1.changed_files, vec!["alpha.txt"]);
    assert_eq!(t2.changed_files, vec!["beta.txt"]);
    let overlap = t1.started_at_ms.unwrap() <= t2.finished_at_ms.unwrap() && t2.started_at_ms.unwrap() <= t1.finished_at_ms.unwrap();
    assert!(overlap, "independent tasks must overlap: {:?} {:?}", (t1.started_at_ms, t1.finished_at_ms), (t2.started_at_ms, t2.finished_at_ms));
    let summary = run.summary.as_ref().unwrap();
    assert_eq!(summary.succeeded, 2);
    assert!(summary.merged);
    assert!(summary.merged_files.contains(&"alpha.txt".to_string()));
    assert!(summary.merged_files.contains(&"beta.txt".to_string()));
    assert!(summary.report.contains("alpha.txt") && summary.report.contains("beta.txt"));
    assert_eq!(std::fs::read_to_string(repo.join("alpha.txt")).unwrap(), "value=new-alpha");
    assert_eq!(std::fs::read_to_string(repo.join("beta.txt")).unwrap(), "value=new-beta");
}

#[tokio::test]
async fn dependent_task_waits_for_prerequisite() {
    let repo = init_repo(&[("seed.txt", "seed\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let agent: ModelAgent = Arc::new(|request: ModelAgentRequest| {
        Box::pin(async move {
            let first = request.workdir.contains("wt-t1");
            if first {
                tokio::time::sleep(Duration::from_millis(250)).await;
            }
            let path = if first { "first.txt" } else { "second.txt" };
            Ok(json!({"files": [{"path": path, "content": "done"}], "summary": "ok"}).to_string())
        })
    });
    let tasks = vec![task("t1", "第一步", vec![]), task("t2", "第二步", vec!["t1".into()])];
    let manager = OrchestrationManager::new(data, planner(tasks), agent, gate);
    let run = manager.create_run("顺序目标".into(), repo.to_string_lossy().to_string(), vec![target()], "full_access".into()).await.unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    let t1 = &run.tasks[0];
    let t2 = &run.tasks[1];
    assert!(t2.started_at_ms.unwrap() >= t1.finished_at_ms.unwrap(), "dependent started before prerequisite finished: {:?}", (t2.started_at_ms, t1.finished_at_ms));
}

#[tokio::test]
async fn failed_task_isolated_then_retry_updates_summary() {
    let repo = init_repo(&[("a.txt", "a\n"), ("b.txt", "b\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let attempts = Arc::new(Mutex::new(BTreeMap::<String, usize>::new()));
    let agent: ModelAgent = Arc::new(move |request: ModelAgentRequest| {
        let attempts = attempts.clone();
        Box::pin(async move {
            let first = request.workdir.contains("wt-t1");
            let path = if first { "a.txt" } else { "b.txt" };
            let count = {
                let mut map = attempts.lock().unwrap();
                let count = map.entry(request.workdir.clone()).or_insert(0);
                *count += 1;
                *count
            };
            if first && count == 1 {
                return Ok("这不是 JSON".into());
            }
            if !first {
                tokio::time::sleep(Duration::from_millis(200)).await;
            }
            Ok(json!({"files": [{"path": path, "content": "updated"}], "summary": "updated"}).to_string())
        })
    });
    let tasks = vec![task("t1", "会失败的修改", vec![]), task("t2", "不受影响的修改", vec![])];
    let manager = OrchestrationManager::new(data, planner(tasks), agent, gate);
    let run = manager.create_run("失败隔离".into(), repo.to_string_lossy().to_string(), vec![target()], "full_access".into()).await.unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Failed);
    assert_eq!(run.tasks[0].status, TaskStatus::Failed);
    assert_eq!(run.tasks[1].status, TaskStatus::Done, "other task must continue after a failure");
    assert_eq!(run.summary.as_ref().unwrap().failed, 1);
    let retried = manager.retry_task(run.id, "t1").await.unwrap();
    assert_eq!(retried.state, RunState::Running);
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    assert_eq!(run.tasks[0].status, TaskStatus::Done);
    assert_eq!(run.tasks[0].attempts, 2);
    assert_eq!(run.summary.as_ref().unwrap().succeeded, 2);
    assert_eq!(run.summary.as_ref().unwrap().failed, 0);
}

#[tokio::test]
async fn at_least_four_independent_tasks_run_concurrently() {
    let repo = init_repo(&[("base.txt", "base\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let counter = Arc::new(AtomicUsize::new(0));
    let peak = Arc::new(AtomicUsize::new(0));
    let peak_check = peak.clone();
    let agent: ModelAgent = Arc::new(move |request: ModelAgentRequest| {
        let counter = counter.clone();
        let peak = peak.clone();
        Box::pin(async move {
            let current = counter.fetch_add(1, Ordering::SeqCst) + 1;
            peak.fetch_max(current, Ordering::SeqCst);
            tokio::time::sleep(Duration::from_millis(320)).await;
            counter.fetch_sub(1, Ordering::SeqCst);
            let name = request.workdir.rsplit(['\\', '/']).next().unwrap_or("x").to_string();
            Ok(json!({"files": [{"path": format!("{name}.txt"), "content": "ok"}], "summary": "ok"}).to_string())
        })
    });
    let tasks = (1..=5).map(|index| task(&format!("t{index}"), &format!("独立任务 {index}"), vec![])).collect();
    let manager = OrchestrationManager::new(data, planner(tasks), agent, gate);
    let run = manager.create_run("五个独立任务".into(), repo.to_string_lossy().to_string(), vec![target()], "full_access".into()).await.unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    assert!(peak_check.load(Ordering::SeqCst) >= 4, "peak concurrency was {}", peak_check.load(Ordering::SeqCst));
    assert_eq!(run.summary.as_ref().unwrap().succeeded, 5);
}

fn target_with(id: &str, name: &str, channel: &str, model: &str) -> DispatchTarget {
    DispatchTarget {
        id: id.into(),
        kind: "model".into(),
        name: name.into(),
        available: true,
        status: "available".into(),
        detail: "test".into(),
        executable: None,
        channel_id: Some(channel.into()),
        model: Some(model.into()),
        reasoning_effort: None,
        provider_override: None,
        env: BTreeMap::new(),
    }
}

#[tokio::test]
async fn reassign_moves_failed_task_to_another_agent_and_runs_it() {
    let repo = init_repo(&[("c.txt", "old\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let agent: ModelAgent = Arc::new(|request: ModelAgentRequest| {
        Box::pin(async move {
            if request.model == "first" {
                return Err("模拟首次指派失败".into());
            }
            Ok(json!({"files": [{"path": "c.txt", "content": "reassigned"}], "summary": "改派后写入"}).to_string())
        })
    });
    let first = target_with("model:test:first", "第一模型", "test", "first");
    let second = target_with("model:test:second", "第二模型", "test", "second");
    let mut planned = task("t1", "会失败的任务", vec![]);
    planned.assignee = first.id.clone();
    let manager = OrchestrationManager::new(data, planner(vec![planned]), agent, gate);
    let run = manager
        .create_run(
            "改派目标".into(),
            repo.to_string_lossy().to_string(),
            vec![first, second.clone()],
            "full_access".into(),
        )
        .await
        .unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Failed);
    assert_eq!(run.tasks[0].status, TaskStatus::Failed);

    let unavailable = DispatchTarget {
        id: "model:missing".into(),
        kind: "model".into(),
        name: "不存在模型".into(),
        available: false,
        status: "not_found".into(),
        detail: "未找到该模型".into(),
        executable: None,
        channel_id: None,
        model: None,
        reasoning_effort: None,
        provider_override: None,
        env: BTreeMap::new(),
    };
    let error = manager.reassign_task(run.id, "t1", &unavailable).await.unwrap_err();
    assert!(error.contains("指派不可用"), "unexpected error: {error}");

    let run = manager.reassign_task(run.id, "t1", &second).await.unwrap();
    assert_eq!(run.state, RunState::Running);
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    assert_eq!(run.tasks[0].status, TaskStatus::Done);
    assert_eq!(run.tasks[0].assignee.name, "第二模型");
    assert_eq!(run.tasks[0].attempts, 2);
    assert_eq!(std::fs::read_to_string(repo.join("c.txt")).unwrap(), "reassigned");
}

#[tokio::test]
async fn retry_unblocks_transitive_dependents() {
    let repo = init_repo(&[("seed.txt", "seed\n")]);
    let data = temp_dir("data");
    let gate = Arc::new(PermissionGate::open(data.join("perm"), PermissionMode::FullAccess).unwrap());
    let attempts = Arc::new(Mutex::new(BTreeMap::<String, usize>::new()));
    let agent: ModelAgent = Arc::new(move |request: ModelAgentRequest| {
        let attempts = attempts.clone();
        Box::pin(async move {
            let first = request.workdir.contains("wt-t1");
            let count = {
                let mut map = attempts.lock().unwrap();
                let count = map.entry(request.workdir.clone()).or_insert(0);
                *count += 1;
                *count
            };
            if first && count == 1 {
                return Err("第一次写入失败".into());
            }
            let name = request.workdir.rsplit(['\\', '/']).next().unwrap_or("x").to_string();
            Ok(json!({"files": [{"path": format!("{name}.txt"), "content": "ok"}], "summary": "ok"}).to_string())
        })
    });
    let tasks = vec![
        task("t1", "根任务", vec![]),
        task("t2", "中间任务", vec!["t1".into()]),
        task("t3", "末端任务", vec!["t2".into()]),
    ];
    let manager = OrchestrationManager::new(data, planner(tasks), agent, gate);
    let run = manager
        .create_run("传递依赖".into(), repo.to_string_lossy().to_string(), vec![target()], "full_access".into())
        .await
        .unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Failed);
    assert_eq!(run.tasks[0].status, TaskStatus::Failed);
    assert_eq!(run.tasks[1].status, TaskStatus::Blocked);
    assert_eq!(run.tasks[2].status, TaskStatus::Blocked);

    manager.retry_task(run.id, "t1").await.unwrap();
    let run = wait_terminal(&manager, run.id).await;
    assert_eq!(run.state, RunState::Done);
    assert!(run.tasks.iter().all(|task| task.status == TaskStatus::Done), "{:?}", run.tasks);
}

#[test]
fn expert_selection_uses_real_packaged_library() {
    let task = OrchestrationTask {
        id: "t1".into(),
        title: "前端页面实现".into(),
        instruction: "实现前端页面并完成交互".into(),
        acceptance: "页面可用".into(),
        dependencies: vec![],
        expert_hint: "前端工程".into(),
        assignee: Assignee {
            target_id: "codex".into(),
            kind: "codex".into(),
            name: "Codex".into(),
            executable: Some("codex.exe".into()),
            channel_id: None,
            model: None,
            reasoning_effort: None,
            provider_override: None,
            available: true,
            status: "available".into(),
            env: BTreeMap::new(),
        },
        expert_id: None,
        expert_name: None,
        expert_department: None,
        delivery_hold: String::new(),
        expert_prompt: String::new(),
        status: TaskStatus::Pending,
        attempts: 0,
        worktree_path: None,
        branch: None,
        pid: None,
        handle: None,
        started_at_ms: None,
        finished_at_ms: None,
        duration_ms: None,
        output: String::new(),
        error: None,
        changed_files: vec![],
        diff_summary: String::new(),
        logs: vec![],
        attempt_history: vec![],
    };
    let (expert, source) = select_expert("实现一个前端页面", &task).expect("expert");
    assert!(source == "agency-agents-zh" || source == "builtin");
    assert!(!expert.id.is_empty() && !expert.system_prompt.is_empty());
    assert_eq!(yanban_core::expert_catalog::agency_experts().len(), 328);
    assert_eq!(
        yanban_core::experts::builtin_catalog().len() + yanban_core::expert_catalog::agency_experts().len(),
        341
    );
}
