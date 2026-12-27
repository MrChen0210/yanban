//go:build windows

package main

import "golang.org/x/sys/windows"

// processAlive 仅用于跨进程导入任务状态：判断任务 owner_pid 是否仍存活（查询权限即可，不终止/不干扰进程）。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}
