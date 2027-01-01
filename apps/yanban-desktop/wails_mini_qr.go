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
)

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
type miniQRError struct {
	Code string `json:"code"`
}

func (e *miniQRError) Error() string { return e.Code }

type miniCloudError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	NextAction        string `json:"next_action,omitempty"`
	NextStep          string `json:"next_step,omitempty"`
}

func (e *miniCloudError) Error() string {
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
	// 超时 20s：头像下载 base64 可达约 2.7MB。
	return &miniQRClient{endpoint, &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *miniQRClient) call(ctx context.Context, fields map[string]string, out any) error {
	anyFields := make(map[string]any, len(fields))
	for k, v := range fields {
		anyFields[k] = v
	}
	e := c.callJSON(ctx, anyFields, out)
	var ce *miniCloudError
	if errors.As(e, &ce) {
		switch ce.Code {
		case "SCENE_EXPIRED", "SCENE_USED":
			return &miniQRError{ce.Code}
		}
		return errors.New("login service rejected request")
	}
	return e
}

func (c *miniQRClient) callJSON(ctx context.Context, fields map[string]any, out any) error {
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
		return &miniCloudError{Code: "NETWORK_UNAVAILABLE", Message: "无法连接账号服务，请检查网络后重试"}
	}
	defer r.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if e != nil || len(raw) >= 32<<20 {
		return errors.New("invalid login response")
	}
	var envelope struct {
		OK    bool
		Data  json.RawMessage
		Error miniCloudError
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return errors.New("invalid login response")
	}
	if !envelope.OK {
		if envelope.Error.Code == "" {
			envelope.Error.Code = "LOGIN_SERVICE_ERROR"
		}
		return &envelope.Error
	}
	if r.StatusCode != 200 {
		return &miniCloudError{Code: "LOGIN_SERVICE_ERROR", Message: "账号服务暂时不可用，请稍后重试"}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}

type miniEmailCodeResult struct {
	MaskedEmail      string `json:"masked_email"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
	Message          string `json:"message"`
}

type miniEmailVerifyResult struct {
	EmailMasked string `json:"email_masked"`
	Verified    bool   `json:"verified"`
	Message     string `json:"message"`
}

type miniPasswordLoginResult struct {
	AccessToken  string        `json:"access_token"`
	RefreshToken string        `json:"refresh_token,omitempty"`
	ExpiresAtMS  int64         `json:"expires_at_ms"`
	User         *miniAuthUser `json:"user"`
}

func (c *miniQRClient) emailCodeRequest(ctx context.Context, accessToken, email string) (miniEmailCodeResult, error) {
	var out miniEmailCodeResult
	e := c.callJSON(ctx, map[string]any{"action": "email_code_request", "access_token": accessToken, "email": email}, &out)
	return out, e
}

func (c *miniQRClient) emailCodeVerify(ctx context.Context, accessToken, code string) (miniEmailVerifyResult, error) {
	var out miniEmailVerifyResult
	e := c.callJSON(ctx, map[string]any{"action": "email_code_verify", "access_token": accessToken, "code": code}, &out)
	return out, e
}

func (c *miniQRClient) bindPassword(ctx context.Context, accessToken, email, password string) (miniAuthUser, error) {
	var out miniAuthUser
	e := c.callJSON(ctx, map[string]any{"action": "account_bind_password", "access_token": accessToken, "account": email, "password": password}, &out)
	return out, e
}

func (c *miniQRClient) passwordResetCode(ctx context.Context, email string) (miniEmailCodeResult, error) {
	var out miniEmailCodeResult
	e := c.callJSON(ctx, map[string]any{"action": "password_reset_code", "email": email}, &out)
	return out, e
}

func (c *miniQRClient) passwordReset(ctx context.Context, email, code, password string) error {
	var out map[string]any
	return c.callJSON(ctx, map[string]any{"action": "password_reset", "email": email, "code": code, "password": password}, &out)
}

func (c *miniQRClient) loginPassword(ctx context.Context, email, password string) (miniPasswordLoginResult, error) {
	var out miniPasswordLoginResult
	e := c.callJSON(ctx, map[string]any{"action": "login_password", "account": email, "password": password}, &out)
	return out, e
}

// probeAccountExists uses login_password with a random non-matching password to
// learn whether an account with that email already exists without creating
// or merging anything.
func (c *miniQRClient) probeAccountExists(ctx context.Context, email string) (bool, error) {
	probe := "YanbanProbe9" + strings.Repeat("x", 12)
	var out miniPasswordLoginResult
	e := c.callJSON(ctx, map[string]any{"action": "login_password", "account": email, "password": probe}, &out)
	if e == nil {
		// Extremely unlikely: the probe matched an existing password. Treat as occupied.
		return true, nil
	}
	var ce *miniCloudError
	if errors.As(e, &ce) {
		switch ce.Code {
		case "ACCOUNT_NOT_FOUND":
			return false, nil
		case "WRONG_PASSWORD", "PASSWORD_NOT_SET":
			return true, nil
		}
	}
	return false, e
}

func (c *miniQRClient) sessionProfile(ctx context.Context, accessToken string) (miniAuthUser, error) {
	var out miniAuthUser
	e := c.callJSON(ctx, map[string]any{"action": "session", "access_token": accessToken}, &out)
	return out, e
}
func (c *miniQRClient) start(ctx context.Context) (miniQRStart, error) {
	var s miniQRStart
	e := c.call(ctx, map[string]string{"action": "wechat_scene_create"}, &s)
	// 现网小程序码是 JPEG（微信 getwxacode 返回），此前只认 PNG，
	// 即使配了地址也必报 invalid login QR。两种都认，并校验魔数。
	if e == nil && !validQRImage(s.Image) {
		if s.QRError != "" {
			e = errors.New(s.QRError)
		} else {
			e = errors.New("invalid login QR")
		}
	}
	if e == nil && (len(s.Scene) != 24 || len(s.Secret) < 16 || len(s.Secret) > 512 || s.Expiry <= time.Now().UnixMilli()) {
		e = errors.New("invalid login QR")
	}
	if e != nil {
		return miniQRStart{}, e
	}
	return s, nil
}
func (c *miniQRClient) poll(ctx context.Context, s miniQRStart) (miniQRPoll, error) {
	var result miniQRPoll
	if s.Scene == "" || s.Secret == "" || s.Expiry <= time.Now().UnixMilli() {
		return result, &miniQRError{"SCENE_EXPIRED"}
	}
	e := c.call(ctx, map[string]string{"action": "wechat_poll", "qr_scene": s.Scene, "poll_token": s.Secret}, &result)
	if e == nil && result.Status != "pending" && result.Status != "confirmed" {
		e = errors.New("unknown login state")
	}
	if e != nil {
		return miniQRPoll{}, e
	}
	return result, nil
}

func validQRImage(image string) bool {
	for _, prefix := range []string{"data:image/png;base64,", "data:image/jpeg;base64,", "data:image/jpg;base64,"} {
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
