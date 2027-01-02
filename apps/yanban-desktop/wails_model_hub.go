package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// modelHub is the "desktop core" model registry for the Go backend.
// It reports only real, currently usable model sources:
//   - the legacy single OpenAI-compatible provider ("compatible")
//   - saved vendor presets with a real model selected ("preset:<id>:<model>")
//   - a reachable Magpie gateway catalog ("magpie:<model>")
//   - installed + logged-in CLIs with a real probed model ("cli:<id>:<model>")
//
// Anything not installed / not configured / unreachable is omitted instead of
// being shown as enabled, and no static fake model list exists.
type modelHub struct {
	legacy  *providerSettings
	presets *presetStore
	magpie  *magpieGateway
	cli     *cliManager

	mu        sync.Mutex
	liveCache map[string]liveModelList

	// Magpie 额度卡账号缓存：用于识别 Magpie 模型与本机已登录 CLI 是否同一账号来源。
	acctMu    sync.Mutex
	acctBase  string
	acctKey   string
	acctAt    time.Time
	acctCards map[string][]string
}

type liveModelList struct {
	models []string
	metas  []providerModelMeta
	at     time.Time
	err    string
}

type catalogModel struct {
	ID           string `json:"id"`
	Model        string `json:"model"`
	ModelID      string `json:"model_id"`
	Name         string `json:"name"`
	DisplayName  string `json:"display_name"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Source       string `json:"source"`
	// Protocol 是该模型保存时所选五协议（旧配置默认 openai_chat），
	// 聊天按它分发（非 OpenAI 走 cpChat）。
	Protocol      string `json:"protocol,omitempty"`
	ProtocolLabel string `json:"protocol_label,omitempty"`
	// BATCH16: 思考等级真实档位与来源（前端读取 efforts；thinking_levels 为旧字段别名）。
	Efforts         []modelEffort `json:"efforts"`
	ThinkingLevels  []modelEffort `json:"thinking_levels"`
	EffortsSource   string        `json:"efforts_source"`
	DefaultEffort   string        `json:"default_effort"`
	EffortSupported bool          `json:"effort_supported"`
	EffortParameter string        `json:"effort_parameter,omitempty"`
	EffortNote      string        `json:"effort_note,omitempty"`
	// Codex Fast 加速：service_tiers（Fast 档元数据）、additional_speed_tiers 与 Magpie 原始归属。
	ServiceTiers         []serviceTierMeta `json:"service_tiers,omitempty"`
	AdditionalSpeedTiers []string          `json:"additional_speed_tiers,omitempty"`
	OwnedBy              string            `json:"owned_by,omitempty"`
	// 上下文窗口（token）：物理上限/输入上限与可选档位（有效 2 或 3 档）。
	ContextWindow           int64   `json:"context_window,omitempty"`
	MaxInputTokens          int64   `json:"max_input_tokens,omitempty"`
	SupportedContextWindows []int64 `json:"supported_context_windows,omitempty"`
}

func normalizeSupportedContextWindows(in []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, v := range in {
		if v < 4096 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) == 2 || len(out) == 3 {
		return out
	}
	return nil
}

// modelContextMeta returns the model's physical context cap and optional
// supported context tiers from the live catalog (0/empty when unknown).
func (h *modelHub) modelContextMeta(ctx context.Context, modelID string) (int64, []int64) {
	if h == nil || strings.TrimSpace(modelID) == "" {
		return 0, nil
	}
	cat := h.catalog(ctx, false)
	for _, m := range cat.Models {
		if m.ID != modelID {
			continue
		}
		cap := m.ContextWindow
		if cap <= 0 {
			cap = m.MaxInputTokens
		}
		return cap, append([]int64{}, m.SupportedContextWindows...)
	}
	return 0, nil
}

func fillCatalogEffort(cm *catalogModel, p effortProfile) {
	if cm == nil {
		return
	}
	cm.Efforts = append([]modelEffort{}, p.Efforts...)
	cm.ThinkingLevels = append([]modelEffort{}, p.Efforts...)
	cm.ModelID = cm.Model
	cm.DisplayName = cm.Name
	cm.EffortsSource = p.Source
	cm.DefaultEffort = p.DefaultEffort
	cm.EffortSupported = p.Supported
	cm.EffortParameter = p.Parameter
	cm.EffortNote = p.Note
}

type catalogProvider struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Source     string   `json:"source"`
	Configured bool     `json:"configured"`
	Available  bool     `json:"available"`
	Login      string   `json:"login,omitempty"`
	Models     []string `json:"models"`
	Error      string   `json:"error,omitempty"`
}

type modelCatalog struct {
	Models        []catalogModel    `json:"models"`
	Providers     []catalogProvider `json:"providers"`
	GeneratedAtMS int64             `json:"generated_at_ms"`
	// PendingCLI 是仍在后台探测/刷新、尚未进入目录的 CLI；前端据此稍后自动重取一次。
	PendingCLI []string `json:"pending_cli,omitempty"`
}

func newModelHub(legacy *providerSettings, presets *presetStore, magpie *magpieGateway, cli *cliManager) *modelHub {
	return &modelHub{legacy: legacy, presets: presets, magpie: magpie, cli: cli, liveCache: map[string]liveModelList{}}
}

const hubLiveTTL = 60 * time.Second

// invalidate drops cached live model lists so a just-saved preset takes
// effect on the next catalog/chat call.
func (h *modelHub) invalidate() {
	h.mu.Lock()
	h.liveCache = map[string]liveModelList{}
	h.mu.Unlock()
}

func (h *modelHub) liveModels(ctx context.Context, key string, force bool, fetch func() ([]providerModelMeta, error)) ([]providerModelMeta, string) {
	h.mu.Lock()
	cached, ok := h.liveCache[key]
	h.mu.Unlock()
	if !force && ok && time.Since(cached.at) < hubLiveTTL {
		if len(cached.metas) > 0 {
			return cached.metas, cached.err
		}
		// 兼容旧缓存/测试直接注入的 models 字符串列表（无展示名，回退用 ID）。
		out := make([]providerModelMeta, 0, len(cached.models))
		for _, id := range cached.models {
			out = append(out, providerModelMeta{ID: id})
		}
		return out, cached.err
	}
	metas, err := fetch()
	errText := ""
	if err != nil {
		metas = []providerModelMeta{}
		errText = err.Error()
	}
	models := make([]string, 0, len(metas))
	for _, m := range metas {
		models = append(models, m.ID)
	}
	h.mu.Lock()
	h.liveCache[key] = liveModelList{models: models, metas: metas, at: time.Now(), err: errText}
	h.mu.Unlock()
	return metas, errText
}

func (h *modelHub) catalog(ctx context.Context, refresh bool) modelCatalog {
	out := modelCatalog{Models: []catalogModel{}, Providers: []catalogProvider{}, GeneratedAtMS: time.Now().UnixMilli()}
	// CLI 探测结果先取一次：Magpie 去重与后面的 CLI 目录共用同一份，避免重复探测。
	var cliRows []supportedCLI
	if h.cli != nil {
		cliRows = h.cli.list(ctx, refresh)
	}
	cliInfos := localCLIInfos(h.cli, cliRows)
	// 1. legacy compatible provider
	if h.legacy != nil {
		cfg, err := h.legacy.read()
		p := catalogProvider{ID: "compatible", Name: "自定义兼容接口", Source: "compatible", Models: []string{}}
		if err == nil && cfg.Endpoint != "" && cfg.Model != "" {
			p.Configured, p.Available = true, true
			p.Models = []string{cfg.Model}
			protocol, _ := cpParseProtocol(firstNonEmpty(cfg.Protocol, cpOpenAIChat.key()))
			cm := catalogModel{ID: "compatible", Model: cfg.Model, Name: cfg.Model,
				Provider: "compatible", ProviderName: p.Name, Source: "compatible",
				Protocol: protocol.key(), ProtocolLabel: protocol.label()}
			if protocol != cpOpenAIChat {
				fillCatalogEffort(&cm, protocolEffortProfile(protocol, cfg.Model))
			} else {
				fillCatalogEffort(&cm, customEffortProfile())
			}
			out.Models = append(out.Models, cm)
		}
		out.Providers = append(out.Providers, p)
	}
	// 2. vendor presets
	if h.presets != nil {
		h.presets.mu.Lock()
		saved, err := h.presets.readLocked()
		h.presets.mu.Unlock()
		if err != nil {
			out.Providers = append(out.Providers, catalogProvider{ID: "presets", Name: "厂商预设", Source: "preset", Models: []string{}, Error: "preset storage unavailable"})
		} else {
			for _, p := range vendorPresetList {
				cfg := saved[p.ID]
				cp := catalogProvider{ID: "preset:" + p.ID, Name: p.Name, Source: "preset", Models: []string{}}
				if cfg.Key == "" {
					out.Providers = append(out.Providers, cp)
					continue
				}
				cp.Configured = true
				selected := strings.TrimSpace(cfg.Model)
				live, liveErr := h.liveModels(ctx, "preset:"+p.ID, refresh, func() ([]providerModelMeta, error) {
					return h.presets.listModelMetas(ctx, p.ID)
				})
				if liveErr != "" {
					cp.Error = liveErr
				}
				seen := map[string]bool{}
				protocol := presetProtocol(cfg)
				add := func(model, displayName string) {
					if model == "" || seen[model] {
						return
					}
					seen[model] = true
					cp.Models = append(cp.Models, model)
					id := "preset:" + p.ID + ":" + model
					// Name 用于界面展示：优先厂商 /models 返回的全称（如 DeepSeek V4.1 Flash），
					// 没有展示名时回退模型 ID；Model/ModelID 始终是厂商真实模型 ID 供调用与收藏。
					shown := strings.TrimSpace(displayName)
					if shown == "" {
						shown = model
					}
					cm := catalogModel{ID: id, Model: model, Name: shown,
						Provider: "preset:" + p.ID, ProviderName: p.Name, Source: "preset",
						Protocol: protocol.key(), ProtocolLabel: protocol.label()}
					if protocol != cpOpenAIChat {
						fillCatalogEffort(&cm, protocolEffortProfile(protocol, model))
					} else {
						fillCatalogEffort(&cm, vendorEffortProfile(p.ID, model))
					}
					out.Models = append(out.Models, cm)
				}
				// If the real directory endpoint works, list only real returned IDs;
				// otherwise fall back to the explicitly configured/selected model ID.
				for _, m := range live {
					add(m.ID, m.Name)
				}
				if len(live) == 0 && selected != "" {
					add(selected, "")
				}
				if selected != "" {
					found := false
					for _, m := range cp.Models {
						if m == selected {
							found = true
							break
						}
					}
					if !found {
						// Selected model should be selectable even if the directory is long.
						add(selected, "")
					}
				}
				cp.Available = len(cp.Models) > 0
				out.Providers = append(out.Providers, cp)
			}
		}
	}
	// 3. Magpie gateway (zero-config live probe)
	if h.magpie != nil {
		st := h.magpie.status(ctx, refresh)
		cp := catalogProvider{ID: "magpie", Name: "Magpie 网关", Source: "magpie", Models: []string{}, Available: st.Available}
		cp.Configured = st.Available
		if st.Error != "" {
			cp.Error = st.Error
		}
		// Magpie 模型来源与已安装并登录的本机 CLI 同一账号、模型又相同时不再重复展示。
		magpieAccounts := h.magpieAccountsFor(ctx, st, refresh, cliInfos)
		for _, m := range st.Models {
			if cliID := magpieProviderToCLI(m.OwnedBy); cliID != "" {
				if info, ok := cliInfos[cliID]; ok && magpieModelIsDuplicateCLI(m, info, magpieAccounts) {
					continue
				}
			}
			cp.Models = append(cp.Models, m.ID)
			cm := catalogModel{ID: "magpie:" + m.ID, Model: m.ID, Name: m.Name,
				Provider: "magpie", ProviderName: "Magpie 网关", Source: "magpie",
				ContextWindow: m.ContextWindow, MaxInputTokens: m.MaxInputTokens,
				SupportedContextWindows: append([]int64{}, m.SupportedContextWindows...),
				ServiceTiers:            append([]serviceTierMeta{}, m.ServiceTiers...),
				AdditionalSpeedTiers:    append([]string{}, m.AdditionalSpeedTiers...),
				OwnedBy:                 m.OwnedBy}
			if cm.ContextWindow == 0 {
				cm.ContextWindow = cm.MaxInputTokens
			}
			if cm.MaxInputTokens == 0 {
				cm.MaxInputTokens = cm.ContextWindow
			}
			fillCatalogEffort(&cm, magpieEffortProfile(m))
			out.Models = append(out.Models, cm)
		}
		out.Providers = append(out.Providers, cp)
	}
	// 4. local CLIs (real detection + login + models)
	if h.cli != nil {
		for _, row := range cliRows {
			cp := catalogProvider{ID: "cli:" + row.ID, Name: row.Name, Source: "cli", Login: row.Login,
				Configured: row.Detected, Available: row.Usable, Models: []string{}}
			if row.Detail != "" {
				cp.Error = ""
			}
			if row.Usable {
				for _, m := range row.Models {
					cp.Models = append(cp.Models, m.ID)
					cm := catalogModel{ID: "cli:" + row.ID + ":" + m.ID, Model: m.ID, Name: m.Name,
						Provider: "cli:" + row.ID, ProviderName: row.Name, Source: "cli",
						ServiceTiers:         append([]serviceTierMeta{}, m.ServiceTiers...),
						AdditionalSpeedTiers: append([]string{}, m.AdditionalSpeedTiers...)}
					if len(m.Efforts) > 0 {
						// Antigravity 合并后的基础模型：档位是它真实存在的变体后缀。
						fillCatalogEffort(&cm, antigravityModelEffortProfile(m.Efforts, m.DefaultEffort))
					} else {
						fillCatalogEffort(&cm, cliEffortProfile(row.ID, m.ID))
					}
					out.Models = append(out.Models, cm)
				}
			}
			out.Providers = append(out.Providers, cp)
		}
	}
	// 5. CLI 状态/模型仍在后台刷新（过期项或冷启动慢 CLI）：告知前端稍后自动重取。
	if h.cli != nil {
		if pending := h.cli.pendingIDs(); len(pending) > 0 {
			out.PendingCLI = pending
		}
	}
	return out
}

// resolveDelegationModel 按派发子任务带入的执行策略解析模型：CLI 模型使用指定工作目录，
// 权限为「全部允许」且工作目录有效时允许在工作目录内写（codex workspace-write 沙箱）；
// 其余模型走默认解析，不受影响。
func (h *modelHub) resolveDelegationModel(ctx context.Context, id, workdir, permission string) (chatModel, error) {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "cli:") && h.cli != nil {
		rest := strings.TrimPrefix(id, "cli:")
		cid, model, ok := strings.Cut(rest, ":")
		if !ok || cid == "" || model == "" {
			return nil, errors.New("invalid cli model")
		}
		return h.cli.resolveModelScoped(ctx, cid, model, workdir, permission)
	}
	return h.resolveModel(ctx, id)
}

func (h *modelHub) resolveModel(ctx context.Context, id string) (chatModel, error) {
	id = strings.TrimSpace(id)
	switch {
	case id == "compatible":
		if h.legacy == nil {
			return nil, errors.New("provider not configured")
		}
		m := h.legacy.model()
		if m == nil {
			return nil, errors.New("provider not configured")
		}
		return m, nil
	case strings.HasPrefix(id, "preset:"):
		rest := strings.TrimPrefix(id, "preset:")
		pid, model, _ := strings.Cut(rest, ":")
		if h.presets == nil {
			return nil, errors.New("presets unavailable")
		}
		m, e := h.presets.modelFor(pid, model)
		if e != nil {
			return nil, e
		}
		return m, nil
	case strings.HasPrefix(id, "magpie:"):
		if h.magpie == nil {
			return nil, errors.New("magpie unavailable")
		}
		return h.magpie.resolve(ctx, strings.TrimPrefix(id, "magpie:"))
	case strings.HasPrefix(id, "cli:"):
		if h.cli == nil {
			return nil, errors.New("cli unavailable")
		}
		rest := strings.TrimPrefix(id, "cli:")
		cid, model, ok := strings.Cut(rest, ":")
		if !ok || cid == "" || model == "" {
			return nil, errors.New("invalid cli model")
		}
		return h.cli.resolveModel(ctx, cid, model)
	}
	return nil, errors.New("unknown model")
}

func (h *modelHub) modelIDs(ctx context.Context) []string {
	cat := h.catalog(ctx, false)
	ids := make([]string, 0, len(cat.Models))
	for _, m := range cat.Models {
		ids = append(ids, m.ID)
	}
	return ids
}

func (h *modelHub) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/migration/models", "/migration/model-registry":
		case "/migration/core/status":
			if r.Method != "GET" {
				w.Header().Set("Allow", "GET")
				http.Error(w, "method not allowed", 405)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			cat := h.catalog(r.Context(), false)
			presets, clis, magpieOK := 0, 0, false
			for _, p := range cat.Providers {
				if p.Source == "preset" && p.Configured {
					presets++
				}
				if p.Source == "cli" && p.Available {
					clis++
				}
				if p.Source == "magpie" && p.Available {
					magpieOK = true
				}
			}
			emitChat(w, map[string]any{
				"connected": true, "name": "yanban-core-go", "version": currentVersion(),
				"capabilities": []string{"chat", "chat.stream", "models", "provider-presets", "magpie", "cli", "memory", "usage", "mini"},
				"summary": map[string]any{
					"models": len(cat.Models), "presets_configured": presets,
					"cli_usable": clis, "magpie_available": magpieOK,
				},
				"generated_at_ms": time.Now().UnixMilli(),
			})
			return
		default:
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		refresh := r.URL.Query().Get("refresh") == "1"
		endpoint, key := r.URL.Query().Get("endpoint"), r.URL.Query().Get("key")
		if r.Method == "POST" {
			var q struct {
				Action   string `json:"action"`
				Refresh  bool   `json:"refresh"`
				Endpoint string `json:"endpoint"`
				Key      string `json:"key"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			d.DisallowUnknownFields()
			if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
			switch q.Action {
			case "list", "models", "":
			case "refresh", "probe":
				refresh = true
			default:
				http.Error(w, "unknown action", 400)
				return
			}
			refresh = refresh || q.Refresh
			endpoint, key = q.Endpoint, q.Key
		} else if r.Method != "GET" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if endpoint != "" || key != "" {
			probe, err := explicitMagpieProbe(endpoint, key)
			if err != nil {
				writeJSONError(w, 400, "invalid_endpoint", err.Error())
				return
			}
			emitChat(w, newModelHub(h.legacy, h.presets, probe, h.cli).catalog(r.Context(), true))
			return
		}
		emitChat(w, h.catalog(r.Context(), refresh))
	})
}
