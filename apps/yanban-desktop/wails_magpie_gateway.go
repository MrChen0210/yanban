package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Magpie gateway discovery: reads the real model catalogue from a running
// Magpie gateway (GET {base}/models) with zero extra settings. Candidate
// bases start with the default loopback gateway and any loopback `addr`
// recorded in a local Magpie gateway.json, mirroring crates/yanban-core/src/magpie.rs.
type magpieCandidate struct {
	Label string
	Base  string
}

type magpieModel struct {
	ID                      string            `json:"id"`
	Name                    string            `json:"name"`
	OwnedBy                 string            `json:"owned_by,omitempty"`
	Reasoning               bool              `json:"reasoning,omitempty"`
	ReasoningLevels         []string          `json:"reasoning_levels,omitempty"`
	DefaultReasoningLevel   string            `json:"default_reasoning_level,omitempty"`
	ReasoningDescriptions   map[string]string `json:"reasoning_descriptions,omitempty"`
	ContextWindow           int64             `json:"context_window,omitempty"`
	MaxInputTokens          int64             `json:"max_input_tokens,omitempty"`
	SupportedContextWindows []int64           `json:"supported_context_windows,omitempty"`
	// Codex Fast 加速：上游 /v1/models 自带的 service_tiers（如 priority=Fast 2x）与附加速度档原样透传。
	ServiceTiers         []serviceTierMeta `json:"service_tiers,omitempty"`
	AdditionalSpeedTiers []string          `json:"additional_speed_tiers,omitempty"`
}

type magpieStatus struct {
	Available  bool          `json:"available"`
	BaseURL    string        `json:"base_url,omitempty"`
	Models     []magpieModel `json:"models"`
	Accounts   []string      `json:"accounts,omitempty"`
	Attempted  int           `json:"attempted"`
	ProbedAtMS int64         `json:"probed_at_ms,omitempty"`
	Error      string        `json:"error,omitempty"`
}

type magpieGateway struct {
	mu         sync.Mutex
	candidates func() []magpieCandidate
	client     *http.Client
	ttl        time.Duration
	now        func() time.Time
	key        func() string

	baseURL  string
	models   []magpieModel
	accounts []string
	probedAt time.Time
	lastErr  string
}

func newMagpieGateway() *magpieGateway {
	return &magpieGateway{
		candidates: candidateMagpieBases,
		ttl:        30 * time.Second,
		now:        time.Now,
		key:        func() string { return strings.TrimSpace(os.Getenv("MAGPIE_API_KEY")) },
	}
}

// candidateMagpieBases never performs network I/O; it only lists local
// gateway addresses in priority order. Only loopback addresses are accepted
// for the plain-http default; an optional YANBAN_MAGPIE_URL (https or
// loopback http) is appended first when present.
func candidateMagpieBases() []magpieCandidate {
	out := []magpieCandidate{}
	seen := map[string]bool{}
	add := func(label, base string) {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" || seen[base] || !validMagpieBase(base) {
			return
		}
		seen[base] = true
		out = append(out, magpieCandidate{Label: label, Base: base})
	}
	if env := strings.TrimSpace(os.Getenv("YANBAN_MAGPIE_URL")); env != "" {
		add("YANBAN_MAGPIE_URL", env)
	}
	add("默认 127.0.0.1:3425", "http://127.0.0.1:3425/v1")
	type root struct{ dir, label string }
	roots := []root{}
	if home := os.Getenv("MAGPIE_HOME"); home != "" {
		roots = append(roots, root{home, "MAGPIE_HOME"})
	}
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		roots = append(roots, root{filepath.Join(appdata, "magpie"), "%APPDATA%/magpie"})
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		roots = append(roots, root{filepath.Join(local, "Programs", "magpie"), "%LOCALAPPDATA%/Programs/magpie"})
	}
	roots = append(roots, root{"D:/MagpieData/magpie", "D:/MagpieData/magpie"})
	for _, r := range roots {
		for _, rel := range []string{"config/gateway.json", "gateway.json", "config.json"} {
			p := filepath.Join(r.dir, filepath.FromSlash(rel))
			st, e := os.Stat(p)
			if e != nil || !st.Mode().IsRegular() || st.Size() > 16*1024 {
				continue
			}
			b, e := os.ReadFile(p)
			if e != nil {
				continue
			}
			var v struct {
				Addr string `json:"addr"`
			}
			if json.Unmarshal(b, &v) != nil || strings.TrimSpace(v.Addr) == "" {
				continue
			}
			host, port, e := net.SplitHostPort(strings.TrimSpace(v.Addr))
			if e != nil {
				continue
			}
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				continue
			}
			add(r.label+"/"+rel, "http://"+net.JoinHostPort(host, port)+"/v1")
		}
	}
	return out
}

func validMagpieBase(base string) bool {
	u, e := url.Parse(base)
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newMagpieHTTPClient(base string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if u, e := url.Parse(base); e == nil && u.Scheme == "http" {
		tr.Proxy = nil // never send a loopback gateway request through a system proxy
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type magpieEffortWire struct {
	Effort      string `json:"effort"`
	Default     bool   `json:"default"`
	Description string `json:"description"`
}

type magpieModelWire struct {
	ID                       string            `json:"id"`
	Name                     string            `json:"name"`
	DisplayName              string            `json:"display_name"`
	MagpieLabel              string            `json:"magpie_label"`
	OwnedBy                  string            `json:"owned_by"`
	Reasoning                bool              `json:"reasoning"`
	ReasoningLevels          []json.RawMessage `json:"reasoning_levels"`
	SupportedReasoningLevels []json.RawMessage `json:"supported_reasoning_levels"`
	DefaultReasoningLevel    string            `json:"default_reasoning_level"`
	ReasoningDescriptions    map[string]string `json:"reasoning_descriptions"`
	ContextWindow            int64             `json:"context_window"`
	ContextLength            int64             `json:"context_length"`
	MaxInputTokens           int64             `json:"max_input_tokens"`
	SupportedContextWindows  []int64           `json:"supported_context_windows"`
	SupportedContextCamel    []int64           `json:"supportedContextWindows"`
	ContextWindows           []int64           `json:"context_windows"`
	ServiceTiers             []serviceTierMeta `json:"service_tiers"`
	AdditionalSpeedTiers     []string          `json:"additional_speed_tiers"`
}

func parseMagpieModelEffortList(raws []json.RawMessage) (levels []string, defaultID string, descs map[string]string) {
	descs = map[string]string{}
	for _, raw := range raws {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if strings.TrimSpace(s) != "" {
				levels = append(levels, strings.TrimSpace(s))
			}
			continue
		}
		var obj magpieEffortWire
		if json.Unmarshal(raw, &obj) == nil && strings.TrimSpace(obj.Effort) != "" {
			levels = append(levels, strings.TrimSpace(obj.Effort))
			if obj.Default {
				defaultID = strings.TrimSpace(obj.Effort)
			}
			if strings.TrimSpace(obj.Description) != "" {
				descs[strings.TrimSpace(obj.Effort)] = strings.TrimSpace(obj.Description)
			}
		}
	}
	if len(descs) == 0 {
		descs = nil
	}
	return levels, defaultID, descs
}

func parseMagpieModels(b []byte) ([]magpieModel, error) {
	rows := []magpieModelWire{}
	trimmed := strings.TrimSpace(string(b))
	if strings.HasPrefix(trimmed, "[") {
		if json.Unmarshal(b, &rows) != nil {
			return nil, errors.New("invalid model catalog")
		}
	} else {
		var envelope struct {
			Data   []json.RawMessage `json:"data"`
			Models []json.RawMessage `json:"models"`
		}
		if json.Unmarshal(b, &envelope) != nil {
			return nil, errors.New("invalid model catalog")
		}
		items := envelope.Data
		if items == nil {
			items = envelope.Models
		}
		for _, raw := range items {
			var id string
			if json.Unmarshal(raw, &id) == nil {
				rows = append(rows, magpieModelWire{ID: id})
				continue
			}
			var row magpieModelWire
			if json.Unmarshal(raw, &row) == nil {
				rows = append(rows, row)
			}
		}
	}
	out := []magpieModel{}
	seen := map[string]bool{}
	for _, row := range rows {
		id := strings.TrimSpace(row.ID)
		if id == "" || len(id) > 200 || strings.ContainsAny(id, "\r\n") || seen[id] {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = strings.TrimSpace(row.DisplayName)
		}
		if name == "" {
			name = strings.TrimSpace(row.MagpieLabel)
		}
		if name == "" {
			name = id
		}
		lv1, def1, desc1 := parseMagpieModelEffortList(row.ReasoningLevels)
		lv2, def2, desc2 := parseMagpieModelEffortList(row.SupportedReasoningLevels)
		levels := append([]string{}, lv1...)
		levels = append(levels, lv2...)
		defaultID := row.DefaultReasoningLevel
		if defaultID == "" {
			defaultID = def1
		}
		if defaultID == "" {
			defaultID = def2
		}
		descs := map[string]string{}
		for k, v := range row.ReasoningDescriptions {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				descs[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		for k, v := range desc1 {
			descs[k] = v
		}
		for k, v := range desc2 {
			descs[k] = v
		}
		if len(descs) == 0 {
			descs = nil
		}
		ctxWin := row.ContextWindow
		if ctxWin <= 0 {
			ctxWin = row.ContextLength
		}
		maxInput := row.MaxInputTokens
		if ctxWin <= 0 {
			ctxWin = maxInput
		}
		if maxInput <= 0 {
			maxInput = ctxWin
		}
		tiersRaw := row.SupportedContextWindows
		if len(tiersRaw) == 0 {
			tiersRaw = row.SupportedContextCamel
		}
		if len(tiersRaw) == 0 {
			tiersRaw = row.ContextWindows
		}
		out = append(out, magpieModel{
			ID: id, Name: name, OwnedBy: strings.TrimSpace(row.OwnedBy),
			Reasoning: row.Reasoning, ReasoningLevels: levels, DefaultReasoningLevel: defaultID,
			ReasoningDescriptions: descs,
			ContextWindow:         ctxWin, MaxInputTokens: maxInput,
			SupportedContextWindows: normalizeSupportedContextWindows(tiersRaw),
			ServiceTiers:            normalizeServiceTierMetas(row.ServiceTiers),
			AdditionalSpeedTiers:    normalizeStringList(row.AdditionalSpeedTiers),
		})
		if len(out) >= 64 {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func magpieGet(ctx context.Context, base, path, key string) ([]byte, int, error) {
	u := strings.TrimRight(base, "/") + path
	req, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, 0, e
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, e := newMagpieHTTPClient(base).Do(req)
	if e != nil {
		return nil, 0, errors.New("gateway unreachable")
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if e != nil || len(b) > 1<<20 {
		return nil, resp.StatusCode, errors.New("gateway response too large")
	}
	return b, resp.StatusCode, nil
}

func (g *magpieGateway) probe(ctx context.Context) magpieStatus {
	cands := g.candidates()
	st := magpieStatus{Available: false, Models: []magpieModel{}, Attempted: len(cands)}
	var lastErr string
	for _, cand := range cands {
		if ctx.Err() != nil {
			break
		}
		key := ""
		if g.key != nil {
			key = g.key()
		}
		b, code, e := magpieGet(ctx, cand.Base, "/models", key)
		if e != nil || code != http.StatusOK {
			if code == http.StatusUnauthorized || code == http.StatusForbidden {
				lastErr = "Magpie 拒绝了访问（HTTP " + itoa(code) + "）"
			}
			continue
		}
		models, e := parseMagpieModels(b)
		if e != nil || len(models) == 0 {
			continue
		}
		st.Available = true
		st.BaseURL = cand.Base
		st.Models = models
		st.ProbedAtMS = g.now().UnixMilli()
		if ab, acode, ae := magpieGet(ctx, cand.Base, "/magpie/accounts", key); ae == nil && acode == http.StatusOK {
			var env struct {
				Accounts []json.RawMessage `json:"accounts"`
				Data     []json.RawMessage `json:"data"`
			}
			var list []json.RawMessage
			if json.Unmarshal(ab, &env) == nil && env.Accounts != nil {
				list = env.Accounts
			} else if env.Data != nil {
				list = env.Data
			} else {
				_ = json.Unmarshal(ab, &list)
			}
			for _, raw := range list {
				var s string
				if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
					st.Accounts = append(st.Accounts, strings.TrimSpace(s))
					continue
				}
				var row struct {
					Email        string `json:"email"`
					Name         string `json:"name"`
					ID           string `json:"id"`
					Label        string `json:"label"`
					User         string `json:"user"`
					ProviderName string `json:"providerName"`
					Provider     string `json:"provider"`
				}
				if json.Unmarshal(raw, &row) == nil {
					label := row.Email
					if label == "" {
						label = row.Name
					}
					if label == "" {
						label = row.User
					}
					if label == "" {
						label = row.Label
					}
					if label == "" {
						label = row.ID
					}
					provider := row.ProviderName
					if provider == "" {
						provider = row.Provider
					}
					if provider != "" && label != "" && !strings.EqualFold(provider, label) {
						label = provider + " · " + label
					}
					if label != "" {
						st.Accounts = append(st.Accounts, label)
					}
				}
				if len(st.Accounts) >= 32 {
					break
				}
			}
		}
		g.mu.Lock()
		g.baseURL, g.models, g.accounts, g.probedAt, g.lastErr = st.BaseURL, st.Models, st.Accounts, g.now(), ""
		g.mu.Unlock()
		return st
	}
	if lastErr == "" {
		lastErr = "未检测到可用的 Magpie 网关（已尝试 " + itoa(len(cands)) + " 个地址）"
	}
	g.mu.Lock()
	g.baseURL, g.models, g.accounts, g.probedAt, g.lastErr = "", []magpieModel{}, nil, g.now(), lastErr
	g.mu.Unlock()
	st.Error = lastErr
	return st
}

func (g *magpieGateway) status(ctx context.Context, refresh bool) magpieStatus {
	g.mu.Lock()
	fresh := g.ttl > 0 && !g.probedAt.IsZero() && g.now().Sub(g.probedAt) < g.ttl
	if fresh && !refresh {
		st := magpieStatus{Available: g.baseURL != "", BaseURL: g.baseURL, Models: append([]magpieModel{}, g.models...),
			Accounts: append([]string{}, g.accounts...), ProbedAtMS: g.probedAt.UnixMilli(), Error: g.lastErr}
		g.mu.Unlock()
		if st.Models == nil {
			st.Models = []magpieModel{}
		}
		return st
	}
	g.mu.Unlock()
	return g.probe(ctx)
}

// resolve builds a chat model for "magpie:<model-id>" using the live/probed gateway.
func (g *magpieGateway) resolve(ctx context.Context, modelID string) (chatModel, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" || len(modelID) > 200 {
		return nil, errors.New("invalid magpie model")
	}
	st := g.status(ctx, false)
	if !st.Available || st.BaseURL == "" {
		return nil, errors.New("magpie gateway unavailable")
	}
	key := ""
	if g.key != nil {
		key = g.key()
	}
	var caps *effortProfile
	var tiers []serviceTierMeta
	for _, mm := range st.Models {
		if mm.ID == modelID {
			p := magpieEffortProfile(mm)
			caps = &p
			tiers = mm.ServiceTiers
			break
		}
	}
	return &compatibleModel{
		endpoint:      strings.TrimRight(st.BaseURL, "/") + "/chat/completions",
		key:           key,
		name:          modelID,
		client:        newMagpieHTTPClient(st.BaseURL),
		effortProfile: "magpie",
		effortCaps:    caps,
		serviceTiers:  tiers,
	}, nil
}

// 单次探测不复用持久化密钥，也不影响默认网关缓存。
func explicitMagpieProbe(endpoint, key string) (*magpieGateway, error) {
	base := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if !validMagpieBase(base) {
		return nil, errors.New("invalid endpoint")
	}
	if u, _ := url.Parse(base); u.Path == "" {
		base += "/v1"
	}
	probe := newMagpieGateway()
	probe.key = func() string { return key }
	probe.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: base}} }
	return probe, nil
}
func (g *magpieGateway) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/magpie" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method == "GET" {
			emitChat(w, g.status(r.Context(), false))
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		var q struct {
			Action   string `json:"action"`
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
		case "status", "probe", "catalog", "models":
			if q.Endpoint != "" || q.Key != "" {
				probe, err := explicitMagpieProbe(q.Endpoint, q.Key)
				if err != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(400)
					emitChat(w, magpieStatus{Models: []magpieModel{}, Error: err.Error()})
					return
				}
				emitChat(w, probe.probe(r.Context()))
				return
			}
			emitChat(w, g.status(r.Context(), true))
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}
