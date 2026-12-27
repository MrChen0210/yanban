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
	// 重启保持 + status 如实标注本地混合检索（非神经向量）
	s2 := &knowledgeStore{path: path, now: s.now}
	w = knowledgeCall(t, s2, map[string]any{"action": "status"})
	var status struct {
		Ready             int    `json:"ready"`
		Engine            string `json:"engine"`
		SemanticAvailable bool   `json:"semantic_available"`
		SemanticMode      string `json:"semantic_mode"`
		SemanticNote      string `json:"semantic_note"`
	}
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Ready != 1 ||
		status.Engine != "hybrid" || !status.SemanticAvailable || status.SemanticMode != "local_tfidf_synonym" ||
		status.SemanticNote == "" || strings.Contains(status.SemanticNote, "尚未接入") {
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
	if w.Code != 422 || !strings.Contains(w.Body.String(), `"code":"corrupt_docx"`) {
		t.Fatalf("docx corrupt: %d %s", w.Code, w.Body)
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
