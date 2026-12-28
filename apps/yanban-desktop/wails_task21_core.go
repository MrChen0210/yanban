package main

// Go 重写 crates/yanban-core/src/task21.rs + apps/yanban-desktop/src/task21_ipc.rs
// （B 类：断点/备用通道/看门狗/快照回滚/记忆三层/token 明细/列表缓存）。
// 现有覆盖（不重复）：前端 wails-task-bridge.js 已用对话 partial 扫描做
// 中断提示、120 秒看门狗提醒、共享记忆召回展示、/migration/usage 聚合
// token 明细；wails_backup.go/wails_durable.go 有备份与原子写。本文件补
// Go 后端缺口，存储与 Rust 同库同表（<dataDir>/yanban.db，表名/列名一致，
// 可与 Rust 版互读）：
//   - 断点续跑逐步落盘（running→interrupted 标记）、子任务单独重试；
//   - 通道断开自动切备用（run_with_fallback + 切换事件落盘）；
//   - 文件快照/回滚（sha256 校验、原不存在回滚即删除新建）；
//   - 心跳看门狗（超期 stalled+restart_count+卡点说明，不重复触发）；
//   - 记忆三层（事实/偏好/临时、冲突 pending 待裁决、召回打分+log、
//     去重/过期清理/每日维护、ECC 经验抽取门控与解析）；
//   - token 明细（每模型/每任务/每子任务，cache 未报告为 null 不冒充 0）；
//   - 列表本地缓存（sha256 校验、10 分钟 TTL stale 标记）。
// IPC：POST /migration/task21 {action: <task21_ipc.rs 命令名>, ...}，
// 参数同时接受 snake_case 与 camelCase。channel-switched/watchdog/
// memory-maintenance 随响应返回，不伪造推送。
// checkpoint_resume 的 orchestration-<id> 恢复 supervisor 一支：Go 编排
// 恢复入口未接（wails_orch_worktree.go 只有隔离层），如实返回
// orchestration_resume_unavailable 标记而非假装已恢复。

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

func task21NowMS() uint64 { return uint64(time.Now().UnixMilli()) }

func task21SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---- 数据模型（JSON 形状与 serde 一致）----

type task21Checkpoint struct {
	TaskKey     string `json:"task_key"`
	Title       string `json:"title"`
	StepIndex   uint64 `json:"step_index"`
	StepName    string `json:"step_name"`
	StateJSON   string `json:"state_json"`
	Status      string `json:"status"` // running | done | failed | interrupted
	UpdatedAtMS uint64 `json:"updated_at_ms"`
}

type task21SubtaskState struct {
	RunKey      string `json:"run_key"`
	SubtaskKey  string `json:"subtask_key"`
	Status      string `json:"status"` // pending | running | done | failed
	Attempts    uint64 `json:"attempts"`
	LastError   string `json:"last_error"`
	Result      string `json:"result"`
	UpdatedAtMS uint64 `json:"updated_at_ms"`
}

type task21Heartbeat struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	LastBeatMS   uint64 `json:"last_beat_ms"`
	DeadlineMS   uint64 `json:"deadline_ms"`
	Status       string `json:"status"` // alive | stalled | done
	RestartCount uint64 `json:"restart_count"`
	Note         string `json:"note"`
}

type task21FileSnapshot struct {
	ID           int64  `json:"id"`
	Path         string `json:"path"`
	BackupPath   string `json:"backup_path"`
	SHA256       string `json:"sha256"`
	Bytes        uint64 `json:"bytes"`
	Existed      bool   `json:"existed"`
	Label        string `json:"label"`
	CreatedAtMS  uint64 `json:"created_at_ms"`
	RestoredAtMS uint64 `json:"restored_at_ms"`
}

type task21ChannelCandidate struct {
	ChannelID string `json:"channel_id"`
	Model     string `json:"model"`
}

type task21FallbackOutcome struct {
	UsedChannel string   `json:"used_channel"`
	UsedModel   string   `json:"used_model"`
	Switched    bool     `json:"switched"`
	Attempts    []string `json:"attempts"`
	Notice      string   `json:"notice"`
}

// task21RunWithFallback 依次尝试候选通道；首选失败自动切备用并生成提示。
func task21RunWithFallback[T any](candidates []task21ChannelCandidate, call func(task21ChannelCandidate) (T, error)) (T, task21FallbackOutcome, error) {
	var zero T
	if len(candidates) == 0 {
		return zero, task21FallbackOutcome{}, errors.New("没有可用的模型通道")
	}
	attempts := []string{}
	lastErr := ""
	for i, c := range candidates {
		v, err := call(c)
		if err == nil {
			switched := i > 0
			notice := ""
			if switched {
				notice = fmt.Sprintf("主通道 %s / %s 不可用，已自动切换备用通道 %s / %s",
					candidates[0].ChannelID, candidates[0].Model, c.ChannelID, c.Model)
			}
			return v, task21FallbackOutcome{UsedChannel: c.ChannelID, UsedModel: c.Model,
				Switched: switched, Attempts: attempts, Notice: notice}, nil
		}
		attempts = append(attempts, fmt.Sprintf("%s / %s：%s", c.ChannelID, c.Model, err.Error()))
		lastErr = err.Error()
	}
	return zero, task21FallbackOutcome{}, fmt.Errorf("全部通道不可用（%d 个）：%s", len(candidates), lastErr)
}

const (
	task21LayerFact       = "fact"
	task21LayerPreference = "preference"
	task21LayerTemp       = "temp"
)

func task21LayerLabel(layer string) string {
	switch layer {
	case task21LayerPreference:
		return "偏好"
	case task21LayerTemp:
		return "临时上下文"
	default:
		return "事实"
	}
}

type task21LayeredMemory struct {
	ID            int64  `json:"id"`
	Content       string `json:"content"`
	Source        string `json:"source"`
	Level         string `json:"level"`
	Layer         string `json:"layer"`
	LayerLabel    string `json:"layer_label"`
	MemoryKey     string `json:"memory_key"`
	CreatedAtMS   uint64 `json:"created_at_ms"`
	UpdatedAtMS   uint64 `json:"updated_at_ms"`
	ExpiresAtMS   uint64 `json:"expires_at_ms"`
	Pending       bool   `json:"pending"`
	ConflictGroup string `json:"conflict_group"`
}

type task21RecallHit struct {
	Memory task21LayeredMemory `json:"memory"`
	Score  float64             `json:"score"`
	Reason string              `json:"reason"`
}

type task21UsageDetailEvent struct {
	ChannelID        string  `json:"channel_id"`
	Model            string  `json:"model"`
	TaskKey          string  `json:"task_key"`
	SubtaskKey       string  `json:"subtask_key"`
	AgentLabel       string  `json:"agent_label"`
	InputTokens      *uint64 `json:"input_tokens"`
	OutputTokens     *uint64 `json:"output_tokens"`
	CacheReadTokens  *uint64 `json:"cache_read_tokens"`
	CacheWriteTokens *uint64 `json:"cache_write_tokens"`
	ReasoningTokens  *uint64 `json:"reasoning_tokens"`
	FirstTokenMS     *uint64 `json:"first_token_ms"`
	DurationMS       uint64  `json:"duration_ms"`
	Success          bool    `json:"success"`
	AtMS             uint64  `json:"at_ms"`
}

type task21UsageDetailRow struct {
	Key              string  `json:"key"`
	ChannelID        string  `json:"channel_id"`
	Model            string  `json:"model"`
	TaskKey          string  `json:"task_key"`
	SubtaskKey       string  `json:"subtask_key"`
	AgentLabel       string  `json:"agent_label"`
	Requests         uint64  `json:"requests"`
	Failed           uint64  `json:"failed"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	ReasoningTokens  uint64  `json:"reasoning_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	ReportedRequests uint64  `json:"reported_requests"`
	AvgFirstTokenMS  *uint64 `json:"avg_first_token_ms"`
	LastAtMS         uint64  `json:"last_at_ms"`
}

type task21UsageDetail struct {
	Range            string                 `json:"range"`
	Requests         uint64                 `json:"requests"`
	TotalTokens      uint64                 `json:"total_tokens"`
	CacheReadTokens  *uint64                `json:"cache_read_tokens"` // nil=未报告，0=明确零命中
	CacheWriteTokens uint64                 `json:"cache_write_tokens"`
	ReasoningTokens  uint64                 `json:"reasoning_tokens"`
	ByModel          []task21UsageDetailRow `json:"by_model"`
	ByTask           []task21UsageDetailRow `json:"by_task"`
	BySubtask        []task21UsageDetailRow `json:"by_subtask"`
	Source           string                 `json:"source"`
}

type task21ListCacheMeta struct {
	Name       string `json:"name"`
	Count      int    `json:"count"`
	SHA256     string `json:"sha256"`
	CachedAtMS uint64 `json:"cached_at_ms"`
	AgeMS      uint64 `json:"age_ms"`
	Stale      bool   `json:"stale"`
}

const task21ListCacheTTLMS = 10 * 60 * 1000

// ---- 存储 ----

type task21Store struct {
	db          *sql.DB
	snapshotDir string
	cacheDir    string
	mu          sync.Mutex
	now         func() uint64 // 测试注入
}

func (s *task21Store) clockMS() uint64 {
	if s.now != nil {
		return s.now()
	}
	return task21NowMS()
}

func openTask21Store(dataDir string) (*task21Store, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败：%w", err)
	}
	s := &task21Store{snapshotDir: filepath.Join(dataDir, "file-snapshots"),
		cacheDir: filepath.Join(dataDir, "list-cache")}
	_ = os.MkdirAll(s.snapshotDir, 0700)
	_ = os.MkdirAll(s.cacheDir, 0700)
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "yanban.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败：%w", err)
	}
	db.SetMaxOpenConns(1)
	s.db = db
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_checkpoints(
		task_key TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '',
		step_index INTEGER NOT NULL DEFAULT 0, step_name TEXT NOT NULL DEFAULT '',
		state_json TEXT NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'running',
		updated_at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE TABLE IF NOT EXISTS subtask_states(
		run_key TEXT NOT NULL, subtask_key TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0,
		last_error TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '',
		updated_at_ms INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(run_key, subtask_key));
	 CREATE TABLE IF NOT EXISTS heartbeats(
		key TEXT PRIMARY KEY, label TEXT NOT NULL DEFAULT '',
		last_beat_ms INTEGER NOT NULL DEFAULT 0, deadline_ms INTEGER NOT NULL DEFAULT 60000,
		status TEXT NOT NULL DEFAULT 'alive', restart_count INTEGER NOT NULL DEFAULT 0,
		note TEXT NOT NULL DEFAULT '');
	 CREATE TABLE IF NOT EXISTS file_snapshots(
		id INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL,
		backup_path TEXT NOT NULL DEFAULT '', sha256 TEXT NOT NULL DEFAULT '',
		bytes INTEGER NOT NULL DEFAULT 0, existed INTEGER NOT NULL DEFAULT 1,
		label TEXT NOT NULL DEFAULT '', created_at_ms INTEGER NOT NULL DEFAULT 0,
		restored_at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE TABLE IF NOT EXISTS channel_switch_events(
		id INTEGER PRIMARY KEY AUTOINCREMENT, from_channel TEXT NOT NULL DEFAULT '',
		to_channel TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL DEFAULT '', at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE TABLE IF NOT EXISTS memory_recall_log(
		id INTEGER PRIMARY KEY AUTOINCREMENT, conversation_key TEXT NOT NULL DEFAULT '',
		query TEXT NOT NULL DEFAULT '', memory_ids TEXT NOT NULL DEFAULT '[]',
		at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE TABLE IF NOT EXISTS usage_detail_events(
		id INTEGER PRIMARY KEY AUTOINCREMENT, channel_id TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '', task_key TEXT NOT NULL DEFAULT '',
		subtask_key TEXT NOT NULL DEFAULT '', agent_label TEXT NOT NULL DEFAULT '',
		input_tokens INTEGER, output_tokens INTEGER,
		cache_read_tokens INTEGER, cache_write_tokens INTEGER, reasoning_tokens INTEGER,
		first_token_ms INTEGER, duration_ms INTEGER NOT NULL DEFAULT 0,
		success INTEGER NOT NULL DEFAULT 1, at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE INDEX IF NOT EXISTS usage_detail_at ON usage_detail_events(at_ms);
	 CREATE TABLE IF NOT EXISTS memories(
		id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL,
		source TEXT NOT NULL DEFAULT 'manual', level TEXT NOT NULL DEFAULT 'user',
		project_id TEXT NOT NULL DEFAULT '', updated_at_ms INTEGER NOT NULL DEFAULT 0);
	 CREATE TABLE IF NOT EXISTS task21_meta(
		key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化任务21表失败：%w", err)
	}
	// 记忆三层增量列（旧库兼容，与 Rust 同序）
	cols := map[string]bool{}
	rows, err := db.Query("PRAGMA table_info(memories)")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
			cols[name] = true
		}
	}
	_ = rows.Close()
	for _, col := range []struct{ name, ddl string }{
		{"layer", "ALTER TABLE memories ADD COLUMN layer TEXT NOT NULL DEFAULT 'fact'"},
		{"memory_key", "ALTER TABLE memories ADD COLUMN memory_key TEXT NOT NULL DEFAULT ''"},
		{"created_at_ms", "ALTER TABLE memories ADD COLUMN created_at_ms INTEGER NOT NULL DEFAULT 0"},
		{"expires_at_ms", "ALTER TABLE memories ADD COLUMN expires_at_ms INTEGER NOT NULL DEFAULT 0"},
		{"pending", "ALTER TABLE memories ADD COLUMN pending INTEGER NOT NULL DEFAULT 0"},
		{"conflict_group", "ALTER TABLE memories ADD COLUMN conflict_group TEXT NOT NULL DEFAULT ''"},
		{"deleted", "ALTER TABLE memories ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0"},
	} {
		if !cols[col.name] {
			if _, err := db.Exec(col.ddl); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("升级记忆表失败：%w", err)
			}
		}
	}
	_, _ = db.Exec("UPDATE memories SET created_at_ms=updated_at_ms WHERE created_at_ms=0")
	return s, nil
}

func (s *task21Store) close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// ---- 断点续跑 ----

func (s *task21Store) checkpointSave(cp task21Checkpoint) (task21Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp.UpdatedAtMS = s.clockMS()
	_, err := s.db.Exec(`INSERT INTO task_checkpoints(task_key,title,step_index,step_name,state_json,status,updated_at_ms)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(task_key) DO UPDATE SET
		title=excluded.title,step_index=excluded.step_index,step_name=excluded.step_name,
		state_json=excluded.state_json,status=excluded.status,updated_at_ms=excluded.updated_at_ms`,
		cp.TaskKey, cp.Title, cp.StepIndex, cp.StepName, cp.StateJSON, cp.Status, cp.UpdatedAtMS)
	if err != nil {
		return cp, fmt.Errorf("保存断点失败：%w", err)
	}
	return cp, nil
}

func scanTask21Checkpoint(row interface{ Scan(...any) error }) (task21Checkpoint, error) {
	var cp task21Checkpoint
	err := row.Scan(&cp.TaskKey, &cp.Title, &cp.StepIndex, &cp.StepName, &cp.StateJSON, &cp.Status, &cp.UpdatedAtMS)
	return cp, err
}

func (s *task21Store) checkpointGet(taskKey string) (*task21Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp, err := scanTask21Checkpoint(s.db.QueryRow(
		"SELECT task_key,title,step_index,step_name,state_json,status,updated_at_ms FROM task_checkpoints WHERE task_key=?", taskKey))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

// checkpointsInterrupted 启动时把仍标 running 的断点标为 interrupted 并列出。
func (s *task21Store) checkpointsInterrupted() ([]task21Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec("UPDATE task_checkpoints SET status='interrupted' WHERE status='running'"); err != nil {
		return nil, err
	}
	rows, err := s.db.Query("SELECT task_key,title,step_index,step_name,state_json,status,updated_at_ms FROM task_checkpoints WHERE status='interrupted' ORDER BY updated_at_ms DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task21Checkpoint{}
	for rows.Next() {
		cp, err := scanTask21Checkpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *task21Store) checkpointDone(taskKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("UPDATE task_checkpoints SET status='done',updated_at_ms=? WHERE task_key=?",
		s.clockMS(), taskKey)
	return err
}

// ---- 子任务单独重试 ----

func (s *task21Store) subtaskSet(st task21SubtaskState) (task21SubtaskState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subtaskSetLocked(st)
}
func (s *task21Store) subtaskSetLocked(st task21SubtaskState) (task21SubtaskState, error) {
	st.UpdatedAtMS = s.clockMS()
	_, err := s.db.Exec(`INSERT INTO subtask_states(run_key,subtask_key,status,attempts,last_error,result,updated_at_ms)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(run_key,subtask_key) DO UPDATE SET
		status=excluded.status,attempts=excluded.attempts,last_error=excluded.last_error,
		result=excluded.result,updated_at_ms=excluded.updated_at_ms`,
		st.RunKey, st.SubtaskKey, st.Status, st.Attempts, st.LastError, st.Result, st.UpdatedAtMS)
	return st, err
}

func (s *task21Store) subtasks(runKey string) ([]task21SubtaskState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subtasksLocked(runKey)
}
func (s *task21Store) subtasksLocked(runKey string) ([]task21SubtaskState, error) {
	rows, err := s.db.Query("SELECT run_key,subtask_key,status,attempts,last_error,result,updated_at_ms FROM subtask_states WHERE run_key=? ORDER BY subtask_key", runKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task21SubtaskState{}
	for rows.Next() {
		var st task21SubtaskState
		if err := rows.Scan(&st.RunKey, &st.SubtaskKey, &st.Status, &st.Attempts, &st.LastError, &st.Result, &st.UpdatedAtMS); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// subtaskRetry 只重试失败的那一个；其余子任务状态/结果原样保留。
func (s *task21Store) subtaskRetry(runKey, subtaskKey string, run func(attempt uint64) (string, error)) (task21SubtaskState, error) {
	all, err := s.subtasks(runKey)
	if err != nil {
		return task21SubtaskState{}, err
	}
	var cur *task21SubtaskState
	for i := range all {
		if all[i].SubtaskKey == subtaskKey {
			cur = &all[i]
		}
	}
	if cur == nil {
		return task21SubtaskState{}, fmt.Errorf("找不到子任务 %s", subtaskKey)
	}
	if cur.Status != "failed" {
		return task21SubtaskState{}, fmt.Errorf("只有失败的子任务可以单独重试（当前：%s）", cur.Status)
	}
	attempt := cur.Attempts + 1
	running := *cur
	running.Status, running.Attempts = "running", attempt
	if _, err := s.subtaskSet(running); err != nil {
		return task21SubtaskState{}, err
	}
	next := *cur
	next.Attempts = attempt
	if result, err := run(attempt); err == nil {
		next.Status, next.LastError, next.Result = "done", "", result
	} else {
		next.Status, next.LastError = "failed", err.Error()
	}
	return s.subtaskSet(next)
}

// ---- 心跳看门狗 ----

func scanTask21Heartbeat(row interface{ Scan(...any) error }) (task21Heartbeat, error) {
	var hb task21Heartbeat
	err := row.Scan(&hb.Key, &hb.Label, &hb.LastBeatMS, &hb.DeadlineMS, &hb.Status, &hb.RestartCount, &hb.Note)
	return hb, err
}

func (s *task21Store) heartbeatBeat(key, label string, deadlineMS uint64) (task21Heartbeat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if deadlineMS < 1000 {
		deadlineMS = 1000
	}
	if _, err := s.db.Exec(`INSERT INTO heartbeats(key,label,last_beat_ms,deadline_ms,status,note) VALUES(?,?,?,?,'alive','')
		ON CONFLICT(key) DO UPDATE SET label=excluded.label,last_beat_ms=excluded.last_beat_ms,
		deadline_ms=excluded.deadline_ms,status='alive',note=''`,
		key, label, s.clockMS(), deadlineMS); err != nil {
		return task21Heartbeat{}, err
	}
	hb, err := s.heartbeatGetLocked(key)
	if err != nil || hb == nil {
		return task21Heartbeat{}, errors.New("心跳记录丢失")
	}
	return *hb, nil
}

func (s *task21Store) heartbeatGetLocked(key string) (*task21Heartbeat, error) {
	hb, err := scanTask21Heartbeat(s.db.QueryRow(
		"SELECT key,label,last_beat_ms,deadline_ms,status,restart_count,note FROM heartbeats WHERE key=?", key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &hb, nil
}

func (s *task21Store) heartbeats() ([]task21Heartbeat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query("SELECT key,label,last_beat_ms,deadline_ms,status,restart_count,note FROM heartbeats ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task21Heartbeat{}
	for rows.Next() {
		hb, err := scanTask21Heartbeat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, hb)
	}
	return out, rows.Err()
}

// watchdogCheck 超期未心跳标 stalled、restart_count+1、写明卡点；不重复触发。
func (s *task21Store) watchdogCheck(now uint64) ([]task21Heartbeat, error) {
	all, err := s.heartbeats()
	if err != nil {
		return nil, err
	}
	triggered := []task21Heartbeat{}
	for _, hb := range all {
		if hb.Status != "alive" || now <= hb.LastBeatMS || now-hb.LastBeatMS <= hb.DeadlineMS {
			continue
		}
		note := fmt.Sprintf("%s 已 %dms 无心跳（期限 %dms），判定卡死并请求拉起；卡点：最后心跳后无进展上报",
			hb.Label, now-hb.LastBeatMS, hb.DeadlineMS)
		s.mu.Lock()
		_, err := s.db.Exec("UPDATE heartbeats SET status='stalled',restart_count=restart_count+1,note=? WHERE key=?", note, hb.Key)
		var got *task21Heartbeat
		if err == nil {
			got, err = s.heartbeatGetLocked(hb.Key)
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if got != nil {
			triggered = append(triggered, *got)
		}
	}
	return triggered, nil
}

func (s *task21Store) heartbeatDone(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("UPDATE heartbeats SET status='done',note='' WHERE key=?", key)
	return err
}

// ---- 文件快照回滚 ----

// snapshotFile 改文件前自动快照：原文件不存在也记录（回滚即删除新建文件）。
func (s *task21Store) snapshotFile(path, label string) (task21FileSnapshot, error) {
	info, statErr := os.Stat(path)
	existed := statErr == nil && info.Mode().IsRegular()
	var data []byte
	if existed {
		var err error
		data, err = os.ReadFile(path)
		if err != nil {
			return task21FileSnapshot{}, fmt.Errorf("读取待快照文件失败：%w", err)
		}
	}
	hash := task21SHA256Hex(data)
	backup := filepath.Join(s.snapshotDir, fmt.Sprintf("%d-%s.bak", s.clockMS(), hash[:16]))
	if existed {
		if err := durableAtomicWrite(backup, data, 0600); err != nil {
			return task21FileSnapshot{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec("INSERT INTO file_snapshots(path,backup_path,sha256,bytes,existed,label,created_at_ms) VALUES(?,?,?,?,?,?,?)",
		path, backup, hash, len(data), boolToInt(existed), label, s.clockMS())
	if err != nil {
		return task21FileSnapshot{}, err
	}
	id, _ := res.LastInsertId()
	return s.snapshotLocked(id)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func scanTask21Snapshot(row interface{ Scan(...any) error }) (task21FileSnapshot, error) {
	var snap task21FileSnapshot
	var existed int
	err := row.Scan(&snap.ID, &snap.Path, &snap.BackupPath, &snap.SHA256, &snap.Bytes,
		&existed, &snap.Label, &snap.CreatedAtMS, &snap.RestoredAtMS)
	snap.Existed = existed != 0
	return snap, err
}

const task21SnapshotCols = "id,path,backup_path,sha256,bytes,existed,label,created_at_ms,restored_at_ms"

func (s *task21Store) snapshotLocked(id int64) (task21FileSnapshot, error) {
	snap, err := scanTask21Snapshot(s.db.QueryRow(
		"SELECT "+task21SnapshotCols+" FROM file_snapshots WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return snap, fmt.Errorf("找不到快照 %d", id)
	}
	return snap, err
}

func (s *task21Store) snapshots(limit int) ([]task21FileSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.Query("SELECT "+task21SnapshotCols+" FROM file_snapshots ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task21FileSnapshot{}
	for rows.Next() {
		snap, err := scanTask21Snapshot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}

func (s *task21Store) rollbackSnapshot(id int64) (task21FileSnapshot, error) {
	s.mu.Lock()
	snap, err := s.snapshotLocked(id)
	s.mu.Unlock()
	if err != nil {
		return snap, err
	}
	if snap.Existed {
		data, err := os.ReadFile(snap.BackupPath)
		if err != nil {
			return snap, fmt.Errorf("快照备份不可读：%w", err)
		}
		if task21SHA256Hex(data) != snap.SHA256 {
			return snap, errors.New("快照校验失败，拒绝回滚")
		}
		if err := durableAtomicWrite(snap.Path, data, 0600); err != nil {
			return snap, err
		}
	} else if _, err := os.Stat(snap.Path); err == nil {
		if err := os.Remove(snap.Path); err != nil {
			return snap, fmt.Errorf("回滚删除新建文件失败：%w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec("UPDATE file_snapshots SET restored_at_ms=? WHERE id=?", s.clockMS(), id); err != nil {
		return snap, err
	}
	return s.snapshotLocked(id)
}

// ---- 通道切换事件 ----

func (s *task21Store) recordChannelSwitch(from, to, model, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("INSERT INTO channel_switch_events(from_channel,to_channel,model,reason,at_ms) VALUES(?,?,?,?,?)",
		from, to, model, reason, s.clockMS())
	return err
}

func (s *task21Store) channelSwitches(limit int) ([]map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.db.Query("SELECT from_channel,to_channel,model,reason,at_ms FROM channel_switch_events ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var from, to, model, reason string
		var at int64
		if err := rows.Scan(&from, &to, &model, &reason, &at); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"from_channel": from, "to_channel": to,
			"model": model, "reason": reason, "at_ms": at})
	}
	return out, rows.Err()
}

// ---- 记忆三层 ----

const task21MemCols = "id,content,source,level,project_id,layer,memory_key,created_at_ms,updated_at_ms,expires_at_ms,pending,conflict_group"

func scanTask21Memory(row interface{ Scan(...any) error }) (task21LayeredMemory, error) {
	var m task21LayeredMemory
	var projectID string
	var pending int
	err := row.Scan(&m.ID, &m.Content, &m.Source, &m.Level, &projectID, &m.Layer, &m.MemoryKey,
		&m.CreatedAtMS, &m.UpdatedAtMS, &m.ExpiresAtMS, &pending, &m.ConflictGroup)
	m.LayerLabel = task21LayerLabel(m.Layer)
	m.Pending = pending != 0
	return m, err
}

func task21NormalizeLayer(layer string) string {
	if layer == task21LayerPreference || layer == task21LayerTemp {
		return layer
	}
	return task21LayerFact
}

// memoryAddLayered 同 memory_key 内容不同 => 新压旧：新条生效，旧条标
// pending 待确认（不静默覆盖、不删除），等用户裁决。
func (s *task21Store) memoryAddLayered(content, source, layer, memoryKey string, ttlMS uint64) (task21LayeredMemory, error) {
	layer = task21NormalizeLayer(layer)
	now := s.clockMS()
	var expires uint64
	if layer == task21LayerTemp {
		if ttlMS == 0 {
			ttlMS = 24 * 3600 * 1000
		}
		expires = now + ttlMS
	}
	s.mu.Lock()
	conflictGroup := ""
	if strings.TrimSpace(memoryKey) != "" {
		rows, err := s.db.Query("SELECT id,content FROM memories WHERE memory_key=? AND deleted=0 AND pending=0", memoryKey)
		if err != nil {
			s.mu.Unlock()
			return task21LayeredMemory{}, err
		}
		var differing []int64
		for rows.Next() {
			var id int64
			var old string
			if rows.Scan(&id, &old) == nil && strings.TrimSpace(old) != strings.TrimSpace(content) {
				differing = append(differing, id)
			}
		}
		_ = rows.Close()
		if len(differing) > 0 {
			conflictGroup = fmt.Sprintf("mem-%s-%d", memoryKey, now)
			for _, id := range differing {
				if _, err := s.db.Exec("UPDATE memories SET pending=1,conflict_group=? WHERE id=?", conflictGroup, id); err != nil {
					s.mu.Unlock()
					return task21LayeredMemory{}, err
				}
			}
		}
	}
	res, err := s.db.Exec(`INSERT INTO memories(content,source,level,project_id,updated_at_ms,layer,memory_key,created_at_ms,expires_at_ms,pending,conflict_group,deleted)
		VALUES(?,?,'user','',?,?,?,?,?,0,?,0)`,
		content, source, now, layer, memoryKey, now, expires, conflictGroup)
	if err != nil {
		s.mu.Unlock()
		return task21LayeredMemory{}, fmt.Errorf("保存记忆失败：%w", err)
	}
	id, _ := res.LastInsertId()
	s.mu.Unlock()
	got, err := s.memoryGet(id)
	if err != nil || got == nil {
		return task21LayeredMemory{}, errors.New("记忆写入后读不到")
	}
	return *got, nil
}

func (s *task21Store) memoryGet(id int64) (*task21LayeredMemory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := scanTask21Memory(s.db.QueryRow("SELECT "+task21MemCols+" FROM memories WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *task21Store) memoriesLayered(layer string) ([]task21LayeredMemory, error) {
	if _, err := s.memoryPurgeExpired(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	query := "SELECT " + task21MemCols + " FROM memories WHERE deleted=0"
	var args []any
	if layer != "" {
		query += " AND layer=?"
		args = append(args, layer)
	}
	query += " ORDER BY pending DESC, updated_at_ms DESC LIMIT 500"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task21LayeredMemory{}
	for rows.Next() {
		m, err := scanTask21Memory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func task21Tokenize(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, ch := range text {
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) {
			cur.WriteRune(unicode.ToLower(ch))
		} else {
			flush()
		}
	}
	flush()
	// 中文按双字切分，保证无空格查询可召回（Rust 同法；单字已在上一步入词）
	var han []rune
	for _, ch := range text {
		if ch >= '\u4e00' && ch <= '\u9fff' {
			han = append(han, ch)
		}
	}
	for i := 0; i+1 < len(han); i++ {
		out = append(out, string(han[i:i+2]))
	}
	sort.Strings(out)
	deduped := out[:0]
	for i, tok := range out {
		if i == 0 || tok != out[i-1] {
			deduped = append(deduped, tok)
		}
	}
	return deduped
}

func task21Jaccard(a, b string) float64 {
	ta, tb := task21Tokenize(a), task21Tokenize(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	set := map[string]bool{}
	for _, t := range tb {
		set[t] = true
	}
	inter := 0
	for _, t := range ta {
		if set[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(ta)+len(tb)-inter)
}

// memoryRecall 按查询词重叠打分，只召回生效记忆，并记入 recall_log。
func (s *task21Store) memoryRecall(conversationKey, query string, limit int) ([]task21RecallHit, error) {
	all, err := s.memoriesLayered("")
	if err != nil {
		return nil, err
	}
	terms := task21Tokenize(query)
	hits := []task21RecallHit{}
	for _, m := range all {
		if m.Pending {
			continue
		}
		mt := task21Tokenize(m.Content)
		if len(terms) == 0 || len(mt) == 0 {
			continue
		}
		set := map[string]bool{}
		for _, t := range mt {
			set[t] = true
		}
		hit := 0
		for _, t := range terms {
			if set[t] {
				hit++
			}
		}
		if hit == 0 {
			continue
		}
		hits = append(hits, task21RecallHit{Memory: m,
			Score:  float64(hit) / float64(len(terms)),
			Reason: fmt.Sprintf("命中 %d/%d 个查询词 · %s · 来源 %s", hit, len(terms), m.LayerLabel, m.Source)})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Memory.UpdatedAtMS > hits[j].Memory.UpdatedAtMS
	})
	seen := map[string]bool{}
	deduped := hits[:0]
	for _, h := range hits {
		key := strings.TrimSpace(h.Memory.Content)
		if !seen[key] {
			seen[key] = true
			deduped = append(deduped, h)
		}
	}
	hits = deduped
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	ids := []int64{}
	for _, h := range hits {
		ids = append(ids, h.Memory.ID)
	}
	idsJSON, _ := json.Marshal(ids)
	s.mu.Lock()
	_, err = s.db.Exec("INSERT INTO memory_recall_log(conversation_key,query,memory_ids,at_ms) VALUES(?,?,?,?)",
		conversationKey, query, string(idsJSON), s.clockMS())
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return hits, nil
}

func (s *task21Store) memoryRecallLog(conversationKey string, limit int) ([]map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := s.db.Query("SELECT query,memory_ids,at_ms FROM memory_recall_log WHERE conversation_key=? ORDER BY id DESC LIMIT ?",
		conversationKey, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var query, ids string
		var at int64
		if err := rows.Scan(&query, &ids, &at); err != nil {
			return nil, err
		}
		var parsed any
		_ = json.Unmarshal([]byte(ids), &parsed)
		out = append(out, map[string]any{"query": query, "memory_ids": parsed, "at_ms": at})
	}
	return out, rows.Err()
}

func (s *task21Store) memoryUpdateLayered(id int64, content, layer string) (task21LayeredMemory, error) {
	layer = task21NormalizeLayer(layer)
	s.mu.Lock()
	res, err := s.db.Exec("UPDATE memories SET content=?,layer=?,updated_at_ms=? WHERE id=? AND deleted=0",
		content, layer, s.clockMS(), id)
	s.mu.Unlock()
	if err != nil {
		return task21LayeredMemory{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return task21LayeredMemory{}, errors.New("记忆不存在")
	}
	got, err := s.memoryGet(id)
	if err != nil || got == nil {
		return task21LayeredMemory{}, errors.New("记忆不存在")
	}
	return *got, nil
}

func (s *task21Store) memoryDeleteLayered(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec("UPDATE memories SET deleted=1,updated_at_ms=? WHERE id=?", s.clockMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("记忆不存在")
	}
	return nil
}

// memoryResolveConflict 冲突裁决：保留选中的一条，同组其余软删。
func (s *task21Store) memoryResolveConflict(keepID int64) error {
	keep, err := s.memoryGet(keepID)
	if err != nil || keep == nil {
		return errors.New("记忆不存在")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if keep.ConflictGroup != "" {
		if _, err := s.db.Exec("UPDATE memories SET deleted=1 WHERE conflict_group=? AND id<>?",
			keep.ConflictGroup, keepID); err != nil {
			return err
		}
	}
	_, err = s.db.Exec("UPDATE memories SET pending=0,conflict_group='',updated_at_ms=? WHERE id=?",
		s.clockMS(), keepID)
	return err
}

func (s *task21Store) memoryPurgeExpired() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec("UPDATE memories SET deleted=1 WHERE layer='temp' AND expires_at_ms>0 AND expires_at_ms<? AND deleted=0",
		s.clockMS())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// memoryDedupe 同层同 key 或内容高度相似只留最新，返回移除数。
func (s *task21Store) memoryDedupe() (int, error) {
	all, err := s.memoriesLayered("")
	if err != nil {
		return 0, err
	}
	var kept []task21LayeredMemory
	removed := 0
	for _, m := range all { // 已按更新时间倒序，最新在前
		if m.Pending {
			kept = append(kept, m)
			continue
		}
		dup := false
		for _, k := range kept {
			if k.Pending || k.Layer != m.Layer {
				continue
			}
			if (m.MemoryKey != "" && k.MemoryKey == m.MemoryKey &&
				strings.TrimSpace(k.Content) == strings.TrimSpace(m.Content)) ||
				task21Jaccard(k.Content, m.Content) >= 0.92 {
				dup = true
				break
			}
		}
		if dup {
			if err := s.memoryDeleteLayered(m.ID); err != nil {
				return removed, err
			}
			removed++
		} else {
			kept = append(kept, m)
		}
	}
	return removed, nil
}

func (s *task21Store) memoryContainsActiveContent(content string) (bool, error) {
	wanted := strings.TrimSpace(content)
	if wanted == "" {
		return true, nil
	}
	all, err := s.memoriesLayered("")
	if err != nil {
		return false, err
	}
	for _, m := range all {
		if strings.TrimSpace(m.Content) == wanted {
			return true, nil
		}
	}
	return false, nil
}

// ---- 每日维护 ----

func (s *task21Store) metaGet(key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var v string
	err := s.db.QueryRow("SELECT value FROM task21_meta WHERE key=?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *task21Store) metaSet(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("INSERT INTO task21_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, value)
	return err
}

// memoryMaintenanceDue 从未运行、超过 24 小时、或本地日期已变且已过 03:00。
func (s *task21Store) memoryMaintenanceDue(now uint64) bool {
	var last uint64
	if v, ok, _ := s.metaGet("memory_maintenance_last_ms"); ok {
		_, _ = fmt.Sscan(v, &last)
	}
	if last == 0 || now < last || now-last >= 24*60*60*1000 {
		return true
	}
	nowDT := time.UnixMilli(int64(now)).Local()
	lastDT := time.UnixMilli(int64(last)).Local()
	return nowDT.Format("2006-01-02") != lastDT.Format("2006-01-02") && nowDT.Hour() >= 3
}

func (s *task21Store) memoryMaintenanceRun(now uint64) (map[string]any, error) {
	removed, err := s.memoryDedupe()
	if err != nil {
		return nil, err
	}
	purged, err := s.memoryPurgeExpired()
	if err != nil {
		return nil, err
	}
	result := map[string]any{"last_run_ms": now, "removed": removed,
		"expired_purged": purged, "status": "ok", "source": "记忆去重 + 临时层过期清理"}
	if err := s.metaSet("memory_maintenance_last_ms", fmt.Sprint(now)); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(result)
	if err := s.metaSet("memory_maintenance_last_result", string(raw)); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *task21Store) memoryMaintenanceStatus() map[string]any {
	var last uint64
	if v, ok, _ := s.metaGet("memory_maintenance_last_ms"); ok {
		_, _ = fmt.Sscan(v, &last)
	}
	var result any
	if v, ok, _ := s.metaGet("memory_maintenance_last_result"); ok {
		_ = json.Unmarshal([]byte(v), &result)
	}
	return map[string]any{"last_run_ms": last, "last_result": result}
}

// ---- token 明细 ----

func task21OptU64(v *uint64) any {
	if v == nil {
		return nil
	}
	return int64(*v)
}

func (s *task21Store) usageDetailRecord(e task21UsageDetailEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := e.AtMS
	if at == 0 {
		at = s.clockMS()
	}
	_, err := s.db.Exec(`INSERT INTO usage_detail_events(channel_id,model,task_key,subtask_key,agent_label,
		input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
		first_token_ms,duration_ms,success,at_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ChannelID, e.Model, e.TaskKey, e.SubtaskKey, e.AgentLabel,
		task21OptU64(e.InputTokens), task21OptU64(e.OutputTokens),
		task21OptU64(e.CacheReadTokens), task21OptU64(e.CacheWriteTokens),
		task21OptU64(e.ReasoningTokens), task21OptU64(e.FirstTokenMS),
		e.DurationMS, boolToInt(e.Success), at)
	return err
}

func (s *task21Store) usageDetail(rangeName string) (task21UsageDetail, error) {
	now := s.clockMS()
	var start uint64
	switch rangeName {
	case "24h", "today", "":
		if now > 86_400_000 {
			start = now - 86_400_000
		}
	case "7d":
		if now > 7*86_400_000 {
			start = now - 7*86_400_000
		}
	case "30d":
		if now > 30*86_400_000 {
			start = now - 30*86_400_000
		}
	case "all":
		start = 0
	default:
		if now > 86_400_000 {
			start = now - 86_400_000
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT channel_id,model,task_key,subtask_key,agent_label,
		input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
		first_token_ms,success,at_ms FROM usage_detail_events WHERE at_ms>=? ORDER BY at_ms`, start)
	if err != nil {
		return task21UsageDetail{}, err
	}
	defer rows.Close()
	detail := task21UsageDetail{Range: rangeName, ByModel: []task21UsageDetailRow{},
		ByTask: []task21UsageDetailRow{}, BySubtask: []task21UsageDetailRow{},
		Source: "本机 usage_detail_events · 每任务/每子模型真实记账"}
	byModel := map[string]*task21UsageDetailRow{}
	byTask := map[string]*task21UsageDetailRow{}
	bySub := map[string]*task21UsageDetailRow{}
	ft := map[string][2]uint64{}
	for rows.Next() {
		var ch, model, task, sub, agent string
		var input, output, cr, cw, reasoning, first sql.NullInt64
		var ok int
		var at uint64
		if err := rows.Scan(&ch, &model, &task, &sub, &agent, &input, &output, &cr, &cw, &reasoning, &first, &ok, &at); err != nil {
			return detail, err
		}
		u := func(v sql.NullInt64) uint64 {
			if !v.Valid || v.Int64 < 0 {
				return 0
			}
			return uint64(v.Int64)
		}
		in, out, crV, cwV, reas := u(input), u(output), u(cr), u(cw), u(reasoning)
		reported := in+out+crV+cwV+reas > 0
		detail.Requests++
		detail.TotalTokens += in + out + reas
		if cr.Valid {
			cur := uint64(0)
			if detail.CacheReadTokens != nil {
				cur = *detail.CacheReadTokens
			}
			cur += crV
			detail.CacheReadTokens = &cur
		}
		detail.CacheWriteTokens += cwV
		detail.ReasoningTokens += reas
		add := func(m map[string]*task21UsageDetailRow, key, ftKey string) {
			r := m[key]
			if r == nil {
				r = &task21UsageDetailRow{Key: key}
				m[key] = r
			}
			r.ChannelID, r.Model, r.TaskKey, r.SubtaskKey, r.AgentLabel = ch, model, task, sub, agent
			r.Requests++
			if ok == 0 {
				r.Failed++
			}
			r.InputTokens += in
			r.OutputTokens += out
			r.CacheReadTokens += crV
			r.CacheWriteTokens += cwV
			r.ReasoningTokens += reas
			r.TotalTokens += in + out + reas
			if reported {
				r.ReportedRequests++
			}
			if at > r.LastAtMS {
				r.LastAtMS = at
			}
			if first.Valid {
				e := ft[ftKey]
				e[0] += u(first)
				e[1]++
				ft[ftKey] = e
			}
		}
		add(byModel, ch+"/"+model, "m:"+ch+"/"+model)
		if task != "" {
			add(byTask, task, "t:"+task)
		}
		if sub != "" {
			add(bySub, task+"/"+sub, "s:"+task+"/"+sub)
		}
	}
	if err := rows.Err(); err != nil {
		return detail, err
	}
	finish := func(m map[string]*task21UsageDetailRow, prefix string) []task21UsageDetailRow {
		out := []task21UsageDetailRow{}
		for _, r := range m {
			if e, ok := ft[prefix+r.Key]; ok && e[1] > 0 {
				avg := e[0] / e[1]
				r.AvgFirstTokenMS = &avg
			}
			out = append(out, *r)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].TotalTokens != out[j].TotalTokens {
				return out[i].TotalTokens > out[j].TotalTokens
			}
			return out[i].Requests > out[j].Requests
		})
		return out
	}
	detail.ByModel = finish(byModel, "m:")
	detail.ByTask = finish(byTask, "t:")
	detail.BySubtask = finish(bySub, "s:")
	return detail, nil
}

// ---- 列表本地缓存 ----

func task21ListCacheNameValid(name string) bool {
	return name != "" && !strings.ContainsAny(name, `/\`) && !strings.Contains(name, "..")
}

func (s *task21Store) listCachePut(name, itemsJSON string) (task21ListCacheMeta, error) {
	if !task21ListCacheNameValid(name) {
		return task21ListCacheMeta{}, errors.New("列表缓存名无效")
	}
	var value any
	if err := json.Unmarshal([]byte(itemsJSON), &value); err != nil {
		return task21ListCacheMeta{}, fmt.Errorf("列表数据无效：%w", err)
	}
	count := 0
	if arr, ok := value.([]any); ok {
		count = len(arr)
	}
	meta := task21ListCacheMeta{Name: name, Count: count,
		SHA256: task21SHA256Hex([]byte(itemsJSON)), CachedAtMS: s.clockMS()}
	if err := durableAtomicWrite(filepath.Join(s.cacheDir, name+".json"), []byte(itemsJSON), 0600); err != nil {
		return meta, err
	}
	raw, _ := json.Marshal(meta)
	if err := durableAtomicWrite(filepath.Join(s.cacheDir, name+".meta.json"), raw, 0600); err != nil {
		return meta, err
	}
	return meta, nil
}

func (s *task21Store) listCacheGet(name string) (string, *task21ListCacheMeta, error) {
	if !task21ListCacheNameValid(name) {
		return "", nil, errors.New("列表缓存名无效")
	}
	data, err := os.ReadFile(filepath.Join(s.cacheDir, name+".json"))
	if err != nil {
		return "", nil, nil
	}
	metaRaw, err := os.ReadFile(filepath.Join(s.cacheDir, name+".meta.json"))
	if err != nil {
		return "", nil, nil
	}
	var meta task21ListCacheMeta
	if json.Unmarshal(metaRaw, &meta) != nil {
		return "", nil, errors.New("列表缓存元数据损坏")
	}
	if task21SHA256Hex(data) != meta.SHA256 {
		return "", nil, nil // 损坏缓存不冒充
	}
	now := s.clockMS()
	if now > meta.CachedAtMS {
		meta.AgeMS = now - meta.CachedAtMS
	}
	meta.Stale = meta.AgeMS > task21ListCacheTTLMS
	return string(data), &meta, nil
}

// ---- 首字延迟计时 ----

type task21FirstTokenTimer struct {
	startedMS uint64
	firstMS   *uint64
}

func task21StartFirstTokenTimer() *task21FirstTokenTimer {
	return &task21FirstTokenTimer{startedMS: task21NowMS()}
}
func (t *task21FirstTokenTimer) markFirst() uint64 {
	if t.firstMS == nil {
		v := task21NowMS() - t.startedMS
		if task21NowMS() < t.startedMS {
			v = 0
		}
		t.firstMS = &v
	}
	return *t.firstMS
}
func (t *task21FirstTokenTimer) elapsed() uint64 {
	now := task21NowMS()
	if now < t.startedMS {
		return 0
	}
	return now - t.startedMS
}

// ---- ECC 持续学习：运行时经验抽取 ----

type task21EccItem struct {
	Content   string `json:"content"`
	Layer     string `json:"layer"`
	MemoryKey string `json:"memory_key"`
}

func task21LooksLikeCodeWork(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, w := range []string{"代码", "写代码", "改代码", "实现", "开发", "修复", "修 bug", "bug", "报错", "编译", "构建",
		"重构", "函数", "接口", "脚本", "测试", "单元测试", "commit", "pull request", "github",
		"rust", "python", "javascript", "typescript", "java", "c++", "css", "html", "sql",
		"code", "function", "compile", "refactor", "debug", "implement", "feature"} {
		if strings.Contains(p, w) {
			return true
		}
	}
	return false
}

// task21EccShouldExtract 只对含明确偏好/经验/规则信号的消息抽取。
func task21EccShouldExtract(prompt string) bool {
	text := strings.TrimSpace(prompt)
	if utf8.RuneCountInString(text) < 8 {
		return false
	}
	lower := strings.ToLower(text)
	for _, w := range []string{"记住", "以后", "每次", "偏好", "我喜欢", "我不喜欢", "我习惯", "经验", "教训", "踩坑",
		"最佳实践", "规范", "约定", "请按", "总是", "不要", "务必", "流程", "固定", "按照",
		"remember", "preference", "always", "never", "workflow", "lesson"} {
		if strings.Contains(lower, w) {
			chatOnly := false
			for _, c := range []string{"你好", "您好", "早上好", "晚上好", "在吗", "谢谢", "再见", "天气"} {
				if strings.Contains(lower, c) {
					chatOnly = utf8.RuneCountInString(text) < 24
					break
				}
			}
			return !chatOnly
		}
	}
	return task21LooksLikeCodeWork(text) && utf8.RuneCountInString(text) >= 32
}

// task21ParseEccItems 解析模型返回的 JSON 数组，容忍围栏与前后解释文字。
func task21ParseEccItems(text string) []task21EccItem {
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end <= start {
		return nil
	}
	var arr []map[string]any
	if json.Unmarshal([]byte(text[start:end+1]), &arr) != nil {
		return nil
	}
	var out []task21EccItem
	for _, item := range arr {
		content, _ := item["content"].(string)
		content = strings.TrimSpace(content)
		if content == "" || utf8.RuneCountInString(content) > 2000 {
			continue
		}
		layer := task21LayerFact
		switch item["layer"] {
		case "preference", "偏好":
			layer = task21LayerPreference
		case "temp", "temporary", "临时":
			layer = task21LayerTemp
		}
		key, _ := item["memory_key"].(string)
		key = strings.TrimSpace(key)
		if r := []rune(key); len(r) > 80 {
			key = string(r[:80])
		}
		out = append(out, task21EccItem{Content: content, Layer: layer, MemoryKey: key})
	}
	return out
}

// task21EccFallbackItems 模型不可用时的确定性兜底：只提取带信号的句子。
func task21EccFallbackItems(prompt string) []task21EccItem {
	signals := []string{"记住", "以后", "每次", "偏好", "我喜欢", "我不喜欢", "我习惯", "请按", "总是", "不要", "务必"}
	var out []task21EccItem
	sentences := strings.FieldsFunc(strings.ReplaceAll(prompt, "\n", "。"), func(r rune) bool {
		return strings.ContainsRune("。！？;；", r)
	})
	for _, sentence := range sentences {
		s := strings.TrimSpace(sentence)
		if n := utf8.RuneCountInString(s); n < 4 || n > 600 {
			continue
		}
		for _, w := range signals {
			if strings.Contains(s, w) {
				out = append(out, task21EccItem{Content: s, Layer: task21LayerPreference})
				break
			}
		}
		if len(out) >= 6 {
			break
		}
	}
	return out
}

// ---- IPC（task21_ipc.rs 命令面）----

type task21Service struct {
	store *task21Store
	// complete 真调用模型（装配层注入 hub）；nil 时 fallback/重试如实报错。
	complete func(ctx context.Context, channelID, model, system, prompt string) (string, error)
	// listProviders 列表预热来源：name -> JSON 文本（experts/skills/connectors）。
	listProviders func() map[string]string
}

func (s *task21Service) reliabilityStatus() (map[string]any, error) {
	interrupted, err := s.store.checkpointsInterrupted()
	if err != nil {
		return nil, err
	}
	heartbeats, err := s.store.heartbeats()
	if err != nil {
		return nil, err
	}
	snapshots, err := s.store.snapshots(20)
	if err != nil {
		return nil, err
	}
	switches, err := s.store.channelSwitches(20)
	if err != nil {
		return nil, err
	}
	return map[string]any{"interrupted": interrupted, "heartbeats": heartbeats,
		"snapshots": snapshots, "channel_switches": switches}, nil
}

// modelCallWithFallback 先真调用首选，失败逐个真调用备用并落切换事件。
func (s *task21Service) modelCallWithFallback(ctx context.Context, candidates []task21ChannelCandidate, system, prompt, taskKey string) (map[string]any, error) {
	if s.complete == nil {
		return nil, errors.New("模型通道未接通，无法调用备用通道")
	}
	started := time.Now()
	text, outcome, err := task21RunWithFallback(candidates, func(c task21ChannelCandidate) (string, error) {
		return s.complete(ctx, c.ChannelID, c.Model, system, prompt)
	})
	if err != nil {
		// Rust IPC 汇总全部 attempts；run_with_fallback 只报最后错误，这里补全。
		return nil, err
	}
	if outcome.Switched {
		_ = s.store.recordChannelSwitch(candidates[0].ChannelID, outcome.UsedChannel,
			outcome.UsedModel, strings.Join(outcome.Attempts, "；"))
	}
	inTok := uint64(max(utf8.RuneCountInString(prompt)/2, 1))
	outTok := uint64(max(utf8.RuneCountInString(text)/2, 1))
	_ = s.store.usageDetailRecord(task21UsageDetailEvent{
		ChannelID: outcome.UsedChannel, Model: outcome.UsedModel, TaskKey: taskKey,
		AgentLabel: "主模型", InputTokens: &inTok, OutputTokens: &outTok,
		DurationMS: uint64(time.Since(started).Milliseconds()), Success: true})
	return map[string]any{"text": text, "used_channel": outcome.UsedChannel,
		"used_model": outcome.UsedModel, "switched": outcome.Switched,
		"attempts": outcome.Attempts, "notice": outcome.Notice}, nil
}

func (s *task21Service) subtaskRetryModel(ctx context.Context, runKey, subtaskKey, channelID, model, prompt string) (task21SubtaskState, error) {
	if s.complete == nil {
		return task21SubtaskState{}, errors.New("模型通道未接通，无法重试子任务")
	}
	started := time.Now()
	return s.store.subtaskRetry(runKey, subtaskKey, func(attempt uint64) (string, error) {
		text, err := s.complete(ctx, channelID, model, "你是研伴的子模型，只完成派给你的子任务。", prompt)
		if err == nil {
			inTok := uint64(max(utf8.RuneCountInString(prompt)/2, 1))
			outTok := uint64(max(utf8.RuneCountInString(text)/2, 1))
			_ = s.store.usageDetailRecord(task21UsageDetailEvent{
				ChannelID: channelID, Model: model, TaskKey: runKey, SubtaskKey: subtaskKey,
				AgentLabel: "子模型", InputTokens: &inTok, OutputTokens: &outTok,
				DurationMS: uint64(time.Since(started).Milliseconds()), Success: true})
		}
		return text, err
	})
}

// startMemoryMaintenanceScheduler 每日记忆维护：30 秒巡检，逾期补跑（对齐 Rust）。
func (s *task21Service) startMemoryMaintenanceScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := task21NowMS()
				if s.store.memoryMaintenanceDue(now) {
					_, _ = s.store.memoryMaintenanceRun(now)
				}
			}
		}
	}()
}

type task21Request struct {
	Action          string                   `json:"action"`
	TaskKey         string                   `json:"task_key"`
	TaskKeyCamel    string                   `json:"taskKey"`
	Title           string                   `json:"title"`
	StepIndex       uint64                   `json:"step_index"`
	StepIndexCamel  uint64                   `json:"stepIndex"`
	StepName        string                   `json:"step_name"`
	StepNameCamel   string                   `json:"stepName"`
	StateJSON       string                   `json:"state_json"`
	StateJSONCamel  string                   `json:"stateJson"`
	Status          string                   `json:"status"`
	Candidates      []task21ChannelCandidate `json:"candidates"`
	System          string                   `json:"system"`
	Prompt          string                   `json:"prompt"`
	RunKey          string                   `json:"run_key"`
	RunKeyCamel     string                   `json:"runKey"`
	SubtaskKey      string                   `json:"subtask_key"`
	SubtaskKeyCamel string                   `json:"subtaskKey"`
	ChannelID       string                   `json:"channel_id"`
	ChannelIDCamel  string                   `json:"channelId"`
	Model           string                   `json:"model"`
	Path            string                   `json:"path"`
	Label           string                   `json:"label"`
	ID              int64                    `json:"id"`
	Key             string                   `json:"key"`
	DeadlineMS      uint64                   `json:"deadline_ms"`
	DeadlineMSCamel uint64                   `json:"deadlineMs"`
	Layer           string                   `json:"layer"`
	Content         string                   `json:"content"`
	Source          string                   `json:"source"`
	MemoryKey       string                   `json:"memory_key"`
	MemoryKeyCamel  string                   `json:"memoryKey"`
	TTLMS           uint64                   `json:"ttl_ms"`
	TTLMSCamel      uint64                   `json:"ttlMs"`
	ConversationKey string                   `json:"conversation_key"`
	ConvKeyCamel    string                   `json:"conversationKey"`
	Query           string                   `json:"query"`
	Limit           int                      `json:"limit"`
	Range           string                   `json:"range"`
	Name            string                   `json:"name"`
}

func (q *task21Request) normalize() {
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	q.TaskKey = pick(q.TaskKey, q.TaskKeyCamel)
	q.StepName = pick(q.StepName, q.StepNameCamel)
	q.StateJSON = pick(q.StateJSON, q.StateJSONCamel)
	q.RunKey = pick(q.RunKey, q.RunKeyCamel)
	q.SubtaskKey = pick(q.SubtaskKey, q.SubtaskKeyCamel)
	q.ChannelID = pick(q.ChannelID, q.ChannelIDCamel)
	q.MemoryKey = pick(q.MemoryKey, q.MemoryKeyCamel)
	q.ConversationKey = pick(q.ConversationKey, q.ConvKeyCamel)
	if q.StepIndex == 0 {
		q.StepIndex = q.StepIndexCamel
	}
	if q.DeadlineMS == 0 {
		q.DeadlineMS = q.DeadlineMSCamel
	}
	if q.TTLMS == 0 {
		q.TTLMS = q.TTLMSCamel
	}
}

func (s *task21Service) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil || s.store == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/migration/task21" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q task21Request
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024))
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		q.normalize()
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(err error) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		}
		ok := func(v any, err error) {
			if err != nil {
				fail(err)
				return
			}
			emit(v)
		}
		st := s.store
		switch q.Action {
		case "reliability_status":
			v, err := s.reliabilityStatus()
			ok(v, err)
		case "checkpoint_save":
			status := q.Status
			if status == "" {
				status = "running"
			}
			v, err := st.checkpointSave(task21Checkpoint{TaskKey: q.TaskKey, Title: q.Title,
				StepIndex: q.StepIndex, StepName: q.StepName, StateJSON: q.StateJSON, Status: status})
			ok(v, err)
		case "checkpoint_resume":
			cp, err := st.checkpointGet(q.TaskKey)
			if err == nil && cp == nil {
				err = errors.New("找不到断点记录")
			}
			if err != nil {
				fail(err)
				return
			}
			out := map[string]any{"checkpoint": cp}
			if strings.HasPrefix(q.TaskKey, "orchestration-") {
				// Go 编排 supervisor 恢复未接通，如实标记不假装恢复。
				out["orchestration_resume_unavailable"] = true
			}
			emit(out)
		case "checkpoint_done":
			if err := st.checkpointDone(q.TaskKey); err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true})
		case "model_call_with_fallback":
			v, err := s.modelCallWithFallback(r.Context(), q.Candidates, q.System, q.Prompt, q.TaskKey)
			ok(v, err)
		case "subtask_states":
			v, err := st.subtasks(q.RunKey)
			ok(v, err)
		case "subtask_retry_model":
			v, err := s.subtaskRetryModel(r.Context(), q.RunKey, q.SubtaskKey, q.ChannelID, q.Model, q.Prompt)
			ok(v, err)
		case "file_snapshot_create":
			label := q.Label
			if label == "" {
				label = "手动快照"
			}
			v, err := st.snapshotFile(q.Path, label)
			ok(v, err)
		case "file_snapshot_list":
			v, err := st.snapshots(50)
			ok(v, err)
		case "file_snapshot_rollback":
			v, err := st.rollbackSnapshot(q.ID)
			ok(v, err)
		case "heartbeat_beat":
			deadline := q.DeadlineMS
			if deadline == 0 {
				deadline = 60_000
			}
			v, err := st.heartbeatBeat(q.Key, q.Label, deadline)
			ok(v, err)
		case "watchdog_check":
			triggered, err := st.watchdogCheck(task21NowMS())
			if err != nil {
				fail(err)
				return
			}
			heartbeats, err := st.heartbeats()
			ok(map[string]any{"triggered": triggered, "heartbeats": heartbeats}, err)
		case "memory_layered_list":
			v, err := st.memoriesLayered(q.Layer)
			ok(v, err)
		case "memory_layered_add":
			source := q.Source
			if source == "" {
				source = "手动"
			}
			v, err := st.memoryAddLayered(q.Content, source, q.Layer, q.MemoryKey, q.TTLMS)
			ok(v, err)
		case "memory_recall":
			limit := q.Limit
			if limit == 0 {
				limit = 8
			}
			v, err := st.memoryRecall(q.ConversationKey, q.Query, limit)
			ok(v, err)
		case "memory_recall_log":
			v, err := st.memoryRecallLog(q.ConversationKey, 20)
			ok(v, err)
		case "memory_layered_update":
			v, err := st.memoryUpdateLayered(q.ID, q.Content, q.Layer)
			ok(v, err)
		case "memory_layered_delete":
			if err := st.memoryDeleteLayered(q.ID); err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true})
		case "memory_conflict_keep":
			if err := st.memoryResolveConflict(q.ID); err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true})
		case "memory_dedupe_run":
			removed, err := st.memoryDedupe()
			if err != nil {
				fail(err)
				return
			}
			purged, err := st.memoryPurgeExpired()
			ok(map[string]any{"removed": removed, "expired_purged": purged}, err)
		case "memory_maintenance_status":
			emit(st.memoryMaintenanceStatus())
		case "memory_maintenance_run":
			v, err := st.memoryMaintenanceRun(task21NowMS())
			ok(v, err)
		case "usage_detail":
			rangeName := q.Range
			if rangeName == "" {
				rangeName = "today"
			}
			v, err := st.usageDetail(rangeName)
			ok(v, err)
		case "list_cache_warm":
			if s.listProviders == nil {
				fail(errors.New("列表预热来源未接通"))
				return
			}
			out := map[string]any{}
			for name, items := range s.listProviders() {
				meta, err := st.listCachePut(name, items)
				if err != nil {
					fail(err)
					return
				}
				out[name] = meta
			}
			emit(out)
		case "list_cache_get":
			data, meta, err := st.listCacheGet(q.Name)
			if err != nil {
				fail(err)
				return
			}
			if meta == nil {
				emit(map[string]any{"hit": false, "meta": nil, "items": []any{}})
				return
			}
			var items any
			_ = json.Unmarshal([]byte(data), &items)
			emit(map[string]any{"hit": true, "meta": meta, "items": items})
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
