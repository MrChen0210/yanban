package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func knowledgeCall(t *testing.T, s *knowledgeStore, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/migration/knowledge", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

// ---- 测试用 PDF 生成器：真实对象/流结构，带文本层 ----

func pdfStreamObject(dict string, data []byte, compress bool) []byte {
	body := data
	filter := ""
	if compress {
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		_, _ = zw.Write(data)
		_ = zw.Close()
		body = buf.Bytes()
		filter = " /Filter /FlateDecode"
	}
	head := fmt.Sprintf("<< %s /Length %d%s >>\nstream\n", dict, len(body), filter)
	return append(append([]byte(head), body...), []byte("\nendstream")...)
}

func buildTestPDF(objects map[int][]byte, trailerExtra string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	nums := make([]int, 0, len(objects))
	for n := range objects {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	for _, n := range nums {
		fmt.Fprintf(&buf, "%d 0 obj\n", n)
		buf.Write(objects[n])
		buf.WriteString("\nendobj\n")
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R %s >>\n%%%%EOF\n", len(objects)+1, trailerExtra)
	return buf.Bytes()
}

// buildPaperPDF 生成 3 页论文式 PDF：第 1 页英文+中文 CID 字体（ToUnicode），
// 第 2 页 TJ 数组拼词+中文，第 3 页转义括号；Resources 放在 Pages 节点继承。
func buildPaperPDF() []byte {
	chinese := "地下水氟含量超标与水文地球化学研究"
	codes := map[rune]int{}
	var cmap strings.Builder
	cmap.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n" +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	fmt.Fprintf(&cmap, "%d beginbfchar\n", len([]rune(chinese)))
	for i, r := range chinese {
		codes[r] = i + 1
		fmt.Fprintf(&cmap, "<%04X> <%04X>\n", i+1, r)
	}
	cmap.WriteString("endbfchar\nendcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	hexText := func(s string) string {
		var sb strings.Builder
		sb.WriteByte('<')
		for _, r := range s {
			fmt.Fprintf(&sb, "%04X", codes[r])
		}
		sb.WriteByte('>')
		return sb.String()
	}
	page1 := "BT /F1 12 Tf 72 720 Td (Groundwater fluoride study) Tj T* " +
		"(Fluoride concentration exceeds the drinking water limit) Tj ET\n" +
		"BT /F2 12 Tf 72 680 Td " + hexText("地下水氟含量超标") + " Tj ET"
	page2 := "BT /F1 12 Tf 72 720 Td [(Fluoride) -300 (removal) -300 (by) -300 (adsorption)] TJ T* " +
		"(Second page about hydrogeochemistry and aquifers) Tj ET\n" +
		"BT /F2 12 Tf 72 680 Td " + hexText("水文地球化学研究") + " Tj ET"
	page3 := `BT /F1 12 Tf 72 720 Td (Result \(mg/L\): 1.5 in well ZK01) Tj T* (Conclusion and recommendations for treatment) Tj ET`
	return buildTestPDF(map[int][]byte{
		1:  []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2:  []byte("<< /Type /Pages /Kids [10 0 R 11 0 R 12 0 R] /Count 3 /Resources << /Font << /F1 20 0 R /F2 21 0 R >> >> >>"),
		10: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 30 0 R >>"),
		11: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 31 0 R >>"),
		12: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 32 0 R >>"),
		20: []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"),
		21: []byte("<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light /Encoding /Identity-H /DescendantFonts [22 0 R] /ToUnicode 23 0 R >>"),
		22: []byte("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /STSong-Light /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 2 >> >>"),
		23: pdfStreamObject("", []byte(cmap.String()), true),
		30: pdfStreamObject("", []byte(page1), true), // FlateDecode
		31: pdfStreamObject("", []byte(page2), true),
		32: pdfStreamObject("", []byte(page3), false), // 未压缩流
	}, "")
}

func TestKnowledgePDFImportSearchCite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "knowledge.json")
	now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.Local)
	s := &knowledgeStore{path: path, now: func() time.Time { return now }}
	pdf := buildPaperPDF()
	w := knowledgeCall(t, s, map[string]any{
		"action": "import", "name": "地下水氟论文.pdf",
		"data_base64": base64.StdEncoding.EncodeToString(pdf),
	})
	if w.Code != 200 {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	var imported struct {
		Document  knowledgeDoc `json:"document"`
		Duplicate bool         `json:"duplicate"`
	}
	if json.Unmarshal(w.Body.Bytes(), &imported) != nil {
		t.Fatalf("import decode: %s", w.Body)
	}
	doc := imported.Document
	if doc.Status != "ready" || doc.Pages != 3 || doc.ChunkCount < 3 || doc.Chars == 0 {
		t.Fatalf("doc = %+v", doc)
	}
	// 重复导入同内容不产生第二份
	w = knowledgeCall(t, s, map[string]any{
		"action": "import", "name": "副本.pdf",
		"data_base64": base64.StdEncoding.EncodeToString(pdf),
	})
	_ = json.Unmarshal(w.Body.Bytes(), &imported)
	if !imported.Duplicate {
		t.Fatalf("duplicate not detected: %s", w.Body)
	}
	search := func(query string) []knowledgeHit {
		w := knowledgeCall(t, s, map[string]any{"action": "search", "query": query})
		if w.Code != 200 {
			t.Fatalf("search %q: %d %s", query, w.Code, w.Body)
		}
		var resp struct {
			Hits []knowledgeHit `json:"hits"`
		}
		if json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("search decode: %s", w.Body)
		}
		return resp.Hits
	}
	// 中文检索命中第 1 页，出处齐全
	hits := search("地下水氟")
	if len(hits) == 0 || hits[0].Page != 1 || hits[0].DocName != "地下水氟论文.pdf" ||
		!strings.Contains(hits[0].Snippet, "地下水氟") {
		t.Fatalf("chinese hits = %+v", hits)
	}
	// TJ 数组拼词 + 空格还原，命中第 2 页
	hits = search("adsorption")
	if len(hits) == 0 || hits[0].Page != 2 || !strings.Contains(hits[0].Snippet, "Fluoride removal by adsorption") {
		t.Fatalf("tj hits = %+v", hits)
	}
	// 英文词命中与转义括号页
	if hits = search("hydrogeochemistry"); len(hits) == 0 || hits[0].Page != 2 {
		t.Fatalf("english hits = %+v", hits)
	}
	if hits = search("ZK01"); len(hits) == 0 || hits[0].Page != 3 {
		t.Fatalf("page3 hits = %+v", hits)
	}
	// 打开引用原文块全文
	hit := search("地下水氟")[0]
	w = knowledgeCall(t, s, map[string]any{"action": "chunk", "chunk_id": hit.ChunkID})
	var chunkResp struct {
		Text    string `json:"text"`
		DocName string `json:"doc_name"`
		Page    int    `json:"page"`
		NextID  string `json:"next_chunk_id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &chunkResp) != nil ||
		!strings.Contains(chunkResp.Text, "地下水氟含量超标") ||
		!strings.Contains(chunkResp.Text, "Groundwater fluoride study") ||
		chunkResp.Page != 1 || chunkResp.NextID == "" {
		t.Fatalf("chunk: %d %s", w.Code, w.Body)
	}
	// 问答：检索引用（不调模型，如实标注）+ 预留拼接上下文
	w = knowledgeCall(t, s, map[string]any{"action": "ask", "question": "地下水氟含量为什么超标"})
	var ask struct {
		Mode          string         `json:"mode"`
		Citations     []knowledgeHit `json:"citations"`
		PromptContext string         `json:"prompt_context"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ask) != nil ||
		ask.Mode != "retrieval-only" || len(ask.Citations) == 0 ||
		ask.Citations[0].Page != 1 || ask.Citations[0].Text == "" ||
		!strings.Contains(ask.PromptContext, "《地下水氟论文.pdf》第 1 页") {
		t.Fatalf("ask: %d %s", w.Code, w.Body)
	}
	// 重启保持 + status 如实标注 BM25/无语义
	s2 := &knowledgeStore{path: path, now: s.now}
	w = knowledgeCall(t, s2, map[string]any{"action": "status"})
	var status struct {
		Ready             int    `json:"ready"`
		Engine            string `json:"engine"`
		SemanticAvailable bool   `json:"semantic_available"`
	}
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Ready != 1 ||
		status.Engine != "bm25+entity-graph" || status.SemanticAvailable {
		t.Fatalf("status: %s", w.Body)
	}
	// 删除后搜不到
	w = knowledgeCall(t, s2, map[string]any{"action": "delete", "id": doc.ID})
	if w.Code != 200 || len(search("地下水氟")) != 0 {
		// search 闭包绑的是 s（同 path），删除已落盘，应为空
		t.Fatalf("after delete: %d", w.Code)
	}
}

func TestKnowledgeImportByPathAndText(t *testing.T) {
	dir := t.TempDir()
	s := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	pdfPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(pdfPath, buildPaperPDF(), 0600); err != nil {
		t.Fatal(err)
	}
	w := knowledgeCall(t, s, map[string]any{"action": "import", "path": pdfPath})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ready"`) {
		t.Fatalf("path import: %d %s", w.Code, w.Body)
	}
	mdPath := filepath.Join(dir, "实验记录.md")
	if err := os.WriteFile(mdPath, []byte("# 土壤浸提\n\n41 个土样用 1:5 水浸提，测氟含量。\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "import", "path": mdPath})
	if w.Code != 200 {
		t.Fatalf("md import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "土壤浸提"})
	var resp struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) == 0 ||
		resp.Hits[0].DocName != "实验记录.md" || resp.Hits[0].Page != 0 {
		t.Fatalf("md search: %s", w.Body)
	}
	// 不存在路径 / 不支持类型明确报错
	if w = knowledgeCall(t, s, map[string]any{"action": "import", "path": filepath.Join(dir, "nope.pdf")}); w.Code != 400 {
		t.Fatalf("missing file: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "import", "name": "x.docx",
		"data_base64": base64.StdEncoding.EncodeToString([]byte("PK\x03\x04junk"))})
	if w.Code != 415 {
		t.Fatalf("docx: %d %s", w.Code, w.Body)
	}
}

func TestKnowledgeFailedImportsKeepReason(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	cases := []struct {
		name string
		data []byte
		code string
	}{
		{"损坏.pdf", []byte("this is not a pdf at all, just garbage bytes"), "not_pdf"},
		{"加密.pdf", buildTestPDF(map[int][]byte{
			1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
			2: []byte("<< /Type /Pages /Kids [] /Count 0 >>"),
		}, "/Encrypt 9 0 R"), "encrypted"},
		{"扫描件.pdf", buildTestPDF(map[int][]byte{
			1:  []byte("<< /Type /Catalog /Pages 2 0 R >>"),
			2:  []byte("<< /Type /Pages /Kids [10 0 R] /Count 1 >>"),
			10: []byte("<< /Type /Page /Parent 2 0 R /Contents 30 0 R >>"),
			30: pdfStreamObject("", []byte("q 612 0 0 792 0 0 cm /Im1 Do Q"), true), // 只有图片绘制，无文本
		}, ""), "no_text_layer"},
		{"无映射中文.pdf", buildTestPDF(map[int][]byte{
			1:  []byte("<< /Type /Catalog /Pages 2 0 R >>"),
			2:  []byte("<< /Type /Pages /Kids [10 0 R] /Count 1 /Resources << /Font << /F2 21 0 R >> >> >>"),
			10: []byte("<< /Type /Page /Parent 2 0 R /Contents 30 0 R >>"),
			21: []byte("<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light /Encoding /Identity-H /DescendantFonts [22 0 R] >>"),
			22: []byte("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /STSong-Light >>"),
			30: pdfStreamObject("", []byte("BT /F2 12 Tf <000100020003000400050006> Tj ET"), true),
		}, ""), "font_no_tounicode"},
	}
	for _, tc := range cases {
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": tc.name,
			"data_base64": base64.StdEncoding.EncodeToString(tc.data)})
		var resp struct {
			Code     string       `json:"code"`
			Error    string       `json:"error"`
			Document knowledgeDoc `json:"document"`
		}
		if w.Code != 422 || json.Unmarshal(w.Body.Bytes(), &resp) != nil ||
			resp.Code != tc.code || resp.Error == "" ||
			resp.Document.Status != "failed" || resp.Document.Error != resp.Error {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// 失败文档在列表里可见原因，且不参与检索
	w := knowledgeCall(t, s, map[string]any{"action": "list"})
	var list []knowledgeDoc
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != len(cases) {
		t.Fatalf("list: %s", w.Body)
	}
	for _, d := range list {
		if d.Status != "failed" || d.Error == "" || d.Chunks != nil {
			t.Fatalf("failed doc = %+v", d)
		}
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水"})
	if !strings.Contains(w.Body.String(), `"hits":[]`) {
		t.Fatalf("failed docs must not be searchable: %s", w.Body)
	}
}

func TestKnowledgeBM25Ranking(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	importText := func(name, content string) {
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": name,
			"data_base64": base64.StdEncoding.EncodeToString([]byte(content))})
		if w.Code != 200 {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
	}
	importText("相关.txt", strings.Repeat("地下水氟含量超标需要处理。", 20))
	importText("无关.txt", strings.Repeat("这是一段与主题无关的填充文字用于拉长文档。", 60)+"地下水氟含量只出现一次。")
	w := knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水氟含量"})
	var resp struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Hits) < 2 ||
		resp.Hits[0].DocName != "相关.txt" || resp.Hits[0].Score <= resp.Hits[1].Score {
		t.Fatalf("ranking: %s", w.Body)
	}
}

// ---- 重做：分类/标签、实体图扩展、记忆条目、旧库迁移 ----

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
	if err != nil || !strings.Contains(string(data), `"version":2`) ||
		!strings.Contains(string(data), "旧论文.txt") {
		t.Fatalf("v2 envelope: %v %s", err, data)
	}
}
