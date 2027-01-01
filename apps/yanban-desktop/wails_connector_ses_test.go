package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTencentSESConnectorEndToEndMockCloud(t *testing.T) {
	const token = "ses-test-token-0123456789abcdef0123456789abcdef0123456789"
	var gotAuth, gotEndpointPath string
	var lastBody map[string]any

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotEndpointPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		action, _ := lastBody["action"].(string)
		if gotAuth != "Bearer "+token {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"UNAUTHORIZED","message":"令牌无效"}}`))
			return
		}
		switch action {
		case "config":
			_, _ = w.Write([]byte(`{"ok":true,"configured":true,"sesConfigured":true,"from":"noreply@mail.hebiace.xyz","callbackUrl":"https://example.com/yanbanSesMail?action=inbound&key=masked","stats":{"total":2,"unread":1}}`))
		case "send":
			_, _ = w.Write([]byte(`{"ok":true,"accepted":true,"messageId":"mid-ses-001","mode":"simple"}`))
		case "list":
			_, _ = w.Write([]byte(`{"ok":true,"total":1,"unread":1,"items":[{"id":"m_abc","from":"a@b.com","subject":"Hi","snippet":"hello","receivedAtMs":1700000000000,"read":false,"attachmentCount":0,"hasHtml":false}]}`))
		case "read":
			_, _ = w.Write([]byte(`{"ok":true,"item":{"id":"m_abc","from":"a@b.com","subject":"Hi","text":"full body content","read":true}}`))
		default:
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"UNKNOWN_ACTION","message":"bad action"}}`))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	s := &connectorStore{
		path:       filepath.Join(dir, "connectors-state.json"),
		getenv:     func(string) string { return "" },
		httpClient: srv.Client(),
	}

	// 未配置时调用如实返回 pending_authorization，不发假成功。
	pending, err := s.executeTool(t.Context(), "tencent-ses", "list_emails", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("pending err: %v", err)
	}
	if pending["status"] != "pending_authorization" || pending["executed"] != false {
		t.Fatalf("expected pending_authorization, got %#v", pending)
	}

	cfgBody, _ := json.Marshal(map[string]any{
		"action": "configure", "id": "tencent-ses",
		"values": map[string]string{"access_token": token, "endpoint": srv.URL, "from_address": "noreply@mail.hebiace.xyz"},
	})
	if w := connectorCall(t, s, string(cfgBody)); w.Code != 200 {
		t.Fatalf("configure failed: %d %s", w.Code, w.Body.String())
	}
	if _, e := os.Stat(filepath.Join(dir, "connector-credentials.dpapi")); e != nil {
		t.Fatalf("DPAPI credential file missing: %v", e)
	}
	// 状态文件不能包含明文令牌
	stateRaw, _ := os.ReadFile(s.path)
	if strings.Contains(string(stateRaw), token) {
		t.Fatalf("plaintext token leaked into connectors-state.json")
	}

	// 启用连接器
	if w := connectorCall(t, s, `{"action":"toggle","id":"tencent-ses","enabled":true}`); w.Code != 200 {
		t.Fatalf("toggle failed: %d %s", w.Code, w.Body.String())
	}

	// 发信
	sendOut, err := s.executeTool(t.Context(), "tencent-ses", "send_email", json.RawMessage(`{"to":"friend@example.com","subject":"Subject1","body":"hello world"}`))
	if err != nil || sendOut["status"] != "executed" {
		t.Fatalf("send_email failed: err=%v out=%#v", err, sendOut)
	}
	if gotAuth != "Bearer "+token || gotEndpointPath != "/" {
		t.Fatalf("unexpected auth header or path: %q %q", gotAuth, gotEndpointPath)
	}
	if lastBody["to"] != "friend@example.com" || lastBody["from"] != "noreply@mail.hebiace.xyz" || lastBody["action"] != "send" {
		t.Fatalf("unexpected send payload: %#v", lastBody)
	}
	res, _ := sendOut["result"].(map[string]any)
	if res == nil || res["messageId"] != "mid-ses-001" {
		t.Fatalf("unexpected send result: %#v", sendOut["result"])
	}

	// 收件箱列表与正文读取（走 handleCallTool HTTP 入口）
	wList := connectorCall(t, s, `{"action":"call_tool","id":"tencent-ses","tool":"list_emails","args":{"limit":10}}`)
	if wList.Code != 200 {
		t.Fatalf("list_emails http failed: %d %s", wList.Code, wList.Body.String())
	}
	var listWrap struct {
		Status string         `json:"status"`
		Result map[string]any `json:"result"`
	}
	if json.Unmarshal(wList.Body.Bytes(), &listWrap) != nil || listWrap.Status != "executed" || listWrap.Result["total"] != float64(1) {
		t.Fatalf("unexpected list response: %s", wList.Body.String())
	}

	readOut, err := s.executeTool(t.Context(), "tencent-ses", "read_email", json.RawMessage(`{"id":"m_abc"}`))
	if err != nil || readOut["status"] != "executed" {
		t.Fatalf("read_email failed: err=%v out=%#v", err, readOut)
	}
}

func TestTencentSESCloudErrorDoesNotLeakToken(t *testing.T) {
	const token = "super-secret-mail-token-999999"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(502)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"SES_TEMPLATE_REQUIRED","message":"当前 SES 账号仅允许模板发信"}}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	s := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client()}
	cfg := `{"action":"configure","id":"tencent-ses","values":{"access_token":"` + token + `","endpoint":"` + srv.URL + `"}}`
	if w := connectorCall(t, s, cfg); w.Code != 200 {
		t.Fatalf("configure failed: %s", w.Body.String())
	}
	_ = connectorCall(t, s, `{"action":"toggle","id":"tencent-ses","enabled":true}`)
	out, err := s.executeTool(t.Context(), "tencent-ses", "send_email", json.RawMessage(`{"to":"a@b.com","subject":"s","body":"hi there"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), token) {
		t.Fatalf("token leaked in failure output: %s", string(b))
	}
	if out["status"] != "failed" || out["reason"] != "ses_template_required" {
		t.Fatalf("unexpected failure shape: %#v", out)
	}
}
