//go:build !windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

func detachConsole() {}

func hideConsole(cmd *exec.Cmd) {}

// noConsoleWindow 非 Windows 无控制台窗口概念，空操作（Windows 版只加 CREATE_NO_WINDOW）。
func noConsoleWindow(cmd *exec.Cmd) {}

func hiddenCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, args...)
}

func killTree(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// launchLoginBrowser 用系统默认浏览器打开登录/授权链接（macOS open / Linux xdg-open）。
func launchLoginBrowser(rawURL string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, rawURL)
	// 非 Windows 无 HideWindow / CREATE_NO_WINDOW 概念，直接拉起默认浏览器。
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开系统浏览器失败：%w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
