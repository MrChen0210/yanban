package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNaturalUsageCoverage(t *testing.T) {
	now := time.Date(2026, 3, 1, 14, 10, 0, 0, time.FixedZone("local", 8*3600))
	s := &usageStore{path: filepath.Join(t.TempDir(), "usage.json"), now: func() time.Time { return now }}
	for i, source := range []string{"provider", "unknown", "estimated", "provider"} {
		_, err := s.record(usageEvent{At: now.AddDate(0, 0, -i*3).UnixMilli(), Model: "m", UsageSource: source, InputTokens: []int64{0, 0, 13, 7}[i]})
		if err != nil {
			t.Fatal(err)
		}
	}
	h := s.middleware(http.NotFoundHandler())
	for period, n := range map[string]int{"day": 1, "week": 3, "month": 1, "all": 4} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/migration/usage?period="+period, nil))
		var out usageSummary
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Requests != int64(n) || !out.Available || out.Complete != (n == 1) || out.ProviderTokens != map[string]int64{"all": 7}[period] || out.ByModel[0].Complete != out.Complete {
			t.Fatal(w.Body.String())
		}
		if period == "week" && (len(out.ByDay) != 7 || out.ByDay[0].Date != "2026-02-23" || out.ByDay[3].Available) {
			t.Fatal(out.ByDay)
		}
	}
	for _, q := range []string{"period=year", "period=all&days=0", "period=week&from_ms=0", "action=record", "days=-1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/migration/usage?"+q, nil))
		if w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	if w := usageCall(t, s, `{"action":"summary","period":"day","days":0}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestProviderUsagePresence(t *testing.T) {
	for _, usage := range []string{`{}`, `{"prompt_tokens":3}`, `{"completion_tokens":0}`, `{"prompt_tokens":0,"completion_tokens":0}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":%s}`, usage)
		}))
		m := &compatibleModel{name: "demo", endpoint: srv.URL, client: srv.Client()}
		_, err := m.reply(t.Context(), nil)
		srv.Close()
		_, _, source := m.usageDetailed()
		if err != nil || (source == "provider") != (strings.Count(usage, "tokens") == 2) {
			t.Fatal(usage, source, err)
		}
	}
}
func TestEffortHTTPTransport(t *testing.T) {
	for _, c := range []struct{ vendor, name, fields string }{
		{"deepseek", "deepseek-reasoner", `"reasoning_effort":"high"|"thinking":{"type":"enabled"}`},
		{"kimi", "kimi-k3", `"reasoning_effort":"high"`}, {"kimi", "kimi-k2", `"thinking":{"type":"enabled"}`},
		{"zhipu", "glm-4.6", `"reasoning_effort":"high"|"thinking":{"type":"enabled"}`},
		{"dashscope", "qwen3", `"enable_thinking":true|"reasoning_effort":"high"`},
		{"volcengine", "doubao", `"reasoning_effort":"high"`}, {"minimax", "MiniMax-M2", `"reasoning_effort":"high"`},
		{"custom", "demo", `"reasoning_effort":"high"`}, {"magpie", "demo", `"reasoning_effort":"high"`},
	} {
		t.Run(c.name+c.vendor, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != c.name {
					t.Error("invalid body")
				}
				for _, part := range strings.Split(c.fields, "|") {
					if !strings.Contains(mustJSON(body), part) {
						t.Error(part, body)
					}
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
			}))
			defer srv.Close()
			m := &compatibleModel{endpoint: srv.URL, name: c.name, client: srv.Client(), effortProfile: "preset:" + c.vendor}
			if c.vendor == "magpie" {
				p := magpieEffortProfile(magpieModel{Reasoning: true, ReasoningLevels: []string{"low", "high"}})
				m.effortCaps = &p
			}
			model, _, err := applyEffortToModel(c.name, m, "high")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = model.reply(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestEffortCLITransport(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd fixture")
	}
	for _, id := range []string{"codex", "claude"} {
		dir := t.TempDir()
		cmd := filepath.Join(dir, id+".cmd")
		output := `{"type":"item.completed","item":{"type":"agent_message","text":"ok"}}`
		if id == "claude" {
			output = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}}`
		}
		if err := os.WriteFile(cmd, []byte("@echo off\r\necho %* > \"%~dp0args.txt\"\r\necho "+output+"\r\n"), 0700); err != nil {
			t.Fatal(err)
		}
		mgr := newCLIManager(filepath.Join(dir, "auth"), func(string) (string, error) { return cmd, nil })
		m, _, err := applyEffortToModel(id, &cliChatModel{mgr: mgr, id: id, model: "demo"}, "high")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = m.reply(t.Context(), []chatMessage{{Role: "user", Content: "test"}}); err != nil {
			t.Fatal(id, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "args.txt"))
		if err != nil || !strings.Contains(string(data), "--effort high") {
			t.Fatal(id, string(data), err)
		}
	}
}

func enableFixtureConnector(t *testing.T, s *connectorStore, id string) {
	t.Helper()
	view, reason, message, err := s.setEnabled(id, true)
	if err != nil || reason != "" || !view.Enabled {
		t.Fatal(id, reason, message, err)
	}
}
func TestSkillPolicyAfterRestart(t *testing.T) {
	eco, ex, cs, ks, skills, dir := newTestEcosystem(t)
	installTestSkill(t, skills, "restart-skill", "unique-skill-body")
	for _, a := range []string{"select_skill", "set_skill_enabled"} {
		if _, err := ecoAction(t, eco, a, map[string]string{"select_skill": `{"skill_id":"restart-skill","selected":true}`, "set_skill_enabled": `{"skill_id":"restart-skill","enabled":false}`}[a]); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() *ecosystemService {
		return newEcosystemService(dir, ex, cs, ks, &skillInstallStore{root: skills.root})
	}
	eco = restart()
	sel := ecosystemSelection{SkillIDs: []string{"restart-skill"}}
	if _, err := eco.prepareExecution(sel, "hello"); err == nil {
		t.Fatal("disabled skill injected")
	}
	r := httptest.NewRequest("POST", "/migration/ecosystem", strings.NewReader(`{"action":"run_skill_script","skill_id":"restart-skill","script":"file.py"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	eco.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	var result map[string]any
	if w.Code != 400 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["error_code"] != "skill_disabled" || result["next_step"] == nil || result["executed"] != false {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := ecoAction(t, eco, "set_skill_enabled", `{"skill_id":"restart-skill","enabled":true}`); err != nil {
		t.Fatal(err)
	}
	if prep, err := restart().prepareExecution(sel, "hello"); err != nil || !strings.Contains(prep.SystemContext, "unique-skill-body") {
		t.Fatal(err, prep)
	}
	if _, err := ecoAction(t, eco, "uninstall_skill", `{"skill_id":"restart-skill"}`); err != nil {
		t.Fatal(err)
	}
	eco = restart()
	if _, err := eco.prepareExecution(sel, "hello"); err == nil || strings.Contains(mustJSON(eco.snapshot()), "restart-skill") {
		t.Fatal("skill survived uninstall")
	}
}
