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
	"sync"
	"time"
)

type compatibleModel struct {
	endpoint, key, name string
	reasoningEffort     string
	// BATCH16: 思考等级厂商协议档位（custom/preset:<id>/magpie）与本次请求已映射字段（克隆实例私有）。
	effortProfile       string
	effortCaps          *effortProfile
	requestEffortFields map[string]any
	client              *http.Client
	usageMu             sync.Mutex
	lastInputTokens     int64
	lastOutputTokens    int64
	usageSource         string // provider | unknown
}

// cloneWithEffort 生成带本次思考参数映射字段的独立实例（不复制 sync.Mutex/usage 状态，避免 vet copylocks）。
func (m *compatibleModel) cloneWithEffort(fields map[string]any, applied string) *compatibleModel {
	if m == nil {
		return nil
	}
	cp := &compatibleModel{
		endpoint: m.endpoint, key: m.key, name: m.name, reasoningEffort: m.reasoningEffort,
		effortProfile: m.effortProfile, effortCaps: m.effortCaps,
		requestEffortFields: fields, client: m.client,
	}
	if strings.TrimSpace(applied) != "" {
		cp.reasoningEffort = applied
	}
	return cp
}

func (m *compatibleModel) resetUsage() {
	m.usageMu.Lock()
	m.lastInputTokens, m.lastOutputTokens = 0, 0
	m.usageSource = "unknown"
	m.usageMu.Unlock()
}

func (m *compatibleModel) setUsage(in, out int64) {
	m.usageMu.Lock()
	m.lastInputTokens, m.lastOutputTokens = in, out
	m.usageSource = "provider"
	m.usageMu.Unlock()
}

func (m *compatibleModel) usage() (int64, int64) {
	m.usageMu.Lock()
	defer m.usageMu.Unlock()
	return m.lastInputTokens, m.lastOutputTokens
}

func (m *compatibleModel) usageDetailed() (int64, int64, string) {
	m.usageMu.Lock()
	defer m.usageMu.Unlock()
	src := m.usageSource
	if src == "" {
		src = "unknown"
	}
	return m.lastInputTokens, m.lastOutputTokens, src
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
	return &compatibleModel{
		endpoint: u.String(),
		key:      key,
		name:     name,
		client: &http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}
func configuredModel() (*compatibleModel, error) {
	endpoint, key, name := os.Getenv("YANBAN_CHAT_ENDPOINT"), os.Getenv("YANBAN_CHAT_API_KEY"), os.Getenv("YANBAN_CHAT_MODEL")
	if endpoint == "" && key == "" && name == "" {
		return nil, nil
	}
	return newCompatibleModel(endpoint, key, name)
}

// effectiveEffortFields 返回本次请求应写入 JSON body 的厂商思考参数字段。
func (m *compatibleModel) effectiveEffortFields() map[string]any {
	if m == nil {
		return nil
	}
	if m.requestEffortFields != nil {
		return m.requestEffortFields
	}
	eff := strings.TrimSpace(m.reasoningEffort)
	if eff == "" || eff == "auto" {
		return nil
	}
	prof := effortProfileForCompatibleModel(m)
	fields, _, ignored, _, _, err := applyEffortProfile(prof, eff)
	if err != nil || ignored {
		return nil
	}
	return fields
}

func (m *compatibleModel) baseChatBody(messages []chatMessage) map[string]any {
	out := map[string]any{"model": m.name, "messages": messages}
	for k, v := range m.effectiveEffortFields() {
		out[k] = v
	}
	return out
}

func (m *compatibleModel) reply(ctx context.Context, msg []chatMessage) (string, error) {
	m.resetUsage()
	outgoing := m.baseChatBody(msg)
	body, e := json.Marshal(outgoing)
	if e != nil {
		return "", errors.New("cannot encode model request")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", m.endpoint, bytes.NewReader(body))
	if e != nil {
		return "", errors.New("cannot build model request")
	}
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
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
		Usage *struct {
			PromptTokens     *int64 `json:"prompt_tokens"`
			CompletionTokens *int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(b, &result) != nil || len(result.Choices) == 0 {
		return "", errors.New("missing model reply")
	}
	if result.Usage != nil && result.Usage.PromptTokens != nil && result.Usage.CompletionTokens != nil && *result.Usage.PromptTokens >= 0 && *result.Usage.CompletionTokens >= 0 {
		m.setUsage(*result.Usage.PromptTokens, *result.Usage.CompletionTokens)
	}
	first := result.Choices[0].Message
	if first.Role != "assistant" || strings.TrimSpace(first.Content) == "" || len(first.Content) > 16384 {
		return "", errors.New("invalid model reply")
	}
	return first.Content, nil
}
