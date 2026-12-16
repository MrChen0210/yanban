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
        Arc::new(|_, v| Box::pin(async move { Ok(v) })),
    )
    .unwrap()
}
fn ticket(h: &Host) -> Link {
    let offer = h.invite(Some("127.0.0.1:3473")).unwrap();
    assert!(offer["qr"]
        .as_str()
        .unwrap()
        .starts_with("data:image/svg+xml;base64,"));
    assert!(!h
        .status()
        .to_string()
        .contains(offer["code"].as_str().unwrap()));
    h.state.lock().unwrap().invite.clone().unwrap().link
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
        .binding
        .as_ref()
        .unwrap()
        .link
        .clone();
    let h = host(v.clone());
    assert!(h.authorized(&old));
    let next = ticket(&h);
    assert!(h.authorized(&old));
    h.confirm(&next, &json!({"assistant":"B","confirm":true}))
        .unwrap();
    assert!(!h.authorized(&old));
    h.clear(true).unwrap();
    assert!(host(v).status()["bound"].is_null());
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
    assert!(relay::join(&addr, id, false).await.is_err());
    let mut a = relay::join(&addr, id, true).await.unwrap();
    let b = relay::join(&addr, id, false).await.unwrap();
    relay::matched(&mut a).await.unwrap();
    drop(b);
    drop(a);
    assert!(relay::join(&addr, id, false).await.is_err());
    server.abort();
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

