package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type fakeSkillTransport func(*http.Request) (*http.Response, error)

func (f fakeSkillTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSkillDownloadPinsReviewedManifest(t *testing.T) {
	fixture := "---\nname: paper-check\n---\nCheck the headings."
	rev := strings.Repeat("a", 40)
	dependent := false
	transport := fakeSkillTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.github.com" {
			t.Fatal(r.URL.Host)
		}
		body := ""
		switch r.URL.Path {
		case "/repos/team/skills/commits":
			body = fmt.Sprintf(`[{"sha":%q}]`, rev)
		case "/repos/team/skills/contents/skills/paper-check":
			if r.URL.Query().Get("ref") != rev {
				t.Fatal("unversioned folder")
			}
			body = `[{"type":"file","name":"SKILL.md"}]`
			if dependent {
				body = `[{"type":"file","name":"SKILL.md"},{"type":"dir","name":"references"}]`
			}
		case "/repos/team/skills/contents/skills/paper-check/SKILL.md":
			if r.URL.Query().Get("ref") != rev {
				t.Fatal("unversioned document")
			}
			b, _ := json.Marshal(skillFile{Type: "file", Name: "SKILL.md", Size: len(fixture), Encoding: "base64", Content: base64.StdEncoding.EncodeToString([]byte(fixture))})
			body = string(b)
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c := &http.Client{Transport: transport}
	selected, body, status := resolveSkill(context.Background(), c, skillSelection{Source: "team/skills", ID: "paper-check"})
	if status != 200 || selected.Revision != rev || string(body) != fixture || len(selected.Digest) != 64 {
		t.Fatalf("preview failed: %d", status)
	}
	_, _, status = resolveSkill(context.Background(), c, skillSelection{Source: selected.Source, ID: selected.ID, Revision: rev, Digest: strings.Repeat("b", 64)})
	if status != 409 {
		t.Fatal("changed version unexpectedly accepted", status)
	}
	dependent = true
	if _, _, status = resolveSkill(context.Background(), c, selected); status != 422 {
		t.Fatal("incomplete multi-file skill accepted", status)
	}
}
