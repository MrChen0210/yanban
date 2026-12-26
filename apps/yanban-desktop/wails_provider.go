package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type providerConfig struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	Key      string `json:"key"`
}
type providerSettings struct {
	path      string
	mu        sync.Mutex
	configure func(string, string, string) (*compatibleModel, error)
}

func newProviderSettings(path string) *providerSettings {
	return &providerSettings{path: path, configure: newCompatibleModel}
}
func (s *providerSettings) read() (providerConfig, error) {
	var cfg providerConfig
	f, e := os.Open(s.path)
	if e != nil {
		return cfg, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(b) > 65536 {
		return cfg, errors.New("credential storage unreadable")
	}
	raw, e := providerProtect(b, false)
	if e != nil {
		return cfg, e
	}
	defer clear(raw)
	if json.Unmarshal(raw, &cfg) != nil || cfg.Key == "" || cfg.Endpoint == "" || cfg.Model == "" {
		return cfg, errors.New("invalid configuration")
	}
	return cfg, nil
}
func (s *providerSettings) store(cfg providerConfig) error {
	raw, e := json.Marshal(cfg)
	if e != nil {
		return e
	}
	defer clear(raw)
	b, e := providerProtect(raw, true)
	if e != nil {
		return e
	}
	dir := filepath.Dir(s.path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".provider-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}
func (s *providerSettings) model() chatModel {
	s.mu.Lock()
	cfg, e := s.read()
	s.mu.Unlock()
	if e != nil {
		return nil
	}
	model, e := s.configure(cfg.Endpoint, cfg.Key, cfg.Model)
	if e != nil {
		return nil
	}
	return model
}
func (s *providerSettings) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/provider" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var q struct {
			Action string `json:"action"`
			providerConfig
		}
		if r.Method == "POST" {
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			d.DisallowUnknownFields()
			if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
			if q.Action != "save" && q.Action != "test" && q.Action != "models" && q.Action != "delete" {
				http.Error(w, "invalid action", 400)
				return
			}
		} else if r.Method != "GET" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		s.mu.Lock()
		view := func(cfg providerConfig) {
			emitChat(w, map[string]any{"endpoint": cfg.Endpoint, "model": cfg.Model, "has_key": cfg.Key != ""})
		}
		if q.Action == "delete" {
			// 删除不依赖旧配置可读：配置损坏时也能清掉重填。
			e := os.Remove(s.path)
			s.mu.Unlock()
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				http.Error(w, "could not delete settings", 500)
				return
			}
			view(providerConfig{})
			return
		}
		old, e := s.read()
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			s.mu.Unlock()
			http.Error(w, "stored settings unavailable", 500)
			return
		}
		if r.Method == "GET" {
			s.mu.Unlock()
			view(old)
			return
		}
		cfg := q.providerConfig
		cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
		cfg.Model = strings.TrimSpace(cfg.Model)
		cfg.Key = strings.TrimSpace(cfg.Key)
		if cfg.Key == "" && cfg.Endpoint == old.Endpoint {
			cfg.Key = old.Key
		}
		if len(cfg.Key) > 4096 || len(cfg.Endpoint) > 2048 {
			s.mu.Unlock()
			http.Error(w, "invalid configuration", 400)
			return
		}
		modelID := cfg.Model
		if q.Action == "models" {
			modelID = "list-only"
		}
		model, e := s.configure(cfg.Endpoint, cfg.Key, modelID)
		if e != nil {
			s.mu.Unlock()
			http.Error(w, "invalid configuration or new key required", 400)
			return
		}
		if q.Action == "save" {
			e = s.store(cfg)
			s.mu.Unlock()
			if e != nil {
				http.Error(w, "could not protect or save settings", 500)
				return
			}
			view(cfg)
			return
		}
		s.mu.Unlock()
		if q.Action == "models" {
			ids, err := model.listModels(r.Context())
			switch err {
			case nil:
				emitChat(w, ids)
			case errModelListPath:
				http.Error(w, "list not supported", 404)
			case errModelListAuth:
				http.Error(w, "authentication failed", 401)
			default:
				http.Error(w, "could not list models", 502)
			}
			return
		}
		if _, e = model.reply(r.Context(), []chatMessage{{"user", "Reply only OK."}}); e != nil {
			http.Error(w, "model connection test failed", 502)
			return
		}
		emitChat(w, map[string]bool{"ok": true})
	})
}
