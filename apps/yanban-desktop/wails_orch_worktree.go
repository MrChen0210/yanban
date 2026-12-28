package main

// Go 重写 crates/yanban-core/src/orchestration.rs 的 worktree 隔离层
// （B 类：orchestration worktree）。移植范围：
//   - 数据模型 JSON 形状与 serde 一致（checkpoint.json 可互读，
//     expert_prompt/handle/env 不落盘，与 Rust serde(skip) 一致）；
//   - 计划校验（validate_plan/detect_cycle）、指派解析（resolve_assignee）；
//   - git 探测与脏工作区拒绝、per-task worktree 创建
//     （分支 yanban/run<id>-<task>-<pid>）、非 git 独立子目录复制；
//   - setup 脚本只检测显形不执行、git 调用统一禁用仓库 hooks；
//   - 改动收集（collect_changes）、worktree 合并（commit + merge
//     --no-ff、冲突列文件并 abort、主工作区脏则不合并）；
//   - checkpoint 落盘/恢复（中断任务回 Pending）。
// 未移植（如实列剩余）：supervisor 调度循环、CLI/model agent 执行、
// 专家选择（select_expert）、汇总报告生成——现有 delegation/
// project_bots 覆盖派活层，装配时以本文件为隔离层接入。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const orchMaxTasksPerRun = 16
const orchMaxLogEntriesPerTask = 2000
const orchDefaultTaskTimeoutSecs = 900

type orchDispatchTarget struct {
	ID               string            `json:"id"`
	Kind             string            `json:"kind"`
	Name             string            `json:"name"`
	Available        bool              `json:"available"`
	Status           string            `json:"status"`
	Detail           string            `json:"detail"`
	Executable       *string           `json:"executable"`
	ChannelID        *string           `json:"channel_id"`
	Model            *string           `json:"model"`
	ReasoningEffort  *string           `json:"reasoning_effort"`
	ProviderOverride *string           `json:"provider_override"`
	Env              map[string]string `json:"-"`
}

type orchPlannedTask struct {
	ID           string
	Title        string
	Instruction  string
	Acceptance   string
	Dependencies []string
	Assignee     string
	ExpertHint   string
}

type orchPlannerInfo struct {
	ChannelID string `json:"channel_id"`
	Model     string `json:"model"`
	Provider  string `json:"provider"`
}

type orchAssignee struct {
	TargetID         string            `json:"target_id"`
	Kind             string            `json:"kind"`
	Name             string            `json:"name"`
	Executable       *string           `json:"executable"`
	ChannelID        *string           `json:"channel_id"`
	Model            *string           `json:"model"`
	ReasoningEffort  *string           `json:"reasoning_effort"`
	ProviderOverride *string           `json:"provider_override"`
	Available        bool              `json:"available"`
	Status           string            `json:"status"`
	Env              map[string]string `json:"-"`
}

func orchAssigneeFromTarget(t orchDispatchTarget) orchAssignee {
	return orchAssignee{
		TargetID: t.ID, Kind: t.Kind, Name: t.Name,
		Executable: t.Executable, ChannelID: t.ChannelID, Model: t.Model,
		ReasoningEffort: t.ReasoningEffort, ProviderOverride: t.ProviderOverride,
		Available: t.Available, Status: t.Status, Env: t.Env,
	}
}

func (a orchAssignee) IsModel() bool { return a.Kind == "model" }

type orchTaskLogEntry struct {
	AtMs    uint64 `json:"at_ms"`
	Attempt uint32 `json:"attempt"`
	Stream  string `json:"stream"`
	Text    string `json:"text"`
}

type orchAttemptRecord struct {
	Attempt      uint32  `json:"attempt"`
	StartedAtMs  uint64  `json:"started_at_ms"`
	FinishedAtMs *uint64 `json:"finished_at_ms"`
	Status       string  `json:"status"`
	Error        *string `json:"error"`
}

// orchTaskStatus 取值与 Rust TaskStatus serde snake_case 一致。
type orchTaskStatus string

const (
	orchTaskPending     orchTaskStatus = "pending"
	orchTaskDispatching orchTaskStatus = "dispatching"
	orchTaskRunning     orchTaskStatus = "running"
	orchTaskRetrying    orchTaskStatus = "retrying"
	orchTaskDone        orchTaskStatus = "done"
	orchTaskFailed      orchTaskStatus = "failed"
	orchTaskBlocked     orchTaskStatus = "blocked"
)

func (s orchTaskStatus) Label() string {
	switch s {
	case orchTaskPending:
		return "待派发"
	case orchTaskDispatching:
		return "派发中"
	case orchTaskRunning:
		return "运行中"
	case orchTaskRetrying:
		return "重试中"
	case orchTaskDone:
		return "完成"
	case orchTaskFailed:
		return "失败"
	case orchTaskBlocked:
		return "已阻塞"
	}
	return string(s)
}

func (s orchTaskStatus) IsActive() bool {
	return s == orchTaskDispatching || s == orchTaskRunning || s == orchTaskRetrying
}

func (s orchTaskStatus) IsTerminal() bool {
	return s == orchTaskDone || s == orchTaskFailed || s == orchTaskBlocked
}

type orchTask struct {
	ID               string              `json:"id"`
	Title            string              `json:"title"`
	Instruction      string              `json:"instruction"`
	Acceptance       string              `json:"acceptance"`
	Dependencies     []string            `json:"dependencies"`
	Assignee         orchAssignee        `json:"assignee"`
	ExpertHint       string              `json:"expert_hint"`
	ExpertID         *string             `json:"expert_id"`
	ExpertName       *string             `json:"expert_name"`
	ExpertDepartment *string             `json:"expert_department"`
	ExpertPrompt     string              `json:"-"`
	Status           orchTaskStatus      `json:"status"`
	Attempts         uint32              `json:"attempts"`
	WorktreePath     *string             `json:"worktree_path"`
	Branch           *string             `json:"branch"`
	PID              *uint32             `json:"pid"`
	Handle           *string             `json:"-"`
	StartedAtMs      *uint64             `json:"started_at_ms"`
	FinishedAtMs     *uint64             `json:"finished_at_ms"`
	DurationMs       *uint64             `json:"duration_ms"`
	Output           string              `json:"output"`
	Error            *string             `json:"error"`
	DeliveryHold     string              `json:"delivery_hold"`
	ChangedFiles     []string            `json:"changed_files"`
	DiffSummary      string              `json:"diff_summary"`
	Logs             []orchTaskLogEntry  `json:"logs"`
	AttemptHistory   []orchAttemptRecord `json:"attempt_history"`
}

func orchNewTask(planned orchPlannedTask, assignee orchAssignee) orchTask {
	deps := planned.Dependencies
	if deps == nil {
		deps = []string{}
	}
	return orchTask{
		ID: planned.ID, Title: planned.Title, Instruction: planned.Instruction,
		Acceptance: planned.Acceptance, Dependencies: deps, Assignee: assignee,
		ExpertHint: planned.ExpertHint, Status: orchTaskPending,
		ChangedFiles: []string{}, Logs: []orchTaskLogEntry{},
		AttemptHistory: []orchAttemptRecord{},
	}
}

type orchTaskSummary struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Status        string   `json:"status"`
	Assignee      string   `json:"assignee"`
	Expert        string   `json:"expert"`
	Attempts      uint32   `json:"attempts"`
	StartedAtMs   *uint64  `json:"started_at_ms"`
	FinishedAtMs  *uint64  `json:"finished_at_ms"`
	DurationMs    *uint64  `json:"duration_ms"`
	ChangedFiles  []string `json:"changed_files"`
	DiffSummary   string   `json:"diff_summary"`
	OutputExcerpt string   `json:"output_excerpt"`
	Error         *string  `json:"error"`
	DeliveryHold  string   `json:"delivery_hold"`
}

type orchRunSummary struct {
	Total          int               `json:"total"`
	Succeeded      int               `json:"succeeded"`
	Failed         int               `json:"failed"`
	Blocked        int               `json:"blocked"`
	DurationMs     uint64            `json:"duration_ms"`
	Merged         bool              `json:"merged"`
	MergeConflicts []string          `json:"merge_conflicts"`
	MergedFiles    []string          `json:"merged_files"`
	Note           string            `json:"note"`
	Tasks          []orchTaskSummary `json:"tasks"`
	Report         string            `json:"report"`
}

type orchRun struct {
	ID             uint64          `json:"id"`
	Goal           string          `json:"goal"`
	ProjectDir     string          `json:"project_dir"`
	GitRoot        *string         `json:"git_root"`
	IsGit          bool            `json:"is_git"`
	BaseCommit     *string         `json:"base_commit"`
	State          string          `json:"state"` // running|done|failed
	CreatedAtMs    uint64          `json:"created_at_ms"`
	StartedAtMs    *uint64         `json:"started_at_ms"`
	FinishedAtMs   *uint64         `json:"finished_at_ms"`
	Planner        orchPlannerInfo `json:"planner"`
	PermissionMode string          `json:"permission_mode"`
	Tasks          []orchTask      `json:"tasks"`
	Summary        *orchRunSummary `json:"summary"`
	Error          *string         `json:"error"`
	RunDir         string          `json:"-"`
}

// orchValidatePlan 对齐 validate_plan + detect_cycle。
func orchValidatePlan(tasks []orchPlannedTask) error {
	if len(tasks) == 0 {
		return errors.New("总控模型没有拆解出任何子任务")
	}
	if len(tasks) > orchMaxTasksPerRun {
		return fmt.Errorf("子任务数量 %d 超过上限 %d", len(tasks), orchMaxTasksPerRun)
	}
	ids := map[string]bool{}
	for _, task := range tasks {
		id := strings.TrimSpace(task.ID)
		valid := id != "" && len(id) <= 64
		for i := 0; i < len(id) && valid; i++ {
			c := id[i]
			valid = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		}
		if !valid {
			return fmt.Errorf("子任务 id 无效：%s", task.ID)
		}
		if ids[id] {
			return fmt.Errorf("子任务 id 重复：%s", id)
		}
		ids[id] = true
		if strings.TrimSpace(task.Title) == "" || len(task.Title) > 300 {
			return fmt.Errorf("子任务 %s 标题为空或过长", id)
		}
		if strings.TrimSpace(task.Instruction) == "" || len(task.Instruction) > 16*1024 {
			return fmt.Errorf("子任务 %s 说明为空或超过 16 KiB", id)
		}
	}
	for _, task := range tasks {
		for _, dep := range task.Dependencies {
			if !ids[dep] {
				return fmt.Errorf("子任务 %s 依赖了不存在的任务 %s", task.ID, dep)
			}
			if dep == task.ID {
				return fmt.Errorf("子任务 %s 不能依赖自身", task.ID)
			}
		}
	}
	state := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("子任务依赖存在环：%s", id)
		case 2:
			return nil
		}
		state[id] = 1
		for _, task := range tasks {
			if task.ID == id {
				for _, dep := range task.Dependencies {
					if err := visit(dep); err != nil {
						return err
					}
				}
			}
		}
		state[id] = 2
		return nil
	}
	for _, task := range tasks {
		if err := visit(task.ID); err != nil {
			return err
		}
	}
	return nil
}

// orchResolveAssignee 对齐 resolve_assignee。
func orchResolveAssignee(raw string, targets []orchDispatchTarget) orchAssignee {
	raw = strings.TrimSpace(raw)
	for _, t := range targets {
		if t.ID == raw {
			return orchAssigneeFromTarget(t)
		}
	}
	lower := strings.ToLower(raw)
	for _, t := range targets {
		if t.Kind == lower || strings.ToLower(t.ID) == lower {
			return orchAssigneeFromTarget(t)
		}
	}
	if lower == "" || lower == "auto" || strings.Contains(lower, "model") || strings.Contains(lower, "内置") {
		for _, t := range targets {
			if t.Kind == "model" && t.Available {
				return orchAssigneeFromTarget(t)
			}
		}
	}
	kind, name := raw, raw
	if raw == "" {
		kind, name = "unknown", "未指派"
	}
	return orchAssignee{
		TargetID: raw, Kind: kind, Name: name,
		Available: false, Status: "未找到该智能体/模型",
	}
}

// --- git 层（hooks 统一禁用） ---

func orchNoHooksArgs(args []string) []string {
	dir := filepath.Join(os.TempDir(), "yanban-no-hooks")
	_ = os.MkdirAll(dir, 0o700)
	out := []string{"-c", "core.hooksPath=" + dir}
	return append(out, args...)
}

func orchRunGit(ctx context.Context, cwd string, args ...string) (string, error) {
	cmd := hiddenCommand(ctx, "git", orchNoHooksArgs(args)...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return "", errors.New("无法启动 git")
		}
		stderr := string(exitErr.Stderr)
		first := strings.TrimSpace(strings.SplitN(stderr, "\n", 2)[0])
		return "", fmt.Errorf("git %s 失败：%s", strings.Join(args, " "), first)
	}
	return string(out), nil
}

func orchRunGitStatus(ctx context.Context, cwd string, args ...string) (string, error) {
	cmd := hiddenCommand(ctx, "git", orchNoHooksArgs(args)...)
	cmd.Dir = cwd
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", errors.New(string(out))
	}
	return string(out), nil
}

// orchProbeProject 对齐 create_run 的项目探测：git 根、脏工作区拒绝、
// HEAD 基线。非 git 返回 isGit=false。
func orchProbeProject(ctx context.Context, projectDir string) (gitRoot *string, isGit bool, baseCommit *string, err error) {
	rootText, gitErr := orchRunGit(ctx, projectDir, "rev-parse", "--show-toplevel")
	if gitErr != nil || strings.TrimSpace(rootText) == "" {
		return nil, false, nil, nil
	}
	root := strings.TrimSpace(rootText)
	status, err := orchRunGit(ctx, root, "status", "--porcelain")
	if err != nil {
		return nil, false, nil, err
	}
	if strings.TrimSpace(status) != "" {
		return nil, false, nil, errors.New("项目工作区存在未提交改动。为保证 worktree 隔离和合并安全，请先提交或清理后再开始编排。")
	}
	base, err := orchRunGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return nil, false, nil, errors.New("无法读取仓库 HEAD；编排至少需要一个提交")
	}
	base = strings.TrimSpace(base)
	return &root, true, &base, nil
}

// orchDetectSetupScripts 对齐 detect_worktree_setup_scripts：
// 只检测显形，永不自动执行。
func orchDetectSetupScripts(workdir string) []string {
	candidates := []string{
		".yanban/setup.ps1", ".yanban/setup.sh", ".yanban/setup.bat",
		".orca/setup.ps1", ".orca/setup.sh",
		"setup.ps1", "setup.sh", ".worktree-setup.ps1", ".worktree-setup.sh",
	}
	var found []string
	for _, rel := range candidates {
		if info, err := os.Stat(filepath.Join(workdir, filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
			found = append(found, rel)
		}
	}
	return found
}

func orchSafeTaskID(id string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, id)
}

// orchPrepareWorkspace 对齐 prepare_workspace：git 建 worktree+分支，
// 非 git 复制独立子目录。log 回调收系统日志行。
func orchPrepareWorkspace(ctx context.Context, run *orchRun, task *orchTask, log func(string)) (string, error) {
	safeID := orchSafeTaskID(task.ID)
	workdir := filepath.Join(run.RunDir, "wt-"+safeID)
	if run.IsGit {
		if run.GitRoot == nil {
			return "", errors.New("git 根目录缺失")
		}
		root := *run.GitRoot
		_, _ = orchRunGit(ctx, root, "worktree", "remove", "--force", workdir)
		_ = os.RemoveAll(workdir)
		branch := fmt.Sprintf("yanban/run%d-%s-%d", run.ID, safeID, os.Getpid())
		_, _ = orchRunGit(ctx, root, "branch", "-D", branch)
		base := "HEAD"
		if run.BaseCommit != nil {
			base = *run.BaseCommit
		}
		output, err := orchRunGit(ctx, root, "worktree", "add", "-b", branch, workdir, base)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(output) != "" && log != nil {
			log(strings.TrimSpace(output))
		}
		task.WorktreePath = &workdir
		task.Branch = &branch
	} else {
		if _, err := os.Stat(workdir); err == nil {
			if err := os.RemoveAll(workdir); err != nil {
				return "", errors.New("无法清理旧任务目录")
			}
		}
		if err := orchCopyDirectory(run.ProjectDir, workdir); err != nil {
			return "", err
		}
		task.WorktreePath = &workdir
		task.Branch = nil
		if log != nil {
			log("目标不是 git 仓库，已降级为独立子目录")
		}
	}
	if log != nil {
		log("工作目录：" + workdir)
		for _, setup := range orchDetectSetupScripts(workdir) {
			log(fmt.Sprintf("检测到仓库 setup 脚本 %s，未获信任确认，不自动执行", setup))
		}
	}
	return workdir, nil
}

func orchCopyDirectory(from, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return errors.New("无法创建独立子目录")
	}
	count := 0
	var copyDir func(from, to string) error
	copyDir = func(from, to string) error {
		if count > 20_000 {
			return errors.New("项目文件过多，无法降级复制到独立子目录")
		}
		entries, err := os.ReadDir(from)
		if err != nil {
			return errors.New("读取项目目录失败")
		}
		for _, entry := range entries {
			if entry.Name() == ".git" {
				continue
			}
			source := filepath.Join(from, entry.Name())
			target := filepath.Join(to, entry.Name())
			info, err := entry.Info()
			if err != nil {
				return errors.New("读取项目文件元数据失败")
			}
			if info.IsDir() {
				if err := os.MkdirAll(target, 0o700); err != nil {
					return errors.New("创建子目录失败")
				}
				if err := copyDir(source, target); err != nil {
					return err
				}
			} else if info.Mode().IsRegular() {
				data, err := os.ReadFile(source)
				if err != nil {
					return errors.New("复制项目文件失败")
				}
				if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
					return errors.New("复制项目文件失败")
				}
				count++
			}
		}
		return nil
	}
	return copyDir(from, to)
}

// orchCollectChanges 对齐 collect_changes。
func orchCollectChanges(ctx context.Context, run *orchRun, task *orchTask, workdir string, startedAtMs uint64) ([]string, string) {
	if run.IsGit {
		fileSet := map[string]bool{}
		if status, err := orchRunGit(ctx, workdir, "status", "--porcelain"); err == nil {
			for _, line := range strings.Split(status, "\n") {
				if len(line) < 4 {
					continue
				}
				path := strings.TrimSpace(line[3:])
				if parts := strings.Split(path, " -> "); len(parts) > 0 {
					path = strings.TrimSpace(parts[len(parts)-1])
				}
				path = strings.Trim(path, "\"")
				if path != "" {
					fileSet[path] = true
				}
			}
		}
		files := make([]string, 0, len(fileSet))
		for f := range fileSet {
			files = append(files, f)
		}
		sort.Strings(files)
		var diff strings.Builder
		if run.BaseCommit != nil {
			if text, err := orchRunGit(ctx, workdir, "diff", "--stat", *run.BaseCommit); err == nil {
				diff.WriteString(strings.TrimSpace(text))
			}
		}
		if diff.Len() > 0 {
			diff.WriteString("\n")
		}
		for _, file := range files {
			if info, err := os.Stat(filepath.Join(workdir, filepath.FromSlash(file))); err == nil {
				fmt.Fprintf(&diff, "%s: %d 字节\n", file, info.Size())
			}
		}
		return files, strings.TrimSpace(diff.String())
	}
	var files []string
	orchCollectFilesNewer(workdir, workdir, startedAtMs, &files, 0)
	sort.Strings(files)
	lines := make([]string, 0, len(files))
	for _, f := range files {
		lines = append(lines, f+"（独立子目录）")
	}
	return files, strings.Join(lines, "\n")
}

func orchCollectFilesNewer(root, dir string, startedAtMs uint64, out *[]string, depth int) {
	if depth > 24 || len(*out) > 5000 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.IsDir() {
			orchCollectFilesNewer(root, path, startedAtMs, out, depth+1)
		} else if info.Mode().IsRegular() {
			modified := uint64(info.ModTime().UnixMilli())
			floor := startedAtMs
			if floor > 2000 {
				floor -= 2000
			} else {
				floor = 0
			}
			if modified >= floor {
				if rel, err := filepath.Rel(root, path); err == nil {
					*out = append(*out, strings.ReplaceAll(rel, "\\", "/"))
				}
			}
		}
	}
}

type orchMergeOutcome struct {
	Merged    bool
	Conflicts []string
	Note      string
}

// orchMergeWorktrees 对齐 merge_worktrees。
func orchMergeWorktrees(ctx context.Context, run *orchRun, log func(taskID, text string)) orchMergeOutcome {
	if run.GitRoot == nil {
		return orchMergeOutcome{Merged: false, Note: "git 根目录缺失"}
	}
	root := *run.GitRoot
	status, _ := orchRunGit(ctx, root, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		return orchMergeOutcome{Merged: false, Note: "主工作区存在未提交改动，未自动合并（避免静默覆盖）"}
	}
	var conflicts []string
	mergedAny := false
	for i := range run.Tasks {
		task := &run.Tasks[i]
		if task.Status != orchTaskDone || len(task.ChangedFiles) == 0 {
			continue
		}
		if task.WorktreePath == nil || task.Branch == nil {
			continue
		}
		worktree, branch := *task.WorktreePath, *task.Branch
		_, _ = orchRunGit(ctx, worktree, "add", "-A")
		_, _ = orchRunGit(ctx, worktree,
			"-c", "user.name=研伴编排器", "-c", "user.email=yanban@localhost",
			"commit", "-m", fmt.Sprintf("yanban orchestration run %d task %s", run.ID, task.ID))
		_, mergeErr := orchRunGitStatus(ctx, root,
			"-c", "user.name=研伴编排器", "-c", "user.email=yanban@localhost",
			"merge", "--no-ff", "-m",
			fmt.Sprintf("yanban orchestration run %d merge %s", run.ID, task.ID),
			branch)
		if mergeErr == nil {
			mergedAny = true
			if log != nil {
				log(task.ID, fmt.Sprintf("已合并分支 %s 到主工作区", branch))
			}
			continue
		}
		if unmerged, err := orchRunGit(ctx, root, "diff", "--name-only", "--diff-filter=U"); err == nil {
			for _, line := range strings.Split(unmerged, "\n") {
				if strings.TrimSpace(line) != "" {
					conflicts = append(conflicts, strings.TrimSpace(line))
				}
			}
		}
		_, _ = orchRunGit(ctx, root, "merge", "--abort")
		break
	}
	if len(conflicts) > 0 {
		return orchMergeOutcome{Merged: mergedAny, Conflicts: conflicts, Note: "合并发生冲突，已如实列出冲突文件并中止本次合并"}
	}
	if mergedAny {
		return orchMergeOutcome{Merged: true, Note: "成功合并所有完成子任务的 worktree 改动"}
	}
	return orchMergeOutcome{Merged: false, Note: "没有可合并的改动"}
}

// orchPersistCheckpoint 对齐 persist_checkpoint（不含 task21 登记，
// 该表属 task21 B 类，未移植）。
func orchPersistCheckpoint(dataDir string, run *orchRun) error {
	dir := filepath.Join(dataDir, fmt.Sprintf("run-%08d", run.ID))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(run)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "checkpoint.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "checkpoint.json"))
}

// orchRestoreRuns 对齐 restore_runs：中断任务回 Pending。
func orchRestoreRuns(dataDir string) (map[uint64]*orchRun, uint64) {
	runs := map[uint64]*orchRun{}
	var next uint64
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return runs, next
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "run-") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dataDir, entry.Name(), "checkpoint.json"))
		if err != nil {
			continue
		}
		var run orchRun
		if json.Unmarshal(raw, &run) != nil {
			continue
		}
		run.RunDir = filepath.Join(dataDir, entry.Name())
		interrupted := false
		for i := range run.Tasks {
			task := &run.Tasks[i]
			if task.Status.IsActive() {
				task.Status = orchTaskPending
				task.PID = nil
				task.Handle = nil
				task.Logs = append(task.Logs, orchTaskLogEntry{
					AtMs: uint64(time.Now().UnixMilli()), Attempt: task.Attempts,
					Stream: "system", Text: "上次中断，已恢复到断点，等待续跑",
				})
				interrupted = true
			}
		}
		if interrupted {
			run.State = "running"
			run.FinishedAtMs = nil
			msg := "上次中断，已恢复到断点，等待续跑"
			run.Error = &msg
		}
		if run.ID > next {
			next = run.ID
		}
		runs[run.ID] = &run
	}
	return runs, next
}
