//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
	"time"
)

var errDurableLockTimeout = errors.New("state_lock_timeout")

// durableAcquireFileLock 非 Windows 平台用 flock 非阻塞轮询实现同类跨进程锁。
func durableAcquireFileLock(path string, timeout time.Duration) (func(), error) {
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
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
