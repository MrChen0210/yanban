// Streaming screen capture, line-command execution and latency logging for
// Yanban computer control. Ported/adapted from Freefall (MIT, Copyright (c)
// Walid Boulanouar; upstream LICENSE Copyright (c) 2026 Freefall contributors):
// capture/gate.py (change-gated frames), capture/ring.py (latest frame ring),
// commands.py (streaming line parser), decide/local.py (fast rules). See
// THIRD-PARTY-LICENSES.md.

use crate::Services;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::collections::{HashMap, VecDeque};
use std::io::Write;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use tauri::Manager;
use yanban_core::control_stream::{
    parse_line, rule_decision, speech_decision, ChangeGate, LineParser, ParsedLine, SpeechDecision, StreamGuard,
    CHANGE_THRESHOLD_DEFAULT, HEARTBEAT_MS_DEFAULT, MAX_EDGE_DEFAULT, STREAM_FPS_DEFAULT,
};

static CAPTURE_RUNNING: AtomicBool = AtomicBool::new(false);
static CAPTURE_GENERATION: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}

#[derive(Clone, Debug, Serialize, Deserialize, Default)]
pub struct StepLatency {
    pub ts_ms: u64,
    pub frame_seq: u64,
    pub line: String,
    pub action: String,
    pub observe_ms: f64,
    pub transport_ms: f64,
    pub inference_first_line_ms: f64,
    pub inference_total_ms: f64,
    pub dispatch_ms: f64,
    pub feedback_ms: f64,
    pub status: String,
    pub feedback_pending: bool,
}

#[derive(Clone, Debug)]
pub struct FrameInfo {
    pub seq: u64,
    pub ts_ms: u64,
    pub width: u32,
    pub height: u32,
    pub diff_score: f32,
    pub capture_ms: f64,
    pub bytes_jpeg: Vec<u8>,
    pub path: String,
    pub changed: bool,
}

struct StreamState {
    running: bool,
    generation: u64,
    mode: String,
    fallback_reason: String,
    last_error: String,
    target_fps: u32,
    max_edge: u32,
    gate: ChangeGate,
    latest: Option<FrameInfo>,
    frames_captured: u64,
    frames_kept: u64,
    last_kept_ms: u64,
    last_capture_ms: f64,
    capture_sum_ms: f64,
    capture_samples: u64,
    kept_times: VecDeque<u64>,
    skipped_reason: String,
    data_dir: Option<PathBuf>,
    last_step: Option<StepLatency>,
    pending_step: Option<StepLatency>,
    action_done_ms: Option<u64>,
    avg_sum: HashMap<String, f64>,
    avg_count: HashMap<String, u64>,
    executed_lines: u64,
    dropped_lines: u64,
    started_ms: u64,
}

impl Default for StreamState {
    fn default() -> Self {
        Self {
            running: false,
            generation: 0,
            mode: "idle".into(),
            fallback_reason: String::new(),
            last_error: String::new(),
            target_fps: STREAM_FPS_DEFAULT,
            max_edge: MAX_EDGE_DEFAULT,
            gate: ChangeGate::new(CHANGE_THRESHOLD_DEFAULT, HEARTBEAT_MS_DEFAULT),
            latest: None,
            frames_captured: 0,
            frames_kept: 0,
            last_kept_ms: 0,
            last_capture_ms: 0.0,
            capture_sum_ms: 0.0,
            capture_samples: 0,
            kept_times: VecDeque::new(),
            skipped_reason: String::new(),
            data_dir: None,
            last_step: None,
            pending_step: None,
            action_done_ms: None,
            avg_sum: HashMap::new(),
            avg_count: HashMap::new(),
            executed_lines: 0,
            dropped_lines: 0,
            started_ms: 0,
        }
    }
}

fn stream_state() -> &'static Mutex<StreamState> {
    static STATE: OnceLock<Mutex<StreamState>> = OnceLock::new();
    STATE.get_or_init(|| Mutex::new(StreamState::default()))
}

pub fn start_stream(app: tauri::AppHandle) {
    let (fps, max_edge, data_dir) = {
        let services = app.state::<Services>();
        let prefs = services.executor.models.settings.get().unwrap_or_default();
        (prefs.agent_control_stream_fps.clamp(1, 15), prefs.agent_control_stream_max_edge.clamp(640, 1920), services.data_dir.clone())
    };
    if CAPTURE_RUNNING.swap(true, Ordering::SeqCst) {
        return;
    }
    let generation = CAPTURE_GENERATION.fetch_add(1, Ordering::SeqCst) + 1;
    {
        if let Ok(mut state) = stream_state().lock() {
            state.running = true;
            state.generation = generation;
            state.mode = "starting".into();
            state.fallback_reason.clear();
            state.last_error.clear();
            state.target_fps = fps;
            state.max_edge = max_edge;
            state.data_dir = Some(data_dir.clone());
            state.gate = ChangeGate::new(CHANGE_THRESHOLD_DEFAULT, HEARTBEAT_MS_DEFAULT);
            state.kept_times.clear();
            state.started_ms = now_ms();
            state.frames_captured = 0;
            state.frames_kept = 0;
        }
    }
    let frame_dir = data_dir.join("control").join("stream");
    let _ = std::fs::create_dir_all(&frame_dir);
    std::thread::Builder::new().name("yanban-control-stream".into()).spawn(move || {
        capture_loop(app, generation, fps, max_edge, frame_dir);
        CAPTURE_RUNNING.store(false, Ordering::SeqCst);
    }).ok();
}

pub fn on_task_started(app: &tauri::AppHandle) {
    let services = app.state::<Services>();
    if let Ok(prefs) = services.executor.models.settings.get() {
        if prefs.agent_control && prefs.agent_control_authorized && !CAPTURE_RUNNING.load(Ordering::SeqCst) {
            start_stream(app.clone());
        }
    }
}

pub fn on_task_finished() {
    if yanban_core::platform_settings::active_task_count() == 0 {
        stop_stream();
    }
}

pub fn stop_stream() {
    CAPTURE_GENERATION.fetch_add(1, Ordering::SeqCst);
    CAPTURE_RUNNING.store(false, Ordering::SeqCst);
    if let Ok(mut state) = stream_state().lock() {
        state.running = false;
        if state.mode == "starting" || state.mode == "streaming" {
            state.mode = "idle".into();
        }
    }
}

fn capture_loop(app: tauri::AppHandle, generation: u64, fps: u32, max_edge: u32, frame_dir: PathBuf) {
    let interval = Duration::from_millis((1000 / fps.max(1)) as u64);
    let heartbeat_ms = std::env::var("YANBAN_CONTROL_STREAM_HEARTBEAT_MS").ok().and_then(|value| value.parse::<u64>().ok()).unwrap_or(0);
    let monitors = match xcap::Monitor::all() {
        Ok(list) if !list.is_empty() => list,
        Ok(_) => {
            mark_fallback(generation, "没有可用显示器（xcap 返回空列表）".into());
            return;
        }
        Err(error) => {
            mark_fallback(generation, format!("枚举显示器失败：{error}"));
            return;
        }
    };
    let Some(monitor) = monitors.iter().find(|m| m.is_primary().unwrap_or(false)).or_else(|| monitors.first()) else {
        mark_fallback(generation, "没有可用主屏".into());
        return;
    };
    let mut gate = ChangeGate::new(CHANGE_THRESHOLD_DEFAULT, heartbeat_ms);
    let mut seq: u64 = 0;
    let mut consecutive_errors = 0u32;
    loop {
        if CAPTURE_GENERATION.load(Ordering::SeqCst) != generation || !CAPTURE_RUNNING.load(Ordering::SeqCst) || !crate::control_native::control_session_active() {
            break;
        }
        let tick = Instant::now();
        let capture_start = Instant::now();
        let image = match monitor.capture_image() {
            Ok(image) => image,
            Err(error) => {
                consecutive_errors += 1;
                let reason = format!("屏幕捕获失败：{error}");
                if let Ok(mut state) = stream_state().lock() {
                    state.last_error = reason.clone();
                }
                if consecutive_errors >= 3 {
                    mark_fallback(generation, reason);
                    return;
                }
                std::thread::sleep(Duration::from_millis(400));
                continue;
            }
        };
        consecutive_errors = 0;
        let (src_w, src_h) = (image.width(), image.height());
        if src_w == 0 || src_h == 0 {
            std::thread::sleep(Duration::from_millis(300));
            continue;
        }
        let (target_w, target_h) = yanban_core::control_stream::fit_size(src_w, src_h, max_edge);
        let resized = if (target_w, target_h) != (src_w, src_h) {
            image::imageops::resize(&image, target_w, target_h, image::imageops::FilterType::Triangle)
        } else {
            image
        };
        let thumb = yanban_core::control_stream::thumbnail_gray(resized.as_raw(), target_w, target_h);
        let ts = now_ms();
        let (keep, changed, score) = gate.check(&thumb, ts);
        let capture_ms = capture_start.elapsed().as_secs_f64() * 1000.0;

        let blocked_reason = blocked_foreground_reason(&app);
        if let Some(reason) = blocked_reason {
            if let Ok(mut state) = stream_state().lock() {
                state.skipped_reason = reason;
                state.last_capture_ms = capture_ms;
                state.frames_captured += 1;
            }
            std::thread::sleep(interval.saturating_sub(tick.elapsed()));
            continue;
        }

        if keep {
            let mut bytes = Vec::new();
            let mut encoder = image::codecs::jpeg::JpegEncoder::new_with_quality(&mut bytes, 70);
            if encoder.encode_image(&resized).is_err() {
                if let Ok(mut state) = stream_state().lock() {
                    state.last_error = "帧 JPEG 编码失败".into();
                }
                std::thread::sleep(interval.saturating_sub(tick.elapsed()));
                continue;
            }
            seq += 1;
            let path = frame_dir.join(format!("frame-{seq:06}.jpg"));
            let _ = std::fs::write(&path, &bytes);
            prune_old_frames(&frame_dir, seq);
            let info = FrameInfo {
                seq,
                ts_ms: ts,
                width: target_w,
                height: target_h,
                diff_score: score,
                capture_ms,
                bytes_jpeg: bytes,
                path: path.display().to_string(),
                changed,
            };
            if let Ok(mut state) = stream_state().lock() {
                state.mode = "streaming".into();
                state.fallback_reason.clear();
                state.running = true;
                state.generation = generation;
                state.target_fps = fps;
                state.max_edge = max_edge;
                state.latest = Some(info.clone());
                state.frames_captured += 1;
                state.frames_kept += 1;
                state.last_kept_ms = ts;
                state.last_capture_ms = capture_ms;
                state.capture_sum_ms += capture_ms;
                state.capture_samples += 1;
                state.kept_times.push_back(ts);
                while let Some(front) = state.kept_times.front().copied() {
                    if ts.saturating_sub(front) > 5000 { state.kept_times.pop_front(); } else { break; }
                }
                if changed && state.pending_step.is_some() {
                    if let Some(mut step) = state.pending_step.take() {
                        let done = state.action_done_ms.unwrap_or(step.ts_ms);
                        step.feedback_ms = ts.saturating_sub(done) as f64;
                        step.feedback_pending = false;
                        state.action_done_ms = None;
                        append_latency(&state.data_dir, &step);
                        state.last_step = Some(step);
                    }
                }
            }
        } else if let Ok(mut state) = stream_state().lock() {
            state.last_capture_ms = capture_ms;
            state.frames_captured += 1;
            state.capture_sum_ms += capture_ms;
            state.capture_samples += 1;
            flush_stale_pending(&mut state, ts);
        }
        let elapsed = tick.elapsed();
        if elapsed < interval {
            std::thread::sleep(interval - elapsed);
        }
    }
    if let Ok(mut state) = stream_state().lock() {
        state.running = false;
        if state.mode != "screenshot_fallback" {
            state.mode = "idle".into();
        }
    }
}

fn prune_old_frames(dir: &std::path::Path, seq: u64) {
    if seq <= 6 {
        return;
    }
    let old = dir.join(format!("frame-{:06}.jpg", seq - 6));
    let _ = std::fs::remove_file(old);
}

fn mark_fallback(generation: u64, reason: String) {
    CAPTURE_RUNNING.store(false, Ordering::SeqCst);
    if let Ok(mut state) = stream_state().lock() {
        if state.generation == generation || state.generation == 0 {
            state.running = false;
            state.mode = "screenshot_fallback".into();
            state.fallback_reason = reason.clone();
            state.last_error = reason;
        }
    }
}

fn blocked_foreground_reason(app: &tauri::AppHandle) -> Option<String> {
    let services = app.state::<Services>();
    let prefs = services.executor.models.settings.get().ok()?;
    if !prefs.agent_control || !prefs.agent_control_authorized {
        return Some("电脑操控开关已关闭，停止捕获".into());
    }
    let fg = crate::task18_ipc::foreground_window().ok()?;
    match services.control_blocklist.find_match("", &fg.exe_path, &fg.title) {
        Ok(Some(blocked)) => Some(format!("前台窗口命中禁止列表「{}」，已跳过该窗口画面", blocked.app_name)),
        _ => None,
    }
}

fn flush_stale_pending(state: &mut StreamState, ts: u64) {
    if let Some(step) = state.pending_step.clone() {
        if ts.saturating_sub(step.ts_ms) >= 3000 {
            let mut step = state.pending_step.take().unwrap();
            step.feedback_ms = ts.saturating_sub(state.action_done_ms.unwrap_or(step.ts_ms)) as f64;
            step.feedback_pending = false;
            step.status = if step.status.is_empty() { "feedback_timeout".into() } else { step.status };
            append_latency(&state.data_dir, &step);
            state.last_step = Some(step);
            state.action_done_ms = None;
        }
    }
}

fn append_latency(data_dir: &Option<PathBuf>, step: &StepLatency) {
    let Some(dir) = data_dir else { return };
    let path = dir.join("control").join("stream-latency.jsonl");
    if let Some(parent) = path.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(&path) {
        let _ = writeln!(file, "{}", serde_json::to_string(step).unwrap_or_default());
    }
}

pub fn record_dispatch(frame: Option<&FrameInfo>, line: &str, action: &str, dispatch_ms: f64, inference_first_ms: f64, inference_total_ms: f64, status: &str) {
    let ts = now_ms();
    let observe = frame.map(|f| f.capture_ms).unwrap_or(0.0);
    let transport = frame.map(|f| ts.saturating_sub(f.ts_ms) as f64).unwrap_or(0.0);
    let seq = frame.map(|f| f.seq).unwrap_or(0);
    let step = StepLatency {
        ts_ms: ts,
        frame_seq: seq,
        line: line.chars().take(240).collect(),
        action: action.to_string(),
        observe_ms: observe,
        transport_ms: transport,
        inference_first_line_ms: inference_first_ms,
        inference_total_ms: inference_total_ms,
        dispatch_ms,
        feedback_ms: 0.0,
        status: status.to_string(),
        feedback_pending: true,
    };
    if let Ok(mut state) = stream_state().lock() {
        state.executed_lines += 1;
        if status != "confirmation_required" && status != "dropped" && status != "error" {
            for (key, value) in [
                ("observe_ms", step.observe_ms),
                ("transport_ms", step.transport_ms),
                ("inference_first_line_ms", step.inference_first_line_ms),
                ("inference_total_ms", step.inference_total_ms),
                ("dispatch_ms", step.dispatch_ms),
            ] {
                if value > 0.0 || key == "dispatch_ms" {
                    *state.avg_sum.entry(key.into()).or_insert(0.0) += value;
                    *state.avg_count.entry(key.into()).or_insert(0) += 1;
                }
            }
            state.pending_step = Some(step);
            state.action_done_ms = Some(ts);
        } else {
            state.last_step = Some(step);
        }
    }
}

pub fn record_dropped(reason: &str) {
    if let Ok(mut state) = stream_state().lock() {
        state.dropped_lines += 1;
        if let Some(step) = state.last_step.as_mut() {
            step.status = format!("dropped:{reason}");
        }
    }
}

pub fn status_value() -> Value {
    let mut state = match stream_state().lock() {
        Ok(state) => state,
        Err(_) => return json!({ "ok": false, "error": "流式状态不可用" }),
    };
    let ts = now_ms();
    flush_stale_pending(&mut state, ts);
    let actual_fps = if state.running && !state.kept_times.is_empty() {
        let window = state.kept_times.back().copied().unwrap_or(ts).saturating_sub(state.kept_times.front().copied().unwrap_or(ts)).max(1000);
        state.kept_times.len() as f64 * 1000.0 / window as f64
    } else {
        0.0
    };
    let avg_capture = if state.capture_samples > 0 { state.capture_sum_ms / state.capture_samples as f64 } else { 0.0 };
    let latest = state.latest.as_ref().map(|frame| json!({
        "seq": frame.seq,
        "ts_ms": frame.ts_ms,
        "age_ms": ts.saturating_sub(frame.ts_ms),
        "width": frame.width,
        "height": frame.height,
        "diff_score": frame.diff_score,
        "capture_ms": frame.capture_ms,
        "path": frame.path,
        "bytes": frame.bytes_jpeg.len(),
        "changed": frame.changed,
    }));
    let avg_latency: serde_json::Map<String, Value> = ["observe_ms", "transport_ms", "inference_first_line_ms", "inference_total_ms", "dispatch_ms", "feedback_ms"]
        .iter()
        .map(|key| {
            let count = state.avg_count.get(*key).copied().unwrap_or(0);
            let sum = state.avg_sum.get(*key).copied().unwrap_or(0.0);
            ((*key).to_string(), json!(if count > 0 { sum / count as f64 } else { 0.0 }))
        })
        .collect();
    let mode = state.mode.clone();
    let mode_label = match mode.as_str() {
        "streaming" => "流式",
        "screenshot_fallback" => "截图回落",
        "starting" => "正在启动流式",
        _ => "未运行",
    };
    json!({
        "ok": true,
        "running": state.running,
        "mode": mode,
        "mode_label": mode_label,
        "fallback_reason": state.fallback_reason,
        "last_error": state.last_error,
        "skipped_reason": state.skipped_reason,
        "target_fps": state.target_fps,
        "actual_fps": actual_fps,
        "max_edge": state.max_edge,
        "frames_captured": state.frames_captured,
        "frames_kept": state.frames_kept,
        "last_frame_ms": state.last_kept_ms,
        "last_frame_age_ms": if state.last_kept_ms > 0 { ts.saturating_sub(state.last_kept_ms) } else { 0 },
        "last_capture_ms": state.last_capture_ms,
        "avg_capture_ms": avg_capture,
        "latest_frame": latest,
        "last_step": state.last_step,
        "avg_latency": avg_latency,
        "executed_lines": state.executed_lines,
        "dropped_lines": state.dropped_lines,
        "latency_log": state.data_dir.as_ref().map(|dir| dir.join("control").join("stream-latency.jsonl").display().to_string()).unwrap_or_default(),
    })
}

pub fn latest_frame() -> Option<FrameInfo> {
    stream_state().lock().ok().and_then(|state| state.latest.clone())
}

pub fn frame_meta_for_model(_task_id: u64) -> Result<Option<(String, u64, u64)>, String> {
    let Some(frame) = latest_frame() else { return Ok(None); };
    if frame.age_hint() > 15_000 {
        return Ok(None);
    }
    let envelope = yanban_core::vision::image_data("screen-stream.jpg", &frame.bytes_jpeg)
        .map_err(|error| format!("流式帧无法封装给模型：{error}"))?;
    Ok(Some((envelope, frame.seq, frame.ts_ms)))
}

impl FrameInfo {
    fn age_hint(&self) -> u64 {
        now_ms().saturating_sub(self.ts_ms)
    }
}

pub fn frame_transport_ms(seq: u64) -> f64 {
    latest_frame().filter(|f| f.seq == seq).map(|f| now_ms().saturating_sub(f.ts_ms) as f64).unwrap_or(0.0)
}

pub fn frame_allowed_for_model(app: &tauri::AppHandle) -> bool {
    blocked_foreground_reason(app).is_none()
}

pub fn inject_frame_context(input: &mut Vec<Value>, task_id: u64) {
    input.retain(|message| {
        message["content"].as_array().map(|parts| {
            parts.iter().any(|part| part["text"].as_str().map(|text| text.contains("[yanban-stream-frame]")).unwrap_or(false))
        }).unwrap_or(false) == false
    });
    let Ok(Some((envelope, seq, ts))) = frame_meta_for_model(task_id) else { return; };
    let text = format!("[yanban-stream-frame] 自动附带最新屏幕变化帧 seq={seq} ts_ms={ts}（流式捕获模块提供，发送前经过强制脱敏管线；无需再调用 screenshot 工具）\n{envelope}");
    if let Ok(content) = yanban_core::vision::content(&text) {
        input.push(json!({ "role": "user", "content": content }));
    }
}

pub fn stream_executed_summary(task_id: u64, flushed: &[Value]) -> (usize, String, Option<String>) {
    let state = stream_run_state(task_id);
    let mut total = 0usize;
    let mut lines = Vec::new();
    if let Some(items) = state["executed"].as_array() {
        total += items.len();
        for item in items.iter().rev().take(4) {
            if let Some(raw) = item["raw"].as_str() { lines.push(raw.to_string()); }
        }
    }
    for item in flushed {
        if item["status"] == "executed" {
            total += 1;
            if let Some(raw) = item["raw"].as_str() { lines.push(raw.to_string()); }
        }
    }
    (total, lines.join(" ; "), state["confirm_token"].as_str().map(str::to_string))
}

struct StreamRun {
    parser: LineParser,
    guard: StreamGuard,
    started_ms: u64,
    first_line_ms: Option<f64>,
    last_line_ms: f64,
    executed: Vec<Value>,
    dropped: u64,
    confirm_token: Option<String>,
    stopped: Option<String>,
    prefired_text: String,
}

fn stream_run() -> &'static Mutex<HashMap<u64, StreamRun>> {
    static MAP: OnceLock<Mutex<HashMap<u64, StreamRun>>> = OnceLock::new();
    MAP.get_or_init(|| Mutex::new(HashMap::new()))
}

pub fn reset_stream_run(task_id: u64, width: Option<u32>, height: Option<u32>) {
    let frame = latest_frame();
    let w = width.or_else(|| frame.as_ref().map(|f| f.width));
    let h = height.or_else(|| frame.as_ref().map(|f| f.height));
    if let Ok(mut map) = stream_run().lock() {
        map.insert(task_id, StreamRun {
            parser: LineParser::new(w, h),
            guard: StreamGuard::default(),
            started_ms: now_ms(),
            first_line_ms: None,
            last_line_ms: 0.0,
            executed: Vec::new(),
            dropped: 0,
            confirm_token: None,
            stopped: None,
            prefired_text: String::new(),
        });
    }
}

pub fn finish_stream_run(task_id: u64) -> Vec<Value> {
    let mut flushed = Vec::new();
    if let Ok(mut map) = stream_run().lock() {
        if let Some(mut run) = map.remove(&task_id) {
            let lines = run.parser.flush();
            for line in lines {
                report_parsed(&mut run, line, &mut flushed);
            }
            flushed.extend(run.executed);
        }
    }
    flushed
}

pub fn stream_text_for_task(app: &tauri::AppHandle, task_id: u64, chunk: &str) -> Vec<Value> {
    if chunk.is_empty() {
        return Vec::new();
    }
    let lines = {
        let Ok(mut map) = stream_run().lock() else { return Vec::new(); };
        let Some(run) = map.get_mut(&task_id) else { return Vec::new(); };
        if run.stopped.is_some() || run.confirm_token.is_some() {
            run.dropped += 1;
            return Vec::new();
        }
        let safe = run.guard.feed_plain(chunk);
        run.parser.feed(&safe)
    };
    let mut out = Vec::new();
    for line in lines {
        let mut batch = Vec::new();
        if let Ok(mut map) = stream_run().lock() {
            if let Some(run) = map.get_mut(&task_id) {
                report_parsed(run, line, &mut batch);
            }
        }
        execute_report(app, &mut batch);
        if let Ok(mut map) = stream_run().lock() {
            if let Some(run) = map.get_mut(&task_id) {
                for step in &batch {
                    if step["status"] == "executed" {
                        run.executed.push(step.clone());
                    }
                    if step["result"]["status"] == "confirmation_required" {
                        run.confirm_token = step["result"]["token"].as_str().map(str::to_string);
                    }
                    if step["result"]["status"] == "dropped" {
                        run.dropped += 1;
                    }
                }
            }
        }
        out.extend(batch);
    }
    out
}

fn report_parsed(run: &mut StreamRun, line: ParsedLine, out: &mut Vec<Value>) {
    match line {
        ParsedLine::Command(cmd) => {
            let now = now_ms();
            let elapsed = now.saturating_sub(run.started_ms) as f64;
            if run.first_line_ms.is_none() {
                run.first_line_ms = Some(elapsed);
            }
            run.last_line_ms = elapsed;
            out.push(json!({
                "kind": "command",
                "verb": cmd.verb,
                "action": cmd.action,
                "args": cmd.args,
                "raw": cmd.raw,
                "index": cmd.index,
                "_inference_first_ms": run.first_line_ms.unwrap_or(0.0),
                "_inference_total_ms": elapsed,
                "_task_id": 0,
            }));
        }
        ParsedLine::Rejected(rejected) => {
            out.push(json!({
                "kind": "rejected",
                "raw": rejected.raw,
                "reason": rejected.reason,
                "index": rejected.index,
            }));
        }
    }
}

fn execute_report(app: &tauri::AppHandle, reports: &mut Vec<Value>) {
    for report in reports.iter_mut() {
        if report["kind"] != "command" {
            continue;
        }
        let action = report["action"].as_str().unwrap_or("").to_string();
        let args = report["args"].clone();
        let raw = report["raw"].as_str().unwrap_or("").to_string();
        let first_ms = report["_inference_first_ms"].as_f64().unwrap_or(0.0);
        let total_ms = report["_inference_total_ms"].as_f64().unwrap_or(0.0);
        let frame = latest_frame();
        let dispatch_start = Instant::now();
        let result = execute_line(app, &action, &args, &raw);
        let dispatch_ms = dispatch_start.elapsed().as_secs_f64() * 1000.0;
        let status = result.get("status").and_then(Value::as_str).unwrap_or("done").to_string();
        let is_done = result.get("status").and_then(Value::as_str).map(|s| s == "done" || s == "ok" || s == "skipped").unwrap_or(false);
        let recorded_status = if is_done { "done".to_string() } else { status.clone() };
        record_dispatch(frame.as_ref(), &raw, &action, dispatch_ms, first_ms, total_ms, &recorded_status);
        report["status"] = json!("executed");
        report["result"] = result;
    }
}

fn execute_line(app: &tauri::AppHandle, action: &str, args: &Value, raw: &str) -> Value {
    if crate::task18_ipc::control_stopped() {
        record_dropped("escape_or_stop");
        return json!({ "status": "dropped", "reason": "电脑操控已停止（Esc 全停）" });
    }
    if crate::control_native::is_paused() {
        record_dropped("owner_takeover");
        return json!({ "status": "dropped", "reason": "用户已接管鼠标键盘，电脑操控已暂停" });
    }
    match action {
        "wait" => {
            let ms = args["ms"].as_u64().unwrap_or(0).min(10_000);
            let start = Instant::now();
            while start.elapsed() < Duration::from_millis(ms) {
                if crate::task18_ipc::control_stopped() || crate::control_native::is_paused() {
                    record_dropped("interrupted_wait");
                    return json!({ "status": "dropped", "reason": "等待被 Esc 或用户接管中断" });
                }
                std::thread::sleep(Duration::from_millis(40));
            }
            json!({ "status": "done", "result": { "waited_ms": ms } })
        }
        "say" | "done" | "note" => json!({ "status": "done", "result": { "text": args["text"].as_str().unwrap_or(""), "kind": action } }),
        _ => {
            let services = app.state::<Services>();
            let scaled = scale_args_for_screen(action, args);
            match crate::task18_ipc::execute_control_request(&services, action, &scaled) {
                Ok(value) => value,
                Err(error) => {
                    record_dropped("error");
                    json!({ "status": "error", "reason": error, "raw": raw })
                }
            }
        }
    }
}

#[tauri::command]
pub fn control_stream_status() -> Value {
    status_value()
}

pub fn stream_run_state(task_id: u64) -> Value {
    if let Ok(map) = stream_run().lock() {
        if let Some(run) = map.get(&task_id) {
            return json!({
                "task_id": task_id,
                "stopped": run.stopped,
                "confirm_token": run.confirm_token,
                "dropped": run.dropped,
                "executed": run.executed,
                "first_line_ms": run.first_line_ms,
                "total_ms": run.last_line_ms,
            });
        }
    }
    json!({ "task_id": task_id, "stopped": null, "executed": [] })
}

#[tauri::command]
pub async fn control_stream_lines(lines: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let app = services.app.clone();
    tauri::async_runtime::spawn_blocking(move || run_lines_script(&app, &lines))
        .await
        .map_err(|error| format!("流式命令执行线程异常：{error}"))?
}

pub fn run_lines_script(app: &tauri::AppHandle, text: &str) -> Result<Value, String> {
    let frame = latest_frame();
    let mut parser = LineParser::new(frame.as_ref().map(|f| f.width), frame.as_ref().map(|f| f.height));
    let parsed = parser.feed(text);
    let mut lines = parsed;
    lines.extend(parser.flush());
    let started = Instant::now();
    let mut results = Vec::new();
    let mut dropped_after_stop = 0usize;
    let mut blocked_by_confirm = false;
    let mut first_line_ms: Option<f64> = None;
    let mut last_line_ms = 0.0;
    for line in lines {
        match line {
            ParsedLine::Rejected(rejected) => {
                results.push(json!({ "status": "rejected", "raw": rejected.raw, "reason": rejected.reason, "index": rejected.index }));
            }
            ParsedLine::Command(cmd) => {
                if blocked_by_confirm || crate::task18_ipc::control_stopped() || crate::control_native::is_paused() {
                    dropped_after_stop += 1;
                    record_dropped(if blocked_by_confirm { "awaiting_confirmation" } else if crate::task18_ipc::control_stopped() { "escape_or_stop" } else { "owner_takeover" });
                    results.push(json!({ "status": "dropped", "raw": cmd.raw, "reason": if blocked_by_confirm { "前一条危险命令等待用户确认，后续队列已暂停" } else if crate::task18_ipc::control_stopped() { "已按 Esc 全停，队列剩余命令已丢弃" } else { "用户已接管，队列剩余命令已丢弃" } }));
                    continue;
                }
                let elapsed = started.elapsed().as_secs_f64() * 1000.0;
                if first_line_ms.is_none() { first_line_ms = Some(elapsed); }
                last_line_ms = elapsed;
                let dispatch_start = Instant::now();
                let result = execute_line(app, &cmd.action, &cmd.args, &cmd.raw);
                let dispatch_ms = dispatch_start.elapsed().as_secs_f64() * 1000.0;
                let status = result.get("status").and_then(Value::as_str).unwrap_or("done").to_string();
                let is_done = matches!(status.as_str(), "done" | "ok" | "skipped");
                record_dispatch(frame.as_ref(), &cmd.raw, &cmd.action, dispatch_ms, first_line_ms.unwrap_or(0.0), elapsed, if is_done { "done" } else { status.as_str() });
                if status == "confirmation_required" {
                    blocked_by_confirm = true;
                }
                results.push(json!({
                    "status": status,
                    "raw": cmd.raw,
                    "verb": cmd.verb,
                    "action": cmd.action,
                    "args": cmd.args,
                    "result": result,
                    "dispatch_ms": dispatch_ms,
                    "inference_first_line_ms": first_line_ms.unwrap_or(0.0),
                }));
            }
        }
        if crate::task18_ipc::control_stopped() || crate::control_native::is_paused() {
            blocked_by_confirm = blocked_by_confirm || false;
        }
    }
    let total_ms = started.elapsed().as_secs_f64() * 1000.0;
    let executed = results.iter().filter(|item| item["status"] == "executed" || item["status"] == "done" || item["status"] == "ok").count();
    Ok(json!({
        "ok": true,
        "total_ms": total_ms,
        "inference_first_line_ms": first_line_ms.unwrap_or(0.0),
        "inference_total_ms": last_line_ms,
        "executed": executed,
        "dropped": dropped_after_stop,
        "results": results,
        "prose": parser.prose,
    }))
}

fn scale_args_for_screen(action: &str, args: &Value) -> Value {
    let Some(frame) = latest_frame() else { return args.clone(); };
    let (screen_w, screen_h) = crate::task18_ipc::screen_size();
    if frame.width == 0 || frame.height == 0 || screen_w <= 0 || screen_h <= 0 {
        return args.clone();
    }
    let sx = screen_w as f64 / frame.width as f64;
    let sy = screen_h as f64 / frame.height as f64;
    if (sx - 1.0).abs() < 0.01 && (sy - 1.0).abs() < 0.01 {
        return args.clone();
    }
    if !matches!(action, "click" | "move" | "drag" | "scroll" | "annotate") {
        return args.clone();
    }
    let mut out = args.clone();
    if let Some(obj) = out.as_object_mut() {
        for key in ["x", "x1", "x2"] {
            if let Some(value) = obj.get(key).and_then(Value::as_f64) {
                obj.insert(key.into(), json!((value * sx).round() as i64));
            }
        }
        for key in ["y", "y1", "y2"] {
            if let Some(value) = obj.get(key).and_then(Value::as_f64) {
                obj.insert(key.into(), json!((value * sy).round() as i64));
            }
        }
        if action == "annotate" {
            if let Some(radius) = obj.get("radius").and_then(Value::as_f64) {
                obj.insert("radius".into(), json!((radius * (sx + sy) / 2.0).round() as i64));
            }
        }
    }
    out
}

pub fn validate_single_line(line: &str) -> Value {
    match parse_line(line, None, None, 0) {
        Some(ParsedLine::Command(cmd)) => json!({ "ok": true, "verb": cmd.verb, "action": cmd.action, "args": cmd.args }),
        Some(ParsedLine::Rejected(rejected)) => json!({ "ok": false, "reason": rejected.reason }),
        None => json!({ "ok": false, "reason": "不是命令（按说明文字忽略）" }),
    }
}

#[tauri::command]
pub fn control_stream_decode_line(line: String) -> Value {
    validate_single_line(&line)
}

#[tauri::command]
pub fn control_stream_decide(text: String, previous_title: Option<String>, current_title: Option<String>, diff_score: Option<f32>, task_id: Option<u64>, services: tauri::State<'_, Services>) -> Value {
    let previous = previous_title.unwrap_or_default();
    let current = current_title.unwrap_or_default();
    let diff = diff_score.unwrap_or(0.0);
    let frame = latest_frame();
    let diff_for_rule = if diff_score.is_some() { diff } else { frame.as_ref().map(|f| f.diff_score).unwrap_or(0.0) };
    let mut decision = rule_decision(&text, &previous, &current, diff_for_rule);
    let status = services.local_model.status().ok();
    let ready = status.as_ref().map(|s| s.ready).unwrap_or(false);
    if ready && services.local_model.engine_path().is_some() {
        let prompt = format!(
            "你是电脑操控风险判断器。只回答一行：风险=高或低；过期=是或否。\n动作：{}\n目标窗口变化：{} -> {}\n帧差：{:.1}\n输出格式示例：风险=低；过期=否",
            text.chars().take(400).collect::<String>(), previous, current, diff_for_rule
        );
        match services.local_model.predict(&prompt) {
            Ok(answer) => {
                let answer = answer.to_lowercase();
                let model_risky = answer.contains("高") || answer.contains("high") || answer.contains("风险=是") || answer.contains("risky=yes");
                let model_replan = (answer.contains("过期=是") || answer.contains("过期: 是") || answer.contains("replan=yes")) && !(answer.contains("过期=否") || answer.contains("过期: 否"));
                decision.risky = decision.risky || model_risky;
                if model_risky { decision.risk = 4; }
                decision.needs_replan = decision.needs_replan || model_replan;
                decision.backend = "qwen3_local+rules".into();
                decision.note = format!("本地规则 + Qwen3 本地模型（{}），原始回答：{}", status.as_ref().map(|s| s.tier_label.clone()).unwrap_or_default(), answer.chars().take(80).collect::<String>());
                decision.reason = format!("{}；本地小模型补充：风险={} 过期={}", decision.reason, model_risky, model_replan);
            }
            Err(error) => {
                decision.note = format!("本地规则；Qwen3 本地模型调用失败已回落纯规则：{error}");
            }
        }
    } else {
        decision.note = "本地规则；Qwen3 本地模型未下载或未就绪，已回落纯规则（未伪造模型判断）".into();
    }
    if let Some(id) = task_id {
        let _ = id;
    }
    serde_json::to_value(decision).unwrap_or_else(|_| json!({ "error": "decision serialize failed" }))
}

#[tauri::command]
pub fn control_voice_partial(text: String, services: tauri::State<'_, Services>) -> Value {
    let mut decision = speech_decision(&text);
    let status = services.local_model.status().ok();
    let ready = status.as_ref().map(|s| s.ready).unwrap_or(false);
    if ready && services.local_model.engine_path().is_some() && decision.addressed && !decision.stop && !decision.complete {
        let prompt = format!(
            "下面是一段还没说完的中文语音转写。它是否已经包含完整可执行的对电脑助手的请求？只回答 是 或 否。\n转写：{}",
            text.chars().take(300).collect::<String>()
        );
        if let Ok(answer) = services.local_model.predict(&prompt) {
            let answer = answer.trim();
            if answer.starts_with('是') || answer.starts_with("yes") || answer.to_lowercase().starts_with("true") {
                decision.complete = true;
                decision.probability = decision.probability.max(0.8);
                decision.reason = "本地规则 + Qwen3 本地模型判断请求已完整".into();
                decision.backend = "qwen3_local+rules".into();
            } else if answer.starts_with('否') || answer.to_lowercase().starts_with("no") {
                decision.complete = false;
                decision.reason = "本地规则 + Qwen3 本地模型判断请求尚未说完".into();
                decision.backend = "qwen3_local+rules".into();
            }
        }
    } else if !ready {
        decision.reason = format!("{}（Qwen3 本地模型未就绪，使用本地规则）", decision.reason);
        decision.backend = "rules".into();
    }
    let SpeechDecision { addressed, complete, stop, probability, reason, backend } = decision;
    json!({
        "addressed": addressed,
        "complete": complete,
        "stop": stop,
        "probability": probability,
        "reason": reason,
        "backend": backend,
        "start": complete && !stop,
        "text": text,
    })
}
