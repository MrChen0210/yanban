package main

import (
	"path/filepath"
	"testing"
)

func TestSingleInstanceOnlyOneOwnerPerScope(t *testing.T) {
	scope := filepath.Join(t.TempDir(), "state")
	release, first := acquireSingleInstance(scope)
	if !first {
		t.Fatal("first instance rejected")
	}
	// 同一状态目录的第二次启动必须被拒绝（前端不会创建第二个窗口）。
	rel2, second := acquireSingleInstance(scope)
	if second {
		t.Fatal("second instance allowed")
	}
	rel2() // no-op release must not free the first owner's lock
	relOther, other := acquireSingleInstance(scope + "-other")
	if !other {
		t.Fatal("other scope should be independent")
	}
	relOther()
	release()
	rel3, again := acquireSingleInstance(scope)
	if !again {
		t.Fatal("lock not released")
	}
	rel3()
}