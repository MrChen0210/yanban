package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

type chatFlight struct {
	cancel  context.CancelFunc
	stopped bool
}

type streamUsageInfo struct {
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	Source       string `json:"source"` // provider | estimated | unknown
}

type streamChatEvent struct {
	Type             string           `json:"type"`
	Seq              int64            `json:"seq"`
	StreamID         string           `json:"stream_id,omitempty"`
	Task             string           `json:"task,omitempty"`
	Delta            string           `json:"delta,omitempty"`
	State            string           `json:"state,omitempty"`
	Error            string           `json:"error,omitempty"`
	ErrorCode        string           `json:"error_code,omitempty"`
	Truncated        bool             `json:"truncated,omitempty"`
	RedactionBlocked bool             `json:"redaction_blocked,omitempty"`
	Usage            *streamUsageInfo `json:"usage,omitempty"`
	Conversation     *conversation    `json:"conversation,omitempty"`
	// BATCH16: 思考等级采用情况（start/end 事件携带；不支持的模型 applied 为空、ignored=true 并给出 note）。
	Effort *streamEffortInfo `json:"effort,omitempty"`
}

const (
	streamReplayMaxEvents = 512
	streamReplayMaxBytes  = 256 << 10
)

// chatStreamLog 是每个会话最近一次流式响应的有界重放日志（BATCH9 起落盘持久化，
// 同时保留内存缓存）。新流覆盖旧流；超过条数/字节上限时丢弃最旧事件，并通过
// FirstSeq 让过旧 last_seq 的客户端收到 resync_required，而不是悄悄漏事件。
type chatStreamLog struct {
	ID             string
	ConversationID string
	Events         []streamChatEvent
	sizes          []int
	Bytes          int
	FirstSeq       int64
	LastSeq        int64
	Complete       bool
	DiskLines      [][]byte
	DiskSizes      []int
	DiskAtMS       []int64
}

type streamWriteError struct {
	err     error
	timeout bool
}

func (e *streamWriteError) Error() string { return e.err.Error() }
func (e *streamWriteError) Unwrap() error { return e.err }

func newStreamWriteError(err error) *streamWriteError {
	timeout := false
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		timeout = true
	}
	if strings.Contains(strings.ToLower(err.Error()), "deadline") || strings.Contains(strings.ToLower(err.Error()), "timeout") {
		timeout = true
	}
	return &streamWriteError{err: err, timeout: timeout}
}

func (s *chatStore) streamWriteTimeout() time.Duration {
	if s.writeTimeout > 0 {
		return s.writeTimeout
	}
	return 10 * time.Second
}

func (s *chatStore) beginStreamLog(convID string) *chatStreamLog {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	log := &chatStreamLog{ID: hex.EncodeToString(raw), ConversationID: convID}
	s.streamMu.Lock()
	if s.streamLogs == nil {
		s.streamLogs = map[string]*chatStreamLog{}
	}
	s.streamLogs[convID] = log
	// 新流覆盖同会话旧流：轮转重写落盘日志，旧流事件不再可重放。
	s.rewriteStreamLogFileLocked()
	s.streamMu.Unlock()
	return log
}

func streamEventSize(ev streamChatEvent) int {
	raw, e := json.Marshal(ev)
	if e != nil {
		return len(ev.Delta) + 128
	}
	return len(raw)
}

func (s *chatStore) appendStreamEvent(log *chatStreamLog, ev streamChatEvent) int {
	size := streamEventSize(ev)
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if ev.Type == "end" {
		log.Complete = true
	}
	log.Events = append(log.Events, ev)
	log.sizes = append(log.sizes, size)
	log.Bytes += size
	log.LastSeq = ev.Seq
	if log.FirstSeq == 0 {
		log.FirstSeq = ev.Seq
	}
	for len(log.Events) > 1 && (len(log.Events) > streamReplayMaxEvents || log.Bytes > streamReplayMaxBytes) {
		log.Bytes -= log.sizes[0]
		log.Events = log.Events[1:]
		log.sizes = log.sizes[1:]
		if len(log.DiskLines) > 0 {
			log.DiskLines = log.DiskLines[1:]
		}
		if len(log.DiskSizes) > 0 {
			log.DiskSizes = log.DiskSizes[1:]
		}
		if len(log.DiskAtMS) > 0 {
			log.DiskAtMS = log.DiskAtMS[1:]
		}
		log.FirstSeq = log.Events[0].Seq
	}
	if len(log.Events) == 1 {
		log.FirstSeq = log.Events[0].Seq
	}
	// 即使单个终态事件超过内存字节上限也保留这一条；更早事件已被裁剪，重连时
	// 过旧 last_seq 会明确得到 resync_required。
	s.appendStreamDiskLocked(log, ev)
	return size
}

func (s *chatStore) resumeStream(w http.ResponseWriter, q chatRequest) {
	w.Header().Set("Cache-Control", "no-store")
	s.streamMu.Lock()
	log := s.streamLogs[q.ID]
	resyncMsg := ""
	var events []streamChatEvent
	complete := false
	streamID := ""
	earliestSeq := int64(0)
	lastSeq := int64(0)
	if log != nil {
		streamID = log.ID
		earliestSeq = log.FirstSeq
		lastSeq = log.LastSeq
	}
	if log == nil {
		resyncMsg = "没有可恢复的流（服务可能已重启或已开始新的回复），请重新发送消息"
	} else if q.StreamID != "" && q.StreamID != log.ID {
		resyncMsg = "stream_id 与服务端保留的流不匹配，请重新同步"
		earliestSeq, lastSeq = 0, 0
	} else if len(log.Events) == 0 {
		resyncMsg = "流事件已超出落盘保留窗口，请重新同步会话"
		earliestSeq = 0
	} else if q.LastSeq < 0 || q.LastSeq > log.LastSeq {
		resyncMsg = "last_seq 无效或超出服务端保留范围，请重新同步"
	} else if q.LastSeq < log.FirstSeq-1 {
		resyncMsg = "last_seq 之前的事件已超出保留窗口，请重新同步会话"
	} else {
		complete = log.Complete
		for _, ev := range log.Events {
			if ev.Seq > q.LastSeq {
				events = append(events, ev)
			}
		}
	}
	recovery := s.streamRecoveryViewLocked()
	retention := map[string]any{
		"max_events": s.effectiveStreamDiskMaxEvents(), "max_bytes": s.effectiveStreamDiskMaxBytes(),
	}
	persistErr := s.streamPersistErr
	s.streamMu.Unlock()
	if resyncMsg != "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusConflict)
		body := map[string]any{
			"ok": false, "error_code": "resync_required", "error": resyncMsg, "stream_id": streamID,
			"earliest_seq": earliestSeq, "last_seq": lastSeq, "retention": retention,
		}
		for k, v := range recovery {
			body[k] = v
		}
		if persistErr != "" {
			body["persist_error"] = persistErr
		}
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Yanban-Stream-Id", streamID)
	w.Header().Set("X-Yanban-Stream-Complete", map[bool]string{true: "true", false: "false"}[complete])
	if earliestSeq > 0 {
		w.Header().Set("X-Yanban-Stream-Earliest-Seq", fmt.Sprintf("%d", earliestSeq))
	}
	w.Header().Set("X-Yanban-Stream-Last-Seq", fmt.Sprintf("%d", lastSeq))
	if len(events) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}
	flusher, _ := w.(http.Flusher)
	for _, ev := range events {
		if e := json.NewEncoder(w).Encode(ev); e != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func (s *chatStore) stopChat(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.active[id]
	if run == nil {
		return false
	}
	run.stopped = true
	run.cancel()
	return true
}

// classifyChatStreamError 返回 (人话错误文本, 结构化 error_code)。
func classifyChatStreamError(e error, ctx context.Context) (text, code string) {
	if e == nil {
		return "", ""
	}
	var we *streamWriteError
	if errors.As(e, &we) {
		if we.timeout {
			return "client write timeout", "backpressure_timeout"
		}
		return "client write failed", "client_write_error"
	}
	var mse *modelStreamError
	if errors.As(e, &mse) {
		code = mse.Code
		if code == "" {
			code = "model_error"
		}
		return "model request failed", code
	}
	if errors.Is(e, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "model request failed", "upstream_timeout"
	}
	if errors.Is(e, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return "", "client_cancelled"
	}
	if strings.Contains(strings.ToLower(e.Error()), "too long") || strings.Contains(strings.ToLower(e.Error()), "too large") {
		return "model request failed", "response_too_long"
	}
	return "model request failed", "model_error"
}

// Called under the store lock, just like send. Only one model request is
// allowed per conversation. No retries are issued after a stream starts.
//
// BATCH7:
//   - seq 在每个事件上单调递增（start/delta/error/end）；
//   - 客户端取消/断开通过 context 传播取消上游请求（compatibleModel 使用
//     NewRequestWithContext）；本函数无额外后台 goroutine，不会泄漏；
//   - 慢消费者背压：事件同步写入 ResponseWriter（无无界队列），每写一次设置
//     write deadline（默认 10s）；写超时/失败返回结构化 client_write_error /
//     backpressure_timeout 并中止上游，内存仅保留 16KB 文本与有界重放缓冲；
//   - 上游中途错误映射 error_code，已产出部分落盘并在 error/end 事件标注
//     truncated=true；usage 仅按上游真实 usage 落账，缺失标 source=unknown。
func (s *chatStore) streamChat(w http.ResponseWriter, r *http.Request, q chatRequest, c conversation) {
	q.Text = strings.TrimSpace(q.Text)
	model := s.selectModel(r.Context(), q.Model)
	if model == nil || q.Text == "" || len(q.Text) > 16384 {
		s.mu.Unlock()
		http.Error(w, "invalid message or model", 400)
		return
	}
	requested := requestEffortFromChat(q)
	if _, ok := normalizeEffortRequest(requested); !ok {
		s.mu.Unlock()
		writeJSONError(w, 400, "invalid_reasoning_effort", "思考等级不合法：仅支持 auto / none / minimal / low / medium / high / xhigh / max")
		return
	}
	appliedModel, effInfo, effErr := applyEffortToModel(q.Model, model, requested)
	if effErr != nil {
		s.mu.Unlock()
		if strings.Contains(strings.ToLower(effErr.Error()), "reasoning effort") {
			writeJSONError(w, 400, "invalid_reasoning_effort", "思考等级不合法：仅支持 auto / none / minimal / low / medium / high / xhigh / max")
			return
		}
		http.Error(w, "invalid message or model", 400)
		return
	}
	if appliedModel != nil {
		model = appliedModel
	}
	model = applyServiceTierToModel(model, q.ServiceTier)
	effMeta := usageEffortMeta{Requested: effInfo.Requested, Applied: effInfo.Applied, Source: effInfo.Source, Note: effInfo.Note}
	ctxWindow, ctxErr := s.resolveChatContextWindow(r.Context(), q, c.ID)
	if ctxErr != nil {
		s.mu.Unlock()
		var ce *chatContextError
		if errors.As(ctxErr, &ce) {
			writeJSONError(w, 400, ce.code, ce.msg)
		} else {
			writeJSONError(w, 400, "invalid_context_window", ctxErr.Error())
		}
		return
	}
	// 锁屏运行=关闭且会话锁定时，新任务等解锁再开始；等待期间放开
	// chat 锁不堵其他会话，回来后照常走 busy 检查。
	s.mu.Unlock()
	if err := platformWaitForUnlock(r.Context(), s.prefs); err != nil {
		return
	}
	s.mu.Lock()
	if all, readErr := s.read(); readErr == nil {
		if idx := findConversation(all, c.ID); idx >= 0 {
			c = all[idx]
		}
	}
	if s.busy[c.ID] || len(c.Messages) >= 80 {
		s.mu.Unlock()
		http.Error(w, "conversation busy or full", 409)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.mu.Unlock()
		http.Error(w, "stream response unavailable", 503)
		return
	}
	if e := appendChatAttachments(&c, q); e != nil {
		s.mu.Unlock()
		http.Error(w, "invalid or unsupported attachment", 400)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	run := &chatFlight{cancel: cancel}
	s.busy[c.ID] = true
	s.active[c.ID] = run
	s.mu.Unlock()
	log := s.beginStreamLog(c.ID)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Yanban-Stream-Id", log.ID)
	var seq int64
	write := func(event streamChatEvent) error {
		seq++
		event.Seq = seq
		if event.StreamID == "" {
			event.StreamID = log.ID
		}
		if event.Task == "" {
			event.Task = q.Task
		}
		s.appendStreamEvent(log, event)
		rc := http.NewResponseController(w)
		if d := s.streamWriteTimeout(); d > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(d))
		}
		if e := json.NewEncoder(w).Encode(event); e != nil {
			return newStreamWriteError(e)
		}
		flusher.Flush()
		return nil
	}
	messages := append(c.Messages, chatMessage{"user", q.Text})
	// 发送前强制脱敏（与 send 同路）：失败发 error 事件并以 interrupted 收尾，
	// 不调用模型、不落盘，用户草稿保留可重试。
	modelMessages, mapping, redactErr := s.modelInputMessagesForModel(q.Model, messages, c.Attachments, q.SystemContext)
	if redactErr == nil && ctxWindow > 0 {
		modelMessages = truncateChatMessagesToWindow(modelMessages, ctxWindow)
	}
	if redactErr != nil {
		s.mu.Lock()
		delete(s.active, c.ID)
		delete(s.busy, c.ID)
		s.mu.Unlock()
		s.recordUsageWithMeta(q.Model, time.Now(), 0, 0, "unknown", false, "redact_failed", q.Task, false, effMeta)
		_ = write(streamChatEvent{Type: "error", Error: "redaction failed; message not sent", ErrorCode: "redaction_failed"})
		_ = write(streamChatEvent{Type: "end", State: "interrupted", Error: "redaction failed; message not sent", ErrorCode: "redaction_failed", Effort: &effInfo})
		return
	}
	modelMessages = s.injectCodingDirective(q.Text, injectECCRules(s.prefs, modelMessages)) // ECC 常驻 + 代码类 directive 条件注入（与 send 同路）
	var text strings.Builder                                                                // 还原后累积文本，展示与落盘都用它
	// 流式还原：占位符可能被 delta 切碎（如 "[手机" + "号_1]"）。每片先拼到
	// pending，只发出尾部不可能是已知占位符前缀的安全部分，疑似片段留待
	// 下一片拼齐；流结束（完成/中断/停止）时 flush 尾部再还原。
	keys := make([]string, 0, len(mapping))
	maxKey := 0
	for k := range mapping {
		keys = append(keys, k)
		if len(k) > maxKey {
			maxKey = len(k)
		}
	}
	holdback := func(s string) int {
		limit := len(s)
		if limit > maxKey-1 {
			limit = maxKey - 1
		}
		for n := limit; n > 0; n-- {
			suffix := s[len(s)-n:]
			for _, k := range keys {
				if len(k) > n && strings.HasPrefix(k, suffix) {
					return n
				}
			}
		}
		return 0
	}
	pending := ""
	emitRestored := func(restored string) error {
		if restored == "" {
			return nil
		}
		if text.Len()+len(restored) > 16384 {
			return &modelStreamError{Code: "response_too_long", Err: errors.New("model response too long")}
		}
		text.WriteString(restored)
		return write(streamChatEvent{Type: "delta", Delta: restored})
	}
	emit := func(piece string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pending += piece
		hold := holdback(pending)
		safe := pending[:len(pending)-hold]
		pending = pending[len(pending)-hold:]
		return emitRestored(Restore(safe, mapping))
	}
	flush := func() error {
		if pending == "" {
			return nil
		}
		tail := Restore(pending, mapping)
		pending = ""
		return emitRestored(tail)
	}
	e := write(streamChatEvent{Type: "start", Effort: &effInfo})
	started := time.Now()
	// 防休眠：流式任务真在跑期间持有 OS 唤醒请求（开关关时不生效）。
	platformTaskStarted()
	defer platformTaskFinished()
	if e == nil {
		if streamed, ok := model.(streamingChatModel); ok {
			e = streamed.stream(ctx, modelMessages, emit)
		} else {
			var result string
			result, e = model.reply(ctx, modelMessages)
			if e == nil {
				e = emit(result)
			}
		}
	}
	inTok, outTok, usageSrc := modelUsageDetailed(model)
	if usageSrc != "provider" {
		inTok, outTok = 0, 0 // 非上游真实 usage 不报看似精确的 token 数
	}
	if flushErr := flush(); e == nil {
		e = flushErr
	}
	status := "complete"
	if run.stopped {
		status = "stopped"
	} else if e != nil || ctx.Err() != nil {
		status = "interrupted"
	}
	streamErrText, streamErrCode := "", ""
	if e != nil {
		wrappedCancel := errors.Is(e, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)
		switch {
		case run.stopped:
			streamErrCode = "cancelled"
		case wrappedCancel:
			streamErrCode = "client_cancelled"
		default:
			streamErrText, streamErrCode = classifyChatStreamError(e, ctx)
		}
	} else if ctx.Err() != nil {
		if run.stopped {
			streamErrCode = "cancelled"
		} else {
			streamErrCode = "client_cancelled"
		}
	}
	if status == "complete" && strings.TrimSpace(text.String()) == "" {
		status = "interrupted"
		if streamErrCode == "" {
			streamErrCode = "empty_response"
		}
	}
	hasText := strings.TrimSpace(text.String()) != ""
	truncated := status != "complete" && hasText
	usageInfo := &streamUsageInfo{InputTokens: inTok, OutputTokens: outTok, Source: usageSrc}
	// provider 中途报错/限流等：额外发结构化 error 事件（用户主动停止/断线不刷错误事件，
	// 以保持既有停止流事件序列兼容）。
	if streamErrText != "" || (streamErrCode != "" && streamErrCode != "cancelled" && streamErrCode != "client_cancelled") {
		_ = write(streamChatEvent{Type: "error", Error: streamErrText, ErrorCode: streamErrCode, Truncated: truncated})
	}
	end := func() streamChatEvent {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer delete(s.active, c.ID)
		defer delete(s.busy, c.ID)
		if strings.TrimSpace(text.String()) == "" {
			if status == "complete" {
				status = "interrupted"
			}
			errKind := streamErrText
			if errKind == "" && streamErrCode != "" && streamErrCode != "cancelled" {
				errKind = streamErrCode
			}
			s.recordUsageWithMeta(q.Model, started, inTok, outTok, usageSrc, status == "complete", errKind, q.Task, truncated, effMeta)
			return streamChatEvent{Type: "end", State: status, Error: streamErrText, ErrorCode: streamErrCode, Truncated: false, Usage: usageInfo, Effort: &effInfo}
		}
		all, readErr := s.read()
		idx := findConversation(all, c.ID)
		if readErr != nil || idx < 0 {
			s.recordUsageWithMeta(q.Model, started, inTok, outTok, usageSrc, false, "save_failed", q.Task, truncated, effMeta)
			return streamChatEvent{Type: "end", State: "save_failed", Error: streamErrText, ErrorCode: "save_failed", Truncated: truncated, Usage: usageInfo, Effort: &effInfo}
		}
		c.Messages = append(messages, chatMessage{"assistant", text.String()})
		if len(messages) == 1 {
			title := []rune(strings.Join(strings.Fields(q.Text), " "))
			if len(title) > 38 {
				title = title[:38]
			}
			c.Title = string(title)
		}
		if status != "complete" {
			if c.Partial == nil {
				c.Partial = map[int]string{}
			}
			c.Partial[len(c.Messages)-1] = status
		}
		all[idx] = c
		errKind := streamErrText
		if errKind == "" && streamErrCode != "" && streamErrCode != "cancelled" {
			errKind = streamErrCode
		}
		s.recordUsageWithMeta(q.Model, started, inTok, outTok, usageSrc, status == "complete", errKind, q.Task, truncated, effMeta)
		if s.write(all) != nil {
			return streamChatEvent{Type: "end", State: "save_failed", Error: streamErrText, ErrorCode: "save_failed", Truncated: truncated, Usage: usageInfo, Effort: &effInfo}
		}
		outC := c
		if effInfo.Requested != "" || effInfo.Applied != "" || effInfo.Note != "" || effInfo.Ignored {
			outC.Effort = &effInfo
		}
		return streamChatEvent{Type: "end", State: status, Error: streamErrText, ErrorCode: streamErrCode, Truncated: truncated, Usage: usageInfo, Conversation: &outC, Effort: &effInfo}
	}()
	_ = write(end)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "error": message})
}
