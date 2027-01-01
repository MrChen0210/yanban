package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

type roomRelayPort interface {
	route(context.Context, string, string, string, string, time.Time) error
	pollOnce(context.Context, string, func(roomRelayRequest) (any, error)) error
}
type roomPairBinding struct {
	ID, Name, Hash, Box string
	// BATCH13: 后端自动生成/同步的成员头像与图标（旧绑定为空时按 ID/名称确定性回填）。
	Avatar, AvatarText, AvatarColor, IconKey string
	Expires                                  time.Time
}

func (b roomPairBinding) profile(state string, paused bool) roomMemberProfile {
	p := autoRoomProfile(b.ID, b.Name)
	if b.Avatar != "" {
		p.Avatar = b.Avatar
	}
	if b.AvatarText != "" {
		p.AvatarText = b.AvatarText
	}
	if b.AvatarColor != "" {
		p.AvatarColor = b.AvatarColor
	}
	if b.IconKey != "" {
		p.IconKey = b.IconKey
	}
	p.State = state
	p.Paused = paused
	return p
}

type roomPairController struct {
	mu        sync.Mutex
	reg       roomApproval
	wire      roomRelayPort
	room      roomMCP
	tasks     *roomTaskAPI
	windows   *assistantWindows
	memory    *sharedMemory
	gate      *roomGate
	ecosystem *ecosystemService
	routes    map[string]roomPairBinding
	persist   func(roomPairBinding, bool) error
	now       func() time.Time
}

func newRoomPairController(w roomRelayPort, r *roomMessages, persist func(roomPairBinding, bool) error) *roomPairController {
	c := &roomPairController{wire: w, routes: map[string]roomPairBinding{}, persist: persist, now: time.Now}
	r.member = c.reg.member
	r.memberIDs = c.reg.ids
	c.room = roomMCP{r, c.reg.ids}
	return c
}
func roomRandom(n int) []byte { b := make([]byte, n); rand.Read(b); return b }
func (c *roomPairController) invite(ctx context.Context, name string) (string, string, error) {
	name = strings.TrimSpace(name)
	token := base64.RawURLEncoding.EncodeToString(roomRandom(32))
	hash := sha256.Sum256([]byte(token))
	id := "assistant-" + hex.EncodeToString(roomRandom(16))
	b := roomPairBinding{ID: id, Name: name, Hash: hex.EncodeToString(hash[:]), Box: hex.EncodeToString(roomRandom(16)), Expires: c.now().AddDate(100, 0, 0) /* 助理连接不限制时间：长期有效，直到主人撤销 */}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, old := range c.routes {
		if _, bound := c.reg.caller(key); !bound && !c.now().Before(old.Expires) {
			c.reg.revoke(key)
			delete(c.routes, key)
		}
	}
	// BATCH13: 名称不再要求主人手填：空名称自动生成唯一名称；显式名称沿用。
	name = c.autoInviteNameLocked(name)
	b.Name = name
	p := autoRoomProfile(id, name)
	b.Avatar, b.AvatarText, b.AvatarColor, b.IconKey = p.Avatar, p.AvatarText, p.AvatarColor, p.IconKey
	if e := c.reg.register(id, id, name, b.Expires, c.now()); e != nil {
		return "", "", e
	}
	if e := c.wire.route(ctx, "mcp_route_register", b.Hash, b.Box, "", b.Expires); e != nil {
		c.reg.revoke(id)
		return "", "", e
	}
	c.routes[id] = b
	return id, token, nil
}

// autoInviteNameLocked 返回可用名称：优先保留调用方给的名称；为空时按内置名称池生成，
// 遇到重名依次追加序号。调用方需持 c.mu。
func (c *roomPairController) autoInviteNameLocked(name string) string {
	used := map[string]bool{"owner": true}
	c.reg.mu.Lock()
	for _, x := range c.reg.routes {
		used[strings.ToLower(strings.TrimSpace(x.name))] = true
	}
	c.reg.mu.Unlock()
	for _, b := range c.routes {
		used[strings.ToLower(strings.TrimSpace(b.Name))] = true
	}
	if name != "" && !used[strings.ToLower(name)] {
		return name
	}
	if name != "" {
		// 显式名称重复时也要保证唯一（不能覆盖/挤掉已有成员）。
		for i := 2; ; i++ {
			cand := fmt.Sprintf("%s%d", name, i)
			if !used[strings.ToLower(cand)] && validRoomAssistant(cand) {
				return cand
			}
		}
	}
	for _, base := range roomAutoNames {
		if !used[strings.ToLower(base)] && validRoomAssistant(base) {
			return base
		}
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("助理%d", i)
		if !used[strings.ToLower(cand)] && validRoomAssistant(cand) {
			return cand
		}
	}
}
func (c *roomPairController) poll(ctx context.Context, id string) error {
	c.mu.Lock()
	b, ok := c.routes[id]
	c.mu.Unlock()
	if !ok {
		return errors.New("unknown pairing route")
	}
	return c.wire.pollOnce(ctx, b.Box, func(q roomRelayRequest) (any, error) {
		// 不持 c.mu 执行工具：wait_complete 最长等约 12 秒，持锁会把
		// 主人点「允许/拒绝/移除」一起堵住。routes 只在查表时短暂加锁，
		// 绑定状态由 reg 自己的锁保护。
		c.mu.Lock()
		_, ok := c.routes[id]
		c.mu.Unlock()
		if !ok {
			return nil, errors.New("unknown pairing route")
		}
		if q.Tool == "pair" {
			var a struct {
				Assistant string `json:"assistant"`
				Confirm   bool   `json:"confirm"`
			}
			if e := roomArgs(q.Arguments, &a); e != nil {
				return nil, e
			}
			state, e := c.reg.request(id, a.Assistant, a.Confirm, c.now())
			if e != nil {
				return nil, e
			}
			if state == "bound" {
				return map[string]any{"bound": true, "assistant": b.Name}, nil
			}
			return map[string]any{"pending": true, "assistant": b.Name}, nil
		}
		actor, ok := c.reg.caller(id)
		if !ok {
			return nil, errors.New("approved assistant required")
		}
		if q.Tool != "status" {
			if reason := c.gate.blocked(id); reason != "" {
				return nil, errors.New(reason)
			}
		}
		if q.Tool == "status" {
			return map[string]any{
				"assistant": b.Name, "bound": true,
				"tools":        []string{"pair", "status", "list_windows", "new_window", "send_instruction", "read_result", "wait_complete", "collab_message_send", "collab_message_list", "collab_status", "list_actions", "action"},
				"note":         "已连接助理权限相同、同时生效；专家/技能/连接器/资料库的选择与执行走 action（先调用 list_actions 查看参数）；连接器需要外部授权时返回 pending_authorization 与下一步，不会假成功。",
				"collab_rules": roomCollabRules,
				"stopped":      c.gate.state().Stopped, "paused": c.gate.state().Paused[id],
			}, nil
		}
		if c.windows != nil {
			if v, handled, e := c.windows.invokeFor(b.Name, q.Tool, q.Arguments); handled {
				return v, e
			}
		}
		if q.Tool == "collab_status" {
			return c.collabStatus(actor)
		}
		if q.Tool == "list_actions" {
			var none struct{}
			if e := roomArgs(q.Arguments, &none); e != nil {
				return nil, e
			}
			actions := roomTaskActionCatalog()
			if c.ecosystem != nil {
				actions = append(actions, c.ecosystem.actions()...)
			}
			return map[string]any{"actions": actions}, nil
		}
		if c.tasks != nil && q.Tool != "action" {
			if v, handled, e := c.tasks.invoke(roomActor{ID: actor}, q.Tool, q.Arguments); handled {
				return v, e
			}
		}
		if q.Tool == "action" {
			var a struct {
				Action string          `json:"action"`
				Params json.RawMessage `json:"params"`
			}
			if e := roomArgs(q.Arguments, &a); e != nil {
				return nil, e
			}
			switch a.Action {
			case "collab_message_send", "collab_message_list", "collab_progress_update":
				return c.room.invoke(actor, q.RequestID, a.Action, a.Params)
			case "collab_memory_write", "collab_memory_read":
				return c.memoryAction(b.Name, a.Action, a.Params)
			default:
				if c.tasks != nil {
					if v, handled, e := c.tasks.invoke(roomActor{ID: actor}, "action", q.Arguments); handled {
						return v, e
					}
				}
				if c.ecosystem != nil {
					if v, handled, e := c.ecosystem.actionForRoom(b.Name, a.Action, a.Params); handled {
						return v, e
					}
				}
				return nil, errors.New("unsupported action: see list_actions for available collab_* and ecosystem actions")
			}
		}
		return c.room.invoke(actor, q.RequestID, q.Tool, q.Arguments)
	})
}
func (c *roomPairController) decide(ctx context.Context, id string, allow bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.routes[id]
	if !ok {
		return errors.New("unknown pairing route")
	}
	if allow && c.persist == nil {
		return errors.New("binding storage is not configured")
	}
	if e := c.reg.decide(id, allow, c.now()); e != nil {
		return e
	}
	if !allow {
		return c.wire.route(ctx, "mcp_route_revoke", b.Hash, b.Box, "", time.Time{})
	}
	if e := c.wire.route(ctx, "mcp_route_bind", b.Hash, b.Box, b.Name, time.Time{}); e != nil {
		c.reg.revoke(id)
		return e
	}
	if !c.now().Before(b.Expires) {
		c.reg.revoke(id)
		_ = c.wire.route(ctx, "mcp_route_revoke", b.Hash, b.Box, "", time.Time{})
		return errors.New("invite expired during binding")
	}
	if e := c.persist(b, true); e != nil {
		c.reg.revoke(id)
		_ = c.wire.route(ctx, "mcp_route_revoke", b.Hash, b.Box, "", time.Time{})
		return errors.New("binding could not be saved")
	}
	return c.reg.activate(id, c.now())
}

// collabStatus backs the collab_status tool and the desktop overview:
// members, tasks, shared memory and recent room messages in one truthful
// snapshot. There is no single "active" assistant in this build; every
// bound assistant is equally effective, and active says so by listing all.
func (c *roomPairController) collabStatus(actor string) (any, error) {
	members := []string{}
	profiles := []roomMemberProfile{}
	for _, id := range c.reg.ids() {
		if name, ok := c.reg.member(id); ok {
			members = append(members, name)
			p := autoRoomProfile(id, name)
			if b, ok := c.routes[id]; ok && b.Name == name {
				p = b.profile("bound", false)
			}
			profiles = append(profiles, p)
		}
	}
	sort.Strings(members)
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	memberLookup := map[string]string{}
	for _, p := range profiles {
		if p.ID != "" {
			memberLookup[strings.ToLower(p.ID)] = p.Name
		}
		if p.Name != "" {
			memberLookup[strings.ToLower(p.Name)] = p.Name
		}
	}
	approvals := []map[string]any{}
	if c.ecosystem != nil {
		approvals = c.ecosystem.roomPendingApprovals(memberLookup)
	}
	out := map[string]any{
		"members": members, "member_profiles": profiles, "active": members,
		"tasks": []any{}, "shared_memory": []any{}, "messages": []any{}, "events": []any{},
		"approvals": approvals, "rules": roomCollabRules,
	}
	var rawTasks []roomTask
	if c.tasks != nil {
		if v, e := c.tasks.perform(roomActor{ID: actor}, "list", nil); e == nil {
			if rows, ok := v.(map[string]any)["tasks"]; ok {
				out["tasks"] = rows
				if typed, ok := rows.([]roomTask); ok {
					rawTasks = typed
				}
			}
		}
	}
	if c.memory != nil {
		if entries, e := c.memory.list(); e == nil {
			out["shared_memory"] = entries
		}
		out["memory_sync"] = c.memory.syncStatusMap()
		out["memory_sync_status"] = c.memory.syncStatus().State
	}
	if c.room.room != nil {
		if view, e := c.room.room.stateView(); e == nil {
			out["collab"] = view
		}
		out["collab_sync"] = c.room.room.roomSyncStatusMap()
		out["collab_sync_status"] = c.room.room.roomSyncStatus().State
	}
	if c.room.room != nil {
		// 分页取完整历史后只保留用户可见对话（隐藏事件仍占内部 Seq 与游标，不影响下标）。
		rows := []roomWire{}
		cursor := uint64(0)
		for guard := 0; guard < 400; guard++ {
			page, e := c.room.room.page(roomActor{ID: c.room.room.owner, Owner: true}, cursor)
			if e != nil {
				break
			}
			for _, m := range page.Messages {
				if !roomUserVisibleMessage(m) {
					continue
				}
				rows = append(rows, c.room.wire(m))
			}
			if page.Cursor <= cursor && !page.More {
				break
			}
			cursor = page.Cursor
			if !page.More {
				break
			}
		}
		if len(rows) > 100 {
			rows = rows[len(rows)-100:]
		}
		out["messages"] = rows
		r := c.room.room
		gateStopped := false
		if c.gate != nil {
			gateStopped = c.gate.state().Stopped
		}
		r.mu.Lock()
		st, stErr := r.loadState()
		all, loadErr := r.load()
		r.mu.Unlock()
		if stErr == nil && loadErr == nil {
			out["progress"] = r.buildProgressView(st, all, rawTasks, approvals, gateStopped, func(id string) string {
				if name, ok := c.reg.member(id); ok {
					return name
				}
				return ""
			})
		} else {
			out["progress"] = nil
		}
	}
	return out, nil
}

func (c *roomPairController) memoryAction(from, action string, raw json.RawMessage) (any, error) {
	if c.memory == nil {
		return nil, errors.New("shared memory unavailable")
	}
	if action == "collab_memory_read" {
		var in struct{}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		entries, e := c.memory.list()
		if e != nil {
			return nil, e
		}
		return map[string]any{"memories": entries, "count": len(entries)}, nil
	}
	var in struct {
		Text string `json:"text"`
	}
	if e := roomArgs(raw, &in); e != nil {
		return nil, e
	}
	entry, dup, e := c.memory.write(from, in.Text)
	if e != nil {
		return nil, e
	}
	entries, _ := c.memory.list()
	return map[string]any{"memory": entry, "deduplicated": dup, "count": len(entries)}, nil
}
