//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestBatch12UpdateInstallLockHelper(t *testing.T) {
	if strings.TrimSpace(os.Getenv("YANBAN_B12_IL_MODE")) != "hold" {
		return
	}
	filePath := os.Getenv("YANBAN_B12_IL_FILE")
	marker := os.Getenv("YANBAN_B12_IL_MARKER")
	errPath := os.Getenv("YANBAN_B12_IL_RESULT")
	ptr, err := windows.UTF16PtrFromString(filePath)
	if err != nil {
		_ = os.WriteFile(errPath, []byte("utf16: "+err.Error()), 0o600)
		os.Exit(2)
	}
	// 允许其他进程读取（安装事务备份阶段可读），但不允许写入/删除/替换（模拟外部进程真实占用目标文件）。
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		_ = os.WriteFile(errPath, []byte("open: "+err.Error()), 0o600)
		os.Exit(3)
	}
	defer windows.CloseHandle(h)
	_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
	time.Sleep(10 * time.Minute)
}

func batch12TargetEntries(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestBatch12UpdateInstallExternalFileLockRollbackAndRetry(t *testing.T) {
	root := t.TempDir()
	workDir, targetDir, payloadDir, oldExe := batch10InstallFixture(t, root, "1.3.24")
	marker := filepath.Join(root, "lock-helper.pid")
	resultPath := filepath.Join(root, "lock-helper.result")
	logPath := filepath.Join(root, "lock-helper.log")
	cmd, waitCh := batch12SpawnTestHelper(t, "TestBatch12UpdateInstallLockHelper", []string{
		"YANBAN_B12_IL_MODE=hold",
		"YANBAN_B12_IL_FILE=" + filepath.Join(targetDir, "version.txt"),
		"YANBAN_B12_IL_MARKER=" + marker,
		"YANBAN_B12_IL_RESULT=" + resultPath,
	}, logPath)
	pid := batch12WaitPIDMarker(t, cmd, waitCh, marker, logPath, 10*time.Second)
	killed := false
	defer func() {
		if !killed {
			batch12VerifyChildAndKill(t, pid, "TestBatch12UpdateInstallLockHelper")
			select {
			case <-waitCh:
			case <-time.After(5 * time.Second):
			}
		}
	}()

	// 目标 version.txt 被真实子进程以 FILE_SHARE_READ 打开：备份读取成功，第一次替换 exe 成功，
	// 第二次替换 version.txt 失败 -> 明确 file_in_use，自动回退已替换文件，旧版本完整，不留半成品。
	res := runUpdateInstallTransaction(workDir, targetDir, payloadDir, nil)
	if res.OK || res.Status != "rolled_back" || !res.RolledBack || res.ErrorCode != "file_in_use" ||
		res.FilesInstalled != 1 || res.FilesRestored < 1 || !strings.Contains(res.Error, "占用") {
		t.Fatalf("file-in-use transaction result wrong: %+v", res)
	}
	if got := batch10ReadTarget(t, targetDir, "yanban-desktop.exe"); got != string(oldExe) {
		t.Fatalf("old exe not restored after rollback: %q", got)
	}
	if got := strings.TrimSpace(batch10ReadTarget(t, targetDir, "version.txt")); got != "1.3.20" {
		t.Fatalf("locked version.txt changed: %q", got)
	}
	if got := batch10ReadTarget(t, targetDir, "user-config.json"); got != `{"keep":true}` {
		t.Fatalf("unrelated file changed: %q", got)
	}
	ents := batch12TargetEntries(t, targetDir)
	for _, name := range ents {
		if strings.Contains(name, ".tmp") || strings.Contains(name, ".yanban-install-") {
			t.Fatalf("partial/temp target file left after rollback: %v", ents)
		}
	}
	if len(ents) != 3 {
		t.Fatalf("target dir contains unexpected leftovers: %v", ents)
	}
	j, err := readUpdateInstallJournal(workDir)
	if err != nil || j.Status != "rolled_back" || !j.RolledBack || j.ErrorCode != "file_in_use" || j.FilesReplaced != 1 {
		t.Fatalf("journal after external-lock rollback wrong: %+v err=%v", j, err)
	}
	if _, err := os.Stat(res.BackupDir); !os.IsNotExist(err) {
		t.Fatalf("backup dir should be cleaned after successful rollback: %v", err)
	}
	if _, err := os.Stat(updateInstallLockPath(workDir)); !os.IsNotExist(err) {
		t.Fatalf("install lock should be released: %v", err)
	}
	t.Logf("external lock rollback OK: status=%s error_code=%s files_installed=%d files_restored=%d",
		res.Status, res.ErrorCode, res.FilesInstalled, res.FilesRestored)

	// 核对命令行后释放真实占用（仅杀自己启动的 helper），重试同一事务应成功安装新版本。
	batch12VerifyChildAndKill(t, pid, "TestBatch12UpdateInstallLockHelper")
	killed = true
	select {
	case <-waitCh:
	case <-time.After(5 * time.Second):
		t.Fatal("lock helper did not exit after taskkill")
	}
	res2 := runUpdateInstallTransaction(workDir, targetDir, payloadDir, nil)
	if !res2.OK || res2.Status != "installed" || res2.Stage != "committed" || res2.Version != "1.3.24" || res2.FilesInstalled != 2 || res2.RolledBack {
		t.Fatalf("retry after lock release failed: %+v", res2)
	}
	if got := batch10ReadTarget(t, targetDir, "yanban-desktop.exe"); !strings.Contains(got, "NEW-1.3.24-MARKER") {
		t.Fatalf("new exe not installed on retry: %q", got)
	}
	if got := strings.TrimSpace(batch10ReadTarget(t, targetDir, "version.txt")); got != "1.3.24" {
		t.Fatalf("version not updated on retry: %q", got)
	}
	j2, err := readUpdateInstallJournal(workDir)
	if err != nil || j2.Status != "installed" || j2.ErrorCode != "" || j2.FilesReplaced != 2 {
		t.Fatalf("journal after retry wrong: %+v err=%v", j2, err)
	}
	t.Logf("retry after external lock release installed version=%s files=%d", res2.Version, res2.FilesInstalled)
}
