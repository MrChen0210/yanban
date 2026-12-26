package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLivePublicTextSkill(t *testing.T) {
	if os.Getenv("YANBAN_LIVE_SKILL_TEST") != "1" {
		t.Skip("live source check is opt-in")
	}
	store := &skillInstallStore{root: t.TempDir()}
	h := skillTask(skillDownload(http.NotFoundHandler(), store), store)
	inspect := httptest.NewRecorder()
	h.ServeHTTP(inspect, httptest.NewRequest("GET", "/migration/skills/inspect?source=skillmds/skillmd&id=hello-world", nil))
	if inspect.Code != 200 {
		t.Fatalf("public source preview: %d %s", inspect.Code, inspect.Body.String())
	}
	var selection struct {
		skillSelection
		Text string
	}
	if e := json.Unmarshal(inspect.Body.Bytes(), &selection); e != nil || selection.ID != "hello-world" || len(selection.Text) == 0 {
		t.Fatalf("invalid preview record: %v", e)
	}
	post, _ := json.Marshal(selection.skillSelection)
	request := httptest.NewRequest("POST", "/migration/skills/install", bytes.NewReader(post))
	request.Header.Set("Content-Type", "application/json")
	install := httptest.NewRecorder()
	h.ServeHTTP(install, request)
	if install.Code != 200 {
		t.Fatalf("public source installation: %d %s", install.Code, install.Body.String())
	}
	read := httptest.NewRecorder()
	h.ServeHTTP(read, httptest.NewRequest("GET", "/migration/skills/task-text?source=skillmds/skillmd&id=hello-world&rev="+selection.Revision, nil))
	var text struct{ Text string }
	if err := json.Unmarshal(read.Body.Bytes(), &text); err != nil || read.Code != 200 || text.Text != selection.Text {
		t.Fatalf("public source task load: %d %v", read.Code, err)
	}
	msgs := chatModelMessages([]chatMessage{{Role: "user", Content: "Test installed skill"}}, map[int][]chatAttachment{0: {{Name: "skill-hello-world.md", Text: text.Text}}})
	if !strings.Contains(msgs[0].Content, text.Text) {
		t.Fatal("installed skill text missing from model input")
	}
}
