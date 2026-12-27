package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func batch11LedgerEntries(t *testing.T, dir string, kind string) []callLedgerEntry {
	t.Helper()
	return batch10LedgerEntries(t, dir, callLedgerFilter{Kind: kind})
}

func TestBatch11CallLedgerCoversOAuthSkillMarketBrowserUpdate(t *testing.T) {
	// 1) OAuth 令牌刷新：成功 + 失败均入账，令牌/响应体不入账。
	oauthDir := t.TempDir()
	const (
		oauthAccess  = "td-access-LEDGER-SECRET-1111"
		oauthRefresh = "td-refresh-LEDGER-SECRET-2222"
		oauthClient  = "td-client-LEDGER-SECRET-3333"
		oauthNew     = "td-newaccess-LEDGER-SECRET-4444"
	)
	var oauthFail int32
	oauthSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if atomic.LoadInt32(&oauthFail) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"error":"server_error","error_description":"upstream echoed %s %s"}`, oauthRefresh, oauthClient)
			return
		}
		if r.URL.Path != "/oauth/token" || r.URL.Query().Get("grant_type") != "refresh_token" || r.URL.Query().Get("refresh_token") != oauthRefresh {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_request"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"td-refresh2-LEDGER-SECRET","expires_in":3600,"user_id":"open-ledger","echo_body":"RESPONSE-BODY-MARKER"}`, oauthNew)
	}))
	defer oauthSrv.Close()
	cs := &connectorStore{
		path: filepath.Join(oauthDir, "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: oauthSrv.Client(), now: func() time.Time { return time.Unix(1790000000, 0) },
	}
	cfgBody := fmt.Sprintf(`{"action":"configure","id":"tencent-docs","values":{"app_id":"app-ledger","token_url":%q,"client_secret":%q}}`, oauthSrv.URL+"/oauth/token", oauthClient)
	if w := connectorCall(t, cs, cfgBody); w.Code != 200 {
		t.Fatalf("configure tencent-docs: %d %s", w.Code, w.Body)
	}
	if _, err := cs.storeOAuthSecrets("tencent-docs", map[string]string{"access_token": oauthAccess, "refresh_token": oauthRefresh}, map[string]string{connectorAuthSourceKey: "oauth"}); err != nil {
		t.Fatalf("store oauth secrets: %v", err)
	}
	// 恢复 refresh_token 为旧值供两次刷新尝试使用（成功会刷新内存中的 refresh_token，这里重新写入旧值）。
	if _, err := cs.refreshOAuthToken(context.Background(), "tencent-docs"); err != nil {
		t.Fatalf("oauth refresh success failed: %v", err)
	}
	if _, err := cs.storeOAuthSecrets("tencent-docs", map[string]string{"refresh_token": oauthRefresh}, nil); err != nil {
		t.Fatalf("reset refresh token: %v", err)
	}
	atomic.StoreInt32(&oauthFail, 1)
	if _, err := cs.refreshOAuthToken(context.Background(), "tencent-docs"); err == nil {
		t.Fatalf("oauth refresh failure expected error")
	}
	oauthEntries := batch11LedgerEntries(t, oauthDir, "oauth_refresh")
	if len(oauthEntries) != 2 {
		t.Fatalf("oauth_refresh ledger count=%d entries=%+v", len(oauthEntries), oauthEntries)
	}
	var oauthOK, oauthBad *callLedgerEntry
	for i := range oauthEntries {
		if oauthEntries[i].Success {
			oauthOK = &oauthEntries[i]
		} else {
			oauthBad = &oauthEntries[i]
		}
	}
	if oauthOK == nil || oauthOK.Status != "success" || !oauthOK.UpstreamCalled || oauthOK.Attempts != 1 ||
		oauthOK.Provider != "oauth" || oauthOK.ConnectorID != "tencent-docs" || oauthOK.Tool != "oauth_refresh" ||
		oauthOK.UsageSource != "unknown" || oauthOK.DurationMS < 0 {
		t.Fatalf("oauth success ledger entry wrong: %+v", oauthOK)
	}
	if oauthBad == nil || oauthBad.Status != "failed" || oauthBad.Success || oauthBad.ErrorCode != "token_refresh_failed" ||
		oauthBad.Error == "" || !oauthBad.UpstreamCalled || oauthBad.Attempts != 1 {
		t.Fatalf("oauth fail ledger entry wrong: %+v", oauthBad)
	}
	rawOAuth, _ := os.ReadFile(callLedgerPath(oauthDir))
	for _, secret := range []string{oauthAccess, oauthRefresh, oauthClient, oauthNew, "td-refresh2-LEDGER-SECRET", "RESPONSE-BODY-MARKER"} {
		if strings.Contains(string(rawOAuth), secret) {
			t.Fatalf("oauth ledger leaked secret/body %q: %s", secret, rawOAuth)
		}
	}

	// 2) 技能市场下载：成功 + 上游 500 失败入账，技能正文/响应不落账本。
	marketDir := t.TempDir()
	var marketFail int32
	marketSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&marketFail) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"message":"market down SECRET-MARKET-BODY"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/acme/skills":
			_, _ = fmt.Fprint(w, `{"default_branch":"main","full_name":"acme/skills"}`)
		case r.URL.Path == "/repos/acme/skills/git/trees/main":
			_, _ = fmt.Fprint(w, `{"sha":"tree-sha","tree":[{"path":"skills/demo/SKILL.md","type":"blob","size":120},{"path":"skills/demo/guide.md","type":"blob","size":40}]}`)
		case strings.HasSuffix(r.URL.Path, "/skills/demo/SKILL.md"):
			_, _ = fmt.Fprint(w, "---\nname: demo-skill\ndescription: 演示技能\n---\n\n# Demo\nSECRET-MARKET-BODY 正文\n")
		case strings.HasSuffix(r.URL.Path, "/skills/demo/guide.md"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "guide SECRET-MARKET-BODY")
		default:
			http.NotFound(w, r)
		}
	}))
	defer marketSrv.Close()
	marketSkills := &skillInstallStore{
		root: filepath.Join(marketDir, "installed-skills"), httpClient: marketSrv.Client(),
		marketSearchURL: marketSrv.URL + "/search", githubAPIBase: marketSrv.URL, githubRawBase: marketSrv.URL + "/raw",
		getenv: func(string) string { return "" },
	}
	marketEco := newEcosystemService(marketDir,
		&expertStore{path: filepath.Join(marketDir, "experts-state.json")},
		&connectorStore{path: filepath.Join(marketDir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(marketDir, "knowledge.json")}, marketSkills)
	if _, err := ecoAction(t, marketEco, "skill_market_install", `{"market_id":"acme/skills/demo"}`); err != nil {
		t.Fatalf("skill market install failed: %v", err)
	}
	atomic.StoreInt32(&marketFail, 1)
	if _, err := ecoAction(t, marketEco, "skill_market_install", `{"market_id":"acme/skills/demo2"}`); err == nil {
		t.Fatalf("skill market failure expected error")
	}
	marketEntries := batch11LedgerEntries(t, marketDir, "skill_market")
	if len(marketEntries) != 2 {
		t.Fatalf("skill_market ledger count=%d entries=%+v", len(marketEntries), marketEntries)
	}
	var smOK, smBad *callLedgerEntry
	for i := range marketEntries {
		if marketEntries[i].Success {
			smOK = &marketEntries[i]
		} else {
			smBad = &marketEntries[i]
		}
	}
	if smOK == nil || smOK.Provider != "skill_market" || smOK.Tool != "skill_market_install" || smOK.Status != "success" || !smOK.UpstreamCalled || smOK.Attempts != 1 {
		t.Fatalf("skill market success ledger wrong: %+v", smOK)
	}
	if smBad == nil || smBad.Status != "failed" || smBad.Success || smBad.ErrorCode == "" || !smBad.UpstreamCalled || smBad.Error == "" {
		t.Fatalf("skill market fail ledger wrong: %+v", smBad)
	}
	rawMarket, _ := os.ReadFile(callLedgerPath(marketDir))
	if strings.Contains(string(rawMarket), "SECRET-MARKET-BODY") || strings.Contains(string(rawMarket), "演示技能") {
		t.Fatalf("skill market ledger leaked response body: %s", rawMarket)
	}

	// 3) 浏览器抓取：search/read_page 成功入账；参数错误失败入账且 upstream_called=false；正文不入账。
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	browserDir := t.TempDir()
	browserSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/search":
			_, _ = fmt.Fprint(w, `<html><body><ol><li class="b_algo"><h2><a href="https://example.com/r">结果标题 SECRET-BROWSER-BODY</a></h2><p>搜索摘要 13800138000</p></li></ol></body></html>`)
		case "/page":
			_, _ = fmt.Fprint(w, `<html><head><title>测试页面</title></head><body><article><p>正文 SECRET-BROWSER-BODY 这是足够长的段落用于提取测试内容，包含中文说明与更多文字。</p></article></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer browserSrv.Close()
	bb := newBrowserBackend()
	bb.stateDir = browserDir
	bb.client = browserSrv.Client()
	bb.bingURL = browserSrv.URL + "/search"
	if res, err := bb.Search(context.Background(), "测试", 5); err != nil || len(res.Results) == 0 {
		t.Fatalf("browser search failed: res=%+v err=%v", res, err)
	}
	if page, err := bb.ReadPage(context.Background(), browserSrv.URL+"/page", 1000); err != nil || !strings.Contains(page.Text, "SECRET-BROWSER-BODY") {
		t.Fatalf("browser read page failed: page=%+v err=%v", page, err)
	}
	if _, err := bb.ReadPage(context.Background(), "not-a-url", 1000); err == nil {
		t.Fatalf("browser invalid url expected error")
	}
	browserEntries := batch11LedgerEntries(t, browserDir, "browser")
	if len(browserEntries) != 3 {
		t.Fatalf("browser ledger count=%d entries=%+v", len(browserEntries), browserEntries)
	}
	byTool := map[string]callLedgerEntry{}
	for _, e := range browserEntries {
		byTool[e.Tool] = e
	}
	if e := byTool["browser_search"]; e.Status != "success" || !e.Success || !e.UpstreamCalled || e.Provider != "bing" || e.Attempts != 1 {
		t.Fatalf("browser search ledger wrong: %+v", e)
	}
	if e := byTool["browser_read_page"]; e.Status != "success" || !e.Success || !e.UpstreamCalled || e.Provider != "bing" {
		t.Fatalf("browser read_page success ledger wrong: %+v", e)
	}
	// 失败条目：两次 read_page 共用 tool，按 status 找失败条目。
	foundBrowserFail := false
	for _, e := range browserEntries {
		if e.Tool == "browser_read_page" && e.Status == "failed" {
			foundBrowserFail = true
			if e.Success || e.ErrorCode == "" || e.UpstreamCalled {
				t.Fatalf("browser invalid url ledger wrong: %+v", e)
			}
		}
	}
	if !foundBrowserFail {
		t.Fatalf("browser failed entry missing: %+v", browserEntries)
	}
	rawBrowser, _ := os.ReadFile(callLedgerPath(browserDir))
	if strings.Contains(string(rawBrowser), "SECRET-BROWSER-BODY") || strings.Contains(string(rawBrowser), "结果标题") || strings.Contains(string(rawBrowser), "13800138000") {
		t.Fatalf("browser ledger leaked response body: %s", rawBrowser)
	}

	// 4) 更新检查/下载：真实 mock 上游成功 + 失败均入账；安装包内容不入账本。
	updateDir := t.TempDir()
	const setupMarker = "UPDATE-SETUP-BODY-SECRET-MARKER"
	setupPayload := []byte("MZ" + strings.Repeat(setupMarker, 12))
	setupSum := sha256.Sum256(setupPayload)
	var updateFail int32
	var updateSrvURL string
	updateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&updateFail) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, "update upstream down")
			return
		}
		switch r.URL.Path {
		case "/update-stable.json":
			m := onlineUpdateManifest{SchemaVersion: 1, Version: "1.3.24"}
			m.Windows.Name = "yanban-1.3.24-setup.exe"
			m.Windows.URL = updateSrvURL + "/setup.exe"
			m.Windows.Size = int64(len(setupPayload))
			m.Windows.SHA256 = hex.EncodeToString(setupSum[:])
			_ = json.NewEncoder(w).Encode(m)
		case "/setup.exe":
			_, _ = w.Write(setupPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer updateSrv.Close()
	updateSrvURL = updateSrv.URL
	u := newOnlineUpdater(updateDir)
	u.network = updateSrv.Client()
	u.manifestURL = func() string { return updateSrv.URL + "/update-stable.json" }
	u.currentVer = func() string { return "1.3.20" }
	u.freeSpace = func(string) (int64, error) { return 1 << 30, nil }
	u.check(context.Background())
	if st := u.status(); st.Phase != "available" {
		t.Fatalf("update check phase=%s err=%s", st.Phase, st.Error)
	}
	u.runDownload(context.Background(), *u.manifest)
	if st := u.status(); st.Phase != "pending_restart" || st.Downloaded <= 0 {
		t.Fatalf("update download phase=%s err=%s", st.Phase, st.Error)
	}
	atomic.StoreInt32(&updateFail, 1)
	u2 := newOnlineUpdater(t.TempDir())
	u2.network = updateSrv.Client()
	u2.manifestURL = func() string { return updateSrv.URL + "/update-stable.json" }
	u2.currentVer = func() string { return "1.3.20" }
	u2.check(context.Background())
	if st := u2.status(); st.Phase != "failed" || st.ErrorCode == "" {
		t.Fatalf("update check failure expected failed: %+v", st)
	}
	updateEntries := batch11LedgerEntries(t, updateDir, "update")
	if len(updateEntries) != 2 {
		t.Fatalf("update ledger count=%d entries=%+v", len(updateEntries), updateEntries)
	}
	var upCheck, upDownload *callLedgerEntry
	for i := range updateEntries {
		switch updateEntries[i].Tool {
		case "update_check":
			upCheck = &updateEntries[i]
		case "update_download":
			upDownload = &updateEntries[i]
		}
	}
	if upCheck == nil || upCheck.Status != "success" || !upCheck.Success || !upCheck.UpstreamCalled || upCheck.Provider != "update" || upCheck.Attempts != 1 {
		t.Fatalf("update_check ledger wrong: %+v", upCheck)
	}
	if upDownload == nil || upDownload.Status != "success" || !upDownload.Success || !upDownload.UpstreamCalled || upDownload.Provider != "update" || upDownload.Attempts != 1 {
		t.Fatalf("update_download ledger wrong: %+v", upDownload)
	}
	u2Entries := batch11LedgerEntries(t, u2.stateDir, "update")
	if len(u2Entries) != 1 || u2Entries[0].Tool != "update_check" || u2Entries[0].Status != "failed" ||
		u2Entries[0].Success || u2Entries[0].ErrorCode == "" || !u2Entries[0].UpstreamCalled {
		t.Fatalf("update_check failure ledger wrong: %+v", u2Entries)
	}
	rawUpdate, _ := os.ReadFile(callLedgerPath(updateDir))
	if strings.Contains(string(rawUpdate), setupMarker) || strings.Contains(string(rawUpdate), "setup.exe") {
		t.Fatalf("update ledger leaked setup body/url details: %s", rawUpdate)
	}
	// 全部新 kind 均在 call_ledger action/filter 契约中可查询。
	for _, kind := range []string{"oauth_refresh", "skill_market", "browser", "update"} {
		if !callLedgerKindAllowed(kind) {
			t.Fatalf("call ledger kind %q not allowed", kind)
		}
	}
}
