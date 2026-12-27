package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestMagpieServer(t *testing.T, record func(model string, messages []chatMessage)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("magpie loopback request must not need a key")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"demo-chat","owned_by":"magpie"},{"id":"demo-reasoner"}]}`))
	})
	mux.HandleFunc("/v1/magpie/accounts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"accounts":[{"email":"owner@example.com"}]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string        `json:"model"`
			Messages []chatMessage `json:"messages"`
			Stream   bool          `json:"stream"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad", 400)
			return
		}
		if record != nil {
			record(req.Model, req.Messages)
		}
		if req.Model == "broken" {
			http.Error(w, "upstream down", 500)
			return
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"你好\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"，Magpie\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"非流式真回复"}}],"usage":{"prompt_tokens":12,"completion_tokens":5}}`))
	})
	return httptest.NewServer(mux)
}

// 聊天真接后端模型：Magpie 网关目录真实探测 → 模型目录 → 流式 NDJSON → 落盘 → 用量真记录。
func TestChatStreamsRealMagpieModelAndRecordsUsage(t *testing.T) {
	var mu sync.Mutex
	var lastModel string
	var lastMessages []chatMessage
	srv := newTestMagpieServer(t, func(model string, msgs []chatMessage) {
		mu.Lock()
		lastModel, lastMessages = model, msgs
		mu.Unlock()
	})
	defer srv.Close()
	g := newMagpieGateway()
	g.ttl = 0
	g.candidates = func() []magpieCandidate { return []magpieCandidate{{"test", srv.URL + "/v1"}} }
	g.key = func() string { return "" }
	hub := newModelHub(nil, nil, g, nil)

	// 1. 桌面核心真连接 + 模型目录只含真实探测到的 Magpie 模型
	r := httptest.NewRequest("GET", "/migration/core/status", nil)
	w := httptest.NewRecorder()
	hub.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"connected":true`) || !strings.Contains(w.Body.String(), `"magpie_available":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	r = httptest.NewRequest("GET", "/migration/models", nil)
	w = httptest.NewRecorder()
	hub.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"magpie:demo-chat"`) || !strings.Contains(w.Body.String(), `"id":"magpie:demo-reasoner"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// Magpie 状态接口直读真实目录，无需设置
	r = httptest.NewRequest("GET", "/migration/magpie", nil)
	w = httptest.NewRecorder()
	g.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) || !strings.Contains(w.Body.String(), "owner@example.com") {
		t.Fatal(w.Code, w.Body.String())
	}

	// 2. 共享记忆 + 用量 + 聊天（流式）
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.hub = hub
	chat.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	_, _, _ = chat.memory.write("desktop", "主人偏好简洁回答")
	usage := &usageStore{path: filepath.Join(dir, "usage.json")}
	chat.usage = usage
	handler := chat.middleware(http.NotFoundHandler())
	call := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	// 模型列表不再含 fixture
	if body := call(`{"action":"models"}`).Body.String(); strings.Contains(body, "fixture") || !strings.Contains(body, "magpie:demo-chat") {
		t.Fatal(body)
	}
	id := ""
	var c conversation
	if json.Unmarshal(call(`{"action":"create"}`).Body.Bytes(), &c) != nil {
		t.Fatal("create failed")
	}
	id = c.ID
	rec := call(`{"action":"stream","id":"` + id + `","model":"magpie:demo-chat","text":"打个招呼"}`)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("stream %d %s", rec.Code, rec.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	var events []streamChatEvent
	for _, line := range lines {
		var ev streamChatEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			t.Fatalf("bad ndjson line: %s", line)
		}
		events = append(events, ev)
	}
	if len(events) < 4 || events[0].Type != "start" || events[1].Delta != "你好" || events[2].Delta != "，Magpie" || events[len(events)-1].Type != "end" || events[len(events)-1].State != "complete" {
		t.Fatalf("unexpected stream events: %+v", events)
	}
	end := events[len(events)-1]
	if end.Conversation == nil || len(end.Conversation.Messages) != 2 || end.Conversation.Messages[1].Content != "你好，Magpie" {
		t.Fatalf("stream did not persist real reply: %+v", end.Conversation)
	}
	mu.Lock()
	modelUsed, msgs := lastModel, lastMessages
	mu.Unlock()
	if modelUsed != "demo-chat" {
		t.Fatalf("upstream model = %q", modelUsed)
	}
	memOK := false
	for _, m := range msgs { if m.Role == "system" && strings.Contains(m.Content, "主人偏好简洁回答") { memOK = true } }
	if len(msgs) < 2 || !memOK {
		t.Fatalf("shared memory not sent to model: %+v", msgs)
	}
	// 3. 非流式 send 真返回 + token 用量真落盘
	rec = call(`{"action":"send","id":"` + id + `","model":"magpie:demo-chat","text":"再来一句"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "非流式真回复") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	evs, e := usage.list(10)
	if e != nil || len(evs) != 2 || evs[len(evs)-1].Model != "magpie:demo-chat" || evs[len(evs)-1].Channel != "magpie" || !evs[len(evs)-1].Success {
		t.Fatalf("usage not recorded: %+v err=%v", evs, e)
	}
	foundTokens := false
	for _, ev := range evs {
		if ev.InputTokens == 12 && ev.OutputTokens == 5 {
			foundTokens = true
		}
	}
	if !foundTokens {
		t.Fatalf("real token usage missing: %+v", evs)
	}
	sum, e := usage.summary(0, 0, 7)
	if e != nil || sum.Requests != 2 || sum.Success != 2 {
		t.Fatalf("usage summary: %+v err=%v", sum, e)
	}
	// 4. 上游失败：stream 发 error/end interrupted，不写假回复
	rec = call(`{"action":"stream","id":"` + id + `","model":"magpie:broken","text":"x"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"interrupted"`) || !strings.Contains(rec.Body.String(), `"error":"model request failed"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "示例回复") || strings.Contains(rec.Body.String(), "模拟") {
		t.Fatal("failure produced fake reply")
	}
}

func TestModelHubHidesUnconfiguredSources(t *testing.T) {
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return nil }
	cli := newCLIManager(t.TempDir(), func(string) (string, error) { return "", context.DeadlineExceeded })
	hub := newModelHub(newProviderSettings(filepath.Join(t.TempDir(), "none.dpapi")), newPresetStore(filepath.Join(t.TempDir(), "p.dpapi")), g, cli)
	cat := hub.catalog(context.Background(), true)
	if len(cat.Models) != 0 {
		t.Fatalf("unconfigured sources must not expose models: %+v", cat.Models)
	}
	for _, p := range cat.Providers {
		if p.Source == "preset" && p.Configured {
			t.Fatal("unconfigured preset shown")
		}
		if p.Source == "cli" && (p.Available || len(p.Models) > 0) {
			t.Fatalf("uninstalled cli shown as usable: %+v", p)
		}
		if p.Source == "magpie" && p.Available {
			t.Fatal("unavailable magpie shown")
		}
	}
	if _, e := hub.resolveModel(context.Background(), "cli:codex:gpt-x"); e == nil {
		t.Fatal("uninstalled cli resolved")
	}
	if _, e := hub.resolveModel(context.Background(), "magpie:demo-chat"); e == nil {
		t.Fatal("unavailable magpie resolved")
	}
}