//! Live verification against the local Magpie gateway (127.0.0.1:3425).
//! Skips gracefully when the gateway is not running so the suite stays green in CI.
//! Proves: model catalogue + reasoning levels parse from `/v1/models`, the default
//! CodeArts model exposes `max`, and real quota numbers surface from `/v1/magpie/quotas`.
use std::sync::Arc;
use std::time::Duration;
use yanban_core::ecosystem::Selection;
use yanban_core::magpie::parse_config_json;
use yanban_core::model_registry::{parse_agy_models, DiscoveryContext, Hub};
use yanban_core::session_store::{DesktopSession, SubmitRequest};
use yanban_core::settings::Store;
use yanban_core::usage::{Config, Hub as UsageHub, State};

fn gateway_up() -> bool {
    std::net::TcpStream::connect_timeout(
        &"127.0.0.1:3425".parse().unwrap(),
        Duration::from_millis(400),
    )
    .is_ok()
}

fn temp_dir(tag: &str) -> std::path::PathBuf {
    let stamp = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_nanos();
    std::env::temp_dir().join(format!("yanban-live-{tag}-{stamp:x}"))
}

#[tokio::test]
async fn live_magpie_catalogue_and_levels() {
    if !gateway_up() {
        eprintln!("skip: Magpie gateway not reachable on 127.0.0.1:3425");
        return;
    }
    let dir = temp_dir("discover");
    let settings = Arc::new(Store::open(dir.clone()).unwrap());
    let hub = Hub::new(settings);
    let cfg = parse_config_json(
        r#"{"name":"本机 Magpie","base_url":"http://127.0.0.1:3425/v1","models":["codearts/deepseek-v4.1-flash-1017"]}"#,
    )
    .unwrap();
    let ctx = DiscoveryContext { magpie: Some(cfg), ..Default::default() };
    let snap = hub.discover(ctx).await.unwrap();
    let magpie = snap.channels.iter().find(|c| c.id == "magpie").expect("magpie channel");
    assert_eq!(magpie.status, "available", "magpie must be available when the gateway is up");
    let model = magpie
        .models
        .iter()
        .find(|m| m.id == "codearts/deepseek-v4.1-flash-1017")
        .expect("codearts model present in live catalogue");
    let levels = model.efforts.iter().map(|e| e.value.as_str()).collect::<Vec<_>>();
    assert!(levels.contains(&"max"), "codearts must expose max, got {levels:?}");
    assert_eq!(model.default_effort, None); // source reports no default -> do not invent
    std::fs::remove_dir_all(dir).ok();
}

#[tokio::test]
async fn live_chat_chain_streams_persists_and_restores() {
    if !gateway_up() {
        eprintln!("skip: Magpie gateway not reachable on 127.0.0.1:3425");
        return;
    }
    let dir = temp_dir("chain");
    let settings = Arc::new(Store::open(dir.join("settings")).unwrap());
    let hub = Hub::new(settings);
    let cfg = parse_config_json(
        r#"{"name":"本机 Magpie","base_url":"http://127.0.0.1:3425/v1","models":["codearts/deepseek-v4.1-flash-1017"]}"#,
    )
    .unwrap();
    let ctx = DiscoveryContext { magpie: Some(cfg), ..Default::default() };
    let catalogue = hub.discover(ctx.clone()).await.unwrap();
    let channel = catalogue.channels.iter().find(|c| c.id == "magpie").expect("magpie channel");
    let model = channel
        .models
        .iter()
        .find(|m| m.id == "codearts/deepseek-v4.1-flash-1017")
        .expect("codearts model");
    let effort = model
        .efforts
        .iter()
        .find(|e| e.value == "none")
        .or_else(|| model.efforts.iter().find(|e| e.value == "max"))
        .map(|e| e.value.clone());

    let session = DesktopSession::open(dir.join("session")).unwrap();
    let id = session
        .submit_configured(
            SubmitRequest {
                text: "请用中文写一段约100字的话，主题是春天的早晨，不要标题，不要解释。".into(),
                attachments: Vec::new(),
                selection: Selection::default(),
                library_item_ids: Vec::new(),
                channel_id: "magpie".into(),
                model: model.id.clone(),
                extra_context: String::new(),
                start_new: true,
                background: false,
                schedule_id: None,
                task_id: None,
            },
            effort.clone(),
        )
        .unwrap()
        .current_task_id
        .unwrap();
    let plan = session.begin_round(id).unwrap();
    let attempt = session.begin_generation(id).unwrap();
    let mut chunks = 0usize;
    let mut streamed = String::new();
    let result = hub
        .chat_once(
            "magpie",
            &plan.model,
            plan.reasoning_effort.as_deref(),
            &plan.input,
            serde_json::json!([]),
            ctx,
            id,
            &UsageHub::new(),
            |delta| {
                if !delta.text.is_empty() {
                    chunks += 1;
                    streamed.push_str(&delta.text);
                }
                session.stream_delta(id, attempt, &delta)?;
                Ok(())
            },
        )
        .await;
    let reply = match result {
        Ok(body) => body["choices"][0]["message"]["content"].as_str().unwrap_or("").to_string(),
        Err(error) => panic!("real Magpie chat failed: {error}"),
    };
    assert!(chunks > 0, "expected incremental SSE deltas, got none");
    assert!(!reply.trim().is_empty(), "expected a real assistant reply");
    session.finish(id, &Ok(reply.clone())).unwrap();
    assert!(!streamed.is_empty() || !reply.is_empty());
    drop(session);

    let reopened = DesktopSession::open(dir.join("session")).unwrap();
    let snapshot = reopened.snapshot().unwrap();
    let restored = snapshot.tasks.iter().find(|task| task.id == id).expect("task restored");
    assert_eq!(restored.state, "done");
    assert!(restored.started_at_ms.is_some() && restored.finished_at_ms.is_some());
    assert!(restored.finished_at_ms.unwrap() >= restored.started_at_ms.unwrap());
    let thread = reopened.thread(id).unwrap();
    assert_eq!(thread.messages.first().unwrap().role, "user");
    let assistant = thread.messages.iter().rev().find(|message| message.role == "assistant").expect("assistant persisted");
    assert_eq!(assistant.text, reply);
    println!(
        "live chat chain ok: task #{id}, channel magpie, model {}, effort {:?}, streamed {} chunks / {} bytes, persisted reply {} bytes",
        model.id,
        effort,
        chunks,
        streamed.len(),
        reply.len()
    );
    std::fs::remove_dir_all(dir).ok();
}

#[tokio::test]
async fn live_magpie_quota_numbers_are_readable() {
    if !gateway_up() {
        eprintln!("skip: Magpie gateway not reachable on 127.0.0.1:3425");
        return;
    }
    let hub = UsageHub::new();
    let config = Config {
        magpie_url: "http://127.0.0.1:3425".into(),
        magpie_models: vec!["codearts/deepseek-v4.1-flash-1017".into()],
        ollama_url: "http://127.0.0.1:11434/api/tags".into(),
        studio_url: "http://127.0.0.1:1234/v1/models".into(),
        ..Default::default()
    };
    let snap = hub.refresh(config).await.unwrap();
    let magpie = snap.groups.iter().find(|g| g.id == "magpie").expect("magpie group");
    // At least one quota window must carry real numbers (not unknown) and no secrets.
    let known = magpie.buckets.iter().any(|b| b.state != State::Unknown);
    assert!(known, "expected at least one readable Magpie quota window, buckets={:?}", magpie.buckets.iter().map(|b| (&b.label, b.state.clone())).collect::<Vec<_>>());
    assert!(magpie.buckets.iter().all(|b| !b.reason.contains("sk-")));
}

#[test]
fn live_agy_models_text_output_parses() {
    // Exercises the REAL `agy models` CLI output (tab-separated, not JSON).
    let output = match std::process::Command::new("agy").arg("models").output() {
        Ok(o) if o.status.success() => String::from_utf8_lossy(&o.stdout).to_string(),
        _ => {
            eprintln!("skip: agy CLI not available");
            return;
        }
    };
    let models = parse_agy_models(&output);
    assert!(models.len() >= 5, "expected the real agy model list, got {}", models.len());
    // Suffixed IDs must carry their reasoning level.
    assert!(
        models.iter().any(|m| m.id == "gemini-4-neon-high" && m.efforts.iter().any(|e| e.value == "high")),
        "gemini-4-neon-high must parse with level high"
    );
    assert!(
        models.iter().any(|m| m.id == "gemini-4-neon-xhigh" && m.efforts.iter().any(|e| e.value == "xhigh")),
        "gemini-4-neon-xhigh must parse with level xhigh"
    );
    // No banner line ("Fetching available models...") leaked in as a model.
    assert!(models.iter().all(|m| !m.id.contains(' ')));
}
