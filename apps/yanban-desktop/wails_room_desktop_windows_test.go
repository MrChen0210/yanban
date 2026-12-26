package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoomPairDesktopRestoresEncryptedBinding(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "binding.dpapi")
	fake := &roomFakeRelay{}
	r := &roomMessages{path: filepath.Join(dir, "r.json"), owner: "desktop-owner"}
	c, e := openRoomPairDesktop(fake, r, file)
	if e != nil {
		t.Fatal(e)
	}
	serve := c.desktopPair(http.NotFoundHandler())
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/migration/room-pair", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		serve.ServeHTTP(w, req)
		return w
	}
	out := call(`{"action":"invite","name":"Dot"}`)
	if out.Code != 200 {
		t.Fatalf("invite: %d", out.Code)
	}
	var invite struct{ ID, URL string }
	if e = json.Unmarshal(out.Body.Bytes(), &invite); e != nil || invite.URL == "" {
		t.Fatal(e)
	}
	fake.want = roomRelayRequest{"r1", "pair", json.RawMessage(`{"assistant":"Dot","confirm":true}`)}
	if e = c.poll(context.Background(), invite.ID); e != nil || fake.result != nil {
		t.Fatal(e, fake.result)
	}
	if got := call(`{"action":"allow","id":"` + invite.ID + `"}`); got.Code != 200 {
		t.Fatalf("allow: %d", got.Code)
	}
	stored, e := os.ReadFile(file)
	if e != nil || strings.Contains(string(stored), fake.boxes[0]) || strings.Contains(string(stored), invite.URL) {
		t.Fatal("binding was not protected", e)
	}
	rr := &roomMessages{path: r.path, owner: "desktop-owner"}
	c2, e := openRoomPairDesktop(fake, rr, file)
	if e != nil {
		t.Fatal(e)
	}
	serve = c2.desktopPair(http.NotFoundHandler())
	state := call(`{"action":"list"}`)
	if state.Code != 200 || !strings.Contains(state.Body.String(), `"state":"bound"`) || strings.Contains(state.Body.String(), invite.URL) {
		t.Fatal("binding did not restore safely")
	}
	if got := call(`{"action":"remove","id":"` + invite.ID + `"}`); got.Code != 200 {
		t.Fatalf("remove: %d", got.Code)
	}
	c3, e := openRoomPairDesktop(fake, &roomMessages{path: r.path, owner: "desktop-owner"}, file)
	if e != nil || len(c3.snapshot()) != 0 {
		t.Fatal("removed pairing restored", e)
	}
}
