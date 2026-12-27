package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMiniQROfflineContract(t *testing.T) {
	var calls atomic.Int32
	scene := strings.Repeat("x", 24)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := calls.Add(1)
		var in map[string]string
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("incorrect request")
			w.WriteHeader(400)
			return
		}
		switch step {
		case 1:
			if in["action"] != "wechat_scene_create" {
				t.Error("wrong start action")
			}
			fmt.Fprintf(w, `{"ok":true,"data":{"qr_scene":%q,"poll_token":"fixture-poll-not-real","qr_image":"data:image/png;base64,iVBORw0KGgoAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","expires_at_ms":%d}}`, scene, time.Now().Add(time.Minute).UnixMilli())
		case 2, 3:
			if in["action"] != "wechat_poll" || in["qr_scene"] != scene || in["poll_token"] != "fixture-poll-not-real" {
				t.Error("incorrect poll")
			}
			if step == 2 {
				fmt.Fprint(w, `{"ok":true,"data":{"status":"pending"}}`)
			} else {
				fmt.Fprint(w, `{"ok":true,"data":{"status":"confirmed","session":{"access_token":"fake"}}}`)
			}
		default:
			t.Error("unnecessary network request")
		}
	}))
	defer srv.Close()
	c, e := newMiniQRClient(srv.URL)
	if e != nil {
		t.Fatal(e)
	}
	c.client = srv.Client()
	s, e := c.start(context.Background())
	if e != nil || s.Scene != scene {
		t.Fatal("did not create a QR challenge", e)
	}
	for _, want := range []string{"pending", "confirmed"} {
		p, e := c.poll(context.Background(), s)
		if e != nil || p.Status != want {
			t.Fatal(want, e)
		}
	}
	s.Expiry = 0
	if _, e = c.poll(context.Background(), s); e == nil || e.Error() != "SCENE_EXPIRED" {
		t.Fatal("expired QR was not rejected")
	}
	if calls.Load() != 3 {
		t.Fatal("expired request reached network")
	}
}
