package main

import (
	"sync/atomic"
	"testing"
	"time"
)

// 回归：点「直接关闭」→ quit() 必须在当前 goroutine 同步收尾（最多 800ms）后
// 直接硬退出，不再依赖 Wails 的 app.Quit()/UI 主线程，也不能被卡住的清理拖死。
func TestTrayQuitHardExitsEvenIfCleanupHangs(t *testing.T) {
	prev := hardExitProcessFn
	var exits int32
	hardExitProcessFn = func() { atomic.AddInt32(&exits, 1) }
	defer func() { hardExitProcessFn = prev }()

	var cleaned int32
	tr := newTrayController(nil)
	tr.cleanup = func() { atomic.AddInt32(&cleaned, 1) }
	start := time.Now()
	tr.quit()
	if atomic.LoadInt32(&exits) != 1 || atomic.LoadInt32(&cleaned) != 1 {
		t.Fatalf("exits=%d cleaned=%d", exits, cleaned)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("quit waited too long on fast cleanup: %v", d)
	}
	// 重复调用只硬退一次
	tr.quit()
	if atomic.LoadInt32(&exits) != 1 {
		t.Fatalf("quit should hard-exit only once, exits=%d", exits)
	}

	// cleanup 卡死：800ms 上限到点后仍必须硬退出
	tr2 := newTrayController(nil)
	block := make(chan struct{})
	defer close(block)
	tr2.cleanup = func() { <-block }
	start = time.Now()
	tr2.quit()
	if atomic.LoadInt32(&exits) != 2 {
		t.Fatalf("hard exit not called when cleanup hangs, exits=%d", exits)
	}
	if d := time.Since(start); d < 700*time.Millisecond || d > 1400*time.Millisecond {
		t.Fatalf("unexpected quit wait %v", d)
	}
}
