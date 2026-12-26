package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectCall(p *projects, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	p.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}
func TestProjectHTTPRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projects.json")
	p := &projects{path: path}
	call := func(q string, status int) string {
		t.Helper()
		w := projectCall(p, q)
		if w.Code != status {
			t.Fatalf("want %d got %d: %s", status, w.Code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := call(`{"action":"list"}`, 200); got != "[]" {
		t.Fatal(got)
	}
	var result struct{ Project project }
	if err := json.Unmarshal([]byte(call(`{"action":"create","name":" A ","description":"Draft","instructions":"Keep."}`, 200)), &result); err != nil {
		t.Fatal(err)
	}
	v := result.Project
	if v.Name != "A" || v.ID == "" || v.Created == 0 {
		t.Fatalf("%+v", v)
	}
	call(`{"action":"create","name":"a"}`, 409)
	call(`{"action":"create","name":""}`, 400)
	call(`{"action":"create","name":"one\u0000two"}`, 400)
	call(`{"action":"list"} {}`, 400)
	prefix := `","id":"` + v.ID + `"`
	call(`{"action":"update`+prefix+`,"name":"B","description":"Second","instructions":"New"}`, 200)
	p = &projects{path: path}
	var all []project
	if err := json.Unmarshal([]byte(call(`{"action":"list"}`, 200)), &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].Name != "B" || all[0].Description != "Second" || all[0].Instructions != "New" || all[0].Created != v.Created {
		t.Fatalf("%+v", all)
	}
	call(`{"action":"delete`+prefix+`}`, 200)
	call(`{"action":"delete`+prefix+`}`, 404)
	if got := call(`{"action":"list"}`, 200); got != "[]" {
		t.Fatal(got)
	}
}
func TestBadProjectDatabaseNotOverwritten(t *testing.T) {
	p := &projects{path: filepath.Join(t.TempDir(), "projects.json")}
	if e := os.WriteFile(p.path, []byte("null"), 0600); e != nil {
		t.Fatal(e)
	}
	if w := projectCall(p, `{"action":"create","name":"A"}`); w.Code != 500 {
		t.Fatal(w.Code)
	}
	b, e := os.ReadFile(p.path)
	if e != nil || string(b) != "null" {
		t.Fatal(string(b), e)
	}
}
