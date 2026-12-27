package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSkillMarketInstallAndUpdateAllMockTLS(t *testing.T) {
	var mu sync.Mutex
	manifest := "---\nname: demo-skill\ndescription: 演示技能\n---\n\n# Demo v1\n按步骤完成任务。\n"
	guide := "guide v1"
	runScriptFetched := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/acme/skills" && r.Method == "GET":
			fmt.Fprint(w, `{"default_branch":"main","full_name":"acme/skills"}`)
		case r.URL.Path == "/repos/acme/skills/git/trees/main" && r.Method == "GET":
			fmt.Fprint(w, `{"sha":"tree-sha-1","tree":[{"path":"skills/demo/SKILL.md","type":"blob","size":100},{"path":"skills/demo/guide.md","type":"blob","size":20},{"path":"skills/demo/run.sh","type":"blob","size":30}]}`)
		case r.URL.Path == "/raw/acme/skills/main/skills/demo/SKILL.md":
			fmt.Fprint(w, manifest)
		case r.URL.Path == "/raw/acme/skills/main/skills/demo/guide.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, guide)
		case strings.Contains(r.URL.Path, "run.sh"):
			runScriptFetched = true
			w.WriteHeader(403)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	skills := &skillInstallStore{
		root: filepath.Join(dir, "installed-skills"), httpClient: srv.Client(),
		marketSearchURL: srv.URL + "/search", githubAPIBase: srv.URL, githubRawBase: srv.URL + "/raw",
		getenv: func(string) string { return "" },
	}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	// 市场源不可达/无效参数：如实报错不假成功
	if _, e := ecoAction(t, eco, "skill_market_install", `{"market_id":""}`); e == nil {
		t.Fatal("empty market_id accepted")
	}
	if _, e := ecoAction(t, eco, "skill_market_install", `{"market_id":"example.com/repo/skill"}`); e == nil || !strings.Contains(e.Error(), "不是 GitHub 仓库") {
		t.Fatalf("non-github source error wrong: %v", e)
	}
	rep := mustEcoAction(t, eco, "skill_market_install", `{"market_id":"acme/skills/demo"}`)
	if rep["ok"] != true || rep["source_kind"] != "market" || rep["source_location"] != "acme/skills/demo" ||
		rep["scripts_enabled"] != false || rep["skipped_scripts"].(int) != 1 {
		t.Fatalf("market install report: %v", rep)
	}
	if runScriptFetched {
		t.Fatal("market installer fetched executable script")
	}
	rows, e := skills.list()
	if e != nil || len(rows) != 1 || rows[0].ID != "demo-skill" || rows[0].SourceKind != "market" || rows[0].ScriptsEnabled ||
		len(rows[0].Scripts) != 0 || len(rows[0].Files) != 2 {
		t.Fatalf("installed skill state wrong: %+v err=%v", rows, e)
	}
	// 重启后仍在（真落盘）
	skills2 := &skillInstallStore{root: skills.root}
	eco2 := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills2)
	v := mustEcoAction(t, eco2, "skill_library", `{}`)
	if !strings.Contains(fmt.Sprint(v), "acme/skills/demo") {
		t.Fatalf("skill not persisted after reload: %v", v)
	}
	// 换回带 mock 端点的 store 执行更新
	eco2.skills = skills
	// update_all_skills：未变化 → up_to_date
	up := mustEcoAction(t, eco2, "update_all_skills", `{}`)
	if up["ok"] != true || up["checked"].(int) != 1 || up["up_to_date"].(int) != 1 || up["updated"].(int) != 0 {
		t.Fatalf("update up_to_date: %v", up)
	}
	// 模拟远端更新：再次 update_all_skills → 原子更新到 v2
	mu.Lock()
	manifest = "---\nname: demo-skill\ndescription: 演示技能 v2\n---\n\n# Demo v2\n新的步骤。\n"
	guide = "guide v2"
	mu.Unlock()
	up = mustEcoAction(t, eco2, "update_all_skills", `{}`)
	if up["ok"] != true || up["updated"].(int) != 1 || up["failed"].(int) != 0 {
		t.Fatalf("update updated: %v", up)
	}
	_, body, e := skills.resolveByID("demo-skill")
	if e != nil || !strings.Contains(body, "Demo v2") {
		t.Fatalf("updated manifest not installed: %v %q", e, body)
	}
	rows, _ = skills.list()
	if len(rows) != 1 || !strings.Contains(rows[0].Description, "v2") {
		t.Fatalf("updated skill list: %+v", rows)
	}
	// 本地 folder 来源：update_all_skills 如实 skipped
	folder := filepath.Join(dir, "local-skill")
	if e := os.MkdirAll(folder, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: local-skill\ndescription: 本地技能\n---\n\n本地说明。\n"), 0600); e != nil {
		t.Fatal(e)
	}
	mustEcoAction(t, eco2, "install_skill_folder", mustJSONString(map[string]any{"directory": folder}))
	up = mustEcoAction(t, eco2, "update_all_skills", `{}`)
	if up["ok"] != true || up["skipped"].(int) != 1 || up["up_to_date"].(int) != 1 {
		t.Fatalf("update with local source: %v", up)
	}
	results := up["results"].([]skillUpdateRow)
	foundSkip := false
	for _, r := range results {
		if r.SkillID == "local-skill" && r.Status == "skipped" && strings.Contains(r.Message, "本地来源") {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatalf("local source not skipped: %+v", results)
	}
}

func TestUpdateAllSkillsGitRealClone(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, "repo")
	if e := os.MkdirAll(filepath.Join(gitDir, "sub", "scripts"), 0700); e != nil {
		t.Fatal(e)
	}
	manifest := "---\nname: git-update\ndescription: git 更新测试\n---\n\n# Git v1\n初始说明。\n"
	_ = os.WriteFile(filepath.Join(gitDir, "sub", "SKILL.md"), []byte(manifest), 0600)
	_ = os.WriteFile(filepath.Join(gitDir, "sub", "scripts", "run.ps1"), []byte("Write-Output never"), 0600)
	gitRun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = gitDir
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v failed: %v %s", args, e, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "test@example.com")
	gitRun("config", "user.name", "Test")
	gitRun("add", ".")
	gitRun("commit", "-q", "-m", "init")
	url := "file:///" + strings.TrimPrefix(filepath.ToSlash(gitDir), "/")
	skills := &skillInstallStore{root: filepath.Join(dir, "skills")}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	rep := mustEcoAction(t, eco, "install_skill_git", mustJSONString(map[string]any{"url": url, "subdirectory": "sub"}))
	if rep["skill_id"] != "git-update" || rep["source_kind"] != "git" || rep["scripts_enabled"] != false {
		t.Fatalf("git install: %v", rep)
	}
	up := mustEcoAction(t, eco, "update_all_skills", `{}`)
	if up["ok"] != true || up["up_to_date"].(int) != 1 || up["updated"].(int) != 0 {
		t.Fatalf("git update unchanged: %v", up)
	}
	// 新提交：改正文与参考文件
	manifest2 := "---\nname: git-update\ndescription: git 更新测试 v2\n---\n\n# Git v2\n更新后的说明。\n"
	_ = os.WriteFile(filepath.Join(gitDir, "sub", "SKILL.md"), []byte(manifest2), 0600)
	gitRun("add", ".")
	gitRun("commit", "-q", "-m", "v2")
	newRev := gitRun("rev-parse", "HEAD")
	up = mustEcoAction(t, eco, "update_all_skills", `{}`)
	if up["ok"] != true || up["updated"].(int) != 1 || up["failed"].(int) != 0 {
		t.Fatalf("git update changed: %v", up)
	}
	rows := up["results"].([]skillUpdateRow)
	if len(rows) != 1 || rows[0].Status != "updated" || rows[0].NewRevision != newRev || rows[0].OldRevision == newRev {
		t.Fatalf("git update row: %+v", rows)
	}
	info, body, e := skills.resolveByID("git-update")
	if e != nil || !strings.Contains(body, "Git v2") || info.Revision != newRev || info.ScriptsEnabled || len(info.Scripts) != 1 {
		t.Fatalf("git updated skill wrong: info=%+v err=%v body=%q", info, e, body)
	}
	up = mustEcoAction(t, eco, "update_all_skills", `{}`)
	if up["up_to_date"].(int) != 1 {
		t.Fatalf("git update after v2 should be up_to_date: %v", up)
	}
}

// TestRealRemoteActions 需要真实外网（GitHub/agency-agents-zh 与 skills.sh），
// 仅 YANBAN_REAL_REMOTE=1 时运行；不写入用户真实数据目录（全部用 t.TempDir）。
func TestRealRemoteActions(t *testing.T) {
	if os.Getenv("YANBAN_REAL_REMOTE") != "1" {
		t.Skip("set YANBAN_REAL_REMOTE=1 to run real network remote actions")
	}
	dir := t.TempDir()
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	skills := &skillInstallStore{root: filepath.Join(dir, "skills")}
	eco := newEcosystemService(dir, experts,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	// 1) 真实下载 agency-agents-zh 远程专家（旧版已知 ID：人类学家）
	rep := mustEcoAction(t, eco, "download_expert", `{"expert_id":"agency-academic-2567ea987d1cf0bbd224"}`)
	if rep["downloaded"] != true || rep["cached"] != true {
		t.Fatalf("real expert download: %v", rep)
	}
	def := rep["expert"].(expertDef)
	if def.Name != "人类学家" || def.SourcePath != "academic/academic-anthropologist.md" || !strings.Contains(def.Persona, "人类学") {
		t.Fatalf("real expert content unexpected: %+v", def)
	}
	t.Logf("real_expert=%s path=%s persona_runes=%d", def.Name, def.SourcePath, len([]rune(def.Persona)))
	// 2) 真实技能市场安装（skills.sh 搜索 → GitHub 公共仓库文本技能包；不下载脚本）
	dl, e := skills.downloadMarketSkill(context.Background(), "anthropics/skills/pdf")
	if e != nil {
		t.Fatalf("real market download: %v", e)
	}
	info, e := skills.installSkillPackage(dl.Pkg)
	if e != nil {
		t.Fatalf("real market install: %v", e)
	}
	if info.SourceKind != "market" || info.ScriptsEnabled || len(info.Scripts) != 0 || !strings.Contains(info.SourceLocation, "anthropics/skills/pdf") {
		t.Fatalf("real market installed info: %+v", info)
	}
	t.Logf("real_market_skill=%s location=%s files=%d skipped_scripts=%d skipped_files=%d", info.ID, info.SourceLocation, len(info.Files), dl.SkippedScripts, dl.SkippedFiles)
}

func TestSkillMarketUnreachableErrorsTruthfully(t *testing.T) {
	closed := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := closed.URL
	closed.Close()
	skills := &skillInstallStore{
		root: filepath.Join(t.TempDir(), "skills"), httpClient: &http.Client{Timeout: 1500 * time.Millisecond},
		githubAPIBase: url, githubRawBase: url + "/raw", getenv: func(string) string { return "" },
	}
	dir := t.TempDir()
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	_, e := ecoAction(t, eco, "skill_market_install", `{"market_id":"acme/skills/demo"}`)
	if e == nil || !strings.Contains(e.Error(), "技能市场源不可达") || !strings.Contains(e.Error(), "下一步") {
		t.Fatalf("unreachable market error not truthful: %v", e)
	}
	if rows, _ := skills.list(); len(rows) != 0 {
		t.Fatalf("failed install wrote skills: %+v", rows)
	}
}

func TestRemoteExpertDownloadCacheDeleteMockTLS(t *testing.T) {
	relPath := "academic/academic-anthropologist.md"
	expertID := "agency-academic-" + expertPathHash(relPath)
	markdown := "---\nname: 人类学家\ndescription: 文化与民族志方法专家\nemoji: 🦴\ncolor: \"#D97706\"\ntools: [Read]\nservices: []\n---\n\n你是人类学家，重视田野调查证据与文化语境。\n"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/MrChen0210/agency-agents-zh":
			fmt.Fprint(w, `{"default_branch":"main","full_name":"MrChen0210/agency-agents-zh"}`)
		case "/repos/MrChen0210/agency-agents-zh/git/trees/main":
			fmt.Fprintf(w, `{"sha":"tree-rev-1","tree":[{"path":%q,"type":"blob"}]}`, relPath)
		case "/raw/MrChen0210/agency-agents-zh/main/" + relPath:
			w.Header().Set("Content-Type", "text/markdown")
			fmt.Fprint(w, markdown)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	experts := &expertStore{
		path: filepath.Join(dir, "experts-state.json"), httpClient: srv.Client(),
		agencyAPIBase: srv.URL, agencyRawBase: srv.URL + "/raw", agencyRepo: "MrChen0210/agency-agents-zh",
	}
	eco := newEcosystemService(dir, experts,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	// 内置专家无需下载
	bi := mustEcoAction(t, eco, "download_expert", `{"expert_id":"hydrogeochemistry"}`)
	if bi["downloaded"] != false || bi["cached"] != false {
		t.Fatalf("builtin download result wrong: %v", bi)
	}
	// 无效 ID 如实报错
	if _, e := ecoAction(t, eco, "download_expert", `{"expert_id":"bad-id"}`); e == nil || !strings.Contains(e.Error(), "无效") {
		t.Fatalf("bad expert id: %v", e)
	}
	rep := mustEcoAction(t, eco, "download_expert", mustJSONString(map[string]any{"expert_id": expertID}))
	if rep["downloaded"] != true || rep["cached"] != true || rep["expert_id"] != expertID {
		t.Fatalf("download expert: %v", rep)
	}
	def, ok := rep["expert"].(expertDef)
	if !ok || def.Name != "人类学家" || def.Remote != true || def.SourcePath != relPath || def.SourceRevision != "tree-rev-1" || !strings.Contains(def.Persona, "田野调查") {
		t.Fatalf("downloaded expert wrong: %+v", rep["expert"])
	}
	// 重启后缓存仍在，可查详情
	experts2 := &expertStore{path: experts.path, httpClient: srv.Client(), agencyAPIBase: srv.URL, agencyRawBase: srv.URL + "/raw", agencyRepo: experts.agencyRepo}
	eco2 := newEcosystemService(dir, experts2,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	q := mustEcoAction(t, eco2, "query_experts", `{"query":"人类学家"}`)
	if !strings.Contains(fmt.Sprint(q), expertID) {
		t.Fatalf("cached expert missing after reload: %v", q)
	}
	// 再次下载返回已缓存，不重复联网
	rep2 := mustEcoAction(t, eco2, "download_expert", mustJSONString(map[string]any{"expert_id": expertID}))
	if rep2["downloaded"] != false || rep2["cached"] != true {
		t.Fatalf("cached redownload wrong: %v", rep2)
	}
	// 删除缓存真落盘
	del := mustEcoAction(t, eco2, "delete_expert_cache", mustJSONString(map[string]any{"expert_id": expertID}))
	if del["deleted"] != true || del["cached"] != false {
		t.Fatalf("delete cache: %v", del)
	}
	q = mustEcoAction(t, eco2, "query_experts", `{"query":"人类学家"}`)
	if strings.Contains(fmt.Sprint(q), expertID) {
		t.Fatalf("deleted cache still listed: %v", q)
	}
	experts3 := &expertStore{path: experts.path}
	eco3 := newEcosystemService(dir, experts3,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	q = mustEcoAction(t, eco3, "query_experts", `{"query":"人类学家"}`)
	if strings.Contains(fmt.Sprint(q), expertID) {
		t.Fatalf("deleted cache resurrected after reload: %v", q)
	}
	if _, e := ecoAction(t, eco3, "delete_expert_cache", mustJSONString(map[string]any{"expert_id": expertID})); e == nil {
		t.Fatal("second delete cache should error")
	}
	// 远程源不可达：明确报错且不写缓存
	closed := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := closed.URL
	closed.Close()
	expertsErr := &expertStore{path: filepath.Join(dir, "experts-state.json"), httpClient: &http.Client{Timeout: 1500 * time.Millisecond}, agencyAPIBase: url, agencyRawBase: url + "/raw", agencyRepo: "MrChen0210/agency-agents-zh"}
	ecoErr := newEcosystemService(dir, expertsErr,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	_, e := ecoAction(t, ecoErr, "download_expert", mustJSONString(map[string]any{"expert_id": expertID}))
	if e == nil || !strings.Contains(e.Error(), "远程专家源不可达") || !strings.Contains(e.Error(), "下一步") {
		t.Fatalf("unreachable expert source error wrong: %v", e)
	}
}

func TestStartExpertTeamRealDispatchPersistence(t *testing.T) {
	dir := t.TempDir()
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	eco := newEcosystemService(dir, experts,
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	// 未装配执行器：如实报错
	if _, e := ecoAction(t, eco, "start_expert_team", `{"team_id":"experiment-data-team","goal":"设计实验"}`); e == nil || !strings.Contains(e.Error(), "专家团执行器尚未就绪") {
		t.Fatalf("no runner error wrong: %v", e)
	}
	// 创建 2 人自定义专家团
	mustEcoAction(t, eco, "save_expert_team", `{"team":{"id":"batch4-team","name":"数据复核团","description":"两人复核","members":[{"expert_id":"hydrogeochemistry","role":"水化学分析"},{"expert_id":"statistics","role":"统计分析"}]}}`)
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	var mu sync.Mutex
	var captured [][]chatMessage
	chat.models["compatible"] = captureChatModel{onReply: func(in []chatMessage) string {
		mu.Lock()
		captured = append(captured, append([]chatMessage(nil), in...))
		mu.Unlock()
		return "成员真实模型回复"
	}}
	win := &assistantWindows{chat: chat, ecosystem: eco, path: filepath.Join(dir, "assistant-windows.json")}
	win.run = func(ctx context.Context, q chatRequest) {
		if _, e := chat.performSend(ctx, q); e != nil {
			t.Errorf("performSend: %v", e)
		}
	}
	eco.teamRunner = win
	rep := mustEcoAction(t, eco, "start_expert_team", `{"team_id":"batch4-team","goal":"评估地下水氟风险","request_id":"team-req-1"}`)
	if rep["status"] != "running" || rep["executed"] != true || rep["model"] != "compatible" {
		t.Fatalf("start team response: %v", rep)
	}
	members := rep["members"].([]map[string]any)
	taskIDs := rep["task_ids"].([]int)
	if len(members) != 2 || len(taskIDs) != 2 || taskIDs[0] == taskIDs[1] {
		t.Fatalf("team members/tasks wrong: %v", rep)
	}
	// 真实 performSend 已执行：2 个会话、每个都有模型回复与分工/目标
	convs, _, e := chat.snapshot()
	if e != nil || len(convs) != 2 {
		t.Fatalf("conversations after team start: %d err=%v", len(convs), e)
	}
	mu.Lock()
	nCaptured := len(captured)
	mu.Unlock()
	if nCaptured != 2 {
		t.Fatalf("model not called for each member: %d", nCaptured)
	}
	for _, in := range captured {
		joined := ""
		for _, m := range in {
			joined += m.Content + "\n"
		}
		if !strings.Contains(joined, "评估地下水氟风险") || !strings.Contains(joined, "水化学分析") && !strings.Contains(joined, "统计分析") {
			t.Fatalf("member prompt missing goal/role: %s", joined)
		}
	}
	// 取第一个成员真实结果
	v, handled, e := win.invoke("read_result", json.RawMessage(mustJSONString(map[string]any{"task_id": taskIDs[0]})))
	if !handled || e != nil || !strings.Contains(fmt.Sprint(v), "成员真实模型回复") {
		t.Fatalf("read_result after team start: %v handled=%v err=%v", v, handled, e)
	}
	// 同一 request_id 幂等：不重复派发
	repDup := mustEcoAction(t, eco, "start_expert_team", `{"team_id":"batch4-team","goal":"评估地下水氟风险","request_id":"team-req-1"}`)
	if repDup["deduplicated"] != true || fmt.Sprint(repDup["task_ids"]) != fmt.Sprint(taskIDs) {
		t.Fatalf("team dedupe wrong: %v", repDup)
	}
	convs2, _, _ := chat.snapshot()
	if len(convs2) != 2 {
		t.Fatalf("dedupe created extra conversations: %d", len(convs2))
	}
	if _, e := ecoAction(t, eco, "start_expert_team", `{"team_id":"batch4-team","goal":"另一个目标","request_id":"team-req-1"}`); e == nil {
		t.Fatal("request_id reuse with different goal accepted")
	}
	// 运行记录落盘：新实例读同一目录仍能幂等返回已有任务
	eco2 := newEcosystemService(dir, &expertStore{path: experts.path},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	chat2 := newChatStore(filepath.Join(dir, "conversations.json"))
	win2 := &assistantWindows{chat: chat2, ecosystem: eco2, path: win.path}
	eco2.teamRunner = win2
	repReload := mustEcoAction(t, eco2, "start_expert_team", `{"team_id":"batch4-team","goal":"评估地下水氟风险","request_id":"team-req-1"}`)
	if repReload["deduplicated"] != true || fmt.Sprint(repReload["task_ids"]) != fmt.Sprint(taskIDs) {
		t.Fatalf("team run not persistent: %v", repReload)
	}
	// 未知专家团 / 无模型通道：如实报错
	if _, e := ecoAction(t, eco, "start_expert_team", `{"team_id":"no-such-team","goal":"x"}`); e == nil || !strings.Contains(e.Error(), "expert team not found") {
		t.Fatalf("unknown team error wrong: %v", e)
	}
	ecoNoModel := newEcosystemService(dir, &expertStore{path: experts.path},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(dir, "skills")})
	chatNoModel := newChatStore(filepath.Join(dir, "conv-no-model.json"))
	winNoModel := &assistantWindows{chat: chatNoModel, ecosystem: ecoNoModel, path: filepath.Join(dir, "windows-no-model.json")}
	ecoNoModel.teamRunner = winNoModel
	if _, e := ecoAction(t, ecoNoModel, "start_expert_team", `{"team_id":"batch4-team","goal":"x"}`); e == nil || !strings.Contains(e.Error(), "没有可用的真实模型通道") {
		t.Fatalf("no model error wrong: %v", e)
	}
	if convs3, _, _ := chatNoModel.snapshot(); len(convs3) != 0 {
		t.Fatalf("no-model team start created conversations: %d", len(convs3))
	}
}
