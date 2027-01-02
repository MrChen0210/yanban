package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnectorSecretsDPAPIReconcileAndClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	s := &connectorStore{path: path, getenv: func(string) string { return "" }}
	// 未配置 github：不假报可用
	c := connectorFind(t, connectorList(t, s), "github")
	if c.Configured || c.Authorized || c.AuthorizationStatus != "not_configured" || len(c.Tools) == 0 {
		t.Fatalf("github default view wrong: %+v", c)
	}
	// 保存真实 Token → DPAPI 加密落盘（状态文件/凭据文件均无明文）
	secret := "ghp_super_secret_token_wxyz"
	if w := connectorCall(t, s, `{"action":"configure","id":"github","values":{"token":"`+secret+`"}}`); w.Code != 200 || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("configure github token: %d %s", w.Code, w.Body)
	}
	c = connectorFind(t, connectorList(t, s), "github")
	if !c.Configured || !c.Authorized || c.AuthorizationStatus != "authorized" || c.Secrets["token"].Mask != "••••wxyz" {
		t.Fatalf("github token view: %+v", c)
	}
	stateRaw, _ := os.ReadFile(path)
	credRaw, e := os.ReadFile(filepath.Join(filepath.Dir(path), "connector-credentials.dpapi"))
	if e != nil || len(credRaw) == 0 || strings.Contains(string(stateRaw), secret) || strings.Contains(string(credRaw), secret) {
		t.Fatalf("secret leaked on disk: %v", e)
	}
	creds, e := s.readCredentials()
	if e != nil || creds["github"]["token"] != secret {
		t.Fatalf("dpapi credential roundtrip failed: %v %v", creds, e)
	}
	// 清空密钥 → 凭据删除、configured 变 false
	connectorCall(t, s, `{"action":"configure","id":"github","values":{"token":""}}`)
	if c = connectorFind(t, connectorList(t, s), "github"); c.Configured || c.Secrets["token"].Set {
		t.Fatalf("token clear failed: %+v", c)
	}
	if creds, _ = s.readCredentials(); len(creds["github"]) != 0 {
		t.Fatalf("cleared secret remained: %v", creds)
	}
	// 模拟上一批只存掩码、没有真实密钥的状态：不能被假认为已设置
	legacy := map[string]any{"qq-mail": map[string]any{"enabled": false, "values": map[string]string{"email": "a@qq.com"}, "secrets": map[string]any{"auth_code": map[string]any{"set": true, "mask": "••••1111"}}}}
	legacyRaw, _ := json.Marshal(legacy)
	legacyPath := filepath.Join(t.TempDir(), "connectors-state.json")
	_ = os.WriteFile(legacyPath, legacyRaw, 0600)
	ls := &connectorStore{path: legacyPath, getenv: func(string) string { return "" }}
	lc := connectorFind(t, connectorList(t, ls), "qq-mail")
	if lc.Configured || lc.Secrets["auth_code"].Set || lc.Authorized {
		t.Fatalf("mask-only legacy state was treated as real credential: %+v", lc)
	}
}

func TestConnectorGitHubRealAPIMockThroughEcosystem(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		if gotAuth != "Bearer ghp_test_token_1234" {
			http.Error(w, "bad auth", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			fmt.Fprint(w, `{"login":"octocat","id":1}`)
		case "/repos/octo/demo/issues":
			fmt.Fprint(w, `[{"number":7,"title":"real issue"}]`)
		default:
			http.Error(w, "not found", 404)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	s := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client(), githubAPIBase: srv.URL}
	if w := connectorCall(t, s, `{"action":"configure","id":"github","values":{"token":"ghp_test_token_1234"}}`); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
	// 直接 call_tool 走真实 HTTP 请求
	enableFixtureConnector(t, s, "github")
	w := connectorCall(t, s, `{"action":"call_tool","id":"github","tool":"get_user","args":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"executed"`) || !strings.Contains(w.Body.String(), `"login":"octocat"`) || strings.Contains(w.Body.String(), "ghp_test_token_1234") {
		t.Fatalf("call_tool get_user: %d %s", w.Code, w.Body)
	}
	if gotAuth != "Bearer ghp_test_token_1234" || gotPath != "/user" {
		t.Fatalf("request wrong: auth=%q path=%q", gotAuth, gotPath)
	}
	// ecosystem call_connector_tool 同样走真实调用（不再恒 pending）
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")}, s,
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	// 有真实凭据时 connect_connector 启用并返回 connected/authorized（不再恒 pending）
	if cv, ce := ecoAction(t, eco, "connect_connector", `{"connector_id":"github"}`); ce != nil {
		t.Fatal(ce)
	} else if cm := cv.(map[string]any); cm["status"] != "authorized" || cm["connected"] != true || cm["authorized"] != true || cm["enabled"] != true {
		t.Fatalf("connect authorized connector: %v", cm)
	}
	v, e := ecoAction(t, eco, "call_connector_tool", `{"connector_id":"github","tool":"list_issues","args":{"owner":"octo","repo":"demo","state":"all"}}`)
	if e != nil {
		t.Fatal(e)
	}
	m := v.(map[string]any)
	if m["status"] != "executed" || m["executed"] != true || m["authorized"] != true {
		t.Fatalf("ecosystem call: %v", m)
	}
	out, _ := json.Marshal(m)
	if !strings.Contains(string(out), "real issue") || !strings.Contains(string(out), `"http_status":200`) {
		t.Fatalf("real result missing: %s", out)
	}
	if !strings.Contains(gotPath, "/repos/octo/demo/issues") || !strings.Contains(gotAuth, "ghp_test_token_1234") {
		t.Fatalf("ecosystem request wrong: %q %q", gotAuth, gotPath)
	}
	// 参数不合法 → 如实失败，不执行
	w = connectorCall(t, s, `{"action":"call_tool","id":"github","tool":"get_repo","args":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), `"reason":"invalid_args"`) {
		t.Fatalf("invalid args: %d %s", w.Code, w.Body)
	}
	// 上游 401 → 如实失败并脱敏 Token
	s.httpClient = srv.Client()
	s.githubAPIBase = srv.URL
	srv2 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
	}))
	defer srv2.Close()
	s.githubAPIBase = srv2.URL
	s.httpClient = srv2.Client()
	w = connectorCall(t, s, `{"action":"call_tool","id":"github","tool":"get_user"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), `"reason":"github_api_error"`) || strings.Contains(w.Body.String(), "ghp_test_token_1234") {
		t.Fatalf("upstream failure: %d %s", w.Code, w.Body)
	}
}

func TestConnectorOAuthDeviceFlowAndCallback(t *testing.T) {
	var mu sync.Mutex
	polls := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/device/code":
			if r.Form.Get("client_id") != "Iv1.test" {
				fmt.Fprint(w, `{"error":"invalid_client"}`)
				return
			}
			fmt.Fprint(w, `{"device_code":"dev-123","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`)
		case "/login/oauth/access_token":
			if r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
				polls++
				if r.Form.Get("client_id") != "Iv1.test" || r.Form.Get("device_code") != "dev-123" {
					fmt.Fprint(w, `{"error":"bad_verification_code"}`)
					return
				}
				if polls == 1 {
					fmt.Fprint(w, `{"error":"authorization_pending","error_description":"pending"}`)
					return
				}
				fmt.Fprint(w, `{"access_token":"gho_device_token_9999","token_type":"bearer","scope":"repo"}`)
				return
			}
			if r.Form.Get("code") == "auth-code" && r.Form.Get("client_secret") == "sec-xyz" && r.Form.Get("client_id") == "Iv1.test" {
				fmt.Fprint(w, `{"access_token":"gho_callback_token_8888","token_type":"bearer"}`)
				return
			}
			fmt.Fprint(w, `{"error":"bad_verification_code"}`)
		case "/tencent/token":
			// 腾讯文档官方令牌端点：GET + query（grant_type/client_id/client_secret/code/redirect_uri）
			if r.Method == "GET" && r.Form.Get("grant_type") == "authorization_code" && r.Form.Get("client_id") == "app-1" && r.Form.Get("client_secret") == "sec-td" && r.Form.Get("code") == "td-code" && r.Form.Get("redirect_uri") == "https://example.com/cb" {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token":"td_token_7777","refresh_token":"td_refresh_6666","expires_in":7200,"scope":"scope.drive.readonly","token_type":"Bearer","user_id":"open-id-1234"}`)
				return
			}
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	s := &connectorStore{path: path, getenv: func(string) string { return "" }, httpClient: srv.Client(),
		githubDeviceCodeURL: srv.URL + "/login/device/code", githubTokenURL: srv.URL + "/login/oauth/access_token"}

	// 缺 client_id 如实报错（临时清空内置默认值，验证未配置时的兜底路径）
	oldBuiltin := githubOAuthClientIDDefault
	githubOAuthClientIDDefault = ""
	defer func() { githubOAuthClientIDDefault = oldBuiltin }()
	w := connectorCall(t, s, `{"action":"oauth_device_start","id":"github"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_client_id") || strings.Contains(w.Body.String(), "device_code") {
		t.Fatalf("device start missing client_id: %d %s", w.Code, w.Body)
	}
	connectorCall(t, s, `{"action":"configure","id":"github","values":{"client_id":"Iv1.test","redirect_uri":"https://example.com/cb"}}`)
	if c := connectorFind(t, connectorList(t, s), "github"); c.Authorized || c.AuthorizationStatus != "pending_authorization" || c.NextStep == "" {
		t.Fatalf("client_id only must stay pending: %+v", c)
	}
	// Device Flow: start -> pending -> authorized
	w = connectorCall(t, s, `{"action":"oauth_device_start","id":"github"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"user_code":"ABCD-1234"`) || !strings.Contains(w.Body.String(), `"device_code":"dev-123"`) {
		t.Fatalf("device start: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"verification_uri_complete":"https://github.com/login/device?user_code=ABCD-1234"`) {
		t.Fatalf("device start should carry verification_uri_complete with prefilled user_code: %s", w.Body)
	}
	w = connectorCall(t, s, `{"action":"oauth_device_poll","id":"github","device_code":"dev-123"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"pending_authorization"`) || !strings.Contains(w.Body.String(), "authorization_pending") {
		t.Fatalf("device poll pending: %d %s", w.Code, w.Body)
	}
	w = connectorCall(t, s, `{"action":"oauth_device_poll","id":"github","device_code":"dev-123"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"authorized"`) || !strings.Contains(w.Body.String(), `"connected":true`) {
		t.Fatalf("device poll authorized: %d %s", w.Code, w.Body)
	}
	if c := connectorFind(t, connectorList(t, s), "github"); !c.Authorized || c.AuthorizationStatus != "authorized" {
		t.Fatalf("view after device flow: %+v", c)
	}
	raw, _ := os.ReadFile(path)
	credFile, _ := os.ReadFile(filepath.Join(filepath.Dir(path), "connector-credentials.dpapi"))
	if strings.Contains(string(raw), "gho_device_token_9999") || strings.Contains(string(credFile), "gho_device_token_9999") {
		t.Fatal("device token leaked to disk")
	}
	if creds, _ := s.readCredentials(); creds["github"]["token"] != "gho_device_token_9999" {
		t.Fatalf("device token not stored: %v", creds)
	}

	// 回调换令牌：缺 client_secret 明确报错；补齐后授权成功
	s2 := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client(), githubTokenURL: srv.URL + "/login/oauth/access_token"}
	connectorCall(t, s2, `{"action":"configure","id":"github","values":{"client_id":"Iv1.test","redirect_uri":"https://example.com/cb"}}`)
	w = connectorCall(t, s2, `{"action":"authorize","id":"github"}`)
	var authResp struct {
		State        string `json:"state"`
		AuthorizeURL string `json:"authorize_url"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &authResp)
	if w.Code != 200 || authResp.State == "" || !strings.HasPrefix(authResp.AuthorizeURL, "https://github.com/login/oauth/authorize?") {
		t.Fatalf("authorize: %d %s", w.Code, w.Body)
	}
	w = connectorCall(t, s2, `{"action":"oauth_callback","id":"github","code":"auth-code","state":"`+authResp.State+`"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_client_secret") {
		t.Fatalf("callback missing client_secret: %d %s", w.Code, w.Body)
	}
	connectorCall(t, s2, `{"action":"configure","id":"github","values":{"client_secret":"sec-xyz"}}`)
	w = connectorCall(t, s2, `{"action":"oauth_callback","id":"github","code":"auth-code","state":"bogus"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "invalid_state") {
		t.Fatalf("invalid state: %d %s", w.Code, w.Body)
	}
	w = connectorCall(t, s2, `{"action":"authorize","id":"github"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &authResp)
	w = connectorCall(t, s2, `{"action":"oauth_callback","id":"github","redirect_url":"https://example.com/cb?code=auth-code&state=`+authResp.State+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"authorized"`) || !strings.Contains(w.Body.String(), `"connected":true`) {
		t.Fatalf("callback exchange: %d %s", w.Code, w.Body)
	}
	if creds, _ := s2.readCredentials(); creds["github"]["token"] != "gho_callback_token_8888" {
		t.Fatalf("callback token not stored: %v", creds)
	}

	// 腾讯文档：缺 token_url / client_secret 明确报错；补齐后回调换令牌
	s3 := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client()}
	connectorCall(t, s3, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-1","auth_url":"https://docs.example.com/authorize","redirect_uri":"https://example.com/cb"}}`)
	w = connectorCall(t, s3, `{"action":"authorize","id":"tencent-docs"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "app_id=app-1") {
		t.Fatalf("td authorize: %d %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &authResp)
	w = connectorCall(t, s3, `{"action":"oauth_callback","id":"tencent-docs","code":"td-code","state":"`+authResp.State+`"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_token_url") {
		t.Fatalf("td callback missing token_url: %d %s", w.Code, w.Body)
	}
	connectorCall(t, s3, `{"action":"configure","id":"tencent-docs","values":{"token_url":"`+srv.URL+`/tencent/token"}}`)
	w = connectorCall(t, s3, `{"action":"authorize","id":"tencent-docs"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &authResp)
	w = connectorCall(t, s3, `{"action":"oauth_callback","id":"tencent-docs","code":"td-code","state":"`+authResp.State+`"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_client_secret") {
		t.Fatalf("td callback missing client_secret: %d %s", w.Code, w.Body)
	}
	connectorCall(t, s3, `{"action":"configure","id":"tencent-docs","values":{"client_secret":"sec-td"}}`)
	w = connectorCall(t, s3, `{"action":"authorize","id":"tencent-docs"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &authResp)
	w = connectorCall(t, s3, `{"action":"oauth_callback","id":"tencent-docs","code":"td-code","state":"`+authResp.State+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"authorized"`) {
		t.Fatalf("td callback exchange: %d %s", w.Code, w.Body)
	}
	if creds, _ := s3.readCredentials(); creds["tencent-docs"]["access_token"] != "td_token_7777" || creds["tencent-docs"]["refresh_token"] != "td_refresh_6666" {
		t.Fatalf("td tokens not stored: %v", creds)
	}
	tdView := connectorFind(t, connectorList(t, s3), "tencent-docs")
	if !tdView.Authorized || tdView.Values["open_id"] != "open-id-1234" || tdView.AuthorizationStatus != "authorized" {
		t.Fatalf("td open_id not backfilled: %+v", tdView)
	}
	// 有令牌但缺 OpenID 时不得假报可调用：如实 pending_authorization
	sBadOpen := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client()}
	connectorCall(t, sBadOpen, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-1","access_token":"td_token_7777"}}`)
	w = connectorCall(t, sBadOpen, `{"action":"call_tool","id":"tencent-docs","tool":"list_docs"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"pending_authorization"`) || !strings.Contains(w.Body.String(), "open_id") || !strings.Contains(w.Body.String(), `"executed":false`) {
		t.Fatalf("td missing open_id must stay pending: %d %s", w.Code, w.Body)
	}
}

func localTLSListener(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, e := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ln, e := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				serve(c)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestConnectorQQMailSMTPAndIMAPRealProtocolMock(t *testing.T) {
	var smtpMu sync.Mutex
	var smtpAuth, smtpData string
	smtpAddr := localTLSListener(t, func(c net.Conn) {
		br := bufio.NewReader(c)
		fmt.Fprint(c, "220 localhost ESMTP fixture\r\n")
		for {
			line, e := br.ReadString('\n')
			if e != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "EHLO"):
				fmt.Fprint(c, "250-localhost\r\n250 AUTH PLAIN\r\n")
			case strings.HasPrefix(up, "AUTH PLAIN "):
				raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN "):]))
				smtpMu.Lock()
				smtpAuth = string(raw)
				smtpMu.Unlock()
				fmt.Fprint(c, "235 Authentication successful\r\n")
			case strings.HasPrefix(up, "MAIL FROM:"), strings.HasPrefix(up, "RCPT TO:"):
				fmt.Fprint(c, "250 OK\r\n")
			case up == "DATA":
				fmt.Fprint(c, "354 End data with <CR><LF>.<CR><LF>\r\n")
				var body strings.Builder
				for {
					dl, e := br.ReadString('\n')
					if e != nil {
						return
					}
					if dl == ".\r\n" || dl == ".\n" {
						break
					}
					body.WriteString(dl)
				}
				smtpMu.Lock()
				smtpData = body.String()
				smtpMu.Unlock()
				fmt.Fprint(c, "250 OK queued\r\n")
			case up == "QUIT":
				fmt.Fprint(c, "221 Bye\r\n")
				return
			default:
				fmt.Fprint(c, "500 unknown\r\n")
			}
		}
	})
	var imapMu sync.Mutex
	var imapLogin string
	imapLoginExpect := `a1 LOGIN "mail@qq.com" "authcode-9999"`
	imapAddr := localTLSListener(t, func(c net.Conn) {
		br := bufio.NewReader(c)
		fmt.Fprint(c, "* OK fixture IMAP ready\r\n")
		for {
			line, e := br.ReadString('\n')
			if e != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(line, "a1 "):
				imapMu.Lock()
				imapLogin = line
				imapMu.Unlock()
				if line != imapLoginExpect {
					fmt.Fprint(c, "a1 NO LOGIN failed\r\n")
				} else {
					fmt.Fprint(c, "a1 OK LOGIN completed\r\n")
				}
			case strings.HasPrefix(line, "a2 SELECT"):
				fmt.Fprint(c, "* 3 EXISTS\r\n* 0 RECENT\r\na2 OK [READ-WRITE] SELECT completed\r\n")
			case strings.HasPrefix(line, "a3 LOGOUT"):
				fmt.Fprint(c, "* BYE\r\na3 OK LOGOUT completed\r\n")
				return
			default:
				fmt.Fprint(c, "a9 BAD unknown\r\n")
			}
		}
	})
	dial := func(addr string) func(string) (net.Conn, error) {
		return func(h string) (net.Conn, error) {
			raw, e := net.DialTimeout("tcp", addr, 5*time.Second)
			if e != nil {
				return nil, e
			}
			tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
			if e := tc.Handshake(); e != nil {
				raw.Close()
				return nil, e
			}
			return tc, nil
		}
	}
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	s := &connectorStore{path: path, getenv: func(string) string { return "" }, smtpDial: dial(smtpAddr), imapDial: dial(imapAddr)}
	if w := connectorCall(t, s, `{"action":"configure","id":"qq-mail","values":{"email":"mail@qq.com","auth_code":"authcode-9999","smtp_host":"smtp.qq.com","imap_host":"imap.qq.com"}}`); w.Code != 200 {
		t.Fatalf("configure qq-mail: %d %s", w.Code, w.Body)
	}
	c := connectorFind(t, connectorList(t, s), "qq-mail")
	if !c.Configured || !c.Authorized || c.AuthorizationStatus != "authorized" {
		t.Fatalf("qq-mail view: %+v", c)
	}
	// 缺 to：本地校验失败，不连网络、不假成功
	enableFixtureConnector(t, s, "qq-mail")
	w := connectorCall(t, s, `{"action":"call_tool","id":"qq-mail","tool":"send_email","args":{"subject":"x"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), `"reason":"invalid_args"`) {
		t.Fatalf("missing to: %d %s", w.Code, w.Body)
	}
	// 真 SMTP 协议发信（本地 TLS mock，验证明文授权码来自 DPAPI 解密而非掩码）
	w = connectorCall(t, s, `{"action":"call_tool","id":"qq-mail","tool":"send_email","args":{"to":"friend@example.com","subject":"测试主题","body":"hello 世界"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"executed"`) || !strings.Contains(w.Body.String(), `"accepted":true`) || strings.Contains(w.Body.String(), "authcode-9999") {
		t.Fatalf("send_email: %d %s", w.Code, w.Body)
	}
	smtpMu.Lock()
	if smtpAuth != "\x00mail@qq.com\x00authcode-9999" {
		t.Fatalf("SMTP auth payload wrong: %q", smtpAuth)
	}
	if !strings.Contains(smtpData, "To: friend@example.com") || !strings.Contains(smtpData, "Subject: =?UTF-8?B?") || !strings.Contains(smtpData, "hello 世界") {
		t.Fatalf("SMTP data wrong: %q", smtpData)
	}
	smtpMu.Unlock()
	// 真 IMAP 协议登录+SELECT
	w = connectorCall(t, s, `{"action":"call_tool","id":"qq-mail","tool":"check_connection","args":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"executed"`) || !strings.Contains(w.Body.String(), `"messages":3`) || !strings.Contains(w.Body.String(), `"authenticated":true`) || strings.Contains(w.Body.String(), "authcode-9999") {
		t.Fatalf("check_connection: %d %s", w.Code, w.Body)
	}
	imapMu.Lock()
	if imapLogin != imapLoginExpect {
		t.Fatalf("IMAP login line wrong: %q", imapLogin)
	}
	imapMu.Unlock()
}

func TestConnectorCloudBaseTC3SignedRequestMock(t *testing.T) {
	var gotAuth, gotAction, gotRegion, gotBody string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotAction, gotRegion = r.Header.Get("Authorization"), r.Header.Get("X-TC-Action"), r.Header.Get("X-TC-Region")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"Response":{"TotalCount":1,"Environments":[{"EnvId":"env-123","Region":"ap-shanghai"}],"RequestId":"req-1"}}`)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	fixed := time.Unix(1798000000, 0)
	s := &connectorStore{path: path, getenv: func(string) string { return "" }, httpClient: srv.Client(), cloudbaseAPIBase: srv.URL, now: func() time.Time { return fixed }}
	if w := connectorCall(t, s, `{"action":"configure","id":"tencent-cloudbase","values":{"env_id":"env-123","region":"ap-shanghai","secret_id":"AKIDtest","secret_key":"SECRETKEY_test_9876"}}`); w.Code != 200 {
		t.Fatalf("configure cloudbase: %d %s", w.Code, w.Body)
	}
	enableFixtureConnector(t, s, "tencent-cloudbase")
	w := connectorCall(t, s, `{"action":"call_tool","id":"tencent-cloudbase","tool":"describe_env","args":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"executed"`) || !strings.Contains(w.Body.String(), `"env-123"`) || strings.Contains(w.Body.String(), "SECRETKEY_test_9876") {
		t.Fatalf("describe_env: %d %s", w.Code, w.Body)
	}
	if !strings.HasPrefix(gotAuth, "TC3-HMAC-SHA256 Credential=AKIDtest/") || !strings.Contains(gotAuth, "SignedHeaders=content-type;host;x-tc-action") || !strings.Contains(gotAuth, "Signature=") {
		t.Fatalf("bad TC3 auth header: %q", gotAuth)
	}
	if gotAction != "DescribeEnvironments" || gotRegion != "ap-shanghai" || !strings.Contains(gotBody, `"EnvId":"env-123"`) {
		t.Fatalf("bad signed request: action=%q region=%q body=%q", gotAction, gotRegion, gotBody)
	}
	// 上游返回结构化错误 → 如实 failed，不假成功
	srvErr := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"signature mismatch"},"RequestId":"req-2"}}`)
	}))
	defer srvErr.Close()
	s.httpClient = srvErr.Client()
	s.cloudbaseAPIBase = srvErr.URL
	w = connectorCall(t, s, `{"action":"call_tool","id":"tencent-cloudbase","tool":"describe_env"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"failed"`) || !strings.Contains(w.Body.String(), "AuthFailure.SignatureFailure") || strings.Contains(w.Body.String(), "SECRETKEY_test_9876") {
		t.Fatalf("cloudbase error: %d %s", w.Code, w.Body)
	}
}

func TestConnectorOAuthDeviceStartUsesBuiltinClientID(t *testing.T) {
	var seen string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/login/device/code" {
			seen = r.Form.Get("client_id")
			if seen == "" {
				fmt.Fprint(w, `{"error":"invalid_client"}`)
				return
			}
			fmt.Fprint(w, `{"device_code":"dev-builtin","user_code":"WXYZ-7890","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	old := githubOAuthClientIDDefault
	githubOAuthClientIDDefault = "Iv1.builtin-default"
	defer func() { githubOAuthClientIDDefault = old }()

	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client(),
		githubDeviceCodeURL: srv.URL + "/login/device/code", githubTokenURL: srv.URL + "/login/oauth/access_token"}
	w := connectorCall(t, s, `{"action":"oauth_device_start","id":"github"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"device_code":"dev-builtin"`) || !strings.Contains(w.Body.String(), `user_code=WXYZ-7890`) {
		t.Fatalf("builtin client id should start device flow: %d %s", w.Code, w.Body)
	}
	if seen != "Iv1.builtin-default" {
		t.Fatalf("device flow used client_id %q, want builtin default", seen)
	}
}

// 回归：研伴内置的 GitHub OAuth App（公开 Client ID）在未配置任何连接器值时即生效，
// 用户点连接器「+」无需登记直接拿到带一次性代码的授权链接（浏览器点一次 Authorize 即可）。
func TestGitHubBuiltinOAuthClientIDDefaultFlow(t *testing.T) {
	if githubOAuthClientIDDefault != "Ov23lihx7uDAqk0RMsME" {
		t.Fatalf("内置 GitHub OAuth Client ID 未正确写入：%q", githubOAuthClientIDDefault)
	}
	var seen string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/login/device/code" {
			seen = r.Form.Get("client_id")
			if seen != githubOAuthClientIDDefault || !strings.Contains(r.Form.Get("scope"), "repo") {
				fmt.Fprint(w, `{"error":"invalid_client"}`)
				return
			}
			fmt.Fprint(w, `{"device_code":"dev-default","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client(),
		githubDeviceCodeURL: srv.URL + "/login/device/code", githubTokenURL: srv.URL + "/login/oauth/access_token"}
	w := connectorCall(t, s, `{"action":"oauth_device_start","id":"github"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"device_code":"dev-default"`) ||
		!strings.Contains(w.Body.String(), `verification_uri_complete`) ||
		!strings.Contains(w.Body.String(), `https://github.com/login/device?user_code=ABCD-1234`) {
		t.Fatalf("内置 Client ID 应直接发起 Device Flow 并返回预填授权链接：%d %s", w.Code, w.Body)
	}
	if seen != githubOAuthClientIDDefault {
		t.Fatalf("设备流 client_id=%q，应为内置 %q", seen, githubOAuthClientIDDefault)
	}
}
