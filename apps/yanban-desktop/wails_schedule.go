package main

// 定时任务：CRUD + 到期计算，真落盘（原子写），重启保持。
// 规则：daily（每天 HH:mm）、weekly（每周指定星期 HH:mm）、interval（每 N 分钟）。
import (
	"crypto/rand"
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
	"unicode/utf8"
)

type scheduledTask struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prompt    string `json:"prompt"`
	Kind      string `json:"kind"` // daily | weekly | interval
	TimeOfDay string `json:"time_of_day,omitempty"` // HH:mm，daily/weekly 用
	Weekday   int    `json:"weekday,omitempty"`     // 0=周日..6=周六，weekly 用
	EveryMin  int    `json:"every_minutes,omitempty"`
	Enabled   bool   `json:"enabled"`
	Created   int64  `json:"created_at_ms"`
	Updated   int64  `json:"updated_at_ms"`
	LastRun   int64  `json:"last_run_at_ms,omitempty"`
	NextRun   int64  `json:"next_run_at_ms,omitempty"`
}
type scheduleStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}
type scheduleRequest struct {
	Action    string `json:"action"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prompt    string `json:"prompt"`
	Kind      string `json:"kind"`
	TimeOfDay string `json:"time_of_day"`
	Weekday   int    `json:"weekday"`
	EveryMin  int    `json:"every_minutes"`
	Enabled   *bool  `json:"enabled"`
}

func scheduleValid(t scheduledTask) bool {
	if strings.TrimSpace(t.Name) != t.Name || t.Name == "" || utf8.RuneCountInString(t.Name) > 80 ||
		strings.IndexFunc(t.Name, unicode.IsControl) >= 0 || len(t.Prompt) == 0 || len(t.Prompt) > 64*1024 {
		return false
	}
	switch t.Kind {
	case "daily":
		_, e := time.Parse("15:04", t.TimeOfDay)
		return e == nil
	case "weekly":
		_, e := time.Parse("15:04", t.TimeOfDay)
		return e == nil && t.Weekday >= 0 && t.Weekday <= 6
	case "interval":
		return t.EveryMin >= 1 && t.EveryMin <= 7*24*60
	}
	return false
}

// nextRunAfter 计算严格晚于 after 的下一次触发时间（本地时区）。
func nextRunAfter(t scheduledTask, after time.Time) time.Time {
	if !t.Enabled {
		return time.Time{}
	}
	switch t.Kind {
	case "interval":
		base := after
		if t.LastRun > 0 {
			base = time.UnixMilli(t.LastRun)
			if !base.After(after) {
				// 已过期：从 after 起算一个间隔，避免连环补跑
				return after.Add(time.Duration(t.EveryMin) * time.Minute)
			}
		}
		return base.Add(time.Duration(t.EveryMin) * time.Minute)
	case "daily", "weekly":
		hm, _ := time.Parse("15:04", t.TimeOfDay)
		for d := 0; d <= 7; d++ {
			day := after.AddDate(0, 0, d)
			if t.Kind == "weekly" && int(day.Weekday()) != t.Weekday {
				continue
			}
			cand := time.Date(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), 0, 0, after.Location())
			if cand.After(after) {
				return cand
			}
		}
	}
	return time.Time{}
}

func (s *scheduleStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
func (s *scheduleStore) read() ([]scheduledTask, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []scheduledTask{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 8*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []scheduledTask
	bad := errors.New("invalid schedule database")
	if len(data) > 8*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 200 {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, v := range all {
		if len(v.ID) != 32 || ids[v.ID] || !scheduleValid(v) {
			return nil, bad
		}
		if _, err := hex.DecodeString(v.ID); err != nil {
			return nil, bad
		}
		ids[v.ID] = true
	}
	return all, nil
}
func (s *scheduleStore) write(all []scheduledTask) error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".schedule-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(all); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}
func (s *scheduleStore) decorate(all []scheduledTask) []scheduledTask {
	now := s.clock()
	out := make([]scheduledTask, len(all))
	copy(out, all)
	for i := range out {
		if n := nextRunAfter(out[i], now); !n.IsZero() {
			out[i].NextRun = n.UnixMilli()
		} else {
			out[i].NextRun = 0
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out
}
func (s *scheduleStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/scheduled-tasks" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q scheduleRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
		if e != nil {
			http.Error(w, "schedule storage unavailable", 500)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		now := s.clock()
		switch q.Action {
		case "list":
			emit(s.decorate(all))
			return
		case "due":
			// 返回已到期（next<=now 且启用、且本周期未跑过）的任务，供调度器执行后 mark-run
			var due []scheduledTask
			for _, t := range all {
				if !t.Enabled {
					continue
				}
				anchor := now.Add(-time.Duration(0))
				// 用 LastRun 之后第一次触发判断是否已到点
				probe := t
				var next time.Time
				if t.Kind == "interval" {
					if t.LastRun == 0 {
						next = time.UnixMilli(t.Created).Add(time.Duration(t.EveryMin) * time.Minute)
					} else {
						next = time.UnixMilli(t.LastRun).Add(time.Duration(t.EveryMin) * time.Minute)
					}
				} else {
					from := time.UnixMilli(t.Created)
					if t.LastRun > 0 {
						from = time.UnixMilli(t.LastRun)
					}
					probe.Enabled = true
					next = nextRunAfter(probe, from)
				}
				_ = anchor
				if !next.IsZero() && !next.After(now) {
					t.NextRun = next.UnixMilli()
					due = append(due, t)
				}
			}
			if due == nil {
				due = []scheduledTask{}
			}
			emit(due)
			return
		}
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		switch q.Action {
		case "create", "update":
			enabled := true
			if q.Enabled != nil {
				enabled = *q.Enabled
			}
			v := scheduledTask{Name: strings.TrimSpace(q.Name), Prompt: q.Prompt, Kind: q.Kind,
				TimeOfDay: q.TimeOfDay, Weekday: q.Weekday, EveryMin: q.EveryMin, Enabled: enabled,
				Updated: now.UnixMilli(), Created: now.UnixMilli()}
			if !scheduleValid(v) {
				http.Error(w, "invalid schedule fields", 400)
				return
			}
			if q.Action == "create" {
				if len(all) >= 200 {
					http.Error(w, "schedule limit reached", 409)
					return
				}
				var id [16]byte
				if _, e = rand.Read(id[:]); e != nil {
					http.Error(w, "cannot assign schedule id", 500)
					return
				}
				v.ID = hex.EncodeToString(id[:])
				all = append(all, v)
			} else {
				if idx < 0 {
					http.Error(w, "scheduled task not found", 404)
					return
				}
				v.ID, v.Created, v.LastRun = all[idx].ID, all[idx].Created, all[idx].LastRun
				all[idx] = v
			}
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]any{"task": s.decorate([]scheduledTask{v})[0]})
		case "delete":
			if idx < 0 {
				http.Error(w, "scheduled task not found", 404)
				return
			}
			all = append(all[:idx], all[idx+1:]...)
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]bool{"ok": true})
		case "mark-run":
			if idx < 0 {
				http.Error(w, "scheduled task not found", 404)
				return
			}
			all[idx].LastRun = now.UnixMilli()
			all[idx].Updated = now.UnixMilli()
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]any{"task": s.decorate([]scheduledTask{all[idx]})[0]})
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
