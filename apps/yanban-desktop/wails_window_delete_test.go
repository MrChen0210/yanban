package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// 前端窗口菜单新增「删除」：窗口从 windows 移除并留下墓碑，后端需同步清理该窗口的消息，
// 同时保留其他窗口的消息；最后 1 个窗口删除仍被拒绝。
func TestProjectWindowDeletePrunesItsMessages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())

	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"删除窗口","windows":[
		{"id":"win-a","name":"主窗口","isMain":true},
		{"id":"win-b","name":"要删的窗口"}
	]}`)
	if w.Code != 200 {
		t.Fatalf("create project: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Project project `json:"project"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Project.ID == "" {
		t.Fatalf("parse created: %v %s", err, w.Body.String())
	}
	pid := created.Project.ID
	if len(created.Project.Windows) != 2 {
		t.Fatalf("expected 2 windows: %+v", created.Project.Windows)
	}

	w = alignmentPost(t, h, "/migration/projects", `{"action":"messages_append","id":"`+pid+`","messages":[
		{"id":"ma","from":"user","text":"主窗口消息","windowId":"win-a","ts":1000},
		{"id":"mb1","from":"user","text":"将删消息一","windowId":"win-b","ts":1001},
		{"id":"mb2","from":"bot","text":"将删消息二","windowId":"win-b","ts":1002}
	]}`)
	if w.Code != 200 {
		t.Fatalf("messages_append: %d %s", w.Code, w.Body.String())
	}

	// 模拟前端删除 win-b：windows 只剩 win-a，带墓碑。
	w = alignmentPost(t, h, "/migration/projects", `{"action":"update","id":"`+pid+`","windows":[
		{"id":"win-a","name":"主窗口","isMain":true}
	],"tombstones":[{"id":"win-b","name":"要删的窗口","deletedAt":1767225600000}]}`)
	if w.Code != 200 {
		t.Fatalf("update deleting window: %d %s", w.Code, w.Body.String())
	}
	var updated struct {
		Project project `json:"project"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	if len(updated.Project.Windows) != 1 || len(updated.Project.Tombstones) != 1 || updated.Project.Tombstones[0].ID != "win-b" {
		t.Fatalf("window delete result: %+v", updated.Project)
	}

	// 重启后只剩主窗口消息，被删窗口的消息已清理。
	p2 := &projects{path: path}
	h2 := p2.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"messages_list","id":"`+pid+`"}`)
	var msgOut struct {
		OK       bool             `json:"ok"`
		Messages []projectMessage `json:"messages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &msgOut); err != nil || !msgOut.OK {
		t.Fatalf("messages_list: %v %s", err, w.Body.String())
	}
	if len(msgOut.Messages) != 1 || msgOut.Messages[0].ID != "ma" || msgOut.Messages[0].WindowID != "win-a" {
		t.Fatalf("messages of deleted window should be pruned: %+v", msgOut.Messages)
	}
	raw, err := p2.readMessages()
	if err != nil {
		t.Fatalf("readMessages: %v", err)
	}
	for _, m := range raw[pid] {
		if m.WindowID == "win-b" || strings.Contains(m.Text, "将删消息") {
			t.Fatalf("deleted-window message still on disk: %+v", m)
		}
	}

	// 最后一个窗口仍然禁止删除。
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"update","id":"`+pid+`","windows":[]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "last_window_forbidden") {
		t.Fatalf("last window must stay: %d %s", w.Code, w.Body.String())
	}
}
