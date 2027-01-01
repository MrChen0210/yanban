package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 回归：连接器授权页等外部链接统一走 /migration/open-url 由后端用系统浏览器打开
// （WebView 里 window.open 打不开系统浏览器）。
func TestTrayMiddlewareOpenURLUsesSystemBrowser(t *testing.T) {
	prev := cliOpenBrowserFunc
	var opened []string
	cliOpenBrowserFunc = func(raw string) error { opened = append(opened, raw); return nil }
	defer func() { cliOpenBrowserFunc = prev }()

	h := (&trayController{}).middleware(http.NotFoundHandler())
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := post("/migration/open-url", `{"url":"https://github.com/login/device"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"opened":true`) {
		t.Fatalf("open-url: %d %s", w.Code, w.Body.String())
	}
	if len(opened) != 1 || opened[0] != "https://github.com/login/device" {
		t.Fatalf("opened = %v", opened)
	}
	// 非 http(s) 协议必须拒绝，不交给系统协议处理器
	w2 := post("/migration/open-url", `{"url":"file:///C:/Windows/System32/calc.exe"}`)
	if w2.Code != 409 || len(opened) != 1 {
		t.Fatalf("non-http url should be rejected: %d %s opened=%v", w2.Code, w2.Body.String(), opened)
	}
	// 其它路径继续落到 next（404），不被中间件吞掉
	if w3 := post("/migration/other", `{}`); w3.Code != 404 {
		t.Fatalf("unknown path should fall through to next, got %d", w3.Code)
	}
}
