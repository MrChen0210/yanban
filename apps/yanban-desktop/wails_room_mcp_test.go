package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRoomMCPBindingCursorAndRetry(t *testing.T) {
	registry := map[string]string{"a": "Muse", "b": "Dot", "c": "Other"}
	r := &roomMessages{path: filepath.Join(t.TempDir(), "r.json"), owner: "owner", member: func(id string) (string, bool) { n, ok := registry[id]; return n, ok }}
	bridge := roomMCP{r, func() []string { return []string{"a", "b", "c"} }}
	call := func(who, req, tool, args string) map[string]any {
		t.Helper()
		v, e := bridge.invoke(who, req, tool, json.RawMessage(args))
		if e != nil {
			t.Fatal(e)
		}
		return v.(map[string]any)
	}
	send, list := "collab_message_send", "collab_message_list"
	args := `{"mentions":["Dot"],"text":"ping","operation_id":"op1"}`
	m := call("a", "r1", send, args)["message"].(roomWire)
	if m.ID != 1 || m.From != "Muse" || m.To != "Dot" {
		t.Fatal(m)
	}
	if call("a", "r2", send, args)["message"].(roomWire).ID != 1 {
		t.Fatal("duplicate")
	}
	call("b", "r3", send, `{"mentions":["Muse"],"text":"pong"}`)
	first := call("b", "r", list, `{"limit":1}`)
	second := call("b", "r", list, `{"since_id":1,"limit":1}`)
	if first["latest_id"] != uint64(1) || first["more"] != true || second["latest_id"] != uint64(2) || second["more"] != false {
		t.Fatalf("lost messages: %v %v", first, second)
	}
	if len(call("c", "r", list, "{}")["messages"].([]roomWire)) != 0 {
		t.Fatal("private message leaked")
	}
	for _, x := range []struct{ who, tool, args string }{{"unknown", list, "{}"}, {"owner", list, "{}"}, {"b", send, `{"from":"Muse","text":"forge"}`}, {"b", send, `{"text":"x","mentions":["unknown"]}`}} {
		if _, e := bridge.invoke(x.who, "x", x.tool, json.RawMessage(x.args)); e == nil {
			t.Fatalf("unexpected success %+v", x)
		}
	}
	registry["c"] = "DOT"
	if _, e := bridge.invoke("a", "x", send, json.RawMessage(args)); e == nil {
		t.Fatal("ambiguous recipient")
	}
	delete(registry, "a")
	if _, e := bridge.invoke("a", "x", list, nil); e == nil {
		t.Fatal("revoked sender allowed")
	}
}
