package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type streamingChatModel interface {
	stream(context.Context, []chatMessage, func(string) error) error
}

// modelStreamError 是流式上游的结构化错误，供聊天流映射 error_code（限流/
// 鉴权/中途断开/内容非法等），不把上游细节直接透出给前端。
type modelStreamError struct {
	Code       string
	Status     int
	RetryAfter int
	Err        error
}

func (e *modelStreamError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}
func (e *modelStreamError) Unwrap() error { return e.Err }

func parseRetryAfterSeconds(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, e := strconv.Atoi(v); e == nil && n >= 0 {
		if n > 3600 {
			n = 3600
		}
		return n
	}
	if t, e := http.ParseTime(v); e == nil {
		sec := int(time.Until(t).Seconds())
		if sec < 0 {
			return 0
		}
		if sec > 3600 {
			sec = 3600
		}
		return sec
	}
	return 0
}

func modelStreamHTTPError(status int, retryAfter string) *modelStreamError {
	code := "upstream_http_error"
	switch {
	case status == http.StatusTooManyRequests:
		code = "rate_limited"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		code = "auth_failed"
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		code = "upstream_timeout"
	case status >= 500:
		code = "upstream_error"
	}
	return &modelStreamError{Code: code, Status: status, RetryAfter: parseRetryAfterSeconds(retryAfter), Err: errors.New("model did not return a stream")}
}

func (m *compatibleModel) stream(ctx context.Context, messages []chatMessage, delta func(string) error) error {
	m.resetUsage()
	if m.usesCPChat() {
		return m.streamCP(ctx, messages, delta)
	}
	out := m.baseChatBody(messages)
	out["stream"] = true
	out["stream_options"] = map[string]any{"include_usage": true}
	data, e := json.Marshal(out)
	if e != nil {
		return &modelStreamError{Code: "request_encode_error", Err: errors.New("cannot encode model request")}
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(data))
	if e != nil {
		return &modelStreamError{Code: "request_build_error", Err: errors.New("cannot build model stream")}
	}
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	client := *m.client
	client.Timeout = 2 * time.Minute
	resp, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ne interface{ Timeout() bool }
		if errors.As(e, &ne) && ne.Timeout() {
			return &modelStreamError{Code: "upstream_timeout", Err: errors.New("model stream connection failed")}
		}
		return &modelStreamError{Code: "network_error", Err: errors.New("model stream connection failed")}
	}
	defer resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || media != "text/event-stream" {
		return modelStreamHTTPError(resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	return consumeModelSSEWithUsage(resp.Body, delta, func(in, out int64) {
		m.setUsage(in, out)
	})
}

func consumeModelSSE(source io.Reader, delta func(string) error) error {
	return consumeModelSSEWithUsage(source, delta, nil)
}

func consumeModelSSEWithUsage(source io.Reader, delta func(string) error, onUsage func(int64, int64)) error {
	limit := &io.LimitedReader{R: source, N: (1 << 20) + 1}
	scan := bufio.NewScanner(limit)
	scan.Buffer(make([]byte, 4096), 64<<10)
	var event strings.Builder
	n := 0
	completed := false
	handle := func() (bool, error) {
		payload := strings.TrimSpace(event.String())
		event.Reset()
		if payload == "" {
			return false, nil
		}
		if payload == "[DONE]" {
			return true, nil
		}
		if !utf8.ValidString(payload) {
			return false, &modelStreamError{Code: "invalid_stream_event", Err: errors.New("invalid model event encoding")}
		}
		var update struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Index int `json:"index"`
				Delta struct {
					Content *string `json:"content"`
				} `json:"delta"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     *int64 `json:"prompt_tokens"`
				CompletionTokens *int64 `json:"completion_tokens"`
				InputTokens      *int64 `json:"input_tokens"`
				OutputTokens     *int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(payload), &update) != nil {
			return false, &modelStreamError{Code: "invalid_stream_event", Err: errors.New("invalid model event")}
		}
		if len(update.Error) > 0 && string(update.Error) != "null" {
			msg := strings.ToLower(string(update.Error))
			code := "upstream_stream_error"
			var inner struct {
				Message string `json:"message"`
				Code    any    `json:"code"`
				Type    string `json:"type"`
			}
			if json.Unmarshal(update.Error, &inner) == nil {
				msg = strings.ToLower(inner.Message + " " + inner.Type + " " + fmt.Sprint(inner.Code))
			}
			if strings.Contains(msg, "rate") || strings.Contains(msg, "429") || strings.Contains(msg, "限流") || strings.Contains(msg, "too many") {
				code = "rate_limited"
			}
			// 不把上游错误原文直接暴露给前端；detail 只在 Err 内部。
			return false, &modelStreamError{Code: code, Err: errors.New("model stream error event")}
		}
		// 只接受上游明确给出的 usage；缺失保持 unknown，不估算精确 token。
		if update.Usage != nil && onUsage != nil {
			var in, out *int64
			in, out = update.Usage.PromptTokens, update.Usage.CompletionTokens
			if in == nil {
				in = update.Usage.InputTokens
			}
			if out == nil {
				out = update.Usage.OutputTokens
			}
			if in != nil && out != nil && *in >= 0 && *out >= 0 {
				onUsage(*in, *out)
			}
		}
		for _, pick := range update.Choices {
			if pick.Index != 0 {
				continue
			}
			if pick.Delta.Content != nil && *pick.Delta.Content != "" {
				if completed {
					return false, &modelStreamError{Code: "invalid_stream_event", Err: errors.New("model sent text after completion")}
				}
				n += len(*pick.Delta.Content)
				if n > 16384 {
					return false, &modelStreamError{Code: "response_too_long", Err: errors.New("model reply too large")}
				}
				if e := delta(*pick.Delta.Content); e != nil {
					return false, e
				}
			}
			if pick.Finish != "" {
				completed = true
			}
		}
		return false, nil
	}
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			done, e := handle()
			if e != nil {
				return e
			}
			if done {
				return nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if event.Len()+len(line) > 128<<10 {
				return &modelStreamError{Code: "invalid_stream_event", Err: errors.New("model event too large")}
			}
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(line[5:], " "))
		}
	}
	if scan.Err() != nil || limit.N == 0 {
		return &modelStreamError{Code: "stream_read_failed", Err: errors.New("model stream reading failed")}
	}
	done, e := handle()
	if e != nil {
		return e
	}
	if done || completed {
		return nil
	}
	return &modelStreamError{Code: "stream_truncated", Err: errors.New("model stream ended before completion")}
}

// streamCP 是非 OpenAI 协议的流式主路径：cpChat 按协议真流式请求，
// text 增量逐片交给聊天流（与旧 OpenAI 流式一致，reasoning 增量不混入
// 正文；富调用 chatRich 的 publish 可拿到 reasoning）。用量由 chatRich
// 从归一 usage 落到模型上，聊天流照常读 usageDetailed。
func (m *compatibleModel) streamCP(ctx context.Context, messages []chatMessage, delta func(string) error) error {
	n := 0
	_, e := m.chatRich(ctx, chatMessagesToCPInput(messages), nil, true, func(d cpDelta) error {
		if d.Text == "" {
			return nil
		}
		n += len(d.Text)
		if n > 16384 {
			return &modelStreamError{Code: "response_too_long", Err: errors.New("model reply too large")}
		}
		return delta(d.Text)
	})
	if e == nil {
		return nil
	}
	var mse *modelStreamError
	if errors.As(e, &mse) {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if status := cpHTTPStatusFromError(e); status > 0 {
		return modelStreamHTTPError(status, "")
	}
	if strings.Contains(e.Error(), "连接超时") {
		return &modelStreamError{Code: "upstream_timeout", Err: errors.New("model stream connection failed")}
	}
	if strings.Contains(e.Error(), "在完成前结束") {
		return &modelStreamError{Code: "stream_truncated", Err: errors.New("model stream ended before completion")}
	}
	return &modelStreamError{Code: "upstream_error", Err: errors.New("model did not return a stream")}
}

// cpHTTPStatusFromError 从 cpChat 的人话错误（「模型调用 HTTP 429（…）」）
// 里取状态码，供流式错误分类保留限流/鉴权语义；取不到返回 0。
func cpHTTPStatusFromError(e error) int {
	text := e.Error()
	i := strings.Index(text, "HTTP ")
	if i < 0 {
		return 0
	}
	rest := text[i+len("HTTP "):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	status, err := strconv.Atoi(rest[:end])
	if err != nil || status < 100 || status > 599 {
		return 0
	}
	return status
}
