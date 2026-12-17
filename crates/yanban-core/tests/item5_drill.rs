//! Item 5 drill: drive the real `yanban-update` CLI + real `serve-local` channel
//! + `gate::publish` + `Updater::check/download`, loading the client config from
//! a `client.json` file exactly like the desktop shell does.
//!
//! What is REAL here: key/trust generation (CLI `init-local`), candidate signing
//! (in-process with the CLI-generated release key, mirroring `candidate`), the
//! SSH challenge + attestation (CLI `ssh-challenge` / `ssh-attestation`), the
//! local HTTP channel (`serve-local`), the publish gate (`POST /publish`), the
//! `Updater` check/download/verify transport.
//!
//! What is NOT run here: the live Muse four-check dispatch (`verify::run`
//! connectivity/read_dispatch/signature_tunnel/rollback against a running app on
//! 127.0.0.1:3491). That needs a live GUI app + model channel and cannot run in
//! this headless session; it is covered by the gate/signature logic used below
//! and by `update_http.rs`/`update.rs`. The Proof here is a labelled fixture, not
//! a claim of a live probe.

use ed25519_dalek::SigningKey;
use std::{
    collections::BTreeMap,
    fs,
    io::{Read, Write},
    net::TcpListener,
    path::{Path, PathBuf},
    process::{Child, Command},
    time::Duration,
};
use yanban_core::update::*;

fn bin() -> &'static str {
    env!("CARGO_BIN_EXE_yanban-update")
}
fn tmp(tag: &str) -> PathBuf {
    let p = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../target/acceptance/item5-drill")
        .join(format!("{tag}-{}", yanban_core::crypto::random_hex(8).unwrap()));
    fs::create_dir_all(&p).unwrap();
    p
}
fn run_cli(args: &[&str]) {
    let out = Command::new(bin()).args(args).output().unwrap();
    assert!(
        out.status.success(),
        "cli {:?} failed: {}",
        args,
        String::from_utf8_lossy(&out.stderr)
    );
}
fn read_key(path: &Path) -> SigningKey {
    let s = fs::read_to_string(path).unwrap();
    SigningKey::from_bytes(&unhex::<32>(s.trim()).unwrap())
}

struct Server(Child);
impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.0.kill();
    }
}

#[test]
fn cli_produces_local_test_and_production_candidates() {
    let d = tmp("cli");
    let win = d.join("yanban-setup.exe");
    let apk = d.join("yanban.apk");
    let prev = d.join("previous.exe");
    fs::write(&win, b"win-binary").unwrap();
    fs::write(&apk, b"apk-binary").unwrap();
    fs::write(&prev, b"prev-binary").unwrap();
    let root = d.join("keys");
    run_cli(&["init-local", root.to_str().unwrap()]);

    // local-test candidate
    run_cli(&[
        "candidate",
        root.to_str().unwrap(),
        "1.0.3-t1",
        win.to_str().unwrap(),
        apk.to_str().unwrap(),
        prev.to_str().unwrap(),
    ]);
    let local: Signed<Manifest> = serde_json::from_slice(&fs::read(root.join("candidate.json")).unwrap()).unwrap();
    assert_eq!(local.payload.environment, "local-test");
    assert!(local.payload.artifacts["windows"].url.starts_with("http://127.0.0.1:3481/artifacts/"));
    validate_manifest(&local.payload).unwrap();

    // production candidate + SHA256SUMS
    run_cli(&[
        "candidate-production",
        root.to_str().unwrap(),
        "1.0.3",
        win.to_str().unwrap(),
        apk.to_str().unwrap(),
        prev.to_str().unwrap(),
        "发布说明",
        "https://github.com/MrChen0210/yanban/releases/download/v1.0.3",
        "1.0.0",
    ]);
    let prod: Signed<Manifest> = serde_json::from_slice(&fs::read(root.join("candidate.json")).unwrap()).unwrap();
    assert_eq!(prod.payload.environment, PRODUCTION_ENVIRONMENT);
    assert_eq!(
        prod.payload.artifacts["windows"].url,
        "https://github.com/MrChen0210/yanban/releases/download/v1.0.3/yanban-1.0.3-setup.exe"
    );
    validate_manifest(&prod.payload).unwrap();
    // windows artifact is the setup installer; android is the apk (canonical names).
    assert_eq!(
        prod.payload.artifacts["android"].url,
        "https://github.com/MrChen0210/yanban/releases/download/v1.0.3/yanban-1.0.3.apk"
    );
    let sums = fs::read_to_string(root.join("SHA256SUMS.txt")).unwrap();
    assert!(sums.contains("yanban-setup.exe"));
    assert!(sums.contains(&prod.payload.artifacts["windows"].sha256));
    assert!(sums.contains("candidate.json"));
}

#[test]
fn end_to_end_publish_and_updater_check_download_via_client_json() {
    let d = tmp("drill");
    let root = d.join("keys");
    run_cli(&["init-local", root.to_str().unwrap()]);
    let release_key = read_key(&root.join("release.key"));
    let muse_key = read_key(&root.join("muse.key"));
    let trust: Trust = serde_json::from_slice(&fs::read(root.join("trust.json")).unwrap()).unwrap();

    // artifacts served by serve-local from root/artifacts/{sha}
    let win_bytes = b"windows-artifact-fixture-bytes";
    let apk_bytes = b"android-artifact-fixture-bytes";
    let win_sha = hash_bytes(win_bytes);
    let apk_sha = hash_bytes(apk_bytes);
    let art_dir = root.join("artifacts");
    fs::create_dir_all(&art_dir).unwrap();
    fs::write(art_dir.join(&win_sha), win_bytes).unwrap();
    fs::write(art_dir.join(&apk_sha), apk_bytes).unwrap();

    // start serve-local on an ephemeral port, wait for listen.port
    let server = Server(
        Command::new(bin())
            .args(["serve-local", root.to_str().unwrap(), "300", "0"])
            .stdout(std::process::Stdio::null())
            .spawn()
            .unwrap(),
    );
    let port_file = root.join("listen.port");
    let start = std::time::Instant::now();
    while !port_file.exists() && start.elapsed() < Duration::from_secs(5) {
        std::thread::sleep(Duration::from_millis(50));
    }
    let port = fs::read_to_string(&port_file).unwrap().trim().to_string();
    let base = format!("http://127.0.0.1:{port}");

    // build a local-test manifest whose artifact URLs point at this server, sign
    // it with the CLI-generated release key (mirrors the `candidate` command).
    let now = now_ms();
    let mut m = Manifest {
        schema_version: 1,
        version: "1.0.3-t1".into(),
        channel: "stable".into(),
        data_schema: 2,
        min_compatible_version: "1.0.0".into(),
        release_notes: "item5 drill".into(),
        muse_protocol: "muse-control/1".into(),
        published_at_ms: now - 500,
        rollback_sha256: hash_bytes(b"prev"),
        environment: "local-test".into(),
        artifacts: BTreeMap::new(),
    };
    for (p, sha, size) in [
        ("windows", win_sha.clone(), win_bytes.len() as u64),
        ("android", apk_sha.clone(), apk_bytes.len() as u64),
    ] {
        m.artifacts.insert(p.into(), Artifact {
            url: format!("{base}/artifacts/{sha}"),
            size,
            sha256: sha,
            signature: "00".repeat(64),
        });
    }
    for p in ["windows", "android"] {
        let s = sign_artifact(&m, p, &release_key).unwrap();
        m.artifacts.get_mut(p).unwrap().signature = s;
    }
    let candidate = sign(m.clone(), &release_key, "yanban-manifest-v1").unwrap();
    gate::atomic_json(&root.join("candidate.json"), &candidate).unwrap();

    // real CLI: fresh SSH challenge + locally-signed attestation bound to it
    run_cli(&["ssh-challenge", root.to_str().unwrap()]);
    let hk = "42".repeat(32);
    let tn = "a4".repeat(16);
    run_cli(&["ssh-attestation", root.to_str().unwrap(), "203.0.113.7", &hk, &tn]);
    let challenge: SshChallenge =
        serde_json::from_slice(&fs::read(root.join("ssh-challenge.json")).unwrap()).unwrap();
    let attestation: Signed<SshAttestation> =
        serde_json::from_slice(&fs::read(root.join("ssh-attestation.json")).unwrap()).unwrap();

    // assemble a Release. Four checks are labelled fixtures (live Muse dispatch
    // not available headless); signature_tunnel uses the real CLI attestation.
    let mut checks = BTreeMap::new();
    for c in CHECKS {
        checks.insert(c.to_string(), Check {
            outcome: Outcome::Passed,
            evidence: if c == "signature_tunnel" {
                ssh_evidence(&attestation.payload)
            } else {
                "item5 integration drill fixture (not a live Muse probe)".into()
            },
        });
    }
    let manifest_sha = hash_bytes(&canonical(&m).unwrap());
    let proof = Proof {
        schema_version: 1,
        version: m.version.clone(),
        channel: m.channel.clone(),
        manifest_sha256: manifest_sha,
        environment: m.environment.clone(),
        muse_identity: "Muse/external-ssh-verifier-v1".into(),
        issued_at_ms: now - 600,
        // Keep the proof window at the protocol maximum; the CLI SSH attestation
        // is valid for the full 5-minute challenge window after the 1.1.0 fix.
        expires_at_ms: now - 600 + PROOF_WINDOW_MS,
        checks,
        ssh_attestation: Some(attestation),
        ssh_challenge: Some(challenge),
    };
    let release = Release { manifest: candidate, proof: sign(proof, &muse_key, "yanban-muse-proof-v1").unwrap() };
    validate_release(&release, &trust, now_ms(), true).unwrap();

    // publish through the real gate via the serve-local endpoint
    let token = fs::read_to_string(root.join("publish.token")).unwrap();
    let http = reqwest::blocking::Client::builder().no_proxy().timeout(Duration::from_secs(10)).build().unwrap();
    let resp = http
        .post(format!("{base}/publish"))
        .header("x-publish-token", token.trim())
        .json(&release)
        .send()
        .unwrap();
    let status = resp.status().as_u16();
    let body = resp.text().unwrap_or_default();
    assert_eq!(status, 200, "publish rejected: {body}");
    assert!(root.join("channel/stable.json").exists());

    // write a client.json (desktop-style Config) and drive the real Updater from it
    let data = d.join("data");
    fs::create_dir_all(&data).unwrap();
    let cfg = Config { endpoint: format!("{base}/stable.json"), trust: trust.clone() };
    gate::atomic_json(&data.join("update-channel.json"), &cfg).unwrap();
    let loaded: Config = serde_json::from_slice(&fs::read(data.join("update-channel.json")).unwrap()).unwrap();

    let rt = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
    rt.block_on(async {
        let u = Updater::open(d.join("cache"), Some(loaded), "windows", "1.0.0", false).unwrap();
        let found = u.check().await.unwrap();
        assert_eq!(found.phase, Phase::Available);
        let downloaded = u.download().await.unwrap();
        assert_eq!(downloaded.phase, Phase::PendingRestart);
        assert_eq!(downloaded.downloaded, win_bytes.len() as u64);
        let (_r, path) = u.validated_artifact().unwrap();
        assert_eq!(fs::read(path).unwrap(), win_bytes);
        // An already-current client reports Latest.
        let latest = Updater::open(d.join("cache-latest"), Some(Config { endpoint: format!("{base}/stable.json"), trust }), "windows", "1.0.3-t1", false).unwrap();
        assert_eq!(latest.check().await.unwrap().phase, Phase::Latest);
    });
    drop(server);
}
