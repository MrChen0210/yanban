package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func memoryCall(t *testing.T, mem *sharedMemory, method, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if method == "POST" {
		r = httptest.NewRequest("POST", "/migration/memory", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, "/migration/memory", nil)
	}
	w := httptest.NewRecorder()
	memoryMiddleware(mem)(http.NotFoundHandler()).ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestMemoryHTTPPersistsAndSharesWithAssistants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared-memory.json")
	mem := &sharedMemory{path: path}
	// 1. 桌面写入
	code, body := memoryCall(t, mem, "POST", `{"action":"write","text":"主人研究地下水氟","from":"desktop"}`)
	if code != 200 || !strings.Contains(body, `"content":"主人研究地下水氟"`) {
		t.Fatal(code, body)
	}
	// 2. 重复写入去重
	code, body = memoryCall(t, mem, "POST", `{"action":"add","content":"主人研究地下水氟"}`)
	if code != 200 || !strings.Contains(body, `"duplicate":true`) {
		t.Fatal(code, body)
	}
	// 3. 助手通过共享记忆工具读到同一份
	room := &roomMessages{path: filepath.Join(t.TempDir(), "room.json"), owner: "desktop-owner"}
	c := newRoomPairController(&roomFakeRelay{}, room, func(roomPairBinding, bool) error { return nil })
	c.memory = mem
	gotAny, e := c.memoryAction("Dot", "collab_memory_read", json.RawMessage(`{}`))
	got, _ := gotAny.(map[string]any)["memories"].([]memoryEntry)
	if e != nil || len(got) != 1 || got[0].Text != "主人研究地下水氟" {
		t.Fatal(got, e)
	}
	// 4. 助手写入，桌面读到（双向共享）
	if _, e := c.memoryAction("Dot", "collab_memory_write", json.RawMessage(`{"text":"助手记住的偏好：简洁回答"}`)); e != nil {
		t.Fatal(e)
	}
	code, body = memoryCall(t, mem, "GET", "")
	if code != 200 || !strings.Contains(body, "助手记住的偏好：简洁回答") || !strings.Contains(body, `"count":2`) {
		t.Fatal(code, body)
	}
	// 5. 错误/更新/删除
	if code, _ := memoryCall(t, mem, "POST", `{"action":"write","text":"  "}`); code != 400 {
		t.Fatal(code)
	}
	if code, _ := memoryCall(t, mem, "POST", `{"action":"update","id":1,"text":"主人研究地下水氟与砷"}`); code != 200 {
		t.Fatal(code)
	}
	if code, _ := memoryCall(t, mem, "POST", `{"action":"delete","id":2}`); code != 200 {
		t.Fatal(code)
	}
	if code, _ := memoryCall(t, mem, "POST", `{"action":"delete","id":2}`); code != 404 {
		t.Fatal(code)
	}
	// 6. 删除后新增 ID 不复用（防止跨端误删/误改）
	code, body = memoryCall(t, mem, "POST", `{"action":"write","text":"新记忆"}`)
	var res struct {
		Memory memoryView `json:"memory"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &res) != nil || res.Memory.ID != 3 {
		t.Fatal(code, body)
	}
	// 7. 导入 + 跳过重复/超长
	code, body = memoryCall(t, mem, "POST", `{"action":"import","lines":["新记忆","第三条","", "  第三条  "]}`)
	if code != 200 || !strings.Contains(body, `"added":1`) || !strings.Contains(body, `"skipped":2`) {
		t.Fatal(code, body)
	}
	// 8. 重启（新 store 同路径）后仍在
	mem2 := &sharedMemory{path: path}
	all, e := mem2.list()
	if e != nil || len(all) != 3 {
		t.Fatal(all, e)
	}
	// 9. 聊天模型输入自动带上共享记忆（跨会话生效）
	chat := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	chat.memory = mem2
	msgs, _, e := chat.modelInputMessages([]chatMessage{{Role: "user", Content: "还记得我吗"}}, nil)
	if e != nil || len(msgs) != 2 || msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "新记忆") {
		t.Fatal(msgs, e)
	}
}