package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// 默认微信登录/小程序后端入口。
// 可用 YANBAN_WECHAT_AUTH_URL、YANBAN_AUTH_ENDPOINT 或数据目录 auth-endpoint.txt 覆盖。
const defaultWechatAuthEndpoint = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth"

func wechatAuthEndpoint() string {
	for _, k := range []string{"YANBAN_WECHAT_AUTH_URL", "YANBAN_AUTH_ENDPOINT"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	var dirs []string
	if dir, e := os.UserConfigDir(); e == nil && dir != "" {
		dirs = append(dirs, filepath.Join(dir, "cn.yanban.app"))
	}
	if dir := strings.TrimSpace(os.Getenv("YANBAN_WAILS_STATE")); dir != "" {
		dirs = append(dirs, dir)
	}
	for _, d := range dirs {
		b, e := os.ReadFile(filepath.Join(d, "auth-endpoint.txt"))
		if e == nil && len(b) < 2048 {
			v := strings.TrimSpace(string(b))
			if u, ue := url.Parse(v); ue == nil && u.Scheme == "https" && u.Hostname() != "" {
				return v
			}
		}
	}
	return defaultWechatAuthEndpoint
}

type miniQRService interface {
	start(context.Context) (miniQRStart, error)
	poll(context.Context, miniQRStart) (miniQRPoll, error)
}
type miniQRDesktop struct {
	disk    *miniSessionDisk
	svc     miniQRService
	mu      sync.Mutex
	current miniQRStart
	session json.RawMessage
	state   string
	now     func() time.Time
	guard   *miniEmailGuard
	// BATCH14: 小程序任务执行器（主程序装配；未装配时 POST claim 如实 503）。
	executor *miniTaskExecutor
	// 第三阶段：账号隔离云同步服务（POST /migration/mobile/sync-status）。
	mobileSync *mobileSyncService
	// 本地 1.3.24 账号资料：头像 data URL 内存缓存（不落盘）、
	// persisted 表示会话是否已加密落盘、资料拉取与续期重试状态。
	avatar            string
	avatarHash        string
	persisted         bool
	profileFetched    bool
	profileSyncNext   time.Time
	refreshRetryAfter time.Time
}
type miniQRView struct {
	State              string   `json:"state"`
	Image              string   `json:"image,omitempty"`
	Expires            int64    `json:"expires,omitempty"`
	Connected          bool     `json:"connected"`
	WeChatLoggedIn     bool     `json:"wechat_logged_in"`
	QRRequired         bool     `json:"qr_required"`
	RequiredAPIs       []string `json:"required_apis,omitempty"`
	Endpoints          []string `json:"endpoints,omitempty"`
	Message            string   `json:"message,omitempty"`
	EmailMasked        string   `json:"email_masked"`
	PasswordSet        bool     `json:"password_set"`
	NeedsEmailBinding  bool     `json:"needs_email_binding"`
	EmailCodeSent      bool     `json:"email_code_sent,omitempty"`
	Nickname           string   `json:"nickname,omitempty"`
	Account            string   `json:"account,omitempty"`
	Avatar             string   `json:"avatar,omitempty"`
	NeedsProfile       bool     `json:"needs_profile,omitempty"`
	Persisted          bool     `json:"persisted"`
	ExpiresInSeconds   int      `json:"expires_in_seconds,omitempty"`
	ResendAfterSeconds int      `json:"resend_after_seconds,omitempty"`
}

// miniRequiredAPIs 是小程序端已微信登录后即可直接使用的后端接口清单。
var miniRequiredAPIs = []string{
	"wechat_scene_create", "wechat_poll", "mtask_list",
}

var miniEndpoints = []string{
	"/migration/mini/status", "/migration/wechat/tasks", "/migration/wechat/qr",
}

func newMiniQRDesktop(path string) *miniQRDesktop {
	c, err := newMiniQRClient(wechatAuthEndpoint())
	if err != nil {
		return &miniQRDesktop{}
	}
	d := &miniQRDesktop{svc: c, disk: &miniSessionDisk{path, c.endpoint}}
	if saved, e := d.disk.load(); e == nil {
		d.session = saved
		d.state = "confirmed"
		d.persisted = true
	}
	return d
}
func (d *miniQRDesktop) view() miniQRView {
	if d.svc == nil {
		return miniQRView{State: "unconfigured"}
	}
	if d.state == "confirmed" {
		if _, ok := d.saved(); !ok {
			clear(d.session)
			d.session = nil
			d.state = "expired"
		}
	}
	if d.state == "pending" && d.current.Expiry <= time.Now().UnixMilli() {
		d.current = miniQRStart{}
		d.state = "expired"
	}
	if d.state == "pending" {
		return miniQRView{State: d.state, Image: d.current.Image, Expires: d.current.Expiry, QRRequired: true}
	}
	if d.state == "" {
		return miniQRView{State: "idle", QRRequired: true}
	}
	if d.state == "confirmed" {
		// 已微信登录：直接报告已连接与所需接口，不重复出二维码；附带邮箱绑定状态。
		user := miniSessionUser(d.session)
		emailMasked, passwordSet := "", false
		nickname, account := "", ""
		needsProfile := true
		if user != nil {
			emailMasked = user.EmailMasked
			passwordSet = user.PasswordSet
			nickname = user.Nickname
			account = user.Account
			needsProfile = user.needsSetup()
		}
		return miniQRView{State: "confirmed", Connected: true, WeChatLoggedIn: true, QRRequired: false,
			Nickname: nickname, Account: account, Avatar: d.avatar, NeedsProfile: needsProfile, Persisted: d.persisted,
			EmailMasked: emailMasked, PasswordSet: passwordSet, NeedsEmailBinding: miniNeedsEmailBinding(user, true),
			RequiredAPIs: append([]string{}, miniRequiredAPIs...), Endpoints: append([]string{}, miniEndpoints...),
			Message: "微信已登录，小程序后端已连接，无需重复扫码"}
	}
	return miniQRView{State: d.state, QRRequired: true}
}

func miniSessionUser(raw json.RawMessage) *miniAuthUser {
	var rec miniSavedSession
	if len(raw) == 0 || json.Unmarshal(raw, &rec) != nil {
		return nil
	}
	return rec.User
}
func (d *miniQRDesktop) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/wechat/qr" && r.URL.Path != "/migration/mini/status" && r.URL.Path != "/migration/wechat/status" &&
			r.URL.Path != "/migration/mobile/sync-status" && r.URL.Path != "/migration/auth/session" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.URL.Path == "/migration/mobile/sync-status" && r.Method == "POST" {
			if d.mobileSync == nil {
				writeJSONError(w, 503, "sync_unavailable", "云同步服务未接入")
				return
			}
			d.mobileSync.serve(w, r)
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		// 启动或任意账号操作前先按需用 refresh 静默续期：GET 状态查询、POST 绑邮箱/
		// 改昵称头像等动作共用，避免 access 刚过期就被判未登录/401。
		d.ensureFresh(r.Context())
		if r.Method == "GET" {
			d.syncProfile(r.Context())
			d.refreshProfileLocked(r.Context())
			if r.URL.Path == "/migration/mobile/sync-status" || r.URL.Path == "/migration/auth/session" {
				v := d.view()
				emitChat(w, map[string]any{"logged_in": v.WeChatLoggedIn, "wechat_logged_in": v.WeChatLoggedIn,
					"connected": v.Connected, "qr_required": v.QRRequired, "state": v.State,
					"required_apis": v.RequiredAPIs, "endpoints": v.Endpoints, "message": v.Message,
					"email_masked": v.EmailMasked, "password_set": v.PasswordSet, "needs_email_binding": v.NeedsEmailBinding,
					"nickname": v.Nickname, "account": v.Account, "avatar": v.Avatar,
					"needs_profile": v.NeedsProfile, "persisted": v.Persisted})
				return
			}
			emitChat(w, d.view())
			return
		}
		if r.URL.Path != "/migration/wechat/qr" {
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if ct != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var cmd struct {
			Action      string `json:"Action"`
			Email       string `json:"email"`
			Code        string `json:"code"`
			Password    string `json:"password"`
			Nickname    string `json:"nickname"`
			Account     string `json:"account"`
			Extension   string `json:"extension"`
			BytesBase64 string `json:"bytes_base64"`
		}
		// set_avatar 带 base64 头像（原图上限 2MB），请求体按 4MB 封顶。
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		if dec.Decode(&cmd) != nil {
			miniJSONError(w, 400, "invalid_request", "请求格式不正确", nil)
			return
		}
		// 邮箱绑定/邮箱密码登录走同一入口；需要已微信登录会话的活动令牌。
		switch cmd.Action {
		case "password_reset_code":
			d.handlePasswordResetCode(w, r, cmd.Email)
			return
		case "password_reset":
			d.handlePasswordReset(w, r, cmd.Email, cmd.Code, cmd.Password)
			return
		case "email_code_request":
			d.ensureFresh(r.Context())
			d.handleEmailCodeRequest(w, r, cmd.Email)
			return
		case "email_bind":
			d.ensureFresh(r.Context())
			d.handleEmailBind(w, r, cmd.Email, cmd.Code, cmd.Password)
			return
		case "password_login", "login_password", "email_login", "login":
			d.handlePasswordLogin(w, r, cmd.Email, cmd.Password)
			return
		}
		if d.svc == nil {
			emitChat(w, d.view())
			return
		}
		switch cmd.Action {
		case "start":
			if d.state == "confirmed" {
				http.Error(w, "already confirmed", 409)
				return
			}
			d.current = miniQRStart{}
			d.state = "idle"
			q, e := d.svc.start(r.Context())
			if e != nil {
				http.Error(w, "cannot start login", 502)
				return
			}
			d.current = q
			d.state = "pending"
		case "forget":
			if rec, ok := d.saved(); ok {
				if svc := d.account(); svc != nil {
					_ = svc.logout(r.Context(), rec.Access)
				}
			}
			if d.disk != nil {
				if e := d.disk.forget(); e != nil {
					http.Error(w, "cannot forget stored login", 502)
					return
				}
			}
			clear(d.session)
			d.session = nil
			d.current = miniQRStart{}
			d.state = "idle"
			d.avatar, d.avatarHash = "", ""
			d.persisted = false
			d.profileFetched = false
		case "cancel":
			if d.state != "confirmed" {
				d.current = miniQRStart{}
				d.state = "idle"
			}
		case "poll":
			if d.view().State != "pending" {
				emitChat(w, d.view())
				return
			}
			p, e := d.svc.poll(r.Context(), d.current)
			if e != nil {
				var q *miniQRError
				if errors.As(e, &q) && (q.Code == "SCENE_EXPIRED" || q.Code == "SCENE_USED") {
					d.current = miniQRStart{}
					d.state = "expired"
					break
				}
				http.Error(w, "cannot check login", 502)
				return
			}
			if p.Status == "confirmed" {
				if e := d.adoptSession(r.Context(), p.Session); e != nil {
					d.current = miniQRStart{}
					d.state = "expired"
					http.Error(w, "session was not accepted", 502)
					return
				}
			}
		case "set_nickname":
			d.ensureFresh(r.Context())
			rec, ok := d.saved()
			svc := d.account()
			nickname := strings.TrimSpace(cmd.Nickname)
			if !ok || svc == nil {
				miniLoginError(w, 401, "请先登录再设置昵称")
				return
			}
			if nickname == "" || utf8.RuneCountInString(nickname) > 60 {
				miniLoginError(w, 400, "昵称须为 1–60 个字符")
				return
			}
			prof, e := svc.setNickname(r.Context(), rec.Access, nickname)
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			d.updateProfile(r.Context(), prof)
		case "set_avatar":
			d.ensureFresh(r.Context())
			rec, ok := d.saved()
			svc := d.account()
			if !ok || svc == nil {
				miniLoginError(w, 401, "请先登录再设置头像")
				return
			}
			raw, e := base64.StdEncoding.DecodeString(cmd.BytesBase64)
			if e != nil || len(raw) == 0 || len(raw) > 2<<20 ||
				!(strings.HasPrefix(string(raw), "\x89PNG") || strings.HasPrefix(string(raw), "\xff\xd8")) {
				miniLoginError(w, 400, "头像仅支持 2MB 以内的 PNG/JPG 图片")
				return
			}
			ext := "png"
			if strings.HasPrefix(string(raw), "\xff\xd8") {
				ext = "jpg"
			}
			prof, e := svc.uploadAvatar(r.Context(), rec.Access, ext, cmd.BytesBase64)
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			mimeType := "image/png"
			if ext == "jpg" {
				mimeType = "image/jpeg"
			}
			d.avatar = "data:" + mimeType + ";base64," + cmd.BytesBase64
			d.avatarHash = prof.AvatarHash
			d.updateProfile(r.Context(), prof)
		case "refresh_profile":
			d.ensureFresh(r.Context())
			d.profileFetched = false
			d.syncProfile(r.Context())
		case "register":
			svc := d.account()
			if svc == nil {
				miniLoginError(w, 502, "账号登录服务未就绪")
				return
			}
			account := strings.TrimSpace(cmd.Account)
			if account == "" {
				account = strings.TrimSpace(cmd.Email)
			}
			if account == "" || cmd.Password == "" {
				miniLoginError(w, 400, "请填写账号和密码")
				return
			}
			raw, e := svc.passwordLogin(r.Context(), account, cmd.Password, true)
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			if e := d.adoptSession(r.Context(), raw); e != nil {
				miniLoginError(w, 502, "登录会话没接住，请重试")
				return
			}

		default:
			http.Error(w, "unknown action", 400)
			return
		}
		emitChat(w, d.view())
	})
}
