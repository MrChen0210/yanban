package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAuthAccount struct {
	User          miniAuthUser
	Email         string
	EmailVerify   bool
	Account       string
	PasswordHash  string
	Code          string
	CodeExpiry    time.Time
	CodeUsed      bool
	Attempts      int
	RequestCount  int
	PendingEmail  string
	ResetCode     string
	ResetExpiry   time.Time
	ResetUsed     bool
	ResetAttempts int
}

type fakeCloudAuth struct {
	mu         sync.Mutex
	now        func() time.Time
	accounts   map[string]*fakeAuthAccount
	byAccount  map[string]string
	tokens     map[string]string
	refreshes  map[string]string
	nextToken  int
	configured bool
}

func fakeHashPassword(p string) string {
	sum := sha256.Sum256([]byte("fake-salt:" + p))
	return hex.EncodeToString(sum[:])
}

func newFakeCloudAuth(now func() time.Time) *fakeCloudAuth {
	f := &fakeCloudAuth{now: now, accounts: map[string]*fakeAuthAccount{}, byAccount: map[string]string{}, tokens: map[string]string{}, refreshes: map[string]string{}, configured: true}
	f.accounts["u1"] = &fakeAuthAccount{User: miniAuthUser{ID: "u1", Nickname: "微信用户", WechatBound: true}}
	f.tokens["wechat-access-token"] = "u1"
	return f
}

func (f *fakeCloudAuth) publicUser(u *fakeAuthAccount) miniAuthUser {
	v := u.User
	v.ID = u.User.ID
	v.Account = u.Account
	v.EmailMasked = maskWechatEmail(u.Email)
	v.EmailVerified = u.Email != "" && u.EmailVerify
	v.PasswordSet = u.PasswordHash != ""
	return v
}

func (f *fakeCloudAuth) seedAccount(email, password string) {
	u := &fakeAuthAccount{User: miniAuthUser{ID: "u2", Nickname: "已占用"}}
	u.Email = strings.ToLower(email)
	u.EmailVerify = true
	u.Account = strings.ToLower(email)
	u.PasswordHash = fakeHashPassword(password)
	f.accounts["u2"] = u
	f.byAccount[u.Account] = "u2"
}

func (f *fakeCloudAuth) writeOK(w http.ResponseWriter, data any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
}
func (f *fakeCloudAuth) writeErr(w http.ResponseWriter, code, msg string) {
	w.WriteHeader(400)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]string{"code": code, "message": msg}})
}

func (f *fakeCloudAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	action, _ := in["action"].(string)
	token, _ := in["access_token"].(string)
	f.mu.Lock()
	defer f.mu.Unlock()
	authUser := func() (*fakeAuthAccount, bool) {
		id, ok := f.tokens[token]
		if !ok {
			return nil, false
		}
		u, ok := f.accounts[id]
		return u, ok
	}
	switch action {
	case "email_code_request":
		u, ok := authUser()
		if !ok {
			f.writeErr(w, "INVALID_TOKEN", "缺少访问令牌")
			return
		}
		if !f.configured {
			f.writeErr(w, "EMAIL_NOT_CONFIGURED", "邮件发送未配置，未发送")
			return
		}
		email := strings.ToLower(strings.TrimSpace(fmt.Sprint(in["email"])))
		u.Code = "123456"
		u.CodeExpiry = f.now().Add(5 * time.Minute)
		u.CodeUsed = false
		u.Attempts = 0
		u.RequestCount++
		u.PendingEmail = email
		f.writeOK(w, map[string]any{"masked_email": maskWechatEmail(email), "expires_in_seconds": 300, "message": "验证码已发送，5 分钟内有效"})
	case "email_code_verify":
		u, ok := authUser()
		if !ok {
			f.writeErr(w, "INVALID_TOKEN", "缺少访问令牌")
			return
		}
		code := strings.TrimSpace(fmt.Sprint(in["code"]))
		if !wechatCodeRe.MatchString(code) {
			f.writeErr(w, "EMAIL_CODE_INVALID", "请输入 6 位数字验证码")
			return
		}
		if u.Code == "" || u.CodeUsed {
			f.writeErr(w, "EMAIL_CODE_EXPIRED", "验证码无效或已使用")
			return
		}
		if !f.now().Before(u.CodeExpiry) {
			f.writeErr(w, "EMAIL_CODE_EXPIRED", "验证码已过期")
			return
		}
		if u.Attempts >= 5 {
			f.writeErr(w, "EMAIL_CODE_LOCKED", "尝试次数过多")
			return
		}
		if code != u.Code {
			u.Attempts++
			f.writeErr(w, "EMAIL_CODE_INVALID", "验证码不正确")
			return
		}
		u.CodeUsed = true
		u.Email = u.PendingEmail
		u.EmailVerify = true
		f.writeOK(w, map[string]any{"email_masked": maskWechatEmail(u.Email), "verified": true, "message": "邮箱绑定成功"})
	case "account_bind_password":
		u, ok := authUser()
		if !ok {
			f.writeErr(w, "INVALID_TOKEN", "缺少访问令牌")
			return
		}
		if u.PasswordHash != "" {
			f.writeErr(w, "PASSWORD_ALREADY_SET", "账号密码已设置")
			return
		}
		account := strings.ToLower(strings.TrimSpace(fmt.Sprint(in["account"])))
		password := fmt.Sprint(in["password"])
		if other, exists := f.byAccount[account]; exists && other != u.User.ID {
			f.writeErr(w, "ACCOUNT_EXISTS", "该账号已被注册")
			return
		}
		if !validWechatPassword(password) {
			f.writeErr(w, "INVALID_PASSWORD", "密码强度不够")
			return
		}
		u.Account = account
		u.PasswordHash = fakeHashPassword(password)
		f.byAccount[account] = u.User.ID
		f.writeOK(w, f.publicUser(u))
	case "login_password":
		account := strings.ToLower(strings.TrimSpace(fmt.Sprint(in["account"])))
		password := fmt.Sprint(in["password"])
		id, exists := f.byAccount[account]
		if !exists {
			f.writeErr(w, "ACCOUNT_NOT_FOUND", "账号不存在")
			return
		}
		u := f.accounts[id]
		if u.PasswordHash == "" {
			f.writeErr(w, "PASSWORD_NOT_SET", "当前账号还没有设置账号密码")
			return
		}
		if fakeHashPassword(password) != u.PasswordHash {
			f.writeErr(w, "WRONG_PASSWORD", "密码错误")
			return
		}
		f.nextToken++
		tok := fmt.Sprintf("login-token-%d", f.nextToken)
		f.tokens[tok] = u.User.ID
		rt := fmt.Sprintf("refresh-token-%d", f.nextToken)
		f.refreshes[rt] = u.User.ID
		f.writeOK(w, map[string]any{"access_token": tok, "refresh_token": rt, "expires_at_ms": f.now().Add(2 * time.Hour).UnixMilli(), "user": f.publicUser(u)})
	case "refresh":
		rt := strings.TrimSpace(fmt.Sprint(in["refresh_token"]))
		if rt == "" {
			f.writeErr(w, "SESSION_EXPIRED", "缺少刷新令牌")
			return
		}
		id, ok := f.refreshes[rt]
		if !ok {
			f.writeErr(w, "SESSION_EXPIRED", "登录已过期，请重新登录")
			return
		}
		u, ok := f.accounts[id]
		if !ok {
			f.writeErr(w, "SESSION_EXPIRED", "账号不存在")
			return
		}
		// 刷新即轮换：旧 refresh 立即作废，返回新 access + 新 refresh。
		delete(f.refreshes, rt)
		f.nextToken++
		tok := fmt.Sprintf("login-token-%d", f.nextToken)
		f.tokens[tok] = u.User.ID
		nrt := fmt.Sprintf("refresh-token-%d", f.nextToken)
		f.refreshes[nrt] = u.User.ID
		f.writeOK(w, map[string]any{"access_token": tok, "refresh_token": nrt, "expires_at_ms": f.now().Add(2 * time.Hour).UnixMilli(), "user": f.publicUser(u)})
	case "password_reset_code":
		email := strings.ToLower(strings.TrimSpace(fmt.Sprint(in["email"])))
		if !f.configured {
			f.writeErr(w, "EMAIL_NOT_CONFIGURED", "邮件发送未配置，未发送")
			return
		}
		for _, u := range f.accounts {
			if strings.ToLower(u.Email) == email && u.EmailVerify && u.PasswordHash != "" {
				u.ResetCode = "654321"
				u.ResetExpiry = f.now().Add(5 * time.Minute)
				u.ResetUsed = false
				u.ResetAttempts = 0
			}
		}
		f.writeOK(w, map[string]any{"email_code_sent": true, "expires_in_seconds": 300, "message": "如果该邮箱已注册，验证码已发送，5 分钟内有效"})
	case "password_reset":
		email := strings.ToLower(strings.TrimSpace(fmt.Sprint(in["email"])))
		code := strings.TrimSpace(fmt.Sprint(in["code"]))
		password := fmt.Sprint(in["password"])
		if !validWechatPassword(password) {
			f.writeErr(w, "INVALID_PASSWORD", "密码强度不够")
			return
		}
		var target *fakeAuthAccount
		for _, u := range f.accounts {
			if strings.ToLower(u.Email) == email && u.EmailVerify && u.PasswordHash != "" {
				target = u
				break
			}
		}
		if target == nil || target.ResetCode == "" || target.ResetUsed {
			f.writeErr(w, "EMAIL_CODE_EXPIRED", "验证码无效或已使用")
			return
		}
		if !f.now().Before(target.ResetExpiry) {
			f.writeErr(w, "EMAIL_CODE_EXPIRED", "验证码已过期")
			return
		}
		if target.ResetAttempts >= 5 {
			f.writeErr(w, "EMAIL_CODE_LOCKED", "尝试次数过多")
			return
		}
		if code != target.ResetCode {
			target.ResetAttempts++
			f.writeErr(w, "EMAIL_CODE_INVALID", "验证码不正确")
			return
		}
		target.ResetUsed = true
		target.PasswordHash = fakeHashPassword(password)
		f.writeOK(w, map[string]any{"ok": true, "message": "密码已重置，请使用新密码登录"})
	case "session":
		u, ok := authUser()
		if !ok {
			f.writeErr(w, "INVALID_TOKEN", "缺少访问令牌")
			return
		}
		f.writeOK(w, f.publicUser(u))
	default:
		f.writeErr(w, "UNKNOWN_ACTION", "未知操作")
	}
}

type wechatTestEnv struct {
	t      *testing.T
	srv    *httptest.Server
	fake   *fakeCloudAuth
	now    time.Time
	client *miniQRClient
}

func newWechatTestEnv(t *testing.T) *wechatTestEnv {
	t.Helper()
	env := &wechatTestEnv{t: t, now: time.Now()}
	env.fake = newFakeCloudAuth(func() time.Time { return env.now })
	env.srv = httptest.NewTLSServer(env.fake)
	t.Cleanup(env.srv.Close)
	c, e := newMiniQRClient(env.srv.URL)
	if e != nil {
		t.Fatal(e)
	}
	c.client = env.srv.Client()
	env.client = c
	return env
}

func (env *wechatTestEnv) desktop(t *testing.T, dir string) *miniQRDesktop {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	disk := &miniSessionDisk{path: filepath.Join(dir, "wechat-session.dpapi"), endpoint: env.srv.URL}
	raw, _ := json.Marshal(miniSavedSession{
		Access: "wechat-access-token", Expiry: time.Now().Add(3 * time.Hour).UnixMilli(),
		User: &miniAuthUser{ID: "u1", WechatBound: true},
	})
	if e := disk.save(raw); e != nil {
		t.Fatal(e)
	}
	saved, e := disk.load()
	if e != nil {
		t.Fatal(e)
	}
	return &miniQRDesktop{svc: env.client, disk: disk, session: saved, state: "confirmed", now: func() time.Time { return env.now }}
}

func callWechatQR(h http.Handler, method string, body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	var r *http.Request
	if method == "GET" {
		r = httptest.NewRequest("GET", "/migration/wechat/qr", nil)
	} else {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest("POST", "/migration/wechat/qr", strings.NewReader(string(b)))
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestWechatEmailBindAndPasswordLoginFlow(t *testing.T) {
	env := newWechatTestEnv(t)
	dir := t.TempDir()
	d := env.desktop(t, dir)
	h := d.middleware(http.NotFoundHandler())

	// 1. 未绑视图
	w, out := callWechatQR(h, "GET", nil)
	if w.Code != 200 || out["state"] != "confirmed" || out["needs_email_binding"] != true || out["password_set"] != false || out["email_masked"] != "" {
		t.Fatalf("unbound view: %d %s", w.Code, w.Body.String())
	}

	// 2. 发码（规范化邮箱；不落盘明文邮箱）
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "Test@Example.COM"})
	if w.Code != 200 || out["email_code_sent"] != true || out["email_masked"] != "t***@example.com" || out["expires_in_seconds"].(float64) != 300 || out["resend_after_seconds"].(float64) != 60 {
		t.Fatalf("code request: %d %s", w.Code, w.Body.String())
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, wechatEmailGuardFile)); strings.Contains(string(raw), "test@example.com") || strings.Contains(string(raw), "Test@Example") {
		t.Fatalf("guard file leaked raw email: %s", raw)
	}

	// 3. 60 秒内重发被拒绝
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "test@example.com"})
	if w.Code != 429 || out["code"] != "resend_too_soon" || out["retry_after_seconds"].(float64) != 60 {
		t.Fatalf("resend cooldown: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u1"].RequestCount != 1 {
		t.Fatal("cooldown did not block real send")
	}

	// 4. 邮箱不匹配 / 弱密码 / 错码
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "other@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 400 || out["code"] != "code_not_requested" {
		t.Fatalf("mismatched email: %d %s", w.Code, w.Body.String())
	}
	for _, weak := range []string{"abc123", "abcdefgh", "12345678", "short1A"} {
		w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "123456", "password": weak})
		if w.Code != 400 || out["code"] != "weak_password" {
			t.Fatalf("weak password %q: %d %s", weak, w.Code, w.Body.String())
		}
	}
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "000000", "password": "StrongPass1"})
	if w.Code != 400 || out["code"] != "code_invalid" {
		t.Fatalf("wrong code: %d %s", w.Code, w.Body.String())
	}

	// 5. 过期：超过 5 分钟后本地直接拒绝，不消费假验证码
	env.now = env.now.Add(6 * time.Minute)
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 400 || out["code"] != "code_expired" {
		t.Fatalf("expired code: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u1"].Email != "" {
		t.Fatalf("expired code mutated account email: %+v", env.fake.accounts["u1"])
	}

	// 6. 邮箱已被其他账号占用：报错不静默合并
	env.fake.seedAccount("taken@example.com", "OtherPass1")
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "taken@example.com"})
	if w.Code != 200 {
		t.Fatalf("code request taken: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "taken@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 409 || out["code"] != "email_taken" {
		t.Fatalf("occupied email: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u1"].Email != "" || env.fake.byAccount["taken@example.com"] != "u2" {
		t.Fatalf("occupied email was merged/mutated: u1=%+v byAccount=%v", env.fake.accounts["u1"], env.fake.byAccount)
	}

	// 7. 绑定成功：会话继续、不重登、返回完整视图
	env.now = env.now.Add(61 * time.Second)
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "test@example.com"})
	if w.Code != 200 {
		t.Fatalf("code request before bind: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 200 || out["state"] != "confirmed" || out["connected"] != true || out["needs_email_binding"] != false ||
		out["password_set"] != true || out["email_masked"] != "t***@example.com" {
		t.Fatalf("bind success: %d %s", w.Code, w.Body.String())
	}
	if d.state != "confirmed" || !strings.Contains(string(d.session), "wechat-access-token") {
		t.Fatalf("session was replaced after bind: state=%s session=%s", d.state, d.session)
	}
	u1 := env.fake.accounts["u1"]
	if u1.PasswordHash == "" || u1.PasswordHash == "StrongPass1" || strings.Contains(u1.PasswordHash, "StrongPass1") {
		t.Fatalf("password not hashed: %q", u1.PasswordHash)
	}
	diskRaw, _ := os.ReadFile(d.disk.path)
	if strings.Contains(string(diskRaw), "StrongPass1") || strings.Contains(string(diskRaw), "wechat-access-token") {
		t.Fatal("session disk leaked token/password")
	}
	saved, e := d.disk.load()
	if e != nil {
		t.Fatalf("disk reload failed: %v", e)
	}
	var rec miniSavedSession
	if json.Unmarshal(saved, &rec) != nil || rec.User == nil || !rec.User.EmailVerified || !rec.User.PasswordSet || rec.User.EmailMasked != "t***@example.com" {
		t.Fatalf("saved user summary wrong: %s", saved)
	}

	// 8. 已绑邮箱不重绑（同一会话 + 重启后 + 重新微信登录）
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "test@example.com"})
	if w.Code != 409 || out["code"] != "already_bound" {
		t.Fatalf("rebind code request: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 409 || out["code"] != "already_bound" {
		t.Fatalf("rebind attempt: %d %s", w.Code, w.Body.String())
	}
	restartSaved, e := d.disk.load()
	if e != nil {
		t.Fatalf("reload persisted session: %v", e)
	}
	dRestart := &miniQRDesktop{svc: env.client, disk: &miniSessionDisk{path: d.disk.path, endpoint: env.srv.URL}, session: restartSaved, state: "confirmed", now: func() time.Time { return env.now }}
	h2 := dRestart.middleware(http.NotFoundHandler())
	w, out = callWechatQR(h2, "GET", nil)
	if w.Code != 200 || out["needs_email_binding"] != false || out["password_set"] != true || out["email_masked"] != "t***@example.com" {
		t.Fatalf("view after restart: %d %s", w.Code, w.Body.String())
	}
	// 模拟重新微信登录拿到新的已绑 user
	fresh, _ := json.Marshal(miniSavedSession{Access: "wechat-access-token", Expiry: time.Now().Add(3 * time.Hour).UnixMilli(), User: func() *miniAuthUser {
		u := env.fake.publicUser(env.fake.accounts["u1"])
		return &u
	}()})
	dRelogin := &miniQRDesktop{svc: env.client, state: "confirmed", session: fresh, now: func() time.Time { return env.now }}
	hRelogin := dRelogin.middleware(http.NotFoundHandler())
	w, out = callWechatQR(hRelogin, "GET", nil)
	if w.Code != 200 || out["needs_email_binding"] != false || out["password_set"] != true {
		t.Fatalf("relogin view: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(hRelogin, "POST", map[string]any{"Action": "email_bind", "email": "test@example.com", "code": "123456", "password": "StrongPass1"})
	if w.Code != 409 || out["code"] != "already_bound" {
		t.Fatalf("relogin rebind: %d %s", w.Code, w.Body.String())
	}

	// 9. 邮箱 + 密码登录（全新设备/无微信会话）
	dLogin := &miniQRDesktop{svc: env.client, disk: &miniSessionDisk{path: filepath.Join(t.TempDir(), "login.dpapi"), endpoint: env.srv.URL}, now: func() time.Time { return env.now }}
	hLogin := dLogin.middleware(http.NotFoundHandler())
	w, out = callWechatQR(hLogin, "POST", map[string]any{"Action": "password_login", "email": "Test@Example.com", "password": "StrongPass1"})
	if w.Code != 200 || out["state"] != "confirmed" || out["connected"] != true || out["wechat_logged_in"] != true || out["needs_email_binding"] != false || out["password_set"] != true || out["email_masked"] != "t***@example.com" {
		t.Fatalf("password login: %d %s", w.Code, w.Body.String())
	}
	if dLogin.state != "confirmed" || dLogin.disk == nil {
		t.Fatal("password login did not establish session")
	}
	loginDisk, _ := os.ReadFile(dLogin.disk.path)
	if strings.Contains(string(loginDisk), "StrongPass1") || strings.Contains(string(loginDisk), "login-token-") || strings.Contains(string(loginDisk), "refresh-token-") {
		t.Fatal("password login persisted password/access/refresh token in plaintext")
	}
	// 错密码/不存在邮箱
	w, out = callWechatQR(hLogin, "POST", map[string]any{"Action": "password_login", "email": "test@example.com", "password": "WrongPass1"})
	if w.Code != 401 || out["code"] != "invalid_credentials" {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(hLogin, "POST", map[string]any{"Action": "login_password", "email": "nobody@example.com", "password": "StrongPass1"})
	if w.Code != 401 || out["code"] != "invalid_credentials" {
		t.Fatalf("unknown email: %d %s", w.Code, w.Body.String())
	}
}

func TestWechatEmailSenderUnconfiguredAndRateLimit(t *testing.T) {
	env := newWechatTestEnv(t)
	d := env.desktop(t, "")
	h := d.middleware(http.NotFoundHandler())
	// 邮件通道未接通：非 2xx 人话报错，不记冷却、不假发送
	env.fake.configured = false
	w, out := callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "a@example.com"})
	if w.Code != 503 || out["code"] != "email_service_unconfigured" || !strings.Contains(fmt.Sprint(out["error"]), "邮件") {
		t.Fatalf("unconfigured mail: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u1"].RequestCount != 0 {
		t.Fatal("fake send attempted")
	}
	env.fake.configured = true
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "a@example.com"})
	if w.Code != 200 {
		t.Fatalf("request after enabling mail should work immediately (failed send must not count): %d %s", w.Code, w.Body.String())
	}
	// 15 分钟滑动窗口最多 5 次；60 秒冷却后仍受窗口限流
	for i := 0; i < 4; i++ {
		env.now = env.now.Add(61 * time.Second)
		w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "a@example.com"})
		if w.Code != 200 {
			t.Fatalf("send %d: %d %s", i+2, w.Code, w.Body.String())
		}
	}
	if env.fake.accounts["u1"].RequestCount != 5 {
		t.Fatalf("request count=%d", env.fake.accounts["u1"].RequestCount)
	}
	env.now = env.now.Add(61 * time.Second)
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "a@example.com"})
	if w.Code != 429 || out["code"] != "rate_limited" || out["retry_after_seconds"].(float64) <= 0 {
		t.Fatalf("window rate limit: %d %s", w.Code, w.Body.String())
	}
	// 未登录访问邮箱绑定接口
	dIdle := &miniQRDesktop{svc: env.client, now: func() time.Time { return env.now }}
	hIdle := dIdle.middleware(http.NotFoundHandler())
	w, out = callWechatQR(hIdle, "POST", map[string]any{"Action": "email_code_request", "email": "a@example.com"})
	if w.Code != 401 || out["code"] != "wechat_login_required" {
		t.Fatalf("unlogged request: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(h, "POST", map[string]any{"Action": "email_code_request", "email": "not-an-email"})
	if w.Code != 400 || out["code"] != "invalid_email" {
		t.Fatalf("invalid email: %d %s", w.Code, w.Body.String())
	}
}

func TestWechatQRPasswordResetFlow(t *testing.T) {
	env := newWechatTestEnv(t)
	env.fake.seedAccount("reset@example.com", "oldPassw0rd1")
	unsigned := &miniQRDesktop{svc: env.client, now: func() time.Time { return env.now }}
	hu := unsigned.middleware(http.NotFoundHandler())
	signed := env.desktop(t, t.TempDir())
	hs := signed.middleware(http.NotFoundHandler())

	// 1) 未登录也能发找回验证码；未知邮箱返回同样结果，不暴露注册状态
	w, out := callWechatQR(hu, "POST", map[string]any{"Action": "password_reset_code", "email": "Reset@Example.COM"})
	if w.Code != 200 || out["ok"] != true || out["email_code_sent"] != true {
		t.Fatalf("reset code: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset_code", "email": "nobody@example.com"})
	if w.Code != 200 || out["email_code_sent"] != true {
		t.Fatalf("unknown email should look the same: %d %s", w.Code, w.Body.String())
	}
	// 同一邮箱 60 秒内重发被限流
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset_code", "email": "reset@example.com"})
	if w.Code != 429 || out["code"] != "resend_too_soon" {
		t.Fatalf("reset code cooldown: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u2"].ResetCode != "654321" {
		t.Fatalf("reset code not issued to seeded account")
	}
	// 非法邮箱
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset_code", "email": "bad"})
	if w.Code != 400 || out["code"] != "invalid_email" {
		t.Fatalf("invalid email: %d %s", w.Code, w.Body.String())
	}

	// 2) 错码 / 弱密码 被拒绝
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset", "email": "reset@example.com", "code": "000000", "password": "newPassw0rd2"})
	if w.Code != 400 || out["code"] != "code_invalid" {
		t.Fatalf("wrong reset code: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset", "email": "reset@example.com", "code": "654321", "password": "short1A"})
	if w.Code != 400 || out["code"] != "weak_password" {
		t.Fatalf("weak reset password: %d %s", w.Code, w.Body.String())
	}

	// 3) 正确验证码 → 重置并自动登录（返回会话视图，可写入本机会话）
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset", "email": "reset@example.com", "code": "654321", "password": "newPassw0rd2"})
	if w.Code != 200 || out["connected"] != true || out["wechat_logged_in"] != true {
		t.Fatalf("reset auto login: %d %s", w.Code, w.Body.String())
	}
	if env.fake.accounts["u2"].PasswordHash != fakeHashPassword("newPassw0rd2") {
		t.Fatalf("password hash not updated")
	}
	if unsigned.session == nil {
		t.Fatalf("reset should store the new session")
	}

	// 4) 旧密码失效、新密码可登录
	w, out = callWechatQR(hs, "POST", map[string]any{"Action": "password_login", "email": "reset@example.com", "password": "oldPassw0rd1"})
	if w.Code != 401 || out["code"] != "invalid_credentials" {
		t.Fatalf("old password should be rejected: %d %s", w.Code, w.Body.String())
	}
	w, out = callWechatQR(hs, "POST", map[string]any{"Action": "password_login", "email": "reset@example.com", "password": "newPassw0rd2"})
	if w.Code != 200 || out["connected"] != true {
		t.Fatalf("new password login: %d %s", w.Code, w.Body.String())
	}

	// 5) 验证码已用后不能再次重置
	w, out = callWechatQR(hu, "POST", map[string]any{"Action": "password_reset", "email": "reset@example.com", "code": "654321", "password": "anotherPassw3"})
	if w.Code != 400 || out["code"] != "code_expired" {
		t.Fatalf("reuse reset code: %d %s", w.Code, w.Body.String())
	}
}
