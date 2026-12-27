package main

import (
	"context"
	"crypto/sha256"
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
	"time"
	"unicode"
)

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
	var out struct {
		Items []mobileSyncCloudItem `json:"items"`
	}
	fields := map[string]any{
		"action":          "msync_pull",
		"access_token":    accessToken,
		"include_deleted": true,
	}
	if len(kinds) > 0 {
		fields["kinds"] = kinds
	}
	if err := c.callJSON(ctx, fields, &out); err != nil {
		return nil, err
	}
	if out.Items == nil {
		return []mobileSyncCloudItem{}, nil
	}
	return out.Items, nil
}

func (c *miniQRClient) msyncPush(ctx context.Context, accessToken string, items []mobileSyncCloudItem) error {
	const batchLimit = 100
	for start := 0; start < len(items); start += batchLimit {
		end := start + batchLimit
		if end > len(items) {
			end = len(items)
		}
		var out struct {
			Accepted int `json:"accepted"`
		}
		err := c.callJSON(ctx, map[string]any{
			"action":       "msync_push",
			"access_token": accessToken,
			"items":        items[start:end],
		}, &out)
		if err != nil {
			return err
		}
	}
	return nil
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
}

type syncProjectItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Created      int64  `json:"created_at_ms"`
	Updated      int64  `json:"updated_at_ms"`
	TaskCount    int    `json:"task_count"`
}

type syncConversationItem struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Messages    []chatMessage `json:"messages"`
	UpdatedAtMS int64         `json:"updated_at_ms,omitempty"`
}

type syncKnowledgeMeta struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	CategoryID  string `json:"category_id,omitempty"`
	UpdatedAtMS int64  `json:"updated_at_ms"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Status      string `json:"status"`
	SourceKind  string `json:"source_kind"`
}

type mobileSyncService struct {
	mu         sync.Mutex
	root       string
	transport  mobileSyncTransport
	session    func(context.Context) (string, string, bool)
	accountKey func() string
	now        func() time.Time
}

func newMobileSyncService(root string, desktopQR *miniQRDesktop) *mobileSyncService {
	var transport mobileSyncTransport
	if desktopQR != nil {
		if client, ok := desktopQR.svc.(mobileSyncTransport); ok {
			transport = client
		}
	}
	return &mobileSyncService{
		root:       root,
		transport:  transport,
		session:    desktopQR.syncSession,
		accountKey: desktopQR.accountKey,
		now:        time.Now,
	}
}

func (s *mobileSyncService) clockMS() int64 {
	if s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func mobileSyncValidKind(kind string) bool {
	return kind == "project" || kind == "conversation" || kind == "knowledge"
}

func mobileSyncValidID(id string) bool {
	return strings.TrimSpace(id) == id && id != "" && len(id) <= 128 && strings.IndexFunc(id, unicode.IsControl) < 0
}

func mobileSyncRecordKey(kind, syncID string) string {
	return kind + ":" + syncID
}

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
	return name
}

func knowledgeDocToSyncMeta(doc knowledgeDoc) syncKnowledgeMeta {
	updated := doc.UpdatedAtMS
	if updated == 0 {
		updated = doc.Created
	}
	return syncKnowledgeMeta{
		ID:          doc.ID,
		Title:       sanitizeSyncTitle(doc.Name),
		CategoryID:  doc.CategoryID,
		UpdatedAtMS: updated,
		SHA256:      doc.SHA256,
		SizeBytes:   doc.SizeBytes,
		Status:      doc.Status,
		SourceKind:  doc.Kind,
	}
}

func (s *mobileSyncService) accountDir(accountKey string) string {
	return filepath.Join(s.root, "accounts", accountKey)
}

func (s *mobileSyncService) loadState(accountKey string) (mobileSyncStateFile, bool, error) {
	path := filepath.Join(s.accountDir(accountKey), "sync-state.json")
	state := mobileSyncStateFile{
		State:     "idle",
		Conflicts: []mobileSyncConflict{},
		Records:   map[string]mobileSyncRecord{},
	}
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
	data, err := json.Marshal(state)
	if err != nil || len(data) > 32<<20 {
		return errors.New("同步状态写入超限")
	}
	return durableAtomicWrite(filepath.Join(s.accountDir(accountKey), "sync-state.json"), data, 0600)
}

func readSyncJSONList[T any](path string) ([]T, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []T{}, nil
	}
	if err != nil || len(data) > 32<<20 {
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
	data, err := json.Marshal(rows)
	if err != nil || len(data) > 32<<20 {
		return errors.New("账号数据写入超限")
	}
	return durableAtomicWrite(path, data, 0600)
}

type localSyncEntry struct {
	Kind        string
	SyncID      string
	Payload     string
	Hash        string
	UpdatedAtMS int64
	Deleted     bool
	Exists      bool
}

type remoteSyncEntry struct {
	Kind        string
	SyncID      string
	Payload     string
	Hash        string
	UpdatedAtMS int64
	Deleted     bool
	Exists      bool
}

func (s *mobileSyncService) serve(w http.ResponseWriter, r *http.Request) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "application/json" {
		writeJSONError(w, 415, "invalid_request", "同步接口需要 application/json 请求体")
		return
	}
	var req mobileSyncRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSONError(w, 400, "invalid_request", "同步请求字段不合法")
		return
	}
	if req.Action != "status" && req.Action != "sync-push" {
		writeJSONError(w, 400, "invalid_request", "不支持的同步操作")
		return
	}
	kinds := req.Kinds
	if len(kinds) == 0 {
		kinds = []string{"project", "conversation", "knowledge"}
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
	if req.Action == "status" && len(req.Resolutions) > 0 {
		writeJSONError(w, 400, "invalid_request", "查询同步状态不能附带冲突决议")
		return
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
	if req.Action == "status" {
		s.serveStatus(w, userKey)
		return
	}
	s.serveSyncPush(w, r, userKey, token, kinds, resMap)
}

func (s *mobileSyncService) serveStatus(w http.ResponseWriter, userKey string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accountKey() != userKey {
		writeJSONError(w, 409, "account_changed", "账号已切换")
		return
	}
	state, _, err := s.loadState(userKey)
	if err != nil {
		writeJSONError(w, 500, "sync_storage_error", err.Error())
		return
	}
	emitChat(w, mobileSyncResponse{
		OK:         true,
		State:      state.State,
		Uploaded:   state.Uploaded,
		Downloaded: state.Downloaded,
		Deleted:    state.Deleted,
		Conflicts:  state.Conflicts,
		LastSyncMS: state.LastSyncMS,
		AccountKey: userKey,
	})
}

func (s *mobileSyncService) serveSyncPush(w http.ResponseWriter, r *http.Request, userKey, token string, kinds []string, resMap map[string]mobileSyncResolution) {
	if s.transport == nil {
		writeJSONError(w, 503, "sync_unavailable", "云同步服务未配置")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if s.accountKey() != userKey {
					cancel()
					return
				}
			}
		}
	}()

	remoteItems, err := s.transport.msyncPull(ctx, token, kinds)
	if s.accountKey() != userKey {
		writeJSONError(w, 409, "account_changed", "账号已切换，已中断旧同步请求")
		return
	}
	if err != nil {
		var ce *miniCloudError
		if errors.As(err, &ce) && (ce.Code == "UNAUTHORIZED" || ce.Code == "SESSION_EXPIRED") {
			writeJSONError(w, 401, "login_required", "登录态已失效，请重新登录")
			return
		}
		writeJSONError(w, 503, "sync_unavailable", "无法拉取云端同步数据")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accountKey() != userKey {
		writeJSONError(w, 409, "account_changed", "账号已切换，已中断旧同步请求")
		return
	}
	state, _, err := s.loadState(userKey)
	if err != nil {
		writeJSONError(w, 500, "sync_storage_error", err.Error())
		return
	}
	kindSet := map[string]bool{}
	for _, k := range kinds {
		kindSet[k] = true
	}
	acctDir := s.accountDir(userKey)
	var projRows []syncProjectItem
	var convRows []syncConversationItem
	var knowRows []knowledgeDoc
	if kindSet["project"] {
		projRows, err = readSyncJSONList[syncProjectItem](filepath.Join(acctDir, "projects.json"))
		if err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}
	if kindSet["conversation"] {
		convRows, err = readSyncJSONList[syncConversationItem](filepath.Join(acctDir, "conversations.json"))
		if err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}
	if kindSet["knowledge"] {
		knowRows, err = readSyncJSONList[knowledgeDoc](filepath.Join(acctDir, "knowledge.json"))
		if err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}

	localMap := map[string]localSyncEntry{}
	for _, p := range projRows {
		raw, _ := json.Marshal(p)
		key := mobileSyncRecordKey("project", p.ID)
		localMap[key] = localSyncEntry{
			Kind: "project", SyncID: p.ID, Payload: string(raw),
			Hash: mobileSyncPayloadHash(string(raw), false), UpdatedAtMS: p.Updated, Exists: true,
		}
	}
	for _, c := range convRows {
		clean := syncConversationItem{ID: c.ID, Title: c.Title, Messages: c.Messages, UpdatedAtMS: c.UpdatedAtMS}
		if clean.Messages == nil {
			clean.Messages = []chatMessage{}
		}
		raw, _ := json.Marshal(clean)
		key := mobileSyncRecordKey("conversation", c.ID)
		localMap[key] = localSyncEntry{
			Kind: "conversation", SyncID: c.ID, Payload: string(raw),
			Hash: mobileSyncPayloadHash(string(raw), false), UpdatedAtMS: c.UpdatedAtMS, Exists: true,
		}
	}
	for _, d := range knowRows {
		key := mobileSyncRecordKey("knowledge", d.ID)
		if knowledgeTombstone(d) {
			localMap[key] = localSyncEntry{
				Kind: "knowledge", SyncID: d.ID, Payload: "{}",
				Hash: "deleted", UpdatedAtMS: d.UpdatedAtMS, Deleted: true, Exists: true,
			}
			continue
		}
		meta := knowledgeDocToSyncMeta(d)
		raw, _ := json.Marshal(meta)
		localMap[key] = localSyncEntry{
			Kind: "knowledge", SyncID: d.ID, Payload: string(raw),
			Hash: mobileSyncPayloadHash(string(raw), false), UpdatedAtMS: meta.UpdatedAtMS, Exists: true,
		}
	}

	remoteMap := map[string]remoteSyncEntry{}
	for _, item := range remoteItems {
		if !kindSet[item.Kind] || !mobileSyncValidID(item.SyncID) {
			continue
		}
		key := mobileSyncRecordKey(item.Kind, item.SyncID)
		payload := item.Payload
		if item.Deleted {
			payload = "{}"
		} else if item.Kind == "knowledge" {
			var meta syncKnowledgeMeta
			if json.Unmarshal([]byte(item.Payload), &meta) != nil {
				continue
			}
			meta.ID = item.SyncID
			meta.Title = sanitizeSyncTitle(meta.Title)
			if meta.UpdatedAtMS == 0 {
				meta.UpdatedAtMS = item.UpdatedAtMS
			}
			cleanRaw, _ := json.Marshal(meta)
			payload = string(cleanRaw)
		}
		remoteMap[key] = remoteSyncEntry{
			Kind: item.Kind, SyncID: item.SyncID, Payload: payload,
			Hash: mobileSyncPayloadHash(payload, item.Deleted), UpdatedAtMS: item.UpdatedAtMS,
			Deleted: item.Deleted, Exists: true,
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

		localDeleted := loc.Deleted
		localHash := loc.Hash
		localUpdated := loc.UpdatedAtMS
		if !hasLoc {
			localDeleted = true
			localHash = "deleted"
			localUpdated = nowMS
		}
		remoteDeleted := rem.Deleted
		remoteHash := rem.Hash
		remoteUpdated := rem.UpdatedAtMS
		if !hasRem {
			remoteDeleted = true
			remoteHash = "deleted"
		}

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
			if hasRem {
				remoteChanged = remoteHash != base.BaseHash || remoteDeleted != base.Deleted
			} else {
				remoteChanged = false
			}
		}

		pushLocal := func() {
			ts := localUpdated
			if ts <= 0 {
				ts = nowMS
			}
			payload := loc.Payload
			if localDeleted || payload == "" {
				payload = "{}"
			}
			toPush = append(toPush, mobileSyncCloudItem{
				Kind: kind, SyncID: syncID, Payload: payload, UpdatedAtMS: ts, Deleted: localDeleted,
			})
			if localDeleted {
				deleted++
			} else {
				uploaded++
			}
			nextRecords[key] = mobileSyncRecord{
				Kind: kind, SyncID: syncID, BaseHash: localHash, UpdatedAtMS: ts, Deleted: localDeleted,
			}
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
			nextRecords[key] = mobileSyncRecord{
				Kind: kind, SyncID: syncID, BaseHash: remoteHash, UpdatedAtMS: ts, Deleted: remoteDeleted,
			}
		}

		switch {
		case !localChanged && !remoteChanged:
			if hasRem && remoteDeleted && !hasBase {
				nextRecords[key] = mobileSyncRecord{
					Kind: kind, SyncID: syncID, BaseHash: "deleted", UpdatedAtMS: remoteUpdated, Deleted: true,
				}
			}
		case localChanged && !remoteChanged:
			pushLocal()
		case !localChanged && remoteChanged:
			pullRemote()
		default:
			if localHash == remoteHash && localDeleted == remoteDeleted {
				ts := localUpdated
				if remoteUpdated > ts {
					ts = remoteUpdated
				}
				nextRecords[key] = mobileSyncRecord{
					Kind: kind, SyncID: syncID, BaseHash: localHash, UpdatedAtMS: ts, Deleted: localDeleted,
				}
				continue
			}
			rev := mobileSyncConflictRevision(kind, syncID, localHash, localUpdated, remoteHash, remoteUpdated)
			res, hasRes := resMap[key]
			if !hasRes {
				conflicts = append(conflicts, mobileSyncConflict{Kind: kind, SyncID: syncID, Revision: rev})
				continue
			}
			if res.Revision != rev {
				writeJSONError(w, 409, "stale_resolution", "冲突版本已过期，请重新同步获取最新冲突后再选择")
				return
			}
			matchedRes[key] = true
			if res.Choice == "local" {
				pushLocal()
			} else {
				pullRemote()
			}
		}
	}

	for key := range resMap {
		if !matchedRes[key] {
			writeJSONError(w, 409, "stale_resolution", "冲突状态已变化，请重新同步获取最新冲突后再选择")
			return
		}
	}

	if len(toPush) > 0 {
		if s.accountKey() != userKey {
			writeJSONError(w, 409, "account_changed", "账号已切换，已中断旧同步请求")
			return
		}
		if err := s.transport.msyncPush(ctx, token, toPush); err != nil {
			if s.accountKey() != userKey {
				writeJSONError(w, 409, "account_changed", "账号已切换，已中断旧同步请求")
				return
			}
			var ce *miniCloudError
			if errors.As(err, &ce) && (ce.Code == "UNAUTHORIZED" || ce.Code == "SESSION_EXPIRED") {
				writeJSONError(w, 401, "login_required", "登录态已失效，请重新登录")
				return
			}
			writeJSONError(w, 503, "sync_unavailable", "上传云端同步数据失败")
			return
		}
	}

	if s.accountKey() != userKey {
		writeJSONError(w, 409, "account_changed", "账号已切换，已阻止串写")
		return
	}

	projDirty, convDirty, knowDirty := false, false, false
	for _, rem := range applyRemote {
		switch rem.Kind {
		case "project":
			projDirty = true
			projRows = applyRemoteProject(projRows, rem)
		case "conversation":
			convDirty = true
			convRows = applyRemoteConversation(convRows, rem)
		case "knowledge":
			knowDirty = true
			knowRows = applyRemoteKnowledge(knowRows, rem)
		}
	}
	if projDirty {
		if err := writeSyncJSONList(filepath.Join(acctDir, "projects.json"), projRows); err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}
	if convDirty {
		if err := writeSyncJSONList(filepath.Join(acctDir, "conversations.json"), convRows); err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}
	if knowDirty {
		if err := writeSyncJSONList(filepath.Join(acctDir, "knowledge.json"), knowRows); err != nil {
			writeJSONError(w, 500, "sync_storage_error", err.Error())
			return
		}
	}

	nextState := "synced"
	if len(conflicts) > 0 {
		nextState = "conflict"
	}
	newState := mobileSyncStateFile{
		State:      nextState,
		Uploaded:   uploaded,
		Downloaded: downloaded,
		Deleted:    deleted,
		Conflicts:  conflicts,
		LastSyncMS: nowMS,
		Records:    nextRecords,
	}
	if err := s.saveState(userKey, newState); err != nil {
		writeJSONError(w, 500, "sync_storage_error", err.Error())
		return
	}
	emitChat(w, mobileSyncResponse{
		OK:         true,
		State:      newState.State,
		Uploaded:   newState.Uploaded,
		Downloaded: newState.Downloaded,
		Deleted:    newState.Deleted,
		Conflicts:  newState.Conflicts,
		LastSyncMS: newState.LastSyncMS,
		AccountKey: userKey,
	})
}

func applyRemoteProject(rows []syncProjectItem, rem remoteSyncEntry) []syncProjectItem {
	out := make([]syncProjectItem, 0, len(rows)+1)
	for _, row := range rows {
		if row.ID != rem.SyncID {
			out = append(out, row)
		}
	}
	if rem.Deleted {
		return out
	}
	var item syncProjectItem
	if json.Unmarshal([]byte(rem.Payload), &item) != nil {
		return rows
	}
	item.ID = rem.SyncID
	if item.Updated == 0 {
		item.Updated = rem.UpdatedAtMS
	}
	return append(out, item)
}

func applyRemoteConversation(rows []syncConversationItem, rem remoteSyncEntry) []syncConversationItem {
	out := make([]syncConversationItem, 0, len(rows)+1)
	for _, row := range rows {
		if row.ID != rem.SyncID {
			out = append(out, row)
		}
	}
	if rem.Deleted {
		return out
	}
	var item syncConversationItem
	if json.Unmarshal([]byte(rem.Payload), &item) != nil {
		return rows
	}
	item.ID = rem.SyncID
	if item.Messages == nil {
		item.Messages = []chatMessage{}
	}
	if item.UpdatedAtMS == 0 {
		item.UpdatedAtMS = rem.UpdatedAtMS
	}
	return append(out, item)
}

func applyRemoteKnowledge(rows []knowledgeDoc, rem remoteSyncEntry) []knowledgeDoc {
	idx := -1
	for i, row := range rows {
		if row.ID == rem.SyncID {
			idx = i
			break
		}
	}
	if rem.Deleted {
		tomb := knowledgeDoc{
			ID:          rem.SyncID,
			Status:      "deleted",
			UpdatedAtMS: rem.UpdatedAtMS,
		}
		if idx >= 0 {
			tomb.Name = rows[idx].Name
			tomb.Kind = rows[idx].Kind
			tomb.Created = rows[idx].Created
			rows[idx] = tomb
			return rows
		}
		return append(rows, tomb)
	}
	var meta syncKnowledgeMeta
	if json.Unmarshal([]byte(rem.Payload), &meta) != nil {
		return rows
	}
	status := meta.Status
	if status == "" {
		status = "ready"
	}
	if idx >= 0 {
		doc := rows[idx]
		doc.Name = sanitizeSyncTitle(meta.Title)
		doc.CategoryID = meta.CategoryID
		doc.UpdatedAtMS = meta.UpdatedAtMS
		doc.SHA256 = meta.SHA256
		doc.SizeBytes = meta.SizeBytes
		doc.Status = status
		doc.Kind = meta.SourceKind
		rows[idx] = doc
		return rows
	}
	return append(rows, knowledgeDoc{
		ID:          rem.SyncID,
		Name:        sanitizeSyncTitle(meta.Title),
		Kind:        meta.SourceKind,
		SHA256:      meta.SHA256,
		SizeBytes:   meta.SizeBytes,
		Status:      status,
		Created:     meta.UpdatedAtMS,
		UpdatedAtMS: meta.UpdatedAtMS,
		CategoryID:  meta.CategoryID,
	})
}
