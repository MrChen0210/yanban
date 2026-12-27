package main

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// TestKnowledgeHybridSemanticLiteralDifferent 证明：查询与正文没有完整字面重合，
// 靠本地 TF-IDF + 领域同义/概念扩展仍可命中语义相近的文档；入库/重启/删除真落盘。
func TestKnowledgeHybridSemanticLiteralDifferent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.json")
	s := &knowledgeStore{path: path}
	importText := func(name, text string) knowledgeDoc {
		t.Helper()
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": name,
			"data_base64": base64.StdEncoding.EncodeToString([]byte(text))})
		var resp struct {
			Document knowledgeDoc `json:"document"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Document.ID == "" {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
		return resp.Document
	}
	docText := "高氟地下水富集机制与健康风险评估：浅层含水层氟化物浓度升高，长期摄入可能损伤骨骼与牙齿。"
	docFluoride := importText("氟研究报告.txt", docText)
	_ = importText("交通规划.txt", "城市交通拥堵治理与公共交通线路规划，包含地铁接驳与停车管理。")

	query := "饮用水里元素过多会带来哪些危害"
	// 确认查询与目标正文没有完整关键词字面重合（仅单字「水」等偶然相同）
	for _, phrase := range []string{"饮用水", "元素", "过多", "危害", "带来"} {
		if strings.Contains(docText, phrase) {
			t.Fatalf("test precondition broken: %q appears literally in doc", phrase)
		}
	}
	w := knowledgeCall(t, s, map[string]any{"action": "search", "query": query})
	var resp struct {
		Engine            string         `json:"engine"`
		SemanticAvailable bool           `json:"semantic_available"`
		SemanticMode      string         `json:"semantic_mode"`
		SemanticNote      string         `json:"semantic_note"`
		Hits              []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || w.Code != 200 {
		t.Fatalf("search: %d %s", w.Code, w.Body)
	}
	if resp.Engine != "hybrid" || !resp.SemanticAvailable || resp.SemanticMode != "local_tfidf_synonym" || resp.SemanticNote == "" {
		t.Fatalf("meta wrong: %s", w.Body)
	}
	if len(resp.Hits) == 0 || resp.Hits[0].DocName != "氟研究报告.txt" || (resp.Hits[0].Match != "semantic" && resp.Hits[0].Match != "hybrid") {
		t.Fatalf("semantic match missing or wrong order: %s", w.Body)
	}
	if resp.Hits[0].SemanticScore <= 0 {
		t.Fatalf("semantic score not positive: %+v", resp.Hits[0])
	}
	for _, h := range resp.Hits {
		if h.DocName == "交通规划.txt" {
			t.Fatalf("unrelated doc should not be recalled: %s", w.Body)
		}
	}
	// 不相关查询不假召回
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "量子计算机硬件架构"})
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) != 0 {
		t.Fatalf("unrelated query false positive: %s", w.Body)
	}
	// ask 引用也走混合检索并带引擎说明
	w = knowledgeCall(t, s, map[string]any{"action": "ask", "question": query})
	var ask struct {
		Engine    string         `json:"engine"`
		Citations []knowledgeHit `json:"citations"`
	}
	if json.Unmarshal(w.Body.Bytes(), &ask) != nil || ask.Engine != "hybrid" || len(ask.Citations) == 0 || ask.Citations[0].DocName != "氟研究报告.txt" {
		t.Fatalf("ask hybrid: %s", w.Body)
	}
	// 重启（新 store 实例读同一 knowledge.json）仍可命中 → 入库/索引来自真落盘
	s2 := &knowledgeStore{path: path}
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": query})
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) == 0 || resp.Hits[0].DocName != "氟研究报告.txt" {
		t.Fatalf("after reload: %s", w.Body)
	}
	// 删除目标文档后不再命中，且再次重启仍为空（删除真落盘）
	if w = knowledgeCall(t, s2, map[string]any{"action": "delete", "id": docFluoride.ID}); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": query})
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) != 0 {
		t.Fatalf("deleted doc still hit: %s", w.Body)
	}
	s3 := &knowledgeStore{path: path}
	w = knowledgeCall(t, s3, map[string]any{"action": "search", "query": query})
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) != 0 {
		t.Fatalf("deleted doc resurrected after reload: %s", w.Body)
	}
}

// TestKnowledgeLibrarySearchUsesHybrid 验证 ecosystem search_library_hits 也走混合引擎。
func TestKnowledgeLibrarySearchUsesHybrid(t *testing.T) {
	dir := t.TempDir()
	ks := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	eco := newEcosystemService(dir, &expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors.json"), getenv: func(string) string { return "" }}, ks, &skillInstallStore{root: filepath.Join(dir, "skills")})
	out := mustEcoAction(t, eco, "import_library_item", mustJSONString(map[string]any{
		"name": "water.txt", "text": "高氟地下水富集机制与健康风险评估：浅层含水层氟化物浓度升高。",
	}))
	if out["status"] != "imported" {
		t.Fatalf("import library failed: %v", out)
	}
	res := mustEcoAction(t, eco, "search_library_hits", mustJSONString(map[string]any{"query": "饮用水里元素过多会带来哪些危害"}))
	if res["engine"] != "hybrid" || res["semantic_mode"] != "local_tfidf_synonym" || res["count"].(int) == 0 {
		t.Fatalf("library search not hybrid: %v", res)
	}
}
