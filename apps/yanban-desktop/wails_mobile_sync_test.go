package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeMobileSyncCloud struct {
	mu         sync.Mutex
	byUser     map[string]map[string]mobileSyncCloudItem // token/userKey -> kind:sync_id -> item
	blobs      map[string][]byte
	sharedUser string
	pullHits   atomic.Int32
	pushHits   atomic.Int32
	onPull     func(ctx context.Context, token string, kinds []string) error
	onPush     func(ctx context.Context, token string, items []mobileSyncCloudItem) error
}

func newFakeMobileSyncCloud() *fakeMobileSyncCloud {
	return &fakeMobileSyncCloud{byUser: map[string]map[string]mobileSyncCloudItem{}, blobs: map[string][]byte{}}
}

func (f *fakeMobileSyncCloud) userKey(token string) string {
	if f.sharedUser != "" {
		return f.sharedUser
	}
	return token
}

func (f *fakeMobileSyncCloud) put(token string, item mobileSyncCloudItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	uk := f.userKey(token)
	if f.byUser[uk] == nil {
		f.byUser[uk] = map[string]mobileSyncCloudItem{}
	}
	f.byUser[uk][mobileSyncRecordKey(item.Kind, item.SyncID)] = item
}

func (f *fakeMobileSyncCloud) get(token, kind, syncID string) (mobileSyncCloudItem, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.byUser[f.userKey(token)]
	if m == nil {
		return mobileSyncCloudItem{}, false
	}
	it, ok := m[mobileSyncRecordKey(kind, syncID)]
	return it, ok
}

func (f *fakeMobileSyncCloud) msyncUploadBlob(ctx context.Context, token, sha, ext string, data []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := f.userKey(token) + "|" + sha
	f.blobs[key] = append([]byte(nil), data...)
	return "cloud://fake/" + f.userKey(token) + "/" + sha + "." + ext, nil
}

func (f *fakeMobileSyncCloud) msyncDownloadBlob(ctx context.Context, token, fileID, expectedSHA string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// fileID 包含 userKey 与 hash；按末尾 hash.ext 精确匹配本用户 blob。
	for key, data := range f.blobs {
		uk := f.userKey(token) + "|"
		if !strings.HasPrefix(key, uk) {
			continue
		}
		sha := strings.TrimPrefix(key, uk)
		if strings.Contains(fileID, "/"+sha+".") {
			return append([]byte(nil), data...), nil
		}
	}
	return nil, fmt.Errorf("blob not found for user")
}

func (f *fakeMobileSyncCloud) msyncPull(ctx context.Context, accessToken string, kinds []string) ([]mobileSyncCloudItem, error) {
	f.pullHits.Add(1)
	if f.onPull != nil {
		if err := f.onPull(ctx, accessToken, kinds); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	kindSet := map[string]bool{}
	for _, k := range kinds {
		kindSet[k] = true
	}
	out := []mobileSyncCloudItem{}
	for _, it := range f.byUser[f.userKey(accessToken)] {
		if len(kindSet) == 0 || kindSet[it.Kind] {
			out = append(out, it)
		}
	}
	return out, nil
}

func (f *fakeMobileSyncCloud) msyncPush(ctx context.Context, accessToken string, items []mobileSyncCloudItem) error {
	f.pushHits.Add(1)
	if f.onPush != nil {
		if err := f.onPush(ctx, accessToken, items); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	uk := f.userKey(accessToken)
	if f.byUser[uk] == nil {
		f.byUser[uk] = map[string]mobileSyncCloudItem{}
	}
	for _, it := range items {
		f.byUser[uk][mobileSyncRecordKey(it.Kind, it.SyncID)] = it
	}
	return nil
}

func setupMobileSyncTestEnv(t *testing.T, userID, token string) (*miniQRDesktop, *fakeMobileSyncCloud, string, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	cloud := newFakeMobileSyncCloud()
	disk := &miniSessionDisk{path: filepath.Join(dir, "wechat-session.dpapi"), endpoint: "https://auth.example.test/api"}
	d := &miniQRDesktop{svc: miniQRDesktopFixture{}, disk: disk}
	if userID != "" && token != "" {
		raw, _ := json.Marshal(miniSavedSession{
			Access: token,
			Expiry: time.Now().Add(time.Hour).UnixMilli(),
			User:   &miniAuthUser{ID: userID, Nickname: "测试用户"},
		})
		if err := disk.save(raw); err != nil {
			t.Fatal(err)
		}
		d.session = raw
		d.state = "confirmed"
		d.persisted = true
	}
	svc := &mobileSyncService{
		root:       dir,
		transport:  cloud,
		session:    d.syncSession,
		accountKey: d.accountKey,
		now:        time.Now,
	}
	d.mobileSync = svc
	return d, cloud, dir, d.middleware(http.NotFoundHandler())
}

func postMobileSync(t *testing.T, h http.Handler, body string, wantCode int) map[string]any {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/mobile/sync-status", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != wantCode {
		t.Fatalf("POST %s => %d %s", body, w.Code, w.Body.String())
	}
	var out map[string]any
	if json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("invalid json: %s", w.Body.String())
	}
	return out
}

func accountKeyForTest(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return fmt.Sprintf("%x", sum)
}

func TestMobileSyncStatusAndPushBasic(t *testing.T) {
	// 未登录返回 401 login_required
	_, _, _, unauthHandler := setupMobileSyncTestEnv(t, "", "")
	res := postMobileSync(t, unauthHandler, `{"action":"status"}`, 401)
	if res["error_code"] != "login_required" {
		t.Fatalf("expected login_required, got %+v", res)
	}

	_, cloud, dir, h := setupMobileSyncTestEnv(t, "u-basic", "tok-basic")
	acctKey := accountKeyForTest("u-basic")

	// GET /migration/mobile/sync-status 保持原有登录视图语义
	gw := httptest.NewRecorder()
	h.ServeHTTP(gw, httptest.NewRequest("GET", "/migration/mobile/sync-status", nil))
	if gw.Code != 200 || !strings.Contains(gw.Body.String(), `"wechat_logged_in":true`) {
		t.Fatalf("GET sync-status broken: %d %s", gw.Code, gw.Body.String())
	}

	// 首次 status 返回 idle，不拉云
	st := postMobileSync(t, h, `{"action":"status"}`, 200)
	if st["state"] != "idle" || st["account_key"] != acctKey || cloud.pullHits.Load() != 0 {
		t.Fatalf("unexpected initial status: %+v pulls=%d", st, cloud.pullHits.Load())
	}

	// 本地写入一个项目并 sync-push
	acctDir := filepath.Join(dir, "accounts", acctKey)
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "研究项目", Description: "本地描述", Updated: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	pushed := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if pushed["state"] != "synced" || pushed["uploaded"].(float64) != 1 || pushed["account_key"] != acctKey {
		t.Fatalf("unexpected push result: %+v", pushed)
	}
	if _, ok := cloud.get("tok-basic", "project", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); !ok {
		t.Fatal("project p1 not uploaded to cloud")
	}
	// sync-state.json 落在 accounts/<账号键>/sync-state.json
	if _, err := os.Stat(filepath.Join(acctDir, "sync-state.json")); err != nil {
		t.Fatalf("sync-state.json missing: %v", err)
	}
	// 损坏 sync-state.json 返回 500 sync_storage_error
	if err := os.WriteFile(filepath.Join(acctDir, "sync-state.json"), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	errRes := postMobileSync(t, h, `{"action":"status"}`, 500)
	if errRes["error_code"] != "sync_storage_error" {
		t.Fatalf("expected sync_storage_error, got %+v", errRes)
	}
}

func TestMobileSyncConflictStaleRevisionAndReselect(t *testing.T) {
	_, cloud, dir, h := setupMobileSyncTestEnv(t, "u-conflict", "tok-conflict")

	// 先同步建立共同基线
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "基线项目", Description: "v1", Updated: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)

	// 本地和云端同时修改同一项目 -> 冲突
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "本地版本", Description: "local-v2", Updated: 2000},
	}); err != nil {
		t.Fatal(err)
	}
	remoteV2, _ := json.Marshal(syncProjectItem{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "远端版本2", Description: "remote-v2", Updated: 2100})
	cloud.put("tok-conflict", mobileSyncCloudItem{Kind: "project", SyncID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Payload: string(remoteV2), UpdatedAtMS: 2100})

	res := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if res["state"] != "conflict" {
		t.Fatalf("expected conflict, got %+v", res)
	}
	conflictsRaw, _ := json.Marshal(res["conflicts"])
	var conflicts []mobileSyncConflict
	_ = json.Unmarshal(conflictsRaw, &conflicts)
	if len(conflicts) != 1 || conflicts[0].SyncID != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || conflicts[0].Revision == "" {
		t.Fatalf("unexpected conflicts: %+v", conflicts)
	}
	rev1 := conflicts[0].Revision

	// 冲突不覆盖本地与云端
	localRows, _ := readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	if localRows[0].Name != "本地版本" {
		t.Fatalf("conflict mutated local: %+v", localRows)
	}

	// 提交决议缺少 revision -> 400 invalid_request
	badRes := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"],"resolutions":[{"kind":"project","sync_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","choice":"local"}]}`, 400)
	if badRes["error_code"] != "invalid_request" {
		t.Fatalf("expected invalid_request for missing revision, got %+v", badRes)
	}

	// 云端再次更新（v3），但 action=status 只读本地快照、不拉云、不更新 revision
	remoteV3, _ := json.Marshal(syncProjectItem{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "远端版本3", Description: "remote-v3", Updated: 3000})
	cloud.put("tok-conflict", mobileSyncCloudItem{Kind: "project", SyncID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Payload: string(remoteV3), UpdatedAtMS: 3000})
	pullsBeforeStatus := cloud.pullHits.Load()
	statusSnap := postMobileSync(t, h, `{"action":"status"}`, 200)
	if cloud.pullHits.Load() != pullsBeforeStatus {
		t.Fatal("action=status pulled cloud")
	}
	snapRaw, _ := json.Marshal(statusSnap["conflicts"])
	var snapConflicts []mobileSyncConflict
	_ = json.Unmarshal(snapRaw, &snapConflicts)
	if len(snapConflicts) != 1 || snapConflicts[0].Revision != rev1 {
		t.Fatalf("action=status altered snapshot revision: %+v", snapConflicts)
	}

	// 用旧 revision=rev1 提交决议 -> 409 stale_resolution，且双方数据不变
	pushesBeforeStale := cloud.pushHits.Load()
	stale := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"],"resolutions":[{"kind":"project","sync_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","choice":"local","revision":"`+rev1+`"}]}`, 409)
	if stale["error_code"] != "stale_resolution" {
		t.Fatalf("expected stale_resolution, got %+v", stale)
	}
	if cloud.pushHits.Load() != pushesBeforeStale {
		t.Fatal("stale_resolution pushed to cloud")
	}
	localRows, _ = readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	cloudNow, _ := cloud.get("tok-conflict", "project", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if localRows[0].Name != "本地版本" || !strings.Contains(cloudNow.Payload, "远端版本3") {
		t.Fatalf("stale_resolution mutated data: local=%+v cloud=%s", localRows[0], cloudNow.Payload)
	}

	// 重新 sync-push（不带 resolutions）拿到新 revision，再重选 remote 成功
	fresh := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	freshRaw, _ := json.Marshal(fresh["conflicts"])
	var freshConflicts []mobileSyncConflict
	_ = json.Unmarshal(freshRaw, &freshConflicts)
	if len(freshConflicts) != 1 || freshConflicts[0].Revision == "" || freshConflicts[0].Revision == rev1 {
		t.Fatalf("expected refreshed revision, got %+v", freshConflicts)
	}
	rev2 := freshConflicts[0].Revision
	resolved := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"],"resolutions":[{"kind":"project","sync_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","choice":"remote","revision":"`+rev2+`"}]}`, 200)
	if resolved["state"] != "synced" || resolved["downloaded"].(float64) != 1 {
		t.Fatalf("expected resolved synced, got %+v", resolved)
	}
	localRows, _ = readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	if len(localRows) != 1 || localRows[0].Name != "远端版本3" {
		t.Fatalf("local not updated to remote v3: %+v", localRows)
	}
}

func TestMobileSyncTombstoneNeverResurrects(t *testing.T) {
	_, cloud, dir, h := setupMobileSyncTestEnv(t, "u-tomb", "tok-tomb")

	// 初始同步两个项目 p1、p2
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{
		{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "待本地删", Updated: 1000},
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "待远端删", Updated: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)

	// 本地删除 p1，远端删除 p2（墓碑）
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{
		{ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "待远端删", Updated: 1000},
	}); err != nil {
		t.Fatal(err)
	}
	cloud.put("tok-tomb", mobileSyncCloudItem{Kind: "project", SyncID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Payload: "{}", UpdatedAtMS: 2000, Deleted: true})

	res := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if res["state"] != "synced" || res["deleted"].(float64) != 2 {
		t.Fatalf("expected 2 tombstone deletes, got %+v", res)
	}
	p1Cloud, ok := cloud.get("tok-tomb", "project", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if !ok || !p1Cloud.Deleted {
		t.Fatalf("p1 tombstone not pushed: %+v", p1Cloud)
	}
	localRows, _ := readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	if len(localRows) != 0 {
		t.Fatalf("p2 not deleted locally: %+v", localRows)
	}

	// 再次同步：墓碑绝不复活
	again := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if again["state"] != "synced" || again["uploaded"].(float64) != 0 || again["downloaded"].(float64) != 0 || again["deleted"].(float64) != 0 {
		t.Fatalf("tombstone resurrected on re-sync: %+v", again)
	}
	localRows, _ = readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	if len(localRows) != 0 {
		t.Fatalf("items resurrected locally: %+v", localRows)
	}
}

func TestMobileSyncAccountSwitchAbortsWithoutCrossWrite(t *testing.T) {
	d, cloud, dir, h := setupMobileSyncTestEnv(t, "u-acct-a", "tok-a")
	keyA := accountKeyForTest("u-acct-a")
	keyB := accountKeyForTest("u-acct-b")

	remoteA, _ := json.Marshal(syncProjectItem{ID: "abababababababababababababababab", Name: "账号A项目", Updated: 1000})
	cloud.put("tok-a", mobileSyncCloudItem{Kind: "project", SyncID: "abababababababababababababababab", Payload: string(remoteA), UpdatedAtMS: 1000})

	pullStarted := make(chan struct{}, 1)
	pullCanceled := make(chan struct{}, 1)
	cloud.onPull = func(ctx context.Context, token string, kinds []string) error {
		if token != "tok-a" {
			return nil
		}
		select {
		case pullStarted <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			select {
			case pullCanceled <- struct{}{}:
			default:
			}
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return nil
		}
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest("POST", "/migration/mobile/sync-status", strings.NewReader(`{"action":"sync-push","kinds":["project"]}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		done <- w
	}()

	select {
	case <-pullStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("pull did not start")
	}

	// 切换到账号 B
	rawB, _ := json.Marshal(miniSavedSession{
		Access: "tok-b",
		Expiry: time.Now().Add(time.Hour).UnixMilli(),
		User:   &miniAuthUser{ID: "u-acct-b", Nickname: "账号B"},
	})
	d.mu.Lock()
	d.session = rawB
	d.state = "confirmed"
	d.mu.Unlock()

	select {
	case <-pullCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight pull was not canceled on account switch")
	}
	w := <-done
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"account_changed"`) {
		t.Fatalf("expected 409 account_changed, got %d %s", w.Code, w.Body.String())
	}
	// 拉取阶段切号中断：主数据目录与账号缓存都未被写入
	if _, err := os.Stat(filepath.Join(dir, "projects.json")); !os.IsNotExist(err) {
		t.Fatalf("live projects.json should not be written after abort")
	}
	if _, err := os.Stat(filepath.Join(dir, "accounts", keyA, "projects.json")); !os.IsNotExist(err) {
		t.Fatalf("account A legacy projects.json should not exist")
	}

	// 账号 B 独立同步成功，写入真实根目录且不会串入 A 的内容
	remoteB, _ := json.Marshal(syncProjectItem{ID: "bcbcbcbcbcbcbcbcbcbcbcbcbcbcbcbc", Name: "账号B项目", Updated: 2000})
	cloud.put("tok-b", mobileSyncCloudItem{Kind: "project", SyncID: "bcbcbcbcbcbcbcbcbcbcbcbcbcbcbcbc", Payload: string(remoteB), UpdatedAtMS: 2000})
	resB := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if resB["account_key"] != keyB || resB["downloaded"].(float64) != 1 {
		t.Fatalf("account B sync failed: %+v", resB)
	}
	rowsB, _ := readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	if len(rowsB) != 1 || rowsB[0].ID != "bcbcbcbcbcbcbcbcbcbcbcbcbcbcbcbc" {
		t.Fatalf("unexpected account B projects: %+v", rowsB)
	}
}

func TestMobileSyncKnowledgeMetadataBoundary(t *testing.T) {
	_, cloud, dir, h := setupMobileSyncTestEnv(t, "u-know", "tok-know")

	doc := knowledgeDoc{
		ID:          "k1",
		Name:        `C:\Users\SecretUser\Documents\paper-secret.pdf`,
		Kind:        "pdf",
		SHA256:      "abc123def456",
		SizeBytes:   4096,
		Status:      "ready",
		Created:     1500,
		UpdatedAtMS: 1600,
		CategoryID:  "cat-research",
		Content:     "FULL_ORIGINAL_PAPER_TEXT_MUST_NOT_SYNC",
		Summary:     "EXCERPT_MUST_NOT_SYNC",
		Chunks:      []knowledgeChunk{{ID: "k1:0", DocID: "k1", Text: "CHUNK_TEXT_MUST_NOT_SYNC"}},
	}
	if err := writeSyncJSONList(filepath.Join(dir, "knowledge.json"), []knowledgeDoc{doc}); err != nil {
		t.Fatal(err)
	}
	res := postMobileSync(t, h, `{"action":"sync-push","kinds":["knowledge"]}`, 200)
	if res["state"] != "synced" || res["uploaded"].(float64) != 1 {
		t.Fatalf("knowledge sync failed: %+v", res)
	}
	pushed, ok := cloud.get("tok-know", "knowledge", "k1")
	if !ok {
		t.Fatal("knowledge k1 not uploaded")
	}
	for _, forbidden := range []string{"FULL_ORIGINAL_PAPER_TEXT", "CHUNK_TEXT", "EXCERPT_MUST_NOT_SYNC", `C:\Users`, "SecretUser", "chunks", "content", "vector", "embedding", "api_key"} {
		if strings.Contains(pushed.Payload, forbidden) {
			t.Fatalf("knowledge metadata payload leaked %q: %s", forbidden, pushed.Payload)
		}
	}
	var meta syncKnowledgeMeta
	if err := json.Unmarshal([]byte(pushed.Payload), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Title != "paper-secret.pdf" || meta.CategoryID != "cat-research" || meta.SHA256 != "abc123def456" || meta.SizeBytes != 4096 || meta.Status != "ready" || meta.SourceKind != "pdf" || meta.UpdatedAtMS != 1600 {
		t.Fatalf("knowledge metadata mismatch: %+v", meta)
	}
	if meta.Blob == nil || meta.Blob.FileID == "" {
		t.Fatal("knowledge full-content blob ref missing")
	}

	// 新电脑 B：同账号（相同共享云端、同会话凭证）从私有云块拉取完整资料正文和分块。
	dB, _, dirB, hB := setupMobileSyncTestEnv(t, "u-know", "tok-know")
	dB.mobileSync.transport = cloud
	pullB := postMobileSync(t, hB, `{"action":"sync-push","kinds":["knowledge"]}`, 200)
	if pullB["downloaded"].(float64) != 1 {
		t.Fatalf("B computer knowledge pull failed: %+v", pullB)
	}
	rowsB, err := readSyncJSONList[knowledgeDoc](filepath.Join(dirB, "knowledge.json"))
	if err != nil || len(rowsB) != 1 || rowsB[0].Content != doc.Content || len(rowsB[0].Chunks) != 1 || rowsB[0].Name != "paper-secret.pdf" {
		t.Fatalf("B computer full knowledge content mismatch: rows=%+v err=%v", rowsB, err)
	}
}
