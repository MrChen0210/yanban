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
			return "claude.cmd", nil // 非绝对路径不算已安装
		}
		return "", errors.New("not installed")
	}
	v := cliProbe(f)
	if len(v) != 3 || !v[0].Detected || v[1].Detected || v[2].Detected {
		t.Fatal(v)
	}
	for _, row := range v {
		if row.ID == "pi" || row.ID == "opencode" {
			t.Fatal("Pi/OpenCode must be removed from CLI entries")
		}
	}
	h := cliDiscoveryWithManager(http.NotFoundHandler(), newCLIManager(filepath.Join(base, "auth"), f))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/migration/cli", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), filepath.Join(base, "codex.exe")) || strings.Contains(w.Body.String(), `"usable":true`) {
		t.Fatal("local path or unverified readiness disclosed")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/migration/cli", nil))
	if w.Code != 405 {
		t.Fatal(w.Code)
	}
	// 删除的 Pi / OpenCode 入口不能再被安装/登录。
	for _, removed := range []string{"pi", "opencode"} {
		w = httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/migration/cli/login", strings.NewReader(`{"id":"`+removed+`"}`))
		r.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, r)
		if w.Code == 200 {
			t.Fatalf("%s still accepted", removed)
		}
	}
}
