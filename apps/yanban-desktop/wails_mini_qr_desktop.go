package main

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"sync"
	"time"
)

type miniQRService interface {
	start(context.Context) (miniQRStart, error)
	poll(context.Context, miniQRStart) (miniQRPoll, error)
}
type miniQRDesktop struct {
	disk    *miniSessionDisk
	svc     miniQRService
	mu      sync.Mutex
	current miniQRStart
	session json.RawMessage
	state   string
}
type miniQRView struct {
	State   string `json:"state"`
	Image   string `json:"image,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

func newMiniQRDesktop(path string) *miniQRDesktop {
	c, err := newMiniQRClient(os.Getenv("YANBAN_WECHAT_AUTH_URL"))
	if err != nil {
		return &miniQRDesktop{}
	}
	d := &miniQRDesktop{svc: c, disk: &miniSessionDisk{path, c.endpoint}}
	if saved, e := d.disk.load(); e == nil {
		d.session = saved
		d.state = "confirmed"
	}
	return d
}
func (d *miniQRDesktop) view() miniQRView {
	if d.svc == nil {
		return miniQRView{State: "unconfigured"}
	}
	if d.state == "confirmed" && d.disk != nil {
		var session miniSavedSession
		if json.Unmarshal(d.session, &session) != nil || session.Expiry <= time.Now().UnixMilli() {
			clear(d.session)
			d.session = nil
			d.state = "expired"
		}
	}
	if d.state == "pending" && d.current.Expiry <= time.Now().UnixMilli() {
		d.current = miniQRStart{}
		d.state = "expired"
	}
	if d.state == "pending" {
		return miniQRView{d.state, d.current.Image, d.current.Expiry}
	}
	if d.state == "" {
		return miniQRView{State: "idle"}
	}
	return miniQRView{State: d.state}
}
func (d *miniQRDesktop) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/wechat/qr" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if r.Method == "GET" {
			emitChat(w, d.view())
			return
		}
		if r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if ct != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var cmd struct{ Action string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&cmd) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		if d.svc == nil {
			emitChat(w, d.view())
			return
		}
		switch cmd.Action {
		case "start":
			if d.state == "confirmed" {
				http.Error(w, "already confirmed", 409)
				return
			}
			d.current = miniQRStart{}
			d.state = "idle"
			q, e := d.svc.start(r.Context())
			if e != nil {
				http.Error(w, "cannot start login", 502)
				return
			}
			d.current = q
			d.state = "pending"
		case "forget":
			if d.disk != nil {
				if e := d.disk.forget(); e != nil {
					http.Error(w, "cannot forget stored login", 502)
					return
				}
			}
			clear(d.session)
			d.session = nil
			d.current = miniQRStart{}
			d.state = "idle"
		case "cancel":
			if d.state != "confirmed" {
				d.current = miniQRStart{}
				d.state = "idle"
			}
		case "poll":
			if d.view().State != "pending" {
				emitChat(w, d.view())
				return
			}
			p, e := d.svc.poll(r.Context(), d.current)
			if e != nil {
				var q *miniQRError
				if errors.As(e, &q) && (q.Code == "SCENE_EXPIRED" || q.Code == "SCENE_USED") {
					d.current = miniQRStart{}
					d.state = "expired"
					break
				}
				http.Error(w, "cannot check login", 502)
				return
			}
			if p.Status == "confirmed" {
				var s struct {
					Access string `json:"access_token"`
				}
				if json.Unmarshal(p.Session, &s) != nil || s.Access == "" {
					d.current = miniQRStart{}
					d.state = "expired"
					http.Error(w, "session was not accepted", 502)
					return
				}
				if d.disk != nil {
					if e := d.disk.save(p.Session); e != nil {
						d.current = miniQRStart{}
						d.state = "expired"
						http.Error(w, "could not save encrypted login", 502)
						return
					}
				}
				d.session = append(json.RawMessage(nil), p.Session...)
				d.current = miniQRStart{}
				d.state = "confirmed"
			}
		default:
			http.Error(w, "unknown action", 400)
			return
		}
		emitChat(w, d.view())
	})
}
