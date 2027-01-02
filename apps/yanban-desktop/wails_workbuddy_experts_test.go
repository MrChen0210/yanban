package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// buildWorkBuddyFixture 造一个最小 WorkBuddy 专家插件目录：
//   - alpha-expert：agent 型，2 个 agent（lead 排第二，用于验证按 agentName 提到首位），1 个附带技能；
//   - beta-team：team 型，2 个 agent，有 categoryId 与 tags；
//   - not-a-plugin：没有 plugin.json 的普通目录，应被跳过。
func buildWorkBuddyFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	alpha := filepath.Join(root, "alpha-expert")
	writeTextFile(t, filepath.Join(alpha, ".codebuddy-plugin", "plugin.json"), mustJSONString(map[string]any{
		"name":        "alpha-expert",
		"version":     "2.3.4",
		"description": "English fallback description",
		"agents":      []string{"./agents/helper.md", "./agents/lead.md"},
		"agentName":   "alpha-lead",
		"skills":      []string{"./skills/alpha-skill"},
		"expertType":  "agent",
		"displayName": map[string]any{"en": "Alpha Expert", "zh": "Alpha 专家"},
		"profession":  map[string]any{"en": "Alpha Engineer", "zh": "Alpha 工程师"},
		"displayDescription": map[string]any{
			"en": "English desc", "zh": "Alpha 中文简介",
		},
		"defaultInitPrompt": map[string]any{"zh": "帮我做 Alpha 任务"},
		"categoryId":        "02-Engineering",
		"tags":              []any{map[string]any{"en": "TagA", "zh": "标签甲"}, map[string]any{"en": "TagB", "zh": "标签乙"}},
	}))
	writeTextFile(t, filepath.Join(alpha, "agents", "lead.md"), `---
name: alpha-lead
description: lead english desc
displayName:
  en: "Alpha Lead"
  zh: "Alpha 主理人"
profession:
  en: "Alpha Lead Engineer"
  zh: "Alpha 主理人工程师"
---

# Alpha 主理人

你是 Alpha 专家团的主理人，负责拆解任务。
`)
	writeTextFile(t, filepath.Join(alpha, "agents", "helper.md"), `---
name: alpha-helper
displayName:
  en: "Helper"
  zh: "助手"
profession:
  en: "Helper"
  zh: "协作助手"
---

# 助手

你是 Alpha 助手，负责执行。
`)
	writeTextFile(t, filepath.Join(alpha, "skills", "alpha-skill", "SKILL.md"), `---
name: alpha-skill
description: "Alpha 附带技能：批量处理任务"
version: 1.0.0
---

# Alpha Skill

正文内容不应进入 description。
`)

	beta := filepath.Join(root, "beta-team")
	writeTextFile(t, filepath.Join(beta, ".codebuddy-plugin", "plugin.json"), mustJSONString(map[string]any{
		"name":        "beta-team",
		"version":     "1.0.0",
		"description": "Beta team",
		"agents":      []string{"./agents/member-a.md", "./agents/member-b.md"},
		"agentName":   "member-b",
		"expertType":  "team",
		"displayName": map[string]any{"zh": "Beta 专家团"},
		"profession":  map[string]any{"zh": "Beta 协作团"},
		"tags":        []any{map[string]any{"zh": "地下水"}},
		"categoryId":  "09-OperationsHR",
	}))
	writeTextFile(t, filepath.Join(beta, "agents", "member-a.md"), "---\nname: member-a\n---\n\n成员甲人设\n")
	writeTextFile(t, filepath.Join(beta, "agents", "member-b.md"), "---\nname: member-b\ndisplayName:\n  zh: 成员乙\n---\n\n成员乙人设（团长）\n")

	if err := os.MkdirAll(filepath.Join(root, "not-a-plugin"), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func isolateWorkBuddyHome(t *testing.T, pluginsRoot string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	if pluginsRoot != "" {
		t.Setenv("YANBAN_WORKBUDDY_PLUGINS_DIR", pluginsRoot)
	}
}

func TestScanLocalExpertsAutoDetectsWorkBuddyPlugins(t *testing.T) {
	root := buildWorkBuddyFixture(t)
	isolateWorkBuddyHome(t, root)
	dir := t.TempDir()
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})

	// 1) root 留空：自动定位 WorkBuddy 插件目录并返回 workbuddy 列表。
	res := mustEcoAction(t, eco, "scan_local_experts", `{}`)
	if res["root"] != root {
		t.Fatalf("auto root=%v want %s", res["root"], root)
	}
	if res["count"] != 0 {
		t.Fatalf("no markdown union entries expected, got count=%v", res["count"])
	}
	wbRaw, ok := res["workbuddy"]
	if !ok {
		t.Fatalf("workbuddy list missing: %v", res)
	}
	wb, ok := wbRaw.([]wbExpertItem)
	if !ok || len(wb) != 2 {
		t.Fatalf("workbuddy=%T %+v want 2 plugins", wbRaw, wbRaw)
	}
	byKey := map[string]wbExpertItem{}
	for _, it := range wb {
		byKey[it.Key] = it
	}
	alpha, ok := byKey["alpha-expert"]
	if !ok {
		t.Fatalf("alpha-expert missing: %+v", wb)
	}
	if alpha.ExpertType != "agent" || alpha.Name != "Alpha 专家" || alpha.Profession != "Alpha 工程师" ||
		alpha.Description != "Alpha 中文简介" || alpha.Version != "2.3.4" || alpha.Department != "编程" || alpha.Color != "#2E6BE6" {
		t.Fatalf("alpha metadata wrong: %+v", alpha)
	}
	if len(alpha.Tags) != 2 || alpha.Tags[0] != "标签甲" || alpha.Tags[1] != "标签乙" || alpha.InitPrompt != "帮我做 Alpha 任务" {
		t.Fatalf("alpha tags/prompt wrong: %+v", alpha)
	}
	if len(alpha.Agents) != 2 || alpha.Agents[0].AgentName != "alpha-lead" || alpha.Agents[1].AgentName != "alpha-helper" {
		t.Fatalf("lead must be first, agents=%+v", alpha.Agents)
	}
	if alpha.Agents[0].Name != "Alpha 主理人" || alpha.Agents[0].Profession != "Alpha 主理人工程师" ||
		!strings.Contains(alpha.Agents[0].Persona, "Alpha 主理人") || strings.Contains(alpha.Agents[0].Persona, "displayName:") {
		t.Fatalf("lead agent parse wrong: %+v", alpha.Agents[0])
	}
	if alpha.Persona != alpha.Agents[0].Persona {
		t.Fatalf("item persona should equal lead persona")
	}
	if len(alpha.Skills) != 1 || alpha.Skills[0].Name != "alpha-skill" || !strings.Contains(alpha.Skills[0].Desc, "Alpha 附带技能") || strings.Contains(alpha.Skills[0].Desc, "正文内容") {
		t.Fatalf("skills meta wrong: %+v", alpha.Skills)
	}
	if !filepath.IsAbs(alpha.Path) || filepath.Base(alpha.Path) != "alpha-expert" {
		t.Fatalf("path wrong: %q", alpha.Path)
	}

	beta, ok := byKey["beta-team"]
	if !ok {
		t.Fatalf("beta-team missing: %+v", wb)
	}
	if beta.ExpertType != "team" || beta.Name != "Beta 专家团" || beta.Department != "科研" || beta.Color != "#0E7C6B" {
		t.Fatalf("beta metadata wrong: %+v", beta)
	}
	if len(beta.Agents) != 2 || beta.Agents[0].AgentName != "member-b" || beta.Agents[0].Name != "成员乙" {
		t.Fatalf("team lead ordering wrong: %+v", beta.Agents)
	}

	// 2) 显式传 root（目录本身/插件市场根目录）都能扫到同样的 workbuddy 列表。
	explicit := mustEcoAction(t, eco, "scan_local_experts", mustJSONString(map[string]any{"root": root}))
	exp, ok := explicit["workbuddy"].([]wbExpertItem)
	if !ok || len(exp) != 2 {
		t.Fatalf("explicit root workbuddy wrong: %+v", explicit)
	}
	// 传单个插件目录也支持。
	single := mustEcoAction(t, eco, "scan_local_experts", mustJSONString(map[string]any{"root": filepath.Join(root, "alpha-expert")}))
	singleWB, ok := single["workbuddy"].([]wbExpertItem)
	if !ok || len(singleWB) != 1 || singleWB[0].Key != "alpha-expert" {
		t.Fatalf("single plugin root wrong: %+v", single)
	}
	// 3) 非法目录仍如实拒绝。
	if _, e := ecoAction(t, eco, "scan_local_experts", mustJSONString(map[string]any{"root": filepath.Join(root, "no-such-dir")})); e == nil {
		t.Fatal("missing root should still error")
	}
}

// 用前端「从 WorkBuddy 导入」实际会发出的入参，走真实动作落盘：
// save_expert（嵌套 expert）/ expert_team_create（leader+members）/ install_skill_folder（files path+content / path+bytes）
// / set_skill_enabled / skill_library，确认后端各字段与返回形状完全对得上。
func TestWorkBuddyScanImportsThroughEcosystemActions(t *testing.T) {
	root := buildWorkBuddyFixture(t)
	isolateWorkBuddyHome(t, root)
	dir := t.TempDir()
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})

	res := mustEcoAction(t, eco, "scan_local_experts", `{}`)
	wb := res["workbuddy"].([]wbExpertItem)
	var alpha, beta wbExpertItem
	for _, it := range wb {
		if it.Key == "alpha-expert" {
			alpha = it
		}
		if it.Key == "beta-team" {
			beta = it
		}
	}

	// 1) 单专家：save_expert 嵌套 expert（前端 safeWbId('wb-', key)）。
	saved := mustEcoAction(t, eco, "save_expert", mustJSONString(map[string]any{
		"expert": map[string]any{
			"id": "wb-alpha-expert", "name": alpha.Name, "department": alpha.Department,
			"description": alpha.Description, "avatar_text": "A", "avatar_color": alpha.Color,
			"deliverables": []any{}, "persona": alpha.Persona,
		},
	}))
	sv := saved["expert"].(expertView)
	if sv.ID != "wb-alpha-expert" || sv.Name != "Alpha 专家" || !strings.Contains(sv.Persona, "Alpha 主理人") {
		t.Fatalf("save_expert nested payload wrong: %+v", sv)
	}

	// 2) 专家团：先逐个 save_expert 成员，再 expert_team_create（leader=首个成员 ID，members=[{expert_id,role}]）。
	members := []map[string]any{}
	for i, a := range beta.Agents {
		mid := "wb-beta-team-" + a.AgentName
		mSaved := mustEcoAction(t, eco, "save_expert", mustJSONString(map[string]any{
			"expert": map[string]any{
				"id": mid, "name": a.Name, "department": beta.Department,
				"description": a.Profession, "avatar_text": string([]rune(a.Name)[:1]), "avatar_color": beta.Color,
				"deliverables": []any{}, "persona": a.Persona,
			},
		}))
		me := mSaved["expert"].(expertView)
		role := "成员"
		if i == 0 {
			role = "团长"
		}
		members = append(members, map[string]any{"expert_id": me.ID, "role": role})
	}
	created := mustEcoAction(t, eco, "expert_team_create", mustJSONString(map[string]any{
		"id": "wb-team-beta-team", "team_id": "wb-team-beta-team",
		"name": beta.Name, "description": beta.Description, "avatar_text": "B", "avatar_color": beta.Color,
		"leader": members[0]["expert_id"], "members": members, "deliverables": []any{},
	}))
	if created["ok"] != true {
		t.Fatalf("expert_team_create result wrong: %+v", created)
	}
	tv, ok := created["team"].(expertTeam)
	if !ok || tv.Name != "Beta 专家团" || len(tv.Members) != 2 {
		t.Fatalf("team wrong: %T %+v", created["team"], created["team"])
	}

	// 3) 附带技能：前端无 skillFileGroups 时按元数据生成 SKILL.md（content 文本）安装。
	md := "---\nname: alpha-skill\ndescription: \"Alpha 附带技能：批量处理任务\"\n---\n\n# alpha-skill\n\n来自 WorkBuddy 专家包「Alpha 专家」的附带技能。\n"
	inst := mustEcoAction(t, eco, "install_skill_folder", mustJSONString(map[string]any{
		"files": []map[string]any{{"path": "SKILL.md", "content": md}},
	}))
	if inst["installed"] != 1 || inst["skill_id"] != "alpha-skill" {
		t.Fatalf("install_skill_folder content payload wrong: %+v", inst)
	}
	// 也支持 bytes(base64) 形态（真实文件夹导入时前端发送 bytes）。
	md2 := "---\nname: beta-skill\ndescription: \"Beta 字节流技能\"\n---\n\n# beta-skill\n"
	inst2 := mustEcoAction(t, eco, "install_skill_folder", mustJSONString(map[string]any{
		"files": []map[string]any{{"path": "SKILL.md", "bytes": base64.StdEncoding.EncodeToString([]byte(md2))}},
	}))
	if inst2["installed"] != 1 || inst2["skill_id"] != "beta-skill" {
		t.Fatalf("install_skill_folder bytes payload wrong: %+v", inst2)
	}
	mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"alpha-skill","enabled":true,"auto_match":false}`)
	lib := mustEcoAction(t, eco, "skill_library", `{}`)
	rows, _ := lib["installed"].([]map[string]any)
	found := false
	for _, row := range rows {
		if row["id"] == "alpha-skill" {
			found = row["enabled"] == true && row["auto_match"] == false
		}
	}
	if !found {
		b, _ := json.Marshal(rows)
		t.Fatalf("installed skill not readable/enabled from skill_library: %s", b)
	}
}
