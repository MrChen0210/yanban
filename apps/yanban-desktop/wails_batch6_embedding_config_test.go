package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch6EmbeddingConfigPersistProbeAndFallback(t *testing.T) {
	t.Setenv("YANBAN_EMBEDDING_URL", "")
	t.Setenv("YANBAN_LLAMA_EMBED_URL", "")
	t.Setenv("LLAMA_SERVER_URL", "")
	t.Setenv("YANBAN_EMBEDDING_MODEL", "")
	fail := false
	srv, calls, _ := newMockEmbeddingServer(t, &fail)
	defer srv.Close()
	eco, experts, connectors, ks, skills, dir := newTestEcosystem(t)

	// list_actions 目录登记（room controller 的 list_actions 会合并 eco.actions()）
	found := false
	for _, m := range eco.actions() {
		if fmt.Sprint(m["name"]) == "embedding_config" && fmt.Sprint(m["availability"]) == "implemented" {
			found = true
		}
	}
	if !found {
		t.Fatalf("list_actions missing implemented embedding_config: %v", eco.actions())
	}

	// 校验错误人话返回
	if _, e := ecoAction(t, eco, "embedding_config", `{"enabled":true}`); e == nil || !strings.Contains(e.Error(), "endpoint") {
		t.Fatalf("enabled without endpoint should fail explicitly: %v", e)
	}
	if _, e := ecoAction(t, eco, "embedding_config", `{"endpoint":"ftp://bad.example/v1","enabled":true}`); e == nil || !strings.Contains(e.Error(), "http/https") {
		t.Fatalf("invalid endpoint scheme should fail explicitly: %v", e)
	}
	if _, e := ecoAction(t, eco, "embedding_config", `{"endpoint":"http://user:pass@127.0.0.1:1/v1/embeddings","enabled":true}`); e == nil || !strings.Contains(e.Error(), "用户名") {
		t.Fatalf("endpoint with userinfo should fail explicitly: %v", e)
	}

	// 1) 保存配置并真实探测成功
	res := mustEcoAction(t, eco, "embedding_config", mustJSONString(map[string]any{
		"endpoint": srv.URL, "model": "mock-embed", "enabled": true, "timeout_seconds": 3,
	}))
	probe, _ := res["probe"].(map[string]any)
	if res["saved"] != true || res["configured"] != true || res["enabled"] != true || res["effective_enabled"] != true ||
		res["semantic_mode"] != "local_embedding_hybrid" || res["semantic_vector_enabled"] != true {
		t.Fatalf("embedding config success result wrong: %v", res)
	}
	probeErr := ""
	if ev, has := probe["error"]; has && ev != nil {
		probeErr = fmt.Sprint(ev)
	}
	if probe["ok"] != true || probeErr != "" || fmt.Sprint(probe["endpoint"]) != srv.URL+"/v1/embeddings" {
		t.Fatalf("probe result wrong: %v", probe)
	}
	if dim, _ := probe["dim"].(float64); dim != 3 {
		t.Fatalf("probe dim want 3 got %v", probe["dim"])
	}
	if calls() == 0 {
		t.Fatalf("probe did not hit mock embedding server")
	}
	cfgPath := filepath.Join(dir, "embedding-config.json")
	rawCfg, re := os.ReadFile(cfgPath)
	if re != nil || !strings.Contains(string(rawCfg), "mock-embed") || !strings.Contains(string(rawCfg), `"enabled":true`) {
		t.Fatalf("embedding-config.json not persisted: err=%v content=%s", re, string(rawCfg))
	}

	// 2) 配置驱动知识库真向量检索：字面不同查询命中
	doc, _, _, _, ie := ks.importLibrary("地下水.md", "地下水中氟元素超标，长期饮用会致病。", "", "")
	if ie != nil || doc.ID == "" || doc.Status != "ready" {
		t.Fatalf("import library: %v doc=%+v", ie, doc)
	}
	searchRes := mustEcoAction(t, eco, "search_library_hits", mustJSONString(map[string]any{
		"query": "饮用水里的微量元素有什么健康风险", "limit": 3,
	}))
	var searchGeneric map[string]any
	_ = json.Unmarshal([]byte(mustJSONString(searchRes)), &searchGeneric)
	hits := asAnySlice(searchGeneric["hits"])
	if len(hits) == 0 || searchGeneric["semantic_mode"] != "local_embedding_hybrid" {
		t.Fatalf("embedding config did not drive library search: %v", searchRes)
	}
	hit0, _ := hits[0].(map[string]any)
	if fmt.Sprint(hit0["doc_id"]) != doc.ID || hit0["embedding_score"] == nil {
		t.Fatalf("semantic hit mismatch: %v", hit0)
	}

	// 3) 重启一致：新 store/ecosystem 读同一目录，读回配置并重新探测成功
	ks2 := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	eco2 := newEcosystemService(dir, experts, connectors, ks2, skills)
	readRes := mustEcoAction(t, eco2, "embedding_config", `{}`)
	rp, _ := readRes["probe"].(map[string]any)
	if readRes["configured"] != true || readRes["endpoint"] != srv.URL || readRes["model"] != "mock-embed" ||
		readRes["enabled"] != true || readRes["effective_enabled"] != true || readRes["semantic_mode"] != "local_embedding_hybrid" || rp["ok"] != true {
		t.Fatalf("restart read inconsistent: %v", readRes)
	}
	statusResp := knowledgeCall(t, ks2, map[string]any{"action": "status"})
	if statusResp.Code != 200 || !strings.Contains(statusResp.Body.String(), `"semantic_mode":"local_embedding_hybrid"`) {
		t.Fatalf("knowledge status after restart not embedding mode: code=%d body=%s", statusResp.Code, statusResp.Body.String())
	}

	// 兼容旧格式（缺 version 字段）：仍可读、按启用处理并探测
	if we := os.WriteFile(cfgPath, []byte(fmt.Sprintf(`{"endpoint":%q,"model":"mock-embed","enabled":true}`, srv.URL)), 0600); we != nil {
		t.Fatalf("write old-format config: %v", we)
	}
	oldRead := mustEcoAction(t, eco2, "embedding_config", `{}`)
	if oldRead["configured"] != true || oldRead["effective_enabled"] != true || oldRead["semantic_mode"] != "local_embedding_hybrid" {
		t.Fatalf("old-format config should stay readable: %v", oldRead)
	}
	// 恢复带 version 持久化文件
	res = mustEcoAction(t, eco2, "embedding_config", mustJSONString(map[string]any{
		"endpoint": srv.URL, "model": "mock-embed", "enabled": true, "timeout_seconds": 3,
	}))
	if res["effective_enabled"] != true {
		t.Fatalf("re-save before failure test failed: %v", res)
	}

	// 4) 探测失败：如实返回 probe.ok=false、effective_enabled=false、回退 TF-IDF，不假装启用
	fail = true
	failRes := mustEcoAction(t, eco2, "embedding_config", mustJSONString(map[string]any{
		"endpoint": srv.URL, "model": "mock-embed", "enabled": true, "timeout_seconds": 2,
	}))
	fp, _ := failRes["probe"].(map[string]any)
	if fp["ok"] != false || fmt.Sprint(fp["error"]) == "" || failRes["effective_enabled"] != false ||
		failRes["semantic_mode"] != "local_tfidf_synonym" || failRes["semantic_vector_enabled"] != false ||
		failRes["fallback"] != true || failRes["saved"] != true || failRes["enabled"] != true {
		t.Fatalf("probe failure must fallback honestly: %v", failRes)
	}
	if fmt.Sprint(failRes["semantic_error"]) == "" && fmt.Sprint(failRes["semantic_note"]) == "" {
		t.Fatalf("probe failure missing semantic error/note: %v", failRes)
	}
	// 新 store 状态接口也应自动回退且不假称启用
	ks3 := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	st3 := knowledgeCall(t, ks3, map[string]any{"action": "status"})
	if st3.Code != 200 || !strings.Contains(st3.Body.String(), `"semantic_mode":"local_tfidf_synonym"`) || !strings.Contains(st3.Body.String(), `"semantic_vector_enabled":false`) {
		t.Fatalf("status after probe failure should fallback TF-IDF: code=%d body=%s", st3.Code, st3.Body.String())
	}

	// 5) 显式停用：不再请求 embedding 服务，重启仍停用，semantic_mode=Tfidf
	fail = false
	beforeCalls := calls()
	disabled := mustEcoAction(t, eco2, "embedding_config", `{"enabled":false}`)
	dp, _ := disabled["probe"].(map[string]any)
	if disabled["enabled"] != false || disabled["effective_enabled"] != false || disabled["semantic_mode"] != "local_tfidf_synonym" || dp["attempted"] != false {
		t.Fatalf("disabled config result wrong: %v", disabled)
	}
	if calls() != beforeCalls {
		t.Fatalf("disabled config must not call embedding server: before=%d after=%d", beforeCalls, calls())
	}
	ks4 := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	eco4 := newEcosystemService(dir, experts, connectors, ks4, skills)
	disRead := mustEcoAction(t, eco4, "embedding_config", `{}`)
	if disRead["configured"] != true || disRead["enabled"] != false || disRead["effective_enabled"] != false || disRead["semantic_mode"] != "local_tfidf_synonym" {
		t.Fatalf("disabled config not persistent across restart: %v", disRead)
	}
	st4 := knowledgeCall(t, ks4, map[string]any{"action": "status"})
	if st4.Code != 200 || !strings.Contains(st4.Body.String(), `"semantic_mode":"local_tfidf_synonym"`) {
		t.Fatalf("disabled config status not fallback: %s", st4.Body.String())
	}

	// 6) 配置文件损坏：隔离 .corrupt-<时间戳>，按空配置恢复并标 recovered，不崩溃
	if we := os.WriteFile(cfgPath, []byte(`{"version":1,"endpoint":`), 0600); we != nil {
		t.Fatalf("truncate config: %v", we)
	}
	rec := mustEcoAction(t, eco4, "embedding_config", `{}`)
	if rec["recovered"] != true || !strings.Contains(fmt.Sprint(rec["recovered_file"]), ".corrupt-") || rec["configured"] != false || rec["enabled"] != false || rec["semantic_mode"] != "local_tfidf_synonym" {
		t.Fatalf("corrupt config recovery wrong: %v", rec)
	}
	backup := fmt.Sprint(rec["recovered_file"])
	if _, e := os.Stat(backup); e != nil {
		t.Fatalf("corrupt backup missing %s: %v", backup, e)
	}
	if _, e := os.Stat(cfgPath); !os.IsNotExist(e) {
		t.Fatalf("corrupt config should be moved away, stat err=%v", e)
	}
	// 隔离后可正常重新保存并探测
	again := mustEcoAction(t, eco4, "embedding_config", mustJSONString(map[string]any{
		"endpoint": srv.URL, "model": "mock-embed", "enabled": true, "timeout_seconds": 2,
	}))
	if again["recovered"] != true || again["effective_enabled"] != true || again["semantic_mode"] != "local_embedding_hybrid" {
		t.Fatalf("resave after corrupt recovery failed: %v", again)
	}
	t.Logf("embedding_config probe_ok=%v dim=%v fallback_ok=true disabled_ok=true recovered_file=%s", probe["ok"], probe["dim"], backup)
}

func asAnySlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}
