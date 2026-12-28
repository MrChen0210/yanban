package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 夜里修复回归：DeepSeek 等厂商「获取模型」报错全查。
// 覆盖粘贴 Bearer 前缀、Base URL 形状、重定向、200 错误信封、
// Anthropic 请求头、旧入口结构化错误与前端桥契约。

func TestProviderFetchBearerPrefixedKeyAndBaseURLShapes(t *testing.T) {
	var auth, path string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-chat"}]}`)
	}))
	defer srv.Close()
	for _, endpoint := range []string{srv.URL + "/v1", srv.URL + "/v1/", srv.URL + "/v1/models", srv.URL + "/v1/chat/completions", srv.URL} {
		ids, fe := fetchModelListDetailed(context.Background(), srv.Client(), endpoint, "  Bearer \"sk-pasted-key\"  ", "deepseek")
		if fe != nil || len(ids) != 1 || ids[0] != "deepseek-chat" {
			t.Fatalf("endpoint %s: ids=%v fe=%+v", endpoint, ids, fe)
		}
		if auth != "Bearer sk-pasted-key" {
			t.Fatalf("endpoint %s: auth=%q, want single Bearer prefix", endpoint, auth)
		}
		if !strings.HasSuffix(path, "/models") {
			t.Fatalf("endpoint %s: upstream path=%s", endpoint, path)
		}
	}
	// Key 中间带空格：明确格式错误，不发上游请求、不回显原值。
	_, fe := fetchModelListDetailed(context.Background(), srv.Client(), srv.URL+"/v1", "sk-abc def", "deepseek")
	if fe == nil || fe.Code != "invalid_api_key_format" || fe.NextAction == "" || strings.Contains(fe.Message+fe.UpstreamMessage, "sk-abc") {
		t.Fatalf("space key fe=%+v", fe)
	}
	// 非 https 公网地址与带账号/查询参数的地址拒绝。
	for _, endpoint := range []string{"http://api.deepseek.com/v1", "https://user:pass@api.deepseek.com/v1", "https://api.deepseek.com/v1?key=x", "ftp://api.deepseek.com/v1"} {
		if _, fe := fetchModelListDetailed(context.Background(), srv.Client(), endpoint, "sk-x", "deepseek"); fe == nil || fe.Code != "invalid_base_url" {
			t.Fatalf("endpoint %s fe=%+v", endpoint, fe)
		}
	}
}

func TestProviderFetchRedirectAnthropicHeadersAndEnvelopeErrors(t *testing.T) {
	// 同主机 301 到最终目录地址要跟随，并保留鉴权头。
	var finalAuth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			http.Redirect(w, r, "/final/models", http.StatusMovedPermanently)
		case "/final/models":
			finalAuth = r.Header.Get("Authorization")
			_, _ = io.WriteString(w, `[{"model_id":"redirected-model"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ids, fe := fetchModelListDetailed(context.Background(), srv.Client(), srv.URL+"/v1", "sk-r", "custom")
	if fe != nil || len(ids) != 1 || ids[0] != "redirected-model" || finalAuth != "Bearer sk-r" {
		t.Fatalf("redirect ids=%v fe=%+v auth=%q", ids, fe, finalAuth)
	}

	// Anthropic 原生目录用 x-api-key + anthropic-version，不发 Bearer。
	var apiKey, version, bearer string
	anth := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey, version, bearer = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"), r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"data":[{"id":"claude-sonnet"}]}`)
	}))
	defer anth.Close()
	if _, fe := fetchModelListDetailed(context.Background(), anth.Client(), anth.URL+"/v1", "sk-ant", "anthropic"); fe != nil {
		t.Fatalf("anthropic fe=%+v", fe)
	}
	if apiKey != "sk-ant" || version == "" || bearer != "" {
		t.Fatalf("anthropic headers key=%q version=%q bearer=%q", apiKey, version, bearer)
	}

	// HTTP 200 错误信封：MiniMax base_resp 鉴权/限流与通用 error。
	for _, tc := range []struct{ body, code string }{
		{`{"base_resp":{"status_code":1004,"status_msg":"login fail"}}`, "invalid_api_key"},
		{`{"base_resp":{"status_code":1002,"status_msg":"rate limit"}}`, "rate_limited"},
		{`{"error":{"message":"insufficient balance"}}`, "upstream_error"},
	} {
		up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, tc.body)
		}))
		_, fe := fetchModelListDetailed(context.Background(), up.Client(), up.URL+"/v1", "sk-x", "minimax")
		up.Close()
		if fe == nil || fe.Code != tc.code || fe.UpstreamMessage == "" || fe.NextAction == "" {
			t.Fatalf("envelope %s fe=%+v", tc.body, fe)
		}
	}
}

func TestProviderFetchLegacyEndpointsStructuredAndNormalized(t *testing.T) {
	// 自定义 provider：填 Base URL（…/v1）拉模型，成功仍是旧数组形状；
	// 缺 Key 返回结构化错误（不再纯文本被前端吞掉）。
	var gotEndpoint string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-chat"}]}`)
	}))
	defer up.Close()
	ps := newProviderSettings(filepath.Join(t.TempDir(), "model-config.dpapi"))
	ps.configure = func(endpoint, key, model string) (*compatibleModel, error) {
		gotEndpoint = endpoint
		return &compatibleModel{endpoint: endpoint, key: key, name: model, client: up.Client()}, nil
	}
	h := ps.middleware(http.NotFoundHandler())
	code, _, raw := batch16ProviderPost(t, h, "/migration/provider",
		`{"action":"models","endpoint":"`+up.URL+`/v1","key":"Bearer sk-legacy"}`)
	if code != 200 || !strings.Contains(raw, "deepseek-chat") || gotEndpoint != up.URL+"/v1/chat/completions" {
		t.Fatalf("legacy models base-url: code=%d raw=%s endpoint=%s", code, raw, gotEndpoint)
	}
	code, body, raw := batch16ProviderPost(t, h, "/migration/provider",
		`{"action":"models","endpoint":"https://api.deepseek.com/v1","key":""}`)
	if code != 400 || body["ok"] != false || body["error_code"] == "" || body["error"] == "" || body["next_action"] == "" {
		t.Fatalf("legacy models missing key not structured: %d %s", code, raw)
	}

	// 厂商预设：缺 Key / 未知厂商 / api_key 别名都结构化。
	s := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	s.endpointBase = up.URL + "/v1"
	s.fetchClient = up.Client()
	ph := s.middleware(http.NotFoundHandler())
	code, body, raw = batch16ProviderPost(t, ph, "/migration/provider-presets", `{"action":"models","id":"deepseek"}`)
	if code != 400 || body["error_code"] != "missing_api_key" || body["next_action"] == "" {
		t.Fatalf("preset missing key: %d %s", code, raw)
	}
	code, body, raw = batch16ProviderPost(t, ph, "/migration/provider-presets", `{"action":"models","id":"nope","key":"k"}`)
	if code != 400 || body["error_code"] != "invalid_provider" {
		t.Fatalf("preset unknown: %d %s", code, raw)
	}
	code, body, raw = batch16ProviderPost(t, ph, "/migration/provider-presets", `{"action":"models","id":"deepseek","api_key":"Bearer sk-alias"}`)
	if code != 200 || body["ok"] != true {
		t.Fatalf("preset api_key alias: %d %s", code, raw)
	}
}

func TestNormalizeProviderChatEndpointShapes(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com/v1":                             "https://api.deepseek.com/v1/chat/completions",
		"https://api.deepseek.com":                                "https://api.deepseek.com/chat/completions",
		"https://api.deepseek.com/v1/models":                      "https://api.deepseek.com/v1/chat/completions",
		"https://ark.cn-beijing.volces.com/api/v3":                "https://ark.cn-beijing.volces.com/api/v3/chat/completions",
		"https://open.bigmodel.cn/api/paas/v4":                    "https://open.bigmodel.cn/api/paas/v4/chat/completions",
		"https://example.com/custom/chat":                         "https://example.com/custom/chat",
		"https://example.com/v1/chat/completions":                 "https://example.com/v1/chat/completions",
		"https://generativelanguage.googleapis.com/v1beta/openai": "https://generativelanguage.googleapis.com/v1beta/openai",
	}
	for in, want := range cases {
		if got := normalizeProviderChatEndpoint(in); got != want {
			t.Errorf("normalizeProviderChatEndpoint(%q)=%q want %q", in, got, want)
		}
	}
}

// 前端桥契约：fetch 返回 {models:[{id,name}]}、detect 返回 attempts、
// test 按 model 对号、结构化错误带 next_action。用 node 真跑桥代码。
func TestProviderBridgeFetchContractWithNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := filepath.Join("ui", "wails-provider-bridge.test.mjs")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("bridge test script missing: %v", err)
	}
	out, err := exec.Command(node, script).CombinedOutput()
	if err != nil {
		t.Fatalf("bridge contract test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "provider-bridge contract ok") {
		t.Fatalf("bridge contract output: %s", out)
	}
}
