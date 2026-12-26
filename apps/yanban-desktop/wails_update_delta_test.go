package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestYanbanUpdateDeltaRebuildAndVerify(t *testing.T) {
	old := append(bytes.Repeat([]byte("A"), 4096), bytes.Repeat([]byte("B"), 8192)...)
	next := append(append([]byte{}, old[:8192]...), bytes.Repeat([]byte("Z"), 4096)...)
	patch, e := makeUpdateDelta(old, next)
	if e != nil || len(patch) >= len(next) {
		t.Fatal("not a compact patch", e)
	}
	artifact := func(name string, data []byte) updateBlob {
		h := sha256.Sum256(data)
		return updateBlob{name, hex.EncodeToString(h[:]), int64(len(data))}
	}
	base := artifact("old.exe", old)
	blob := artifact("patch", patch)
	target := artifact("new.exe", next)
	dir := t.TempDir()
	basePath := filepath.Join(dir, "old.exe")
	if e = os.WriteFile(basePath, old, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, blob.SHA256+".verified"), patch, 0600); e != nil {
		t.Fatal(e)
	}
	managed := updateStaging{dir: dir}
	choice := updateChoice{"app", "delta", blob, target, base.SHA256}
	out, e := managed.patched(choice, basePath)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(out); e != nil || !bytes.Equal(b, next) {
		t.Fatal("wrong output", e)
	}
	if b, e := os.ReadFile(basePath); e != nil || !bytes.Equal(b, old) {
		t.Fatal("base modified", e)
	}
	wrong := choice
	wrong.Base = target.SHA256
	if _, e = managed.patched(wrong, basePath); e == nil {
		t.Fatal("wrong base accepted")
	}
	wrong = choice
	wrong.Target.SHA256 = base.SHA256
	if _, e = managed.patched(wrong, basePath); e == nil {
		t.Fatal("wrong output hash accepted")
	}
	var data bytes.Buffer
	corrupt := append(append([]byte{}, patch...), 0)
	if e = applyUpdateDelta(bytes.NewReader(old), int64(len(old)), bytes.NewReader(corrupt), &data, int64(len(next))); e == nil {
		t.Fatal("trailing bytes accepted")
	}
	corrupt = append([]byte{}, patch...)
	corrupt[5] = 0xff
	data.Reset()
	if e = applyUpdateDelta(bytes.NewReader(old), int64(len(old)), bytes.NewReader(corrupt), &data, int64(len(next))); e == nil {
		t.Fatal("copy beyond base accepted")
	}
	if _, e = makeUpdateDelta([]byte("a"), []byte("b")); e == nil {
		t.Fatal("oversize patch emitted")
	}
}
