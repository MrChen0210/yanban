package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const roomRelayDefault = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth"

type roomRelay struct {
	endpoint string
	client   *http.Client
}

func newRoomRelay() roomRelay { return roomRelay{endpoint: roomRelayDefault} }
func (r roomRelay) call(ctx context.Context, args map[string]any, out any) error {
	u, e := url.Parse(r.endpoint)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid room relay endpoint")
	}
	body, e := json.Marshal(args)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if e != nil {
		return errors.New("cannot prepare relay request")
	}
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 15 * time.Second}
	if r.client != nil {
		c = *r.client
	}
	if c.Timeout <= 0 || c.Timeout > 15*time.Second {
		c.Timeout = 15 * time.Second
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, e := c.Do(req)
	if e != nil {
		return errors.New("room relay unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("room relay HTTP %d", res.StatusCode)
	}
	const max = 2 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	if e != nil || len(b) > max {
		return errors.New("invalid relay response size")
	}
	var result struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &result) != nil || !result.OK || len(result.Data) == 0 || bytes.Equal(result.Data, []byte("null")) {
		return errors.New("room relay rejected request")
	}
	if out != nil && json.Unmarshal(result.Data, out) != nil {
		return errors.New("invalid relay data")
	}
	return nil
}
func roomHex(s string, n int) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == n && s == strings.ToLower(s)
}

type roomRelayFrame struct {
	ID   string `json:"id"`
	From string `json:"from"`
	SID  string `json:"sid"`
	Seq  uint64 `json:"seq"`
	Data string `json:"data"`
}
type roomRelayRequest struct {
	RequestID string          `json:"req_id"`
	Tool      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}
type roomRelayResponse struct {
	RequestID string `json:"req_id"`
	Result    any    `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (r roomRelay) route(ctx context.Context, action, hash, box, assistant string, expires time.Time) error {
	if !roomHex(hash, 32) || !roomHex(box, 16) {
		return errors.New("invalid room route")
	}
	args := map[string]any{"action": action, "route_hash": hash, "box": box}
	switch action {
	case "mcp_route_register":
		args["expires"] = expires.UnixMilli()
	case "mcp_route_bind":
		if !validRoomAssistant(assistant) {
			return errors.New("invalid assistant")
		}
		args["assistant"] = assistant
	case "mcp_route_revoke":
	default:
		return errors.New("unsupported route operation")
	}
	var response struct {
		Registered bool   `json:"registered"`
		Bound      bool   `json:"bound"`
		Revoked    *bool  `json:"revoked"`
		Assistant  string `json:"assistant"`
	}
	if e := r.call(ctx, args, &response); e != nil {
		return e
	}
	switch action {
	case "mcp_route_register":
		if !response.Registered || response.Bound {
			return errors.New("relay did not register a fresh invite")
		}
	case "mcp_route_bind":
		if !response.Bound || response.Assistant != assistant {
			return errors.New("relay did not confirm the binding")
		}
	case "mcp_route_revoke":
		if response.Revoked == nil {
			return errors.New("relay did not acknowledge revocation")
		}
	}
	return nil
}

// pollOnce handles only the mailbox selected by the application. The
// dispatcher receives no route or actor identifiers from the frame body.
func (r roomRelay) pollOnce(ctx context.Context, box string, dispatch func(roomRelayRequest) (any, error)) error {
	if !roomHex(box, 16) || dispatch == nil {
		return errors.New("invalid mailbox")
	}
	var incoming struct {
		Frames []roomRelayFrame `json:"frames"`
	}
	if e := r.call(ctx, map[string]any{"action": "relay_poll", "box": box, "side": "h"}, &incoming); e != nil {
		return e
	}
	if incoming.Frames == nil || len(incoming.Frames) > 32 {
		return errors.New("invalid relay frame count")
	}
	for _, f := range incoming.Frames {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !roomID.MatchString(f.ID) || !roomID.MatchString(f.SID) || !strings.HasPrefix(f.SID, "mcp") || f.From != "c" || f.Seq != 1 {
			continue
		}
		data, e := base64.StdEncoding.DecodeString(f.Data)
		var q roomRelayRequest
		if e != nil || roomArgs(data, &q) != nil || !roomID.MatchString(q.RequestID) || !roomID.MatchString(q.Tool) {
			continue
		}
		result, e := dispatch(q)
		response := roomRelayResponse{RequestID: q.RequestID, Result: result}
		if e != nil {
			response.Error = "room operation rejected"
			response.Result = nil
		}
		b, e := json.Marshal(response)
		if e != nil || len(b) > 400*1024 {
			return errors.New("room relay reply too large")
		}
		var stored struct {
			Stored bool `json:"stored"`
		}
		if e = r.call(ctx, map[string]any{"action": "relay_put", "box": box, "from": "h", "sid": f.SID, "seq": 1, "data": base64.StdEncoding.EncodeToString(b)}, &stored); e != nil {
			return e
		}
		if !stored.Stored {
			return errors.New("room reply not stored")
		}
		if e = r.call(ctx, map[string]any{"action": "relay_ack", "box": box, "ids": []string{f.ID}}, nil); e != nil {
			return e
		}
	}
	return nil
}
