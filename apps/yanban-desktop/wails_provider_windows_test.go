package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProviderSettingsWindows(t *testing.T) {
	const key = "test-only-model-key-6d2c"
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("saved key not used")
		}
		var in struct {
			Model    string
			Messages []chatMessage
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "fixture" || len(in.Messages) != 1 || in.Messages[0].Content != "Reply only OK." {
			t.Error("test sent wrong prompt")
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "model.dpapi")
	fresh := func() *providerSettings {
		s := newProviderSettings(path)
		s.configure = func(endpoint, k, name string) (*compatibleModel, error) {
			m, e := newCompatibleModel(endpoint, k, name)
			if e == nil {
				m.client.Transport = server.Client().Transport
			}
			return m, e
		}
		return s
	}
	s := fresh()
	call := func(method, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/migration/provider", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(out, r)
		if out.Code != code || strings.Contains(out.Body.String(), key) {
			t.Fatalf("got code %d want %d; credential returned: %v", out.Code, code, strings.Contains(out.Body.String(), key))
		}
		return out.Body.String()
	}
	form := func(action, url, k string) string {
		b, _ := json.Marshal(map[string]string{"action": action, "endpoint": url, "model": "fixture", "key": k})
		return string(b)
	}
	read := func() []byte {
		t.Helper()
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	endpoint := server.URL + "/chat"
	call("GET", "", 200)
	call("POST", form("save", endpoint, key), 200)
	if calls.Load() != 0 {
		t.Fatal("save contacted model")
	}
	if b := read(); bytes.Contains(b, []byte(key)) || json.Valid(b) {
		t.Fatal("credentials written as plaintext")
	}
	s = fresh()
	if s.model() == nil || !strings.Contains(call("GET", "", 200), `"has_key":true`) {
		t.Fatal("did not restore settings")
	}
	original := read()
	call("POST", form("test", endpoint, ""), 200)
	if calls.Load() != 1 || !bytes.Equal(original, read()) {
		t.Fatal("connection test wrote settings or called model more than once")
	}
	call("POST", form("test", server.URL+"/other", ""), 400)
	call("POST", form("save", server.URL+"/other", ""), 400)
	if calls.Load() != 1 || !bytes.Equal(original, read()) {
		t.Fatal("switched endpoint reused the key")
	}
	call("POST", form("save", endpoint, ""), 200)
	if v, e := s.read(); e != nil || v.Key != key {
		t.Fatal("blank key did not retain original")
	}
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	s = fresh()
	call("GET", "", 500)
	call("POST", form("save", endpoint, key), 500)
	if string(read()) != "broken" {
		t.Fatal("overwrote unreadable settings")
	}
}
