package main

// 自定义脱敏词 + 脱敏记录（数据管理页）。
// 此前 redaction_words_get/set、redaction_log_list 三个命令在 Go 版
// 没有后端，界面点了只报「尚未迁移」。这里真接：
//   - 自定义词落盘 redaction-words.json，Redact() 每次都应用（长词优先），
//     聊天/派活等所有出站脱敏共用同一份，不只是预览页好看；
//   - 脱敏记录只记类型/数量/时间，绝不记原文，落盘 redaction-log.json
//     （上限 200 条），Redact() 真命中时写入。
import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type redactWordsState struct {
	mu      sync.Mutex
	dir     string
	words   []string
	loaded  bool
	log     []redactLogEntry
	logLoad bool
	now     func() time.Time
}

type redactLogEntry struct {
	KindLabel string `json:"kind_label"`
	Count     int    `json:"count"`
	AtMS      int64  `json:"at_ms"`
}

var redactWords = &redactWordsState{}

// initRedactWords 由主程序装配数据目录；未装配（测试）时只走内存。
func initRedactWords(dir string) {
	redactWords.mu.Lock()
	defer redactWords.mu.Unlock()
	redactWords.dir = dir
	redactWords.loaded = false
	redactWords.logLoad = false
}

func (s *redactWordsState) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *redactWordsState) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.dir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "redaction-words.json"))
	if err != nil {
		return
	}
	var words []string
	if json.Unmarshal(data, &words) == nil {
		s.words = sanitizeRedactWords(words)
	}
}

func sanitizeRedactWords(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, w := range in {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] || utf8.RuneCountInString(w) > 64 || strings.ContainsAny(w, "[]\n\r\t") {
			continue
		}
		seen[w] = true
		out = append(out, w)
		if len(out) >= 500 {
			break
		}
	}
	// 长词优先，避免短词先把长词的一部分替换掉。
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func (s *redactWordsState) get() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return append([]string{}, s.words...)
}

func (s *redactWordsState) set(words []string) ([]string, error) {
	clean := sanitizeRedactWords(words)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if s.dir != "" {
		if err := os.MkdirAll(s.dir, 0700); err != nil {
			return nil, err
		}
		if err := durableWriteJSON(filepath.Join(s.dir, "redaction-words.json"), clean, 0600); err != nil {
			return nil, err
		}
	}
	s.words = clean
	return append([]string{}, clean...), nil
}

// applyCustomWords 把自定义词替换为 [自定义词_N] 占位符，复用调用方的
// placeholder 分配，保证同一原值同一占位、Restore 可还原。
func applyCustomWords(masked string, placeholder func(label, value string) string) string {
	for _, word := range redactWords.get() {
		if word == "" || !strings.Contains(masked, word) {
			continue
		}
		masked = strings.ReplaceAll(masked, word, placeholder("自定义词", word))
	}
	return masked
}

func customWordRemaining(masked string) bool {
	for _, word := range redactWords.get() {
		if word != "" && strings.Contains(masked, word) {
			return true
		}
	}
	return false
}

func (s *redactWordsState) loadLogLocked() {
	if s.logLoad {
		return
	}
	s.logLoad = true
	if s.dir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "redaction-log.json"))
	if err != nil {
		return
	}
	var entries []redactLogEntry
	if json.Unmarshal(data, &entries) == nil {
		s.log = entries
	}
}

// recordRedaction 在 Redact() 真命中时记一条（按类型聚合），不记原文。
func recordRedaction(mapping map[string]string) {
	if len(mapping) == 0 {
		return
	}
	counts := map[string]int{}
	for placeholder := range mapping {
		label := strings.Trim(placeholder, "[]")
		if i := strings.LastIndex(label, "_"); i > 0 {
			label = label[:i]
		}
		counts[label]++
	}
	redactWords.mu.Lock()
	defer redactWords.mu.Unlock()
	redactWords.loadLogLocked()
	now := redactWords.clock().UnixMilli()
	labels := make([]string, 0, len(counts))
	for label := range counts {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		redactWords.log = append(redactWords.log, redactLogEntry{KindLabel: label, Count: counts[label], AtMS: now})
	}
	if len(redactWords.log) > 200 {
		redactWords.log = redactWords.log[len(redactWords.log)-200:]
	}
	if redactWords.dir != "" {
		_ = os.MkdirAll(redactWords.dir, 0700)
		_ = durableWriteJSON(filepath.Join(redactWords.dir, "redaction-log.json"), redactWords.log, 0600)
	}
}

func redactionLogList(limit int) []redactLogEntry {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	redactWords.mu.Lock()
	defer redactWords.mu.Unlock()
	redactWords.loadLogLocked()
	out := []redactLogEntry{}
	for i := len(redactWords.log) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, redactWords.log[i])
	}
	return out
}

var errRedactWordsInvalid = errors.New("自定义脱敏词不合法（每词 1–64 字，不能含方括号）")
