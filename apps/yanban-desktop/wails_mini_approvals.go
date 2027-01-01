package main

// BATCH15: 小程序任务 permission=ask 写入类连接器调用的桌面审批后端。
// - 写类调用挂起为 waiting_approval（不执行上游），批准后执行并记录结果，拒绝/超时不执行；
// - 参数经 DPAPI 加密落盘（审批记录文件不含明文参数与密钥），结果只存脱敏摘要；
// - 状态变化通过 onChange 回写云端（waiting_approval 触发云端确认通知，done 触发完成通知）；
// - 审批超时 10 分钟，在 list/decide/create 时惰性结算并回写 expired/failed。

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	miniApprovalTTL        = 10 * time.Minute
	miniApprovalMaxRecords = 200
)

type miniApprovalRecord struct {
	ID          string `json:"approval_id"`
	TaskID      string `json:"task_id"`
	ConnectorID string `json:"connector_id"`
	Tool        string `json:"tool"`
	Permission  string `json:"permission"`
	// Source 标记审批发起来源（room / chat / desktop / mini_task），房间审批卡片据此精确过滤。
	Source string `json:"source,omitempty"`
	// BATCH16: 通用工具审批类型/调用方（旧记录为空按 connector_tool 兼容）。
	Kind          string `json:"kind,omitempty"`
	Actor         string `json:"actor,omitempty"`
	ArgsEnc       string `json:"args_enc,omitempty"`
	ArgsSummary   string `json:"args_summary,omitempty"`
	Status        string `json:"status"` // pending | executed | denied | expired | failed
	CreatedAtMS   int64  `json:"created_at_ms"`
	DecidedAtMS   int64  `json:"decided_at_ms,omitempty"`
	FinishedAtMS  int64  `json:"finished_at_ms,omitempty"`
	ExpiresAtMS   int64  `json:"expires_at_ms"`
	ResultSummary string `json:"result_summary,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
	ErrorMessage  string `json:"error_message,omitempty"`
	Notified      bool   `json:"notified,omitempty"`
}

type miniApprovalStore struct {
	path      string
	mu        sync.Mutex
	now       func() time.Time
	onChange  func(rec miniApprovalRecord, event string)
	loaded    bool
	recs      map[string]*miniApprovalRecord
	recovered bool
	backup    string
}

func newMiniApprovalStore(path string, now func() time.Time) *miniApprovalStore {
	if now == nil {
		now = time.Now
	}
	return &miniApprovalStore{path: path, now: now, recs: map[string]*miniApprovalRecord{}}
}

func (s *miniApprovalStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *miniApprovalStore) setOnChange(fn func(rec miniApprovalRecord, event string)) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *miniApprovalStore) loadLocked() error {
	if s.loaded {
		return nil
	}
	s.loaded = true
	var all []miniApprovalRecord
	exists, recovered, backup, err := durableReadJSON(s.path, 512*1024, &all, s.clock)
	if err != nil {
		return errors.New("审批记录文件读取失败：" + limitRunes(err.Error(), 160))
	}
	s.recs = map[string]*miniApprovalRecord{}
	if recovered {
		s.recovered, s.backup = true, backup
		return nil
	}
	if !exists {
		return nil
	}
	for i := range all {
		r := all[i]
		if r.ID == "" || r.TaskID == "" {
			continue
		}
		copyRec := r
		s.recs[r.ID] = &copyRec
	}
	return nil
}

func (s *miniApprovalStore) saveLocked() error {
	all := make([]miniApprovalRecord, 0, len(s.recs))
	for _, r := range s.recs {
		all = append(all, *r)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAtMS < all[j].CreatedAtMS })
	if len(all) > miniApprovalMaxRecords {
		all = all[len(all)-miniApprovalMaxRecords:]
		keep := map[string]*miniApprovalRecord{}
		for i := range all {
			keep[all[i].ID] = &all[i]
		}
		s.recs = keep
	}
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepathDir(s.path), 0700); err != nil {
		return err
	}
	return durableAtomicWrite(s.path, raw, 0600)
}

func filepathDir(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i > 0 {
		return p[:i]
	}
	return "."
}

// expireDueLocked 把已超时的 pending 审批标为 expired；返回状态变化的记录（供回调与云端回写）。
func (s *miniApprovalStore) expireDueLocked() []miniApprovalRecord {
	nowMS := s.clock().UnixMilli()
	var expired []miniApprovalRecord
	for _, r := range s.recs {
		if r.Status == "pending" && nowMS >= r.ExpiresAtMS {
			r.Status = "expired"
			r.FinishedAtMS = nowMS
			r.ErrorCode = "approval_timeout"
			r.ErrorMessage = "审批超时（10 分钟内未处理），写入操作未执行"
			expired = append(expired, *r)
		}
	}
	if len(expired) > 0 {
		_ = s.saveLocked()
	}
	return expired
}

func (s *miniApprovalStore) fire(rec miniApprovalRecord, event string) {
	s.mu.Lock()
	cb := s.onChange
	s.mu.Unlock()
	if cb != nil {
		cb(rec, event)
	}
}

func miniApprovalArgsSummary(args json.RawMessage) string {
	var m map[string]any
	if len(args) == 0 || json.Unmarshal(args, &m) != nil {
		return "args（无可展示摘要）"
	}
	parts := []string{}
	if method, ok := m["method"].(string); ok && strings.TrimSpace(method) != "" {
		parts = append(parts, strings.ToUpper(strings.TrimSpace(method)))
	}
	if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
		// 不回显 query（可能含签名/令牌），只保留路径并限长。
		pathOnly := strings.TrimSpace(p)
		if i := strings.IndexByte(pathOnly, '?'); i >= 0 {
			pathOnly = pathOnly[:i]
		}
		parts = append(parts, limitRunes(pathOnly, 120))
	}
	if len(parts) == 0 {
		return "args（仅加密保存，摘要不展示敏感内容）"
	}
	return strings.Join(parts, " ")
}

func (s *miniApprovalStore) Create(taskID, connectorID, tool string, args json.RawMessage, permission string) (miniApprovalRecord, error) {
	return s.CreateForWithSource("mini_task", "connector_tool", "", taskID, connectorID, tool, args, permission)
}

// CreateFor 创建通用工具审批记录（无显式来源；旧调用保持兼容）。
func (s *miniApprovalStore) CreateFor(kind, actor, taskID, connectorID, tool string, args json.RawMessage, permission string) (miniApprovalRecord, error) {
	return s.CreateForWithSource("", kind, actor, taskID, connectorID, tool, args, permission)
}

// CreateForWithSource 创建通用工具审批记录：kind=connector_tool 时走连接器真实调用；
// kind=ecosystem_action 时批准后执行对应 ecosystem action（专家/技能/文件/命令/桌面控制等）；
// BATCH18: kind=scheduled_task 时为定时任务 permission=ask 挂起审批，批准后由 scheduleRunner 真实执行。
// source 记录发起来源（room/chat/desktop/mini_task），用于房间审批列表精确归属。
func (s *miniApprovalStore) CreateForWithSource(source, kind, actor, taskID, connectorID, tool string, args json.RawMessage, permission string) (miniApprovalRecord, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	source = strings.ToLower(strings.TrimSpace(source))
	if len(source) > 32 {
		source = source[:32]
	}
	if kind == "" {
		kind = "connector_tool"
	}
	actor = strings.TrimSpace(actor)
	taskID, connectorID, tool = strings.TrimSpace(taskID), strings.TrimSpace(connectorID), strings.TrimSpace(tool)
	if taskID == "" || len(taskID) > 64 || len(connectorID) > 128 || tool == "" || len(tool) > 128 ||
		(kind == "connector_tool" && connectorID == "") || (kind != "connector_tool" && kind != "ecosystem_action" && kind != "scheduled_task") {
		return miniApprovalRecord{}, errors.New("invalid approval target")
	}
	if len(actor) > 128 {
		actor = actor[:128]
	}
	if len(args) > 32768 {
		return miniApprovalRecord{}, errors.New("approval args too large")
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	enc, err := providerProtect(args, true)
	if err != nil {
		return miniApprovalRecord{}, errors.New("审批参数加密失败（DPAPI 不可用），未创建审批")
	}
	var idBytes [12]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return miniApprovalRecord{}, errors.New("cannot allocate approval id")
	}
	nowMS := s.clock().UnixMilli()
	rec := miniApprovalRecord{
		ID: "appr-" + hex.EncodeToString(idBytes[:]), TaskID: taskID, ConnectorID: connectorID, Tool: tool,
		Permission: permission, Source: source, Kind: kind, Actor: actor, ArgsEnc: base64.StdEncoding.EncodeToString(enc), ArgsSummary: miniApprovalArgsSummary(args),
		Status: "pending", CreatedAtMS: nowMS, ExpiresAtMS: nowMS + miniApprovalTTL.Milliseconds(),
	}
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return miniApprovalRecord{}, err
	}
	expired := s.expireDueLocked()
	s.recs[rec.ID] = &rec
	if err := s.saveLocked(); err != nil {
		delete(s.recs, rec.ID)
		s.mu.Unlock()
		return miniApprovalRecord{}, errors.New("审批记录保存失败，未挂起等待")
	}
	s.mu.Unlock()
	for _, old := range expired {
		s.fire(old, "expired")
	}
	s.fire(rec, "waiting_approval")
	return rec, nil
}

func (s *miniApprovalStore) List(taskID string) ([]miniApprovalRecord, error) {
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	expired := s.expireDueLocked()
	out := []miniApprovalRecord{}
	for _, r := range s.recs {
		if taskID == "" || r.TaskID == taskID {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAtMS > out[j].CreatedAtMS })
	s.mu.Unlock()
	for _, old := range expired {
		s.fire(old, "expired")
	}
	return out, nil
}

func (s *miniApprovalStore) Get(id string) (miniApprovalRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return miniApprovalRecord{}, false, err
	}
	expired := s.expireDueLocked()
	if len(expired) > 0 {
		go func(list []miniApprovalRecord) {
			for _, old := range list {
				s.fire(old, "expired")
			}
		}(expired)
	}
	if r, ok := s.recs[id]; ok {
		return *r, true, nil
	}
	return miniApprovalRecord{}, false, nil
}

type miniApprovalError struct {
	Code    string
	Message string
	Next    string
	Record  *miniApprovalRecord
}

func (e *miniApprovalError) Error() string { return e.Message }

// Decide 批准/拒绝审批。批准时执行 exec（真实连接器调用）；只有 pending 可处理，重复决定明确报错。
func (s *miniApprovalStore) Decide(ctx context.Context, id, decision string, exec func(context.Context, miniApprovalRecord, json.RawMessage) (map[string]any, error)) (miniApprovalRecord, error) {
	id = strings.TrimSpace(id)
	decision = strings.ToLower(strings.TrimSpace(decision))
	if id == "" || (decision != "approve" && decision != "deny") {
		return miniApprovalRecord{}, &miniApprovalError{Code: "invalid_decision", Message: "decision 仅支持 approve 或 deny"}
	}
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return miniApprovalRecord{}, err
	}
	expired := s.expireDueLocked()
	rec, ok := s.recs[id]
	if !ok {
		s.mu.Unlock()
		for _, old := range expired {
			s.fire(old, "expired")
		}
		return miniApprovalRecord{}, &miniApprovalError{Code: "approval_not_found", Message: "审批不存在或已清理", Next: "调用 mini_task_approval_list 查看当前待审批项"}
	}
	if rec.Status != "pending" {
		copyRec := *rec
		s.mu.Unlock()
		for _, old := range expired {
			s.fire(old, "expired")
		}
		code := "approval_not_pending"
		msg := "审批已处理，不能重复操作（当前状态：" + copyRec.Status + "）"
		if copyRec.Status == "expired" {
			code = "approval_expired"
			msg = "审批已超时（10 分钟），写入操作未执行；请重新发起任务或改为只读操作"
		}
		return copyRec, &miniApprovalError{Code: code, Message: msg, Next: "如仍需执行请让助理重新发起调用并在 10 分钟内处理", Record: &copyRec}
	}
	nowMS := s.clock().UnixMilli()
	if decision == "deny" {
		rec.Status = "denied"
		rec.DecidedAtMS, rec.FinishedAtMS = nowMS, nowMS
		rec.ErrorCode = "approval_denied"
		rec.ErrorMessage = "主人拒绝写入操作，未执行上游调用"
		if err := s.saveLocked(); err != nil {
			rec.Status = "pending"
			s.mu.Unlock()
			return miniApprovalRecord{}, errors.New("审批状态保存失败")
		}
		copyRec := *rec
		s.mu.Unlock()
		for _, old := range expired {
			s.fire(old, "expired")
		}
		s.fire(copyRec, "denied")
		return copyRec, nil
	}
	// approve：先解密参数（只在内存），再执行真实调用；执行期间不持有 store 锁。
	encBytes, derr := base64.StdEncoding.DecodeString(rec.ArgsEnc)
	var argsRaw json.RawMessage
	if derr == nil {
		if plain, uerr := providerProtect(encBytes, false); uerr == nil {
			argsRaw = append(json.RawMessage(nil), plain...)
		}
	}
	if len(argsRaw) == 0 {
		rec.Status = "failed"
		rec.DecidedAtMS, rec.FinishedAtMS = nowMS, nowMS
		rec.ErrorCode, rec.ErrorMessage = "approval_args_unreadable", "审批参数解密失败，未执行写入操作"
		_ = s.saveLocked()
		copyRec := *rec
		s.mu.Unlock()
		for _, old := range expired {
			s.fire(old, "expired")
		}
		s.fire(copyRec, "failed")
		return copyRec, &miniApprovalError{Code: "approval_args_unreadable", Message: rec.ErrorMessage, Record: &copyRec}
	}
	rec.Status = "approved"
	rec.DecidedAtMS = nowMS
	copyForExec := *rec
	s.mu.Unlock()
	for _, old := range expired {
		s.fire(old, "expired")
	}
	var execErr error
	var result map[string]any
	if exec == nil {
		execErr = errors.New("审批执行器不可用")
	} else {
		result, execErr = exec(ctx, copyForExec, argsRaw)
	}
	s.mu.Lock()
	rec = s.recs[id]
	if rec == nil {
		s.mu.Unlock()
		return copyForExec, &miniApprovalError{Code: "approval_not_found", Message: "审批记录丢失"}
	}
	finished := s.clock().UnixMilli()
	rec.FinishedAtMS = finished
	if execErr != nil {
		rec.Status = "failed"
		rec.ErrorCode = "approval_execution_failed"
		rec.ErrorMessage = limitRunes(execErr.Error(), 300)
	} else {
		rec.Status = "executed"
		rec.ResultSummary = summarizeApprovalResult(result)
	}
	_ = s.saveLocked()
	copyRec := *rec
	s.mu.Unlock()
	if execErr != nil {
		s.fire(copyRec, "failed")
		return copyRec, &miniApprovalError{Code: "approval_execution_failed", Message: "审批已通过，但连接器执行失败：" + rec.ErrorMessage, Next: "检查连接器配置/凭据与网络后重新发起调用", Record: &copyRec}
	}
	s.fire(copyRec, "approved")
	return copyRec, nil
}

// CancelPending 批量取消仍处于 pending 的审批（急停/中止场景）：标记 denied 且不执行，
// 保留审批记录并按 denied 事件触发回调（云端回写映射为 cancelled）。
func (s *miniApprovalStore) CancelPending(ids []string, code, message string) []miniApprovalRecord {
	want := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			want[id] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return nil
	}
	expired := s.expireDueLocked()
	nowMS := s.clock().UnixMilli()
	changed := make([]miniApprovalRecord, 0, len(want))
	for id := range want {
		rec := s.recs[id]
		if rec == nil || rec.Status != "pending" {
			continue
		}
		rec.Status = "denied"
		rec.DecidedAtMS, rec.FinishedAtMS = nowMS, nowMS
		rec.ErrorCode = code
		rec.ErrorMessage = message
		changed = append(changed, *rec)
	}
	if len(changed) > 0 {
		_ = s.saveLocked()
	}
	s.mu.Unlock()
	for _, old := range expired {
		s.fire(old, "expired")
	}
	for _, rec := range changed {
		s.fire(rec, "denied")
	}
	return changed
}

func summarizeApprovalResult(result map[string]any) string {
	if result == nil {
		return "执行完成（无结果摘要）"
	}
	parts := []string{}
	for _, k := range []string{"status", "executed", "authorized", "reason", "http_status", "ok", "run_id", "team_run_id", "action", "width", "height"} {
		if v, ok := result[k]; ok {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "执行完成")
	}
	// 不保存连接器响应正文（可能含敏感数据），只保存状态摘要。
	return limitRunes(strings.Join(parts, "；"), 300)
}
