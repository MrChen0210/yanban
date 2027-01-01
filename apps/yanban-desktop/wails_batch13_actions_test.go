package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func batch13NewEco(t *testing.T) (*ecosystemService, string) {
	t.Helper()
	dir := t.TempDir()
	skillsRoot := filepath.Join(dir, "skills")
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: skillsRoot})
	// 固定文件系统技能根目录到本测试临时目录，避免宿主环境变量干扰。
	eco.fsSkills = newSkillFSService(dir)
	return eco, dir
}

func TestBatch13SkillCreateFilesystemDiscoveryAndDualSwitches(t *testing.T) {
	eco, dir := batch13NewEco(t)
	t.Setenv("YANBAN_SKILLS_PROJECT_DIR", filepath.Join(dir, "skills", "project"))
	t.Setenv("YANBAN_SKILLS_CUSTOM_DIR", filepath.Join(dir, "skills", "custom"))
	t.Setenv("YANBAN_SKILLS_USER_DIR", filepath.Join(dir, "skills", "user"))
	// 重新构建以读取固定的技能根目录。
	eco.fsSkills = newSkillFSService(dir)

	// 1) 创建：目录只含 SKILL.md，frontmatter 仅 name+description，落盘并出现在已安装列表。
	created := mustEcoAction(t, eco, "skill_create", mustJSONString(map[string]any{
		"name": "fluoride-check", "description": "地下水氟含量检测与风险评价流程",
		"content": "# 操作步骤\n1. 核对氟含量单位 mg/L。\n2. 对照地下水质量标准给出结论。",
	}))
	if created["ok"] != true || created["created"] != true {
		t.Fatalf("skill_create result wrong: %+v", created)
	}
	skillPath := filepath.Join(dir, "skills", "custom", "fluoride-check", "SKILL.md")
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("SKILL.md not written: %v", err)
	}
	if !strings.Contains(string(raw), "name: 'fluoride-check'") || !strings.Contains(string(raw), "description: '地下水氟含量检测与风险评价流程'") {
		t.Fatalf("frontmatter wrong: %s", raw)
	}
	entries, _ := os.ReadDir(filepath.Dir(skillPath))
	if len(entries) != 1 || entries[0].Name() != "SKILL.md" {
		t.Fatalf("skill directory should only contain SKILL.md, got %v", entries)
	}
	frontmatterLines := []string{}
	inFM := false
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "---" {
			if !inFM {
				inFM = true
			} else {
				break
			}
			continue
		}
		if inFM && strings.TrimSpace(line) != "" {
			frontmatterLines = append(frontmatterLines, strings.SplitN(line, ":", 2)[0])
		}
	}
	if strings.Join(frontmatterLines, ",") != "name,description" {
		t.Fatalf("frontmatter exposes extra fields: %v", frontmatterLines)
	}
	lib := mustEcoAction(t, eco, "skill_library", `{}`)
	found := false
	for _, row := range lib["skills"].([]map[string]any) {
		if row["id"] == "fluoride-check" {
			found = true
			if row["description"] != "地下水氟含量检测与风险评价流程" || row["source_kind"] != "filesystem" || row["enabled"] != true || row["auto_match"] != true {
				t.Fatalf("filesystem skill row wrong: %+v", row)
			}
			dirMap, _ := row["directory"].(map[string]any)
			if len(dirMap) != 2 || dirMap["name"] != "fluoride-check" {
				t.Fatalf("directory fields should only name+description: %+v", dirMap)
			}
		}
	}
	if !found {
		t.Fatalf("created skill missing from skill_library: %+v", lib["skills"])
	}
	// 同名再创建默认拒绝；overwrite=true 可更新。
	if _, e := ecoAction(t, eco, "skill_create", mustJSONString(map[string]any{"name": "fluoride-check", "description": "x", "content": "body"})); e == nil {
		t.Fatal("duplicate skill_create accepted without overwrite")
	}
	if _, e := ecoAction(t, eco, "skill_create", mustJSONString(map[string]any{"name": "../evil", "description": "x", "content": "body"})); e == nil {
		t.Fatal("path traversal skill name accepted")
	}

	// 2) 一层发现：非法目录跳过并警告，合法技能仍加载。
	badDir := filepath.Join(dir, "skills", "custom", "bad-manifest")
	_ = os.MkdirAll(badDir, 0o700)
	_ = os.WriteFile(filepath.Join(badDir, "SKILL.md"), []byte("---\nname: wrong\ndescription: x\n---\nbody\n"), 0o600)
	noFM := filepath.Join(dir, "skills", "custom", "no-frontmatter")
	_ = os.MkdirAll(noFM, 0o700)
	_ = os.WriteFile(filepath.Join(noFM, "SKILL.md"), []byte("just body without frontmatter"), 0o600)
	lib = mustEcoAction(t, eco, "skill_library", `{}`)
	warns := lib["warnings"].([]string)
	joinedWarn := strings.Join(warns, " | ")
	if !strings.Contains(joinedWarn, "bad-manifest") || !strings.Contains(joinedWarn, "no-frontmatter") {
		t.Fatalf("invalid skill dirs not skipped with warning: %v", warns)
	}
	still := false
	for _, row := range lib["skills"].([]map[string]any) {
		if row["id"] == "fluoride-check" {
			still = true
		}
		if row["id"] == "bad-manifest" || row["id"] == "no-frontmatter" {
			t.Fatalf("invalid skill listed: %+v", row)
		}
	}
	if !still {
		t.Fatal("valid skill disappeared when invalid dirs exist")
	}

	// 3) 项目 > 自定义 > 用户 优先级（同名遮蔽并警告）。
	_, _ = mustEcoActionErrSkipped(eco, "skill_create", map[string]any{"name": "geo-skill", "description": "用户层描述", "content": "用户层正文", "scope": "user"})
	_, _ = mustEcoActionErrSkipped(eco, "skill_create", map[string]any{"name": "geo-skill", "description": "自定义层描述", "content": "自定义层正文", "scope": "custom"})
	proj := mustEcoAction(t, eco, "skill_create", mustJSONString(map[string]any{"name": "geo-skill", "description": "项目层描述", "content": "项目层正文", "scope": "project"}))
	if proj["scope"] != "project" {
		t.Fatalf("project skill create wrong: %+v", proj)
	}
	lib = mustEcoAction(t, eco, "skill_library", `{"query":"geo-skill"}`)
	matched := 0
	for _, row := range lib["skills"].([]map[string]any) {
		if row["id"] == "geo-skill" {
			matched++
			if row["scope"] != "project" || row["description"] != "项目层描述" {
				t.Fatalf("priority not respected: %+v", row)
			}
		}
	}
	if matched != 1 {
		t.Fatalf("shadowed duplicates not collapsed: matched=%d", matched)
	}
	if !strings.Contains(strings.Join(lib["warnings"].([]string), "|"), "shadowed") {
		t.Fatalf("shadow warning missing: %v", lib["warnings"])
	}
	meta, body, err := eco.resolveSkillByID("geo-skill")
	if err != nil || meta.SourceKind != "filesystem" || body != "项目层正文" {
		t.Fatalf("resolve priority failed: meta=%+v body=%q err=%v", meta, body, err)
	}

	// 4) /name 显式调用时重读磁盘正文。
	prep, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请 /fluoride-check 审核数据", "tester")
	if e != nil || !strings.Contains(prep.SystemContext, "核对氟含量单位") || !hasString(prep.Applied["explicit_skills"].([]string), "fluoride-check") {
		t.Fatalf("explicit /name invocation failed: prep=%+v err=%v", prep, e)
	}
	_ = os.WriteFile(skillPath, []byte("---\nname: 'fluoride-check'\ndescription: '地下水氟含量检测与风险评价流程'\n---\n\n# 更新后的正文标记 NEW-BODY-ON-CALL\n"), 0o600)
	prep2, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请 /fluoride-check 再看", "tester")
	if e != nil || !strings.Contains(prep2.SystemContext, "NEW-BODY-ON-CALL") {
		t.Fatalf("skill body was not re-read at invocation: %q err=%v", prep2.SystemContext, e)
	}

	// 5) description 自动匹配以 enabled 为主依据：auto_match=false（前端只保留「启用」开关后的常态）
	// 不再阻止模型感知；停用 enabled 后自动与 /name 显式都不再注入。
	prep3, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请帮我做地下水氟含量检测并评价风险", "tester")
	if e != nil || !hasString(prep3.Applied["auto_skills"].([]string), "fluoride-check") || !strings.Contains(prep3.SystemContext, "NEW-BODY-ON-CALL") {
		t.Fatalf("description auto match failed: %+v err=%v", prep3, e)
	}
	autoOff := mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"fluoride-check","enabled":true,"auto_match":false}`)
	if autoOff["auto_match"] != false || autoOff["enabled"] != true {
		t.Fatalf("auto_match toggle should not disable skill: %+v", autoOff)
	}
	prep4, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请帮我做地下水氟含量检测并评价风险", "tester")
	if e != nil || !hasString(prep4.Applied["auto_skills"].([]string), "fluoride-check") || !strings.Contains(prep4.SystemContext, "NEW-BODY-ON-CALL") {
		t.Fatalf("enabled skill should stay auto-invoked when auto_match=false: %+v err=%v", prep4, e)
	}
	prep5, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请 /fluoride-check 显式调用", "tester")
	if e != nil || !strings.Contains(prep5.SystemContext, "NEW-BODY-ON-CALL") || !hasString(prep5.Applied["explicit_skills"].([]string), "fluoride-check") {
		t.Fatalf("/name explicit should work while enabled: %+v err=%v", prep5, e)
	}
	disabled := mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"fluoride-check","enabled":false}`)
	if disabled["enabled"] != false {
		t.Fatalf("enabled toggle failed: %+v", disabled)
	}
	prep6, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请 /fluoride-check 显式调用", "tester")
	if e != nil || strings.Contains(prep6.SystemContext, "NEW-BODY-ON-CALL") || hasString(prep6.Applied["skills"].([]string), "fluoride-check") {
		t.Fatalf("disabled skill still invoked: %+v err=%v", prep6, e)
	}
	// 恢复开关，重启后的新服务仍可发现与读取（持久化落盘）。
	mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"fluoride-check","enabled":true,"auto_match":true}`)
	ecoRestart := newEcosystemService(filepath.Dir(eco.path),
		&expertStore{path: filepath.Join(filepath.Dir(eco.path), "experts-state.json")},
		&connectorStore{path: filepath.Join(filepath.Dir(eco.path), "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(filepath.Dir(eco.path), "knowledge.json")},
		&skillInstallStore{root: filepath.Join(filepath.Dir(eco.path), "skills")})
	lib2 := mustEcoAction(t, ecoRestart, "skill_library", `{}`)
	foundRestart := false
	for _, row := range lib2["skills"].([]map[string]any) {
		if row["id"] == "fluoride-check" && row["description"] == "地下水氟含量检测与风险评价流程" {
			foundRestart = true
		}
	}
	if !foundRestart {
		t.Fatalf("filesystem skill not discovered after restart: %+v", lib2["skills"])
	}
	// 6) 删除文件系统技能真删目录并清理状态。
	mustEcoAction(t, eco, "uninstall_skill", `{"skill_id":"fluoride-check"}`)
	if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
		t.Fatalf("uninstall did not remove filesystem skill dir: %v", err)
	}
	// 7) list_actions 包含 skill_create / expert_team_create / connector_create。
	acts := eco.actions()
	seen := map[string]bool{}
	for _, a := range acts {
		seen[a["name"].(string)] = true
	}
	for _, want := range []string{"skill_create", "expert_team_create", "connector_create"} {
		if !seen[want] {
			t.Fatalf("list_actions missing %s", want)
		}
	}
}

// mustEcoActionErrSkipped 调用 action 并允许（不要求）错误；返回结果和错误。
func mustEcoActionErrSkipped(eco *ecosystemService, name string, args map[string]any) (any, error) {
	raw, _ := json.Marshal(args)
	v, handled, e := eco.action("tester", name, raw)
	if !handled {
		return nil, errWith("not_handled", "action not handled")
	}
	return v, e
}

func TestBatch13ExpertTeamCreateByNameAndRealDispatch(t *testing.T) {
	eco, dir := batch13NewEco(t)
	created := mustEcoAction(t, eco, "expert_team_create", `{
		"name":"地下水氟研究团",
		"description":"按名称解析团长和成员",
		"leader":"地下水氟专家",
		"members":["水文地球化学专家",{"name":"Origin 科研绘图专家","role":"图表"}]
	}`)
	if created["ok"] != true || created["ready_for_dispatch"] != true {
		t.Fatalf("expert_team_create result wrong: %+v", created)
	}
	team := created["team"].(expertTeam)
	if len(team.Members) != 3 || team.Members[0].ExpertID != "groundwater-fluoride" || team.Members[0].Role != "团长" {
		t.Fatalf("leader/members resolution wrong: %+v", team)
	}
	if team.Members[2].ExpertID != "origin-plotting" || team.Members[2].Role != "图表" {
		t.Fatalf("member role resolution wrong: %+v", team.Members)
	}
	teamID := team.ID
	// 未知名称/重名歧义如实报错，不落盘半成品。
	if _, e := ecoAction(t, eco, "expert_team_create", `{"name":"坏团","leader":"不存在的专家"} `); e == nil {
		t.Fatal("unknown leader accepted")
	}
	if _, e := ecoAction(t, eco, "expert_team_create", `{"name":"无成员团"} `); e == nil {
		t.Fatal("empty team accepted")
	}
	// 重启后仍存在。
	eco2 := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})
	_, views, teams, e := eco2.expertState()
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, tm := range teams {
		if tm.ID == teamID {
			found = true
		}
	}
	if !found {
		t.Fatalf("created team missing after restart: %+v", teams)
	}
	_ = views
	// 真实派发：装配 assistantWindows + 真实模型桩，start_expert_team 每位成员创建会话并执行。
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		return "已按专家团要求完成", nil
	})
	win := &assistantWindows{chat: chat, ecosystem: eco2, path: filepath.Join(dir, "assistant-windows.json")}
	eco2.teamRunner = win
	rep := mustEcoAction(t, eco2, "start_expert_team", mustJSONString(map[string]any{
		"team_id": teamID, "goal": "分析地下水氟异常成因", "request_id": "b13-team-req-1", "timeout_seconds": 20, "max_concurrency": 2,
	}))
	runID, _ := rep["team_run_id"].(string)
	if runID == "" {
		t.Fatalf("start_expert_team no run id: %+v", rep)
	}
	rec := waitTeamRunStatus(t, win, runID, true, 8*time.Second)
	if rec.Status != "completed" || rec.CompletedCount != 3 || rec.FailedCount != 0 {
		t.Fatalf("team created by names failed real dispatch: %+v", rec)
	}
	t.Logf("expert_team_create dispatch verified: team=%s run=%s status=%s completed=%d", teamID, runID, rec.Status, rec.CompletedCount)
}

func TestBatch13ConnectorCreateDPAPIEnableDisableAndRealCall(t *testing.T) {
	dir := t.TempDir()
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})
	var hits int64
	secret := "b13-secret-key-9f8e7d6c5b4a"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		auth := r.Header.Get("Authorization")
		if auth != "Bearer "+secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		bodyRaw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "method": r.Method, "path": r.URL.Path, "query": r.URL.RawQuery,
			"header": r.Header.Get("X-Test"), "body": strings.TrimSpace(string(bodyRaw)),
		})
	}))
	defer srv.Close()
	eco.connectors.httpClient = srv.Client()

	// 无密钥创建：默认 pending_authorization，调用不发网络请求。
	noKey := mustEcoAction(t, eco, "connector_create", mustJSONString(map[string]any{
		"name": "无密钥示例", "url": srv.URL, "description": "无密钥场景",
	}))
	noKeyID := noKey["connector_id"].(string)
	noKeyView := noKey["connector"].(connectorView)
	if noKeyID == "" || noKeyView.Authorized || noKeyView.AuthorizationStatus != "pending_authorization" {
		t.Fatalf("no-key connector should be pending_authorization and not authorized: %+v", noKey)
	}
	pend := mustEcoAction(t, eco, "call_connector_tool", mustJSONString(map[string]any{
		"connector_id": noKeyID, "tool": "http_request", "args": map[string]any{"path": "/x"},
	}))
	if pend["status"] != "pending_authorization" || pend["executed"] != false || atomic.LoadInt64(&hits) != 0 {
		t.Fatalf("no-key custom call should be pending without network: %+v hits=%d", pend, hits)
	}
	if strings.TrimSpace(pend["next_step"].(string)) == "" {
		t.Fatalf("pending response missing next_step: %+v", pend)
	}

	// 带密钥创建：密钥只加密落盘、不回显；列表可启用/停用；真实 HTTPS 调用。
	created := mustEcoAction(t, eco, "connector_create", mustJSONString(map[string]any{
		"name": "本地 Mock API", "url": srv.URL, "api_key": secret, "description": "BATCH13 mock TLS",
	}))
	cid := created["connector_id"].(string)
	if !strings.HasPrefix(cid, "custom-") || created["secret_echoed"] != false || created["secret_saved"] != true {
		t.Fatalf("connector_create response wrong: %+v", created)
	}
	rawResp, _ := json.Marshal(created)
	if strings.Contains(string(rawResp), secret) {
		t.Fatalf("connector_create echoed plaintext secret: %s", rawResp)
	}
	view := created["connector"].(connectorView)
	if !view.Authorized || !view.Enabled || !view.Configured || view.Values["api_key"] != "" {
		t.Fatalf("custom connector view wrong: %+v", view)
	}
	if !view.Secrets["api_key"].Set || strings.Contains(view.Secrets["api_key"].Mask, secret) {
		t.Fatalf("custom connector secret mask wrong: %+v", view.Secrets)
	}
	// 落盘检查：定义/状态/DPAPI 凭据文件均不得出现明文密钥。
	for _, p := range []string{"custom-connectors.json", "connectors-state.json", "connector-credentials.dpapi"} {
		raw, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatalf("missing persisted file %s: %v", p, err)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatalf("plaintext secret leaked to %s", p)
		}
	}
	if strings.Contains(string(mustReadFile(t, filepath.Join(dir, "custom-connectors.json"))), "api_key") {
		t.Fatal("api_key field should not be stored in custom connector definition")
	}

	// 重启后目录仍列出、可读、可真实调用（DPAPI 可解密）。
	cs2 := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }}
	cs2.httpClient = srv.Client()
	eco2 := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")}, cs2,
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})
	dirOut := mustEcoAction(t, eco2, "connector_directory", `{}`)
	foundCustom := false
	for _, cview := range dirOut["connectors"].([]connectorView) {
		if cview.ID == cid {
			foundCustom = cview.Authorized && cview.Enabled && cview.Custom && len(cview.Tools) == 1 && cview.Tools[0].Name == "http_request"
		}
	}
	if !foundCustom {
		t.Fatalf("custom connector missing/wrong after restart: %+v", dirOut["connectors"])
	}
	// 启用/停用（通过 /migration/connectors toggle 接口）。
	toggle := func(want bool) {
		body := mustJSONString(map[string]any{"action": "toggle", "id": cid, "enabled": want})
		req := httptest.NewRequest("POST", "/migration/connectors", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		cs2.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("toggle %v failed: %d %s", want, rec.Code, rec.Body.String())
		}
		var out struct {
			Connector connectorView `json:"connector"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Connector.ID != cid || out.Connector.Enabled != want {
			t.Fatalf("toggle state wrong: %+v", out.Connector)
		}
	}
	toggle(false)
	blocked := mustEcoAction(t, eco2, "call_connector_tool", mustJSONString(map[string]any{"connector_id": cid, "tool": "http_request", "args": map[string]any{"path": "/echo"}}))
	if blocked["executed"] != false || blocked["reason"] != "connector_disabled" || atomic.LoadInt64(&hits) != 0 {
		t.Fatalf("disabled connector reached upstream: %v", blocked)
	}
	toggle(true)

	// 真调用：请求到达 mock TLS 上游，鉴权头使用保存的密钥，返回真结果；payload 参数仍走脱敏但结果正确。
	call := mustEcoAction(t, eco2, "call_connector_tool", mustJSONString(map[string]any{
		"connector_id": cid, "tool": "http_request",
		"args": map[string]any{"method": "POST", "path": "/echo", "query": map[string]any{"q": "hello"},
			"headers": map[string]any{"X-Test": "yes"}, "body": map[string]any{"msg": "世界"}},
	}))
	if call["status"] != "executed" || call["executed"] != true {
		t.Fatalf("custom connector real call failed: %+v", call)
	}
	if atomic.LoadInt64(&hits) != 1 {
		t.Fatalf("upstream hits=%d want 1", hits)
	}
	result := call["result"].(map[string]any)
	bodyObj, _ := result["body"].(map[string]any)
	if fmtInt(result["status_code"]) != 200 || bodyObj["ok"] != true || bodyObj["method"] != "POST" || bodyObj["path"] != "/echo" ||
		!strings.Contains(fmtBiz(bodyObj["query"]), "q=hello") || bodyObj["header"] != "yes" {
		t.Fatalf("custom upstream result wrong: %+v", result)
	}
	// 更新密钥后旧密钥失效、新密钥生效（DPAPI 原子覆盖）。
	mustEcoAction(t, eco2, "save_connector", mustJSONString(map[string]any{"connector_id": cid, "values": map[string]any{"api_key": "b13-new-key-123456"}}))
	secret = "b13-new-key-123456"
	call2 := mustEcoAction(t, eco2, "call_connector_tool", mustJSONString(map[string]any{
		"connector_id": cid, "tool": "http_request", "args": map[string]any{"method": "GET", "path": "/after"},
	}))
	if call2["status"] != "executed" || atomic.LoadInt64(&hits) != 2 {
		t.Fatalf("custom connector call with updated secret failed: %+v hits=%d", call2, hits)
	}
	// 未知工具如实报错。
	bad := mustEcoAction(t, eco2, "call_connector_tool", mustJSONString(map[string]any{
		"connector_id": cid, "tool": "nope", "args": map[string]any{},
	}))
	if bad["status"] != "failed" || bad["reason"] != "unsupported_tool" {
		t.Fatalf("unknown custom tool should fail unsupported_tool: %+v", bad)
	}
	// 删除自定义连接器：定义/状态/凭据全部清理，列表不再出现。
	del := mustEcoAction(t, eco2, "delete_connector", mustJSONString(map[string]any{"connector_id": cid}))
	if del["ok"] != true {
		t.Fatalf("delete custom connector failed: %+v", del)
	}
	dirOut = mustEcoAction(t, eco2, "connector_directory", `{}`)
	for _, cview := range dirOut["connectors"].([]connectorView) {
		if cview.ID == cid {
			t.Fatalf("deleted custom connector still listed: %+v", cview)
		}
	}
	// 兼容已有上传/新建入口做一次冒烟：保存自定义专家、上传 Markdown 专家、文件夹导入技能。
	mustEcoAction(t, eco2, "save_expert", `{"name":"新建测试专家","department":"测试","description":"冒烟","persona":"按步骤检查数据"}`)
	md := "---\nname: 上传测试专家\ndepartment: 测试\n---\n你是测试专家，按清单检查。\n"
	if _, e := ecoAction(t, eco2, "import_expert", mustJSONString(map[string]any{"filename": "uploaded.md", "content": md})); e != nil {
		t.Fatalf("import_expert smoke failed: %v", e)
	}
	skillFolder := filepath.Join(dir, "skill-folder-src")
	_ = os.MkdirAll(skillFolder, 0o700)
	_ = os.WriteFile(filepath.Join(skillFolder, "SKILL.md"), []byte("---\nname: local-path-skill\ndescription: 本地文件夹路径导入冒烟\n---\n\n# 正文\n检查步骤\n"), 0o600)
	upFiles := map[string]any{"files": []map[string]any{
		{"path": "SKILL.md", "content": "---\nname: uploaded-skill\ndescription: 上传文件夹导入冒烟\n---\n\n# 正文\n检查步骤\n"},
		{"path": "scripts/run.ps1", "content": "Write-Output 'never run'"},
	}}
	res := mustEcoAction(t, eco2, "install_skill_folder", mustJSONString(upFiles))
	if res["installed"] != 1 || res["skill_id"] != "uploaded-skill" || res["scripts_enabled"] != false {
		t.Fatalf("install_skill_folder smoke failed: %+v", res)
	}
	// 本地路径文件夹导入 action（install_skill_path）冒烟。
	if _, e := ecoAction(t, eco2, "install_skill_path", mustJSONString(map[string]any{"path": skillFolder})); e != nil {
		t.Fatalf("install_skill_path smoke failed: %v", e)
	}
	// 防止未使用 import（time 在 dispatch 超时测试外可能不用）。
	_ = time.Second
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func fmtInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return -1
}

func fmtBiz(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}
