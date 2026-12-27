package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type project struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Created      int64  `json:"created_at_ms"`
	Updated      int64  `json:"updated_at_ms"`
	TaskCount    int    `json:"task_count"`
}
type projects struct {
	bots *projectBots
	path string
	mu   sync.Mutex
}
type projectRequest struct {
	botRequest
	Action       string `json:"action"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
}

func projectNameValid(s string) bool {
	return strings.TrimSpace(s) == s && s != "" && utf8.RuneCountInString(s) <= 80 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func projectTextValid(d, i string) bool {
	return utf8.RuneCountInString(d) <= 1024 && len(i) <= 256*1024
}
func (p *projects) read() ([]project, error) {
	f, e := os.Open(p.path)
	if errors.Is(e, os.ErrNotExist) {
		return []project{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 32*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []project
	bad := errors.New("invalid project database")
	if len(data) > 32*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 100 {
		return nil, bad
	}
	ids := map[string]bool{}
	for n, v := range all {
		_, err := hex.DecodeString(v.ID)
		if len(v.ID) != 32 || err != nil || ids[v.ID] || !projectNameValid(v.Name) || !projectTextValid(v.Description, v.Instructions) {
			return nil, bad
		}
		for _, other := range all[:n] {
			if strings.EqualFold(other.Name, v.Name) {
				return nil, bad
			}
		}
		ids[v.ID] = true
	}
	return all, nil
}
func (p *projects) write(all []project) error {
	raw, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if len(raw) > 32*1024*1024 {
		return errors.New("project database too large")
	}
	return durableAtomicWrite(p.path, raw, 0600)
}
func (p *projects) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/projects" {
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
		var q projectRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			writeJSONError(w, 400, "invalid_request", "请求字段不合法")
			return
		}
		if strings.HasPrefix(q.Action, "bot_") {
			if p.bots == nil {
				writeJSONError(w, 503, "bots_unavailable", "项目助理未接入")
				return
			}
			if q.ID == "" {
				p.bots.serve(w, r, q)
				return
			}
			p.mu.Lock()
			rows, err := p.read()
			p.mu.Unlock()
			if err != nil {
				writeJSONError(w, 500, "project_storage_error", "项目读取失败")
				return
			}
			for _, row := range rows {
				if row.ID == q.ID {
					p.bots.serve(w, r, q)
					return
				}
			}
			writeJSONError(w, 404, "project_not_found", "项目不存在")
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		all, e := p.read()
		if e != nil {
			http.Error(w, "project storage unavailable", 500)
			return
		}
		emit := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
		if q.Action == "list" {
			emit(all)
			return
		}
		if q.Action != "create" && q.Action != "update" && q.Action != "delete" {
			http.Error(w, "unknown action", 400)
			return
		}
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		if q.Action != "create" && idx < 0 {
			http.Error(w, "project not found", 404)
			return
		}
		var result any
		if q.Action == "delete" {
			all = append(all[:idx], all[idx+1:]...)
			result = map[string]bool{"ok": true}
		} else {
			q.Name = strings.TrimSpace(q.Name)
			if !projectNameValid(q.Name) || !projectTextValid(q.Description, q.Instructions) {
				http.Error(w, "invalid project fields", 400)
				return
			}
			for n, v := range all {
				if n != idx && strings.EqualFold(v.Name, q.Name) {
					http.Error(w, "a project with this name already exists", 409)
					return
				}
			}
			now := time.Now().UnixMilli()
			v := project{Name: q.Name, Description: q.Description, Instructions: q.Instructions, Updated: now, Created: now}
			if idx < 0 {
				if len(all) >= 100 {
					http.Error(w, "project limit reached", 409)
					return
				}
				var id [16]byte
				if _, e = rand.Read(id[:]); e != nil {
					http.Error(w, "cannot assign project id", 500)
					return
				}
				v.ID = hex.EncodeToString(id[:])
				all = append(all, v)
			} else {
				v.ID = all[idx].ID
				v.Created = all[idx].Created
				all[idx] = v
			}
			result = map[string]project{"project": v}
		}
		if e = p.write(all); e != nil {
			http.Error(w, "could not save projects", 500)
			return
		}
		emit(result)
	})
}
