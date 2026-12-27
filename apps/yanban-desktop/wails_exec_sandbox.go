package main

// BATCH8: 专家/技能本地脚本执行沙箱。
// - 直接 exec（不经 shell 拼接命令；Windows .cmd/.bat 经 hiddenCommand 无黑窗运行）；
// - 硬超时 + 取消都会 taskkill /T /F 杀整个进程树，等待回收后再落盘结果；
// - stdout/stderr 有界捕获（默认各 64KB，记录总字节与截断标记，落盘前强制脱敏）；
// - 每次运行使用独立工作目录与产物目录，执行后扫描产物登记 path/size/sha256；
// - 同 resource 串行排队（默认）或 conflict 模式明确报 resource_conflict；无关联任务并行；
// - 运行记录落盘 sandbox-runs.json，状态/产物/错误码均可查询。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	sandboxDefaultTimeoutSeconds = 60
	sandboxMaxTimeoutSeconds     = 600
	sandboxMaxOutputBytes        = 64 << 10
	sandboxSavedTailBytes        = 8 << 10
	sandboxMaxRuns               = 200
	sandboxMaxArtifacts          = 100
	sandboxMaxArtifactBytes      = 64 << 20
	sandboxMaxTotalArtifactBytes = 128 << 20
	sandboxMaxScriptBytes        = 2 << 20
	sandboxMaxArgs               = 32
)

var (
	errSandboxTimeout          = errors.New("sandbox timeout")
	errSandboxCanceled         = errors.New("sandbox canceled")
	errSandboxResourceConflict = errors.New("sandbox resource conflict")
)

type sandboxArtifact struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	ModTimeMS int64  `json:"mod_time_ms,omitempty"`
}

type sandboxRun struct {
	ID              string   `json:"run_id"`
	Kind            string   `json:"kind"` // expert | skill | custom
	ExpertID        string   `json:"expert_id,omitempty"`
	SkillID         string   `json:"skill_id,omitempty"`
	SkillKey        string   `json:"skill_key,omitempty"`
	TaskID          string   `json:"task_id,omitempty"`
	Script          string   `json:"script"`
	ScriptPath      string   `json:"script_path,omitempty"`
	ScriptSHA256    string   `json:"script_sha256,omitempty"`
	ScriptSize      int64    `json:"script_size,omitempty"`
	Args            []string `json:"args,omitempty"`
	Resource        string   `json:"resource,omitempty"`
	ConflictMode    string   `json:"conflict_mode,omitempty"`
	TimeoutSeconds  int      `json:"timeout_seconds"`
	Status          string   `json:"status"` // queued | running | completed | failed | canceled | timeout
	ErrorCode       string   `json:"error_code,omitempty"`
	Error           string   `json:"error,omitempty"`
	ExitCode        int      `json:"exit_code"`
	Pid             int      `json:"pid,omitempty"`
	WorkDir         string   `json:"work_dir,omitempty"`
	ArtifactDir     string   `json:"artifact_dir,omitempty"`
	TempDir         string   `json:"temp_dir,omitempty"`
	StdoutTail      string   `json:"stdout_tail,omitempty"`
	StderrTail      string   `json:"stderr_tail,omitempty"`
	StdoutBytes     int64    `json:"stdout_bytes"`
	StderrBytes     int64    `json:"stderr_bytes"`
	StdoutTruncated bool     `json:"stdout_truncated"`
	StderrTruncated bool     `json:"stderr_truncated"`
	// BATCH10: Windows Job Object 资源治理状态；未成功分配 Job 时 job_degraded=true
	// 并回退 taskkill /T，绝不假称已隔离。
	JobCapability        string            `json:"job_capability,omitempty"`
	JobIsolated          bool              `json:"job_isolated"`
	JobDegraded          bool              `json:"job_degraded"`
	JobDegradeReason     string            `json:"job_degrade_reason,omitempty"`
	JobMaxProcesses      uint32            `json:"job_max_processes,omitempty"`
	JobMaxMemoryBytes    uint64            `json:"job_max_memory_bytes,omitempty"`
	JobPeakProcesses     uint32            `json:"job_peak_processes,omitempty"`
	JobPeakMemoryBytes   uint64            `json:"job_peak_memory_bytes,omitempty"`
	JobTermination       string            `json:"job_termination,omitempty"`
	RedactionBlocked     bool              `json:"redaction_blocked,omitempty"`
	Artifacts            []sandboxArtifact `json:"artifacts"`
	ArtifactsOutside     []sandboxArtifact `json:"artifacts_outside,omitempty"`
	ArtifactDirViolation bool              `json:"artifact_dir_violation,omitempty"`
	ArtifactViolations   []string          `json:"artifact_violations,omitempty"`
	CreatedAtMS          int64             `json:"created_at_ms"`
	StartedAtMS          int64             `json:"started_at_ms,omitempty"`
	FinishedAtMS         int64             `json:"finished_at_ms,omitempty"`
	DurationMS           int64             `json:"duration_ms,omitempty"`
	QueuedMS             int64             `json:"queued_ms,omitempty"`
	ResourceWaitMillis   int64             `json:"resource_wait_ms,omitempty"`
}

type sandboxLedger struct {
	Runs []sandboxRun `json:"runs"`
}

type sandboxActive struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
	runID  string
}

type sandboxRunner struct {
	root       string
	ledgerPath string
	skills     *skillInstallStore
	experts    *expertStore
	now        func() time.Time

	mu       sync.Mutex
	runs     map[string]*sandboxRun
	order    []string
	active   map[string]*sandboxActive
	resLocks map[string]chan struct{}

	maxOutput             int
	maxArtifacts          int
	maxArtifactBytes      int64
	maxTotalArtifactBytes int64
	// BATCH10: Job Object 资源上限（0 用默认：16 进程 / 512MB）；jobFactory 供测试注入降级。
	jobMaxProcesses uint32
	jobMemoryBytes  uint64
	jobFactory      func(sandboxJobLimits) (*sandboxJob, error)
}

func (r *sandboxRunner) jobLimits() sandboxJobLimits {
	r.mu.Lock()
	defer r.mu.Unlock()
	maxProc := r.jobMaxProcesses
	if maxProc == 0 {
		maxProc = sandboxDefaultJobMaxProcesses
	}
	maxMem := r.jobMemoryBytes
	if maxMem == 0 {
		maxMem = sandboxDefaultJobMaxMemoryBytes
	}
	return sandboxJobLimits{MaxProcesses: maxProc, MaxMemoryBytes: maxMem}
}

func (r *sandboxRunner) newJob(limits sandboxJobLimits) (*sandboxJob, error) {
	r.mu.Lock()
	factory := r.jobFactory
	r.mu.Unlock()
	if factory != nil {
		return factory(limits)
	}
	return newSandboxJob(limits)
}

func (r *sandboxRunner) cancelLimitValues() sandboxJobLimits { return r.jobLimits() }

func newSandboxRunner(root string, skills *skillInstallStore, experts *expertStore) *sandboxRunner {
	r := &sandboxRunner{
		root: root, ledgerPath: filepath.Join(root, "sandbox-runs.json"),
		skills: skills, experts: experts, now: time.Now,
		runs: map[string]*sandboxRun{}, active: map[string]*sandboxActive{}, resLocks: map[string]chan struct{}{},
		maxOutput: sandboxMaxOutputBytes, maxArtifacts: sandboxMaxArtifacts,
		maxArtifactBytes: sandboxMaxArtifactBytes, maxTotalArtifactBytes: sandboxMaxTotalArtifactBytes,
	}
	r.load()
	return r
}

func (r *sandboxRunner) artifactLimits() (int, int64, int64) {
	maxFiles := r.maxArtifacts
	if maxFiles <= 0 {
		maxFiles = sandboxMaxArtifacts
	}
	maxFile := r.maxArtifactBytes
	if maxFile <= 0 {
		maxFile = sandboxMaxArtifactBytes
	}
	maxTotal := r.maxTotalArtifactBytes
	if maxTotal <= 0 {
		maxTotal = sandboxMaxTotalArtifactBytes
	}
	return maxFiles, maxFile, maxTotal
}

func (r *sandboxRunner) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *sandboxRunner) load() {
	raw, exists, recovered, _, e := durableReadFile(r.ledgerPath, 16<<20, r.clock)
	if e != nil || !exists || recovered || len(raw) == 0 {
		return
	}
	var l sandboxLedger
	if json.Unmarshal(raw, &l) != nil {
		_, _ = durableBackupCorruptCopy(r.ledgerPath, r.clock)
		return
	}
	for i := range l.Runs {
		rec := l.Runs[i]
		if rec.Status == "queued" || rec.Status == "running" {
			rec.Status = "failed"
			rec.ErrorCode = "interrupted"
			rec.Error = "上次运行在进程退出前未结束，已标记为中断"
			rec.FinishedAtMS = r.clock().UnixMilli()
		}
		if rec.Artifacts == nil {
			rec.Artifacts = []sandboxArtifact{}
		}
		cp := rec
		r.runs[cp.ID] = &cp
		r.order = append(r.order, cp.ID)
	}
}

func (r *sandboxRunner) persistLocked() {
	if len(r.order) > sandboxMaxRuns {
		// 保留最近 N 条（按创建顺序裁剪最旧）。
		drop := r.order[:len(r.order)-sandboxMaxRuns]
		for _, id := range drop {
			delete(r.runs, id)
		}
		r.order = append([]string{}, r.order[len(r.order)-sandboxMaxRuns:]...)
	}
	l := sandboxLedger{Runs: make([]sandboxRun, 0, len(r.order))}
	for _, id := range r.order {
		if rec := r.runs[id]; rec != nil {
			l.Runs = append(l.Runs, *rec)
		}
	}
	raw, e := json.Marshal(l)
	if e == nil {
		if err := os.MkdirAll(filepath.Dir(r.ledgerPath), 0700); err == nil {
			_ = durableAtomicWrite(r.ledgerPath, raw, 0600)
		}
	}
}

func (r *sandboxRunner) cloneLocked(rec *sandboxRun) sandboxRun {
	cp := *rec
	cp.Args = append([]string{}, rec.Args...)
	cp.Artifacts = append([]sandboxArtifact{}, rec.Artifacts...)
	return cp
}

func sandboxNewID() string {
	var b [12]byte
	if _, e := rand.Read(b[:]); e != nil {
		return fmt.Sprintf("sb-%d", time.Now().UnixNano())
	}
	return "sb-" + hex.EncodeToString(b[:])
}

// boundedCapture keeps the first limit bytes and counts total bytes / truncation.
type boundedCapture struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	total     int64
	truncated bool
}

func (b *boundedCapture) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if b.limit <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if b.buf.Len() >= b.limit {
		b.truncated = true
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if len(p) > remain {
		b.buf.Write(p[:remain])
		b.truncated = true
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *boundedCapture) snapshot() (tail string, total int64, truncated bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if len(s) > sandboxSavedTailBytes {
		s = s[len(s)-sandboxSavedTailBytes:]
	}
	return s, b.total, b.truncated
}

func sandboxRedactForStorage(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	masked, _, e := chatRedact(s)
	if e != nil {
		return "[已拦截：隐私脱敏失败，原始输出不落盘]", true
	}
	return masked, false
}

// BATCH13: 相对路径长度上限从 300 提升到 2048，支持 Windows 长路径（绝对路径 >300 的中文嵌套路径）；
// 仍拒绝绝对路径、盘符/冒号、NUL、穿越段与清理后越界。
func sandboxSafeRel(rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimPrefix(rel, "./")
	if rel == "" || strings.HasPrefix(rel, "/") || len(rel) > 2048 || strings.ContainsRune(rel, 0) ||
		strings.Contains(rel, ":") || filepath.IsAbs(filepath.FromSlash(rel)) {
		return "", errors.New("invalid script path")
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." || seg == "." && strings.Trim(rel, "./") == "" {
			return "", errors.New("invalid script path")
		}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") || strings.HasPrefix(clean, "/") {
		return "", errors.New("invalid script path")
	}
	return clean, nil
}

func sandboxShellKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		return "cmd"
	case ".ps1":
		return "ps1"
	case ".py":
		return "py"
	default:
		return "direct"
	}
}

func (r *sandboxRunner) acquireResource(ctx context.Context, resource string) (func(), error) {
	if resource == "" {
		return func() {}, nil
	}
	for {
		r.mu.Lock()
		ch := r.resLocks[resource]
		if ch == nil {
			ch = make(chan struct{}, 1)
			r.resLocks[resource] = ch
		}
		select {
		case ch <- struct{}{}:
			r.mu.Unlock()
			return func() { <-ch }, nil
		default:
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (r *sandboxRunner) tryAcquireResource(resource string) (func(), bool) {
	if resource == "" {
		return func() {}, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := r.resLocks[resource]
	if ch == nil {
		ch = make(chan struct{}, 1)
		r.resLocks[resource] = ch
	}
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, true
	default:
		return nil, false
	}
}

func sandboxScriptFSError(e error, fallbackMsg string) error {
	switch {
	case errors.Is(e, errSandboxPathTraversal):
		return errWith("path_traversal", "脚本路径包含越界/穿越段（..、绝对路径或盘符），已拒绝")
	case errors.Is(e, errSandboxLinkEscape):
		return errWith("symlink_escape", "脚本路径经过符号链接/junction（reparse point），已拒绝")
	case errors.Is(e, os.ErrNotExist):
		return errWith("script_not_found", fallbackMsg)
	default:
		return errWith("script_not_found", fallbackMsg)
	}
}

func (r *sandboxRunner) resolveScript(req *sandboxRequest) (kind, skillID, skillKey, expertID, scriptDisplay, fullPath string, err error) {
	kind = strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		if strings.TrimSpace(req.SkillID) != "" {
			kind = "skill"
		} else if strings.TrimSpace(req.ExpertID) != "" || strings.TrimSpace(req.ID) != "" {
			kind = "expert"
		} else {
			kind = "custom"
		}
	}
	switch kind {
	case "skill":
		skillID = pickID(req.SkillID, req.ID)
		if skillID == "" {
			return "", "", "", "", "", "", errWith("invalid_args", "kind=skill 时 skill_id 必填")
		}
		if r.skills == nil {
			return "", "", "", "", "", "", errWith("skills_unavailable", "技能存储不可用")
		}
		items, e := r.skills.list()
		if e != nil {
			return "", "", "", "", "", "", errWith("skills_unavailable", "读取已安装技能失败")
		}
		var found *installedSkillInfo
		for i := range items {
			if items[i].ID == skillID || items[i].Key == skillID {
				found = &items[i]
				break
			}
		}
		if found == nil {
			return "", "", "", "", "", "", errWith("skill_not_found", "技能未安装："+skillID)
		}
		skillID, skillKey = found.ID, found.Key
		if !found.ScriptsEnabled {
			return "", "", "", "", "", "", errWith("script_disabled", "该技能脚本默认不启用；请先显式调用 set_skill_scripts_enabled 启用后再执行")
		}
		relRaw := pickID(req.Script, req.ScriptPath)
		rel, e := sandboxSafeRel(relRaw)
		if e != nil {
			return "", "", "", "", "", "", errWith("path_traversal", "技能脚本路径包含越界/穿越段（..、绝对路径或盘符），已拒绝")
		}
		allowed := false
		for _, s := range found.Scripts {
			if filepath.ToSlash(s) == rel {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", "", "", "", "", "", errWith("script_not_found", "该技能清单中没有脚本："+rel)
		}
		filesRoot := filepath.Join(r.skills.root, found.Key, "files")
		fullAbs, e := sandboxSecureRelPath(filesRoot, rel)
		if e != nil {
			return "", "", "", "", "", "", sandboxScriptFSError(e, "技能脚本文件不存在或不可执行："+rel)
		}
		info, e := os.Lstat(fullAbs)
		if e != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
			return "", "", "", "", "", "", errWith("script_not_found", "技能脚本文件不存在或不可执行："+rel)
		}
		if info.Size() > sandboxMaxScriptBytes {
			return "", "", "", "", "", "", errWith("script_too_large", "脚本文件超过 2MB 上限")
		}
		return kind, skillID, skillKey, "", "skill:" + rel, fullAbs, nil
	case "expert":
		expertID = pickID(req.ExpertID, req.ID)
		if expertID == "" {
			return "", "", "", "", "", "", errWith("invalid_args", "kind=expert 时 expert_id 必填")
		}
		if r.experts != nil {
			r.experts.mu.Lock()
			st, e := r.experts.read()
			if e == nil {
				views, _ := r.experts.catalog(st, "")
				found := false
				for _, v := range views {
					if v.ID == expertID {
						found = true
						break
					}
				}
				r.experts.mu.Unlock()
				if !found {
					return "", "", "", "", "", "", errWith("expert_not_found", "专家不存在："+expertID)
				}
			} else {
				r.experts.mu.Unlock()
			}
		}
		pathStr := pickID(req.ScriptPath, req.Script)
		if strings.TrimSpace(pathStr) == "" {
			return "", "", "", "", "", "", errWith("script_not_found", "expert 脚本需要 script_path")
		}
		full, e := sandboxSecureAbsFile(pathStr)
		if e != nil {
			return "", "", "", "", "", "", sandboxScriptFSError(e, "专家脚本不存在或不是普通文件")
		}
		info, e := os.Lstat(full)
		if e != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
			return "", "", "", "", "", "", errWith("script_not_found", "专家脚本不存在或不是普通文件")
		}
		if info.Size() > sandboxMaxScriptBytes {
			return "", "", "", "", "", "", errWith("script_too_large", "脚本文件超过 2MB 上限")
		}
		return kind, "", "", expertID, "expert:" + filepath.Base(full), full, nil
	case "custom", "script":
		pathStr := pickID(req.ScriptPath, req.Script)
		if strings.TrimSpace(pathStr) == "" {
			return "", "", "", "", "", "", errWith("script_not_found", "脚本路径不能为空")
		}
		full, e := sandboxSecureAbsFile(pathStr)
		if e != nil {
			return "", "", "", "", "", "", sandboxScriptFSError(e, "脚本不存在或不是普通文件")
		}
		info, e := os.Lstat(full)
		if e != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
			return "", "", "", "", "", "", errWith("script_not_found", "脚本不存在或不是普通文件")
		}
		if info.Size() > sandboxMaxScriptBytes {
			return "", "", "", "", "", "", errWith("script_too_large", "脚本文件超过 2MB 上限")
		}
		return kind, "", "", strings.TrimSpace(req.ExpertID), "custom:" + filepath.Base(full), full, nil
	default:
		return "", "", "", "", "", "", errWith("invalid_args", "kind 只能是 expert/skill/custom")
	}
}

func (r *sandboxRunner) buildCommand(runID, scriptPath string, args []string) (*exec.Cmd, error) {
	kind := sandboxShellKind(scriptPath)
	switch kind {
	case "cmd":
		// hiddenCommand 对 .cmd/.bat 走 cmd.exe /d /c 并设置 CREATE_NO_WINDOW + HideWindow。
		return hiddenCommand(context.Background(), scriptPath, args...), nil
	case "ps1":
		all := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath}, args...)
		return hiddenCommand(context.Background(), "powershell.exe", all...), nil
	case "py":
		py, e := exec.LookPath("python")
		if e != nil {
			if py2, e2 := exec.LookPath("python3"); e2 == nil {
				py = py2
			} else {
				return nil, errWith("interpreter_not_found", "未找到 python 解释器")
			}
		}
		all := append([]string{scriptPath}, args...)
		return hiddenCommand(context.Background(), py, all...), nil
	default:
		cmd := exec.Command(scriptPath, args...)
		hideConsole(cmd) // 直接可执行脚本同样隐藏控制台窗口
		return cmd, nil
	}
}

type sandboxRequest struct {
	Kind           string   `json:"kind"`
	ExpertID       string   `json:"expert_id"`
	ID             string   `json:"id"`
	SkillID        string   `json:"skill_id"`
	TaskID         string   `json:"task_id"`
	Script         string   `json:"script"`
	ScriptPath     string   `json:"script_path"`
	Args           []string `json:"args"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	Resource       string   `json:"resource"`
	Conflict       string   `json:"conflict"`
	Wait           bool     `json:"wait"`
	RunID          string   `json:"run_id"`
}

func (r *sandboxRunner) start(req sandboxRequest) (sandboxRun, error) {
	timeout := req.TimeoutSeconds
	if timeout == 0 {
		timeout = sandboxDefaultTimeoutSeconds
	}
	if timeout < 1 || timeout > sandboxMaxTimeoutSeconds {
		return sandboxRun{}, errWith("invalid_args", fmt.Sprintf("timeout_seconds 必须在 1..%d 秒之间", sandboxMaxTimeoutSeconds))
	}
	if len(req.Args) > sandboxMaxArgs {
		return sandboxRun{}, errWith("invalid_args", "args 最多 32 个参数")
	}
	for _, a := range req.Args {
		if len(a) > 2048 || strings.IndexFunc(a, func(x rune) bool { return x == 0 || x == '\r' || x == '\n' }) >= 0 {
			return sandboxRun{}, errWith("invalid_args", "参数过长或包含非法控制字符")
		}
	}
	resource := strings.TrimSpace(req.Resource)
	conflict := strings.ToLower(strings.TrimSpace(req.Conflict))
	if conflict == "" {
		conflict = "queue"
	}
	if conflict != "queue" && conflict != "conflict" {
		return sandboxRun{}, errWith("invalid_args", "conflict 只能是 queue 或 conflict")
	}
	kind, skillID, skillKey, expertID, scriptDisplay, fullPath, e := r.resolveScript(&req)
	if e != nil {
		return sandboxRun{}, e
	}
	scriptInfo, e := os.Stat(fullPath)
	if e != nil {
		return sandboxRun{}, errWith("script_not_found", "脚本不可读")
	}
	scriptSHA, e := fileSHA256(fullPath)
	if e != nil || len(scriptSHA) != 64 {
		return sandboxRun{}, errWith("script_unreadable", "无法计算脚本哈希")
	}
	runID := sandboxNewID()
	nowMS := r.clock().UnixMilli()
	workDir := filepath.Join(r.root, "work", runID)
	artifactDir := filepath.Join(r.root, "artifacts", runID)
	tempDir := filepath.Join(r.root, "tmp", runID)
	if e := os.MkdirAll(workDir, 0700); e != nil {
		return sandboxRun{}, errWith("storage_unavailable", "无法创建沙箱工作目录")
	}
	if e := os.MkdirAll(artifactDir, 0700); e != nil {
		return sandboxRun{}, errWith("storage_unavailable", "无法创建沙箱产物目录")
	}
	var preUnlock func()
	if conflict == "conflict" && resource != "" {
		unlock, ok := r.tryAcquireResource(resource)
		if !ok {
			return sandboxRun{}, errWith("resource_conflict", "资源正被其他任务占用："+resource+"；请稍后重试或改用 conflict=queue 排队")
		}
		preUnlock = unlock
	}
	run := &sandboxRun{
		ID: runID, Kind: kind, ExpertID: expertID, SkillID: skillID, SkillKey: skillKey,
		TaskID: strings.TrimSpace(req.TaskID), Script: scriptDisplay, ScriptPath: fullPath,
		ScriptSHA256: scriptSHA, ScriptSize: scriptInfo.Size(),
		Args: append([]string{}, req.Args...), Resource: resource, ConflictMode: conflict,
		TimeoutSeconds: timeout, Status: "queued", ExitCode: -1,
		WorkDir: workDir, ArtifactDir: artifactDir, TempDir: tempDir, Artifacts: []sandboxArtifact{},
		CreatedAtMS: nowMS,
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	active := &sandboxActive{cancel: cancel, done: make(chan struct{}), runID: runID}
	r.mu.Lock()
	r.runs[runID] = run
	r.order = append(r.order, runID)
	r.active[runID] = active
	r.persistLocked()
	snapshot := r.cloneLocked(run)
	r.mu.Unlock()

	go r.execute(ctx, active, runID, fullPath, artifactDir, workDir, resource, preUnlock)
	if req.Wait {
		<-active.done
		r.mu.Lock()
		out := r.cloneLocked(r.runs[runID])
		r.mu.Unlock()
		return out, nil
	}
	return snapshot, nil
}

func (r *sandboxRunner) update(runID string, fn func(rec *sandboxRun)) sandboxRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.runs[runID]
	if rec == nil {
		return sandboxRun{}
	}
	fn(rec)
	r.persistLocked()
	return r.cloneLocked(rec)
}

func (r *sandboxRunner) execute(ctx context.Context, active *sandboxActive, runID, scriptPath, artifactDir, workDir, resource string, preUnlock func()) {
	defer close(active.done)
	defer func() {
		r.mu.Lock()
		delete(r.active, runID)
		r.persistLocked()
		r.mu.Unlock()
	}()
	waitStart := r.clock()
	var unlock func()
	if preUnlock != nil {
		unlock = preUnlock
	} else {
		u, e := r.acquireResource(ctx, resource)
		if e != nil {
			status := "canceled"
			code := "canceled"
			if errors.Is(context.Cause(ctx), errSandboxTimeout) {
				status, code = "timeout", "timeout"
			}
			r.update(runID, func(rec *sandboxRun) {
				rec.Status, rec.ErrorCode, rec.Error = status, code, "等待资源期间任务结束"
				rec.FinishedAtMS = r.clock().UnixMilli()
				rec.ResourceWaitMillis = rec.FinishedAtMS - rec.CreatedAtMS
			})
			return
		}
		unlock = u
	}
	defer unlock()
	now := r.clock()
	runStart := now
	r.update(runID, func(rec *sandboxRun) {
		rec.Status = "running"
		rec.StartedAtMS = now.UnixMilli()
		rec.ResourceWaitMillis = now.Sub(waitStart).Milliseconds()
	})

	meta, _ := r.status(runID)
	// 执行前再次核对脚本哈希：解析通过后到真正启动前脚本被替换/篡改则拒绝。
	actualSHA, shaErr := fileSHA256(scriptPath)
	if shaErr != nil || meta.ScriptSHA256 == "" || actualSHA != meta.ScriptSHA256 {
		r.markEnd(runID, "failed", "script_changed", "脚本在启动前被修改或不可读，已拒绝执行", -1, 0, nil, nil, artifactDir, workDir, runStart)
		return
	}
	cmd, e := r.buildCommand(runID, scriptPath, r.currentArgs(runID))
	if e != nil {
		code := "start_failed"
		if msg := e.Error(); strings.HasPrefix(msg, "interpreter_not_found:") {
			code = "interpreter_not_found"
		}
		r.markEnd(runID, "failed", code, e.Error(), -1, 0, nil, nil, artifactDir, workDir, runStart)
		return
	}
	cmd.Dir = workDir
	tempDir := meta.TempDir
	if tempDir == "" {
		tempDir = filepath.Join(r.root, "tmp", runID)
	}
	_ = os.MkdirAll(tempDir, 0700)
	// 环境变量白名单：不透传宿主密钥/凭据类变量；HOME/TEMP 指向沙箱内目录。
	cmd.Env = sandboxBuildEnv(runID, meta.TaskID, workDir, artifactDir, tempDir, resource)
	outCap := &boundedCapture{limit: r.maxOutput}
	errCap := &boundedCapture{limit: r.maxOutput}
	cmd.Stdout = outCap
	cmd.Stderr = errCap
	cmd.Stdin = nil
	limits := r.jobLimits()
	job, jobErr := r.newJob(limits)
	jobDegraded, degradeReason := false, ""
	if jobErr != nil {
		job = nil
		jobDegraded = true
		degradeReason = "job_create_failed: " + jobErr.Error()
	}
	if e := cmd.Start(); e != nil {
		if job != nil {
			job.close()
		}
		r.markEnd(runID, "failed", "start_failed", "无法启动脚本："+e.Error(), -1, 0, outCap, errCap, artifactDir, workDir, runStart)
		return
	}
	pid := cmd.Process.Pid
	if job != nil {
		if ae := job.assignProcess(pid); ae != nil {
			job.close()
			job = nil
			jobDegraded = true
			degradeReason = "job_assign_failed: " + ae.Error()
		}
	}
	r.update(runID, func(rec *sandboxRun) {
		rec.Pid = pid
		rec.JobCapability = sandboxJobCapabilityName()
		rec.JobIsolated = job != nil
		rec.JobDegraded = jobDegraded
		rec.JobDegradeReason = degradeReason
		rec.JobMaxProcesses = limits.MaxProcesses
		rec.JobMaxMemoryBytes = limits.MaxMemoryBytes
	})

	timer := time.AfterFunc(time.Duration(r.timeoutFor(runID))*time.Second, func() {
		active.cancel(errSandboxTimeout)
	})
	defer timer.Stop()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	var pollStop chan struct{}
	var pollDone chan struct{}
	var peakProcs uint32
	var peakMem uint64
	if job != nil {
		pollStop = make(chan struct{})
		pollDone = make(chan struct{})
		go func() {
			defer close(pollDone)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			sample := func() {
				st := job.stats()
				if st.ActiveProcesses > peakProcs {
					peakProcs = st.ActiveProcesses
				}
				if st.PeakMemoryBytes > peakMem {
					peakMem = st.PeakMemoryBytes
				}
			}
			sample()
			for {
				select {
				case <-pollStop:
					return
				case <-ticker.C:
					sample()
				}
			}
		}()
	}
	var waitErr error
	ctxDone := false
	jobTermination := ""
	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		ctxDone = true
		// 优先 TerminateJobObject 整树终止（含脚本派生的孙进程）；无 Job 时回退 taskkill /T。
		if job != nil {
			job.terminate()
			jobTermination = "job_object"
		} else {
			killTree(cmd)
			jobTermination = sandboxFallbackTreeKillName()
		}
		select {
		case waitErr = <-waitCh:
		case <-time.After(5 * time.Second):
		}
	}
	if job != nil {
		close(pollStop)
		<-pollDone
		if st := job.stats(); st.ActiveProcesses > peakProcs {
			peakProcs = st.ActiveProcesses
		}
		if st := job.stats(); st.PeakMemoryBytes > peakMem {
			peakMem = st.PeakMemoryBytes
		}
		// 正常退出也关闭 Job：KILL_ON_JOB_CLOSE 清理脚本遗留的后台子进程，避免孤儿。
		job.close()
		job = nil
	}
	r.update(runID, func(rec *sandboxRun) {
		rec.JobPeakProcesses = peakProcs
		rec.JobPeakMemoryBytes = peakMem
		rec.JobTermination = jobTermination
	})
	cause := context.Cause(ctx)
	if ctxDone || cause != nil {
		status, code, msg := "canceled", "canceled", "任务已取消"
		if errors.Is(cause, errSandboxTimeout) {
			status, code, msg = "timeout", "timeout", "脚本执行超时，已终止进程树"
		}
		// 若进程在 ctx 取消前刚好正常退出，仍以真实退出码为准（避免误报取消）。
		if waitErr == nil && !ctxDone {
			r.markEnd(runID, "completed", "", "", 0, pid, outCap, errCap, artifactDir, workDir, runStart)
			return
		}
		r.markEnd(runID, status, code, msg, -1, pid, outCap, errCap, artifactDir, workDir, runStart)
		return
	}
	if waitErr != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			code = ee.ExitCode()
		}
		msg := "脚本执行失败"
		// Job Object 限制命中：进程数达到上限或内存触顶导致失败时映射结构化错误码。
		if !jobDegraded {
			if limits.MaxProcesses > 0 && peakProcs >= limits.MaxProcesses {
				code = eeExitCodeOr(waitErr, -1)
				r.markEnd(runID, "failed", "process_limit_exceeded",
					fmt.Sprintf("子进程数达到 Job Object 上限（%d），已限制创建并终止脚本", limits.MaxProcesses),
					code, pid, outCap, errCap, artifactDir, workDir, runStart)
				return
			}
			if limits.MaxMemoryBytes > 0 && peakMem >= limits.MaxMemoryBytes*95/100 {
				code = eeExitCodeOr(waitErr, -1)
				r.markEnd(runID, "failed", "memory_limit_exceeded",
					fmt.Sprintf("进程内存达到 Job Object 上限（%d 字节），已触发内存限制并终止脚本", limits.MaxMemoryBytes),
					code, pid, outCap, errCap, artifactDir, workDir, runStart)
				return
			}
		}
		if tail, _, _ := errCap.snapshot(); strings.TrimSpace(tail) != "" {
			clean := sandboxRedactText(tail)
			rr := []rune(clean)
			if len(rr) > 300 {
				clean = string(rr[:300])
			}
			msg += "：" + clean
		}
		r.markEnd(runID, "failed", "script_failed", msg, code, pid, outCap, errCap, artifactDir, workDir, runStart)
		return
	}
	r.markEnd(runID, "completed", "", "", 0, pid, outCap, errCap, artifactDir, workDir, runStart)
}

func (r *sandboxRunner) currentArgs(runID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.runs[runID]; rec != nil {
		return append([]string{}, rec.Args...)
	}
	return nil
}

func (r *sandboxRunner) timeoutFor(runID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.runs[runID]; rec != nil && rec.TimeoutSeconds > 0 {
		return rec.TimeoutSeconds
	}
	return sandboxDefaultTimeoutSeconds
}

func (r *sandboxRunner) taskIDFor(runID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec := r.runs[runID]; rec != nil {
		return rec.TaskID
	}
	return ""
}

func eeExitCodeOr(err error, fallback int) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return fallback
}

func sandboxRedactText(s string) string {
	out, _ := sandboxRedactForStorage(s)
	return out
}

func (r *sandboxRunner) markEnd(runID, status, code, errText string, exitCode, pid int, outCap, errCap *boundedCapture, artifactDir, workDir string, runStart time.Time) {
	var outTail, errTail string
	var outTotal, errTotal int64
	var outTrunc, errTrunc, redactedBlocked bool
	if outCap != nil {
		raw, total, tr := outCap.snapshot()
		outTotal, outTrunc = total, tr
		outTail, redactedBlocked = sandboxRedactForStorage(raw)
		if redactedBlocked {
			outTail = "[已拦截：隐私脱敏失败，原始输出不落盘]"
		}
	}
	if errCap != nil {
		raw, total, tr := errCap.snapshot()
		errTotal, errTrunc = total, tr
		var blocked bool
		errTail, blocked = sandboxRedactForStorage(raw)
		if blocked {
			errTail = "[已拦截：隐私脱敏失败，原始输出不落盘]"
			redactedBlocked = true
		}
	}
	errText = sandboxRedactText(errText)
	now := r.clock()
	maxFiles, maxFile, maxTotal := r.artifactLimits()
	scan := sandboxScanArtifactsLimited(artifactDir, workDir, maxFiles, maxFile, maxTotal)
	if scan.Code != "" {
		if status == "completed" || code == "" || code == "script_failed" {
			status = "failed"
			if code == "" || code == "script_failed" {
				code = scan.Code
			}
		}
		msg := "产物违反沙箱大小/数量上限：" + scan.Code
		if len(scan.Violations) > 0 {
			msg += "（" + strings.Join(scan.Violations, "; ") + "）"
		}
		if errText == "" {
			errText = msg
		} else {
			errText += "；" + msg
		}
	}
	r.update(runID, func(rec *sandboxRun) {
		rec.Status, rec.ErrorCode, rec.Error = status, code, errText
		rec.ExitCode, rec.Pid = exitCode, pid
		rec.StdoutTail, rec.StderrTail = outTail, errTail
		rec.StdoutBytes, rec.StderrBytes = outTotal, errTotal
		rec.StdoutTruncated, rec.StderrTruncated = outTrunc, errTrunc
		rec.RedactionBlocked = rec.RedactionBlocked || redactedBlocked
		rec.Artifacts = scan.Arts
		rec.ArtifactsOutside = scan.Outside
		rec.ArtifactDirViolation = scan.Violation
		rec.ArtifactViolations = scan.Violations
		rec.FinishedAtMS = now.UnixMilli()
		rec.DurationMS = now.Sub(runStart).Milliseconds()
		if rec.DurationMS < 0 {
			rec.DurationMS = 0
		}
	})
}

type sandboxArtifactScan struct {
	Arts       []sandboxArtifact
	Outside    []sandboxArtifact
	Violations []string
	Violation  bool
	Code       string
}

func sandboxScanArtifactsLimited(dir, workDir string, maxFiles int, maxFileBytes, maxTotalBytes int64) sandboxArtifactScan {
	scan := sandboxArtifactScan{Arts: []sandboxArtifact{}, Outside: []sandboxArtifact{}, Violations: []string{}}
	if strings.TrimSpace(dir) == "" {
		return scan
	}
	if rootInfo, e := os.Lstat(dir); e == nil && sandboxIsReparse(rootInfo) {
		scan.Violation = true
		scan.Code = "symlink_escape"
		scan.Violations = append(scan.Violations, "artifact_dir_is_reparse_point")
		return scan
	}
	var total int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return nil
		}
		info, ie := d.Info()
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 || (ie == nil && sandboxIsReparse(info)) || (info != nil && sandboxIsReparse(info)) {
			scan.Violation = true
			scan.Violations = append(scan.Violations, "symlink_or_reparse:"+rel)
			if ie == nil || info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if ie != nil || !info.Mode().IsRegular() {
			return nil
		}
		if len(scan.Arts) >= maxFiles {
			scan.Violation = true
			scan.Code = "artifact_limit_exceeded"
			scan.Violations = append(scan.Violations, fmt.Sprintf("artifact_count_exceeded:%d", maxFiles))
			return filepath.SkipAll
		}
		if info.Size() > maxFileBytes {
			scan.Violation = true
			scan.Code = "artifact_too_large"
			scan.Violations = append(scan.Violations, fmt.Sprintf("artifact_too_large:%s:%d", rel, info.Size()))
			return nil
		}
		if total+info.Size() > maxTotalBytes {
			scan.Violation = true
			scan.Code = "artifact_total_too_large"
			scan.Violations = append(scan.Violations, fmt.Sprintf("artifact_total_too_large:%s:%d", rel, total+info.Size()))
			return filepath.SkipAll
		}
		sha, e := fileSHA256(p)
		if e != nil {
			scan.Violations = append(scan.Violations, "artifact_unreadable:"+rel)
			return nil
		}
		total += info.Size()
		scan.Arts = append(scan.Arts, sandboxArtifact{
			Name: rel, Path: p, Size: info.Size(), SHA256: sha,
			ModTimeMS: info.ModTime().UnixMilli(),
		})
		return nil
	})
	// 产物目录外的沙箱工作目录写入：不登记为 artifacts，明确标记并列出。
	if strings.TrimSpace(workDir) != "" {
		if _, e := os.Lstat(workDir); e == nil {
			_ = filepath.WalkDir(workDir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || p == workDir {
					return nil
				}
				info, ie := d.Info()
				rel, _ := filepath.Rel(workDir, p)
				rel = filepath.ToSlash(rel)
				if d.Type()&os.ModeSymlink != 0 || (info != nil && sandboxIsReparse(info)) {
					scan.Violation = true
					scan.Violations = append(scan.Violations, "work_symlink_or_reparse:"+rel)
					if ie == nil || info.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() || ie != nil || !info.Mode().IsRegular() {
					return nil
				}
				scan.Violation = true
				scan.Violations = append(scan.Violations, fmt.Sprintf("out_of_artifact_dir:%s:%d", rel, info.Size()))
				if info.Size() > maxFileBytes {
					scan.Outside = append(scan.Outside, sandboxArtifact{Name: rel, Path: p, Size: info.Size(), ModTimeMS: info.ModTime().UnixMilli()})
					return nil
				}
				sha, e := fileSHA256(p)
				if e != nil {
					return nil
				}
				scan.Outside = append(scan.Outside, sandboxArtifact{
					Name: rel, Path: p, Size: info.Size(), SHA256: sha,
					ModTimeMS: info.ModTime().UnixMilli(),
				})
				return nil
			})
		}
	}
	sort.Slice(scan.Arts, func(i, j int) bool { return scan.Arts[i].Name < scan.Arts[j].Name })
	sort.Slice(scan.Outside, func(i, j int) bool { return scan.Outside[i].Name < scan.Outside[j].Name })
	return scan
}

func fileSHA256(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 32<<10)
	for {
		n, er := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if er != nil {
			if strings.Contains(er.Error(), "EOF") {
				break
			}
			return "", er
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (r *sandboxRunner) cancel(runID string) (sandboxRun, error) {
	runID = strings.TrimSpace(runID)
	r.mu.Lock()
	rec := r.runs[runID]
	active := r.active[runID]
	if rec == nil {
		r.mu.Unlock()
		return sandboxRun{}, errWith("run_not_found", "未找到沙箱任务："+runID)
	}
	if active == nil {
		cp := r.cloneLocked(rec)
		r.mu.Unlock()
		return cp, errWith("run_not_running", "任务已结束（当前状态："+rec.Status+"），无法取消")
	}
	r.mu.Unlock()
	// 排队中也能取消：context cancel 会让资源等待退出。
	active.cancel(errSandboxCanceled)
	select {
	case <-active.done:
	case <-time.After(6 * time.Second):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec = r.runs[runID]
	if rec == nil {
		return sandboxRun{}, errWith("run_not_found", "未找到沙箱任务")
	}
	return r.cloneLocked(rec), nil
}

func (r *sandboxRunner) status(runID string) (sandboxRun, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.runs[strings.TrimSpace(runID)]
	if rec == nil {
		return sandboxRun{}, false
	}
	return r.cloneLocked(rec), true
}

func (r *sandboxRunner) statusByTask(taskID string) (sandboxRun, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.order) - 1; i >= 0; i-- {
		rec := r.runs[r.order[i]]
		if rec != nil && rec.TaskID == taskID {
			return r.cloneLocked(rec), true
		}
	}
	return sandboxRun{}, false
}

func (r *sandboxRunner) list(limit int) []sandboxRun {
	if limit <= 0 || limit > sandboxMaxRuns {
		limit = 50
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]sandboxRun, 0, min(limit, len(r.order)))
	for i := len(r.order) - 1; i >= 0 && len(out) < limit; i-- {
		if rec := r.runs[r.order[i]]; rec != nil {
			out = append(out, r.cloneLocked(rec))
		}
	}
	return out
}

// ---------------- ecosystem actions ----------------

func (s *ecosystemService) sandboxRunnerValue() *sandboxRunner {
	if s.sandbox == nil {
		dir := filepath.Dir(s.path)
		s.sandbox = newSandboxRunner(filepath.Join(dir, "sandbox"), s.skills, s.experts)
	}
	return s.sandbox
}

func (s *ecosystemService) actionSetSkillScriptsEnabled(raw json.RawMessage) (any, bool, error) {
	var in struct {
		SkillID string `json:"skill_id"`
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.SkillID, in.ID)
	if id == "" {
		return nil, true, errWith("invalid_args", "skill_id 必填")
	}
	if s.skills == nil {
		return nil, true, errWith("skills_unavailable", "技能存储不可用")
	}
	items, e := s.skills.list()
	if e != nil {
		return nil, true, errWith("skills_unavailable", "读取已安装技能失败")
	}
	var key string
	for _, it := range items {
		if it.ID == id || it.Key == id {
			key = it.Key
			break
		}
	}
	if key == "" {
		return nil, true, errWith("skill_not_found", "技能未安装："+id)
	}
	receiptPath := filepath.Join(s.skills.root, key, "receipt.json")
	rawRec, e := os.ReadFile(receiptPath)
	if e != nil {
		return nil, true, errWith("skill_unreadable", "技能收据不可读")
	}
	var rec installedSkill
	if json.Unmarshal(rawRec, &rec) != nil {
		return nil, true, errWith("skill_unreadable", "技能收据损坏")
	}
	rec.ScriptsEnabled = in.Enabled
	outRaw, e := json.Marshal(rec)
	if e != nil {
		return nil, true, errWith("save_failed", "保存技能脚本开关失败")
	}
	if e := durableAtomicWrite(receiptPath, outRaw, 0600); e != nil {
		return nil, true, errWith("save_failed", "保存技能脚本开关失败")
	}
	return map[string]any{
		"ok": true, "skill_id": rec.ID, "key": key, "scripts": append([]string{}, rec.Scripts...),
		"scripts_enabled": rec.ScriptsEnabled,
		"note":            "脚本默认不启用；显式启用后只允许执行技能包 files/ 清单内的脚本；禁用请再次传 enabled=false",
	}, true, nil
}

func (s *ecosystemService) actionRunSandboxTask(raw json.RawMessage) (any, bool, error) {
	var in sandboxRequest
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if in.SkillID != "" || strings.EqualFold(strings.TrimSpace(in.Kind), "skill") {
		id := pickID(in.SkillID, in.ID)
		s.mu.Lock()
		st, err := s.loadStateLocked()
		s.mu.Unlock()
		if err != nil {
			return nil, true, err
		}
		if len(st.SkillPolicy.Disabled) > 0 && s.skills != nil {
			items, err := s.skills.list()
			if err != nil {
				return nil, true, err
			}
			for _, item := range items {
				if item.Key == id {
					id = item.ID
					break
				}
			}
			if hasString(st.SkillPolicy.Disabled, id) {
				return map[string]any{"executed": false, "next_step": "请先启用该技能"}, true, errWith("skill_disabled", "技能已停用")
			}
		}
	}
	r := s.sandboxRunnerValue()
	rec, e := r.start(in)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "run": rec, "run_id": rec.ID, "status": rec.Status}, true, nil
}

func (s *ecosystemService) actionCancelSandboxTask(raw json.RawMessage) (any, bool, error) {
	var in sandboxRequest
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := strings.TrimSpace(in.RunID)
	if id == "" {
		return nil, true, errWith("invalid_args", "run_id 必填")
	}
	rec, e := s.sandboxRunnerValue().cancel(id)
	if e != nil {
		return map[string]any{"ok": false, "run": rec, "run_id": id}, true, e
	}
	return map[string]any{"ok": true, "run": rec, "run_id": rec.ID, "status": rec.Status}, true, nil
}

func (s *ecosystemService) actionSandboxTaskStatus(raw json.RawMessage) (any, bool, error) {
	var in sandboxRequest
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	r := s.sandboxRunnerValue()
	runID := strings.TrimSpace(in.RunID)
	var rec sandboxRun
	var ok bool
	if runID != "" {
		rec, ok = r.status(runID)
	} else if strings.TrimSpace(in.TaskID) != "" {
		rec, ok = r.statusByTask(strings.TrimSpace(in.TaskID))
	} else {
		return nil, true, errWith("invalid_args", "run_id 或 task_id 必填")
	}
	if !ok {
		return nil, true, errWith("run_not_found", "未找到沙箱任务")
	}
	return map[string]any{"ok": true, "run": rec, "run_id": rec.ID, "status": rec.Status}, true, nil
}

func (s *ecosystemService) actionListSandboxTasks(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	runs := s.sandboxRunnerValue().list(in.Limit)
	return map[string]any{"ok": true, "runs": runs, "count": len(runs)}, true, nil
}

// unused import guard for unicode (kept for future arg validation clarity)
var _ = unicode.IsControl
