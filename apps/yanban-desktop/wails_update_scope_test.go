package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEffectiveInstallScopeRepairsProgramFilesUserScope(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows install dirs")
	}
	env := func(k string) string {
		switch k {
		case "ProgramFiles":
			return `C:\Program Files`
		case "ProgramFiles(x86)":
			return `C:\Program Files (x86)`
		case "ProgramW6432":
			return `C:\Program Files`
		}
		return ""
	}
	cases := []struct {
		name, scope, mode, dir, want string
		ok                           bool
	}{
		{"machine", "Machine", "all", `C:\Users\a\AppData\Local\Programs\Yanban`, "all-users", true},
		{"user-localappdata", "User", "current", `C:\Users\a\AppData\Local\Programs\Yanban`, "current-user", true},
		{"legacy-user-in-program-files-x86", "User", "current", `C:\Program Files (x86)\Yanban`, "all-users", true},
		{"legacy-user-in-program-files", "User", "current", `C:\Program Files\Yanban`, "all-users", true},
		{"mode-fallback-all", "", "all", `C:\Users\a\AppData\Local\Programs\Yanban`, "all-users", true},
		{"mode-fallback-current", "", "current", `C:\Users\a\Data\Yanban`, "current-user", true},
		{"prefix-boundary-not-inside", "User", "current", `C:\Program Files (x86)Extra\Yanban`, "current-user", true},
		{"case-insensitive-progfiles", "user", "current", `c:\program files (x86)\yanban\`, "all-users", true},
		{"unknown", "something", "", `C:\Users\a\Yanban`, "", false},
	}
	for _, c := range cases {
		got, ok := effectiveInstallScope(c.scope, c.mode, c.dir, env)
		if got != c.want || ok != c.ok {
			t.Fatalf("%s: got (%q,%v) want (%q,%v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestReadInstallScopeFromRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"scope":"Machine","version":"1.3.34","install_mode":"all"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := readInstallScope(dir); !ok || got != "all-users" {
		t.Fatalf("machine record: %q %v", got, ok)
	}
	if err := os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"scope":"User","version":"1.3.35","install_mode":"current"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if got, ok := readInstallScope(dir); !ok || got != "current-user" {
		t.Fatalf("temp-dir user record should stay current-user: %q %v", got, ok)
	}
	if _, ok := readInstallScope(t.TempDir()); ok {
		t.Fatal("missing install.json should report not-an-install")
	}
}
