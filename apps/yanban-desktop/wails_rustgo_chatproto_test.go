package main

// 五协议聊天主路径接线测试：protocol 落盘进 provider/preset 配置，
// chat/model_hub 按协议分发到 cpChat（流式/工具/图片/思考等级不丢），
// 旧配置无 protocol 字段默认 OpenAI 兼容。全部本地 TLS mock 上游，
// 不碰真实网络与真实密钥。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type chatProtoReq struct {
	Path             string
	Authorization    string
	APIKey           string
	AnthropicVersion string
	Query            string
	Body             map[string]any
}

func chatProtoUpstream(t *testing.T) (*httptest.Server, func() []chatProtoReq) {
	t.Helper()
	var mu sync.Mutex
	var reqs []chatProtoReq
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		reqs = append(reqs, chatProtoReq{
			Path: r.URL.Path, Authorization: r.Header.Get("Authorization"),
			APIKey: r.Header.Get("x-api-key"), AnthropicVersion: r.Header.Get("anthropic-version"),
			Query: r.URL.RawQuery, Body: body,
		})
		mu.Unlock()
		stream, _ := body["stream"].(bool)
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/messages"):
			if body["model"] == "claude-429" {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
				return
			}
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3}}}\n\n" +
					"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"想\"}}\n\n" +
					"data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
					"data: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"t1\",\"name\":\"read\",\"input\":{}}}\n\n" +
					"data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\\\"x\\\"}\"}}\n\n" +
					"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\n" +
					"data: {\"type\":\"message_stop\"}\n\n"))
				return
			}
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`))
		case strings.HasSuffix(r.URL.Path, "/v1/models"):
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-x","display_name":"Claude X"}]}`))
		case strings.HasSuffix(r.URL.Path, "/v1/responses"):
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"想\"}\n\n" +
					"data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\n" +
					"data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]},{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"x\\\"}\"}],\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n"))
				return
			}
			_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":3,"output_tokens":2}}`))
		case strings.Contains(r.URL.Path, ":streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"想\",\"thought\":true},{\"text\":\"OK\"},{\"functionCall\":{\"name\":\"read\",\"args\":{\"path\":\"x\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":2,\"totalTokenCount\":5}}\n\n"))
		case strings.Contains(r.URL.Path, ":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`))
		case strings.HasSuffix(r.URL.Path, "/v1beta/models"):
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-x","displayName":"Gemini X","inputTokenLimit":1048576}]}`))
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"想\",\"content\":\"OK\"}}]}\n\n" +
					"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"t1\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\\\"path\\\":\\\"x\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\n" +
					"data: [DONE]\n\n"))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
		case strings.HasSuffix(r.URL.Path, "/models"):
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-x"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []chatProtoReq {
		mu.Lock()
		defer mu.Unlock()
		return append([]chatProtoReq(nil), reqs...)
	}
}

func chatProtoConfigure(srv *httptest.Server) func(string, string, string) (*compatibleModel, error) {
	return func(endpoint, key, name string) (*compatibleModel, error) {
		m, e := newCompatibleModel(endpoint, key, name)
		if e == nil {
			m.client = srv.Client()
		}
		return m, e
	}
}

func chatProtoLast(t *testing.T, reqs []chatProtoReq, suffix string) chatProtoReq {
	t.Helper()
	for i := len(reqs) - 1; i >= 0; i-- {
		if strings.HasSuffix(reqs[i].Path, suffix) {
			return reqs[i]
		}
	}
	t.Fatalf("no upstream request with suffix %s in %+v", suffix, reqs)
	return chatProtoReq{}
}

func chatProtoPost(t *testing.T, handler http.Handler, path, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestRustGoChatProtoProviderSaveDispatchAndChatMainPath(t *testing.T) {
	srv, reqs := chatProtoUpstream(t)
	dir := t.TempDir()
	provider := newProviderSettings(filepath.Join(dir, "model-config.dpapi"))
	provider.configure = chatProtoConfigure(srv)
	handler := provider.middleware(http.NotFoundHandler())

	// 旧桥形状：endpoint 带 /chat/completions + protocol=anthropic。
	// 落盘应存 Base URL + protocol，视图回显协议且不回显 key。
	code, body := chatProtoPost(t, handler, "/migration/provider",
		`{"action":"save","endpoint":"`+srv.URL+`/v1/chat/completions","model":"claude-x","key":"test-key","protocol":"anthropic","reasoning_effort":"high"}`)
	if code != 200 || !strings.Contains(body, `"protocol":"anthropic"`) ||
		!strings.Contains(body, `"protocol_label":"Anthropic 兼容"`) ||
		!strings.Contains(body, `"endpoint":"`+srv.URL+`/v1"`) || strings.Contains(body, "test-key") {
		t.Fatalf("save anthropic: %d %s", code, body)
	}
	cfg, e := provider.read()
	if e != nil || cfg.Protocol != "anthropic" || cfg.Endpoint != srv.URL+"/v1" || cfg.ReasoningEffort != "high" {
		t.Fatalf("stored cfg=%+v err=%v", cfg, e)
	}

	// model_hub resolve compatible -> 非流式 reply 走 Anthropic /v1/messages，
	// x-api-key 鉴权、thinking budget 按 high、usage 真落。
	hub := newModelHub(provider, nil, nil, nil)
	model, e := hub.resolveModel(context.Background(), "compatible")
	if e != nil {
		t.Fatalf("resolve compatible: %v", e)
	}
	reply, e := model.reply(context.Background(), []chatMessage{{"system", "sys"}, {"user", "hi"}})
	if e != nil || reply != "OK" {
		t.Fatalf("reply=%q err=%v", reply, e)
	}
	got := chatProtoLast(t, reqs(), "/v1/messages")
	if got.APIKey != "test-key" || got.AnthropicVersion != "2023-06-01" || got.Authorization != "" {
		t.Fatalf("anthropic auth headers: %+v", got)
	}
	if got.Body["system"] != "sys" || cpObj(got.Body["thinking"])["budget_tokens"] != float64(16384) {
		t.Fatalf("anthropic body system/thinking: %v", got.Body)
	}
	if in, out, src := modelUsageDetailed(model); in != 3 || out != 2 || src != "provider" {
		t.Fatalf("usage=%d/%d %s", in, out, src)
	}

	// 流式主路径：chatStore HTTP stream，思考等级 xhigh 不被压成 high。
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.hub = hub
	chatHandler := chat.middleware(http.NotFoundHandler())
	code, body = chatProtoPost(t, chatHandler, "/migration/chat", `{"action":"create"}`)
	if code != 200 {
		t.Fatalf("create conversation: %d %s", code, body)
	}
	var conv conversation
	if json.Unmarshal([]byte(body), &conv) != nil || conv.ID == "" {
		t.Fatalf("conversation body=%s", body)
	}
	code, body = chatProtoPost(t, chatHandler, "/migration/chat",
		`{"action":"stream","id":"`+conv.ID+`","model":"compatible","text":"hi","reasoning_effort":"xhigh"}`)
	if code != 200 || !strings.Contains(body, `"delta":"OK"`) || !strings.Contains(body, `"applied":"xhigh"`) {
		t.Fatalf("chat stream: %d %s", code, body)
	}
	got = chatProtoLast(t, reqs(), "/v1/messages")
	if got.Body["stream"] != true || cpObj(got.Body["thinking"])["budget_tokens"] != float64(32768) {
		t.Fatalf("stream anthropic body: %v", got.Body)
	}

	// 目录也带协议与协议思考档位（xhigh/max 真档位，不套 custom 五档映射）。
	cat := hub.catalog(context.Background(), false)
	if len(cat.Models) != 1 || cat.Models[0].Protocol != "anthropic" {
		t.Fatalf("catalog=%+v", cat.Models)
	}
	foundXHigh := false
	for _, effort := range cat.Models[0].Efforts {
		if effort.ID == "xhigh" {
			foundXHigh = true
		}
	}
	if !foundXHigh {
		t.Fatalf("catalog efforts=%+v", cat.Models[0].Efforts)
	}

	// provider test / fetch_models 按已保存协议分发。
	code, body = chatProtoPost(t, handler, "/migration/provider",
		`{"action":"test","endpoint":"`+srv.URL+`/v1","model":"claude-x","key":"","protocol":"anthropic"}`)
	if code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("provider test anthropic: %d %s", code, body)
	}
	code, body = chatProtoPost(t, handler, "/migration/provider",
		`{"action":"fetch_models","endpoint":"`+srv.URL+`/v1","model":"","key":"","protocol":"anthropic"}`)
	if code != 200 || !strings.Contains(body, "claude-x") || !strings.Contains(body, `"protocol":"anthropic"`) {
		t.Fatalf("fetch_models anthropic: %d %s", code, body)
	}
	if got := chatProtoLast(t, reqs(), "/v1/models"); got.APIKey != "test-key" {
		t.Fatalf("anthropic models auth: %+v", got)
	}
}

func TestRustGoChatProtoLegacyConfigDefaultsOpenAI(t *testing.T) {
	srv, reqs := chatProtoUpstream(t)
	provider := newProviderSettings(filepath.Join(t.TempDir(), "model-config.dpapi"))
	provider.configure = chatProtoConfigure(srv)
	// 旧落盘形状：无 protocol 字段。
	if e := provider.store(providerConfig{
		Endpoint: srv.URL + "/v1/chat/completions", Model: "gpt-x", Key: "test-key",
		ReasoningEffort: "low",
	}); e != nil {
		t.Fatalf("store legacy: %v", e)
	}
	cfg, e := provider.read()
	if e != nil || cfg.Protocol != "openai_chat" {
		t.Fatalf("legacy read cfg=%+v err=%v", cfg, e)
	}
	model := provider.model()
	if model == nil {
		t.Fatal("legacy model nil")
	}
	reply, e := model.reply(context.Background(), []chatMessage{{"user", "hi"}})
	if e != nil || reply != "OK" {
		t.Fatalf("legacy reply=%q err=%v", reply, e)
	}
	got := chatProtoLast(t, reqs(), "/chat/completions")
	if got.Authorization != "Bearer test-key" || got.Body["reasoning_effort"] != "low" {
		t.Fatalf("legacy upstream: %+v body=%v", got, got.Body)
	}
	// 流式旧路径不回归。
	var deltas strings.Builder
	streamed, ok := model.(streamingChatModel)
	if !ok {
		t.Fatal("legacy model not streaming")
	}
	if e := streamed.stream(context.Background(), []chatMessage{{"user", "hi"}},
		func(d string) error { deltas.WriteString(d); return nil }); e != nil || deltas.String() != "OK" {
		t.Fatalf("legacy stream=%q err=%v", deltas.String(), e)
	}
	// 未知协议落盘 fail-closed，不按 OpenAI 发。
	if e := provider.store(providerConfig{
		Endpoint: srv.URL + "/v1", Model: "x", Key: "k", Protocol: "bogus",
	}); e != nil {
		t.Fatalf("store bogus: %v", e)
	}
	if _, e := provider.read(); e == nil {
		t.Fatal("unknown stored protocol accepted")
	}
	if provider.model() != nil {
		t.Fatal("unknown stored protocol produced a model")
	}
}

func TestRustGoChatProtoPresetSaveAndHubDispatch(t *testing.T) {
	srv, reqs := chatProtoUpstream(t)
	presets := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	presets.configure = chatProtoConfigure(srv)
	handler := presets.middleware(http.NotFoundHandler())

	code, body := chatProtoPost(t, handler, "/migration/provider-presets",
		`{"action":"save","id":"minimax","endpoint":"`+srv.URL+`/v1","model":"claude-x","key":"test-key","protocol":"anthropic"}`)
	if code != 200 || !strings.Contains(body, `"protocol":"anthropic"`) || strings.Contains(body, "test-key") {
		t.Fatalf("preset save: %d %s", code, body)
	}
	presets.mu.Lock()
	saved, e := presets.readLocked()
	presets.mu.Unlock()
	if e != nil || saved["minimax"].Protocol != "anthropic" || saved["minimax"].Endpoint != srv.URL+"/v1" {
		t.Fatalf("preset stored=%+v err=%v", saved["minimax"], e)
	}
	// 只改 Key 的保存不冲掉已选协议/地址。
	code, _ = chatProtoPost(t, handler, "/migration/provider-presets",
		`{"action":"save","id":"minimax","key":"test-key-2"}`)
	if code != 200 {
		t.Fatalf("preset key-only save: %d", code)
	}
	presets.mu.Lock()
	saved, _ = presets.readLocked()
	presets.mu.Unlock()
	if saved["minimax"].Protocol != "anthropic" || saved["minimax"].Endpoint != srv.URL+"/v1" || saved["minimax"].Key != "test-key-2" {
		t.Fatalf("preset after key-only save=%+v", saved["minimax"])
	}

	hub := newModelHub(nil, presets, nil, nil)
	model, e := hub.resolveModel(context.Background(), "preset:minimax:claude-x")
	if e != nil {
		t.Fatalf("resolve preset: %v", e)
	}
	reply, e := model.reply(context.Background(), []chatMessage{{"user", "hi"}})
	if e != nil || reply != "OK" {
		t.Fatalf("preset reply=%q err=%v", reply, e)
	}
	got := chatProtoLast(t, reqs(), "/v1/messages")
	if got.APIKey != "test-key-2" {
		t.Fatalf("preset anthropic auth: %+v", got)
	}
	// 目录：live 拉取按 Anthropic 形状，条目带 protocol。
	cat := hub.catalog(context.Background(), true)
	found := false
	for _, item := range cat.Models {
		if item.ID == "preset:minimax:claude-x" && item.Protocol == "anthropic" {
			found = true
		}
	}
	if !found {
		t.Fatalf("preset catalog=%+v", cat.Models)
	}
	// 非法协议保存被拒且不落盘。
	code, body = chatProtoPost(t, handler, "/migration/provider-presets",
		`{"action":"save","id":"deepseek","key":"k","protocol":"bogus"}`)
	if code == 200 || !strings.Contains(body, "未知协议") {
		t.Fatalf("preset bogus protocol: %d %s", code, body)
	}
}

func TestRustGoChatProtoRichToolsImagesEffort(t *testing.T) {
	srv, reqs := chatProtoUpstream(t)
	input := []any{
		map[string]any{"role": "system", "content": "sys"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "读图并调用工具"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,iVBORw0KGgo="}},
		}},
		map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": "t0", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"y"}`}},
		}},
		map[string]any{"role": "tool", "tool_call_id": "t0", "content": "旧结果"},
	}
	tools := []any{map[string]any{"type": "function", "function": map[string]any{
		"name": "read", "description": "读文件",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}}}
	cases := []struct {
		protocol cpProtocol
		base     string
		model    string
		effort   string
		suffix   string
		check    func(t *testing.T, req chatProtoReq)
	}{
		{cpOpenAIResponses, srv.URL + "/v1", "gpt-x", "max", "/v1/responses", func(t *testing.T, req chatProtoReq) {
			if cpObj(req.Body["reasoning"])["effort"] != "xhigh" {
				t.Fatalf("responses effort=%v", req.Body["reasoning"])
			}
			raw, _ := json.Marshal(req.Body)
			if !strings.Contains(string(raw), "input_image") || !strings.Contains(string(raw), "function_call_output") {
				t.Fatalf("responses input lost image/tool result: %s", raw)
			}
			if len(req.Body["tools"].([]any)) != 1 {
				t.Fatalf("responses tools=%v", req.Body["tools"])
			}
		}},
		{cpAnthropic, srv.URL + "/v1", "claude-x", "xhigh", "/v1/messages", func(t *testing.T, req chatProtoReq) {
			if cpObj(req.Body["thinking"])["budget_tokens"] != float64(32768) {
				t.Fatalf("anthropic thinking=%v", req.Body["thinking"])
			}
			raw, _ := json.Marshal(req.Body)
			if !strings.Contains(string(raw), `"media_type":"image/png"`) ||
				!strings.Contains(string(raw), "tool_result") || !strings.Contains(string(raw), "input_schema") {
				t.Fatalf("anthropic body lost image/tool: %s", raw)
			}
		}},
		{cpGemini, srv.URL, "gemini-x", "xhigh", ":streamGenerateContent", func(t *testing.T, req chatProtoReq) {
			if !strings.Contains(req.Query, "key=test-key") {
				t.Fatalf("gemini query=%s", req.Query)
			}
			config := cpObj(req.Body["generationConfig"])
			if config["thinkingLevel"] != "high" {
				t.Fatalf("gemini thinkingLevel=%v (xhigh 应收敛 high)", config)
			}
			raw, _ := json.Marshal(req.Body)
			if !strings.Contains(string(raw), "inlineData") || !strings.Contains(string(raw), "functionDeclarations") ||
				!strings.Contains(string(raw), "functionResponse") {
				t.Fatalf("gemini body lost image/tool: %s", raw)
			}
		}},
		{cpSystemOne, srv.URL + "/v1", "gpt-x", "xhigh", "/chat/completions", func(t *testing.T, req chatProtoReq) {
			if req.Body["reasoning_effort"] != "xhigh" {
				t.Fatalf("system_one effort=%v (协议档位 xhigh 不应被压档)", req.Body["reasoning_effort"])
			}
			raw, _ := json.Marshal(req.Body)
			if !strings.Contains(string(raw), "image_url") || !strings.Contains(string(raw), `"tools"`) {
				t.Fatalf("system_one body lost image/tool: %s", raw)
			}
		}},
		{cpOpenAIChat, srv.URL + "/v1", "gpt-x", "high", "/chat/completions", func(t *testing.T, req chatProtoReq) {
			if req.Body["reasoning_effort"] != "high" {
				t.Fatalf("openai effort=%v", req.Body["reasoning_effort"])
			}
		}},
	}
	for _, tc := range cases {
		model := &compatibleModel{
			endpoint: tc.base, key: "test-key", name: tc.model, client: srv.Client(),
			reasoningEffort: tc.effort, effortProfile: "custom",
		}
		model.withProtocol(tc.protocol.key(), tc.base)
		var text, reasoning strings.Builder
		result, e := model.chatRich(context.Background(), input, tools, true, func(d cpDelta) error {
			text.WriteString(d.Text)
			reasoning.WriteString(d.Reasoning)
			return nil
		})
		if e != nil {
			t.Fatalf("%s chatRich: %v", tc.protocol, e)
		}
		if text.String() != "OK" || reasoning.String() != "想" {
			t.Fatalf("%s deltas text=%q reasoning=%q", tc.protocol, text.String(), reasoning.String())
		}
		choices, _ := result["choices"].([]any)
		message := cpObj(cpObj(choices[0])["message"])
		calls, _ := message["tool_calls"].([]any)
		if len(calls) != 1 || cpObj(cpObj(calls[0])["function"])["name"] != "read" {
			t.Fatalf("%s tool_calls=%v", tc.protocol, message["tool_calls"])
		}
		if in, out, src := model.usageDetailed(); in != 3 || out != 2 || src != "provider" {
			t.Fatalf("%s usage=%d/%d %s", tc.protocol, in, out, src)
		}
		tc.check(t, chatProtoLast(t, reqs(), tc.suffix))
	}

	// OpenAI 形状协议的厂商思考字段经 ExtraBody 不丢（DeepSeek thinking.type）。
	model := &compatibleModel{
		endpoint: srv.URL + "/v1", key: "test-key", name: "deepseek-x", client: srv.Client(),
		effortProfile:       "preset:deepseek",
		requestEffortFields: map[string]any{"reasoning_effort": "max", "thinking": map[string]any{"type": "enabled"}},
		reasoningEffort:     "max",
	}
	model.withProtocol(cpSystemOne.key(), srv.URL+"/v1")
	if _, e := model.chatRich(context.Background(),
		[]any{map[string]any{"role": "user", "content": "hi"}}, nil, false, nil); e != nil {
		t.Fatalf("system_one extra body: %v", e)
	}
	got := chatProtoLast(t, reqs(), "/chat/completions")
	if got.Body["reasoning_effort"] != "max" || cpObj(got.Body["thinking"])["type"] != "enabled" {
		t.Fatalf("extra body lost: %v", got.Body)
	}
}

func TestRustGoChatProtoEffortMappingAndStreamErrors(t *testing.T) {
	srv, _ := chatProtoUpstream(t)
	anthropic := &compatibleModel{endpoint: srv.URL + "/v1", key: "test-key", name: "claude-x", client: srv.Client()}
	anthropic.withProtocol("anthropic", srv.URL+"/v1")
	applied, info, e := applyEffortToModel("compatible", anthropic, "xhigh")
	if e != nil || info.Applied != "xhigh" || info.Ignored {
		t.Fatalf("anthropic effort info=%+v err=%v", info, e)
	}
	if clone, ok := applied.(*compatibleModel); !ok || clone.protocol != cpAnthropic ||
		clone.cpEffort(cpAnthropic) != "xhigh" {
		t.Fatalf("anthropic clone=%+v", applied)
	}
	gemini := &compatibleModel{endpoint: srv.URL, key: "test-key", name: "gemini-x", client: srv.Client()}
	gemini.withProtocol("gemini", srv.URL)
	_, info, e = applyEffortToModel("compatible", gemini, "max")
	if e != nil || info.Applied != "high" || info.MappedFrom != "max" {
		t.Fatalf("gemini effort info=%+v err=%v", info, e)
	}
	// none：Anthropic/Gemini 不传思考参数，Responses 原样 none。
	if anthropic.cpEffort(cpAnthropic) != "" {
		anthropic.reasoningEffort = "none"
		if anthropic.cpEffort(cpAnthropic) != "" {
			t.Fatal("anthropic none should omit thinking")
		}
	}
	// 上游 429 流式错误保留 rate_limited 分类。
	limited := &compatibleModel{endpoint: srv.URL + "/v1", key: "test-key", name: "claude-429", client: srv.Client()}
	limited.withProtocol("anthropic", srv.URL+"/v1")
	e = limited.stream(context.Background(), []chatMessage{{"user", "hi"}}, func(string) error { return nil })
	var mse *modelStreamError
	if !errors.As(e, &mse) || mse.Code != "rate_limited" || mse.Status != 429 {
		t.Fatalf("stream 429 err=%v", e)
	}
	// Base URL 推导：旧桥/完整地址都剥到 Base。
	for endpoint, want := range map[string]string{
		"https://api.anthropic.com/v1/chat/completions":                                    "https://api.anthropic.com/v1",
		"https://api.anthropic.com/v1/messages":                                            "https://api.anthropic.com/v1",
		"https://generativelanguage.googleapis.com/v1beta":                                 "https://generativelanguage.googleapis.com/v1beta",
		"https://generativelanguage.googleapis.com/v1beta/models/gemini-x:generateContent": "https://generativelanguage.googleapis.com/v1beta",
		"https://api.openai.com/v1/responses":                                              "https://api.openai.com/v1",
		"https://gw.example.com/custom":                                                    "https://gw.example.com/custom",
	} {
		if got := cpBaseURLFromEndpoint(endpoint); got != want {
			t.Fatalf("cpBaseURLFromEndpoint(%q)=%q want %q", endpoint, got, want)
		}
	}
}
