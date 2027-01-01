package main

// P0 collaboration scheduling tests. Mechanisms adapted from
// Lenka0605/ClawChat (PolyForm Noncommercial 1.0.0); see
// wails_collab_p0.go header and THIRD_PARTY_NOTICES.md.

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func p0Room(t *testing.T) (*roomMessages, roomActor, roomActor, roomActor) {
	t.Helper()
	dir := t.TempDir()
	registry := map[string]string{"muse-id": "Muse", "dot-id": "Dot"}
	r := &roomMessages{
		path: filepath.Join(dir, "room.json"), owner: "desktop-owner",
		member:    func(id string) (string, bool) { n, ok := registry[id]; return n, ok },
		memberIDs: func() []string { return []string{"muse-id", "dot-id"} },
		gate:      &roomGate{path: filepath.Join(dir, "gate.json")},
		boot:      "boot-test",
	}
	return r, roomActor{"desktop-owner", true}, roomActor{"muse-id", false}, roomActor{"dot-id", false}
}

func p0Send(t *testing.T, r *roomMessages, a roomActor, in roomSendInput) roomMessage {
	t.Helper()
	m, e := r.sendRich(a, in)
	if e != nil {
		t.Fatal(in.Text, e)
	}
	return m
}

func TestCollabP0DefaultRouteAll(t *testing.T) {
	r, owner, muse, dot := p0Room(t)
	// Nobody has spoken: no-@ wakes everyone.
	m := p0Send(t, r, owner, roomSendInput{Operation: "o1", Text: "合了发"})
	if len(m.Recipients) != 2 {
		t.Fatalf("first no-@ should wake all, got %v", m.Recipients)
	}
	p0Send(t, r, muse, roomSendInput{Operation: "m1", Text: "Muse 回复"})
	// 无 @ 始终广播，上一位发言者不改变默认路由。
	m = p0Send(t, r, owner, roomSendInput{Operation: "o2", Text: "继续"})
	if len(m.Recipients) != 2 {
		t.Fatalf("no-@ should wake all, got %v", m.Recipients)
	}
	// @所有人 wakes everyone again; explicit @ wakes only that member.
	m = p0Send(t, r, owner, roomSendInput{Operation: "o3", Text: "@所有人 对一下", MentionAll: true})
	if len(m.Recipients) != 2 {
		t.Fatalf("@所有人 should wake all, got %v", m.Recipients)
	}
	m = p0Send(t, r, owner, roomSendInput{Operation: "o4", Text: "@Dot 你来", Mentions: []string{"Dot"}})
	if len(m.Recipients) != 1 || m.Recipients[0] != dot.ID {
		t.Fatalf("@Dot should wake only Dot, got %v", m.Recipients)
	}
	if _, e := r.sendRich(owner, roomSendInput{Operation: "o5", Text: "@不存在 在吗", Mentions: []string{"不存在"}}); e == nil {
		t.Fatal("unknown mention silently accepted")
	}
	if len(m.Mentions) != 1 || m.Mentions[0] != dot.ID {
		t.Fatalf("not stored as ID: %+v", m)
	}
	for _, actor := range []roomActor{dot, muse} {
		page, err := r.page(actor, m.Seq-1)
		if err != nil || (len(page.Messages) > 0) != (actor.ID == dot.ID) {
			t.Fatalf("wrong recipient after reload: %+v %v", page, err)
		}
	}
	// set_settings 不能恢复已删除的路由/上限设置。
	if _, e := r.setSettings(owner, collabSettings{DefaultRoute: routeSpecified, SpecifiedName: "Dot", RelayLimit: 2}); e != nil {
		t.Fatal(e)
	}
	m = p0Send(t, r, owner, roomSendInput{Operation: "o6", Text: "没点名"})
	if len(m.Recipients) != 2 {
		t.Fatalf("no-@ should stay broadcast after set_settings, got %v", m.Recipients)
	}
}

func TestCollabP0SequentialAndReviewAdvance(t *testing.T) {
	r, owner, muse, dot := p0Room(t)
	m := p0Send(t, r, owner, roomSendInput{
		Operation: "o1", Text: "@Muse @Dot 评审", Mentions: []string{"Muse", "Dot"}, Mode: "review",
	})
	if len(m.Recipients) != 1 || m.Recipients[0] != muse.ID || len(m.Pending) != 1 || m.Pending[0] != dot.ID {
		t.Fatalf("review should wake executor first, queue reviewer: %+v", m)
	}
	// Executor replies -> reviewer is woken by a wake event.
	p0Send(t, r, muse, roomSendInput{Operation: "m1", Text: "初稿好了", ReplyTo: m.Seq})
	page, e := r.page(dot, m.Seq)
	if e != nil {
		t.Fatal(e)
	}
	woke := false
	for _, msg := range page.Messages {
		if msg.Kind == "wake" && len(msg.Recipients) == 1 && msg.Recipients[0] == dot.ID && msg.RefSeq == m.Seq {
			woke = true
		}
	}
	if !woke {
		t.Fatalf("reviewer not woken after executor reply: %+v", page.Messages)
	}
	view, e := r.stateView()
	if e != nil {
		t.Fatal(e)
	}
	for _, tv := range view.Turns {
		if tv.Member == "Dot" && tv.State != "working" {
			t.Fatalf("Dot turn should be working, got %+v", tv)
		}
	}
	if _, e := r.sendRich(owner, roomSendInput{Operation: "o2", Text: "@Muse 评审", Mentions: []string{"Muse"}, Mode: "review"}); e == nil {
		t.Fatal("review with one member accepted")
	}
}

func TestCollabP0RelayCapAndPass(t *testing.T) {
	r, owner, muse, dot := p0Room(t)
	p0Send(t, r, owner, roomSendInput{Operation: "o1", Text: "@Muse @Dot 开始", Mentions: []string{"Muse", "Dot"}})
	var lastRelay roomMessage
	for i := 0; i < defaultRelayLimit; i++ {
		sender, target := muse, "Dot"
		if i%2 == 1 {
			sender, target = dot, "Muse"
		}
		lastRelay = p0Send(t, r, sender, roomSendInput{Operation: fmt.Sprintf("relay-%d", i), Text: "@" + target + " 接力", Mentions: []string{target}})
		if len(lastRelay.Recipients) != 1 || lastRelay.RelayRound != i+1 {
			t.Fatalf("relay round %d should wake target: %+v", i+1, lastRelay)
		}
	}
	c := p0Send(t, r, muse, roomSendInput{Operation: "m-over-cap", Text: "@Dot 接力超限", Mentions: []string{"Dot"}})
	if len(c.Recipients) != 0 {
		t.Fatalf("relay over cap must wake nobody, got %v", c.Recipients)
	}
	_, all, e := r.recent(50)
	if e != nil {
		t.Fatal(e)
	}
	notices := 0
	for _, v := range all {
		msg := v.Message
		if msg.Kind == "stop" && strings.Contains(msg.Text, "接力已达上限") {
			notices++
			if !msg.Hidden {
				t.Fatalf("stop notice must be hidden from chat bubbles: %+v", msg)
			}
		}
	}
	if notices != 1 {
		t.Fatalf("expected one relay-cap notice, got %d", notices)
	}
	if !r.gate.state().Stopped {
		t.Fatal("relay cap should close global gate")
	}
	if e := r.resumeMember(owner, "", true); e != nil {
		t.Fatal(e)
	}
	// Owner speaking resets the relay.
	p0Send(t, r, owner, roomSendInput{Operation: "o2", Text: "@Muse 再来", Mentions: []string{"Muse"}})
	d := p0Send(t, r, muse, roomSendInput{Operation: "m3", Text: "@Dot 接力", Mentions: []string{"Dot"}})
	if len(d.Recipients) != 1 {
		t.Fatal("relay should resume after owner speaks")
	}
	// [PASS] is hidden from the room and from other members.
	p := p0Send(t, r, dot, roomSendInput{Operation: "d2", Text: "[PASS]"})
	if !p.Hidden || p.Kind != "pass" {
		t.Fatalf("PASS not hidden: %+v", p)
	}
	msgs, _, _ := r.recent(50)
	for _, msg := range msgs {
		if msg.Seq == p.Seq {
			t.Fatal("PASS leaked into owner stream")
		}
	}
	page, _ := r.page(muse, p.Seq-1)
	for _, msg := range page.Messages {
		if msg.Seq == p.Seq {
			t.Fatal("PASS leaked to other member")
		}
	}
}

func TestCollabP0ReplyInterjectProcessEdit(t *testing.T) {
	r, owner, muse, dot := p0Room(t)
	first := p0Send(t, r, muse, roomSendInput{Operation: "m1", Text: "Muse 的结论"})
	// reply_to 仅记录引用，无 @ 时收件人仍是默认全体。
	m := p0Send(t, r, owner, roomSendInput{Operation: "o1", Text: "展开说说", ReplyTo: first.Seq})
	if len(m.Recipients) != 2 || m.ReplyTo != 1 {
		t.Fatalf("reply_to must not change recipients, got %+v", m)
	}
	// Owner interjects while Muse works: merged into the same turn.
	m2 := p0Send(t, r, owner, roomSendInput{Operation: "o2", Text: "@Muse 顺便带上数据", Mentions: []string{"Muse"}})
	if m2.MergedInto != m.Seq {
		t.Fatalf("interjection should merge into turn %d, got %d", m.Seq, m2.MergedInto)
	}
	// Process trace does not finish the turn; final reply carries process.
	p0Send(t, r, muse, roomSendInput{Operation: "m2", Text: "正在跑命令", ProcessOnly: true,
		Process: &roomProcess{Commands: []string{"go test ./..."}, Summary: "验证中"}})
	view, _ := r.stateView()
	for _, tv := range view.Turns {
		if tv.Member == "Muse" && tv.State != "working" {
			t.Fatalf("process update must not finish turn: %+v", tv)
		}
	}
	final := p0Send(t, r, muse, roomSendInput{Operation: "m3", Text: "做完了", ReplyTo: m.Seq,
		Process: &roomProcess{Files: []string{"wails_collab_p0.go"}, Summary: "已落地"}})
	if final.Process == nil || len(final.Process.Files) != 1 {
		t.Fatal("process trace lost")
	}
	view, _ = r.stateView()
	for _, tv := range view.Turns {
		if tv.Member == "Muse" && tv.State != "idle" {
			t.Fatalf("final reply should finish turn: %+v", tv)
		}
	}
	_ = dot
	// Editing own message updates it and wakes recipients via edit event.
	edited, e := r.editMessage(owner, m2.Seq, "@Dot 改派给你", []string{"Dot"}, false)
	if e != nil || !edited.Edited || edited.Text != "@Dot 改派给你" {
		t.Fatal(edited, e)
	}
	page, _ := r.page(dot, m2.Seq)
	found := false
	for _, msg := range page.Messages {
		if msg.Kind == "edit" && msg.RefSeq == m2.Seq && len(msg.Recipients) == 1 && msg.Recipients[0] == dot.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("edit event did not wake Dot")
	}
	if _, e := r.editMessage(owner, first.Seq, "改别人的", nil, false); e == nil {
		t.Fatal("editing another member's message accepted")
	}
}

func TestCollabP0AckCursorStopStuckResume(t *testing.T) {
	r, owner, muse, dot := p0Room(t)
	now := time.Now().UTC()
	r.now = func() time.Time { return now }
	m := p0Send(t, r, owner, roomSendInput{Operation: "o1", Text: "@Muse 干活", Mentions: []string{"Muse"}})
	// Ack only moves forward; unacked work is re-delivered from cursor.
	if got, e := r.ack(muse, m.Seq); e != nil || got != m.Seq {
		t.Fatal(got, e)
	}
	if got, _ := r.ack(muse, 0); got != m.Seq {
		t.Fatalf("ack moved backwards to %d", got)
	}
	if _, e := r.ack(muse, 999); e == nil {
		t.Fatal("ack beyond history accepted")
	}
	// Two minutes without activity reads as possibly stuck.
	now = now.Add(3 * time.Minute)
	view, _ := r.stateView()
	stuck := false
	for _, tv := range view.Turns {
		if tv.Member == "Muse" && tv.State == "stuck" {
			stuck = true
		}
	}
	if !stuck {
		t.Fatalf("turn should read stuck: %+v", view.Turns)
	}
	// Single stop freezes only Muse (gate), Dot unaffected.
	if e := r.stopMember(owner, "Muse", false); e != nil {
		t.Fatal(e)
	}
	if r.gate.blocked(muse.ID) == "" {
		t.Fatal("single stop did not freeze Muse tool calls")
	}
	if r.gate.blocked(dot.ID) != "" {
		t.Fatal("single stop froze Dot too")
	}
	// Continue re-wakes and unfreezes.
	if e := r.continueTurn(owner, "Muse", false); e != nil {
		t.Fatal(e)
	}
	if r.gate.blocked(muse.ID) != "" {
		t.Fatal("continue did not unfreeze Muse")
	}
	// A turn left working by a previous boot reads interrupted.
	r2 := &roomMessages{path: r.path, owner: r.owner, member: r.member, memberIDs: r.memberIDs, gate: r.gate, boot: "boot-next"}
	view, _ = r2.stateView()
	interrupted := false
	for _, tv := range view.Turns {
		if tv.Member == "Muse" && tv.State == "interrupted" {
			interrupted = true
		}
	}
	if !interrupted {
		t.Fatalf("previous-boot turn should read interrupted: %+v", view.Turns)
	}
	if e := r2.continueTurn(owner, "Muse", true); e != nil {
		t.Fatal(e)
	}
	// Stop-all freezes everyone and clears sequential queues.
	if e := r.stopMember(owner, "", true); e != nil {
		t.Fatal(e)
	}
	if r.gate.blocked(dot.ID) == "" {
		t.Fatal("stop-all did not freeze Dot")
	}
	if e := r.resumeMember(owner, "", true); e != nil {
		t.Fatal(e)
	}
}
