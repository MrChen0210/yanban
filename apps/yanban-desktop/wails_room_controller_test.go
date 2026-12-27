package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type roomFakeRelay struct {
	boxes    []string
	want     roomRelayRequest
	value    any
	result   error
	failBind bool
}

func (f *roomFakeRelay) route(_ context.Context, action, _, box, _ string, _ time.Time) error {
	if action == "mcp_route_register" {
		f.boxes = append(f.boxes, box)
	}
	if action == "mcp_route_bind" && f.failBind {
		return errors.New("fixture bind failed")
	}
	return nil
}
func (f *roomFakeRelay) pollOnce(_ context.Context, _ string, dispatch func(roomRelayRequest) (any, error)) error {
	f.value, f.result = dispatch(f.want)
	return nil
}
func TestRoomPairControllerFullMessageFlow(t *testing.T) {
	fake := &roomFakeRelay{}
	ctx := context.Background()
	persisted := 0
	room := &roomMessages{path: filepath.Join(t.TempDir(), "room.json"), owner: "desktop-owner"}
	c := newRoomPairController(fake, room, func(b roomPairBinding, active bool) error {
		if !active || b.Box == "" {
			t.Fatal("bad binding")
		}
		persisted++
		return nil
	})
	muse, token, e := c.invite(ctx, "Muse")
	if e != nil || token == "" {
		t.Fatal(e)
	}
	dot, _, e := c.invite(ctx, "Dot")
	if e != nil || len(fake.boxes) != 2 || fake.boxes[0] == fake.boxes[1] {
		t.Fatal(e)
	}
	invoke := func(id, tool, args string) (any, error) {
		t.Helper()
		fake.want = roomRelayRequest{"req1", tool, json.RawMessage(args)}
		if e := c.poll(ctx, id); e != nil {
			t.Fatal(e)
		}
		return fake.value, fake.result
	}
	if _, e := invoke(muse, "collab_message_list", "{}"); e == nil {
		t.Fatal("unpaired access")
	}
	for id, name := range map[string]string{muse: "Muse", dot: "Dot"} {
		args := "{\"assistant\":\"" + name + "\",\"confirm\":true}"
		v, e := invoke(id, "pair", args)
		if e != nil || v.(map[string]any)["pending"] != true {
			t.Fatal(v, e)
		}
		if e := c.decide(ctx, id, true); e != nil {
			t.Fatal(e)
		}
		v, e = invoke(id, "pair", args)
		if e != nil || v.(map[string]any)["bound"] != true {
			t.Fatal(v, e)
		}
	}
	if persisted != 2 {
		t.Fatal(persisted)
	}
	if _, e := invoke(muse, "collab_message_send", `{"mentions":["Dot"],"text":"ping"}`); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke(dot, "collab_message_send", `{"mentions":["Muse"],"text":"pong"}`); e != nil {
		t.Fatal(e)
	}
	v, e := invoke(muse, "collab_message_list", "{}")
	if e != nil {
		t.Fatal(e)
	}
	messages := v.(map[string]any)["messages"].([]roomWire)
	if len(messages) != 2 || messages[0].From != "Muse" || messages[1].From != "Dot" {
		t.Fatal(messages)
	}
	third, _, e := c.invite(ctx, "Other")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := invoke(third, "pair", `{"assistant":"Other","confirm":true}`); e != nil {
		t.Fatal(e)
	}
	fake.failBind = true
	if e := c.decide(ctx, third, true); e == nil {
		t.Fatal("cloud rejected but locally approved")
	}
	if _, e := invoke(third, "collab_message_list", "{}"); e == nil {
		t.Fatal("failed binding still active")
	}
}
