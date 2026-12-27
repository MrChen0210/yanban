package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------- BATCH14 test helpers ----------------

type batch14CaptureModel struct {
	mu        sync.Mutex
	calls     int
	messages  [][]chatMessage
	replyText string
	err       error
}

func (m *batch14CaptureModel) reply(_ context.Context, msgs []chatMessage) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	copied := append([]chatMessage(nil), msgs...)
	m.messages = append(m.messages, copied)
	if m.err != nil {
		return "", m.err
	}
	if strings.TrimSpace(m.replyText) == "" {
		return "任务执行完成", nil
	}
	return m.replyText, nil
}

func (m *batch14CaptureModel) snapshot() (int, [][]chatMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]chatMessage, len(m.messages))
	for i := range m.messages {
		out[i] = append([]chatMessage(nil), m.messages[i]...)
	}
	return m.calls, out
}

type batch14FakeDownload struct {
	dl  miniTaskDownload
	err error
}

type batch14FakeCloud struct {
	mu            sync.Mutex
	tasks         []miniTaskSummary
	updates       []map[string]any
	downloads     map[string]batch14FakeDownload
	downloadCalls []string
	claimErr      error
}

func batch14DeepCopyMap(in map[string]any) map[string]any {
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func (f *batch14FakeCloud) listTasks(context.Context, string) (miniTaskList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return miniTaskList{Items: append([]miniTaskSummary{}, f.tasks...)}, nil
}

func (f *batch14FakeCloud) claimTasks(context.Context, string, string) (miniTaskList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return miniTaskList{}, f.claimErr
	}
	items := append([]miniTaskSummary{}, f.tasks...)
	f.tasks = nil
	return miniTaskList{Items: items}, nil
}

func (f *batch14FakeCloud) updateTask(_ context.Context, _ string, payload map[string]any) (miniTaskSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := batch14DeepCopyMap(payload)
	f.updates = append(f.updates, copied)
	taskID, _ := copied["task_id"].(string)
	status, _ := copied["status"].(string)
	result, _ := copied["result"].(string)
	out := miniTaskSummary{ID: taskID, Status: status, Result: result}
	if ad, ok := copied["adopted"].(map[string]any); ok {
		out.Adopted = ad
	}
	if evs, ok := copied["events"].([]any); ok {
		for _, raw := range evs {
			if m, ok := raw.(map[string]any); ok {
				ev := miniTaskEvent{}
				ev.Type, _ = m["type"].(string)
				if n, ok := m["at_ms"].(float64); ok {
					ev.AtMS = int64(n)
				}
				ev.Detail, _ = m["detail"].(string)
				out.Events = append(out.Events, ev)
			}
		}
	}
	return out, nil
}

func (f *batch14FakeCloud) downloadTaskFile(_ context.Context, _ string, _ string, fileID string) (miniTaskDownload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloadCalls = append(f.downloadCalls, fileID)
	d, ok := f.downloads[fileID]
	if !ok {
		return miniTaskDownload{}, &miniCloudError{Code: "MTASK_FILE_NOT_FOUND", Message: "文件不属于该任务或不存在"}
	}
	if d.err != nil {
		return miniTaskDownload{}, d.err
	}
	return d.dl, nil
}

func batch14DownloadFixture(fileID, name string, data []byte) miniTaskDownload {
	sum := sha256.Sum256(data)
	return miniTaskDownload{
		FileID: fileID, Name: name, SizeBytes: int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]), DataBase64: base64.StdEncoding.EncodeToString(data),
	}
}

func batch14WAVBytes() []byte {
	dataLen := 16
	buf := make([]byte, 0, 44+dataLen)
	buf = append(buf, []byte("RIFF")...)
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint32(36+dataLen))
	buf = append(buf, []byte("WAVEfmt ")...)
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint32(16))
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint32(32000))
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint16(2))
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint16(16))
	buf = append(buf, []byte("data")...)
	_ = binary.Write(&bytesBuffer{&buf}, binary.LittleEndian, uint32(dataLen))
	buf = append(buf, make([]byte, dataLen)...)
	return buf
}

type bytesBuffer struct{ b *[]byte }

func (w *bytesBuffer) Write(p []byte) (int, error) {
	*w.b = append(*w.b, p...)
	return len(p), nil
}

type batch14VoiceRunner struct {
	mu     sync.Mutex
	text   string
	called bool
	err    error
}

func (r *batch14VoiceRunner) Speak(context.Context, string, string, string) error {
	return errors.New("speak not used")
}
func (r *batch14VoiceRunner) Sing(context.Context, string, string, string, int) error {
	return errors.New("sing not used")
}
func (r *batch14VoiceRunner) Transcribe(_ context.Context, _ string, _ string, outTextPath string) error {
	r.mu.Lock()
	r.called = true
	text, err := r.text, r.err
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(outTextPath, []byte(text), 0600)
}

type batch14Env struct {
	dir            string
	eco            *ecosystemService
	cs             *connectorStore
	chat           *chatStore
	schedule       *scheduleStore
	executor       *miniTaskExecutor
	selectedID     string
	unselectedID   string
	selectedHits   *int64
	unselectedHits *int64
	srv            *httptest.Server
	modelCapture   *batch14CaptureModel
	defaultCapture *batch14CaptureModel
}

func batch14NewEnv(t *testing.T) *batch14Env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("YANBAN_SKILLS_PROJECT_DIR", filepath.Join(dir, "skills", "project"))
	t.Setenv("YANBAN_SKILLS_CUSTOM_DIR", filepath.Join(dir, "skills", "custom"))
	t.Setenv("YANBAN_SKILLS_USER_DIR", filepath.Join(dir, "skills", "user"))
	cs := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }}
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		cs,
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "installed-skills")})
	if _, _, _, err := eco.fsSkills.create("research-helper", "整理科研数据并给出引用", "# 研究技能\n先核对数据单位，再整理结论。", "custom", false); err != nil {
		t.Fatalf("create fs skill: %v", err)
	}
	var selectedHits, unselectedHits int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case strings.HasPrefix(r.URL.Path, "/selected/"):
			atomic.AddInt64(&selectedHits, 1)
			if auth != "Bearer selected-secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		case strings.HasPrefix(r.URL.Path, "/unselected/"):
			atomic.AddInt64(&unselectedHits, 1)
			if auth != "Bearer unselected-secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "path": r.URL.Path, "method": r.Method})
	}))
	t.Cleanup(srv.Close)
	cs.httpClient = srv.Client()
	sel := mustEcoAction(t, eco, "connector_create", mustJSONString(map[string]any{
		"name": "报告 API", "url": srv.URL + "/selected", "api_key": "selected-secret",
	}))
	unsel := mustEcoAction(t, eco, "connector_create", mustJSONString(map[string]any{
		"name": "未选 API", "url": srv.URL + "/unselected", "api_key": "unselected-secret",
	}))
	cs.httpClient = srv.Client()

	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	capture := &batch14CaptureModel{replyText: "任务完成回复"}
	defaultCapture := &batch14CaptureModel{replyText: "默认模型回复"}
	chat.models["task-model-a"] = capture
	chat.models["compatible"] = defaultCapture
	schedule := &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json")}
	exec := &miniTaskExecutor{
		workspaceRoot: filepath.Join(dir, "mini-task-workspace"),
		chat:          chat, eco: eco, schedule: schedule, voice: nil,
	}
	return &batch14Env{
		dir: dir, eco: eco, cs: cs, chat: chat, schedule: schedule, executor: exec,
		selectedID: sel["connector_id"].(string), unselectedID: unsel["connector_id"].(string),
		selectedHits: &selectedHits, unselectedHits: &unselectedHits, srv: srv,
		modelCapture: capture, defaultCapture: defaultCapture,
	}
}

func batch14CallConnector(eco *ecosystemService, payload map[string]any) (map[string]any, error) {
	raw, _ := json.Marshal(payload)
	v, _, err := eco.action("tester", "call_connector_tool", raw)
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	return m, nil
}

func batch14LastUpdate(t *testing.T, f *batch14FakeCloud, status string) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.updates) - 1; i >= 0; i-- {
		if s, _ := f.updates[i]["status"].(string); s == status {
			return f.updates[i]
		}
	}
	t.Fatalf("no update with status %s; updates=%+v", status, f.updates)
	return nil
}

func batch14Adopted(t *testing.T, update map[string]any) map[string]any {
	t.Helper()
	ad, ok := update["adopted"].(map[string]any)
	if !ok || ad == nil {
		t.Fatalf("update missing adopted: %+v", update)
	}
	return ad
}

func batch14ListOfMaps(v any) []map[string]any {
	switch t := v.(type) {
	case []map[string]any:
		return t
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, x := range t {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func batch14AllModelText(msgs []chatMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// ---------------- Test 1: 全链路选择执行 + 回写 ----------------

func TestBatch14MiniTaskSelectionExecutionAndWriteback(t *testing.T) {
	env := batch14NewEnv(t)
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	data := []byte("地下水氟含量 1.6 mg/L，需要风险评价")
	f.downloads["cloud://env/data.txt"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/data.txt", "数据.txt", data)}
	task := miniTaskSummary{
		ID: "task-b14-selection-01", Title: "地下水氟任务", Content: "请分析地下水氟数据并给出结论",
		Model: "task-model-a", Permission: "auto",
		Experts: []string{"地下水氟专家"}, Skills: []string{"research-helper"}, Connectors: []string{"报告 API"},
		Attachments: []miniTaskAttachment{
			{Name: "数据.txt", Kind: "file", Size: int64(len(data)), FileID: "cloud://env/data.txt"},
			{Name: "清单.pdf", Kind: "file", Size: 12},
		},
		NotifyTemplateID: []string{"6wwTtobfM_FyNK-9lPWA3bQGn6Uo913QFUz6gZFuP2E"},
	}
	f.tasks = []miniTaskSummary{task}
	out, err := env.executor.claimAndExecute(context.Background(), "tok", f, "test-pc")
	if err != nil {
		t.Fatalf("claimAndExecute: %v", err)
	}
	if out["claimed"] != 1 {
		t.Fatalf("claimed mismatch: %+v", out)
	}
	tasksOut := out["tasks"].([]map[string]any)
	if len(tasksOut) != 1 || tasksOut[0]["status"] != "done" {
		t.Fatalf("task result mismatch: %+v", out)
	}
	// 执行前 running 回写已含 adopted 选择。
	running := batch14LastUpdate(t, f, "running")
	runAdopted := batch14Adopted(t, running)
	if runAdopted["model"] != "task-model-a" || runAdopted["permission_applied"] != "auto" || runAdopted["privacy_redaction"] != "forced_on" {
		t.Fatalf("running adopted model/permission wrong: %+v", runAdopted)
	}
	runningSteps, _ := json.Marshal(running["steps"])
	if !strings.Contains(string(runningSteps), "采用专家/技能/连接器") || !strings.Contains(string(runningSteps), "处理附件/录音") {
		t.Fatalf("running steps missing adopted selections: %s", runningSteps)
	}
	// 最终 done 回写 + 事件。
	done := batch14LastUpdate(t, f, "done")
	adopted := batch14Adopted(t, done)
	if adopted["model"] != "task-model-a" || adopted["thinking_requested"] != "" {
		t.Fatalf("adopted model wrong: %+v", adopted)
	}
	experts := batch14ListOfMaps(adopted["experts"])
	if len(experts) != 1 || experts[0]["name"] != "地下水氟专家" || experts[0]["applied"] != true {
		t.Fatalf("expert adoption wrong: %+v", experts)
	}
	skills := batch14ListOfMaps(adopted["skills"])
	if len(skills) != 1 || skills[0]["skill_id"] != "research-helper" || skills[0]["applied"] != true {
		t.Fatalf("skill adoption wrong: %+v", skills)
	}
	connectors := batch14ListOfMaps(adopted["connectors"])
	if len(connectors) != 1 || connectors[0]["name"] != "报告 API" || connectors[0]["applied"] != true || connectors[0]["authorized"] != true {
		t.Fatalf("connector adoption wrong: %+v", connectors)
	}
	atts := batch14ListOfMaps(adopted["attachments"])
	if len(atts) != 2 || atts[0]["status"] != "downloaded" || atts[0]["workspace_path"] != "数据.txt" || atts[1]["status"] != "not_arrived" {
		t.Fatalf("attachment adoption wrong: %+v", atts)
	}
	if atts[1]["reason"] == "" || !strings.Contains(fmt.Sprint(atts[1]["reason"]), "附件本体未到") {
		t.Fatalf("not_arrived reason missing: %+v", atts[1])
	}
	evs := batch14ListOfMaps(done["events"])
	foundCompleted := false
	for _, ev := range evs {
		if ev["type"] == "completed" {
			foundCompleted = true
		}
	}
	if !foundCompleted {
		t.Fatalf("completed event missing: %+v", evs)
	}
	result := fmt.Sprint(done["result"])
	if !strings.Contains(result, "任务完成回复") || !strings.Contains(result, "附件本体未到") {
		t.Fatalf("result should contain model reply and attachment note: %q", result)
	}
	// 模型选择：只调用 task-model-a，不调用默认模型。
	calls, msgs := env.modelCapture.snapshot()
	if calls != 1 || len(msgs) != 1 {
		t.Fatalf("selected model calls=%d want 1", calls)
	}
	if defCalls, _ := env.defaultCapture.snapshot(); defCalls != 0 {
		t.Fatalf("default model should not be called, calls=%d", defCalls)
	}
	modelText := batch14AllModelText(msgs[0])
	for _, want := range []string{"你是地下水氟研究专家", "先核对数据单位", "地下水氟含量 1.6 mg/L", "【任务权限】", "隐私保护"} {
		if !strings.Contains(modelText, want) {
			t.Fatalf("model context missing %q: %s", want, modelText)
		}
	}
	// 工作区附件真实落盘。
	ws := filepath.Join(env.dir, "mini-task-workspace", task.ID)
	if raw, err := os.ReadFile(filepath.Join(ws, "数据.txt")); err != nil || string(raw) != string(data) {
		t.Fatalf("downloaded attachment missing/mismatch: %q err=%v", raw, err)
	}
	// 连接器任务作用域：选中的真实调用成功，未选中的被拒绝。
	selCall, err := batch14CallConnector(env.eco, map[string]any{
		"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": task.ID,
		"args": map[string]any{"method": "POST", "path": "/echo"},
	})
	if err != nil || selCall["status"] != "executed" || selCall["executed"] != true {
		t.Fatalf("selected connector task call failed: %+v err=%v", selCall, err)
	}
	if atomic.LoadInt64(env.selectedHits) != 1 {
		t.Fatalf("selected upstream hits=%d want 1", env.selectedHits)
	}
	unselCall, err := batch14CallConnector(env.eco, map[string]any{
		"connector_id": env.unselectedID, "tool": "http_request", "scope": "task", "key": task.ID,
		"args": map[string]any{"method": "GET", "path": "/x"},
	})
	if err != nil || unselCall["status"] != "blocked_by_policy" || unselCall["reason"] != "connector_not_selected_for_task" {
		t.Fatalf("unselected connector should be blocked: %+v err=%v", unselCall, err)
	}
	if atomic.LoadInt64(env.unselectedHits) != 0 {
		t.Fatal("unselected upstream must not be called")
	}
	missingScope, err := batch14CallConnector(env.eco, map[string]any{
		"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": "no-such-task",
		"args": map[string]any{"method": "GET", "path": "/read"},
	})
	if err != nil || missingScope["status"] != "blocked_by_policy" || missingScope["reason"] != "task_scope_not_found" {
		t.Fatalf("unknown task scope should be blocked: %+v err=%v", missingScope, err)
	}
}

// ---------------- Test 2: 兜底标签/新字段优先/未知与专家团 ----------------

func TestBatch14MiniTaskLegacyTagsFallbackAndUnknownSelection(t *testing.T) {
	env := batch14NewEnv(t)
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}

	// 旧客户端：新字段为空，content 首行标签兜底。
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-tags-01", Title: "旧标签任务",
		Content: "【专家】地下水氟专家 【技能】research-helper 【连接器】报告 API\n请整理数据",
		Model:   "task-model-a",
	}}
	out, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc")
	if err != nil || out["claimed"] != 1 {
		t.Fatalf("legacy claim failed: %+v err=%v", out, err)
	}
	done := batch14LastUpdate(t, f, "done")
	adopted := batch14Adopted(t, done)
	if fb := fmt.Sprint(adopted["tag_fallback_used"]); !strings.Contains(fb, "experts") || !strings.Contains(fb, "skills") || !strings.Contains(fb, "connectors") {
		t.Fatalf("tag fallback not recorded: %+v", adopted["tag_fallback_used"])
	}
	if ex := batch14ListOfMaps(adopted["experts"]); len(ex) != 1 || ex[0]["name"] != "地下水氟专家" || ex[0]["applied"] != true {
		t.Fatalf("legacy expert fallback failed: %+v", ex)
	}
	if sk := batch14ListOfMaps(adopted["skills"]); len(sk) != 1 || sk[0]["skill_id"] != "research-helper" || sk[0]["applied"] != true {
		t.Fatalf("legacy skill fallback failed: %+v", sk)
	}
	if cn := batch14ListOfMaps(adopted["connectors"]); len(cn) != 1 || cn[0]["name"] != "报告 API" || cn[0]["applied"] != true {
		t.Fatalf("legacy connector fallback failed: %+v", cn)
	}
	_, msgs := env.modelCapture.snapshot()
	if len(msgs) == 0 {
		t.Fatal("model did not run")
	}
	lastUser := msgs[len(msgs)-1][len(msgs[len(msgs)-1])-1].Content
	if strings.Contains(lastUser, "【专家】") || !strings.Contains(lastUser, "请整理数据") {
		t.Fatalf("tag line should be stripped from prompt: %q", lastUser)
	}

	// 新字段非空：标签里的不同专家被忽略，不重复采用。
	env.modelCapture.mu.Lock()
	env.modelCapture.calls = 0
	env.modelCapture.messages = nil
	env.modelCapture.mu.Unlock()
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-priority-01", Title: "新字段优先",
		Content: "【专家】不存在的标签专家\n正文内容",
		Model:   "task-model-a", Experts: []string{"水文地球化学专家"}, Skills: []string{"research-helper"}, Connectors: []string{"报告 API"},
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done2 := batch14LastUpdate(t, f, "done")
	ad2 := batch14Adopted(t, done2)
	ex2 := batch14ListOfMaps(ad2["experts"])
	if len(ex2) != 1 || ex2[0]["name"] != "水文地球化学专家" {
		t.Fatalf("structured experts should win without duplicate: %+v", ex2)
	}
	if errsStr := fmt.Sprint(ad2["errors"]); strings.Contains(errsStr, "标签专家") {
		t.Fatalf("tag expert should not be resolved when structured field present: %s", errsStr)
	}
	if fb := fmt.Sprint(ad2["tag_fallback_used"]); strings.Contains(fb, "experts") {
		t.Fatalf("experts should not be marked fallback: %s", fb)
	}

	// 专家团按名称解析并注入全部成员设定。
	mustEcoAction(t, env.eco, "expert_team_create", `{"name":"氟研究团","leader":"地下水氟专家","members":["水文地球化学专家"]}`)
	env.modelCapture.mu.Lock()
	env.modelCapture.calls = 0
	env.modelCapture.messages = nil
	env.modelCapture.mu.Unlock()
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-team-01", Title: "专家团任务", Content: "请以专家团身份分析", Model: "task-model-a",
		Experts: []string{"氟研究团"},
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done3 := batch14LastUpdate(t, f, "done")
	ad3 := batch14Adopted(t, done3)
	ex3 := batch14ListOfMaps(ad3["experts"])
	if len(ex3) != 1 || ex3[0]["kind"] != "team" || ex3[0]["name"] != "氟研究团" || ex3[0]["applied"] != true {
		t.Fatalf("team adoption wrong: %+v", ex3)
	}
	_, teamMsgs := env.modelCapture.snapshot()
	teamText := batch14AllModelText(teamMsgs[len(teamMsgs)-1])
	if !strings.Contains(teamText, "【专家团】氟研究团") || !strings.Contains(teamText, "你是水文地球化学专家") || !strings.Contains(teamText, "你是地下水氟研究专家") {
		t.Fatalf("team context missing member personas: %s", teamText)
	}

	// 未知专家/技能/连接器及路径穿越式名称：明确失败回写，不调用模型。
	callsBefore, _ := env.modelCapture.snapshot()
	badCases := []struct {
		id   string
		task miniTaskSummary
		key  string
	}{
		{"task-b14-bad-expert", miniTaskSummary{ID: "task-b14-bad-expert", Title: "坏专家", Content: "x", Model: "task-model-a", Experts: []string{"../evil专家"}}, "experts"},
		{"task-b14-unknown-skill", miniTaskSummary{ID: "task-b14-unknown-skill", Title: "坏技能", Content: "x", Model: "task-model-a", Skills: []string{"不存在的技能"}}, "skills"},
		{"task-b14-unknown-connector", miniTaskSummary{ID: "task-b14-unknown-connector", Title: "坏连接器", Content: "x", Model: "task-model-a", Connectors: []string{"a/../../b"}}, "connectors"},
	}
	for _, bc := range badCases {
		f.tasks = []miniTaskSummary{bc.task}
		out, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc")
		if err != nil {
			t.Fatalf("%s claim error: %v", bc.id, err)
		}
		row := out["tasks"].([]map[string]any)[0]
		if row["status"] != "failed" {
			t.Fatalf("%s should fail: %+v", bc.id, row)
		}
		failed := batch14LastUpdate(t, f, "failed")
		if failed["task_id"] != bc.id {
			t.Fatalf("failed update task id mismatch: %+v", failed)
		}
		ad := batch14Adopted(t, failed)
		entries := batch14ListOfMaps(ad[bc.key])
		if len(entries) == 0 || entries[0]["applied"] != false || fmt.Sprint(entries[0]["reason"]) == "" {
			t.Fatalf("%s adopted reason missing: %+v", bc.id, ad)
		}
		if !strings.Contains(fmt.Sprint(ad["errors"]), "失败") {
			t.Fatalf("%s adopted errors missing: %+v", bc.id, ad)
		}
	}
	callsAfter, _ := env.modelCapture.snapshot()
	if callsAfter != callsBefore {
		t.Fatalf("model must not be called on selection failure: before=%d after=%d", callsBefore, callsAfter)
	}
}

// ---------------- Test 3: 定时任务路径 ----------------

func TestBatch14MiniTaskScheduleCreatesTaskInsteadOfImmediate(t *testing.T) {
	env := batch14NewEnv(t)
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-schedule-01", Title: "每日汇报", Content: "每天早上整理昨日进展",
		Model: "task-model-a", Schedule: &miniTaskSchedule{Cron: "0 9 * * *", Enabled: true},
	}}
	out, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc")
	if err != nil {
		t.Fatal(err)
	}
	row := out["tasks"].([]map[string]any)[0]
	if row["status"] != "scheduled" {
		t.Fatalf("schedule task should status scheduled: %+v", row)
	}
	if calls, _ := env.modelCapture.snapshot(); calls != 0 {
		t.Fatalf("scheduled task must not execute model immediately, calls=%d", calls)
	}
	tasks, err := env.schedule.read()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("schedule store tasks=%d err=%v", len(tasks), err)
	}
	decorated := env.schedule.decorate(tasks)
	if tasks[0].Kind != "cron" || tasks[0].CronExpr != "0 9 * * *" || !tasks[0].Enabled || decorated[0].NextRun <= time.Now().UnixMilli() || decorated[0].NextRunISO == "" {
		t.Fatalf("created schedule wrong: %+v decorated=%+v", tasks[0], decorated[0])
	}
	scheduled := batch14LastUpdate(t, f, "scheduled")
	adopted := batch14Adopted(t, scheduled)
	sched, _ := adopted["schedule"].(map[string]any)
	if sched == nil || sched["status"] != "scheduled" || sched["schedule_id"] != tasks[0].ID || fmt.Sprint(sched["next_run_iso"]) == "" {
		t.Fatalf("adopted schedule wrong: %+v", adopted["schedule"])
	}
	if !strings.Contains(fmt.Sprint(scheduled["result"]), "已创建桌面定时任务") {
		t.Fatalf("scheduled result wrong: %v", scheduled["result"])
	}

	// enabled=false -> 立即执行。
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-schedule-off", Title: "不定时", Content: "立即处理", Model: "task-model-a",
		Schedule: &miniTaskSchedule{Cron: "0 9 * * *", Enabled: false},
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	if calls, _ := env.modelCapture.snapshot(); calls != 1 {
		t.Fatalf("disabled schedule should execute immediately, calls=%d", calls)
	}
	adOff := batch14Adopted(t, batch14LastUpdate(t, f, "done"))
	soff, _ := adOff["schedule"].(map[string]any)
	if soff == nil || soff["status"] != "disabled" {
		t.Fatalf("disabled schedule adopted wrong: %+v", adOff["schedule"])
	}
	if tasks2, _ := env.schedule.read(); len(tasks2) != 1 {
		t.Fatalf("disabled schedule should not create schedule task: %d", len(tasks2))
	}

	// cron 非法：明确失败，不建定时任务、不调用模型。
	callsBefore, _ := env.modelCapture.snapshot()
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-schedule-bad", Title: "坏定时", Content: "x", Model: "task-model-a",
		Schedule: &miniTaskSchedule{Cron: "99 99 * * *", Enabled: true},
	}}
	outBad, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc")
	if err != nil {
		t.Fatal(err)
	}
	if outBad["tasks"].([]map[string]any)[0]["status"] != "failed" {
		t.Fatalf("invalid cron should fail: %+v", outBad)
	}
	if calls, _ := env.modelCapture.snapshot(); calls != callsBefore {
		t.Fatal("invalid cron must not call model")
	}
	if tasks3, _ := env.schedule.read(); len(tasks3) != 1 {
		t.Fatalf("invalid cron must not create schedule, count=%d", len(tasks3))
	}
	badFailed := batch14LastUpdate(t, f, "failed")
	adBad := batch14Adopted(t, badFailed)
	sbad, _ := adBad["schedule"].(map[string]any)
	if sbad == nil || sbad["status"] != "invalid" || fmt.Sprint(sbad["error"]) == "" {
		t.Fatalf("invalid schedule adopted wrong: %+v", adBad["schedule"])
	}
	if !strings.Contains(fmt.Sprint(badFailed["result"]), "cron") {
		t.Fatalf("invalid cron result should mention cron: %v", badFailed["result"])
	}
}

// ---------------- Test 4: 附件下载安全/ASR/思考等级/脱敏/权限 ----------------

func TestBatch14MiniTaskAttachmentsDownloadSafetyAndNotArrived(t *testing.T) {
	env := batch14NewEnv(t)
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	data1 := []byte("第一份资料")
	data2 := []byte("第二份资料")
	f.downloads["cloud://env/dup1"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/dup1", "dup.txt", data1)}
	f.downloads["cloud://env/dup2"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/dup2", "dup.txt", data2)}
	// 正常下载 + 重名加序号 + 无 file_id 明说本体未到。
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-att-ok", Title: "附件测试", Content: "请读取附件", Model: "task-model-a",
		Attachments: []miniTaskAttachment{
			{Name: "dup.txt", Kind: "file", Size: int64(len(data1)), FileID: "cloud://env/dup1"},
			{Name: "dup.txt", Kind: "file", Size: int64(len(data2)), FileID: "cloud://env/dup2"},
			{Name: "仅清单.pdf", Kind: "file", Size: 10},
		},
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done := batch14LastUpdate(t, f, "done")
	ad := batch14Adopted(t, done)
	atts := batch14ListOfMaps(ad["attachments"])
	if len(atts) != 3 {
		t.Fatalf("attachments len=%d: %+v", len(atts), atts)
	}
	if atts[0]["status"] != "downloaded" || atts[0]["workspace_path"] != "dup.txt" {
		t.Fatalf("first dup wrong: %+v", atts[0])
	}
	if atts[1]["status"] != "downloaded" || atts[1]["workspace_path"] != "dup (1).txt" {
		t.Fatalf("second dup should rename: %+v", atts[1])
	}
	if atts[2]["status"] != "not_arrived" || !strings.Contains(fmt.Sprint(atts[2]["reason"]), "附件本体未到") {
		t.Fatalf("not_arrived wrong: %+v", atts[2])
	}
	ws := filepath.Join(env.dir, "mini-task-workspace", "task-b14-att-ok")
	if b, err := os.ReadFile(filepath.Join(ws, "dup.txt")); err != nil || string(b) != string(data1) {
		t.Fatalf("first file content wrong: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(ws, "dup (1).txt")); err != nil || string(b) != string(data2) {
		t.Fatalf("second file content wrong: %q %v", b, err)
	}
	if !strings.Contains(fmt.Sprint(done["result"]), "附件本体未到") {
		t.Fatalf("result should mention attachment body not arrived: %v", done["result"])
	}

	// 危险/超限/SSRF file_id：拒绝且不越界；任务明确失败并回写逐项原因。
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-att-bad", Title: "坏附件", Content: "x", Model: "task-model-a",
		Attachments: []miniTaskAttachment{
			{Name: "evil.txt", Kind: "file", Size: 5, FileID: "cloud://env/evil"},
			{Name: "big.bin", Kind: "file", Size: 4194305, FileID: "cloud://env/big"},
			{Name: "ssrf.txt", Kind: "file", Size: 5, FileID: "http://169.254.169.254/latest/meta-data"},
		},
	}}
	f.downloads["cloud://env/evil"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/evil", "../evil.txt", []byte("evil"))}
	f.downloads["cloud://env/big"] = batch14FakeDownload{err: &miniCloudError{Code: "MTASK_FILE_TOO_LARGE", Message: "附件超过单文件 4MiB 下载上限"}}
	callsBefore, _ := env.modelCapture.snapshot()
	outBad, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc")
	if err != nil {
		t.Fatal(err)
	}
	if outBad["tasks"].([]map[string]any)[0]["status"] != "failed" {
		t.Fatalf("bad attachment task should fail: %+v", outBad)
	}
	if calls, _ := env.modelCapture.snapshot(); calls != callsBefore {
		t.Fatal("model must not be called after attachment download failures")
	}
	failed := batch14LastUpdate(t, f, "failed")
	adBad := batch14Adopted(t, failed)
	badAtts := batch14ListOfMaps(adBad["attachments"])
	if len(badAtts) != 3 {
		t.Fatalf("bad attachments count: %+v", badAtts)
	}
	if badAtts[0]["status"] != "failed" || badAtts[0]["error_code"] != "unsafe_name" {
		t.Fatalf("path traversal name should fail unsafe_name: %+v", badAtts[0])
	}
	if badAtts[1]["status"] != "failed" || badAtts[1]["error_code"] != "MTASK_FILE_TOO_LARGE" {
		t.Fatalf("oversize should fail MTASK_FILE_TOO_LARGE: %+v", badAtts[1])
	}
	if badAtts[2]["status"] != "failed" || badAtts[2]["error_code"] != "invalid_file_id" {
		t.Fatalf("SSRF-like file_id should be rejected before download: %+v", badAtts[2])
	}
	for _, called := range f.downloadCalls {
		if strings.HasPrefix(called, "http") {
			t.Fatalf("must never request arbitrary URL: %s", called)
		}
	}
	// 确认越界文件没有写到工作区根或其他目录。
	if _, err := os.Stat(filepath.Join(env.dir, "mini-task-workspace", "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("evil file escaped task workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("evil file escaped root workspace: %v", err)
	}
	// task_id 含路径穿越：工作目录安全散列，不越界。
	evilTask := miniTaskSummary{ID: "..", Title: "坏任务号", Content: "x", Model: "task-model-a"}
	if _, err := env.executor.executeTask(context.Background(), "tok", f, evilTask); err == nil {
		t.Fatal("invalid task id with .. should be rejected")
	}
	// 合法但非 hex 的任务号也会安全映射到 task-<hash> 目录。
	wsBad, err := env.executor.taskWorkspace("../../escape")
	if err == nil {
		rel, rerr := filepath.Rel(filepath.Join(env.dir, "mini-task-workspace"), wsBad)
		if rerr != nil || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
			t.Fatalf("workspace escaped: %s", wsBad)
		}
	} else if !strings.Contains(err.Error(), "invalid task id") {
		t.Fatalf("unexpected workspace error: %v", err)
	}
}

func TestBatch14MiniTaskRecordASRAndMissingRuntime(t *testing.T) {
	wav := batch14WAVBytes()
	env := batch14NewEnv(t)
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f.downloads["cloud://env/rec.wav"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/rec.wav", "录音-3s.wav", wav)}
	runner := &batch14VoiceRunner{text: "转写文本：地下水氟含量超标，需要风险评价"}
	voiceRoot := filepath.Join(env.dir, "voice-root")
	_ = os.MkdirAll(voiceRoot, 0700)
	env.executor.voice = newVoiceService(voiceRoot, runner)
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-rec-ok", Title: "录音任务", Content: "请整理录音内容", Model: "task-model-a",
		Record: &miniTaskRecord{Seconds: 3, FileID: "cloud://env/rec.wav"},
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done := batch14LastUpdate(t, f, "done")
	ad := batch14Adopted(t, done)
	rec, _ := ad["record"].(map[string]any)
	if rec == nil || rec["status"] != "transcribed" || !strings.Contains(fmt.Sprint(rec["transcript"]), "地下水氟含量超标") {
		t.Fatalf("record ASR adoption wrong: %+v", ad["record"])
	}
	ws := filepath.Join(env.dir, "mini-task-workspace", "task-b14-rec-ok")
	if _, err := os.Stat(filepath.Join(ws, "录音-3s.wav")); err != nil {
		t.Fatalf("record original file not preserved: %v", err)
	}
	_, msgs := env.modelCapture.snapshot()
	lastMsgs := msgs[len(msgs)-1]
	if !strings.Contains(batch14AllModelText(lastMsgs), "【录音转写】") || !strings.Contains(batch14AllModelText(lastMsgs), "地下水氟含量超标") {
		t.Fatalf("record transcript should be in model context: %s", batch14AllModelText(lastMsgs))
	}

	// 未配置 ASR 通道：不伪造转写，保留文件并明确说明。
	env2 := batch14NewEnv(t)
	f2 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f2.downloads["cloud://env/rec.wav"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/rec.wav", "录音-2s.wav", wav)}
	f2.tasks = []miniTaskSummary{{
		ID: "task-b14-rec-noasr", Title: "无ASR", Content: "请整理录音", Model: "task-model-a",
		Record: &miniTaskRecord{Seconds: 2, FileID: "cloud://env/rec.wav"},
	}}
	if _, err := env2.executor.claimAndExecute(context.Background(), "tok", f2, "pc"); err != nil {
		t.Fatal(err)
	}
	done2 := batch14LastUpdate(t, f2, "done")
	ad2 := batch14Adopted(t, done2)
	rec2, _ := ad2["record"].(map[string]any)
	if rec2 == nil || rec2["status"] != "asr_unavailable" || rec2["transcript"] != nil {
		t.Fatalf("no-ASR record should be asr_unavailable without transcript: %+v", ad2["record"])
	}
	if !strings.Contains(fmt.Sprint(done2["result"]), "未转写") {
		t.Fatalf("no-ASR result should say untranscribed: %v", done2["result"])
	}
	if _, err := os.Stat(filepath.Join(env2.dir, "mini-task-workspace", "task-b14-rec-noasr", "录音-2s.wav")); err != nil {
		t.Fatalf("record file should be preserved without ASR: %v", err)
	}

	// 有 voiceService 但默认运行时缺 transcribe.py：结构化 asr_runtime_missing，不伪造转写。
	env3 := batch14NewEnv(t)
	f3 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f3.downloads["cloud://env/rec.wav"] = batch14FakeDownload{dl: batch14DownloadFixture("cloud://env/rec.wav", "录音-2s.wav", wav)}
	root3 := filepath.Join(env3.dir, "voice-empty")
	_ = os.MkdirAll(root3, 0700)
	env3.executor.voice = newVoiceService(root3, nil)
	f3.tasks = []miniTaskSummary{{
		ID: "task-b14-rec-missing-runtime", Title: "缺运行时", Content: "整理录音", Model: "task-model-a",
		Record: &miniTaskRecord{Seconds: 2, FileID: "cloud://env/rec.wav"},
	}}
	if _, err := env3.executor.claimAndExecute(context.Background(), "tok", f3, "pc"); err != nil {
		t.Fatal(err)
	}
	done3 := batch14LastUpdate(t, f3, "done")
	rec3, _ := batch14Adopted(t, done3)["record"].(map[string]any)
	if rec3 == nil || rec3["status"] != "untranscribed" || rec3["error_code"] != "asr_runtime_missing" || rec3["transcript"] != nil {
		t.Fatalf("missing ASR runtime should be untranscribed/asr_runtime_missing: %+v", rec3)
	}
	if _, err := os.Stat(filepath.Join(env3.dir, "mini-task-workspace", "task-b14-rec-missing-runtime", "录音-2s.wav")); err != nil {
		t.Fatalf("record file should be preserved when ASR runtime missing: %v", err)
	}

	// 录音 file_id 缺失：not_arrived。
	env4 := batch14NewEnv(t)
	f4 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f4.tasks = []miniTaskSummary{{
		ID: "task-b14-rec-nofile", Title: "录音未到", Content: "整理录音", Model: "task-model-a",
		Record: &miniTaskRecord{Seconds: 4},
	}}
	if _, err := env4.executor.claimAndExecute(context.Background(), "tok", f4, "pc"); err != nil {
		t.Fatal(err)
	}
	done4 := batch14LastUpdate(t, f4, "done")
	rec4, _ := batch14Adopted(t, done4)["record"].(map[string]any)
	if rec4 == nil || rec4["status"] != "not_arrived" || !strings.Contains(fmt.Sprint(rec4["reason"]), "录音本体未到") {
		t.Fatalf("missing record file_id should be not_arrived: %+v", rec4)
	}
}

func TestBatch14MiniTaskThinkingPrivacyAndPermission(t *testing.T) {
	env := batch14NewEnv(t)
	// 用真实兼容模型请求验证 reasoning_effort 真写入上游 + 强制脱敏。
	var mu sync.Mutex
	var capturedBody map[string]any
	var capturedRaw string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		capturedBody = body
		capturedRaw = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"已完成脱敏处理"}}],"usage":{"prompt_tokens":10,"completion_tokens":4}}`))
	}))
	defer srv.Close()
	cm := &compatibleModel{endpoint: srv.URL, key: "k", name: "mock-compatible", client: srv.Client()}
	env.chat.models["compatible"] = cm
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f.tasks = []miniTaskSummary{{
		ID: "task-b14-thinking-01", Title: "思考与脱敏", Content: "联系 13800138000 或 alice@example.com 后整理数据",
		Model: "compatible", Thinking: "max", Permission: "auto",
	}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done := batch14LastUpdate(t, f, "done")
	ad := batch14Adopted(t, done)
	if ad["model"] != "compatible" || ad["thinking_requested"] != "max" || ad["thinking_applied"] != "high" {
		t.Fatalf("thinking adoption wrong: %+v", ad)
	}
	if !strings.Contains(fmt.Sprint(ad["thinking_note"]), "max 映射为 high") {
		t.Fatalf("thinking note missing: %+v", ad["thinking_note"])
	}
	if ad["permission_applied"] != "auto" || ad["privacy_redaction"] != "forced_on" {
		t.Fatalf("permission/privacy fields wrong: %+v", ad)
	}
	mu.Lock()
	gotBody, gotRaw := capturedBody, capturedRaw
	mu.Unlock()
	if gotBody == nil {
		t.Fatal("compatible model upstream not called")
	}
	if gotBody["reasoning_effort"] != "high" {
		t.Fatalf("upstream reasoning_effort=%v want high", gotBody["reasoning_effort"])
	}
	for _, secret := range []string{"13800138000", "alice@example.com"} {
		if strings.Contains(gotRaw, secret) {
			t.Fatalf("raw sensitive value leaked to model upstream: %s", secret)
		}
	}
	if !strings.Contains(gotRaw, "[手机号_") || !strings.Contains(gotRaw, "[邮箱_") {
		t.Fatalf("expected redaction placeholders in upstream request: %s", gotRaw)
	}
	if strings.Contains(fmt.Sprint(done["result"]), "13800138000") || !strings.Contains(fmt.Sprint(done["result"]), "已完成脱敏处理") {
		t.Fatalf("result wrong: %v", done["result"])
	}

	// 仅兼容接口支持按任务思考等级：静态/不支持通道明确失败，不假装生效。
	env2 := batch14NewEnv(t)
	f2 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f2.tasks = []miniTaskSummary{{
		ID: "task-b14-thinking-unsupported", Title: "不支持思考", Content: "x", Model: "task-model-a", Thinking: "high",
	}}
	out, err := env2.executor.claimAndExecute(context.Background(), "tok", f2, "pc")
	if err != nil {
		t.Fatal(err)
	}
	if out["tasks"].([]map[string]any)[0]["status"] != "failed" {
		t.Fatalf("unsupported thinking channel should fail: %+v", out)
	}
	if calls, _ := env2.modelCapture.snapshot(); calls != 0 {
		t.Fatalf("unsupported thinking must not call model: %d", calls)
	}
	failed := batch14LastUpdate(t, f2, "failed")
	if !strings.Contains(fmt.Sprint(batch14Adopted(t, failed)["errors"]), "thinking") {
		t.Fatalf("unsupported thinking error missing: %+v", failed["result"])
	}

	// 权限：readonly 仅允许只读连接器工具，写入类被拒；未选连接器仍拒；ask 写入类需确认被拒。
	env3 := batch14NewEnv(t)
	f3 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f3.tasks = []miniTaskSummary{{
		ID: "task-b14-readonly", Title: "只读权限", Content: "读取报告", Model: "task-model-a", Permission: "readonly",
		Connectors: []string{"报告 API"},
	}}
	if _, err := env3.executor.claimAndExecute(context.Background(), "tok", f3, "pc"); err != nil {
		t.Fatal(err)
	}
	if outTask := batch14LastUpdate(t, f3, "done"); fmt.Sprint(batch14Adopted(t, outTask)["permission_applied"]) != "readonly" {
		t.Fatalf("readonly permission not recorded: %+v", batch14Adopted(t, outTask))
	}
	writeCall, err := batch14CallConnector(env3.eco, map[string]any{
		"connector_id": env3.selectedID, "tool": "http_request", "scope": "task", "key": "task-b14-readonly",
		"args": map[string]any{"method": "POST", "path": "/write"},
	})
	if err != nil || writeCall["status"] != "blocked_by_policy" || writeCall["reason"] != "permission_readonly" {
		t.Fatalf("readonly write tool should be blocked: %+v err=%v", writeCall, err)
	}
	readCall, err := batch14CallConnector(env3.eco, map[string]any{
		"connector_id": env3.selectedID, "tool": "http_request", "scope": "task", "key": "task-b14-readonly",
		"args": map[string]any{"method": "GET", "path": "/read"},
	})
	if err != nil || readCall["status"] != "executed" {
		t.Fatalf("readonly read tool should be allowed: %+v err=%v", readCall, err)
	}
	unselCall, err := batch14CallConnector(env3.eco, map[string]any{
		"connector_id": env3.unselectedID, "tool": "http_request", "scope": "task", "key": "task-b14-readonly",
		"args": map[string]any{"method": "GET", "path": "/read"},
	})
	if err != nil || unselCall["status"] != "blocked_by_policy" || unselCall["reason"] != "connector_not_selected_for_task" {
		t.Fatalf("unselected connector should still be blocked under readonly: %+v", unselCall)
	}
	// ask 模式（BATCH15 更新契约）：写入类工具挂起 waiting_approval 并返回 approval_id，不执行上游。
	f3.tasks = []miniTaskSummary{{
		ID: "task-b14-ask", Title: "询问权限", Content: "x", Model: "task-model-a", Permission: "ask",
		Connectors: []string{"报告 API"},
	}}
	if _, err := env3.executor.claimAndExecute(context.Background(), "tok", f3, "pc"); err != nil {
		t.Fatal(err)
	}
	askWrite, err := batch14CallConnector(env3.eco, map[string]any{
		"connector_id": env3.selectedID, "tool": "http_request", "scope": "task", "key": "task-b14-ask",
		"args": map[string]any{"method": "POST", "path": "/write"},
	})
	if err != nil || askWrite["status"] != "waiting_approval" || askWrite["executed"] != false || fmt.Sprint(askWrite["approval_id"]) == "" || askWrite["next_action"] != "approve_or_deny" {
		t.Fatalf("ask permission write tool should wait for approval: %+v err=%v", askWrite, err)
	}
}

// ---------------- Test 5: HTTP claim 入口（复用 /migration/wechat/tasks） ----------------

func TestBatch14MiniTaskHTTPClaimEndpointAndSessionGuard(t *testing.T) {
	env := batch14NewEnv(t)
	wavData := []byte("地下水氟 1.2")
	var mu sync.Mutex
	updates := []map[string]any{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		action, _ := req["action"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "mtask_poll":
			if req["access_token"] != "mini-token" || req["device"] == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": "INVALID_TOKEN", "message": "bad token"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"items": []map[string]any{{
				"task_id": "task-b14-http-01", "title": "HTTP认领任务", "content": "请读取附件", "status": "claimed",
				"model": "task-model-a", "attachments": []map[string]any{{"name": "资料.txt", "kind": "file", "size": len(wavData), "file_id": "cloud://env/http.txt"}},
			}}}})
		case "mtask_update":
			mu.Lock()
			updates = append(updates, batch14DeepCopyMap(req))
			mu.Unlock()
			taskID, _ := req["task_id"].(string)
			status, _ := req["status"].(string)
			result, _ := req["result"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"task": map[string]any{
				"task_id": taskID, "status": status, "result": result, "adopted": req["adopted"],
			}}})
		case "mtask_file_download":
			if req["file_id"] != "cloud://env/http.txt" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": "MTASK_FILE_NOT_FOUND", "message": "not found"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": batch14DownloadFixture("cloud://env/http.txt", "资料.txt", wavData)})
		case "mtask_list":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"items": []map[string]any{{"task_id": "task-b14-http-01", "title": "HTTP认领任务", "status": "done"}}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": "UNKNOWN_ACTION", "message": "unknown"}})
		}
	}))
	defer srv.Close()
	client := &miniQRClient{endpoint: srv.URL, client: srv.Client()}
	desktop := &miniQRDesktop{
		svc: client, state: "confirmed",
		session:  json.RawMessage(`{"access_token":"mini-token","expires_at_ms":9999999999999}`),
		executor: env.executor,
	}
	handler := desktop.taskListMiddleware(http.NotFoundHandler())

	// 未登录 -> 401。
	anon := &miniQRDesktop{svc: client, state: "idle"}
	rec := httptest.NewRecorder()
	anon.taskListMiddleware(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("POST", "/migration/wechat/tasks", strings.NewReader(`{"action":"claim"}`)))
	if rec.Code != 401 {
		t.Fatalf("anon claim should 401, got %d", rec.Code)
	}
	// 非 claim action -> 400。
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/migration/wechat/tasks", strings.NewReader(`{"action":"unknown"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("unknown action should 400, got %d %s", rec.Code, rec.Body.String())
	}
	// POST claim：经 mtask_poll 认领 -> 真实执行（含附件下载/模型调用）-> mtask_update 回写。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/migration/wechat/tasks", strings.NewReader(`{"action":"claim"}`))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("claim failed: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Claimed int              `json:"claimed"`
		Tasks   []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("claim response invalid: %v %s", err, rec.Body.String())
	}
	if out.Claimed != 1 || len(out.Tasks) != 1 || out.Tasks[0]["status"] != "done" {
		t.Fatalf("claim response wrong: %+v", out)
	}
	mu.Lock()
	updCopy := append([]map[string]any(nil), updates...)
	mu.Unlock()
	if len(updCopy) < 2 || updCopy[0]["status"] != "running" || updCopy[len(updCopy)-1]["status"] != "done" {
		t.Fatalf("updates sequence wrong: %+v", updCopy)
	}
	if calls, _ := env.modelCapture.snapshot(); calls != 1 {
		t.Fatalf("model calls=%d want 1", calls)
	}
	if raw, err := os.ReadFile(filepath.Join(env.dir, "mini-task-workspace", "task-b14-http-01", "资料.txt")); err != nil || string(raw) != string(wavData) {
		t.Fatalf("http claim attachment not downloaded: %q err=%v", raw, err)
	}
	// GET 列表仍然只读可用。
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/migration/wechat/tasks", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "task-b14-http-01") {
		t.Fatalf("GET tasks failed: %d %s", rec.Code, rec.Body.String())
	}
}
