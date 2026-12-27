package main

import (
	"os"
	"strings"
	"testing"
)

// 主人定（2026-12-27）：助理只需要点「连接」生成提示词，MCP 那些不需要了。
// 引导页和设置·助理都一样：不出现 MCP 文案/地址字段/复制 URL 按钮，
// 只留连接 + 复制提示词 + 允许连接。
func TestAssistantConnectPromptOnlyContract(t *testing.T) {
	for _, file := range []string{"ui/index.html", "ui/wails-room-bridge.js", "ui/pairing.js"} {
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		text := string(body)
		for _, stale := range []string{
			"云端远程 MCP",
			"远程 MCP URL",
			"Add custom MCP server",
			"chatgpt.com/plugins",
			"No authentication",
			"复制远程 MCP URL",
			"MCP 地址",
			"自定义助理（MCP）",
			"本地 MCP",
			"asstGuideCustomUrl",
			"asstCustomUrl",
			"asstGuideCopyRemote",
			"asstCopyRemote",
		} {
			if strings.Contains(text, stale) {
				t.Errorf("%s still contains removed MCP UI copy %q", file, stale)
			}
		}
	}
	index, e := os.ReadFile("ui/index.html")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{
		"点上方助理的「连接」生成提示词，复制发给助理",
		"选一个助理，点「连接」生成提示词，复制发给助理",
		`id="asstGuideCopyBtn">复制提示词`,
		`id="asstCopyBtn">复制提示词`,
		`id="asstGenBtn">连接`,
	} {
		if !strings.Contains(string(index), want) {
			t.Errorf("ui/index.html missing simplified assistant copy %q", want)
		}
	}
	css, e := os.ReadFile("ui/guide-settings.css")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"手机引导页", ".setup-foot .setup-finish{flex:1 1 180px"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("ui/guide-settings.css missing mobile guide rule %q", want)
		}
	}
}
