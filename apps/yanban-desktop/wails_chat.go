package main

import (
	"context"
	"crypto/rand"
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
)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type conversation struct {
	chatSelection
	Attachments map[int][]chatAttachment `json:"attachments,omitempty"`
	ID          string                   `json:"id"`
	Title       string                   `json:"title"`
	Messages    []chatMessage            `json:"messages"`
	Partial     map[int]string           `json:"partial,omitempty"`
	// BATCH16: 仅随响应返回本次请求思考等级采用情况，不写入 conversations.json。
	Effort *streamEffortInfo `json:"effort,omitempty"`
	// MessageCount 仅在 list 响应里填充（全部对话页展示「N 条消息」），不写入 conversations.json。
	MessageCount int `json:"message_count,omitempty"`
}

type usageEffortMeta struct {
	Requested string
	Applied   string
	Source    string
	Note      string
}
type chatModel interface {
	reply(context.Context, []chatMessage) (string, error)
}

type chatStore struct {
	ecosystem *ecosystemService
	prefs     *preferences // ECC 常驻规则开关 + personal 上下文来源；nil = ECC 默认开启、personal 不注入
	// contextWindowFor 按模型 id 返回模型物理上下文上限（token 口径）；
	// nil/<=0 = 未知，personal 组装不截断（Rust None 等价）。装配处通过
	// modelContextWindowCap(hub) 注入；personal 预算按 1 token≈1 字符的保守
	// 上限折算，中文场景下不会超过模型窗口。
	contextWindowFor func(modelID string) int
	provider         *providerSettings
	hub              *modelHub
	memory           *sharedMemory
	usage            *usageStore
	path             string
	models           map[string]chatModel
	mu               sync.Mutex
	ctxMu            sync.Mutex
	busy             map[string]bool
	active           map[string]*chatFlight
	// BATCH7/9: 聊天流式断线重连缓冲（每会话保留最近一次流的有界事件日志）
	streamMu                   sync.Mutex
	streamLogs                 map[string]*chatStreamLog
	streamLogPath              string
	streamDiskMaxEvents        int
	streamDiskMaxBytes         int64
	streamRecovered            bool
	streamRecoveredFile        string
	streamRecoveredReason      string
	streamRecoveredBackupError string
	streamPersistDisabled      bool
	streamPersistErr           string
	writeTimeout               time.Duration
	now                        func() time.Time
}
type chatRequest struct {
	chatSelection
	Attachments []chatAttachment `json:"attachments,omitempty"`
	Action      string           `json:"action"`
	ID          string           `json:"id"`
	Model       string           `json:"model"`
	Text        string           `json:"text"`
	// BATCH7: 断线重连（action=stream_resume）
	LastSeq  int64  `json:"last_seq,omitempty"`
	StreamID string `json:"stream_id,omitempty"`
	// BATCH8: 可选的调用方任务标识，仅用于用量账本按任务聚合，不落盘会话。
	Task string `json:"task,omitempty"`
	// 上下文窗口选择（token 数）：set/get_context_window 与 send/stream 可携带。
	ContextWindow int64  `json:"context_window,omitempty"`
	WindowID      string `json:"window_id,omitempty"`
	// BATCH16: 思考等级（reasoning_effort 或旧别名 thinking_level/effort）与权限档（校验后接受）。
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	ThinkingLevel   string `json:"thinking_level,omitempty"`
	Effort          string `json:"effort,omitempty"`
	Permission      string `json:"permission,omitempty"`
	PermissionMode  string `json:"permission_mode,omitempty"`
	// 服务档位（Codex Fast 加速）：前端传 "fast" 开启；Standard 不传/空；不支持 Fast 的模型忽略。
	ServiceTier string `json:"service_tier,omitempty"`
	// SystemContext 是助理窗口任务携带的专家/技能/资料库上下文，仅由内部
	// 派发路径填充，不接受 HTTP JSON 注入，不落盘到会话记录。
	SystemContext string `json:"-"`
}

// modelContextWindowCap 把模型目录的真实上下文上限（token）包装为 chatStore 的
// contextWindowFor 钩子；未知模型返回 0（不截断），绝不瞎填极小值。
func modelContextWindowCap(hub *modelHub) func(modelID string) int {
	return func(modelID string) int {
		if hub == nil || strings.TrimSpace(modelID) == "" {
			return 0
		}
		cap, _ := hub.modelContextMeta(context.Background(), modelID)
		if cap <= 0 {
			return 0
		}
		maxInt := int64(^uint(0) >> 1)
		if cap > maxInt {
			return int(maxInt)
		}
		return int(cap)
	}
}

// savedContextWindow 读取会话/项目窗口已通过 set_context_window 保存的上下文长度（token）。
func (s *chatStore) savedContextWindow(convID, windowID string) int64 {
	s.ctxMu.Lock()
	defer s.ctxMu.Unlock()
	st := s.loadContextSettings()
	if strings.TrimSpace(convID) != "" && st.Conversations[convID] > 0 {
		return st.Conversations[convID]
	}
	if strings.TrimSpace(windowID) != "" && st.Windows[windowID] > 0 {
		return st.Windows[windowID]
	}
	if st.Default > 0 {
		return st.Default
	}
	return 0
}

func newChatStore(path string) *chatStore {
	s := &chatStore{path: path, models: map[string]chatModel{}, busy: map[string]bool{}, active: map[string]*chatFlight{},
		streamLogs: map[string]*chatStreamLog{}, writeTimeout: 10 * time.Second,
		streamLogPath:       streamLogDiskPath(path),
		streamDiskMaxEvents: streamReplayMaxEvents, streamDiskMaxBytes: streamReplayMaxBytes}
	s.loadStreamLogs()
	return s
}

const chatFileLimit = 16 * 1024 * 1024

func (s *chatStore) read() ([]conversation, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []conversation{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, chatFileLimit+1))
	if e != nil {
		return nil, e
	}
	var all []conversation
	bad := errors.New("invalid conversation data")
	if len(data) > chatFileLimit || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 80 {
		return nil, bad
	}
	seen := map[string]bool{}
	for _, c := range all {
		_, err := hex.DecodeString(c.ID)
		if len(c.ID) != 32 || err != nil || seen[c.ID] || c.Title == "" || c.Messages == nil || len(c.Messages) > 80 || len(c.Messages)%2 != 0 {
			return nil, bad
		}
		seen[c.ID] = true
		for i, files := range c.Attachments {
			if i < 0 || i >= len(c.Messages) || i%2 != 0 || validateChatAttachments(files) != nil {
				return nil, bad
			}
		}
		for i, state := range c.Partial {
			if i < 0 || i >= len(c.Messages) || i%2 == 0 || (state != "stopped" && state != "interrupted") {
				return nil, bad
			}
		}
		for i, m := range c.Messages {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			if m.Role != role || len(m.Content) > 16384 || strings.TrimSpace(m.Content) == "" {
				return nil, bad
			}
		}
	}
	return all, nil
}
func (s *chatStore) write(all []conversation) error {
	raw, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if len(raw) > chatFileLimit {
		return errors.New("conversation data too large")
	}
	return durableAtomicWrite(s.path, raw, 0600)
}
func findConversation(all []conversation, id string) int {
	for i, c := range all {
		if c.ID == id {
			return i
		}
	}
	return -1
}
func emitChat(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func (s *chatStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/chat" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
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
		var q chatRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		if q.Action == "create" && !q.chatSelection.empty() {
			if _, err := s.selectionContext(q.chatSelection, ""); err != nil {
				writeJSONError(w, 400, "invalid_chat_selection", err.Error())
				return
			}
		}
		// BATCH16: 思考等级与权限档入参校验（人话结构化错误，非法值不进入上游）。
		if rawEffort := requestEffortFromChat(q); rawEffort != "" {
			if _, ok := normalizeEffortRequest(rawEffort); !ok {
				writeJSONError(w, 400, "invalid_reasoning_effort", "思考等级不合法：仅支持 auto / none / minimal / low / medium / high / xhigh / max")
				return
			}
		}
		for _, rawPerm := range []string{q.Permission, q.PermissionMode} {
			if strings.TrimSpace(rawPerm) != "" {
				if _, ok := normalizePermission(rawPerm); !ok {
					writeJSONError(w, 400, "invalid_permission", "权限档仅支持 allow_all / ask / readonly（兼容旧值 full_access/auto/session、supervised/accept_edits、read_only/read）")
					return
				}
			}
		}
		if q.Action == "stop" {
			if !s.stopChat(q.ID) {
				http.Error(w, "no active response", 409)
				return
			}
			emitChat(w, map[string]bool{"ok": true})
			return
		}
		if q.Action == "models" {
			ids := []string{}
			if s.hub != nil {
				ids = append(ids, s.hub.modelIDs(r.Context())...)
			} else if s.selectModel(r.Context(), "compatible") != nil {
				ids = append(ids, "compatible")
			}
			seen := map[string]bool{}
			for _, id := range ids {
				seen[id] = true
			}
			for id := range s.models {
				if !seen[id] {
					ids = append(ids, id)
				}
			}
			sort.Strings(ids)
			emitChat(w, ids)
			return
		}
		if q.Action == "stream_resume" {
			s.resumeStream(w, q)
			return
		}
		if q.Action == "set_context_window" || q.Action == "get_context_window" {
			s.handleContextWindowAction(w, r, q)
			return
		}
		if q.Action == "send" || q.Action == "stream" {
			if q.ContextWindow > 0 {
				if err := s.validateContextWindow(r.Context(), q.Model, q.ContextWindow); err != nil {
					var ce *chatContextError
					if errors.As(err, &ce) {
						writeJSONError(w, 400, ce.code, ce.msg)
					} else {
						writeJSONError(w, 400, "invalid_context_window", err.Error())
					}
					return
				}
			}
		}
		s.mu.Lock()
		all, e := s.read()
		if e != nil {
			s.mu.Unlock()
			http.Error(w, "conversation storage unavailable", 500)
			return
		}
		idx := findConversation(all, q.ID)
		if q.Action == "send" || q.Action == "stream" {
			if idx < 0 {
				s.mu.Unlock()
				http.Error(w, "conversation not found", 404)
				return
			}
			selection, persistSel, selErr := s.resolveSendSelection(all[idx].chatSelection, q.chatSelection)
			if selErr != nil {
				s.mu.Unlock()
				writeJSONError(w, 400, "invalid_chat_selection", selErr.Error())
				return
			}
			if s.ecosystem != nil || !selection.empty() {
				s.mu.Unlock()
				contextText, err := s.selectionContext(selection, q.Text)
				if err != nil {
					writeJSONError(w, 400, "invalid_chat_selection", err.Error())
					return
				}
				q.SystemContext = contextText
				s.mu.Lock()
				all, e = s.read()
				if e != nil {
					s.mu.Unlock()
					http.Error(w, "conversation storage unavailable", 500)
					return
				}
				idx = findConversation(all, q.ID)
				if idx < 0 {
					s.mu.Unlock()
					http.Error(w, "conversation not found", 404)
					return
				}
				if persistSel {
					all[idx].chatSelection = q.chatSelection
					if writeErr := s.write(all); writeErr != nil {
						s.mu.Unlock()
						http.Error(w, "conversation storage unavailable", 500)
						return
					}
				}
			} else if persistSel {
				all[idx].chatSelection = q.chatSelection
				if writeErr := s.write(all); writeErr != nil {
					s.mu.Unlock()
					http.Error(w, "conversation storage unavailable", 500)
					return
				}
			}
			if q.Action == "stream" {
				s.streamChat(w, r, q, all[idx])
			} else {
				s.mu.Unlock()
				s.send(w, r, q)
			}
			return
		}
		defer s.mu.Unlock()
		switch q.Action {
		case "list":
			for i := range all {
				all[i].MessageCount = len(all[i].Messages)
				all[i].Messages = nil
				all[i].Attachments = nil
				all[i].Partial = nil
			}
			emitChat(w, all)
		case "get":
			if idx < 0 {
				http.Error(w, "conversation not found", 404)
				return
			}
			emitChat(w, all[idx])
		case "create":
			c, e := s.createSelectedLocked(all, q.chatSelection)
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, c)
		case "delete":
			if idx < 0 {
				http.Error(w, "conversation not found", 404)
				return
			}
			if s.busy[q.ID] {
				http.Error(w, "conversation busy", 409)
				return
			}
			if e = s.write(append(all[:idx], all[idx+1:]...)); e != nil {
				http.Error(w, "could not delete conversation", 500)
				return
			}
			emitChat(w, map[string]bool{"ok": true})
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}

var (
	errChatInvalid = errors.New("invalid message or model")
	errChatEffort  = errors.New("invalid reasoning effort")
	errChatBusy    = errors.New("conversation busy or full")
	errChatRedact  = errors.New("redaction failed; message not sent")
	errChatModel   = errors.New("model produced no usable reply")
	errChatStorage = errors.New("conversation storage unavailable")
	errChatMissing = errors.New("conversation not found")
)

// createLocked assumes s.mu is held and all is the current snapshot.
func (s *chatStore) createLocked(all []conversation) (conversation, error) {
	return s.createSelectedLocked(all, chatSelection{})
}
func (s *chatStore) createSelectedLocked(all []conversation, selection chatSelection) (conversation, error) {
	if len(all) >= 80 {
		return conversation{}, errors.New("conversation limit reached")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return conversation{}, errors.New("could not assign id")
	}
	c := conversation{chatSelection: selection, ID: hex.EncodeToString(raw), Title: "New conversation", Messages: []chatMessage{}}
	if e := s.write(append([]conversation{c}, all...)); e != nil {
		return conversation{}, errors.New("could not save conversation")
	}
	return c, nil
}

func (s *chatStore) createConversation() (conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return conversation{}, errChatStorage
	}
	return s.createLocked(all)
}

func (s *chatStore) deleteConversation(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] {
		return
	}
	all, e := s.read()
	if e != nil {
		return
	}
	idx := findConversation(all, id)
	if idx < 0 || len(all[idx].Messages) > 0 {
		return
	}
	_ = s.write(append(all[:idx], all[idx+1:]...))
}

func (s *chatStore) snapshot() ([]conversation, map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	busy := make(map[string]bool, len(s.busy))
	for id, v := range s.busy {
		busy[id] = v
	}
	return all, busy, e
}

func (s *chatStore) isBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy[id]
}

// performSend is the single send path shared by the desktop UI and the
// paired-assistant window tools: same busy guard, same forced redaction,
// same persistence. It manages its own locking.
// cancelAllFlights 取消所有进行中的聊天请求（流式与非流式），返回被取消的会话 ID。
// BATCH13: 房间「全部停止」使用；只取消 active 中真实登记的请求，不伪造成功。
func (s *chatStore) cancelAllFlights() []string {
	if s == nil {
		return []string{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.active))
	for id, run := range s.active {
		if run == nil {
			continue
		}
		run.stopped = true
		if run.cancel != nil {
			run.cancel()
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *chatStore) performSend(ctx context.Context, q chatRequest) (conversation, error) {
	model := s.selectModel(ctx, q.Model)
	requested := requestEffortFromChat(q)
	if _, ok := normalizeEffortRequest(requested); !ok {
		return conversation{}, errChatEffort
	}
	appliedModel, info, e := applyEffortToModel(q.Model, model, requested)
	if e != nil {
		if strings.Contains(strings.ToLower(e.Error()), "reasoning effort") {
			return conversation{}, errChatEffort
		}
		return conversation{}, errChatInvalid
	}
	appliedModel = applyServiceTierToModel(appliedModel, q.ServiceTier)
	return s.performSendWithModel(ctx, q, appliedModel, info)
}

// performSendWithModel 是 performSend 的内部执行体：允许调用方（如 BATCH14 小程序任务执行器）
// 传入按任务解析/覆写思考等级后的模型实例，同时保持既有脱敏、流式/非流式取消、用量记录与落盘逻辑不变。
func (s *chatStore) performSendWithModel(ctx context.Context, q chatRequest, model chatModel, effortInfo ...streamEffortInfo) (conversation, error) {
	q.Text = strings.TrimSpace(q.Text)
	if model == nil || q.Text == "" || len(q.Text) > 16384 {
		return conversation{}, errChatInvalid
	}
	effInfo := streamEffortInfo{}
	if len(effortInfo) > 0 {
		effInfo = effortInfo[0]
	} else {
		requested := requestEffortFromChat(q)
		if _, ok := normalizeEffortRequest(requested); !ok {
			return conversation{}, errChatEffort
		}
		applied, info, e := applyEffortToModel(q.Model, model, requested)
		if e != nil {
			if strings.Contains(strings.ToLower(e.Error()), "reasoning effort") {
				return conversation{}, errChatEffort
			}
			return conversation{}, errChatInvalid
		}
		if applied != nil {
			model = applied
		}
		effInfo = info
	}
	model = applyServiceTierToModel(model, q.ServiceTier)
	effMeta := usageEffortMeta{Requested: effInfo.Requested, Applied: effInfo.Applied, Source: effInfo.Source, Note: effInfo.Note}
	ctxWindow, ctxErr := s.resolveChatContextWindow(ctx, q, q.ID)
	if ctxErr != nil {
		return conversation{}, ctxErr
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 锁屏运行=关闭且会话锁定时，新任务等解锁再开始（ctx 取消即退出）。
	if err := platformWaitForUnlock(runCtx, s.prefs); err != nil {
		return conversation{}, errChatModel
	}
	s.mu.Lock()
	all, e := s.read()
	if e != nil {
		s.mu.Unlock()
		return conversation{}, errChatStorage
	}
	idx := findConversation(all, q.ID)
	if idx < 0 {
		s.mu.Unlock()
		return conversation{}, errChatMissing
	}
	c := all[idx]
	if s.busy[c.ID] || len(c.Messages) >= 80 {
		s.mu.Unlock()
		return conversation{}, errChatBusy
	}
	if e := appendChatAttachments(&c, q); e != nil {
		s.mu.Unlock()
		return conversation{}, errors.New("invalid or unsupported attachment")
	}
	s.busy[c.ID] = true
	s.active[c.ID] = &chatFlight{cancel: cancel}
	s.mu.Unlock()
	msgs := append(c.Messages, chatMessage{"user", q.Text})
	// 发送前强制脱敏：用户消息、历史与附件文本只以占位符形式发给模型，
	// 落盘仍是原文。脱敏失败直接拦下不发、不落假回复，用户消息保留可重试。
	modelMessages, mapping, e := s.modelInputMessagesForModel(q.Model, msgs, c.Attachments, q.SystemContext)
	if e == nil && ctxWindow > 0 {
		modelMessages = truncateChatMessagesToWindow(modelMessages, ctxWindow)
	}
	if e != nil {
		s.mu.Lock()
		delete(s.busy, c.ID)
		delete(s.active, c.ID)
		s.mu.Unlock()
		s.recordUsageWithMeta(q.Model, time.Now(), 0, 0, "unknown", false, "redact_failed", q.Task, false, effMeta)
		return conversation{}, errChatRedact
	}
	started := time.Now()
	// 防休眠：任务真在跑期间持有 OS 唤醒请求（开关关时守卫不生效）。
	platformTaskStarted()
	defer platformTaskFinished()
	reply, e := model.reply(runCtx, s.injectCodingDirective(q.Text, injectECCRules(s.prefs, modelMessages))) // ECC 常驻 + 代码类 directive 条件注入（脱敏后、调用前；不落盘）
	inTok, outTok, usageSrc := modelUsageDetailed(model)
	if e == nil {
		reply = Restore(reply, mapping)
	}
	if e != nil || len(reply) > 16384 || strings.TrimSpace(reply) == "" || runCtx.Err() != nil || ctx.Err() != nil {
		s.recordUsageWithMeta(q.Model, started, inTok, outTok, usageSrc, false, "model_failed", q.Task, false, effMeta)
	} else {
		s.recordUsageWithMeta(q.Model, started, inTok, outTok, usageSrc, true, "", q.Task, false, effMeta)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.busy, c.ID)
	defer delete(s.active, c.ID)
	if e != nil || len(reply) > 16384 || strings.TrimSpace(reply) == "" || runCtx.Err() != nil || ctx.Err() != nil {
		return conversation{}, errChatModel
	}
	all, e = s.read()
	idx = findConversation(all, c.ID)
	if e != nil || idx < 0 {
		return conversation{}, errChatStorage
	}
	c.Messages = append(msgs, chatMessage{"assistant", reply})
	if len(msgs) == 1 {
		title := []rune(strings.Join(strings.Fields(q.Text), " "))
		if len(title) > 38 {
			title = title[:38]
		}
		c.Title = string(title)
	}
	all[idx] = c
	if e = s.write(all); e != nil {
		return conversation{}, errChatStorage
	}
	if effInfo.Requested != "" || effInfo.Applied != "" || effInfo.Note != "" || effInfo.Ignored {
		c.Effort = &effInfo
	}
	return c, nil
}

func (s *chatStore) send(w http.ResponseWriter, r *http.Request, q chatRequest) {
	c, e := s.performSend(r.Context(), q)
	if e != nil {
		var ctxErr *chatContextError
		if errors.As(e, &ctxErr) {
			writeJSONError(w, 400, ctxErr.code, ctxErr.msg)
			return
		}
		code := 502
		switch {
		case errors.Is(e, errChatInvalid), errors.Is(e, errChatRedact), errors.Is(e, errChatEffort):
			code = 400
		case errors.Is(e, errChatBusy):
			code = 409
		case errors.Is(e, errChatMissing):
			code = 404
		case errors.Is(e, errChatStorage):
			code = 500
		case strings.Contains(e.Error(), "attachment"):
			code = 400
		}
		http.Error(w, e.Error(), code)
		return
	}
	emitChat(w, c)
}

// chatRedact 是发送链路的脱敏入口（强制开启、无开关）。变量形式仅供测试注入失败；
// 生产代码永不改写它。返回 err 时调用方必须拦下不发，绝不回退原文。
var chatRedact = Redact

// redactModelMessages 把发给模型的全部消息逐条脱敏，并合并为一份全局映射：
// 同一原值在整段会话（含历史与附件文本，附件已由 chatModelMessages 并入用户消息）
// 永远同一占位符，回复才能用同一份映射还原。历史 assistant 消息落盘的是还原后
// 原文，同样必须脱敏，否则原值会随历史回发给模型。本地落盘的会话不走这里，
// 保留原文供用户自己看；映射只活在内存里，不落盘、不打日志。
func redactModelMessages(messages []chatMessage) ([]chatMessage, map[string]string, error) {
	// 原文里自带的占位符样式全部保留，新占位符避开它们，Restore 不误伤原文。
	reserved := map[string]bool{}
	for _, m := range messages {
		for _, p := range redactPlaceholderRe.FindAllString(m.Content, -1) {
			reserved[p] = true
		}
	}
	mapping := map[string]string{} // 全局占位符 -> 原值
	byValue := map[string]string{} // 原值 -> 全局占位符
	counters := map[string]int{}
	out := make([]chatMessage, len(messages))
	for i, m := range messages {
		masked, local, e := chatRedact(m.Content)
		if e != nil {
			return nil, nil, e
		}
		out[i] = chatMessage{m.Role, masked}
		if len(local) == 0 {
			continue
		}
		// 先给本条每个本地占位符定全局名：按在脱敏文本中出现的顺序编号，
		// 未直接出现的（如嵌在地址原值里的手机号占位符）随后补齐，保证映射值
		// 里的内层占位符也能改写成全局名，Restore 多轮还原不错位。
		remap := map[string]string{} // 本地占位符 -> 全局占位符
		allocate := func(localPlaceholder string) {
			if _, done := remap[localPlaceholder]; done {
				return
			}
			value := local[localPlaceholder]
			if global, ok := byValue[value]; ok {
				remap[localPlaceholder] = global
				return
			}
			label := localPlaceholder[1:strings.LastIndex(localPlaceholder, "_")]
			for {
				counters[label]++
				global := fmt.Sprintf("[%s_%d]", label, counters[label])
				if !reserved[global] && mapping[global] == "" {
					byValue[value] = global
					mapping[global] = value // 占位，内层改写在下面统一做
					remap[localPlaceholder] = global
					return
				}
			}
		}
		for _, p := range redactPlaceholderRe.FindAllString(masked, -1) {
			if _, ok := local[p]; ok {
				allocate(p)
			}
		}
		for p := range local {
			allocate(p)
		}
		rewrite := func(text string) string {
			return redactPlaceholderRe.ReplaceAllStringFunc(text, func(p string) string {
				if global, ok := remap[p]; ok {
					return global
				}
				return p // 原文自带的占位符样式，原样保留
			})
		}
		for localPlaceholder, global := range remap {
			if byValue[local[localPlaceholder]] == global {
				mapping[global] = rewrite(local[localPlaceholder])
			}
		}
		out[i].Content = rewrite(masked)
	}
	return out, mapping, nil
}

func (s *chatStore) selectModel(ctx context.Context, id string) chatModel {
	if m, ok := s.models[id]; ok {
		return m
	}
	if s.hub != nil {
		if m, e := s.hub.resolveModel(ctx, id); e == nil {
			return m
		}
		return nil
	}
	if id == "compatible" && s.provider != nil {
		return s.provider.model()
	}
	return nil
}

type usageReporter interface {
	usage() (int64, int64)
}

func modelUsage(m chatModel) (int64, int64) {
	if r, ok := m.(usageReporter); ok {
		return r.usage()
	}
	return 0, 0
}

type usageDetailedReporter interface {
	usageDetailed() (int64, int64, string)
}

func modelUsageDetailed(m chatModel) (int64, int64, string) {
	if r, ok := m.(usageDetailedReporter); ok {
		in, out, src := r.usageDetailed()
		if src == "" {
			src = "unknown"
		}
		return in, out, src
	}
	if r, ok := m.(usageReporter); ok {
		in, out := r.usage()
		if in > 0 || out > 0 {
			return in, out, "provider"
		}
		return in, out, "unknown"
	}
	return 0, 0, "unknown"
}

func chatChannel(modelID string) string {
	switch {
	case modelID == "compatible":
		return "compatible"
	case strings.HasPrefix(modelID, "preset:"):
		return "preset"
	case strings.HasPrefix(modelID, "magpie:"):
		return "magpie"
	case strings.HasPrefix(modelID, "cli:"):
		return "cli"
	}
	if modelID == "" {
		return "unknown"
	}
	return "custom"
}

func (s *chatStore) recordUsage(modelID string, started time.Time, inTok, outTok int64, success bool, errKind string) {
	src := "unknown"
	if inTok > 0 || outTok > 0 {
		src = "provider"
	}
	s.recordUsageWithSource(modelID, started, inTok, outTok, src, success, errKind)
}

func (s *chatStore) recordUsageWithSource(modelID string, started time.Time, inTok, outTok int64, source string, success bool, errKind string) {
	s.recordUsageWithMeta(modelID, started, inTok, outTok, source, success, errKind, "", false)
}

func (s *chatStore) recordUsageWithMeta(modelID string, started time.Time, inTok, outTok int64, source string, success bool, errKind, task string, truncated bool, effort ...usageEffortMeta) {
	var em usageEffortMeta
	if len(effort) > 0 {
		em = effort[0]
	}
	if s.usage == nil {
		return
	}
	if source != "provider" && source != "estimated" && source != "unknown" {
		source = "unknown"
	}
	model := strings.TrimSpace(modelID)
	if model == "" {
		model = "unknown"
	}
	if len(model) > 120 {
		model = model[:120]
	}
	task = strings.TrimSpace(task)
	if task != "" && len(task) > 120 {
		task = task[:120]
	}
	ev := usageEvent{Model: model, Channel: chatChannel(modelID), Agent: "chat", Task: task,
		InputTokens: inTok, OutputTokens: outTok, DurationMS: time.Since(started).Milliseconds(),
		Success: success && !truncated, Truncated: truncated, ErrorKind: errKind, UsageSource: source,
		ReasoningEffort: em.Requested, ReasoningApplied: em.Applied, ReasoningSource: em.Source, ReasoningNote: em.Note}
	if source != "provider" && (inTok != 0 || outTok != 0) {
		// 非上游真实 usage 不写看似精确的 token 数（unknown 记 0；estimated 只保留调用方显式估算
		// 的口径需 caller 另行标注，此处默认保守归零）。
		ev.InputTokens, ev.OutputTokens = 0, 0
	}
	_, _ = s.usage.record(ev)
	s.recordModelCallLedger(modelID, started, ev.InputTokens, ev.OutputTokens, ev.UsageSource, ev.Success, ev.Truncated, errKind, task, em)
}

func (s *chatStore) ledgerStateDir() string {
	if s.usage != nil && strings.TrimSpace(s.usage.path) != "" {
		return filepath.Dir(s.usage.path)
	}
	if strings.TrimSpace(s.path) != "" {
		return filepath.Dir(s.path)
	}
	return ""
}

func (s *chatStore) recordModelCallLedger(modelID string, started time.Time, inTok, outTok int64, usageSource string, success, truncated bool, errKind, task string, effort ...usageEffortMeta) {
	var em usageEffortMeta
	if len(effort) > 0 {
		em = effort[0]
	}
	dir := s.ledgerStateDir()
	if dir == "" {
		return
	}
	finished := time.Now()
	model := strings.TrimSpace(modelID)
	if model == "" {
		model = "unknown"
	}
	entry := callLedgerEntry{
		Kind: "model", Provider: chatChannel(modelID), Model: model, Agent: "chat",
		Task: task, StartedAtMS: started.UnixMilli(), FinishedAtMS: finished.UnixMilli(),
		DurationMS: finished.Sub(started).Milliseconds(), Attempts: 1, UpstreamCalled: true,
		InputTokens: inTok, OutputTokens: outTok, UsageSource: usageSource,
		ReasoningEffort: em.Requested, ReasoningApplied: em.Applied, ReasoningSource: em.Source, ReasoningNote: em.Note,
	}
	if usageSource != "provider" {
		entry.InputTokens, entry.OutputTokens = 0, 0
		if usageSource != "estimated" {
			entry.UsageSource = "unknown"
		}
	} else if inTok == 0 && outTok == 0 {
		entry.UsageSource = "unknown"
	}
	code := callLedgerErrCode(errKind)
	switch {
	case errKind == "redact_failed":
		entry.Status, entry.FinalResult = "blocked", "blocked"
		entry.Success, entry.UpstreamCalled, entry.Attempts = false, false, 0
		entry.ErrorCode = "redact_failed"
	case success && !truncated:
		entry.Status, entry.FinalResult, entry.Success = "success", "success", true
		entry.ErrorCode = ""
	case truncated:
		entry.Status, entry.FinalResult, entry.Success = "truncated", "truncated", false
		if code == "" {
			code = "stream_truncated"
		}
		entry.ErrorCode = code
		entry.Error = errKind
	default:
		entry.Status, entry.FinalResult, entry.Success = "failed", "failed", false
		if code == "" {
			if strings.TrimSpace(errKind) != "" {
				code = "model_error"
			} else {
				code = "model_failed"
			}
		}
		entry.ErrorCode = code
		entry.Error = errKind
	}
	_ = appendCallLedger(dir, entry, 0, 0)
}

// modelInputMessages adds the personal context (persona/call/name/style/
// instruction/long-term memory, with shared memory folded in as local
// memories) as a system message and applies forced redaction. When prefs
// is not wired it falls back to the shared-memory block alone, so the
// same memory is never injected twice. See wails_rustgo_follow.go.
func (s *chatStore) modelInputMessages(msgs []chatMessage, attachments map[int][]chatAttachment, extraSystem ...string) ([]chatMessage, map[string]string, error) {
	return s.modelInputMessagesForModel("", msgs, attachments, extraSystem...)
}

func (s *chatStore) modelInputMessagesForModel(modelID string, msgs []chatMessage, attachments map[int][]chatAttachment, extraSystem ...string) ([]chatMessage, map[string]string, error) {
	in := chatModelMessages(msgs, attachments)
	prefix := []chatMessage{}
	// personal 在最前（persona→称呼/名字/风格→指令→记忆），专家/技能
	// 等叠加层（extraSystem）随后，与 Rust 层序一致；含用户数据，
	// 随其余消息一并脱敏后才发给模型。
	if block, handled := s.personalSystemBlock(modelID); handled {
		if block != "" {
			prefix = append(prefix, chatMessage{Role: "system", Content: block})
		}
	} else if block := memoryPromptBlock(s.memory); block != "" {
		prefix = append(prefix, chatMessage{Role: "system", Content: block})
	}
	for _, block := range extraSystem {
		if strings.TrimSpace(block) != "" {
			prefix = append(prefix, chatMessage{Role: "system", Content: block})
		}
	}
	if len(prefix) > 0 {
		next := make([]chatMessage, 0, len(in)+len(prefix))
		next = append(next, prefix...)
		next = append(next, in...)
		in = next
	}
	return redactModelMessages(in)
}

// ---------------- 上下文窗口（按会话/窗口持久化 + 聊天截断） ----------------

type chatContextError struct {
	code string
	msg  string
}

func (e *chatContextError) Error() string { return e.msg }

type chatContextSettings struct {
	Conversations map[string]int64 `json:"conversations,omitempty"`
	Windows       map[string]int64 `json:"windows,omitempty"`
	Default       int64            `json:"default,omitempty"`
}

func (s *chatStore) contextPath() string {
	if strings.TrimSpace(s.path) == "" {
		return ""
	}
	return s.path + ".context.json"
}

func (s *chatStore) loadContextSettings() chatContextSettings {
	st := chatContextSettings{Conversations: map[string]int64{}, Windows: map[string]int64{}}
	path := s.contextPath()
	if path == "" {
		return st
	}
	data, e := os.ReadFile(path)
	if e != nil || len(data) > 1<<20 {
		return st
	}
	var got chatContextSettings
	if json.Unmarshal(data, &got) != nil {
		return st
	}
	if got.Conversations == nil {
		got.Conversations = map[string]int64{}
	}
	if got.Windows == nil {
		got.Windows = map[string]int64{}
	}
	return got
}

func (s *chatStore) saveContextSettings(st chatContextSettings) error {
	path := s.contextPath()
	if path == "" {
		return nil
	}
	raw, e := json.Marshal(st)
	if e != nil {
		return e
	}
	return durableAtomicWrite(path, raw, 0600)
}

func (s *chatStore) validateContextWindow(ctx context.Context, model string, tokens int64) error {
	if tokens < 4096 || tokens > 10_000_000 {
		return &chatContextError{code: "invalid_context_window", msg: "上下文长度不合法：需为 4096 到 10000000 之间的整数 token 值"}
	}
	if s.hub != nil && strings.TrimSpace(model) != "" {
		cap, tiers := s.hub.modelContextMeta(ctx, model)
		if cap > 0 && tokens > cap {
			return &chatContextError{code: "context_window_exceeded", msg: "所选上下文长度超过模型物理上限"}
		}
		if len(tiers) > 0 {
			found := false
			for _, v := range tiers {
				if v == tokens {
					found = true
					break
				}
			}
			if !found {
				return &chatContextError{code: "context_window_unsupported", msg: "该模型不支持所选上下文长度档位"}
			}
		}
	}
	return nil
}

func (s *chatStore) resolveChatContextWindow(ctx context.Context, q chatRequest, convID string) (int64, error) {
	s.ctxMu.Lock()
	st := s.loadContextSettings()
	s.ctxMu.Unlock()
	window := q.ContextWindow
	if window <= 0 {
		if convID != "" && st.Conversations[convID] > 0 {
			window = st.Conversations[convID]
		} else if q.WindowID != "" && st.Windows[q.WindowID] > 0 {
			window = st.Windows[q.WindowID]
		} else if st.Default > 0 {
			window = st.Default
		}
	}
	if window <= 0 {
		return 0, nil
	}
	if err := s.validateContextWindow(ctx, q.Model, window); err != nil {
		return 0, err
	}
	return window, nil
}

func (s *chatStore) handleContextWindowAction(w http.ResponseWriter, r *http.Request, q chatRequest) {
	if q.Action == "get_context_window" {
		s.ctxMu.Lock()
		st := s.loadContextSettings()
		s.ctxMu.Unlock()
		window := int64(0)
		switch {
		case q.ID != "" && st.Conversations[q.ID] > 0:
			window = st.Conversations[q.ID]
		case q.WindowID != "" && st.Windows[q.WindowID] > 0:
			window = st.Windows[q.WindowID]
		case st.Default > 0:
			window = st.Default
		}
		pending := false
		if q.ID != "" {
			pending = s.isBusy(q.ID)
		}
		emitChat(w, map[string]any{"ok": true, "context_window": window, "model": q.Model, "pending": pending})
		return
	}
	if err := s.validateContextWindow(r.Context(), q.Model, q.ContextWindow); err != nil {
		var ce *chatContextError
		if errors.As(err, &ce) {
			writeJSONError(w, 400, ce.code, ce.msg)
		} else {
			writeJSONError(w, 400, "invalid_context_window", err.Error())
		}
		return
	}
	keyID, keyWin := strings.TrimSpace(q.ID), strings.TrimSpace(q.WindowID)
	pending := false
	if keyID != "" {
		pending = s.isBusy(keyID)
	} else if keyWin != "" {
		s.mu.Lock()
		pending = len(s.busy) > 0
		s.mu.Unlock()
	}
	s.ctxMu.Lock()
	st := s.loadContextSettings()
	if keyID != "" {
		st.Conversations[keyID] = q.ContextWindow
	} else if keyWin != "" {
		st.Windows[keyWin] = q.ContextWindow
	} else {
		st.Default = q.ContextWindow
		pending = false
	}
	// 有界保存，避免无限增长。
	if len(st.Conversations) > 200 {
		st.Conversations = map[string]int64{keyID: q.ContextWindow}
	}
	if len(st.Windows) > 100 {
		st.Windows = map[string]int64{}
	}
	err := s.saveContextSettings(st)
	s.ctxMu.Unlock()
	if err != nil {
		writeJSONError(w, 500, "context_window_storage_error", "上下文设置保存失败")
		return
	}
	emitChat(w, map[string]any{"ok": true, "context_window": q.ContextWindow, "model": q.Model, "pending": pending, "next_round": pending})
}

func estimateChatTokens(s string) int64 {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return int64((ascii+3)/4 + other)
}

func chatMessageTokens(m chatMessage) int64 {
	return estimateChatTokens(m.Content) + 4
}

// chatContentTokensPrefix estimates tokens for the first n runes of r
// using the same 口径 as estimateChatTokens (content only).
func chatContentTokensPrefix(r []rune, n int) int64 {
	if n > len(r) {
		n = len(r)
	}
	ascii, other := 0, 0
	for _, c := range r[:n] {
		if c < 128 {
			ascii++
		} else {
			other++
		}
	}
	return int64((ascii+3)/4 + other)
}

// truncateChatContentToTokens keeps the longest prefix of s whose estimated
// tokens fit budget (always keeps at least 1 rune so content is never empty).
func truncateChatContentToTokens(s string, budget int64) string {
	r := []rune(s)
	if len(r) <= 1 {
		return s
	}
	if budget < 0 {
		budget = 0
	}
	// 先按预算直接定位前缀长度：ASCII 约 4 字符/token，其余约 1 字符/token。
	ascii, other, cut := 0, 0, len(r)
	for i, c := range r {
		if c < 128 {
			ascii++
		} else {
			other++
		}
		if int64((ascii+3)/4+other) > budget {
			cut = i
			break
		}
	}
	if cut < 1 {
		cut = 1
	}
	return string(r[:cut])
}

// truncateChatMessagesToWindow keeps system prompt messages and the newest
// conversational messages that fit the selected context window (token 口径).
func truncateChatMessagesToWindow(msgs []chatMessage, window int64) []chatMessage {
	if window <= 0 || len(msgs) == 0 {
		return msgs
	}
	var total int64
	keep := make([]bool, len(msgs))
	lastNonSystem := -1
	for i, m := range msgs {
		if m.Role == "system" {
			keep[i] = true
			total += chatMessageTokens(m)
		} else {
			lastNonSystem = i
		}
	}
	if lastNonSystem >= 0 {
		// 从最新消息向前保留连续后缀；当前用户消息必留。
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "system" {
				continue
			}
			t := chatMessageTokens(msgs[i])
			if i == lastNonSystem || total+t <= window {
				keep[i] = true
				total += t
			} else {
				break
			}
		}
	}
	out := make([]chatMessage, 0, len(msgs))
	for i, m := range msgs {
		if keep[i] {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		out = append(out, msgs[len(msgs)-1])
		total = chatMessageTokens(out[0])
	}
	// 仍超出窗口（系统提示或单条消息本身过长）时按优先级直接截断正文：
	// 先裁较早的历史消息，再裁最新消息，最后才裁系统提示。每次按预算前缀
	// 一次截到位，避免长 ASCII 消息在取整边界上逐字循环导致平方级耗时。
	latestIdx := -1
	for i := range out {
		if out[i].Role != "system" {
			latestIdx = i
		}
	}
	trimOne := func(idx int, excess int64) bool {
		if idx < 0 || idx >= len(out) || excess <= 0 {
			return false
		}
		if len([]rune(out[idx].Content)) <= 1 {
			return false
		}
		contentTokens := chatMessageTokens(out[idx]) - 4
		budget := contentTokens - excess
		if budget < 0 {
			budget = 0
		}
		next := truncateChatContentToTokens(out[idx].Content, budget)
		if next == out[idx].Content {
			return false
		}
		oldTokens := chatMessageTokens(out[idx])
		out[idx].Content = next
		total += chatMessageTokens(out[idx]) - oldTokens
		return true
	}
	for total > window {
		excess := total - window
		trimmed := false
		// 1) 较早的历史消息（优先最长者）
		best, bestTokens := -1, int64(0)
		for i := range out {
			if i == latestIdx || out[i].Role == "system" {
				continue
			}
			if t := chatMessageTokens(out[i]); t > bestTokens {
				best, bestTokens = i, t
			}
		}
		if best >= 0 {
			trimmed = trimOne(best, excess)
		}
		// 2) 最新一条消息
		if !trimmed && latestIdx >= 0 {
			trimmed = trimOne(latestIdx, excess)
		}
		// 3) 系统提示
		if !trimmed {
			best, bestTokens = -1, int64(0)
			for i := range out {
				if out[i].Role != "system" {
					continue
				}
				if t := chatMessageTokens(out[i]); t > bestTokens {
					best, bestTokens = i, t
				}
			}
			if best >= 0 {
				trimmed = trimOne(best, excess)
			}
		}
		if !trimmed {
			break
		}
	}
	return out
}
