package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// acquireSingleInstance uses a session-scoped named mutex so launching 研伴
// twice never opens a second window: the second process sees the mutex, tries
// to bring the existing window to the front, and exits before creating UI.
func singleInstanceMutexName(scope string) string {
	sum := sha256.Sum256([]byte(scope))
	return `Local\YanbanDesktop-` + hex.EncodeToString(sum[:8])
}

// singleInstanceMutexHeld 只读探测单实例命名互斥量是否已存在（不创建/不接管）。
func singleInstanceMutexHeld(scope string) bool {
	ptr, e := windows.UTF16PtrFromString(singleInstanceMutexName(scope))
	if e != nil {
		return false
	}
	r1, _, _ := kernel32OpenMutexW.Call(windows.SYNCHRONIZE, 0, uintptr(unsafe.Pointer(ptr)))
	if r1 == 0 {
		return false
	}
	_ = windows.CloseHandle(windows.Handle(r1))
	return true
}

var kernel32OpenMutexW = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenMutexW")

func acquireSingleInstance(scope string) (func(), bool) {
	name := singleInstanceMutexName(scope)
	ptr, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return func() {}, true
	}
	handle, e := windows.CreateMutex(nil, false, ptr)
	if e != nil {
		if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
			return func() {}, false
		}
		// Unexpected OS error: never block the user from opening the app.
		return func() {}, true
	}
	return func() {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
	}, true
}

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	user32ShowWindow          = user32.NewProc("ShowWindow")
	user32SetForegroundWindow = user32.NewProc("SetForegroundWindow")
	user32BringWindowToTop    = user32.NewProc("BringWindowToTop")
	user32GetWindowTextW      = user32.NewProc("GetWindowTextW")
)

func windowTitle(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 256)
	n, _, _ := user32GetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func processImagePath(pid uint32) string {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil || h == 0 {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if e := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); e != nil || size == 0 || int(size) > len(buf) {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// focusExistingWindow brings the already-running 研伴 window to the front.
// It prefers the window owned by the same executable path (so an older build
// with the same title left open on the machine is not touched); if the path
// cannot be resolved it falls back to the first visible window titled 研伴.
func focusExistingWindow() {
	hwnd := firstExistingWindowHandle()
	if hwnd == 0 {
		return
	}
	const swRestore = 9
	_, _, _ = user32ShowWindow.Call(hwnd, swRestore)
	_, _, _ = user32BringWindowToTop.Call(hwnd)
	_, _, _ = user32SetForegroundWindow.Call(hwnd)
}

func firstExistingWindowHandle() uintptr {
	self, _ := os.Executable()
	if self != "" {
		self = strings.ToLower(filepath.Clean(self))
	}
	var matched, fallback uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if !windows.IsWindowVisible(windows.HWND(hwnd)) {
			return 1
		}
		if windowTitle(hwnd) != "研伴" {
			return 1
		}
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
		path := processImagePath(pid)
		if self != "" && path != "" && strings.ToLower(filepath.Clean(path)) == self {
			matched = hwnd
			return 0 // stop enumeration
		}
		if fallback == 0 {
			fallback = hwnd
		}
		return 1
	})
	_ = windows.EnumWindows(cb, nil)
	if matched != 0 {
		return matched
	}
	return fallback
}

// yanbanVisibleWindows 只读枚举当前桌面可见的「研伴」顶层窗口（不修改/不聚焦）。
func yanbanVisibleWindows() []desktopWindowRow {
	rows := []desktopWindowRow{}
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if len(rows) >= 32 {
			return 0
		}
		if !windows.IsWindowVisible(windows.HWND(hwnd)) || windowTitle(hwnd) != "研伴" {
			return 1
		}
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
		rows = append(rows, desktopWindowRow{Title: "研伴", PID: pid, HWND: uint64(hwnd), Visible: true})
		return 1
	})
	_ = windows.EnumWindows(cb, nil)
	return rows
}
