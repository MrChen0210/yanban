package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowserNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"":                 "about:blank",
		"example.com":      "https://example.com",
		"https://a.b/c":    "https://a.b/c",
		"地下水 氟":            "https://www.bing.com/search?q=%E5%9C%B0%E4%B8%8B%E6%B0%B4+%E6%B0%9F",
		"about:blank":      "about:blank",
		"localhost:8080/x": "https://localhost:8080/x",
	}
	for in, want := range cases {
		if got := normalizeBrowserURL(in); got != want {
			t.Errorf("normalizeBrowserURL(%q)=%q want %q", in, got, want)
		}
	}
}

func TestBrowserGuardStates(t *testing.T) {
	sp := &browserSpace{Name: "x", State: "user-control"}
	if guardSpace(sp, "agent") == nil {
		t.Fatal("agent must be blocked during takeover")
	}
	if guardSpace(sp, "user") != nil {
		t.Fatal("owner must pass during takeover")
	}
	sp.State = "stopped"
	if guardSpace(sp, "user") == nil {
		t.Fatal("stopped space must reject everyone")
	}
}

// Real-browser acceptance: set YANBAN_TEST_CHROME=/path/to/chrome (or edge).
// Exercises the ego-lite loop end to end: shared-login Spaces, isolated
// seeded Space, Snapshot @N refs, click/fill by ref, takeover blocking the
// agent, stop closing tabs. No screenshots anywhere.
func TestBrowserEgoLoopRealChrome(t *testing.T) {
	exe := os.Getenv("YANBAN_TEST_CHROME")
	if exe == "" {
		t.Skip("set YANBAN_TEST_CHROME to run real-browser acceptance")
	}
	t.Setenv("YANBAN_BROWSER_EXE", exe)
	t.Setenv("YANBAN_BROWSER_HEADLESS", "1")
	t.Setenv("YANBAN_BROWSER_NO_SANDBOX", "1")

	page := `<!doctype html><title>研伴测试页</title>
<h1>地下水氟</h1>
<label>关键词 <input id="kw" placeholder="输入关键词"></label>
<button id="go" onclick="document.getElementById('out').textContent='已搜索:'+document.getElementById('kw').value;document.cookie='yb_login=shared-token;path=/';">搜索</button>
<div id="out">未搜索</div>
<script>document.getElementById('cookie').textContent=document.cookie||'(无cookie)'</script>
<div id="cookie"></div>`
	// cookie div must exist before script runs; rebuild in order:
	page = strings.Replace(page, `<script>document.getElementById('cookie')`, `<div id="cookie2"></div><script>document.getElementById('cookie')`, 1)
	page = strings.Replace(page, `<div id="cookie"></div>`, ``, 1)
	page = strings.Replace(page, `id="cookie2"`, `id="cookie"`, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	svc := newBrowserService(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	defer svc.shutdown(ctx)

	// Space A (shared login): open, snapshot, fill by @ref, click by @ref.
	a, e := svc.createSpace(ctx, "助理A", srv.URL, "agent", false)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := svc.snapshot(ctx, a, "agent", 12000)
	if e != nil {
		t.Fatal(e)
	}
	t.Log("snapshot A:\n" + snap.Content)
	refOf := func(content, needle string) int {
		for _, line := range strings.Split(content, "\n") {
			if strings.Contains(line, needle) {
				m := regexp.MustCompile(`@(\d+)`).FindStringSubmatch(line)
				if m != nil {
					n, _ := strconv.Atoi(m[1])
					return n
				}
			}
		}
		return 0
	}
	kwRef := refOf(snap.Content, "textbox")
	goRef := refOf(snap.Content, `button "搜索"`)
	if kwRef == 0 || goRef == 0 {
		t.Fatalf("snapshot refs missing kw=%d go=%d", kwRef, goRef)
	}
	if _, e := svc.act(ctx, a, "agent", browserAct{Kind: "fill", Ref: kwRef, Text: "氟化物"}); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.act(ctx, a, "agent", browserAct{Kind: "click", Ref: goRef}); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.act(ctx, a, "agent", browserAct{Kind: "wait_text", Text: "已搜索:氟化物"}); e != nil {
		t.Fatal(e)
	}

	// Space B (shared): must see A's login cookie live.
	b, e := svc.createSpace(ctx, "助理B", srv.URL, "agent", false)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := svc.evaluate(ctx, b, "document.cookie")
	if e != nil || !strings.Contains(string(raw), "yb_login=shared-token") {
		t.Fatalf("shared Space B did not inherit live login cookie: %s %v", raw, e)
	}

	// Space C (isolated): seeded with the login cookie at creation...
	c, e := svc.createSpace(ctx, "隔离C", srv.URL, "agent", true)
	if e != nil {
		t.Fatal(e)
	}
	raw, e = svc.evaluate(ctx, c, "document.cookie")
	if e != nil || !strings.Contains(string(raw), "yb_login=shared-token") {
		t.Fatalf("isolated Space C was not seeded with login cookie: %s %v", raw, e)
	}
	// ...but writes inside C must not leak back to the shared jar.
	if _, e := svc.evaluate(ctx, c, "document.cookie='yb_login=hijacked;path=/';document.cookie"); e != nil {
		t.Fatal(e)
	}
	raw, e = svc.evaluate(ctx, b, "document.cookie")
	if e != nil || strings.Contains(string(raw), "hijacked") {
		t.Fatalf("isolated write leaked into shared jar: %s %v", raw, e)
	}

	// Takeover: agent blocked with stable code, owner still works, resume reopens.
	if e := svc.takeover(ctx, a); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.snapshot(ctx, a, "agent", 1000); e == nil || !strings.Contains(e.Error(), "YB_BROWSER_USER_IN_CONTROL") {
		t.Fatalf("agent snapshot during takeover must be rejected, got %v", e)
	}
	if _, e := svc.act(ctx, a, "agent", browserAct{Kind: "click", Ref: goRef}); e == nil {
		t.Fatal("agent click during takeover must be rejected")
	}
	if _, e := svc.snapshot(ctx, a, "user", 1000); e != nil {
		t.Fatalf("owner snapshot during takeover must work: %v", e)
	}
	if e := svc.resume(a); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.snapshot(ctx, a, "agent", 1000); e != nil {
		t.Fatalf("agent snapshot after resume must work: %v", e)
	}

	// MCP surface (agent actor) drives the same loop.
	v, handled, e := svc.callTool("yanban_browser_snapshot", json.RawMessage(`{"space_id":"`+a.ID+`"}`))
	if !handled {
		t.Fatal("browser MCP tool not handled")
	}
	if e != nil {
		t.Fatal(e)
	}
	if s, ok := v.(*browserSnapshot); !ok || !strings.Contains(s.Content, "搜索") {
		t.Fatalf("MCP snapshot unexpected: %#v", v)
	}

	// Stop: tabs closed, further calls rejected.
	if e := svc.stopSpace(ctx, a); e != nil {
		t.Fatal(e)
	}
	if _, e := svc.snapshot(ctx, a, "agent", 1000); e == nil || !strings.Contains(e.Error(), "YB_BROWSER_SPACE_STOPPED") {
		t.Fatalf("stopped space must reject, got %v", e)
	}
	// Panel HTTP surface (owner actor) drives the same service.
	panel := httptest.NewServer(svc.middleware(http.NotFoundHandler()))
	defer panel.Close()
	post := func(body string) map[string]any {
		resp, e := http.Post(panel.URL+"/migration/browser", "application/json", strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		var out map[string]any
		if e := json.NewDecoder(resp.Body).Decode(&out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	created := post(`{"action":"create_space","name":"面板Space","url":"` + srv.URL + `"}`)
	if created["ok"] != true || created["space_id"] == "" {
		t.Fatalf("panel create_space failed: %v", created)
	}
	snapOut := post(`{"action":"snapshot","space_id":"` + created["space_id"].(string) + `"}`)
	snapJSON, _ := json.Marshal(snapOut)
	if !strings.Contains(string(snapJSON), "搜索") {
		t.Fatalf("panel snapshot missing content: %s", snapJSON)
	}
	taken := post(`{"action":"takeover","space_id":"` + created["space_id"].(string) + `"}`)
	if taken["ok"] != true {
		t.Fatalf("panel takeover failed: %v", taken)
	}
	if _, e := svc.snapshot(ctx, mustSpace(t, svc, created["space_id"].(string)), "agent", 1000); e == nil {
		t.Fatal("agent must be blocked after panel takeover")
	}

	spaces := svc.listSpaces(ctx)
	if len(spaces) != 4 {
		t.Fatalf("want 4 spaces listed, got %d", len(spaces))
	}
}

func mustSpace(t *testing.T, svc *browserService, id string) *browserSpace {
	t.Helper()
	sp, e := svc.space(id)
	if e != nil {
		t.Fatal(e)
	}
	return sp
}
