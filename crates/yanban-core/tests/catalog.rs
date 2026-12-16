//! 第 4 项目录/下载层的本地回环集成测试。
//!
//! 真实启动一个 std::net::TcpListener HTTP 服务（支持 Range 与「前 N 次断开」的
//! 抖动路由），验证：manifest 获取与校验、下载成功、坏 SHA256 拒绝、断网重试、
//! 缓存命中不重复下载、Range 断点续传、无许可/个人条目被 public 目录拒收，
//! 以及仓库内真实样例 `release/catalog-v1.json` 可解析且公开过滤正确。

use std::collections::BTreeMap;
use std::io::{BufRead, BufReader, Write};
use std::net::{TcpListener, TcpStream};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;

use yanban_core::catalog::{
    expert_from_bytes, sha256_hex, CatalogEntry, CatalogManifest, CatalogStore, CATALOG_SCHEMA,
};

/// 一条路由：`flaky` 表示前 N 次连接直接断开（用于断网重试），其余正常返回 body。
struct Route {
    body: Vec<u8>,
    flaky: usize,
}

type Hits = Arc<Mutex<BTreeMap<String, usize>>>;

/// 绑定一个 listener 并在独立线程上启动接收循环；返回命中计数与停止标志。
fn start(listener: TcpListener, routes: BTreeMap<String, Route>) -> (Hits, Arc<AtomicBool>) {
    let hits: Hits = Arc::new(Mutex::new(BTreeMap::new()));
    let stop = Arc::new(AtomicBool::new(false));
    let routes = Arc::new(routes);
    let hits_thread = hits.clone();
    let stop_thread = stop.clone();
    thread::spawn(move || {
        for stream in listener.incoming() {
            if stop_thread.load(Ordering::Relaxed) {
                break;
            }
            let stream = match stream {
                Ok(s) => s,
                Err(_) => break,
            };
            let routes = routes.clone();
            let hits = hits_thread.clone();
            thread::spawn(move || handle(stream, &routes, &hits));
        }
    });
    (hits, stop)
}

fn handle(stream: TcpStream, routes: &BTreeMap<String, Route>, hits: &Hits) {
    let mut reader = BufReader::new(match stream.try_clone() {
        Ok(s) => s,
        Err(_) => return,
    });
    let mut request_line = String::new();
    if reader.read_line(&mut request_line).is_err() {
        return;
    }
    let mut range_start: Option<u64> = None;
    let mut header = String::new();
    loop {
        header.clear();
        if reader.read_line(&mut header).is_err() {
            return;
        }
        if header == "\r\n" || header == "\n" || header.is_empty() {
            break;
        }
        if let Some(rest) = header.to_ascii_lowercase().strip_prefix("range:") {
            // Range: bytes=START-
            if let Some(seg) = rest.split('=').nth(1) {
                let start = seg.trim().split('-').next().unwrap_or("0");
                range_start = start.parse().ok();
            }
        }
    }
    let path = request_line
        .split_whitespace()
        .nth(1)
        .unwrap_or("/")
        .split('?')
        .next()
        .unwrap_or("/")
        .to_string();
    let hit = {
        let mut map = hits.lock().unwrap();
        let e = map.entry(path.clone()).or_insert(0);
        *e += 1;
        *e
    };
    let route = match routes.get(&path) {
        Some(r) => r,
        None => {
            let _ = write_status(&stream, 404, "Not Found", &[], b"");
            return;
        }
    };
    if hit <= route.flaky {
        // 模拟网络中途断开：直接关闭连接，不返回任何字节。
        return;
    }
    let total = route.body.len();
    match range_start {
        Some(start) if (start as usize) < total => {
            let start = start as usize;
            let slice = &route.body[start..];
            let end = total - 1;
            let content_range = format!("bytes {start}-{end}/{total}");
            let _ = write_status(
                &stream,
                206,
                "Partial Content",
                &[("Content-Range", &content_range)],
                slice,
            );
        }
        _ => {
            let _ = write_status(&stream, 200, "OK", &[], &route.body);
        }
    }
}

fn write_status(
    mut stream: &TcpStream,
    code: u16,
    reason: &str,
    extra: &[(&str, &str)],
    body: &[u8],
) -> std::io::Result<()> {
    let mut head = format!(
        "HTTP/1.1 {code} {reason}\r\nContent-Length: {}\r\nContent-Type: application/octet-stream\r\nConnection: close\r\n",
        body.len()
    );
    for (k, v) in extra {
        head.push_str(&format!("{k}: {v}\r\n"));
    }
    head.push_str("\r\n");
    stream.write_all(head.as_bytes())?;
    stream.write_all(body)?;
    stream.flush()
}

fn entry(
    id: &str,
    license: &str,
    visibility: &str,
    url: &str,
    body: &[u8],
) -> CatalogEntry {
    CatalogEntry {
        id: id.into(),
        kind: "expert".into(),
        name: format!("专家 {id}"),
        description: "测试条目".into(),
        category: "engineering".into(),
        version: "1.0.0".into(),
        license: license.into(),
        download_url: url.into(),
        sha256: sha256_hex(body),
        size: body.len() as u64,
        entry: format!("{id}.md"),
        visibility: visibility.into(),
        connector: None,
    }
}

fn manifest_bytes(entries: &[CatalogEntry]) -> Vec<u8> {
    let manifest = CatalogManifest {
        schema_version: CATALOG_SCHEMA,
        generated_at: "2026-12-16T00:00:00Z".into(),
        catalog_version: "test".into(),
        entries: entries.to_vec(),
    };
    serde_json::to_vec(&manifest).unwrap()
}

fn good_expert_md() -> Vec<u8> {
    let body = "---\nid: custom-cloud-demo\nname: 云端示例\ndescription: 云端下发的示例专家\nversion: 1.0.0\ntags: [\"工程\"]\ndefault_skills: []\ndefault_connectors: []\nexample_questions: []\n---\n你是研伴的云端示例专家，请先确认目标再给出可执行的回答。\n";
    body.as_bytes().to_vec()
}

#[test]
fn manifest_fetch_validate_and_public_filter() {
    let good = b"good-expert-bytes".to_vec();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    let base = format!("http://127.0.0.1:{port}");
    let entries = vec![
        entry("custom-good", "MIT", "public", &format!("{base}/good.bin"), &good),
        entry("custom-gpl", "GPL-3.0", "public", &format!("{base}/gpl.bin"), b"g"),
        entry("custom-personal", "MIT", "personal", &format!("{base}/personal.bin"), b"p"),
    ];
    let manifest = manifest_bytes(&entries);
    let mut routes = BTreeMap::new();
    routes.insert("/catalog.json".to_string(), Route { body: manifest, flaky: 0 });
    routes.insert("/good.bin".to_string(), Route { body: good.clone(), flaky: 0 });
    routes.insert("/gpl.bin".to_string(), Route { body: b"g".to_vec(), flaky: 0 });
    routes.insert("/personal.bin".to_string(), Route { body: b"p".to_vec(), flaky: 0 });
    let (_hits, _stop) = start(listener, routes);

    let dir = temp_dir("manifest");
    let store = CatalogStore::open(dir).unwrap();
    let fetched = store.fetch_manifest(&format!("{base}/catalog.json")).unwrap();
    assert_eq!(fetched.entries.len(), 3);
    let public = fetched.public_entries();
    assert_eq!(public.len(), 1, "只有 MIT+public 进入 public 目录");
    assert_eq!(public[0].id, "custom-good");
    // 离线兜底：落盘后可再次读取。
    let cached = CatalogStore::open(store.root().to_path_buf()).unwrap();
    assert!(cached.cached_manifest().is_some());
}

#[test]
fn download_success_and_cache_hit_does_not_refetch() {
    let good = good_expert_md();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    let base = format!("http://127.0.0.1:{port}");
    let e = entry("custom-good", "MIT", "public", &format!("{base}/good.bin"), &good);
    let mut routes = BTreeMap::new();
    routes.insert("/good.bin".to_string(), Route { body: good.clone(), flaky: 0 });
    let (hits, _stop) = start(listener, routes);
    let hits_ref = hits.clone();

    let dir = temp_dir("download");
    let store = CatalogStore::open(dir).unwrap();
    assert!(!store.is_cached(&e));
    let path = store.download(&e).unwrap();
    let bytes = std::fs::read(&path).unwrap();
    assert_eq!(bytes, good);
    assert_eq!(sha256_hex(&bytes), e.sha256);
    assert!(store.is_cached(&e));
    assert_eq!(hits_ref.lock().unwrap().get("/good.bin").copied(), Some(1));

    // 第二次：缓存命中，不再发起网络请求。
    let path2 = store.download(&e).unwrap();
    assert_eq!(path2, path);
    assert_eq!(
        hits_ref.lock().unwrap().get("/good.bin").copied(),
        Some(1),
        "缓存命中不得重复下载"
    );
}

#[test]
fn bad_sha256_is_rejected() {
    let payload = good_expert_md();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    let base = format!("http://127.0.0.1:{port}");
    let mut e = entry("custom-bad", "MIT", "public", &format!("{base}/bad.bin"), &payload);
    e.sha256 = "0".repeat(64); // 故意错误
    let mut routes = BTreeMap::new();
    routes.insert("/bad.bin".to_string(), Route { body: payload, flaky: 0 });
    let (_hits, _stop) = start(listener, routes);

    let dir = temp_dir("badsha");
    let store = CatalogStore::open(dir).unwrap();
    let err = store.download(&e).unwrap_err();
    assert!(err.contains("SHA256"), "应拒绝坏哈希，实际：{err}");
    assert!(!store.is_cached(&e));
}

#[test]
fn flaky_network_retries_then_succeeds() {
    let payload = b"retry-payload-xyz".to_vec();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    let base = format!("http://127.0.0.1:{port}");
    let e = entry("custom-flaky", "MIT", "public", &format!("{base}/flaky.bin"), &payload);
    let mut routes = BTreeMap::new();
    // 前两次连接直接断开，第三次成功 —— 客户端需自动重试。
    routes.insert("/flaky.bin".to_string(), Route { body: payload.clone(), flaky: 2 });
    let (hits, _stop) = start(listener, routes);

    let dir = temp_dir("flaky");
    let store = CatalogStore::open(dir).unwrap();
    let path = store.download(&e).unwrap();
    assert_eq!(std::fs::read(&path).unwrap(), payload);
    assert_eq!(
        hits.lock().unwrap().get("/flaky.bin").copied(),
        Some(3),
        "应在两次失败后第三次成功"
    );
}

#[test]
fn range_resume_continues_partial_file() {
    let payload = b"0123456789abcdefghij-ends-here".to_vec();
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    let base = format!("http://127.0.0.1:{port}");
    let e = entry("custom-resume", "MIT", "public", &format!("{base}/resume.bin"), &payload);
    let mut routes = BTreeMap::new();
    routes.insert("/resume.bin".to_string(), Route { body: payload.clone(), flaky: 0 });
    let (hits, _stop) = start(listener, routes);

    let dir = temp_dir("resume");
    let store = CatalogStore::open(dir).unwrap();
    // 预置部分文件：前 10 字节，模拟上次下载中断。
    let part = store.root().join("blobs").join(format!("{}.part", e.sha256));
    std::fs::write(&part, &payload[..10]).unwrap();
    let path = store.download(&e).unwrap();
    assert_eq!(std::fs::read(&path).unwrap(), payload);
    assert!(hits.lock().unwrap().get("/resume.bin").copied().unwrap_or(0) >= 1);
    assert!(!part.exists(), "完成后 .part 应被原子 rename 消掉");
}

#[test]
fn unreachable_manifest_reports_retry_error() {
    // 取一个端口后立刻释放，制造连接拒绝。
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let port = listener.local_addr().unwrap().port();
    drop(listener);
    let dir = temp_dir("unreach");
    let store = CatalogStore::open(dir).unwrap();
    let err = store
        .fetch_manifest(&format!("http://127.0.0.1:{port}/catalog.json"))
        .unwrap_err();
    assert!(err.contains("目录不可达"), "实际：{err}");
}

#[test]
fn no_license_expert_excluded_from_public() {
    let e = entry("custom-no-license", "", "public", "https://example.com/a.md", b"x");
    let manifest = CatalogManifest {
        schema_version: CATALOG_SCHEMA,
        generated_at: String::new(),
        catalog_version: String::new(),
        entries: vec![e],
    };
    assert!(manifest.public_entries().is_empty(), "无许可专家不得进入公开目录");
}

#[test]
fn expert_and_connector_injection_helpers() {
    let md = good_expert_md();
    let expert = expert_from_bytes("custom-cloud-demo.md", &md).unwrap();
    assert_eq!(expert.id, "custom-cloud-demo");

    let connector_json = serde_json::json!({
        "id": "custom-cloud-mcp",
        "name": "云端 MCP",
        "transport": "http",
        "url": "https://mcp.example.com/v1"
    });
    let e = CatalogEntry {
        id: "custom-cloud-connector".into(),
        kind: "connector".into(),
        name: "云端 MCP".into(),
        description: "示例连接器".into(),
        category: "开发".into(),
        version: "1.0.0".into(),
        license: "MIT".into(),
        download_url: "https://example.com/c.json".into(),
        sha256: "a".repeat(64),
        size: 10,
        entry: "c.json".into(),
        visibility: "public".into(),
        connector: Some(connector_json),
    };
    let config = yanban_core::catalog::connector_config(&e).unwrap();
    assert_eq!(config.id, "custom-cloud-mcp");
    assert_eq!(config.transport, "http");
}

#[test]
fn shipped_sample_catalog_parses_and_filters() {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1.json");
    let bytes = match std::fs::read(path) {
        Ok(b) => b,
        Err(_) => return, // 样例可能尚未生成；生成后本断言生效。
    };
    let manifest = CatalogManifest::parse(&bytes).expect("样例目录应可解析校验");
    assert!(manifest.entries.len() >= 20, "样例应至少 20 条");
    let public = manifest.public_entries();
    assert_eq!(public.len(), manifest.entries.len(), "样例应全部为可公开 MIT 条目");
    let experts = manifest.entries.iter().filter(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Expert)).count();
    let skills = manifest.entries.iter().filter(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Skill)).count();
    let connectors = manifest.entries.iter().filter(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Connector)).count();
    assert!(experts >= 20, "样例专家应至少 20 条");
    assert!(skills >= 1, "样例应含至少 1 条技能条目");
    assert!(connectors >= 1, "样例应含至少 1 条连接器条目");
    // 载荷真实可注入：取第一条专家，读取其 .md 并用现有 import_markdown 解析。
    let first = manifest.entries.iter().find(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Expert)).expect("应有专家条目");
    let payload_path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1/");
    let payload = std::fs::read(format!("{payload_path}{}", first.entry)).expect("载荷 .md 应存在");
    assert_eq!(payload.len() as u64, first.size, "载荷大小应与条目 size 一致");
    assert_eq!(sha256_hex(&payload), first.sha256, "载荷 sha 应与条目一致");
    let expert = expert_from_bytes(&first.entry, &payload).expect("样例 .md 应可被 import_markdown 解析");
    assert_eq!(expert.id, first.id);
}

#[test]
fn sample_skill_entry_imports_via_skill_library() {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1.json");
    let bytes = match std::fs::read(path) { Ok(b) => b, Err(_) => return };
    let manifest = CatalogManifest::parse(&bytes).unwrap();
    let entry = match manifest.entries.iter().find(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Skill)) {
        Some(e) => e,
        None => return,
    };
    let payload_path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1/");
    let payload = std::fs::read(format!("{payload_path}{}", entry.entry)).expect("技能载荷应存在");
    assert_eq!(payload.len() as u64, entry.size, "技能载荷大小应与条目一致");
    assert_eq!(sha256_hex(&payload), entry.sha256, "技能载荷 sha 应与条目一致");
    let dir = temp_dir("skill-import");
    let lib = yanban_core::skill_store::SkillLibrary::open(dir).expect("打开临时技能库");
    let installed = lib
        .import_bytes(&entry.entry, &payload, 1_700_000_000_000)
        .expect("样例技能应可被 SkillLibrary::import_bytes 解析安装");
    assert_eq!(installed.skill.id, "cloud-code-review");
}

#[test]
fn sample_connector_entry_maps_to_config_with_matching_payload() {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1.json");
    let bytes = match std::fs::read(path) { Ok(b) => b, Err(_) => return };
    let manifest = CatalogManifest::parse(&bytes).unwrap();
    let entry = match manifest.entries.iter().find(|e| e.kind() == Some(yanban_core::catalog::CatalogKind::Connector)) {
        Some(e) => e,
        None => return,
    };
    // 内联 connector 可映射为合法 Config。
    let config = yanban_core::catalog::connector_config(entry).expect("连接器内联配置应可映射并校验");
    assert_eq!(config.id, "custom-cloud-mcp");
    assert_eq!(config.transport, "http");
    // 载荷 JSON 与条目 sha/size 一致。
    let payload_path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../release/catalog-v1/");
    let payload = std::fs::read(format!("{payload_path}{}", entry.entry)).expect("连接器载荷应存在");
    assert_eq!(payload.len() as u64, entry.size, "连接器载荷大小应与条目一致");
    assert_eq!(sha256_hex(&payload), entry.sha256, "连接器载荷 sha 应与条目一致");
    let from_file: yanban_core::connectors::Config = serde_json::from_slice(&payload).expect("连接器载荷应是合法 Config JSON");
    assert_eq!(from_file.id, "custom-cloud-mcp");
}

fn temp_dir(tag: &str) -> std::path::PathBuf {
    let base = std::env::temp_dir().join(format!(
        "yanban-catalog-test-{tag}-{}-{}",
        std::process::id(),
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos()
    ));
    std::fs::create_dir_all(&base).unwrap();
    base
}
