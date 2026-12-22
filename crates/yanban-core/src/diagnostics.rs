//! B35 diagnostics bundle: version + system information + redacted logs.
//! The bundle is written locally only; nothing is uploaded automatically.

use serde::Serialize;
use std::{
    fs::{self, File},
    io::{Read, Write},
    path::{Path, PathBuf},
};
use zip::{write::SimpleFileOptions, ZipWriter};

#[derive(Clone, Debug, Serialize)]
pub struct DiagnosticsBundle {
    pub path: String,
    pub created_at_ms: u64,
    pub files: Vec<String>,
}

fn collect_dir(dir: &Path, depth: usize, files: &mut Vec<PathBuf>) {
    let Ok(entries) = fs::read_dir(dir) else { return };
    for entry in entries.flatten() {
        let path = entry.path();
        let Ok(meta) = fs::symlink_metadata(&path) else { continue };
        if meta.is_dir() {
            if depth < 2 {
                collect_dir(&path, depth + 1, files);
            }
            continue;
        }
        if !meta.is_file() || meta.len() > 4 * 1024 * 1024 {
            continue;
        }
        let is_log = path
            .extension()
            .and_then(|ext| ext.to_str())
            .is_some_and(|ext| ext.eq_ignore_ascii_case("log"));
        if is_log {
            files.push(path);
        }
    }
}

fn collect_log_files(data_dir: &Path) -> Vec<PathBuf> {
    let mut files = Vec::new();
    collect_dir(&data_dir.join("logs"), 0, &mut files);
    collect_dir(&data_dir.join("updates-v2"), 0, &mut files);
    for name in ["update.log", "helper.log", "app.log"] {
        let path = data_dir.join(name);
        if path.is_file() {
            files.push(path);
        }
    }
    files.sort();
    files.dedup();
    files
}

fn system_info() -> String {
    let mut ver_command = std::process::Command::new("cmd");
    ver_command.args(["/C", "ver"]);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        ver_command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    }
    let os_version = ver_command
        .output()
        .ok()
        .and_then(|output| String::from_utf8(output.stdout).ok())
        .map(|text| text.trim().to_string())
        .filter(|text| !text.is_empty())
        .unwrap_or_else(|| "Windows 版本不可用".into());
    let cpus = std::thread::available_parallelism()
        .map(|value| value.get())
        .unwrap_or(0);
    format!(
        "os: {}\narch: {}\nfamily: {}\ncpus: {}\nos_version: {}\n",
        std::env::consts::OS,
        std::env::consts::ARCH,
        std::env::consts::FAMILY,
        cpus,
        os_version
    )
}

pub fn create_bundle(
    data_dir: &Path,
    version: &str,
    channel: &str,
    redaction: &crate::redaction::RedactionHub,
) -> Result<DiagnosticsBundle, String> {
    let dir = data_dir.join("diagnostics");
    fs::create_dir_all(&dir).map_err(|_| "无法创建诊断目录")?;
    let stamp = chrono::Local::now().format("%Y%m%d-%H%M%S").to_string();
    let path = dir.join(format!("yanban-diagnostics-{stamp}.zip"));
    let tmp = dir.join(format!(".yanban-diagnostics-{stamp}.tmp"));
    let (session_key, session) = redaction.begin(0)?;
    let result = (|| -> Result<Vec<String>, String> {
        let mut logs = String::new();
        let files = collect_log_files(data_dir);
        for file in &files {
            let Ok(bytes) = fs::read(file) else { continue };
            let text = String::from_utf8_lossy(&bytes).to_string();
            let (redacted, _) = session.redact_text(&text)?;
            let name = file
                .strip_prefix(data_dir)
                .unwrap_or(file)
                .display()
                .to_string();
            logs.push_str(&format!("===== {name} =====\n{redacted}\n\n"));
        }
        if logs.is_empty() {
            logs.push_str("本机暂无日志文件；诊断包仍包含版本与系统信息。\n");
        }
        let mut writer = ZipWriter::new(File::create(&tmp).map_err(|_| "诊断包不可写")?);
        let options = SimpleFileOptions::default()
            .compression_method(zip::CompressionMethod::Deflated);
        let diagnostics = format!(
            "product: 研伴\nversion: {version}\nchannel: {channel}\ncreated_at_ms: {}\n",
            chrono::Utc::now().timestamp_millis()
        );
        writer
            .start_file("diagnostics.txt", options)
            .map_err(|_| "诊断包写入失败")?;
        writer
            .write_all(diagnostics.as_bytes())
            .map_err(|_| "诊断包写入失败")?;
        writer
            .start_file("system-info.txt", options)
            .map_err(|_| "诊断包写入失败")?;
        writer
            .write_all(system_info().as_bytes())
            .map_err(|_| "诊断包写入失败")?;
        writer
            .start_file("logs.txt", options)
            .map_err(|_| "诊断包写入失败")?;
        writer
            .write_all(logs.as_bytes())
            .map_err(|_| "诊断包写入失败")?;
        writer.finish().map_err(|_| "诊断包收尾失败")?;
        Ok(files
            .iter()
            .map(|file| {
                file.strip_prefix(data_dir)
                    .unwrap_or(file)
                    .display()
                    .to_string()
            })
            .collect())
    })();
    redaction.finish(session_key);
    let files = match result {
        Ok(files) => files,
        Err(error) => {
            let _ = fs::remove_file(&tmp);
            return Err(error);
        }
    };
    if path.exists() {
        let _ = fs::remove_file(&path);
    }
    fs::rename(&tmp, &path).map_err(|_| "诊断包提交失败")?;
    Ok(DiagnosticsBundle {
        path: path.display().to_string(),
        created_at_ms: chrono::Utc::now().timestamp_millis() as u64,
        files: {
            let mut names = vec![
                "diagnostics.txt".into(),
                "system-info.txt".into(),
                "logs.txt".into(),
            ];
            names.extend(files);
            names
        },
    })
}

pub fn read_zip_text(path: &Path) -> Result<String, String> {
    let mut archive =
        zip::ZipArchive::new(File::open(path).map_err(|_| "诊断包不可读")?)
            .map_err(|_| "诊断包格式无效")?;
    let mut text = String::new();
    for index in 0..archive.len() {
        let mut entry = archive.by_index(index).map_err(|_| "诊断包条目不可读")?;
        if !entry.name().ends_with(".txt") {
            continue;
        }
        let mut body = String::new();
        entry.read_to_string(&mut body).map_err(|_| "诊断包条目不可读")?;
        text.push_str(&body);
        text.push('\n');
    }
    Ok(text)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn bundle_redacts_log_secrets_and_stays_local() {
        let dir = std::env::temp_dir().join(format!("yanban-diag-{}", std::process::id()));
        let logs = dir.join("logs");
        fs::create_dir_all(&logs).unwrap();
        let secret = "sk-123456789012345678901234567890";
        let email = "diagnose@example.com";
        fs::write(
            logs.join("app.log"),
            format!("request key={secret} email={email} token=abcdef\n"),
        )
        .unwrap();
        let hub = crate::redaction::RedactionHub::memory();
        let bundle = create_bundle(&dir, "1.2.0", "stable", &hub).unwrap();
        let text = read_zip_text(Path::new(&bundle.path)).unwrap();
        assert!(text.contains("version: 1.2.0"));
        assert!(text.contains("os:"));
        assert!(!text.contains(secret));
        assert!(!text.contains(email));
        assert!(text.contains("{{SECRET_"));
        assert!(!bundle.files.iter().any(|name| name.contains("settings")));
        fs::remove_dir_all(dir).unwrap();
    }
}
