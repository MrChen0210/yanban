package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func scheduleCall(t *testing.T, s *scheduleStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/scheduled-tasks", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestScheduleCRUDAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	s := &scheduleStore{path: path, now: func() time.Time { return fixed }}
	w := scheduleCall(t, s, `{"action":"create","name":"晨报","prompt":"汇总昨日","kind":"daily","time_of_day":"09:00"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		Task scheduledTask `json:"task"`
	}
	if json.Unmarshal(w.Body.Bytes(), &created) != nil || created.Task.ID == "" {
		t.Fatalf("bad create body %s", w.Body)
	}
	// 09:00 已过，下一次应是明天 09:00
	want := time.Date(2026, 12, 27, 9, 0, 0, 0, time.Local).UnixMilli()
	if created.Task.NextRun != want {
		t.Fatalf("next=%d want=%d", created.Task.NextRun, want)
	}
	// 重启（新 store 同路径）仍在
	s2 := &scheduleStore{path: path, now: s.now}
	w = scheduleCall(t, s2, `{"action":"list"}`)
	var list []scheduledTask
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatalf("list after restart: %s", w.Body)
	}
	// 非法时间拒绝
	if w = scheduleCall(t, s, `{"action":"create","name":"x","prompt":"y","kind":"daily","time_of_day":"25:99"}`); w.Code != 400 {
		t.Fatalf("invalid time accepted: %d", w.Code)
	}
	// 删除
	if w = scheduleCall(t, s, `{"action":"delete","id":"`+created.Task.ID+`"}`); w.Code != 200 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w = scheduleCall(t, s, `{"action":"list"}`); w.Body.String() != "[]\n" {
		t.Fatalf("not empty: %s", w.Body)
	}
}

func TestScheduleDueAndMarkRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	now := base
	s := &scheduleStore{path: path, now: func() time.Time { return now }}
	w := scheduleCall(t, s, `{"action":"create","name":"巡检","prompt":"查状态","kind":"interval","every_minutes":30}`)
	var created struct {
		Task scheduledTask `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	// 未到期
	w = scheduleCall(t, s, `{"action":"due"}`)
	if w.Body.String() != "[]\n" {
		t.Fatalf("due too early: %s", w.Body)
	}
	// 31 分钟后到期
	now = base.Add(31 * time.Minute)
	w = scheduleCall(t, s, `{"action":"due"}`)
	var due []scheduledTask
	if json.Unmarshal(w.Body.Bytes(), &due) != nil || len(due) != 1 {
		t.Fatalf("expected 1 due: %s", w.Body)
	}
	// mark-run 后不再到期
	if w = scheduleCall(t, s, `{"action":"mark-run","id":"`+created.Task.ID+`"}`); w.Code != 200 {
		t.Fatalf("mark-run: %d", w.Code)
	}
	if w = scheduleCall(t, s, `{"action":"due"}`); w.Body.String() != "[]\n" {
		t.Fatalf("still due after mark-run: %s", w.Body)
	}
	// 停用任务永不到期
	now = base.Add(2 * time.Hour)
	_ = scheduleCall(t, s, `{"action":"update","id":"`+created.Task.ID+`","name":"巡检","prompt":"查状态","kind":"interval","every_minutes":30,"enabled":false}`)
	if w = scheduleCall(t, s, `{"action":"due"}`); w.Body.String() != "[]\n" {
		t.Fatalf("disabled task due: %s", w.Body)
	}
}

func TestNextRunWeekly(t *testing.T) {
	// 2026-12-26 是周六；weekly 周一 08:30 → 2026-12-28
	after := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	got := nextRunAfter(scheduledTask{Kind: "weekly", Weekday: 1, TimeOfDay: "08:30", Enabled: true}, after)
	want := time.Date(2026, 12, 28, 8, 30, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Fatalf("weekly next=%v want=%v", got, want)
	}
	if n := nextRunAfter(scheduledTask{Kind: "daily", TimeOfDay: "09:00", Enabled: false}, after); !n.IsZero() {
		t.Fatalf("disabled should have no next: %v", n)
	}
}
