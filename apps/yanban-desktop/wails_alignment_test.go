package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func alignmentPost(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProjectWindowsPersistenceBotsMessagesAndRootPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())
	createBody := `{
		"action":"create","name":"对齐项目","description":"D","instructions":"I",
		"rootPath":"D:/research/align",
		"bots":[
			{"id":"bot-alpha","name":"文献","role":"文献调研","model":"magpie:demo","modelName":"demo","providerKey":"magpie","effort":"high","prompt":"检索文献","soul":"检索文献","tone":1},
			{"bot_id":"bot-beta","name":"数据","role":"数据分析","model":"","providerKey":"magpie","modelName":"demo2","effort":"low","prompt":"分析数据"}
		],
		"windows":[
			{"id":"win-g","name":"群聊","goal":"g","groupEnabled":true,"botIds":["bot-alpha"],"createdAt":111,"isMain":false},
			{"id":"win-p","name":"普通","goal":"p","groupEnabled":false,"botIds":[],"createdAt":222,"isMain":true}
		]
	}`
	w := alignmentPost(t, h, "/migration/projects", createBody)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct{ Project project }
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	pid := created.Project.ID
	if pid == "" || created.Project.RootPath != "D:/research/align" || created.Project.RootPathRaw != "D:/research/align" {
		t.Fatalf("root path not persisted/returned: %+v", created.Project)
	}
	if len(created.Project.Windows) != 2 || len(created.Project.Bots) != 2 {
		t.Fatalf("windows/bots missing: %+v", created.Project)
	}
	if created.Project.Windows[0].ID != "win-g" || !created.Project.Windows[0].GroupEnabled || len(created.Project.Windows[0].BotIDs) != 1 || created.Project.Windows[0].BotIDs[0] != "bot-alpha" {
		t.Fatalf("group window wrong: %+v", created.Project.Windows[0])
	}
	if created.Project.Windows[1].ID != "win-p" || created.Project.Windows[1].GroupEnabled || created.Project.Windows[1].BotIDs == nil || len(created.Project.Windows[1].BotIDs) != 0 || !created.Project.Windows[1].IsMain {
		t.Fatalf("plain window wrong: %+v", created.Project.Windows[1])
	}
	if created.Project.Windows[0].IsMain {
		t.Fatalf("only one main window allowed: %+v", created.Project.Windows)
	}
	beta := created.Project.Bots[1]
	if beta["id"] != "bot-beta" || beta["bot_id"] != "bot-beta" || beta["model"] != "magpie:demo2" || beta["modelName"] != "demo2" {
		t.Fatalf("bot normalization wrong: %+v", beta)
	}

	// 重启后（新实例读同一文件）窗口 / Bot / 根目录保持。
	p2 := &projects{path: path}
	h2 := p2.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"list"}`)
	var all []project
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil || len(all) != 1 {
		t.Fatalf("list after restart: %v %s", err, w.Body.String())
	}
	if len(all[0].Windows) != 2 || len(all[0].Bots) != 2 || all[0].RootPath != "D:/research/align" {
		t.Fatalf("restart lost data: %+v", all[0])
	}

	// 改名 + 原地启用群聊 + 删除非最后窗口：墓碑持久化，最后 1 个窗口禁删。
	patch := `{"action":"update","id":"` + pid + `","windows":[
		{"id":"win-g","name":"群聊改名","goal":"g2","groupEnabled":true,"botIds":["bot-alpha"],"createdAt":111,"isMain":true}
	]}`
	w = alignmentPost(t, h2, "/migration/projects", patch)
	if w.Code != 200 {
		t.Fatalf("update windows: %d %s", w.Code, w.Body.String())
	}
	var updated struct{ Project project }
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Project.Name != "对齐项目" || updated.Project.Description != "D" {
		t.Fatalf("patch wiped project fields: %+v", updated.Project)
	}
	if len(updated.Project.Windows) != 1 || updated.Project.Windows[0].Name != "群聊改名" || !updated.Project.Windows[0].IsMain {
		t.Fatalf("window patch wrong: %+v", updated.Project.Windows)
	}
	if len(updated.Project.Tombstones) != 1 || updated.Project.Tombstones[0].ID != "win-p" || updated.Project.Tombstones[0].Name != "普通" {
		t.Fatalf("auto tombstone missing: %+v", updated.Project.Tombstones)
	}
	w = alignmentPost(t, h2, "/migration/projects", `{"action":"update","id":"`+pid+`","windows":[]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "last_window_forbidden") {
		t.Fatalf("deleting last window must fail: %d %s", w.Code, w.Body.String())
	}
	// 重启后墓碑仍在。
	p3 := &projects{path: path}
	h3 := p3.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h3, "/migration/projects", `{"action":"list"}`)
	all = nil
	_ = json.Unmarshal(w.Body.Bytes(), &all)
	if len(all) != 1 || len(all[0].Tombstones) != 1 || all[0].Tombstones[0].Name != "普通" {
		t.Fatalf("tombstone not persisted: %s", w.Body.String())
	}

	// rootPath 单独 patch 不清空其他字段。
	w = alignmentPost(t, h3, "/migration/projects", `{"action":"update","id":"`+pid+`","root_path":"D:/research/moved"}`)
	if w.Code != 200 {
		t.Fatalf("root patch: %d %s", w.Code, w.Body.String())
	}
	updated = struct{ Project project }{}
	_ = json.Unmarshal(w.Body.Bytes(), &updated)
	if updated.Project.RootPath != "D:/research/moved" || updated.Project.Name != "对齐项目" || len(updated.Project.Windows) != 1 {
		t.Fatalf("root patch wrong: %+v", updated.Project)
	}

	// 项目窗口消息落盘 + 按窗口过滤 + 重启保留。
	msgBody := `{"action":"messages_append","id":"` + pid + `","messages":[
		{"id":"m1","from":"user","text":"任务一","windowId":"win-g","roomId":"win-g","ts":1000},
		{"id":"m2","from":"bot-alpha","botName":"文献","role":"文献调研","text":"完成","windowId":"win-g","roomId":"win-g","modelUsed":"demo","effortUsed":"high","ts":1001},
		{"id":"m3","from":"user","text":"普通消息","windowId":"win-p","roomId":"win-p","ts":1002}
	]}`
	w = alignmentPost(t, h3, "/migration/projects", msgBody)
	if w.Code != 200 {
		t.Fatalf("messages_append: %d %s", w.Code, w.Body.String())
	}
	p4 := &projects{path: path}
	h4 := p4.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h4, "/migration/projects", `{"action":"messages_list","id":"`+pid+`","window_id":"win-g"}`)
	var msgOut struct {
		OK       bool             `json:"ok"`
		Messages []projectMessage `json:"messages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &msgOut); err != nil || !msgOut.OK || len(msgOut.Messages) != 2 || msgOut.Messages[1].BotName != "文献" {
		t.Fatalf("messages_list filtered: %v %s", err, w.Body.String())
	}
	w = alignmentPost(t, h4, "/migration/projects", `{"action":"messages_list","id":"`+pid+`"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &msgOut)
	if len(msgOut.Messages) != 3 {
		t.Fatalf("messages_list all: %s", w.Body.String())
	}
}

func TestProjectLegacyRoomsMigrationAndBotFiltering(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.json")
	p := &projects{path: path}
	h := p.middleware(http.NotFoundHandler())
	body := `{"action":"create","name":"旧房间迁移","bots":[{"id":"b1","name":"一","role":"一"}],
		"rooms":[
			{"id":"r1","name":"旧房间","botIds":["b1"]},
			{"id":"r2","name":"显式空白","groupEnabled":false,"botIds":[],"explicitMembers":true}
		]}`
	w := alignmentPost(t, h, "/migration/projects", body)
	if w.Code != 200 {
		t.Fatalf("legacy create: %d %s", w.Code, w.Body.String())
	}
	var out struct{ Project project }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Project.Windows) != 2 {
		t.Fatalf("legacy rooms not migrated: %+v", out.Project)
	}
	w1, w2 := out.Project.Windows[0], out.Project.Windows[1]
	if w1.ID != "r1" || !w1.GroupEnabled || len(w1.BotIDs) != 1 || w1.BotIDs[0] != "b1" {
		t.Fatalf("legacy default should enable group: %+v", w1)
	}
	if w2.ID != "r2" || w2.GroupEnabled || len(w2.BotIDs) != 0 {
		t.Fatalf("legacy explicit false/empty wrong: %+v", w2)
	}
	// 未知 Bot 被过滤，合法 [] 保留。
	upd := `{"action":"update","id":"` + out.Project.ID + `","windows":[
		{"id":"r1","name":"r1","groupEnabled":true,"botIds":["b1","ghost"]},
		{"id":"r3","name":"空","groupEnabled":true,"botIds":[]}
	]}`
	w = alignmentPost(t, h, "/migration/projects", upd)
	if w.Code != 200 {
		t.Fatalf("filter update: %d %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Project.Windows[0].BotIDs) != 1 || len(out.Project.Windows[1].BotIDs) != 0 {
		t.Fatalf("botIds filter wrong: %+v", out.Project.Windows)
	}
}

func TestProjectBotDTOAliasFieldsAndDerivedModel(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	eco.delegation.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"magpie:demo": true, "magpie:demo2": true}, nil
	}
	p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return "acct-test" })}
	h := p.middleware(http.NotFoundHandler())
	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"Bot 项目"}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct{ Project project }
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid := created.Project.ID
	save := `{"action":"bot_save","id":"` + pid + `","name":"文献助手","role":"文献调研","template_id":"default",
		"model":"magpie:demo","modelName":"Demo","providerKey":"magpie","effort":"High","prompt":"检索并总结文献","soul":"检索并总结文献"}`
	w = alignmentPost(t, h, "/migration/projects", save)
	if w.Code != 200 {
		t.Fatalf("bot_save: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Bots []projectBot `json:"bots"`
		Bot  projectBot   `json:"bot"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	var got projectBot
	for _, b := range res.Bots {
		if b.Name == "文献助手" {
			got = b
		}
	}
	if got.ID == "" || got.AliasID != got.ID || got.ModelName != "Demo" || got.ProviderKey != "magpie" || got.Effort != "high" || got.Prompt == "" || got.Goal == "" {
		t.Fatalf("bot fields not round-tripped: %+v raw=%s", got, w.Body.String())
	}
	botID := got.ID
	// JSON 同时返回 bot_id 与 id（同值）。
	var raw struct {
		Bots []map[string]any `json:"bots"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &raw)
	if len(raw.Bots) == 0 || raw.Bots[0]["id"] != botID || raw.Bots[0]["bot_id"] != botID || raw.Bots[0]["modelName"] != "Demo" {
		t.Fatalf("bot DTO alias missing: %s", w.Body.String())
	}
	// 仅传 providerKey+modelName 也可派生 model 并保存。
	edit := `{"action":"bot_save","id":"` + pid + `","bot_id":"` + botID + `","name":"文献助手2","role":"文献调研","template_id":"default",
		"providerKey":"magpie","modelName":"demo2","prompt":"检索"}`
	w = alignmentPost(t, h, "/migration/projects", edit)
	if w.Code != 200 {
		t.Fatalf("bot edit derived model: %d %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	for _, b := range res.Bots {
		if b.ID == botID && (b.Model != "magpie:demo2" || b.ModelName != "demo2") {
			t.Fatalf("derived model wrong: %+v", b)
		}
	}
	// 重启后 bot_list 保留字段与别名。
	p2 := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return "acct-test" })}
	w = alignmentPost(t, p2.middleware(http.NotFoundHandler()), "/migration/projects", `{"action":"bot_list","id":"`+pid+`"}`)
	if w.Code != 200 {
		t.Fatalf("bot_list restart: %d %s", w.Code, w.Body.String())
	}
	var list struct {
		Bots []projectBot `json:"bots"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	found := false
	for _, b := range list.Bots {
		if b.ID == botID && b.AliasID == botID && b.Model == "magpie:demo2" && b.Effort == "high" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bot not persisted after restart: %s", w.Body.String())
	}
	// 无 goal/prompt/soul 仍按原规则拒绝。
	if w := alignmentPost(t, h, "/migration/projects", `{"action":"bot_save","id":"`+pid+`","template_id":"default"}`); w.Code != 400 {
		t.Fatalf("empty goal should reject: %d %s", w.Code, w.Body.String())
	}
}

func TestDelegateTaskCarriesBotWindowEffortAndSavesArtifacts(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	store := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	eco.artifacts = store
	ds := eco.delegationServiceValue()
	ds.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"root-m": true, "child-m": true}, nil
	}
	var mu sync.Mutex
	var inputs []delegationModelInput
	ds.runModel = func(ctx context.Context, model string, in delegationModelInput) (delegationModelReply, error) {
		mu.Lock()
		inputs = append(inputs, in)
		mu.Unlock()
		if in.NodeID == "root" {
			return delegationModelReply{Text: "总控计划", InputTokens: 3, OutputTokens: 2, UsageSource: "provider"}, nil
		}
		return delegationModelReply{Text: "# 文献综述\n地下水氟迁移研究进展。", InputTokens: 4, OutputTokens: 5, UsageSource: "provider"}, nil
	}
	body := `{"goal":"梳理地下水氟迁移文献","main_model":"root-m","project_id":"proj-1","window_id":"win-1",
		"children":[{"id":"bot-a","bot_id":"bot-a","bot_name":"文献","role":"文献调研","model":"child-m","window_id":"win-1","effort":"high","prompt":"【角色】文献调研\n【思考档位】high\n梳理文献"}]}`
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
		t.Fatalf("delegate response: %v %s", err, raw)
	}
	if out.Run.TaskID == "" || out.Run.ProjectID != "proj-1" || out.Run.WindowID != "win-1" {
		t.Fatalf("run attribution missing: %+v", out.Run)
	}
	var child *delegationNode
	for i := range out.Run.Nodes {
		if out.Run.Nodes[i].Depth > 0 {
			child = &out.Run.Nodes[i]
		}
	}
	if child == nil || child.BotName != "文献" || child.BotID != "bot-a" || child.WindowID != "win-1" || child.Role != "child" || child.Depth != 1 || child.Effort != "high" {
		t.Fatalf("child node attribution wrong: %+v", child)
	}
	mu.Lock()
	var childInput *delegationModelInput
	for i := range inputs {
		if inputs[i].NodeID != "root" {
			childInput = &inputs[i]
		}
	}
	mu.Unlock()
	if childInput == nil || childInput.Effort != "high" || childInput.BotName != "文献" || childInput.BotID != "bot-a" || childInput.WindowID != "win-1" {
		t.Fatalf("model input attribution/effort missing: %+v", childInput)
	}
	// 真实产物落库：project_id / window_id / content 非空。
	listW := alignmentPost(t, store.middleware(http.NotFoundHandler()), "/migration/artifacts", `{"action":"list"}`)
	var arts []artifact
	if err := json.Unmarshal(listW.Body.Bytes(), &arts); err != nil {
		t.Fatalf("artifact list: %v %s", err, listW.Body.String())
	}
	if len(arts) != 1 {
		t.Fatalf("want 1 task artifact, got %d: %s", len(arts), listW.Body.String())
	}
	a := arts[0]
	if a.ProjectID != "proj-1" || a.WindowID != "win-1" || a.Source != "任务产物" || !strings.Contains(a.Content, "文献综述") || len(a.Versions) == 0 || !strings.Contains(a.Versions[len(a.Versions)-1].Content, "文献综述") {
		t.Fatalf("task artifact wrong: %+v", a)
	}
	// 同窗口同一 Bot 再次任务 -> 追加版本且仍归属原窗口。
	if _, e := ecoAction(t, eco, "delegate_task", body); e != nil {
		t.Fatal(e)
	}
	listW = alignmentPost(t, store.middleware(http.NotFoundHandler()), "/migration/artifacts", `{"action":"list"}`)
	arts = nil
	_ = json.Unmarshal(listW.Body.Bytes(), &arts)
	if len(arts) != 1 || len(arts[0].Versions) != 2 {
		t.Fatalf("same window/bot should version artifact: %s", listW.Body.String())
	}
}

func TestArtifactsProjectWindowFieldsScopeAndListContent(t *testing.T) {
	store := &artifactStore{path: filepath.Join(t.TempDir(), "artifacts.json")}
	h := store.middleware(http.NotFoundHandler())
	body := `{"action":"create","title":"任务产出.md","kind":"markdown","content":"第一版正文","project_id":"p1","window_id":"w1","project_name":"项目一","window_name":"窗口一","path":"output/任务产出.md","source":"任务产物"}`
	w := alignmentPost(t, h, "/migration/artifacts", body)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	list := func() []artifact {
		w := alignmentPost(t, h, "/migration/artifacts", `{"action":"list"}`)
		var rows []artifact
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatalf("list json: %v %s", err, w.Body.String())
		}
		return rows
	}
	rows := list()
	if len(rows) != 1 || rows[0].ProjectID != "p1" || rows[0].WindowID != "w1" || rows[0].ProjectName != "项目一" || rows[0].WindowName != "窗口一" || rows[0].Path != "output/任务产出.md" || rows[0].Content != "第一版正文" || rows[0].Versions[0].Content != "第一版正文" {
		t.Fatalf("artifact fields/list content wrong: %+v", rows)
	}
	// 同标题不同窗口应是独立 artifact。
	w = alignmentPost(t, h, "/migration/artifacts", `{"action":"create","title":"任务产出.md","kind":"markdown","content":"窗口二正文","project_id":"p1","window_id":"w2"}`)
	if w.Code != 200 {
		t.Fatalf("create w2: %d %s", w.Code, w.Body.String())
	}
	if rows = list(); len(rows) != 2 {
		t.Fatalf("cross-window artifacts must be separate: %+v", rows)
	}
	// 同项目+窗口+标题追加版本。
	w = alignmentPost(t, h, "/migration/artifacts", `{"action":"create","title":"任务产出.md","kind":"markdown","content":"第一版修订","project_id":"p1","window_id":"w1"}`)
	if w.Code != 200 {
		t.Fatalf("version: %d %s", w.Code, w.Body.String())
	}
	for _, a := range list() {
		if a.WindowID == "w1" && (len(a.Versions) != 2 || a.Content != "第一版修订") {
			t.Fatalf("scoped versioning wrong: %+v", a)
		}
	}
}

type alignmentRecordingModel struct {
	mu       sync.Mutex
	last     []chatMessage
	captured bool
}

func (m *alignmentRecordingModel) reply(ctx context.Context, msgs []chatMessage) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = append([]chatMessage{}, msgs...)
	m.captured = true
	return "好的", nil
}

func TestChatContextWindowValidationPersistenceAndTruncation(t *testing.T) {
	// 假 Magpie 网关：一个有档位模型 + 一个无档位小窗口模型。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[
			{"id":"demo","name":"Demo","context_window":1000000,"max_input_tokens":900000,"supported_context_windows":[1000000,200000]},
			{"id":"small","name":"Small","context_window":100000}
		]}`)
	}))
	defer upstream.Close()
	gw := newMagpieGateway()
	gw.key = func() string { return "" }
	gw.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: upstream.URL + "/v1"}} }
	hub := newModelHub(nil, nil, gw, nil)

	// /migration/models 透出上下文字段。
	mw := httptest.NewRecorder()
	hub.middleware(http.NotFoundHandler()).ServeHTTP(mw, httptest.NewRequest("GET", "/migration/models", nil))
	if mw.Code != 200 {
		t.Fatalf("models: %d %s", mw.Code, mw.Body.String())
	}
	var cat modelCatalog
	if err := json.Unmarshal(mw.Body.Bytes(), &cat); err != nil {
		t.Fatalf("models json: %v %s", err, mw.Body.String())
	}
	byID := map[string]catalogModel{}
	for _, m := range cat.Models {
		byID[m.ID] = m
	}
	demo := byID["magpie:demo"]
	if demo.ContextWindow != 1000000 || demo.MaxInputTokens != 900000 || len(demo.SupportedContextWindows) != 2 || demo.SupportedContextWindows[0] != 200000 || demo.SupportedContextWindows[1] != 1000000 {
		t.Fatalf("catalog context fields wrong: %+v", demo)
	}
	if small := byID["magpie:small"]; small.ContextWindow != 100000 || len(small.SupportedContextWindows) != 0 {
		t.Fatalf("catalog small model wrong: %+v", small)
	}
	// /migration/magpie-models 解析同样透出。
	parsed, ok := magpieParseModels([]byte(`{"data":[{"id":"m","context_window":200000,"max_input_tokens":180000,"supported_context_windows":[200000,1000000]}]}`))
	if !ok || len(parsed) != 1 || parsed[0].ContextWindow != 200000 || parsed[0].MaxInputTokens != 180000 || len(parsed[0].SupportedContextWindows) != 2 {
		t.Fatalf("magpie-models parse context fields wrong: %+v", parsed)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "conversations.json")
	s := newChatStore(path)
	s.hub = hub
	h := s.middleware(http.NotFoundHandler())

	setCtx := func(body string) (int, map[string]any) {
		w := alignmentPost(t, h, "/migration/chat", body)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := setCtx(`{"action":"set_context_window","model":"magpie:demo","context_window":200000}`); code != 200 || out["ok"] != true {
		t.Fatalf("set default context: %d %v", code, out)
	}
	if code, out := setCtx(`{"action":"set_context_window","model":"magpie:demo","context_window":300000}`); code != 400 || out["error_code"] != "context_window_unsupported" {
		t.Fatalf("unsupported tier should 400: %d %v", code, out)
	}
	if code, out := setCtx(`{"action":"set_context_window","model":"magpie:small","context_window":200000}`); code != 400 || out["error_code"] != "context_window_exceeded" {
		t.Fatalf("exceeded cap should 400: %d %v", code, out)
	}
	if code, out := setCtx(`{"action":"set_context_window","model":"magpie:demo","context_window":1000}`); code != 400 || out["error_code"] != "invalid_context_window" {
		t.Fatalf("invalid context should 400: %d %v", code, out)
	}
	// 会话级保存 + 重启保留。
	const convID = "0123456789abcdef0123456789abcdef"
	conv := conversation{ID: convID, Title: "旧对话", Messages: []chatMessage{}}
	for i := 0; i < 8; i++ {
		conv.Messages = append(conv.Messages,
			chatMessage{Role: "user", Content: strings.Repeat("旧问题内容", 300)},
			chatMessage{Role: "assistant", Content: strings.Repeat("旧回答内容", 300)})
	}
	if e := s.write([]conversation{conv}); e != nil {
		t.Fatal(e)
	}
	if code, out := setCtx(`{"action":"set_context_window","id":"` + convID + `","model":"magpie:demo","context_window":1000000}`); code != 200 || out["pending"] != false {
		t.Fatalf("set conv context: %d %v", code, out)
	}
	// 忙时保存，返回 pending 并在下一轮生效。
	s.mu.Lock()
	s.busy[convID] = true
	s.mu.Unlock()
	if code, out := setCtx(`{"action":"set_context_window","id":"` + convID + `","model":"magpie:demo","context_window":200000}`); code != 200 || out["pending"] != true {
		t.Fatalf("busy set should mark pending: %d %v", code, out)
	}
	s.mu.Lock()
	delete(s.busy, convID)
	s.mu.Unlock()
	s2 := newChatStore(path)
	s2.hub = hub
	w := alignmentPost(t, s2.middleware(http.NotFoundHandler()), "/migration/chat", `{"action":"get_context_window","id":"`+convID+`"}`)
	var got struct {
		OK            bool  `json:"ok"`
		ContextWindow int64 `json:"context_window"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if !got.OK || got.ContextWindow != 200000 {
		t.Fatalf("context window not persisted: %s", w.Body.String())
	}

	// 发送时按会话选择的 4096 窗口真实截断历史。
	s2.models["compatible"] = &alignmentRecordingModel{}
	s2.hub = nil // 避免 fake hub 不含 compatible 模型元数据
	s3 := newChatStore(path)
	rec := &alignmentRecordingModel{}
	s3.models["compatible"] = rec
	h3 := s3.middleware(http.NotFoundHandler())
	w = alignmentPost(t, h3, "/migration/chat", `{"action":"set_context_window","id":"`+convID+`","model":"compatible","context_window":4096}`)
	if w.Code != 200 {
		t.Fatalf("set 4096: %d %s", w.Code, w.Body.String())
	}
	w = alignmentPost(t, h3, "/migration/chat", `{"action":"send","id":"`+convID+`","model":"compatible","text":"这是最新问题"}`)
	if w.Code != 200 {
		t.Fatalf("send with context window: %d %s", w.Code, w.Body.String())
	}
	rec.mu.Lock()
	msgs := append([]chatMessage{}, rec.last...)
	rec.mu.Unlock()
	if len(msgs) == 0 || len(msgs) >= len(conv.Messages)+1 {
		t.Fatalf("history was not truncated: got %d messages, full would be %d", len(msgs), len(conv.Messages)+1)
	}
	var total int64
	for _, m := range msgs {
		total += chatMessageTokens(m)
	}
	if total > 4096 {
		t.Fatalf("truncated request still exceeds window: %d tokens", total)
	}
	if msgs[len(msgs)-1].Content != "这是最新问题" {
		t.Fatalf("latest user message lost: %+v", msgs[len(msgs)-1])
	}
}

func TestCollabContinueTurnAllowsStopped(t *testing.T) {
	r, owner, a, _ := prodRoomFixture(t)
	if _, e := r.sendRich(owner, roomSendInput{Operation: "op-wake", Text: "开始任务", Mentions: []string{a.ID}}); e != nil {
		t.Fatal(e)
	}
	if e := r.stopMember(owner, a.ID, false); e != nil {
		t.Fatal(e)
	}
	view, e := r.stateView()
	if e != nil {
		t.Fatal(e)
	}
	stopped := false
	for _, turn := range view.Turns {
		if turn.Member == "助理A" && turn.State == "stopped" {
			stopped = true
		}
	}
	if !stopped {
		t.Fatalf("turn should be stopped: %+v", view.Turns)
	}
	if e := r.continueTurn(owner, a.ID, false); e != nil {
		t.Fatalf("continue on stopped turn should be allowed: %v", e)
	}
	view, _ = r.stateView()
	working := false
	for _, turn := range view.Turns {
		if turn.Member == "助理A" && turn.State == "working" {
			working = true
		}
	}
	if !working {
		t.Fatalf("continue did not re-wake stopped turn: %+v", view.Turns)
	}
}

func TestProjectMessagesPerWindowCap(t *testing.T) {
	dir := t.TempDir()
	p := &projects{path: filepath.Join(dir, "projects.json")}
	h := p.middleware(http.NotFoundHandler())
	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"容量"}`)
	var created struct{ Project project }
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid := created.Project.ID
	for batch := 0; batch < 3; batch++ {
		var msgs []string
		for i := 0; i < 100; i++ {
			id := fmt.Sprintf("m-%d", batch*100+i)
			msgs = append(msgs, fmt.Sprintf(`{"id":"%s","from":"user","text":"消息 %s","windowId":"w1","ts":%d}`, id, id, time.Now().UnixMilli()+int64(batch*100+i)))
		}
		body := `{"action":"messages_append","id":"` + pid + `","messages":[` + strings.Join(msgs, ",") + `]}`
		if w := alignmentPost(t, h, "/migration/projects", body); w.Code != 200 {
			t.Fatalf("batch append: %d %s", w.Code, w.Body.String())
		}
	}
	w = alignmentPost(t, h, "/migration/projects", `{"action":"messages_list","id":"`+pid+`"}`)
	var out struct {
		Messages []projectMessage `json:"messages"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Messages) != 200 || out.Messages[0].ID != "m-100" || out.Messages[199].ID != "m-299" {
		t.Fatalf("per-window cap wrong: len=%d first=%v last=%v", len(out.Messages), out.Messages[0].ID, out.Messages[len(out.Messages)-1].ID)
	}
}

func TestProjectWindowsPersistenceOnMobileSyncFixtureNotTouched(t *testing.T) {
	// 仅确保新增字段不破坏既有项目读取校验（旧数据无 windows/bots 可正常 list）。
	dir := t.TempDir()
	old := `[{"id":"0123456789abcdef0123456789abcdef","name":"旧项目","description":"","instructions":"","created_at_ms":1,"updated_at_ms":2,"task_count":0}]`
	path := filepath.Join(dir, "projects.json")
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	p := &projects{path: path}
	w := alignmentPost(t, p.middleware(http.NotFoundHandler()), "/migration/projects", `{"action":"list"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "旧项目") {
		t.Fatalf("legacy project list broken: %d %s", w.Code, w.Body.String())
	}
}

func TestProjectMessagesMissingWindowMapToMainWindow(t *testing.T) {
	dir := t.TempDir()
	p := &projects{path: filepath.Join(dir, "projects.json")}
	h := p.middleware(http.NotFoundHandler())
	w := alignmentPost(t, h, "/migration/projects", `{"action":"create","name":"主窗口映射","windows":[
		{"id":"w-plain","name":"普通","groupEnabled":false,"botIds":[],"isMain":false},
		{"id":"w-main-custom","name":"主窗","groupEnabled":false,"botIds":[],"isMain":true}
	]}`)
	if w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var created struct{ Project project }
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	pid := created.Project.ID
	body := `{"action":"messages_append","id":"` + pid + `","messages":[
		{"id":"orphan-1","from":"user","text":"没有窗口归属","ts":1000},
		{"id":"w-plain-1","from":"user","text":"显式普通窗口","windowId":"w-plain","ts":1001}
	]}`
	if w := alignmentPost(t, h, "/migration/projects", body); w.Code != 200 {
		t.Fatalf("append: %d %s", w.Code, w.Body.String())
	}
	w = alignmentPost(t, h, "/migration/projects", `{"action":"messages_list","id":"`+pid+`","window_id":"w-main-custom"}`)
	var out struct {
		Messages []projectMessage `json:"messages"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Messages) != 1 || out.Messages[0].ID != "orphan-1" || out.Messages[0].WindowID != "w-main-custom" {
		t.Fatalf("missing window message should map to main window: %s", w.Body.String())
	}
	w = alignmentPost(t, h, "/migration/projects", `{"action":"messages_list","id":"`+pid+`","window_id":"w-plain"}`)
	out.Messages = nil
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Messages) != 1 || out.Messages[0].ID != "w-plain-1" {
		t.Fatalf("explicit window message moved: %s", w.Body.String())
	}
}

func TestTruncateChatMessagesLinearAndPreservesNewest(t *testing.T) {
	huge := strings.Repeat("a", 200000)
	msgs := []chatMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: huge},
		{Role: "assistant", Content: strings.Repeat("b", 200000)},
		{Role: "user", Content: "最新问题"},
	}
	start := time.Now()
	out := truncateChatMessagesToWindow(msgs, 4096)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("truncation too slow for long ASCII messages: %v", elapsed)
	}
	var total int64
	for _, m := range out {
		total += chatMessageTokens(m)
	}
	if total > 4096 {
		t.Fatalf("truncated messages still exceed window: %d", total)
	}
	if len(out) == 0 || out[len(out)-1].Content != "最新问题" {
		t.Fatalf("latest user message must be preserved: %+v", out)
	}
	keepSystem := false
	for _, m := range out {
		if m.Role == "system" && m.Content == "系统提示" {
			keepSystem = true
		}
	}
	if !keepSystem {
		t.Fatalf("system prompt should be preserved when history can absorb trimming: %+v", out)
	}

	// 单条超长最新消息也必须被裁剪到窗口内且不为空。
	only := []chatMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: strings.Repeat("x", 100000)},
	}
	out = truncateChatMessagesToWindow(only, 4096)
	total = 0
	for _, m := range out {
		total += chatMessageTokens(m)
	}
	if total > 4096 || len(out) == 0 || out[len(out)-1].Content == "" {
		t.Fatalf("oversized latest message not trimmed correctly: total=%d count=%d", total, len(out))
	}
}

func TestMobileSyncPreservesProjectWindowsBotsRootAndTombstones(t *testing.T) {
	src := syncProjectItem{
		ID: "p1", Name: "同步项目", Created: 1, Updated: 2, RootPath: "D:/research/sync",
		Windows:    []projectWindow{{ID: "w1", Name: "主窗", GroupEnabled: true, BotIDs: []string{"b1"}, CreatedAt: 11, IsMain: true}},
		Tombstones: []projectWindowTombstone{{ID: "w0", Name: "旧窗", DeletedAt: 9}},
		Bots:       []map[string]any{{"id": "b1", "bot_id": "b1", "name": "助手", "effort": "high"}},
	}
	proj := projectFromSync(src)
	back := syncFromProject(proj)
	if back.RootPath != "D:/research/sync" || proj.RootPath != "D:/research/sync" || proj.FolderPath != "D:/research/sync" {
		t.Fatalf("root path lost in sync conversion: %+v / %+v", proj, back)
	}
	if len(back.Windows) != 1 || back.Windows[0].ID != "w1" || !back.Windows[0].GroupEnabled || len(back.Windows[0].BotIDs) != 1 {
		t.Fatalf("windows lost in sync conversion: %+v", back.Windows)
	}
	if len(back.Tombstones) != 1 || back.Tombstones[0].Name != "旧窗" || len(back.Bots) != 1 {
		t.Fatalf("tombstones/bots lost in sync conversion: %+v", back)
	}
	// 旧客户端上行载荷缺省扩展字段：合并时应保留本机已有窗口/墓碑/Bot/根目录。
	legacyPayload := `{"id":"p1","name":"同步项目改名","description":"","instructions":"","created_at_ms":1,"updated_at_ms":3,"task_count":0}`
	out := applyRemoteProject([]syncProjectItem{src}, remoteSyncEntry{
		Kind: "project", SyncID: "p1", UpdatedAtMS: 3,
		Item: mobileSyncCloudItem{Kind: "project", SyncID: "p1", Payload: legacyPayload},
	})
	if len(out) != 1 || out[0].Name != "同步项目改名" {
		t.Fatalf("remote rename not applied: %+v", out)
	}
	if out[0].RootPath != "D:/research/sync" || len(out[0].Windows) != 1 || len(out[0].Tombstones) != 1 || len(out[0].Bots) != 1 {
		t.Fatalf("legacy remote payload wiped local extended fields: %+v", out[0])
	}
}
