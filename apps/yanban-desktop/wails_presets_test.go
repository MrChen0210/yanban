package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func presetCall(t *testing.T, s *presetStore, method, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if method == "POST" {
		r = httptest.NewRequest("POST", "/migration/provider-presets", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest("GET", "/migration/provider-presets", nil)
	}
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestProviderPresetsSavePersistAndTakeEffect(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "provider-presets.dpapi")
	s := newPresetStore(path)
	var gotEndpoint, gotKey, gotModel string
	s.configure = func(endpoint, key, model string) (*compatibleModel, error) {
		gotEndpoint, gotKey, gotModel = endpoint, key, model
		return &compatibleModel{endpoint: endpoint, key: key, name: model}, nil
	}
	code, body := presetCall(t, s, "GET", "")
	if code != 200 || !strings.Contains(body, `"deepseek"`) || strings.Contains(body, `"configured":true`) || len(vendorPresetList) != 6 {
		t.Fatal(code, body)
	}
	// 未知厂商 / 缺 key / 非法 JSON 均拒绝
	if code, _ := presetCall(t, s, "POST", `{"action":"save","id":"nope","key":"sk-1","model":"m"}`); code != 400 {
		t.Fatal(code)
	}
	if code, _ := presetCall(t, s, "POST", `{"action":"save","id":"deepseek","model":"m"}`); code != 400 {
		t.Fatal(code)
	}
	if code, _ := presetCall(t, s, "POST", `{"action":"save","id":"deepseek","key":"sk-1","model":"m","extra":1}`); code != 400 {
		t.Fatal(code)
	}
	// 真保存（DPAPI 密文，不落明文 key，不回显 key）
	const secret = "sk-deepseek-test-key-123456"
	code, body = presetCall(t, s, "POST", `{"action":"save","id":"deepseek","key":"`+secret+`","model":"deepseek-chat"}`)
	if code != 200 || !strings.Contains(body, `"has_key":true`) || !strings.Contains(body, `"model":"deepseek-chat"`) || strings.Contains(body, secret) {
		t.Fatal(code, body)
	}
	raw, e := os.ReadFile(path)
	if e != nil || len(raw) == 0 || strings.Contains(string(raw), secret) {
		t.Fatal("preset key not stored encrypted", e)
	}
	// 重新打开（模拟重启）仍在，且真生效：解析到真实端点/密钥/模型
	s2 := newPresetStore(path)
	s2.configure = s.configure
	m, e := s2.modelFor("deepseek", "")
	if e != nil || m == nil {
		t.Fatal(e)
	}
	if gotEndpoint != "https://api.deepseek.com/v1/chat/completions" || gotKey != secret || gotModel != "deepseek-chat" {
		t.Fatal(gotEndpoint, gotKey, gotModel)
	}
	// 目录缓存（真实 GET /models 返回）进入模型目录，chat models 能选出 preset 模型
	hub := newModelHub(nil, s2, nil, nil)
	hub.liveCache["preset:deepseek"] = liveModelList{models: []string{"deepseek-chat", "deepseek-reasoner"}, at: time.Now()}
	cat := hub.catalog(context.Background(), false)
	foundChat, foundReasoner := false, false
	for _, m := range cat.Models {
		if m.ID == "preset:deepseek:deepseek-chat" {
			foundChat = true
		}
		if m.ID == "preset:deepseek:deepseek-reasoner" {
			foundReasoner = true
		}
	}
	if !foundChat || !foundReasoner {
		t.Fatalf("preset models missing from catalog: %+v", cat.Models)
	}
	resolved, e := hub.resolveModel(context.Background(), "preset:deepseek:deepseek-reasoner")
	if e != nil || resolved == nil || gotModel != "deepseek-reasoner" {
		t.Fatal(e, gotModel)
	}
	// 删除后不再生效
	code, body = presetCall(t, s2, "POST", `{"action":"delete","id":"deepseek"}`)
	if code != 200 || strings.Contains(body, `"configured":true`) {
		t.Fatal(code, body)
	}
	s3 := newPresetStore(path)
	s3.configure = s.configure
	if _, e := s3.modelFor("deepseek", ""); e == nil {
		t.Fatal("deleted preset still resolves")
	}
	// 损坏文件报错且不被覆盖
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	if code, _ := presetCall(t, s3, "GET", ""); code != 500 {
		t.Fatal(code)
	}
	if b, _ := os.ReadFile(path); string(b) != "broken" {
		t.Fatal("corrupt storage was overwritten")
	}
}

func TestPresetListModelsRealCatalog(t *testing.T) {
	// compatibleModel 的模型目录请求走真实 HTTP；这里验证路径拼接与解析用现有
	// model_list_test 的 TLS 上游覆盖。此处用注入 configure 验证未知厂商。
	s := newPresetStore(filepath.Join(t.TempDir(), "p.dpapi"))
	if _, e := s.listModels(context.Background(), "unknown"); e == nil {
		t.Fatal(e)
	}
	_ = json.Marshal
}