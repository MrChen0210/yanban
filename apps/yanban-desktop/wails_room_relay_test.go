package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRoomRelayRegistersAndRepliesBeforeAcknowledging(t *testing.T) {
	var calls []string
	refusePut := false
	box, hash := strings.Repeat("a", 32), strings.Repeat("b", 64)
	frame := base64.StdEncoding.EncodeToString([]byte(`{"req_id":"r1","name":"collab_message_list","arguments":{}}`))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in["box"] != box {
			http.Error(w, "unexpected request", 400)
			return
		}
		action, _ := in["action"].(string)
		calls = append(calls, action)
		var out any
		switch action {
		case "mcp_route_register":
			if in["route_hash"] != hash {
				t.Error("wrong route")
			}
			out = map[string]any{"registered": true, "bound": false}
		case "mcp_route_bind":
			out = map[string]any{"bound": true, "assistant": in["assistant"]}
		case "relay_poll":
			out = map[string]any{"frames": []roomRelayFrame{{"f1", "c", "mcp1", 1, frame}}}
		case "relay_put":
			encoded, _ := in["data"].(string)
			b, _ := base64.StdEncoding.DecodeString(encoded)
			if in["from"] != "h" || in["sid"] != "mcp1" || !strings.Contains(string(b), `"req_id":"r1"`) {
				t.Error("wrong response")
			}
			out = map[string]any{"stored": !refusePut}
		case "relay_ack":
			out = map[string]any{"acked": 1}
		default:
			http.Error(w, "unexpected action", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": out})
	}))
	defer srv.Close()
	relay := roomRelay{srv.URL, srv.Client()}
	ctx := context.Background()
	if e := relay.route(ctx, "mcp_route_register", hash, box, "", time.Now().Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if e := relay.route(ctx, "mcp_route_bind", hash, box, "Dot", time.Time{}); e != nil {
		t.Fatal(e)
	}
	h := func(q roomRelayRequest) (any, error) {
		if q.Tool != "collab_message_list" {
			return nil, fmt.Errorf("wrong tool")
		}
		return map[string]any{"latest_id": 0}, nil
	}
	refusePut = true
	if e := relay.pollOnce(ctx, box, h); e == nil {
		t.Fatal("unconfirmed response signaled success")
	}
	refusePut = false
	if e := relay.pollOnce(ctx, box, h); e != nil {
		t.Fatal(e)
	}
	want := []string{"mcp_route_register", "mcp_route_bind", "relay_poll", "relay_put", "relay_poll", "relay_put", "relay_ack"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("wrong sequence: %v", calls)
	}
}
func TestRoomRelayDoesNotFollowRedirect(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			t.Error("relay followed redirect")
			return
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	relay := roomRelay{srv.URL, srv.Client()}
	if e := relay.call(context.Background(), map[string]any{}, nil); e == nil {
		t.Fatal("accepted redirect")
	}
}
