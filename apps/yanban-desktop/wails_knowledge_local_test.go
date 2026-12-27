package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本地 1.3.24 知识库分类/实体/记忆/迁移测试，适配合并后存储
// （文档体服务器数组格式 + knowledge-meta.json sidecar）。

func TestKnowledgeCategoriesTagsAndFilter(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	imp := func(name, content string, extra map[string]any) map[string]any {
		body := map[string]any{"action": "import", "name": name,
			"data_base64": base64.StdEncoding.EncodeToString([]byte(content))}
		for k, v := range extra {
			body[k] = v
		}
		w := knowledgeCall(t, s, body)
		if w.Code != 200 {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
		var resp map[string]any
		if json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("import decode: %s", w.Body)
		}
		return resp
	}
	// 自动分类：实验记录类关键词
	r1 := imp("土壤浸提实验记录.txt", strings.Repeat("土壤浸提实验记录样品氟含量测定。", 10), nil)
	if r1["auto_category"] != true || r1["category_name"] != "实验记录" {
		t.Fatalf("auto category = %v", r1)
	}
	doc1 := r1["document"].(map[string]any)
	if len(doc1["entities"].([]any)) == 0 || doc1["summary"] == "" {
		t.Fatalf("entities/summary missing: %v", doc1)
	}
	// 显式分类 + 标签
	w := knowledgeCall(t, s, map[string]any{"action": "categories"})
	var cats struct {
		Categories []knowledgeCategoryView `json:"categories"`
	}
	if json.Unmarshal(w.Body.Bytes(), &cats) != nil || len(cats.Categories) != 4 {
		t.Fatalf("categories: %s", w.Body) // 3 默认 + 未分类
	}
	var paperID string
	for _, c := range cats.Categories {
		if c.Name == "论文文献" {
			paperID = c.ID
		}
	}
	r2 := imp("地下水氟论文.txt", strings.Repeat("地下水氟含量超标与除氟吸附研究。", 10),
		map[string]any{"category_id": paperID, "tags": []string{"氟", "地下水", "氟"}})
	doc2 := r2["document"].(map[string]any)
	if doc2["category_id"] != paperID || len(doc2["tags"].([]any)) != 2 {
		t.Fatalf("explicit category/tags = %v", doc2)
	}
	// 按分类过滤搜索：只搜实验记录，不应命中论文
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "氟含量",
		"category_id": doc1["category_id"]})
	var sr struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 {
		t.Fatalf("filtered search: %s", w.Body)
	}
	for _, h := range sr.Hits {
		if h.CategoryName != "实验记录" {
			t.Fatalf("filter leaked: %+v", h)
		}
	}
	// 按标签过滤 + update_doc 改分类
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "除氟", "tag": "地下水"})
	_ = json.Unmarshal(w.Body.Bytes(), &sr)
	if len(sr.Hits) == 0 || sr.Hits[0].DocName != "地下水氟论文.txt" {
		t.Fatalf("tag search: %s", w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "update_doc", "id": doc2["id"],
		"category_id": "none", "tags": []string{"已归档"}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "已归档") {
		t.Fatalf("update_doc: %d %s", w.Code, w.Body)
	}
	// 新建/删除分类：删除后文档回未分类
	w = knowledgeCall(t, s, map[string]any{"action": "category_create", "name": "竞赛资料"})
	var created struct {
		Category knowledgeCategory `json:"category"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &created) != nil {
		t.Fatalf("category_create: %d %s", w.Code, w.Body)
	}
	if w = knowledgeCall(t, s, map[string]any{"action": "category_create", "name": "竞赛资料"}); w.Code != 409 {
		t.Fatalf("duplicate category: %d", w.Code)
	}
	_ = knowledgeCall(t, s, map[string]any{"action": "update_doc", "id": doc1["id"],
		"category_id": created.Category.ID})
	w = knowledgeCall(t, s, map[string]any{"action": "category_delete", "id": created.Category.ID})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"moved_to_uncategorized":1`) {
		t.Fatalf("category_delete: %d %s", w.Code, w.Body)
	}
	// overview 真计数
	w = knowledgeCall(t, s, map[string]any{"action": "overview"})
	var ov map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &ov)
	if ov["documents"] != float64(2) || ov["entities"].(float64) == 0 {
		t.Fatalf("overview = %v", ov)
	}
}

func TestKnowledgeEntityGraphExpansion(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	imp := func(name, content string) {
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": name,
			"data_base64": base64.StdEncoding.EncodeToString([]byte(content))})
		if w.Code != 200 {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
	}
	// A 把 地下水氟 与 吸附除氟 绑在同块共现；B 只写吸附除氟、不含查询词组合
	imp("A.txt", strings.Repeat("地下水氟超标时常用吸附除氟工艺处理，吸附除氟效果稳定。", 8))
	imp("B.txt", strings.Repeat("吸附除氟材料再生方法与吸附除氟容量衰减分析。", 8))
	imp("C.txt", strings.Repeat("完全无关的烹饪菜谱与园艺种植技巧分享。", 8))
	search := func(mode string) []knowledgeHit {
		w := knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水氟", "mode": mode, "limit": 20})
		var sr struct {
			Hits []knowledgeHit `json:"hits"`
		}
		if json.Unmarshal(w.Body.Bytes(), &sr) != nil {
			t.Fatalf("search decode: %s", w.Body)
		}
		return sr.Hits
	}
	hybrid := search("hybrid")
	var viaB bool
	for _, h := range hybrid {
		if h.DocName == "B.txt" && strings.Contains(h.Via, "实体关联") {
			viaB = true
		}
		if h.DocName == "C.txt" {
			t.Fatalf("unrelated doc in hybrid hits: %+v", hybrid)
		}
	}
	if len(hybrid) == 0 || hybrid[0].DocName != "A.txt" || !viaB {
		t.Fatalf("hybrid expansion = %+v", hybrid)
	}
	// graph 动作：节点/边真实存在
	w := knowledgeCall(t, s, map[string]any{"action": "graph"})
	var g struct {
		Nodes []map[string]any `json:"nodes"`
		Edges []map[string]any `json:"edges"`
	}
	if json.Unmarshal(w.Body.Bytes(), &g) != nil || len(g.Nodes) == 0 || len(g.Edges) == 0 {
		t.Fatalf("graph: %s", w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "organize"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "documents_reindexed") {
		t.Fatalf("organize: %d %s", w.Code, w.Body)
	}
}

func TestKnowledgeMemoriesDedupAndRecall(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	add := func(text string) map[string]any {
		w := knowledgeCall(t, s, map[string]any{"action": "memory_add", "text": text})
		if w.Code != 200 {
			t.Fatalf("memory_add: %d %s", w.Code, w.Body)
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		return resp
	}
	r := add("主人研究方向是水文地球化学，重点地下水氟")
	if r["merged"] != false {
		t.Fatalf("first memory merged=%v", r)
	}
	// 高度相似 -> 合并更新而非新增
	r = add("主人研究方向是水文地球化学，重点地下水氟问题")
	if r["merged"] != true {
		t.Fatalf("similar memory not merged: %v", r)
	}
	add("实验样品编号 ZK01 到 ZK10，冷冻保存")
	w := knowledgeCall(t, s, map[string]any{"action": "memory_list"})
	var list struct {
		Memories []knowledgeMemory `json:"memories"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list.Memories) != 2 {
		t.Fatalf("memories = %+v", list.Memories)
	}
	// 搜索同时召回记忆；ask 的 prompt_context 带记忆
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水氟"})
	if !strings.Contains(w.Body.String(), `"memories"`) ||
		!strings.Contains(w.Body.String(), "水文地球化学") {
		t.Fatalf("search memories: %s", w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "ask", "question": "地下水氟研究方向"})
	if !strings.Contains(w.Body.String(), "[记忆]") {
		t.Fatalf("ask memories: %s", w.Body)
	}
	// 删除
	id := list.Memories[0].ID
	if w = knowledgeCall(t, s, map[string]any{"action": "memory_delete", "id": id}); w.Code != 200 {
		t.Fatalf("memory_delete: %d %s", w.Code, w.Body)
	}
}

func TestKnowledgeV1StoreMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "knowledge.json")
	// 旧版 v1：纯文档数组
	old := []knowledgeDoc{{
		ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "旧论文.txt", Kind: "text",
		Status: "ready", ChunkCount: 1, Chars: 20, Created: 1,
		Chunks: []knowledgeChunk{{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:0",
			DocID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Index: 0,
			Text: strings.Repeat("地下水氟含量超标研究。", 5)}},
	}}
	raw, _ := json.Marshal(old)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s := &knowledgeStore{path: path}
	w := knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水氟"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "旧论文.txt") {
		t.Fatalf("v1 search: %d %s", w.Code, w.Body)
	}
	// 写入后落 v2 信封且旧文档不丢
	_ = knowledgeCall(t, s, map[string]any{"action": "memory_add", "text": "迁移测试记忆条目"})
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "旧论文.txt") {
		t.Fatalf("v2 envelope: %v %s", err, data)
	}
	meta, merr := os.ReadFile(filepath.Join(dir, "knowledge-meta.json"))
	if merr != nil || !strings.Contains(string(meta), "迁移测试记忆条目") {
		t.Fatalf("meta sidecar: %v %s", merr, meta)
	}
}
