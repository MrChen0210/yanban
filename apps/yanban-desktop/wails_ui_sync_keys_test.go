package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// 协调助理配置、归档标记、Bot 工坊模板库通过 ui_state 随桌面↔云端快照跨设备同步：
// 前端 cloud-sync-bridge.js 的白名单与 Go allowedUIKey 必须一致，避免一边放行一边丢弃。
func TestUISnapshotWhitelistSyncsLeadsArchiveAndBotHub(t *testing.T) {
	exact := []string{
		"yanban-default-lead",
		"yanban-archive-projects-v1",
		"yanban-archive-winflags-v1",
		"yanban-archive-convflags-v1",
		"yanban-global-bots-v1",
	}
	for _, k := range exact {
		if !allowedUIKey(k) {
			t.Fatalf("allowedUIKey(%q) = false, want true", k)
		}
	}
	for _, k := range []string{"yanban-project-lead-p1", "yanban-project-lead-proj-abc"} {
		if !allowedUIKey(k) {
			t.Fatalf("allowedUIKey(%q) = false, want true", k)
		}
	}
	// 非白名单键（登录态/同步时间戳/临时状态）绝不能进入同步快照。
	for _, k := range []string{"yanban-miniapp-last-sync", "yb-gh-oauth-client-id", "yanban-theme", "yanban-default-lead-x"} {
		if allowedUIKey(k) {
			t.Fatalf("allowedUIKey(%q) = true, want false", k)
		}
	}

	// 真实 JSON 值能通过清洗保留，结构不被破坏。
	raw := map[string]string{
		"yanban-default-lead":         `{"id":"muse","name":"Muse"}`,
		"yanban-project-lead-p1":      `{"id":"dot","name":"Dot"}`,
		"yanban-archive-projects-v1":  `{"p1":1767200000000}`,
		"yanban-archive-winflags-v1":  `{"p1|w1":{"a":1767200000000,"p":0}}`,
		"yanban-archive-convflags-v1": `{"c1":{"t":"重命名","a":0,"p":0}}`,
		"yanban-global-bots-v1":       `[{"id":"gbot-1","name":"文献调研","role":"文献调研","permission":"confirm","skills":["lab-helper"]}]`,
		"yanban-unknown-key":          `{"x":1}`,
	}
	clean := sanitizeUIMap(raw)
	for k := range raw {
		_, kept := clean[k]
		if k == "yanban-unknown-key" {
			if kept {
				t.Fatalf("unknown key should be dropped: %v", clean)
			}
			continue
		}
		if !kept {
			t.Fatalf("key %q should be kept after sanitize: %v", k, clean)
		}
	}
	if !strings.Contains(clean["yanban-global-bots-v1"], "lab-helper") {
		t.Fatalf("bot hub payload lost fields: %s", clean["yanban-global-bots-v1"])
	}

	// 前端脚本白名单与 Go 端保持一致。
	data, err := os.ReadFile("ui/cloud-sync-bridge.js")
	if err != nil {
		t.Fatalf("read cloud-sync-bridge.js: %v", err)
	}
	js := string(data)
	for _, k := range append(exact, "yanban-project-lead-") {
		if !strings.Contains(js, "'"+k+"'") {
			t.Fatalf("cloud-sync-bridge.js missing whitelist key %q", k)
		}
	}
	if !regexp.MustCompile(`reload\(\)`).MatchString(js) {
		t.Fatalf("cloud-sync-bridge.js should refresh BotHub after sync")
	}
}
