//! 第8项探活证据：用真实 ConnectorHub + 真实本地 Git 仓库生成 connector_directory 视图，
//! 输出 JSON 供截图小样与测试报告引用。Git 为真实探测（init/commit/branch/status），
//! GitHub 无凭据、腾讯文档/QQ邮箱/网易邮箱为待接入，均由真实状态推导，不伪造连接。
use std::path::PathBuf;
use yanban_core::{connector_store::ConnectorHub, connectors::Config};

fn git(cwd: &std::path::Path, args: &[&str]) {
    let out = std::process::Command::new("git")
        .current_dir(cwd)
        .args([
            "-c",
            "user.name=Probe",
            "-c",
            "user.email=probe@example.com",
            "-c",
            "commit.gpgsign=false",
        ])
        .args(args)
        .output()
        .expect("需要本机 Git");
    assert!(
        out.status.success(),
        "git {:?} 失败: {}",
        args,
        String::from_utf8_lossy(&out.stderr)
    );
}

#[tokio::main(flavor = "current_thread")]
async fn main() -> Result<(), String> {
    let base = std::env::temp_dir().join(format!("yanban-probe-{}", std::process::id()));
    let repo = base.join("demo-repo");
    std::fs::create_dir_all(&repo).map_err(|e| e.to_string())?;
    git(&repo, &["init", "-b", "main"]);
    git(&repo, &["commit", "--allow-empty", "-m", "init"]);
    git(&repo, &["branch", "feature/docs"]);
    git(&repo, &["update-ref", "refs/remotes/origin/main", "HEAD"]);
    std::fs::write(repo.join("README.md"), "# demo\n").map_err(|e| e.to_string())?;

    let hub = ConnectorHub::open(base.join("hub")).map_err(|e| e)?;
    let mut cfg = Config::builtin("git");
    cfg.root = repo.to_string_lossy().into_owned();
    hub.save(cfg).await?;
    let msg = hub.connect("git").await?;
    eprintln!("git 真探活: {msg} (repo={})", repo.display());

    // 真实调用一次只读工具，证明探活后可读。
    let branches = hub
        .call("git", "list_branches", serde_json::json!({}), "default-project", "", "probe", None)
        .await?;
    eprintln!("git list_branches -> {}", branches["content"][0]["text"]);

    let view = hub.view("default-project", "").map_err(|e| e)?;

    // 打印各 P0 平台真实状态，供测试报告核对。
    for id in ["git", "github", "tencent-docs", "qq-mail", "netease-mail"] {
        if let Some(c) = view.cards.iter().find(|c| c.entry.id == id) {
            eprintln!("状态 {} = {} | {}", id, c.status.label(), c.message);
        }
    }

    let json = serde_json::to_string_pretty(&view).map_err(|e| e.to_string())?;
    let out = PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../04-test/_item8_view.json");
    std::fs::write(&out, &json).map_err(|e| e.to_string())?;
    println!("{json}");
    Ok(())
}
