package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func usageCall(t *testing.T, s *usageStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/usage", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestUsageRecordAndSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage-events.json")
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	s := &usageStore{path: path, now: func() time.Time { return now }}
	day := func(d, h int) int64 {
		return time.Date(2026, 12, d, h, 0, 0, 0, time.Local).UnixMilli()
	}
	records := []string{
		// 前天两条（不同模型/通道），昨天无数据（按天序列应补零），今天两条含一条失败
		`{"action":"record","at_ms":` + usageItoa(day(24, 9)) + `,"model":"model-a","channel":"chan-1","agent":"专家甲","input_tokens":100,"output_tokens":50,"duration_ms":1000,"success":true}`,
		`{"action":"record","at_ms":` + usageItoa(day(24, 10)) + `,"model":"model-b","channel":"chan-2","input_tokens":200,"output_tokens":100,"duration_ms":3000,"success":true}`,
		`{"action":"record","at_ms":` + usageItoa(day(26, 9)) + `,"model":"model-a","channel":"chan-1","agent":"专家甲","input_tokens":300,"output_tokens":150,"duration_ms":2000,"success":true}`,
		`{"action":"record","at_ms":` + usageItoa(day(26, 11)) + `,"model":"model-a","channel":"chan-1","input_tokens":10,"output_tokens":0,"duration_ms":500,"success":false,"error_kind":"timeout"}`,
	}
	for _, body := range records {
		if w := usageCall(t, s, body); w.Code != 200 {
			t.Fatalf("record: %d %s", w.Code, w.Body)
		}
	}
	// 重启（新 store 同路径）数据仍在，最近 3 天聚合
	s2 := &usageStore{path: path, now: s.now}
	w := usageCall(t, s2, `{"action":"summary","days":3}`)
	if w.Code != 200 {
		t.Fatalf("summary: %d %s", w.Code, w.Body)
	}
	var sum usageSummary
	if json.Unmarshal(w.Body.Bytes(), &sum) != nil {
		t.Fatalf("bad summary %s", w.Body)
	}
	if sum.Requests != 4 || sum.Success != 3 || sum.Failed != 1 ||
		sum.InputTokens != 610 || sum.OutputTokens != 300 || sum.TotalTokens != 910 ||
		sum.DurationMS != 6500 || sum.AvgDuration != 1625 {
		t.Fatalf("totals wrong: %+v", sum)
	}
	if len(sum.ByModel) != 2 || sum.ByModel[0].Name != "model-a" || sum.ByModel[0].Requests != 3 ||
		sum.ByModel[0].TotalTokens != 610 || sum.ByModel[0].Failed != 1 ||
		sum.ByModel[1].Name != "model-b" || sum.ByModel[1].TotalTokens != 300 {
		t.Fatalf("by_model wrong: %+v", sum.ByModel)
	}
	if len(sum.ByChannel) != 2 || sum.ByChannel[0].Name != "chan-1" || sum.ByChannel[0].Requests != 3 {
		t.Fatalf("by_channel wrong: %+v", sum.ByChannel)
	}
	// 智能体：专家甲 2 条，其余未标注 2 条
	if len(sum.ByAgent) != 2 {
		t.Fatalf("by_agent wrong: %+v", sum.ByAgent)
	}
	// 按天 3 天，中间一天补零；堆叠柱数据在 by_model 里
	if len(sum.ByDay) != 3 || sum.ByDay[0].Date != "2026-12-24" || sum.ByDay[0].Requests != 2 ||
		sum.ByDay[1].Date != "2026-12-25" || sum.ByDay[1].Requests != 0 || sum.ByDay[1].TotalTokens != 0 ||
		len(sum.ByDay[1].ByModel) != 0 ||
		sum.ByDay[2].Date != "2026-12-26" || sum.ByDay[2].Requests != 2 || sum.ByDay[2].Failed != 1 {
		t.Fatalf("by_day wrong: %+v", sum.ByDay)
	}
	if len(sum.ByDay[0].ByModel) != 2 {
		t.Fatalf("by_day stack wrong: %+v", sum.ByDay[0].ByModel)
	}
	// 显式时间范围：只含今天（from 含、to 不含）
	w = usageCall(t, s2, `{"action":"summary","from_ms":`+usageItoa(day(26, 0))+`,"to_ms":`+usageItoa(day(27, 0))+`}`)
	_ = json.Unmarshal(w.Body.Bytes(), &sum)
	if sum.Requests != 2 || len(sum.ByDay) != 1 || sum.ByDay[0].Date != "2026-12-26" {
		t.Fatalf("range summary wrong: %+v", sum)
	}
	// list 最近 2 条，新到旧
	w = usageCall(t, s2, `{"action":"list","limit":2}`)
	var list []usageEvent
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 2 ||
		list[0].At != day(26, 11) || list[0].Success || list[1].At != day(26, 9) {
		t.Fatalf("list wrong: %s", w.Body)
	}
}

func TestUsageEmptyAndValidation(t *testing.T) {
	s := &usageStore{path: filepath.Join(t.TempDir(), "usage-events.json")}
	w := usageCall(t, s, `{"action":"summary","days":7}`)
	var sum usageSummary
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sum) != nil {
		t.Fatalf("empty summary: %d %s", w.Code, w.Body)
	}
	if sum.Requests != 0 || sum.TotalTokens != 0 || len(sum.ByModel) != 0 ||
		len(sum.ByChannel) != 0 || len(sum.ByAgent) != 0 || len(sum.ByDay) != 7 {
		t.Fatalf("empty summary not zero-filled: %+v", sum)
	}
	for _, d := range sum.ByDay {
		if d.Requests != 0 || d.ByModel == nil {
			t.Fatalf("empty day wrong: %+v", d)
		}
	}
	if w = usageCall(t, s, `{"action":"list"}`); w.Body.String() != "[]\n" {
		t.Fatalf("empty list: %s", w.Body)
	}
	// 显式空范围（from==to）返回零值且无按天序列
	w = usageCall(t, s, `{"action":"summary","from_ms":1000,"to_ms":1000}`)
	_ = json.Unmarshal(w.Body.Bytes(), &sum)
	if sum.Requests != 0 || len(sum.ByDay) != 0 {
		t.Fatalf("empty range wrong: %+v", sum)
	}
	// 非法字段一律 400，不落盘
	for _, body := range []string{
		`{"action":"record","model":"","input_tokens":1}`,
		`{"action":"record","model":"m","input_tokens":-1}`,
		`{"action":"record","model":"m","duration_ms":-5}`,
		`{"action":"record","model":"m","unknown":1}`,
		`{"action":"summary","days":3,"from_ms":1}`,
		`{"action":"summary","from_ms":2000,"to_ms":1000}`,
		`{"action":"list","limit":-1}`,
		`{"action":"nope"}`,
	} {
		if w = usageCall(t, s, body); w.Code != 400 {
			t.Fatalf("invalid accepted %s: %d", body, w.Code)
		}
	}
	if w = usageCall(t, s, `{"action":"list"}`); w.Body.String() != "[]\n" {
		t.Fatalf("invalid records persisted: %s", w.Body)
	}
}

func TestUsageTrimOldest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage-events.json")
	base := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	s := &usageStore{path: path, now: func() time.Time { return base }, maxEvents: 5}
	for i := 0; i < 8; i++ {
		_, e := s.record(usageEvent{At: base.Add(time.Duration(i) * time.Minute).UnixMilli(),
			Model: "m", InputTokens: int64(i), Success: true})
		if e != nil {
			t.Fatalf("record %d: %v", i, e)
		}
	}
	list, e := s.list(100)
	if e != nil || len(list) != 5 {
		t.Fatalf("trimmed list len=%d err=%v", len(list), e)
	}
	// 最旧 3 条（input 0,1,2）被裁，剩下 3..7，新到旧
	if list[0].InputTokens != 7 || list[4].InputTokens != 3 {
		t.Fatalf("trim kept wrong events: %+v", list)
	}
	// 落盘后重读同样是 5 条
	s2 := &usageStore{path: path, now: s.now, maxEvents: 5}
	if list, _ = s2.list(100); len(list) != 5 {
		t.Fatalf("persisted len=%d", len(list))
	}
}

func usageItoa(v int64) string { return strconv.FormatInt(v, 10) }
