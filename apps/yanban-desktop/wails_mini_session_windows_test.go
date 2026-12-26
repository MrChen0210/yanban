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
	raw := []byte(fmt.Sprintf(`{"access_token":"fixture-private-token","refresh_token":"not-stored-fixture","expires_at_ms":%d}`, time.Now().Add(time.Minute).UnixMilli()))
	if e := src.save(raw); e != nil {
		t.Fatal(e)
	}
	encoded, e := os.ReadFile(path)
	if e != nil || bytes.Contains(encoded, []byte("fixture-private-token")) {
		t.Fatal("login wasn't encrypted")
	}
	restart := &miniSessionDisk{path, service}
	restored, e := restart.load()
	if e != nil || !bytes.Contains(restored, []byte("fixture-private-token")) || bytes.Contains(restored, []byte("not-stored-fixture")) {
		t.Fatal("incorrect restored content", e)
	}
	if _, e = (&miniSessionDisk{path, "https://other.invalid/auth"}).load(); e == nil {
		t.Fatal("wrong service restored")
	}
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
