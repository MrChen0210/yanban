package main

// Magpie 真读模型：照 Alma 的接法——Magpie 是一个 OpenAI 兼容提供方，
// 网关在 http://127.0.0.1:3425/v1（Alma 预设 baseURL 即此，见
// magpie-src internal/agent/alma.go 的 almaPresetID 说明），模型目录走
// GET /v1/models，Bearer 密钥鉴权。研伴不写假预览：通则报 available
// 加真实模型列表，不通则 unavailable 加人话原因，模型列表为空。
//
// 配置：请求体 endpoint/key 优先，其次环境变量
// YANBAN_MAGPIE_ENDPOINT / YANBAN_MAGPIE_KEY，最后默认本机网关与
// 密钥 "magpie"。远程地址必须 HTTPS（密钥不明文出网），本机回环可用
// http，与额度读取（wails_magpie_quota.go）同一条规矩。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	magpieDefaultEndpoint = "http://127.0.0.1:3425"
	magpieDefaultKey      = "magpie"
	magpieModelsTimeout   = 5 * time.Second
	magpieModelsCapBytes  = 4 << 20
	magpieModelsMax       = 2000
)

// magpieModelsEntry 是 /v1/models 一行映射到研伴模型行后的形状，字段与
// ui/models-ui.js 的 provider.models / Magpie 预览期望一致。
type magpieModelsEntry struct {
	ID                      string   `json:"id"`
	Name                    string   `json:"name"`
	DisplayName             string   `json:"display_name"`
	Provider                string   `json:"provider"`
	ChannelID               string   `json:"channel_id"`
	ThinkingLevels          []string `json:"thinking_levels"`
	Efforts                 []string `json:"efforts"`
	DefaultImport           bool     `json:"default_import"`
	AccountLabel            string   `json:"account_label,omitempty"`
	ContextWindow           int64    `json:"context_window,omitempty"`
	MaxInputTokens          int64    `json:"max_input_tokens,omitempty"`
	MaxOutputTokens         int64    `json:"max_output_tokens,omitempty"`
	SupportedContextWindows []int64  `json:"supported_context_windows,omitempty"`
	// Codex Fast 加速：上游 service_tiers / additional_speed_tiers 原样透传给设置页与模型选择器。
	ServiceTiers         []serviceTierMeta `json:"service_tiers,omitempty"`
	AdditionalSpeedTiers []string          `json:"additional_speed_tiers,omitempty"`
}

// magpieModelsResult 永远可序列化返回前端：失败也带 status/message，
// 前端据此显示 unavailable 与原因，不靠 HTTP 错误码猜。
type magpieModelsResult struct {
	Found         bool                `json:"found"`
	Available     bool                `json:"available"`
	Status        string              `json:"status"` // available | unavailable
	BaseURL       string              `json:"base_url"`
	Endpoint      string              `json:"endpoint"`
	Models        []magpieModelsEntry `json:"models"`
	ImportedCount int                 `json:"imported_count"`
	Accounts      []any               `json:"accounts"`
	Message       string              `json:"message"`
	Detail        string              `json:"detail"`
}

func magpieUnavailable(base, message string) magpieModelsResult {
	return magpieModelsResult{
		Status: "unavailable", BaseURL: base, Endpoint: base,
		Models: []magpieModelsEntry{}, Accounts: []any{},
		Message: message, Detail: message,
	}
}

// magpieResolveConfig 合并请求配置、环境变量与默认值。key 为空视为
// 用默认密钥（Alma 预设同样带固定密钥，本机网关默认接受）。
func magpieResolveConfig(endpoint, key string) (string, string) {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = os.Getenv("YANBAN_MAGPIE_ENDPOINT")
	}
	if strings.TrimSpace(endpoint) == "" {
		endpoint = magpieDefaultEndpoint
	}
	if strings.TrimSpace(key) == "" {
		key = os.Getenv("YANBAN_MAGPIE_KEY")
	}
	if strings.TrimSpace(key) == "" {
		key = magpieDefaultKey
	}
	return strings.TrimSpace(endpoint), strings.TrimSpace(key)
}

// magpieNormalizeEndpoint 把用户写的各种地址归一成网关根地址：
// 裸 host:port、…/v1、…/v1/models、…/v1/chat/completions 都认
// （照 magpie 远程网关 magpieRoot 的收法）。返回人话错误说明。
func magpieNormalizeEndpoint(raw string) (string, string) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		s = magpieDefaultEndpoint
	}
	if !strings.Contains(s, "://") {
		host := s
		if i := strings.Index(host, "/"); i >= 0 {
			host = host[:i]
		}
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if magpieIsLoopback(host) {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", "Magpie 地址看不懂，请填网关地址，例如 http://127.0.0.1:3425 或 https://你的域名"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "Magpie 地址请用 http（仅本机）或 https 开头，例如 http://127.0.0.1:3425"
	}
	if u.Scheme == "http" && !magpieIsLoopback(u.Hostname()) {
		return "", "远程 Magpie 请用 HTTPS 地址（密钥不能明文发送）；本机 Magpie 用 http://127.0.0.1:3425"
	}
	path := strings.TrimRight(u.Path, "/")
	for _, suf := range []string{"/v1/models", "/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1"} {
		if strings.HasSuffix(path, suf) {
			path = strings.TrimSuffix(path, suf)
			break
		}
	}
	u.Path = strings.TrimRight(path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), ""
}

func magpieIsLoopback(host string) bool {
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func magpieModelsClient(base string) *http.Client {
	c := &http.Client{
		Timeout:       magpieModelsTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if strings.HasPrefix(base, "http://") {
		direct := http.DefaultTransport.(*http.Transport).Clone()
		direct.Proxy = nil
		direct.DialContext = (&net.Dialer{Timeout: 2 * time.Second}).DialContext
		c.Transport = direct
	}
	return c
}

// magpieFetchModels 真读网关 /v1/models。任何失败都返回
// unavailable + 人话原因 + 空模型列表，绝不填假模型。
func magpieFetchModels(ctx context.Context, endpoint, key string) magpieModelsResult {
	endpoint, key = magpieResolveConfig(endpoint, key)
	base, problem := magpieNormalizeEndpoint(endpoint)
	if problem != "" {
		return magpieUnavailable(endpoint, problem)
	}
	if strings.ContainsAny(key, "\r\n") {
		return magpieUnavailable(base, "Magpie 密钥里有非法字符，请重新填写")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return magpieUnavailable(base, "Magpie 地址看不懂，请填网关地址，例如 http://127.0.0.1:3425")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := magpieModelsClient(base).Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			return magpieUnavailable(base, "连接 Magpie 超时（"+base+"）：请确认 Magpie 已启动、地址无误后重新检测")
		}
		return magpieUnavailable(base, "连不上 Magpie（"+base+"）：请确认 Magpie 已启动，或改对地址后重新检测")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return magpieUnavailable(base, "Magpie 拒绝了密钥：请检查 API Key 是否正确（本机默认密钥为 magpie）")
	case res.StatusCode == http.StatusNotFound:
		return magpieUnavailable(base, "地址通了但没有模型列表接口：请确认这是 Magpie 网关地址（本机默认 http://127.0.0.1:3425）")
	case res.StatusCode != http.StatusOK:
		return magpieUnavailable(base, "Magpie 返回 HTTP "+res.Status+"，暂时读不到模型，请稍后重新检测")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, magpieModelsCapBytes+1))
	if err != nil || len(body) > magpieModelsCapBytes {
		return magpieUnavailable(base, "Magpie 返回的模型列表太大或读不完，请确认地址指向 Magpie 网关")
	}
	models, ok := magpieParseModels(body)
	if !ok {
		return magpieUnavailable(base, "Magpie 返回的模型列表看不懂：请确认地址指向 Magpie 网关（本机默认 http://127.0.0.1:3425）")
	}
	if len(models) == 0 {
		return magpieUnavailable(base, "已连通 Magpie（"+base+"），但它还没有可用模型：先在 Magpie 里登录订阅账号，再重新检测")
	}
	msg := "已连通 Magpie（" + base + "），真实模型 " + strconv.Itoa(len(models)) + " 个"
	return magpieModelsResult{
		Found: true, Available: true, Status: "available",
		BaseURL: base, Endpoint: base, Models: models,
		ImportedCount: len(models), Accounts: []any{},
		Message: msg, Detail: msg,
	}
}

// magpieParseModels 解析 OpenAI 兼容模型列表：{"data":[{id,
// display_name, owned_by, reasoning_levels /
// supported_reasoning_levels:[{effort}], context_window,
// max_output_tokens}]}（Magpie 网关 modelObject 的形状）。
// 也容忍顶层数组。按 id 去重，空 id 跳过。
func magpieParseModels(body []byte) ([]magpieModelsEntry, bool) {
	type rawModel struct {
		ID                      string   `json:"id"`
		Name                    string   `json:"name"`
		DisplayName             string   `json:"display_name"`
		OwnedBy                 string   `json:"owned_by"`
		Provider                string   `json:"provider"`
		ReasoningLevels         []string `json:"reasoning_levels"`
		SupportedReasoningLevel []struct {
			Effort string `json:"effort"`
		} `json:"supported_reasoning_levels"`
		ContextWindow           int64   `json:"context_window"`
		ContextLength           int64   `json:"context_length"`
		MaxInputTokens          int64   `json:"max_input_tokens"`
		MaxOutputTokens         int64   `json:"max_output_tokens"`
		SupportedContextWindows []int64 `json:"supported_context_windows"`
		SupportedContextCamel   []int64 `json:"supportedContextWindows"`
		ContextWindows          []int64 `json:"context_windows"`
		ServiceTiers            []serviceTierMeta `json:"service_tiers"`
		AdditionalSpeedTiers    []string          `json:"additional_speed_tiers"`
	}
	var rows []rawModel
	var wrapped struct {
		Data []rawModel `json:"data"`
	}
	if json.Unmarshal(body, &wrapped) == nil && wrapped.Data != nil {
		rows = wrapped.Data
	} else if json.Unmarshal(body, &rows) != nil || rows == nil {
		return nil, false
	}
	models := []magpieModelsEntry{}
	seen := map[string]bool{}
	for _, r := range rows {
		id := strings.TrimSpace(r.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(r.DisplayName)
		if name == "" {
			name = strings.TrimSpace(r.Name)
		}
		if name == "" {
			name = id
		}
		provider := strings.TrimSpace(r.OwnedBy)
		if provider == "" {
			provider = strings.TrimSpace(r.Provider)
		}
		if provider == "" {
			if i := strings.Index(id, "/"); i > 0 {
				provider = id[:i]
			} else {
				provider = "Magpie"
			}
		}
		levels := []string{}
		for _, l := range r.ReasoningLevels {
			if l = strings.TrimSpace(l); l != "" {
				levels = append(levels, l)
			}
		}
		if len(levels) == 0 {
			for _, l := range r.SupportedReasoningLevel {
				if e := strings.TrimSpace(l.Effort); e != "" {
					levels = append(levels, e)
				}
			}
		}
		ctxWin := r.ContextWindow
		if ctxWin == 0 {
			ctxWin = r.ContextLength
		}
		maxIn := r.MaxInputTokens
		if ctxWin == 0 {
			ctxWin = maxIn
		}
		if maxIn == 0 {
			maxIn = ctxWin
		}
		tiersRaw := r.SupportedContextWindows
		if len(tiersRaw) == 0 {
			tiersRaw = r.SupportedContextCamel
		}
		if len(tiersRaw) == 0 {
			tiersRaw = r.ContextWindows
		}
		models = append(models, magpieModelsEntry{
			ID: id, Name: name, DisplayName: name, Provider: provider,
			ChannelID: "magpie", ThinkingLevels: levels, Efforts: levels, DefaultImport: true,
			ContextWindow: ctxWin, MaxInputTokens: maxIn, MaxOutputTokens: r.MaxOutputTokens,
			SupportedContextWindows: normalizeSupportedContextWindows(tiersRaw),
			ServiceTiers:            normalizeServiceTierMetas(r.ServiceTiers),
			AdditionalSpeedTiers:    normalizeStringList(r.AdditionalSpeedTiers),
		})
		if len(models) >= magpieModelsMax {
			break
		}
	}
	return models, true
}

// magpieModelsHandler 服务 POST /migration/magpie-models：
// {mode:"local"|"remote", endpoint, key}，mode=local 时忽略 endpoint
// 用默认本机网关（endpoint 显式给出时以它为准，方便改端口）。
// 检测结果一律 200 返回，失败在 status/message 里说人话。
func magpieModelsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Mode     string `json:"mode"`
		Endpoint string `json:"endpoint"`
		Addr     string `json:"addr"`
		Key      string `json:"key"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&input); err != nil && !errors.Is(err, io.EOF) {
			emitChat(w, magpieUnavailable("", "Magpie 配置看不懂，请重新填写地址与密钥"))
			return
		}
	}
	endpoint := strings.TrimSpace(input.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(input.Addr)
	}
	if input.Mode == "local" && endpoint == "" {
		endpoint = magpieDefaultEndpoint
	}
	if len(endpoint) > 2048 || len(input.Key) > 4096 {
		emitChat(w, magpieUnavailable(endpoint, "Magpie 地址或密钥太长，请重新填写"))
		return
	}
	emitChat(w, magpieFetchModels(r.Context(), endpoint, input.Key))
}
