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

func writeCLIFixture(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name+".cmd")
	if e := os.WriteFile(p, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	return p
}

func installFixtureCLIs(t *testing.T, dir string) (look func(string) (string, error)) {
	t.Helper()
	codex := writeCLIFixture(t, dir, "codex", `@echo off
if "%1"=="--version" goto ver
if "%1"=="debug" goto models
if "%1"=="login" if "%2"=="status" goto status
if "%1"=="exec" goto exec
exit /b 1
:ver
echo codex-cli 9.9.9
exit /b 0
:models
echo {"models":[{"slug":"gpt-real","display_name":"GPT Real","visibility":"list"},{"slug":"hidden-x","display_name":"Hidden","visibility":"hide"}]}
exit /b 0
:status
echo Logged in using ChatGPT
exit /b 0
:exec
echo {"type":"item.completed","item":{"type":"agent_message","text":"codex real reply"}}
exit /b 0
`)
	claude := writeCLIFixture(t, dir, "claude", `@echo off
if "%1"=="--version" goto ver
if "%1"=="auth" if "%2"=="status" goto status
if "%1"=="--help" goto help
if "%1"=="-p" goto print
exit /b 1
:ver
echo 2.3.4 (Claude Code)
exit /b 0
:status
echo {"loggedIn":true,"authMethod":"oauth"}
exit /b 0
:help
echo   --model ^<model^>  Model for the current session. Use an alias ^(e.g.
echo                         'fable', 'opus', or 'sonnet'^) or a full name.
echo   --other  something
exit /b 0
:print
echo {"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"claude real "}}}
echo {"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"reply"}}}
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
echo claude-4-pro
exit /b 0
:login
echo https://example.test/oauth?state=abc123
set /p CODE=
if "%CODE%"=="good-code" goto ok
exit /b 3
:ok
if not exist "%USERPROFILE%\.gemini\antigravity-cli" mkdir "%USERPROFILE%\.gemini\antigravity-cli"
echo {"access_token":"agy-token-123456789"} > "%USERPROFILE%\.gemini\antigravity-cli\antigravity-oauth-token"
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

func TestCLIProbeLoginKeyBackfillAndChatWithFixtures(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture login scripts are Windows batch files")
	}
	dir := t.TempDir()
	authRoot := filepath.Join(dir, "cli-auth")
	mgr := newCLIManager(authRoot, installFixtureCLIs(t, dir))

	// 1. 真探活：版本、登录、真实模型目录（隐藏模型被过滤）
	list := mgr.list(context.Background(), true)
	if len(list) != 3 {
		t.Fatal(list)
	}
	byID := map[string]supportedCLI{}
	for _, row := range list {
		byID[row.ID] = row
	}
	if c := byID["codex"]; !c.Detected || !c.Usable || c.Login != "logged_in" || c.Version != "9.9.9" || len(c.Models) != 1 || c.Models[0].ID != "gpt-real" {
		t.Fatalf("codex: %+v", c)
	}
	if c := byID["claude"]; !c.Usable || len(c.Models) != 3 || c.Models[0].ID != "fable" || c.Models[2].ID != "sonnet" {
		t.Fatalf("claude: %+v", c)
	}
	if a := byID["antigravity"]; !a.Detected || a.Usable || a.Login != "not_logged_in" {
		t.Fatalf("antigravity before login: %+v", a)
	}

	// 2. 独立授权目录：不挤本地/系统已有登录目录
	t.Setenv("CLAUDE_CONFIG_DIR", "/local/claude/must-not-be-used")
	env := mgr.isolatedEnv("claude")
	foundClaude := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR="+filepath.Join(authRoot, "claude")) {
				t.Fatalf("claude config dir not isolated: %s", kv)
			}
			foundClaude = true
		}
	}
	if !foundClaude {
		t.Fatal("missing isolated CLAUDE_CONFIG_DIR")
	}
	envAgy := mgr.isolatedEnv("antigravity")
	isolatedHome := false
	for _, kv := range envAgy {
		if strings.HasPrefix(kv, "USERPROFILE=") && strings.HasPrefix(kv, "USERPROFILE="+filepath.Join(authRoot, "antigravity")) {
			isolatedHome = true
		}
	}
	if !isolatedHome {
		t.Fatal("antigravity home not isolated")
	}

	// 3. 登录流程全后台（HideWindow）+ URL 下发 + 输入授权码 + Antigravity key 回填
	cmd := hiddenCommand(context.Background(), filepath.Join(dir, "agy.cmd"), "login")
	if runtime.GOOS == "windows" && (cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&0x08000000 == 0) {
		t.Fatal("login process is not hidden/no-window")
	}
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := post("/migration/cli/login", `{"id":"antigravity"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var login map[string]any
	if json.Unmarshal(w.Body.Bytes(), &login) != nil || login["login_url"] != "https://example.test/oauth?state=abc123" || login["state"] != "running" || login["server_state"] != "pending" {
		t.Fatalf("login start: %s", w.Body.String())
	}
	sessionID, _ := login["session_id"].(string)
	w = post("/migration/cli/login/input", `{"id":"antigravity","session_id":"`+sessionID+`","code":"good-code"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	finalState := ""
	for time.Now().Before(deadline) {
		r := httptest.NewRequest("GET", "/migration/cli/login/status?session_id="+sessionID, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		finalState, _ = v["state"].(string)
		if finalState == "logged_in" || finalState == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if finalState != "logged_in" {
		t.Fatalf("antigravity login state = %q", finalState)
	}
	refresh := httptest.NewRecorder()
	h.ServeHTTP(refresh, httptest.NewRequest("GET", "/migration/cli?refresh=1", nil))
	var after []supportedCLI
	if json.Unmarshal(refresh.Body.Bytes(), &after) != nil {
		t.Fatal(refresh.Body.String())
	}
	var agyRow supportedCLI
	for _, row := range after {
		if row.ID == "antigravity" {
			agyRow = row
		}
	}
	if !agyRow.Usable || !agyRow.HasKey || !agyRow.KeyBackfilled || agyRow.KeySource != "antigravity-login" || len(agyRow.Models) != 2 || agyRow.Models[0].ID != "gemini-pro-1" {
		t.Fatalf("antigravity after login: %+v", agyRow)
	}
	// key 真回填进 DPAPI 凭据存储（明文不落盘），不改本地 ~/.gemini
	if got, e := mgr.loadCLIKey("antigravity"); e != nil || got != "agy-token-123456789" {
		t.Fatalf("backfilled key = %q err=%v", got, e)
	}
	raw, _ := os.ReadFile(filepath.Join(authRoot, "cli-keys.dpapi"))
	if strings.Contains(string(raw), "agy-token-123456789") {
		t.Fatal("cli key stored in plaintext")
	}
	if _, e := os.Stat(filepath.Join(authRoot, "antigravity", ".gemini", "antigravity-cli", "antigravity-oauth-token")); e != nil {
		t.Fatal("token not written into isolated home")
	}

	// 4. CLI 真跑聊天：codex exec --json 与 claude stream-json 都能返回真实输出
	hub := newModelHub(nil, nil, nil, mgr)
	cat := hub.catalog(context.Background(), true)
	if !strings.Contains(mustJSON(cat), `"id":"cli:codex:gpt-real"`) || !strings.Contains(mustJSON(cat), `"id":"cli:antigravity:gemini-pro-1"`) {
		t.Fatalf("cli models missing from hub catalog: %s", mustJSON(cat))
	}
	for _, tc := range []struct{ id, want string }{
		{"cli:codex:gpt-real", "codex real reply"},
		{"cli:claude:sonnet", "claude real reply"},
	} {
		model, e := hub.resolveModel(context.Background(), tc.id)
		if e != nil {
			t.Fatal(tc.id, e)
		}
		got, e := model.reply(context.Background(), []chatMessage{{Role: "user", Content: "hi"}})
		if e != nil || got != tc.want {
			t.Fatalf("%s => %q err=%v", tc.id, got, e)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
