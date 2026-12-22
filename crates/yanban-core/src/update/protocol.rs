use ed25519_dalek::{Signature, Signer, SigningKey, VerifyingKey};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{collections::BTreeMap, io::Read, path::Path};

pub type Result<T> = std::result::Result<T, String>;
pub const PROOF_WINDOW_MS: u64 = 15 * 60 * 1000;
pub const MAX_ARTIFACT: u64 = 1024 * 1024 * 1024;

pub fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}
pub fn unhex<const N: usize>(s: &str) -> Result<[u8; N]> {
    if s.len() != N * 2 {
        return Err("编码长度无效".into());
    }
    let mut bytes = [0; N];
    for (i, b) in bytes.iter_mut().enumerate() {
        *b = u8::from_str_radix(s.get(i * 2..i * 2 + 2).ok_or("编码无效")?, 16)
            .map_err(|_| "编码无效")?;
    }
    Ok(bytes)
}
pub fn hash_bytes(bytes: &[u8]) -> String {
    hex(&Sha256::digest(bytes))
}
pub fn hash_file(path: &Path) -> Result<String> {
    let mut f = std::fs::File::open(path).map_err(|_| "无法读取构件")?;
    let mut hash = Sha256::new();
    let mut buf = [0u8; 65536];
    loop {
        let n = f.read(&mut buf).map_err(|_| "无法读取构件")?;
        if n == 0 {
            break;
        }
        hash.update(&buf[..n]);
    }
    Ok(hex(&hash.finalize()))
}
pub fn canonical<T: Serialize>(v: &T) -> Result<Vec<u8>> {
    // The release tooling signs JSON with lexicographically sorted object keys.
    // Sort explicitly so the canonical bytes do not depend on the serde_json
    // `preserve_order` feature (which differs between build environments).
    fn sorted(value: serde_json::Value) -> serde_json::Value {
        match value {
            serde_json::Value::Object(map) => {
                let mut entries = map.into_iter().collect::<Vec<_>>();
                entries.sort_by(|a, b| a.0.cmp(&b.0));
                let mut output = serde_json::Map::new();
                for (key, value) in entries {
                    output.insert(key, sorted(value));
                }
                serde_json::Value::Object(output)
            }
            serde_json::Value::Array(items) => {
                serde_json::Value::Array(items.into_iter().map(sorted).collect())
            }
            other => other,
        }
    }
    serde_json::to_vec(&sorted(
        serde_json::to_value(v).map_err(|_| "无法序列化")?,
    ))
    .map_err(|_| "无法序列化".into())
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Signed<T> {
    pub payload: T,
    pub signature: String,
}
pub fn sign<T: Serialize>(payload: T, key: &SigningKey, domain: &str) -> Result<Signed<T>> {
    let mut msg = domain.as_bytes().to_vec();
    msg.push(0);
    msg.extend(canonical(&payload)?);
    let signature = hex(&key.sign(&msg).to_bytes());
    Ok(Signed { payload, signature })
}
pub fn verify_signature<T: Serialize>(v: &Signed<T>, key: &str, domain: &str) -> Result<()> {
    let key = VerifyingKey::from_bytes(&unhex(key)?).map_err(|_| "信任公钥无效")?;
    let mut msg = domain.as_bytes().to_vec();
    msg.push(0);
    msg.extend(canonical(&v.payload)?);
    key.verify_strict(&msg, &Signature::from_bytes(&unhex(&v.signature)?))
        .map_err(|_| "签名验证失败".into())
}
pub fn version(s: &str) -> Result<semver::Version> {
    semver::Version::parse(s).map_err(|_| "语义化版本无效".into())
}
pub fn newer(candidate: &str, current: &str) -> Result<bool> {
    Ok(version(candidate)?.cmp_precedence(&version(current)?) == std::cmp::Ordering::Greater)
}

#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Artifact {
    pub url: String,
    pub size: u64,
    pub sha256: String,
    pub signature: String,
}
/// Structured What's New content carried by newer update manifests.
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default, deny_unknown_fields)]
pub struct ReleaseNotes {
    pub new: Vec<String>,
    pub improved: Vec<String>,
    pub fixed: Vec<String>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Manifest {
    pub schema_version: u32,
    pub version: String,
    pub channel: String,
    pub data_schema: u32,
    pub min_compatible_version: String,
    pub release_notes: String,
    /// Structured notes; omitted from the canonical bytes when absent so old
    /// signed manifests keep verifying byte-for-byte.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub release_notes_sections: Option<ReleaseNotes>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub full_changelog_url: Option<String>,
    pub muse_protocol: String,
    pub published_at_ms: u64,
    pub artifacts: BTreeMap<String, Artifact>,
    pub rollback_sha256: String,
    pub environment: String,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum Outcome {
    Passed,
    Failed,
    Unknown,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Check {
    pub outcome: Outcome,
    pub evidence: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Proof {
    pub schema_version: u32,
    pub version: String,
    pub channel: String,
    pub manifest_sha256: String,
    pub environment: String,
    pub muse_identity: String,
    pub issued_at_ms: u64,
    pub expires_at_ms: u64,
    pub checks: BTreeMap<String, Check>,
    /// Independently signed evidence from the external SSH control path.
    /// A Muse-signed loopback probe alone is deliberately insufficient.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ssh_attestation: Option<Signed<SshAttestation>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ssh_challenge: Option<SshChallenge>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SshChallenge {
    pub schema_version: u32,
    pub nonce: String,
    pub version: String,
    pub channel: String,
    pub manifest_sha256: String,
    pub candidate_sha256: String,
    pub issued_at_ms: u64,
    pub expires_at_ms: u64,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SshAttestation {
    pub schema_version: u32,
    pub version: String,
    pub channel: String,
    pub manifest_sha256: String,
    pub candidate_sha256: String,
    pub transport: String,
    pub peer_host: String,
    pub host_key_sha256: String,
    pub tunnel_id: String,
    pub challenge: String,
    pub window_readable: bool,
    pub dispatch_verified: bool,
    pub issued_at_ms: u64,
    pub expires_at_ms: u64,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Release {
    pub manifest: Signed<Manifest>,
    pub proof: Signed<Proof>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Trust {
    pub release_public_key: String,
    pub muse_public_key: String,
    /// Public key for the independent external SSH verifier. Its signer is
    /// configured separately from the local Muse proof signer.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub ssh_attestation_public_key: String,
}
pub const CHECKS: [&str; 4] = [
    "connectivity",
    "read_dispatch",
    "signature_tunnel",
    "rollback",
];
pub const UPDATE_REPOSITORY: &str = "MrChen0210/yanban";
pub const PRODUCTION_UPDATE_ENDPOINT: &str =
    "https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json";
pub const PRODUCTION_ENVIRONMENT: &str = "production";

pub fn validate_manifest(m: &Manifest) -> Result<()> {
    if m.schema_version != 1
        || m.channel != "stable"
        || m.data_schema != 2
        || m.muse_protocol != "muse-control/1"
    {
        return Err("清单契约或通道不兼容".into());
    }
    let v = version(&m.version)?;
    if version(&m.min_compatible_version)? > v || m.release_notes.len() > 16000 {
        return Err("清单兼容版本或说明无效".into());
    }
    if m.environment != "local-test" && m.environment != PRODUCTION_ENVIRONMENT {
        return Err("不支持的更新环境".into());
    }
    if m.artifacts.len() != 2
        || !m.artifacts.contains_key("windows")
        || !m.artifacts.contains_key("android")
    {
        return Err("必须包含同批 Windows / Android 构件".into());
    }
    unhex::<32>(&m.rollback_sha256)?;
    for a in m.artifacts.values() {
        if m.environment == "local-test" {
            validate_url(&a.url)?;
        } else {
            validate_production_url(&a.url)?;
        }
        if a.size == 0 || a.size > MAX_ARTIFACT {
            return Err("构件大小无效".into());
        }
        unhex::<32>(&a.sha256)?;
        unhex::<64>(&a.signature)?;
    }
    Ok(())
}
pub fn validate_url(s: &str) -> Result<()> {
    let u = reqwest::Url::parse(s).map_err(|_| "更新地址无效")?;
    let loopback = matches!(u.host_str(), Some("127.0.0.1" | "[::1]" | "::1"));
    if u.scheme() != "http"
        || !loopback
        || !u.username().is_empty()
        || u.password().is_some()
        || u.fragment().is_some()
    {
        return Err("本地测试更新地址必须为回环 HTTP".into());
    }
    Ok(())
}
/// Official update assets live under the GitHub release path for the yanban repository.
pub fn validate_production_url(s: &str) -> Result<()> {
    let u = reqwest::Url::parse(s).map_err(|_| "更新地址无效")?;
    let host = u.host_str().unwrap_or_default();
    let prefix = format!("/{UPDATE_REPOSITORY}/releases/");
    if u.scheme() != "https"
        || host != "github.com"
        || !u.username().is_empty()
        || u.password().is_some()
        || u.fragment().is_some()
        || !u.path().starts_with(&prefix)
    {
        return Err("正式更新地址必须为 GitHub yanban Release HTTPS".into());
    }
    Ok(())
}
/// Configured update channel endpoints accept either local loopback HTTP tests
/// or the official GitHub release manifest HTTPS URL.
pub fn validate_channel_url(s: &str) -> Result<()> {
    if validate_url(s).is_ok() {
        return Ok(());
    }
    validate_production_url(s)
}
pub fn artifact_message(m: &Manifest, platform: &str) -> Result<String> {
    let a = m.artifacts.get(platform).ok_or("平台缺包")?;
    Ok(format!(
        "{}\n{}\n{}\n{}\n{}",
        m.version, m.channel, platform, a.size, a.sha256
    ))
}
pub fn sign_artifact(m: &Manifest, platform: &str, key: &SigningKey) -> Result<String> {
    Ok(sign(artifact_message(m, platform)?, key, "yanban-artifact-v1")?.signature)
}
pub fn verify_artifact(m: &Manifest, platform: &str, path: &Path, trust: &Trust) -> Result<()> {
    let a = m.artifacts.get(platform).ok_or("平台缺包")?;
    if std::fs::metadata(path).map_err(|_| "构件不存在")?.len() != a.size
        || hash_file(path)? != a.sha256
    {
        return Err("构件大小 / SHA-256 校验失败，已拒绝安装".into());
    }
    verify_signature(
        &Signed {
            payload: artifact_message(m, platform)?,
            signature: a.signature.clone(),
        },
        &trust.release_public_key,
        "yanban-artifact-v1",
    )
}
pub fn validate_release(r: &Release, trust: &Trust, at: u64, publishing: bool) -> Result<()> {
    let m = &r.manifest.payload;
    let p = &r.proof.payload;
    validate_manifest(m)?;
    verify_signature(&r.manifest, &trust.release_public_key, "yanban-manifest-v1")?;
    verify_signature(&r.proof, &trust.muse_public_key, "yanban-muse-proof-v1")?;
    if p.schema_version != 1
        || p.version != m.version
        || p.channel != m.channel
        || p.environment != m.environment
        || p.manifest_sha256 != hash_bytes(&canonical(m)?)
        || p.muse_identity.trim().is_empty()
    {
        return Err("Muse 证明版本 / 构件 / 环境绑定不符".into());
    }
    if p.expires_at_ms <= p.issued_at_ms
        || p.expires_at_ms - p.issued_at_ms > PROOF_WINDOW_MS
        || m.published_at_ms < p.issued_at_ms
        || m.published_at_ms > p.expires_at_ms
        || (publishing && (at < p.issued_at_ms || at >= p.expires_at_ms))
    {
        return Err("Muse 证明过期或时间窗无效".into());
    }
    // Installed clients verify the immutable publication time; proofs do not expire an already published release.
    if !publishing && (at < m.published_at_ms || at < p.issued_at_ms) {
        return Err("清单来自未来".into());
    }
    if p.checks.len() != 4
        || CHECKS.iter().any(|c| {
            !p.checks
                .get(*c)
                .is_some_and(|v| v.outcome == Outcome::Passed && !v.evidence.trim().is_empty())
        })
    {
        return Err("Muse 四项验证未全部通过，禁止推送".into());
    }
    let challenge = p
        .ssh_challenge
        .as_ref()
        .ok_or("缺少本候选的 SSH 挑战，禁止推送")?;
    let ssh = p
        .ssh_attestation
        .as_ref()
        .ok_or("缺少独立 SSH 隧道证明，禁止推送")?;
    validate_ssh(m, challenge, ssh, trust, at, publishing)?;
    if p.checks["signature_tunnel"].evidence != ssh_evidence(&ssh.payload)
        || p.checks["signature_tunnel"].evidence.contains("loopback")
        || p.checks["signature_tunnel"].evidence.contains("local-hmac")
        || p.muse_identity == "Muse/local-hmac-verifier-v1"
        || ssh.payload.expires_at_ms > p.expires_at_ms
    {
        return Err("SSH 签名证据与本次验证不符".into());
    }
    for (platform, artifact) in &m.artifacts {
        verify_signature(
            &Signed {
                payload: artifact_message(m, platform)?,
                signature: artifact.signature.clone(),
            },
            &trust.release_public_key,
            "yanban-artifact-v1",
        )?;
    }
    Ok(())
}

pub fn ssh_evidence(a: &SshAttestation) -> String {
    format!(
        "ssh-v1 verified tunnel={} host-key-sha256={} challenge={} HMAC=200/401",
        a.tunnel_id, a.host_key_sha256, a.challenge
    )
}

pub fn validate_ssh(
    m: &Manifest,
    c: &SshChallenge,
    signed: &Signed<SshAttestation>,
    trust: &Trust,
    at: u64,
    publishing: bool,
) -> Result<()> {
    let key = &trust.ssh_attestation_public_key;
    if key.is_empty()
        || key.eq_ignore_ascii_case(&trust.muse_public_key)
        || key.eq_ignore_ascii_case(&trust.release_public_key)
    {
        return Err("独立 SSH 验证公钥未配置或与本地签名密钥重复".into());
    }
    verify_signature(signed, key, "yanban-ssh-attestation-v1")?;
    let windows = &m
        .artifacts
        .get("windows")
        .ok_or("缺少 Windows 构件")?
        .sha256;
    if c.schema_version != 1
        || c.version != m.version
        || c.channel != m.channel
        || c.manifest_sha256 != hash_bytes(&canonical(m)?)
        || &c.candidate_sha256 != windows
        || unhex::<16>(&c.nonce)? == [0; 16]
        || c.expires_at_ms <= c.issued_at_ms
        || c.expires_at_ms - c.issued_at_ms > 5 * 60 * 1000
        || c.issued_at_ms < m.published_at_ms.saturating_sub(1000)
        || c.issued_at_ms > at
        || (publishing && c.expires_at_ms <= at)
    {
        return Err("SSH 挑战过期或未绑定当前候选".into());
    }
    let a = &signed.payload;
    // Require the resolved SSH peer IP, never the local forwarding port or a DNS alias.
    let peer = a
        .peer_host
        .parse::<std::net::IpAddr>()
        .map_err(|_| "SSH 证明缺少远端 IP")?
        .to_canonical();
    if a.schema_version != 1
        || a.version != m.version
        || a.channel != m.channel
        || a.manifest_sha256 != c.manifest_sha256
        || &a.candidate_sha256 != windows
        || a.challenge != c.nonce
        || a.transport != "ssh"
        || peer.is_loopback()
        || peer.is_unspecified()
        || peer.is_multicast()
        || unhex::<32>(&a.host_key_sha256)? == [0; 32]
        || unhex::<16>(&a.tunnel_id)? == [0; 16]
        || !a.window_readable
        || !a.dispatch_verified
        || a.expires_at_ms <= a.issued_at_ms
        || a.issued_at_ms < c.issued_at_ms
        || a.expires_at_ms > c.expires_at_ms
        || a.issued_at_ms > at
        || (publishing && a.expires_at_ms <= at)
    {
        return Err("SSH 证明缺少有效远端隧道、主机密钥或候选派发绑定".into());
    }
    Ok(())
}
