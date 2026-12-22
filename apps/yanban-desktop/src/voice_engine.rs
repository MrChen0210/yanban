//! B40/B41 offline voice engine: real VoxCPM2 local inference through the
//! official llama.cpp-omni `voxcpm2-cli` runtime, plus WAV-file recognition on
//! the same Windows system recognizer used by the microphone pipeline.
//!
//! The Windows SAPI synthesizer is only used when the VoxCPM2 model package is
//! not downloaded or the inference binary is not present. Every fallback is
//! reported to the UI instead of pretending to be VoxCPM2.
use std::io::Read;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

pub const ENGINE_NAME: &str = "VoxCPM2 · llama.cpp-omni voxcpm2-cli";

pub fn powershell(script: &str) -> Command {
    let mut command = Command::new("powershell");
    command.args(["-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script]);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    command
}

pub fn find_cli(data_dir: &Path) -> (Option<PathBuf>, String) {
    let mut candidates = Vec::new();
    if let Ok(path) = std::env::var("YANBAN_VOXCPM2_CLI") {
        if !path.trim().is_empty() { candidates.push(PathBuf::from(path.trim())); }
    }
    candidates.push(data_dir.join("voice-models").join("voxcpm2-cli.exe"));
    candidates.push(data_dir.join("voice-engine").join("voxcpm2-cli.exe"));
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            candidates.push(dir.join("voxcpm2-cli.exe"));
            candidates.push(dir.join("voice-engine").join("voxcpm2-cli.exe"));
            // Tauri 2 resources 与 setup 安装目录：程序目录/resources/voice-engine。
            candidates.push(dir.join("resources").join("voice-engine").join("voxcpm2-cli.exe"));
            if let Some(parent) = dir.parent() {
                candidates.push(parent.join("resources").join("voice-engine").join("voxcpm2-cli.exe"));
                candidates.push(parent.join("voice-engine").join("voxcpm2-cli.exe"));
            }
        }
    }
    for candidate in &candidates {
        if candidate.is_file() {
            return (Some(candidate.clone()), String::new());
        }
    }
    (None, "未找到 voxcpm2-cli 推理程序；VoxCPM2 模型下载后仍需随安装包提供该引擎，当前回退 Windows 系统语音（SAPI）".into())
}

pub fn preset_style(preset: &str) -> &'static str {
    match preset {
        "gentle_female" => "温柔安静、语速偏慢的年轻女性声音",
        "news_anchor" => "专业新闻女播音员，吐字清晰、稳重",
        "english_female" => "自然的美式英语女性声音",
        _ => "生活静姐：温柔亲切、生活化的年轻女性声音",
    }
}

fn rate_style(rate: f64) -> &'static str {
    match rate {
        0.75 => "语速慢",
        1.25 => "语速稍快",
        1.5 => "语速很快",
        _ => "语速正常",
    }
}

pub fn styled_text(text: &str, preset: &str, rate: f64) -> String {
    format!("({}，{}){}", preset_style(preset), rate_style(rate), text)
}

#[derive(Debug, Clone)]
pub struct SynthOutput {
    pub sample_rate: u32,
    pub pcm: Vec<f32>,
}

pub fn parse_wav(path: &Path) -> Result<SynthOutput, String> {
    let bytes = std::fs::read(path).map_err(|_| "无法读取合成音频")?;
    parse_wav_bytes(&bytes)
}

pub fn parse_wav_bytes(bytes: &[u8]) -> Result<SynthOutput, String> {
    if bytes.len() < 12 || &bytes[0..4] != b"RIFF" || &bytes[8..12] != b"WAVE" {
        return Err("音频不是有效的 WAV 文件".into());
    }
    let mut offset = 12usize;
    let mut sample_rate = 0u32;
    let mut channels = 0u16;
    let mut bits = 0u16;
    let mut format = 0u16;
    let mut data: Option<&[u8]> = None;
    while offset + 8 <= bytes.len() {
        let id = &bytes[offset..offset + 4];
        let size = u32::from_le_bytes(bytes[offset + 4..offset + 8].try_into().unwrap_or([0; 4])) as usize;
        let body_start = offset + 8;
        let body_end = body_start.saturating_add(size).min(bytes.len());
        match id {
            b"fmt " => {
                if size >= 16 && body_start + 16 <= bytes.len() {
                    format = u16::from_le_bytes(bytes[body_start..body_start + 2].try_into().unwrap());
                    channels = u16::from_le_bytes(bytes[body_start + 2..body_start + 4].try_into().unwrap());
                    sample_rate = u32::from_le_bytes(bytes[body_start + 4..body_start + 8].try_into().unwrap());
                    bits = u16::from_le_bytes(bytes[body_start + 14..body_start + 16].try_into().unwrap());
                }
            }
            b"data" => data = Some(&bytes[body_start..body_end]),
            _ => {}
        }
        offset = body_end + (size & 1);
    }
    let data = data.ok_or("WAV 缺少音频数据")?;
    if channels == 0 || sample_rate == 0 { return Err("WAV 格式信息不完整".into()); }
    let mut pcm = Vec::new();
    match (format, bits) {
        (1, 16) => {
            let frames = data.len() / 2 / channels as usize;
            pcm.reserve(frames);
            for frame in 0..frames {
                let mut sum = 0.0f32;
                for channel in 0..channels as usize {
                    let index = (frame * channels as usize + channel) * 2;
                    if index + 1 >= data.len() { break; }
                    let value = i16::from_le_bytes([data[index], data[index + 1]]);
                    sum += value as f32 / 32768.0;
                }
                pcm.push(sum / channels as f32);
            }
        }
        (3, 32) => {
            let frames = data.len() / 4 / channels as usize;
            pcm.reserve(frames);
            for frame in 0..frames {
                let mut sum = 0.0f32;
                for channel in 0..channels as usize {
                    let index = (frame * channels as usize + channel) * 4;
                    if index + 3 >= data.len() { break; }
                    let value = f32::from_le_bytes(data[index..index + 4].try_into().unwrap());
                    sum += value;
                }
                pcm.push(sum / channels as f32);
            }
        }
        _ => return Err(format!("不支持的 WAV 编码：format={format} bits={bits}")),
    }
    Ok(SynthOutput { sample_rate, pcm })
}

pub fn write_wav(path: &Path, output: &SynthOutput) -> Result<(), String> {
    let data_len = output.pcm.len().saturating_mul(2);
    let mut bytes = Vec::with_capacity(44 + data_len);
    bytes.extend_from_slice(b"RIFF");
    bytes.extend_from_slice(&((36 + data_len) as u32).to_le_bytes());
    bytes.extend_from_slice(b"WAVEfmt ");
    bytes.extend_from_slice(&16u32.to_le_bytes());
    bytes.extend_from_slice(&1u16.to_le_bytes());
    bytes.extend_from_slice(&1u16.to_le_bytes());
    bytes.extend_from_slice(&output.sample_rate.to_le_bytes());
    bytes.extend_from_slice(&(output.sample_rate * 2).to_le_bytes());
    bytes.extend_from_slice(&2u16.to_le_bytes());
    bytes.extend_from_slice(&16u16.to_le_bytes());
    bytes.extend_from_slice(b"data");
    bytes.extend_from_slice(&(data_len as u32).to_le_bytes());
    for sample in &output.pcm {
        let value = (sample.clamp(-1.0, 1.0) * 32767.0).round() as i16;
        bytes.extend_from_slice(&value.to_le_bytes());
    }
    if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建语音目录")?; }
    std::fs::write(path, bytes).map_err(|_| "无法写入合成音频".into())
}

pub fn stretch(input: &SynthOutput, rate: f64) -> Result<SynthOutput, String> {
    if (rate - 1.0).abs() < f32::EPSILON as f64 || input.pcm.is_empty() {
        return Ok(input.clone());
    }
    if !(0.5..=2.0).contains(&rate) { return Err("语速超出支持范围".into()); }
    let output_len = ((input.pcm.len() as f64) / rate).round().max(1.0) as usize;
    let mut stretch = audio_stretch::AudioStretch::<f32>::with_seed(20261221);
    stretch.preset_default(1, input.sample_rate as f32, false);
    stretch.set_transpose_factor(1.0, 0.0);
    let input_channels = vec![input.pcm.clone()];
    let mut output_channels = vec![vec![0.0f32; output_len]];
    stretch.process(&input_channels[..], input.pcm.len(), &mut output_channels[..], output_len);
    let mut pcm = output_channels.pop().unwrap_or_default();
    pcm.truncate(output_len);
    if pcm.iter().all(|sample| sample.abs() < 1e-9) {
        return Err("语速处理没有产生音频".into());
    }
    Ok(SynthOutput { sample_rate: input.sample_rate, pcm })
}

pub fn run_cli(cli: &Path, base_model: &Path, acoustic_model: &Path, text: &str, out: &Path, seed: u32, timeout: Duration) -> Result<(), String> {
    let mut command = Command::new(cli);
    command
        .arg("-t").arg(text)
        .arg("-o").arg(out)
        .arg("--cpu")
        .arg("--seed").arg(seed.to_string())
        .arg("--timesteps").arg("10")
        .arg("--cfg").arg("1.0")
        .arg("--temperature").arg("1.0")
        .arg(base_model)
        .arg(acoustic_model)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    let mut child = command.spawn().map_err(|error| format!("无法启动 VoxCPM2 推理引擎：{error}"))?;
    let mut stdout = child.stdout.take();
    let mut stderr = child.stderr.take();
    let stdout_thread = std::thread::spawn(move || {
        let mut buffer = String::new();
        if let Some(pipe) = stdout.as_mut() { let _ = pipe.read_to_string(&mut buffer); }
        buffer
    });
    let stderr_thread = std::thread::spawn(move || {
        let mut buffer = String::new();
        if let Some(pipe) = stderr.as_mut() { let _ = pipe.read_to_string(&mut buffer); }
        buffer
    });
    let started = Instant::now();
    loop {
        if let Ok(Some(status)) = child.try_wait() {
            let stdout = stdout_thread.join().unwrap_or_default();
            let stderr = stderr_thread.join().unwrap_or_default();
            if !status.success() {
                let detail = stderr.trim().chars().take(500).collect::<String>();
                let detail = if detail.is_empty() { stdout.trim().chars().take(500).collect::<String>() } else { detail };
                return Err(format!("VoxCPM2 推理失败：{detail}"));
            }
            if !out.is_file() { return Err("VoxCPM2 推理没有输出音频".into()); }
            return Ok(());
        }
        if started.elapsed() > timeout {
            let _ = child.kill();
            let _ = child.wait();
            return Err(format!("VoxCPM2 推理超过 {} 秒，已终止", timeout.as_secs()));
        }
        std::thread::sleep(Duration::from_millis(200));
    }
}

pub fn transcribe_wav(path: &Path, timeout: Duration) -> Result<String, String> {
    if !path.is_file() { return Err("找不到要识别的语音文件".into()); }
    let size = std::fs::metadata(path).map_err(|_| "无法读取语音文件")?.len();
    if size == 0 || size > 50 * 1024 * 1024 { return Err("语音文件为空或过大（上限 50MB）".into()); }
    let script = "Add-Type -AssemblyName System.Speech\n[Console]::OutputEncoding=[Text.Encoding]::UTF8\n$rec=New-Object System.Speech.Recognition.SpeechRecognitionEngine\n$rec.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))\n$rec.SetInputToWaveFile($env:YANBAN_STT_WAV)\ntry{while($true){$r=$rec.Recognize([TimeSpan]::FromSeconds(10));if($null -eq $r){break};[Console]::Out.WriteLine('RESULT:'+[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($r.Text)));[Console]::Out.Flush()}}catch{}\n[Console]::Out.WriteLine('DONE')\n$rec.Dispose()\n";
    let mut command = powershell(script);
    command.env("YANBAN_STT_WAV", path).stdout(Stdio::piped()).stderr(Stdio::piped());
    let mut child = command.spawn().map_err(|_| "无法启动 Windows 语音识别")?;
    let mut stdout = child.stdout.take();
    let mut stderr = child.stderr.take();
    let stdout_thread = std::thread::spawn(move || {
        let mut buffer = String::new();
        if let Some(pipe) = stdout.as_mut() { let _ = pipe.read_to_string(&mut buffer); }
        buffer
    });
    let stderr_thread = std::thread::spawn(move || {
        let mut buffer = String::new();
        if let Some(pipe) = stderr.as_mut() { let _ = pipe.read_to_string(&mut buffer); }
        buffer
    });
    let started = Instant::now();
    let status = loop {
        if let Ok(Some(status)) = child.try_wait() { break status; }
        if started.elapsed() > timeout {
            let _ = child.kill();
            let _ = child.wait();
            let _ = stdout_thread.join();
            let _ = stderr_thread.join();
            return Err(format!("语音识别超过 {} 秒，已终止", timeout.as_secs()));
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    let stdout = stdout_thread.join().unwrap_or_default();
    let stderr = stderr_thread.join().unwrap_or_default();
    if !status.success() {
        return Err(format!("Windows 语音识别失败：{}", stderr.trim().chars().take(300).collect::<String>()));
    }
    use base64::Engine;
    let mut parts = Vec::new();
    for line in stdout.lines() {
        if let Some(encoded) = line.trim().strip_prefix("RESULT:") {
            if let Ok(bytes) = base64::engine::general_purpose::STANDARD.decode(encoded) {
                if let Ok(text) = String::from_utf8(bytes) {
                    if !text.trim().is_empty() { parts.push(text); }
                }
            }
        }
    }
    if parts.is_empty() {
        let reason = stderr.trim().chars().take(200).collect::<String>();
        return Err(if reason.is_empty() { "没有识别到语音内容".into() } else { format!("没有识别到语音内容：{reason}") });
    }
    Ok(parts.join(""))
}

pub fn trim_silence(mut audio: SynthOutput) -> SynthOutput {
    let threshold = 0.003f32;
    let Some(first) = audio.pcm.iter().position(|sample| sample.abs() > threshold) else { return audio; };
    let Some(last) = audio.pcm.iter().rposition(|sample| sample.abs() > threshold) else { return audio; };
    let pad = (audio.sample_rate as usize / 10).max(1);
    let start = first.saturating_sub(pad);
    let end = (last + pad).min(audio.pcm.len().saturating_sub(1));
    if end > start + audio.sample_rate as usize / 20 {
        audio.pcm = audio.pcm[start..=end].to_vec();
    }
    audio
}

pub fn normalize(mut audio: SynthOutput) -> Result<SynthOutput, String> {
    let rms = (audio.pcm.iter().map(|sample| (*sample as f64) * (*sample as f64)).sum::<f64>()
        / audio.pcm.len().max(1) as f64).sqrt();
    if rms < 0.0005 { return Err("VoxCPM2 输出接近静音，已拒绝该次合成".into()); }
    let peak = audio.pcm.iter().map(|sample| sample.abs()).fold(0.0f32, f32::max);
    let target_rms = 0.12f64;
    let mut gain = target_rms / rms;
    if peak > 0.0 { gain = gain.min(0.95 / peak as f64); }
    if gain > 8.0 { gain = 8.0; }
    for sample in &mut audio.pcm { *sample = (*sample as f64 * gain) as f32; }
    Ok(audio)
}

pub fn plausible_duration(audio: &SynthOutput, text: &str) -> bool {
    let seconds = audio.pcm.len() as f64 / audio.sample_rate.max(1) as f64;
    let expected = (text.chars().count() as f64 * 0.35).max(1.2);
    seconds >= 0.4 && seconds <= (expected * 2.5).min(15.0)
}

pub fn seed_for_preset(preset: &str) -> u32 {
    match preset {
        "gentle_female" => 73,
        "news_anchor" => 91,
        "english_female" => 131,
        _ => 42,
    }
}