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
}
type preferences struct {
	path string
	mu   sync.Mutex
}

func valid(v settings) bool {
	return (v.Appearance == "light" || v.Appearance == "dark" || v.Appearance == "system") && v.FontScale >= 1 && v.FontScale <= 6
}
func (p *preferences) read() (settings, error) {
	var v settings
	data, e := os.ReadFile(p.path)
	if errors.Is(e, os.ErrNotExist) {
		return settings{"system", 3}, nil
	}
	if e != nil {
		return v, e
	}
	if e = json.Unmarshal(data, &v); e != nil || !valid(v) {
		return v, errors.New("invalid settings data")
	}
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
			if _, e = p.read(); e == nil {
				e = p.write(v)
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
