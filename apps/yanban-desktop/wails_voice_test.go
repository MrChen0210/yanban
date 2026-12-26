package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeTestWAV 写一个最小合法 WAV（16bit PCM）。
func writeTestWAV(t *testing.T, path string, sampleRate, seconds int) {
	t.Helper()
	n := sampleRate * seconds
	data := make([]byte, 44+n*2)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(36+n*2))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(data[22:24], 1) // mono
	binary.LittleEndian.PutUint32(data[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(data[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], uint32(n*2))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSizedFile(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

// fakeVoiceRunner 只验证接口层逻辑；它写出的 WAV 不是真模型产物。
type fakeVoiceRunner struct{ speakCalls, singCalls int }

func (f *fakeVoiceRunner) Speak(_ context.Context, _, _, out string) error {
	f.speakCalls++
	return os.WriteFile(out, minimalWAVBytes(), 0o644)
}
func (f *fakeVoiceRunner) Sing(_ context.Context, _, _, out string, _ int) error {
	f.singCalls++
	return os.WriteFile(out, minimalWAVBytes(), 0o644)
}

func minimalWAVBytes() []byte {
	data := make([]byte, 44+4800)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], uint32(36+4800))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], 24000)
	binary.LittleEndian.PutUint32(data[28:32], 48000)
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], 4800)
	return data
}

func TestVoiceNotReadyReportsMissingAndRefuses(t *testing.T) {
	root := t.TempDir()
	runner := &fakeVoiceRunner{}
	s := newVoiceService(root, runner)
	st := s.Status()
	if st.Speaking.Ready || st.Singing.Ready {
		t.Fatalf("empty root must not be ready: %+v", st)
	}
	if len(st.Speaking.Missing) == 0 || len(st.Singing.Missing) == 0 {
		t.Fatalf("missing files must be listed: %+v", st)
	}
	out := filepath.Join(root, "out.wav")
	err := s.Speak(context.Background(), "你好", out)
	if !errors.Is(err, errVoiceNotReady) || !strings.Contains(err.Error(), "gpt.pth") {
		t.Fatalf("speak not ready: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("no output file may be produced when not ready")
	}
	if runner.speakCalls != 0 {
		t.Fatal("runner called while not ready")
	}
}

func TestVoiceIncompleteDownloadNotReady(t *testing.T) {
	root := t.TempDir()
	// 权重文件存在但明显是下载残片（服务器上 index-tts-src.zip 就是这种状态）。
	writeSizedFile(t, filepath.Join(root, "checkpoints", "gpt.pth"), 7_220_155)
	s := newVoiceService(root, &fakeVoiceRunner{})
	st := s.Status()
	found := false
	for _, f := range st.Speaking.Files {
		if f.Rel == "checkpoints/gpt.pth" {
			found = true
			if !strings.Contains(f.Problem, "incomplete") {
				t.Fatalf("truncated weight must be flagged: %+v", f)
			}
		}
	}
	if !found || st.Speaking.Ready {
		t.Fatalf("incomplete weight must block readiness: %+v", st.Speaking)
	}
}

func TestVoiceBundleSwitchBlockedByLicenseGate(t *testing.T) {
	s := newVoiceService(t.TempDir(), &fakeVoiceRunner{})
	if s.Status().License.BundleWithInstall {
		t.Fatal("bundle must default off")
	}
	err := s.SetBundleWithInstaller(true)
	if err == nil || !strings.Contains(err.Error(), "许可") {
		t.Fatalf("enabling bundle must be refused with license reason: %v", err)
	}
	if s.Status().License.BundleWithInstall {
		t.Fatal("bundle must stay off after refused enable")
	}
	if err := s.SetBundleWithInstaller(false); err != nil {
		t.Fatalf("disabling bundle must always work: %v", err)
	}
	lic := s.Status().License
	if lic.BundleAllowed || lic.RepoLicense == "" || lic.WeightsLicense == "" {
		t.Fatalf("license state incomplete: %+v", lic)
	}
}

func TestVoiceSingRequiresExistingSingingAudio(t *testing.T) {
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	// 纯文本/空输入：唱歌是音色转换，直接拒绝，不许朗读冒充。
	err := s.Sing(context.Background(), "", filepath.Join(root, "o.wav"), 0)
	if err == nil || !strings.Contains(err.Error(), "voice conversion") {
		t.Fatalf("sing without input audio: %v", err)
	}
	// 输入文件不存在或不是 WAV：拒绝。
	if err := s.Sing(context.Background(), filepath.Join(root, "nope.wav"), filepath.Join(root, "o.wav"), 0); err == nil {
		t.Fatal("sing with missing input accepted")
	}
	notWAV := filepath.Join(root, "song.mp3")
	_ = os.WriteFile(notWAV, []byte("not wav"), 0o644)
	if err := s.Sing(context.Background(), notWAV, filepath.Join(root, "o.wav"), 0); err == nil {
		t.Fatal("sing with non-WAV input accepted")
	}
	// 输入合法但唱歌权重未就绪：报缺失，不生成。
	in := filepath.Join(root, "vocal.wav")
	writeTestWAV(t, in, 44100, 2)
	err = s.Sing(context.Background(), in, filepath.Join(root, "o.wav"), 0)
	if !errors.Is(err, errVoiceNotReady) {
		t.Fatalf("sing not ready: %v", err)
	}
}

func TestVoiceReadyChainsUseRunnerAndVerifyOutput(t *testing.T) {
	root := t.TempDir()
	for _, spec := range voiceSpeakingFiles {
		if spec.Rel == voiceOptionalSpeakingFile {
			continue // 情绪母带可选，缺失不阻断
		}
		p := filepath.Join(root, filepath.FromSlash(spec.Rel))
		if strings.HasSuffix(spec.Rel, ".wav") {
			writeTestWAV(t, p, 24000, 11) // 约 528KB，过 MinBytes
		} else {
			writeSizedFile(t, p, spec.MinBytes+1)
		}
	}
	for _, spec := range voiceSingingFiles {
		writeSizedFile(t, filepath.Join(root, filepath.FromSlash(spec.Rel)), spec.MinBytes+1)
	}
	// 运行时标记（真机是 venv 里的 python.exe，假 runner 不执行它）。
	pyRel := filepath.Join("venv", "bin", "python")
	if runtime.GOOS == "windows" {
		pyRel = filepath.Join("venv", "Scripts", "python.exe")
	}
	writeSizedFile(t, filepath.Join(root, pyRel), 4096)
	runner := &fakeVoiceRunner{}
	s := newVoiceService(root, runner)
	st := s.Status()
	if !st.Speaking.Ready || !st.Singing.Ready {
		t.Fatalf("complete file set must be ready: speak=%+v sing=%+v", st.Speaking, st.Singing)
	}
	if st.ReferenceWAV == nil || st.ReferenceWAV.SampleRate != 24000 || st.ReferenceWAV.DurationS < 10 {
		t.Fatalf("reference wav info: %+v", st.ReferenceWAV)
	}
	out := filepath.Join(root, "speak.wav")
	if err := s.Speak(context.Background(), "主人，今天也要加油。", out); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(root, "vocal.wav")
	writeTestWAV(t, in, 44100, 2)
	if err := s.Sing(context.Background(), in, filepath.Join(root, "sing.wav"), 12); err != nil {
		t.Fatal(err)
	}
	if runner.speakCalls != 1 || runner.singCalls != 1 {
		t.Fatalf("runner calls speak=%d sing=%d", runner.speakCalls, runner.singCalls)
	}
}

func TestParseWAVHeader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ref.wav")
	writeTestWAV(t, p, 24000, 11)
	info, err := parseWAVHeader(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.SampleRate != 24000 || info.Channels != 1 || info.Bits != 16 || info.DurationS != 11 {
		t.Fatalf("wav info: %+v", info)
	}
	bad := filepath.Join(t.TempDir(), "bad.wav")
	_ = os.WriteFile(bad, []byte("RIFX....WAVE"), 0o644)
	if _, err := parseWAVHeader(bad); err == nil {
		t.Fatal("bad wav accepted")
	}
}

func TestVoiceMiddlewareStatusAndBundleRefusal(t *testing.T) {
	s := newVoiceService(t.TempDir(), &fakeVoiceRunner{})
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
	if body := post(`{"action":"status"}`); !strings.Contains(body, `"ready":false`) ||
		!strings.Contains(body, `"bundle_with_installer":false`) {
		t.Fatalf("status: %s", body)
	}
	if body := post(`{"action":"set-bundle","enabled":true}`); !strings.Contains(body, `"ok":false`) {
		t.Fatalf("set-bundle must be refused: %s", body)
	}
	if body := post(`{"action":"speak","text":"你好","out_path":"x.wav"}`); !strings.Contains(body, "not ready") {
		t.Fatalf("speak not ready via HTTP: %s", body)
	}
}
