package main

// Go 重写 apps/yanban-desktop/src/voice_engine.rs（344 行，B40/B41
// 离线语音引擎）：VoxCPM2 本地推理走官方 llama.cpp-omni voxcpm2-cli，
// WAV 文件识别走 Windows 系统识别器（与麦克风管线同一引擎）。
//
// 模型包就绪判定只做 voice_model.rs 的状态子集（manifest 规格、
// 大小+已验证标记/SHA256 校验）；模型下载生命周期不在本组范围
// （voice_model.rs 属 A 类部分覆盖，下载动作未移植，如实标注）。
// 大肥鱼可选包在 wails_voice_pack_local.go，与本引擎互不冒充：
// VoxCPM2 未就绪时通话仍走系统语音并明说，不假装 VoxCPM2。
//
// 变速：Rust 版用 audio_stretch crate（WSOLA 类时域拉伸）；Go 版
// 自实现确定性 WSOLA（Hann 窗重叠相加+相关搜索），无新增依赖，
// 输出长度/静音拒绝/语速范围与 Rust 版一致，波形不逐样本等价。
// 所有子进程经 hiddenCommand，无黑框。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const voiceEngineName = "VoxCPM2 · llama.cpp-omni voxcpm2-cli"

// voiceEnginePowershell 对齐 powershell()：无黑框启动 PowerShell。
func voiceEnginePowershell(script string) *exec.Cmd {
	return hiddenCommand(context.Background(), "powershell",
		"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
}

// voiceEngineExePath 可注入以便测试 find_cli 的候选顺序。
var voiceEngineExePath = os.Executable

// findVoxCPM2CLI 对齐 find_cli()：环境变量 → 数据目录 voice-models/
// voice-engine → 程序目录及其 resources/voice-engine、父目录同名位置。
func findVoxCPM2CLI(dataDir string) (string, string) {
	var candidates []string
	if path := strings.TrimSpace(os.Getenv("YANBAN_VOXCPM2_CLI")); path != "" {
		candidates = append(candidates, path)
	}
	candidates = append(candidates,
		filepath.Join(dataDir, "voice-models", "voxcpm2-cli.exe"),
		filepath.Join(dataDir, "voice-engine", "voxcpm2-cli.exe"),
	)
	if exe, err := voiceEngineExePath(); err == nil {
		if dir := filepath.Dir(exe); dir != "" {
			candidates = append(candidates,
				filepath.Join(dir, "voxcpm2-cli.exe"),
				filepath.Join(dir, "voice-engine", "voxcpm2-cli.exe"),
				filepath.Join(dir, "resources", "voice-engine", "voxcpm2-cli.exe"),
			)
			if parent := filepath.Dir(dir); parent != dir {
				candidates = append(candidates,
					filepath.Join(parent, "resources", "voice-engine", "voxcpm2-cli.exe"),
					filepath.Join(parent, "voice-engine", "voxcpm2-cli.exe"),
				)
			}
		}
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, ""
		}
	}
	return "", "未找到 voxcpm2-cli 推理程序；VoxCPM2 模型下载后仍需随安装包提供该引擎，当前回退 Windows 系统语音（SAPI）"
}

func voicePresetStyle(preset string) string {
	switch preset {
	case "gentle_female":
		return "温柔安静、语速偏慢的年轻女性声音"
	case "news_anchor":
		return "专业新闻女播音员，吐字清晰、稳重"
	case "english_female":
		return "自然的美式英语女性声音"
	default:
		return "生活静姐：温柔亲切、生活化的年轻女性声音"
	}
}

func voiceRateStyle(rate float64) string {
	switch rate {
	case 0.75:
		return "语速慢"
	case 1.25:
		return "语速稍快"
	case 1.5:
		return "语速很快"
	default:
		return "语速正常"
	}
}

func voiceStyledText(text, preset string, rate float64) string {
	return fmt.Sprintf("(%s，%s)%s", voicePresetStyle(preset), voiceRateStyle(rate), text)
}

func voiceSeedForPreset(preset string) uint32 {
	switch preset {
	case "gentle_female":
		return 73
	case "news_anchor":
		return 91
	case "english_female":
		return 131
	default:
		return 42
	}
}

func voicePresetLabel(preset string) string {
	switch preset {
	case "gentle_female":
		return "温柔女声"
	case "news_anchor":
		return "新闻主播"
	case "english_female":
		return "英文女声"
	default:
		return "生活静姐"
	}
}

// ---------- WAV 解析/写入（parse_wav/write_wav） ----------

type voiceSynthOutput struct {
	SampleRate uint32
	PCM        []float32
}

func voiceEngineParseWAV(path string) (voiceSynthOutput, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return voiceSynthOutput{}, errors.New("无法读取合成音频")
	}
	return voiceEngineParseWAVBytes(raw)
}

func voiceEngineParseWAVBytes(raw []byte) (voiceSynthOutput, error) {
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return voiceSynthOutput{}, errors.New("音频不是有效的 WAV 文件")
	}
	var sampleRate uint32
	var channels, bits, format uint16
	var data []byte
	offset := 12
	for offset+8 <= len(raw) {
		id := string(raw[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		bodyStart := offset + 8
		bodyEnd := bodyStart + size
		if bodyEnd > len(raw) || bodyEnd < bodyStart {
			bodyEnd = len(raw)
		}
		switch id {
		case "fmt ":
			if size >= 16 && bodyStart+16 <= len(raw) {
				format = binary.LittleEndian.Uint16(raw[bodyStart:])
				channels = binary.LittleEndian.Uint16(raw[bodyStart+2:])
				sampleRate = binary.LittleEndian.Uint32(raw[bodyStart+4:])
				bits = binary.LittleEndian.Uint16(raw[bodyStart+14:])
			}
		case "data":
			data = raw[bodyStart:bodyEnd]
		}
		offset = bodyEnd + (size & 1)
	}
	if data == nil {
		return voiceSynthOutput{}, errors.New("WAV 缺少音频数据")
	}
	if channels == 0 || sampleRate == 0 {
		return voiceSynthOutput{}, errors.New("WAV 格式信息不完整")
	}
	ch := int(channels)
	var pcm []float32
	switch {
	case format == 1 && bits == 16:
		frames := len(data) / 2 / ch
		pcm = make([]float32, 0, frames)
		for frame := 0; frame < frames; frame++ {
			var sum float32
			for c := 0; c < ch; c++ {
				idx := (frame*ch + c) * 2
				if idx+1 >= len(data) {
					break
				}
				sum += float32(int16(binary.LittleEndian.Uint16(data[idx:]))) / 32768.0
			}
			pcm = append(pcm, sum/float32(ch))
		}
	case format == 3 && bits == 32:
		frames := len(data) / 4 / ch
		pcm = make([]float32, 0, frames)
		for frame := 0; frame < frames; frame++ {
			var sum float32
			for c := 0; c < ch; c++ {
				idx := (frame*ch + c) * 4
				if idx+3 >= len(data) {
					break
				}
				sum += math.Float32frombits(binary.LittleEndian.Uint32(data[idx:]))
			}
			pcm = append(pcm, sum/float32(ch))
		}
	default:
		return voiceSynthOutput{}, fmt.Errorf("不支持的 WAV 编码：format=%d bits=%d", format, bits)
	}
	return voiceSynthOutput{SampleRate: sampleRate, PCM: pcm}, nil
}

func voiceEngineWriteWAV(path string, output voiceSynthOutput) error {
	dataLen := len(output.PCM) * 2
	buf := bytes.NewBuffer(make([]byte, 0, 44+dataLen))
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(36+dataLen))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, output.SampleRate)
	_ = binary.Write(buf, binary.LittleEndian, output.SampleRate*2)
	_ = binary.Write(buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataLen))
	for _, sample := range output.PCM {
		clamped := math.Max(-1, math.Min(1, float64(sample)))
		_ = binary.Write(buf, binary.LittleEndian, int16(math.Round(clamped*32767)))
	}
	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return errors.New("无法创建语音目录")
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return errors.New("无法写入合成音频")
	}
	return nil
}

// ---------- 音频后处理（trim_silence/normalize/plausible/stretch） ----------

func voiceTrimSilence(audio voiceSynthOutput) voiceSynthOutput {
	const threshold = 0.003
	first, last := -1, -1
	for i, s := range audio.PCM {
		if math.Abs(float64(s)) > threshold {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return audio
	}
	pad := int(audio.SampleRate) / 10
	if pad < 1 {
		pad = 1
	}
	start := first - pad
	if start < 0 {
		start = 0
	}
	end := last + pad
	if end > len(audio.PCM)-1 {
		end = len(audio.PCM) - 1
	}
	if end > start+int(audio.SampleRate)/20 {
		audio.PCM = append([]float32{}, audio.PCM[start:end+1]...)
	}
	return audio
}

func voiceNormalize(audio voiceSynthOutput) (voiceSynthOutput, error) {
	var sum float64
	for _, s := range audio.PCM {
		sum += float64(s) * float64(s)
	}
	denom := float64(len(audio.PCM))
	if denom < 1 {
		denom = 1
	}
	rms := math.Sqrt(sum / denom)
	if rms < 0.0005 {
		return voiceSynthOutput{}, errors.New("VoxCPM2 输出接近静音，已拒绝该次合成")
	}
	var peak float32
	for _, s := range audio.PCM {
		if a := float32(math.Abs(float64(s))); a > peak {
			peak = a
		}
	}
	gain := 0.12 / rms
	if peak > 0 {
		gain = math.Min(gain, 0.95/float64(peak))
	}
	if gain > 8 {
		gain = 8
	}
	out := voiceSynthOutput{SampleRate: audio.SampleRate, PCM: make([]float32, len(audio.PCM))}
	for i, s := range audio.PCM {
		out.PCM[i] = float32(float64(s) * gain)
	}
	return out, nil
}

func voicePlausibleDuration(audio voiceSynthOutput, text string) bool {
	sr := float64(audio.SampleRate)
	if sr < 1 {
		sr = 1
	}
	seconds := float64(len(audio.PCM)) / sr
	expected := math.Max(float64(utf8.RuneCountInString(text))*0.35, 1.2)
	return seconds >= 0.4 && seconds <= math.Min(expected*2.5, 15.0)
}

// voiceStretch 对齐 stretch()：rate=1 或空音频原样返回，
// [0.5,2.0] 外报错，输出全静音报错。WSOLA 时域拉伸保音高。
func voiceStretch(input voiceSynthOutput, rate float64) (voiceSynthOutput, error) {
	if math.Abs(rate-1.0) < float64(math.SmallestNonzeroFloat32) || len(input.PCM) == 0 {
		return voiceSynthOutput{SampleRate: input.SampleRate,
			PCM: append([]float32{}, input.PCM...)}, nil
	}
	if math.IsNaN(rate) || rate < 0.5 || rate > 2.0 {
		return voiceSynthOutput{}, errors.New("语速超出支持范围")
	}
	outputLen := int(math.Round(float64(len(input.PCM)) / rate))
	if outputLen < 1 {
		outputLen = 1
	}
	pcm := voiceWSOLA(input.PCM, outputLen, rate)
	if len(pcm) > outputLen {
		pcm = pcm[:outputLen]
	}
	silent := true
	for _, s := range pcm {
		if math.Abs(float64(s)) >= 1e-9 {
			silent = false
			break
		}
	}
	if silent {
		return voiceSynthOutput{}, errors.New("语速处理没有产生音频")
	}
	return voiceSynthOutput{SampleRate: input.SampleRate, PCM: pcm}, nil
}

func voiceWSOLA(input []float32, outputLen int, rate float64) []float32 {
	const window = 1024
	const hopOut = 256
	if len(input) < window {
		// 极短音频窗口放不下：线性插值重采样兜底（音高随之变化）。
		out := make([]float32, outputLen)
		for i := range out {
			pos := float64(i) * rate
			lo := int(pos)
			if lo >= len(input)-1 {
				out[i] = input[len(input)-1]
				continue
			}
			frac := float32(pos - float64(lo))
			out[i] = input[lo]*(1-frac) + input[lo+1]*frac
		}
		return out
	}
	hann := make([]float64, window)
	for i := range hann {
		hann[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(window-1))
	}
	out := make([]float64, outputLen+window)
	weights := make([]float64, outputLen+window)
	hopIn := float64(hopOut) * rate
	overlap := window - hopOut
	search := hopOut // 相关搜索半径
	inPos := 0.0
	outPos := 0
	first := true
	for outPos < outputLen {
		center := int(math.Round(inPos))
		best := center
		if !first {
			// 在期望位置附近找与已合成尾部最相关的片段（WSOLA）。
			bestScore := math.Inf(-1)
			lo := center - search
			if lo < 0 {
				lo = 0
			}
			hi := center + search
			if hi > len(input)-window {
				hi = len(input) - window
			}
			for cand := lo; cand <= hi; cand++ {
				var score float64
				for i := 0; i < overlap; i++ {
					score += out[outPos+i] * float64(input[cand+i])
				}
				if score > bestScore {
					bestScore, best = score, cand
				}
			}
		}
		if best > len(input)-window {
			best = len(input) - window
		}
		if best < 0 {
			best = 0
		}
		for i := 0; i < window && outPos+i < len(out); i++ {
			out[outPos+i] += float64(input[best+i]) * hann[i]
			weights[outPos+i] += hann[i]
		}
		first = false
		inPos += hopIn
		outPos += hopOut
		if inPos >= float64(len(input)-window) && outPos < outputLen {
			// 输入已到尾：剩余输出用末段补齐后截断到 outputLen。
			inPos = float64(len(input) - window)
		}
	}
	pcm := make([]float32, outputLen)
	for i := range pcm {
		if weights[i] > 1e-9 {
			pcm[i] = float32(out[i] / weights[i])
		}
	}
	return pcm
}

// ---------- voxcpm2-cli 推理（run_cli） ----------

type voiceCappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	cap int
}

func (b *voiceCappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.cap - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *voiceCappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func voiceFirstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// runVoxCPM2CLI 对齐 run_cli()：参数与超时/错误文案一致，无黑框。
func runVoxCPM2CLI(ctx context.Context, cli, baseModel, acousticModel, text, out string, seed uint32, timeout time.Duration) error {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := hiddenCommand(runCtx, cli,
		"-t", text,
		"-o", out,
		"--cpu",
		"--seed", fmt.Sprint(seed),
		"--timesteps", "10",
		"--cfg", "1.0",
		"--temperature", "1.0",
		baseModel, acousticModel,
	)
	cmd.Stdin = nil
	stdout := &voiceCappedBuffer{cap: 256 * 1024}
	stderr := &voiceCappedBuffer{cap: 256 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("无法启动 VoxCPM2 推理引擎：%v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			detail := voiceFirstRunes(strings.TrimSpace(stderr.String()), 500)
			if detail == "" {
				detail = voiceFirstRunes(strings.TrimSpace(stdout.String()), 500)
			}
			return fmt.Errorf("VoxCPM2 推理失败：%s", detail)
		}
		if info, err := os.Stat(out); err != nil || !info.Mode().IsRegular() {
			return errors.New("VoxCPM2 推理没有输出音频")
		}
		return nil
	case <-runCtx.Done():
		killTree(cmd)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			// 孙进程占着输出管道时不无限等（Rust 版 kill+wait 只等子进程）。
		}
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ctx.Err()
		}
		return fmt.Errorf("VoxCPM2 推理超过 %d 秒，已终止", int(timeout.Seconds()))
	}
}

// ---------- WAV 转写（transcribe_wav） ----------

const voiceTranscribeWAVScript = "Add-Type -AssemblyName System.Speech\n" +
	"[Console]::OutputEncoding=[Text.Encoding]::UTF8\n" +
	"$rec=New-Object System.Speech.Recognition.SpeechRecognitionEngine\n" +
	"$rec.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))\n" +
	"$rec.SetInputToWaveFile($env:YANBAN_STT_WAV)\n" +
	"try{while($true){$r=$rec.Recognize([TimeSpan]::FromSeconds(10));if($null -eq $r){break};[Console]::Out.WriteLine('RESULT:'+[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($r.Text)));[Console]::Out.Flush()}}catch{}\n" +
	"[Console]::Out.WriteLine('DONE')\n" +
	"$rec.Dispose()\n"

// voiceTranscribeWAV 对齐 transcribe_wav()。已有 driver.transcribe
// （zh-CN 识别器+置信度）与之等价，本函数保留 Rust 原口径供
// transcribe-wav action 使用。
func voiceTranscribeWAV(ctx context.Context, path string, timeout time.Duration) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("找不到要识别的语音文件")
	}
	if info.Size() == 0 || info.Size() > 50*1024*1024 {
		return "", errors.New("语音文件为空或过大（上限 50MB）")
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := hiddenCommand(runCtx, "powershell",
		"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", voiceTranscribeWAVScript)
	cmd.Env = append(os.Environ(), "YANBAN_STT_WAV="+path)
	stdout := &voiceCappedBuffer{cap: 4 * 1024 * 1024}
	stderr := &voiceCappedBuffer{cap: 256 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return "", errors.New("无法启动 Windows 语音识别")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return "", fmt.Errorf("Windows 语音识别失败：%s",
				voiceFirstRunes(strings.TrimSpace(stderr.String()), 300))
		}
	case <-runCtx.Done():
		killTree(cmd)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			// 孙进程占着输出管道时不无限等（Rust 版 kill+wait 只等子进程）。
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("语音识别超过 %d 秒，已终止", int(timeout.Seconds()))
	}
	var parts []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		encoded, ok := strings.CutPrefix(strings.TrimSpace(line), "RESULT:")
		if !ok {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err == nil && strings.TrimSpace(string(raw)) != "" {
			parts = append(parts, string(raw))
		}
	}
	if len(parts) == 0 {
		reason := voiceFirstRunes(strings.TrimSpace(stderr.String()), 200)
		if reason == "" {
			return "", errors.New("没有识别到语音内容")
		}
		return "", fmt.Errorf("没有识别到语音内容：%s", reason)
	}
	return strings.Join(parts, ""), nil
}

// ---------- VoxCPM2 模型包状态子集（voice_model.rs manifest/status） ----------

type voxCPM2ModelFile struct {
	ID       string `json:"id"`
	FileName string `json:"file_name"`
	Size     uint64 `json:"size"`
	SHA256   string `json:"sha256"`
	URL      string `json:"url"`
	Mirror   string `json:"mirror_url"`
}

func voxCPM2DefaultManifest() []voxCPM2ModelFile {
	return []voxCPM2ModelFile{
		{
			ID: "baselm", FileName: "VoxCPM2-BaseLM-Q8_0.gguf",
			Size:   1_727_309_920,
			SHA256: "0113177abd11303503bf0b705e1613ec5f0a8508cc74a7dfd0f99312b962a962",
			URL:    "https://huggingface.co/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-BaseLM-Q8_0.gguf",
			Mirror: "https://hf-mirror.com/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-BaseLM-Q8_0.gguf",
		},
		{
			ID: "acoustic", FileName: "VoxCPM2-Acoustic-F16.gguf",
			Size:   1_825_096_352,
			SHA256: "5bde898488ad635ff55d24da53543768fa33d5e5cdc538ce190e5ef831038e85",
			URL:    "https://huggingface.co/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-Acoustic-F16.gguf",
			Mirror: "https://hf-mirror.com/DennisHuang648/VoxCPM2-GGUF/resolve/main/VoxCPM2-Acoustic-F16.gguf",
		},
	}
}

func voxCPM2Manifest() []voxCPM2ModelFile {
	if path := os.Getenv("YANBAN_VOICE_MODEL_MANIFEST"); path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var manifest struct {
				Files []voxCPM2ModelFile `json:"files"`
			}
			if json.Unmarshal(raw, &manifest) == nil && len(manifest.Files) > 0 {
				return manifest.Files
			}
		}
	}
	return voxCPM2DefaultManifest()
}

func voxCPM2HumanSize(size uint64) string {
	switch {
	case size >= 1_073_741_824:
		return fmt.Sprintf("约 %.2f GB", float64(size)/1_073_741_824)
	case size >= 1_048_576:
		return fmt.Sprintf("约 %.1f MB", float64(size)/1_048_576)
	case size >= 1024:
		return fmt.Sprintf("约 %.1f KB", float64(size)/1024)
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func voxCPM2ValidSHA(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func voxCPM2SHA256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法打开音色模型文件")
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", errors.New("读取音色模型文件失败")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// voxCPM2FileVerified 对齐 file_verified()：大小对且标记对即过；
// 无标记时真算 SHA256，通过后写标记。full=false 时只查大小+标记
// （状态轮询不哈希 3.5GB 文件）。
func voxCPM2FileVerified(dir string, spec voxCPM2ModelFile, full bool) bool {
	path := filepath.Join(dir, spec.FileName)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != spec.Size {
		return false
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".verified-"+spec.ID+".json")); err == nil {
		var marker struct {
			SHA256 string `json:"sha256"`
		}
		if json.Unmarshal(raw, &marker) == nil &&
			strings.EqualFold(marker.SHA256, spec.SHA256) {
			return true
		}
	}
	if !full || !voxCPM2ValidSHA(spec.SHA256) {
		return false
	}
	sum, err := voxCPM2SHA256File(path)
	if err != nil || !strings.EqualFold(sum, spec.SHA256) {
		return false
	}
	marker, _ := json.Marshal(map[string]any{
		"sha256": strings.ToLower(spec.SHA256), "len": spec.Size,
	})
	_ = os.WriteFile(filepath.Join(dir, ".verified-"+spec.ID+".json"), marker, 0o644)
	return true
}

type voxCPM2ModelStatus struct {
	State           string           `json:"state"`
	Ready           bool             `json:"ready"`
	Percent         int              `json:"percent"`
	DownloadedBytes uint64           `json:"downloaded_bytes"`
	TotalBytes      uint64           `json:"total_bytes"`
	SizeLabel       string           `json:"size_label"`
	Error           string           `json:"error"`
	Files           []map[string]any `json:"files"`
	ModelPath       string           `json:"model_path"`
	EngineNote      string           `json:"engine_note"`
	RequiredBytes   uint64           `json:"required_bytes"`
}

// voxCPM2Status 对齐 VoiceModelStatus 的只读子集（无下载相位：
// state 仅 ready/partial/not_downloaded，下载生命周期未移植）。
func voxCPM2Status(dataDir string, full bool) voxCPM2ModelStatus {
	dir := filepath.Join(dataDir, "voice-models")
	specs := voxCPM2Manifest()
	var total, downloaded uint64
	ready := len(specs) > 0
	files := make([]map[string]any, 0, len(specs))
	for _, spec := range specs {
		total += spec.Size
		path := filepath.Join(dir, spec.FileName)
		verified := voxCPM2FileVerified(dir, spec, full)
		if !verified {
			ready = false
		}
		var have uint64
		if info, err := os.Stat(path); err == nil {
			have = uint64(info.Size())
		} else if info, err := os.Stat(path + ".part"); err == nil {
			have = uint64(info.Size())
		}
		if have > spec.Size {
			have = spec.Size
		}
		downloaded += have
		var partial uint64
		if info, err := os.Stat(path + ".part"); err == nil {
			partial = uint64(info.Size())
		}
		files = append(files, map[string]any{
			"id": spec.ID, "file_name": spec.FileName, "size": spec.Size,
			"size_label": voxCPM2HumanSize(spec.Size),
			"downloaded": verified, "partial_bytes": partial,
		})
	}
	state := "not_downloaded"
	if ready {
		state = "ready"
	} else if downloaded > 0 {
		state = "partial"
	}
	percent := 0
	if total > 0 {
		percent = int(downloaded * 100 / total)
		if percent > 100 {
			percent = 100
		}
	}
	required := uint64(0)
	if total > downloaded {
		required = total - downloaded
	}
	return voxCPM2ModelStatus{
		State: state, Ready: ready, Percent: percent,
		DownloadedBytes: downloaded, TotalBytes: total,
		SizeLabel: voxCPM2HumanSize(total), Files: files,
		ModelPath: dir, RequiredBytes: required,
		EngineNote: "VoxCPM2 神经语音模型；模型未就绪时回退 Windows 离线系统语音（SAPI）",
	}
}

// ---------- 接线现有语音服务 ----------

// voiceDataDir：voiceService.root 是 <data>/voice-dafeiyu，
// VoxCPM2 模型/引擎在 <data>/voice-models（Rust data_dir 口径）。
func (s *voiceService) voiceDataDir() string {
	return filepath.Dir(s.root)
}

// voxCPM2Availability 供通话状态/选音色用：模型（大小+标记）与
// 引擎都真在才可用，缺啥明说啥。
func (s *voiceService) voxCPM2Availability() (bool, string) {
	dataDir := s.voiceDataDir()
	model := voxCPM2Status(dataDir, false)
	cli, cliNote := findVoxCPM2CLI(dataDir)
	switch {
	case model.Ready && cli != "":
		return true, "VoxCPM2 本地推理（" + voiceEngineName + "，离线合成）"
	case model.Ready:
		return false, cliNote
	default:
		return false, "VoxCPM2 模型未下载（" + model.SizeLabel + "），当前回退 Windows 系统语音（SAPI）；把模型文件放到 " + model.ModelPath + " 并提供 voxcpm2-cli 引擎后可用"
	}
}

// voxCPM2EngineInfo 对齐 task18 voice_engine_info 的 VoxCPM2 部分
// （识别器枚举已有 callStatus 覆盖，不重复跑 PowerShell）。
func (s *voiceService) voxCPM2EngineInfo() map[string]any {
	dataDir := s.voiceDataDir()
	model := voxCPM2Status(dataDir, true)
	cli, cliNote := findVoxCPM2CLI(dataDir)
	engine := "sapi_fallback"
	note := "VoxCPM2 模型未下载，当前回退 Windows 系统语音（SAPI）；下载模型并安装推理引擎后使用本地 VoxCPM2"
	if model.Ready && cli != "" {
		engine = "voxcpm2"
		note = "VoxCPM2 本地推理（" + voiceEngineName + "，离线合成）"
	} else if model.Ready {
		engine = "unavailable"
		note = cliNote
	}
	model.EngineNote = note
	return map[string]any{
		"ok": true, "tts_engine": engine, "tts_engine_note": note,
		"voxcpm2_ready": model.Ready, "voxcpm2_cli": cli,
		"voxcpm2_cli_note": cliNote, "engine": voiceEngineName,
		"model": model, "platform": runtime.GOOS,
	}
}

// synthesizeVoxCPM2 对齐 task18 synthesize_voxcpm()：两次尝试
// （seed、seed+1000），裁静音/时长合理/归一化后变速写回。
func (s *voiceService) synthesizeVoxCPM2(ctx context.Context, text, preset string, rate float64) (map[string]any, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("没有可合成的文字")
	}
	if utf8.RuneCountInString(text) > 2000 {
		return nil, errors.New("单次语音合成最多 2000 字")
	}
	if preset == "" {
		preset = "life_jiejie"
	}
	if rate == 0 {
		rate = 1
	}
	dataDir := s.voiceDataDir()
	model := voxCPM2Status(dataDir, true)
	if !model.Ready {
		return nil, errors.New("VoxCPM2 模型未下载或未通过校验，当前请用系统语音；模型目录 " + model.ModelPath)
	}
	cli, cliNote := findVoxCPM2CLI(dataDir)
	if cli == "" {
		return nil, errors.New(cliNote)
	}
	dir := filepath.Join(dataDir, "voice-models")
	var base, acoustic string
	for _, spec := range voxCPM2Manifest() {
		switch spec.ID {
		case "baselm":
			base = filepath.Join(dir, spec.FileName)
		case "acoustic":
			acoustic = filepath.Join(dir, spec.FileName)
		}
	}
	if base == "" {
		return nil, errors.New("VoxCPM2 BaseLM 模型文件缺失")
	}
	if acoustic == "" {
		return nil, errors.New("VoxCPM2 Acoustic 模型文件缺失")
	}
	for _, p := range []string{base, acoustic} {
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("VoxCPM2 模型文件不完整，请重新下载")
		}
	}
	out := filepath.Join(dataDir, "voice", fmt.Sprintf("voxcpm-%d.wav", time.Now().UnixMilli()))
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return nil, errors.New("无法创建语音目录")
	}
	seed := voiceSeedForPreset(preset)
	var audio *voiceSynthOutput
	lastError := ""
	for attempt := 0; attempt < 2; attempt++ {
		attemptSeed := seed + uint32(attempt*1000)
		if err := runVoxCPM2CLI(ctx, cli, base, acoustic, text, out, attemptSeed, 900*time.Second); err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			lastError = err.Error()
			continue
		}
		parsed, err := voiceEngineParseWAV(out)
		if err != nil {
			lastError = err.Error()
			continue
		}
		parsed = voiceTrimSilence(parsed)
		if !voicePlausibleDuration(parsed, text) {
			sr := float64(parsed.SampleRate)
			if sr < 1 {
				sr = 1
			}
			lastError = fmt.Sprintf("VoxCPM2 输出时长异常（%.2f 秒）", float64(len(parsed.PCM))/sr)
			continue
		}
		normalized, err := voiceNormalize(parsed)
		if err != nil {
			lastError = err.Error()
			continue
		}
		audio = &normalized
		break
	}
	if audio == nil {
		if lastError == "" {
			lastError = "VoxCPM2 推理没有产生可用音频"
		}
		return nil, errors.New(lastError)
	}
	stretched, err := voiceStretch(*audio, rate)
	if err != nil {
		return nil, err
	}
	if err := voiceEngineWriteWAV(out, stretched); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return nil, errors.New("无法读取合成音频")
	}
	if len(raw) < 2000 {
		return nil, errors.New("VoxCPM2 合成返回空音频")
	}
	sr := uint64(stretched.SampleRate)
	if sr < 1 {
		sr = 1
	}
	return map[string]any{
		"ok": true, "path": out,
		"base64": base64.StdEncoding.EncodeToString(raw),
		"mime":   "audio/wav", "size": len(raw),
		"voice":       "VoxCPM2 · " + voicePresetLabel(preset),
		"rate":        rate,
		"engine":      "voxcpm2",
		"engine_note": "VoxCPM2 本地推理（" + voiceEngineName + "，离线合成）",
		"duration_ms": uint64(len(stretched.PCM)) * 1000 / sr,
	}, nil
}
