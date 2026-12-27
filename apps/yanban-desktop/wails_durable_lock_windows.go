//go:build windows

package main

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

var errDurableLockTimeout = errors.New("state_lock_timeout")

// durableAcquireFileLock 跨进程操作系统级独占锁（Windows LockFileEx，非阻塞轮询 + 超时）。
// 锁文件为 <path>.lock；进程崩溃/退出时由 OS 自动释放，不依赖陈旧文件清理。
func durableAcquireFileLock(path string, timeout time.Duration) (func(), error) {
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	var ov windows.Overlapped
	for {
		err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
		if err == nil {
			return func() {
				var uov windows.Overlapped
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uov)
				_ = f.Close()
			}, nil
		}
		if timeout <= 0 || time.Now().After(deadline) {
			_ = f.Close()
			return nil, errDurableLockTimeout
		}
		time.Sleep(10 * time.Millisecond)
	}
}
