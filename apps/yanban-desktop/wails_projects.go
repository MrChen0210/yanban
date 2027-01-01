package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type projectWindow struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Goal            string   `json:"goal,omitempty"`
	GroupEnabled    bool     `json:"groupEnabled"`
	BotIDs          []string `json:"botIds"`
	CreatedAt       int64    `json:"createdAt,omitempty"`
	IsMain          bool     `json:"isMain,omitempty"`
	ExplicitMembers bool     `json:"explicitMembers,omitempty"`
	AutoSync        bool     `json:"autoSync,omitempty"`
	// 窗口级共享连接器键列表（合法枚举见 normalizeWindowConnectors）；显式 [] 必须原样保留。
	Connectors []string `json:"connectors"`

	// groupEnabledSet 区分 JSON 显式 false 与字段缺省，仅用于旧 rooms 兼容迁移。
	groupEnabledSet bool
}

func (w *projectWindow) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID              string    `json:"id"`
		Name            string    `json:"name"`
		Goal            string    `json:"goal"`
		GroupEnabled    *bool     `json:"groupEnabled"`
		BotIDs          *[]string `json:"botIds"`
		CreatedAt       int64     `json:"createdAt"`
		IsMain          bool      `json:"isMain"`
		ExplicitMembers bool      `json:"explicitMembers"`
		AutoSync        bool      `json:"autoSync"`
		Connectors      *[]string `json:"connectors"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return err
	}
	w.ID, w.Name, w.Goal = raw.ID, raw.Name, raw.Goal
	if raw.GroupEnabled != nil {
		w.GroupEnabled, w.groupEnabledSet = *raw.GroupEnabled, true
	}
	if raw.BotIDs != nil {
		w.BotIDs = append([]string{}, (*raw.BotIDs)...)
	} else {
		w.BotIDs = nil
	}
	if raw.Connectors != nil {
		w.Connectors = append([]string{}, (*raw.Connectors)...)
	} else {
		w.Connectors = []string{}
	}
	w.CreatedAt, w.IsMain, w.ExplicitMembers, w.AutoSync = raw.CreatedAt, raw.IsMain, raw.ExplicitMembers, raw.AutoSync
	return nil
}

type projectWindowTombstone struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	DeletedAt int64  `json:"deletedAt"`
}

type projectMessage struct {
	ID            string   `json:"id"`
	From          string   `json:"from,omitempty"`
	Text          string   `json:"text"`
	WindowID      string   `json:"windowId,omitempty"`
	WindowIDSnake string   `json:"window_id,omitempty"`
	RoomID        string   `json:"roomId,omitempty"`
	TS            int64    `json:"ts,omitempty"`
	BotName       string   `json:"botName,omitempty"`
	Role          string   `json:"role,omitempty"`
	ModelUsed     string   `json:"modelUsed,omitempty"`
	EffortUsed    string   `json:"effortUsed,omitempty"`
	ToNames       []string `json:"toNames,omitempty"`
	System        bool     `json:"system,omitempty"`
	Error         bool     `json:"error,omitempty"`
}

type project struct {
	ID           string                   `json:"id"`
	Name         string                   `json:"name"`
	Description  string                   `json:"description"`
	Instructions string                   `json:"instructions"`
	Created      int64                    `json:"created_at_ms"`
	Updated      int64                    `json:"updated_at_ms"`
	TaskCount    int                      `json:"task_count"`
	RootPath     string                   `json:"rootPath,omitempty"`
	RootPathRaw  string                   `json:"root_path,omitempty"`
	FolderPath   string                   `json:"folderPath,omitempty"`
	Windows      []projectWindow          `json:"windows,omitempty"`
	Tombstones   []projectWindowTombstone `json:"tombstones,omitempty"`
	Bots         []map[string]any         `json:"bots,omitempty"`
}
type projects struct {
	bots *projectBots
	path string
	mu   sync.Mutex
}
type projectRequest struct {
	botRequest
	Action       string                   `json:"action"`
	ID           string                   `json:"id"`
	Name         string                   `json:"name"`
	Description  string                   `json:"description"`
	Instructions string                   `json:"instructions"`
	RootPath     string                   `json:"rootPath"`
	RootPathRaw  string                   `json:"root_path"`
	FolderPath   string                   `json:"folderPath"`
	Windows      []projectWindow          `json:"windows"`
	Rooms        []projectWindow          `json:"rooms"`
	Tombstones   []projectWindowTombstone `json:"tombstones"`
	Bots         []map[string]any         `json:"bots"`
	Messages     []projectMessage         `json:"messages"`
	WindowID     string                   `json:"window_id"`
	Path         string                   `json:"path"`
}

func projectNameValid(s string) bool {
	return strings.TrimSpace(s) == s && s != "" && utf8.RuneCountInString(s) <= 80 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func projectTextValid(d, i string) bool {
	return utf8.RuneCountInString(d) <= 1024 && len(i) <= 256*1024
}

func projectShortID(prefix string) string {
	var raw [4]byte
	if _, e := rand.Read(raw[:]); e == nil {
		return prefix + "-" + hex.EncodeToString(raw[:])
	}
	return prefix + "-" + time.Now().Format("150405.000")
}

func projectRootFromRequest(q projectRequest) string {
	for _, v := range []string{q.RootPath, q.RootPathRaw, q.FolderPath} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func syncProjectRootAliases(p *project) {
	root := strings.TrimSpace(p.RootPath)
	if root == "" {
		root = strings.TrimSpace(p.RootPathRaw)
	}
	if root == "" {
		root = strings.TrimSpace(p.FolderPath)
	}
	p.RootPath, p.RootPathRaw, p.FolderPath = root, root, root
}

func projectBotShortModel(model string) string {
	if i := strings.LastIndex(model, ":"); i >= 0 && i+1 < len(model) {
		return model[i+1:]
	}
	if i := strings.LastIndex(model, "/"); i >= 0 && i+1 < len(model) {
		return model[i+1:]
	}
	return model
}

// projectBotModelID resolves a chat model identifier from either an explicit
// model id ("model") or providerKey + modelName.
func projectBotModelID(model, providerKey, modelName string) string {
	model = strings.TrimSpace(model)
	if model != "" {
		return model
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return ""
	}
	pk := strings.TrimSpace(providerKey)
	lpk := strings.ToLower(pk)
	switch {
	case lpk == "" || lpk == "compatible":
		return "compatible"
	case lpk == "magpie" || strings.HasPrefix(lpk, "magpie:"):
		return "magpie:" + modelName
	case lpk == "codex" || lpk == "codex-cli":
		return "cli:codex:" + modelName
	case lpk == "claude" || lpk == "claude-code":
		return "cli:claude:" + modelName
	case lpk == "antigravity" || lpk == "antigravity-cli":
		return "cli:antigravity:" + modelName
	case strings.HasPrefix(lpk, "preset:"):
		return pk + ":" + modelName
	case strings.HasPrefix(lpk, "cli:"):
		return pk + ":" + modelName
	case lpk == "openai" || lpk == "anthropic":
		return "preset:" + lpk + ":" + modelName
	case lpk == "gemini":
		return "preset:gemini:" + modelName
	case lpk == "deepseek" || lpk == "kimi" || lpk == "zhipu" || lpk == "dashscope" || lpk == "volcengine" || lpk == "minimax" || lpk == "openrouter":
		return "preset:" + lpk + ":" + modelName
	case lpk == "qwen":
		return "preset:dashscope:" + modelName
	case lpk == "doubao":
		return "preset:volcengine:" + modelName
	}
	return "compatible"
}

func projectMapString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func normalizeProjectBots(raw []map[string]any, now int64) []map[string]any {
	out := make([]map[string]any, 0, len(raw))
	seen := map[string]bool{}
	for _, src := range raw {
		if src == nil {
			continue
		}
		m := make(map[string]any, len(src)+4)
		for k, v := range src {
			m[k] = v
		}
		id := projectMapString(m, "id", "bot_id")
		if id == "" {
			id = projectShortID("bot")
		}
		for seen[id] {
			id = projectShortID("bot")
		}
		seen[id] = true
		m["id"], m["bot_id"] = id, id
		name := projectMapString(m, "name", "role")
		role := projectMapString(m, "role", "name")
		if name == "" && role != "" {
			name = role
		}
		if role == "" && name != "" {
			role = name
		}
		if name == "" {
			name, role = "助理", "助理"
		}
		m["name"], m["role"] = name, role
		model := projectMapString(m, "model")
		providerKey := projectMapString(m, "providerKey", "provider_key")
		modelName := projectMapString(m, "modelName", "model_name")
		if model == "" {
			model = projectBotModelID("", providerKey, modelName)
		}
		if modelName == "" && model != "" {
			modelName = projectBotShortModel(model)
		}
		if providerKey == "" && model != "" {
			switch {
			case model == "compatible":
				providerKey = "compatible"
			case strings.HasPrefix(model, "magpie:"):
				providerKey = "magpie"
			case strings.HasPrefix(model, "preset:"):
				parts := strings.SplitN(strings.TrimPrefix(model, "preset:"), ":", 2)
				if len(parts) > 0 {
					providerKey = "preset:" + parts[0]
				}
			case strings.HasPrefix(model, "cli:"):
				parts := strings.SplitN(strings.TrimPrefix(model, "cli:"), ":", 2)
				if len(parts) > 0 {
					providerKey = parts[0]
				}
			}
		}
		if model != "" {
			m["model"] = model
		}
		if providerKey != "" {
			m["providerKey"] = providerKey
			m["provider_key"] = providerKey
		}
		if modelName != "" {
			m["modelName"] = modelName
			m["model_name"] = modelName
		}
		if effort := projectMapString(m, "effort"); effort != "" {
			m["effort"] = strings.ToLower(effort)
		}
		prompt := projectMapString(m, "prompt", "soul", "instructions")
		soul := projectMapString(m, "soul", "prompt", "instructions")
		if prompt != "" {
			m["prompt"] = prompt
		}
		if soul != "" {
			m["soul"] = soul
		}
		if _, ok := m["status"]; !ok {
			m["status"] = "idle"
		}
		if _, ok := m["permission"]; !ok {
			m["permission"] = "confirm"
		}
		if _, ok := m["createdAt"]; !ok {
			m["createdAt"] = now
		}
		out = append(out, m)
		if len(out) >= 200 {
			break
		}
	}
	return out
}

func projectNormalizeWindowName(s string, idx int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "窗口 " + string(rune('1'+idx%9))
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

func projectDefaultWindows(botIDs []string, now int64) []projectWindow {
	return []projectWindow{{
		ID: "main", Name: "项目主窗口", Goal: "", GroupEnabled: false,
		BotIDs: append([]string{}, botIDs...), Connectors: []string{}, CreatedAt: now, IsMain: true, ExplicitMembers: true,
	}}
}

// 窗口共享连接器合法枚举（与前端 WIN_CONNS / connectors 字段一致）。
var projectWindowConnectorKeys = map[string]bool{
	"github": true, "txdoc": true, "qqmail": true, "cloudbase": true, "rea": true,
}

// normalizeWindowConnectors 去重、过滤合法枚举并剔除非法值；始终返回非 nil 切片。
func normalizeWindowConnectors(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, k := range in {
		k = strings.TrimSpace(k)
		if !projectWindowConnectorKeys[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

func projectNormalizeWindows(raw []projectWindow, botIDs []string, legacy bool, existing []projectWindow, now int64) ([]projectWindow, error) {
	if len(raw) > 100 {
		return nil, errors.New("too many windows")
	}
	validBots := map[string]bool{}
	for _, id := range botIDs {
		validBots[id] = true
	}
	oldCreated := map[string]int64{}
	for _, w := range existing {
		if w.ID != "" && w.CreatedAt > 0 {
			oldCreated[w.ID] = w.CreatedAt
		}
	}
	out := make([]projectWindow, 0, len(raw))
	seen := map[string]bool{}
	for i, w := range raw {
		id := strings.TrimSpace(w.ID)
		if id == "" {
			id = projectShortID("win")
		}
		for seen[id] {
			id = projectShortID("win")
		}
		seen[id] = true
		name := projectNormalizeWindowName(w.Name, i)
		goal := strings.TrimSpace(w.Goal)
		if r := []rune(goal); len(r) > 500 {
			goal = string(r[:500])
		}
		group := w.GroupEnabled
		if legacy && !w.groupEnabledSet && !w.GroupEnabled {
			group = true
		}
		var ids []string
		dedup := map[string]bool{}
		if legacy && (w.BotIDs == nil || (len(w.BotIDs) == 0 && !w.ExplicitMembers)) {
			for _, bid := range botIDs {
				if !dedup[bid] {
					dedup[bid] = true
					ids = append(ids, bid)
				}
			}
		} else if w.BotIDs == nil && !legacy {
			for _, bid := range botIDs {
				if !dedup[bid] {
					dedup[bid] = true
					ids = append(ids, bid)
				}
			}
		} else {
			for _, bid := range w.BotIDs {
				bid = strings.TrimSpace(bid)
				if bid == "" || dedup[bid] || !validBots[bid] {
					continue
				}
				dedup[bid] = true
				ids = append(ids, bid)
			}
		}
		if ids == nil {
			ids = []string{}
		}
		created := w.CreatedAt
		if created <= 0 {
			created = oldCreated[id]
		}
		if created <= 0 {
			created = now
		}
		out = append(out, projectWindow{
			ID: id, Name: name, Goal: goal, GroupEnabled: group, BotIDs: ids,
			Connectors: normalizeWindowConnectors(w.Connectors),
			CreatedAt:  created, IsMain: w.IsMain, ExplicitMembers: true, AutoSync: w.AutoSync,
		})
	}
	if len(out) == 0 {
		return projectDefaultWindows(botIDs, now), nil
	}
	mainIdx := -1
	for i := range out {
		if mainIdx < 0 && out[i].IsMain {
			mainIdx = i
		}
		out[i].IsMain = false
	}
	if mainIdx < 0 {
		mainIdx = 0
	}
	out[mainIdx].IsMain = true
	return out, nil
}

func projectMergeTombstones(existing, incoming []projectWindowTombstone, removedFrom []projectWindow, newWindows []projectWindow, now int64) []projectWindowTombstone {
	byID := map[string]projectWindowTombstone{}
	order := []string{}
	add := func(t projectWindowTombstone) {
		t.ID = strings.TrimSpace(t.ID)
		if t.ID == "" {
			return
		}
		t.Name = strings.TrimSpace(t.Name)
		if r := []rune(t.Name); len(r) > 80 {
			t.Name = string(r[:80])
		}
		if t.DeletedAt <= 0 {
			t.DeletedAt = now
		}
		if _, ok := byID[t.ID]; !ok {
			order = append(order, t.ID)
		}
		byID[t.ID] = t
	}
	for _, t := range existing {
		add(t)
	}
	for _, t := range incoming {
		add(t)
	}
	newSet := map[string]bool{}
	for _, w := range newWindows {
		newSet[w.ID] = true
	}
	for _, w := range removedFrom {
		if !newSet[w.ID] {
			if _, ok := byID[w.ID]; !ok {
				add(projectWindowTombstone{ID: w.ID, Name: w.Name, DeletedAt: now})
			}
		}
	}
	for id := range newSet {
		if t, ok := byID[id]; ok && t.Name == "" {
			delete(byID, id)
		}
	}
	out := make([]projectWindowTombstone, 0, len(order))
	for _, id := range order {
		if t, ok := byID[id]; ok {
			out = append(out, t)
		}
	}
	if len(out) > 200 {
		out = out[len(out)-200:]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (p *projects) messagesPath() string {
	if strings.TrimSpace(p.path) == "" {
		return ""
	}
	return p.path + ".messages.json"
}

func (p *projects) readMessages() (map[string][]projectMessage, error) {
	all := map[string][]projectMessage{}
	path := p.messagesPath()
	if path == "" {
		return all, nil
	}
	f, e := os.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return all, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 32*1024*1024+1))
	if e != nil || len(data) > 32*1024*1024 {
		return nil, errors.New("invalid project message store")
	}
	if err := json.Unmarshal(data, &all); err != nil || all == nil {
		return nil, errors.New("invalid project message store")
	}
	for _, rows := range all {
		if len(rows) > 5000 {
			return nil, errors.New("invalid project message store")
		}
	}
	return all, nil
}

func (p *projects) writeMessages(all map[string][]projectMessage) error {
	raw, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if len(raw) > 32*1024*1024 {
		return errors.New("project message store too large")
	}
	return durableAtomicWrite(p.messagesPath(), raw, 0600)
}

func (p *projects) read() ([]project, error) {
	f, e := os.Open(p.path)
	if errors.Is(e, os.ErrNotExist) {
		return []project{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 32*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []project
	bad := errors.New("invalid project database")
	if len(data) > 32*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 100 {
		return nil, bad
	}
	ids := map[string]bool{}
	for n, v := range all {
		_, err := hex.DecodeString(v.ID)
		if len(v.ID) != 32 || err != nil || ids[v.ID] || !projectNameValid(v.Name) || !projectTextValid(v.Description, v.Instructions) ||
			len(v.Windows) > 100 || len(v.Tombstones) > 200 || len(v.Bots) > 200 || utf8.RuneCountInString(v.RootPath) > 1024 ||
			utf8.RuneCountInString(v.RootPathRaw) > 1024 || utf8.RuneCountInString(v.FolderPath) > 1024 {
			return nil, bad
		}
		for _, other := range all[:n] {
			if strings.EqualFold(other.Name, v.Name) {
				return nil, bad
			}
		}
		ids[v.ID] = true
		syncProjectRootAliases(&all[n])
	}
	return all, nil
}
func (p *projects) write(all []project) error {
	for i := range all {
		syncProjectRootAliases(&all[i])
	}
	raw, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if len(raw) > 32*1024*1024 {
		return errors.New("project database too large")
	}
	return durableAtomicWrite(p.path, raw, 0600)
}
func (p *projects) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/projects" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q projectRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			writeJSONError(w, 400, "invalid_request", "请求字段不合法")
			return
		}
		if strings.HasPrefix(q.Action, "bot_") {
			if p.bots == nil {
				writeJSONError(w, 503, "bots_unavailable", "项目助理未接入")
				return
			}
			if q.ID == "" {
				p.bots.serve(w, r, q)
				return
			}
			p.mu.Lock()
			rows, err := p.read()
			p.mu.Unlock()
			if err != nil {
				writeJSONError(w, 500, "project_storage_error", "项目读取失败")
				return
			}
			for _, row := range rows {
				if row.ID == q.ID {
					p.bots.serve(w, r, q)
					return
				}
			}
			writeJSONError(w, 404, "project_not_found", "项目不存在")
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		all, e := p.read()
		if e != nil {
			http.Error(w, "project storage unavailable", 500)
			return
		}
		emit := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
		if q.Action == "list" {
			emit(all)
			return
		}
		if q.Action == "messages_list" || q.Action == "messages_append" {
			idx := -1
			for n, v := range all {
				if v.ID == q.ID {
					idx = n
					break
				}
			}
			if idx < 0 {
				writeJSONError(w, 404, "project_not_found", "项目不存在")
				return
			}
			store, err := p.readMessages()
			if err != nil {
				writeJSONError(w, 500, "project_message_storage_error", "项目消息读取失败")
				return
			}
			if q.Action == "messages_list" {
				rows := append([]projectMessage{}, store[q.ID]...)
				if q.WindowID != "" {
					filtered := make([]projectMessage, 0, len(rows))
					for _, m := range rows {
						wid := m.WindowID
						if wid == "" {
							wid = m.WindowIDSnake
						}
						if wid == "" {
							wid = m.RoomID
						}
						if wid == q.WindowID {
							if m.WindowID == "" {
								m.WindowID = wid
							}
							if m.WindowIDSnake == "" {
								m.WindowIDSnake = wid
							}
							filtered = append(filtered, m)
						}
					}
					rows = filtered
				}
				if rows == nil {
					rows = []projectMessage{}
				}
				emit(map[string]any{"ok": true, "project_id": q.ID, "messages": rows})
				return
			}
			rows := store[q.ID]
			indexByID := map[string]int{}
			for i, m := range rows {
				if m.ID != "" {
					indexByID[m.ID] = i
				}
			}
			// 无窗口归属的消息归项目主窗口（无窗口数据时兜底 "main"）。
			defaultWinID := ""
			for _, w := range all[idx].Windows {
				if w.IsMain {
					defaultWinID = w.ID
					break
				}
			}
			if defaultWinID == "" && len(all[idx].Windows) > 0 {
				defaultWinID = all[idx].Windows[0].ID
			}
			if defaultWinID == "" {
				defaultWinID = "main"
			}
			added := 0
			for _, m := range q.Messages {
				m.ID = strings.TrimSpace(m.ID)
				if m.ID == "" {
					m.ID = projectShortID("msg")
				}
				m.Text = strings.TrimSpace(m.Text)
				if m.Text == "" && !m.System {
					continue
				}
				if utf8.RuneCountInString(m.Text) > 200000 {
					continue
				}
				if m.WindowID == "" {
					m.WindowID = m.WindowIDSnake
				}
				if m.WindowID == "" {
					m.WindowID = m.RoomID
				}
				if m.WindowID == "" {
					m.WindowID = defaultWinID
				}
				m.WindowIDSnake = m.WindowID
				if m.RoomID == "" {
					m.RoomID = m.WindowID
				}
				if m.TS <= 0 {
					m.TS = time.Now().UnixMilli()
				}
				if i, ok := indexByID[m.ID]; ok {
					rows[i] = m
				} else {
					indexByID[m.ID] = len(rows)
					rows = append(rows, m)
					added++
				}
			}
			// 每个窗口只保留最近 200 条（按出现顺序尾部优先）。
			counts := map[string]int{}
			keep := make([]bool, len(rows))
			for i := len(rows) - 1; i >= 0; i-- {
				wid := rows[i].WindowID
				if wid == "" {
					wid = "main"
				}
				counts[wid]++
				if counts[wid] <= 200 {
					keep[i] = true
				}
			}
			clean := make([]projectMessage, 0, len(rows))
			for i, m := range rows {
				if keep[i] {
					clean = append(clean, m)
				}
			}
			store[q.ID] = clean
			if err := p.writeMessages(store); err != nil {
				writeJSONError(w, 500, "project_message_storage_error", "项目消息保存失败")
				return
			}
			emit(map[string]any{"ok": true, "project_id": q.ID, "added": added, "messages": clean})
			return
		}
		if q.Action == "open_folder" {
			found := false
			for _, v := range all {
				if v.ID == q.ID {
					found = true
					break
				}
			}
			if !found {
				writeJSONError(w, 404, "project_not_found", "项目不存在")
				return
			}
			canonical, ferr := canonicalProjectFolderPath(q.Path)
			if ferr != nil {
				writeJSONError(w, 400, "invalid_folder_path", ferr.Error())
				return
			}
			if oerr := openProjectFolderFunc(canonical); oerr != nil {
				writeJSONError(w, 500, "open_folder_failed", "无法打开文件夹："+oerr.Error())
				return
			}
			emit(map[string]any{"ok": true, "path": canonical})
			return
		}
		if q.Action != "create" && q.Action != "update" && q.Action != "delete" {
			http.Error(w, "unknown action", 400)
			return
		}
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		if q.Action != "create" && idx < 0 {
			http.Error(w, "project not found", 404)
			return
		}
		var result any
		if q.Action == "delete" {
			all = append(all[:idx], all[idx+1:]...)
			if e = p.write(all); e != nil {
				http.Error(w, "could not save projects", 500)
				return
			}
			if store, err := p.readMessages(); err == nil {
				if _, ok := store[q.ID]; ok {
					delete(store, q.ID)
					_ = p.writeMessages(store)
				}
			}
			emit(map[string]bool{"ok": true})
			return
		}
		existing := project{}
		if idx >= 0 {
			existing = all[idx]
			syncProjectRootAliases(&existing)
		}
		name := strings.TrimSpace(q.Name)
		reqRoot := projectRootFromRequest(q)
		patch := idx >= 0 && q.Name == "" && (q.Windows != nil || q.Rooms != nil || q.Bots != nil || q.Tombstones != nil || reqRoot != "")
		if patch {
			name = existing.Name
		}
		if !projectNameValid(name) {
			if patch || q.Action == "update" {
				http.Error(w, "invalid project fields", 400)
			} else {
				http.Error(w, "invalid project fields", 400)
			}
			return
		}
		desc, instr := q.Description, q.Instructions
		if patch && q.Description == "" && q.Instructions == "" {
			desc, instr = existing.Description, existing.Instructions
		}
		if !projectTextValid(desc, instr) {
			http.Error(w, "invalid project fields", 400)
			return
		}
		for n, v := range all {
			if n != idx && strings.EqualFold(v.Name, name) {
				http.Error(w, "a project with this name already exists", 409)
				return
			}
		}
		now := time.Now().UnixMilli()
		var bots []map[string]any
		if q.Bots != nil {
			bots = normalizeProjectBots(q.Bots, now)
		} else if idx >= 0 {
			bots = existing.Bots
		}
		botIDs := make([]string, 0, len(bots))
		for _, b := range bots {
			if id, ok := b["id"].(string); ok && id != "" {
				botIDs = append(botIDs, id)
			}
		}
		root := reqRoot
		if root == "" && idx >= 0 {
			root = existing.RootPath
			if root == "" {
				root = existing.RootPathRaw
			}
			if root == "" {
				root = existing.FolderPath
			}
		}
		if utf8.RuneCountInString(root) > 1024 {
			http.Error(w, "invalid project fields", 400)
			return
		}
		var windows []projectWindow
		if q.Windows != nil {
			if len(q.Windows) == 0 {
				if idx >= 0 && len(existing.Windows) > 0 {
					writeJSONError(w, 400, "last_window_forbidden", "项目至少保留 1 个窗口")
					return
				}
				windows = projectDefaultWindows(botIDs, now)
			} else {
				var err error
				windows, err = projectNormalizeWindows(q.Windows, botIDs, false, existing.Windows, now)
				if err != nil {
					writeJSONError(w, 400, "invalid_windows", "窗口数据不合法")
					return
				}
			}
		} else if len(q.Rooms) > 0 && (idx < 0 || len(existing.Windows) == 0) {
			var err error
			windows, err = projectNormalizeWindows(q.Rooms, botIDs, true, existing.Windows, now)
			if err != nil {
				writeJSONError(w, 400, "invalid_windows", "窗口数据不合法")
				return
			}
		} else if idx >= 0 && len(existing.Windows) > 0 {
			windows = existing.Windows
			// Bot 池变化时，现有窗口成员同步按新 Bot 过滤，保留显式 0 成员。
			filtered, err := projectNormalizeWindows(windows, botIDs, false, existing.Windows, now)
			if err == nil {
				windows = filtered
			}
		} else if idx < 0 {
			windows = projectDefaultWindows(botIDs, now)
		}
		tombstones := projectMergeTombstones(existing.Tombstones, q.Tombstones, existing.Windows, windows, now)
		v := project{
			Name: name, Description: desc, Instructions: instr, Updated: now, Created: now,
			RootPath: root, RootPathRaw: root, FolderPath: root,
			Windows: windows, Tombstones: tombstones, Bots: bots,
		}
		if len(v.Bots) == 0 {
			v.Bots = nil
		}
		if len(v.Tombstones) == 0 {
			v.Tombstones = nil
		}
		if idx < 0 {
			if len(all) >= 100 {
				http.Error(w, "project limit reached", 409)
				return
			}
			var id [16]byte
			if _, e = rand.Read(id[:]); e != nil {
				http.Error(w, "cannot assign project id", 500)
				return
			}
			v.ID = hex.EncodeToString(id[:])
			all = append(all, v)
		} else {
			v.ID = existing.ID
			v.Created = existing.Created
			v.TaskCount = existing.TaskCount
			all[idx] = v
		}
		if e = p.write(all); e != nil {
			http.Error(w, "could not save projects", 500)
			return
		}
		// 窗口被删除（update 后不在 windows 中）时同步清理它的窗口消息，
		// 避免 projects.json.messages.json 里留下无法访问的孤立聊天记录。
		if idx >= 0 && len(existing.Windows) > 0 {
			alive := map[string]bool{}
			for _, w := range windows {
				alive[w.ID] = true
			}
			gone := map[string]bool{}
			for _, w := range existing.Windows {
				if w.ID != "" && !alive[w.ID] {
					gone[w.ID] = true
				}
			}
			if len(gone) > 0 {
				if store, err := p.readMessages(); err == nil {
					if rows, ok := store[v.ID]; ok {
						kept := make([]projectMessage, 0, len(rows))
						changed := false
						for _, m := range rows {
							wid := m.WindowID
							if wid == "" {
								wid = m.WindowIDSnake
							}
							if wid == "" {
								wid = m.RoomID
							}
							if wid != "" && gone[wid] {
								changed = true
								continue
							}
							kept = append(kept, m)
						}
						if changed {
							if len(kept) == 0 {
								delete(store, v.ID)
							} else {
								store[v.ID] = kept
							}
							_ = p.writeMessages(store)
						}
					}
				}
			}
		}
		result = map[string]project{"project": v}
		emit(result)
	})
}
