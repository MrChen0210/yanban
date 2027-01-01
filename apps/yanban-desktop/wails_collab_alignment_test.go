package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func alignmentControllerFixture(t *testing.T, members map[string]string) (*roomPairController, *roomMessages, *ecosystemService, roomActor) {
	t.Helper()
	dir := t.TempDir()
	fake := &roomFakeRelay{}
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	c := newRoomPairController(fake, room, func(roomPairBinding, bool) error { return nil })
	c.gate = &roomGate{path: filepath.Join(dir, "gate.json")}
	room.gate = c.gate
	if c.reg.routes == nil {
		c.reg.routes = map[string]roomApprovalEntry{}
	}
	for id, name := range members {
		c.reg.routes[id] = roomApprovalEntry{id: id, name: name, state: "bound"}
		c.routes[id] = roomPairBinding{
			ID: id, Name: name, Hash: strings.Repeat("a", 64), Box: strings.Repeat("b", 32),
			Expires: time.Now().Add(24 * time.Hour),
		}
	}
	eco, _, _, _, _, _ := newTestEcosystem(t)
	room.eco = eco
	c.ecosystem = eco
	return c, room, eco, roomActor{ID: "desktop-owner", Owner: true}
}

func postRoomJSON(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestCollabApprovalDecideOverviewAndRelevance(t *testing.T) {
	c, room, eco, _ := alignmentControllerFixture(t, map[string]string{"asst-muse": "Muse", "asst-dot": "Dot"})
	approveArgs := json.RawMessage(`{"expert_id":"hydrogeochemistry"}`)
	pending, err := eco.approvals.CreateFor("ecosystem_action", "Muse", "desktop", "", "select_expert", approveArgs, permAsk)
	if err != nil {
		t.Fatal(err)
	}
	// 无关成员/定时任务审批不得混入房间 overview。
	if _, e := eco.approvals.CreateFor("ecosystem_action", "陌生人", "desktop", "", "select_expert", approveArgs, permAsk); e != nil {
		t.Fatal(e)
	}
	if _, e := eco.approvals.CreateFor("scheduled_task", "scheduler", "sched-1", "", "schedule_run", json.RawMessage(`{"schedule_id":"sched-1"}`), permAsk); e != nil {
		t.Fatal(e)
	}
	overview := func() map[string]any {
		w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"overview"}`)
		if w.Code != 200 {
			t.Fatalf("overview: %d %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ov := overview()
	rows, ok := ov["approvals"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("overview approvals should include only room member approval: %#v", ov["approvals"])
	}
	row := rows[0].(map[string]any)
	if row["id"] != pending.ID || row["approval_id"] != pending.ID || row["status"] != "pending" ||
		row["requester"] != "Muse" || row["title"] == "" || row["reason"] == "" || row["ts_ms"] == nil {
		t.Fatalf("approval row fields wrong: %#v", row)
	}
	// 批准：真实执行 select_expert，状态为 approved，overview 立即移除。
	w := postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+pending.ID+`","allow":true}`)
	if w.Code != 200 {
		t.Fatalf("approval_decide approve: %d %s", w.Code, w.Body.String())
	}
	var dec map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &dec)
	if dec["ok"] != true || dec["approval_id"] != pending.ID || dec["allow"] != true || dec["status"] != "approved" {
		t.Fatalf("approve response wrong: %s", w.Body.String())
	}
	eco.mu.Lock()
	st, stErr := eco.loadStateLocked()
	eco.mu.Unlock()
	if stErr != nil || st.Selection.ExpertID != "hydrogeochemistry" {
		t.Fatalf("approved action did not really execute: expert=%q err=%v", st.Selection.ExpertID, stErr)
	}
	ov = overview()
	rows, ok = ov["approvals"].([]any)
	if !ok || len(rows) != 0 {
		t.Fatalf("approved approval should disappear and be empty array: %#v", ov["approvals"])
	}
	// 重复决定 → 409 approval_not_pending；不存在 → 404；缺 id → 400。
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+pending.ID+`","allow":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"error_code":"approval_not_pending"`) {
		t.Fatalf("repeat decide should 409 approval_not_pending: %d %s", w.Code, w.Body.String())
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"appr-missing","allow":true}`)
	if w.Code != 404 || !strings.Contains(w.Body.String(), `"error_code":"approval_not_found"`) {
		t.Fatalf("missing approval should 404 approval_not_found: %d %s", w.Code, w.Body.String())
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","allow":true}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"error_code":"invalid_approval_id"`) {
		t.Fatalf("empty approval id should 400: %d %s", w.Code, w.Body.String())
	}
	// 拒绝：不执行，后续 overview 同样移除。
	denyRec, err := eco.approvals.CreateFor("ecosystem_action", "Muse", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	if err != nil {
		t.Fatal(err)
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+denyRec.ID+`","allow":false}`)
	if w.Code != 200 {
		t.Fatalf("deny: %d %s", w.Code, w.Body.String())
	}
	dec = map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &dec)
	if dec["ok"] != true || dec["status"] != "rejected" || dec["allow"] != false {
		t.Fatalf("deny response wrong: %s", w.Body.String())
	}
	eco.mu.Lock()
	st, _ = eco.loadStateLocked()
	eco.mu.Unlock()
	if st.Selection.ExpertID != "hydrogeochemistry" {
		t.Fatalf("denied approval must not execute: expert=%q", st.Selection.ExpertID)
	}
	ov = overview()
	if rows, ok = ov["approvals"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("denied approval should disappear: %#v", ov["approvals"])
	}
}

func TestCollabHiddenEventsResultEditedAndProgress(t *testing.T) {
	c, room, eco, _ := alignmentControllerFixture(t, map[string]string{"asst-a": "助理A", "asst-b": "助理B"})
	overview := func() map[string]any {
		w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"overview"}`)
		if w.Code != 200 {
			t.Fatalf("overview: %d %s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	assertNoInternalMessages := func(ov map[string]any) {
		msgs, _ := ov["messages"].([]any)
		for _, raw := range msgs {
			m := raw.(map[string]any)
			if m["hidden"] == true {
				t.Fatalf("overview leaked hidden message: %#v", m)
			}
			if k, _ := m["kind"].(string); k == "wake" || k == "pass" || k == "edit" || k == "stop" || k == "process" || k == "system" {
				t.Fatalf("overview leaked internal event kind=%s: %#v", k, m)
			}
		}
	}
	// 1) 主人发起任务 → 生成进度骨架（lead/items/bots 齐备）。
	w := postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"send","operation":"op-task-1","text":"@助理A @助理B 一起梳理地下水氟迁移","mentions":["助理A","助理B"],"mention_all":false,"mode":""}`)
	if w.Code != 200 {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
	var sent roomMessageView
	_ = json.Unmarshal(w.Body.Bytes(), &sent)
	ov := overview()
	if ov["progress"] == nil {
		t.Fatal("progress should be generated after owner task")
	}
	prog := ov["progress"].(map[string]any)
	if !strings.Contains(prog["goal"].(string), "梳理地下水氟") || prog["lead"] != "助理A" || prog["status"] != "running" {
		t.Fatalf("progress skel wrong: %#v", prog)
	}
	if items, _ := prog["items"].([]any); len(items) != 2 {
		t.Fatalf("progress items should cover two members: %#v", prog["items"])
	} else {
		for _, raw := range items {
			it := raw.(map[string]any)
			owners := it["owners"].([]any)
			if len(owners) != 1 || (owners[0] != "助理A" && owners[0] != "助理B") {
				t.Fatalf("item owners wrong: %#v", it)
			}
			if it["status"] == "active" && (it["topic"] == "" || it["topic"] == nil) {
				t.Fatalf("active progress item should carry discussion topic: %#v", it)
			}
		}
	}
	if bots, _ := prog["bots"].([]any); len(bots) != 2 {
		t.Fatalf("progress bots should list two members: %#v", prog["bots"])
	}
	if rules, _ := ov["rules"].(string); !strings.Contains(rules, "result:true") || !strings.Contains(rules, "不要 @主人") {
		t.Fatalf("overview should carry collab rules: %#v", ov["rules"])
	}

	// 2) ProcessOnly 过程消息：隐藏，不进入 overview 气泡。
	if _, e := room.sendRich(roomActor{ID: "asst-a"}, roomSendInput{
		Operation: "proc-1", Text: "正在核对数据", ProcessOnly: true,
		Process: &roomProcess{Summary: "读取文献中"},
	}); e != nil {
		t.Fatal(e)
	}
	ov = overview()
	assertNoInternalMessages(ov)

	// 3) 挂起审批 → progress.status=awaiting_approval；拒绝后恢复 running。
	appr, err := eco.approvals.CreateFor("ecosystem_action", "助理A", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	if err != nil {
		t.Fatal(err)
	}
	ov = overview()
	if prog = ov["progress"].(map[string]any); prog["status"] != "awaiting_approval" {
		t.Fatalf("progress should await approval: %#v", prog)
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+appr.ID+`","allow":false}`)
	if w.Code != 200 {
		t.Fatalf("deny approval: %d %s", w.Code, w.Body.String())
	}
	ov = overview()
	if prog = ov["progress"].(map[string]any); prog["status"] != "running" {
		t.Fatalf("progress should return to running after denial: %#v", prog)
	}

	// 4) 主人编辑消息：原消息 edited=true；edit 事件隐藏且不出现在 overview。
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"edit","seq":1,"text":"@助理A @助理B 梳理地下水氟迁移与风险","mentions":["助理A","助理B"],"mention_all":false}`)
	if w.Code != 200 {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	var edited roomMessageView
	_ = json.Unmarshal(w.Body.Bytes(), &edited)
	if !edited.Edited || edited.Result {
		t.Fatalf("edited message view wrong: %+v", edited)
	}
	ov = overview()
	assertNoInternalMessages(ov)
	foundEdited := false
	for _, raw := range ov["messages"].([]any) {
		m := raw.(map[string]any)
		if m["seq"] == float64(1) {
			foundEdited = m["edited"] == true && strings.Contains(m["text"].(string), "与风险")
		}
	}
	if !foundEdited {
		t.Fatalf("overview should expose edited original message: %#v", ov["messages"])
	}
	rawEdit, _ := json.Marshal(edited)
	if !strings.Contains(string(rawEdit), `"edited":true`) {
		t.Fatalf("message view JSON missing edited:true: %s", rawEdit)
	}

	// 5) [PASS] 不进入 overview，且成员列表看不到他人 PASS。
	mcp := roomMCP{room: room, memberIDs: room.memberIDs}
	if _, e := mcp.invoke("asst-b", "req-pass", "collab_message_send", json.RawMessage(`{"text":"[PASS]"}`)); e != nil {
		t.Fatal(e)
	}
	ov = overview()
	assertNoInternalMessages(ov)
	// 内部拉取仍能读到 wake/edit/stop 等隐藏事件（游标不错位）。
	page, e := room.page(roomActor{ID: "asst-a"}, 0)
	if e != nil {
		t.Fatal(e)
	}
	kinds := map[string]bool{}
	for _, m := range page.Messages {
		kinds[m.Kind] = true
	}
	if !kinds["edit"] || !kinds["process"] {
		t.Fatalf("internal page should still deliver hidden edit/process events: %+v", kinds)
	}

	// 6) 单人结果汇报 result:true 发给主人，不唤醒其他助理；进度全部完成 → done。
	v, e := mcp.invoke("asst-a", "req-result", "collab_message_send",
		json.RawMessage(`{"text":"@主人 任务已完成：已梳理文献并输出结论","result":true}`))
	if e != nil {
		t.Fatal(e)
	}
	wire := v.(map[string]any)["message"].(roomWire)
	if !wire.Result || wire.To != "Owner" || wire.Kind != "" || wire.Hidden {
		t.Fatalf("result message wire wrong: %+v", wire)
	}
	rawRes, _ := json.Marshal(wire)
	if !strings.Contains(string(rawRes), `"result":true`) {
		t.Fatalf("result message JSON missing result:true: %s", rawRes)
	}
	ov = overview()
	assertNoInternalMessages(ov)
	foundResult := false
	for _, raw := range ov["messages"].([]any) {
		m := raw.(map[string]any)
		if m["result"] == true && strings.Contains(m["text"].(string), "任务已完成") {
			foundResult = true
		}
	}
	if !foundResult {
		t.Fatalf("overview missing result message: %#v", ov["messages"])
	}
	prog = ov["progress"].(map[string]any)
	if prog["status"] != "done" {
		t.Fatalf("progress should be done after both members finished: %#v", prog)
	}
	for _, raw := range prog["items"].([]any) {
		if raw.(map[string]any)["status"] != "done" {
			t.Fatalf("all progress items should be done: %#v", prog["items"])
		}
	}

	// 7) stop_all：内部 stop 事件隐藏、进度 stopped；内部仍保留 stop 事件。
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"send","operation":"op-task-2","text":"@助理A 继续核查边界条件","mentions":["助理A"],"mention_all":false,"mode":""}`)
	if w.Code != 200 {
		t.Fatalf("send task2: %d %s", w.Code, w.Body.String())
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration", `{"action":"stop_all"}`)
	if w.Code != 200 {
		t.Fatalf("stop_all: %d %s", w.Code, w.Body.String())
	}
	ov = overview()
	assertNoInternalMessages(ov)
	if prog = ov["progress"].(map[string]any); prog["status"] != "stopped" {
		t.Fatalf("progress should be stopped after stop_all: %#v", prog)
	}
	_, all, e := room.recent(100)
	if e != nil {
		t.Fatal(e)
	}
	stopHidden := false
	for _, v := range all {
		if v.Message.Kind == "stop" && v.Message.Hidden {
			stopHidden = true
		}
	}
	if !stopHidden {
		t.Fatal("stop event should remain internally with hidden=true")
	}
	_ = sent
}

func TestCollabMultiRecipientCheckboxScheduling(t *testing.T) {
	c, room, _, _ := alignmentControllerFixture(t, map[string]string{"asst-a": "助理A", "asst-b": "助理B"})
	post := func(body string) *httptest.ResponseRecorder {
		return postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration", body)
	}
	turnState := func() map[string]string {
		view, e := room.stateView()
		if e != nil {
			t.Fatal(e)
		}
		out := map[string]string{}
		for _, t := range view.Turns {
			out[t.Member] = t.State
		}
		return out
	}
	// 只勾 助理B（正文不含 @）：仅 助理B working，助理A idle 且收不到工作单。
	w := post(`{"action":"send","operation":"op-only-b","text":"请处理一下","mentions":["助理B"],"mention_all":false,"mode":""}`)
	if w.Code != 200 {
		t.Fatalf("send only B: %d %s", w.Code, w.Body.String())
	}
	st := turnState()
	if st["助理B"] != "working" || st["助理A"] != "idle" {
		t.Fatalf("only selected member should be working: %+v", st)
	}
	pageA, _ := room.page(roomActor{ID: "asst-a"}, 0)
	for _, m := range pageA.Messages {
		if m.Text == "请处理一下" {
			t.Fatal("unselected member must not receive directed work")
		}
	}
	pageB, _ := room.page(roomActor{ID: "asst-b"}, 0)
	found := false
	for _, m := range pageB.Messages {
		if m.Text == "请处理一下" && len(m.Mentions) == 1 && m.Mentions[0] == "asst-b" {
			found = true
		}
	}
	if !found {
		t.Fatalf("selected member should receive directed work: %+v", pageB.Messages)
	}
	// 勾选两位：同时进入 working。
	w = post(`{"action":"send","operation":"op-both","text":"两位一起看","mentions":["助理A","助理B"],"mention_all":false,"mode":""}`)
	if w.Code != 200 {
		t.Fatalf("send both: %d %s", w.Code, w.Body.String())
	}
	st = turnState()
	if st["助理A"] != "working" || st["助理B"] != "working" {
		t.Fatalf("both selected members should work in parallel: %+v", st)
	}
	// 全选 mention_all=true 且 mentions=[] → 所有 bound 成员均为 working。
	w = post(`{"action":"send","operation":"op-all","text":"全体继续","mentions":[],"mention_all":true,"mode":""}`)
	if w.Code != 200 {
		t.Fatalf("send mention_all: %d %s", w.Code, w.Body.String())
	}
	st = turnState()
	if st["助理A"] != "working" || st["助理B"] != "working" {
		t.Fatalf("mention_all should wake all bound members: %+v", st)
	}
	// 工具描述/规则不再暗示所有成员都必须回复，并暴露 result 参数。
	var sendTool map[string]any
	for _, tl := range pairingMCPTools() {
		if tl["name"] == "collab_message_send" {
			sendTool = tl
		}
	}
	if sendTool == nil {
		t.Fatal("collab_message_send tool missing")
	}
	desc := sendTool["description"].(string)
	if strings.Contains(desc, "所有成员均需回复") || !strings.Contains(desc, "只在你收到 @ 或处于当前工作轮次时回复") || !strings.Contains(desc, "result=true") {
		t.Fatalf("collab_message_send description not aligned: %s", desc)
	}
	schema := sendTool["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	if props["mentions"] == nil || props["result"] == nil {
		t.Fatalf("collab_message_send schema missing mentions/result: %#v", props)
	}
	out, e := c.collabStatus("desktop-owner")
	if e != nil {
		t.Fatal(e)
	}
	if rules, _ := out.(map[string]any)["rules"].(string); !strings.Contains(rules, "只在你收到 @ 或处于当前工作轮次时回复") {
		t.Fatalf("collabStatus rules missing reply scope rule: %#v", out)
	}
}

func TestModelContextWindowCapAndDelegationContextWindow(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[
			{"id":"demo","name":"Demo","context_window":1000000,"max_input_tokens":900000,"supported_context_windows":[1000000,200000],"reasoning_levels":["low","high"]},
			{"id":"small","name":"Small","context_window":100000},
			{"id":"free","name":"Free","context_window":8000,"reasoning_levels":["low","high"]}
		]}`)
	}))
	defer upstream.Close()
	gw := newMagpieGateway()
	gw.key = func() string { return "" }
	gw.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: upstream.URL + "/v1"}} }
	hub := newModelHub(nil, nil, gw, nil)
	hook := modelContextWindowCap(hub)
	if got := hook("magpie:demo"); got != 1000000 {
		t.Fatalf("contextWindowFor demo = %d, want 1000000", got)
	}
	if got := hook("magpie:small"); got != 100000 {
		t.Fatalf("contextWindowFor small = %d, want 100000", got)
	}
	if got := hook("unknown-model"); got != 0 {
		t.Fatalf("unknown model should return 0, got %d", got)
	}
	if got := modelContextWindowCap(nil)("magpie:demo"); got != 0 {
		t.Fatalf("nil hub should return 0, got %d", got)
	}

	// 派活上下文窗口：校验与截断（runModel 接缝能观察到解析后的输入）。
	eco, _, _, _, _, _ := newTestEcosystem(t)
	ds := eco.delegationServiceValue()
	ds.hub = hub
	ds.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"magpie:demo": true, "magpie:small": true, "magpie:free": true}, nil
	}
	var mu sync.Mutex
	inputs := []delegationModelInput{}
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		mu.Lock()
		inputs = append(inputs, in)
		mu.Unlock()
		if in.NodeID == "root" || in.NodeID == "c-huge" {
			return delegationModelReply{Text: strings.Repeat("甲", 3000)}, nil
		}
		return delegationModelReply{Text: "完成：" + in.NodeID}, nil
	}
	if _, err := ds.runTask(context.Background(), delegationTaskRequest{Goal: "g", MainModel: "magpie:demo", ContextWindow: 300000}); err == nil || !strings.Contains(err.Error(), "context_window_unsupported") {
		t.Fatalf("unsupported tier should error context_window_unsupported: %v", err)
	}
	if _, err := ds.runTask(context.Background(), delegationTaskRequest{Goal: "g", MainModel: "magpie:small", ContextWindow: 200000}); err == nil || !strings.Contains(err.Error(), "context_window_exceeded") {
		t.Fatalf("exceeded cap should error context_window_exceeded: %v", err)
	}
	if _, err := ds.runTask(context.Background(), delegationTaskRequest{Goal: "g", MainModel: "magpie:free", ContextWindow: 1000}); err == nil || !strings.Contains(err.Error(), "invalid_context_window") {
		t.Fatalf("invalid window should error invalid_context_window: %v", err)
	}

	// 合法窗口 + 子节点继承与覆盖 + 超长历史按窗口截断。
	inputs = nil
	siblingPrompt := strings.Repeat("乙", 1500)
	run, err := ds.runTask(context.Background(), delegationTaskRequest{
		Goal: "整理地下水氟迁移综述", MainModel: "magpie:free", ContextWindow: 4096,
		Children: []delegationChildSpec{
			{ID: "c-huge", Model: "magpie:free", Prompt: "先输出很长的背景资料"},
			{ID: "c-inherit", Model: "magpie:free", Prompt: siblingPrompt + "\n最新问题"},
			{ID: "c-override", Model: "magpie:free", ContextWindow: 8000, Prompt: "覆盖窗口"},
		},
	})
	if err != nil {
		t.Fatalf("valid context window run failed: %v", err)
	}
	if run.Status != "completed" || run.ContextWindow != 4096 {
		t.Fatalf("run context window not recorded: %+v", run)
	}
	inByNode := map[string]delegationModelInput{}
	mu.Lock()
	for _, in := range inputs {
		inByNode[in.NodeID] = in
	}
	mu.Unlock()
	rootIn := inByNode["root"]
	if rootIn.ContextWindow != 4096 || len(rootIn.Messages) == 0 {
		t.Fatalf("root input context window wrong: %+v", rootIn)
	}
	totalTokens := func(msgs []delegationMessage) int64 {
		var total int64
		for _, m := range msgs {
			total += chatMessageTokens(chatMessage{Role: m.Role, Content: m.Content})
		}
		return total
	}
	if totalTokens(rootIn.Messages) > 4096 {
		t.Fatalf("root messages exceeded context window: %d", totalTokens(rootIn.Messages))
	}
	child := inByNode["c-inherit"]
	if child.ContextWindow != 4096 {
		t.Fatalf("child should inherit parent context window: %+v", child)
	}
	// c-huge 输出 3000 token 被转发给兄弟 c-inherit，叠加 1500 token 提问必然超 4096，
	// 截断后请求总 token 必须回落窗口以内且保留最新用户消息。
	if totalTokens(child.Messages) > 4096 {
		t.Fatalf("child truncated messages still exceed window: %d", totalTokens(child.Messages))
	}
	if len(child.Messages) == 0 || !strings.Contains(child.Messages[len(child.Messages)-1].Content, "最新问题") {
		t.Fatalf("latest child user message lost during truncation: %+v", child.Messages)
	}
	if c := inByNode["c-override"]; c.ContextWindow != 8000 {
		t.Fatalf("child explicit context window override lost: %+v", c)
	}

	// 请求未带 context_window 时，回退读取对应项目窗口已保存的上下文长度。
	chat := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	if e := chat.saveContextSettings(chatContextSettings{
		Conversations: map[string]int64{}, Windows: map[string]int64{"win-saved": 4096},
	}); e != nil {
		t.Fatal(e)
	}
	eco.followChat = chat
	inputs = nil
	if _, err := ds.runTask(context.Background(), delegationTaskRequest{Goal: "回退窗口", MainModel: "magpie:free", WindowID: "win-saved"}); err != nil {
		t.Fatalf("saved window fallback run failed: %v", err)
	}
	mu.Lock()
	rootIn = inputs[0]
	mu.Unlock()
	if rootIn.ContextWindow != 4096 {
		t.Fatalf("delegation should fall back to saved window context: %+v", rootIn)
	}
}

func TestCollabApprovalSourceFilteringAndStopCancellation(t *testing.T) {
	c, room, eco, _ := alignmentControllerFixture(t, map[string]string{"asst-a": "助理A", "asst-b": "助理B"})
	overview := func() map[string]any {
		w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"overview"}`)
		if w.Code != 200 {
			t.Fatalf("overview: %d %s", w.Code, w.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	approvalIDs := func() []string {
		ov := overview()
		ids := []string{}
		if rows, ok := ov["approvals"].([]any); ok {
			for _, raw := range rows {
				ids = append(ids, raw.(map[string]any)["id"].(string))
			}
		}
		return ids
	}
	hasID := func(ids []string, id string) bool {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
		return false
	}
	// source 精确过滤：chat/mini_task/陌生人 不进入房间；room 与旧记录兼容匹配成员进入。
	apChat, _ := eco.approvals.CreateForWithSource("chat", "ecosystem_action", "Muse", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	apMini, _ := eco.approvals.CreateForWithSource("mini_task", "connector_tool", "", "task-other", "github", "create_issue", json.RawMessage(`{}`), permAsk)
	apLegacy, _ := eco.approvals.CreateFor("ecosystem_action", "助理A", "other-task", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	apRoomEmpty, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "", "other-task", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	apRoomStranger, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "陌生人", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	ids := approvalIDs()
	if hasID(ids, apChat.ID) || hasID(ids, apMini.ID) || hasID(ids, apRoomStranger.ID) {
		t.Fatalf("non-room/unrelated approvals must be filtered: ids=%v chat=%s mini=%s stranger=%s", ids, apChat.ID, apMini.ID, apRoomStranger.ID)
	}
	if !hasID(ids, apLegacy.ID) || !hasID(ids, apRoomEmpty.ID) {
		t.Fatalf("legacy member approval and room-level approval should be visible: ids=%v legacy=%s roomEmpty=%s", ids, apLegacy.ID, apRoomEmpty.ID)
	}
	// 清理测试前置审批，避免影响后续急停统计。
	eco.approvals.CancelPending([]string{apLegacy.ID, apRoomEmpty.ID}, "test_cleanup", "清理测试前置审批")

	// 通过房间生态动作触发真实 room 来源审批（全局权限=ask）。
	prefs := &preferences{path: filepath.Join(t.TempDir(), "preferences.json")}
	if w := postRoomJSON(prefs.middleware(http.NotFoundHandler()), "/migration/permission", `{"mode":"ask"}`); w.Code != 200 {
		t.Fatalf("set ask permission: %d %s", w.Code, w.Body.String())
	}
	eco.prefs = prefs
	v, handled, err := eco.actionForRoom("助理A", "delegate_task", json.RawMessage(`{"goal":"测试房间审批","main_model":"magpie:x"}`))
	if err != nil || !handled {
		t.Fatalf("room action invoke: handled=%v err=%v", handled, err)
	}
	res := v.(map[string]any)
	if res["status"] != "waiting_approval" {
		t.Fatalf("room action should hang for approval: %#v", res)
	}
	roomApprovalID, _ := res["approval_id"].(string)
	if roomApprovalID == "" {
		t.Fatalf("missing approval_id: %#v", res)
	}
	recs, _ := eco.approvals.List("")
	foundRoomSource := false
	for _, rec := range recs {
		if rec.ID == roomApprovalID {
			foundRoomSource = rec.Source == "room" && rec.Actor == "助理A"
		}
	}
	if !foundRoomSource {
		t.Fatalf("room action approval should record source=room actor=助理A: %+v", recs)
	}
	if !hasID(approvalIDs(), roomApprovalID) {
		t.Fatalf("room approval missing from overview: %v", approvalIDs())
	}

	// 急停（room-pair stop_all）：取消全部房间挂起审批，不再可批准执行。
	w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"stop_all"}`)
	if w.Code != 200 {
		t.Fatalf("pair stop_all: %d %s", w.Code, w.Body.String())
	}
	var stopOut map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &stopOut)
	if n, _ := stopOut["canceled_approvals"].(float64); int(n) < 1 {
		t.Fatalf("stop_all should report canceled_approvals: %s", w.Body.String())
	}
	rec, ok, _ := eco.approvals.Get(roomApprovalID)
	if !ok || rec.Status != "denied" || rec.ErrorCode != "room_stopped" {
		t.Fatalf("stop_all should cancel pending room approval: %+v", rec)
	}
	if hasID(approvalIDs(), roomApprovalID) {
		t.Fatalf("canceled approval should disappear from overview: %v", approvalIDs())
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+roomApprovalID+`","allow":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"error_code":"approval_not_pending"`) {
		t.Fatalf("approving canceled approval should 409: %d %s", w.Code, w.Body.String())
	}
	// 急停期间仍有 pending 时：批准被 409 room_stopped 拒绝；拒绝仍可处理。
	apStopped, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "助理A", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+apStopped.ID+`","allow":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"error_code":"room_stopped"`) {
		t.Fatalf("approve during emergency stop should 409 room_stopped: %d %s", w.Code, w.Body.String())
	}
	w = postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+apStopped.ID+`","allow":false}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"rejected"`) {
		t.Fatalf("deny during emergency stop should still work: %d %s", w.Code, w.Body.String())
	}
	// 恢复后，单停只取消该成员自己的挂起审批，其他成员审批保持可处理。
	if w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"resume"}`); w.Code != 200 {
		t.Fatalf("resume: %d %s", w.Code, w.Body.String())
	}
	apA, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "助理A", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	apB, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "助理B", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	if w := postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration", `{"action":"stop","member":"助理A"}`); w.Code != 200 {
		t.Fatalf("stop single member: %d %s", w.Code, w.Body.String())
	}
	recA, _, _ := eco.approvals.Get(apA.ID)
	if recA.Status != "denied" || recA.ErrorCode != "member_stopped" {
		t.Fatalf("single stop should cancel that member's approval: %+v", recA)
	}
	ids = approvalIDs()
	if hasID(ids, apA.ID) || !hasID(ids, apB.ID) {
		t.Fatalf("single stop must cancel only stopped member's approval: ids=%v A=%s B=%s", ids, apA.ID, apB.ID)
	}
}

func TestCollabProgressExplicitUpdateAndAutoAdvance(t *testing.T) {
	c, room, eco, _ := alignmentControllerFixture(t, map[string]string{"asst-a": "助理A", "asst-b": "助理B"})
	overview := func() map[string]any {
		w := postRoomJSON(c.desktopPair(http.NotFoundHandler()), "/migration/room-pair", `{"action":"overview"}`)
		if w.Code != 200 {
			t.Fatalf("overview: %d %s", w.Code, w.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if w := postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"send","operation":"op-plan-1","text":"@助理A @助理B 打通设置页模型安装与列表刷新","mentions":["助理A","助理B"],"mention_all":false,"mode":""}`); w.Code != 200 {
		t.Fatalf("send task: %d %s", w.Code, w.Body.String())
	}
	mcp := roomMCP{room: room, memberIDs: room.memberIDs}
	// 协调者/lead 上报显式清单。
	planBody := `{
		"goal":"打通设置页模型安装与列表刷新","lead":"助理A",
		"items":[
			{"id":"it-1","title":"核对插件页交互状态","status":"done","owners":["助理A","助理B"]},
			{"id":"it-2","title":"打通设置页模型安装与列表状态刷新","status":"running","owners":["助理A"],"topic":"安装中如何流转为已安装"},
			{"id":"it-3","title":"本地配置写入与权限确认","status":"pending","owners":["助理B"]}
		],
		"bots":[
			{"name":"助理A","items":[{"text":"梳理插件页骨架","status":"done"},{"text":"串联模型安装与列表刷新","status":"active"}]},
			{"name":"助理B","items":[{"text":"核对交互状态与返回路径","status":"pending"}]}
		]
	}`
	v, err := mcp.invoke("asst-a", "req-plan-1", "collab_progress_update", json.RawMessage(planBody))
	if err != nil {
		t.Fatalf("collab_progress_update: %v", err)
	}
	if out := v.(map[string]any); out["ok"] != true || out["items"] != 3 || out["bots"] != 2 {
		t.Fatalf("progress update response wrong: %#v", out)
	}
	ov := overview()
	prog := ov["progress"].(map[string]any)
	if prog["goal"] != "打通设置页模型安装与列表刷新" || prog["lead"] != "助理A" || prog["status"] != "running" {
		t.Fatalf("explicit progress header wrong: %#v", prog)
	}
	items := prog["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("explicit items wrong: %#v", items)
	}
	it0, it1, it2 := items[0].(map[string]any), items[1].(map[string]any), items[2].(map[string]any)
	if it0["status"] != "done" || it1["status"] != "active" || it1["topic"] != "安装中如何流转为已安装" || it2["status"] != "pending" {
		t.Fatalf("explicit item statuses/topic wrong: %#v", items)
	}
	if owners := it0["owners"].([]any); len(owners) != 2 || owners[0] != "助理A" || owners[1] != "助理B" {
		t.Fatalf("explicit owners should be display names: %#v", owners)
	}
	bots := prog["bots"].([]any)
	if len(bots) != 2 || bots[0].(map[string]any)["name"] != "助理A" || bots[1].(map[string]any)["name"] != "助理B" {
		t.Fatalf("explicit bots wrong: %#v", bots)
	}
	// 空计划明确报错。
	if _, e := mcp.invoke("asst-a", "req-plan-bad", "collab_progress_update", json.RawMessage(`{}`)); e == nil {
		t.Fatal("empty progress update should error")
	}
	// 待审批时顶层状态切 awaiting_approval，清单保持；拒绝后回 running。
	appr, _ := eco.approvals.CreateForWithSource("room", "ecosystem_action", "助理A", "desktop", "", "select_expert", json.RawMessage(`{"expert_id":"general"}`), permAsk)
	if st := overview()["progress"].(map[string]any)["status"]; st != "awaiting_approval" {
		t.Fatalf("explicit progress should await approval: %v", st)
	}
	if w := postRoomJSON(room.desktop(http.NotFoundHandler()), "/migration/collaboration",
		`{"action":"approval_decide","approval_id":"`+appr.ID+`","allow":false}`); w.Code != 200 {
		t.Fatalf("deny: %d %s", w.Code, w.Body.String())
	}
	if st := overview()["progress"].(map[string]any)["status"]; st != "running" {
		t.Fatalf("explicit progress should return running after deny: %v", st)
	}
	// 助理完成各自轮次后：后端自动把有明确 owners 的未完成项与对应 bot 子项推进为 done。
	if _, e := mcp.invoke("asst-a", "req-a-done", "collab_message_send", json.RawMessage(`{"text":"我这边已完成"}`)); e != nil {
		t.Fatal(e)
	}
	if _, e := mcp.invoke("asst-b", "req-b-done", "collab_message_send", json.RawMessage(`{"text":"[PASS]"}`)); e != nil {
		t.Fatal(e)
	}
	prog = overview()["progress"].(map[string]any)
	if prog["status"] != "done" {
		t.Fatalf("explicit progress should auto-complete when owners finished: %#v", prog)
	}
	for _, raw := range prog["items"].([]any) {
		if raw.(map[string]any)["status"] != "done" {
			t.Fatalf("explicit items should auto-complete: %#v", prog["items"])
		}
	}
	for _, braw := range prog["bots"].([]any) {
		for _, bi := range braw.(map[string]any)["items"].([]any) {
			if bi.(map[string]any)["status"] != "done" {
				t.Fatalf("explicit bot items should auto-complete: %#v", prog["bots"])
			}
		}
	}
}
