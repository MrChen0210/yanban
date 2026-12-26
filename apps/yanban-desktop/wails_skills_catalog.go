package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const ybSkillSearchURL = "https://skills.sh/api/search"
const ybSkillSearchMax = 1 << 20

var ybSkillSegment = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$")

type ybSkillListing struct {
	Source  string `json:"source"`
	SkillID string `json:"skillId"`
	URL     string `json:"url"`
}

func ybValidSkillQuery(q string) bool {
	return utf8.ValidString(q) && utf8.RuneCountInString(q) >= 2 &&
		utf8.RuneCountInString(q) <= 100 && strings.IndexFunc(q, unicode.IsControl) < 0
}

func ybSkillSearch(ctx context.Context, q string, do func(*http.Request) (*http.Response, error)) ([]ybSkillListing, error) {
	if !ybValidSkillQuery(q) {
		return nil, errors.New("invalid query")
	}
	query := url.Values{"q": {q}, "limit": {"24"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ybSkillSearchURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	response, err := do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("catalog unavailable")
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, ybSkillSearchMax+1))
	if err != nil || len(payload) > ybSkillSearchMax {
		return nil, errors.New("catalog response exceeded limit")
	}
	var data struct {
		Skills []ybSkillListing `json:"skills"`
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	if err = decoder.Decode(&data); err != nil || data.Skills == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid catalog response")
	}
	list := make([]ybSkillListing, 0, 24)
	seen := map[string]bool{}
	for _, item := range data.Skills {
		path := strings.Split(item.Source, "/")
		if len(path) != 2 || !ybSkillSegment.MatchString(path[0]) || !ybSkillSegment.MatchString(path[1]) ||
			!ybSkillSegment.MatchString(item.SkillID) {
			continue
		}
		slug := item.Source + "/" + item.SkillID
		key := strings.ToLower(slug)
		if seen[key] {
			continue
		}
		seen[key] = true
		item.URL = "https://skills.sh/" + slug
		list = append(list, item)
		if len(list) == 24 {
			break
		}
	}
	return list, nil
}

func skillsCatalog(next http.Handler) http.Handler {
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return skillsCatalogWith(next, client.Do)
}

func skillsCatalogWith(next http.Handler, do func(*http.Request) (*http.Response, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/skills/search" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", 405)
			return
		}
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if !ybValidSkillQuery(q) {
			http.Error(w, "invalid query", 400)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		matches, err := ybSkillSearch(r.Context(), q, do)
		if err != nil {
			http.Error(w, "catalog unavailable", 502)
			return
		}
		emitChat(w, matches)
	})
}
