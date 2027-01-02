package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 回归：厂商 /models 返回的模型 ID 是 deepseek-flash 这类小写短名，展示名在 name/display_name
// （如 DeepSeek-V4.1-Flash）；模型选择器与设置页要显示全称 “DeepSeek V4.1 Flash”，
// 实际调用/收藏/默认模型继续使用真实模型 ID。同时确认旧的 id-only 响应仍正常。
func TestProviderModelMetaDisplayNames(t *testing.T) {
	if got := prettyProviderModelName("deepseek-flash", "DeepSeek-V4.1-Flash"); got != "DeepSeek V4.1 Flash" {
		t.Fatalf("pretty DeepSeek name=%q", got)
	}
	if got := prettyProviderModelName("deepseek-v4-pro", "DeepSeek-V4-Pro"); got != "DeepSeek V4 Pro" {
		t.Fatalf("pretty DeepSeek pro name=%q", got)
	}
	if got := prettyProviderModelName("deepseek-flash", "deepseek-flash"); got != "" {
		t.Fatalf("name equal to id should be treated as absent, got %q", got)
	}
	if got := prettyProviderModelName("gpt-4o-mini", "GPT-4o mini"); got != "GPT-4o mini" {
		t.Fatalf("already spaced display name altered: %q", got)
	}
	if got := prettyProviderModelName("x", "bad\nname"); got != "" {
		t.Fatalf("control chars must be rejected, got %q", got)
	}
	if got := prettyProviderModelName("x", strings.Repeat("长", 200)); len([]rune(got)) != 120 {
		t.Fatalf("long name should be capped to 120 runes, got %d", len([]rune(got)))
	}

	raw := `{"object":"list","data":[
		{"id":"deepseek-flash","name":"DeepSeek-V4.1-Flash"},
		{"id":"deepseek-v4-pro","display_name":"DeepSeek V4 Pro"},
		{"id":"plain-id"},
		{"name":"legacy-only-name"}
	]}`
	metas, ok := parseModelMetaArray(json.RawMessage(raw))
	if !ok || len(metas) != 4 {
		t.Fatalf("parseModelMetaArray=%v %+v", ok, metas)
	}
	byID := map[string]string{}
	for _, m := range metas {
		byID[m.ID] = m.Name
	}
	if byID["deepseek-flash"] != "DeepSeek V4.1 Flash" || byID["deepseek-v4-pro"] != "DeepSeek V4 Pro" || byID["plain-id"] != "" || byID["legacy-only-name"] != "" {
		t.Fatalf("parsed metas wrong: %+v", metas)
	}
	// 字符串数组与嵌套包裹形状兼容。
	if metas, ok := parseModelMetaArray(json.RawMessage(`["m1","m2"]`)); !ok || len(metas) != 2 || metas[0].ID != "m1" || metas[0].Name != "" {
		t.Fatalf("string array parse wrong: %+v ok=%v", metas, ok)
	}
	if metas, ok := parseModelMetaArray(json.RawMessage(`{"data":{"models":[{"id":"m3","name":"Model-Three"}]}}`)); !ok || len(metas) != 1 || metas[0].ID != "m3" || metas[0].Name != "Model Three" {
		t.Fatalf("nested models parse wrong: %+v ok=%v", metas, ok)
	}
}

func TestPresetCatalogAndFetchExposeDisplayName(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[
			{"id":"deepseek-flash","object":"model","owned_by":"deepseek","name":"DeepSeek-V4.1-Flash","context_window":1048576},
			{"id":"deepseek-v4-pro","object":"model","owned_by":"deepseek","name":"DeepSeek-V4-Pro","context_window":1048576}
		]}`))
	}))
	defer srv.Close()

	store := newPresetStore(filepath.Join(t.TempDir(), "provider-presets.dpapi"))
	store.endpointBase = srv.URL + "/v1"
	store.fetchClient = srv.Client()
	store.configure = func(endpoint, k, model string) (*compatibleModel, error) {
		m, e := newCompatibleModel(endpoint, k, model)
		if e == nil {
			m.client = srv.Client()
		}
		return m, e
	}
	store.mu.Lock()
	err := store.storeLocked(map[string]presetConfig{"deepseek": {Key: "sk-test-key-123456", Model: "deepseek-flash"}})
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	hub := newModelHub(nil, store, nil, nil)
	cat := hub.catalog(context.Background(), false)
	byID := map[string]catalogModel{}
	for _, m := range cat.Models {
		byID[m.ID] = m
	}
	flash, ok := byID["preset:deepseek:deepseek-flash"]
	if !ok {
		t.Fatalf("flash model missing from catalog: %+v", cat.Models)
	}
	if flash.Name != "DeepSeek V4.1 Flash" || flash.DisplayName != "DeepSeek V4.1 Flash" {
		t.Fatalf("catalog must expose display name: %+v", flash)
	}
	if flash.Model != "deepseek-flash" || flash.ModelID != "deepseek-flash" {
		t.Fatalf("catalog must keep real model id for calling/favorites: %+v", flash)
	}
	pro, ok := byID["preset:deepseek:deepseek-v4-pro"]
	if !ok || pro.Name != "DeepSeek V4 Pro" || pro.Model != "deepseek-v4-pro" {
		t.Fatalf("pro model wrong: %+v", pro)
	}
	// provider 的 Models 列表仍是真实模型 ID（用于 chat models 校验/回退）。
	var provModels []string
	for _, p := range cat.Providers {
		if p.ID == "preset:deepseek" {
			provModels = p.Models
		}
	}
	if strings.Join(provModels, ",") != "deepseek-flash,deepseek-v4-pro" {
		t.Fatalf("provider model ids changed unexpectedly: %v", provModels)
	}

	// 设置页「获取模型」接口：models 仍为 ID 数组，同时附带 model_metas 展示全称。
	h := store.middleware(http.NotFoundHandler())
	req := httptest.NewRequest("POST", "/migration/provider-presets", strings.NewReader(`{"action":"models","id":"deepseek"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("preset models endpoint: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Models     []string            `json:"models"`
		ModelMetas []map[string]string `json:"model_metas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(out.Models, ",") != "deepseek-flash,deepseek-v4-pro" {
		t.Fatalf("models ids wrong: %v", out.Models)
	}
	names := map[string]string{}
	for _, m := range out.ModelMetas {
		names[m["id"]] = m["name"]
	}
	if names["deepseek-flash"] != "DeepSeek V4.1 Flash" || names["deepseek-v4-pro"] != "DeepSeek V4 Pro" {
		t.Fatalf("model_metas display names wrong: %+v", out.ModelMetas)
	}
}
