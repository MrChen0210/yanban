package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

type chatFlight struct {
	cancel  context.CancelFunc
	stopped bool
}
type streamChatEvent struct {
	Type         string        `json:"type"`
	Delta        string        `json:"delta,omitempty"`
	State        string        `json:"state,omitempty"`
	Error        string        `json:"error,omitempty"`
	Conversation *conversation `json:"conversation,omitempty"`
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

// Called under the store lock, just like send. Only one model request is
// allowed per conversation. No retries are issued after a stream starts.
func (s *chatStore) streamChat(w http.ResponseWriter, r *http.Request, q chatRequest, c conversation) {
	q.Text = strings.TrimSpace(q.Text)
	model := s.selectModel(q.Model)
	if model == nil || q.Text == "" || len(q.Text) > 16384 {
		s.mu.Unlock()
		http.Error(w, "invalid message or model", 400)
		return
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
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	write := func(event streamChatEvent) error {
		if e := json.NewEncoder(w).Encode(event); e != nil {
			return e
		}
		flusher.Flush()
		return nil
	}
	messages := append(c.Messages, chatMessage{"user", q.Text})
	// 发送前强制脱敏（与 send 同路）：失败发 error 事件并以 interrupted 收尾，
	// 不调用模型、不落盘，用户草稿保留可重试。
	modelMessages, mapping, redactErr := redactModelMessages(chatModelMessages(messages, c.Attachments))
	if redactErr != nil {
		s.mu.Lock()
		delete(s.active, c.ID)
		delete(s.busy, c.ID)
		s.mu.Unlock()
		_ = write(streamChatEvent{Type: "error", Error: "redaction failed; message not sent"})
		_ = write(streamChatEvent{Type: "end", State: "interrupted"})
		return
	}
	// ECC 内置规则常驻注入（与 send 同路，脱敏后、调用前）。
	modelMessages = injectECCRules(s.prefs, modelMessages)
	var text strings.Builder // 还原后累积文本，展示与落盘都用它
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
			return errors.New("model response too long")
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
	e := write(streamChatEvent{Type: "start"})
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
	// 无论完成、中断还是用户停止，缓冲尾部都要还原后补发并计入落盘文本；
	// flush 不查 ctx（停止时连接仍开着），超长则按原有 too-long 语义丢弃尾部。
	if flushErr := flush(); e == nil {
		e = flushErr
	}
	end := func() streamChatEvent {
		s.mu.Lock()
		defer s.mu.Unlock()
		defer delete(s.active, c.ID)
		defer delete(s.busy, c.ID)
		status := "complete"
		if run.stopped {
			status = "stopped"
		} else if e != nil || ctx.Err() != nil {
			status = "interrupted"
		}
		if strings.TrimSpace(text.String()) == "" {
			if status == "complete" {
				status = "interrupted"
			}
			return streamChatEvent{Type: "end", State: status}
		}
		all, readErr := s.read()
		idx := findConversation(all, c.ID)
		if readErr != nil || idx < 0 {
			return streamChatEvent{Type: "end", State: "save_failed"}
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
		if s.write(all) != nil {
			return streamChatEvent{Type: "end", State: "save_failed"}
		}
		return streamChatEvent{Type: "end", State: status, Conversation: &c}
	}()
	_ = write(end)
}
