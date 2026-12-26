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
	"strings"
	"sync"
)

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type conversation struct {
	Attachments map[int][]chatAttachment `json:"attachments,omitempty"`
	ID          string                   `json:"id"`
	Title       string                   `json:"title"`
	Messages    []chatMessage            `json:"messages"`
	Partial     map[int]string           `json:"partial,omitempty"`
}
type chatModel interface {
	reply(context.Context, []chatMessage) (string, error)
}
type fixtureModel struct{}

func (fixtureModel) reply(ctx context.Context, _ []chatMessage) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "这是离线模拟的示例回复。配置真实模型后，这里会显示模型的回答。", nil
}

type chatStore struct {
	provider *providerSettings
	path     string
	models   map[string]chatModel
	mu       sync.Mutex
	busy     map[string]bool
	active   map[string]*chatFlight
}
type chatRequest struct {
	Attachments []chatAttachment `json:"attachments,omitempty"`
	Action      string           `json:"action"`
	ID          string           `json:"id"`
	Model       string           `json:"model"`
	Text        string           `json:"text"`
}

func newChatStore(path string) *chatStore {
	return &chatStore{path: path, models: map[string]chatModel{"fixture": fixtureModel{}}, busy: map[string]bool{}, active: map[string]*chatFlight{}}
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
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".chat-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(all); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	info, e := os.Stat(f.Name())
	if e != nil {
		return e
	}
	if info.Size() > chatFileLimit {
		return errors.New("conversation data too large")
	}
	return os.Rename(f.Name(), s.path)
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
		if q.Action == "stop" {
			if !s.stopChat(q.ID) {
				http.Error(w, "no active response", 409)
				return
			}
			emitChat(w, map[string]bool{"ok": true})
			return
		}
		if q.Action == "models" {
			ids := []string{"fixture"}
			if s.selectModel("compatible") != nil {
				ids = append(ids, "compatible")
			}
			emitChat(w, ids)
			return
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
			if q.Action == "stream" {
				s.streamChat(w, r, q, all[idx])
			} else {
				s.send(w, r, q, all[idx])
			}
			return
		}
		defer s.mu.Unlock()
		switch q.Action {
		case "list":
			for i := range all {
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
			if len(all) >= 80 {
				http.Error(w, "conversation limit reached", 409)
				return
			}

			raw := make([]byte, 16)
			if _, err := rand.Read(raw); err != nil {
				http.Error(w, "could not assign id", 500)
				return
			}
			id := hex.EncodeToString(raw)
			c := conversation{ID: id, Title: "New conversation", Messages: []chatMessage{}}
			if e = s.write(append([]conversation{c}, all...)); e != nil {
				http.Error(w, "could not save conversation", 500)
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
func (s *chatStore) send(w http.ResponseWriter, r *http.Request, q chatRequest, c conversation) {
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
	if e := appendChatAttachments(&c, q); e != nil {
		s.mu.Unlock()
		http.Error(w, "invalid or unsupported attachment", 400)
		return
	}
	s.busy[c.ID] = true
	s.mu.Unlock()
	msgs := append(c.Messages, chatMessage{"user", q.Text})
	// 发送前强制脱敏：用户消息、历史与附件文本只以占位符形式发给模型，
	// 落盘仍是原文。脱敏失败直接拦下不发、不落假回复，用户消息保留可重试。
	modelMessages, mapping, e := redactModelMessages(chatModelMessages(msgs, c.Attachments))
	if e != nil {
		s.mu.Lock()
		delete(s.busy, c.ID)
		s.mu.Unlock()
		http.Error(w, "redaction failed; message not sent", 400)
		return
	}
	reply, e := model.reply(r.Context(), modelMessages)
	if e == nil {
		reply = Restore(reply, mapping)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.busy, c.ID)
	if e != nil || len(reply) > 16384 || strings.TrimSpace(reply) == "" || r.Context().Err() != nil {
		http.Error(w, "model produced no usable reply", 502)
		return
	}
	all, e := s.read()
	idx := findConversation(all, c.ID)
	if e != nil || idx < 0 {
		http.Error(w, "conversation storage unavailable", 500)
		return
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
		http.Error(w, "could not save reply", 500)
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

func (s *chatStore) selectModel(id string) chatModel {
	if id == "compatible" && s.provider != nil {
		return s.provider.model()
	}
	return s.models[id]
}
