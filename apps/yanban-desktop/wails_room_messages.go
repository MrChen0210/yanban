package main

// 房间消息/协作同步（BATCH7 一致性增强）：
//   - 发送/同步写入前强制隐私脱敏校验；失败拦截不落盘、明确返回 privacy_redaction_failed；
//   - send 的 operation ID 幂等去重保持；同 operation 不同内容返回 message_id_conflict；
//   - 新增 syncMessages（HTTP action=sync）：按 seq 合并外部消息；同 seq 同内容幂等去重，
//     同 seq 不同内容如实返回 seq_conflict 且整批原子不落盘（不静默覆盖）；
//   - 同步状态 sidecar 区分 local_only/pending/synced/failed；云端未接通（无同步通道）
//     不报 synced；旧 room-messages.json 格式保持可读。
import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// roomProcess 是助理回复附带的过程痕迹（命令/文件/摘要，本地 1.3.24）。
type roomProcess struct {
	Commands []string `json:"commands,omitempty"`
	Files    []string `json:"files,omitempty"`
	Summary  string   `json:"summary,omitempty"`
}

type roomMessage struct {
	Seq    uint64 `json:"seq"`
	Sender string `json:"sender"`
	Name   string `json:"name"`
	// To 保留旧单收件人字段以兼容已落盘消息；多收件人/广播新消息用 Mentions（收件人 ID 列表）。
	To        string    `json:"to,omitempty"`
	Mentions  []string  `json:"mentions,omitempty"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created"`
	Operation string    `json:"-"`
	// 本地 1.3.24 协作调度字段（wails_collab_p0.go），全部 additive，
	// 旧历史文件原样可读。Recipients 是唤醒名单，Pending 是顺序派发
	// 尚未唤醒的尾部，Kind 为 ""（聊天）或 pass/process/system/wake/
	// edit/stop 等结构化事件。
	Recipients []string     `json:"recipients,omitempty"`
	Pending    []string     `json:"pending,omitempty"`
	Mode       string       `json:"mode,omitempty"`
	ReplyTo    uint64       `json:"reply_to,omitempty"`
	RefSeq     uint64       `json:"ref_seq,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Hidden     bool         `json:"hidden,omitempty"`
	Edited     bool         `json:"edited,omitempty"`
	MergedInto uint64       `json:"merged_into,omitempty"`
	RelayRound int          `json:"relay_round,omitempty"`
	Process    *roomProcess `json:"process,omitempty"`
	// Result 标记助理提交给主人的最终结果汇报（前端结果卡高亮）。
	Result bool `json:"result,omitempty"`
}
type roomStoredMessage struct {
	Message   roomMessage
	Operation string
}
type roomSyncItem struct {
	Seq       uint64    `json:"seq"`
	Operation string    `json:"operation,omitempty"`
	ID        string    `json:"id,omitempty"`
	Sender    string    `json:"sender,omitempty"`
	Name      string    `json:"name,omitempty"`
	To        string    `json:"to,omitempty"`
	Mentions  []string  `json:"mentions,omitempty"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created,omitempty"`
}
type roomSyncInfo struct {
	State          string `json:"state"`
	CloudConnected bool   `json:"cloud_connected"`
	Pending        int    `json:"pending"`
	LastAttemptAt  int64  `json:"last_attempt_at_ms,omitempty"`
	LastSuccessAt  int64  `json:"last_success_at_ms,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
}
type roomMessages struct {
	path  string
	mu    sync.Mutex
	owner string
	// Only the verified pairing registry may supply assistant IDs and labels.
	member    func(string) (string, bool)
	memberIDs func() []string
	// syncPush 为可注入云端同步通道；未配置时状态如实 local_only/failed。
	syncPush func(items []roomSyncItem) error
	// gate 是主人的停/暂停开关；协作单停与全停驱动同一 gate（本地 1.3.24）。
	gate *roomGate
	// eco 提供审批存储（approval_decide）访问；单测/旧夹具可为 nil（如实报不可用）。
	eco *ecosystemService
	// now/boot 是协作调度测试缝：boot 标识本进程运行，上一进程遗留的
	// working 回合读作 interrupted。
	now  func() time.Time
	boot string
}

var (
	errRoomSeqConflict        = errors.New("seq_conflict")
	errRoomIDConflict         = errors.New("message_id_conflict")
	errCollabCloudUnavailable = errors.New("cloud_unavailable")
)

func (r *roomMessages) identity(actor roomActor) (string, bool) {
	if actor.Owner {
		return "Owner", actor.ID == r.owner && r.owner != ""
	}
	if actor.ID == r.owner || !roomID.MatchString(actor.ID) || r.member == nil {
		return "", false
	}
	name, yes := r.member(actor.ID)
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 64 {
		return "", false
	}
	return name, yes
}

const roomMessageLimit = 16 << 20

func (r *roomMessages) load() ([]roomStoredMessage, error) {
	f, e := os.Open(r.path)
	if errors.Is(e, os.ErrNotExist) {
		return []roomStoredMessage{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, roomMessageLimit+1))
	var all []roomStoredMessage
	if e != nil || len(data) > roomMessageLimit || json.Unmarshal(data, &all) != nil || all == nil {
		return nil, errors.New("message history unavailable")
	}
	for i, v := range all {
		if v.Message.Seq != uint64(i+1) || !roomID.MatchString(v.Operation) ||
			!roomID.MatchString(v.Message.Sender) || (v.Message.To != "" && !roomID.MatchString(v.Message.To)) {
			return nil, errors.New("invalid message history")
		}
		if len(v.Message.Mentions) > 64 {
			return nil, errors.New("invalid message history")
		}
		// 旧版富消息曾将显示名写入 mentions，仅在可解析为真实成员时恢复。
		if len(v.Message.Recipients) > 0 && len(v.Message.Mentions) > 0 {
			if ids, err := r.resolveMentions(v.Message.Mentions, v.Message.Sender); err == nil && len(ids) > 0 {
				all[i].Message.Mentions = ids
				v.Message.Mentions = ids
			}
		}
		for _, id := range v.Message.Mentions {
			if !roomID.MatchString(id) {
				return nil, errors.New("invalid message history")
			}
		}
	}
	return all, nil
}
func (r *roomMessages) save(all []roomStoredMessage) error {
	b, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if len(b) > roomMessageLimit {
		return errors.New("message history full")
	}
	return durableAtomicWrite(r.path, b, 0600)
}

// roomSameStoredRecipients 比较两条消息的收件人集合（空 = 全体）。
func roomSameStoredRecipients(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// send 保留旧单收件人调用签名（定向到 to，to 为空 = 全体广播），供内部旧调用与既有单测使用。
func (r *roomMessages) send(actor roomActor, operation, to, body string) (roomMessage, error) {
	mentions := []string{}
	if to != "" {
		mentions = []string{to}
	}
	return r.sendMentions(actor, operation, mentions, body)
}

// sendMentions 按 BATCH13 新规则发送房间消息：mentions 为空 = 全体可见；
// mentions 非空 = 仅被 @ 的成员可见（多收件人）。
func (r *roomMessages) sendMentions(actor roomActor, operation string, mentionIDs []string, body string) (roomMessage, error) {
	return r.sendMentionsReply(actor, operation, mentionIDs, body, 0)
}

func (r *roomMessages) sendMentionsReply(actor roomActor, operation string, mentionIDs []string, body string, replyTo uint64) (roomMessage, error) {
	name, ok := r.identity(actor)
	body = strings.TrimSpace(body)
	if !ok || !roomID.MatchString(operation) || body == "" || len(body) > 100000 || !utf8.ValidString(body) {
		return roomMessage{}, errors.New("invalid message or sender")
	}
	mentions, e := normalizeRoomRecipients(actor.ID, mentionIDs)
	if e != nil {
		return roomMessage{}, e
	}
	for _, id := range mentions {
		if id == r.owner {
			continue
		}
		if _, yes := r.identity(roomActor{ID: id}); !yes {
			return roomMessage{}, errors.New("unknown room recipient")
		}
	}
	if e := privacyCheckText(body); e != nil {
		return roomMessage{}, e
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return roomMessage{}, e
	}
	for _, v := range all {
		if v.Message.Sender == actor.ID && v.Operation == operation {
			existingRecipients := roomMessageRecipientIDs(v.Message)
			if !roomSameStoredRecipients(existingRecipients, mentions) || v.Message.Text != body {
				return roomMessage{}, fmt.Errorf("%w: message ID already used", errRoomIDConflict)
			}
			return v.Message, nil
		}
	}
	to := ""
	if len(mentions) == 1 {
		to = mentions[0]
	}
	var storedMentions []string
	if len(mentions) > 0 {
		storedMentions = append([]string(nil), mentions...)
	}
	m := roomMessage{Seq: uint64(len(all) + 1), Sender: actor.ID, Name: name, To: to, Mentions: storedMentions, Text: body, Created: time.Now().UTC(), ReplyTo: replyTo}
	if e = r.save(append(all, roomStoredMessage{m, operation})); e != nil {
		return roomMessage{}, e
	}
	r.markRoomLocalChangeLocked()
	return m, nil
}

// ---------------- 同步状态 sidecar ----------------

func (r *roomMessages) syncPath() string { return r.path + ".sync.json" }

func (r *roomMessages) loadRoomSyncLocked() roomSyncInfo {
	info := roomSyncInfo{State: "local_only"}
	f, e := os.Open(r.syncPath())
	if e != nil {
		return info
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 16<<10))
	if e != nil || len(b) > 16<<10 {
		return roomSyncInfo{State: "local_only"}
	}
	var loaded roomSyncInfo
	if json.Unmarshal(b, &loaded) != nil || !validMemorySyncState(loaded.State) {
		return roomSyncInfo{State: "local_only"}
	}
	return loaded
}

func (r *roomMessages) saveRoomSyncLocked(info roomSyncInfo) error {
	b, e := json.Marshal(info)
	if e != nil {
		return e
	}
	return durableAtomicWrite(r.syncPath(), b, 0600)
}

func (r *roomMessages) normalizeRoomSync(info roomSyncInfo) roomSyncInfo {
	if !validMemorySyncState(info.State) {
		info.State = "local_only"
	}
	info.CloudConnected = r.syncPush != nil
	if !info.CloudConnected && (info.State == "synced" || info.State == "pending") {
		info.State = "local_only"
		info.Pending = 0
	}
	return info
}

func (r *roomMessages) roomSyncStatus() roomSyncInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.normalizeRoomSync(r.loadRoomSyncLocked())
}

func (r *roomMessages) roomSyncStatusMap() map[string]any {
	info := r.roomSyncStatus()
	return map[string]any{
		"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
		"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
		"last_error": info.LastError, "error_code": info.ErrorCode,
	}
}

func (r *roomMessages) markRoomLocalChangeLocked() {
	info := r.loadRoomSyncLocked()
	if r.syncPush != nil {
		info.State = "pending"
		info.Pending++
		info.CloudConnected = true
	} else {
		info.State = "local_only"
		info.CloudConnected = false
		info.Pending = 0
	}
	info.ErrorCode = ""
	info.LastError = ""
	_ = r.saveRoomSyncLocked(info)
}

func (r *roomMessages) messageCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return 0
	}
	return len(all)
}

func roomSameSyncContent(ex roomMessage, in roomSyncItem) bool {
	if ex.Sender != in.Sender || ex.Text != in.Text {
		return false
	}
	exRecipients := roomMessageRecipientIDs(ex)
	inRecipients := in.Mentions
	if len(inRecipients) == 0 && in.To != "" {
		inRecipients = []string{in.To}
	}
	return roomSameStoredRecipients(exRecipients, inRecipients)
}

// syncMessages 原子合并外部同步消息：同 id(operation) 同内容/同 seq 同内容幂等去重，
// 同 seq 不同内容或同 id 不同内容返回 typed conflict，整批不落盘；脱敏失败整批拦截。
// BATCH13: 支持 mentions（名称或 ID 列表）；To 为空且 mentions 为空表示全体广播。
func (r *roomMessages) syncMessages(items []roomSyncItem) (applied, duplicated int, err error) {
	prepared := make([]roomSyncItem, 0, len(items))
	seenPreparedOps := map[string]bool{}
	for _, raw := range items {
		text := strings.TrimSpace(raw.Text)
		if text == "" || len(text) > 100000 || !utf8.ValidString(text) {
			return 0, 0, errors.New("invalid sync message text")
		}
		if e := privacyCheckText(text); e != nil {
			return 0, 0, e
		}
		sender := strings.TrimSpace(raw.Sender)
		if sender == "" {
			sender = r.owner
		}
		if sender != r.owner {
			if _, ok := r.identity(roomActor{ID: sender}); !ok {
				return 0, 0, errors.New("invalid sync sender")
			}
		}
		name := strings.TrimSpace(raw.Name)
		if name == "" {
			if sender == r.owner {
				name = "Owner"
			} else if label, ok := r.identity(roomActor{ID: sender}); ok {
				name = label
			} else {
				name = sender
			}
		}
		if utf8.RuneCountInString(name) > 64 {
			return 0, 0, errors.New("invalid sync sender name")
		}
		to := strings.TrimSpace(raw.To)
		if to != "" && to != r.owner {
			if _, ok := r.identity(roomActor{ID: to}); !ok {
				return 0, 0, errors.New("unknown room recipient")
			}
		}
		if to == sender {
			return 0, 0, errors.New("cannot address yourself")
		}
		var mentionIDs []string
		if len(raw.Mentions) > 0 {
			mentionIDs, err = r.resolveMentionTokens(raw.Mentions)
			if err != nil {
				return 0, 0, err
			}
			mentionIDs, err = normalizeRoomRecipients(sender, mentionIDs)
			if err != nil {
				return 0, 0, err
			}
			// 新字段 mentions 优先；To 仅为旧字段兼容，不覆盖 mentions 路由。
			if len(mentionIDs) == 1 {
				to = mentionIDs[0]
			} else {
				to = ""
			}
		} else if to != "" {
			mentionIDs = []string{to}
		}
		op := strings.TrimSpace(raw.Operation)
		if op == "" {
			op = strings.TrimSpace(raw.ID)
		}
		if op == "" && raw.Seq > 0 {
			op = fmt.Sprintf("sync-seq-%d", raw.Seq)
		}
		if op == "" || !roomID.MatchString(op) {
			return 0, 0, errors.New("invalid sync message id/operation")
		}
		opKey := sender + "\x00" + op
		if seenPreparedOps[opKey] {
			// 同一批里重复同 id 交由下面按序去重/冲突判定；保留顺序。
		}
		seenPreparedOps[opKey] = true
		created := raw.Created
		if created.IsZero() {
			created = time.Now().UTC()
		}
		prepared = append(prepared, roomSyncItem{Seq: raw.Seq, Operation: op, Sender: sender, Name: name, To: to,
			Mentions: mentionIDs, Text: text, Created: created.UTC()})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return 0, 0, e
	}
	byOp := map[string]int{}
	bySeq := map[uint64]int{}
	for i, v := range all {
		byOp[v.Message.Sender+"\x00"+v.Operation] = i
		bySeq[v.Message.Seq] = i
	}
	out := append([]roomStoredMessage(nil), all...)
	changed := false
	for _, in := range prepared {
		opKey := in.Sender + "\x00" + in.Operation
		if idx, ok := byOp[opKey]; ok {
			ex := out[idx].Message
			if roomSameSyncContent(ex, in) {
				duplicated++
				continue
			}
			return 0, 0, fmt.Errorf("%w: id=%s 内容不一致（不静默覆盖）", errRoomIDConflict, in.Operation)
		}
		if in.Seq > 0 {
			if idx, ok := bySeq[in.Seq]; ok {
				ex := out[idx].Message
				if roomSameSyncContent(ex, in) {
					duplicated++
					continue
				}
				return 0, 0, fmt.Errorf("%w: seq=%d 内容不一致（现有 id=%s，不静默覆盖）", errRoomSeqConflict, in.Seq, out[idx].Operation)
			}
			if in.Seq != uint64(len(out)+1) {
				return 0, 0, fmt.Errorf("%w: seq=%d 超出连续序号范围（期望 %d）", errRoomSeqConflict, in.Seq, len(out)+1)
			}
		} else {
			in.Seq = uint64(len(out) + 1)
			if _, ok := bySeq[in.Seq]; ok {
				return 0, 0, fmt.Errorf("%w: seq=%d 冲突", errRoomSeqConflict, in.Seq)
			}
		}
		msg := roomMessage{Seq: in.Seq, Sender: in.Sender, Name: in.Name, To: in.To, Mentions: append([]string(nil), in.Mentions...), Text: in.Text, Created: in.Created}
		out = append(out, roomStoredMessage{Message: msg, Operation: in.Operation})
		byOp[opKey] = len(out) - 1
		bySeq[msg.Seq] = len(out) - 1
		applied++
		changed = true
	}
	if changed {
		if e := r.save(out); e != nil {
			return 0, applied, e
		}
		r.markRoomLocalChangeLocked()
	}
	return applied, duplicated, nil
}

// syncNow 尝试将本地房间消息外发同步：先脱敏全部文本（失败拦截不外发），
// 再调用真实同步通道；未配置通道返回 failed/cloud_unavailable，不伪造 synced。
func (r *roomMessages) syncNow() (roomSyncInfo, error) {
	r.mu.Lock()
	all, e := r.load()
	if e != nil {
		r.mu.Unlock()
		return roomSyncInfo{State: "failed", ErrorCode: "storage_unavailable", LastError: "消息存储不可用"}, e
	}
	items := make([]roomSyncItem, 0, len(all))
	for _, v := range all {
		items = append(items, roomSyncItem{Seq: v.Message.Seq, Operation: v.Operation, Sender: v.Message.Sender,
			Name: v.Message.Name, To: v.Message.To, Text: v.Message.Text, Created: v.Message.Created})
	}
	r.mu.Unlock()
	outbound := make([]roomSyncItem, len(items))
	for i, it := range items {
		if chatRedact == nil {
			err := fmt.Errorf("%w: 隐私脱敏器不可用，已拦截同步且未外发", errPrivacyRedactionFailed)
			r.mu.Lock()
			info := r.loadRoomSyncLocked()
			info.State = "failed"
			info.ErrorCode = "privacy_redaction_failed"
			info.LastError = "隐私脱敏失败，已拦截同步且未外发"
			info.LastAttemptAt = time.Now().UnixMilli()
			_ = r.saveRoomSyncLocked(info)
			r.mu.Unlock()
			return r.normalizeRoomSync(info), err
		}
		masked, _, re := chatRedact(it.Text)
		if re != nil {
			err := fmt.Errorf("%w: 隐私脱敏失败，已拦截同步且未外发", errPrivacyRedactionFailed)
			r.mu.Lock()
			info := r.loadRoomSyncLocked()
			info.State = "failed"
			info.CloudConnected = r.syncPush != nil
			info.ErrorCode = "privacy_redaction_failed"
			info.LastError = "隐私脱敏失败，已拦截同步且未外发"
			info.LastAttemptAt = time.Now().UnixMilli()
			_ = r.saveRoomSyncLocked(info)
			r.mu.Unlock()
			return r.normalizeRoomSync(info), err
		}
		outbound[i] = it
		outbound[i].Text = masked
	}
	r.mu.Lock()
	info := r.loadRoomSyncLocked()
	info.LastAttemptAt = time.Now().UnixMilli()
	if r.syncPush == nil {
		info.State = "failed"
		info.CloudConnected = false
		info.ErrorCode = "cloud_unavailable"
		info.LastError = "云端同步通道未接通（未配置云端服务或未登录），消息仅保存在本机"
		_ = r.saveRoomSyncLocked(info)
		r.mu.Unlock()
		return r.normalizeRoomSync(info), errCollabCloudUnavailable
	}
	push := r.syncPush
	info.State = "pending"
	info.CloudConnected = true
	info.Pending = len(items)
	info.ErrorCode = ""
	info.LastError = ""
	if e := r.saveRoomSyncLocked(info); e != nil {
		r.mu.Unlock()
		return r.normalizeRoomSync(info), e
	}
	r.mu.Unlock()
	pushErr := push(outbound)
	r.mu.Lock()
	defer r.mu.Unlock()
	info = r.loadRoomSyncLocked()
	info.LastAttemptAt = time.Now().UnixMilli()
	info.CloudConnected = r.syncPush != nil
	if pushErr != nil {
		info.State = "failed"
		info.ErrorCode = "sync_failed"
		info.LastError = "云端同步失败，稍后可重试"
		_ = r.saveRoomSyncLocked(info)
		return r.normalizeRoomSync(info), errors.New("collaboration sync failed")
	}
	info.State = "synced"
	info.Pending = 0
	info.LastSuccessAt = time.Now().UnixMilli()
	info.ErrorCode = ""
	info.LastError = ""
	_ = r.saveRoomSyncLocked(info)
	return r.normalizeRoomSync(info), nil
}

type roomPage struct {
	Messages []roomMessage `json:"messages"`
	Cursor   uint64        `json:"cursor"`
	More     bool          `json:"more"`
}

func (r *roomMessages) page(actor roomActor, after uint64) (roomPage, error) {
	if _, yes := r.identity(actor); !yes {
		return roomPage{}, errors.New("not a room member")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return roomPage{}, e
	}
	if after > uint64(len(all)) {
		return roomPage{}, errors.New("invalid message cursor")
	}
	out := roomPage{Messages: []roomMessage{}, Cursor: after}
	for _, v := range all[after:] {
		m := v.Message
		visible := roomMessageVisibleTo(m, actor)
		if visible {
			if len(out.Messages) == 50 {
				out.More = true
				break
			}
			out.Messages = append(out.Messages, m)
		}
		out.Cursor = m.Seq
	}
	return out, nil
}

func roomSyncFail(w http.ResponseWriter, status int, code, reason string, conflict bool, err error, info roomSyncInfo) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false, "error_code": code, "reason": reason, "conflict": conflict, "error": err.Error(),
		"sync": map[string]any{
			"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
			"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
			"last_error": info.LastError, "error_code": info.ErrorCode,
		},
	})
}

// The owner endpoint is only mounted on the Wails private asset handler.
// A remote transport must instead provide its own verified pairing identity.
func (r *roomMessages) desktop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/migration/collaboration" {
			next.ServeHTTP(w, q)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if q.Method != "POST" || !strings.HasPrefix(q.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "expected JSON POST", 400)
			return
		}
		var in struct {
			Action    string   `json:"action"`
			Operation string   `json:"operation"`
			Text      string   `json:"text"`
			To        string   `json:"to"` // BATCH13: 已废弃，接受但忽略；收件人只由 mentions 决定
			Mentions  []string `json:"mentions"`
			// BATCH13: 旧模式/路由字段只做兼容接收并忽略，绝不参与路由或回显。
			Mode            string         `json:"mode"`
			DefaultRoute    string         `json:"default_route"`
			Route           string         `json:"route"`
			Strategy        string         `json:"strategy"`
			ReplyToOriginal bool           `json:"reply_to_original"`
			ContinueLast    bool           `json:"continue_last"`
			After           uint64         `json:"after"`
			Messages        []roomSyncItem `json:"messages"`
			// 协作审批决定（P0）：与 mini_task_approval_decide 同源。
			ApprovalID string `json:"approval_id"`
			Allow      bool   `json:"allow"`
			Requester  string `json:"requester"`
			// 本地 1.3.24 协作窗口字段（编辑/回合动作/设置）。
			MentionAll bool           `json:"mention_all"`
			ReplyTo    uint64         `json:"reply_to"`
			Seq        uint64         `json:"seq"`
			Member     string         `json:"member"`
			Settings   collabSettings `json:"settings"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, q.Body, 262144))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid message request", 400)
			return
		}
		actor := roomActor{ID: r.owner, Owner: true}
		switch in.Action {
		case "list":
			x, e := r.page(actor, in.After)
			if e != nil {
				http.Error(w, "could not read room", 409)
				return
			}
			emitChat(w, r.pageView(x))
		case "send":
			// 统一走 sendRich：mentions 为空 = 全体可见；mentions 非空 = 只发给被 @ 的成员。
			// to/default_route 不参与路由；mode 仅在明确给出合法协作模式时传入（默认 parallel 语义）。
			if in.MentionAll {
				in.Mentions = []string{"所有人"}
			}
			x, e := r.sendRich(actor, roomSendInput{
				Operation: in.Operation, Text: in.Text, Mentions: in.Mentions,
				MentionAll: in.MentionAll, ReplyTo: in.ReplyTo,
			})
			if e != nil {
				if errors.Is(e, errPrivacyRedactionFailed) {
					roomSyncFail(w, http.StatusBadRequest, "privacy_redaction_failed", "privacy_redaction_failed", false, e, r.roomSyncStatus())
					return
				}
				if strings.Contains(e.Error(), "unknown room recipient") || strings.Contains(e.Error(), "ambiguous room recipient") {
					http.Error(w, e.Error(), http.StatusConflict)
					return
				}
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, map[string]any{"ok": true, "message": r.messageView(x), "members": r.profiles()})
		case "approval_decide":
			r.handleRoomApprovalDecide(w, q.Context(), in.ApprovalID, in.Allow)
		case "sync-status":
			info := r.roomSyncStatus()
			emitChat(w, map[string]any{"ok": true, "sync": map[string]any{
				"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
				"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
				"last_error": info.LastError, "error_code": info.ErrorCode,
			}, "sync_status": info.State, "message_count": r.messageCount()})
		case "sync":
			applied, dup, e := r.syncMessages(in.Messages)
			if e != nil {
				status := http.StatusConflict
				code, reason, conflict := "seq_conflict", "seq_conflict", true
				switch {
				case errors.Is(e, errPrivacyRedactionFailed):
					status, code, reason, conflict = http.StatusBadRequest, "privacy_redaction_failed", "privacy_redaction_failed", false
				case errors.Is(e, errRoomIDConflict):
					code, reason = "message_id_conflict", "id_conflict"
				case errors.Is(e, errRoomSeqConflict):
					code, reason = "seq_conflict", "seq_conflict"
				default:
					status, code, reason, conflict = http.StatusBadRequest, "invalid_sync_request", "", false
				}
				roomSyncFail(w, status, code, reason, conflict, e, r.roomSyncStatus())
				return
			}
			info := r.roomSyncStatus()
			emitChat(w, map[string]any{"ok": true, "applied": applied, "duplicated": dup,
				"message_count": r.messageCount(), "sync_status": info.State, "sync": r.roomSyncStatusMap()})
		case "sync-push":
			info, e := r.syncNow()
			if e != nil {
				status := http.StatusBadGateway
				code := "sync_failed"
				switch {
				case errors.Is(e, errCollabCloudUnavailable):
					status, code = http.StatusServiceUnavailable, "cloud_unavailable"
				case errors.Is(e, errPrivacyRedactionFailed):
					status, code = http.StatusBadRequest, "privacy_redaction_failed"
				}
				roomSyncFail(w, status, code, code, false, e, info)
				return
			}
			info = r.normalizeRoomSync(info)
			emitChat(w, map[string]any{"ok": true, "sync_status": info.State, "sync": map[string]any{
				"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
				"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
				"last_error": info.LastError, "error_code": info.ErrorCode,
			}})
		case "edit":
			x, e := r.editMessage(actor, in.Seq, in.Text, in.Mentions, in.MentionAll)
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, x)
		case "state":
			x, e := r.stateView()
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, x)
		case "set_settings":
			x, e := r.setSettings(actor, in.Settings)
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, x)
		case "stop", "stop_all", "resume", "resume_all", "continue", "retry":
			var e error
			switch in.Action {
			case "stop":
				e = r.stopMember(actor, in.Member, false)
			case "stop_all":
				e = r.stopMember(actor, "", true)
			case "resume":
				e = r.resumeMember(actor, in.Member, false)
			case "resume_all":
				e = r.resumeMember(actor, "", true)
			case "continue":
				e = r.continueTurn(actor, in.Member, false)
			case "retry":
				e = r.continueTurn(actor, in.Member, true)
			}
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			x, e := r.stateView()
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			emitChat(w, x)

		default:
			http.Error(w, "unknown room action", 400)
		}
	})
}
