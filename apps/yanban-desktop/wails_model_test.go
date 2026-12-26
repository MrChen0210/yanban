package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCompatibleModelTLS(t *testing.T) {
	var redirected atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/success":
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-token" {
				t.Error("wrong request headers")
			}
			var p struct {
				Model    string
				Messages []chatMessage
			}
			if json.NewDecoder(r.Body).Decode(&p) != nil || p.Model != "fixture-version" || len(p.Messages) != 1 || p.Messages[0] != (chatMessage{"user", "OK?"}) {
				t.Error("wrong model request body")
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
		case "/overflow":
			_, _ = io.WriteString(w, strings.Repeat("a", (1<<20)+1))
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		case "/target":
			redirected.Store(true)
		default:
			http.Error(w, "PRIVATE_BODY", 401)
		}
	}))
	defer srv.Close()
	if _, e := newCompatibleModel("http://localhost", "key", "id"); e == nil {
		t.Fatal("accepted unencrypted URL")
	}
	m, e := newCompatibleModel(srv.URL+"/success", "fixture-token", "fixture-version")
	if e != nil {
		t.Fatal(e)
	}
	m.client.Transport = srv.Client().Transport
	prompt := []chatMessage{{"user", "OK?"}}
	if v, e := m.reply(context.Background(), prompt); e != nil || v != "OK" {
		t.Fatal(v, e)
	}
	for _, p := range []string{"/redirect", "/overflow", "/rejected"} {
		m.endpoint = srv.URL + p
		if _, e := m.reply(context.Background(), prompt); e == nil || strings.Contains(e.Error(), "PRIVATE_BODY") {
			t.Fatal(p, e)
		}
	}
	if redirected.Load() {
		t.Fatal("followed a model redirect")
	}
}
