package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type stoppableFixture struct{}

func (stoppableFixture) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("must stream")
}
func (stoppableFixture) stream(ctx context.Context, _ []chatMessage, emit func(string) error) error {
	if e := emit("partial text"); e != nil {
		return e
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(6 * time.Second):
		return errors.New("stop did not arrive")
	}
}
func TestChatStreamStopKeepsPartialAcrossReload(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	s.models["stoppable"] = stoppableFixture{}
	v := httptest.NewServer(s.middleware(http.NotFoundHandler()))
	defer v.Close()
	post := func(x any) *http.Response {
		t.Helper()
		b, _ := json.Marshal(x)
		r, e := v.Client().Post(v.URL+"/migration/chat", "application/json", bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	open := post(map[string]string{"action": "create"})
	var c conversation
	if e := json.NewDecoder(open.Body).Decode(&c); e != nil {
		t.Fatal(e)
	}
	open.Body.Close()
	stream := post(map[string]string{"action": "stream", "id": c.ID, "model": "stoppable", "text": "my prompt"})
	defer stream.Body.Close()
	scan := bufio.NewScanner(stream.Body)
	if !strings.Contains(stream.Header.Get("Content-Type"), "x-ndjson") || !scan.Scan() || !strings.Contains(scan.Text(), "start") || !scan.Scan() || !strings.Contains(scan.Text(), "partial text") {
		t.Fatal("did not receive incremental output")
	}
	stop := post(map[string]string{"action": "stop", "id": c.ID})
	stop.Body.Close()
	if stop.StatusCode != 200 {
		t.Fatal(stop.StatusCode)
	}
	var final streamChatEvent
	if !scan.Scan() || json.Unmarshal(scan.Bytes(), &final) != nil || final.State != "stopped" || final.Conversation == nil {
		t.Fatalf("bad terminal event: %s", scan.Text())
	}
	stored, e := s.read()
	if e != nil || len(stored) != 1 || len(stored[0].Messages) != 2 || stored[0].Partial[1] != "stopped" || stored[0].Messages[1].Content != "partial text" {
		t.Fatal(stored, e)
	}
}
