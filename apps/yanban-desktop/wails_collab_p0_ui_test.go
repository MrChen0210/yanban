package main

import (
	"os"
	"strings"
	"testing"
)

// Contract test for the collaboration-window P0 UI: @ whole-tag editor,
// recipient hint, default-route/relay settings, turn bar with
// stop/continue/retry, reply/edit/quote/process rendering. Mechanisms
// adapted from Lenka0605/ClawChat (PolyForm Noncommercial 1.0.0).
func TestCollabP0UIContract(t *testing.T) {
	index, e := os.ReadFile("ui/index.html")
	if e != nil {
		t.Fatal(e)
	}
	bridge, e := os.ReadFile("ui/wails-room-bridge.js")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{
		`id="collabInput" contenteditable="true"`, // @ tag editor, not a textarea
		`id="collabRecipient"`,                    // who this message goes to, above the box
		`id="collabRoute"`, `value="last"`, `value="sequential"`, `value="specified"`,
		`id="collabRelayLimit"`, `id="collabStopAll"`, `id="collabTurns"`,
		"collabMentionNode", "data-collab-mention", // whole tags, click tag to @ again
		"collabComposerMentions", "mention_all", "reply_to",
		"data-collab-reply", "data-collab-edit", "data-collab-jump",
		"collabProcessHtml", "已合并进当前轮",
		"让它接着做", "换新会话重来", "可能卡住了",
		"接着上一位", "@所有人",
		"Lenka0605/ClawChat", "PolyForm Noncommercial",
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	for _, want := range []string{
		"collab_edit", "collab_set_settings", "collab_turn_action",
		"mentions:", "mention_all:", "reply_to:",
		"Lenka0605/ClawChat",
	} {
		if !strings.Contains(string(bridge), want) {
			t.Errorf("wails-room-bridge.js missing %q", want)
		}
	}
	notices, e := os.ReadFile("THIRD_PARTY_NOTICES.md")
	if e != nil || !strings.Contains(string(notices), "PolyForm Noncommercial License 1.0.0") {
		t.Fatal("third-party license notice missing", e)
	}
}
