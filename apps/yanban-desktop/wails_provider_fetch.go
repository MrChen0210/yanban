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
	"sort"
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

// normalizeAPIKeyInput 清掉用户粘贴时常见的多余包装：首尾空白/引号与
// 「Bearer 」前缀。否则请求头会变成 Bearer Bearer sk-… 被厂商判鉴权失败，
// 界面上只看到莫名其妙的 401。内部空白不在这里删，交给格式校验明确报错。
func normalizeAPIKeyInput(key string) string {
	key = strings.TrimSpace(key)
	key = strings.Trim(key, "\"'`")
	key = strings.TrimSpace(key)
	if len(key) > 7 && strings.EqualFold(key[:7], "bearer ") {
		key = strings.TrimSpace(key[7:])
		key = strings.Trim(key, "\"'`")
		key = strings.TrimSpace(key)
	}
	return key
}

func apiKeyFormatError(key string) *modelFetchError {
	if strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return &modelFetchError{Code: "invalid_api_key_format", Message: "API Key 格式不对：中间不能有空格或换行",
			NextAction: "请到厂商控制台重新复制完整的 API Key（不要带 Bearer 前缀、引号或说明文字）后重试"}
	}
	return nil
}

func modelFetchErrorStatus(fe *modelFetchError) int {
	if fe == nil {
		return 502
	}
	if fe.HTTPStatus == 401 || fe.HTTPStatus == 403 {
		return 401
	}
	switch fe.Code {
	case "missing_api_key", "invalid_api_key_format", "invalid_base_url", "invalid_provider", "invalid_config":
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
		Error            json.RawMessage `json:"error"`
		Message          string          `json:"message"`
		Msg              string          `json:"msg"`
		Detail           string          `json:"detail"`
		ErrorDescription string          `json:"error_description"`
		Base             struct {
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
	for _, m := range []string{env.Message, env.Msg, env.Detail, env.ErrorDescription, env.Base.StatusMsg} {
		if strings.TrimSpace(m) != "" {
			return m
		}
	}
	return ""
}

// providerModelMeta 是厂商 /models 返回的单个模型条目（ID + 可选展示全称）。
// 界面展示优先用 Name（如 DeepSeek 返回 name=DeepSeek-V4.1-Flash → 展示为 DeepSeek V4.1 Flash），
// 实际调用、收藏与缓存仍以 ID 为准。
type providerModelMeta struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// prettyProviderModelName 规范上游返回的展示名：
//   - 去掉首尾/多余空白与换行；
//   - 与 id 相同、空值、含控制字符或过长（>120 字符）时视为没有展示名（返回空串，由调用方回退 ID）；
//   - 全连字符命名（DeepSeek-V4.1-Flash）转成自然空格显示（DeepSeek V4.1 Flash）；
//     已带空格的名字（如 “GPT-4o mini”）保持原样。
func prettyProviderModelName(id, raw string) string {
	id = strings.TrimSpace(id)
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.IndexFunc(raw, unicode.IsControl) >= 0 || !utf8.ValidString(raw) {
		return ""
	}
	name := strings.Join(strings.Fields(raw), " ")
	rawTrim := name
	if name == "" {
		return ""
	}
	// 上游 name 只是把 id 原样回显（全小写或全大写）时不算展示名；
	// 带词首大写的规则命名（DeepSeek-V4.1-Flash）仍视为展示名并美化。
	if rawTrim == id || rawTrim == strings.ToLower(id) || rawTrim == strings.ToUpper(id) {
		return ""
	}
	if strings.Contains(name, "-") && !strings.ContainsAny(name, " \t") {
		parts := strings.Split(name, "-")
		cleaned := make([]string, 0, len(parts))
		for _, part := range parts {
			if part = strings.TrimSpace(part); part != "" {
				cleaned = append(cleaned, part)
			}
		}
		if len(cleaned) > 1 {
			name = strings.Join(cleaned, " ")
		}
	}
	if name == id || name == strings.ToLower(id) || name == strings.ToUpper(id) {
		return ""
	}
	if utf8.RuneCountInString(name) > 120 {
		name = string([]rune(name)[:120])
	}
	return name
}

// parseModelMetaArray 解析 /models 响应里的模型数组，保留 id 与展示名（name/display_name）。
// 兼容 OpenAI 的 data[] / models[] / 顶层数组、以及 data:{models:[…]} 递归包裹形状。
func parseModelMetaArray(raw json.RawMessage) ([]providerModelMeta, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	if raw[0] == '{' {
		var nested struct {
			Models json.RawMessage `json:"models"`
			Data   json.RawMessage `json:"data"`
			Items  json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &nested) == nil {
			for _, inner := range []json.RawMessage{nested.Models, nested.Data, nested.Items} {
				if out, ok := parseModelMetaArray(inner); ok {
					return out, true
				}
			}
		}
		return nil, false
	}
	var objs []struct {
		ID           string `json:"id"`
		ModelID      string `json:"model_id"`
		Model        string `json:"model"`
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		DisplayName  string `json:"display_name"`
		DisplayCamel string `json:"displayName"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		out := make([]providerModelMeta, 0, len(objs))
		for _, o := range objs {
			id := firstNonEmpty(o.ID, o.ModelID, o.Model, o.Slug)
			displayRaw := firstNonEmpty(o.DisplayName, o.DisplayCamel)
			if id == "" {
				id = firstNonEmpty(o.Name)
				displayRaw = ""
			} else if displayRaw == "" {
				displayRaw = o.Name
			}
			if id == "" {
				continue
			}
			out = append(out, providerModelMeta{ID: id, Name: prettyProviderModelName(id, displayRaw)})
		}
		return out, true
	}
	var strs []string
	if json.Unmarshal(raw, &strs) == nil {
		out := make([]providerModelMeta, 0, len(strs))
		for _, id := range strs {
			out = append(out, providerModelMeta{ID: id})
		}
		return out, true
	}
	return nil, false
}

func parseModelIDArray(raw json.RawMessage) ([]string, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	// 个别网关把列表再包一层：data: {models:[…]} / data: {data:[…]}。
	if raw[0] == '{' {
		var nested struct {
			Models json.RawMessage `json:"models"`
			Data   json.RawMessage `json:"data"`
			Items  json.RawMessage `json:"items"`
		}
		if json.Unmarshal(raw, &nested) == nil {
			for _, inner := range []json.RawMessage{nested.Models, nested.Data, nested.Items} {
				if ids, ok := parseModelIDArray(inner); ok {
					return ids, true
				}
			}
		}
		return nil, false
	}
	var objs []struct {
		ID      string `json:"id"`
		ModelID string `json:"model_id"`
		Model   string `json:"model"`
		Name    string `json:"name"`
		Slug    string `json:"slug"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		ids := []string{}
		for _, o := range objs {
			id := firstNonEmpty(o.ID, o.ModelID, o.Model, o.Name, o.Slug)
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

// modelFetchSuccessEnvelopeError 识别 HTTP 200 却带错误信封的响应
// （MiniMax base_resp.status_code≠0、部分网关 200+error）。这类响应没有
// 模型列表，按普通解析只会报「格式不对」，把真实原因（鉴权/限流/余额）吞掉。
func modelFetchSuccessEnvelopeError(body []byte, key string) *modelFetchError {
	var env struct {
		Error json.RawMessage `json:"error"`
		Base  struct {
			StatusMsg  string `json:"status_msg"`
			StatusCode int    `json:"status_code"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(body, &env) != nil {
		return nil
	}
	if env.Base.StatusCode != 0 {
		up := sanitizeModelFetchUpstream(firstNonEmpty(env.Base.StatusMsg, extractJSONErrorMessage(body)), key)
		switch env.Base.StatusCode {
		case 1004, 2049: // MiniMax: 鉴权失败 / 无效 API Key
			return &modelFetchError{Code: "invalid_api_key", Message: "鉴权失败：API Key 无效、已过期或没有权限",
				HTTPStatus: 401, UpstreamMessage: up,
				NextAction: "请到厂商控制台确认 API Key 是否有效并已开通模型列表权限，重新保存 Key 后再点击获取模型"}
		case 1002: // MiniMax: 限流
			return &modelFetchError{Code: "rate_limited", Message: "厂商接口限流，请稍后重试",
				HTTPStatus: 429, UpstreamMessage: up,
				NextAction: "等待约 30-60 秒后重试；若持续限流请检查账户配额与并发"}
		}
		return &modelFetchError{Code: "upstream_error", Message: fmt.Sprintf("厂商返回错误（状态码 %d）", env.Base.StatusCode),
			HTTPStatus: 200, UpstreamMessage: up,
			NextAction: "按厂商返回信息处理（如余额/权限）后重试，或手动填写官方模型 ID"}
	}
	if len(env.Error) > 0 && string(env.Error) != "null" {
		up := sanitizeModelFetchUpstream(extractJSONErrorMessage(body), key)
		if up != "" {
			return &modelFetchError{Code: "upstream_error", Message: "厂商返回错误，未提供模型目录",
				HTTPStatus: 200, UpstreamMessage: up,
				NextAction: "检查 Base URL、API Key 与账号权限后重试，或手动填写官方模型 ID"}
		}
	}
	return nil
}

// fetchModelListDetailed 兼容旧调用：返回按 id 排序的模型 ID 列表。
func fetchModelListDetailed(ctx context.Context, client *http.Client, endpoint, key, provider string) ([]string, *modelFetchError) {
	metas, fe := fetchModelCatalogDetailed(ctx, client, endpoint, key, provider)
	if fe != nil {
		return nil, fe
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// fetchModelCatalogDetailed 执行真实 GET {base}/models（Authorization: Bearer <key>），
// 返回结构化成功列表（含 id 与可选展示全称）或结构化错误。DeepSeek/Kimi/智谱/百炼/火山/MiniMax 的
// OpenAI 兼容目录都是 data[].id 形状；同时兼容 models[] 形状与字符串数组。
func fetchModelCatalogDetailed(ctx context.Context, client *http.Client, endpoint, key, provider string) ([]providerModelMeta, *modelFetchError) {
	key = normalizeAPIKeyInput(key)
	if key == "" {
		return nil, &modelFetchError{Code: "missing_api_key", Message: "尚未配置 API Key，无法拉取模型目录",
			NextAction: "请先在厂商控制台创建 API Key 并保存（密钥仅本机加密存储，不回显）"}
	}
	if fe := apiKeyFormatError(key); fe != nil {
		return nil, fe
	}
	if client == nil {
		client = &http.Client{Timeout: modelFetchTimeout}
	} else {
		// 克隆后强制禁用自动重定向：下面的手动跟随（限 3 跳、同主机才带 Key、
		// 跨主机摘 Key、目标须 https）是唯一重定向策略，调用方 client 的默认
		// 自动跟随会绕过它。不改调用方原 client。
		clone := *client
		client = &clone
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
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
		return nil, &modelFetchError{Code: "invalid_base_url", Message: "Base URL 不合法，需为 https 的厂商接口地址（例如 …/v1、…/v1/chat/completions 或 …/v1/models）",
			NextAction: "检查 Base URL 格式，例如 https://api.deepseek.com/v1"}
	}
	newReq := func(target string, withKey bool) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "yanban-desktop")
		if withKey {
			if strings.EqualFold(provider, "anthropic") {
				// Anthropic 原生 /v1/models 用 x-api-key + anthropic-version，
				// 只发 Bearer 会被判鉴权失败。
				req.Header.Set("x-api-key", key)
				req.Header.Set("anthropic-version", "2023-06-01")
			} else {
				req.Header.Set("Authorization", "Bearer "+key)
			}
		}
		return req, nil
	}
	req, e := newReq(u, true)
	if e != nil {
		return nil, &modelFetchError{Code: "invalid_base_url", Message: "Base URL 无法构造模型目录请求", NextAction: "检查 Base URL 是否包含非法字符"}
	}
	// 手动跟随有限次重定向：不少厂商/网关把 /models 301 到最终地址，
	// 客户端默认 ErrUseLastResponse 时会把 3xx 当成莫名其妙的失败。
	// 跨主机跳转不带 Key，跳转目标仍须 https（回环 http 除外）。
	var res *http.Response
	for hop := 0; ; hop++ {
		res, e = client.Do(req)
		if e != nil || res.StatusCode < 300 || res.StatusCode >= 400 {
			break
		}
		loc := strings.TrimSpace(res.Header.Get("Location"))
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		_ = res.Body.Close()
		if loc == "" || hop >= 3 {
			return nil, &modelFetchError{Code: "upstream_redirect", Message: fmt.Sprintf("厂商接口返回重定向（HTTP %d）但无法跟随到模型目录", res.StatusCode),
				HTTPStatus: res.StatusCode, NextAction: "把 Base URL 改成厂商文档里的最终 https 地址（不要用会跳转的旧地址）后重试"}
		}
		next, perr := req.URL.Parse(loc)
		if perr != nil || next.Hostname() == "" || next.User != nil ||
			(next.Scheme != "https" && !(next.Scheme == "http" && isLoopbackHost(next.Hostname()))) {
			return nil, &modelFetchError{Code: "upstream_redirect", Message: "厂商接口重定向到了不安全的地址，已拒绝跟随",
				HTTPStatus: res.StatusCode, NextAction: "把 Base URL 改成厂商文档里的最终 https 地址后重试"}
		}
		sameHost := strings.EqualFold(next.Host, req.URL.Host)
		req, e = newReq(next.String(), sameHost)
		if e != nil {
			return nil, &modelFetchError{Code: "upstream_redirect", Message: "厂商接口重定向地址无法构造请求",
				HTTPStatus: res.StatusCode, NextAction: "把 Base URL 改成厂商文档里的最终 https 地址后重试"}
		}
		if !sameHost {
			// 跨主机不带 Key；若对方因此 401，错误里会明确是鉴权问题，
			// 而不是把密钥泄给跳转目标。
			continue
		}
	}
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
			NextAction:      "检查本机网络与代理设置，确认可访问该厂商域名后重试"}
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
	if fe := modelFetchSuccessEnvelopeError(body, key); fe != nil {
		return nil, fe
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Models json.RawMessage `json:"models"`
		Items  json.RawMessage `json:"items"`
	}
	if trimmed[0] == '[' {
		// 个别兼容网关直接返回顶层数组 [{id:…}] 或 ["id",…]。
		env.Data = json.RawMessage(body)
	} else if json.Unmarshal(body, &env) != nil {
		return nil, &modelFetchError{Code: "invalid_response", Message: "厂商返回的 JSON 无法解析为模型目录",
			HTTPStatus: 200, UpstreamMessage: sanitizeModelFetchUpstream(trimmed, key),
			NextAction: "确认 Base URL 是否正确，或改为手动填写官方模型 ID"}
	}
	rawMetas, okData := parseModelMetaArray(env.Data)
	if !okData {
		for _, raw := range []json.RawMessage{env.Models, env.Items} {
			if m, okModels := parseModelMetaArray(raw); okModels {
				rawMetas, okData = m, true
				break
			}
		}
	}
	if !okData {
		return nil, &modelFetchError{Code: "invalid_response", Message: "厂商返回 JSON 中缺少 data/models 模型列表（响应格式不符合 OpenAI 兼容协议）",
			HTTPStatus: 200, UpstreamMessage: sanitizeModelFetchUpstream(trimmed, key),
			NextAction: "确认该地址支持 GET /models；若厂商不提供目录接口，请手动填写官方模型 ID"}
	}
	seen := map[string]bool{}
	metas := make([]providerModelMeta, 0, len(rawMetas))
	for _, raw := range rawMetas {
		id := strings.TrimSpace(raw.ID)
		if id == "" || len(id) > 200 || strings.IndexFunc(id, unicode.IsControl) >= 0 || !utf8.ValidString(id) || seen[id] {
			continue
		}
		seen[id] = true
		name := prettyProviderModelName(id, raw.Name)
		metas = append(metas, providerModelMeta{ID: id, Name: name})
		if len(metas) >= 500 {
			break
		}
	}
	sort.SliceStable(metas, func(i, j int) bool { return metas[i].ID < metas[j].ID })
	if len(metas) == 0 {
		return nil, &modelFetchError{Code: "empty_models", Message: "厂商返回了空模型列表（没有可用模型）",
			HTTPStatus: 200, NextAction: "确认该 API Key 已开通模型权限，或手动填写官方模型 ID"}
	}
	return metas, nil
}

func sortStringsStable(ids []string) {
	for i := 1; i < len(ids); i++ {
		for j := i; j > 0 && ids[j] < ids[j-1]; j-- {
			ids[j], ids[j-1] = ids[j-1], ids[j]
		}
	}
}

// parseModelsEndpoint 把用户填的各种形状统一成模型目录地址：
// …/v1/chat/completions、…/v1/models、…/v1（Base URL）、根域名都认。
// 以前只认 …/chat/completions，用户按厂商文档填 Base URL 就直接报
// invalid_base_url，看起来像「输入报错」。
func parseModelsEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" || len(endpoint) > 2048 || strings.ContainsAny(endpoint, " \t\r\n") {
		return "", errors.New("empty or invalid endpoint")
	}
	u, e := url.Parse(endpoint)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("invalid endpoint")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return "", errors.New("endpoint must be https")
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/chat/completions"):
		p = strings.TrimSuffix(p, "/chat/completions") + "/models"
	case strings.HasSuffix(p, "/models"):
	default:
		p += "/models"
	}
	u.Path = p
	u.RawPath = ""
	return u.String(), nil
}

// normalizeProviderChatEndpoint 把 Base URL 形状（…/v1、…/api/v3、
// …/models、根域名）补成聊天接口地址；已经是完整自定义路径的原样保留，
// 不擅自改用户网关的非标准路径。
func normalizeProviderChatEndpoint(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	u, e := url.Parse(endpoint)
	if e != nil || u.Hostname() == "" {
		return endpoint
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/chat/completions"):
		u.Path = p
	case strings.HasSuffix(p, "/models"):
		u.Path = strings.TrimSuffix(p, "/models") + "/chat/completions"
	case p == "":
		u.Path = "/chat/completions"
	default:
		last := p[strings.LastIndex(p, "/")+1:]
		if isVersionPathSegment(last) {
			u.Path = p + "/chat/completions"
		} else {
			return endpoint
		}
	}
	u.RawPath = ""
	return u.String()
}

func isVersionPathSegment(seg string) bool {
	seg = strings.ToLower(seg)
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	rest := seg[1:]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return false
	}
	switch rest[digits:] {
	case "", "beta", "alpha":
		return true
	}
	return false
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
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
	isLoopback := isLoopbackHost(u.Hostname())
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
func (s *presetStore) handleCustomProviderFetchModels(w http.ResponseWriter, r *http.Request, id, provider, key, baseURL, protocolRaw string) {
	pid := strings.ToLower(strings.TrimSpace(firstNonEmpty(id, provider)))
	p, known := vendorPresetByID(pid)
	key = strings.TrimSpace(key)
	endpoint := ""
	providerName := pid
	var saved presetConfig
	if known {
		providerName = p.Name
		s.mu.Lock()
		all, e := s.readLocked()
		s.mu.Unlock()
		if e != nil && key == "" {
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
		if e == nil {
			saved = all[p.ID]
			if key == "" {
				key = strings.TrimSpace(saved.Key)
			}
		}
		endpoint = normalizeProviderChatEndpoint(s.presetBaseURL(p, saved))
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
	// 协议：本次显式给出优先，没给用已保存预设协议（旧配置默认 OpenAI）。
	// 非 OpenAI 按协议真拉目录，不拿 OpenAI 形状硬套。
	protocol := presetProtocol(saved)
	if strings.TrimSpace(protocolRaw) != "" {
		parsed, e := cpParseProtocol(protocolRaw)
		if e != nil {
			writeModelFetchError(w, pid, &modelFetchError{Code: "invalid_provider",
				Message:    e.Error(),
				NextAction: "在协议选项里选择一种协议后重试"}, nil)
			return
		}
		protocol = parsed
	}
	if protocol != cpOpenAIChat {
		client := &cpClient{}
		if s.fetchClient != nil {
			client.http = s.fetchClient
		}
		models, e := client.cpFetchModels(r.Context(), cpBaseURLFromEndpoint(endpoint), protocol, key)
		if e != nil {
			extra := map[string]any{}
			if known {
				extra["provider_name"] = providerName
			}
			writeModelFetchError(w, pid, &modelFetchError{Code: "upstream_error",
				Message:    e.Error(),
				NextAction: "核对 Base URL、API Key 与所选协议后重试，或点「检测协议」自动识别"}, extra)
			return
		}
		ids := make([]string, 0, len(models))
		for _, item := range models {
			ids = append(ids, item.ID)
		}
		writeModelFetchSuccess(w, pid, providerName, ids, map[string]any{
			"protocol": protocol.key(), "protocol_label": protocol.label(),
			"model_metas": cpModelsMetaJSON(models)})
		return
	}
	metas, fe := fetchModelCatalogDetailed(r.Context(), s.fetchClient, endpoint, key, pid)
	if fe != nil {
		extra := map[string]any{}
		if known {
			extra["provider_name"] = providerName
		}
		writeModelFetchError(w, pid, fe, extra)
		return
	}
	ids := make([]string, 0, len(metas))
	for _, m := range metas {
		ids = append(ids, m.ID)
	}
	writeModelFetchSuccess(w, pid, providerName, ids, map[string]any{"model_metas": providerModelMetaJSON(metas)})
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

// providerModelMetaJSON 把模型目录元数据转成前端可读的 model_metas（展示全称随 id 下发）。
func providerModelMetaJSON(metas []providerModelMeta) []map[string]any {
	out := make([]map[string]any, 0, len(metas))
	for _, m := range metas {
		item := map[string]any{"id": m.ID}
		if strings.TrimSpace(m.Name) != "" {
			item["name"] = m.Name
		}
		out = append(out, item)
	}
	return out
}

// cpModelsMetaJSON 把五协议模型结构转成同样的 model_metas（仅保留展示名，不改变既有 models 字段）。
func cpModelsMetaJSON(models []cpModel) []map[string]any {
	out := make([]map[string]any, 0, len(models))
	for _, m := range models {
		item := map[string]any{"id": m.ID}
		if name := prettyProviderModelName(m.ID, m.Name); name != "" {
			item["name"] = name
		}
		out = append(out, item)
	}
	return out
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
