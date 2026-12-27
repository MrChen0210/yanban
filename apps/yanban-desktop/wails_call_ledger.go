package main

// BATCH10: 统一外部调用账本（连接器 + 模型）。
// BATCH11: kind 扩展为 connector|model|oauth_refresh|skill_market|browser|update，
// 覆盖 OAuth 令牌刷新、技能市场下载、浏览器抓取、更新检查/下载；凭据与响应正文绝不入账本。
// 每次外部调用记录 provider/model/耗时/状态/错误码/token 用量（无真实 usage 标 unknown，不编造）、
// 尝试次数/重试次数与最终结果；账本按条数与字节双上限裁剪最旧（有界轮转），落盘走原子写并加路径锁；
// 只写入白名单字段（不写参数、响应体、凭据/key/token），错误与自由文本统一脱敏。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	callLedgerFormat           = "yanban-call-ledger"
	callLedgerVersion          = 1
	callLedgerMaxEntries       = 500
	callLedgerMaxBytes         = 512 << 10
	callLedgerHardMaxBytes     = 2 << 20
	callLedgerMaxTextRunes     = 200
	callLedgerFileDefaultLimit = 100
)

type callLedgerEntry struct {
	ID                string `json:"id"`
	Kind              string `json:"kind"` // connector|model|oauth_refresh|skill_market|browser|update
	Provider          string `json:"provider"`
	Model             string `json:"model,omitempty"`
	ConnectorID       string `json:"connector_id,omitempty"`
	Tool              string `json:"tool,omitempty"`
	Task              string `json:"task,omitempty"`
	Agent             string `json:"agent,omitempty"`
	StartedAtMS       int64  `json:"started_at_ms"`
	FinishedAtMS      int64  `json:"finished_at_ms"`
	DurationMS        int64  `json:"duration_ms"`
	Status            string `json:"status"`
	FinalResult       string `json:"final_result"`
	Success           bool   `json:"success"`
	ErrorCode         string `json:"error_code,omitempty"`
	Error             string `json:"error,omitempty"`
	Attempts          int    `json:"attempts"`
	Retries           int    `json:"retries"`
	UpstreamCalled    bool   `json:"upstream_called"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	TotalTokens       int64  `json:"total_tokens"`
	UsageSource       string `json:"usage_source"` // provider|estimated|unknown
	ResponseTruncated bool   `json:"response_truncated,omitempty"`
	TokenRefreshed    bool   `json:"token_refreshed,omitempty"`
	// BATCH16: 思考等级真实传参标注（requested/applied/source/note；无 usage 时仍如实记录）。
	ReasoningEffort  string `json:"reasoning_effort,omitempty"`
	ReasoningApplied string `json:"reasoning_applied,omitempty"`
	ReasoningSource  string `json:"reasoning_source,omitempty"`
	ReasoningNote    string `json:"reasoning_note,omitempty"`
}

type callLedgerFile struct {
	Format  string            `json:"format"`
	Version int               `json:"version"`
	Entries []callLedgerEntry `json:"entries"`
}

type callLedgerFilter struct {
	Kind        string
	Provider    string
	Model       string
	ConnectorID string
	Status      string
	Task        string
	SinceMS     int64
	Limit       int
}

func callLedgerPath(stateDir string) string {
	return filepath.Join(stateDir, "call-ledger.json")
}

func callLedgerCleanText(s string, secrets ...string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = privacySanitizeMessage(s, secrets...)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > callLedgerMaxTextRunes {
		rr := []rune(s)
		s = string(rr[:callLedgerMaxTextRunes])
	}
	return s
}

func callLedgerErrCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, r := range s {
		if !(r == '_' || r == '-' || r == '.' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return ""
		}
	}
	return s
}

func callLedgerNewID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("cl-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// callLedgerRecord 记录一次外部调用（BATCH11 新增四类统一入口）。
// 只落白名单字段，error/msg 走 callLedgerCleanText 脱敏截断，绝不传入响应正文或凭据原值。
func callLedgerRecord(stateDir, kind, provider, connectorID, tool, task, status, finalResult, errCode, errMsg string,
	started, finished time.Time, success, upstreamCalled bool, attempts int) {
	if strings.TrimSpace(stateDir) == "" {
		return
	}
	if finished.Before(started) {
		finished = started
	}
	if finalResult == "" {
		finalResult = status
	}
	if status == "" {
		status = "failed"
	}
	entry := callLedgerEntry{
		Kind: kind, Provider: provider, ConnectorID: connectorID, Tool: tool, Task: task,
		StartedAtMS: started.UnixMilli(), FinishedAtMS: finished.UnixMilli(),
		DurationMS: finished.Sub(started).Milliseconds(), Status: status, FinalResult: finalResult,
		Success: success, ErrorCode: errCode, Error: errMsg,
		Attempts: attempts, UpstreamCalled: upstreamCalled, UsageSource: "unknown",
	}
	_ = appendCallLedger(stateDir, entry, 0, 0)
}

func callLedgerKindAllowed(kind string) bool {
	switch kind {
	case "connector", "model", "oauth_refresh", "skill_market", "browser", "update", "unknown":
		return true
	}
	return false
}

func callLedgerNormalizeEntry(e *callLedgerEntry) {
	e.ID = callLedgerCleanText(e.ID)
	if e.ID == "" {
		e.ID = callLedgerNewID()
	}
	e.Kind = callLedgerCleanText(e.Kind)
	if !callLedgerKindAllowed(e.Kind) {
		e.Kind = "unknown"
	}
	e.Provider = callLedgerCleanText(e.Provider)
	e.Model = callLedgerCleanText(e.Model)
	e.ConnectorID = callLedgerCleanText(e.ConnectorID)
	e.Tool = callLedgerCleanText(e.Tool)
	e.Task = callLedgerCleanText(e.Task)
	e.Agent = callLedgerCleanText(e.Agent)
	e.Status = callLedgerCleanText(e.Status)
	if code := callLedgerErrCode(e.Status); code != "" {
		e.Status = code
	} else if e.Status == "" {
		e.Status = "unknown"
	}
	e.FinalResult = callLedgerCleanText(e.FinalResult)
	if code := callLedgerErrCode(e.FinalResult); code != "" {
		e.FinalResult = code
	}
	if e.FinalResult == "" {
		e.FinalResult = e.Status
	}
	if code := callLedgerErrCode(e.ErrorCode); code != "" {
		e.ErrorCode = code
	} else {
		e.ErrorCode = ""
	}
	e.Error = callLedgerCleanText(e.Error)
	e.ReasoningEffort = callLedgerCleanText(e.ReasoningEffort)
	e.ReasoningApplied = callLedgerCleanText(e.ReasoningApplied)
	e.ReasoningSource = callLedgerCleanText(e.ReasoningSource)
	e.ReasoningNote = callLedgerCleanText(e.ReasoningNote)
	if e.StartedAtMS <= 0 {
		e.StartedAtMS = time.Now().UnixMilli()
	}
	if e.FinishedAtMS <= 0 {
		e.FinishedAtMS = e.StartedAtMS
	}
	if e.FinishedAtMS < e.StartedAtMS {
		e.FinishedAtMS = e.StartedAtMS
	}
	if e.DurationMS < 0 {
		e.DurationMS = 0
	}
	if e.DurationMS > 24*60*60*1000 {
		e.DurationMS = 24 * 60 * 60 * 1000
	}
	if e.Attempts < 0 {
		e.Attempts = 0
	}
	if e.Attempts > 100 {
		e.Attempts = 100
	}
	if e.UpstreamCalled && e.Attempts == 0 {
		e.Attempts = 1
	}
	e.Retries = 0
	if e.Attempts > 1 {
		e.Retries = e.Attempts - 1
	}
	if e.InputTokens < 0 || e.OutputTokens < 0 {
		e.InputTokens, e.OutputTokens = 0, 0
	}
	if e.UsageSource != "provider" {
		if e.UsageSource != "estimated" {
			e.UsageSource = "unknown"
		}
		e.InputTokens, e.OutputTokens = 0, 0
	}
	if e.UsageSource == "provider" && e.InputTokens == 0 && e.OutputTokens == 0 {
		e.UsageSource = "unknown"
	}
	e.TotalTokens = e.InputTokens + e.OutputTokens
}

func callLedgerValidEntry(e callLedgerEntry) bool {
	return e.ID != "" && callLedgerKindAllowed(e.Kind) &&
		e.StartedAtMS > 0 && e.FinishedAtMS >= e.StartedAtMS && e.DurationMS >= 0 &&
		e.Attempts >= 0 && e.Retries >= 0 && e.InputTokens >= 0 && e.OutputTokens >= 0 &&
		e.TotalTokens == e.InputTokens+e.OutputTokens &&
		(e.UsageSource == "provider" || e.UsageSource == "estimated" || e.UsageSource == "unknown")
}

func readCallLedger(path string) (callLedgerFile, int64, error) {
	var lf callLedgerFile
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return callLedgerFile{Format: callLedgerFormat, Version: callLedgerVersion, Entries: []callLedgerEntry{}}, 0, nil
	}
	if err != nil {
		return lf, 0, err
	}
	if info.Size() > callLedgerHardMaxBytes {
		return lf, info.Size(), errors.New("call_ledger_oversize")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return lf, 0, err
	}
	if len(raw) > callLedgerHardMaxBytes || json.Unmarshal(raw, &lf) != nil ||
		lf.Format != callLedgerFormat || lf.Version != callLedgerVersion {
		return callLedgerFile{}, int64(len(raw)), errors.New("call_ledger_corrupt")
	}
	if lf.Entries == nil {
		lf.Entries = []callLedgerEntry{}
	}
	if len(lf.Entries) > callLedgerMaxEntries*2 {
		return callLedgerFile{}, int64(len(raw)), errors.New("call_ledger_corrupt")
	}
	for _, e := range lf.Entries {
		if !callLedgerValidEntry(e) {
			return callLedgerFile{}, int64(len(raw)), errors.New("call_ledger_corrupt")
		}
	}
	return lf, int64(len(raw)), nil
}

// appendCallLedger 追加一条账本记录；fail-closed：若现有账本损坏不覆盖，旁路备份后返回错误。
func appendCallLedger(stateDir string, entry callLedgerEntry, maxEntries, maxBytes int) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("call ledger state dir empty")
	}
	if maxEntries <= 0 {
		maxEntries = callLedgerMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = callLedgerMaxBytes
	}
	if maxBytes > callLedgerHardMaxBytes {
		maxBytes = callLedgerHardMaxBytes
	}
	callLedgerNormalizeEntry(&entry)
	path := callLedgerPath(stateDir)
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	lf, _, err := readCallLedger(path)
	if err != nil {
		if strings.Contains(err.Error(), "call_ledger_corrupt") || strings.Contains(err.Error(), "call_ledger_oversize") {
			_, _ = durableBackupCorruptCopyLocked(path, time.Now)
		}
		return err
	}
	lf.Format, lf.Version = callLedgerFormat, callLedgerVersion
	lf.Entries = append(lf.Entries, entry)
	if len(lf.Entries) > maxEntries {
		lf.Entries = append([]callLedgerEntry{}, lf.Entries[len(lf.Entries)-maxEntries:]...)
	}
	encode := func(entries []callLedgerEntry) ([]byte, error) {
		return json.Marshal(callLedgerFile{Format: callLedgerFormat, Version: callLedgerVersion, Entries: entries})
	}
	raw, err := encode(lf.Entries)
	if err != nil {
		return err
	}
	// 字节上限轮转：裁剪最旧条目；只剩一条仍超限时缩小其自由文本字段，绝不无界落盘。
	for len(raw) > maxBytes && len(lf.Entries) > 1 {
		drop := 1
		if len(raw) > maxBytes*2 {
			drop = len(lf.Entries) / 4
			if drop < 1 {
				drop = 1
			}
		}
		lf.Entries = append([]callLedgerEntry{}, lf.Entries[drop:]...)
		raw, err = encode(lf.Entries)
		if err != nil {
			return err
		}
	}
	for len(raw) > maxBytes && len(lf.Entries) == 1 {
		e := lf.Entries[0]
		e.Error = ""
		e.Task = ""
		e.Tool = ""
		e.ConnectorID = ""
		e.Model = ""
		e.Provider = ""
		e.ErrorCode = ""
		e.Error = ""
		lf.Entries[0] = e
		raw, err = encode(lf.Entries)
		if err != nil {
			return err
		}
		if len(raw) > maxBytes {
			lf.Entries = []callLedgerEntry{}
			raw, _ = encode(lf.Entries)
			break
		}
	}
	return durableAtomicWriteLocked(path, raw, 0o600)
}

func (s *ecosystemService) actionCallLedger(raw json.RawMessage) (any, bool, error) {
	f, err := callLedgerFilterFromRaw(raw)
	if err != nil {
		return nil, true, err
	}
	dir := filepath.Dir(s.path)
	out, err := queryCallLedger(dir, f)
	if err != nil {
		return nil, true, err
	}
	return out, true, nil
}

func queryCallLedger(stateDir string, f callLedgerFilter) (map[string]any, error) {
	path := callLedgerPath(stateDir)
	lf, fileBytes, err := readCallLedger(path)
	if err != nil {
		if strings.Contains(err.Error(), "call_ledger_corrupt") || strings.Contains(err.Error(), "call_ledger_oversize") {
			_, _ = durableBackupCorruptCopy(path, time.Now)
			return nil, fmt.Errorf("call_ledger_corrupt: %v", err)
		}
		if errors.Is(err, os.ErrNotExist) {
			lf = callLedgerFile{Format: callLedgerFormat, Version: callLedgerVersion, Entries: []callLedgerEntry{}}
		} else {
			return nil, err
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = callLedgerFileDefaultLimit
	}
	if limit > callLedgerMaxEntries {
		limit = callLedgerMaxEntries
	}
	matched := make([]callLedgerEntry, 0, len(lf.Entries))
	for _, e := range lf.Entries {
		if f.Kind != "" && e.Kind != f.Kind {
			continue
		}
		if f.Provider != "" && e.Provider != f.Provider {
			continue
		}
		if f.Model != "" && e.Model != f.Model {
			continue
		}
		if f.ConnectorID != "" && e.ConnectorID != f.ConnectorID {
			continue
		}
		if f.Status != "" && e.Status != f.Status && e.FinalResult != f.Status {
			continue
		}
		if f.Task != "" && e.Task != f.Task {
			continue
		}
		if f.SinceMS > 0 && e.StartedAtMS < f.SinceMS {
			continue
		}
		matched = append(matched, e)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].StartedAtMS != matched[j].StartedAtMS {
			return matched[i].StartedAtMS > matched[j].StartedAtMS
		}
		return matched[i].ID > matched[j].ID
	})
	total := len(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return map[string]any{
		"ok": true, "format": callLedgerFormat, "version": callLedgerVersion,
		"entries": matched, "count": len(matched), "total": total,
		"max_entries": callLedgerMaxEntries, "max_bytes": callLedgerMaxBytes,
		"file_bytes": fileBytes, "rotation": "trim_oldest_by_entries_and_bytes",
		"usage_source_policy": "provider=上游真实返回；unknown=上游未返回用量，不编造精确token",
	}, nil
}

func callLedgerFilterFromRaw(raw json.RawMessage) (callLedgerFilter, error) {
	var in struct {
		Kind        string `json:"kind"`
		Provider    string `json:"provider"`
		Model       string `json:"model"`
		ConnectorID string `json:"connector_id"`
		Status      string `json:"status"`
		Task        string `json:"task"`
		SinceMS     int64  `json:"since_ms"`
		Limit       int    `json:"limit"`
	}
	if len(strings.TrimSpace(string(raw))) > 0 && strings.TrimSpace(string(raw)) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return callLedgerFilter{}, errWith("invalid_args", "调用账本查询参数必须是合法 JSON 对象")
		}
	}
	return callLedgerFilter{Kind: strings.TrimSpace(in.Kind), Provider: strings.TrimSpace(in.Provider),
		Model: strings.TrimSpace(in.Model), ConnectorID: strings.TrimSpace(in.ConnectorID),
		Status: strings.TrimSpace(in.Status), Task: strings.TrimSpace(in.Task), SinceMS: in.SinceMS, Limit: in.Limit}, nil
}
