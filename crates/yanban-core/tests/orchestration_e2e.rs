//! 编排器端到端测试（真实执行 `codex exec`，非 mock）。
//!
//! 默认 `#[ignore]`：需要本机已登录的 codex、可写 git、模型调用会消耗时间与
//! 用户 codex 额度。用下面命令显式运行并查看真实执行记录：
//!   YANBAN_CODEX_SANDBOX=bypass \
//!   cargo test -p yanban-core --test orchestration_e2e -- --ignored --nocapture --test-threads=1
//!
//! 成功用例：真实创建 hello.txt → 收到 worker_done(ok) → verify_task 通过。
//! 失败用例：codex 非 0 退出（非法模型）→ worker_done(failed) → 任务 Failed，错误明确。

use std::path::PathBuf;
use std::process::Command;
use std::sync::Arc;
use std::time::{Duration, Instant};

use yanban_core::orchestration::{
    AgentHandle, CodexCliExecutor, Gate, OrchEvent, Orchestrator, TaskSpec, VerifyRule,
};

fn unique_dir(tag: &str) -> PathBuf {
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_nanos();
    std::env::temp_dir().join(format!("yanban-e2e-{tag}-{nanos}"))
}

fn init_repo() -> PathBuf {
    let dir = unique_dir("repo");
    std::fs::create_dir_all(&dir).unwrap();
    let run = |args: &[&str]| {
        let out = Command::new("git").current_dir(&dir).args(args).output().unwrap();
        assert!(out.status.success(), "git {:?} 失败：{}", args, String::from_utf8_lossy(&out.stderr));
    };
    run(&["init", "-q"]);
    run(&["config", "user.email", "e2e@yanban.local"]);
    run(&["config", "user.name", "yanban-e2e"]);
    std::fs::write(dir.join("README.md"), "init\n").unwrap();
    run(&["add", "-A"]);
    run(&["commit", "-qm", "init"]);
    dir
}

/// 驱动一个 run 直到所有任务终态或超时；返回是否观察到流式事件。
fn drive(orch: &Orchestrator, run_id: &str, budget: Duration) -> bool {
    let noop = |_h: &AgentHandle| Ok(());
    let start = Instant::now();
    let mut saw_stream = false;
    loop {
        let events = orch.tick(run_id).expect("tick");
        for ev in &events {
            if let OrchEvent::Stream { .. } = ev {
                saw_stream = true;
            }
            if let OrchEvent::WorkerDone { task_id, status, exit_code, .. } = ev {
                println!("[e2e] worker_done task={task_id} status={status:?} exit={exit_code:?}");
            }
        }
        let _ = orch.dispatch_ready(run_id, &noop);
        let view = orch.snapshot(run_id).unwrap();
        let active = view.tasks.iter().any(|t| matches!(t.state.as_str(), "ready" | "dispatched" | "running"));
        if !active {
            return saw_stream;
        }
        if start.elapsed() > budget {
            panic!("E2E 超时：run 仍有活跃任务。snapshot={:?}", view.tasks.iter().map(|t| (&t.state, &t.summary)).collect::<Vec<_>>());
        }
        std::thread::sleep(Duration::from_millis(700));
    }
}

#[test]
#[ignore = "需要真实 codex 登录 + 网络 + 时间；用 --ignored 显式运行"]
fn e2e_codex_success_creates_file_and_verifies() {
    let repo = init_repo();
    let data = unique_dir("data");
    // bypass 便于在自动化外层隔离环境中稳定跑真实 codex；仍是真实 codex 执行。
    let executor = Arc::new(CodexCliExecutor::new("codex", true, vec![]));
    let orch = Orchestrator::open_with(&data, executor).expect("open orchestrator");

    let view = orch.create_run("创建 hello.txt 并校验", &repo).expect("create_run");
    let run_id = view.run_id.clone();
    let task_id = orch
        .add_task(
            &run_id,
            TaskSpec {
                title: "hello".into(),
                prompt: "Create a file named hello.txt in the current working directory with exactly the content: hi from codex . Do not add a trailing newline if possible. Then report done.".into(),
                depends_on: vec![],
                gate: Gate::Auto,
                timeout_secs: 240,
                keep_worktree: true,
                verify: VerifyRule::FilesExist(vec![("hello.txt".into(), Some("hi from codex".into()))]),
            },
        )
        .expect("add_task");

    let saw_stream = drive(&orch, &run_id, Duration::from_secs(300));
    let snapshot = orch.snapshot(&run_id).expect("snapshot");
    let task = snapshot.tasks.iter().find(|t| t.task_id == task_id).unwrap();
    println!("[e2e] 最终状态={} summary={:?}", task.state, task.summary);
    assert_eq!(task.state, "done", "任务应完成，实际 {}", task.state);

    // worktree 中真实文件存在且内容匹配。
    let worktree = task.worktree.clone().expect("应有 worktree");
    let hello = std::fs::read_to_string(PathBuf::from(&worktree).join("hello.txt"));
    assert!(hello.is_ok(), "worktree 应存在 hello.txt");
    assert!(hello.unwrap().contains("hi from codex"));

    // V 层确定性验收通过。
    let verdict = orch.verify_task(&run_id, task_id).expect("verify");
    assert!(verdict.passed, "verify 应通过，detail={}", verdict.detail);

    // inbox 收到 ok 的 worker_done。
    let (messages, _cursor) = orch.poll_inbox(&run_id, 0).expect("inbox");
    assert!(
        messages.iter().any(|m| m.task_id == task_id && m.payload.get("status").and_then(|v| v.as_str()) == Some("ok")),
        "inbox 应有 ok 的 worker_done，实际 {messages:?}"
    );
    assert!(saw_stream, "应至少收到一条流式 worker-stream 行");

    println!("[e2e] PASS success: worktree={worktree}");
    let _ = std::fs::remove_dir_all(&repo);
}

#[test]
#[ignore = "需要真实 codex 登录；用 --ignored 显式运行"]
fn e2e_codex_failure_reports_explicit_error() {
    let repo = init_repo();
    let data = unique_dir("data2");
    // 用非法模型让 codex 非 0 退出（真实失败路径，而非 mock）。
    let executor = Arc::new(CodexCliExecutor::new(
        "codex",
        true,
        vec!["-m".to_string(), "definitely-not-a-real-model-xyz".to_string()],
    ));
    let orch = Orchestrator::open_with(&data, executor).expect("open orchestrator");

    let view = orch.create_run("触发失败", &repo).expect("create_run");
    let run_id = view.run_id.clone();
    let task_id = orch
        .add_task(
            &run_id,
            TaskSpec {
                title: "failing".into(),
                prompt: "say hi".into(),
                depends_on: vec![],
                gate: Gate::Auto,
                timeout_secs: 120,
                keep_worktree: false,
                verify: VerifyRule::NonEmptyCommit,
            },
        )
        .expect("add_task");

    let _ = drive(&orch, &run_id, Duration::from_secs(180));
    let snapshot = orch.snapshot(&run_id).expect("snapshot");
    let task = snapshot.tasks.iter().find(|t| t.task_id == task_id).unwrap();
    println!("[e2e] 失败路径 状态={} reason={:?}", task.state, task.reason);
    assert_eq!(task.state, "failed", "应判失败");

    let (messages, _) = orch.poll_inbox(&run_id, 0).expect("inbox");
    let done = messages
        .iter()
        .find(|m| m.task_id == task_id && m.kind == yanban_core::orchestration::MessageKind::WorkerDone)
        .expect("应有 worker_done 消息");
    let status = done.payload.get("status").and_then(|v| v.as_str()).unwrap_or("");
    assert_eq!(status, "failed", "worker_done 应为 failed");
    // 错误信息应明确（exit code 或模型错误），不得误报成功。
    let payload_str = done.payload.to_string();
    println!("[e2e] worker_done payload={payload_str}");
    assert!(payload_str.contains("exit_code") || payload_str.contains("reason"));

    println!("[e2e] PASS failure");
    let _ = std::fs::remove_dir_all(&repo);
}
