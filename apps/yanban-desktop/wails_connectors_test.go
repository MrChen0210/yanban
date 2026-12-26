package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func connectorCall(t *testing.T, s *connectorStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/connectors", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func connectorList(t *testing.T, s *connectorStore) []connectorView {
	t.Helper()
	w := connectorCall(t, s, `{"action":"list"}`)
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var resp struct {
		Connectors []connectorView `json:"connectors"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("bad list %s", w.Body)
	}
	return resp.Connectors
}

func connectorFind(t *testing.T, list []connectorView, id string) connectorView {
	t.Helper()
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("connector %s not found", id)
	return connectorView{}
}

func TestConnectorCatalogShape(t *testing.T) {
	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv: func(string) string { return "" }}
	list := connectorList(t, s)
	for _, want := range []string{"github", "tencent-docs", "qq-mail", "tencent-cloudbase"} {
		c := connectorFind(t, list, want)
		if c.Name == "" || c.Description == "" || len(c.Fields) == 0 {
			t.Fatalf("bad connector %+v", c)
		}
		switch c.AuthType {
		case "oauth", "token", "none":
		default:
			t.Fatalf("%s auth_type=%q", want, c.AuthType)
		}
		// 没真接通就必须明标即将推出并说明原因，不许含糊成可用。
		if c.Availability != "coming_soon" || !strings.Contains(c.AvailabilityNote, "即将推出") {
			t.Fatalf("%s availability=%q note=%q", want, c.Availability, c.AvailabilityNote)
		}
		for _, f := range c.Fields {
			if f.Key == "" || f.Label == "" || f.Type == "" {
				t.Fatalf("%s bad field %+v", want, f)
			}
			if f.Secret && f.Type != "password" {
				t.Fatalf("%s secret field %s type=%s", want, f.Key, f.Type)
			}
		}
		if c.Enabled || c.Configured && want != "github" && want != "tencent-docs" {
			// 默认未启用；有必填项的默认未配置
			t.Fatalf("%s default state enabled=%v configured=%v", want, c.Enabled, c.Configured)
		}
	}
}

// 即将推出期间：非密钥配置可先存并重启保持；密钥明文拒收（不落盘、
// 不回显）；启用被拒；旧存档里的「已启用」不许复活成假状态。
func TestConnectorComingSoonConfigurePersistenceAndSecretRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	s := &connectorStore{path: path, getenv: func(string) string { return "" }}
	secret := "sk-example-secret-wxyz"

	// 带密钥的配置整体拒收，且不落盘、不回显明文。
	w := connectorCall(t, s, `{"action":"configure","id":"tencent-cloudbase","values":{"env_id":"horizontal-louse","secret_key":"`+secret+`"}}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "coming_soon_secret") ||
		strings.Contains(w.Body.String(), secret) {
		t.Fatalf("secret configure: %d %s", w.Code, w.Body)
	}
	if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), secret) {
		t.Fatalf("secret leaked on disk: %s", raw)
	}
	// 非密钥配置真保存 + 重启保持；必填密钥未收集前 configured=false。
	w = connectorCall(t, s, `{"action":"configure","id":"tencent-cloudbase","values":{"env_id":"horizontal-louse","region":"ap-shanghai","secret_id":"AKIDexample"}}`)
	if w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
	s2 := &connectorStore{path: path, getenv: s.getenv}
	c := connectorFind(t, connectorList(t, s2), "tencent-cloudbase")
	if c.Enabled || c.Configured || c.Values["env_id"] != "horizontal-louse" ||
		c.Values["region"] != "ap-shanghai" || c.Secrets["secret_key"].Set {
		t.Fatalf("after restart %+v", c)
	}
	// 即将推出不许启用（哪怕非密钥项已填齐），停用仍幂等允许。
	if w := connectorCall(t, s2, `{"action":"toggle","id":"tencent-cloudbase","enabled":true}`); w.Code != 409 ||
		!strings.Contains(w.Body.String(), "coming_soon") {
		t.Fatalf("coming-soon toggle: %d %s", w.Code, w.Body)
	}
	if w := connectorCall(t, s2, `{"action":"toggle","id":"tencent-cloudbase","enabled":false}`); w.Code != 200 {
		t.Fatalf("disable coming-soon: %d %s", w.Code, w.Body)
	}
	// 旧版本存档里的 enabled=true 不回显为已启用。
	legacy := `{"github":{"enabled":true,"values":{"client_id":"Iv1.x"},"secrets":{}}}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if connectorFind(t, connectorList(t, s2), "github").Enabled {
		t.Fatal("legacy enabled state resurfaced for coming-soon connector")
	}
	// 掩码函数本身：只留尾 4 位，短密钥全掩（真接通后仍用）。
	if secretMask(secret) != "••••wxyz" || secretMask("abc") != "••••" {
		t.Fatalf("secretMask broken: %q %q", secretMask(secret), secretMask("abc"))
	}
}

func TestConnectorConfigureValidation(t *testing.T) {
	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv: func(string) string { return "" }}
	// 未知字段
	if w := connectorCall(t, s, `{"action":"configure","id":"github","values":{"bogus":"x"}}`); w.Code != 400 ||
		!strings.Contains(w.Body.String(), "unknown_field") {
		t.Fatalf("unknown field: %d %s", w.Code, w.Body)
	}
	// 邮箱格式
	if w := connectorCall(t, s, `{"action":"configure","id":"qq-mail","values":{"email":"not-an-email"}}`); w.Code != 400 {
		t.Fatalf("bad email accepted: %d", w.Code)
	}
	// select 越界
	if w := connectorCall(t, s, `{"action":"configure","id":"tencent-cloudbase","values":{"region":"ap-nowhere"}}`); w.Code != 400 {
		t.Fatalf("bad region accepted: %d", w.Code)
	}
	// 未知连接器 404
	if w := connectorCall(t, s, `{"action":"toggle","id":"nope"}`); w.Code != 404 {
		t.Fatalf("unknown connector: %d", w.Code)
	}
}

func TestConnectorAuthorizeHonestErrorsAndURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connectors-state.json")
	s := &connectorStore{path: path, getenv: func(string) string { return "" }}

	// GitHub 缺 client_id：如实报错，不给假 URL
	w := connectorCall(t, s, `{"action":"authorize","id":"github"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_client_id") ||
		strings.Contains(w.Body.String(), "authorize_url") {
		t.Fatalf("github missing client_id: %d %s", w.Code, w.Body)
	}
	// 腾讯文档缺 app_id
	w = connectorCall(t, s, `{"action":"authorize","id":"tencent-docs"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "missing_app_id") {
		t.Fatalf("tencent-docs missing app_id: %d %s", w.Code, w.Body)
	}
	// token 型没有跳转授权
	w = connectorCall(t, s, `{"action":"authorize","id":"qq-mail"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "no_oauth_flow") {
		t.Fatalf("qq-mail authorize: %d %s", w.Code, w.Body)
	}
	// 配好 client_id 后构造真 URL（带 state）
	connectorCall(t, s, `{"action":"configure","id":"github","values":{"client_id":"Iv1.testclient"}}`)
	w = connectorCall(t, s, `{"action":"authorize","id":"github"}`)
	var resp struct {
		OK           bool   `json:"ok"`
		AuthorizeURL string `json:"authorize_url"`
		State        string `json:"state"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || !resp.OK ||
		!strings.HasPrefix(resp.AuthorizeURL, "https://github.com/login/oauth/authorize?") ||
		!strings.Contains(resp.AuthorizeURL, "client_id=Iv1.testclient") ||
		resp.State == "" || !strings.Contains(resp.AuthorizeURL, "state="+resp.State) {
		t.Fatalf("github authorize url: %d %s", w.Code, w.Body)
	}
	// 环境变量提供 client_id 也可
	sEnv := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv: func(k string) string {
			if k == "YANBAN_GITHUB_OAUTH_CLIENT_ID" {
				return "Iv1.envclient"
			}
			return ""
		}}
	w = connectorCall(t, sEnv, `{"action":"authorize","id":"github"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "client_id=Iv1.envclient") {
		t.Fatalf("github env client_id: %d %s", w.Code, w.Body)
	}
	// 腾讯文档配齐 app_id+auth_url 后构造 URL
	connectorCall(t, s, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app123","auth_url":"https://example.com/oauth/authorize","redirect_uri":"https://example.com/cb"}}`)
	w = connectorCall(t, s, `{"action":"authorize","id":"tencent-docs"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "app_id=app123") ||
		!strings.Contains(w.Body.String(), "redirect_uri=") {
		t.Fatalf("tencent-docs authorize: %d %s", w.Code, w.Body)
	}
}

// 未配置的连接器不许启用（验收发现假状态：未配置却能点出「已启用」）。
func TestConnectorToggleUnconfiguredRejected(t *testing.T) {
	s := &connectorStore{path: filepath.Join(t.TempDir(), "c.json"), getenv: func(string) string { return "" }}
	w := connectorCall(t, s, `{"action":"toggle","id":"github","enabled":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "coming_soon") {
		t.Fatalf("unconfigured toggle: %d %s", w.Code, w.Body)
	}
	if connectorFind(t, connectorList(t, s), "github").Enabled {
		t.Fatal("unconfigured connector became enabled")
	}
	// 停用未配置连接器仍允许（幂等清理）。
	if w := connectorCall(t, s, `{"action":"toggle","id":"github","enabled":false}`); w.Code != 200 {
		t.Fatalf("disable unconfigured: %d %s", w.Code, w.Body)
	}
}
