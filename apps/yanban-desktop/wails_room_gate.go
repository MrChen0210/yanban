package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// roomGate is the owner's emergency stop for paired assistants, modelled
// on the reference multi-account manager's local-MCP kill switch: one
// global stop that immediately rejects every assistant tool call except
// pair/status, plus a per-assistant pause so one account can be frozen
// without revoking it or disturbing the others (account isolation).
// State persists across restarts; only the desktop owner can change it.
type roomGate struct {
	path string
	mu   sync.Mutex
}

type roomGateState struct {
	Stopped bool            `json:"stopped"`
	Paused  map[string]bool `json:"paused"`
}

func (g *roomGate) load() (roomGateState, error) {
	empty := roomGateState{Paused: map[string]bool{}}
	if g == nil || g.path == "" {
		return empty, nil
	}
	b, e := os.ReadFile(g.path)
	if errors.Is(e, os.ErrNotExist) {
		return empty, nil
	}
	if e != nil || len(b) > 64<<10 {
		return empty, errors.New("assistant gate unavailable")
	}
	var state roomGateState
	if json.Unmarshal(b, &state) != nil {
		return empty, errors.New("assistant gate unavailable")
	}
	if state.Paused == nil {
		state.Paused = map[string]bool{}
	}
	return state, nil
}

func (g *roomGate) save(state roomGateState) error {
	b, e := json.Marshal(state)
	if e != nil {
		return e
	}
	dir := filepath.Dir(g.path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".gate-*")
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
	return os.Rename(f.Name(), g.path)
}

func (g *roomGate) state() roomGateState {
	if g == nil {
		return roomGateState{Paused: map[string]bool{}}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	state, e := g.load()
	if e != nil {
		// Fail closed: unreadable gate state stops assistant tools
		// rather than silently letting them through.
		return roomGateState{Stopped: true, Paused: map[string]bool{}}
	}
	return state
}

// blocked reports why an assistant's tool call must be rejected, or "".
func (g *roomGate) blocked(id string) string {
	state := g.state()
	if state.Stopped {
		return "主人已触发急停，助理工具调用已暂停；恢复后可继续"
	}
	if state.Paused[id] {
		return "主人已暂停该助理，工具调用已冻结；恢复后可继续"
	}
	return ""
}

func (g *roomGate) set(stopped *bool, id string, paused *bool) (roomGateState, error) {
	if g == nil || g.path == "" {
		return roomGateState{}, errors.New("assistant gate unavailable")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	state, e := g.load()
	if e != nil {
		return state, e
	}
	if stopped != nil {
		state.Stopped = *stopped
	}
	if id != "" && paused != nil {
		if *paused {
			state.Paused[id] = true
		} else {
			delete(state.Paused, id)
		}
	}
	if e = g.save(state); e != nil {
		return state, e
	}
	return state, nil
}
