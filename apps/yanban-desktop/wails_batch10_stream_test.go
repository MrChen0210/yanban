package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestBatch10ChatStreamHelperProcess 是真实子进程测试的受控入口：
// YANBAN_B10_STREAM_HELPER=write：用真实 chatStore/streamChat 写入流落盘日志后驻留，等待父进程 taskkill /F；
// YANBAN_B10_STREAM_HELPER=resume：新进程重开 store，按 last_seq 调用 stream_resume 并把真实响应写回文件。
func TestBatch10ChatStreamHelperProcess(t *testing.T) {
	mode := os.Getenv("YANBAN_B10_STREAM_HELPER")
	if mode == "" {
		t.Skip("helper process only")
	}
	dir := os.Getenv("YANBAN_B10_STREAM_DIR")
	if dir == "" {
		t.Fatal("missing YANBAN_B10_STREAM_DIR")
	}
	path := filepath.Join(dir, "chat.json")
	s := newChatStore(path)
	pieces := []string{"第一段", "第二段 手机 13912345678", "第三段", "第四段", "第五段"}
	s.models["helper-replay"] = &batch7ReplayModel{pieces: pieces}
	switch mode {
	case "write":
		id := batch7NewConversation(t, s)
		w := batch7ChatPostRec(t, s, map[string]any{
			"action": "stream", "id": id, "model": "helper-replay", "text": "go", "task": "real-proc",
		})
		if w.Code != 200 {
			t.Fatalf("helper stream failed: %d %s", w.Code, w.Body)
		}
		events := batch7ParseEvents(t, w.Body.String())
		if len(events) < 4 || events[len(events)-1].Type != "end" {
			t.Fatalf("helper events unexpected: %+v", events)
		}
		summary := map[string]any{
			"pid": os.Getpid(), "conv_id": id, "stream_id": events[0].StreamID,
			"event_count": len(events), "last_seq": events[len(events)-1].Seq,
		}
		raw, _ := json.Marshal(summary)
		if err := os.WriteFile(os.Getenv("YANBAN_B10_STREAM_READY"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		// 驻留等待父进程强杀（taskkill /F），期间不做任何优雅退出/清理。
		for i := 0; i < 600; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	case "resume":
		convID := os.Getenv("YANBAN_B10_STREAM_CONV")
		streamID := os.Getenv("YANBAN_B10_STREAM_ID")
		lastSeq, _ := strconv.ParseInt(os.Getenv("YANBAN_B10_STREAM_LAST_SEQ"), 10, 64)
		w := batch7ChatPostRec(t, s, map[string]any{
			"action": "stream_resume", "id": convID, "stream_id": streamID, "last_seq": lastSeq,
		})
		out := map[string]any{
			"status": w.Code,
			"headers": map[string]string{
				"Content-Type":                 w.Header().Get("Content-Type"),
				"X-Yanban-Stream-Id":           w.Header().Get("X-Yanban-Stream-Id"),
				"X-Yanban-Stream-Complete":     w.Header().Get("X-Yanban-Stream-Complete"),
				"X-Yanban-Stream-Earliest-Seq": w.Header().Get("X-Yanban-Stream-Earliest-Seq"),
				"X-Yanban-Stream-Last-Seq":     w.Header().Get("X-Yanban-Stream-Last-Seq"),
			},
			"body": w.Body.String(),
		}
		raw, _ := json.Marshal(out)
		if err := os.WriteFile(os.Getenv("YANBAN_B10_STREAM_OUT"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown helper mode: %s", mode)
	}
}

func batch10ProcessCommandLine(pid int) string {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter \"ProcessId=%d\" -ErrorAction SilentlyContinue).CommandLine", pid))
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func batch10WaitForFile(t *testing.T, path string, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return data
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for helper output %s", path)
	return nil
}

func batch10StartHelper(t *testing.T, env []string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBatch10ChatStreamHelperProcess$", "-test.v")
	cmd.Env = append(os.Environ(), env...)
	hideConsole(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	return cmd, &out
}

func batch10HardKill(pid int) error {
	kill := exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/F")
	hideConsole(kill)
	out, err := kill.CombinedOutput()
	if err != nil {
		return fmt.Errorf("taskkill /PID %d /F failed: %v out=%s", pid, err, string(out))
	}
	return nil
}

func TestBatch10ChatStreamRealProcessKillRestartReplay(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("real-process taskkill verification is Windows-specific")
	}
	dir := t.TempDir()
	readyPath := filepath.Join(dir, "ready.json")
	helperEnv := []string{
		"YANBAN_B10_STREAM_HELPER=write",
		"YANBAN_B10_STREAM_DIR=" + dir,
		"YANBAN_B10_STREAM_READY=" + readyPath,
	}
	cmd, helperOut := batch10StartHelper(t, helperEnv)
	pid := cmd.Process.Pid
	killed := false
	defer func() {
		if !killed && cmd.Process != nil {
			_ = batch10HardKill(pid)
		}
	}()
	rawReady := batch10WaitForFile(t, readyPath, 30*time.Second)
	var summary struct {
		PID        int    `json:"pid"`
		ConvID     string `json:"conv_id"`
		StreamID   string `json:"stream_id"`
		EventCount int    `json:"event_count"`
		LastSeq    int64  `json:"last_seq"`
	}
	if err := json.Unmarshal(rawReady, &summary); err != nil {
		t.Fatalf("helper ready json invalid: %v out=%s", err, helperOut.String())
	}
	if summary.PID != pid || summary.ConvID == "" || summary.StreamID == "" || summary.EventCount < 4 || summary.LastSeq != int64(summary.EventCount) {
		t.Fatalf("helper summary mismatch: %+v pid=%d", summary, pid)
	}
	// 强杀前核对 PID 对应命令行，确保只杀自己启动的测试子进程，不碰豆包工作/研伴正式进程。
	cmdline := batch10ProcessCommandLine(pid)
	if !strings.Contains(cmdline, "TestBatch10ChatStreamHelperProcess") || !strings.Contains(cmdline, "-test.run") {
		t.Fatalf("refuse to kill unverified pid=%d cmdline=%q", pid, cmdline)
	}
	if err := batch10HardKill(pid); err != nil {
		t.Fatal(err)
	}
	killed = true
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case <-waitDone:
	case <-time.After(10 * time.Second):
		t.Fatal("helper process did not exit after taskkill /F")
	}
	if after := batch10ProcessCommandLine(pid); after != "" {
		t.Fatalf("helper process still alive after kill: pid=%d cmdline=%q", pid, after)
	}
	// 落盘日志存在且强杀后仍完整（fsync 写入）；原手机号已脱敏。
	logPath := streamLogDiskPath(filepath.Join(dir, "chat.json"))
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("stream log missing after real process kill: %v", err)
	}
	if strings.Contains(string(logRaw), "13912345678") || !strings.Contains(string(logRaw), "[手机号_1]") {
		t.Fatalf("stream log redaction wrong after kill: %s", logRaw)
	}

	// 起一个新进程按 last_seq=2 重放：顺序完整、不重不漏、终态 complete。
	outPath := filepath.Join(dir, "resume.json")
	resumeEnv := []string{
		"YANBAN_B10_STREAM_HELPER=resume",
		"YANBAN_B10_STREAM_DIR=" + dir,
		"YANBAN_B10_STREAM_OUT=" + outPath,
		"YANBAN_B10_STREAM_CONV=" + summary.ConvID,
		"YANBAN_B10_STREAM_ID=" + summary.StreamID,
		"YANBAN_B10_STREAM_LAST_SEQ=2",
	}
	rcmd, rout := batch10StartHelper(t, resumeEnv)
	rwait := make(chan error, 1)
	go func() { rwait <- rcmd.Wait() }()
	select {
	case err := <-rwait:
		if err != nil {
			t.Fatalf("resume helper failed: %v out=%s", err, rout.String())
		}
	case <-time.After(30 * time.Second):
		_ = batch10HardKill(rcmd.Process.Pid)
		t.Fatalf("resume helper timeout out=%s", rout.String())
	}
	var resumeOut struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	if err := json.Unmarshal(batch10WaitForFile(t, outPath, 2*time.Second), &resumeOut); err != nil {
		t.Fatalf("resume output invalid: %v", err)
	}
	if resumeOut.Status != 200 || resumeOut.Headers["X-Yanban-Stream-Complete"] != "true" ||
		resumeOut.Headers["X-Yanban-Stream-Id"] != summary.StreamID ||
		resumeOut.Headers["X-Yanban-Stream-Last-Seq"] != strconv.FormatInt(summary.LastSeq, 10) {
		t.Fatalf("resume headers wrong: %+v", resumeOut)
	}
	replay := batch7ParseEvents(t, resumeOut.Body)
	wantLen := summary.EventCount - 2
	if len(replay) != wantLen {
		t.Fatalf("replay count=%d want=%d body=%s", len(replay), wantLen, resumeOut.Body)
	}
	seen := map[int64]bool{}
	for i, ev := range replay {
		wantSeq := int64(3 + i)
		if ev.Seq != wantSeq || ev.StreamID != summary.StreamID || seen[ev.Seq] {
			t.Fatalf("replay order/dup wrong at %d: %+v", i, ev)
		}
		seen[ev.Seq] = true
	}
	if replay[len(replay)-1].Type != "end" || replay[len(replay)-1].Seq != summary.LastSeq {
		t.Fatalf("replay terminal wrong: %+v", replay[len(replay)-1])
	}
	if strings.Contains(resumeOut.Body, "13912345678") || !strings.Contains(resumeOut.Body, "[手机号_1]") {
		t.Fatalf("replay after real restart not redacted: %s", resumeOut.Body)
	}

	// 损坏尾行：强杀场景下往 NDJSON 末尾追加截断行，再起新进程重放必须 fail-closed 隔离、不假重放。
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"conversation_id":"` + summary.ConvID + `","stream_id":"` + summary.StreamID + `","seq":`)
	_ = f.Close()
	outCorrupt := filepath.Join(dir, "resume-corrupt.json")
	corruptEnv := []string{
		"YANBAN_B10_STREAM_HELPER=resume",
		"YANBAN_B10_STREAM_DIR=" + dir,
		"YANBAN_B10_STREAM_OUT=" + outCorrupt,
		"YANBAN_B10_STREAM_CONV=" + summary.ConvID,
		"YANBAN_B10_STREAM_ID=" + summary.StreamID,
		"YANBAN_B10_STREAM_LAST_SEQ=0",
	}
	ccmd, cout := batch10StartHelper(t, corruptEnv)
	cwait := make(chan error, 1)
	go func() { cwait <- ccmd.Wait() }()
	select {
	case err := <-cwait:
		if err != nil {
			t.Fatalf("corrupt resume helper failed: %v out=%s", err, cout.String())
		}
	case <-time.After(30 * time.Second):
		_ = batch10HardKill(ccmd.Process.Pid)
		t.Fatal("corrupt resume helper timeout")
	}
	var corruptOut struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(batch10WaitForFile(t, outCorrupt, 2*time.Second), &corruptOut); err != nil {
		t.Fatal(err)
	}
	if corruptOut.Status != 409 || !strings.Contains(corruptOut.Body, `"error_code":"resync_required"`) {
		t.Fatalf("corrupt tail must fail closed: status=%d body=%s", corruptOut.Status, corruptOut.Body)
	}
	var resync struct {
		OK            bool   `json:"ok"`
		ErrorCode     string `json:"error_code"`
		Recovered     bool   `json:"recovered"`
		RecoveredFile string `json:"recovered_file"`
	}
	if err := json.Unmarshal([]byte(corruptOut.Body), &resync); err != nil {
		t.Fatal(err)
	}
	if resync.OK || resync.ErrorCode != "resync_required" || !resync.Recovered || resync.RecoveredFile == "" {
		t.Fatalf("corrupt tail recovery fields wrong: %+v", resync)
	}
	if _, err := os.Stat(resync.RecoveredFile); err != nil {
		t.Fatalf("corrupt backup missing after real process restart: %s: %v", resync.RecoveredFile, err)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("corrupt original log should be isolated/removed: %v", err)
	}
}

type batch10BurstModel struct {
	mu       sync.Mutex
	emitErr  error
	pieces   int
	pieceLen int
}

func (m *batch10BurstModel) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("must stream")
}

func (m *batch10BurstModel) stream(ctx context.Context, _ []chatMessage, emit func(string) error) error {
	for i := 0; i < m.pieces; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		piece := strings.Repeat("x", m.pieceLen)
		if err := emit(piece); err != nil {
			m.mu.Lock()
			m.emitErr = err
			m.mu.Unlock()
			return err
		}
	}
	return nil
}

type batch10SlowWriter struct {
	hdr      http.Header
	buf      bytes.Buffer
	writes   int
	failOn   int
	failErr  error
	wroteHdr bool
}

func (w *batch10SlowWriter) Header() http.Header {
	if w.hdr == nil {
		w.hdr = http.Header{}
	}
	return w.hdr
}
func (w *batch10SlowWriter) WriteHeader(int) { w.wroteHdr = true }
func (w *batch10SlowWriter) Flush()          {}
func (w *batch10SlowWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.failOn > 0 && w.writes == w.failOn {
		return 0, w.failErr
	}
	return w.buf.Write(p)
}

func TestBatch10ChatStreamSlowConsumerBackpressureBounded(t *testing.T) {
	dir := t.TempDir()
	s := newChatStore(filepath.Join(dir, "chat.json"))
	model := &batch10BurstModel{pieces: 800, pieceLen: 64}
	s.models["burst"] = model
	id := batch7NewConversation(t, s)
	raw, _ := json.Marshal(map[string]any{"action": "stream", "id": id, "model": "burst", "text": "go"})
	req := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	// 第 3 次写模拟慢消费者写超时：此前 start + 第一片 delta 已写出，之后 error/end 仍可写出。
	w := &batch10SlowWriter{failOn: 3, failErr: os.ErrDeadlineExceeded}
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, req)
	model.mu.Lock()
	emitErr := model.emitErr
	model.mu.Unlock()
	if emitErr == nil || !strings.Contains(strings.ToLower(emitErr.Error()), "timeout") {
		t.Fatalf("slow consumer must abort upstream with timeout write error: %v", emitErr)
	}
	events := batch7ParseEvents(t, w.buf.String())
	var sawBackpressure, sawEnd bool
	for _, ev := range events {
		if ev.Type == "error" && ev.ErrorCode == "backpressure_timeout" {
			sawBackpressure = true
		}
		if ev.Type == "end" && ev.State == "interrupted" && ev.ErrorCode == "backpressure_timeout" {
			sawEnd = true
		}
	}
	if !sawBackpressure || !sawEnd {
		t.Fatalf("structured backpressure events missing: %+v body=%s", events, w.buf.String())
	}
	if len(w.buf.Bytes()) > 64<<10 {
		t.Fatalf("slow consumer response buffered too much: %d bytes", w.buf.Len())
	}
	// 同步写无无界队列；落盘/重放日志仍有界（默认 512 事件/256KB）。
	s.streamMu.Lock()
	log := s.streamLogs[id]
	evCount, byteCount := 0, 0
	if log != nil {
		evCount, byteCount = len(log.Events), log.Bytes
	}
	s.streamMu.Unlock()
	if log == nil || evCount == 0 || evCount > streamReplayMaxEvents || byteCount > streamReplayMaxBytes {
		t.Fatalf("replay log not bounded after backpressure: events=%d bytes=%d", evCount, byteCount)
	}
	logRaw, err := os.ReadFile(streamLogDiskPath(filepath.Join(dir, "chat.json")))
	if err != nil || len(logRaw) > streamReplayMaxBytes+4096 {
		t.Fatalf("disk replay log not bounded: size=%d err=%v", len(logRaw), err)
	}
	// 恢复能重放同一有界窗口，过旧 last_seq 仍按 resync 契约处理。
	w2 := batch7ChatPostRec(t, s, map[string]any{"action": "stream_resume", "id": id, "last_seq": 0})
	if w2.Code != 409 && w2.Code != 200 {
		t.Fatalf("resume after backpressure unexpected: %d %s", w2.Code, w2.Body)
	}
}

func TestBatch10ChatStreamBackpressureNoUnboundedQueueOnLargeStream(t *testing.T) {
	dir := t.TempDir()
	s := newChatStore(filepath.Join(dir, "chat.json"))
	s.streamDiskMaxEvents = 32
	s.streamDiskMaxBytes = 16 << 10
	model := &batch10BurstModel{pieces: 300, pieceLen: 40}
	s.models["many"] = model
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "many", "text": "go"})
	if w.Code != 200 {
		t.Fatalf("stream failed: %d %s", w.Code, w.Body)
	}
	logRaw, err := os.ReadFile(streamLogDiskPath(filepath.Join(dir, "chat.json")))
	if err != nil {
		t.Fatal(err)
	}
	if len(logRaw) > 16<<10+4096 {
		t.Fatalf("disk replay log exceeded configured bound: %d", len(logRaw))
	}
	w2 := batch7ChatPostRec(t, s, map[string]any{"action": "stream_resume", "id": id, "last_seq": 0})
	if w2.Code != 409 || !strings.Contains(w2.Body.String(), `"error_code":"resync_required"`) {
		t.Fatalf("over-bound old events must resync, not silently replay: %d %s", w2.Code, w2.Body)
	}
}
