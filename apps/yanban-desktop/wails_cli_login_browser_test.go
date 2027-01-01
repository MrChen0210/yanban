package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// 回归：登录子进程只打印授权链接时，后端必须主动用系统浏览器打开一次；
// 前端「重新打开登录页」走 /migration/cli/login/open 由后端拉起系统浏览器。
func TestCLILoginOpensSystemBrowserAndReopenEndpoint(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture login scripts are Windows batch files")
	}
	prev := cliOpenBrowserFunc
	var mu sync.Mutex
	var opened []string
	cliOpenBrowserFunc = func(raw string) error {
		mu.Lock()
		opened = append(opened, raw)
		mu.Unlock()
		return nil
	}
	defer func() { cliOpenBrowserFunc = prev }()

	dir := t.TempDir()
	mgr := newCLIManager(filepath.Join(dir, "cli-auth"), installFixtureCLIs(t, dir))
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)

	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := post("/migration/cli/login", `{"id":"antigravity"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var login map[string]any
	if json.Unmarshal(w.Body.Bytes(), &login) != nil {
		t.Fatal(w.Body.String())
	}
	sid, _ := login["session_id"].(string)
	defer mgr.cancelLogin("antigravity", sid)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(opened)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	first := append([]string(nil), opened...)
	mu.Unlock()
	if len(first) == 0 || first[0] != "https://example.test/oauth?state=abc123" {
		t.Fatalf("auto open browser = %v", first)
	}

	// 状态轮询不应重复弹浏览器
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/migration/cli/login/status?session_id="+sid, nil))
	}
	mu.Lock()
	if len(opened) != len(first) {
		t.Fatalf("auto open repeated: %v", opened)
	}
	mu.Unlock()

	// 重新打开登录页：按会话 id 打开同一授权链接
	w2 := post("/migration/cli/login/open", `{"session_id":"`+sid+`"}`)
	if w2.Code != 200 || !strings.Contains(w2.Body.String(), `"opened":true`) {
		t.Fatal(w2.Code, w2.Body.String())
	}
	mu.Lock()
	last := opened[len(opened)-1]
	mu.Unlock()
	if last != "https://example.test/oauth?state=abc123" {
		t.Fatalf("reopen url = %q", last)
	}

	// 非 http/https 链接必须拒绝，不交给系统协议处理器
	w3 := post("/migration/cli/login/open", `{"id":"no-such-cli","url":"file:///C:/Windows/System32/calc.exe"}`)
	if w3.Code != 409 || !strings.Contains(w3.Body.String(), `"ok":false`) {
		t.Fatalf("non-http url should be rejected: %d %s", w3.Code, w3.Body.String())
	}

	// 前端契约：status/input 把会话 ID 直接放在 id 字段（与 session_id 同义），必须命中同一会话，
	// 否则提交授权码会报「no active login session」，轮询也永远 404。
	wIn := post("/migration/cli/login/input", `{"id":"`+sid+`","text":"good-code"}`)
	if wIn.Code != 200 {
		t.Fatalf("login input by session id in id field: %d %s", wIn.Code, wIn.Body.String())
	}
	finalState := ""
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/migration/cli/login/status?id="+sid, nil))
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		finalState, _ = v["state"].(string)
		if finalState == "succeeded" || finalState == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if finalState != "succeeded" {
		t.Fatalf("login state via ?id= = %q", finalState)
	}
}
