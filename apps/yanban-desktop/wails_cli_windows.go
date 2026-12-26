package main

import (
	"os/exec"
	"syscall"
)

// hideConsole 安装命令后台运行不闪黑框。
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}
