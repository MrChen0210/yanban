package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBatch8UsageTruthfulAggregationTruncatedAndUnknown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage-events.json")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local)
	s := &usageStore{path: path, now: func() time.Time { return now }}
	base := time.Date(2026, 12, 27, 9, 0, 0, 0, time.Local).UnixMilli()
	records := []string{
		// 真实上游 usage（provider）
		`{"action":"record","at_ms":` + usageItoa(base) + `,"model":"m1","channel":"magpie","agent":"chat","task":"task-a","input_tokens":100,"output_tokens":50,"duration_ms":1000,"success":true,"usage_source":"provider"}`,
		// 上游无 usage → unknown，token 0
		`{"action":"record","at_ms":` + usageItoa(base+1000) + `,"model":"m1","channel":"magpie","agent":"chat","task":"task-a","input_tokens":0,"output_tokens":0,"duration_ms":500,"success":true}`,
		// 429 限流失败（unknown 0 token，success=false）
		`{"action":"record","at_ms":` + usageItoa(base+2000) + `,"model":"m2","channel":"preset","agent":"delegation:task-b","task":"task-b","input_tokens":0,"output_tokens":0,"duration_ms":800,"success":false,"error_kind":"rate_limited","usage_source":"unknown"}`,
		// 客户端取消/截断：即使传 success=true 或带数字也强制 success=false，truncated=true
		`{"action":"record","at_ms":` + usageItoa(base+3000) + `,"model":"m2","channel":"preset","agent":"chat","task":"task-b","input_tokens":0,"output_tokens":0,"duration_ms":300,"success":true,"truncated":true,"error_kind":"stream_truncated","usage_source":"unknown"}`,
		// 显式估算值：标 estimated，不冒充 provider 精确值
		`{"action":"record","at_ms":` + usageItoa(base+4000) + `,"model":"m1","channel":"magpie","agent":"chat","task":"task-c","input_tokens":30,"output_tokens":20,"duration_ms":400,"success":true,"usage_source":"estimated"}`,
	}
	for _, b := range records {
		if w := usageCall(t, s, b); w.Code != 200 {
			t.Fatalf("record failed: %d %s", w.Code, w.Body)
		}
	}
	w := usageCall(t, s, `{"action":"summary","days":1}`)
	if w.Code != 200 {
		t.Fatalf("summary: %d %s", w.Code, w.Body)
	}
	var sum usageSummary
	if e := json.Unmarshal(w.Body.Bytes(), &sum); e != nil {
		t.Fatal(e)
	}
	if sum.Requests != 5 || sum.Success != 3 || sum.Failed != 2 ||
		sum.ProviderRequests != 1 || sum.UnknownRequests != 3 || sum.EstimatedRequests != 1 ||
		sum.InputTokens != 130 || sum.OutputTokens != 70 || sum.TotalTokens != 200 {
		t.Fatalf("summary totals wrong: %+v", sum)
	}
	// 按模型/供应商/任务可聚合查询，且 bucket 带 unknown/estimated/provider 请求数
	if len(sum.ByModel) != 2 || len(sum.ByChannel) != 2 || len(sum.ByTask) != 3 || len(sum.ByAgent) != 2 {
		t.Fatalf("aggregation dims wrong: by_model=%+v by_channel=%+v by_task=%+v by_agent=%+v", sum.ByModel, sum.ByChannel, sum.ByTask, sum.ByAgent)
	}
	byTask := map[string]usageBucket{}
	for _, b := range sum.ByTask {
		byTask[b.Name] = b
	}
	if ta := byTask["task-a"]; ta.Requests != 2 || ta.ProviderRequests != 1 || ta.UnknownRequests != 1 || ta.TotalTokens != 150 || ta.Success != 2 {
		t.Fatalf("by_task task-a wrong: %+v", ta)
	}
	if tb := byTask["task-b"]; tb.Requests != 2 || tb.Failed != 2 || tb.UnknownRequests != 2 || tb.TotalTokens != 0 {
		t.Fatalf("by_task task-b wrong: %+v", tb)
	}
	// 精确过滤查询：按任务 task-b
	w = usageCall(t, s, `{"action":"summary","days":1,"task":"task-b"}`)
	var filtered usageSummary
	if json.Unmarshal(w.Body.Bytes(), &filtered) != nil || filtered.Requests != 2 || filtered.Filters.Task != "task-b" || filtered.TotalTokens != 0 {
		t.Fatalf("filtered summary wrong: %s", w.Body)
	}
	// 按模型过滤
	w = usageCall(t, s, `{"action":"summary","days":1,"model":"m1"}`)
	if json.Unmarshal(w.Body.Bytes(), &filtered) != nil || filtered.Requests != 3 || filtered.ProviderRequests != 1 || filtered.EstimatedRequests != 1 || filtered.UnknownRequests != 1 {
		t.Fatalf("model filtered summary wrong: %s", w.Body)
	}
	// list 字段包含 task/truncated/usage_source
	w = usageCall(t, s, `{"action":"list","limit":10}`)
	var list []usageEvent
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 5 {
		t.Fatalf("list wrong: %s", w.Body)
	}
	truncFound := false
	for _, ev := range list {
		if ev.Task == "task-b" && ev.Truncated {
			if ev.Success || ev.ErrorKind != "stream_truncated" || ev.UsageSource != "unknown" {
				t.Fatalf("truncated event recorded wrongly: %+v", ev)
			}
			truncFound = true
		}
	}
	if !truncFound {
		t.Fatalf("truncated event missing: %+v", list)
	}
	// 旧格式事件文件（无 task/truncated/usage_source）可读且不回归
	oldPath := filepath.Join(dir, "old-usage.json")
	oldRaw := `[{"at_ms":` + usageItoa(base) + `,"model":"old-model","input_tokens":10,"output_tokens":5,"duration_ms":100,"success":true}]`
	if e := os.WriteFile(oldPath, []byte(oldRaw), 0600); e != nil {
		t.Fatal(e)
	}
	oldStore := &usageStore{path: oldPath, now: func() time.Time { return now }}
	w = usageCall(t, oldStore, `{"action":"summary","days":1}`)
	if json.Unmarshal(w.Body.Bytes(), &filtered) != nil || filtered.Requests != 1 || filtered.TotalTokens != 15 {
		t.Fatalf("old usage format regression: %s", w.Body)
	}
}

func TestBatch8UsageCorruptFailClosedBackupAndRepair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage-events.json")
	corrupt := []byte(`[{"at_ms":1798320000000,"model":"ok"},{"at_ms":`)
	if e := os.WriteFile(path, corrupt, 0600); e != nil {
		t.Fatal(e)
	}
	before, _ := os.ReadFile(path)
	s := &usageStore{path: path, now: func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.Local) }}
	w := usageCall(t, s, `{"action":"summary","days":7}`)
	if w.Code != 500 {
		t.Fatalf("corrupt usage must fail closed 500, got %d %s", w.Code, w.Body)
	}
	var body map[string]any
	if json.Unmarshal(w.Body.Bytes(), &body) != nil || body["recovered_backup"] != true || body["recovered_file"] == nil {
		t.Fatalf("corrupt response missing backup marker: %s", w.Body)
	}
	backup := body["recovered_file"].(string)
	if !strings.Contains(filepath.Base(backup), ".corrupt-") {
		t.Fatalf("backup name not .corrupt-*: %s", backup)
	}
	// 原损坏文件字节不变、备份内容等于原字节、同内容重复读只生成一份备份
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatalf("corrupt file was modified/overwritten")
	}
	backupRaw, e := os.ReadFile(backup)
	if e != nil || string(backupRaw) != string(corrupt) {
		t.Fatalf("backup copy content mismatch: %v", e)
	}
	w = usageCall(t, s, `{"action":"list"}`)
	if w.Code != 500 {
		t.Fatalf("repeat corrupt read should still fail closed: %d", w.Code)
	}
	copies, _ := filepath.Glob(path + ".corrupt-*")
	if len(copies) != 1 {
		t.Fatalf("repeat read generated duplicate backups: %v", copies)
	}
	// 修复文件后可正常读，恢复标记清除
	if e := os.WriteFile(path, []byte(`[]`), 0600); e != nil {
		t.Fatal(e)
	}
	w = usageCall(t, s, `{"action":"summary","days":1}`)
	if w.Code != 200 {
		t.Fatalf("repaired usage unreadable: %d %s", w.Code, w.Body)
	}
	status := s.recoveryStatus()
	if status["recovered_backup"] != false {
		t.Fatalf("recovery marker not cleared after repair: %+v", status)
	}
	// 备份失败如实报错、不假成功（只读目录/不可写路径模拟：将 path 指向一个不存在且父级是文件的路径）
	badPath := filepath.Join(dir, "not-a-dir", "usage.json")
	blocker := filepath.Join(dir, "not-a-dir")
	_ = os.WriteFile(blocker, []byte("x"), 0600)
	bs := &usageStore{path: badPath}
	bs.recoveredBackup = true
	bs.markCorruptBackup()
	// 原文件本就不可读，但 backup 标记应为 false 且带错误（不假报已备份）
	if bs.recoveredBackup || bs.recoveredBackupErr == "" {
		t.Fatalf("backup failure must be truthful: %+v", bs.recoveryStatus())
	}
}
