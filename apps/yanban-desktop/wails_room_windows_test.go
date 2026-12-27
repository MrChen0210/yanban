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

func TestAssistantWindowsToolsFlow(t *testing.T) {
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.models["compatible"] = staticChatModel{text: "真实模型回复"}
	win := &assistantWindows{chat: chat, path: filepath.Join(dir, "assistant-windows.json")}
	// Synchronous dispatch for deterministic tests.
	win.run = func(ctx context.Context, q chatRequest) {
		if _, e := chat.performSend(ctx, q); e != nil {
			t.Error(e)
		}
	}
	call := func(tool, args string) map[string]any {
		t.Helper()
		v, handled, e := win.invoke(tool, json.RawMessage(args))
		if !handled || e != nil {
			t.Fatalf("%s handled=%v err=%v", tool, handled, e)
		}
		return v.(map[string]any)
	}
	created := call("new_window", `{"prompt":"写一份提纲","request_id":"req-1"}`)
	taskID, ok := created["task_id"].(int)
	if !ok || taskID < 1 || created["model"] != "compatible" {
		t.Fatal(created)
	}
	// Retry with the same request_id must not dispatch again.
	again := call("new_window", `{"prompt":"写一份提纲","request_id":"req-1"}`)
	if again["task_id"] != taskID || again["deduplicated"] != true {
		t.Fatal(again)
	}
	if _, _, e := win.invoke("new_window", json.RawMessage(`{"prompt":"别的","request_id":"req-1"}`)); e == nil {
		t.Fatal("request_id reuse with different prompt accepted")
	}
	// Unmigrated selections must fail honestly, not be ignored.
	if _, _, e := win.invoke("new_window", json.RawMessage(`{"prompt":"x","request_id":"req-2","expert_id":"e1"}`)); e == nil {
		t.Fatal("expert selection silently ignored")
	}
	result := call("read_result", `{"task_id":1}`)
	if result["status"] != "completed" || !strings.Contains(result["result"].(string), "真实模型回复") {
		t.Fatal(result)
	}
	waited := call("wait_complete", `{"task_id":1,"timeout_ms":1000}`)
	if waited["status"] != "completed" {
		t.Fatal(waited)
	}
	call("send_instruction", `{"task_id":1,"prompt":"再展开一点","request_id":"req-3"}`)
	result = call("read_result", `{"task_id":1}`)
	if len(result["messages"].([]map[string]any)) != 4 {
		t.Fatal(result)
	}
	listed := call("list_windows", `{}`)
	windows := listed["windows"].([]map[string]any)
	if len(windows) != 1 || windows[0]["task_id"] != taskID || listed["running"] != 0 {
		t.Fatal(listed)
	}
	if _, _, e := win.invoke("read_result", json.RawMessage(`{"task_id":99}`)); e == nil {
		t.Fatal("unknown task_id accepted")
	}
	// task_id mapping survives a restart (new ledger reader, same file).
	win2 := &assistantWindows{chat: chat, path: win.path}
	v, handled, e := win2.invoke("read_result", json.RawMessage(`{"task_id":1}`))
	if !handled || e != nil || v.(map[string]any)["status"] != "completed" {
		t.Fatal(v, handled, e)
	}
}

func TestSharedMemoryAndCollabStatusDispatch(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	fake := &roomFakeRelay{}
	c := newRoomPairController(fake, room, func(roomPairBinding, bool) error { return nil })
	c.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "tasks.json")}, room: room}
	c.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	c.windows = &assistantWindows{chat: chat, path: filepath.Join(dir, "windows.json")}
	c.windows.run = func(ctx context.Context, q chatRequest) { _, _ = chat.performSend(ctx, q) }

	ctx := context.Background()
	id, _, e := c.invite(ctx, "Dot")
	if e != nil {
		t.Fatal(e)
	}
	invoke := func(tool, args string) (any, error) {
		t.Helper()
		fake.want = roomRelayRequest{"req1", tool, json.RawMessage(args)}
		if e := c.poll(ctx, id); e != nil {
			t.Fatal(e)
		}
		return fake.value, fake.result
	}
	if _, e := invoke("pair", `{"assistant":"Dot","confirm":true}`); e != nil {
		t.Fatal(e)
	}
	if e := c.decide(ctx, id, true); e != nil {
		t.Fatal(e)
	}
	// All twelve cloud tools must be handled by the desktop dispatch.
	for _, tool := range []string{"status", "list_windows", "collab_status", "list_actions", "collab_message_list"} {
		if _, e := invoke(tool, `{}`); e != nil {
			t.Fatalf("%s: %v", tool, e)
		}
	}
	v, e := invoke("action", `{"action":"collab_memory_write","params":{"text":"主人研究地下水氟"}}`)
	if e != nil {
		t.Fatal(e)
	}
	if v.(map[string]any)["count"] != 1 {
		t.Fatal(v)
	}
	v, e = invoke("action", `{"action":"collab_memory_write","params":{"text":"主人研究地下水氟"}}`)
	if e != nil || v.(map[string]any)["deduplicated"] != true {
		t.Fatal(v, e)
	}
	v, e = invoke("collab_status", `{}`)
	if e != nil {
		t.Fatal(e)
	}
	status := v.(map[string]any)
	if len(status["members"].([]string)) != 1 || len(status["shared_memory"].([]memoryEntry)) != 1 {
		t.Fatal(status)
	}
	if _, e := invoke("action", `{"action":"session_state","params":{}}`); e == nil {
		t.Fatal("unmigrated action pretended to work")
	}
	// Owner desktop send with @name reaches only that assistant.
	req := httptest.NewRequest("POST", "/migration/collaboration",
		strings.NewReader(`{"action":"send","operation":"op-1","text":"@Dot 看一下","mentions":["Dot"]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	room.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("owner directed send: %d %s", rec.Code, rec.Body)
	}
	v, e = invoke("collab_message_list", `{}`)
	if e != nil {
		t.Fatal(e)
	}
	messages := v.(map[string]any)["messages"].([]roomWire)
	if len(messages) != 1 || messages[0].From != "Owner" || messages[0].To != "Dot" {
		t.Fatal(messages)
	}
	// Unknown recipient is an honest error, not a silent broadcast.
	req = httptest.NewRequest("POST", "/migration/collaboration",
		strings.NewReader(`{"action":"send","operation":"op-2","text":"hi","mentions":["Nobody"]}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	room.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code == 200 {
		t.Fatal("unknown recipient silently broadcast")
	}
}

func TestRoomPairOverviewKeepsMemberObjects(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	c := newRoomPairController(&roomFakeRelay{}, room, func(roomPairBinding, bool) error { return nil })
	c.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	id, _, e := c.invite(context.Background(), "Muse")
	if e != nil {
		t.Fatal(e)
	}
	_ = id
	req := httptest.NewRequest("POST", "/migration/room-pair", strings.NewReader(`{"action":"overview"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c.desktopPair(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("overview %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Members []publicRoomPair `json:"members"`
	}
	if e := json.Unmarshal(rec.Body.Bytes(), &out); e != nil || len(out.Members) != 1 || out.Members[0].Name != "Muse" || out.Members[0].State != "invite" {
		t.Fatalf("overview members overwritten: %s err=%v", rec.Body, e)
	}
}

func TestRoomGateEmergencyStopAndPause(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	fake := &roomFakeRelay{}
	c := newRoomPairController(fake, room, func(roomPairBinding, bool) error { return nil })
	c.gate = &roomGate{path: filepath.Join(dir, "gate.json")}
	ctx := context.Background()
	id, _, e := c.invite(ctx, "Dot")
	if e != nil {
		t.Fatal(e)
	}
	invoke := func(tool, args string) (any, error) {
		t.Helper()
		fake.want = roomRelayRequest{"req1", tool, json.RawMessage(args)}
		if e := c.poll(ctx, id); e != nil {
			t.Fatal(e)
		}
		return fake.value, fake.result
	}
	if _, e := invoke("pair", `{"assistant":"Dot","confirm":true}`); e != nil {
		t.Fatal(e)
	}
	if e := c.decide(ctx, id, true); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke("collab_message_send", `{"text":"hi"}`); e != nil {
		t.Fatal(e)
	}
	// Per-assistant pause freezes tools but status still answers.
	paused := true
	if _, e := c.gate.set(nil, id, &paused); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke("collab_message_send", `{"text":"hi2"}`); e == nil {
		t.Fatal("paused assistant still called tools")
	}
	v, e := invoke("status", `{}`)
	if e != nil || v.(map[string]any)["paused"] != true {
		t.Fatal(v, e)
	}
	paused = false
	if _, e := c.gate.set(nil, id, &paused); e != nil {
		t.Fatal(e)
	}
	// Global emergency stop, persisted across a fresh gate reader.
	stopped := true
	if _, e := c.gate.set(&stopped, "", nil); e != nil {
		t.Fatal(e)
	}
	c.gate = &roomGate{path: c.gate.path}
	if _, e := invoke("collab_message_list", `{}`); e == nil {
		t.Fatal("emergency stop did not survive restart")
	}
	stopped = false
	if _, e := c.gate.set(&stopped, "", nil); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke("collab_message_list", `{}`); e != nil {
		t.Fatal(e)
	}
}
