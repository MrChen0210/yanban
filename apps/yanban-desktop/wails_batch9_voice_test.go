package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func batch9SHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type batch9VoicePhases struct {
	mu     sync.Mutex
	phases []string
}

func (p *batch9VoicePhases) add(pack, phase string) {
	p.mu.Lock()
	p.phases = append(p.phases, phase)
	p.mu.Unlock()
}

func (p *batch9VoicePhases) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.phases...)
}

func batch9WaitPhase(t *testing.T, p *batch9VoicePhases, want string, timeout time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := p.list()
		for _, ph := range got {
			if ph == want {
				return got
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("phase %s not recorded in time: %v", want, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func batch9WaitPackState(t *testing.T, s *voiceService, pack, want string, timeout time.Duration) voicePackState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last voicePackState
	for time.Now().Before(deadline) {
		last = s.packState(pack)
		if last.State == want {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("voice pack %s did not reach state %s, last=%+v", pack, want, last)
	return last
}

func TestBatch9VoicePackStateMachineDownloadVerifyAndQuarantine(t *testing.T) {
	fixture := []byte("yanban-voice-fixture-small-pack-0001")
	badSameSize := append([]byte(nil), fixture...)
	badSameSize[0] ^= 0xff

	var filePayload atomic.Value
	filePayload.Store(fixture)
	var fileMode atomic.Value // "ok" | "hash_mismatch" | "size_mismatch"
	fileMode.Store("ok")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			payload, _ := filePayload.Load().([]byte)
			m := voicePackManifest{
				Schema: 1, Pack: "speaking", Version: "fixture-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "model.bin"}},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			payload, _ := filePayload.Load().([]byte)
			switch fileMode.Load().(string) {
			case "hash_mismatch":
				_, _ = w.Write(badSameSize)
			case "size_mismatch":
				_, _ = w.Write(append(append([]byte(nil), payload...), []byte("EXTRA")...))
			default:
				_, _ = w.Write(payload)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1) 未下载状态：明确 not_downloaded + error_code + next_step；Speak 直接拒绝不调 runner。
	root := t.TempDir()
	runner := &fakeVoiceRunner{}
	s := newVoiceService(root, runner)
	s.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	phases := &batch9VoicePhases{}
	s.packPhaseHook = phases.add

	initial := s.packState("speaking")
	if initial.State != voicePackStateNotDownloaded || initial.ErrorCode != "pack_not_downloaded" ||
		initial.NextAction != "download_pack" || initial.NextStep == "" || initial.Ready {
		t.Fatalf("initial pack state wrong: %+v", initial)
	}
	out := filepath.Join(root, "out.wav")
	err := s.Speak(context.Background(), "你好", out)
	var ve *voiceStateError
	if !errors.Is(err, errVoiceNotReady) || !errors.As(err, &ve) {
		t.Fatalf("speak not ready error type/code wrong: %v", err)
	}
	if ve.Code != "pack_not_downloaded" || ve.NextAction != "download_pack" || ve.NextStep == "" {
		t.Fatalf("speak error_code/next fields missing: %+v", ve)
	}
	if runner.speakCalls != 0 {
		t.Fatal("runner must not run when pack not downloaded")
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatal("no fake audio may be produced when pack not downloaded")
	}
	if _, err := s.PackStatus("bogus"); err == nil {
		t.Fatal("unknown pack must be rejected")
	}

	// 2) 缺清单下载：明确 manifest_required，不假下载。
	missingSvc := newVoiceService(t.TempDir(), &fakeVoiceRunner{})
	missingSvc.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	if _, err := missingSvc.StartPackDownload("speaking", "", "", 5*time.Second); err == nil {
		t.Fatal("download without manifest must be rejected")
	} else if !errors.As(err, &ve) || ve.Code != "manifest_required" || ve.NextAction != "configure_voice_pack" {
		t.Fatalf("manifest_required contract missing: %v", err)
	}

	// 3) 正常下载：真实经历 downloading → verifying → available，落盘校验通过。
	start, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second)
	if err != nil {
		t.Fatalf("start pack download: %v", err)
	}
	if start.State != voicePackStateDownloading && start.State != voicePackStateVerifying && start.State != voicePackStateAvailable {
		t.Fatalf("start state unexpected: %+v", start)
	}
	avail := batch9WaitPackState(t, s, "speaking", voicePackStateAvailable, 5*time.Second)
	if !avail.Ready || avail.VerifiedFiles != 1 || avail.DownloadedBytes != int64(len(fixture)) || avail.TotalBytes != int64(len(fixture)) {
		t.Fatalf("available state incomplete: %+v", avail)
	}
	got, _ := os.ReadFile(filepath.Join(root, "model.bin"))
	if string(got) != string(fixture) {
		t.Fatalf("downloaded bytes wrong: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "voice-pack-speaking.json")); err != nil {
		t.Fatalf("manifest not persisted: %v", err)
	}
	pl := batch9WaitPhase(t, phases, voicePackStateAvailable, 2*time.Second)
	joined := strings.Join(pl, ",")
	idxDownload := strings.Index(joined, voicePackStateDownloading)
	idxVerify := strings.Index(joined, voicePackStateVerifying)
	idxAvail := strings.Index(joined, voicePackStateAvailable)
	if idxDownload < 0 || idxVerify < 0 || idxAvail < 0 || !(idxDownload < idxVerify && idxVerify < idxAvail) {
		t.Fatalf("state phases order wrong: %v", pl)
	}
	st := s.Status()
	if !st.Speaking.Ready || st.Speaking.State != voicePackStateAvailable || st.Packs["speaking"].State != voicePackStateAvailable {
		t.Fatalf("status after download wrong: %+v", st.Speaking)
	}

	// 4) 重启（重开 service）：manifest 与文件落盘一致，仍为 available。
	sRestart := newVoiceService(root, &fakeVoiceRunner{})
	sRestart.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	if st := sRestart.packState("speaking"); st.State != voicePackStateAvailable || !st.Ready {
		t.Fatalf("restart pack state wrong: %+v", st)
	}

	// 5) 篡改同长度字节：状态立即 corrupt/checksum_mismatch；Speak 报错不调 runner；VerifyPack 隔离。
	if err := os.WriteFile(filepath.Join(root, "model.bin"), badSameSize, 0o644); err != nil {
		t.Fatal(err)
	}
	badSt := sRestart.packState("speaking")
	if badSt.State != voicePackStateCorrupt || badSt.ErrorCode != "checksum_mismatch" || badSt.Ready {
		t.Fatalf("tampered pack not detected: %+v", badSt)
	}
	runner2 := &fakeVoiceRunner{}
	sRestart.runner = runner2
	err = sRestart.Speak(context.Background(), "你好", filepath.Join(root, "bad-out.wav"))
	if !errors.As(err, &ve) || ve.Code != "checksum_mismatch" || ve.NextAction != "verify_pack" || ve.NextStep == "" {
		t.Fatalf("speak on corrupt pack error contract wrong: %v", err)
	}
	if runner2.speakCalls != 0 {
		t.Fatal("runner must not run on corrupt pack")
	}
	verified, err := sRestart.VerifyPack("speaking")
	if err != nil {
		t.Fatalf("verify pack: %v", err)
	}
	if verified.State != voicePackStateCorrupt || verified.ErrorCode != "checksum_mismatch" || len(verified.Quarantined) != 1 {
		t.Fatalf("verify must quarantine corrupt file: %+v", verified)
	}
	if _, err := os.Stat(filepath.Join(root, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("corrupt model.bin must be removed from enabled path: %v", err)
	}
	qPath := filepath.Join(root, filepath.FromSlash(verified.Quarantined[0]))
	if _, err := os.Stat(qPath); err != nil {
		t.Fatalf("quarantine file missing %s: %v", qPath, err)
	}
	// 重启后仍保留 corrupt 标记（失败标记落盘）。
	sCorruptRestart := newVoiceService(root, &fakeVoiceRunner{})
	sCorruptRestart.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	cr := sCorruptRestart.packState("speaking")
	if cr.State != voicePackStateCorrupt || cr.ErrorCode != "checksum_mismatch" || len(cr.Quarantined) == 0 {
		t.Fatalf("corrupt marker not persisted across restart: %+v", cr)
	}

	// 6) 下载哈希不匹配 / 大小不匹配：损坏文件隔离到 .voice-quarantine，不写目标路径、不启用。
	for _, mode := range []string{"hash_mismatch", "size_mismatch"} {
		fileMode.Store("ok")
		filePayload.Store(fixture)
		rootBad := t.TempDir()
		sBad := newVoiceService(rootBad, &fakeVoiceRunner{})
		sBad.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
		phasesBad := &batch9VoicePhases{}
		sBad.packPhaseHook = phasesBad.add
		fileMode.Store(mode)
		if _, err := sBad.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second); err != nil {
			t.Fatalf("start bad download (%s): %v", mode, err)
		}
		wantCode := "checksum_mismatch"
		if mode == "size_mismatch" {
			wantCode = "size_mismatch"
		}
		stBad := batch9WaitPackState(t, sBad, "speaking", voicePackStateCorrupt, 5*time.Second)
		if stBad.ErrorCode != wantCode || stBad.Ready || len(stBad.Quarantined) != 1 || len(stBad.CorruptFiles) == 0 {
			t.Fatalf("bad download (%s) state wrong: %+v", mode, stBad)
		}
		if _, err := os.Stat(filepath.Join(rootBad, "model.bin")); !os.IsNotExist(err) {
			t.Fatalf("bad download (%s) must not enable model.bin: %v", mode, err)
		}
		qFull := filepath.Join(rootBad, filepath.FromSlash(stBad.Quarantined[0]))
		if info, err := os.Stat(qFull); err != nil || info.Size() == 0 {
			t.Fatalf("bad download (%s) quarantine missing %s: %v", mode, qFull, err)
		}
		runErr := sBad.Speak(context.Background(), "你好", filepath.Join(rootBad, "o.wav"))
		if !errors.As(runErr, &ve) || ve.Code != wantCode {
			t.Fatalf("speak after bad download (%s) code wrong: %v", mode, runErr)
		}
		got := strings.Join(batch9WaitPhase(t, phasesBad, voicePackStateCorrupt, 2*time.Second), ",")
		if !strings.Contains(got, voicePackStateCorrupt) {
			t.Fatalf("bad download (%s) phase corrupt not recorded: %s", mode, got)
		}
	}
}

type batch9BlockingVoiceRunner struct {
	speakStarted      chan struct{}
	singStarted       chan struct{}
	transcribeStarted chan struct{}
	ctxCanceled       chan struct{}
	transcribeOK      bool
	transcribeEmpty   bool
}

func (r *batch9BlockingVoiceRunner) noteCanceled() {
	if r.ctxCanceled != nil {
		select {
		case r.ctxCanceled <- struct{}{}:
		default:
		}
	}
}

func (r *batch9BlockingVoiceRunner) Speak(ctx context.Context, _, _, out string) error {
	if r.speakStarted != nil {
		select {
		case r.speakStarted <- struct{}{}:
		default:
		}
	}
	<-ctx.Done()
	r.noteCanceled()
	return ctx.Err()
}

func (r *batch9BlockingVoiceRunner) Sing(ctx context.Context, _, _, out string, _ int) error {
	if r.singStarted != nil {
		select {
		case r.singStarted <- struct{}{}:
		default:
		}
	}
	<-ctx.Done()
	r.noteCanceled()
	return ctx.Err()
}

func (r *batch9BlockingVoiceRunner) Transcribe(ctx context.Context, _, _, out string) error {
	if r.transcribeStarted != nil {
		select {
		case r.transcribeStarted <- struct{}{}:
		default:
		}
	}
	if r.transcribeOK {
		if r.transcribeEmpty {
			return os.WriteFile(out, nil, 0o644)
		}
		return os.WriteFile(out, []byte("这是 ASR 测试输出"), 0o644)
	}
	<-ctx.Done()
	r.noteCanceled()
	return ctx.Err()
}

func TestBatch9VoicePackDownloadingCancelTimeoutAndCallContracts(t *testing.T) {
	// 慢上游：manifest 立即返回，文件请求阻塞直到客户端取消/超时。
	blockCh := make(chan struct{})
	var fileHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{
				Schema: 1, Pack: "speaking", Version: "slow",
				Files: []voicePackFile{{Rel: "model.bin", Size: 32, SHA256: batch9SHA256(make([]byte, 32)), URL: "slow.bin"}},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/slow.bin":
			atomic.AddInt32(&fileHits, 1)
			select {
			case <-r.Context().Done():
			case <-blockCh:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(blockCh)

	// 下载中状态真可见，取消后不启用、状态 not_downloaded + download_canceled。
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	s.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	phases := &batch9VoicePhases{}
	s.packPhaseHook = phases.add
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 30*time.Second); err != nil {
		t.Fatalf("start slow download: %v", err)
	}
	var sawDownloading voicePackState
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sawDownloading = s.packState("speaking")
		if sawDownloading.State == voicePackStateDownloading && atomic.LoadInt32(&fileHits) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sawDownloading.State != voicePackStateDownloading {
		t.Fatalf("downloading state not observable: %+v", sawDownloading)
	}
	if sawDownloading.TotalBytes != 32 || sawDownloading.ManifestVersion != "slow" {
		t.Fatalf("downloading state metadata wrong: %+v", sawDownloading)
	}
	canceled, err := s.CancelPackDownload("speaking")
	if err != nil {
		t.Fatalf("cancel pack download: %v", err)
	}
	if canceled.State != voicePackStateNotDownloaded || canceled.ErrorCode != "download_canceled" ||
		canceled.NextAction != "download_pack" || canceled.NextStep == "" {
		t.Fatalf("canceled state contract wrong: %+v", canceled)
	}
	if _, err := os.Stat(filepath.Join(root, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("canceled download must not enable target: %v", err)
	}
	if _, err := s.CancelPackDownload("speaking"); err == nil {
		t.Fatal("cancel with no active download must error")
	}
	if got := strings.Join(phases.list(), ","); !strings.Contains(got, voicePackStateDownloading) {
		t.Fatalf("downloading phase not recorded: %s", got)
	}

	// 下载超时：明确 download_timeout，不启用。
	rootTO := t.TempDir()
	sTO := newVoiceService(rootTO, &fakeVoiceRunner{})
	sTO.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	if _, err := sTO.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 250*time.Millisecond); err != nil {
		t.Fatalf("start timeout download: %v", err)
	}
	stTO := batch9WaitPackState(t, sTO, "speaking", voicePackStateNotDownloaded, 5*time.Second)
	if stTO.ErrorCode != "download_timeout" || stTO.NextAction != "download_pack" || stTO.NextStep == "" {
		t.Fatalf("timeout state contract wrong: %+v", stTO)
	}
	if _, err := os.Stat(filepath.Join(rootTO, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("timed-out download must not enable target: %v", err)
	}

	// TTS 超时/取消：ctx 真传播到 runner，返回结构化 tts_timeout / tts_canceled，不产出文件。
	voiceRoot := t.TempDir()
	writeTestWAV(t, filepath.Join(voiceRoot, "fake.wav"), 24000, 1)
	bs := &batch9BlockingVoiceRunner{
		speakStarted:      make(chan struct{}, 1),
		transcribeStarted: make(chan struct{}, 1),
		ctxCanceled:       make(chan struct{}, 4),
	}
	vs := newVoiceService(voiceRoot, bs)
	vs.speakingSpecs = []voiceFileSpec{{Rel: "fake.wav", MinBytes: 44}}
	if st := vs.Status(); !st.Speaking.Ready || st.Packs["speaking"].State != voicePackStateAvailable {
		t.Fatalf("fixture speaking pack should be available: %+v", st.Speaking)
	}
	vs.callTimeout = 120 * time.Millisecond
	out := filepath.Join(voiceRoot, "tts-timeout.wav")
	start := time.Now()
	err = vs.Speak(context.Background(), "超时测试", out)
	var ve *voiceStateError
	if !errors.As(err, &ve) || ve.Code != "tts_timeout" || ve.NextAction != "retry" || ve.NextStep == "" {
		t.Fatalf("tts timeout contract wrong: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("tts timeout took too long: %v", time.Since(start))
	}
	select {
	case <-bs.ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner ctx was not canceled on tts timeout")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("timed-out tts must not produce output")
	}

	vs.callTimeout = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- vs.Speak(ctx, "取消测试", filepath.Join(voiceRoot, "tts-cancel.wav")) }()
	select {
	case <-bs.speakStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not start")
	}
	cancel()
	err = <-done
	if !errors.As(err, &ve) || ve.Code != "tts_canceled" || ve.NextAction != "retry" {
		t.Fatalf("tts cancel contract wrong: %v", err)
	}
	select {
	case <-bs.ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner ctx was not canceled on caller cancel")
	}

	// ASR：无运行时明确 asr_not_supported；假 runner 支持时验证超时/取消/空输出不冒充成功。
	plain := newVoiceService(voiceRoot, &fakeVoiceRunner{})
	inWAV := filepath.Join(voiceRoot, "fake.wav")
	asrOut := filepath.Join(voiceRoot, "asr.txt")
	err = plain.Transcribe(context.Background(), inWAV, asrOut)
	if !errors.As(err, &ve) || ve.Code != "asr_not_supported" || ve.NextAction != "install_asr_runtime" {
		t.Fatalf("asr unsupported contract wrong: %v", err)
	}
	if _, statErr := os.Stat(asrOut); !os.IsNotExist(statErr) {
		t.Fatal("unsupported asr must not write fake text")
	}
	// 默认 pythonVoiceRunner：本机无 transcribe.py 时明确 asr_runtime_missing + next_action，不假转写。
	defaultSvc := newVoiceService(voiceRoot, nil)
	err = defaultSvc.Transcribe(context.Background(), inWAV, asrOut)
	if !errors.As(err, &ve) || ve.Code != "asr_runtime_missing" || ve.NextAction != "install_asr_runtime" || ve.NextStep == "" {
		t.Fatalf("default asr runtime missing contract wrong: %v", err)
	}
	if _, statErr := os.Stat(asrOut); !os.IsNotExist(statErr) {
		t.Fatal("missing asr runtime must not write fake text")
	}
	if err := plain.Transcribe(context.Background(), filepath.Join(voiceRoot, "missing.wav"), asrOut); !errors.As(err, &ve) || ve.Code != "asr_input_invalid" {
		t.Fatalf("asr invalid input code wrong: %v", err)
	}

	vs.callTimeout = 120 * time.Millisecond
	err = vs.Transcribe(context.Background(), inWAV, filepath.Join(voiceRoot, "asr-timeout.txt"))
	if !errors.As(err, &ve) || ve.Code != "asr_timeout" || ve.NextAction != "retry" {
		t.Fatalf("asr timeout contract wrong: %v", err)
	}
	select {
	case <-bs.ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("runner ctx was not canceled on asr timeout")
	}
	vs.callTimeout = 5 * time.Second
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { done2 <- vs.Transcribe(ctx2, inWAV, filepath.Join(voiceRoot, "asr-cancel.txt")) }()
	select {
	case <-bs.transcribeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("asr runner did not start")
	}
	cancel2()
	if err := <-done2; !errors.As(err, &ve) || ve.Code != "asr_canceled" {
		t.Fatalf("asr cancel contract wrong: %v", err)
	}

	// 成功 ASR 需要真实非空 UTF-8 输出；空输出明确 asr_output_invalid。
	okRunner := &batch9BlockingVoiceRunner{transcribeOK: true}
	okSvc := newVoiceService(voiceRoot, okRunner)
	okOut := filepath.Join(voiceRoot, "asr-ok.txt")
	if err := okSvc.Transcribe(context.Background(), inWAV, okOut); err != nil {
		t.Fatalf("asr ok path failed: %v", err)
	}
	if data, _ := os.ReadFile(okOut); !strings.Contains(string(data), "ASR") {
		t.Fatalf("asr output unexpected: %q", data)
	}
	emptyRunner := &batch9BlockingVoiceRunner{transcribeOK: true, transcribeEmpty: true}
	emptySvc := newVoiceService(voiceRoot, emptyRunner)
	if err := emptySvc.Transcribe(context.Background(), inWAV, filepath.Join(voiceRoot, "asr-empty.txt")); !errors.As(err, &ve) || ve.Code != "asr_output_invalid" {
		t.Fatalf("empty asr output must be rejected: %v", err)
	}

	// HTTP 契约：错误响应带 error_code/next_action/next_step；pack_download 缺清单如实报错。
	httpRoot := t.TempDir()
	httpSvc := newVoiceService(httpRoot, &fakeVoiceRunner{})
	h := httpSvc.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "next", http.StatusTeapot)
	}))
	post := func(body string) string {
		req := httptest.NewRequest(http.MethodPost, "/migration/voice", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	body := post(`{"action":"speak","text":"你好","out_path":"x.wav"}`)
	if !strings.Contains(body, `"error_code":"pack_not_downloaded"`) || !strings.Contains(body, `"next_action":"download_pack"`) || !strings.Contains(body, `"next_step"`) {
		t.Fatalf("http speak missing pack error contract: %s", body)
	}
	body = post(`{"action":"pack_download","pack":"speaking"}`)
	if !strings.Contains(body, `"error_code":"manifest_required"`) || !strings.Contains(body, `"next_action":"configure_voice_pack"`) {
		t.Fatalf("http pack_download missing manifest contract: %s", body)
	}
	body = post(`{"action":"pack_status","pack":"speaking"}`)
	if !strings.Contains(body, `"state":"not_downloaded"`) || !strings.Contains(body, `"pack":"speaking"`) {
		t.Fatalf("http pack_status contract: %s", body)
	}
	body = post(fmt.Sprintf(`{"action":"transcribe","input_wav":%q,"out_path":%q}`, filepath.Join(httpRoot, "missing.wav"), filepath.Join(httpRoot, "o.txt")))
	if !strings.Contains(body, `"error_code":"asr_input_invalid"`) || !strings.Contains(body, `"next_step"`) {
		t.Fatalf("http transcribe invalid input contract: %s", body)
	}
	// 确保 http 包与 io 引用（避免测试辅助依赖漂移）。
	_ = io.EOF
}
