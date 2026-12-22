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
        release_notes_sections: None,
        full_changelog_url: None,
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
#[test]
#[ignore]
fn online_local() {
 let d=PathBuf::from(std::env::var_os("YB_DRILL").unwrap());
 let (k,mk,sk,trust,mut r)=fixtures();
 let m=&mut r.manifest.payload;
 m.version=yanban_core::VERSION.into(); m.rollback_sha256=hash_file(&d.join("yanban-desktop.exe")).unwrap();
 for (name,a) in &mut m.artifacts {let f=d.join(name); a.sha256=hash_file(&f).unwrap();a.size=fs::metadata(f).unwrap().len();a.url=format!("http://127.0.0.1:39481/{name}");}
 bind_fixture(&mut r,&k,&mk,&sk);
 validate_release(&r,&trust,now_ms(),false).unwrap();
 let cfg=Config{endpoint:"http://127.0.0.1:39481/stable.json".into(),trust};
 gate::atomic_json(&d.join("data/update-channel.json"),&cfg).unwrap();gate::atomic_json(&d.join("fixture.json"),&r).unwrap();
 tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap().block_on(async {
 let u=Updater::open(d.join("android-cache"),Some(cfg),"android","1.0.0",false).unwrap();
 let found=u.check().await.unwrap();assert_eq!(found.phase,Phase::Available);let downloaded=u.download().await.unwrap();u.validated_artifact().unwrap();gate::atomic_json(&d.join("android-core.json"),&[found,downloaded]).unwrap();});
}