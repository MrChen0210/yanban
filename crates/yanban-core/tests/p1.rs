use serde_json::json;
use std::{fs, path::PathBuf};
use yanban_core::{knowledge as k, productivity as p};
fn dir() -> PathBuf {
    let p = std::env::temp_dir().join(format!("yanban-p1-{}", p::random_key().unwrap()));
    fs::create_dir_all(&p).unwrap();
    p
}
#[test]
fn diff_requires_every_decision_and_rolls_back() {
    let root = dir();
    fs::write(root.join("a.txt"), "one\nsame\nthree\n").unwrap();
    let mut s = p::State::default();
    let c = p::stage(&mut s, &root, "a.txt", "ONE\nsame\nTHREE\n").unwrap();
    assert_eq!(c.hunks.len(), 2);
    assert!(p::apply(&mut s, &root, &c.id).is_err());
    s.changes[0].hunks[0].accepted = Some(true);
    assert!(p::apply(&mut s, &root, &c.id).is_err());
    s.changes[0].hunks[1].accepted = Some(false);
    let cp = p::apply(&mut s, &root, &c.id).unwrap();
    assert_eq!(
        fs::read_to_string(root.join("a.txt")).unwrap(),
        "ONE\nsame\nthree\n"
    );
    p::rollback(&mut s, &root, &cp.id).unwrap();
    assert_eq!(
        fs::read_to_string(root.join("a.txt")).unwrap(),
        "one\nsame\nthree\n"
    );
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn conflicting_external_change_is_never_overwritten() {
    let root = dir();
    fs::write(root.join("a"), "old").unwrap();
    let mut s = p::State::default();
    let c = p::stage(&mut s, &root, "a", "new").unwrap();
    s.changes[0].hunks[0].accepted = Some(true);
    fs::write(root.join("a"), "other").unwrap();
    assert!(p::apply(&mut s, &root, &c.id).is_err());
    assert_eq!(fs::read_to_string(root.join("a")).unwrap(), "other");
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn rollback_refuses_to_destroy_newer_content() {
    let root = dir();
    let mut s = p::State::default();
    let c = p::stage(&mut s, &root, "a", "new").unwrap();
    s.changes[0].hunks[0].accepted = Some(true);
    let cp = p::apply(&mut s, &root, &c.id).unwrap();
    fs::write(root.join("a"), "next").unwrap();
    assert!(p::rollback(&mut s, &root, &cp.id).is_err());
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn sandbox_rejects_escape_and_alternate_streams() {
    let root = dir();
    for path in ["../x", "/x", "C:/x", "a/../../x", "a:secret", "a\\b"] {
        assert!(p::resolve(&root, path).is_err(), "{path}");
    }
    fs::remove_dir_all(root).unwrap();
}
#[cfg(windows)]
#[test]
fn sandbox_rejects_junction() {
    use std::os::windows::fs::symlink_dir;
    let root = dir();
    let outside = dir();
    if symlink_dir(&outside, root.join("link")).is_ok() {
        assert!(p::resolve(&root, "link/a").is_err());
        fs::remove_dir(root.join("link")).unwrap();
    }
    fs::remove_dir_all(root).unwrap();
    fs::remove_dir_all(outside).unwrap();
}
#[test]
fn workflow_confirmation_dependency_parallel_and_cycles() {
    let mut plan = p::new_plan("check", "a\n?b\nc", "serial").unwrap();
    plan.active = true;
    assert_eq!(p::ready(&plan), vec!["step-1"]);
    plan.steps[0].state = "done".into();
    assert!(p::ready(&plan).is_empty());
    plan.steps[1].approved = true;
    assert_eq!(p::ready(&plan), vec!["step-2"]);
    plan.steps[0].depends_on = vec!["step-3".into()];
    assert!(p::validate_plan(&plan).is_err());
    let mut parallel = p::new_plan("parallel", "a\nb\nc\nd", "parallel").unwrap();
    parallel.active = true;
    assert_eq!(p::ready(&parallel).len(), 3);
}
#[test]
fn replan_preserves_completed_steps_and_confirmation() {
    let mut plan = p::new_plan("check", "a\nb", "serial").unwrap();
    plan.steps[0].state = "done".into();
    plan.steps[1].state = "running".into();
    assert!(p::replan(&mut plan, "c").is_err());
    plan.steps[1].state = "failed".into();
    p::replan(&mut plan, "?c\nd").unwrap();
    assert_eq!(plan.steps[0].state, "done");
    assert!(plan.steps[1].confirmation);
    assert!(!plan.steps[1].approved);
    assert!(p::ready(&plan).is_empty());
}
#[test]
fn store_recovers_from_last_good_backup() {
    let root = dir();
    {
        let store = p::Store::open(root.clone()).unwrap();
        store
            .update(|s| {
                s.log("one", "local", "ok");
                Ok(())
            })
            .unwrap();
        store
            .update(|s| {
                s.log("two", "local", "ok");
                Ok(())
            })
            .unwrap();
    }
    fs::write(root.join("state.json"), "broken").unwrap();
    let store = p::Store::open(root.clone()).unwrap();
    assert!(store.recovered);
    assert_eq!(store.get().unwrap().audit.len(), 1);
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn malformed_state_rejected_before_persist() {
    let root = dir();
    let store = p::Store::open(root.clone()).unwrap();
    let revision = store.get().unwrap().revision;
    assert!(store
        .update(|s| {
            s.options.temperature = Some(99.0);
            Ok(())
        })
        .is_err());
    assert_eq!(store.get().unwrap().revision, revision);
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn templates_must_have_all_variables() {
    let vars = [("主题".to_string(), "Rust".to_string())].into();
    assert_eq!(
        p::render_template("分析{{主题}}", &vars).unwrap(),
        "分析Rust"
    );
    assert!(p::render_template("{{缺少}}", &vars).is_err());
}
#[test]
fn webhook_rejects_wrong_stale_and_repeated_signature() {
    let root = dir();
    let store = p::Store::open(root.clone()).unwrap();
    let key = p::random_key().unwrap();
    let time = p::now().to_string();
    let nonce = "p1-test-nonce-012345";
    let body = b"{}";
    let message = format!("{time}\n{nonce}\n{{}}");
    let sig = yanban_core::crypto::hmac_sha256_hex(key.as_bytes(), message.as_bytes());
    assert!(p::verify_webhook(&key, &time, nonce, "wrong", body, &store).is_err());
    p::verify_webhook(&key, &time, nonce, &sig, body, &store).unwrap();
    assert!(p::verify_webhook(&key, &time, nonce, &sig, body, &store).is_err());
    assert!(p::verify_webhook(&key, "0", nonce, &sig, body, &store).is_err());
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn options_reject_credentials_and_model_bounds() {
    let mut o = p::Options::default();
    o.proxy = "http://secret:password@localhost:8080".into();
    assert!(o.validate().is_err());
    o.proxy = "http://127.0.0.1:8080".into();
    assert!(o.validate().is_ok());
    o.top_p = Some(2.0);
    assert!(o.validate().is_err());
}
#[test]
fn response_parameter_serialization_does_not_change_effort() {
    let mut body = json!({"reasoning":{"effort":"max"}});
    let mut o = p::Options::default();
    o.temperature = Some(0.4);
    o.max_output_tokens = Some(128);
    p::set_runtime(o);
    p::parameters(&mut body, true);
    assert_eq!(body["reasoning"]["effort"], "max");
    assert_eq!(body["temperature"], 0.4);
    assert_eq!(body["max_output_tokens"], 128);
    p::set_runtime(p::Options::default());
}
#[tokio::test]
async fn terminal_whitelist_rejects_shell_and_reads_real_files() {
    let root = dir();
    fs::write(root.join("data"), "real-file").unwrap();
    assert_eq!(
        p::terminal(&root, "cat data").await.unwrap()["output"],
        "real-file"
    );
    for c in [
        "ls; whoami",
        "powershell -c anything",
        "cat ../secret",
        "ls | cat",
    ] {
        assert!(p::terminal(&root, c).await.is_err());
    }
    fs::remove_dir_all(root).unwrap();
}
fn item(text: &str) -> yanban_core::ecosystem::LibraryItem {
    yanban_core::ecosystem::LibraryItem {
        item_id: "kb".into(),
        project_id: "default-project".into(),
        name: "长文档".into(),
        source: "test".into(),
        text: text.into(),
        content_hash: String::new(),
        updated_at_ms: 0,
        revision: 1,
        deleted_at_ms: None,
        category: String::new(),
        path: String::new(),
    }
}
#[test]
fn long_document_hybrid_search_finds_actual_late_chunk() {
    let text = "无关记录。".repeat(9000) + "独特研究标记 NEBULA-P1-602 结果42。";
    let items = vec![item(&text)];
    let chunks = k::chunks(&items).unwrap();
    assert!(chunks.len() > 40);
    let hits = k::retrieve(&items, "NEBULA-P1-602", 5, true).unwrap();
    assert!(hits[0].chunk.text.contains("NEBULA-P1-602"));
    assert!(hits[0].chunk.start > 40000);
    assert!(hits[0].rerank > 0.0);
}
#[test]
fn knowledge_overlap_and_tombstone() {
    let mut items = vec![item(&"研究".repeat(1000))];
    let chunks = k::chunks(&items).unwrap();
    assert_eq!(chunks[0].end - chunks[1].start, 120);
    items[0].deleted_at_ms = Some(1);
    assert!(k::chunks(&items).unwrap().is_empty());
    assert!(k::retrieve(&items, "", 5, true).is_err());
}
#[test]
fn translation_source_is_delimited_and_bounded() {
    let p = k::translation_prompt("Hello 42", "中文").unwrap();
    assert!(p.contains("<translation-source>"));
    assert!(p.contains("Hello 42"));
    assert!(k::translation_prompt("", "中文").is_err());
}
#[test]
fn backup_hash_and_path_tampering_rejected() {
    let root = dir();
    let store = p::Store::open(root.join("p1-v1")).unwrap();
    store
        .update(|s| {
            s.log("backup", "test", "ok");
            Ok(())
        })
        .unwrap();
    let mut value = p::backup(&root).unwrap();
    assert!(p::validate_backup(&value).is_ok());
    value["files"]["p1-v1/state.json"]["sha256"] = "wrong".into();
    assert!(p::validate_backup(&value).is_err());
    let text = serde_json::to_string(&p::State::default()).unwrap();
    let invalid = json!({"schema_version":1,"files":{"../escape":{"sha256":yanban_core::skills::hash(text.as_bytes()),"text":text}}});
    assert!(p::validate_backup(&invalid).is_err());
    fs::remove_dir_all(root).unwrap();
}
#[test]
fn restore_is_staged_then_applied_and_previous_state_kept() {
    let root = dir();
    let store = p::Store::open(root.join("p1-v1")).unwrap();
    store
        .update(|s| {
            s.log("before", "test", "ok");
            Ok(())
        })
        .unwrap();
    let backup = p::backup(&root).unwrap();
    store
        .update(|s| {
            s.log("after", "test", "ok");
            Ok(())
        })
        .unwrap();
    p::stage_restore(&root, &backup).unwrap();
    assert!(root.join("restore-pending.json").exists());
    p::apply_restore(&root).unwrap();
    let recovered = p::Store::open(root.join("p1-v1")).unwrap();
    assert_eq!(recovered.get().unwrap().audit.len(), 1);
    assert!(fs::read_dir(&root)
        .unwrap()
        .filter_map(Result::ok)
        .any(|e| e
            .file_name()
            .to_string_lossy()
            .starts_with("before-restore-")));
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn research_excerpt_skips_navigation_and_keeps_source_location() {
    let source=yanban_core::research::Citation{id:"x".into(),title:"Research".into(),url:"https://example.org/".into(),doi:None,authors:vec![],year:None,retrieved_at_ms:0,sha256:String::new(),paragraphs:vec!["Home".into(),"English".into(),"Rust ownership and borrowing are core memory safety concepts. Every value has an owner and ownership may move.".into()]};
    let excerpts = k::source_paragraphs(&source, "Rust ownership borrowing");
    assert_eq!(excerpts.len(), 1);
    assert_eq!(excerpts[0].0, 2);
    assert!(excerpts[0].1.contains("owner"));
}

// --- Baseline item 0.6: backup/restore regression coverage -----------------

#[test]
fn backup_includes_the_live_ecosystem_state_snapshot() {
    let root = dir();
    fs::create_dir_all(root.join("ecosystem-v1")).unwrap();
    let snap = yanban_core::ecosystem::EcosystemSnapshot::default();
    fs::write(
        root.join("ecosystem-v1/state-0001.json"),
        serde_json::to_vec(&snap).unwrap(),
    )
    .unwrap();
    let backup = p::backup(&root).unwrap();
    assert!(p::validate_backup(&backup).is_ok());
    let files = backup["files"].as_object().unwrap();
    assert!(
        files.keys().any(|k| k.starts_with("ecosystem-v1/state-")),
        "backup must include the ecosystem state-*.json snapshot, got {:?}",
        files.keys().collect::<Vec<_>>()
    );
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn restore_takes_effect_after_reopen_and_preserves_external_snapshot() {
    use yanban_core::ecosystem::Selection;
    use yanban_core::session_store::{SessionStore, SubmitRequest};
    fn submit(store: &SessionStore, text: &str) {
        store
            .submit(SubmitRequest {
                text: text.into(),
                attachments: vec![],
                selection: Selection::default(),
                library_item_ids: vec![],
                channel_id: "magpie".into(),
                model: "codearts/deepseek-v4.1-flash-1017".into(),
                extra_context: String::new(),
                start_new: true,
                background: false,
                schedule_id: None,
                task_id: None,
            })
            .unwrap();
    }
    let root = dir();
    let session_dir = root.join("session-v1");
    // 1) Persist the "BACKUP" conversation, then capture it in a backup package.
    {
        let s = SessionStore::open(session_dir.clone()).unwrap();
        submit(&s, "BACKUP-任务");
    }
    let backup = p::backup(&root).unwrap();
    assert!(
        backup["files"].as_object().unwrap().keys().any(|k| k.starts_with("session-v1/session-")),
        "backup must capture the persisted session snapshot"
    );
    // 2) A NEWER conversation is persisted AFTER the backup and is NOT in it.
    {
        let s = SessionStore::open(session_dir.clone()).unwrap();
        submit(&s, "NEWER-任务");
    }
    // 3) Stage + apply restore; reopening the store must load the BACKUP state,
    //    not the newer on-disk snapshot (this is the D1 regression guard).
    p::stage_restore(&root, &backup).unwrap();
    p::apply_restore(&root).unwrap();
    let reopened = SessionStore::open(session_dir.clone()).unwrap();
    let snap = reopened.snapshot().unwrap();
    let titles: Vec<String> = snap.tasks.iter().map(|t| t.title.clone()).collect();
    let loaded_restore = titles.iter().any(|t| t.contains("BACKUP"));
    let loaded_newer = titles.iter().any(|t| t.contains("NEWER"));
    assert!(loaded_restore, "restored state must be what open() loads, got {titles:?}");
    assert!(!loaded_newer, "a newer on-disk snapshot must not override the restore, got {titles:?}");
    // 4) The backup-external (NEWER) snapshot must be archived (recoverable), never deleted.
    let mut archived_newer = false;
    for entry in std::fs::read_dir(&root).unwrap().filter_map(Result::ok) {
        if entry.file_name().to_string_lossy().starts_with("before-restore-") {
            if let Ok(items) = std::fs::read_dir(entry.path().join("session-v1")) {
                for f in items.filter_map(Result::ok) {
                    if std::fs::read_to_string(f.path()).map(|t| t.contains("NEWER")).unwrap_or(false) {
                        archived_newer = true;
                    }
                }
            }
        }
    }
    assert!(archived_newer, "backup-external snapshot must be archived (recoverable), not deleted");
    println!("D1 session probe: loaded==restore={loaded_restore} loaded_contains_newer={loaded_newer} newer_recoverable(archived)={archived_newer}");
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn restore_takes_effect_for_ecosystem_and_preserves_external_snapshot() {
    use yanban_core::ecosystem::Selection;
    use yanban_core::ecosystem_store::DesktopEcosystem;
    let root = dir();
    let eco_dir = root.join("ecosystem-v1");
    // 1) Persist the BACKUP selection, then capture it in a backup package.
    {
        let eco = DesktopEcosystem::open(eco_dir.clone()).unwrap();
        eco.update(|s| {
            s.set_selection(Selection { expert_id: "coder".into(), skill_ids: vec![], connector_ids: vec![] })
        })
        .unwrap();
    }
    let backup = p::backup(&root).unwrap();
    assert!(
        backup["files"].as_object().unwrap().keys().any(|k| k.starts_with("ecosystem-v1/state-")),
        "backup must capture the persisted ecosystem state-*.json snapshot"
    );
    // 2) A NEWER selection is persisted AFTER the backup and is NOT in it.
    {
        let eco = DesktopEcosystem::open(eco_dir.clone()).unwrap();
        eco.update(|s| {
            s.set_selection(Selection { expert_id: "researcher".into(), skill_ids: vec![], connector_ids: vec![] })
        })
        .unwrap();
    }
    // 3) Stage + apply restore; reopening the ecosystem store must load the BACKUP
    //    state, not the newer on-disk snapshot (D1 regression guard for ecosystem).
    p::stage_restore(&root, &backup).unwrap();
    p::apply_restore(&root).unwrap();
    let reopened = DesktopEcosystem::open(eco_dir.clone()).unwrap();
    let sel = reopened.snapshot().unwrap().selection;
    let loaded_restore = sel.expert_id == "coder";
    let loaded_newer = sel.expert_id == "researcher";
    assert!(loaded_restore, "restored ecosystem state must be what open() loads, got {}", sel.expert_id);
    assert!(!loaded_newer, "a newer on-disk snapshot must not override the restore, got {}", sel.expert_id);
    // 4) The backup-external (NEWER) snapshot must be archived (recoverable), never deleted.
    let mut archived_newer = false;
    for entry in std::fs::read_dir(&root).unwrap().filter_map(Result::ok) {
        if entry.file_name().to_string_lossy().starts_with("before-restore-") {
            if let Ok(items) = std::fs::read_dir(entry.path().join("ecosystem-v1")) {
                for f in items.filter_map(Result::ok) {
                    if std::fs::read_to_string(f.path()).map(|t| t.contains("researcher")).unwrap_or(false) {
                        archived_newer = true;
                    }
                }
            }
        }
    }
    assert!(archived_newer, "backup-external ecosystem snapshot must be archived (recoverable), not deleted");
    println!("D1 ecosystem probe: loaded==restore={loaded_restore} loaded_contains_newer={loaded_newer} newer_recoverable(archived)={archived_newer}");
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn checkpoint_cap_is_checked_before_the_working_file_is_written() {
    let root = dir();
    fs::write(root.join("b.txt"), "orig\n").unwrap();
    let mut s = p::State::default();
    for i in 0..100 {
        s.checkpoints.push(p::Checkpoint {
            id: format!("cp-{i}"),
            path: "b.txt".into(),
            original: Some("orig\n".into()),
            written_hash: "x".into(),
            at_ms: 0,
            restored: false,
        });
    }
    let c = p::stage(&mut s, &root, "b.txt", "changed\n").unwrap();
    for h in s.changes[0].hunks.iter_mut() {
        h.accepted = Some(true);
    }
    assert!(
        p::apply(&mut s, &root, &c.id).is_err(),
        "reaching the 100-checkpoint cap must reject before writing"
    );
    assert_eq!(
        fs::read_to_string(root.join("b.txt")).unwrap(),
        "orig\n",
        "the working file must be untouched when the cap rejects the apply"
    );
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn failed_atomic_write_leaves_no_temp_residue() {
    let root = dir();
    let target = root.join("state.json");
    // A directory at the target path forces the atomic write to fail after it has
    // staged a temporary file; that staging file must be cleaned up.
    fs::create_dir_all(&target).unwrap();
    assert!(p::atomic(&target, b"{}").is_err());
    let leftovers = fs::read_dir(&root)
        .unwrap()
        .filter_map(Result::ok)
        .filter(|e| e.file_name().to_string_lossy().contains(".next"))
        .count();
    assert_eq!(leftovers, 0, "failed atomic write must not leave a .next temp file");
    fs::remove_dir_all(root).unwrap();
}
