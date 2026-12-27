//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type batch11RecoverReport struct {
	PID    int                 `json:"pid"`
	Result updateInstallResult `json:"result"`
	Error  string              `json:"error"`
}

func TestBatch11UpdateInstallCrashHelper(t *testing.T) {
	mode := strings.TrimSpace(os.Getenv("YANBAN_B11_INSTALL_HELPER"))
	if mode == "" {
		return
	}
	workDir := os.Getenv("YANBAN_B11_WORK")
	targetDir := os.Getenv("YANBAN_B11_TARGET")
	payloadDir := os.Getenv("YANBAN_B11_PAYLOAD")
	marker := os.Getenv("YANBAN_B11_MARKER")
	resultPath := os.Getenv("YANBAN_B11_RESULT")
	switch mode {
	case "kill":
		res := runUpdateInstallTransaction(workDir, targetDir, payloadDir, &updateInstallHooks{
			AfterReplace: func(name string, index int) error {
				if index == 0 {
					_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
					// 模拟安装事务中途进程被强杀：一直阻塞，等待外部 taskkill /F。
					time.Sleep(10 * time.Minute)
				}
				return nil
			},
		})
		_ = os.WriteFile(resultPath, []byte(fmt.Sprintf("unexpected transaction return: %+v", res)), 0o600)
		os.Exit(3)
	case "recover":
		res, err := recoverUpdateInstall(workDir)
		rep := batch11RecoverReport{PID: os.Getpid(), Result: res}
		if err != nil {
			rep.Error = err.Error()
		}
		raw, _ := json.Marshal(rep)
		_ = os.WriteFile(resultPath, raw, 0o600)
	default:
		os.Exit(4)
	}
}

func batch11SpawnInstallHelper(t *testing.T, mode, workDir, targetDir, payloadDir, marker, result string) (*exec.Cmd, chan error) {
	t.Helper()
	logPath := result + ".helper.log"
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := hiddenCommand(context.Background(), os.Args[0], "-test.run=^TestBatch11UpdateInstallCrashHelper$", "-test.v")
	cmd.Env = append(os.Environ(),
		"YANBAN_B11_INSTALL_HELPER="+mode,
		"YANBAN_B11_WORK="+workDir,
		"YANBAN_B11_TARGET="+targetDir,
		"YANBAN_B11_PAYLOAD="+payloadDir,
		"YANBAN_B11_MARKER="+marker,
		"YANBAN_B11_RESULT="+result,
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start install helper mode=%s: %v", mode, err)
	}
	t.Cleanup(func() {
		_ = logFile.Close()
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
	})
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
		_ = logFile.Close()
	}()
	return cmd, waitCh
}

func batch11WaitMarkerOrExit(t *testing.T, cmd *exec.Cmd, waitCh chan error, marker, logPath string, timeout time.Duration) int {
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

// batch11VerifyChildAndKill 核对 PID 对应命令行确为本测试启动的 helper 子进程后，
// 仅用 taskkill /PID <pid> /F 强杀该子进程（不带 /T，避免波及任何非本 helper 子进程）。
func batch11VerifyChildAndKill(t *testing.T, pid int) {
	t.Helper()
	ps := fmt.Sprintf("(Get-CimInstance Win32_Process -Filter \"ProcessId=%d\").CommandLine", pid)
	cmdlineRaw, err := hiddenCommand(context.Background(), "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps).CombinedOutput()
	if err != nil {
		t.Fatalf("query helper command line failed: %v out=%s", err, cmdlineRaw)
	}
	cmdline := strings.TrimSpace(string(cmdlineRaw))
	if !strings.Contains(cmdline, "TestBatch11UpdateInstallCrashHelper") || !strings.Contains(strings.ToLower(cmdline), "wails-desktop") {
		t.Fatalf("refuse to kill pid %d: command line not our test helper: %q", pid, cmdline)
	}
	t.Logf("verified helper command line for pid %d: %s", pid, cmdline)
	out, err := hiddenCommand(context.Background(), "taskkill.exe", "/PID", strconv.Itoa(pid), "/F").CombinedOutput()
	if err != nil {
		t.Fatalf("taskkill helper pid %d failed: %v out=%s", pid, err, out)
	}
	t.Logf("taskkill /PID %d /F output: %s", pid, strings.TrimSpace(string(out)))
}

func TestBatch11UpdateInstallTrueProcessKillRecovery(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only real process taskkill verification")
	}
	// 场景 1：安装事务替换第一个文件后被 taskkill /F 强杀 -> 新进程按 journal+备份自动回退旧版本。
	root := t.TempDir()
	workDir, targetDir, payloadDir, oldExe := batch10InstallFixture(t, root, "1.3.24")
	marker := filepath.Join(root, "kill.marker")
	result := filepath.Join(root, "recover.json")
	cmd, waitCh := batch11SpawnInstallHelper(t, "kill", workDir, targetDir, payloadDir, marker, result)
	pid := batch11WaitMarkerOrExit(t, cmd, waitCh, marker, result+".helper.log", 15*time.Second)
	if got := batch10ReadTarget(t, targetDir, "yanban-desktop.exe"); !strings.Contains(got, "NEW-1.3.24") {
		t.Fatalf("child should have replaced first file before marker: %q", got)
	}
	lockPath := updateInstallLockPath(workDir)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock should exist while child alive: %v", err)
	}
	jBefore, err := readUpdateInstallJournal(workDir)
	if err != nil || (jBefore.Status != "installing" && jBefore.Status != "replacing") || jBefore.BackupDir == "" || jBefore.FilesReplaced < 1 {
		t.Fatalf("journal before kill wrong: %+v err=%v", jBefore, err)
	}
	batch11VerifyChildAndKill(t, pid)
	select {
	case <-waitCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("killed helper did not exit")
	}
	// 被强杀后锁文件和 installing journal 残留，目标处于新旧混合状态。
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("stale lock should remain after taskkill /F: %v", err)
	}
	if got := batch10ReadTarget(t, targetDir, "version.txt"); strings.TrimSpace(got) != "1.3.20" {
		t.Fatalf("second file should still be old before recovery: %q", got)
	}

	// 起新进程（独立子进程不同 PID）执行启动恢复：按 journal+备份回退旧版本，旧程序文件完整可校验。
	recResultPath := filepath.Join(root, "recover-result.json")
	recCmd, recWait := batch11SpawnInstallHelper(t, "recover", workDir, targetDir, payloadDir, "", recResultPath)
	select {
	case werr := <-recWait:
		if werr != nil {
			logRaw, _ := os.ReadFile(recResultPath + ".helper.log")
			t.Fatalf("recovery helper exit error: %v log=%s", werr, logRaw)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("recovery helper timeout")
	}
	rawRep, err := os.ReadFile(recResultPath)
	if err != nil {
		t.Fatalf("read recovery report: %v", err)
	}
	var rep batch11RecoverReport
	if err := json.Unmarshal(rawRep, &rep); err != nil {
		t.Fatalf("decode recovery report: %v raw=%s", err, rawRep)
	}
	if rep.PID == pid || rep.PID == os.Getpid() || rep.PID <= 0 {
		t.Fatalf("recovery must run in a new process: killed_pid=%d new_pid=%d parent=%d", pid, rep.PID, os.Getpid())
	}
	t.Logf("recovery new process pid=%d rolled back killed_pid=%d status=%s error_code=%s files_restored=%d",
		rep.PID, pid, rep.Result.Status, rep.Result.ErrorCode, rep.Result.FilesRestored)
	if rep.Error != "" || rep.Result.Status != "rolled_back" || !rep.Result.RolledBack || rep.Result.ErrorCode != "install_interrupted" || rep.Result.FilesRestored < 1 {
		t.Fatalf("recovery result wrong: %+v", rep)
	}
	if got := batch10ReadTarget(t, targetDir, "yanban-desktop.exe"); got != string(oldExe) {
		t.Fatalf("old exe not fully restored: %q", got)
	}
	if got := batch10ReadTarget(t, targetDir, "version.txt"); strings.TrimSpace(got) != "1.3.20" {
		t.Fatalf("old version marker not restored: %q", got)
	}
	oldSHA, _, herr := backupHashFile(filepath.Join(targetDir, "yanban-desktop.exe"))
	wantSum := sha256.Sum256(oldExe)
	wantSHA := fmt.Sprintf("%x", wantSum[:])
	if herr != nil || oldSHA == "" || oldSHA != wantSHA {
		t.Fatalf("restored exe hash mismatch: got=%s want=%s err=%v", oldSHA, wantSHA, herr)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("stale lock not cleaned after recovery")
	}
	if _, err := os.Stat(jBefore.BackupDir); !os.IsNotExist(err) {
		t.Fatalf("backup dir should be removed after verified rollback: %s", jBefore.BackupDir)
	}
	jAfter, err := readUpdateInstallJournal(workDir)
	if err != nil || jAfter.Status != "rolled_back" || !jAfter.RolledBack || jAfter.ErrorCode != "install_interrupted" {
		t.Fatalf("journal after recovery wrong: %+v err=%v", jAfter, err)
	}
	// 状态接口如实反映中断回退结果。
	u := newOnlineUpdater(filepath.Dir(workDir))
	st := u.status()
	if st.InstallStage != "rolled_back" || !st.InstallRolledBack || st.InstallErrorCode != "install_interrupted" {
		t.Fatalf("online status after crash recovery wrong: %+v", st)
	}
	_ = recCmd

	// 场景 2：回退失败路径保留 manual_next_step（强杀后备份缺失，新进程恢复明确失败并给出人工恢复路径）。
	root2 := t.TempDir()
	work2, target2, payload2, _ := batch10InstallFixture(t, root2, "1.3.24")
	marker2 := filepath.Join(root2, "kill2.marker")
	_ = marker2
	cmd2, wait2 := batch11SpawnInstallHelper(t, "kill", work2, target2, payload2, marker2, filepath.Join(root2, "kill2.result"))
	pid2 := batch11WaitMarkerOrExit(t, cmd2, wait2, marker2, filepath.Join(root2, "kill2.result")+".helper.log", 15*time.Second)
	batch11VerifyChildAndKill(t, pid2)
	select {
	case <-wait2:
	case <-time.After(10 * time.Second):
		t.Fatalf("second helper did not exit after taskkill")
	}
	j2, err := readUpdateInstallJournal(work2)
	if err != nil || j2.BackupDir == "" {
		t.Fatalf("journal2 missing backup dir: %+v err=%v", j2, err)
	}
	if err := os.Remove(filepath.Join(j2.BackupDir, "backup.json")); err != nil {
		t.Fatalf("remove backup manifest for rollback-failure scenario: %v", err)
	}
	res2Path := filepath.Join(root2, "recover2.json")
	_, recWait2 := batch11SpawnInstallHelper(t, "recover", work2, target2, payload2, "", res2Path)
	select {
	case <-recWait2:
	case <-time.After(20 * time.Second):
		t.Fatalf("recovery2 helper timeout")
	}
	raw2, err := os.ReadFile(res2Path)
	if err != nil {
		t.Fatalf("read recovery2 report: %v", err)
	}
	var rep2 batch11RecoverReport
	if err := json.Unmarshal(raw2, &rep2); err != nil {
		t.Fatalf("decode recovery2 report: %v raw=%s", err, raw2)
	}
	if rep2.Result.Status != "rollback_failed" || rep2.Result.ErrorCode != "rollback_failed" || rep2.Result.ManualNextStep == "" ||
		rep2.Error == "" || !strings.Contains(rep2.Result.ManualNextStep, j2.BackupDir) {
		t.Fatalf("rollback_failed recovery must retain manual_next_step: %+v", rep2)
	}
	j2After, err := readUpdateInstallJournal(work2)
	if err != nil || j2After.Status != "rollback_failed" || j2After.ManualNextStep == "" {
		t.Fatalf("journal2 must retain rollback_failed/manual_next_step: %+v err=%v", j2After, err)
	}
	if _, err := os.Stat(filepath.Join(j2.BackupDir, "files", "yanban-desktop.exe")); err != nil {
		t.Fatalf("backup files must be preserved on rollback failure: %v", err)
	}
	if _, err := os.Stat(updateInstallLockPath(work2)); !os.IsNotExist(err) {
		t.Fatalf("lock should be released even on recovery failure")
	}
}
