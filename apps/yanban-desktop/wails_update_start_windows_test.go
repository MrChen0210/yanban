package main

import (
	"context"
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

func TestYanbanUpdateWindowsFixtureChild(t *testing.T) {
	id := os.Getenv("YANBAN_UPDATE_ATTEMPT")
	if id == "" {
		return
	}
	if !roomHex(id, 16) {
		os.Exit(3)
	}
	_ = json.NewEncoder(os.Stdout).Encode(updateChildReady{id, "2.0.0", true})
	// Keep the process alive long enough for independent image verification.
	time.Sleep(3 * time.Second)
	os.Exit(0)
}
func TestYanbanUpdateWindowsSupervisorUsesFreshChild(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(exe)
	if e != nil {
		t.Fatal(e)
	}
	child := filepath.Join(t.TempDir(), "yanban-child.exe")
	g, e := os.Create(child)
	if e != nil {
		f.Close()
		t.Fatal(e)
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(h, g), f)
	f.Close()
	if closeErr := g.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(7 * time.Second)
		for time.Now().Before(deadline) {
			if e := os.Remove(child); e == nil || os.IsNotExist(e) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Error("fixture child did not release its executable")
	})
	image := updateBlob{"fixture.exe", hex.EncodeToString(h.Sum(nil)), n}
	for _, test := range []struct {
		version string
		accept  bool
	}{{"2.0.0", true}, {"2.0.1", false}} {
		old := updateBuild{"1.3.14", strings.Repeat("a", 64), 14}
		next := updateBuild{test.version, image.SHA256, 20}
		journal := &updateJournal{path: filepath.Join(t.TempDir(), "select.json")}
		if e = journal.init(old); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		got, ok, e := tryWindowsUpdateCandidate(ctx, journal, next, image, child, []string{"-test.run=^TestYanbanUpdateWindowsFixtureChild$"})
		cancel()
		want := old
		if test.accept {
			want = next
		}
		if e != nil || ok != test.accept || got != want {
			t.Fatalf("expected %v got %v %t %v", want, got, ok, e)
		}
	}
}
