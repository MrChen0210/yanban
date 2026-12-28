//go:build !windows

package main

import (
	"context"
	"os/exec"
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
