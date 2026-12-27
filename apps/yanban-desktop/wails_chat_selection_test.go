package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatExplicitSelection(t *testing.T) {
	eco, _, _, _, skills, dir := newTestEcosystem(t)
	installTestSkill(t, skills, "lab-helper", "read-real-skill-body")
	s := newChatStore(filepath.Join(dir, "chat.json"))
	s.ecosystem = eco
	f := &chatAttachmentFixture{}
	s.models["demo"] = f
	h := s.middleware(http.NotFoundHandler())
	call := func(body string, code int) string {
		r := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s -> %d %s", body, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	var c conversation
	out := call(`{"action":"create","expert_id":"hydrogeochemistry","skill_ids":["lab-helper"]}`, 200)
	if json.Unmarshal([]byte(out), &c) != nil || c.ID == "" || f.attempts != 0 {
		t.Fatal(out)
	}
	send := `{"action":"send","text":"check","model":"demo","id":"` + c.ID + `"}`
	call(send, 200)
	check := func(want string) {
		for _, m := range f.got {
			if m.Role == "system" && strings.Contains(m.Content, want) {
				return
			}
		}
		t.Fatalf("missing system text %s", want)
	}
	check("你是水文地球化学专家")
	check("read-real-skill-body")
	call(`{"action":"stream","model":"demo","id":"`+c.ID+`","text":"again","expert_team_id":"fluoride-research-team","skill_ids":["lab-helper"]}`, 200)
	check("【专家团】")
	check("水化学类型与水岩作用")
	check("read-real-skill-body")
	call(`{"action":"create","expert_team_id":"fluoride-research-team","expert_id":"general"}`, 400)
	if _, err := ecoAction(t, eco, "set_skill_enabled", `{"skill_id":"lab-helper","enabled":false}`); err != nil {
		t.Fatal(err)
	}
	call(send, 400)
	if f.attempts != 2 {
		t.Fatal(f.attempts)
	}
	all, err := s.read()
	if err != nil || len(all[0].Messages) != 4 || strings.Contains(mustJSON(all), "read-real-skill-body") {
		t.Fatalf("bad saved conversation %v", err)
	}
}
