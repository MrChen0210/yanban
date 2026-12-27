package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestTencentDocsBusinessToolsMockTLS(t *testing.T) {
	const token = "td_access_token_secret_9876"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Access-Token") != token || r.Header.Get("Client-Id") != "app-9" || r.Header.Get("Open-Id") != "open-9" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"ret":37019,"msg":"token invalid"}`)
			return
		}
		switch {
		case r.URL.Path == "/openapi/drive/v2/folders" && r.Method == "GET":
			if r.URL.Query().Get("sortType") != "browse" || r.URL.Query().Get("start") != "0" || r.URL.Query().Get("limit") != "5" || r.URL.Query().Get("asc") != "1" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"ret":-1,"msg":"bad query"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"msg":"ok","data":{"next":0,"list":[{"ID":"f-1","title":"地下水氟报告","type":"doc","url":"https://docs.qq.com/doc/f-1"}]}}`)
		case r.URL.Path == "/openapi/drive/v2/folders/folder-9" && r.Method == "GET":
			fmt.Fprint(w, `{"ret":0,"data":{"next":0,"list":[{"ID":"f-2","title":"文件夹内文档","type":"sheet"}]}}`)
		case r.URL.Path == "/openapi/drive/v2/folders/denied" && r.Method == "GET":
			fmt.Fprint(w, `{"ret":37019,"msg":"token invalid for tab"}`)
		case r.URL.Path == "/openapi/doc/v3/file-1" && r.Method == "GET":
			fmt.Fprint(w, `{"document":{"type":"Document","children":[{"type":"Paragraph","children":[{"type":"Text","text":"这是腾讯文档正文"}]},{"type":"Paragraph","children":[{"type":"Text","text":"第二段内容"}]}]},"version":7}`)
		case r.URL.Path == "/openapi/drive/v2/files/file-1/metadata" && r.Method == "GET":
			fmt.Fprint(w, `{"ret":0,"data":{"ID":"file-1","title":"元数据标题","type":"doc"}}`)
		case r.URL.Path == "/openapi/drive/v2/files" && r.Method == "POST":
			_ = r.ParseForm()
			if r.Form.Get("title") != "新建中文文档" || r.Form.Get("type") != "doc" || r.Form.Get("folderID") != "folder-9" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"ret":-1,"msg":"bad create form"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"data":{"ID":"new-file-1","title":"新建中文文档","type":"doc"}}`)
		case r.URL.Path == "/openapi/drive/v2/files/file-1/async-export" && r.Method == "POST":
			_ = r.ParseForm()
			if r.Form.Get("exportType") != "pdf" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"ret":-1,"msg":"bad export type"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"data":{"operationID":"op-123"}}`)
		case r.URL.Path == "/openapi/drive/v2/files/file-1/export-progress" && r.Method == "GET":
			if r.URL.Query().Get("operationID") != "op-123" {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"ret":-1,"msg":"bad operation id"}`)
				return
			}
			fmt.Fprint(w, `{"ret":0,"data":{"progress":100,"url":"https://docs.qq.com/export/temp-download"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := &connectorStore{
		path:               filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv:             func(string) string { return "" },
		httpClient:         srv.Client(),
		tencentDocsAPIBase: srv.URL,
	}
	// 未配置/无令牌：pending_authorization 与下一步，不执行网络
	w := connectorCall(t, s, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"pending_authorization"`) || !strings.Contains(w.Body.String(), `"executed":false`) || !strings.Contains(w.Body.String(), "next_step") {
		t.Fatalf("no token pending: %d %s", w.Code, w.Body)
	}
	if w = connectorCall(t, s, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-9","open_id":"open-9","access_token":"`+token+`"}}`); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
	enableFixtureConnector(t, s, "tencent-docs")
	if c := connectorFind(t, connectorList(t, s), "tencent-docs"); !c.Authorized || c.AuthorizationStatus != "authorized" || len(c.Tools) != 6 {
		t.Fatalf("td configured view: %+v", c)
	}
	call := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		return connectorCall(t, s, body)
	}
	// list_docs: 我的文档 + 文件夹
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"list_docs","args":{"start":0,"limit":5,"sort_type":"browse","asc":true}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"executed"`) || !strings.Contains(w.Body.String(), "地下水氟报告") || strings.Contains(w.Body.String(), token) {
		t.Fatalf("list_docs: %d %s", w.Code, w.Body)
	}
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"list_docs","args":{"folder_id":"folder-9"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "文件夹内文档") {
		t.Fatalf("list_docs folder: %d %s", w.Code, w.Body)
	}
	// get_doc_content + 纯文本提取
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"get_doc_content","args":{"file_id":"file-1"}}`)
	var docResp struct {
		Status string `json:"status"`
		Result struct {
			Data map[string]any `json:"data"`
			Text string         `json:"text"`
		} `json:"result"`
	}
	if json.Unmarshal(w.Body.Bytes(), &docResp) != nil || w.Code != 200 || docResp.Status != "executed" || !strings.Contains(docResp.Result.Text, "这是腾讯文档正文") || !strings.Contains(docResp.Result.Text, "第二段内容") {
		t.Fatalf("get_doc_content: %d %s", w.Code, w.Body)
	}
	// metadata
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"get_file_metadata","args":{"file_id":"file-1"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "元数据标题") {
		t.Fatalf("metadata: %d %s", w.Code, w.Body)
	}
	// create_doc（中文标题 + 文件夹）
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"create_doc","args":{"title":"新建中文文档","type":"doc","folder_id":"folder-9"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "new-file-1") {
		t.Fatalf("create_doc: %d %s", w.Code, w.Body)
	}
	// 非法参数人话报错
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"create_doc","args":{"title":"一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十","type":"doc"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"invalid_args"`) || !strings.Contains(w.Body.String(), `"executed":false`) {
		t.Fatalf("create_doc long title: %d %s", w.Code, w.Body)
	}
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"create_doc","args":{"title":"ok","type":"exe"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"invalid_args"`) {
		t.Fatalf("create_doc bad type: %d %s", w.Code, w.Body)
	}
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"get_doc_content","args":{"file_id":"../etc"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"invalid_args"`) {
		t.Fatalf("bad file id: %d %s", w.Code, w.Body)
	}
	// export_doc -> export_progress
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"export_doc","args":{"file_id":"file-1","export_type":"pdf"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "op-123") {
		t.Fatalf("export_doc: %d %s", w.Code, w.Body)
	}
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"export_progress","args":{"file_id":"file-1","operation_id":"op-123"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://docs.qq.com/export/temp-download") || !strings.Contains(w.Body.String(), `"progress":100`) {
		t.Fatalf("export_progress: %d %s", w.Code, w.Body)
	}
	// 上游业务错误：failed + 脱敏 + 下一步
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"list_docs","args":{"folder_id":"denied"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), `"reason":"tencent_docs_api_error"`) || !strings.Contains(w.Body.String(), "37019") || strings.Contains(w.Body.String(), token) || !strings.Contains(w.Body.String(), "next_step") {
		t.Fatalf("upstream error: %d %s", w.Code, w.Body)
	}
	// 未知工具
	w = call(`{"action":"call_tool","id":"tencent-docs","tool":"delete_everything"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reason":"unsupported_tool"`) {
		t.Fatalf("unsupported tool: %d %s", w.Code, w.Body)
	}
}
