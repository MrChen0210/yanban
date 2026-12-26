package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type failedChatModel struct{}

func (failedChatModel) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("simulated upstream failure")
}
func TestConversationLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.json")
	s := newChatStore(path)
	call := func(q chatRequest, want int) []byte {
		t.Helper()
		b, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d: %s", q.Action, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	read := func(b []byte) conversation {
		t.Helper()
		var c conversation
		if e := json.Unmarshal(b, &c); e != nil {
			t.Fatal(e)
		}
		return c
	}
	c := read(call(chatRequest{Action: "create"}, 200))
	id := c.ID
	call(chatRequest{Action: "send", ID: id, Model: "fixture", Text: "hello"}, 200)
	s = newChatStore(path)
	saved := read(call(chatRequest{Action: "get", ID: id}, 200))
	if len(saved.Messages) != 2 || saved.Messages[0] != (chatMessage{"user", "hello"}) || saved.Messages[1] != (chatMessage{"assistant", "这是离线模拟的示例回复。配置真实模型后，这里会显示模型的回答。"}) {
		t.Fatal(saved)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	s.models["fails"] = failedChatModel{}
	call(chatRequest{Action: "send", ID: id, Model: "fails", Text: "pending"}, 502)
	call(chatRequest{Action: "send", ID: id, Model: "fixture", Text: " "}, 400)
	call(chatRequest{Action: "send", ID: id, Model: "unknown", Text: "pending"}, 400)
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("failed sends changed the stored conversation", e)
	}
	call(chatRequest{Action: "delete", ID: id}, 200)
	s = newChatStore(path)
	call(chatRequest{Action: "get", ID: id}, 404)
	if got := call(chatRequest{Action: "list"}, 200); string(bytes.TrimSpace(got)) != "[]" {
		t.Fatal(string(got))
	}
	if e := os.WriteFile(path, []byte("null"), 0600); e != nil {
		t.Fatal(e)
	}
	call(chatRequest{Action: "create"}, 500)
	got, e := os.ReadFile(path)
	if e != nil || string(got) != "null" {
		t.Fatal(string(got), e)
	}
}
