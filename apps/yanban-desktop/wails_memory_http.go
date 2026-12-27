package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// Desktop memory API. Reads and writes the same sharedMemory file the paired
// assistants use through collab_memory_read / collab_memory_write, so memory
// persists across chat sessions and restarts and is shared both ways.
type memoryView struct {
	ID         int    `json:"id"`
	Seq        uint64 `json:"seq"`
	Text       string `json:"text"`
	Content    string `json:"content"`
	From       string `json:"from"`
	At         string `json:"at"`
	SyncStatus string `json:"sync_status"`
}

func memoryViews(all []memoryEntry) []memoryView {
	out := make([]memoryView, 0, len(all))
	for _, entry := range all {
		ss := entry.SyncStatus
		if ss == "" {
			ss = "local_only"
		}
		out = append(out, memoryView{ID: entry.ID, Seq: memoryEntrySeq(entry), Text: entry.Text, Content: entry.Text,
			From: entry.From, At: entry.At.UTC().Format("2006-01-02T15:04:05Z"), SyncStatus: ss})
	}
	return out
}

func memoryHTTPFail(w http.ResponseWriter, status int, code, msg string, info memorySyncInfo) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false, "error_code": code, "error": msg,
		"sync": map[string]any{
			"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
			"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
			"last_error": info.LastError, "error_code": info.ErrorCode,
		},
	})
}

func memoryMiddleware(mem *sharedMemory) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/migration/memory" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", 403)
				return
			}
			if mem == nil {
				http.Error(w, "memory storage unavailable", 500)
				return
			}
			if r.Method == "GET" {
				all, e := mem.list()
				if e != nil {
					http.Error(w, "memory storage unavailable", 500)
					return
				}
				emitChat(w, map[string]any{"memories": memoryViews(all), "count": len(all),
					"sync": mem.syncStatusMap(), "sync_status": mem.syncStatus().State})
				return
			}
			if r.Method != "POST" {
				w.Header().Set("Allow", "GET, POST")
				http.Error(w, "method not allowed", 405)
				return
			}
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			var q struct {
				Action  string        `json:"action"`
				ID      int           `json:"id"`
				Text    string        `json:"text"`
				Content string        `json:"content"`
				From    string        `json:"from"`
				Source  string        `json:"source"`
				Lines   []string      `json:"lines"`
				Items   []string      `json:"items"`
				Entries []memoryEntry `json:"entries"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024))
			if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
			text := q.Text
			if text == "" {
				text = q.Content
			}
			from := q.From
			if from == "" {
				from = q.Source
			}
			if from == "" {
				from = "desktop"
			}
			switch q.Action {
			case "list":
				all, e := mem.list()
				if e != nil {
					http.Error(w, "memory storage unavailable", 500)
					return
				}
				emitChat(w, map[string]any{"memories": memoryViews(all), "count": len(all),
					"sync": mem.syncStatusMap(), "sync_status": mem.syncStatus().State})
			case "status":
				all, e := mem.list()
				if e != nil {
					http.Error(w, "memory storage unavailable", 500)
					return
				}
				info := mem.syncStatus()
				emitChat(w, map[string]any{"ok": true, "memories": memoryViews(all), "count": len(all),
					"sync": map[string]any{
						"state": info.State, "cloud_connected": info.CloudConnected, "pending": info.Pending,
						"last_attempt_at_ms": info.LastAttemptAt, "last_success_at_ms": info.LastSuccessAt,
						"last_error": info.LastError, "error_code": info.ErrorCode,
					}, "sync_status": info.State})
			case "sync":
				info, e := mem.syncNow()
				if e != nil {
					code := "sync_failed"
					status := http.StatusBadGateway
					switch {
					case errors.Is(e, errMemoryCloudUnavailable):
						code, status = "cloud_unavailable", http.StatusServiceUnavailable
					case errors.Is(e, errPrivacyRedactionFailed):
						code, status = "privacy_redaction_failed", http.StatusBadRequest
					}
					memoryHTTPFail(w, status, code, e.Error(), info)
					return
				}
				all, _ := mem.list()
				emitChat(w, map[string]any{"ok": true, "sync": mem.syncStatusMap(), "sync_status": info.State,
					"memories": memoryViews(all), "count": len(all)})
			case "sync_apply", "apply_sync", "merge":
				added, dup, e := mem.applySynced(q.Entries)
				if e != nil {
					code := "memory_conflict"
					status := http.StatusConflict
					reason := ""
					switch {
					case errors.Is(e, errMemorySeqConflict):
						code, reason = "seq_conflict", "seq_conflict"
					case errors.Is(e, errMemoryConflict):
						code, reason = "memory_conflict", "id_conflict"
					case errors.Is(e, errPrivacyRedactionFailed):
						code, status, reason = "privacy_redaction_failed", http.StatusBadRequest, "privacy_redaction_failed"
					default:
						status = http.StatusBadRequest
					}
					body := map[string]any{"ok": false, "conflict": status == http.StatusConflict,
						"error_code": code, "reason": reason, "error": e.Error()}
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(body)
					return
				}
				all, _ := mem.list()
				emitChat(w, map[string]any{"ok": true, "added": added, "duplicated": dup,
					"memories": memoryViews(all), "count": len(all), "sync": mem.syncStatusMap(),
					"sync_status": mem.syncStatus().State})
			case "write", "add", "create":
				entry, duplicate, e := mem.write(from, text)
				if e != nil {
					if errors.Is(e, errPrivacyRedactionFailed) {
						http.Error(w, e.Error(), 400)
					} else {
						http.Error(w, e.Error(), 400)
					}
					return
				}
				all, _ := mem.list()
				emitChat(w, map[string]any{"ok": true, "duplicate": duplicate, "memory": memoryViews([]memoryEntry{entry})[0], "count": len(all),
					"sync": mem.syncStatusMap(), "sync_status": mem.syncStatus().State})
			case "update":
				entry, e := mem.update(q.ID, text, from)
				if e != nil {
					if strings.Contains(e.Error(), "not found") {
						http.Error(w, e.Error(), 404)
					} else {
						http.Error(w, e.Error(), 400)
					}
					return
				}
				emitChat(w, map[string]any{"ok": true, "memory": memoryViews([]memoryEntry{entry})[0]})
			case "delete":
				if e := mem.remove(q.ID); e != nil {
					status := 400
					if strings.Contains(e.Error(), "not found") {
						status = 404
					}
					http.Error(w, e.Error(), status)
					return
				}
				emitChat(w, map[string]any{"ok": true})
			case "import":
				lines := append(append([]string{}, q.Lines...), q.Items...)
				if len(lines) == 0 && text != "" {
					lines = strings.Split(text, "\n")
				}
				if len(lines) == 0 {
					http.Error(w, "no memory lines to import", 400)
					return
				}
				added, skipped, all, e := mem.importLines(from, lines)
				if e != nil {
					http.Error(w, "memory storage unavailable", 500)
					return
				}
				emitChat(w, map[string]any{"ok": true, "added": added, "skipped": skipped, "memories": memoryViews(all), "count": len(all)})
			default:
				http.Error(w, "unknown action", 400)
			}
		})
	}
}

// memoryPromptBlock builds the optional system message that carries the
// shared memory into a model call so facts persist across chat sessions.
func memoryPromptBlock(mem *sharedMemory) string {
	if mem == nil {
		return ""
	}
	all, e := mem.list()
	if e != nil || len(all) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("以下是主人长期保存的共享记忆，回答时请遵循；不要逐条复述：\n")
	for i, entry := range all {
		if i >= 80 {
			break
		}
		b.WriteString("- ")
		b.WriteString(entry.Text)
		b.WriteByte('\n')
	}
	if b.Len() > 8000 {
		return ""
	}
	return strings.TrimSpace(b.String())
}
