package main

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVoiceCallDriver 只验接口层逻辑；真 SAPI 引擎验收见 VOICE-CALL-NOTES.md
// 的服务器实测（Huihui TTS + zh-CN STT 闭环），假驱动成功不等于真机验收。
type fakeVoiceCallDriver struct {
	probeResult voiceProbe
	probeErr    error
	sttEvents   []voiceSTTEvent
	stopped     bool
}

func (f *fakeVoiceCallDriver) probe(context.Context) (voiceProbe, error) {
	return f.probeResult, f.probeErr
}
func (f *fakeVoiceCallDriver) synthesize(_ context.Context, _, voiceID string, _ float64) ([]byte, string, error) {
	if voiceID == "" {
		voiceID = "Microsoft Huihui Desktop"
	}
	return minimalWAVBytes(), voiceID, nil
}
func (f *fakeVoiceCallDriver) startSTT(onEvent func(voiceSTTEvent)) (func(), error) {
	for _, ev := range f.sttEvents {
		onEvent(ev)
	}
	return func() { f.stopped = true }, nil
}
func (f *fakeVoiceCallDriver) transcribe(context.Context, string) (string, float64, error) {
	return "你好主人", 0.42, nil
}
func (f *fakeVoiceCallDriver) openMicSettings(context.Context) error { return nil }

func newTestVoiceService(t *testing.T, driver voiceCallDriver) *voiceService {
	t.Helper()
	root := filepath.Join(t.TempDir(), "voice-dafeiyu")
	s := newVoiceService(root, &fakeVoiceRunner{})
	s.call = newVoiceCallState(filepath.Join(filepath.Dir(root), "voice-call.json"), driver)
	return s
}

func zhProbe() voiceProbe {
	return voiceProbe{
		Recognizers: []voiceRecognizerInfo{{ID: "MS-2052-80-DESK", Culture: "zh-CN"}},
		Voices: []voiceSystemVoice{
			{Name: "Microsoft Huihui Desktop", Culture: "zh-CN", Enabled: true},
			{Name: "Microsoft Zira Desktop", Culture: "en-US", Enabled: true},
		},
	}
}

func TestVoiceCallStatusHonestPresets(t *testing.T) {
	s := newTestVoiceService(t, &fakeVoiceCallDriver{probeResult: zhProbe()})
	st := s.callStatus(context.Background())
	if !st.RecognitionAvailable || !st.TTSAvailable {
		t.Fatalf("zh probe must be available: %+v", st)
	}
	if st.VoiceID != "Microsoft Huihui Desktop" {
		t.Fatalf("default voice must prefer zh: %q", st.VoiceID)
	}
	byID := map[string]voicePreset{}
	for _, p := range st.Presets {
		byID[p.ID] = p
	}
	// 大肥鱼未下载可选包：不可选且明说下载入口，不许冒充通话音色；
	// VoxCPM2 模型/引擎未就绪：明说未下载+回退系统语音，不冒充可用。
	if p := byID["dafeiyu"]; p.Available || !strings.Contains(p.Note, "可选包未下载") {
		t.Fatalf("dafeiyu preset must be download-gated: %+v", p)
	}
	if p := byID["voxcpm2"]; p.Available || !strings.Contains(p.Note, "模型未下载") || !strings.Contains(p.Note, "回退") {
		t.Fatalf("voxcpm2 preset must be honestly unavailable: %+v", p)
	}
	if st.Model["ready"] != false || st.Model["speaking_ready"] != false {
		t.Fatalf("model box must be honest: %+v", st.Model)
	}
}

func TestVoiceCallStatusUnavailableWhenNoZhRecognizer(t *testing.T) {
	s := newTestVoiceService(t, &fakeVoiceCallDriver{probeResult: voiceProbe{
		Voices: []voiceSystemVoice{{Name: "Microsoft Zira Desktop", Culture: "en-US", Enabled: true}},
	}})
	st := s.callStatus(context.Background())
	if st.RecognitionAvailable {
		t.Fatal("no zh recognizer must report unavailable, not fake true")
	}
	if st.RecognitionNote == "" {
		t.Fatal("unavailable must carry a reason")
	}
	// 枚举失败（如非 Windows）同样如实报，不写死可用。
	s2 := newTestVoiceService(t, &fakeVoiceCallDriver{probeErr: errors.New("not windows")})
	st2 := s2.callStatus(context.Background())
	if st2.RecognitionAvailable || st2.TTSAvailable || !strings.Contains(st2.TTSEngineNote, "not windows") {
		t.Fatalf("probe failure must surface: %+v", st2)
	}
}

func TestVoiceCallTTSAndSetPersist(t *testing.T) {
	s := newTestVoiceService(t, &fakeVoiceCallDriver{probeResult: zhProbe()})
	out, err := s.callTTS(context.Background(), "你好主人")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(out["base64"].(string))
	if err != nil || string(raw[0:4]) != "RIFF" {
		t.Fatalf("tts must return wav base64: %v", err)
	}
	if _, err := s.callTTS(context.Background(), "  "); err == nil {
		t.Fatal("empty tts text accepted")
	}
	rate := 1.25
	voice := "Microsoft Zira Desktop"
	if err := s.callSet(context.Background(), "ptt", &rate, &voice); err != nil {
		t.Fatal(err)
	}
	// 重读设置文件：重启后保持。
	s2 := newVoiceService(s.root, &fakeVoiceRunner{})
	if s2.call.prefs.Mode != "ptt" || s2.call.prefs.Rate != 1.25 || s2.call.prefs.VoiceID != voice {
		t.Fatalf("prefs not persisted: %+v", s2.call.prefs)
	}
	// 即将推出音色不可选；坏档位拒绝。
	bad := "dafeiyu"
	if err := s.callSet(context.Background(), "", nil, &bad); err == nil || !strings.Contains(err.Error(), "还没下载") {
		t.Fatalf("dafeiyu preset must be refused before download: %v", err)
	}
	badRate := 2.0
	if err := s.callSet(context.Background(), "bogus", &badRate, nil); err == nil {
		t.Fatal("invalid mode/rate accepted")
	}
}

func TestVoiceCallSTTStartPollStop(t *testing.T) {
	driver := &fakeVoiceCallDriver{
		probeResult: zhProbe(),
		sttEvents: []voiceSTTEvent{
			{Status: "ready", Engine: "windows_system"},
			{Status: "partial", Text: "你好", Engine: "windows_system"},
			{Status: "result", Text: "你好主人", Confidence: 0.42, Engine: "windows_system"},
		},
	}
	s := newTestVoiceService(t, driver)
	if err := s.callSTTStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, listening := s.callSTTPoll()
	if !listening || len(events) != 3 || events[2].Text != "你好主人" {
		t.Fatalf("poll events: listening=%v events=%+v", listening, events)
	}
	// 二次 start 不重启引擎（听写与通话共用）。
	if err := s.callSTTStart(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.callSTTStop()
	if !driver.stopped {
		t.Fatal("stop must reach driver")
	}
	if _, listening := s.callSTTPoll(); listening {
		t.Fatal("must not report listening after stop")
	}
}

func TestVoiceCallSTTStartFailureSurfaces(t *testing.T) {
	driver := &fakeVoiceCallDriver{
		probeResult: zhProbe(),
		sttEvents:   []voiceSTTEvent{{Status: "error", Reason: "未检测到中文语音识别组件"}},
	}
	s := newTestVoiceService(t, driver)
	err := s.callSTTStart(context.Background())
	if err == nil || !strings.Contains(err.Error(), "未检测到") {
		t.Fatalf("start failure must surface immediately: %v", err)
	}
}

func TestVoiceCallMiddlewareActions(t *testing.T) {
	s := newTestVoiceService(t, &fakeVoiceCallDriver{
		probeResult: zhProbe(),
		sttEvents:   []voiceSTTEvent{{Status: "ready"}},
	})
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "next", http.StatusTeapot)
	}))
	post := func(body string) string {
		req := httptest.NewRequest(http.MethodPost, "/migration/voice", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if body := post(`{"action":"call-status"}`); !strings.Contains(body, `"recognition_available":true`) ||
		!strings.Contains(body, "模型未下载") {
		t.Fatalf("call-status: %s", body)
	}
	if body := post(`{"action":"tts","text":"你好"}`); !strings.Contains(body, `"mime":"audio/wav"`) {
		t.Fatalf("tts: %s", body)
	}
	if body := post(`{"action":"model-status"}`); !strings.Contains(body, `"speaking_ready":false`) ||
		!strings.Contains(body, "license_note") {
		t.Fatalf("model-status must report pack truth: %s", body)
	}
	if body := post(`{"action":"model-download","pack":"bogus"}`); !strings.Contains(body, `"ok":false`) {
		t.Fatalf("model-download bogus pack must refuse: %s", body)
	}
	if body := post(`{"action":"stt-start"}`); !strings.Contains(body, `"listening":true`) {
		t.Fatalf("stt-start: %s", body)
	}
	if body := post(`{"action":"stt-poll"}`); !strings.Contains(body, `"status":"ready"`) {
		t.Fatalf("stt-poll: %s", body)
	}
	if body := post(`{"action":"stt-stop"}`); !strings.Contains(body, `"listening":false`) {
		t.Fatalf("stt-stop: %s", body)
	}
}

// 界面接线回归：麦克风/通话/协作听写不许再回到占位或写死不可用。
func TestVoiceUIWiringNotPlaceholder(t *testing.T) {
	index, err := fs.ReadFile(frontend, "ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(index)
	for _, want := range []string{
		`<script src="voice-bridge.js"></script>`,
		"window.__yanbanVoice.openCall()",
		"window.__yanbanVoice.toggleComposerDictation(ta,b)",
		"window.__yanbanVoice.dictate({",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index missing voice wiring %q", want)
		}
	}
	for _, banned := range []string{"语音功能（占位）", "VoxCPM2 生活静姐</span>"} {
		if strings.Contains(html, banned) {
			t.Fatalf("index still contains dead voice UI %q", banned)
		}
	}
	bridge, err := fs.ReadFile(frontend, "ui/voice-bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"stt-poll", "call-status", "/migration/chat", "model-download", "dafeiyu-sing", "下载唱歌包"} {
		if !strings.Contains(string(bridge), want) {
			t.Fatalf("voice-bridge missing %q", want)
		}
	}
	room, err := os.ReadFile(filepath.Join("ui", "wails-room-bridge.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(room), "协作听写尚未迁移") {
		t.Fatal("room bridge still hardcodes dictation unavailable")
	}
}
