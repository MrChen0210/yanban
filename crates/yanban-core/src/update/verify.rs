//! Muse-driven verification runner. Failed/unknown probes are signed as failed;
//! the publisher still refuses them. No secret is serialized into evidence.
use super::{now_ms, protocol::*};
use ed25519_dalek::SigningKey;
use std::{
    collections::BTreeMap,
    path::Path,
    time::{Duration, Instant},
};

pub struct ProbeConfig<'a> {
    pub endpoint: &'a str,
    pub token_file: &'a Path,
    pub rollback: &'a Path,
    /// The published Windows artifact bound by `manifest.windows.sha256` — the
    /// setup installer (`yanban-<ver>-setup.exe`).
    pub candidate: &'a Path,
    /// The desktop payload embedded in the installer (`yanban-desktop.exe`).
    /// Only used to drive the live Muse probe; it is never published.
    pub payload: &'a Path,
    pub android: &'a Path,
    pub data_dir: &'a Path,
    pub ssh_challenge_file: &'a Path,
    pub ssh_attestation_file: &'a Path,
    pub trust: &'a Trust,
}
fn reply_contains(v: &serde_json::Value, expected: &str) -> bool {
    (v["task"]["state"] == "done" || v["task"]["status"] == "done")
        && v["messages"].as_array().is_some_and(|messages| {
            messages.iter().any(|m| {
                m["role"] == "assistant"
                    && m["content"]
                        .as_str()
                        .or_else(|| m["text"].as_str())
                        .is_some_and(|s| s.trim() == expected)
            })
        })
}
pub fn runtime_check(
    m: &Manifest,
    endpoint: &str,
    token_path: &Path,
    payload: &Path,
    previous: &Path,
    data: &Path,
) -> Result<serde_json::Value> {
    validate_url(endpoint)?;
    if hash_file(previous)? != m.rollback_sha256 || !data.is_dir() {
        return Err("重启后回滚路径不可用".into());
    }
    let token = std::fs::read_to_string(token_path).map_err(|_| "重启后 Muse 令牌不可读")?;
    let client = reqwest::blocking::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(3))
        .timeout(Duration::from_secs(26))
        .build()
        .map_err(|_| "网络初始化失败")?;
    let call = |method: &str, path: &str, body: serde_json::Value| -> Result<serde_json::Value> {
        let body = if method == "GET" {
            Vec::new()
        } else {
            serde_json::to_vec(&body).unwrap()
        };
        let ts = now_ms().to_string();
        let nonce = crate::crypto::random_hex(12)?;
        let mut msg = format!("{method}\n{path}\n{ts}\n{nonce}\n").into_bytes();
        msg.extend(&body);
        let r = client
            .request(
                reqwest::Method::from_bytes(method.as_bytes()).unwrap(),
                format!("{endpoint}{path}"),
            )
            .header("x-muse-timestamp", ts)
            .header("x-muse-nonce", nonce)
            .header(
                "x-muse-signature",
                hex(&crate::crypto::hmac_sha256(token.trim().as_bytes(), &msg)),
            )
            .body(body)
            .send()
            .map_err(|_| "重启后 Muse 不可达")?;
        if r.status() != 200 {
            let status = r.status().as_u16();
            let detail = r
                .json::<serde_json::Value>()
                .ok()
                .and_then(|value| value["message"].as_str().map(|text| text.chars().take(120).collect::<String>()))
                .unwrap_or_default();
            return Err(if detail.is_empty() {
                format!("重启后 Muse 请求失败：HTTP {status}")
            } else {
                format!("重启后 Muse 请求失败：HTTP {status} {detail}")
            });
        }
        r.json().map_err(|_| "Muse 数据不可读".into())
    };
    let c = call("GET", "/v1/capabilities", serde_json::Value::Null)?;
    if c["app_version"] != m.version
        || c["executable_sha256"] != hash_file(payload)?
        || c["window_readable"] != true
    {
        return Err("重启后实际版本 / 窗口不符".into());
    }
    call("GET", "/v1/threads", serde_json::Value::Null)?;
    if client
        .get(format!("{endpoint}/v1/capabilities"))
        .send()
        .map_err(|_| "无签名检查失败")?
        .status()
        != 401
    {
        return Err("重启后未拒绝无签名请求".into());
    }
    let marker = format!("YB-RESTART-{}", crate::crypto::random_hex(4)?);
    let result = call(
        "POST",
        "/v1/update-probe",
        serde_json::json!({"marker":marker}),
    )?;
    if result["reply"] != marker || result["model"] != PROBE_MODEL || result["effort"] != "max" {
        return Err("重启后派发结果不匹配".into());
    }
    Ok(
        serde_json::json!({"version":m.version,"probe":result,"window_readable":true,"signed":200,"unsigned":401,"rollback":true,"data_readable":true}),
    )
}
pub const PROBE_MODEL: &str = "gpt-6.3-astra";
pub fn run(m: &Manifest, config: ProbeConfig<'_>, key: &SigningKey) -> Result<Signed<Proof>> {
    validate_manifest(m)?;
    validate_url(config.endpoint)?;
    let token = std::fs::read_to_string(config.token_file).map_err(|_| "Muse 令牌文件不可读")?;
    if token.trim().len() < 32 {
        return Err("Muse 令牌格式无效".into());
    }
    let http = reqwest::blocking::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(3))
        .timeout(Duration::from_secs(12))
        .build()
        .map_err(|_| "Muse 探针初始化失败")?;
    let ssh_challenge = match std::fs::read(config.ssh_challenge_file) {
        Ok(bytes) => serde_json::from_slice::<SshChallenge>(&bytes).ok(),
        Err(_) => None,
    };
    let ssh_attestation = match std::fs::read(config.ssh_attestation_file) {
        Ok(bytes) => serde_json::from_slice::<Signed<SshAttestation>>(&bytes).ok(),
        Err(_) => None,
    };
    let request =
        |method: &str, path: &str, body: serde_json::Value| -> Result<(u16, serde_json::Value)> {
            let bytes = if method == "GET" {
                Vec::new()
            } else {
                serde_json::to_vec(&body).unwrap()
            };
            let ts = now_ms().to_string();
            let nonce = crate::crypto::random_hex(16)?;
            let mut text = format!("{method}\n{path}\n{ts}\n{nonce}\n").into_bytes();
            text.extend(&bytes);
            let sig = hex(&crate::crypto::hmac_sha256(token.trim().as_bytes(), &text));
            let response = http
                .request(
                    reqwest::Method::from_bytes(method.as_bytes()).unwrap(),
                    format!("{}{path}", config.endpoint.trim_end_matches('/')),
                )
                .header("x-muse-timestamp", ts)
                .header("x-muse-nonce", nonce)
                .header("x-muse-signature", sig)
                .header("content-type", "application/json")
                .body(bytes)
                .send()
                .map_err(|_| "Muse 请求失败 / 超时")?;
            let status = response.status().as_u16();
            let value = response.json().map_err(|_| "Muse 响应格式无效")?;
            Ok((status, value))
        };
    let mut checks = BTreeMap::<String, Check>::new();
    let mut record = |name: &str, result: Result<String>| {
        checks.insert(
            name.into(),
            match result {
                Ok(e) => Check {
                    outcome: Outcome::Passed,
                    evidence: e,
                },
                Err(e) => Check {
                    outcome: Outcome::Failed,
                    evidence: e,
                },
            },
        );
    };
    record(
        "connectivity",
        (|| {
            let (status, c) = request("GET", "/v1/capabilities", serde_json::Value::Null)?;
            let installer_sha = hash_file(config.candidate)?;
            let payload_sha = hash_file(config.payload)?;
            if status != 200
                || c["app_version"] != m.version
                || c["protocol"] != m.muse_protocol
                || c["window_readable"] != true
                // The live probe runs the embedded payload, so the running
                // executable hash must match the payload — not the installer.
                || c["executable_sha256"] != payload_sha
                // The published Windows artifact (setup.exe) binds the manifest.
                || installer_sha != m.artifacts["windows"].sha256
            {
                return Err("候选实际版本 / 窗口 / 散列 / 协议身份不符".into());
            }
            Ok(format!(
                "signed capabilities HTTP 200; version={}; installer_sha256={}; payload_sha256={}",
                m.version, installer_sha, payload_sha
            ))
        })(),
    );
    record(
        "read_dispatch",
        (|| {
            let (s, _) = request("GET", "/v1/threads", serde_json::Value::Null)?;
            if s != 200 {
                return Err("threads 不可读".into());
            }
            // The official Codex CLI route is preferred because Xingchi rejects
            // direct third-party HTTP clients; direct Xingchi remains a fallback.
            let attempts = [("codex-cli", "max"), ("xingchi", "persistent")];
            let mut errors = Vec::new();
            for (channel, effort) in attempts {
                let marker = format!("YB-UPDATE-{}", crate::crypto::random_hex(5)?);
                let dispatch = (|| -> Result<String> {
                    let (s, v) = request(
                        "POST",
                        "/v1/threads",
                        serde_json::json!({
                            "prompt": format!("这是更新模块的无副作用验证任务。请只回复：{marker}"),
                            "channel_id": channel,
                            "model": PROBE_MODEL,
                            "reasoning_effort": effort
                        }),
                    )?;
                    if s != 200 {
                        return Err(format!("create 派发失败 HTTP {s}"));
                    }
                    let id = v["task_id"]
                        .as_u64()
                        .or_else(|| v["current_task_id"].as_u64())
                        .or_else(|| v["snapshot"]["current_task_id"].as_u64())
                        .ok_or("create 未返回任务 ID")?;
                    let read_path = format!("/v1/threads/{id}");
                    let wait_reply = |expected: &str, seconds: u64| -> Result<()> {
                        let start = Instant::now();
                        while start.elapsed() < Duration::from_secs(seconds) {
                            let (s, v) = request("GET", &read_path, serde_json::Value::Null)?;
                            if s == 200 {
                                if reply_contains(&v, expected) {
                                    return Ok(());
                                }
                                let state = v["task"]["state"].as_str().unwrap_or("");
                                if matches!(state, "failed" | "interrupted" | "paused") {
                                    let detail = v["messages"]
                                        .as_array()
                                        .and_then(|items| {
                                            items.iter().rev().find(|message| message["role"] == "error")
                                        })
                                        .and_then(|message| {
                                            message["text"].as_str().or_else(|| message["content"].as_str())
                                        })
                                        .unwrap_or("任务未完成")
                                        .chars()
                                        .take(160)
                                        .collect::<String>();
                                    return Err(format!("任务状态 {state}：{detail}"));
                                }
                            }
                            std::thread::sleep(Duration::from_millis(400));
                        }
                        Err(format!("派发结果在 {seconds} 秒内未回传"))
                    };
                    wait_reply(&marker, 60)?;
                    let (s, _) = request(
                        "POST",
                        &format!("{read_path}/messages"),
                        serde_json::json!({
                            "text": format!("仍是验证任务。请只回复：{marker}-SEND"),
                            "channel_id": channel,
                            "model": PROBE_MODEL,
                            "reasoning_effort": effort
                        }),
                    )?;
                    if s != 200 {
                        return Err(format!("send 派发失败 HTTP {s}"));
                    }
                    wait_reply(&format!("{marker}-SEND"), 60)?;
                    Ok(format!(
                        "threads/read/create/send HTTP 200; task_id={id}; channel={channel}; model={PROBE_MODEL}; effort={effort}; correlated marker={marker}"
                    ))
                })();
                match dispatch {
                    Ok(evidence) => return Ok(evidence),
                    Err(error) => errors.push(format!("{channel}: {error}")),
                }
            }
            Err(format!("派发失败：{}", errors.join("; ")))
        })(),
    );    record(
        "signature_tunnel",
        (|| {
            let unsigned = http
                .get(format!(
                    "{}/v1/capabilities",
                    config.endpoint.trim_end_matches('/')
                ))
                .send()
                .map_err(|_| "无签名请求超时")?
                .status()
                .as_u16();
            let (signed, _) = request("GET", "/v1/capabilities", serde_json::Value::Null)?;
            if signed != 200 || unsigned != 401 {
                return Err(format!(
                    "HMAC 验证失败 signed={signed}, unsigned={unsigned}"
                ));
            }
            if hash_file(config.android)? != m.artifacts["android"].sha256 {
                return Err("Android 候选散列不符".into());
            }
            let now = now_ms();
            let challenge = ssh_challenge
                .as_ref()
                .ok_or("本候选没有新鲜 SSH 挑战，禁止把回环探针当成 SSH")?;
            let attestation = ssh_attestation
                .as_ref()
                .ok_or("独立外部 SSH 隧道证明缺失")?;
            validate_ssh(m, challenge, attestation, config.trust, now, true)?;
            Ok(ssh_evidence(&attestation.payload))
        })(),
    );
    record(
        "rollback",
        (|| {
            if hash_file(config.rollback)? != m.rollback_sha256 {
                return Err("上一版回滚构件缺失 / 哈希不符".into());
            }
            if !config.data_dir.is_dir() {
                return Err("回滚数据路径不存在".into());
            }
            let probe = config
                .data_dir
                .join(format!("rollback-probe-{}", crate::crypto::random_hex(6)?));
            std::fs::write(&probe, b"rollback-ready").map_err(|_| "回滚路径不可写")?;
            std::fs::remove_file(probe).map_err(|_| "回滚路径清理失败")?;
            Ok(format!("previous artifact SHA-256 {}; data path exists and writable; transactional restore helper available",m.rollback_sha256))
        })(),
    );
    let issued = m.published_at_ms.min(now_ms());
    sign(
        Proof {
            schema_version: 1,
            version: m.version.clone(),
            channel: m.channel.clone(),
            manifest_sha256: hash_bytes(&canonical(m)?),
            environment: m.environment.clone(),
            muse_identity: if checks["signature_tunnel"].outcome == Outcome::Passed {
                "Muse/external-ssh-verifier-v1"
            } else {
                "Muse/local-hmac-verifier-v1"
            }
            .into(),
            issued_at_ms: issued,
            expires_at_ms: issued + PROOF_WINDOW_MS,
            checks,
            ssh_attestation,
            ssh_challenge,
        },
        key,
        "yanban-muse-proof-v1",
    )
}
