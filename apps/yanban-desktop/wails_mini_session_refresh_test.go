package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 回归：1.3.44 及更早把 refresh_token 在落盘前剥离，access_token 只有 2 小时；
// 应用升级重启（或隔天打开）时 access 已过期 → 直接显示「未登录」。
// 现在 access+refresh 一起经 DPAPI 加密落盘，重启后临期/过期自动静默续期并轮换 refresh。

func loadDesktopFromDisk(env *wechatTestEnv, disk *miniSessionDisk, now func() time.Time) *miniQRDesktop {
	d := &miniQRDesktop{svc: env.client, disk: disk, now: now}
	if saved, e := disk.load(); e == nil {
		d.session = saved
		d.state = "confirmed"
		d.persisted = true
	}
	return d
}

func savedSessionOf(t *testing.T, disk *miniSessionDisk) (miniSavedSession, []byte) {
	t.Helper()
	raw, e := disk.load()
	if e != nil {
		t.Fatalf("disk.load: %v", e)
	}
	var rec miniSavedSession
	if e := json.Unmarshal(raw, &rec); e != nil {
		t.Fatalf("unmarshal saved session: %v", e)
	}
	return rec, raw
}

// rewriteStoredExpiry 把已落盘会话的 access 过期时间改成指定时间（保留 refresh），
// 用来模拟“应用重启时 access 已过期/临期”的真实时钟场景（load/save 按真实时间判断）。
func rewriteStoredExpiry(t *testing.T, disk *miniSessionDisk, expiry time.Time) {
	t.Helper()
	raw, e := disk.load()
	if e != nil {
		t.Fatalf("disk.load before rewrite: %v", e)
	}
	var rec miniSavedSession
	if e := json.Unmarshal(raw, &rec); e != nil {
		t.Fatal(e)
	}
	rec.Expiry = expiry.UnixMilli()
	out, e := json.Marshal(rec)
	if e != nil {
		t.Fatal(e)
	}
	if e := disk.save(out); e != nil {
		t.Fatalf("disk.save after rewrite: %v", e)
	}
}

func loginPasswordForSessionTest(t *testing.T, env *wechatTestEnv, dir string) *miniSessionDisk {
	t.Helper()
	env.fake.mu.Lock()
	env.fake.seedAccount("restart@example.com", "StrongPass1")
	env.fake.mu.Unlock()
	disk := &miniSessionDisk{path: filepath.Join(dir, "wechat-session.dpapi"), endpoint: env.srv.URL}
	d := &miniQRDesktop{svc: env.client, disk: disk, now: func() time.Time { return env.now }}
	h := d.middleware(http.NotFoundHandler())
	w, out := callWechatQR(h, "POST", map[string]any{"Action": "password_login", "email": "restart@example.com", "password": "StrongPass1"})
	if w.Code != 200 || out["state"] != "confirmed" || out["connected"] != true {
		t.Fatalf("password login for refresh test failed: %d %s", w.Code, w.Body.String())
	}
	return disk
}

func TestWechatSessionRefreshAcrossRestartAndRotation(t *testing.T) {
	env := newWechatTestEnv(t)
	dir := t.TempDir()
	disk := loginPasswordForSessionTest(t, env, dir)

	// 落盘密文不含明文 access/refresh；解密后两者都在（refresh 供重启后续期）。
	rawBytes, e := os.ReadFile(disk.path)
	if e != nil {
		t.Fatal(e)
	}
	first, plain := savedSessionOf(t, disk)
	if bytesContain(rawBytes, first.Access) || bytesContain(rawBytes, first.Refresh) {
		t.Fatal("session tokens stored in plaintext on disk")
	}
	if first.Refresh == "" || first.Refresh == "refresh-should-not-persist" || !strings.HasPrefix(first.Refresh, "refresh-token-") {
		t.Fatalf("refresh token missing from persisted session")
	}
	if strings.Contains(string(plain), `"password":`) || strings.Contains(string(plain), `"password_hash":`) {
		t.Fatalf("persisted session should not include password")
	}

	// 1) 模拟升级重启且距 access 过期不足 5 分钟：应主动 refresh 并轮换。
	rewriteStoredExpiry(t, disk, time.Now().Add(2*time.Minute))
	disk2 := &miniSessionDisk{path: disk.path, endpoint: env.srv.URL}
	d2 := loadDesktopFromDisk(env, disk2, func() time.Time { return env.now })
	h2 := d2.middleware(http.NotFoundHandler())
	req := httptest.NewRequest("GET", "/migration/auth/session", nil)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	var view map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if rec.Code != 200 || view["logged_in"] != true || view["state"] != "confirmed" || view["nickname"] != "已占用" {
		t.Fatalf("restart near expiry should refresh silently: %d %s", rec.Code, rec.Body.String())
	}
	second, _ := savedSessionOf(t, disk2)
	if second.Access == first.Access || second.Refresh == first.Refresh || second.Expiry <= time.Now().UnixMilli() {
		t.Fatalf("proactive refresh should rotate access+refresh and persist: old/new access same=%v refresh same=%v expiry=%d now=%d",
			second.Access == first.Access, second.Refresh == first.Refresh, second.Expiry, time.Now().UnixMilli())
	}
	// 旧 refresh 已轮换作废。
	if _, e := env.client.refreshSession(context.Background(), first.Refresh); e == nil {
		t.Fatal("old refresh token should be invalid after rotation")
	}

	// 2) 再次模拟跨过 2 小时边界后重启：用轮换后的新 refresh 继续静默续期（不是用旧 token）。
	rewriteStoredExpiry(t, disk2, time.Now().Add(-time.Hour))
	disk3 := &miniSessionDisk{path: disk2.path, endpoint: env.srv.URL}
	d3 := loadDesktopFromDisk(env, disk3, func() time.Time { return env.now })
	if d3.state != "confirmed" {
		t.Fatalf("expired access with persisted refresh must still load as confirmed, state=%q", d3.state)
	}
	h3 := d3.middleware(http.NotFoundHandler())
	req = httptest.NewRequest("GET", "/migration/auth/session", nil)
	rec = httptest.NewRecorder()
	h3.ServeHTTP(rec, req)
	view = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if rec.Code != 200 || view["logged_in"] != true || view["nickname"] != "已占用" {
		t.Fatalf("restart after access expiry should renew via rotated refresh: %d %s", rec.Code, rec.Body.String())
	}
	third, _ := savedSessionOf(t, disk3)
	if third.Access == second.Access || third.Refresh == second.Refresh {
		t.Fatal("second renewal should rotate tokens again")
	}
	if _, e := env.client.refreshSession(context.Background(), second.Refresh); e == nil {
		t.Fatal("second old refresh token should be invalid after rotation")
	}
}

type refreshFailingClient struct {
	*miniQRClient
	fail bool
}

func (c *refreshFailingClient) refreshSession(ctx context.Context, rt string) (json.RawMessage, error) {
	if c.fail {
		return nil, &miniCloudError{Code: "NETWORK_UNAVAILABLE", Message: "无法连接账号服务，请检查网络后重试"}
	}
	return c.miniQRClient.refreshSession(ctx, rt)
}

func TestWechatSessionRefreshNetworkFailureKeepsLoginAndRetries(t *testing.T) {
	env := newWechatTestEnv(t)
	dir := t.TempDir()
	disk := loginPasswordForSessionTest(t, env, dir)
	first, _ := savedSessionOf(t, disk)

	rewriteStoredExpiry(t, disk, time.Now().Add(-time.Hour)) // access 已过期
	svc := &refreshFailingClient{miniQRClient: env.client, fail: true}
	disk2 := &miniSessionDisk{path: disk.path, endpoint: env.srv.URL}
	d2 := &miniQRDesktop{svc: svc, disk: disk2, now: func() time.Time { return env.now }}
	if saved, e := disk2.load(); e == nil {
		d2.session = saved
		d2.state = "confirmed"
		d2.persisted = true
	} else {
		t.Fatalf("expired session with refresh should load: %v", e)
	}
	h2 := d2.middleware(http.NotFoundHandler())
	req := httptest.NewRequest("GET", "/migration/auth/session", nil)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	var view map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	// 断网/超时不能把已登录用户踢成「未登录」：保留登录态与昵称，稍后重试。
	if rec.Code != 200 || view["logged_in"] != true || view["state"] != "confirmed" || view["nickname"] != "已占用" {
		t.Fatalf("network failure must keep logged-in view: %d %s", rec.Code, rec.Body.String())
	}
	if d2.refreshRetryAfter.IsZero() || !d2.refreshRetryAfter.After(time.Now()) {
		t.Fatalf("refresh failure should schedule retry, got %v", d2.refreshRetryAfter)
	}
	still, _ := savedSessionOf(t, disk2)
	if still.Refresh != first.Refresh || still.Access != first.Access {
		t.Fatal("failed refresh must not corrupt persisted session")
	}

	// 30 秒后网络恢复：下一次状态查询自动重试续期成功并轮换落盘。
	svc.fail = false
	d2.refreshRetryAfter = time.Now().Add(-time.Second)
	req = httptest.NewRequest("GET", "/migration/auth/session", nil)
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	view = map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if rec.Code != 200 || view["logged_in"] != true {
		t.Fatalf("retry after network recovery should refresh: %d %s", rec.Code, rec.Body.String())
	}
	renewed, _ := savedSessionOf(t, disk2)
	if renewed.Access == first.Access || renewed.Refresh == first.Refresh {
		t.Fatal("retry should rotate and persist tokens")
	}
}

func TestWechatSessionRefreshServerExpiredClearsLogin(t *testing.T) {
	env := newWechatTestEnv(t)
	dir := t.TempDir()
	disk := loginPasswordForSessionTest(t, env, dir)
	first, _ := savedSessionOf(t, disk)

	// 云端会话被撤销（refresh token 失效）→ 只有此时才如实打回未登录并清理本地会话文件。
	env.fake.mu.Lock()
	delete(env.fake.refreshes, first.Refresh)
	env.fake.mu.Unlock()
	rewriteStoredExpiry(t, disk, time.Now().Add(-time.Hour))

	disk2 := &miniSessionDisk{path: disk.path, endpoint: env.srv.URL}
	d2 := loadDesktopFromDisk(env, disk2, func() time.Time { return env.now })
	h2 := d2.middleware(http.NotFoundHandler())
	req := httptest.NewRequest("GET", "/migration/auth/session", nil)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	var view map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if rec.Code != 200 || view["logged_in"] != false || view["state"] != "expired" {
		t.Fatalf("server-expired refresh must drop login honestly: %d %s", rec.Code, rec.Body.String())
	}
	if d2.state != "expired" || d2.session != nil {
		t.Fatalf("in-memory session not cleared: state=%q", d2.state)
	}
	if _, e := os.Stat(disk.path); !os.IsNotExist(e) {
		t.Fatalf("invalid persisted session file should be removed, stat err=%v", e)
	}
	var ce *miniCloudError
	// 已删除的 refresh 再刷新必须明确报 SESSION_EXPIRED。
	_, e := env.client.refreshSession(context.Background(), first.Refresh)
	if e == nil || !errors.As(e, &ce) || ce.Code != "SESSION_EXPIRED" {
		t.Fatalf("revoked refresh should report SESSION_EXPIRED, got %v", e)
	}
}

func bytesContain(hay []byte, needle string) bool {
	return needle != "" && strings.Contains(string(hay), needle)
}
