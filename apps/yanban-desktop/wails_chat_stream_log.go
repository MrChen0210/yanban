package main

// BATCH9: 聊天流式重放落盘日志。
// - 每个会话最近一次流的事件按 seq 顺序以 NDJSON 追加落盘（chat.json.streams.ndjson）；
// - 进程重启后 loadStreamLogs 重新装载，stream_resume 可按 last_seq 补发；
// - 条数（默认 512）与字节（默认 256KB）双上限全局轮转，旧事件被裁剪后
//   过旧 last_seq 返回 resync_required 并给出 earliest_seq；
// - 损坏/截断尾行 fail-closed：先备份 .corrupt-<时间戳>-<hash>，丢弃整份日志、不假重放，
//   备份失败则禁用继续写入并如实报错；
// - 落盘前事件正文经 chatRedact 占位脱敏（不落原值）；脱敏失败写占位并标
//   redaction_blocked，绝不把原文写入日志；内存实时流仍按既有契约展示还原文本。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type chatStreamDiskLine struct {
	ConversationID string          `json:"conversation_id"`
	Task           string          `json:"task,omitempty"`
	StreamID       string          `json:"stream_id"`
	Seq            int64           `json:"seq"`
	AtMS           int64           `json:"at_ms"`
	Event          streamChatEvent `json:"event"`
}

func streamLogDiskPath(chatPath string) string {
	if strings.TrimSpace(chatPath) == "" {
		return ""
	}
	return chatPath + ".streams.ndjson"
}

func (s *chatStore) effectiveStreamDiskMaxEvents() int {
	if s.streamDiskMaxEvents > 0 {
		return s.streamDiskMaxEvents
	}
	return streamReplayMaxEvents
}

func (s *chatStore) effectiveStreamDiskMaxBytes() int64 {
	if s.streamDiskMaxBytes > 0 {
		return s.streamDiskMaxBytes
	}
	return streamReplayMaxBytes
}

func (s *chatStore) streamNowMS() int64 {
	if s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func sanitizeStreamEventForDisk(ev streamChatEvent) (streamChatEvent, bool) {
	cp := ev
	blocked := false
	redactText := func(in string) string {
		if in == "" {
			return ""
		}
		if chatRedact == nil {
			blocked = true
			return "[脱敏失败已拦截]"
		}
		out, _, err := chatRedact(in)
		if err != nil {
			blocked = true
			return "[脱敏失败已拦截]"
		}
		return out
	}
	cp.Delta = redactText(cp.Delta)
	if cp.Error != "" {
		cp.Error = privacyRedactForLog(cp.Error)
	}
	if cp.Conversation != nil {
		c := *cp.Conversation
		c.Title = redactText(c.Title)
		c.Attachments = nil
		if c.Messages != nil {
			msgs := make([]chatMessage, len(c.Messages))
			for i, m := range c.Messages {
				msgs[i] = chatMessage{Role: m.Role, Content: redactText(m.Content)}
			}
			c.Messages = msgs
		}
		if c.Partial != nil {
			partial := make(map[int]string, len(c.Partial))
			for k, v := range c.Partial {
				partial[k] = v
			}
			c.Partial = partial
		}
		cp.Conversation = &c
	}
	cp.RedactionBlocked = blocked || ev.RedactionBlocked
	return cp, blocked
}

func streamDiskLineBytes(line chatStreamDiskLine) ([]byte, error) {
	raw, err := json.Marshal(line)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (s *chatStore) streamLogCorruptLocked(reason string) {
	s.streamRecovered = true
	s.streamRecoveredReason = reason
	s.streamRecoveredFile = ""
	s.streamRecoveredBackupError = ""
	s.streamLogs = map[string]*chatStreamLog{}
	if strings.TrimSpace(s.streamLogPath) == "" {
		s.streamPersistDisabled = true
		return
	}
	backup, err := durableBackupCorruptCopy(s.streamLogPath, time.Now)
	if err != nil {
		s.streamPersistDisabled = true
		s.streamRecoveredBackupError = err.Error()
		return
	}
	s.streamRecoveredFile = backup
	// 备份成功后移除损坏原文件，后续新流写干净日志；备份文件保留供排查。
	_ = os.Remove(s.streamLogPath)
}

// loadStreamLogs reads the bounded NDJSON log at startup. Any malformed line
// (including a truncated tail) fails closed: the whole file is isolated and
// no partial events are exposed for replay.
func (s *chatStore) loadStreamLogs() {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if s.streamLogs == nil {
		s.streamLogs = map[string]*chatStreamLog{}
	}
	if strings.TrimSpace(s.streamLogPath) == "" {
		return
	}
	f, err := os.Open(s.streamLogPath)
	if err != nil {
		if !os.IsNotExist(err) {
			s.streamRecovered = true
			s.streamRecoveredReason = "流日志不可读：" + err.Error()
		}
		return
	}
	defer f.Close()
	corrupt := func(reason string) {
		// Windows 下必须先关闭读取句柄再隔离/删除原损坏文件，否则 os.Remove 会因占用失败。
		_ = f.Close()
		s.streamLogCorruptLocked(reason)
	}
	info, _ := f.Stat()
	if info != nil && info.Size() > 8<<20 {
		corrupt("流日志超过 8MB 安全读取上限")
		return
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	loaded := map[string]*chatStreamLog{}
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var d chatStreamDiskLine
		if len(raw) > 512<<10 || json.Unmarshal([]byte(raw), &d) != nil {
			corrupt("流日志第 " + strconv.Itoa(lineNo) + " 行损坏")
			return
		}
		if d.ConversationID == "" || d.StreamID == "" || d.Seq <= 0 || d.Event.Type == "" || d.Event.Seq != d.Seq {
			corrupt("流日志第 " + strconv.Itoa(lineNo) + " 行字段不合法")
			return
		}
		if d.Event.StreamID == "" {
			d.Event.StreamID = d.StreamID
		}
		if d.Event.StreamID != d.StreamID {
			corrupt("流日志第 " + strconv.Itoa(lineNo) + " 行 stream_id 不一致")
			return
		}
		log := loaded[d.ConversationID]
		if log == nil || log.ID != d.StreamID {
			// 新流覆盖同会话旧流；旧流事件不再可重放。
			log = &chatStreamLog{ID: d.StreamID, ConversationID: d.ConversationID}
			loaded[d.ConversationID] = log
		}
		if log.LastSeq > 0 && d.Seq != log.LastSeq+1 {
			corrupt("流日志第 " + strconv.Itoa(lineNo) + " 行 seq 不连续")
			return
		}
		lineCopy := append([]byte(raw), '\n')
		at := d.AtMS
		if at <= 0 {
			at = s.streamNowMS()
		}
		log.Events = append(log.Events, d.Event)
		log.sizes = append(log.sizes, streamEventSize(d.Event))
		log.Bytes += streamEventSize(d.Event)
		log.DiskLines = append(log.DiskLines, lineCopy)
		log.DiskSizes = append(log.DiskSizes, len(lineCopy))
		log.DiskAtMS = append(log.DiskAtMS, at)
		log.LastSeq = d.Seq
		if log.FirstSeq == 0 {
			log.FirstSeq = d.Seq
		}
		if d.Event.Type == "end" {
			log.Complete = true
		}
	}
	if err := scanner.Err(); err != nil {
		corrupt("流日志读取中断：" + err.Error())
		return
	}
	s.streamLogs = loaded
	trimmed := s.trimStreamLogsLocked()
	if trimmed {
		s.rewriteStreamLogFileLocked()
	}
}

func (s *chatStore) streamDiskTotalsLocked() (events int, bytesTotal int64) {
	for _, log := range s.streamLogs {
		events += len(log.DiskLines)
		for _, n := range log.DiskSizes {
			bytesTotal += int64(n)
		}
	}
	return
}

// trimStreamLogsLocked enforces the global event-count and byte-size bounds by
// dropping the oldest persisted events across conversations. Old events become
// un-replayable and stream_resume reports resync_required + earliest_seq.
func (s *chatStore) trimStreamLogsLocked() bool {
	changed := false
	maxEvents := s.effectiveStreamDiskMaxEvents()
	maxBytes := s.effectiveStreamDiskMaxBytes()
	for {
		events, totalBytes := s.streamDiskTotalsLocked()
		if events == 0 || (events <= maxEvents && totalBytes <= maxBytes) {
			break
		}
		var oldestConv string
		var oldestAt int64
		first := true
		for conv, log := range s.streamLogs {
			if len(log.Events) == 0 {
				continue
			}
			at := int64(0)
			if len(log.DiskAtMS) > 0 {
				at = log.DiskAtMS[0]
			}
			if first || at < oldestAt || (at == oldestAt && conv < oldestConv) {
				first = false
				oldestAt = at
				oldestConv = conv
			}
		}
		if oldestConv == "" {
			break
		}
		log := s.streamLogs[oldestConv]
		dropped := log.Events[0]
		if dropped.Type == "end" {
			log.Complete = false
		}
		log.Events = log.Events[1:]
		if len(log.sizes) > 0 {
			log.Bytes -= log.sizes[0]
			log.sizes = log.sizes[1:]
		}
		if len(log.DiskLines) > 0 {
			log.DiskLines = log.DiskLines[1:]
		}
		if len(log.DiskSizes) > 0 {
			log.DiskSizes = log.DiskSizes[1:]
		}
		if len(log.DiskAtMS) > 0 {
			log.DiskAtMS = log.DiskAtMS[1:]
		}
		if log.Bytes < 0 {
			log.Bytes = 0
		}
		if len(log.Events) > 0 {
			log.FirstSeq = log.Events[0].Seq
		} else {
			log.FirstSeq = 0
			log.Complete = false
		}
		changed = true
	}
	return changed
}

func (s *chatStore) rewriteStreamLogFileLocked() {
	if strings.TrimSpace(s.streamLogPath) == "" || s.streamPersistDisabled {
		return
	}
	convs := make([]string, 0, len(s.streamLogs))
	for conv, log := range s.streamLogs {
		if len(log.DiskLines) > 0 {
			convs = append(convs, conv)
		}
	}
	sort.Strings(convs)
	var buf bytes.Buffer
	for _, conv := range convs {
		for _, line := range s.streamLogs[conv].DiskLines {
			buf.Write(line)
		}
	}
	if buf.Len() == 0 {
		if err := os.Remove(s.streamLogPath); err != nil && !os.IsNotExist(err) {
			s.streamPersistErr = err.Error()
		}
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.streamLogPath), 0700); err != nil {
		s.streamPersistErr = err.Error()
		return
	}
	if err := durableAtomicWrite(s.streamLogPath, buf.Bytes(), 0600); err != nil {
		s.streamPersistErr = err.Error()
		return
	}
	s.streamPersistErr = ""
}

func (s *chatStore) appendStreamDiskLocked(log *chatStreamLog, ev streamChatEvent) {
	if strings.TrimSpace(s.streamLogPath) == "" || s.streamPersistDisabled {
		return
	}
	sanitized, _ := sanitizeStreamEventForDisk(ev)
	line := chatStreamDiskLine{
		ConversationID: log.ConversationID, Task: sanitized.Task, StreamID: log.ID,
		Seq: ev.Seq, AtMS: s.streamNowMS(), Event: sanitized,
	}
	raw, err := streamDiskLineBytes(line)
	if err != nil {
		s.streamPersistErr = err.Error()
		return
	}
	log.DiskLines = append(log.DiskLines, raw)
	log.DiskSizes = append(log.DiskSizes, len(raw))
	log.DiskAtMS = append(log.DiskAtMS, line.AtMS)
	if s.trimStreamLogsLocked() {
		s.rewriteStreamLogFileLocked()
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.streamLogPath), 0700); err != nil {
		s.streamPersistErr = err.Error()
		return
	}
	f, err := os.OpenFile(s.streamLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		s.streamPersistErr = err.Error()
		return
	}
	_, werr := f.Write(raw)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		s.streamPersistErr = werr.Error()
		return
	}
	if cerr != nil {
		s.streamPersistErr = cerr.Error()
		return
	}
	s.streamPersistErr = ""
}

func (s *chatStore) streamRecoveryViewLocked() map[string]any {
	out := map[string]any{}
	if s.streamRecovered {
		out["recovered"] = true
		if s.streamRecoveredFile != "" {
			out["recovered_file"] = s.streamRecoveredFile
		}
		if s.streamRecoveredReason != "" {
			out["recovered_reason"] = s.streamRecoveredReason
		}
		if s.streamRecoveredBackupError != "" {
			out["recovered_backup_error"] = s.streamRecoveredBackupError
		}
	}
	return out
}
