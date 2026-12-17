//! yanban-orchestrate：Orca 式编排器的命令行瘦客户端。
//!
//! 与桌面端共享同一个 `Orchestrator` / `RunStore`（run.json + inbox.jsonl +
//! worker 日志），句柄持久化在 run.json。命令：
//!   run-create / task-create / dispatch / worker-done / check / gate / worker-read
//!
//! `dispatch` 在本进程内真正拉起 `codex exec` 并跑到达成终态（阻塞），把
//! `worker_done` 写入 inbox；因此无需常驻守护进程即可演示完整链路。

use std::path::PathBuf;
use std::thread::sleep;
use std::time::{Duration, Instant};

use yanban_core::orchestration::{
    AgentHandle, DoneStatus, Gate, Orchestrator, RunView, TaskSpec, VerifyRule, WorkerDone,
};

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let result = dispatch_cmd(&args);
    match result {
        Ok(()) => {}
        Err(e) => {
            eprintln!("错误：{e}");
            std::process::exit(1);
        }
    }
}

fn usage() -> String {
    "用法：\n\
     yanban-orchestrate run-create <data_dir> <repo_root> <goal...>\n\
     yanban-orchestrate task-create <data_dir> <run_id> <title> <prompt...> [--depends 1,2] [--gate auto|manual] [--timeout N] [--keep-worktree] [--verify-files file[=contains],file2]\n\
     yanban-orchestrate dispatch <data_dir> <run_id> [task_id]\n\
     yanban-orchestrate worker-done <data_dir> <run_id> <task_id> <ok|failed> [exit_code] [summary...]\n\
     yanban-orchestrate check <data_dir> <run_id>\n\
     yanban-orchestrate gate <data_dir> <run_id> <task_id> <approve|reject> [note...]\n\
     yanban-orchestrate worker-read <data_dir> <run_id> <task_id>"
        .to_string()
}

fn dispatch_cmd(args: &[String]) -> Result<(), String> {
    let Some(cmd) = args.first().map(String::as_str) else {
        return Err(usage());
    };
    match cmd {
        "run-create" => {
            let (data, repo, goal) = match args {
                [_, data, repo, goal @ ..] if !goal.is_empty() => (data, repo, goal.join(" ")),
                _ => return Err(usage()),
            };
            let orch = open(data)?;
            let view = orch.create_run(&goal, &PathBuf::from(repo))?;
            println!("run_id={}", view.run_id);
            println!("base_commit={}", view.base_commit);
            Ok(())
        }
        "task-create" => cmd_task_create(args),
        "dispatch" => cmd_dispatch(args),
        "worker-done" => cmd_worker_done(args),
        "check" => cmd_check(args),
        "gate" => cmd_gate(args),
        "worker-read" => cmd_worker_read(args),
        other => Err(format!("未知命令 {other}\n{}", usage())),
    }
}

fn open(data: &str) -> Result<Orchestrator, String> {
    Orchestrator::open(data).map_err(|e| format!("打开编排器失败：{e}"))
}

fn cmd_task_create(args: &[String]) -> Result<(), String> {
    if args.len() < 5 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let title = &args[3];
    let prompt = &args[4];

    let mut depends_on = Vec::new();
    let mut gate = Gate::Auto;
    let mut timeout_secs = 900u64;
    let mut keep_worktree = false;
    let mut verify = VerifyRule::NonEmptyCommit;

    let mut i = 5;
    while i < args.len() {
        match args[i].as_str() {
            "--depends" => {
                i += 1;
                let raw = args.get(i).ok_or("--depends 缺少取值")?;
                depends_on = raw
                    .split(',')
                    .filter(|s| !s.trim().is_empty())
                    .map(|s| s.trim().parse::<u64>().map_err(|_| format!("非法依赖 id：{s}")))
                    .collect::<Result<Vec<_>, _>>()?;
            }
            "--gate" => {
                i += 1;
                gate = match args.get(i).map(String::as_str) {
                    Some("manual") => Gate::Manual,
                    Some("auto") | None => Gate::Auto,
                    Some(other) => return Err(format!("非法 gate：{other}")),
                };
            }
            "--timeout" => {
                i += 1;
                timeout_secs = args.get(i).ok_or("--timeout 缺少取值")?.parse().map_err(|_| "--timeout 需为整数")?;
            }
            "--keep-worktree" => keep_worktree = true,
            "--verify-files" => {
                i += 1;
                let raw = args.get(i).ok_or("--verify-files 缺少取值")?;
                let files = raw
                    .split(',')
                    .filter(|s| !s.trim().is_empty())
                    .map(|entry| match entry.split_once('=') {
                        Some((path, contains)) => (path.trim().to_string(), Some(contains.to_string())),
                        None => (entry.trim().to_string(), None),
                    })
                    .collect::<Vec<_>>();
                verify = VerifyRule::FilesExist(files);
            }
            other => return Err(format!("未知选项 {other}\n{}", usage())),
        }
        i += 1;
    }

    let orch = open(data)?;
    let task_id = orch.add_task(
        run_id,
        TaskSpec {
            title: title.clone(),
            prompt: prompt.clone(),
            depends_on,
            gate,
            timeout_secs,
            keep_worktree,
            verify,
        },
    )?;
    println!("task_id={task_id}");
    Ok(())
}

fn cmd_dispatch(args: &[String]) -> Result<(), String> {
    if args.len() < 3 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let only_task = args.get(3).and_then(|s| s.parse::<u64>().ok());
    let orch = open(data)?;

    let noop = |_h: &AgentHandle| Ok(());
    if let Some(tid) = only_task {
        let _ = orch.dispatch(run_id, tid, &noop);
    }

    // 驱动整个 DAG：tick → dispatch_ready → 拉流 → 直到无活跃任务或总预算耗尽。
    let started = Instant::now();
    let budget = Duration::from_secs(2 * 60 * 60); // Run 总预算 2h
    let mut idle_ticks = 0;
    loop {
        let events = orch.tick(run_id)?;
        for ev in &events {
            if let yanban_core::orchestration::OrchEvent::Stream { task_id, line, .. } = ev {
                println!("[stream task={task_id}] {line}");
            }
        }
        let _ = orch.dispatch_ready(run_id, &noop);
        let view = orch.snapshot(run_id)?;
        let active = view.tasks.iter().any(|t| {
            matches!(t.state.as_str(), "dispatched" | "running" | "ready")
        });
        if !active {
            idle_ticks += 1;
            if idle_ticks >= 2 {
                print_run_summary(&view);
                return Ok(());
            }
        } else {
            idle_ticks = 0;
        }
        if started.elapsed() > budget {
            return Err("Run 总预算（2h）耗尽，仍有未完成任务".into());
        }
        sleep(Duration::from_millis(800));
    }
}

fn print_run_summary(view: &RunView) {
    println!("--- run {} 状态 {} ---", view.run_id, view.status);
    for t in &view.tasks {
        println!(
            "task {} [{}] gate={} exit={:?} verdict={:?} summary={}",
            t.task_id,
            t.state,
            t.gate,
            t.exit_code,
            t.verdict_passed,
            t.summary.clone().unwrap_or_default()
        );
        if let Some(reason) = &t.reason {
            println!("  reason: {reason}");
        }
    }
}

fn cmd_worker_done(args: &[String]) -> Result<(), String> {
    if args.len() < 5 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let task_id: u64 = args[3].parse().map_err(|_| "task_id 需为整数")?;
    let status = match args[4].as_str() {
        "ok" | "succeeded" | "success" => DoneStatus::Ok,
        "failed" | "fail" => DoneStatus::Failed,
        other => return Err(format!("非法状态 {other}")),
    };
    let exit_code = args.get(5).and_then(|s| s.parse::<i32>().ok());
    let summary = if args.len() > 6 { args[6..].join(" ") } else { String::new() };

    let orch = open(data)?;
    // 外部 worker 汇报 / 人工补录：应用 worker_done（写 inbox + 落任务状态）。
    let done = WorkerDone {
        run_id: run_id.clone(),
        task_id,
        status,
        exit_code,
        summary,
        commit: None,
        changed_files: Vec::new(),
        log_ref: format!("workers/{task_id}/log.ndjson"),
        reason: None,
        at_ms: now_ms(),
        verified: false,
    };
    let view = orch.apply_worker_done(run_id, done)?;
    print_run_summary(&view);
    Ok(())
}

fn cmd_check(args: &[String]) -> Result<(), String> {
    if args.len() < 3 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let orch = open(data)?;
    let view = orch.snapshot(run_id)?;
    print_run_summary(&view);
    let (messages, cursor) = orch.poll_inbox(run_id, view.inbox_cursor)?;
    println!("inbox 新消息 {} 条 cursor={}", messages.len(), cursor);
    for m in messages {
        println!("  seq={} task={} kind={:?} {}", m.seq, m.task_id, m.kind, m.payload);
    }
    let verdicts = orch.collect(run_id)?;
    println!("collect：status={} passed={}", verdicts.status, verdicts.passed);
    Ok(())
}

fn cmd_gate(args: &[String]) -> Result<(), String> {
    if args.len() < 5 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let task_id: u64 = args[3].parse().map_err(|_| "task_id 需为整数")?;
    let approve = match args[4].as_str() {
        "approve" | "yes" | "true" => true,
        "reject" | "no" | "false" => false,
        other => return Err(format!("非法 gate 动作 {other}")),
    };
    let note = if args.len() > 5 { args[5..].join(" ") } else { String::new() };
    let orch = open(data)?;
    let view = orch.gate(run_id, task_id, approve, &note)?;
    print_run_summary(&view);
    Ok(())
}

fn cmd_worker_read(args: &[String]) -> Result<(), String> {
    if args.len() < 4 {
        return Err(usage());
    }
    let data = &args[1];
    let run_id = &args[2];
    let task_id: u64 = args[3].parse().map_err(|_| "task_id 需为整数")?;
    let orch = open(data)?;
    let path = orch.store().worker_log_path(run_id, task_id);
    let content = std::fs::read_to_string(&path).map_err(|e| format!("读取日志 {} 失败：{e}", path.display()))?;
    println!("{content}");
    Ok(())
}

fn now_ms() -> u64 {
    use std::time::{SystemTime, UNIX_EPOCH};
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}
