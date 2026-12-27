package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatch7ScheduleCronValidationAndNextRunCrossDayMonth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	loc := scheduleLocation()
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, loc) // 周六
	s := &scheduleStore{path: path, now: func() time.Time { return fixed }}

	// 非法 cron 表达式：人话报错 400，不落盘。
	for _, bad := range []string{"", "not a cron", "60 * * * *", "* 25 * * *", "*/0 * * * *", "* * * *", "1-0 * * * *"} {
		w := scheduleCall(t, s, mustJSONString(map[string]any{"action": "create", "name": "坏任务", "prompt": "x", "kind": "cron", "cron_expr": bad}))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "cron 表达式不合法") {
			t.Fatalf("invalid cron %q should be 400 with human error: %d %s", bad, w.Code, w.Body.String())
		}
	}

	// 合法 cron：每周一 09:00（Asia/Shanghai），跨周末到下周一。
	w := scheduleCall(t, s, `{"action":"create","name":"周报","prompt":"生成周报","kind":"cron","cron_expr":"0 9 * * 1"}`)
	if w.Code != 200 {
		t.Fatalf("create cron: %d %s", w.Code, w.Body)
	}
	var created struct {
		Task scheduledTask `json:"task"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &created); e != nil {
		t.Fatal(e)
	}
	want := time.Date(2026, 12, 28, 9, 0, 0, 0, loc)
	if created.Task.NextRun != want.UnixMilli() || created.Task.Timezone != "Asia/Shanghai" ||
		created.Task.NextRunISO != "2026-12-28T09:00:00+08:00" {
		t.Fatalf("cron next_run wrong: %+v want=%v", created.Task, want)
	}

	// 跨天/跨月 next_run 直接验证（输入用 UTC，仍按 Asia/Shanghai 计算）。
	afterUTC := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC) // 北京时间 10:00
	gotMonth := nextRunAfter(scheduledTask{Kind: "cron", CronExpr: "30 23 31 * *", Enabled: true}, afterUTC)
	wantMonth := time.Date(2026, 12, 31, 23, 30, 0, 0, loc)
	if !gotMonth.Equal(wantMonth) {
		t.Fatalf("cross-month cron next=%v want=%v", gotMonth, wantMonth)
	}
	gotNextMonth := nextRunAfter(scheduledTask{Kind: "cron", CronExpr: "0 0 1 * *", Enabled: true}, wantMonth)
	wantNextMonth := time.Date(2027, 1, 1, 0, 0, 0, 0, loc)
	if !gotNextMonth.Equal(wantNextMonth) {
		t.Fatalf("new-year cron next=%v want=%v", gotNextMonth, wantNextMonth)
	}
	// 周日 7 与 0 等价；每日 09:30 跨天。
	gotSun := nextRunAfter(scheduledTask{Kind: "cron", CronExpr: "0 9 * * 7", Enabled: true}, fixed)
	if !gotSun.Equal(time.Date(2026, 12, 27, 9, 0, 0, 0, loc)) {
		t.Fatalf("dow=7 Sunday mapping wrong: %v", gotSun)
	}
	gotDailyCron := nextRunAfter(scheduledTask{Kind: "cron", CronExpr: "30 9 * * *", Enabled: true}, fixed)
	if !gotDailyCron.Equal(time.Date(2026, 12, 27, 9, 30, 0, 0, loc)) {
		t.Fatalf("cross-day cron next wrong: %v", gotDailyCron)
	}
	// 跨月 daily/weekly 也按 Asia/Shanghai 计算：12/31 23:00 -> 1/1 09:00。
	gotDaily := nextRunAfter(scheduledTask{Kind: "daily", TimeOfDay: "09:00", Enabled: true}, time.Date(2026, 12, 31, 23, 0, 0, 0, loc))
	if !gotDaily.Equal(time.Date(2027, 1, 1, 9, 0, 0, 0, loc)) {
		t.Fatalf("daily cross-month wrong: %v", gotDaily)
	}
}

func TestBatch7ScheduleMissedCatchUpOnceAndOverlapSkip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	loc := scheduleLocation()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	s := &scheduleStore{path: path, now: func() time.Time { return now }}
	w := scheduleCall(t, s, `{"action":"create","name":"晨报","prompt":"昨日汇总","kind":"daily","time_of_day":"09:00"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var cr struct {
		Task scheduledTask `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cr)
	// 停机 3 天：12/29 10:00 恢复，只补跑一次并标注 missed。
	now = time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	w = scheduleCall(t, s, `{"action":"due"}`)
	var due []scheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &due); e != nil || len(due) != 1 {
		t.Fatalf("expected one catch-up due: %d %s %v", w.Code, w.Body, e)
	}
	if !due[0].Missed || !due[0].Running || due[0].LastScheduledFor != time.Date(2026, 12, 27, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("missed catch-up flags wrong: %+v", due[0])
	}
	// 同一时刻再次轮询：互斥不返回，并记录 skipped_overlap。
	w = scheduleCall(t, s, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("overlap should not return due task: %s", w.Body)
	}
	// list 检查 skipped_overlap 已落盘
	w = scheduleCall(t, s, `{"action":"list"}`)
	var list []scheduledTask
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || !list[0].SkippedOverlap || list[0].SkippedOverlapCount < 1 || list[0].LastRunStatus != "skipped_overlap" {
		t.Fatalf("skipped_overlap not persisted: %+v", list)
	}
	// mark-run 成功并写结果：状态/结果落盘，下一次从当前时间起算，不连环补跑。
	body := mustJSONString(map[string]any{"action": "mark-run", "id": cr.Task.ID, "status": "success", "result": "汇总完成 3 条"})
	w = scheduleCall(t, s, body)
	if w.Code != 200 {
		t.Fatalf("mark-run: %d %s", w.Code, w.Body)
	}
	w = scheduleCall(t, s, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("missed task chained catch-up: %s", w.Body)
	}
	w = scheduleCall(t, s, `{"action":"list"}`)
	list = nil
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Running || list[0].LastRunStatus != "success" || list[0].LastResult != "汇总完成 3 条" ||
		list[0].LastRun != now.UnixMilli() || list[0].NextRun != time.Date(2026, 12, 30, 9, 0, 0, 0, loc).UnixMilli() {
		t.Fatalf("post-run state wrong: %+v", list[0])
	}
	// 失败结果与失败原因可查：再推进到下一次到期，due 领取后 mark-run failed。
	now = time.Date(2026, 12, 30, 9, 1, 0, 0, loc)
	due = nil
	w = scheduleCall(t, s, `{"action":"due"}`)
	if e := json.Unmarshal(w.Body.Bytes(), &due); e != nil || len(due) != 1 || due[0].Missed {
		t.Fatalf("next due wrong: %s", w.Body)
	}
	w = scheduleCall(t, s, mustJSONString(map[string]any{"action": "mark-run", "id": cr.Task.ID, "status": "failed", "error": "模型不可用", "result": "partial"}))
	if w.Code != 200 {
		t.Fatalf("mark-run failed: %d %s", w.Code, w.Body)
	}
	list = nil
	w = scheduleCall(t, s, `{"action":"list"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if list[0].LastRunStatus != "failed" || list[0].LastError != "模型不可用" || list[0].LastResult != "partial" || list[0].LastFinishedAt == 0 {
		t.Fatalf("failed result not persisted: %+v", list[0])
	}
}

func TestBatch7ScheduleIntervalOverlapAndRestartRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduled-tasks.json")
	loc := scheduleLocation()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	s := &scheduleStore{path: path, now: func() time.Time { return now }}
	w := scheduleCall(t, s, `{"action":"create","name":"巡检","prompt":"查状态","kind":"interval","every_minutes":30}`)
	var cr struct {
		Task scheduledTask `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &cr)
	now = now.Add(31 * time.Minute) // 10:31，10:30 到期
	w = scheduleCall(t, s, `{"action":"due"}`)
	var due []scheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &due); e != nil || len(due) != 1 || due[0].Running != true {
		t.Fatalf("first due should claim running: %s", w.Body)
	}
	// 上一轮未完成，推进到下一个周期 11:02：不返回且记录 skipped_overlap。
	now = time.Date(2026, 12, 26, 11, 2, 0, 0, loc)
	w = scheduleCall(t, s, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("running task must be skipped: %s", w.Body)
	}
	// 模拟进程重启（同一文件新 store），同一时刻 11:02 不应重复触发 10:30 槽位。
	s2 := &scheduleStore{path: path, now: func() time.Time { return now }}
	w = scheduleCall(t, s2, `{"action":"list"}`)
	var list []scheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) != 1 {
		t.Fatalf("list after restart: %s", w.Body)
	}
	_ = list
	if list[0].Running || list[0].LastRunStatus != "interrupted" || list[0].LastError == "" {
		t.Fatalf("restart should recover interrupted running task: %+v", list[0])
	}
	if !list[0].SkippedOverlap || list[0].SkippedOverlapCount < 1 {
		t.Fatalf("skipped_overlap should survive restart: %+v", list[0])
	}
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("restart must not retrigger same slot: %s", w.Body)
	}
	// 下一周期 11:32 恢复触发，并 mark-run 成功。
	now = time.Date(2026, 12, 26, 11, 32, 0, 0, loc)
	w = scheduleCall(t, s2, `{"action":"due"}`)
	if e := json.Unmarshal(w.Body.Bytes(), &due); e != nil || len(due) != 1 {
		t.Fatalf("next slot after restart not due: %s", w.Body)
	}
	w = scheduleCall(t, s2, `{"action":"mark-run","id":"`+cr.Task.ID+`","status":"success","result":"ok"}`)
	if w.Code != 200 {
		t.Fatalf("mark-run after restart: %d %s", w.Code, w.Body)
	}
	// 新 store 重启后计划恢复、不重复触发同一时刻 11:32。
	s3 := &scheduleStore{path: path, now: func() time.Time { return now }}
	w = scheduleCall(t, s3, `{"action":"due"}`)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("completed slot retriggered after restart: %s", w.Body)
	}
	w = scheduleCall(t, s3, `{"action":"list"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	wantNext := time.Date(2026, 12, 26, 12, 2, 0, 0, loc).UnixMilli()
	if len(list) != 1 || list[0].NextRun != wantNext || list[0].LastRunStatus != "success" {
		t.Fatalf("plan not restored after restart: %+v wantNext=%d", list, wantNext)
	}
}

func TestBatch7ScheduleCorruptRecoveryAndOldFormatReadable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scheduled-tasks.json")
	loc := scheduleLocation()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, loc)
	if e := os.WriteFile(path, []byte(`[{"id":"broken`), 0600); e != nil {
		t.Fatal(e)
	}
	s := &scheduleStore{path: path, now: func() time.Time { return now }}
	w := scheduleCall(t, s, `{"action":"list"}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("corrupt schedule should recover empty state: %d %s", w.Code, w.Body)
	}
	w = scheduleCall(t, s, `{"action":"status"}`)
	var st struct {
		Recovered     bool   `json:"recovered"`
		RecoveredFile string `json:"recovered_file"`
		Timezone      string `json:"timezone"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &st); e != nil || !st.Recovered || st.RecoveredFile == "" || st.Timezone != "Asia/Shanghai" {
		t.Fatalf("recovered status marker missing: %s", w.Body)
	}
	if data, e := os.ReadFile(st.RecoveredFile); e != nil || string(data) != `[{"id":"broken` {
		t.Fatalf("corrupt backup content wrong: %q %v", data, e)
	}
	// 恢复后可以正常新建并持久化。
	w = scheduleCall(t, s, `{"action":"create","name":"恢复后任务","prompt":"ok","kind":"daily","time_of_day":"09:00"}`)
	if w.Code != 200 {
		t.Fatalf("create after recovery: %d %s", w.Code, w.Body)
	}
	// 旧格式可读：手写旧字段集合（无 BATCH7 新增字段）。
	oldPath := filepath.Join(dir, "old-schedule.json")
	old := `[{"id":"0123456789abcdef0123456789abcdef","name":"旧任务","prompt":"旧提示","kind":"daily","time_of_day":"08:00","enabled":true,"created_at_ms":1798240800000,"updated_at_ms":1798240800000}]`
	if e := os.WriteFile(oldPath, []byte(old), 0600); e != nil {
		t.Fatal(e)
	}
	sOld := &scheduleStore{path: oldPath, now: func() time.Time { return now }}
	w = scheduleCall(t, sOld, `{"action":"list"}`)
	var list []scheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) != 1 || list[0].Name != "旧任务" || list[0].NextRun == 0 {
		t.Fatalf("old format schedule unreadable: %s", w.Body)
	}
}
