package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// CLI 探测缓存性能回归：
// 旧实现：每 8 秒缓存过期（以及登录/复检 invalidate）后，/migration/cli 与 /migration/models
// 要等三个 CLI 全部探测完才返回；Antigravity 的 `agy models` 联网取目录实测约 5.5 秒，
// 导致每次打开模型弹层/设置模型页，Codex 都要跟着等 5 秒以上才出现。
// 新实现：按 CLI 行级缓存 + 磁盘快照 + 过期后台刷新；冷启动最多等 400ms 先返回已完成的
// Codex，慢 CLI 后台补齐；重启后直接从磁盘快照秒回。

func writeCLICacheFixture(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name+".cmd")
	if err := os.WriteFile(p, []byte("@echo off\r\n"+body+"\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func fastCodexBody(model string) string {
	return strings.Join([]string{
		`if "%1"=="--version" (echo codex-cli 9.9.9 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="status" (echo Logged in using ChatGPT & exit /b 0)`,
		`if "%1"=="debug" (echo {"models":[{"slug":"` + model + `","display_name":"` + model + `","visibility":"list","service_tiers":[{"id":"priority","name":"Fast","description":"2x speed, increased usage"}]}]} & exit /b 0)`,
		`exit /b 1`,
	}, "\r\n")
}

// slowAgyBody 的 models 子命令 sleep 约 3 秒，模拟真实机器上 Antigravity 联网取目录的慢探测。
func slowAgyBody() string {
	return strings.Join([]string{
		`if "%1"=="--version" (echo 1.6.7 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="--status" (echo Signed in & exit /b 0)`,
		`if "%1"=="models" (ping -n 4 127.0.0.1 >nul & echo gemini-4-neon-high	Gemini Neon High & exit /b 0)`,
		`exit /b 1`,
	}, "\r\n")
}

func fastAgyBody() string {
	return strings.Join([]string{
		`if "%1"=="--version" (echo 1.6.7 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="--status" (echo Signed in & exit /b 0)`,
		`if "%1"=="models" (echo gemini-4-neon-high	Gemini Neon High & exit /b 0)`,
		`exit /b 1`,
	}, "\r\n")
}

func waitCLIRow(t *testing.T, mgr *cliManager, id string, timeout time.Duration, check func(supportedCLI) bool) supportedCLI {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		row, ok := mgr.cache[id]
		mgr.mu.Unlock()
		if ok && check(row) {
			return row
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("CLI row %s not ready within %v", id, timeout)
	return supportedCLI{}
}

func requireWindowsFixtures(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("fixture scripts are Windows batch files")
	}
}

func TestCLIColdListReturnsCodexWithoutWaitingSlowAgy(t *testing.T) {
	requireWindowsFixtures(t)
	dir := t.TempDir()
	codex := writeCLICacheFixture(t, dir, "codex", fastCodexBody("gpt-cache-test"))
	agy := writeCLICacheFixture(t, dir, "agy", slowAgyBody())
	look := func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codex, nil
		case "agy":
			return agy, nil
		}
		return "", os.ErrNotExist
	}
	authRoot := filepath.Join(dir, "cli-auth")
	mgr := newCLIManager(authRoot, look)

	start := time.Now()
	rows := mgr.list(context.Background(), false)
	elapsed := time.Since(start)
	if elapsed > 1100*time.Millisecond {
		t.Fatalf("cold list waited %v (slow agy fixture ~3s must not block codex)", elapsed)
	}
	byID := map[string]supportedCLI{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if c, ok := byID["codex"]; !ok || c.Login != "logged_in" || len(c.Models) != 1 || c.Models[0].ID != "gpt-cache-test" {
		t.Fatalf("codex must be returned immediately from cold list: %+v", byID["codex"])
	}
	if len(mgr.pendingIDs()) == 0 {
		t.Fatalf("slow agy should still be pending after cold list")
	}

	// 后台补齐 Antigravity 并落盘；随后列表立即命中缓存。
	ag := waitCLIRow(t, mgr, "antigravity", 5*time.Second, func(r supportedCLI) bool {
		return r.Login == "logged_in" && len(r.Models) == 1 && r.Models[0].ID == "gemini-4-neon"
	})
	if ag.Models[0].DefaultEffort == "" || len(ag.Models[0].Efforts) == 0 {
		t.Fatalf("background agy row lost merged efforts: %+v", ag.Models[0])
	}
	start = time.Now()
	rows = mgr.list(context.Background(), false)
	if warm := time.Since(start); warm > 100*time.Millisecond {
		t.Fatalf("warm list took %v, want ≤100ms", warm)
	}
	if len(rows) != 3 {
		t.Fatalf("warm list rows=%d want 3", len(rows))
	}
	if _, err := os.Stat(filepath.Join(authRoot, "cli-status-cache.json")); err != nil {
		t.Fatalf("cli status snapshot not persisted: %v", err)
	}

	hub := newModelHub(nil, nil, nil, mgr)
	cat := hub.catalog(context.Background(), false)
	if len(cat.PendingCLI) != 0 {
		t.Fatalf("catalog should have no pending CLI after warmup: %v", cat.PendingCLI)
	}
	foundCodex, foundAgy := false, false
	for _, m := range cat.Models {
		if m.ID == "cli:codex:gpt-cache-test" {
			foundCodex = len(m.ServiceTiers) == 1
		}
		if m.ID == "cli:antigravity:gemini-4-neon" {
			foundAgy = true
		}
	}
	if !foundCodex || !foundAgy {
		t.Fatalf("catalog missing cli models: codex=%v agy=%v", foundCodex, foundAgy)
	}
}

func TestCLIStatusSnapshotLoadsInstantlyAfterRestart(t *testing.T) {
	requireWindowsFixtures(t)
	dir := t.TempDir()
	codexFast := writeCLICacheFixture(t, dir, "codex-fast", fastCodexBody("gpt-snap"))
	codexSlow := writeCLICacheFixture(t, dir, "codex-slow", strings.Join([]string{
		`ping -n 4 127.0.0.1 >nul`,
		`if "%1"=="--version" (echo codex-cli 9.9.9 & exit /b 0)`,
		`if "%1"=="login" if "%2"=="status" (echo Logged in using ChatGPT & exit /b 0)`,
		`if "%1"=="debug" (echo {"models":[{"slug":"gpt-snap","display_name":"gpt-snap","visibility":"list"}]} & exit /b 0)`,
		`exit /b 1`,
	}, "\r\n"))
	agyFast := writeCLICacheFixture(t, dir, "agy-fast", fastAgyBody())
	authRoot := filepath.Join(dir, "cli-auth")

	// 第一次运行：同步探测并把状态/模型写入磁盘快照。
	mgr1 := newCLIManager(authRoot, func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codexFast, nil
		case "agy":
			return agyFast, nil
		}
		return "", os.ErrNotExist
	})
	rows := mgr1.list(context.Background(), true)
	if len(rows) != 3 || rows[0].Models == nil || len(rows[0].Models) != 1 {
		t.Fatalf("first sync probe wrong: %+v", rows)
	}

	// 模拟应用重启：新 manager 只有磁盘快照，且本机 codex 探测脚本故意变慢（每次子进程 sleep ~3s）。
	// 重启后首次列表必须直接秒回快照里的 Codex 模型，不等待任何子进程。
	mgr2 := newCLIManager(authRoot, func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codexSlow, nil
		case "agy":
			return agyFast, nil
		}
		return "", os.ErrNotExist
	})
	start := time.Now()
	rows = mgr2.list(context.Background(), false)
	elapsed := time.Since(start)
	if elapsed > 150*time.Millisecond {
		t.Fatalf("restart list took %v, snapshot must return instantly", elapsed)
	}
	var codex supportedCLI
	for _, r := range rows {
		if r.ID == "codex" {
			codex = r
		}
	}
	if len(codex.Models) != 1 || codex.Models[0].ID != "gpt-snap" || codex.Login != "logged_in" {
		t.Fatalf("snapshot codex row wrong: %+v", codex)
	}
	// 磁盘快照反序列化后 Antigravity 合并档位快照也要恢复（对话时要用）。
	if m, ok := mgr2.antigravityModel("gemini-4-neon"); !ok || len(m.Efforts) == 0 {
		t.Fatalf("antigravity model snapshot not restored: %+v ok=%v", m, ok)
	}
}

func TestCLIStaleSnapshotReturnsImmediatelyAndRefreshesInBackground(t *testing.T) {
	requireWindowsFixtures(t)
	dir := t.TempDir()
	codexOld := writeCLICacheFixture(t, dir, "codex-old", fastCodexBody("gpt-old"))
	codexNew := writeCLICacheFixture(t, dir, "codex-new", fastCodexBody("gpt-new"))
	agyFast := writeCLICacheFixture(t, dir, "agy-fast", fastAgyBody())
	authRoot := filepath.Join(dir, "cli-auth")
	look := func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codexOld, nil
		case "agy":
			return agyFast, nil
		}
		return "", os.ErrNotExist
	}
	mgr := newCLIManager(authRoot, look)
	mgr.list(context.Background(), true)

	// 把 codex 行标成已过期：列表应立即返回旧快照，同时后台刷新成新模型。
	mgr.mu.Lock()
	mgr.cacheRowAt["codex"] = time.Now().Add(-2 * cliProbeTTL)
	mgr.mu.Unlock()
	mgr.look = func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codexNew, nil
		case "agy":
			return agyFast, nil
		}
		return "", os.ErrNotExist
	}
	start := time.Now()
	rows := mgr.list(context.Background(), false)
	if stale := time.Since(start); stale > 80*time.Millisecond {
		t.Fatalf("stale list blocked for %v, must return cached snapshot immediately", stale)
	}
	if len(rows) != 3 || rows[0].Models[0].ID != "gpt-old" {
		t.Fatalf("stale list should return cached old row: %+v", rows)
	}
	updated := waitCLIRow(t, mgr, "codex", 3*time.Second, func(r supportedCLI) bool {
		return len(r.Models) == 1 && r.Models[0].ID == "gpt-new"
	})
	if updated.Login != "logged_in" {
		t.Fatalf("background refresh row wrong: %+v", updated)
	}
}

func TestCLIRecheckSingleKeepsOtherRowsCached(t *testing.T) {
	requireWindowsFixtures(t)
	dir := t.TempDir()
	codex := writeCLICacheFixture(t, dir, "codex", fastCodexBody("gpt-recheck"))
	agySlow := writeCLICacheFixture(t, dir, "agy", slowAgyBody())
	look := func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codex, nil
		case "agy":
			return agySlow, nil
		}
		return "", os.ErrNotExist
	}
	mgr := newCLIManager(filepath.Join(dir, "cli-auth"), look)
	mgr.list(context.Background(), true)
	// 单通道复检只重探 codex；Antigravity 缓存不能被清空，否则下一次列表又等 3 秒。
	start := time.Now()
	out, err := mgr.recheck(context.Background(), "codex")
	if err != nil || out["login"] != "logged_in" {
		t.Fatalf("recheck codex: %v %+v", err, out)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("codex recheck took %v, should only probe codex", elapsed)
	}
	start = time.Now()
	rows := mgr.list(context.Background(), false)
	if elapsed := time.Since(start); elapsed > 80*time.Millisecond {
		t.Fatalf("list after single recheck took %v, other CLI rows must stay cached", elapsed)
	}
	if len(rows) != 3 {
		t.Fatalf("after recheck rows=%d want 3", len(rows))
	}
}

func TestCLICatalogReportsPendingCLIWhileSlowProbeRuns(t *testing.T) {
	requireWindowsFixtures(t)
	dir := t.TempDir()
	codex := writeCLICacheFixture(t, dir, "codex", fastCodexBody("gpt-pending"))
	agy := writeCLICacheFixture(t, dir, "agy", slowAgyBody())
	mgr := newCLIManager(filepath.Join(dir, "cli-auth"), func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return codex, nil
		case "agy":
			return agy, nil
		}
		return "", os.ErrNotExist
	})
	hub := newModelHub(nil, nil, nil, mgr)
	start := time.Now()
	cat := hub.catalog(context.Background(), false)
	if elapsed := time.Since(start); elapsed > 1100*time.Millisecond {
		t.Fatalf("catalog cold took %v, codex must not wait for slow agy", elapsed)
	}
	sawCodex := false
	for _, m := range cat.Models {
		if m.ID == "cli:codex:gpt-pending" {
			sawCodex = true
		}
	}
	if !sawCodex {
		t.Fatalf("catalog missing codex while agy pending: %+v pending=%v", cat.Models, cat.PendingCLI)
	}
	pendingAgy := false
	for _, id := range cat.PendingCLI {
		if id == "antigravity" {
			pendingAgy = true
		}
	}
	if !pendingAgy {
		t.Fatalf("catalog pending_cli=%v must include antigravity", cat.PendingCLI)
	}
	waitCLIRow(t, mgr, "antigravity", 5*time.Second, func(r supportedCLI) bool { return len(r.Models) > 0 })
	cat2 := hub.catalog(context.Background(), false)
	if len(cat2.PendingCLI) != 0 {
		t.Fatalf("pending_cli should clear after background probe: %v", cat2.PendingCLI)
	}
}
