package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func batch8ZipFixture(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, e := zw.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := w.Write([]byte(content)); e != nil {
			t.Fatal(e)
		}
	}
	if e := zw.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func TestBatch8KnowledgeOfficeFormatsCitationsOffsetsAndErrors(t *testing.T) {
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	docx := batch8ZipFixture(t, map[string]string{
		"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			`<w:p><w:r><w:t>第一段：地下水氟含量超标</w:t></w:r></w:p>` +
			`<w:p><w:r><w:t>第二段：</w:t></w:r><w:r><w:t>需要除氟处理工艺</w:t></w:r></w:p>` +
			`</w:body></w:document>`,
	})
	w := knowledgeCall(t, s, map[string]any{"action": "import", "name": "研究报告.docx", "data_base64": base64.StdEncoding.EncodeToString(docx)})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ready"`) || !strings.Contains(w.Body.String(), `"kind":"docx"`) {
		t.Fatalf("docx import: %d %s", w.Code, w.Body)
	}
	var docxResp struct {
		Document knowledgeDoc `json:"document"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &docxResp)
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "除氟处理"})
	var sr struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 {
		t.Fatalf("docx search: %s", w.Body)
	}
	h := sr.Hits[0]
	if h.DocID != docxResp.Document.ID || h.SourceRef == "" || h.OffsetEnd <= h.OffsetStart || !strings.Contains(h.Snippet, "除氟") {
		t.Fatalf("docx hit citation fields wrong: %+v", h)
	}
	// chunk 动作可从 doc.content 字节偏移回溯原文，且与块文本一致。
	w = knowledgeCall(t, s, map[string]any{"action": "chunk", "chunk_id": h.ChunkID})
	var cr struct {
		Text           string `json:"text"`
		SourceText     string `json:"source_text"`
		OffsetVerified bool   `json:"offset_verified"`
		SourceRef      string `json:"source_ref"`
		Paragraph      int    `json:"paragraph"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &cr) != nil || !cr.OffsetVerified || cr.SourceText != cr.Text || cr.SourceRef == "" || cr.Paragraph != 2 {
		t.Fatalf("docx chunk offset verification failed: %d %s", w.Code, w.Body)
	}

	xlsx := batch8ZipFixture(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="监测数据" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>地下水氟浓度</t></si><si><t>点位A1</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>` +
			`<row r="2"><c r="A2" t="inlineStr"><is><t>需要治理</t></is></c></row>` +
			`</sheetData></worksheet>`,
	})
	w = knowledgeCall(t, s, map[string]any{"action": "import", "name": "监测.xlsx", "data_base64": base64.StdEncoding.EncodeToString(xlsx)})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"xlsx"`) {
		t.Fatalf("xlsx import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "地下水氟浓度"})
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].Sheet != "监测数据" || !strings.Contains(sr.Hits[0].SourceRef, "监测数据!A1") {
		t.Fatalf("xlsx search citation wrong: %s", w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "chunk", "chunk_id": sr.Hits[0].ChunkID})
	if json.Unmarshal(w.Body.Bytes(), &cr) != nil || !cr.OffsetVerified || cr.SourceText != cr.Text || cr.SourceRef == "" {
		t.Fatalf("xlsx chunk offset verify failed: %s", w.Body)
	}

	pptx := batch8ZipFixture(t, map[string]string{
		"ppt/slides/slide1.xml": `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>第一页 地下水氟概况</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
		"ppt/slides/slide2.xml": `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>第二页 除氟工艺路线</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
	})
	w = knowledgeCall(t, s, map[string]any{"action": "import", "name": "汇报.pptx", "data_base64": base64.StdEncoding.EncodeToString(pptx)})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"pptx"`) || !strings.Contains(w.Body.String(), `"pages":2`) {
		t.Fatalf("pptx import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "除氟工艺路线"})
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].Slide != 2 || sr.Hits[0].SourceRef != "第 2 张幻灯片" {
		t.Fatalf("pptx search citation wrong: %s", w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "chunk", "chunk_id": sr.Hits[0].ChunkID})
	if json.Unmarshal(w.Body.Bytes(), &cr) != nil || !cr.OffsetVerified || cr.SourceText != cr.Text {
		t.Fatalf("pptx chunk offset verify failed: %s", w.Body)
	}

	// TXT/MD 段落引用与偏移
	md := "# 记录\n\n第一段 地下水氟含量异常。\n\n第二段 需要除氟。"
	w = knowledgeCall(t, s, map[string]any{"action": "import", "name": "说明.md", "data_base64": base64.StdEncoding.EncodeToString([]byte(md))})
	if w.Code != 200 {
		t.Fatalf("md import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "search", "query": "需要除氟"})
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].Page != 0 || sr.Hits[0].Paragraph == 0 || sr.Hits[0].SourceRef == "" {
		t.Fatalf("md citation fields wrong: %s", w.Body)
	}

	// 损坏/非法压缩包明确报错，不留假成功
	for _, tc := range []struct {
		name string
		data []byte
		code string
	}{
		{"坏.docx", batch8ZipFixture(t, map[string]string{"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>unclosed`}), "corrupt_docx"},
		{"缺表.xlsx", batch8ZipFixture(t, map[string]string{"xl/workbook.xml": `<bad xml`}), "corrupt_xlsx"},
		{"越界.pptx", batch8ZipFixture(t, map[string]string{"../evil.xml": `x`, "ppt/slides/slide1.xml": `<p:sld/>`}), "corrupt_pptx"},
		{"空.txt", []byte("\xff\xfe\xfd"), "encoding"},
	} {
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": tc.name, "data_base64": base64.StdEncoding.EncodeToString(tc.data)})
		if w.Code != 422 || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
			t.Fatalf("%s expected 422 %s: %d %s", tc.name, tc.code, w.Code, w.Body)
		}
	}

	// 资料库旧导入入口 import_library_item 也必须支持新格式（不能只剩 PDF/TXT/MD）。
	eco, _, _, _, _, _ := newTestEcosystem(t)
	docxPath := filepath.Join(t.TempDir(), "资料库报告.docx")
	if e := os.WriteFile(docxPath, docx, 0600); e != nil {
		t.Fatal(e)
	}
	libRes := mustEcoAction(t, eco, "import_library_item", mustJSONString(map[string]any{"path": docxPath}))
	item, _ := libRes["item"].(map[string]any)
	if libRes["status"] != "imported" || item == nil || item["kind"] != "docx" || item["status"] != "ready" {
		t.Fatalf("library_import docx not supported: %v", libRes)
	}
	libSearch := mustEcoAction(t, eco, "search_library_hits", mustJSONString(map[string]any{"query": "除氟处理"}))
	if !strings.Contains(mustJSONString(libSearch), `"doc_name":"资料库报告.docx"`) {
		t.Fatalf("library docx not searchable with citation: %v", libSearch)
	}

	// 大文件预检明确报错 413（稀疏文件只设大小，不占实际磁盘）
	bigPath := filepath.Join(t.TempDir(), "huge.txt")
	f, e := os.Create(bigPath)
	if e != nil {
		t.Fatal(e)
	}
	_ = f.Truncate(knowledgeMaxFileBytes + 1)
	_ = f.Close()
	w = knowledgeCall(t, s, map[string]any{"action": "import", "path": bigPath})
	if w.Code != 413 || !strings.Contains(w.Body.String(), "too_large") {
		t.Fatalf("large file should 413 too_large: %d %s", w.Code, w.Body)
	}
}

func TestBatch8KnowledgeIncrementalReindexAndDeleteNoResidue(t *testing.T) {
	fail := false
	srv, _, inputs := newMockEmbeddingServer(t, &fail)
	defer srv.Close()
	t.Setenv("YANBAN_EMBEDDING_URL", srv.URL+"/v1/embeddings")
	t.Setenv("YANBAN_EMBEDDING_MODEL", "mock-embed")
	t.Setenv("YANBAN_LLAMA_EMBED_URL", "")
	t.Setenv("LLAMA_SERVER_URL", "")
	s := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	importText := func(name, text string) map[string]any {
		t.Helper()
		w := knowledgeCall(t, s, map[string]any{"action": "import", "name": name, "data_base64": base64.StdEncoding.EncodeToString([]byte(text))})
		if w.Code != 200 {
			t.Fatalf("import %s: %d %s", name, w.Code, w.Body)
		}
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return m
	}
	resA := importText("制度.md", "第一版 财务报销流程需要发票与审批单。")
	docA := resA["document"].(map[string]any)
	docAID := docA["id"].(string)
	importText("采购.txt", "设备采购合同包含交付周期与验收标准。")
	all, _ := s.read()
	var firstADoc knowledgeDoc
	for _, d := range all {
		if d.ID == docAID {
			firstADoc = d
		}
	}
	if len(firstADoc.Chunks) == 0 || len(firstADoc.Content) == 0 {
		t.Fatalf("doc A content/chunks missing: %+v", firstADoc)
	}
	inputsBefore := len(inputs())

	// 文件未变：duplicate=true，不重建、不重新嵌入。
	dup := importText("制度.md", "第一版 财务报销流程需要发票与审批单。")
	if dup["duplicate"] != true || dup["reindexed"] != false || len(inputs()) != inputsBefore {
		t.Fatalf("unchanged reimport must not re-embed: %+v inputs=%d/%d", dup, len(inputs()), inputsBefore)
	}

	// 变更同一文档：只重建该文档；其他文档不重嵌入。
	re := importText("制度.md", "第二版 差旅费走账需要报销发票与审批单，新增说明。")
	if re["duplicate"] != false || re["reindexed"] != true {
		t.Fatalf("changed same-name import should reindex: %+v", re)
	}
	newInputs := inputs()[inputsBefore:]
	joined := strings.Join(newInputs, "|")
	if len(newInputs) == 0 || !strings.Contains(joined, "第二版") || strings.Contains(joined, "设备采购合同") {
		t.Fatalf("reindex embedded wrong chunk set: %v", newInputs)
	}
	all, _ = s.read()
	if len(all) != 2 {
		t.Fatalf("reindex should replace same-name doc, not append: %d", len(all))
	}
	var docAAfter knowledgeDoc
	docBID := ""
	for _, d := range all {
		if d.ID == docAID {
			docAAfter = d
		} else if d.Name == "采购.txt" {
			docBID = d.ID
		}
	}
	if len(docAAfter.Chunks) == 0 || !strings.Contains(docAAfter.Chunks[0].Text, "第二版") {
		t.Fatalf("doc A not rebuilt in place: %+v", docAAfter)
	}
	// 旧块向量被清理，新块向量写入；doc B 向量保留。
	idx := readVectorFileForTest(t, s)
	if _, ok := idx.Vectors[docAAfter.Chunks[0].ID]; !ok {
		t.Fatalf("new doc A vector missing after reindex")
	}
	if len(idx.ChunkHashes) == 0 || idx.ChunkHashes[docAAfter.Chunks[0].ID] == "" {
		t.Fatalf("chunk hashes not persisted for incremental reindex")
	}
	if docBID == "" {
		t.Fatalf("doc B missing after reindex")
	}
	// 语义查询命中重建后的文档（差旅/走账与 mock embedding 对齐）
	w := knowledgeCall(t, s, map[string]any{"action": "search", "query": "差旅费如何走账"})
	var sr struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].DocID != docAID {
		t.Fatalf("semantic search after reindex failed: %s", w.Body)
	}

	// 删除文档：块与向量、哈希残留全部清掉；其他文档保留；重启后不复活。
	docAChunkIDs := []string{}
	for _, c := range docAAfter.Chunks {
		docAChunkIDs = append(docAChunkIDs, c.ID)
	}
	w = knowledgeCall(t, s, map[string]any{"action": "delete", "id": docAID})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"vectors_removed":1`) {
		t.Fatalf("delete doc A wrong: %d %s", w.Code, w.Body)
	}
	idx = readVectorFileForTest(t, s)
	for _, cid := range docAChunkIDs {
		if _, ok := idx.Vectors[cid]; ok {
			t.Fatalf("deleted chunk vector residue remains: %s", cid)
		}
		if _, ok := idx.ChunkHashes[cid]; ok {
			t.Fatalf("deleted chunk hash residue remains: %s", cid)
		}
	}
	if _, ok := idx.Vectors[docBID+":0"]; !ok {
		t.Fatalf("unrelated doc B vector was removed on delete")
	}
	s2 := &knowledgeStore{path: s.path}
	w = knowledgeCall(t, s2, map[string]any{"action": "search", "query": "差旅费如何走账"})
	if strings.Contains(w.Body.String(), docAID) {
		t.Fatalf("deleted doc resurrected after reload: %s", w.Body)
	}
}
