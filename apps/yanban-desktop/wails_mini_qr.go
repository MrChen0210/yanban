package main

import (
	"bytes"
	"context"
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
	Scene  string `json:"qr_scene"`
	Secret string `json:"poll_token"`
	Image  string `json:"qr_image"`
	Expiry int64  `json:"expires_at_ms"`
}
type miniQRPoll struct {
	Status  string          `json:"status"`
	Session json.RawMessage `json:"session"`
}
type miniQRError struct {
	Code string `json:"code"`
}

func (e *miniQRError) Error() string { return e.Code }
func newMiniQRClient(endpoint string) (*miniQRClient, error) {
	u, e := url.Parse(endpoint)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid HTTPS login endpoint")
	}
	return &miniQRClient{endpoint, &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *miniQRClient) call(ctx context.Context, fields map[string]string, out any) error {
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
		return errors.New("login service unavailable")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New("login service HTTP error")
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if e != nil || len(raw) >= 1<<20 {
		return errors.New("invalid login response")
	}
	var envelope struct {
		OK    bool
		Data  json.RawMessage
		Error miniQRError
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return errors.New("invalid login response")
	}
	if !envelope.OK {
		switch envelope.Error.Code {
		case "SCENE_EXPIRED", "SCENE_USED":
			return &envelope.Error
		}
		return errors.New("login service rejected request")
	}
	return json.Unmarshal(envelope.Data, out)
}
func (c *miniQRClient) start(ctx context.Context) (miniQRStart, error) {
	var s miniQRStart
	e := c.call(ctx, map[string]string{"action": "wechat_scene_create"}, &s)
	if e == nil && (len(s.Scene) != 24 || len(s.Secret) < 16 || len(s.Secret) > 512 || !strings.HasPrefix(s.Image, "data:image/png;base64,") || s.Expiry <= time.Now().UnixMilli()) {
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
