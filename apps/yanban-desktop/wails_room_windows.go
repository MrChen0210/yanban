package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// assistantWindows implements the cloud MCP window tools
// (list_windows / new_window / send_instruction / read_result /
// wait_complete) on top of the real desktop conversation store.
// task_id is a stable integer assigned per conversation and persisted
// next to the chat data; request_id dedupes retries so a repeated
// new_window/send_instruction never dispatches twice.
type assistantWindows struct {
	chat      *chatStore
	ecosystem *ecosystemService
	path      string
	mu        sync.Mutex
	// run executes one send; replaced in tests to avoid goroutine timing.
	run func(ctx context.Context, q chatRequest)
	// 专家团运行中的取消函数表（run_id -> context.CancelFunc）
	teamMu      sync.Mutex
	teamCancels map[string]context.CancelFunc
	// BATCH13: 助理窗口在跑任务登记（convID -> 运行信息），供房间「全部停止」真实取消并逐个回报。
	activeMu   sync.Mutex
	activeRuns map[string]assistantActiveRun
	// BATCH6: team-runs.json 损坏隔离恢复标记
	teamRunsRecovered     bool
	teamRunsRecoveredFile string
}

type windowLedger struct {
	Next     int                      `json:"next"`
	ByConv   map[string]int           `json:"by_conv"`
	Requests map[string]windowRequest `json:"requests"`
}
type windowRequest struct {
	TaskID int    `json:"task_id"`
	Hash   string `json:"hash"`
}

func (a *assistantWindows) load() (windowLedger, error) {
	empty := windowLedger{Next: 1, ByConv: map[string]int{}, Requests: map[string]windowRequest{}}
	b, e := os.ReadFile(a.path)
	if errors.Is(e, os.ErrNotExist) {
		return empty, nil
	}
	if e != nil || len(b) > 4<<20 {
		return empty, errors.New("window ledger unavailable")
	}
	var l windowLedger
	if json.Unmarshal(b, &l) != nil || l.ByConv == nil || l.Requests == nil || l.Next < 1 {
		return empty, errors.New("window ledger unavailable")
	}
	return l, nil
}

func (a *assistantWindows) save(l windowLedger) error {
	b, e := json.Marshal(l)
	if e != nil {
		return e
	}
	return durableAtomicWrite(a.path, b, 0600)
}

// taskIDFor assigns (and persists) the stable integer id for a conversation.
func (a *assistantWindows) taskIDFor(convID string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, e := a.load()
	if e != nil {
		return 0, e
	}
	if id, ok := l.ByConv[convID]; ok {
		return id, nil
	}
	id := l.Next
	l.Next++
	l.ByConv[convID] = id
	if e = a.save(l); e != nil {
		return 0, e
	}
	return id, nil
}

func (a *assistantWindows) convFor(taskID int) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, e := a.load()
	if e != nil {
		return "", e
	}
	for conv, id := range l.ByConv {
		if id == taskID {
			return conv, nil
		}
	}
	return "", errors.New("unknown task_id")
}

type windowArgs struct {
	Prompt         string   `json:"prompt"`
	RequestID      string   `json:"request_id"`
	TaskID         int      `json:"task_id"`
	ChannelID      string   `json:"channel_id"`
	Model          string   `json:"model"`
	ExpertID       string   `json:"expert_id"`
	SkillIDs       []string `json:"skill_ids"`
	ConnectorIDs   []string `json:"connector_ids"`
	LibraryItemIDs []string `json:"library_item_ids"`
	TimeoutMS      int      `json:"timeout_ms"`
}

// pickModel resolves the requested channel/model honestly. Expert, skill,
// connector and library selection is prepared separately (prepareDispatch).
func (a *assistantWindows) pickModel(in windowArgs) (string, error) {
	want := strings.TrimSpace(in.Model)
	if want == "" {
		want = strings.TrimSpace(in.ChannelID)
	}
	switch want {
	case "":
		if a.chat.selectModel(context.Background(), "compatible") != nil {
			return "compatible", nil
		}
		if a.chat.hub != nil {
			if ids := a.chat.hub.modelIDs(context.Background()); len(ids) > 0 {
				return ids[0], nil
			}
		}
		return "", errors.New("model not configured")
	case "compatible":
		if a.chat.selectModel(context.Background(), want) == nil {
			return "", errors.New("requested model channel is not configured")
		}
		return want, nil
	default:
		if a.chat.selectModel(context.Background(), want) != nil {
			return want, nil
		}
		if a.chat.provider != nil {
			if cfg, e := a.chat.provider.read(); e == nil && cfg.Model == want && a.chat.selectModel(context.Background(), "compatible") != nil {
				return "compatible", nil
			}
		}
		return "", errors.New("unknown model: " + want)
	}
}

// prepareDispatch resolves the persisted or explicitly supplied ecosystem
// selection and builds the real expert/skill/library context for the model.
// Connectors that require external authorization produce pending entries; the
// caller must return pending_authorization instead of dispatching.
func (a *assistantWindows) prepareDispatch(in windowArgs, prompt, actor string) (ecosystemSelection, string, map[string]any, []pendingAuthorization, error) {
	if a.ecosystem == nil {
		if selectionExplicit(in) {
			return ecosystemSelection{}, "", nil, nil, errors.New("ecosystem selection is unavailable in this desktop build")
		}
		return ecosystemSelection{ExpertID: "general"}, "", map[string]any{"expert": nil, "skills": []string{}, "connectors": []string{}, "library": []string{}}, nil, nil
	}
	sel, e := a.ecosystem.resolveExecutionSelection(in)
	if e != nil {
		return ecosystemSelection{}, "", nil, nil, e
	}
	prep, e := a.ecosystem.prepareExecutionScoped(sel, prompt, actor)
	if e != nil {
		return ecosystemSelection{}, "", nil, nil, e
	}
	return prep.Selection, prep.SystemContext, prep.Applied, prep.Pending, nil
}

func pendingAuthorizationResponse(modelID string, sel ecosystemSelection, pending []pendingAuthorization, applied map[string]any) map[string]any {
	steps := make([]string, 0, len(pending))
	for _, p := range pending {
		step := p.Connector + ": " + p.NextStep
		if p.AuthorizeURL != "" {
			step += "（授权链接: " + p.AuthorizeURL + "）"
		}
		steps = append(steps, step)
	}
	return map[string]any{
		"status": "pending_authorization", "dispatched": false, "model": modelID,
		"selection": sel, "pending": pending, "next_steps": steps, "context_applied": applied,
	}
}

type assistantActiveRun struct {
	convID  string
	actor   string
	taskID  int
	cancel  context.CancelFunc
	started time.Time
}

func (a *assistantWindows) registerActiveRun(convID, actor string, taskID int, cancel context.CancelFunc) {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	if a.activeRuns == nil {
		a.activeRuns = map[string]assistantActiveRun{}
	}
	a.activeRuns[convID] = assistantActiveRun{convID: convID, actor: actor, taskID: taskID, cancel: cancel, started: time.Now()}
}

func (a *assistantWindows) unregisterActiveRun(convID string) {
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	delete(a.activeRuns, convID)
}

func (a *assistantWindows) dispatch(convID, prompt, modelID, systemContext string) {
	a.dispatchFor("", convID, prompt, modelID, systemContext)
}

func (a *assistantWindows) dispatchFor(actor, convID, prompt, modelID, systemContext string) {
	q := chatRequest{Action: "send", ID: convID, Model: modelID, Text: prompt, SystemContext: systemContext}
	ctx, cancel := context.WithCancel(context.Background())
	taskID := 0
	if id, e := a.taskIDFor(convID); e == nil {
		taskID = id
	}
	a.registerActiveRun(convID, actor, taskID, cancel)
	if a.run != nil {
		defer cancel()
		defer a.unregisterActiveRun(convID)
		a.run(ctx, q)
		return
	}
	go func() {
		defer cancel()
		defer a.unregisterActiveRun(convID)
		runCtx, runCancel := context.WithTimeout(ctx, 10*time.Minute)
		defer runCancel()
		_, _ = a.chat.performSend(runCtx, q)
	}()
}

// claimRequest records request_id -> task so retries return the same task
// instead of dispatching again. Returns (taskID, alreadyClaimed, error).
func (a *assistantWindows) claimRequest(requestID, prompt string, taskID int) (int, bool, error) {
	sum := sha256.Sum256([]byte(prompt))
	hash := hex.EncodeToString(sum[:])
	a.mu.Lock()
	defer a.mu.Unlock()
	l, e := a.load()
	if e != nil {
		return 0, false, e
	}
	if old, ok := l.Requests[requestID]; ok {
		if old.Hash != hash {
			return 0, false, errors.New("request_id already used with a different prompt")
		}
		return old.TaskID, true, nil
	}
	if len(l.Requests) >= 2000 {
		return 0, false, errors.New("request history is full")
	}
	l.Requests[requestID] = windowRequest{TaskID: taskID, Hash: hash}
	if e = a.save(l); e != nil {
		return 0, false, e
	}
	return taskID, false, nil
}

func (a *assistantWindows) windowView(c conversation, busy map[string]bool) (map[string]any, error) {
	taskID, e := a.taskIDFor(c.ID)
	if e != nil {
		return nil, e
	}
	status := "idle"
	if busy[c.ID] {
		status = "running"
	}
	last := ""
	if len(c.Messages) > 0 {
		last = c.Messages[len(c.Messages)-1].Content
		if r := []rune(last); len(r) > 200 {
			last = string(r[:200])
		}
	}
	return map[string]any{
		"task_id": taskID, "title": c.Title, "status": status,
		"message_count": len(c.Messages), "last_message": last,
	}, nil
}

func (a *assistantWindows) invoke(tool string, raw json.RawMessage) (any, bool, error) {
	return a.invokeFor("", tool, raw)
}

// invokeFor is invoke with the calling assistant name so per-agent skill
// selections (assistant:<name>) apply to that assistant's window tasks.
func (a *assistantWindows) invokeFor(actor, tool string, raw json.RawMessage) (any, bool, error) {
	if a == nil || a.chat == nil {
		return nil, false, nil
	}
	switch tool {
	case "list_windows":
		var in struct{}
		if e := roomArgs(raw, &in); e != nil {
			return nil, true, e
		}
		all, busy, e := a.chat.snapshot()
		if e != nil {
			return nil, true, errChatStorage
		}
		windows := make([]map[string]any, 0, len(all))
		running := 0
		for _, c := range all {
			v, e := a.windowView(c, busy)
			if e != nil {
				return nil, true, e
			}
			if busy[c.ID] {
				running++
			}
			windows = append(windows, v)
		}
		sort.Slice(windows, func(i, j int) bool {
			return windows[i]["task_id"].(int) < windows[j]["task_id"].(int)
		})
		return map[string]any{"windows": windows, "running": running, "queued": 0}, true, nil
	case "new_window":
		var in windowArgs
		if e := roomArgs(raw, &in); e != nil {
			return nil, true, e
		}
		prompt := strings.TrimSpace(in.Prompt)
		if prompt == "" || len(prompt) > 16384 || strings.TrimSpace(in.RequestID) == "" {
			return nil, true, errors.New("prompt and request_id are required")
		}
		modelID, e := a.pickModel(in)
		if e != nil {
			return nil, true, e
		}
		// Dedupe before creating anything: a retry must not create a
		// second window. Claim with a placeholder task first is racy, so
		// check the ledger, then create, then claim; a lost race returns
		// the winner's task and the extra empty window is removed below
		// only when it never dispatched.
		a.mu.Lock()
		l, e := a.load()
		a.mu.Unlock()
		if e != nil {
			return nil, true, e
		}
		if old, ok := l.Requests[in.RequestID]; ok {
			sum := sha256.Sum256([]byte(prompt))
			if old.Hash != hex.EncodeToString(sum[:]) {
				return nil, true, errors.New("request_id already used with a different prompt")
			}
			return map[string]any{"task_id": old.TaskID, "status": "accepted", "deduplicated": true}, true, nil
		}
		sel, sysContext, applied, pending, e := a.prepareDispatch(in, prompt, actor)
		if e != nil {
			return nil, true, e
		}
		if len(pending) > 0 {
			return pendingAuthorizationResponse(modelID, sel, pending, applied), true, nil
		}
		c, e := a.chat.createConversation()
		if e != nil {
			return nil, true, e
		}
		taskID, e := a.taskIDFor(c.ID)
		if e != nil {
			return nil, true, e
		}
		claimed, dup, e := a.claimRequest(in.RequestID, prompt, taskID)
		if e != nil {
			return nil, true, e
		}
		if dup {
			a.chat.deleteConversation(c.ID)
			return map[string]any{"task_id": claimed, "status": "accepted", "deduplicated": true}, true, nil
		}
		a.dispatchFor(actor, c.ID, prompt, modelID, sysContext)
		return map[string]any{"task_id": taskID, "status": "running", "model": modelID,
			"selection": sel, "context_applied": applied}, true, nil
	case "send_instruction":
		var in windowArgs
		if e := roomArgs(raw, &in); e != nil {
			return nil, true, e
		}
		prompt := strings.TrimSpace(in.Prompt)
		if prompt == "" || len(prompt) > 16384 || strings.TrimSpace(in.RequestID) == "" || in.TaskID < 1 {
			return nil, true, errors.New("task_id, prompt and request_id are required")
		}
		convID, e := a.convFor(in.TaskID)
		if e != nil {
			return nil, true, e
		}
		modelID, e := a.pickModel(in)
		if e != nil {
			return nil, true, e
		}
		if a.chat.isBusy(convID) {
			return nil, true, errors.New("window is busy; wait_complete first")
		}
		sel, sysContext, applied, pending, e := a.prepareDispatch(in, prompt, actor)
		if e != nil {
			return nil, true, e
		}
		if len(pending) > 0 {
			return pendingAuthorizationResponse(modelID, sel, pending, applied), true, nil
		}
		claimed, dup, e := a.claimRequest(in.RequestID, prompt, in.TaskID)
		if e != nil {
			return nil, true, e
		}
		if dup {
			return map[string]any{"task_id": claimed, "status": "accepted", "deduplicated": true}, true, nil
		}
		a.dispatchFor(actor, convID, prompt, modelID, sysContext)
		return map[string]any{"task_id": in.TaskID, "status": "running", "model": modelID,
			"selection": sel, "context_applied": applied}, true, nil
	case "read_result", "wait_complete":
		var in windowArgs
		if e := roomArgs(raw, &in); e != nil {
			return nil, true, e
		}
		if in.TaskID < 1 {
			return nil, true, errors.New("task_id is required")
		}
		convID, e := a.convFor(in.TaskID)
		if e != nil {
			return nil, true, e
		}
		if tool == "wait_complete" {
			timeout := in.TimeoutMS
			if timeout <= 0 {
				timeout = 12000
			}
			if timeout > 12000 {
				timeout = 12000
			}
			deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
			for a.chat.isBusy(convID) && time.Now().Before(deadline) {
				time.Sleep(150 * time.Millisecond)
			}
		}
		all, busy, e := a.chat.snapshot()
		if e != nil {
			return nil, true, errChatStorage
		}
		idx := findConversation(all, convID)
		if idx < 0 {
			return nil, true, errors.New("unknown task_id")
		}
		c := all[idx]
		status := "completed"
		if busy[convID] {
			status = "running"
		} else if len(c.Messages) == 0 {
			status = "idle"
		}
		result := ""
		for i := len(c.Messages) - 1; i >= 0; i-- {
			if c.Messages[i].Role == "assistant" {
				result = c.Messages[i].Content
				break
			}
		}
		messages := make([]map[string]any, 0, len(c.Messages))
		for _, m := range c.Messages {
			messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
		}
		return map[string]any{
			"task_id": in.TaskID, "title": c.Title, "status": status,
			"result": result, "messages": messages,
		}, true, nil
	}
	return nil, false, nil
}
