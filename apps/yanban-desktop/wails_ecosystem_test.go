package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newTestEcosystem(t *testing.T) (*ecosystemService, *expertStore, *connectorStore, *knowledgeStore, *skillInstallStore, string) {
	t.Helper()
	dir := t.TempDir()
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }}
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	eco := newEcosystemService(dir, experts, connectors, knowledge, skills)
	return eco, experts, connectors, knowledge, skills, dir
}

func installTestSkill(t *testing.T, store *skillInstallStore, id, body string) {
	t.Helper()
	manifest := []byte("---\nname: " + id + "\ndescription: 测试技能说明\n---\n" + body + "\n")
	if _, e := store.install(skillIdentity{Owner: "acme", Repo: "skills", ID: id, Revision: strings.Repeat("a", 40)}, manifest); e != nil {
		t.Fatal(e)
	}
}

func ecoAction(t *testing.T, s *ecosystemService, name, params string) (any, error) {
	t.Helper()
	v, handled, e := s.action("tester", name, json.RawMessage(params))
	if !handled {
		t.Fatalf("action %s not handled", name)
	}
	return v, e
}

func TestEcosystemPersistenceAndActions(t *testing.T) {
	eco, _, _, _, skills, dir := newTestEcosystem(t)
	installTestSkill(t, skills, "lab-helper", "STEP1: 核对单位。\nSTEP2: 输出表格。")

	// 专家：查询、选择、重启保持
	v, e := ecoAction(t, eco, "query_experts", `{"query":{"department":"地球化学"}}`)
	if e != nil || len(v.(map[string]any)["experts"].([]expertView)) < 2 {
		t.Fatalf("query_experts: %v %v", v, e)
	}
	if _, e := ecoAction(t, eco, "select_expert", `{"expert_id":"hydrogeochemistry"}`); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "summon_expert", `{"expert_id":"groundwater-fluoride"}`); e != nil {
		t.Fatal(e)
	}
	// 技能：列表、选择、全局停用/启用、agent 选择
	v, e = ecoAction(t, eco, "skill_library", `{}`)
	if e != nil || !strings.Contains(mustJSON(v), `"id":"lab-helper"`) {
		t.Fatalf("skill_library: %v %v", v, e)
	}
	if _, e := ecoAction(t, eco, "select_skill", `{"skill_id":"lab-helper"}`); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "set_skill_enabled", `{"skill_id":"lab-helper","enabled":false}`); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "select_agent_skill", `{"skill_id":"lab-helper","agent":"expert:hydrogeochemistry","selected":true}`); e != nil {
		t.Fatal(e)
	}
	// 资料库：导入、检索、选择
	v, e = ecoAction(t, eco, "import_library_item", `{"name":"氟文献.md","text":"地下水氟富集主要受碱性环境与含氟矿物溶解控制。","project_id":"p1"}`)
	if e != nil || v.(map[string]any)["status"] != "imported" {
		t.Fatalf("import_library_item: %v %v", v, e)
	}
	itemID := v.(map[string]any)["item"].(map[string]any)["id"].(string)
	v, e = ecoAction(t, eco, "search_library_hits", `{"query":"地下水氟富集"}`)
	if e != nil || v.(map[string]any)["count"].(int) < 1 {
		t.Fatalf("search_library_hits: %v %v", v, e)
	}
	if _, e := ecoAction(t, eco, "select_library_item", `{"item_id":"`+itemID+`"}`); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco, "select_expert", `{"expert_id":"hydrogeochemistry"}`); e != nil {
		t.Fatal(e)
	}
	// 重开后状态仍在
	eco2 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "installed-skills")})
	snap := eco2.snapshot()
	sel := snap["selection"].(ecosystemSelection)
	if sel.ExpertID != "hydrogeochemistry" || !hasString(sel.SkillIDs, "lab-helper") || !hasString(sel.LibraryItemIDs, itemID) {
		t.Fatalf("selection did not persist: %+v", sel)
	}
	pol := snap["skill_policy"].(skillPolicyState)
	if !hasString(pol.Disabled, "lab-helper") || !hasString(pol.SelectedAgents["expert:hydrogeochemistry"], "lab-helper") {
		t.Fatalf("skill policy did not persist: %+v", pol)
	}
	// 停用后准备执行应报技能已停用
	if _, e := eco2.prepareExecution(sel, "地下水氟"); e == nil || !strings.Contains(e.Error(), "disabled") {
		t.Fatalf("disabled skill accepted: %v", e)
	}
	// 重新启用后能构建真实上下文（专家人设 + 技能 + 资料原文）
	if _, e := ecoAction(t, eco2, "set_skill_enabled", `{"skill_id":"lab-helper","enabled":true}`); e != nil {
		t.Fatal(e)
	}
	prep, e := eco2.prepareExecution(sel, "地下水氟有哪些控制因素")
	if e != nil || !strings.Contains(prep.SystemContext, "水文地球化学专家") ||
		!strings.Contains(prep.SystemContext, "STEP1: 核对单位") || !strings.Contains(prep.SystemContext, "地下水氟富集") {
		t.Fatalf("execution context: %v %v", prep.SystemContext, e)
	}

	// 卸载技能：篡改后必须先 force，force 后目录与状态都清理
	skillDir := filepath.Join(dir, "installed-skills")
	entries, _ := os.ReadDir(skillDir)
	if len(entries) != 1 {
		t.Fatalf("skill dir entries=%d", len(entries))
	}
	if e := os.WriteFile(filepath.Join(skillDir, entries[0].Name(), "SKILL.md"), []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco2, "uninstall_skill", `{"skill_id":"lab-helper"}`); e == nil || !strings.Contains(e.Error(), "modified") {
		t.Fatalf("modified skill deleted without force: %v", e)
	}
	if _, e := ecoAction(t, eco2, "uninstall_skill", `{"skill_id":"lab-helper","force":true}`); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(skillDir, entries[0].Name())); !os.IsNotExist(e) {
		t.Fatalf("skill dir still exists: %v", e)
	}
	if sel := eco2.snapshot()["selection"].(ecosystemSelection); hasString(sel.SkillIDs, "lab-helper") {
		t.Fatalf("uninstalled skill still selected: %+v", sel)
	}
	// 删除资料库条目同步清掉选择
	if _, e := ecoAction(t, eco2, "delete_library_item", `{"item_id":"`+itemID+`"}`); e != nil {
		t.Fatal(e)
	}
	if sel := eco2.snapshot()["selection"].(ecosystemSelection); hasString(sel.LibraryItemIDs, itemID) {
		t.Fatalf("deleted library item still selected: %+v", sel)
	}
}

func TestEcosystemConnectorPendingAndDeletePersistence(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }}
	eco.connectors = connectors

	// 未配置：connect 返回待授权，不假成功
	v, e := ecoAction(t, eco, "connect_connector", `{"connector_id":"github"}`)
	if e != nil {
		t.Fatal(e)
	}
	m := v.(map[string]any)
	if m["status"] != "pending_authorization" || m["connected"] != false || m["reason"] != "not_configured" || m["next_step"] == "" {
		t.Fatalf("unconfigured connect: %v", m)
	}
	// 保存配置：持久化、掩码不回明文
	secret := "sk-super-secret-value-5678"
	v, e = ecoAction(t, eco, "save_connector", `{"connector_id":"qq-mail","values":{"email":"a@qq.com","auth_code":"`+secret+`"}}`)
	if e != nil || v.(map[string]any)["ok"] != true {
		t.Fatalf("save_connector: %v %v", v, e)
	}
	if strings.Contains(mustJSON(v), secret) {
		t.Fatal("secret leaked in response")
	}
	// 配置 github client_id 后 connect 构造真实授权 URL，但仍是 pending_authorization
	if _, e := ecoAction(t, eco, "save_connector", `{"connector_id":"github","values":{"client_id":"Iv1.testclient"}}`); e != nil {
		t.Fatal(e)
	}
	v, e = ecoAction(t, eco, "connect_connector", `{"connector_id":"github"}`)
	if e != nil {
		t.Fatal(e)
	}
	m = v.(map[string]any)
	if m["status"] != "pending_authorization" || m["connected"] != false || !strings.HasPrefix(m["authorize_url"].(string), "https://github.com/login/oauth/authorize?") || m["state"] == "" {
		t.Fatalf("configured connect: %v", m)
	}
	// 工具调用同样如实 pending，不执行
	v, e = ecoAction(t, eco, "call_connector_tool", `{"connector_id":"github","tool":"list_issues","args":{}}`)
	if e != nil {
		t.Fatal(e)
	}
	m = v.(map[string]any)
	if m["status"] != "pending_authorization" || m["executed"] != false || m["authorized"] != false {
		t.Fatalf("call_connector_tool: %v", m)
	}
	// 启用/停用/策略/选择持久化
	if _, e := ecoAction(t, eco, "select_connector", `{"connector_id":"qq-mail"}`); e != nil {
		t.Fatal(e)
	}
	// 策略停用会真实拦截工具调用，启用后仍只能返回待授权（不假成功）
	if _, e := ecoAction(t, eco, "set_connector_policy", `{"scope":"expert:x","key":"k1","connector_id":"qq-mail","tool":"send","enabled":false}`); e != nil {
		t.Fatal(e)
	}
	v, e = ecoAction(t, eco, "call_connector_tool", `{"scope":"expert:x","key":"k1","connector_id":"qq-mail","tool":"send"}`)
	if e != nil || v.(map[string]any)["status"] != "blocked_by_policy" || v.(map[string]any)["executed"] != false {
		t.Fatalf("disabled policy not enforced: %v %v", v, e)
	}
	if _, e := ecoAction(t, eco, "set_connector_policy", `{"scope":"expert:x","key":"k1","connector_id":"qq-mail","tool":"send","enabled":true}`); e != nil {
		t.Fatal(e)
	}
	enableFixtureConnector(t, eco.connectors, "qq-mail")
	// QQ 邮箱凭据已保存 → 不再返回 pending_authorization；无参数调用真实工具入口会如实报参数缺失（不发信）
	v, e = ecoAction(t, eco, "call_connector_tool", `{"scope":"expert:x","key":"k1","connector_id":"qq-mail","tool":"send"}`)
	if e != nil {
		t.Fatal(e)
	}
	mm := v.(map[string]any)
	if mm["status"] == "pending_authorization" || mm["executed"] != false || mm["reason"] != "invalid_args" {
		t.Fatalf("authorized qq-mail call should reach tool validation: %v", mm)
	}
	// 无令牌的 GitHub 仍必须 pending_authorization
	v, e = ecoAction(t, eco, "call_connector_tool", `{"connector_id":"github","tool":"list_issues","args":{"owner":"a","repo":"b"}}`)
	if e != nil {
		t.Fatal(e)
	}
	mg := v.(map[string]any)
	if mg["status"] != "pending_authorization" || mg["executed"] != false || mg["authorized"] != false {
		t.Fatalf("token-less GitHub should stay pending: %v", mg)
	}
	// 删除后状态和选择都不存在
	v, e = ecoAction(t, eco, "delete_connector", `{"connector_id":"qq-mail"}`)
	if e != nil || v.(map[string]any)["ok"] != true {
		t.Fatalf("delete_connector: %v %v", v, e)
	}
	eco2 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")}, connectors,
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "installed-skills")})
	snap := eco2.snapshot()
	sel := snap["selection"].(ecosystemSelection)
	if hasString(sel.ConnectorIDs, "qq-mail") {
		t.Fatalf("deleted connector still selected: %+v", sel)
	}
	if len(snap["connector_policy"].([]connectorPolicyEntry)) != 0 {
		t.Fatalf("policy not cleaned: %+v", snap["connector_policy"])
	}
	var found bool
	for _, c := range snap["connectors"].([]connectorView) {
		if c.ID == "qq-mail" {
			found = true
			if c.Configured || c.Enabled || c.Secrets["auth_code"].Set {
				t.Fatalf("deleted connector state persisted: %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("connector catalog entry missing")
	}
	// 删除后的新实例上策略表仍为空
	if _, e := ecoAction(t, eco2, "set_connector_policy", `{"scope":"expert:x","key":"k2","connector_id":"github","tool":"search","enabled":false}`); e != nil {
		t.Fatal(e)
	}
}

func TestEcosystemHTTPAndRoomExecution(t *testing.T) {
	eco, _, connectors, _, skills, dir := newTestEcosystem(t)
	installTestSkill(t, skills, "lab-helper", "技能正文：先列数据表再下结论。")
	if _, reason, msg, e := connectors.configure("github", map[string]string{"client_id": "Iv1.test"}); e != nil || reason != "" {
		t.Fatalf("configure github: %s %s %v", reason, msg, e)
	}

	// HTTP 中间件：GET snapshot / POST action
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/migration/ecosystem", bytes.NewBufferString(`{"action":"select_expert","expert_id":"hydrogeochemistry"}`))
	req.Header.Set("Content-Type", "application/json")
	eco.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"expert_id":"hydrogeochemistry"`) {
		t.Fatalf("POST ecosystem: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	eco.middleware(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/migration/ecosystem", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"skills"`) {
		t.Fatalf("GET ecosystem: %d %s", rec.Code, rec.Body)
	}

	// 绑定助理并走完整 room controller action 链
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	fake := &roomFakeRelay{}
	c := newRoomPairController(fake, room, func(roomPairBinding, bool) error { return nil })
	c.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "tasks.json")}, room: room}
	c.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	var mu sync.Mutex
	var lastModelMessages []chatMessage
	chat.models["compatible"] = captureChatModel{onReply: func(in []chatMessage) string {
		mu.Lock()
		lastModelMessages = append([]chatMessage(nil), in...)
		mu.Unlock()
		return "已按专家、技能与资料库完成回复"
	}}
	win := &assistantWindows{chat: chat, ecosystem: eco, path: filepath.Join(dir, "windows.json")}
	win.run = func(ctx context.Context, q chatRequest) {
		if _, e := chat.performSend(ctx, q); e != nil {
			t.Errorf("performSend: %v", e)
		}
	}
	c.windows = win
	c.ecosystem = eco
	ctx := context.Background()
	id, _, e := c.invite(ctx, "Muse")
	if e != nil {
		t.Fatal(e)
	}
	invoke := func(tool, args string) (any, error) {
		t.Helper()
		fake.want = roomRelayRequest{"req1", tool, json.RawMessage(args)}
		if e := c.poll(ctx, id); e != nil {
			t.Fatal(e)
		}
		return fake.value, fake.result
	}
	if _, e := invoke("pair", `{"assistant":"Muse","confirm":true}`); e != nil {
		t.Fatal(e)
	}
	if e := c.decide(ctx, id, true); e != nil {
		t.Fatal(e)
	}
	// list_actions 包含生态 action，标记 availability
	v, e := invoke("list_actions", `{}`)
	if e != nil {
		t.Fatal(e)
	}
	acts := v.(map[string]any)["actions"].([]map[string]any)
	foundEco := false
	for _, a := range acts {
		if a["name"] == "query_experts" && a["availability"] == "implemented" {
			foundEco = true
		}
	}
	if !foundEco || len(acts) < 30 {
		t.Fatalf("list_actions missing ecosystem actions: %d", len(acts))
	}
	if _, e := invoke("action", `{"action":"select_expert","params":{"expert_id":"hydrogeochemistry"}}`); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke("action", `{"action":"select_skill","params":{"skill_id":"lab-helper"}}`); e != nil {
		t.Fatal(e)
	}
	v, e = invoke("action", `{"action":"import_library_item","params":{"name":"资料.md","text":"资料库原文：氟富集机制与含氟矿物溶解。"}}`)
	if e != nil {
		t.Fatal(e)
	}
	libID := v.(map[string]any)["item"].(map[string]any)["id"].(string)
	if _, e := invoke("action", `{"action":"select_library_item","params":{"item_id":"`+libID+`"}}`); e != nil {
		t.Fatal(e)
	}
	// 不传 expert_id/skill_ids/library_item_ids，使用持久化选择执行真实模型
	v, e = invoke("new_window", `{"prompt":"分析地下水氟富集","request_id":"eco-req-1"}`)
	if e != nil {
		t.Fatal(e)
	}
	created := v.(map[string]any)
	if created["status"] != "running" || created["task_id"] == nil {
		t.Fatalf("new_window: %v", created)
	}
	applied, _ := created["context_applied"].(map[string]any)
	if applied == nil || applied["expert"] == nil || len(applied["skills"].([]string)) != 1 || len(applied["library"].([]string)) != 1 {
		t.Fatalf("context not applied: %v", applied)
	}
	// 模型真实收到的消息包含 system 上下文（专家人设+技能+资料原文），落盘消息不含 system
	mu.Lock()
	got := append([]chatMessage(nil), lastModelMessages...)
	mu.Unlock()
	if len(got) > 0 && strings.HasPrefix(got[0].Content, eccRuleMarker) {
		got = got[1:]
	}
	if len(got) < 2 || got[0].Role != "system" || !strings.Contains(got[0].Content, "水文地球化学专家") ||
		!strings.Contains(got[0].Content, "先列数据表再下结论") || !strings.Contains(got[0].Content, "氟富集机制与含氟矿物溶解") {
		t.Fatalf("system context not sent to model: %+v", got)
	}
	v, e = invoke("read_result", `{"task_id":1}`)
	if e != nil {
		t.Fatal(e)
	}
	res := v.(map[string]any)
	if res["status"] != "completed" || res["result"] != "已按专家、技能与资料库完成回复" {
		t.Fatalf("read_result: %v", res)
	}
	if msgs := res["messages"].([]map[string]any); len(msgs) != 2 || msgs[0]["role"] != "user" {
		t.Fatalf("conversation messages polluted: %v", msgs)
	}

	// 选择需要外部授权的连接器：new_window 返回 pending_authorization，绝不创建任务/假回复
	if _, e := invoke("action", `{"action":"select_connector","params":{"connector_id":"github"}}`); e != nil {
		t.Fatal(e)
	}
	v, e = invoke("new_window", `{"prompt":"读取 GitHub issue","request_id":"eco-req-2"}`)
	if e != nil {
		t.Fatal(e)
	}
	pend := v.(map[string]any)
	if pend["status"] != "pending_authorization" || pend["dispatched"] != false || pend["task_id"] != nil {
		t.Fatalf("connector pending not returned: %v", pend)
	}
	if n := len(pend["pending"].([]pendingAuthorization)); n != 1 || !strings.Contains(pend["pending"].([]pendingAuthorization)[0].AuthorizeURL, "github.com/login/oauth/authorize") {
		t.Fatalf("pending details: %v", pend["pending"])
	}
	// 窗口数量仍为 1（未创建新窗口）
	v, e = invoke("list_windows", `{}`)
	if e != nil || len(v.(map[string]any)["windows"].([]map[string]any)) != 1 {
		t.Fatalf("pending auth created a window: %v %v", v, e)
	}
	// 连接器调用 action 返回 pending_authorization 与下一步
	v, e = invoke("action", `{"action":"call_connector_tool","params":{"connector_id":"github","tool":"list_issues","args":{}}}`)
	if e != nil {
		t.Fatal(e)
	}
	ct := v.(map[string]any)
	if ct["status"] != "pending_authorization" || ct["executed"] != false || ct["next_step"] == "" {
		t.Fatalf("call_connector_tool: %v", ct)
	}
	// 取消选择后恢复正常执行（send_instruction 走显式 library 覆盖）
	if _, e := invoke("action", `{"action":"select_connector","params":{"connector_id":"github","selected":false}}`); e != nil {
		t.Fatal(e)
	}
	// 助理作用域技能：清空全局技能选择后，assistant:Muse 选中的技能仍应注入该助理的真实任务
	if _, e := invoke("action", `{"action":"set_ecosystem_selection","params":{"skill_ids":[]}}`); e != nil {
		t.Fatal(e)
	}
	if _, e := invoke("action", `{"action":"select_agent_skill","params":{"skill_id":"lab-helper","agent":"assistant:Muse","selected":true}}`); e != nil {
		t.Fatal(e)
	}
	v, e = invoke("send_instruction", `{"task_id":1,"prompt":"再简要总结","request_id":"eco-req-3"}`)
	if e != nil || v.(map[string]any)["status"] != "running" {
		t.Fatalf("send_instruction after deselect: %v %v", v, e)
	}
	if skillsApplied := v.(map[string]any)["context_applied"].(map[string]any)["skills"].([]string); len(skillsApplied) != 1 || skillsApplied[0] != "lab-helper" {
		t.Fatalf("assistant scoped skill not applied: %v", v.(map[string]any)["context_applied"])
	}
	mu.Lock()
	got = append([]chatMessage(nil), lastModelMessages...)
	mu.Unlock()
	if len(got) > 0 && strings.HasPrefix(got[0].Content, eccRuleMarker) {
		got = got[1:]
	}
	if len(got) == 0 || !strings.Contains(got[0].Content, "先列数据表再下结论") {
		t.Fatalf("assistant scoped skill not sent to model: %+v", got)
	}
}

type captureChatModel struct {
	onReply func([]chatMessage) string
}

func (m captureChatModel) reply(ctx context.Context, in []chatMessage) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	return m.onReply(in), nil
}
