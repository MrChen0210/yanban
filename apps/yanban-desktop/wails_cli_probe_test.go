package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIProbeDoesNotConfuseDetectionWithUsability(t *testing.T) {
	base := t.TempDir()
	f := func(id string) (string, error) {
		if id == "codex" {
			return filepath.Join(base, "codex.exe"), nil
		}
		if id == "claude" {
			return "claude.cmd", nil
		}
		return "", errors.New("not installed")
	}
	v := cliProbe(f)
	if len(v) != 4 || !v[0].Detected || v[1].Detected || v[2].Detected || v[3].Detected {
		t.Fatal(v)
	}
	h := cliDiscovery(http.NotFoundHandler(), f)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/migration/cli", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "codex.exe") || strings.Contains(w.Body.String(), "ready") {
		t.Fatal("local path or unverified readiness disclosed")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/migration/cli", nil))
	if w.Code != 405 {
		t.Fatal(w.Code)
	}
}
