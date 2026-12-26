package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	routes  map[string]roomPairBinding
	persist func(roomPairBinding, bool) error
	now     func() time.Time
}

func newRoomPairController(w roomRelayPort, r *roomMessages, persist func(roomPairBinding, bool) error) *roomPairController {
	c := &roomPairController{wire: w, routes: map[string]roomPairBinding{}, persist: persist, now: time.Now}
	r.member = c.reg.member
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
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.routes[id]; !ok {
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
		if q.Tool == "status" {
			return map[string]any{"assistant": b.Name, "access": "collaboration-preview", "bound": true}, nil
		}
		if c.tasks != nil {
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
			if a.Action != "collab_message_send" && a.Action != "collab_message_list" {
				return nil, errors.New("unsupported action")
			}
			return c.room.invoke(actor, q.RequestID, a.Action, a.Params)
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
