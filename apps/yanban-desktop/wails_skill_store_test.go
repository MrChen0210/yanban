package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalSkillInstallAndReload(t *testing.T) {
	root := t.TempDir()
	id := skillIdentity{"owner", "repo", "paper-check", strings.Repeat("a", 40)}
	body := []byte("---\nname: paper-check\ndescription: Check a sample draft.\n---\nCheck headings.")
	first := skillInstallStore{root: root}
	if _, err := first.install(id, body); err != nil {
		t.Fatal(err)
	}
	fresh := skillInstallStore{root: root}
	got, err := fresh.load(id)
	if err != nil || got != string(body) {
		t.Fatalf("reload failed: %v", err)
	}
	if _, err = fresh.install(id, body); !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate: %v", err)
	}
	changed := id
	changed.Revision = strings.Repeat("b", 40)
	if _, err = fresh.load(changed); err == nil {
		t.Fatal("loaded wrong revision")
	}
	key, _ := id.key()
	if err = os.WriteFile(filepath.Join(root, key, "SKILL.md"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = fresh.load(id); err == nil {
		t.Fatal("accepted unexpectedly changed file")
	}
}
func TestBadSkillManifestDoesNotInstall(t *testing.T) {
	s := skillInstallStore{root: t.TempDir()}
	id := skillIdentity{"owner", "repo", "paper-check", strings.Repeat("a", 40)}
	for _, text := range []string{"plain", "---\nname: different\n---\nCheck.", strings.Repeat("x", maxSkillManifest+1)} {
		if _, err := s.install(id, []byte(text)); err == nil {
			t.Fatal("invalid skill installed")
		}
	}
	ls, err := os.ReadDir(s.root)
	if err != nil || len(ls) != 0 {
		t.Fatalf("invalid install left files: %v", err)
	}
}
