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
	"strings"
	"testing"
)

type failedChatModel struct{}

func (failedChatModel) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("simulated upstream failure")
}

type staticChatModel struct{ text string }

func (m staticChatModel) reply(ctx context.Context, _ []chatMessage) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	return m.text, nil
}

func TestConversationLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.json")
	s := newChatStore(path)
	s.models["ok"] = staticChatModel{text: "真实模型回复"}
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
	// 写死示例模型已删除：没有配置真实模型时 fixture 不是可用模型。
	empty := newChatStore(filepath.Join(t.TempDir(), "empty.json"))
	if got := empty.selectModel(context.Background(), "fixture"); got != nil {
		t.Fatal("fixture model must not exist")
	}
	models := func() []string {
		r := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(`{"action":"models"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		empty.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		var ids []string
		_ = json.Unmarshal(w.Body.Bytes(), &ids)
		return ids
	}()
	if len(models) != 0 {
		t.Fatalf("unconfigured models must be empty, got %v", models)
	}
	call(chatRequest{Action: "send", ID: "x", Model: "fixture", Text: "hello"}, 404)
	c := read(call(chatRequest{Action: "create"}, 200))
	id := c.ID
	call(chatRequest{Action: "send", ID: id, Model: "ok", Text: "hello"}, 200)
	s = newChatStore(path)
	s.models["ok"] = staticChatModel{text: "真实模型回复"}
	saved := read(call(chatRequest{Action: "get", ID: id}, 200))
	if len(saved.Messages) != 2 || saved.Messages[0] != (chatMessage{"user", "hello"}) || saved.Messages[1] != (chatMessage{"assistant", "真实模型回复"}) {
		t.Fatal(saved)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	s.models["fails"] = failedChatModel{}
	call(chatRequest{Action: "send", ID: id, Model: "fails", Text: "pending"}, 502)
	call(chatRequest{Action: "send", ID: id, Model: "ok", Text: " "}, 400)
	call(chatRequest{Action: "send", ID: id, Model: "unknown", Text: "pending"}, 400)
	call(chatRequest{Action: "send", ID: id, Model: "fixture", Text: "pending"}, 400)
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
