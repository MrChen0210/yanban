//go:build !windows

package main

import (
	"context"
	"os/exec"
)

func hideConsole(cmd *exec.Cmd) {}

func hiddenCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, exe, args...)
}

func killTree(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}