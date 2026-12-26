package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompatibleModelStreamDeliversIncrementalContent(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Stream bool `json:"stream"`
		}
		if r.Header.Get("Authorization") != "Bearer fixture-only" || r.Header.Get("Accept") != "text/event-stream" || json.NewDecoder(r.Body).Decode(&in) != nil || !in.Stream {
			t.Error("bad request")
			http.Error(w, "invalid", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"one\"}}]}\r\n\r\n")
		f.Flush()
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" two\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	m, e := newCompatibleModel(srv.URL, "fixture-only", "fixture")
	if e != nil {
		t.Fatal(e)
	}
	m.client.Transport = srv.Client().Transport
	var chunks []string
	if e = m.stream(context.Background(), []chatMessage{{"user", "OK"}}, func(d string) error { chunks = append(chunks, d); return nil }); e != nil || len(chunks) != 2 || strings.Join(chunks, "") != "one two" {
		t.Fatal(chunks, e)
	}
	data := `data: {"choices":[{"delta":{"content":"partial"}}]}` + "\n\n"
	if e = consumeModelSSE(strings.NewReader(data), func(d string) error { return nil }); e == nil {
		t.Fatal("truncated response falsely completed")
	}
	data = ": heartbeat\ndata: {\"choices\":\ndata: [{\"delta\":{\"content\":\"a\"}}]}\n\ndata: [DONE]\n\n"
	var merged string
	if e = consumeModelSSE(strings.NewReader(data), func(d string) error { merged += d; return nil }); e != nil || merged != "a" {
		t.Fatal(merged, e)
	}
}
