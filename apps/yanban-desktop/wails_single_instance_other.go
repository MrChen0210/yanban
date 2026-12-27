//go:build !windows

package main

import "sync"

var singleInstanceMu sync.Mutex
var singleInstanceHeld = map[string]bool{}

func acquireSingleInstance(scope string) (func(), bool) {
	singleInstanceMu.Lock()
	defer singleInstanceMu.Unlock()
	if singleInstanceHeld[scope] {
		return func() {}, false
	}
	singleInstanceHeld[scope] = true
	return func() {
		singleInstanceMu.Lock()
		delete(singleInstanceHeld, scope)
		singleInstanceMu.Unlock()
	}, true
}

func focusExistingWindow() {}

func singleInstanceMutexHeld(scope string) bool {
	singleInstanceMu.Lock()
	defer singleInstanceMu.Unlock()
	return singleInstanceHeld[scope]
}

func yanbanVisibleWindows() []desktopWindowRow { return []desktopWindowRow{} }