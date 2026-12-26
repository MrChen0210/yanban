package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestYanbanUpdateWindowsUsesActualProcessImage(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(exe)
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.New()
	n, e := io.Copy(h, f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	b := updateBlob{"windows-fixture.exe", hex.EncodeToString(h.Sum(nil)), n}
	pid := uint32(os.Getpid())
	started := time.Now().Add(-time.Hour)
	if e = verifiedWindowsUpdateImage(pid, exe, b, started); e != nil {
		t.Fatal(e)
	}
	if e = verifiedWindowsUpdateImage(pid, filepath.Join(t.TempDir(), "wrong.exe"), b, started); e == nil {
		t.Fatal("arbitrary path accepted")
	}
	wrong := b
	wrong.SHA256 = strings.Repeat("e", 64)
	if e = verifiedWindowsUpdateImage(pid, exe, wrong, started); e == nil {
		t.Fatal("wrong image hash accepted")
	}
	if e = verifiedWindowsUpdateImage(pid, exe, b, time.Now().Add(time.Second)); e == nil {
		t.Fatal("existing process accepted as fresh")
	}
}
