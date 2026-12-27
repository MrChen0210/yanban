package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 接口权限开关已删除：旧配置 tier=read 也不能再拦截写入/派活类工具；
// 输出必须脱敏（不出现路径、token、绑定信息）。
func TestLocalMCPAllToolsAllowedAndWhitelisted(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	c := newRoomPairController(&roomFakeRelay{}, room, func(roomPairBinding, bool) error { return nil })
	c.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	m := &localMCP{dir: dir, room: room, pairing: c}
	token := "mcp-test-token"
	sum := sha256.Sum256([]byte(token))
	cfg, _ := json.Marshal(map[string]any{"enabled": true, "port": 19733, "tier": "read", "token_sha256": hex.EncodeToString(sum[:])})
	if e := os.WriteFile(filepath.Join(dir, "local-mcp.json"), cfg, 0600); e != nil {
		t.Fatal(e)
	}
	call := func(method string, params string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Host = "127.0.0.1:19733"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		m.handle(w, r)
		return w
	}
	// 1. 旧 read 档配置仍放行写工具，并真正写入共享记忆。
	w := call("tools/call", `{"name":"yanban_memory_write","arguments":{"text":"MCP 写入的记忆"}}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Fatalf("write tool was blocked: %d %s", w.Code, w.Body.String())
	}
	all, e := c.memory.list()
	if e != nil || len(all) != 1 || all[0].Text != "MCP 写入的记忆" {
		t.Fatal(all, e)
	}
	// 2. 状态与列表返回脱敏白名单。
	w = call("tools/call", `{"name":"yanban_status","arguments":{}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "assistants_bound") {
		t.Fatal(w.Body.String())
	}
	if strings.Contains(w.Body.String(), dir) || strings.Contains(w.Body.String(), token) {
		t.Fatal("whitelist leaked local path or token")
	}
	// 3. /migration/local-mcp action=tier 对旧 read/dispatch 都接受且强制全部放开。
	for _, tier := range []string{"read", "dispatch"} {
		r := httptest.NewRequest("POST", "/migration/local-mcp", strings.NewReader(`{"action":"tier","tier":"`+tier+`"}`))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		m.desktop(http.NotFoundHandler()).ServeHTTP(rec, r)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"all_tools_allowed":true`) {
			t.Fatalf("tier %s: %d %s", tier, rec.Code, rec.Body.String())
		}
	}
}