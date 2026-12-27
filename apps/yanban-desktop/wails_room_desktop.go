package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type roomBindingFile struct {
	path    string
	entries map[string]roomPairBinding
}

func readRoomBindings(path string) (*roomBindingFile, error) {
	s := &roomBindingFile{path: path, entries: map[string]roomPairBinding{}}
	f, e := os.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return s, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	const limit = 128 << 10
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || len(b) > limit {
		return nil, errors.New("invalid pairing storage size")
	}
	p, e := providerProtect(b, false)
	if e != nil {
		return nil, e
	}
	defer clear(p)
	if json.Unmarshal(p, &s.entries) != nil || s.entries == nil || len(s.entries) > 64 {
		return nil, errors.New("invalid pairing storage")
	}
	labels := []string{}
	for id, record := range s.entries {
		if id != record.ID || !roomID.MatchString(id) || id == "desktop-owner" || !validRoomAssistant(record.Name) || !roomHex(record.Hash, 32) || !roomHex(record.Box, 16) {
			return nil, errors.New("invalid saved pairing")
		}
		if len(record.Avatar) > 32768 || len(record.AvatarText) > 16 || len(record.AvatarColor) > 16 || len(record.IconKey) > 32 {
			return nil, errors.New("invalid saved pairing")
		}
		for _, label := range labels {
			if strings.EqualFold(label, record.Name) {
				return nil, errors.New("duplicate saved pairing")
			}
		}
		labels = append(labels, record.Name)
	}
	return s, nil
}
func (s *roomBindingFile) save(binding roomPairBinding, bound bool) error {
	next := make(map[string]roomPairBinding, len(s.entries)+1)
	for k, v := range s.entries {
		next[k] = v
	}
	if bound {
		next[binding.ID] = binding
	} else {
		delete(next, binding.ID)
	}
	raw, e := json.Marshal(next)
	if e != nil {
		return e
	}
	defer clear(raw)
	protected, e := providerProtect(raw, true)
	if e != nil {
		return e
	}
	if e = durableAtomicWrite(s.path, protected, 0600); e != nil {
		return e
	}
	s.entries = next
	return nil
}
func openRoomPairDesktop(w roomRelayPort, room *roomMessages, path string) (*roomPairController, error) {
	s, e := readRoomBindings(path)
	if e != nil {
		return nil, e
	}
	c := newRoomPairController(w, room, s.save)
	c.reg.routes = map[string]roomApprovalEntry{}
	for id, b := range s.entries {
		c.routes[id] = b
		c.reg.routes[id] = roomApprovalEntry{id: id, name: b.Name, state: "bound"}
	}
	return c, nil
}

type publicRoomPair struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Paused      bool   `json:"paused"`
	Avatar      string `json:"avatar"`
	AvatarText  string `json:"avatar_text,omitempty"`
	AvatarColor string `json:"avatar_color,omitempty"`
	IconKey     string `json:"icon_key"`
}

func (c *roomPairController) snapshot() []publicRoomPair {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reg.mu.Lock()
	defer c.reg.mu.Unlock()
	var entries = make([]publicRoomPair, 0, len(c.reg.routes))
	for id, x := range c.reg.routes {
		state := x.state
		if state != "bound" && !c.now().Before(x.expires) {
			state = "expired"
		}
		b, ok := c.routes[id]
		if !ok {
			b = roomPairBinding{ID: id, Name: x.name}
		}
		p := b.profile(state, c.gate.state().Paused[id])
		entries = append(entries, publicRoomPair{ID: id, Name: p.Name, State: state, Paused: p.Paused,
			Avatar: p.Avatar, AvatarText: p.AvatarText, AvatarColor: p.AvatarColor, IconKey: p.IconKey})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries
}
func (c *roomPairController) remove(ctx context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.routes[id]
	if !ok {
		return errors.New("unknown pairing route")
	}
	if _, bound := c.reg.caller(id); bound {
		if c.persist == nil {
			return errors.New("pairing storage unavailable")
		}
		if e := c.persist(b, false); e != nil {
			return e
		}
	}
	c.reg.revoke(id)
	if e := c.wire.route(ctx, "mcp_route_revoke", b.Hash, b.Box, "", time.Time{}); e != nil {
		return e
	}
	delete(c.routes, id)
	return nil
}
func (c *roomPairController) run(ctx context.Context) {
	tick := time.NewTicker(1250 * time.Millisecond)
	defer tick.Stop()
	pending := map[string]bool{}
	mu := sync.Mutex{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, record := range c.snapshot() {
			switch record.State {
			case "invite", "pending", "approved", "bound":
			default:
				continue
			}
			mu.Lock()
			if pending[record.ID] {
				mu.Unlock()
				continue
			}
			pending[record.ID] = true
			mu.Unlock()
			go func(id string) {
				defer func() { mu.Lock(); delete(pending, id); mu.Unlock() }()
				scope, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				_ = c.poll(scope, id)
			}(record.ID)
		}
	}
}
func (c *roomPairController) desktopPair(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/room-pair" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "POST JSON required", 405)
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if e != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var req struct {
			Action string `json:"action"`
			ID     string `json:"id"`
			Name   string `json:"name"`
			// BATCH13: 旧模式/路由字段只做兼容接收并忽略；响应不再返回 mode/default_route。
			Mode         string `json:"mode"`
			DefaultRoute string `json:"default_route"`
			Strategy     string `json:"strategy"`
		}
		if roomArgs(b, &req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		out := map[string]any{}
		switch req.Action {
		case "list":
			out["members"] = c.snapshot()
		case "overview":
			// 主界面助理页一次拿全：成员、协作任务、共享记忆、小房间消息。
			out["members"] = c.snapshot()
			out["stopped"] = c.gate.state().Stopped
			if v, e2 := c.collabStatus(c.room.room.owner); e2 == nil {
				if snap, ok := v.(map[string]any); ok {
					for k, value := range snap {
						// collabStatus 的 members 是名字数组，不能盖掉
						// snapshot 的成员对象数组（带 id/state）。
						if k == "members" {
							continue
						}
						out[k] = value
					}
				}
			}
		case "invite":
			var id, token string
			id, token, e = c.invite(r.Context(), req.Name)
			if e == nil {
				b, _ := c.routes[id]
				p := b.profile("invite", false)
				out["id"] = id
				out["name"] = p.Name
				out["avatar"] = p.Avatar
				out["avatar_text"] = p.AvatarText
				out["avatar_color"] = p.AvatarColor
				out["icon_key"] = p.IconKey
				out["member"] = p
				out["url"] = strings.TrimSuffix(roomRelayDefault, "/yanbanAuth") + "/yanbanMcp/mcp/" + token
			}
		case "allow", "deny":
			e = c.decide(r.Context(), req.ID, req.Action == "allow")
		case "remove":
			e = c.remove(r.Context(), req.ID)
		case "stop", "stop_all", "stop-all", "stopAll":
			// BATCH13: 全部停止真停掉房间内所有助理的在跑任务（聊天流式/非流式、助理窗口任务、专家团），
			// 并返回逐个助理停止结果；同时进入全局应急停止门，阻止新工具调用，直到 resume。
			out = c.stopAll()
			out["stopped"] = true
		case "resume":
			stopped := false
			var state roomGateState
			state, e = c.gate.set(&stopped, "", nil)
			out["stopped"] = state.Stopped
		case "pause", "unpause":
			if _, ok := c.routes[req.ID]; !ok {
				e = errors.New("unknown pairing route")
				break
			}
			paused := req.Action == "pause"
			_, e = c.gate.set(nil, req.ID, &paused)
			out["members"] = c.snapshot()
		default:
			http.Error(w, "unknown operation", 400)
			return
		}
		if e != nil {
			http.Error(w, "pairing operation failed", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}
