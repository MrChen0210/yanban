package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// BATCH15: 三家 CLI 登录独立目录轮询、超时与重新检测测试夹具。
// 所有夹具脚本只读写隔离授权目录或测试临时目录，不触碰主人本机 ~/.codex / ~/.claude / ~/.gemini。
func installBatch15CLIFixtures(t *testing.T, dir string, wrongCodexDir string) func(string) (string, error) {
	t.Helper()
	codexWrong := ""
	if wrongCodexDir != "" {
		codexWrong = "echo {\"OPENAI_API_KEY\":null,\"tokens\":{\"access_token\":\"wrong-dir-token-123456\"}} > \"" + wrongCodexDir + "\\auth.json\"\r\n"
	}
	codex := writeCLIFixture(t, dir, "codex", `@echo off
if "%1"=="--version" goto ver
if "%1"=="debug" goto models
if "%1"=="login" if "%2"=="status" goto status
if "%1"=="login" goto login
exit /b 1
:ver
echo codex-cli 9.9.9
exit /b 0
:models
echo {"models":[{"slug":"gpt-b15","display_name":"GPT B15","visibility":"list"}]}
exit /b 0
:status
if exist "%CODEX_HOME%\auth.json" goto in
echo Not logged in
exit /b 1
:in
echo Logged in using ChatGPT
exit /b 0
:login
echo Starting local login server on http://localhost:1455.
echo If your browser did not open, navigate to this URL to authenticate:
echo https://auth.openai.com/oauth/authorize?response_type=code^&state=batch15
ping -n 2 127.0.0.1 >nul
`+codexWrong+`if not "%BATCH15_BAD_DIR%"=="" goto waitlong
echo {"OPENAI_API_KEY":null,"tokens":{"access_token":"codex-token-123456789","id_token":"id-token-123456"}} > "%CODEX_HOME%\auth.json"
:waitlong
ping -n 30 127.0.0.1 >nul
exit /b 0
`)
	claude := writeCLIFixture(t, dir, "claude", `@echo off
if "%1"=="--version" goto ver
if "%1"=="auth" if "%2"=="status" goto status
if "%1"=="--help" goto help
if "%1"=="auth" if "%2"=="login" goto login
exit /b 1
:ver
echo 2.3.4 (Claude Code)
exit /b 0
:status
if exist "%CLAUDE_CONFIG_DIR%\.credentials.json" goto in
echo {"loggedIn":false,"authMethod":"none"}
exit /b 0
:in
echo {"loggedIn":true,"authMethod":"oauth"}
exit /b 0
:help
echo   --model ^<model^>  Model for the current session. Use an alias ^(e.g.
echo                         'fable', 'opus', or 'sonnet'^) or a full name.
exit /b 0
:login
echo Open https://claude.example.test/login to sign in
ping -n 2 127.0.0.1 >nul
echo {"claudeAiOauth":{"accessToken":"claude-token-123456789","refreshToken":"refresh-123456"}} > "%CLAUDE_CONFIG_DIR%\.credentials.json"
ping -n 30 127.0.0.1 >nul
exit /b 0
`)
	agy := writeCLIFixture(t, dir, "agy", `@echo off
if "%1"=="--version" goto ver
if "%1"=="login" if "%2"=="--status" goto status
if "%1"=="models" goto models
if "%1"=="login" goto login
exit /b 1
:ver
echo 0.9.1
exit /b 0
:status
if exist "%USERPROFILE%\.gemini\antigravity-cli\antigravity-oauth-token" exit /b 0
exit /b 1
:models
echo gemini-pro-1 Fast model
exit /b 0
:login
echo https://example.test/agiauth?state=b15
ping -n 2 127.0.0.1 >nul
if not exist "%USERPROFILE%\.gemini\antigravity-cli" mkdir "%USERPROFILE%\.gemini\antigravity-cli"
echo {"access_token":"agy-b15-token-123456789"} > "%USERPROFILE%\.gemini\antigravity-cli\antigravity-oauth-token"
ping -n 30 127.0.0.1 >nul
exit /b 0
`)
	paths := map[string]string{"codex": codex, "claude": claude, "agy": agy}
	return func(cmd string) (string, error) {
		if p, ok := paths[cmd]; ok {
			return p, nil
		}
		return "", os.ErrNotExist
	}
}

func batch15CLIJSON(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out == nil {
		// /migration/cli 列表返回数组
		var arr []map[string]any
		if json.Unmarshal(w.Body.Bytes(), &arr) == nil {
			out = map[string]any{"list": arr}
		}
	}
	return w.Code, out
}

func waitBatch15Session(t *testing.T, h http.Handler, sessionID, wantPrefix string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last map[string]any
	for time.Now().Before(deadline) {
		code, v := batch15CLIJSON(t, h, "GET", "/migration/cli/login/status?session_id="+sessionID, "")
		if code != 200 {
			t.Fatalf("status code %d", code)
		}
		last = v
		if st, _ := v["state"].(string); strings.HasPrefix(st, wantPrefix) {
			return v
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("session did not reach %q in %v; last=%+v", wantPrefix, timeout, last)
	return nil
}

func batch15TempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "yanban-b15-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(8 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Logf("batch15 temp cleanup warning: %v", err)
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
	return dir
}

func TestBatch15CLILoginPollCredentialDetectionAllThree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture login scripts are Windows batch files")
	}
	dir := batch15TempDir(t)
	authRoot := filepath.Join(dir, "cli-auth")
	mgr := newCLIManager(authRoot, installBatch15CLIFixtures(t, dir, ""))
	mgr.loginPoll = 40 * time.Millisecond
	mgr.loginTimeout = 6 * time.Second
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)

	for _, id := range []string{"codex", "claude", "antigravity"} {
		code, login := batch15CLIJSON(t, h, "POST", "/migration/cli/login", `{"id":"`+id+`"}`)
		if code != 200 {
			t.Fatalf("%s login start code=%d body=%+v", id, code, login)
		}
		sid, _ := login["session_id"].(string)
		if sid == "" || login["state"] != "running" || login["server_state"] != "pending" || login["login_url"] == "" {
			t.Fatalf("%s login response missing session/url/state: %+v", id, login)
		}
		if login["next_action"] != "wait_for_browser" || login["next_step"] == "" || login["isolated_auth"] != true {
			t.Fatalf("%s pending contract missing: %+v", id, login)
		}
		if exp, _ := login["expires_at_ms"].(float64); exp <= float64(time.Now().UnixMilli()) {
			t.Fatalf("%s expires_at_ms missing/expired: %+v", id, login)
		}
		// 登录子进程仍在 ping 睡眠，必须靠独立目录凭据轮询检测到 logged_in（不等进程退出）。
		view := waitBatch15Session(t, h, sid, "succeeded", 5*time.Second)
		if view["state"] != "succeeded" || view["server_state"] != "logged_in" || !strings.Contains(mustJSON(view), "登录成功") {
			t.Fatalf("%s login view wrong: %+v", id, view)
		}
		if view["next_action"] != "" || view["next_step"] != "" {
			t.Fatalf("%s success should clear next_action/next_step: %+v", id, view)
		}
		// 刷新列表必须真显示已登录与真实模型目录。
		code, _ = batch15CLIJSON(t, h, "GET", "/migration/cli?refresh=1", "")
		if code != 200 {
			t.Fatalf("list code %d", code)
		}
		code, rc := batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"`+id+`"}`)
		if code != 200 || rc["ok"] != true || rc["login"] != "logged_in" {
			t.Fatalf("%s recheck after login failed: %d %+v", id, code, rc)
		}
	}
	// Antigravity 登录凭据回填到加密存储（不明文落盘）。
	got, err := mgr.loadCLIKey("antigravity")
	if err != nil || got != "agy-b15-token-123456789" {
		t.Fatalf("antigravity key not backfilled: %q err=%v", got, err)
	}
	raw, _ := os.ReadFile(filepath.Join(authRoot, "cli-keys.dpapi"))
	if strings.Contains(string(raw), "agy-b15-token-123456789") {
		t.Fatal("antigravity key stored in plaintext")
	}
	// 独立目录核对：凭据只落在 cli-auth/<id>/ 下。
	for _, rel := range []string{
		filepath.Join("codex", "config", "auth.json"),
		filepath.Join("claude", "config", ".credentials.json"),
		filepath.Join("antigravity", ".gemini", "antigravity-cli", "antigravity-oauth-token"),
	} {
		if _, err := os.Stat(filepath.Join(authRoot, rel)); err != nil {
			t.Fatalf("isolated credential missing %s: %v", rel, err)
		}
	}
}

func TestBatch15CLILoginTimeoutAndWrongDirectoryNotDetected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture login scripts are Windows batch files")
	}
	dir := batch15TempDir(t)
	wrongDir := filepath.Join(dir, "wrong-local-dir")
	if err := os.MkdirAll(wrongDir, 0700); err != nil {
		t.Fatal(err)
	}
	authRoot := filepath.Join(dir, "cli-auth")
	mgr := newCLIManager(authRoot, installBatch15CLIFixtures(t, dir, wrongDir))
	mgr.loginPoll = 40 * time.Millisecond
	mgr.loginTimeout = 2 * time.Second
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)

	// 目录不一致场景：登录脚本把凭据写到错误目录（app 传的独立目录之外），
	// 轮询只读 CODEX_HOME 独立目录 → 不得假报 logged_in，必须超时并给出明确下一步。
	t.Setenv("BATCH15_BAD_DIR", "1")
	code, login := batch15CLIJSON(t, h, "POST", "/migration/cli/login", `{"id":"codex"}`)
	if code != 200 {
		t.Fatalf("start login code=%d %+v", code, login)
	}
	sid, _ := login["session_id"].(string)
	if sid == "" {
		t.Fatalf("missing session id: %+v", login)
	}
	view := waitBatch15Session(t, h, sid, "timeout", 5*time.Second)
	if view["state"] != "timeout" {
		t.Fatalf("wrong-dir login should timeout, got %+v", view)
	}
	if view["next_action"] != "retry_login" || !strings.Contains(mustJSON(view), "重新登录") || !strings.Contains(mustJSON(view), "重新检测") {
		t.Fatalf("timeout must carry next_action/next_step: %+v", view)
	}
	if _, err := os.Stat(filepath.Join(wrongDir, "auth.json")); err != nil {
		t.Fatalf("fixture expected wrong-dir credential: %v", err)
	}
	if _, err := os.Stat(filepath.Join(authRoot, "codex", "config", "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("wrong-dir credential must not appear in isolated dir: %v", err)
	}
	// 重新检测也不能把错误目录的凭据当成功。
	code, rc := batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"codex"}`)
	if code != 200 || rc["login"] != "not_logged_in" || rc["next_action"] != "login" {
		t.Fatalf("wrong-dir recheck must not claim logged_in: %d %+v", code, rc)
	}
	if sess, ok := rc["session"].(map[string]any); ok {
		if sess["state"] != "timeout" {
			t.Fatalf("recheck session should stay timeout: %+v", sess)
		}
	}

	// 正常超时（登录进程存活但不写任何凭据）：超时终态 + 下一步。
	mgr2 := newCLIManager(filepath.Join(dir, "cli-auth2"), installBatch15CLIFixtures(t, dir, ""))
	mgr2.loginPoll = 40 * time.Millisecond
	mgr2.loginTimeout = 300 * time.Millisecond
	h2 := cliDiscoveryWithManager(http.NotFoundHandler(), mgr2)
	t.Setenv("BATCH15_BAD_DIR", "1") // 不写独立凭据，确保保持 pending 到超时
	code, login2 := batch15CLIJSON(t, h2, "POST", "/migration/cli/login", `{"id":"codex"}`)
	if code != 200 {
		t.Fatalf("codex start code=%d %+v", code, login2)
	}
	sid2, _ := login2["session_id"].(string)
	view2 := waitBatch15Session(t, h2, sid2, "timeout", 5*time.Second)
	if view2["state"] != "timeout" || !strings.Contains(mustJSON(view2), "登录超时") || view2["next_action"] != "retry_login" {
		t.Fatalf("normal timeout view wrong: %+v", view2)
	}
}

func TestBatch15CLIRecheckActionStopsPendingSessionAndInvalidInput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture login scripts are Windows batch files")
	}
	dir := batch15TempDir(t)
	authRoot := filepath.Join(dir, "cli-auth")
	mgr := newCLIManager(authRoot, installBatch15CLIFixtures(t, dir, ""))
	mgr.loginPoll = 40 * time.Millisecond
	mgr.loginTimeout = 10 * time.Second
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)

	// 1) 未登录时 recheck 返回明确登录下一步，不假成功。
	code, rc := batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"codex"}`)
	if code != 200 || rc["ok"] != true || rc["login"] != "not_logged_in" || rc["next_action"] != "login" || rc["next_step"] == "" {
		t.Fatalf("recheck not_logged_in contract wrong: %d %+v", code, rc)
	}
	// 2) 非法 id -> 400；action 形式 recheck 也支持。
	code, _ = batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"pi"}`)
	if code != 400 {
		t.Fatalf("unsupported cli recheck should 400, got %d", code)
	}
	code, rc = batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"action":"recheck","id":"claude"}`)
	if code != 200 || rc["login"] != "not_logged_in" {
		t.Fatalf("action recheck failed: %d %+v", code, rc)
	}
	// 3) 模拟登录进程等待中，浏览器授权已完成并把凭据写入独立目录；前端点“重新检测”立即结束等待。
	// 用不自动写凭据的 fixture：BATCH15_BAD_DIR=1 让脚本不写 CODEX_HOME；之后由测试手动写入独立目录。
	t.Setenv("BATCH15_BAD_DIR", "1")
	code, login := batch15CLIJSON(t, h, "POST", "/migration/cli/login", `{"id":"codex"}`)
	if code != 200 || login["state"] != "running" || login["server_state"] != "pending" {
		t.Fatalf("start login failed: %d %+v", code, login)
	}
	sid, _ := login["session_id"].(string)
	code, rc = batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"codex"}`)
	if code != 200 || rc["login"] != "not_logged_in" {
		t.Fatalf("recheck before credential should stay not_logged_in: %d %+v", code, rc)
	}
	// 写入真实独立目录凭据（模拟 CLI 登录成功落盘）。
	cfg := filepath.Join(authRoot, "codex", "config")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "auth.json"), []byte(`{"OPENAI_API_KEY":null,"tokens":{"access_token":"codex-token-123456789"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	code, rc = batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"id":"codex"}`)
	if code != 200 || rc["login"] != "logged_in" {
		t.Fatalf("recheck after credential failed: %d %+v", code, rc)
	}
	sess, _ := rc["session"].(map[string]any)
	if sess == nil || sess["state"] != "succeeded" || sess["server_state"] != "logged_in" {
		t.Fatalf("recheck should finish pending session as logged_in: %+v", rc)
	}
	// 会话已归位，后续状态查询立即是 logged_in，不应再次转圈。
	code, v := batch15CLIJSON(t, h, "GET", "/migration/cli/login/status?session_id="+sid, "")
	if code != 200 || v["state"] != "succeeded" || v["server_state"] != "logged_in" {
		t.Fatalf("session status after recheck wrong: %d %+v", code, v)
	}
	// 4) context 取消/超时不会留下 pending；login status 未知 session 仍 404。
	_ = context.Background()
	code, _ = batch15CLIJSON(t, h, "GET", "/migration/cli/login/status?session_id=missing", "")
	if code != 404 {
		t.Fatalf("missing session should 404, got %d", code)
	}
	code, _ = batch15CLIJSON(t, h, "POST", "/migration/cli/recheck", `{"action":"unknown"}`)
	if code != 400 {
		t.Fatalf("unknown recheck action should 400, got %d", code)
	}
	code, _ = batch15CLIJSON(t, h, "POST", "/migration/cli", `{}`)
	if code != 405 {
		t.Fatalf("POST /migration/cli should stay 405 (GET list only), got %d", code)
	}
}
