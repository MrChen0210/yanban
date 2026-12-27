package main

import (
	"path/filepath"
	"testing"
)

func TestRoomMessagesDirectionalAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.json")
	makeRoom := func() *roomMessages {
		return &roomMessages{path: path, owner: "desktop-owner", member: func(id string) (string, bool) {
			v, ok := map[string]string{"muse-id": "Muse", "dot-id": "Dot", "other-id": "Other"}[id]
			return v, ok
		}}
	}
	r := makeRoom()
	owner, muse, dot, other := roomActor{"desktop-owner", true}, roomActor{"muse-id", false}, roomActor{"dot-id", false}, roomActor{"other-id", false}
	m, e := r.send(muse, "retry-id", dot.ID, "test to Dot")
	if e != nil || m.Seq != 1 || m.Name != "Muse" {
		t.Fatal(m, e)
	}
	r = makeRoom()
	again, e := r.send(muse, "retry-id", dot.ID, "test to Dot")
	if e != nil || again.Seq != m.Seq || again.To != m.To || again.Text != m.Text || len(again.Mentions) != len(m.Mentions) {
		t.Fatal(again, e)
	}
	if _, e = r.send(muse, "retry-id", dot.ID, "different"); e == nil {
		t.Fatal("reused ID accepted different text")
	}
	if msg, e := r.send(dot, "retry-id", muse.ID, "test reply"); e != nil || msg.Seq != 2 || msg.Name != "Dot" {
		t.Fatal(msg, e)
	}
	if _, e = r.send(roomActor{"muse-id", true}, "fake", "", "wrong"); e == nil {
		t.Fatal("assistant spoofed owner")
	}
	if _, e = r.page(roomActor{"unknown", false}, 0); e == nil {
		t.Fatal("unpaired reader accepted")
	}
	if p, e := r.page(owner, 0); e != nil || len(p.Messages) != 2 || p.Cursor != 2 {
		t.Fatal(p, e)
	}
	if p, e := r.page(other, 0); e != nil || len(p.Messages) != 0 || p.Cursor != 2 {
		t.Fatal(p, e)
	}
	if p, e := r.page(dot, 1); e != nil || len(p.Messages) != 1 || p.Messages[0].Sender != dot.ID {
		t.Fatal(p, e)
	}
	if _, e = r.send(owner, "broadcast", "", "test broadcast"); e != nil {
		t.Fatal(e)
	}
	if p, e := r.page(other, 2); e != nil || len(p.Messages) != 1 || p.Messages[0].Sender != owner.ID {
		t.Fatal(p, e)
	}
}
