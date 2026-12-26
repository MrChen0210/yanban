package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type miniQRDesktopFixture struct{}

func fixtureSession(access string, expiry time.Time, nickname string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(
		`{"access_token":%q,"refresh_token":"PRIVATE_REFRESH_FIXTURE","expires_at_ms":%d,"user":{"nickname":%q,"wechat_bound":true}}`,
		access, expiry.UnixMilli(), nickname))
}

func (miniQRDesktopFixture) start(context.Context) (miniQRStart, error) {
	return miniQRStart{Scene: strings.Repeat("x", 24), Secret: "PRIVATE_POLL_FIXTURE", Image: fixtureQRJPEG, Expiry: time.Now().Add(2 * time.Minute).UnixMilli()}, nil
}
func (miniQRDesktopFixture) poll(_ context.Context, q miniQRStart) (miniQRPoll, error) {
	if q.Secret != "PRIVATE_POLL_FIXTURE" {
		panic("wrong fixture")
	}
	return miniQRPoll{Status: "confirmed", Session: fixtureSession("PRIVATE_ACCESS_FIXTURE", time.Now().Add(2*time.Hour), "微信用户abcd")}, nil
}
func (miniQRDesktopFixture) refreshSession(_ context.Context, refresh string) (json.RawMessage, error) {
	if refresh != "PRIVATE_REFRESH_FIXTURE" {
		panic("refresh did not use stored token")
	}
	return fixtureSession("PRIVATE_ACCESS_FIXTURE", time.Now().Add(2*time.Hour), "小明"), nil
}
func (miniQRDesktopFixture) passwordLogin(_ context.Context, account, _ string, _ bool) (json.RawMessage, error) {
	if account == "" {
		panic("empty account")
	}
	return fixtureSession("PRIVATE_ACCESS_FIXTURE", time.Now().Add(2*time.Hour), "小明"), nil
}
func (miniQRDesktopFixture) profile(context.Context, string) (miniProfile, error) {
	return miniProfile{Nickname: "小明", WechatBound: true}, nil
}
func (miniQRDesktopFixture) setNickname(_ context.Context, _, nickname string) (miniProfile, error) {
	return miniProfile{Nickname: nickname, WechatBound: true}, nil
}
func (miniQRDesktopFixture) uploadAvatar(_ context.Context, _, ext, _ string) (miniProfile, error) {
	return miniProfile{Nickname: "小明", WechatBound: true, AvatarRef: "fixture-ref", AvatarHash: strings.Repeat("a", 64)}, nil
}
func (miniQRDesktopFixture) downloadAvatar(context.Context, string) (string, error) {
	return "", fmt.Errorf("no avatar")
}
func (miniQRDesktopFixture) logout(context.Context, string) error { return nil }

func TestMiniQRDesktopDoesNotExposeSession(t *testing.T) {
	d := &miniQRDesktop{svc: miniQRDesktopFixture{}}
	h := d.middleware(http.NotFoundHandler())
	post := func(body, want string) string {
		r := httptest.NewRequest("POST", "/migration/wechat/qr", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		s := w.Body.String()
		if w.Code != 200 || !strings.Contains(s, `"state":"`+want+`"`) || strings.Contains(s, "PRIVATE_") {
			t.Fatalf("invalid reply for %s: %d %s", body, w.Code, s)
		}
		return s
	}
	post(`{"Action":"start"}`, "pending")
	post(`{"Action":"cancel"}`, "idle")
	post(`{"Action":"poll"}`, "idle")
	post(`{"Action":"start"}`, "pending")
	// 扫码确认后云端默认昵称+无头像 => 必须提示设头像昵称。
	if s := post(`{"Action":"poll"}`, "confirmed"); !strings.Contains(s, `"needs_profile":true`) || !strings.Contains(s, "微信用户abcd") {
		t.Fatalf("confirmed view lost profile setup hint: %s", s)
	}
	if !strings.Contains(string(d.session), "PRIVATE_ACCESS_FIXTURE") {
		t.Fatal("confirmed session was not kept in backend memory")
	}
	// 桌面端直接设昵称、设头像（PNG 1x1），走通后不再提示补资料。
	if s := post(`{"Action":"set_nickname","nickname":"小明"}`, "confirmed"); !strings.Contains(s, `"nickname":"小明"`) {
		t.Fatalf("nickname not applied: %s", s)
	}
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLttAAAAABJRU5ErkJggg=="
	if s := post(`{"Action":"set_avatar","extension":"png","bytes_base64":"`+png+`"}`, "confirmed"); strings.Contains(s, `"needs_profile":true`) || !strings.Contains(s, "data:image/png;base64,") {
		t.Fatalf("avatar not applied: %s", s)
	}
	// access 过期后 GET 自动用 refresh 续期，不打回未登录。
	d.session = fixtureSession("PRIVATE_ACCESS_FIXTURE", time.Now().Add(-time.Minute), "小明")
	r := httptest.NewRequest("GET", "/migration/wechat/qr", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"confirmed"`) || strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatalf("refresh on GET failed: %d %s", w.Code, w.Body.String())
	}
	post(`{"Action":"forget"}`, "idle")
	// 账号密码登录与微信登录共用同一会话落盘路径。
	post(`{"Action":"password_login","account":"a@b.c","password":"fixture-password"}`, "confirmed")
}

func (miniQRDesktopFixture) listTasks(ctx context.Context, token string) (miniTaskList, error) {
	if token != "PRIVATE_ACCESS_FIXTURE" {
		panic("task list did not use server session")
	}
	return miniTaskList{Items: []miniTaskSummary{{ID: "task-1", Title: "Mobile fixture task", Status: "completed", Result: "Offline fixture result"}}}, nil
}
