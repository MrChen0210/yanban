package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type miniQRDesktopFixture struct{}

func (miniQRDesktopFixture) start(context.Context) (miniQRStart, error) {
	return miniQRStart{Scene: strings.Repeat("x", 24), Secret: "PRIVATE_POLL_FIXTURE", Image: "data:image/png;base64,iVBORw0KGgoAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Expiry: time.Now().Add(time.Minute).UnixMilli()}, nil
}
func (miniQRDesktopFixture) poll(_ context.Context, q miniQRStart) (miniQRPoll, error) {
	if q.Secret != "PRIVATE_POLL_FIXTURE" {
		panic("wrong fixture")
	}
	return miniQRPoll{Status: "confirmed", Session: []byte(`{"access_token":"PRIVATE_ACCESS_FIXTURE","expires_at_ms":9999999999999}`)}, nil
}
func TestMiniQRDesktopDoesNotExposeSession(t *testing.T) {
	d := &miniQRDesktop{svc: miniQRDesktopFixture{}}
	h := d.middleware(http.NotFoundHandler())
	post := func(action, want string) {
		r := httptest.NewRequest("POST", "/migration/wechat/qr", strings.NewReader(`{"Action":"`+action+`"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		s := w.Body.String()
		if w.Code != 200 || !strings.Contains(s, `"state":"`+want+`"`) || strings.Contains(s, "PRIVATE_") {
			t.Fatalf("invalid %s reply", action)
		}
	}
	post("start", "pending")
	post("cancel", "idle")
	post("poll", "idle")
	post("start", "pending")
	post("poll", "confirmed")
	if !strings.Contains(string(d.session), "PRIVATE_ACCESS_FIXTURE") {
		t.Fatal("confirmed session was not kept in backend memory")
	}
}

func (miniQRDesktopFixture) listTasks(ctx context.Context, token string) (miniTaskList, error) {
	if token != "PRIVATE_ACCESS_FIXTURE" {
		panic("task list did not use server session")
	}
	return miniTaskList{Items: []miniTaskSummary{{ID: "task-1", Title: "Mobile fixture task", Status: "completed", Result: "Offline fixture result"}}}, nil
}
