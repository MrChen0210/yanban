package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func genericJSONMap(v any) map[string]any {
	raw, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

func TestBatch6DurableAtomicWriteAndConcurrent20(t *testing.T) {
	t.Setenv("YANBAN_EMBEDDING_URL", "")
	t.Setenv("YANBAN_LLAMA_EMBED_URL", "")
	t.Setenv("LLAMA_SERVER_URL", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if e := durableWriteJSON(path, map[string]any{"v": "old"}, 0600); e != nil {
		t.Fatalf("initial write: %v", e)
	}
	if e := durableWriteJSON(path, map[string]any{"v": "new"}, 0600); e != nil {
		t.Fatalf("overwrite write: %v", e)
	}
	raw, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(raw), `"new"`) {
		t.Fatalf("overwrite on Windows failed: %v %s", e, string(raw))
	}
	// 20 并发写同一状态文件：最终必须是完整合法 JSON（某一次写入的内容），不能交错损坏。
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			payload := map[string]any{"writer": n, "blob": strings.Repeat("abcdef0123456789", 200), "index": n}
			if we := durableWriteJSON(path, payload, 0600); we != nil {
				t.Errorf("concurrent write %d: %v", n, we)
			}
		}(i)
	}
	wg.Wait()
	finalRaw, e := os.ReadFile(path)
	if e != nil {
		t.Fatalf("read final: %v", e)
	}
	var got struct {
		Writer int    `json:"writer"`
		Blob   string `json:"blob"`
		Index  int    `json:"index"`
	}
	if e := json.Unmarshal(finalRaw, &got); e != nil {
		t.Fatalf("concurrent write produced corrupt JSON: %v content=%q", e, string(finalRaw))
	}
	if got.Writer < 0 || got.Writer >= 20 || got.Index != got.Writer || len(got.Blob) != 16*200 {
		t.Fatalf("final payload inconsistent: writer=%d index=%d bloblen=%d", got.Writer, got.Index, len(got.Blob))
	}
	// 不应遗留临时文件
	entries, _ := os.ReadDir(dir)
	for _, ent := range entries {
		if strings.Contains(ent.Name(), ".tmp-") {
			t.Fatalf("temp file leaked: %s", ent.Name())
		}
	}
}

func TestBatch6CorruptStateQuarantineAndRecoveredMarkers(t *testing.T) {
	t.Setenv("YANBAN_EMBEDDING_URL", "")
	t.Setenv("YANBAN_LLAMA_EMBED_URL", "")
	t.Setenv("LLAMA_SERVER_URL", "")
	dir := t.TempDir()

	// 1) knowledge.json 截断损坏：status 不崩溃，隔离 .corrupt-<时间戳>，以空状态启动并标 recovered
	ks := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	if e := os.WriteFile(ks.path, []byte(`[{"id":"abcd","name":"断掉的文档"`), 0600); e != nil {
		t.Fatal(e)
	}
	resp := knowledgeCall(t, ks, map[string]any{"action": "status"})
	if resp.Code != 200 {
		t.Fatalf("status on corrupt knowledge must not fail: code=%d body=%s", resp.Code, resp.Body.String())
	}
	var status map[string]any
	if e := json.Unmarshal(resp.Body.Bytes(), &status); e != nil {
		t.Fatalf("decode status: %v", e)
	}
	recFile, _ := status["recovered_file"].(string)
	if status["recovered"] != true || !strings.Contains(recFile, ".corrupt-") || status["documents"].(float64) != 0 {
		t.Fatalf("knowledge corrupt recovery marker wrong: %v", status)
	}
	if _, e := os.Stat(recFile); e != nil {
		t.Fatalf("corrupt knowledge backup missing: %v", e)
	}
	if _, e := os.Stat(ks.path); !os.IsNotExist(e) {
		t.Fatalf("corrupt knowledge should be moved aside: %v", e)
	}
	// 恢复后可继续写入
	if _, _, _, _, e := ks.importLibrary("恢复后.md", "恢复之后重新导入的资料正文内容。", "", ""); e != nil {
		t.Fatalf("import after recovery: %v", e)
	}

	// 2) knowledge-vectors.json 截断损坏：自动隔离重建并标 recovered_files
	vecPath := ks.vectorIndexPath()
	if e := os.WriteFile(vecPath, []byte(`{"version":1,"vectors":{"x":`), 0600); e != nil {
		t.Fatal(e)
	}
	ks2 := &knowledgeStore{path: ks.path}
	resp2 := knowledgeCall(t, ks2, map[string]any{"action": "status"})
	if resp2.Code != 200 {
		t.Fatalf("status on corrupt vectors must not fail: %d %s", resp2.Code, resp2.Body.String())
	}
	var status2 map[string]any
	_ = json.Unmarshal(resp2.Body.Bytes(), &status2)
	if status2["recovered"] != true || !strings.Contains(fmt.Sprint(status2["recovered_file"]), ".corrupt-") {
		t.Fatalf("vectors corrupt recovery marker wrong: %v", status2)
	}

	// 3) connectors-state.json 截断损坏：connector_directory 不崩溃并标 recovered
	connDir := filepath.Join(dir, "conn")
	_ = os.MkdirAll(connDir, 0700)
	connPath := filepath.Join(connDir, "connectors-state.json")
	if e := os.WriteFile(connPath, []byte(`{"github":{"enabled":true,"values":{`), 0600); e != nil {
		t.Fatal(e)
	}
	cs := &connectorStore{path: connPath, getenv: func(string) string { return "" }}
	eco := newEcosystemService(connDir, &expertStore{path: filepath.Join(connDir, "experts-state.json")}, cs,
		&knowledgeStore{path: filepath.Join(connDir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(connDir, "skills")})
	connRes := mustEcoAction(t, eco, "connector_directory", `{}`)
	if connRes["recovered"] != true || !strings.Contains(fmt.Sprint(connRes["recovered_file"]), ".corrupt-") {
		t.Fatalf("connector corrupt recovery marker wrong: %v", connRes)
	}
	if _, e := os.Stat(fmt.Sprint(connRes["recovered_file"])); e != nil {
		t.Fatalf("connector corrupt backup missing: %v", e)
	}
	if len(asAnySlice(genericJSONMap(connRes)["connectors"])) == 0 {
		t.Fatalf("connector directory should still list builtin connectors")
	}

	// 4) experts-state.json 截断损坏：query_experts 不崩溃，内置专家仍在，标 recovered
	expDir := filepath.Join(dir, "exp")
	_ = os.MkdirAll(expDir, 0700)
	expPath := filepath.Join(expDir, "experts-state.json")
	if e := os.WriteFile(expPath, []byte(`{"custom_experts":{`), 0600); e != nil {
		t.Fatal(e)
	}
	es := &expertStore{path: expPath}
	eco2 := newEcosystemService(expDir, es, &connectorStore{path: filepath.Join(expDir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(expDir, "knowledge.json")}, &skillInstallStore{root: filepath.Join(expDir, "skills")})
	expRes := mustEcoAction(t, eco2, "query_experts", `{}`)
	if expRes["recovered"] != true || !strings.Contains(fmt.Sprint(expRes["recovered_file"]), ".corrupt-") {
		t.Fatalf("experts corrupt recovery marker wrong: %v", expRes)
	}
	if _, e := os.Stat(fmt.Sprint(expRes["recovered_file"])); e != nil {
		t.Fatalf("experts corrupt backup missing: %v", e)
	}
	if len(asAnySlice(genericJSONMap(expRes)["experts"])) == 0 {
		t.Fatalf("builtin experts should remain available after recovery")
	}

	// 5) ecosystem-state.json 截断损坏：snapshot 不崩溃，selection 回到默认并标 recovered
	ecoPath := filepath.Join(expDir, "ecosystem-state.json")
	if e := os.WriteFile(ecoPath, []byte(`{"selection":{"expert_id":"`), 0600); e != nil {
		t.Fatal(e)
	}
	snap := eco2.snapshot()
	if snap["recovered"] != true || !strings.Contains(fmt.Sprint(snap["recovered_file"]), ".corrupt-") {
		t.Fatalf("ecosystem corrupt recovery marker wrong: %v", snap)
	}
	if _, e := os.Stat(fmt.Sprint(snap["recovered_file"])); e != nil {
		t.Fatalf("ecosystem corrupt backup missing: %v", e)
	}
	sel, _ := snap["selection"].(ecosystemSelection)
	if sel.ExpertID != "general" {
		t.Fatalf("ecosystem selection should reset to general: %+v", snap["selection"])
	}

	// 6) team-runs.json 截断损坏：loadTeamRunsLocked 不崩溃，隔离备份并标 recovered
	winDir := filepath.Join(dir, "win")
	_ = os.MkdirAll(winDir, 0700)
	win := &assistantWindows{path: filepath.Join(winDir, "windows.json")}
	if e := os.WriteFile(win.teamRunsPath(), []byte(`{"runs":[{"id":"run1"`), 0600); e != nil {
		t.Fatal(e)
	}
	ledger, e := win.loadTeamRunsLocked()
	if e != nil || len(ledger.Runs) != 0 || !win.teamRunsRecovered || !strings.Contains(win.teamRunsRecoveredFile, ".corrupt-") {
		t.Fatalf("team-runs corrupt recovery wrong: err=%v ledger=%+v recovered=%v file=%q", e, ledger, win.teamRunsRecovered, win.teamRunsRecoveredFile)
	}
	if _, e := os.Stat(win.teamRunsRecoveredFile); e != nil {
		t.Fatalf("team-runs corrupt backup missing: %v", e)
	}

	// 7) 旧格式（字段缺失/新增字段）仍可读：旧 connectors-state 缺少新字段
	legacyDir := filepath.Join(dir, "legacy")
	_ = os.MkdirAll(legacyDir, 0700)
	legacyPath := filepath.Join(legacyDir, "connectors-state.json")
	legacyRaw := `{"github":{"enabled":true,"values":{"username":"octocat"},"secrets":{}}}`
	if e := os.WriteFile(legacyPath, []byte(legacyRaw), 0600); e != nil {
		t.Fatal(e)
	}
	legacyStore := &connectorStore{path: legacyPath, getenv: func(string) string { return "" }}
	all, e := legacyStore.read()
	if e != nil || !all["github"].Enabled || all["github"].Values["username"] != "octocat" || legacyStore.recovered {
		t.Fatalf("legacy state should stay readable: err=%v all=%+v recovered=%v", e, all, legacyStore.recovered)
	}
	t.Logf("recovered_knowledge=%s recovered_ecosystem=%v concurrent20=ok", recFile, snap["recovered"])
}
