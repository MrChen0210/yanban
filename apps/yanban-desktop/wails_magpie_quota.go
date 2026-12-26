package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type magpieQuotaWindow struct {
	Name      string   `json:"name"`
	Pool      string   `json:"pool,omitempty"`
	Family    string   `json:"family,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	ResetsAt  string   `json:"resetsAt,omitempty"`
	Display   string   `json:"display,omitempty"`
	Text      string   `json:"text,omitempty"`
	Unlimited bool     `json:"unlimited,omitempty"`
}
type magpieQuotaCard struct {
	Name     string              `json:"name"`
	Provider string              `json:"provider,omitempty"`
	Alias    string              `json:"alias,omitempty"`
	User     string              `json:"user,omitempty"`
	Plan     string              `json:"plan,omitempty"`
	Balance  string              `json:"balance,omitempty"`
	AsOf     string              `json:"asOf,omitempty"`
	Windows  []magpieQuotaWindow `json:"windows"`
}
type magpieKeyBudget struct {
	Period      string
	Days, Hours int
	Reset       time.Time
	TokensLeft  *int64
	CostLeft    *float64
	Spent       bool
}
type magpieQuotaResult struct {
	KeyBudgets []magpieKeyBudget
	Scope      string            `json:"scope"`
	Cards      []magpieQuotaCard `json:"cards"`
	KeyLimited *bool             `json:"key_limited,omitempty"`
}
type magpieQuotaClient struct {
	base   string
	key    string
	client *http.Client
}

func newMagpieQuotaClient(base, key string) (*magpieQuotaClient, error) {
	u, e := url.Parse(strings.TrimSpace(base))
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" ||
		strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("invalid Magpie settings")
	}
	h := u.Hostname()
	local := h == "127.0.0.1" || h == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("remote Magpie requires HTTPS")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	c := &http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if u.Scheme == "http" {
		direct := http.DefaultTransport.(*http.Transport).Clone()
		direct.Proxy = nil
		c.Transport = direct
	}
	return &magpieQuotaClient{strings.TrimRight(u.String(), "/"), strings.TrimSpace(key), c}, nil
}
func (m *magpieQuotaClient) quota(ctx context.Context, refresh bool) (magpieQuotaResult, error) {
	result := magpieQuotaResult{Scope: "accounts", Cards: []magpieQuotaCard{}}
	verb, path := "GET", "quotas/cards"
	if refresh {
		verb, path = "POST", "quotas/refresh"
	}
	status, b, e := m.read(ctx, verb, path)
	if e != nil {
		return result, e
	}
	switch status {
	case 200:
		var body struct {
			Data []magpieQuotaCard `json:"data"`
		}
		if json.Unmarshal(b, &body) != nil || body.Data == nil {
			return result, errors.New("Magpie quota format unavailable")
		}
		for _, card := range body.Data {
			shared := map[string]bool{}
			for _, w := range card.Windows {
				if w.Pool != "" && w.Family == "" && w.Name != "" {
					shared[w.Pool] = true
				}
			}
			rows := []magpieQuotaWindow{}
			for _, w := range card.Windows {
				if w.Name == "" || (w.Family != "" && shared[w.Pool]) {
					continue
				}
				if w.Used != nil && (*w.Used < 0 || *w.Used > 100) {
					w.Used = nil
				}
				rows = append(rows, w)
			}
			card.Windows = rows
			result.Cards = append(result.Cards, card)
		}
	case 403:
		result.Scope = "key_only"
		status, b, e = m.read(ctx, "GET", "limit")
		if e == nil && status == 200 {
			var limited struct {
				Limited *bool             `json:"limited"`
				Limits  []magpieKeyBudget `json:"limits"`
			}
			if json.Unmarshal(b, &limited) == nil {
				result.KeyLimited = limited.Limited
				result.KeyBudgets = limited.Limits
			}
		}
	case 401:
		return result, errors.New("Magpie authentication required")
	case 404:
		return result, errors.New("Magpie quota cards not supported")
	default:
		return result, errors.New("Magpie quota unavailable")
	}
	return result, nil
}
func (m *magpieQuotaClient) read(ctx context.Context, verb, path string) (int, []byte, error) {
	req, e := http.NewRequestWithContext(ctx, verb, m.base+"/v1/magpie/"+path, nil)
	if e != nil {
		return 0, nil, errors.New("invalid Magpie request")
	}
	req.Header.Set("Accept", "application/json")
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	res, e := m.client.Do(req)
	if e != nil {
		return 0, nil, errors.New("could not reach Magpie")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return res.StatusCode, nil, nil
	}
	const capBytes = 1 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, capBytes+1))
	if e != nil || len(b) > capBytes {
		return 0, nil, errors.New("Magpie quota response too large or unreadable")
	}
	return res.StatusCode, b, nil
}
