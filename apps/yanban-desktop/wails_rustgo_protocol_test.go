package main

// custom_protocol.rs + catalog.rs 的 Go 等价测试：
// Rust 内置单测逐项对应 + 本地 mock 上游真 HTTP（目录/聊天/流式/探测/
// 检测/余额/断点续传/重试/注入），不碰真实网络与真实密钥。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRustGoProtocolKeysAndThinkingLevels(t *testing.T) {
	for _, protocol := range cpAllProtocols() {
		parsed, e := cpParseProtocol(protocol.key())
		if e != nil || parsed != protocol {
			t.Fatalf("roundtrip %s: %v %v", protocol.key(), parsed, e)
		}
		if protocol.label() == "" {
			t.Fatalf("label empty for %s", protocol.key())
		}
	}
	if _, e := cpParseProtocol("unknown"); e == nil {
		t.Fatal("unknown protocol accepted")
	}
	levels, def := cpThinkingLevelsFor("deepseek-v4.1-flash-1214", nil)
	if strings.Join(levels, ",") != "none,low,high,max" || def != "high" {
		t.Fatalf("deepseek levels=%v def=%s", levels, def)
	}
	row := map[string]any{"id": "deepseek-v4.1-flash-1214",
		"reasoning_levels": []any{"low", "max"}, "default_effort": "max"}
	levels, def = cpThinkingLevelsFor("deepseek-v4.1-flash-1214", row)
	if strings.Join(levels, ",") != "low,max" || def != "max" {
		t.Fatalf("source levels=%v def=%s", levels, def)
	}
	if levels, _ := cpThinkingLevelsFor("unknown-model-xyz", nil); len(levels) != 0 {
		t.Fatalf("unknown family invented levels %v", levels)
	}
	body := cpOpenAIChatBody("deepseek-v4.1-flash-1214", nil, "max", nil, false, 0)
	if body["reasoning_effort"] != "max" {
		t.Fatalf("reasoning_effort=%v", body["reasoning_effort"])
	}
}

func TestRustGoTokenSizesAndMultipliers(t *testing.T) {
	if v, ok := cpParseTokenSize("128K"); !ok || v != 131072 {
		t.Fatalf("128K=%d %v", v, ok)
	}
	if v, ok := cpParseTokenSize("1M"); !ok || v != 1048576 {
		t.Fatalf("1M=%d %v", v, ok)
	}
	if v, ok := cpParseTokenSize("8192"); !ok || v != 8192 {
		t.Fatalf("8192=%d %v", v, ok)
	}
	if v, ok := cpPerModelContext("a=128K\nb=200K", "b"); !ok || v != 204800 {
		t.Fatalf("per-model=%d %v", v, ok)
	}
	spec := "00:00-08:00=0.8\n08:00-24:00=1.2"
	if v, ok := cpTimePeriodMultiplier(spec, 60); !ok || v != 0.8 {
		t.Fatalf("period 60=%v %v", v, ok)
	}
	if v, ok := cpTimePeriodMultiplier(spec, 600); !ok || v != 1.2 {
		t.Fatalf("period 600=%v %v", v, ok)
	}
	if _, ok := cpTimePeriodMultiplier("", 0); ok {
		t.Fatal("empty spec matched")
	}
	if got := cpApplyMultipliers(10, 1.5, 8, false, "auto", "", 0); math.Abs(got-12) > 1e-9 {
		t.Fatalf("multipliers=%v", got)
	}
	if got := cpApplyMultipliers(10, 1.5, 8, true, "auto", "", 0); got != 0 {
		t.Fatalf("free=%v", got)
	}
	if got := cpApplyMultipliers(10, 1.5, 8, false, "package", "", 0); got != 0 {
		t.Fatalf("package=%v", got)
	}
	if got := cpApplyMultipliers(10, 1, 10, false, "paygo", "00:00-24:00=0.5", 1); math.Abs(got-5) > 1e-9 {
		t.Fatalf("period cost=%v", got)
	}
	// 跨午夜窗口
	if v, ok := cpTimePeriodMultiplier("22:00-06:00=0.5", 60); !ok || v != 0.5 {
		t.Fatalf("overnight=%v %v", v, ok)
	}
}

func TestRustGoCatalogueParsers(t *testing.T) {
	var openai any
	_ = json.Unmarshal([]byte(`{"data":[{"id":"a/b","display_name":"B","context_window":1000000,"max_output_tokens":128000,"owned_by":"a"}]}`), &openai)
	models := cpParseOpenAIModels(openai)
	if len(models) != 1 || models[0].ID != "a/b" || *models[0].ContextWindow != 1000000 || *models[0].MaxOutput != 128000 {
		t.Fatalf("openai models=%+v", models)
	}
	var anthropic any
	_ = json.Unmarshal([]byte(`{"data":[{"id":"claude-x","display_name":"Claude X"}]}`), &anthropic)
	if got := cpParseAnthropicModels(anthropic); len(got) != 1 || got[0].Name != "Claude X" {
		t.Fatalf("anthropic models=%+v", got)
	}
	var gemini any
	_ = json.Unmarshal([]byte(`{"models":[{"name":"models/gemini-x","displayName":"Gemini X","inputTokenLimit":1048576,"outputTokenLimit":65536}]}`), &gemini)
	got := cpParseGeminiModels(gemini)
	if len(got) != 1 || got[0].ID != "gemini-x" || *got[0].ContextWindow != 1048576 {
		t.Fatalf("gemini models=%+v", got)
	}
}

func TestRustGoBodiesCarryImagesToolsRoles(t *testing.T) {
	messages := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "读图"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,iVBORw0KGgo="}},
		}},
		map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": "t1", "type": "function",
				"function": map[string]any{"name": "read", "arguments": `{"path":"x"}`}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "t1", "content": "ok"},
	}
	anthropic := cpAnthropicBody("m", messages, "high", nil, true, 128)
	if anthropic["system"] != "sys" {
		t.Fatalf("anthropic system=%v", anthropic["system"])
	}
	amsgs := anthropic["messages"].([]any)
	img := cpObj(amsgs[0].(map[string]any)["content"].([]any)[1])
	if img["type"] != "image" || cpObj(img["source"])["media_type"] != "image/png" ||
		cpObj(img["source"])["data"] != "iVBORw0KGgo=" {
		t.Fatalf("anthropic image=%v", img)
	}
	if cpObj(amsgs[1].(map[string]any)["content"].([]any)[0])["type"] != "tool_use" {
		t.Fatalf("anthropic tool_use=%v", amsgs[1])
	}
	if cpObj(amsgs[2].(map[string]any)["content"].([]any)[0])["type"] != "tool_result" {
		t.Fatalf("anthropic tool_result=%v", amsgs[2])
	}
	// thinking budget 16384 时 max_tokens 必须抬过 budget
	if anthropic["max_tokens"].(uint64) != 16384+4096 {
		t.Fatalf("anthropic max_tokens=%v", anthropic["max_tokens"])
	}
	gemini := cpGeminiBody(messages, "medium", nil, 128)
	contents := gemini["contents"].([]any)
	parts := contents[0].(map[string]any)["parts"].([]any)
	inline := cpObj(cpObj(parts[1])["inlineData"])
	if inline["mimeType"] != "image/png" || inline["data"] != "iVBORw0KGgo=" {
		t.Fatalf("gemini inlineData=%v", inline)
	}
	if contents[1].(map[string]any)["role"] != "model" {
		t.Fatalf("gemini role=%v", contents[1])
	}
	fr := cpObj(cpObj(contents[2].(map[string]any)["parts"].([]any)[0])["functionResponse"])
	if fr["name"] != "read" {
		t.Fatalf("gemini functionResponse=%v", fr)
	}
	if cpObj(gemini["generationConfig"])["thinkingLevel"] != "medium" {
		t.Fatalf("gemini thinkingLevel=%v", gemini["generationConfig"])
	}
}

func TestRustGoResponsesNormalize(t *testing.T) {
	var body map[string]any
	_ = json.Unmarshal([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]},{"type":"function_call","call_id":"c1","name":"f","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}`), &body)
	normalized := cpConvertResponsesBody(body)
	choice := cpObj(normalized["choices"].([]any)[0])
	message := cpObj(choice["message"])
	if message["content"] != "hello" || choice["finish_reason"] != "tool_calls" {
		t.Fatalf("normalized=%v", normalized)
	}
	if cpObj(message["tool_calls"].([]any)[0])["id"] != "c1" {
		t.Fatalf("tool_calls=%v", message["tool_calls"])
	}
}

// mock 上游：五协议目录 + 聊天（流式/非流式）+ 余额。
func rustGoMockUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key test-key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5-x","display_name":"GPT X","context_window":128000}]}`))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-x","display_name":"Claude X"}]}`))
	})
	mux.HandleFunc("/v1beta/models", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "test-key" {
			w.WriteHeader(403)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-x","displayName":"Gemini X","inputTokenLimit":1048576}]}`))
	})
	mux.HandleFunc("/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"O\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"K\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\n" +
				"data: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	})
	mux.HandleFunc("/responses", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"想\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":1}}\n\n" +
				"data: {\"type\":\"message_stop\"}\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	})
	geminiChat := func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"想\",\"thought\":true},{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1,\"totalTokenCount\":2}}\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`))
	}
	mux.HandleFunc("/v1beta/models/gemini-x:generateContent", geminiChat)
	mux.HandleFunc("/v1beta/models/gemini-x:streamGenerateContent", geminiChat)
	mux.HandleFunc("/balance", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"balance":"12.5","currency":"CNY"}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestRustGoFetchModelsPerProtocol(t *testing.T) {
	server := rustGoMockUpstream(t)
	client := &cpClient{}
	ctx := context.Background()
	for protocol, want := range map[cpProtocol]string{
		cpOpenAIChat: "gpt-5-x", cpOpenAIResponses: "gpt-5-x", cpSystemOne: "gpt-5-x",
		cpAnthropic: "claude-x", cpGemini: "gemini-x",
	} {
		models, e := client.cpFetchModels(ctx, server.URL, protocol, "test-key")
		if e != nil || len(models) != 1 || models[0].ID != want {
			t.Fatalf("%s models=%+v err=%v", protocol, models, e)
		}
		if len(models[0].ThinkingLevels) == 0 {
			t.Fatalf("%s thinking levels empty", protocol)
		}
	}
	// 401 不回显密钥/正文
	if _, e := client.cpFetchModels(ctx, server.URL, cpOpenAIChat, "wrong"); e == nil ||
		strings.Contains(e.Error(), "test-key") || !strings.Contains(e.Error(), "401") {
		t.Fatalf("401 error=%v", e)
	}
	// 非回环 http 拒绝（严于 Rust，与现有 Go 口径一致）
	if _, e := client.cpFetchModels(ctx, "http://example.com/v1", cpOpenAIChat, "k"); e == nil {
		t.Fatal("plain http accepted")
	}
}

func TestRustGoChatPerProtocol(t *testing.T) {
	server := rustGoMockUpstream(t)
	client := &cpClient{}
	ctx := context.Background()
	input := []any{map[string]any{"role": "user", "content": "Reply with OK"}}
	cases := []struct {
		protocol cpProtocol
		model    string
	}{
		{cpOpenAIChat, "gpt-5-x"}, {cpSystemOne, "gpt-5-x"}, {cpOpenAIResponses, "gpt-5-x"},
		{cpAnthropic, "claude-x"}, {cpGemini, "gemini-x"},
	}
	for _, streaming := range []bool{false, true} {
		for _, tc := range cases {
			var deltas strings.Builder
			value, e := client.cpChat(ctx, server.URL, tc.protocol, "test-key", tc.model, "",
				input, nil, cpChatOptions{Streaming: streaming, MaxOutputTokens: 16},
				func(d cpDelta) error { deltas.WriteString(d.Text); return nil })
			if e != nil {
				t.Fatalf("%s stream=%v err=%v", tc.protocol, streaming, e)
			}
			choice := cpObj(value["choices"].([]any)[0])
			if cpObj(choice["message"])["content"] != "OK" {
				t.Fatalf("%s stream=%v value=%v", tc.protocol, streaming, value)
			}
			if deltas.String() != "OK" {
				t.Fatalf("%s stream=%v deltas=%q", tc.protocol, streaming, deltas.String())
			}
		}
	}
	// 逐模型探测
	text, e := client.cpProbeModel(ctx, server.URL, cpAnthropic, "test-key", "claude-x")
	if e != nil || text != "OK" {
		t.Fatalf("probe=%q err=%v", text, e)
	}
}

func TestRustGoDetectAndBalance(t *testing.T) {
	// 只认 Anthropic 的上游：/models 与 /v1beta/models 404，/v1/* 正常。
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-x","display_name":"Claude X"}]}`))
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	report := (&cpClient{}).cpDetect(context.Background(), server.URL, "test-key", "claude-x")
	if report.Detected == nil || *report.Detected != "anthropic" || report.DetectedLabel != "Anthropic 兼容" {
		t.Fatalf("detect=%+v", report)
	}
	if len(report.Attempts) != 5 || len(report.Models) != 1 {
		t.Fatalf("attempts=%d models=%d", len(report.Attempts), len(report.Models))
	}

	upstream := rustGoMockUpstream(t)
	balance, e := (&cpClient{}).cpBalance(context.Background(), upstream.URL+"/balance", "GET", "test-key")
	if e != nil || !balance.OK || balance.Balance == nil || *balance.Balance != 12.5 || balance.Currency != "CNY" {
		t.Fatalf("balance=%+v err=%v", balance, e)
	}
	if _, e := (&cpClient{}).cpBalance(context.Background(), upstream.URL+"/balance?key=x", "GET", "k"); e == nil {
		t.Fatal("balance query accepted")
	}
}

func TestRustGoProtocolHandler(t *testing.T) {
	server := rustGoMockUpstream(t)
	svc := &cpService{}
	handler := svc.middleware(http.NotFoundHandler())
	post := func(body string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/migration/custom-provider-protocol", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := post(fmt.Sprintf(`{"action":"custom_provider_fetch_models","protocol":"gemini","base_url":%q,"api_key":"test-key"}`, server.URL))
	if code != 200 || out["count"].(float64) != 1 {
		t.Fatalf("fetch code=%d out=%v", code, out)
	}
	code, out = post(fmt.Sprintf(`{"action":"custom_provider_balance_preview","url":%q,"method":"GET","api_key":"test-key"}`, server.URL+"/balance"))
	if code != 200 || out["ok"] != true {
		t.Fatalf("balance code=%d out=%v", code, out)
	}
	// test_models 回数组形状，单独解
	req := httptest.NewRequest(http.MethodPost, "/migration/custom-provider-protocol",
		strings.NewReader(fmt.Sprintf(`{"action":"custom_provider_test_models","protocol":"anthropic","base_url":%q,"api_key":"test-key","models":["claude-x"]}`, server.URL)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var results []cpProbe
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &results) != nil ||
		len(results) != 1 || !results[0].OK || results[0].Model != "claude-x" {
		t.Fatalf("test_models code=%d body=%s", rec.Code, rec.Body)
	}
	if code, _ := post(`{"action":"nope"}`); code == 200 {
		t.Fatal("unknown action accepted")
	}
}

// ---- catalog ----

func TestRustGoCatalogLicenseAndValidation(t *testing.T) {
	for license, want := range map[string]bool{
		"MIT": true, "MIT OR Apache-2.0": true, "apache-2.0": true,
		"": false, "GPL-3.0": false, "Proprietary": false,
	} {
		if got := catLicenseAllowed(license); got != want {
			t.Fatalf("license %q=%v want %v", license, got, want)
		}
	}
	entry := catEntry{
		ID: "custom-demo", Kind: "expert", Name: "示例", Description: "描述",
		Category: "engineering", Version: "1.0.0", License: "MIT",
		DownloadURL: "https://example.com/a.md", SHA256: strings.Repeat("a", 64),
		Size: 10, Entry: "a.md", Visibility: "public",
	}
	if e := entry.validate(); e != nil {
		t.Fatalf("valid entry rejected: %v", e)
	}
	bad := entry
	bad.SHA256 = "xyz"
	if bad.validate() == nil {
		t.Fatal("bad sha accepted")
	}
	bad = entry
	bad.DownloadURL = "ftp://example.com/a"
	if bad.validate() == nil {
		t.Fatal("ftp url accepted")
	}
	bad = entry
	bad.Entry = "../escape"
	if bad.validate() == nil {
		t.Fatal("escape entry accepted")
	}
	bad = entry
	bad.Visibility = "secret"
	if bad.validate() == nil {
		t.Fatal("bad visibility accepted")
	}
	bad = entry
	bad.Version = "1.0"
	if bad.validate() == nil {
		t.Fatal("bad semver accepted")
	}
	if e := catValidateURL("http://127.0.0.1:8080/catalog.json"); e != nil {
		t.Fatalf("loopback http rejected: %v", e)
	}
	if e := catValidateURL("https://github.com/x/y"); e != nil {
		t.Fatalf("https rejected: %v", e)
	}
	if e := catValidateURL("http://example.com/a"); e == nil {
		t.Fatal("public http accepted")
	}
	if e := catValidateURL("https://user:pass@example.com/a"); e == nil {
		t.Fatal("credential url accepted")
	}
	manifest := &catManifest{SchemaVersion: 1, Entries: []catEntry{
		{ID: "a", Kind: "expert", License: "MIT", Visibility: "public"},
		{ID: "b", Kind: "expert", License: "GPL-3.0", Visibility: "public"},
		{ID: "c", Kind: "expert", License: "", Visibility: "public"},
		{ID: "d", Kind: "expert", License: "MIT", Visibility: "personal"},
	}}
	if public := manifest.publicEntries(); len(public) != 1 || public[0].ID != "a" {
		t.Fatalf("public=%v", public)
	}
	if _, e := catParseManifest([]byte(`{"schema_version":2,"entries":[]}`)); e == nil {
		t.Fatal("schema v2 accepted")
	}
}

func rustGoCatalogEntry(id, kind, rawURL string, payload []byte, entryPath string) catEntry {
	return catEntry{
		ID: id, Kind: kind, Name: id, Description: "desc", Version: "1.0.0",
		License: "MIT", DownloadURL: rawURL, SHA256: sha256Hex(payload),
		Size: uint64(len(payload)), Entry: entryPath, Visibility: "public",
	}
}

func TestRustGoCatalogDownloadResumeRetryCache(t *testing.T) {
	payload := []byte(strings.Repeat("研伴目录载荷", 200))
	var hits atomic.Int32
	var sawRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			sawRange.Store(rangeHeader)
			start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start:])
			return
		}
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	store, e := openCatStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	store.retryDelay = func(int) time.Duration { return 0 }
	entry := rustGoCatalogEntry("demo", "expert", server.URL+"/a.md", payload, "a.md")
	// 预置断点文件前半段，下载应 Range 续传后半段
	if e := os.WriteFile(store.partPath(&entry), payload[:100], 0600); e != nil {
		t.Fatal(e)
	}
	if store.state(&entry) != "partial" {
		t.Fatalf("state=%s", store.state(&entry))
	}
	path, e := store.download(context.Background(), &entry)
	if e != nil {
		t.Fatal(e)
	}
	if sawRange.Load() != "bytes=100-" {
		t.Fatalf("range=%v", sawRange.Load())
	}
	if data, _ := os.ReadFile(path); string(data) != string(payload) {
		t.Fatal("payload mismatch after resume")
	}
	// 缓存命中不重复请求
	before := hits.Load()
	if _, e := store.download(context.Background(), &entry); e != nil || hits.Load() != before {
		t.Fatalf("cache hit hits=%d err=%v", hits.Load(), e)
	}
	if data, e := store.readCached(&entry); e != nil || string(data) != string(payload) {
		t.Fatalf("readCached err=%v", e)
	}
	// 移除缓存
	if e := store.remove(&entry); e != nil || store.state(&entry) != "absent" {
		t.Fatalf("remove state=%s err=%v", store.state(&entry), e)
	}

	// 重试：前两次 500，第三次成功
	var attempts atomic.Int32
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer flaky.Close()
	entry2 := rustGoCatalogEntry("demo2", "expert", flaky.URL+"/a.md", payload, "a.md")
	if _, e := store.download(context.Background(), &entry2); e != nil {
		t.Fatalf("retry download: %v", e)
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts=%d", attempts.Load())
	}

	// SHA 不符：报错且删断点文件
	entry3 := rustGoCatalogEntry("demo3", "expert", server.URL+"/a.md", payload, "a.md")
	entry3.SHA256 = strings.Repeat("b", 64)
	if _, e := store.download(context.Background(), &entry3); e == nil ||
		!strings.Contains(e.Error(), "SHA256") {
		t.Fatalf("sha mismatch err=%v", e)
	}
	if _, e := os.Stat(store.partPath(&entry3)); !os.IsNotExist(e) {
		t.Fatal("part file kept after sha mismatch")
	}
}

func TestRustGoCatalogManifestFetchAndUse(t *testing.T) {
	dir := t.TempDir()
	expertMD := []byte("---\nname: 目录专家\ndescription: 来自云端目录\n---\n你是目录专家，按人设完成任务。\n")
	skillMD := []byte("---\nname: catalog-skill\ndescription: 目录技能\n---\n按技能说明执行。\n")
	payloads := map[string][]byte{"/expert.md": expertMD, "/SKILL.md": skillMD}
	var manifestJSON []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/catalog-v1.json" {
			_, _ = w.Write(manifestJSON)
			return
		}
		if payload, ok := payloads[r.URL.Path]; ok {
			_, _ = w.Write(payload)
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	connectorCfg, _ := json.Marshal(map[string]any{
		"id": "custom-catalog-demo", "name": "目录连接器", "transport": "http",
		"url": "https://example.com/api", "description": "目录注入的连接器",
	})
	entries := []catEntry{
		rustGoCatalogEntry("cat-expert", "expert", server.URL+"/expert.md", expertMD, "expert.md"),
		rustGoCatalogEntry("cat-skill", "skill", server.URL+"/SKILL.md", skillMD, "SKILL.md"),
		rustGoCatalogEntry("cat-connector", "connector", server.URL+"/expert.md", expertMD, "connector.json"),
		rustGoCatalogEntry("cat-personal", "expert", server.URL+"/expert.md", expertMD, "expert.md"),
		rustGoCatalogEntry("cat-gpl", "expert", server.URL+"/expert.md", expertMD, "expert.md"),
	}
	entries[2].Connector = connectorCfg
	entries[3].Visibility = "personal"
	entries[4].License = "GPL-3.0"
	manifestJSON, _ = json.Marshal(catManifest{SchemaVersion: 1, Entries: entries})

	store, e := openCatStore(filepath.Join(dir, "catalog"))
	if e != nil {
		t.Fatal(e)
	}
	store.retryDelay = func(int) time.Duration { return 0 }
	svc := &catService{
		store:      store,
		experts:    &expertStore{path: filepath.Join(dir, "experts-state.json")},
		skills:     &skillInstallStore{root: filepath.Join(dir, "installed-skills")},
		connectors: &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
	}
	handler := svc.middleware(http.NotFoundHandler())
	post := func(body string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/migration/catalog", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	// 未获取目录时 view 为 none
	if code, out := post(`{"action":"catalog_view"}`); code != 200 || out["source"] != "none" {
		t.Fatalf("view code=%d out=%v", code, out)
	}
	code, out := post(fmt.Sprintf(`{"action":"catalog_fetch","url":%q}`, server.URL+"/catalog-v1.json"))
	if code != 200 || out["source"] != "remote" {
		t.Fatalf("fetch code=%d out=%v", code, out)
	}
	// GPL 条目被过滤，personal 门控展示：5 条 -> 4 条
	if out["item_count"].(float64) != 4 {
		t.Fatalf("item_count=%v out=%v", out["item_count"], out)
	}
	// 离线兜底：新 store 打开同一目录应读到缓存清单
	reopened, e := openCatStore(filepath.Join(dir, "catalog"))
	if e != nil || reopened.cachedManifest() == nil {
		t.Fatalf("offline manifest err=%v", e)
	}
	// 个人包下载被门控
	if code, out := post(`{"action":"catalog_download","entry_id":"cat-personal"}`); code == 200 ||
		!strings.Contains(fmt.Sprint(out["error"]), "个人包需登录") {
		t.Fatalf("personal gate code=%d out=%v", code, out)
	}
	// 注入专家/技能/连接器
	for _, id := range []string{"cat-expert", "cat-skill", "cat-connector"} {
		code, out := post(fmt.Sprintf(`{"action":"catalog_use","entry_id":%q}`, id))
		if code != 200 || out["message"] == nil || out["message"] == "" {
			t.Fatalf("use %s code=%d out=%v", id, code, out)
		}
	}
	// 专家真落盘
	svc.experts.mu.Lock()
	st, e := svc.experts.read()
	svc.experts.mu.Unlock()
	if e != nil || len(st.CustomExperts) != 1 {
		t.Fatalf("custom experts=%v err=%v", st.CustomExperts, e)
	}
	// 连接器真落盘且重复注入不重复创建
	rows, e := svc.connectors.readCustomRecords()
	if e != nil || len(rows) != 1 || rows[0].Name != "目录连接器" {
		t.Fatalf("connectors=%+v err=%v", rows, e)
	}
	if code, _ := post(`{"action":"catalog_use","entry_id":"cat-connector"}`); code != 200 {
		t.Fatalf("connector re-use code=%d", code)
	}
	if rows, _ := svc.connectors.readCustomRecords(); len(rows) != 1 {
		t.Fatalf("connector duplicated: %+v", rows)
	}
	// 下载后移除缓存
	if code, out := post(`{"action":"catalog_download","entry_id":"cat-expert"}`); code != 200 {
		t.Fatalf("download code=%d out=%v", code, out)
	}
	if code, out := post(`{"action":"catalog_remove","entry_id":"cat-expert"}`); code != 200 {
		t.Fatalf("remove code=%d out=%v", code, out)
	}
	// 目录不可达且无缓存时如实报错（新 store）
	emptyStore, _ := openCatStore(filepath.Join(dir, "empty"))
	emptyStore.retryDelay = func(int) time.Duration { return 0 }
	emptySvc := &catService{store: emptyStore}
	if _, e := emptyStore.fetchManifest(context.Background(), server.URL+"/missing.json"); e == nil {
		t.Fatal("missing manifest accepted")
	}
	_ = emptySvc
}
