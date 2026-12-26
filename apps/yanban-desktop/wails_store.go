package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

type settings struct {
	Appearance string `json:"appearance"`
	FontScale  int    `json:"font_scale"`
	// ECC 内置常驻规则开关（见 wails_ecc_rules.go）。指针区分
	// 「旧存档/旧客户端没带这个字段」（nil = 默认开启）与用户显式关闭。
	ECCSecurity *bool `json:"ecc_security_review"`
	ECCLearning *bool `json:"ecc_continuous_learning"`
	ECCResearch *bool `json:"ecc_research_first"`
}
type preferences struct {
	path string
	mu   sync.Mutex
}

// normalizeECC 把缺失的 ECC 开关补成默认开启，GET 永远返回明确的
// true/false，设置页不用猜默认态。
func normalizeECC(v *settings) {
	for _, field := range []**bool{&v.ECCSecurity, &v.ECCLearning, &v.ECCResearch} {
		if *field == nil {
			on := true
			*field = &on
		}
	}
}
func valid(v settings) bool {
	return (v.Appearance == "light" || v.Appearance == "dark" || v.Appearance == "system") && v.FontScale >= 1 && v.FontScale <= 6
}
func (p *preferences) read() (settings, error) {
	var v settings
	data, e := os.ReadFile(p.path)
	if errors.Is(e, os.ErrNotExist) {
		v = settings{Appearance: "system", FontScale: 3}
		normalizeECC(&v)
		return v, nil
	}
	if e != nil {
		return v, e
	}
	if e = json.Unmarshal(data, &v); e != nil || !valid(v) {
		return v, errors.New("invalid settings data")
	}
	normalizeECC(&v)
	return v, nil
}
func (p *preferences) write(v settings) error {
	dir := filepath.Dir(p.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".preferences-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(v); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), p.path)
}
func (p *preferences) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/preferences" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		p.mu.Lock()
		defer p.mu.Unlock()
		var v settings
		var e error
		switch r.Method {
		case "GET":
			v, e = p.read()
		case "PUT":
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			defer r.Body.Close()
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
			d.DisallowUnknownFields()
			if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || !valid(v) {
				http.Error(w, "invalid settings", 400)
				return
			}
			// 旧客户端（外观页/字号滑杆）PUT 只带 appearance/font_scale：
			// 没带的 ECC 开关保留存档原值，不许被一次改字号冲回默认开启。
			if old, readErr := p.read(); readErr == nil {
				if v.ECCSecurity == nil {
					v.ECCSecurity = old.ECCSecurity
				}
				if v.ECCLearning == nil {
					v.ECCLearning = old.ECCLearning
				}
				if v.ECCResearch == nil {
					v.ECCResearch = old.ECCResearch
				}
				e = p.write(v)
			} else {
				e = readErr
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", 405)
			return
		}
		if e != nil {
			http.Error(w, "settings storage unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}
