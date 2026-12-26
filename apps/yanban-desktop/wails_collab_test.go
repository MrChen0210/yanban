package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCollabLedgerHandoff(t *testing.T) {
	l := &roomLedger{path: filepath.Join(t.TempDir(), "room.json")}
	owner, muse, dot := roomActor{"owner", true}, roomActor{"muse-uid", false}, roomActor{"dot-uid", false}
	run := func(a roomActor, op roomOperation, want string) {
		t.Helper()
		got, e := l.apply(a, op)
		if want == "" {
			if e == nil {
				t.Fatal("unexpected approval", op.Action)
			}
			return
		}
		if e != nil || got.State != want {
			t.Fatal(op.Action, got.State, e)
		}
	}
	assign := func(id, path string) roomOperation {
		return roomOperation{Action: "assign", OperationID: id, TaskID: id, Title: "Work " + id, Worker: muse.ID, Reviewer: dot.ID, Files: []string{path}}
	}
	first := assign("one", "UI")
	run(muse, first, "")
	run(owner, first, "queued")
	run(owner, first, "queued")
	bad := first
	bad.Title = "different"
	run(owner, bad, "")
	run(owner, assign("two", "ui/main.html"), "queued")
	run(owner, assign("three", "docs/readme.md"), "queued")
	run(owner, assign("outside", "a/../outside"), "")
	claim := func(op, id string) roomOperation { return roomOperation{Action: "claim", OperationID: op, TaskID: id} }
	run(muse, claim("claim1", "one"), "editing")
	run(muse, claim("claim2", "two"), "")
	run(muse, claim("claim3", "three"), "editing")
	v1, v2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	step := func(name, op, rev string) roomOperation {
		return roomOperation{Action: name, OperationID: op, TaskID: "one", Revision: rev, Note: "test result"}
	}
	run(muse, step("handoff", "submit", v1), "review")
	run(muse, step("approve", "self", v1), "")
	run(dot, step("reject", "changes", v1), "changes_requested")
	run(muse, step("handoff", "same", v1), "")
	run(muse, step("handoff", "retest", v2), "review")
	l = &roomLedger{path: l.path}
	run(dot, step("approve", "stale", v1), "")
	run(dot, step("approve", "accept-new", v2), "approved")
	run(muse, claim("claim-new", "two"), "editing")
}
