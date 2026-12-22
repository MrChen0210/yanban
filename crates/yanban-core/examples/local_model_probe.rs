//! 任务23：通过应用自身 local_model 机制整包下载并真推理。
//! 用法：local_model_probe <数据目录> <tier> [download|status|predict]
use std::sync::Arc;
use std::time::{Duration, Instant};
use yanban_core::local_model::LocalModelManager;

fn main() {
    let args = std::env::args().collect::<Vec<_>>();
    let root = args.get(1).cloned().unwrap_or_else(|| {
        std::env::var("APPDATA").map(|value| format!("{value}/cn.yanban.app")).unwrap_or_else(|_| ".".into())
    });
    let tier = args.get(2).cloned().unwrap_or_else(|| "2b".into());
    let action = args.get(3).cloned().unwrap_or_else(|| "status".into());
    let manager = Arc::new(LocalModelManager::new(root.clone().into(), tier.clone(), Some(Arc::new(|progress| {
        eprintln!("PROGRESS target={} state={} bytes={}/{} {}%", progress.target, progress.state, progress.received_bytes, progress.total_bytes, progress.percent);
    }))));
    println!("ROOT={root} TIER={tier}");
    let status = manager.status().expect("status");
    println!("BEFORE state={} downloaded={} verified={} ready={} path={} bytes={} engine={} engine_state={} error={}", status.state, status.downloaded, status.verified, status.ready, status.path, status.downloaded_bytes, status.engine_available, status.engine_state, status.error);
    if action == "download" {
        let started = Instant::now();
        let model_status = manager.status().expect("status");
        if !model_status.downloaded { manager.start_download(&tier).expect("start download"); }
        loop {
            std::thread::sleep(Duration::from_secs(5));
            let status = manager.status().expect("status");
            eprintln!("WAIT state={} bytes={}/{} {}% engine={} engine_state={} engine_error={} error={}", status.state, status.downloaded_bytes, status.total_bytes, status.percent, status.engine_available, status.engine_state, status.engine_error, status.error);
            if status.state == "failed" { panic!("download failed: {}", status.error); }
            if status.engine_state == "failed" { panic!("engine download failed: {}", status.engine_error); }
            if status.downloaded && status.verified && status.engine_available { break; }
            if status.downloaded && status.verified && status.engine_state == "not_installed" {
                eprintln!("starting engine download");
                manager.start_engine_download().expect("start engine download");
            }
            if started.elapsed() > Duration::from_secs(7200) { panic!("download timeout"); }
        }
        println!("DOWNLOAD_OK elapsed_ms={} ", started.elapsed().as_millis());
    }
    if action == "predict" || action == "download" {
        std::env::set_var("YANBAN_LOCAL_MODEL_PREDICT_TIMEOUT_MS", "180000");
        std::env::set_var("YANBAN_LOCAL_MODEL_N_PREDICT", "24");
        let started = Instant::now();
        match manager.predict("用一句话介绍你自己：") {
            Ok(text) => println!("PREDICT_OK elapsed_ms={} text={:?}", started.elapsed().as_millis(), text),
            Err(error) => println!("PREDICT_ERR elapsed_ms={} error={}", started.elapsed().as_millis(), error),
        }
    }
    let status = manager.status().expect("status");
    println!("AFTER state={} downloaded={} verified={} ready={} bytes={} sha256={} path={} engine={}", status.state, status.downloaded, status.verified, status.ready, status.downloaded_bytes, status.sha256, status.path, status.engine_available);
}
