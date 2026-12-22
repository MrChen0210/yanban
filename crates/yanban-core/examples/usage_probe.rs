//! 任务23：真实 Magpie Codex 5h/7d 窗口读取（只读，输出不含密钥）。
use yanban_core::usage::{Config, Hub};

#[tokio::main(flavor = "current_thread")]
async fn main() {
    std::env::set_var("YANBAN_USAGE_MAGPIE_URL", std::env::var("YANBAN_USAGE_MAGPIE_URL").unwrap_or_else(|_| "http://127.0.0.1:3425".into()));
    let hub = Hub::with_events(None);
    let snapshot = hub.refresh(Config::from_env(None)).await.expect("refresh usage");
    println!("checked_at_ms={} groups={}", snapshot.checked_at_ms, snapshot.groups.len());
    for group in &snapshot.groups {
        if !matches!(group.id.as_str(), "chatgpt-codex" | "magpie" | "cli-codex") { continue; }
        println!("GROUP id={} name={} note={:?}", group.id, group.name, group.note);
        for bucket in &group.buckets {
            println!("BUCKET id={} label={} state={:?} severity={:?} remaining_percent={:?} remaining={:?} total={:?} resets_at_ms={:?} source={:?} reason={:?}",
                bucket.id, bucket.label, bucket.state, bucket.severity, bucket.remaining_percent, bucket.remaining, bucket.total, bucket.resets_at_ms, bucket.source, bucket.reason);
        }
    }
    let raw = serde_json::to_value(&snapshot).expect("snapshot json");
    println!("SNAPSHOT_HAS_CODEX={}", raw.to_string().contains("codex") || raw.to_string().contains("Codex"));
}