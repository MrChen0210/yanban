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
	ID         uint64   `json:"id"`
	Seq        uint64   `json:"seq,omitempty"`
	Time       int64    `json:"ts_ms"`
	From       string   `json:"from"`
	FromID     string   `json:"from_id,omitempty"`
	SenderName string   `json:"sender_name,omitempty"`
	Avatar     string   `json:"avatar,omitempty"`
	IconKey    string   `json:"icon_key,omitempty"`
	To         string   `json:"to"`
	ToNames    []string `json:"to_names,omitempty"`
	ToIDs      []string `json:"to_ids,omitempty"`
	Mentions   []string `json:"mentions,omitempty"`
	MentionIDs []string `json:"mention_ids,omitempty"`
	Text       string   `json:"text"`
	// 本地 1.3.24 协作调度结构化字段（wails_collab_p0.go）。
	Recipients []string     `json:"recipients,omitempty"`
	Pending    []string     `json:"pending,omitempty"`
	Mode       string       `json:"mode,omitempty"`
	ReplyTo    uint64       `json:"reply_to,omitempty"`
	RefSeq     uint64       `json:"ref_seq,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Edited     bool         `json:"edited,omitempty"`
	Result     bool         `json:"result,omitempty"`
	MergedInto uint64       `json:"merged_into,omitempty"`
	RelayRound int          `json:"relay_round,omitempty"`
	Hidden     bool         `json:"hidden,omitempty"`
	Process    *roomProcess `json:"process,omitempty"`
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

func (a roomMCP) memberProfiles() []roomMemberProfile {
	out := []roomMemberProfile{ownerRoomProfile()}
	seen := map[string]bool{a.room.owner: true}
	if a.memberIDs != nil {
		for _, id := range a.memberIDs() {
			if seen[id] {
				continue
			}
			if name, ok := a.room.identity(roomActor{ID: id}); ok {
				seen[id] = true
				out = append(out, autoRoomProfile(id, name))
			}
		}
	}
	return out
}

func (a roomMCP) wire(m roomMessage) roomWire {
	profiles := map[string]roomMemberProfile{}
	labels := map[string]string{a.room.owner: "Owner"}
	for _, p := range a.memberProfiles() {
		profiles[p.ID] = p
		labels[p.ID] = p.Name
	}
	sender := profiles[m.Sender]
	if sender.ID == "" {
		sender = autoRoomProfile(m.Sender, m.Name)
		labels[m.Sender] = sender.Name
	}
	recipients := roomMessageRecipientIDs(m)
	names := make([]string, 0, len(recipients))
	ids := make([]string, 0, len(recipients))
	for _, id := range recipients {
		label := labels[id]
		if label == "" {
			label = id
		}
		names = append(names, label)
		ids = append(ids, id)
	}
	toLabel := ""
	switch len(names) {
	case 0:
		toLabel = ""
	case 1:
		toLabel = names[0]
	default:
		toLabel = strings.Join(names, "、")
	}
	return roomWire{
		ID: m.Seq, Seq: m.Seq, Time: m.Created.UnixMilli(),
		From: sender.Name, FromID: m.Sender, SenderName: sender.Name,
		Avatar: sender.Avatar, IconKey: sender.IconKey,
		To: toLabel, ToNames: names, ToIDs: ids, Mentions: names, MentionIDs: ids,
		Text:       m.Text,
		Recipients: m.Recipients, Pending: m.Pending, Mode: m.Mode,
		ReplyTo: m.ReplyTo, RefSeq: m.RefSeq, Kind: m.Kind, Edited: m.Edited, Result: m.Result,
		MergedInto: m.MergedInto, RelayRound: m.RelayRound, Hidden: m.Hidden, Process: m.Process,
	}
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
	profiles := a.memberProfiles()
	switch tool {
	case "collab_message_send":
		var in struct {
			Text      string   `json:"text"`
			To        string   `json:"to"` // BATCH13: 已废弃，接受但忽略；收件人只由 mentions 决定
			Mentions  []string `json:"mentions"`
			Operation string   `json:"operation_id"`
			// 旧路由/模式字段只做兼容接收并忽略，绝不能改变收件人集合。
			Mode            string `json:"mode"`
			DefaultRoute    string `json:"default_route"`
			Route           string `json:"route"`
			Strategy        string `json:"strategy"`
			ReplyToOriginal bool   `json:"reply_to_original"`
			ContinueLast    bool   `json:"continue_last"`
			ReplyTo         uint64 `json:"reply_to"`
			// Result=true 表示向主人提交最终结果汇报（单负责人收尾）。
			Result     bool `json:"result"`
			MentionAll bool `json:"mention_all"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		if utf8.RuneCountInString(strings.TrimSpace(in.Text)) > 4000 {
			return nil, errors.New("message too long")
		}
		op := in.Operation
		if op == "" {
			op = request
		}
		var mentionsForRich []string
		for _, rawM := range in.Mentions {
			key := roomMentionKey(rawM)
			if strings.EqualFold(key, "所有人") || strings.EqualFold(key, "全体") || strings.EqualFold(key, "all") {
				mentionsForRich = append(mentionsForRich, "所有人")
			}
		}
		mentionIDs, e := resolveRoomMentionTokens(a.room, a.memberIDs, in.Mentions)
		if e != nil {
			return nil, e
		}
		ownerOnlyMention := len(mentionIDs) > 0
		for _, id := range mentionIDs {
			if id == actor.ID {
				return nil, errors.New("cannot address yourself")
			}
			if id != a.room.owner {
				ownerOnlyMention = false
				mentionsForRich = append(mentionsForRich, id)
			}
		}
		if ownerOnlyMention {
			mentionsForRich = append(mentionsForRich, a.room.owner)
		}
		if in.MentionAll {
			mentionsForRich = []string{"所有人"}
		} else if in.Result && len(mentionsForRich) == 0 {
			// 最终结果汇报默认发给主人，不唤醒其他助理。
			mentionsForRich = []string{a.room.owner}
		}
		m, e := a.room.sendRich(actor, roomSendInput{
			Operation: op, Text: in.Text, Mentions: mentionsForRich,
			ReplyTo: in.ReplyTo, Result: in.Result,
		})
		if e != nil {
			return nil, e
		}
		return map[string]any{"message": a.wire(m), "members": members, "member_profiles": profiles}, nil
	case "collab_progress_update":
		var in struct {
			Goal  string               `json:"goal"`
			Lead  string               `json:"lead"`
			Items []collabProgressItem `json:"items"`
			Bots  []collabProgressBot  `json:"bots"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		return a.room.updateRoomProgress(actor, in.Goal, in.Lead, in.Items, in.Bots)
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
				rows = append(rows, a.wire(m))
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
		return map[string]any{"messages": rows, "members": members, "member_profiles": profiles, "latest_id": cursor, "more": more, "rules": roomCollabRules}, nil
	default:
		return nil, errors.New("unsupported room tool")
	}
}
