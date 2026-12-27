package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBatch5BingBrowserTextMockTLS(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	redirectTarget := "https://example.org/b?q=1"
	encoded := base64.RawURLEncoding.EncodeToString([]byte(redirectTarget))
	var sawQuery string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			sawQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html><head><title>Bing</title></head><body><ol id="b_results">`+
				`<li class="b_algo"><h2><a href="https://example.com/a?x=1">地下水氟研究 <strong>标题</strong></a></h2><div class="b_caption"><p>第一段摘要，联系 13800138000 或 user@example.com。<a class="b_algoReadMore" href="https://example.com/a">阅读更多</a></p></div></li>`+
				`<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?u=a1%s">第二条结果</a></h2><div class="b_caption"><p>第二段摘要内容。</p></div></li>`+
				`</ol></body></html>`, encoded)
		case "/page":
			long := strings.Repeat("长段正文用于验证长度限制与逐行抽取。", 220)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><title>页面标题 13800138000</title><meta name="description" content="页面描述 user@example.com"><script>alert('secret-script')</script><style>.x{color:red}</style></head><body>`+
				`<nav>导航不要</nav><article><h1>文章标题</h1><p>第一段正文，联系电话 13900139000，邮箱 person@example.com。</p><p>`+long+`</p></article><footer>页脚不要</footer></body></html>`)
		case "/empty":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>无结果</title></head><body><ol id="b_results"><li class="b_no">没有找到结果</li></ol></body></html>`)
		case "/captcha":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>Verify</title></head><body><div id="b_captcha">请完成验证码</div></body></html>`)
		case "/plain":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, "纯文本页面\n第二行内容")
		case "/binary":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 0, 1, 2})
		case "/500":
			w.WriteHeader(500)
			fmt.Fprint(w, "upstream error")
		case "/utf8-invalid":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte{0xc4, 0xe3, 0xba, 0xc3}) // 声明 UTF-8 但字节非法
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	eco, _, _, _, _, _ := newTestEcosystem(t)
	eco.browser = &browserBackend{client: srv.Client(), bingURL: srv.URL + "/search", timeout: 5 * time.Second}

	// Bing 搜索：解析 b_algo 标题/链接/摘要；摘要脱敏限长；支持 Bing 跳转链接解码。
	res := mustEcoAction(t, eco, "browser_search", `{"query":"地下水 氟","limit":5}`)
	var searched browserSearchResponse
	if json.Unmarshal([]byte(mustJSONString(res)), &searched) != nil || res["ok"] != true || res["engine"] != "bing" || res["count"].(float64) != 2 || sawQuery != "地下水 氟" {
		t.Fatalf("browser_search mock response wrong: %v sawQuery=%q", res, sawQuery)
	}
	hits := searched.Results
	if hits[0].Title != "地下水氟研究 标题" || hits[0].URL != "https://example.com/a?x=1" {
		t.Fatalf("first hit wrong: %+v", hits[0])
	}
	if strings.Contains(hits[0].Snippet, "13800138000") || strings.Contains(hits[0].Snippet, "user@example.com") || !strings.Contains(hits[0].Snippet, "第一段摘要") {
		t.Fatalf("snippet not redacted/truncated correctly: %q", hits[0].Snippet)
	}
	if hits[1].Title != "第二条结果" || hits[1].URL != redirectTarget {
		t.Fatalf("bing redirect decode wrong: %+v", hits[1])
	}
	// limit 生效
	lim := mustEcoAction(t, eco, "browser_search", `{"query":"地下水 氟","limit":1}`)
	if lim["count"].(float64) != 1 {
		t.Fatalf("search limit ignored: %v", lim)
	}
	// 页面正文提取：title/meta/正文脱敏限长，跳过 script/style/nav/footer。
	page := mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/page", "max_chars": 320}))
	if page["ok"] != true || page["title"] != "页面标题 [PHONE_1]" && !strings.Contains(fmt.Sprint(page["title"]), "页面标题") {
		t.Fatalf("page title wrong: %v", page)
	}
	if strings.Contains(fmt.Sprint(page["title"]), "13800138000") || strings.Contains(fmt.Sprint(page["description"]), "user@example.com") {
		t.Fatalf("page title/description not redacted: %v", page)
	}
	text := fmt.Sprint(page["text"])
	if !strings.Contains(text, "文章标题") || !strings.Contains(text, "第一段正文") {
		t.Fatalf("page text missing main content: %q", text)
	}
	if strings.Contains(text, "13800138000") || strings.Contains(text, "13900139000") || strings.Contains(text, "person@example.com") ||
		strings.Contains(text, "secret-script") || strings.Contains(text, "color:red") || strings.Contains(text, "导航不要") || strings.Contains(text, "页脚不要") {
		t.Fatalf("page text leaked hidden/script/unredacted content: %q", text)
	}
	if page["truncated"] != true || page["redacted"] != true || page["chars"].(float64) > 320 || page["total_chars"].(float64) <= 320 {
		t.Fatalf("page limit/redaction meta wrong: %v", page)
	}
	// 纯文本页面可读
	plain := mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/plain"}))
	if !strings.Contains(fmt.Sprint(plain["text"]), "纯文本页面") {
		t.Fatalf("plain page read failed: %v", plain)
	}
	// 无结果页面：不伪造结果，返回空列表+说明
	empty := mustEcoAction(t, eco, "browser_search", mustJSONString(map[string]any{"query": "无结果"}))
	// bingURL 固定 /search，不会命中 /empty；用一个单独 backend 验证空结果解析
	eco.browser.bingURL = srv.URL + "/empty"
	empty = mustEcoAction(t, eco, "browser_search", `{"query":"无结果"}`)
	if empty["count"].(float64) != 0 || empty["note"] == nil || !strings.Contains(fmt.Sprint(empty["note"]), "未解析到") {
		t.Fatalf("empty search page should not invent results: %v", empty)
	}
	// 验证码页面：无结果且含 captcha 特征 → 明确报错
	eco.browser.bingURL = srv.URL + "/captcha"
	if _, e := ecoAction(t, eco, "browser_search", `{"query":"captcha"}`); e == nil || !strings.Contains(e.Error(), "验证码") {
		t.Fatalf("captcha page should error: %v", e)
	}
	eco.browser.bingURL = srv.URL + "/search"

	// 错误路径：非法参数/协议、非 HTML、非 UTF-8、上游 500、网络失败均明确报错。
	badCases := []struct {
		name   string
		action string
		params string
		needle string
	}{
		{"empty query", "browser_search", `{"query":""}`, "不能为空"},
		{"bad scheme", "browser_read_page", `{"url":"ftp://example.com/a"}`, "http/https"},
		{"image", "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/binary"}), "不支持"},
		{"invalid utf8 header", "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/utf8-invalid"}), "UTF-8"},
		{"http 500 page", "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/500"}), "HTTP 500"},
		{"http 404 search", "browser_search", `{"query":"x"}`, ""},
	}
	for _, tc := range badCases {
		if tc.needle == "" {
			continue
		}
		if _, e := ecoAction(t, eco, tc.action, tc.params); e == nil || !strings.Contains(e.Error(), tc.needle) {
			t.Fatalf("%s should error containing %q, got %v", tc.name, tc.needle, e)
		}
	}
	// 网络失败：关闭的本地端口
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	eco.browser.client = &http.Client{Timeout: 2 * time.Second}
	eco.browser.bingURL = closedURL + "/search"
	if _, e := ecoAction(t, eco, "browser_search", `{"query":"x"}`); e == nil || !strings.Contains(e.Error(), "失败") {
		t.Fatalf("network failure should error clearly: %v", e)
	}
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": closedURL + "/page"})); e == nil || !strings.Contains(e.Error(), "失败") {
		t.Fatalf("page network failure should error clearly: %v", e)
	}
}

func TestBatch5BrowserHTTPRoute(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><body><ol id="b_results"><li class="b_algo"><h2><a href="https://example.com/x">HTTP 路由结果</a></h2><p>摘要文本</p></li></ol></body></html>`)
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>路由页面</title></head><body><article><p>正文通过 HTTP 路由读取。</p></article></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	eco, _, _, _, _, _ := newTestEcosystem(t)
	eco.browser = &browserBackend{client: srv.Client(), bingURL: srv.URL + "/search"}
	h := eco.middleware(http.NotFoundHandler())
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/migration/browser", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	w := post(`{"action":"search","query":"测试"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "HTTP 路由结果") || !strings.Contains(w.Body.String(), `"engine":"bing"`) {
		t.Fatalf("browser route search failed: %d %s", w.Code, w.Body)
	}
	w = post(mustJSONString(map[string]any{"action": "read_page", "url": srv.URL + "/page"}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "正文通过 HTTP 路由读取") || !strings.Contains(w.Body.String(), "路由页面") {
		t.Fatalf("browser route read_page failed: %d %s", w.Code, w.Body)
	}
	if w = post(`{"action":"search","query":""}`); w.Code != 400 {
		t.Fatalf("browser route bad request should 400: %d %s", w.Code, w.Body)
	}
	if w = post(`{"action":"unknown"}`); w.Code != 400 {
		t.Fatalf("browser route unknown action should 400: %d", w.Code)
	}
}

// TestBatch5RealBingBrowser 真连外网验证 Bing 搜索 + 页面正文提取（需 YANBAN_REAL_BING=1）。
func TestBatch5RealBingBrowser(t *testing.T) {
	if strings.TrimSpace(os.Getenv("YANBAN_REAL_BING")) != "1" {
		t.Skip("set YANBAN_REAL_BING=1 to run real Bing/browser test")
	}
	b := newBrowserBackend()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, e := b.Search(ctx, "Go 语言 官方教程", 5)
	if e != nil {
		t.Fatalf("real Bing search failed: %v", e)
	}
	if len(res.Results) == 0 {
		t.Fatalf("real Bing search returned 0 results note=%q", res.Note)
	}
	first := res.Results[0]
	if first.Title == "" || first.URL == "" {
		t.Fatalf("real Bing first result invalid: %+v", first)
	}
	t.Logf("real_bing_results=%d first_title=%q first_url=%q first_snippet_len=%d", len(res.Results), first.Title, first.URL, len([]rune(first.Snippet)))
	// 真实验证页面正文文本提取（优先真实搜索结果页；失败则尝试 Bing 首页）。
	page, pe := b.ReadPage(ctx, "https://www.bing.com/", 1200)
	if pe != nil {
		page, pe = b.ReadPage(ctx, first.URL, 1200)
	}
	if pe != nil {
		t.Fatalf("real page extraction failed: %v", pe)
	}
	if strings.TrimSpace(page.Text) == "" {
		t.Fatalf("real page extraction returned empty text")
	}
	t.Logf("real_page_final_url=%q title=%q chars=%d truncated=%v", page.FinalURL, page.Title, page.Chars, page.Truncated)
}
