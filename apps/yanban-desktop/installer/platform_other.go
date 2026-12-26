//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func platformFreeSpace(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func platformIsAdmin() bool { return os.Geteuid() == 0 }

func shortcutExt() string { return ".desktop" }

func defaultDesktopDir(scope Scope) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Desktop")
}

func defaultStartDir(scope Scope) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "applications")
}

func platformMakeShortcut(linkPath, targetExe, workDir string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(linkPath)
	content := "[Desktop Entry]\nType=Application\nName=研伴\nExec=" + targetExe + "\nPath=" + workDir + "\n"
	return os.WriteFile(linkPath, []byte(content), 0o644)
}

var errNotWindows = errors.New("非 Windows 平台不支持此操作")

func platformWriteRegistry(scope Scope, suffix, target, version string, sizeKB int64) error {
	return errNotWindows
}
func platformDeleteRegistry(scope Scope, suffix string) error { return errNotWindows }
func platformRegisterTask(name, target string) error          { return errNotWindows }
func platformDeleteTask(name string) error                    { return errNotWindows }
func platformAuthenticode(packagePath string) (string, string, error) {
	return "", "", errNotWindows
}
func platformQueueSelfRemoval(path string) error { return os.Remove(path) }

// 非 Windows 无图形弹窗：确认默认通过、提示走标准输出（cmdUninstall 已打印）。
func platformConfirmUninstall() bool    { return true }
func platformNotify(title, text string) {}

func platformCloseRunning(target string) ([]string, error) { return nil, nil }

func platformLaunchApp(exe string) error {
	return exec.Command(exe).Start()
}
