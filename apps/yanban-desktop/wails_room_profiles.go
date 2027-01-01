package main

// BATCH13: 房间成员自动名称/头像与 @ 路由辅助。
//
// 契约（2026-12-27 主人新定）：
//   - 房间消息收件人只由 mentions 决定：mentions 为空 = 房间内全体助理；
//     mentions 非空 = 只发给被 @ 的助理（可传名称、@名称或成员 ID，大小写不敏感）。
//   - 成员名称/头像由后端自动生成或同步，随成员列表与消息一并返回前端。
//   - 旧字段 mode/default_route/to 等不再参与路由，传入时接受但忽略，不改变收件人集合；
//     响应不再返回 mode/default_route 字段。
//   - 助理连接（invite）不要求主人手填名称：空名称自动生成唯一名称。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

type roomMemberProfile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Avatar      string `json:"avatar"`
	AvatarText  string `json:"avatar_text"`
	AvatarColor string `json:"avatar_color"`
	IconKey     string `json:"icon_key"`
	State       string `json:"state,omitempty"`
	Paused      bool   `json:"paused,omitempty"`
}

// roomMessageView 是返回给前端的房间消息结构：保留旧字段 sender/name/to/text/created，
// 同时提供展示用发送者名称、头像/图标、收件人名单与 ID 列表。
type roomMessageView struct {
	Seq           uint64   `json:"seq"`
	ID            uint64   `json:"id"`
	Sender        string   `json:"sender"`
	SenderID      string   `json:"sender_id"`
	Name          string   `json:"name"`
	From          string   `json:"from"`
	SenderName    string   `json:"sender_name"`
	Avatar        string   `json:"avatar"`
	SenderAvatar  string   `json:"sender_avatar"`
	AvatarText    string   `json:"avatar_text"`
	AvatarColor   string   `json:"avatar_color"`
	IconKey       string   `json:"icon_key"`
	SenderIconKey string   `json:"sender_icon_key"`
	To            string   `json:"to"`
	ToNames       []string `json:"to_names"`
	ToIDs         []string `json:"to_ids"`
	Mentions      []string `json:"mentions"`
	MentionIDs    []string `json:"mention_ids"`
	Text          string   `json:"text"`
	Created       string   `json:"created"`
	TSMS          int64    `json:"ts_ms"`
	Kind          string   `json:"kind,omitempty"`
	Hidden        bool     `json:"hidden,omitempty"`
	ReplyTo       uint64   `json:"reply_to,omitempty"`
	MergedInto    uint64   `json:"merged_into,omitempty"`
	RelayRound    int      `json:"relay_round,omitempty"`
	Edited        bool     `json:"edited,omitempty"`
	Result        bool     `json:"result,omitempty"`
}

var roomAutoNames = []string{"松风", "青禾", "知远", "明理", "若水", "星桥", "景行", "听雨", "云帆", "清和", "嘉木", "思齐"}
var roomAvatarColors = []string{"#4F7CAC", "#3E8E7E", "#8B6BB1", "#C07A4E", "#4F8A5B", "#B25E6B", "#5B6FA8", "#7A8B3A"}
var roomIconKeys = []string{"🌿", "📚", "🧭", "🧩", "🔭", "⚙️", "🛰️", "🧠"}

// autoRoomProfile 按成员 ID/名称确定性生成头像（内联 SVG data URI）、头像字与图标键。
// 同一成员重启/重新打开后保持同一头像，不依赖外部资源。
func autoRoomProfile(id, name string) roomMemberProfile {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "助理"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(name) + "|" + id))
	color := roomAvatarColors[int(sum[0])%len(roomAvatarColors)]
	icon := roomIconKeys[int(sum[1])%len(roomIconKeys)]
	initial := []rune(name)[0]
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="96" height="96" viewBox="0 0 96 96"><rect width="96" height="96" rx="20" fill="%s"/><text x="48" y="62" text-anchor="middle" font-family="sans-serif" font-size="46" font-weight="600" fill="#fff">%s</text></svg>`, color, svgEscapeRune(initial))
	return roomMemberProfile{
		ID: id, Name: name,
		Avatar:      "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)),
		AvatarText:  string(initial),
		AvatarColor: color,
		IconKey:     icon,
	}
}

func svgEscapeRune(r rune) string {
	switch r {
	case '<':
		return "&lt;"
	case '>':
		return "&gt;"
	case '&':
		return "&amp;"
	case '"':
		return "&quot;"
	case '\'':
		return "&#39;"
	}
	return string(r)
}

// ownerRoomProfile 返回主人固定资料（房间消息发送者头像/名称）。
func ownerRoomProfile() roomMemberProfile {
	p := autoRoomProfile("desktop-owner", "Owner")
	p.AvatarColor = "#3D4451"
	p.IconKey = "👤"
	initial := "主"
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="96" height="96" viewBox="0 0 96 96"><rect width="96" height="96" rx="20" fill="%s"/><text x="48" y="62" text-anchor="middle" font-family="sans-serif" font-size="46" font-weight="600" fill="#fff">%s</text></svg>`, p.AvatarColor, initial)
	p.Avatar = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
	p.AvatarText = initial
	return p
}

// roomMentionKey 规范化 @ 名称/ID 输入：去掉首尾空白与前导 @。
func roomMentionKey(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	s = strings.TrimPrefix(s, "＠")
	return strings.TrimSpace(s)
}

// normalizeRoomRecipients 校验并去重一组收件人 ID。接收自己（发送者 ID）返回错误。
func normalizeRoomRecipients(senderID string, ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if id == senderID {
			return nil, fmt.Errorf("cannot address yourself")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// roomMessageRecipientIDs 返回一条消息的定向收件人集合；空集合代表全体可见。
// 兼容旧消息（只有 To 字段）与新消息（Mentions 多收件人）。
func roomMessageRecipientIDs(m roomMessage) []string {
	if len(m.Mentions) > 0 {
		return m.Mentions
	}
	if strings.TrimSpace(m.To) != "" {
		return []string{m.To}
	}
	return nil
}

// roomMessageVisibleTo 判断消息是否对 actor 可见：
// 主人可见全部；发送者可见自己发出的；广播消息所有成员可见；定向消息仅收件人可见。
func roomMessageVisibleTo(m roomMessage, actor roomActor) bool {
	if m.Hidden {
		if m.Kind == "pass" {
			// [PASS] 只对发送者自己可见（游标/去重用），不进入其他成员消息流。
			return m.Sender == actor.ID
		}
		// 其余隐藏内部事件（wake/edit/stop/process 等）仍按收件关系供内部拉取，
		// 保证成员能感知唤醒/停止通知；展示层由 overview 与桥接过滤。
		if actor.Owner || m.Sender == actor.ID {
			return true
		}
		recips := roomMessageRecipientIDs(m)
		if len(recips) == 0 {
			return true
		}
		for _, id := range recips {
			if id == actor.ID {
				return true
			}
		}
		return false
	}
	if actor.Owner || m.Sender == actor.ID {
		return true
	}
	recipients := roomMessageRecipientIDs(m)
	if len(recipients) == 0 {
		return true
	}
	for _, id := range recipients {
		if id == actor.ID {
			return true
		}
	}
	return false
}

// resolveRoomMentionTokens 是允许显式传入成员 ID 提供器的解析实现（roomMCP 单独构造时也可用）。
func resolveRoomMentionTokens(r *roomMessages, memberIDs func() []string, tokens []string) ([]string, error) {
	out := make([]string, 0, len(tokens))
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	if memberIDs == nil {
		memberIDs = r.memberIDs
	}
	for _, raw := range tokens {
		key := roomMentionKey(raw)
		if key == "" {
			continue
		}
		if strings.EqualFold(key, "Owner") || strings.EqualFold(key, "主人") {
			add(r.owner)
			continue
		}
		if roomID.MatchString(key) {
			if key == r.owner {
				add(key)
				continue
			}
			if _, ok := r.identity(roomActor{ID: key}); ok {
				add(key)
				continue
			}
		}
		matches := []string{}
		if memberIDs != nil {
			for _, id := range memberIDs() {
				if label, ok := r.identity(roomActor{ID: id}); ok && strings.EqualFold(label, key) {
					matches = append(matches, id)
				}
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("unknown room recipient")
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("ambiguous room recipient")
		}
		add(matches[0])
	}
	return out, nil
}

func (r *roomMessages) resolveMentionTokens(tokens []string) ([]string, error) {
	return resolveRoomMentionTokens(r, r.memberIDs, tokens)
}

// roomAvatarDigest 用于日志/验收中校验自动头像的稳定性（不输出完整 data URI）。
func roomAvatarDigest(p roomMemberProfile) string {
	sum := sha256.Sum256([]byte(p.Avatar))
	return hex.EncodeToString(sum[:6])
}

// profiles 返回房间成员（主人 + 已绑定/可见助理）的自动名称与头像资料。
func (r *roomMessages) profiles() []roomMemberProfile {
	out := []roomMemberProfile{ownerRoomProfile()}
	seen := map[string]bool{r.owner: true}
	if r.memberIDs != nil {
		for _, id := range r.memberIDs() {
			if seen[id] {
				continue
			}
			if name, ok := r.identity(roomActor{ID: id}); ok {
				seen[id] = true
				out = append(out, autoRoomProfile(id, name))
			}
		}
	}
	return out
}

func (r *roomMessages) labelsAndProfiles() (map[string]roomMemberProfile, map[string]string) {
	profiles := map[string]roomMemberProfile{}
	labels := map[string]string{}
	for _, p := range r.profiles() {
		profiles[p.ID] = p
		labels[p.ID] = p.Name
	}
	return profiles, labels
}

// messageView 把内部消息转换为前端展示视图（自动头像/图标、收件人名称与 ID 列表）。
func (r *roomMessages) messageView(m roomMessage) roomMessageView {
	profiles, labels := r.labelsAndProfiles()
	sender := profiles[m.Sender]
	if sender.ID == "" {
		sender = autoRoomProfile(m.Sender, m.Name)
		profiles[m.Sender] = sender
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
	return roomMessageView{
		Seq: m.Seq, ID: m.Seq,
		Sender: m.Sender, SenderID: m.Sender,
		Name: sender.Name, From: sender.Name, SenderName: sender.Name,
		Avatar: sender.Avatar, SenderAvatar: sender.Avatar,
		AvatarText: sender.AvatarText, AvatarColor: sender.AvatarColor,
		IconKey: sender.IconKey, SenderIconKey: sender.IconKey,
		To: toLabel, ToNames: names, ToIDs: ids,
		Mentions: names, MentionIDs: ids,
		Text: m.Text, Created: m.Created.Format("2006-01-02T15:04:05.000Z07:00"), TSMS: m.Created.UnixMilli(),
		Kind: m.Kind, Hidden: m.Hidden, ReplyTo: m.ReplyTo, MergedInto: m.MergedInto, RelayRound: m.RelayRound,
		Edited: m.Edited, Result: m.Result,
	}
}

func (r *roomMessages) pageView(p roomPage) map[string]any {
	rows := make([]roomMessageView, 0, len(p.Messages))
	for _, m := range p.Messages {
		rows = append(rows, r.messageView(m))
	}
	return map[string]any{
		"messages": rows, "cursor": p.Cursor, "more": p.More,
		"members": r.profiles(), "member_profiles": r.profiles(),
	}
}
