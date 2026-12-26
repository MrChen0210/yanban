package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 现网小程序码是 JPEG（微信 getwxacode 返回），夹具按现网形状给 JPEG，
// 防止再退回只认 PNG、真机必挂。
const fixtureQRJPEG = "data:image/jpeg;base64,/9j/4AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/9k="

func TestMiniQROfflineContract(t *testing.T) {
	var calls atomic.Int32
	scene := strings.Repeat("x", 24)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := calls.Add(1)
		var in map[string]any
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
			fmt.Fprintf(w, `{"ok":true,"data":{"qr_scene":%q,"poll_token":"fixture-poll-not-real","qr_image":%q,"qr_error":null,"expires_at_ms":%d}}`, scene, fixtureQRJPEG, time.Now().Add(2*time.Minute).UnixMilli())
		case 2, 3:
			if in["action"] != "wechat_poll" || in["qr_scene"] != scene || in["poll_token"] != "fixture-poll-not-real" {
				t.Error("incorrect poll")
			}
			if step == 2 {
				fmt.Fprint(w, `{"ok":true,"data":{"status":"pending"}}`)
			} else {
				fmt.Fprintf(w, `{"ok":true,"data":{"status":"confirmed","session":{"access_token":"fake","refresh_token":"fake-refresh","expires_at_ms":%d,"user":{"nickname":"微信用户abcd","wechat_bound":true}}}}`, time.Now().Add(2*time.Hour).UnixMilli())
			}
		case 4:
			if in["action"] != "profile_update" || in["nickname"] != "小明" {
				t.Error("incorrect profile update")
			}
			fmt.Fprint(w, `{"ok":true,"data":{"nickname":"小明","wechat_bound":true}}`)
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
		if want == "confirmed" {
			rec, e := parseMiniSession(p.Session)
			if e != nil || rec.Refresh == "" || !rec.User.needsSetup() {
				t.Fatal("confirmed session lost refresh/profile", e)
			}
		}
	}
	if p, e := c.setNickname(context.Background(), "fake", "小明"); e != nil || p.Nickname != "小明" {
		t.Fatal("set nickname failed", e)
	}
	s.Expiry = 0
	var q *miniQRError
	if _, e = c.poll(context.Background(), s); !errors.As(e, &q) || q.Code != "SCENE_EXPIRED" {
		t.Fatal("expired QR was not rejected")
	}
	if calls.Load() != 4 {
		t.Fatal("expired request reached network")
	}
}

func TestMiniQRDefaultEndpoint(t *testing.T) {
	t.Setenv("YANBAN_WECHAT_AUTH_URL", "")
	d := newMiniQRDesktop(t.TempDir() + "/wechat-session.dpapi")
	if d.svc == nil || d.view().State == "unconfigured" {
		t.Fatal("shipped build must default to the live login endpoint")
	}
	t.Setenv("YANBAN_WECHAT_AUTH_URL", "not-a-url")
	if newMiniQRDesktop(t.TempDir()+"/x.dpapi").svc != nil {
		t.Fatal("explicit invalid override must stay unconfigured")
	}
}
