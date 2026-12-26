package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// Internal dispatcher, not an HTTP endpoint. Resolve caller from an approved
// transport binding, never from the request JSON or the display name.
type roomMCP struct {
	room      *roomMessages
	memberIDs func() []string
}
type roomWire struct {
	ID   uint64 `json:"id"`
	Time int64  `json:"ts_ms"`
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"text"`
}

func roomArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 32768 || raw[0] != '{' || !utf8.Valid(raw) {
		return errors.New("invalid room arguments")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid room arguments")
	}
	return nil
}
func (a roomMCP) invoke(caller, request, tool string, raw json.RawMessage) (any, error) {
	if a.room == nil || a.memberIDs == nil {
		return nil, errors.New("room unavailable")
	}
	actor := roomActor{ID: caller}
	if _, ok := a.room.identity(actor); !ok {
		return nil, errors.New("approved assistant required")
	}
	labels := map[string]string{a.room.owner: "Owner"}
	roster := map[string]bool{}
	for _, id := range a.memberIDs() {
		if name, ok := a.room.identity(roomActor{ID: id}); ok {
			labels[id] = name
			roster[name] = true
		}
	}
	members := make([]string, 0, len(roster))
	for name := range roster {
		members = append(members, name)
	}
	sort.Strings(members)
	wire := func(m roomMessage) roomWire {
		return roomWire{m.Seq, m.Created.UnixMilli(), m.Name, labels[m.To], m.Text}
	}
	switch tool {
	case "collab_message_send":
		var in struct {
			Text      string `json:"text"`
			To        string `json:"to"`
			Operation string `json:"operation_id"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		if utf8.RuneCountInString(strings.TrimSpace(in.Text)) > 4000 {
			return nil, errors.New("message too long")
		}
		dest := ""
		if name := strings.TrimSpace(in.To); name != "" {
			for id, label := range labels {
				if strings.EqualFold(name, label) {
					if dest != "" {
						return nil, errors.New("ambiguous recipient")
					}
					dest = id
				}
			}
			if dest == "" {
				return nil, errors.New("unknown recipient")
			}
		}
		op := in.Operation
		if op == "" {
			op = request
		}
		m, e := a.room.send(actor, op, dest, in.Text)
		if e != nil {
			return nil, e
		}
		return map[string]any{"message": wire(m), "members": members}, nil
	case "collab_message_list":
		var in struct {
			Since uint64 `json:"since_id"`
			Limit int    `json:"limit"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		if in.Limit < 0 || in.Limit > 200 {
			return nil, errors.New("invalid room page limit")
		}
		if in.Limit == 0 {
			in.Limit = 50
		}
		rows := make([]roomWire, 0, in.Limit)
		cursor := in.Since
		more := false
		for {
			p, e := a.room.page(actor, cursor)
			if e != nil {
				return nil, e
			}
			for _, m := range p.Messages {
				if len(rows) == in.Limit {
					more = true
					break
				}
				rows = append(rows, wire(m))
				cursor = m.Seq
			}
			if more {
				break
			}
			cursor = p.Cursor
			if !p.More {
				break
			}
		}
		return map[string]any{"messages": rows, "members": members, "latest_id": cursor, "more": more}, nil
	default:
		return nil, errors.New("unsupported room tool")
	}
}
