package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func mockEmbeddingVector(text string) []float64 {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "报销"), strings.Contains(low, "发票"), strings.Contains(low, "审批单"):
		return []float64{0.98, 0.20, 0.0}
	case strings.Contains(low, "差旅"), strings.Contains(low, "走账"):
		return []float64{0.96, 0.28, 0.0}
	case strings.Contains(low, "采购"), strings.Contains(low, "合同"):
		return []float64{0.0, 1.0, 0.0}
	case strings.Contains(low, "氟"), strings.Contains(low, "地下水"), strings.Contains(low, "饮用水"), strings.Contains(low, "危害"), strings.Contains(low, "元素"):
		return []float64{0.0, 0.0, 1.0}
	default:
		return []float64{0.10, 0.10, 0.98}
	}
}

func newMockEmbeddingServer(t *testing.T, fail *bool) (*httptest.Server, func() int, func() []string) {
	t.Helper()
	var mu sync.Mutex
	calls := 0
	var inputs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		shouldFail := fail != nil && *fail
		mu.Unlock()
		if shouldFail {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":"mock embedding unavailable"}`)
			return
		}
		var req struct {
			Model string          `json:"model"`
			Input json.RawMessage `json:"input"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"bad json"}`)
			return
		}
		var texts []string
		if len(req.Input) > 0 && req.Input[0] == '[' {
			_ = json.Unmarshal(req.Input, &texts)
		} else {
			var one string
			_ = json.Unmarshal(req.Input, &one)
			texts = []string{one}
		}
		mu.Lock()
		calls++
		inputs = append(inputs, texts...)
		mu.Unlock()
		type item struct {
			Object    string    `json:"object"`
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		}
		data := make([]item, 0, len(texts))
		for i, tx := range texts {
			data = append(data, item{Object: "embedding", Index: i, Embedding: mockEmbeddingVector(tx)})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "model": req.Model, "data": data})
	}))
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, inputs...)
	}
}

func readVectorFileForTest(t *testing.T, s *knowledgeStore) knowledgeVectorIndex {
	t.Helper()
	idx, e := s.readVectorIndexLocked()
	if e != nil {
		t.Fatalf("read vector index: %v", e)
	}
	return idx
}

func TestKnowledgeLocalEmbeddingActiveModeAndDeletionConsistency(t *testing.T) {
	fail := false
	srv, calls, inputs := newMockEmbeddingServer(t, &fail)
	defer srv.Close()
	t.Setenv("YANBAN_EMBEDDING_URL", srv.URL+"/v1/embeddings")
	t.Setenv("YANBAN_EMBEDDING_MODEL", "mock-embed")

	dir := t.TempDir()
	path := filepath.Join(dir, "knowledge.json")
	s := &knowledgeStore{path: path}
	importDoc := func(store *knowledgeStore, name, text string) (knowledgeDoc, map[string]any) {
		t.Helper()
		w := knowledgeCall(t, store, map[string]any{"action": "import", "name": name,
			"data_base64": base64.StdEncoding.EncodeToString([]byte(text))})
		var resp map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
		var structured struct {
			Document knowledgeDoc `json:"document"`
			SemanticMode string `json:"semantic_mode"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &structured)
		if structured.Document.ID == "" {
			t.Fatalf("import missing doc: %s", w.Body)
		}
		if all, e := store.read(); e == nil {
			for _, d := range all {
				if d.ID == structured.Document.ID {
					structured.Document.Chunks = d.Chunks
					structured.Document.ChunkCount = d.ChunkCount
					break
				}
			}
		}
		return structured.Document, resp
	}

	doc1Text := "本季度财务报销流程需附电子发票与审批单，财务部门复核后统一付款。"
	doc1, resp1 := importDoc(s, "报销制度.txt", doc1Text)
	if resp1["semantic_mode"] != knowledgeSemanticModeEmbedding || resp1["semantic_vector_enabled"] != true || resp1["semantic_model"] != "mock-embed" {
		t.Fatalf("active embedding import meta wrong: %s", mustJSONString(resp1))
	}
	if int(resp1["semantic_indexed_chunks"].(float64)) != len(doc1.Chunks) || len(doc1.Chunks) == 0 {
		t.Fatalf("indexed chunks mismatch: %v chunks=%d", resp1["semantic_indexed_chunks"], len(doc1.Chunks))
	}
	idx := readVectorFileForTest(t, s)
	if _, ok := idx.Vectors[doc1.Chunks[0].ID]; !ok || idx.Dim != 3 || idx.Model != "mock-embed" {
		t.Fatalf("vector file missing doc1 vector: model=%s dim=%d vectors=%d", idx.Model, idx.Dim, len(idx.Vectors))
	}
	norm := 0.0
	for _, x := range idx.Vectors[doc1.Chunks[0].ID] {
		norm += float64(x) * float64(x)
	}
	if math.Abs(math.Sqrt(norm)-1) > 1e-3 {
		t.Fatalf("stored vector not unit normalized: norm=%f", norm)
	}

	// 入库增量：追加 doc2 只应为 doc2 的新块计算向量，不重算 doc1。
	callsBefore := calls()
	inputsBefore := len(inputs())
	doc2Text := "设备采购合同需明确交付周期、验收标准与违约责任。"
	doc2, _ := importDoc(s, "采购合同.txt", doc2Text)
	newInputs := inputs()[inputsBefore:]
	if calls()-callsBefore != len(doc2.Chunks) {
		t.Fatalf("incremental embed calls=%d want=%d", calls()-callsBefore, len(doc2.Chunks))
	}
	joinedInputs := strings.Join(newInputs, "|")
	if strings.Contains(joinedInputs, "财务报销流程") {
		t.Fatalf("doc1 was re-embedded on incremental import: %v", newInputs)
	}
	idx = readVectorFileForTest(t, s)
	if _, ok := idx.Vectors[doc2.Chunks[0].ID]; !ok || len(idx.Vectors) != 2 {
		t.Fatalf("vector file after incremental import wrong: len=%d", len(idx.Vectors))
	}

	// 字面不同查询：先证明第四批 TF-IDF/同义扩展单独无法命中（词面/同义簇均无交集），
	// 再证明本地真向量模式可召回目标文档。
	all, e := s.read()
	if e != nil {
		t.Fatalf("read knowledge: %v", e)
	}
	query := "差旅费如何走账"
	baseHits := knowledgeSearch(all, query, 10)
	if len(baseHits) != 0 {
		t.Fatalf("precondition broken: lexical/TFIDF fallback already hits: %+v", baseHits)
	}
	w := knowledgeCall(t, s, map[string]any{"action": "search", "query": query})
	var sr struct {
		Engine            string         `json:"engine"`
		SemanticAvailable bool           `json:"semantic_available"`
		SemanticMode      string         `json:"semantic_mode"`
		SemanticVector    string         `json:"semantic_vector"`
		VectorEnabled     bool           `json:"semantic_vector_enabled"`
		SemanticModel     string         `json:"semantic_model"`
		IndexedChunks     int            `json:"semantic_indexed_chunks"`
		Hits              []knowledgeHit `json:"hits"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil {
		t.Fatalf("active search: %d %s", w.Code, w.Body)
	}
	if sr.Engine != "hybrid" || !sr.SemanticAvailable || sr.SemanticMode != knowledgeSemanticModeEmbedding || !sr.VectorEnabled || sr.SemanticModel != "mock-embed" || sr.IndexedChunks != 2 {
		t.Fatalf("active search meta wrong: %s", w.Body)
	}
	if len(sr.Hits) != 1 || sr.Hits[0].DocName != "报销制度.txt" || sr.Hits[0].Match != "semantic" || sr.Hits[0].EmbeddingScore <= 0 || sr.Hits[0].SemanticScore <= 0 {
		t.Fatalf("active vector semantic hit wrong: %+v", sr.Hits)
	}

	// 删除 doc1：向量文件同步删除对应块，doc2 保留；查询不再召回 doc1，重启后仍一致。
	if w := knowledgeCall(t, s, map[string]any{"action": "delete", "id": doc1.ID}); w.Code != 200 {
		t.Fatalf("delete doc1: %d %s", w.Code, w.Body)
	}
	idx = readVectorFileForTest(t, s)
	if _, ok := idx.Vectors[doc1.Chunks[0].ID]; ok {
		t.Fatalf("deleted doc1 vector remained in index")
	}
	if _, ok := idx.Vectors[doc2.Chunks[0].ID]; !ok || len(idx.Vectors) != 1 {
		t.Fatalf("doc2 vector lost after deleting doc1: len=%d", len(idx.Vectors))
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": query})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) != 0 {
		t.Fatalf("deleted doc1 was recalled by vector search: %s", w.Body)
	}
	// 重启（新 store 读同一知识库与向量文件）后 doc1 不复活，doc2 仍可通过向量检索命中。
	s2 := &knowledgeStore{path: path}
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": query})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) != 0 || sr.SemanticMode != knowledgeSemanticModeEmbedding {
		t.Fatalf("deleted doc resurrected after reload: %s", w.Body)
	}
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": "采购合同注意事项"})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].DocName != "采购合同.txt" || !sr.VectorEnabled {
		t.Fatalf("doc2 vector search after reload failed: %s", w.Body)
	}
	t.Logf("embedding_active_indexed_chunks=%d active_search_hits=%d embedding_calls=%d vector_file=%s", len(idx.Vectors), len(sr.Hits), calls(), filepath.Base(s.vectorIndexPath()))
}

func TestKnowledgeEmbeddingFallbackWhenUnavailable(t *testing.T) {
	// 1) 服务显式配置但持续返回 500 → 导入/搜索自动回退第四批 TF-IDF 混合检索并如实标注。
	fail := true
	srv, _, _ := newMockEmbeddingServer(t, &fail)
	defer srv.Close()
	t.Setenv("YANBAN_EMBEDDING_URL", srv.URL+"/v1/embeddings")
	t.Setenv("YANBAN_EMBEDDING_MODEL", "mock-embed")
	dir := t.TempDir()
	path := filepath.Join(dir, "knowledge.json")
	s := &knowledgeStore{path: path}
	doc := "高氟地下水富集机制与健康风险评估：浅层含水层氟化物浓度升高，长期摄入可能损伤骨骼与牙齿。"
	w := knowledgeCall(t, s, map[string]any{"action": "import", "name": "氟研究报告.txt",
		"data_base64": base64.StdEncoding.EncodeToString([]byte(doc))})
	var resp map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatalf("fallback import: %d %s", w.Code, w.Body)
	}
	if resp["semantic_mode"] != knowledgeSemanticMode && resp["semantic_mode"] != knowledgeSemanticModeEmbedding {
		t.Fatalf("unexpected fallback import mode: %v", resp["semantic_mode"])
	}
	// 导入时探测失败，语义模式必须是 TF-IDF 回退且带原因，不假称真向量生效。
	if resp["semantic_mode"] != knowledgeSemanticMode || resp["semantic_vector_enabled"] != false || resp["semantic_error"] == nil || resp["semantic_error"] == "" {
		t.Fatalf("unavailable embedding must fallback honestly: %s", w.Body)
	}
	if _, e := os.Stat(s.vectorIndexPath()); e == nil {
		t.Fatalf("fallback mode should not write vector index file")
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "饮用水里元素过多会带来哪些危害"})
	var sr struct {
		SemanticMode  string         `json:"semantic_mode"`
		VectorEnabled bool           `json:"semantic_vector_enabled"`
		SemanticError string         `json:"semantic_error"`
		SemanticNote  string         `json:"semantic_note"`
		Hits          []knowledgeHit `json:"hits"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil {
		t.Fatalf("fallback search: %d %s", w.Code, w.Body)
	}
	if sr.SemanticMode != knowledgeSemanticMode || sr.VectorEnabled || sr.SemanticError == "" || !strings.Contains(sr.SemanticNote, "回退") {
		t.Fatalf("fallback search meta wrong: %s", w.Body)
	}
	if len(sr.Hits) == 0 || sr.Hits[0].DocName != "氟研究报告.txt" || (sr.Hits[0].Match != "semantic" && sr.Hits[0].Match != "hybrid") {
		t.Fatalf("fallback TF-IDF synonym search failed: %s", w.Body)
	}
	// status 同样如实标注当前回退模式。
	w = knowledgeCall(t, s, map[string]any{"action": "status"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"semantic_mode":"local_tfidf_synonym"`) || !strings.Contains(w.Body.String(), `"semantic_vector_enabled":false`) {
		t.Fatalf("fallback status wrong: %s", w.Body)
	}

	// 2) 先可用（真向量激活并落盘），随后服务宕机/报错 → 查询自动回退 TF-IDF，
	//    不返回假语义结果，meta 标明当前回退原因。
	fail2 := false
	srv2, _, _ := newMockEmbeddingServer(t, &fail2)
	defer srv2.Close()
	dir2 := t.TempDir()
	s2 := &knowledgeStore{path: filepath.Join(dir2, "knowledge.json"), embeddingURL: srv2.URL + "/v1/embeddings", embeddingModel: "mock-embed"}
	w = knowledgeCall(t, s2, map[string]any{"action": "import", "name": "氟研究报告.txt",
		"data_base64": base64.StdEncoding.EncodeToString([]byte(doc))})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"semantic_mode":"local_embedding_hybrid"`) {
		t.Fatalf("active import for fallback switch: %d %s", w.Code, w.Body)
	}
	fail2 = true
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": "饮用水里元素过多会带来哪些危害"})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sr) != nil {
		t.Fatalf("embedding down search: %d %s", w.Code, w.Body)
	}
	if sr.SemanticMode != knowledgeSemanticMode || sr.VectorEnabled || sr.SemanticError == "" || len(sr.Hits) == 0 || sr.Hits[0].DocName != "氟研究报告.txt" {
		t.Fatalf("embedding down should fallback to TF-IDF with honest meta: %s", w.Body)
	}
	if idx, e := s2.readVectorIndexLocked(); e != nil || len(idx.Vectors) != 1 {
		t.Fatalf("persisted vectors should remain on disk for later recovery: %v len=%d", e, len(idx.Vectors))
	}
	t.Logf("fallback_checked mode=%s vector_enabled=%v error=%q", sr.SemanticMode, sr.VectorEnabled, sr.SemanticError)
}