package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type miniQRService interface {
	start(context.Context) (miniQRStart, error)
	poll(context.Context, miniQRStart) (miniQRPoll, error)
}

// miniAccountService 是登录后的账号动作（刷新续期、资料、头像、
// 账号密码登录）。真实客户端 miniQRClient 全实现；测试夹具可只实现
// 扫码部分，此时资料动作如实报错，不假装成功。
type miniAccountService interface {
	refreshSession(context.Context, string) (json.RawMessage, error)
	passwordLogin(context.Context, string, string, bool) (json.RawMessage, error)
	profile(context.Context, string) (miniProfile, error)
	setNickname(context.Context, string, string) (miniProfile, error)
	uploadAvatar(context.Context, string, string, string) (miniProfile, error)
	downloadAvatar(context.Context, string) (string, error)
	logout(context.Context, string) error
}

type miniQRDesktop struct {
	disk    *miniSessionDisk
	svc     miniQRService
	mu      sync.Mutex
	current miniQRStart
	session json.RawMessage
	state   string
	// avatar 是云端头像的 data URL 内存缓存（不落盘，重启后按
	// avatar_hash 重新下载）；persisted 表示会话是否已加密落盘，
	// 落盘失败时本次运行仍保持登录，但要如实告诉用户重启需重登。
	avatar            string
	avatarHash        string
	persisted         bool
	profileFetched    bool
	refreshRetryAfter time.Time
}

type miniQRView struct {
	State        string `json:"state"`
	Image        string `json:"image,omitempty"`
	Expires      int64  `json:"expires,omitempty"`
	Nickname     string `json:"nickname,omitempty"`
	Account      string `json:"account,omitempty"`
	EmailMasked  string `json:"email_masked,omitempty"`
	Avatar       string `json:"avatar,omitempty"`
	NeedsProfile bool   `json:"needs_profile,omitempty"`
	Persisted    bool   `json:"persisted"`
}

func newMiniQRDesktop(path string) *miniQRDesktop {
	endpoint := strings.TrimSpace(os.Getenv("YANBAN_WECHAT_AUTH_URL"))
	if endpoint == "" {
		endpoint = defaultWechatAuthURL
	}
	c, err := newMiniQRClient(endpoint)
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

func (d *miniQRDesktop) view() miniQRView {
	if d.svc == nil {
		return miniQRView{State: "unconfigured"}
	}
	if d.state == "confirmed" {
		rec, ok := d.saved()
		if !ok {
			clear(d.session)
			d.session = nil
			d.state = "expired"
		} else {
			// access 过期但有 refresh 时仍算已登录，ensureFresh 会续期；
			// 没有 refresh 的旧会话过期即失效。
			return miniQRView{
				State: "confirmed", Nickname: rec.User.Nickname,
				Account: rec.User.Account, EmailMasked: rec.User.EmailMasked,
				Avatar: d.avatar, NeedsProfile: rec.User.needsSetup(),
				Persisted: d.persisted,
			}
		}
	}
	if d.state == "pending" && d.current.Expiry <= time.Now().UnixMilli() {
		d.current = miniQRStart{}
		d.state = "expired"
	}
	if d.state == "pending" {
		return miniQRView{State: d.state, Image: d.current.Image, Expires: d.current.Expiry, Persisted: d.persisted}
	}
	if d.state == "" {
		return miniQRView{State: "idle", Persisted: d.persisted}
	}
	return miniQRView{State: d.state, Persisted: d.persisted}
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
	d.profileFetched = rec.User.Nickname != ""
	d.persisted = true
	if d.disk != nil {
		if e := d.disk.save(normalized); e != nil {
			d.persisted = false
		}
	}
	if rec.User.AvatarRef == "" {
		d.avatar, d.avatarHash = "", ""
	} else if d.avatarHash != rec.User.AvatarHash {
		if svc := d.account(); svc != nil {
			if data, e := svc.downloadAvatar(ctx, rec.Access); e == nil {
				d.avatar, d.avatarHash = data, rec.User.AvatarHash
			}
		}
	}
	return nil
}

func (d *miniQRDesktop) updateProfile(ctx context.Context, p miniProfile) {
	rec, ok := d.saved()
	if !ok {
		return
	}
	rec.User = p
	d.profileFetched = true
	if raw, e := json.Marshal(rec); e == nil {
		d.session = raw
		d.persisted = true
		if d.disk != nil && d.disk.save(raw) != nil {
			d.persisted = false
		}
	}
	if p.AvatarRef == "" {
		d.avatar, d.avatarHash = "", ""
	} else if d.avatarHash != p.AvatarHash {
		if svc := d.account(); svc != nil {
			if data, e := svc.downloadAvatar(ctx, rec.Access); e == nil {
				d.avatar, d.avatarHash = data, p.AvatarHash
			}
		}
	}
}

// ensureFresh 在 access 临近/已经过期时用 refresh 续期（云端轮换
// refresh，必须把新会话落盘）。网络类失败保留登录态、30 秒后重试；
// 云端明确说会话失效才打回过期。调用方须持有 d.mu。
func (d *miniQRDesktop) ensureFresh(ctx context.Context) {
	rec, ok := d.saved()
	if !ok || rec.Expiry > time.Now().Add(time.Minute).UnixMilli() {
		return
	}
	svc := d.account()
	if rec.Refresh == "" || svc == nil {
		clear(d.session)
		d.session = nil
		d.state = "expired"
		return
	}
	if time.Now().Before(d.refreshRetryAfter) {
		return
	}
	raw, e := svc.refreshSession(ctx, rec.Refresh)
	if e != nil {
		var q *miniQRError
		if errors.As(e, &q) && q.Code == "SESSION_EXPIRED" {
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

func (d *miniQRDesktop) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/wechat/qr" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if r.Method == "GET" {
			d.ensureFresh(r.Context())
			d.syncProfile(r.Context())
			emitChat(w, d.view())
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
		// set_avatar 带 base64 头像（原图上限 2MB），请求体按 4MB 封顶。
		var cmd struct {
			Action      string `json:"Action"`
			Nickname    string `json:"nickname"`
			Account     string `json:"account"`
			Password    string `json:"password"`
			Extension   string `json:"extension"`
			BytesBase64 string `json:"bytes_base64"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&cmd) != nil {
			miniLoginError(w, 400, "请求格式不对，请重试")
			return
		}
		if d.svc == nil {
			emitChat(w, d.view())
			return
		}
		switch cmd.Action {
		case "start":
			if d.state == "confirmed" {
				miniLoginError(w, 409, "已经登录了，先退出再重新扫码")
				return
			}
			d.current = miniQRStart{}
			d.state = "idle"
			q, e := d.svc.start(r.Context())
			if e != nil {
				miniLoginError(w, 502, e.Error())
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
					miniLoginError(w, 502, "本机登录记录没删掉，请重试")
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
				miniLoginError(w, 502, e.Error())
				return
			}
			if p.Status == "confirmed" {
				if e := d.adoptSession(r.Context(), p.Session); e != nil {
					d.current = miniQRStart{}
					d.state = "expired"
					miniLoginError(w, 502, "扫码已确认，但登录会话没接住，请重新扫码")
					return
				}
			}
		case "password_login", "register":
			svc := d.account()
			if svc == nil {
				miniLoginError(w, 502, "账号登录服务未就绪")
				return
			}
			account := strings.TrimSpace(cmd.Account)
			if account == "" || cmd.Password == "" {
				miniLoginError(w, 400, "请填写账号和密码")
				return
			}
			raw, e := svc.passwordLogin(r.Context(), account, cmd.Password, cmd.Action == "register")
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			if e := d.adoptSession(r.Context(), raw); e != nil {
				miniLoginError(w, 502, "登录会话没接住，请重试")
				return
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
			p, e := svc.setNickname(r.Context(), rec.Access, nickname)
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			d.updateProfile(r.Context(), p)
		case "set_avatar":
			d.ensureFresh(r.Context())
			rec, ok := d.saved()
			svc := d.account()
			if !ok || svc == nil {
				miniLoginError(w, 401, "请先登录再设置头像")
				return
			}
			ext := strings.ToLower(strings.TrimSpace(cmd.Extension))
			raw, e := base64.StdEncoding.DecodeString(cmd.BytesBase64)
			if e != nil || len(raw) == 0 || len(raw) > 2<<20 ||
				!(strings.HasPrefix(string(raw), "\x89PNG") || strings.HasPrefix(string(raw), "\xff\xd8")) {
				miniLoginError(w, 400, "头像仅支持 2MB 以内的 PNG/JPG 图片")
				return
			}
			if strings.HasPrefix(string(raw), "\xff\xd8") {
				ext = "jpg"
			} else {
				ext = "png"
			}
			p, e := svc.uploadAvatar(r.Context(), rec.Access, ext, cmd.BytesBase64)
			if e != nil {
				miniLoginError(w, 502, e.Error())
				return
			}
			// 本地这份就是刚上传的图，直接缓存，不必再下载一遍。
			mimeType := "image/png"
			if ext == "jpg" {
				mimeType = "image/jpeg"
			}
			d.avatar = "data:" + mimeType + ";base64," + cmd.BytesBase64
			d.avatarHash = p.AvatarHash
			d.updateProfile(r.Context(), p)
		case "refresh_profile":
			d.ensureFresh(r.Context())
			d.profileFetched = false
			d.syncProfile(r.Context())
		default:
			miniLoginError(w, 400, "未知操作")
			return
		}
		emitChat(w, d.view())
	})
}
