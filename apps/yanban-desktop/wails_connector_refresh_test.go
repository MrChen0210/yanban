package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func refreshTestBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatalf("invalid json response: %v body=%s", e, w.Body.String())
	}
	return out
}

func TestOAuthTencentDocsRefreshOnExpiredAnd401(t *testing.T) {
	const (
		oldAccess  = "td-old-access-SECRET-1111"
		oldRefresh = "td-refresh-SECRET-2222"
		newAccess  = "td-new-access-SECRET-3333"
		newRefresh = "td-refresh-SECRET-4444"
		clientSec  = "td-client-secret-9999"
	)
	now := time.Unix(1790000000, 0)
	var mu sync.Mutex
	refreshCalls := 0
	toolCalls := 0
	validToken := newAccess
	force401Once := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/token":
			mu.Lock()
			refreshCalls++
			mu.Unlock()
			if r.Method != "GET" || r.URL.Query().Get("grant_type") != "refresh_token" || r.URL.Query().Get("client_id") != "app-refresh" ||
				r.URL.Query().Get("client_secret") != clientSec || r.URL.Query().Get("refresh_token") != oldRefresh {
				t.Errorf("Refresh request mismatch: %s?%s", r.Method, r.URL.RawQuery)
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_request"}`)
				return
			}
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":7200,"user_id":"open-refresh"}`, newAccess, newRefresh)
		case "/openapi/drive/v2/folders":
			mu.Lock()
			toolCalls++
			tok := r.Header.Get("Access-Token")
			drop := false
			if force401Once {
				force401Once = false
				drop = true
			}
			mu.Unlock()
			if drop || tok != validToken || r.Header.Get("Open-Id") == "" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"ret":37019,"msg":"token expired"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"msg":"ok","data":{"list":[{"ID":"f-refresh","title":"刷新后可见文档"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path:               filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv:             func(string) string { return "" },
		httpClient:         srv.Client(),
		tencentDocsAPIBase: srv.URL,
		now:                func() time.Time { return now },
	}
	if w := connectorCall(t, s, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-refresh","open_id":"open-old","auth_url":"https://docs.qq.com/oauth/v2/authorize","token_url":"`+srv.URL+`/oauth/token","client_secret":"`+clientSec+`"}}`); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
	// 路径 1：过期预检 → 自动刷新一次 → 新令牌调用成功。
	past := strconv.FormatInt(now.Add(-time.Minute).UnixMilli(), 10)
	if _, e := s.storeOAuthSecrets("tencent-docs", map[string]string{"access_token": oldAccess, "refresh_token": oldRefresh}, map[string]string{
		connectorTokenExpiresKey: past, connectorAuthSourceKey: "oauth",
	}); e != nil {
		t.Fatalf("seed oauth secrets: %v", e)
	}
	enableFixtureConnector(t, s, "tencent-docs")
	w := connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	if w.Code != 200 {
		t.Fatalf("expired refresh call: %d %s", w.Code, w.Body)
	}
	resp := refreshTestBody(t, w)
	if resp["status"] != "executed" || resp["executed"] != true || resp["token_refreshed"] != true {
		t.Fatalf("expected refreshed execution: %s", w.Body)
	}
	raw := w.Body.String()
	for _, sec := range []string{oldAccess, oldRefresh, newAccess, newRefresh, clientSec} {
		if strings.Contains(raw, sec) {
			t.Fatalf("response leaked secret %q: %s", sec, raw)
		}
	}
	if !strings.Contains(raw, "刷新后可见文档") {
		t.Fatalf("tool result missing: %s", raw)
	}
	if refreshCalls != 1 || toolCalls != 1 {
		t.Fatalf("expected 1 refresh + 1 tool call, got refresh=%d tool=%d", refreshCalls, toolCalls)
	}
	validToken = newAccess
	creds, e := s.readCredentials()
	if e != nil || creds["tencent-docs"]["access_token"] != newAccess || creds["tencent-docs"]["refresh_token"] != newRefresh {
		t.Fatalf("DPAPI creds not atomically refreshed: %v %v", creds["tencent-docs"], e)
	}
	all, _, e := s.readAll()
	if e != nil {
		t.Fatalf("readAll: %v", e)
	}
	if got := connectorTokenExpiryMS(all["tencent-docs"]); got != now.Add(7200*time.Second).UnixMilli() {
		t.Fatalf("expiry not persisted: got %d", got)
	}
	if all["tencent-docs"].Values["open_id"] != "open-refresh" {
		t.Fatalf("open_id not updated from refresh response: %v", all["tencent-docs"].Values)
	}
	// 内部元数据不应暴露给前端视图
	cv := connectorFind(t, connectorList(t, s), "tencent-docs")
	if _, ok := cv.Values[connectorTokenExpiresKey]; ok {
		t.Fatalf("internal expiry leaked to view: %+v", cv.Values)
	}
	if _, ok := cv.Values[connectorAuthSourceKey]; ok {
		t.Fatalf("internal auth_source leaked to view: %+v", cv.Values)
	}
	stateRaw, _ := json.Marshal(all)
	credFile, _ := os.ReadFile(filepath.Join(filepath.Dir(s.path), "connector-credentials.dpapi"))
	if strings.Contains(string(stateRaw), newAccess) || strings.Contains(string(stateRaw), newRefresh) ||
		strings.Contains(string(credFile), newAccess) || strings.Contains(string(credFile), newRefresh) {
		t.Fatalf("plaintext token leaked state/credential file")
	}

	// 路径 2：上游 401 → 刷新一次 → 重试成功（总工具请求 2 次，刷新 1 次）。
	force401Once = true
	refreshCalls, toolCalls = 0, 0
	// 当前 stored refresh_token 已是 newRefresh，模拟上游刷新响应仍返回新令牌对
	const newerAccess = "td-newer-access-SECRET-5555"
	const newerRefresh = "td-newer-refresh-SECRET-6666"
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/token":
			refreshCalls++
			if r.URL.Query().Get("refresh_token") != newRefresh {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":3600,"user_id":"open-refresh"}`, newerAccess, newerRefresh)
		case "/openapi/drive/v2/folders":
			toolCalls++
			if r.Header.Get("Access-Token") != newerAccess {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"ret":37019,"msg":"token invalid"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"msg":"ok","data":{"list":[{"ID":"f-2","title":"401刷新后文档"}]}}`)
		}
	})
	w = connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	resp = refreshTestBody(t, w)
	if w.Code != 200 || resp["status"] != "executed" || resp["token_refreshed"] != true || !strings.Contains(w.Body.String(), "401刷新后文档") {
		t.Fatalf("401 refresh path failed: %d %s", w.Code, w.Body)
	}
	if refreshCalls != 1 || toolCalls != 2 {
		t.Fatalf("401 path calls: refresh=%d tool=%d", refreshCalls, toolCalls)
	}
}

func TestOAuthRefreshFailureAndNoRefreshTokenPaths(t *testing.T) {
	const (
		oldAccess  = "td-old-access-FAIL-1111"
		oldRefresh = "td-old-refresh-FAIL-2222"
		clientSec  = "td-client-secret-FAIL-9999"
	)
	now := time.Unix(1790000000, 0)
	var mu sync.Mutex
	refreshCalls, toolCalls := 0, 0
	tokenStatus := 400
	toolStatus := 200
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oauth/token":
			refreshCalls++
			w.WriteHeader(tokenStatus)
			if tokenStatus == 200 {
				fmt.Fprint(w, `{"access_token":"td-work-access","expires_in":3600}`)
			} else {
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"refresh token expired or revoked"}`)
			}
		case "/openapi/drive/v2/folders":
			toolCalls++
			if toolStatus == 401 {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"ret":37019,"msg":"token invalid"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"data":{"list":[]}}`)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path:               filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv:             func(string) string { return "" },
		httpClient:         srv.Client(),
		tencentDocsAPIBase: srv.URL,
		now:                func() time.Time { return now },
	}
	if w := connectorCall(t, s, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-fail","open_id":"open-fail","token_url":"`+srv.URL+`/oauth/token","client_secret":"`+clientSec+`"}}`); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
	past := strconv.FormatInt(now.Add(-time.Minute).UnixMilli(), 10)
	if _, e := s.storeOAuthSecrets("tencent-docs", map[string]string{"access_token": oldAccess, "refresh_token": oldRefresh}, map[string]string{
		connectorTokenExpiresKey: past, connectorAuthSourceKey: "oauth",
	}); e != nil {
		t.Fatalf("seed: %v", e)
	}
	// 路径 A：refresh 失败 → pending_authorization + next_step，不调用工具、不覆盖旧凭据、不泄漏密钥。
	enableFixtureConnector(t, s, "tencent-docs")
	w := connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	if w.Code != 200 {
		t.Fatalf("refresh fail response: %d %s", w.Code, w.Body)
	}
	resp := refreshTestBody(t, w)
	if resp["status"] != "pending_authorization" || resp["executed"] != false || resp["authorized"] != false || resp["reason"] != "token_refresh_failed" || resp["refresh_attempted"] != true {
		t.Fatalf("refresh failure shape wrong: %s", w.Body)
	}
	if !strings.Contains(fmt.Sprint(resp["next_step"]), "重新调用 authorize") || !strings.Contains(fmt.Sprint(resp["message"]), "refresh token expired or revoked") {
		t.Fatalf("failure missing next_step/error: %s", w.Body)
	}
	cview, _ := resp["connector"].(map[string]any)
	if cview["authorized"] != false || cview["authorization_status"] != "pending_authorization" {
		t.Fatalf("view must not claim authorized after refresh failure: %v", cview)
	}
	raw := w.Body.String()
	for _, sec := range []string{oldAccess, oldRefresh, clientSec} {
		if strings.Contains(raw, sec) {
			t.Fatalf("refresh failure leaked secret %q: %s", sec, raw)
		}
	}
	if refreshCalls != 1 || toolCalls != 0 {
		t.Fatalf("refresh failure calls: refresh=%d tool=%d", refreshCalls, toolCalls)
	}
	creds, _ := s.readCredentials()
	if creds["tencent-docs"]["access_token"] != oldAccess || creds["tencent-docs"]["refresh_token"] != oldRefresh {
		t.Fatalf("failed refresh must not clobber creds: %v", creds["tencent-docs"])
	}
	// 再调用一次：仍只刷新一次（无死循环），刷新失败仍 pending。
	w = connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	resp = refreshTestBody(t, w)
	if resp["status"] != "pending_authorization" || refreshCalls != 2 || toolCalls != 0 {
		t.Fatalf("repeat call behavior wrong: status=%v refresh=%d tool=%d", resp["status"], refreshCalls, toolCalls)
	}

	// 路径 B：过期但无 refresh_token → pending_authorization/token_expired，工具与刷新端点都不调用。
	if _, e := s.storeOAuthSecrets("tencent-docs", map[string]string{"access_token": oldAccess, "refresh_token": ""}, map[string]string{
		connectorTokenExpiresKey: past, connectorAuthSourceKey: "oauth",
	}); e != nil {
		t.Fatalf("clear refresh token seed: %v", e)
	}
	refreshCalls, toolCalls = 0, 0
	w = connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	resp = refreshTestBody(t, w)
	if resp["status"] != "pending_authorization" || resp["reason"] != "token_expired" || resp["executed"] != false || !strings.Contains(fmt.Sprint(resp["next_step"]), "重新") {
		t.Fatalf("expired no-refresh-token shape wrong: %s", w.Body)
	}
	if refreshCalls != 0 || toolCalls != 0 {
		t.Fatalf("expired no-refresh-token should not call network: refresh=%d tool=%d", refreshCalls, toolCalls)
	}

	// 路径 C：未登记过期但 OAuth 来源且无 refresh_token，上游 401 → pending_authorization/reauth_required，不刷新不循环。
	if _, e := s.storeOAuthSecrets("tencent-docs", map[string]string{"access_token": oldAccess}, map[string]string{
		connectorTokenExpiresKey: "", connectorAuthSourceKey: "oauth",
	}); e != nil {
		t.Fatalf("seed oauth no refresh: %v", e)
	}
	toolStatus = 401
	refreshCalls, toolCalls = 0, 0
	w = connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	resp = refreshTestBody(t, w)
	if resp["status"] != "pending_authorization" || resp["reason"] != "reauth_required" || resp["executed"] != false {
		t.Fatalf("401 no-refresh-token OAuth shape wrong: %s", w.Body)
	}
	if refreshCalls != 0 || toolCalls != 1 {
		t.Fatalf("401 no-refresh-token calls: refresh=%d tool=%d", refreshCalls, toolCalls)
	}
	// 手工 PAT/令牌的 401 仍保持 failed（第四批契约，不回归）。
	manual := &connectorStore{
		path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: srv.Client(), tencentDocsAPIBase: srv.URL, now: func() time.Time { return now },
	}
	if w = connectorCall(t, manual, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-fail","open_id":"open-fail","access_token":"td-manual-SECRET-7777"}}`); w.Code != 200 {
		t.Fatalf("manual configure: %d %s", w.Code, w.Body)
	}
	toolCalls = 0
	enableFixtureConnector(t, manual, "tencent-docs")
	w = connectorCall(t, manual, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	resp = refreshTestBody(t, w)
	if resp["status"] != "failed" || resp["reason"] != "tencent_docs_api_error" || toolCalls != 1 {
		t.Fatalf("manual token 401 must stay failed: %s", w.Body)
	}
}

func TestOAuthGitHubRefresh401Success(t *testing.T) {
	const (
		oldToken  = "gho-old-SECRET-1111"
		oldRF     = "ghr-old-SECRET-2222"
		newToken  = "gho-new-SECRET-3333"
		newRF     = "ghr-new-SECRET-4444"
		clientID  = "Iv1.refreshclient"
		clientSec = "gh-client-SECRET-9999"
	)
	now := time.Unix(1790000000, 0)
	var mu sync.Mutex
	refreshCalls, apiCalls := 0, 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/github/token":
			mu.Lock()
			refreshCalls++
			mu.Unlock()
			_ = r.ParseForm()
			if r.Method != "POST" || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") != clientID ||
				r.Form.Get("client_secret") != clientSec || r.Form.Get("refresh_token") != oldRF {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"bad refresh request"}`)
				return
			}
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":%q,"expires_in":28800,"token_type":"bearer"}`, newToken, newRF)
		case "/user":
			mu.Lock()
			apiCalls++
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Unlock()
			if tok != newToken {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"message":"Bad credentials"}`)
				return
			}
			fmt.Fprint(w, `{"login":"octo-refresh","id":42}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path:           filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv:         func(string) string { return "" },
		httpClient:     srv.Client(),
		githubAPIBase:  srv.URL,
		githubTokenURL: srv.URL + "/github/token",
		now:            func() time.Time { return now },
	}
	if w := connectorCall(t, s, `{"action":"configure","id":"github","values":{"client_id":"`+clientID+`","client_secret":"`+clientSec+`"}}`); w.Code != 200 {
		t.Fatalf("configure github: %d %s", w.Code, w.Body)
	}
	if _, e := s.storeOAuthSecrets("github", map[string]string{"token": oldToken, "refresh_token": oldRF}, map[string]string{
		connectorTokenExpiresKey: strconv.FormatInt(now.Add(time.Hour).UnixMilli(), 10), connectorAuthSourceKey: "oauth",
	}); e != nil {
		t.Fatalf("seed github oauth: %v", e)
	}
	enableFixtureConnector(t, s, "github")
	w := connectorCall(t, s, `{"action":"call_tool","id":"github","tool":"get_user"}`)
	if w.Code != 200 {
		t.Fatalf("github call_tool: %d %s", w.Code, w.Body)
	}
	resp := refreshTestBody(t, w)
	if resp["status"] != "executed" || resp["executed"] != true || resp["token_refreshed"] != true {
		t.Fatalf("github refresh path shape wrong: %s", w.Body)
	}
	raw := w.Body.String()
	if !strings.Contains(raw, "octo-refresh") {
		t.Fatalf("github tool result missing: %s", raw)
	}
	for _, sec := range []string{oldToken, oldRF, newToken, newRF, clientSec} {
		if strings.Contains(raw, sec) {
			t.Fatalf("github response leaked secret %q: %s", sec, raw)
		}
	}
	if refreshCalls != 1 || apiCalls != 2 {
		t.Fatalf("github refresh calls: refresh=%d api=%d", refreshCalls, apiCalls)
	}
	creds, e := s.readCredentials()
	if e != nil || creds["github"]["token"] != newToken || creds["github"]["refresh_token"] != newRF {
		t.Fatalf("github DPAPI creds not refreshed: %v %v", creds["github"], e)
	}
	all, _, e := s.readAll()
	if e != nil {
		t.Fatalf("readAll: %v", e)
	}
	if got := connectorTokenExpiryMS(all["github"]); got != now.Add(28800*time.Second).UnixMilli() {
		t.Fatalf("github expiry not persisted: %d", got)
	}
	credFile, _ := os.ReadFile(filepath.Join(filepath.Dir(s.path), "connector-credentials.dpapi"))
	if strings.Contains(string(credFile), newToken) || strings.Contains(string(credFile), newRF) {
		t.Fatalf("github plaintext credential leaked to disk")
	}
}
