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
	raw := []byte(fmt.Sprintf(`{"access_token":"fixture-private-token","refresh_token":"fixture-refresh-token","expires_at_ms":%d}`, time.Now().Add(time.Minute).UnixMilli()))
	if e := src.save(raw); e != nil {
		t.Fatal(e)
	}
	encoded, e := os.ReadFile(path)
	if e != nil || bytes.Contains(encoded, []byte("fixture-private-token")) || bytes.Contains(encoded, []byte("fixture-refresh-token")) {
		t.Fatal("login tokens persisted in plaintext")
	}
	restart := &miniSessionDisk{path, service}
	restored, e := restart.load()
	if e != nil || !bytes.Contains(restored, []byte("fixture-private-token")) || !bytes.Contains(restored, []byte("fixture-refresh-token")) {
		t.Fatal("incorrect restored content", e)
	}
	if _, e = (&miniSessionDisk{path, "https://other.invalid/auth"}).load(); e == nil {
		t.Fatal("wrong service restored")
	}
	// 旧版行为保留：没有 refresh 且 access 已过期不能保存/恢复。
	if e = restart.save([]byte(`{"access_token":"old","expires_at_ms":1}`)); e == nil {
		t.Fatal("expired session without refresh saved")
	}
	// 带 refresh 的过期 access 允许保存与恢复：重启后由 ensureFresh 静默续期。
	expired := []byte(fmt.Sprintf(`{"access_token":"expired-access","refresh_token":"fixture-refresh-token","expires_at_ms":%d}`, time.Now().Add(-time.Hour).UnixMilli()))
	if e = restart.save(expired); e != nil {
		t.Fatal("expired access with refresh should be storable", e)
	}
	restored, e = restart.load()
	if e != nil || !bytes.Contains(restored, []byte("expired-access")) || !bytes.Contains(restored, []byte("fixture-refresh-token")) {
		t.Fatal("expired access with refresh should restore for renewal", e)
	}
	// 旧版落盘（没有 refresh）过期后仍如实返回不可用。
	if e = restart.save([]byte(fmt.Sprintf(`{"access_token":"old-access","expires_at_ms":%d}`, time.Now().Add(time.Minute).UnixMilli()))); e != nil {
		t.Fatal(e)
	}
	// 手工构造一个无 refresh 已过期的密文文件（模拟旧版过期落盘）：load 必须失败。
	oldPlain := fmt.Sprintf(`{"endpoint":%q,"access_token":"legacy-access","expires_at_ms":%d}`, service, time.Now().Add(-time.Hour).UnixMilli())
	sealed, e := providerProtect([]byte(oldPlain), true)
	if e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, sealed, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = restart.load(); e == nil {
		t.Fatal("legacy expired session without refresh must stay unavailable")
	}
	if e = restart.forget(); e != nil {
		t.Fatal(e)
	}
	if _, e = restart.load(); !os.IsNotExist(e) {
		t.Fatal("session not removed")
	}
}
