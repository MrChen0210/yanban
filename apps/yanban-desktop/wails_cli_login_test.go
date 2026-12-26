package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		m[strings.ToUpper(k)] = v
	}
	return m
}

func TestCLIIsolatedEnvPerCLI(t *testing.T) {
	cliStateDir = t.TempDir()
	defer func() { cliStateDir = "" }()
	t.Setenv("OPENAI_API_KEY", "local-secret")
	t.Setenv("ANTHROPIC_API_KEY", "local-secret")
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "local-codex"))

	cases := map[string]struct {
		key   string
		check func(t *testing.T, env map[string]string, args []string)
	}{
		"codex": {"CODEX_HOME", func(t *testing.T, env map[string]string, args []string) {
			if !strings.HasSuffix(env["CODEX_HOME"], filepath.Join("cli-auth", "codex")) {
				t.Fatal(env["CODEX_HOME"])
			}
			raw, err := os.ReadFile(filepath.Join(env["CODEX_HOME"], "config.toml"))
			if err != nil || !strings.Contains(string(raw), `cli_auth_credentials_store = "file"`) {
				t.Fatalf("codex file credentials not seeded: %v %s", err, raw)
			}
		}},
		"claude": {"CLAUDE_CONFIG_DIR", func(t *testing.T, env map[string]string, args []string) {
			if strings.Join(args, " ") != "auth login" {
				t.Fatal(args)
			}
		}},
		"antigravity": {"GEMINI_HOME", func(t *testing.T, env map[string]string, args []string) {
			if !strings.Contains(env["USERPROFILE"], filepath.Join("cli-auth", "antigravity")) {
				t.Fatal(env["USERPROFILE"])
			}
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "acp --login --gemini-dir") {
				t.Fatal(args)
			}
		}},
	}
	for id, tc := range cases {
		spec, ok := cliSpecByID(id)
		if !ok {
			t.Fatal(id)
		}
		env, args, err := cliIsolatedEnv(spec)
		if err != nil {
			t.Fatal(id, err)
		}
		m := envMap(env)
		if m[tc.key] == "" || !strings.Contains(m[tc.key], "cli-auth") {
			t.Fatalf("%s %s=%q", id, tc.key, m[tc.key])
		}
		if m["OPENAI_API_KEY"] != "" || m["ANTHROPIC_API_KEY"] != "" {
			t.Fatalf("%s leaked local credential env", id)
		}
		tc.check(t, m, args)
	}
}

func TestCLILoginSessionInputRedactedAndURL(t *testing.T) {
	s := &cliLoginSession{id: "x", cliID: "antigravity", name: "Antigravity CLI", state: "running"}
	s.appendOutput("Open https://example.com/oauth?a=1. Paste authorization code: ")
	snap := s.snapshot()
	if snap.URL != "https://example.com/oauth?a=1" || !snap.NeedsInput {
		t.Fatal(snap)
	}
	s.redact = append(s.redact, "secret-key-123")
	s.appendOutput("got secret-key-123\n")
	if strings.Contains(s.snapshot().Output, "secret-key-123") {
		t.Fatal("input key leaked into output")
	}
}

func TestNoVisiblePowerShellLogin(t *testing.T) {
	raw, err := os.ReadFile("wails_cli_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Read-Host", "可见窗口", "登录窗口"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("visible console login remains: %s", bad)
		}
	}
}
