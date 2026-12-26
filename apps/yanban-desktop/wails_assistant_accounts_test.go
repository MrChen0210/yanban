package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type fakeAccountModel struct{ got []chatMessage }

func (f *fakeAccountModel) reply(_ context.Context, messages []chatMessage) (string, error) {
	f.got = messages
	return "直聊回复", nil
}

func TestAssistantAccountsIsolationAndDirectChat(t *testing.T) {
	dir := t.TempDir()
	accounts := &assistantAccounts{dir: dir}
	fake := &fakeAccountModel{}
	accounts.modelFor = func(endpoint, key, model string) (chatModel, error) {
		if key != "test-key" {
			t.Fatalf("key not decrypted for direct chat")
		}
		return fake, nil
	}
	var launched []string
	accounts.launch = func(account assistantAccount, profileDir string) error {
		launched = append(launched, account.ID+"|"+profileDir+"|"+account.WebURL)
		return nil
	}
	call := func(body string, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "/migration/assistant-accounts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		accounts.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s -> %d %s", body, rec.Code, rec.Body)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	// Windows DPAPI is required for key storage; skip key path elsewhere.
	created := call(`{"action":"add","platform":"muse","name":"我的 Muse"}`, 200)
	id := created["id"].(string)
	if created["web_url"] != "https://muse.ai/" || created["has_key"] != false {
		t.Fatal(created)
	}
	call(`{"action":"add","platform":"muse","name":"我的 Muse"}`, 409)
	call(`{"action":"open","id":"`+id+`"}`, 200)
	if len(launched) != 1 || !strings.Contains(launched[0], filepath.Join("account-profiles", id)) {
		t.Fatal(launched)
	}
	// No API config: direct chat must say so, not fake a reply.
	call(`{"action":"chat","id":"`+id+`","text":"你好"}`, 409)

	withKey := call(`{"action":"add","platform":"custom","name":"API 号","endpoint":"https://example.com/v1/chat/completions","model":"m1","key":"test-key"}`, 200)
	chat := call(`{"action":"chat","id":"`+withKey["id"].(string)+`","text":"你好"}`, 200)
	if chat["reply"] != "直聊回复" || len(fake.got) != 1 {
		t.Fatal(chat, fake.got)
	}
	listed := call(`{"action":"list"}`, 200)
	if len(listed["accounts"].([]any)) != 2 {
		t.Fatal(listed)
	}
	// Key must never appear in list output.
	raw, _ := json.Marshal(listed)
	if strings.Contains(string(raw), "test-key") {
		t.Fatal("key leaked in account list")
	}
	call(`{"action":"remove","id":"`+id+`"}`, 200)
}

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
	enabled := desktop(`{"action":"enable","tier":"read","port":19739}`)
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
	// Read tier: write tools rejected.
	write := rpc(token, "tools/call", `{"name":"yanban_memory_write","arguments":{"text":"x"}}`)
	if !strings.Contains(write["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "只读档") {
		t.Fatal(write)
	}
	desktop(`{"action":"tier","tier":"dispatch"}`)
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
