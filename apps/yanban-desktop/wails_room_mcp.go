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

// roomWire is the assistant-facing message shape. Wake tells the caller
// whether this message addresses it (only woken members should act);
// recipients/pending/mentions/reply_to/process carry the structured
// scheduling metadata from wails_collab_p0.go (mechanisms adapted from
// Lenka0605/ClawChat, PolyForm Noncommercial 1.0.0 — see that file).
type roomWire struct {
	ID         uint64       `json:"id"`
	Time       int64        `json:"ts_ms"`
	From       string       `json:"from"`
	To         string       `json:"to"`
	Text       string       `json:"text"`
	Recipients []string     `json:"recipients,omitempty"`
	Pending    []string     `json:"pending,omitempty"`
	Mentions   []string     `json:"mentions,omitempty"`
	Mode       string       `json:"mode,omitempty"`
	ReplyTo    uint64       `json:"reply_to,omitempty"`
	RefSeq     uint64       `json:"ref_seq,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Edited     bool         `json:"edited,omitempty"`
	MergedInto uint64       `json:"merged_into,omitempty"`
	RelayRound int          `json:"relay_round,omitempty"`
	Process    *roomProcess `json:"process,omitempty"`
	Wake       bool         `json:"wake,omitempty"`
	QuoteFrom  string       `json:"quote_from,omitempty"`
	QuoteText  string       `json:"quote_text,omitempty"`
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
	names := func(ids []string) []string {
		if len(ids) == 0 {
			return nil
		}
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			out = append(out, labels[id])
		}
		return out
	}
	wire := func(m roomMessage) roomWire {
		w := roomWire{
			ID: m.Seq, Time: m.Created.UnixMilli(), From: m.Name, To: labels[m.To],
			Text: m.Text, Recipients: names(m.Recipients), Pending: names(m.Pending),
			Mentions: m.Mentions, Mode: m.Mode, ReplyTo: m.ReplyTo, RefSeq: m.RefSeq,
			Kind: m.Kind, Edited: m.Edited, MergedInto: m.MergedInto,
			RelayRound: m.RelayRound, Process: m.Process,
		}
		if m.Kind == "" || m.Kind == "wake" || m.Kind == "edit" {
			for _, id := range m.Recipients {
				if id == caller {
					w.Wake = true
				}
			}
			if m.To == caller && m.Sender != caller {
				w.Wake = true
			}
		}
		if m.ReplyTo > 0 {
			if _, all, e := a.room.recent(0); e == nil && m.ReplyTo <= uint64(len(all)) {
				q := all[m.ReplyTo-1].Message
				w.QuoteFrom = q.Name
				w.QuoteText = q.Text
				if len([]rune(w.QuoteText)) > 200 {
					w.QuoteText = string([]rune(w.QuoteText)[:200]) + "…"
				}
			}
		}
		return w
	}
	switch tool {
	case "collab_message_send":
		var in struct {
			Text        string       `json:"text"`
			To          string       `json:"to"`
			Operation   string       `json:"operation_id"`
			Mentions    []string     `json:"mentions"`
			MentionAll  bool         `json:"mention_all"`
			ReplyTo     uint64       `json:"reply_to"`
			Mode        string       `json:"mode"`
			Process     *roomProcess `json:"process"`
			ProcessOnly bool         `json:"process_only"`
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
		// to= alone keeps the legacy private channel; mentions/reply_to
		// post to the group and wake only the addressed members. A reply
		// with no mentions wakes only the original author. Text "[PASS]"
		// means "not for me": recorded, hidden, wakes nobody.
		m, e := a.room.sendRich(actor, roomSendInput{
			Operation: op, To: dest, Text: in.Text, Mentions: in.Mentions,
			MentionAll: in.MentionAll, ReplyTo: in.ReplyTo, Mode: in.Mode,
			Process: in.Process, ProcessOnly: in.ProcessOnly,
			Legacy: len(in.Mentions) == 0 && !in.MentionAll && in.ReplyTo == 0 && in.Process == nil && !in.ProcessOnly,
		})
		if e != nil {
			return nil, e
		}
		return map[string]any{"message": wire(m), "members": members}, nil
	case "collab_message_list":
		var in struct {
			Since *uint64 `json:"since_id"`
			Limit int     `json:"limit"`
			AckID uint64  `json:"ack_id"`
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
		if in.AckID > 0 {
			if _, e := a.room.ack(actor, in.AckID); e != nil {
				return nil, e
			}
		}
		// No since_id = resume from the processed cursor: after a
		// disconnect the member re-receives exactly what it has not
		// acked yet. An explicit since_id replays from there instead.
		since := a.room.cursorOf(caller)
		if in.Since != nil {
			since = *in.Since
		}
		rows := make([]roomWire, 0, in.Limit)
		cursor := since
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
		return map[string]any{"messages": rows, "members": members, "latest_id": cursor, "more": more, "acked_id": a.room.cursorOf(caller)}, nil
	case "collab_message_ack":
		var in struct {
			Seq uint64 `json:"seq"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		acked, e := a.room.ack(actor, in.Seq)
		if e != nil {
			return nil, e
		}
		return map[string]any{"acked_id": acked, "members": members}, nil
	default:
		return nil, errors.New("unsupported room tool")
	}
}
