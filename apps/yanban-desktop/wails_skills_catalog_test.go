package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSkillsCatalogPublicQueryAndNormalizedSource(t *testing.T) {
	hits := 0
	search := skillsCatalogWith(http.NotFoundHandler(), func(r *http.Request) (*http.Response, error) {
		hits++
		if r.URL.Host != "skills.sh" || r.URL.Path != "/api/search" || r.URL.Query().Get("q") != "论文 research" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected catalog request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"skills":[{"source":"owner/repo","skillId":"read-articles","url":"https://unrelated.invalid"},{"source":"OWNER/repo","skillId":"read-articles"},{"source":"not-a-repository","skillId":"irrelevant"}]}`))}, nil
	})
	invalid := httptest.NewRecorder()
	search.ServeHTTP(invalid, httptest.NewRequest("GET", "/migration/skills/search?q=x", nil))
	if invalid.Code != 400 || hits != 0 {
		t.Fatal("invalid input caused an external request")
	}
	resp := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/migration/skills/search?q=%E8%AE%BA%E6%96%87+research", nil)
	req.Header.Set("Authorization", "local-test-only")
	req.Header.Set("Cookie", "fixture=private")
	search.ServeHTTP(resp, req)
	if resp.Code != 200 || hits != 1 || strings.TrimSpace(resp.Body.String()) != `[{"source":"owner/repo","skillId":"read-articles","url":"https://skills.sh/owner/repo/read-articles"}]` {
		t.Fatalf("unexpected response: %d %s", resp.Code, resp.Body)
	}
}
