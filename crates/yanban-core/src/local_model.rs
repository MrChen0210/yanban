//! B22 local prediction-model lifecycle: per-tier GGUF manifest, resumable
//! HTTP download with Range + SHA-256 verification, disk-space guard, and an
//! on-demand llama.cpp (`llama-server`) runtime that unloads after five idle
//! minutes. The model and the official llama.cpp Windows CPU package are both
//! downloaded on demand only after the user clicks download; nothing is bundled
//! with the installer and nothing is downloaded automatically.
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::fs;
use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

pub const ENGINE_IDLE_SECS: u64 = 5 * 60;
const DOWNLOAD_CHUNK: usize = 64 * 1024;
const MAX_DOWNLOAD_ATTEMPTS: usize = 3;

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct TierSpec {
    pub id: String,
    pub label: String,
    pub file_name: String,
    pub size: u64,
    pub sha256: String,
    pub url: String,
    #[serde(default)]
    pub mirror_url: String,
    #[serde(default)]
    pub size_label: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct LocalModelManifest {
    pub tiers: Vec<TierSpec>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct EngineSpec {
    pub id: String,
    pub label: String,
    pub version: String,
    pub file_name: String,
    pub size: u64,
    pub sha256: String,
    pub url: String,
    #[serde(default)]
    pub mirror_url: String,
    #[serde(default)]
    pub size_label: String,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct LocalEngineManifest {
    pub engine: EngineSpec,
}

#[derive(Clone, Debug, Serialize)]
pub struct LocalModelTierView {
    pub id: String,
    pub label: String,
    pub size_bytes: u64,
    pub size_label: String,
    pub downloaded: bool,
}

#[derive(Clone, Debug, Serialize)]
pub struct LocalModelStatus {
    pub tier: String,
    pub tier_label: String,
    pub state: String,
    pub downloaded: bool,
    pub ready: bool,
    pub verified: bool,
    pub percent: u8,
    pub downloaded_bytes: u64,
    pub total_bytes: u64,
    pub size_label: String,
    pub path: String,
    pub sha256: String,
    pub error: String,
    pub engine_available: bool,
    pub engine_detail: String,
    pub engine_state: String,
    pub engine_version: String,
    pub engine_file_name: String,
    pub engine_size_bytes: u64,
    pub engine_size_label: String,
    pub engine_percent: u8,
    pub engine_downloaded_bytes: u64,
    pub engine_total_bytes: u64,
    pub engine_error: String,
    pub engine_path: String,
    pub tiers: Vec<LocalModelTierView>,
}

#[derive(Clone, Debug, Serialize)]
pub struct LocalModelProgress {
    pub target: String,
    pub tier: String,
    pub state: String,
    pub received_bytes: u64,
    pub total_bytes: u64,
    pub percent: u8,
    pub error: String,
}

#[derive(Clone, Debug)]
enum Phase {
    Idle,
    Downloading { tier: String, received: u64, total: u64 },
    Verifying { tier: String },
    Failed { tier: String, reason: String },
}

#[derive(Clone, Debug)]
enum EnginePhase {
    Idle,
    Downloading { received: u64, total: u64 },
    Verifying,
    Extracting,
    Failed { reason: String },
}

pub type ProgressSink = Arc<dyn Fn(LocalModelProgress) + Send + Sync>;

struct DownloadJob {
    cancel: Arc<AtomicBool>,
    handle: std::thread::JoinHandle<()>,
}

fn parse_content_range(value: &str) -> Option<(u64, u64, u64)> {
    let rest = value.trim().strip_prefix("bytes ")?;
    let (range, total) = rest.split_once('/')?;
    let (start, end) = range.split_once('-')?;
    let start = start.trim().parse::<u64>().ok()?;
    let end = end.trim().parse::<u64>().ok()?;
    let total = total.trim().parse::<u64>().ok()?;
    Some((start, end, total))
}

fn build_download_client(timeout: Duration) -> Result<reqwest::blocking::Client, String> {
    reqwest::blocking::Client::builder()
        .connect_timeout(Duration::from_secs(15))
        .timeout(timeout)
        .user_agent(concat!("yanban/", env!("CARGO_PKG_VERSION")))
        .no_gzip()
        .no_brotli()
        .no_deflate()
        .build()
        .map_err(|_| "无法创建模型下载客户端".into())
}

/// Default model manifest. Official Qwen3.5-2B/0.8B have no official GGUF
/// release from the Qwen organisation (verified against the Hugging Face API),
/// so the closest official GGUF tiers are used: Qwen3-1.7B and Qwen3-0.6B.
/// The official Qwen GGUF repositories publish Q8_0 for those sizes. Sizes and
/// SHA256 values come from the Hugging Face API LFS metadata. Deployments can
/// point `YANBAN_LOCAL_MODEL_MANIFEST` at a JSON manifest (also used by the
/// local acceptance fixture).
fn default_manifest() -> LocalModelManifest {
    LocalModelManifest {
        tiers: vec![
            TierSpec {
                id: "2b".into(),
                label: "Qwen3-1.7B".into(),
                file_name: "qwen3-1.7b-q8_0.gguf".into(),
                size: 1_834_426_016,
                sha256: "061b54daade076b5d3362dac252678d17da8c68f07560be70818cace6590cb1a".into(),
                url: "https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf".into(),
                mirror_url: "https://hf-mirror.com/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf".into(),
                size_label: "约 1.8 GB".into(),
            },
            TierSpec {
                id: "0.8b".into(),
                label: "Qwen3-0.6B".into(),
                file_name: "qwen3-0.6b-q8_0.gguf".into(),
                size: 639_446_688,
                sha256: "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031".into(),
                url: "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf".into(),
                mirror_url: "https://hf-mirror.com/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf".into(),
                size_label: "约 640 MB".into(),
            },
        ],
    }
}

/// Official ggml-org/llama.cpp Windows CPU build. Size and SHA256 come from
/// the GitHub release asset digest for tag b13528 and were re-verified against
/// the downloaded package before publishing the manifest.
fn default_engine() -> EngineSpec {
    EngineSpec {
        id: "llama.cpp-b13528-win-cpu-x64".into(),
        label: "llama.cpp b13528 Windows CPU".into(),
        version: "b13528".into(),
        file_name: "llama-b13528-bin-win-cpu-x64.zip".into(),
        size: 27_725_820,
        sha256: "d8905ace0685b369a556fa16a517b3b4936eaf1bc50df801f40e886eaabe9346".into(),
        url: "https://github.com/ggml-org/llama.cpp/releases/download/b13528/llama-b13528-bin-win-cpu-x64.zip".into(),
        mirror_url: "https://gh-proxy.com/https://github.com/ggml-org/llama.cpp/releases/download/b13528/llama-b13528-bin-win-cpu-x64.zip".into(),
        size_label: "约 28 MB".into(),
    }
}

fn load_manifest() -> LocalModelManifest {
    let Ok(path) = std::env::var("YANBAN_LOCAL_MODEL_MANIFEST") else { return default_manifest() };
    let Ok(bytes) = fs::read(path) else { return default_manifest() };
    serde_json::from_slice::<LocalModelManifest>(&bytes).unwrap_or_else(|_| default_manifest())
}

fn load_engine_manifest() -> EngineSpec {
    let Ok(path) = std::env::var("YANBAN_LLAMA_ENGINE_MANIFEST") else { return default_engine() };
    let Ok(bytes) = fs::read(path) else { return default_engine() };
    if let Ok(manifest) = serde_json::from_slice::<LocalEngineManifest>(&bytes) {
        return manifest.engine;
    }
    serde_json::from_slice::<EngineSpec>(&bytes).unwrap_or_else(|_| default_engine())
}

fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis().min(u64::MAX as u128) as u64
}

fn sha256_file(path: &Path) -> Result<String, String> {
    let mut file = fs::File::open(path).map_err(|_| "无法读取模型文件")?;
    let mut hasher = Sha256::new();
    let mut buffer = vec![0u8; 1024 * 1024];
    loop {
        let read = file.read(&mut buffer).map_err(|_| "读取模型文件失败")?;
        if read == 0 { break; }
        hasher.update(&buffer[..read]);
    }
    Ok(hasher.finalize().iter().map(|byte| format!("{byte:02x}")).collect())
}

fn valid_sha(value: &str) -> bool {
    value.len() == 64 && value.bytes().all(|byte| byte.is_ascii_hexdigit())
}

fn percent(received: u64, total: u64) -> u8 {
    if total == 0 { return 0; }
    ((received.min(total) as u128 * 100 / total as u128) as u8).min(100)
}

fn find_in_path(name: &str) -> Option<PathBuf> {
    let path = std::env::var_os("PATH")?;
    std::env::split_paths(&path).map(|directory| directory.join(name)).find(|candidate| candidate.is_file())
}

fn find_engine_in(root: &Path) -> Option<PathBuf> {
    if let Ok(value) = std::env::var("YANBAN_LLAMA_SERVER") {
        let path = PathBuf::from(value);
        if path.is_file() { return Some(path); }
    }
    let runtime = root.join("runtime");
    let mut candidates = Vec::new();
    if let Ok(entries) = fs::read_dir(&runtime) {
        for entry in entries.flatten() {
            let directory = entry.path();
            if directory.is_dir() {
                candidates.push(directory.join("llama-server.exe"));
            }
        }
    }
    candidates.push(runtime.join("llama.cpp").join("llama-server.exe"));
    candidates.push(runtime.join("llama-server.exe"));
    if let Ok(exe) = std::env::current_exe() {
        if let Some(directory) = exe.parent() {
            candidates.push(directory.join("llama-server.exe"));
            candidates.push(directory.join("runtime").join("llama-server.exe"));
        }
    }
    candidates.push(PathBuf::from("llama-server.exe"));
    candidates.extend(find_in_path("llama-server.exe"));
    candidates.into_iter().find(|candidate| candidate.is_file())
}

fn find_named_file(root: &Path, name: &str) -> Option<PathBuf> {
    if let Ok(entries) = fs::read_dir(root) {
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_file() && path.file_name().and_then(|value| value.to_str()) == Some(name) {
                return Some(path);
            }
        }
    }
    if let Ok(entries) = fs::read_dir(root) {
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                if let Some(found) = find_named_file(&path, name) { return Some(found); }
            }
        }
    }
    None
}

fn extract_zip(zip_path: &Path, destination: &Path) -> Result<(), String> {
    let file = fs::File::open(zip_path).map_err(|_| "无法打开推理引擎安装包")?;
    let mut archive = zip::ZipArchive::new(file).map_err(|_| "推理引擎安装包格式无效")?;
    for index in 0..archive.len() {
        let mut entry = archive.by_index(index).map_err(|_| "读取推理引擎安装包失败")?;
        let Some(relative) = entry.enclosed_name() else { continue };
        let out_path = destination.join(relative);
        if entry.is_dir() {
            fs::create_dir_all(&out_path).map_err(|_| "创建推理引擎目录失败")?;
            continue;
        }
        if let Some(parent) = out_path.parent() {
            fs::create_dir_all(parent).map_err(|_| "创建推理引擎目录失败")?;
        }
        let mut out_file = fs::File::create(&out_path).map_err(|_| "写入推理引擎文件失败")?;
        std::io::copy(&mut entry, &mut out_file).map_err(|_| "解压推理引擎文件失败")?;
    }
    Ok(())
}

struct EngineRuntime {
    child: Option<Child>,
    port: u16,
    model_path: PathBuf,
    last_used: Instant,
    started_at: Instant,
}

impl Default for EngineRuntime {
    fn default() -> Self {
        Self { child: None, port: 0, model_path: PathBuf::new(), last_used: Instant::now(), started_at: Instant::now() }
    }
}

pub struct LocalModelManager {
    root: PathBuf,
    manifest: LocalModelManifest,
    engine_spec: EngineSpec,
    tier: Mutex<String>,
    phase: Mutex<Phase>,
    model_job: Mutex<Option<DownloadJob>>,
    engine_phase: Mutex<EnginePhase>,
    engine_job: Mutex<Option<DownloadJob>>,
    engine: Arc<Mutex<EngineRuntime>>,
    progress: Option<ProgressSink>,
    verified: Mutex<BTreeMap<String, String>>,
}

impl LocalModelManager {
    pub fn new(root: PathBuf, tier: String, progress: Option<ProgressSink>) -> Self {
        Self {
            root,
            manifest: load_manifest(),
            engine_spec: load_engine_manifest(),
            tier: Mutex::new(tier),
            phase: Mutex::new(Phase::Idle),
            model_job: Mutex::new(None),
            engine_phase: Mutex::new(EnginePhase::Idle),
            engine_job: Mutex::new(None),
            engine: Arc::new(Mutex::new(EngineRuntime::default())),
            progress,
            verified: Mutex::new(BTreeMap::new()),
        }
    }

    fn wait_model_job_exit(&self, timeout: Duration) -> Result<(), String> {
        let deadline = Instant::now() + timeout;
        loop {
            let finished = self.model_job.lock().map_err(|_| "下载状态锁不可用")?
                .as_ref().map(|job| job.handle.is_finished()).unwrap_or(true);
            if finished { return Ok(()); }
            if Instant::now() >= deadline { return Err("正在取消上一次下载，请稍后重试".into()); }
            std::thread::sleep(Duration::from_millis(50));
        }
    }

    fn wait_engine_job_exit(&self, timeout: Duration) -> Result<(), String> {
        let deadline = Instant::now() + timeout;
        loop {
            let finished = self.engine_job.lock().map_err(|_| "推理引擎下载状态锁不可用")?
                .as_ref().map(|job| job.handle.is_finished()).unwrap_or(true);
            if finished { return Ok(()); }
            if Instant::now() >= deadline { return Err("正在取消上一次推理引擎下载，请稍后重试".into()); }
            std::thread::sleep(Duration::from_millis(50));
        }
    }

    fn reap_model_job(&self) -> Result<(), String> {
        let mut slot = self.model_job.lock().map_err(|_| "下载状态锁不可用")?;
        if let Some(job) = slot.as_ref() {
            if !job.handle.is_finished() {
                if !job.cancel.load(Ordering::SeqCst) { return Err("本地预测模型正在下载".into()); }
                drop(slot);
                self.wait_model_job_exit(Duration::from_secs(10))?;
                slot = self.model_job.lock().map_err(|_| "下载状态锁不可用")?;
            }
        }
        if let Some(job) = slot.take() { let _ = job.handle.join(); }
        Ok(())
    }

    fn reap_engine_job(&self) -> Result<(), String> {
        let mut slot = self.engine_job.lock().map_err(|_| "推理引擎下载状态锁不可用")?;
        if let Some(job) = slot.as_ref() {
            if !job.handle.is_finished() {
                if !job.cancel.load(Ordering::SeqCst) { return Err("推理引擎正在下载".into()); }
                drop(slot);
                self.wait_engine_job_exit(Duration::from_secs(10))?;
                slot = self.engine_job.lock().map_err(|_| "推理引擎下载状态锁不可用")?;
            }
        }
        if let Some(job) = slot.take() { let _ = job.handle.join(); }
        Ok(())
    }

    pub fn current_tier(&self) -> String { self.tier_id() }

    fn tier_id(&self) -> String {
        self.tier.lock().map(|tier| tier.clone()).unwrap_or_else(|_| "2b".into())
    }

    fn spec(&self, tier: &str) -> Result<&TierSpec, String> {
        self.manifest.tiers.iter().find(|spec| spec.id == tier).ok_or_else(|| "本地预测模型档位无效".into())
    }

    pub fn tiers(&self) -> &[TierSpec] { &self.manifest.tiers }

    pub fn models_dir(&self) -> PathBuf { self.root.join("models") }

    pub fn model_path(&self, tier: &str) -> Result<PathBuf, String> {
        Ok(self.models_dir().join(&self.spec(tier)?.file_name))
    }

    fn part_path(&self, tier: &str) -> Result<PathBuf, String> {
        Ok(self.models_dir().join(format!("{}.part", self.spec(tier)?.file_name)))
    }

    fn verified_path(&self, tier: &str) -> Result<PathBuf, String> {
        Ok(self.models_dir().join(format!(".verified-{tier}.json")))
    }

    fn engine_dir(&self) -> PathBuf {
        self.root.join("runtime").join(format!("llama-{}", self.engine_spec.version))
    }

    fn engine_exe_path(&self) -> PathBuf { self.engine_dir().join("llama-server.exe") }

    fn engine_zip_path(&self) -> PathBuf {
        self.root.join("runtime").join(&self.engine_spec.file_name)
    }

    fn engine_part_path(&self) -> PathBuf {
        self.root.join("runtime").join(format!("{}.part", self.engine_spec.file_name))
    }

    fn engine_marker_path(&self) -> PathBuf { self.root.join("runtime").join(".verified-engine.json") }

    fn engine_installed(&self) -> bool {
        if !self.engine_exe_path().is_file() { return false; }
        let Ok(bytes) = fs::read(self.engine_marker_path()) else { return true };
        let Ok(value) = serde_json::from_slice::<serde_json::Value>(&bytes) else { return true };
        value["sha256"].as_str().is_some_and(|hash| hash.eq_ignore_ascii_case(&self.engine_spec.sha256))
            && value["version"].as_str() == Some(self.engine_spec.version.as_str())
    }

    fn write_engine_marker(&self) -> Result<(), String> {
        let value = serde_json::json!({
            "sha256": self.engine_spec.sha256.to_lowercase(),
            "version": self.engine_spec.version,
            "file": self.engine_spec.file_name,
            "size": self.engine_spec.size,
        });
        fs::create_dir_all(self.root.join("runtime")).map_err(|_| "无法创建推理引擎目录")?;
        fs::write(self.engine_marker_path(), serde_json::to_vec(&value).map_err(|_| "写入推理引擎校验缓存失败")?)
            .map_err(|_| "写入推理引擎校验缓存失败")?;
        Ok(())
    }

    pub fn engine_spec(&self) -> &EngineSpec { &self.engine_spec }

    pub fn engine_path(&self) -> Option<PathBuf> { find_engine_in(&self.root) }

    fn write_verified(&self, tier: &str, spec: &TierSpec) -> Result<(), String> {
        let path = self.verified_path(tier)?;
        let value = serde_json::json!({ "sha256": spec.sha256.to_lowercase(), "len": spec.size });
        fs::write(path, serde_json::to_vec(&value).map_err(|_| "写入模型校验缓存失败")?).map_err(|_| "写入模型校验缓存失败")?;
        if let Ok(mut cache) = self.verified.lock() { cache.insert(tier.to_string(), spec.sha256.to_lowercase()); }
        Ok(())
    }

    fn cache_matches(&self, tier: &str, spec: &TierSpec, path: &Path) -> bool {
        let Ok(bytes) = fs::read(self.verified_path(tier).unwrap_or_default()) else { return false };
        let Ok(value) = serde_json::from_slice::<serde_json::Value>(&bytes) else { return false };
        let declared = value["sha256"].as_str().unwrap_or("").to_lowercase();
        let len = value["len"].as_u64().unwrap_or(0);
        let actual_len = fs::metadata(path).map(|m| m.len()).unwrap_or(0);
        declared == spec.sha256.to_lowercase() && len == actual_len && actual_len == spec.size
    }

    fn ensure_verified(&self, tier: &str, spec: &TierSpec, path: &Path) -> Result<bool, String> {
        if !path.is_file() { return Ok(false); }
        if self.cache_matches(tier, spec, path) {
            if let Ok(mut cache) = self.verified.lock() { cache.insert(tier.to_string(), spec.sha256.to_lowercase()); }
            return Ok(true);
        }
        if !valid_sha(&spec.sha256) { return Ok(false); }
        let digest = sha256_file(path)?;
        if digest.eq_ignore_ascii_case(&spec.sha256) {
            self.write_verified(tier, spec)?;
            Ok(true)
        } else {
            Ok(false)
        }
    }

    pub fn status(&self) -> Result<LocalModelStatus, String> {
        let tier = self.tier_id();
        let spec = self.spec(&tier)?.clone();
        let path = self.model_path(&tier)?;
        let part = self.part_path(&tier)?;
        let downloaded = path.is_file();
        let partial = part.is_file();
        let verified = if downloaded { self.ensure_verified(&tier, &spec, &path).unwrap_or(false) } else { false };
        let phase = self.phase.lock().map(|phase| phase.clone()).unwrap_or(Phase::Idle);
        let mut state = if downloaded && verified { "downloaded" } else { "not_downloaded" };
        let mut received = fs::metadata(&path).map(|m| m.len()).unwrap_or(0);
        let mut total = spec.size;
        let mut error = String::new();
        let mut percent_value = percent(received, total);
        match phase {
            Phase::Downloading { tier: active, received: dl_received, total: dl_total } if active == tier => {
                state = "downloading";
                received = dl_received;
                total = dl_total;
                percent_value = percent(received, total);
            }
            Phase::Verifying { tier: active } if active == tier => {
                state = "verifying";
                received = spec.size;
                total = spec.size;
                percent_value = 100;
            }
            Phase::Failed { tier: active, reason } if active == tier => {
                state = "failed";
                error = reason;
            }
            _ => {}
        }
        if state == "not_downloaded" && partial {
            state = "partial";
            received = fs::metadata(&part).map(|m| m.len()).unwrap_or(0);
            total = spec.size;
            percent_value = percent(received, total);
        } else if state == "downloading" && partial {
            let part_len = fs::metadata(&part).map(|m| m.len()).unwrap_or(0);
            if part_len > received {
                received = part_len;
                total = spec.size;
                percent_value = percent(received, total);
            }
        }
        let engine = find_engine_in(&self.root);
        let engine_phase = self.engine_phase.lock().map(|phase| phase.clone()).unwrap_or(EnginePhase::Idle);
        let mut engine_state = if engine.is_some() { "installed" } else { "not_installed" };
        let mut engine_received = if self.engine_installed() { self.engine_spec.size } else { 0 };
        let mut engine_total = self.engine_spec.size;
        let mut engine_percent = percent(engine_received, engine_total);
        let mut engine_error = String::new();
        match engine_phase {
            EnginePhase::Downloading { received: dl_received, total: dl_total } => {
                engine_state = "downloading";
                engine_received = dl_received;
                engine_total = dl_total;
                engine_percent = percent(engine_received, engine_total);
            }
            EnginePhase::Verifying => {
                engine_state = "verifying";
                engine_percent = 100;
            }
            EnginePhase::Extracting => {
                engine_state = "extracting";
                engine_percent = 100;
            }
            EnginePhase::Failed { reason } => {
                if engine.is_none() { engine_state = "failed"; }
                engine_error = reason;
            }
            EnginePhase::Idle => {}
        }
        if engine.is_none() && engine_state == "not_installed" && self.engine_part_path().is_file() {
            engine_state = "partial";
            engine_received = fs::metadata(self.engine_part_path()).map(|meta| meta.len()).unwrap_or(0);
            engine_total = self.engine_spec.size;
            engine_percent = percent(engine_received, engine_total);
        } else if engine_state == "downloading" {
            let part_len = fs::metadata(self.engine_part_path()).map(|meta| meta.len()).unwrap_or(0);
            if part_len > engine_received {
                engine_received = part_len;
                engine_total = self.engine_spec.size;
                engine_percent = percent(engine_received, engine_total);
            }
        }
        let engine_detail = if let Some(path) = &engine {
            format!("llama.cpp {} · {}", self.engine_spec.version, path.display())
        } else {
            match engine_state {
                "downloading" => format!("正在下载 llama.cpp {}（{}）… {}%", self.engine_spec.version, self.engine_spec.size_label, engine_percent),
                "verifying" => format!("正在校验 llama.cpp {} 安装包…", self.engine_spec.version),
                "extracting" => format!("正在解压 llama.cpp {}…", self.engine_spec.version),
                "partial" => format!("已有 {}% 的 llama.cpp 下载，点击继续断点续传", engine_percent),
                "failed" => format!("llama.cpp 推理引擎下载失败：{engine_error}"),
                _ => format!("未安装 llama.cpp 推理引擎（{}），下载模型时自动安装", self.engine_spec.size_label),
            }
        };
        let engine_path = engine.as_ref().map(|path| path.to_string_lossy().to_string()).unwrap_or_default();
        let tiers = self.manifest.tiers.iter().map(|item| {
            let item_path = self.models_dir().join(&item.file_name);
            LocalModelTierView {
                id: item.id.clone(),
                label: item.label.clone(),
                size_bytes: item.size,
                size_label: if item.size_label.is_empty() { format!("{:.0} MB", item.size as f64 / 1_000_000.0) } else { item.size_label.clone() },
                downloaded: item_path.is_file() && self.ensure_verified(&item.id, item, &item_path).unwrap_or(false),
            }
        }).collect();
        Ok(LocalModelStatus {
            tier: tier.clone(),
            tier_label: spec.label.clone(),
            state: state.into(),
            downloaded: downloaded && verified,
            ready: downloaded && verified && engine.is_some(),
            verified,
            percent: percent_value,
            downloaded_bytes: received,
            total_bytes: total,
            size_label: if spec.size_label.is_empty() { format!("{:.0} MB", spec.size as f64 / 1_000_000.0) } else { spec.size_label.clone() },
            path: path.display().to_string(),
            sha256: spec.sha256.clone(),
            error,
            engine_available: engine.is_some(),
            engine_detail,
            engine_state: engine_state.into(),
            engine_version: self.engine_spec.version.clone(),
            engine_file_name: self.engine_spec.file_name.clone(),
            engine_size_bytes: self.engine_spec.size,
            engine_size_label: self.engine_spec.size_label.clone(),
            engine_percent,
            engine_downloaded_bytes: engine_received,
            engine_total_bytes: engine_total,
            engine_error,
            engine_path,
            tiers,
        })
    }

    pub fn set_tier(&self, tier: &str) -> Result<LocalModelStatus, String> {
        self.spec(tier)?;
        if matches!(*self.phase.lock().map_err(|_| "下载状态锁不可用")?, Phase::Downloading { .. } | Phase::Verifying { .. }) {
            return Err("模型正在下载或校验，请先取消或等待完成后再切换档位".into());
        }
        *self.tier.lock().map_err(|_| "模型档位锁不可用")? = tier.to_string();
        self.status()
    }

    fn emit(&self, target: &str, tier: &str, state: &str, received: u64, total: u64, error: &str) {
        if let Some(sink) = &self.progress {
            sink(LocalModelProgress { target: target.into(), tier: tier.into(), state: state.into(), received_bytes: received, total_bytes: total, percent: percent(received, total), error: error.into() });
        }
    }

    pub fn start_download(self: &Arc<Self>, tier: &str) -> Result<LocalModelStatus, String> {
        let spec = self.spec(tier)?.clone();
        if !valid_sha(&spec.sha256) {
            return Err("本地模型清单缺少有效 SHA256，已拒绝下载（安全要求）".into());
        }
        let existing = self.model_path(tier)?;
        if existing.is_file() && self.ensure_verified(tier, &spec, &existing)? {
            return self.status();
        }
        self.reap_model_job()?;
        let part = self.part_path(tier)?;
        let resume_bytes = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0).min(spec.size);
        {
            let mut phase = self.phase.lock().map_err(|_| "下载状态锁不可用")?;
            if matches!(*phase, Phase::Downloading { .. } | Phase::Verifying { .. }) {
                return Err("本地预测模型正在下载或校验".into());
            }
            *phase = Phase::Downloading { tier: tier.into(), received: resume_bytes, total: spec.size };
        }
        let cancel = Arc::new(AtomicBool::new(false));
        let manager = self.clone();
        let tier = tier.to_string();
        let worker_cancel = cancel.clone();
        let handle = std::thread::spawn(move || {
            let result = manager.download_worker(&tier, &spec, &worker_cancel);
            match result {
                Ok(()) => {
                    if let Ok(mut phase) = manager.phase.lock() { *phase = Phase::Idle; }
                    manager.emit("model", &tier, "downloaded", spec.size, spec.size, "");
                    let _ = manager.warm_engine();
                }
                Err(error) => {
                    let cancelled = worker_cancel.load(Ordering::SeqCst) || error == "已取消下载";
                    if let Ok(mut phase) = manager.phase.lock() {
                        if cancelled { *phase = Phase::Idle; } else { *phase = Phase::Failed { tier: tier.clone(), reason: error.clone() }; }
                    }
                    let part_len = manager.part_path(&tier).ok().and_then(|path| fs::metadata(path).ok()).map(|meta| meta.len()).unwrap_or(0).min(spec.size);
                    manager.emit("model", &tier, if cancelled { "cancelled" } else { "failed" }, part_len, spec.size, &if cancelled { String::new() } else { error });
                }
            }
        });
        *self.model_job.lock().map_err(|_| "下载状态锁不可用")? = Some(DownloadJob { cancel, handle });
        self.status()
    }

    fn download_worker(&self, tier: &str, spec: &TierSpec, cancel: &AtomicBool) -> Result<(), String> {
        let dir = self.models_dir();
        fs::create_dir_all(&dir).map_err(|_| "无法创建模型目录")?;
        if let Ok(available) = fs2::available_space(&self.root) {
            let needed = spec.size.saturating_add(64 * 1024 * 1024);
            if available < needed {
                return Err(format!("磁盘空间不足：需要 {}，可用 {}", human_size(needed), human_size(available)));
            }
        }
        let part = self.part_path(tier)?;
        let final_path = self.model_path(tier)?;
        let client = build_download_client(Duration::from_secs(60 * 60))?;
        let mut urls = vec![spec.url.clone()];
        if !spec.mirror_url.is_empty() && spec.mirror_url != spec.url {
            urls.push(spec.mirror_url.clone());
        }
        let mut last_error = String::from("下载未开始");
        for attempt in 0..MAX_DOWNLOAD_ATTEMPTS {
            if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
            for url in &urls {
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                let transfer = self.download_once(&client, url, spec, &part, cancel);
                if let Err(error) = transfer {
                    last_error = error;
                    if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                    let len = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
                    if len > spec.size { let _ = fs::remove_file(&part); }
                    continue;
                }
                let len = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
                if len != spec.size {
                    let _ = fs::remove_file(&part);
                    last_error = format!("下载大小不符：期望 {} 实际 {}", spec.size, len);
                    continue;
                }
                if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Verifying { tier: tier.into() }; }
                self.emit("model", tier, "verifying", spec.size, spec.size, "");
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                let digest = match sha256_file(&part) {
                    Ok(digest) => digest,
                    Err(error) => { last_error = error; continue; }
                };
                if !digest.eq_ignore_ascii_case(&spec.sha256) {
                    let _ = fs::remove_file(&part);
                    last_error = "SHA256 校验失败，已删除残包并自动重试".into();
                    continue;
                }
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                fs::rename(&part, &final_path).map_err(|_| "提交模型文件失败")?;
                self.write_verified(tier, spec)?;
                return Ok(());
            }
            if attempt + 1 < MAX_DOWNLOAD_ATTEMPTS { std::thread::sleep(Duration::from_millis(400 * (attempt as u64 + 1))); }
        }
        Err(last_error)
    }

    fn download_once(&self, client: &reqwest::blocking::Client, url: &str, spec: &TierSpec, part: &Path, cancel: &AtomicBool) -> Result<(), String> {
        let mut existing = fs::metadata(part).map(|meta| meta.len()).unwrap_or(0);
        if existing > spec.size {
            let _ = fs::remove_file(part);
            existing = 0;
        }
        if existing == spec.size { return Ok(()); }
        let mut request = client.get(url);
        if existing > 0 {
            request = request.header(reqwest::header::RANGE, format!("bytes={existing}-"));
        }
        let mut response = request.send().map_err(|error| format!("下载失败：{error}"))?;
        let status = response.status();
        if status == reqwest::StatusCode::RANGE_NOT_SATISFIABLE {
            let _ = fs::remove_file(part);
            return Err("服务器拒绝断点续传，已清除残包并将从头重试".into());
        }
        if !status.is_success() {
            return Err(format!("下载失败：HTTP {}", status.as_u16()));
        }
        if let Some(content_type) = response.headers().get(reqwest::header::CONTENT_TYPE).and_then(|value| value.to_str().ok()) {
            let content_type = content_type.to_ascii_lowercase();
            if content_type.starts_with("text/") || content_type.contains("html") || content_type.contains("json") {
                return Err("模型下载源返回了网页/错误内容，已拒绝写入".into());
            }
        }
        let append;
        if status == reqwest::StatusCode::PARTIAL_CONTENT {
            let content_range = response.headers().get(reqwest::header::CONTENT_RANGE)
                .and_then(|value| value.to_str().ok())
                .ok_or_else(|| "断点续传响应缺少 Content-Range，已中止本次下载".to_string())?;
            let (start, end, total) = parse_content_range(content_range)
                .ok_or_else(|| format!("断点续传响应 Content-Range 无效：{content_range}"))?;
            if start != existing {
                return Err(format!("断点续传偏移不符：期望从 {existing} 开始，服务器返回 {start}"));
            }
            if total != spec.size {
                return Err(format!("下载源文件大小已变化：期望 {} 实际 {}", spec.size, total));
            }
            if end < start || end >= spec.size {
                return Err(format!("断点续传范围异常：{start}-{end}/{total}"));
            }
            append = existing > 0;
        } else if status == reqwest::StatusCode::OK {
            append = false;
        } else {
            return Err(format!("下载失败：HTTP {}", status.as_u16()));
        }
        if let Some(length) = response.content_length() {
            let expected = spec.size.saturating_sub(if append { existing } else { 0 });
            if length != expected { return Err(format!("下载内容大小不符：期望 {expected} 实际 {length}")); }
        }
        let mut file = fs::OpenOptions::new().create(true).write(true).append(append).truncate(!append).open(part).map_err(|_| "无法写入模型临时文件")?;
        let mut written = if append { existing } else { 0 };
        let mut buffer = [0u8; DOWNLOAD_CHUNK];
        let mut last_emit = Instant::now();
        loop {
            if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
            let read = response.read(&mut buffer).map_err(|error| format!("读取下载数据中断：{error}"))?;
            if read == 0 { break; }
            let next = written.checked_add(read as u64).ok_or_else(|| "下载字节计数溢出".to_string())?;
            if next > spec.size {
                drop(file);
                let _ = fs::remove_file(part);
                return Err(format!("下载内容超过声明大小（上限 {} 字节），已删除残包", spec.size));
            }
            file.write_all(&buffer[..read]).map_err(|_| "写入模型文件失败")?;
            written = next;
            if last_emit.elapsed() >= Duration::from_millis(200) {
                if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Downloading { tier: spec.id.clone(), received: written, total: spec.size }; }
                self.emit("model", &spec.id, "downloading", written, spec.size, "");
                last_emit = Instant::now();
            }
        }
        if written != spec.size { return Err(format!("下载未完成：{written}/{} 字节", spec.size)); }
        Ok(())
    }

    pub fn start_engine_download(self: &Arc<Self>) -> Result<LocalModelStatus, String> {
        if find_engine_in(&self.root).is_some() {
            return self.status();
        }
        let spec = self.engine_spec.clone();
        if !valid_sha(&spec.sha256) {
            return Err("推理引擎清单缺少有效 SHA256，已拒绝下载（安全要求）".into());
        }
        self.reap_engine_job()?;
        let part = self.engine_part_path();
        let resume_bytes = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0).min(spec.size);
        {
            let mut phase = self.engine_phase.lock().map_err(|_| "推理引擎下载状态锁不可用")?;
            if matches!(*phase, EnginePhase::Downloading { .. } | EnginePhase::Verifying | EnginePhase::Extracting) {
                return self.status();
            }
            *phase = EnginePhase::Downloading { received: resume_bytes, total: spec.size };
        }
        let cancel = Arc::new(AtomicBool::new(false));
        let manager = self.clone();
        let worker_cancel = cancel.clone();
        let handle = std::thread::spawn(move || {
            let result = manager.engine_download_worker(&spec, &worker_cancel);
            match result {
                Ok(()) => {
                    if let Ok(mut phase) = manager.engine_phase.lock() { *phase = EnginePhase::Idle; }
                    manager.emit("engine", "engine", "downloaded", spec.size, spec.size, "");
                    let _ = manager.warm_engine();
                }
                Err(error) => {
                    let cancelled = worker_cancel.load(Ordering::SeqCst) || error == "已取消下载";
                    if let Ok(mut phase) = manager.engine_phase.lock() {
                        if cancelled { *phase = EnginePhase::Idle; } else { *phase = EnginePhase::Failed { reason: error.clone() }; }
                    }
                    let part_len = fs::metadata(manager.engine_part_path()).map(|meta| meta.len()).unwrap_or(0).min(spec.size);
                    manager.emit("engine", "engine", if cancelled { "cancelled" } else { "failed" }, part_len, spec.size, &if cancelled { String::new() } else { error });
                }
            }
        });
        *self.engine_job.lock().map_err(|_| "推理引擎下载状态锁不可用")? = Some(DownloadJob { cancel, handle });
        self.status()
    }

    fn engine_download_worker(&self, spec: &EngineSpec, cancel: &AtomicBool) -> Result<(), String> {
        let runtime = self.root.join("runtime");
        fs::create_dir_all(&runtime).map_err(|_| "无法创建推理引擎目录")?;
        if let Ok(available) = fs2::available_space(&self.root) {
            let needed = spec.size.saturating_mul(3).saturating_add(64 * 1024 * 1024);
            if available < needed {
                return Err(format!("磁盘空间不足：需要 {}，可用 {}", human_size(needed), human_size(available)));
            }
        }
        let part = self.engine_part_path();
        let zip_path = self.engine_zip_path();
        let client = build_download_client(Duration::from_secs(30 * 60))?;
        let mut urls = vec![spec.url.clone()];
        if !spec.mirror_url.is_empty() && spec.mirror_url != spec.url {
            urls.push(spec.mirror_url.clone());
        }
        let mut last_error = String::from("下载未开始");
        for attempt in 0..MAX_DOWNLOAD_ATTEMPTS {
            if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
            for url in &urls {
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                let transfer = self.download_engine_once(&client, url, spec, &part, cancel);
                if let Err(error) = transfer {
                    last_error = error;
                    if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                    let len = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
                    if len > spec.size { let _ = fs::remove_file(&part); }
                    continue;
                }
                let len = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
                if len != spec.size {
                    let _ = fs::remove_file(&part);
                    last_error = format!("推理引擎下载大小不符：期望 {} 实际 {}", spec.size, len);
                    continue;
                }
                if let Ok(mut phase) = self.engine_phase.lock() { *phase = EnginePhase::Verifying; }
                self.emit("engine", "engine", "verifying", spec.size, spec.size, "");
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                let digest = match sha256_file(&part) {
                    Ok(digest) => digest,
                    Err(error) => { last_error = error; continue; }
                };
                if !digest.eq_ignore_ascii_case(&spec.sha256) {
                    let _ = fs::remove_file(&part);
                    last_error = "推理引擎 SHA256 校验失败，已删除残包并自动重试".into();
                    continue;
                }
                if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
                if zip_path.exists() { let _ = fs::remove_file(&zip_path); }
                fs::rename(&part, &zip_path).map_err(|_| "提交推理引擎安装包失败")?;
                if let Ok(mut phase) = self.engine_phase.lock() { *phase = EnginePhase::Extracting; }
                self.emit("engine", "engine", "extracting", spec.size, spec.size, "");
                let temp_dir = runtime.join(format!(".llama-{}-extracting", spec.version));
                if temp_dir.exists() { fs::remove_dir_all(&temp_dir).map_err(|_| "清理推理引擎临时目录失败")?; }
                fs::create_dir_all(&temp_dir).map_err(|_| "创建推理引擎临时目录失败")?;
                extract_zip(&zip_path, &temp_dir)?;
                if find_named_file(&temp_dir, "llama-server.exe").is_none() {
                    let _ = fs::remove_dir_all(&temp_dir);
                    let _ = fs::remove_file(&zip_path);
                    return Err("推理引擎安装包结构异常（缺少 llama-server.exe）".into());
                }
                let final_dir = self.engine_dir();
                if final_dir.exists() { fs::remove_dir_all(&final_dir).map_err(|_| "清理旧推理引擎目录失败")?; }
                fs::rename(&temp_dir, &final_dir).map_err(|_| "安装推理引擎失败")?;
                self.write_engine_marker()?;
                let _ = fs::remove_file(&zip_path);
                return Ok(());
            }
            if attempt + 1 < MAX_DOWNLOAD_ATTEMPTS { std::thread::sleep(Duration::from_millis(400 * (attempt as u64 + 1))); }
        }
        Err(last_error)
    }

    fn download_engine_once(&self, client: &reqwest::blocking::Client, url: &str, spec: &EngineSpec, part: &Path, cancel: &AtomicBool) -> Result<(), String> {
        let mut existing = fs::metadata(part).map(|meta| meta.len()).unwrap_or(0);
        if existing > spec.size {
            let _ = fs::remove_file(part);
            existing = 0;
        }
        if existing == spec.size { return Ok(()); }
        let mut request = client.get(url);
        if existing > 0 {
            request = request.header(reqwest::header::RANGE, format!("bytes={existing}-"));
        }
        let mut response = request.send().map_err(|error| format!("推理引擎下载失败：{error}"))?;
        let status = response.status();
        if status == reqwest::StatusCode::RANGE_NOT_SATISFIABLE {
            let _ = fs::remove_file(part);
            return Err("服务器拒绝推理引擎断点续传，已清除残包并将从头重试".into());
        }
        if !status.is_success() {
            return Err(format!("推理引擎下载失败：HTTP {}", status.as_u16()));
        }
        if let Some(content_type) = response.headers().get(reqwest::header::CONTENT_TYPE).and_then(|value| value.to_str().ok()) {
            let content_type = content_type.to_ascii_lowercase();
            if content_type.starts_with("text/") || content_type.contains("html") || content_type.contains("json") {
                return Err("推理引擎下载源返回了网页/错误内容，已拒绝写入".into());
            }
        }
        let append;
        if status == reqwest::StatusCode::PARTIAL_CONTENT {
            let content_range = response.headers().get(reqwest::header::CONTENT_RANGE)
                .and_then(|value| value.to_str().ok())
                .ok_or_else(|| "推理引擎断点续传响应缺少 Content-Range，已中止本次下载".to_string())?;
            let (start, end, total) = parse_content_range(content_range)
                .ok_or_else(|| format!("推理引擎断点续传响应 Content-Range 无效：{content_range}"))?;
            if start != existing {
                return Err(format!("推理引擎断点续传偏移不符：期望从 {existing} 开始，服务器返回 {start}"));
            }
            if total != spec.size {
                return Err(format!("推理引擎源文件大小已变化：期望 {} 实际 {}", spec.size, total));
            }
            if end < start || end >= spec.size {
                return Err(format!("推理引擎断点续传范围异常：{start}-{end}/{total}"));
            }
            append = existing > 0;
        } else if status == reqwest::StatusCode::OK {
            append = false;
        } else {
            return Err(format!("推理引擎下载失败：HTTP {}", status.as_u16()));
        }
        if let Some(length) = response.content_length() {
            let expected = spec.size.saturating_sub(if append { existing } else { 0 });
            if length != expected { return Err(format!("推理引擎下载内容大小不符：期望 {expected} 实际 {length}")); }
        }
        let mut file = fs::OpenOptions::new().create(true).write(true).append(append).truncate(!append).open(part).map_err(|_| "无法写入推理引擎临时文件")?;
        let mut written = if append { existing } else { 0 };
        let mut buffer = [0u8; DOWNLOAD_CHUNK];
        let mut last_emit = Instant::now();
        loop {
            if cancel.load(Ordering::SeqCst) { return Err("已取消下载".into()); }
            let read = response.read(&mut buffer).map_err(|error| format!("读取推理引擎下载数据中断：{error}"))?;
            if read == 0 { break; }
            let next = written.checked_add(read as u64).ok_or_else(|| "推理引擎下载字节计数溢出".to_string())?;
            if next > spec.size {
                drop(file);
                let _ = fs::remove_file(part);
                return Err(format!("推理引擎下载内容超过声明大小（上限 {} 字节），已删除残包", spec.size));
            }
            file.write_all(&buffer[..read]).map_err(|_| "写入推理引擎文件失败")?;
            written = next;
            if last_emit.elapsed() >= Duration::from_millis(200) {
                if let Ok(mut phase) = self.engine_phase.lock() { *phase = EnginePhase::Downloading { received: written, total: spec.size }; }
                self.emit("engine", "engine", "downloading", written, spec.size, "");
                last_emit = Instant::now();
            }
        }
        if written != spec.size { return Err(format!("推理引擎下载未完成：{written}/{} 字节", spec.size)); }
        Ok(())
    }

    pub fn cancel(&self) -> Result<LocalModelStatus, String> {
        self.request_model_cancel();
        let _ = self.wait_model_job_exit(Duration::from_secs(5));
        self.request_engine_cancel();
        let _ = self.wait_engine_job_exit(Duration::from_secs(5));
        self.status()
    }

    pub fn cancel_engine(&self) -> Result<LocalModelStatus, String> {
        self.request_engine_cancel();
        let _ = self.wait_engine_job_exit(Duration::from_secs(5));
        self.status()
    }

    fn request_model_cancel(&self) {
        if let Ok(slot) = self.model_job.lock() {
            if let Some(job) = slot.as_ref() { job.cancel.store(true, Ordering::SeqCst); }
        }
    }

    fn request_engine_cancel(&self) {
        if let Ok(slot) = self.engine_job.lock() {
            if let Some(job) = slot.as_ref() { job.cancel.store(true, Ordering::SeqCst); }
        }
    }

    pub fn delete(&self, tier: &str) -> Result<LocalModelStatus, String> {
        let spec = self.spec(tier)?;
        self.request_model_cancel();
        self.wait_model_job_exit(Duration::from_secs(30))?;
        if let Ok(mut slot) = self.model_job.lock() {
            if let Some(job) = slot.take() { let _ = job.handle.join(); }
        }
        // Stop the engine if it is holding this model file.
        if let Ok(mut runtime) = self.engine.lock() {
            if runtime.model_path == self.model_path(tier)? {
                if let Some(mut child) = runtime.child.take() { let _ = child.kill(); let _ = child.wait(); }
            }
        }
        for path in [self.model_path(tier)?, self.part_path(tier)?, self.verified_path(tier)?] {
            if path.exists() { fs::remove_file(path).map_err(|_| "删除模型文件失败")?; }
        }
        if let Ok(mut cache) = self.verified.lock() { cache.remove(tier); }
        if let Ok(mut phase) = self.phase.lock() { *phase = Phase::Idle; }
        let _ = spec;
        self.status()
    }

    pub fn delete_engine(&self) -> Result<LocalModelStatus, String> {
        self.request_engine_cancel();
        self.wait_engine_job_exit(Duration::from_secs(30))?;
        if let Ok(mut slot) = self.engine_job.lock() {
            if let Some(job) = slot.take() { let _ = job.handle.join(); }
        }
        let engine_dir = self.engine_dir();
        if let Ok(mut runtime) = self.engine.lock() {
            if let Some(mut child) = runtime.child.take() { let _ = child.kill(); let _ = child.wait(); }
            runtime.model_path = PathBuf::new();
        }
        for path in [engine_dir, self.engine_zip_path(), self.engine_part_path()] {
            if path.is_dir() { fs::remove_dir_all(&path).map_err(|_| "删除推理引擎目录失败")?; }
            else if path.is_file() { fs::remove_file(&path).map_err(|_| "删除推理引擎文件失败")?; }
        }
        let _ = fs::remove_file(self.engine_marker_path());
        if let Ok(mut phase) = self.engine_phase.lock() { *phase = EnginePhase::Idle; }
        self.status()
    }

    pub fn spawn_idle_monitor(self: &Arc<Self>) {
        let manager = self.clone();
        std::thread::spawn(move || loop {
            std::thread::sleep(Duration::from_secs(10));
            let should_stop = {
                let Ok(mut runtime) = manager.engine.lock() else { continue };
                match runtime.child.as_mut() {
                    Some(child) => match child.try_wait() {
                        Ok(Some(_)) => { runtime.child = None; false }
                        Ok(None) => runtime.last_used.elapsed() >= Duration::from_secs(ENGINE_IDLE_SECS),
                        Err(_) => false,
                    },
                    None => false,
                }
            };
            if should_stop {
                if let Ok(mut runtime) = manager.engine.lock() {
                    if let Some(mut child) = runtime.child.take() { let _ = child.kill(); let _ = child.wait(); }
                }
            }
        });
    }

    pub fn warm_engine(&self) -> Result<(), String> {
        let tier = self.tier_id();
        let spec = self.spec(&tier)?.clone();
        let path = self.model_path(&tier)?;
        if !path.is_file() { return Err("本地预测模型未下载".into()); }
        if !self.ensure_verified(&tier, &spec, &path)? { return Err("本地预测模型未通过校验，已拒绝启用".into()); }
        self.ensure_engine(&path).map(|_| ())
    }

    fn ensure_engine(&self, model_path: &Path) -> Result<u16, String> {
        let engine_path = find_engine_in(&self.root).ok_or_else(|| "本地推理引擎 llama.cpp（llama-server.exe）未安装，无法生成推荐".to_string())?;
        let mut runtime = self.engine.lock().map_err(|_| "本地推理引擎锁不可用")?;
        if let Some(child) = runtime.child.as_mut() {
            match child.try_wait() {
                Ok(None) if runtime.model_path == model_path => {
                    runtime.last_used = Instant::now();
                    return Ok(runtime.port);
                }
                _ => {
                    if let Some(mut child) = runtime.child.take() { let _ = child.kill(); let _ = child.wait(); }
                }
            }
        }
        let listener = std::net::TcpListener::bind("127.0.0.1:0").map_err(|_| "无法为本地推理服务分配端口")?;
        let port = listener.local_addr().map_err(|_| "无法读取本地推理端口")?.port();
        drop(listener);
        let mut command = Command::new(&engine_path);
        command
            .arg("-m").arg(model_path)
            .arg("--host").arg("127.0.0.1")
            .arg("--port").arg(port.to_string())
            .arg("-c").arg("2048")
            .arg("-t").arg("8")
            .arg("-fa").arg("on")
            .arg("--jinja")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            command.creation_flags(0x08000000);
        }
        let child = command.spawn().map_err(|error| format!("启动本地推理引擎失败：{error}"))?;
        runtime.child = Some(child);
        runtime.port = port;
        runtime.model_path = model_path.to_path_buf();
        runtime.started_at = Instant::now();
        runtime.last_used = Instant::now();
        let client = reqwest::blocking::Client::builder().timeout(Duration::from_millis(500)).build().map_err(|_| "无法创建本地推理客户端")?;
        let health = format!("http://127.0.0.1:{port}/health");
        let mut healthy = false;
        for _ in 0..120 {
            if let Ok(response) = client.get(&health).send() {
                if response.status().is_success() { healthy = true; break; }
            }
            std::thread::sleep(Duration::from_millis(100));
        }
        if !healthy {
            if let Some(mut child) = runtime.child.take() { let _ = child.kill(); let _ = child.wait(); }
            return Err("本地推理引擎启动超时（llama-server 健康检查未通过）".into());
        }
        if let Ok(warm_client) = reqwest::blocking::Client::builder().timeout(Duration::from_secs(15)).build() {
            let _ = warm_client
                .post(format!("http://127.0.0.1:{port}/completion"))
                .json(&serde_json::json!({ "prompt": "你好", "n_predict": 4, "temperature": 0.2, "stop": ["\n"] }))
                .send();
        }
        Ok(port)
    }

    /// Run one prediction through the local llama.cpp server. The caller should
    /// enforce the 1.5s product timeout; this method also bounds the request.
    pub fn predict(&self, prompt: &str) -> Result<String, String> {
        let tier = self.tier_id();
        let spec = self.spec(&tier)?.clone();
        let path = self.model_path(&tier)?;
        if !path.is_file() { return Err("本地预测模型未下载".into()); }
        if !self.ensure_verified(&tier, &spec, &path)? { return Err("本地预测模型未通过校验，已拒绝启用".into()); }
        let port = self.ensure_engine(&path)?;
        // 产品默认 1.5 秒足够做本地推荐；验收/冒烟可用环境变量放宽，仍是真实生成。
        let timeout_ms = std::env::var("YANBAN_LOCAL_MODEL_PREDICT_TIMEOUT_MS").ok().and_then(|value| value.parse::<u64>().ok()).unwrap_or(1500).max(200);
        let n_predict = std::env::var("YANBAN_LOCAL_MODEL_N_PREDICT").ok().and_then(|value| value.parse::<u64>().ok()).unwrap_or(12).clamp(1, 256);
        let client = reqwest::blocking::Client::builder()
            .timeout(Duration::from_millis(timeout_ms))
            .build()
            .map_err(|_| "无法创建本地推理客户端")?;
        let response = client
            .post(format!("http://127.0.0.1:{port}/completion"))
            .json(&serde_json::json!({
                "prompt": prompt,
                "n_predict": n_predict,
                "temperature": 0.2,
                "top_p": 0.9,
                "stop": ["\n", "用户：", "研伴："]
            }))
            .send()
            .map_err(|error| if error.is_timeout() { "本地预测超时".to_string() } else { format!("本地预测失败：{error}") })?;
        if !response.status().is_success() {
            return Err(format!("本地预测失败：HTTP {}", response.status().as_u16()));
        }
        let value = response.json::<serde_json::Value>().map_err(|_| "本地预测返回内容无效")?;
        let content = value["content"].as_str()
            .or_else(|| value["choices"].get(0).and_then(|choice| choice["text"].as_str()))
            .ok_or_else(|| "本地预测没有返回文本".to_string())?;
        if let Ok(mut runtime) = self.engine.lock() { runtime.last_used = Instant::now(); }
        Ok(content.to_string())
    }
}

impl Drop for LocalModelManager {
    fn drop(&mut self) {
        if let Ok(mut runtime) = self.engine.lock() {
            if let Some(mut child) = runtime.child.take() {
                let _ = child.kill();
                let _ = child.wait();
            }
        }
    }
}

fn human_size(bytes: u64) -> String {
    if bytes >= 1_000_000_000 { format!("{:.1} GB", bytes as f64 / 1_000_000_000.0) }
    else if bytes >= 1_000_000 { format!("{:.0} MB", bytes as f64 / 1_000_000.0) }
    else { format!("{:.0} KB", bytes as f64 / 1_000.0) }
}

pub fn now_timestamp_ms() -> u64 { now_ms() }

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;
    use std::sync::atomic::{AtomicUsize, Ordering as AtomicOrdering};

    #[derive(Clone, Debug)]
    struct TestRequest {
        path: String,
        range: Option<String>,
    }

    #[derive(Clone)]
    struct TestResponse {
        status: u16,
        headers: Vec<(String, String)>,
        body: Vec<u8>,
        chunk_delay_ms: u64,
        chunked: bool,
    }

    struct TestServer {
        base: String,
        requests: Arc<Mutex<Vec<TestRequest>>>,
        stop: Arc<AtomicBool>,
        handle: Option<std::thread::JoinHandle<()>>,
    }

    impl TestServer {
        fn url(&self, path: &str) -> String { format!("{}{}", self.base, path) }
        fn requests(&self) -> Vec<TestRequest> { self.requests.lock().map(|list| list.clone()).unwrap_or_default() }
    }

    impl Drop for TestServer {
        fn drop(&mut self) {
            self.stop.store(true, Ordering::SeqCst);
            if let Some(handle) = self.handle.take() { let _ = handle.join(); }
        }
    }

    fn spawn_test_server<F>(handler: F) -> TestServer
    where
        F: Fn(TestRequest) -> TestResponse + Send + Sync + 'static,
    {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind test server");
        listener.set_nonblocking(true).expect("nonblocking listener");
        let address = listener.local_addr().expect("server addr");
        let base = format!("http://{address}");
        let requests = Arc::new(Mutex::new(Vec::new()));
        let stop = Arc::new(AtomicBool::new(false));
        let handler = Arc::new(handler);
        let requests_for_server = requests.clone();
        let stop_for_server = stop.clone();
        let handle = std::thread::spawn(move || {
            while !stop_for_server.load(Ordering::SeqCst) {
                match listener.accept() {
                    Ok((mut stream, _)) => {
                        let requests = requests_for_server.clone();
                        let handler = handler.clone();
                        std::thread::spawn(move || {
                            let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
                            let mut buffer = Vec::new();
                            let mut chunk = [0u8; 4096];
                            loop {
                                match stream.read(&mut chunk) {
                                    Ok(0) => break,
                                    Ok(read) => {
                                        buffer.extend_from_slice(&chunk[..read]);
                                        if buffer.windows(4).any(|window| window == b"\r\n\r\n") { break; }
                                    }
                                    Err(_) => break,
                                }
                            }
                            let text = String::from_utf8_lossy(&buffer);
                            let mut lines = text.split("\r\n");
                            let first = lines.next().unwrap_or("");
                            if first.trim().is_empty() { return; }
                            let path = first.split_whitespace().nth(1).unwrap_or("/").to_string();
                            let mut range = None;
                            for line in lines {
                                if let Some((name, value)) = line.split_once(':') {
                                    if name.eq_ignore_ascii_case("range") { range = Some(value.trim().to_string()); }
                                }
                            }
                            let request = TestRequest { path, range };
                            if let Ok(mut list) = requests.lock() { list.push(request.clone()); }
                            let response = handler(request);
                            let reason = match response.status { 200 => "OK", 206 => "Partial Content", 416 => "Range Not Satisfiable", _ => "Error" };
                            let mut head = format!("HTTP/1.1 {} {}\r\nConnection: close\r\n", response.status, reason);
                            if response.chunked {
                                head.push_str("Transfer-Encoding: chunked\r\n");
                            } else {
                                head.push_str(&format!("Content-Length: {}\r\n", response.body.len()));
                            }
                            for (name, value) in &response.headers { head.push_str(&format!("{name}: {value}\r\n")); }
                            head.push_str("\r\n");
                            if stream.write_all(head.as_bytes()).is_err() { return; }
                            if response.chunked {
                                for piece in response.body.chunks(32 * 1024) {
                                    if stream.write_all(format!("{:x}\r\n", piece.len()).as_bytes()).is_err() { return; }
                                    if stream.write_all(piece).is_err() { return; }
                                    if stream.write_all(b"\r\n").is_err() { return; }
                                    if response.chunk_delay_ms > 0 { std::thread::sleep(Duration::from_millis(response.chunk_delay_ms)); }
                                }
                                let _ = stream.write_all(b"0\r\n\r\n");
                            } else if response.chunk_delay_ms == 0 {
                                let _ = stream.write_all(&response.body);
                            } else {
                                for piece in response.body.chunks(32 * 1024) {
                                    if stream.write_all(piece).is_err() { return; }
                                    std::thread::sleep(Duration::from_millis(response.chunk_delay_ms));
                                }
                            }
                        });
                    }
                    Err(error) if error.kind() == std::io::ErrorKind::WouldBlock => std::thread::sleep(Duration::from_millis(5)),
                    Err(_) => break,
                }
            }
        });
        let _ = std::net::TcpStream::connect(address);
        std::thread::sleep(Duration::from_millis(20));
        TestServer { base, requests, stop, handle: Some(handle) }
    }

    fn test_payload(len: usize) -> Vec<u8> {
        (0..len).map(|index| ((index * 31 + 7) % 251) as u8).collect()
    }

    fn sha_hex(bytes: &[u8]) -> String {
        Sha256::digest(bytes).iter().map(|byte| format!("{byte:02x}")).collect()
    }

    fn request_start(request: &TestRequest) -> Option<u64> {
        let value = request.range.as_deref()?.strip_prefix("bytes=")?;
        value.split('-').next()?.parse::<u64>().ok()
    }

    fn range_response(body: Vec<u8>, start: usize, delay_ms: u64) -> TestResponse {
        let sliced = body.get(start..).unwrap_or(&[]).to_vec();
        let total = body.len();
        let mut headers = vec![("Content-Type".to_string(), "application/octet-stream".to_string()), ("Accept-Ranges".to_string(), "bytes".to_string())];
        if start > 0 {
            headers.push(("Content-Range".to_string(), format!("bytes {start}-{}/{total}", total.saturating_sub(1))));
        }
        TestResponse { status: if start > 0 { 206 } else { 200 }, headers, body: sliced, chunk_delay_ms: delay_ms, chunked: false }
    }

    fn test_manager(root: PathBuf, tiers: Vec<TierSpec>) -> Arc<LocalModelManager> {
        Arc::new(LocalModelManager {
            root,
            manifest: LocalModelManifest { tiers },
            engine_spec: default_engine(),
            tier: Mutex::new("test".into()),
            phase: Mutex::new(Phase::Idle),
            model_job: Mutex::new(None),
            engine_phase: Mutex::new(EnginePhase::Idle),
            engine_job: Mutex::new(None),
            engine: Arc::new(Mutex::new(EngineRuntime::default())),
            progress: None,
            verified: Mutex::new(BTreeMap::new()),
        })
    }

    fn temp_dir(label: &str) -> PathBuf {
        static COUNTER: AtomicUsize = AtomicUsize::new(0);
        let id = COUNTER.fetch_add(1, AtomicOrdering::SeqCst);
        let dir = std::env::temp_dir().join(format!("yanban-local-model-{label}-{}-{id}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn network_test_lock() -> std::sync::MutexGuard<'static, ()> {
        static LOCK: Mutex<()> = Mutex::new(());
        LOCK.lock().unwrap_or_else(|poisoned| poisoned.into_inner())
    }

    fn test_tier(url: String, mirror: String, size: u64, sha: String) -> TierSpec {
        TierSpec { id: "test".into(), label: "Test".into(), file_name: "test.gguf".into(), size, sha256: sha, url, mirror_url: mirror, size_label: "test".into() }
    }

    fn wait_downloaded(manager: &Arc<LocalModelManager>, timeout: Duration) -> LocalModelStatus {
        let started = Instant::now();
        loop {
            let status = manager.status().unwrap();
            if status.downloaded && status.state == "downloaded" { return status; }
            assert_ne!(status.state, "failed", "download failed: {}", status.error);
            assert!(started.elapsed() < timeout, "download timeout: {:?}", status);
            std::thread::sleep(Duration::from_millis(25));
        }
    }

    #[test]
    fn manifest_tiers_and_paths() {
        let dir = std::env::temp_dir().join(format!("yanban-local-model-{}", std::process::id()));
        let manager = LocalModelManager::new(dir, "2b".into(), None);
        assert_eq!(manager.model_path("2b").unwrap().file_name().unwrap(), "qwen3-1.7b-q8_0.gguf");
        assert_eq!(manager.model_path("0.8b").unwrap().file_name().unwrap(), "qwen3-0.6b-q8_0.gguf");
        assert_eq!(manager.tiers()[0].label, "Qwen3-1.7B");
        assert_eq!(manager.tiers()[1].label, "Qwen3-0.6B");
        assert_eq!(manager.tiers()[0].sha256.len(), 64);
        assert_eq!(manager.engine_spec().version, "b13528");
        assert!(manager.spec("unknown").is_err());
        let status = manager.status().unwrap();
        assert_eq!(status.tier, "2b");
        assert!(!status.downloaded);
        assert_eq!(status.state, "not_downloaded");
        assert_eq!(status.tiers.len(), 2);
    }

    #[test]
    fn sha_validation_and_percent() {
        assert!(valid_sha(&"a".repeat(64)));
        assert!(!valid_sha("abc"));
        assert_eq!(percent(50, 100), 50);
        assert_eq!(percent(100, 100), 100);
        assert_eq!(percent(1, 0), 0);
    }

    #[test]
    fn delete_removes_files() {
        let dir = std::env::temp_dir().join(format!("yanban-local-model-delete-{}", std::process::id()));
        fs::create_dir_all(dir.join("models")).unwrap();
        let file = dir.join("models").join("qwen3-1.7b-q8_0.gguf");
        fs::write(&file, b"x").unwrap();
        let manager = LocalModelManager::new(dir.clone(), "2b".into(), None);
        manager.delete("2b").unwrap();
        assert!(!file.exists());
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn resume_uses_validated_range_offset() {
        let _guard = network_test_lock();
        let payload = test_payload(1_000_000);
        let sha = sha_hex(&payload);
        let served = payload.clone();
        let server = spawn_test_server(move |request| {
            range_response(served.clone(), request_start(&request).unwrap_or(0) as usize, 0)
        });
        let dir = temp_dir("resume");
        let manager = test_manager(dir.clone(), vec![test_tier(server.url("/model.gguf"), String::new(), payload.len() as u64, sha.clone())]);
        let part = dir.join("models").join("test.gguf.part");
        fs::create_dir_all(part.parent().unwrap()).unwrap();
        fs::write(&part, &payload[..250_000]).unwrap();
        manager.start_download("test").unwrap();
        let status = wait_downloaded(&manager, Duration::from_secs(20));
        assert_eq!(status.downloaded_bytes, payload.len() as u64);
        let final_path = dir.join("models").join("test.gguf");
        assert_eq!(sha256_file(&final_path).unwrap(), sha);
        let ranged = server.requests().iter().filter_map(request_start).find(|start| *start == 250_000);
        assert!(ranged.is_some(), "expected a Range request starting at the retained offset: {:?}", server.requests());
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn full_response_to_range_request_truncates_and_restarts() {
        let _guard = network_test_lock();
        let payload = test_payload(900_000);
        let sha = sha_hex(&payload);
        let served = payload.clone();
        let server = spawn_test_server(move |_request| TestResponse {
            status: 200,
            headers: vec![("Content-Type".to_string(), "application/octet-stream".to_string())],
            body: served.clone(),
            chunk_delay_ms: 0,
            chunked: false,
        });
        let dir = temp_dir("full-response");
        let manager = test_manager(dir.clone(), vec![test_tier(server.url("/model.gguf"), String::new(), payload.len() as u64, sha.clone())]);
        let part = dir.join("models").join("test.gguf.part");
        fs::create_dir_all(part.parent().unwrap()).unwrap();
        fs::write(&part, vec![0xAA; 120_000]).unwrap();
        manager.start_download("test").unwrap();
        wait_downloaded(&manager, Duration::from_secs(20));
        let final_path = dir.join("models").join("test.gguf");
        assert_eq!(fs::metadata(&final_path).unwrap().len(), payload.len() as u64);
        assert_eq!(sha256_file(&final_path).unwrap(), sha);
        assert!(server.requests().iter().any(|request| request.range.is_some()), "expected the retained .part to trigger a Range request");
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn overlong_chunked_body_hits_hard_limit_and_clears_part() {
        let _guard = network_test_lock();
        let payload = test_payload(300_000);
        let sha = sha_hex(&payload);
        let mut served = payload.clone();
        served.extend(std::iter::repeat(0xAA).take(8 * 1024));
        let server = spawn_test_server(move |_request| TestResponse {
            status: 200,
            headers: vec![("Content-Type".to_string(), "application/octet-stream".to_string())],
            body: served.clone(),
            chunk_delay_ms: 0,
            chunked: true,
        });
        let dir = temp_dir("overrun");
        let spec = test_tier(server.url("/model.gguf"), String::new(), payload.len() as u64, sha);
        let manager = test_manager(dir.clone(), vec![spec.clone()]);
        let part = dir.join("models").join("test.gguf.part");
        fs::create_dir_all(part.parent().unwrap()).unwrap();
        let client = reqwest::blocking::Client::builder().timeout(Duration::from_secs(30)).no_proxy().build().unwrap();
        let mut error = String::new();
        for attempt in 0..5 {
            let _ = fs::remove_file(&part);
            match manager.download_once(&client, &spec.url, &spec, &part, &AtomicBool::new(false)) {
                Ok(()) => panic!("overlong body must not be accepted"),
                Err(value) if value.contains("error sending request") && attempt < 4 => {
                    error = value;
                    std::thread::sleep(Duration::from_millis(100));
                }
                Err(value) => { error = value; break; }
            }
        }
        assert!(error.contains("超过声明大小"), "unexpected error: {error}");
        assert!(!part.exists(), "overlong partial file must be removed");
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn cancel_then_restart_keeps_single_writer_and_resumes() {
        let _guard = network_test_lock();
        let payload = test_payload(2_000_000);
        let sha = sha_hex(&payload);
        let served = payload.clone();
        let server = spawn_test_server(move |request| {
            range_response(served.clone(), request_start(&request).unwrap_or(0) as usize, 8)
        });
        let dir = temp_dir("cancel-race");
        let manager = test_manager(dir.clone(), vec![test_tier(server.url("/model.gguf"), String::new(), payload.len() as u64, sha.clone())]);
        let part = dir.join("models").join("test.gguf.part");
        manager.start_download("test").unwrap();
        let wait_started = Instant::now();
        let mut before_cancel = manager.status().unwrap();
        while before_cancel.downloaded_bytes == 0 && wait_started.elapsed() < Duration::from_secs(5) {
            std::thread::sleep(Duration::from_millis(50));
            before_cancel = manager.status().unwrap();
        }
        assert!(before_cancel.downloaded_bytes > 0, "download did not start: {:?}", before_cancel);
        manager.cancel().unwrap();
        let cancelled = manager.status().unwrap();
        assert!(matches!(cancelled.state.as_str(), "partial" | "not_downloaded"), "unexpected cancelled state: {:?}", cancelled);
        let retained = fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
        assert!(retained > 0, "cancel should retain the partial file");
        let resumed = manager.start_download("test").unwrap();
        assert!(resumed.downloaded_bytes >= retained, "resume should report the retained bytes: before={retained} status={:?}", resumed);
        wait_downloaded(&manager, Duration::from_secs(30));
        let final_path = dir.join("models").join("test.gguf");
        assert_eq!(fs::metadata(&final_path).unwrap().len(), payload.len() as u64);
        assert_eq!(sha256_file(&final_path).unwrap(), sha);
        let requests = server.requests();
        assert!(requests.iter().filter_map(request_start).any(|start| start >= retained), "resume must request from the retained offset; retained={retained} requests={requests:?}");
        assert!(requests.iter().all(|request| request.range.is_none() || request_start(request).unwrap_or(0) <= payload.len() as u64));
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn hash_mismatch_retries_next_source_automatically() {
        let _guard = network_test_lock();
        let payload = test_payload(400_000);
        let sha = sha_hex(&payload);
        let good = payload.clone();
        let mut bad = payload.clone();
        bad[17] ^= 0xFF;
        let server = spawn_test_server(move |request| TestResponse {
            status: 200,
            headers: vec![("Content-Type".to_string(), "application/octet-stream".to_string())],
            body: if request.path == "/bad" { bad.clone() } else { good.clone() },
            chunk_delay_ms: 0,
            chunked: false,
        });
        let dir = temp_dir("hash-retry");
        let manager = test_manager(dir.clone(), vec![test_tier(server.url("/bad"), server.url("/good"), payload.len() as u64, sha.clone())]);
        manager.start_download("test").unwrap();
        wait_downloaded(&manager, Duration::from_secs(20));
        let paths = server.requests().into_iter().map(|request| request.path).collect::<Vec<_>>();
        assert!(paths.iter().any(|path| path == "/bad"), "bad source should be attempted: {paths:?}");
        assert!(paths.iter().any(|path| path == "/good"), "good source should be retried automatically: {paths:?}");
        let final_path = dir.join("models").join("test.gguf");
        assert_eq!(sha256_file(&final_path).unwrap(), sha);
        let _ = fs::remove_dir_all(dir);
    }
}
