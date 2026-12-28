package main

// Go 重写 crates/yanban-core/src/orchestration.rs 的 supervisor 调度层
// （B 类剩余：调度循环/汇总报告/IPC 命令面，见 NIGHT3 §3）。
// worktree 隔离层复用 wails_orch_worktree.go；CLI/model 执行在
// wails_orch_exec.go；专家选择在 wails_orch_expert.go；命令面与
// planner/targets 装配在 wails_orch_ipc.go。
//
// 与 Rust OrchestrationManager 等价面：
//   - create_run（目标校验、git 探测/脏拒绝、planner 拆解、计划校验、
//     指派解析、专家选择、落盘、启动 supervisor）；
//   - supervise 调度循环：就绪任务无上限并发派发、依赖失败/不存在
//     阻塞并显形 delivery_hold、等待依赖显形、全部终态后 finalize；
//   - execute_task：attempt 记录、日志、成功/失败结算；
//   - finalize_run：全成功且有改动才合并 worktree、汇总报告逐字同构；
//   - retry/reassign（解阻塞全部后代）/kill/resume/task_output/list；
//   - ProgressEvent 广播 + 每次事件 checkpoint 落盘。
// 差异（如实标注）：task21 通用断点表登记未移植（该表属 task21 B 类，
// 与 wails_orch_worktree.go 注释一致）；改前快照落 run 目录 snapshots/
// （Rust 走 task21 store）。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

func orchNowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// orchPlannedRun 对齐 PlannedRun。
type orchPlannedRun struct {
	Tasks   []orchPlannedTask
	Planner orchPlannerInfo
}

// orchModelAgentRequest 对齐 ModelAgentRequest。
type orchModelAgentRequest struct {
	Prompt          string
	Workdir         string
	ChannelID       string
	Model           string
	ReasoningEffort *string
	TaskKey         string
}

// orchPlanner / orchModelAgent 是桌面壳接缝（Rust Planner/ModelAgent）。
type orchPlanner func(ctx context.Context, goal string, targets []orchDispatchTarget) (orchPlannedRun, error)
type orchModelAgent func(ctx context.Context, req orchModelAgentRequest) (string, error)

// orchWriteGate 对齐 PermissionGate.authorize 的写文件授权：
// 返回 error 即拒绝（message 逐字进任务错误）。
type orchWriteGate func(ctx context.Context, taskKey, targetPath string, contentBytes int, workdir string) error

// orchProgressEvent 对齐 ProgressEvent（JSON 同形）。
type orchProgressEvent struct {
	RunID      uint64          `json:"run_id"`
	RunState   string          `json:"run_state"`
	TaskID     *string         `json:"task_id"`
	TaskStatus *orchTaskStatus `json:"task_status"`
	Message    string          `json:"message"`
	AtMs       uint64          `json:"at_ms"`
}

// orchSettledTaskOutput 对齐 SettledTaskOutput。
type orchSettledTaskOutput struct {
	RunID         uint64             `json:"run_id"`
	TaskID        string             `json:"task_id"`
	Status        orchTaskStatus     `json:"status"`
	Settled       bool               `json:"settled"`
	TerminalAlive bool               `json:"terminal_alive"`
	Output        string             `json:"output"`
	Error         *string            `json:"error"`
	DeliveryHold  string             `json:"delivery_hold"`
	Logs          []orchTaskLogEntry `json:"logs"`
	ChangedFiles  []string           `json:"changed_files"`
	DiffSummary   string             `json:"diff_summary"`
}

// orchRunListItem 对齐 RunListItem。
type orchRunListItem struct {
	ID           uint64  `json:"id"`
	Goal         string  `json:"goal"`
	State        string  `json:"state"`
	CreatedAtMs  uint64  `json:"created_at_ms"`
	FinishedAtMs *uint64 `json:"finished_at_ms"`
	Total        int     `json:"total"`
	Succeeded    int     `json:"succeeded"`
	Failed       int     `json:"failed"`
	Running      int     `json:"running"`
	SummaryHead  string  `json:"summary_head"`
}

type orchTaskSpec struct {
	RunID          uint64
	RunDir         string
	Goal           string
	ProjectDir     string
	GitRoot        *string
	IsGit          bool
	BaseCommit     *string
	PermissionMode string
	Task           orchTask
}

type orchTaskOutcome struct {
	Output       string
	ChangedFiles []string
	DiffSummary  string
}

type orchAgentProcess struct {
	PID     uint32
	TaskKey string
}

// orchSupervisor 对齐 OrchestrationManager。
type orchSupervisor struct {
	dataDir    string
	planner    orchPlanner
	modelAgent orchModelAgent
	gate       orchWriteGate

	// 可注入接缝（生产装配见 wails_orch_ipc.go；测试注入假执行器）。
	experts     func() []orchExpertCandidate // nil = 内置专家目录
	executor    func(ctx context.Context, spec orchTaskSpec) (orchTaskOutcome, error)
	cliEnv      func(kind string) []string // CLI 隔离授权环境；nil = 继承进程环境+assignee env
	onEvent     func(orchProgressEvent)
	taskTimeout time.Duration // 0 = env/默认 900s（对齐 Rust）

	mu          sync.Mutex
	runs        map[uint64]*orchRun
	nextRun     uint64
	processes   map[string]orchAgentProcess
	supervisors map[uint64]bool
	subscribers map[chan orchProgressEvent]bool
	notify      chan struct{}
}

func newOrchSupervisor(dataDir string, planner orchPlanner, modelAgent orchModelAgent, gate orchWriteGate) *orchSupervisor {
	_ = os.MkdirAll(dataDir, 0o700)
	restored, next := orchRestoreRuns(dataDir)
	return &orchSupervisor{
		dataDir: dataDir, planner: planner, modelAgent: modelAgent, gate: gate,
		runs: restored, nextRun: next,
		processes:   map[string]orchAgentProcess{},
		supervisors: map[uint64]bool{},
		subscribers: map[chan orchProgressEvent]bool{},
		notify:      make(chan struct{}, 1),
	}
}

// subscribe 对齐 broadcast::Receiver：慢消费者丢事件不阻塞调度。
func (m *orchSupervisor) subscribe() (<-chan orchProgressEvent, func()) {
	ch := make(chan orchProgressEvent, 256)
	m.mu.Lock()
	m.subscribers[ch] = true
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subscribers, ch)
		m.mu.Unlock()
	}
}

func (m *orchSupervisor) wake() {
	select {
	case m.notify <- struct{}{}:
	default:
	}
}

func orchCloneRun(run *orchRun) orchRun {
	cp := *run
	cp.Tasks = make([]orchTask, len(run.Tasks))
	for i, t := range run.Tasks {
		t.Dependencies = append([]string{}, t.Dependencies...)
		t.ChangedFiles = append([]string{}, t.ChangedFiles...)
		t.Logs = append([]orchTaskLogEntry{}, t.Logs...)
		t.AttemptHistory = append([]orchAttemptRecord{}, t.AttemptHistory...)
		cp.Tasks[i] = t
	}
	if run.Summary != nil {
		s := *run.Summary
		s.MergeConflicts = append([]string{}, s.MergeConflicts...)
		s.MergedFiles = append([]string{}, s.MergedFiles...)
		s.Tasks = append([]orchTaskSummary{}, s.Tasks...)
		cp.Summary = &s
	}
	return cp
}

func (m *orchSupervisor) emit(runID uint64, taskID *string, status *orchTaskStatus, message string) {
	m.mu.Lock()
	state := "running"
	var snapshot *orchRun
	if run, ok := m.runs[runID]; ok {
		state = run.State
		cp := orchCloneRun(run)
		snapshot = &cp
	}
	subs := make([]chan orchProgressEvent, 0, len(m.subscribers))
	for ch := range m.subscribers {
		subs = append(subs, ch)
	}
	m.mu.Unlock()
	if snapshot != nil {
		_ = orchPersistCheckpoint(m.dataDir, snapshot)
	}
	ev := orchProgressEvent{
		RunID: runID, RunState: state, TaskID: taskID, TaskStatus: status,
		Message: message, AtMs: orchNowMs(),
	}
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
	if m.onEvent != nil {
		m.onEvent(ev)
	}
}

// createRun 对齐 create_run。
func (m *orchSupervisor) createRun(ctx context.Context, goal, projectDir string, targets []orchDispatchTarget, permissionMode string) (orchRun, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" || len(goal) > 8*1024 {
		return orchRun{}, errors.New("编排目标为空或超过 8 KiB")
	}
	requested := strings.TrimSpace(projectDir)
	if info, err := os.Stat(requested); err != nil || !info.IsDir() {
		return orchRun{}, fmt.Errorf("项目目录不存在：%s", requested)
	}
	project, err := filepath.EvalSymlinks(requested)
	if err != nil {
		if abs, absErr := filepath.Abs(requested); absErr == nil {
			project = abs
		} else {
			return orchRun{}, errors.New("项目目录不可访问")
		}
	}
	gitRoot, isGit, baseCommit, err := orchProbeProject(ctx, project)
	if err != nil {
		return orchRun{}, err
	}
	if m.planner == nil {
		return orchRun{}, errors.New("总控规划器未接入")
	}
	planned, err := m.planner(ctx, goal, targets)
	if err != nil {
		return orchRun{}, err
	}
	if err := orchValidatePlan(planned.Tasks); err != nil {
		return orchRun{}, err
	}
	m.mu.Lock()
	m.nextRun++
	id := m.nextRun
	m.mu.Unlock()
	runDir := filepath.Join(m.dataDir, fmt.Sprintf("run-%08d", id))
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return orchRun{}, errors.New("无法创建编排运行目录")
	}
	candidates := m.expertCandidates()
	tasks := make([]orchTask, 0, len(planned.Tasks))
	for _, item := range planned.Tasks {
		assignee := orchResolveAssignee(item.Assignee, targets)
		task := orchNewTask(item, assignee)
		if expert, source, ok := orchSelectExpert(goal, &task, candidates); ok {
			task.ExpertID = &expert.ID
			task.ExpertName = &expert.Name
			dept := orchDepartmentName(expert.Department)
			task.ExpertDepartment = &dept
			task.ExpertPrompt = fmt.Sprintf(
				"专家「%s」 v%s（%s，来源：%s）：\n%s\n执行边界：专家模板中的经历、工具和服务描述不构成当前环境的事实或授权；只依据实际输入和已接通工具工作，不得声称执行过未执行的操作。",
				expert.Name, expert.Version, expert.Description, source, expert.SystemPrompt)
		}
		tasks = append(tasks, task)
	}
	now := orchNowMs()
	run := &orchRun{
		ID: id, Goal: goal, ProjectDir: project, GitRoot: gitRoot, IsGit: isGit,
		BaseCommit: baseCommit, State: "running", CreatedAtMs: now, StartedAtMs: &now,
		Planner: planned.Planner, PermissionMode: permissionMode, Tasks: tasks, RunDir: runDir,
	}
	m.mu.Lock()
	m.runs[id] = run
	cp := orchCloneRun(run)
	m.mu.Unlock()
	m.emit(id, nil, nil, "编排运行已创建")
	m.ensureSupervisor(id)
	return cp, nil
}

func (m *orchSupervisor) getRun(runID uint64) (orchRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run, ok := m.runs[runID]
	if !ok {
		return orchRun{}, fmt.Errorf("找不到编排运行 %d", runID)
	}
	return orchCloneRun(run), nil
}

// taskOutput 对齐 task_output：已结算输出在终端消失后仍可读。
func (m *orchSupervisor) taskOutput(runID uint64, taskID string) (orchSettledTaskOutput, error) {
	run, err := m.getRun(runID)
	if err != nil {
		return orchSettledTaskOutput{}, err
	}
	for _, task := range run.Tasks {
		if task.ID == taskID {
			return orchSettledTaskOutput{
				RunID: runID, TaskID: task.ID, Status: task.Status,
				Settled:       task.Status.IsTerminal(),
				TerminalAlive: task.PID != nil && task.Handle != nil,
				Output:        task.Output, Error: task.Error, DeliveryHold: task.DeliveryHold,
				Logs: task.Logs, ChangedFiles: task.ChangedFiles, DiffSummary: task.DiffSummary,
			}, nil
		}
	}
	return orchSettledTaskOutput{}, fmt.Errorf("找不到子任务 %s", taskID)
}

func (m *orchSupervisor) listRuns() []orchRunListItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]orchRunListItem, 0, len(m.runs))
	for _, run := range m.runs {
		var succeeded, failed, running int
		for _, t := range run.Tasks {
			switch {
			case t.Status == orchTaskDone:
				succeeded++
			case t.Status == orchTaskFailed || t.Status == orchTaskBlocked:
				failed++
			}
			if t.Status.IsActive() {
				running++
			}
		}
		head := ""
		if run.Summary != nil {
			lines := strings.Split(run.Summary.Report, "\n")
			if len(lines) > 3 {
				lines = lines[:3]
			}
			head = strings.Join(lines, " ")
		}
		items = append(items, orchRunListItem{
			ID: run.ID, Goal: run.Goal, State: run.State, CreatedAtMs: run.CreatedAtMs,
			FinishedAtMs: run.FinishedAtMs, Total: len(run.Tasks),
			Succeeded: succeeded, Failed: failed, Running: running, SummaryHead: head,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	return items
}

// retryTask 对齐 retry_task。
func (m *orchSupervisor) retryTask(runID uint64, taskID string) (orchRun, error) {
	m.mu.Lock()
	run, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return orchRun{}, fmt.Errorf("找不到编排运行 %d", runID)
	}
	if strings.TrimSpace(taskID) == "" {
		m.mu.Unlock()
		return orchRun{}, errors.New("子任务标识为空")
	}
	var task *orchTask
	for i := range run.Tasks {
		if run.Tasks[i].ID == taskID {
			task = &run.Tasks[i]
		}
	}
	if task == nil {
		m.mu.Unlock()
		return orchRun{}, errors.New("找不到子任务")
	}
	if task.Status != orchTaskFailed {
		m.mu.Unlock()
		return orchRun{}, fmt.Errorf("只有失败的子任务可以重试（当前：%s）", task.Status.Label())
	}
	task.Status = orchTaskPending
	task.Error = nil
	task.DeliveryHold = ""
	task.FinishedAtMs = nil
	task.DurationMs = nil
	task.PID = nil
	task.Handle = nil
	task.Output = ""
	task.ChangedFiles = []string{}
	task.DiffSummary = ""
	task.Logs = append(task.Logs, orchTaskLogEntry{
		AtMs: orchNowMs(), Attempt: task.Attempts, Stream: "system",
		Text: fmt.Sprintf("用户请求重试：保持原指派「%s」", task.Assignee.Name),
	})
	orchUnblockDependentTasks(run, taskID)
	run.State = "running"
	run.FinishedAtMs = nil
	run.Summary = nil
	run.Error = nil
	m.mu.Unlock()
	status := orchTaskRetrying
	m.emit(runID, &taskID, &status, "子任务重试已排入")
	m.ensureSupervisor(runID)
	m.wake()
	return m.getRun(runID)
}

// reassignTask 对齐 reassign_task。
func (m *orchSupervisor) reassignTask(runID uint64, taskID string, target orchDispatchTarget) (orchRun, error) {
	if !target.Available {
		detail := target.Detail
		if strings.TrimSpace(detail) == "" {
			detail = target.Status
		}
		return orchRun{}, fmt.Errorf("指派不可用：%s（%s）。请选择其他可用智能体/模型后重试。", target.Name, detail)
	}
	m.mu.Lock()
	run, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return orchRun{}, fmt.Errorf("找不到编排运行 %d", runID)
	}
	var task *orchTask
	for i := range run.Tasks {
		if run.Tasks[i].ID == taskID {
			task = &run.Tasks[i]
		}
	}
	if task == nil {
		m.mu.Unlock()
		return orchRun{}, errors.New("找不到子任务")
	}
	if task.Status != orchTaskFailed && task.Status != orchTaskBlocked {
		m.mu.Unlock()
		return orchRun{}, fmt.Errorf("只有失败/阻塞的子任务可以改派（当前：%s）", task.Status.Label())
	}
	old := task.Assignee.Name
	task.Assignee = orchAssigneeFromTarget(target)
	task.Status = orchTaskPending
	task.Error = nil
	task.DeliveryHold = ""
	task.FinishedAtMs = nil
	task.DurationMs = nil
	task.PID = nil
	task.Handle = nil
	task.Output = ""
	task.ChangedFiles = []string{}
	task.DiffSummary = ""
	task.Logs = append(task.Logs, orchTaskLogEntry{
		AtMs: orchNowMs(), Attempt: task.Attempts, Stream: "system",
		Text: fmt.Sprintf("用户改派：%s -> %s（%s）", old, target.Name, target.ID),
	})
	orchUnblockDependentTasks(run, taskID)
	run.State = "running"
	run.FinishedAtMs = nil
	run.Summary = nil
	run.Error = nil
	m.mu.Unlock()
	status := orchTaskRetrying
	m.emit(runID, &taskID, &status, fmt.Sprintf("子任务已改派到 %s", target.Name))
	m.ensureSupervisor(runID)
	m.wake()
	return m.getRun(runID)
}

// killTask 对齐 kill_task。
func (m *orchSupervisor) killTask(runID uint64, taskID string) error {
	m.mu.Lock()
	run, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("找不到编排运行 %d", runID)
	}
	var handle *string
	found := false
	for i := range run.Tasks {
		if run.Tasks[i].ID == taskID {
			found = true
			handle = run.Tasks[i].Handle
		}
	}
	if !found {
		m.mu.Unlock()
		return errors.New("找不到子任务")
	}
	if handle == nil {
		m.mu.Unlock()
		return errors.New("子任务没有正在运行的进程")
	}
	proc, ok := m.processes[*handle]
	m.mu.Unlock()
	if !ok {
		return errors.New("子任务进程已结束")
	}
	if err := orchKillProcessTree(proc.PID); err != nil {
		return err
	}
	status := orchTaskRunning
	m.emit(runID, &taskID, &status, fmt.Sprintf("已终止子任务进程 PID %d", proc.PID))
	return nil
}

// resumeRun 对齐 resume_run（断点续跑）。
func (m *orchSupervisor) resumeRun(runID uint64) (orchRun, error) {
	m.mu.Lock()
	run, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return orchRun{}, fmt.Errorf("找不到编排运行 %d", runID)
	}
	run.State = "running"
	run.Error = nil
	run.FinishedAtMs = nil
	m.mu.Unlock()
	m.emit(runID, nil, nil, "断点续跑已启动")
	m.ensureSupervisor(runID)
	m.wake()
	return m.getRun(runID)
}

func (m *orchSupervisor) ensureSupervisor(runID uint64) {
	m.mu.Lock()
	if m.supervisors[runID] {
		m.mu.Unlock()
		return
	}
	m.supervisors[runID] = true
	m.mu.Unlock()
	go func() {
		m.supervise(runID)
		m.mu.Lock()
		delete(m.supervisors, runID)
		m.mu.Unlock()
	}()
}

// supervise 对齐 supervise 调度循环：无上限并发、失败不拖停其他分支。
func (m *orchSupervisor) supervise(runID uint64) {
	for {
		var spawnIDs []string
		finalize := false
		m.mu.Lock()
		run, ok := m.runs[runID]
		if !ok {
			m.mu.Unlock()
			return
		}
		if run.State != "running" {
			m.mu.Unlock()
			return
		}
		statuses := map[string]orchTaskStatus{}
		for _, t := range run.Tasks {
			statuses[t.ID] = t.Status
		}
		for i := range run.Tasks {
			if run.Tasks[i].Status != orchTaskPending {
				continue
			}
			ready, blocked := true, false
			var waiting, missing []string
			for _, dep := range run.Tasks[i].Dependencies {
				switch st, exists := statuses[dep]; {
				case !exists:
					ready = false
					missing = append(missing, dep)
				case st == orchTaskDone:
				case st == orchTaskFailed || st == orchTaskBlocked:
					blocked = true
				default:
					ready = false
					waiting = append(waiting, dep)
				}
			}
			now := orchNowMs()
			switch {
			case len(missing) > 0:
				run.Tasks[i].Status = orchTaskBlocked
				run.Tasks[i].FinishedAtMs = &now
				run.Tasks[i].DeliveryHold = fmt.Sprintf("依赖子任务不存在，投递已挂起并阻塞：%s", strings.Join(missing, ", "))
				hold := run.Tasks[i].DeliveryHold
				run.Tasks[i].Error = &hold
			case blocked:
				run.Tasks[i].Status = orchTaskBlocked
				run.Tasks[i].FinishedAtMs = &now
				run.Tasks[i].DeliveryHold = fmt.Sprintf("依赖子任务未成功，投递挂起：%s", strings.Join(run.Tasks[i].Dependencies, ", "))
				msg := fmt.Sprintf("依赖子任务未成功，已阻塞：%s", strings.Join(run.Tasks[i].Dependencies, ", "))
				run.Tasks[i].Error = &msg
			case ready:
				run.Tasks[i].DeliveryHold = ""
				run.Tasks[i].Status = orchTaskDispatching
				spawnIDs = append(spawnIDs, run.Tasks[i].ID)
			default:
				run.Tasks[i].DeliveryHold = fmt.Sprintf("等待依赖子任务完成：%s", strings.Join(waiting, ", "))
			}
		}
		active, pending := false, false
		for _, t := range run.Tasks {
			if t.Status.IsActive() {
				active = true
			}
			if t.Status == orchTaskPending {
				pending = true
			}
		}
		if !active && !pending {
			finalize = true
		}
		m.mu.Unlock()
		for _, taskID := range spawnIDs {
			go func(taskID string) {
				m.executeTask(runID, taskID)
				m.wake()
			}(taskID)
		}
		if finalize {
			m.finalizeRun(runID)
			return
		}
		select {
		case <-m.notify:
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (m *orchSupervisor) mutateTask(runID uint64, taskID string, f func(*orchTask)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run, ok := m.runs[runID]; ok {
		for i := range run.Tasks {
			if run.Tasks[i].ID == taskID {
				f(&run.Tasks[i])
			}
		}
	}
}

func (m *orchSupervisor) appendLog(runID uint64, taskID string, attempt uint32, stream, text string) {
	line := orchTruncate(strings.TrimRight(text, "\r\n"), 4000)
	if line == "" {
		return
	}
	m.mutateTask(runID, taskID, func(task *orchTask) {
		task.Logs = append(task.Logs, orchTaskLogEntry{
			AtMs: orchNowMs(), Attempt: attempt, Stream: stream, Text: line,
		})
		if len(task.Logs) > orchMaxLogEntriesPerTask {
			task.Logs = append([]orchTaskLogEntry{}, task.Logs[len(task.Logs)-orchMaxLogEntriesPerTask:]...)
		}
	})
}

// executeTask 对齐 execute_task。
func (m *orchSupervisor) executeTask(runID uint64, taskID string) {
	m.mu.Lock()
	run, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return
	}
	var spec orchTaskSpec
	found := false
	for _, t := range run.Tasks {
		if t.ID == taskID {
			spec = orchTaskSpec{
				RunID: runID, RunDir: run.RunDir, Goal: run.Goal, ProjectDir: run.ProjectDir,
				GitRoot: run.GitRoot, IsGit: run.IsGit, BaseCommit: run.BaseCommit,
				PermissionMode: run.PermissionMode, Task: t,
			}
			found = true
		}
	}
	m.mu.Unlock()
	if !found {
		return
	}
	started := orchNowMs()
	m.mutateTask(runID, taskID, func(task *orchTask) {
		task.Status = orchTaskRunning
		task.Attempts++
		task.StartedAtMs = &started
		task.FinishedAtMs = nil
		task.DurationMs = nil
		task.Error = nil
		task.AttemptHistory = append(task.AttemptHistory, orchAttemptRecord{
			Attempt: task.Attempts, StartedAtMs: started, Status: "running",
		})
		expert := ""
		if task.ExpertName != nil {
			expert = fmt.Sprintf("；负责专家：%s", *task.ExpertName)
		}
		task.Logs = append(task.Logs, orchTaskLogEntry{
			AtMs: started, Attempt: task.Attempts, Stream: "system",
			Text: fmt.Sprintf("派发到 %s（%s）%s", task.Assignee.Name, task.Assignee.TargetID, expert),
		})
	})
	status := orchTaskRunning
	m.emit(runID, &taskID, &status, fmt.Sprintf("子任务开始运行：%s", spec.Task.Title))

	var outcome orchTaskOutcome
	var err error
	if m.executor != nil {
		outcome, err = m.executor(context.Background(), spec)
	} else {
		outcome, err = m.runTask(context.Background(), spec)
	}
	finished := orchNowMs()
	duration := finished - started
	if finished < started {
		duration = 0
	}
	if err == nil {
		m.mutateTask(runID, taskID, func(task *orchTask) {
			task.Status = orchTaskDone
			task.FinishedAtMs = &finished
			task.DurationMs = &duration
			task.Output = outcome.Output
			task.ChangedFiles = outcome.ChangedFiles
			task.DiffSummary = outcome.DiffSummary
			task.Error = nil
			if n := len(task.AttemptHistory); n > 0 {
				task.AttemptHistory[n-1].FinishedAtMs = &finished
				task.AttemptHistory[n-1].Status = "done"
			}
			task.Logs = append(task.Logs, orchTaskLogEntry{
				AtMs: finished, Attempt: task.Attempts, Stream: "system",
				Text: fmt.Sprintf("子任务完成，耗时 %.1fs，改动 %d 个文件", float64(duration)/1000.0, len(task.ChangedFiles)),
			})
		})
		done := orchTaskDone
		m.emit(runID, &taskID, &done, fmt.Sprintf("子任务完成：%s", spec.Task.Title))
		return
	}
	message := orchSanitizeError(err.Error())
	m.mutateTask(runID, taskID, func(task *orchTask) {
		task.Status = orchTaskFailed
		task.FinishedAtMs = &finished
		task.DurationMs = &duration
		task.Error = &message
		if n := len(task.AttemptHistory); n > 0 {
			task.AttemptHistory[n-1].FinishedAtMs = &finished
			task.AttemptHistory[n-1].Status = "failed"
			task.AttemptHistory[n-1].Error = &message
		}
		task.Logs = append(task.Logs, orchTaskLogEntry{
			AtMs: finished, Attempt: task.Attempts, Stream: "system",
			Text: fmt.Sprintf("子任务失败：%s", message),
		})
	})
	failed := orchTaskFailed
	m.emit(runID, &taskID, &failed, fmt.Sprintf("子任务失败：%s", spec.Task.Title))
}

// runTask 对齐 run_task：可用性校验 → 隔离工作区 → CLI/model 执行 → 改动收集。
func (m *orchSupervisor) runTask(ctx context.Context, spec orchTaskSpec) (orchTaskOutcome, error) {
	assignee := spec.Task.Assignee
	if !assignee.Available {
		status := assignee.Status
		if status == "" {
			status = "未探测到可用性"
		}
		return orchTaskOutcome{}, fmt.Errorf("指派不可用：%s（%s）。请改派到可用智能体/模型。", assignee.Name, status)
	}
	run := orchRun{
		ID: spec.RunID, Goal: spec.Goal, ProjectDir: spec.ProjectDir, GitRoot: spec.GitRoot,
		IsGit: spec.IsGit, BaseCommit: spec.BaseCommit, RunDir: spec.RunDir,
		PermissionMode: spec.PermissionMode,
	}
	task := spec.Task
	workdir, err := orchPrepareWorkspace(ctx, &run, &task, func(text string) {
		m.appendLog(spec.RunID, spec.Task.ID, spec.Task.Attempts, "system", text)
	})
	if err != nil {
		return orchTaskOutcome{}, err
	}
	m.mutateTask(spec.RunID, spec.Task.ID, func(t *orchTask) {
		t.WorktreePath = task.WorktreePath
		t.Branch = task.Branch
	})
	prompt := orchBuildTaskPrompt(spec, workdir)
	var output string
	if assignee.IsModel() {
		output, err = m.runModelAgent(ctx, spec, workdir, prompt)
	} else {
		output, err = m.runCLIAgent(ctx, spec, workdir, prompt)
	}
	if err != nil {
		return orchTaskOutcome{}, err
	}
	startedAt := orchNowMs()
	if spec.Task.StartedAtMs != nil {
		startedAt = *spec.Task.StartedAtMs
	}
	changed, diff := orchCollectChanges(ctx, &run, &task, workdir, startedAt)
	if changed == nil {
		changed = []string{}
	}
	return orchTaskOutcome{Output: output, ChangedFiles: changed, DiffSummary: diff}, nil
}

// finalizeRun 对齐 finalize_run + 汇总报告生成。
func (m *orchSupervisor) finalizeRun(runID uint64) {
	snapshot, err := m.getRun(runID)
	if err != nil {
		return
	}
	allDone, anyChanged, anyNotDone := true, false, false
	for _, t := range snapshot.Tasks {
		if t.Status != orchTaskDone {
			allDone = false
			anyNotDone = true
		}
		if len(t.ChangedFiles) > 0 {
			anyChanged = true
		}
	}
	var merged orchMergeOutcome
	if snapshot.IsGit && allDone && anyChanged {
		merged = orchMergeWorktrees(context.Background(), &snapshot, func(taskID, text string) {
			attempt := uint32(0)
			for _, t := range snapshot.Tasks {
				if t.ID == taskID {
					attempt = t.Attempts
				}
			}
			m.appendLog(runID, taskID, attempt, "system", text)
		})
	} else {
		note := "目标不是 git 仓库，各子任务产物保留在独立子目录"
		if snapshot.IsGit {
			if anyNotDone {
				note = "存在失败或阻塞子任务，未合并到主工作区"
			} else {
				note = "没有文件改动，无需合并"
			}
		}
		merged = orchMergeOutcome{Merged: false, Note: note}
	}
	if merged.Conflicts == nil {
		merged.Conflicts = []string{}
	}
	finished := orchNowMs()
	started := snapshot.CreatedAtMs
	if snapshot.StartedAtMs != nil {
		started = *snapshot.StartedAtMs
	}
	var durationMs uint64
	if finished > started {
		durationMs = finished - started
	}
	var succeeded, failed, blocked int
	mergedFileSet := map[string]bool{}
	for _, t := range snapshot.Tasks {
		switch t.Status {
		case orchTaskDone:
			succeeded++
			for _, f := range t.ChangedFiles {
				mergedFileSet[f] = true
			}
		case orchTaskFailed:
			failed++
		case orchTaskBlocked:
			blocked++
		}
	}
	mergedFiles := make([]string, 0, len(mergedFileSet))
	for f := range mergedFileSet {
		mergedFiles = append(mergedFiles, f)
	}
	sort.Strings(mergedFiles)
	summaries := make([]orchTaskSummary, 0, len(snapshot.Tasks))
	for _, t := range snapshot.Tasks {
		assignee := t.Assignee.Name
		if t.Assignee.Model != nil {
			channel := ""
			if t.Assignee.ChannelID != nil {
				channel = *t.Assignee.ChannelID
			}
			assignee = fmt.Sprintf("%s（%s / %s）", t.Assignee.Name, channel, *t.Assignee.Model)
		}
		expert := "未指派专家"
		if t.ExpertName != nil {
			id := ""
			if t.ExpertID != nil {
				id = *t.ExpertID
			}
			expert = fmt.Sprintf("%s（%s）", *t.ExpertName, id)
		}
		changed := t.ChangedFiles
		if changed == nil {
			changed = []string{}
		}
		summaries = append(summaries, orchTaskSummary{
			ID: t.ID, Title: t.Title, Status: t.Status.Label(), Assignee: assignee,
			Expert: expert, Attempts: t.Attempts, StartedAtMs: t.StartedAtMs,
			FinishedAtMs: t.FinishedAtMs, DurationMs: t.DurationMs, ChangedFiles: changed,
			DiffSummary: t.DiffSummary, OutputExcerpt: orchTruncate(strings.TrimSpace(t.Output), 1200),
			Error: t.Error, DeliveryHold: t.DeliveryHold,
		})
	}
	var report strings.Builder
	fmt.Fprintf(&report, "编排汇总：%s\n", snapshot.Goal)
	stateText := "完成"
	if failed > 0 || blocked > 0 {
		stateText = "部分失败"
	}
	fmt.Fprintf(&report, "状态：%s（成功 %d / 失败 %d / 阻塞 %d），总耗时 %.1fs\n",
		stateText, succeeded, failed, blocked, float64(durationMs)/1000.0)
	modeText, wtText := "非 git 独立子目录", "降级"
	if snapshot.IsGit {
		modeText, wtText = "git worktree 隔离", "已启用"
	}
	fmt.Fprintf(&report, "总控：%s / %s；模式：%s；worktree：%s\n",
		snapshot.Planner.ChannelID, snapshot.Planner.Model, modeText, wtText)
	for _, t := range summaries {
		var dur uint64
		if t.DurationMs != nil {
			dur = *t.DurationMs
		}
		fmt.Fprintf(&report, "- %s [%s] %s ｜ 智能体：%s ｜ 专家：%s ｜ 尝试 %d 次 ｜ 耗时 %.1fs\n",
			t.ID, t.Status, t.Title, t.Assignee, t.Expert, t.Attempts, float64(dur)/1000.0)
		if len(t.ChangedFiles) > 0 {
			fmt.Fprintf(&report, "  改动文件：%s\n", strings.Join(t.ChangedFiles, ", "))
		}
		if strings.TrimSpace(t.DiffSummary) != "" {
			lines := strings.Split(t.DiffSummary, "\n")
			if len(lines) > 8 {
				lines = lines[:8]
			}
			for _, line := range lines {
				fmt.Fprintf(&report, "  %s\n", line)
			}
		}
		if t.Error != nil {
			fmt.Fprintf(&report, "  错误：%s\n", *t.Error)
		}
		if t.DeliveryHold != "" {
			fmt.Fprintf(&report, "  投递挂起：%s\n", t.DeliveryHold)
		}
		if t.OutputExcerpt != "" {
			fmt.Fprintf(&report, "  产出：%s\n", strings.ReplaceAll(t.OutputExcerpt, "\n", " "))
		}
	}
	if len(mergedFiles) > 0 {
		fmt.Fprintf(&report, "合并文件汇总：%s\n", strings.Join(mergedFiles, ", "))
	}
	if len(merged.Conflicts) > 0 {
		fmt.Fprintf(&report, "合并冲突文件：%s\n", strings.Join(merged.Conflicts, ", "))
	}
	if merged.Note != "" {
		fmt.Fprintf(&report, "合并说明：%s\n", merged.Note)
	}
	summary := &orchRunSummary{
		Total: len(snapshot.Tasks), Succeeded: succeeded, Failed: failed, Blocked: blocked,
		DurationMs: durationMs, Merged: merged.Merged, MergeConflicts: merged.Conflicts,
		MergedFiles: mergedFiles, Note: merged.Note, Tasks: summaries, Report: report.String(),
	}
	state := "done"
	if failed > 0 || blocked > 0 {
		state = "failed"
	}
	m.mu.Lock()
	if run, ok := m.runs[runID]; ok {
		run.State = state
		run.FinishedAtMs = &finished
		run.Summary = summary
	}
	m.mu.Unlock()
	label := "已完成"
	if state == "failed" {
		label = "失败"
	}
	m.emit(runID, nil, nil, "编排运行"+label)
}

// orchUnblockDependentTasks 对齐 unblock_dependent_tasks（全部后代）。
func orchUnblockDependentTasks(run *orchRun, root string) {
	unblocked := map[string]bool{root: true}
	for {
		var next []string
		for _, task := range run.Tasks {
			if task.Status != orchTaskBlocked {
				continue
			}
			for _, dep := range task.Dependencies {
				if unblocked[dep] {
					next = append(next, task.ID)
					break
				}
			}
		}
		if len(next) == 0 {
			return
		}
		for _, id := range next {
			for i := range run.Tasks {
				if run.Tasks[i].ID == id {
					run.Tasks[i].Status = orchTaskPending
					run.Tasks[i].Error = nil
					run.Tasks[i].DeliveryHold = ""
					run.Tasks[i].FinishedAtMs = nil
					run.Tasks[i].DurationMs = nil
					unblocked[id] = true
				}
			}
		}
	}
}

// orchBuildTaskPrompt 对齐 build_task_prompt。
func orchBuildTaskPrompt(spec orchTaskSpec, workdir string) string {
	task := spec.Task
	var b strings.Builder
	b.WriteString("你是研伴多智能体编排器派发的子任务执行者。请只处理当前子任务，不要处理其他子任务。\n\n")
	if task.ExpertPrompt != "" {
		b.WriteString(task.ExpertPrompt)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "【共同目标】%s\n", spec.Goal)
	fmt.Fprintf(&b, "【子任务】%s（%s）\n", task.Title, task.ID)
	fmt.Fprintf(&b, "【说明】%s\n", task.Instruction)
	acceptance := strings.TrimSpace(task.Acceptance)
	if acceptance == "" {
		acceptance = "按说明完成并提供可核对结果"
	}
	fmt.Fprintf(&b, "【验收标准】%s\n", acceptance)
	fmt.Fprintf(&b, "【工作目录】%s\n", workdir)
	b.WriteString("【工作约束】只能修改工作目录内的文件；不得访问或修改工作目录外的文件；完成后简要说明实际改动、验证方式和遗留问题。不得声称执行过未执行的操作。\n")
	return b.String()
}

func orchTruncate(text string, maxChars int) string {
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	return string(runes[:maxChars]) + "…"
}

// orchSanitizeSummaryLine 对齐 local_agent::sanitize_summary。
func orchSanitizeSummaryLine(text string) string {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			first = strings.TrimSpace(line)
			break
		}
	}
	var cleaned, token strings.Builder
	flush := func() {
		t := token.String()
		mask := len(t) >= 20
		if mask {
			for _, ch := range t {
				if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
					mask = false
					break
				}
			}
		}
		if mask {
			cleaned.WriteString("<masked>")
		} else {
			cleaned.WriteString(t)
		}
		token.Reset()
	}
	count := 0
	for _, ch := range first {
		if count >= 300 {
			break
		}
		count++
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '$' || ch == '=' {
			flush()
			cleaned.WriteRune(ch)
		} else if ch >= 0x20 && ch != 0x7f {
			token.WriteRune(ch)
		}
	}
	flush()
	runes := []rune(cleaned.String())
	if len(runes) > 180 {
		runes = runes[:180]
	}
	return string(runes)
}

// orchSanitizeError 对齐 sanitize_error。
func orchSanitizeError(text string) string {
	var cleaned strings.Builder
	lines := strings.Split(text, "\n")
	if len(lines) > 12 {
		lines = lines[:12]
	}
	for _, line := range lines {
		line = orchSanitizeSummaryLine(line)
		if line != "" {
			cleaned.WriteString(strings.TrimSpace(line))
			cleaned.WriteByte(' ')
		}
	}
	out := strings.TrimSpace(cleaned.String())
	if out == "" {
		return "未知错误"
	}
	return orchTruncate(out, 900)
}

// orchPermissionModeKey 对齐 permission_mode_key：Go 三档映射回
// Rust 四档键（allow_all→full_access，ask→supervised，readonly→supervised），
// Rust 键原样透传，checkpoint 跨版可读。
func orchPermissionModeKey(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case permAllowAll, "full_access", "fullaccess", "full", "auto":
		if strings.ToLower(strings.TrimSpace(mode)) == "auto" {
			return "auto"
		}
		return "full_access"
	case "accept_edits", "acceptedits":
		return "accept_edits"
	default:
		return "supervised"
	}
}
