package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMiniStatusShowsConnectedAfterWeChatLogin(t *testing.T) {
	dir := t.TempDir()
	disk := &miniSessionDisk{path: filepath.Join(dir, "wechat-session.dpapi"), endpoint: "https://auth.example.test/api"}
	raw, _ := json.Marshal(miniSavedSession{Access: "secret-access-token", Expiry: time.Now().Add(time.Hour).UnixMilli()})
	if e := disk.save(raw); e != nil {
		t.Fatal(e)
	}
	saved, e := disk.load()
	if e != nil {
		t.Fatal(e)
	}
	d := &miniQRDesktop{svc: miniQRDesktopFixture{}, disk: disk, session: saved, state: "confirmed"}
	h := d.middleware(http.NotFoundHandler())
	for _, path := range []string{"/migration/mini/status", "/migration/wechat/status", "/migration/wechat/qr", "/migration/mobile/sync-status", "/migration/auth/session"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `"connected":true`) || !strings.Contains(body, `"wechat_logged_in":true`) ||
			!strings.Contains(body, `"qr_required":false`) || !strings.Contains(body, `"wechat_scene_create"`) ||
			!strings.Contains(body, `"mtask_list"`) || !strings.Contains(body, `"state":"confirmed"`) {
			t.Fatalf("%s => %d %s", path, w.Code, body)
		}
		if strings.Contains(body, "secret-access-token") || strings.Contains(body, "qr_image") {
			t.Fatalf("%s leaked session or QR: %s", path, body)
		}
	}
	// 已登录后再次 start 不得重新扫码
	r := httptest.NewRequest("POST", "/migration/wechat/qr", strings.NewReader(`{"Action":"start"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatalf("start after confirmed => %d %s", w.Code, w.Body.String())
	}
}

func TestMiniStatusUnconfiguredIsHonest(t *testing.T) {
	d := &miniQRDesktop{}
	w := httptest.NewRecorder()
	d.middleware(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "/migration/mini/status", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"unconfigured"`) || !strings.Contains(w.Body.String(), `"connected":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// 默认应带官方登录入口（除非环境覆盖），确保开箱可用而不是永久 unconfigured。
	if got := wechatAuthEndpoint(); !strings.HasPrefix(got, "https://") {
		t.Fatal(got)
	}
}
