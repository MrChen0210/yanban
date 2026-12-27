package main

// BATCH10: 知识库大文件流式导入、并发幂等、取消、进度与磁盘预检。
// - TXT/MD 路径导入用 64KB 分块读取 + 流式哈希/UTF-8 校验/段落切分，不把原始文件
//   整块读入内存再复制一份；Office/PDF 保持 64MB 显式上限 + 结构化 too_large；
// - 新异步任务 import_start / import_status / import_cancel：真实记录
//   phase/processed_bytes/total_bytes/percent，取消后不提交任何半成品文档或向量；
// - 并发导入同一内容在提交锁内二次幂等去重，只保留一份 ready 文档；
// - 解析失败落 failed 记录（同名重试更新同一条，不重复计数）。

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	knowledgeFreeSpaceFn      = updatePlatformFreeSpace
	knowledgeImportChunkBytes = 64 << 10
	knowledgeImportDiskMargin = int64(16 << 20)
	knowledgeImportMaxLine    = 4 << 20
)

const (
	knowledgeImportJobsFormat      = "yanban-knowledge-import-jobs"
	knowledgeImportJobsVersion     = 1
	knowledgeImportJobsMax         = 100
	knowledgeImportJobsMaxBytes    = 512 << 10
	knowledgeImportPersistEvery    = int64(256 << 10)
	knowledgeImportInterruptedCode = "interrupted"
)

// knowledgeImportLockTimeout 可通过测试注入缩短；生产默认 5 秒。
var knowledgeImportLockTimeout = 5 * time.Second

type knowledgeImportJob struct {
	JobID          string  `json:"job_id"`
	State          string  `json:"state"` // queued | running | completed | failed | canceled | interrupted
	Phase          string  `json:"phase"` // disk_check | reading | parsing | chunking | indexing | done
	FileName       string  `json:"file_name"`
	Path           string  `json:"path,omitempty"`
	ProjectID      string  `json:"project_id,omitempty"`
	TotalBytes     int64   `json:"total_bytes"`
	ProcessedBytes int64   `json:"processed_bytes"`
	Percent        float64 `json:"percent"`
	Duplicate      bool    `json:"duplicate,omitempty"`
	Reindexed      bool    `json:"reindexed,omitempty"`
	DocumentID     string  `json:"document_id,omitempty"`
	ChunkCount     int     `json:"chunk_count,omitempty"`
	ErrorCode      string  `json:"error_code,omitempty"`
	Error          string  `json:"error,omitempty"`
	StartedAtMS    int64   `json:"started_at_ms"`
	UpdatedAtMS    int64   `json:"updated_at_ms"`
	FinishedAtMS   int64   `json:"finished_at_ms,omitempty"`
	Interrupted    bool    `json:"interrupted,omitempty"`
	OwnerPID       int     `json:"owner_pid,omitempty"` // BATCH12: 创建任务的进程 PID，用于跨进程并发时区分存活进程任务与崩溃遗留任务

	cancel             context.CancelFunc `json:"-"`
	done               chan struct{}      `json:"-"`
	lastPersistProcess int64              `json:"-"`
}

type knowledgeImportJobsFile struct {
	Format  string               `json:"format"`
	Version int                  `json:"version"`
	Jobs    []knowledgeImportJob `json:"jobs"`
}

func (s *knowledgeStore) importJobsPath() string {
	if strings.TrimSpace(s.path) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.path), "knowledge-import-jobs.json")
}

func knowledgeImportJobTerminal(state string) bool {
	return state == "completed" || state == "failed" || state == "canceled" || state == "interrupted"
}

func knowledgeImportJobTrimText(v string, max int) string {
	if max <= 0 || utf8.RuneCountInString(v) <= max {
		return v
	}
	return string([]rune(v)[:max])
}

func knowledgeImportJobForDisk(j *knowledgeImportJob) knowledgeImportJob {
	cp := j.snapshot()
	cp.FileName = knowledgeImportJobTrimText(cp.FileName, 240)
	cp.Path = knowledgeImportJobTrimText(cp.Path, 1024)
	cp.ProjectID = knowledgeImportJobTrimText(cp.ProjectID, 120)
	cp.ErrorCode = knowledgeImportJobTrimText(cp.ErrorCode, 80)
	cp.Error = knowledgeImportJobTrimText(cp.Error, 500)
	cp.DocumentID = knowledgeImportJobTrimText(cp.DocumentID, 80)
	return cp
}

// ensureImportJobsLocked 从 knowledge-import-jobs.json 恢复有界任务历史；损坏时旁路备份并空表启动。
// 重启时仍为 queued/running 的任务明确改为 interrupted（不会自动续跑，也不提交半成品索引）。
func (s *knowledgeStore) ensureImportJobsLocked() {
	if s.importLoaded {
		return
	}
	s.importLoaded = true
	if s.importJobs == nil {
		s.importJobs = map[string]*knowledgeImportJob{}
	}
	s.importOrder = nil
	path := s.importJobsPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		s.importPersistErr = "读取导入任务历史失败: " + err.Error()
		return
	}
	var lf knowledgeImportJobsFile
	corrupt := len(raw) > knowledgeImportJobsMaxBytes
	if !corrupt {
		if jsonUnmarshalStrict(raw, &lf) != nil || lf.Format != knowledgeImportJobsFormat || lf.Version != knowledgeImportJobsVersion {
			corrupt = true
		}
	}
	if corrupt {
		if bp, be := durableBackupCorruptCopy(path, s.clock); be == nil {
			s.importRecoveredFile = bp
		} else {
			s.importPersistErr = "导入任务历史损坏且备份失败: " + be.Error()
		}
		return
	}
	// 只保留有界最近记录（文件内按写入顺序从旧到新；异常文件按 StartedAtMS 稳定排序后截断）。
	jobs := make([]knowledgeImportJob, 0, len(lf.Jobs))
	seen := map[string]bool{}
	for _, j := range lf.Jobs {
		j.JobID = strings.TrimSpace(j.JobID)
		if j.JobID == "" || seen[j.JobID] || j.StartedAtMS < 0 || j.TotalBytes < 0 || j.ProcessedBytes < 0 {
			continue
		}
		seen[j.JobID] = true
		j.cancel, j.done, j.lastPersistProcess = nil, nil, 0
		j.Interrupted = false
		j.State = strings.TrimSpace(j.State)
		if j.State == "" {
			j.State = "failed"
		}
		j.Phase = strings.TrimSpace(j.Phase)
		if j.Phase == "" {
			j.Phase = "done"
		}
		if j.UpdatedAtMS <= 0 {
			j.UpdatedAtMS = j.StartedAtMS
		}
		jobs = append(jobs, j)
	}
	if len(jobs) > knowledgeImportJobsMax {
		// 尽量保留未完成任务（它们将被标 interrupted 后仍可查），其余按旧→新丢最旧。
		sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].StartedAtMS < jobs[j].StartedAtMS })
		jobs = append([]knowledgeImportJob{}, jobs[len(jobs)-knowledgeImportJobsMax:]...)
	}
	nowMS := s.clock().UnixMilli()
	recoveredAny := false
	for _, j := range jobs {
		cp := j
		if cp.State == "queued" || cp.State == "running" {
			// BATCH12 多进程并发：若任务属于另一个仍存活的进程（owner_pid 存活），保留其运行中状态，
			// 不能被本进程启动时的恢复逻辑误标 interrupted；仅崩溃/旧格式（无 owner_pid）任务才标中断。
			if cp.OwnerPID > 0 && cp.OwnerPID != os.Getpid() && processAlive(cp.OwnerPID) {
				jobs = append(jobs, cp)
				continue
			}
			cp.State = "interrupted"
			cp.Phase = "done"
			cp.ErrorCode = knowledgeImportInterruptedCode
			cp.Error = "服务重启时导入任务尚未完成，已中断且未提交半成品索引；请重新发起导入"
			cp.Interrupted = true
			cp.FinishedAtMS = nowMS
			cp.UpdatedAtMS = nowMS
			recoveredAny = true
		}
		s.importJobs[cp.JobID] = &cp
		s.importOrder = append(s.importOrder, cp.JobID)
	}
	if recoveredAny || len(lf.Jobs) != len(jobs) {
		_ = s.saveImportJobsLocked()
	}
}

func knowledgeImportJobSanitizeDisk(j knowledgeImportJob) (knowledgeImportJob, bool) {
	j.JobID = strings.TrimSpace(j.JobID)
	if j.JobID == "" || j.StartedAtMS < 0 || j.TotalBytes < 0 || j.ProcessedBytes < 0 || j.OwnerPID < 0 {
		return j, false
	}
	j.cancel, j.done, j.lastPersistProcess = nil, nil, 0
	j.Interrupted = false
	j.State = strings.TrimSpace(j.State)
	if j.State == "" {
		j.State = "failed"
	}
	j.Phase = strings.TrimSpace(j.Phase)
	if j.Phase == "" {
		j.Phase = "done"
	}
	if j.UpdatedAtMS <= 0 {
		j.UpdatedAtMS = j.StartedAtMS
	}
	return j, true
}

// saveImportJobsLocked BATCH12：跨进程文件锁 + 锁内重读磁盘并按 JobID 合并（同 ID 取 UpdatedAtMS 更新者）
// + 有界裁剪 + 原子写。多进程同时写导入任务历史时不会丢记录、不损坏文件；
// 等锁超时返回结构化 import_lock_timeout，不阻塞挂死。
func (s *knowledgeStore) saveImportJobsLocked() error {
	path := s.importJobsPath()
	if path == "" {
		return nil
	}
	unlock, lerr := durableAcquireFileLock(path, knowledgeImportLockTimeout)
	if lerr != nil {
		if errors.Is(lerr, errDurableLockTimeout) {
			msg := "导入任务状态文件正被其他进程占用，等待文件锁超时，请稍后重试"
			s.importPersistErr = "import_lock_timeout: " + msg
			return errWith("import_lock_timeout", msg)
		}
		s.importPersistErr = "导入任务文件锁失败: " + lerr.Error()
		return errWith("import_persist_failed", "无法获取导入任务状态文件锁："+lerr.Error())
	}
	defer unlock()

	// 锁内重读磁盘现有记录，与内存任务合并，避免多进程各自基于旧内存覆盖对方记录。
	byID := map[string]*knowledgeImportJob{}
	order := []string{}
	add := func(j knowledgeImportJob, live *knowledgeImportJob) {
		if _, exists := byID[j.JobID]; exists {
			return
		}
		var ptr *knowledgeImportJob
		if live != nil {
			ptr = live
		} else {
			cp := j
			ptr = &cp
		}
		byID[j.JobID] = ptr
		order = append(order, j.JobID)
	}
	if raw, rerr := os.ReadFile(path); rerr == nil && len(raw) <= knowledgeImportJobsMaxBytes {
		var disk knowledgeImportJobsFile
		if jsonUnmarshalStrict(raw, &disk) == nil && disk.Format == knowledgeImportJobsFormat && disk.Version == knowledgeImportJobsVersion {
			for _, dj := range disk.Jobs {
				dj, ok := knowledgeImportJobSanitizeDisk(dj)
				if !ok {
					continue
				}
				// 同 JobID 的内存实例可能比磁盘更新（例如正在 running）；仅在内存更旧时用磁盘覆盖。
				if live := s.importJobs[dj.JobID]; live != nil {
					if dj.UpdatedAtMS > live.UpdatedAtMS {
						live.State, live.Phase = dj.State, dj.Phase
						live.ProcessedBytes, live.TotalBytes = dj.ProcessedBytes, dj.TotalBytes
						live.DocumentID, live.ChunkCount = dj.DocumentID, dj.ChunkCount
						live.ErrorCode, live.Error = dj.ErrorCode, dj.Error
						live.Duplicate, live.Reindexed = dj.Duplicate, dj.Reindexed
						live.UpdatedAtMS, live.FinishedAtMS = dj.UpdatedAtMS, dj.FinishedAtMS
						live.Interrupted = dj.Interrupted
						live.OwnerPID = dj.OwnerPID
					}
					add(*live, live)
				} else {
					add(dj, nil)
				}
			}
		}
	}
	for _, id := range s.importOrder {
		if live := s.importJobs[id]; live != nil {
			add(*live, live)
		}
	}
	for _, live := range s.importJobs {
		if live != nil {
			add(*live, live)
		}
	}
	// 统一按 StartedAtMS 从旧到新排序，保留最近 knowledgeImportJobsMax 条（ID 作为稳定次序）。
	sort.SliceStable(order, func(i, j int) bool {
		a, b := byID[order[i]], byID[order[j]]
		if a.StartedAtMS != b.StartedAtMS {
			return a.StartedAtMS < b.StartedAtMS
		}
		return a.JobID < b.JobID
	})
	if len(order) > knowledgeImportJobsMax {
		order = order[len(order)-knowledgeImportJobsMax:]
	}
	// 同步内存表：保留活动任务指针，吸收其它进程的历史记录（仅保留裁剪后的集合）。
	s.importJobs = map[string]*knowledgeImportJob{}
	s.importOrder = make([]string, 0, len(order))
	for _, id := range order {
		if ptr := byID[id]; ptr != nil {
			s.importJobs[id] = ptr
			s.importOrder = append(s.importOrder, id)
		}
	}
	jobs := make([]knowledgeImportJob, 0, len(s.importOrder))
	for _, id := range s.importOrder {
		if j := s.importJobs[id]; j != nil {
			jobs = append(jobs, knowledgeImportJobForDisk(j))
		}
	}
	lf := knowledgeImportJobsFile{Format: knowledgeImportJobsFormat, Version: knowledgeImportJobsVersion, Jobs: jobs}
	raw, err := json.Marshal(lf)
	if err != nil {
		s.importPersistErr = "导入任务历史序列化失败: " + err.Error()
		return errWith("import_persist_failed", "导入任务历史序列化失败："+err.Error())
	}
	for len(raw) > knowledgeImportJobsMaxBytes && len(lf.Jobs) > 1 {
		lf.Jobs = lf.Jobs[1:]
		raw, err = json.Marshal(lf)
		if err != nil {
			s.importPersistErr = "导入任务历史序列化失败: " + err.Error()
			return errWith("import_persist_failed", "导入任务历史序列化失败："+err.Error())
		}
	}
	if len(raw) > knowledgeImportJobsMaxBytes {
		// 单条极端超限时去掉自由文本错误与路径再落盘，保证有界。
		if len(lf.Jobs) == 1 {
			lf.Jobs[0].Error = ""
			lf.Jobs[0].Path = ""
			raw, _ = json.Marshal(lf)
		}
	}
	if err := durableAtomicWrite(path, raw, 0o600); err != nil {
		s.importPersistErr = "导入任务历史落盘失败: " + err.Error()
		return errWith("import_persist_failed", "导入任务历史落盘失败："+err.Error())
	}
	s.importPersistErr = ""
	return nil
}

func jsonUnmarshalStrict(raw []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func (j *knowledgeImportJob) snapshot() knowledgeImportJob {
	if j == nil {
		return knowledgeImportJob{}
	}
	cp := *j
	cp.cancel = nil
	cp.done = nil
	if cp.TotalBytes > 0 {
		p := float64(cp.ProcessedBytes) / float64(cp.TotalBytes) * 100
		if p > 100 {
			p = 100
		}
		if cp.State == "completed" || cp.State == "failed" || cp.State == "canceled" {
			if cp.State == "completed" {
				p = 100
			}
		}
		if p < 0 {
			p = 0
		}
		cp.Percent = p
	}
	return cp
}

func knowledgeImportJobNewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("ki-%d", time.Now().UnixNano())
	}
	return "ki-" + hex.EncodeToString(b[:])
}

func knowledgeDiskPrecheck(dataDir string, size int64) error {
	need := size*3 + knowledgeImportDiskMargin
	if need < knowledgeImportDiskMargin {
		need = knowledgeImportDiskMargin
	}
	free, err := knowledgeFreeSpaceFn(dataDir)
	if err != nil {
		return errWith("disk_check_failed", "无法检查磁盘剩余空间："+err.Error())
	}
	if free < need {
		return errWith("disk_full", fmt.Sprintf("磁盘剩余空间不足：可用 %d 字节，预计至少需要 %d 字节（含索引膨胀与安全余量）", free, need))
	}
	return nil
}

type knowledgeCountReader struct {
	ctx       context.Context
	r         io.Reader
	h         hash.Hash
	total     int64
	processed int64
	onRead    func(processed int64) error
}

func (r *knowledgeCountReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 {
		_, _ = r.h.Write(p[:n])
		r.processed += int64(n)
		if r.onRead != nil {
			if ce := r.onRead(r.processed); ce != nil {
				return n, ce
			}
		}
	}
	return n, err
}

// knowledgeIsTextKind 按扩展名判断是否走流式文本导入。
func knowledgeIsTextKind(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".md", ".markdown":
		return true
	}
	return false
}

// knowledgeParseTextFileStream 分块读取文本文件，边读边做 SHA256、UTF-8 校验与段落切分。
func knowledgeParseTextFileStream(ctx context.Context, path string, total int64, progress func(processed int64)) (*knowledgeParsedDoc, string, int64, *pdfError) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", 0, knowledgeOfficeError("file_unreadable", "文件读不了（可能被占用或无权限）")
	}
	defer f.Close()
	h := sha256.New()
	cr := &knowledgeCountReader{ctx: ctx, r: f, h: h, total: total, onRead: func(n int64) error {
		if progress != nil {
			progress(n)
		}
		return ctx.Err()
	}}
	scanner := bufio.NewScanner(cr)
	scanner.Buffer(make([]byte, 64<<10), knowledgeImportMaxLine)
	out := &knowledgeParsedDoc{Kind: "text"}
	var para []string
	paragraphs := [][]string{}
	sawBlank := false
	lineNo := 0
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		joined := strings.TrimSpace(strings.Join(para, "\n"))
		para = para[:0]
		if joined != "" {
			paragraphs = append(paragraphs, []string{joined})
		}
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, "", 0, knowledgeOfficeError("canceled", "导入已取消")
		}
		lineNo++
		line := scanner.Text()
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		line = strings.TrimSuffix(line, "\r")
		if !utf8.ValidString(line) {
			return nil, "", 0, knowledgeOfficeError("encoding", "文本不是 UTF-8 编码，无法导入；请另存为 UTF-8 后重试")
		}
		if strings.TrimSpace(line) == "" {
			sawBlank = true
			flushPara()
			continue
		}
		para = append(para, line)
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return nil, "", 0, knowledgeOfficeError("canceled", "导入已取消")
		}
		if strings.Contains(err.Error(), "token too long") {
			return nil, "", 0, knowledgeOfficeError("too_large", "文本单行超过 4MB 上限，无法流式解析")
		}
		return nil, "", 0, knowledgeOfficeError("file_unreadable", "读取文本失败："+err.Error())
	}
	flushPara()
	if !sawBlank && len(paragraphs) == 1 {
		// 与既有 knowledgeParseTextLike 行为一致：全文无空行时按单行分段。
		lines := strings.Split(paragraphs[0][0], "\n")
		paragraphs = paragraphs[:0]
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if t != "" {
				paragraphs = append(paragraphs, []string{t})
			}
		}
	}
	for _, p := range paragraphs {
		n := len(out.Blocks) + 1
		out.Blocks = append(out.Blocks, knowledgeBlock{
			Text: p[0], Page: 0, Paragraph: n, SourceRef: fmt.Sprintf("第 %d 段", n),
		})
	}
	out.Pages = 0
	if cr.processed != total {
		return nil, "", 0, knowledgeOfficeError("file_changed", fmt.Sprintf("文件在导入过程中发生变化（读取 %d 字节，预期 %d 字节）", cr.processed, total))
	}
	return out, hex.EncodeToString(h.Sum(nil)), cr.processed, nil
}

func (s *knowledgeStore) importHookCall(jobID, phase string, processed, total int64) {
	s.importMu.Lock()
	hook := s.importHook
	s.importMu.Unlock()
	if hook != nil {
		hook(jobID, phase, processed, total)
	}
}

func (s *knowledgeStore) updateImportJob(jobID string, fn func(*knowledgeImportJob)) knowledgeImportJob {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.ensureImportJobsLocked()
	if s.importJobs == nil {
		s.importJobs = map[string]*knowledgeImportJob{}
	}
	j := s.importJobs[jobID]
	if j == nil {
		return knowledgeImportJob{}
	}
	oldState, oldPhase, oldDone, oldProc := j.State, j.Phase, j.FinishedAtMS, j.ProcessedBytes
	fn(j)
	j.UpdatedAtMS = s.clock().UnixMilli()
	needPersist := oldState != j.State || oldPhase != j.Phase || oldDone != j.FinishedAtMS ||
		knowledgeImportJobTerminal(j.State) || j.ProcessedBytes-oldProc >= knowledgeImportPersistEvery ||
		j.ProcessedBytes < oldProc || j.ProcessedBytes-j.lastPersistProcess >= knowledgeImportPersistEvery
	if needPersist {
		j.lastPersistProcess = j.ProcessedBytes
		_ = s.saveImportJobsLocked()
	}
	return j.snapshot()
}

func (s *knowledgeStore) knowledgeJobSnapshot(jobID string) (knowledgeImportJob, bool) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.ensureImportJobsLocked()
	j := s.importJobs[jobID]
	if j == nil {
		return knowledgeImportJob{}, false
	}
	return j.snapshot(), true
}

// startKnowledgeImport 校验路径/类型/大小/磁盘空间后启动异步流式导入任务。
func (s *knowledgeStore) startKnowledgeImport(req knowledgeRequest) (knowledgeImportJob, error) {
	if strings.TrimSpace(req.DataBase64) != "" {
		return knowledgeImportJob{}, errWith("invalid_args", "import_start 只支持本机 path（大文件流式导入）；上传内容请用 import")
	}
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return knowledgeImportJob{}, errWith("missing_source", "path 不能为空")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return knowledgeImportJob{}, errWith("file_not_found", "找不到这个文件，请检查路径")
	}
	if info.Size() > knowledgeMaxFileBytes {
		return knowledgeImportJob{}, errWith("too_large", "文件超过 64MB 上限")
	}
	name := knowledgeCleanName(req.Name)
	if name == "" {
		name = knowledgeCleanName(path)
	}
	kindOK := knowledgeIsTextKind(name) || knowledgeKindForName(name, nil) != ""
	if !kindOK {
		return knowledgeImportJob{}, errWith("unsupported_type", "只支持 PDF、DOCX、XLSX、PPTX、纯文本（.txt）和 Markdown（.md）")
	}
	if err := knowledgeDiskPrecheck(filepath.Dir(s.path), info.Size()); err != nil {
		return knowledgeImportJob{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := s.clock().UnixMilli()
	job := &knowledgeImportJob{
		JobID: knowledgeImportJobNewID(), State: "queued", Phase: "disk_check",
		FileName: name, Path: path, ProjectID: req.ProjectID,
		TotalBytes: info.Size(), StartedAtMS: now, UpdatedAtMS: now, OwnerPID: os.Getpid(),
		cancel: cancel, done: make(chan struct{}),
	}
	s.importMu.Lock()
	s.ensureImportJobsLocked()
	if s.importJobs == nil {
		s.importJobs = map[string]*knowledgeImportJob{}
	}
	s.importJobs[job.JobID] = job
	s.importOrder = append(s.importOrder, job.JobID)
	// 有界轮转：超过 100 条优先淘汰最旧终态任务（含 interrupted）。
	for len(s.importOrder) > knowledgeImportJobsMax {
		dropped := false
		for i, id := range s.importOrder {
			if old := s.importJobs[id]; old == nil || knowledgeImportJobTerminal(old.State) {
				s.importOrder = append(s.importOrder[:i], s.importOrder[i+1:]...)
				delete(s.importJobs, id)
				dropped = true
				break
			}
		}
		if !dropped {
			break
		}
	}
	if serr := s.saveImportJobsLocked(); serr != nil {
		// 初始状态落盘失败（含跨进程锁等待超时 import_lock_timeout）：撤回内存任务、不启动导入。
		delete(s.importJobs, job.JobID)
		for i, id := range s.importOrder {
			if id == job.JobID {
				s.importOrder = append(s.importOrder[:i], s.importOrder[i+1:]...)
				break
			}
		}
		s.importMu.Unlock()
		cancel()
		return knowledgeImportJob{}, serr
	}
	snap := job.snapshot()
	s.importMu.Unlock()
	go s.runKnowledgeImportJob(ctx, job.JobID, req, name, path, info.Size())
	return snap, nil
}

func (s *knowledgeStore) runKnowledgeImportJob(ctx context.Context, jobID string, req knowledgeRequest, name, path string, total int64) {
	defer func() {
		s.importMu.Lock()
		if j := s.importJobs[jobID]; j != nil && j.done != nil {
			close(j.done)
		}
		s.importMu.Unlock()
	}()
	setPhase := func(state, phase string, processed int64) bool {
		s.updateImportJob(jobID, func(j *knowledgeImportJob) {
			j.State, j.Phase = state, phase
			if processed >= 0 {
				j.ProcessedBytes = processed
			}
		})
		j, _ := s.knowledgeJobSnapshot(jobID)
		s.importHookCall(jobID, phase, j.ProcessedBytes, j.TotalBytes)
		return ctx.Err() == nil
	}
	finish := func(state, phase, code, msg, docID string, chunks int, dup, reindexed bool) {
		now := s.clock().UnixMilli()
		s.updateImportJob(jobID, func(j *knowledgeImportJob) {
			j.State, j.Phase = state, phase
			j.ErrorCode, j.Error = code, msg
			j.DocumentID, j.ChunkCount = docID, chunks
			j.Duplicate, j.Reindexed = dup, reindexed
			j.FinishedAtMS = now
			if state == "completed" {
				j.ProcessedBytes = j.TotalBytes
			}
		})
		j, _ := s.knowledgeJobSnapshot(jobID)
		s.importHookCall(jobID, phase, j.ProcessedBytes, j.TotalBytes)
	}
	if !setPhase("running", "reading", 0) {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	var parsed *knowledgeParsedDoc
	var shaHex string
	var parseErr *pdfError
	if knowledgeIsTextKind(name) {
		parsed, shaHex, _, parseErr = knowledgeParseTextFileStream(ctx, path, total, func(n int64) {
			s.updateImportJob(jobID, func(j *knowledgeImportJob) { j.ProcessedBytes = n })
			s.importHookCall(jobID, "reading", n, total)
		})
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			parseErr = knowledgeOfficeError("file_unreadable", "文件读不了（可能被占用或无权限）")
		} else if int64(len(data)) > knowledgeMaxFileBytes {
			parseErr = knowledgeOfficeError("too_large", "文件超过 64MB 上限")
		} else {
			sum := sha256.Sum256(data)
			shaHex = hex.EncodeToString(sum[:])
			s.updateImportJob(jobID, func(j *knowledgeImportJob) { j.ProcessedBytes = total })
			s.importHookCall(jobID, "reading", total, total)
			if ctx.Err() == nil {
				parsed, parseErr = knowledgeParseInput(name, data)
			}
		}
	}
	if ctx.Err() != nil || (parseErr != nil && parseErr.code == "canceled") {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	if parseErr != nil && parseErr.code == "unsupported_type" {
		finish("failed", "done", "unsupported_type", parseErr.msg, "", 0, false, false)
		return
	}
	if !setPhase("running", "parsing", -1) {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	if !setPhase("running", "chunking", -1) {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	var candidateIDBytes [16]byte
	_, _ = rand.Read(candidateIDBytes[:])
	candidateID := hex.EncodeToString(candidateIDBytes[:])
	var chunks []knowledgeChunk
	var content string
	chars := 0
	if parseErr == nil {
		chunks, content, chars = knowledgeBuildChunks(candidateID, parsed.Blocks)
		if len(chunks) == 0 {
			parseErr = knowledgeOfficeError("no_text_layer", "没有提取到可检索的正文")
		}
	}
	if ctx.Err() != nil {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	if !setPhase("running", "indexing", total) {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	// 最终提交前再检查取消：取消后绝不写入任何文档/块/向量半成品。
	if ctx.Err() != nil {
		finish("canceled", "done", "canceled", "导入已取消", "", 0, false, false)
		return
	}
	s.mu.Lock()
	all, rerr := s.read()
	if rerr != nil {
		s.mu.Unlock()
		finish("failed", "done", "storage_unavailable", "知识库存储不可用", "", 0, false, false)
		return
	}
	targetIdx := -1
	if strings.TrimSpace(req.ID) != "" {
		for i := range all {
			if all[i].ID == req.ID {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			s.mu.Unlock()
			finish("failed", "done", "not_found", "要更新的文档不存在："+req.ID, "", 0, false, false)
			return
		}
	} else {
		for i := range all {
			if all[i].Name == name && (req.ProjectID == "" || all[i].ProjectID == req.ProjectID) {
				targetIdx = i
			}
		}
	}
	if parseErr == nil {
		if targetIdx >= 0 {
			old := all[targetIdx]
			if old.SHA256 == shaHex && old.Status == "ready" {
				s.mu.Unlock()
				finish("completed", "done", "", "", old.ID, old.ChunkCount, true, false)
				return
			}
		}
		for i, doc := range all {
			if i == targetIdx {
				continue
			}
			if doc.SHA256 == shaHex && doc.Status == "ready" {
				s.mu.Unlock()
				finish("completed", "done", "", "", doc.ID, doc.ChunkCount, true, false)
				return
			}
		}
	}
	if targetIdx < 0 && len(all) >= knowledgeMaxDocs {
		s.mu.Unlock()
		finish("failed", "done", "doc_limit", "知识库文档数已达上限（500），请先删除不需要的", "", 0, false, false)
		return
	}
	nowMS := s.clock().UnixMilli()
	docID := candidateID
	if targetIdx >= 0 {
		docID = all[targetIdx].ID
	}
	doc := knowledgeDoc{
		ID: docID, Name: name, Kind: "text", SHA256: shaHex,
		SizeBytes: total, Created: nowMS, UpdatedAtMS: nowMS, ProjectID: req.ProjectID,
	}
	if targetIdx >= 0 {
		doc.Created = all[targetIdx].Created
	}
	if parsed != nil {
		doc.Kind = parsed.Kind
		doc.Pages = parsed.Pages
		doc.Warnings = parsed.Warnings
	}
	if parseErr != nil {
		// 失败可重试：同名文档复用同一失败记录（不新增计数）；已有 ready 文档保留旧版本。
		if targetIdx >= 0 {
			old := all[targetIdx]
			s.mu.Unlock()
			finish("failed", "done", parseErr.code, parseErr.msg, old.ID, old.ChunkCount, false, false)
			return
		}
		doc.Status = "failed"
		doc.Error, doc.ErrorCode = parseErr.msg, parseErr.code
		all = append(all, doc)
		if werr := s.write(all); werr != nil {
			s.mu.Unlock()
			code := knowledgeWriteErrCode(werr)
			msg := "知识库保存失败"
			if code == "knowledge_lock_timeout" {
				msg = "知识库文件正被其他进程写入，等待文件锁超时，请稍后重试"
			} else if code == "knowledge_limit_exceeded" {
				msg = "知识库文档数已达上限（500）"
			}
			finish("failed", "done", code, msg, "", 0, false, false)
			return
		}
		s.mu.Unlock()
		finish("failed", "done", parseErr.code, parseErr.msg, doc.ID, 0, false, false)
		return
	}
	reindexed := targetIdx >= 0
	if reindexed && all[targetIdx].ID != candidateID {
		doc.Chunks, doc.Content, doc.Chars = knowledgeBuildChunks(doc.ID, parsed.Blocks)
	} else {
		doc.Chunks, doc.Content, doc.Chars = chunks, content, chars
	}
	doc.ChunkCount = len(doc.Chunks)
	doc.Status = "ready"
	if reindexed {
		all[targetIdx] = doc
	} else {
		all = append(all, doc)
	}
	if werr := s.write(all); werr != nil {
		s.mu.Unlock()
		code := knowledgeWriteErrCode(werr)
		msg := "知识库保存失败"
		if code == "knowledge_lock_timeout" {
			msg = "知识库文件正被其他进程写入，等待文件锁超时，请稍后重试"
		} else if code == "knowledge_limit_exceeded" {
			msg = "知识库文档数已达上限（500）"
		}
		finish("failed", "done", code, msg, "", 0, false, false)
		return
	}
	syncRes := s.syncVectorsLocked(all)
	_ = syncRes
	s.mu.Unlock()
	finish("completed", "done", "", "", doc.ID, doc.ChunkCount, false, reindexed)
}

func (s *knowledgeStore) cancelKnowledgeImportJob(jobID string) (knowledgeImportJob, error) {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return knowledgeImportJob{}, errWith("invalid_args", "job_id 必填")
	}
	s.importMu.Lock()
	s.ensureImportJobsLocked()
	j := s.importJobs[jobID]
	if j == nil {
		s.importMu.Unlock()
		return knowledgeImportJob{}, errWith("job_not_found", "未找到导入任务："+jobID)
	}
	state, cancel, done := j.State, j.cancel, j.done
	if knowledgeImportJobTerminal(state) {
		snap := j.snapshot()
		s.importMu.Unlock()
		return snap, errWith("job_not_running", "导入任务已结束（当前状态："+state+"），无法取消")
	}
	s.importMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			snap, _ := s.knowledgeJobSnapshot(jobID)
			return snap, errWith("cancel_timeout", "取消已发出但任务尚未收尾，请稍后查询 import_status")
		}
	}
	snap, ok := s.knowledgeJobSnapshot(jobID)
	if !ok {
		return knowledgeImportJob{}, errWith("job_not_found", "未找到导入任务："+jobID)
	}
	return snap, nil
}

func (s *knowledgeStore) listKnowledgeImportJobs(limit int) []knowledgeImportJob {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.ensureImportJobsLocked()
	ids := append([]string{}, s.importOrder...)
	sort.SliceStable(ids, func(i, j int) bool {
		a, b := s.importJobs[ids[i]], s.importJobs[ids[j]]
		if a == nil || b == nil {
			return ids[i] < ids[j]
		}
		return a.StartedAtMS > b.StartedAtMS
	})
	out := make([]knowledgeImportJob, 0, limit)
	for _, id := range ids {
		if len(out) >= limit {
			break
		}
		if j := s.importJobs[id]; j != nil {
			out = append(out, j.snapshot())
		}
	}
	return out
}

func (s *knowledgeStore) actionKnowledgeImportStart(w http.ResponseWriter, emit func(any), q knowledgeRequest) {
	job, err := s.startKnowledgeImport(q)
	if err != nil {
		code, msg, _ := splitKnowledgeErr(err)
		status := 400
		switch code {
		case "too_large":
			status = 413
		case "disk_full", "disk_check_failed":
			status = 507
		case "file_not_found":
			status = 400
		case "import_lock_timeout":
			status = 409
		case "import_persist_failed":
			status = 500
		}
		knowledgeFail(w, status, code, msg)
		return
	}
	emit(map[string]any{"ok": true, "job_id": job.JobID, "job": job})
}

func (s *knowledgeStore) actionKnowledgeImportStatus(emit func(any), q knowledgeRequest) {
	id := strings.TrimSpace(q.JobID)
	if id != "" {
		j, ok := s.knowledgeJobSnapshot(id)
		if !ok {
			emit(map[string]any{"ok": false, "code": "job_not_found", "error": "未找到导入任务：" + id})
			return
		}
		resp := map[string]any{"ok": true, "job": j}
		s.importMu.Lock()
		pe := s.importPersistErr
		s.importMu.Unlock()
		if pe != "" {
			resp["persist_error"] = pe
		}
		emit(resp)
		return
	}
	s.importMu.Lock()
	persistErr, recoveredFile := s.importPersistErr, s.importRecoveredFile
	s.importMu.Unlock()
	jobs := s.listKnowledgeImportJobs(q.Limit)
	active := 0
	for _, j := range jobs {
		if j.State == "queued" || j.State == "running" {
			active++
		}
	}
	resp := map[string]any{"ok": true, "jobs": jobs, "count": len(jobs), "active": active}
	if persistErr != "" {
		resp["persist_error"] = persistErr
	}
	if recoveredFile != "" {
		resp["recovered"] = true
		resp["recovered_file"] = recoveredFile
	}
	emit(resp)
}

func (s *knowledgeStore) actionKnowledgeImportCancel(emit func(any), q knowledgeRequest) {
	job, err := s.cancelKnowledgeImportJob(q.JobID)
	if err != nil {
		code, msg, _ := splitKnowledgeErr(err)
		emit(map[string]any{"ok": false, "code": code, "error": msg, "job": job})
		return
	}
	emit(map[string]any{"ok": true, "job": job})
}

func splitKnowledgeErr(err error) (code, msg string, ok bool) {
	if err == nil {
		return "", "", false
	}
	s := err.Error()
	if i := strings.Index(s, ": "); i > 0 {
		code = s[:i]
		if !strings.ContainsAny(code, " \t\n") {
			return code, s[i+2:], true
		}
	}
	return "error", s, false
}
