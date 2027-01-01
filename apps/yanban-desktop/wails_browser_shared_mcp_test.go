package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBrowserMCPSharedSpaceDefaults(t *testing.T) {
	exe := os.Getenv("YANBAN_TEST_CHROME")
	if exe == "" {
		t.Skip("set YANBAN_TEST_CHROME to run real-browser acceptance")
	}
	t.Setenv("YANBAN_BROWSER_EXE", exe)
	t.Setenv("YANBAN_BROWSER_HEADLESS", "1")
	t.Setenv("YANBAN_BROWSER_NO_SANDBOX", "1")

	page := `<!doctype html><title>研伴共享浏览器</title><h1>共享页</h1><button id="go">搜索</button>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	svc := newBrowserService(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	defer svc.shutdown(ctx)

	v1, handled, e := svc.callTool("yanban_browser_create_space", json.RawMessage(`{"url":"`+srv.URL+`"}`))
	if !handled || e != nil {
		t.Fatalf("create_space: handled=%v err=%v", handled, e)
	}
	m1 := v1.(map[string]any)
	if m1["shared"] != true || m1["isolated"] != false || m1["name"] != browserSharedSpaceName {
		t.Fatalf("create_space should reuse the shared space: %#v", m1)
	}
	v2, _, e := svc.callTool("yanban_browser_create_space", json.RawMessage(`{"url":"`+srv.URL+`","isolated":true}`))
	if e != nil || v2.(map[string]any)["space_id"] != m1["space_id"] {
		t.Fatalf("second create_space must reuse shared space: %#v err=%v", v2, e)
	}

	snap, _, e := svc.callTool("yanban_browser_snapshot", json.RawMessage(`{}`))
	if e != nil {
		t.Fatalf("snapshot without space_id: %v", e)
	}
	if s, ok := snap.(*browserSnapshot); !ok || !strings.Contains(s.Content, "搜索") {
		t.Fatalf("snapshot content missing: %#v", snap)
	}
	v3, _, e := svc.callTool("yanban_browser_navigate", json.RawMessage(`{"url":"`+srv.URL+`"}`))
	if e != nil {
		t.Fatalf("navigate without space_id: %v", e)
	}
	if s, ok := v3.(*browserSnapshot); !ok || !strings.Contains(s.Content, "共享页") {
		t.Fatalf("navigate snapshot unexpected: %#v", v3)
	}

	sp, e := svc.sharedSpace(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if e := svc.takeover(ctx, sp); e != nil {
		t.Fatal(e)
	}
	if sp.State != "user-control" {
		t.Fatalf("takeover state=%s", sp.State)
	}
	snap2, _, e := svc.callTool("yanban_browser_snapshot", json.RawMessage(`{"space_id":"`+sp.ID+`"}`))
	if e != nil {
		t.Fatalf("shared space MCP call should auto resume after owner takeover: %v", e)
	}
	if s, ok := snap2.(*browserSnapshot); !ok || !strings.Contains(s.Content, "搜索") {
		t.Fatalf("post-takeover snapshot unexpected: %#v", snap2)
	}
	if sp.State != "agent" {
		t.Fatalf("shared space should be resumed to agent, got %s", sp.State)
	}

	spaces := svc.listSpaces(ctx)
	count := 0
	for _, row := range spaces {
		if row["name"] == browserSharedSpaceName && row["isolated"] == false {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("want exactly 1 shared space, got %d: %#v", count, spaces)
	}
	// MCP stop_space with omitted space_id targets the shared space's lookup; list still sees it.
	if _, _, e := svc.callTool("yanban_browser_new_tab", json.RawMessage(`{"url":"`+srv.URL+`"}`)); e != nil {
		t.Fatalf("new_tab without space_id: %v", e)
	}
}
