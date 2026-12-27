package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// BATCH13: 真实公网只读重试验证（默认跳过，仅显式 YANBAN_REAL_RETRY_E2E=1 时运行）。
// 每类真实请求最多 3 次（浏览器 Search 与更新清单 check 各有界重试上限 3 且逻辑调用各 1 次）；
// 不下载更新包、不安装、不携带任何第三方凭据；记录真实 attempts/retries 与实际 HTTP 请求数一致性。
type batch13CountingTransport struct {
	base      http.RoundTripper
	n         int64 // 实际 HTTP 请求总数（含 Go http.Client 自动跟随的重定向跳）
	redirects int64 // 其中由重定向自动发起的请求数（req.Response != nil）
}

func (c *batch13CountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	atomic.AddInt64(&c.n, 1)
	if req.Response != nil {
		atomic.AddInt64(&c.redirects, 1)
	}
	return c.base.RoundTrip(req)
}

func batch13LedgerFor(t *testing.T, dir, kind, tool string) (callLedgerEntry, int) {
	t.Helper()
	lf, _, err := readCallLedger(callLedgerPath(dir))
	if err != nil {
		t.Fatalf("read call ledger: %v", err)
	}
	count := 0
	var last callLedgerEntry
	for _, e := range lf.Entries {
		if e.Kind == kind && e.Tool == tool {
			count++
			last = e
		}
	}
	return last, count
}

func TestBatch13RealPublicRetryLedgerReadOnly(t *testing.T) {
	if os.Getenv("YANBAN_REAL_RETRY_E2E") != "1" {
		t.Skip("真实公网只读重试验证默认跳过：设置 YANBAN_REAL_RETRY_E2E=1 运行")
	}
	oldBing, hadBing := os.LookupEnv("YANBAN_BING_URL")
	oldUpdate, hadUpdate := os.LookupEnv("YANBAN_UPDATE_MANIFEST_URL")
	_ = os.Unsetenv("YANBAN_BING_URL")
	_ = os.Unsetenv("YANBAN_UPDATE_MANIFEST_URL")
	defer func() {
		if hadBing {
			_ = os.Setenv("YANBAN_BING_URL", oldBing)
		}
		if hadUpdate {
			_ = os.Setenv("YANBAN_UPDATE_MANIFEST_URL", oldUpdate)
		}
	}()

	// 1) 真实 Bing 搜索（只读，最多 3 次 HTTP 尝试，不带凭据）。
	dir := t.TempDir()
	b := newBrowserBackend()
	b.stateDir = dir
	b.timeout = 20 * time.Second
	b.retryMaxAttempts = 3
	counter := &batch13CountingTransport{base: http.DefaultTransport}
	b.client = &http.Client{Transport: counter, Timeout: 25 * time.Second}
	searchRes, searchErr := b.Search(context.Background(), "地下水 氟 研究", 3)
	searchWireCount := int(atomic.LoadInt64(&counter.n))
	searchRedirects := int(atomic.LoadInt64(&counter.redirects))
	// attempts 记的是重试层逻辑尝试次数（一次 client.Do 算一次）：不含 Go 自动跟随的 3xx 重定向跳；
	// 实际线上 HTTP 请求数 = 逻辑 attempts + 自动重定向跳数。
	searchReqCount := searchWireCount - searchRedirects
	browserLedger, browserCount := batch13LedgerFor(t, dir, "browser", "browser_search")
	if browserCount != 1 {
		t.Fatalf("expected exactly 1 browser_search ledger entry, got %d", browserCount)
	}
	if browserLedger.Attempts != searchReqCount {
		t.Fatalf("browser ledger attempts=%d != actual non-redirect HTTP attempts=%d (wire_total=%d redirects=%d)", browserLedger.Attempts, searchReqCount, searchWireCount, searchRedirects)
	}
	if browserLedger.Retries != browserLedger.Attempts-1 {
		t.Fatalf("browser ledger retries=%d not attempts-1 (%d)", browserLedger.Retries, browserLedger.Attempts)
	}
	if searchWireCount > 3 || searchReqCount > 3 {
		t.Fatalf("browser real requests exceeded 3: logical=%d wire=%d", searchReqCount, searchWireCount)
	}
	t.Logf("REAL bing: ok=%v status=%s results=%d error=%q attempts=%d retries=%d actual_attempts=%d wire_total=%d redirect_hops=%d view_ledger_consistent=true",
		searchRes.OK, browserLedger.Status, len(searchRes.Results), func() string {
			if searchErr != nil {
				return searchErr.Error()
			}
			return ""
		}(), browserLedger.Attempts, browserLedger.Retries, searchReqCount, searchWireCount, searchRedirects)
	if searchErr == nil && (len(searchRes.Results) == 0 || browserLedger.Status != "success") {
		t.Fatalf("bing success without results/ledger success: results=%d ledger=%+v", len(searchRes.Results), browserLedger)
	}
	if searchErr != nil && browserLedger.Status == "success" {
		t.Fatalf("bing failed but ledger marked success: %v", searchErr)
	}

	// 2) 真实官方 GitHub Release 更新清单只读检查（不下载、不安装）。
	dir2 := t.TempDir()
	u := newOnlineUpdater(dir2)
	u.manifestURL = func() string { return officialUpdateManifestURL }
	u.checkMaxAttempts = 3
	u.checkRetryBackoff = 100 * time.Millisecond
	upCounter := &batch13CountingTransport{base: http.DefaultTransport}
	u.network = &http.Client{Transport: upCounter, Timeout: 30 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	u.check(ctx)
	cancel()
	updateWireCount := int(atomic.LoadInt64(&upCounter.n))
	updateRedirects := int(atomic.LoadInt64(&upCounter.redirects))
	updateReqCount := updateWireCount - updateRedirects
	updateLedger, updateCount := batch13LedgerFor(t, dir2, "update", "update_check")
	if updateCount != 1 {
		t.Fatalf("expected exactly 1 update_check ledger entry, got %d", updateCount)
	}
	if updateLedger.Attempts != updateReqCount {
		t.Fatalf("update ledger attempts=%d != actual non-redirect HTTP attempts=%d (wire_total=%d redirects=%d)", updateLedger.Attempts, updateReqCount, updateWireCount, updateRedirects)
	}
	if updateLedger.Retries != updateLedger.Attempts-1 {
		t.Fatalf("update ledger retries=%d not attempts-1 (%d)", updateLedger.Retries, updateLedger.Attempts)
	}
	if updateWireCount > 3 || updateReqCount > 3 {
		t.Fatalf("update real requests exceeded 3: logical=%d wire=%d", updateReqCount, updateWireCount)
	}
	st := u.status()
	t.Logf("REAL update manifest: ok=%v phase=%s current=%s latest=%s available=%s error=%q attempts=%d retries=%d actual_attempts=%d wire_total=%d redirect_hops=%d view_ledger_consistent=true",
		updateLedger.Success, st.Phase, st.CurrentVersion, func() string {
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.manifest != nil {
				return u.manifest.Version
			}
			return ""
		}(), st.AvailableVersion, st.Error, updateLedger.Attempts, updateLedger.Retries, updateReqCount, updateWireCount, updateRedirects)
	// 只读检查不得产生安装包/续传文件。
	u.mu.Lock()
	setupPath := u.setupPath
	phase := u.phase
	manifestVer := ""
	if u.manifest != nil {
		manifestVer = u.manifest.Version
	}
	u.mu.Unlock()
	if setupPath != "" {
		t.Fatalf("read-only update_check set setupPath=%q", setupPath)
	}
	entries, _ := os.ReadDir(filepath.Join(dir2, "updates"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") || strings.HasSuffix(strings.ToLower(e.Name()), ".exe") {
			t.Fatalf("read-only update_check downloaded files: %s", e.Name())
		}
	}
	if updateLedger.Success && (phase == "" || phase == "failed" || manifestVer == "") {
		t.Fatalf("update ledger success but phase=%s manifest=%s", phase, manifestVer)
	}
	if !updateLedger.Success && updateLedger.Status == "success" {
		t.Fatalf("update check failed but ledger success")
	}
}