use std::sync::Arc;
use yanban_core::local_agent::{cli_definitions, probe_kind, ProviderHub, ProviderStore};

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let dir = std::path::PathBuf::from(std::env::var("TEMP").unwrap_or_else(|_| ".".into())).join("yanban-probe-example");
    let _ = std::fs::remove_dir_all(&dir);
    let store = Arc::new(ProviderStore::open(dir.join("yanban.db")).unwrap());
    let hub = ProviderHub::new(store);
    let env = std::collections::BTreeMap::new();
    for definition in cli_definitions() {
        let probe = probe_kind(&definition.kind, "", &env).await;
        println!("{}", serde_json::to_string(&probe).unwrap());
    }
    let snapshot = hub.snapshot(true).await.unwrap();
    println!("SNAPSHOT {}", serde_json::to_string(&snapshot).unwrap());
}
