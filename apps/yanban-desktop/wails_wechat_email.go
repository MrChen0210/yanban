package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// WeChat-login -> email binding + password login.
//
// The desktop backend keeps the existing CloudBase auth endpoint as the
// account authority (real mail sending, 5-minute code, code hashing, password
// hashing, account uniqueness) while enforcing local UX rules: 6-digit code,
// 60-second resend cooldown, sliding-window/day rate limits, local 5-minute
// expiry for the pending code, password strength and no silent account merge.

const (
	wechatEmailCodeTTL    = 5 * time.Minute
	wechatEmailResendWait = 60 * time.Second
	wechatEmailWindow     = 15 * time.Minute
	wechatEmailWindowMax  = 5
	wechatEmailDay        = 24 * time.Hour
	wechatEmailDayMax     = 20
	wechatEmailGuardFile  = "wechat-email-guard.json"
)

var wechatEmailRe = regexp.MustCompile(`^[a-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
var wechatCodeRe = regexp.MustCompile(`^[0-9]{6}$`)

// miniPasswordResetService 找回密码：未登录状态发邮箱验证码并凭码重置密码。
type miniPasswordResetService interface {
	passwordResetCode(context.Context, string) (miniEmailCodeResult, error)
	passwordReset(context.Context, string, string, string) error
}

type miniEmailAuthService interface {
	emailCodeRequest(context.Context, string, string) (miniEmailCodeResult, error)
	emailCodeVerify(context.Context, string, string) (miniEmailVerifyResult, error)
	bindPassword(context.Context, string, string, string) (miniAuthUser, error)
	loginPassword(context.Context, string, string) (miniPasswordLoginResult, error)
	probeAccountExists(context.Context, string) (bool, error)
	sessionProfile(context.Context, string) (miniAuthUser, error)
}

type miniEmailGuardRecord struct {
	LastSentMS       int64  `json:"last_sent_ms,omitempty"`
	WindowStartMS    int64  `json:"window_start_ms,omitempty"`
	WindowCount      int    `json:"window_count,omitempty"`
	DayStartMS       int64  `json:"day_start_ms,omitempty"`
	DayCount         int    `json:"day_count,omitempty"`
	PendingEmailHash string `json:"pending_email_hash,omitempty"`
	PendingSentMS    int64  `json:"pending_sent_ms,omitempty"`
}

type miniEmailGuard struct {
	Records map[string]miniEmailGuardRecord `json:"records"`
}

type miniAPIError struct {
	Status  int
	Code    string
	Message string
	Extra   map[string]any
}

func (e *miniAPIError) Error() string { return e.Message }

func newMiniErr(status int, code, message string, extra ...map[string]any) *miniAPIError {
	out := &miniAPIError{Status: status, Code: code, Message: message}
	if len(extra) > 0 {
		out.Extra = extra[0]
	}
	return out
}

func miniJSONError(w http.ResponseWriter, status int, code, message string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	out := map[string]any{"ok": false, "code": code, "error": message}
	for k, v := range extra {
		out[k] = v
	}
	_ = json.NewEncoder(w).Encode(out)
}

func normalizeWechatEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\r\n\t ") || !wechatEmailRe.MatchString(email) {
		return "", errors.New("请输入正确的邮箱地址")
	}
	return email, nil
}

func validWechatPassword(p string) bool {
	if len(p) < 8 || len(p) > 128 || !utf8.ValidString(p) {
		return false
	}
	hasLetter, hasDigit := false, false
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	return hasLetter && hasDigit
}

func wechatHashKey(prefix, value string) string {
	sum := sha256.Sum256([]byte(prefix + value))
	return hex.EncodeToString(sum[:16])
}

func miniUserBound(u *miniAuthUser) bool {
	return u != nil && u.EmailVerified && strings.TrimSpace(u.EmailMasked) != "" && u.PasswordSet
}

func miniNeedsEmailBinding(u *miniAuthUser, loggedIn bool) bool {
	if !loggedIn {
		return false
	}
	return !miniUserBound(u)
}

func miniCloudErrorToAPI(err error) *miniAPIError {
	var ce *miniCloudError
	if errors.As(err, &ce) {
		switch ce.Code {
		case "INVALID_TOKEN", "SESSION_EXPIRED":
			return newMiniErr(401, "session_expired", "登录已过期，请重新微信扫码或使用邮箱密码登录")
		case "EMAIL_NOT_CONFIGURED":
			return newMiniErr(503, "email_service_unconfigured", "邮件通道尚未接通，验证码没有发送；请先在服务端配置邮件服务后重试")
		case "EMAIL_SEND_FAILED":
			return newMiniErr(503, "email_send_failed", "验证码邮件发送失败，请稍后重试")
		case "EMAIL_CODE_INVALID":
			return newMiniErr(400, "code_invalid", "验证码不正确，请核对后重试")
		case "EMAIL_CODE_EXPIRED":
			return newMiniErr(400, "code_expired", "验证码无效或已过期，请重新发送验证码")
		case "EMAIL_CODE_LOCKED":
			return newMiniErr(429, "code_locked", "验证码尝试次数过多，请重新发送验证码")
		case "EMAIL_CODE_COOLDOWN":
			extra := map[string]any{}
			if ce.RetryAfterSeconds > 0 {
				extra["retry_after_seconds"] = ce.RetryAfterSeconds
			}
			msg := strings.TrimSpace(ce.Message)
			if msg == "" {
				msg = "验证码发送太频繁，请稍后再试"
			}
			return newMiniErr(429, "resend_too_soon", msg, extra)
		case "EMAIL_CODE_RATE_LIMITED":
			extra := map[string]any{}
			if ce.RetryAfterSeconds > 0 {
				extra["retry_after_seconds"] = ce.RetryAfterSeconds
			}
			msg := strings.TrimSpace(ce.Message)
			if msg == "" {
				msg = "验证码发送次数过多，请稍后再试"
			}
			return newMiniErr(429, "rate_limited", msg, extra)
		case "EMAIL_ALREADY_BOUND":
			return newMiniErr(409, "already_bound", "当前账号已绑定邮箱和密码，无需重复绑定")
		case "EMAIL_VERIFY_REQUIRED":
			return newMiniErr(400, "email_verify_required", "请先完成邮箱验证码校验后再设置密码")
		case "ACCOUNT_EXISTS":
			return newMiniErr(409, "email_taken", "该邮箱已被其他账号占用，请更换邮箱或直接登录")
		case "PASSWORD_ALREADY_SET":
			return newMiniErr(409, "password_already_set", "当前账号已设置密码，无需重复设置")
		case "WRONG_PASSWORD", "ACCOUNT_NOT_FOUND", "PASSWORD_NOT_SET":
			return newMiniErr(401, "invalid_credentials", "邮箱或密码错误，请重新输入")
		case "INVALID_EMAIL":
			return newMiniErr(400, "invalid_email", "请输入正确的邮箱地址")
		case "INVALID_PASSWORD":
			return newMiniErr(400, "weak_password", "密码至少 8 位且必须同时包含字母和数字")
		case "EMAIL_TAKEN":
			return newMiniErr(409, "email_taken", "该邮箱已被其他账号占用，请更换邮箱或直接登录")
		case "NETWORK_UNAVAILABLE":
			return newMiniErr(502, "network_error", "无法连接账号服务，请检查网络后重试")
		}
		msg := strings.TrimSpace(ce.Message)
		if msg == "" {
			msg = "账号服务暂时不可用，请稍后重试"
		}
		return &miniAPIError{Status: 502, Code: ce.Code, Message: msg}
	}
	return newMiniErr(502, "login_service_error", "账号服务暂时不可用，请稍后重试")
}

func (d *miniQRDesktop) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *miniQRDesktop) guardPath() string {
	if d.disk == nil || d.disk.path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(d.disk.path), wechatEmailGuardFile)
}

func (d *miniQRDesktop) loadGuardLocked() *miniEmailGuard {
	if d.guard != nil {
		return d.guard
	}
	g := &miniEmailGuard{Records: map[string]miniEmailGuardRecord{}}
	if p := d.guardPath(); p != "" {
		if b, e := os.ReadFile(p); e == nil && len(b) <= 256<<10 {
			var loaded miniEmailGuard
			if json.Unmarshal(b, &loaded) == nil && loaded.Records != nil {
				g = &loaded
			}
		}
	}
	d.guard = g
	return g
}

func (d *miniQRDesktop) saveGuardLocked() {
	p := d.guardPath()
	if p == "" || d.guard == nil {
		return
	}
	raw, e := json.Marshal(d.guard)
	if e != nil {
		return
	}
	_ = durableAtomicWrite(p, raw, 0600)
}

func (d *miniQRDesktop) parseSessionLocked() (miniSavedSession, bool) {
	var rec miniSavedSession
	if d.state != "confirmed" || len(d.session) == 0 {
		return rec, false
	}
	if json.Unmarshal(d.session, &rec) != nil || strings.TrimSpace(rec.Access) == "" {
		return rec, false
	}
	if rec.Expiry > 0 && rec.Expiry <= d.clock().UnixMilli() {
		return rec, false
	}
	return rec, true
}

func (d *miniQRDesktop) requireWeChatLoginLocked() (miniSavedSession, *miniAPIError) {
	if d.state != "confirmed" {
		return miniSavedSession{}, newMiniErr(401, "wechat_login_required", "请先用微信扫码登录后再绑定邮箱")
	}
	rec, ok := d.parseSessionLocked()
	if !ok {
		return miniSavedSession{}, newMiniErr(401, "session_expired", "登录已过期，请重新微信扫码登录")
	}
	return rec, nil
}

// updateSessionUserLocked keeps the current session (no re-login) and persists
// the updated public user summary with the encrypted session.
func (d *miniQRDesktop) updateSessionUserLocked(rec miniSavedSession, user *miniAuthUser) error {
	rec.User = user
	raw, e := json.Marshal(rec)
	if e != nil {
		return e
	}
	if d.disk != nil {
		if e := d.disk.save(raw); e != nil {
			return e
		}
	}
	d.session = raw
	return nil
}

// refreshProfileLocked fills the public user summary for sessions saved by
// older builds (which stored only access token + expiry) using real CloudBase
// `session`; failures are ignored (view stays truthful with needs_binding).
func (d *miniQRDesktop) refreshProfileLocked(ctx context.Context) {
	rec, ok := d.parseSessionLocked()
	if !ok {
		return
	}
	if rec.User != nil && rec.User.ID != "" {
		// 已登录会话定期从云端补拉资料：小程序里更新头像/昵称后，电脑端会自动读取。
		if !d.profileSyncNext.IsZero() && time.Now().Before(d.profileSyncNext) {
			return
		}
		d.profileSyncNext = time.Now().Add(8 * time.Second)
		es, ok := d.svc.(miniEmailAuthService)
		if !ok {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		user, e := es.sessionProfile(cctx, rec.Access)
		if e != nil || user.ID == "" {
			return
		}
		d.updateProfile(ctx, user)
		return
	}
	if rec.User != nil && (rec.User.EmailMasked != "" || rec.User.PasswordSet || rec.User.EmailVerified) {
		return
	}
	es, ok := d.svc.(miniEmailAuthService)
	if !ok {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	user, e := es.sessionProfile(cctx, rec.Access)
	if e != nil || (user.ID == "" && user.EmailMasked == "" && !user.PasswordSet && !user.EmailVerified) {
		return
	}
	_ = d.updateSessionUserLocked(rec, &user)
}

func (d *miniQRDesktop) checkEmailSendLimitsLocked(g *miniEmailGuard, userKey, emailKey string, now time.Time) *miniAPIError {
	nowMS := now.UnixMilli()
	for _, key := range []string{userKey, emailKey} {
		r := g.Records[key]
		if r.LastSentMS > 0 {
			elapsed := nowMS - r.LastSentMS
			if elapsed < wechatEmailResendWait.Milliseconds() {
				retry := int((wechatEmailResendWait.Milliseconds() - elapsed + 999) / 1000)
				if retry < 1 {
					retry = 1
				}
				return newMiniErr(429, "resend_too_soon", "验证码发送太频繁，请 "+itoa(retry)+" 秒后再试", map[string]any{"retry_after_seconds": retry})
			}
		}
		if r.WindowStartMS > 0 && nowMS-r.WindowStartMS < wechatEmailWindow.Milliseconds() && r.WindowCount >= wechatEmailWindowMax {
			wait := int((wechatEmailWindow.Milliseconds() - (nowMS - r.WindowStartMS) + 999) / 1000)
			if wait < 1 {
				wait = 1
			}
			return newMiniErr(429, "rate_limited", "验证码发送次数过多，请 "+itoa((wait+59)/60)+" 分钟后再试", map[string]any{"retry_after_seconds": wait})
		}
		if r.DayStartMS > 0 && nowMS-r.DayStartMS < wechatEmailDay.Milliseconds() && r.DayCount >= wechatEmailDayMax {
			wait := int((wechatEmailDay.Milliseconds() - (nowMS - r.DayStartMS) + 999) / 1000)
			if wait < 1 {
				wait = 1
			}
			return newMiniErr(429, "rate_limited", "今日验证码发送次数已达上限，请明天再试", map[string]any{"retry_after_seconds": wait})
		}
	}
	return nil
}

func (d *miniQRDesktop) recordEmailSendLocked(g *miniEmailGuard, userKey, emailKey, emailHash string, now time.Time) {
	nowMS := now.UnixMilli()
	for _, key := range []string{userKey, emailKey} {
		r := g.Records[key]
		if r.WindowStartMS == 0 || nowMS-r.WindowStartMS >= wechatEmailWindow.Milliseconds() {
			r.WindowStartMS = nowMS
			r.WindowCount = 0
		}
		if r.DayStartMS == 0 || nowMS-r.DayStartMS >= wechatEmailDay.Milliseconds() {
			r.DayStartMS = nowMS
			r.DayCount = 0
		}
		r.LastSentMS = nowMS
		r.WindowCount++
		r.DayCount++
		g.Records[key] = r
	}
	ur := g.Records[userKey]
	ur.PendingEmailHash = emailHash
	ur.PendingSentMS = nowMS
	g.Records[userKey] = ur
	d.saveGuardLocked()
}

func (d *miniQRDesktop) clearPendingEmailCodeLocked(userKey string) {
	g := d.loadGuardLocked()
	if r, ok := g.Records[userKey]; ok {
		r.PendingEmailHash = ""
		r.PendingSentMS = 0
		g.Records[userKey] = r
		d.saveGuardLocked()
	}
}

func (d *miniQRDesktop) emailService() (miniEmailAuthService, *miniAPIError) {
	if d.svc == nil {
		return nil, newMiniErr(503, "login_service_unconfigured", "登录服务尚未配置，暂时不能绑定邮箱")
	}
	es, ok := d.svc.(miniEmailAuthService)
	if !ok {
		return nil, newMiniErr(503, "email_binding_unavailable", "当前登录服务未接入邮箱绑定通道")
	}
	return es, nil
}

func (d *miniQRDesktop) handleEmailCodeRequest(w http.ResponseWriter, r *http.Request, rawEmail string) {
	rec, apiErr := d.requireWeChatLoginLocked()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if miniUserBound(rec.User) {
		miniJSONError(w, 409, "already_bound", "已绑定邮箱和密码，无需重复绑定", nil)
		return
	}
	es, apiErr := d.emailService()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	email, e := normalizeWechatEmail(rawEmail)
	if e != nil {
		miniJSONError(w, 400, "invalid_email", e.Error(), nil)
		return
	}
	now := d.clock()
	g := d.loadGuardLocked()
	userKey := wechatHashKey("user:", rec.Access)
	emailKey := wechatHashKey("email:", email)
	if apiErr := d.checkEmailSendLimitsLocked(g, userKey, emailKey, now); apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	res, e := es.emailCodeRequest(r.Context(), rec.Access, email)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	emailHash := wechatHashKey("pending:", email)
	d.recordEmailSendLocked(g, userKey, emailKey, emailHash, now)
	v := d.view()
	if res.MaskedEmail != "" {
		v.EmailMasked = res.MaskedEmail
	} else if v.EmailMasked == "" {
		// Only display a masked form of the address the user just entered.
		v.EmailMasked = maskWechatEmail(email)
	}
	v.EmailCodeSent = true
	v.ExpiresInSeconds = 300
	v.ResendAfterSeconds = 60
	if res.Message != "" {
		v.Message = res.Message
	} else {
		v.Message = "验证码已发送，5 分钟内有效"
	}
	emitChat(w, v)
}

func maskWechatEmail(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return ""
	}
	local := email[:at]
	if len(local) <= 1 {
		return "*" + email[at:]
	}
	return local[:1] + strings.Repeat("*", len(local)-1) + email[at:]
}

func (d *miniQRDesktop) handleEmailBind(w http.ResponseWriter, r *http.Request, rawEmail, code, password string) {
	rec, apiErr := d.requireWeChatLoginLocked()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if miniUserBound(rec.User) {
		miniJSONError(w, 409, "already_bound", "已绑定邮箱和密码，无需重复绑定", nil)
		return
	}
	es, apiErr := d.emailService()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	email, e := normalizeWechatEmail(rawEmail)
	if e != nil {
		miniJSONError(w, 400, "invalid_email", e.Error(), nil)
		return
	}
	code = strings.TrimSpace(code)
	if !wechatCodeRe.MatchString(code) {
		miniJSONError(w, 400, "code_invalid", "请输入 6 位数字验证码", nil)
		return
	}
	if !validWechatPassword(password) {
		miniJSONError(w, 400, "weak_password", "密码至少 8 位且必须同时包含字母和数字", nil)
		return
	}
	now := d.clock()
	g := d.loadGuardLocked()
	userKey := wechatHashKey("user:", rec.Access)
	emailHash := wechatHashKey("pending:", email)
	ur := g.Records[userKey]
	if ur.PendingEmailHash == "" || ur.PendingEmailHash != emailHash || ur.PendingSentMS == 0 {
		miniJSONError(w, 400, "code_not_requested", "请先获取该邮箱的验证码", nil)
		return
	}
	if now.UnixMilli()-ur.PendingSentMS >= wechatEmailCodeTTL.Milliseconds() {
		d.clearPendingEmailCodeLocked(userKey)
		miniJSONError(w, 400, "code_expired", "验证码已过期，请重新发送验证码", nil)
		return
	}
	occupied, e := es.probeAccountExists(r.Context(), email)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if occupied {
		miniJSONError(w, 409, "email_taken", "该邮箱已被其他账号占用，请更换邮箱或直接登录", nil)
		return
	}
	verified, e := es.emailCodeVerify(r.Context(), rec.Access, code)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	user, e := es.bindPassword(r.Context(), rec.Access, email, password)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if verified.EmailMasked != "" {
		user.EmailMasked = verified.EmailMasked
	}
	if user.EmailMasked == "" {
		user.EmailMasked = maskWechatEmail(email)
	}
	user.EmailVerified = true
	user.PasswordSet = true
	if user.Account == "" {
		user.Account = email
	}
	if e := d.updateSessionUserLocked(rec, &user); e != nil {
		miniJSONError(w, 500, "session_save_failed", "邮箱已绑定，但登录会话保存失败，请重新登录后查看", nil)
		return
	}
	d.clearPendingEmailCodeLocked(userKey)
	v := d.view()
	v.NeedsEmailBinding = false
	v.PasswordSet = true
	v.EmailMasked = user.EmailMasked
	v.Message = "邮箱绑定成功，已可使用邮箱和密码登录"
	emitChat(w, v)
}

func (d *miniQRDesktop) passwordResetService() (miniPasswordResetService, *miniAPIError) {
	if d.svc == nil {
		return nil, newMiniErr(503, "login_service_unconfigured", "登录服务尚未配置，暂时不能找回密码")
	}
	es, ok := d.svc.(miniPasswordResetService)
	if !ok {
		return nil, newMiniErr(503, "password_reset_unavailable", "当前登录服务未接入找回密码通道")
	}
	return es, nil
}

// handlePasswordResetCode 匿名发送找回密码验证码：不要求已登录，也不暴露邮箱是否已注册。
func (d *miniQRDesktop) handlePasswordResetCode(w http.ResponseWriter, r *http.Request, rawEmail string) {
	es, apiErr := d.passwordResetService()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	email, e := normalizeWechatEmail(rawEmail)
	if e != nil {
		miniJSONError(w, 400, "invalid_email", e.Error(), nil)
		return
	}
	now := d.clock()
	g := d.loadGuardLocked()
	emailKey := wechatHashKey("email:", email)
	userKey := wechatHashKey("reset:", email)
	if apiErr := d.checkEmailSendLimitsLocked(g, userKey, emailKey, now); apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	res, e := es.passwordResetCode(r.Context(), email)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	d.recordEmailSendLocked(g, userKey, emailKey, wechatHashKey("pending-reset:", email), now)
	msg := strings.TrimSpace(res.Message)
	if msg == "" {
		msg = "如果该邮箱已注册，验证码已发送，5 分钟内有效"
	}
	expires := res.ExpiresInSeconds
	if expires <= 0 {
		expires = 300
	}
	emitChat(w, map[string]any{"ok": true, "email_code_sent": true, "expires_in_seconds": expires, "message": msg})
}

// handlePasswordReset 校验邮箱验证码并重置密码，成功后用新密码自动登录。
func (d *miniQRDesktop) handlePasswordReset(w http.ResponseWriter, r *http.Request, rawEmail, code, password string) {
	es, apiErr := d.passwordResetService()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	email, e := normalizeWechatEmail(rawEmail)
	if e != nil {
		miniJSONError(w, 400, "invalid_email", e.Error(), nil)
		return
	}
	code = strings.TrimSpace(code)
	if !wechatCodeRe.MatchString(code) {
		miniJSONError(w, 400, "code_invalid", "请输入 6 位数字验证码", nil)
		return
	}
	if !validWechatPassword(password) {
		miniJSONError(w, 400, "weak_password", "密码至少 8 位且必须同时包含字母和数字", nil)
		return
	}
	if e := es.passwordReset(r.Context(), email, code, password); e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	d.handlePasswordLogin(w, r, email, password)
}

func (d *miniQRDesktop) handlePasswordLogin(w http.ResponseWriter, r *http.Request, rawEmail, password string) {
	es, apiErr := d.emailService()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	email, e := normalizeWechatEmail(rawEmail)
	if e != nil {
		miniJSONError(w, 400, "invalid_email", e.Error(), nil)
		return
	}
	if password == "" || len(password) > 128 || !utf8.ValidString(password) {
		miniJSONError(w, 400, "invalid_password", "请输入账号密码", nil)
		return
	}
	res, e := es.loginPassword(r.Context(), email, password)
	if e != nil {
		apiErr := miniCloudErrorToAPI(e)
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if strings.TrimSpace(res.AccessToken) == "" || res.ExpiresAtMS <= d.clock().UnixMilli() || res.User == nil {
		miniJSONError(w, 502, "invalid_login_response", "登录服务返回的会话无效，请稍后重试", nil)
		return
	}
	user := *res.User
	if user.EmailMasked == "" {
		user.EmailMasked = maskWechatEmail(email)
	}
	if user.Account == "" {
		user.Account = email
	}
	user.EmailVerified = true
	user.PasswordSet = true
	rec := miniSavedSession{Access: res.AccessToken, Refresh: strings.TrimSpace(res.RefreshToken), Expiry: res.ExpiresAtMS, User: &user}
	raw, e := json.Marshal(rec)
	if e != nil {
		miniJSONError(w, 500, "session_save_failed", "登录状态保存失败，请重试", nil)
		return
	}
	if d.disk != nil {
		if e := d.disk.save(raw); e != nil {
			miniJSONError(w, 500, "session_save_failed", "登录状态保存失败，请重试", nil)
			return
		}
	}
	d.session = raw
	d.current = miniQRStart{}
	d.state = "confirmed"
	d.persisted = d.disk != nil
	d.profileFetched = user.Nickname != ""
	v := d.view()
	v.Message = "邮箱密码登录成功"
	emitChat(w, v)
}
