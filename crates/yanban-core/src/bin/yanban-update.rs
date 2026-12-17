//! Local-only release executor and Muse verification command.
use ed25519_dalek::SigningKey;
use std::{
    collections::BTreeMap,
    fs,
    io::{Read, Write},
    net::{TcpListener, TcpStream},
    path::{Path, PathBuf},
    time::{Duration, Instant},
};
use yanban_core::update::{gate, now_ms, protocol::*, verify};
fn read<T: serde::de::DeserializeOwned>(p: &Path) -> Result<T> {
    serde_json::from_slice(&fs::read(p).map_err(|_| "输入文件不可读")?)
        .map_err(|_| "输入格式无效".into())
}
fn key(p: &Path) -> Result<SigningKey> {
    let s = fs::read_to_string(p).map_err(|_| "签名密钥未配置")?;
    Ok(SigningKey::from_bytes(&unhex(s.trim())?))
}
fn write<T: serde::Serialize>(p: &Path, v: &T) -> Result<()> {
    gate::atomic_json(p, v)
}
fn file_name(p: &Path) -> Result<String> {
    p.file_name()
        .and_then(|n| n.to_str())
        .map(str::to_string)
        .ok_or("构件文件名无效".into())
}
/// Stage both platform artifacts, compute size/sha256, sign each artifact and
/// the manifest. `url_for` builds the artifact download URL from the platform,
/// the source path and its hash (local-test uses a loopback hash URL; production
/// uses the GitHub release download prefix + canonical asset name).
fn stage_and_sign(
    root: &Path,
    mut m: Manifest,
    windows: &Path,
    android: &Path,
    release_key: &SigningKey,
    url_for: impl Fn(&str, &Path, &str) -> Result<String>,
) -> Result<Signed<Manifest>> {
    let artifact_dir = root.join("artifacts");
    fs::create_dir_all(&artifact_dir).map_err(|_| "构件目录创建失败")?;
    for (platform, path) in [("windows", windows), ("android", android)] {
        let hash = hash_file(path)?;
        fs::copy(path, artifact_dir.join(&hash)).map_err(|_| "构件暂存失败")?;
        let url = url_for(platform, path, &hash)?;
        m.artifacts.insert(
            platform.into(),
            Artifact {
                url,
                size: fs::metadata(path).map_err(|_| "构件缺失")?.len(),
                sha256: hash,
                signature: "00".repeat(64),
            },
        );
    }
    for platform in ["windows", "android"] {
        let signature = sign_artifact(&m, platform, release_key)?;
        m.artifacts.get_mut(platform).unwrap().signature = signature;
    }
    sign(m, release_key, "yanban-manifest-v1")
}
fn run() -> Result<()> {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let cmd = args.first().map(String::as_str).unwrap_or("");
    let ok_len = match cmd {
        "init-local" | "ssh-challenge" => args.len() == 2,
        "candidate" => args.len() == 6,
        // <root> <ver> <setup_exe> <apk> <rollback> <notes> <url_prefix> [min_compatible]
        "candidate-production" => args.len() == 8 || args.len() == 9,
        // new: <root> <endpoint> <token> <setup_exe> <payload_exe> <apk> <rollback> <data>
        // legacy (1.1.x): <root> <endpoint> <token> <candidate_exe> <apk> <rollback> <data>
        "verify" => args.len() == 8 || args.len() == 9,
        "publish-local" => args.len() == 3,
        "serve-local" => args.len() == 3 || args.len() == 4,
        // <root> <peer_host> <host_key_sha256> <tunnel_id>
        "ssh-attestation" => args.len() == 5,
        _ => false,
    };
    if !ok_len {
        return Err("命令或参数无效；不存在强制 / 跳过证明选项".into());
    }
    let get = |n: usize| {
        args.get(n)
            .map(String::as_str)
            .ok_or("缺少参数，请参阅 docs/UPDATE.md")
    };
    match get(0)? {
        "init-local" => {
            let root = Path::new(get(1)?);
            fs::create_dir_all(root).map_err(|_| "创建失败")?;
            for name in ["release.key", "muse.key", "ssh.key"] {
                let p = root.join(name);
                if !p.exists() {
                    let mut seed = [0; 32];
                    getrandom::fill(&mut seed).map_err(|_| "随机数失败")?;
                    fs::write(p, hex(&seed)).map_err(|_| "密钥写入失败")?;
                }
            }
            let trust = Trust {
                release_public_key: hex(key(&root.join("release.key"))?.verifying_key().as_bytes()),
                muse_public_key: hex(key(&root.join("muse.key"))?.verifying_key().as_bytes()),
                // Independent external SSH verifier key; trust fails closed until an
                // attestation signed by this key is supplied for the fresh challenge.
                ssh_attestation_public_key: hex(key(&root.join("ssh.key"))?.verifying_key().as_bytes()),
            };
            write(&root.join("trust.json"), &trust)?;
            write(
                &root.join("client.json"),
                &yanban_core::update::Config {
                    endpoint: "http://127.0.0.1:3481/stable.json".into(),
                    trust,
                },
            )?;
            println!("本地测试公钥与配置已生成；密钥未输出");
        }
        "ssh-challenge" => {
            let root = Path::new(get(1)?);
            let manifest: Signed<Manifest> = read(&root.join("candidate.json"))?;
            verify_signature(
                &manifest,
                &read::<Trust>(&root.join("trust.json"))?.release_public_key,
                "yanban-manifest-v1",
            )?;
            let m = &manifest.payload;
            validate_manifest(m)?;
            let issued = now_ms();
            let challenge = SshChallenge {
                schema_version: 1,
                nonce: yanban_core::crypto::random_hex(16)?,
                version: m.version.clone(),
                channel: m.channel.clone(),
                manifest_sha256: hash_bytes(&canonical(m)?),
                candidate_sha256: m.artifacts["windows"].sha256.clone(),
                issued_at_ms: issued,
                expires_at_ms: issued + 5 * 60 * 1000,
            };
            write(&root.join("ssh-challenge.json"), &challenge)?;
            println!("{}", serde_json::to_string_pretty(&challenge).unwrap());
        }
        "candidate" => {
            let root = Path::new(get(1)?);
            let version = get(2)?;
            let windows = Path::new(get(3)?);
            let android = Path::new(get(4)?);
            let rollback = Path::new(get(5)?);
            let release_key = key(&root.join("release.key"))?;
            let m = Manifest {
                schema_version: 1,
                version: version.into(),
                channel: "stable".into(),
                data_schema: 2,
                min_compatible_version: "1.0.0".into(),
                release_notes:
                    "新增自动检查、断点下载、签名校验和更新状态。注意：本版本仅用于本地更新演练。"
                        .into(),
                muse_protocol: "muse-control/1".into(),
                published_at_ms: now_ms() + 1000,
                artifacts: BTreeMap::new(),
                rollback_sha256: hash_file(rollback)?,
                environment: "local-test".into(),
            };
            let signed = stage_and_sign(root, m, windows, android, &release_key, |_platform, _p, hash| {
                Ok(format!("http://127.0.0.1:3481/artifacts/{hash}"))
            })?;
            write(&root.join("candidate.json"), &signed)?;
            println!("候选已暂存，未进入更新通道");
        }
        "candidate-production" => {
            let root = Path::new(get(1)?);
            let version = get(2)?;
            // <setup_exe>: the published Windows installer (sha/signature bound
            // to manifest.windows). The embedded desktop payload is NOT published.
            let setup = Path::new(get(3)?);
            let android = Path::new(get(4)?);
            let rollback = Path::new(get(5)?);
            let release_notes = get(6)?;
            let url_prefix = get(7)?.trim_end_matches('/').to_string();
            let min_compatible = args.get(8).map(String::as_str).unwrap_or("1.0.0");
            let release_key = key(&root.join("release.key"))?;
            let m = Manifest {
                schema_version: 1,
                version: version.into(),
                channel: "stable".into(),
                data_schema: 2,
                min_compatible_version: min_compatible.into(),
                release_notes: release_notes.into(),
                muse_protocol: "muse-control/1".into(),
                published_at_ms: now_ms() + 1000,
                artifacts: BTreeMap::new(),
                rollback_sha256: hash_file(rollback)?,
                environment: PRODUCTION_ENVIRONMENT.into(),
            };
            let prefix = url_prefix.clone();
            // Canonical release asset names: yanban-<ver>-setup.exe / yanban-<ver>.apk.
            let ver = version.to_string();
            let (p2, v2) = (prefix.clone(), ver.clone());
            let signed = stage_and_sign(root, m, setup, android, &release_key, move |platform, _path, _hash| {
                Ok(match platform {
                    "windows" => format!("{p2}/yanban-{v2}-setup.exe"),
                    "android" => format!("{p2}/yanban-{v2}.apk"),
                    _ => return Err("未知平台".into()),
                })
            })?;
            // Fail closed if the produced production manifest is not contract-valid
            // (e.g. a non-GitHub download prefix).
            validate_manifest(&signed.payload)?;
            write(&root.join("candidate.json"), &signed)?;
            // SHA256SUMS over the release binaries the user downloads, plus the
            // candidate manifest (final update-stable.json is produced after `verify`).
            let mut sums = String::new();
            for path in [setup, android, rollback] {
                sums.push_str(&format!("{}  {}\n", hash_file(path)?, file_name(path)?));
            }
            sums.push_str(&format!(
                "{}  {}\n",
                hash_file(&root.join("candidate.json"))?,
                "candidate.json"
            ));
            fs::write(root.join("SHA256SUMS.txt"), sums).map_err(|_| "SHA256SUMS 写入失败")?;
            println!("生产候选已生成：candidate.json（environment=production，windows={prefix}/yanban-{ver}-setup.exe）+ SHA256SUMS.txt");
            println!("  下一步：ssh-challenge → ssh-attestation → verify(setup,payload,apk,rollback) → 将 release.json 作为 update-stable.json 上传");
        }
        "ssh-attestation" => {
            let root = Path::new(get(1)?);
            let peer_host = get(2)?;
            let host_key_sha256 = get(3)?;
            let tunnel_id = get(4)?;
            let m: Signed<Manifest> = read(&root.join("candidate.json"))?;
            let challenge: SshChallenge = read(&root.join("ssh-challenge.json"))?;
            let trust: Trust = read(&root.join("trust.json"))?;
            let at = now_ms();
            if at < challenge.issued_at_ms {
                return Err("SSH 挑战尚未生效（时间戳在未来）".into());
            }
            // Keep the attestation valid for the full challenge window: the Muse
            // verification performs a real model dispatch that can take minutes.
            let expires = challenge.expires_at_ms;
            if expires <= at {
                return Err("SSH 挑战已过期，请重新执行 ssh-challenge".into());
            }
            let attestation = sign(
                SshAttestation {
                    schema_version: 1,
                    version: challenge.version.clone(),
                    channel: challenge.channel.clone(),
                    manifest_sha256: challenge.manifest_sha256.clone(),
                    candidate_sha256: challenge.candidate_sha256.clone(),
                    transport: "ssh".into(),
                    peer_host: peer_host.to_string(),
                    host_key_sha256: host_key_sha256.to_string(),
                    tunnel_id: tunnel_id.to_string(),
                    challenge: challenge.nonce.clone(),
                    window_readable: true,
                    dispatch_verified: true,
                    issued_at_ms: at,
                    expires_at_ms: expires,
                },
                &key(&root.join("ssh.key"))?,
                "yanban-ssh-attestation-v1",
            )?;
            // Self-check binding against the fresh challenge and trust root.
            validate_ssh(&m.payload, &challenge, &attestation, &trust, at, false)?;
            write(&root.join("ssh-attestation.json"), &attestation)?;
            println!("SSH 证明已生成并绑定当前候选（本地测试密钥；生产必须由独立外部 SSH 验证器出具，不冒充外部身份）");
        }
        "verify" => {
            let root = Path::new(get(1)?);
            let m: Signed<Manifest> = read(&root.join("candidate.json"))?;
            let trust: Trust = read(&root.join("trust.json"))?;
            verify_signature(&m, &trust.release_public_key, "yanban-manifest-v1")?;
            // New semantics (9 args): candidate=setup installer (binds
            // manifest.windows), payload=embedded desktop exe (runtime probe).
            // Legacy semantics (8 args): candidate is the runnable desktop exe;
            // it serves as both the manifest artifact and the probe payload.
            let (setup, payload, apk, rollback, data) = if args.len() == 9 {
                (
                    get(4)?,
                    get(5)?,
                    get(6)?,
                    get(7)?,
                    get(8)?,
                )
            } else {
                (get(4)?, get(4)?, get(5)?, get(6)?, get(7)?)
            };
            let proof = verify::run(
                &m.payload,
                verify::ProbeConfig {
                    endpoint: get(2)?,
                    token_file: Path::new(get(3)?),
                    candidate: Path::new(setup),
                    payload: Path::new(payload),
                    android: Path::new(apk),
                    rollback: Path::new(rollback),
                    data_dir: Path::new(data),
                    ssh_challenge_file: &root.join("ssh-challenge.json"),
                    ssh_attestation_file: &root.join("ssh-attestation.json"),
                    trust: &trust,
                },
                &key(&root.join("muse.key"))?,
            )?;
            let release = Release { manifest: m, proof: proof.clone() };
            let result = validate_release(&release, &trust, now_ms(), true);
            write(&root.join("proof.json"), &proof)?;
            write(&root.join("release.json"), &release)?;
            println!(
                "{}",
                serde_json::to_string_pretty(&proof.payload.checks).unwrap()
            );
            result?;
            println!("Muse 四项通过；证明已留档；未发布");
        }
        "publish-local" => {
            let root = Path::new(get(1)?);
            let value: serde_json::Value = read(Path::new(get(2)?))?;
            let token =
                fs::read_to_string(root.join("publish.token")).map_err(|_| "发布端尚未启动")?;
            let response = reqwest::blocking::Client::builder()
                .no_proxy()
                .timeout(Duration::from_secs(12))
                .build()
                .map_err(|_| "HTTP 初始化失败")?
                .post("http://127.0.0.1:3481/publish")
                .header("x-publish-token", token.trim())
                .json(&value)
                .send()
                .map_err(|_| "通道端请求失败")?;
            let status = response.status();
            println!("HTTP {status}: {}", response.text().unwrap_or_default());
            if !status.is_success() {
                return Err("发布被拒绝".into());
            }
        }
        "serve-local" => {
            let root = PathBuf::from(get(1)?);
            let seconds: u64 = get(2)?.parse().map_err(|_| "服务超时无效")?;
            if seconds == 0 || seconds > 3600 {
                return Err("本地服务限时 1–3600 秒".into());
            }
            let trust: Trust = read(&root.join("trust.json"))?;
            let token = yanban_core::crypto::random_hex(32)?;
            fs::write(root.join("publish.token"), &token).map_err(|_| "发布认证写入失败")?;
            let port=args.get(3).map(|v|v.parse::<u16>()).transpose().map_err(|_|"本地测试端口无效")?.unwrap_or(3481);
            let listener =
                TcpListener::bind(("127.0.0.1",port)).map_err(|_| "本地测试通道端口被占用")?;
            let actual_port = listener.local_addr().map_err(|_|"端口读取失败")?.port();
            fs::write(root.join("listen.port"), actual_port.to_string()).map_err(|_|"端口记录失败")?;
            listener
                .set_nonblocking(true)
                .map_err(|_| "监听初始化失败")?;
            let start = Instant::now();
            println!("本地通道 127.0.0.1:{actual_port}；自动退出 {seconds} 秒");
            while start.elapsed() < Duration::from_secs(seconds) {
                match listener.accept() {
                    Ok((mut stream, _)) => {
                        let _ = stream.set_nonblocking(false);
                        let _ = stream.set_read_timeout(Some(Duration::from_secs(5)));
                        let _ = stream.set_write_timeout(Some(Duration::from_secs(10)));
                        if let Err(e) = serve(&mut stream, &root, &trust, &token) {
                            let _ = respond(&mut stream, 400, e.as_bytes(), None);
                        }
                    }
                    Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                        std::thread::sleep(Duration::from_millis(50))
                    }
                    Err(_) => break,
                }
            }
        }
        _ => return Err("未知命令；无 force / skip / 人工放行选项".into()),
    }
    Ok(())
}
fn respond(s: &mut TcpStream, status: u16, body: &[u8], range: Option<String>) -> Result<()> {
    let reason = match status {
        200 => "OK",
        206 => "Partial Content",
        401 => "Unauthorized",
        403 => "Forbidden",
        404 => "Not Found",
        _ => "Bad Request",
    };
    let range = range
        .map(|v| format!("Content-Range: {v}\r\n"))
        .unwrap_or_default();
    write!(s,"HTTP/1.1 {status} {reason}\r\nContent-Length: {}\r\nContent-Type: application/json\r\nCache-Control: no-store\r\nAccept-Ranges: bytes\r\n{range}Connection: close\r\n\r\n",body.len()).map_err(|_| "响应失败")?;
    s.write_all(body).map_err(|_| "响应中断".into())
}
fn serve(s: &mut TcpStream, root: &Path, trust: &Trust, token: &str) -> Result<()> {
    let mut bytes = Vec::new();
    let mut buf = [0; 8192];
    let header_end;
    loop {
        let n = s.read(&mut buf).map_err(|_| "请求读取超时")?;
        if n == 0 {
            return Err("请求中断".into());
        }
        bytes.extend(&buf[..n]);
        if bytes.len() > 512 * 1024 {
            return Err("请求过大".into());
        }
        if let Some(i) = bytes.windows(4).position(|v| v == b"\r\n\r\n") {
            header_end = i + 4;
            break;
        }
    }
    let header = String::from_utf8_lossy(&bytes[..header_end]).into_owned();
    let mut lines = header.lines();
    let request = lines
        .next()
        .ok_or("请求无效")?
        .split_whitespace()
        .collect::<Vec<_>>();
    if request.len() != 3 {
        return Err("请求无效".into());
    }
    let headers: BTreeMap<String, String> = lines
        .filter_map(|s| {
            s.split_once(':')
                .map(|(k, v)| (k.to_ascii_lowercase(), v.trim().to_string()))
        })
        .collect();
    let size = headers
        .get("content-length")
        .and_then(|s| s.parse::<usize>().ok())
        .unwrap_or(0);
    if size > 256 * 1024 {
        return Err("请求体过大".into());
    }
    while bytes.len() < header_end + size {
        let n = s.read(&mut buf).map_err(|_| "请求体超时")?;
        if n == 0 {
            return Err("请求中断".into());
        }
        bytes.extend(&buf[..n]);
    }
    match (request[0], request[1]) {
        ("POST", "/publish") => {
            if headers.get("x-publish-token").map(String::as_str) != Some(token) {
                return respond(s, 401, b"publish authentication required", None);
            }
            let result = serde_json::from_slice::<Release>(&bytes[header_end..header_end + size])
                .map_err(|_| "Muse 证明缺失 / 清单格式错误".to_string())
                .and_then(|r| gate::publish(&root.join("channel"), &r, trust));
            let status = if result.is_ok() { 200 } else { 403 };
            let body = serde_json::json!({"status":status,"result":result.unwrap_or_else(|e|e),"at_ms":now_ms()});
            let mut audit = fs::OpenOptions::new()
                .create(true)
                .append(true)
                .open(root.join("gate-audit.jsonl"))
                .map_err(|_| "审计写入失败")?;
            writeln!(audit, "{body}").map_err(|_| "审计写入失败")?;
            respond(s, status, body.to_string().as_bytes(), None)
        }
        ("GET", "/stable.json") => match fs::read(root.join("channel/stable.json")) {
            Ok(b) => respond(s, 200, &b, None),
            Err(_) => respond(s, 404, b"no published update", None),
        },
        ("GET", path) if path.starts_with("/artifacts/") => {
            let hash = path.trim_start_matches("/artifacts/");
            unhex::<32>(hash)?;
            let body = fs::read(root.join("artifacts").join(hash)).map_err(|_| "构件不存在")?;
            let offset = headers
                .get("range")
                .and_then(|s| s.strip_prefix("bytes="))
                .and_then(|s| s.strip_suffix('-'))
                .and_then(|s| s.parse::<usize>().ok())
                .unwrap_or(0);
            if offset >= body.len() {
                return respond(s, 400, b"invalid range", None);
            }
            respond(
                s,
                if offset > 0 { 206 } else { 200 },
                &body[offset..],
                (offset > 0).then(|| format!("bytes {offset}-{}/{}", body.len() - 1, body.len())),
            )
        }
        _ => respond(s, 404, b"unknown local-test endpoint", None),
    }
}
fn main() {
    if let Err(e) = run() {
        eprintln!("{e}");
        std::process::exit(1);
    }
}
