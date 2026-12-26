package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestYanbanUpdateRealWailsBinaries(t *testing.T) {
	paths := []string{os.Getenv("YANBAN_UP_TEST_OLD"), os.Getenv("YANBAN_UP_TEST_NEW")}
	if paths[0] == "" || paths[1] == "" {
		t.Skip("requires two local Wails builds and an interactive Windows session")
	}
	read := func(p string) []byte {
		t.Helper()
		f, e := os.Open(p)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		v, e := io.ReadAll(io.LimitReader(f, updateMaxBytes+1))
		if e != nil || len(v) == 0 || int64(len(v)) > updateMaxBytes {
			t.Fatal("invalid fixture image", e)
		}
		return v
	}
	base, next := read(paths[0]), read(paths[1])
	blob := func(name string, data []byte) updateBlob {
		h := sha256.Sum256(data)
		return updateBlob{name, hex.EncodeToString(h[:]), int64(len(data))}
	}
	difference, e := makeUpdateDelta(base, next)
	if e != nil {
		t.Fatal(e)
	}
	old, diff, full := blob("old.exe", base), blob("delta.ybd", difference), blob("Yanban.exe", next)
	pub, private, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	m := updateManifest{Repo: yanbanReleaseRepo, Channel: "dev", Platform: "windows-amd64", Revision: 2, Version: "0.0.1-preview",
		Components: []updateComponent{{ID: "desktop", Full: full, Deltas: []updateDelta{{From: old.SHA256, Blob: diff}}}}}
	raw, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	verified, e := verifyYanbanUpdate(raw, ed25519.Sign(private, raw), pub, "dev", "windows-amd64", 1)
	if e != nil {
		t.Fatal(e)
	}
	plan, e := verified.plan(map[string]string{"desktop": old.SHA256}, false)
	if e != nil || len(plan) != 1 || plan[0].Kind != "delta" {
		t.Fatal(plan, e)
	}
	dir := t.TempDir()
	stage := &updateStaging{dir: dir}
	if e = os.WriteFile(filepath.Join(dir, diff.SHA256+".verified"), difference, 0600); e != nil {
		t.Fatal(e)
	}
	staged, e := stage.patched(plan[0], paths[0])
	if e != nil {
		t.Fatal(e)
	}
	candidate := filepath.Join(dir, "Yanban.exe")
	if e = os.Rename(staged, candidate); e != nil {
		t.Fatal(e)
	}
	profile := filepath.Join(dir, "profile")
	t.Setenv("YANBAN_WAILS_STATE", profile)
	existing := &projects{path: filepath.Join(profile, "projects.json")}
	if e = existing.write([]project{{ID: strings.Repeat("a", 32), Name: "Existing project fixture", Description: "Keep me", Created: 1, Updated: 1}}); e != nil {
		t.Fatal(e)
	}
	before := read(existing.path)
	j := &updateJournal{path: filepath.Join(dir, "versions.json")}
	current := updateBuild{"0.0.0-preview", old.SHA256, 1}
	upgraded := updateBuild{m.Version, full.SHA256, 2}
	if e = j.init(current); e != nil {
		t.Fatal(e)
	}
	var child *os.Process
	var done <-chan struct{}
	t.Cleanup(func() {
		if child != nil {
			_ = child.Kill()
		}
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("fixture child stayed running")
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	selected, accepted, e := launchWindowsUpdateCandidate(ctx, j, upgraded, full, candidate, nil, func(p *os.Process, ch <-chan struct{}) { child, done = p, ch })
	if e != nil || !accepted || selected != upgraded {
		t.Fatalf("real Wails candidate not accepted: %v %t %v", selected, accepted, e)
	}
	after := read(existing.path)
	if !bytes.Equal(before, after) {
		t.Fatal("project data changed during upgrade")
	}
	t.Logf("Native Wails accepted %s: signed fixture patch %d / original download %d bytes; previous image unchanged and project preserved", selected.Version, len(difference), len(next))
}
func TestYanbanUpdateRealWailsReopensPrevious(t *testing.T) {
	oldPath, newPath := os.Getenv("YANBAN_UP_TEST_OLD"), os.Getenv("YANBAN_UP_TEST_NEW")
	if oldPath == "" || newPath == "" {
		t.Skip("requires two local Wails builds and an interactive Windows session")
	}
	fixture := func(path, version string, revision uint64) windowsUpdateImage {
		t.Helper()
		f, e := os.Open(path)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		h := sha256.New()
		n, e := io.Copy(h, io.LimitReader(f, updateMaxBytes+1))
		if e != nil || n > updateMaxBytes || n <= 0 {
			t.Fatal("invalid fixture", e)
		}
		v := hex.EncodeToString(h.Sum(nil))
		return windowsUpdateImage{Build: updateBuild{version, v, revision}, Blob: updateBlob{filepath.Base(path), v, n}, Path: path}
	}
	dir := t.TempDir()
	t.Setenv("YANBAN_WAILS_STATE", filepath.Join(dir, "profile"))
	old := fixture(oldPath, "0.0.0-preview", 1)
	// Simulate a candidate that starts successfully but reports the wrong
	// embedded build version. Its hash is intentionally the actual fixture's.
	wrong := fixture(newPath, "0.0.2-preview", 2)
	j := &updateJournal{path: filepath.Join(dir, "versions.json")}
	if e := j.init(old.Build); e != nil {
		t.Fatal(e)
	}
	var previous *os.Process
	var oldDone <-chan struct{}
	t.Cleanup(func() {
		if previous != nil {
			_ = previous.Kill()
		}
		if oldDone != nil {
			select {
			case <-oldDone:
			case <-time.After(5 * time.Second):
				t.Error("old fixture remained running")
			}
		}
	})
	var nextPID int
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	selected, accepted, e := activateWindowsWithRollback(ctx, j, old, wrong,
		func(p *os.Process, done <-chan struct{}) { previous, oldDone = p, done },
		func(p *os.Process, _ <-chan struct{}) { nextPID = p.Pid })
	if e != nil || accepted || selected != old.Build || previous == nil || previous.Pid == nextPID || nextPID == 0 {
		t.Fatalf("previous did not reopen: %+v %t %v", selected, accepted, e)
	}
	t.Log("The wrong-version candidate was rejected and a fresh real Wails process reported the previous build ready")
}
