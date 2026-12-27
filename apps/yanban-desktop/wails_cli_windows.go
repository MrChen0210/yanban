package main

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
)

// hideConsole 安装/登录/探测命令后台运行，不闪黑框、不弹终端窗口。
func hideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// hiddenCommand builds a command that never opens a console window. .cmd/.bat
// launchers (npm-installed CLIs) are run through cmd.exe with NO_WINDOW; each
// argument stays a separate token so paths with spaces work.
func hiddenCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	lower := strings.ToLower(exe)
	if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		all := append([]string{"/d", "/c", exe}, args...)
		cmd = exec.CommandContext(ctx, "cmd.exe", all...)
	} else {
		cmd = exec.CommandContext(ctx, exe, args...)
	}
	hideConsole(cmd)
	return cmd
}

// killTree terminates a background child and any grandchildren it spawned.
func killTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	kill := exec.Command("taskkill", "/PID", itoa(cmd.Process.Pid), "/T", "/F")
	hideConsole(kill)
	_ = kill.Run()
}