package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type streamingChatModel interface {
	stream(context.Context, []chatMessage, func(string) error) error
}

func (m *compatibleModel) stream(ctx context.Context, messages []chatMessage, delta func(string) error) error {
	out := struct {
		Model    string        `json:"model"`
		Messages []chatMessage `json:"messages"`
		Stream   bool          `json:"stream"`
	}{m.name, messages, true}
	data, e := json.Marshal(out)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(data))
	if e != nil {
		return errors.New("cannot build model stream")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	client := *m.client
	client.Timeout = 2 * time.Minute
	resp, e := client.Do(req)
	if e != nil {
		return errors.New("model stream connection failed")
	}
	defer resp.Body.Close()
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || media != "text/event-stream" {
		return errors.New("model did not return a stream")
	}
	return consumeModelSSE(resp.Body, delta)
}
func consumeModelSSE(source io.Reader, delta func(string) error) error {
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
			return false, errors.New("invalid model event encoding")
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
		}
		if json.Unmarshal([]byte(payload), &update) != nil || (len(update.Error) > 0 && string(update.Error) != "null") {
			return false, errors.New("invalid model event")
		}
		for _, pick := range update.Choices {
			if pick.Index != 0 {
				continue
			}
			if pick.Delta.Content != nil && *pick.Delta.Content != "" {
				if completed {
					return false, errors.New("model sent text after completion")
				}
				n += len(*pick.Delta.Content)
				if n > 16384 {
					return false, errors.New("model reply too large")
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
				return errors.New("model event too large")
			}
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(line[5:], " "))
		}
	}
	if scan.Err() != nil || limit.N == 0 {
		return errors.New("model stream reading failed")
	}
	done, e := handle()
	if e != nil {
		return e
	}
	if done || completed {
		return nil
	}
	return errors.New("model stream ended before completion")
}
