package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// BATCH12: 受控测试 helper 子进程通用启动器：隐藏窗口、独立日志、超时清理仅针对自身进程。
func batch12SpawnTestHelper(t *testing.T, testName string, env []string, logPath string) (*exec.Cmd, chan error) {
	t.Helper()
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := hiddenCommand(context.Background(), os.Args[0], "-test.run=^"+testName+"$", "-test.v")
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start test helper %s: %v", testName, err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
		_ = logFile.Close()
	})
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
		_ = logFile.Close()
	}()
	return cmd, waitCh
}

func batch12WaitPIDMarker(t *testing.T, cmd *exec.Cmd, waitCh chan error, marker, logPath string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(raw)) != "" {
			pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if perr != nil || pid <= 0 || pid != cmd.Process.Pid {
				t.Fatalf("helper marker pid mismatch: marker=%q process_pid=%d", raw, cmd.Process.Pid)
			}
			return pid
		}
		select {
		case werr := <-waitCh:
			logRaw, _ := os.ReadFile(logPath)
			t.Fatalf("helper exited before marker: err=%v log=%s", werr, logRaw)
		case <-time.After(20 * time.Millisecond):
		}
	}
	logRaw, _ := os.ReadFile(logPath)
	t.Fatalf("helper marker timeout; log=%s", logRaw)
	return 0
}

// batch12VerifyChildAndKill 核对 PID 命令行确为本测试启动的指定 helper 后，仅 taskkill /PID <pid> /F（不带 /T）。
func batch12VerifyChildAndKill(t *testing.T, pid int, helperTestName string) {
	t.Helper()
	ps := fmt.Sprintf("(Get-CimInstance Win32_Process -Filter \"ProcessId=%d\").CommandLine", pid)
	cmdlineRaw, err := hiddenCommand(context.Background(), "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).CombinedOutput()
	if err != nil {
		t.Fatalf("query helper command line failed: %v out=%s", err, cmdlineRaw)
	}
	cmdline := strings.TrimSpace(string(cmdlineRaw))
	if !strings.Contains(cmdline, helperTestName) || !strings.Contains(strings.ToLower(cmdline), "wails-desktop") {
		t.Fatalf("refuse to kill pid %d: command line not our test helper: %q", pid, cmdline)
	}
	t.Logf("verified helper command line for pid %d: %s", pid, cmdline)
	out, err := hiddenCommand(context.Background(), "taskkill.exe", "/PID", strconv.Itoa(pid), "/F").CombinedOutput()
	if err != nil {
		t.Fatalf("taskkill helper pid %d failed: %v out=%s", pid, err, out)
	}
	t.Logf("taskkill /PID %d /F output: %s", pid, strings.TrimSpace(string(out)))
}
