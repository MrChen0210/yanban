package main

// sharedMemory 是本地/共享记忆存储（BATCH7 一致性增强）：
//   - 写入/更新/导入前强制隐私脱敏校验；脱敏失败直接拦截（不落盘、不外发）并明确报错；
//   - memoryEntry 增加 seq/sync_status（旧文件缺字段按 id/local_only 兼容读取）；
//   - applySynced 同步接收：同 id 同内容幂等去重只记一次；同 seq 不同内容/同 id 不同内容
//     如实返回 conflict，原子终止不静默覆盖；
//   - 同步状态 local_only/pending/synced/failed 持久化到 sidecar，云端未接通（无同步通道）
//     时绝不报 synced；sync 动作先脱敏再调用真实同步通道（未配置则 failed/cloud_unavailable）。
import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type sharedMemory struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
	// syncPush 为可注入云端同步通道；生产未配置时保持 nil，状态如实为 local_only/failed。
	syncPush func(entries []memoryEntry) error
}

type memoryEntry struct {
	ID         int       `json:"id"`
	Seq        uint64    `json:"seq,omitempty"`
	Text       string    `json:"text"`
	From       string    `json:"from"`
	At         time.Time `json:"at"`
	SyncStatus string    `json:"sync_status,omitempty"`
}

type memorySyncInfo struct {
	State          string `json:"state"` // local_only | pending | synced | failed
	CloudConnected bool   `json:"cloud_connected"`
	Pending        int    `json:"pending"`
	LastAttemptAt  int64  `json:"last_attempt_at_ms,omitempty"`
	LastSuccessAt  int64  `json:"last_success_at_ms,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
}

const (
	memoryEntryLimit = 500
	memoryTextLimit  = 4000
)

var (
	errPrivacyRedactionFailed = errors.New("privacy_redaction_failed")
	errMemoryConflict         = errors.New("memory_conflict")
	errMemorySeqConflict      = errors.New("seq_conflict")
	errMemoryCloudUnavailable = errors.New("cloud_unavailable")
)

// privacyCheckText 对所有将落盘/外发的共享内容做强制脱敏校验：脱敏函数失败时拦截，
// 绝不回退原文写入或发送。成功时本地仍存原文，外发前再使用脱敏后的文本。
func privacyCheckText(text string) error {
	if chatRedact == nil {
		return fmt.Errorf("%w: 隐私脱敏器不可用，已拦截写入", errPrivacyRedactionFailed)
	}
	if _, _, e := chatRedact(text); e != nil {
		return fmt.Errorf("%w: 隐私脱敏失败，已拦截写入且未外发", errPrivacyRedactionFailed)
	}
	return nil
}

func (m *sharedMemory) clock() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *sharedMemory) syncPath() string { return m.path + ".sync.json" }

func validMemorySyncState(s string) bool {
	return s == "local_only" || s == "pending" || s == "synced" || s == "failed"
}

func memoryEntrySeq(e memoryEntry) uint64 {
	if e.Seq > 0 {
		return e.Seq
	}
	return uint64(e.ID)
}

func validMemoryText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > memoryTextLimit || !utf8.ValidString(text) {
		return "", errors.New("memory text must be 1-4000 characters")
	}
	return text, nil
}

func (m *sharedMemory) load() ([]memoryEntry, error) {
	b, e := os.ReadFile(m.path)
	if errors.Is(e, os.ErrNotExist) {
		return []memoryEntry{}, nil
	}
	if e != nil || len(b) > 4<<20 {
		return nil, errors.New("shared memory unavailable")
	}
	var all []memoryEntry
	if json.Unmarshal(b, &all) != nil || all == nil || len(all) > memoryEntryLimit {
		return nil, errors.New("shared memory unavailable")
	}
	seen := map[int]bool{}
	seenSeq := map[uint64]bool{}
	for _, entry := range all {
		if entry.ID <= 0 || seen[entry.ID] || strings.TrimSpace(entry.Text) == "" || utf8.RuneCountInString(entry.Text) > memoryTextLimit {
			return nil, errors.New("shared memory unavailable")
		}
		if entry.SyncStatus != "" && !validMemorySyncState(entry.SyncStatus) {
			return nil, errors.New("shared memory unavailable")
		}
		seq := memoryEntrySeq(entry)
		if seenSeq[seq] {
			return nil, errors.New("shared memory unavailable")
		}
		seen[entry.ID] = true
		seenSeq[seq] = true
	}
	return all, nil
}

func (m *sharedMemory) save(all []memoryEntry) error {
	b, e := json.Marshal(all)
	if e != nil {
		return e
	}
	return durableAtomicWrite(m.path, b, 0600)
}

func (m *sharedMemory) list() ([]memoryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.load()
}

// ---------------- 同步状态（sidecar 持久化） ----------------

func (m *sharedMemory) loadSyncInfoLocked() memorySyncInfo {
	info := memorySyncInfo{State: "local_only"}
	f, e := os.Open(m.syncPath())
	if e != nil {
		return info
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 16<<10))
	if e != nil || len(b) > 16<<10 {
		return memorySyncInfo{State: "local_only"}
	}
	var loaded memorySyncInfo
	if json.Unmarshal(b, &loaded) != nil || !validMemorySyncState(loaded.State) {
		return memorySyncInfo{State: "local_only"}
	}
	return loaded
}

func (m *sharedMemory) saveSyncInfoLocked(info memorySyncInfo) error {
	b, e := json.Marshal(info)
	if e != nil {
		return e
	}
	return durableAtomicWrite(m.syncPath(), b, 0600)
}

// normalizeSyncInfo 真云未接通（syncPush 未配置）时，不把 synced/pending 展示成已同步。
func (m *sharedMemory) normalizeSyncInfo(info memorySyncInfo) memorySyncInfo {
	if !validMemorySyncState(info.State) || info.State == "" {
		info.State = "local_only"
	}
	info.CloudConnected = m.syncPush != nil
	if !info.CloudConnected && (info.State == "synced" || info.State == "pending") {
		info.State = "local_only"
		info.Pending = 0
	}
	return info
}

func (m *sharedMemory) syncStatus() memorySyncInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.normalizeSyncInfo(m.loadSyncInfoLocked())
}

func (m *sharedMemory) syncStatusMap() map[string]any {
	info := m.syncStatus()
	return map[string]any{
		"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
		"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
		"last_error": info.LastError, "error_code": info.ErrorCode,
	}
}

// markMemoryLocalChangeLocked 在本地内容变化后更新同步状态（不伪造 synced）。
func (m *sharedMemory) markMemoryLocalChangeLocked() {
	info := m.loadSyncInfoLocked()
	if m.syncPush != nil {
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
	_ = m.saveSyncInfoLocked(info)
}

func (m *sharedMemory) newEntrySyncStatusLocked() string {
	if m.syncPush != nil {
		return "pending"
	}
	return "local_only"
}

func (m *sharedMemory) seqPath() string { return m.path + ".seq" }

// nextMemoryIDLocked never reuses an ID after deletion: it takes the larger
// of the current maximum and the persisted high-water mark.
func (m *sharedMemory) nextMemoryIDLocked(all []memoryEntry) int {
	max := 0
	for _, entry := range all {
		if entry.ID > max {
			max = entry.ID
		}
	}
	if b, e := os.ReadFile(m.seqPath()); e == nil {
		if n, e := strconv.Atoi(strings.TrimSpace(string(b))); e == nil && n > max && n < 1<<30 {
			max = n
		}
	}
	return max + 1
}

func (m *sharedMemory) rememberSeqLocked(maxID int) {
	_ = durableAtomicWrite(m.seqPath(), []byte(strconv.Itoa(maxID)), 0600)
}

func (m *sharedMemory) write(from, text string) (memoryEntry, bool, error) {
	text, e := validMemoryText(text)
	if e != nil {
		return memoryEntry{}, false, e
	}
	if e := privacyCheckText(text); e != nil {
		return memoryEntry{}, false, e
	}
	from = strings.TrimSpace(from)
	if from == "" {
		from = "desktop"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e := m.load()
	if e != nil {
		return memoryEntry{}, false, e
	}
	for _, entry := range all {
		if entry.Text == text {
			return entry, true, nil
		}
	}
	if len(all) >= memoryEntryLimit {
		return memoryEntry{}, false, errors.New("shared memory is full (500 entries)")
	}
	// IDs stay unique after deletions: always one past the current maximum.
	id := m.nextMemoryIDLocked(all)
	entry := memoryEntry{ID: id, Seq: uint64(id), Text: text, From: from, At: m.clock().UTC(),
		SyncStatus: m.newEntrySyncStatusLocked()}
	if e = m.save(append(all, entry)); e != nil {
		return memoryEntry{}, false, e
	}
	m.rememberSeqLocked(entry.ID)
	m.markMemoryLocalChangeLocked()
	return entry, false, nil
}

// update replaces the text of an existing shared memory entry.
func (m *sharedMemory) update(id int, text, from string) (memoryEntry, error) {
	text, e := validMemoryText(text)
	if e != nil {
		return memoryEntry{}, e
	}
	if e := privacyCheckText(text); e != nil {
		return memoryEntry{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e := m.load()
	if e != nil {
		return memoryEntry{}, e
	}
	for i := range all {
		if all[i].ID != id {
			continue
		}
		all[i].Text = text
		if strings.TrimSpace(from) != "" {
			all[i].From = strings.TrimSpace(from)
		}
		all[i].SyncStatus = m.newEntrySyncStatusLocked()
		if e = m.save(all); e != nil {
			return memoryEntry{}, e
		}
		m.markMemoryLocalChangeLocked()
		return all[i], nil
	}
	return memoryEntry{}, errors.New("memory not found")
}

// remove deletes one shared memory entry.
func (m *sharedMemory) remove(id int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e := m.load()
	if e != nil {
		return e
	}
	for i := range all {
		if all[i].ID == id {
			next := append(append([]memoryEntry{}, all[:i]...), all[i+1:]...)
			if e = m.save(next); e != nil {
				return e
			}
			m.markMemoryLocalChangeLocked()
			return nil
		}
	}
	return errors.New("memory not found")
}

// importLines writes every non-empty line as a memory entry, skipping
// entries that already exist (write is de-duplicating) and stopping at the
// 500-entry limit without losing what was already added. Any privacy redaction
// failure aborts the entire import before touching disk.
func (m *sharedMemory) importLines(from string, lines []string) (added, skipped int, all []memoryEntry, e error) {
	if strings.TrimSpace(from) == "" {
		from = "desktop"
	}
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, err := validMemoryText(line); err != nil {
			skipped++
			continue
		}
		if err := privacyCheckText(line); err != nil {
			return 0, 0, nil, err
		}
		cleaned = append(cleaned, line)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e = m.load()
	if e != nil {
		return 0, skipped, nil, e
	}
	high := 0
	for _, text := range cleaned {
		duplicate := false
		for _, entry := range all {
			if entry.Text == text {
				duplicate = true
				break
			}
		}
		if duplicate {
			skipped++
			continue
		}
		if len(all) >= memoryEntryLimit {
			skipped++
			continue
		}
		id := m.nextMemoryIDLocked(all)
		all = append(all, memoryEntry{ID: id, Seq: uint64(id), Text: text, From: from, At: m.clock().UTC(),
			SyncStatus: m.newEntrySyncStatusLocked()})
		added++
		if id > high {
			high = id
		}
	}
	if added > 0 {
		if e = m.save(all); e != nil {
			return 0, skipped, nil, e
		}
		m.rememberSeqLocked(high)
		m.markMemoryLocalChangeLocked()
	}
	return added, skipped, all, nil
}

// applySynced 接收外部/云端同步条目，原子执行：
//   - 同 id 同内容（seq 一致）幂等去重只记一次；
//   - 同 id 不同内容、同 seq 不同内容如实返回 conflict，不修改任何数据；
//   - 脱敏失败拦截整批，不落盘。
func (m *sharedMemory) applySynced(entries []memoryEntry) (added, duplicated int, err error) {
	prepared := make([]memoryEntry, 0, len(entries))
	for _, in := range entries {
		if in.ID <= 0 {
			return 0, 0, fmt.Errorf("%w: 缺少合法 id", errMemoryConflict)
		}
		text, e := validMemoryText(in.Text)
		if e != nil {
			return 0, 0, e
		}
		if e := privacyCheckText(text); e != nil {
			return 0, 0, e
		}
		seq := in.Seq
		if seq == 0 {
			seq = uint64(in.ID)
		}
		from := strings.TrimSpace(in.From)
		if from == "" {
			from = "sync"
		}
		at := in.At
		if at.IsZero() {
			at = m.clock().UTC()
		}
		prepared = append(prepared, memoryEntry{ID: in.ID, Seq: seq, Text: text, From: from, At: at.UTC(), SyncStatus: "synced"})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e := m.load()
	if e != nil {
		return 0, 0, e
	}
	byID := map[int]int{}
	bySeq := map[uint64]int{}
	for i, a := range all {
		byID[a.ID] = i
		bySeq[memoryEntrySeq(a)] = i
	}
	out := append([]memoryEntry(nil), all...)
	for _, in := range prepared {
		if idx, ok := byID[in.ID]; ok {
			ex := out[idx]
			// 同 id 同内容只记一次（即使调用方重复传入的 seq 字段略有差异也不重复记）。
			if ex.Text == in.Text {
				duplicated++
				continue
			}
			return 0, 0, fmt.Errorf("%w: id=%d 内容不一致（不静默覆盖）", errMemoryConflict, in.ID)
		}
		if idx, ok := bySeq[in.Seq]; ok {
			ex := out[idx]
			if ex.Text == in.Text {
				duplicated++
				continue
			}
			return 0, 0, fmt.Errorf("%w: seq=%d 内容不一致（现有 id=%d，不静默覆盖）", errMemorySeqConflict, in.Seq, ex.ID)
		}
		if len(out) >= memoryEntryLimit {
			return 0, 0, errors.New("shared memory is full (500 entries)")
		}
		out = append(out, in)
		byID[in.ID] = len(out) - 1
		bySeq[in.Seq] = len(out) - 1
		added++
	}
	if added > 0 {
		if e = m.save(out); e != nil {
			return 0, 0, e
		}
		high := 0
		for _, a := range out {
			if a.ID > high {
				high = a.ID
			}
		}
		m.rememberSeqLocked(high)
	}
	return added, duplicated, nil
}

// syncNow 尝试将共享记忆同步到云端：先对全部条目脱敏（失败拦截不外发），
// 再调用注入的真实同步通道；未配置云端通道返回 failed/cloud_unavailable，
// 绝不伪造 synced。
func (m *sharedMemory) syncNow() (memorySyncInfo, error) {
	m.mu.Lock()
	all, e := m.load()
	if e != nil {
		m.mu.Unlock()
		return memorySyncInfo{State: "failed", ErrorCode: "storage_unavailable", LastError: "记忆存储不可用"}, e
	}
	snapshot := append([]memoryEntry(nil), all...)
	m.mu.Unlock()
	outbound := make([]memoryEntry, len(snapshot))
	for i, ent := range snapshot {
		if chatRedact == nil {
			err := fmt.Errorf("%w: 隐私脱敏器不可用，已拦截同步且未外发", errPrivacyRedactionFailed)
			m.mu.Lock()
			info := m.loadSyncInfoLocked()
			info.State = "failed"
			info.ErrorCode = "privacy_redaction_failed"
			info.LastError = "隐私脱敏失败，已拦截同步且未外发"
			info.LastAttemptAt = m.clock().UnixMilli()
			_ = m.saveSyncInfoLocked(info)
			m.mu.Unlock()
			return m.normalizeSyncInfo(info), err
		}
		masked, _, re := chatRedact(ent.Text)
		if re != nil {
			err := fmt.Errorf("%w: 隐私脱敏失败，已拦截同步且未外发", errPrivacyRedactionFailed)
			m.mu.Lock()
			info := m.loadSyncInfoLocked()
			info.State = "failed"
			info.CloudConnected = m.syncPush != nil
			info.ErrorCode = "privacy_redaction_failed"
			info.LastError = "隐私脱敏失败，已拦截同步且未外发"
			info.LastAttemptAt = m.clock().UnixMilli()
			_ = m.saveSyncInfoLocked(info)
			m.mu.Unlock()
			return m.normalizeSyncInfo(info), err
		}
		outbound[i] = ent
		outbound[i].Text = masked
	}
	m.mu.Lock()
	info := m.loadSyncInfoLocked()
	info.LastAttemptAt = m.clock().UnixMilli()
	if m.syncPush == nil {
		info.State = "failed"
		info.CloudConnected = false
		info.ErrorCode = "cloud_unavailable"
		info.LastError = "云端同步通道未接通（未配置云端服务或未登录），记忆仅保存在本机"
		_ = m.saveSyncInfoLocked(info)
		m.mu.Unlock()
		return m.normalizeSyncInfo(info), errMemoryCloudUnavailable
	}
	push := m.syncPush
	info.State = "pending"
	info.CloudConnected = true
	info.Pending = len(snapshot)
	info.ErrorCode = ""
	info.LastError = ""
	if e := m.saveSyncInfoLocked(info); e != nil {
		m.mu.Unlock()
		return m.normalizeSyncInfo(info), e
	}
	m.mu.Unlock()
	pushErr := push(outbound)
	m.mu.Lock()
	defer m.mu.Unlock()
	info = m.loadSyncInfoLocked()
	info.LastAttemptAt = m.clock().UnixMilli()
	info.CloudConnected = m.syncPush != nil
	if pushErr != nil {
		info.State = "failed"
		info.ErrorCode = "sync_failed"
		info.LastError = "云端同步失败，稍后可重试"
		_ = m.saveSyncInfoLocked(info)
		// 不把上游错误原文（可能含令牌/地址）透出到接口。
		return m.normalizeSyncInfo(info), errors.New("memory sync failed")
	}
	all2, e := m.load()
	if e == nil {
		for i := range all2 {
			all2[i].SyncStatus = "synced"
		}
		if e = m.save(all2); e != nil {
			info.State = "failed"
			info.ErrorCode = "storage_unavailable"
			info.LastError = "同步完成但本地状态保存失败"
			_ = m.saveSyncInfoLocked(info)
			return m.normalizeSyncInfo(info), e
		}
	}
	info.State = "synced"
	info.Pending = 0
	info.LastSuccessAt = m.clock().UnixMilli()
	info.ErrorCode = ""
	info.LastError = ""
	_ = m.saveSyncInfoLocked(info)
	return m.normalizeSyncInfo(info), nil
}
