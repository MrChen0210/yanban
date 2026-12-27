package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestBatch16EffortVendorProtocolMappings(t *testing.T) {
	// 六家厂商 + 自定义 + CLI：按官方协议映射，键名/取值逐一断言。
	cases := []struct {
		name     string
		profile  effortProfile
		req      string
		applied  string
		ignored  bool
		fields   map[string]any
		notePart string
	}{
		{"deepseek-high", vendorEffortProfile("deepseek", "deepseek-reasoner"), "high", "high", false,
			map[string]any{"reasoning_effort": "high", "thinking": map[string]any{"type": "enabled"}}, "DeepSeek"},
		{"deepseek-medium->high", vendorEffortProfile("deepseek", "deepseek-reasoner"), "medium", "high", false,
			map[string]any{"reasoning_effort": "high", "thinking": map[string]any{"type": "enabled"}}, "映射"},
		{"deepseek-none-disables-thinking", vendorEffortProfile("deepseek", "deepseek-chat"), "none", "none", false,
			map[string]any{"reasoning_effort": "none", "thinking": map[string]any{"type": "disabled"}}, "DeepSeek"},
		{"kimi-k3-medium->high", vendorEffortProfile("kimi", "kimi-k3"), "medium", "high", false,
			map[string]any{"reasoning_effort": "high"}, "Kimi K3"},
		{"kimi-k3-max", vendorEffortProfile("kimi", "kimi-k3"), "xhigh", "max", false,
			map[string]any{"reasoning_effort": "max"}, "映射"},
		{"kimi-k2-on", vendorEffortProfile("kimi", "kimi-k2-thinking"), "high", "enabled", false,
			map[string]any{"thinking": map[string]any{"type": "enabled"}}, "Kimi K2"},
		{"kimi-k2-none", vendorEffortProfile("kimi", "kimi-k2"), "none", "disabled", false,
			map[string]any{"thinking": map[string]any{"type": "disabled"}}, "Kimi K2"},
		{"zhipu-high", vendorEffortProfile("zhipu", "glm-4.6"), "high", "high", false,
			map[string]any{"reasoning_effort": "high", "thinking": map[string]any{"type": "enabled"}}, "GLM"},
		{"zhipu-none", vendorEffortProfile("zhipu", "glm-4.5"), "none", "none", false,
			map[string]any{"thinking": map[string]any{"type": "disabled"}}, "GLM"},
		{"dashscope-xhigh", vendorEffortProfile("dashscope", "qwen3-max"), "xhigh", "xhigh", false,
			map[string]any{"enable_thinking": true, "reasoning_effort": "xhigh"}, "百炼"},
		{"dashscope-none", vendorEffortProfile("dashscope", "qwen3-max"), "none", "none", false,
			map[string]any{"enable_thinking": false}, "enable_thinking=false"},
		{"volcengine-xhigh", vendorEffortProfile("volcengine", "doubao-seed-1.6"), "xhigh", "xhigh", false,
			map[string]any{"reasoning_effort": "xhigh"}, "火山方舟"},
		{"minimax-high", vendorEffortProfile("minimax", "MiniMax-M2"), "high", "high", false,
			map[string]any{"reasoning_effort": "high"}, "MiniMax"},
		{"minimax-none-ignored", vendorEffortProfile("minimax", "MiniMax-M2"), "none", "", true, nil, "不支持"},
		{"custom-max->high", customEffortProfile(), "max", "high", false,
			map[string]any{"reasoning_effort": "high"}, "映射"},
		{"claude-max", cliEffortProfile("claude", "claude-sonnet"), "max", "max", false, nil, "Claude"},
		{"codex-medium", cliEffortProfile("codex", "gpt-5-codex"), "medium", "medium", false, nil, "codex"},
		{"codex-max->high", cliEffortProfile("codex", "gpt-5-codex"), "max", "high", false, nil, "映射"},
		{"antigravity-ignored", cliEffortProfile("antigravity", "gemini"), "high", "", true, nil, "Antigravity"},
	}
	for _, c := range cases {
		fields, applied, ignored, note, _, err := applyEffortProfile(c.profile, c.req)
		if err != nil {
			t.Fatalf("%s err: %v", c.name, err)
		}
		if applied != c.applied || ignored != c.ignored {
			t.Fatalf("%s applied=%q ignored=%v note=%q", c.name, applied, ignored, note)
		}
		if c.fields != nil && !reflect.DeepEqual(fields, c.fields) {
			t.Fatalf("%s fields=%#v want %#v", c.name, fields, c.fields)
		}
		if c.ignored && len(fields) != 0 {
			t.Fatalf("%s ignored request must not produce wire fields: %#v", c.name, fields)
		}
		if c.notePart != "" && !strings.Contains(note, c.notePart) {
			t.Fatalf("%s note=%q missing %q", c.name, note, c.notePart)
		}
	}
	// 默认五档回落：无真实档位数据的厂商标记 default_fallback，不冒充模型真实档位。
	for _, prof := range []effortProfile{vendorEffortProfile("zhipu", "glm-4.6"), vendorEffortProfile("minimax", "minimax-m2"), customEffortProfile()} {
		if prof.Source != "default_fallback" || len(prof.Efforts) != 5 || prof.Efforts[0].ID != "low" || prof.Efforts[4].ID != "xhigh" && prof.Efforts[4].ID != "max" {
			t.Fatalf("default five efforts wrong: %+v", prof)
		}
		defaults := 0
		for _, e := range prof.Efforts {
			if e.Default {
				defaults++
			}
			if e.Value != e.ID || e.Zh == "" {
				t.Fatalf("effort shape wrong: %+v", e)
			}
		}
		if defaults != 1 {
			t.Fatalf("default effort count=%d prof=%+v", defaults, prof)
		}
	}
	if p := vendorEffortProfile("deepseek", "deepseek-reasoner"); p.Source != "vendor_known" || len(p.Efforts) != 4 || p.DefaultEffort != "high" {
		t.Fatalf("deepseek profile wrong: %+v", p)
	}
	if p := cliEffortProfile("claude", ""); p.Source != "cli_help" || len(p.Efforts) != 5 {
		t.Fatalf("claude cli profile wrong: %+v", p)
	}
}

func TestBatch16MagpieModelCapabilitiesAndCatalog(t *testing.T) {
	raw := `{"data":[
		{"id":"reasoner-a","name":"Reasoner A","reasoning":true,
		 "reasoning_levels":["low","high","max"],
		 "supported_reasoning_levels":[{"effort":"low","description":"快速"},{"effort":"high","default":true,"description":"深入"}],
		 "reasoning_descriptions":{"max":"极限"}},
		{"id":"plain-b","name":"Plain B","reasoning":false},
		{"id":"default-c","reasoning":true}
	]}`
	models, err := parseMagpieModels([]byte(raw))
	if err != nil || len(models) != 3 {
		t.Fatalf("parse models: %v %+v", err, models)
	}
	var a, b, c magpieModel
	for _, m := range models {
		switch m.ID {
		case "reasoner-a":
			a = m
		case "plain-b":
			b = m
		case "default-c":
			c = m
		}
	}
	if strings.Join(a.ReasoningLevels, ",") != "low,high,max,low,high" || a.DefaultReasoningLevel != "high" || a.ReasoningDescriptions["max"] != "极限" {
		t.Fatalf("parsed reasoning metadata wrong: %+v", a)
	}
	prof := magpieEffortProfile(a)
	if prof.Source != "upstream" || !prof.Supported || len(prof.Efforts) != 3 || prof.DefaultEffort != "high" {
		t.Fatalf("magpie upstream profile wrong: %+v", prof)
	}
	fields, applied, ignored, note, mapped, err := applyEffortProfile(prof, "max")
	if err != nil || ignored || applied != "max" || mapped != "" || fields["reasoning_effort"] != "max" || !strings.Contains(note, "Magpie") {
		t.Fatalf("magpie exact max wrong: %v %q %q %q %v", fields, applied, note, mapped, err)
	}
	_, applied, ignored, note, mapped, _ = applyEffortProfile(prof, "medium")
	if ignored || applied != "low" || mapped != "medium" || !strings.Contains(note, "映射为 low") {
		t.Fatalf("magpie medium mapping wrong: applied=%q mapped=%q note=%q", applied, mapped, note)
	}
	pb := magpieEffortProfile(b)
	if pb.Supported || pb.Source != "default_fallback" {
		t.Fatalf("plain model should be unsupported: %+v", pb)
	}
	fields, applied, ignored, note, _, _ = applyEffortProfile(pb, "high")
	if !ignored || applied != "" || len(fields) != 0 || !strings.Contains(note, "不支持思考") {
		t.Fatalf("plain model effort should be ignored and noted: fields=%v applied=%q ignored=%v note=%q", fields, applied, ignored, note)
	}
	pc := magpieEffortProfile(c)
	if !pc.Supported || pc.Source != "default_fallback" || len(pc.Efforts) != 5 {
		t.Fatalf("reasoning without levels should fallback default five: %+v", pc)
	}

	// 目录接口 /migration/models：Magpie 模型带真实 efforts/source/default_effort 字段。
	var mu sync.Mutex
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, raw)
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return []magpieCandidate{{Label: "mock", Base: upstream.URL + "/v1"}} }
	g.key = func() string { return "magpie-only" }
	hub := newModelHub(nil, nil, g, nil)
	cat := hub.catalog(context.Background(), true)
	if len(cat.Models) != 3 {
		t.Fatalf("catalog models=%d: %+v", len(cat.Models), cat.Models)
	}
	found := map[string]catalogModel{}
	for _, m := range cat.Models {
		found[m.ID] = m
	}
	ra := found["magpie:reasoner-a"]
	if ra.EffortsSource != "upstream" || !ra.EffortSupported || ra.DefaultEffort != "high" || len(ra.Efforts) != 3 || ra.Efforts[0].Value != "low" || ra.Efforts[0].Default {
		t.Fatalf("catalog efforts for reasoner-a wrong: %+v", ra)
	}
	highDefault := false
	for _, e := range ra.Efforts {
		if e.ID == "high" && e.Default {
			highDefault = true
		}
	}
	if !highDefault {
		t.Fatalf("default effort not marked: %+v", ra.Efforts)
	}
	pbCat := found["magpie:plain-b"]
	if pbCat.EffortSupported || pbCat.EffortsSource != "default_fallback" || len(pbCat.Efforts) != 5 {
		t.Fatalf("catalog plain model effort flags wrong: %+v", pbCat)
	}
	_ = gotAuth
}

func TestBatch16ChatEffortWiringAndUsageLedger(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		if wantStream, _ := m["stream"].(bool); wantStream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"思考\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"完成\"}}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"思考完成"}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.usage = &usageStore{path: filepath.Join(dir, "usage-events.json")}
	cm := &compatibleModel{endpoint: srv.URL + "/v1/chat/completions", key: "sk-test-secret-never-log", name: "deepseek-reasoner", client: srv.Client(), effortProfile: "preset:deepseek"}
	chat.models["compatible"] = cm
	chat.models["static"] = staticChatModel{text: "静态回复"}

	call := func(q chatRequest, want int) []byte {
		t.Helper()
		b, _ := json.Marshal(q)
		r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		chat.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d want %d: %s", q.Action, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	var c conversation
	if err := json.Unmarshal(call(chatRequest{Action: "create"}, 200), &c); err != nil {
		t.Fatal(err)
	}
	// 1) 非流式：DeepSeek 厂商映射 medium→high，请求体真带 reasoning_effort+thinking.type；响应带 effort 标注。
	respRaw := call(chatRequest{Action: "send", ID: c.ID, Model: "compatible", Text: "第一问", ReasoningEffort: "medium", Permission: "readonly"}, 200)
	var resp conversation
	_ = json.Unmarshal(respRaw, &resp)
	if resp.Effort == nil || resp.Effort.Requested != "medium" || resp.Effort.Applied != "high" || !resp.Effort.Supported || resp.Effort.Source != "vendor_known" || resp.Effort.MappedFrom != "medium" {
		t.Fatalf("non-stream effort info wrong: %+v raw=%s", resp.Effort, respRaw)
	}
	mu.Lock()
	if len(bodies) != 1 {
		mu.Unlock()
		t.Fatalf("upstream calls=%d", len(bodies))
	}
	b1 := bodies[0]
	mu.Unlock()
	if b1["reasoning_effort"] != "high" {
		t.Fatalf("upstream body reasoning_effort=%v", b1["reasoning_effort"])
	}
	if th, _ := b1["thinking"].(map[string]any); th["type"] != "enabled" {
		t.Fatalf("upstream body thinking=%v", b1["thinking"])
	}
	// 2) 流式：none → thinking.type=disabled + reasoning_effort=none；start/end 事件带 effort 标注。
	streamRaw := call(chatRequest{Action: "stream", ID: c.ID, Model: "compatible", Text: "第二问", ThinkingLevel: "none"}, 200)
	var startEv, endEv *streamChatEvent
	for _, line := range strings.Split(strings.TrimSpace(string(streamRaw)), "\n") {
		var ev streamChatEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Type == "start" {
			copyEv := ev
			startEv = &copyEv
		}
		if ev.Type == "end" {
			copyEv := ev
			endEv = &copyEv
		}
	}
	if startEv == nil || endEv == nil || startEv.Effort == nil || startEv.Effort.Applied != "none" || !startEv.Effort.Supported {
		t.Fatalf("stream start effort missing: start=%+v raw=%s", startEv, streamRaw)
	}
	if endEv.Effort == nil || endEv.Effort.Applied != "none" || endEv.State != "complete" {
		t.Fatalf("stream end effort wrong: %+v", endEv)
	}
	mu.Lock()
	b2 := bodies[len(bodies)-1]
	mu.Unlock()
	if b2["reasoning_effort"] != "none" {
		t.Fatalf("stream upstream reasoning_effort=%v", b2["reasoning_effort"])
	}
	if th, _ := b2["thinking"].(map[string]any); th["type"] != "disabled" {
		t.Fatalf("stream upstream thinking=%v", b2["thinking"])
	}

	// 3) 不支持的模型：选择 high 被忽略并在响应/用量/账本如实标注，不假称已生效。
	respUnsupported := call(chatRequest{Action: "send", ID: c.ID, Model: "static", Text: "第三问", Effort: "high"}, 200)
	var ru conversation
	_ = json.Unmarshal(respUnsupported, &ru)
	if ru.Effort == nil || !ru.Effort.Ignored || ru.Effort.Supported || ru.Effort.Applied != "" || ru.Effort.Requested != "high" || ru.Effort.Note == "" {
		t.Fatalf("unsupported effort must be ignored and annotated: %+v raw=%s", ru.Effort, respUnsupported)
	}
	// 4) 非法思考等级/权限档：400 结构化错误，上游不调用。
	badEffort := call(chatRequest{Action: "send", ID: c.ID, Model: "compatible", Text: "bad", ReasoningEffort: "ultra-max"}, 400)
	if !strings.Contains(string(badEffort), "invalid_reasoning_effort") {
		t.Fatalf("invalid effort error not structured: %s", badEffort)
	}
	badPerm := call(chatRequest{Action: "send", ID: c.ID, Model: "compatible", Text: "bad", Permission: "god_mode"}, 400)
	if !strings.Contains(string(badPerm), "invalid_permission") {
		t.Fatalf("invalid permission error not structured: %s", badPerm)
	}
	mu.Lock()
	callsAfterBad := len(bodies)
	mu.Unlock()
	if callsAfterBad != 2 {
		t.Fatalf("invalid effort/permission must not call upstream: calls=%d", callsAfterBad)
	}
	// 5) 用量与调用账本：包含真实思考档位标注，无明文密钥；不支持的调用也如实记录。
	u, err := chat.usage.list(10)
	if err != nil || len(u) < 3 {
		t.Fatalf("usage events wrong: %+v err=%v", u, err)
	}
	sawVendor, sawIgnored := false, false
	for _, ev := range u {
		if ev.ReasoningEffort == "medium" && ev.ReasoningApplied == "high" && ev.ReasoningSource == "vendor_known" {
			sawVendor = true
		}
		if ev.ReasoningEffort == "high" && ev.ReasoningApplied == "" && strings.Contains(ev.ReasoningNote, "不支持") {
			sawIgnored = true
		}
	}
	if !sawVendor || !sawIgnored {
		t.Fatalf("usage reasoning metadata missing: vendor=%v ignored=%v events=%+v", sawVendor, sawIgnored, u)
	}
	ledgerRaw, err := json.Marshal(chat.usage)
	_ = ledgerRaw
	lf, _, lerr := readCallLedger(callLedgerPath(dir))
	if lerr != nil || len(lf.Entries) < 3 {
		t.Fatalf("call ledger wrong: %v len=%d", lerr, len(lf.Entries))
	}
	entries := lf.Entries
	sawLedgerVendor := false
	for _, e := range entries {
		if e.ReasoningEffort == "medium" && e.ReasoningApplied == "high" && e.ReasoningSource == "vendor_known" {
			sawLedgerVendor = true
		}
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "sk-test-secret-never-log") {
			t.Fatalf("ledger leaked api key: %s", raw)
		}
	}
	if !sawLedgerVendor {
		t.Fatalf("ledger reasoning metadata missing: %+v", entries)
	}
}

func TestBatch16CLIEffortArgs(t *testing.T) {
	if got := cliEffortArgs("claude", "max"); !reflect.DeepEqual(got, []string{"--effort", "max"}) {
		t.Fatalf("claude args=%v", got)
	}
	if got := cliEffortArgs("codex", "high"); !reflect.DeepEqual(got, []string{"--effort", "high"}) {
		t.Fatalf("codex args=%v", got)
	}
	if got := cliEffortArgs("antigravity", "high"); len(got) != 0 {
		t.Fatalf("antigravity must not get effort flag: %v", got)
	}
	cli := &cliChatModel{id: "claude", model: "claude-sonnet"}
	m2, info, err := applyEffortToModel("cli:claude:claude-sonnet", cli, "xhigh")
	if err != nil || info.Ignored || info.Applied != "xhigh" || !info.Supported || info.Source != "cli_help" {
		t.Fatalf("claude effort apply wrong: %+v err=%v", info, err)
	}
	cp, ok := m2.(*cliChatModel)
	if !ok || cp.effort != "xhigh" || !cp.effortSet || cli.effort != "" {
		t.Fatalf("cli effort clone wrong: orig=%+v clone=%+v", cli, m2)
	}
	ag := &cliChatModel{id: "antigravity", model: "gemini"}
	m3, info3, err := applyEffortToModel("cli:antigravity:gemini", ag, "high")
	if err != nil || !info3.Ignored || info3.Supported || info3.Applied != "" || info3.Note == "" || m3 != ag {
		t.Fatalf("antigravity effort must be ignored: %+v err=%v", info3, err)
	}
}