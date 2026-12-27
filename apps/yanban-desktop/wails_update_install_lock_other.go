//go:build !windows

package main

import "syscall"

// updateInstallProcessAlive 非 Windows 平台用信号 0 只读探测 PID 是否存活。
func updateInstallProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
