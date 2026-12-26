package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func artifactCall(t *testing.T, s *artifactStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/artifacts", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestArtifactsLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifacts.json")
	now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.Local)
	s := &artifactStore{path: path, now: func() time.Time { return now }}
	w := artifactCall(t, s, `{"action":"create","title":"地下水氟报告","kind":"markdown","content":"氟含量 1.2 mg/L","conversation_id":"c1"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct {
		Artifact artifact `json:"artifact"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id := created.Artifact.ID
	// 搜索命中正文
	w = artifactCall(t, s, `{"action":"list","query":"氟含量"}`)
	var list []artifact
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
		t.Fatalf("search: %s", w.Body)
	}
	// 新版本 + 收藏
	_ = artifactCall(t, s, `{"action":"add-version","id":"`+id+`","content":"氟含量 1.5 mg/L"}`)
	_ = artifactCall(t, s, `{"action":"favorite","id":"`+id+`"}`)
	// 重启保持
	s2 := &artifactStore{path: path, now: s.now}
	w = artifactCall(t, s2, `{"action":"list","favorite_only":true}`)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || len(list[0].Versions) != 2 || !list[0].Favorite {
		t.Fatalf("after restart: %s", w.Body)
	}
	// 删除进回收站，列表不显示、回收站显示
	_ = artifactCall(t, s, `{"action":"delete","id":"`+id+`"}`)
	if w = artifactCall(t, s, `{"action":"list"}`); w.Body.String() != "[]\n" {
		t.Fatalf("deleted still listed: %s", w.Body)
	}
	w = artifactCall(t, s, `{"action":"list","trash":true}`)
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 {
		t.Fatalf("trash: %s", w.Body)
	}
	// 31 天后自动清理
	now = now.Add(31 * 24 * time.Hour)
	if w = artifactCall(t, s, `{"action":"list","trash":true}`); w.Body.String() != "[]\n" {
		t.Fatalf("trash not purged after 30d: %s", w.Body)
	}
	// 非法 kind 拒绝
	if w = artifactCall(t, s, `{"action":"create","title":"x","kind":"exe","content":"y"}`); w.Code != 400 {
		t.Fatalf("invalid kind accepted: %d", w.Code)
	}
}
