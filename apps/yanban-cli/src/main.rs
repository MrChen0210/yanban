use std::env;
use yanban_core::agent::AgentScheduler;
use yanban_core::*;

fn main() {
    let args: Vec<String> = env::args().skip(1).collect();
    match args.first().map(|s| s.as_str()) {
        Some("--version") | Some("-V") | Some("version") => {
            println!("研伴 {VERSION}");
        }
        Some("status") => {
            println!("研伴 {VERSION}（Rust 核心原型）");
            for ch in provider_channels() {
                println!("通道 {} {} {} model={}", ch.id, ch.name, ch.base_url, ch.default_model);
            }
            println!("多Agent并发上限 {MAX_CONCURRENT_TASKS}");
        }
        Some("experts") => {
            for e in builtin_experts() {
                println!("{}  {}  {}", e.id, e.name, e.description);
            }
        }
        Some("skills") => {
            for s in builtin_skills() {
                println!("{}  {}  {}  version={}", s.id, s.name, s.description, s.version);
            }
        }
        Some("connectors") => {
            for c in builtin_connectors() {
                println!("{}  {}  {}  {:?}", c.id, c.name, c.kind, c.status);
            }
        }
        Some("demo") => {
            // Mirrors the desktop scheduler: three slots plus FIFO promotion.
            let mut s = AgentScheduler::new();
            let ids: Vec<u64> = (1..=5)
                .map(|i| s.submit("xingchi", "gpt-6.3-astra", i))
                .collect();
            for t in s.tasks() {
                println!(
                    "#{} parent={:?} depth={} state={} channel={} model={}",
                    t.task_id, t.parent_task_id, t.depth, t.state.label(), t.channel_id, t.model
                );
            }
            println!(
                "running={} queued={} (max {})",
                s.running_count(),
                s.counts().queued,
                MAX_CONCURRENT_TASKS
            );
            if let Some(&first) = ids.first() {
                let _ = s.finish(first, true);
                println!("after #{} done: running={} queued={}", first, s.running_count(), s.counts().queued);
            }
        }
        _ => {
            println!("研伴 {VERSION} — 简约多Agent工作台（原型）");
            println!("用法: yanban <version|status|experts|skills|connectors|demo>");
        }
    }
}



