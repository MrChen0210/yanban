//! Item 5: rollback must restore user stores but PRESERVE the Muse pairing data
//! (`muse-v1`, holds the pairing token / binding) and the update cache
//! (`updates-v1`). This proves the "回滚后绑定保留、Muse token 不变" guarantee at
//! the data layer used by `install::restore`.

use ed25519_dalek::SigningKey;
use std::{collections::BTreeMap, fs, path::PathBuf};
use yanban_core::update::*;

fn tmp(tag: &str) -> PathBuf {
    let p = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../target/acceptance/item5-rollback")
        .join(format!("{tag}-{}", yanban_core::crypto::random_hex(8).unwrap()));
    fs::create_dir_all(&p).unwrap();
    p
}
fn dummy_release() -> Release {
    let mut seed = [0u8; 32];
    getrandom::fill(&mut seed).unwrap();
    let k = SigningKey::from_bytes(&seed);
    let m = Manifest {
        schema_version: 1,
        version: "1.0.0".into(),
        channel: "stable".into(),
        data_schema: 2,
        min_compatible_version: "1.0.0".into(),
        release_notes: String::new(),
        release_notes_sections: None,
        full_changelog_url: None,
        muse_protocol: "muse-control/1".into(),
        published_at_ms: now_ms(),
        artifacts: BTreeMap::new(),
        rollback_sha256: "00".repeat(32),
        environment: "local-test".into(),
    };
    let p = Proof {
        schema_version: 1,
        version: "1.0.0".into(),
        channel: "stable".into(),
        manifest_sha256: hash_bytes(&canonical(&m).unwrap()),
        environment: "local-test".into(),
        muse_identity: "fixture".into(),
        issued_at_ms: now_ms(),
        expires_at_ms: now_ms() + 1000,
        checks: BTreeMap::new(),
        ssh_attestation: None,
        ssh_challenge: None,
    };
    Release {
        manifest: sign(m, &k, "yanban-manifest-v1").unwrap(),
        proof: sign(p, &k, "yanban-muse-proof-v1").unwrap(),
    }
}

#[test]
fn rollback_preserves_pairing_and_update_cache_but_restores_user_stores() {
    let dir = tmp("rb");
    let data = dir.join("data");
    fs::create_dir_all(data.join("settings-v1")).unwrap();
    fs::create_dir_all(data.join("session-v1")).unwrap();
    fs::create_dir_all(data.join("muse-v1")).unwrap();
    fs::create_dir_all(data.join("updates-v1")).unwrap();
    fs::write(data.join("settings-v1/settings-v1.json"), "old settings").unwrap();
    fs::write(data.join("session-v1/snapshot.json"), "old session").unwrap();
    fs::write(data.join("muse-v1/token"), "PAIR-TOKEN-AAA").unwrap();
    fs::write(data.join("muse-v1/binding.json"), "{\"peer\":\"phone-1\"}").unwrap();
    fs::write(data.join("updates-v1/state.json"), "state1").unwrap();

    let backup = dir.join("backup");
    install::backup_data(&data, &backup).unwrap();

    // The snapshot must NOT contain the pairing store or the update cache.
    assert!(!backup.join("muse-v1").exists(), "pairing data must be outside the rollback snapshot");
    assert!(!backup.join("updates-v1").exists(), "update cache must be outside the rollback snapshot");
    assert!(backup.join("settings-v1").exists());
    assert!(backup.join("settings-snapshot.json").exists());

    // Simulate the candidate run mutating user data and (same) pairing token.
    fs::write(data.join("settings-v1/settings-v1.json"), "new settings").unwrap();
    fs::write(data.join("session-v1/snapshot.json"), "new session").unwrap();
    fs::write(data.join("muse-v1/token"), "PAIR-TOKEN-BBB").unwrap();
    fs::write(data.join("updates-v1/state.json"), "state2").unwrap();

    let previous = dir.join("previous.exe");
    let current = dir.join("current.exe");
    fs::write(&previous, b"prev-exe").unwrap();
    fs::write(&current, b"cur-exe").unwrap();
    let previous_sha256 = hash_file(&previous).unwrap();
    let tx = install::Transaction {
        previous_version: "1.0.0".into(),
        version: "1.0.3-t1".into(),
        current: current.clone(),
        previous: previous.clone(),
        staged: dir.join("staged"),
        data_dir: data.clone(),
        backup: backup.clone(),
        root: dir.clone(),
        previous_sha256,
        release: dummy_release(),
        trust: Trust {
            release_public_key: "00".repeat(32),
            muse_public_key: "00".repeat(32),
            ssh_attestation_public_key: "00".repeat(32),
        },
    };
    install::restore(&tx).unwrap();

    // User stores are rolled back to the snapshot.
    assert_eq!(fs::read_to_string(data.join("settings-v1/settings-v1.json")).unwrap(), "old settings");
    assert_eq!(fs::read_to_string(data.join("session-v1/snapshot.json")).unwrap(), "old session");
    // Pairing data + update cache are preserved (untouched by restore).
    assert_eq!(fs::read_to_string(data.join("muse-v1/token")).unwrap(), "PAIR-TOKEN-BBB");
    assert_eq!(fs::read_to_string(data.join("muse-v1/binding.json")).unwrap(), "{\"peer\":\"phone-1\"}");
    assert_eq!(fs::read_to_string(data.join("updates-v1/state.json")).unwrap(), "state2");
    // Executable restored to the previous build.
    assert_eq!(fs::read(&current).unwrap(), b"prev-exe");

    std::fs::remove_dir_all(dir).ok();
}
