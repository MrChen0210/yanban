package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func batch10ProcessesByMarker(marker string) []string {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		fmt.Sprintf("Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -like '*%s*' } | ForEach-Object { \"$($_.ProcessId)|$($_.Name)|$($_.CommandLine)\" }", marker))
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var rows []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			rows = append(rows, line)
		}
	}
	return rows
}

func batch10WaitNoMarker(t *testing.T, marker string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if rows := batch10ProcessesByMarker(marker); len(rows) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	rows := batch10ProcessesByMarker(marker)
	if len(rows) > 0 {
		// 测试自清理：仅清理命令行明确包含本次唯一 marker 的子进程，避免污染后续测试。
		for _, row := range rows {
			parts := strings.SplitN(row, "|", 3)
			if len(parts) >= 1 {
				kill := exec.Command("taskkill.exe", "/PID", parts[0], "/T", "/F")
				hideConsole(kill)
				_ = kill.Run()
			}
		}
		t.Fatalf("orphan processes remain for marker %s: %v", marker, rows)
	}
}

func TestBatch10SandboxWindowsJobIsolation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows Job Object test")
	}
	eco, _, _, _, _, dir := newTestEcosystem(t)
	scriptsDir := filepath.Join(dir, "b10fixtures")
	_ = os.MkdirAll(scriptsDir, 0o700)
	runner := eco.sandboxRunnerValue()
	run := func(req map[string]any) sandboxRun {
		t.Helper()
		req["wait"] = true
		raw := mustJSONString(req)
		res, e := ecoAction(t, eco, "run_sandbox_task", raw)
		if e != nil {
			t.Fatalf("run_sandbox_task: %v", e)
		}
		return res.(map[string]any)["run"].(sandboxRun)
	}

	// 1) 正常脚本不受影响：Job 成功隔离并记录实测上限/峰值。
	normal := batch8WriteBatch(t, scriptsDir, "job-ok.cmd", "@echo off\r\necho job-ok > \"%YANBAN_ARTIFACT_DIR%\\job-ok.txt\"\r\nexit /b 0\r\n")
	okRun := run(map[string]any{"kind": "expert", "expert_id": "hydrogeochemistry", "script_path": normal, "timeout_seconds": 20})
	if okRun.Status != "completed" || okRun.ErrorCode != "" {
		t.Fatalf("normal script under job failed: %+v", okRun)
	}
	if okRun.JobCapability != "windows_job_object" || !okRun.JobIsolated || okRun.JobDegraded || okRun.JobDegradeReason != "" {
		t.Fatalf("job isolation status wrong: %+v", okRun)
	}
	if okRun.JobMaxProcesses == 0 || okRun.JobMaxMemoryBytes == 0 || okRun.JobPeakProcesses == 0 {
		t.Fatalf("job limits/stats not recorded: %+v", okRun)
	}
	if data, err := os.ReadFile(filepath.Join(okRun.ArtifactDir, "job-ok.txt")); err != nil || !strings.Contains(string(data), "job-ok") {
		t.Fatalf("normal artifact missing: %v %q", err, data)
	}

	// 2) 超时整树终止：脚本派生后台孙进程；超时后 Job 终止整树且无孤儿残留。
	markerOrphan := fmt.Sprintf("YANBAN_B10_ORPHAN_%d", time.Now().UnixNano())
	orphanScript := batch8WriteBatch(t, scriptsDir, "orphan-timeout.cmd", fmt.Sprintf(
		"@echo off\r\nstart \"\" /b cmd.exe /c \"ping -n 40 127.0.0.1 >nul & rem %s\"\r\necho started > \"%%YANBAN_ARTIFACT_DIR%%\\started.txt\"\r\nping -n 40 127.0.0.1 >nul\r\nexit /b 0\r\n",
		markerOrphan))
	toRun := run(map[string]any{"kind": "expert", "expert_id": "hydrogeochemistry", "script_path": orphanScript, "timeout_seconds": 1})
	if toRun.Status != "timeout" || toRun.ErrorCode != "timeout" {
		t.Fatalf("timeout status wrong: %+v", toRun)
	}
	if toRun.JobTermination != "job_object" || !toRun.JobIsolated {
		t.Fatalf("timeout must terminate via Job Object: %+v", toRun)
	}
	batch10WaitNoMarker(t, markerOrphan, 5*time.Second)

	// 3) 进程数上限：超进程数被 Job 限制并返回结构化 process_limit_exceeded。
	//    先给 runner 设置 1 个进程上限，PowerShell 自身占 1，尝试派生子进程应失败。
	//    峰值口径（BATCH11 复验根因）：Windows 在尝试关联被拒绝的子进程时会瞬时把
	//    ActiveProcesses 计到 limit+1，直到被拒进程退出且句柄全关才回落；这不是真正
	//    同时活跃 2 个进程。生产 stats() 按“被 Job 接纳的活跃进程”封顶到 MaxProcesses，
	//    因此这里断言精确有界值 JobPeakProcesses == 1。
	markerProc := fmt.Sprintf("YANBAN_B10_PROCLIMIT_%d", time.Now().UnixNano())
	procScript := batch8WriteBatch(t, scriptsDir, "proc-limit.ps1", fmt.Sprintf(
		"$ErrorActionPreference='Stop'\ntry {\n  Start-Process -FilePath cmd.exe -ArgumentList '/c','ping -n 20 127.0.0.1 >nul & rem %s' -WindowStyle Hidden -ErrorAction Stop | Out-Null\n  exit 0\n} catch {\n  Write-Error $_\n  exit 7\n}\n",
		markerProc))
	runner.mu.Lock()
	runner.jobMaxProcesses = 1
	runner.jobMemoryBytes = 512 << 20
	runner.mu.Unlock()
	procRun := run(map[string]any{"kind": "expert", "expert_id": "hydrogeochemistry", "script_path": procScript, "timeout_seconds": 20})
	runner.mu.Lock()
	runner.jobMaxProcesses = 0
	runner.mu.Unlock()
	if procRun.Status != "failed" || procRun.ErrorCode != "process_limit_exceeded" {
		t.Fatalf("process limit not mapped: %+v stdout=%q stderr=%q", procRun, procRun.StdoutTail, procRun.StderrTail)
	}
	if !procRun.JobIsolated || procRun.JobPeakProcesses != 1 {
		t.Fatalf("process limit stats wrong: %+v", procRun)
	}
	batch10WaitNoMarker(t, markerProc, 3*time.Second)

	// 4) 内存上限：尝试分配 256MB，超过 Job 内存上限（128MB）时应限制并返回 memory_limit_exceeded。
	memScript := batch8WriteBatch(t, scriptsDir, "mem-limit.ps1",
		"$ErrorActionPreference='Stop'\ntry {\n  $a = New-Object byte[] (268435456)\n  for ($i = 0; $i -lt $a.Length; $i += 4096) { $a[$i] = 1 }\n  Start-Sleep -Milliseconds 300\n  exit 0\n} catch {\n  Write-Error $_\n  exit 9\n}\n")
	runner.mu.Lock()
	runner.jobMaxProcesses = 16
	runner.jobMemoryBytes = 128 << 20
	runner.mu.Unlock()
	memRun := run(map[string]any{"kind": "expert", "expert_id": "hydrogeochemistry", "script_path": memScript, "timeout_seconds": 20})
	runner.mu.Lock()
	runner.jobMemoryBytes = 0
	runner.mu.Unlock()
	if memRun.Status != "failed" || memRun.ErrorCode != "memory_limit_exceeded" {
		t.Fatalf("memory limit not mapped: %+v stdout=%q stderr=%q peak=%d limit=%d", memRun, memRun.StdoutTail, memRun.StderrTail, memRun.JobPeakMemoryBytes, memRun.JobMaxMemoryBytes)
	}
	if !memRun.JobIsolated || memRun.JobPeakMemoryBytes == 0 {
		t.Fatalf("memory stats missing: %+v", memRun)
	}

	// 5) Job 创建失败降级：明确 job_degraded/job_degrade_reason，脚本仍可执行，不假称隔离。
	runner.mu.Lock()
	runner.jobFactory = func(sandboxJobLimits) (*sandboxJob, error) {
		return nil, errors.New("injected job create failure")
	}
	runner.mu.Unlock()
	degRun := run(map[string]any{"kind": "expert", "expert_id": "hydrogeochemistry", "script_path": normal, "timeout_seconds": 20})
	runner.mu.Lock()
	runner.jobFactory = nil
	runner.mu.Unlock()
	if degRun.Status != "completed" {
		t.Fatalf("degraded fallback should still run normal script: %+v", degRun)
	}
	if degRun.JobIsolated || !degRun.JobDegraded || !strings.Contains(degRun.JobDegradeReason, "job_create_failed") || !strings.Contains(degRun.JobDegradeReason, "injected job create failure") {
		t.Fatalf("job degradation not explicitly marked: %+v", degRun)
	}
	if degRun.JobCapability != "windows_job_object" {
		t.Fatalf("job capability missing: %+v", degRun)
	}
}
