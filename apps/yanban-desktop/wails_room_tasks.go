package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
)

type roomTaskAPI struct {
	ledger *roomLedger
	room   *roomMessages
}
type roomTaskInput struct {
	ID        string   `json:"task_id"`
	Operation string   `json:"operation_id"`
	Title     string   `json:"title"`
	Worker    string   `json:"worker"`
	Reviewer  string   `json:"reviewer"`
	Files     []string `json:"files"`
	Revision  string   `json:"revision"`
	Note      string   `json:"note"`
}

func (a roomTaskAPI) perform(actor roomActor, verb string, raw json.RawMessage) (any, error) {
	if a.ledger == nil || a.room == nil {
		return nil, errors.New("task ledger unavailable")
	}
	if _, ok := a.room.identity(actor); !ok {
		return nil, errors.New("approved actor required")
	}
	if verb == "list" {
		var empty struct{}
		if e := roomArgs(raw, &empty); e != nil {
			return nil, e
		}
		a.ledger.mu.Lock()
		defer a.ledger.mu.Unlock()
		state, e := a.ledger.load()
		if e != nil {
			return nil, e
		}
		result := make([]roomTask, 0)
		for _, row := range state.Tasks {
			if actor.Owner || actor.ID == row.Worker || actor.ID == row.Reviewer {
				result = append(result, row)
			}
		}
		sort.Slice(result, func(i, j int) bool {
			if result[i].Updated.Equal(result[j].Updated) {
				return result[i].ID < result[j].ID
			}
			return result[i].Updated.After(result[j].Updated)
		})
		if len(result) > 30 {
			result = result[:30]
		}
		return map[string]any{"tasks": result}, nil
	}
	var in roomTaskInput
	if e := roomArgs(raw, &in); e != nil {
		return nil, e
	}
	op := roomOperation{Action: verb, OperationID: in.Operation, TaskID: in.ID}
	switch verb {
	case "assign":
		if !actor.Owner || strings.TrimSpace(in.Note) == "" {
			return nil, errors.New("owner and acceptance criteria required")
		}
		for _, id := range []string{in.Worker, in.Reviewer} {
			if _, ok := a.room.identity(roomActor{ID: id}); !ok {
				return nil, errors.New("task participants must be paired")
			}
		}
		op.Title, op.Worker, op.Reviewer, op.Files, op.Note = in.Title, in.Worker, in.Reviewer, in.Files, in.Note
	case "claim", "cancel":
	case "handoff", "approve", "reject":
		op.Revision, op.Note = in.Revision, in.Note
	default:
		return nil, errors.New("unknown task operation")
	}
	return a.ledger.apply(actor, op)
}

// roomTaskActionCatalog lists the collaboration task/message/memory actions
// supported by the desktop room controller.
func roomTaskActionCatalog() []map[string]any {
	return []map[string]any{
		{"name": "collab_task_list", "params": []string{}},
		{"name": "collab_task_claim", "params": []string{"task_id", "operation_id"}},
		{"name": "collab_task_handoff", "params": []string{"task_id", "operation_id", "revision", "note"}},
		{"name": "collab_task_approve", "params": []string{"task_id", "operation_id", "revision", "note"}},
		{"name": "collab_task_reject", "params": []string{"task_id", "operation_id", "revision", "note"}},
		{"name": "collab_message_send", "params": []string{"text", "mentions", "operation_id", "result"}},
		{"name": "collab_message_list", "params": []string{"since_id", "limit"}},
		{"name": "collab_progress_update", "params": []string{"goal", "lead", "items", "bots"}},
		{"name": "collab_memory_write", "params": []string{"text"}},
		{"name": "collab_memory_read", "params": []string{}},
	}
}

func (a roomTaskAPI) invoke(actor roomActor, tool string, raw json.RawMessage) (any, bool, error) {
	switch tool {
	case "collab_status":
		v, e := a.perform(actor, "list", raw)
		return v, true, e
	case "list_actions":
		var none struct{}
		if e := roomArgs(raw, &none); e != nil {
			return nil, true, e
		}
		return map[string]any{"actions": roomTaskActionCatalog()}, true, nil
	case "action":
		var args struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
		}
		if e := roomArgs(raw, &args); e != nil {
			return nil, true, e
		}
		switch args.Action {
		case "collab_message_send", "collab_message_list":
			return nil, false, nil
		case "collab_task_list", "collab_task_claim", "collab_task_handoff", "collab_task_approve", "collab_task_reject":
			v, e := a.perform(actor, strings.TrimPrefix(args.Action, "collab_task_"), args.Params)
			return v, true, e
		default:
			if strings.HasPrefix(args.Action, "collab_") {
				return nil, true, errors.New("unsupported action: only collab_* actions are available in this desktop build")
			}
			// Non-collab actions are dispatched by the room controller's
			// ecosystem dispatcher (experts/skills/connectors/library).
			return nil, false, nil
		}
	default:
		return nil, false, nil
	}
}
func (a roomTaskAPI) desktop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/room-task" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "POST JSON required", 405)
			return
		}
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
		var args struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
		}
		if e != nil || roomArgs(b, &args) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		if args.Action != "list" && args.Action != "assign" && args.Action != "cancel" {
			http.Error(w, "unsupported owner action", 400)
			return
		}
		v, e := a.perform(roomActor{ID: a.room.owner, Owner: true}, args.Action, args.Params)
		if e != nil {
			http.Error(w, "task operation rejected", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}
