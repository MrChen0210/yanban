package main

// 腾讯文档连接器业务 API 工具（官方 OpenAPI v2/v3）：
//   GET  /openapi/drive/v2/folders[/{folderID}]           文档列表
//   GET  /openapi/doc/v3/{fileId}                         读取文档正文结构树
//   GET  /openapi/drive/v2/files/{fileID}/metadata        文档元数据
//   POST /openapi/drive/v2/files                          新建文档
//   POST /openapi/drive/v2/files/{fileID}/async-export    发起异步导出
//   GET  /openapi/drive/v2/files/{fileID}/export-progress 查询导出进度/临时链接
// 鉴权：请求头 Access-Token / Client-Id / Open-Id（来自 OAuth 回调的 user_id）。
// 无令牌或缺 app_id/open_id 时由 connectorAuthState 返回 pending_authorization；
// 上游错误统一脱敏（不泄漏令牌/密钥）并给出下一步。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *connectorStore) tencentDocsAPIBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.tencentDocsAPIBase), "/"); v != "" {
		return v
	}
	return "https://docs.qq.com"
}

func tencentDocsBoolArg(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok {
		return def
	}
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "true", "yes":
			return true
		case "0", "false", "no":
			return false
		}
	}
	return def
}

func tencentDocsCleanID(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 256 || strings.ContainsAny(v, "/\\?#%") || strings.IndexFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", false
	}
	return v, true
}

// tencentDocNodeText extracts plain text from the v3 document Node tree.
func tencentDocNodeText(node map[string]any) string {
	var b strings.Builder
	var walk func(n map[string]any, depth int)
	walk = func(n map[string]any, depth int) {
		if n == nil || depth > 80 {
			return
		}
		typ, _ := n["type"].(string)
		if txt, ok := n["text"].(string); ok && txt != "" {
			b.WriteString(txt)
		}
		if kids, ok := n["children"].([]any); ok {
			for _, k := range kids {
				if child, ok := k.(map[string]any); ok {
					walk(child, depth+1)
				}
			}
		}
		switch typ {
		case "Paragraph", "Heading", "ListItem", "TableRow":
			b.WriteByte('\n')
		}
	}
	walk(node, 0)
	return strings.TrimSpace(b.String())
}

func tencentDocsCodeInt(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, e := x.Int64(); e == nil {
			return i, true
		}
		if f, e := x.Float64(); e == nil {
			return int64(f), true
		}
	case float64:
		return int64(x), true
	case int:
		return int64(x), true
	case int64:
		return x, true
	case string:
		if i, e := strconv.ParseInt(strings.TrimSpace(x), 10, 64); e == nil {
			return i, true
		}
	}
	return 0, false
}

func tencentDocsRateOrBusyFailure(status int, hdr http.Header, ret int64, codeStr, detail string) *connectorToolFailure {
	now := time.Now()
	low := strings.ToLower(detail)
	rateLimit := status == http.StatusTooManyRequests || codeStr == "400007" || ret == 400007 ||
		strings.Contains(low, "requests_over_limit") || strings.Contains(low, "too many requests") ||
		strings.Contains(low, "限频") || strings.Contains(low, "频率") || strings.Contains(low, "rate limit")
	if rateLimit {
		f := connectorRateLimitFailure(status, hdr, now, "tencent_docs_rate_limited", "腾讯文档 API", detail,
			"腾讯文档开放平台限流（HTTP 429/错误码 400007）：按 retry_after_seconds/reset 时间等待后手动重试，后端不会自动循环重试")
		if ret != 0 {
			f.UpstreamRet = int(ret)
		}
		return f
	}
	busy := status == http.StatusInternalServerError || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout ||
		codeStr == "400002" || codeStr == "400009" || codeStr == "400010" ||
		strings.Contains(low, "service unavailable") || strings.Contains(low, "internal error") || strings.Contains(low, "繁忙") || strings.Contains(low, "超时")
	if busy {
		f := connectorUpstreamBusyFailure(status, hdr, now, "tencent_docs_upstream_busy",
			fmt.Sprintf("腾讯文档 API 繁忙或暂不可用（HTTP %d，ret=%d）：%s", status, ret, connectorTruncate(detail, 200)),
			"腾讯文档上游繁忙/暂不可用（错误码 400002/400009/400010）：稍后按 retry_after_seconds 重试，后端不会自动循环重试")
		if ret != 0 {
			f.UpstreamRet = int(ret)
		}
		return f
	}
	return nil
}

func parseTencentDocsPayload(status int, body []byte, secrets ...string) (map[string]any, error) {
	return parseTencentDocsPayloadWithHeader(status, body, nil, secrets...)
}

func parseTencentDocsPayloadWithHeader(status int, body []byte, hdr http.Header, secrets ...string) (map[string]any, error) {
	redact := func(v string) string {
		for _, sec := range secrets {
			v = connectorRedact(v, sec)
		}
		return v
	}
	text := redact(string(body))
	var parsed any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	decodeErr := dec.Decode(&parsed)
	if decodeErr != nil {
		if f := tencentDocsRateOrBusyFailure(status, hdr, 0, "", text); f != nil {
			return nil, f
		}
		if status < 200 || status >= 300 {
			return nil, &connectorToolFailure{Reason: "tencent_docs_api_error", Message: fmt.Sprintf("腾讯文档 API 返回 HTTP %d：%s", status, connectorTruncate(text, 300)), Next: "检查令牌有效期、接口权限或稍后重试", HTTPStatus: status, Unauthorized: status == http.StatusUnauthorized}
		}
		return nil, connectorToolFail("invalid_response", "腾讯文档返回了无法解析的响应："+connectorTruncate(text, 200), "稍后重试或检查腾讯文档服务状态")
	}
	obj, isObj := parsed.(map[string]any)
	if isObj {
		if retVal, hasRet := obj["ret"]; hasRet {
			if i, ok := tencentDocsCodeInt(retVal); ok && i != 0 {
				msg, _ := obj["msg"].(string)
				msg = redact(msg)
				if f := tencentDocsRateOrBusyFailure(status, hdr, i, strconv.FormatInt(i, 10), text); f != nil {
					if f.Message != "" && msg != "" {
						f.Message = fmt.Sprintf("腾讯文档 API 错误 ret=%d（%s）：%s", i, f.Reason, connectorTruncate(msg, 200))
					}
					return nil, f
				}
				return nil, &connectorToolFailure{
					Reason: "tencent_docs_api_error", Message: fmt.Sprintf("腾讯文档 API 错误 ret=%d：%s", i, connectorTruncate(redact(msg), 200)),
					Next:       "检查 Access-Token/Client-Id/Open-Id 是否有效及接口权限 scope 后重试",
					HTTPStatus: status, UpstreamRet: int(i), Unauthorized: status == http.StatusUnauthorized || i == 37019 || i == 10313,
				}
			}
		}
		if _, hasRet := obj["ret"]; !hasRet {
			if codeVal, hasCode := obj["code"]; hasCode {
				badCode := false
				switch c := codeVal.(type) {
				case json.Number:
					badCode = c.String() != "0"
				case string:
					badCode = c != "" && c != "0" && !strings.EqualFold(c, "success")
				case float64:
					badCode = c != 0
				}
				if badCode {
					msg := connectorStringArg(obj, "message", "msg")
					msg = redact(msg)
					codeStr := fmt.Sprint(codeVal)
					retNum, _ := tencentDocsCodeInt(codeVal)
					if f := tencentDocsRateOrBusyFailure(status, hdr, retNum, codeStr, text); f != nil {
						return nil, f
					}
					// MCP 常见错误码：400007 限频、400010 内部错误、400012 OAuth 过期。
					return nil, &connectorToolFailure{
						Reason: "tencent_docs_api_error", Message: fmt.Sprintf("腾讯文档 API 错误 code=%v：%s", codeVal, connectorTruncate(msg, 200)),
						Next:       "检查 Access-Token/Client-Id/Open-Id 是否有效及接口权限 scope 后重试",
						HTTPStatus: status, Unauthorized: status == http.StatusUnauthorized || codeStr == "37019" || codeStr == "10313" || codeStr == "400006" || codeStr == "400012",
					}
				}
			}
		}
	}
	if status < 200 || status >= 300 {
		if f := tencentDocsRateOrBusyFailure(status, hdr, 0, "", text); f != nil {
			return nil, f
		}
		return nil, &connectorToolFailure{Reason: "tencent_docs_api_error", Message: fmt.Sprintf("腾讯文档 API 返回 HTTP %d：%s", status, connectorTruncate(text, 300)), Next: "检查令牌有效期、接口权限或稍后重试", HTTPStatus: status, Unauthorized: status == http.StatusUnauthorized}
	}
	if isObj {
		return map[string]any{"http_status": status, "data": obj}, nil
	}
	return map[string]any{"http_status": status, "data": parsed}, nil
}

func (s *connectorStore) tencentDocsCall(ctx context.Context, st connectorState, creds map[string]string,
	method, apiPath string, query url.Values, form url.Values) (map[string]any, error) {
	token := strings.TrimSpace(creds["access_token"])
	appID := strings.TrimSpace(st.Values["app_id"])
	openID := strings.TrimSpace(st.Values["open_id"])
	if token == "" || appID == "" || openID == "" {
		return nil, connectorToolFail("pending_authorization", "腾讯文档缺少 OAuth 令牌/AppID/OpenID，无法调用业务 API", "完成 authorize + oauth_callback 换取令牌并自动回填 open_id，或在配置中补齐 app_id/open_id")
	}
	base := s.tencentDocsAPIBaseValue()
	u, e := url.Parse(base + apiPath)
	if e != nil || u.Host == "" {
		return nil, connectorToolFail("invalid_config", "腾讯文档 API Base 不合法", "检查 tencentDocsAPIBase 或网络配置")
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	var bodyReader io.Reader
	if form != nil {
		bodyReader = strings.NewReader(form.Encode())
	}
	req, e := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if e != nil {
		return nil, connectorToolFail("invalid_config", "构造腾讯文档请求失败："+connectorRedact(e.Error(), token), "检查请求参数后重试")
	}
	req.Header.Set("Access-Token", token)
	req.Header.Set("Client-Id", appID)
	req.Header.Set("Open-Id", openID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "yanban-desktop")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, e := s.httpClientValue().Do(req)
	if e != nil {
		return nil, connectorToolFail("network_error", "无法连接腾讯文档 API："+connectorRedact(e.Error(), token), "检查网络/代理后重试")
	}
	defer resp.Body.Close()
	raw, truncated, e := connectorReadLimited(resp.Body, s.responseLimitValue())
	if e != nil {
		return nil, connectorToolFail("network_error", "读取腾讯文档响应失败："+connectorRedact(e.Error(), token), "稍后重试")
	}
	if truncated {
		// 返回体超限：优先尝试解析已截断部分；失败则明确响应过大，不假装完整。
		if out, pe := parseTencentDocsPayloadWithHeader(resp.StatusCode, raw, resp.Header, token); pe == nil && out != nil {
			out["response_truncated"] = true
			return out, nil
		}
		f := &connectorToolFailure{
			Reason: "response_too_large", Message: "腾讯文档响应超过大小上限已截断，无法解析完整结果",
			Next: "缩小查询范围或限制返回条数后重试", ResponseTruncated: true,
		}
		return nil, f
	}
	return parseTencentDocsPayloadWithHeader(resp.StatusCode, raw, resp.Header, token)
}

func attachTencentDocsPagination(out map[string]any, start, limit int) map[string]any {
	if out == nil {
		return out
	}
	dataObj, ok := out["data"].(map[string]any)
	if !ok {
		return out
	}
	payload := dataObj
	if inner, ok := dataObj["data"].(map[string]any); ok {
		payload = inner
	}
	listKeys := []string{"list", "files", "items", "docs"}
	var list []any
	key := ""
	for _, k := range listKeys {
		if arr, ok := payload[k].([]any); ok {
			key, list = k, arr
			break
		}
	}
	truncated := false
	if key != "" && len(list) > limit {
		list = list[:limit]
		payload[key] = list
		truncated = true
	}
	nextStart := 0
	hasMore := false
	source := "short_page"
	if nv, hasNext := payload["next"]; hasNext && nv != nil {
		if n, ok := tencentDocsCodeInt(nv); ok {
			source = "upstream_next"
			if n > 0 {
				nextStart = int(n)
				hasMore = true
			}
		}
	}
	if truncated {
		// 我们主动截断了超出 limit 的条目，必须如实标 has_more，即使上游 next=0。
		hasMore = true
		if nextStart <= 0 {
			nextStart = start + limit
		}
		if source == "short_page" {
			source = "truncated_to_limit"
		}
	}
	if source == "short_page" {
		if key != "" && limit > 0 && len(list) >= limit {
			hasMore = true
			nextStart = start + limit
			source = "page_full"
		}
	}
	out["start"] = start
	out["limit"] = limit
	out["has_more"] = hasMore
	out["item_count"] = len(list)
	pag := map[string]any{
		"start": start, "limit": limit, "has_more": hasMore,
		"item_count": len(list), "source": source,
	}
	if hasMore {
		out["next_start"] = nextStart
		out["next_page"] = nextStart
		pag["next_start"] = nextStart
		pag["next_page"] = nextStart
	} else {
		out["next_start"] = nil
		out["next_page"] = nil
		pag["next_start"] = nil
		pag["next_page"] = nil
	}
	out["pagination"] = pag
	return out
}

func (s *connectorStore) callTencentDocsTool(ctx context.Context, st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	base := s.tencentDocsAPIBaseValue()
	if _, e := url.Parse(base); e != nil {
		return nil, connectorToolFail("invalid_config", "腾讯文档 API Base 不合法", "检查 tencentDocsAPIBase 或网络配置")
	}
	switch tool {
	case "list_docs", "list":
		folder, _ := tencentDocsCleanID(connectorStringArg(args, "folder_id", "folderId", "folderID"))
		q := url.Values{}
		sortType := connectorStringArg(args, "sort_type", "sortType")
		if sortType == "" {
			sortType = "browse"
		}
		if len(sortType) > 40 || strings.IndexFunc(sortType, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, connectorToolFail("invalid_args", "sort_type 参数不合法", "省略或传入 browse/time 等官方排序字段")
		}
		q.Set("sortType", sortType)
		if tencentDocsBoolArg(args, "asc", false) {
			q.Set("asc", "1")
		} else {
			q.Set("asc", "0")
		}
		start := connectorIntArg(args, "start", 0, 0, 100000)
		limit := connectorIntArg(args, "limit", 20, 1, 100)
		q.Set("start", fmt.Sprintf("%d", start))
		q.Set("limit", fmt.Sprintf("%d", limit))
		apiPath := "/openapi/drive/v2/folders"
		if folder != "" {
			apiPath += "/" + url.PathEscape(folder)
		}
		out, e := s.tencentDocsCall(ctx, st, creds, "GET", apiPath, q, nil)
		if e != nil {
			return nil, e
		}
		return attachTencentDocsPagination(out, start, limit), nil

	case "get_doc_content", "read_doc", "get_document":
		fileID, ok := tencentDocsCleanID(connectorStringArg(args, "file_id", "fileId", "fileID", "id"))
		if !ok {
			return nil, connectorToolFail("invalid_args", "缺少合法的 file_id 参数", "传入 args:{\"file_id\":\"腾讯文档文件 ID\"}")
		}
		out, e := s.tencentDocsCall(ctx, st, creds, "GET", "/openapi/doc/v3/"+url.PathEscape(fileID), nil, nil)
		if e != nil {
			return nil, e
		}
		if obj, ok := out["data"].(map[string]any); ok {
			if doc, ok := obj["document"].(map[string]any); ok {
				out["text"] = tencentDocNodeText(doc)
			}
		}
		return out, nil

	case "get_file_metadata", "file_metadata", "metadata":
		fileID, ok := tencentDocsCleanID(connectorStringArg(args, "file_id", "fileId", "fileID", "id"))
		if !ok {
			return nil, connectorToolFail("invalid_args", "缺少合法的 file_id 参数", "传入 args:{\"file_id\":\"腾讯文档文件 ID\"}")
		}
		return s.tencentDocsCall(ctx, st, creds, "GET", "/openapi/drive/v2/files/"+url.PathEscape(fileID)+"/metadata", nil, nil)

	case "create_doc", "create":
		title := strings.TrimSpace(connectorStringArg(args, "title", "name"))
		if title == "" || utf8.RuneCountInString(title) > 36 {
			return nil, connectorToolFail("invalid_args", "title 必填且最长 36 个字符", "传入 args:{\"title\":\"文档标题\",\"type\":\"doc\"}")
		}
		typ := strings.ToLower(strings.TrimSpace(connectorStringArg(args, "type", "doc_type")))
		if typ == "" {
			typ = "doc"
		}
		switch typ {
		case "doc", "sheet", "form", "slide", "mind", "flowchart", "smartsheet", "addon":
		default:
			return nil, connectorToolFail("invalid_args", "type 不合法："+typ, "支持 doc/sheet/form/slide/mind/flowchart/smartsheet/addon")
		}
		form := url.Values{"title": {title}, "type": {typ}}
		if rawFolder := connectorStringArg(args, "folder_id", "folderId", "folderID"); rawFolder != "" {
			folder, ok := tencentDocsCleanID(rawFolder)
			if !ok {
				return nil, connectorToolFail("invalid_args", "folder_id 不合法", "传入官方文件夹 ID 或省略")
			}
			form.Set("folderID", folder)
		}
		if tv := strings.TrimSpace(connectorStringArg(args, "template_version", "templateVersion")); tv != "" {
			if len(tv) > 40 || strings.IndexFunc(tv, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
				return nil, connectorToolFail("invalid_args", "template_version 不合法", "省略或传入官方模板版本")
			}
			form.Set("templateVersion", tv)
		}
		return s.tencentDocsCall(ctx, st, creds, "POST", "/openapi/drive/v2/files", nil, form)

	case "export_doc", "async_export":
		fileID, ok := tencentDocsCleanID(connectorStringArg(args, "file_id", "fileId", "fileID", "id"))
		if !ok {
			return nil, connectorToolFail("invalid_args", "缺少合法的 file_id 参数", "传入 args:{\"file_id\":\"腾讯文档文件 ID\",\"export_type\":\"pdf\"}")
		}
		form := url.Values{}
		if et := strings.TrimSpace(connectorStringArg(args, "export_type", "exportType")); et != "" {
			if len(et) > 20 || strings.IndexFunc(et, func(r rune) bool { return r < 0x20 || r == 0x7f || r == ' ' }) >= 0 {
				return nil, connectorToolFail("invalid_args", "export_type 不合法", "省略或传入官方导出类型（如 pdf）")
			}
			form.Set("exportType", et)
		}
		return s.tencentDocsCall(ctx, st, creds, "POST", "/openapi/drive/v2/files/"+url.PathEscape(fileID)+"/async-export", nil, form)

	case "export_progress", "export_status":
		fileID, ok := tencentDocsCleanID(connectorStringArg(args, "file_id", "fileId", "fileID", "id"))
		if !ok {
			return nil, connectorToolFail("invalid_args", "缺少合法的 file_id 参数", "传入 args:{\"file_id\":\"腾讯文档文件 ID\",\"operation_id\":\"异步导出任务 ID\"}")
		}
		opID, ok := tencentDocsCleanID(connectorStringArg(args, "operation_id", "operationID", "operationId"))
		if !ok {
			return nil, connectorToolFail("invalid_args", "缺少合法的 operation_id 参数", "使用 export_doc 返回的 data.operationID 查询")
		}
		q := url.Values{"operationID": {opID}}
		out, e := s.tencentDocsCall(ctx, st, creds, "GET", "/openapi/drive/v2/files/"+url.PathEscape(fileID)+"/export-progress", q, nil)
		if e != nil {
			return nil, e
		}
		if obj, ok := out["data"].(map[string]any); ok {
			if data, ok := obj["data"].(map[string]any); ok {
				if u, ok := data["url"].(string); ok && u != "" {
					out["download_url"] = u
				}
				if p, ok := data["progress"]; ok {
					out["progress"] = p
				}
			}
		}
		return out, nil

	default:
		return nil, connectorToolFail("unsupported_tool", "腾讯文档不支持工具 "+tool, "可用工具："+connectorToolNames("tencent-docs"))
	}
}
