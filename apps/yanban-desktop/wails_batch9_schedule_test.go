package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batch9ScheduleCall(t *testing.T, s *scheduleStore, body string) *httptestResp {
	t.Helper()
	w := scheduleCall(t, s, body)
	return &httptestResp{Code: w.Code, Body: w.Body.Bytes()}
}

type httptestResp struct {
	Code int
	Body []byte
}

func TestBatch9ScheduleRestartMissedIdempotentAndClockJumps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	loc := scheduleLocation()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	s := &scheduleStore{path: path, now: func() time.Time { return now }}

	// 1) 创建 + 重启恢复任务表与 next_run。
	w := scheduleCall(t, s, `{"action":"create","name":"晨报","prompt":"汇总","kind":"daily","time_of_day":"09:00"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		Task scheduledTask `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id := created.Task.ID
	s2 := &scheduleStore{path: path, now: func() time.Time { return now }}
	w = scheduleCall(t, s2, `{"action":"list"}`)
	var list []scheduledTask
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ID != id || list[0].NextRun != time.Date(2026, 12, 27, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("restart restore task/next_run wrong: %s", w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"status"}`)
	if !strings.Contains(w.Body.String(), `"missed_policy":"catch_up_once"`) || !strings.Contains(w.Body.String(), `"timezone":"Asia/Shanghai"`) {
		t.Fatalf("status missed policy contract missing: %s", w.Body)
	}

	// 2) 时钟前跳 3 天（停机错过）：只补跑一次并标 missed=true；重复 due 幂等不重复返回；mark-run 后不连环补跑。
	now = time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	w = scheduleCall(t, s2, `{"action":"due"}`)
	var due []scheduledTask
	if json.Unmarshal(w.Body.Bytes(), &due) != nil || len(due) != 1 || !due[0].Missed || !due[0].Running || due[0].LastScheduledFor != time.Date(2026, 12, 27, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("forward-jump missed catch-up wrong: %s", w.Body)
	}
	// 同触发点第二次轮询：不再次返回任务（只执行一次），记录 skipped_overlap。
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("same trigger point returned twice: %s", w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"mark-run","id":"`+id+`","status":"success","result":"ok-1"}`)
	if w.Code != 200 {
		t.Fatalf("mark-run: %d %s", w.Code, w.Body)
	}
	// mark-run 后同一时刻再 due：不连环补跑。
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("chained catch-up after mark-run: %s", w.Body)
	}
	// 重复 mark-run（幂等完成上报）：不改变已记录槽位与下次计划。
	w = scheduleCall(t, s2, `{"action":"mark-run","id":"`+id+`","status":"success","result":"ok-1"}`)
	if w.Code != 200 {
		t.Fatalf("idempotent mark-run: %d %s", w.Code, w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Running || list[0].LastRunStatus != "success" || list[0].NextRun != time.Date(2026, 12, 30, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("post mark-run schedule wrong: %s", w.Body)
	}

	// 3) 时钟前跳跨天：只补一次 12/30 09:00；mark-run 后下一次正确跨月/跨年。
	now = time.Date(2026, 12, 31, 10, 0, 0, 0, loc)
	w = scheduleCall(t, s2, `{"action":"due"}`)
	due = nil
	if json.Unmarshal(w.Body.Bytes(), &due) != nil || len(due) != 1 || !due[0].Missed || due[0].LastScheduledFor != time.Date(2026, 12, 30, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("second forward jump missed slot wrong: %s", w.Body)
	}
	_ = scheduleCall(t, s2, `{"action":"mark-run","id":"`+id+`","status":"success","result":"ok-2"}`)
	w = scheduleCall(t, s2, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].NextRun != time.Date(2027, 1, 1, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("cross-month next_run after forward jump wrong: %s", w.Body)
	}

	// 4) 时钟回拨到 LastRun 之前：不重复触发，next_run 也不回退到已执行槽位。
	now = time.Date(2026, 12, 30, 8, 0, 0, 0, loc)
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("clock backward retriggered already executed slot: %s", w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].NextRun != time.Date(2027, 1, 1, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("clock backward next_run regressed: %s", w.Body)
	}
	// 时钟回到 2027-01-01 09:05：该槽位仅触发一次。
	now = time.Date(2027, 1, 1, 9, 5, 0, 0, loc)
	w = scheduleCall(t, s2, `{"action":"due"}`)
	due = nil
	if json.Unmarshal(w.Body.Bytes(), &due) != nil || len(due) != 1 || due[0].LastScheduledFor != time.Date(2027, 1, 1, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("clock recovery due wrong: %s", w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("due repeated after clock recovery: %s", w.Body)
	}

	// 5) 进程重启时 Running=true：标 interrupted 并推进锚点，不重跑同一触发点。
	now = time.Date(2027, 1, 1, 9, 6, 0, 0, loc)
	s3 := &scheduleStore{path: path, now: func() time.Time { return now }}
	w = scheduleCall(t, s3, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Running || list[0].LastRunStatus != "interrupted" || list[0].LastRun != now.UnixMilli() {
		t.Fatalf("restart interrupted recovery wrong: %s", w.Body)
	}
	w = scheduleCall(t, s3, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("restart retriggered interrupted slot: %s", w.Body)
	}

	// 6) 时钟回拨到任务创建之前：不触发未创建槽位，next_run 仍从 Created 之后起算。
	path2 := filepath.Join(t.TempDir(), "scheduled-tasks2.json")
	now = time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	sc := &scheduleStore{path: path2, now: func() time.Time { return now }}
	w = scheduleCall(t, sc, `{"action":"create","name":"新任务","prompt":"x","kind":"cron","cron_expr":"30 9 * * *"}`)
	if w.Code != 200 {
		t.Fatalf("create cron: %d %s", w.Code, w.Body)
	}
	now = time.Date(2026, 12, 25, 8, 0, 0, 0, loc) // 早于创建时间
	w = scheduleCall(t, sc, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("clock before creation triggered task: %s", w.Body)
	}
	w = scheduleCall(t, sc, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].NextRun != time.Date(2026, 12, 27, 9, 30, 0, 0, loc).UnixMilli() {
		t.Fatalf("clock before creation next_run wrong: %s", w.Body)
	}
	// 跨午夜 cron 在 12/31 23:30 与 1/1 00:00 跨月正确。
	gotMonth := nextRunAfter(scheduledTask{Kind: "cron", CronExpr: "30 23 31 * *", Enabled: true}, time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC))
	if !gotMonth.Equal(time.Date(2026, 12, 31, 23, 30, 0, 0, loc)) {
		t.Fatalf("cron cross-day/cross-month next wrong: %v", gotMonth)
	}
	now = time.Date(2026, 12, 27, 9, 31, 0, 0, loc)
	w = scheduleCall(t, sc, `{"action":"due"}`)
	due = nil
	if json.Unmarshal(w.Body.Bytes(), &due) != nil || len(due) != 1 || due[0].LastScheduledFor != time.Date(2026, 12, 27, 9, 30, 0, 0, loc).UnixMilli() {
		t.Fatalf("created task next due wrong after clock restore: %s", w.Body)
	}
}
