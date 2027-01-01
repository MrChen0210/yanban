package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newDelegationPolicyEnv(t *testing.T) (*ecosystemService, *delegationService, string) {
	t.Helper()
	eco, _, _, _, _, dir := newTestEcosystem(t)
	eco.artifacts = &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	ds := eco.delegationServiceValue()
	ds.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"root-m": true, "child-m": true}, nil
	}
	return eco, ds, dir
}

func TestDelegateTaskChildPolicyWorkdirAndTaskScope(t *testing.T) {
	eco, ds, _ := newDelegationPolicyEnv(t)
	var mu sync.Mutex
	var inputs []delegationModelInput
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		mu.Lock()
		inputs = append(inputs, in)
		mu.Unlock()
		if in.NodeID == "root" {
			return delegationModelReply{Text: "总控计划", InputTokens: 2, OutputTokens: 2, UsageSource: "provider"}, nil
		}
		return delegationModelReply{Text: "子结果", InputTokens: 2, OutputTokens: 2, UsageSource: "provider"}, nil
	}
	wantDir := filepath.Clean("D:/research/lab")
	wantSub := filepath.Clean("D:/research/lab/sub")
	body := `{"goal":"整理文献","main_model":"root-m","permission":"confirm","workdir":"D:/research/lab","children":[
		{"id":"c1","model":"child-m","prompt":"只读核对","permission":"readonly"},
		{"id":"c2","model":"child-m","prompt":"写报告","workdir":"D:/research/lab/sub","agent":"claude"}]}`
	v, e := ecoAction(t, eco, "delegate_task", body)
	if e != nil {
		t.Fatalf("delegate_task: %v", e)
	}
	raw, _ := json.Marshal(v)
	var out struct {
		OK  bool          `json:"ok"`
		Run delegationRun `json:"run"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !out.OK {
		t.Fatalf("response: %v %s", err, raw)
	}
	if out.Run.Permission != permReadonly || out.Run.Workdir != wantDir {
		t.Fatalf("run-level policy should be strictest permission + root workdir: %+v", out.Run)
	}
	byID := map[string]delegationNode{}
	for _, n := range out.Run.Nodes {
		byID[n.ID] = n
	}
	if n := byID["root"]; n.Permission != permReadonly || n.Workdir != wantDir {
		t.Fatalf("root node policy: %+v", n)
	}
	if n := byID["c1"]; n.Permission != permReadonly || n.Workdir != wantDir || n.Agent != "" {
		t.Fatalf("c1 node policy: %+v", n)
	}
	if n := byID["c2"]; n.Permission != permReadonly || n.Workdir != wantSub || n.Agent != "claude" {
		t.Fatalf("c2 node policy: %+v", n)
	}

	mu.Lock()
	var c1, c2 *delegationModelInput
	for i := range inputs {
		switch inputs[i].NodeID {
		case "c1":
			c1 = &inputs[i]
		case "c2":
			c2 = &inputs[i]
		}
	}
	mu.Unlock()
	if c1 == nil || c1.Permission != permReadonly || c1.Workdir != wantDir || c1.Agent != "" {
		t.Fatalf("c1 model input policy: %+v", c1)
	}
	if c2 == nil || c2.Permission != permReadonly || c2.Workdir != wantSub || c2.Agent != "claude" {
		t.Fatalf("c2 model input policy: %+v", c2)
	}
	sys := ""
	if c2 != nil {
		for _, m := range c2.Messages {
			if m.Role == "system" {
				sys += m.Content
			}
		}
	}
	for _, want := range []string{"【任务执行策略】", "只读", wantSub, "执行器：claude"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("policy context missing %q: %s", want, sys)
		}
	}

	st, e := eco.loadStateLocked()
	if e != nil {
		t.Fatal(e)
	}
	sc, ok := st.TaskScopes[out.Run.TaskID]
	if !ok || sc.Permission != permReadonly || sc.Workdir != wantDir {
		t.Fatalf("task execution scope should carry strictest permission and workdir: %+v", sc)
	}
}

func TestDelegateTaskRejectsInvalidPolicyAndKeepsDefault(t *testing.T) {
	eco, ds, _ := newDelegationPolicyEnv(t)
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		return delegationModelReply{Text: "ok", InputTokens: 1, OutputTokens: 1, UsageSource: "provider"}, nil
	}
	cases := []struct{ body, want string }{
		{`{"goal":"x","main_model":"root-m","permission":"root"}`, "invalid_permission"},
		{`{"goal":"x","main_model":"root-m","children":[{"model":"child-m","prompt":"x","permission":"super"}]}`, "invalid_permission"},
		{`{"goal":"x","main_model":"root-m","children":[{"model":"child-m","prompt":"x","agent":"nope"}]}`, "invalid_agent"},
		{`{"goal":"x","main_model":"root-m","workdir":"` + strings.Repeat("a", 520) + `"}`, "invalid_workdir"},
	}
	for _, tc := range cases {
		if _, e := ecoAction(t, eco, "delegate_task", tc.body); e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatalf("%s: want %s got %v", tc.body, tc.want, e)
		}
	}
	if permissionStrictest(permAllowAll, permReadonly) != permReadonly ||
		permissionStrictest(permAsk, permAllowAll) != permAsk ||
		permissionStrictest("confirm", "full") != permAsk ||
		permissionStrictest("full", "allow_all") != permAllowAll {
		t.Fatalf("permissionStrictest mapping wrong")
	}

	// 不带策略字段的老请求：任务级权限沿用全局默认（allow_all），workdir 为空。
	v, e := ecoAction(t, eco, "delegate_task", `{"goal":"老请求","main_model":"root-m"}`)
	if e != nil {
		t.Fatalf("legacy delegate_task: %v", e)
	}
	raw, _ := json.Marshal(v)
	var out struct {
		OK  bool          `json:"ok"`
		Run delegationRun `json:"run"`
	}
	if json.Unmarshal(raw, &out) != nil || !out.OK || out.Run.Permission != permAllowAll || out.Run.Workdir != "" {
		t.Fatalf("legacy run policy: %s", raw)
	}
}
