package main

// orchestration 调度/执行层 Go 重写测试：假执行器真跑调度循环、
// CLI 参数拼装与真脚本执行、parse_model_writes、专家选择、IPC 面。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func orchTestStrPtr(s string) *string { return &s }

func orchTestWaitRun(t *testing.T, sup *orchSupervisor, id uint64) orchRun {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err := sup.getRun(id)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != "running" {
			return run
		}
		time.Sleep(20 * time.Millisecond)
	}
	run, _ := sup.getRun(id)
	t.Fatalf("编排运行 %d 超时未结束：state=%s tasks=%+v", id, run.State, run.Tasks)
	return run
}

func orchTestPlanner(tasks []orchPlannedTask) orchPlanner {
	return func(_ context.Context, _ string, _ []orchDispatchTarget) (orchPlannedRun, error) {
		return orchPlannedRun{
			Tasks:   tasks,
			Planner: orchPlannerInfo{ChannelID: "magpie:test", Model: "deepseek-test", Provider: "magpie"},
		}, nil
	}
}

func orchTestModelTarget() orchDispatchTarget {
	return orchDispatchTarget{
		ID: "model:magpie:test:deepseek-test", Kind: "model", Name: "内置智能体",
		Available: true, Status: "available",
		ChannelID: orchTestStrPtr("magpie:test"), Model: orchTestStrPtr("deepseek-test"),
	}
}

func TestRustgoOrchCLIArgs(t *testing.T) {
	assignee := orchAssignee{
		Kind: "codex", Model: orchTestStrPtr("gpt-x"),
		ProviderOverride: orchTestStrPtr("magpie"), ReasoningEffort: orchTestStrPtr("high"),
	}
	args, stdin, err := orchCLIArgs("codex", assignee, "/wt", "PROMPT", "full_access")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "-C", "/wt",
		"-m", "gpt-x", "-c", `model_provider="magpie"`, "-c", `model_reasoning_effort="high"`,
		"--dangerously-bypass-approvals-and-sandbox", "-"}
	if strings.Join(args, " ") != strings.Join(want, " ") || stdin != "PROMPT" {
		t.Fatalf("codex full 参数不对：%v stdin=%q", args, stdin)
	}
	args, _, _ = orchCLIArgs("codex", orchAssignee{Kind: "codex"}, "/wt", "P", "supervised")
	if got := strings.Join(args, " "); !strings.Contains(got, "--sandbox workspace-write") || strings.Contains(got, "dangerously") {
		t.Fatalf("codex supervised 参数不对：%s", got)
	}
	args, stdin, _ = orchCLIArgs("opencode", orchAssignee{Kind: "opencode", Model: orchTestStrPtr("m1")}, "/wt", "PROMPT", "full_access")
	if got := strings.Join(args, " "); got != "run --dir /wt --format json --model m1 --auto PROMPT" || stdin != "" {
		t.Fatalf("opencode 参数不对：%s stdin=%q", got, stdin)
	}
	args, stdin, _ = orchCLIArgs("claude", orchAssignee{Kind: "claude"}, "/wt", "PROMPT", "supervised")
	if got := strings.Join(args, " "); got != "-p --output-format text --permission-mode acceptEdits" || stdin != "PROMPT" {
		t.Fatalf("claude 参数不对：%s stdin=%q", got, stdin)
	}
	args, _, _ = orchCLIArgs("claude", orchAssignee{Kind: "claude"}, "/wt", "P", "full_access")
	if got := strings.Join(args, " "); !strings.Contains(got, "--dangerously-skip-permissions") {
		t.Fatalf("claude full 参数不对：%s", got)
	}
	args, _, _ = orchCLIArgs("antigravity", orchAssignee{Kind: "antigravity", Model: orchTestStrPtr("g1")}, "/wt", "PROMPT", "full_access")
	if got := strings.Join(args, " "); got != "run --model g1 --prompt PROMPT" {
		t.Fatalf("antigravity 参数不对：%s", got)
	}
	if _, _, err := orchCLIArgs("pi", orchAssignee{}, "/wt", "P", "full_access"); err == nil ||
		!strings.Contains(err.Error(), "暂不支持派发到 CLI 类型 pi") {
		t.Fatalf("未知 CLI 应报错：%v", err)
	}
	env := orchApplyEnv([]string{"A=1", "B=2"}, map[string]string{"B": "3", "C": "vault:secret", " ": "x", "D": "4"})
	joined := strings.Join(env, ",")
	if !strings.Contains(joined, "B=3") || strings.Contains(joined, "vault:") || !strings.Contains(joined, "D=4") {
		t.Fatalf("apply_env 不对：%s", joined)
	}
}

func TestRustgoOrchParseModelWrites(t *testing.T) {
	applied, err := orchParseModelWrites("前言 {\"summary\":\"改好了\",\"files\":[{\"path\":\"a.txt\",\"content\":\"hi\\nthere\"},{\"path\":\"b/c.md\",\"content\":[\"l1\",\"l2\"]}]} 后记")
	if err != nil {
		t.Fatal(err)
	}
	if applied.Summary != "改好了" || len(applied.Files) != 2 ||
		applied.Files[0].Content != "hi\nthere" || applied.Files[1].Content != "l1\nl2" {
		t.Fatalf("数组形态解析不对：%+v", applied)
	}
	applied, err = orchParseModelWrites(`{"files":{"x.txt":"1","a.txt":"2"},"summary":"s"}`)
	if err != nil || len(applied.Files) != 2 || applied.Files[0].Path != "a.txt" {
		t.Fatalf("map 形态解析不对：%+v %v", applied, err)
	}
	for _, bad := range []string{
		"没有 JSON",
		`{"summary":"缺 files"}`,
		`{"files":[{"path":" ","content":"x"}]}`,
		`{"files":{"":"x"}}`,
	} {
		if _, err := orchParseModelWrites(bad); err == nil {
			t.Fatalf("坏输出应报错：%s", bad)
		}
	}
	// 字符串内花括号/转义不截断
	got, ok := orchExtractJSONObject(`xx {"a":"} \" {","b":{"c":1}} yy`)
	if !ok || !strings.HasSuffix(got, `"c":1}}`) {
		t.Fatalf("extract_json_object 不对：%q %v", got, ok)
	}
}

func TestRustgoOrchParseCLIOutputAndHumanize(t *testing.T) {
	codex := strings.Join([]string{
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"第一版"}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"最终答复"}}`,
		`{"type":"turn.completed"}`,
	}, "\n")
	if parsed := orchParseCLIOutput("codex", codex); parsed.Text != "最终答复" || parsed.Error != nil {
		t.Fatalf("codex 解析不对：%+v", parsed)
	}
	failed := orchParseCLIOutput("codex", `{"type":"turn.failed","error":{"message":"额度不足"}}`)
	if failed.Error == nil || *failed.Error != "额度不足" {
		t.Fatalf("codex 错误解析不对：%+v", failed)
	}
	opencode := "{\"text\":\"片段\"}\n{\"part\":{\"text\":\"拼接\"}}\n"
	if parsed := orchParseCLIOutput("opencode", opencode); parsed.Text != "片段拼接" {
		t.Fatalf("opencode 解析不对：%+v", parsed)
	}
	if parsed := orchParseCLIOutput("claude", "  纯文本答复 \n"); parsed.Text != "纯文本答复" {
		t.Fatalf("claude 解析不对：%+v", parsed)
	}
	if got := orchHumanizeLogLine("stdout", `{"type":"item.completed","item":{"type":"command_execution","command":"go test","exit_code":0}}`); got != "[command] go test (exit 0)" {
		t.Fatalf("humanize command 不对：%q", got)
	}
	if got := orchHumanizeLogLine("stdout", `{"type":"turn.started"}`); got != "[status] 模型回合开始" {
		t.Fatalf("humanize turn 不对：%q", got)
	}
	if got := orchHumanizeLogLine("stderr", "plain line"); got != "plain line" {
		t.Fatalf("humanize plain 不对：%q", got)
	}
}

func TestRustgoOrchSelectExpert(t *testing.T) {
	candidates := []orchExpertCandidate{
		{ID: "eng", Name: "后端工程师", Description: "接口与数据", Tags: []string{"api"}, Department: "engineering", Source: "agency-agents-zh", Version: "1.0.0"},
		{ID: "qa", Name: "测试工程师", Description: "自动化测试与回归测试", Tags: []string{"qa"}, Department: "testing", Source: "agency-agents-zh", Version: "1.0.0"},
		{ID: "hydro", Name: "水文地球化学专家", Description: "地下水氟分析", Department: "地球化学", Source: "builtin", Version: "1.0.0"},
	}
	task := orchNewTask(orchPlannedTask{
		ID: "t1", Title: "写自动化测试用例", Instruction: "补单元测试与回归测试", Acceptance: "全部通过",
	}, orchAssignee{Name: "模型"})
	expert, source, ok := orchSelectExpert("目标", &task, candidates)
	if !ok || expert.ID != "qa" || source != "agency-agents-zh" {
		t.Fatalf("测试任务应选 qa：%+v %s %v", expert, source, ok)
	}
	// hint 点名专家 +80
	task2 := orchNewTask(orchPlannedTask{
		ID: "t2", Title: "分析数据", Instruction: "处理样品", ExpertHint: "水文地球化学专家",
	}, orchAssignee{Name: "模型"})
	expert, _, ok = orchSelectExpert("目标", &task2, candidates)
	if !ok || expert.ID != "hydro" {
		t.Fatalf("hint 点名应选 hydro：%+v", expert)
	}
	// 零分兜底：推断部门第一个
	task3 := orchNewTask(orchPlannedTask{ID: "t3", Title: "zzz", Instruction: "qqq"}, orchAssignee{Name: "x"})
	expert, _, ok = orchSelectExpert("目标", &task3, candidates)
	if !ok || expert.Department != "engineering" {
		t.Fatalf("兜底应按 engineering 部门：%+v", expert)
	}
	if _, _, ok := orchSelectExpert("g", &task3, nil); ok {
		t.Fatal("空候选池不应选出专家")
	}
	terms := orchSearchTerms("自动化测试 test-case")
	for _, want := range []string{"自动化测试", "自动", "动化", "化测", "测试", "自动", "test-case"} {
		if !terms[want] {
			t.Fatalf("search_terms 缺 %q：%v", want, terms)
		}
	}
	if orchInferDepartment("写前端页面") != "design" || orchInferDepartment("修复 bug") != "engineering" {
		t.Fatal("infer_department 不对")
	}
}

func TestRustgoOrchSupervisorDAGAndReport(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	tasks := []orchPlannedTask{
		{ID: "t1", Title: "改 a", Instruction: "修改 a.txt", Assignee: "auto"},
		{ID: "t2", Title: "改 b", Instruction: "修改 b.txt", Assignee: "auto"},
		{ID: "t3", Title: "汇总", Instruction: "核对结果", Dependencies: []string{"t1", "t2"}, Assignee: "auto"},
	}
	sup := newOrchSupervisor(dataDir, orchTestPlanner(tasks), nil, nil)
	var mu sync.Mutex
	var events []string
	sup.executor = func(_ context.Context, spec orchTaskSpec) (orchTaskOutcome, error) {
		mu.Lock()
		events = append(events, "start:"+spec.Task.ID)
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		events = append(events, "done:"+spec.Task.ID)
		mu.Unlock()
		return orchTaskOutcome{
			Output: "完成 " + spec.Task.ID, ChangedFiles: []string{spec.Task.ID + ".txt"},
			DiffSummary: spec.Task.ID + ".txt: 3 字节",
		}, nil
	}
	var progress []orchProgressEvent
	var pmu sync.Mutex
	sup.onEvent = func(ev orchProgressEvent) {
		pmu.Lock()
		progress = append(progress, ev)
		pmu.Unlock()
	}
	run, err := sup.createRun(context.Background(), "改两个文件", project,
		[]orchDispatchTarget{orchTestModelTarget()}, "full_access")
	if err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup, run.ID)
	if final.State != "done" || final.Summary == nil {
		t.Fatalf("运行应完成：%+v", final)
	}
	if final.Summary.Succeeded != 3 || final.Summary.Failed != 0 || final.Summary.Blocked != 0 {
		t.Fatalf("汇总计数不对：%+v", final.Summary)
	}
	for _, want := range []string{"编排汇总：改两个文件", "状态：完成（成功 3 / 失败 0 / 阻塞 0）",
		"总控：magpie:test / deepseek-test", "合并文件汇总：t1.txt, t2.txt, t3.txt",
		"目标不是 git 仓库，各子任务产物保留在独立子目录"} {
		if !strings.Contains(final.Summary.Report, want) {
			t.Fatalf("报告缺 %q：\n%s", want, final.Summary.Report)
		}
	}
	// t3 必须等 t1/t2 都 done 后才 start；t1/t2 并发（都 start 后才 done 亦可，不强断言）
	mu.Lock()
	joined := strings.Join(events, ",")
	mu.Unlock()
	idxT3Start := strings.Index(joined, "start:t3")
	if idxT3Start < strings.Index(joined, "done:t1") || idxT3Start < strings.Index(joined, "done:t2") {
		t.Fatalf("依赖顺序不对：%s", joined)
	}
	// checkpoint 落盘 + list/task_output
	if _, err := os.Stat(filepath.Join(dataDir, fmt.Sprintf("run-%08d", run.ID), "checkpoint.json")); err != nil {
		t.Fatalf("checkpoint 未落盘：%v", err)
	}
	items := sup.listRuns()
	if len(items) != 1 || items[0].Succeeded != 3 || items[0].Total != 3 {
		t.Fatalf("list_runs 不对：%+v", items)
	}
	out, err := sup.taskOutput(run.ID, "t3")
	if err != nil || !out.Settled || out.TerminalAlive || out.Output != "完成 t3" {
		t.Fatalf("task_output 不对：%+v %v", out, err)
	}
	// 终态先于收尾进度事件落库，emit 还需同步写 checkpoint；留出等待窗口避免全量测试高 IO 下抢跑
	deadline := time.Now().Add(2 * time.Second)
	for {
		pmu.Lock()
		n := len(progress)
		last := ""
		if n > 0 {
			last = progress[n-1].Message
		}
		pmu.Unlock()
		if last == "编排运行已完成" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	pmu.Lock()
	defer pmu.Unlock()
	if len(progress) == 0 || progress[len(progress)-1].Message != "编排运行已完成" {
		t.Fatalf("进度事件不对：%+v", progress)
	}
	// 专家已指派（候选池非空兜底）
	if final.Tasks[0].ExpertName == nil {
		t.Fatal("子任务应有负责专家")
	}
}

func TestRustgoOrchSupervisorFailureRetryReassign(t *testing.T) {
	project := t.TempDir()
	dataDir := t.TempDir()
	tasks := []orchPlannedTask{
		{ID: "t1", Title: "先行", Instruction: "做事", Assignee: "auto"},
		{ID: "t2", Title: "后续", Instruction: "接着做", Dependencies: []string{"t1"}, Assignee: "auto"},
		{ID: "t3", Title: "独立", Instruction: "独立做", Assignee: "auto"},
	}
	sup := newOrchSupervisor(dataDir, orchTestPlanner(tasks), nil, nil)
	failT1 := true
	var mu sync.Mutex
	sup.executor = func(_ context.Context, spec orchTaskSpec) (orchTaskOutcome, error) {
		mu.Lock()
		fail := failT1 && spec.Task.ID == "t1"
		mu.Unlock()
		if fail {
			return orchTaskOutcome{}, errors.New("上游 500 token=abcdefghijklmnopqrstuvwxyz0123456789")
		}
		return orchTaskOutcome{Output: "ok " + spec.Task.ID, ChangedFiles: []string{}}, nil
	}
	run, err := sup.createRun(context.Background(), "目标", project,
		[]orchDispatchTarget{orchTestModelTarget()}, "full_access")
	if err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup, run.ID)
	if final.State != "failed" || final.Summary == nil || final.Summary.Failed != 1 || final.Summary.Blocked != 1 {
		t.Fatalf("失败分支汇总不对：state=%s summary=%+v", final.State, final.Summary)
	}
	byID := map[string]orchTask{}
	for _, task := range final.Tasks {
		byID[task.ID] = task
	}
	if byID["t2"].Status != orchTaskBlocked || !strings.Contains(byID["t2"].DeliveryHold, "依赖子任务未成功") {
		t.Fatalf("t2 应阻塞并显形：%+v", byID["t2"])
	}
	if byID["t3"].Status != orchTaskDone {
		t.Fatalf("独立分支不应被拖停：%+v", byID["t3"])
	}
	if byID["t1"].Error == nil || strings.Contains(*byID["t1"].Error, "abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("错误应脱敏长 token：%v", byID["t1"].Error)
	}
	// 非失败任务重试被拒
	if _, err := sup.retryTask(run.ID, "t3"); err == nil {
		t.Fatal("完成任务不应可重试")
	}
	// 改派不可用目标被拒
	if _, err := sup.reassignTask(run.ID, "t1", orchDispatchTarget{Name: "x", Available: false, Detail: "未安装"}); err == nil {
		t.Fatal("改派不可用目标应报错")
	}
	// 修好后重试 t1 → t2 解阻塞并完成
	mu.Lock()
	failT1 = false
	mu.Unlock()
	if _, err := sup.retryTask(run.ID, "t1"); err != nil {
		t.Fatal(err)
	}
	final = orchTestWaitRun(t, sup, run.ID)
	if final.State != "done" || final.Summary.Succeeded != 3 {
		t.Fatalf("重试后应全部完成：state=%s summary=%+v", final.State, final.Summary)
	}
	for _, task := range final.Tasks {
		if task.ID == "t1" && task.Attempts != 2 {
			t.Fatalf("t1 attempts 应为 2：%d", task.Attempts)
		}
	}
}

func TestRustgoOrchMissingDependencyBlocks(t *testing.T) {
	dataDir := t.TempDir()
	sup := newOrchSupervisor(dataDir, orchTestPlanner(nil), nil, nil)
	now := orchNowMs()
	settled := orchNewTask(orchPlannedTask{ID: "a", Title: "a", Instruction: "do"},
		orchAssignee{TargetID: "model", Kind: "model", Name: "model", Available: true})
	settled.Status = orchTaskDone
	settled.Output = "saved worker output"
	settled.Logs = append(settled.Logs, orchTaskLogEntry{AtMs: 1, Attempt: 1, Stream: "stdout", Text: "line"})
	stranded := orchNewTask(orchPlannedTask{ID: "b", Title: "b", Instruction: "do", Dependencies: []string{"ghost"}},
		orchAssignee{TargetID: "model", Kind: "model", Name: "model", Available: true})
	sup.mu.Lock()
	sup.runs[7] = &orchRun{
		ID: 7, Goal: "g", ProjectDir: dataDir, State: "running",
		CreatedAtMs: now, StartedAtMs: &now, PermissionMode: "full_access",
		Tasks: []orchTask{settled, stranded}, RunDir: dataDir,
	}
	sup.mu.Unlock()
	sup.supervise(7)
	after, err := sup.getRun(7)
	if err != nil {
		t.Fatal(err)
	}
	var blocked orchTask
	for _, task := range after.Tasks {
		if task.ID == "b" {
			blocked = task
		}
	}
	if blocked.Status != orchTaskBlocked || !strings.Contains(blocked.DeliveryHold, "ghost") {
		t.Fatalf("缺失依赖应阻塞显形：%+v", blocked)
	}
	if after.State == "running" {
		t.Fatal("运行必须 finalize 不能滞留")
	}
	out, err := sup.taskOutput(7, "a")
	if err != nil || !out.Settled || out.TerminalAlive || out.Output != "saved worker output" || len(out.Logs) != 1 {
		t.Fatalf("已结算输出应可读：%+v %v", out, err)
	}
}

func TestRustgoOrchModelAgentWritesFiles(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	tasks := []orchPlannedTask{
		{ID: "t1", Title: "创建文件", Instruction: "创建 hello.txt 文件并写入问候", Assignee: "auto"},
	}
	var gateCalls int
	sup := newOrchSupervisor(dataDir, orchTestPlanner(tasks),
		func(_ context.Context, req orchModelAgentRequest) (string, error) {
			if req.ChannelID != "magpie:test" || !strings.Contains(req.Prompt, "创建 hello.txt") {
				return "", fmt.Errorf("model 请求不对：%+v", req)
			}
			return `{"files":[{"path":"hello.txt","content":"你好"}],"summary":"已创建问候文件"}`, nil
		},
		func(_ context.Context, _, _ string, _ int, _ string) error { gateCalls++; return nil })
	run, err := sup.createRun(context.Background(), "创建问候文件", project,
		[]orchDispatchTarget{orchTestModelTarget()}, "full_access")
	if err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup, run.ID)
	if final.State != "done" {
		t.Fatalf("model agent 运行应完成：%+v", final.Tasks)
	}
	task := final.Tasks[0]
	if task.WorktreePath == nil {
		t.Fatal("应有独立工作目录")
	}
	data, err := os.ReadFile(filepath.Join(*task.WorktreePath, "hello.txt"))
	if err != nil || string(data) != "你好" {
		t.Fatalf("文件未真落盘：%q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(project, "hello.txt")); !os.IsNotExist(err) {
		t.Fatal("不应污染原项目目录")
	}
	if !strings.Contains(task.Output, "已创建问候文件") || gateCalls != 1 {
		t.Fatalf("输出/权限门不对：%q gate=%d", task.Output, gateCalls)
	}
	found := false
	for _, f := range task.ChangedFiles {
		if f == "hello.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("改动文件应含 hello.txt：%v", task.ChangedFiles)
	}
}

func TestRustgoOrchModelAgentGateAndPathGuards(t *testing.T) {
	project := t.TempDir()
	tasks := []orchPlannedTask{{ID: "t1", Title: "创建文件", Instruction: "创建 x.txt 文件", Assignee: "auto"}}
	sup := newOrchSupervisor(t.TempDir(), orchTestPlanner(tasks),
		func(_ context.Context, _ orchModelAgentRequest) (string, error) {
			return `{"files":[{"path":"../evil.txt","content":"x"}],"summary":"s"}`, nil
		}, nil)
	run, err := sup.createRun(context.Background(), "目标", project,
		[]orchDispatchTarget{orchTestModelTarget()}, "full_access")
	if err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup, run.ID)
	if final.State != "failed" || final.Tasks[0].Error == nil ||
		!strings.Contains(*final.Tasks[0].Error, "非法文件路径") {
		t.Fatalf("路径穿越应被拒：%+v", final.Tasks[0])
	}
	// 要求写文件却返回空 files → 失败
	sup2 := newOrchSupervisor(t.TempDir(), orchTestPlanner(tasks),
		func(_ context.Context, _ orchModelAgentRequest) (string, error) {
			return `{"files":[],"summary":"没写"}`, nil
		}, nil)
	run2, err := sup2.createRun(context.Background(), "目标", project,
		[]orchDispatchTarget{orchTestModelTarget()}, "full_access")
	if err != nil {
		t.Fatal(err)
	}
	final2 := orchTestWaitRun(t, sup2, run2.ID)
	if final2.State != "failed" || final2.Tasks[0].Error == nil ||
		!strings.Contains(*final2.Tasks[0].Error, "没有返回任何文件修改") {
		t.Fatalf("空 files 应失败：%+v", final2.Tasks[0])
	}
}

func TestRustgoOrchCLIAgentRealScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("假 CLI 脚本用 sh，Windows 真机另验")
	}
	project := t.TempDir()
	script := filepath.Join(t.TempDir(), "fake-claude")
	body := "#!/bin/sh\ncat > /dev/null\necho 'CLI 真答复'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	target := orchDispatchTarget{
		ID: "claude", Kind: "claude", Name: "Claude Code", Available: true,
		Status: "available", Executable: &script,
	}
	tasks := []orchPlannedTask{{ID: "t1", Title: "核对", Instruction: "核对状态", Assignee: "claude"}}
	sup := newOrchSupervisor(t.TempDir(), orchTestPlanner(tasks), nil, nil)
	run, err := sup.createRun(context.Background(), "核对", project,
		[]orchDispatchTarget{target}, "supervised")
	if err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup, run.ID)
	if final.State != "done" || final.Tasks[0].Output != "CLI 真答复" {
		t.Fatalf("CLI 真执行不对：state=%s task=%+v", final.State, final.Tasks[0])
	}
	logText := ""
	for _, entry := range final.Tasks[0].Logs {
		logText += entry.Text + "\n"
	}
	if !strings.Contains(logText, "已启动进程 PID") || !strings.Contains(logText, "CLI 真答复") {
		t.Fatalf("CLI 日志不全：%s", logText)
	}
	// 退出码非零 → 失败并带首行详情
	failScript := filepath.Join(t.TempDir(), "fake-fail")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho '坏了' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	target.Executable = &failScript
	sup2 := newOrchSupervisor(t.TempDir(), orchTestPlanner(tasks), nil, nil)
	run2, err := sup2.createRun(context.Background(), "核对", project,
		[]orchDispatchTarget{target}, "supervised")
	if err != nil {
		t.Fatal(err)
	}
	final2 := orchTestWaitRun(t, sup2, run2.ID)
	if final2.State != "failed" || final2.Tasks[0].Error == nil ||
		!strings.Contains(*final2.Tasks[0].Error, "CLI 退出码 3") {
		t.Fatalf("CLI 失败应显形：%+v", final2.Tasks[0])
	}
}

func TestRustgoOrchKillAndResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("kill 真进程用 sleep，Windows 真机另验 taskkill")
	}
	sup := newOrchSupervisor(t.TempDir(), orchTestPlanner(nil), nil, nil)
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	pid := uint32(cmd.Process.Pid)
	handle := "run9:t1:1"
	task := orchNewTask(orchPlannedTask{ID: "t1", Title: "长任务", Instruction: "跑"},
		orchAssignee{TargetID: "claude", Kind: "claude", Name: "Claude", Available: true})
	task.Status = orchTaskRunning
	task.PID = &pid
	task.Handle = &handle
	now := orchNowMs()
	sup.mu.Lock()
	sup.runs[9] = &orchRun{ID: 9, Goal: "g", State: "running", CreatedAtMs: now,
		Tasks: []orchTask{task}, RunDir: sup.dataDir}
	sup.processes[handle] = orchAgentProcess{PID: pid, TaskKey: "9:t1"}
	sup.mu.Unlock()
	if err := sup.killTask(9, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("进程应已被终止")
	}
	if err := sup.killTask(9, "nope"); err == nil {
		t.Fatal("不存在子任务 kill 应报错")
	}
	// 断点恢复：checkpoint 里 running 任务回 pending，resume 后真跑完
	dataDir := t.TempDir()
	interrupted := orchNewTask(orchPlannedTask{ID: "t1", Title: "续跑", Instruction: "做完", Assignee: "auto"},
		orchAssigneeFromTarget(orchTestModelTarget()))
	interrupted.Status = orchTaskRunning
	interrupted.Attempts = 1
	run := &orchRun{ID: 3, Goal: "续跑目标", ProjectDir: dataDir, State: "running",
		CreatedAtMs: now, StartedAtMs: &now, PermissionMode: "full_access",
		Tasks: []orchTask{interrupted}, RunDir: filepath.Join(dataDir, "run-00000003")}
	if err := orchPersistCheckpoint(dataDir, run); err != nil {
		t.Fatal(err)
	}
	sup2 := newOrchSupervisor(dataDir, orchTestPlanner(nil), nil, nil)
	restored, err := sup2.getRun(3)
	if err != nil || restored.Tasks[0].Status != orchTaskPending {
		t.Fatalf("恢复后任务应回 pending：%+v %v", restored.Tasks, err)
	}
	sup2.executor = func(_ context.Context, spec orchTaskSpec) (orchTaskOutcome, error) {
		return orchTaskOutcome{Output: "续跑完成", ChangedFiles: []string{}}, nil
	}
	if _, err := sup2.resumeRun(3); err != nil {
		t.Fatal(err)
	}
	final := orchTestWaitRun(t, sup2, 3)
	if final.State != "done" || final.Tasks[0].Output != "续跑完成" || final.Tasks[0].Attempts != 2 {
		t.Fatalf("续跑不对：%+v", final.Tasks[0])
	}
}

func TestRustgoOrchIPCActionSurface(t *testing.T) {
	dir := t.TempDir()
	eco := &ecosystemService{
		path:    filepath.Join(dir, "ecosystem-state.json"),
		experts: &expertStore{path: filepath.Join(dir, "experts-state.json")},
	}
	// 未接模型通道：agents 如实为空、list 为空、create 明确报错不假装
	v, handled, err := eco.actionOrchestration("orchestration_agents", json.RawMessage(`{}`))
	if !handled || err != nil {
		t.Fatalf("agents 应处理：%v %v", handled, err)
	}
	agents := v.(map[string]any)
	if targets, _ := agents["targets"].([]orchDispatchTarget); len(targets) != 0 {
		t.Fatalf("无通道时 targets 应为空：%v", targets)
	}
	v, handled, err = eco.actionOrchestration("orchestration_run_list", nil)
	if !handled || err != nil || len(v.([]orchRunListItem)) != 0 {
		t.Fatalf("run_list 不对：%v %v %v", v, handled, err)
	}
	if _, _, err := eco.actionOrchestration("orchestration_run_get", json.RawMessage(`{"runId":42}`)); err == nil ||
		!strings.Contains(err.Error(), "找不到编排运行 42") {
		t.Fatalf("camelCase runId 应兼容：%v", err)
	}
	project := t.TempDir()
	raw, _ := json.Marshal(map[string]any{"goal": "做事", "projectDir": project})
	if _, _, err := eco.actionOrchestration("orchestration_run_create", raw); err == nil {
		t.Fatal("无模型通道 create 应明确报错")
	}
	if _, handled, _ := eco.actionOrchestration("orchestration_nope", nil); handled {
		t.Fatal("未知 orchestration action 不应 handled")
	}
	// HTTP 面
	handler := eco.orchMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
	}))
	req := httptest.NewRequest("POST", "/migration/orchestration",
		strings.NewReader(`{"action":"orchestration_run_list"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("HTTP run_list 不对：%d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/migration/orchestration",
		strings.NewReader(`{"action":"orchestration_run_get","run_id":5}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "找不到编排运行 5") {
		t.Fatalf("HTTP run_get 错误面不对：%d %s", rec.Code, rec.Body.String())
	}
	// 权限分类：读类放行、写类受门
	if !permissionActionReadOnly("orchestration_run_list") || permissionActionReadOnly("orchestration_run_create") {
		t.Fatal("orchestration 权限分类不对")
	}
	if orchPermissionModeKey(permAllowAll) != "full_access" || orchPermissionModeKey(permAsk) != "supervised" {
		t.Fatal("权限键映射不对")
	}
}
