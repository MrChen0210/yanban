package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	Expires             time.Time
}
type roomPairController struct {
	mu      sync.Mutex
	reg     roomApproval
	wire    roomRelayPort
	room    roomMCP
	tasks   *roomTaskAPI
	windows *assistantWindows
	memory  *sharedMemory
	gate    *roomGate
	routes  map[string]roomPairBinding
	persist func(roomPairBinding, bool) error
	now     func() time.Time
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
	b := roomPairBinding{id, name, hex.EncodeToString(hash[:]), hex.EncodeToString(roomRandom(16)), c.now().AddDate(100, 0, 0) /* 助理连接不限制时间：长期有效，直到主人撤销 */}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, old := range c.routes {
		if _, bound := c.reg.caller(key); !bound && !c.now().Before(old.Expires) {
			c.reg.revoke(key)
			delete(c.routes, key)
		}
	}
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
				"tools": []string{"pair", "status", "list_windows", "new_window", "send_instruction", "read_result", "wait_complete", "collab_message_send", "collab_message_list", "collab_status", "list_actions", "action"},
				"note":  "已连接助理权限相同、同时生效；专家/技能/连接器/资料库选择与 list_actions 之外的业务 action 尚未迁移，调用会如实报错。",
				"stopped": c.gate.state().Stopped, "paused": c.gate.state().Paused[id],
			}, nil
		}
		if c.windows != nil {
			if v, handled, e := c.windows.invoke(q.Tool, q.Arguments); handled {
				return v, e
			}
		}
		if q.Tool == "collab_status" {
			return c.collabStatus(actor)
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
			case "collab_message_send", "collab_message_list":
				return c.room.invoke(actor, q.RequestID, a.Action, a.Params)
			case "collab_memory_write", "collab_memory_read":
				return c.memoryAction(b.Name, a.Action, a.Params)
			default:
				if c.tasks != nil {
					if v, handled, e := c.tasks.invoke(roomActor{ID: actor}, "action", q.Arguments); handled {
						return v, e
					}
				}
				return nil, errors.New("unsupported action: only collab_* actions are available in this desktop build")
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
	for _, id := range c.reg.ids() {
		if name, ok := c.reg.member(id); ok {
			members = append(members, name)
		}
	}
	sort.Strings(members)
	out := map[string]any{
		"members": members, "active": members,
		"tasks": []any{}, "shared_memory": []any{}, "messages": []any{}, "events": []any{},
	}
	if c.tasks != nil {
		if v, e := c.tasks.perform(roomActor{ID: actor}, "list", nil); e == nil {
			if rows, ok := v.(map[string]any)["tasks"]; ok {
				out["tasks"] = rows
			}
		}
	}
	if c.memory != nil {
		if entries, e := c.memory.list(); e == nil {
			out["shared_memory"] = entries
		}
	}
	if c.room.room != nil {
		if page, e := c.room.room.page(roomActor{ID: c.room.room.owner, Owner: true}, 0); e == nil {
			labels := map[string]string{c.room.room.owner: "Owner"}
			for _, id := range c.reg.ids() {
				if name, ok := c.reg.member(id); ok {
					labels[id] = name
				}
			}
			rows := make([]roomWire, 0, len(page.Messages))
			for _, m := range page.Messages {
				rows = append(rows, roomWire{m.Seq, m.Created.UnixMilli(), m.Name, labels[m.To], m.Text})
			}
			if len(rows) > 100 {
				rows = rows[len(rows)-100:]
			}
			out["messages"] = rows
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
