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
		`<textarea class="collab-input" id="collabInput"`, // 原生 textarea：WebView2 下 contenteditable 中文 IME 候选窗失锚
		`id="collabRecipient"`,                            // who this message goes to, above the box
		`id="collabTurns"`,
		`src="ime-anchor.js`,                                    // WebView2 窗口几何变化后 IME 候选窗锚点护栏
		"collabSetText", "collabGetText", "data-collab-mention", // 点气泡 @ 标签回填输入框
		"collabComposerMentions", "mention_all", "reply_to",
		"data-collab-reply", "data-collab-edit", "data-collab-jump",
		"collabProcessHtml",
		"@所有人",
		"Lenka0605/ClawChat", "PolyForm Noncommercial",
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// 2026-12-31 主人定：不要急停功能（助理急停行与协作栏「全部停止」已移除），旧兜底文案随流程改版下线。
	for _, stale := range []string{`id="collabStopAll"`, "发给所有人", "已合并进当前轮", "让它接着做", "换新会话重来", "可能卡住了"} {
		if strings.Contains(string(index), stale) {
			t.Errorf("index.html should not contain removed stop-all/legacy text %q", stale)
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
