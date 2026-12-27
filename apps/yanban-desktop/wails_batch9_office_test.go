package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func batch9PatchZipEncrypted(raw []byte) []byte {
	out := append([]byte{}, raw...)
	for i := 0; i+10 <= len(out); i++ {
		if out[i] == 'P' && out[i+1] == 'K' {
			if out[i+2] == 0x03 && out[i+3] == 0x04 {
				out[i+6] |= 0x01
				out[i+7] |= 0x01
			}
			if out[i+2] == 0x01 && out[i+3] == 0x02 && i+10 < len(out) {
				out[i+8] |= 0x01
				out[i+9] |= 0x01
			}
		}
	}
	return out
}

func TestBatch9OfficeDOCXTableOrderXLSXAnnotationsPPTXNotes(t *testing.T) {
	// 1) DOCX 段落与表格顺序、表格单元格按行列顺序、引用可回溯。
	docx := batch8ZipFixture(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			`<w:p><w:r><w:t>前言段落</w:t></w:r></w:p>` +
			`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>表头A</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>表头B</w:t></w:r></w:p></w:tc></w:tr>` +
			`<w:tr><w:tc><w:p><w:r><w:t>值1</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>值2</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
			`<w:p><w:r><w:t>结束段落</w:t></w:r></w:p>` +
			`</w:body></w:document>`,
	})
	parsed, pe := knowledgeParseDOCX(docx)
	if pe != nil {
		t.Fatalf("parse docx: %+v", pe)
	}
	if len(parsed.Blocks) != 4 {
		t.Fatalf("docx blocks order/count wrong: %+v", parsed.Blocks)
	}
	wantTexts := []string{"前言段落", "表头A | 表头B", "值1 | 值2", "结束段落"}
	for i, want := range wantTexts {
		if parsed.Blocks[i].Text != want {
			t.Fatalf("docx block %d text=%q want=%q", i, parsed.Blocks[i].Text, want)
		}
	}
	if !strings.Contains(parsed.Blocks[1].SourceRef, "表格第 1 行") || !strings.Contains(parsed.Blocks[2].SourceRef, "表格第 2 行") || parsed.Blocks[0].SourceRef != "第 1 段" || parsed.Blocks[3].SourceRef != "第 4 段" {
		t.Fatalf("docx table/paragraph citations wrong: %+v", parsed.Blocks)
	}
	ks := &knowledgeStore{path: filepath.Join(t.TempDir(), "knowledge.json")}
	w := knowledgeCall(t, ks, map[string]any{"action": "import", "name": "表格.docx", "data_base64": base64.StdEncoding.EncodeToString(docx)})
	if w.Code != 200 {
		t.Fatalf("docx import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "search", "query": "表头A | 表头B"})
	var sr struct {
		Hits []knowledgeHit `json:"hits"`
	}
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || !strings.Contains(sr.Hits[0].SourceRef, "表格第 1 行") {
		t.Fatalf("docx table search citation wrong: %s", w.Body)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "chunk", "chunk_id": sr.Hits[0].ChunkID})
	var cr struct {
		Text           string `json:"text"`
		SourceText     string `json:"source_text"`
		OffsetVerified bool   `json:"offset_verified"`
		SourceRef      string `json:"source_ref"`
	}
	if json.Unmarshal(w.Body.Bytes(), &cr) != nil || !cr.OffsetVerified || cr.SourceText != cr.Text || !strings.Contains(cr.SourceRef, "表格第 1 行") {
		t.Fatalf("docx table chunk offset verify failed: %s", w.Body)
	}

	// 2) XLSX 公式缓存值/日期/布尔/错误单元格如实标注 + styles 日期格式。
	styles := `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="164"/></cellXfs></styleSheet>`
	sheet := `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		`<row r="1"><c r="A1"><f>SUM(B2:B3)</f><v>30</v></c><c r="B1" t="b"><v>1</v></c><c r="C1" t="e"><v>#DIV/0!</v></c></row>` +
		`<row r="2"><c r="A2" s="1"><v>45292</v></c><c r="B2" t="str"><f>"x"&amp;"y"</f><v>xy</v></c></row>` +
		`<row r="3"><c r="A3" t="d"><v>2024-02-03</v></c><c r="B3"><f>1/0</f></c></row>` +
		`</sheetData></worksheet>`
	xlsx := batch8ZipFixture(t, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="核算" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/styles.xml":              styles,
		"xl/worksheets/sheet1.xml":   sheet,
	})
	xp, pe := knowledgeParseXLSX(xlsx)
	if pe != nil {
		t.Fatalf("parse xlsx: %+v", pe)
	}
	if len(xp.Blocks) != 3 {
		t.Fatalf("xlsx blocks count=%d: %+v", len(xp.Blocks), xp.Blocks)
	}
	row1 := xp.Blocks[0].Text
	if !strings.Contains(row1, "公式:SUM(B2:B3) 缓存值:30") || !strings.Contains(row1, "布尔:TRUE") || !strings.Contains(row1, "错误:#DIV/0!") {
		t.Fatalf("xlsx formula/bool/error annotations wrong: %q", row1)
	}
	row2 := xp.Blocks[1].Text
	if !strings.Contains(row2, "日期:2024-01-01") || !strings.Contains(row2, `公式:"x"&"y" 缓存值:xy`) {
		t.Fatalf("xlsx date/formula-string annotations wrong: %q", row2)
	}
	row3 := xp.Blocks[2].Text
	if !strings.Contains(row3, "日期:2024-02-03") || !strings.Contains(row3, "公式:1/0（无缓存值）") {
		t.Fatalf("xlsx date/formula-no-cache annotations wrong: %q", row3)
	}
	if xp.Blocks[0].SourceRef != "核算!A1" || xp.Blocks[1].SourceRef != "核算!A2" || xp.Blocks[2].SourceRef != "核算!A3" {
		t.Fatalf("xlsx cell refs wrong: %+v", xp.Blocks)
	}
	if len(xp.Warnings) == 0 || !strings.Contains(strings.Join(xp.Warnings, "|"), "公式没有缓存值") {
		t.Fatalf("xlsx formula no-cache warning missing: %+v", xp.Warnings)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "import", "name": "核算.xlsx", "data_base64": base64.StdEncoding.EncodeToString(xlsx)})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "公式没有缓存值") {
		t.Fatalf("xlsx import with warnings wrong: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "search", "query": "错误:#DIV/0!"})
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].SourceRef != "核算!A1" {
		t.Fatalf("xlsx annotated cell search failed: %s", w.Body)
	}

	// 3) PPTX 备注文本提取与来源标注。
	pptx := batch8ZipFixture(t, map[string]string{
		"ppt/slides/slide1.xml":            `<p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>正文第一页</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide1.xml"/></Relationships>`,
		"ppt/notesSlides/notesSlide1.xml":  `<p:notes xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>演讲备注：强调除氟工艺</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:notes>`,
	})
	pp, pe := knowledgeParsePPTX(pptx)
	if pe != nil {
		t.Fatalf("parse pptx: %+v", pe)
	}
	if len(pp.Blocks) != 2 || pp.Blocks[0].Text != "正文第一页" || pp.Blocks[0].SourceRef != "第 1 张幻灯片" ||
		pp.Blocks[1].Text != "演讲备注：强调除氟工艺" || pp.Blocks[1].SourceRef != "第 1 张幻灯片备注" || pp.Blocks[1].Slide != 1 {
		t.Fatalf("pptx notes extraction wrong: %+v", pp.Blocks)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "import", "name": "备注.pptx", "data_base64": base64.StdEncoding.EncodeToString(pptx)})
	if w.Code != 200 {
		t.Fatalf("pptx import: %d %s", w.Code, w.Body)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "search", "query": "强调除氟工艺"})
	if json.Unmarshal(w.Body.Bytes(), &sr) != nil || len(sr.Hits) == 0 || sr.Hits[0].SourceRef != "第 1 张幻灯片备注" {
		t.Fatalf("pptx notes search citation failed: %s", w.Body)
	}
	w = knowledgeCall(t, ks, map[string]any{"action": "chunk", "chunk_id": sr.Hits[0].ChunkID})
	if json.Unmarshal(w.Body.Bytes(), &cr) != nil || !cr.OffsetVerified || cr.SourceText != cr.Text {
		t.Fatalf("pptx notes chunk offset verify failed: %s", w.Body)
	}
}

func TestBatch9OfficeZipBombTraversalEncryptionProtection(t *testing.T) {
	// 1) 条目数上限（小限额测试，生产默认 2000）。
	origFiles, origEntry, origTotal := knowledgeOfficeMaxFiles, knowledgeOfficeMaxEntryBytes, knowledgeOfficeMaxTotalBytes
	defer func() {
		knowledgeOfficeMaxFiles, knowledgeOfficeMaxEntryBytes, knowledgeOfficeMaxTotalBytes = origFiles, origEntry, origTotal
	}()
	bigSet := map[string]string{"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>ok</w:t></w:r></w:p></w:body></w:document>`}
	for i := 0; i < 8; i++ {
		bigSet["word/x"+itoa9(i)+".xml"] = `<x/>`
	}
	knowledgeOfficeMaxFiles = 3
	if _, pe := knowledgeParseDOCX(batch8ZipFixture(t, bigSet)); pe == nil || pe.code != "too_large" || !strings.Contains(pe.msg, "条目数") {
		t.Fatalf("entry-count zip bomb not rejected as too_large: %+v", pe)
	}
	knowledgeOfficeMaxFiles = origFiles

	// 2) 单条目解压上限。
	knowledgeOfficeMaxEntryBytes = 32
	if _, pe := knowledgeParseDOCX(batch8ZipFixture(t, bigSet)); pe == nil || pe.code != "too_large" || !strings.Contains(pe.msg, "单文件解压后") {
		t.Fatalf("per-entry zip bomb not rejected as too_large: %+v", pe)
	}
	knowledgeOfficeMaxEntryBytes = origEntry

	// 3) 总解压上限：多个条目各自小于单条上限但合计超限。
	knowledgeOfficeMaxEntryBytes = 200
	knowledgeOfficeMaxTotalBytes = 120
	two := map[string]string{
		"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>` + strings.Repeat("A", 70) + `</w:t></w:r></w:p></w:body></w:document>`,
		"word/other.xml":    strings.Repeat("B", 80),
	}
	if _, pe := knowledgeParseDOCX(batch8ZipFixture(t, two)); pe == nil || pe.code != "too_large" || !strings.Contains(pe.msg, "总大小") {
		t.Fatalf("total-size zip bomb not rejected as too_large: %+v", pe)
	}
	knowledgeOfficeMaxEntryBytes, knowledgeOfficeMaxTotalBytes = origEntry, origTotal

	// 4) 路径穿越（../、绝对路径、盘符）拒绝。
	for _, bad := range []string{"../evil.xml", "/abs.xml", `word\..\..\evil.xml`, "C:/evil.xml"} {
		zipped := batch8ZipFixture(t, map[string]string{bad: "x"})
		if _, pe := knowledgeParseDOCX(zipped); pe == nil || pe.code != "corrupt_docx" {
			t.Fatalf("zip traversal entry %q not rejected: %+v", bad, pe)
		}
	}

	// 5) 加密包明确 error_code=zip_encrypted，不假成功。
	plain := batch8ZipFixture(t, map[string]string{
		"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>secret</w:t></w:r></w:p></w:body></w:document>`,
	})
	enc := batch9PatchZipEncrypted(plain)
	if !bytes.Equal(enc, plain) {
		if _, pe := knowledgeParseDOCX(enc); pe == nil || pe.code != "zip_encrypted" {
			t.Fatalf("encrypted zip should return zip_encrypted: %+v", pe)
		}
	} else {
		t.Fatal("failed to patch zip encryption flag fixture")
	}

	// 6) 损坏包/空包明确报错不假成功。
	for _, raw := range [][]byte{{}, []byte("not a zip")} {
		if _, pe := knowledgeParseXLSX(raw); pe == nil || pe.code != "corrupt_xlsx" {
			t.Fatalf("corrupt xlsx should return corrupt_xlsx: %+v", pe)
		}
	}
}

func itoa9(v int) string {
	return string(rune('0' + v))
}
