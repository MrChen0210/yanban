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
	// protocol 是保存的自定义供应商/厂商预设所选五协议之一；空值 = 旧配置，
	// 按 OpenAI 兼容（openai_chat）走原有路径，不破坏旧落盘。
	// baseURL 是 cpChat 需要的 Base URL（非 OpenAI 协议时 endpoint 存的也是
	// Base URL；为空时由 endpoint 推导，兼容旧配置的 …/chat/completions）。
	protocol        cpProtocol
	baseURL         string
	reasoningEffort string
	// BATCH16: 思考等级厂商协议档位（custom/preset:<id>/magpie）与本次请求已映射字段（克隆实例私有）。
	effortProfile       string
	effortCaps          *effortProfile
	requestEffortFields map[string]any
	// Codex Fast：本次请求下发的 service_tier（如 priority）与模型元数据里的可用服务档位。
	serviceTier  string
	serviceTiers []serviceTierMeta
	client       *http.Client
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
		protocol: m.protocol, baseURL: m.baseURL,
		effortProfile: m.effortProfile, effortCaps: m.effortCaps,
		requestEffortFields: fields,
		serviceTier:         m.serviceTier, serviceTiers: m.serviceTiers,
		client: m.client,
	}
	if strings.TrimSpace(applied) != "" {
		cp.reasoningEffort = applied
	}
	return cp
}

// cloneWithServiceTier 生成带本次服务档位（service_tier）的独立实例（保留思考映射与元数据）。
func (m *compatibleModel) cloneWithServiceTier(tier string) *compatibleModel {
	if m == nil {
		return nil
	}
	return &compatibleModel{
		endpoint: m.endpoint, key: m.key, name: m.name, reasoningEffort: m.reasoningEffort,
		protocol: m.protocol, baseURL: m.baseURL,
		effortProfile: m.effortProfile, effortCaps: m.effortCaps,
		requestEffortFields: m.requestEffortFields,
		serviceTier:         tier, serviceTiers: m.serviceTiers,
		client: m.client,
	}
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

// withProtocol 把保存的协议与 Base URL 挂到模型实例上（providerSettings /
// presetStore 共用）；协议为空按旧配置默认 OpenAI 兼容。
func (m *compatibleModel) withProtocol(protocol, baseURL string) *compatibleModel {
	if m == nil {
		return nil
	}
	if p, e := cpParseProtocol(firstNonEmpty(protocol, cpOpenAIChat.key())); e == nil {
		m.protocol = p
	} else {
		m.protocol = cpProtocol(protocol) // 未知协议原样保留，分发时 fail-closed
	}
	if strings.TrimSpace(baseURL) != "" {
		m.baseURL = cpBaseURLFromEndpoint(baseURL)
	}
	return m
}

// cpProtocolOrDefault 解析模型所选协议：空值（旧配置无 protocol 字段）
// 默认 OpenAI 兼容；未知值 fail-closed 报错，绝不悄悄按 OpenAI 形状发。
func (m *compatibleModel) cpProtocolOrDefault() (cpProtocol, error) {
	if m == nil || strings.TrimSpace(string(m.protocol)) == "" {
		return cpOpenAIChat, nil
	}
	return cpParseProtocol(string(m.protocol))
}

// usesCPChat 报告聊天是否走五协议 cpChat 分发。OpenAI 兼容保留原有路径：
// 它本就是 OpenAI 形状，且原路径支持完整自定义聊天路径与厂商思考字段
// （thinking.type / enable_thinking 等），换 cpChat 反而会丢。
func (m *compatibleModel) usesCPChat() bool {
	p, e := m.cpProtocolOrDefault()
	return e != nil || (p != cpOpenAIChat)
}

// cpBaseURLFromEndpoint 由保存的 endpoint 推导 cpChat 的 Base URL：
// 剥掉已知协议后缀（旧桥保存时给所有协议都补了 /chat/completions，
// Anthropic/Gemini/Responses 的完整地址也认），其余路径原样保留。
func cpBaseURLFromEndpoint(endpoint string) string {
	base := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	for _, suffix := range []string{"/chat/completions", "/responses", "/messages", "/models"} {
		if strings.HasSuffix(base, suffix) {
			return strings.TrimRight(strings.TrimSuffix(base, suffix), "/")
		}
	}
	// Gemini 完整地址 …/models/<模型>:generateContent / :streamGenerateContent
	for _, action := range []string{":generateContent", ":streamGenerateContent"} {
		if strings.HasSuffix(base, action) {
			trimmed := strings.TrimSuffix(base, action)
			if i := strings.LastIndex(trimmed, "/models/"); i >= 0 {
				return trimmed[:i]
			}
			return trimmed
		}
	}
	return base
}

func (m *compatibleModel) cpBaseURL() string {
	if strings.TrimSpace(m.baseURL) != "" {
		return cpBaseURLFromEndpoint(m.baseURL)
	}
	return cpBaseURLFromEndpoint(m.endpoint)
}

// cpEffort 是本次请求传给 cpChat 的思考等级：优先本次请求已映射字段，
// 其次配置里保存的等级；再按协议清洗到该协议真能接受的取值
// （Gemini thinkingLevel 无 xhigh/max/none，Anthropic none=不启用 thinking，
// Responses 无 max），不把非法档位原样发给上游换 400。
func (m *compatibleModel) cpEffort(protocol cpProtocol) string {
	effort := ""
	if m.requestEffortFields != nil {
		if v, ok := m.requestEffortFields["reasoning_effort"].(string); ok {
			effort = v
		}
	}
	if effort == "" {
		effort = m.reasoningEffort
	}
	effort, ok := normalizeEffortRequest(effort)
	if !ok {
		return ""
	}
	switch protocol {
	case cpAnthropic:
		if effort == "none" {
			return ""
		}
	case cpGemini:
		switch effort {
		case "none":
			return ""
		case "xhigh", "max":
			return "high"
		}
	case cpOpenAIResponses:
		if effort == "max" {
			return "xhigh"
		}
	case cpOpenAIChat:
		if effort == "xhigh" || effort == "max" {
			// 厂商字段（requestEffortFields）若已映射会经 ExtraBody 覆盖；
			// 这里只清洗无映射时的配置原值，与 custom 档位口径一致。
			// System One 按其协议档位原样传（网关自报档位为准）。
			if m.requestEffortFields == nil {
				return "high"
			}
		}
	}
	return effort
}

// chatRich 是五协议富调用入口：input 为 Chat 消息数组（content 可为
// text/image_url part 数组，含 tool_calls/tool 消息），tools 为 Chat 工具
// 定义数组，publish 逐片收到 text/reasoning 增量，返回归一成 OpenAI Chat
// 形状的结果（choices[0].message 含 content/reasoning_content/tool_calls）。
// 工具与图片不经 chatMessage 的纯文本形状中转，不会被主聊天路径吞掉。
func (m *compatibleModel) chatRich(ctx context.Context, input, tools any, streaming bool, publish cpPublish) (map[string]any, error) {
	protocol, e := m.cpProtocolOrDefault()
	if e != nil {
		return nil, e
	}
	client := &cpClient{}
	if m.client != nil {
		clone := *m.client
		clone.Timeout = 0 // cpChat 自带 240s 上限，不被非流式 25s 截断流式
		client.http = &clone
	}
	options := cpChatOptions{Streaming: streaming}
	extra := map[string]any{}
	if protocol == cpOpenAIChat || protocol == cpSystemOne {
		// OpenAI 形状协议保留厂商思考字段（thinking.type 等）。
		for k, v := range m.effectiveEffortFields() {
			extra[k] = v
		}
	}
	// Fast 加速服务档位：OpenAI Chat / System One / Responses 都放请求体顶层 service_tier。
	if strings.TrimSpace(m.serviceTier) != "" && (protocol == cpOpenAIChat || protocol == cpSystemOne || protocol == cpOpenAIResponses) {
		extra["service_tier"] = m.serviceTier
	}
	if len(extra) > 0 {
		options.ExtraBody = extra
	}
	result, e := client.cpChat(ctx, m.cpBaseURL(), protocol, m.key, m.name,
		m.cpEffort(protocol), input, tools, options, publish)
	if e != nil {
		return nil, e
	}
	if in, out, ok := cpUsageTokens(result["usage"]); ok {
		m.setUsage(in, out)
	}
	return result, nil
}

// cpUsageTokens 从各协议归一后的 usage 里取输入/输出 token：
// OpenAI prompt/completion、Responses/Anthropic input/output、
// Gemini 已由 cpReadGeminiResponse 映射成 prompt/completion。
func cpUsageTokens(usage any) (int64, int64, bool) {
	root := cpObj(usage)
	if root == nil {
		return 0, 0, false
	}
	pick := func(keys ...string) (int64, bool) {
		for _, k := range keys {
			if f, ok := root[k].(float64); ok && f >= 0 {
				return int64(f), true
			}
		}
		return 0, false
	}
	in, inOK := pick("prompt_tokens", "input_tokens")
	out, outOK := pick("completion_tokens", "output_tokens")
	return in, out, inOK && outOK
}

func cpResultText(result map[string]any) string {
	choices, _ := result["choices"].([]any)
	if len(choices) == 0 {
		return ""
	}
	return cpStr(cpObj(cpObj(choices[0])["message"]), "content")
}

func chatMessagesToCPInput(msg []chatMessage) []any {
	input := make([]any, 0, len(msg))
	for _, item := range msg {
		input = append(input, map[string]any{"role": item.Role, "content": item.Content})
	}
	return input
}

func (m *compatibleModel) reply(ctx context.Context, msg []chatMessage) (string, error) {
	m.resetUsage()
	if m.usesCPChat() {
		result, e := m.chatRich(ctx, chatMessagesToCPInput(msg), nil, false, nil)
		if e != nil {
			return "", e
		}
		text := cpResultText(result)
		if strings.TrimSpace(text) == "" {
			return "", errors.New("missing model reply")
		}
		if len(text) > 16384 {
			return "", errors.New("invalid model reply")
		}
		return text, nil
	}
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
