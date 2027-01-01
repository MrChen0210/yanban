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

// 性能回归：CLI 探测与登录验证链路的耗时上限。
// 旧实现：probe 内三个子进程串行、list 三个 CLI 串行、提交授权码固定阻塞 1.5 秒、
// 登录轮询 750ms 一拍且每拍都起子进程、收尾等子进程 2 秒再串行 probe，整条
// 「粘贴授权码 → 显示登录成功」链路通常要 5–10 秒；以下断言把上限钉在显著更小的值，
// 防止串行化或固定等待回归。

func writePerfCLIFixture(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name+".cmd")
	if err := os.WriteFile(p, []byte("@echo off\r\n"+body+"\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCLIProbeAndListRunSubprocessesInParallel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture scripts are Windows batch files")
	}
	dir := t.TempDir()
	// 每个子命令 sleep ~1 秒（ping -n 2）。串行时单 CLI 探测 ≥3 秒、三 CLI ≥9 秒；
	// 并行后单 CLI ≈1 秒、三 CLI ≈1 秒。
	slowBody := strings.Join([]string{
		`if "%1"=="--version" (ping -n 2 127.0.0.1 >nul & echo tool 1.2.3 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="status" (ping -n 2 127.0.0.1 >nul & echo Not logged in & exit /b 1)`,
		`if "%1"=="auth" if "%2"=="status" (ping -n 2 127.0.0.1 >nul & echo {"loggedIn":false} & exit /b 0)`,
		`if "%1"=="login" if "%2"=="--status" (ping -n 2 127.0.0.1 >nul & exit /b 1)`,
		`if "%1"=="debug" (ping -n 2 127.0.0.1 >nul & echo {"models":[]} & exit /b 0)`,
		`if "%1"=="--help" (ping -n 2 127.0.0.1 >nul & echo help & exit /b 0)`,
		`if "%1"=="models" (ping -n 2 127.0.0.1 >nul & exit /b 0)`,
		`exit /b 1`,
	}, "\r\n")
	paths := map[string]string{}
	for _, name := range []string{"codex", "claude", "agy"} {
		paths[name] = writePerfCLIFixture(t, dir, name, slowBody)
	}
	mgr := newCLIManager(filepath.Join(dir, "cli-auth"), func(cmd string) (string, error) {
		if p, ok := paths[cmd]; ok {
			return p, nil
		}
		return "", os.ErrNotExist
	})

	start := time.Now()
	row := mgr.probe(context.Background(), cliSpecs[0])
	if d := time.Since(start); d > 2200*time.Millisecond {
		t.Fatalf("probe took %v, want ≤2.2s (three ~1s subprocesses must run in parallel)", d)
	}
	if !row.Detected || row.Version != "1.2.3" {
		t.Fatalf("probe result wrong: %+v", row)
	}

	start = time.Now()
	rows := mgr.list(context.Background(), true)
	if d := time.Since(start); d > 2600*time.Millisecond {
		t.Fatalf("list took %v, want ≤2.6s (three CLIs ~1s each must probe in parallel)", d)
	}
	if len(rows) != 3 || !rows[0].Detected || !rows[1].Detected || !rows[2].Detected {
		t.Fatalf("list result wrong: %+v", rows)
	}
}

func TestCLILoginInputReturnsImmediatelyAndFastDetect(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fixture scripts are Windows batch files")
	}
	dir := t.TempDir()
	body := strings.Join([]string{
		`if "%1"=="--version" (echo codex-cli 1.0.0 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="status" goto status`,
		`if "%1"=="debug" (echo {"models":[{"slug":"gpt-perf","display_name":"GPT Perf","visibility":"list"}]} & exit /b 0)`,
		`if "%1"=="login" goto login`,
		`exit /b 1`,
		`:status`,
		`if exist "%CODEX_HOME%\auth.json" goto in`,
		`echo Not logged in`,
		`exit /b 1`,
		`:in`,
		`echo Logged in using ChatGPT`,
		`exit /b 0`,
		`:login`,
		`echo https://example.test/oauth?state=perf`,
		`set /p CODE=`,
		`if not exist "%CODEX_HOME%" mkdir "%CODEX_HOME%"`,
		`echo {"OPENAI_API_KEY":null,"tokens":{"access_token":"perf-token-123456789"}} > "%CODEX_HOME%\auth.json"`,
		`ping -n 30 127.0.0.1 >nul`,
		`exit /b 0`,
	}, "\r\n")
	codexPath := writePerfCLIFixture(t, dir, "codex", body)
	mgr := newCLIManager(filepath.Join(dir, "cli-auth"), func(cmd string) (string, error) {
		if cmd == "codex" {
			return codexPath, nil
		}
		return "", os.ErrNotExist
	})
	// 故意不缩短 loginPoll / loginFastPoll：验证默认真实参数下的速度。
	h := cliDiscoveryWithManager(http.NotFoundHandler(), mgr)
	postJSON := func(path, body string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	rec, login := postJSON("/migration/cli/login", `{"id":"codex"}`)
	if rec.Code != 200 {
		t.Fatalf("login start: %d %s", rec.Code, rec.Body.String())
	}
	sid, _ := login["session_id"].(string)
	if sid == "" {
		t.Fatalf("missing session id: %+v", login)
	}
	defer mgr.cancelLogin("codex", sid)

	// 1) 提交授权码必须立即返回（旧实现固定 Sleep 1.5s）。
	submitStart := time.Now()
	rec, _ = postJSON("/migration/cli/login/input", `{"id":"`+sid+`","text":"good-code"}`)
	submitCost := time.Since(submitStart)
	if rec.Code != 200 {
		t.Fatalf("login input: %d %s", rec.Code, rec.Body.String())
	}
	if submitCost > 500*time.Millisecond {
		t.Fatalf("login input took %v, want ≤500ms (must not block on fixed sleeps)", submitCost)
	}

	// 2) 从提交到 succeeded 的整条验证链路：旧实现 ≥4 秒，这里要求 ≤2.5 秒。
	deadline := time.Now().Add(2500 * time.Millisecond)
	finalState := ""
	for time.Now().Before(deadline) {
		req := httptest.NewRequest("GET", "/migration/cli/login/status?id="+sid, nil)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		var v map[string]any
		_ = json.Unmarshal(r.Body.Bytes(), &v)
		if st, _ := v["state"].(string); st == "succeeded" || st == "failed" {
			finalState = st
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	total := time.Since(submitStart)
	if finalState != "succeeded" {
		t.Fatalf("login did not succeed via fast polling, state=%q after %v", finalState, total)
	}
	if total > 2500*time.Millisecond {
		t.Fatalf("submit→succeeded took %v, want ≤2.5s", total)
	}
}
