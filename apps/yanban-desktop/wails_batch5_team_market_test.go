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

type batch5FuncModel func(context.Context, []chatMessage) (string, error)

func (f batch5FuncModel) reply(ctx context.Context, msgs []chatMessage) (string, error) {
	return f(ctx, msgs)
}

func newBatch5TeamEco(t *testing.T) (*ecosystemService, *chatStore, *assistantWindows, string) {
	t.Helper()
	dir := t.TempDir()
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "skills")})
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	win := &assistantWindows{chat: chat, ecosystem: eco, path: filepath.Join(dir, "assistant-windows.json")}
	eco.teamRunner = win
	return eco, chat, win, dir
}

func waitTeamRunStatus(t *testing.T, win *assistantWindows, runID string, wantNotRunning bool, timeout time.Duration) teamRunRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r, ok, e := win.teamRunStatus(runID)
		if e != nil {
			t.Fatalf("teamRunStatus: %v", e)
		}
		if !ok {
			t.Fatalf("team run %s not found in ledger", runID)
		}
		if !wantNotRunning || (r.Status != "running" && r.Status != "") {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("team run %s still running after %s: %+v", runID, timeout, r)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBatch5ExpertTeamConcurrencyIsolationPersistence(t *testing.T) {
	eco, chat, win, dir := newBatch5TeamEco(t)
	mustEcoAction(t, eco, "save_expert_team", `{"team":{"id":"batch5-iso-team","name":"并发隔离测试团","members":[{"expert_id":"hydrogeochemistry"},{"expert_id":"groundwater-fluoride"},{"expert_id":"statistics"},{"expert_id":"origin-plotting"}]}}`)
	var mu sync.Mutex
	active, maxActive := 0, 0
	chat.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			active--
			mu.Unlock()
		}()
		prompt := ""
		if len(msgs) > 0 {
			prompt = msgs[len(msgs)-1].Content
		}
		select {
		case <-time.After(80 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if strings.Contains(prompt, "统计建模专家") {
			return "", errors.New("模拟统计成员失败")
		}
		return "成员完成：真实模型回复", nil
	})
	rep := mustEcoAction(t, eco, "start_expert_team", `{"team_id":"batch5-iso-team","goal":"并发与单成员失败隔离","request_id":"batch5-iso-req","max_concurrency":2,"timeout_seconds":30}`)
	runID := rep["team_run_id"].(string)
	r := waitTeamRunStatus(t, win, runID, true, 5*time.Second)
	if r.Status != "partial_failed" || r.CompletedCount != 3 || r.FailedCount != 1 {
		t.Fatalf("team aggregate status wrong: %+v", r)
	}
	mu.Lock()
	peak := maxActive
	mu.Unlock()
	if peak > 2 || peak < 2 {
		t.Fatalf("max_concurrency=2 should bound concurrent model calls to 2, peak=%d", peak)
	}
	var failedMember, completedMember *teamRunMember
	for i := range r.Members {
		m := &r.Members[i]
		if m.ExpertID == "statistics" {
			failedMember = m
		} else if m.Status == "completed" {
			completedMember = m
		}
	}
	if failedMember == nil || failedMember.Status != "failed" || failedMember.Error == "" {
		t.Fatalf("failed member not isolated/recorded: %+v", failedMember)
	}
	if completedMember == nil || completedMember.ResultPreview == "" || completedMember.TaskID == 0 {
		t.Fatalf("completed member missing preview/task: %+v", completedMember)
	}
	// 持久化一致：读取 team-runs.json 原始内容与重启后的新实例都看到同样的终态。
	raw, e := os.ReadFile(filepath.Join(dir, "team-runs.json"))
	if e != nil || !strings.Contains(string(raw), `"status":"partial_failed"`) || !strings.Contains(string(raw), `"completed_count":3`) || !strings.Contains(string(raw), "成员完成：真实模型回复") {
		t.Fatalf("team-runs.json not consistent: err=%v raw=%s", e, raw)
	}
	winReload := &assistantWindows{chat: newChatStore(filepath.Join(dir, "conversations.json")), path: win.path}
	rr, ok, e := winReload.teamRunStatus(runID)
	if e != nil || !ok || rr.Status != "partial_failed" || rr.CompletedCount != 3 || rr.FailedCount != 1 {
		t.Fatalf("reloaded ledger inconsistent: ok=%v err=%v %+v", ok, e, rr)
	}
	// 真实模型回复可通过 read_result 取到，与持久化预览一致。
	v, handled, e := win.invoke("read_result", json.RawMessage(mustJSONString(map[string]any{"task_id": completedMember.TaskID})))
	if !handled || e != nil || !strings.Contains(fmt.Sprint(v), "成员完成：真实模型回复") {
		t.Fatalf("read_result mismatch after team completion: handled=%v err=%v v=%v", handled, e, v)
	}
	// 已完成任务不能再取消：如实报错。
	if _, e := ecoAction(t, eco, "cancel_expert_team", mustJSONString(map[string]any{"run_id": runID})); e == nil || !strings.Contains(e.Error(), "未在运行中") {
		t.Fatalf("cancel finished run should error truthfully: %v", e)
	}
	t.Logf("team_iso status=%s completed=%d failed=%d peak_concurrency=%d", r.Status, r.CompletedCount, r.FailedCount, peak)

	// 单成员准备失败隔离：自定义专家被删除后，团里该成员 failed，其余成员继续完成并落盘。
	eco2, chat2, win2, _ := newBatch5TeamEco(t)
	saved := mustEcoAction(t, eco2, "save_expert", `{"expert":{"id":"batch5-temp-member","name":"临时测试成员","department":"测试","description":"临时","persona":"你是临时测试成员，基于事实回答。"}}`)
	_ = saved
	mustEcoAction(t, eco2, "save_expert_team", `{"team":{"id":"batch5-prep-team","name":"准备失败隔离团","members":[{"expert_id":"batch5-temp-member"},{"expert_id":"statistics"}]}}`)
	if _, e := ecoAction(t, eco2, "delete_expert", `{"expert_id":"batch5-temp-member"}`); e != nil {
		t.Fatalf("delete temp expert: %v", e)
	}
	chat2.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		return "其余成员正常完成", nil
	})
	rep2 := mustEcoAction(t, eco2, "start_expert_team", `{"team_id":"batch5-prep-team","goal":"验证单成员缺失隔离","request_id":"batch5-prep-req","timeout_seconds":30}`)
	r2 := waitTeamRunStatus(t, win2, rep2["team_run_id"].(string), true, 5*time.Second)
	if r2.Status != "partial_failed" || r2.CompletedCount != 1 || r2.FailedCount != 1 {
		t.Fatalf("prep failure isolation wrong: %+v", r2)
	}
	if r2.Members[0].ExpertID != "batch5-temp-member" || r2.Members[0].Status != "failed" || !strings.Contains(r2.Members[0].Error, "不存在") || r2.Members[1].Status != "completed" {
		t.Fatalf("prep failed member not isolated: %+v", r2.Members)
	}
}

func TestBatch5ExpertTeamTimeoutAndCancel(t *testing.T) {
	// 超时：成员阻塞到 ctx 超时，状态落盘 timeout/timed_out，不挂死。
	eco, chat, win, _ := newBatch5TeamEco(t)
	mustEcoAction(t, eco, "save_expert_team", `{"team":{"id":"batch5-timeout-team","name":"超时测试团","members":[{"expert_id":"hydrogeochemistry"},{"expert_id":"statistics"}]}}`)
	chat.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	start := time.Now()
	rep := mustEcoAction(t, eco, "start_expert_team", `{"team_id":"batch5-timeout-team","goal":"超时测试","request_id":"batch5-timeout-req","timeout_seconds":1,"max_concurrency":1}`)
	r := waitTeamRunStatus(t, win, rep["team_run_id"].(string), true, 5*time.Second)
	if r.Status != "timed_out" || r.TimedOutCount != 2 || r.CompletedCount != 0 {
		t.Fatalf("timeout run status wrong: %+v", r)
	}
	for _, m := range r.Members {
		if m.Status != "timeout" || !strings.Contains(m.Error, "超时") {
			t.Fatalf("member timeout status wrong: %+v", m)
		}
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("timeout enforcement too slow: %v", elapsed)
	}
	raw, _ := os.ReadFile(win.teamRunsPath())
	if !strings.Contains(string(raw), `"status":"timed_out"`) || !strings.Contains(string(raw), `"status":"timeout"`) {
		t.Fatalf("timeout state not persisted: %s", raw)
	}

	// 取消：成员运行中调用 cancel_expert_team，立即落盘 canceled，模型 ctx 被取消，后续不能再取消。
	eco2, chat2, win2, _ := newBatch5TeamEco(t)
	mustEcoAction(t, eco2, "save_expert_team", `{"team":{"id":"batch5-cancel-team","name":"取消测试团","members":[{"expert_id":"hydrogeochemistry"},{"expert_id":"statistics"}]}}`)
	started := make(chan struct{}, 2)
	ctxCanceled := make(chan struct{}, 2)
	chat2.models["compatible"] = batch5FuncModel(func(ctx context.Context, msgs []chatMessage) (string, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case ctxCanceled <- struct{}{}:
		default:
		}
		return "", ctx.Err()
	})
	mustEcoAction(t, eco2, "start_expert_team", `{"team_id":"batch5-cancel-team","goal":"取消测试","request_id":"batch5-cancel-req","timeout_seconds":30,"max_concurrency":1}`)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("team model never started")
	}
	cancelResp := mustEcoAction(t, eco2, "cancel_expert_team", `{"run_id":"batch5-cancel-req"}`)
	if cancelResp["status"] != "canceled" || cancelResp["canceled_count"].(int) != 2 {
		t.Fatalf("cancel response wrong: %v", cancelResp)
	}
	select {
	case <-ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("model context was not canceled")
	}
	r2 := waitTeamRunStatus(t, win2, "batch5-cancel-req", true, 3*time.Second)
	if r2.Status != "canceled" || !r2.Canceled || r2.CanceledCount != 2 {
		t.Fatalf("canceled run state wrong: %+v", r2)
	}
	for _, m := range r2.Members {
		if m.Status != "canceled" || m.Error == "" {
			t.Fatalf("canceled member wrong: %+v", m)
		}
	}
	raw2, _ := os.ReadFile(win2.teamRunsPath())
	if !strings.Contains(string(raw2), `"status":"canceled"`) || !strings.Contains(string(raw2), `"canceled":true`) {
		t.Fatalf("canceled state not persisted: %s", raw2)
	}
	if _, _, e := eco2.action("tester", "cancel_expert_team", json.RawMessage(`{"run_id":"batch5-cancel-req"}`)); e == nil {
		t.Fatal("cancel twice should fail truthfully")
	}
	if _, _, e := eco2.action("tester", "cancel_expert_team", json.RawMessage(`{"run_id":"no-such-run"}`)); e == nil {
		t.Fatal("cancel unknown run should fail")
	}
}

func newMarketMock(t *testing.T, manifest *string, guide *string) (*httptest.Server, *skillInstallStore, *ecosystemService) {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mf, gd := *manifest, *guide
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/acme/skills":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case r.URL.Path == "/repos/acme/skills/git/trees/main":
			fmt.Fprint(w, `{"sha":"t","tree":[{"path":"skills/demo/SKILL.md","type":"blob","size":100},{"path":"skills/demo/guide.md","type":"blob","size":20}]}`)
		case r.URL.Path == "/raw/acme/skills/main/skills/demo/SKILL.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, mf)
		case r.URL.Path == "/raw/acme/skills/main/skills/demo/guide.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, gd)
		default:
			http.NotFound(w, r)
		}
	}))
	dir := t.TempDir()
	skills := &skillInstallStore{
		root: filepath.Join(dir, "installed-skills"), httpClient: srv.Client(),
		marketSearchURL: srv.URL + "/search", githubAPIBase: srv.URL, githubRawBase: srv.URL + "/raw",
		getenv: func(string) string { return "" },
	}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	return srv, skills, eco
}

func TestBatch5SkillMarketValidationFailureKeepsOldVersion(t *testing.T) {
	manifest := "---\nname: demo-skill\ndescription: 演示技能 v1\n---\n\n# Demo v1\n初始说明。\n"
	guide := "guide v1"
	srv, skills, eco := newMarketMock(t, &manifest, &guide)
	defer srv.Close()
	v1 := mustEcoAction(t, eco, "skill_market_install", `{"market_id":"acme/skills/demo"}`)
	if v1["ok"] != true {
		t.Fatalf("install v1: %v", v1)
	}
	oldInfo, oldBody, e := skills.resolveByID("demo-skill")
	if e != nil || !strings.Contains(oldBody, "Demo v1") {
		t.Fatalf("v1 not installed: %v %q", e, oldBody)
	}
	// 新版本 name 不一致（校验失败）：update_all_skills 报 failed，旧版本文件与 receipt 保持不变。
	manifest = "---\nname: other-skill\ndescription: 错误技能\n---\n\n# Evil\n不应覆盖。\n"
	guide = "guide evil"
	up := mustEcoAction(t, eco, "update_all_skills", `{}`)
	if up["ok"] != false || up["failed"].(int) != 1 || up["updated"].(int) != 0 {
		t.Fatalf("invalid update should fail without overwrite: %v", up)
	}
	rows := up["results"].([]skillUpdateRow)
	if len(rows) != 1 || rows[0].Status != "failed" || !strings.Contains(rows[0].Message, "不一致") {
		t.Fatalf("invalid update row wrong: %+v", rows)
	}
	infoAfter, bodyAfter, e := skills.resolveByID("demo-skill")
	if e != nil || infoAfter.Revision != oldInfo.Revision || !strings.Contains(bodyAfter, "Demo v1") || strings.Contains(bodyAfter, "Evil") {
		t.Fatalf("invalid update overwrote old version: info=%+v body=%q err=%v", infoAfter, bodyAfter, e)
	}
	oldGuide, _ := os.ReadFile(filepath.Join(skills.root, oldInfo.Key, "files", "guide.md"))
	if string(oldGuide) != "guide v1" {
		t.Fatalf("old guide overwritten: %q", oldGuide)
	}
	// 同来源 skill_market_install 远端 SKILL.md 结构无效：下载阶段报错，同样不覆盖旧版。
	manifest = "---\nname: demo-skill\ndescription: 损坏技能\n---\n\n"
	guide = "guide evil"
	if _, e := ecoAction(t, eco, "skill_market_install", `{"market_id":"acme/skills/demo"}`); e == nil || !strings.Contains(e.Error(), "无效") {
		t.Fatalf("invalid market reinstall should fail before install: %v", e)
	}
	if _, body, _ := skills.resolveByID("demo-skill"); !strings.Contains(body, "Demo v1") {
		t.Fatalf("invalid market download overwrote old version: %q", body)
	}
	// 修复为合法 v2：update_all_skills 成功并原子替换。
	manifest = "---\nname: demo-skill\ndescription: 演示技能 v2\n---\n\n# Demo v2\n新版说明。\n"
	guide = "guide v2"
	up = mustEcoAction(t, eco, "update_all_skills", `{}`)
	if up["ok"] != true || up["updated"].(int) != 1 {
		t.Fatalf("valid update failed: %v", up)
	}
	_, bodyV2, e := skills.resolveByID("demo-skill")
	if e != nil || !strings.Contains(bodyV2, "Demo v2") {
		t.Fatalf("v2 not installed: %v %q", e, bodyV2)
	}
}

func TestBatch5SkillMarketSizeLimitAndTimeout(t *testing.T) {
	// 单文件声明超过 512KB：下载阶段拒绝，不安装任何内容。
	srvBig := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/acme/big":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/acme/big/git/trees/main":
			fmt.Fprint(w, `{"tree":[{"path":"SKILL.md","type":"blob","size":80},{"path":"huge.md","type":"blob","size":600000}]}`)
		case "/raw/acme/big/main/SKILL.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "---\nname: big-skill\ndescription: 大文件测试\n---\n\n说明。\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvBig.Close()
	dir := t.TempDir()
	skills := &skillInstallStore{root: filepath.Join(dir, "skills"), httpClient: srvBig.Client(), githubAPIBase: srvBig.URL, githubRawBase: srvBig.URL + "/raw", getenv: func(string) string { return "" }}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")}, skills)
	if _, e := ecoAction(t, eco, "skill_market_install", `{"market_id":"acme/big/SKILL.md"}`); e == nil || !strings.Contains(e.Error(), "512KB") {
		t.Fatalf("oversized declared file should be rejected: %v", e)
	}
	if rows, _ := skills.list(); len(rows) != 0 {
		t.Fatalf("oversized package installed unexpectedly: %+v", rows)
	}

	// 实际响应体超过 512KB（即使目录树声明很小）：读取上限拦截并拒绝下载。
	srvBody := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/acme/body":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/acme/body/git/trees/main":
			fmt.Fprint(w, `{"tree":[{"path":"SKILL.md","type":"blob","size":80},{"path":"huge.md","type":"blob","size":100}]}`)
		case "/raw/acme/body/main/SKILL.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "---\nname: body-skill\ndescription: 响应体超限\n---\n\n说明。\n")
		case "/raw/acme/body/main/huge.md":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("A", 600*1024)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvBody.Close()
	skills2 := &skillInstallStore{root: filepath.Join(t.TempDir(), "skills"), httpClient: srvBody.Client(), githubAPIBase: srvBody.URL, githubRawBase: srvBody.URL + "/raw", getenv: func(string) string { return "" }}
	eco2 := newEcosystemService(t.TempDir(), &expertStore{path: filepath.Join(t.TempDir(), "e.json")},
		&connectorStore{path: filepath.Join(t.TempDir(), "c.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(t.TempDir(), "k.json")}, skills2)
	if _, e := ecoAction(t, eco2, "skill_market_install", `{"market_id":"acme/body/SKILL.md"}`); e == nil || !strings.Contains(e.Error(), "大小上限") && !strings.Contains(e.Error(), "512KB") {
		t.Fatalf("oversized HTTP body should be rejected: %v", e)
	}

	// 文件数量 / 总大小上限：目录树声明 65 个允许文件或 9MB 总和，下载前拒绝。
	srvMany := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/acme/many":
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/acme/many/git/trees/main":
			items := []string{`{"path":"SKILL.md","type":"blob","size":80}`}
			for i := 0; i < 65; i++ {
				items = append(items, fmt.Sprintf(`{"path":"f%02d.md","type":"blob","size":10}`, i))
			}
			fmt.Fprintf(w, `{"tree":[%s]}`, strings.Join(items, ","))
		case "/raw/acme/many/main/SKILL.md":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "---\nname: many-skill\ndescription: 文件数超限\n---\n\n说明。\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvMany.Close()
	skills3 := &skillInstallStore{root: filepath.Join(t.TempDir(), "skills"), httpClient: srvMany.Client(), githubAPIBase: srvMany.URL, githubRawBase: srvMany.URL + "/raw", getenv: func(string) string { return "" }}
	eco3 := newEcosystemService(t.TempDir(), &expertStore{path: filepath.Join(t.TempDir(), "e.json")},
		&connectorStore{path: filepath.Join(t.TempDir(), "c.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(t.TempDir(), "k.json")}, skills3)
	if _, e := ecoAction(t, eco3, "skill_market_install", `{"market_id":"acme/many/SKILL.md"}`); e == nil || !strings.Contains(e.Error(), "64") {
		t.Fatalf("too many files should be rejected: %v", e)
	}

	// 超时：mock 服务挂起，YANBAN_SKILL_MARKET_TIMEOUT_MS=150 必须在约 150ms 内取消并报错。
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srvSlow.Close()
	skills4 := &skillInstallStore{root: filepath.Join(t.TempDir(), "skills"), githubAPIBase: srvSlow.URL, githubRawBase: srvSlow.URL + "/raw",
		getenv: func(k string) string {
			if k == "YANBAN_SKILL_MARKET_TIMEOUT_MS" {
				return "150"
			}
			return ""
		}}
	eco4 := newEcosystemService(t.TempDir(), &expertStore{path: filepath.Join(t.TempDir(), "e.json")},
		&connectorStore{path: filepath.Join(t.TempDir(), "c.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(t.TempDir(), "k.json")}, skills4)
	start := time.Now()
	_, e := ecoAction(t, eco4, "skill_market_install", `{"market_id":"acme/slow/skill"}`)
	elapsed := time.Since(start)
	if e == nil || !strings.Contains(e.Error(), "超时") && !strings.Contains(e.Error(), "取消") {
		t.Fatalf("hanging market source should time out truthfully: %v", e)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("market timeout not enforced promptly: %v", elapsed)
	}
	t.Logf("market_timeout_elapsed_ms=%d", elapsed.Milliseconds())
}