package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type chatAttachmentFixture struct {
	attempts int
	got      []chatMessage
}

func (f *chatAttachmentFixture) reply(_ context.Context, history []chatMessage) (string, error) {
	f.attempts++
	f.got = history
	return "OK", nil
}
func TestChatAttachmentFailureCannotSendTextOnly(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	f := &chatAttachmentFixture{}
	s.models["sample"] = f
	h := s.middleware(http.NotFoundHandler())
	request := func(q chatRequest) *httptest.ResponseRecorder {
		t.Helper()
		p, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(p))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var c conversation
	if e := json.Unmarshal(request(chatRequest{Action: "create"}).Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	q := chatRequest{Action: "stream", ID: c.ID, Model: "sample", Text: "Read attached", Attachments: []chatAttachment{{"not-ready.pdf", ""}}}
	if v := request(q); v.Code != 400 || f.attempts != 0 {
		t.Fatalf("failed attachment led to send: %d %d", v.Code, f.attempts)
	}
	q.Attachments = []chatAttachment{{"notes.txt", "unique local text"}}
	if v := request(q); v.Code != 200 || f.attempts != 1 || len(f.got) == 0 || f.got[len(f.got)-1].Role != "user" || !strings.Contains(f.got[len(f.got)-1].Content, "unique local text") {
		t.Fatalf("valid file not bound: %d", v.Code)
	}
	all, e := s.read()
	if e != nil || len(all) != 1 || all[0].Messages[0].Content != "Read attached" || len(all[0].Attachments[0]) != 1 || all[0].Attachments[0][0].Name != "notes.txt" {
		t.Fatal(all, e)
	}
	q.Attachments = nil
	q.Text = "Follow up"
	if v := request(q); v.Code != 200 || len(f.got)<3 || f.got[len(f.got)-3].Role!="user" || !strings.Contains(f.got[len(f.got)-3].Content, "unique local text") {
		t.Fatal("follow-up lost attachment")
	}
	q.Attachments = []chatAttachment{{"notes.txt", "\x00"}}
	if v := request(q); v.Code != 400 || f.attempts != 2 {
		t.Fatal("binary text sent")
	}
}
