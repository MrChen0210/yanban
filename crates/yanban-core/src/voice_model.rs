//! B41 VoxCPM2 local voice-model package lifecycle. Real manifests use the
//! official VoxCPM2 GGUF files; downloads are resumable, hash-checked and never
//! bundled with the installer or started automatically.
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs::{self, File};
use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread::JoinHandle;
use std::time::Duration;

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct VoiceModelFileSpec {
    pub id: String,
    pub file_name: String,
    pub size: u64,
    pub sha256: String,
    pub url: String,
    #[serde(default)]
    pub mirror_url: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct VoiceModelManifest {
    pub files: Vec<VoiceModelFileSpec>,
}

#[derive(Clone, Debug, Serialize)]
pub struct VoiceModelFileStatus {
    pub id: String,
    pub file_name: String,
    pub size: u64,
    pub size_label: String,
    pub downloaded: bool,
    pub partial_bytes: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct VoiceModelStatus {
    pub state: String,
    pub ready: bool,
    pub percent: u8,
    pub downloaded_bytes: u64,
    pub total_bytes: u64,
    pub size_label: String,
    pub error: String,
    pub files: Vec<VoiceModelFileStatus>,
    pub model_path: String,
    pub engine_note: String,
    /// 任务24：模型目录所在盘可用空间（读不到为 None），下载前空间提示与闸门。
    #[serde(default)]
    pub free_bytes: Option<u64>,
    /// 还需下载字节数（总大小 - 已有完整/断点字节）。
    #[serde(default)]
    pub required_bytes: u64,
    /// 空间不足时的如实提示（空字符串表示空间足够或未知）。
    #[serde(default)]
    pub disk_warning: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct VoiceModelProgress {
    pub state: String,
    pub percent: u8,
    pub downloaded_bytes: u64,
    pub total_bytes: u64,
    pub file_id: String,
    pub message: String,
}

pub type VoiceProgressSink = Arc<dyn Fn(VoiceModelProgress) + Send + Sync>;

#[derive(Clone, Debug)]
enum Phase {
    Idle,
    Downloading { file_id: String, received: u64, total: u64 },
    Verifying { file_id: String },
    Ready,
    Failed { reason: String },
}

fn default_manifest() -> VoiceModelManifest {
    VoiceModelManifest {
        files: vec![
            VoiceModelFileSpec {
                id: "baselm".into(),
                file_name: "VoxCPM2-BaseLM-Q8_0.gguf".into(),
                size: 1_727_309_920,
                sha256: "0113177abd11303503bf0b705e1613ec5f0a8508cc74a7dfd0f99312b962a962".into(),
                url: "https://huggingface.co/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-BaseLM-Q8_0.gguf".into(),
                mirror_url: "https://hf-mirror.com/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-BaseLM-Q8_0.gguf".into(),
            },
            VoiceModelFileSpec {
                id: "acoustic".into(),
                file_name: "VoxCPM2-Acoustic-F16.gguf".into(),
                size: 1_825_096_352,
                sha256: "5bde898488ad635ff55d24da53543768fa33d5e5cdc538ce190e5ef831038e85".into(),
                url: "https://huggingface.co/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-Acoustic-F16.gguf".into(),
                mirror_url: "https://hf-mirror.com/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-Acoustic-F16.gguf".into(),
            },
        ],
    }
}

fn load_manifest() -> VoiceModelManifest {
    let Ok(path) = std::env::var("YANBAN_VOICE_MODEL_MANIFEST") else { return default_manifest() };
    let Ok(bytes) = fs::read(path) else { return default_manifest() };
    serde_json::from_slice::<VoiceModelManifest>(&bytes).unwrap_or_else(|_| default_manifest())
}

fn human_size(bytes: u64) -> String {
    if bytes >= 1_073_741_824 {
        format!("约 {:.2} GB", bytes as f64 / 1_073_741_824.0)
    } else if bytes >= 1_048_576 {
        format!("约 {:.1} MB", bytes as f64 / 1_048_576.0)
    } else if bytes >= 1024 {
        format!("约 {:.1} KB", bytes as f64 / 1024.0)
    } else {
        format!("{bytes} B")
    }
}

fn sha256_file(path: &Path) -> Result<String, String> {
    let mut file = File::open(path).map_err(|_| "无法打开音色模型文件")?;
    let mut hasher = Sha256::new();
    let mut buffer = vec![0u8; 1024 * 1024];
    loop {
        let read = file.read(&mut buffer).map_err(|_| "读取音色模型文件失败")?;
        if read == 0 { break; }
        hasher.update(&buffer[..read]);
    }
    Ok(format!("{:x}", hasher.finalize()))
}

fn valid_sha(value: &str) -> bool {
    value.len() == 64 && value.chars().all(|ch| ch.is_ascii_hexdigit())
}

/// 下载空间余量：除模型本身外至少再留 512MiB，避免占满系统盘。
pub const DISK_MARGIN_BYTES: u64 = 512 * 1024 * 1024;

/// 目录所在盘可用字节数（Windows GetDiskFreeSpaceExW；其他平台返回 None）。
pub fn free_space_bytes(path: &Path) -> Option<u64> {
    #[cfg(windows)]
    {
        use std::os::windows::ffi::OsStrExt;
        let probe = if path.exists() { path.to_path_buf() } else { path.parent()?.to_path_buf() };
        let wide: Vec<u16> = probe.as_os_str().encode_wide().chain(std::iter::once(0)).collect();
        let mut free: u64 = 0;
        let ok = unsafe {
            windows_sys::Win32::Storage::FileSystem::GetDiskFreeSpaceExW(
                wide.as_ptr(),
                &mut free,
                std::ptr::null_mut(),
                std::ptr::null_mut(),
            )
        };
        if ok != 0 { return Some(free); }
        None
    }
    #[cfg(not(windows))]
    {
        let _ = path;
        None
    }
}

pub struct VoiceModelManager {
    root: PathBuf,
    manifest: VoiceModelManifest,
    phase: Mutex<Phase>,
    job: Mutex<Option<JoinHandle<()>>>,
    cancel: Arc<AtomicBool>,
    progress: Option<VoiceProgressSink>,
}

impl VoiceModelManager {
    pub fn new(root: PathBuf, progress: Option<VoiceProgressSink>) -> Self {
        let _ = fs::create_dir_all(root.join("voice-models"));
        Self {
            root,
            manifest: load_manifest(),
            phase: Mutex::new(Phase::Idle),
            job: Mutex::new(None),
            cancel: Arc::new(AtomicBool::new(false)),
            progress,
        }
    }

    fn dir(&self) -> PathBuf { self.root.join("voice-models") }
    fn file_path(&self, spec: &VoiceModelFileSpec) -> PathBuf { self.dir().join(&spec.file_name) }
    fn part_path(&self, spec: &VoiceModelFileSpec) -> PathBuf { self.dir().join(format!("{}.part", spec.file_name)) }
    fn marker_path(&self, spec: &VoiceModelFileSpec) -> PathBuf { self.dir().join(format!(".verified-{}.json", spec.id)) }
    fn total_bytes(&self) -> u64 { self.manifest.files.iter().map(|spec| spec.size).sum() }

    fn file_verified(&self, spec: &VoiceModelFileSpec) -> bool {
        let path = self.file_path(spec);
        if !path.is_file() { return false; }
        if fs::metadata(&path).map(|meta| meta.len() != spec.size).unwrap_or(true) { return false; }
        let marker = fs::read(self.marker_path(spec)).ok();
        let marker_ok = marker.as_deref().and_then(|bytes| serde_json::from_slice::<serde_json::Value>(bytes).ok())
            .and_then(|value| value["sha256"].as_str().map(|sha| sha.eq_ignore_ascii_case(&spec.sha256)))
            .unwrap_or(false);
        if marker_ok { return true; }
        if !valid_sha(&spec.sha256) { return false; }
        let ok = sha256_file(&path).map(|value| value.eq_ignore_ascii_case(&spec.sha256)).unwrap_or(false);
        if ok {
            let _ = fs::write(self.marker_path(spec), serde_json::json!({"sha256": spec.sha256.to_lowercase(), "len": spec.size}).to_string());
        }
        ok
    }

    fn all_verified(&self) -> bool { self.manifest.files.iter().all(|spec| self.file_verified(spec)) }

    pub fn status(&self) -> VoiceModelStatus {
        let files = self.manifest.files.iter().map(|spec| {
            let path = self.file_path(spec);
            let downloaded = path.is_file() && fs::metadata(&path).map(|meta| meta.len() == spec.size).unwrap_or(false) && self.file_verified(spec);
            let partial = fs::metadata(self.part_path(spec)).map(|meta| meta.len()).unwrap_or(0);
            VoiceModelFileStatus {
                id: spec.id.clone(),
                file_name: spec.file_name.clone(),
                size: spec.size,
                size_label: human_size(spec.size),
                downloaded,
                partial_bytes: partial,
            }
        }).collect::<Vec<_>>();
        let downloaded_bytes = self.manifest.files.iter().map(|spec| {
            let path = self.file_path(spec);
            if path.is_file() { fs::metadata(&path).map(|meta| meta.len().min(spec.size)).unwrap_or(0) } else { fs::metadata(self.part_path(spec)).map(|meta| meta.len().min(spec.size)).unwrap_or(0) }
        }).sum::<u64>();
        let total = self.total_bytes();
        let phase = self.phase.lock().map(|phase| phase.clone()).unwrap_or(Phase::Idle);
        let (state, error) = match &phase {
            Phase::Idle if downloaded_bytes > 0 => ("partial".into(), String::new()),
            Phase::Idle => ("not_downloaded".into(), String::new()),
            Phase::Downloading { .. } => ("downloading".into(), String::new()),
            Phase::Verifying { .. } => ("verifying".into(), String::new()),
            Phase::Ready => ("ready".into(), String::new()),
            Phase::Failed { reason } => ("failed".into(), reason.clone()),
        };
        let ready = self.all_verified();
        let required_bytes = total.saturating_sub(downloaded_bytes);
        let free_bytes = free_space_bytes(&self.dir());
        let disk_warning = match free_bytes {
            Some(free) if !ready && free < required_bytes.saturating_add(DISK_MARGIN_BYTES) => format!(
                "模型目录所在盘可用空间约 {}，还需下载约 {}（另留 {} 余量），空间不足：请先清理磁盘或把数据目录放到空间充足的盘，下载不会自动开始。",
                human_size(free), human_size(required_bytes), human_size(DISK_MARGIN_BYTES)
            ),
            _ => String::new(),
        };
        VoiceModelStatus {
            state: if ready { "ready".into() } else { state },
            ready,
            percent: if total == 0 { 0 } else { ((downloaded_bytes.min(total) * 100 / total) as u8).min(100) },
            downloaded_bytes,
            total_bytes: total,
            size_label: human_size(total),
            error,
            files,
            model_path: self.dir().display().to_string(),
            engine_note: if disk_warning.is_empty() {
                "VoxCPM2 神经语音模型；模型未就绪时回退 Windows 离线系统语音（SAPI）".into()
            } else {
                format!("VoxCPM2 神经语音模型；模型未就绪时回退 Windows 离线系统语音（SAPI）。{disk_warning}")
            },
            free_bytes,
            required_bytes,
            disk_warning,
        }
    }

    fn emit(&self, file_id: &str, state: &str, message: &str) {
        if let Some(sink) = &self.progress {
            let status = self.status();
            sink(VoiceModelProgress {
                state: state.into(),
                percent: status.percent,
                downloaded_bytes: status.downloaded_bytes,
                total_bytes: status.total_bytes,
                file_id: file_id.into(),
                message: message.into(),
            });
        }
    }

    pub fn start_download(&self) -> Result<VoiceModelStatus, String> {
        let mut job = self.job.lock().map_err(|_| "音色模型状态不可用")?;
        if job.as_ref().is_some_and(|handle| !handle.is_finished()) {
            return Ok(self.status());
        }
        if self.all_verified() {
            if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Ready; }
            return Ok(self.status());
        }
        // 任务24 空间闸门：3.55GB 模型不塞安装包、按需下载到数据目录；
        // 所在盘空间不足时拒绝开始，避免把系统盘占满后半途失败。
        let status = self.status();
        if !status.disk_warning.is_empty() {
            return Err(status.disk_warning.clone());
        }
        self.cancel.store(false, Ordering::SeqCst);
        if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Downloading { file_id: String::new(), received: 0, total: self.total_bytes() }; }
        let root = self.root.clone();
        let manifest = self.manifest.clone();
        let cancel = self.cancel.clone();
        let progress = self.progress.clone();
        let manager = Arc::new(VoiceWorker { root, manifest, cancel, progress });
        *job = Some(std::thread::spawn(move || { manager.run(); }));
        Ok(self.status())
    }

    pub fn cancel(&self) -> VoiceModelStatus {
        self.cancel.store(true, Ordering::SeqCst);
        if let Ok(job) = self.job.lock() {
            if let Some(handle) = job.as_ref() { for _ in 0..100 { if handle.is_finished() { break; } std::thread::sleep(Duration::from_millis(50)); } }
        }
        if let Ok(mut phase) = self.phase.lock() {
            if matches!(*phase, Phase::Downloading { .. } | Phase::Verifying { .. }) { *phase = Phase::Idle; }
        }
        self.status()
    }

    pub fn delete(&self) -> Result<VoiceModelStatus, String> {
        self.cancel();
        for spec in &self.manifest.files {
            let _ = fs::remove_file(self.file_path(spec));
            let _ = fs::remove_file(self.part_path(spec));
            let _ = fs::remove_file(self.marker_path(spec));
        }
        if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Idle; }
        Ok(self.status())
    }
}

struct VoiceWorker {
    root: PathBuf,
    manifest: VoiceModelManifest,
    cancel: Arc<AtomicBool>,
    progress: Option<VoiceProgressSink>,
}

impl VoiceWorker {
    fn dir(&self) -> PathBuf { self.root.join("voice-models") }
    fn total(&self) -> u64 { self.manifest.files.iter().map(|spec| spec.size).sum() }

    fn emit(&self, state: &str, file_id: &str, message: &str) {
        if let Some(sink) = &self.progress {
            let downloaded = self.manifest.files.iter().map(|spec| {
                fs::metadata(self.dir().join(&spec.file_name)).map(|meta| meta.len().min(spec.size)).ok()
                    .or_else(|| fs::metadata(self.dir().join(format!("{}.part", spec.file_name))).map(|meta| meta.len().min(spec.size)).ok())
                    .unwrap_or(0)
            }).sum::<u64>();
            let total = self.total();
            sink(VoiceModelProgress {
                state: state.into(),
                percent: if total == 0 { 0 } else { ((downloaded.min(total) * 100 / total) as u8).min(100) },
                downloaded_bytes: downloaded,
                total_bytes: total,
                file_id: file_id.into(),
                message: message.into(),
            });
        }
    }

    fn run(&self) {
        for spec in &self.manifest.files {
            if self.cancel.load(Ordering::SeqCst) { self.emit("partial", &spec.id, "已取消，保留断点"); return; }
            let path = self.dir().join(&spec.file_name);
            let part = self.dir().join(format!("{}.part", spec.file_name));
            if path.is_file() {
                let size_ok = fs::metadata(&path).map(|meta| meta.len() == spec.size).unwrap_or(false);
                if size_ok && valid_sha(&spec.sha256) && sha256_file(&path).map(|sha| sha.eq_ignore_ascii_case(&spec.sha256)).unwrap_or(false) {
                    continue;
                }
            }
            self.emit("downloading", &spec.id, &format!("正在下载 {}", spec.file_name));
            if let Err(error) = self.download_one(spec, &part) {
                if self.cancel.load(Ordering::SeqCst) { self.emit("partial", &spec.id, "已取消，保留断点"); } else { self.emit("failed", &spec.id, &error); }
                return;
            }
            self.emit("verifying", &spec.id, &format!("正在校验 {}", spec.file_name));
            let size_ok = fs::metadata(&part).map(|meta| meta.len() == spec.size).unwrap_or(false);
            if !size_ok {
                let _ = fs::remove_file(&part);
                self.emit("failed", &spec.id, "下载大小不符，已清除残包");
                return;
            }
            let sha_ok = !valid_sha(&spec.sha256) || sha256_file(&part).map(|sha| sha.eq_ignore_ascii_case(&spec.sha256)).unwrap_or(false);
            if !sha_ok {
                let _ = fs::remove_file(&part);
                self.emit("failed", &spec.id, "SHA256 校验失败，已清除残包");
                return;
            }
            if fs::rename(&part, &path).is_err() {
                self.emit("failed", &spec.id, "音色模型提交失败");
                return;
            }
            let _ = fs::write(self.dir().join(format!(".verified-{}.json", spec.id)), serde_json::json!({"sha256":spec.sha256.to_lowercase(),"len":spec.size}).to_string());
        }
        self.emit("ready", "", "音色模型已就绪");
    }

    fn download_one(&self, spec: &VoiceModelFileSpec, part: &Path) -> Result<(), String> {
        // 任务24：旧客户端 120 秒总超时对 1.7GB 单文件必然超时；改为仅连接
        // 超时，流式读取靠取消标记与断点续传。镜像优先（官方直连可能超时）。
        let client = reqwest::blocking::Client::builder()
            .connect_timeout(Duration::from_secs(15))
            .build().map_err(|_| "无法创建下载客户端")?;
        let existing = fs::metadata(part).map(|meta| meta.len()).unwrap_or(0);
        let mut urls = Vec::new();
        if !spec.mirror_url.is_empty() { urls.push(spec.mirror_url.clone()); }
        urls.push(spec.url.clone());
        let mut last_error = String::from("下载源不可用");
        for url in urls {
            if self.cancel.load(Ordering::SeqCst) { return Err("已取消".into()); }
            let mut request = client.get(&url);
            if existing > 0 { request = request.header(reqwest::header::RANGE, format!("bytes={existing}-")); }
            let mut response = match request.send() {
                Ok(response) => response,
                Err(error) => { last_error = format!("下载音色模型失败：{error}"); continue; }
            };
            let status = response.status();
            if !status.is_success() { last_error = format!("下载源返回 {status}"); continue; }
            let append = existing > 0 && status == reqwest::StatusCode::PARTIAL_CONTENT;
            let mut file = if append {
                fs::OpenOptions::new().append(true).open(part).map_err(|_| "无法续写音色模型文件")?
            } else {
                fs::OpenOptions::new().create(true).write(true).truncate(true).open(part).map_err(|_| "无法创建音色模型文件")?
            };
            let mut written = if append { existing } else { 0 };
            let mut buffer = vec![0u8; 256 * 1024];
            let mut failed = None;
            loop {
                if self.cancel.load(Ordering::SeqCst) { return Err("已取消".into()); }
                match response.read(&mut buffer) {
                    Ok(0) => break,
                    Ok(read) => {
                        if written + read as u64 > spec.size { failed = Some("下载超过声明大小，已停止".to_string()); break; }
                        if file.write_all(&buffer[..read]).is_err() { failed = Some("写入音色模型文件失败".to_string()); break; }
                        written += read as u64;
                        self.emit("downloading", &spec.id, &format!("正在下载 {}", spec.file_name));
                    }
                    Err(error) => { failed = Some(format!("读取下载流失败：{error}")); break; }
                }
            }
            let _ = file.flush();
            if let Some(error) = failed {
                last_error = error;
                continue;
            }
            return Ok(());
        }
        Err(last_error)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn manifest_uses_real_voxcpm2_files() {
        let manifest = default_manifest();
        assert_eq!(manifest.files.len(), 2);
        assert!(manifest.files.iter().all(|file| file.size > 1_000_000_000));
        assert!(manifest.files.iter().all(|file| valid_sha(&file.sha256)));
    }

    #[test]
    fn status_reports_disk_space_and_required_bytes() {
        let root = std::env::temp_dir().join(format!("yanban-voice-{}-{}", std::process::id(), crate::usage::now_ms()));
        let manager = VoiceModelManager::new(root.clone(), None);
        let status = manager.status();
        assert_eq!(status.total_bytes, 1_727_309_920 + 1_825_096_352);
        assert_eq!(status.required_bytes, status.total_bytes);
        #[cfg(windows)]
        assert!(status.free_bytes.is_some_and(|free| free > 0));
        // 空间警告只在真不足时出现；本机测试盘空间充足时为空或如实非空二选一不断言。
        assert_eq!(status.disk_warning.is_empty(), !status.engine_note.contains("空间不足"));
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn human_sizes_are_readable() {
        assert!(human_size(1_727_309_920).contains("GB"));
        assert!(human_size(640 * 1024).contains("KB"));
    }
}
