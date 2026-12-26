package main

import (
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Internal state for securely registered invites. The caller provides an opaque
// local route reference, not the public URL or a field taken from a tool call.
type roomApproval struct {
	mu     sync.Mutex
	routes map[string]roomApprovalEntry
}
type roomApprovalEntry struct {
	id, name string
	expires  time.Time
	state    string
}

func (r *roomApproval) register(route, id, name string, expires, now time.Time) error {
	name = strings.TrimSpace(name)
	if !roomID.MatchString(route) || !roomID.MatchString(id) || id == "desktop-owner" || !validRoomAssistant(name) || !expires.After(now) {
		return errors.New("invalid invite")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.routes == nil {
		r.routes = map[string]roomApprovalEntry{}
	}
	if _, ok := r.routes[route]; ok {
		return errors.New("duplicate invite")
	}
	for key, x := range r.routes {
		if x.state != "bound" && !now.Before(x.expires) {
			delete(r.routes, key)
			continue
		}
		if x.id == id || strings.EqualFold(x.name, name) {
			return errors.New("assistant already registered")
		}
	}
	if len(r.routes) >= 64 {
		return errors.New("too many room routes")
	}
	r.routes[route] = roomApprovalEntry{id: id, name: name, expires: expires, state: "invite"}
	return nil
}
func validRoomAssistant(name string) bool {
	return name != "" && !strings.EqualFold(name, "Owner") && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 48 && strings.IndexFunc(name, func(x rune) bool { return unicode.IsControl(x) || unicode.Is(unicode.Cf, x) }) < 0
}
func (r *roomApproval) request(route, name string, confirm bool, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.routes[route]
	if !ok || (!now.Before(x.expires) && x.state != "bound") || !confirm || x.name != strings.TrimSpace(name) {
		return "", errors.New("pairing request not accepted")
	}
	if x.state == "invite" {
		x.state = "pending"
		r.routes[route] = x
	}
	if x.state == "denied" {
		return "", errors.New("pairing denied")
	}
	return x.state, nil
}

// Called solely by the owner's private desktop approval handler.
func (r *roomApproval) decide(route string, allow bool, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.routes[route]
	if !ok || x.state != "pending" || !now.Before(x.expires) {
		return errors.New("no current pairing request")
	}
	if allow {
		x.state = "approved"
	} else {
		x.state = "denied"
	}
	r.routes[route] = x
	return nil
}

// Called only after the trusted cloud route acknowledges binding and the
// application has saved the binding. Never call it on a network error.
func (r *roomApproval) activate(route string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.routes[route]
	if !ok || x.state != "approved" || !now.Before(x.expires) {
		return errors.New("route is not approved")
	}
	x.state = "bound"
	r.routes[route] = x
	return nil
}
func (r *roomApproval) revoke(route string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.routes, route)
}
func (r *roomApproval) caller(route string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.routes[route]
	if !ok || x.state != "bound" {
		return "", false
	}
	return x.id, true
}
func (r *roomApproval) member(id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.routes {
		if x.state == "bound" && x.id == id {
			return x.name, true
		}
	}
	return "", false
}
func (r *roomApproval) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.routes))
	for _, x := range r.routes {
		if x.state == "bound" {
			ids = append(ids, x.id)
		}
	}
	return ids
}
