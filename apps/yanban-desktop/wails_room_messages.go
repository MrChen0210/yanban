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

type roomMessage struct {
	Seq       uint64    `json:"seq"`
	Sender    string    `json:"sender"`
	Name      string    `json:"name"`
	To        string    `json:"to,omitempty"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created"`
	Operation string    `json:"-"`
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
func (r *roomMessages) send(actor roomActor, operation, to, body string) (roomMessage, error) {
	name, ok := r.identity(actor)
	body = strings.TrimSpace(body)
	if !ok || !roomID.MatchString(operation) || body == "" || len(body) > 100000 || !utf8.ValidString(body) {
		return roomMessage{}, errors.New("invalid message or sender")
	}
	if to != "" && to != r.owner {
		if _, yes := r.identity(roomActor{ID: to}); !yes {
			return roomMessage{}, errors.New("unknown room recipient")
		}
	}
	if to == actor.ID {
		return roomMessage{}, errors.New("cannot address yourself")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, e := r.load()
	if e != nil {
		return roomMessage{}, e
	}
	for _, v := range all {
		if v.Message.Sender == actor.ID && v.Operation == operation {
			if v.Message.To != to || v.Message.Text != body {
				return roomMessage{}, errors.New("message ID already used")
			}
			return v.Message, nil
		}
	}
	m := roomMessage{Seq: uint64(len(all) + 1), Sender: actor.ID, Name: name, To: to, Text: body, Created: time.Now().UTC()}
	if e = r.save(append(all, roomStoredMessage{m, operation})); e != nil {
		return roomMessage{}, e
	}
	return m, nil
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
		visible := actor.Owner || m.To == "" || m.To == actor.ID || m.Sender == actor.ID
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
			Action    string
			Operation string
			Text      string
			To        string
			After     uint64
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, q.Body, 262144))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid message request", 400)
			return
		}
		actor := roomActor{ID: r.owner, Owner: true}
		switch in.Action {
		case "list":
			x, e := r.page(actor, in.After)
			if e != nil {
				http.Error(w, "could not read room", 409)
				return
			}
			emitChat(w, x)
		case "send":
			to := ""
			if name := strings.TrimSpace(in.To); name != "" {
				// 主界面 @点名传助理名；只认已绑定成员，找不到就如实报错，
				// 不悄悄改成群发。
				if r.memberIDs != nil {
					for _, id := range r.memberIDs() {
						if label, ok := r.member(id); ok && strings.EqualFold(label, name) {
							to = id
						}
					}
				}
				if to == "" {
					http.Error(w, "unknown room recipient", 409)
					return
				}
			}
			x, e := r.send(actor, in.Operation, to, in.Text)
			if e != nil {
				http.Error(w, "could not save message", 409)
				return
			}
			emitChat(w, x)
		default:
			http.Error(w, "unknown room action", 400)
		}
	})
}
