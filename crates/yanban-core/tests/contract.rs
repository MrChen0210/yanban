//! Cross-platform serialization contract for Windows and Android.
//! Both shells serialize these same Rust types; this test locks the field names,
//! schema versions and enum values that both platforms must agree on.

use serde_json::Value;
use yanban_core::agent::{TaskState, Verdict};
use yanban_core::ecosystem::{ConnectorStatus, EcosystemSnapshot, EcosystemStore, Selection};
use yanban_core::session::{ChatMessage, SessionSnapshot, SessionTask, SESSION_SCHEMA_VERSION};

fn sample_task() -> SessionTask {
    SessionTask {
        generation:Default::default(),context:Default::default(),failure:None,
        unread: false, group_id: None,
        reasoning_effort:Some("max".into()),pending_effort:None,pending_channel_id:None,pending_model:None,
        task_id: 7,
        project_id: "default-project".into(),
        title: "跨端任务".into(),
        status: TaskState::Done,
        channel_id: "xingchi".into(),
        model: "gpt-6.1-sol".into(),
        parent_task_id: None,
        depth: 0,
        verdict: Some(Verdict { passed: true, reason: "交付可核查".into(), at_ms: 11, by: "app".into() }),
        acceptance_for: None,
        pinned: false,
        archived_at_ms: None,
        inbox_state: String::new(),
        snoozed_until_ms: 0,
        title_override: None,
        schedule_id: None,
        system_prompt: String::new(),
        team_run: None,
        compacted_summary: String::new(),
        compacted_count: 0,
        context_system_tokens: 0,
        context_tools_tokens: 0,
        context_connectors_tokens: 0,
        context_skills_tokens: 0,
        context_extended: false,
        auto_resumed: false,
        selection: Selection { expert_id: "coder".into(), skill_ids: vec!["code-review".into()], connector_ids: vec!["filesystem".into()] },
        library_item_ids: vec![],
        messages: vec![
            ChatMessage { reasoning:String::new(),role: "user".into(), text: "请交付".into(), attachments: vec![], input_text: "请交付".into(), created_at_ms: 1 },
            ChatMessage { reasoning:String::new(),role: "assistant".into(), text: "已交付".into(), attachments: vec![], input_text: "已交付".into(), created_at_ms: 2 },
        ],
        created_at_ms: 1,
        updated_at_ms: 2,
        revision: 1,
        started_at_ms: Some(1),
        finished_at_ms: Some(2),
    }
}

#[test]
fn session_schema_8_is_identical_for_windows_and_android() {
    let snapshot = SessionSnapshot {
        paired_requests: Vec::new(),
        recent: Default::default(),
        schema_version: SESSION_SCHEMA_VERSION,
        next_task_id: 8,
        current_task_id: Some(7),
        tasks: vec![sample_task()],
    };
    let value = serde_json::to_value(&snapshot).unwrap();
    assert_eq!(value["schema_version"], 8);
    assert_eq!(value["tasks"][0]["generation"]["text"], "");
    assert_eq!(value["tasks"][0]["context"]["before"], 0);
    assert!(value["tasks"][0]["failure"].is_null());
    assert_eq!(value["recent"]["schema_version"], 1);
    assert_eq!(value["tasks"][0]["unread"], false);
    assert!(value["tasks"][0]["group_id"].is_null());
    assert_eq!(value["tasks"][0]["reasoning_effort"], "max");
    assert_eq!(value["tasks"][0]["status"], "done");
    assert_eq!(value["tasks"][0]["channel_id"], "xingchi");
    assert_eq!(value["tasks"][0]["selection"]["expert_id"], "coder");
    assert_eq!(value["tasks"][0]["messages"][0]["role"], "user");
    assert_eq!(value["tasks"][0]["verdict"]["passed"], true);
    for key in ["task_id", "project_id", "title", "status", "channel_id", "model", "parent_task_id", "depth", "verdict", "acceptance_for", "pinned", "archived_at_ms", "title_override", "schedule_id", "selection", "library_item_ids", "messages", "created_at_ms", "updated_at_ms", "revision", "started_at_ms", "finished_at_ms"] {
        assert!(value["tasks"][0].get(key).is_some(), "missing session task field {key}");
    }

    // The exact same JSON must round-trip on both platforms.
    let restored: SessionSnapshot = serde_json::from_value(value).unwrap();
    assert_eq!(restored, snapshot);
    restored.validate().unwrap();
}

#[test]
fn ecosystem_schema_and_connector_values_are_identical_for_both_platforms() {
    let mut store = EcosystemStore::default();
    store.set_selection(Selection { expert_id: "coder".into(), skill_ids: vec!["deep-research".into(), "code-review".into(), "code-review".into()], connector_ids: vec!["filesystem".into()] }).unwrap();
    let item = store.add_library_item("default-project".into(), "notes.md".into(), "imported-text-file".into(), "跨端资料".into(), 10).unwrap();
    store.add_schedule("default-project".into(), "定时任务".into(), "Asia/Shanghai".into(), 100, Selection::default(), vec![item.item_id.clone()]).unwrap();
    store.probe_filesystem(".", 12);
    let snapshot = store.snapshot();
    let value = serde_json::to_value(&snapshot).unwrap();
    assert_eq!(value["schema_version"], yanban_core::ecosystem::ECOSYSTEM_SCHEMA_VERSION);
    let mut previous = value.clone();
    previous["schema_version"] = 4.into();
    previous.as_object_mut().unwrap().remove("local_experts");
    let migrated = EcosystemStore::from_snapshot(serde_json::from_value(previous).unwrap()).unwrap();
    assert_eq!(migrated.snapshot(), snapshot);
    assert_eq!(value["selection"]["expert_id"], "coder");
    assert_eq!(value["selection"]["skill_ids"], serde_json::json!(["code-review", "deep-research"]));
    assert_eq!(value["connectors"][0]["connector_id"], "github");
    assert_eq!(value["connectors"][0]["status"], "unconfigured");
    assert_eq!(value["schedules"][0]["timezone"], "Asia/Shanghai");
    assert_eq!(value["library"][0]["content_hash"].as_str().unwrap().starts_with("fnv1a64:"), true);
    let restored: EcosystemSnapshot = serde_json::from_value(value.clone()).unwrap();
    assert_eq!(restored, snapshot);

    let portable = store.portable_snapshot();
    let portable_value = serde_json::to_value(&portable).unwrap();
    assert_eq!(portable_value["connectors"][1]["status"], "unconfigured");
    assert!(portable_value["connectors"][1].get("local_path").is_none());
    assert_eq!(ConnectorStatus::Connected, serde_json::from_str::<ConnectorStatus>("\"connected\"").unwrap());
}

#[test]
fn task_state_keys_and_labels_are_stable() {
    assert_eq!(TaskState::Queued.key(), "queued");
    assert_eq!(TaskState::Running.key(), "running");
    assert_eq!(TaskState::Paused.key(), "paused");
    assert_eq!(TaskState::Done.key(), "done");
    assert_eq!(TaskState::Failed.key(), "failed");
    assert_eq!(TaskState::Interrupted.key(), "interrupted");
    // Legacy schema-1 Chinese status values remain readable on both platforms.
    let legacy: TaskState = serde_json::from_value(Value::String("正在等待星驰回复".into())).unwrap();
    assert_eq!(legacy, TaskState::Running);
}

#[test]
fn version_file_is_the_single_source() {
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let text = std::fs::read_to_string(root.join("version.json")).unwrap();
    let value: Value = serde_json::from_str(&text).unwrap();
    assert_eq!(value["version"], env!("CARGO_PKG_VERSION"));
    assert_eq!(yanban_core::VERSION, value["version"]);
    assert_eq!(value["channel"], yanban_core::UPDATE_CHANNEL);
    for config in ["apps/yanban-desktop/tauri.conf.json", "apps/yanban-mobile/src-tauri/tauri.conf.json"] {
        let config: Value = serde_json::from_str(&std::fs::read_to_string(root.join(config)).unwrap()).unwrap();
        assert_eq!(config["version"], value["version"]);
        assert_eq!(config["identifier"], "cn.yanban.app");
        assert_eq!(config["productName"], "研伴");
    }
}

#[test]
fn scheduler_task_contract_keeps_pending_channel_and_verdict() {
    use yanban_core::agent::{AgentScheduler, AgentTask};
    let mut scheduler = AgentScheduler::new();
    let id = scheduler.submit("xingchi", "gpt-6.1-sol", 1);
    scheduler.switch_model(id, "magpie", "model-next", 2).unwrap();
    let value = serde_json::to_value(&scheduler.tasks()[0]).unwrap();
    assert_eq!(value["state"], "running");
    assert_eq!(value["channel_id"], "xingchi");
    assert_eq!(value["pending_channel_id"], "magpie");
    let task: AgentTask = serde_json::from_value(value).unwrap();
    assert_eq!(task, scheduler.tasks()[0]);
}
