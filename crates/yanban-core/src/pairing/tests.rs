use super::*;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use crate::pairing::wss;
#[derive(Default, Clone)]
struct Memory(Arc<Mutex<Option<Vec<u8>>>>);
impl Vault for Memory {
    fn read(&self) -> Result<Option<Vec<u8>>> {
        Ok(self.0.lock().unwrap().clone())
    }
    fn write(&self, b: &[u8]) -> Result<()> {
        *self.0.lock().unwrap() = Some(b.to_vec());
        Ok(())
    }
}
fn host(v: Memory) -> Arc<Host> {
    Host::new(
        Box::new(v),
        LOCAL_PORT,
        Arc::new(|_, v, _| Box::pin(async move { Ok(v) })),
    )
    .unwrap()
}
fn ticket(h: &Host) -> Link {
    let offer = h.invite(Some("127.0.0.1:3473")).unwrap();
    let code = offer["code"].as_str().unwrap();
    assert_eq!(code.len(), 8);
    assert!(code.bytes().all(|b| b.is_ascii_digit()), "配对码应为 8 位数字：{code}");
    let qr = offer["qr"].as_str().expect("扫码直连应返回二维码");
    assert!(qr.starts_with("data:image/svg+xml"), "二维码应为 SVG data URI");
    let connect_link = offer["connect_link"].as_str().unwrap();
    assert!(connect_link.starts_with("yanban://pair?") && connect_link.contains(code), "连接链接应含配对码");
    let instruction = offer["instruction"].as_str().unwrap();
    assert!(instruction.contains("专属标识") && instruction.contains("连接地址"));
    assert!(!instruction.contains(code), "接入指令不得包含配对码");
    assert!(instruction.contains(offer["invite_id"].as_str().unwrap()));
    let expires = offer["expires_ms"].as_u64().unwrap();
    let now = now_ms();
    assert!(expires > now + TTL - 2_000 && expires <= now + TTL, "有效期应为 2 分钟");
    assert!(!h.status().to_string().contains(code));
    h.state.lock().unwrap().invite.clone().unwrap().link
}

#[test]
fn eight_digit_code_expiry_lockout_and_legacy_code_rejected() {
    let h = host(Memory::default());
    let offer = h.invite(Some("127.0.0.1:3473")).unwrap();
    let code = offer["code"].as_str().unwrap().to_string();
    assert!(code_key(&code).is_ok());
    assert!(code_key("ABCDEFGHIJKLMNOPQRSTUVWX").is_err(), "旧 24 位码必须失效");
    assert!(code_key("1234567").is_err());
    assert!(code_key("123456789").is_err());
    assert!(code_key("1234ABCD").is_err());
    // 5 次错码后锁定 10 分钟，且生成新码被拒绝。
    for _ in 0..MAX_ATTEMPTS {
        h.state.lock().unwrap().register_failed_attempt();
    }
    let status = h.status();
    assert_eq!(status["locked"], true);
    assert_eq!(status["attempts_left"], 0);
    assert!(h.invite(Some("127.0.0.1:3473")).is_err());
    // 锁定过期后可重新生成。
    h.state.lock().unwrap().locked_until = now_ms().saturating_sub(1);
    assert!(h.invite(Some("127.0.0.1:3473")).is_ok());
    // 只有错误码会累计；成功的确认清空计数。
    let link = h.state.lock().unwrap().invite.clone().unwrap().link;
    h.confirm(&link, &json!({"assistant":"OK","confirm":true})).unwrap();
    assert_eq!(h.state.lock().unwrap().failed_attempts, 0);
}

#[test]
fn expiry_cancel_reissue_and_confirmation() {
    let h = host(Memory::default());
    let req = json!({"assistant":"Test","confirm":true});
    let first = ticket(&h);
    let second = ticket(&h);
    assert!(h.confirm(&first, &req).is_err());
    assert!(h.confirm(&second, &json!({"assistant":"Test"})).is_err());
    h.state.lock().unwrap().invite.as_mut().unwrap().expires = now_ms();
    assert!(h.confirm(&second, &req).is_err());
    let third = ticket(&h);
    h.clear(false).unwrap();
    assert!(h.confirm(&third, &req).is_err());
    assert!(address("http://example.com:80").is_err());
    assert!(address("user@host:9").is_err());
}
#[test]
fn exactly_one_claim_survives_and_rebinding_revokes_old_access() {
    let v = Memory::default();
    let h = host(v.clone());
    let offer = ticket(&h);
    let claims = (0..8)
        .map(|_| {
            let h = h.clone();
            let o = offer.clone();
            std::thread::spawn(move || {
                h.confirm(&o, &json!({"assistant":"A","confirm":true}))
                    .is_ok()
            })
        })
        .collect::<Vec<_>>();
    assert_eq!(
        claims
            .into_iter()
            .filter_map(|t| t.join().ok())
            .filter(|v| *v)
            .count(),
        1
    );
    let old = h
        .state
        .lock()
        .unwrap()
        .bindings
        .first()
        .unwrap()
        .link
        .clone();
    let h = host(v.clone());
    assert!(h.authorized(&old));
    let next = ticket(&h);
    assert!(h.authorized(&old));
    h.confirm(&next, &json!({"assistant":"B","confirm":true}))
        .unwrap();
    assert!(h.authorized(&old), "previous assistant stays connected");
    assert_eq!(h.binding_names().len(), 2);
    assert_eq!(h.binding_name().as_deref(), Some("B"));
    h.clear(true).unwrap();
    assert!(host(v).status()["bound"].is_null());
}

#[tokio::test]
async fn new_connection_wins_and_calls_auto_switch_active() {
    let h = host(Memory::default());
    let first = ticket(&h);
    h.confirm(&first, &json!({"assistant":"Muse","confirm":true})).unwrap();
    let second = ticket(&h);
    h.confirm(&second, &json!({"assistant":"Dot","confirm":true})).unwrap();
    assert_eq!(h.binding_name().as_deref(), Some("Dot"));
    assert_eq!(h.binding_names(), vec!["Muse".to_string(), "Dot".to_string()]);
    // Explicitly making Muse effective revokes Dot's takeover (still connected).
    h.activate_assistant("Muse").unwrap();
    assert_eq!(h.binding_name().as_deref(), Some("Muse"));
    assert_eq!(h.binding_names().len(), 2);
    // Revoking the effective assistant does not auto-promote Dot.
    assert!(h.revoke_assistant("Muse").unwrap());
    assert_eq!(h.binding_name(), None);
    assert_eq!(h.binding_names(), vec!["Dot".to_string()]);
    // 1.3.2：已连接助理发起调用，系统自动将其设为生效（不让用户手动切）。
    let bindings = h.state.lock().unwrap().bindings.clone();
    let dot = bindings.iter().find(|binding| binding.assistant == "Dot").unwrap().link.clone();
    h.handle(&dot, json!({"name":"status","arguments":{}})).await.unwrap();
    assert_eq!(h.binding_name().as_deref(), Some("Dot"));
}
#[tokio::test]
async fn encrypted_channel_fragmentation_and_unmatched_keys() {
    for matching in [true, false] {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let first: Key = random_bytes(32).unwrap().try_into().unwrap();
        let mut second = first;
        if !matching {
            second[0] ^= 1;
        }
        let client = async {
            let s = TcpStream::connect(addr).await.unwrap();
            Channel::open(s, &first, true).await
        };
        let server = async {
            let (s, _) = listener.accept().await.unwrap();
            Channel::open(s, &second, false).await
        };
        let (a, b) = tokio::join!(client, server);
        if !matching {
            assert!(a.is_err() && b.is_err());
            continue;
        }
        let (mut a, mut b) = (a.unwrap(), b.unwrap());
        let data = json!({"text":"大段文本".repeat(30000)});
        let (sent, received) = tokio::join!(a.send(&data), b.receive());
        sent.unwrap();
        assert_eq!(received.unwrap(), data);
    }
}
#[tokio::test]
async fn relay_has_no_offline_mailbox() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap().to_string();
    let server = tokio::spawn(relay::serve(listener));
    let id = tag(&random_bytes(32).unwrap().try_into().unwrap());
    let offline = relay::join(&addr, id, false).await.unwrap_err();
    assert_eq!(offline, "中继已连接，但对端不在线");
    let mut a = relay::join(&addr, id, true).await.unwrap();
    let b = relay::join(&addr, id, false).await.unwrap();
    relay::matched(&mut a).await.unwrap();
    drop(b);
    drop(a);
    let offline = relay::join(&addr, id, false).await.unwrap_err();
    assert_eq!(offline, "中继已连接，但对端不在线");
    server.abort();
}

#[tokio::test]
async fn relay_unreachable_is_reported_separately_from_offline() {
    let probe = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = probe.local_addr().unwrap().to_string();
    drop(probe);
    let error = relay::join(&addr, [0u8; 16], false).await.unwrap_err();
    assert!(error.starts_with("中继不可达"), "{error}");
}

#[test]
fn cloud_relay_address_and_default_invite() {
    assert_eq!(
        address("https://relay.example.com/yanbanAuth").unwrap(),
        "https://relay.example.com/yanbanAuth"
    );
    assert_eq!(
        address("https://relay.example.com:8443/yanbanAuth").unwrap(),
        "https://relay.example.com:8443/yanbanAuth"
    );
    assert!(address("https://").is_err());
    assert!(address("https://bad host/x").is_err());
    assert!(address("https://host:0/x").is_err());
    let h = host(Memory::default());
    let offer = h.invite(None).unwrap();
    let connect = offer["connect_address"].as_str().unwrap();
    assert!(connect.starts_with("https://"), "默认应走云端中继：{connect}");
    if std::env::var("YANBAN_RELAY").is_err() {
        assert_eq!(connect, DEFAULT_RELAY);
    }
    let instruction = offer["instruction"].as_str().unwrap();
    assert!(instruction.contains("远程 MCP URL"));
    assert!(h.status()["default_relay"].as_str().unwrap().starts_with("https://"));
    // 1.3.11 删除本机直连：传本机地址也回落默认云端中继并生成远程 URL。
    let local = h.invite(Some("127.0.0.1:3472")).unwrap();
    assert!(local["connect_address"].as_str().unwrap().starts_with("https://"));
    assert!(local["remote_url"].as_str().is_some());
}

#[test]
fn wss_address_parses_and_keeps_hostport_compat() {
    // 原有 host:port 行为不变。
    assert_eq!(address("127.0.0.1:3473").unwrap(), "127.0.0.1:3473");
    assert!(address("http://example.com:80").is_err());
    assert!(address("user@host:9").is_err());
    // 新增 wss:// 支持（默认 443 与默认路径 /）。
    assert_eq!(address("wss://relay.example.com").unwrap(), "wss://relay.example.com/");
    assert_eq!(
        address("wss://relay.example.com:8443/route").unwrap(),
        "wss://relay.example.com:8443/route"
    );
    // 非法 wss 被拒。
    assert!(address("wss://").is_err());
    assert!(address("wss://bad host/x").is_err());
    assert!(address("wss://host:0/x").is_err());
    // WssUrl::parse 规范化。
    let u = wss::WssUrl::parse("wss://relay.example.com:443").unwrap();
    assert_eq!(u.port, 443);
    assert_eq!(u.path, "/");
}

/// 用本机 openssl 现场生成测试用「自建 CA + 由它签发的 localhost 服务器证书」。
/// 返回 (ca_der, server_leaf_der, server_key_pkcs8_der)。用真正的证书链，避免把
/// 非 CA 的自签叶子当信任锚导致 webpki 校验失败。
fn gen_test_cert(dir: &std::path::Path) -> Option<(Vec<u8>, Vec<u8>, Vec<u8>)> {
    use std::process::Command;
    let available = Command::new("openssl").arg("version").output().map(|o| o.status.success()).unwrap_or(false);
    if !available {
        return None;
    }
    let run = |args: &[&str]| -> bool {
        Command::new("openssl")
            .args(args)
            .current_dir(dir)
            .output()
            .map(|o| o.status.success())
            .unwrap_or(false)
    };
    // 自建 CA
    if !run(&[
        "req", "-x509", "-newkey", "rsa:2048", "-keyout", "ca_key.pem", "-out", "ca_cert.pem",
        "-days", "2", "-nodes", "-batch", "-subj", "/CN=Yanban Test CA",
        "-addext", "basicConstraints=critical,CA:TRUE",
        "-addext", "keyUsage=critical,keyCertSign,cRLSign",
    ]) {
        return None;
    }
    // 服务器私钥 + CSR
    if !run(&[
        "req", "-newkey", "rsa:2048", "-keyout", "key.pem", "-out", "server.csr", "-nodes", "-batch",
        "-subj", "/CN=localhost",
    ]) {
        return None;
    }
    // 服务器证书扩展
    if std::fs::write(
        dir.join("ext.cnf"),
        "subjectAltName=DNS:localhost,IP:127.0.0.1\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\nkeyUsage=critical,digitalSignature,keyEncipherment\n",
    )
    .is_err()
    {
        return None;
    }
    // 由 CA 签发服务器证书
    if !run(&[
        "x509", "-req", "-in", "server.csr", "-CA", "ca_cert.pem", "-CAkey", "ca_key.pem",
        "-CAcreateserial", "-out", "cert.pem", "-days", "2", "-extfile", "ext.cnf",
    ]) {
        return None;
    }
    if !run(&["x509", "-in", "ca_cert.pem", "-outform", "DER", "-out", "ca.der"]) {
        return None;
    }
    if !run(&["x509", "-in", "cert.pem", "-outform", "DER", "-out", "leaf.der"]) {
        return None;
    }
    if !run(&["pkcs8", "-topk8", "-nocrypt", "-in", "key.pem", "-outform", "DER", "-out", "key.der"]) {
        return None;
    }
    let ca = std::fs::read(dir.join("ca.der")).ok()?;
    let leaf = std::fs::read(dir.join("leaf.der")).ok()?;
    let key = std::fs::read(dir.join("key.der")).ok()?;
    Some((ca, leaf, key))
}

#[tokio::test]
async fn wss_local_selfsigned_tls_upgrade_and_frame_echo() {
    let dir = std::env::temp_dir().join(format!("yanban-wss-{}", crate::crypto::random_hex(8).unwrap()));
    std::fs::create_dir_all(&dir).unwrap();
    let Some((ca_der, leaf_der, key_der)) = gen_test_cert(&dir) else {
        eprintln!("跳过：本机无 openssl，无法生成测试证书");
        return;
    };
    let acceptor = wss::server_acceptor(leaf_der, key_der).unwrap();
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = listener.local_addr().unwrap().port();

    // 本地 WSS echo 服务器：TLS accept → HTTP Upgrade → 读一帧 → 原样回写。
    let server = tokio::spawn(async move {
        let (tcp, _) = listener.accept().await.unwrap();
        let tls = acceptor.accept(tcp).await.unwrap();
        let mut ws = wss::ServerWss::accept(tls).await.unwrap();
        let mut buf = [0u8; 128];
        let n = ws.read(&mut buf).await.unwrap();
        ws.write_all(&buf[..n]).await.unwrap();
        ws.flush().await.unwrap();
    });

    // 客户端走完整 wss://（TLS 握手 + WebSocket 握手 + 帧），信任自建 CA。
    let url = format!("wss://127.0.0.1:{port}/echo");
    let mut client = wss::ClientWss::connect_pinned(&url, ca_der).await.unwrap();
    let payload = b"hello-wss-frames";
    client.write_all(payload).await.unwrap();
    client.flush().await.unwrap();
    let mut got = [0u8; 128];
    let n = client.read(&mut got).await.unwrap();
    assert_eq!(&got[..n], payload, "WSS 帧往返内容应一致");

    server.await.unwrap();
    let _ = std::fs::remove_dir_all(&dir);
}

#[test]
fn device_status_and_command_loopback() {
    use crate::ecosystem::Selection;
    use crate::session_store::{DesktopSession, SubmitRequest};

    let dir = std::env::temp_dir().join(format!("yanban-dev-{}", crate::crypto::random_hex(8).unwrap()));
    let session = DesktopSession::open(dir.clone()).unwrap();
    let snap = session
        .submit(SubmitRequest {
            text: "手机端模拟发起的任务".into(),
            attachments: vec![],
            selection: Selection::default(),
            library_item_ids: vec![],
            channel_id: "xingchi".into(),
            model: "gpt-6.3-astra".into(),
            extra_context: String::new(),
            start_new: true,
            background: false,
            schedule_id: None,
            task_id: None,
        })
        .unwrap();
    let id = snap.current_task_id.unwrap();

    // 电脑端组装真实状态（窗口可读）。
    let status = control::device_status(&session, "1.0.2").unwrap();
    assert_eq!(status["type"], "device_status");
    assert_eq!(status["readable"], true);
    assert_eq!(status["version"], "1.0.2");
    assert!(status["task_count"].as_u64().unwrap() >= 1);
    assert!(status["tasks"].as_array().unwrap().iter().any(|t| t["id"].as_u64() == Some(id)));

    // 手机端下发 pause 指令 → 电脑端处理 → 回执状态。
    let ack = control::control(&session, json!({"type":"command","action":"pause","task_id":id})).unwrap();
    assert_eq!(ack["type"], "command_ack");
    assert_eq!(ack["action"], "pause");
    assert_eq!(ack["task_id"].as_u64(), Some(id));
    let paused_state = ack["state"].as_str().unwrap().to_string();
    assert_eq!(paused_state, "paused");

    // 再次读取状态：应反映暂停（真实回传）。
    let after = control::device_status(&session, "1.0.2").unwrap();
    let task = after["tasks"].as_array().unwrap().iter().find(|t| t["id"].as_u64() == Some(id)).unwrap().clone();
    assert_eq!(task["state"], "paused");

    // 非法指令被拒绝。
    assert!(control::control(&session, json!({"type":"command","action":"reboot","task_id":id})).is_err());
    assert!(control::control(&session, json!({"type":"command"})).is_err());
    let _ = std::fs::remove_dir_all(&dir);
}


#[test]
fn remote_mcp_invite_binding_persistence_and_token_redaction() {
    // 默认中继 https://<域名>/yanbanAuth → HTTP 云函数入口 https://<域名>/yanbanMcp/mcp/<token>。
    assert_eq!(
        remote_mcp_url("https://relay.example.com/yanbanAuth", "tok"),
        ("https://relay.example.com/yanbanMcp/mcp/tok".to_string(), true)
    );
    assert_eq!(
        remote_mcp_url("https://relay.example.com/yanbanAuth/", "tok"),
        ("https://relay.example.com/yanbanMcp/mcp/tok".to_string(), true)
    );
    // 自定义非 /yanbanAuth 形态回退 <中继>/mcp/<token>。
    assert_eq!(
        remote_mcp_url("https://relay.example.com/custom", "tok"),
        ("https://relay.example.com/custom/mcp/tok".to_string(), false)
    );
    let v = Memory::default();
    let h = host(v.clone());
    let offer = h.invite(None).unwrap();
    let url = offer["remote_url"].as_str().expect("云端中继应返回远程 MCP URL").to_string();
    let relay_base = if std::env::var("YANBAN_RELAY").is_ok() {
        offer["connect_address"].as_str().unwrap().trim_end_matches('/').to_string()
    } else {
        DEFAULT_RELAY.trim_end_matches('/').to_string()
    };
    let expected_prefix = if let Some(origin) = relay_base.strip_suffix("/yanbanAuth") {
        format!("{origin}/yanbanMcp/mcp/")
    } else {
        format!("{relay_base}/mcp/")
    };
    assert!(url.starts_with(&expected_prefix), "{url}");
    assert!(!url.contains('?') && !url.contains("mcp=1"), "远程 URL 应为路径式：{url}");
    if expected_prefix.contains("/yanbanMcp/") {
        assert!(!url.contains("/yanbanAuth/mcp/"), "默认中继应指向 yanbanMcp HTTP 入口：{url}");
        assert!(offer["instruction"].as_str().unwrap().contains("yanbanMcp/mcp/"), "接入指令应带新形态 URL");
    }
    let token = url.strip_prefix(&expected_prefix).unwrap().to_string();
    assert!(!token.contains('/'), "{url}");
    assert!(token.len() >= 43, "token 应至少 32 字节随机：{}", token.len());
    let instruction = offer["instruction"].as_str().unwrap();
    let remote_instruction = offer["remote_instruction"].as_str().unwrap();
    assert!(instruction.contains(&url) && remote_instruction.contains(&url));
    assert!(instruction.contains("远程 MCP URL") && instruction.contains("No authentication"));
    assert!(!instruction.contains("本地连接地址") && !instruction.contains("mcpServers") && !instruction.contains("stdio"));
    assert!(instruction.contains("2 分钟内有效"));
    assert!(instruction.contains("不要外传"));
    assert!(!instruction.contains(offer["code"].as_str().unwrap()));
    let link = h.state.lock().unwrap().invite.clone().unwrap().link;
    let remote = link.remote.clone().expect("应保存远程路由信息");
    assert_eq!(remote.route_hash, crate::crypto::sha256_hex(token.as_bytes()));
    assert_eq!(remote.box_hex.len(), 32);
    assert_ne!(remote.box_hex, cloud::box_id(&tag(&link.key)), "远程信箱须与 Noise 信箱区分");
    let status_text = h.status().to_string();
    assert!(!status_text.contains(&token), "status 不得泄露 token");
    assert!(!status_text.contains(&url));
    assert_eq!(h.status()["pending"]["remote"], true);
    h.confirm(&link, &json!({"assistant":"Dot","confirm":true})).unwrap();
    let saved = v.read().unwrap().unwrap();
    let saved_text = String::from_utf8_lossy(&saved);
    assert!(!saved_text.contains(&token), "持久化绑定不得存 token 明文");
    assert!(saved_text.contains(&remote.route_hash));
    assert!(saved_text.contains(&remote.box_hex));
    let h2 = host(v);
    let status = h2.status();
    assert_eq!(status["bound"]["remote"], true);
    assert_eq!(status["bound"]["route_ready"], false);
    assert_eq!(status["bindings"][0]["remote"], true);
    assert!(!status.to_string().contains(&token));
    // 本机地址回落云端，仍生成远程 URL。
    let local = h2.invite(Some("127.0.0.1:3472")).unwrap();
    assert!(local["remote_url"].as_str().is_some());
    assert!(!local["instruction"].as_str().unwrap().contains("本地连接地址"));
}

#[test]
fn remote_mcp_custom_relay_falls_back_with_hint() {
    let h = host(Memory::default());
    let offer = h.invite(Some("https://relay.example.com/custom-base")).unwrap();
    let url = offer["remote_url"].as_str().unwrap();
    assert!(url.starts_with("https://relay.example.com/custom-base/mcp/"), "{url}");
    assert!(!url.contains("yanbanMcp"), "非 /yanbanAuth 中继不应擅自改写为 yanbanMcp：{url}");
    let instruction = offer["instruction"].as_str().unwrap();
    assert!(instruction.contains("提示：") && instruction.contains("回退"), "应给出回退提示：{instruction}");
    assert!(instruction.contains("yanbanMcp HTTP 云函数"));
    let auth_like = h.invite(Some("https://relay.example.com/yanbanAuth")).unwrap();
    let auth_url = auth_like["remote_url"].as_str().unwrap();
    assert!(auth_url.starts_with("https://relay.example.com/yanbanMcp/mcp/"), "{auth_url}");
    assert!(!auth_like["instruction"].as_str().unwrap().contains("提示："));
}

#[test]
fn invite_for_binds_instruction_to_selected_assistant() {
    let h = host(Memory::default());
    for name in ["Muse", "Dot", "小豆", "我的 MCP 助理"] {
        let offer = h.invite_for(None, Some(name)).unwrap();
        let instruction = offer["instruction"].as_str().unwrap();
        assert!(instruction.contains(&format!("助理名称：{name}")), "{instruction}");
        assert!(instruction.contains(offer["remote_url"].as_str().unwrap()));
        assert!(!instruction.contains("mcpServers"), "不得再给本地配置片段：{instruction}");
        assert!(!offer["code"].as_str().unwrap().is_empty());
    }
    let unknown = h.invite_for(None, None).unwrap();
    assert!(unknown["instruction"].as_str().unwrap().contains("远程 MCP URL"));
}

#[tokio::test]
async fn remote_frame_pair_approval_idempotent_retry_and_revoke() {
    let v = Memory::default();
    let h = host(v.clone());
    let offer = h.invite(None).unwrap();
    let code = offer["code"].as_str().unwrap().to_string();
    let link = h.state.lock().unwrap().invite.clone().unwrap().link;
    let box_hex = link.remote.as_ref().unwrap().box_hex.clone();
    let before = h.handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"status","arguments":{}})).await;
    assert!(before.is_err(), "未 pair 前非 pair 调用应被拒绝");
    let wrong_code = "00000000";
    let wrong = h
        .handle_remote_request(
            DEFAULT_RELAY,
            &box_hex,
            &json!({"name":"pair","arguments":{"code":wrong_code,"assistant":"Dot","confirm":true}}),
        )
        .await;
    assert!(wrong.is_err(), "远程 pair 也必须校验 8 位配对码");
    assert_eq!(h.state.lock().unwrap().failed_attempts, 1, "远程错码同样计入错码锁定");
    assert!(h.status()["approval"].is_null());
    // pair 立即回待确认，不挂起等审批；点允许后后台确认绑定。
    let pending = h
        .handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"pair","arguments":{"code":code,"assistant":"Dot","confirm":true}}))
        .await
        .unwrap();
    assert_eq!(pending["pending"], true);
    assert_eq!(h.status()["approval"]["assistant"], "Dot");
    // 重复 pair 在审批待决时仍回待确认，不报错。
    let again = h
        .handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"pair","arguments":{"code":code,"assistant":"Dot","confirm":true}}))
        .await
        .unwrap();
    assert_eq!(again["pending"], true);
    h.approve(true).unwrap();
    let mut reply = Value::Null;
    for _ in 0..100 {
        reply = h
            .handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"pair","arguments":{"code":code,"assistant":"Dot","confirm":true}}))
            .await
            .unwrap();
        if reply["key"].is_array() {
            break;
        }
        sleep(Duration::from_millis(20)).await;
    }
    assert_eq!(reply["assistant"], "Dot");
    assert!(reply["key"].is_array());
    let status = h.status();
    assert_eq!(status["bound"]["assistant"], "Dot");
    assert_eq!(status["bound"]["remote"], true);
    let retry = h
        .handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"pair","arguments":{"code":code,"assistant":"Dot","confirm":true}}))
        .await
        .unwrap();
    assert_eq!(retry["assistant"], "Dot");
    assert_eq!(retry["key"], reply["key"], "重试 pair 应幂等返回同一绑定");
    let called = h
        .handle_remote_request(DEFAULT_RELAY, &box_hex, &json!({"name":"status","arguments":{"x":1}}))
        .await
        .unwrap();
    assert_eq!(called, json!({"x":1}), "绑定后远程调用复用本地 handler");
    let saved = v.read().unwrap().unwrap();
    assert!(String::from_utf8_lossy(&saved).contains(&box_hex));
    assert!(h.revoke_assistant("Dot").unwrap());
    assert!(h.status()["bound"].is_null());
    let saved = v.read().unwrap().unwrap();
    assert!(!String::from_utf8_lossy(&saved).contains(&box_hex), "撤销后持久化不再保留该远程路由");
}

async fn mock_cloud_server(expected: usize) -> (String, Arc<Mutex<Vec<Value>>>, tokio::task::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = format!("http://{}", listener.local_addr().unwrap());
    let seen = Arc::new(Mutex::new(Vec::new()));
    let seen2 = seen.clone();
    let task = tokio::spawn(async move {
        for _ in 0..expected {
            let (mut socket, _) = listener.accept().await.unwrap();
            let mut buf = Vec::new();
            let mut tmp = [0u8; 4096];
            let mut header_end = None;
            let mut content_len = 0usize;
            loop {
                let n = socket.read(&mut tmp).await.unwrap();
                if n == 0 {
                    break;
                }
                buf.extend_from_slice(&tmp[..n]);
                if header_end.is_none() {
                    if let Some(pos) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                        header_end = Some(pos + 4);
                        let headers = String::from_utf8_lossy(&buf[..pos]).to_lowercase();
                        for line in headers.lines() {
                            if let Some(rest) = line.strip_prefix("content-length:") {
                                content_len = rest.trim().parse().unwrap_or(0);
                            }
                        }
                    }
                }
                if let Some(end) = header_end {
                    if buf.len() >= end + content_len {
                        break;
                    }
                }
            }
            if let Some(end) = header_end {
                let body_end = (end + content_len).min(buf.len());
                if let Ok(value) = serde_json::from_slice::<Value>(&buf[end..body_end]) {
                    seen2.lock().unwrap().push(value);
                }
            }
            let body = r#"{"ok":true,"data":{}}"#;
            let response = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{}",
                body.len(),
                body
            );
            let _ = socket.write_all(response.as_bytes()).await;
        }
    });
    (addr, seen, task)
}

#[tokio::test]
async fn remote_route_cloud_actions_register_bind_revoke() {
    let (addr, seen, task) = mock_cloud_server(4).await;
    let hash = "a".repeat(64);
    let box_hex = "b".repeat(32);
    cloud::route_register(&addr, &hash, &box_hex, 12345, false, "").await.unwrap();
    cloud::route_register(&addr, &hash, &box_hex, 0, true, "Dot").await.unwrap();
    cloud::route_bind(&addr, &hash, &box_hex, "Dot").await.unwrap();
    cloud::route_revoke(&addr, &hash, &box_hex).await.unwrap();
    task.await.unwrap();
    let seen = seen.lock().unwrap().clone();
    assert_eq!(seen.len(), 4);
    assert_eq!(seen[0]["action"], "mcp_route_register");
    assert_eq!(seen[0]["route_hash"], hash);
    assert_eq!(seen[0]["box"], box_hex);
    assert_eq!(seen[0]["expires"], 12345);
    assert_eq!(seen[0]["bound"], false);
    assert_eq!(seen[1]["action"], "mcp_route_register");
    assert_eq!(seen[1]["bound"], true);
    assert_eq!(seen[1]["assistant"], "Dot");
    assert_eq!(seen[2]["action"], "mcp_route_bind");
    assert_eq!(seen[2]["assistant"], "Dot");
    assert_eq!(seen[3]["action"], "mcp_route_revoke");
    assert_eq!(seen[3]["box"], box_hex);
}

#[test]
fn mcp_tools_match_remote_contract() {
    let tools = mcp::tools();
    let names: Vec<&str> = tools.iter().map(|t| t["name"].as_str().unwrap()).collect();
    assert_eq!(names, vec![
        "pair", "status", "list_windows", "new_window", "send_instruction",
        "read_result", "wait_complete", "list_actions", "action"
    ]);
    for tool in &tools {
        assert_eq!(tool["inputSchema"]["type"], "object");
        assert_eq!(tool["inputSchema"]["additionalProperties"], false);
    }
    let pair = &tools[0];
    assert!(pair["description"].as_str().unwrap().contains("8 位配对码"));
    assert!(pair["description"].as_str().unwrap().contains("远程 MCP URL"));
    assert!(pair["inputSchema"]["properties"].get("relay").is_none());
    assert!(pair["inputSchema"]["properties"].get("port").is_none());
    assert_eq!(pair["inputSchema"]["required"], json!(["code", "assistant", "confirm"]));
}
