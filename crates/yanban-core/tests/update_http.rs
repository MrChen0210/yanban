use ed25519_dalek::SigningKey;
use std::{
    collections::BTreeMap,
    fs,
    io::{Read, Write},
    net::TcpListener,
    path::PathBuf,
    process::{Child, Command},
    time::Duration,
};
use yanban_core::update::{gate, install, *};
fn root() -> PathBuf {
    let p = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../target/acceptance/update-http")
        .join(yanban_core::crypto::random_hex(8).unwrap());
    fs::create_dir_all(&p).unwrap();
    p
}
fn bind_fixture(r: &mut Release, release: &SigningKey, muse: &SigningKey, ssh: &SigningKey) {
    let now = now_ms();
    let mut m = r.manifest.payload.clone();
    m.published_at_ms = now - 500;
    for platform in ["windows", "android"] {
        let signature = sign_artifact(&m, platform, release).unwrap();
        m.artifacts.get_mut(platform).unwrap().signature = signature;
    }
    r.manifest = sign(m.clone(), release, "yanban-manifest-v1").unwrap();
    let manifest_hash = hash_bytes(&canonical(&m).unwrap());
    let challenge = SshChallenge {
        schema_version: 1, nonce: "31".repeat(16), version: m.version.clone(), channel: m.channel.clone(),
        manifest_sha256: manifest_hash.clone(), candidate_sha256: m.artifacts["windows"].sha256.clone(),
        issued_at_ms: now - 400, expires_at_ms: now + 60_000,
    };
    let attestation = sign(SshAttestation {
        schema_version: 1, version: m.version.clone(), channel: m.channel.clone(), manifest_sha256: manifest_hash.clone(),
        candidate_sha256: m.artifacts["windows"].sha256.clone(), transport: "ssh".into(), peer_host: "203.0.113.7".into(),
        host_key_sha256: "42".repeat(32), tunnel_id: "a4".repeat(16), challenge: challenge.nonce.clone(),
        window_readable: true, dispatch_verified: true, issued_at_ms: now - 300, expires_at_ms: now + 30_000,
    }, ssh, "yanban-ssh-attestation-v1").unwrap();
    let mut checks = r.proof.payload.checks.clone();
    checks.get_mut("signature_tunnel").unwrap().evidence = ssh_evidence(&attestation.payload);
    r.proof = sign(Proof {
        schema_version: 1, version: m.version.clone(), channel: m.channel.clone(), manifest_sha256: manifest_hash,
        environment: m.environment.clone(), muse_identity: "integration-test-only-fixture".into(), issued_at_ms: now - 600,
        expires_at_ms: now + 60_000, checks, ssh_attestation: Some(attestation), ssh_challenge: Some(challenge),
    }, muse, "yanban-muse-proof-v1").unwrap();
}
fn fixtures() -> (SigningKey, SigningKey, SigningKey, Trust, Release) {
    let mut b = [0; 32];
    getrandom::fill(&mut b).unwrap();
    let k = SigningKey::from_bytes(&b);
    getrandom::fill(&mut b).unwrap();
    let mk = SigningKey::from_bytes(&b);
    getrandom::fill(&mut b).unwrap();
    let sk = SigningKey::from_bytes(&b);
    let t = Trust {
        release_public_key: hex(k.verifying_key().as_bytes()),
        muse_public_key: hex(mk.verifying_key().as_bytes()),
        ssh_attestation_public_key: hex(sk.verifying_key().as_bytes()),
    };
    let n = now_ms();
    let mut m = Manifest {
        schema_version: 1,
        version: "1.0.1-test".into(),
        channel: "stable".into(),
        data_schema: 2,
        min_compatible_version: "1.0.0".into(),
        release_notes: "local integration fixture".into(),
        muse_protocol: "muse-control/1".into(),
        published_at_ms: n,
        rollback_sha256: hash_bytes(b"old"),
        environment: "local-test".into(),
        artifacts: BTreeMap::new(),
    };
    for p in ["windows", "android"] {
        m.artifacts.insert(
            p.into(),
            Artifact {
                url: format!(
                    "http://127.0.0.1:3481/artifacts/{}",
                    hash_bytes(b"test-artifact")
                ),
                size: 13,
                sha256: hash_bytes(b"test-artifact"),
                signature: "00".repeat(64),
            },
        );
    }
    for p in ["windows", "android"] {
        let sig = sign_artifact(&m, p, &k).unwrap();
        m.artifacts.get_mut(p).unwrap().signature = sig;
    }
    let p = Proof {
        schema_version: 1,
        version: m.version.clone(),
        channel: m.channel.clone(),
        environment: m.environment.clone(),
        manifest_sha256: hash_bytes(&canonical(&m).unwrap()),
        muse_identity: "integration-test-only-fixture".into(),
        issued_at_ms: n - 1000,
        expires_at_ms: n + 120000,
        checks: CHECKS
            .iter()
            .map(|c| {
                (
                    c.to_string(),
                    Check {
                        outcome: Outcome::Passed,
                        evidence: "isolated test fixture; not live candidate acceptance".into(),
                    },
                )
            })
            .collect(),
        ssh_attestation: None,
        ssh_challenge: None,
    };
    let mut r = Release {
            manifest: sign(m, &k, "yanban-manifest-v1").unwrap(),
            proof: sign(p, &mk, "yanban-muse-proof-v1").unwrap(),
        };
    bind_fixture(&mut r, &k, &mk, &sk);
    (k, mk, sk, t, r)
}
struct Server(Child);
impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.0.kill();
    }
}
#[test]
fn five_gate_cases_hit_actual_channel_write_endpoint() {
    let root = root();
    let (release_key, mk, ssh_key, trust, mut r) = fixtures();
    gate::atomic_json(&root.join("trust.json"), &trust).unwrap();
    fs::create_dir_all(root.join("artifacts")).unwrap();
    fs::write(
        root.join("artifacts").join(hash_bytes(b"test-artifact")),
        b"test-artifact",
    )
    .unwrap();
    let _server = Server(
        Command::new(env!("CARGO_BIN_EXE_yanban-update"))
            .args(["serve-local", root.to_str().unwrap(), "120", "0"])
            .stdout(std::process::Stdio::null())
            .spawn()
            .unwrap(),
    );
    let token = root.join("publish.token");
    let start = std::time::Instant::now();
    while !root.join("listen.port").exists() && start.elapsed() < Duration::from_secs(5) {
        std::thread::sleep(Duration::from_millis(50));
    }
    let token = fs::read_to_string(token).unwrap();
    let port=fs::read_to_string(root.join("listen.port")).unwrap();
    let mut manifest=r.manifest.payload.clone();
    for artifact in manifest.artifacts.values_mut(){artifact.url=artifact.url.replace(":3481",&format!(":{}",port.trim()));}
    r.manifest.payload=manifest;
    bind_fixture(&mut r,&release_key,&mk,&ssh_key);
    let http = reqwest::blocking::Client::builder()
        .no_proxy()
        .timeout(Duration::from_secs(10))
        .build()
        .unwrap();
    let mut missing = r.clone();
    missing.proof.payload.checks.remove("rollback");
    missing.proof = sign(missing.proof.payload, &mk, "yanban-muse-proof-v1").unwrap();
    let mut old = r.clone();
    old.proof.payload.version = "1.0.0".into();
    old.proof = sign(old.proof.payload, &mk, "yanban-muse-proof-v1").unwrap();
    let mut expired = r.clone();
    expired.proof.payload.issued_at_ms -= 200000;
    expired.proof.payload.expires_at_ms -= 200000;
    expired.proof = sign(expired.proof.payload, &mk, "yanban-muse-proof-v1").unwrap();
    let mut missing_ssh=r.clone();
    missing_ssh.proof.payload.ssh_attestation=None;
    missing_ssh.proof.payload.ssh_challenge=None;
    missing_ssh.proof=sign(missing_ssh.proof.payload,&mk,"yanban-muse-proof-v1").unwrap();
    let mut loopback=r.clone();
    loopback.proof.payload.ssh_attestation.as_mut().unwrap().payload.peer_host="127.0.0.1".into();
    let payload=loopback.proof.payload.ssh_attestation.as_ref().unwrap().payload.clone();
    loopback.proof.payload.ssh_attestation=Some(sign(payload,&ssh_key,"yanban-ssh-attestation-v1").unwrap());
    loopback.proof=sign(loopback.proof.payload,&mk,"yanban-muse-proof-v1").unwrap();
    let cases = [
        ("no_proof", serde_json::json!({"manifest":r.manifest}), 403),
        ("missing_ssh", serde_json::to_value(missing_ssh).unwrap(), 403),
        ("loopback_ssh", serde_json::to_value(loopback).unwrap(), 403),
        ("missing_check", serde_json::to_value(missing).unwrap(), 403),
        ("old_version", serde_json::to_value(old).unwrap(), 403),
        ("expired", serde_json::to_value(expired).unwrap(), 403),
        ("all_four_current", serde_json::to_value(&r).unwrap(), 200),
    ];
    let mut records = vec![];
    for (name, body, expected) in cases {
        let response = http
            .post(format!("http://127.0.0.1:{}/publish",port.trim()))
            .header("x-publish-token", token.trim())
            .json(&body)
            .send()
            .unwrap();
        let status = response.status().as_u16();
        let text = response.text().unwrap();
        assert_eq!(status, expected, "{name}: {text}");
        let channel_exists = root.join("channel/stable.json").exists();
        assert_eq!(channel_exists, status == 200);
        records.push(serde_json::json!({"case":name,"http":status,"channel_unchanged":!channel_exists,"result":text}));
    }
    gate::atomic_json(&root.join("gate-five-results.json"), &records).unwrap();
    let index =
        PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../target/acceptance/item-update");
    fs::create_dir_all(&index).unwrap();
    gate::atomic_json(&index.join("gate-five-results.json"), &records).unwrap();
    // Real download through the same server, including durable Range resume and no-update.
    let config = Config {
        endpoint: format!("http://127.0.0.1:{}/stable.json",port.trim()),
        trust: trust.clone(),
    };
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    rt.block_on(async {
        let u = Updater::open(
            root.join("client"),
            Some(config.clone()),
            "windows",
            "1.0.0",
            false,
        )
        .unwrap();
        assert_eq!(u.check().await.unwrap().phase, Phase::Available);
        fs::write(u.artifact_path().unwrap(), b"test-").unwrap();
        assert_eq!(u.download().await.unwrap().phase, Phase::PendingRestart);
        assert_eq!(u.status().downloaded, 13);
        fs::write(u.artifact_path().unwrap(), b"tampered-body").unwrap();
        assert!(u.validated_artifact().is_err());
        let u = Updater::open(
            root.join("latest"),
            Some(config),
            "windows",
            "1.0.1-test",
            false,
        )
        .unwrap();
        assert_eq!(u.check().await.unwrap().phase, Phase::Latest);
    });
}
#[test]
fn download_resumes_via_range_across_separate_attempts() {
    let root = root();
    let (k, mk, sk, trust, mut r) = fixtures();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    listener.set_nonblocking(true).unwrap();
    let addr = listener.local_addr().unwrap();
    for a in r.manifest.payload.artifacts.values_mut() {
        a.url = format!("http://{addr}/artifact");
    }
    let m = r.manifest.payload;
    r.manifest.payload=m;
    bind_fixture(&mut r,&k,&mk,&sk);
    let json = canonical(&r).unwrap();
    let handle = std::thread::spawn(move || {
        let start = std::time::Instant::now();
        let mut attempts = 0;
        while start.elapsed() < Duration::from_secs(15) {
            if let Ok((mut s, _)) = listener.accept() {
                s.set_nonblocking(false).unwrap();
                s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
                let mut buf = [0; 8192];
                let n = s.read(&mut buf).unwrap();
                let req = String::from_utf8_lossy(&buf[..n]);
                if req.contains("GET /manifest") {
                    write!(
                        s,
                        "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                        json.len()
                    )
                    .unwrap();
                    s.write_all(&json).unwrap();
                } else {
                    attempts += 1;
                    if attempts == 1 {
                        s.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 13\r\nConnection: close\r\n\r\ntest-").unwrap();
                    } else {
                        assert!(req.to_lowercase().contains("range: bytes=5-"));
                        s.write_all(b"HTTP/1.1 206 Partial Content\r\nContent-Length: 8\r\nContent-Range: bytes 5-12/13\r\nConnection: close\r\n\r\nartifact").unwrap();
                        return;
                    }
                }
            } else {
                std::thread::sleep(Duration::from_millis(10));
            }
        }
        panic!("bounded fixture server timed out")
    });
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    rt.block_on(async {
        let u = Updater::open(
            root,
            Some(Config {
                endpoint: format!("http://{addr}/manifest"),
                trust,
            }),
            "windows",
            "1.0.0",
            false,
        )
        .unwrap();
        u.check().await.unwrap();
        // Single attempt: a short body is surfaced as a failure (no internal
        // 3x retry loop), but the durable `.part` keeps the 5 bytes received.
        assert!(u.download().await.is_err());
        assert_eq!(u.status().phase, Phase::Failed);
        assert_eq!(u.status().retries, 1);
        // A later attempt resumes from the preserved offset via Range and finishes.
        assert_eq!(u.download().await.unwrap().phase, Phase::PendingRestart);
    });
    handle.join().unwrap();
}
#[test]
fn installation_failure_restores_executable_and_data() {
    let root = root();
    let (_, _, _, trust, r) = fixtures();
    let data = root.join("data");
    let backup = root.join("backup");
    fs::create_dir_all(data.join("session-v1")).unwrap();
    fs::write(data.join("session-v1/snapshot.json"), "old data").unwrap();
    fs::create_dir_all(data.join("settings-v1/nested")).unwrap();
    fs::write(data.join("settings-v1/settings-v1.json"), "old settings").unwrap();
    fs::write(data.join("settings-v1/nested/witness.json"), "before failure").unwrap();
    install::backup_data(&data, &backup).unwrap();
    fs::write(data.join("session-v1/snapshot.json"), "bad migration").unwrap();
    fs::write(data.join("settings-v1/settings-v1.json"), "changed settings").unwrap();
    fs::remove_file(data.join("settings-v1/nested/witness.json")).unwrap();
    fs::write(data.join("settings-v1/new.json"), "only candidate").unwrap();
    let previous = root.join("previous.exe");
    fs::write(&previous, b"old").unwrap();
    let current = root.join("current.exe");
    fs::write(&current, b"broken").unwrap();
    let tx = install::Transaction {
        previous_version: "1.0.0".into(),
        version: "1.0.1-test".into(),
        current: current.clone(),
        previous,
        staged: root.join("none"),
        data_dir: data.clone(),
        backup,
        root: root.clone(),
        previous_sha256: hash_bytes(b"old"),
        release: r,
        trust,
    };
    install::restore(&tx).unwrap();
    assert_eq!(fs::read(current).unwrap(), b"old");
    assert_eq!(
        fs::read(data.join("session-v1/snapshot.json")).unwrap(),
        b"old data"
    );
    assert_eq!(fs::read(data.join("settings-v1/settings-v1.json")).unwrap(),b"old settings");
    assert_eq!(fs::read(data.join("settings-v1/nested/witness.json")).unwrap(),b"before failure");
    assert!(!data.join("settings-v1/new.json").exists());
}

#[test]
fn check_failure_sets_one_line_error_and_logs_detail() {
    let root = root();
    let (_, _, _, trust, _) = fixtures();
    // Reserve an ephemeral port, then release it so connections are refused.
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let addr = listener.local_addr().unwrap();
    drop(listener);
    let config = Config {
        endpoint: format!("http://{addr}/stable.json"),
        trust,
    };
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    rt.block_on(async {
        let u = Updater::open(root.clone(), Some(config), "windows", "1.0.0", false).unwrap();
        let detail = u.check().await.unwrap_err();
        // The UI-facing Status.error is a single canned sentence, not the raw detail.
        let shown = u.status().error.expect("Status.error must be set on failure");
        assert!(
            shown == "无法连接更新服务器，请检查网络" || shown == "检查更新超时，请稍后重试",
            "unexpected one-liner: {shown} (detail: {detail})"
        );
        assert!(!shown.contains("http"), "user message must not leak the URL: {shown}");
        // The full detail (URL / underlying error) is persisted to update.log.
        let log = fs::read_to_string(root.join("update.log")).expect("update.log written");
        assert!(log.contains(&addr.to_string()), "log missing url: {log}");
        assert!(log.contains("失败"), "log missing detail: {log}");
    });
}
