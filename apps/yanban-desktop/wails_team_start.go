package main

// 专家团真实启动：为团内每位成员解析专家人设，创建独立会话并把任务派发到
// 已配置的真实模型通道（chatStore.performSend）；不伪造成员回答。
// 运行记录落盘到 team-runs.json（按 request_id 幂等）；成员真实结果用现有
// read_result / wait_complete（带返回的 task_id）读取。
//
// 第五批健壮性：
//   - 取消：cancel_expert_team 取消运行中任务（context cancel）并落盘 canceled；
//   - 超时：timeout_seconds（默认 600s，范围 5..3600）到期后成员标 timeout、任务落盘 timed_out/partial_failed；
//   - 单成员失败隔离：专家缺失/上下文准备失败/pending 授权/会话创建失败/模型报错只影响该成员（failed/skipped），
//     其余成员继续执行，任务状态落盘 partial_failed；
//   - 并发上限：max_concurrency（默认 4，范围 1..16）限制同时在飞的成员任务数；
//   - 持久化一致性：成员每完成/失败/取消/超时即原子更新 team-runs.json 的成员状态、错误、结果摘要与计数。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type teamStartMember struct {
	ExpertID string
	Name     string
	Role     string
	Prompt   string
	PrepErr  string
}

type teamRunMember struct {
	Index          int    `json:"index"`
	ExpertID       string `json:"expert_id"`
	Name           string `json:"name"`
	Role           string `json:"role"`
	TaskID         int    `json:"task_id"`
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
	Error          string `json:"error,omitempty"`
	ResultPreview  string `json:"result_preview,omitempty"`
	FinishedAtMS   int64  `json:"finished_at_ms,omitempty"`
}

type teamRunRecord struct {
	ID             string          `json:"id"`
	TeamID         string          `json:"team_id"`
	TeamName       string          `json:"team_name"`
	Goal           string          `json:"goal"`
	Model          string          `json:"model"`
	Status         string          `json:"status,omitempty"` // running|completed|partial_failed|failed|canceled|timed_out
	Canceled       bool            `json:"canceled,omitempty"`
	CreatedAt      int64           `json:"created_at_ms"`
	FinishedAtMS   int64           `json:"finished_at_ms,omitempty"`
	CanceledAtMS   int64           `json:"canceled_at_ms,omitempty"`
	TimeoutSeconds int             `json:"timeout_seconds,omitempty"`
	MaxConcurrency int             `json:"max_concurrency,omitempty"`
	CompletedCount int             `json:"completed_count"`
	FailedCount    int             `json:"failed_count"`
	CanceledCount  int             `json:"canceled_count"`
	TimedOutCount  int             `json:"timed_out_count"`
	TaskIDs        []int           `json:"task_ids"`
	Members        []teamRunMember `json:"members"`
}

type teamRunLedger struct {
	Runs []teamRunRecord `json:"runs"`
}

type teamStartOptions struct {
	Timeout        time.Duration
	TimeoutSeconds int
	MaxConcurrency int
}

func (a *assistantWindows) teamRunsPath() string {
	return filepath.Join(filepath.Dir(a.path), "team-runs.json")
}

func (a *assistantWindows) loadTeamRunsLocked() (teamRunLedger, error) {
	var l teamRunLedger
	raw, exists, recovered, backup, e := durableReadFile(a.teamRunsPath(), 4<<20, func() time.Time { return time.Now() })
	if e != nil {
		return l, errors.New("团队运行记录不可用")
	}
	if recovered {
		a.teamRunsRecovered = true
		a.teamRunsRecoveredFile = backup
		return teamRunLedger{}, nil
	}
	if !exists {
		return l, nil
	}
	if json.Unmarshal(raw, &l) != nil {
		bp, ie := durableIsolateCorrupt(a.teamRunsPath(), time.Now)
		if ie != nil {
			return teamRunLedger{}, errors.New("团队运行记录损坏")
		}
		a.teamRunsRecovered = true
		a.teamRunsRecoveredFile = bp
		return teamRunLedger{}, nil
	}
	return l, nil
}

func (a *assistantWindows) saveTeamRunsLocked(l teamRunLedger) error {
	if len(l.Runs) > 100 {
		l.Runs = l.Runs[len(l.Runs)-100:]
	}
	raw, e := json.Marshal(l)
	if e != nil {
		return e
	}
	return durableAtomicWrite(a.teamRunsPath(), raw, 0600)
}

func teamRunCounts(r *teamRunRecord) (running, completed, failed, canceled, timeout, skipped int) {
	for _, m := range r.Members {
		switch m.Status {
		case "running":
			running++
		case "completed":
			completed++
		case "failed":
			failed++
		case "canceled":
			canceled++
		case "timeout":
			timeout++
		case "skipped":
			skipped++
		}
	}
	return
}

// recomputeTeamRunStatus 根据成员状态计算任务聚合状态与计数（纯函数，不读时钟）。
func recomputeTeamRunStatus(r *teamRunRecord) {
	running, completed, failed, canceled, timeout, skipped := teamRunCounts(r)
	r.CompletedCount, r.FailedCount, r.CanceledCount, r.TimedOutCount = completed, failed+canceled+skipped, canceled, timeout
	// canceled/skipped 归类为失败计数里的 canceled_count 单独保留；failed_count 只计 failed+skipped。
	r.FailedCount = failed + skipped
	switch {
	case r.Canceled:
		r.Status = "canceled"
	case running > 0:
		r.Status = "running"
	case len(r.Members) > 0 && completed == len(r.Members):
		r.Status = "completed"
	case completed > 0:
		r.Status = "partial_failed"
	case timeout > 0:
		r.Status = "timed_out"
	case canceled > 0:
		r.Status = "canceled"
	case failed+skipped > 0:
		r.Status = "failed"
	default:
		r.Status = "running"
	}
}

func teamRunResponse(r teamRunRecord, dedup bool) map[string]any {
	members := make([]map[string]any, 0, len(r.Members))
	for _, m := range r.Members {
		item := map[string]any{
			"index": m.Index, "expert_id": m.ExpertID, "name": m.Name, "role": m.Role,
			"task_id": m.TaskID, "status": m.Status,
		}
		if m.Error != "" {
			item["error"] = m.Error
		}
		if m.ResultPreview != "" {
			item["result_preview"] = m.ResultPreview
		}
		if m.FinishedAtMS > 0 {
			item["finished_at_ms"] = m.FinishedAtMS
		}
		members = append(members, item)
	}
	taskIDs := append([]int{}, r.TaskIDs...)
	status := r.Status
	if status == "" {
		status = "running"
	}
	resp := map[string]any{
		"status": status, "executed": true,
		"team_run_id": r.ID, "team_id": r.TeamID, "team_name": r.TeamName,
		"goal": r.Goal, "model": r.Model, "task_ids": taskIDs, "members": members,
		"completed_count": r.CompletedCount, "failed_count": r.FailedCount,
		"canceled_count": r.CanceledCount, "timed_out_count": r.TimedOutCount,
		"timeout_seconds": r.TimeoutSeconds, "max_concurrency": r.MaxConcurrency,
		"next_step": "已为每位成员创建独立会话并派发真实模型任务；用 read_result 或 wait_complete（带对应 task_id）读取成员真实结果，不在此接口伪造回答",
	}
	if r.FinishedAtMS > 0 {
		resp["finished_at_ms"] = r.FinishedAtMS
	}
	if r.CanceledAtMS > 0 {
		resp["canceled_at_ms"] = r.CanceledAtMS
	}
	if dedup {
		resp["deduplicated"] = true
		resp["next_step"] = "该 request_id 已启动过同一专家团任务，返回已有 task_id 与最新状态；用 read_result/wait_complete 读取结果（未重复派发）"
	}
	return resp
}

func (a *assistantWindows) registerTeamCancel(runID string, cancel context.CancelFunc) {
	a.teamMu.Lock()
	if a.teamCancels == nil {
		a.teamCancels = map[string]context.CancelFunc{}
	}
	a.teamCancels[runID] = cancel
	a.teamMu.Unlock()
}

func (a *assistantWindows) unregisterTeamCancel(runID string) {
	a.teamMu.Lock()
	delete(a.teamCancels, runID)
	a.teamMu.Unlock()
}

// dispatchTeamMember runs one member task on the real model/chat path and returns
// a short result preview persisted for consistency checks.
func (a *assistantWindows) dispatchTeamMember(ctx context.Context, convID, prompt, modelID, systemContext string) (string, error) {
	q := chatRequest{Action: "send", ID: convID, Model: modelID, Text: prompt, SystemContext: systemContext}
	if a.run != nil {
		a.run(ctx, q)
		return "", nil
	}
	c, e := a.chat.performSend(ctx, q)
	if e != nil {
		return "", e
	}
	preview := ""
	if len(c.Messages) > 0 {
		// 团队运行记录落盘/回传前强制脱敏，避免把模型回复里的敏感原值写进错误与验收状态。
		last := privacyRedactForLog(c.Messages[len(c.Messages)-1].Content)
		if rr := []rune(last); len(rr) > 200 {
			preview = string(rr[:200])
		} else {
			preview = last
		}
	}
	return preview, nil
}

func (a *assistantWindows) applyTeamMemberResult(runID string, index int, status, errText, preview string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ledger, e := a.loadTeamRunsLocked()
	if e != nil {
		return
	}
	now := time.Now().UnixMilli()
	for i := range ledger.Runs {
		r := &ledger.Runs[i]
		if r.ID != runID {
			continue
		}
		for j := range r.Members {
			if r.Members[j].Index != index {
				continue
			}
			m := &r.Members[j]
			if m.Status != "running" {
				return
			}
			if r.Canceled && status != "completed" {
				status = "canceled"
				errText = "任务已取消"
			}
			if r.Canceled && status == "completed" {
				// 取消前已真实完成的成员保留 completed（结果真实存在），不算失败。
			}
			m.Status = status
			m.Error = errText
			m.ResultPreview = preview
			m.FinishedAtMS = now
			recomputeTeamRunStatus(r)
			if r.Status != "running" {
				r.FinishedAtMS = now
			}
			_ = a.saveTeamRunsLocked(ledger)
			return
		}
		return
	}
}

func (a *assistantWindows) finalizeTeamRun(runID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ledger, e := a.loadTeamRunsLocked()
	if e != nil {
		return
	}
	now := time.Now().UnixMilli()
	for i := range ledger.Runs {
		r := &ledger.Runs[i]
		if r.ID != runID {
			continue
		}
		for j := range r.Members {
			if r.Members[j].Status == "running" {
				r.Members[j].Status = "failed"
				r.Members[j].Error = "执行器结束但未返回成员结果"
				r.Members[j].FinishedAtMS = now
			}
		}
		recomputeTeamRunStatus(r)
		if r.Status != "running" {
			r.FinishedAtMS = now
		}
		_ = a.saveTeamRunsLocked(ledger)
		return
	}
}

func classifyTeamMemberError(ctx context.Context, err error) (string, string) {
	if ctx != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "timeout", "成员执行超时（超过任务超时时间）"
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return "canceled", "任务已取消"
		}
	}
	if err != nil {
		msg := privacySanitizeMessage(strings.TrimSpace(err.Error()))
		if msg == "" || msg == "[已拦截：隐私脱敏失败]" {
			msg = "模型调用失败"
		}
		if rr := []rune(msg); len(rr) > 300 {
			msg = string(rr[:300])
		}
		return "failed", msg
	}
	return "completed", ""
}

func (a *assistantWindows) startTeam(team expertTeam, goal string, members []teamStartMember, model, channelID, requestID string, opts ...teamStartOptions) (map[string]any, error) {
	if a == nil || a.chat == nil {
		return nil, errors.New("专家团执行器尚未就绪：桌面模型/聊天通道未接入，无法真实启动团队任务")
	}
	if len(members) == 0 {
		return nil, errors.New("专家团没有成员，无法启动")
	}
	opt := teamStartOptions{}
	if len(opts) > 0 {
		opt = opts[0]
	}
	timeoutSeconds := opt.TimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = int(opt.Timeout / time.Second)
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 600
	}
	if timeoutSeconds < 1 {
		timeoutSeconds = 1
	}
	if timeoutSeconds > 3600 {
		timeoutSeconds = 3600
	}
	maxConc := opt.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 4
	}
	if maxConc > 16 {
		maxConc = 16
	}
	rid := strings.TrimSpace(requestID)
	if rid == "" {
		var b [8]byte
		if _, e := rand.Read(b[:]); e != nil {
			return nil, errors.New("无法生成团队运行 ID")
		}
		rid = "team-" + hex.EncodeToString(b[:])
	} else {
		if len(rid) > 120 || strings.IndexFunc(rid, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, errors.New("request_id 不合法（最长 120 字节且不能含控制字符）")
		}
	}
	// Idempotency: same request_id + same team/goal returns the existing run.
	a.mu.Lock()
	ledger, e := a.loadTeamRunsLocked()
	if e != nil {
		a.mu.Unlock()
		return nil, e
	}
	for _, old := range ledger.Runs {
		if old.ID == rid {
			a.mu.Unlock()
			if old.TeamID != team.ID || old.Goal != goal {
				return nil, errors.New("request_id 已被另一项专家团任务使用；请换一个 request_id")
			}
			recomputeTeamRunStatus(&old)
			return teamRunResponse(old, true), nil
		}
	}
	a.mu.Unlock()

	modelID, e := a.pickModel(windowArgs{Model: strings.TrimSpace(model), ChannelID: strings.TrimSpace(channelID)})
	if e != nil {
		return nil, fmt.Errorf("无法启动专家团：没有可用的真实模型通道（%v）；请先配置模型/厂商 API Key 或传入有效 model/channel_id", e)
	}
	type preparedMember struct {
		ctx     string
		prompt  string
		prepErr string
	}
	prepared := make([]preparedMember, len(members))
	for i, m := range members {
		if strings.TrimSpace(m.PrepErr) != "" {
			prepared[i] = preparedMember{prompt: m.Prompt, prepErr: m.PrepErr}
			continue
		}
		sysCtx := ""
		if a.ecosystem != nil {
			prep, pe := a.ecosystem.prepareExecutionScoped(ecosystemSelection{
				ExpertID: m.ExpertID, SkillIDs: []string{}, ConnectorIDs: []string{}, LibraryItemIDs: []string{},
			}, m.Prompt, "team")
			if pe != nil {
				prepared[i] = preparedMember{prompt: m.Prompt, prepErr: "上下文准备失败：" + pe.Error()}
				continue
			}
			if len(prep.Pending) > 0 {
				names := make([]string, 0, len(prep.Pending))
				for _, p := range prep.Pending {
					names = append(names, p.Connector)
				}
				prepared[i] = preparedMember{prompt: m.Prompt, prepErr: "需要外部授权后才能启动：" + strings.Join(names, ",")}
				continue
			}
			sysCtx = prep.SystemContext
		}
		prepared[i] = preparedMember{ctx: sysCtx, prompt: m.Prompt}
	}
	validPrep := 0
	for i := range prepared {
		if prepared[i].prepErr == "" {
			validPrep++
		}
	}
	if validPrep == 0 {
		msg := "专家团没有可启动的成员"
		for i, p := range prepared {
			if p.prepErr != "" {
				msg += fmt.Sprintf("；%s：%s", members[i].Name, p.prepErr)
				break
			}
		}
		return nil, errors.New(msg)
	}
	// Create one real conversation per runnable member and assign stable task ids.
	nowMS := time.Now().UnixMilli()
	run := teamRunRecord{
		ID: rid, TeamID: team.ID, TeamName: team.Name, Goal: goal, Model: modelID,
		Status: "running", CreatedAt: nowMS, TimeoutSeconds: timeoutSeconds, MaxConcurrency: maxConc,
		Members: make([]teamRunMember, len(members)),
	}
	createdConvs := []string{}
	cleanup := func() {
		for _, id := range createdConvs {
			a.chat.deleteConversation(id)
		}
	}
	runnable := []int{}
	for i, m := range members {
		slot := teamRunMember{Index: i, ExpertID: m.ExpertID, Name: m.Name, Role: m.Role, Status: "failed"}
		if prepared[i].prepErr != "" {
			slot.Error = prepared[i].prepErr
			slot.Status = "failed"
			slot.FinishedAtMS = nowMS
			run.Members[i] = slot
			continue
		}
		c, ce := a.chat.createConversation()
		if ce != nil {
			slot.Error = "创建专家团会话失败：" + ce.Error()
			slot.FinishedAtMS = nowMS
			run.Members[i] = slot
			continue
		}
		createdConvs = append(createdConvs, c.ID)
		taskID, te := a.taskIDFor(c.ID)
		if te != nil {
			a.chat.deleteConversation(c.ID)
			createdConvs = createdConvs[:len(createdConvs)-1]
			slot.Error = "分配专家团 task_id 失败：" + te.Error()
			slot.FinishedAtMS = nowMS
			run.Members[i] = slot
			continue
		}
		slot.TaskID = taskID
		slot.ConversationID = c.ID
		slot.Status = "running"
		run.Members[i] = slot
		run.TaskIDs = append(run.TaskIDs, taskID)
		runnable = append(runnable, i)
	}
	recomputeTeamRunStatus(&run)
	run.Status = "running"
	if len(runnable) == 0 {
		cleanup()
		return nil, errors.New("专家团所有成员均启动失败：" + run.Members[0].Error)
	}
	a.mu.Lock()
	ledger, e = a.loadTeamRunsLocked()
	if e == nil {
		ledger.Runs = append(ledger.Runs, run)
		e = a.saveTeamRunsLocked(ledger)
	}
	a.mu.Unlock()
	if e != nil {
		cleanup()
		return nil, errors.New("保存专家团运行记录失败：" + e.Error())
	}
	initialRun := run
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	a.registerTeamCancel(rid, cancel)

	if a.run != nil {
		// 测试钩子模式保持同步执行（与原契约一致），但同样应用超时/取消/失败隔离与逐成员落盘。
		for _, idx := range runnable {
			resCh := make(chan struct {
				preview string
				err     error
			}, 1)
			go func(idx int) {
				preview, err := a.dispatchTeamMember(ctx, run.Members[idx].ConversationID, prepared[idx].prompt, modelID, prepared[idx].ctx)
				resCh <- struct {
					preview string
					err     error
				}{preview, err}
			}(idx)
			var preview string
			var err error
			select {
			case r := <-resCh:
				preview, err = r.preview, r.err
			case <-ctx.Done():
			}
			status, errText := classifyTeamMemberError(ctx, err)
			a.applyTeamMemberResult(rid, idx, status, errText, preview)
		}
		a.finalizeTeamRun(rid)
		cancel()
		a.unregisterTeamCancel(rid)
		// 保持第四批契约：启动响应 status=running，实际最终状态已落盘，可用 cancel/重试/read_result 查看。
		return teamRunResponse(initialRun, false), nil
	}

	go func() {
		defer func() {
			cancel()
			a.unregisterTeamCancel(rid)
			a.finalizeTeamRun(rid)
		}()
		sem := make(chan struct{}, maxConc)
		var wg sync.WaitGroup
		for _, idx := range runnable {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					status, errText := classifyTeamMemberError(ctx, nil)
					a.applyTeamMemberResult(rid, idx, status, errText, "")
					return
				}
				resCh := make(chan struct {
					preview string
					err     error
				}, 1)
				go func() {
					preview, err := a.dispatchTeamMember(ctx, run.Members[idx].ConversationID, prepared[idx].prompt, modelID, prepared[idx].ctx)
					resCh <- struct {
						preview string
						err     error
					}{preview, err}
				}()
				var preview string
				var err error
				select {
				case r := <-resCh:
					preview, err = r.preview, r.err
				case <-ctx.Done():
				}
				status, errText := classifyTeamMemberError(ctx, err)
				a.applyTeamMemberResult(rid, idx, status, errText, preview)
			}(idx)
		}
		wg.Wait()
	}()
	return teamRunResponse(initialRun, false), nil
}

// cancelTeam cancels a running expert team run and persists canceled status for
// all still-running members; returns truthful error if the run is not running.
func (a *assistantWindows) cancelTeam(id string) (map[string]any, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("run_id 或 request_id 必填")
	}
	a.mu.Lock()
	ledger, e := a.loadTeamRunsLocked()
	if e != nil {
		a.mu.Unlock()
		return nil, e
	}
	idx := -1
	for i := range ledger.Runs {
		if ledger.Runs[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return nil, errors.New("expert team run not found: " + id)
	}
	r := ledger.Runs[idx]
	recomputeTeamRunStatus(&r)
	if r.Status != "running" {
		a.mu.Unlock()
		return nil, fmt.Errorf("专家团任务未在运行中（当前状态：%s），无法取消", r.Status)
	}
	a.mu.Unlock()

	a.teamMu.Lock()
	cancel := a.teamCancels[id]
	a.teamMu.Unlock()
	if cancel != nil {
		cancel()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	ledger, e = a.loadTeamRunsLocked()
	if e != nil {
		return nil, e
	}
	now := time.Now().UnixMilli()
	for i := range ledger.Runs {
		if ledger.Runs[i].ID != id {
			continue
		}
		cur := &ledger.Runs[i]
		cur.Canceled = true
		if cur.CanceledAtMS == 0 {
			cur.CanceledAtMS = now
		}
		for j := range cur.Members {
			if cur.Members[j].Status == "running" {
				cur.Members[j].Status = "canceled"
				cur.Members[j].Error = "任务已取消"
				cur.Members[j].FinishedAtMS = now
			}
		}
		recomputeTeamRunStatus(cur)
		cur.Status = "canceled"
		cur.FinishedAtMS = now
		if e := a.saveTeamRunsLocked(ledger); e != nil {
			return nil, fmt.Errorf("已取消但保存团队运行记录失败：%v", e)
		}
		return teamRunResponse(*cur, false), nil
	}
	return nil, errors.New("expert team run not found: " + id)
}

func (a *assistantWindows) teamRunStatus(id string) (teamRunRecord, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ledger, e := a.loadTeamRunsLocked()
	if e != nil {
		return teamRunRecord{}, false, e
	}
	for _, r := range ledger.Runs {
		if r.ID == strings.TrimSpace(id) {
			recomputeTeamRunStatus(&r)
			if r.Status != "running" && r.FinishedAtMS == 0 {
				// 旧记录没有 finished_at_ms 时保持 0，不伪造时间。
			}
			return r, true, nil
		}
	}
	return teamRunRecord{}, false, nil
}

func (s *ecosystemService) actionStartExpertTeam(raw json.RawMessage) (any, bool, error) {
	var in struct {
		TeamID         string `json:"team_id"`
		ID             string `json:"id"`
		Goal           string `json:"goal"`
		Input          string `json:"input"`
		Model          string `json:"model"`
		ChannelID      string `json:"channel_id"`
		RequestID      string `json:"request_id"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		MaxConcurrency int    `json:"max_concurrency"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	teamID := pickID(in.TeamID, in.ID)
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		goal = strings.TrimSpace(in.Input)
	}
	if teamID == "" {
		return nil, true, errors.New("team_id 必填")
	}
	if goal == "" || len(goal) > 12000 {
		return nil, true, errors.New("goal 必填且最长 12000 字节")
	}
	if in.TimeoutSeconds != 0 && (in.TimeoutSeconds < 1 || in.TimeoutSeconds > 3600) {
		return nil, true, errors.New("timeout_seconds 必须在 1..3600 秒之间")
	}
	if in.MaxConcurrency != 0 && (in.MaxConcurrency < 1 || in.MaxConcurrency > 16) {
		return nil, true, errors.New("max_concurrency 必须在 1..16 之间")
	}
	team, ok, e := s.resolveTeamDef(teamID)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("expert team not found: " + teamID)
	}
	if s.teamRunner == nil || s.teamRunner.chat == nil {
		return nil, true, errors.New("专家团执行器尚未就绪：桌面模型/聊天通道未接入，无法真实启动团队任务；请先在桌面端配置模型通道")
	}
	members := make([]teamStartMember, 0, len(team.Members))
	for i, m := range team.Members {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "成员分工"
		}
		def, ok, de := s.resolveExpertDef(m.ExpertID)
		if de != nil || !ok {
			reason := "专家团成员不存在：" + m.ExpertID
			if de != nil {
				reason = "专家解析失败：" + de.Error()
			}
			members = append(members, teamStartMember{ExpertID: m.ExpertID, Name: m.ExpertID, Role: role, PrepErr: reason})
			continue
		}
		prompt := fmt.Sprintf("专家团「%s」协作任务\n共同目标：%s\n成员身份：%s（%s）\n你的分工（成员 %d/%d）：%s\n要求：只基于真实可获得的信息独立完成你的分工，给出可核查的交付物、依据与限制；不要假装已获得其他成员结果。",
			team.Name, goal, def.Name, def.ID, i+1, len(team.Members), role)
		members = append(members, teamStartMember{ExpertID: def.ID, Name: def.Name, Role: role, Prompt: prompt})
	}
	v, e := s.teamRunner.startTeam(team, goal, members, in.Model, in.ChannelID, in.RequestID, teamStartOptions{
		TimeoutSeconds: in.TimeoutSeconds, MaxConcurrency: in.MaxConcurrency,
	})
	if e != nil {
		return nil, true, e
	}
	return v, true, nil
}

func (s *ecosystemService) actionCancelExpertTeam(raw json.RawMessage) (any, bool, error) {
	var in struct {
		RunID     string `json:"run_id"`
		RequestID string `json:"request_id"`
		TeamRunID string `json:"team_run_id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.teamRunner == nil || s.teamRunner.chat == nil {
		return nil, true, errors.New("专家团执行器尚未就绪：无法取消团队任务")
	}
	id := strings.TrimSpace(in.RunID)
	if id == "" {
		id = strings.TrimSpace(in.RequestID)
	}
	if id == "" {
		id = strings.TrimSpace(in.TeamRunID)
	}
	resp, e := s.teamRunner.cancelTeam(id)
	if e != nil {
		return nil, true, e
	}
	return resp, true, nil
}
