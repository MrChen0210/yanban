package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// miniSavedSession 是云端会话在桌面端的落盘形状（DPAPI 加密后存文件）。
// access_token 只活 2 小时，refresh_token 30 天轮换——两者都必须存，
// 否则重启/隔天就得重扫。此前只存 access 且 load 时过期即丢弃，
// 等于登录最多保 2 小时。User 是 publicUser 子集，重启后侧栏
// 直接显示昵称/头像状态，不必先联网。
type miniSavedSession struct {
	Endpoint string      `json:"endpoint,omitempty"`
	Access   string      `json:"access_token"`
	Refresh  string      `json:"refresh_token,omitempty"`
	Expiry   int64       `json:"expires_at_ms"`
	User     miniProfile `json:"user,omitempty"`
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
		return err
	}
	rec.Endpoint = s.endpoint
	plain, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := providerProtect(plain, true)
	if err != nil {
		return err
	}
	folder := filepath.Dir(s.path)
	if err = os.MkdirAll(folder, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(folder, ".wx-login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(sealed); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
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
	// access 已过期但有 refresh 时仍恢复，桌面端会先刷新再用；
	// 旧版落盘没有 refresh，过期即视为未登录（与旧行为一致）。
	if json.Unmarshal(plain, &rec) != nil || rec.Endpoint != s.endpoint || !rec.valid() {
		return nil, errors.New("login unavailable")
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
