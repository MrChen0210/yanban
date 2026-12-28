//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// releaseToolTryLock 对齐 Rust fs2 FileExt::try_lock_exclusive：
// 非 Windows 用 flock 非阻塞独占锁，进程退出自动释放。
func releaseToolTryLock(file *os.File) error {
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("另一发布进行中，请重试")
	}
	return nil
}

func releaseToolUnlock(file *os.File) {
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}
