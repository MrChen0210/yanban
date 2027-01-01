package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestOnlineInstallFallsBackToElevatedLaunchOnRequiresElevation(t *testing.T) {
	state := t.TempDir()
	installDir := t.TempDir()
	// 旧版遗留的错乱记录：安装目录不在 Program Files（临时目录）但记录成当前用户。
	if err := os.WriteFile(filepath.Join(installDir, "install.json"), []byte(`{"scope":"User","version":"1.3.35","install_mode":"current"}`), 0644); err != nil {
		t.Fatal(err)
	}
	u := newOnlineUpdater(state)
	u.currentVer = func() string { return "1.3.35" }
	u.executable = func() (string, error) { return filepath.Join(installDir, "yanban-desktop.exe"), nil }
	u.isElevated = func() bool { return false }
	setupBytes := []byte("setup")
	sum := sha256.Sum256(setupBytes)
	m := testManifest("1.3.38", "http://127.0.0.1/x", int64(len(setupBytes)), hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(u.updatesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	setupPath := filepath.Join(u.updatesDir(), m.Windows.Name)
	if err := os.WriteFile(setupPath, setupBytes, 0600); err != nil {
		t.Fatal(err)
	}
	u.manifest, u.setupPath, u.phase = &m, setupPath, "pending_restart"

	var calls []struct {
		elevate bool
		args    []string
	}
	u.launchSetup = func(path string, args []string, elevate bool) error {
		calls = append(calls, struct {
			elevate bool
			args    []string
		}{elevate, append([]string{}, args...)})
		if !elevate {
			// 模拟 setup 清单 highestAvailable：未提权 CreateProcess 启动被系统以 740 拒绝。
			return fmt.Errorf("fork/exec %s: %w", path, syscall.Errno(740))
		}
		return nil
	}
	if err := u.install(); err != nil {
		t.Fatalf("install should succeed after elevation fallback: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 launch attempts, got %d: %+v", len(calls), calls)
	}
	if calls[0].elevate || !strings.Contains(strings.Join(calls[0].args, " "), "--scope current-user") {
		t.Fatalf("first attempt should be non-elevated current-user: %+v", calls[0])
	}
	if !calls[1].elevate || !strings.Contains(strings.Join(calls[1].args, " "), "--scope all-users") {
		t.Fatalf("fallback attempt must be elevated all-users: %+v", calls[1])
	}
	if got := u.status(); got.Phase != "installing" {
		t.Fatalf("phase after fallback should be installing: %+v", got)
	}
}

func TestElevationFallbackNotUsedForOtherLaunchErrors(t *testing.T) {
	state := t.TempDir()
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "install.json"), []byte(`{"scope":"User"}`), 0644); err != nil {
		t.Fatal(err)
	}
	u := newOnlineUpdater(state)
	u.currentVer = func() string { return "1.3.35" }
	u.executable = func() (string, error) { return filepath.Join(installDir, "yanban-desktop.exe"), nil }
	u.isElevated = func() bool { return false }
	setupBytes := []byte("setup")
	sum := sha256.Sum256(setupBytes)
	m := testManifest("1.3.38", "http://127.0.0.1/x", int64(len(setupBytes)), hex.EncodeToString(sum[:]))
	_ = os.MkdirAll(u.updatesDir(), 0700)
	setupPath := filepath.Join(u.updatesDir(), m.Windows.Name)
	_ = os.WriteFile(setupPath, setupBytes, 0600)
	u.manifest, u.setupPath, u.phase = &m, setupPath, "pending_restart"
	calls := 0
	u.launchSetup = func(string, []string, bool) error {
		calls++
		return fmt.Errorf("fork/exec: file missing")
	}
	err := u.install()
	if err == nil || !strings.Contains(err.Error(), "没能启动更新安装程序") {
		t.Fatalf("expected launch failure message, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("non-elevation errors must not retry with UAC: calls=%d", calls)
	}
}

func TestReplaceArgValueAndElevationDetection(t *testing.T) {
	args := []string{"--silent-update", "--target", `C:\Program Files (x86)\Yanban`, "--scope", "current-user", "--restart"}
	got := replaceArgValue(args, "--scope", "all-users")
	if strings.Join(got, "|") != `--silent-update|--target|C:\Program Files (x86)\Yanban|--scope|all-users|--restart` {
		t.Fatalf("replaceArgValue wrong: %v", got)
	}
	if args[4] != "current-user" {
		t.Fatalf("original args must not be mutated: %v", args)
	}
	if !isElevationRequiredError(fmt.Errorf("x: %w", syscall.Errno(740))) {
		t.Fatal("errno 740 should be detected")
	}
	if isElevationRequiredError(fmt.Errorf("x: %w", syscall.Errno(2))) {
		t.Fatal("errno 2 must not be treated as elevation")
	}
}
