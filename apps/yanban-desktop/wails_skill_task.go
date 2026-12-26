package main

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func skillTask(next http.Handler, store *skillInstallStore) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := r.URL.Path == "/migration/skills/installed"
		if !list && r.URL.Path != "/migration/skills/task-text" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" {
			http.Error(w, "expected GET", 405)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if list {
			results := make([]skillSelection, 0)
			items, e := os.ReadDir(store.root)
			if e != nil && !os.IsNotExist(e) {
				http.Error(w, "cannot read installed skills", 500)
				return
			}
			for _, d := range items {
				if !d.IsDir() || len(d.Name()) != 64 {
					continue
				}
				p := filepath.Join(store.root, d.Name(), "receipt.json")
				info, e := os.Lstat(p)
				if e != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
					continue
				}
				raw, e := os.ReadFile(p)
				if e != nil {
					continue
				}
				var v installedSkill
				if json.Unmarshal(raw, &v) != nil {
					continue
				}
				key, e := v.skillIdentity.key()
				if e != nil || key != d.Name() {
					continue
				}
				results = append(results, skillSelection{Source: v.Owner + "/" + v.Repo, ID: v.ID, Revision: v.Revision})
				if len(results) == 100 {
					break
				}
			}
			emitChat(w, results)
			return
		}
		q := r.URL.Query()
		repos := strings.Split(q.Get("source"), "/")
		if len(repos) != 2 {
			http.Error(w, "incorrect skill source", 400)
			return
		}
		id := skillIdentity{Owner: repos[0], Repo: repos[1], ID: q.Get("id"), Revision: q.Get("rev")}
		body, err := store.load(id)
		if err != nil {
			if os.IsNotExist(err) {
				http.Error(w, "skill not installed", 404)
			} else {
				http.Error(w, "cannot verify installed skill", 409)
			}
			return
		}
		if len(body) > 5000 || !fs.ValidPath(id.ID) {
			http.Error(w, "skill exceeds chat preview limit", 422)
			return
		}
		emitChat(w, struct {
			Text string `json:"text"`
		}{body})
	})
}
