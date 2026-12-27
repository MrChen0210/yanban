package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mustEcoAction(t *testing.T, eco *ecosystemService, name, params string) map[string]any {
	t.Helper()
	v, e := ecoAction(t, eco, name, params)
	if e != nil {
		t.Fatalf("%s: %v", name, e)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s returned %T", name, v)
	}
	return m
}

func TestCustomExpertsTeamsPersistenceAndExecution(t *testing.T) {
	dir := t.TempDir()
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	eco := newEcosystemService(dir, experts, &connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})

	// 示例与导入
	sample := mustEcoAction(t, eco, "expert_sample", `{}`)
	content, _ := sample["content"].(string)
	if !strings.Contains(content, "---") || !strings.Contains(content, "Origin") {
		t.Fatalf("bad sample: %v", sample)
	}
	imp := mustEcoAction(t, eco, "import_expert", mustJSONString(map[string]any{"filename": "origin.md", "content": content}))
	ev := imp["expert"].(expertView)
	customID := ev.ID
	if customID != "custom-origin-chart-engineer" || !ev.Custom {
		t.Fatalf("imported expert wrong: %+v", ev)
	}
	// 非法 markdown / 覆盖内置 被拒
	if _, e := ecoAction(t, eco, "import_expert", mustJSONString(map[string]any{"filename": "bad.md", "content": "no frontmatter"})); e == nil {
		t.Fatal("invalid expert markdown accepted")
	}
	if _, e := ecoAction(t, eco, "save_expert", mustJSONString(map[string]any{"expert": map[string]any{"id": "data-analysis", "name": "x", "persona": "y"}})); e == nil {
		t.Fatal("builtin expert overwrite accepted")
	}
	// 保存自定义专家（自动生成 id）+ 重启持久化
	saved := mustEcoAction(t, eco, "save_expert", `{"expert":{"name":"自定义测试专家","department":"测试","description":"d","deliverables":["结果"],"persona":"你是测试专家，回答必须给出证据。","builtin":false}}`)
	sv := saved["expert"].(expertView)
	savedID := sv.ID
	if !strings.HasPrefix(savedID, "custom-") || sv.Builtin || !sv.Custom {
		t.Fatalf("saved expert wrong: %+v", sv)
	}
	eco2 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	q := mustEcoAction(t, eco2, "query_experts", `{}`)
	found := false
	for _, x := range q["experts"].([]expertView) {
		if x.ID == savedID && x.Custom && !x.Builtin && x.Persona != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom expert not persisted: %v", q["experts"])
	}
	// 选择 + 召唤（真实返回自定义人设并写回选择）
	sel := mustEcoAction(t, eco2, "select_expert", mustJSONString(map[string]any{"expert_id": savedID}))
	if sel["selection"].(ecosystemSelection).ExpertID != savedID {
		t.Fatalf("select custom expert failed: %v", sel)
	}
	sum := mustEcoAction(t, eco2, "summon_expert", mustJSONString(map[string]any{"expert_id": savedID}))
	if sum["status"] != "selected" || !strings.Contains(sum["expert"].(map[string]any)["persona"].(string), "测试专家") {
		t.Fatalf("summon custom expert failed: %v", sum)
	}
	// 导出（内置导出为 custom- 副本；自定义原样）
	exp := mustEcoAction(t, eco2, "export_expert", mustJSONString(map[string]any{"expert_id": "data-analysis"}))
	if !strings.Contains(exp["content"].(string), `id: "custom-data-analysis"`) {
		t.Fatalf("export builtin wrong: %v", exp)
	}
	expPath := filepath.Join(dir, "exported-expert.md")
	if _, e := ecoAction(t, eco2, "export_expert_file", mustJSONString(map[string]any{"expert_id": savedID, "path": expPath})); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(expPath)
	if !strings.Contains(string(raw), "测试专家") {
		t.Fatalf("export file wrong: %s", raw)
	}
	if _, e := ecoAction(t, eco2, "export_expert_file", mustJSONString(map[string]any{"expert_id": savedID, "path": expPath})); e == nil {
		t.Fatal("export overwrote existing file")
	}
	// 本地扫描 / 预览 / 导入
	scanRoot := filepath.Join(dir, "scan")
	_ = os.MkdirAll(filepath.Join(scanRoot, "pack"), 0700)
	_ = os.WriteFile(filepath.Join(scanRoot, "pack", "expert.md"), []byte(strings.ReplaceAll(content, "custom-origin-chart-engineer", "custom-local-scan")), 0600)
	_ = os.WriteFile(filepath.Join(scanRoot, "bad.md"), []byte("bad"), 0600)
	scan := mustEcoAction(t, eco2, "scan_local_experts", mustJSONString(map[string]any{"root": scanRoot}))
	entries := scan["entries"].([]map[string]any)
	if len(entries) != 2 || scan["count"] != 2 {
		t.Fatalf("scan result: %v", scan)
	}
	prev := mustEcoAction(t, eco2, "preview_local_expert", mustJSONString(map[string]any{"path": filepath.Join(scanRoot, "pack", "expert.md"), "persona": "覆盖后的人设"}))
	if prev["expert"].(expertDef).Persona != "覆盖后的人设" {
		t.Fatalf("preview persona override: %v", prev)
	}
	loc := mustEcoAction(t, eco2, "import_local_expert", mustJSONString(map[string]any{"directory": filepath.Join(scanRoot, "pack")}))
	locID := loc["expert"].(expertView).ID
	if locID != "custom-local-scan" {
		t.Fatalf("import local expert id=%q", locID)
	}
	// 内置不能删；自定义删除并清理选择
	if _, e := ecoAction(t, eco2, "delete_expert", `{"expert_id":"data-analysis"}`); e == nil {
		t.Fatal("builtin expert deleted")
	}
	if _, e := ecoAction(t, eco2, "delete_expert", mustJSONString(map[string]any{"expert_id": savedID})); e != nil {
		t.Fatal(e)
	}
	snap := eco2.snapshot()
	st := snap["selection"].(ecosystemSelection)
	if st.ExpertID != "general" {
		t.Fatalf("deleted selected expert not reset: %+v", st)
	}
	// 专家团：保存/重启/召唤/删除
	if _, e := ecoAction(t, eco2, "save_expert_team", `{"team":{"id":"fluoride-research-team","name":"伪造","members":[{"expert_id":"data-analysis"}]}}`); e == nil {
		t.Fatal("builtin team overwritten")
	}
	if _, e := ecoAction(t, eco2, "save_expert_team", `{"team":{"name":"不存在成员团","members":[{"expert_id":"no-such-expert"}]}}`); e == nil {
		t.Fatal("team with missing member accepted")
	}
	teamSaved := mustEcoAction(t, eco2, "save_expert_team", `{"team":{"name":"测试专家团","description":"自定义团","members":[{"expert_id":"data-analysis","role":"数据"},{"expert_id":"statistics","role":"统计"}],"deliverables":["报告"]}}`)
	team := teamSaved["team"].(expertTeam)
	if team.ID == "" || team.Custom == false || team.Builtin || len(team.Members) != 2 {
		t.Fatalf("saved team wrong: %+v", team)
	}
	eco3 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	detail := mustEcoAction(t, eco3, "expert_detail", mustJSONString(map[string]any{"team_id": team.ID}))
	if detail["team"].(expertTeam).Name != "测试专家团" {
		t.Fatalf("team not persisted after restart: %v", detail)
	}
	teamSum := mustEcoAction(t, eco3, "summon_expert", mustJSONString(map[string]any{"team_id": team.ID}))
	if teamSum["status"] != "selected" || teamSum["expert"].(map[string]any)["id"] != "data-analysis" {
		t.Fatalf("summon custom team: %v", teamSum)
	}
	if _, e := ecoAction(t, eco3, "delete_expert_team", `{"team_id":"fluoride-research-team"}`); e == nil {
		t.Fatal("builtin team deleted")
	}
	if _, e := ecoAction(t, eco3, "delete_expert_team", mustJSONString(map[string]any{"team_id": team.ID})); e != nil {
		t.Fatal(e)
	}
	if _, e := ecoAction(t, eco3, "delete_expert_team", mustJSONString(map[string]any{"team_id": team.ID})); e == nil {
		t.Fatal("deleted team still exists")
	}
}

// mustJSONString marshals a test parameter map for ecoAction.
func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func makeTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, e := zw.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = w.Write([]byte(content))
	}
	if e := zw.Close(); e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestSkillLocalFolderZipAndGitImport(t *testing.T) {
	dir := t.TempDir()
	skills := &skillInstallStore{root: filepath.Join(dir, "skills")}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	manifest := "---\nname: lab-helper\ndescription: 实验助手\n---\n按步骤核对实验数据，不执行脚本。\n"

	// 1) 上传文件夹（含脚本）：脚本隔离且默认不启用
	up := map[string]any{"files": []map[string]any{
		{"path": "SKILL.md", "content": manifest},
		{"path": "scripts/run.ps1", "content": "Write-Output 'never run'"},
		{"path": "refs/notes.txt", "content": "notes"},
	}}
	rep := mustEcoAction(t, eco, "install_skill_folder", mustJSONString(up))
	if rep["installed"] != 1 || rep["skill_id"] != "lab-helper" || rep["scripts_enabled"] != false || rep["source_kind"] != "folder" {
		t.Fatalf("folder install report: %v", rep)
	}
	scripts := rep["scripts"].([]string)
	if len(scripts) != 1 || scripts[0] != "scripts/run.ps1" {
		t.Fatalf("scripts not quarantined/listed: %v", scripts)
	}
	// SKILL.md 非法 / 路径穿越 被拒
	if _, e := ecoAction(t, eco, "install_skill_folder", mustJSONString(map[string]any{"files": []map[string]any{{"path": "SKILL.md", "content": "bad"}}})); e == nil {
		t.Fatal("invalid SKILL.md accepted")
	}
	if _, e := ecoAction(t, eco, "install_skill_folder", mustJSONString(map[string]any{"files": []map[string]any{{"path": "../evil.md", "content": manifest}}})); e == nil {
		t.Fatal("path traversal accepted")
	}
	// 2) 压缩包（统一顶层文件夹 + python 脚本）通过 install_skill_file
	zipB64 := makeTestZip(t, map[string]string{
		"pkg/SKILL.md":       strings.ReplaceAll(manifest, "lab-helper", "zip-helper"),
		"pkg/scripts/a.py":   "print('never')",
		"pkg/docs/readme.md": "doc",
	})
	repZip := mustEcoAction(t, eco, "install_skill_file", mustJSONString(map[string]any{"filename": "zip-helper.zip", "bytes": zipB64}))
	if repZip["skill_id"] != "zip-helper" || repZip["source_kind"] != "zip" || repZip["scripts_enabled"] != false || len(repZip["scripts"].([]string)) != 1 {
		t.Fatalf("zip install report: %v", repZip)
	}
	// 路径穿越 zip 被拒
	badZip := makeTestZip(t, map[string]string{"../evil/SKILL.md": manifest})
	if _, e := ecoAction(t, eco, "install_skill_file", mustJSONString(map[string]any{"filename": "bad.zip", "bytes": badZip})); e == nil {
		t.Fatal("zip traversal accepted")
	}
	// 3) 本地目录路径安装
	folder := filepath.Join(dir, "local-skill")
	_ = os.MkdirAll(filepath.Join(folder, "scripts"), 0700)
	_ = os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte(strings.ReplaceAll(manifest, "lab-helper", "local-helper")), 0600)
	_ = os.WriteFile(filepath.Join(folder, "scripts", "run.sh"), []byte("echo never"), 0600)
	repPath := mustEcoAction(t, eco, "install_skill_path", mustJSONString(map[string]any{"path": folder}))
	if repPath["skill_id"] != "local-helper" || repPath["source_kind"] != "folder" || repPath["scripts_enabled"] != false {
		t.Fatalf("path install report: %v", repPath)
	}
	if !strings.Contains(repPath["source_location"].(string), "local-skill") {
		t.Fatalf("source location not annotated: %v", repPath)
	}
	// 4) Git 导入：本地真实 git 仓库（隐藏 clone）
	gitDir := filepath.Join(dir, "git-skill")
	_ = os.MkdirAll(filepath.Join(gitDir, "sub", "scripts"), 0700)
	_ = os.WriteFile(filepath.Join(gitDir, "sub", "SKILL.md"), []byte(strings.ReplaceAll(manifest, "lab-helper", "git-helper")), 0600)
	_ = os.WriteFile(filepath.Join(gitDir, "sub", "scripts", "go.ps1"), []byte("Write-Output never"), 0600)
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "Test"}, {"add", "."}, {"commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = gitDir
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git %v failed: %v %s", args, e, out)
		}
	}
	url := "file:///" + strings.TrimPrefix(filepath.ToSlash(gitDir), "/")
	repGit := mustEcoAction(t, eco, "install_skill_git", mustJSONString(map[string]any{"url": url, "subdirectory": "sub"}))
	if repGit["skill_id"] != "git-helper" || repGit["source_kind"] != "git" || repGit["scripts_enabled"] != false || len(repGit["scripts"].([]string)) != 1 {
		t.Fatalf("git install report: %v", repGit)
	}
	info := repGit["skill"].(installedSkillInfo)
	if len(info.Revision) != 40 || !strings.Contains(info.SourceLocation, "::sub") {
		t.Fatalf("git source annotation wrong: %+v", info)
	}
	// 重启后持久化 + skill_library 可见
	restart := &skillInstallStore{root: filepath.Join(dir, "skills")}
	rows, e := restart.list()
	if e != nil || len(rows) != 4 {
		t.Fatalf("skl restart list: %v %v", rows, e)
	}
	lib := mustEcoAction(t, eco, "skill_library", `{}`)
	if rowsLib, ok := lib["installed"].([]map[string]any); !ok || len(rowsLib) != 4 {
		t.Fatalf("skill_library installed: %v", lib["installed"])
	}
	// 按 ID 取到脚本型技能仍只读 SKILL.md；脚本文件在磁盘上但未执行（无副作用）
	if _, body, e := restart.resolveByID("git-helper"); e != nil || !strings.Contains(body, "实验助手") {
		t.Fatalf("resolve git skill: %v %s", e, body)
	}
	if _, e := ecoAction(t, eco, "install_skill_git", mustJSONString(map[string]any{"url": "not-a-url"})); e == nil {
		t.Fatal("invalid git url accepted")
	}
	if _, e := ecoAction(t, eco, "install_skill_path", mustJSONString(map[string]any{"path": filepath.Join(dir, "missing")})); e == nil {
		t.Fatal("missing path accepted")
	}
}

func TestDocumentsGenerateReadEditRoundTrip(t *testing.T) {
	dir := t.TempDir()
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})

	// DOCX 生成 → 读取 → 编辑
	genDoc := mustEcoAction(t, eco, "generate_document", `{"format":"docx","name":"实验报告","draft":{"title":"地下水实验报告","sections":[{"heading":"方法","content":"采样与检测流程"}],"paragraphs":["结论：氟含量正常"]}}`)
	art := genDoc["artifact"].(documentArtifact)
	if art.Format != "docx" || art.Name != "实验报告.docx" || len(art.Base64) == 0 || len(art.SHA256) != 64 {
		t.Fatalf("docx artifact wrong: %+v", art)
	}
	doc := art.Document
	if doc.Format != "docx" || !strings.Contains(doc.Text, "地下水实验报告") || !strings.Contains(doc.Text, "氟含量正常") {
		t.Fatalf("docx read wrong: %+v", doc)
	}
	edit := mustEcoAction(t, eco, "edit_document", mustJSONString(map[string]any{"name": "实验报告.docx", "base64": art.Base64, "from": "氟含量正常", "to": "氟含量偏低"}))
	editArt := edit["artifact"].(documentArtifact)
	if !strings.Contains(editArt.Document.Text, "氟含量偏低") || strings.Contains(editArt.Document.Text, "氟含量正常") || editArt.SHA256 == art.SHA256 {
		t.Fatalf("docx edit wrong: %+v", editArt.Document)
	}
	// 读取路径形式
	docxPath := filepath.Join(dir, "report.docx")
	_ = os.WriteFile(docxPath, mustDecodeB64(t, art.Base64), 0600)
	readPath := mustEcoAction(t, eco, "read_document", mustJSONString(map[string]any{"path": docxPath}))
	if !strings.Contains(readPath["document"].(documentView).Text, "地下水实验报告") {
		t.Fatalf("read_document path failed: %v", readPath)
	}

	// XLSX 生成 → 读取 → 编辑
	genX := mustEcoAction(t, eco, "generate_document", `{"format":"xlsx","draft":{"sheets":[{"name":"数据","rows":[["点位","氟浓度"],["S1","1.2"]]}]}}`)
	xart := genX["artifact"].(documentArtifact)
	if len(xart.Document.Sheets) != 1 || xart.Document.Sheets[0].Name != "数据" || xart.Document.Sheets[0].Rows[1][1] != "1.2" {
		t.Fatalf("xlsx read wrong: %+v", xart.Document)
	}
	xedit := mustEcoAction(t, eco, "edit_document", mustJSONString(map[string]any{"name": xart.Name, "base64": xart.Base64, "from": "1.2", "to": "2.5"}))
	if xedit["artifact"].(documentArtifact).Document.Sheets[0].Rows[1][1] != "2.5" {
		t.Fatalf("xlsx edit wrong: %v", xedit)
	}
	// 查找不存在的文本 → 如实报错
	if _, e := ecoAction(t, eco, "edit_document", mustJSONString(map[string]any{"name": xart.Name, "base64": xart.Base64, "from": "不存在", "to": "x"})); e == nil {
		t.Fatal("missing text replace succeeded")
	}

	// PDF（ASCII）生成 → 读取 → 编辑
	genP := mustEcoAction(t, eco, "generate_document", `{"format":"pdf","name":"paper","draft":{"title":"Groundwater Report","content":"Fluoride level is 1.2 mg/L."}}`)
	part := genP["artifact"].(documentArtifact)
	if part.Format != "pdf" || !strings.Contains(part.Document.Text, "Groundwater Report") || !strings.Contains(part.Document.Text, "1.2 mg/L") {
		t.Fatalf("pdf read wrong: %+v", part.Document)
	}
	pedit := mustEcoAction(t, eco, "edit_document", mustJSONString(map[string]any{"name": "paper.pdf", "base64": part.Base64, "from": "1.2 mg/L", "to": "2.4 mg/L"}))
	if !strings.Contains(pedit["artifact"].(documentArtifact).Document.Text, "2.4 mg/L") {
		t.Fatalf("pdf edit wrong: %v", pedit)
	}
	// PDF 中文：生成（嵌入子集化中文字体）→ 自读回不乱码 → 中文编辑；体积可控
	genCN := mustEcoAction(t, eco, "generate_document", mustJSONString(map[string]any{
		"format": "pdf", "name": "地下水氟报告",
		"draft": map[string]any{"title": "地下水氟研究报告", "content": "采样点 S1 氟含量 1.2 mg/L，需关注健康风险。\n第二段：水文地球化学分析。"},
	}))
	cnArt := genCN["artifact"].(documentArtifact)
	if cnArt.Format != "pdf" || !strings.Contains(cnArt.Document.Text, "地下水氟研究报告") ||
		!strings.Contains(cnArt.Document.Text, "氟含量 1.2 mg/L") || !strings.Contains(cnArt.Document.Text, "第二段：水文地球化学分析") {
		t.Fatalf("chinese pdf read wrong: %+v", cnArt.Document)
	}
	if cnArt.Size <= 0 || cnArt.Size > 1<<20 {
		t.Fatalf("chinese pdf subset size out of controlled range: %d bytes", cnArt.Size)
	}
	cnEdit := mustEcoAction(t, eco, "edit_document", mustJSONString(map[string]any{
		"name": "地下水氟报告.pdf", "base64": cnArt.Base64, "from": "1.2 mg/L", "to": "2.4 mg/L",
	}))
	if !strings.Contains(cnEdit["artifact"].(documentArtifact).Document.Text, "氟含量 2.4 mg/L") {
		t.Fatalf("chinese pdf edit wrong: %v", cnEdit)
	}
	// 无字形的字符（emoji）如实报错，不输出乱码/假中文
	if _, e := ecoAction(t, eco, "generate_document", `{"format":"pdf","draft":{"title":"中文😀"}}`); e == nil {
		t.Fatal("unsupported glyph should fail truthfully")
	}
	// list_actions 包含新增 action 与仍不开放 action 的明确原因
	acts := eco.actions()
	seen := map[string]map[string]any{}
	for _, a := range acts {
		seen[a["name"].(string)] = a
	}
	for _, name := range []string{"save_expert", "import_expert", "export_expert", "save_expert_team", "install_skill_path", "install_skill_folder", "install_skill_file", "install_skill_git", "generate_document", "read_document", "edit_document", "skill_market_install", "update_all_skills", "download_expert", "delete_expert_cache", "start_expert_team"} {
		if seen[name] == nil || seen[name]["availability"] != "implemented" || seen[name]["note"] == "" {
			t.Fatalf("action %s missing/not implemented in list: %v", name, seen[name])
		}
	}
	for _, name := range []string{"probe_filesystem", "probe_filesystem_write", "update_check", "update_download", "update_install", "update_status", "desktop_session", "cancel_expert_team"} {
		if seen[name] == nil || seen[name]["availability"] != "implemented" || seen[name]["note"] == "" {
			t.Fatalf("action %s missing/not implemented in list: %v", name, seen[name])
		}
	}
	for _, name := range []string{"desktop_control"} {
		if seen[name] == nil || seen[name]["availability"] != "implemented" || seen[name]["note"] == "" {
			t.Fatalf("desktop_control should be implemented with permission-gated real driver in BATCH16: %v", seen[name])
		}
	}
	// probe_filesystem 已实现但只允许白名单目录：C:\ 不在白名单必须明确拒绝。
	if _, e := ecoAction(t, eco, "probe_filesystem", `{"path":"C:\\"}`); e == nil || !strings.Contains(e.Error(), "白名单") {
		t.Fatalf("probe_filesystem outside whitelist should be rejected: %v", e)
	}
}

func mustDecodeB64(t *testing.T, s string) []byte {
	t.Helper()
	b, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
