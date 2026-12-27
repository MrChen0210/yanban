package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batch7ArtifactCreate(t *testing.T, s *artifactStore, body map[string]any) artifact {
	t.Helper()
	w := artifactCall(t, s, mustJSONString(body))
	if w.Code != 200 {
		t.Fatalf("create artifact %v: %d %s", body, w.Code, w.Body)
	}
	var out struct {
		Artifact artifact `json:"artifact"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil || out.Artifact.ID == "" {
		t.Fatalf("bad create response: %s %v", w.Body, e)
	}
	return out.Artifact
}

func TestBatch7ArtifactsSearchFulltextPinyinVersions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifacts.json")
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)
	s := &artifactStore{path: path, now: func() time.Time { return now }}
	a := batch7ArtifactCreate(t, s, map[string]any{"action": "create", "title": "地下水氟报告", "kind": "markdown", "content": "旧版正文 氟含量 1.2"})
	// 全文搜索命中旧版本正文（即使后来有新版本）。
	if w := artifactCall(t, s, `{"action":"add-version","id":"`+a.ID+`","content":"新版正文 硝酸盐 8.0"}`); w.Code != 200 {
		t.Fatalf("add-version: %d %s", w.Code, w.Body)
	}
	search := func(q string) []artifact {
		w := artifactCall(t, s, mustJSONString(map[string]any{"action": "list", "query": q}))
		var list []artifact
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("list q=%q: %d %s", q, w.Code, w.Body)
		}
		return list
	}
	if got := search("旧版正文"); len(got) != 1 || len(got[0].Versions) != 2 {
		t.Fatalf("fulltext search across old version failed: %+v", got)
	}
	if got := search("dxsfb"); len(got) != 1 {
		t.Fatalf("pinyin initials search dxsfb failed: %+v", got)
	}
	if got := search("DXSFBG"); len(got) != 1 {
		t.Fatalf("pinyin initials search full dxsfbg failed: %+v", got)
	}
	if got := search("not-found-xyz"); len(got) != 0 {
		t.Fatalf("unexpected search hit: %+v", got)
	}

	// 同名同类型 create 自动递增版本。
	w := artifactCall(t, s, mustJSONString(map[string]any{"action": "create", "title": "地下水氟报告", "kind": "markdown", "content": "第三版正文"}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"versioned":true`) || !strings.Contains(w.Body.String(), `"version":3`) {
		t.Fatalf("same-title create should increment version: %d %s", w.Code, w.Body)
	}
	list := search("")
	if len(list) != 1 || len(list[0].Versions) != 3 {
		t.Fatalf("same-title artifacts merged wrong: %+v", list)
	}
	w = artifactCall(t, s, `{"action":"versions","id":"`+a.ID+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"current_version":3`) {
		t.Fatalf("versions action wrong: %d %s", w.Code, w.Body)
	}
	for vnum, want := range map[int]string{1: "旧版正文", 2: "硝酸盐", 3: "第三版正文"} {
		w = artifactCall(t, s, mustJSONString(map[string]any{"action": "get-version", "id": a.ID, "version": vnum}))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("get-version %d wrong: %d %s", vnum, w.Code, w.Body)
		}
	}

	// 旧格式（无 version/shares 字段）可读、可搜索、version 归一显示。
	oldPath := filepath.Join(t.TempDir(), "old-artifacts.json")
	oldJSON := `[{"id":"0123456789abcdef0123456789abcdef","title":"旧版产物","kind":"markdown","favorite":false,"created_at_ms":1798240800000,"updated_at_ms":1798240800000,"versions":[{"content":"旧格式正文 keyword","created_at_ms":1798240800000}]}]`
	if e := os.WriteFile(oldPath, []byte(oldJSON), 0600); e != nil {
		t.Fatal(e)
	}
	sOld := &artifactStore{path: oldPath, now: func() time.Time { return now }}
	w = artifactCall(t, sOld, `{"action":"list","query":"keyword"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"version":1`) {
		t.Fatalf("old artifact format unreadable/search broken: %d %s", w.Code, w.Body)
	}
	w = artifactCall(t, sOld, `{"action":"get-version","id":"0123456789abcdef0123456789abcdef","version":1}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "旧格式正文") {
		t.Fatalf("old artifact get-version failed: %d %s", w.Code, w.Body)
	}
}

func TestBatch7ArtifactsTrashBoundaryDryRunAndCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifacts.json")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	s := &artifactStore{path: path, now: func() time.Time { return now }}
	a := batch7ArtifactCreate(t, s, map[string]any{"action": "create", "title": "A", "kind": "text", "content": "a"})
	now = now.Add(24 * time.Hour)
	b := batch7ArtifactCreate(t, s, map[string]any{"action": "create", "title": "B", "kind": "text", "content": "b"})
	now = now.Add(24 * time.Hour)
	c := batch7ArtifactCreate(t, s, map[string]any{"action": "create", "title": "C", "kind": "text", "content": "c"})
	// 删除时间：A=1/3? 按顺序在 1/1 删 A，1/2 删 B，1/3 删 C? 当前 now=1/3。
	// 调整为 A 删除于 now-2d（1/1），B 删除于 now-1d（1/2），C 删除于 now（1/3）。
	now = now.Add(-2 * 24 * time.Hour) // 1/1
	artifactCall(t, s, `{"action":"delete","id":"`+a.ID+`"}`)
	now = now.Add(24 * time.Hour) // 1/2
	artifactCall(t, s, `{"action":"delete","id":"`+b.ID+`"}`)
	now = now.Add(24 * time.Hour) // 1/3
	artifactCall(t, s, `{"action":"delete","id":"`+c.ID+`"}`)
	// 到 2/1：A 31 天，B 30 天，C 29 天。
	now = time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local)
	w := artifactCall(t, s, `{"action":"purge-expired","dry_run":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"dry_run":true`) || !strings.Contains(w.Body.String(), `"count":2`) {
		t.Fatalf("dry-run expired list wrong: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"id":"`+a.ID+`"`) || !strings.Contains(w.Body.String(), `"id":"`+b.ID+`"`) || strings.Contains(w.Body.String(), c.ID) {
		t.Fatalf("dry-run boundary wrong (expect A/B expired, C kept): %s", w.Body)
	}
	// dry-run 不改文件：trash list（此时 <30d? list 会 auto purge A/B，所以先检查 raw 文件/C 仍在）
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), c.ID) {
		t.Fatal("dry-run modified artifacts file")
	}
	// 真清理：只删除 A/B，C 保留。
	w = artifactCall(t, s, `{"action":"purge-expired","dry_run":false}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"removed_count":2`) {
		t.Fatalf("purge-expired cleanup failed: %d %s", w.Code, w.Body)
	}
	w = artifactCall(t, s, `{"action":"list","trash":true}`)
	var list []artifact
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("cleanup removed wrong items: %+v", list)
	}
	// 29 天仍可恢复；到 30 天整到期。
	w = artifactCall(t, s, `{"action":"restore","id":"`+c.ID+`"}`)
	if w.Code != 200 {
		t.Fatalf("29-day trash item should restore: %d %s", w.Code, w.Body)
	}
}

func TestBatch7ArtifactsShareHashExpiryRevokeAndExportConflict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifacts.json")
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)
	s := &artifactStore{path: path, now: func() time.Time { return now }}
	a := batch7ArtifactCreate(t, s, map[string]any{"action": "create", "title": "共享/报告", "kind": "markdown", "content": "第一版内容"})
	// 分享：提取码 123456，60 秒过期；持久化文件不得包含明文提取码。
	w := artifactCall(t, s, mustJSONString(map[string]any{"action": "share-create", "id": a.ID, "code": "123456", "expires_in_seconds": 60}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"share_id"`) {
		t.Fatalf("share-create: %d %s", w.Code, w.Body)
	}
	var sc struct {
		ShareID string `json:"share_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sc)
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "123456") {
		t.Fatalf("plaintext share code stored on disk: %s", raw)
	}
	if !strings.Contains(string(raw), "code_hash") || !strings.Contains(string(raw), "code_salt") || strings.Contains(string(raw), "code_hash\":\"123456") {
		t.Fatalf("share hash not persisted properly: %s", raw)
	}
	// 列表视图不泄漏 hash/salt。
	w = artifactCall(t, s, `{"action":"list"}`)
	if strings.Contains(w.Body.String(), "code_hash") || strings.Contains(w.Body.String(), "code_salt") {
		t.Fatalf("artifact list leaked share hash: %s", w.Body)
	}
	verify := func(shareID, code string) *httptestResponse {
		ww := artifactCall(t, s, mustJSONString(map[string]any{"action": "share-verify", "id": a.ID, "share_id": shareID, "code": code}))
		return &httptestResponse{Code: ww.Code, Body: ww.Body.String()}
	}
	if r := verify(sc.ShareID, "000000"); r.Code != 403 || !strings.Contains(r.Body, "invalid_share_code") {
		t.Fatalf("wrong code should fail 403: %+v", r)
	}
	if r := verify(sc.ShareID, "123456"); r.Code != 200 || !strings.Contains(r.Body, "第一版内容") {
		t.Fatalf("valid code should verify: %+v", r)
	}
	// 60 秒后过期立即失效。
	now = now.Add(60 * time.Second)
	if r := verify(sc.ShareID, "123456"); r.Code != 410 || !strings.Contains(r.Body, "share_expired") {
		t.Fatalf("expired share should fail 410: %+v", r)
	}
	// 新分享后撤销立即失效。
	w = artifactCall(t, s, mustJSONString(map[string]any{"action": "share-create", "id": a.ID, "code": "abcd", "expires_in_seconds": 3600}))
	var sc2 struct {
		ShareID string `json:"share_id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sc2)
	if r := verify(sc2.ShareID, "abcd"); r.Code != 200 {
		t.Fatalf("second share verify failed: %+v", r)
	}
	w = artifactCall(t, s, mustJSONString(map[string]any{"action": "share-revoke", "id": a.ID, "share_id": sc2.ShareID}))
	if w.Code != 200 {
		t.Fatalf("share-revoke failed: %d %s", w.Code, w.Body)
	}
	if r := verify(sc2.ShareID, "abcd"); r.Code != 410 || !strings.Contains(r.Body, "share_revoked") {
		t.Fatalf("revoked share should fail 410 immediately: %+v", r)
	}

	// 导出：中文标题/非法字符清理 + 重名自动加序号，不覆盖已有文件。
	exportDir := filepath.Join(dir, "export")
	w = artifactCall(t, s, mustJSONString(map[string]any{"action": "export", "id": a.ID, "dir": exportDir}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"conflict_resolved":false`) {
		t.Fatalf("export first: %d %s", w.Code, w.Body)
	}
	var exp struct {
		Path     string `json:"path"`
		Filename string `json:"filename"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &exp)
	if exp.Filename != "共享报告.md" {
		t.Fatalf("export sanitized filename wrong: %q", exp.Filename)
	}
	if data, e := os.ReadFile(exp.Path); e != nil || string(data) != "第一版内容" {
		t.Fatalf("export content wrong: %q %v", data, e)
	}
	w = artifactCall(t, s, mustJSONString(map[string]any{"action": "export", "id": a.ID, "dir": exportDir}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"conflict_resolved":true`) {
		t.Fatalf("export second should resolve conflict: %d %s", w.Code, w.Body)
	}
	var exp2 struct {
		Filename string `json:"filename"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &exp2)
	if exp2.Filename != "共享报告 (1).md" {
		t.Fatalf("export conflict filename wrong: %q", exp2.Filename)
	}
	if data, _ := os.ReadFile(exp.Path); string(data) != "第一版内容" {
		t.Fatal("second export overwrote existing first export")
	}
	// 预先存在的任意文件不被覆盖。
	if e := os.WriteFile(filepath.Join(exportDir, "固定.md"), []byte("existing-user-file"), 0600); e != nil {
		t.Fatal(e)
	}
	w = artifactCall(t, s, mustJSONString(map[string]any{"action": "export", "id": a.ID, "dir": exportDir, "filename": "固定.md"}))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"filename":"固定 (1).md"`) {
		t.Fatalf("existing file not protected: %d %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(filepath.Join(exportDir, "固定.md")); string(data) != "existing-user-file" {
		t.Fatal("pre-existing export file was overwritten")
	}
}

type httptestResponse struct {
	Code int
	Body string
}
