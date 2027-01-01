package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func batch8WriteBatch(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	if err := os.WriteFile(p, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBatch8CLIHiddenFlagAuditAndIsolationStates(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows hidden window flags")
	}
	ctx := context.Background()
	dir := t.TempDir()
	cmdFile := batch8WriteBatch(t, dir, "fake-cli.cmd", "@echo off\r\necho 1\r\n")

	// 1) 枚举生产启动helper，逐项断言 Windows 隐藏窗口标志。
	checkHidden := func(name string, cmd *exec.Cmd) {
		t.Helper()
		if cmd == nil || cmd.SysProcAttr == nil {
			t.Fatalf("%s: SysProcAttr missing", name)
		}
		if !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
			t.Fatalf("%s: not hidden/no-window: %+v", name, cmd.SysProcAttr)
		}
	}
	// GUI 定位（explorer /select）只禁控制台、不藏窗口：CREATE_NO_WINDOW 置位且 HideWindow 不置位。
	guiCmd := exec.Command("explorer.exe", "/select,C:\\tmp\\x")
	noConsoleWindow(guiCmd)
	if guiCmd.SysProcAttr == nil || guiCmd.SysProcAttr.CreationFlags&0x08000000 == 0 || guiCmd.SysProcAttr.HideWindow {
		t.Fatalf("noConsoleWindow flags wrong: %+v", guiCmd.SysProcAttr)
	}
	checkHidden("hiddenCommand(.cmd)", hiddenCommand(ctx, cmdFile))
	checkHidden("hiddenCommand(.exe)", hiddenCommand(ctx, `C:\Windows\System32\cmd.exe`, "/c", "exit 0"))
	cd := &windowsControlDriver{powershell: "powershell.exe"}
	checkHidden("control.run/capture", cd.newCommand(ctx, "Write-Output 1"))
	voice := &pythonVoiceRunner{python: "python.exe"}
	checkHidden("voice.python", voice.newCommand(ctx, "python.exe", "speak.py"))

	// 静态审计全仓生产 Go 文件中的所有 exec.Command/CommandContext 启动点：
	// 每个点必须在同一处或相邻 6 行内调用 hideConsole / hiddenCommand，或显式设置
	// HideWindow/CREATE_NO_WINDOW；非 Windows 实现的 platform_other / cli_other 除外。
	allowedFiles := map[string]bool{
		"wails_voice_call.go": true, "wails_voice_pack_local.go": true, // PowerShell、GPU 探测及语音包命令均调用 hideConsole
		"wails_rea.go":         true, // 探测和 MCP 两处均调用 hideConsole
		"wails_cli_windows.go": true, "wails_control.go": true, "wails_voice.go": true,
		"wails_tts_tencent.go":          true, // BATCH15: nvidia-smi GPU 检测（hideConsole 隐藏窗口）
		"wails_exec_sandbox.go":         true,
		"wails_update_start_windows.go": true, "wails_update_launch_windows.go": true,
		"installer/platform_windows.go": true, "wails_cli_other.go": true, "installer/platform_other.go": true,
		"wails_artifacts_ui.go": true, "wails_personal_productivity.go": true, // git/cargo --version：noConsoleWindow // explorer/open/xdg-open GUI 定位：noConsoleWindow 只加 CREATE_NO_WINDOW，不 HideWindow 藏文件夹窗口
		"wails_platform_settings_windows.go": true, // BATCH16: Windows settings page opened via hidden system protocol handler

		"wails_project_folder.go": true, // open project folder via explorer/open/xdg-open with noConsoleWindow

	}
	entries, e := os.ReadDir(".")
	if e != nil {
		t.Fatal(e)
	}
	execRe := regexp.MustCompile(`exec\.Command(Context)?\(`)
	foundFiles := map[string]bool{}
	var inspect func(file, text string)
	inspect = func(file, text string) {
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if !execRe.MatchString(line) || strings.Contains(line, "//") && !strings.Contains(line, "exec.Command") {
				continue
			}
			foundFiles[file] = true
			end := min(len(lines), i+7)
			window := strings.Join(lines[i:end], "\n")
			ok := strings.Contains(window, "hideConsole") || strings.Contains(window, "hiddenCommand") ||
				strings.Contains(window, "noConsoleWindow") ||
				strings.Contains(window, "HideWindow") || strings.Contains(window, "0x08000000") ||
				strings.Contains(window, "CREATE_NO_WINDOW") || file == "wails_cli_other.go" || file == "installer/platform_other.go"
			if !ok {
				t.Fatalf("uncovered exec.Command launch point %s:%d: %s", file, i+1, strings.TrimSpace(line))
			}
			if !allowedFiles[file] {
				t.Fatalf("unexpected new exec launch file %s:%d — audit list must be updated", file, i+1)
			}
		}
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		raw, _ := os.ReadFile(ent.Name())
		inspect(ent.Name(), string(raw))
	}
	if raw, e := os.ReadFile(filepath.Join("installer", "platform_windows.go")); e == nil {
		inspect("installer/platform_windows.go", string(raw))
	}
	for _, must := range []string{"wails_cli_windows.go", "wails_control.go", "wails_voice.go", "wails_update_start_windows.go", "wails_update_launch_windows.go", "installer/platform_windows.go"} {
		if !foundFiles[must] {
			t.Fatalf("expected launch point file not enumerated: %s", must)
		}
	}

	// 2) 隔离授权目录：Codex/Claude/Antigravity 互不重叠，且不指向用户默认目录。
	authRoot := filepath.Join(t.TempDir(), "cli-auth")
	mgr := newCLIManager(authRoot, nil)
	userHome, _ := os.UserHomeDir()
	sentinel := filepath.Join(t.TempDir(), "user-default-sentinel")
	for _, spec := range cliSpecs {
		home := mgr.homeDir(spec.id)
		rel, re := filepath.Rel(authRoot, home)
		if re != nil || rel == "." || strings.HasPrefix(rel, "..") {
			t.Fatalf("%s auth dir escaped root: %s", spec.id, home)
		}
		for _, bad := range []string{filepath.Join(userHome, ".codex"), filepath.Join(userHome, ".claude"), filepath.Join(userHome, ".gemini"), userHome} {
			if filepath.Clean(home) == filepath.Clean(bad) || strings.HasPrefix(filepath.Clean(home)+string(filepath.Separator), filepath.Clean(bad)+string(filepath.Separator)) && bad != userHome {
				t.Fatalf("%s auth dir overlaps user default %s: %s", spec.id, bad, home)
			}
		}
	}
	homes := map[string]string{}
	for _, spec := range cliSpecs {
		h := filepath.Clean(mgr.homeDir(spec.id))
		for id, old := range homes {
			if old == h {
				t.Fatalf("%s and %s share auth dir %s", spec.id, id, h)
			}
		}
		homes[spec.id] = h
	}
	t.Setenv("CLAUDE_CONFIG_DIR", sentinel)
	t.Setenv("CODEX_HOME", sentinel)
	envKeys := func(env []string) map[string]string {
		m := map[string]string{}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			m[strings.ToUpper(k)] = v
		}
		return m
	}
	claude := envKeys(mgr.isolatedEnv("claude"))
	codex := envKeys(mgr.isolatedEnv("codex"))
	agy := envKeys(mgr.isolatedEnv("antigravity"))
	if claude["CLAUDE_CONFIG_DIR"] == sentinel || !strings.HasPrefix(claude["CLAUDE_CONFIG_DIR"], mgr.homeDir("claude")) {
		t.Fatalf("claude config not isolated: %q", claude["CLAUDE_CONFIG_DIR"])
	}
	if codex["CODEX_HOME"] == sentinel || !strings.HasPrefix(codex["CODEX_HOME"], mgr.homeDir("codex")) {
		t.Fatalf("codex home not isolated: %q", codex["CODEX_HOME"])
	}
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		if agy[k] == sentinel || !strings.HasPrefix(agy[k], mgr.homeDir("antigravity")) {
			t.Fatalf("antigravity %s not isolated: %q", k, agy[k])
		}
	}
	if def := defaultCLIAuthRoot(); !strings.Contains(filepath.ToSlash(def), "cn.yanban.app/cli-auth") || strings.Contains(filepath.ToSlash(def), "/.codex") || strings.Contains(filepath.ToSlash(def), "/.claude") {
		t.Fatalf("default auth root unexpected: %s", def)
	}

	// 3) 未安装 / 已安装未登录 / 已登录 三种状态如实区分，next_action 明确。
	notInstalledMgr := newCLIManager(authRoot, func(string) (string, error) { return "", exec.ErrNotFound })
	ni := notInstalledMgr.probe(ctx, cliSpecs[0])
	if ni.Login != "not_installed" || ni.Installed || ni.Usable || ni.NextAction != "install" || len(ni.Models) != 0 {
		t.Fatalf("not installed state wrong: %+v", ni)
	}

	notLoginFile := batch8WriteBatch(t, dir, "codex-notlogin.cmd", `@echo off
if "%1"=="--version" (echo codex 9.9.9 & exit /b 0)
if "%1"=="login" if "%2"=="status" (echo Not logged in & exit /b 1)
if "%1"=="debug" if "%2"=="models" (echo {"models":[]} & exit /b 0)
exit /b 1
`)
	nlMgr := newCLIManager(authRoot, func(cmd string) (string, error) {
		if cmd == "codex" {
			return notLoginFile, nil
		}
		return "", exec.ErrNotFound
	})
	nl := nlMgr.probe(ctx, cliSpecs[0])
	if nl.Login != "not_logged_in" || !nl.Installed || nl.Usable || nl.NextAction != "login" || nl.NextStep == "" || nl.Version != "9.9.9" {
		t.Fatalf("not logged in state wrong: %+v", nl)
	}

	loginFile := batch8WriteBatch(t, dir, "codex-login.cmd", `@echo off
if "%1"=="--version" (echo codex 9.9.9 & exit /b 0)
if "%1"=="login" if "%2"=="status" (echo Logged in as tester & exit /b 0)
if "%1"=="debug" if "%2"=="models" (echo {"models":[{"slug":"mock-model","display_name":"Mock Model","visibility":"list"}]} & exit /b 0)
exit /b 1
`)
	lMgr := newCLIManager(authRoot, func(cmd string) (string, error) {
		if cmd == "codex" {
			return loginFile, nil
		}
		return "", exec.ErrNotFound
	})
	li := lMgr.probe(ctx, cliSpecs[0])
	if li.Login != "logged_in" || !li.Installed || !li.Usable || len(li.Models) != 1 || li.Models[0].ID != "mock-model" || li.NextAction != "" {
		t.Fatalf("logged in state wrong: %+v", li)
	}
}

func waitBatch8Sandbox(t *testing.T, eco *ecosystemService, runID string, timeout time.Duration) sandboxRun {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		rec, ok := eco.sandboxRunnerValue().status(runID)
		if ok && rec.Status != "queued" && rec.Status != "running" {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("sandbox run %s still %q after %s", runID, rec.Status, timeout)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestBatch8SandboxArtifactsTimeoutCancelQueueAndBounds(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows batch sandbox fixtures")
	}
	eco, _, _, _, skills, dir := newTestEcosystem(t)
	scriptsDir := filepath.Join(dir, "fixtures")
	_ = os.MkdirAll(scriptsDir, 0700)

	// 正常交付产物：输出文件登记 path/size/sha256；stdout 脱敏后落盘。
	normalScript := batch8WriteBatch(t, scriptsDir, "deliver.cmd", `@echo off
echo 交付完成
echo 我的手机号 13800138000 邮箱 someone@example.com > "%YANBAN_ARTIFACT_DIR%\note.txt"
echo expert-result> "%YANBAN_ARTIFACT_DIR%\result.txt"
exit /b 0
`)
	raw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(
		`{"kind":"expert","expert_id":"hydrogeochemistry","task_id":"task-normal","script_path":%q,"timeout_seconds":10,"wait":true}`, normalScript))
	if e != nil {
		t.Fatalf("run normal: %v", e)
	}
	rep := raw.(map[string]any)
	run := rep["run"].(sandboxRun)
	if run.Status != "completed" || run.ErrorCode != "" || len(run.Artifacts) == 0 {
		t.Fatalf("normal run wrong: %+v", run)
	}
	foundResult := false
	for _, a := range run.Artifacts {
		st, err := os.Stat(a.Path)
		if err != nil || st.Size() != a.Size || a.Size == 0 || len(a.SHA256) != 64 {
			t.Fatalf("artifact not real/registered: %+v err=%v", a, err)
		}
		sha, _ := fileSHA256(a.Path)
		if sha != a.SHA256 {
			t.Fatalf("artifact sha mismatch: %s %s", sha, a.SHA256)
		}
		if a.Name == "result.txt" {
			foundResult = true
		}
	}
	if !foundResult {
		t.Fatalf("result.txt artifact missing: %+v", run.Artifacts)
	}
	// stdout 与产物内容/账本不得出现敏感原值
	if strings.Contains(run.StdoutTail, "13800138000") || strings.Contains(run.StdoutTail, "someone@example.com") {
		t.Fatalf("stdout leaked PII: %q", run.StdoutTail)
	}
	if strings.Contains(fmt.Sprint(rep), "13800138000") {
		t.Fatalf("action response leaked PII: %v", rep)
	}
	ledgerRaw, _ := os.ReadFile(eco.sandboxRunnerValue().ledgerPath)
	if strings.Contains(string(ledgerRaw), "13800138000") || strings.Contains(string(ledgerRaw), "someone@example.com") {
		t.Fatalf("sandbox ledger leaked PII")
	}
	// 重启后账本/产物可查
	eco2 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json")}, &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	st, e := ecoAction(t, eco2, "sandbox_task_status", fmt.Sprintf(`{"task_id":"task-normal"}`))
	if e != nil || st.(map[string]any)["run"].(sandboxRun).Status != "completed" {
		t.Fatalf("restart sandbox status: %v %v", st, e)
	}
	// 不存在专家/脚本明确报错
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"no-such-expert","script_path":%q,"wait":true}`, normalScript)); e == nil || !strings.Contains(e.Error(), "expert_not_found") {
		t.Fatalf("unknown expert should reject: %v", e)
	}

	// 失败脚本：结构化 error_code script_failed + exit_code，stderr 脱敏。
	failScript := batch8WriteBatch(t, scriptsDir, "fail.cmd", `@echo off
echo 错误里有手机号 13900139000 1>&2
exit /b 7
`)
	failRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, failScript))
	if e != nil {
		t.Fatal(e)
	}
	failRun := failRaw.(map[string]any)["run"].(sandboxRun)
	if failRun.Status != "failed" || failRun.ErrorCode != "script_failed" || failRun.ExitCode != 7 || strings.Contains(failRun.StderrTail, "13900139000") || strings.Contains(failRun.Error, "13900139000") {
		t.Fatalf("failed run wrong: %+v", failRun)
	}

	// 输出有界：超过 64KB 截断并标记，落盘 tail 不超 8KB。
	bigScript := batch8WriteBatch(t, scriptsDir, "big.cmd", `@echo off
for /L %%i in (1,1,3000) do echo 012345678901234567890123456789012345678901234567890123456789
exit /b 0
`)
	bigRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, bigScript))
	if e != nil {
		t.Fatal(e)
	}
	bigRun := bigRaw.(map[string]any)["run"].(sandboxRun)
	if bigRun.Status != "completed" || !bigRun.StdoutTruncated || bigRun.StdoutBytes <= 65536 || len(bigRun.StdoutTail) > 8192 {
		t.Fatalf("bounded stdout wrong: status=%s truncated=%v bytes=%d tail=%d", bigRun.Status, bigRun.StdoutTruncated, bigRun.StdoutBytes, len(bigRun.StdoutTail))
	}

	// 超时硬上限：进程树真杀净，子进程稍后写文件不得出现。
	marker := filepath.Join(dir, "child_alive.txt")
	_ = os.Remove(marker)
	treeScript := batch8WriteBatch(t, scriptsDir, "tree.cmd", fmt.Sprintf(`@echo off
start "" /b powershell.exe -NoProfile -WindowStyle Hidden -Command "Start-Sleep -Milliseconds 1800; Set-Content -Path '%s' -Value alive"
ping -n 20 127.0.0.1 > nul
`, marker))
	t0 := time.Now()
	treeRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"timeout_seconds":1,"wait":true}`, treeScript))
	if e != nil {
		t.Fatal(e)
	}
	treeRun := treeRaw.(map[string]any)["run"].(sandboxRun)
	if treeRun.Status != "timeout" || treeRun.ErrorCode != "timeout" || time.Since(t0) > 6*time.Second {
		t.Fatalf("timeout run wrong: %+v elapsed=%s", treeRun, time.Since(t0))
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("grandchild process survived timeout and wrote marker %s", marker)
	}

	// 用户取消：运行中任务被取消，进程终止且不产生产物。
	cancelArt := filepath.Join(dir, "should_not_exist.txt")
	cancelScript := batch8WriteBatch(t, scriptsDir, "cancel.cmd", fmt.Sprintf(`@echo off
ping -n 10 127.0.0.1 > nul
echo late > "%s"
`, cancelArt))
	cRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"timeout_seconds":30}`, cancelScript))
	if e != nil {
		t.Fatal(e)
	}
	cancelID := cRaw.(map[string]any)["run_id"].(string)
	time.Sleep(250 * time.Millisecond)
	cancelResp, e := ecoAction(t, eco, "cancel_sandbox_task", fmt.Sprintf(`{"run_id":%q}`, cancelID))
	if e != nil {
		t.Fatalf("cancel: %v", e)
	}
	if got := cancelResp.(map[string]any)["run"].(sandboxRun); got.Status != "canceled" || got.ErrorCode != "canceled" {
		t.Fatalf("cancel status wrong: %+v", got)
	}
	time.Sleep(250 * time.Millisecond)
	if _, err := os.Stat(cancelArt); err == nil {
		t.Fatalf("cancelled script still produced artifact")
	}

	// 并发资源：同 resource 后到排队（不并发写坏）；conflict 模式明确报 resource_conflict；无关联任务并行。
	sharedOut := filepath.Join(dir, "shared_log.txt")
	lockScript := batch8WriteBatch(t, scriptsDir, "lock.cmd", fmt.Sprintf(`@echo off
echo start-%%YANBAN_RUN_ID%% >> "%s"
ping -n 2 127.0.0.1 > nul
echo end-%%YANBAN_RUN_ID%% >> "%s"
`, sharedOut, sharedOut))
	r1raw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"resource":"file:shared","timeout_seconds":10}`, lockScript))
	if e != nil {
		t.Fatal(e)
	}
	r1id := r1raw.(map[string]any)["run_id"].(string)
	time.Sleep(120 * time.Millisecond)
	// conflict 模式：资源被占 → 明确报错
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"resource":"file:shared","conflict":"conflict","timeout_seconds":10}`, lockScript)); e == nil || !strings.Contains(e.Error(), "resource_conflict") {
		t.Fatalf("conflict mode should reject with resource_conflict: %v", e)
	}
	// 默认 queue：排队等待前一个结束后串行执行
	r2raw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"resource":"file:shared","timeout_seconds":10}`, lockScript))
	if e != nil {
		t.Fatal(e)
	}
	r2id := r2raw.(map[string]any)["run_id"].(string)
	r1 := waitBatch8Sandbox(t, eco, r1id, 5*time.Second)
	r2 := waitBatch8Sandbox(t, eco, r2id, 8*time.Second)
	if r1.Status != "completed" || r2.Status != "completed" || r2.ResourceWaitMillis <= 0 || r2.StartedAtMS < r1.FinishedAtMS {
		t.Fatalf("resource queue order wrong: r1=%+v r2=%+v", r1, r2)
	}
	logRaw, _ := os.ReadFile(sharedOut)
	lines := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], r1id) || !strings.Contains(lines[1], r1id) || !strings.Contains(lines[2], r2id) || !strings.Contains(lines[3], r2id) {
		t.Fatalf("shared resource interleaved writes: %q", string(logRaw))
	}
	// 无关联任务并行（不共用 resource）
	parScript := batch8WriteBatch(t, scriptsDir, "par.cmd", "@echo off\r\nping -n 3 127.0.0.1 > nul\r\nexit /b 0\r\n")
	startPar := time.Now()
	p1raw, _ := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"timeout_seconds":10}`, parScript))
	p2raw, _ := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"timeout_seconds":10}`, parScript))
	p1 := waitBatch8Sandbox(t, eco, p1raw.(map[string]any)["run_id"].(string), 8*time.Second)
	p2 := waitBatch8Sandbox(t, eco, p2raw.(map[string]any)["run_id"].(string), 8*time.Second)
	if p1.Status != "completed" || p2.Status != "completed" {
		t.Fatalf("parallel runs failed: %+v %+v", p1, p2)
	}
	if time.Since(startPar) > 5*time.Second {
		t.Fatalf("unrelated tasks did not run in parallel: %s", time.Since(startPar))
	}

	// 技能脚本：默认不启用；显式启用后只允许执行技能清单内脚本并登记产物。
	skillBody := "---\nname: run-demo\ndescription: 沙箱测试技能\n---\n执行脚本交付结果。\n"
	info, e := skills.installSkillPackage(skillPackageInfo{
		Kind: "folder", Location: "fixture", Files: map[string][]byte{
			"SKILL.md":        []byte(skillBody),
			"scripts/run.cmd": []byte("@echo off\r\necho from-skill > \"%YANBAN_ARTIFACT_DIR%\\skill-out.txt\"\r\nexit /b 0\r\n"),
		},
	})
	if e != nil || !hasString(info.Scripts, "scripts/run.cmd") || info.ScriptsEnabled {
		t.Fatalf("skill install fixture: %+v err=%v", info, e)
	}
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"skill","skill_id":%q,"script":"scripts/run.cmd","wait":true}`, info.ID)); e == nil || !strings.Contains(e.Error(), "script_disabled") {
		t.Fatalf("skill scripts must default disabled: %v", e)
	}
	if _, e := ecoAction(t, eco, "set_skill_scripts_enabled", fmt.Sprintf(`{"skill_id":%q,"enabled":true}`, info.ID)); e != nil {
		t.Fatal(e)
	}
	skRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"skill","skill_id":%q,"script":"scripts/run.cmd","wait":true}`, info.ID))
	if e != nil {
		t.Fatal(e)
	}
	skRun := skRaw.(map[string]any)["run"].(sandboxRun)
	if skRun.Status != "completed" || len(skRun.Artifacts) != 1 || skRun.Artifacts[0].Name != "skill-out.txt" {
		t.Fatalf("skill script run wrong: %+v", skRun)
	}
}

var _ = json.Marshal
