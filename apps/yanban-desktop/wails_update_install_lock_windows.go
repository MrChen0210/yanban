//go:build windows

package main

import "golang.org/x/sys/windows"

// updateInstallProcessAlive 只读查询 PID 是否仍存活（不发送信号、不影响其他进程）。
// 无权限打开（同用户子进程正常不会出现）时按存活处理，避免误删他人锁。
func updateInstallProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if err == windows.ERROR_ACCESS_DENIED {
			return true
		}
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}
