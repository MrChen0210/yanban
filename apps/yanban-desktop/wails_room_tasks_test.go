package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoomTaskAPISeparatesApprovalAndExactRevision(t *testing.T) {
	ids := map[string]string{"m": "Muse", "d": "Dot", "x": "Other"}
	r := &roomMessages{owner: "owner", member: func(id string) (string, bool) { n, ok := ids[id]; return n, ok }}
	a := roomTaskAPI{&roomLedger{path: filepath.Join(t.TempDir(), "tasks.json")}, r}
	owner := roomActor{ID: "owner", Owner: true}
	worker := roomActor{ID: "m"}
	reviewer := roomActor{ID: "d"}
	op := func(actor roomActor, verb, args string, ok bool) any {
		t.Helper()
		res, e := a.perform(actor, verb, json.RawMessage(args))
		if (e == nil) != ok {
			t.Fatalf("%s: %v", verb, e)
		}
		return res
	}
	assign := `{"task_id":"t1","operation_id":"assign","title":"Fix","worker":"m","reviewer":"d","files":["ui/main.js"],"note":"Verify the startup screen"}`
	op(worker, "assign", assign, false)
	t1 := op(owner, "assign", assign, true).(roomTask)
	if t1.Criteria != "Verify the startup screen" {
		t.Fatal(t1)
	}
	op(worker, "claim", `{"task_id":"t1","operation_id":"claim"}`, true)
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	withRev := func(operation, rev string) string {
		return `{"task_id":"t1","operation_id":"` + operation + `","note":"test result","revision":"` + rev + `"}`
	}
	op(worker, "handoff", withRev("h1", first), true)
	op(worker, "approve", withRev("bad1", first), false)
	op(reviewer, "reject", withRev("r1", first), true)
	op(worker, "handoff", withRev("h2", second), true)
	op(reviewer, "approve", withRev("bad2", first), false)
	op(reviewer, "approve", withRev("a2", second), true)
	if out := op(roomActor{ID: "x"}, "list", "{}", true).(map[string]any); len(out["tasks"].([]roomTask)) != 0 {
		t.Fatal("unrelated assistant saw task")
	}
	if _, ok, e := a.invoke(reviewer, "action", json.RawMessage(`{"action":"collab_task_assign","params":{}}`)); !ok || e == nil {
		t.Fatal("remote assignment not rejected")
	}
}
