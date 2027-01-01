//go:build !windows

package main

import "os"

// hardExitProcess 非 Windows 直接退出进程。
func hardExitProcess() {
	os.Exit(0)
}
