package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"
)

var (
	errModelListPath = errors.New("models route unavailable for this endpoint")
	errModelListAuth = errors.New("model list authentication failed")
	errModelList     = errors.New("model list unavailable")
)

func (m *compatibleModel) listModels(ctx context.Context) ([]string, error) {
	u, e := url.Parse(m.endpoint)
	if e != nil || u.RawPath != "" || !strings.HasSuffix(u.Path, "/chat/completions") {
		return nil, errModelListPath
	}
	u.Path = strings.TrimSuffix(u.Path, "/chat/completions") + "/models"
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, errModelList
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Accept", "application/json")
	res, e := m.client.Do(req)
	if e != nil {
		return nil, errModelList
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, errModelListAuth
	case 404, 405:
		return nil, errModelListPath
	case 200:
	default:
		return nil, errModelList
	}
	const maxBytes = 1 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if e != nil || len(b) > maxBytes {
		return nil, errModelList
	}
	var reply struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &reply) != nil || reply.Data == nil {
		return nil, errModelList
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, row := range reply.Data {
		id := row.ID
		if id == "" || len(id) > 200 || strings.TrimSpace(id) != id ||
			strings.IndexFunc(id, unicode.IsControl) >= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
