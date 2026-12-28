package main

// 语音输入（听写）+ 语音通话的真实现：Windows 系统语音（SAPI，离线）。
//
// 两条链路走 /migration/voice，前端由 ui/voice-bridge.js 驱动
// （轮询 stt-poll 取事件）。
//
// 引擎选择（2026-12-26 服务器实测）：System.Speech zh-CN 识别器 +
// Microsoft Huihui Desktop 合成，TTS 生成 WAV、STT 转写 WAV 闭环已验。
// 大肥鱼走点击下载可选包（不塞安装包，见 wails_voice_pack.go）：说话包
// 约 8.9GB 权重 + 运行时，下载就绪后音色可选、通话 TTS 真走 IndexTTS-2
// 克隆；CPU 生成一句话约十几分钟（RTF 约 220）、有 NVIDIA 显卡快得多，
// 界面明说速度，不冒充实时。未下载时不可选并指引下载。VoxCPM2 走
// wails_voice_engine.go（voxcpm2-cli 本地推理），模型+引擎真就绪
// 才可选，缺失时明说缺啥并回退系统语音，不假装可用。

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errVoiceCallUnavailable = errors.New("voice call engine unavailable on this platform")

type voiceCallPrefs struct {
	Mode    string  `json:"mode"` // hands | ptt
	Rate    float64 `json:"rate"`
	VoiceID string  `json:"voice_id"`
}

type voiceRecognizerInfo struct {
	ID      string `json:"id"`
	Culture string `json:"culture"`
}

type voiceSystemVoice struct {
	Name    string `json:"name"`
	Culture string `json:"culture"`
	Enabled bool   `json:"enabled"`
}

type voiceProbe struct {
	Recognizers []voiceRecognizerInfo `json:"recognizers"`
	Voices      []voiceSystemVoice    `json:"voices"`
}

type voiceSTTEvent struct {
	Status     string  `json:"status"` // ready | partial | result | error
	Text       string  `json:"text,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Engine     string  `json:"engine,omitempty"`
}

// voiceCallDriver 隔离平台引擎；测试注入 fake 只验接口层，
// 真引擎验收看服务器 SAPI 实测记录（VOICE-CALL-NOTES.md）。
type voiceCallDriver interface {
	probe(ctx context.Context) (voiceProbe, error)
	synthesize(ctx context.Context, text, voiceID string, rate float64) (wav []byte, voiceUsed string, err error)
	startSTT(onEvent func(voiceSTTEvent)) (stop func(), err error)
	transcribe(ctx context.Context, wavPath string) (text string, confidence float64, err error)
	openMicSettings(ctx context.Context) error
}

type sttSession struct {
	stop   func()
	events []voiceSTTEvent
	done   bool
}

type voiceCallState struct {
	mu           sync.Mutex
	driver       voiceCallDriver
	settingsPath string
	prefs        voiceCallPrefs
	probeCache   *voiceProbe
	probeErr     string
	probeAt      time.Time
	stt          *sttSession
}

func newVoiceCallState(settingsPath string, driver voiceCallDriver) *voiceCallState {
	if driver == nil {
		driver = defaultVoiceCallDriver()
	}
	c := &voiceCallState{
		driver:       driver,
		settingsPath: settingsPath,
		prefs:        voiceCallPrefs{Mode: "hands", Rate: 1},
	}
	if data, err := os.ReadFile(settingsPath); err == nil {
		var p voiceCallPrefs
		if json.Unmarshal(data, &p) == nil && validVoiceMode(p.Mode) && validVoiceRate(p.Rate) {
			c.prefs = p
		}
	}
	return c
}

func validVoiceMode(m string) bool { return m == "hands" || m == "ptt" }
func validVoiceRate(r float64) bool {
	return r == 0.75 || r == 1 || r == 1.25 || r == 1.5
}

func (c *voiceCallState) probe(ctx context.Context) (voiceProbe, string) {
	c.mu.Lock()
	if c.probeCache != nil && time.Since(c.probeAt) < 5*time.Minute {
		p, e := *c.probeCache, c.probeErr
		c.mu.Unlock()
		return p, e
	}
	c.mu.Unlock()
	p, err := c.driver.probe(ctx)
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	c.mu.Lock()
	c.probeCache, c.probeErr, c.probeAt = &p, errText, time.Now()
	c.mu.Unlock()
	return p, errText
}

type voicePreset struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
	Note      string `json:"note,omitempty"`
}

type voiceCallStatus struct {
	RecognitionAvailable bool           `json:"recognition_available"`
	RecognitionEngine    string         `json:"recognition_engine"`
	RecognitionNote      string         `json:"recognition_note,omitempty"`
	TTSAvailable         bool           `json:"tts_available"`
	TTSEngine            string         `json:"tts_engine"`
	TTSEngineNote        string         `json:"tts_engine_note,omitempty"`
	Mode                 string         `json:"mode"`
	Rate                 float64        `json:"rate"`
	VoiceID              string         `json:"voice_id"`
	Presets              []voicePreset  `json:"presets"`
	Model                map[string]any `json:"model"`
	Dafeiyu              map[string]any `json:"dafeiyu"`
	Listening            bool           `json:"listening"`
}

// callStatus 组装通话状态。识别/合成是否可用以本机实测枚举为准，
// 枚举不到就如实报不可用并给原因，绝不写死 true。
func (s *voiceService) callStatus(ctx context.Context) voiceCallStatus {
	c := s.call
	probe, probeErr := c.probe(ctx)
	c.mu.Lock()
	prefs := c.prefs
	listening := c.stt != nil && !c.stt.done
	c.mu.Unlock()

	st := voiceCallStatus{
		Mode: prefs.Mode, Rate: prefs.Rate, VoiceID: prefs.VoiceID,
		Listening: listening,
	}
	for _, r := range probe.Recognizers {
		if strings.EqualFold(r.Culture, "zh-CN") {
			st.RecognitionAvailable = true
			st.RecognitionEngine = "Windows 系统语音识别（离线）"
			break
		}
	}
	if !st.RecognitionAvailable {
		st.RecognitionEngine = "未检测到中文语音识别"
		st.RecognitionNote = "需要 Windows 中文（简体）语音识别组件；可在系统设置里添加中文语音包，或先打字"
		if probeErr != "" {
			st.RecognitionNote = probeErr
		}
	}
	defaultVoice := ""
	for _, v := range probe.Voices {
		if !v.Enabled {
			continue
		}
		st.Presets = append(st.Presets, voicePreset{
			ID: v.Name, Label: v.Name + "（" + v.Culture + "）", Available: true,
		})
		if defaultVoice == "" || strings.EqualFold(v.Culture, "zh-CN") && !strings.Contains(defaultVoice, "Huihui") {
			if strings.EqualFold(v.Culture, "zh-CN") || defaultVoice == "" {
				defaultVoice = v.Name
			}
		}
	}
	if len(st.Presets) > 0 {
		st.TTSAvailable = true
		st.TTSEngine = "windows_system"
		st.TTSEngineNote = "Windows 系统语音合成（离线）"
	} else {
		st.TTSEngine = "unavailable"
		st.TTSEngineNote = "未检测到系统语音合成音色"
		if probeErr != "" {
			st.TTSEngineNote = probeErr
		}
	}
	if st.VoiceID == "" {
		st.VoiceID = defaultVoice
	}
	// 大肥鱼：可选包下载就绪才可选；未下载明说体积与下载入口。
	chain := s.Status()
	pack := s.packStatus()
	dafeiyuNote := "可选包未下载：说话包约 8.9GB + 运行时（不随安装包分发），在下方点下载；CPU 生成一句话约十几分钟，有 NVIDIA 显卡快得多"
	if pack.SpeakingReady {
		dafeiyuNote = "已下载可用（离线克隆）；CPU 生成一句话约十几分钟，有 NVIDIA 显卡快得多"
		// 已选大肥鱼时通话合成可用，哪怕系统音色枚举不到。
		st.TTSAvailable = true
		if st.VoiceID == "dafeiyu" {
			st.TTSEngine = "dafeiyu_indextts2"
			st.TTSEngineNote = "大肥鱼 IndexTTS-2 本地克隆（离线）"
		}
	}
	voxAvailable, voxNote := s.voxCPM2Availability()
	if voxAvailable {
		st.TTSAvailable = true
		if st.VoiceID == "voxcpm2" {
			st.TTSEngine = "voxcpm2"
			st.TTSEngineNote = voxNote
		}
	}
	st.Presets = append(st.Presets,
		voicePreset{ID: "dafeiyu", Label: "大肥鱼（离线克隆音色）", Available: pack.SpeakingReady,
			Note: dafeiyuNote},
		voicePreset{ID: "voxcpm2", Label: "生活静姐（VoxCPM2）", Available: voxAvailable,
			Note: voxNote},
	)
	st.Model = map[string]any{
		"state": pack.State, "ready": pack.SpeakingReady || pack.SingingReady,
		"percent": pack.Percent, "phase": pack.Phase, "file": pack.File,
		"done_bytes": pack.DoneBytes, "total_bytes": pack.TotalBytes,
		"speed_bps": pack.SpeedBps, "error": pack.Error, "pack": pack.Pack,
		"speaking_ready": pack.SpeakingReady, "singing_ready": pack.SingingReady,
		"runtime_ready": pack.RuntimeReady, "runtime_note": pack.RuntimeNote,
		"speaking_bytes": pack.SpeakingBytes, "singing_bytes": pack.SingingBytes,
		"license_note": pack.LicenseNote,
		"size_label":   "说话包约 8.9GB · 唱歌包约 0.7GB（另加共用运行时）",
		"files":        []any{},
	}
	st.Dafeiyu = map[string]any{
		"speaking_ready": pack.SpeakingReady,
		"singing_ready":  pack.SingingReady,
		"root":           chain.Root,
		"note":           dafeiyuNote,
	}
	return st
}

func (s *voiceService) callSet(ctx context.Context, mode string, rate *float64, voiceID *string) error {
	c := s.call
	c.mu.Lock()
	prefs := c.prefs
	c.mu.Unlock()
	if mode != "" {
		if !validVoiceMode(mode) {
			return errors.New("说话方式只能是免提或按住说话")
		}
		prefs.Mode = mode
	}
	if rate != nil {
		if !validVoiceRate(*rate) {
			return errors.New("语速档位不支持")
		}
		prefs.Rate = *rate
	}
	if voiceID != nil {
		if *voiceID == "voxcpm2" {
			if ok, note := s.voxCPM2Availability(); !ok {
				return errors.New(note)
			}
		}
		if *voiceID == "dafeiyu" && !s.packStatus().SpeakingReady {
			return errors.New("大肥鱼可选包还没下载就绪，先在下方点下载说话包")
		}
		st := s.callStatus(ctx)
		ok := false
		for _, p := range st.Presets {
			if p.ID == *voiceID && p.Available {
				ok = true
			}
		}
		if !ok {
			return errors.New("该音色在本机不可用")
		}
		prefs.VoiceID = *voiceID
	}
	c.mu.Lock()
	c.prefs = prefs
	c.mu.Unlock()
	if c.settingsPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.settingsPath), 0o700); err != nil {
		return err
	}
	data, _ := json.Marshal(prefs)
	return os.WriteFile(c.settingsPath, data, 0o600)
}

func (s *voiceService) callTTS(ctx context.Context, text string) (map[string]any, error) {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 2000 {
		return nil, errors.New("朗读文本不能为空且不超过 2000 字")
	}
	st := s.callStatus(ctx)
	if !st.TTSAvailable {
		return nil, errors.New("语音合成不可用：" + st.TTSEngineNote)
	}
	if st.VoiceID == "dafeiyu" {
		// 真克隆生成：CPU 可能十几分钟，前端说话态等待、可点按打断丢弃。
		// 单次生成上限 500 字，长回复截断朗读（全文在对话里）。
		if r := []rune(text); len(r) > 480 {
			text = string(r[:480])
		}
		outDir := filepath.Join(s.root, "output")
		_ = os.MkdirAll(outDir, 0o755)
		outPath := filepath.Join(outDir, fmt.Sprintf("call-tts-%d.wav", time.Now().UnixNano()))
		if err := s.Speak(ctx, text, outPath); err != nil {
			return nil, err
		}
		wav, err := os.ReadFile(outPath)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok": true, "mime": "audio/wav", "size": len(wav),
			"base64": base64.StdEncoding.EncodeToString(wav),
			"engine": "dafeiyu_indextts2", "voice": "dafeiyu",
		}, nil
	}
	if st.VoiceID == "voxcpm2" {
		// 真 VoxCPM2 本地推理；模型/引擎缺失时如实报错，不拿系统语音冒充。
		return s.synthesizeVoxCPM2(ctx, text, "life_jiejie", st.Rate)
	}
	wav, voiceUsed, err := s.call.driver.synthesize(ctx, text, st.VoiceID, st.Rate)
	if err != nil {
		return nil, err
	}
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, errors.New("语音合成没有产出有效音频")
	}
	return map[string]any{
		"ok": true, "mime": "audio/wav", "size": len(wav),
		"base64": base64.StdEncoding.EncodeToString(wav),
		"engine": "windows_system", "voice": voiceUsed,
	}, nil
}

// callSTTStart 启动听写并等引擎 ready/error，启动失败当场如实报错，
// 不让前端假装在听。已有会话时直接报已在听（听写与通话共用一台引擎）。
func (s *voiceService) callSTTStart(ctx context.Context) error {
	c := s.call
	c.mu.Lock()
	if c.stt != nil && !c.stt.done {
		c.mu.Unlock()
		return nil
	}
	sess := &sttSession{}
	c.stt = sess
	c.mu.Unlock()

	stop, err := c.driver.startSTT(func(ev voiceSTTEvent) {
		c.mu.Lock()
		sess.events = append(sess.events, ev)
		if ev.Status == "error" {
			sess.done = true
		}
		c.mu.Unlock()
	})
	if err != nil {
		c.mu.Lock()
		sess.done = true
		c.mu.Unlock()
		return err
	}
	c.mu.Lock()
	sess.stop = stop
	c.mu.Unlock()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, ev := range sess.events {
			if ev.Status == "ready" {
				c.mu.Unlock()
				return nil
			}
			if ev.Status == "error" {
				reason := ev.Reason
				c.mu.Unlock()
				s.callSTTStop()
				if reason == "" {
					reason = "语音识别启动失败"
				}
				return errors.New(reason)
			}
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			s.callSTTStop()
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	s.callSTTStop()
	return errors.New("语音识别启动超时，请检查麦克风是否可用")
}

func (s *voiceService) callSTTStop() {
	c := s.call
	c.mu.Lock()
	sess := c.stt
	var stop func()
	if sess != nil && !sess.done {
		sess.done = true
		stop = sess.stop
	}
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (s *voiceService) callSTTPoll() (events []voiceSTTEvent, listening bool) {
	c := s.call
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stt == nil {
		return nil, false
	}
	events = c.stt.events
	c.stt.events = nil
	return events, !c.stt.done
}

func (s *voiceService) callTranscribe(ctx context.Context, wavPath string) (map[string]any, error) {
	if strings.TrimSpace(wavPath) == "" {
		return nil, errors.New("需要提供 WAV 文件路径")
	}
	if _, err := parseWAVHeader(wavPath); err != nil {
		return nil, fmt.Errorf("音频文件无效: %w", err)
	}
	text, conf, err := s.call.driver.transcribe(ctx, wavPath)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "text": text, "confidence": conf, "engine": "windows_system"}, nil
}

// ---- Windows SAPI 驱动（PowerShell + System.Speech，文本走环境变量防注入）----

type windowsVoiceCallDriver struct {
	powershell string
}

func defaultVoiceCallDriver() voiceCallDriver {
	if runtime.GOOS == "windows" {
		return &windowsVoiceCallDriver{}
	}
	return unavailableVoiceCallDriver{reason: "语音输入/通话当前只在 Windows 上可用（系统语音引擎），当前平台 " + runtime.GOOS + " 暂不支持"}
}

type unavailableVoiceCallDriver struct{ reason string }

func (d unavailableVoiceCallDriver) probe(context.Context) (voiceProbe, error) {
	return voiceProbe{}, fmt.Errorf("%w: %s", errVoiceCallUnavailable, d.reason)
}
func (d unavailableVoiceCallDriver) synthesize(context.Context, string, string, float64) ([]byte, string, error) {
	return nil, "", fmt.Errorf("%w: %s", errVoiceCallUnavailable, d.reason)
}
func (d unavailableVoiceCallDriver) startSTT(func(voiceSTTEvent)) (func(), error) {
	return nil, fmt.Errorf("%w: %s", errVoiceCallUnavailable, d.reason)
}
func (d unavailableVoiceCallDriver) transcribe(context.Context, string) (string, float64, error) {
	return "", 0, fmt.Errorf("%w: %s", errVoiceCallUnavailable, d.reason)
}
func (d unavailableVoiceCallDriver) openMicSettings(context.Context) error {
	return fmt.Errorf("%w: %s", errVoiceCallUnavailable, d.reason)
}

func (d *windowsVoiceCallDriver) exe() string {
	if d.powershell != "" {
		return d.powershell
	}
	return "powershell.exe"
}

func (d *windowsVoiceCallDriver) run(ctx context.Context, script string, env ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.exe(), "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	hideConsole(cmd)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(stderr.String())
		if len(tail) > 800 {
			tail = tail[len(tail)-800:]
		}
		return "", fmt.Errorf("系统语音引擎失败: %w: %s", err, tail)
	}
	return strings.TrimSpace(stdout.String()), nil
}

const voiceProbeScript = `
[Console]::OutputEncoding=[Text.Encoding]::UTF8
$ProgressPreference='SilentlyContinue'
Add-Type -AssemblyName System.Speech
$recs=@([System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers() | ForEach-Object { @{id=$_.Id; culture=$_.Culture.Name} })
$s=New-Object System.Speech.Synthesis.SpeechSynthesizer
$voices=@($s.GetInstalledVoices() | ForEach-Object { @{name=$_.VoiceInfo.Name; culture=$_.VoiceInfo.Culture.Name; enabled=[bool]$_.Enabled} })
$s.Dispose()
@{recognizers=$recs; voices=$voices} | ConvertTo-Json -Compress -Depth 4
`

func (d *windowsVoiceCallDriver) probe(ctx context.Context) (voiceProbe, error) {
	out, err := d.run(ctx, voiceProbeScript)
	if err != nil {
		return voiceProbe{}, err
	}
	var p voiceProbe
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		return voiceProbe{}, fmt.Errorf("系统语音枚举结果无法解析: %w", err)
	}
	return p, nil
}

const voiceTTSScript = `
[Console]::OutputEncoding=[Text.Encoding]::UTF8
$ProgressPreference='SilentlyContinue'
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Speech
$s=New-Object System.Speech.Synthesis.SpeechSynthesizer
$want=$env:YANBAN_TTS_VOICE
$picked=$null
foreach($v in $s.GetInstalledVoices()){
  if($v.Enabled -and $want -and $v.VoiceInfo.Name -eq $want){ $picked=$v.VoiceInfo.Name; break }
}
if(-not $picked){
  foreach($v in $s.GetInstalledVoices()){
    if($v.Enabled -and $v.VoiceInfo.Culture.Name -eq 'zh-CN'){ $picked=$v.VoiceInfo.Name; break }
  }
}
if($picked){ $s.SelectVoice($picked) } else { $picked=$s.Voice.Name }
$s.Rate=[int]$env:YANBAN_TTS_RATE
$ms=New-Object System.IO.MemoryStream
$s.SetOutputToWaveStream($ms)
$s.Speak($env:YANBAN_TTS_TEXT)
$s.SetOutputToNull(); $s.Dispose()
[Console]::Out.WriteLine($picked)
[Console]::Out.WriteLine([Convert]::ToBase64String($ms.ToArray()))
`

func sapiRate(rate float64) int {
	switch rate {
	case 0.75:
		return -3
	case 1.25:
		return 3
	case 1.5:
		return 5
	default:
		return 0
	}
}

func (d *windowsVoiceCallDriver) synthesize(ctx context.Context, text, voiceID string, rate float64) ([]byte, string, error) {
	out, err := d.run(ctx, voiceTTSScript,
		"YANBAN_TTS_TEXT="+text,
		"YANBAN_TTS_VOICE="+voiceID,
		fmt.Sprintf("YANBAN_TTS_RATE=%d", sapiRate(rate)),
	)
	if err != nil {
		return nil, "", err
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 2 {
		return nil, "", errors.New("系统语音合成没有产出音频")
	}
	wav, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
	if err != nil {
		return nil, "", fmt.Errorf("系统语音合成音频无法解析: %w", err)
	}
	return wav, strings.TrimSpace(lines[0]), nil
}

// voiceSTTScript 与服务器文件输入实测版一致（ready/partial/result JSON 行），
// 产品路径不设 YANBAN_STT_WAV，走默认麦克风。
const voiceSTTScript = `
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$ProgressPreference='SilentlyContinue'
$ErrorActionPreference = 'Stop'
function Emit($obj) { [Console]::Out.WriteLine(($obj | ConvertTo-Json -Compress)); [Console]::Out.Flush() }
try {
  Add-Type -AssemblyName System.Speech
  $rec = [System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers() |
    Where-Object { $_.Culture.Name -eq 'zh-CN' } | Select-Object -First 1
  if (-not $rec) { Emit @{status='error'; reason='未检测到中文（简体）语音识别组件，请在系统设置里添加中文语音包'}; exit 2 }
  $e = New-Object System.Speech.Recognition.SpeechRecognitionEngine($rec)
  $wav = $env:YANBAN_STT_WAV
  if ($wav) { $e.SetInputToWaveFile($wav) } else { $e.SetInputToDefaultAudioDevice() }
  $e.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))
  Register-ObjectEvent -InputObject $e -EventName SpeechHypothesized -Action {
    $t = $Event.SourceEventArgs.Result.Text
    if ($t) { [Console]::Out.WriteLine((@{status='partial'; text=$t; engine='windows_system'} | ConvertTo-Json -Compress)); [Console]::Out.Flush() }
  } | Out-Null
  Register-ObjectEvent -InputObject $e -EventName SpeechRecognized -Action {
    $r = $Event.SourceEventArgs.Result
    if ($r -and $r.Text) { [Console]::Out.WriteLine((@{status='result'; text=$r.Text; confidence=[Math]::Round($r.Confidence,3); engine='windows_system'} | ConvertTo-Json -Compress)); [Console]::Out.Flush() }
  } | Out-Null
  Emit @{status='ready'; engine='windows_system'}
  if ($wav) { $e.RecognizeAsync() } else { $e.RecognizeAsync([System.Speech.Recognition.RecognizeMode]::Multiple) }
  $deadline = (Get-Date).AddMinutes(10)
  while ((Get-Date) -lt $deadline) {
    $ev = Wait-Event -Timeout 2
    if ($ev) { Remove-Event -EventIdentifier $ev.EventIdentifier -ErrorAction SilentlyContinue }
    if ($wav -and $e.AudioState -eq 'Stopped') { break }
  }
  try { $e.RecognizeAsyncCancel() } catch {}
  $e.Dispose()
} catch {
  Emit @{status='error'; reason=('语音识别启动失败：' + $_.Exception.Message + '（请确认麦克风已连接且研伴有麦克风权限）')}
  exit 1
}
`

func (d *windowsVoiceCallDriver) startSTT(onEvent func(voiceSTTEvent)) (func(), error) {
	cmd := exec.Command(d.exe(), "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(voiceSTTScript))
	hideConsole(cmd)
	cmd.Env = append(os.Environ(), "YANBAN_STT_WAV=")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("语音识别进程启动失败: %w", err)
	}
	var stopped atomic.Bool
	go func() {
		sawError := false
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			var ev voiceSTTEvent
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Status != "" {
				if ev.Status == "error" {
					sawError = true
				}
				onEvent(ev)
			}
		}
		_ = cmd.Wait()
		if !stopped.Load() && !sawError {
			onEvent(voiceSTTEvent{Status: "error", Reason: "语音识别已结束，请重新开始听写", Engine: "windows_system"})
		}
	}()
	return func() {
		stopped.Store(true)
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}, nil
}

const voiceTranscribeScript = `
[Console]::OutputEncoding=[Text.Encoding]::UTF8
$ProgressPreference='SilentlyContinue'
$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Speech
$rec=[System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers() |
  Where-Object { $_.Culture.Name -eq 'zh-CN' } | Select-Object -First 1
if(-not $rec){ throw '未检测到中文（简体）语音识别组件' }
$e=New-Object System.Speech.Recognition.SpeechRecognitionEngine($rec)
$e.SetInputToWaveFile($env:YANBAN_STT_WAV)
$e.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))
$texts=@(); $confs=@()
try{
  while($true){
    $r=$e.Recognize([TimeSpan]::FromSeconds(60))
    if($null -eq $r){ break }
    if($r.Text){ $texts += $r.Text; $confs += $r.Confidence }
  }
}catch{ }
$e.Dispose()
$conf=0; if($confs.Count){ $conf=($confs | Measure-Object -Average).Average }
@{text=($texts -join ''); confidence=[Math]::Round($conf,3)} | ConvertTo-Json -Compress
`

func (d *windowsVoiceCallDriver) transcribe(ctx context.Context, wavPath string) (string, float64, error) {
	out, err := d.run(ctx, voiceTranscribeScript, "YANBAN_STT_WAV="+wavPath)
	if err != nil {
		return "", 0, err
	}
	var r struct {
		Text       string  `json:"text"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return "", 0, fmt.Errorf("语音转写结果无法解析: %w", err)
	}
	return r.Text, r.Confidence, nil
}

func (d *windowsVoiceCallDriver) openMicSettings(ctx context.Context) error {
	_, err := d.run(ctx, "Start-Process 'ms-settings:privacy-microphone'")
	return err
}
