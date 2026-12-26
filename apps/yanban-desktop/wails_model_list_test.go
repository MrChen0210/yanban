package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestModelListUsesReadOnlyEndpoint(t *testing.T) {
	var total atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("wrong listing request")
		}
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"z"},{"id":"a"},{"id":"a"},{"id":""},{"id":"bad\nname"}]}`)
		case "/auth/models":
			http.Error(w, "upstream", 401)
		case "/redirect/models":
			http.Redirect(w, r, "/api/v1/models", 302)
		default:
			http.Error(w, "upstream", 404)
		}
	}))
	defer srv.Close()
	m, e := newCompatibleModel(srv.URL+"/api/v1/chat/completions", "test-only", "test")
	if e != nil {
		t.Fatal(e)
	}
	m.client.Transport = srv.Client().Transport
	ids, e := m.listModels(context.Background())
	if e != nil || !reflect.DeepEqual(ids, []string{"a", "z"}) {
		t.Fatal(ids, e)
	}
	for _, x := range []struct {
		path     string
		expected error
	}{
		{"/auth/chat/completions", errModelListAuth},
		{"/missing/chat/completions", errModelListPath},
		{"/redirect/chat/completions", errModelList},
		{"/custom/nonstandard", errModelListPath},
	} {
		m.endpoint = srv.URL + x.path
		if _, e = m.listModels(context.Background()); !errors.Is(e, x.expected) {
			t.Fatal(x.path, e)
		}
	}
	if total.Load() != 4 {
		t.Fatal("unexpected request count", total.Load())
	}
}
