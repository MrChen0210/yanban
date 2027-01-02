package main

// 五协议适配（Rust crates/yanban-core/src/custom_protocol.rs 的 Go 重写）。
//
// 已有覆盖（不重复造）：wails_provider_fetch.go 的 fetchModelListDetailed
// 只做 OpenAI 兼容 GET /models 的 ID 列表 + 结构化错误，厂商预设拉目录继续
// 走它。本文件补缺口：协议解析/思考等级、Anthropic/Gemini/Responses/System
// One 目录形状、五协议 chat（流式+非流式、工具、图片 part）、逐模型探测、
// 协议检测、余额查询、费率倍率与上下文规格解析。
//
// 安全口径与现有 Go 一致且严于 Rust 原版：Base URL 仅 https（http 仅回环，
// 供本地网关/测试），不内联凭据/查询/片段；不跟随重定向（密钥不外泄到
// 跳转目标）；错误信息不回显响应正文、不包含密钥（Gemini 的 ?key= 只进
// 请求 URL，任何错误文本都不带 URL 原文）。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type cpProtocol string

const (
	cpOpenAIChat      cpProtocol = "openai_chat"
	cpOpenAIResponses cpProtocol = "openai_responses"
	cpAnthropic       cpProtocol = "anthropic"
	cpGemini          cpProtocol = "gemini"
	cpSystemOne       cpProtocol = "system_one"
)

func cpParseProtocol(value string) (cpProtocol, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "openai_chat", "openai", "chat":
		return cpOpenAIChat, nil
	case "openai_responses", "responses":
		return cpOpenAIResponses, nil
	case "anthropic", "anthropic_compatible":
		return cpAnthropic, nil
	case "gemini", "gemini_compatible":
		return cpGemini, nil
	case "system_one", "systemone", "system-one":
		return cpSystemOne, nil
	}
	return "", errors.New("未知协议：请选择 OpenAI 兼容 / OpenAI Responses / Anthropic 兼容 / Gemini 兼容 / System One")
}

func (p cpProtocol) key() string { return string(p) }

func (p cpProtocol) label() string {
	switch p {
	case cpOpenAIChat:
		return "OpenAI 兼容"
	case cpOpenAIResponses:
		return "OpenAI Responses"
	case cpAnthropic:
		return "Anthropic 兼容"
	case cpGemini:
		return "Gemini 兼容"
	case cpSystemOne:
		return "System One"
	}
	return string(p)
}

func cpAllProtocols() []cpProtocol {
	return []cpProtocol{cpOpenAIChat, cpOpenAIResponses, cpAnthropic, cpGemini, cpSystemOne}
}

// cpModel 字段名与前端表单约定一致，前端直接读。
type cpModel struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	ContextWindow        *uint64  `json:"context_window,omitempty"`
	MaxOutput            *uint64  `json:"max_output,omitempty"`
	BrandIcon            string   `json:"brand_icon"`
	ThinkingLevels       []string `json:"thinking_levels"`
	DefaultThinkingLevel string   `json:"default_thinking_level,omitempty"`
}

type cpAttempt struct {
	Protocol  string `json:"protocol"`
	Label     string `json:"label"`
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
}

type cpDetectReport struct {
	Detected      *string     `json:"detected"`
	DetectedLabel string      `json:"detected_label"`
	Attempts      []cpAttempt `json:"attempts"`
	Models        []cpModel   `json:"models"`
}

type cpProbe struct {
	Model     string `json:"model"`
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
}

type cpBalance struct {
	OK       bool     `json:"ok"`
	Status   int      `json:"status"`
	Message  string   `json:"message"`
	Balance  *float64 `json:"balance,omitempty"`
	Currency string   `json:"currency,omitempty"`
}

type cpChatOptions struct {
	Streaming       bool
	MaxOutputTokens uint64
	ContextWindow   uint64
	RouteErrors     string
	// ExtraBody 是 OpenAI 形状协议（openai_chat/system_one）额外合并的
	// 厂商字段（如 DeepSeek thinking.type、百炼 enable_thinking），
	// 由聊天主路径的思考等级映射生成；其余协议忽略。
	ExtraBody map[string]any
}

// cpDelta 对应 Rust generation::Delta。
type cpDelta struct {
	Text      string
	Reasoning string
}

// cpThinkingLevelsFor：目录报告优先；未报告时按模型家族实际能力给档位，
// 未知家族不硬编（与 Rust thinking_levels_for 逐项一致）。
func cpThinkingLevelsFor(modelID string, row map[string]any) ([]string, string) {
	if row != nil {
		var levels []string
		push := func(v string) {
			v = strings.TrimSpace(v)
			if v == "" || len(v) > 64 {
				return
			}
			for _, x := range levels {
				if x == v {
					return
				}
			}
			levels = append(levels, v)
		}
		for _, key := range []string{"reasoning_levels", "supported_reasoning_levels", "supportedReasoningEfforts", "reasoning_efforts", "thinking_levels"} {
			items, _ := row[key].([]any)
			for i, item := range items {
				if i >= 32 {
					break
				}
				switch v := item.(type) {
				case string:
					push(v)
				case map[string]any:
					for _, k := range []string{"effort", "reasoningEffort", "value"} {
						if s, ok := v[k].(string); ok {
							push(s)
							break
						}
					}
				}
			}
		}
		if len(levels) > 0 {
			def := ""
			for _, k := range []string{"defaultReasoningEffort", "default_effort", "default_thinking_level"} {
				if s, ok := row[k].(string); ok {
					for _, l := range levels {
						if l == s {
							def = s
						}
					}
				}
				if def != "" {
					break
				}
			}
			if def == "" {
				for _, l := range levels {
					if l == "high" {
						def = "high"
					}
				}
			}
			if def == "" {
				def = levels[len(levels)/2]
			}
			return levels, def
		}
	}
	id := strings.ToLower(modelID)
	var family []string
	var def string
	switch {
	case strings.Contains(id, "deepseek"):
		family, def = []string{"none", "low", "high", "max"}, "high"
	case strings.Contains(id, "claude") || strings.Contains(id, "opus") || strings.Contains(id, "sonnet") || strings.Contains(id, "haiku"):
		family, def = []string{"low", "medium", "high", "xhigh", "max"}, "high"
	case strings.Contains(id, "gemini"):
		family, def = []string{"minimal", "low", "medium", "high"}, "medium"
	case strings.Contains(id, "gpt-5") || strings.Contains(id, "gpt5") || strings.Contains(id, "codex") ||
		strings.HasPrefix(id, "o1") || strings.HasPrefix(id, "o3") || strings.HasPrefix(id, "o4") ||
		strings.Contains(id, "/o3") || strings.Contains(id, "/o4"):
		family, def = []string{"minimal", "low", "medium", "high", "xhigh"}, "medium"
	case strings.Contains(id, "grok"):
		family, def = []string{"low", "high"}, "high"
	default:
		for _, needle := range []string{"qwen", "kimi", "moonshot", "glm", "minimax", "doubao", "hunyuan", "ernie", "seed-"} {
			if strings.Contains(id, needle) {
				family, def = []string{"low", "medium", "high"}, "medium"
				break
			}
		}
	}
	if family == nil {
		return []string{}, ""
	}
	return family, def
}

// cpLooksLikeHunyuanModel 判断模型是否腾讯混元：hunyuan / 混元 / tencent，或 HY 前缀的
// 混元模型名（Hy4、hy4std、hy-* 等）。按非字母数字分词后判断 HY 前缀，避免把
// hydrogen、hyper 这类普通单词误判成混元。
func cpLooksLikeHunyuanModel(text string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "hunyuan") || strings.Contains(lower, "混元") || strings.Contains(lower, "tencent") {
		return true
	}
	for _, tok := range strings.FieldsFunc(lower, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if len(tok) >= 2 && strings.HasPrefix(tok, "hy") {
			if len(tok) == 2 || tok[2] < 'a' || tok[2] > 'z' {
				return true
			}
		}
	}
	return false
}

// cpBrandIconFor 是 Rust model_registry::brand_icon_for 的最小等价：
// 目录自带图标优先，否则按 provider/id/name 关键词认品牌，未知返回空
// （前端用首字母字砖兜底，不编造）。
func cpBrandIconFor(provider, id, name string, reported *string) string {
	if reported != nil {
		if v := strings.TrimSpace(*reported); v != "" && len(v) <= 64 &&
			strings.IndexFunc(v, unicode.IsControl) < 0 {
			return v
		}
	}
	text := strings.ToLower(provider + " " + id + " " + name)
	if cpLooksLikeHunyuanModel(text) {
		return "hunyuan"
	}
	for _, rule := range []struct {
		icon    string
		needles []string
	}{
		{"claude", []string{"claude", "anthropic", "opus", "sonnet", "haiku"}},
		{"gemini", []string{"gemini", "google"}},
		{"deepseek", []string{"deepseek"}},
		{"kimi", []string{"kimi", "moonshot"}},
		{"qwen", []string{"qwen", "dashscope", "alibaba"}},
		{"grok", []string{"grok", "xai"}},
		{"doubao", []string{"doubao", "volcengine", "bytedance"}},
		{"minimax", []string{"minimax"}},
		{"zhipu", []string{"zhipu", "glm", "bigmodel"}},
		{"hunyuan", []string{"hunyuan", "tencent"}},
		{"openai", []string{"openai", "gpt", "codex", "chatgpt"}},
	} {
		for _, n := range rule.needles {
			if strings.Contains(text, n) {
				return rule.icon
			}
		}
	}
	return ""
}

func cpTrimBase(base string) (string, error) {
	value := strings.TrimRight(strings.TrimSpace(base), "/")
	if len(value) < 8 || len(value) > 512 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", errors.New("Base URL 长度无效")
	}
	u, e := url.Parse(value)
	if e != nil || u.Hostname() == "" {
		return "", errors.New("Base URL 无效")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("Base URL 不能内联凭据、查询参数或片段")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return "", errors.New("Base URL 必须以 https:// 开头（仅本地回环地址允许 http）")
	}
	return value, nil
}

func cpJoin(base, path string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

func cpGeminiBase(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.Contains(base, "/v1beta") || strings.Contains(base, "/v1") {
		return base
	}
	return base + "/v1beta"
}

func cpAnthropicBase(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.Contains(base, "/v1") || strings.HasSuffix(base, "/messages") {
		return base
	}
	return base + "/v1"
}

func cpAuthHeaders(req *http.Request, protocol cpProtocol, key string) {
	key = normalizeAPIKeyInput(key)
	if key == "" {
		return
	}
	switch protocol {
	case cpAnthropic:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case cpGemini:
		// Gemini 走 ?key= 查询参数（见 cpGeminiKey），不在头里重复。
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

func cpGeminiKey(key string) string {
	key = normalizeAPIKeyInput(key)
	if key == "" {
		return ""
	}
	return "?key=" + url.QueryEscape(key)
}

type cpClient struct {
	http *http.Client // 测试可注入（本地 mock 上游）
}

func (c *cpClient) client(timeout time.Duration) *http.Client {
	if c != nil && c.http != nil {
		clone := *c.http
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if clone.Timeout == 0 {
			clone.Timeout = timeout
		}
		return &clone
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               platformProxyFunc, // 设置·网络代理真生效
			DialContext:         (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
			TLSHandshakeTimeout: 8 * time.Second,
			ForceAttemptHTTP2:   false, // 对应 Rust http1_only
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func cpNetworkError(ctx context.Context, err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout()):
		return errors.New("连接超时")
	case errors.Is(ctx.Err(), context.Canceled):
		return errors.New("请求已取消")
	default:
		// 不带 err 原文：url.Error 会带完整 URL（Gemini 含 ?key=）。
		return errors.New("无法建立连接（网络或 TLS 验证失败）")
	}
}

const cpResponseLimit = 4 << 20

func cpReadJSON(resp *http.Response) (any, error) {
	body, e := io.ReadAll(io.LimitReader(resp.Body, cpResponseLimit+1))
	if e != nil {
		return nil, errors.New("读取响应失败")
	}
	if len(body) > cpResponseLimit {
		return nil, errors.New("响应超过 4MiB 上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d（响应正文不回显）", resp.StatusCode)
	}
	var v any
	if json.Unmarshal(body, &v) != nil {
		return nil, errors.New("返回内容不是有效 JSON")
	}
	return v, nil
}

func cpObj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func cpStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func cpUint(m map[string]any, keys ...string) *uint64 {
	for _, k := range keys {
		if f, ok := m[k].(float64); ok && f >= 0 && f == math.Trunc(f) && f <= float64(math.MaxUint64) {
			v := uint64(f)
			return &v
		}
	}
	return nil
}

func cpValidModelID(id string) bool {
	return id != "" && len(id) <= 256 && utf8.ValidString(id) &&
		strings.IndexFunc(id, unicode.IsControl) < 0
}

func cpParseOpenAIModels(value any) []cpModel {
	root := cpObj(value)
	var rows []any
	for _, k := range []string{"data", "models"} {
		if arr, ok := root[k].([]any); ok {
			rows = arr
			break
		}
	}
	if rows == nil {
		rows, _ = value.([]any)
	}
	out := []cpModel{}
	seen := map[string]bool{}
	for i, raw := range rows {
		if i >= 256 || len(out) >= 256 {
			break
		}
		row := cpObj(raw)
		id := cpStr(row, "id")
		if id == "" {
			id, _ = raw.(string)
		}
		if !cpValidModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		name := firstNonEmpty(cpStr(row, "display_name", "displayName", "name"), id)
		provider := cpStr(row, "owned_by", "provider")
		var reported *string
		if s := cpStr(row, "brand_icon", "icon"); s != "" {
			reported = &s
		}
		levels, def := cpThinkingLevelsFor(id, row)
		out = append(out, cpModel{
			ID: id, Name: name,
			ContextWindow:        cpUint(row, "context_window", "context_length", "max_input_tokens", "inputTokenLimit"),
			MaxOutput:            cpUint(row, "max_output_tokens", "max_output", "outputTokenLimit"),
			BrandIcon:            cpBrandIconFor(provider, id, name, reported),
			ThinkingLevels:       levels,
			DefaultThinkingLevel: def,
		})
	}
	return out
}

func cpParseAnthropicModels(value any) []cpModel {
	rows, _ := cpObj(value)["data"].([]any)
	out := []cpModel{}
	for i, raw := range rows {
		if i >= 256 {
			break
		}
		row := cpObj(raw)
		id := cpStr(row, "id")
		if !cpValidModelID(id) {
			continue
		}
		name := firstNonEmpty(cpStr(row, "display_name", "displayName"), id)
		levels, def := cpThinkingLevelsFor(id, row)
		out = append(out, cpModel{
			ID: id, Name: name,
			ContextWindow:        cpUint(row, "context_window", "max_input_tokens", "inputTokenLimit"),
			MaxOutput:            cpUint(row, "max_output_tokens"),
			BrandIcon:            cpBrandIconFor("anthropic", id, name, nil),
			ThinkingLevels:       levels,
			DefaultThinkingLevel: def,
		})
	}
	return out
}

func cpParseGeminiModels(value any) []cpModel {
	rows, _ := cpObj(value)["models"].([]any)
	out := []cpModel{}
	for i, raw := range rows {
		if i >= 256 || len(out) >= 256 {
			break
		}
		row := cpObj(raw)
		id := strings.TrimPrefix(cpStr(row, "name"), "models/")
		if !cpValidModelID(id) {
			continue
		}
		display := firstNonEmpty(cpStr(row, "displayName", "display_name"), id)
		levels, def := cpThinkingLevelsFor(id, row)
		out = append(out, cpModel{
			ID: id, Name: display,
			ContextWindow:        cpUint(row, "inputTokenLimit", "context_window"),
			MaxOutput:            cpUint(row, "outputTokenLimit"),
			BrandIcon:            cpBrandIconFor("gemini", id, display, nil),
			ThinkingLevels:       levels,
			DefaultThinkingLevel: def,
		})
	}
	return out
}

// cpFetchModels 真实 GET /models（或协议等价目录接口）。
func (c *cpClient) cpFetchModels(ctx context.Context, baseURL string, protocol cpProtocol, key string) ([]cpModel, error) {
	base, e := cpTrimBase(baseURL)
	if e != nil {
		return nil, e
	}
	var target string
	switch protocol {
	case cpAnthropic:
		target = cpJoin(cpAnthropicBase(base), "models")
	case cpGemini:
		target = cpJoin(cpGeminiBase(base), "models") + cpGeminiKey(key)
	default:
		target = cpJoin(base, "models")
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if e != nil {
		return nil, errors.New("Base URL 无效")
	}
	req.Header.Set("Accept", "application/json")
	cpAuthHeaders(req, protocol, key)
	if protocol == cpAnthropic && normalizeAPIKeyInput(key) == "" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	resp, e := c.client(10 * time.Second).Do(req)
	if e != nil {
		return nil, cpNetworkError(ctx, e)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, errors.New("API Key 无效或未授权（HTTP 401/403）")
	}
	value, e := cpReadJSON(resp)
	if e != nil {
		return nil, e
	}
	var models []cpModel
	switch protocol {
	case cpAnthropic:
		models = cpParseAnthropicModels(value)
	case cpGemini:
		models = cpParseGeminiModels(value)
	default:
		models = cpParseOpenAIModels(value)
	}
	if len(models) == 0 {
		return nil, errors.New("服务未返回模型目录")
	}
	return models, nil
}

// ---- 消息形状转换（内部统一 OpenAI Chat 形状，与 Rust tool_loop 对应） ----

// cpChatInput 把 Responses 形状输入（function_call/function_call_output/
// message）或 Chat 消息数组统一成 Chat 消息数组。
func cpChatInput(input any) ([]any, error) {
	items, ok := input.([]any)
	if !ok {
		return nil, errors.New("消息格式错误")
	}
	messages := []any{}
	for _, raw := range items {
		v := cpObj(raw)
		switch cpStr(v, "type") {
		case "function_call_output":
			messages = append(messages, map[string]any{
				"role": "tool", "tool_call_id": v["call_id"], "content": v["output"],
			})
		case "function_call":
			call := map[string]any{"id": v["call_id"], "type": "function",
				"function": map[string]any{"name": v["name"], "arguments": v["arguments"]}}
			if n := len(messages); n > 0 {
				if last := cpObj(messages[n-1]); cpStr(last, "role") == "assistant" {
					if calls, ok := last["tool_calls"].([]any); ok {
						last["tool_calls"] = append(calls, call)
						continue
					}
				}
			}
			messages = append(messages, map[string]any{
				"role": "assistant", "content": nil, "tool_calls": []any{call},
			})
		case "message":
			text, _ := cpResponsesText(map[string]any{"output": []any{v}})
			messages = append(messages, map[string]any{"role": "assistant", "content": text})
		default:
			if _, ok := v["role"].(string); ok {
				messages = append(messages, v)
			}
		}
	}
	return messages, nil
}

func cpResponsesText(body map[string]any) (string, bool) {
	if s, ok := body["output_text"].(string); ok && s != "" {
		return s, true
	}
	var out strings.Builder
	items, _ := body["output"].([]any)
	for _, raw := range items {
		item := cpObj(raw)
		parts, _ := item["content"].([]any)
		for _, praw := range parts {
			part := cpObj(praw)
			if cpStr(part, "type") == "output_text" {
				out.WriteString(cpStr(part, "text"))
			}
		}
	}
	return out.String(), out.Len() > 0
}

// cpResponsesInput 把 Chat 消息数组转成 Responses input。
func cpResponsesInput(messages []any) ([]any, error) {
	out := []any{}
	for _, raw := range messages {
		v := cpObj(raw)
		role := cpStr(v, "role")
		if role == "tool" {
			out = append(out, map[string]any{
				"type": "function_call_output", "call_id": v["tool_call_id"], "output": v["content"],
			})
			continue
		}
		if role == "assistant" {
			if calls, ok := v["tool_calls"].([]any); ok {
				if text := cpStr(v, "content"); text != "" {
					out = append(out, map[string]any{"role": "assistant", "content": text})
				}
				for _, craw := range calls {
					call := cpObj(craw)
					fn := cpObj(call["function"])
					out = append(out, map[string]any{
						"type": "function_call", "call_id": call["id"],
						"name": fn["name"], "arguments": fn["arguments"],
					})
				}
				continue
			}
		}
		m := map[string]any{}
		for k, val := range v {
			m[k] = val
		}
		if parts, ok := v["content"].([]any); ok {
			converted := make([]any, 0, len(parts))
			for _, praw := range parts {
				part := cpObj(praw)
				if cpStr(part, "type") == "image_url" {
					converted = append(converted, map[string]any{
						"type": "input_image", "image_url": cpObj(part["image_url"])["url"],
					})
				} else {
					kind := "input_text"
					if role == "assistant" {
						kind = "output_text"
					}
					converted = append(converted, map[string]any{"type": kind, "text": part["text"]})
				}
			}
			m["content"] = converted
		}
		out = append(out, m)
	}
	return out, nil
}

// cpConvertResponsesBody 把 Responses 响应归一成 Chat 形状供共享工具循环消费。
func cpConvertResponsesBody(body map[string]any) map[string]any {
	text, _ := cpResponsesText(body)
	toolCalls := []any{}
	finish := "stop"
	items, _ := body["output"].([]any)
	for _, raw := range items {
		item := cpObj(raw)
		if cpStr(item, "type") == "function_call" {
			finish = "tool_calls"
			toolCalls = append(toolCalls, map[string]any{
				"id": item["call_id"], "type": "function",
				"function": map[string]any{"name": item["name"], "arguments": item["arguments"]},
			})
		}
	}
	reasoning := cpStr(cpObj(body["reasoning"]), "summary")
	return map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role": "assistant", "content": text,
				"reasoning_content": reasoning, "tool_calls": toolCalls,
			},
			"finish_reason": finish,
		}},
		"usage": body["usage"],
	}
}

func cpDataURLParts(rawURL string) (mimeType, data string, ok bool) {
	rest, found := strings.CutPrefix(rawURL, "data:")
	if !found {
		return "", "", false
	}
	mimeType, data, found = strings.Cut(rest, ";base64,")
	if !found || !strings.HasPrefix(mimeType, "image/") || data == "" {
		return "", "", false
	}
	return mimeType, data, true
}

func cpOpenAIChatBody(model string, messages []any, effort string, tools any, streaming bool, maxOutput uint64) map[string]any {
	body := map[string]any{"model": model, "messages": messages, "stream": streaming}
	if streaming {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	if arr, ok := tools.([]any); ok && len(arr) > 0 {
		body["tools"] = tools
	}
	if effort != "" {
		body["reasoning_effort"] = effort
	}
	if maxOutput > 0 {
		body["max_tokens"] = maxOutput
	}
	return body
}

func cpAnthropicMessageParts(messages []any) (string, []any) {
	var system []string
	output := []any{}
	for _, raw := range messages {
		message := cpObj(raw)
		switch cpStr(message, "role") {
		case "system":
			if text := cpStr(message, "content"); text != "" {
				system = append(system, text)
			}
		case "tool":
			output = append(output, map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": message["tool_call_id"],
					"content": cpStr(message, "content")},
			}})
		case "assistant":
			parts := []any{}
			if text := cpStr(message, "content"); text != "" {
				parts = append(parts, map[string]any{"type": "text", "text": text})
			}
			if calls, ok := message["tool_calls"].([]any); ok {
				for _, craw := range calls {
					call := cpObj(craw)
					fn := cpObj(call["function"])
					args := cpStr(fn, "arguments")
					if args == "" {
						args = "{}"
					}
					var input any
					if json.Unmarshal([]byte(args), &input) != nil {
						input = map[string]any{}
					}
					parts = append(parts, map[string]any{
						"type": "tool_use", "id": call["id"], "name": fn["name"], "input": input,
					})
				}
			}
			output = append(output, map[string]any{"role": "assistant", "content": parts})
		default:
			var content any
			switch c := message["content"].(type) {
			case string:
				content = c
			case []any:
				parts := []any{}
				for _, praw := range c {
					part := cpObj(praw)
					switch cpStr(part, "type") {
					case "text":
						parts = append(parts, map[string]any{"type": "text", "text": part["text"]})
					case "image_url":
						// Anthropic 视觉格式：base64 source，不能把图片 part 静默丢掉
						if mimeType, data, ok := cpDataURLParts(cpStr(cpObj(part["image_url"]), "url")); ok {
							parts = append(parts, map[string]any{"type": "image",
								"source": map[string]any{"type": "base64", "media_type": mimeType, "data": data}})
						}
					}
				}
				content = parts
			default:
				content = cpStr(message, "content")
			}
			output = append(output, map[string]any{"role": "user", "content": content})
		}
	}
	return strings.Join(system, "\n\n"), output
}

func cpToolFunction(tool any) map[string]any {
	t := cpObj(tool)
	if fn := cpObj(t["function"]); fn != nil {
		return fn
	}
	return t
}

func cpAnthropicTools(tools any) []any {
	arr, _ := tools.([]any)
	out := []any{}
	for _, raw := range arr {
		fn := cpToolFunction(raw)
		out = append(out, map[string]any{
			"name":         fn["name"],
			"description":  cpStr(fn, "description"),
			"input_schema": fn["parameters"],
		})
	}
	return out
}

func cpAnthropicBody(model string, messages []any, effort string, tools any, streaming bool, maxOutput uint64) map[string]any {
	system, converted := cpAnthropicMessageParts(messages)
	maxTokens := maxOutput
	if maxTokens == 0 {
		maxTokens = 4096
	}
	body := map[string]any{"model": model, "max_tokens": maxTokens, "messages": converted, "stream": streaming}
	if system != "" {
		body["system"] = system
	}
	if arr, ok := tools.([]any); ok && len(arr) > 0 {
		body["tools"] = cpAnthropicTools(tools)
	}
	if effort != "" && effort != "none" {
		var budget uint64
		switch effort {
		case "minimal":
			budget = 1024
		case "low":
			budget = 2048
		case "medium":
			budget = 8192
		case "high":
			budget = 16384
		case "xhigh":
			budget = 32768
		case "max":
			budget = 65536
		default:
			budget = maxOutput / 2
			if budget < 1024 {
				budget = 1024
			}
		}
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		if maxTokens <= budget {
			body["max_tokens"] = budget + 4096
		}
	}
	return body
}

func cpGeminiContents(messages []any) (any, []any) {
	var system []string
	contents := []any{}
	toolNames := map[string]string{}
	for _, raw := range messages {
		message := cpObj(raw)
		switch cpStr(message, "role") {
		case "system":
			if text := cpStr(message, "content"); text != "" {
				system = append(system, text)
			}
		case "tool":
			name := toolNames[cpStr(message, "tool_call_id")]
			if name == "" {
				name = "tool"
			}
			text := cpStr(message, "content")
			var parsed any
			if json.Unmarshal([]byte(text), &parsed) != nil {
				parsed = map[string]any{"content": text}
			}
			contents = append(contents, map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": name, "response": parsed}},
			}})
		case "assistant":
			parts := []any{}
			if text := cpStr(message, "content"); text != "" {
				parts = append(parts, map[string]any{"text": text})
			}
			if calls, ok := message["tool_calls"].([]any); ok {
				for _, craw := range calls {
					call := cpObj(craw)
					fn := cpObj(call["function"])
					name := cpStr(fn, "name")
					if name == "" {
						name = "tool"
					}
					if id := cpStr(call, "id"); id != "" {
						toolNames[id] = name
					}
					args := cpStr(fn, "arguments")
					if args == "" {
						args = "{}"
					}
					var parsed any
					if json.Unmarshal([]byte(args), &parsed) != nil {
						parsed = map[string]any{}
					}
					parts = append(parts, map[string]any{
						"functionCall": map[string]any{"name": name, "args": parsed},
					})
				}
			}
			contents = append(contents, map[string]any{"role": "model", "parts": parts})
		default:
			parts := []any{}
			if arr, ok := message["content"].([]any); ok {
				for _, praw := range arr {
					part := cpObj(praw)
					switch cpStr(part, "type") {
					case "text":
						parts = append(parts, map[string]any{"text": part["text"]})
					case "image_url":
						// Gemini 视觉格式：inlineData，逐 part 转换不丢图片
						if mimeType, data, ok := cpDataURLParts(cpStr(cpObj(part["image_url"]), "url")); ok {
							parts = append(parts, map[string]any{"inlineData": map[string]any{
								"mimeType": mimeType, "data": data,
							}})
						}
					}
				}
			} else {
				parts = append(parts, map[string]any{"text": cpStr(message, "content")})
			}
			contents = append(contents, map[string]any{"role": "user", "parts": parts})
		}
	}
	if len(system) == 0 {
		return nil, contents
	}
	return map[string]any{"parts": []any{map[string]any{"text": strings.Join(system, "\n\n")}}}, contents
}

func cpGeminiBody(messages []any, effort string, tools any, maxOutput uint64) map[string]any {
	system, contents := cpGeminiContents(messages)
	body := map[string]any{"contents": contents}
	if system != nil {
		body["systemInstruction"] = system
	}
	if arr, ok := tools.([]any); ok && len(arr) > 0 {
		decls := []any{}
		for _, raw := range arr {
			fn := cpToolFunction(raw)
			decls = append(decls, map[string]any{
				"name": fn["name"], "description": cpStr(fn, "description"), "parameters": fn["parameters"],
			})
		}
		body["tools"] = []any{map[string]any{"functionDeclarations": decls}}
	}
	config := map[string]any{}
	if maxOutput > 0 {
		config["maxOutputTokens"] = maxOutput
	}
	if effort != "" {
		config["thinkingLevel"] = effort
	}
	if len(config) > 0 {
		body["generationConfig"] = config
	}
	return body
}

// ---- 响应读取（流式 SSE + 非流式 JSON，统一归一成 Chat 形状） ----

type cpPublish func(cpDelta) error

func cpPublishDelta(publish cpPublish, text, reasoning string) error {
	if publish == nil || (text == "" && reasoning == "") {
		return nil
	}
	return publish(cpDelta{Text: text, Reasoning: reasoning})
}

func cpIsSSE(resp *http.Response) bool {
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return media == "text/event-stream"
}

// cpScanSSE 逐事件回调 data 载荷；总字节上限 4MiB（与 Rust 一致）。
func cpScanSSE(body io.Reader, handle func(data string) error) error {
	scan := bufio.NewScanner(io.LimitReader(body, cpResponseLimit+1))
	scan.Buffer(make([]byte, 4096), 256<<10)
	var event strings.Builder
	total := 0
	flush := func() error {
		data := strings.TrimSpace(event.String())
		event.Reset()
		if data == "" || data == "[DONE]" {
			return nil
		}
		return handle(data)
	}
	for scan.Scan() {
		line := scan.Text()
		total += len(line) + 1
		if total > cpResponseLimit {
			return errors.New("模型响应超过 4MiB 上限")
		}
		if line == "" {
			if e := flush(); e != nil {
				return e
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(line[5:], " "))
		}
	}
	if e := scan.Err(); e != nil {
		return errors.New("读取响应流失败")
	}
	return flush()
}

func cpChatResult(text, reasoning string, toolCalls []any, usage any) map[string]any {
	finish := "stop"
	if len(toolCalls) > 0 {
		finish = "tool_calls"
	}
	if toolCalls == nil {
		toolCalls = []any{}
	}
	return map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role": "assistant", "content": text,
				"reasoning_content": reasoning, "tool_calls": toolCalls,
			},
			"finish_reason": finish,
		}},
		"usage": usage,
	}
}

// cpReadChatResponse 读 OpenAI Chat / System One 响应（Rust generation::read_response 的 Chat 分支）。
func cpReadChatResponse(resp *http.Response, publish cpPublish) (map[string]any, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("模型调用 HTTP %d（响应正文不回显）", resp.StatusCode)
	}
	if !cpIsSSE(resp) {
		value, e := cpReadJSON(resp)
		if e != nil {
			return nil, e
		}
		body := cpObj(value)
		choices, _ := body["choices"].([]any)
		var message map[string]any
		if len(choices) > 0 {
			message = cpObj(cpObj(choices[0])["message"])
		}
		text := cpStr(message, "content")
		reasoning := firstNonEmpty(cpStr(message, "reasoning_content"), cpStr(message, "reasoning"))
		if e := cpPublishDelta(publish, text, reasoning); e != nil {
			return nil, e
		}
		return body, nil
	}
	var text, reasoning strings.Builder
	calls := map[int]map[string]any{}
	var usage any
	terminal := false
	e := cpScanSSE(resp.Body, func(data string) error {
		var v map[string]any
		if json.Unmarshal([]byte(data), &v) != nil {
			return errors.New("模型流 JSON 无效")
		}
		if rawErr, ok := v["error"]; ok && rawErr != nil {
			return errors.New("模型响应失败（诊断不回显）")
		}
		if u := v["usage"]; u != nil {
			usage = u
		}
		choices, _ := v["choices"].([]any)
		if len(choices) == 0 {
			return nil
		}
		choice := cpObj(choices[0])
		delta := cpObj(choice["delta"])
		if s := cpStr(delta, "content"); s != "" {
			text.WriteString(s)
			if e := cpPublishDelta(publish, s, ""); e != nil {
				return e
			}
		}
		if s := firstNonEmpty(cpStr(delta, "reasoning_content"), cpStr(delta, "reasoning")); s != "" {
			reasoning.WriteString(s)
			if e := cpPublishDelta(publish, "", s); e != nil {
				return e
			}
		}
		if arr, ok := delta["tool_calls"].([]any); ok {
			for _, raw := range arr {
				call := cpObj(raw)
				index := 0
				if f, ok := call["index"].(float64); ok {
					index = int(f)
				}
				if index < 0 || index >= 16 {
					return errors.New("单轮工具调用超过 16 个")
				}
				item := calls[index]
				if item == nil {
					item = map[string]any{"id": "", "type": "function",
						"function": map[string]any{"name": "", "arguments": ""}}
					calls[index] = item
				}
				item["id"] = cpStr(item, "id") + cpStr(call, "id")
				fn := cpObj(item["function"])
				src := cpObj(call["function"])
				fn["name"] = cpStr(fn, "name") + cpStr(src, "name")
				fn["arguments"] = cpStr(fn, "arguments") + cpStr(src, "arguments")
			}
		}
		if reason := cpStr(choice, "finish_reason"); reason != "" {
			if reason != "stop" && reason != "tool_calls" {
				return errors.New("模型响应未完成")
			}
			terminal = true
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if !terminal {
		return nil, errors.New("模型响应流在完成前结束，请重试")
	}
	indexes := make([]int, 0, len(calls))
	for i := range calls {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	toolCalls := []any{}
	for _, i := range indexes {
		toolCalls = append(toolCalls, calls[i])
	}
	return cpChatResult(text.String(), reasoning.String(), toolCalls, usage), nil
}

// cpReadResponsesResponse 读 OpenAI Responses 响应并归一成 Chat 形状。
func cpReadResponsesResponse(resp *http.Response, publish cpPublish) (map[string]any, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("模型调用 HTTP %d（响应正文不回显）", resp.StatusCode)
	}
	if !cpIsSSE(resp) {
		value, e := cpReadJSON(resp)
		if e != nil {
			return nil, e
		}
		body := cpObj(value)
		text, _ := cpResponsesText(body)
		if e := cpPublishDelta(publish, text, ""); e != nil {
			return nil, e
		}
		return cpConvertResponsesBody(body), nil
	}
	var completed map[string]any
	e := cpScanSSE(resp.Body, func(data string) error {
		var v map[string]any
		if json.Unmarshal([]byte(data), &v) != nil {
			return errors.New("模型流 JSON 无效")
		}
		switch cpStr(v, "type") {
		case "response.output_text.delta":
			return cpPublishDelta(publish, cpStr(v, "delta"), "")
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			return cpPublishDelta(publish, "", cpStr(v, "delta"))
		case "response.completed":
			completed = cpObj(v["response"])
		case "response.failed", "response.incomplete", "error":
			return errors.New("模型响应失败或未完成（诊断不回显）")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if completed == nil {
		return nil, errors.New("模型响应流在完成前结束，请重试")
	}
	return cpConvertResponsesBody(completed), nil
}

func cpReadAnthropicResponse(resp *http.Response, publish cpPublish) (map[string]any, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("模型调用 HTTP %d（响应正文不回显）", resp.StatusCode)
	}
	if !cpIsSSE(resp) {
		value, e := cpReadJSON(resp)
		if e != nil {
			return nil, e
		}
		body := cpObj(value)
		var text strings.Builder
		toolCalls := []any{}
		parts, _ := body["content"].([]any)
		for _, raw := range parts {
			part := cpObj(raw)
			switch cpStr(part, "type") {
			case "text":
				text.WriteString(cpStr(part, "text"))
			case "tool_use":
				input, _ := json.Marshal(part["input"])
				toolCalls = append(toolCalls, map[string]any{
					"id": part["id"], "type": "function",
					"function": map[string]any{"name": part["name"], "arguments": string(input)},
				})
			}
		}
		if e := cpPublishDelta(publish, text.String(), ""); e != nil {
			return nil, e
		}
		return cpChatResult(text.String(), "", toolCalls, body["usage"]), nil
	}
	var text, reasoning strings.Builder
	calls := map[int]map[string]any{}
	var usage any
	terminal := false
	e := cpScanSSE(resp.Body, func(data string) error {
		var v map[string]any
		if json.Unmarshal([]byte(data), &v) != nil {
			return nil // 与 Rust 一致：坏事件跳过，靠 terminal 判定完整性
		}
		index := 0
		if f, ok := v["index"].(float64); ok {
			index = int(f)
		}
		switch cpStr(v, "type") {
		case "message_start":
			usage = cpObj(v["message"])["usage"]
		case "content_block_start":
			block := cpObj(v["content_block"])
			if cpStr(block, "type") == "tool_use" {
				calls[index] = map[string]any{"id": block["id"], "type": "function",
					"function": map[string]any{"name": block["name"], "arguments": ""}}
			}
		case "content_block_delta":
			delta := cpObj(v["delta"])
			if s := cpStr(delta, "text"); s != "" {
				text.WriteString(s)
				return cpPublishDelta(publish, s, "")
			}
			if s := cpStr(delta, "thinking"); s != "" {
				reasoning.WriteString(s)
				return cpPublishDelta(publish, "", s)
			}
			if s := cpStr(delta, "partial_json"); s != "" {
				if call := calls[index]; call != nil {
					fn := cpObj(call["function"])
					fn["arguments"] = cpStr(fn, "arguments") + s
				}
			}
		case "message_delta":
			// Anthropic 流式 usage 分两段：message_start 给 input_tokens，
			// message_delta 只给 output_tokens；合并而非覆盖，否则用量丢一半。
			if u := cpObj(v["usage"]); u != nil {
				merged := map[string]any{}
				for k, val := range cpObj(usage) {
					merged[k] = val
				}
				for k, val := range u {
					merged[k] = val
				}
				usage = merged
			}
			terminal = true
		case "message_stop":
			terminal = true
		case "error":
			return errors.New("Anthropic 响应失败（诊断不回显）")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if !terminal {
		return nil, errors.New("模型响应流在完成前结束，请重试")
	}
	indexes := make([]int, 0, len(calls))
	for i := range calls {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	toolCalls := []any{}
	for _, i := range indexes {
		toolCalls = append(toolCalls, calls[i])
	}
	return cpChatResult(text.String(), reasoning.String(), toolCalls, usage), nil
}

func cpReadGeminiResponse(resp *http.Response, publish cpPublish) (map[string]any, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("模型调用 HTTP %d（响应正文不回显）", resp.StatusCode)
	}
	var text, reasoning strings.Builder
	toolCalls := []any{}
	var usage any
	terminal := false
	apply := func(v map[string]any) error {
		candidates, _ := v["candidates"].([]any)
		if len(candidates) > 0 {
			first := cpObj(candidates[0])
			parts, _ := cpObj(first["content"])["parts"].([]any)
			for _, raw := range parts {
				part := cpObj(raw)
				switch {
				case part["thought"] == true && cpStr(part, "text") != "":
					reasoning.WriteString(cpStr(part, "text"))
					if e := cpPublishDelta(publish, "", cpStr(part, "text")); e != nil {
						return e
					}
				case cpStr(part, "text") != "":
					text.WriteString(cpStr(part, "text"))
					if e := cpPublishDelta(publish, cpStr(part, "text"), ""); e != nil {
						return e
					}
				case cpObj(part["functionCall"]) != nil:
					fc := cpObj(part["functionCall"])
					args, _ := json.Marshal(fc["args"])
					toolCalls = append(toolCalls, map[string]any{
						"id": fmt.Sprintf("call-%d", len(toolCalls)), "type": "function",
						"function": map[string]any{"name": fc["name"], "arguments": string(args)},
					})
				}
			}
			if cpStr(first, "finishReason") != "" {
				terminal = true
			}
		}
		if meta := cpObj(v["usageMetadata"]); meta != nil {
			usage = map[string]any{
				"prompt_tokens":     meta["promptTokenCount"],
				"completion_tokens": meta["candidatesTokenCount"],
				"total_tokens":      meta["totalTokenCount"],
			}
		}
		return nil
	}
	if !cpIsSSE(resp) {
		value, e := cpReadJSON(resp)
		if e != nil {
			return nil, e
		}
		if e := apply(cpObj(value)); e != nil {
			return nil, e
		}
		terminal = true
	} else {
		e := cpScanSSE(resp.Body, func(data string) error {
			var v map[string]any
			if json.Unmarshal([]byte(data), &v) != nil {
				return nil
			}
			return apply(v)
		})
		if e != nil {
			return nil, e
		}
	}
	if !terminal {
		return nil, errors.New("模型响应流在完成前结束，请重试")
	}
	return cpChatResult(text.String(), reasoning.String(), toolCalls, usage), nil
}

// cpChat 一次真实模型往返，返回归一成 OpenAI Chat 形状的结果。
// input 为 Chat 消息数组或 Responses 形状数组；tools 为 Chat 工具定义数组。
func (c *cpClient) cpChat(ctx context.Context, baseURL string, protocol cpProtocol, key, model, effort string,
	input, tools any, options cpChatOptions, publish cpPublish) (map[string]any, error) {
	base, e := cpTrimBase(baseURL)
	if e != nil {
		return nil, e
	}
	messages, e := cpChatInput(input)
	if e != nil {
		return nil, e
	}
	if tools == nil {
		tools = []any{}
	}
	streaming := options.Streaming
	post := func(target string, body map[string]any) (*http.Response, error) {
		raw, e := json.Marshal(body)
		if e != nil {
			return nil, errors.New("无法编码模型请求")
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
		if e != nil {
			return nil, errors.New("Base URL 无效")
		}
		req.Header.Set("Content-Type", "application/json")
		cpAuthHeaders(req, protocol, key)
		resp, e := c.client(240 * time.Second).Do(req)
		if e != nil {
			return nil, cpNetworkError(ctx, e)
		}
		return resp, nil
	}
	switch protocol {
	case cpOpenAIChat, cpSystemOne:
		body := cpOpenAIChatBody(model, messages, effort, tools, streaming, options.MaxOutputTokens)
		for k, v := range options.ExtraBody {
			body[k] = v
		}
		resp, e := post(cpJoin(base, "chat/completions"), body)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		return cpReadChatResponse(resp, publish)
	case cpOpenAIResponses:
		responsesInput, e := cpResponsesInput(messages)
		if e != nil {
			return nil, e
		}
		body := map[string]any{"model": model, "input": responsesInput, "stream": streaming}
		if effort != "" {
			body["reasoning"] = map[string]any{"effort": effort}
		}
		if options.MaxOutputTokens > 0 {
			body["max_output_tokens"] = options.MaxOutputTokens
		}
		if arr, ok := tools.([]any); ok && len(arr) > 0 {
			body["tools"] = tools
		}
		// 额外字段（如 Fast 加速的 service_tier）同样合并到 Responses 请求体顶层。
		for k, v := range options.ExtraBody {
			body[k] = v
		}
		resp, e := post(cpJoin(base, "responses"), body)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		return cpReadResponsesResponse(resp, publish)
	case cpAnthropic:
		body := cpAnthropicBody(model, messages, effort, tools, streaming, options.MaxOutputTokens)
		raw, e := json.Marshal(body)
		if e != nil {
			return nil, errors.New("无法编码模型请求")
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost,
			cpJoin(cpAnthropicBase(base), "messages"), bytes.NewReader(raw))
		if e != nil {
			return nil, errors.New("Base URL 无效")
		}
		req.Header.Set("Content-Type", "application/json")
		if streaming {
			req.Header.Set("Accept", "text/event-stream")
		} else {
			req.Header.Set("Accept", "application/json")
		}
		cpAuthHeaders(req, protocol, key)
		if normalizeAPIKeyInput(key) == "" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		resp, e := c.client(240 * time.Second).Do(req)
		if e != nil {
			return nil, cpNetworkError(ctx, e)
		}
		defer resp.Body.Close()
		return cpReadAnthropicResponse(resp, publish)
	case cpGemini:
		action := "generateContent"
		query := cpGeminiKey(key)
		if streaming {
			action = "streamGenerateContent"
			query = "?alt=sse&key=" + url.QueryEscape(normalizeAPIKeyInput(key))
		}
		target := cpGeminiBase(base) + "/models/" + strings.TrimPrefix(model, "models/") + ":" + action + query
		body := cpGeminiBody(messages, effort, tools, options.MaxOutputTokens)
		resp, e := post(target, body)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		return cpReadGeminiResponse(resp, publish)
	}
	return nil, errors.New("未知协议")
}

// cpProbeModel 小请求真实探测单个模型（协议检测与逐模型测试共用）。
func (c *cpClient) cpProbeModel(ctx context.Context, baseURL string, protocol cpProtocol, key, model string) (string, error) {
	if strings.TrimSpace(model) == "" || len(model) > 256 ||
		strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return "", errors.New("模型 ID 无效")
	}
	options := cpChatOptions{Streaming: false, MaxOutputTokens: 16, RouteErrors: "fail"}
	input := []any{map[string]any{"role": "user", "content": "Reply with OK"}}
	value, e := c.cpChat(ctx, baseURL, protocol, key, model, "", input, []any{}, options, nil)
	if e != nil {
		return "", e
	}
	choices, _ := value["choices"].([]any)
	var message map[string]any
	if len(choices) > 0 {
		message = cpObj(cpObj(choices[0])["message"])
	}
	text := strings.TrimSpace(cpStr(message, "content"))
	calls, _ := message["tool_calls"].([]any)
	if text == "" && len(calls) == 0 {
		return "", errors.New("来源没有返回可核对的回复")
	}
	runes := []rune(text)
	if len(runes) > 80 {
		runes = runes[:80]
	}
	return string(runes), nil
}

// cpDetect 真实协议检测：逐协议拉目录，给了试用模型再逐协议真实探测。
func (c *cpClient) cpDetect(ctx context.Context, baseURL, key, trialModel string) cpDetectReport {
	report := cpDetectReport{Attempts: []cpAttempt{}, Models: []cpModel{}}
	for _, protocol := range cpAllProtocols() {
		started := time.Now()
		message := ""
		catalogueOK := false
		if models, e := c.cpFetchModels(ctx, baseURL, protocol, key); e == nil {
			catalogueOK = true
			message = fmt.Sprintf("目录接口返回 %d 个模型", len(models))
			if report.Detected == nil && len(report.Models) == 0 {
				report.Models = models
			}
		} else {
			message = e.Error()
		}
		ok := catalogueOK
		if strings.TrimSpace(trialModel) != "" {
			text, e := c.cpProbeModel(ctx, baseURL, protocol, key, trialModel)
			if e == nil {
				ok = true
				if text == "" {
					message = "试用模型请求成功"
				} else {
					runes := []rune(text)
					if len(runes) > 40 {
						runes = runes[:40]
					}
					message = "试用模型请求成功：" + string(runes)
				}
			} else {
				ok = false
				if !catalogueOK {
					message = message + "；试用请求：" + e.Error()
				}
			}
		}
		report.Attempts = append(report.Attempts, cpAttempt{
			Protocol: protocol.key(), Label: protocol.label(), OK: ok,
			Message: message, LatencyMS: time.Since(started).Milliseconds(),
		})
		if ok && report.Detected == nil {
			detected := protocol.key()
			report.Detected = &detected
			report.DetectedLabel = protocol.label()
		}
	}
	return report
}

// cpBalance 查询供应商余额接口，只回紧凑摘要，账户载荷不进日志/界面。
func (c *cpClient) cpBalance(ctx context.Context, rawURL, method, key string) (cpBalance, error) {
	u, e := url.Parse(strings.TrimSpace(rawURL))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return cpBalance{}, errors.New("余额查询地址无效；禁止内联凭据、查询参数或片段")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return cpBalance{}, errors.New("余额查询地址无效；必须为 https（仅本地回环允许 http）")
	}
	var req *http.Request
	if strings.EqualFold(method, "POST") {
		req, e = http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader("{}"))
		if e == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	} else {
		req, e = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	}
	if e != nil {
		return cpBalance{}, errors.New("余额查询地址无效")
	}
	req.Header.Set("Accept", "application/json")
	cpAuthHeaders(req, cpOpenAIChat, key)
	resp, e := c.client(15 * time.Second).Do(req)
	if e != nil {
		return cpBalance{}, cpNetworkError(ctx, e)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	value, e := cpReadJSON(resp)
	if e != nil {
		return cpBalance{}, e
	}
	root := cpObj(value)
	number := func(v any) (float64, bool) {
		switch n := v.(type) {
		case float64:
			return n, true
		case string:
			f, e := strconv.ParseFloat(strings.TrimSpace(n), 64)
			return f, e == nil
		}
		return 0, false
	}
	var balance *float64
	for _, k := range []string{"balance", "total_balance", "remaining", "credit", "available"} {
		if f, ok := number(root[k]); ok {
			balance = &f
			break
		}
	}
	if balance == nil {
		if rows, ok := root["data"].([]any); ok {
			for _, raw := range rows {
				row := cpObj(raw)
				for _, k := range []string{"balance", "total_balance", "remaining"} {
					if f, ok := number(row[k]); ok {
						balance = &f
						break
					}
				}
				if balance != nil {
					break
				}
			}
		}
	}
	currency := cpStr(root, "currency")
	if currency == "" {
		currency = cpStr(cpObj(root["data"]), "currency")
	}
	message := "余额接口返回成功，但未包含可识别的余额字段"
	if balance != nil {
		message = strings.TrimSpace(fmt.Sprintf("余额 %v %s", *balance, currency))
	}
	return cpBalance{OK: true, Status: status, Message: message, Balance: balance, Currency: currency}, nil
}

// cpApplyMultipliers 把供应商费率卡套到来源报告成本上：免费优先，
// 套餐计费视为预付（不逐次扣）。
func cpApplyMultipliers(cost, priceMultiplier, rechargeDiscount float64, freeForMe bool,
	billingMode, timeMultiplier string, minuteOfDay uint32) float64 {
	if freeForMe || math.IsNaN(cost) || math.IsInf(cost, 0) || cost <= 0 {
		return 0
	}
	if billingMode == "package" {
		return 0
	}
	multiplier := math.Max(priceMultiplier, 0)
	if multiplier == 0 {
		multiplier = 1
	}
	discount := math.Max(rechargeDiscount, 0)
	if discount == 0 {
		discount = 1
	} else {
		discount = discount / 10
	}
	period, ok := cpTimePeriodMultiplier(timeMultiplier, minuteOfDay)
	if !ok {
		period = 1
	}
	return cost * multiplier * discount * period
}

func cpTimePeriodMultiplier(spec string, minuteOfDay uint32) (float64, bool) {
	parse := func(text string) (uint32, bool) {
		hour, minute, ok := strings.Cut(strings.TrimSpace(text), ":")
		if !ok {
			return 0, false
		}
		h, e1 := strconv.ParseUint(strings.TrimSpace(hour), 10, 32)
		m, e2 := strconv.ParseUint(strings.TrimSpace(minute), 10, 32)
		if e1 != nil || e2 != nil {
			return 0, false
		}
		return uint32(h*60 + m), true
	}
	for _, line := range strings.Split(spec, "\n") {
		window, mult, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		startText, endText, ok := strings.Cut(strings.TrimSpace(window), "-")
		if !ok {
			continue
		}
		start, ok1 := parse(startText)
		end, ok2 := parse(endText)
		multiplier, e := strconv.ParseFloat(strings.TrimSpace(mult), 64)
		if !ok1 || !ok2 || e != nil {
			continue
		}
		inWindow := false
		if start <= end {
			inWindow = minuteOfDay >= start && minuteOfDay < end
		} else {
			inWindow = minuteOfDay >= start || minuteOfDay < end
		}
		if inWindow {
			return multiplier, true
		}
	}
	return 0, false
}

func cpParseTokenSize(value string) (uint64, bool) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, false
	}
	number, multiplier := text, uint64(1)
	switch {
	case strings.HasSuffix(text, "K") || strings.HasSuffix(text, "k"):
		number, multiplier = text[:len(text)-1], 1024
	case strings.HasSuffix(text, "M") || strings.HasSuffix(text, "m"):
		number, multiplier = text[:len(text)-1], 1024*1024
	}
	n, e := strconv.ParseUint(strings.TrimSpace(number), 10, 64)
	if e != nil || n > math.MaxUint64/multiplier {
		return 0, false
	}
	return n * multiplier, true
}

func cpPerModelContext(spec, model string) (uint64, bool) {
	for _, line := range strings.Split(spec, "\n") {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(name) == model {
			return cpParseTokenSize(value)
		}
	}
	return 0, false
}

// ---- HTTP 调用面：现有 UI action 名（custom_provider_*）的 Go 后端 ----
//
// 旧桥（wails-provider-bridge.js）此前只假装检测 OpenAI 兼容、余额直接抛
// 「尚未接通」；现在 detect/test/balance 与非 OpenAI 协议的 fetch_models
// 走这里真请求。OpenAI 兼容 + 厂商预设的 fetch_models 仍走
// wails_provider_fetch.go 的结构化拉取，不重复。

type cpService struct {
	presets *presetStore // 复用已保存的厂商预设 Key（不回显）
	client  *cpClient
}

func (s *cpService) resolveKey(apiKey, presetID, providerID string) string {
	if key := normalizeAPIKeyInput(apiKey); key != "" {
		return key
	}
	if s == nil || s.presets == nil {
		return ""
	}
	p, ok := vendorPresetByID(strings.ToLower(strings.TrimSpace(firstNonEmpty(presetID, providerID))))
	if !ok {
		return ""
	}
	s.presets.mu.Lock()
	defer s.presets.mu.Unlock()
	all, e := s.presets.readLocked()
	if e != nil {
		return ""
	}
	return normalizeAPIKeyInput(all[p.ID].Key)
}

func (s *cpService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/custom-provider-protocol" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q struct {
			Action     string   `json:"action"`
			BaseURL    string   `json:"base_url"`
			Protocol   string   `json:"protocol"`
			APIKey     string   `json:"api_key"`
			PresetID   string   `json:"preset_id"`
			ProviderID string   `json:"provider_id"`
			TrialModel string   `json:"trial_model"`
			Models     []string `json:"models"`
			URL        string   `json:"url"`
			Method     string   `json:"method"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		client := &cpClient{}
		if s != nil && s.client != nil {
			client = s.client
		}
		key := s.resolveKey(q.APIKey, q.PresetID, q.ProviderID)
		fail := func(code, message, nextAction string) {
			writeModelFetchError(w, "", &modelFetchError{
				Code: code, Message: message, NextAction: nextAction,
			}, nil)
		}
		switch q.Action {
		case "custom_provider_detect":
			if strings.TrimSpace(q.BaseURL) == "" {
				fail("invalid_base_url", "请先填写 Base URL", "填写供应商的 Base URL 后再检测协议")
				return
			}
			report := client.cpDetect(r.Context(), q.BaseURL, key, q.TrialModel)
			emitChat(w, report)
		case "custom_provider_fetch_models":
			protocol, e := cpParseProtocol(firstNonEmpty(q.Protocol, "openai_chat"))
			if e != nil {
				fail("invalid_provider", e.Error(), "在协议选项里选择一种协议后重试")
				return
			}
			models, e := client.cpFetchModels(r.Context(), q.BaseURL, protocol, key)
			if e != nil {
				fail("upstream_error", e.Error(), "核对 Base URL、API Key 与所选协议后重试，或点「检测协议」自动识别")
				return
			}
			emitChat(w, map[string]any{
				"ok": true, "protocol": protocol.key(), "protocol_label": protocol.label(),
				"models": models, "model_metas": cpModelsMetaJSON(models), "count": len(models), "source": "upstream",
				"message": fmt.Sprintf("已拉取 %d 个真实模型", len(models)),
			})
		case "custom_provider_test_models":
			protocol, e := cpParseProtocol(firstNonEmpty(q.Protocol, "openai_chat"))
			if e != nil {
				fail("invalid_provider", e.Error(), "在协议选项里选择一种协议后重试")
				return
			}
			if len(q.Models) == 0 || len(q.Models) > 32 {
				fail("invalid_config", "请勾选 1–32 个模型再检测", "勾选模型后点击「检测已选模型」")
				return
			}
			results := make([]cpProbe, 0, len(q.Models))
			for _, model := range q.Models {
				started := time.Now()
				text, e := client.cpProbeModel(r.Context(), q.BaseURL, protocol, key, model)
				probe := cpProbe{Model: model, LatencyMS: time.Since(started).Milliseconds()}
				if e != nil {
					probe.Message = e.Error()
				} else {
					probe.OK = true
					probe.Message = "可用"
					if text != "" {
						probe.Message = "可用：" + text
					}
				}
				results = append(results, probe)
			}
			emitChat(w, results)
		case "custom_provider_balance_preview":
			if strings.TrimSpace(q.URL) == "" {
				fail("invalid_base_url", "请先填写余额查询地址", "填写供应商的余额查询地址后重试")
				return
			}
			report, e := client.cpBalance(r.Context(), q.URL, q.Method, key)
			if e != nil {
				fail("upstream_error", e.Error(), "核对余额查询地址、请求方法与 API Key 后重试")
				return
			}
			emitChat(w, report)
		default:
			fail("invalid_action", "不支持的 action："+q.Action,
				"仅支持 custom_provider_detect / custom_provider_fetch_models / custom_provider_test_models / custom_provider_balance_preview")
		}
	})
}
