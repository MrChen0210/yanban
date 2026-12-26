package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type skillSelection struct {
	Source   string
	ID       string
	Revision string
	Digest   string
}
type skillFile struct {
	Name, Type, Encoding, Content string
	Size                          int
}

func skillGH(ctx context.Context, c *http.Client, path string, dst any) int {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+path, nil)
	if err != nil {
		return 502
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	r, err := c.Do(req)
	if err != nil {
		return 502
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return r.StatusCode
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(b) >= 1<<20 || json.Unmarshal(b, dst) != nil {
		return 502
	}
	return 200
}
func resolveSkill(ctx context.Context, c *http.Client, s skillSelection) (skillSelection, []byte, int) {
	repo := strings.Split(s.Source, "/")
	if len(repo) != 2 || !skillSegment.MatchString(repo[0]) || !skillSegment.MatchString(repo[1]) || !skillSegment.MatchString(s.ID) {
		return s, nil, 400
	}
	if s.Revision == "" {
		var heads []struct{ SHA string }
		if skillGH(ctx, c, s.Source+"/commits?per_page=1", &heads) != 200 || len(heads) != 1 {
			return s, nil, 502
		}
		s.Revision = heads[0].SHA
	}
	if !skillCommit.MatchString(s.Revision) {
		return s, nil, 400
	}
	ref := "?ref=" + s.Revision
	for _, dir := range []string{"skills/" + s.ID, s.ID, "examples/skills/" + s.ID} {
		path := s.Source + "/contents/" + dir
		var files []skillFile
		code := skillGH(ctx, c, path+ref, &files)
		if code == 404 {
			continue
		}
		if code != 200 {
			return s, nil, 502
		}
		found := false
		for _, f := range files {
			if f.Type != "file" {
				return s, nil, 422
			}
			switch f.Name {
			case "SKILL.md":
				found = true
			case "README.md", "LICENSE", "LICENSE.md", "LICENSE.txt":
			default:
				return s, nil, 422
			}
		}
		if !found {
			continue
		}
		var f skillFile
		if skillGH(ctx, c, path+"/SKILL.md"+ref, &f) != 200 {
			return s, nil, 502
		}
		if f.Type != "file" || f.Name != "SKILL.md" || f.Encoding != "base64" || f.Size < 1 || f.Size > 5000 {
			return s, nil, 422
		}
		data, err := base64.StdEncoding.DecodeString(f.Content)
		if err != nil || len(data) != f.Size {
			return s, nil, 422
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		if s.Digest != "" && s.Digest != digest {
			return s, nil, 409
		}
		s.Digest = digest
		return s, data, 200
	}
	return s, nil, 404
}

func skillDownload(next http.Handler, store *skillInstallStore) http.Handler {
	c := &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		preview := r.URL.Path == "/migration/skills/inspect"
		if !preview && r.URL.Path != "/migration/skills/install" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		var params skillSelection
		if preview {
			if r.Method != "GET" {
				http.Error(w, "expected GET", 405)
				return
			}
			params.Source = r.URL.Query().Get("source")
			params.ID = r.URL.Query().Get("id")
		} else {
			if r.Method != "POST" {
				http.Error(w, "expected POST", 405)
				return
			}
			ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if ct != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			d.DisallowUnknownFields()
			if d.Decode(&params) != nil || d.Decode(new(any)) != io.EOF || !skillCommit.MatchString(params.Revision) || len(params.Digest) != 64 {
				http.Error(w, "inspect required", 400)
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
		defer cancel()
		s, data, status := resolveSkill(ctx, c, params)
		if status != 200 {
			http.Error(w, "cannot use this source", status)
			return
		}
		if preview {
			emitChat(w, struct {
				skillSelection
				Text string
			}{s, string(data)})
			return
		}
		repo := strings.Split(s.Source, "/")
		if _, err := store.install(skillIdentity{Owner: repo[0], Repo: repo[1], ID: s.ID, Revision: s.Revision}, data); err != nil {
			if errors.Is(err, io.EOF) {
				http.Error(w, "skill source incomplete", 422)
			} else {
				http.Error(w, "skill not installed", 409)
			}
			return
		}
		emitChat(w, s)
	})
}
