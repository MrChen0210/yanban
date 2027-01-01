package main

// 腾讯云 SES 邮件连接器（tencent-ses）：
// 密钥（邮箱访问令牌 access_token）仅通过 DPAPI 加密落盘，调用时以 Authorization: Bearer 发送给云端 yanbanSesMail。
// 发信走云端 SES API（Simple base64 / 通用模板自动回退），收信读取 SES 回调已入库的收件箱。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultSesMailEndpoint = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanSesMail"

func sesMailEndpoint(s *connectorStore, st connectorState) (string, error) {
	raw := strings.TrimSpace(st.Values["endpoint"])
	if raw == "" && s != nil && s.getenv != nil {
		raw = strings.TrimSpace(s.getenv("YANBAN_SES_MAIL_ENDPOINT"))
	}
	if raw == "" {
		raw = defaultSesMailEndpoint
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("endpoint 必须是合法的云服务地址")
	}
	if u.Scheme != "https" {
		isLoopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
		if u.Scheme != "http" || !isLoopback {
			return "", errors.New("云服务地址必须使用 https（本机回环测试除外）")
		}
	}
	return raw, nil
}

func sesStringList(v any) []string {
	out := []string{}
	switch t := v.(type) {
	case string:
		for _, part := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\n' }) {
			p := strings.TrimSpace(part)
			if p != "" {
				out = append(out, p)
			}
		}
	case []any:
		for _, item := range t {
			p := strings.TrimSpace(fmt.Sprint(item))
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (s *connectorStore) callTencentSESTool(ctx context.Context, st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	token := strings.TrimSpace(creds["access_token"])
	if token == "" {
		return nil, connectorToolFail("pending_authorization", "缺少邮箱访问令牌（access_token）", "在腾讯云 SES 邮件连接器配置中填写并保存 access_token")
	}
	endpoint, err := sesMailEndpoint(s, st)
	if err != nil {
		return nil, connectorToolFail("invalid_config", err.Error(), "检查连接器 endpoint 配置或留空使用默认云服务")
	}

	payload := map[string]any{}
	switch tool {
	case "send", "send_email", "send_mail":
		to := strings.TrimSpace(fmt.Sprint(args["to"]))
		if to == "" || to == "<nil>" {
			return nil, connectorToolFail("invalid_args", "缺少收件人 to", `传入 args:{"to":"name@example.com","subject":"标题","body":"正文"}`)
		}
		subject := strings.TrimSpace(fmt.Sprint(args["subject"]))
		if subject == "<nil>" {
			subject = ""
		}
		text := ""
		if v, ok := args["text"].(string); ok {
			text = v
		} else if v, ok := args["body"].(string); ok {
			text = v
		}
		html, _ := args["html"].(string)
		code := ""
		switch cv := args["code"].(type) {
		case string:
			code = strings.TrimSpace(cv)
		case float64:
			code = strconv.FormatFloat(cv, 'f', -1, 64)
		case int:
			code = strconv.Itoa(cv)
		}
		if code != "" {
			payload["code"] = code
			if subject == "" {
				subject = "研伴邮箱验证码"
			}
			if text == "" && html == "" {
				text = "您的验证码是 " + code + "，5 分钟内有效。请勿泄露给他人。"
			}
		}
		if text == "" && html == "" {
			return nil, connectorToolFail("invalid_args", "邮件正文为空：body/text、html 或 code 至少填一项", "补充验证码 code 或邮件正文后重试")
		}
		if strings.ContainsAny(subject, "\r\n") {
			return nil, connectorToolFail("invalid_args", "邮件主题不能包含换行", "去掉主题中的换行符")
		}
		payload["action"] = "send"
		payload["to"] = to
		payload["subject"] = subject
		payload["text"] = text
		if html != "" {
			payload["html"] = html
		}
		if v, ok := args["reply_to"].(string); ok && strings.TrimSpace(v) != "" {
			payload["reply_to"] = strings.TrimSpace(v)
		}
		if strings.TrimSpace(st.Values["from_address"]) != "" {
			payload["from"] = strings.TrimSpace(st.Values["from_address"])
		}
		if v, ok := args["template_id"].(string); ok && strings.TrimSpace(v) != "" {
			payload["template_id"] = strings.TrimSpace(v)
		}
	case "list_emails", "list", "inbox":
		payload["action"] = "list"
		for _, k := range []string{"limit", "offset", "unread_only"} {
			if v, ok := args[k]; ok {
				payload[k] = v
			}
		}
		kw := ""
		if v, ok := args["keyword"].(string); ok {
			kw = v
		} else if v, ok := args["query"].(string); ok {
			kw = v
		}
		if strings.TrimSpace(kw) != "" {
			payload["keyword"] = strings.TrimSpace(kw)
		}
	case "read_email", "read", "get_email":
		id := strings.TrimSpace(fmt.Sprint(args["id"]))
		if id == "" || id == "<nil>" {
			return nil, connectorToolFail("invalid_args", "缺少邮件 id", "先调用 list_emails 获取邮件 id 再读取正文")
		}
		payload["action"] = "read"
		payload["id"] = id
	case "mark_read":
		ids := sesStringList(args["ids"])
		if len(ids) == 0 {
			if id := strings.TrimSpace(fmt.Sprint(args["id"])); id != "" && id != "<nil>" {
				ids = []string{id}
			}
		}
		if len(ids) == 0 {
			return nil, connectorToolFail("invalid_args", "缺少要标记已读的邮件 ids", "传入邮件 id 数组，例如 {\"ids\":[\"m_xxx\"]}")
		}
		payload["action"] = "mark_read"
		payload["ids"] = ids
	case "delete_email", "delete":
		ids := sesStringList(args["ids"])
		if len(ids) == 0 {
			if id := strings.TrimSpace(fmt.Sprint(args["id"])); id != "" && id != "<nil>" {
				ids = []string{id}
			}
		}
		if len(ids) == 0 {
			return nil, connectorToolFail("invalid_args", "缺少要删除的邮件 ids", "传入邮件 id 数组，例如 {\"ids\":[\"m_xxx\"]}")
		}
		payload["action"] = "delete"
		payload["ids"] = ids
	case "check_connection", "check", "config":
		payload["action"] = "config"
	default:
		return nil, connectorToolFail("unsupported_tool", "腾讯云 SES 邮件不支持工具 "+tool, "可用工具："+connectorToolNames("tencent-ses"))
	}

	// 部分 CloudBase 网关会把 JSON body 拍平后直接作为函数入参，Authorization 头不一定透传；
	// 除 Bearer 头外同时携带 token 字段，云函数侧两种方式都认。
	payload["token"] = token
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, connectorToolFail("invalid_args", "参数序列化失败："+err.Error(), "检查参数类型")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, connectorToolFail("invalid_config", "构造云函数请求失败："+err.Error(), "检查 endpoint 配置")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: 65 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, connectorToolFail("network_error", "无法连接邮箱云服务："+connectorRedact(err.Error(), token), "检查网络连接或 endpoint 是否可达，确认 yanbanSesMail 已部署")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, connectorToolFail("network_error", "读取云服务响应失败："+connectorRedact(err.Error(), token), "稍后重试")
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil, connectorToolFailHTTP(resp.StatusCode, "cloud_error", fmt.Sprintf("邮箱云服务返回非 JSON（HTTP %d）", resp.StatusCode), "检查 endpoint 是否指向已部署的 yanbanSesMail 云函数")
	}
	okVal, hasOK := m["ok"].(bool)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (hasOK && !okVal) {
		code := "cloud_error"
		msg := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
		if eObj, ok := m["error"].(map[string]any); ok {
			if c, ok := eObj["code"].(string); ok && c != "" {
				code = strings.ToLower(c)
			}
			if mm, ok := eObj["message"].(string); ok && mm != "" {
				msg = mm
			}
		}
		if msg == "" || len(msg) > 400 {
			msg = connectorTruncate(msg, 400)
		}
		msg = connectorRedact(msg, token)
		next := "查看云函数日志或检查 SES 环境变量配置"
		switch code {
		case "unauthorized":
			next = "确认桌面端 access_token 与云端 yanbanSesMail 环境变量 MAIL_ACCESS_TOKEN 一致"
		case "ses_not_configured":
			next = "给云端 yanbanSesMail 配置 SES_SECRET_ID 与 SES_SECRET_KEY 环境变量后重试"
		case "ses_template_required":
			next = "在 SES 控制台创建并审核通过通用正文模板，配置云端 SES_GENERIC_TEMPLATE_ID"
		case "network_error":
			next = "检查云函数出网与 SES 服务状态"
		}
		tf := connectorToolFailHTTP(resp.StatusCode, code, msg, next)
		return nil, tf
	}
	delete(m, "ok")
	return m, nil
}
