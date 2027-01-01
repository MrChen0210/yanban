package main

// Required Notice: Copyright (c) 2026 Lenka0605 (https://github.com/Lenka0605/ClawChat)
// Upstream version: ClawChat tag win-v1.1.1 (commit ef55a4c83c4fbd71cb3c6477f923a3abcb5e7855)
//
// Collaboration-window P0 scheduling.
//
// Attribution / license note (owner decision 2026-12-26: 研伴 is
// non-commercial, borrowing from ClawChat is allowed with credit):
// the interaction mechanisms implemented here — @ member tags, "no @
// means continue with the last speaker", relay round cap with automatic
// stop, [PASS] for unrelated members, reply-to-author routing, merging
// interjections into the running turn, single/all stop, expandable work
// process, stuck detection and resume-after-interruption — are adapted
// from Lenka0605/ClawChat (https://github.com/Lenka0605/ClawChat),
// licensed under PolyForm Noncommercial License 1.0.0
// (https://polyformproject.org/licenses/noncommercial/1.0.0). The
// seq + processed-cursor reliability ideas follow cbd/clawchat. This is
// a Go re-implementation for 研伴's remote-MCP room (no upstream source
// files are vendored); the upstream license terms are preserved in
// THIRD_PARTY_NOTICES.md. If 研伴 ever goes commercial, this borrowing
// must be re-cleared with the upstream author or removed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Default-route policies for an owner message without @ mentions.
const (
	routeLast       = "last"       // continue with the last assistant who spoke
	routeAll        = "all"        // everyone starts at once
	routeSequential = "sequential" // everyone answers in turn, later sees earlier
	routeSpecified  = "specified"  // always one chosen member
)

const (
	defaultRelayLimit = 6
	maxRelayLimit     = 50
	stuckAfter        = 2 * time.Minute
)

type collabSettings struct {
	DefaultRoute  string `json:"default_route"`
	SpecifiedID   string `json:"specified_id,omitempty"`
	SpecifiedName string `json:"specified_name,omitempty"`
	RelayLimit    int    `json:"relay_limit"`
}

func defaultCollabSettings() collabSettings {
	return collabSettings{DefaultRoute: routeAll, RelayLimit: defaultRelayLimit}
}

// roomTurn is one member's current work round: who was woken, by which
// message, and whether it is still running. A turn left "working" by a
// previous process boot reads as interrupted so the owner can resume it.
type roomTurn struct {
	Member       string    `json:"member"`
	OriginSeq    uint64    `json:"origin_seq"`
	Started      time.Time `json:"started"`
	LastActivity time.Time `json:"last_activity"`
	State        string    `json:"state"` // working | stopped | done
	Boot         string    `json:"boot"`
	Note         string    `json:"note,omitempty"`
}

type collabState struct {
	Settings collabSettings      `json:"settings"`
	Cursors  map[string]uint64   `json:"cursors"` // member -> processed seq (ack)
	Turns    map[string]roomTurn `json:"turns"`
	// Progress 是当前协作任务锚点（additive）；旧状态文件缺省为 nil。
	Progress *collabProgressAnchor `json:"progress,omitempty"`
}

func (r *roomMessages) clock() time.Time {
	if r.now != nil {
		return r.now().UTC()
	}
	return time.Now().UTC()
}

func (r *roomMessages) bootID() string {
	if r.boot == "" {
		r.boot = fmt.Sprintf("boot-%d", time.Now().UnixNano())
	}
	return r.boot
}

func (r *roomMessages) statePath() string { return r.path + ".collab-state.json" }

func (r *roomMessages) loadState() (collabState, error) {
	st := collabState{Settings: defaultCollabSettings(), Cursors: map[string]uint64{}, Turns: map[string]roomTurn{}}
	b, e := os.ReadFile(r.statePath())
	if errors.Is(e, os.ErrNotExist) {
		return st, nil
	}
	if e != nil || len(b) > 1<<20 || json.Unmarshal(b, &st) != nil {
		return st, errors.New("collaboration settings unavailable")
	}
	if st.Cursors == nil {
		st.Cursors = map[string]uint64{}
	}
	if st.Turns == nil {
		st.Turns = map[string]roomTurn{}
	}
	if st.Settings.DefaultRoute == "" {
		st.Settings.DefaultRoute = routeAll
	}
	if st.Settings.DefaultRoute != routeAll {
		st.Settings.DefaultRoute = routeAll
	}
	if st.Settings.RelayLimit != defaultRelayLimit {
		st.Settings.RelayLimit = defaultRelayLimit
	}
	return st, nil
}

func (r *roomMessages) saveState(st collabState) error {
	b, e := json.Marshal(st)
	if e != nil {
		return e
	}
	dir := filepath.Dir(r.statePath())
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".collab-state-*")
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
	return os.Rename(f.Name(), r.statePath())
}

// roster returns bound member IDs in stable name order.
func (r *roomMessages) roster() []string {
	if r.memberIDs == nil {
		return nil
	}
	ids := []string{}
	for _, id := range r.memberIDs() {
		if id == r.owner {
			continue
		}
		if _, ok := r.identity(roomActor{ID: id}); ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := r.identity(roomActor{ID: ids[i]})
		b, _ := r.identity(roomActor{ID: ids[j]})
		return strings.ToLower(a) < strings.ToLower(b)
	})
	return ids
}

func (r *roomMessages) nameOf(id string) string {
	if id == r.owner {
		return "Owner"
	}
	if name, ok := r.identity(roomActor{ID: id}); ok {
		return name
	}
	return id
}

// resolveMentions maps @ names to member IDs. Unknown names are an error,
// never silently dropped or turned into a broadcast.
func (r *roomMessages) resolveMentions(names []string, sender string) ([]string, error) {
	ids := []string{}
	seen := map[string]bool{}
	for _, raw := range names {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if name == "" {
			continue
		}
		if name == r.owner || strings.EqualFold(name, "主人") || strings.EqualFold(name, "Owner") {
			// 点名主人不唤醒任何助理成员，只记录 To；由 sendRich 统一处理 To。
			continue
		}
		if name == "所有人" || name == "全体" || strings.EqualFold(name, "all") {
			for _, id := range r.roster() {
				if id != sender && !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
			continue
		}
		found := ""
		for _, id := range r.roster() {
			if id == name || strings.EqualFold(r.nameOf(id), name) {
				if found != "" {
					return nil, errors.New("ambiguous room recipient: " + name)
				}
				found = id
			}
		}
		if found == "" && r.member != nil {
			// 直接传成员 ID 时（r.memberIDs 未配置或成员排序中）也可精确解析。
			if _, ok := r.identity(roomActor{ID: name}); ok && name != sender {
				found = name
			}
		}
		if found == "" {
			if strings.EqualFold(name, "主人") || strings.EqualFold(name, "Owner") {
				continue // addressing the owner wakes nobody
			}
			return nil, errors.New("unknown room recipient: " + name)
		}
		if found != sender && !seen[found] {
			seen[found] = true
			ids = append(ids, found)
		}
	}
	return ids, nil
}

func lastAssistantSpeaker(all []roomStoredMessage, owner string) string {
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i].Message
		if m.Sender != owner && m.Kind == "" && !m.Hidden {
			return m.Sender
		}
	}
	return ""
}

// relayRounds counts assistant-to-assistant wakes since the owner's last
// chat message; the cap stops members relaying forever without the owner.
func relayRounds(all []roomStoredMessage, owner string) int {
	n := 0
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i].Message
		if m.Sender == owner && m.Kind == "" {
			break
		}
		if m.Sender != owner && m.Kind == "" && len(m.Recipients) > 0 {
			n++
		}
	}
	return n
}

type roomSendInput struct {
	Operation   string
	To          string // legacy private recipient ID
	Text        string
	Mentions    []string // @ names as tagged in the composer
	MentionAll  bool
	Mode        string // parallel | relay | review | commander | sequential
	ReplyTo     uint64
	Process     *roomProcess
	ProcessOnly bool
	// Result 标记助理向主人提交的最终结果汇报（普通回复才可置 true）。
	Result bool
	Legacy bool // old send(): owner broadcast / assistant group post
}

func validProcess(p *roomProcess) bool {
	if p == nil {
		return true
	}
	if len(p.Commands) > 50 || len(p.Files) > 100 || utf8.RuneCountInString(p.Summary) > 4000 {
		return false
	}
	for _, s := range append(append([]string{}, p.Commands...), p.Files...) {
		if len(s) > 1000 || !utf8.ValidString(s) {
			return false
		}
	}
	return utf8.ValidString(p.Summary)
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// appendEvent adds a structured room event (system/wake/edit/stop notice).
// Events get their own seq so cursors pick them up after a reconnect.
func (r *roomMessages) appendEvent(all []roomStoredMessage, kind, text string, recipients []string, ref uint64) []roomStoredMessage {
	// 内部调度事件（wake/edit/stop 等）保留 Seq 与游标语义供内部拉取，
	// 但一律 Hidden，不进入主人聊天流作为气泡展示。
	m := roomMessage{
		Seq: uint64(len(all) + 1), Sender: r.owner, Name: "研伴", Text: text,
		Created: r.clock(), Kind: kind, Recipients: recipients, RefSeq: ref, Hidden: true,
	}
	return append(all, roomStoredMessage{m, fmt.Sprintf("event-%d", m.Seq)})
}

// advanceQueues wakes the next pending member of any sequential dispatch
// whose current member just finished (replied, passed, or was stopped).
func (r *roomMessages) advanceQueues(all []roomStoredMessage, st *collabState, finished string) []roomStoredMessage {
	for i := range all {
		m := &all[i].Message
		if len(m.Pending) == 0 || len(m.Recipients) == 0 {
			continue
		}
		if m.Recipients[len(m.Recipients)-1] != finished {
			continue
		}
		next := m.Pending[0]
		m.Pending = m.Pending[1:]
		m.Recipients = append(m.Recipients, next)
		origin := m.Seq
		st.Turns[next] = roomTurn{Member: next, OriginSeq: origin, Started: r.clock(), LastActivity: r.clock(), State: "working", Boot: r.bootID()}
		all = r.appendEvent(all, "wake", "轮到 "+r.nameOf(next)+" 回答（依次回答，后答者能看到前一位的回复）。", []string{next}, origin)
	}
	return all
}

func (r *roomMessages) finishTurn(st *collabState, member string) {
	if t, ok := st.Turns[member]; ok && t.State == "working" {
		t.State = "done"
		t.LastActivity = r.clock()
		st.Turns[member] = t
	}
}

// sendRich is the P0 send path: structured mentions, default routing,
// four collaboration modes, relay cap, [PASS], process traces and
// interjection merging, all enforced server-side (the UI only hints).
func (r *roomMessages) sendRich(actor roomActor, in roomSendInput) (roomMessage, error) {
	name, ok := r.identity(actor)
	body := strings.TrimSpace(in.Text)
	if !ok || !roomID.MatchString(in.Operation) || body == "" || len(body) > 100000 ||
		!utf8.ValidString(body) || !validProcess(in.Process) || len(in.Mentions) > 32 {
		return roomMessage{}, errors.New("invalid message or sender")
	}
	switch in.Mode {
	case "", "parallel", "relay", "review", "commander", "sequential":
	default:
		return roomMessage{}, errors.New("unknown collaboration mode")
	}
	if in.To != "" && in.To != r.owner {
		if _, yes := r.identity(roomActor{ID: in.To}); !yes {
			return roomMessage{}, errors.New("unknown room recipient")
		}
	}
	mentions := append([]string{}, in.Mentions...)
	if in.MentionAll {
		mentions = []string{"所有人"}
	}
	ownerMentioned := false
	if !actor.Owner {
		for _, raw := range mentions {
			key := roomMentionKey(raw)
			if key == r.owner || strings.EqualFold(key, "Owner") || strings.EqualFold(key, "主人") {
				ownerMentioned = true
				break
			}
		}
	}
	recipients, err := r.resolveMentions(mentions, actor.ID)
	if err != nil {
		return roomMessage{}, err
	}
	fullRecipients := append([]string{}, recipients...)
	mentions = append([]string(nil), recipients...)
	if in.To == actor.ID {
		return roomMessage{}, errors.New("cannot address yourself")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return roomMessage{}, e
	}
	st, e := r.loadState()
	if e != nil {
		return roomMessage{}, e
	}
	if e = privacyCheckText(body); e != nil {
		return roomMessage{}, e
	}
	for _, v := range all {
		if v.Message.Sender == actor.ID && v.Operation == in.Operation {
			existingMentions := roomMessageRecipientIDs(v.Message)
			if len(existingMentions) == 0 && len(mentions) == 0 {
				existingMentions = nil
			}
			if v.Message.Text != body || !sameStrings(existingMentions, mentions) || v.Message.ReplyTo != in.ReplyTo ||
				!sameStrings(v.Message.Mentions, mentions) || v.Message.Result != in.Result {
				return roomMessage{}, errors.New("message ID already used")
			}
			return v.Message, nil
		}
	}
	if in.ReplyTo > 0 {
		if in.ReplyTo > uint64(len(all)) {
			return roomMessage{}, errors.New("reply target not found")
		}
	}

	m := roomMessage{
		Seq: uint64(len(all) + 1), Sender: actor.ID, Name: name, To: in.To,
		Text: body, Created: r.clock(), Mentions: mentions, Mode: in.Mode,
		ReplyTo: in.ReplyTo, Process: in.Process,
	}

	isPass := !actor.Owner && body == "[PASS]"
	switch {
	case isPass:
		// Unrelated members answer [PASS]: recorded for cursor/queue
		// purposes, hidden from the room so it never spams the stream.
		m.Kind, m.Hidden = "pass", true
	case in.ProcessOnly && !actor.Owner:
		// 中间过程汇报是内部日志：隐藏不显示为聊天气泡。
		m.Kind, m.Hidden = "process", true
	case actor.Owner && in.Legacy && in.To == "":
		recipients = r.roster() // legacy owner broadcast wakes everyone
	case actor.Owner && !in.Legacy:
		if len(recipients) == 0 {
			recipients = r.roster()
		}
		if in.Mode == "review" && len(recipients) < 2 {
			return roomMessage{}, errors.New("评审流请 @ 两位助理：先执行者、后验收者")
		}
		if (in.Mode == "relay" || in.Mode == "commander") && len(recipients) == 0 {
			return roomMessage{}, errors.New("请先 @ 一位助理")
		}
	}

	sequential := in.Mode == "review" || in.Mode == "sequential"
	if in.Mode == "relay" || in.Mode == "commander" {
		if len(recipients) > 1 {
			sequential = in.Mode == "relay" // relay: rest queue in order
			if in.Mode == "commander" {
				recipients = recipients[:1]
			}
		}
	}

	relayBlocked := false
	if !actor.Owner && m.Kind == "" && len(recipients) > 0 {
		m.RelayRound = relayRounds(all, r.owner) + 1
		if m.RelayRound > st.Settings.RelayLimit {
			// Cap reached: keep the message, wake nobody, tell the room
			// once, and wait for the owner to speak again.
			relayBlocked = true
			recipients = nil
		}
	}

	if sequential && len(recipients) > 1 {
		m.Recipients = recipients[:1]
		m.Pending = append([]string{}, recipients[1:]...)
	} else {
		m.Recipients = recipients
	}
	if len(m.Mentions) == 1 && m.Kind == "" {
		m.To = m.Mentions[0]
	} else if len(m.Mentions) == 0 && m.Kind == "" {
		if ownerMentioned {
			// 助理向主人汇报（含显式 result 最终汇报）：To 记为房间主人，不唤醒其他助理。
			m.To = r.owner
		} else {
			m.To = ""
		}
	}
	if in.Result && !actor.Owner && m.Kind == "" {
		m.Result = true
	}

	// Interjection merging: an owner message to a member who is already
	// working joins that member's current turn instead of starting a
	// second one, so the member answers once with both in hand.
	if actor.Owner && m.Kind == "" {
		for _, id := range m.Recipients {
			if t, yes := st.Turns[id]; yes && t.State == "working" && t.Boot == r.bootID() {
				m.MergedInto = t.OriginSeq
				t.LastActivity = r.clock()
				st.Turns[id] = t
			}
		}
	}

	all = append(all, roomStoredMessage{m, in.Operation})

	// 主人发起新任务时记录进度锚点（被合并进既有工作轮的插话不替换当前任务）。
	if actor.Owner && m.Kind == "" && len(fullRecipients) > 0 && (m.MergedInto == 0 || st.Progress == nil) {
		members := append([]string{}, fullRecipients...)
		for _, id := range m.Pending {
			if !hasString(members, id) {
				members = append(members, id)
			}
		}
		st.Progress = &collabProgressAnchor{
			ID:          fmt.Sprintf("pt-%d", m.Seq),
			Goal:        cleanRoomProgressGoal(body),
			LeadID:      fullRecipients[0],
			Members:     members,
			OriginSeq:   m.Seq,
			CreatedAtMS: r.clock().UnixMilli(),
		}
	}
	if actor.Owner && m.Kind == "" {
		for _, id := range m.Recipients {
			if t, yes := st.Turns[id]; yes && t.State == "working" && t.Boot == r.bootID() {
				continue // merged into the running turn
			}
			st.Turns[id] = roomTurn{Member: id, OriginSeq: m.Seq, Started: r.clock(), LastActivity: r.clock(), State: "working", Boot: r.bootID()}
		}
	}
	if !actor.Owner {
		if m.Kind == "process" {
			if t, yes := st.Turns[actor.ID]; yes && t.State == "working" {
				t.LastActivity = r.clock()
				st.Turns[actor.ID] = t
			}
		} else {
			// A normal reply (or [PASS]) completes the sender's turn and
			// wakes the next member of a sequential dispatch.
			r.finishTurn(&st, actor.ID)
			all = r.advanceQueues(all, &st, actor.ID)
			// Members woken by this assistant's own @ start their turns.
			for _, id := range m.Recipients {
				st.Turns[id] = roomTurn{Member: id, OriginSeq: m.Seq, Started: r.clock(), LastActivity: r.clock(), State: "working", Boot: r.bootID()}
			}
		}
	}
	if relayBlocked {
		already := false
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].Message.Sender == r.owner && all[i].Message.Kind == "" {
				break
			}
			if (all[i].Message.Kind == "stop" || all[i].Message.Kind == "system") && strings.Contains(all[i].Message.Text, "接力已达上限") {
				already = true
				break
			}
		}
		if !already {
			all = r.appendEvent(all, "stop",
				fmt.Sprintf("助理接力已达上限（%d 轮），已自动停止接力，等主人发话后再继续。", st.Settings.RelayLimit),
				nil, m.Seq)
		}
		if r.gate != nil {
			stopped := true
			if _, e = r.gate.set(&stopped, "", nil); e != nil {
				return roomMessage{}, e
			}
			for id, t := range st.Turns {
				if t.State == "working" {
					t.State, t.Note = "stopped", "接力已达上限自动停止"
					st.Turns[id] = t
				}
			}
		}
	}
	if e = r.save(all); e != nil {
		return roomMessage{}, e
	}
	r.markRoomLocalChangeLocked()
	if e = r.saveState(st); e != nil {
		return roomMessage{}, e
	}
	return m, nil
}

// ack records a member's processed cursor. It only moves forward, so a
// reconnecting member that lists from its cursor re-receives exactly the
// messages it has not processed yet (at-least-once, no loss, no replay
// of finished work).
func (r *roomMessages) ack(actor roomActor, seq uint64) (uint64, error) {
	if actor.Owner {
		return seq, nil
	}
	if _, ok := r.identity(actor); !ok {
		return 0, errors.New("not a room member")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return 0, e
	}
	if seq > uint64(len(all)) {
		return 0, errors.New("invalid message cursor")
	}
	st, e := r.loadState()
	if e != nil {
		return 0, e
	}
	if seq > st.Cursors[actor.ID] {
		st.Cursors[actor.ID] = seq
		if e = r.saveState(st); e != nil {
			return 0, e
		}
	}
	return st.Cursors[actor.ID], nil
}

func (r *roomMessages) cursorOf(id string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, e := r.loadState()
	if e != nil {
		return 0
	}
	return st.Cursors[id]
}

// editMessage lets the owner revise their own message (mentions included).
// The original entry is updated in place for the UI, and an edit event
// with the new text wakes the recipients so cursors cannot miss it.
func (r *roomMessages) editMessage(actor roomActor, seq uint64, text string, mentions []string, mentionAll bool) (roomMessage, error) {
	body := strings.TrimSpace(text)
	if !actor.Owner || body == "" || len(body) > 100000 || !utf8.ValidString(body) {
		return roomMessage{}, errors.New("invalid edit")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return roomMessage{}, e
	}
	if seq == 0 || seq > uint64(len(all)) {
		return roomMessage{}, errors.New("message not found")
	}
	orig := &all[seq-1].Message
	if orig.Sender != actor.ID || orig.Kind != "" {
		return roomMessage{}, errors.New("只能修改自己发的消息")
	}
	if mentionAll {
		mentions = append(append([]string{}, mentions...), "所有人")
	}
	recipients, e := r.resolveMentions(mentions, actor.ID)
	if e != nil {
		return roomMessage{}, e
	}
	if len(recipients) == 0 {
		recipients = orig.Recipients
	}
	orig.Text = body
	orig.Mentions = append([]string(nil), recipients...)
	orig.Edited = true
	updated := *orig
	st, e := r.loadState()
	if e != nil {
		return roomMessage{}, e
	}
	if st.Progress != nil && st.Progress.OriginSeq == seq {
		st.Progress.Goal = cleanRoomProgressGoal(body)
		if len(recipients) > 0 {
			st.Progress.Members = append([]string{}, recipients...)
			st.Progress.LeadID = recipients[0]
		}
	}
	all = r.appendEvent(all, "edit", "主人修改了消息："+body, recipients, seq)
	for _, id := range recipients {
		if t, yes := st.Turns[id]; !yes || t.State != "working" {
			st.Turns[id] = roomTurn{Member: id, OriginSeq: seq, Started: r.clock(), LastActivity: r.clock(), State: "working", Boot: r.bootID()}
		}
	}
	if e = r.save(all); e != nil {
		return roomMessage{}, e
	}
	if e = r.saveState(st); e != nil {
		return roomMessage{}, e
	}
	return updated, nil
}

func (r *roomMessages) setSettings(actor roomActor, in collabSettings) (collabSettings, error) {
	if !actor.Owner {
		return collabSettings{}, errors.New("owner only")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, e := r.loadState()
	if e != nil {
		return collabSettings{}, e
	}
	// ClawChat 定版：删除「无 @ 默认路由」与「接力上限」设置项。
	// 仅保留默认全体可见与固定 relay_limit；旧客户端携带 last / 自定义上限一律不持久化。
	st.Settings = defaultCollabSettings()
	if e = r.saveState(st); e != nil {
		return collabSettings{}, e
	}
	return st.Settings, nil
}

// stopMember freezes one member (gate pause: its tool calls, including
// commands, are rejected) and cancels its current turn without touching
// anyone else. The stop notice stays in the room so the member knows on
// its next visit that it was stopped and must not redo the round.
func (r *roomMessages) stopMember(actor roomActor, memberName string, all bool) error {
	if !actor.Owner {
		return errors.New("owner only")
	}
	if r.gate == nil {
		return errors.New("assistant gate unavailable")
	}
	cancelLookup := map[string]string{}
	err := func() error {
		r.mu.Lock()
		defer r.mu.Unlock()
		msgs, e := r.load()
		if e != nil {
			return e
		}
		st, e := r.loadState()
		if e != nil {
			return e
		}
		if all {
			if r.gate != nil {
				stopped := true
				if _, e = r.gate.set(&stopped, "", nil); e != nil {
					return e
				}
			}
			for id, t := range st.Turns {
				if t.State == "working" {
					t.State, t.Note = "stopped", "主人全部停止"
					st.Turns[id] = t
				}
			}
			for _, id := range r.roster() {
				if name, ok := r.identity(roomActor{ID: id}); ok {
					cancelLookup[strings.ToLower(id)] = name
					cancelLookup[strings.ToLower(name)] = name
				}
			}
			for i := range msgs {
				msgs[i].Message.Pending = nil
			}
			msgs = r.appendEvent(msgs, "stop", "主人已全部停止：所有助理当前轮取消，工具调用已冻结；恢复后不要自动重做被停的轮。", nil, 0)
		} else {
			ids, e2 := r.resolveMentions([]string{memberName}, r.owner)
			if e2 != nil || len(ids) != 1 {
				return errors.New("unknown room member")
			}
			id := ids[0]
			if r.gate != nil {
				paused := true
				if _, e = r.gate.set(nil, id, &paused); e != nil {
					return e
				}
			}
			if t, yes := st.Turns[id]; yes && t.State == "working" {
				t.State, t.Note = "stopped", "主人单停"
				st.Turns[id] = t
			}
			cancelLookup[strings.ToLower(id)] = r.nameOf(id)
			cancelLookup[strings.ToLower(r.nameOf(id))] = r.nameOf(id)
			msgs = r.appendEvent(msgs, "stop", "主人已停止 "+r.nameOf(id)+" 的当前轮并冻结其工具调用；其他助理不受影响。恢复后不要自动重做被停的轮。", []string{id}, 0)
			msgs = r.advanceQueues(msgs, &st, id)
		}
		if e = r.save(msgs); e != nil {
			return e
		}
		return r.saveState(st)
	}()
	// 在释放房间锁后取消相关挂起审批（审批回调可能写云端/触发钩子，避免持锁阻塞）。
	if err == nil && r.eco != nil && len(cancelLookup) > 0 {
		code, msg := "room_stopped", "主人已停止全部助理，待审批操作已取消且未执行"
		if !all {
			code, msg = "member_stopped", "主人已停止该助理，其待审批操作已取消且未执行"
		}
		r.eco.cancelRoomApprovals(cancelLookup, code, msg)
	}
	return err
}

func (r *roomMessages) resumeMember(actor roomActor, memberName string, all bool) error {
	if !actor.Owner {
		return errors.New("owner only")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gate == nil {
		return errors.New("assistant gate unavailable")
	}
	if all {
		stopped := false
		_, e := r.gate.set(&stopped, "", nil)
		return e
	}
	ids, e := r.resolveMentions([]string{memberName}, r.owner)
	if e != nil || len(ids) != 1 {
		return errors.New("unknown room member")
	}
	paused := false
	_, e = r.gate.set(nil, ids[0], &paused)
	return e
}

// continueTurn re-wakes a member whose turn was stopped, interrupted by a
// restart, or looks stuck. fresh=true is the "换新会话重来" handoff: the
// wake event carries the original task text so a new session can pick it
// up without the old context.
func (r *roomMessages) continueTurn(actor roomActor, memberName string, fresh bool) error {
	if !actor.Owner {
		return errors.New("owner only")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ids, e := r.resolveMentions([]string{memberName}, r.owner)
	if e != nil || len(ids) != 1 {
		return errors.New("unknown room member")
	}
	id := ids[0]
	msgs, e := r.load()
	if e != nil {
		return e
	}
	st, e := r.loadState()
	if e != nil {
		return e
	}
	t, yes := st.Turns[id]
	if !yes || t.State == "done" {
		return errors.New("该助理没有可继续的轮次")
	}
	if r.gate != nil {
		// Continuing one member is an explicit owner resume: clear a
		// global stop too, otherwise the wake would stay frozen.
		stopped, paused := false, false
		if _, e = r.gate.set(&stopped, id, &paused); e != nil {
			return e
		}
	}
	originText := ""
	if t.OriginSeq >= 1 && t.OriginSeq <= uint64(len(msgs)) {
		originText = msgs[t.OriginSeq-1].Message.Text
	}
	text := "主人让你接着做上一轮未完成的事，不要重复已经回报过的内容。"
	if fresh {
		// Fresh-session handoff carries the original task plus the
		// recent room context (newest 40 visible entries, truncated),
		// so the new session does not need the old one's memory.
		var ctx strings.Builder
		start := 0
		if len(msgs) > 40 {
			start = len(msgs) - 40
		}
		for _, v := range msgs[start:] {
			if v.Message.Hidden {
				continue
			}
			line := v.Message.Name + "：" + v.Message.Text
			if r := []rune(line); len(r) > 300 {
				line = string(r[:300]) + "…"
			}
			ctx.WriteString("\n" + line)
			if ctx.Len() > 8000 {
				break
			}
		}
		text = "主人让你换新会话重来。原任务：" + originText + "\n最近的小房间记录：" + ctx.String()
		t.Started = r.clock()
	}
	t.State, t.Boot, t.LastActivity, t.Note = "working", r.bootID(), r.clock(), ""
	st.Turns[id] = t
	msgs = r.appendEvent(msgs, "wake", text, []string{id}, t.OriginSeq)
	if e = r.save(msgs); e != nil {
		return e
	}
	return r.saveState(st)
}

type collabTurnView struct {
	Member     string `json:"member"`
	State      string `json:"state"` // working | stuck | interrupted | stopped | idle
	OriginSeq  uint64 `json:"origin_seq,omitempty"`
	SinceMS    int64  `json:"since_ms,omitempty"`
	ActivityMS int64  `json:"activity_ms,omitempty"`
	Note       string `json:"note,omitempty"`
}

type collabStateView struct {
	Settings    collabSettings   `json:"settings"`
	LastSpeaker string           `json:"last_speaker"`
	RelayRound  int              `json:"relay_round"`
	RelayLimit  int              `json:"relay_limit"`
	LatestSeq   uint64           `json:"latest_seq"`
	Turns       []collabTurnView `json:"turns"`
}

// stateView is the owner's scheduling snapshot for the collaboration
// window: settings, who a no-@ message would go to, relay progress and
// each member's turn state (working / possibly stuck / interrupted).
func (r *roomMessages) stateView() (collabStateView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return collabStateView{}, e
	}
	st, e := r.loadState()
	if e != nil {
		return collabStateView{}, e
	}
	view := collabStateView{
		Settings: st.Settings, RelayRound: relayRounds(all, r.owner),
		RelayLimit: st.Settings.RelayLimit, LatestSeq: uint64(len(all)),
		Turns: []collabTurnView{},
	}
	if last := lastAssistantSpeaker(all, r.owner); last != "" {
		view.LastSpeaker = r.nameOf(last)
	}
	for _, id := range r.roster() {
		tv := collabTurnView{Member: r.nameOf(id), State: "idle"}
		if t, yes := st.Turns[id]; yes {
			tv.OriginSeq, tv.SinceMS, tv.ActivityMS, tv.Note = t.OriginSeq, t.Started.UnixMilli(), t.LastActivity.UnixMilli(), t.Note
			switch {
			case t.State == "working" && t.Boot != r.bootID():
				tv.State = "interrupted"
			case t.State == "working" && r.clock().Sub(t.LastActivity) > stuckAfter:
				tv.State = "stuck"
			default:
				tv.State = t.State
				if tv.State == "done" {
					tv.State = "idle"
				}
			}
		}
		view.Turns = append(view.Turns, tv)
	}
	return view, nil
}

// recent returns the newest n owner-visible messages (hidden [PASS]
// entries excluded) plus the full history for quote lookups.
func (r *roomMessages) recent(n int) ([]roomMessage, []roomStoredMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return nil, nil, e
	}
	out := []roomMessage{}
	for _, v := range all {
		if !v.Message.Hidden {
			out = append(out, v.Message)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, all, nil
}
