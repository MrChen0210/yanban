package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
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
	// Refresh 用于 access 过期后静默续期（服务端刷新即轮换）：
	// 与 access 一样只在 DPAPI 加密的会话文件里落盘（仅当前 Windows 用户可解密），
	// 明文绝不写入磁盘或日志；旧版落盘无 refresh 的会话仍按原规则处理。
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
	if err != nil {
		return errors.New("cannot store invalid login")
	}
	// access 已过期但带 refresh 的会话仍要保存：重启后先凭 refresh 静默续期，
	// 避免更新/重启时恰好卡在 2 小时 access 边界就掉登录。
	if rec.Expiry <= time.Now().UnixMilli() && strings.TrimSpace(rec.Refresh) == "" {
		return errors.New("cannot store expired login without refresh token")
	}
	rec.Endpoint = s.endpoint
	// access + refresh 一并经 DPAPI 加密后落盘（仅当前系统用户可解密），明文不落盘。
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
	if json.Unmarshal(plain, &rec) != nil || rec.Endpoint != s.endpoint || rec.Access == "" || len(rec.Access) > 4096 || len(rec.Refresh) > 4096 {
		return nil, errors.New("login unavailable")
	}
	// 旧版落盘的会话没有 refresh_token：access 过期即视为不可用（与旧行为一致）；
	// 新版落盘带 refresh 的会话即使 access 已过期也返回，由 ensureFresh 启动时续期。
	if rec.Expiry <= time.Now().UnixMilli() && strings.TrimSpace(rec.Refresh) == "" {
		return nil, errors.New("login expired")
	}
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
