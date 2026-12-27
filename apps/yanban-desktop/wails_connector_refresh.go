package main

// OAuth 令牌自动刷新（腾讯文档 / GitHub）：
//   - 已保存 refresh_token 且令牌临近过期或上游返回 401/令牌失效时，自动向既有
//     token 端点刷新一次，新 access_token（及可选新 refresh_token/过期时间）经
//     storeOAuthSecrets 原子写入 DPAPI + connectors-state.json。
//   - 每次工具调用最多刷新并重试一次，绝不死循环。
//   - 刷新失败/没有 refresh_token：返回 pending_authorization + next_step，并把
//     响应中的 connector 视图标为未授权，不假授权；所有错误脱敏（不泄漏令牌/密钥）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	connectorTokenExpiresKey = "token_expires_at_ms"
	connectorAuthSourceKey   = "auth_source"
)

func connectorInternalValueKey(k string) bool {
	return k == connectorTokenExpiresKey || k == connectorAuthSourceKey
}

func connectorInternalValueValid(k, v string) bool {
	if k == connectorAuthSourceKey {
		return v == "oauth" || v == "manual"
	}
	if k != connectorTokenExpiresKey {
		return false
	}
	if v == "" || len(v) > 20 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func connectorSupportsTokenRefresh(id string) bool {
	return id == "github" || id == "tencent-docs"
}

func connectorTokenExpiryMS(st connectorState) int64 {
	v := strings.TrimSpace(st.Values[connectorTokenExpiresKey])
	if v == "" {
		return 0
	}
	n, e := strconv.ParseInt(v, 10, 64)
	if e != nil || n < 0 {
		return 0
	}
	return n
}

func connectorErrUnauthorized(err error) bool {
	var tf *connectorToolFailure
	return errors.As(err, &tf) && tf.Unauthorized
}

func connectorRedactAll(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	return s
}

type connectorRefreshError struct {
	Reason  string
	Message string
	Next    string
}

func (e *connectorRefreshError) Error() string { return e.Message }

func connectorRefreshFail(reason, message, next string) error {
	return &connectorRefreshError{Reason: reason, Message: message, Next: next}
}

func (s *connectorStore) loadConnectorForTool(id string) (connectorDef, connectorState, map[string]string, connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, creds, e := s.readAll()
	if e != nil {
		return connectorDef{}, connectorState{}, nil, connectorView{}, e
	}
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil {
		return connectorDef{}, connectorState{}, nil, connectorView{}, lerr
	}
	if !ok {
		return connectorDef{}, connectorState{}, nil, connectorView{}, errors.New("connector not found")
	}
	st := all[id]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	credsCopy := map[string]string{}
	for k, v := range creds[id] {
		credsCopy[k] = v
	}
	return def, st, credsCopy, connectorViewOf(def, st), nil
}

func (s *connectorStore) toolPendingResponse(ctx context.Context, id, tool string, def connectorDef, st connectorState, reason, msg, next string) map[string]any {
	_ = ctx
	s.mu.Lock()
	u, state, ar, am := s.authIntent(def, st)
	if ar == "" && state != "" {
		s.recordOAuthStateLocked(state, def.ID, strings.TrimSpace(st.Values["redirect_uri"]))
	}
	s.mu.Unlock()
	if reason == "" {
		reason = ar
	}
	if reason == "" || reason == "no_oauth_flow" {
		reason = "pending_authorization"
	}
	if msg == "" {
		msg = am
	}
	view := connectorViewOf(def, st)
	if msg == "" {
		msg = view.NextStep
	}
	msg = privacyRedactForLog(msg)
	nextOut := next
	if nextOut == "" {
		nextOut = view.NextStep
	}
	nextOut = privacyRedactForLog(nextOut)
	if u != "" {
		nextOut = "打开 authorize_url 完成外部授权（OAuth 回调/Device Flow 拿到令牌后自动加密保存）；当前未授权，不会执行工具调用"
	}
	return map[string]any{
		"status": "pending_authorization", "executed": false, "authorized": false,
		"connector_id": id, "tool": tool, "reason": reason, "message": msg, "next_step": nextOut,
		"authorize_url": u, "state": state, "connector": view,
	}
}

func (s *connectorStore) pendingResultWithView(id, tool string, def connectorDef, st connectorState, reason, msg, next string, refreshAttempted bool) map[string]any {
	view := connectorViewOf(def, st)
	view.Authorized = false
	view.AuthorizationStatus = "pending_authorization"
	view.NextStep = next
	resp := map[string]any{
		"status": "pending_authorization", "executed": false, "authorized": false,
		"connector_id": id, "tool": tool, "reason": reason,
		"message": privacyRedactForLog(msg), "next_step": privacyRedactForLog(next),
		"connector": view,
	}
	if refreshAttempted {
		resp["refresh_attempted"] = true
	}
	return resp
}

func (s *connectorStore) refreshFailurePending(id, tool string, def connectorDef, st connectorState, err error) map[string]any {
	var re *connectorRefreshError
	if errors.As(err, &re) && re != nil {
		reason := re.Reason
		if reason == "" {
			reason = "token_refresh_failed"
		}
		next := re.Next
		if next == "" {
			next = "重新调用 authorize 并完成 oauth_callback 获取新令牌后再调用工具"
		}
		return s.pendingResultWithView(id, tool, def, st, reason, re.Message, next, true)
	}
	return s.pendingResultWithView(id, tool, def, st, "token_refresh_failed", "OAuth 令牌刷新失败："+err.Error(), "检查网络/代理后重试，或重新调用 authorize 并完成 oauth_callback 授权", true)
}

// refreshOAuthToken performs one refresh-token exchange against the connector's
// configured token endpoint and atomically persists new credentials via DPAPI.
func (s *connectorStore) refreshOAuthToken(ctx context.Context, id string) (connectorView, error) {
	if !connectorSupportsTokenRefresh(id) {
		return connectorView{}, connectorRefreshFail("token_refresh_unsupported", "该连接器不支持 OAuth refresh_token 刷新", "请重新配置凭据")
	}
	s.mu.Lock()
	all, creds, e := s.readAll()
	if e != nil {
		s.mu.Unlock()
		return connectorView{}, connectorRefreshFail("storage_unavailable", "连接器凭据存储不可用："+e.Error(), "检查本地凭据存储后重试")
	}
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil {
		s.mu.Unlock()
		return connectorView{}, connectorRefreshFail("storage_unavailable", "自定义连接器存储不可用："+lerr.Error(), "检查本地连接器存储后重试")
	}
	if !ok {
		s.mu.Unlock()
		return connectorView{}, connectorRefreshFail("not_found", "connector not found", "")
	}
	st := all[id]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	c := map[string]string{}
	for k, v := range creds[id] {
		c[k] = v
	}
	s.mu.Unlock()

	refreshToken := strings.TrimSpace(c["refresh_token"])
	if refreshToken == "" {
		return connectorView{}, connectorRefreshFail("reauth_required",
			"未保存 refresh_token，无法自动刷新访问令牌",
			"请重新调用 authorize 并完成 oauth_callback 重新授权后再调用工具")
	}
	var req *http.Request
	var clientSecret string
	var authAccessToken string
	redactSecrets := []string{refreshToken}
	switch id {
	case "tencent-docs":
		authAccessToken = c["access_token"]
		redactSecrets = append(redactSecrets, authAccessToken)
		clientSecret = strings.TrimSpace(c["client_secret"])
		redactSecrets = append(redactSecrets, clientSecret)
		appID := strings.TrimSpace(st.Values["app_id"])
		tokenURL := strings.TrimSpace(st.Values["token_url"])
		if appID == "" || tokenURL == "" || clientSecret == "" {
			return connectorView{}, connectorRefreshFail("missing_refresh_config",
				"腾讯文档刷新配置不完整：缺少 app_id/token_url/client_secret",
				"在连接器配置中补齐 app_id、token_url、client_secret 后重试，或重新调用 authorize 完成授权")
		}
		u, pe := url.Parse(tokenURL)
		if pe != nil || u.Host == "" {
			return connectorView{}, connectorRefreshFail("invalid_refresh_config", "腾讯文档 token_url 不合法", "检查连接器配置中的 token_url（官方 https://docs.qq.com/oauth/v2/token）")
		}
		qs := u.Query()
		qs.Set("grant_type", "refresh_token")
		qs.Set("client_id", appID)
		qs.Set("client_secret", clientSecret)
		qs.Set("refresh_token", refreshToken)
		u.RawQuery = qs.Encode()
		req, e = http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if e != nil {
			return connectorView{}, connectorRefreshFail("invalid_refresh_config", "构造腾讯文档刷新请求失败："+connectorRedactAll(e.Error(), redactSecrets...), "检查 token_url 配置")
		}
		req.Header.Set("Accept", "application/json")
	case "github":
		authAccessToken = c["token"]
		redactSecrets = append(redactSecrets, authAccessToken)
		clientID, cs, _ := s.githubClientCreds(st, c)
		clientSecret = cs
		redactSecrets = append(redactSecrets, clientSecret)
		if clientID == "" || clientSecret == "" {
			return connectorView{}, connectorRefreshFail("missing_refresh_config",
				"GitHub 刷新配置不完整：缺少 client_id/client_secret",
				"在连接器配置中补齐 OAuth Client ID/Secret，或重新授权（也可保存新的 Personal Access Token）")
		}
		form := url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "client_secret": {clientSecret}, "refresh_token": {refreshToken}}
		req, e = http.NewRequestWithContext(ctx, "POST", s.githubTokenURLValue(), strings.NewReader(form.Encode()))
		if e != nil {
			return connectorView{}, connectorRefreshFail("invalid_refresh_config", "构造 GitHub 刷新请求失败："+connectorRedactAll(e.Error(), redactSecrets...), "检查 OAuth 令牌端点配置")
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	default:
		return connectorView{}, connectorRefreshFail("token_refresh_unsupported", "该连接器不支持 OAuth refresh_token 刷新", "请重新配置凭据")
	}
	req.Header.Set("User-Agent", "yanban-desktop")
	startedAt := time.Now()
	ledgerDir := ""
	if strings.TrimSpace(s.path) != "" {
		ledgerDir = filepath.Dir(s.path)
	}
	recordRefresh := func(success bool, code, msg string) {
		status, final := "failed", "failed"
		if success {
			status, final = "success", "success"
		}
		callLedgerRecord(ledgerDir, "oauth_refresh", "oauth", id, "oauth_refresh", "token_refresh",
			status, final, code, msg, startedAt, time.Now(), success, true, 1)
	}
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		msg := "OAuth 令牌刷新网络失败：" + connectorRedactAll(e.Error(), redactSecrets...)
		recordRefresh(false, "token_refresh_failed", msg)
		return connectorView{}, connectorRefreshFail("token_refresh_failed", msg,
			"检查网络/代理后重试，或重新调用 authorize 并完成 oauth_callback 重新授权")
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if e != nil {
		msg := "读取 OAuth 令牌刷新响应失败：" + connectorRedactAll(e.Error(), redactSecrets...)
		recordRefresh(false, "token_refresh_failed", msg)
		return connectorView{}, connectorRefreshFail("token_refresh_failed", msg,
			"稍后重试，或重新调用 authorize 并完成 oauth_callback 重新授权")
	}
	text := connectorRedactAll(string(body), redactSecrets...)
	var out struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		UserID           string `json:"user_id"`
		OpenID           string `json:"open_id"`
		Error            string `json:"error"`
		ErrorCode        any    `json:"error_code"`
		ErrorDescription string `json:"error_description"`
		Message          string `json:"message"`
	}
	parseOK := json.Unmarshal(body, &out) == nil
	msg := out.ErrorDescription
	if msg == "" {
		msg = out.Error
	}
	if msg == "" {
		msg = out.Message
	}
	if msg == "" && out.ErrorCode != nil {
		msg = fmt.Sprint(out.ErrorCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !parseOK || msg != "" || strings.TrimSpace(out.AccessToken) == "" {
		if msg == "" && !parseOK {
			msg = connectorTruncate(text, 200)
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d 未返回 access_token", resp.StatusCode)
		}
		failMsg := "OAuth 令牌刷新失败（HTTP " + strconv.Itoa(resp.StatusCode) + "）：" + connectorRedactAll(connectorTruncate(msg, 200), redactSecrets...)
		recordRefresh(false, "token_refresh_failed", failMsg)
		return connectorView{}, connectorRefreshFail("token_refresh_failed", failMsg,
			"refresh_token 可能已失效或被撤销：请重新调用 authorize 并完成 oauth_callback 重新授权后再调用工具")
	}
	secrets := map[string]string{}
	if id == "github" {
		secrets["token"] = out.AccessToken
	} else {
		secrets["access_token"] = out.AccessToken
	}
	if strings.TrimSpace(out.RefreshToken) != "" {
		secrets["refresh_token"] = out.RefreshToken
	}
	values := map[string]string{}
	if out.ExpiresIn > 0 {
		values[connectorTokenExpiresKey] = strconv.FormatInt(s.clock().UnixMilli()+int64(out.ExpiresIn)*1000, 10)
	} else {
		values[connectorTokenExpiresKey] = ""
	}
	values[connectorAuthSourceKey] = "oauth"
	if id == "tencent-docs" {
		openID := strings.TrimSpace(out.UserID)
		if openID == "" {
			openID = strings.TrimSpace(out.OpenID)
		}
		if openID != "" {
			values["open_id"] = openID
		}
	}
	view, e := s.storeOAuthSecrets(id, secrets, values)
	if e != nil {
		msg := "OAuth 令牌刷新成功但凭据保存失败：" + connectorRedactAll(e.Error(), append(redactSecrets, out.AccessToken)...)
		recordRefresh(false, "save_failed", msg)
		return connectorView{}, connectorRefreshFail("save_failed", msg,
			"检查本地凭据存储权限后重试，或重新授权")
	}
	_ = def
	recordRefresh(true, "", "")
	return view, nil
}
