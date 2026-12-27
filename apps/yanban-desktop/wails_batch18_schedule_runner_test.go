package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type batch18FakeModel struct {
	mu        sync.Mutex
	calls     int
	prompts   []string
	replyText string
	err       error
	block     bool
	blockCh   chan struct{}
	started   chan struct{}
	lastErr   error
	usageIn   int64
	usageOut  int64
}

func (m *batch18FakeModel) replyMsg(ctx context.Context, msgs []chatMessage) (string, error) {
	m.mu.Lock()
	m.calls++
	if len(msgs) > 0 {
		m.prompts = append(m.prompts, msgs[len(msgs)-1].Content)
	}
	started := m.started
	block := m.block
	blockCh := m.blockCh
	err := m.err
	text := m.replyText
	m.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.lastErr = ctx.Err()
			m.mu.Unlock()
			return "", ctx.Err()
		case <-blockCh:
		}
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		text = "定时任务真实回复"
	}
	return text, nil
}

func (m *batch18FakeModel) reply(ctx context.Context, msgs []chatMessage) (string, error) {
	return m.replyMsg(ctx, msgs)
}

func (m *batch18FakeModel) usageDetailed() (int64, int64, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.usageIn, m.usageOut, "provider"
}

func (m *batch18FakeModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *batch18FakeModel) contextErr() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastErr
}

type batch18Env struct {
	dir       string
	store     *scheduleStore
	chat      *chatStore
	prefs     *preferences
	approvals *miniApprovalStore
	runner    *scheduleRunner
	model     *batch18FakeModel
	now       time.Time
	nowMu     sync.Mutex
}

func (e *batch18Env) clock() time.Time {
	e.nowMu.Lock()
	defer e.nowMu.Unlock()
	return e.now
}

func (e *batch18Env) setNow(t time.Time) {
	e.nowMu.Lock()
	e.now = t
	e.nowMu.Unlock()
}

func newBatch18Env(t *testing.T, hasModel bool) *batch18Env {
	t.Helper()
	dir := t.TempDir()
	loc := scheduleLocation()
	e := &batch18Env{dir: dir, now: time.Date(2026, 12, 26, 10, 0, 0, 0, loc)}
	nowFn := func() time.Time { return e.clock() }
	e.store = &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json"), now: nowFn}
	e.chat = newChatStore(filepath.Join(dir, "conversations.json"))
	e.chat.usage = &usageStore{path: filepath.Join(dir, "usage-events.json")}
	if hasModel {
		e.model = &batch18FakeModel{replyText: "定时任务真实回复", usageIn: 5, usageOut: 7}
		e.chat.models["compatible"] = e.model
	}
	e.prefs = &preferences{path: filepath.Join(dir, "preferences.json")}
	e.approvals = newMiniApprovalStore(filepath.Join(dir, "mini-task-approvals.json"), nowFn)
	e.runner = newScheduleRunner(e.store, e.chat, e.prefs, e.approvals)
	e.store.runner = e.runner
	return e
}

func batch18CreateTask(t *testing.T, s *scheduleStore, body string) scheduledTask {
	t.Helper()
	w := scheduleCall(t, s, body)
	if w.Code != 200 {
		t.Fatalf("create schedule: %d %s", w.Code, w.Body)
	}
	var out struct {
		Task scheduledTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Task.ID == "" {
		t.Fatalf("bad create response: %s %v", w.Body, err)
	}
	return out.Task
}

func batch18Task(t *testing.T, s *scheduleStore, id string) scheduledTask {
	t.Helper()
	all, err := s.snapshot()
	if err != nil {
		t.Fatalf("snapshot schedule: %v", err)
	}
	for _, v := range all {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("schedule task %s not found", id)
	return scheduledTask{}
}

func batch18Wait(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(3 * time.Millisecond)
	}
	t.Fatalf("timeout waiting: %s", msg)
}

func batch18WaitCanceled(t *testing.T, ch <-chan struct{}, timeout time.Duration, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatalf("timeout waiting: %s", msg)
	}
}

func TestBatch18ScheduleRunnerAutoTriggersOnceAndPersistsResultUsage(t *testing.T) {
	e := newBatch18Env(t, true)
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"自动巡检","prompt":"请汇总当前状态","kind":"interval","every_minutes":1}`)

	// 未到期：不执行。
	e.runner.tick(context.Background())
	if e.model.callCount() != 0 {
		t.Fatalf("task fired before due: calls=%d", e.model.callCount())
	}
	if got := batch18Task(t, e.store, task.ID); got.Running || got.LastRunStatus != "" {
		t.Fatalf("task state changed before due: %+v", got)
	}

	// 到期：自动触发一次，真实走 chatStore.performSend 并回写落盘。
	e.setNow(base.Add(61 * time.Second))
	e.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		got := batch18Task(t, e.store, task.ID)
		return !got.Running && got.LastRunStatus == "success"
	}, "scheduled task success after due")
	if e.model.callCount() != 1 {
		t.Fatalf("expected exactly 1 model call, got %d", e.model.callCount())
	}
	got := batch18Task(t, e.store, task.ID)
	if got.LastRunStatus != "success" || got.LastError != "" || !strings.Contains(got.LastResult, "定时任务真实回复") {
		t.Fatalf("result not persisted: %+v", got)
	}
	if got.LastModel != "compatible" || got.ConversationID == "" || got.LastFinishedAt == 0 {
		t.Fatalf("execution metadata missing: %+v", got)
	}
	wantSlot := base.Add(time.Minute).UnixMilli()
	if got.LastScheduledFor != wantSlot || got.Missed {
		t.Fatalf("scheduled slot/missed wrong: %+v wantSlot=%d", got, wantSlot)
	}
	if got.LastRun != e.clock().UnixMilli() {
		t.Fatalf("run anchor wrong: %+v", got)
	}
	// list 视图的 next_run_at_ms 按新锚点重新计算且晚于 last_run_at_ms。
	wList := scheduleCall(t, e.store, `{"action":"list"}`)
	var listed []scheduledTask
	if err := json.Unmarshal(wList.Body.Bytes(), &listed); err != nil || len(listed) != 1 ||
		listed[0].NextRun <= listed[0].LastRun || listed[0].NextRunISO == "" || listed[0].Timezone != scheduleTimezoneName {
		t.Fatalf("decorated next_run wrong: %s err=%v", wList.Body, err)
	}

	// 会话真实落盘（复用聊天链路），且响应内容在会话里可查。
	convs, _, err := e.chat.snapshot()
	if err != nil || len(convs) != 1 || convs[0].ID != got.ConversationID || len(convs[0].Messages) != 2 {
		t.Fatalf("conversation not persisted correctly: %+v err=%v", convs, err)
	}
	if convs[0].Messages[0].Role != "user" || convs[0].Messages[1].Role != "assistant" ||
		!strings.Contains(convs[0].Messages[1].Content, "定时任务真实回复") {
		t.Fatalf("conversation messages wrong: %+v", convs[0].Messages)
	}

	// 用量与调用账本正常记账（真实 usage 5/7 provider，task 归属 schedule:<id>）。
	events, err := e.chat.usage.list(10)
	if err != nil || len(events) != 1 {
		t.Fatalf("usage events wrong: %+v err=%v", events, err)
	}
	if events[0].Task != "schedule:"+task.ID || !events[0].Success || events[0].InputTokens != 5 || events[0].OutputTokens != 7 ||
		events[0].UsageSource != "provider" || events[0].Channel != "compatible" {
		t.Fatalf("usage event mismatch: %+v", events[0])
	}
	ledgerRaw, err := os.ReadFile(filepath.Join(e.dir, "call-ledger.json"))
	if err != nil || !strings.Contains(string(ledgerRaw), `"task":"schedule:`+task.ID+`"`) ||
		!strings.Contains(string(ledgerRaw), `"success":true`) || !strings.Contains(string(ledgerRaw), `"attempts":1`) {
		t.Fatalf("call ledger missing/invalid: %s err=%v", ledgerRaw, err)
	}

	// 同一槽位重复 tick 不重复触发（失败即说明防重失效）。
	e.runner.tick(context.Background())
	time.Sleep(50 * time.Millisecond)
	if e.model.callCount() != 1 {
		t.Fatalf("same slot fired twice: calls=%d", e.model.callCount())
	}
	// status 契约：原有字段不变，新增 runner 真实状态（configured/running/interval_ms/timeout_ms/active_count）。
	wStatus := scheduleCall(t, e.store, `{"action":"status"}`)
	var stBody struct {
		Runner map[string]any  `json:"runner"`
		Tasks  []scheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(wStatus.Body.Bytes(), &stBody); err != nil || stBody.Runner == nil ||
		stBody.Runner["configured"] != true || stBody.Runner["running"] != false ||
		stBody.Runner["interval_ms"] != float64(scheduleRunnerDefaultInterval.Milliseconds()) ||
		stBody.Runner["timeout_ms"] != float64(scheduleRunnerDefaultTimeout.Milliseconds()) ||
		stBody.Runner["active_count"] != float64(0) {
		t.Fatalf("status runner view wrong: %s err=%v", wStatus.Body, err)
	}
	if len(stBody.Tasks) != 1 || stBody.Tasks[0].LastRunStatus != "success" || stBody.Tasks[0].LastModel != "compatible" {
		t.Fatalf("status tasks wrong: %s", wStatus.Body)
	}
}

func TestBatch18ScheduleRunnerConcurrentTicksNoDuplicateAndOverlapSkip(t *testing.T) {
	e := newBatch18Env(t, true)
	e.model.block = true
	e.model.blockCh = make(chan struct{})
	e.model.started = make(chan struct{}, 4)
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"慢任务","prompt":"慢一点","kind":"interval","every_minutes":1}`)
	e.setNow(base.Add(61 * time.Second))

	// 并发多次 tick：只能领取一次，模型只调用一次。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.runner.tick(context.Background())
		}()
	}
	wg.Wait()
	batch18WaitCanceled(t, e.model.started, 2*time.Second, "model start")
	if e.model.callCount() != 1 {
		t.Fatalf("concurrent ticks double-fired: calls=%d", e.model.callCount())
	}
	// 运行中再次轮询：不重复执行，且记录 skipped_overlap（既有状态机语义）。
	e.runner.tick(context.Background())
	if e.model.callCount() != 1 {
		t.Fatalf("overlap tick double-fired: calls=%d", e.model.callCount())
	}
	got := batch18Task(t, e.store, task.ID)
	if !got.Running {
		t.Fatalf("blocking task should still be running: %+v", got)
	}
	if !got.SkippedOverlap || got.SkippedOverlapCount < 1 {
		t.Fatalf("overlap not recorded: %+v", got)
	}
	close(e.model.blockCh)
	batch18Wait(t, 3*time.Second, func() bool {
		return batch18Task(t, e.store, task.ID).LastRunStatus == "success"
	}, "blocked task success after release")
	if e.model.callCount() != 1 {
		t.Fatalf("after release calls=%d", e.model.callCount())
	}
	got = batch18Task(t, e.store, task.ID)
	if got.Running || !got.SkippedOverlap || got.LastResult == "" {
		t.Fatalf("final overlap state wrong: %+v", got)
	}
}

func TestBatch18ScheduleRunnerCancelTrulyStopsAndStopCleansUp(t *testing.T) {
	// 1) 显式取消 active 运行：上游 ctx 真取消、状态 cancelled 落盘。
	e := newBatch18Env(t, true)
	e.model.block = true
	e.model.blockCh = make(chan struct{})
	e.model.started = make(chan struct{}, 1)
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"可取消任务","prompt":"等待被取消","kind":"interval","every_minutes":1}`)
	e.setNow(base.Add(61 * time.Second))
	e.runner.tick(context.Background())
	batch18WaitCanceled(t, e.model.started, 2*time.Second, "model start for cancel")
	if !e.runner.CancelTask(task.ID) {
		t.Fatal("CancelTask should hit active run")
	}
	batch18Wait(t, 3*time.Second, func() bool {
		got := batch18Task(t, e.store, task.ID)
		return !got.Running && got.LastRunStatus == "cancelled"
	}, "task cancelled state")
	if e.model.contextErr() != context.Canceled {
		t.Fatalf("model context not truly canceled: %v", e.model.contextErr())
	}
	got := batch18Task(t, e.store, task.ID)
	if got.LastResult != "" || !strings.Contains(got.LastError, "cancelled") {
		t.Fatalf("cancelled result wrong: %+v", got)
	}
	if st := e.runner.snapshotView(); st["active_count"] != 0 {
		t.Fatalf("active run leaked after cancel: %+v", st)
	}

	// 2) 停用运行中的任务：下一轮 tick 取消真实请求并回写 cancelled。
	e2 := newBatch18Env(t, true)
	e2.model.block = true
	e2.model.blockCh = make(chan struct{})
	e2.model.started = make(chan struct{}, 1)
	base2 := e2.clock()
	task2 := batch18CreateTask(t, e2.store, `{"action":"create","name":"停用取消","prompt":"运行中停用","kind":"interval","every_minutes":1}`)
	e2.setNow(base2.Add(61 * time.Second))
	e2.runner.tick(context.Background())
	batch18WaitCanceled(t, e2.model.started, 2*time.Second, "model start for disable")
	w := scheduleCall(t, e2.store, `{"action":"update","id":"`+task2.ID+`","name":"停用取消","prompt":"运行中停用","kind":"interval","every_minutes":1,"enabled":false}`)
	if w.Code != 200 {
		t.Fatalf("disable update: %d %s", w.Code, w.Body)
	}
	e2.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		return batch18Task(t, e2.store, task2.ID).LastRunStatus == "cancelled"
	}, "disabled task cancelled")
	if e2.model.contextErr() != context.Canceled {
		t.Fatalf("disabled task model not canceled: %v", e2.model.contextErr())
	}
	if got2 := batch18Task(t, e2.store, task2.ID); got2.Running || !strings.Contains(got2.LastError, "cancelled") {
		t.Fatalf("disabled task state wrong: %+v", got2)
	}

	// 3) 调度循环 start/stop 干净退出：start 后真实周期触发，stop 取消阻塞任务并等待 goroutine 退出。
	e3 := newBatch18Env(t, true)
	e3.model.block = true
	e3.model.blockCh = make(chan struct{})
	e3.model.started = make(chan struct{}, 1)
	e3.runner.interval = 5 * time.Millisecond
	base3 := e3.clock()
	task3 := batch18CreateTask(t, e3.store, `{"action":"create","name":"循环任务","prompt":"周期执行","kind":"interval","every_minutes":1}`)
	e3.runner.start(context.Background())
	defer e3.runner.stop()
	if st := e3.runner.snapshotView(); st["running"] != true || st["interval_ms"] != int64(5) {
		t.Fatalf("runner status wrong after start: %+v", st)
	}
	batch18Wait(t, 2*time.Second, func() bool {
		st := e3.runner.snapshotView()
		_, ok := st["last_tick_at_ms"]
		return ok
	}, "loop initial tick")
	e3.setNow(base3.Add(61 * time.Second))
	batch18WaitCanceled(t, e3.model.started, 3*time.Second, "loop auto trigger")
	stopped := make(chan struct{})
	go func() {
		e3.runner.stop()
		close(stopped)
	}()
	batch18WaitCanceled(t, stopped, 3*time.Second, "runner stop clean")
	if st := e3.runner.snapshotView(); st["running"] != false || st["active_count"] != 0 {
		t.Fatalf("runner not clean after stop: %+v", st)
	}
	got3 := batch18Task(t, e3.store, task3.ID)
	if got3.Running || got3.LastRunStatus != "cancelled" {
		t.Fatalf("task not cancelled on runner stop: %+v", got3)
	}
	if e3.model.contextErr() != context.Canceled {
		t.Fatalf("loop task model not canceled on stop: %v", e3.model.contextErr())
	}
}

func TestBatch18ScheduleRunnerFailurePersistsAndNoModelFailsHonestly(t *testing.T) {
	// 1) 模型失败：状态 failed + 原因落盘，用量/账本记录失败，不假成功。
	e := newBatch18Env(t, true)
	e.model.err = errors.New("upstream 502 bad gateway")
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"失败任务","prompt":"会失败","kind":"interval","every_minutes":1}`)
	e.setNow(base.Add(61 * time.Second))
	e.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		got := batch18Task(t, e.store, task.ID)
		return !got.Running && got.LastRunStatus == "failed"
	}, "failed task state")
	got := batch18Task(t, e.store, task.ID)
	if !strings.Contains(got.LastError, "model_failed") || got.LastResult != "" || got.LastFinishedAt == 0 || got.LastModel != "compatible" {
		t.Fatalf("failure state not persisted honestly: %+v", got)
	}
	if e.model.callCount() != 1 {
		t.Fatalf("failed task model calls=%d", e.model.callCount())
	}
	events, _ := e.chat.usage.list(10)
	if len(events) != 1 || events[0].Success || events[0].ErrorKind != "model_failed" {
		t.Fatalf("failed usage not recorded honestly: %+v", events)
	}

	// 2) 无可用模型：0 次模型调用，状态 failed 且原因为 model_not_configured，不创建假会话。
	noModel := newBatch18Env(t, false)
	base2 := noModel.clock()
	task2 := batch18CreateTask(t, noModel.store, `{"action":"create","name":"无模型","prompt":"不会执行","kind":"interval","every_minutes":1}`)
	noModel.setNow(base2.Add(61 * time.Second))
	noModel.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		got := batch18Task(t, noModel.store, task2.ID)
		return !got.Running && got.LastRunStatus == "failed"
	}, "no model failed")
	got2 := batch18Task(t, noModel.store, task2.ID)
	if !strings.Contains(got2.LastError, "model_not_configured") {
		t.Fatalf("no model error wrong: %+v", got2)
	}
	if convs, _, err := noModel.chat.snapshot(); err != nil || len(convs) != 0 {
		t.Fatalf("no model should not create conversation: %+v err=%v", convs, err)
	}
}

func TestBatch18ScheduleRunnerMissedCatchUpAndRestartRecovery(t *testing.T) {
	e := newBatch18Env(t, true)
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"补跑任务","prompt":"补跑一次","kind":"interval","every_minutes":30}`)
	// 停机错过 10:30 与 11:30（当前 12:00）：只补跑一次并标注 missed=true。
	e.setNow(base.Add(2 * time.Hour))
	e.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		return batch18Task(t, e.store, task.ID).LastRunStatus == "success"
	}, "missed catch-up success")
	got := batch18Task(t, e.store, task.ID)
	if e.model.callCount() != 1 || !got.Missed || got.LastScheduledFor != base.Add(30*time.Minute).UnixMilli() {
		t.Fatalf("missed catch-up wrong: %+v calls=%d", got, e.model.callCount())
	}
	// 同一时刻再次 tick 不连环补跑。
	e.runner.tick(context.Background())
	time.Sleep(50 * time.Millisecond)
	if e.model.callCount() != 1 {
		t.Fatalf("missed catch-up chained: calls=%d", e.model.callCount())
	}

	// 进程重启恢复：用新 store 模拟上次进程领取 Running 后崩溃（未 mark-run）；
	// 新 store 首次读取标 interrupted、推进锚点，不重复触发旧槽位。
	dir2 := t.TempDir()
	now2 := time.Date(2026, 12, 26, 13, 0, 0, 0, scheduleLocation())
	sOld := &scheduleStore{path: filepath.Join(dir2, "scheduled-tasks.json"), now: func() time.Time { return now2 }}
	oldTask := batch18CreateTask(t, sOld, `{"action":"create","name":"重启任务","prompt":"重启前中断","kind":"interval","every_minutes":30}`)
	now2 = time.Date(2026, 12, 26, 13, 31, 0, 0, scheduleLocation())
	w := scheduleCall(t, sOld, `{"action":"due"}`)
	var claimed []scheduledTask
	if json.Unmarshal(w.Body.Bytes(), &claimed) != nil || len(claimed) != 1 || !claimed[0].Running {
		t.Fatalf("simulate crash claim failed: %s", w.Body)
	}
	// 新进程时钟 13:31:30；新 store/runner 首次 tick 触发 restart recovery。
	now2 = time.Date(2026, 12, 26, 13, 31, 30, 0, scheduleLocation())
	sNew := &scheduleStore{path: filepath.Join(dir2, "scheduled-tasks.json"), now: func() time.Time { return now2 }}
	chatNew := newChatStore(filepath.Join(dir2, "conversations.json"))
	fakeNew := &batch18FakeModel{replyText: "不应被调用"}
	chatNew.models["compatible"] = fakeNew
	prefsNew := &preferences{path: filepath.Join(dir2, "preferences.json")}
	approvalsNew := newMiniApprovalStore(filepath.Join(dir2, "mini-task-approvals.json"), sNew.now)
	rNew := newScheduleRunner(sNew, chatNew, prefsNew, approvalsNew)
	sNew.runner = rNew
	rNew.tick(context.Background())
	rec := batch18Task(t, sNew, oldTask.ID)
	if rec.Running || rec.LastRunStatus != "interrupted" || rec.LastError == "" || rec.LastRun != now2.UnixMilli() {
		t.Fatalf("restart recovery state wrong: %+v", rec)
	}
	time.Sleep(50 * time.Millisecond)
	if fakeNew.callCount() != 0 {
		t.Fatalf("interrupted slot re-executed after restart: calls=%d", fakeNew.callCount())
	}
	// 再查状态：重启恢复标记在下次读取仍保持一次语义，不重复触发。
	rNew.tick(context.Background())
	if fakeNew.callCount() != 0 {
		t.Fatalf("restart recovery re-triggered: calls=%d", fakeNew.callCount())
	}
}

func TestBatch18ScheduleRunnerPermissionsReadonlyAskAllow(t *testing.T) {
	// 1) readonly：拒绝执行、0 模型调用、0 会话、状态 failed permission_readonly。
	e := newBatch18Env(t, true)
	if _, err := e.prefs.setPermission(permReadonly); err != nil {
		t.Fatal(err)
	}
	base := e.clock()
	task := batch18CreateTask(t, e.store, `{"action":"create","name":"只读任务","prompt":"被只读拒绝","kind":"interval","every_minutes":1}`)
	e.setNow(base.Add(61 * time.Second))
	e.runner.tick(context.Background())
	batch18Wait(t, 2*time.Second, func() bool {
		got := batch18Task(t, e.store, task.ID)
		return !got.Running && got.LastRunStatus == "failed"
	}, "readonly failed state")
	got := batch18Task(t, e.store, task.ID)
	if !strings.Contains(got.LastError, "permission_readonly") || e.model.callCount() != 0 {
		t.Fatalf("readonly not enforced: %+v calls=%d", got, e.model.callCount())
	}
	if convs, _, _ := e.chat.snapshot(); len(convs) != 0 {
		t.Fatalf("readonly created conversation: %+v", convs)
	}
	if events, _ := e.chat.usage.list(10); len(events) != 0 {
		t.Fatalf("readonly recorded usage: %+v", events)
	}
	// 权限切回 allow_all 后下一周期真实执行。
	if _, err := e.prefs.setPermission(permAllowAll); err != nil {
		t.Fatal(err)
	}
	e.setNow(e.clock().Add(61 * time.Second))
	e.runner.tick(context.Background())
	batch18Wait(t, 3*time.Second, func() bool {
		return batch18Task(t, e.store, task.ID).LastRunStatus == "success"
	}, "allow_all after readonly")
	if e.model.callCount() != 1 {
		t.Fatalf("allow_all call count=%d", e.model.callCount())
	}

	// 2) ask：到期挂起等待审批（不调用模型），批准后真实执行并回写 success；审批记录 executed。
	eAsk := newBatch18Env(t, true)
	if _, err := eAsk.prefs.setPermission(permAsk); err != nil {
		t.Fatal(err)
	}
	baseAsk := eAsk.clock()
	taskAsk := batch18CreateTask(t, eAsk.store, `{"action":"create","name":"审批任务","prompt":"审批后执行","kind":"interval","every_minutes":1}`)
	eAsk.setNow(baseAsk.Add(61 * time.Second))
	eAsk.runner.tick(context.Background())
	batch18Wait(t, 2*time.Second, func() bool {
		got := batch18Task(t, eAsk.store, taskAsk.ID)
		return got.PendingApprovalID != "" && got.LastRunStatus == "waiting_approval"
	}, "ask waiting approval")
	waiting := batch18Task(t, eAsk.store, taskAsk.ID)
	if !waiting.Running || eAsk.model.callCount() != 0 {
		t.Fatalf("ask should hold without executing: %+v calls=%d", waiting, eAsk.model.callCount())
	}
	rec, ok, err := eAsk.approvals.Get(waiting.PendingApprovalID)
	if err != nil || !ok || rec.Status != "pending" || rec.Kind != "scheduled_task" || rec.Tool != "schedule_run" || rec.TaskID != taskAsk.ID {
		t.Fatalf("approval record wrong: %+v ok=%v err=%v", rec, ok, err)
	}
	eco := &ecosystemService{approvals: eAsk.approvals, scheduleRunner: eAsk.runner}
	decided, err := eco.ApprovalDecide(context.Background(), waiting.PendingApprovalID, "approve")
	if err != nil {
		t.Fatalf("approval approve failed: %v", err)
	}
	if decided.Status != "executed" {
		t.Fatalf("approval status not executed: %+v", decided)
	}
	done := batch18Task(t, eAsk.store, taskAsk.ID)
	if done.Running || done.LastRunStatus != "success" || done.PendingApprovalID != "" || !strings.Contains(done.LastResult, "定时任务真实回复") {
		t.Fatalf("approved execution result wrong: %+v", done)
	}
	if eAsk.model.callCount() != 1 {
		t.Fatalf("approved model calls=%d", eAsk.model.callCount())
	}
	events, _ := eAsk.chat.usage.list(10)
	if len(events) != 1 || !events[0].Success || events[0].Task != "schedule:"+taskAsk.ID {
		t.Fatalf("approved usage missing: %+v", events)
	}

	// 3) ask 拒绝：不调用模型、状态 cancelled，不假成功。
	eDeny := newBatch18Env(t, true)
	if _, err := eDeny.prefs.setPermission(permAsk); err != nil {
		t.Fatal(err)
	}
	baseDeny := eDeny.clock()
	taskDeny := batch18CreateTask(t, eDeny.store, `{"action":"create","name":"拒绝任务","prompt":"不应执行","kind":"interval","every_minutes":1}`)
	eDeny.setNow(baseDeny.Add(61 * time.Second))
	eDeny.runner.tick(context.Background())
	batch18Wait(t, 2*time.Second, func() bool {
		return batch18Task(t, eDeny.store, taskDeny.ID).PendingApprovalID != ""
	}, "deny waiting approval")
	denyID := batch18Task(t, eDeny.store, taskDeny.ID).PendingApprovalID
	ecoDeny := &ecosystemService{approvals: eDeny.approvals, scheduleRunner: eDeny.runner}
	denied, err := ecoDeny.ApprovalDecide(context.Background(), denyID, "deny")
	if err != nil || denied.Status != "denied" {
		t.Fatalf("deny approval result wrong: %+v err=%v", denied, err)
	}
	denyTask := batch18Task(t, eDeny.store, taskDeny.ID)
	if denyTask.Running || denyTask.LastRunStatus != "cancelled" || denyTask.PendingApprovalID != "" ||
		!strings.Contains(denyTask.LastError, "approval_denied") || eDeny.model.callCount() != 0 {
		t.Fatalf("denied task state wrong: %+v calls=%d", denyTask, eDeny.model.callCount())
	}
	if convs, _, _ := eDeny.chat.snapshot(); len(convs) != 0 {
		t.Fatalf("denied task created conversation: %+v", convs)
	}

	// 4) ask 审批超时：不调用模型、状态 cancelled approval_timeout。
	eExp := newBatch18Env(t, true)
	if _, err := eExp.prefs.setPermission(permAsk); err != nil {
		t.Fatal(err)
	}
	baseExp := eExp.clock()
	taskExp := batch18CreateTask(t, eExp.store, `{"action":"create","name":"超时任务","prompt":"超时不执行","kind":"interval","every_minutes":1}`)
	eExp.setNow(baseExp.Add(61 * time.Second))
	eExp.runner.tick(context.Background())
	batch18Wait(t, 2*time.Second, func() bool {
		return batch18Task(t, eExp.store, taskExp.ID).PendingApprovalID != ""
	}, "expire waiting approval")
	// 推进到审批 10 分钟 TTL 之后，下一轮 tick 对账 expiry。
	eExp.setNow(eExp.clock().Add(11 * time.Minute))
	eExp.runner.tick(context.Background())
	expTask := batch18Task(t, eExp.store, taskExp.ID)
	if expTask.Running || expTask.LastRunStatus != "cancelled" || expTask.PendingApprovalID != "" ||
		!strings.Contains(expTask.LastError, "approval_timeout") || eExp.model.callCount() != 0 {
		t.Fatalf("expired approval task state wrong: %+v calls=%d", expTask, eExp.model.callCount())
	}
	if convs, _, _ := eExp.chat.snapshot(); len(convs) != 0 {
		t.Fatalf("expired task created conversation: %+v", convs)
	}

	// 5) 偏好文件损坏 fail-closed 只读：不调用模型，状态 failed permission_readonly。
	eCorrupt := newBatch18Env(t, true)
	if err := os.WriteFile(eCorrupt.prefs.path, []byte(`{"permission":`), 0600); err != nil {
		t.Fatal(err)
	}
	baseCorrupt := eCorrupt.clock()
	taskCorrupt := batch18CreateTask(t, eCorrupt.store, `{"action":"create","name":"损坏偏好","prompt":"不应执行","kind":"interval","every_minutes":1}`)
	eCorrupt.setNow(baseCorrupt.Add(61 * time.Second))
	eCorrupt.runner.tick(context.Background())
	batch18Wait(t, 2*time.Second, func() bool {
		got := batch18Task(t, eCorrupt.store, taskCorrupt.ID)
		return !got.Running && got.LastRunStatus == "failed"
	}, "corrupt prefs fail-closed")
	if got := batch18Task(t, eCorrupt.store, taskCorrupt.ID); !strings.Contains(got.LastError, "permission_readonly") || eCorrupt.model.callCount() != 0 {
		t.Fatalf("corrupt prefs not fail-closed: %+v calls=%d", got, eCorrupt.model.callCount())
	}
}

func TestBatch18ActionAliasesMetadataConsistent(t *testing.T) {
	eco := &ecosystemService{}
	seen := map[string]int{}
	for _, row := range eco.actions() {
		name, _ := row["name"].(string)
		seen[name]++
		if name == "run_expert_script" || name == "run_skill_script" || name == "cancel_sandbox_run" {
			if row["availability"] != "implemented" {
				t.Fatalf("alias %s not implemented: %+v", name, row)
			}
			note, _ := row["note"].(string)
			if !strings.Contains(note, "canonical") || !strings.Contains(note, "兼容别名") {
				t.Fatalf("alias %s note should declare canonical relationship: %+v", name, row)
			}
		}
	}
	for _, name := range []string{"run_sandbox_task", "cancel_sandbox_task", "run_expert_script", "run_skill_script", "cancel_sandbox_run"} {
		if seen[name] != 1 {
			t.Fatalf("action metadata %s count=%d (want 1)", name, seen[name])
		}
	}
	// 别名权限分类与 canonical 一致：取消类只读放行，执行类按写类受权限门约束。
	if permissionActionIsWrite("cancel_sandbox_run", json.RawMessage(`{"run_id":"x"}`)) {
		t.Fatal("cancel_sandbox_run should be read-only like cancel_sandbox_task")
	}
	if !permissionActionIsWrite("run_expert_script", json.RawMessage(`{}`)) || !permissionActionIsWrite("run_skill_script", json.RawMessage(`{}`)) {
		t.Fatal("run_* aliases must be write-class like run_sandbox_task")
	}
}

// TestBatch18RealScheduleAutoTrigger 仅在 YANBAN_REAL_E2E=1 时运行：
// 用真实 Magpie 网关模型 + 自动调度 runner 创建一条“每分钟”短周期真实任务，等待跨分钟自动触发并回写。
func TestBatch18RealScheduleAutoTrigger(t *testing.T) {
	if os.Getenv("YANBAN_REAL_E2E") != "1" {
		t.Skip("set YANBAN_REAL_E2E=1 to run real short-interval schedule auto-trigger")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	g := newMagpieGateway()
	st := g.probe(ctx)
	t.Logf("B18_SCHED_MAGPIE available=%v base=%s models=%d err=%s", st.Available, st.BaseURL, len(st.Models), st.Error)
	if !st.Available || len(st.Models) == 0 {
		t.Fatalf("magpie unavailable for real schedule test: %+v", st)
	}
	dir := e2eTempDir(t)
	hub := newModelHub(newProviderSettings(filepath.Join(dir, "none.dpapi")),
		newPresetStore(filepath.Join(dir, "p.dpapi")), g, nil)
	store := &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json")}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.hub = hub
	chat.usage = &usageStore{path: filepath.Join(dir, "usage-events.json")}
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	approvals := newMiniApprovalStore(filepath.Join(dir, "mini-task-approvals.json"), time.Now)
	runner := newScheduleRunner(store, chat, prefs, approvals)
	store.runner = runner

	createdAt := time.Now()
	w := scheduleCall(t, store, `{"action":"create","name":"真机短周期自动调度","prompt":"请只回复四个字：定时正常","kind":"cron","cron_expr":"* * * * *"}`)
	if w.Code != 200 {
		t.Fatalf("real schedule create: %d %s", w.Code, w.Body)
	}
	var cr struct {
		Task scheduledTask `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cr); err != nil || cr.Task.ID == "" {
		t.Fatalf("bad real schedule create: %s", w.Body)
	}
	t.Logf("B18_SCHED_CREATED id=%s at=%s next=%s", cr.Task.ID, createdAt.Format(time.RFC3339), cr.Task.NextRunISO)

	runner.start(ctx)
	defer runner.stop()
	deadline := time.Now().Add(150 * time.Second)
	var final scheduledTask
	for time.Now().Before(deadline) {
		cur := batch18Task(t, store, cr.Task.ID)
		if !cur.Running && cur.LastRunStatus != "" && cur.LastRunStatus != "running" && cur.LastRunStatus != "waiting_approval" {
			final = cur
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if final.ID == "" {
		cur := batch18Task(t, store, cr.Task.ID)
		t.Fatalf("real schedule not triggered within 150s: %+v runner=%+v", cur, runner.snapshotView())
	}
	t.Logf("B18_SCHED_DONE status=%s model=%s elapsed=%s conversation_id=%s result=%q error=%q",
		final.LastRunStatus, final.LastModel, time.Since(createdAt), final.ConversationID, final.LastResult, final.LastError)
	if final.LastRunStatus != "success" || final.LastResult == "" || final.LastError != "" || final.LastFinishedAt == 0 {
		t.Fatalf("real schedule auto trigger did not succeed: %+v runner=%+v", final, runner.snapshotView())
	}
	events, err := chat.usage.list(10)
	if err != nil || len(events) == 0 || !events[0].Success || events[0].Task != "schedule:"+cr.Task.ID {
		t.Fatalf("real schedule usage missing: %+v err=%v", events, err)
	}
	t.Logf("B18_SCHED_USAGE model=%s source=%s in=%d out=%d", events[0].Model, events[0].UsageSource, events[0].InputTokens, events[0].OutputTokens)
}
