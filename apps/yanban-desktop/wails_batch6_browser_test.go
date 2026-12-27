package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

func testEncodeCharset(t *testing.T, charset string, s string) []byte {
	t.Helper()
	var enc transform.Transformer
	if charset == "GBK" {
		enc = simplifiedchinese.GBK.NewEncoder()
	} else {
		enc = simplifiedchinese.GB18030.NewEncoder()
	}
	out, _, e := transform.Bytes(enc, []byte(s))
	if e != nil {
		t.Fatalf("encode %s: %v", charset, e)
	}
	return out
}

func TestBatch6BrowserGBKGB18030Decode(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	gbkHTML := `<!doctype html><html><head><title>中文标题 GBK</title></head><body><article><p>这是GBK编码的中文正文，包含数字123和标点。</p></article></body></html>`
	metaHTML := `<!doctype html><html><head><meta charset="gbk"><title>Meta声明标题</title></head><body><article><p>通过meta声明的GBK页面中文正文。</p></article></body></html>`
	gb18030HTML := `<!doctype html><html><head><title>GB18030嗅探标题</title></head><body><article><p>这是GB18030自动嗅探的中文页面正文。</p></article></body></html>`
	headerPriorityHTML := `<!doctype html><html><head><meta charset="gbk"><title>HTTP头优先标题</title></head><body><article><p>HTTP头声明UTF8优先于meta的中文正文。</p></article></body></html>`
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gbk-header":
			w.Header().Set("Content-Type", "text/html; charset=gbk")
			_, _ = w.Write(testEncodeCharset(t, "GBK", gbkHTML))
		case "/gbk-meta":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(testEncodeCharset(t, "GBK", metaHTML))
		case "/gb18030-sniff":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(testEncodeCharset(t, "GB18030", gb18030HTML))
		case "/header-utf8-meta-gbk":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(headerPriorityHTML))
		case "/bad-gbk":
			w.Header().Set("Content-Type", "text/html; charset=gbk")
			_, _ = w.Write(append(append([]byte("<html><body><p>"), 0xFF), []byte("</p></body></html>")...))
		case "/shift-jis":
			w.Header().Set("Content-Type", "text/html; charset=shift_jis")
			_, _ = w.Write([]byte("<html><body>test</body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	eco, _, _, _, _, _ := newTestEcosystem(t)
	eco.browser = &browserBackend{client: srv.Client(), bingURL: srv.URL + "/search", timeout: 5 * time.Second}

	read := func(path string) map[string]any {
		t.Helper()
		return mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + path}))
	}
	// 1) HTTP 头 charset=gbk
	p := read("/gbk-header")
	if p["charset"] != "GBK" || p["title"] != "中文标题 GBK" || !strings.Contains(fmt.Sprint(p["text"]), "这是GBK编码的中文正文") || strings.ContainsRune(fmt.Sprint(p["text"]), '\uFFFD') {
		t.Fatalf("gbk header decode wrong: %v", p)
	}
	// 2) 无 HTTP charset，<meta charset=gbk>
	p = read("/gbk-meta")
	if p["charset"] != "GBK" || p["title"] != "Meta声明标题" || !strings.Contains(fmt.Sprint(p["text"]), "通过meta声明的GBK页面中文正文") {
		t.Fatalf("gbk meta decode wrong: %v", p)
	}
	// 3) 无 header/meta，内容嗅探 GB18030
	p = read("/gb18030-sniff")
	if p["charset"] != "GB18030" || p["title"] != "GB18030嗅探标题" || !strings.Contains(fmt.Sprint(p["text"]), "GB18030自动嗅探的中文页面正文") {
		t.Fatalf("gb18030 sniff decode wrong: %v", p)
	}
	// 4) 优先级：HTTP 头 > meta；头声明 UTF-8，meta 声明 gbk，按 UTF-8 正确解析
	p = read("/header-utf8-meta-gbk")
	if p["charset"] != "UTF-8" || p["title"] != "HTTP头优先标题" || !strings.Contains(fmt.Sprint(p["text"]), "HTTP头声明UTF8优先于meta") {
		t.Fatalf("charset priority wrong: %v", p)
	}
	// 5) 非法 GBK 字节：拒绝返回乱码替换符，不装成功
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/bad-gbk"})); e == nil || !strings.Contains(e.Error(), "乱码") && !strings.Contains(e.Error(), "U+FFFD") && !strings.Contains(e.Error(), "转码失败") {
		t.Fatalf("invalid gbk bytes should be rejected: %v", e)
	}
	// 6) 不支持的编码明确报错
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/shift-jis"})); e == nil || !strings.Contains(e.Error(), "不支持") {
		t.Fatalf("unsupported charset should error explicitly: %v", e)
	}
	t.Logf("gbk_header_title=%q gb18030_title=%q", "中文标题 GBK", "GB18030嗅探标题")
}

type batch6RoundTripFunc func(*http.Request) (*http.Response, error)

func (f batch6RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBatch6BrowserSSRFAndRedirectPolicy(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	eco, _, _, _, _, _ := newTestEcosystem(t)

	// 1) 默认拒绝回环（即使本机有 HTTP 服务，未显式允许前不会发起请求）
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<html><body>本机回环页面</body></html>")
	}))
	defer localSrv.Close()
	eco.browser = &browserBackend{client: localSrv.Client(), bingURL: localSrv.URL + "/search", timeout: 2 * time.Second}
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": localSrv.URL + "/page"})); e == nil || !strings.Contains(e.Error(), "回环") || !strings.Contains(e.Error(), "YANBAN_BROWSER_ALLOW_LOCAL") {
		t.Fatalf("loopback should be blocked by default: %v", e)
	}
	if _, e := ecoAction(t, eco, "browser_search", `{"query":"test"}`); e == nil || !strings.Contains(e.Error(), "安全策略") && !strings.Contains(e.Error(), "SSRF") && !strings.Contains(e.Error(), "回环") {
		t.Fatalf("browser_search loopback should be blocked by default: %v", e)
	}
	// HTTP 路由错误契约：结构化 error_code（ssrf_blocked）且状态 403。
	h := eco.middleware(http.NotFoundHandler())
	req := httptest.NewRequest("POST", "/migration/browser", bytes.NewBufferString(mustJSONString(map[string]any{"action": "read_page", "url": localSrv.URL + "/page"})))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"error_code":"ssrf_blocked"`) || !strings.Contains(rec.Body.String(), "YANBAN_BROWSER_ALLOW_LOCAL") {
		t.Fatalf("browser HTTP route SSRF error contract wrong: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2) 云元数据/link-local/内网地址始终拒绝（即使 YANBAN_BROWSER_ALLOW_LOCAL=1 也不放行元数据）
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	for _, raw := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
	} {
		if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": raw})); e == nil || !strings.Contains(e.Error(), "SSRF") && !strings.Contains(e.Error(), "元数据") && !strings.Contains(e.Error(), "CGNAT") {
			t.Fatalf("metadata %s should be blocked: %v", raw, e)
		}
	}
	for _, raw := range []string{"http://10.0.0.1/", "http://192.168.1.10/admin", "http://172.16.0.5/"} {
		if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": raw})); e == nil || !strings.Contains(e.Error(), "SSRF") && !strings.Contains(e.Error(), "内网") {
			t.Fatalf("private %s should be blocked: %v", raw, e)
		}
	}

	// 3) 公共地址重定向到 127.0.0.1：逐跳校验 Location 拒绝（无实际网络，使用自定义 RoundTripper）
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	rtLoop := batch6RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 302,
			Status:     "302 Found",
			Header:     http.Header{"Location": []string{"http://127.0.0.1:12345/secret"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	eco.browser = &browserBackend{client: &http.Client{Transport: rtLoop, Timeout: 2 * time.Second}, bingURL: "http://93.184.216.34/search"}
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": "http://93.184.216.34/start"})); e == nil || !strings.Contains(e.Error(), "重定向") || !strings.Contains(e.Error(), "拒绝") || !strings.Contains(e.Error(), "回环") {
		t.Fatalf("redirect to 127.0.0.1 should be rejected: %v", e)
	}
	if _, e := ecoAction(t, eco, "browser_search", `{"query":"test"}`); e == nil || !strings.Contains(e.Error(), "重定向") || !strings.Contains(e.Error(), "拒绝") {
		t.Fatalf("browser_search redirect to loopback should be rejected: %v", e)
	}
	// 重定向到元数据地址：拒绝
	rtMeta := batch6RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 302,
			Status:     "302 Found",
			Header:     http.Header{"Location": []string{"http://169.254.169.254/latest/meta-data/"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	eco.browser = &browserBackend{client: &http.Client{Transport: rtMeta, Timeout: 2 * time.Second}, bingURL: "http://93.184.216.34/search"}
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": "http://93.184.216.34/start"})); e == nil || !strings.Contains(e.Error(), "拒绝") || !strings.Contains(e.Error(), "元数据") && !strings.Contains(e.Error(), "SSRF") {
		t.Fatalf("redirect to metadata should be rejected: %v", e)
	}

	// 4) 正常重定向链（≤5 跳）成功；6 跳报错；同时验证 userinfo 被剥离。
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	var sawUserInfo bool
	chainSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.User != nil || r.Header.Get("Authorization") != "" {
			sawUserInfo = true
		}
		var hops, idx int
		if _, e := fmt.Sscanf(r.URL.Path, "/hop/%d/%d", &hops, &idx); e == nil {
			if idx < hops {
				http.Redirect(w, r, fmt.Sprintf("/hop/%d/%d", hops, idx+1), http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<html><head><title>链路终点 %d</title></head><body><article><p>重定向链成功到达终点，跳数=%d。</p></article></body></html>", hops, hops)
			return
		}
		if r.URL.Path == "/page" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<html><head><title>剥离凭据页面</title></head><body><article><p>URL userinfo 已被剥离。</p></article></body></html>")
			return
		}
		http.NotFound(w, r)
	}))
	defer chainSrv.Close()
	eco.browser = &browserBackend{client: chainSrv.Client(), bingURL: chainSrv.URL + "/search", timeout: 5 * time.Second}
	okPage := mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": chainSrv.URL + "/hop/5/0"}))
	if !strings.Contains(fmt.Sprint(okPage["text"]), "跳数=5") || !strings.Contains(fmt.Sprint(okPage["final_url"]), "/hop/5/5") || okPage["title"] != "链路终点 5" {
		t.Fatalf("5-hop redirect chain should succeed: %v", okPage)
	}
	if _, e := ecoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": chainSrv.URL + "/hop/6/0"})); e == nil || !strings.Contains(e.Error(), "上限") && !strings.Contains(e.Error(), "重定向") {
		t.Fatalf("6-hop redirect chain should fail: %v", e)
	}
	// URL 含 userinfo：剥离后请求，Server 不应收到 userinfo/Authorization
	userURL := strings.Replace(chainSrv.URL, "https://", "https://alice:secret@", 1) + "/page"
	up := mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": userURL}))
	if sawUserInfo {
		t.Fatalf("userinfo not stripped before request")
	}
	if strings.Contains(fmt.Sprint(up["url"]), "alice") || strings.Contains(fmt.Sprint(up["url"]), "secret") || strings.Contains(fmt.Sprint(up["final_url"]), "alice") {
		t.Fatalf("response URL leaked userinfo: %v", up)
	}
	if !strings.Contains(fmt.Sprint(up["text"]), "userinfo 已被剥离") {
		t.Fatalf("userinfo page read failed: %v", up)
	}
	t.Logf("redirect_5_hops_ok=true redirect_6_rejected=true userinfo_stripped=true")
}
