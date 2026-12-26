package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestMagpieFetchModelsRealList(t *testing.T) {
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_, _ = io.WriteString(w, `{"object":"list","data":[
			{"id":"codex/gpt-5.5","display_name":"GPT-5.5","owned_by":"codex","reasoning_levels":["low","high"],"context_window":272000,"max_output_tokens":128000},
			{"id":"claude/opus","owned_by":"claude","supported_reasoning_levels":[{"effort":"medium"},{"effort":"max"}]},
			{"id":"codex/gpt-5.5","display_name":"dup"},
			{"id":"","display_name":"empty"},
			{"id":"plain-model"}
		]}`)
	}))
	defer srv.Close()
	// endpoint 带 /v1、key 为空走默认 magpie（Alma 预设式本机网关）。
	got := magpieFetchModels(context.Background(), srv.URL+"/v1", "")
	if !got.Found || !got.Available || got.Status != "available" {
		t.Fatalf("want available, got %+v", got)
	}
	if path != "/v1/models" || auth != "Bearer magpie" {
		t.Fatalf("path=%q auth=%q", path, auth)
	}
	if len(got.Models) != 3 || got.ImportedCount != 3 {
		t.Fatalf("models=%+v", got.Models)
	}
	m := got.Models[0]
	if m.ID != "codex/gpt-5.5" || m.Name != "GPT-5.5" || m.DisplayName != "GPT-5.5" ||
		m.Provider != "codex" || m.ChannelID != "magpie" || !m.DefaultImport ||
		len(m.ThinkingLevels) != 2 || m.ContextWindow != 272000 {
		t.Fatalf("model0=%+v", m)
	}
	if got.Models[1].Name != "claude/opus" || len(got.Models[1].ThinkingLevels) != 2 ||
		got.Models[1].ThinkingLevels[1] != "max" {
		t.Fatalf("model1=%+v", got.Models[1])
	}
	if got.Models[2].Provider != "Magpie" {
		t.Fatalf("model2=%+v", got.Models[2])
	}
	if !strings.Contains(got.Message, "3") {
		t.Fatalf("message=%q", got.Message)
	}
}

func TestMagpieFetchModelsCustomKeyAndAddrForms(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"a/b"}]}`)
	}))
	defer srv.Close()
	for _, endpoint := range []string{srv.URL, srv.URL + "/v1/models", srv.URL + "/v1/chat/completions"} {
		got := magpieFetchModels(context.Background(), endpoint, "sk-test")
		if !got.Available || len(got.Models) != 1 {
			t.Fatalf("endpoint %q: %+v", endpoint, got)
		}
	}
}

func TestMagpieFetchModelsUnavailableReasons(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"unauthorized", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 401) }, "拒绝了密钥"},
		{"notfound", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 404) }, "没有模型列表接口"},
		{"servererror", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 500) }, "HTTP 500"},
		{"badjson", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `<html>hi</html>`) }, "看不懂"},
		{"empty", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"data":[]}`) }, "还没有可用模型"},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(tc.handler)
		got := magpieFetchModels(context.Background(), srv.URL, "k")
		srv.Close()
		if got.Available || got.Found || got.Status != "unavailable" || len(got.Models) != 0 {
			t.Fatalf("%s: %+v", tc.name, got)
		}
		if !strings.Contains(got.Message, tc.want) || got.Detail != got.Message {
			t.Fatalf("%s: message=%q want contains %q", tc.name, got.Message, tc.want)
		}
	}
	// 连不上：关掉的本机端口，不许有假模型。
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	got := magpieFetchModels(context.Background(), url, "")
	if got.Status != "unavailable" || len(got.Models) != 0 || !strings.Contains(got.Message, "连不上 Magpie") {
		t.Fatalf("unreachable: %+v", got)
	}
	// 远程明文 http 拒绝并说人话。
	got = magpieFetchModels(context.Background(), "http://example.com:3425", "k")
	if got.Status != "unavailable" || !strings.Contains(got.Message, "HTTPS") {
		t.Fatalf("remote http: %+v", got)
	}
	// 地址看不懂。
	got = magpieFetchModels(context.Background(), "://bad url", "k")
	if got.Status != "unavailable" || got.Message == "" {
		t.Fatalf("bad endpoint: %+v", got)
	}
}

func TestMagpieNormalizeAndResolve(t *testing.T) {
	if base, problem := magpieNormalizeEndpoint("127.0.0.1:3425/v1"); problem != "" || base != "http://127.0.0.1:3425" {
		t.Fatalf("bare local: %q %q", base, problem)
	}
	if base, problem := magpieNormalizeEndpoint("magpie.example.com"); problem != "" || base != "https://magpie.example.com" {
		t.Fatalf("bare remote: %q %q", base, problem)
	}
	t.Setenv("YANBAN_MAGPIE_ENDPOINT", "https://env.example.com/v1")
	t.Setenv("YANBAN_MAGPIE_KEY", "env-key")
	if ep, key := magpieResolveConfig("", ""); ep != "https://env.example.com/v1" || key != "env-key" {
		t.Fatalf("env config: %q %q", ep, key)
	}
	if ep, key := magpieResolveConfig("http://127.0.0.1:9999", "given"); ep != "http://127.0.0.1:9999" || key != "given" {
		t.Fatalf("explicit config: %q %q", ep, key)
	}
	t.Setenv("YANBAN_MAGPIE_ENDPOINT", "")
	t.Setenv("YANBAN_MAGPIE_KEY", "")
	if ep, key := magpieResolveConfig("", ""); ep != magpieDefaultEndpoint || key != magpieDefaultKey {
		t.Fatalf("defaults: %q %q", ep, key)
	}
}

func TestMagpieModelsHandler(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"x/y","display_name":"Y"}]}`)
	}))
	defer srv.Close()
	handler := magpiePreview(http.NotFoundHandler())

	req := httptest.NewRequest(http.MethodPost, "/migration/magpie-models",
		strings.NewReader(`{"endpoint":"`+srv.URL+`/v1","key":""}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var got magpieModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Available || len(got.Models) != 1 {
		t.Fatalf("handler result=%+v err=%v", got, err)
	}

	// 失败也 200 + unavailable + 人话，不靠错误码。
	req = httptest.NewRequest(http.MethodPost, "/migration/magpie-models",
		strings.NewReader(`{"endpoint":"http://example.com:3425"}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unavailable code=%d", rec.Code)
	}
	got = magpieModelsResult{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil ||
		got.Status != "unavailable" || len(got.Models) != 0 || got.Message == "" {
		t.Fatalf("handler unavailable=%+v err=%v", got, err)
	}

	req = httptest.NewRequest(http.MethodGet, "/migration/magpie-models", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET code=%d", rec.Code)
	}
}

// TestMagpieFetchModelsLive 真网关验收：YANBAN_MAGPIE_LIVE=1 时才跑，
// 读本机 Magpie（默认 127.0.0.1:3425 / key magpie，可用
// YANBAN_MAGPIE_ENDPOINT/YANBAN_MAGPIE_KEY 改），断言真模型非空。
func TestMagpieFetchModelsLive(t *testing.T) {
	if os.Getenv("YANBAN_MAGPIE_LIVE") != "1" {
		t.Skip("set YANBAN_MAGPIE_LIVE=1 to probe a real Magpie gateway")
	}
	got := magpieFetchModels(context.Background(), "", "")
	t.Logf("status=%s base=%s models=%d message=%s", got.Status, got.BaseURL, len(got.Models), got.Message)
	for _, m := range got.Models {
		t.Logf("model id=%s name=%s provider=%s levels=%v", m.ID, m.Name, m.Provider, m.ThinkingLevels)
	}
	if !got.Available || len(got.Models) == 0 {
		t.Fatalf("live Magpie not available: %+v", got)
	}
}
