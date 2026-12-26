//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// 单实例：命名互斥体占位；第二实例唤起已有窗口后退出，不再开第二个窗口。
var singleInstanceHandle uintptr

func acquireSingleInstance() bool {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	createMutex := kernel32.NewProc("CreateMutexW")
	name, _ := syscall.UTF16PtrFromString("Local\\YanbanSingleInstance")
	h, _, err := createMutex.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return true // 互斥体创建失败不拦启动
	}
	singleInstanceHandle = h
	const errorAlreadyExists = 183
	if errno, ok := err.(syscall.Errno); ok && errno == errorAlreadyExists {
		focusExistingWindow()
		return false
	}
	return true
}

func focusExistingWindow() {
	user32 := syscall.NewLazyDLL("user32.dll")
	findWindow := user32.NewProc("FindWindowW")
	title, _ := syscall.UTF16PtrFromString("研伴")
	hwnd, _, _ := findWindow.Call(0, uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return
	}
	showWindow := user32.NewProc("ShowWindow")
	const swRestore = 9
	showWindow.Call(hwnd, swRestore)
	setForeground := user32.NewProc("SetForegroundWindow")
	setForeground.Call(hwnd)
}
