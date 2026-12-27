package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func batch9LinkDir(t *testing.T, target, link string) bool {
	t.Helper()
	if e := os.Symlink(target, link); e == nil {
		return true
	} else {
		// 当前环境无符号链接权限时可能留下空占位/部分链接，先清掉再试目录 junction。
		if _, se := os.Lstat(link); se == nil {
			_ = os.Remove(link)
		}
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
		hideConsole(cmd)
		if out, e := cmd.CombinedOutput(); e == nil {
			if _, se := os.Lstat(link); se == nil {
				return true
			}
		} else {
			t.Logf("mklink /J failed: %v out=%q", e, string(out))
		}
	}
	return false
}

func TestBatch9SandboxPathEnvArtifactBoundaries(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows batch sandbox fixtures")
	}
	eco, _, _, _, skills, dir := newTestEcosystem(t)
	scriptsDir := filepath.Join(dir, "fixtures")
	_ = os.MkdirAll(scriptsDir, 0700)
	runner := eco.sandboxRunnerValue()

	// 1) 专家脚本路径 ../ 穿越 → 结构化 path_traversal。
	normal := batch8WriteBatch(t, scriptsDir, "ok.cmd", "@echo off\r\necho ok > \"%YANBAN_ARTIFACT_DIR%\\ok.txt\"\r\nexit /b 0\r\n")
	traversal := scriptsDir + `\sub\..\..\fixtures\ok.cmd`
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, traversal)); e == nil || !strings.Contains(e.Error(), "path_traversal") {
		t.Fatalf("../ traversal should be rejected with path_traversal: %v", e)
	}
	// 直接脚本相对路径同样拒绝穿越与绝对路径。
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"custom","script_path":%q,"wait":true}`, `..\..\Windows\System32\cmd.exe`)); e == nil || !strings.Contains(e.Error(), "path_traversal") {
		t.Fatalf("relative traversal should be rejected: %v", e)
	}

	// 2) junction / symlink 目录逃逸 → 结构化 symlink_escape（无权限创建链接则跳过该子断言并记录）。
	extDir := filepath.Join(t.TempDir(), "external")
	_ = os.MkdirAll(extDir, 0700)
	extScript := batch8WriteBatch(t, extDir, "ext.cmd", "@echo off\r\necho escaped > \"%YANBAN_ARTIFACT_DIR%\\escaped.txt\"\r\nexit /b 0\r\n")
	linkDir := filepath.Join(scriptsDir, "linkdir")
	if batch9LinkDir(t, extDir, linkDir) {
		linkScript := filepath.Join(linkDir, "ext.cmd")
		if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, linkScript)); e == nil || !strings.Contains(e.Error(), "symlink_escape") {
			t.Fatalf("junction script path should be rejected with symlink_escape: %v", e)
		}
		// 技能包 files/scripts 为 junction -> 同样拒绝。
		skillBody := "---\nname: junction-skill\ndescription: junction escape fixture\n---\n测试链接逃逸拒绝。\n"
		info, e := skills.installSkillPackage(skillPackageInfo{Kind: "folder", Location: "fixture", Files: map[string][]byte{
			"SKILL.md":        []byte(skillBody),
			"scripts/ext.cmd": []byte("@echo off\r\nexit /b 0\r\n"),
		}})
		if e != nil {
			t.Fatal(e)
		}
		fileRoot := filepath.Join(skills.root, info.Key, "files")
		_ = os.RemoveAll(filepath.Join(fileRoot, "scripts"))
		if batch9LinkDir(t, extDir, filepath.Join(fileRoot, "scripts")) {
			_, _ = ecoAction(t, eco, "set_skill_scripts_enabled", fmt.Sprintf(`{"skill_id":%q,"enabled":true}`, info.ID))
			if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"skill","skill_id":%q,"script":"scripts/ext.cmd","wait":true}`, info.ID)); e == nil || !strings.Contains(e.Error(), "symlink_escape") {
				t.Fatalf("skill junction script should be rejected with symlink_escape: %v", e)
			}
		}
	} else {
		t.Log("junction/symlink creation unavailable in this environment; path escape via link not exercised")
	}

	// 3) 技能清单外脚本 + 路径穿越。
	skillBody := "---\nname: boundary-skill\ndescription: 沙箱边界测试技能\n---\n只允许清单内脚本。\n"
	info, e := skills.installSkillPackage(skillPackageInfo{Kind: "folder", Location: "fixture", Files: map[string][]byte{
		"SKILL.md":        []byte(skillBody),
		"scripts/run.cmd": []byte("@echo off\r\necho in-manifest > \"%YANBAN_ARTIFACT_DIR%\\m.txt\"\r\nexit /b 0\r\n"),
	}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "set_skill_scripts_enabled", fmt.Sprintf(`{"skill_id":%q,"enabled":true}`, info.ID)); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"skill","skill_id":%q,"script":"scripts/other.cmd","wait":true}`, info.ID)); e == nil || !strings.Contains(e.Error(), "script_not_found") {
		t.Fatalf("skill script outside manifest should reject: %v", e)
	}
	if _, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"skill","skill_id":%q,"script":"scripts/../scripts/run.cmd","wait":true}`, info.ID)); e == nil || !strings.Contains(e.Error(), "path_traversal") {
		t.Fatalf("skill script traversal should reject with path_traversal: %v", e)
	}

	// 4) 子进程环境变量白名单：宿主密钥变量不透传；注入变量与工作目录可见。
	t.Setenv("OPENAI_API_KEY", "sk-batch9-host-secret-1234567890")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-batch9-host-secret")
	envScript := batch8WriteBatch(t, scriptsDir, "env.cmd", "@echo off\r\n> \"%YANBAN_ARTIFACT_DIR%\\env.txt\" echo key=[%OPENAI_API_KEY%]\r\n>> \"%YANBAN_ARTIFACT_DIR%\\env.txt\" echo aws=[%AWS_SECRET_ACCESS_KEY%]\r\n>> \"%YANBAN_ARTIFACT_DIR%\\env.txt\" echo sandbox=[%YANBAN_SANDBOX%]\r\n>> \"%YANBAN_ARTIFACT_DIR%\\env.txt\" echo home=[%HOME%]\r\n>> \"%YANBAN_ARTIFACT_DIR%\\env.txt\" echo cwd=[%CD%]\r\nexit /b 0\r\n")
	envRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, envScript))
	if e != nil {
		t.Fatal(e)
	}
	envRun := envRaw.(map[string]any)["run"].(sandboxRun)
	envBytes, _ := os.ReadFile(filepath.Join(envRun.ArtifactDir, "env.txt"))
	envText := strings.ReplaceAll(string(envBytes), "\r\n", "\n")
	if strings.Contains(envText, "sk-batch9-host-secret") || strings.Contains(envText, "aws-batch9-host-secret") {
		t.Fatalf("host secret env leaked to sandbox child: %q", envText)
	}
	if !strings.Contains(envText, "key=[]") || !strings.Contains(envText, "aws=[]") || !strings.Contains(envText, "sandbox=[1]") {
		t.Fatalf("env whitelist/injected vars wrong: %q", envText)
	}
	if !strings.Contains(envText, "home=["+envRun.WorkDir+"]") || !strings.Contains(envText, "cwd=["+envRun.WorkDir+"]") {
		t.Fatalf("sandbox workdir isolation not visible: %q", envText)
	}
	// 脚本哈希登记：执行前计算并落账。
	sha, _ := fileSHA256(normal)
	if envRun.ScriptSHA256 == "" || len(envRun.ScriptSHA256) != 64 || envRun.ScriptSize <= 0 {
		t.Fatalf("script hash not registered: %+v", envRun)
	}
	_ = sha

	// 5) 产物目录外写入（工作目录）：明确标记 artifacts_outside，不冒充已登记产物。
	outsideScript := batch8WriteBatch(t, scriptsDir, "outside.cmd", "@echo off\r\necho out > outside.txt\r\necho in > \"%YANBAN_ARTIFACT_DIR%\\in.txt\"\r\nexit /b 0\r\n")
	outRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, outsideScript))
	if e != nil {
		t.Fatal(e)
	}
	outRun := outRaw.(map[string]any)["run"].(sandboxRun)
	if !outRun.ArtifactDirViolation || len(outRun.ArtifactsOutside) != 1 || outRun.ArtifactsOutside[0].Name != "outside.txt" || len(outRun.Artifacts) != 1 || outRun.Artifacts[0].Name != "in.txt" {
		t.Fatalf("out-of-artifact-dir write not marked correctly: %+v", outRun)
	}
	if len(outRun.ArtifactViolations) == 0 || !strings.Contains(strings.Join(outRun.ArtifactViolations, "|"), "out_of_artifact_dir:outside.txt") {
		t.Fatalf("outside violation detail missing: %+v", outRun.ArtifactViolations)
	}

	// 6) 单产物大小上限：拒绝登记并返回结构化 artifact_too_large。
	runner.mu.Lock()
	runner.maxArtifactBytes = 120
	runner.maxTotalArtifactBytes = 10000
	runner.mu.Unlock()
	bigScript := batch8WriteBatch(t, scriptsDir, "bigart.cmd", "@echo off\r\n(for /L %%i in (1,1,40) do @echo 0123456789)> \"%YANBAN_ARTIFACT_DIR%\\big.txt\"\r\necho small > \"%YANBAN_ARTIFACT_DIR%\\small.txt\"\r\nexit /b 0\r\n")
	bigRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, bigScript))
	if e != nil {
		t.Fatal(e)
	}
	bigRun := bigRaw.(map[string]any)["run"].(sandboxRun)
	if bigRun.Status != "failed" || bigRun.ErrorCode != "artifact_too_large" || len(bigRun.Artifacts) != 1 || bigRun.Artifacts[0].Name != "small.txt" {
		t.Fatalf("oversized artifact should fail with artifact_too_large and exclude big file: %+v", bigRun)
	}
	if !strings.Contains(strings.Join(bigRun.ArtifactViolations, "|"), "artifact_too_large:big.txt") {
		t.Fatalf("artifact_too_large violation missing: %+v", bigRun.ArtifactViolations)
	}

	// 7) 总产物大小上限：artifact_total_too_large。
	runner.mu.Lock()
	runner.maxArtifactBytes = 1000
	runner.maxTotalArtifactBytes = 100
	runner.mu.Unlock()
	totalScript := batch8WriteBatch(t, scriptsDir, "totalart.cmd", "@echo off\r\n(for /L %%i in (1,1,6) do @echo 0123456789)> \"%YANBAN_ARTIFACT_DIR%\\a.txt\"\r\n(for /L %%i in (1,1,6) do @echo 0123456789)> \"%YANBAN_ARTIFACT_DIR%\\b.txt\"\r\n(for /L %%i in (1,1,6) do @echo 0123456789)> \"%YANBAN_ARTIFACT_DIR%\\c.txt\"\r\nexit /b 0\r\n")
	totalRaw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"wait":true}`, totalScript))
	if e != nil {
		t.Fatal(e)
	}
	totalRun := totalRaw.(map[string]any)["run"].(sandboxRun)
	if totalRun.Status != "failed" || totalRun.ErrorCode != "artifact_total_too_large" || len(totalRun.Artifacts) != 1 {
		t.Fatalf("total artifact cap should fail with artifact_total_too_large: %+v", totalRun)
	}
	runner.mu.Lock()
	runner.maxArtifactBytes = sandboxMaxArtifactBytes
	runner.maxTotalArtifactBytes = sandboxMaxTotalArtifactBytes
	runner.mu.Unlock()

	// 8) 执行前脚本哈希变化：排队期间脚本被改写，执行时拒绝（script_changed）。
	lockScript := batch8WriteBatch(t, scriptsDir, "lockhash.cmd", "@echo off\r\nping -n 2 127.0.0.1 > nul\r\nexit /b 0\r\n")
	queueScript := batch8WriteBatch(t, scriptsDir, "queuehash.cmd", "@echo off\r\necho v1 > \"%YANBAN_ARTIFACT_DIR%\\v.txt\"\r\nexit /b 0\r\n")
	r1raw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"resource":"file:hashlock","timeout_seconds":10}`, lockScript))
	if e != nil {
		t.Fatal(e)
	}
	r1id := r1raw.(map[string]any)["run_id"].(string)
	deadline := time.Now().Add(3 * time.Second)
	for {
		rec, ok := runner.status(r1id)
		if ok && rec.Status == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("first lock run never started: %+v", rec)
		}
		time.Sleep(20 * time.Millisecond)
	}
	r2raw, e := ecoAction(t, eco, "run_sandbox_task", fmt.Sprintf(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":%q,"resource":"file:hashlock","timeout_seconds":10}`, queueScript))
	if e != nil {
		t.Fatal(e)
	}
	r2id := r2raw.(map[string]any)["run_id"].(string)
	// 改写排队中脚本内容（哈希变化）。
	_ = os.WriteFile(queueScript, []byte("@echo off\r\necho v2-changed > \"%YANBAN_ARTIFACT_DIR%\\v2.txt\"\r\nexit /b 0\r\n"), 0600)
	r2 := waitBatch8Sandbox(t, eco, r2id, 8*time.Second)
	if r2.Status != "failed" || r2.ErrorCode != "script_changed" {
		t.Fatalf("script changed before execution should fail script_changed: %+v", r2)
	}
	_ = extScript
}
