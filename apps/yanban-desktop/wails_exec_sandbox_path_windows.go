//go:build windows

package main

import (
	"os"
	"syscall"
)

// sandboxIsReparse reports whether info is a symlink or Windows reparse point
// (including directory junctions). Sandbox paths must never traverse these.
func sandboxIsReparse(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		const fileAttributeReparsePoint = 0x400
		if data.FileAttributes&fileAttributeReparsePoint != 0 {
			return true
		}
	}
	return false
}
