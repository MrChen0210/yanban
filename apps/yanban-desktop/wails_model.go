package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type compatibleModel struct {
	endpoint, key, name string
	client              *http.Client
}

func newCompatibleModel(endpoint, key, name string) (*compatibleModel, error) {
	u, e := url.Parse(strings.TrimSpace(endpoint))
	key = strings.TrimSpace(key)
	name = strings.TrimSpace(name)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || key == "" || name == "" ||
		len(name) > 200 || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("invalid chat provider configuration")
	}
	return &compatibleModel{u.String(), key, name, &http.Client{
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func configuredModel() (*compatibleModel, error) {
	endpoint, key, name := os.Getenv("YANBAN_CHAT_ENDPOINT"), os.Getenv("YANBAN_CHAT_API_KEY"), os.Getenv("YANBAN_CHAT_MODEL")
	if endpoint == "" && key == "" && name == "" {
		return nil, nil
	}
	return newCompatibleModel(endpoint, key, name)
}
func (m *compatibleModel) reply(ctx context.Context, msg []chatMessage) (string, error) {
	outgoing := struct {
		Model    string        `json:"model"`
		Messages []chatMessage `json:"messages"`
	}{m.name, msg}
	body, e := json.Marshal(outgoing)
	if e != nil {
		return "", errors.New("cannot encode model request")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", m.endpoint, bytes.NewReader(body))
	if e != nil {
		return "", errors.New("cannot build model request")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, e := m.client.Do(req)
	if e != nil {
		return "", errors.New("model connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("model request rejected")
	}
	const limit = 1 << 20
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || len(b) > limit {
		return "", errors.New("invalid model response size")
	}
	var result struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &result) != nil || len(result.Choices) == 0 {
		return "", errors.New("missing model reply")
	}
	first := result.Choices[0].Message
	if first.Role != "assistant" || strings.TrimSpace(first.Content) == "" || len(first.Content) > 16384 {
		return "", errors.New("invalid model reply")
	}
	return first.Content, nil
}
