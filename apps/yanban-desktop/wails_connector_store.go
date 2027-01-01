package main

// 连接器真实调用通道：密钥用 Windows DPAPI 加密落盘（掩码只用于展示），
// 已配置且有真实凭据的连接器走真实网络调用；无凭据/未授权保持 pending_authorization。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type connectorToolInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Params      []string `json:"params,omitempty"`
}

var connectorToolCatalog = map[string][]connectorToolInfo{
	"github": {
		{Name: "get_user", Description: "获取当前 Token 对应的 GitHub 用户（GET /user）"},
		{Name: "list_repos", Description: "列出当前用户的仓库（GET /user/repos）", Params: []string{"per_page", "page"}},
		{Name: "get_repo", Description: "查看指定仓库（GET /repos/{owner}/{repo}）", Params: []string{"owner", "repo"}},
		{Name: "list_issues", Description: "列出指定仓库的 Issue（GET /repos/{owner}/{repo}/issues）", Params: []string{"owner", "repo", "state", "per_page", "page"}},
	},
	"qq-mail": {
		{Name: "send_email", Description: "通过配置的 SMTP（默认 smtp.qq.com:465 TLS）真实发送邮件", Params: []string{"to", "subject", "body"}},
		{Name: "list_emails", Description: "通过 IMAP 真实读取收件箱列表（支持分页、关键词过滤与 mailbox 指定文件夹）", Params: []string{"limit", "offset", "keyword", "mailbox"}},
		{Name: "read_email", Description: "通过 IMAP 按 uid 读取邮件完整正文并标记已读", Params: []string{"uid", "id", "mailbox"}},
		{Name: "check_connection", Description: "通过配置的 IMAP（默认 imap.qq.com:993 TLS）真实登录并读取 INBOX 邮件数", Params: []string{"mailbox"}},
	},
	"tencent-ses": {
		{Name: "send_email", Description: "通过腾讯云 SES 发送验证码/邮件（发信人 noreply@mail.hebiace.xyz；传 code 或正文含 6 位验证码时自动使用验证码模板 247052）", Params: []string{"to", "code", "subject", "body", "html", "template_id"}},
		{Name: "list_emails", Description: "列出 SES 收信回调已收到的收件箱邮件（支持分页、未读筛选和关键词）", Params: []string{"limit", "offset", "keyword", "unread_only"}},
		{Name: "read_email", Description: "按邮件 id 读取收件箱正文（自动标记已读）", Params: []string{"id"}},
		{Name: "mark_read", Description: "批量将邮件标记为已读", Params: []string{"ids"}},
		{Name: "delete_email", Description: "删除指定收件箱邮件", Params: []string{"ids"}},
		{Name: "check_connection", Description: "检查云端 SES 发信配置、收信回调地址与收件箱统计", Params: []string{}},
	},
	"tencent-cloudbase": {
		{Name: "describe_env", Description: "调用腾讯云 CloudBase DescribeEnvironments（TC3-HMAC-SHA256 签名）查询环境", Params: []string{"env_id"}},
	},
	"tencent-docs": {
		{Name: "list_docs", Description: "列出我的文档或指定文件夹文档（GET /openapi/drive/v2/folders/{folderID}）", Params: []string{"folder_id", "start", "limit", "sort_type", "asc"}},
		{Name: "get_doc_content", Description: "读取腾讯文档正文结构树并提取纯文本（GET /openapi/doc/v3/{fileId}）", Params: []string{"file_id"}},
		{Name: "get_file_metadata", Description: "查询文档元数据（GET /openapi/drive/v2/files/{fileID}/metadata）", Params: []string{"file_id"}},
		{Name: "create_doc", Description: "新建在线文档（POST /openapi/drive/v2/files，form title/type/folderID）", Params: []string{"title", "type", "folder_id", "template_version"}},
		{Name: "export_doc", Description: "发起异步导出（POST /openapi/drive/v2/files/{fileID}/async-export，form exportType）", Params: []string{"file_id", "export_type"}},
		{Name: "export_progress", Description: "查询异步导出进度与临时下载链接（GET /openapi/drive/v2/files/{fileID}/export-progress?operationID=...）", Params: []string{"file_id", "operation_id"}},
	},
}

func connectorToolsFor(id string) []connectorToolInfo {
	return connectorToolCatalog[id]
}

func connectorCredKeyName(def connectorDef, key string) bool {
	for _, fd := range def.Fields {
		if fd.Key == key && fd.Secret {
			return true
		}
	}
	return key == "token" || key == "access_token" || key == "refresh_token"
}

func (s *connectorStore) credentialsPath() string {
	return filepath.Join(filepath.Dir(s.path), "connector-credentials.dpapi")
}

func cloneConnectorCreds(in map[string]map[string]string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(in))
	for id, m := range in {
		if len(m) == 0 {
			continue
		}
		cp := make(map[string]string, len(m))
		for k, v := range m {
			cp[k] = v
		}
		out[id] = cp
	}
	return out
}

func credsEqual(a, b map[string]map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for id, m := range a {
		bm := b[id]
		if len(m) != len(bm) {
			return false
		}
		for k, v := range m {
			if bm[k] != v {
				return false
			}
		}
	}
	return true
}

// readCredentials decrypts connector-credentials.dpapi via DPAPI. Missing file
// means no credentials yet; corrupt/undecryptable data is an error (never
// silently treated as empty).
func (s *connectorStore) readCredentials() (map[string]map[string]string, error) {
	empty := map[string]map[string]string{}
	raw, e := os.ReadFile(s.credentialsPath())
	if errors.Is(e, os.ErrNotExist) {
		return empty, nil
	}
	if e != nil {
		return nil, e
	}
	if len(raw) == 0 || len(raw) > 65536 {
		return nil, errors.New("invalid connector credential store")
	}
	plain, e := providerProtect(raw, false)
	if e != nil {
		return nil, errors.New("connector credentials could not be decrypted")
	}
	var out map[string]map[string]string
	if json.Unmarshal(plain, &out) != nil || out == nil {
		clear(plain)
		return nil, errors.New("invalid connector credential store")
	}
	clear(plain)
	return out, nil
}

func (s *connectorStore) writeCredentials(all map[string]map[string]string) error {
	raw, e := json.Marshal(all)
	if e != nil {
		return e
	}
	sealed, e := providerProtect(raw, true)
	clear(raw)
	if e != nil {
		return e
	}
	return durableAtomicWrite(s.credentialsPath(), sealed, 0600)
}

// readAll loads connector state + DPAPI credentials and reconciles stale masks
// from older builds (mask-only entries without a real secret are cleared).
func (s *connectorStore) readAll() (map[string]connectorState, map[string]map[string]string, error) {
	all, e := s.read()
	if e != nil {
		return nil, nil, e
	}
	creds, e := s.readCredentials()
	if e != nil {
		return nil, nil, e
	}
	for id, st := range all {
		def, ok, derr := s.connectorDefByID(id)
		if derr != nil {
			return nil, nil, derr
		}
		if !ok {
			continue
		}
		for k := range st.Secrets {
			if strings.TrimSpace(creds[id][k]) == "" {
				delete(st.Secrets, k)
				continue
			}
			if !connectorCredKeyName(def, k) {
				delete(st.Secrets, k)
			}
		}
		all[id] = st
	}
	return all, creds, nil
}

func (s *connectorStore) persistConfigLocked(all map[string]connectorState, creds, oldCreds map[string]map[string]string) error {
	changed := !credsEqual(creds, oldCreds)
	if changed {
		if e := s.writeCredentials(creds); e != nil {
			return e
		}
	}
	if e := s.write(all); e != nil {
		if changed {
			_ = s.writeCredentials(oldCreds)
		}
		return e
	}
	return nil
}

// connectorAuthState decides truthful authorization status from stored real
// credentials. Secrets are reconciled against DPAPI before views are built.
func connectorAuthState(def connectorDef, st connectorState) (authorized bool, status, next string) {
	if def.Custom {
		if st.Secrets["api_key"].Set {
			return true, "authorized", "自定义连接器 API Key 已通过系统凭据库（DPAPI）加密保存，可调用工具 http_request"
		}
		return false, "pending_authorization", "自定义连接器缺少 API Key：调用 save_connector（connector_id + values.api_key）保存密钥，或重新 connector_create 传入 api_key；保存前不会发起任何上游请求"
	}
	switch def.ID {
	case "github":
		if st.Secrets["token"].Set {
			return true, "authorized", "GitHub Token 已通过系统凭据库加密保存，可调用 GitHub API 工具（get_user/list_repos/get_repo/list_issues）"
		}
		return false, "pending_authorization", "GitHub OAuth 尚未完成：配置 client_id 后调用 oauth_device_start 走 Device Flow 并轮询 oauth_device_poll；或配置 client_id/client_secret/redirect_uri 后走 authorize + oauth_callback；也可保存 Personal Access Token 兜底"
	case "tencent-docs":
		appID := strings.TrimSpace(st.Values["app_id"])
		openID := strings.TrimSpace(st.Values["open_id"])
		tokenSet := st.Secrets["access_token"].Set
		if tokenSet && appID != "" && openID != "" {
			return true, "authorized", "腾讯文档 OAuth 令牌与 OpenID 已就绪，可调用真实业务 API 工具：" + connectorToolNames(def.ID)
		}
		missing := []string{}
		if !tokenSet {
			missing = append(missing, "access_token")
		}
		if appID == "" {
			missing = append(missing, "app_id")
		}
		if openID == "" {
			missing = append(missing, "open_id")
		}
		if tokenSet {
			return false, "pending_authorization", "腾讯文档已保存访问令牌但缺少 " + strings.Join(missing, "/") + "：请重新完成 authorize + oauth_callback（令牌响应的 user_id 会自动回填 open_id），或在连接器配置中补齐 app_id/open_id 后重试"
		}
		return false, "pending_authorization", "腾讯文档 OAuth 尚未完成：配置 app_id、auth_url、redirect_uri、token_url、client_secret 后调用 authorize 与 oauth_callback；缺少任一配置会如实报错"
	default:
		return true, "authorized", "凭据已通过系统凭据库加密保存，可调用真实工具：" + connectorToolNames(def.ID)
	}
}

func connectorToolNames(id string) string {
	rows := connectorToolCatalog[id]
	if len(rows) == 0 {
		return "（无）"
	}
	names := make([]string, 0, len(rows))
	for _, t := range rows {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return strings.Join(names, "/")
}

type connectorToolFailure struct {
	Reason            string
	Message           string
	Next              string
	HTTPStatus        int
	UpstreamRet       int
	Unauthorized      bool
	RateLimited       bool
	UpstreamBusy      bool
	RetryAfterSeconds int
	ResetUnix         int64
	ResetAt           string
	CircuitOpen       bool
	ResponseTruncated bool
}

func (e *connectorToolFailure) Error() string { return e.Message }

func connectorToolFail(reason, message, next string) error {
	return &connectorToolFailure{Reason: reason, Message: message, Next: next}
}

func connectorToolFailHTTP(status int, reason, message, next string) error {
	return &connectorToolFailure{Reason: reason, Message: message, Next: next, HTTPStatus: status, Unauthorized: status == http.StatusUnauthorized}
}

func connectorParseRetryAfterSeconds(v string, now time.Time) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, e := strconv.Atoi(v); e == nil {
		if n < 0 {
			return 0
		}
		return n
	}
	if t, e := http.ParseTime(v); e == nil {
		sec := int(t.Sub(now).Seconds())
		if sec < 1 {
			sec = 1
		}
		return sec
	}
	return 0
}

// connectorRateLimitFailure 解析 GitHub 等上游限流头并构造明确限流失败。
func connectorRateLimitFailure(status int, header http.Header, now time.Time, reason, prefix, body, next string) *connectorToolFailure {
	retryAfter := connectorParseRetryAfterSeconds(header.Get("Retry-After"), now)
	var resetUnix int64
	resetAt := ""
	if v := strings.TrimSpace(header.Get("X-RateLimit-Reset")); v != "" {
		if n, e := strconv.ParseInt(v, 10, 64); e == nil && n > 0 {
			resetUnix = n
			resetAt = time.Unix(n, 0).UTC().Format(time.RFC3339)
			if retryAfter <= 0 {
				sec := int(time.Unix(n, 0).Sub(now).Seconds())
				if sec < 0 {
					sec = 0
				}
				retryAfter = sec
			}
		}
	}
	if resetAt == "" && retryAfter > 0 {
		resetUnix = now.Add(time.Duration(retryAfter) * time.Second).Unix()
		resetAt = time.Unix(resetUnix, 0).UTC().Format(time.RFC3339)
	}
	remaining := strings.TrimSpace(header.Get("X-RateLimit-Remaining"))
	msg := fmt.Sprintf("%s 上游 HTTP %d 限流", prefix, status)
	if body != "" {
		msg += "：" + connectorTruncate(body, 300)
	}
	if retryAfter > 0 {
		msg += fmt.Sprintf("（建议等待 %d 秒后重试）", retryAfter)
	}
	_ = remaining
	return &connectorToolFailure{
		Reason: reason, Message: msg, Next: next, HTTPStatus: status,
		RateLimited: true, RetryAfterSeconds: retryAfter, ResetUnix: resetUnix, ResetAt: resetAt,
	}
}

// connectorUpstreamBusyFailure 构造上游繁忙/暂不可用失败（腾讯文档等）。
func connectorUpstreamBusyFailure(status int, header http.Header, now time.Time, reason, message, next string) *connectorToolFailure {
	retryAfter := 0
	var resetUnix int64
	resetAt := ""
	if header != nil {
		retryAfter = connectorParseRetryAfterSeconds(header.Get("Retry-After"), now)
		if v := strings.TrimSpace(header.Get("X-RateLimit-Reset")); v != "" {
			if n, e := strconv.ParseInt(v, 10, 64); e == nil && n > 0 {
				resetUnix = n
				resetAt = time.Unix(n, 0).UTC().Format(time.RFC3339)
				if retryAfter <= 0 {
					sec := int(time.Unix(n, 0).Sub(now).Seconds())
					if sec < 0 {
						sec = 0
					}
					retryAfter = sec
				}
			}
		}
	}
	if resetAt == "" && retryAfter > 0 {
		resetUnix = now.Add(time.Duration(retryAfter) * time.Second).Unix()
		resetAt = time.Unix(resetUnix, 0).UTC().Format(time.RFC3339)
	}
	return &connectorToolFailure{
		Reason: reason, Message: message, Next: next, HTTPStatus: status,
		UpstreamBusy: true, RetryAfterSeconds: retryAfter, ResetUnix: resetUnix, ResetAt: resetAt,
	}
}

// connectorRoutingArgKeys are protocol/identifier fields needed to reach the
// intended recipient/resource; content fields are always privacy-redacted.
var connectorRoutingArgKeys = map[string]bool{
	"to": true, "email": true, "mailbox": true, "owner": true, "repo": true, "id": true,
	"file_id": true, "fileId": true, "fileID": true,
	"folder_id": true, "folderId": true, "folderID": true,
	"operation_id": true, "operationID": true, "operationId": true,
	"env_id": true, "envId": true,
	"type": true, "doc_type": true, "sort_type": true, "sortType": true,
	"export_type": true, "exportType": true, "template_version": true, "templateVersion": true,
	"state": true, "page": true, "per_page": true, "start": true, "limit": true, "asc": true, "region": true,
}

// executeTool is the single runtime entry for call_connector_tool and
// connectors.call_tool. It truthfully returns pending_authorization when
// credentials/authorization are missing, otherwise performs a real call.
// executeTool 是连接器调用统一入口：BATCH10 起包装调用账本（成功/失败/重试/熔断/pending
// 均落一条真实账本记录，只写白名单字段，不写参数/响应体/凭据）。
func (s *connectorStore) executeTool(ctx context.Context, id, tool string, args json.RawMessage) (map[string]any, error) {
	started := time.Now()
	out, err := s.executeToolRaw(ctx, id, tool, args)
	s.recordConnectorCallLedger(id, strings.TrimSpace(tool), started, out, err)
	return out, err
}

func callLedgerInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		if i, e := n.Int64(); e == nil {
			return int(i)
		}
	}
	return 0
}

func (s *connectorStore) recordConnectorCallLedger(id, tool string, started time.Time, out map[string]any, callErr error) {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return
	}
	finished := time.Now()
	entry := callLedgerEntry{
		Kind: "connector", Provider: id, ConnectorID: id, Tool: tool,
		StartedAtMS: started.UnixMilli(), FinishedAtMS: finished.UnixMilli(),
		DurationMS: finished.Sub(started).Milliseconds(), UsageSource: "unknown",
		Attempts: 0, Retries: 0,
	}
	if callErr != nil {
		entry.Status, entry.FinalResult = "failed", "failed"
		entry.ErrorCode = "backend_error"
		entry.Error = callErr.Error()
		_ = appendCallLedger(filepath.Dir(s.path), entry, 0, 0)
		return
	}
	status := strings.TrimSpace(fmt.Sprint(out["status"]))
	if status == "<nil>" {
		status = ""
	}
	attempts := callLedgerInt(out["attempts"])
	switch status {
	case "executed":
		entry.Status, entry.FinalResult, entry.Success = "success", "success", true
		entry.UpstreamCalled = true
	case "failed":
		entry.Status, entry.FinalResult = "failed", "failed"
		entry.UpstreamCalled = attempts > 0 || out["authorized"] == true && out["reason"] != "privacy_redaction_failed"
	case "rate_limited", "upstream_busy", "circuit_open", "pending_authorization":
		entry.Status, entry.FinalResult = status, status
		entry.UpstreamCalled = status != "circuit_open" && status != "pending_authorization"
	default:
		if status == "" {
			status = "failed"
		}
		entry.Status, entry.FinalResult = status, status
		entry.UpstreamCalled = attempts > 0
	}
	if entry.UpstreamCalled && attempts == 0 {
		attempts = 1
	}
	entry.Attempts = attempts
	if attempts > 1 {
		entry.Retries = attempts - 1
	}
	code := callLedgerErrCode(fmt.Sprint(out["error_code"]))
	if code == "" {
		code = callLedgerErrCode(fmt.Sprint(out["reason"]))
	}
	if code == "" && !entry.Success {
		code = "tool_failed"
	}
	entry.ErrorCode = code
	msg := ""
	for _, k := range []string{"message", "error"} {
		if v, ok := out[k].(string); ok && strings.TrimSpace(v) != "" {
			msg = v
			break
		}
	}
	entry.Error = msg
	if v, ok := out["response_truncated"].(bool); ok && v {
		entry.ResponseTruncated = true
	}
	if v, ok := out["token_refreshed"].(bool); ok && v {
		entry.TokenRefreshed = true
	}
	_ = appendCallLedger(filepath.Dir(s.path), entry, 0, 0)
}

// executeToolRaw 是 executeTool 的实际执行实现，保持既有契约不变。
func (s *connectorStore) executeToolRaw(ctx context.Context, id, tool string, args json.RawMessage) (map[string]any, error) {
	tool = strings.TrimSpace(tool)
	def, st, userCreds, view, e := s.loadConnectorForTool(id)
	if e != nil {
		return nil, e
	}
	if view.Authorized && !view.Enabled {
		return map[string]any{"status": "blocked_by_policy", "executed": false, "authorized": true, "connector_id": id, "tool": tool, "reason": "connector_disabled", "error_code": "connector_disabled", "next_step": "请先启用该连接器"}, nil
	}
	if !view.Authorized {
		return s.toolPendingResponse(ctx, id, tool, def, st, "", "", ""), nil
	}
	secrets := privacyCollectSecrets(userCreds, st.Values)
	// 所有连接器外发参数先强制脱敏（本地占位替换）；脱敏失败直接拦截，不调用上游。
	// 收件人/资源 ID 等路由字段保持原值以确保请求可达，正文/标题/查询等自由文本一律脱敏。
	argsForCall, argMapping, pe := privacyRedactJSONSkip(args, connectorRoutingArgKeys)
	if pe != nil {
		return map[string]any{
			"status": "failed", "executed": false, "authorized": true,
			"connector_id": id, "tool": tool, "reason": "privacy_redaction_failed",
			"error": "隐私脱敏失败，已拦截连接器外发", "next_step": "检查请求参数后重试；脱敏失败时不会把原文发往上游",
			"connector": view,
		}, nil
	}
	args = argsForCall
	refreshed := false
	// 令牌过期预检：已配置 refresh_token 时先刷新一次；无 refresh_token 才明确 pending。
	if connectorSupportsTokenRefresh(id) {
		exp := connectorTokenExpiryMS(st)
		now := s.clock().UnixMilli()
		if exp > 0 && exp <= now+60_000 {
			if strings.TrimSpace(userCreds["refresh_token"]) == "" {
				if exp <= now {
					next := "访问令牌已过期且没有 refresh_token：请重新调用 authorize 并完成 oauth_callback（或重新保存有效凭据）后再调用工具"
					return s.pendingResultWithView(id, tool, def, st, "token_expired", "OAuth 访问令牌已过期，且未保存 refresh_token，未执行工具调用", next, false), nil
				}
			} else {
				if _, re := s.refreshOAuthToken(ctx, id); re != nil {
					return s.refreshFailurePending(id, tool, def, st, re), nil
				}
				refreshed = true
				def, st, userCreds, view, e = s.loadConnectorForTool(id)
				if e != nil {
					return nil, e
				}
			}
		}
	}
	runTool := func() (any, error, map[string]any) {
		return s.invokeWithRuntime(ctx, id, tool, func(cctx context.Context) (any, error) {
			return s.invokeConnectorTool(cctx, def, st, userCreds, tool, args)
		})
	}
	result, err, runtimeMeta := runTool()
	if err != nil && connectorErrUnauthorized(err) && connectorSupportsTokenRefresh(id) {
		// 上游 401/令牌失效：有 refresh_token 则最多刷新并重试一次；OAuth 来源但
		// 无 refresh_token 返回 pending_authorization；手工 PAT/令牌的 401 仍按
		// 既有契约返回 failed（凭据无效），不循环。
		if strings.TrimSpace(userCreds["refresh_token"]) == "" {
			if st.Values[connectorAuthSourceKey] == "oauth" {
				return s.pendingResultWithView(id, tool, def, st, "reauth_required", "OAuth 访问令牌失效或已过期，且未保存 refresh_token；未执行工具调用", "请重新调用 authorize 获取授权链接并完成 oauth_callback，拿到新令牌后再调用工具", false), nil
			}
		} else {
			if _, re := s.refreshOAuthToken(ctx, id); re != nil {
				return s.refreshFailurePending(id, tool, def, st, re), nil
			}
			refreshed = true
			def, st, userCreds, view, e = s.loadConnectorForTool(id)
			if e != nil {
				return nil, e
			}
			result, err, runtimeMeta = runTool()
			if err != nil && connectorErrUnauthorized(err) {
				return s.pendingResultWithView(id, tool, def, st, "reauth_required", "刷新令牌后上游仍返回未授权（401/令牌失效），已停止重试", "请重新调用 authorize 并完成 oauth_callback 重新授权，或检查 OAuth 应用配置", false), nil
			}
		}
	}
	if err != nil {
		var tf *connectorToolFailure
		if errors.As(err, &tf) {
			status := "failed"
			if tf.CircuitOpen {
				status = "circuit_open"
			} else if tf.RateLimited {
				status = "rate_limited"
			} else if tf.UpstreamBusy {
				status = "upstream_busy"
			}
			failOut := map[string]any{
				"status": status, "executed": false, "authorized": true,
				"connector_id": id, "tool": tool, "reason": tf.Reason,
				"error_code": tf.Reason,
				"message":    privacySanitizeMessage(tf.Message, secrets...), "next_step": privacySanitizeMessage(tf.Next, secrets...), "connector": view,
				"token_refreshed": refreshed,
			}
			if argsRedactedForOutbound(argMapping) {
				failOut["args_redacted"] = true
			}
			if runtimeMeta != nil {
				if a, ok := runtimeMeta["attempts"]; ok {
					failOut["attempts"] = a
				}
				if cs, ok := runtimeMeta["circuit_state"]; ok {
					failOut["circuit_state"] = cs
				}
			}
			if tf.HTTPStatus != 0 {
				failOut["http_status"] = tf.HTTPStatus
			}
			if tf.UpstreamRet != 0 {
				failOut["upstream_ret"] = tf.UpstreamRet
			}
			if tf.RateLimited {
				failOut["rate_limited"] = true
			}
			if tf.CircuitOpen {
				failOut["circuit_open"] = true
			}
			if tf.UpstreamBusy {
				failOut["upstream_busy"] = true
			}
			if tf.ResponseTruncated {
				failOut["response_truncated"] = true
			}
			if tf.RetryAfterSeconds > 0 {
				failOut["retry_after_seconds"] = tf.RetryAfterSeconds
			}
			if tf.ResetUnix > 0 {
				failOut["reset_unix"] = tf.ResetUnix
			}
			if tf.ResetAt != "" {
				failOut["reset"] = tf.ResetAt
				failOut["reset_at"] = tf.ResetAt
			}
			return failOut, nil
		}
		return map[string]any{
			"status": "failed", "executed": false, "authorized": true,
			"connector_id": id, "tool": tool, "reason": "tool_failed", "error_code": "tool_failed",
			"message":   "连接器工具调用失败：" + privacySanitizeMessage(err.Error(), secrets...),
			"next_step": "检查网络、凭据有效性或参数后重试", "connector": view,
			"token_refreshed": refreshed,
		}, nil
	}
	result = privacyRestoreValue(result, argMapping)
	out := map[string]any{
		"status": "executed", "executed": true, "authorized": true,
		"connector_id": id, "tool": tool, "result": result, "connector": view,
	}
	if runtimeMeta != nil {
		if a, ok := runtimeMeta["attempts"]; ok {
			out["attempts"] = a
		}
		if cs, ok := runtimeMeta["circuit_state"]; ok {
			out["circuit_state"] = cs
		}
	}
	if argsRedactedForOutbound(argMapping) {
		out["args_redacted"] = true
	}
	if refreshed {
		out["token_refreshed"] = true
	}
	return out, nil
}

func argsRedactedForOutbound(mapping map[string]string) bool { return len(mapping) > 0 }

func (s *connectorStore) invokeConnectorTool(ctx context.Context, def connectorDef, st connectorState, creds map[string]string, tool string, rawArgs json.RawMessage) (any, error) {
	args := map[string]any{}
	if len(rawArgs) > 0 && strings.TrimSpace(string(rawArgs)) != "" && string(rawArgs) != "null" {
		if json.Unmarshal(rawArgs, &args) != nil || args == nil {
			return nil, connectorToolFail("invalid_args", "args 必须是 JSON 对象", "按 action 契约传入工具参数对象")
		}
	}
	switch def.ID {
	case "github":
		return s.callGitHubTool(ctx, creds["token"], tool, args)
	case "qq-mail":
		return s.callQQMailTool(ctx, st, creds, tool, args)
	case "tencent-ses":
		return s.callTencentSESTool(ctx, st, creds, tool, args)
	case "tencent-cloudbase":
		return s.callCloudBaseTool(ctx, st, creds, tool, args)
	case "tencent-docs":
		return s.callTencentDocsTool(ctx, st, creds, tool, args)
	default:
		if def.Custom {
			return s.callCustomConnectorTool(ctx, def, st, creds, tool, args)
		}
		return nil, connectorToolFail("unsupported_tool", fmt.Sprintf("连接器 %s 尚未登记可调用工具", def.ID), "查看 connector_directory 的 tools 列表")
	}
}

// storeOAuthSecret persists a token obtained from OAuth into DPAPI storage.
func (s *connectorStore) storeOAuthSecret(id, key, token string) (connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil || !ok {
		return connectorView{}, errors.New("connector not found")
	}
	all, creds, e := s.readAll()
	if e != nil {
		return connectorView{}, e
	}
	st := all[id]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	oldCreds := cloneConnectorCreds(creds)
	if creds[id] == nil {
		creds[id] = map[string]string{}
	}
	creds[id][key] = token
	st.Secrets[key] = connectorSecretState{Set: true, Mask: secretMask(token)}
	all[id] = st
	if e := s.persistConfigLocked(all, creds, oldCreds); e != nil {
		return connectorView{}, e
	}
	return connectorViewOf(def, st), nil
}

// storeOAuthSecrets persists OAuth secrets (DPAPI) and non-secret fields
// (e.g. Tencent Docs open_id) in one atomic state update.
func (s *connectorStore) storeOAuthSecrets(id string, secrets, values map[string]string) (connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil || !ok {
		return connectorView{}, errors.New("connector not found")
	}
	all, creds, e := s.readAll()
	if e != nil {
		return connectorView{}, e
	}
	st := all[id]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	oldCreds := cloneConnectorCreds(creds)
	if creds[id] == nil {
		creds[id] = map[string]string{}
	}
	for k, v := range secrets {
		if !connectorCredKeyName(def, k) {
			continue
		}
		if strings.TrimSpace(v) == "" {
			delete(creds[id], k)
			delete(st.Secrets, k)
			continue
		}
		creds[id][k] = v
		st.Secrets[k] = connectorSecretState{Set: true, Mask: secretMask(v)}
	}
	for k, v := range values {
		if connectorInternalValueKey(k) {
			if strings.TrimSpace(v) == "" {
				delete(st.Values, k)
			} else if connectorInternalValueValid(k, v) {
				st.Values[k] = v
			}
			continue
		}
		if fd, ok := connectorFieldByKey(def, k); ok && !fd.Secret && validateFieldValue(fd, v) {
			if v == "" {
				delete(st.Values, k)
			} else {
				st.Values[k] = v
			}
		}
	}
	all[id] = st
	if e := s.persistConfigLocked(all, creds, oldCreds); e != nil {
		return connectorView{}, e
	}
	return connectorViewOf(def, st), nil
}

func connectorFieldByKey(def connectorDef, key string) (connectorField, bool) {
	for _, fd := range def.Fields {
		if fd.Key == key {
			return fd, true
		}
	}
	return connectorField{}, false
}

func (s *connectorStore) recordOAuthStateLocked(state, connectorID, redirectURI string) {
	if state == "" {
		return
	}
	if s.oauthStates == nil {
		s.oauthStates = map[string]connectorOAuthPending{}
	}
	nowMS := s.clock().UnixMilli()
	for k, v := range s.oauthStates {
		if v.ExpiresAtMS <= nowMS {
			delete(s.oauthStates, k)
		}
	}
	s.oauthStates[state] = connectorOAuthPending{ConnectorID: connectorID, RedirectURI: redirectURI, ExpiresAtMS: nowMS + 10*60*1000}
}

func (s *connectorStore) consumeOAuthStateLocked(state, connectorID string) (connectorOAuthPending, bool) {
	if s.oauthStates == nil || state == "" {
		return connectorOAuthPending{}, false
	}
	p, ok := s.oauthStates[state]
	if !ok || p.ConnectorID != connectorID || p.ExpiresAtMS <= s.clock().UnixMilli() {
		delete(s.oauthStates, state)
		return connectorOAuthPending{}, false
	}
	delete(s.oauthStates, state)
	return p, true
}
