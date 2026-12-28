package main

// Rust→Go：usage_upload / wechat_sync / task21(+ipc) 回归测试，
// 场景对齐 Rust 各模块 #[cfg(test)] 与 task21_ipc 命令面。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---- usage_upload ----

func TestRustGoUsageUploadIncrementalAndOfflineQueue(t *testing.T) {
	dir := t.TempDir()
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	for i := 0; i < 2; i++ {
		if _, err := usage.record(usageEvent{Channel: "magpie:codearts", Model: "deepseek",
			Task: "1", InputTokens: 10, OutputTokens: 5, DurationMS: 100,
			Success: true, UsageSource: "provider"}); err != nil {
			t.Fatal(err)
		}
	}
	var gotAuth, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"accepted":2}`))
	}))
	defer server.Close()
	svc := &usageUploadService{dataDir: dir, usage: usage, clientLabel: "yanban-desktop-test",
		endpoint: func() string { return server.URL + "/yanbanAuth" },
		token:    func() string { return "test-token" }}
	report, err := svc.flush(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Accepted != 2 || report.PendingEvents != 0 || report.Status != "uploaded" {
		t.Fatalf("report=%+v", report)
	}
	if gotAuth != "Bearer test-token" || !strings.Contains(gotBody, `"action":"usage_upload"`) ||
		!strings.Contains(gotBody, `"access_token":"test-token"`) || !strings.Contains(gotBody, `"events"`) {
		t.Fatalf("auth=%q body=%s", gotAuth, gotBody)
	}
	// 无新事件不再发送，直接 idle。
	idle, err := svc.flush(context.Background())
	if err != nil || idle.Attempted != 0 || idle.Status != "idle" {
		t.Fatalf("idle=%+v err=%v", idle, err)
	}
	// 失败路径：保留本地队列并记录错误。
	if _, err := usage.record(usageEvent{Channel: "magpie", Model: "m",
		InputTokens: 1, OutputTokens: 1, DurationMS: 1, Success: true, UsageSource: "provider"}); err != nil {
		t.Fatal(err)
	}
	svc.endpoint = func() string { return "http://127.0.0.1:1/yanbanAuth" }
	if _, err := svc.flush(context.Background()); err == nil {
		t.Fatal("flush to dead endpoint should fail")
	}
	state := svc.state()
	if state.PendingEvents != 1 || state.LastError == "" || state.Cursor != 2 {
		t.Fatalf("state=%+v", state)
	}
	// 未登录/未配置如实报错不丢队列。
	svc.token = func() string { return "" }
	if _, err := svc.flush(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "未登录") {
		t.Fatalf("no-token err=%v", err)
	}
	svc.endpoint = func() string { return "" }
	svc.token = func() string { return "x" }
	if _, err := svc.flush(context.Background()); err == nil {
		t.Fatal("empty endpoint should fail")
	}
	if svc.state().PendingEvents != 1 {
		t.Fatal("pending must survive failures")
	}
}

// ---- wechat_sync ----

func TestRustGoWechatSyncEnvelopeIsolationAndMerge(t *testing.T) {
	alice, err := newWechatSyncAccount("openid-alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, _ := newWechatSyncAccount("openid-bob")
	if alice.hash() == bob.hash() || strings.Contains(alice.String(), "openid-alice") {
		t.Fatal("hash isolation / debug leak")
	}
	if _, err := newWechatSyncAccount("  "); err == nil {
		t.Fatal("empty account must fail")
	}
	env, err := wechatSyncSeal(alice, []byte("secret-data"))
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := env.open(alice); err != nil || string(pt) != "secret-data" {
		t.Fatalf("open=%q err=%v", pt, err)
	}
	if _, err := env.open(bob); err == nil {
		t.Fatal("cross-account open must fail")
	}
	tampered := env
	tampered.Ciphertext = "AAAA" + tampered.Ciphertext[4:]
	if _, err := tampered.open(alice); err == nil {
		t.Fatal("tampered envelope must fail")
	}

	dir := t.TempDir()
	store, err := openWechatSyncStore(dir, alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.put("profile", []byte("v1")); err != nil {
		t.Fatal(err)
	}
	if err := store.flush(); err != nil {
		t.Fatal(err)
	}
	// 落盘不含 openid 原文与明文。
	raw, err := os.ReadFile(filepath.Join(dir, alice.hash(), "sync.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "openid-alice") || strings.Contains(string(raw), "v1") {
		t.Fatalf("sync.json leaks: %s", raw)
	}
	reopened, err := openWechatSyncStore(dir, alice)
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := reopened.reveal("profile"); err != nil || string(pt) != "v1" {
		t.Fatalf("reveal=%q err=%v", pt, err)
	}
	// 跨账号合并整体拒绝。
	bobStore, _ := openWechatSyncStore(dir, bob)
	_, _ = bobStore.put("profile", []byte("bob"))
	if _, err := reopened.merge(bobStore.snapshot(), wechatSyncKeepNewer); err == nil {
		t.Fatal("cross-account merge must fail")
	}
	// 同 revision 冲突：KeepBoth 另存，KeepNewer 按 created_at。
	other, _ := openWechatSyncStore(t.TempDir(), alice)
	_, _ = other.put("profile", []byte("v1-other")) // revision 1，与 reopened 同 rev 不同内容
	outcome, err := reopened.merge(other.snapshot(), wechatSyncKeepBoth)
	if err != nil || len(outcome.Conflicts) != 1 || len(outcome.KeptBoth) != 1 {
		t.Fatalf("keep_both outcome=%+v err=%v", outcome, err)
	}
	// mock 云 push 重试 + sync_up/down。
	cloud := newWechatSyncMockCloud()
	cloud.setFailNext(2)
	if err := wechatSyncUp(context.Background(), reopened, cloud, 3); err != nil {
		t.Fatal(err)
	}
	if cloud.pushCount() != 3 || cloud.recordCount() == 0 {
		t.Fatalf("pushes=%d records=%d", cloud.pushCount(), cloud.recordCount())
	}
	fresh, _ := openWechatSyncStore(t.TempDir(), alice)
	down, err := wechatSyncDown(context.Background(), fresh, cloud, wechatSyncKeepNewer)
	if err != nil || down.Inserted == 0 {
		t.Fatalf("sync_down=%+v err=%v", down, err)
	}
	// 上限校验。
	small, err := openWechatSyncStoreLimits(t.TempDir(), alice, 1, wechatSyncMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = small.put("a", []byte("1"))
	if _, err := small.put("b", []byte("2")); err == nil {
		t.Fatal("record limit must fail")
	}
}

// ---- task21 ----

func openTestTask21(t *testing.T) (string, *task21Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := openTask21Store(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.close() })
	return dir, store
}

func TestRustGoTask21CheckpointResumeAfterRestart(t *testing.T) {
	dir, store := openTestTask21(t)
	if _, err := store.checkpointSave(task21Checkpoint{TaskKey: "t1", Title: "长任务",
		StepIndex: 3, StepName: "写文件", StateJSON: `{"done":[1,2,3]}`, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	_ = store.close()
	store2, err := openTask21Store(dir) // 模拟杀进程重开
	if err != nil {
		t.Fatal(err)
	}
	defer store2.close()
	interrupted, err := store2.checkpointsInterrupted()
	if err != nil || len(interrupted) != 1 || interrupted[0].StepIndex != 3 ||
		!strings.Contains(interrupted[0].StateJSON, `"done"`) {
		t.Fatalf("interrupted=%+v err=%v", interrupted, err)
	}
	if err := store2.checkpointDone("t1"); err != nil {
		t.Fatal(err)
	}
	if again, _ := store2.checkpointsInterrupted(); len(again) != 0 {
		t.Fatalf("done checkpoint still interrupted: %+v", again)
	}
}

func TestRustGoTask21FallbackAndSubtaskRetryOnlyFailed(t *testing.T) {
	cands := []task21ChannelCandidate{{ChannelID: "bad", Model: "m1"}, {ChannelID: "magpie:x", Model: "m2"}}
	v, outcome, err := task21RunWithFallback(cands, func(c task21ChannelCandidate) (string, error) {
		if c.ChannelID == "bad" {
			return "", errors.New("连接断开")
		}
		return "ok", nil
	})
	if err != nil || v != "ok" || !outcome.Switched || !strings.Contains(outcome.Notice, "自动切换") {
		t.Fatalf("v=%q outcome=%+v err=%v", v, outcome, err)
	}
	if _, _, err := task21RunWithFallback([]task21ChannelCandidate{}, func(c task21ChannelCandidate) (string, error) {
		return "", nil
	}); err == nil {
		t.Fatal("empty candidates must fail")
	}

	_, store := openTestTask21(t)
	for _, s := range []task21SubtaskState{
		{RunKey: "r1", SubtaskKey: "a", Status: "done", Attempts: 1, Result: "A结果"},
		{RunKey: "r1", SubtaskKey: "b", Status: "failed", Attempts: 1},
	} {
		if _, err := store.subtaskSet(s); err != nil {
			t.Fatal(err)
		}
	}
	retried, err := store.subtaskRetry("r1", "b", func(attempt uint64) (string, error) {
		return "B第2次成功", nil
	})
	if err != nil || retried.Status != "done" || retried.Attempts != 2 {
		t.Fatalf("retried=%+v err=%v", retried, err)
	}
	all, _ := store.subtasks("r1")
	if all[0].Result != "A结果" || all[0].Attempts != 1 {
		t.Fatalf("subtask a must not rerun: %+v", all[0])
	}
	if _, err := store.subtaskRetry("r1", "a", func(uint64) (string, error) { return "x", nil }); err == nil {
		t.Fatal("retrying done subtask must fail")
	}
}

func TestRustGoTask21SnapshotRollbackAndWatchdog(t *testing.T) {
	dir, store := openTestTask21(t)
	file := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(file, []byte("原始内容"), 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := store.snapshotFile(file, "改前快照")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(file, []byte("被改坏了"), 0600)
	if _, err := store.rollbackSnapshot(snap.ID); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != "原始内容" {
		t.Fatalf("rollback=%q", raw)
	}
	newFile := filepath.Join(dir, "new.txt")
	snap2, err := store.snapshotFile(newFile, "新建前")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(newFile, []byte("新建"), 0600)
	if _, err := store.rollbackSnapshot(snap2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(newFile); !os.IsNotExist(err) {
		t.Fatal("rollback of non-existed must delete created file")
	}
	if _, err := store.heartbeatBeat("job1", "长任务", 1000); err != nil {
		t.Fatal(err)
	}
	triggered, err := store.watchdogCheck(task21NowMS() + 5000)
	if err != nil || len(triggered) != 1 || triggered[0].Status != "stalled" ||
		triggered[0].RestartCount != 1 || !strings.Contains(triggered[0].Note, "卡死") {
		t.Fatalf("triggered=%+v err=%v", triggered, err)
	}
	if again, _ := store.watchdogCheck(task21NowMS() + 9000); len(again) != 0 {
		t.Fatal("watchdog must not retrigger")
	}
}

func TestRustGoTask21MemoryLayersConflictRecallDedupeUsageDetail(t *testing.T) {
	_, store := openTestTask21(t)
	if _, err := store.memoryAddLayered("用户研究地下水氟", "对话", task21LayerFact, "research", 0); err != nil {
		t.Fatal(err)
	}
	pref, err := store.memoryAddLayered("回复要简洁", "设置", task21LayerPreference, "style", 0)
	if err != nil || pref.LayerLabel != "偏好" {
		t.Fatalf("pref=%+v err=%v", pref, err)
	}
	if _, err := store.memoryAddLayered("用户研究土壤氮", "对话", task21LayerFact, "research", 0); err != nil {
		t.Fatal(err)
	}
	all, _ := store.memoriesLayered("")
	pending := 0
	var keepID int64
	for _, m := range all {
		if m.Pending {
			pending++
			if !strings.Contains(m.Content, "地下水氟") {
				t.Fatalf("pending=%+v", m)
			}
		}
		if strings.Contains(m.Content, "土壤氮") {
			keepID = m.ID
		}
	}
	if pending != 1 {
		t.Fatalf("pending=%d", pending)
	}
	hits, err := store.memoryRecall("conv1", "土壤氮研究", 5)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, h := range hits {
		if h.Memory.Pending {
			t.Fatal("recall must exclude pending")
		}
		if strings.Contains(h.Memory.Content, "土壤氮") {
			found = true
		}
	}
	if !found {
		t.Fatalf("hits=%+v", hits)
	}
	if log, _ := store.memoryRecallLog("conv1", 5); len(log) != 1 {
		t.Fatalf("recall log=%v", log)
	}
	if err := store.memoryResolveConflict(keepID); err != nil {
		t.Fatal(err)
	}
	all, _ = store.memoriesLayered("")
	for _, m := range all {
		if m.Pending {
			t.Fatal("conflict resolved but pending remains")
		}
	}
	// 临时层过期清理。
	if _, err := store.memoryAddLayered("临时上下文一条", "对话", task21LayerTemp, "", 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if purged, err := store.memoryPurgeExpired(); err != nil || purged != 1 {
		t.Fatalf("purged=%d err=%v", purged, err)
	}
	// 去重 + 删改立即生效。
	if _, err := store.memoryAddLayered("回复要简洁", "设置", task21LayerPreference, "style", 0); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.memoryDedupe(); err != nil || removed < 1 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	prefs, _ := store.memoriesLayered(task21LayerPreference)
	var prefNow *task21LayeredMemory
	for i := range prefs {
		if prefs[i].Content == "回复要简洁" {
			prefNow = &prefs[i]
		}
	}
	if prefNow == nil {
		t.Fatal("pref lost after dedupe")
	}
	updated, err := store.memoryUpdateLayered(prefNow.ID, "回复要详细", task21LayerPreference)
	if err != nil || updated.Content != "回复要详细" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	if err := store.memoryDeleteLayered(prefNow.ID); err != nil {
		t.Fatal(err)
	}
	// token 明细分别记账；cache 未报告为 nil。
	u64 := func(v uint64) *uint64 { return &v }
	for _, e := range []task21UsageDetailEvent{
		{ChannelID: "magpie:x", Model: "m-main", TaskKey: "task-1", AgentLabel: "子模型",
			InputTokens: u64(100), OutputTokens: u64(20), CacheReadTokens: u64(40),
			CacheWriteTokens: u64(0), ReasoningTokens: u64(10), FirstTokenMS: u64(300),
			DurationMS: 900, Success: true},
		{ChannelID: "magpie:x", Model: "m-sub", TaskKey: "task-1", SubtaskKey: "s1", AgentLabel: "子模型",
			InputTokens: u64(50), OutputTokens: u64(20), CacheReadTokens: u64(0),
			CacheWriteTokens: u64(0), ReasoningTokens: u64(5), FirstTokenMS: u64(300),
			DurationMS: 900, Success: true},
	} {
		if err := store.usageDetailRecord(e); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := store.usageDetail("all")
	if err != nil || len(detail.ByModel) != 2 || detail.ByTask[0].Requests != 2 ||
		len(detail.BySubtask) != 1 || detail.CacheReadTokens == nil || *detail.CacheReadTokens != 40 ||
		detail.ReasoningTokens != 15 || detail.ByModel[0].AvgFirstTokenMS == nil ||
		*detail.ByModel[0].AvgFirstTokenMS != 300 {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	// 列表缓存。
	meta, err := store.listCachePut("experts", `[{"id":"e1"},{"id":"e2"}]`)
	if err != nil || meta.Count != 2 {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}
	_, gotMeta, err := store.listCacheGet("experts")
	if err != nil || gotMeta == nil || gotMeta.Count != 2 || gotMeta.Stale {
		t.Fatalf("cache meta=%+v err=%v", gotMeta, err)
	}
	if _, _, err := store.listCacheGet("../escape"); err == nil {
		t.Fatal("cache name traversal must fail")
	}
}

func TestRustGoTask21EccGatesAndDailyMaintenance(t *testing.T) {
	if !task21EccShouldExtract("请记住：以后回复我都要先给结论，再展开细节。") {
		t.Fatal("preference signal must extract")
	}
	if task21EccShouldExtract("今天天气怎么样") || task21EccShouldExtract("你好呀") {
		t.Fatal("chat must not extract")
	}
	parsed := task21ParseEccItems("说明\n```json\n[{\"content\":\"用户偏好先给结论\",\"layer\":\"preference\",\"memory_key\":\"reply-style\"}]\n```")
	if len(parsed) != 1 || parsed[0].Layer != task21LayerPreference {
		t.Fatalf("parsed=%+v", parsed)
	}
	fallback := task21EccFallbackItems("记住：以后先给结论。别的没了。")
	found := false
	for _, item := range fallback {
		if strings.Contains(item.Content, "先给结论") {
			found = true
		}
	}
	if !found {
		t.Fatalf("fallback=%+v", fallback)
	}
	_, store := openTestTask21(t)
	if exists, _ := store.memoryContainsActiveContent(parsed[0].Content); exists {
		t.Fatal("content should not exist yet")
	}
	if _, err := store.memoryAddLayered(parsed[0].Content, "ECC/持续学习 · 会话 #1",
		parsed[0].Layer, parsed[0].MemoryKey, 0); err != nil {
		t.Fatal(err)
	}
	if exists, _ := store.memoryContainsActiveContent(parsed[0].Content); !exists {
		t.Fatal("content should exist")
	}
	_, store2 := openTestTask21(t)
	_, _ = store2.memoryAddLayered("重复记忆内容", "手动", task21LayerFact, "", 0)
	_, _ = store2.memoryAddLayered("重复记忆内容", "手动", task21LayerFact, "", 0)
	if !store2.memoryMaintenanceDue(1000) {
		t.Fatal("maintenance should be due")
	}
	report, err := store2.memoryMaintenanceRun(1000)
	if err != nil || report["removed"].(int) < 1 {
		t.Fatalf("report=%v err=%v", report, err)
	}
	if store2.memoryMaintenanceDue(2000) {
		t.Fatal("maintenance must not be due right after run")
	}
	if status := store2.memoryMaintenanceStatus(); status["last_run_ms"] != uint64(1000) {
		t.Fatalf("status=%v", status)
	}
}

// ---- IPC 接线 ----

func TestRustGoSyncHTTPWiring(t *testing.T) {
	dir := t.TempDir()
	store, err := openTask21Store(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	svc := &task21Service{store: store,
		complete: func(ctx context.Context, channelID, model, system, prompt string) (string, error) {
			if channelID == "bad" {
				return "", errors.New("连接断开")
			}
			return "备用回复", nil
		},
		listProviders: func() map[string]string {
			return map[string]string{"experts": `[{"id":"e1"}]`, "skills": `[]`, "connectors": `[]`}
		}}
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	upload := &usageUploadService{dataDir: dir, usage: usage,
		endpoint: func() string { return "" }, token: func() string { return "" }}
	wechat := &wechatSyncService{root: dir, accountRaw: func() (string, bool) { return "openid-http", true }}
	handler := upload.middleware(wechat.middleware(svc.middleware(http.NotFoundHandler())))

	post := func(path, body string) (int, map[string]any) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, out := post("/migration/task21", `{"action":"checkpoint_save","taskKey":"t9","title":"任务","stepIndex":1,"stepName":"s","stateJson":"{}"}`); code != 200 || out["task_key"] != "t9" {
		t.Fatalf("checkpoint_save code=%d out=%v", code, out)
	}
	if code, out := post("/migration/task21", `{"action":"reliability_status"}`); code != 200 || out["interrupted"] == nil {
		t.Fatalf("reliability code=%d out=%v", code, out)
	}
	if code, out := post("/migration/task21", `{"action":"model_call_with_fallback","candidates":[{"channel_id":"bad","model":"m1"},{"channel_id":"magpie","model":"m2"}],"system":"s","prompt":"p","task_key":"t9"}`); code != 200 || out["switched"] != true || out["text"] != "备用回复" {
		t.Fatalf("fallback code=%d out=%v", code, out)
	}
	if switches, _ := store.channelSwitches(5); len(switches) != 1 {
		t.Fatalf("channel switch not recorded: %v", switches)
	}
	if code, out := post("/migration/task21", `{"action":"list_cache_warm"}`); code != 200 || out["experts"] == nil {
		t.Fatalf("warm code=%d out=%v", code, out)
	}
	if code, out := post("/migration/task21", `{"action":"list_cache_get","name":"experts"}`); code != 200 || out["hit"] != true {
		t.Fatalf("cache get code=%d out=%v", code, out)
	}
	if code, out := post("/migration/task21", `{"action":"usage_detail","range":"all"}`); code != 200 || out["requests"] != float64(1) {
		t.Fatalf("usage_detail code=%d out=%v", code, out)
	}
	if code, out := post("/migration/wechat-sync", `{"action":"put","key":"k1","value":"v1"}`); code != 200 || out["ok"] != true {
		t.Fatalf("wechat put code=%d out=%v", code, out)
	}
	if code, out := post("/migration/wechat-sync", `{"action":"get","key":"k1"}`); code != 200 || out["value"] != "v1" {
		t.Fatalf("wechat get code=%d out=%v", code, out)
	}
	// 云端未注入如实报错，不冒充成功。
	if code, out := post("/migration/wechat-sync", `{"action":"sync_up"}`); code != 400 || out["ok"] != false {
		t.Fatalf("sync_up code=%d out=%v", code, out)
	}
	if code, out := post("/migration/usage-upload", `{"action":"state"}`); code != 200 || out["ok"] != true {
		t.Fatalf("upload state code=%d out=%v", code, out)
	}
	if code, _ := post("/migration/usage-upload", `{"action":"flush"}`); code != 502 {
		t.Fatalf("upload flush unconfigured code=%d", code)
	}
}
