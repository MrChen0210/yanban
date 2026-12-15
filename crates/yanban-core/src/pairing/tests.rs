use super::*;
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
