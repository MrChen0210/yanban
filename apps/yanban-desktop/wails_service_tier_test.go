package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServiceTierHelpers(t *testing.T) {
	if got := normalizeServiceTierRequest(" FAST "); got != "fast" {
		t.Fatalf("fast normalize=%q", got)
	}
	for _, v := range []string{"", "standard", "auto", "default", "priority", "bogus"} {
		if got := normalizeServiceTierRequest(v); got != "" {
			t.Fatalf("%q should normalize to standard/empty, got %q", v, got)
		}
	}
	tiers := []serviceTierMeta{{ID: "priority", Name: "Fast", Description: "2x speed, increased usage"}, {ID: "batch", Name: "Batch"}}
	if got := serviceFastTierID(tiers); got != "priority" {
		t.Fatalf("fast tier id=%q", got)
	}
	if got := serviceFastTierID([]serviceTierMeta{{ID: "fast", Name: "Fast"}}); got != "fast" {
		t.Fatalf("fast id=%q", got)
	}
	if got := serviceFastTierID([]serviceTierMeta{{ID: "economy", Name: "Economy"}}); got != "" {
		t.Fatalf("no fast tier should be empty, got %q", got)
	}
	if got := cliServiceTierArgs("codex", "fast"); strings.Join(got, " ") != "--service-tier fast" {
		t.Fatalf("codex args=%v", got)
	}
	if got := cliServiceTierArgs("claude", "fast"); len(got) != 0 {
		t.Fatalf("claude must not get service-tier flag: %v", got)
	}
	if got := cliServiceTierArgs("codex", "standard"); len(got) != 0 {
		t.Fatalf("standard must not get flag: %v", got)
	}
}

func TestApplyServiceTierToModels(t *testing.T) {
	// Codex CLI：克隆携带 fast，不改原实例；其他 CLI 忽略。
	cli := &cliChatModel{id: "codex", model: "gpt-6.3-astra"}
	applied := applyServiceTierToModel(cli, "fast")
	gotCLI, ok := applied.(*cliChatModel)
	if !ok || gotCLI.serviceTier != "fast" || cli.serviceTier != "" || gotCLI == cli {
		t.Fatalf("codex cli clone wrong: orig=%+v clone=%+v", cli, applied)
	}
	if keep := applyServiceTierToModel(cli, "standard"); keep != cli {
		t.Fatalf("standard must keep same model")
	}
	claude := &cliChatModel{id: "claude", model: "sonnet"}
	if keep := applyServiceTierToModel(claude, "fast"); keep != claude {
		t.Fatalf("non-codex cli must ignore service tier")
	}

	// HTTP / Magpie：按模型元数据 Fast 档真实 id（priority）下发；没有 Fast 档忽略。
	base := &compatibleModel{name: "codex/gpt-6.3-astra", serviceTiers: []serviceTierMeta{{ID: "priority", Name: "Fast"}}}
	m2 := applyServiceTierToModel(base, "fast")
	cm, ok := m2.(*compatibleModel)
	if !ok || cm.serviceTier != "priority" || base.serviceTier != "" || cm == base {
		t.Fatalf("compatible clone wrong: base=%+v clone=%+v", base, m2)
	}
	// 先应用思考等级再应用 Fast：两边的字段都要保留。
	withEffort, _, err := applyEffortToModel("magpie:codex/gpt-6.3-astra", base, "xhigh")
	if err != nil {
		t.Fatal(err)
	}
	both := applyServiceTierToModel(withEffort, "fast").(*compatibleModel)
	if both.serviceTier != "priority" || both.reasoningEffort == "" {
		t.Fatalf("effort then service tier lost fields: %+v", both)
	}
	noFast := &compatibleModel{name: "workbuddy/kimi", serviceTiers: []serviceTierMeta{{ID: "economy", Name: "Economy"}}}
	if keep := applyServiceTierToModel(noFast, "fast"); keep != noFast {
		t.Fatalf("model without Fast tier must ignore")
	}
}

func TestServiceTierReachesHTTPBody(t *testing.T) {
	srv, reqs := chatProtoUpstream(t)
	input := []any{map[string]any{"role": "user", "content": "hi"}}
	for _, tc := range []struct {
		proto  cpProtocol
		suffix string
	}{
		{cpOpenAIChat, "/chat/completions"},
		{cpSystemOne, "/chat/completions"},
		{cpOpenAIResponses, "/v1/responses"},
	} {
		m := &compatibleModel{
			endpoint: srv.URL + "/v1", key: "test-key", name: "codex/gpt-6.3-astra", client: srv.Client(),
			effortProfile: "magpie",
			serviceTiers:  []serviceTierMeta{{ID: "priority", Name: "Fast", Description: "2x speed, increased usage"}},
		}
		m.withProtocol(tc.proto.key(), srv.URL+"/v1")
		// 标准（不传）不带 service_tier
		before := len(reqs())
		if _, e := m.chatRich(context.Background(), input, nil, true, func(cpDelta) error { return nil }); e != nil {
			t.Fatalf("%s standard chatRich: %v", tc.proto, e)
		}
		all := reqs()
		if len(all) <= before {
			t.Fatalf("%s no request captured", tc.proto)
		}
		if _, has := chatProtoLast(t, all, tc.suffix).Body["service_tier"]; has {
			t.Fatalf("%s standard request must not carry service_tier: %v", tc.proto, chatProtoLast(t, all, tc.suffix).Body)
		}
		// Fast：请求体顶层带 service_tier=priority（Fast 档真实 id）
		fast := applyServiceTierToModel(m, "fast").(*compatibleModel)
		if _, e := fast.chatRich(context.Background(), input, nil, true, func(cpDelta) error { return nil }); e != nil {
			t.Fatalf("%s fast chatRich: %v", tc.proto, e)
		}
		got := chatProtoLast(t, reqs(), tc.suffix).Body["service_tier"]
		if got != "priority" {
			t.Fatalf("%s fast body service_tier=%v want priority", tc.proto, got)
		}
	}
}

func TestCodexAndMagpieExposeServiceTierMetadata(t *testing.T) {
	// Codex CLI debug models 解析保留 service_tiers / additional_speed_tiers
	codexOut := `{"models":[
		{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","visibility":"list",
		 "service_tiers":[{"id":"priority","name":"Fast","description":"2x speed, increased usage"}],
		 "additional_speed_tiers":["fast"]},
		{"slug":"hidden-model","display_name":"Hidden","visibility":"hide","service_tiers":[{"id":"priority","name":"Fast"}]}
	]}`
	models := parseCodexModels(codexOut)
	if len(models) != 1 || models[0].ID != "gpt-6.3-astra" {
		t.Fatalf("parseCodexModels=%+v", models)
	}
	if len(models[0].ServiceTiers) != 1 || models[0].ServiceTiers[0].ID != "priority" || models[0].ServiceTiers[0].Name != "Fast" {
		t.Fatalf("codex service tiers missing: %+v", models[0].ServiceTiers)
	}
	if len(models[0].AdditionalSpeedTiers) != 1 || models[0].AdditionalSpeedTiers[0] != "fast" {
		t.Fatalf("codex additional speed tiers missing: %+v", models[0].AdditionalSpeedTiers)
	}

	// Magpie /v1/models：解析并透传 service_tiers 与 owned_by
	raw := `{"data":[{"id":"codex/gpt-6.3-astra","name":"GPT-6.3 Astra","display_name":"GPT-6.3 Astra","owned_by":"codex",
		"service_tiers":[{"id":"priority","name":"Fast","description":"2x speed, increased usage"}],"additional_speed_tiers":["fast"],
		"reasoning_levels":["low","high"]},
		{"id":"workbuddy/kimi","name":"Kimi","display_name":"Kimi","owned_by":"workbuddy"}]}`
	entries, ok := magpieParseModels([]byte(raw))
	if !ok || len(entries) != 2 {
		t.Fatalf("magpieParseModels=%v %+v", ok, entries)
	}
	var codexEntry magpieModelsEntry
	for _, e := range entries {
		if e.ID == "codex/gpt-6.3-astra" {
			codexEntry = e
		}
	}
	if len(codexEntry.ServiceTiers) != 1 || codexEntry.ServiceTiers[0].ID != "priority" || len(codexEntry.AdditionalSpeedTiers) != 1 || codexEntry.AdditionalSpeedTiers[0] != "fast" {
		t.Fatalf("magpie entry missing service tiers: %+v", codexEntry)
	}

	// 网关 probe 解析与 resolve：模型带 service_tiers，resolve 后 compatibleModel 能应用 Fast
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(raw))
			return
		}
		http.NotFound(w, r)
	}))
	defer up.Close()
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: up.URL + "/v1"}} }
	g.key = func() string { return "magpie" }
	st := g.status(context.Background(), true)
	if !st.Available || len(st.Models) != 2 {
		t.Fatalf("magpie status=%+v", st)
	}
	var codexModel magpieModel
	for _, m := range st.Models {
		if m.ID == "codex/gpt-6.3-astra" {
			codexModel = m
		}
	}
	if codexModel.OwnedBy != "codex" || len(codexModel.ServiceTiers) != 1 || codexModel.ServiceTiers[0].ID != "priority" {
		t.Fatalf("gateway model metadata wrong: %+v", codexModel)
	}
	resolved, err := g.resolve(context.Background(), "codex/gpt-6.3-astra")
	if err != nil {
		t.Fatal(err)
	}
	cm, ok := resolved.(*compatibleModel)
	if !ok || serviceFastTierID(cm.serviceTiers) != "priority" {
		t.Fatalf("resolved compatibleModel lost service tiers: %+v", resolved)
	}
	applied := applyServiceTierToModel(resolved, "fast").(*compatibleModel)
	if applied.serviceTier != "priority" {
		t.Fatalf("resolved model service tier=%q", applied.serviceTier)
	}

	// 目录（/migration/models 数据源）：Magpie 与 CLI 模型都带出 service_tiers / owned_by
	mgr := newCLIManager(t.TempDir(), func(string) (string, error) { return "", nil })
	mgr.cache = map[string]supportedCLI{}
	for _, s := range cliSpecs {
		mgr.cache[s.id] = supportedCLI{ID: s.id, Name: s.name, Models: []cliModel{}}
	}
	mgr.cache["codex"] = supportedCLI{ID: "codex", Name: "Codex CLI", Detected: true, Installed: true, Login: "logged_in", Usable: true,
		Models: []cliModel{{ID: "gpt-6.2-sol", Name: "GPT-6.2-Sol", ServiceTiers: models[0].ServiceTiers, AdditionalSpeedTiers: models[0].AdditionalSpeedTiers}}}
	mgr.cacheAt = time.Now()
	hub := newModelHub(nil, nil, g, mgr)
	cat := hub.catalog(context.Background(), false)
	foundMagpie, foundCLI := false, false
	for _, m := range cat.Models {
		if m.ID == "magpie:codex/gpt-6.3-astra" {
			foundMagpie = m.OwnedBy == "codex" && len(m.ServiceTiers) == 1 && m.ServiceTiers[0].ID == "priority" && len(m.AdditionalSpeedTiers) == 1
		}
		if m.ID == "cli:codex:gpt-6.2-sol" {
			foundCLI = len(m.ServiceTiers) == 1 && m.ServiceTiers[0].ID == "priority" && len(m.AdditionalSpeedTiers) == 1
		}
	}
	if !foundMagpie || !foundCLI {
		b, _ := json.Marshal(cat.Models)
		t.Fatalf("catalog missing service tier metadata: magpie=%v cli=%v models=%s", foundMagpie, foundCLI, b)
	}
}

func TestDelegationAndMiniTaskCarryServiceTier(t *testing.T) {
	// 子任务声明里的 service_tier 透传到模型输入；未声明（或不支持）保持空。
	ds := newDelegationService(filepath.Join(t.TempDir(), "delegation-runs.json"), nil)
	connected := map[string]bool{"root": true, "codex": true}
	ds.connected = func(context.Context) (map[string]bool, error) { return connected, nil }
	got := map[string]string{}
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		got[in.NodeID] = in.ServiceTier
		return delegationModelReply{Text: "ok"}, nil
	}
	req := delegationTaskRequest{
		Goal: "服务档位透传", MainModel: "root",
		Children: []delegationChildSpec{{Model: "codex", Prompt: "fast child", ServiceTier: "fast"}},
	}
	if _, e := ds.runTask(context.Background(), req); e != nil {
		t.Fatalf("runTask: %v", e)
	}
	if len(got) != 2 {
		t.Fatalf("calls=%v", got)
	}
	sawFast := false
	for id, st := range got {
		if id == "root" && st != "" {
			t.Fatalf("root without service_tier got %q", st)
		}
		if id != "root" && st == "fast" {
			sawFast = true
		}
	}
	if !sawFast {
		t.Fatalf("child service_tier not propagated: %v", got)
	}
	// 持久化结构 JSON 兼容：空 service_tier 不出现在序列化里。
	b, _ := json.Marshal(delegationNode{ID: "root"})
	if strings.Contains(string(b), "service_tier") {
		t.Fatalf("empty service_tier should be omitted: %s", b)
	}

	// 定时任务输入 JSON 可携带 service_tier（omitempty 兼容旧数据）。
	var task miniTaskSummary
	if err := json.Unmarshal([]byte(`{"task_id":"t1","thinking":"high","service_tier":"fast"}`), &task); err != nil {
		t.Fatal(err)
	}
	if task.ServiceTier != "fast" || task.Thinking != "high" {
		t.Fatalf("mini task decode=%+v", task)
	}
}
