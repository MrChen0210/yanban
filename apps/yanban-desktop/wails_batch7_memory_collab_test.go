package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batch7CollabCall(t *testing.T, r *roomMessages, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/migration/collaboration", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
	return rec
}

func TestBatch7MemoryConflictIdempotencyAndOldFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared-memory.json")
	mem := &sharedMemory{path: path}
	// 旧格式（无 seq/sync_status）可读，seq 按 id 兼容、默认 local_only。
	old := `[{"id":1,"text":"旧记忆","from":"desktop","at":"2026-12-26T10:00:00Z"}]`
	if e := os.WriteFile(path, []byte(old), 0600); e != nil {
		t.Fatal(e)
	}
	code, body := memoryCall(t, mem, "GET", "")
	if code != 200 || !strings.Contains(body, `"seq":1`) || !strings.Contains(body, `"sync_status":"local_only"`) ||
		!strings.Contains(body, `"sync_status":"local_only"`) {
		t.Fatalf("old memory format/read status wrong: %d %s", code, body)
	}
	// 同 id 同内容只记一次；重复同步幂等。
	code, body = memoryCall(t, mem, "POST", `{"action":"sync_apply","entries":[{"id":2,"seq":2,"text":"同步记忆","from":"cloud"}]}`)
	if code != 200 || !strings.Contains(body, `"added":1`) || !strings.Contains(body, `"duplicated":0`) {
		t.Fatalf("sync_apply first: %d %s", code, body)
	}
	code, body = memoryCall(t, mem, "POST", `{"action":"sync_apply","entries":[{"id":2,"seq":2,"text":"同步记忆","from":"cloud"}]}`)
	if code != 200 || !strings.Contains(body, `"added":0`) || !strings.Contains(body, `"duplicated":1`) {
		t.Fatalf("sync_apply duplicate should be idempotent: %d %s", code, body)
	}
	all, _ := mem.list()
	if len(all) != 2 {
		t.Fatalf("duplicate recorded twice: %+v", all)
	}
	// 同 seq 不同内容：conflict，不静默覆盖，文件内容不变。
	before, _ := os.ReadFile(path)
	w := memoryCallHTTP(t, mem, `{"action":"sync_apply","entries":[{"id":9,"seq":2,"text":"不同内容"}]}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"conflict":true`) || !strings.Contains(w.Body.String(), `"error_code":"seq_conflict"`) {
		t.Fatalf("seq conflict should 409 conflict: %d %s", w.Code, w.Body)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("seq conflict modified memory file")
	}
	// 同 id 不同内容：同样 conflict。
	w = memoryCallHTTP(t, mem, `{"action":"sync_apply","entries":[{"id":2,"seq":3,"text":"改了内容"}]}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"conflict":true`) {
		t.Fatalf("id conflict should 409: %d %s", w.Code, w.Body)
	}
	// 页面写入相同文本仍去重。
	code, body = memoryCall(t, mem, "POST", `{"action":"write","text":"同步记忆"}`)
	if code != 200 || !strings.Contains(body, `"duplicate":true`) {
		t.Fatalf("text dedup regressed: %d %s", code, body)
	}
}

func memoryCallHTTP(t *testing.T, mem *sharedMemory, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/memory", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	memoryMiddleware(mem)(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestBatch7MemoryPrivacyBlockSyncTransitions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared-memory.json")
	mem := &sharedMemory{path: path}
	// 1) 脱敏失败：拦截写入，不落盘，明确错误。
	orig := chatRedact
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("redact boom") }
	if _, _, e := mem.write("desktop", "秘密 13812345678"); !errors.Is(e, errPrivacyRedactionFailed) {
		t.Fatalf("privacy failure should block memory write: %v", e)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatalf("privacy failure wrote memory file: %v", e)
	}
	chatRedact = orig
	// 正常写入
	if _, _, e := mem.write("desktop", "联系 13812345678"); e != nil {
		t.Fatal(e)
	}
	// 2) 脱敏失败：同步不外发（syncPush 不得被调用），状态 failed/privacy。
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("redact boom") }
	pushCalls := 0
	mem.syncPush = func([]memoryEntry) error { pushCalls++; return nil }
	info, e := mem.syncNow()
	if !errors.Is(e, errPrivacyRedactionFailed) || pushCalls != 0 || info.State != "failed" || info.ErrorCode != "privacy_redaction_failed" {
		t.Fatalf("privacy failure must block sync: info=%+v err=%v calls=%d", info, e, pushCalls)
	}
	chatRedact = orig
	// 3) 云未接通：sync failed/cloud_unavailable，不假报 synced。
	mem.syncPush = nil
	_, e = mem.syncNow()
	if !errors.Is(e, errMemoryCloudUnavailable) {
		t.Fatalf("no cloud should fail cloud_unavailable: %v", e)
	}
	st := mem.syncStatus()
	if st.State != "failed" || st.CloudConnected || st.ErrorCode != "cloud_unavailable" {
		t.Fatalf("cloud unavailable status wrong: %+v", st)
	}
	// HTTP GET 状态字段如实。
	code, body := memoryCall(t, mem, "GET", "")
	if code != 200 || !strings.Contains(body, `"sync_status":"failed"`) || !strings.Contains(body, `"cloud_connected":false`) {
		t.Fatalf("GET sync status wrong: %d %s", code, body)
	}
	// 4) 状态迁移：local_only -> pending -> synced；同步外发脱敏、本地保留原文。
	mem2 := &sharedMemory{path: filepath.Join(dir, "m2.json")}
	if _, _, e := mem2.write("desktop", "电话 13812345678"); e != nil {
		t.Fatal(e)
	}
	if st := mem2.syncStatus(); st.State != "local_only" || st.CloudConnected {
		t.Fatalf("fresh state should be local_only: %+v", st)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var outbound []memoryEntry
	mem2.syncPush = func(entries []memoryEntry) error {
		outbound = append([]memoryEntry(nil), entries...)
		close(started)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, e := mem2.syncNow()
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("syncPush never called")
	}
	if st := mem2.syncStatus(); st.State != "pending" || !st.CloudConnected || st.Pending < 1 {
		t.Fatalf("pending state not visible during push: %+v", st)
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if st := mem2.syncStatus(); st.State != "synced" || st.Pending != 0 || st.LastSuccessAt == 0 {
		t.Fatalf("synced state wrong: %+v", st)
	}
	if len(outbound) != 1 || strings.Contains(outbound[0].Text, "13812345678") || !strings.Contains(outbound[0].Text, "手机号") {
		t.Fatalf("outbound memory not redacted: %+v", outbound)
	}
	if stored, _ := mem2.list(); len(stored) != 1 || !strings.Contains(stored[0].Text, "13812345678") || stored[0].SyncStatus != "synced" {
		t.Fatalf("local stored text/sync status wrong: %+v", stored)
	}
	// 本地再次修改 -> pending（云端通道存在时待同步，不假 synced）。
	if _, _, e := mem2.write("desktop", "新本地记忆"); e != nil {
		t.Fatal(e)
	}
	if st := mem2.syncStatus(); st.State != "pending" {
		t.Fatalf("local change after synced should pending: %+v", st)
	}
	// 5) 同步失败 -> failed，错误脱敏不泄漏上游细节。
	mem2.syncPush = func([]memoryEntry) error { return errors.New("upstream secret token abc") }
	info2, e := mem2.syncNow()
	if e == nil || info2.State != "failed" || info2.ErrorCode != "sync_failed" {
		t.Fatalf("sync failure transition wrong: info=%+v err=%v", info2, e)
	}
	// HTTP sync 失败返回结构化非 2xx。
	w := memoryCallHTTP(t, mem2, `{"action":"sync"}`)
	if w.Code < 400 || !strings.Contains(w.Body.String(), `"error_code":"sync_failed"`) || strings.Contains(w.Body.String(), "secret token") {
		t.Fatalf("HTTP sync failure not structured/redacted: %d %s", w.Code, w.Body)
	}
	// 没有云端通道的 sync 动作返回 503 cloud_unavailable，不假成功。
	w = memoryCallHTTP(t, mem, `{"action":"sync"}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"error_code":"cloud_unavailable"`) {
		t.Fatalf("HTTP sync without cloud should 503: %d %s", w.Code, w.Body)
	}
}

func TestBatch7CollabSeqConflictDuplicatePrivacyAndSyncStatus(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "room-messages.json")
	registry := map[string]string{"muse-id": "Muse", "dot-id": "Dot"}
	makeRoom := func() *roomMessages {
		return &roomMessages{path: path, owner: "desktop-owner", member: func(id string) (string, bool) {
			n, ok := registry[id]
			return n, ok
		}}
	}
	r := makeRoom()
	owner, muse := roomActor{"desktop-owner", true}, roomActor{"muse-id", false}
	m1, e := r.send(owner, "op-1", "", "first")
	if e != nil || m1.Seq != 1 {
		t.Fatal(m1, e)
	}
	// 重复写入同 id 同内容只记一次；不同内容 conflict。
	again, e := r.send(owner, "op-1", "", "first")
	if e != nil || again.Seq != m1.Seq || again.To != m1.To || again.Text != m1.Text || len(again.Mentions) != len(m1.Mentions) {
		t.Fatalf("idempotent retry failed: %+v %v", again, e)
	}
	if _, e := r.send(owner, "op-1", "", "different"); !errors.Is(e, errRoomIDConflict) {
		t.Fatalf("id conflict not typed: %v", e)
	}
	// 历史文件只有一条。
	if r.messageCount() != 1 {
		t.Fatalf("duplicate stored twice: %d", r.messageCount())
	}
	// HTTP sync：seq=2 新消息 -> 应用；重复 -> duplicated；同 seq 不同内容 -> 409 seq_conflict 且不落盘。
	body := `{"action":"sync","messages":[{"seq":2,"operation":"op-sync-2","sender":"muse-id","text":"sync hi","to":""}]}`
	w := batch7CollabCall(t, r, body)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":1`) || !strings.Contains(w.Body.String(), `"duplicated":0`) {
		t.Fatalf("sync first wrong: %d %s", w.Code, w.Body)
	}
	w = batch7CollabCall(t, r, body)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"applied":0`) || !strings.Contains(w.Body.String(), `"duplicated":1`) {
		t.Fatalf("sync duplicate should be idempotent: %d %s", w.Code, w.Body)
	}
	before, _ := os.ReadFile(path)
	w = batch7CollabCall(t, r, `{"action":"sync","messages":[{"seq":2,"operation":"op-sync-3","sender":"muse-id","text":"CONFLICT text"}]}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"conflict":true`) || !strings.Contains(w.Body.String(), `"error_code":"seq_conflict"`) {
		t.Fatalf("seq conflict should 409: %d %s", w.Code, w.Body)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || r.messageCount() != 2 {
		t.Fatalf("seq conflict modified message history: count=%d", r.messageCount())
	}
	// 同批中先合法新消息后冲突：整批原子不落盘（seq=3 不应留下）。
	w = batch7CollabCall(t, r, `{"action":"sync","messages":[{"seq":3,"operation":"op-3","sender":"muse-id","text":"third"},{"seq":2,"operation":"op-4","sender":"muse-id","text":"conflict"}]}`)
	if w.Code != http.StatusConflict || r.messageCount() != 2 {
		t.Fatalf("conflict batch was not atomic: %d %s count=%d", w.Code, w.Body, r.messageCount())
	}
	// 脱敏失败：send 与 sync 均拦截不落盘，明确错误；旧消息格式仍可读。
	orig := chatRedact
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("redact boom") }
	if _, e := r.send(muse, "op-secret", "", "秘密"); !errors.Is(e, errPrivacyRedactionFailed) {
		t.Fatalf("send privacy failure not blocked: %v", e)
	}
	w = batch7CollabCall(t, r, `{"action":"sync","messages":[{"seq":3,"operation":"op-secret","sender":"muse-id","text":"秘密"}]}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"error_code":"privacy_redaction_failed"`) {
		t.Fatalf("sync privacy failure not blocked: %d %s", w.Code, w.Body)
	}
	chatRedact = orig
	if r.messageCount() != 2 {
		t.Fatalf("privacy failure wrote messages: %d", r.messageCount())
	}
	// 旧格式小房间消息可读（直接读回同一文件的新实例）。
	r2 := makeRoom()
	if p, e := r2.page(owner, 0); e != nil || len(p.Messages) != 2 || p.Messages[0].Text != "first" || p.Messages[1].Sender != "muse-id" {
		t.Fatalf("old room message format unreadable: %+v %v", p, e)
	}
	// 同步状态：默认 local_only、云未接通 sync-push 503 cloud_unavailable 不假 synced。
	w = batch7CollabCall(t, r2, `{"action":"sync-status"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"local_only"`) || !strings.Contains(w.Body.String(), `"cloud_connected":false`) {
		t.Fatalf("default collab sync status wrong: %d %s", w.Code, w.Body)
	}
	w = batch7CollabCall(t, r2, `{"action":"sync-push"}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"error_code":"cloud_unavailable"`) {
		t.Fatalf("collab sync-push without cloud wrong: %d %s", w.Code, w.Body)
	}
	// 注入同步通道模拟 pending -> synced / failed。
	started := make(chan struct{})
	release := make(chan struct{})
	r2.syncPush = func([]roomSyncItem) error {
		close(started)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, e := r2.syncNow()
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("room syncPush not called")
	}
	if st := r2.roomSyncStatus(); st.State != "pending" || !st.CloudConnected {
		t.Fatalf("room pending state not visible: %+v", st)
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if st := r2.roomSyncStatus(); st.State != "synced" || st.LastSuccessAt == 0 {
		t.Fatalf("room synced state wrong: %+v", st)
	}
	r2.syncPush = func([]roomSyncItem) error { return errors.New("upstream down") }
	info, e := r2.syncNow()
	if e == nil || info.State != "failed" || info.ErrorCode != "sync_failed" {
		t.Fatalf("room failed state wrong: %+v %v", info, e)
	}
	// 与既有消息/记忆控制器状态接口一致：collab_status 的同步状态如实。
	roomCtl := &roomMessages{path: filepath.Join(t.TempDir(), "r.json"), owner: "desktop-owner"}
	c := newRoomPairController(&roomFakeRelay{}, roomCtl, func(roomPairBinding, bool) error { return nil })
	c.memory = &sharedMemory{path: filepath.Join(t.TempDir(), "m.json")}
	v, e := c.collabStatus("desktop-owner")
	if e != nil {
		t.Fatal(e)
	}
	cm := v.(map[string]any)
	if cm["memory_sync_status"] != "local_only" || cm["collab_sync_status"] != "local_only" {
		t.Fatalf("collab_status sync status not truthful: %v", cm)
	}
}
