package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func batch6ConfigureConnector(t *testing.T, s *connectorStore, id string, values map[string]string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": "configure", "id": id, "values": values})
	w := connectorCall(t, s, string(raw))
	if w.Code != 200 {
		t.Fatalf("configure %s: code=%d body=%s", id, w.Code, w.Body.String())
	}
	enableFixtureConnector(t, s, id)
}

func TestBatch6GitHubRateLimitMapping(t *testing.T) {
	const token = "ghp_SECRET_RATE_LIMIT_TOKEN_987654"
	fixedNow := time.Unix(1_800_000_000, 0).UTC()
	var mu sync.Mutex
	mode := "403reset"
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		cur := mode
		mu.Unlock()
		if r.URL.Path != "/user" {
			http.NotFound(w, r)
			return
		}
		switch cur {
		case "403reset":
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", fixedNow.Add(120*time.Second).Unix()))
			w.WriteHeader(403)
			fmt.Fprintf(w, `{"message":"API rate limit exceeded for %s"}`, token)
		case "429retry":
			w.Header().Set("Retry-After", "7")
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprintf("%d", fixedNow.Add(60*time.Second).Unix()))
			w.WriteHeader(429)
			fmt.Fprintf(w, `{"message":"secondary rate limit token=%s"}`, token)
		case "429date":
			w.Header().Set("Retry-After", fixedNow.Add(45*time.Second).Format(http.TimeFormat))
			w.WriteHeader(429)
			fmt.Fprint(w, `{"message":"secondary rate limit"}`)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: srv.Client(), githubAPIBase: srv.URL, now: func() time.Time { return fixedNow },
	}
	batch6ConfigureConnector(t, s, "github", map[string]string{"token": token})

	run := func(m string) (map[string]any, string) {
		t.Helper()
		mu.Lock()
		mode = m
		hits = 0
		mu.Unlock()
		out, e := s.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
		if e != nil {
			t.Fatalf("executeTool %s: %v", m, e)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), token) {
			t.Fatalf("token leaked in rate limit response")
		}
		mu.Lock()
		h := hits
		mu.Unlock()
		if h != 1 {
			t.Fatalf("rate limit must not auto-retry: mode=%s hits=%d", m, h)
		}
		return out, string(raw)
	}

	out, raw := run("403reset")
	if out["status"] != "rate_limited" || out["reason"] != "github_rate_limited" || out["executed"] != false ||
		out["rate_limited"] != true || out["http_status"] != 403 ||
		out["retry_after_seconds"] != 120 || out["reset"] != fixedNow.Add(120*time.Second).Format(time.RFC3339) ||
		out["reset_unix"] != fixedNow.Add(120*time.Second).Unix() || !strings.Contains(raw, "next_step") {
		t.Fatalf("403 rate limit mapping wrong: %s", raw)
	}
	out, raw = run("429retry")
	if out["status"] != "rate_limited" || out["reason"] != "github_rate_limited" || out["retry_after_seconds"] != 7 ||
		out["reset"] != fixedNow.Add(60*time.Second).Format(time.RFC3339) || out["http_status"] != 429 || out["executed"] != false {
		t.Fatalf("429 Retry-After mapping wrong: %s", raw)
	}
	out, raw = run("429date")
	ra, _ := out["retry_after_seconds"].(int)
	if out["status"] != "rate_limited" || ra < 44 || ra > 46 {
		t.Fatalf("429 HTTP-date Retry-After parse wrong: %s", raw)
	}
	t.Logf("github_rate_limit_403_reset=120 github_429_retry_after=7 github_429_date=%v", ra)
}

func TestBatch6GitHubPaginationAndCap(t *testing.T) {
	const token = "ghp_SECRET_PAGINATION_TOKEN_123456"
	var mu sync.Mutex
	lastQuery := ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastQuery = r.URL.RawQuery
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/repos":
			perPage := r.URL.Query().Get("per_page")
			page := r.URL.Query().Get("page")
			if perPage == "100" {
				items := make([]map[string]any, 150)
				for i := range items {
					items[i] = map[string]any{"id": i + 1, "name": fmt.Sprintf("repo-%d", i+1)}
				}
				_ = json.NewEncoder(w).Encode(items)
				return
			}
			if page == "1" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/user/repos?per_page=%s&page=2>; rel="next", <%s/user/repos?per_page=%s&page=5>; rel="last"`, "https://api.github.com", perPage, "https://api.github.com", perPage))
				fmt.Fprint(w, `[{"id":1,"name":"repo-a"},{"id":2,"name":"repo-b"}]`)
				return
			}
			if page == "2" {
				fmt.Fprint(w, `[{"id":3,"name":"repo-c"}]`)
				return
			}
			fmt.Fprint(w, `[]`)
		case "/repos/o/r/issues":
			if r.URL.Query().Get("state") != "all" || r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "2" {
				w.WriteHeader(400)
				fmt.Fprintf(w, `{"message":"bad query %s"}`, r.URL.RawQuery)
				return
			}
			w.Header().Set("Link", `<https://api.github.com/repos/o/r/issues?state=all&per_page=2&page=3>; rel="next"`)
			fmt.Fprint(w, `[{"number":11},{"number":12}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: srv.Client(), githubAPIBase: srv.URL,
	}
	batch6ConfigureConnector(t, s, "github", map[string]string{"token": token})
	exec := func(tool, args string) map[string]any {
		t.Helper()
		out, e := s.executeTool(context.Background(), "github", tool, json.RawMessage(args))
		if e != nil {
			t.Fatalf("%s: %v", tool, e)
		}
		if out["status"] != "executed" || out["executed"] != true {
			t.Fatalf("%s not executed: %v", tool, out)
		}
		res, _ := out["result"].(map[string]any)
		return res
	}
	p1 := exec("list_repos", `{"per_page":2,"page":1}`)
	items1, _ := p1["data"].([]any)
	if len(items1) != 2 || p1["has_more"] != true || p1["next_page"] != 2 || p1["page"] != 1 || p1["per_page"] != 2 {
		t.Fatalf("page1 pagination wrong: %v", p1)
	}
	pag, _ := p1["pagination"].(map[string]any)
	if pag["has_more"] != true || pag["next_page"] != 2 || pag["source"] != "link_header" {
		t.Fatalf("page1 pagination meta wrong: %v", p1["pagination"])
	}
	p2 := exec("list_repos", `{"per_page":2,"page":2}`)
	items2, _ := p2["data"].([]any)
	if len(items2) != 1 || p2["has_more"] != false || p2["next_page"] != nil {
		t.Fatalf("page2 pagination wrong: %v", p2)
	}
	if id := items2[0].(map[string]any)["id"]; id != float64(3) {
		t.Fatalf("page2 item wrong: %v", items2)
	}
	// 两页拼接 = 3 条
	if len(items1)+len(items2) != 3 {
		t.Fatalf("two page concat count wrong")
	}
	// 单页上限封顶：per_page=9999 被限制到 100；上游返回 150 条也截断到 100 并标 has_more
	capped := exec("list_repos", `{"per_page":9999,"page":1}`)
	capItems, _ := capped["data"].([]any)
	mu.Lock()
	q := lastQuery
	mu.Unlock()
	if !strings.Contains(q, "per_page=100") || len(capItems) != 100 || capped["per_page"] != 100 || capped["has_more"] != true || capped["next_page"] != 2 {
		t.Fatalf("page cap wrong: query=%s len=%d result=%v", q, len(capItems), capped)
	}
	// list_issues 支持 page，并解析 Link 的 next page
	issues := exec("list_issues", `{"owner":"o","repo":"r","state":"all","per_page":2,"page":2}`)
	if issues["has_more"] != true || issues["next_page"] != 3 || issues["page"] != 2 {
		t.Fatalf("list_issues pagination wrong: %v", issues)
	}
	t.Logf("github_pagination_page1_next=2 page2_has_more=false cap_items=100 list_issues_next=3")
}

func TestBatch6TencentDocsRateBusyAndPagination(t *testing.T) {
	const token = "td_SECRET_RATE_TOKEN_4444"
	var mu sync.Mutex
	mode := "rate"
	queries := []string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		cur := mode
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		if r.URL.Path != "/openapi/drive/v2/folders" {
			http.NotFound(w, r)
			return
		}
		switch cur {
		case "rate":
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(429)
			fmt.Fprintf(w, `{"ret":400007,"msg":"requests over limit token=%s"}`, token)
		case "busy":
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(503)
			fmt.Fprint(w, `{"ret":400009,"msg":"service unavailable"}`)
		case "page":
			start := r.URL.Query().Get("start")
			limit := r.URL.Query().Get("limit")
			if start == "2" {
				fmt.Fprint(w, `{"ret":0,"data":{"next":0,"list":[{"ID":"c"}]}}`)
				return
			}
			if limit == "100" {
				items := make([]map[string]any, 120)
				for i := range items {
					items[i] = map[string]any{"ID": fmt.Sprintf("x-%d", i)}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0, "data": map[string]any{"next": 0, "list": items}})
				return
			}
			fmt.Fprint(w, `{"ret":0,"data":{"next":2,"list":[{"ID":"a"},{"ID":"b"},{"ID":"c"}]}}`)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: srv.Client(), tencentDocsAPIBase: srv.URL,
	}
	batch6ConfigureConnector(t, s, "tencent-docs", map[string]string{"app_id": "app-r", "open_id": "open-r", "access_token": token})

	call := func(m, args string) (map[string]any, string) {
		t.Helper()
		mu.Lock()
		mode = m
		mu.Unlock()
		out, e := s.executeTool(context.Background(), "tencent-docs", "list_docs", json.RawMessage(args))
		if e != nil {
			t.Fatalf("tencent list_docs: %v", e)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), token) {
			t.Fatalf("tencent token leaked: %s", raw)
		}
		return out, string(raw)
	}
	out, raw := call("rate", `{"start":0,"limit":2}`)
	if out["status"] != "rate_limited" || out["reason"] != "tencent_docs_rate_limited" || out["executed"] != false ||
		out["rate_limited"] != true || out["retry_after_seconds"] != 10 || out["http_status"] != 429 ||
		out["upstream_ret"] != 400007 || !strings.Contains(raw, "next_step") {
		t.Fatalf("tencent rate limit mapping wrong: %s", raw)
	}
	out, raw = call("busy", `{"start":0,"limit":2}`)
	if out["status"] != "upstream_busy" || out["reason"] != "tencent_docs_upstream_busy" || out["executed"] != false ||
		out["upstream_busy"] != true || out["retry_after_seconds"] != 3 || out["http_status"] != 503 || out["upstream_ret"] != 400009 {
		t.Fatalf("tencent busy mapping wrong: %s", raw)
	}
	tencentListItems := func(res map[string]any) []any {
		top, _ := res["data"].(map[string]any)
		inner := top
		if x, ok := top["data"].(map[string]any); ok {
			inner = x
		}
		list, _ := inner["list"].([]any)
		return list
	}
	// 分页：第一页 get item 截断到 limit=2，next=2 -> has_more/next_page/next_start
	out, raw = call("page", `{"start":0,"limit":2}`)
	res, _ := out["result"].(map[string]any)
	list := tencentListItems(res)
	if out["status"] != "executed" || len(list) != 2 || res["has_more"] != true || res["next_page"] != 2 || res["next_start"] != 2 {
		t.Fatalf("tencent page1 pagination wrong: %s", raw)
	}
	// 第二页 next=0 -> has_more=false
	out, raw = call("page", `{"start":2,"limit":2}`)
	res, _ = out["result"].(map[string]any)
	if res["has_more"] != false || res["next_page"] != nil || res["item_count"] != 1 {
		t.Fatalf("tencent page2 pagination wrong: %s", raw)
	}
	// 单页上限：limit=9999 被封顶 100，上游返回 120 条截断到 100 并标 has_more
	out, raw = call("page", `{"start":10,"limit":9999}`)
	res, _ = out["result"].(map[string]any)
	list = tencentListItems(res)
	mu.Lock()
	qs := append([]string{}, queries...)
	mu.Unlock()
	if len(list) != 100 || res["limit"] != 100 || res["has_more"] != true || res["next_start"] != 110 {
		t.Fatalf("tencent page cap wrong: %s queries=%v", raw, qs)
	}
	lastQ := qs[len(qs)-1]
	if !strings.Contains(lastQ, "limit=100") || !strings.Contains(lastQ, "start=10") {
		t.Fatalf("tencent capped query wrong: %s", lastQ)
	}
	t.Logf("tencent_rate_retry_after=10 busy_retry_after=3 pagination_next=2 cap_items=100")
}
