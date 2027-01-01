package main

// 研伴桌面端真实数据同步（v2）：
//   - 直接同步主程序读写的 projects/conversations/artifacts/knowledge.json，而非只写旁路副本；
//   - 覆盖任务产物、项目生成文件、资料库正文与分块、本地上传及项目工作区元数据；
//   - 大对象与二进制走私有云存储块（SHA-256 校验），保留三方合并、冲突决议与删除墓碑；
//   - 同步元数据按账号哈希隔离；同一台电脑切号先备份原账号工作区再切换活动文件；
//   - 密码、Token、API Key、分享口令等字段不进入同步载荷。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

var defaultMobileSyncKinds = []string{"project", "conversation", "artifact", "knowledge", "file", "ui_state"}
var liveWorkspaceFiles = []string{"projects.json", "projects.json.messages.json", "conversations.json", "artifacts.json", "knowledge.json", "knowledge-meta.json"}

type mobileSyncCloudItem struct {
	Kind        string `json:"kind"`
	SyncID      string `json:"sync_id"`
	Payload     string `json:"payload"`
	UpdatedAtMS int64  `json:"updated_at_ms"`
	Deleted     bool   `json:"deleted"`
}

type mobileSyncTransport interface {
	msyncPull(ctx context.Context, accessToken string, kinds []string) ([]mobileSyncCloudItem, error)
	msyncPush(ctx context.Context, accessToken string, items []mobileSyncCloudItem) error
}

func (c *miniQRClient) msyncPull(ctx context.Context, accessToken string, kinds []string) ([]mobileSyncCloudItem, error) {
	return c.msyncPullCompatible(ctx, accessToken, kinds)
}

func (c *miniQRClient) msyncPush(ctx context.Context, accessToken string, items []mobileSyncCloudItem) error {
	return c.msyncPushCompatible(ctx, accessToken, items)
}

func (d *miniQRDesktop) syncSession(ctx context.Context) (string, string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ensureFresh(ctx)
	rec, ok := d.saved()
	if !ok || rec.User == nil || rec.User.ID == "" || rec.Access == "" || rec.Expiry <= time.Now().UnixMilli() {
		return "local", "", false
	}
	sum := sha256.Sum256([]byte(rec.User.ID))
	return fmt.Sprintf("%x", sum), rec.Access, true
}

type mobileSyncResolution struct {
	Kind     string `json:"kind"`
	SyncID   string `json:"sync_id"`
	Choice   string `json:"choice"`
	Revision string `json:"revision"`
}

type mobileSyncRequest struct {
	Action      string                 `json:"action"`
	Kinds       []string               `json:"kinds,omitempty"`
	Resolutions []mobileSyncResolution `json:"resolutions,omitempty"`
	UI          map[string]string      `json:"ui,omitempty"`
}

type mobileSyncConflict struct {
	Kind     string `json:"kind"`
	SyncID   string `json:"sync_id"`
	Revision string `json:"revision"`
}

type mobileSyncRecord struct {
	Kind        string `json:"kind"`
	SyncID      string `json:"sync_id"`
	BaseHash    string `json:"base_hash"`
	UpdatedAtMS int64  `json:"updated_at_ms"`
	Deleted     bool   `json:"deleted"`
}

type mobileSyncStateFile struct {
	State      string                      `json:"state"`
	Uploaded   int                         `json:"uploaded"`
	Downloaded int                         `json:"downloaded"`
	Deleted    int                         `json:"deleted"`
	Conflicts  []mobileSyncConflict        `json:"conflicts"`
	LastSyncMS int64                       `json:"last_sync_ms"`
	Records    map[string]mobileSyncRecord `json:"records"`
}

type mobileSyncResponse struct {
	OK         bool                 `json:"ok"`
	State      string               `json:"state"`
	Uploaded   int                  `json:"uploaded"`
	Downloaded int                  `json:"downloaded"`
	Deleted    int                  `json:"deleted"`
	Conflicts  []mobileSyncConflict `json:"conflicts"`
	LastSyncMS int64                `json:"last_sync_ms"`
	AccountKey string               `json:"account_key"`
	UI         map[string]string    `json:"ui,omitempty"`
}

type syncProjectItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Created      int64  `json:"created_at_ms"`
	Updated      int64  `json:"updated_at_ms"`
	TaskCount    int    `json:"task_count"`
	// 项目窗口/墓碑/Bot 池/根目录随项目同步；旧客户端载荷缺省这些字段时
	// applyRemoteProject 会保留本机原值，避免同步写回把扩展字段抹掉。
	RootPath   string                   `json:"rootPath,omitempty"`
	Windows    []projectWindow          `json:"windows,omitempty"`
	Tombstones []projectWindowTombstone `json:"tombstones,omitempty"`
	Bots       []map[string]any         `json:"bots,omitempty"`
	// 窗口/群聊消息（主程序持久化在 projects.json.messages.json），随项目按消息 ID 合并同步。
	Messages []projectMessage `json:"messages,omitempty"`
}

type syncConversationItem struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Messages    []chatMessage `json:"messages"`
	UpdatedAtMS int64         `json:"updated_at_ms,omitempty"`
}

type syncBlobRef struct {
	FileID string `json:"file_id"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Ext    string `json:"ext"`
}

type syncKnowledgeMeta struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	CategoryID  string       `json:"category_id,omitempty"`
	UpdatedAtMS int64        `json:"updated_at_ms"`
	SHA256      string       `json:"sha256"`
	SizeBytes   int64        `json:"size_bytes"`
	Status      string       `json:"status"`
	SourceKind  string       `json:"source_kind"`
	Blob        *syncBlobRef `json:"__blob,omitempty"`
}

type mobileSyncStores struct {
	projects  *projects
	chat      *chatStore
	artifacts *artifactStore
	knowledge *knowledgeStore
}

type mobileSyncService struct {
	mu           sync.Mutex
	root         string
	transport    mobileSyncTransport
	session      func(context.Context) (string, string, bool)
	accountKey   func() string
	now          func() time.Time
	stores       *mobileSyncStores
	kick         chan struct{}
	blobDisabled atomic.Bool
}

func newMobileSyncService(root string, desktopQR *miniQRDesktop) *mobileSyncService {
	var transport mobileSyncTransport
	var session func(context.Context) (string, string, bool)
	var accountKey func() string
	if desktopQR != nil {
		if client, ok := desktopQR.svc.(mobileSyncTransport); ok {
			transport = client
		}
		session = desktopQR.syncSession
		accountKey = desktopQR.accountKey
	}
	return &mobileSyncService{
		root: root, transport: transport, session: session, accountKey: accountKey,
		now: time.Now, kick: make(chan struct{}, 1),
	}
}

func (s *mobileSyncService) clockMS() int64 {
	if s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func mobileSyncValidKind(kind string) bool {
	switch kind {
	case "project", "conversation", "artifact", "knowledge", "file", "ui_state":
		return true
	}
	return false
}

func mobileSyncValidID(id string) bool {
	return strings.TrimSpace(id) == id && id != "" && len(id) <= 128 && strings.IndexFunc(id, unicode.IsControl) < 0
}

func mobileSyncRecordKey(kind, syncID string) string { return kind + ":" + syncID }

func mobileSyncPayloadHash(payload string, deleted bool) string {
	if deleted {
		return "deleted"
	}
	var parsed any
	if json.Unmarshal([]byte(payload), &parsed) == nil {
		if canonical, err := json.Marshal(parsed); err == nil {
			sum := sha256.Sum256(canonical)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func localHashForRaw(kind string, raw []byte, force bool) string {
	if isBlobSyncKind(kind, raw, force) {
		return sha256HexBytes(raw)
	}
	return mobileSyncPayloadHash(string(raw), false)
}

func mobileSyncConflictRevision(kind, syncID, localHash string, localUpdated int64, remoteHash string, remoteUpdated int64) string {
	raw := fmt.Sprintf("%s|%s|%s|%d|%s|%d", kind, syncID, localHash, localUpdated, remoteHash, remoteUpdated)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:12])
}

func sanitizeSyncTitle(name string) string {
	name = strings.TrimSpace(name)
	if strings.ContainsAny(name, `/\`) {
		name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	}
	if name == "" || name == "." {
		return "未命名文件"
	}
	return name
}

func knowledgeDocToSyncMeta(doc knowledgeDoc) syncKnowledgeMeta {
	updated := doc.UpdatedAtMS
	if updated == 0 {
		updated = doc.Created
	}
	return syncKnowledgeMeta{
		ID: doc.ID, Title: sanitizeSyncTitle(doc.Name), CategoryID: doc.CategoryID,
		UpdatedAtMS: updated, SHA256: doc.SHA256, SizeBytes: doc.SizeBytes,
		Status: doc.Status, SourceKind: doc.Kind,
	}
}

func (s *mobileSyncService) accountDir(accountKey string) string {
	return filepath.Join(s.root, "accounts", accountKey)
}

func (s *mobileSyncService) loadState(accountKey string) (mobileSyncStateFile, bool, error) {
	path := filepath.Join(s.accountDir(accountKey), "sync-state.json")
	state := mobileSyncStateFile{State: "idle", Conflicts: []mobileSyncConflict{}, Records: map[string]mobileSyncRecord{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, false, nil
	}
	if err != nil || len(data) > 32<<20 || json.Unmarshal(data, &state) != nil {
		return state, false, errors.New("同步状态文件损坏或不可读")
	}
	if state.State == "" {
		state.State = "idle"
	}
	if state.Conflicts == nil {
		state.Conflicts = []mobileSyncConflict{}
	}
	if state.Records == nil {
		state.Records = map[string]mobileSyncRecord{}
	}
	return state, true, nil
}

func (s *mobileSyncService) saveState(accountKey string, state mobileSyncStateFile) error {
	if state.Conflicts == nil {
		state.Conflicts = []mobileSyncConflict{}
	}
	if state.Records == nil {
		state.Records = map[string]mobileSyncRecord{}
	}
	return durableWriteJSON(filepath.Join(s.accountDir(accountKey), "sync-state.json"), state, 0600)
}

func readSyncJSONList[T any](path string) ([]T, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []T{}, nil
	}
	if err != nil || len(data) > 256<<20 {
		return nil, errors.New("账号数据读取失败")
	}
	var rows []T
	if json.Unmarshal(data, &rows) != nil || rows == nil {
		return nil, errors.New("账号数据格式损坏")
	}
	return rows, nil
}

func writeSyncJSONList[T any](path string, rows []T) error {
	if rows == nil {
		rows = []T{}
	}
	return durableWriteJSON(path, rows, 0600)
}

type mobileSyncFailure struct {
	status  int
	code    string
	message string
}

func (e *mobileSyncFailure) Error() string { return e.message }

func syncFail(status int, code, msg string) *mobileSyncFailure {
	return &mobileSyncFailure{status: status, code: code, message: msg}
}

func (s *mobileSyncService) serve(w http.ResponseWriter, r *http.Request) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "application/json" {
		writeJSONError(w, 415, "invalid_request", "同步接口需要 application/json 请求体")
		return
	}
	var req mobileSyncRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSONError(w, 400, "invalid_request", "同步请求字段不合法")
		return
	}
	if req.Action != "status" && req.Action != "sync-push" {
		writeJSONError(w, 400, "invalid_request", "不支持的同步操作")
		return
	}
	if req.Action == "status" && (len(req.Resolutions) > 0 || req.UI != nil) {
		writeJSONError(w, 400, "invalid_request", "查询同步状态不能附带冲突决议或界面数据")
		return
	}
	kinds := req.Kinds
	if len(kinds) == 0 {
		kinds = append([]string{}, defaultMobileSyncKinds...)
	} else {
		seenKinds := map[string]bool{}
		for _, kind := range kinds {
			if !mobileSyncValidKind(kind) || seenKinds[kind] {
				writeJSONError(w, 400, "invalid_request", "同步数据类型无效")
				return
			}
			seenKinds[kind] = true
		}
	}
	resMap := map[string]mobileSyncResolution{}
	for _, res := range req.Resolutions {
		if !mobileSyncValidKind(res.Kind) || !mobileSyncValidID(res.SyncID) || (res.Choice != "local" && res.Choice != "remote") || !mobileSyncValidID(res.Revision) {
			writeJSONError(w, 400, "invalid_request", "冲突决议必须包含有效 kind、sync_id、choice 和 revision")
			return
		}
		key := mobileSyncRecordKey(res.Kind, res.SyncID)
		if _, dup := resMap[key]; dup {
			writeJSONError(w, 400, "invalid_request", "同一条记录不能重复提交冲突决议")
			return
		}
		resMap[key] = res
	}
	if s.session == nil || s.accountKey == nil {
		writeJSONError(w, 503, "sync_unavailable", "账号服务未就绪")
		return
	}
	userKey, token, loggedIn := s.session(r.Context())
	if !loggedIn || userKey == "" || userKey == "local" || token == "" {
		writeJSONError(w, 401, "login_required", "请先登录微信账号")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Action == "status" {
		s.serveStatus(w, userKey)
		return
	}
	resp, failure := s.syncLocked(r.Context(), userKey, token, kinds, &req, resMap)
	if failure != nil {
		writeJSONError(w, failure.status, failure.code, failure.message)
		return
	}
	emitChat(w, resp)
}

func (s *mobileSyncService) serveStatus(w http.ResponseWriter, userKey string) {
	if s.accountKey != nil && s.accountKey() != userKey {
		writeJSONError(w, 409, "account_changed", "账号已切换")
		return
	}
	state, _, err := s.loadState(userKey)
	if err != nil {
		writeJSONError(w, 500, "sync_storage_error", err.Error())
		return
	}
	emitChat(w, mobileSyncResponse{
		OK: true, State: state.State, Uploaded: state.Uploaded, Downloaded: state.Downloaded,
		Deleted: state.Deleted, Conflicts: state.Conflicts, LastSyncMS: state.LastSyncMS,
		AccountKey: userKey, UI: s.loadUISnapshot(userKey),
	})
}

func (s *mobileSyncService) requestAutoSync() {
	if s == nil {
		return
	}
	if s.kick == nil {
		s.kick = make(chan struct{}, 1)
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *mobileSyncService) runAutoSync(ctx context.Context) {
	if s.kick == nil {
		s.kick = make(chan struct{}, 1)
	}
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	var lastKey string
	var lastRun time.Time
	runOnce := func() {
		if s.session == nil {
			return
		}
		userKey, _, ok := s.session(ctx)
		if !ok || userKey == "local" {
			lastKey = ""
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.accountKey != nil && s.accountKey() != userKey {
			return
		}
		nowTime := time.Now()
		if userKey == lastKey && nowTime.Sub(lastRun) < 45*time.Second {
			return
		}
		uk, token, ok := s.session(ctx)
		if !ok || token == "" {
			return
		}
		_, _ = s.syncLocked(ctx, uk, token, append([]string{}, defaultMobileSyncKinds...), nil, nil)
		lastKey, lastRun = uk, time.Now()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			runOnce()
		case <-ticker.C:
			runOnce()
		case <-s.kick:
			runOnce()
		}
	}
}

type localSyncEntry struct {
	Kind        string
	SyncID      string
	Raw         []byte
	Summary     map[string]any
	Ext         string
	ForceBlob   bool
	Hash        string
	UpdatedAtMS int64
	Deleted     bool
	Exists      bool
}

type remoteSyncEntry struct {
	Kind        string
	SyncID      string
	Item        mobileSyncCloudItem
	Hash        string
	UpdatedAtMS int64
	Deleted     bool
	Exists      bool
}

func (s *mobileSyncService) syncLocked(parentCtx context.Context, userKey, token string, kinds []string, req *mobileSyncRequest, resMap map[string]mobileSyncResolution) (mobileSyncResponse, *mobileSyncFailure) {
	if s.transport == nil {
		return mobileSyncResponse{}, syncFail(503, "sync_unavailable", "云同步服务未配置")
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if s.accountKey != nil && s.accountKey() != userKey {
					cancel()
					return
				}
			}
		}
	}()

	remoteItems, err := s.transport.msyncPull(ctx, token, kinds)
	if s.accountKey != nil && s.accountKey() != userKey {
		return mobileSyncResponse{}, syncFail(409, "account_changed", "账号已切换，已中断旧同步请求")
	}
	if err != nil {
		return mobileSyncResponse{}, s.mapTransportFailure(err, "无法拉取云端同步数据")
	}

	s.prepareAccountWorkspace(userKey)
	if req != nil && req.UI != nil {
		if f := s.saveIncomingUISnapshot(userKey, req.UI); f != nil {
			return mobileSyncResponse{}, f
		}
	}
	uiMap := s.loadUISnapshot(userKey)
	state, _, err := s.loadState(userKey)
	if err != nil {
		return mobileSyncResponse{}, syncFail(500, "sync_storage_error", err.Error())
	}
	kindSet := map[string]bool{}
	for _, k := range kinds {
		kindSet[k] = true
	}

	localMap := map[string]localSyncEntry{}
	for kind := range kindSet {
		entries, rf := s.localEntriesForKind(kind, uiMap, time.Now().UnixMilli(), userKey)
		if rf != nil {
			return mobileSyncResponse{}, rf
		}
		for key, loc := range entries {
			localMap[key] = loc
		}
	}

	remoteMap := map[string]remoteSyncEntry{}
	for _, item := range remoteItems {
		if !kindSet[item.Kind] || !mobileSyncValidID(item.SyncID) {
			continue
		}
		key := mobileSyncRecordKey(item.Kind, item.SyncID)
		remoteMap[key] = remoteSyncEntry{
			Kind: item.Kind, SyncID: item.SyncID, Item: item,
			Hash: remoteItemHash(item), UpdatedAtMS: item.UpdatedAtMS, Deleted: item.Deleted, Exists: true,
		}
	}

	allKeys := map[string][2]string{}
	for key, rec := range state.Records {
		if kindSet[rec.Kind] {
			allKeys[key] = [2]string{rec.Kind, rec.SyncID}
		}
	}
	for key, loc := range localMap {
		allKeys[key] = [2]string{loc.Kind, loc.SyncID}
	}
	for key, rem := range remoteMap {
		allKeys[key] = [2]string{rem.Kind, rem.SyncID}
	}
	sortedKeys := make([]string, 0, len(allKeys))
	for key := range allKeys {
		sortedKeys = append(sortedKeys, key)
	}
	sort.Strings(sortedKeys)

	nowMS := s.clockMS()
	toPush := []mobileSyncCloudItem{}
	applyRemote := []remoteSyncEntry{}
	nextRecords := make(map[string]mobileSyncRecord, len(state.Records))
	for k, v := range state.Records {
		nextRecords[k] = v
	}
	conflicts := []mobileSyncConflict{}
	matchedRes := map[string]bool{}
	var uploaded, downloaded, deleted int

	for _, key := range sortedKeys {
		pair := allKeys[key]
		kind, syncID := pair[0], pair[1]
		base, hasBase := state.Records[key]
		loc, hasLoc := localMap[key]
		rem, hasRem := remoteMap[key]

		localDeleted, localHash, localUpdated := loc.Deleted, loc.Hash, loc.UpdatedAtMS
		if !hasLoc {
			localDeleted, localHash, localUpdated = true, "deleted", nowMS
		}
		remoteDeleted, remoteHash, remoteUpdated := rem.Deleted, rem.Hash, rem.UpdatedAtMS

		var localChanged, remoteChanged bool
		if !hasBase {
			localChanged = hasLoc && !localDeleted
			remoteChanged = hasRem && !remoteDeleted
			if hasLoc && localDeleted && !hasRem {
				localChanged = true
			}
			if hasRem && remoteDeleted && !hasLoc {
				remoteChanged = false
			}
		} else {
			localChanged = localHash != base.BaseHash || localDeleted != base.Deleted
			if !localChanged {
				localUpdated = base.UpdatedAtMS
			}
			remoteChanged = hasRem && (remoteHash != base.BaseHash || remoteDeleted != base.Deleted)
		}

		pushLocal := func() error {
			payload := "{}"
			if !localDeleted {
				p, buildErr := s.buildPushPayload(ctx, token, loc)
				if buildErr != nil {
					return buildErr
				}
				payload = p
			}
			ts := localUpdated
			if ts <= 0 {
				ts = nowMS
			}
			toPush = append(toPush, mobileSyncCloudItem{Kind: kind, SyncID: syncID, Payload: payload, UpdatedAtMS: ts, Deleted: localDeleted})
			if localDeleted {
				deleted++
			} else {
				uploaded++
			}
			nextRecords[key] = mobileSyncRecord{Kind: kind, SyncID: syncID, BaseHash: localHash, UpdatedAtMS: ts, Deleted: localDeleted}
			return nil
		}
		pullRemote := func() {
			ts := remoteUpdated
			if ts <= 0 {
				ts = nowMS
			}
			applyRemote = append(applyRemote, rem)
			if remoteDeleted {
				deleted++
			} else {
				downloaded++
			}
			nextRecords[key] = mobileSyncRecord{Kind: kind, SyncID: syncID, BaseHash: remoteHash, UpdatedAtMS: ts, Deleted: remoteDeleted}
		}

		switch {
		case !localChanged && !remoteChanged:
			if hasRem && remoteDeleted && !hasBase {
				nextRecords[key] = mobileSyncRecord{Kind: kind, SyncID: syncID, BaseHash: "deleted", UpdatedAtMS: remoteUpdated, Deleted: true}
			}
		case localChanged && !remoteChanged:
			if err := pushLocal(); err != nil {
				if s.accountKey != nil && s.accountKey() != userKey {
					return mobileSyncResponse{}, syncFail(409, "account_changed", "账号已切换，已中断上传")
				}
				return mobileSyncResponse{}, syncFail(503, "sync_unavailable", "上传云端文件失败，请检查网络或云存储空间")
			}
		case !localChanged && remoteChanged:
			pullRemote()
		default:
			if localHash == remoteHash && localDeleted == remoteDeleted {
				ts := localUpdated
				if remoteUpdated > ts {
					ts = remoteUpdated
				}
				nextRecords[key] = mobileSyncRecord{Kind: kind, SyncID: syncID, BaseHash: localHash, UpdatedAtMS: ts, Deleted: localDeleted}
				continue
			}
			rev := mobileSyncConflictRevision(kind, syncID, localHash, localUpdated, remoteHash, remoteUpdated)
			res, hasRes := resMap[key]
			if !hasRes {
				conflicts = append(conflicts, mobileSyncConflict{Kind: kind, SyncID: syncID, Revision: rev})
				continue
			}
			if res.Revision != rev {
				return mobileSyncResponse{}, syncFail(409, "stale_resolution", "冲突版本已过期，请重新同步获取最新冲突后再选择")
			}
			matchedRes[key] = true
			if res.Choice == "local" {
				if err := pushLocal(); err != nil {
					return mobileSyncResponse{}, syncFail(503, "sync_unavailable", "上传冲突版本失败，请稍后重试")
				}
			} else {
				pullRemote()
			}
		}
	}

	for key := range resMap {
		if !matchedRes[key] {
			return mobileSyncResponse{}, syncFail(409, "stale_resolution", "冲突状态已变化，请重新同步获取最新冲突后再选择")
		}
	}
	if len(toPush) > 0 {
		if s.accountKey != nil && s.accountKey() != userKey {
			return mobileSyncResponse{}, syncFail(409, "account_changed", "账号已切换，已中断旧同步请求")
		}
		if err := s.transport.msyncPush(ctx, token, toPush); err != nil {
			if s.accountKey != nil && s.accountKey() != userKey {
				return mobileSyncResponse{}, syncFail(409, "account_changed", "账号已切换，已中断旧同步请求")
			}
			return mobileSyncResponse{}, s.mapTransportFailure(err, "上传云端同步数据失败")
		}
	}
	if s.accountKey != nil && s.accountKey() != userKey {
		return mobileSyncResponse{}, syncFail(409, "account_changed", "账号已切换，已阻止串写")
	}

	uiDirty := false
	if len(applyRemote) > 0 {
		priority := map[string]int{"ui_state": 0, "project": 1, "conversation": 2, "artifact": 3, "knowledge": 4, "file": 5}
		sort.SliceStable(applyRemote, func(i, j int) bool { return priority[applyRemote[i].Kind] < priority[applyRemote[j].Kind] })
		if f := s.applyRemoteEntries(ctx, token, userKey, applyRemote, uiMap, &uiDirty); f != nil {
			return mobileSyncResponse{}, f
		}
	}
	if uiDirty {
		if err := s.saveUISnapshot(userKey, uiMap); err != nil {
			return mobileSyncResponse{}, syncFail(500, "sync_storage_error", "保存工作区同步快照失败")
		}
	}

	nextState := "synced"
	if len(conflicts) > 0 {
		nextState = "conflict"
	}
	newState := mobileSyncStateFile{
		State: nextState, Uploaded: uploaded, Downloaded: downloaded, Deleted: deleted,
		Conflicts: conflicts, LastSyncMS: nowMS, Records: nextRecords,
	}
	if err := s.saveState(userKey, newState); err != nil {
		return mobileSyncResponse{}, syncFail(500, "sync_storage_error", err.Error())
	}
	s.cacheCurrentWorkspace(userKey)
	return mobileSyncResponse{
		OK: true, State: nextState, Uploaded: uploaded, Downloaded: downloaded, Deleted: deleted,
		Conflicts: conflicts, LastSyncMS: nowMS, AccountKey: userKey, UI: uiMap,
	}, nil
}

func (s *mobileSyncService) mapTransportFailure(err error, fallback string) *mobileSyncFailure {
	var ce *miniCloudError
	if errors.As(err, &ce) && (ce.Code == "UNAUTHORIZED" || ce.Code == "SESSION_EXPIRED" || ce.Code == "INVALID_TOKEN") {
		return syncFail(401, "login_required", "登录态已失效，请重新登录")
	}
	var qr *miniQRError
	if errors.As(err, &qr) {
		return syncFail(401, "login_required", "登录态已失效，请重新登录")
	}
	return syncFail(503, "sync_unavailable", fallback)
}

func (s *mobileSyncService) buildPushPayload(ctx context.Context, token string, loc localSyncEntry) (string, error) {
	if !isBlobSyncKind(loc.Kind, loc.Raw, loc.ForceBlob) {
		return string(loc.Raw), nil
	}
	// 线上云函数若尚未升级到支持 sync_blob_* 的版本，自动降级为内联载荷 + 传输层分片，
	// 保证设置、文件、资料库正文仍能跨机同步，不因云端缺接口而整体中断。
	inlineFallback := func() (string, error) {
		if loc.Kind == "file" {
			raw, err := json.Marshal(map[string]any{"summary": loc.Summary, "raw_b64": base64.StdEncoding.EncodeToString(loc.Raw)})
			return string(raw), err
		}
		return string(loc.Raw), nil
	}
	if s.blobDisabled.Load() {
		return inlineFallback()
	}
	bt, ok := s.transport.(mobileSyncBlobTransport)
	if !ok {
		return inlineFallback()
	}
	ext := cleanSyncExt(loc.Ext)
	fileID, err := bt.msyncUploadBlob(ctx, token, sha256HexBytes(loc.Raw), ext, loc.Raw)
	if err != nil {
		if isUnsupportedBlobActionErr(err) {
			s.blobDisabled.Store(true)
			return inlineFallback()
		}
		return "", err
	}
	ref := syncBlobRef{FileID: fileID, SHA256: sha256HexBytes(loc.Raw), Size: int64(len(loc.Raw)), Ext: ext}
	if loc.Kind == "knowledge" {
		var doc knowledgeDoc
		if err := json.Unmarshal(loc.Raw, &doc); err != nil {
			return "", err
		}
		meta := knowledgeDocToSyncMeta(doc)
		meta.Blob = &ref
		raw, err := json.Marshal(meta)
		return string(raw), err
	}
	raw, err := json.Marshal(map[string]any{"summary": loc.Summary, "__blob": ref})
	return string(raw), err
}

func isBlobSyncKind(kind string, raw []byte, force bool) bool {
	if kind == "knowledge" || kind == "ui_state" || kind == "file" {
		return true
	}
	return force || len(raw) > syncInlineLimitBytes
}

func remoteItemHash(item mobileSyncCloudItem) string {
	if item.Deleted {
		return "deleted"
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(item.Payload), &parsed) == nil {
		if blob, ok := parsed["__blob"].(map[string]any); ok {
			if sha, ok := blob["sha256"].(string); ok && sha != "" {
				return strings.ToLower(sha)
			}
		}
		if rawB64, ok := parsed["raw_b64"].(string); ok {
			if raw, err := base64.StdEncoding.DecodeString(rawB64); err == nil {
				return sha256HexBytes(raw)
			}
		}
	}
	// 对原本走 ForceBlob/大载荷通道的逻辑类型，本地哈希是原始字节 SHA-256（非 canonical JSON 哈希）。
	if isBlobSyncKind(item.Kind, []byte(item.Payload), len(item.Payload) > syncInlineLimitBytes) {
		return sha256HexBytes([]byte(item.Payload))
	}
	return mobileSyncPayloadHash(item.Payload, false)
}

func (s *mobileSyncService) downloadRemoteRaw(ctx context.Context, token string, rem remoteSyncEntry) ([]byte, error) {
	var parsed map[string]any
	if json.Unmarshal([]byte(rem.Item.Payload), &parsed) != nil {
		return nil, errors.New("远端同步载荷不是有效 JSON")
	}
	blob, hasBlob := parsed["__blob"].(map[string]any)
	if !hasBlob {
		if rawB64, ok := parsed["raw_b64"].(string); ok {
			raw, err := base64.StdEncoding.DecodeString(rawB64)
			if err != nil {
				return nil, errors.New("远端内联文件解码失败")
			}
			return raw, nil
		}
		return []byte(rem.Item.Payload), nil
	}
	bt, ok := s.transport.(mobileSyncBlobTransport)
	if !ok {
		return nil, errors.New("当前传输通道不支持云存储下载")
	}
	fileID, _ := blob["file_id"].(string)
	expectedSHA, _ := blob["sha256"].(string)
	return bt.msyncDownloadBlob(ctx, token, fileID, expectedSHA)
}

func projectSyncMessagesPath() string { return "projects.json.messages.json" }

func (s *mobileSyncService) readLiveProjectMessages() (map[string][]projectMessage, error) {
	if s.stores != nil && s.stores.projects != nil {
		p := s.stores.projects
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.readMessages()
	}
	out := map[string][]projectMessage{}
	data, err := os.ReadFile(filepath.Join(s.root, projectSyncMessagesPath()))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil || len(data) > 32<<20 || json.Unmarshal(data, &out) != nil || out == nil {
		return map[string][]projectMessage{}, nil
	}
	return out, nil
}

func (s *mobileSyncService) mergeLiveProjectMessages(incoming map[string][]projectMessage) error {
	if len(incoming) == 0 {
		return nil
	}
	if s.stores != nil && s.stores.projects != nil {
		p := s.stores.projects
		p.mu.Lock()
		defer p.mu.Unlock()
		all, err := p.readMessages()
		if err != nil {
			return err
		}
		for pid, rows := range incoming {
			merged := mergeProjectMessages(all[pid], rows)
			if len(merged) == 0 {
				delete(all, pid)
			} else {
				all[pid] = merged
			}
		}
		return p.writeMessages(all)
	}
	all, err := s.readLiveProjectMessages()
	if err != nil {
		return err
	}
	for pid, rows := range incoming {
		merged := mergeProjectMessages(all[pid], rows)
		if len(merged) == 0 {
			delete(all, pid)
		} else {
			all[pid] = merged
		}
	}
	return durableWriteJSON(filepath.Join(s.root, projectSyncMessagesPath()), all, 0600)
}

func projectMessageWindowID(m projectMessage) string {
	for _, wid := range []string{m.WindowID, m.WindowIDSnake, m.RoomID} {
		if strings.TrimSpace(wid) != "" {
			return strings.TrimSpace(wid)
		}
	}
	return "main"
}

// mergeProjectMessages 按消息 ID 并集合并，保留较新内容，并按后端规则每个窗口只留最近 200 条（总量封顶 2000）。
func mergeProjectMessages(lists ...[]projectMessage) []projectMessage {
	byID := map[string]projectMessage{}
	for _, list := range lists {
		for _, m := range list {
			m.ID = strings.TrimSpace(m.ID)
			if m.ID == "" || utf8.RuneCountInString(m.Text) > 32768 {
				continue
			}
			wid := projectMessageWindowID(m)
			m.WindowID, m.WindowIDSnake = wid, wid
			if old, ok := byID[m.ID]; !ok || m.TS >= old.TS {
				byID[m.ID] = m
			}
		}
	}
	merged := make([]projectMessage, 0, len(byID))
	for _, m := range byID {
		merged = append(merged, m)
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].TS < merged[j].TS })
	counts := map[string]int{}
	keep := make([]bool, len(merged))
	for i := len(merged) - 1; i >= 0; i-- {
		wid := projectMessageWindowID(merged[i])
		if counts[wid] < 200 {
			keep[i] = true
			counts[wid]++
		}
	}
	out := make([]projectMessage, 0, len(merged))
	for i, m := range merged {
		if keep[i] {
			out = append(out, m)
		}
	}
	if len(out) > 2000 {
		out = out[len(out)-2000:]
	}
	return out
}

func mergeProjectTombstoneLists(lists ...[]projectWindowTombstone) []projectWindowTombstone {
	byID := map[string]projectWindowTombstone{}
	order := []string{}
	for _, list := range lists {
		for _, t := range list {
			id := strings.TrimSpace(t.ID)
			if id == "" {
				continue
			}
			if old, ok := byID[id]; ok {
				if t.DeletedAt > old.DeletedAt {
					old.DeletedAt = t.DeletedAt
				}
				if t.Name != "" {
					old.Name = t.Name
				}
				byID[id] = old
				continue
			}
			byID[id] = projectWindowTombstone{ID: id, Name: t.Name, DeletedAt: t.DeletedAt}
			order = append(order, id)
		}
	}
	if len(order) > 200 {
		order = order[len(order)-200:]
	}
	out := make([]projectWindowTombstone, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func scrubSyncBots(bots []map[string]any) []map[string]any {
	if bots == nil {
		return nil
	}
	if len(bots) > 200 {
		bots = bots[:200]
	}
	out := make([]map[string]any, 0, len(bots))
	for _, b := range bots {
		cleaned, ok := scrubUIValue(b).(map[string]any)
		if ok && cleaned != nil {
			out = append(out, cleaned)
		}
	}
	return out
}

// normalizeSyncedWindows 复用后端窗口规范化：过滤合法共享连接器、显式空 botIds 不被回填、保证唯一主窗口。
func normalizeSyncedWindows(wins []projectWindow, bots []map[string]any) []projectWindow {
	if len(wins) > 100 {
		wins = wins[:100]
	}
	botIDs := make([]string, 0, len(bots))
	for _, b := range bots {
		if id, ok := b["id"].(string); ok && strings.TrimSpace(id) != "" {
			botIDs = append(botIDs, strings.TrimSpace(id))
		}
	}
	prepared := make([]projectWindow, 0, len(wins))
	for _, w := range wins {
		if w.BotIDs == nil {
			w.BotIDs = []string{}
		}
		w.ExplicitMembers = true
		prepared = append(prepared, w)
	}
	now := time.Now().UnixMilli()
	out, err := projectNormalizeWindows(prepared, botIDs, false, nil, now)
	if err != nil || len(out) == 0 {
		return projectDefaultWindows(botIDs, now)
	}
	return out
}

func validProjectStoreID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func truncateSyncRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func projectFromSync(p syncProjectItem) project {
	root := truncateSyncRunes(strings.TrimSpace(p.RootPath), 1024)
	bots := scrubSyncBots(p.Bots)
	wins := normalizeSyncedWindows(p.Windows, bots)
	tombs := mergeProjectTombstoneLists(p.Tombstones)
	return project{
		ID: p.ID, Name: p.Name, Description: p.Description, Instructions: p.Instructions,
		Created: p.Created, Updated: p.Updated, TaskCount: p.TaskCount,
		RootPath: root, RootPathRaw: root, FolderPath: root,
		Windows: wins, Tombstones: tombs, Bots: bots,
	}
}

func syncFromProject(p project) syncProjectItem {
	root := strings.TrimSpace(p.RootPath)
	if root == "" {
		root = strings.TrimSpace(p.RootPathRaw)
	}
	if root == "" {
		root = strings.TrimSpace(p.FolderPath)
	}
	root = truncateSyncRunes(root, 1024)
	return syncProjectItem{
		ID: p.ID, Name: p.Name, Description: p.Description, Instructions: p.Instructions,
		Created: p.Created, Updated: p.Updated, TaskCount: p.TaskCount,
		RootPath: root, Windows: p.Windows, Tombstones: p.Tombstones, Bots: scrubSyncBots(p.Bots),
	}
}

// filterSyncProjectsForStore 过滤不符合后端 projects.read() 硬约束的项目，确保写回后 projects.json 始终可读。
func filterSyncProjectsForStore(rows []syncProjectItem) []syncProjectItem {
	if rows == nil {
		return []syncProjectItem{}
	}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	out := make([]syncProjectItem, 0, len(rows))
	for _, r := range rows {
		r.Name = strings.TrimSpace(r.Name)
		r.RootPath = truncateSyncRunes(strings.TrimSpace(r.RootPath), 1024)
		r.Tombstones = mergeProjectTombstoneLists(r.Tombstones)
		r.Bots = scrubSyncBots(r.Bots)
		r.Windows = normalizeSyncedWindows(r.Windows, r.Bots)
		if !validProjectStoreID(r.ID) || seenID[r.ID] || !projectNameValid(r.Name) {
			continue
		}
		lowerName := strings.ToLower(r.Name)
		if seenName[lowerName] || !projectTextValid(r.Description, r.Instructions) {
			continue
		}
		seenID[r.ID], seenName[lowerName] = true, true
		out = append(out, r)
		if len(out) >= 100 {
			break
		}
	}
	return out
}

func (s *mobileSyncService) readLiveProjects() ([]syncProjectItem, error) {
	if s.stores != nil && s.stores.projects != nil {
		p := s.stores.projects
		p.mu.Lock()
		defer p.mu.Unlock()
		rows, err := p.read()
		if err != nil {
			return nil, err
		}
		out := make([]syncProjectItem, 0, len(rows))
		for _, r := range rows {
			out = append(out, syncFromProject(r))
		}
		return out, nil
	}
	return readSyncJSONList[syncProjectItem](filepath.Join(s.root, "projects.json"))
}

func (s *mobileSyncService) writeLiveProjects(rows []syncProjectItem) error {
	clean := filterSyncProjectsForStore(rows)
	msgs := map[string][]projectMessage{}
	for _, r := range clean {
		if len(r.Messages) > 0 {
			msgs[r.ID] = r.Messages
		}
	}
	if s.stores != nil && s.stores.projects != nil {
		p := s.stores.projects
		out := make([]project, 0, len(clean))
		for _, r := range clean {
			out = append(out, projectFromSync(r))
		}
		p.mu.Lock()
		err := p.write(out)
		p.mu.Unlock()
		if err != nil {
			return err
		}
		return s.mergeLiveProjectMessages(msgs)
	}
	// 旁路文件模式（测试/无 Store 注入）：projects.json 写精简项目结构，群聊消息单独写入 .messages.json。
	slim := make([]syncProjectItem, 0, len(clean))
	for _, r := range clean {
		cp := r
		cp.Messages = nil
		slim = append(slim, cp)
	}
	if err := writeSyncJSONList(filepath.Join(s.root, "projects.json"), slim); err != nil {
		return err
	}
	return s.mergeLiveProjectMessages(msgs)
}

func (s *mobileSyncService) readLiveConversations() ([]conversation, error) {
	if s.stores != nil && s.stores.chat != nil {
		c := s.stores.chat
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.read()
	}
	return readSyncJSONList[conversation](filepath.Join(s.root, "conversations.json"))
}

func (s *mobileSyncService) writeLiveConversations(rows []conversation) error {
	if rows == nil {
		rows = []conversation{}
	}
	if len(rows) > 80 {
		rows = rows[:80]
	}
	if s.stores != nil && s.stores.chat != nil {
		c := s.stores.chat
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.write(rows)
	}
	return writeSyncJSONList(filepath.Join(s.root, "conversations.json"), rows)
}

func cleanArtifactForSync(a artifact) artifact {
	a.Shares = nil
	a.ShareToken = ""
	a.ShareURL = ""
	a.ShareCode = ""
	a.ShareCodeOn = false
	a.ShareDays = 0
	a.ShareExpiresAt = 0
	return a
}

func restoreLocalArtifactShares(a artifact, local []artifact) artifact {
	for _, old := range local {
		if old.ID == a.ID {
			a.Shares = old.Shares
			a.ShareToken = old.ShareToken
			a.ShareURL = old.ShareURL
			a.ShareCode = old.ShareCode
			a.ShareCodeOn = old.ShareCodeOn
			a.ShareDays = old.ShareDays
			a.ShareExpiresAt = old.ShareExpiresAt
			return a
		}
	}
	return a
}

func (s *mobileSyncService) readLiveArtifacts() ([]artifact, error) {
	if s.stores != nil && s.stores.artifacts != nil {
		st := s.stores.artifacts
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.read()
	}
	return readSyncJSONList[artifact](filepath.Join(s.root, "artifacts.json"))
}

func (s *mobileSyncService) writeLiveArtifacts(rows []artifact) error {
	if rows == nil {
		rows = []artifact{}
	}
	if len(rows) > 2000 {
		rows = rows[:2000]
	}
	if s.stores != nil && s.stores.artifacts != nil {
		st := s.stores.artifacts
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.write(rows)
	}
	return writeSyncJSONList(filepath.Join(s.root, "artifacts.json"), rows)
}

func (s *mobileSyncService) readLiveKnowledge() ([]knowledgeDoc, error) {
	if s.stores != nil && s.stores.knowledge != nil {
		ks := s.stores.knowledge
		ks.mu.Lock()
		defer ks.mu.Unlock()
		return ks.readRaw()
	}
	return readSyncJSONList[knowledgeDoc](filepath.Join(s.root, "knowledge.json"))
}

func (s *mobileSyncService) writeLiveKnowledge(rows []knowledgeDoc) error {
	if rows == nil {
		rows = []knowledgeDoc{}
	}
	if s.stores != nil && s.stores.knowledge != nil {
		ks := s.stores.knowledge
		ks.mu.Lock()
		defer ks.mu.Unlock()
		return ks.write(rows)
	}
	return writeSyncJSONList(filepath.Join(s.root, "knowledge.json"), rows)
}

func artifactSummary(a artifact) map[string]any {
	content := ""
	if len(a.Versions) > 0 {
		content = a.Versions[len(a.Versions)-1].Content
	}
	runes := []rune(content)
	if len(runes) > 90 {
		runes = runes[:90]
	}
	return map[string]any{
		"title": a.Title, "name": a.Title, "preview": string(runes),
		"size_bytes": len(content), "ext": artifactExtForKind(a.Kind), "kind": a.Kind,
	}
}

func artifactExtForKind(kind string) string {
	switch kind {
	case "sheet":
		return "csv"
	case "code":
		return "py"
	case "web", "html":
		return "html"
	case "image":
		return "png"
	}
	return "md"
}

func conversationSummary(c conversation) map[string]any {
	last := ""
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if strings.TrimSpace(c.Messages[i].Content) != "" {
			last = c.Messages[i].Content
			break
		}
	}
	runes := []rune(last)
	if len(runes) > 90 {
		runes = runes[:90]
	}
	raw, _ := json.Marshal(c)
	return map[string]any{
		"title": c.Title, "name": c.Title, "preview": string(runes),
		"message_count": len(c.Messages), "size_bytes": len(raw),
	}
}

func (s *mobileSyncService) localEntriesForKind(kind string, ui map[string]string, nowMS int64, userKey string) (map[string]localSyncEntry, *mobileSyncFailure) {
	out := map[string]localSyncEntry{}
	switch kind {
	case "project":
		rows, err := s.readLiveProjects()
		if err != nil {
			return nil, syncFail(500, "sync_storage_error", "读取本机项目失败")
		}
		msgsByProj, _ := s.readLiveProjectMessages()
		for _, p := range rows {
			if !mobileSyncValidID(p.ID) {
				continue
			}
			p.Messages = mergeProjectMessages(msgsByProj[p.ID])
			raw, _ := json.Marshal(p)
			ts := p.Updated
			if ts == 0 {
				ts = nowMS
			}
			out[mobileSyncRecordKey(kind, p.ID)] = localSyncEntry{
				Kind: kind, SyncID: p.ID, Raw: raw, Hash: localHashForRaw(kind, raw, false),
				UpdatedAtMS: ts, Exists: true, Summary: map[string]any{"title": p.Name, "name": p.Name, "preview": p.Description},
			}
		}
	case "conversation":
		rows, err := s.readLiveConversations()
		if err != nil {
			return nil, syncFail(500, "sync_storage_error", "读取本机对话失败")
		}
		convTS := nowMS
		if info, statErr := os.Stat(filepath.Join(s.root, "conversations.json")); statErr == nil && info.ModTime().UnixMilli() > 0 {
			convTS = info.ModTime().UnixMilli()
		}
		for _, c := range rows {
			if !mobileSyncValidID(c.ID) {
				continue
			}
			c.Effort = nil
			if c.Messages == nil {
				c.Messages = []chatMessage{}
			}
			raw, _ := json.Marshal(c)
			out[mobileSyncRecordKey(kind, c.ID)] = localSyncEntry{
				Kind: kind, SyncID: c.ID, Raw: raw, Hash: localHashForRaw(kind, raw, false),
				UpdatedAtMS: convTS, Exists: true, Summary: conversationSummary(c), Ext: "json",
			}
		}
	case "artifact":
		rows, err := s.readLiveArtifacts()
		if err != nil {
			return nil, syncFail(500, "sync_storage_error", "读取本地产物失败")
		}
		for _, a := range rows {
			if len(a.ID) != 32 || a.DeletedAt > 0 {
				continue
			}
			clean := cleanArtifactForSync(a)
			raw, _ := json.Marshal(clean)
			ts := a.Updated
			if ts == 0 {
				ts = nowMS
			}
			out[mobileSyncRecordKey(kind, a.ID)] = localSyncEntry{
				Kind: kind, SyncID: a.ID, Raw: raw, Hash: localHashForRaw(kind, raw, false),
				UpdatedAtMS: ts, Exists: true, Summary: artifactSummary(clean), Ext: artifactExtForKind(a.Kind),
			}
		}
	case "knowledge":
		rows, err := s.readLiveKnowledge()
		if err != nil {
			return nil, syncFail(500, "sync_storage_error", "读取资料库失败")
		}
		for _, d := range rows {
			if !mobileSyncValidID(d.ID) {
				continue
			}
			ts := knowledgeDocUpdatedMS(d)
			if ts == 0 {
				ts = nowMS
			}
			if knowledgeTombstone(d) {
				out[mobileSyncRecordKey(kind, d.ID)] = localSyncEntry{
					Kind: kind, SyncID: d.ID, Raw: []byte("{}"), Hash: "deleted", UpdatedAtMS: ts, Deleted: true, Exists: true,
				}
				continue
			}
			d.Name = sanitizeSyncTitle(d.Name)
			raw, _ := json.Marshal(d)
			out[mobileSyncRecordKey(kind, d.ID)] = localSyncEntry{
				Kind: kind, SyncID: d.ID, Raw: raw, Hash: sha256HexBytes(raw), ForceBlob: true,
				UpdatedAtMS: ts, Exists: true, Ext: cleanSyncExt(d.Kind), Summary: map[string]any{"title": d.Name, "name": d.Name, "size_bytes": d.SizeBytes},
			}
		}
	case "ui_state":
		if len(ui) == 0 {
			return out, nil
		}
		raw, _ := json.Marshal(ui)
		hash := sha256HexBytes(raw)
		updated := s.stableUITimestamp(userKey, hash, nowMS)
		out[mobileSyncRecordKey(kind, "current")] = localSyncEntry{
			Kind: kind, SyncID: "current", Raw: raw, Hash: hash, ForceBlob: true,
			UpdatedAtMS: updated, Exists: true, Ext: "json", Summary: map[string]any{"title": "资料库与项目工作区", "name": "ui-state", "size_bytes": len(raw), "ext": "json"},
		}
	case "file":
		for key, loc := range s.fileEntriesFromUI(ui, nowMS) {
			out[key] = loc
		}
	}
	return out, nil
}

func (s *mobileSyncService) applyRemoteEntries(ctx context.Context, token, userKey string, items []remoteSyncEntry, ui map[string]string, uiDirty *bool) *mobileSyncFailure {
	var (
		projRows  []syncProjectItem
		convRows  []conversation
		artRows   []artifact
		knowRows  []knowledgeDoc
		projDirty bool
		convDirty bool
		artDirty  bool
		knowDirty bool
	)
	var err error
	for _, rem := range items {
		if s.accountKey != nil && s.accountKey() != userKey {
			return syncFail(409, "account_changed", "账号已切换，已停止写入")
		}
		work := rem
		if !rem.Deleted {
			raw, dlErr := s.downloadRemoteRaw(ctx, token, rem)
			if dlErr != nil {
				if rem.Kind == "file" || rem.Kind == "ui_state" {
					return s.mapTransportFailure(dlErr, "下载云端文件失败")
				}
				continue
			}
			work.Item.Payload = string(raw)
		}
		switch rem.Kind {
		case "project":
			if projRows == nil {
				projRows, err = s.readLiveProjects()
				if err != nil {
					return syncFail(500, "sync_storage_error", "读取本地项目失败")
				}
			}
			projRows = applyRemoteProject(projRows, work)
			projDirty = true
		case "conversation":
			if convRows == nil {
				convRows, err = s.readLiveConversations()
				if err != nil {
					return syncFail(500, "sync_storage_error", "读取本地对话失败")
				}
			}
			convRows, err = applyFullConversation(convRows, work)
			if err == nil {
				convDirty = true
			}
		case "artifact":
			if artRows == nil {
				artRows, err = s.readLiveArtifacts()
				if err != nil {
					return syncFail(500, "sync_storage_error", "读取本地产物失败")
				}
			}
			artRows, err = applyRemoteArtifact(artRows, work)
			if err == nil {
				artDirty = true
			}
		case "knowledge":
			if knowRows == nil {
				knowRows, err = s.readLiveKnowledge()
				if err != nil {
					return syncFail(500, "sync_storage_error", "读取本地资料库失败")
				}
			}
			knowRows, err = applyFullKnowledge(knowRows, work)
			if err == nil {
				knowDirty = true
			}
		case "ui_state":
			if rem.Deleted {
				continue
			}
			var incoming map[string]string
			if json.Unmarshal([]byte(work.Item.Payload), &incoming) != nil || incoming == nil {
				return syncFail(400, "sync_payload_invalid", "远端工作区快照格式无效")
			}
			for k, v := range sanitizeUIMap(incoming) {
				if strings.HasPrefix(k, "yanban-proj-window-tombstones-") {
					if old, ok := ui[k]; ok {
						v = mergeUITombstoneValue(old, v)
					}
				}
				if ui[k] != v {
					ui[k] = v
					*uiDirty = true
				}
			}
		case "file":
			if rem.Deleted {
				continue
			}
			rawBytes := []byte(work.Item.Payload)
			var wrapper struct {
				Summary map[string]any `json:"summary"`
			}
			_ = json.Unmarshal([]byte(rem.Item.Payload), &wrapper)
			if stringFromMap(wrapper.Summary, "source") == "upload" {
				if mergeRemoteUploadToUI(ui, rem.SyncID, rawBytes, wrapper.Summary) {
					*uiDirty = true
				}
				continue
			}
			projectID := stringFromMap(wrapper.Summary, "project_id")
			relPath := stringFromMap(wrapper.Summary, "relative_path")
			name := stringFromMap(wrapper.Summary, "name")
			if relPath == "" {
				relPath = name
			}
			if projectID == "" {
				projectID = "shared"
			}
			dest, ok := safeManagedFilePath(s.root, projectID, relPath)
			if !ok {
				continue
			}
			if writeErr := durableAtomicWrite(dest, rawBytes, 0600); writeErr != nil {
				return syncFail(500, "sync_storage_error", "写入本机同步文件失败")
			}
			if s.addSyncedFileToUI(ui, projectID, relPath, dest, wrapper.Summary) {
				*uiDirty = true
			}
		}
	}

	if projDirty {
		if err := s.writeLiveProjects(projRows); err != nil {
			return syncFail(500, "sync_storage_error", "保存项目同步结果失败")
		}
	}
	if convDirty {
		if err := s.writeLiveConversations(convRows); err != nil {
			return syncFail(500, "sync_storage_error", "保存对话同步结果失败")
		}
	}
	if artDirty {
		if err := s.writeLiveArtifacts(artRows); err != nil {
			return syncFail(500, "sync_storage_error", "保存产物同步结果失败")
		}
	}
	if knowDirty {
		if err := s.writeLiveKnowledge(knowRows); err != nil {
			return syncFail(500, "sync_storage_error", "保存资料库同步结果失败")
		}
	}
	return nil
}

func applyRemoteProject(rows []syncProjectItem, rem remoteSyncEntry) []syncProjectItem {
	out := make([]syncProjectItem, 0, len(rows)+1)
	var local syncProjectItem
	found := false
	for _, row := range rows {
		if row.ID != rem.SyncID {
			out = append(out, row)
		} else {
			local, found = row, true
		}
	}
	if rem.Deleted {
		return out
	}
	var item syncProjectItem
	if json.Unmarshal([]byte(rem.Item.Payload), &item) != nil || strings.TrimSpace(item.Name) == "" {
		return rows
	}
	item.Name = strings.TrimSpace(item.Name)
	// 远端载荷来自旧客户端/旧版本时缺少扩展字段：保留本机已持久化的
	// 窗口、墓碑、Bot 池与根目录，避免一次同步把项目结构清空。
	var localMsgs []projectMessage
	if found {
		if strings.TrimSpace(item.RootPath) == "" {
			item.RootPath = local.RootPath
		}
		if len(item.Windows) == 0 {
			item.Windows = local.Windows
		}
		if len(item.Bots) == 0 {
			item.Bots = local.Bots
		}
		localMsgs = local.Messages
	}
	// 窗口墓碑取并集并剔除已删除窗口，防止多电脑同步让删掉的窗口复活；群聊消息按 ID 并集合并。
	mergedTombs := mergeProjectTombstoneLists(localTombstonesOf(found, local), item.Tombstones)
	if len(mergedTombs) > 0 && len(item.Windows) > 0 {
		tombIDs := map[string]bool{}
		for _, t := range mergedTombs {
			tombIDs[t.ID] = true
		}
		kept := make([]projectWindow, 0, len(item.Windows))
		for _, w := range item.Windows {
			if tombIDs[w.ID] && !w.IsMain {
				continue
			}
			kept = append(kept, w)
		}
		if len(kept) > 0 {
			item.Windows = kept
		}
	}
	item.Tombstones = mergedTombs
	item.Messages = mergeProjectMessages(localMsgs, item.Messages)
	item.Bots = scrubSyncBots(item.Bots)
	item.ID = rem.SyncID
	if item.Updated == 0 {
		item.Updated = rem.UpdatedAtMS
	}
	return append(out, item)
}

func localTombstonesOf(found bool, local syncProjectItem) []projectWindowTombstone {
	if !found {
		return nil
	}
	return local.Tombstones
}

func mergeUITombstoneValue(oldRaw, newRaw string) string {
	var a, b []projectWindowTombstone
	if json.Unmarshal([]byte(newRaw), &b) != nil || b == nil {
		return newRaw
	}
	_ = json.Unmarshal([]byte(oldRaw), &a)
	merged := mergeProjectTombstoneLists(a, b)
	raw, err := json.Marshal(merged)
	if err != nil {
		return newRaw
	}
	return string(raw)
}

func applyFullConversation(rows []conversation, rem remoteSyncEntry) ([]conversation, error) {
	out := make([]conversation, 0, len(rows))
	for _, r := range rows {
		if r.ID != rem.SyncID {
			out = append(out, r)
		}
	}
	if rem.Deleted {
		return out, nil
	}
	var item conversation
	if json.Unmarshal([]byte(rem.Item.Payload), &item) != nil || len(item.ID) != 32 || strings.TrimSpace(item.Title) == "" || item.Messages == nil || len(item.Messages)%2 != 0 || len(item.Messages) > 80 {
		return rows, errors.New("远端对话格式不符合本机约束")
	}
	item.ID = rem.SyncID
	item.Effort = nil
	return append(out, item), nil
}

func applyRemoteArtifact(rows []artifact, rem remoteSyncEntry) ([]artifact, error) {
	out := make([]artifact, 0, len(rows)+1)
	for _, r := range rows {
		if r.ID != rem.SyncID {
			out = append(out, r)
		}
	}
	if rem.Deleted {
		return out, nil
	}
	var item artifact
	if json.Unmarshal([]byte(rem.Item.Payload), &item) != nil {
		return rows, errors.New("远端产物 JSON 无效")
	}
	item.ID = rem.SyncID
	item = cleanArtifactForSync(item)
	item = restoreLocalArtifactShares(item, rows)
	if !artifactValid(item) {
		return rows, errors.New("远端产物字段无效")
	}
	return append(out, item), nil
}

func applyFullKnowledge(rows []knowledgeDoc, rem remoteSyncEntry) ([]knowledgeDoc, error) {
	if rem.Deleted {
		tomb := knowledgeDoc{ID: rem.SyncID, Status: "deleted", UpdatedAtMS: rem.UpdatedAtMS}
		for i, r := range rows {
			if r.ID == rem.SyncID {
				tomb.Name, tomb.Kind, tomb.Created = r.Name, r.Kind, r.Created
				rows[i] = tomb
				return rows, nil
			}
		}
		return append(rows, tomb), nil
	}
	var doc knowledgeDoc
	if json.Unmarshal([]byte(rem.Item.Payload), &doc) != nil || doc.ID == "" || knowledgeTombstone(doc) {
		return rows, errors.New("远端资料正文无效")
	}
	doc.ID = rem.SyncID
	doc.Name = sanitizeSyncTitle(doc.Name)
	out := make([]knowledgeDoc, 0, len(rows)+1)
	for _, r := range rows {
		if r.ID != doc.ID {
			out = append(out, r)
		}
	}
	return append(out, doc), nil
}

func validAccountHashKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

func (s *mobileSyncService) activeAccountFile() string {
	return filepath.Join(s.root, "accounts", "active-workspace-account.txt")
}

func (s *mobileSyncService) cacheDir(accountKey string) string {
	return filepath.Join(s.accountDir(accountKey), "workspace")
}

func copyIfRegular(src, dst string) bool {
	data, err := os.ReadFile(src)
	if err != nil || len(data) > 256<<20 {
		return false
	}
	return durableAtomicWrite(dst, data, 0600) == nil
}

func (s *mobileSyncService) prepareAccountWorkspace(userKey string) {
	if !validAccountHashKey(userKey) {
		return
	}
	activePath := s.activeAccountFile()
	prevBytes, err := os.ReadFile(activePath)
	prev := strings.TrimSpace(string(prevBytes))
	if err == nil && prev == userKey {
		return
	}
	if prev == "" {
		// 首次纳管当前工作区时也要备份，避免随后切回该账号时丢失已有的窗口消息等文件。
		for _, name := range liveWorkspaceFiles {
			backupWorkspaceFile(filepath.Join(s.root, name), filepath.Join(s.cacheDir(userKey), name))
		}
		_ = durableAtomicWrite(activePath, []byte(userKey), 0600)
		return
	}
	if validAccountHashKey(prev) {
		for _, name := range liveWorkspaceFiles {
			backupWorkspaceFile(filepath.Join(s.root, name), filepath.Join(s.cacheDir(prev), name))
		}
	}
	cache := s.cacheDir(userKey)
	for _, name := range liveWorkspaceFiles {
		src := filepath.Join(cache, name)
		dst := filepath.Join(s.root, name)
		if name == "projects.json.messages.json" {
			// messages 文件是 JSON map，不存在时直接删除由后端按空 map 处理，不能写 "[]"。
			if !copyIfRegular(src, dst) {
				_ = os.Remove(dst)
			}
			continue
		}
		if !copyIfRegular(src, dst) {
			_ = durableAtomicWrite(dst, []byte("[]"), 0600)
		}
	}
	if !copyIfRegular(filepath.Join(cache, "knowledge-meta.json"), filepath.Join(s.root, "knowledge-meta.json")) {
		_ = os.Remove(filepath.Join(s.root, "knowledge-meta.json"))
	}
	_ = durableAtomicWrite(activePath, []byte(userKey), 0600)
}

func backupWorkspaceFile(src, dst string) {
	if copyIfRegular(src, dst) {
		return
	}
	_ = os.Remove(dst)
}

func (s *mobileSyncService) cacheCurrentWorkspace(userKey string) {
	if !validAccountHashKey(userKey) {
		return
	}
	for _, name := range liveWorkspaceFiles {
		backupWorkspaceFile(filepath.Join(s.root, name), filepath.Join(s.cacheDir(userKey), name))
	}
}

func (s *mobileSyncService) uiSnapshotPath(userKey string) string {
	return filepath.Join(s.accountDir(userKey), "ui-snapshot.json")
}

func (s *mobileSyncService) loadUISnapshot(userKey string) map[string]string {
	out := map[string]string{}
	if !validAccountHashKey(userKey) {
		return out
	}
	data, err := os.ReadFile(s.uiSnapshotPath(userKey))
	if err != nil || len(data) > 32<<20 || json.Unmarshal(data, &out) != nil || out == nil {
		return map[string]string{}
	}
	return out
}

func (s *mobileSyncService) saveUISnapshot(userKey string, ui map[string]string) error {
	if ui == nil {
		ui = map[string]string{}
	}
	return durableWriteJSON(s.uiSnapshotPath(userKey), ui, 0600)
}

// stableUITimestamp 保证同一内容哈希的 ui_state 时间戳恒定，避免 conflict revision 每次请求都变化而无法提交决议。
func (s *mobileSyncService) stableUITimestamp(userKey, hash string, nowMS int64) int64 {
	type stamp struct {
		Hash        string `json:"hash"`
		UpdatedAtMS int64  `json:"updated_at_ms"`
	}
	path := filepath.Join(s.accountDir(userKey), "ui-state-stamp.json")
	var prev stamp
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &prev)
	}
	if prev.Hash == hash && prev.UpdatedAtMS > 0 {
		return prev.UpdatedAtMS
	}
	_ = durableWriteJSON(path, stamp{Hash: hash, UpdatedAtMS: nowMS}, 0600)
	return nowMS
}

var uiExactKeys = map[string]bool{
	"yanban-local-uploads-v1": true, "yanban-pinned-projects": true, "yanban-orch-recent-windows": true,
	// 跨设备同步：协调助理配置、归档标记、Bot 工坊模板库（纯 JSON，无凭据；与 ui/cloud-sync-bridge.js 白名单保持一致）
	"yanban-default-lead":        true,
	"yanban-archive-projects-v1": true, "yanban-archive-winflags-v1": true, "yanban-archive-convflags-v1": true,
	"yanban-global-bots-v1": true,
}
var uiKeyPrefixes = []string{
	"yanban-proj-root-", "yanban-proj-windows-", "yanban-proj-window-tombstones-", "yanban-proj-folders-", "yanban-proj-meta-",
	"yanban-orch-windows-", "yanban-orch-rooms-", "yanban-orch-bots-", "yanban-orch-msgs-", "yanban-proj-files-", "yanban-orch-rec-",
	"yanban-project-lead-",
}

func allowedUIKey(key string) bool {
	if uiExactKeys[key] {
		return true
	}
	for _, prefix := range uiKeyPrefixes {
		if strings.HasPrefix(key, prefix) && len(key) <= 200 {
			return true
		}
	}
	return false
}

var uiForbiddenMarkers = []string{"password", "token", "secret", "api_key", "apikey", "credential", "private_key", "authorization"}

func scrubUIValue(value any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, scrubUIValue(item))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			lower := strings.ToLower(key)
			bad := false
			for _, marker := range uiForbiddenMarkers {
				if strings.Contains(lower, marker) {
					bad = true
					break
				}
			}
			if !bad {
				out[key] = scrubUIValue(item)
			}
		}
		return out
	default:
		return value
	}
}

func sanitizeUIMap(in map[string]string) map[string]string {
	out := map[string]string{}
	var total int
	for k, raw := range in {
		if !allowedUIKey(k) || len(raw) > 8<<20 {
			continue
		}
		var parsed any
		if json.Unmarshal([]byte(raw), &parsed) != nil {
			// localStorage 部分键（如项目根目录）直接保存普通字符串而非 JSON。
			if strings.ContainsRune(raw, 0) {
				continue
			}
			out[k] = raw
			total += len(raw)
			continue
		}
		clean, err := json.Marshal(scrubUIValue(parsed))
		if err != nil {
			continue
		}
		total += len(clean)
		if total > 20<<20 {
			break
		}
		out[k] = string(clean)
	}
	return out
}

func (s *mobileSyncService) saveIncomingUISnapshot(userKey string, incoming map[string]string) *mobileSyncFailure {
	clean := sanitizeUIMap(incoming)
	if err := s.saveUISnapshot(userKey, clean); err != nil {
		return syncFail(500, "sync_storage_error", "保存本机工作区快照失败")
	}
	return nil
}

func stringFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func isTextSyncExt(ext string) bool {
	switch cleanSyncExt(ext) {
	case "json", "md", "txt", "csv", "tsv", "html", "htm", "py", "js", "ts", "css", "log", "xml", "yaml", "yml", "svg":
		return true
	}
	return false
}

func safeJoinUnder(base, target string) (string, bool) {
	base = strings.TrimSpace(base)
	if base == "" || strings.TrimSpace(target) == "" {
		return "", false
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", false
	}
	absTarget := strings.TrimSpace(target)
	if !filepath.IsAbs(absTarget) {
		absTarget = filepath.Join(absBase, absTarget)
	}
	absTarget = filepath.Clean(absTarget)
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return absTarget, true
}

func cleanRelativeSyncPath(rel string) (string, bool) {
	rel = strings.ReplaceAll(strings.TrimSpace(rel), `\`, "/")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || strings.Contains(rel, ":") {
		return "", false
	}
	parts := strings.Split(rel, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." || strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return "", false
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return "", false
	}
	out := strings.Join(clean, "/")
	return out, len(out) <= 600
}

func safeManagedFilePath(root, projectID, relPath string) (string, bool) {
	projectID = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, projectID)
	if projectID == "" {
		projectID = "shared"
	}
	cleanRel, ok := cleanRelativeSyncPath(relPath)
	if !ok {
		return "", false
	}
	base := filepath.Join(root, "synced-files", projectID)
	return safeJoinUnder(base, cleanRel)
}

func (s *mobileSyncService) fileEntriesFromUI(ui map[string]string, nowMS int64) map[string]localSyncEntry {
	out := map[string]localSyncEntry{}
	for key, rawList := range ui {
		if !strings.HasPrefix(key, "yanban-proj-files-") {
			continue
		}
		projectID := strings.TrimPrefix(key, "yanban-proj-files-")
		var payload struct {
			Files []struct {
				Path       string `json:"path"`
				RelPath    string `json:"relPath"`
				WindowID   string `json:"windowId"`
				WindowName string `json:"windowName"`
				AddedAt    int64  `json:"addedAt"`
			} `json:"files"`
		}
		if projectID == "" || json.Unmarshal([]byte(rawList), &payload) != nil {
			continue
		}
		rootPath := ""
		if v, ok := ui["yanban-proj-root-"+projectID]; ok {
			if json.Unmarshal([]byte(v), &rootPath) != nil {
				rootPath = v
			}
		}
		for _, f := range payload.Files {
			absPath, ok := safeJoinUnder(rootPath, f.Path)
			if !ok && filepath.IsAbs(f.Path) {
				absPath, ok = safeJoinUnder(s.root, f.Path)
			}
			if !ok {
				continue
			}
			info, statErr := os.Stat(absPath)
			if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 24*1024*1024 {
				continue
			}
			data, readErr := os.ReadFile(absPath)
			if readErr != nil {
				continue
			}
			relPath := f.RelPath
			if relPath == "" {
				relPath, _ = filepath.Rel(rootPath, absPath)
				if rootPath == "" || strings.HasPrefix(relPath, "..") {
					relPath = filepath.Base(absPath)
				}
			}
			ext := cleanSyncExt(strings.TrimPrefix(filepath.Ext(absPath), "."))
			name := filepath.Base(absPath)
			syncID := projectID + ":" + sha256HexBytes([]byte(projectID + "\x00" + filepath.ToSlash(relPath)))[:24]
			summary := map[string]any{
				"title": name, "name": name, "ext": ext, "size_bytes": len(data),
				"project_id": projectID, "relative_path": filepath.ToSlash(relPath),
				"window_id": f.WindowID, "window_name": f.WindowName,
			}
			if f.WindowName != "" {
				summary["preview"] = f.WindowName
			}
			out[mobileSyncRecordKey("file", syncID)] = localSyncEntry{
				Kind: "file", SyncID: syncID, Raw: data, Ext: ext, ForceBlob: true,
				Hash: sha256HexBytes(data), UpdatedAtMS: maxInt64(f.AddedAt, info.ModTime().UnixMilli()), Exists: true, Summary: summary,
			}
		}
	}
	// 本地上传（yanban-local-uploads-v1）：作为带 source="upload" 的独立 file 条目同步，
	// 不塞进 ui_state 单个大 JSON，既能在线上旧云同步，也能让小程序直接读取到上传列表。
	var uploads []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		Mtime   int64  `json:"mtime"`
		DataURL string `json:"dataUrl"`
	}
	if rawUp := ui["yanban-local-uploads-v1"]; rawUp != "" {
		if json.Unmarshal([]byte(rawUp), &uploads) == nil {
			for _, u := range uploads {
				if strings.TrimSpace(u.ID) == "" || strings.TrimSpace(u.Name) == "" || u.DataURL == "" {
					continue
				}
				comma := strings.Index(u.DataURL, ",")
				if comma < 0 || !strings.Contains(strings.ToLower(u.DataURL[:comma]), "base64") {
					continue
				}
				data, err := base64.StdEncoding.DecodeString(u.DataURL[comma+1:])
				if err != nil || len(data) == 0 || len(data) > 16*1024*1024 {
					continue
				}
				name := sanitizeSyncTitle(u.Name)
				ext := cleanSyncExt(strings.TrimPrefix(filepath.Ext(name), "."))
				sum := sha256HexBytes([]byte(u.ID + "|" + name))[:20]
				syncID := "upload:" + sum
				summary := map[string]any{
					"title": name, "name": name, "ext": ext, "size_bytes": len(data),
					"source": "upload", "upload_id": u.ID, "updated_at_ms": u.Mtime,
				}
				out[mobileSyncRecordKey("file", syncID)] = localSyncEntry{
					Kind: "file", SyncID: syncID, Raw: data, Ext: ext, ForceBlob: true,
					Hash: sha256HexBytes(data), UpdatedAtMS: u.Mtime, Exists: true, Summary: summary,
				}
			}
		}
	}

	return out
}

func mergeRemoteUploadToUI(ui map[string]string, syncID string, data []byte, summary map[string]any) bool {
	if len(data) == 0 || len(data) > 16*1024*1024 || ui == nil {
		return false
	}
	id := stringFromMap(summary, "upload_id")
	name := sanitizeSyncTitle(stringFromMap(summary, "name"))
	if name == "" || name == "." {
		name = "synced-upload.bin"
	}
	ext := cleanSyncExt(stringFromMap(summary, "ext"))
	mimeType := "application/octet-stream"
	switch ext {
	case "txt":
		mimeType = "text/plain"
	case "md":
		mimeType = "text/markdown"
	case "csv":
		mimeType = "text/csv"
	case "json":
		mimeType = "application/json"
	case "png":
		mimeType = "image/png"
	case "jpg", "jpeg":
		mimeType = "image/jpeg"
	case "pdf":
		mimeType = "application/pdf"
	}
	mtime := int64(0)
	switch v := summary["updated_at_ms"].(type) {
	case float64:
		mtime = int64(v)
	}
	if mtime <= 0 {
		mtime = time.Now().UnixMilli()
	}
	var list []map[string]any
	_ = json.Unmarshal([]byte(ui["yanban-local-uploads-v1"]), &list)
	found := false
	// 小于 1.2MB 的上传文件保留 dataUrl 供桌面资料库直接预览，更大的仅存元数据避免撑爆 localStorage。
	var dataURL string
	if len(data) <= 1200*1024 {
		dataURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	for i := range list {
		lid, _ := list[i]["id"].(string)
		lname, _ := list[i]["name"].(string)
		if (id != "" && lid == id) || (id == "" && lname == name) {
			rec := map[string]any{"id": lid, "name": name, "size": len(data), "type": mimeType, "mtime": mtime}
			if id == "" {
				rec["id"] = strings.TrimPrefix(syncID, "upload:")
			}
			if dataURL != "" {
				rec["dataUrl"] = dataURL
			} else if old, ok := list[i]["dataUrl"].(string); ok {
				rec["dataUrl"] = old
			}
			list[i] = rec
			found = true
			break
		}
	}
	if !found {
		rec := map[string]any{
			"id": strings.TrimPrefix(syncID, "upload:"), "name": name, "size": len(data), "type": mimeType, "mtime": mtime,
		}
		if id != "" {
			rec["id"] = id
		}
		if dataURL != "" {
			rec["dataUrl"] = dataURL
		}
		list = append(list, rec)
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return false
	}
	if ui["yanban-local-uploads-v1"] == string(raw) {
		return false
	}
	ui["yanban-local-uploads-v1"] = string(raw)
	return true
}

func (s *mobileSyncService) addSyncedFileToUI(ui map[string]string, projectID, relPath, dest string, summary map[string]any) bool {
	key := "yanban-proj-files-" + projectID
	type fileEntry struct {
		Path       string `json:"path"`
		RelPath    string `json:"relPath,omitempty"`
		WindowID   string `json:"windowId"`
		WindowName string `json:"windowName"`
		AddedAt    int64  `json:"addedAt"`
		IsNew      bool   `json:"isNew"`
		Content    string `json:"content,omitempty"`
	}
	var store struct {
		Files []fileEntry `json:"files"`
	}
	_ = json.Unmarshal([]byte(ui[key]), &store)
	found := false
	ext := stringFromMap(summary, "ext")
	content := ""
	if isTextSyncExt(ext) {
		if raw, err := os.ReadFile(dest); err == nil && len(raw) <= 512*1024 {
			content = string(raw)
		}
	}
	entry := fileEntry{
		Path: dest, RelPath: relPath, WindowID: stringFromMap(summary, "window_id"), WindowName: stringFromMap(summary, "window_name"),
		AddedAt: time.Now().UnixMilli(), IsNew: true, Content: content,
	}
	for i := range store.Files {
		existingRel := strings.ReplaceAll(store.Files[i].Path, `\`, "/")
		if store.Files[i].Path == dest || (store.Files[i].RelPath != "" && store.Files[i].RelPath == relPath) ||
			(relPath != "" && strings.HasSuffix(existingRel, "/"+filepath.ToSlash(relPath))) {
			store.Files[i] = entry
			found = true
			break
		}
	}
	if !found {
		store.Files = append(store.Files, entry)
	}
	encoded, err := json.Marshal(store)
	if err != nil || ui[key] == string(encoded) {
		return false
	}
	ui[key] = string(encoded)
	return true
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
