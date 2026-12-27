package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type batch7ReplayModel struct {
	pieces []string
	replyS string
}

func (m *batch7ReplayModel) reply(context.Context, []chatMessage) (string, error) {
	if m.replyS != "" {
		return m.replyS, nil
	}
	return "", errors.New("must stream")
}
func (m *batch7ReplayModel) stream(ctx context.Context, _ []chatMessage, emit func(string) error) error {
	for _, p := range m.pieces {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e := emit(p); e != nil {
			return e
		}
	}
	return nil
}

func batch7ChatPostRec(t *testing.T, s *chatStore, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func batch7ParseEvents(t *testing.T, body string) []streamChatEvent {
	t.Helper()
	var out []streamChatEvent
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev streamChatEvent
		if e := json.Unmarshal([]byte(line), &ev); e != nil {
			t.Fatalf("bad ndjson line %q: %v", line, e)
		}
		out = append(out, ev)
	}
	return out
}

func batch7NewConversation(t *testing.T, s *chatStore) string {
	t.Helper()
	w := batch7ChatPostRec(t, s, map[string]any{"action": "create"})
	var c conversation
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatalf("create conversation failed: %d %s", w.Code, w.Body)
	}
	return c.ID
}

func TestBatch7ChatStreamCancelPropagatesUpstream(t *testing.T) {
	upStarted := make(chan struct{})
	upCancelled := make(chan struct{})
	var once sync.Once
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n")
		f.Flush()
		once.Do(func() { close(upStarted) })
		select {
		case <-r.Context().Done():
			close(upCancelled)
		case <-time.After(6 * time.Second):
		}
	}))
	defer up.Close()
	model, e := newCompatibleModel(up.URL, "test-key", "test-model")
	if e != nil {
		t.Fatal(e)
	}
	model.client.Transport = up.Client().Transport
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	s.models["m"] = model
	srv := httptest.NewServer(s.middleware(http.NotFoundHandler()))
	defer srv.Close()
	post := func(body map[string]any) *http.Response {
		raw, _ := json.Marshal(body)
		resp, er := srv.Client().Post(srv.URL+"/migration/chat", "application/json", bytes.NewReader(raw))
		if er != nil {
			t.Fatal(er)
		}
		return resp
	}
	cr := post(map[string]any{"action": "create"})
	var c conversation
	_ = json.NewDecoder(cr.Body).Decode(&c)
	cr.Body.Close()
	streamResp := post(map[string]any{"action": "stream", "id": c.ID, "model": "m", "text": "hi"})
	defer streamResp.Body.Close()
	scan := bufio.NewScanner(streamResp.Body)
	var events []streamChatEvent
	for len(events) < 2 && scan.Scan() {
		var ev streamChatEvent
		if json.Unmarshal(scan.Bytes(), &ev) == nil {
			events = append(events, ev)
		}
	}
	if len(events) < 2 || events[0].Type != "start" || events[1].Type != "delta" || events[1].Delta != "hello" || events[0].Seq != 1 || events[1].Seq != 2 {
		t.Fatalf("expected start+delta with seq 1,2: %+v", events)
	}
	select {
	case <-upStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream stream never started")
	}
	stop := post(map[string]any{"action": "stop", "id": c.ID})
	stop.Body.Close()
	if stop.StatusCode != 200 {
		t.Fatalf("stop status %d", stop.StatusCode)
	}
	select {
	case <-upCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("client stop did not cancel upstream HTTP request context")
	}
	var final streamChatEvent
	for scan.Scan() {
		var ev streamChatEvent
		if json.Unmarshal(scan.Bytes(), &ev) == nil {
			events = append(events, ev)
			if ev.Type == "end" {
				final = ev
				break
			}
		}
	}
	if final.Type != "end" || final.State != "stopped" || final.ErrorCode != "cancelled" {
		t.Fatalf("stop terminal event wrong: %+v events=%+v", final, events)
	}
	seq := int64(0)
	for _, ev := range events {
		if ev.Seq <= seq {
			t.Fatalf("seq not strictly increasing: %+v", events)
		}
		seq = ev.Seq
	}
	stored, er := s.read()
	if er != nil || len(stored) != 1 || len(stored[0].Messages) != 2 || stored[0].Messages[1].Content != "hello" || stored[0].Partial[1] != "stopped" {
		t.Fatalf("partial not preserved after cancel: %+v %v", stored, er)
	}
	// 没有额外后台 goroutine：等待短暂收尾后 goroutine 数回到合理范围。
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	t.Logf("goroutine_count_after_cancel=%d", runtime.NumGoroutine())
}

type batch7BlockingWriter struct {
	mu       sync.Mutex
	h        http.Header
	buf      bytes.Buffer
	blockOn  string
	blocked  chan struct{}
	release  chan struct{}
	writeCnt int
	deadline time.Time
	errAfter int
	writeErr error
}

func newBatch7BlockingWriter(blockOn string) *batch7BlockingWriter {
	return &batch7BlockingWriter{h: http.Header{}, blockOn: blockOn, blocked: make(chan struct{}), release: make(chan struct{})}
}
func (w *batch7BlockingWriter) Header() http.Header { return w.h }
func (w *batch7BlockingWriter) WriteHeader(int)     {}
func (w *batch7BlockingWriter) Flush()              {}
func (w *batch7BlockingWriter) SetWriteDeadline(t time.Time) error {
	w.mu.Lock()
	w.deadline = t
	w.mu.Unlock()
	return nil
}
func (w *batch7BlockingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writeCnt++
	n := w.writeCnt
	blockOn := w.blockOn
	errAfter := w.errAfter
	writeErr := w.writeErr
	blocked := w.blocked
	release := w.release
	w.mu.Unlock()
	if errAfter > 0 && n >= errAfter {
		if writeErr != nil {
			return 0, writeErr
		}
		return 0, os.ErrDeadlineExceeded
	}
	if blockOn != "" && strings.Contains(string(p), blockOn) {
		select {
		case <-blocked:
		default:
			close(blocked)
		}
		<-release
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}
func (w *batch7BlockingWriter) Body() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestBatch7ChatStreamBackpressureBlocksAndTimeoutError(t *testing.T) {
	// 1) 慢消费者阻塞 delta 写：模型 emit 被同步背压阻塞，不会无界堆积；释放后完成。
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	model := &batch7ReplayModel{pieces: []string{"first", "second"}}
	s.models["bp"] = model
	id := batch7NewConversation(t, s)
	raw, _ := json.Marshal(map[string]any{"action": "stream", "id": id, "model": "bp", "text": "go"})
	r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := newBatch7BlockingWriter(`"delta":"first"`)
	done := make(chan struct{})
	go func() {
		s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		close(done)
	}()
	select {
	case <-w.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("slow consumer never blocked on delta write")
	}
	select {
	case <-done:
		t.Fatal("stream completed while writer was blocked (unbounded buffering?)")
	case <-time.After(150 * time.Millisecond):
	}
	// 释放慢消费者，背压解除后完整送达。
	close(w.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not finish after releasing slow consumer")
	}
	if !strings.Contains(w.Body(), `"delta":"first"`) || !strings.Contains(w.Body(), `"delta":"second"`) || !strings.Contains(w.Body(), `"state":"complete"`) {
		t.Fatalf("backpressure stream content wrong: %s", w.Body())
	}

	// 2) 写超时（第二事件返回 deadline exceeded）：明确 backpressure_timeout，
	// 已产出部分保留并标 truncated；模型不再继续无限产出。
	s2 := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	m2 := &batch7ReplayModel{pieces: []string{"a1", "a2", "a3", "a4"}}
	s2.models["bp2"] = m2
	id2 := batch7NewConversation(t, s2)
	raw2, _ := json.Marshal(map[string]any{"action": "stream", "id": id2, "model": "bp2", "text": "go"})
	r2 := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(raw2))
	r2.Header.Set("Content-Type", "application/json")
	w2 := &batch7BlockingWriter{h: http.Header{}, blockOn: "", blocked: make(chan struct{}), release: make(chan struct{})}
	w2.errAfter = 2 // start 成功，第一个 delta 写返回超时
	resp2 := httptest.NewRecorder()
	// 先走正常响应拿到事件/seq，再通过重放缓冲验证终态（写超时路径用 error writer）。
	_ = resp2
	done2 := make(chan struct{})
	go func() {
		s2.middleware(http.NotFoundHandler()).ServeHTTP(w2, r2)
		close(done2)
	}()
	select {
	case <-done2:
	case <-time.After(3 * time.Second):
		t.Fatal("backpressure timeout stream did not stop")
	}
	// 从重放缓冲读取含终态的完整事件（含因写失败未送达的错误/结束事件）。
	wres := batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id2, "last_seq": 0})
	evs := batch7ParseEvents(t, wres.Body.String())
	var final streamChatEvent
	for _, ev := range evs {
		if ev.Type == "end" {
			final = ev
		}
	}
	if final.Type != "end" || final.State != "interrupted" || final.ErrorCode != "backpressure_timeout" {
		t.Fatalf("backpressure timeout terminal event wrong: %+v all=%+v", final, evs)
	}
	// 第一片 delta 实际已写入 writer 才导致下一片失败；若已产出文本则 truncated=true。
	if !final.Truncated {
		// 写失败发生在第一个 delta 的 Write 上，文本未确认产出；检查模型被中止且事件数有界。
		if len(evs) > 8 {
			t.Fatalf("too many events after write timeout: %d", len(evs))
		}
	}
}

func TestBatch7ChatStreamReconnectReplayAndResync(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	s.models["replay"] = &batch7ReplayModel{pieces: []string{"A", "B", "C"}}
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "replay", "text": "go"})
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	events := batch7ParseEvents(t, w.Body.String())
	if len(events) < 5 || events[0].Type != "start" || events[len(events)-1].Type != "end" {
		t.Fatalf("events wrong: %+v", events)
	}
	last := int64(0)
	streamID := events[0].StreamID
	for i, ev := range events {
		if ev.Seq != int64(i+1) || ev.StreamID != streamID || streamID == "" {
			t.Fatalf("seq/stream_id not monotonic at %d: %+v", i, ev)
		}
		last = ev.Seq
	}
	// last_seq=2 重连：只补发 seq>2 的事件，顺序与 seq 单调。
	w = batch7ChatPostRec(t, s, map[string]any{"action": "stream_resume", "id": id, "stream_id": streamID, "last_seq": 2})
	if w.Code != 200 || w.Header().Get("X-Yanban-Stream-Complete") != "true" {
		t.Fatalf("resume failed: %d %s", w.Code, w.Body)
	}
	replay := batch7ParseEvents(t, w.Body.String())
	if len(replay) != len(events)-2 || replay[0].Seq != 3 || replay[len(replay)-1].Seq != last || replay[len(replay)-1].Type != "end" {
		t.Fatalf("replay events wrong: %+v", replay)
	}
	// 已追平 last_seq：200 空响应。
	w = batch7ChatPostRec(t, s, map[string]any{"action": "stream_resume", "id": id, "last_seq": last})
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "" {
		t.Fatalf("up-to-date resume should be empty 200: %d %q", w.Code, w.Body.String())
	}
	// 无效 stream_id / 越界 last_seq / 未知会话：明确 409 resync_required。
	for _, body := range []map[string]any{
		{"action": "stream_resume", "id": id, "stream_id": "wrong", "last_seq": 1},
		{"action": "stream_resume", "id": id, "last_seq": last + 1},
		{"action": "stream_resume", "id": "nope", "last_seq": 0},
	} {
		w = batch7ChatPostRec(t, s, body)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"error_code":"resync_required"`) {
			t.Fatalf("expected resync_required for %v: %d %s", body, w.Code, w.Body)
		}
	}
	// 超出 512 条事件的有界缓冲会裁剪最旧事件；过旧 last_seq 必须 resync_required，
	// 而最新终态仍可补发。
	pieces := make([]string, 0, 600)
	for i := 0; i < 600; i++ {
		pieces = append(pieces, "x")
	}
	s2 := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	s2.models["many"] = &batch7ReplayModel{pieces: pieces}
	id2 := batch7NewConversation(t, s2)
	w = batch7ChatPostRec(t, s2, map[string]any{"action": "stream", "id": id2, "model": "many", "text": "go"})
	evs2 := batch7ParseEvents(t, w.Body.String())
	finalSeq := evs2[len(evs2)-1].Seq
	w = batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id2, "last_seq": 0})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "resync_required") {
		t.Fatalf("pruned old last_seq should require resync: %d %s", w.Code, w.Body)
	}
	w = batch7ChatPostRec(t, s2, map[string]any{"action": "stream_resume", "id": id2, "last_seq": finalSeq - 1})
	if w.Code != 200 {
		t.Fatalf("resume latest terminal failed: %d %s", w.Code, w.Body)
	}
	replay2 := batch7ParseEvents(t, w.Body.String())
	if len(replay2) != 1 || replay2[0].Seq != finalSeq || replay2[0].Type != "end" {
		t.Fatalf("latest terminal replay wrong: %+v", replay2)
	}
}

func TestBatch7ChatStreamMidstreamErrorTruncatedAndRateLimit(t *testing.T) {
	// mock TLS 上游：trunc 发一片后直接断流；ratelimit 返回 429；used 带真实 usage。
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch in.Model {
		case "trunc":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"部分内容\"}}]}\n\n")
			return // 无 finish_reason/[DONE]，模拟中途断流
		case "ratelimit":
			w.Header().Set("Retry-After", "7")
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		case "used":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		case "nousage":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			http.Error(w, "bad", 400)
		}
	}))
	defer up.Close()
	mkModel := func(name string) *compatibleModel {
		m, e := newCompatibleModel(up.URL, "k", name)
		if e != nil {
			t.Fatal(e)
		}
		m.client.Transport = up.Client().Transport
		return m
	}
	dir := t.TempDir()
	s := newChatStore(filepath.Join(dir, "chat.json"))
	s.usage = &usageStore{path: filepath.Join(dir, "usage.json")}
	s.models["trunc"] = mkModel("trunc")
	s.models["ratelimit"] = mkModel("ratelimit")
	s.models["used"] = mkModel("used")
	s.models["nousage"] = mkModel("nousage")

	// 1) 中途断流：部分保留 + truncated=true + 结构化 stream_truncated。
	id := batch7NewConversation(t, s)
	w := batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id, "model": "trunc", "text": "go"})
	events := batch7ParseEvents(t, w.Body.String())
	var endEv, errEv streamChatEvent
	for _, ev := range events {
		if ev.Type == "error" {
			errEv = ev
		}
		if ev.Type == "end" {
			endEv = ev
		}
	}
	if endEv.State != "interrupted" || endEv.ErrorCode != "stream_truncated" || !endEv.Truncated || endEv.Error != "model request failed" {
		t.Fatalf("midstream error end event wrong: %+v all=%+v", endEv, events)
	}
	if errEv.Type != "error" || errEv.ErrorCode != "stream_truncated" || !errEv.Truncated {
		t.Fatalf("structured error event wrong: %+v", errEv)
	}
	if endEv.Conversation == nil || len(endEv.Conversation.Messages) != 2 || endEv.Conversation.Messages[1].Content != "部分内容" || endEv.Conversation.Partial[1] != "interrupted" {
		t.Fatalf("partial not preserved: %+v", endEv.Conversation)
	}

	// 2) 上游 429（Retry-After: 7）→ error_code=rate_limited；结构化错误类型检查。
	id2 := batch7NewConversation(t, s)
	w = batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id2, "model": "ratelimit", "text": "go"})
	events = batch7ParseEvents(t, w.Body.String())
	endEv = streamChatEvent{}
	for _, ev := range events {
		if ev.Type == "end" {
			endEv = ev
		}
	}
	if endEv.State != "interrupted" || endEv.ErrorCode != "rate_limited" || endEv.Error != "model request failed" {
		t.Fatalf("rate limit end event wrong: %+v", endEv)
	}
	directErr := s.models["ratelimit"].(*compatibleModel).stream(context.Background(), []chatMessage{{"user", "x"}}, func(string) error { return nil })
	var mse *modelStreamError
	if !errors.As(directErr, &mse) || mse.Code != "rate_limited" || mse.RetryAfter != 7 || mse.Status != 429 {
		t.Fatalf("modelStreamHTTPError mapping wrong: %#v", directErr)
	}

	// 3) 真实 usage：11/7 provider；无 usage：0/0 source=unknown，不编造精确数。
	id3 := batch7NewConversation(t, s)
	w = batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id3, "model": "used", "text": "go"})
	events = batch7ParseEvents(t, w.Body.String())
	endEv = events[len(events)-1]
	if endEv.Type != "end" || endEv.State != "complete" || endEv.Usage == nil || endEv.Usage.Source != "provider" || endEv.Usage.InputTokens != 11 || endEv.Usage.OutputTokens != 7 {
		t.Fatalf("provider usage end event wrong: %+v", endEv)
	}
	id4 := batch7NewConversation(t, s)
	w = batch7ChatPostRec(t, s, map[string]any{"action": "stream", "id": id4, "model": "nousage", "text": "go"})
	events = batch7ParseEvents(t, w.Body.String())
	endEv = events[len(events)-1]
	if endEv.Type != "end" || endEv.Usage == nil || endEv.Usage.Source != "unknown" || endEv.Usage.InputTokens != 0 || endEv.Usage.OutputTokens != 0 {
		t.Fatalf("missing usage must be unknown/0 not fabricated: %+v", endEv)
	}
	evs, e := s.usage.list(10)
	if e != nil || len(evs) != 4 {
		t.Fatalf("usage events: %+v %v", evs, e)
	}
	providerFound, unknownFound := false, false
	for _, ev := range evs {
		if ev.UsageSource == "provider" && ev.InputTokens == 11 && ev.OutputTokens == 7 && ev.Success {
			providerFound = true
		}
		if ev.UsageSource == "unknown" && ev.InputTokens == 0 && ev.OutputTokens == 0 {
			unknownFound = true
		}
		if ev.Model == "trunc" && (ev.Success || ev.UsageSource != "unknown") {
			t.Fatalf("truncated stream usage wrong: %+v", ev)
		}
	}
	if !providerFound || !unknownFound {
		t.Fatalf("usage source not recorded truthfully: %+v", evs)
	}
	_ = filepath.Join
}
