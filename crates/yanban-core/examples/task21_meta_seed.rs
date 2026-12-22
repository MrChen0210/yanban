//! 任务23 验收辅助：把记忆每日维护 last-run 改成旧时间，用于重启补跑验证。
use std::path::Path;

fn main() {
    let args = std::env::args().collect::<Vec<_>>();
    let data = args.get(1).map(String::as_str).unwrap_or(".");
    let last = args.get(2).and_then(|value| value.parse::<u64>().ok()).unwrap_or(0);
    let store = yanban_core::task21::Task21Store::open(Path::new(data)).expect("open task21");
    store.meta_set("memory_maintenance_last_ms", &last.to_string()).expect("set meta");
    println!("SEEDED last_ms={} status={}", last, store.memory_maintenance_status());
}