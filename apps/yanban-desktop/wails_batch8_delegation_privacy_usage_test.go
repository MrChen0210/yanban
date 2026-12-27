package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBatch8DelegationDepthLimitsForwardingAndPersistence(t *testing.T) {
	dir := t.TempDir()
	ledgerPath := filepath.Join(dir, "delegation-runs.json")
	ds := newDelegationService(ledgerPath, nil)
	connected := map[string]bool{"root-model": true, "child-a": true, "child-b": true, "grand": true}
	ds.connected = func(context.Context) (map[string]bool, error) { return connected, nil }
	var calls []delegationModelInput
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		calls = append(calls, in)
		return delegationModelReply{Text: "out:" + in.NodeID, InputTokens: 10, OutputTokens: 5, UsageSource: "provider"}, nil
	}

	// 1) 层级封顶：主→子→孙合法；孙再派曾孙（depth=3）明确拒绝，且不调用模型。
	badReq := delegationTaskRequest{
		Goal: "完成研究", MainModel: "root-model",
		Children: []delegationChildSpec{{
			Model: "child-a", Prompt: "a",
			Children: []delegationChildSpec{{
				Model: "grand", Prompt: "g",
				Children: []delegationChildSpec{{Model: "grand", Prompt: "great"}},
			}},
		}},
	}
	if _, e := ds.runTask(context.Background(), badReq); e == nil || !strings.Contains(e.Error(), "max_depth_exceeded") {
		t.Fatalf("depth 3 should reject max_depth_exceeded: %v", e)
	}
	if len(calls) != 0 {
		t.Fatalf("rejected depth tree must not call models: %d", len(calls))
	}
	okReq := delegationTaskRequest{
		Goal: "完成研究", MainModel: "root-model",
		Children: []delegationChildSpec{{
			Model: "child-a", Prompt: "a",
			Children: []delegationChildSpec{{Model: "grand", Prompt: "g"}},
		}},
	}
	run, e := ds.runTask(context.Background(), okReq)
	if e != nil || run.Status != "completed" || len(run.Nodes) != 3 || run.Nodes[2].Depth != 2 || run.Nodes[2].Role != "grandchild" {
		t.Fatalf("valid depth 2 run wrong: run=%+v err=%v", run, e)
	}
	// 配置 max_depth=1 时，顶层深树和模型运行时请求孙模型都被拒绝。
	cfg, e := ds.setConfig(delegationConfig{MaxDepth: 1, MaxDispatches: 8, MaxTokens: 10000})
	if e != nil || cfg.MaxDepth != 1 {
		t.Fatalf("set config depth=1: %+v %v", cfg, e)
	}
	calls = nil
	if _, e := ds.runTask(context.Background(), okReq); e == nil || !strings.Contains(e.Error(), "max_depth_exceeded") {
		t.Fatalf("max_depth=1 tree should reject: %v", e)
	}
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		calls = append(calls, in)
		if in.NodeID == "root" {
			return delegationModelReply{Text: "root-plan", Children: []delegationChildSpec{{
				Model: "child-a", Prompt: "a",
				Children: []delegationChildSpec{{Model: "grand", Prompt: "g"}},
			}}}, nil
		}
		if in.Depth == 1 && in.NodeID != "root" {
			return delegationModelReply{Text: "child", Children: []delegationChildSpec{{Model: "grand", Prompt: "deep"}}}, nil
		}
		return delegationModelReply{Text: "leaf"}, nil
	}
	if _, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "runtime depth", MainModel: "root-model"}); e == nil || !strings.Contains(e.Error(), "max_depth_exceeded") {
		t.Fatalf("runtime depth beyond config=1 should reject: %v", e)
	}
	// 恢复 depth=2 与常规 mock
	_, _ = ds.setConfig(delegationConfig{MaxDepth: 2, MaxDispatches: 8, MaxTokens: 10000})
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		calls = append(calls, in)
		return delegationModelReply{Text: "out:" + in.NodeID, InputTokens: 10, OutputTokens: 5, UsageSource: "provider"}, nil
	}

	// 2) 未接通/未登录模型拒绝，不假派。
	calls = nil
	if _, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "x", MainModel: "not-connected"}); e == nil || !strings.Contains(e.Error(), "model_not_connected") {
		t.Fatalf("unconnected main should reject: %v", e)
	}
	if _, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "x", MainModel: "root-model", Children: []delegationChildSpec{{Model: "logged-out-cli", Prompt: "b"}}}); e == nil || !strings.Contains(e.Error(), "model_not_connected") {
		t.Fatalf("unconnected child should reject: %v", e)
	}
	if len(calls) != 0 {
		t.Fatalf("unconnected reject must not call models")
	}

	// 3) 派活数量与用量上限可配置、超限明确报错，并持久化配置。
	if _, e := ds.setConfig(delegationConfig{MaxDepth: 2, MaxDispatches: 2, MaxTokens: 10000}); e != nil {
		t.Fatal(e)
	}
	if _, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "x", MainModel: "root-model", Children: []delegationChildSpec{
		{Model: "child-a", Prompt: "1"}, {Model: "child-b", Prompt: "2"}, {Model: "grand", Prompt: "3"},
	}}); e == nil || !strings.Contains(e.Error(), "dispatch_limit_exceeded") {
		t.Fatalf("dispatch count limit: %v", e)
	}
	if _, e := ds.setConfig(delegationConfig{MaxDepth: 3}); e == nil || !strings.Contains(e.Error(), "invalid_args") {
		t.Fatalf("max_depth=3 invalid: %v", e)
	}
	// 运行时模型新增子任务也受数量上限约束
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		return delegationModelReply{Text: "plan", Children: []delegationChildSpec{
			{Model: "child-a", Prompt: "1"}, {Model: "child-b", Prompt: "2"}, {Model: "grand", Prompt: "3"},
		}}, nil
	}
	if _, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "x", MainModel: "root-model"}); e == nil || !strings.Contains(e.Error(), "dispatch_limit_exceeded") {
		t.Fatalf("runtime dispatch limit: %v", e)
	}
	// 用量上限（含可注入 usageStore 落账）：root 60+50=110 > max_tokens 100，明确报错并落账失败。
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	ds.usage = usage
	_, _ = ds.setConfig(delegationConfig{MaxDepth: 2, MaxDispatches: 8, MaxTokens: 100})
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		return delegationModelReply{Text: "expensive", InputTokens: 60, OutputTokens: 50, UsageSource: "provider"}, nil
	}
	usageRun, e := ds.runTask(context.Background(), delegationTaskRequest{Goal: "costly", TaskID: "task-usage-cap", MainModel: "root-model"})
	if e == nil || !strings.Contains(e.Error(), "usage_limit_exceeded") || usageRun.ErrorCode != "usage_limit_exceeded" || usageRun.TotalTokens != 110 {
		t.Fatalf("usage cap wrong: run=%+v err=%v", usageRun, e)
	}
	if evs, le := usage.list(10); le != nil || len(evs) != 1 || evs[0].Task != "task-usage-cap" || evs[0].Success || evs[0].ErrorKind != "usage_limit_exceeded" || evs[0].UsageSource != "provider" {
		t.Fatalf("delegation usage ledger wrong: %+v %v", evs, le)
	}
	// 新实例同路径恢复派活配置与运行记录
	dsReload := newDelegationService(ledgerPath, nil)
	if got := dsReload.getConfig(); got.MaxTokens != 100 || got.MaxDispatches != 8 || got.MaxDepth != 2 {
		t.Fatalf("delegation config not persisted: %+v", got)
	}
	if _, ok := dsReload.status("task-usage-cap"); !ok {
		t.Fatalf("delegation run not persisted")
	}

	// 4) 同层消息经父级转发，顺序严格单调；兄弟不直连。
	_, _ = ds.setConfig(delegationConfig{MaxDepth: 2, MaxDispatches: 8, MaxTokens: 10000})
	ds.usage = nil
	var mu sync.Mutex
	var gotByNode = map[string]delegationModelInput{}
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		mu.Lock()
		gotByNode[in.NodeID] = in
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		return delegationModelReply{Text: "result-" + in.NodeID, InputTokens: 2, OutputTokens: 3, UsageSource: "provider"}, nil
	}
	fwdRun, e := ds.runTask(context.Background(), delegationTaskRequest{
		Goal: "forward", TaskID: "task-forward", MainModel: "root-model",
		Children: []delegationChildSpec{
			{ID: "a", Model: "child-a", Prompt: "do a"},
			{ID: "b", Model: "child-b", Prompt: "do b"},
			{ID: "c", Model: "grand", Prompt: "do c"},
		},
	})
	if e != nil || fwdRun.Status != "completed" || fwdRun.Dispatched != 3 {
		t.Fatalf("forward run failed: run=%+v err=%v", fwdRun, e)
	}
	bIn := gotByNode["b"]
	if len(bIn.Messages) == 0 {
		t.Fatalf("child b got no forwarded message")
	}
	var relayed []delegationMessage
	for _, m := range bIn.Messages {
		if m.ViaParent {
			relayed = append(relayed, m)
		}
	}
	if len(relayed) != 1 || relayed[0].From != "a" || relayed[0].ForwardedBy != "root" || !strings.Contains(relayed[0].Content, "result-a") || relayed[0].Seq <= 0 {
		t.Fatalf("b received wrong relay: %+v", bIn.Messages)
	}
	cIn := gotByNode["c"]
	var cRelayed []delegationMessage
	for _, m := range cIn.Messages {
		if m.ViaParent {
			cRelayed = append(cRelayed, m)
		}
	}
	if len(cRelayed) != 2 || cRelayed[0].From != "a" || cRelayed[1].From != "b" ||
		cRelayed[0].ForwardedBy != "root" || cRelayed[1].ForwardedBy != "root" ||
		cRelayed[1].Seq <= cRelayed[0].Seq {
		t.Fatalf("c relay order wrong: %+v", cRelayed)
	}
	for i := 1; i < len(fwdRun.Forwards); i++ {
		if fwdRun.Forwards[i].Seq <= fwdRun.Forwards[i-1].Seq || !fwdRun.Forwards[i].ViaParent || fwdRun.Forwards[i].ForwardedBy != "root" {
			t.Fatalf("global forward seq/order wrong: %+v", fwdRun.Forwards)
		}
	}
	// 同层兄弟之间没有直连消息（所有转发 ViaParent=true 且 ForwardedBy=父节点）
	for _, f := range fwdRun.Forwards {
		if !f.ViaParent || f.ForwardedBy == f.From {
			t.Fatalf("sibling direct message detected: %+v", f)
		}
	}
}

func TestBatch8PrivacyAllOutboundPaths(t *testing.T) {
	origRedact := chatRedact
	defer func() { chatRedact = origRedact }()

	const phone, email, idcard, key = "13800138000", "alice@example.com", "11010519491231002X", "sk-abcdefghijklmnop"
	sensitive := "联系方式 " + phone + " " + email + " 身份证 " + idcard + " key " + key
	checkMasked := func(path, s string) {
		t.Helper()
		for _, raw := range []string{phone, email, idcard, key} {
			if strings.Contains(s, raw) {
				t.Fatalf("%s leaked raw sensitive value %q in %q", path, raw, s)
			}
		}
		if !strings.Contains(s, "[") || !strings.Contains(s, "_") {
			t.Fatalf("%s produced no local placeholders: %q", path, s)
		}
	}

	// 1) 聊天上游：外发为占位符、本地回复还原；脱敏失败拦截且不调用模型。
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.usage = &usageStore{path: filepath.Join(dir, "usage.json")}
	var mu sync.Mutex
	var sent []chatMessage
	modelCalls := 0
	chat.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		mu.Lock()
		modelCalls++
		sent = append([]chatMessage{}, msgs...)
		mu.Unlock()
		return msgs[len(msgs)-1].Content, nil
	})
	conv, e := chat.createConversation()
	if e != nil {
		t.Fatal(e)
	}
	c, e := chat.performSend(context.Background(), chatRequest{Action: "send", ID: conv.ID, Model: "compatible", Text: sensitive, Task: "task-chat-pii"})
	if e != nil {
		t.Fatalf("chat send: %v", e)
	}
	var joined strings.Builder
	for _, m := range sent {
		joined.WriteString(m.Content)
		joined.WriteString("\n")
	}
	checkMasked("chat upstream", joined.String())
	if len(c.Messages) < 2 || !strings.Contains(c.Messages[len(c.Messages)-1].Content, phone) {
		t.Fatalf("chat local restore failed: %+v", c.Messages)
	}
	// 本地占位符映射只存在内存，不应落盘为 mapping 结构（用户会话正文按既有契约保留原文）。
	// 聊天脱敏失败拦截：模型不被调用，返回明确错误，usage 记 redact_failed。
	beforeCalls := modelCalls
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("boom") }
	if _, e := chat.performSend(context.Background(), chatRequest{Action: "send", ID: conv.ID, Model: "compatible", Text: "再试 13800138000"}); !errors.Is(e, errChatRedact) {
		t.Fatalf("chat redaction failure not blocked: %v", e)
	}
	if modelCalls != beforeCalls {
		t.Fatalf("model called despite redaction failure")
	}
	chatRedact = origRedact

	// 2) 记忆同步 & 协作同步：外发占位符，脱敏失败不调用 syncPush；本地文件不留 mapping。
	memPath := filepath.Join(dir, "shared-memory.json")
	mem := &sharedMemory{path: memPath}
	if _, _, e := mem.write("desktop", sensitive); e != nil {
		t.Fatal(e)
	}
	var outboundMem []memoryEntry
	mem.syncPush = func(entries []memoryEntry) error {
		outboundMem = append([]memoryEntry{}, entries...)
		return nil
	}
	if _, e := mem.syncNow(); e != nil {
		t.Fatalf("memory sync: %v", e)
	}
	if len(outboundMem) == 0 {
		t.Fatalf("memory syncPush not called")
	}
	checkMasked("memory sync", outboundMem[0].Text)
	memRaw, _ := os.ReadFile(memPath)
	if strings.Contains(string(memRaw), "mapping") || strings.Contains(string(memRaw), "byValue") {
		t.Fatalf("memory mapping leaked to disk")
	}
	beforeMemPush := len(outboundMem)
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("boom") }
	if _, _, e := mem.write("desktop", "新秘密 13800138000"); !errors.Is(e, errPrivacyRedactionFailed) {
		t.Fatalf("memory write redaction failure not blocked: %v", e)
	}
	chatRedact = origRedact
	mem.syncPush = func(entries []memoryEntry) error { outboundMem = append(outboundMem, entries...); return nil }
	// 协作同步路径（已有批次测试也覆盖，这里补一条外发样本断言）
	room := &roomMessages{path: filepath.Join(dir, "room-messages.json"), owner: "desktop-owner"}
	roomPath := room.path
	_ = os.WriteFile(roomPath, []byte(`[{"message":{"seq":1,"sender":"desktop-owner","name":"主人","to":"","text":"`+sensitive+`","created":"2026-12-27T00:00:00Z"},"operation":"op-1"}]`), 0600)
	var outboundRoom []roomSyncItem
	room.syncPush = func(items []roomSyncItem) error { outboundRoom = append(outboundRoom, items...); return nil }
	if _, e := room.syncNow(); e != nil {
		t.Fatalf("room sync: %v", e)
	}
	if len(outboundRoom) == 0 {
		t.Fatalf("room syncPush not called")
	}
	checkMasked("collab sync", outboundRoom[0].Text)
	_ = beforeMemPush

	// 3) 连接器外发：自由文本字段占位符、本地结果还原；脱敏失败拦截不发网络。
	var formTitle string
	serverHits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverHits++
		_ = r.ParseForm()
		formTitle = r.Form.Get("title")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ret":0,"data":{"echo":%q}}`, formTitle)
	}))
	defer srv.Close()
	cs := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }, httpClient: srv.Client(), tencentDocsAPIBase: srv.URL}
	if w := connectorCall(t, cs, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-1","open_id":"open-1","access_token":"token-1"}}`); w.Code != 200 {
		t.Fatalf("configure tencent-docs: %d %s", w.Code, w.Body)
	}
	args, _ := jsonMarshal(map[string]any{"title": "报告" + phone, "type": "doc"})
	enableFixtureConnector(t, cs, "tencent-docs")
	resp, e := cs.executeTool(context.Background(), "tencent-docs", "create_doc", args)
	if e != nil || resp["status"] != "executed" {
		t.Fatalf("connector execute: %+v %v", resp, e)
	}
	checkMasked("connector outbound", formTitle)
	// 上游回显占位符，本地结果应还原为原值
	echo := fmt.Sprint(resp["result"])
	if !strings.Contains(echo, phone) {
		t.Fatalf("connector local restore failed: %q", echo)
	}
	if resp["args_redacted"] != true {
		t.Fatalf("connector missing args_redacted flag: %+v", resp)
	}
	// 脱敏失败拦截，不发网络
	hitsBefore := serverHits
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("boom") }
	failResp, _ := cs.executeTool(context.Background(), "tencent-docs", "create_doc", args)
	chatRedact = origRedact
	if failResp["status"] != "failed" || failResp["reason"] != "privacy_redaction_failed" || failResp["executed"] != false || serverHits != hitsBefore {
		t.Fatalf("connector privacy failure not blocked: %+v hits=%d/%d", failResp, serverHits, hitsBefore)
	}

	// 4) 浏览器回填：脱敏输出；失败明确拒绝原文。
	masked, redacted, e := browserRedactOutput("页面含手机号 " + phone + " 邮箱 " + email)
	if e != nil || !redacted {
		t.Fatalf("browser redact: %v %v", e, redacted)
	}
	checkMasked("browser output", masked)
	chatRedact = func(string) (string, map[string]string, error) { return "", nil, errors.New("boom") }
	if out, _, e := browserRedactOutput("页面 " + phone); e == nil || strings.Contains(out, phone) {
		t.Fatalf("browser redaction failure not blocked: %q %v", out, e)
	}
	chatRedact = origRedact

	// 5) 专家团模型外发 + 落盘预览：模型输入为占位符，预览中敏感原值被脱敏。
	eco, chat2, win, _ := newBatch5TeamEco(t)
	mustEcoAction(t, eco, "save_expert_team", `{"team":{"id":"batch8-pii-team","name":"隐私测试团","members":[{"expert_id":"hydrogeochemistry"}]}}`)
	var teamSent []chatMessage
	chat2.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		teamSent = append([]chatMessage{}, msgs...)
		return "成员回复含手机号 " + phone, nil
	})
	rep := mustEcoAction(t, eco, "start_expert_team", `{"team_id":"batch8-pii-team","goal":"联系 `+phone+` 和 `+email+`","request_id":"batch8-pii-req","timeout_seconds":20}`)
	runID := rep["team_run_id"].(string)
	tr := waitTeamRunStatus(t, win, runID, true, 5*time.Second)
	var teamJoined strings.Builder
	for _, m := range teamSent {
		teamJoined.WriteString(m.Content)
		teamJoined.WriteString("\n")
	}
	checkMasked("team model outbound", teamJoined.String())
	for _, m := range tr.Members {
		if strings.Contains(m.ResultPreview, phone) || strings.Contains(m.Error, phone) {
			t.Fatalf("team persisted preview/error leaked PII: %+v", m)
		}
	}
	// 6) 错误/日志脱敏辅助：密钥与 PII 都不出现原文。
	sanitized := privacySanitizeMessage("token=sk-abcdefghijklmnop 手机号 "+phone+" 邮箱 "+email, "sk-abcdefghijklmnop")
	checkMasked("error sanitize", sanitized)
	if strings.Contains(sanitized, "sk-abcdefghijklmnop") {
		t.Fatalf("error sanitize leaked secret: %q", sanitized)
	}
}

func TestBatch8DelegationRealMagpie(t *testing.T) {
	if os.Getenv("YANBAN_REAL_E2E") != "1" {
		t.Skip("set YANBAN_REAL_E2E=1 to run real Magpie delegation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	magpie := newMagpieGateway()
	st := magpie.status(ctx, true)
	if !st.Available || len(st.Models) == 0 {
		t.Fatalf("Magpie gateway not available for real delegation: err=%s", st.Error)
	}
	hub := newModelHub(nil, nil, magpie, nil)
	ds := newDelegationService(filepath.Join(t.TempDir(), "delegation.json"), hub)
	modelID := "magpie:" + st.Models[0].ID
	run, e := ds.runTask(ctx, delegationTaskRequest{
		TaskID: "batch8-real-magpie", Goal: "请只回复四个字：派活连通", MainModel: modelID,
		Children: []delegationChildSpec{{ID: "sub", Model: modelID, Prompt: "请只回复四个字：子模型连通"}},
	})
	if e != nil || run.Status != "completed" || len(run.Nodes) != 2 || run.Dispatched != 1 {
		t.Fatalf("real Magpie delegation failed: run=%+v err=%v", run, e)
	}
	for _, n := range run.Nodes {
		if strings.TrimSpace(n.Output) == "" {
			t.Fatalf("real model node %s returned empty output", n.ID)
		}
	}
	t.Logf("DELEGATION_REAL main_model=%s nodes=%d dispatched=%d total_tokens=%d usage_source=%s root_output=%q child_output=%q",
		modelID, len(run.Nodes), run.Dispatched, run.TotalTokens, run.UsageSource,
		run.Nodes[0].Output, run.Nodes[1].Output)
}

func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}
