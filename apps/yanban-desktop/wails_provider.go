package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
)

type providerConfig struct {
	Endpoint        string `json:"endpoint"`
	Model           string `json:"model"`
	Key             string `json:"key"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}
type providerSettings struct {
	path      string
	mu        sync.Mutex
	configure func(string, string, string) (*compatibleModel, error)
	// BATCH7: fail-closed 损坏拷贝备份标记。
	recoveredBackup bool
	recoveredFile   string
	backupErr       string
}

func newProviderSettings(path string) *providerSettings {
	return &providerSettings{path: path, configure: newCompatibleModel}
}

func (s *providerSettings) failCorrupt(primary error) error {
	s.recoveredBackup = false
	s.recoveredFile = ""
	s.backupErr = ""
	bp, be := durableBackupCorrupt(s.path, nil)
	if be != nil {
		s.backupErr = be.Error()
		return fmt.Errorf("%v；损坏文件备份失败：%v", primary, be)
	}
	s.recoveredBackup = true
	s.recoveredFile = bp
	return primary
}

func (s *providerSettings) recoveryStatus() map[string]any {
	out := map[string]any{"recovered_backup": s.recoveredBackup}
	if s.recoveredFile != "" {
		out["recovered_file"] = s.recoveredFile
	}
	if s.backupErr != "" {
		out["recovered_backup_error"] = s.backupErr
	}
	return out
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
		return cfg, s.failCorrupt(errors.New("credential storage unreadable"))
	}
	raw, e := providerProtect(b, false)
	if e != nil {
		return cfg, s.failCorrupt(e)
	}
	defer clear(raw)
	if json.Unmarshal(raw, &cfg) != nil || cfg.Key == "" || cfg.Endpoint == "" || cfg.Model == "" {
		return cfg, s.failCorrupt(errors.New("invalid configuration"))
	}
	s.recoveredBackup = false
	s.recoveredFile = ""
	s.backupErr = ""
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
	return durableAtomicWrite(s.path, b, 0600)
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
	if model != nil {
		model.effortProfile = "custom"
		if cfg.ReasoningEffort != "" {
			model.reasoningEffort = cfg.ReasoningEffort
		}
	}
	return model
}

func normalizeReasoningEffort(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "", "auto", "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return v, true
	}
	return "", false
}

func humanProviderConfigError(endpoint, model, key, effort string, allowListOnly bool) string {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return "Base URL 不能为空，请填写完整的 https:// 接口地址（例如 https://api.example.com/v1/chat/completions）"
	}
	if len(ep) > 2048 {
		return "Base URL 过长（上限 2048 字符）"
	}
	if u, e := url.Parse(ep); e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return "Base URL 必须是合法的 https:// 地址，且不能包含账号信息、查询参数或片段（例如 https://api.example.com/v1/chat/completions）"
	}
	if strings.TrimSpace(key) == "" {
		return "API 密钥不能为空（保存后只加密存储在本机凭据库，不会回显）"
	}
	if len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return "API 密钥格式不合法（不能包含换行且最长 4096 字符）"
	}
	if !allowListOnly {
		m := strings.TrimSpace(model)
		if m == "" {
			return "模型名称不能为空，请填写接口支持的模型 ID"
		}
		if strings.TrimSpace(model) != model || len(model) > 200 || strings.ContainsAny(model, "\r\n") {
			return "模型名称格式不合法（不能含换行，最长 200 字符）"
		}
	}
	if _, ok := normalizeReasoningEffort(effort); !ok {
		return "思考等级不合法：仅支持 auto / none / minimal / low / medium / high / xhigh / max"
	}
	return ""
}
func (s *providerSettings) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/provider" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var q struct {
			Action          string `json:"action"`
			Endpoint        string `json:"endpoint"`
			Model           string `json:"model"`
			Key             string `json:"key"`
			BaseURL         string `json:"base_url"`
			ModelName       string `json:"model_name"`
			APIKey          string `json:"api_key"`
			ReasoningEffort string `json:"reasoning_effort"`
			ThinkingLevel   string `json:"thinking_level"`
		}
		if r.Method == "POST" {
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
			d.DisallowUnknownFields()
			if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
			if q.Action != "save" && q.Action != "test" && q.Action != "models" && q.Action != "fetch_models" && q.Action != "delete" {
				http.Error(w, "不支持的 provider action（仅支持 save/test/models/fetch_models/delete）", 400)
				return
			}
		} else if r.Method != "GET" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		// Backend field validation for custom model config: accept both the
		// legacy field names and friendly aliases, then validate with readable
		// Chinese errors.
		if q.Endpoint == "" {
			q.Endpoint = q.BaseURL
		}
		if q.Model == "" {
			q.Model = q.ModelName
		}
		if q.Key == "" {
			q.Key = q.APIKey
		}
		effortRaw := q.ReasoningEffort
		if strings.TrimSpace(effortRaw) == "" {
			effortRaw = q.ThinkingLevel
		}
		effortSet := strings.TrimSpace(q.ReasoningEffort) != "" || strings.TrimSpace(q.ThinkingLevel) != ""
		s.mu.Lock()
		view := func(cfg providerConfig) {
			emitChat(w, map[string]any{"endpoint": cfg.Endpoint, "model": cfg.Model, "has_key": cfg.Key != "",
				"reasoning_effort": cfg.ReasoningEffort})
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
			rec := s.recoveryStatus()
			s.mu.Unlock()
			presetRecoveryFail(w, "stored settings unavailable", rec)
			return
		}
		if r.Method == "GET" {
			s.mu.Unlock()
			view(old)
			return
		}
		cfg := providerConfig{Endpoint: q.Endpoint, Model: q.Model, Key: q.Key}
		cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
		cfg.Model = strings.TrimSpace(cfg.Model)
		cfg.Key = strings.TrimSpace(cfg.Key)
		if cfg.Key == "" && cfg.Endpoint == old.Endpoint {
			cfg.Key = old.Key
		}
		effort, ok := normalizeReasoningEffort(effortRaw)
		if !ok {
			s.mu.Unlock()
			http.Error(w, "思考等级不合法：仅支持 auto / none / minimal / low / medium / high / xhigh / max", 400)
			return
		}
		if !effortSet && cfg.Endpoint == old.Endpoint {
			effort = old.ReasoningEffort
		}
		cfg.ReasoningEffort = effort
		modelID := cfg.Model
		if q.Action == "models" || q.Action == "fetch_models" {
			modelID = "list-only"
		}
		if msg := humanProviderConfigError(cfg.Endpoint, cfg.Model, cfg.Key, cfg.ReasoningEffort, q.Action == "models" || q.Action == "fetch_models"); msg != "" {
			s.mu.Unlock()
			if q.Action == "fetch_models" {
				code := "invalid_config"
				if strings.Contains(msg, "Base URL") {
					code = "invalid_base_url"
				} else if strings.Contains(msg, "密钥") {
					code = "missing_api_key"
				}
				writeModelFetchError(w, "custom", &modelFetchError{Code: code, Message: msg,
					NextAction: "按提示修正 Base URL / 模型名称 / API Key 后重试"}, nil)
				return
			}
			http.Error(w, msg, 400)
			return
		}
		model, e := s.configure(cfg.Endpoint, cfg.Key, modelID)
		if e != nil {
			s.mu.Unlock()
			http.Error(w, "模型配置无法生效：请检查 Base URL、模型名称与 API 密钥格式", 400)
			return
		}
		if model != nil {
			model.effortProfile = "custom"
			if cfg.ReasoningEffort != "" {
				model.reasoningEffort = cfg.ReasoningEffort
			}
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
		if q.Action == "models" || q.Action == "fetch_models" {
			ids, fe := fetchModelListDetailed(r.Context(), model.client, model.endpoint, cfg.Key, "custom")
			if fe != nil {
				writeModelFetchError(w, "custom", fe, nil)
				return
			}
			if q.Action == "fetch_models" {
				writeModelFetchSuccess(w, "custom", "自定义模型", ids, map[string]any{"base_url": cfg.Endpoint})
				return
			}
			emitChat(w, ids)
			return
		}
		if _, e = model.reply(r.Context(), []chatMessage{{"user", "Reply only OK."}}); e != nil {
			http.Error(w, "model connection test failed", 502)
			return
		}
		emitChat(w, map[string]bool{"ok": true})
	})
}
