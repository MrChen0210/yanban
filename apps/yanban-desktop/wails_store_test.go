package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(t *testing.T, p *preferences, method, body string, expected int) string {
	t.Helper()
	r := httptest.NewRequest(method, "/migration/preferences", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	p.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != expected {
		t.Fatalf("HTTP %d vs %d: %s", w.Code, expected, w.Body)
	}
	return w.Body.String()
}
func TestRoundTripAndReject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	p := &preferences{path: path}
	call(t, p, "GET", "", 200)
	call(t, p, "PUT", `{"appearance":"dark","font_scale":5}`, 200)
	call(t, p, "PUT", `{"appearance":"light","font_scale":0}`, 400)
	call(t, p, "PUT", `{"appearance":"light","font_scale":2,"unknown":true}`, 400)
	if got := call(t, &preferences{path: path}, "GET", "", 200); !strings.Contains(got, `"appearance":"dark","font_scale":5`) {
		t.Fatal(got)
	}
	call(t, p, "PUT", `{"appearance":"light","font_scale":2}`, 200)
	if got := call(t, &preferences{path: path}, "GET", "", 200); !strings.Contains(got, `"appearance":"light","font_scale":2`) {
		t.Fatal(got)
	}
}
func TestBadStoreNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	call(t, &preferences{path: path}, "PUT", `{"appearance":"dark","font_scale":5}`, 500)
	if data, e := os.ReadFile(path); e != nil || string(data) != "broken" {
		t.Fatalf("%q %v", data, e)
	}
}
