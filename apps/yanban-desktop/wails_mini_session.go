package main

import (
	"encoding/json"
	"errors"
	"os"
	"time"
)

type miniAuthUser struct {
	ID            string `json:"id,omitempty"`
	Account       string `json:"account,omitempty"`
	Nickname      string `json:"nickname,omitempty"`
	EmailMasked   string `json:"email_masked,omitempty"`
	EmailVerified bool   `json:"email_verified,omitempty"`
	PhoneMasked   string `json:"phone_masked,omitempty"`
	PasswordSet   bool   `json:"password_set,omitempty"`
	WechatBound   bool   `json:"wechat_bound,omitempty"`
	AvatarRef     string `json:"avatar_ref,omitempty"`
	AvatarHash    string `json:"avatar_hash,omitempty"`
	UpdatedAtMS   int64  `json:"updated_at_ms,omitempty"`
}

type miniSavedSession struct {
	Endpoint string `json:"endpoint,omitempty"`
	Access   string `json:"access_token"`
	// Refresh 只活在内存会话里供本次运行续期；disk.save 落盘前剥离，
	// refresh_token 永不落盘（服务器批次安全契约）。
	Refresh string        `json:"refresh_token,omitempty"`
	Expiry  int64         `json:"expires_at_ms"`
	User    *miniAuthUser `json:"user,omitempty"`
}

func (s miniSavedSession) valid() bool {
	return s.Access != "" && len(s.Access) <= 4096 && len(s.Refresh) <= 4096 &&
		(s.Expiry > time.Now().UnixMilli() || s.Refresh != "")
}

func parseMiniSession(raw json.RawMessage) (miniSavedSession, error) {
	var rec miniSavedSession
	if json.Unmarshal(raw, &rec) != nil || !rec.valid() {
		return miniSavedSession{}, errors.New("登录会话无效，请重新登录")
	}
	return rec, nil
}

type miniSessionDisk struct{ path, endpoint string }

func (s *miniSessionDisk) save(raw json.RawMessage) error {
	rec, err := parseMiniSession(raw)
	if err != nil || rec.Expiry <= time.Now().UnixMilli() {
		return errors.New("cannot store invalid login")
	}
	rec.Endpoint = s.endpoint
	rec.Refresh = "" // refresh_token 永不落盘
	plain, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := providerProtect(plain, true)
	if err != nil {
		return err
	}
	return durableAtomicWrite(s.path, sealed, 0600)
}
func (s *miniSessionDisk) load() (json.RawMessage, error) {
	info, err := os.Lstat(s.path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return nil, errors.New("invalid encrypted login")
	}
	packed, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	plain, err := providerProtect(packed, false)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var rec miniSavedSession
	if json.Unmarshal(plain, &rec) != nil || rec.Endpoint != s.endpoint || rec.Access == "" || len(rec.Access) > 4096 || rec.Expiry <= time.Now().UnixMilli() {
		return nil, errors.New("login unavailable")
	}
	// rec intentionally keeps only access token, expiry and public user
	// summary; refresh_token is never persisted on disk.
	rec.Refresh = ""
	rec.Endpoint = ""
	return json.Marshal(rec)
}
func (s *miniSessionDisk) forget() error {
	e := os.Remove(s.path)
	if os.IsNotExist(e) {
		return nil
	}
	return e
}
