package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestYanbanUpdateActivationFailureKeepsRunningVersion(t *testing.T) {
	a := updateBuild{"1.3.14", strings.Repeat("a", 64), 14}
	b := updateBuild{"2.0.0", strings.Repeat("b", 64), 20}
	c := updateBuild{"2.0.1", strings.Repeat("c", 64), 21}
	d := updateBuild{"2.0.2", strings.Repeat("d", 64), 22}
	j := &updateJournal{path: filepath.Join(t.TempDir(), "switch.json")}
	if e := j.init(a); e != nil {
		t.Fatal(e)
	}
	at := time.Unix(4000, 0)
	first, e := j.start(b, at)
	if e != nil {
		t.Fatal(e)
	}
	if cur, committed, e := j.finish("stale", updateReadyProof{}, at); e == nil || committed || cur != a {
		t.Fatal("stale result affected active attempt")
	}
	p := updateReadyProof{first.ID, a.Hash, b.Version, true, true}
	if cur, committed, e := j.finish(first.ID, p, at); e != nil || committed || cur != a {
		t.Fatal("old executable was accepted as new")
	}
	if _, e = j.start(b, at); e == nil {
		t.Fatal("failed update looped")
	}
	second, e := j.start(c, at)
	if e != nil {
		t.Fatal(e)
	}
	resumed := &updateJournal{path: j.path}
	chosen, e := resumed.recover()
	if e != nil || chosen != a {
		t.Fatal("interrupted switch did not recover old build")
	}
	if _, ok, e := resumed.finish(second.ID, updateReadyProof{second.ID, c.Hash, c.Version, true, true}, at); e == nil || ok {
		t.Fatal("abandoned acknowledgment accepted")
	}
	third, e := resumed.start(d, at)
	if e != nil {
		t.Fatal(e)
	}
	if cur, committed, e := resumed.finish(third.ID, updateReadyProof{third.ID, d.Hash, d.Version, true, true}, at.Add(time.Second)); e != nil || !committed || cur != d {
		t.Fatal("valid candidate not committed")
	}
	state, e := resumed.load()
	if e != nil || state.Previous == nil || *state.Previous != a {
		t.Fatal("previous build was not preserved")
	}
	if _, e = resumed.start(c, at); e == nil {
		t.Fatal("downgrade accepted")
	}
}
func TestYanbanUpdateActivationUnreadableAndTimeout(t *testing.T) {
	a := updateBuild{"1.3.14", strings.Repeat("a", 64), 14}
	b := updateBuild{"2.0.0", strings.Repeat("b", 64), 20}
	j := &updateJournal{path: filepath.Join(t.TempDir(), "switch.json")}
	if e := j.init(a); e != nil {
		t.Fatal(e)
	}
	at := time.Unix(4000, 0)
	q, e := j.start(b, at)
	if e != nil {
		t.Fatal(e)
	}
	if cur, ok, e := j.finish(q.ID, updateReadyProof{q.ID, b.Hash, b.Version, true, true}, q.Deadline); e != nil || ok || cur != a {
		t.Fatal("late ready changed running version")
	}
	if e = os.WriteFile(j.path, []byte("corrupt"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = j.recover(); e == nil {
		t.Fatal("corrupt journal was trusted")
	}
	if raw, _ := os.ReadFile(j.path); string(raw) != "corrupt" {
		t.Fatal("corrupt journal was overwritten")
	}
}
