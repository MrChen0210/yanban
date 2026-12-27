package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch9ChatStreamPersistentReplayRestartAndRedaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.json")
	s := newChatStore(path)
	s.models["replay"] = &batch7ReplayModel{pieces: []string{"第一段", "第二段 手机 13800138000", "第三段"}}
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "replay", "text": "go", "task": "task-stream-1"})
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	events := batch7ParseEvents(t, w.Body.String())
	if len(events) < 5 || events[len(events)-1].Type != "end" {
		t.Fatalf("stream events wrong: %+v", events)
	}
	streamID := events[0].StreamID
	last := events[len(events)-1].Seq
	// 所有事件带 task 且 seq 连续。
	for i, ev := range events {
		if ev.Seq != int64(i+1) || ev.Task != "task-stream-1" || ev.StreamID != streamID {
			t.Fatalf("event %d wrong: %+v", i, ev)
		}
	}
	// 落盘日志存在且不含原始手机号（按既有脱敏契约占位），包含占位符与 task。
	logPath := streamLogDiskPath(path)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("stream log not persisted: %v", err)
	}
	if strings.Contains(string(raw), "13800138000") {
		t.Fatalf("stream log persisted raw phone: %s", raw)
	}
	if !strings.Contains(string(raw), "[手机号_1]") || !strings.Contains(string(raw), `"task":"task-stream-1"`) {
		t.Fatalf("stream log missing redacted placeholder/task: %s", raw)
	}

	// 模拟进程重启：重开 store 从落盘日志恢复。
	s2 := newChatStore(path)
	// 断点续传 last_seq=2：只补发 seq>2，顺序完整不重不漏。
	w2 := batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id, "stream_id": streamID, "last_seq": 2})
	if w2.Code != 200 || w2.Header().Get("X-Yanban-Stream-Complete") != "true" {
		t.Fatalf("restart resume failed: %d %s", w2.Code, w2.Body)
	}
	replay := batch7ParseEvents(t, w2.Body.String())
	if len(replay) != len(events)-2 {
		t.Fatalf("replay count=%d want=%d body=%s", len(replay), len(events)-2, w2.Body)
	}
	for i, ev := range replay {
		wantSeq := int64(3 + i)
		if ev.Seq != wantSeq || ev.StreamID != streamID {
			t.Fatalf("replay order wrong at %d: %+v", i, ev)
		}
	}
	if replay[len(replay)-1].Type != "end" || replay[len(replay)-1].Seq != last {
		t.Fatalf("replay terminal wrong: %+v", replay)
	}
	// 重启后重放 delta 是脱敏占位文本，不是原手机号。
	replayJSON := w2.Body.String()
	if strings.Contains(replayJSON, "13800138000") || !strings.Contains(replayJSON, "[手机号_1]") {
		t.Fatalf("replayed delta not redacted: %s", replayJSON)
	}
	// 追平 last_seq：200 空响应。
	w2 = batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id, "last_seq": last})
	if w2.Code != 200 || strings.TrimSpace(w2.Body.String()) != "" {
		t.Fatalf("up-to-date resume should be empty 200: %d %q", w2.Code, w2.Body.String())
	}
}

func TestBatch9ChatStreamPersistentRotationResyncAndBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.json")
	s := newChatStore(path)
	s.streamDiskMaxEvents = 4
	s.streamDiskMaxBytes = 4096
	pieces := []string{"a", "b", "c", "d", "e", "f"}
	s.models["many"] = &batch7ReplayModel{pieces: pieces}
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "many", "text": "go"})
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	events := batch7ParseEvents(t, w.Body.String())
	finalSeq := events[len(events)-1].Seq
	streamID := events[0].StreamID
	logPath := streamLogDiskPath(path)
	raw, _ := os.ReadFile(logPath)
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines > 4 {
		t.Fatalf("disk log exceeded event cap: lines=%d", lines)
	}
	if int64(len(raw)) > 4096 {
		t.Fatalf("disk log exceeded byte cap: %d", len(raw))
	}
	// 重启后只剩窗口内最后 4 条；过旧 last_seq 返回 resync_required + earliest_seq。
	s2 := newChatStore(path)
	w2 := batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id, "stream_id": streamID, "last_seq": 0})
	if w2.Code != 409 || !strings.Contains(w2.Body.String(), `"error_code":"resync_required"`) {
		t.Fatalf("out-of-window resume should resync: %d %s", w2.Code, w2.Body.String())
	}
	var resync struct {
		OK          bool   `json:"ok"`
		ErrorCode   string `json:"error_code"`
		EarliestSeq int64  `json:"earliest_seq"`
		LastSeq     int64  `json:"last_seq"`
	}
	if e := json.Unmarshal(w2.Body.Bytes(), &resync); e != nil {
		t.Fatal(e)
	}
	if resync.OK || resync.ErrorCode != "resync_required" || resync.EarliestSeq != finalSeq-3 || resync.LastSeq != finalSeq {
		t.Fatalf("resync earliest_seq wrong: %+v body=%s", resync, w2.Body.String())
	}
	// 从 earliest_seq-1 重放：完整恢复窗口内 4 条，顺序连续。
	w2 = batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id, "stream_id": streamID, "last_seq": resync.EarliestSeq - 1})
	if w2.Code != 200 {
		t.Fatalf("resume within window failed: %d %s", w2.Code, w2.Body)
	}
	replay := batch7ParseEvents(t, w2.Body.String())
	if len(replay) != 4 || replay[0].Seq != resync.EarliestSeq || replay[3].Seq != finalSeq {
		t.Fatalf("window replay wrong: %+v", replay)
	}
	// 字节上限轮转：很小的字节上限下文件不得超过上限，旧事件不可重放。
	path2 := filepath.Join(dir, "chat2.json")
	sb := newChatStore(path2)
	sb.streamDiskMaxBytes = 700
	sb.models["big"] = &batch7ReplayModel{pieces: []string{strings.Repeat("x", 80), strings.Repeat("y", 80), strings.Repeat("z", 80), strings.Repeat("w", 80), "tail"}}
	id2 := batch7NewConversation(t, sb)
	w3 := batch7ChatPostRec(t, sb, map[string]any{"action": "stream", "id": id2, "model": "big", "text": "go"})
	if w3.Code != 200 {
		t.Fatalf("stream big: %d %s", w3.Code, w3.Body)
	}
	raw2, _ := os.ReadFile(streamLogDiskPath(path2))
	if int64(len(raw2)) > 700 {
		t.Fatalf("disk log byte cap exceeded: %d", len(raw2))
	}
	sb2 := newChatStore(path2)
	w4 := batch7ChatPostRec(t, sb2, map[string]any{"action": "stream_resume", "id": id2, "last_seq": 0})
	if w4.Code != 409 || !strings.Contains(w4.Body.String(), `"error_code":"resync_required"`) {
		t.Fatalf("byte-rotated old stream should resync: %d %s", w4.Code, w4.Body)
	}
}

func TestBatch9ChatStreamLogCorruptTailIsolationAndRedactionFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.json")
	s := newChatStore(path)
	s.models["one"] = &batch7ReplayModel{pieces: []string{"hello", "world"}}
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "one", "text": "go"})
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	logPath := streamLogDiskPath(path)
	orig, _ := os.ReadFile(logPath)
	if len(orig) == 0 {
		t.Fatal("expected persisted stream log")
	}
	// 人为追加截断尾行，模拟写入中断。
	f, e := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = f.WriteString(`{"conversation_id":"` + id + `","stream_id":"broken","seq":99`)
	_ = f.Close()
	s2 := newChatStore(path)
	if !s2.streamRecovered || s2.streamRecoveredFile == "" {
		t.Fatalf("corrupt tail should be isolated with backup: recovered=%v file=%q", s2.streamRecovered, s2.streamRecoveredFile)
	}
	backupBytes, e := os.ReadFile(s2.streamRecoveredFile)
	if e != nil || len(backupBytes) <= len(orig) {
		t.Fatalf("corrupt backup missing truncated tail: err=%v len=%d orig=%d", e, len(backupBytes), len(orig))
	}
	// fail-closed：不假重放，返回 resync_required 并带 recovered 标记。
	w2 := batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id, "last_seq": 0})
	if w2.Code != 409 || !strings.Contains(w2.Body.String(), `"error_code":"resync_required"`) ||
		!strings.Contains(w2.Body.String(), `"recovered":true`) || !strings.Contains(w2.Body.String(), `"recovered_file"`) {
		t.Fatalf("corrupt log must fail closed with recovery marker: %d %s", w2.Code, w2.Body.String())
	}
	// 原损坏文件已被移走，新流可正常写干净日志并重启重放。
	_ = os.Remove(s2.path)
	_ = os.WriteFile(s2.path, []byte("[]"), 0600)
	s2.models["one"] = &batch7ReplayModel{pieces: []string{"fresh"}}
	id2 := batch7NewConversation(t, s2)
	w3 := batch7ChatPostRec(t, s2, map[string]any{"action": "stream", "id": id2, "model": "one", "text": "go"})
	if w3.Code != 200 {
		t.Fatalf("new stream after recovery: %d %s", w3.Code, w3.Body)
	}
	s3 := newChatStore(path)
	w4 := batch7ChatPostRec(t, s3, map[string]any{"action": "stream_resume", "id": id2, "last_seq": 0})
	if w4.Code != 200 || !strings.Contains(w4.Body.String(), `"delta":"fresh"`) {
		t.Fatalf("fresh stream after recovery not replayable: %d %s", w4.Code, w4.Body)
	}

	// 落盘脱敏失败：磁盘日志只能写入拦截占位，不能含原始密钥；内存事件不假称已脱敏。
	origRedact := chatRedact
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("redact boom") }
	defer func() { chatRedact = origRedact }()
	path2 := filepath.Join(dir, "chat2.json")
	sr := newChatStore(path2)
	log := sr.beginStreamLog("conv-redact-fail")
	secret := "sk-live-secret-1234567890"
	sr.appendStreamEvent(log, streamChatEvent{Type: "delta", Seq: 1, StreamID: log.ID, Delta: secret})
	raw, _ := os.ReadFile(streamLogDiskPath(path2))
	if strings.Contains(string(raw), secret) {
		t.Fatalf("redaction failure leaked raw delta to disk: %s", raw)
	}
	if !strings.Contains(string(raw), "redaction_blocked") && !strings.Contains(string(raw), "脱敏失败已拦截") {
		t.Fatalf("redaction failure not marked in disk log: %s", raw)
	}
	// 恢复脱敏后重启加载该日志，重放同样不含原值。
	chatRedact = origRedact
	sr2 := newChatStore(path2)
	w5 := batch7ChatPostRec(t, sr2, map[string]any{"action": "stream_resume", "id": "conv-redact-fail", "last_seq": 0})
	if w5.Code != 200 || strings.Contains(w5.Body.String(), secret) {
		t.Fatalf("replay leaked secret: %d %s", w5.Code, w5.Body.String())
	}
}
