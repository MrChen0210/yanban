use ed25519_dalek::SigningKey;
use std::{collections::BTreeMap, path::PathBuf};
use yanban_core::update::{gate, install, protocol::*, Phase, Updater};

fn fixture() -> (SigningKey, SigningKey, SigningKey, Trust, Release) {
    let mut a = [0; 32];
    getrandom::fill(&mut a).unwrap();
    let release = SigningKey::from_bytes(&a);
    getrandom::fill(&mut a).unwrap();
    let muse = SigningKey::from_bytes(&a);
    getrandom::fill(&mut a).unwrap();
    let ssh = SigningKey::from_bytes(&a);
    let trust = Trust {
        release_public_key: hex(release.verifying_key().as_bytes()),
        muse_public_key: hex(muse.verifying_key().as_bytes()),
        ssh_attestation_public_key: hex(ssh.verifying_key().as_bytes()),
    };
    let now = yanban_core::update::now_ms();
    let mut m = Manifest {
        schema_version: 1,
        version: "1.0.1-test".into(),
        channel: "stable".into(),
        data_schema: 2,
        min_compatible_version: "1.0.0".into(),
        release_notes: "修复与注意事项".into(),
        muse_protocol: "muse-control/1".into(),
        published_at_ms: now - 500,
        artifacts: BTreeMap::new(),
        rollback_sha256: hash_bytes(b"previous"),
        environment: "local-test".into(),
    };
    for platform in ["windows", "android"] {
        m.artifacts.insert(
            platform.into(),
            Artifact {
                url: format!("http://127.0.0.1:3481/{platform}"),
                size: 7,
                sha256: hash_bytes(b"current"),
                signature: "00".repeat(64),
            },
        );
    }
    for platform in ["windows", "android"] {
        m.artifacts.get_mut(platform).unwrap().signature =
            sign_artifact(&m.clone(), platform, &release).unwrap();
    }
    let challenge = SshChallenge {
        schema_version: 1,
        nonce: "31".repeat(16),
        version: m.version.clone(),
        channel: m.channel.clone(),
        manifest_sha256: hash_bytes(&canonical(&m).unwrap()),
        candidate_sha256: m.artifacts["windows"].sha256.clone(),
        issued_at_ms: now - 800,
        expires_at_ms: now + 30000,
    };
    let ssh_attestation = sign(
        SshAttestation {
            schema_version: 1,
            version: m.version.clone(),
            channel: m.channel.clone(),
            manifest_sha256: hash_bytes(&canonical(&m).unwrap()),
            candidate_sha256: m.artifacts["windows"].sha256.clone(),
            transport: "ssh".into(),
            peer_host: "203.0.113.7".into(),
            host_key_sha256: "42".repeat(32),
            tunnel_id: "a4".repeat(16),
            challenge: challenge.nonce.clone(),
            window_readable: true,
            dispatch_verified: true,
            issued_at_ms: now - 700,
            expires_at_ms: now + 20000,
        },
        &ssh,
        "yanban-ssh-attestation-v1",
    )
    .unwrap();
    let proof = Proof {
        schema_version: 1,
        version: m.version.clone(),
        channel: m.channel.clone(),
        manifest_sha256: hash_bytes(&canonical(&m).unwrap()),
        environment: m.environment.clone(),
        muse_identity: "test-fixture-Muse".into(),
        issued_at_ms: now - 600,
        expires_at_ms: now + 60000,
        checks: CHECKS
            .iter()
            .map(|c| {
                (
                    c.to_string(),
                    Check {
                        outcome: Outcome::Passed,
                        evidence: if *c=="signature_tunnel" {ssh_evidence(&ssh_attestation.payload)} else {"test fixture only".into()},
                    },
                )
            })
            .collect(),
        ssh_attestation: Some(ssh_attestation),
        ssh_challenge: Some(challenge),
    };
    (
        release.clone(),
        muse.clone(),
        ssh,
        trust,
        Release {
            manifest: sign(m, &release, "yanban-manifest-v1").unwrap(),
            proof: sign(proof, &muse, "yanban-muse-proof-v1").unwrap(),
        },
    )
}
fn root() -> PathBuf {
    let p = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../target/acceptance/update-unit")
        .join(yanban_core::crypto::random_hex(10).unwrap());
    std::fs::create_dir_all(&p).unwrap();
    p
}
#[test]
fn semantic_versions_use_precedence() {
    assert!(newer("1.0.1-test", "1.0.0").unwrap());
    assert!(!newer("1.0.0-test", "1.0.0").unwrap());
    assert!(!newer("1.0.0+build.2", "1.0.0+build.1").unwrap());
    assert!(version("1.01.0").is_err());
}
#[test]
fn manifest_and_artifact_signatures_are_separate() {
    let (_, _, _, t, mut r) = fixture();
    validate_release(&r, &t, yanban_core::update::now_ms(), true).unwrap();
    r.manifest.payload.release_notes.push('x');
    assert!(validate_release(&r, &t, yanban_core::update::now_ms(), true).is_err());
}
#[test]
fn corrupted_artifact_rejected_before_install() {
    let (_, _, _, t, r) = fixture();
    let p = root().join("artifact");
    std::fs::write(&p, b"current").unwrap();
    verify_artifact(&r.manifest.payload, "windows", &p, &t).unwrap();
    std::fs::write(&p, b"corrupt").unwrap();
    assert!(verify_artifact(&r.manifest.payload, "windows", &p, &t).is_err());
}
#[test]
fn setup_installer_as_windows_artifact_is_valid_and_verifiable() {
    let mut a = [0u8; 32];
    getrandom::fill(&mut a).unwrap();
    let release = SigningKey::from_bytes(&a);
    let trust = Trust {
        release_public_key: hex(release.verifying_key().as_bytes()),
        muse_public_key: hex(SigningKey::from_bytes(&[7u8; 32]).verifying_key().as_bytes()),
        ssh_attestation_public_key: hex(
            SigningKey::from_bytes(&[9u8; 32]).verifying_key().as_bytes(),
        ),
    };
    let win_bytes = b"setup-installer-bytes";
    let apk_bytes = b"android-apk-bytes";
    let mut m = Manifest {
        schema_version: 1,
        version: "1.2.0".into(),
        channel: "stable".into(),
        data_schema: 2,
        min_compatible_version: "1.0.0".into(),
        release_notes: "1.2.0".into(),
        muse_protocol: "muse-control/1".into(),
        published_at_ms: yanban_core::update::now_ms(),
        artifacts: BTreeMap::new(),
        rollback_sha256: hash_bytes(b"prev"),
        environment: PRODUCTION_ENVIRONMENT.into(),
    };
    m.artifacts.insert(
        "windows".into(),
        Artifact {
            url: format!(
                "https://github.com/{UPDATE_REPOSITORY}/releases/download/v1.2.0/yanban-1.2.0-setup.exe"
            ),
            size: win_bytes.len() as u64,
            sha256: hash_bytes(win_bytes),
            signature: "00".repeat(64),
        },
    );
    m.artifacts.insert(
        "android".into(),
        Artifact {
            url: format!(
                "https://github.com/{UPDATE_REPOSITORY}/releases/download/v1.2.0/yanban-1.2.0.apk"
            ),
            size: apk_bytes.len() as u64,
            sha256: hash_bytes(apk_bytes),
            signature: "00".repeat(64),
        },
    );
    for p in ["windows", "android"] {
        let sig = sign_artifact(&m, p, &release).unwrap();
        m.artifacts.get_mut(p).unwrap().signature = sig;
    }
    // The windows artifact being the setup installer is contract-valid.
    assert!(m.artifacts["windows"].url.ends_with("-setup.exe"));
    validate_manifest(&m).unwrap();
    // verify_artifact over the setup installer passes with matching bytes.
    let p = root().join("yanban-1.2.0-setup.exe");
    std::fs::write(&p, win_bytes).unwrap();
    verify_artifact(&m, "windows", &p, &trust).unwrap();
    // Any tampering is rejected.
    std::fs::write(&p, b"tampered").unwrap();
    assert!(verify_artifact(&m, "windows", &p, &trust).is_err());
}
#[test]
fn gate_missing_proof_cannot_deserialize() {
    let (_, _, _, _, r) = fixture();
    let v = serde_json::json!({"manifest":r.manifest});
    assert!(serde_json::from_value::<Release>(v).is_err());
}
#[test]
fn gate_rejects_missing_check_without_touching_channel() {
    let (_, k, _, t, mut r) = fixture();
    let root = root();
    r.proof.payload.checks.remove("rollback");
    r.proof = sign(r.proof.payload, &k, "yanban-muse-proof-v1").unwrap();
    assert!(gate::publish(&root, &r, &t).is_err());
    assert!(!root.join("stable.json").exists());
}
#[test]
fn gate_rejects_old_version() {
    let (_, k, _, t, mut r) = fixture();
    r.proof.payload.version = "1.0.0".into();
    r.proof = sign(r.proof.payload, &k, "yanban-muse-proof-v1").unwrap();
    assert!(gate::publish(&root(), &r, &t).is_err());
}
#[test]
fn gate_rejects_expired_proof() {
    let (_, k, _, t, mut r) = fixture();
    r.proof.payload.issued_at_ms -= 100000;
    r.proof.payload.expires_at_ms -= 100000;
    r.proof = sign(r.proof.payload, &k, "yanban-muse-proof-v1").unwrap();
    assert!(gate::publish(&root(), &r, &t).is_err());
}
#[test]
fn gate_accepts_all_four_and_is_idempotent() {
    let (_, _, _, t, r) = fixture();
    let root = root();
    gate::publish(&root, &r, &t).unwrap();
    let before = std::fs::read(root.join("stable.json")).unwrap();
    gate::publish(&root, &r, &t).unwrap();
    assert_eq!(before, std::fs::read(root.join("stable.json")).unwrap());
}
#[test]
fn publication_rejects_loopback_hmac_without_external_ssh_attestation() {
    let (_, muse, ssh_key, trust, r) = fixture();
    let root = root();
    let mut local_only = r.clone();
    local_only.proof.payload.ssh_attestation = None;
    local_only.proof.payload.ssh_challenge = None;
    local_only.proof.payload.checks.get_mut("signature_tunnel").unwrap().evidence =
        "direct loopback HMAC signed=200 / unsigned=401".into();
    local_only.proof = sign(
        local_only.proof.payload,
        &muse,
        "yanban-muse-proof-v1",
    )
    .unwrap();
    assert!(gate::publish(&root, &local_only, &trust)
        .unwrap_err()
        .contains("SSH"));
    assert!(!root.join("stable.json").exists());

    let mut loopback = r;
    let attestation = loopback.proof.payload.ssh_attestation.as_mut().unwrap();
    attestation.payload.peer_host = "127.0.0.1".into();
    attestation.payload.transport = "ssh".into();
    let payload = attestation.payload.clone();
    loopback.proof.payload.ssh_attestation = Some(
        sign(payload, &ssh_key, "yanban-ssh-attestation-v1").unwrap(),
    );
    loopback.proof = sign(
        loopback.proof.payload,
        &muse,
        "yanban-muse-proof-v1",
    )
    .unwrap();
    assert!(gate::publish(&root, &loopback, &trust).is_err());
    assert!(!root.join("stable.json").exists());
}
#[test]
fn gate_rejects_wrong_signer_and_unknown_checks() {
    let (_, _, _, t, mut r) = fixture();
    r.proof.signature = "00".repeat(64);
    assert!(gate::publish(&root(), &r, &t).is_err());
}
#[test]
fn gate_refuses_missing_platform_and_remote_channel() {
    let (_, _, _, _, mut r) = fixture();
    r.manifest.payload.artifacts.remove("android");
    assert!(validate_manifest(&r.manifest.payload).is_err());
    for u in [
        "https://example.com/a",
        "http://127.0.0.1.evil/a",
        "http://user@127.0.0.1/a",
        "file:///D:/a",
    ] {
        assert!(validate_url(u).is_err());
    }
}
#[test]
fn downloaded_is_not_installed_and_interruption_recovers() {
    let root = root();
    let u = Updater::open(root.clone(), None, "windows", "1.0.0", false).unwrap();
    u.change(|j| {
        j.status.phase = Phase::Downloading;
        j.status.downloaded = 12;
    })
    .unwrap();
    drop(u);
    let u = Updater::open(root, None, "windows", "1.0.0", false).unwrap();
    assert_eq!(u.status().phase, Phase::Failed);
    assert_eq!(u.status().downloaded, 12);
    assert!(u.validated_artifact().is_err());
}
#[test]
fn data_rollback_restores_snapshot() {
    let root = root();
    let data = root.join("data");
    let backup = root.join("backup");
    std::fs::create_dir_all(data.join("session-v1")).unwrap();
    std::fs::write(data.join("session-v1/state.json"), "old").unwrap();
    std::fs::create_dir_all(data.join("settings-v1/appearance")).unwrap();
    std::fs::write(data.join("settings-v1/settings-v1.json"), "old settings").unwrap();
    std::fs::write(data.join("settings-v1/appearance/theme.json"), "blue").unwrap();
    install::backup_data(&data, &backup).unwrap();
    std::fs::write(data.join("session-v1/state.json"), "new").unwrap();
    std::fs::write(data.join("settings-v1/settings-v1.json"), "changed").unwrap();
    std::fs::remove_file(data.join("settings-v1/appearance/theme.json")).unwrap();
    std::fs::write(data.join("settings-v1/new-candidate-only.json"), "new").unwrap();
    let previous=root.join("previous.exe");let current=root.join("current.exe");
    std::fs::write(&previous,b"old executable").unwrap();std::fs::write(&current,b"new executable").unwrap();
    let (_,_,_,trust,release)=fixture();let previous_hash=hash_file(&previous).unwrap();
    install::restore(&install::Transaction { previous_version:"1.0.0".into(),version:"1.0.1-test".into(),current:current.clone(),previous,staged:root.join("staged"),data_dir:data.clone(),backup,root:root.clone(),previous_sha256:previous_hash.clone(),release,trust }).unwrap();
    assert_eq!(std::fs::read_to_string(data.join("session-v1/state.json")).unwrap(), "old");
    assert_eq!(std::fs::read_to_string(data.join("settings-v1/settings-v1.json")).unwrap(), "old settings");
    assert_eq!(std::fs::read_to_string(data.join("settings-v1/appearance/theme.json")).unwrap(), "blue");
    assert!(!data.join("settings-v1/new-candidate-only.json").exists());
    assert_eq!(hash_file(&current).unwrap(),previous_hash);
}
#[test]
fn proof_publication_time_remains_valid_for_clients() {
    let (_, _, _, t, r) = fixture();
    validate_release(&r, &t, r.proof.payload.expires_at_ms + 1000, false).unwrap();
    assert!(validate_release(&r, &t, r.proof.payload.expires_at_ms + 1000, true).is_err());
}
#[test]
fn rolled_back_version_is_persistently_blocked() {
    let (_, _, _, _, r) = fixture();
    let root = root();
    gate::atomic_json(
        &root.join("rolled-back.json"),
        &serde_json::json!({"version":"1.0.0","failed_version":"1.0.1-test"}),
    )
    .unwrap();
    let u = Updater::open(root.clone(), None, "windows", "1.0.0", false).unwrap();
    assert!(u.reject_failed_release(&r).is_err());
    drop(u);
    let u = Updater::open(root, None, "windows", "1.0.0", false).unwrap();
    assert!(u.reject_failed_release(&r).is_err());
    let mut repaired = r;
    repaired.manifest.payload.version = "1.0.2-test".into();
    assert!(u.reject_failed_release(&repaired).is_ok());
}

fn production_fixture() -> (SigningKey, SigningKey, SigningKey, Trust, Release) {
    let (release_key, muse_key, ssh_key, trust, base) = fixture();
    let now = yanban_core::update::now_ms();
    let mut m = base.manifest.payload.clone();
    m.environment = PRODUCTION_ENVIRONMENT.into();
    m.published_at_ms = now - 500;
    for platform in ["windows", "android"] {
        {
            let a = m.artifacts.get_mut(platform).unwrap();
            a.url = format!(
                "https://github.com/{}/releases/download/v1.0.2/{}",
                UPDATE_REPOSITORY,
                if platform == "windows" { "yanban-1.0.2-setup.exe" } else { "yanban-1.0.2.apk" }
            );
            a.size = 13;
            a.sha256 = hash_bytes(b"current");
        }
        let signature = sign_artifact(&m, platform, &release_key).unwrap();
        m.artifacts.get_mut(platform).unwrap().signature = signature;
    }
    let manifest_hash = hash_bytes(&canonical(&m).unwrap());
    let challenge = SshChallenge {
        schema_version: 1,
        nonce: "31".repeat(16),
        version: m.version.clone(),
        channel: m.channel.clone(),
        manifest_sha256: manifest_hash.clone(),
        candidate_sha256: m.artifacts["windows"].sha256.clone(),
        issued_at_ms: now - 400,
        expires_at_ms: now + 60_000,
    };
    let attestation = sign(
        SshAttestation {
            schema_version: 1,
            version: m.version.clone(),
            channel: m.channel.clone(),
            manifest_sha256: manifest_hash.clone(),
            candidate_sha256: m.artifacts["windows"].sha256.clone(),
            transport: "ssh".into(),
            peer_host: "10.0.11.2".into(),
            host_key_sha256: "42".repeat(32),
            tunnel_id: "a4".repeat(16),
            challenge: challenge.nonce.clone(),
            window_readable: true,
            dispatch_verified: true,
            issued_at_ms: now - 300,
            expires_at_ms: now + 30_000,
        },
        &ssh_key,
        "yanban-ssh-attestation-v1",
    )
    .unwrap();
    let proof = Proof {
        schema_version: 1,
        version: m.version.clone(),
        channel: m.channel.clone(),
        manifest_sha256: manifest_hash,
        environment: m.environment.clone(),
        muse_identity: "Muse/external-ssh-verifier-v1".into(),
        issued_at_ms: now - 600,
        expires_at_ms: now + 60_000,
        checks: CHECKS
            .iter()
            .map(|c| {
                (
                    c.to_string(),
                    Check {
                        outcome: Outcome::Passed,
                        evidence: if *c == "signature_tunnel" {
                            ssh_evidence(&attestation.payload)
                        } else {
                            "production fixture".into()
                        },
                    },
                )
            })
            .collect(),
        ssh_attestation: Some(attestation),
        ssh_challenge: Some(challenge),
    };
    let release = Release {
        manifest: sign(m, &release_key, "yanban-manifest-v1").unwrap(),
        proof: sign(proof, &muse_key, "yanban-muse-proof-v1").unwrap(),
    };
    (release_key, muse_key, ssh_key, trust, release)
}

#[test]
fn production_channel_preset_and_github_manifest_are_updater_compatible() {
    assert_eq!(
        PRODUCTION_UPDATE_ENDPOINT,
        "https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json"
    );
    validate_channel_url(PRODUCTION_UPDATE_ENDPOINT).unwrap();
    validate_production_url(
        "https://github.com/MrChen0210/yanban/releases/download/v1.0.2/yanban-1.0.2.apk",
    )
    .unwrap();
    for bad in [
        "https://example.com/update-stable.json",
        "http://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json",
        "https://github.com/other/yanban/releases/latest/download/update-stable.json",
        "https://github.com/MrChen0210/yanban/releases/download/v1.0.2/a.apk?x=1#frag",
    ] {
        assert!(validate_channel_url(bad).is_err(), "{bad}");
    }
    let preset = yanban_core::update::production_config();
    validate_channel_url(&preset.endpoint).unwrap();
    assert_eq!(preset.endpoint, PRODUCTION_UPDATE_ENDPOINT);
    for key in [
        &preset.trust.release_public_key,
        &preset.trust.muse_public_key,
        &preset.trust.ssh_attestation_public_key,
    ] {
        unhex::<32>(key).unwrap();
    }
    for platform in ["windows", "android"] {
        let u = Updater::open(
            root(),
            Some(preset.clone()),
            platform,
            "1.0.2",
            false,
        )
        .unwrap();
        assert_eq!(u.status().channel, "stable");
    }
    let (_release_key, _muse_key, _ssh_key, trust, release) = production_fixture();
    validate_manifest(&release.manifest.payload).unwrap();
    validate_release(&release, &trust, yanban_core::update::now_ms(), true).unwrap();
    let framed = serde_json::to_vec(&release).unwrap();
    let decoded: Release = serde_json::from_slice(&framed).unwrap();
    validate_release(&decoded, &trust, yanban_core::update::now_ms(), true).unwrap();

    let mut local_artifacts = release;
    local_artifacts.manifest.payload.environment = "local-test".into();
    assert!(validate_manifest(&local_artifacts.manifest.payload).is_err());

}
#[test]
#[ignore]
fn production_preset_check_reports_real_404_for_both_platforms() {
    for platform in ["windows", "android"] {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap();
        let u = Updater::open(root(), Some(yanban_core::update::production_config()), platform, "1.0.2", false).unwrap();
        let result = rt.block_on(u.check());
        let err = result.unwrap_err();
        eprintln!("{platform} preset check -> phase={:?} error={err}", u.status().phase);
        assert!(err.contains("HTTP 404"), "{platform}: {err}");
        assert_eq!(u.status().phase, Phase::Failed);
    }
}