//! 微信云同步核心层集成测试（离线可跑，无需真实微信登录/云）。
//!
//! 覆盖：账号隔离命名空间、加密信封（含跨账号拒绝/篡改拒绝/明文不泄漏）、本地
//! 同步状态的原子写与重启保留、同账号 revision 合并与冲突策略、跨账号合并拒绝、
//! 本地 Mock 云的 push/pull 与重试、以及两设备经 Mock 云的 up/down 往返。

use yanban_core::wechat_sync::{
    push_with_retry, sync_down, sync_up, AccountId, CloudClient, ConflictPolicy, LocalMockCloud,
    SyncEnvelope, SyncRecord, SyncStore, MAX_RECORDS,
};

fn temp_root(tag: &str) -> std::path::PathBuf {
    let unique = yanban_core::crypto::random_hex(8).unwrap();
    std::env::temp_dir().join(format!("yanban-wx-{tag}-{unique}"))
}

fn account(raw: &str) -> AccountId {
    AccountId::new(raw).unwrap()
}

#[test]
fn account_hash_is_stable_isolated_and_hides_raw() {
    let a = account("openid-AAA");
    let a2 = account("openid-AAA");
    let b = account("openid-BBB");

    // 同账号 hash 稳定，不同账号 hash 不同。
    assert_eq!(a.hash(), a2.hash());
    assert_ne!(a.hash(), b.hash());
    // 命名空间目录不同。
    assert_ne!(a.namespace().dir("/tmp").file_name(), b.namespace().dir("/tmp").file_name());
    // Debug 不泄漏 openid 原文。
    assert!(!format!("{a:?}").contains("openid-AAA"));
    assert!(format!("{a:?}").contains(&a.hash()));
    // 非法输入被拒。
    assert!(AccountId::new("").is_err());
    assert!(AccountId::new("   ").is_err());
    assert!(AccountId::new("bad\ncontrol").is_err());
}

#[test]
fn envelope_roundtrip_and_cross_account_denied() {
    let a = account("openid-A");
    let b = account("openid-B");
    let env = SyncEnvelope::seal(&a, b"top-secret").unwrap();

    // 本账号可解封。
    assert_eq!(env.open(&a).unwrap(), b"top-secret");
    // 跨账号解封被拒绝。
    assert!(env.open(&b).is_err());
    // 版本被拒（降级/未知版本）。
    let mut tampered = env.clone();
    tampered.version = 99;
    assert!(tampered.open(&a).is_err());
}

#[test]
fn envelope_does_not_leak_plaintext_or_key() {
    let a = account("openid-leak");
    let plaintext = b"PASSWORD=super-secret-value";
    let env = SyncEnvelope::seal(&a, plaintext).unwrap();

    let serialized = serde_json::to_string(&env).unwrap();
    assert!(!serialized.contains("super-secret-value"));
    // 密文 base64 里不应包含明文片段。
    assert!(!env.ciphertext.contains("super-secret"));
    // nonce 每次随机，不复用。
    let env2 = SyncEnvelope::seal(&a, plaintext).unwrap();
    assert_ne!(env.nonce, env2.nonce);
    assert_ne!(env.ciphertext, env2.ciphertext);
    // 篡改密文 → 解密失败。
    let mut bad = env.clone();
    let mut bytes = bad.ciphertext.into_bytes();
    let last = bytes.len() - 1;
    bytes[last] = if bytes[last] == b'A' { b'B' } else { b'A' };
    bad.ciphertext = String::from_utf8(bytes).unwrap();
    assert!(bad.open(&a).is_err());
    // 篡改 account_hash → 拒绝。
    let mut wrong = env.clone();
    wrong.account_hash = account("openid-other").hash();
    assert!(wrong.open(&a).is_err());
}

#[test]
fn store_persists_atomically_and_survives_restart() {
    let root = temp_root("restart");
    let a = account("openid-persist");
    {
        let mut store = SyncStore::open(&root, a.clone()).unwrap();
        store.put("preferences", b"theme=dark").unwrap();
        store.put("models", b"default=gpt").unwrap();
        store.flush().unwrap();
        // 落盘后不应残留临时文件（原子写）。
        let dir = a.namespace().dir(&root);
        let leftover = std::fs::read_dir(&dir)
            .unwrap()
            .filter_map(|e| e.ok())
            .any(|e| e.file_name().to_string_lossy().contains(".tmp"));
        assert!(!leftover, "原子写不应残留 .tmp 文件");
    }
    // “重启”：重新打开同一路径，数据与 revision 保留。
    let store = SyncStore::open(&root, a.clone()).unwrap();
    assert_eq!(store.len(), 2);
    assert_eq!(store.revision(), 2);
    assert_eq!(store.reveal("preferences").unwrap(), b"theme=dark");
    assert_eq!(store.reveal("models").unwrap(), b"default=gpt");
}

#[test]
fn store_isolates_namespaces_by_account() {
    let root = temp_root("isolate");
    let a = account("openid-owner");
    let b = account("openid-intruder");
    {
        let mut sa = SyncStore::open(&root, a.clone()).unwrap();
        sa.put("k", b"owner-data").unwrap();
        sa.flush().unwrap();
    }
    // 另一个账号在相同根目录下打开，应看不到对方数据。
    let sb = SyncStore::open(&root, b).unwrap();
    assert!(sb.is_empty());
    assert!(sb.get("k").is_none());
}

#[test]
fn merge_rejects_cross_account_records() {
    let root = temp_root("xaccount");
    let a = account("openid-merge-a");
    let b = account("openid-merge-b");
    let mut store = SyncStore::open(&root, a.clone()).unwrap();
    store.put("local", b"mine").unwrap();

    // 用 B 账号封装一条记录，混进 A 的 merge → 整体拒绝，且不部分写入。
    let foreign = SyncRecord {
        key: "evil".to_string(),
        revision: 5,
        envelope: SyncEnvelope::seal(&b, b"foreign").unwrap(),
    };
    let err = store.merge(vec![foreign], ConflictPolicy::KeepNewer).unwrap_err();
    assert!(err.contains("跨账号"), "应报跨账号拒绝：{err}");
    assert!(store.get("evil").is_none(), "跨账号记录不得写入");
    assert_eq!(store.len(), 1);
}

#[test]
fn merge_revision_supersede_and_identical() {
    let root = temp_root("rev");
    let a = account("openid-rev");
    let mut store = SyncStore::open(&root, a.clone()).unwrap();
    store.put("k", b"v1").unwrap();
    assert_eq!(store.get("k").unwrap().revision, 1);

    // 更高 revision：替换。
    let newer = SyncRecord {
        key: "k".to_string(),
        revision: 2,
        envelope: SyncEnvelope::seal(&a, b"v2").unwrap(),
    };
    let out = store.merge(vec![newer], ConflictPolicy::KeepNewer).unwrap();
    assert_eq!(out.replaced, 1);
    assert_eq!(store.get("k").unwrap().revision, 2);
    assert_eq!(store.reveal("k").unwrap(), b"v2");

    // 相同 revision + 相同内容：计为 identical。
    let same = store.get("k").unwrap().clone();
    let out = store.merge(vec![same], ConflictPolicy::KeepNewer).unwrap();
    assert_eq!(out.identical, 1);

    // 更低 revision：被 superseded，不覆盖。
    let older = SyncRecord {
        key: "k".to_string(),
        revision: 1,
        envelope: SyncEnvelope::seal(&a, b"stale").unwrap(),
    };
    let out = store.merge(vec![older], ConflictPolicy::KeepNewer).unwrap();
    assert_eq!(out.superseded, 1);
    assert_eq!(store.reveal("k").unwrap(), b"v2");
}

#[test]
fn merge_conflict_keep_newer_and_keep_both() {
    let a = account("openid-conflict");

    // KeepNewer：同 revision 冲突，保留本机既有（不再新增别名）。
    let root1 = temp_root("kn");
    let mut store = SyncStore::open(&root1, a.clone()).unwrap();
    store.put("k", b"local").unwrap();
    let clash = SyncRecord {
        key: "k".to_string(),
        revision: 1,
        envelope: SyncEnvelope::seal(&a, b"remote").unwrap(),
    };
    let out = store.merge(vec![clash], ConflictPolicy::KeepNewer).unwrap();
    assert_eq!(out.conflicts, vec!["k".to_string()]);
    assert!(out.kept_both.is_empty());
    assert!(store.snapshot().iter().all(|r| !r.key.contains("#conflict")));

    // KeepBoth：同 revision 冲突，两份都留（另存别名）。
    let root2 = temp_root("kb");
    let mut store = SyncStore::open(&root2, a.clone()).unwrap();
    store.put("k", b"local").unwrap();
    let clash = SyncRecord {
        key: "k".to_string(),
        revision: 1,
        envelope: SyncEnvelope::seal(&a, b"remote").unwrap(),
    };
    let out = store.merge(vec![clash], ConflictPolicy::KeepBoth).unwrap();
    assert_eq!(out.conflicts, vec!["k".to_string()]);
    assert_eq!(out.kept_both.len(), 1);
    assert!(store.snapshot().iter().any(|r| r.key.contains("#conflict-")));
}

#[test]
fn record_limit_enforced() {
    let root = temp_root("limit");
    let a = account("openid-limit");
    let mut store = SyncStore::with_limits(&root, a, 1, 4 * 1024 * 1024).unwrap();
    store.put("one", b"x").unwrap();
    assert!(store.put("two", b"y").is_err(), "超过记录上限应拒绝");
    assert_eq!(store.len(), 1);
    // 上限本身是合法值。
    assert!(MAX_RECORDS >= 1);
}

#[tokio::test]
async fn mock_cloud_push_pull_and_retry() {
    let root = temp_root("cloud");
    let a = account("openid-cloud");
    let mut store = SyncStore::open(&root, a.clone()).unwrap();
    store.put("item1", b"alpha").unwrap();
    store.put("item2", b"beta").unwrap();

    let cloud = LocalMockCloud::new();
    // 前两次推送失败，第三次成功 → 验证重试。
    cloud.fail_next(2);
    push_with_retry(&cloud, store.snapshot(), 3).await.unwrap();
    assert_eq!(cloud.record_count(), 2);
    assert_eq!(cloud.push_count(), 3, "应重试到成功");

    // 全失败时返回错误。
    let cloud2 = LocalMockCloud::new();
    cloud2.fail_next(5);
    assert!(push_with_retry(&cloud2, store.snapshot(), 2).await.is_err());

    // pull 增量：since=0 全取。
    let pulled = cloud.pull(None).await.unwrap();
    assert_eq!(pulled.len(), 2);
    // since 高于所有 revision → 空。
    let none = cloud.pull(Some(10)).await.unwrap();
    assert!(none.is_empty());
}

#[tokio::test]
async fn two_devices_sync_up_then_down_via_mock_cloud() {
    let cloud = LocalMockCloud::new();

    // 设备 1 写入并上传。
    let root1 = temp_root("dev1");
    let a = account("openid-device");
    let mut dev1 = SyncStore::open(&root1, a.clone()).unwrap();
    dev1.put("preferences", b"theme=light").unwrap();
    dev1.put("layout", b"sidebar=left").unwrap();
    dev1.flush().unwrap();
    sync_up(&dev1, &cloud, 2).await.unwrap();

    // 设备 2（同账号、另一台机器、空目录）从云下拉并合并。
    let root2 = temp_root("dev2");
    let mut dev2 = SyncStore::open(&root2, a.clone()).unwrap();
    assert!(dev2.is_empty());
    let outcome = sync_down(&mut dev2, &cloud, ConflictPolicy::KeepNewer).await.unwrap();
    assert_eq!(outcome.inserted, 2);
    assert_eq!(dev2.reveal("preferences").unwrap(), b"theme=light");
    assert_eq!(dev2.reveal("layout").unwrap(), b"sidebar=left");

    // 另一账号的设备无法拉取到（跨账号在 merge 层被拒；此处 Mock 云本身按 key 共享，
    // 仅验证同账号一致；跨账号拒绝已在 merge_rejects_cross_account_records 覆盖）。
    let other = SyncStore::open(temp_root("dev3"), account("openid-other")).unwrap();
    assert!(other.is_empty());
}
