package main

// BATCH18: 定时任务自动调度 runner（补 BATCH17 审计 D5）。
//   - 主进程启动一个受应用 ctx 控制的调度循环（默认 1s 轮询），随退出 cancel 并等待
//     所有执行 goroutine 结束，不遗留 goroutine / 上游请求；
//   - 到期领取复用 scheduleClaimDue（与 HTTP due 完全同一原子语义：持久化 Running/
//     LastScheduledFor、overlap skip、missed catch-up、重启 interrupted 均由既有状态机完成）；
//   - 真实执行路径：复用 chatStore.performSend（与桌面聊天同一发送链路：强制脱敏、
//     会话落盘、busy 互斥、用量事件 + 调用账本），模型选择复用 assistantWindows.pickModel
//     （compatible 优先，否则已接通模型目录第一个；没有可用模型如实失败）；
//   - 权限三档同样生效：readonly 拒绝且不调用模型；ask 用既有 DPAPI 审批存储挂起等待
//     主人批准（批准后同步真实执行并回写；拒绝/超时记 cancelled）；allow_all 直接执行；
//   - 执行结果/失败原因/最近模型/复用会话/挂起审批 ID 全部经 scheduleStore.finishRun
//     原子落盘；同一任务由 Running + 进程内 active 表双重防重；
//   - 停用/删除正在运行的任务：下一轮 tick 取消其 context，上游请求随 ctx 取消，状态记 cancelled。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	scheduleRunnerDefaultInterval = time.Second
	scheduleRunnerDefaultTimeout  = 10 * time.Minute
	scheduleRunnerMaxPromptRunes  = 16384
)

type scheduleActiveRun struct {
	cancel  context.CancelFunc
	started time.Time
}

type scheduleRunner struct {
	store     *scheduleStore
	chat      *chatStore
	prefs     *preferences
	approvals *miniApprovalStore

	interval    time.Duration
	taskTimeout time.Duration
	now         func() time.Time

	tickMu sync.Mutex

	lifeMu   sync.Mutex
	started  bool
	baseCtx  context.Context
	cancel   context.CancelFunc
	loopDone chan struct{}

	activeMu sync.Mutex
	active   map[string]*scheduleActiveRun
	execWG   sync.WaitGroup

	statusMu      sync.Mutex
	lastTickAtMS  int64
	lastTickError string
}

func newScheduleRunner(store *scheduleStore, chat *chatStore, prefs *preferences, approvals *miniApprovalStore) *scheduleRunner {
	return &scheduleRunner{
		store:       store,
		chat:        chat,
		prefs:       prefs,
		approvals:   approvals,
		interval:    scheduleRunnerDefaultInterval,
		taskTimeout: scheduleRunnerDefaultTimeout,
		active:      map[string]*scheduleActiveRun{},
	}
}

func (r *scheduleRunner) tickInterval() time.Duration {
	if r != nil && r.interval > 0 {
		return r.interval
	}
	return scheduleRunnerDefaultInterval
}

func (r *scheduleRunner) timeoutDuration() time.Duration {
	if r != nil && r.taskTimeout > 0 {
		return r.taskTimeout
	}
	return scheduleRunnerDefaultTimeout
}

func (r *scheduleRunner) clock() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	if r != nil && r.store != nil {
		return r.store.clock()
	}
	return time.Now()
}

func (r *scheduleRunner) parentContext() context.Context {
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	if r.baseCtx != nil {
		return r.baseCtx
	}
	return context.Background()
}

func (r *scheduleRunner) start(parent context.Context) {
	if r == nil || r.store == nil {
		return
	}
	r.lifeMu.Lock()
	if r.started {
		r.lifeMu.Unlock()
		return
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	r.baseCtx = ctx
	r.cancel = cancel
	r.loopDone = done
	r.started = true
	r.lifeMu.Unlock()

	go func() {
		defer close(done)
		r.loop(ctx)
	}()
}

func (r *scheduleRunner) loop(ctx context.Context) {
	// 启动立即检查一次，覆盖停机期间错过的槽位（missed catch-up 由既有状态机处理）。
	r.tick(ctx)
	ticker := time.NewTicker(r.tickInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick(ctx)
		}
	}
}

// stop 安全停止调度循环并取消所有在跑任务：取消根 ctx → 等循环退出 → 取消 active → 等执行 goroutine 返回。
func (r *scheduleRunner) stop() {
	if r == nil {
		return
	}
	r.lifeMu.Lock()
	started := r.started
	cancel := r.cancel
	done := r.loopDone
	r.started = false
	r.cancel = nil
	r.loopDone = nil
	r.lifeMu.Unlock()
	if started && cancel != nil {
		cancel()
	}
	if started && done != nil {
		<-done
	}
	r.cancelAllActive()
	r.execWG.Wait()
}

func (r *scheduleRunner) snapshotView() map[string]any {
	out := map[string]any{
		"configured": r != nil, "running": false, "interval_ms": int64(0),
		"timeout_ms": int64(0), "active_count": 0,
	}
	if r == nil {
		return out
	}
	r.lifeMu.Lock()
	out["running"] = r.started
	r.lifeMu.Unlock()
	out["interval_ms"] = r.tickInterval().Milliseconds()
	out["timeout_ms"] = r.timeoutDuration().Milliseconds()
	r.activeMu.Lock()
	out["active_count"] = len(r.active)
	r.activeMu.Unlock()
	r.statusMu.Lock()
	if r.lastTickAtMS > 0 {
		out["last_tick_at_ms"] = r.lastTickAtMS
	}
	if r.lastTickError != "" {
		out["last_tick_error"] = r.lastTickError
	}
	r.statusMu.Unlock()
	return out
}

func (r *scheduleRunner) markTick(now time.Time, err error) {
	r.statusMu.Lock()
	r.lastTickAtMS = now.UnixMilli()
	if err != nil {
		r.lastTickError = scheduleSafeErrorText(err, 300)
	} else {
		r.lastTickError = ""
	}
	r.statusMu.Unlock()
}

func (r *scheduleRunner) registerActive(id string, cancel context.CancelFunc) *scheduleActiveRun {
	run := &scheduleActiveRun{cancel: cancel, started: r.clock()}
	r.activeMu.Lock()
	if r.active == nil {
		r.active = map[string]*scheduleActiveRun{}
	}
	r.active[id] = run
	r.activeMu.Unlock()
	return run
}

func (r *scheduleRunner) unregisterActive(id string, run *scheduleActiveRun) {
	r.activeMu.Lock()
	if cur, ok := r.active[id]; ok && cur == run {
		delete(r.active, id)
	}
	r.activeMu.Unlock()
}

// CancelTask 真实取消一个正在执行的定时任务（测试/未来显式取消入口）；返回是否命中 active 运行。
func (r *scheduleRunner) CancelTask(id string) bool {
	if r == nil {
		return false
	}
	r.activeMu.Lock()
	run := r.active[id]
	r.activeMu.Unlock()
	if run == nil || run.cancel == nil {
		return false
	}
	run.cancel()
	return true
}

func (r *scheduleRunner) cancelAllActive() {
	r.activeMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(r.active))
	for _, run := range r.active {
		if run != nil && run.cancel != nil {
			cancels = append(cancels, run.cancel)
		}
	}
	r.activeMu.Unlock()
	for _, c := range cancels {
		c()
	}
}

// cancelInactiveActive 对已停用/已删除任务取消其正在执行的请求（停用/删除 UI 动作的真实停止路径）。
func (r *scheduleRunner) cancelInactiveActive(enabled map[string]bool) {
	r.activeMu.Lock()
	cancels := make([]context.CancelFunc, 0)
	for id, run := range r.active {
		if enabled[id] || run == nil || run.cancel == nil {
			continue
		}
		cancels = append(cancels, run.cancel)
	}
	r.activeMu.Unlock()
	for _, c := range cancels {
		c()
	}
}

func (r *scheduleRunner) permission() (mode, source string, err error) {
	if r == nil || r.prefs == nil {
		return permAllowAll, "default", nil
	}
	m, err := r.prefs.permissionMode()
	if err != nil {
		return permReadonly, "global_fail_closed", err
	}
	if m != permAllowAll && m != permAsk && m != permReadonly {
		return permReadonly, "global_fail_closed", errors.New("invalid permission")
	}
	return m, "global", nil
}

// tick 是一次完整调度轮：对账等待审批 → 取消已停用/删除的 active → 原子领取到期 → 按权限执行/挂起。
func (r *scheduleRunner) tick(ctx context.Context) {
	if r == nil || r.store == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	r.tickMu.Lock()
	defer r.tickMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	now := r.clock()

	all, err := r.store.snapshot()
	if err != nil {
		r.markTick(now, err)
		return
	}
	enabled := make(map[string]bool, len(all))
	for _, t := range all {
		enabled[t.ID] = t.Enabled
	}
	// 1) 停用/删除的任务：取消真实在跑请求（状态由执行 goroutine 落盘 cancelled；删除任务不存在则跳过落盘）。
	r.cancelInactiveActive(enabled)

	// 2) 等待审批的任务：核对审批记录状态，拒绝/超时/失败及时回写，不卡死 Running，也不重复触发。
	for _, t := range all {
		if !t.Running || strings.TrimSpace(t.PendingApprovalID) == "" {
			continue
		}
		if !t.Enabled {
			_ = r.store.finishRun(t.ID, "cancelled", "任务已停用，取消等待审批（未调用模型）", "", "")
			continue
		}
		r.reconcilePendingApproval(t)
	}

	// 3) 原子领取到期任务（与 HTTP due 同一逻辑/同一锁内落盘，防并发重复触发）。
	due, err := r.store.claimDue(now)
	if err != nil {
		r.markTick(now, err)
		return
	}
	for _, t := range due {
		if ctx.Err() != nil {
			_ = r.store.finishRun(t.ID, "cancelled", "调度器已停止，本次领取已取消（未调用模型）", "", "")
			continue
		}
		r.prepareAndStart(ctx, t)
	}
	r.markTick(now, nil)
}

func (r *scheduleRunner) reconcilePendingApproval(t scheduledTask) {
	if r.approvals == nil {
		_ = r.store.finishRun(t.ID, "failed", "approval_store_unavailable：审批存储不可用，定时任务未执行", "", "")
		return
	}
	rec, ok, err := r.approvals.Get(t.PendingApprovalID)
	if err != nil {
		// 审批存储暂不可读：保持挂起状态等待后续轮询，不假装成功也不丢状态。
		return
	}
	if !ok {
		_ = r.store.finishRun(t.ID, "failed", "approval_record_missing：审批记录不存在，定时任务未执行（未调用模型）", "", "")
		return
	}
	switch rec.Status {
	case "pending", "approved":
		// pending 等待主人处理；approved 表示 ApprovalDecide 正在同步执行（回写由执行回调完成）。
		return
	case "denied":
		_ = r.store.finishRun(t.ID, "cancelled", "approval_denied：主人拒绝定时任务执行，未调用模型", "", "")
	case "expired":
		_ = r.store.finishRun(t.ID, "cancelled", "approval_timeout：等待主人确认超时（10 分钟），未调用模型", "", "")
	case "failed":
		msg := strings.TrimSpace(rec.ErrorMessage)
		if msg == "" {
			msg = "审批执行失败"
		}
		_ = r.store.finishRun(t.ID, "failed", "approval_failed："+msg, "", "")
	case "executed":
		// 审批记录已 executed 但 schedule 仍 Running：可能是结果回写前进程中断；为避免重复触发不重跑。
		_ = r.store.finishRun(t.ID, "failed", "approval_state_inconsistent：审批记录已 executed 但调度状态仍为运行态；为避免重复执行未重跑，请核对审批结果后重新触发", "", "")
	default:
		_ = r.store.finishRun(t.ID, "failed", "approval_state_unknown："+rec.Status+"，定时任务未执行", "", "")
	}
}

func (r *scheduleRunner) prepareAndStart(ctx context.Context, t scheduledTask) {
	mode, _, perr := r.permission()
	if perr != nil {
		mode = permReadonly
	}
	switch mode {
	case permReadonly:
		msg := "permission_readonly：当前权限档为只读，定时任务已拒绝执行（未调用模型、未产生副作用）"
		if perr != nil {
			msg += "；权限配置读取失败已按 fail-closed 只读处理"
		}
		msg += "。请切换为「全部允许」或「操作前确认」后等待下一次触发"
		_ = r.store.finishRun(t.ID, "failed", msg, "", "")
	case permAsk:
		r.startApprovalWait(t)
	default:
		r.spawnExecution(ctx, t)
	}
}

func (r *scheduleRunner) startApprovalWait(t scheduledTask) {
	if r.approvals == nil {
		_ = r.store.finishRun(t.ID, "failed", "approval_store_unavailable：审批存储不可用，定时任务未执行（未调用模型）", "", "")
		return
	}
	args, _ := json.Marshal(map[string]any{
		"schedule_id":      t.ID,
		"schedule_name":    limitRunes(t.Name, 80),
		"scheduled_for_ms": t.LastScheduledFor,
	})
	rec, err := r.approvals.CreateForWithSource("scheduled", "scheduled_task", "scheduler", t.ID, "", "schedule_run", args, permAsk)
	if err != nil {
		_ = r.store.finishRun(t.ID, "failed", "approval_create_failed：审批挂起失败，定时任务未执行（未调用模型）："+scheduleSafeErrorText(err, 200), "", "")
		return
	}
	msg := "权限为操作前确认：已挂起等待主人批准（approval_id=" + rec.ID + "，10 分钟内有效；批准后立即真实执行，拒绝/超时则不执行）"
	if err := r.store.setPendingApproval(t.ID, rec.ID, msg); err != nil {
		if errors.Is(err, errScheduleApprovalStale) {
			// 创建审批期间任务被停用/删除：不保持 Running 挂起，审批记录留待超时且批准时 stale 拒绝。
			_ = r.store.finishRun(t.ID, "cancelled", "任务已停用或删除，取消等待审批（未调用模型）", "", "")
			return
		}
		_ = r.store.finishRun(t.ID, "failed", "schedule_state_persist_failed：审批已挂起但调度状态落盘失败："+scheduleSafeErrorText(err, 200), "", "")
	}
}

func (r *scheduleRunner) spawnExecution(ctx context.Context, t scheduledTask) {
	if r.chat == nil {
		_ = r.store.finishRun(t.ID, "failed", "model_not_configured：聊天存储未装配，定时任务未执行", "", "")
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, r.timeoutDuration())
	run := r.registerActive(t.ID, cancel)
	r.execWG.Add(1)
	go func() {
		defer r.execWG.Done()
		defer cancel()
		defer r.unregisterActive(t.ID, run)
		_, _ = r.executeAndFinish(runCtx, t)
	}()
}

// runApprovedSchedule 是 permission=ask 审批通过后的同步真实执行入口（由 ApprovalDecide 调用）。
func (r *scheduleRunner) runApprovedSchedule(callCtx context.Context, scheduleID, approvalID string) (map[string]any, error) {
	if r == nil || r.store == nil || r.chat == nil {
		return nil, errors.New("schedule_runner_unavailable：定时任务调度器未装配")
	}
	task, err := r.store.taskSnapshot(scheduleID)
	if err != nil {
		return nil, errors.New("schedule storage unavailable")
	}
	if task == nil {
		return nil, errors.New("schedule_approval_stale：定时任务不存在")
	}
	if !task.Enabled || !task.Running || task.PendingApprovalID != approvalID {
		return nil, errors.New("schedule_approval_stale：定时任务已不再等待此审批（可能已停用/删除/完成）")
	}
	mode, _, perr := r.permission()
	if mode == permReadonly || perr != nil {
		msg := "permission_readonly：审批通过时权限档为只读（或配置损坏 fail-closed），定时任务未执行"
		_ = r.store.finishRun(scheduleID, "failed", msg, "", "")
		return nil, errors.New(msg)
	}
	_ = r.store.setRunStatus(scheduleID, "running", "")
	base := r.parentContext()
	if base == nil {
		base = context.Background()
	}
	runCtx, cancel := context.WithTimeout(base, r.timeoutDuration())
	if callCtx != nil {
		// 审批 HTTP 请求断开不应中断已批准的后台执行；但调度器停止会通过 base ctx 取消。
		_ = callCtx
	}
	run := r.registerActive(task.ID, cancel)
	defer cancel()
	defer r.unregisterActive(task.ID, run)
	return r.executeAndFinish(runCtx, *task)
}

func (r *scheduleRunner) handleApprovalClosed(approvalID, status, msg string) {
	if r == nil || r.store == nil || strings.TrimSpace(approvalID) == "" {
		return
	}
	_ = r.store.finishRunByApproval(approvalID, status, msg)
}

func (r *scheduleRunner) pickModel(ctx context.Context) (string, error) {
	if r.chat == nil {
		return "", errors.New("model_not_configured：聊天存储未装配")
	}
	// 复用助理窗口的模型解析规则：compatible 优先，否则已接通模型目录的第一个。
	id, err := (&assistantWindows{chat: r.chat}).pickModel(windowArgs{})
	if err != nil {
		return "", errors.New("model_not_configured：当前没有可用模型（请先配置模型/Magpie 或完成 CLI 登录）")
	}
	if r.chat.selectModel(ctx, id) == nil {
		return "", errors.New("model_not_configured：模型通道不可用（" + id + "）")
	}
	return id, nil
}

func (r *scheduleRunner) conversationUsable(id string) bool {
	if r.chat == nil || strings.TrimSpace(id) == "" {
		return false
	}
	all, _, err := r.chat.snapshot()
	if err != nil {
		return false
	}
	for _, c := range all {
		if c.ID == id {
			// chatStore.performSendWithModel 拒绝 len(c.Messages) >= 80；合法会话消息数为偶数且 ≤80。
			return len(c.Messages) < 80
		}
	}
	return false
}

func (r *scheduleRunner) ensureConversation(task scheduledTask) (string, error) {
	if r.conversationUsable(task.ConversationID) {
		return task.ConversationID, nil
	}
	c, err := r.chat.createConversation()
	if err != nil {
		return "", errors.New("conversation_unavailable：无法创建调度会话（" + scheduleSafeErrorText(err, 120) + "）")
	}
	if err := r.store.setConversationID(task.ID, c.ID); err != nil {
		return "", errors.New("schedule_state_persist_failed：会话已创建但调度状态落盘失败（" + scheduleSafeErrorText(err, 120) + "）")
	}
	return c.ID, nil
}

func lastAssistantReply(c conversation) string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == "assistant" {
			return c.Messages[i].Content
		}
	}
	return ""
}

// executeAndFinish 执行并在落盘结果后按「定时任务产物通知」开关发
// 系统通知（成功/失败都发，开关关或通知服务未装配时不发）。
func (r *scheduleRunner) executeAndFinish(ctx context.Context, task scheduledTask) (map[string]any, error) {
	result, err := r.executeAndFinishInner(ctx, task)
	if err == nil {
		notifyScheduleFinished(r.prefs, task.Name, true, "产物已生成，可在定时任务运行记录中查看")
	} else {
		notifyScheduleFinished(r.prefs, task.Name, false, scheduleSafeErrorText(err, 120))
	}
	return result, err
}

func (r *scheduleRunner) executeAndFinishInner(ctx context.Context, task scheduledTask) (map[string]any, error) {
	if r == nil || r.store == nil || r.chat == nil {
		return nil, errors.New("schedule_runner_unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		status, msg := "cancelled", "cancelled：调度器已停止，本次执行未开始（未调用模型）"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status, msg = "failed", "timeout：执行超时，本次执行未开始（未调用模型）"
		}
		_ = r.store.finishRun(task.ID, status, msg, "", "")
		return nil, errors.New(msg)
	}
	modelID, err := r.pickModel(ctx)
	if err != nil {
		msg := scheduleSafeErrorText(err, 500)
		_ = r.store.finishRun(task.ID, "failed", msg, "", "")
		return nil, err
	}
	if len([]rune(task.Prompt)) == 0 || len([]rune(task.Prompt)) > scheduleRunnerMaxPromptRunes {
		err := fmt.Errorf("model_input_invalid：定时任务提示词超过单次 %d 字符上限或为空", scheduleRunnerMaxPromptRunes)
		msg := scheduleSafeErrorText(err, 500)
		_ = r.store.finishRun(task.ID, "failed", msg, "", modelID)
		return nil, err
	}
	convID, err := r.ensureConversation(task)
	if err != nil {
		_ = r.store.finishRun(task.ID, "failed", scheduleSafeErrorText(err, 500), "", modelID)
		return nil, err
	}
	q := chatRequest{
		Action: "send", ID: convID, Model: modelID, Text: task.Prompt,
		Task: "schedule:" + task.ID,
	}
	conv, sendErr := r.chat.performSend(ctx, q)
	if sendErr != nil && (errors.Is(sendErr, errChatMissing) || errors.Is(sendErr, errChatBusy)) && ctx.Err() == nil {
		// 会话被用户删除或已满：换新会话重试一次（仍走同一真实发送路径）。
		if nc, cerr := r.chat.createConversation(); cerr == nil {
			_ = r.store.setConversationID(task.ID, nc.ID)
			q.ID = nc.ID
			conv, sendErr = r.chat.performSend(ctx, q)
		}
	}
	if sendErr != nil {
		if ctx.Err() == context.DeadlineExceeded || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			msg := fmt.Sprintf("timeout：执行超过 %s 未完成，已取消上游请求", r.timeoutDuration())
			_ = r.store.finishRun(task.ID, "failed", msg, "", modelID)
			return nil, errors.New(msg)
		}
		if ctx.Err() == context.Canceled || errors.Is(ctx.Err(), context.Canceled) {
			msg := "cancelled：调度任务已取消，已终止上游请求（未写成功结果）"
			_ = r.store.finishRun(task.ID, "cancelled", msg, "", modelID)
			return nil, errors.New(msg)
		}
		code := "model_failed"
		detail := scheduleSafeErrorText(sendErr, 500)
		switch {
		case errors.Is(sendErr, errChatRedact):
			code = "redact_failed"
			detail = "消息脱敏失败，未外发、未产生副作用"
		case errors.Is(sendErr, errChatInvalid):
			code = "model_input_invalid"
			detail = "提示词为空/超过 16384 字符或模型参数无效"
		case errors.Is(sendErr, errChatEffort):
			code = "invalid_effort"
			detail = "思考等级参数无效"
		case errors.Is(sendErr, errChatModel):
			code = "model_failed"
			detail = "模型调用失败、被中断或返回为空/超长（上游错误不落原文，详见用量/账本失败记录）"
		}
		msg := code + "：" + detail
		_ = r.store.finishRun(task.ID, "failed", msg, "", modelID)
		return nil, errors.New(msg)
	}
	reply := lastAssistantReply(conv)
	if strings.TrimSpace(reply) == "" {
		msg := "model_failed：模型返回空回复，未写成功结果"
		_ = r.store.finishRun(task.ID, "failed", msg, "", modelID)
		return nil, errors.New(msg)
	}
	if err := r.store.finishRun(task.ID, "success", "", reply, modelID); err != nil {
		return map[string]any{"ok": false, "error_code": "schedule_state_persist_failed", "message": "模型已返回但调度结果落盘失败：" + scheduleSafeErrorText(err, 160)}, errors.New("schedule_state_persist_failed")
	}
	return map[string]any{
		"ok": true, "status": "success", "executed": true, "schedule_id": task.ID,
		"conversation_id": conv.ID, "model": modelID, "result_preview": limitRunes(reply, 200),
	}, nil
}

// scheduleSafeErrorText 对错误文本做强制脱敏、限长；脱敏失败时返回固定占位文本（绝不透传原错误）。
func scheduleSafeErrorText(err error, max int) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if masked, _, e := chatRedact(text); e == nil {
		text = masked
	} else {
		text = "错误信息脱敏失败，原文已隐藏"
	}
	return scheduleTruncateText(strings.TrimSpace(text), max)
}

// ---------------- scheduleStore 的调度器状态读写（统一加锁 + durable 原子写） ----------------

var errScheduleApprovalStale = errors.New("schedule approval stale")

func (s *scheduleStore) runnerView() map[string]any {
	if s == nil || s.runner == nil {
		return map[string]any{"configured": false, "running": false, "interval_ms": int64(0), "timeout_ms": int64(0), "active_count": 0}
	}
	return s.runner.snapshotView()
}

func (s *scheduleStore) snapshot() ([]scheduledTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	out := make([]scheduledTask, len(all))
	copy(out, all)
	return out, nil
}

func (s *scheduleStore) taskSnapshot(id string) (*scheduledTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == id {
			cp := all[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *scheduleStore) claimDue(now time.Time) ([]scheduledTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	due, changed := scheduleClaimDue(all, now)
	if changed {
		if err := s.write(all); err != nil {
			return nil, err
		}
	}
	if due == nil {
		due = []scheduledTask{}
	}
	return due, nil
}

func (s *scheduleStore) setConversationID(id, convID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID != id {
			continue
		}
		if all[i].ConversationID == convID {
			return nil
		}
		all[i].ConversationID = convID
		all[i].Updated = s.clock().UnixMilli()
		return s.write(all)
	}
	return nil
}

func (s *scheduleStore) setPendingApproval(id, approvalID, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID != id {
			continue
		}
		if !all[i].Running || !all[i].Enabled {
			return errScheduleApprovalStale
		}
		all[i].PendingApprovalID = approvalID
		all[i].LastRunStatus = "waiting_approval"
		all[i].LastError = scheduleTruncateText(msg, 8192)
		all[i].Updated = s.clock().UnixMilli()
		return s.write(all)
	}
	return errScheduleApprovalStale
}

func (s *scheduleStore) setRunStatus(id, status, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID != id {
			continue
		}
		all[i].LastRunStatus = status
		all[i].LastError = scheduleTruncateText(msg, 8192)
		all[i].Updated = s.clock().UnixMilli()
		return s.write(all)
	}
	return nil
}

// finishRun 原子回写一次真实执行结果：LastRun/Updated/Finished/Running/状态/错误/结果/模型。
// 任务执行期间被删除则无任务可写，返回 nil（不复活已删除任务）。
func (s *scheduleStore) finishRun(id, status, errorText, resultText, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].ID != id {
			continue
		}
		now := s.clock().UnixMilli()
		t := &all[i]
		t.LastRun = now
		t.Updated = now
		t.LastFinishedAt = now
		t.Running = false
		t.PendingApprovalID = ""
		t.LastRunStatus = status
		t.LastError = scheduleTruncateText(errorText, 8192)
		t.LastResult = scheduleTruncateText(resultText, 8192)
		if t.LastScheduledFor == 0 {
			t.LastScheduledFor = now
		}
		if strings.TrimSpace(modelID) != "" {
			t.LastModel = limitRunes(strings.TrimSpace(modelID), 120)
		}
		return s.write(all)
	}
	return nil
}

// finishRunByApproval 按挂起审批 ID 回写拒绝/超时等终态；找不到对应等待任务则 no-op。
func (s *scheduleStore) finishRunByApproval(approvalID, status, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	for i := range all {
		t := &all[i]
		if !t.Running || t.PendingApprovalID != approvalID {
			continue
		}
		now := s.clock().UnixMilli()
		t.LastRun = now
		t.Updated = now
		t.LastFinishedAt = now
		t.Running = false
		t.PendingApprovalID = ""
		t.LastRunStatus = status
		t.LastError = scheduleTruncateText(msg, 8192)
		t.LastResult = ""
		if t.LastScheduledFor == 0 {
			t.LastScheduledFor = now
		}
		return s.write(all)
	}
	return nil
}
