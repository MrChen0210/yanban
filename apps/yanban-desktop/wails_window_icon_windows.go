//go:build windows

package main

import (
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Wails v3 on Windows hardcodes IDI_APPLICATION as the window-class icon
// (application_windows.go) and setIcon is a no-op, so the title bar showed
// the generic Windows icon even though the exe embeds the Yanban icon.
// Set WM_SETICON from the embedded icon resource (group id 1 in the .syso)
// once the native window exists.
func applyWindowIcon(win *application.WebviewWindow) {
	go func() {
		user32 := syscall.NewLazyDLL("user32.dll")
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		loadIcon := user32.NewProc("LoadIconW")
		sendMessage := user32.NewProc("SendMessageW")
		getModuleHandle := kernel32.NewProc("GetModuleHandleW")
		hInstance, _, _ := getModuleHandle.Call(0)
		hIcon, _, _ := loadIcon.Call(hInstance, 1) // MAKEINTRESOURCE(1)
		if hIcon == 0 {
			return
		}
		const wmSetIcon = 0x0080
		for i := 0; i < 50; i++ {
			if hwnd := win.NativeWindow(); hwnd != nil {
				h := uintptr(unsafe.Pointer(hwnd))
				sendMessage.Call(h, wmSetIcon, 0, hIcon) // ICON_SMALL
				sendMessage.Call(h, wmSetIcon, 1, hIcon) // ICON_BIG
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
}
