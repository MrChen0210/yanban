package main

// 合并说明（1.3.25，1.3.45 修复重启掉登录）：本地 1.3.24 微信账号资料动作（昵称/
// 头像/刷新/续期/退出）与服务器批次的绑邮箱链路并存。1.3.44 及更早版本把
// refresh_token 落盘前剥离，access_token 只有 2 小时有效；应用升级重启时若 access
// 已过期（或正好跨过 2 小时），load 直接判会话失效 → 界面显示未登录。现改为
// access + refresh 一起经 DPAPI 加密落盘（仅当前 Windows 用户可解密），启动/临期
// 用 refresh 静默续期并轮换新 refresh；网络暂时失败保留登录态稍后重试，只有云端
// 明确 SESSION_EXPIRED 才打回未登录。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// miniProfile 是云函数 publicUser 的桌面子集（与绑邮箱链路的
// miniAuthUser 同一形状）。
type miniProfile = miniAuthUser

// needsSetup：云端给微信新用户自动起的昵称是「微信用户+openid 后四位」，
// 头像为空。任一成立就该在登录后引导设头像昵称。
func (p miniAuthUser) needsSetup() bool {
	name := strings.TrimSpace(p.Nickname)
	if name == "" || p.AvatarRef == "" {
		return true
	}
	return strings.HasPrefix(name, "微信用户") && utf8.RuneCountInString(name) == 8
}

// miniAccountService 是登录后的账号动作。真实客户端 miniQRClient 全
// 实现；测试夹具可只实现扫码部分，此时资料动作如实报错。
type miniAccountService interface {
	refreshSession(context.Context, string) (json.RawMessage, error)
	passwordLogin(context.Context, string, string, bool) (json.RawMessage, error)
	profile(context.Context, string) (miniProfile, error)
	setNickname(context.Context, string, string) (miniProfile, error)
	uploadAvatar(context.Context, string, string, string) (miniProfile, error)
	downloadAvatar(context.Context, string) (string, error)
	logout(context.Context, string) error
}

func (d *miniQRDesktop) account() miniAccountService {
	svc, _ := d.svc.(miniAccountService)
	return svc
}

func (d *miniQRDesktop) saved() (miniSavedSession, bool) {
	if d.state != "confirmed" || len(d.session) == 0 {
		return miniSavedSession{}, false
	}
	rec, e := parseMiniSession(d.session)
	return rec, e == nil
}

// adoptSession 接管一份云端新会话（扫码确认/刷新/账号密码登录共用）：
// 落盘失败不丢登录（本次运行有效，view.persisted=false 如实提示），
// 头像按 hash 拉取缓存，失败不影响登录本身。
func (d *miniQRDesktop) adoptSession(ctx context.Context, raw json.RawMessage) error {
	rec, e := parseMiniSession(raw)
	if e != nil {
		return e
	}
	rec.Endpoint = ""
	normalized, e := json.Marshal(rec)
	if e != nil {
		return e
	}
	d.session = normalized
	d.current = miniQRStart{}
	d.state = "confirmed"
	d.profileFetched = rec.User != nil && rec.User.Nickname != ""
	d.persisted = true
	if d.disk != nil {
		if e := d.disk.save(normalized); e != nil {
			d.persisted = false
		}
	}
	d.syncAvatarLocked(ctx, rec)
	d.profileSyncNext = time.Now().Add(5 * time.Second)
	if d.mobileSync != nil {
		d.mobileSync.requestAutoSync()
	}
	return nil
}

func (d *miniQRDesktop) syncAvatarLocked(ctx context.Context, rec miniSavedSession) {
	if rec.User == nil || rec.User.AvatarRef == "" {
		d.avatar, d.avatarHash = "", ""
		return
	}
	if d.avatarHash == rec.User.AvatarHash && d.avatar != "" {
		return
	}
	if svc := d.account(); svc != nil {
		if data, e := svc.downloadAvatar(ctx, rec.Access); e == nil {
			d.avatar, d.avatarHash = data, rec.User.AvatarHash
		}
	}
}

func (d *miniQRDesktop) updateProfile(ctx context.Context, p miniProfile) {
	rec, ok := d.saved()
	if !ok {
		return
	}
	user := p
	rec.User = &user
	d.profileFetched = true
	if raw, e := json.Marshal(rec); e == nil {
		d.session = raw
		d.persisted = true
		if d.disk != nil && d.disk.save(raw) != nil {
			d.persisted = false
		}
	}
	d.syncAvatarLocked(ctx, rec)
}

// ensureFresh 在 access 临近/已经过期时用落盘或内存中的 refresh 续期（云端
// 轮换 refresh，新旧会话一并加密落盘）。网络类失败保留登录态、30 秒后重试，
// 不因断网/超时把已登录账号踢成未登录；云端明确说会话失效才打回过期。
// 调用方须持有 d.mu。
func (d *miniQRDesktop) ensureFresh(ctx context.Context) {
	rec, ok := d.saved()
	if !ok {
		return
	}
	// 提前 5 分钟续期，避免跨过 2 小时边界后请求刚好过期。
	if rec.Expiry > time.Now().Add(5*time.Minute).UnixMilli() {
		return
	}
	svc := d.account()
	if strings.TrimSpace(rec.Refresh) == "" || svc == nil {
		// 旧版会话（无 refresh）或服务不可用：只有 access 真过期才如实过期。
		if rec.Expiry <= time.Now().UnixMilli() {
			clear(d.session)
			d.session = nil
			d.state = "expired"
			if d.disk != nil {
				_ = d.disk.forget()
			}
		}
		return
	}
	if time.Now().Before(d.refreshRetryAfter) {
		return
	}
	// 刷新请求限时：远端无响应时不让界面/接口干等 20 秒；失败保留登录态稍后重试。
	rctx, rcancel := context.WithTimeout(ctx, 8*time.Second)
	raw, e := svc.refreshSession(rctx, rec.Refresh)
	rcancel()
	if e != nil {
		var q *miniCloudError
		var qr *miniQRError
		if (errors.As(e, &q) && q.Code == "SESSION_EXPIRED") || (errors.As(e, &qr) && qr.Code == "SESSION_EXPIRED") {
			clear(d.session)
			d.session = nil
			d.state = "expired"
			if d.disk != nil {
				_ = d.disk.forget()
			}
			return
		}
		d.refreshRetryAfter = time.Now().Add(30 * time.Second)
		return
	}
	d.refreshRetryAfter = time.Time{}
	_ = d.adoptSession(ctx, raw)
}

// syncProfile 在本地资料缺失时从云端补一份（旧版落盘没有 user）。
func (d *miniQRDesktop) syncProfile(ctx context.Context) {
	rec, ok := d.saved()
	if !ok || d.profileFetched || rec.Expiry <= time.Now().UnixMilli() {
		return
	}
	svc := d.account()
	if svc == nil {
		return
	}
	d.profileFetched = true
	if p, e := svc.profile(ctx, rec.Access); e == nil {
		d.updateProfile(ctx, p)
	}
}

func miniLoginError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// ---- miniQRClient 账号动作（与云函数 yanbanAuth 现网契约对应）----

func (c *miniQRClient) refreshSession(ctx context.Context, refreshToken string) (json.RawMessage, error) {
	var raw json.RawMessage
	e := c.callJSON(ctx, map[string]any{"action": "refresh", "refresh_token": refreshToken}, &raw)
	return raw, e
}

func (c *miniQRClient) passwordLogin(ctx context.Context, account, password string, register bool) (json.RawMessage, error) {
	action := "login_password"
	if register {
		action = "register"
	}
	var raw json.RawMessage
	e := c.callJSON(ctx, map[string]any{"action": action, "account": account, "password": password}, &raw)
	return raw, e
}

func (c *miniQRClient) profile(ctx context.Context, access string) (miniProfile, error) {
	var p miniProfile
	e := c.callJSON(ctx, map[string]any{"action": "session", "access_token": access}, &p)
	return p, e
}

func (c *miniQRClient) setNickname(ctx context.Context, access, nickname string) (miniProfile, error) {
	var p miniProfile
	e := c.callJSON(ctx, map[string]any{"action": "profile_update", "access_token": access, "nickname": nickname}, &p)
	return p, e
}

func (c *miniQRClient) uploadAvatar(ctx context.Context, access, extension, bytesBase64 string) (miniProfile, error) {
	var p miniProfile
	e := c.callJSON(ctx, map[string]any{"action": "avatar_upload", "access_token": access, "extension": extension, "bytes_base64": bytesBase64}, &p)
	return p, e
}

// downloadAvatar 返回可直接放进 <img src> 的 data URL；云端没头像时报错，
// 调用方按「还没设头像」处理，不当故障弹给用户。
func (c *miniQRClient) downloadAvatar(ctx context.Context, access string) (string, error) {
	var out struct {
		Extension   string `json:"extension"`
		BytesBase64 string `json:"bytes_base64"`
	}
	if e := c.callJSON(ctx, map[string]any{"action": "avatar_download", "access_token": access}, &out); e != nil {
		return "", e
	}
	raw, e := base64.StdEncoding.DecodeString(out.BytesBase64)
	if e != nil || len(raw) == 0 || len(raw) > 2<<20 {
		return "", errors.New("云端头像数据异常")
	}
	mimeType := "image/png"
	if bytes.HasPrefix(raw, []byte{0xff, 0xd8}) {
		mimeType = "image/jpeg"
	} else if !bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'}) {
		return "", errors.New("云端头像数据异常")
	}
	return "data:" + mimeType + ";base64," + out.BytesBase64, nil
}

func (c *miniQRClient) logout(ctx context.Context, access string) error {
	return c.callJSON(ctx, map[string]any{"action": "logout", "access_token": access}, nil)
}
