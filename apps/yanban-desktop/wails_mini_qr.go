package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// 微信扫码登录的云端入口（CloudBase 云函数 yanbanAuth 的 HTTP 入口）。
// 此前只读环境变量 YANBAN_WECHAT_AUTH_URL，正式安装包没人设这个变量，
// 桌面端永远是 unconfigured——主人看到的就是「微信登录没做」。
// 现在默认走现网入口，环境变量仅作联调覆盖（设为非法值即明确停用）。
const defaultWechatAuthURL = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth"

type miniQRClient struct {
	endpoint string
	client   *http.Client
}
type miniQRStart struct {
	Scene   string `json:"qr_scene"`
	Secret  string `json:"poll_token"`
	Image   string `json:"qr_image"`
	QRError string `json:"qr_error"`
	Expiry  int64  `json:"expires_at_ms"`
}
type miniQRPoll struct {
	Status  string          `json:"status"`
	Session json.RawMessage `json:"session"`
}

// miniProfile 是云函数 publicUser 的桌面子集：昵称/头像引用随会话一起
// 落盘（DPAPI 加密），重启后侧栏直接显示，不必再扫码才知道是谁。
type miniProfile struct {
	Nickname    string `json:"nickname,omitempty"`
	Account     string `json:"account,omitempty"`
	EmailMasked string `json:"email_masked,omitempty"`
	WechatBound bool   `json:"wechat_bound,omitempty"`
	AvatarRef   string `json:"avatar_ref,omitempty"`
	AvatarHash  string `json:"avatar_hash,omitempty"`
	UpdatedAtMs int64  `json:"updated_at_ms,omitempty"`
}

// needsSetup：云端给微信新用户自动起的昵称是「微信用户+openid 后四位」，
// 头像为空。任一成立就该在登录后引导设头像昵称（桌面端可直接设，
// 不依赖小程序新版是否已发布）。
func (p miniProfile) needsSetup() bool {
	name := strings.TrimSpace(p.Nickname)
	if name == "" || p.AvatarRef == "" {
		return true
	}
	return strings.HasPrefix(name, "微信用户") && utf8.RuneCountInString(name) == 8
}

type miniQRError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *miniQRError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

func newMiniQRClient(endpoint string) (*miniQRClient, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid HTTPS login endpoint")
	}
	// 头像下载的 base64 可达约 2.7MB，超时给足；其余动作都是小请求。
	return &miniQRClient{endpoint, &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *miniQRClient) call(ctx context.Context, fields map[string]any, out any) error {
	b, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(b))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	r, e := c.client.Do(req)
	if e != nil {
		return errors.New("连不上登录服务，请检查网络后重试")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("登录服务暂时不可用，请稍后重试")
	}
	// 头像 bytes_base64 上限 2MB 原图，信封按 4MB 封顶。
	raw, e := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if e != nil || len(raw) >= 4<<20 {
		return errors.New("登录服务返回异常，请重试")
	}
	var envelope struct {
		OK    bool
		Data  json.RawMessage
		Error miniQRError
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return errors.New("登录服务返回异常，请重试")
	}
	if !envelope.OK {
		// 云端 message 是给用户看的中文（如「二维码已过期」「密码错误」），
		// 原样透传；没有 message 时才退回通用文案，不把 code 甩给用户。
		if envelope.Error.Code != "" {
			return &envelope.Error
		}
		return errors.New("登录服务拒绝了这次请求，请重试")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}

func (c *miniQRClient) start(ctx context.Context) (miniQRStart, error) {
	var s miniQRStart
	e := c.call(ctx, map[string]any{"action": "wechat_scene_create"}, &s)
	// 现网小程序码是 JPEG（微信 getwxacode 返回），此前只认 PNG，
	// 即使配了地址也必报 invalid login QR。两种都认，并校验魔数。
	if e == nil && !validQRImage(s.Image) {
		if s.QRError != "" {
			e = errors.New(s.QRError)
		} else {
			e = errors.New("登录二维码生成失败，请重试")
		}
	}
	if e == nil && (len(s.Scene) != 24 || len(s.Secret) < 16 || len(s.Secret) > 512 || s.Expiry <= time.Now().UnixMilli()) {
		e = errors.New("登录二维码生成失败，请重试")
	}
	if e != nil {
		return miniQRStart{}, e
	}
	return s, nil
}

func validQRImage(image string) bool {
	for _, prefix := range []string{"data:image/png;base64,", "data:image/jpeg;base64,"} {
		if strings.HasPrefix(image, prefix) {
			raw, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(image, prefix))
			if e != nil || len(raw) < 100 || len(raw) > 1<<20 {
				return false
			}
			if strings.Contains(prefix, "png") {
				return bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'})
			}
			return bytes.HasPrefix(raw, []byte{0xff, 0xd8})
		}
	}
	return false
}

func (c *miniQRClient) poll(ctx context.Context, s miniQRStart) (miniQRPoll, error) {
	var result miniQRPoll
	if s.Scene == "" || s.Secret == "" || s.Expiry <= time.Now().UnixMilli() {
		return result, &miniQRError{Code: "SCENE_EXPIRED", Message: "二维码已过期，请刷新后重扫"}
	}
	e := c.call(ctx, map[string]any{"action": "wechat_poll", "qr_scene": s.Scene, "poll_token": s.Secret}, &result)
	if e == nil && result.Status != "pending" && result.Status != "confirmed" {
		e = errors.New("登录状态异常，请刷新二维码重试")
	}
	if e != nil {
		return miniQRPoll{}, e
	}
	return result, nil
}

// 以下动作与云函数 yanbanAuth 的现网契约一一对应（service.js handle 分发）：
// refresh / session / profile_update / avatar_upload / avatar_download /
// login_password / register / logout。access_token 有效期只有 2 小时，
// refresh_token 30 天且每次刷新轮换——桌面必须存 refresh 并自动续，
// 否则登录两小时后就被打回未登录（此前正是如此）。

func (c *miniQRClient) refreshSession(ctx context.Context, refreshToken string) (json.RawMessage, error) {
	var raw json.RawMessage
	e := c.call(ctx, map[string]any{"action": "refresh", "refresh_token": refreshToken}, &raw)
	return raw, e
}

func (c *miniQRClient) passwordLogin(ctx context.Context, account, password string, register bool) (json.RawMessage, error) {
	action := "login_password"
	if register {
		action = "register"
	}
	var raw json.RawMessage
	e := c.call(ctx, map[string]any{"action": action, "account": account, "password": password}, &raw)
	return raw, e
}

func (c *miniQRClient) profile(ctx context.Context, access string) (miniProfile, error) {
	var p miniProfile
	e := c.call(ctx, map[string]any{"action": "session", "access_token": access}, &p)
	return p, e
}

func (c *miniQRClient) setNickname(ctx context.Context, access, nickname string) (miniProfile, error) {
	var p miniProfile
	e := c.call(ctx, map[string]any{"action": "profile_update", "access_token": access, "nickname": nickname}, &p)
	return p, e
}

func (c *miniQRClient) uploadAvatar(ctx context.Context, access, extension, bytesBase64 string) (miniProfile, error) {
	var p miniProfile
	e := c.call(ctx, map[string]any{"action": "avatar_upload", "access_token": access, "extension": extension, "bytes_base64": bytesBase64}, &p)
	return p, e
}

// downloadAvatar 返回可直接放进 <img src> 的 data URL；云端没头像时报错，
// 调用方按「还没设头像」处理，不当故障弹给用户。
func (c *miniQRClient) downloadAvatar(ctx context.Context, access string) (string, error) {
	var out struct {
		Extension   string `json:"extension"`
		BytesBase64 string `json:"bytes_base64"`
	}
	if e := c.call(ctx, map[string]any{"action": "avatar_download", "access_token": access}, &out); e != nil {
		return "", e
	}
	raw, e := base64.StdEncoding.DecodeString(out.BytesBase64)
	if e != nil || len(raw) == 0 || len(raw) > 2<<20 {
		return "", errors.New("云端头像数据异常")
	}
	mime := "image/png"
	if bytes.HasPrefix(raw, []byte{0xff, 0xd8}) {
		mime = "image/jpeg"
	} else if !bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'}) {
		return "", errors.New("云端头像数据异常")
	}
	return "data:" + mime + ";base64," + out.BytesBase64, nil
}

func (c *miniQRClient) logout(ctx context.Context, access string) error {
	return c.call(ctx, map[string]any{"action": "logout", "access_token": access}, nil)
}
