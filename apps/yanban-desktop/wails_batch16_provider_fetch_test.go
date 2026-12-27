package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func batch16ProviderPost(t *testing.T, h http.Handler, path, body string) (int, map[string]any, string) {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, strings.TrimSpace(w.Body.String())
}

func TestBatch16CustomProviderFetchModelsSixVendorsMock(t *testing.T) {
	type vendorCase struct {
		id      string
		body    string
		want    []string
		authKey string
	}
	cases := []vendorCase{
		{"deepseek", `{"object":"list","data":[{"id":"deepseek-reasoner"},{"id":"deepseek-chat"}]}`, []string{"deepseek-chat", "deepseek-reasoner"}, ""},
		{"kimi", `{"data":[{"id":"kimi-k2-0905-preview"},{"id":"moonshot-v1-8k"}]}`, []string{"kimi-k2-0905-preview", "moonshot-v1-8k"}, ""},
		{"zhipu", `{"data":[{"id":"glm-4.6"},{"id":"glm-4.5"}]}`, []string{"glm-4.5", "glm-4.6"}, ""},
		{"dashscope", `{"data":[{"id":"qwen3-max"},{"id":"qwen-plus"}]}`, []string{"qwen-plus", "qwen3-max"}, ""},
		{"volcengine", `{"data":[{"id":"doubao-seed-1-6"},{"id":"doubao-1-5-pro"}]}`, []string{"doubao-1-5-pro", "doubao-seed-1-6"}, ""},
		{"minimax", `{"models":[{"id":"MiniMax-M2"},{"id":"MiniMax-Text-01"}]}`, []string{"MiniMax-M2", "MiniMax-Text-01"}, ""},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			var mu sync.Mutex
			var paths, auths []string
			var seenBody bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.Method+" "+r.URL.Path)
				auths = append(auths, r.Header.Get("Authorization"))
				seenBody = true
				mu.Unlock()
				if r.URL.Path != "/v1/models" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			s := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
			s.endpointBase = srv.URL + "/v1"
			s.fetchClient = srv.Client()
			code, body, raw := batch16ProviderPost(t, s.middleware(http.NotFoundHandler()), "/migration/custom_provider_fetch_models",
				`{"provider":"`+c.id+`","api_key":"sk-mock-`+c.id+`"}`)
			if code != 200 || body["ok"] != true || body["provider"] != c.id || body["source"] != "upstream" {
				t.Fatalf("fetch %s failed: %d %s", c.id, code, raw)
			}
			gotModels := []string{}
			if arr, ok := body["models"].([]any); ok {
				for _, x := range arr {
					gotModels = append(gotModels, x.(string))
				}
			}
			if !reflect.DeepEqual(gotModels, c.want) || body["count"].(float64) != float64(len(c.want)) {
				t.Fatalf("models=%v want %v body=%s", gotModels, c.want, raw)
			}
			mu.Lock()
			defer mu.Unlock()
			if !seenBody || len(paths) != 1 || paths[0] != "GET /v1/models" {
				t.Fatalf("wrong upstream request: %v", paths)
			}
			if auths[0] != "Bearer sk-mock-"+c.id {
				t.Fatalf("auth header=%q", auths[0])
			}
		})
	}
}

func TestBatch16CustomProviderFetchUsesSavedPresetKey(t *testing.T) {
	var auth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-chat"}]}`)
	}))
	defer srv.Close()
	s := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	s.endpointBase = srv.URL + "/v1"
	s.fetchClient = srv.Client()
	s.mu.Lock()
	if err := s.storeLocked(map[string]presetConfig{"deepseek": {Key: "sk-saved-dpapi-key", Model: "deepseek-chat"}}); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()
	code, body, raw := batch16ProviderPost(t, s.middleware(http.NotFoundHandler()), "/migration/provider-presets", `{"action":"custom_provider_fetch_models","id":"deepseek"}`)
	if code != 200 || body["ok"] != true || auth != "Bearer sk-saved-dpapi-key" {
		t.Fatalf("saved key fetch wrong: %d %s auth=%q", code, raw, auth)
	}
	if strings.Contains(raw, "sk-saved-dpapi-key") {
		t.Fatalf("response leaked saved key: %s", raw)
	}
}

func TestBatch16ProviderFetchStructuredErrors(t *testing.T) {
	mode := "auth"
	secret := "sk-super-secret-leak-987654321"
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		m := mode
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch m {
		case "auth":
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"message":"Authentication Fails, Your api key: `+secret+` is invalid","type":"authentication_error","code":"authentication_error"}}`)
		case "rate":
			w.WriteHeader(429)
			w.Header().Set("Retry-After", "30")
			_, _ = io.WriteString(w, `{"error":{"message":"rate limit"}}`)
		case "nonjson":
			w.WriteHeader(200)
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html>not json `+secret+`</html>`)
		case "nodata":
			_, _ = io.WriteString(w, `{"object":"list"}`)
		case "empty":
			_, _ = io.WriteString(w, `{"data":[]}`)
		case "server":
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `bad gateway `+secret)
		case "ok":
			_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-chat"}]}`)
		}
	}))
	defer srv.Close()
	s := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	s.endpointBase = srv.URL + "/v1"
	s.fetchClient = srv.Client()
	h := s.middleware(http.NotFoundHandler())
	check := func(wantStatus int, wantCode string, body map[string]any, raw string) {
		t.Helper()
		if wantStatus != 0 {
			// status checked by caller
		}
		if body["ok"] != false || body["error_code"] != wantCode || body["next_action"] == "" || body["error"] == "" || body["upstream_message"] == nil {
			t.Fatalf("structured error wrong for %s: %s", wantCode, raw)
		}
		if body["upstream_message"] != "" && strings.Contains(raw, secret) {
			t.Fatalf("secret leaked in upstream_message/body: %s", raw)
		}
		if strings.Contains(raw, "undefined") {
			t.Fatalf("undefined in error response: %s", raw)
		}
	}
	for _, tc := range []struct {
		mode       string
		wantStatus int
		wantCode   string
	}{
		{"auth", 401, "invalid_api_key"},
		{"rate", 429, "rate_limited"},
		{"nonjson", 502, "invalid_response"},
		{"nodata", 502, "invalid_response"},
		{"empty", 502, "empty_models"},
		{"server", 502, "upstream_unavailable"},
	} {
		mu.Lock()
		mode = tc.mode
		mu.Unlock()
		code, body, raw := batch16ProviderPost(t, h, "/migration/custom_provider_fetch_models", `{"provider":"deepseek","api_key":"`+secret+`"}`)
		if code != tc.wantStatus {
			t.Fatalf("%s status=%d want %d raw=%s", tc.mode, code, tc.wantStatus, raw)
		}
		check(tc.wantStatus, tc.wantCode, body, raw)
		if tc.mode == "auth" && (body["http_status"].(float64) != 401 || !strings.Contains(body["upstream_message"].(string), "Authentication Fails")) {
			t.Fatalf("auth error must carry http_status/upstream_message: %s", raw)
		}
		if tc.mode == "rate" && body["http_status"].(float64) != 429 {
			t.Fatalf("rate error http_status wrong: %s", raw)
		}
		if tc.mode == "nonjson" && body["http_status"].(float64) != 200 {
			t.Fatalf("nonjson http_status should be upstream 200: %s", raw)
		}
	}
	// 超时：context 50ms，上游 sleep 200ms → upstream_timeout，不长时间挂起。
	mu.Lock()
	mode = "slow"
	mu.Unlock()
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(250 * time.Millisecond):
		case <-r.Context().Done():
		}
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"data":[{"id":"late"}]}`)
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	_, fe := fetchModelListDetailed(ctx, slow.Client(), slow.URL+"/v1/chat/completions", "sk-test", "deepseek")
	if fe == nil || fe.Code != "upstream_timeout" || fe.NextAction == "" || time.Since(t0) > 2*time.Second {
		t.Fatalf("timeout error wrong: %+v elapsed=%s", fe, time.Since(t0))
	}
	// 缺失 key、未知预设、非法 Base URL：明确 400 结构化错误，不发起上游请求。
	code, body, raw := batch16ProviderPost(t, h, "/migration/custom_provider_fetch_models", `{"provider":"deepseek"}`)
	if code != 400 || body["error_code"] != "missing_api_key" || body["next_action"] == "" {
		t.Fatalf("missing key wrong: %d %s", code, raw)
	}
	code, body, raw = batch16ProviderPost(t, h, "/migration/custom_provider_fetch_models", `{"provider":"no-such-vendor","api_key":"k"}`)
	if code != 400 || body["error_code"] != "invalid_provider" || body["next_action"] == "" {
		t.Fatalf("unknown provider wrong: %d %s", code, raw)
	}
	code, body, raw = batch16ProviderPost(t, h, "/migration/custom_provider_fetch_models", `{"provider":"custom","api_key":"k","base_url":"http://example.com/v1"}`)
	if code != 400 || body["error_code"] != "invalid_base_url" || body["next_action"] == "" {
		t.Fatalf("insecure base_url must reject: %d %s", code, raw)
	}
}

func TestBatch16PresetAndCustomProviderLegacyEndpointsStructured(t *testing.T) {
	// 旧入口 /migration/provider-presets action=models 对无效 key 返回结构化 401（不再纯文本/undefined）。
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"error":{"message":"Authentication Fails, Your api key: ****alid is invalid","type":"authentication_error"}}`)
	}))
	defer srv.Close()
	s := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	s.endpointBase = srv.URL + "/v1"
	s.fetchClient = srv.Client()
	code, body, raw := batch16ProviderPost(t, s.middleware(http.NotFoundHandler()), "/migration/provider-presets", `{"action":"models","id":"deepseek","key":"sk-invalid-test-key"}`)
	if code != 401 || body["ok"] != false || body["error_code"] != "invalid_api_key" || body["next_action"] == "" || body["http_status"].(float64) != 401 {
		t.Fatalf("preset models 401 not structured: %d %s", code, raw)
	}
	if !strings.Contains(strings.ToLower(raw), "authentication") || strings.Contains(raw, "sk-invalid-test-key") {
		t.Fatalf("preset models upstream message wrong/leaked: %s", raw)
	}

	// 自定义 provider /migration/provider action=fetch_models：成功结构化；失败结构化；模型字段校验人话错误。
	var gotAuth string
	okSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"custom-b"},{"id":"custom-a"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer okSrv.Close()
	ps := newProviderSettings(filepath.Join(t.TempDir(), "model-config.dpapi"))
	ps.configure = func(endpoint, key, model string) (*compatibleModel, error) {
		return &compatibleModel{endpoint: endpoint, key: key, name: model, client: okSrv.Client(), effortProfile: "custom"}, nil
	}
	code, body, raw = batch16ProviderPost(t, ps.middleware(http.NotFoundHandler()), "/migration/provider",
		`{"action":"fetch_models","endpoint":"`+okSrv.URL+`/v1/chat/completions","key":"sk-custom-key","model":"custom-a"}`)
	if code != 200 || body["ok"] != true || body["source"] != "upstream" || gotAuth != "Bearer sk-custom-key" {
		t.Fatalf("custom provider fetch_models wrong: %d %s auth=%q", code, raw, gotAuth)
	}
	got := []string{}
	for _, x := range body["models"].([]any) {
		got = append(got, x.(string))
	}
	if !reflect.DeepEqual(got, []string{"custom-a", "custom-b"}) {
		t.Fatalf("custom models=%v", got)
	}
	// 非法配置人话错误：缺 key、非 https base_url、非法思考等级
	for _, tc := range []struct{ body, want string }{
		{`{"action":"save","endpoint":"https://api.example.com/v1/chat/completions","model":"m","key":""}`, "API 密钥不能为空"},
		{`{"action":"save","endpoint":"http://api.example.com/v1/chat/completions","model":"m","key":"k"}`, "Base URL 必须是合法的 https:// 地址"},
		{`{"action":"save","endpoint":"https://api.example.com/v1/chat/completions","model":"m","key":"k","reasoning_effort":"turbo"}`, "思考等级不合法"},
	} {
		c, _, r := batch16ProviderPost(t, ps.middleware(http.NotFoundHandler()), "/migration/provider", tc.body)
		if c != 400 || !strings.Contains(r, tc.want) {
			t.Fatalf("config validation wrong: code=%d body=%s want=%s", c, r, tc.want)
		}
	}
	// save 支持 xhigh/max（B16）并加密落盘；不回显密钥。
	code, body, raw = batch16ProviderPost(t, ps.middleware(http.NotFoundHandler()), "/migration/provider",
		`{"action":"save","endpoint":"https://api.example.com/v1/chat/completions","model":"m","key":"sk-save-me","reasoning_effort":"max"}`)
	if code != 200 || body["reasoning_effort"] != "max" || body["has_key"] != true || strings.Contains(raw, "sk-save-me") {
		t.Fatalf("custom save max wrong: %d %s", code, raw)
	}
}