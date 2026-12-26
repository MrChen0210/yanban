package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Alma 对齐：删除提供商（确认后移除地址/模型/密钥），配置损坏时也能清掉。
func TestProviderDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.dpapi")
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	s := newProviderSettings(path)
	call := func(body string, code int) string {
		r := httptest.NewRequest("POST", "/migration/provider", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(out, r)
		if out.Code != code {
			t.Fatalf("got code %d want %d: %s", out.Code, code, out.Body.String())
		}
		return out.Body.String()
	}
	if body := call(`{"action":"delete"}`, 200); !strings.Contains(body, `"has_key":false`) {
		t.Fatalf("delete did not report empty config: %s", body)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("delete left the settings file behind")
	}
	// 重复删除（无配置）也应成功，方便前端无条件调用。
	call(`{"action":"delete"}`, 200)
}
