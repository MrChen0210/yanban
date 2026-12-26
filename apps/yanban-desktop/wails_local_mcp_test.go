package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMCPGateAndWhitelist(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	pairing := newRoomPairController(&roomFakeRelay{}, room, func(roomPairBinding, bool) error { return nil })
	pairing.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	pairing.gate = &roomGate{path: filepath.Join(dir, "gate.json")}
	mcp := &localMCP{dir: dir, room: room, pairing: pairing}

	desktop := func(body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/migration/local-mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mcp.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s -> %d %s", body, rec.Code, rec.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	if desktop(`{"action":"status"}`)["enabled"] != false {
		t.Fatal("local MCP must default off")
	}
	// No permission tiers: enabling grants every tool (full access).
	enabled := desktop(`{"action":"enable","port":19739}`)
	token := enabled["token"].(string)
	defer desktop(`{"action":"disable"}`)

	rpc := func(token, method, params string) map[string]any {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		req.Host = "127.0.0.1:19739"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mcp.handle(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		out["_code"] = float64(rec.Code)
		return out
	}
	if rpc("", "tools/list", `{}`)["_code"] != float64(401) {
		t.Fatal("unauthenticated local MCP accepted")
	}
	if rpc(token, "tools/list", `{}`)["result"] == nil {
		t.Fatal("tools/list failed")
	}
	// Write tools work immediately; the old tier action is a no-op.
	desktop(`{"action":"tier","tier":"read"}`)
	ok := rpc(token, "tools/call", `{"name":"yanban_memory_write","arguments":{"text":"本地记忆"}}`)
	if ok["result"].(map[string]any)["isError"] != false {
		t.Fatal(ok)
	}
	// Token is stored hashed only.
	cfg := mcp.loadConfig()
	if cfg.TokenSHA == token || strings.Contains(cfg.TokenSHA, token) {
		t.Fatal("token stored in plain text")
	}
}
