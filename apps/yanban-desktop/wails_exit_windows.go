//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// hardExitProcess 无条件立即终止当前进程。不能只用 os.Exit：Windows 的
// ExitProcess 会等其它线程完成 DLL 卸载，主线程若卡在 WebView2/COM 同步
// 调用里会把退出再次挂住；TerminateProcess 不等待任何线程。
func hardExitProcess() {
	_ = windows.TerminateProcess(windows.CurrentProcess(), 0)
	os.Exit(0)
}
