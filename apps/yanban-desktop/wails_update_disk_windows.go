//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	updateKernel32          = syscall.NewLazyDLL("kernel32.dll")
	updateGetDiskFreeSpaceW = updateKernel32.NewProc("GetDiskFreeSpaceExW")
)

func updatePlatformFreeSpace(dir string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var available, total, free uint64
	r, _, e := updateGetDiskFreeSpaceW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r == 0 {
		return 0, e
	}
	return int64(available), nil
}
