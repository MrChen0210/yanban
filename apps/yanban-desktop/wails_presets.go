package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
)

// Vendor presets copied from the reference core (crates/yanban-core/src/provider_presets.rs):
// verified OpenAI-compatible base URLs only. No model catalog is invented here:
// each provider's real GET {base}/models is queried with the saved key and any
// failure is reported as-is.
type vendorPreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Docs     string `json:"docs"`
	Note     string `json:"note"`
}

var vendorPresetList = []vendorPreset{
	{"deepseek", "DeepSeek", "https://api.deepseek.com/v1", "https://api-docs.deepseek.com/", "真实目录 GET /models"},
	{"kimi", "Kimi", "https://api.moonshot.cn/v1", "https://platform.moonshot.cn/docs/intro", "中国大陆端点；模型目录以授权返回为准"},
	{"zhipu", "GLM · 智谱", "https://open.bigmodel.cn/api/paas/v4", "https://docs.bigmodel.cn/", "若目录接口不可用需使用官方模型 ID 测试；不虚构目录"},
	{"dashscope", "通义 · 百炼", "https://dashscope.aliyuncs.com/compatible-mode/v1", "https://help.aliyun.com/zh/model-studio/", "北京端点；其他地域需修改地址"},
	{"volcengine", "豆包 · 火山方舟", "https://ark.cn-beijing.volces.com/api/v3", "https://www.volcengine.com/docs/82379", "模型或推理接入点 ID 取决于账户授权"},
	{"minimax", "MiniMax", "https://api.minimaxi.com/v1", "https://platform.minimaxi.com/docs/api-reference/text-openai-api", "模型目录接口可能不提供，需官方 ID 实测"},
}

// presetAliases 认前端兜底清单里的旧 id，落到同一家厂商（本地 1.3.24）。
var presetAliases = map[string]string{"qwen": "dashscope", "doubao": "volcengine"}

func vendorPresetByID(id string) (vendorPreset, bool) {
	if alias, ok := presetAliases[id]; ok {
		id = alias
	}
	for _, p := range vendorPresetList {
		if p.ID == id {
			return p, true
		}
	}
	return vendorPreset{}, false
}

func (p vendorPreset) chatEndpoint() string {
	return strings.TrimRight(p.Endpoint, "/") + "/chat/completions"
}

type presetConfig struct {
	Key   string `json:"key"`
	Model string `json:"model"`
}

type presetStore struct {
	path      string
	mu        sync.Mutex
	configure func(string, string, string) (*compatibleModel, error)
	onChange  func()
	// test hook: override vendor base endpoint (e.g. local TLS mock upstream).
	endpointBase string
	// BATCH16: 模型目录拉取测试钩子（mock TLS 上游）；生产为 nil 使用标准客户端。
	fetchClient *http.Client
	// BATCH7: fail-closed 损坏拷贝备份标记（不移动/不覆盖原损坏文件）。
	recoveredBackup bool
	recoveredFile   string
	backupErr       string
}

func (s *presetStore) failCorruptLocked(primary error) error {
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

func (s *presetStore) recoveryStatus() map[string]any {
	out := map[string]any{"recovered_backup": s.recoveredBackup}
	if s.recoveredFile != "" {
		out["recovered_file"] = s.recoveredFile
	}
	if s.backupErr != "" {
		out["recovered_backup_error"] = s.backupErr
	}
	return out
}

func presetRecoveryFail(w http.ResponseWriter, msg string, rec map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(500)
	m := map[string]any{"error": msg}
	for k, v := range rec {
		m[k] = v
	}
	_ = json.NewEncoder(w).Encode(m)
}

func (s *presetStore) endpointFor(p vendorPreset) string {
	if base := strings.TrimRight(strings.TrimSpace(s.endpointBase), "/"); base != "" {
		return base + "/chat/completions"
	}
	return p.chatEndpoint()
}

func newPresetStore(path string) *presetStore {
	return &presetStore{path: path, configure: newCompatibleModel}
}

func validPresetConfig(cfg presetConfig) bool {
	if len(cfg.Key) > 4096 || len(cfg.Model) > 200 || strings.ContainsAny(cfg.Key+cfg.Model, "\r\n") {
		return false
	}
	return strings.TrimSpace(cfg.Model) == cfg.Model && strings.TrimSpace(cfg.Key) == cfg.Key
}

// readLocked returns the saved preset credentials. A missing file is an empty
// map; an unreadable/corrupt file returns an error and is never overwritten.
func (s *presetStore) readLocked() (map[string]presetConfig, error) {
	out := map[string]presetConfig{}
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	_ = f.Close()
	if e != nil || len(b) > 65536 {
		return nil, s.failCorruptLocked(errors.New("credential storage unreadable"))
	}
	raw, e := providerProtect(b, false)
	if e != nil {
		return nil, s.failCorruptLocked(e)
	}
	defer clear(raw)
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return nil, s.failCorruptLocked(errors.New("invalid preset configuration"))
	}
	for id, cfg := range out {
		if _, ok := vendorPresetByID(id); !ok || !validPresetConfig(cfg) {
			return nil, s.failCorruptLocked(errors.New("invalid preset configuration"))
		}
	}
	s.recoveredBackup = false
	s.recoveredFile = ""
	s.backupErr = ""
	return out, nil
}

func (s *presetStore) storeLocked(all map[string]presetConfig) error {
	raw, e := json.Marshal(all)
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

type presetView struct {
	vendorPreset
	Configured bool   `json:"configured"`
	HasKey     bool   `json:"has_key"`
	Model      string `json:"model"`
}

func presetViews(all map[string]presetConfig) []presetView {
	out := make([]presetView, 0, len(vendorPresetList))
	for _, p := range vendorPresetList {
		cfg := all[p.ID]
		out = append(out, presetView{vendorPreset: p, Configured: cfg.Key != "", HasKey: cfg.Key != "", Model: cfg.Model})
	}
	return out
}

func (s *presetStore) modelFor(id, modelOverride string) (*compatibleModel, error) {
	p, ok := vendorPresetByID(id)
	if !ok {
		return nil, errors.New("unknown provider preset")
	}
	s.mu.Lock()
	all, e := s.readLocked()
	s.mu.Unlock()
	if e != nil {
		return nil, errors.New("preset storage unavailable")
	}
	cfg := all[p.ID]
	if cfg.Key == "" {
		return nil, errors.New("preset key not configured")
	}
	model := strings.TrimSpace(modelOverride)
	if model == "" {
		model = cfg.Model
	}
	if model == "" || len(model) > 200 {
		return nil, errors.New("preset model not selected")
	}
	m, e := s.configure(s.endpointFor(p), cfg.Key, model)
	if e != nil {
		return nil, e
	}
	if m != nil {
		// BATCH16: 厂商预设模型按厂商协议映射思考等级（DeepSeek/Kimi/GLM/百炼/火山/MiniMax）。
		m.effortProfile = "preset:" + p.ID
	}
	return m, nil
}

// middleware handles GET/POST /migration/provider-presets:
// save / delete / test / models. Keys are stored with DPAPI (Windows) and
// never returned; save persists and immediately takes effect for models/chat.
func (s *presetStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isFetchAlias := r.URL.Path == "/migration/custom-provider" || r.URL.Path == "/migration/custom_provider_fetch_models"
		if r.URL.Path != "/migration/provider-presets" && !isFetchAlias {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		var q struct {
			Action   string   `json:"action"`
			ID       string   `json:"id"`
			Provider string   `json:"provider"`
			PresetID string   `json:"preset_id"`
			Name     string   `json:"name"`
			Models   []string `json:"models"`
			Preset   string   `json:"preset"`
			Key      string   `json:"key"`
			APIKey   string   `json:"api_key"`
			BaseURL  string   `json:"base_url"`
			Endpoint string   `json:"endpoint"`
			Model    string   `json:"model"`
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
			if isFetchAlias {
				switch q.Action {
				case "", "custom_provider_fetch_models", "fetch_models", "models":
					q.Action = "custom_provider_fetch_models"
				default:
					writeJSONError(w, 400, "invalid_action", "不支持的 action：该接口仅支持 custom_provider_fetch_models")
					return
				}
			} else {
				switch q.Action {
				case "save", "delete", "test", "models", "custom_provider_fetch_models":
				default:
					http.Error(w, "invalid action", 400)
					return
				}
			}
		} else if r.Method != "GET" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		} else {
			if isFetchAlias {
				w.Header().Set("Allow", "POST")
				http.Error(w, "method not allowed", 405)
				return
			}
		}
		q.ID = firstNonEmpty(q.ID, q.PresetID)
		if q.Action == "custom_provider_fetch_models" {
			s.handleCustomProviderFetchModels(w, r, q.ID, firstNonEmpty(q.Provider, q.Preset), firstNonEmpty(q.Key, q.APIKey), firstNonEmpty(q.BaseURL, q.Endpoint))
			return
		}
		s.mu.Lock()
		all, e := s.readLocked()
		if e != nil {
			rec := s.recoveryStatus()
			s.mu.Unlock()
			presetRecoveryFail(w, "preset storage unavailable", rec)
			return
		}
		if r.Method == "GET" {
			s.mu.Unlock()
			emitChat(w, map[string]any{"presets": presetViews(all)})
			return
		}
		p, ok := vendorPresetByID(q.ID)
		if !ok {
			s.mu.Unlock()
			http.Error(w, "unknown provider preset", 400)
			return
		}
		switch q.Action {
		case "delete":
			delete(all, p.ID)
			if e := s.storeLocked(all); e != nil {
				s.mu.Unlock()
				http.Error(w, "could not save presets", 500)
				return
			}
			s.mu.Unlock()
			if s.onChange != nil {
				s.onChange()
			}
			emitChat(w, map[string]any{"ok": true, "presets": presetViews(all)})
		case "save":
			cfg := all[p.ID]
			key := strings.TrimSpace(firstNonEmpty(q.Key, q.APIKey))
			if q.Model == "" && len(q.Models) > 0 {
				q.Model = q.Models[0]
			}
			if key != "" {
				cfg.Key = key
			}
			if m := strings.TrimSpace(q.Model); m != "" {
				cfg.Model = m
			}
			if !validPresetConfig(cfg) || cfg.Key == "" {
				s.mu.Unlock()
				http.Error(w, "api key required", 400)
				return
			}
			all[p.ID] = cfg
			if e := s.storeLocked(all); e != nil {
				s.mu.Unlock()
				http.Error(w, "could not protect or save presets", 503)
				return
			}
			s.mu.Unlock()
			if s.onChange != nil {
				s.onChange()
			}
			emitChat(w, map[string]any{"ok": true, "preset": presetViews(all)[presetIndex(p.ID)]})
		case "test", "models":
			cfg := all[p.ID]
			key := strings.TrimSpace(q.Key)
			if key == "" {
				key = cfg.Key
			}
			if key == "" {
				s.mu.Unlock()
				http.Error(w, "api key required", 400)
				return
			}
			modelID := strings.TrimSpace(q.Model)
			if modelID == "" {
				modelID = cfg.Model
			}
			if q.Action == "models" {
				modelID = "list-only"
			}
			if modelID == "" {
				s.mu.Unlock()
				http.Error(w, "model required", 400)
				return
			}
			s.mu.Unlock()
			model, e := s.configure(s.endpointFor(p), key, modelID)
			if e != nil {
				http.Error(w, "invalid configuration", 400)
				return
			}
			if q.Action == "models" {
				fetchKey := strings.TrimSpace(key)
				fc := s.fetchClient
				if fc == nil && model != nil {
					fc = model.client
				}
				ids, fe := fetchModelListDetailed(r.Context(), fc, model.endpoint, fetchKey, p.ID)
				if fe != nil {
					writeModelFetchError(w, p.ID, fe, map[string]any{"preset": p.ID, "provider_name": p.Name})
					return
				}
				writeModelFetchSuccess(w, p.ID, p.Name, ids, nil)
				return
			}
			if _, e := model.reply(r.Context(), []chatMessage{{"user", "Reply only OK."}}); e != nil {
				http.Error(w, "model connection test failed", 502)
				return
			}
			emitChat(w, map[string]any{"ok": true, "preset": p.ID, "model": modelID})
		}
	})
}

func presetIndex(id string) int {
	for i, p := range vendorPresetList {
		if p.ID == id {
			return i
		}
	}
	return 0
}

// presetModelList requests the real model catalog for a saved preset.
func (s *presetStore) listModels(ctx context.Context, id string) ([]string, error) {
	model, e := s.modelFor(id, "list-only")
	if e != nil {
		return nil, e
	}
	return model.listModels(ctx)
}
