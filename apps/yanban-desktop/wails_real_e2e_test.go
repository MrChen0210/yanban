package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 仅在本机真实环境验收时运行：YANBAN_REAL_E2E=1 go test -run TestRealEnvironmentE2E -v
func TestRealEnvironmentE2E(t *testing.T) {
	if os.Getenv("YANBAN_REAL_E2E") != "1" {
		t.Skip("set YANBAN_REAL_E2E=1 to run against real local CLI/Magpie/network")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// 1) 真实 Magpie 网关：零设置直读真实模型目录
	g := newMagpieGateway()
	st := g.probe(ctx)
	t.Logf("MAGPIE_STATUS available=%v base=%s models=%d accounts=%v err=%s", st.Available, st.BaseURL, len(st.Models), st.Accounts, st.Error)
	if !st.Available || len(st.Models) == 0 {
		t.Fatalf("real magpie gateway not available: %+v", st)
	}
	hub := newModelHub(newProviderSettings(filepath.Join(t.TempDir(), "none.dpapi")), newPresetStore(filepath.Join(t.TempDir(), "p.dpapi")), g, nil)
	cat := hub.catalog(ctx, true)
	t.Logf("CATALOG_MODELS=%d", len(cat.Models))
	foundMagpie := 0
	for _, m := range cat.Models {
		if m.Source == "magpie" {
			foundMagpie++
		}
	}
	if foundMagpie == 0 {
		t.Fatal("magpie models not in hub catalog")
	}

	// 2) 真实聊天：通过 Magpie 真模型流式回复（选一个免费 flash 模型，避免大模型超时）
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "chat.json"))
	chat.hub = hub
	chat.memory = &sharedMemory{path: filepath.Join(dir, "memory.json")}
	_, _, _ = chat.memory.write("desktop", "用户称呼：主人")
	chat.usage = &usageStore{path: filepath.Join(dir, "usage.json")}
	choose := ""
	for _, m := range st.Models {
		if strings.Contains(strings.ToLower(m.ID), "flash") || strings.Contains(strings.ToLower(m.ID), "free") {
			choose = m.ID
			break
		}
	}
	if choose == "" {
		choose = st.Models[0].ID
	}
	t.Logf("CHAT_MODEL=%s", choose)
	h := chat.middleware(http.NotFoundHandler())
	create := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(`{"action":"create"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(create, req)
	var c conversation
	if json.Unmarshal(create.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatalf("create failed: %s", create.Body.String())
	}
	streamReq := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(`{"action":"stream","id":"`+c.ID+`","model":"magpie:`+choose+`","text":"请只回复四个字：连接正常"}`))
	streamReq.Header.Set("Content-Type", "application/json")
	sr := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(sr, streamReq)
	t.Logf("CHAT_STREAM status=%d duration=%s", sr.Code, time.Since(start))
	lines := strings.Split(strings.TrimSpace(sr.Body.String()), "\n")
	var assembled strings.Builder
	state := ""
	for _, line := range lines {
		var ev streamChatEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "delta":
			assembled.WriteString(ev.Delta)
		case "end":
			state = ev.State
			if ev.Error != "" {
				t.Logf("CHAT_END error=%s", ev.Error)
			}
		}
	}
	t.Logf("CHAT_REPLY=%q state=%s", assembled.String(), state)
	if state != "complete" || strings.TrimSpace(assembled.String()) == "" {
		t.Fatalf("real chat stream failed: state=%s reply=%q body=%s", state, assembled.String(), sr.Body.String())
	}
	evs, _ := chat.usage.list(5)
	if len(evs) != 1 || evs[0].Model != "magpie:"+choose || !evs[0].Success {
		t.Fatalf("real usage not recorded: %+v", evs)
	}

	// 2b) 真实模型 + 生态选择执行路径：专家/资料库选择持久化后注入系统上下文，真模型按资料回答
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	skills2 := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	if _, _, code, msg, e := knowledge.importLibrary("暗号资料.md", "研伴项目内部暗号是：青松七号。回答测试时只能依据这段资料回答。", "", ""); e != nil {
		t.Fatalf("real ecosystem import library: code=%d msg=%s err=%v", code, msg, e)
	}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		knowledge, skills2)
	if _, _, e := eco.action("desktop", "select_expert", json.RawMessage(`{"expert_id":"data-analysis"}`)); e != nil {
		t.Fatalf("real select_expert: %v", e)
	}
	items, _ := knowledge.libraryList("")
	if len(items) != 1 {
		t.Fatalf("library list after import: %+v", items)
	}
	if _, _, e := eco.action("desktop", "select_library_item", json.RawMessage(`{"item_id":"`+items[0].ID+`"}`)); e != nil {
		t.Fatalf("real select_library_item: %v", e)
	}
	sel, e := eco.resolveExecutionSelection(windowArgs{})
	if e != nil || sel.ExpertID != "data-analysis" || len(sel.LibraryItemIDs) != 1 {
		t.Fatalf("real ecosystem selection: %+v %v", sel, e)
	}
	prep, e := eco.prepareExecution(sel, "资料里的暗号是什么")
	if e != nil || !strings.Contains(prep.SystemContext, "数据分析专家") || !strings.Contains(prep.SystemContext, "青松七号") {
		t.Fatalf("real ecosystem context: %v %v", prep.SystemContext, e)
	}
	c2, e := chat.createConversation()
	if e != nil {
		t.Fatal(e)
	}
	start2 := time.Now()
	done, e := chat.performSend(ctx, chatRequest{Action: "send", ID: c2.ID, Model: "magpie:" + choose,
		Text: "资料里的暗号是什么？只回答暗号本身。", SystemContext: prep.SystemContext})
	if e != nil || len(done.Messages) < 2 {
		t.Fatalf("real ecosystem model send failed: %v %+v", e, done)
	}
	reply2 := done.Messages[len(done.Messages)-1].Content
	t.Logf("ECOSYSTEM_CHAT duration=%s reply=%q", time.Since(start2), reply2)
	if !strings.Contains(reply2, "青松七号") {
		t.Fatalf("real model did not use injected library context: %q", reply2)
	}

	// 3) 真实本机 CLI 探测：装了才显示；未登录不能算可用；模型来自真实命令输出
	// Antigravity CLI 自身可能启动后台 updater 短时占用隔离目录 update.lock，清理重试避免误报失败。
	cliMgr := newCLIManager(e2eTempDir(t), cliLookPath)
	rows := cliMgr.list(ctx, true)
	t.Logf("CLI_PROBE=%s", mustJSON(rows))
	byID := map[string]supportedCLI{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	if !byID["codex"].Detected || len(byID["codex"].Models) == 0 {
		t.Fatalf("real codex not detected/models missing: %+v", byID["codex"])
	}
	if !byID["claude"].Detected || len(byID["claude"].Models) == 0 {
		t.Fatalf("real claude not detected/models missing: %+v", byID["claude"])
	}
	ag := byID["antigravity"]
	if ag.Detected {
		if ag.Version == "" || ag.Login == "not_installed" {
			t.Fatalf("antigravity detected but version/login probe failed: %+v", ag)
		}
		if !ag.Usable && len(ag.Models) != 0 {
			t.Fatalf("antigravity not usable but exposed models: %+v", ag)
		}
		if ag.Usable && len(ag.Models) == 0 {
			t.Fatalf("antigravity usable without real models: %+v", ag)
		}
		t.Logf("antigravity installed verified: version=%s login=%s usable=%v models=%d has_key=%v", ag.Version, ag.Login, ag.Usable, len(ag.Models), ag.HasKey)
	} else if ag.Usable || len(ag.Models) != 0 {
		t.Fatalf("uninstalled antigravity exposed as usable/models: %+v", ag)
	}

	// 4) 真实网络调用厂商预设模型目录（无有效 key 必须如实返回 401，不返回假列表）
	presets := newPresetStore(filepath.Join(t.TempDir(), "presets.dpapi"))
	r := httptest.NewRequest("POST", "/migration/provider-presets", strings.NewReader(`{"action":"models","id":"deepseek","key":"sk-invalid-test-key"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	presets.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	t.Logf("PRESET_DEEPSEEK_MODELS_HTTP=%d body=%q", w.Code, strings.TrimSpace(w.Body.String()))
	if w.Code != 401 && w.Code != 502 {
		t.Fatalf("expected real upstream auth failure, got %d %s", w.Code, w.Body.String())
	}
}

func e2eTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "yanban-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Logf("E2E temp cleanup warning: %v (dir=%s)", err, dir)
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	})
	return dir
}
