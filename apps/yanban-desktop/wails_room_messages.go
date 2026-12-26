package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// roomProcess is the structured work trace an assistant may attach to a
// reply (or send on its own while working): commands run, files changed
// and a short thinking summary. The UI renders it collapsed under the
// bubble; it is data supplied by the assistant, never scraped from text.
type roomProcess struct {
	Commands []string `json:"commands,omitempty"`
	Files    []string `json:"files,omitempty"`
	Summary  string   `json:"summary,omitempty"`
}

// roomMessage is one entry in the collaboration room. To is the legacy
// private/directed channel (only sender, recipient and owner can see it).
// Recipients is the group wake list: the message is visible to the whole
// room, but only listed members are woken to act on it. Pending holds the
// not-yet-woken tail of a sequential dispatch. Kind is "" for chat, or
// pass/process/system/wake/edit/stop for structured events. All fields
// beyond the original six are additive so old history files load as-is.
type roomMessage struct {
	Seq        uint64       `json:"seq"`
	Sender     string       `json:"sender"`
	Name       string       `json:"name"`
	To         string       `json:"to,omitempty"`
	Text       string       `json:"text"`
	Created    time.Time    `json:"created"`
	Operation  string       `json:"-"`
	Recipients []string     `json:"recipients,omitempty"`
	Pending    []string     `json:"pending,omitempty"`
	Mentions   []string     `json:"mentions,omitempty"`
	Mode       string       `json:"mode,omitempty"`
	ReplyTo    uint64       `json:"reply_to,omitempty"`
	RefSeq     uint64       `json:"ref_seq,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Hidden     bool         `json:"hidden,omitempty"`
	Edited     bool         `json:"edited,omitempty"`
	MergedInto uint64       `json:"merged_into,omitempty"`
	RelayRound int          `json:"relay_round,omitempty"`
	Process    *roomProcess `json:"process,omitempty"`
}
type roomStoredMessage struct {
	Message   roomMessage
	Operation string
}
type roomMessages struct {
	path  string
	mu    sync.Mutex
	owner string
	// Only the verified pairing registry may supply assistant IDs and labels.
	member    func(string) (string, bool)
	memberIDs func() []string
	// gate is the owner's stop/pause switch; single-stop and stop-all in
	// the collaboration window drive it so a stopped member's tool calls
	// (including commands it would run through the room) are frozen.
	gate *roomGate
	// now and boot are seams for tests: boot identifies this process run
	// so turns left working by a previous run read as interrupted.
	now  func() time.Time
	boot string
}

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
	dir := filepath.Dir(r.path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".room-*")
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
	return os.Rename(f.Name(), r.path)
}

// send is the legacy directed/broadcast path, kept for existing callers:
// owner with no recipient broadcasts to (wakes) everyone, an assistant
// with a recipient posts privately, without one posts to the group.
// New collaboration-window sends go through sendRich.
func (r *roomMessages) send(actor roomActor, operation, to, body string) (roomMessage, error) {
	return r.sendRich(actor, roomSendInput{Operation: operation, To: to, Text: body, Legacy: true})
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
		// Hidden [PASS] entries are visible only to their sender (the
		// owner UI filters them out of the stream entirely); legacy
		// private messages stay directional; everything else is group.
		visible := m.Sender == actor.ID ||
			(!m.Hidden && (actor.Owner || m.To == "" || m.To == actor.ID))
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

// The owner endpoint is only mounted on the Wails private asset handler.
// A remote transport must instead provide its own verified pairing identity.
// Actions: list/send/edit/state/set_settings/stop/stop_all/resume/
// resume_all/continue/retry. Scheduling rules live in wails_collab_p0.go.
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
			Action     string         `json:"action"`
			Operation  string         `json:"operation"`
			Text       string         `json:"text"`
			To         string         `json:"to"`
			After      uint64         `json:"after"`
			Mentions   []string       `json:"mentions"`
			MentionAll bool           `json:"mention_all"`
			Mode       string         `json:"mode"`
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
		fail := func(e error) {
			// Scheduling errors are owner-facing Chinese already; surface
			// them instead of a bare 409 so the UI can show the reason.
			http.Error(w, e.Error(), 409)
		}
		switch in.Action {
		case "list":
			x, e := r.page(actor, in.After)
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, x)
		case "send":
			mentions := in.Mentions
			if name := strings.TrimSpace(in.To); name != "" && len(mentions) == 0 {
				mentions = []string{name} // legacy @点名传助理名
			}
			x, e := r.sendRich(actor, roomSendInput{
				Operation: in.Operation, Text: in.Text, Mentions: mentions,
				MentionAll: in.MentionAll, Mode: in.Mode, ReplyTo: in.ReplyTo,
			})
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, x)
		case "edit":
			x, e := r.editMessage(actor, in.Seq, in.Text, in.Mentions, in.MentionAll)
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, x)
		case "state":
			x, e := r.stateView()
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, x)
		case "set_settings":
			x, e := r.setSettings(actor, in.Settings)
			if e != nil {
				fail(e)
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
				fail(e)
				return
			}
			x, e := r.stateView()
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, x)
		default:
			http.Error(w, "unknown room action", 400)
		}
	})
}
