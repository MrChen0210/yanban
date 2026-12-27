package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// BATCH16: 厂商预设 / 自定义模型目录拉取统一结构化错误。
// 所有错误都给出 error_code / error(人话) / http_status / upstream_message(脱敏) / next_action，
// 绝不返回 undefined 或“空成功”；上游 message 永不包含 API Key 原值。

const modelFetchTimeout = 20 * time.Second

type modelFetchError struct {
	Code            string `json:"error_code"`
	Message         string `json:"error"`
	HTTPStatus      int    `json:"http_status,omitempty"`
	UpstreamMessage string `json:"upstream_message,omitempty"`
	NextAction      string `json:"next_action"`
}

func (e *modelFetchError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

func sanitizeModelFetchUpstream(s, key string) string {
	s = callLedgerCleanText(s, key)
	// 即使错误正文里出现类似密钥串或 Bearer 头，也统一打码。
	fields := strings.Fields(s)
	for i, f := range fields {
		low := strings.ToLower(f)
		if strings.HasPrefix(low, "bearer") && len(f) > 6 {
			fields[i] = "Bearer ***"
			continue
		}
		if strings.HasPrefix(low, "sk-") && len(f) > 6 {
			fields[i] = "sk-***"
			continue
		}
		if strings.Contains(low, "api_key=") || strings.Contains(low, "apikey=") || strings.Contains(low, "key=") {
			fields[i] = "api_key=***"
		}
	}
	s = strings.Join(fields, " ")
	r := []rune(s)
	if len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return s
}

func modelFetchErrorStatus(fe *modelFetchError) int {
	if fe == nil {
		return 502
	}
	if fe.HTTPStatus == 401 || fe.HTTPStatus == 403 {
		return 401
	}
	switch fe.Code {
	case "missing_api_key", "invalid_base_url", "invalid_provider":
		return 400
	case "models_not_supported":
		return 404
	case "rate_limited":
		return 429
	case "upstream_timeout":
		return 504
	}
	return 502
}

func modelFetchUpstreamStatusError(status int, upstream, key, provider string) *modelFetchError {
	up := sanitizeModelFetchUpstream(upstream, key)
	if up == "" {
		up = fmt.Sprintf("HTTP %d", status)
	}
	switch status {
	case 401, 403:
		return &modelFetchError{
			Code: "invalid_api_key", Message: fmt.Sprintf("鉴权失败（HTTP %d）：API Key 无效、已过期或没有权限", status),
			HTTPStatus: status, UpstreamMessage: up,
			NextAction: "请到厂商控制台确认 API Key 是否有效并已开通模型列表权限，重新保存 Key 后再点击获取模型",
		}
	case 404, 405:
		return &modelFetchError{
			Code: "models_not_supported", Message: fmt.Sprintf("该厂商/地址不提供模型目录接口（HTTP %d）", status),
			HTTPStatus: status, UpstreamMessage: up,
			NextAction: "请按厂商控制台显示的官方模型 ID 手动填写模型名称，再点击测试连接",
		}
	case 429:
		return &modelFetchError{
			Code: "rate_limited", Message: "厂商接口限流（HTTP 429），请稍后重试",
			HTTPStatus: status, UpstreamMessage: up,
			NextAction: "等待约 30-60 秒后重试；若持续限流请检查账户配额与并发",
		}
	}
	if status >= 500 {
		return &modelFetchError{
			Code: "upstream_unavailable", Message: fmt.Sprintf("厂商服务暂时不可用（HTTP %d）", status),
			HTTPStatus: status, UpstreamMessage: up,
			NextAction: "稍后重试；若持续失败请查看厂商服务状态页",
		}
	}
	return &modelFetchError{
		Code: "upstream_error", Message: fmt.Sprintf("厂商返回错误（HTTP %d）", status),
		HTTPStatus: status, UpstreamMessage: up,
		NextAction: "检查 Base URL、API Key 与账号权限后重试",
	}
}

func extractJSONErrorMessage(body []byte) string {
	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Base    struct {
			StatusMsg  string `json:"status_msg"`
			StatusCode int    `json:"status_code"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(body, &env) != nil {
		return string(body)
	}
	if len(env.Error) > 0 {
		var obj struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		}
		if json.Unmarshal(env.Error, &obj) == nil && strings.TrimSpace(obj.Message) != "" {
			return obj.Message
		}
		var s string
		if json.Unmarshal(env.Error, &s) == nil && strings.TrimSpace(s) != "" {
			return s
		}
		return string(env.Error)
	}
	for _, m := range []string{env.Message, env.Msg, env.Base.StatusMsg} {
		if strings.TrimSpace(m) != "" {
			return m
		}
	}
	return ""
}

func parseModelIDArray(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var objs []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		ids := []string{}
		for _, o := range objs {
			id := strings.TrimSpace(o.ID)
			if id == "" {
				id = strings.TrimSpace(o.Name)
			}
			if id == "" {
				id = strings.TrimSpace(o.Slug)
			}
			if id != "" {
				ids = append(ids, id)
			}
		}
		return ids, true
	}
	var strs []string
	if json.Unmarshal(raw, &strs) == nil {
		return strs, true
	}
	return nil, false
}

// fetchModelListDetailed 执行真实 GET {base}/models（Authorization: Bearer <key>），
// 返回结构化成功列表或结构化错误。DeepSeek/Kimi/智谱/百炼/火山/MiniMax 的 OpenAI 兼容目录
// 都是 data[].id 形状；同时兼容 models[] 形状与字符串数组。
func fetchModelListDetailed(ctx context.Context, client *http.Client, endpoint, key, provider string) ([]string, *modelFetchError) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, &modelFetchError{Code: "missing_api_key", Message: "尚未配置 API Key，无法拉取模型目录",
			NextAction: "请先在厂商控制台创建 API Key 并保存（密钥仅本机加密存储，不回显）"}
	}
	if client == nil {
		client = &http.Client{Timeout: modelFetchTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, modelFetchTimeout)
		defer cancel()
	}
	u, e := parseModelsEndpoint(endpoint)
	if e != nil {
		return nil, &modelFetchError{Code: "invalid_base_url", Message: "Base URL 不合法，需为 http(s) 的 …/v1/chat/completions 形状（测试可用本地地址）",
			NextAction: "检查 Base URL 格式，例如 https://api.deepseek.com/v1"}
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, &modelFetchError{Code: "invalid_base_url", Message: "Base URL 无法构造模型目录请求", NextAction: "检查 Base URL 是否包含非法字符"}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	// 智谱等兼容网关允许按厂商补充请求头；不发送任何多余凭据。
	if strings.EqualFold(provider, "deepseek") {
		req.Header.Set("User-Agent", "yanban-desktop")
	}
	res, e := client.Do(req)
	if e != nil {
		var ne net.Error
		if errors.Is(e, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(e, &ne) && ne.Timeout()) {
			return nil, &modelFetchError{Code: "upstream_timeout", Message: "连接厂商接口超时",
				NextAction: "检查本机网络/代理是否可访问该厂商域名，稍后重试"}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, &modelFetchError{Code: "request_cancelled", Message: "请求已取消", NextAction: "重新点击获取模型"}
		}
		return nil, &modelFetchError{Code: "network_error", Message: "无法连接厂商接口（网络或 DNS/代理失败）",
			UpstreamMessage: sanitizeModelFetchUpstream(e.Error(), key),
			NextAction: "检查本机网络与代理设置，确认可访问该厂商域名后重试"}
	}
	defer res.Body.Close()
	const maxBytes = 2 << 20
	body, readErr := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if readErr != nil {
		var ne net.Error
		if errors.Is(readErr, context.DeadlineExceeded) || (errors.As(readErr, &ne) && ne.Timeout()) {
			return nil, &modelFetchError{Code: "upstream_timeout", Message: "读取厂商响应超时", NextAction: "稍后重试"}
		}
		return nil, &modelFetchError{Code: "network_error", Message: "读取厂商响应中断", NextAction: "稍后重试"}
	}
	if len(body) > maxBytes {
		return nil, &modelFetchError{Code: "response_too_large", Message: "厂商模型目录响应过大（超过 2MiB），已拒绝解析",
			HTTPStatus: res.StatusCode, NextAction: "确认 Base URL 是否指向该厂商的 /models 接口"}
	}
	if res.StatusCode != 200 {
		up := extractJSONErrorMessage(body)
		return nil, modelFetchUpstreamStatusError(res.StatusCode, up, key, provider)
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, &modelFetchError{Code: "invalid_response", Message: "厂商返回的不是 JSON 模型目录",
			HTTPStatus: 200, UpstreamMessage: sanitizeModelFetchUpstream(trimmed, key),
			NextAction: "确认 Base URL 指向 OpenAI 兼容的 /v1 根路径，而不是网页地址"}
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Models json.RawMessage `json:"models"`
	}
	if json.Unmarshal(body, &env) != nil {
		return nil, &modelFetchError{Code: "invalid_response", Message: "厂商返回的 JSON 无法解析为模型目录",
			HTTPStatus: 200, UpstreamMessage: sanitizeModelFetchUpstream(trimmed, key),
			NextAction: "确认 Base URL 是否正确，或改为手动填写官方模型 ID"}
	}
	rawIDs, okData := parseModelIDArray(env.Data)
	if !okData {
		if m, okModels := parseModelIDArray(env.Models); okModels {
			rawIDs, okData = m, true
		}
	}
	if !okData {
		return nil, &modelFetchError{Code: "invalid_response", Message: "厂商返回 JSON 中缺少 data/models 模型列表（响应格式不符合 OpenAI 兼容协议）",
			HTTPStatus: 200, UpstreamMessage: sanitizeModelFetchUpstream(trimmed, key),
			NextAction: "确认该地址支持 GET /models；若厂商不提供目录接口，请手动填写官方模型 ID"}
	}
	seen := map[string]bool{}
	ids := []string{}
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" || len(id) > 200 || strings.IndexFunc(id, unicode.IsControl) >= 0 || !utf8.ValidString(id) || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if len(ids) >= 500 {
			break
		}
	}
	sortStringsStable(ids)
	if len(ids) == 0 {
		return nil, &modelFetchError{Code: "empty_models", Message: "厂商返回了空模型列表（没有可用模型）",
			HTTPStatus: 200, NextAction: "确认该 API Key 已开通模型权限，或手动填写官方模型 ID"}
	}
	return ids, nil
}

func sortStringsStable(ids []string) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
}

func parseModelsEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		return "", errors.New("empty endpoint")
	}
	// 与 compatibleModel.listModels 保持相同规则，但允许 http 仅用于测试/本地兼容地址；
	// 生产保存路径由 humanProviderConfigError 强制 https。
	idx := strings.Index(endpoint, "://")
	if idx <= 0 {
		return "", errors.New("missing scheme")
	}
	// 不引入额外解析依赖：复用 net/url 风格校验放在调用处。用 strings 处理保持简单可控。
	rest := endpoint[idx+3:]
	if rest == "" || strings.ContainsAny(rest, " \t\r\n") || strings.Contains(rest, "@") {
		return "", errors.New("invalid endpoint")
	}
	base := strings.TrimRight(endpoint, "/")
	if strings.HasSuffix(base, "/chat/completions") {
		base = strings.TrimSuffix(base, "/chat/completions")
	} else {
		return "", errors.New("endpoint must end with /chat/completions")
	}
	if strings.ContainsAny(base, "?#") {
		return "", errors.New("query or fragment not allowed")
	}
	return base + "/models", nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// normalizeProviderFetchEndpoint 接受 "…/chat/completions" 或 Base URL（会自动补 /chat/completions）；
// 仅允许 https，http 只允许回环地址（本地 mock 测试/本地网关），其余 http 明确拒绝。
func normalizeProviderFetchEndpoint(raw string) (string, *modelFetchError) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return "", &modelFetchError{Code: "invalid_base_url", Message: "Base URL 不能为空且最长 2048 字符",
			NextAction: "填写厂商官方 Base URL（如 https://api.deepseek.com/v1）"}
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return "", &modelFetchError{Code: "invalid_base_url", Message: "Base URL 必须是合法地址，且不能包含账号信息、查询参数或片段",
			NextAction: "检查 Base URL，例如 https://api.deepseek.com/v1"}
	}
	host := strings.ToLower(u.Hostname())
	isLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback) {
		return "", &modelFetchError{Code: "invalid_base_url", Message: "Base URL 必须使用 https://（仅本地回环地址允许 http 用于测试）",
			NextAction: "把 Base URL 改为 https:// 开头的厂商官方地址"}
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/chat/completions"):
	case strings.HasSuffix(p, "/models"):
		p = strings.TrimSuffix(p, "/models") + "/chat/completions"
	default:
		p += "/chat/completions"
	}
	u.Path = p
	u.RawPath = ""
	return u.String(), nil
}

// handleCustomProviderFetchModels 实现 custom_provider_fetch_models：
// 支持六家厂商预设（复用已保存 Key 或本次传入 Key）与自定义 Base URL 拉取真实 /models 目录。
func (s *presetStore) handleCustomProviderFetchModels(w http.ResponseWriter, r *http.Request, id, provider, key, baseURL string) {
	pid := strings.ToLower(strings.TrimSpace(firstNonEmpty(id, provider)))
	p, known := vendorPresetByID(pid)
	key = strings.TrimSpace(key)
	endpoint := ""
	providerName := pid
	if known {
		providerName = p.Name
		if key == "" {
			s.mu.Lock()
			all, e := s.readLocked()
			s.mu.Unlock()
			if e != nil {
				rec := s.recoveryStatus()
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(500)
				body := map[string]any{"ok": false, "error_code": "preset_storage_unavailable",
					"error": "预设凭据存储不可用，无法读取已保存 Key", "next_action": "检查本地状态目录权限或重新保存 API Key", "models": []string{}}
				for k, v := range rec {
					body[k] = v
				}
				_ = json.NewEncoder(w).Encode(body)
				return
			}
			key = strings.TrimSpace(all[p.ID].Key)
		}
		endpoint = s.endpointFor(p)
	} else {
		if pid == "" && strings.TrimSpace(baseURL) == "" {
			pid = "custom"
		}
		if strings.TrimSpace(baseURL) == "" {
			writeModelFetchError(w, pid, &modelFetchError{
				Code: "invalid_provider", Message: "未知的厂商预设，且未提供 base_url",
				NextAction: "provider 请使用 deepseek/kimi/zhipu/dashscope/volcengine/minimax 之一；自定义地址请同时提供 base_url 与 api_key",
			}, nil)
			return
		}
	}
	if strings.TrimSpace(baseURL) != "" {
		norm, fe := normalizeProviderFetchEndpoint(baseURL)
		if fe != nil {
			writeModelFetchError(w, pid, fe, nil)
			return
		}
		endpoint = norm
	}
	ids, fe := fetchModelListDetailed(r.Context(), s.fetchClient, endpoint, key, pid)
	if fe != nil {
		extra := map[string]any{}
		if known {
			extra["provider_name"] = providerName
		}
		writeModelFetchError(w, pid, fe, extra)
		return
	}
	writeModelFetchSuccess(w, pid, providerName, ids, nil)
}

func writeModelFetchError(w http.ResponseWriter, preset string, fe *modelFetchError, extra map[string]any) {
	status := modelFetchErrorStatus(fe)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Yanban-Error-Code", fe.Code)
	w.WriteHeader(status)
	body := map[string]any{
		"ok": false, "error_code": fe.Code, "error": fe.Message, "http_status": fe.HTTPStatus,
		"upstream_message": fe.UpstreamMessage, "next_action": fe.NextAction, "models": []string{},
	}
	if preset != "" {
		body["preset"] = preset
		body["provider"] = preset
	}
	for k, v := range extra {
		body[k] = v
	}
	_ = json.NewEncoder(w).Encode(body)
}

func writeModelFetchSuccess(w http.ResponseWriter, preset, providerName string, ids []string, extra map[string]any) {
	body := map[string]any{
		"ok": true, "preset": preset, "provider": preset, "provider_name": providerName,
		"models": ids, "count": len(ids), "source": "upstream", "fetched_at": time.Now().UTC().Format(time.RFC3339),
	}
	for k, v := range extra {
		body[k] = v
	}
	emitChat(w, body)
}