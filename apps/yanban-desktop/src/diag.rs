//! Durable startup diagnostics. Release builds have no console, so the same
//! message is appended to a per-user log file and mirrored to stderr.
use std::io::Write;
use std::time::{SystemTime, UNIX_EPOCH};

pub fn log(message: impl AsRef<str>) {
    let message = message.as_ref();
    let millis = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or_default();
    let line = format!("[{millis}] pid={} {message}\n", std::process::id());
    let path = std::env::var_os("YANBAN_STARTUP_LOG")
        .map(std::path::PathBuf::from)
        .unwrap_or_else(|| std::env::temp_dir().join("yanban-startup.log"));
    if let Some(parent) = path.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(&path) {
        let _ = file.write_all(line.as_bytes());
    }
    eprintln!("[yanban-startup] {message}");
}

#[tauri::command]
pub fn client_log(level: String, message: String) {
    log(format!("[frontend/{level}] {message}"));
}
