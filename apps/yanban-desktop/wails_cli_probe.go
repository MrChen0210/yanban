package main

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
)

type supportedCLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Detected bool   `json:"detected"`
}

func cliProbe(look func(string) (string, error)) []supportedCLI {
	tools := []supportedCLI{{ID: "codex", Name: "Codex CLI"}, {ID: "claude", Name: "Claude Code"}, {ID: "opencode", Name: "OpenCode"}}
	for i, t := range tools {
		path, e := look(t.ID)
		// A PATH hit is only detection, not a claim that login or requests work.
		tools[i].Detected = e == nil && filepath.IsAbs(path)
	}
	return tools
}
func cliDiscovery(next http.Handler, look func(string) (string, error)) http.Handler {
	if look == nil {
		look = exec.LookPath
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/cli" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != "GET" {
			http.Error(w, "GET required", 405)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cliProbe(look))
	})
}
