package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMiniSessionWindowsProtectedRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.dpapi")
	service := "https://fixture.invalid/auth"
	src := miniSessionDisk{path, service}
	// access 2 小时、refresh 30 天：两者都加密落盘，重启靠 refresh 续期；
	// 昵称随会话一起存，重启侧栏直接显示。
	raw := []byte(fmt.Sprintf(`{"access_token":"fixture-private-token","refresh_token":"fixture-refresh-token","expires_at_ms":%d,"user":{"nickname":"小明","wechat_bound":true}}`, time.Now().Add(2*time.Hour).UnixMilli()))
	if e := src.save(raw); e != nil {
		t.Fatal(e)
	}
	encoded, e := os.ReadFile(path)
	if e != nil || bytes.Contains(encoded, []byte("fixture-private-token")) || bytes.Contains(encoded, []byte("fixture-refresh-token")) {
		t.Fatal("login wasn't encrypted")
	}
	restart := &miniSessionDisk{path, service}
	restored, e := restart.load()
	if e != nil || !bytes.Contains(restored, []byte("fixture-private-token")) || !bytes.Contains(restored, []byte("fixture-refresh-token")) || !bytes.Contains(restored, []byte("小明")) {
		t.Fatal("incorrect restored content", e)
	}
	if _, e = (&miniSessionDisk{path, "https://other.invalid/auth"}).load(); e == nil {
		t.Fatal("wrong service restored")
	}
	// access 已过期但有 refresh：仍可恢复，桌面端刷新后再用。
	expired := []byte(fmt.Sprintf(`{"access_token":"old-access","refresh_token":"fixture-refresh-token","expires_at_ms":%d}`, time.Now().Add(-time.Hour).UnixMilli()))
	if e = restart.save(expired); e != nil {
		t.Fatal("refreshable session rejected", e)
	}
	if _, e = restart.load(); e != nil {
		t.Fatal("refreshable session not restored", e)
	}
	// 过期且无 refresh 的旧会话不存。
	if e = restart.save([]byte(`{"access_token":"old","expires_at_ms":1}`)); e == nil {
		t.Fatal("expired session saved")
	}
	if e = restart.forget(); e != nil {
		t.Fatal(e)
	}
	if _, e = restart.load(); !os.IsNotExist(e) {
		t.Fatal("session not removed")
	}
}
