package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// 测试用手机号均为虚构样式。假模型捕获实际发出的 modelMessages，
// 断言原值绝不出现在发给模型的内容里。

type capturingModel struct {
	calls    int
	captured []chatMessage
	canned   string
}

func (m *capturingModel) reply(_ context.Context, messages []chatMessage) (string, error) {
	m.calls++
	m.captured = append([]chatMessage(nil), messages...)
	return m.canned, nil
}

type capturingStreamModel struct {
	calls    int
	captured []chatMessage
	pieces   []string
}

func (m *capturingStreamModel) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("must stream")
}
func (m *capturingStreamModel) stream(_ context.Context, messages []chatMessage, emit func(string) error) error {
	m.calls++
	m.captured = append([]chatMessage(nil), messages...)
	for _, piece := range m.pieces {
		if e := emit(piece); e != nil {
			return e
		}
	}
	return nil
}

func chatRedactCall(t *testing.T, s *chatStore, q chatRequest) *httptest.ResponseRecorder {
	t.Helper()
	b, e := json.Marshal(q)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func chatRedactCreate(t *testing.T, s *chatStore) string {
	t.Helper()
	w := chatRedactCall(t, s, chatRequest{Action: "create"})
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var c conversation
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	return c.ID
}

func capturedText(messages []chatMessage) string {
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(m.Role)
		b.WriteString(":")
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

func TestChatSendRedactsPhoneAttachmentAndHistoryRestoresReply(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	model := &capturingModel{canned: "已记住[手机号_1]，备用[手机号_2]"}
	s.models["capture"] = model
	id := chatRedactCreate(t, s)

	w := chatRedactCall(t, s, chatRequest{
		Action: "send", ID: id, Model: "capture",
		Text:        "我的手机号是13812345678，请记住",
		Attachments: []chatAttachment{{Name: "contacts.txt", Text: "备用号码13987654321"}},
	})
	if w.Code != 200 {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	sent := capturedText(model.captured)
	if strings.Contains(sent, "13812345678") || strings.Contains(sent, "13987654321") {
		t.Fatalf("original phone leaked to model: %s", sent)
	}
	if !strings.Contains(sent, "我的手机号是[手机号_1]") || !strings.Contains(sent, "备用号码[手机号_2]") {
		t.Fatalf("placeholder missing in model messages: %s", sent)
	}
	var c conversation
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	// 落盘/展示：用户原文保留，回复占位符还原为原号。
	if !strings.Contains(c.Messages[0].Content, "13812345678") ||
		c.Messages[1].Content != "已记住13812345678，备用13987654321" {
		t.Fatalf("stored conversation wrong: %+v", c.Messages)
	}
	if c.Attachments[0][0].Text != "备用号码13987654321" {
		t.Fatalf("attachment not kept verbatim locally: %+v", c.Attachments)
	}

	// 第二轮：历史里用户原文、还原后的 assistant 原文、附件原文都必须重新
	// 脱敏，且同一号码仍是同一占位符。
	model.canned = "还是[手机号_1]"
	w = chatRedactCall(t, s, chatRequest{
		Action: "send", ID: id, Model: "capture", Text: "再确认一次13812345678",
	})
	if w.Code != 200 {
		t.Fatalf("second send: %d %s", w.Code, w.Body)
	}
	sent = capturedText(model.captured)
	if strings.Contains(sent, "13812345678") || strings.Contains(sent, "13987654321") {
		t.Fatalf("original phone leaked via history: %s", sent)
	}
	if strings.Count(sent, "[手机号_1]") < 3 || !strings.Contains(sent, "[手机号_2]") {
		t.Fatalf("history placeholders inconsistent: %s", sent)
	}
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	if c.Messages[3].Content != "还是13812345678" {
		t.Fatalf("second reply not restored: %+v", c.Messages)
	}
}

func TestChatStreamRedactsAndRestoresSplitPlaceholder(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	// 占位符被 delta 切碎：单独的 "["、半截标签、无右括号三段。
	model := &capturingStreamModel{pieces: []string{"你的号码是[", "手机", "号_1", "]，记下了"}}
	s.models["capture-stream"] = model
	id := chatRedactCreate(t, s)

	w := chatRedactCall(t, s, chatRequest{
		Action: "stream", ID: id, Model: "capture-stream", Text: "手机号13812345678",
	})
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	sent := capturedText(model.captured)
	if strings.Contains(sent, "13812345678") || !strings.Contains(sent, "[手机号_1]") {
		t.Fatalf("stream model messages not redacted: %s", sent)
	}
	var deltas strings.Builder
	var final streamChatEvent
	for _, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
		var ev streamChatEvent
		if e := json.Unmarshal([]byte(line), &ev); e != nil {
			t.Fatalf("bad event %q: %v", line, e)
		}
		switch ev.Type {
		case "delta":
			if strings.Contains(ev.Delta, "[手机号") || strings.Contains(ev.Delta, "号_1") {
				t.Fatalf("placeholder fragment leaked in delta: %q", ev.Delta)
			}
			deltas.WriteString(ev.Delta)
		case "end":
			final = ev
		}
	}
	if deltas.String() != "你的号码是13812345678，记下了" {
		t.Fatalf("streamed deltas not restored: %q", deltas.String())
	}
	if final.State != "complete" || final.Conversation == nil ||
		final.Conversation.Messages[1].Content != "你的号码是13812345678，记下了" ||
		!strings.Contains(final.Conversation.Messages[0].Content, "13812345678") {
		t.Fatalf("bad final event: %+v", final)
	}
	stored, e := s.read()
	if e != nil || len(stored) != 1 || stored[0].Messages[1].Content != "你的号码是13812345678，记下了" {
		t.Fatalf("stored stream reply wrong: %+v %v", stored, e)
	}
}

func TestChatRedactFailureBlocksSendAndStreamWithoutCallingModel(t *testing.T) {
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	sendModel := &capturingModel{canned: "不应被调用"}
	streamModel := &capturingStreamModel{pieces: []string{"不应被调用"}}
	s.models["capture"] = sendModel
	s.models["capture-stream"] = streamModel
	id := chatRedactCreate(t, s)

	original := chatRedact
	chatRedact = func(string) (string, map[string]string, error) {
		return "", nil, errors.New("injected redaction failure")
	}
	defer func() { chatRedact = original }()

	w := chatRedactCall(t, s, chatRequest{
		Action: "send", ID: id, Model: "capture", Text: "手机号13812345678",
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "redaction failed") {
		t.Fatalf("send not blocked with clear error: %d %s", w.Code, w.Body)
	}
	w = chatRedactCall(t, s, chatRequest{
		Action: "stream", ID: id, Model: "capture-stream", Text: "手机号13812345678",
	})
	if !strings.Contains(w.Body.String(), `"type":"error"`) ||
		!strings.Contains(w.Body.String(), "redaction failed") {
		t.Fatalf("stream did not emit error event: %s", w.Body)
	}
	if sendModel.calls != 0 || streamModel.calls != 0 {
		t.Fatalf("model called despite redaction failure: send=%d stream=%d",
			sendModel.calls, streamModel.calls)
	}
	// 不落假回复、不吞用户消息：会话仍为空，同一条消息可重试。
	stored, e := s.read()
	if e != nil || len(stored) != 1 || len(stored[0].Messages) != 0 {
		t.Fatalf("failed redaction changed stored conversation: %+v %v", stored, e)
	}
	chatRedact = original
	sendModel.canned = "收到[手机号_1]"
	w = chatRedactCall(t, s, chatRequest{
		Action: "send", ID: id, Model: "capture", Text: "手机号13812345678",
	})
	if w.Code != 200 || sendModel.calls != 1 {
		t.Fatalf("retry after redaction failure failed: %d %s", w.Code, w.Body)
	}
	stored, e = s.read()
	if e != nil || len(stored[0].Messages) != 2 ||
		stored[0].Messages[1].Content != "收到13812345678" {
		t.Fatalf("retry not stored restored: %+v %v", stored, e)
	}
}
