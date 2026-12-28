package main

// BATCH13: 自定义连接器（connector_create）：名称/URL/密钥落盘。
//   - 定义（名称/URL/方法/鉴权头）存 custom-connectors.json（原子写、不含任何密钥）；
//   - 密钥 api_key 仅存 connector-credentials.dpapi（系统凭据库/DPAPI 加密），状态里只有 set+掩码；
//   - 列表可启用/停用/配置/删除；调用走真实 HTTP(S)（mock TLS 上游测试协议），无密钥返回 pending_authorization。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type customConnectorRecord struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
	Method      string `json:"method,omitempty"`
	AuthHeader  string `json:"auth_header,omitempty"`
	AuthPrefix  string `json:"auth_prefix,omitempty"`
	CreatedAtMS int64  `json:"created_at_ms"`
}

func (s *connectorStore) customPath() string {
	if strings.TrimSpace(s.path) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.path), "custom-connectors.json")
}

func (s *connectorStore) readCustomRecords() ([]customConnectorRecord, error) {
	p := s.customPath()
	if p == "" {
		return []customConnectorRecord{}, nil
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return []customConnectorRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 512*1024 {
		return nil, errors.New("custom connector storage is too large")
	}
	var rows []customConnectorRecord
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
		return nil, errors.New("custom connector storage is corrupted")
	}
	if len(rows) > 64 {
		return nil, errors.New("too many custom connectors")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if !strings.HasPrefix(r.ID, "custom-") || !roomID.MatchString(r.ID) || seen[r.ID] || strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.URL) == "" {
			return nil, errors.New("invalid custom connector storage")
		}
		seen[r.ID] = true
	}
	return rows, nil
}

func (s *connectorStore) writeCustomRecords(rows []customConnectorRecord) error {
	p := s.customPath()
	if p == "" {
		return errors.New("connector storage unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	return durableAtomicWrite(p, raw, 0600)
}

func customConnectorDef(rec customConnectorRecord) connectorDef {
	method := strings.ToUpper(strings.TrimSpace(rec.Method))
	if method == "" {
		method = http.MethodGet
	}
	header := strings.TrimSpace(rec.AuthHeader)
	if header == "" {
		header = "Authorization"
	}
	return connectorDef{
		ID: rec.ID, Name: rec.Name, Description: rec.Description, AuthType: "custom-http", Availability: "available",
		Custom: true, URL: rec.URL, Method: method, AuthHeader: header, AuthPrefix: rec.AuthPrefix,
		Fields: []connectorField{
			{Key: "endpoint", Label: "请求地址 URL", Type: "url", Required: true, Help: "自定义连接器基地址（可在此覆盖创建时的 URL；仅支持 http/https）"},
			{Key: "api_key", Label: "API Key / 访问密钥", Type: "password", Secret: true, Help: "只通过系统凭据库（DPAPI）加密保存，明文不落盘不回显；未保存时调用返回 pending_authorization"},
		},
	}
}

// connectorDefByID 统一查内置/自定义连接器定义。自定义存储损坏时返回错误而非当作不存在。
func (s *connectorStore) connectorDefByID(id string) (connectorDef, bool, error) {
	if def, ok := connectorByID(id); ok {
		return def, true, nil
	}
	if !strings.HasPrefix(id, "custom-") {
		return connectorDef{}, false, nil
	}
	rows, err := s.readCustomRecords()
	if err != nil {
		return connectorDef{}, false, err
	}
	for _, r := range rows {
		if r.ID == id {
			return customConnectorDef(r), true, nil
		}
	}
	return connectorDef{}, false, nil
}

func (s *connectorStore) customDefs() ([]connectorDef, error) {
	rows, err := s.readCustomRecords()
	if err != nil {
		return nil, err
	}
	out := make([]connectorDef, 0, len(rows))
	for _, r := range rows {
		out = append(out, customConnectorDef(r))
	}
	return out, nil
}

func customConnectorTools() []connectorToolInfo {
	return []connectorToolInfo{
		{Name: "http_request", Description: "向自定义连接器 URL 发起真实 HTTP(S) 请求（鉴权密钥自动放入配置的请求头）", Params: []string{"method", "path", "query", "headers", "body"}},
	}
}

func validCustomConnectorURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", errors.New("URL 不合法：仅支持 http/https，且不能包含用户名密码")
	}
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// createCustomConnector 创建自定义连接器并持久化（元数据 + DPAPI 密钥），返回视图（密钥只回掩码）。
func (s *connectorStore) createCustomConnector(name, rawURL, desc, apiKey, authHeader, authPrefix, method string) (connectorView, customConnectorRecord, error) {
	var rec customConnectorRecord
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	desc = strings.TrimSpace(desc)
	if name == "" || utf8.RuneCountInString(name) > 60 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return connectorView{}, rec, errors.New("name 必填，且不能超过 60 字或包含控制字符")
	}
	if len(desc) > 500 {
		desc = string([]rune(desc)[:500])
	}
	base, err := validCustomConnectorURL(rawURL)
	if err != nil {
		return connectorView{}, rec, err
	}
	apiKey = strings.TrimSpace(apiKey)
	if len(apiKey) > 4096 || strings.IndexFunc(apiKey, unicode.IsControl) >= 0 {
		return connectorView{}, rec, errors.New("api_key 不合法（最长 4096 字符，不能包含换行/控制字符）")
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return connectorView{}, rec, errors.New("method 仅支持 GET/POST/PUT/PATCH/DELETE")
	}
	authHeader = strings.TrimSpace(authHeader)
	if authHeader == "" {
		authHeader = "Authorization"
	}
	if strings.ContainsAny(authHeader, "\r\n:") || authHeader == "" {
		return connectorView{}, rec, errors.New("auth_header 不合法")
	}
	if strings.ContainsAny(authPrefix, "\r\n") {
		return connectorView{}, rec, errors.New("auth_prefix 不合法")
	}
	if authHeader == "Authorization" && strings.TrimSpace(authPrefix) == "" && !strings.Contains(authPrefix, " ") {
		authPrefix = "Bearer "
	}
	// AgentShield 保存前扫描（Rust connector_store::save 同口径）：只扫
	// 定义面（名称/URL/鉴权头），api_key 本身不进扫描文本；block 拒绝保存。
	shield := agentShieldScanConnectorConfig(agentShieldConnectorConfig{
		Name: name, Transport: "http", URL: base,
		Args: []string{method, authHeader, authPrefix, desc},
	})
	if err := agentShieldBlockError(shield); err != nil {
		return connectorView{}, rec, err
	}
	rows, err := s.readCustomRecords()
	if err != nil {
		return connectorView{}, rec, err
	}
	for _, r := range rows {
		if strings.EqualFold(r.Name, name) {
			return connectorView{}, rec, errors.New("已存在同名自定义连接器：" + name)
		}
	}
	for _, b := range builtinConnectors {
		if strings.EqualFold(b.Name, name) {
			return connectorView{}, rec, errors.New("名称与内置连接器冲突：" + name)
		}
	}
	rec = customConnectorRecord{
		ID: "custom-" + randomHexBytes(8), Name: name, Description: desc, URL: base,
		Method: method, AuthHeader: authHeader, AuthPrefix: authPrefix, CreatedAtMS: s.clock().UnixMilli(),
	}
	all, creds, err := s.readAll()
	if err != nil {
		return connectorView{}, rec, err
	}
	oldCreds := cloneConnectorCreds(creds)
	def := customConnectorDef(rec)
	st := connectorState{Enabled: true, Values: map[string]string{"endpoint": base}, Secrets: map[string]connectorSecretState{}}
	if apiKey != "" {
		if creds[rec.ID] == nil {
			creds[rec.ID] = map[string]string{}
		}
		creds[rec.ID]["api_key"] = apiKey
		st.Secrets["api_key"] = connectorSecretState{Set: true, Mask: secretMask(apiKey)}
	}
	// 先保存凭据与状态，再写定义；任一步失败回滚，避免出现半成品。
	all[rec.ID] = st
	if err := s.persistConfigLocked(all, creds, oldCreds); err != nil {
		delete(all, rec.ID)
		return connectorView{}, rec, err
	}
	if err := s.writeCustomRecords(append(rows, rec)); err != nil {
		delete(all, rec.ID)
		delete(creds, rec.ID)
		_ = s.persistConfigLocked(all, creds, oldCreds)
		return connectorView{}, customConnectorRecord{}, err
	}
	return connectorViewOf(def, st), rec, nil
}

// removeCustomRecordsLocked 删除自定义定义记录；调用方需持 s.mu。
func (s *connectorStore) removeCustomRecordsLocked(id string) error {
	rows, err := s.readCustomRecords()
	if err != nil {
		return err
	}
	kept := make([]customConnectorRecord, 0, len(rows))
	found := false
	for _, r := range rows {
		if r.ID == id {
			found = true
			continue
		}
		kept = append(kept, r)
	}
	if !found {
		return errors.New("connector not found")
	}
	return s.writeCustomRecords(kept)
}

// deleteCustomConnector 删除自定义定义 + 状态 + DPAPI 凭据，返回剩余视图。
func (s *connectorStore) deleteCustomConnector(id string) ([]connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.removeCustomRecordsLocked(id); err != nil {
		return nil, err
	}
	all, creds, err := s.readAll()
	if err != nil {
		return nil, err
	}
	oldCreds := cloneConnectorCreds(creds)
	delete(all, id)
	delete(creds, id)
	if err := s.persistConfigLocked(all, creds, oldCreds); err != nil {
		return nil, err
	}
	return s.views(all), nil
}

// callCustomConnectorTool 发起真实 HTTP(S) 调用；密钥只放在配置的鉴权头，不进入日志/错误文本。
func (s *connectorStore) callCustomConnectorTool(ctx context.Context, def connectorDef, st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	if tool != "http_request" && tool != "request" {
		return nil, connectorToolFail("unsupported_tool", fmt.Sprintf("自定义连接器 %s 只支持工具 http_request", def.ID), "调用 tool=http_request，参数 method/path/query/headers/body")
	}
	apiKey := strings.TrimSpace(creds["api_key"])
	if apiKey == "" {
		return nil, connectorToolFail("pending_authorization", "自定义连接器缺少 API Key，未发起上游请求", "调用 save_connector 保存 values.api_key（DPAPI 加密）或重新 connector_create 传入 api_key")
	}
	base := strings.TrimSpace(def.URL)
	if v := strings.TrimSpace(st.Values["endpoint"]); v != "" {
		base = v
	}
	baseURL, err := url.Parse(base)
	if err != nil || (baseURL.Scheme != "https" && baseURL.Scheme != "http") || baseURL.Host == "" {
		return nil, connectorToolFail("invalid_config", "自定义连接器 URL 不合法", "重新保存连接器配置的 endpoint（http/https）")
	}
	method := strings.ToUpper(strings.TrimSpace(fmt.Sprint(args["method"])))
	if method == "" || method == "<nil>" {
		method = def.Method
		if method == "" {
			method = http.MethodGet
		}
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, connectorToolFail("invalid_args", "method 仅支持 GET/POST/PUT/PATCH/DELETE", "检查 args.method")
	}
	target := *baseURL
	if pathRaw, ok := args["path"]; ok && pathRaw != nil {
		pathStr := strings.TrimSpace(fmt.Sprint(pathRaw))
		if strings.Contains(pathStr, "://") || strings.HasPrefix(pathStr, "//") {
			return nil, connectorToolFail("invalid_args", "path 必须是相对基地址的路径，不能传绝对 URL", "path 示例：/v1/items")
		}
		pathStr = strings.TrimLeft(pathStr, "/")
		if strings.Contains(pathStr, "..") || strings.ContainsAny(pathStr, "\\\r\n") {
			return nil, connectorToolFail("invalid_args", "path 不合法", "path 不能包含 ..、反斜杠或换行")
		}
		if pathStr != "" {
			target.Path = strings.TrimRight(target.Path, "/") + "/" + pathStr
		}
	}
	if qRaw, ok := args["query"]; ok && qRaw != nil {
		q := target.Query()
		switch qv := qRaw.(type) {
		case string:
			vals, err := url.ParseQuery(qv)
			if err != nil {
				return nil, connectorToolFail("invalid_args", "query 字符串不合法", "使用 a=1&b=2 或 JSON 对象")
			}
			for k, vs := range vals {
				for _, v := range vs {
					q.Add(k, v)
				}
			}
		case map[string]any:
			for k, v := range qv {
				q.Set(k, fmt.Sprint(v))
			}
		default:
			return nil, connectorToolFail("invalid_args", "query 必须是对象或查询字符串", "query 示例：{\"q\":\"test\"}")
		}
		target.RawQuery = q.Encode()
	}
	var bodyReader io.Reader
	hasBody := false
	if bRaw, ok := args["body"]; ok && bRaw != nil {
		hasBody = true
		switch bv := bRaw.(type) {
		case string:
			bodyReader = strings.NewReader(bv)
		default:
			enc, err := json.Marshal(bv)
			if err != nil {
				return nil, connectorToolFail("invalid_args", "body 无法序列化", "传入字符串或 JSON 对象")
			}
			bodyReader = bytes.NewReader(enc)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bodyReader)
	if err != nil {
		return nil, connectorToolFail("invalid_args", "无法构造上游请求："+err.Error(), "检查 URL/path/query")
	}
	authHeader := strings.TrimSpace(def.AuthHeader)
	if authHeader == "" {
		authHeader = "Authorization"
	}
	req.Header.Set(authHeader, def.AuthPrefix+apiKey)
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if hRaw, ok := args["headers"]; ok && hRaw != nil {
		switch hv := hRaw.(type) {
		case map[string]any:
			if len(hv) > 32 {
				return nil, connectorToolFail("invalid_args", "headers 最多 32 个", "减少自定义请求头")
			}
			for k, v := range hv {
				k = strings.TrimSpace(k)
				if k == "" || strings.ContainsAny(k, "\r\n:") || strings.EqualFold(k, "host") || strings.EqualFold(k, "content-length") || strings.EqualFold(k, authHeader) {
					return nil, connectorToolFail("invalid_args", "headers 包含不允许覆盖的请求头", "不要设置 Host/Content-Length/鉴权头")
				}
				val := fmt.Sprint(v)
				if strings.ContainsAny(val, "\r\n") {
					return nil, connectorToolFail("invalid_args", "headers 值不能包含换行", "检查 headers")
				}
				req.Header.Set(k, val)
			}
		default:
			return nil, connectorToolFail("invalid_args", "headers 必须是对象", "headers 示例：{\"X-Trace\":\"1\"}")
		}
	}
	resp, err := s.httpClientValue().Do(req)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &connectorToolFailure{Reason: "timeout", Message: "上游请求超时", Next: "稍后重试或检查上游可用性"}
		}
		if ctx.Err() != nil {
			return nil, &connectorToolFailure{Reason: "canceled", Message: "上游请求已取消", Next: "重新发起调用"}
		}
		return nil, &connectorToolFailure{Reason: "network_error", Message: "访问上游失败：" + err.Error(), Next: "检查网络与 URL 是否可达"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		body, _, _ := connectorReadLimited(resp.Body, 2048)
		msg := "上游返回" + fmt.Sprintf(" HTTP %d", resp.StatusCode)
		if len(body) > 0 {
			msg += "：" + strings.TrimSpace(string(body))
		}
		return nil, &connectorToolFailure{Reason: "unauthorized", Message: msg, Next: "检查 API Key 是否有效/是否有权限；必要时通过 save_connector 更新密钥", HTTPStatus: resp.StatusCode, Unauthorized: true}
	}
	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "")) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
		return nil, connectorRateLimitFailure(resp.StatusCode, resp.Header, s.clock(), "rate_limited", "自定义连接器", "", "按 retry_after_seconds 等待后重试")
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
		return nil, connectorUpstreamBusyFailure(resp.StatusCode, resp.Header, s.clock(), "upstream_busy", fmt.Sprintf("上游暂不可用（HTTP %d）", resp.StatusCode), "稍后重试")
	}
	body, truncated, readErr := connectorReadLimited(resp.Body, s.responseLimitValue())
	if readErr != nil {
		return nil, &connectorToolFailure{Reason: "upstream_read_failed", Message: "读取上游响应失败：" + readErr.Error(), Next: "稍后重试"}
	}
	if resp.StatusCode >= 400 {
		return nil, &connectorToolFailure{Reason: "upstream_error", Message: fmt.Sprintf("上游返回 HTTP %d：%s", resp.StatusCode, privacyTruncateString(strings.TrimSpace(string(body)), 300)), Next: "检查请求参数与上游服务状态", HTTPStatus: resp.StatusCode}
	}
	var parsed any
	bodyText := strings.TrimSpace(string(body))
	if bodyText != "" && json.Unmarshal(body, &parsed) != nil {
		if rs := []rune(string(body)); len(rs) > 20000 {
			parsed = string(rs[:20000]) + "…"
		} else {
			parsed = string(body)
		}
	}
	if parsed == nil {
		parsed = ""
	}
	out := map[string]any{"status_code": resp.StatusCode, "body": parsed}
	if truncated {
		out["response_truncated"] = true
		out["response_limit_bytes"] = s.responseLimitValue()
	}
	return out, nil
}

func privacyTruncateString(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

// sortedCustomConnectorIDs 只用于稳定日志/验收输出。
func (s *connectorStore) sortedCustomConnectorIDs() []string {
	rows, err := s.readCustomRecords()
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	return ids
}
