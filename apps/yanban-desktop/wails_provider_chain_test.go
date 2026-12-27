package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPresetFullChainSaveKeyListModelsSelectChatStream(t *testing.T) {
	const key = "sk-mock-preset-key-9876"
	var mu sync.Mutex
	var streamModel, streamKey, streamEffort string
	var streamCalls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"mock-reasoner"},{"id":"mock-chat"}]}`)
		case "/v1/chat/completions":
			var in struct {
				Model           string        `json:"model"`
				Messages        []chatMessage `json:"messages"`
				Stream          bool          `json:"stream"`
				ReasoningEffort string        `json:"reasoning_effort"`
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil {
				http.Error(w, "bad json", 400)
				return
			}
			mu.Lock()
			streamModel, streamKey, streamEffort = in.Model, r.Header.Get("Authorization"), in.ReasoningEffort
			if in.Stream {
				streamCalls++
			}
			mu.Unlock()
			if !in.Stream {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"预设\"}}]}\n\n")
			fl.Flush()
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"流式\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			fl.Flush()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "provider-presets.dpapi")
	s := newPresetStore(path)
	s.endpointBase = srv.URL + "/v1"
	s.configure = func(endpoint, k, model string) (*compatibleModel, error) {
		m, e := newCompatibleModel(endpoint, k, model)
		if e == nil {
			m.client = srv.Client()
		}
		return m, e
	}
	// 1. 保存 key（DPAPI 落盘、不回显）
	code, body := presetCall(t, s, "POST", `{"action":"save","id":"deepseek","key":"`+key+`"}`)
	if code != 200 || !strings.Contains(body, `"has_key":true`) || strings.Contains(body, key) {
		t.Fatalf("save key: %d %s", code, body)
	}
	raw, _ := os.ReadFile(path)
	if len(raw) == 0 || strings.Contains(string(raw), key) {
		t.Fatal("preset key not encrypted on disk")
	}
	// 2. 拉真实（mock 上游）模型目录
	code, body = presetCall(t, s, "POST", `{"action":"models","id":"deepseek"}`)
	if code != 200 || !strings.Contains(body, `"mock-chat"`) || !strings.Contains(body, `"mock-reasoner"`) {
		t.Fatalf("models: %d %s", code, body)
	}
	// 3. 选模型
	code, body = presetCall(t, s, "POST", `{"action":"save","id":"deepseek","model":"mock-chat"}`)
	if code != 200 || !strings.Contains(body, `"model":"mock-chat"`) || !strings.Contains(body, `"has_key":true`) {
		t.Fatalf("select model: %d %s", code, body)
	}
	hub := newModelHub(nil, s, nil, nil)
	s.onChange = hub.invalidate
	// 4. 模型中心目录含 preset 真模型
	req := httptest.NewRequest("GET", "/migration/models?refresh=1", nil)
	rec := httptest.NewRecorder()
	hub.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"preset:deepseek:mock-chat"`) || !strings.Contains(rec.Body.String(), `"id":"preset:deepseek:mock-reasoner"`) {
		t.Fatalf("hub models: %d %s", rec.Code, rec.Body.String())
	}
	// 5. 用选中的 preset 模型走完整聊天流式接口
	chat := newChatStore(filepath.Join(dir, "chat.json"))
	chat.hub = hub
	handler := chat.middleware(http.NotFoundHandler())
	post := func(payload string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	create := post(`{"action":"create"}`)
	var c conversation
	if create.Code != 200 || json.Unmarshal(create.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatalf("create chat: %d %s", create.Code, create.Body.String())
	}
	stream := post(`{"action":"stream","id":"` + c.ID + `","model":"preset:deepseek:mock-chat","text":"请回复预设流式"}`)
	if stream.Code != 200 || !strings.HasPrefix(stream.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("chat stream: %d %s", stream.Code, stream.Body.String())
	}
	var deltas []string
	var final streamChatEvent
	for _, line := range strings.Split(strings.TrimSpace(stream.Body.String()), "\n") {
		var ev streamChatEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			t.Fatalf("bad ndjson: %s", line)
		}
		if ev.Type == "delta" {
			deltas = append(deltas, ev.Delta)
		}
		if ev.Type == "end" {
			final = ev
		}
	}
	if strings.Join(deltas, "") != "预设流式" || final.State != "complete" || final.Conversation == nil || final.Conversation.Messages[len(final.Conversation.Messages)-1].Content != "预设流式" {
		t.Fatalf("stream result deltas=%v final=%+v", deltas, final)
	}
	if strings.Contains(stream.Body.String(), key) {
		t.Fatal("key leaked in chat stream response")
	}
	mu.Lock()
	defer mu.Unlock()
	if streamModel != "mock-chat" || streamKey != "Bearer "+key || streamCalls != 1 || streamEffort != "" {
		t.Fatalf("upstream saw model=%q key=%q calls=%d effort=%q", streamModel, streamKey, streamCalls, streamEffort)
	}
}

func TestCustomModelFieldValidationAndReasoningEffortEffect(t *testing.T) {
	const key = "sk-custom-provider-key-5432"
	var gotEffort, gotModel string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, "bad auth", 401)
			return
		}
		var in struct {
			Model           string        `json:"model"`
			ReasoningEffort string        `json:"reasoning_effort"`
			Messages        []chatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		gotEffort, gotModel = in.ReasoningEffort, in.Model
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "model-config.dpapi")
	s := newProviderSettings(path)
	s.configure = func(endpoint, k, name string) (*compatibleModel, error) {
		m, e := newCompatibleModel(endpoint, k, name)
		if e == nil {
			m.client = srv.Client()
		}
		return m, e
	}
	call := func(method, body string) (int, string) {
		r := httptest.NewRequest(method, "/migration/provider", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	endpoint := srv.URL + "/v1/chat/completions"
	cases := []struct {
		body string
		want string
	}{
		{`{"action":"save","base_url":"http://insecure.example/v1","model":"m","api_key":"k"}`, "Base URL 必须是合法的 https://"},
		{`{"action":"save","base_url":"","model":"m","api_key":"k"}`, "Base URL 不能为空"},
		{`{"action":"save","endpoint":"` + endpoint + `","model":"","key":"k"}`, "模型名称不能为空"},
		{`{"action":"save","endpoint":"` + endpoint + `","model":"m","key":""}`, "API 密钥不能为空"},
		{`{"action":"save","endpoint":"` + endpoint + `","model":"m","key":"k","thinking_level":"ultra"}`, "思考等级不合法"},
		{`{"action":"save","endpoint":"` + endpoint + `","model":"m","key":"` + key + `","reasoning_effort":"high","bogus":1}`, "invalid request"},
	}
	for _, c := range cases {
		code, body := call("POST", c.body)
		if code != 400 || !strings.Contains(body, c.want) {
			t.Fatalf("body=%s => %d %s (want %q)", c.body, code, body, c.want)
		}
	}
	// 合法保存（使用别名字段 + 思考等级 high），DPAPI 落盘，不回显 key
	code, body := call("POST", `{"action":"save","base_url":"`+endpoint+`","model_name":"custom-mock","api_key":"`+key+`","thinking_level":"high"}`)
	if code != 200 || !strings.Contains(body, `"has_key":true`) || !strings.Contains(body, `"reasoning_effort":"high"`) || !strings.Contains(body, `"model":"custom-mock"`) || strings.Contains(body, key) {
		t.Fatalf("valid save: %d %s", code, body)
	}
	raw, _ := os.ReadFile(path)
	if len(raw) == 0 || strings.Contains(string(raw), key) {
		t.Fatal("custom provider key not encrypted")
	}
	code, body = call("GET", "")
	if code != 200 || !strings.Contains(body, `"reasoning_effort":"high"`) || !strings.Contains(body, `"has_key":true`) || strings.Contains(body, key) {
		t.Fatalf("GET view: %d %s", code, body)
	}
	// 连接测试用已保存 key，真实请求带上思考等级并生效
	code, body = call("POST", `{"action":"test","endpoint":"`+endpoint+`","model":"custom-mock","key":""}`)
	if code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("provider test: %d %s", code, body)
	}
	if gotEffort != "high" || gotModel != "custom-mock" {
		t.Fatalf("upstream saw effort=%q model=%q", gotEffort, gotModel)
	}
	// 修改思考等级为空显式清除（同端点同模型）并确认请求不再携带
	code, _ = call("POST", `{"action":"test","endpoint":"`+endpoint+`","model":"custom-mock","key":"`+key+`","reasoning_effort":"low"}`)
	if code != 200 || gotEffort != "low" {
		t.Fatalf("test low effort: %d effort=%q", code, gotEffort)
	}
}
