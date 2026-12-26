package main

import (
	"os"
	"strings"
	"testing"
)

// Dot 是 ChatGPT 云端：把接入提示词粘进聊天让它自己联网初始化 MCP，
// 会被 ChatGPT 云端出站拦截（403），根本调不到 pair。接入文案必须写清
// 先在网页版连接器里添加 URL（chatgpt.com/plugins），手机 App 不能添加。
func TestDotMcpInstructionContract(t *testing.T) {
	for _, file := range []string{"ui/index.html", "ui/wails-room-bridge.js", "ui/pairing.js"} {
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		for _, want := range []string{
			"chatgpt.com/plugins",
			"Add custom MCP server",
			"No authentication",
			"403",
			"手机 App 不能添加",
		} {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s missing Dot MCP guidance %q", file, want)
			}
		}
		for _, stale := range []string{"8 位配对码", "生成二维码"} {
			if strings.Contains(string(body), stale) {
				t.Errorf("%s still contains stale pairing copy %q", file, stale)
			}
		}
	}
}
