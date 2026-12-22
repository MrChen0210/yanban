use serde_json::json;
use std::{
    path::PathBuf,
    sync::atomic::{AtomicU64, Ordering},
};
use yanban_core::{connector_store::ConnectorHub, connectors::*, mcp};
fn dir() -> PathBuf {
    static N: AtomicU64 = AtomicU64::new(0);
    let p = std::env::temp_dir().join(format!(
        "yanban-connector-{}-{}",
        std::process::id(),
        N.fetch_add(1, Ordering::Relaxed)
    ));
    std::fs::create_dir_all(&p).unwrap();
    p
}
fn config(root: &std::path::Path) -> Config {
    let mut c = Config::builtin("custom-fixture");
    c.transport = "stdio".into();
    c.command = env!("CARGO_BIN_EXE_yanban-mcp").into();
    c.args = vec![root.to_string_lossy().into()];
    c
}
#[test]
fn catalog_is_honest_and_scoped_to_approved_connectors() {
    let c = catalog();
    assert_eq!(c.len(), 7);
    for id in ["github", "tencent-docs", "qq-mail", "tencent-cloud", "firecrawl", "filesystem", "git"] {
        assert_eq!(c.iter().filter(|e| e.id == id).count(), 1, "{id}");
    }
    // 任务13：连接器只保留 GitHub、腾讯文档、QQ邮箱、腾讯云 CloudBase（Firecrawl 可选）。
    for removed in ["ima", "tencent-meeting", "tdx", "tencent-stock", "netease-mail", "tencent-drive"] {
        assert!(c.iter().all(|e| e.id != removed), "{removed} 不应再出现在连接器目录");
    }
    let names: Vec<&str> = c.iter().map(|e| e.name.as_str()).collect();
    for name in ["ima", "腾讯会议", "通达信", "腾讯自选股"] {
        assert!(!names.contains(&name), "{name} 不应作为连接器名称出现");
    }
    assert_eq!(c.iter().find(|e| e.id == "tencent-cloud").unwrap().name, "腾讯云 CloudBase");
}
#[tokio::test]
async fn git_only_exposes_verified_read_tools() {
    let root = dir().join("多分支 repo");
    std::fs::create_dir_all(root.join("sub")).unwrap();
    let hub = ConnectorHub::open(dir()).unwrap();
    let card = || hub.view("p", "1").unwrap().cards.into_iter().find(|c| c.entry.id == "git").unwrap();
    let mut cfg = Config::builtin("git");
    assert!(cfg.validate().is_err());
    assert!(card().tools.is_empty());
    cfg.root = root.to_string_lossy().into_owned();
    let mut wrong = cfg.clone();
    wrong.transport = "http".into();
    wrong.url = "https://example.org/".into();
    assert!(wrong.validate().is_err());
    hub.save(cfg).await.unwrap();
    assert!(hub.connect("git").await.is_err());
    assert_eq!(card().status, Status::Error);
    assert!(card().tools.is_empty());
    let git = |args: &[&str]| {
        let output = std::process::Command::new("git").current_dir(&root)
            .args(["-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"])
            .args(args).output().expect("test requires Git");
        assert!(output.status.success());
    };
    git(&["init", "-b", "main"]);
    git(&["commit", "--allow-empty", "-m", "fixture"]);
    git(&["branch", "feature/one"]);
    git(&["update-ref", "refs/remotes/origin/main", "HEAD"]);
    std::fs::write(root.join("work.txt"), "private file content").unwrap();
    assert!(mcp::git_probe(&root.join("sub")).await.is_err());
    assert!(hub.connect("git").await.unwrap().contains("2 个"));
    assert_eq!(card().status, Status::Connected);
    assert_eq!(card().tools.len(), 3);
    assert!(card().tools.iter().all(|t| t.risk() == "read"));
    let call = |name, args| hub.call("git", name, args, "p", "1", "test", None);
    let branches = call("list_branches", json!({})).await.unwrap();
    let text = branches["content"][0]["text"].as_str().unwrap();
    assert_eq!(text.lines().skip(1).collect::<Vec<_>>(), ["feature/one", "main", "origin/main"]);
    let locals = call("list_branches", json!({"include_remote":false})).await.unwrap();
    assert!(!locals.to_string().contains("origin/"));
    assert_eq!(call("current_branch", json!({})).await.unwrap()["content"][0]["text"], "main");
    let status = call("repository_status", json!({})).await.unwrap().to_string();
    assert!(status.contains("work.txt") && !status.contains("private file content"));
    assert!(call("list_branches", json!({"include_remote":"false"})).await.is_err());
    assert!(call("checkout", json!({})).await.is_err());
    hub.disconnect("git").await.unwrap();
    assert!(card().tools.is_empty());
    assert!(call("current_branch", json!({})).await.is_err());
}
#[test]
fn policy_task_overrides_project_overrides_global() {
    let mut p = Policy::default();
    p.set("global", "", "filesystem", None, Some(false))
        .unwrap();
    assert!(!p.enabled("filesystem", None, "p", "1"));
    p.set("project", "p", "filesystem", None, Some(true))
        .unwrap();
    assert!(p.enabled("filesystem", None, "p", "1"));
    p.set("task", "1", "filesystem", None, Some(false)).unwrap();
    assert!(!p.enabled("filesystem", None, "p", "1"));
    assert!(p.enabled("filesystem", None, "p", "2"));
    p.set("task", "1", "filesystem", None, None).unwrap();
    assert!(p.enabled("filesystem", None, "p", "1"));
}
#[test]
fn per_tool_scope_and_inheritance() {
    let mut p = Policy::default();
    p.set(
        "global",
        "",
        "filesystem",
        Some("read_file".into()),
        Some(false),
    )
    .unwrap();
    p.set(
        "task",
        "1",
        "filesystem",
        Some("read_file".into()),
        Some(true),
    )
    .unwrap();
    assert!(p.enabled("filesystem", Some("read_file"), "p", "1"));
    assert!(!p.enabled("filesystem", Some("read_file"), "p", "2"));
    assert!(p.enabled("filesystem", Some("list_directory"), "p", "2"));
}
#[test]
fn credential_refs_only() {
    let mut c = Config::builtin("github");
    c.auth_ref = Some("ghp_fake_test_value".into());
    assert!(c.validate().is_err());
    c.auth_ref = Some("env:GITHUB_TOKEN".into());
    assert!(c.validate().is_ok());
    let mut c = config(&dir());
    c.args.push("secret=fixture".into());
    assert!(c.validate().is_err());
}
#[test]
fn http_secrets_and_unencrypted_remote_rejected() {
    for u in [
        "http://example.com/mcp",
        "https://u:p@example.com/mcp",
        "https://example.com/mcp?key=abc",
        "https://example.com/mcp#token",
    ] {
        assert!(validate_url(u).is_err());
    }
    assert!(validate_url("http://127.0.0.1:9876/mcp").is_ok());
    assert!(validate_url("https://example.com/mcp").is_ok());
}
#[test]
fn sandbox_blocks_traversal_hidden_credentials_and_absolute() {
    let root = dir();
    std::fs::write(root.join("visible.txt"), "verified-42").unwrap();
    assert!(
        mcp::local_call(&root, "read_file", &json!({"path":"visible.txt"}))
            .unwrap()
            .to_string()
            .contains("verified-42")
    );
    for path in [
        "../outside",
        "C:/a",
        "/etc/passwd",
        ".codex/config.toml",
        "auth.json",
        "x.key",
        ".env",
        "foo:bar",
    ] {
        assert!(mcp::safe_path(&root, path, false).is_err());
    }
}
#[test]
fn sandbox_limits_utf8_and_file_size() {
    let root = dir();
    std::fs::write(root.join("large.txt"), vec![b'a'; 131073]).unwrap();
    std::fs::write(root.join("binary.txt"), [255, 254]).unwrap();
    assert!(mcp::local_call(&root, "read_file", &json!({"path":"large.txt"})).is_err());
    assert!(mcp::local_call(&root, "read_file", &json!({"path":"binary.txt"})).is_err());
}
#[test]
fn tool_schema_and_unknown_risk() {
    let t = Tool {
        name: "unknown".into(),
        description: "unknown".into(),
        input_schema: json!({"type":"object"}),
        annotations: json!({}),
    };
    assert_eq!(t.risk(), "destructive");
    assert!(mcp::validate_tools(&[t.clone(), t]).is_err());
    let tools = local_tools();
    assert_eq!(tools[2].risk(), "write");
    assert_eq!(tools[3].risk(), "destructive");
    assert!(yanban_core::connector_store::validate_args(&tools[1], &json!({"path":42})).is_err());
}
#[test]
fn portable_excludes_machine_configuration() {
    let mut s = Saved::default();
    s.configs.push(config(&dir()));
    let p = serde_json::to_string(&s.portable()).unwrap();
    assert!(!p.contains("yanban-mcp"));
    assert!(!p.contains("vault:"));
}
#[test]
fn rpc_response_and_model_call_protocol() {
    assert!(mcp::rpc_result(json!({"jsonrpc":"2.0","id":2,"result":{}}), 1).is_err());
    let stream="data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"function_call\",\"name\":\"read\",\"call_id\":\"c1\",\"arguments\":\"{}\"}]}}\n\n";
    let v = yanban_core::tool_loop::completed(stream).unwrap();
    assert_eq!(yanban_core::tool_loop::calls(&v).len(), 1);
    assert!(yanban_core::tool_loop::completed("data: [DONE]\n\n").is_err());
}
#[tokio::test]
async fn true_stdio_handshake_call_confirmation_and_reconnect() {
    let root = dir();
    std::fs::write(root.join("sample.txt"), "MCP proof 73").unwrap();
    let hub = ConnectorHub::open(dir()).unwrap();
    hub.save(config(&root)).await.unwrap();
    assert_eq!(
        hub.view("p", "1").unwrap().cards.last().unwrap().status,
        Status::PendingAuth
    );
    hub.connect("custom-fixture").await.unwrap();
    let v = hub
        .call(
            "custom-fixture",
            "read_file",
            json!({"path":"sample.txt"}),
            "p",
            "1",
            "c1",
            None,
        )
        .await
        .unwrap();
    assert!(v.to_string().contains("MCP proof 73"));
    let args = json!({"path":"created.txt","content":"confirmed"});
    assert!(hub
        .call(
            "custom-fixture",
            "write_file",
            args.clone(),
            "p",
            "1",
            "w1",
            None
        )
        .await
        .is_err());
    let a = hub
        .request_approval("custom-fixture", "write_file", args.clone(), "1", "write")
        .unwrap();
    hub.approve(&a.token, true).unwrap();
    assert!(hub
        .call(
            "custom-fixture",
            "write_file",
            args.clone(),
            "p",
            "2",
            "w1",
            Some(&a.token)
        )
        .await
        .is_err());
    hub.call(
        "custom-fixture",
        "write_file",
        args.clone(),
        "p",
        "1",
        "w1",
        Some(&a.token),
    )
    .await
    .unwrap();
    assert!(hub
        .call(
            "custom-fixture",
            "write_file",
            args,
            "p",
            "1",
            "w1",
            Some(&a.token)
        )
        .await
        .is_err());
    assert!(hub
        .call(
            "custom-fixture",
            "delete_file",
            json!({"path":"created.txt"}),
            "p",
            "1",
            "d1",
            None
        )
        .await
        .is_err());
    hub.disconnect("custom-fixture").await.unwrap();
    assert!(hub.tools(&["custom-fixture".into()], "p", "1").is_empty());
    hub.connect("custom-fixture").await.unwrap();
    hub.delete("custom-fixture").await.unwrap();
    assert!(hub.config("custom-fixture").is_err());
}
#[tokio::test]
async fn missing_github_never_connected() {
    let hub = ConnectorHub::open(dir()).unwrap();
    assert!(hub.connect("github").await.is_err());
    hub.save(Config::builtin("github")).await.unwrap();
    assert!(hub.connect("github").await.unwrap_err().contains("未配置"));
    assert_ne!(
        hub.view("p", "1")
            .unwrap()
            .cards
            .iter()
            .find(|c| c.entry.id == "github")
            .unwrap()
            .status,
        Status::Connected
    );
}
#[tokio::test]
async fn persistence_does_not_restore_connected_state() {
    let d = dir();
    let hub = ConnectorHub::open(d.clone()).unwrap();
    hub.save(config(&dir())).await.unwrap();
    hub.connect("custom-fixture").await.unwrap();
    drop(hub);
    let next = ConnectorHub::open(d).unwrap();
    assert_eq!(
        next.view("p", "1").unwrap().cards.last().unwrap().status,
        Status::PendingAuth
    );
}
#[cfg(windows)]
#[test]
fn windows_vault_ciphertext_and_reference() {
    let d = dir();
    let hub = ConnectorHub::open(d.clone()).unwrap();
    let reference = hub
        .save_secret("github", "fixture-only-vault-value")
        .unwrap();
    assert_eq!(reference, "vault:github");
    assert!(!std::fs::read(d.join("github.vault"))
        .unwrap()
        .windows(23)
        .any(|b| b == b"fixture-only-vault-value"));
    hub.save_secret("github", "fixture-only-replaced-value").unwrap();
    assert!(!std::fs::read(d.join("github.vault")).unwrap().windows(27).any(|b|b==b"fixture-only-replaced-value"));
    assert!(!d.join("github.vault.tmp").exists());
}

#[test]
fn sandbox_allows_current_working_directory_listing() {
    let root = dir();
    std::fs::write(root.join("proof.txt"), "proof").unwrap();
    let value = mcp::local_call(&root, "list_directory", &json!({"path":"."})).unwrap();
    assert!(value.to_string().contains("proof.txt"));
}

#[test]
fn status_labels_cover_required_vocabulary() {
    for (s, l) in [
        (Status::Unavailable, "不可用"),
        (Status::Unconfigured, "未配置"),
        (Status::NotInstalled, "未安装"),
        (Status::NotLoggedIn, "未登录"),
        (Status::Blocked, "受限"),
        (Status::PendingIntegration, "待接入"),
        (Status::Unknown, "未知"),
    ] {
        assert_eq!(s.label(), l);
    }
}

#[tokio::test]
async fn p0_platforms_pending_and_github_blocked_and_git_separated() {
    let hub = ConnectorHub::open(dir()).unwrap();
    let cards = hub.view("p", "1").unwrap().cards;
    let status = |id: &str| {
        cards
            .iter()
            .find(|c| c.entry.id == id)
            .expect("目录卡存在")
            .status
            .clone()
    };
    // 本地 Git 卡与 GitHub 卡分开：各自独立条目（id/名称不同，readiness 均为 ready）。
    let git = cards.iter().find(|c| c.entry.id == "git").unwrap();
    let gh = cards.iter().find(|c| c.entry.id == "github").unwrap();
    assert_ne!(git.entry.id, gh.entry.id);
    assert_ne!(git.entry.name, gh.entry.name);
    assert_eq!(git.entry.readiness, "ready");
    assert_eq!(gh.entry.readiness, "ready");
    // GitHub 无凭据 → 受限（blocked），绝不显示已连接。
    assert_eq!(status("github"), Status::Blocked);
    // P0 文档/邮箱 → 待接入（带原因，不伪造连接）。
    for id in ["tencent-docs", "qq-mail"] {
        assert_eq!(status(id), Status::PendingIntegration, "{id} 应为待接入");
        assert_eq!(
            cards.iter().find(|c| c.entry.id == id).unwrap().entry.readiness,
            "pending_integration"
        );
    }
    // 未连接不预置任何工具（Git/GitHub 卡都应为空）。
    assert!(git.tools.is_empty());
    assert!(gh.tools.is_empty());
    // 待接入项即使触发连接也不伪造已连接，状态保持待接入。
    assert!(hub.connect("tencent-docs").await.is_err());
    let after = hub.view("p", "1").unwrap().cards;
    let docs = after.iter().find(|c| c.entry.id == "tencent-docs").unwrap();
    assert_ne!(docs.status, Status::Connected);
    assert_eq!(docs.status, Status::PendingIntegration);
}

