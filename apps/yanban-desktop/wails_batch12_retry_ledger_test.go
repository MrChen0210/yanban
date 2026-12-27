package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBatch12BrowserAndUpdateCheckBoundedRetryLedger(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")

	newBrowser := func(t *testing.T, srv *httptest.Server, bingPath string) (*browserBackend, string) {
		dir := t.TempDir()
		bb := newBrowserBackend()
		bb.stateDir = dir
		bb.client = srv.Client()
		bb.bingURL = srv.URL + bingPath
		bb.retryBackoff = 10 * time.Millisecond
		return bb, dir
	}
	findLedger := func(t *testing.T, dir, tool string) callLedgerEntry {
		t.Helper()
		entries := batch11LedgerEntries(t, dir, "browser")
		for _, e := range entries {
			if e.Tool == tool {
				return e
			}
		}
		t.Fatalf("%s ledger entry missing: %+v", tool, entries)
		return callLedgerEntry{}
	}
	searchHTML := `<html><body><ol><li class="b_algo"><h2><a href="https://example.com/r">结果</a></h2><p>摘要</p></li></ol></body></html>`
	pageHTML := `<html><head><title>重试页面</title></head><body><article><p>正文内容足够长，用于重试后页面提取验证，中文说明完整。</p></article></body></html>`

	var flakyHits, alwaysHits, notFoundHits, pageHits int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flaky":
			if atomic.AddInt32(&flakyHits, 1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprint(w, "busy")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, searchHTML)
		case "/always503":
			atomic.AddInt32(&alwaysHits, 1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, "still busy")
		case "/notfound":
			atomic.AddInt32(&notFoundHits, 1)
			http.NotFound(w, r)
		case "/page-flaky":
			if atomic.AddInt32(&pageHits, 1) <= 1 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprint(w, "bad gateway")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, pageHTML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1) 先失败两次（503）后成功：Search 成功，账本 attempts=3/retries=2，与实际服务端命中 3 次一致。
	bb, dir := newBrowser(t, srv, "/flaky")
	res, err := bb.Search(context.Background(), "重试测试", 3)
	if err != nil || len(res.Results) == 0 {
		t.Fatalf("flaky browser search failed: res=%+v err=%v", res, err)
	}
	e := findLedger(t, dir, "browser_search")
	if e.Status != "success" || !e.Success || !e.UpstreamCalled || e.Attempts != 3 || e.Retries != 2 || atomic.LoadInt32(&flakyHits) != 3 {
		t.Fatalf("flaky search ledger wrong: entry=%+v server_hits=%d", e, flakyHits)
	}

	// 2) 一直 503：重试到上限 3 次后失败，账本 attempts=3/retries=2，服务端命中 3 次。
	bb2, dir2 := newBrowser(t, srv, "/always503")
	if _, err := bb2.Search(context.Background(), "持续失败", 3); err == nil {
		t.Fatal("always-503 search should fail")
	}
	e2 := findLedger(t, dir2, "browser_search")
	if e2.Status != "failed" || e2.Success || !e2.UpstreamCalled || e2.ErrorCode == "" || e2.Attempts != 3 || e2.Retries != 2 || atomic.LoadInt32(&alwaysHits) != 3 {
		t.Fatalf("always-503 ledger wrong: entry=%+v server_hits=%d", e2, alwaysHits)
	}

	// 3) 不可重试错误（404）：只请求 1 次，账本 attempts=1/retries=0。
	bb3, dir3 := newBrowser(t, srv, "/notfound")
	if _, err := bb3.Search(context.Background(), "不存在", 3); err == nil {
		t.Fatal("404 search should fail")
	}
	e3 := findLedger(t, dir3, "browser_search")
	if e3.Status != "failed" || !e3.UpstreamCalled || e3.Attempts != 1 || e3.Retries != 0 || atomic.LoadInt32(&notFoundHits) != 1 {
		t.Fatalf("404 ledger wrong: entry=%+v hits=%d", e3, notFoundHits)
	}

	// 4) ReadPage 先 502 后成功：attempts=2/retries=1 且与命中一致。
	bb4, dir4 := newBrowser(t, srv, "/flaky")
	page, err := bb4.ReadPage(context.Background(), srv.URL+"/page-flaky", 1000)
	if err != nil || !strings.Contains(page.Text, "正文内容足够长") {
		t.Fatalf("flaky read page failed: page=%+v err=%v", page, err)
	}
	e4 := findLedger(t, dir4, "browser_read_page")
	if e4.Status != "success" || !e4.Success || !e4.UpstreamCalled || e4.Attempts != 2 || e4.Retries != 1 || atomic.LoadInt32(&pageHits) != 2 {
		t.Fatalf("flaky read page ledger wrong: entry=%+v hits=%d", e4, pageHits)
	}
	t.Logf("browser retry ledger OK: search flaky attempts=%d retries=%d, always503 attempts=%d retries=%d, 404 attempts=%d, read_page attempts=%d retries=%d",
		e.Attempts, e.Retries, e2.Attempts, e2.Retries, e3.Attempts, e4.Attempts, e4.Retries)

	// 更新检查：503 两次后成功 / 一直 503 / 404 三路，attempts/retries 与上游命中一一对应。
	buildManifest := func(w http.ResponseWriter, baseURL string) {
		m := onlineUpdateManifest{SchemaVersion: 1, Version: "1.3.24"}
		m.Windows.Name = "yanban-1.3.24-setup.exe"
		m.Windows.URL = baseURL + "/setup.exe"
		m.Windows.Size = 16
		m.Windows.SHA256 = strings.Repeat("a", 64)
		_ = json.NewEncoder(w).Encode(m)
	}
	var upFlakyHits, upAlwaysHits, upNotFoundHits int32
	var upBase string
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flaky.json":
			if atomic.AddInt32(&upFlakyHits, 1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			buildManifest(w, upBase)
		case "/always503.json":
			atomic.AddInt32(&upAlwaysHits, 1)
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/missing.json":
			atomic.AddInt32(&upNotFoundHits, 1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upSrv.Close()
	upBase = upSrv.URL
	newUpdater := func(t *testing.T, path string) (*onlineUpdater, string) {
		dir := t.TempDir()
		u := newOnlineUpdater(dir)
		u.network = upSrv.Client()
		u.manifestURL = func() string { return upSrv.URL + path }
		u.currentVer = func() string { return "1.3.20" }
		u.checkRetryBackoff = 10 * time.Millisecond
		return u, dir
	}
	findUpdateLedger := func(t *testing.T, dir string) callLedgerEntry {
		t.Helper()
		entries := batch11LedgerEntries(t, dir, "update")
		if len(entries) != 1 || entries[0].Tool != "update_check" {
			t.Fatalf("update ledger entries wrong: %+v", entries)
		}
		return entries[0]
	}

	u1, udir1 := newUpdater(t, "/flaky.json")
	u1.check(context.Background())
	if st := u1.status(); st.Phase != "available" {
		t.Fatalf("update flaky check phase=%s err=%s", st.Phase, st.Error)
	}
	ue1 := findUpdateLedger(t, udir1)
	if ue1.Status != "success" || !ue1.Success || !ue1.UpstreamCalled || ue1.Attempts != 3 || ue1.Retries != 2 || atomic.LoadInt32(&upFlakyHits) != 3 {
		t.Fatalf("update flaky ledger wrong: %+v hits=%d", ue1, upFlakyHits)
	}

	u2, udir2 := newUpdater(t, "/always503.json")
	u2.check(context.Background())
	st2 := u2.status()
	if st2.Phase != "failed" || st2.ErrorCode == "" {
		t.Fatalf("update always503 expected failed: %+v", st2)
	}
	ue2 := findUpdateLedger(t, udir2)
	if ue2.Status != "failed" || ue2.Success || !ue2.UpstreamCalled || ue2.ErrorCode == "" || ue2.Attempts != 3 || ue2.Retries != 2 || atomic.LoadInt32(&upAlwaysHits) != 3 {
		t.Fatalf("update always503 ledger wrong: %+v hits=%d", ue2, upAlwaysHits)
	}

	u3, udir3 := newUpdater(t, "/missing.json")
	u3.check(context.Background())
	st3 := u3.status()
	if st3.Phase != "failed" || st3.ErrorCode == "" {
		t.Fatalf("update 404 expected failed: %+v", st3)
	}
	ue3 := findUpdateLedger(t, udir3)
	if ue3.Status != "failed" || !ue3.UpstreamCalled || ue3.Attempts != 1 || ue3.Retries != 0 || atomic.LoadInt32(&upNotFoundHits) != 1 {
		t.Fatalf("update 404 ledger wrong: %+v hits=%d", ue3, upNotFoundHits)
	}
	t.Logf("update check retry ledger OK: flaky attempts=%d retries=%d, always503 attempts=%d retries=%d, 404 attempts=%d",
		ue1.Attempts, ue1.Retries, ue2.Attempts, ue2.Retries, ue3.Attempts)
}
