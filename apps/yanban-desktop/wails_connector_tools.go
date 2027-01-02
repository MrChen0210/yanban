package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func connectorWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func connectorWriteFail(w http.ResponseWriter, status int, reason, msg string) {
	connectorWriteJSON(w, status, map[string]any{"ok": false, "reason": reason, "error": privacyRedactForLog(msg)})
}

func (s *connectorStore) httpClientValue() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (s *connectorStore) githubAPIBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.githubAPIBase), "/"); v != "" {
		return v
	}
	return "https://api.github.com"
}
func (s *connectorStore) githubDeviceURLValue() string {
	if v := strings.TrimSpace(s.githubDeviceCodeURL); v != "" {
		return v
	}
	return "https://github.com/login/device/code"
}
func (s *connectorStore) githubTokenURLValue() string {
	if v := strings.TrimSpace(s.githubTokenURL); v != "" {
		return v
	}
	return "https://github.com/login/oauth/access_token"
}
func (s *connectorStore) cloudbaseAPIBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.cloudbaseAPIBase), "/"); v != "" {
		return v
	}
	return "https://tcb.tencentcloudapi.com"
}

func connectorRedact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}

func connectorTruncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func connectorStringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k]; ok {
			if s, ok := v.(string); ok {
				return strings.TrimSpace(s)
			}
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return ""
}

func connectorIntArg(args map[string]any, key string, def, min, max int) int {
	v, ok := args[key]
	if !ok {
		return def
	}
	n := def
	switch x := v.(type) {
	case float64:
		n = int(x)
	case int:
		n = x
	case json.Number:
		if i, e := x.Int64(); e == nil {
			n = int(i)
		}
	case string:
		if _, e := fmt.Sscanf(x, "%d", &n); e != nil {
			return def
		}
	default:
		return def
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

func connectorValidSegment(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 200 || strings.ContainsAny(s, "/\\?#%") || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	return true
}

func githubParseNextLinkHeader(link string) (nextURL string, nextPage int) {
	for _, part := range strings.Split(link, ",") {
		if !strings.Contains(part, `rel="next"`) {
			continue
		}
		start := strings.Index(part, "<")
		end := strings.Index(part, ">")
		if start < 0 || end <= start {
			continue
		}
		nextURL = strings.TrimSpace(part[start+1 : end])
		if u, e := url.Parse(nextURL); e == nil {
			if n, e2 := strconv.Atoi(u.Query().Get("page")); e2 == nil && n > 0 {
				nextPage = n
			}
		}
		return
	}
	return "", 0
}

func connectorAttachPagination(out map[string]any, parsed any, page, perPage int, linkHeader, baseURL, path string, isList bool) any {
	if !isList {
		return parsed
	}
	items, isArr := parsed.([]any)
	hasMore := false
	nextPage := 0
	source := "short_page"
	nextURL, linkNextPage := githubParseNextLinkHeader(linkHeader)
	if nextURL != "" {
		hasMore = true
		nextPage = linkNextPage
		if nextPage <= 0 {
			nextPage = page + 1
		}
		source = "link_header"
	}
	if isArr && len(items) > perPage {
		// 单页上限封顶：即使上游返回超过 per_page 的数组也不一次拉爆。
		items = items[:perPage]
		parsed = items
		hasMore = true
		if nextPage <= 0 {
			nextPage = page + 1
		}
		if source == "short_page" {
			source = "truncated_to_page_cap"
		}
	} else if isArr && !hasMore && perPage > 0 && len(items) >= perPage {
		hasMore = true
		nextPage = page + 1
		source = "page_full"
	}
	pag := map[string]any{
		"page": page, "per_page": perPage, "has_more": hasMore,
		"item_count": len(items), "source": source,
	}
	out["page"] = page
	out["per_page"] = perPage
	out["has_more"] = hasMore
	out["item_count"] = len(items)
	if hasMore {
		out["next_page"] = nextPage
		pag["next_page"] = nextPage
		if nextURL != "" {
			pag["next_url"] = nextURL
			out["next_url"] = nextURL
		} else if baseURL != "" && path != "" {
			out["next_url"] = fmt.Sprintf("%s%s?per_page=%d&page=%d", baseURL, path, perPage, nextPage)
		}
	} else {
		out["next_page"] = nil
		pag["next_page"] = nil
	}
	out["pagination"] = pag
	return parsed
}

func (s *connectorStore) callGitHubTool(ctx context.Context, token, tool string, args map[string]any) (any, error) {
	if strings.TrimSpace(token) == "" {
		return nil, connectorToolFail("pending_authorization", "GitHub Token 不存在，请重新授权或保存 Token", "配置 GitHub Token 或完成 OAuth 授权")
	}
	base := s.githubAPIBaseValue()
	var reqURL string
	owner, repo := connectorStringArg(args, "owner"), connectorStringArg(args, "repo")
	isList := tool == "list_repos" || tool == "list_issues"
	perPage, page := 0, 0
	apiPath := ""
	switch tool {
	case "get_user":
		reqURL = base + "/user"
	case "list_repos":
		perPage = connectorIntArg(args, "per_page", 30, 1, 100)
		page = connectorIntArg(args, "page", 1, 1, 10000)
		apiPath = "/user/repos"
		reqURL = fmt.Sprintf("%s%s?per_page=%d&page=%d", base, apiPath, perPage, page)
	case "get_repo", "list_issues":
		if !connectorValidSegment(owner) || !connectorValidSegment(repo) {
			return nil, connectorToolFail("invalid_args", "缺少合法的 owner/repo 参数", "传入 args:{\"owner\":\"用户名\",\"repo\":\"仓库名\"}")
		}
		if tool == "get_repo" {
			reqURL = fmt.Sprintf("%s/repos/%s/%s", base, url.PathEscape(owner), url.PathEscape(repo))
		} else {
			state := connectorStringArg(args, "state")
			if state == "" {
				state = "open"
			}
			if state != "open" && state != "closed" && state != "all" {
				return nil, connectorToolFail("invalid_args", "state 只能是 open/closed/all", "修改 args.state 后重试")
			}
			perPage = connectorIntArg(args, "per_page", 30, 1, 100)
			page = connectorIntArg(args, "page", 1, 1, 10000)
			apiPath = fmt.Sprintf("/repos/%s/%s/issues", url.PathEscape(owner), url.PathEscape(repo))
			reqURL = fmt.Sprintf("%s%s?state=%s&per_page=%d&page=%d", base, apiPath, state, perPage, page)
		}
	default:
		return nil, connectorToolFail("unsupported_tool", "GitHub 不支持工具 "+tool, "可用工具："+connectorToolNames("github"))
	}
	req, e := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if e != nil {
		return nil, connectorToolFail("invalid_args", "请求 URL 不合法："+e.Error(), "检查 GitHub API Base 或仓库参数")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "yanban-desktop")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		return nil, connectorToolFail("network_error", "无法连接 GitHub API："+connectorRedact(e.Error(), token), "检查网络或代理后重试")
	}
	defer resp.Body.Close()
	body, truncated, e := connectorReadLimited(resp.Body, s.responseLimitValue())
	if e != nil {
		return nil, connectorToolFail("network_error", "读取 GitHub API 响应失败："+e.Error(), "稍后重试")
	}
	text := connectorRedact(string(body), token)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		remaining := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining"))
		hasRetryHeader := strings.TrimSpace(resp.Header.Get("Retry-After")) != "" || strings.TrimSpace(resp.Header.Get("X-RateLimit-Reset")) != ""
		if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && (remaining == "0" || hasRetryHeader)) {
			return nil, connectorRateLimitFailure(resp.StatusCode, resp.Header, s.clock(), "github_rate_limited", "GitHub API",
				text, "已达 GitHub 速率限制：按 retry_after_seconds/reset 时间等待后手动重试，后端不会自动循环重试")
		}
		return nil, connectorToolFailHTTP(resp.StatusCode, "github_api_error", fmt.Sprintf("GitHub API 返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(text, 300)), "检查 Token 权限、仓库名或速率限制后重试")
	}
	var parsed any
	if json.Unmarshal(body, &parsed) != nil {
		parsed = text
	}
	out := map[string]any{"http_status": resp.StatusCode}
	if truncated {
		out["response_truncated"] = true
		out["response_limit_bytes"] = s.responseLimitValue()
	}
	if isList {
		parsed = connectorAttachPagination(out, parsed, page, perPage, resp.Header.Get("Link"), base, apiPath, true)
	}
	out["data"] = parsed
	return out, nil
}

// ---------------- QQ 邮箱 SMTP / IMAP ----------------

func connectorHostPort(host, defaultPort string) (addr, hostOnly string) {
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}
	if h, p, e := net.SplitHostPort(host); e == nil && p != "" {
		return net.JoinHostPort(h, p), strings.Trim(h, "[]")
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		hostOnly = strings.Trim(host, "[]")
	} else {
		hostOnly = host
	}
	return net.JoinHostPort(hostOnly, defaultPort), hostOnly
}

func (s *connectorStore) dialConnectorTLS(addr, hostOnly string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 15 * time.Second}
	conn, e := tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: hostOnly, MinVersion: tls.VersionTLS12})
	if e != nil {
		return nil, e
	}
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	return conn, nil
}

// connectorSMTPAuth implements AUTH PLAIN on an already TLS-wrapped
// connection. net/smtp.PlainAuth refuses implicit-TLS connections because its
// ServerInfo.TLS flag is only set by STARTTLS, which QQ Mail (465) doesn't use.
type connectorSMTPAuth struct{ username, password string }

func (a *connectorSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00" + a.username + "\x00" + a.password), nil
}
func (a *connectorSMTPAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected SMTP auth challenge")
	}
	return nil, nil
}

func (s *connectorStore) sendQQMail(st connectorState, creds map[string]string, args map[string]any) (any, error) {
	from := strings.TrimSpace(st.Values["email"])
	authCode := creds["auth_code"]
	if from == "" || authCode == "" {
		return nil, connectorToolFail("pending_authorization", "QQ 邮箱缺少邮箱地址或授权码", "在连接器配置中填写 email 与 auth_code 后重试")
	}
	if _, e := mail.ParseAddress(from); e != nil {
		return nil, connectorToolFail("invalid_config", "QQ 邮箱地址不合法", "重新保存 email 配置")
	}
	toRaw := connectorStringArg(args, "to", "recipient")
	if toRaw == "" {
		return nil, connectorToolFail("invalid_args", "缺少收件人参数 to", "传入 args:{\"to\":\"name@example.com\",\"subject\":\"标题\",\"body\":\"正文\"}")
	}
	toAddr, e := mail.ParseAddress(toRaw)
	if e != nil || strings.IndexFunc(toAddr.Address, unicode.IsControl) >= 0 {
		return nil, connectorToolFail("invalid_args", "收件人邮箱格式不合法", "传入单个合法邮箱地址")
	}
	subject := connectorStringArg(args, "subject")
	if strings.ContainsAny(subject, "\r\n") {
		return nil, connectorToolFail("invalid_args", "邮件主题不能包含换行", "去掉主题中的换行符")
	}
	body := connectorStringArg(args, "body", "text", "content")
	if len(body) > 512<<10 {
		return nil, connectorToolFail("invalid_args", "邮件正文过大（上限 512KB）", "缩小正文后重试")
	}
	host := strings.TrimSpace(st.Values["smtp_host"])
	if host == "" {
		host = "smtp.qq.com"
	}
	addr, hostOnly := connectorHostPort(host, "465")
	var conn net.Conn
	if s.smtpDial != nil {
		conn, e = s.smtpDial(host)
	} else {
		conn, e = s.dialConnectorTLS(addr, hostOnly)
	}
	if e != nil {
		return nil, connectorToolFail("network_error", "无法连接 SMTP 服务器 "+addr+"："+e.Error(), "检查网络或 smtp_host 配置后重试")
	}
	if conn == nil {
		return nil, connectorToolFail("network_error", "SMTP 连接为空", "检查网络或 smtp_host 配置后重试")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	c, e := smtp.NewClient(conn, hostOnly)
	if e != nil {
		return nil, connectorToolFail("smtp_error", "SMTP 握手失败："+e.Error(), "检查 smtp_host 与网络后重试")
	}
	defer c.Close()
	if e = c.Auth(&connectorSMTPAuth{username: from, password: authCode}); e != nil {
		return nil, connectorToolFail("smtp_auth_failed", "SMTP 登录失败（请检查邮箱授权码）："+connectorRedact(e.Error(), authCode), "确认 QQ 邮箱已开启 SMTP 并使用授权码")
	}
	if e = c.Mail(from); e != nil {
		return nil, connectorToolFail("smtp_error", "SMTP MAIL FROM 失败："+e.Error(), "检查发件邮箱配置")
	}
	if e = c.Rcpt(toAddr.Address); e != nil {
		return nil, connectorToolFail("smtp_error", "SMTP RCPT TO 失败："+e.Error(), "检查收件人地址")
	}
	wc, e := c.Data()
	if e != nil {
		return nil, connectorToolFail("smtp_error", "SMTP DATA 失败："+e.Error(), "稍后重试")
	}
	msg := "From: " + from + "\r\nTo: " + toAddr.Address + "\r\nSubject: " + mimeQEncode(subject) +
		"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" +
		strings.ReplaceAll(body, "\n", "\r\n")
	if _, e = io.WriteString(wc, msg); e != nil {
		_ = wc.Close()
		return nil, connectorToolFail("smtp_error", "写入邮件内容失败："+e.Error(), "稍后重试")
	}
	if e = wc.Close(); e != nil {
		return nil, connectorToolFail("smtp_error", "提交邮件失败："+e.Error(), "稍后重试")
	}
	_ = c.Quit()
	return map[string]any{"accepted": true, "from": from, "to": toAddr.Address, "subject": subject, "smtp_host": addr}, nil
}

func mimeQEncode(v string) string {
	// Keep ASCII printable subjects readable; encode non-ASCII via RFC 2047.
	for _, r := range v {
		if r > 0x7e || r < 0x20 {
			return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
		}
	}
	return v
}

func imapQuote(v string) (string, error) {
	if strings.IndexFunc(v, func(r rune) bool { return r == '\r' || r == '\n' || r == 0 }) >= 0 {
		return "", errors.New("IMAP 参数包含非法字符")
	}
	return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`, nil
}

func imapReadUntil(br *bufio.Reader, tag string) ([]string, error) {
	var lines []string
	for i := 0; i < 200; i++ {
		line, e := br.ReadString('\n')
		if e != nil {
			return lines, e
		}
		line = strings.TrimRight(line, "\r\n")
		lines = append(lines, line)
		if strings.HasPrefix(line, tag+" ") {
			return lines, nil
		}
	}
	return lines, errors.New("IMAP 响应行数过多")
}

func (s *connectorStore) checkQQIMAP(st connectorState, creds map[string]string, mailbox string) (any, error) {
	user := strings.TrimSpace(st.Values["email"])
	pass := creds["auth_code"]
	if user == "" || pass == "" {
		return nil, connectorToolFail("pending_authorization", "QQ 邮箱缺少邮箱地址或授权码", "在连接器配置中填写 email 与 auth_code 后重试")
	}
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if strings.IndexFunc(mailbox, unicode.IsControl) >= 0 || len(mailbox) > 200 {
		return nil, connectorToolFail("invalid_args", "mailbox 参数不合法", "使用 INBOX 或其他邮箱文件夹名")
	}
	qUser, e := imapQuote(user)
	if e != nil {
		return nil, connectorToolFail("invalid_config", e.Error(), "检查 email 配置")
	}
	qPass, e := imapQuote(pass)
	if e != nil {
		return nil, connectorToolFail("invalid_config", e.Error(), "检查邮箱授权码")
	}
	qBox, _ := imapQuote(mailbox)
	host := strings.TrimSpace(st.Values["imap_host"])
	if host == "" {
		host = "imap.qq.com"
	}
	addr, hostOnly := connectorHostPort(host, "993")
	var conn net.Conn
	if s.imapDial != nil {
		conn, e = s.imapDial(host)
	} else {
		conn, e = s.dialConnectorTLS(addr, hostOnly)
	}
	if e != nil || conn == nil {
		if e == nil {
			e = errors.New("empty connection")
		}
		return nil, connectorToolFail("network_error", "无法连接 IMAP 服务器 "+addr+"："+connectorRedact(e.Error(), pass), "检查网络或 imap_host 配置后重试")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	br := bufio.NewReader(conn)
	greeting, e := br.ReadString('\n')
	if e != nil || !strings.HasPrefix(greeting, "* OK") {
		return nil, connectorToolFail("imap_error", "IMAP 服务器问候异常："+connectorTruncate(strings.TrimSpace(connectorRedact(greeting, pass)), 160), "检查 imap_host 与网络")
	}
	if _, e = io.WriteString(conn, "a1 LOGIN "+qUser+" "+qPass+"\r\n"); e != nil {
		return nil, connectorToolFail("imap_error", "发送 IMAP LOGIN 失败："+e.Error(), "稍后重试")
	}
	lines, e := imapReadUntil(br, "a1")
	if e != nil || len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], "a1 OK") {
		tail := ""
		if len(lines) > 0 {
			tail = lines[len(lines)-1]
		}
		return nil, connectorToolFail("imap_auth_failed", "IMAP 登录失败（请检查邮箱授权码）："+connectorTruncate(connectorRedact(tail, pass), 160), "确认 QQ 邮箱已开启 IMAP 并使用授权码")
	}
	if _, e = io.WriteString(conn, "a2 SELECT "+qBox+"\r\n"); e != nil {
		return nil, connectorToolFail("imap_error", "发送 IMAP SELECT 失败："+e.Error(), "稍后重试")
	}
	lines, e = imapReadUntil(br, "a2")
	if e != nil || len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], "a2 OK") {
		return nil, connectorToolFail("imap_error", "IMAP SELECT 文件夹失败", "检查 mailbox 是否存在")
	}
	exists := 0
	for _, ln := range lines {
		var n int
		if _, e := fmt.Sscanf(ln, "* %d EXISTS", &n); e == nil && n >= 0 {
			exists = n
		}
	}
	_, _ = io.WriteString(conn, "a3 LOGOUT\r\n")
	return map[string]any{"authenticated": true, "mailbox": mailbox, "messages": exists, "imap_host": addr}, nil
}

func (s *connectorStore) callQQMailTool(ctx context.Context, st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	switch tool {
	case "send", "send_email", "send_mail":
		return s.sendQQMail(st, creds, args)
	case "check", "check_connection":
		return s.checkQQIMAP(st, creds, connectorStringArg(args, "mailbox", "folder"))
	case "list_emails", "list", "inbox", "search_emails", "search_mail", "read_email", "read", "get_email":
		return s.callIMAPReceiveTool(st, creds, tool, args)
	default:
		return nil, connectorToolFail("unsupported_tool", "QQ 邮箱不支持工具 "+tool, "可用工具："+connectorToolNames("qq-mail"))
	}
}

// ---------------- 腾讯云 CloudBase (TC3-HMAC-SHA256) ----------------

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *connectorStore) callCloudBaseTool(ctx context.Context, st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	if tool != "describe_env" && tool != "describe_environments" {
		return nil, connectorToolFail("unsupported_tool", "CloudBase 不支持工具 "+tool, "可用工具："+connectorToolNames("tencent-cloudbase"))
	}
	secretID := strings.TrimSpace(st.Values["secret_id"])
	secretKey := creds["secret_key"]
	envID := connectorStringArg(args, "env_id", "envId")
	if envID == "" {
		envID = strings.TrimSpace(st.Values["env_id"])
	}
	region := strings.TrimSpace(st.Values["region"])
	if region == "" {
		region = "ap-shanghai"
	}
	if secretID == "" || secretKey == "" || envID == "" {
		return nil, connectorToolFail("pending_authorization", "CloudBase 缺少 secret_id/secret_key/env_id", "在连接器配置中补齐必填项后重试")
	}
	base := s.cloudbaseAPIBaseValue()
	payload := map[string]any{"EnvId": envID}
	body, _ := json.Marshal(payload)
	action := "DescribeEnvironments"
	service := "tcb"
	version := "2018-06-08"
	timestamp := s.clock().Unix()
	date := s.clock().UTC().Format("2006-01-02")
	if u, e := url.Parse(base); e == nil && u.Host != "" {
		// use parsed host in signature; path from base if any
	}
	u, e := url.Parse(base)
	if e != nil || u.Host == "" {
		return nil, connectorToolFail("invalid_config", "CloudBase API Base 不合法", "检查 cloudbaseAPIBase 或网络")
	}
	host := u.Host
	contentType := "application/json; charset=utf-8"
	hashedPayload := sha256Hex(body)
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\nx-tc-action:" + strings.ToLower(action) + "\n"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + hashedPayload
	scope := date + "/" + service + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + fmt.Sprintf("%d", timestamp) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+secretKey), []byte(date))
	secretService := hmacSHA256(secretDate, []byte(service))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(secretSigning, []byte(stringToSign)))
	auth := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", secretID, scope, signedHeaders, signature)
	req, e := http.NewRequestWithContext(ctx, "POST", base, strings.NewReader(string(body)))
	if e != nil {
		return nil, connectorToolFail("invalid_config", "构造 CloudBase 请求失败："+e.Error(), "检查 API Base")
	}
	req.Host = host
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", auth)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", version)
	req.Header.Set("X-TC-Timestamp", fmt.Sprintf("%d", timestamp))
	req.Header.Set("X-TC-Region", region)
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		return nil, connectorToolFail("network_error", "无法连接腾讯云 CloudBase API："+connectorRedact(e.Error(), secretKey), "检查网络后重试")
	}
	defer resp.Body.Close()
	respBody, truncated, e := connectorReadLimited(resp.Body, s.responseLimitValue())
	if e != nil {
		return nil, connectorToolFail("network_error", "读取 CloudBase 响应失败："+e.Error(), "稍后重试")
	}
	text := connectorRedact(string(respBody), secretKey)
	if truncated {
		text += "（响应体超过大小上限已截断）"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, connectorToolFail("cloudbase_api_error", fmt.Sprintf("CloudBase API 返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(text, 300)), "检查 SecretId/SecretKey、地域与权限")
	}
	var envelope struct {
		Response map[string]any `json:"Response"`
	}
	if json.Unmarshal(respBody, &envelope) != nil || envelope.Response == nil {
		return nil, connectorToolFail("invalid_response", "CloudBase 返回了无法解析的响应："+connectorTruncate(text, 200), "稍后重试")
	}
	if errObj, ok := envelope.Response["Error"].(map[string]any); ok {
		code, _ := errObj["Code"].(string)
		msg, _ := errObj["Message"].(string)
		return nil, connectorToolFail("cloudbase_api_error", fmt.Sprintf("CloudBase API 错误 %s：%s", code, msg), "检查凭据权限、地域或 env_id 后重试")
	}
	if truncated {
		// 截断后的 JSON 无法可靠解析，明确报失败并带截断标记，不返回半截成功结果。
		f := &connectorToolFailure{
			Reason: "response_too_large", Message: "CloudBase 响应超过大小上限已截断，无法解析完整结果",
			Next: "缩小查询范围或联系上游降低响应体积", ResponseTruncated: true,
		}
		return nil, f
	}
	out := map[string]any{"http_status": resp.StatusCode, "response": envelope.Response}
	return out, nil
}

// ---------------- OAuth: GitHub Device Flow + 回调换令牌 ----------------

// githubOAuthClientIDDefault 是研伴桌面端内置的 GitHub OAuth App Client ID（公开值，可放客户端）。
// 已内置研伴自己的 GitHub OAuth App（仅启用 Device Flow，无 client_secret）：
// 用户在连接器点「+」直接跳转 GitHub 授权页（verification_uri_complete 已预填一次性代码），
// 浏览器里登录着 GitHub 时只需点一次 Authorize 即自动完成连接。
// 优先级：连接器配置 > 环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID > 本内置值。
var githubOAuthClientIDDefault = "Ov23lihx7uDAqk0RMsME"

func (s *connectorStore) githubClientCreds(st connectorState, creds map[string]string) (clientID, clientSecret, redirectURI string) {
	clientID = strings.TrimSpace(st.Values["client_id"])
	if clientID == "" {
		clientID = strings.TrimSpace(s.env("YANBAN_GITHUB_OAUTH_CLIENT_ID"))
	}
	if clientID == "" {
		clientID = strings.TrimSpace(githubOAuthClientIDDefault)
	}
	clientSecret = strings.TrimSpace(creds["client_secret"])
	if clientSecret == "" {
		clientSecret = strings.TrimSpace(s.env("YANBAN_GITHUB_OAUTH_CLIENT_SECRET"))
	}
	redirectURI = strings.TrimSpace(st.Values["redirect_uri"])
	return
}

func (s *connectorStore) handleOAuthDeviceStart(w http.ResponseWriter, ctx context.Context, q connectorRequest) {
	if q.ID != "github" {
		connectorWriteFail(w, 409, "no_device_flow", "只有 GitHub 连接器支持 Device Flow；腾讯文档请使用 authorize + oauth_callback")
		return
	}
	s.mu.Lock()
	all, creds, e := s.readAll()
	if e != nil {
		s.mu.Unlock()
		connectorWriteFail(w, 500, "storage_unavailable", "连接器存储不可用")
		return
	}
	st := all["github"]
	def, _ := connectorByID("github")
	clientID, _, _ := s.githubClientCreds(st, creds["github"])
	s.mu.Unlock()
	if clientID == "" {
		connectorWriteFail(w, 409, "missing_client_id", "GitHub Device Flow 未配置：请先在 GitHub 创建 OAuth App（启用 Device Flow），把 Client ID 填到连接器配置或环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID。")
		return
	}
	_ = def
	form := url.Values{"client_id": {clientID}, "scope": {"repo read:user"}}
	req, e := http.NewRequestWithContext(ctx, "POST", s.githubDeviceURLValue(), strings.NewReader(form.Encode()))
	if e != nil {
		connectorWriteFail(w, 500, "invalid_config", "Device Flow URL 不合法")
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "yanban-desktop")
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		connectorWriteFail(w, 502, "network_error", "无法连接 GitHub Device Flow 服务："+e.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != 200 {
		connectorWriteFail(w, 502, "oauth_upstream_error", fmt.Sprintf("GitHub Device Flow 返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(string(body), 200)))
		return
	}
	var out struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
		Error                   string `json:"error"`
		ErrorDescription        string `json:"error_description"`
	}
	if json.Unmarshal(body, &out) != nil || out.Error != "" || out.DeviceCode == "" || out.UserCode == "" || out.VerificationURI == "" {
		msg := out.ErrorDescription
		if msg == "" {
			msg = connectorTruncate(string(body), 200)
		}
		connectorWriteFail(w, 502, "invalid_oauth_response", "GitHub Device Flow 响应异常："+msg)
		return
	}
	if out.Interval <= 0 {
		out.Interval = 5
	}
	// GitHub 不返回 verification_uri_complete 时按 RFC 8628 习惯拼上 user_code，
	// 浏览器打开后 GitHub 会预填一次性代码，用户点一次 Authorize 即可。
	complete := strings.TrimSpace(out.VerificationURIComplete)
	if complete == "" {
		sep := "?"
		if strings.Contains(out.VerificationURI, "?") {
			sep = "&"
		}
		complete = out.VerificationURI + sep + "user_code=" + url.QueryEscape(out.UserCode)
	}
	connectorWriteJSON(w, 200, map[string]any{
		"ok": true, "status": "pending_authorization", "connected": false, "authorized": false,
		"connector_id": "github", "device_code": out.DeviceCode, "user_code": out.UserCode,
		"verification_uri": out.VerificationURI, "verification_uri_complete": complete,
		"expires_in": out.ExpiresIn, "interval": out.Interval,
		"next_step": "在浏览器打开 verification_uri_complete（已预填一次性代码）点一次 Authorize 完成 GitHub 授权，然后调用 oauth_device_poll（带 connector_id 与 device_code）换取 Token；令牌自动加密保存",
	})
}

func (s *connectorStore) handleOAuthDevicePoll(w http.ResponseWriter, ctx context.Context, q connectorRequest) {
	if q.ID != "github" {
		connectorWriteFail(w, 409, "no_device_flow", "只有 GitHub 连接器支持 Device Flow")
		return
	}
	if strings.TrimSpace(q.DeviceCode) == "" {
		connectorWriteFail(w, 400, "invalid_request", "device_code 不能为空")
		return
	}
	s.mu.Lock()
	all, creds, e := s.readAll()
	if e != nil {
		s.mu.Unlock()
		connectorWriteFail(w, 500, "storage_unavailable", "连接器存储不可用")
		return
	}
	clientID, _, _ := s.githubClientCreds(all["github"], creds["github"])
	s.mu.Unlock()
	if clientID == "" {
		connectorWriteFail(w, 409, "missing_client_id", "GitHub OAuth 缺 client_id：请在连接器配置中填写 Client ID 或设置环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID。")
		return
	}
	form := url.Values{"client_id": {clientID}, "device_code": {strings.TrimSpace(q.DeviceCode)}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}
	req, e := http.NewRequestWithContext(ctx, "POST", s.githubTokenURLValue(), strings.NewReader(form.Encode()))
	if e != nil {
		connectorWriteFail(w, 500, "invalid_config", "OAuth Token URL 不合法")
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "yanban-desktop")
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		connectorWriteFail(w, 502, "network_error", "无法连接 GitHub Token 服务："+e.Error())
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != 200 {
		connectorWriteFail(w, 502, "oauth_upstream_error", fmt.Sprintf("GitHub Token 服务返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(string(body), 200)))
		return
	}
	var out struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		TokenType        string `json:"token_type"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Interval         int    `json:"interval"`
	}
	if json.Unmarshal(body, &out) != nil {
		connectorWriteFail(w, 502, "invalid_oauth_response", "GitHub Token 服务返回了无法解析的响应")
		return
	}
	if out.AccessToken == "" {
		switch out.Error {
		case "authorization_pending":
			connectorWriteJSON(w, 200, map[string]any{"ok": true, "status": "pending_authorization", "connected": false, "authorized": false, "connector_id": "github", "reason": "authorization_pending", "message": "用户尚未完成 GitHub 授权，请继续轮询", "next_step": "在浏览器完成授权后再次调用 oauth_device_poll"})
			return
		case "slow_down":
			interval := out.Interval
			if interval <= 0 {
				interval = 10
			}
			connectorWriteJSON(w, 200, map[string]any{"ok": true, "status": "pending_authorization", "connected": false, "authorized": false, "connector_id": "github", "reason": "slow_down", "message": "GitHub 要求降低轮询频率", "interval": interval, "next_step": "等待 interval 秒后再次轮询"})
			return
		case "expired_token":
			connectorWriteFail(w, 409, "expired_token", "GitHub Device Flow 已过期，请重新调用 oauth_device_start 获取新授权码")
			return
		case "access_denied":
			connectorWriteFail(w, 409, "access_denied", "用户拒绝了 GitHub 授权")
			return
		default:
			msg := out.ErrorDescription
			if msg == "" {
				msg = out.Error
			}
			if msg == "" {
				msg = "未返回 access_token"
			}
			connectorWriteFail(w, 502, "oauth_error", "GitHub 授权失败："+msg)
			return
		}
	}
	secrets := map[string]string{"token": out.AccessToken}
	if strings.TrimSpace(out.RefreshToken) != "" {
		secrets["refresh_token"] = out.RefreshToken
	}
	values := map[string]string{connectorAuthSourceKey: "oauth"}
	if out.ExpiresIn > 0 {
		values[connectorTokenExpiresKey] = fmt.Sprintf("%d", s.clock().UnixMilli()+int64(out.ExpiresIn)*1000)
	}
	view, e := s.storeOAuthSecrets("github", secrets, values)
	if e != nil {
		connectorWriteFail(w, 500, "save_failed", "GitHub 授权成功但令牌保存失败："+e.Error())
		return
	}
	connectorWriteJSON(w, 200, map[string]any{"ok": true, "status": "authorized", "connected": true, "authorized": true, "connector_id": "github", "connector": view, "next_step": "Token 已加密保存，可启用连接器并调用 GitHub 工具"})
}

func (s *connectorStore) handleOAuthCallback(w http.ResponseWriter, ctx context.Context, q connectorRequest) {
	id := strings.TrimSpace(q.ID)
	if _, ok, lerr := s.connectorDefByID(id); lerr != nil || !ok {
		connectorWriteFail(w, 404, "not_found", "connector not found")
		return
	}
	if id != "github" && id != "tencent-docs" {
		connectorWriteFail(w, 409, "no_oauth_flow", "该连接器不使用 OAuth 跳转授权")
		return
	}
	code, state := strings.TrimSpace(q.Code), strings.TrimSpace(q.State)
	if redirect := strings.TrimSpace(q.RedirectURL); redirect != "" {
		u, e := url.Parse(redirect)
		if e != nil {
			connectorWriteFail(w, 400, "invalid_callback", "redirect_url 不是合法 URL")
			return
		}
		qs := u.Query()
		if e := qs.Get("error"); e != "" {
			desc := qs.Get("error_description")
			if desc == "" {
				desc = e
			}
			connectorWriteFail(w, 409, "oauth_denied", "OAuth 授权被拒绝："+desc)
			return
		}
		if code == "" {
			code = qs.Get("code")
		}
		if state == "" {
			state = qs.Get("state")
		}
	}
	if code == "" || state == "" {
		connectorWriteFail(w, 400, "invalid_callback", "OAuth 回调缺少 code 或 state（可传 code+state 或 redirect_url）")
		return
	}
	s.mu.Lock()
	all, creds, e := s.readAll()
	if e != nil {
		s.mu.Unlock()
		connectorWriteFail(w, 500, "storage_unavailable", "连接器存储不可用")
		return
	}
	st := all[id]
	pending, ok := s.consumeOAuthStateLocked(state, id)
	var tokenURL, clientID, clientSecret, redirectURI, appID string
	if id == "github" {
		clientID, clientSecret, redirectURI = s.githubClientCreds(st, creds[id])
		if pending.RedirectURI != "" {
			redirectURI = pending.RedirectURI
		}
		tokenURL = s.githubTokenURLValue()
	} else {
		appID = strings.TrimSpace(st.Values["app_id"])
		tokenURL = strings.TrimSpace(st.Values["token_url"])
		clientSecret = strings.TrimSpace(creds[id]["client_secret"])
		redirectURI = strings.TrimSpace(st.Values["redirect_uri"])
		if pending.RedirectURI != "" {
			redirectURI = pending.RedirectURI
		}
	}
	s.mu.Unlock()
	if !ok {
		connectorWriteFail(w, 409, "invalid_state", "授权 state 无效或已过期，请重新调用 authorize 生成新的授权链接")
		return
	}
	var req *http.Request
	if id == "github" {
		if clientID == "" {
			connectorWriteFail(w, 409, "missing_client_id", "GitHub OAuth 缺 client_id：请在连接器配置中填写 Client ID 或设置环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID。")
			return
		}
		if clientSecret == "" {
			connectorWriteFail(w, 409, "missing_client_secret", "GitHub OAuth 回调缺少 client_secret：请在连接器配置中填写 OAuth Client Secret，或设置环境变量 YANBAN_GITHUB_OAUTH_CLIENT_SECRET；也可改用 oauth_device_start（Device Flow）或 Personal Access Token。")
			return
		}
		form := url.Values{"client_id": {clientID}, "client_secret": {clientSecret}, "code": {code}}
		if redirectURI != "" {
			form.Set("redirect_uri", redirectURI)
		}
		req, e = http.NewRequestWithContext(ctx, "POST", tokenURL, strings.NewReader(form.Encode()))
		if e != nil {
			connectorWriteFail(w, 500, "invalid_config", "OAuth 令牌端点 URL 不合法")
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		if appID == "" {
			connectorWriteFail(w, 409, "missing_app_id", "腾讯文档 OAuth 缺 app_id：请在连接器配置中填写 AppID。")
			return
		}
		if tokenURL == "" {
			connectorWriteFail(w, 409, "missing_token_url", "腾讯文档 OAuth 缺 token_url：请把开放平台令牌交换端点 URL 填到连接器配置（官方端点 https://docs.qq.com/oauth/v2/token）。")
			return
		}
		if clientSecret == "" {
			connectorWriteFail(w, 409, "missing_client_secret", "腾讯文档 OAuth 缺 client_secret：请在连接器配置中填写应用密钥。")
			return
		}
		u, pe := url.Parse(tokenURL)
		if pe != nil || u.Host == "" {
			connectorWriteFail(w, 400, "invalid_token_url", "腾讯文档 token_url 不是合法 URL")
			return
		}
		qs := u.Query()
		qs.Set("grant_type", "authorization_code")
		qs.Set("client_id", appID)
		qs.Set("client_secret", clientSecret)
		qs.Set("code", code)
		if redirectURI != "" {
			qs.Set("redirect_uri", redirectURI)
		}
		u.RawQuery = qs.Encode()
		req, e = http.NewRequestWithContext(ctx, "GET", u.String(), nil)
		if e != nil {
			connectorWriteFail(w, 500, "invalid_config", "OAuth 令牌端点 URL 不合法")
			return
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "yanban-desktop")
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		connectorWriteFail(w, 502, "network_error", "无法连接 OAuth 令牌端点："+connectorRedact(e.Error(), clientSecret))
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	text := connectorRedact(string(body), clientSecret)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		connectorWriteFail(w, 502, "oauth_upstream_error", fmt.Sprintf("OAuth 令牌端点返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(text, 200)))
		return
	}
	var tok struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int    `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(body, &tok) != nil || tok.Error != "" || tok.AccessToken == "" {
		msg := tok.ErrorDescription
		if msg == "" {
			msg = tok.Error
		}
		if msg == "" {
			msg = connectorTruncate(text, 200)
		}
		connectorWriteFail(w, 502, "oauth_exchange_failed", "OAuth 令牌交换失败："+msg)
		return
	}
	if id == "tencent-docs" {
		tokErr := connectorRedact(string(body), clientSecret)
		if tokErr == "" {
			tokErr = connectorRedact(string(body), "")
		}
		var tdTok struct {
			AccessToken      string `json:"access_token"`
			RefreshToken     string `json:"refresh_token"`
			TokenType        string `json:"token_type"`
			ExpiresIn        int    `json:"expires_in"`
			Scope            string `json:"scope"`
			UserID           string `json:"user_id"`
			OpenID           string `json:"open_id"`
			Error            string `json:"error"`
			ErrorCode        any    `json:"error_code"`
			ErrorDescription string `json:"error_description"`
			Message          string `json:"message"`
		}
		if json.Unmarshal(body, &tdTok) != nil || tdTok.AccessToken == "" {
			msg := tdTok.ErrorDescription
			if msg == "" {
				msg = tdTok.Error
			}
			if msg == "" {
				msg = tdTok.Message
			}
			if msg == "" && tdTok.ErrorCode != nil {
				msg = fmt.Sprint(tdTok.ErrorCode)
			}
			if msg == "" {
				msg = connectorTruncate(tokErr, 200)
			}
			connectorWriteFail(w, 502, "oauth_exchange_failed", "腾讯文档 OAuth 令牌交换失败："+connectorRedact(msg, clientSecret))
			return
		}
		openID := strings.TrimSpace(tdTok.UserID)
		if openID == "" {
			openID = strings.TrimSpace(tdTok.OpenID)
		}
		secrets := map[string]string{"access_token": tdTok.AccessToken}
		if strings.TrimSpace(tdTok.RefreshToken) != "" {
			secrets["refresh_token"] = tdTok.RefreshToken
		}
		values := map[string]string{connectorAuthSourceKey: "oauth"}
		if openID != "" {
			values["open_id"] = openID
		}
		if tdTok.ExpiresIn > 0 {
			values[connectorTokenExpiresKey] = fmt.Sprintf("%d", s.clock().UnixMilli()+int64(tdTok.ExpiresIn)*1000)
		}
		view, e := s.storeOAuthSecrets(id, secrets, values)
		if e != nil {
			connectorWriteFail(w, 500, "save_failed", "授权成功但令牌保存失败："+connectorRedact(e.Error(), clientSecret))
			return
		}
		if openID == "" {
			connectorWriteJSON(w, 200, map[string]any{
				"ok": true, "status": "pending_authorization", "connected": false, "authorized": false,
				"connector_id": id, "connector": view,
				"next_step": "令牌已加密保存，但腾讯文档令牌响应未包含 user_id/open_id；请在连接器配置中补齐 open_id 后重试（不会假报已授权）",
			})
			return
		}
		connectorWriteJSON(w, 200, map[string]any{
			"ok": true, "status": "authorized", "connected": true, "authorized": true,
			"connector_id": id, "connector": view,
			"next_step": "令牌与 OpenID 已保存，可启用连接器并调用腾讯文档工具（list_docs/get_doc_content/get_file_metadata/create_doc/export_doc/export_progress）",
		})
		return
	}
	secrets := map[string]string{"token": tok.AccessToken}
	if strings.TrimSpace(tok.RefreshToken) != "" {
		secrets["refresh_token"] = tok.RefreshToken
	}
	values := map[string]string{connectorAuthSourceKey: "oauth"}
	if tok.ExpiresIn > 0 {
		values[connectorTokenExpiresKey] = fmt.Sprintf("%d", s.clock().UnixMilli()+int64(tok.ExpiresIn)*1000)
	}
	view, e := s.storeOAuthSecrets(id, secrets, values)
	if e != nil {
		connectorWriteFail(w, 500, "save_failed", "授权成功但令牌保存失败："+e.Error())
		return
	}
	connectorWriteJSON(w, 200, map[string]any{"ok": true, "status": "authorized", "connected": true, "authorized": true, "connector_id": id, "connector": view, "next_step": "令牌已加密保存，可启用连接器并调用工具"})
}

func (s *connectorStore) handleCallTool(w http.ResponseWriter, ctx context.Context, q connectorRequest) {
	id := strings.TrimSpace(q.ID)
	tool := strings.TrimSpace(q.Tool)
	if id == "" || tool == "" {
		connectorWriteFail(w, 400, "invalid_request", "id 与 tool 不能为空")
		return
	}
	// BATCH16: 桌面连接器 HTTP 调用同样受权限档约束（任务级 > 全局；未设置默认 allow_all）。
	if !connectorToolIsReadOnly(tool, q.Args) {
		mode, source := permAllowAll, "default"
		taskID := strings.TrimSpace(q.TaskID)
		if taskID != "" && s.permissionForTask != nil {
			mode, source = s.permissionForTask(taskID)
		} else if s.prefs != nil {
			m, err := s.prefs.permissionMode()
			if err != nil {
				mode, source = permReadonly, "global_fail_closed"
			} else if n, ok := normalizePermission(m); ok {
				mode, source = n, "global"
			}
		}
		if mode == permReadonly {
			connectorWriteJSON(w, 403, map[string]any{
				"ok": false, "status": "blocked_by_policy", "blocked": true, "executed": false, "authorized": false,
				"error_code": "permission_readonly", "reason": "permission_readonly", "permission": mode,
				"permission_source": source, "connector_id": id, "tool": tool,
				"next_action": "change_permission",
				"next_step":   "当前权限为只读，写类连接器工具被拒绝且未产生任何副作用；请将权限切换为「全部允许」或「操作前确认」后重试",
			})
			return
		}
		if mode == permAsk {
			if s.approvals == nil {
				connectorWriteJSON(w, 503, map[string]any{
					"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_store_unavailable",
					"reason": "approval_store_unavailable", "permission": mode, "permission_source": source,
					"connector_id": id, "tool": tool, "next_action": "retry",
					"next_step": "审批存储不可用，写类连接器工具未挂起也未执行；请重启研伴后重试",
				})
				return
			}
			approvalTask := taskID
			if approvalTask == "" {
				approvalTask = "desktop"
			}
			rec, err := s.approvals.Create(approvalTask, id, tool, q.Args, mode)
			if err != nil {
				connectorWriteJSON(w, 500, map[string]any{
					"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_create_failed",
					"reason": "approval_create_failed", "permission": mode, "permission_source": source,
					"connector_id": id, "tool": tool, "next_action": "retry",
					"next_step": "审批挂起失败，写类连接器工具未执行：" + limitRunes(err.Error(), 160),
				})
				return
			}
			connectorWriteJSON(w, 200, map[string]any{
				"ok": true, "status": "waiting_approval", "executed": false, "authorized": true,
				"connector_id": id, "tool": tool, "approval_id": rec.ID, "expires_at_ms": rec.ExpiresAtMS,
				"args_summary": rec.ArgsSummary, "permission": mode, "permission_source": source,
				"next_action": "approve_or_deny",
				"next_step":   "写类连接器工具已挂起等待主人确认；请在 10 分钟内调用 mini_task_approval_decide（approve/deny）或 POST /migration/wechat/tasks/approval；超时自动取消且不执行",
			})
			return
		}
	}
	out, e := s.executeTool(ctx, id, tool, q.Args)
	if e != nil {
		if e.Error() == "connector not found" {
			connectorWriteFail(w, 404, "not_found", "connector not found")
			return
		}
		connectorWriteFail(w, 500, "tool_failed", "连接器工具调用失败："+e.Error())
		return
	}
	connectorWriteJSON(w, 200, out)
}
