package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 前端契约对齐：用量 GET 与 POST {action:"summary",days} 两种形状都认；
// Magpie POST 可带 endpoint/key 探指定网关；预设保存认前端额外字段。
func TestBackendContractUsageBothShapes(t *testing.T) {
	s := &usageStore{path: filepath.Join(t.TempDir(), "usage.json")}
	if _, e := s.record(usageEvent{Model: "magpie:demo", Channel: "magpie", Agent: "chat", Success: true}); e != nil {
		t.Fatal(e)
	}
	h := s.middleware(http.NotFoundHandler())
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/migration/usage", ""},
		{"GET", "/migration/usage?days=7", ""},
		{"POST", "/migration/usage", `{"action":"summary","days":7}`},
	} {
		var r *http.Request
		if tc.body != "" {
			r = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(tc.method, tc.path, nil)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"total_requests":1`) {
			t.Fatalf("%s %s => %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestBackendContractMagpieEndpointKey(t *testing.T) {
	srv := newTestMagpieServer(t, nil)
	defer srv.Close()
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return nil }
	h := g.middleware(http.NotFoundHandler())
	body := `{"action":"models","endpoint":"` + srv.URL + `","key":"magpie"}`
	r := httptest.NewRequest("POST", "/migration/magpie", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"available":true`) ||
		!strings.Contains(w.Body.String(), `"id":"demo-chat"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// 远程明文地址如实拒绝，不冒充可用。
	r = httptest.NewRequest("POST", "/migration/magpie",
		strings.NewReader(`{"action":"models","endpoint":"http://example.com:3425","key":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"available":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestBackendContractPresetFrontendFields(t *testing.T) {
	// 前端 custom_provider_save 带 preset_id/name/endpoint/models/api_key，
	// 后端须认（别让前端白接回退 compatible）；未知字段仍拒绝。
	if p, ok := vendorPresetByID("qwen"); !ok || p.ID != "dashscope" {
		t.Fatal(p, ok)
	}
	if p, ok := vendorPresetByID("doubao"); !ok || p.ID != "volcengine" {
		t.Fatal(p, ok)
	}
	s := newPresetStore(filepath.Join(t.TempDir(), "p.dpapi"))
	code, body := presetCall(t, s, "POST",
		`{"action":"save","id":"qwen","preset_id":"qwen","name":"通义千问","endpoint":"https://dashscope.aliyuncs.com/compatible-mode/v1","model":"qwen-max","models":["qwen-max"],"key":"","api_key":""}`)
	// 无 key 如实 400（不是未知字段 400 也不是假成功）；有 key 的保存
	// 依赖 DPAPI，Windows 用例在 wails_presets_test.go 覆盖。
	if code != 400 || !strings.Contains(body, "api key required") {
		t.Fatal(code, body)
	}
	var view struct {
		Presets []presetView `json:"presets"`
	}
	code, body = presetCall(t, s, "GET", "")
	if code != 200 || json.Unmarshal([]byte(body), &view) != nil || len(view.Presets) != 6 {
		t.Fatal(code, body)
	}
}

func TestBackendContractCLILoginSnapshotAliases(t *testing.T) {
	s := &cliLoginSession{ID: "sid1", CLI: "codex", spec: cliSpec{id: "codex", name: "Codex CLI"}, state: "pending", url: "https://example.test/login"}
	snap := s.snapshot()
	if snap.ID != "sid1" || snap.SessionID != "sid1" || snap.CLI != "codex" ||
		snap.LoginURL != snap.URL || snap.URL == "" {
		t.Fatal(snap)
	}
}
