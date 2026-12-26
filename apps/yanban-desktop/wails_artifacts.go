package main

// 产物库：来自对话的产物，真落盘。支持搜索、收藏、版本、回收站（30 天自动清理）。
// 不提供新建空白产物入口（主人定版：产物来自以前对话）；create 仅供对话生成时内部写入。
import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type artifactVersion struct {
	Content string `json:"content"`
	Created int64  `json:"created_at_ms"`
}
type artifact struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Kind         string            `json:"kind"` // markdown|html|code|text|csv|json
	Conversation string            `json:"conversation_id,omitempty"`
	Favorite     bool              `json:"favorite"`
	Created      int64             `json:"created_at_ms"`
	Updated      int64             `json:"updated_at_ms"`
	DeletedAt    int64             `json:"deleted_at_ms,omitempty"`
	Versions     []artifactVersion `json:"versions"`
}
type artifactStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}
type artifactRequest struct {
	Action       string `json:"action"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	Kind         string `json:"kind"`
	Content      string `json:"content"`
	Conversation string `json:"conversation_id"`
	Query        string `json:"query"`
	FavoriteOnly bool   `json:"favorite_only"`
	Trash        bool   `json:"trash"`
}

var artifactKinds = map[string]bool{"markdown": true, "html": true, "code": true, "text": true, "csv": true, "json": true}

func artifactValid(a artifact) bool {
	if strings.TrimSpace(a.Title) != a.Title || a.Title == "" || utf8.RuneCountInString(a.Title) > 120 ||
		strings.IndexFunc(a.Title, unicode.IsControl) >= 0 || !artifactKinds[a.Kind] ||
		len(a.Versions) == 0 || len(a.Versions) > 100 {
		return false
	}
	for _, v := range a.Versions {
		if len(v.Content) > 4*1024*1024 {
			return false
		}
	}
	return true
}
func (s *artifactStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
func (s *artifactStore) read() ([]artifact, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []artifact{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 64*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []artifact
	bad := errors.New("invalid artifact database")
	if len(data) > 64*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 2000 {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, v := range all {
		if len(v.ID) != 32 || ids[v.ID] || !artifactValid(v) {
			return nil, bad
		}
		if _, err := hex.DecodeString(v.ID); err != nil {
			return nil, bad
		}
		ids[v.ID] = true
	}
	return all, nil
}
func (s *artifactStore) write(all []artifact) error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".artifacts-*")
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

// purgeTrash 删除回收站中超过 30 天的产物，返回是否发生了变更。
func (s *artifactStore) purgeTrash(all []artifact) ([]artifact, bool) {
	cutoff := s.clock().Add(-30 * 24 * time.Hour).UnixMilli()
	out := all[:0]
	changed := false
	for _, a := range all {
		if a.DeletedAt > 0 && a.DeletedAt < cutoff {
			changed = true
			continue
		}
		out = append(out, a)
	}
	return out, changed
}
func (s *artifactStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/artifacts" {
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
		var q artifactRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
		if e != nil {
			http.Error(w, "artifact storage unavailable", 500)
			return
		}
		if purged, changed := s.purgeTrash(all); changed {
			all = purged
			_ = s.write(all)
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		now := s.clock().UnixMilli()
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		save := func() bool {
			if e = s.write(all); e != nil {
				http.Error(w, "could not save artifacts", 500)
				return false
			}
			return true
		}
		switch q.Action {
		case "list":
			query := strings.ToLower(strings.TrimSpace(q.Query))
			out := []artifact{}
			for _, a := range all {
				if q.Trash != (a.DeletedAt > 0) {
					continue
				}
				if q.FavoriteOnly && !a.Favorite {
					continue
				}
				if query != "" {
					hay := strings.ToLower(a.Title + "\n" + a.Versions[len(a.Versions)-1].Content)
					if !strings.Contains(hay, query) {
						continue
					}
				}
				out = append(out, a)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
			emit(out)
		case "create":
			a := artifact{Title: strings.TrimSpace(q.Title), Kind: q.Kind, Conversation: q.Conversation,
				Created: now, Updated: now, Versions: []artifactVersion{{Content: q.Content, Created: now}}}
			if !artifactValid(a) {
				http.Error(w, "invalid artifact fields", 400)
				return
			}
			if len(all) >= 2000 {
				http.Error(w, "artifact limit reached", 409)
				return
			}
			var id [16]byte
			if _, e = rand.Read(id[:]); e != nil {
				http.Error(w, "cannot assign artifact id", 500)
				return
			}
			a.ID = hex.EncodeToString(id[:])
			all = append(all, a)
			if save() {
				emit(map[string]any{"artifact": a})
			}
		case "add-version":
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			if len(q.Content) > 4*1024*1024 || len(all[idx].Versions) >= 100 {
				http.Error(w, "invalid artifact version", 400)
				return
			}
			all[idx].Versions = append(all[idx].Versions, artifactVersion{Content: q.Content, Created: now})
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": all[idx]})
			}
		case "favorite":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			all[idx].Favorite = !all[idx].Favorite
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": all[idx]})
			}
		case "delete": // 进回收站
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			all[idx].DeletedAt = now
			all[idx].Updated = now
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "restore":
			if idx < 0 || all[idx].DeletedAt == 0 {
				http.Error(w, "artifact not in trash", 404)
				return
			}
			all[idx].DeletedAt = 0
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": all[idx]})
			}
		case "purge": // 回收站内彻底删除
			if idx < 0 || all[idx].DeletedAt == 0 {
				http.Error(w, "artifact not in trash", 404)
				return
			}
			all = append(all[:idx], all[idx+1:]...)
			if save() {
				emit(map[string]bool{"ok": true})
			}
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}
