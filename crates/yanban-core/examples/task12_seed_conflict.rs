//! Verification fixture: seeds one real pending memory conflict in a data dir.
//! Used only by tools/verify-task12-ui.js; not compiled into the desktop app.
use std::path::PathBuf;
use yanban_core::task6::Task6Store;

fn main() {
    let root = std::env::args().nth(1).expect("data dir");
    let path = PathBuf::from(root).join("yanban.db");
    let store = Task6Store::open(path).expect("open task6 store");
    let local = store.add_memory("任务12冲突验证：本机版本", "manual", "user", "").expect("add local");
    let remote = yanban_core::memory_sync::RemoteMemoryItem {
        sync_id: local.sync_id.clone(),
        content: "任务12冲突验证：云端版本".into(),
        source: "cloud".into(),
        level: "user".into(),
        project_id: String::new(),
        updated_at_ms: local.updated_at_ms + 1,
        deleted: false,
        revision: 1,
    };
    let report = store.merge_remote_memories(vec![remote], "verify-account").expect("merge");
    store.merge_remote_memories(vec![yanban_core::memory_sync::RemoteMemoryItem {
        sync_id: "verify-cloud-only".into(),
        content: "任务12云端账号数据不应在未登录时显示".into(),
        source: "cloud".into(),
        level: "user".into(),
        project_id: String::new(),
        updated_at_ms: local.updated_at_ms + 2,
        deleted: false,
        revision: 1,
    }], "verify-account").expect("merge cloud-only");
    println!("seeded conflict: {}", report.conflicts);
}
