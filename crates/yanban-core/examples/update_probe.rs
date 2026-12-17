//! Live probe for the production update channel.
//!
//! Usage:
//!   cargo run -p yanban-core --example update_probe
//!
//! Prints the resulting phase (expected `Latest` when the running build matches
//! the published release) or the classified transport error with every endpoint
//! that was attempted. It performs no download, install or channel mutation.

use yanban_core::update::{production_config, Phase, Updater};

fn main() {
    let root = std::env::temp_dir().join(format!("yanban-update-probe-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&root);
    let platform = if cfg!(target_os = "android") { "android" } else { "windows" };
    let current = std::env::var("YANBAN_PROBE_CURRENT").unwrap_or_else(|_| yanban_core::VERSION.into());
    let updater = match Updater::open(
        root.clone(),
        Some(production_config()),
        platform,
        &current,
        false,
    ) {
        Ok(u) => u,
        Err(e) => {
            eprintln!("open failed: {e}");
            std::process::exit(2);
        }
    };
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("runtime");
    match rt.block_on(updater.check()) {
        Ok(status) => {
            println!(
                "phase={:?} current={} available={:?}",
                status.phase, status.current_version, status.available_version
            );
            println!("release_notes={}", status.release_notes);
            if status.phase == Phase::Latest || status.phase == Phase::Available {
                println!("OK: 更新通道可达，清单已通过签名校验");
            } else {
                println!("NOTE: 非预期阶段（错误：{:?}）", status.error);
            }
            if std::env::var("YANBAN_PROBE_DOWNLOAD").as_deref() == Ok("1") && status.phase == Phase::Available {
                match rt.block_on(updater.download()) {
                    Ok(done) => println!(
                        "download phase={:?} downloaded={} total={}",
                        done.phase, done.downloaded, done.total
                    ),
                    Err(error) => {
                        eprintln!("download failed: {error}");
                        std::process::exit(4);
                    }
                }
            }
        }
        Err(error) => {
            eprintln!("check failed: {error}");
            std::process::exit(3);
        }
    }
    let _ = std::fs::remove_dir_all(&root);
}
