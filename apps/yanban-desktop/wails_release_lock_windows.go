//go:build windows

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// releaseToolTryLock 对齐 Rust fs2 FileExt::try_lock_exclusive：
// Windows 用 LockFileEx 非阻塞独占锁，进程退出自动释放。
func releaseToolTryLock(file *os.File) error {
	var overlapped windows.Overlapped
	err := windows.LockFileEx(
		windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &overlapped)
	if err != nil {
		return errors.New("另一发布进行中，请重试")
	}
	return nil
}

func releaseToolUnlock(file *os.File) {
	var overlapped windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &overlapped)
}
