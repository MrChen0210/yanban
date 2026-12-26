package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// This store accepts only already-authenticated identities from its caller.
// It is not a transport and does not grant permission to modify a repository.
type roomActor struct {
	ID    string
	Owner bool
}
type roomTask struct {
	ID          string
	Title       string
	Files       []string
	Worker      string
	Reviewer    string
	State       string
	Revision    string
	Criteria    string
	WorkerProof string
	ReviewNote  string
	Updated     time.Time
}
type roomOperation struct {
	Action      string
	OperationID string
	TaskID      string
	Worker      string
	Reviewer    string
	Title       string
	Files       []string
	Revision    string
	Note        string
}
type roomReceipt struct {
	Request roomOperation
	Result  roomTask
}
type roomState struct {
	Tasks    map[string]roomTask
	Receipts map[string]roomReceipt
}
type roomLedger struct {
	path string
	mu   sync.Mutex
}

var roomID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)
var roomRevision = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
var roomPathPart = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

func normalizedRoomPath(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\\", "/")
	if len(raw) > 500 {
		return "", errors.New("scope too long")
	}
	for _, part := range strings.Split(raw, "/") {
		if !roomPathPart.MatchString(part) || part == "." || part == ".." || strings.HasSuffix(part, ".") {
			return "", errors.New("scope requires explicit repository-relative paths")
		}
	}
	return strings.ToLower(raw), nil
}
func roomPathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
func (l *roomLedger) load() (roomState, error) {
	empty := roomState{map[string]roomTask{}, map[string]roomReceipt{}}
	f, e := os.Open(l.path)
	if errors.Is(e, os.ErrNotExist) {
		return empty, nil
	}
	if e != nil {
		return empty, e
	}
	defer f.Close()
	const capBytes = 8 << 20
	b, e := io.ReadAll(io.LimitReader(f, capBytes+1))
	var state roomState
	if e != nil || len(b) > capBytes || json.Unmarshal(b, &state) != nil || state.Tasks == nil || state.Receipts == nil {
		return empty, errors.New("collaboration state unavailable")
	}
	return state, nil
}
func (l *roomLedger) save(state roomState) error {
	b, e := json.Marshal(state)
	if e != nil {
		return e
	}
	if len(b) > 8<<20 {
		return errors.New("collaboration state full")
	}
	dir := filepath.Dir(l.path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".collab-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), l.path)
}
func (l *roomLedger) apply(actor roomActor, op roomOperation) (roomTask, error) {
	invalid := errors.New("invalid collaboration request")
	if !roomID.MatchString(actor.ID) || !roomID.MatchString(op.OperationID) || !roomID.MatchString(op.TaskID) ||
		len(op.Note) > 4000 || len(op.Title) > 320 || len(op.Files) > 20 {
		return roomTask{}, invalid
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s, e := l.load()
	if e != nil {
		return roomTask{}, e
	}
	k := actor.ID + ":" + op.OperationID
	if old, exists := s.Receipts[k]; exists {
		a, _ := json.Marshal(old.Request)
		b, _ := json.Marshal(op)
		if string(a) != string(b) {
			return roomTask{}, errors.New("operation ID already used")
		}
		return old.Result, nil
	}
	if len(s.Receipts) >= 2000 {
		return roomTask{}, errors.New("collaboration history rolls over only after export")
	}
	t, exists := s.Tasks[op.TaskID]
	denied := errors.New("action not allowed in this task state")
	switch op.Action {
	case "assign":
		if !actor.Owner || exists || len(s.Tasks) >= 120 || len(op.Files) == 0 || strings.TrimSpace(op.Title) == "" ||
			!roomID.MatchString(op.Worker) || !roomID.MatchString(op.Reviewer) || op.Worker == op.Reviewer ||
			op.Worker == actor.ID || op.Reviewer == actor.ID {
			return roomTask{}, denied
		}
		files := []string{}
		seen := map[string]bool{}
		for _, raw := range op.Files {
			p, e := normalizedRoomPath(raw)
			if e != nil {
				return roomTask{}, e
			}
			if !seen[p] {
				files = append(files, p)
				seen[p] = true
			}
		}
		t = roomTask{ID: op.TaskID, Title: strings.TrimSpace(op.Title), Files: files, Criteria: strings.TrimSpace(op.Note), Worker: op.Worker, Reviewer: op.Reviewer, State: "queued"}
	case "claim":
		if !exists || actor.Owner || actor.ID != t.Worker || t.State != "queued" {
			return roomTask{}, denied
		}
		for _, other := range s.Tasks {
			if other.ID == t.ID || (other.State != "editing" && other.State != "review" && other.State != "changes_requested") {
				continue
			}
			for _, a := range t.Files {
				for _, b := range other.Files {
					if roomPathsOverlap(a, b) {
						return roomTask{}, errors.New("workspace scope is busy")
					}
				}
			}
		}
		t.State = "editing"
	case "handoff":
		if !exists || actor.Owner || actor.ID != t.Worker || (t.State != "editing" && t.State != "changes_requested") ||
			!roomRevision.MatchString(op.Revision) || strings.TrimSpace(op.Note) == "" || op.Revision == t.Revision {
			return roomTask{}, denied
		}
		t.State = "review"
		t.Revision = op.Revision
		t.WorkerProof = op.Note
		t.ReviewNote = ""
	case "reject", "approve":
		if !exists || actor.Owner || actor.ID != t.Reviewer || t.State != "review" || op.Revision != t.Revision ||
			strings.TrimSpace(op.Note) == "" {
			return roomTask{}, denied
		}
		t.ReviewNote = op.Note
		if op.Action == "reject" {
			t.State = "changes_requested"
		} else {
			t.State = "approved"
		}
	case "cancel":
		if !exists || !actor.Owner || t.State == "cancelled" || t.State == "approved" {
			return roomTask{}, denied
		}
		t.State = "cancelled"
	default:
		return roomTask{}, invalid
	}
	t.Updated = time.Now().UTC()
	s.Tasks[t.ID] = t
	s.Receipts[k] = roomReceipt{op, t}
	if e = l.save(s); e != nil {
		return roomTask{}, e
	}
	return t, nil
}
