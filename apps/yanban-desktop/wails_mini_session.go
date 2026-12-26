package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type miniSavedSession struct {
	Endpoint string `json:"endpoint"`
	Access   string `json:"access_token"`
	Expiry   int64  `json:"expires_at_ms"`
}
type miniSessionDisk struct{ path, endpoint string }

func (s *miniSessionDisk) save(raw json.RawMessage) error {
	var rec miniSavedSession
	if json.Unmarshal(raw, &rec) != nil || rec.Access == "" || len(rec.Access) > 4096 || rec.Expiry <= time.Now().UnixMilli() {
		return errors.New("cannot store invalid login")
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
	if json.Unmarshal(plain, &rec) != nil || rec.Endpoint != s.endpoint || rec.Access == "" || len(rec.Access) > 4096 || rec.Expiry <= time.Now().UnixMilli() {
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
