package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestProjectWindowsConnectorsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())
	createBody := `{
		"action":"create","name":"连接器窗口项目","description":"d","instructions":"i",
		"bots":[{"id":"b1","name":"助手","role":"助手"}],
		"windows":[
			{"id":"w1","name":"窗1","groupEnabled":true,"botIds":["b1"],"connectors":["github","txdoc","github","bogus"],"createdAt":10,"isMain":true},
			{"id":"w2","name":"窗2","groupEnabled":false,"botIds":[],"connectors":[],"createdAt":20,"isMain":false},
			{"id":"w3","name":"窗3","groupEnabled":false,"botIds":[],"createdAt":30,"isMain":false}
		]
	}`
	w := alignmentPost(t, h, "/migration/projects", createBody)
	if w.Code != 200 {
		t.Fatalf("create windows with connectors: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Project project `json:"project"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	pid := created.Project.ID
	if pid == "" || len(created.Project.Windows) != 3 {
		t.Fatalf("created project missing windows: %s", w.Body.String())
	}
	byID := map[string]projectWindow{}
	for _, win := range created.Project.Windows {
		byID[win.ID] = win
	}
	if got := byID["w1"].Connectors; len(got) != 2 || got[0] != "github" || got[1] != "txdoc" {
		t.Fatalf("w1 connectors should dedupe/filter valid enum: %+v", got)
	}
	if got := byID["w2"].Connectors; got == nil || len(got) != 0 {
		t.Fatalf("w2 explicit [] must stay empty non-nil: %#v", got)
	}
	if got := byID["w3"].Connectors; got == nil || len(got) != 0 {
		t.Fatalf("w3 omitted connectors should normalize to []: %#v", got)
	}
	// 原始 JSON 中每个窗口都应带 connectors 数组（不丢键）。
	var raw struct {
		Project struct {
			Windows []map[string]json.RawMessage `json:"windows"`
		} `json:"project"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for i, rw := range raw.Project.Windows {
		v, ok := rw["connectors"]
		if !ok || !strings.HasPrefix(strings.TrimSpace(string(v)), "[") {
			t.Fatalf("window[%d] missing connectors array in JSON: %s", i, string(v))
		}
	}

	updateBody := `{"action":"update","id":"` + pid + `","windows":[
		{"id":"w1","name":"窗1改","groupEnabled":true,"botIds":["b1"],"connectors":["rea"],"isMain":true},
		{"id":"w2","name":"窗2","groupEnabled":false,"botIds":[],"connectors":[],"isMain":false},
		{"id":"w3","name":"窗3","groupEnabled":false,"botIds":[],"isMain":false}
	]}`
	w = alignmentPost(t, h, "/migration/projects", updateBody)
	if w.Code != 200 {
		t.Fatalf("update windows connectors: %d %s", w.Code, w.Body.String())
	}
	var updated struct {
		Project project `json:"project"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	byID = map[string]projectWindow{}
	for _, win := range updated.Project.Windows {
		byID[win.ID] = win
	}
	if got := byID["w1"].Connectors; len(got) != 1 || got[0] != "rea" {
		t.Fatalf("updated w1 connectors wrong: %+v", got)
	}
	if byID["w2"].Connectors == nil || len(byID["w2"].Connectors) != 0 {
		t.Fatalf("updated explicit [] lost: %#v", byID["w2"].Connectors)
	}
	if byID["w3"].Connectors == nil || len(byID["w3"].Connectors) != 0 {
		t.Fatalf("updated omitted connectors should normalize to []: %#v", byID["w3"].Connectors)
	}

	// 重启后 list 仍完整保留 connectors 字段。
	p2 := &projects{path: path}
	h2 := p2.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"list"}`)
	if w.Code != 200 {
		t.Fatalf("list after restart: %d %s", w.Code, w.Body.String())
	}
	var all []project
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil || len(all) != 1 {
		t.Fatalf("list decode: %v %s", err, w.Body.String())
	}
	if all[0].Windows[0].Connectors == nil || len(all[0].Windows[0].Connectors) != 1 || all[0].Windows[0].Connectors[0] != "rea" {
		t.Fatalf("restart lost connectors: %+v", all[0].Windows)
	}
}

func TestProjectBotsScopeBindingRoundTripBothChannels(t *testing.T) {
	// 1) /migration/projects 的 bots map 通道原样保留 skills / expert*。
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())
	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"Bot 绑定项目"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Project project `json:"project"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid := created.Project.ID
	upd := `{"action":"update","id":"` + pid + `","bots":[
		{"id":"bot-1","bot_id":"bot-1","name":"文献","role":"文献调研","model":"magpie:demo","skills":["技能A","技能B"],
		 "expertType":"expert","expertId":"exp-1","expertName":"专家一","expertPersona":"你是领域专家"},
		{"id":"bot-2","bot_id":"bot-2","name":"数据","role":"数据分析","model":"magpie:demo","skills":[],
		 "expertType":"team","expertId":"team-1","expertName":"团队一","expertPersona":""}
	]}`
	if w := alignmentPost(t, h, "/migration/projects", upd); w.Code != 200 {
		t.Fatalf("update bots: %d %s", w.Code, w.Body.String())
	}
	w = alignmentPost(t, h, "/migration/projects", `{"action":"list"}`)
	var rawList []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rawList); err != nil || len(rawList) != 1 {
		t.Fatalf("list: %v %s", err, w.Body.String())
	}
	botsRaw, _ := rawList[0]["bots"].([]any)
	if len(botsRaw) != 2 {
		t.Fatalf("p.bots should keep 2 bots: %s", w.Body.String())
	}
	b0 := botsRaw[0].(map[string]any)
	if skills, _ := b0["skills"].([]any); len(skills) != 2 || b0["expertType"] != "expert" || b0["expertId"] != "exp-1" || b0["expertName"] != "专家一" || b0["expertPersona"] != "你是领域专家" {
		t.Fatalf("p.bots fields lost: %+v", b0)
	}
	b1 := botsRaw[1].(map[string]any)
	if skills, ok := b1["skills"].([]any); !ok || len(skills) != 0 || b1["expertType"] != "team" || b1["expertPersona"] != "" {
		t.Fatalf("second bot scope binding wrong: %+v", b1)
	}

	// 2) /migration/projects 的 bot_save / bot_list 通道：保存、清空、未提交保留。
	eco, _, _, _, _, dir2 := newTestEcosystem(t)
	eco.delegation.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"magpie:demo": true}, nil
	}
	store := &projects{path: filepath.Join(dir2, "projects.json"), bots: newProjectBots(dir2, eco, func() string { return "acct-test" })}
	h2 := store.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"create","name":"Bot 保存项目"}`)
	if w.Code != 200 {
		t.Fatalf("create2: %d %s", w.Code, w.Body.String())
	}
	created = struct {
		Project project `json:"project"`
	}{}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid2 := created.Project.ID
	save1 := `{"action":"bot_save","id":"` + pid2 + `","template_id":"default","name":"文献助手","role":"文献调研","model":"magpie:demo","goal":"检索","prompt":"检索",
		"skills":["技能A","技能B"],"expertType":"expert","expertId":"exp-1","expertName":"专家一","expertPersona":"你是领域专家"}`
	w = alignmentPost(t, h2, "/migration/projects", save1)
	if w.Code != 200 {
		t.Fatalf("bot_save1: %d %s", w.Code, w.Body.String())
	}
	type botListResp struct {
		Bots []projectBot `json:"bots"`
	}
	var listResp botListResp
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Bots) != 1 {
		t.Fatalf("want 1 bot: %s", w.Body.String())
	}
	botID := listResp.Bots[0].ID
	got := listResp.Bots[0]
	if len(got.Skills) != 2 || got.ExpertType != "expert" || got.ExpertID != "exp-1" || got.ExpertName != "专家一" || got.ExpertPersona != "你是领域专家" {
		t.Fatalf("bot_save fields lost: %+v", got)
	}
	// 未提交新字段的更新沿用旧值。
	saveKeep := `{"action":"bot_save","id":"` + pid2 + `","bot_id":"` + botID + `","template_id":"default","name":"文献助手2","role":"文献调研","model":"magpie:demo","goal":"检索","prompt":"检索"}`
	w = alignmentPost(t, h2, "/migration/projects", saveKeep)
	if w.Code != 200 {
		t.Fatalf("bot_save keep: %d %s", w.Code, w.Body.String())
	}
	listResp = botListResp{}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Bots) != 1 || len(listResp.Bots[0].Skills) != 2 || listResp.Bots[0].ExpertType != "expert" || listResp.Bots[0].ExpertID != "exp-1" {
		t.Fatalf("omitted fields should be preserved: %+v", listResp.Bots)
	}
	// 显式 [] 与 expertType:"" 可清空。
	saveClear := `{"action":"bot_save","id":"` + pid2 + `","bot_id":"` + botID + `","template_id":"default","name":"文献助手2","role":"文献调研","model":"magpie:demo","goal":"检索","prompt":"检索","skills":[],"expertType":""}`
	w = alignmentPost(t, h2, "/migration/projects", saveClear)
	if w.Code != 200 {
		t.Fatalf("bot_save clear: %d %s", w.Code, w.Body.String())
	}
	listResp = botListResp{}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	got = listResp.Bots[0]
	if len(got.Skills) != 0 || got.ExpertType != "" || got.ExpertID != "" || got.ExpertName != "" || got.ExpertPersona != "" {
		t.Fatalf("explicit clear failed: %+v", got)
	}
	// 重启后仍为空（落盘生效）。
	store2 := &projects{path: filepath.Join(dir2, "projects.json"), bots: newProjectBots(dir2, eco, func() string { return "acct-test" })}
	w = alignmentPost(t, store2.middleware(http.NotFoundHandler()), "/migration/projects", `{"action":"bot_list","id":"`+pid2+`","template_id":"default"}`)
	if w.Code != 200 {
		t.Fatalf("bot_list restart: %d %s", w.Code, w.Body.String())
	}
	listResp = botListResp{}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Bots) != 1 || len(listResp.Bots[0].Skills) != 0 || listResp.Bots[0].ExpertType != "" {
		t.Fatalf("cleared fields not persisted: %s", w.Body.String())
	}
}

func TestDelegationConnectorWindowWhitelistSkillsAndExperts(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	// 安装一个带中文显示名的技能包，验证按名称匹配并注入 SKILL.md 正文。
	manifest := []byte("---\nname: lab-helper\ndescription: 实验步骤说明\n---\nSTEP1: 核对单位。\nSTEP2: 输出表格。\n")
	if _, e := eco.skills.install(skillIdentity{Owner: "acme", Repo: "skills", ID: "lab-helper", Revision: strings.Repeat("a", 40)}, manifest); e != nil {
		t.Fatal(e)
	}
	store := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	eco.artifacts = store
	ds := eco.delegationServiceValue()
	ds.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"root-m": true, "child-m": true}, nil
	}
	var mu sync.Mutex
	inputs := []delegationModelInput{}
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		mu.Lock()
		inputs = append(inputs, in)
		mu.Unlock()
		if in.NodeID == "root" {
			return delegationModelReply{Text: "总控计划", InputTokens: 2, OutputTokens: 1}, nil
		}
		return delegationModelReply{Text: "结果:" + in.NodeID, InputTokens: 2, OutputTokens: 1}, nil
	}
	// 窗口 A：白名单 github + txdoc；Bot1 绑定技能+专家；Bot2 绑定专家团。
	bodyA := `{"goal":"整理地下水氟迁移资料","main_model":"root-m","project_id":"proj-1","window_id":"w-a",
		"connectors":["github","txdoc","unknown-key"],
		"children":[
			{"id":"bot-a","bot_id":"bot-a","bot_name":"文献","role":"文献调研","model":"child-m","window_id":"w-a","effort":"high",
			 "skills":["lab-helper"],"expert_type":"expert","expert_id":"groundwater-fluoride","expert_name":"地下水氟专家","prompt":"请整理文献"},
			{"id":"bot-b","bot_id":"bot-b","bot_name":"数据","role":"数据分析","model":"child-m","window_id":"w-a",
			 "skills":["不存在的技能"],"expert_type":"team","expert_id":"fluoride-research-team","expert_name":"地下水氟研究团","prompt":"请分析数据"},
			{"id":"bot-c","bot_id":"bot-c","bot_name":"汇总","role":"汇总","model":"child-m","window_id":"w-a",
			 "expertType":"expert","expertId":"data-analysis","expertName":"数据分析专家","prompt":"请汇总"}
		]}`
	v, e := ecoAction(t, eco, "delegate_task", bodyA)
	if e != nil {
		t.Fatalf("delegate_task window A: %v", e)
	}
	raw, _ := json.Marshal(v)
	var out struct {
		OK  bool          `json:"ok"`
		Run delegationRun `json:"run"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || !out.OK {
		t.Fatalf("delegate response A: %v %s", err, raw)
	}
	if len(out.Run.Connectors) != 2 || out.Run.Connectors[0] != "github" || out.Run.Connectors[1] != "txdoc" {
		t.Fatalf("run connectors not normalized/filtered: %+v", out.Run.Connectors)
	}
	if len(out.Run.Nodes) != 4 {
		t.Fatalf("want root + 3 children, got %d nodes", len(out.Run.Nodes))
	}
	nodeByID := map[string]delegationNode{}
	for _, n := range out.Run.Nodes {
		nodeByID[n.ID] = n
	}
	if n := nodeByID["bot-a"]; len(n.Skills) != 1 || n.Skills[0] != "lab-helper" || n.ExpertType != "expert" || n.ExpertID != "groundwater-fluoride" || n.ExpertName != "地下水氟专家" {
		t.Fatalf("child bot-a binding not recorded: %+v", n)
	}
	if n := nodeByID["bot-b"]; len(n.Skills) != 1 || n.ExpertType != "team" || n.ExpertID != "fluoride-research-team" {
		t.Fatalf("child bot-b binding not recorded: %+v", n)
	}
	if n := nodeByID["bot-c"]; n.ExpertType != "expert" || n.ExpertID != "data-analysis" || n.ExpertName != "数据分析专家" {
		t.Fatalf("child camelCase binding not accepted: %+v", n)
	}

	mu.Lock()
	gotInputs := append([]delegationModelInput{}, inputs...)
	mu.Unlock()
	inByNode := map[string]delegationModelInput{}
	for _, in := range gotInputs {
		inByNode[in.NodeID] = in
	}
	rootIn := inByNode["root"]
	rootSys := rootIn.Messages[0].Content
	if !strings.Contains(rootSys, "GitHub") || !strings.Contains(rootSys, "list_repos") || !strings.Contains(rootSys, "腾讯文档") || !strings.Contains(rootSys, "list_docs") {
		t.Fatalf("root should see whitelisted connector tools only: %s", rootSys)
	}
	if strings.Contains(rootSys, "QQ 邮箱") || strings.Contains(rootSys, "tencent-cloudbase") || strings.Contains(rootSys, "STEP1:") {
		t.Fatalf("root leaked non-whitelisted connector or child skill: %s", rootSys)
	}
	if len(rootIn.Connectors) != 2 || rootIn.Connectors[0] != "github" {
		t.Fatalf("root input connectors missing: %+v", rootIn.Connectors)
	}
	aSys := inByNode["bot-a"].Messages[0].Content
	if !strings.Contains(aSys, "lab-helper") || !strings.Contains(aSys, "STEP1: 核对单位") || !strings.Contains(aSys, "地下水氟研究专家") {
		t.Fatalf("bot-a system missing skill body or expert persona: %s", aSys)
	}
	if !strings.Contains(aSys, "GitHub") {
		t.Fatalf("bot-a should also receive window connector manifest: %s", aSys)
	}
	bSys := inByNode["bot-b"].Messages[0].Content
	if !strings.Contains(bSys, "协作专家团分工") || !strings.Contains(bSys, "地下水氟研究团") || !strings.Contains(bSys, "牵头：富集机制与风险评价") {
		t.Fatalf("bot-b system missing team roster/personas: %s", bSys)
	}
	if strings.Contains(bSys, "STEP1: 核对单位") || strings.Contains(bSys, "lab-helper") {
		t.Fatalf("bot-a skill leaked into sibling bot-b: %s", bSys)
	}
	inA := inByNode["bot-a"]
	if len(inA.Skills) != 1 || inA.Skills[0] != "lab-helper" || inA.ExpertType != "expert" || inA.ExpertID != "groundwater-fluoride" {
		t.Fatalf("child input binding missing: %+v", inA)
	}

	// 任务作用域：A 白名单内 github 放行；未在白名单的 qq-mail 被阻断。
	callTool := func(taskID, connector, tool string) map[string]any {
		res, err := ecoAction(t, eco, "call_connector_tool", `{"connector_id":"`+connector+`","tool":"`+tool+`","scope":"task","key":"`+taskID+`","args":{}}`)
		if err != nil {
			t.Fatalf("call_connector_tool %s/%s: %v", connector, tool, err)
		}
		b, _ := json.Marshal(res)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	if res := callTool(out.Run.TaskID, "qq-mail", "check_connection"); res["status"] != "blocked_by_policy" || res["reason"] != "connector_not_selected_for_task" {
		t.Fatalf("non-whitelisted qq-mail should be blocked for window A: %+v", res)
	}
	if res := callTool(out.Run.TaskID, "github", "get_user"); res["status"] == "blocked_by_policy" && res["reason"] == "connector_not_selected_for_task" {
		t.Fatalf("whitelisted github should pass task whitelist for window A: %+v", res)
	}

	// 窗口 B：未传 connectors（空窗口白名单）——无任何连接器上下文，作用域不开放连接器。
	inputs = nil
	bodyB := `{"goal":"无连接器窗口测试","main_model":"root-m","project_id":"proj-1","window_id":"w-b",
		"children":[{"id":"bot-d","bot_id":"bot-d","bot_name":"助手","model":"child-m","window_id":"w-b","prompt":"普通任务"}]}`
	v, e = ecoAction(t, eco, "delegate_task", bodyB)
	if e != nil {
		t.Fatalf("delegate_task window B: %v", e)
	}
	raw, _ = json.Marshal(v)
	out = struct {
		OK  bool          `json:"ok"`
		Run delegationRun `json:"run"`
	}{}
	if err := json.Unmarshal(raw, &out); err != nil || !out.OK {
		t.Fatalf("delegate response B: %v %s", err, raw)
	}
	mu.Lock()
	gotInputs = append([]delegationModelInput{}, inputs...)
	mu.Unlock()
	for _, in := range gotInputs {
		sys := in.Messages[0].Content
		if strings.Contains(sys, "本窗口共享连接器") || strings.Contains(sys, "GitHub") || strings.Contains(sys, "list_repos") {
			t.Fatalf("window B without connectors leaked connector context: %s", sys)
		}
		if len(in.Connectors) != 0 {
			t.Fatalf("window B input connectors should be empty: %+v", in.Connectors)
		}
	}
	if res := callTool(out.Run.TaskID, "github", "get_user"); res["status"] != "blocked_by_policy" || res["reason"] != "connector_not_selected_for_task" {
		t.Fatalf("window B task scope must not allow github: %+v", res)
	}
	// 同一任务中未绑定的 Bot 也不应看到专家/技能块。
	for _, in := range gotInputs {
		if in.NodeID == "bot-d" && (strings.Contains(in.Messages[0].Content, "专家角色增强") || strings.Contains(in.Messages[0].Content, "Bot 绑定技能")) {
			t.Fatalf("unbound bot should not receive expert/skill context: %s", in.Messages[0].Content)
		}
	}
}

func TestProjectOpenFolderAction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())
	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"打开文件夹项目","rootPath":"D:/research/open"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Project project `json:"project"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid := created.Project.ID

	var opened []string
	oldOpen := openProjectFolderFunc
	openProjectFolderFunc = func(p string) error {
		opened = append(opened, p)
		return nil
	}
	defer func() { openProjectFolderFunc = oldOpen }()

	target := filepath.Join(dir, "folder")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"action": "open_folder", "id": pid, "path": target})
	w = alignmentPost(t, h, "/migration/projects", string(body))
	if w.Code != 200 {
		t.Fatalf("open_folder valid: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		OK   bool   `json:"ok"`
		Path string `json:"path"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if !res.OK || res.Path == "" || len(opened) != 1 || opened[0] != res.Path {
		t.Fatalf("open_folder should record canonical existing dir: res=%+v opened=%v", res, opened)
	}

	// 相对路径 / 不存在 / 文件路径 / 缺项目 / 未知项目均应 400/404 且不调用系统打开。
	fileTarget := filepath.Join(dir, "not-a-dir.txt")
	if err := os.WriteFile(fileTarget, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		name string
		body map[string]any
		code int
	}{
		{"relative", map[string]any{"action": "open_folder", "id": pid, "path": `folder\rel`}, 400},
		{"empty", map[string]any{"action": "open_folder", "id": pid, "path": ""}, 400},
		{"missing", map[string]any{"action": "open_folder", "id": pid, "path": filepath.Join(dir, "nope")}, 400},
		{"file", map[string]any{"action": "open_folder", "id": pid, "path": fileTarget}, 400},
		{"unknown_project", map[string]any{"action": "open_folder", "id": strings.Repeat("f", 32), "path": target}, 404},
	}
	for _, tc := range bad {
		raw, _ := json.Marshal(tc.body)
		w := alignmentPost(t, h, "/migration/projects", string(raw))
		if w.Code != tc.code {
			t.Fatalf("open_folder %s: want %d got %d %s", tc.name, tc.code, w.Code, w.Body.String())
		}
	}
	if len(opened) != 1 {
		t.Fatalf("invalid open_folder calls must not launch explorer: %v", opened)
	}
}
