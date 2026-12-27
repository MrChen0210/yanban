package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 基础办公文档能力（Word .docx / Excel .xlsx / PDF）：
// 生成、读取、查找替换编辑，全部用标准库实现，落盘/返回真实字节与 sha256。
// 明确边界：
// - PDF 生成/编辑支持 ASCII（Helvetica）与中文（解析系统 TrueType 字体并子集化嵌入
//   Type0/CIDFontType2 + ToUnicode，见 wails_pdf_cjk.go）；找不到字体或字形时如实报错；
//   PDF 读取复用知识库 pdfExtractText（支持文本层、ToUnicode；扫描件/加密件如实报错）。
// - 编辑为“按纯文本查找替换后重新生成同格式文件”，不保留复杂样式/公式/批注。

const maxDocumentBytes = 8 << 20

type documentSheet struct {
	Name string     `json:"name"`
	Rows [][]string `json:"rows"`
}

type documentSection struct {
	Heading    string   `json:"heading"`
	Content    string   `json:"content,omitempty"`
	Paragraphs []string `json:"paragraphs,omitempty"`
}

type documentDraft struct {
	Title      string            `json:"title,omitempty"`
	Content    string            `json:"content,omitempty"`
	Paragraphs []string          `json:"paragraphs,omitempty"`
	Sections   []documentSection `json:"sections,omitempty"`
	Sheets     []documentSheet   `json:"sheets,omitempty"`
}

type documentView struct {
	Name     string          `json:"name"`
	Format   string          `json:"format"`
	Text     string          `json:"text"`
	Pages    []string        `json:"pages,omitempty"`
	Sheets   []documentSheet `json:"sheets,omitempty"`
	Size     int             `json:"size"`
	Warnings []string        `json:"warnings,omitempty"`
}

type documentArtifact struct {
	Name     string       `json:"name"`
	Format   string       `json:"format"`
	Base64   string       `json:"base64"`
	SHA256   string       `json:"sha256"`
	Size     int          `json:"size"`
	Document documentView `json:"document"`
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func documentFormatOf(name string) string {
	switch strings.ToLower(path.Ext(strings.ReplaceAll(name, "\\", "/"))) {
	case ".docx":
		return "docx"
	case ".xlsx":
		return "xlsx"
	case ".pdf":
		return "pdf"
	case ".txt", ".md":
		return "text"
	}
	return ""
}

func documentDraftBlocks(d documentDraft) []struct{ Heading, Text string } {
	blocks := []struct{ Heading, Text string }{}
	if strings.TrimSpace(d.Title) != "" {
		blocks = append(blocks, struct{ Heading, Text string }{Heading: strings.TrimSpace(d.Title)})
	}
	if strings.TrimSpace(d.Content) != "" {
		for _, p := range strings.Split(strings.ReplaceAll(d.Content, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(p) != "" {
				blocks = append(blocks, struct{ Heading, Text string }{Text: p})
			}
		}
	}
	for _, p := range d.Paragraphs {
		if strings.TrimSpace(p) != "" {
			blocks = append(blocks, struct{ Heading, Text string }{Text: p})
		}
	}
	for _, s := range d.Sections {
		if strings.TrimSpace(s.Heading) != "" {
			blocks = append(blocks, struct{ Heading, Text string }{Heading: strings.TrimSpace(s.Heading)})
		}
		if strings.TrimSpace(s.Content) != "" {
			for _, p := range strings.Split(strings.ReplaceAll(s.Content, "\r\n", "\n"), "\n") {
				if strings.TrimSpace(p) != "" {
					blocks = append(blocks, struct{ Heading, Text string }{Text: p})
				}
			}
		}
		for _, p := range s.Paragraphs {
			if strings.TrimSpace(p) != "" {
				blocks = append(blocks, struct{ Heading, Text string }{Text: p})
			}
		}
	}
	return blocks
}

func zipWriteFile(zw *zip.Writer, name string, data []byte) error {
	w, e := zw.Create(name)
	if e != nil {
		return e
	}
	_, e = w.Write(data)
	return e
}

func docxGenerate(d documentDraft) ([]byte, error) {
	blocks := documentDraftBlocks(d)
	if len(blocks) == 0 {
		return nil, errors.New("文档草稿为空：请提供 title/content/paragraphs/sections")
	}
	var body strings.Builder
	for _, b := range blocks {
		if b.Heading != "" {
			if b.Text == "" {
				fmt.Fprintf(&body, `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, xmlEscape(b.Heading))
			} else {
				fmt.Fprintf(&body, `<w:p><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, xmlEscape(b.Heading))
			}
		}
		if b.Text != "" {
			fmt.Fprintf(&body, `<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, xmlEscape(b.Text))
		}
	}
	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr></w:body></w:document>`
	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`</Types>`
	rels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
		`</Relationships>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if e := zipWriteFile(zw, "[Content_Types].xml", []byte(contentTypes)); e != nil {
		return nil, e
	}
	if e := zipWriteFile(zw, "_rels/.rels", []byte(rels)); e != nil {
		return nil, e
	}
	if e := zipWriteFile(zw, "word/document.xml", []byte(docXML)); e != nil {
		return nil, e
	}
	if e := zw.Close(); e != nil {
		return nil, e
	}
	return buf.Bytes(), nil
}

func docxReadAll(data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxDocumentBytes {
		return "", errors.New("DOCX 文件为空或超过 8MB 上限")
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) > 1024 {
		return "", errors.New("DOCX 压缩包无效")
	}
	var part *zip.File
	for _, f := range z.File {
		if f.Name == "word/document.xml" {
			part = f
			break
		}
	}
	if part == nil || part.UncompressedSize64 > 4<<20 {
		return "", errors.New("DOCX 缺少 word/document.xml 或过大")
	}
	r, e := part.Open()
	if e != nil {
		return "", e
	}
	defer r.Close()
	d := xml.NewDecoder(io.LimitReader(r, 4<<20))
	var out strings.Builder
	inT, inP := 0, 0
	for {
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", errors.New("DOCX XML 无法解析")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inT++
			case "p":
				inP++
			case "tab":
				out.WriteByte('\t')
			case "br", "cr":
				out.WriteByte('\n')
			}
		case xml.CharData:
			if inT > 0 {
				out.Write([]byte(t))
				if out.Len() > 2<<20 {
					return "", errors.New("DOCX 文本超过 2MB 上限")
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				if inT > 0 {
					inT--
				}
			case "p":
				if inP > 0 {
					inP--
					out.WriteByte('\n')
				}
			}
		}
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", errors.New("DOCX 正文没有可读文本")
	}
	return text, nil
}

func excelColName(idx int) string {
	name := ""
	for n := idx + 1; n > 0; n = (n - 1) / 26 {
		name = string(rune('A'+(n-1)%26)) + name
	}
	return name
}

func sanitizeSheetName(name string, idx int) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fmt.Sprintf("Sheet%d", idx+1)
	}
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\\`, r) || r < 0x20 {
			return -1
		}
		return r
	}, name)
	if len([]rune(name)) > 31 {
		name = string([]rune(name)[:31])
	}
	if name == "" {
		name = fmt.Sprintf("Sheet%d", idx+1)
	}
	return name
}

func normalizeDraftSheets(d documentDraft) ([]documentSheet, error) {
	sheets := d.Sheets
	if len(sheets) == 0 {
		rows := [][]string{}
		if strings.TrimSpace(d.Title) != "" {
			rows = append(rows, []string{strings.TrimSpace(d.Title)})
		}
		var lines []string
		if strings.TrimSpace(d.Content) != "" {
			lines = append(lines, strings.Split(strings.ReplaceAll(d.Content, "\r\n", "\n"), "\n")...)
		}
		lines = append(lines, d.Paragraphs...)
		for _, s := range d.Sections {
			if strings.TrimSpace(s.Heading) != "" {
				lines = append(lines, s.Heading)
			}
			if strings.TrimSpace(s.Content) != "" {
				lines = append(lines, strings.Split(strings.ReplaceAll(s.Content, "\r\n", "\n"), "\n")...)
			}
			lines = append(lines, s.Paragraphs...)
		}
		for _, ln := range lines {
			if strings.TrimSpace(ln) == "" {
				continue
			}
			if strings.Contains(ln, "\t") {
				rows = append(rows, strings.Split(ln, "\t"))
			} else {
				rows = append(rows, []string{ln})
			}
		}
		if len(rows) == 0 {
			return nil, errors.New("Excel 草稿为空：请提供 sheets 或 content")
		}
		sheets = []documentSheet{{Name: "Sheet1", Rows: rows}}
	}
	if len(sheets) > 20 {
		return nil, errors.New("最多支持 20 个工作表")
	}
	totalCells := 0
	out := make([]documentSheet, 0, len(sheets))
	seen := map[string]bool{}
	for i, sh := range sheets {
		name := sanitizeSheetName(sh.Name, i)
		low := strings.ToLower(name)
		if seen[low] {
			return nil, errors.New("工作表名称重复：" + name)
		}
		seen[low] = true
		if len(sh.Rows) > 5000 {
			return nil, errors.New("工作表行数超过上限 5000")
		}
		rows := make([][]string, 0, len(sh.Rows))
		for _, row := range sh.Rows {
			if len(row) > 100 {
				return nil, errors.New("工作表列数超过上限 100")
			}
			totalCells += len(row)
			if totalCells > 50000 {
				return nil, errors.New("总单元格数超过上限 50000")
			}
			cp := append([]string{}, row...)
			rows = append(rows, cp)
		}
		out = append(out, documentSheet{Name: name, Rows: rows})
	}
	return out, nil
}

func xlsxGenerateSheets(sheets []documentSheet) ([]byte, error) {
	if len(sheets) == 0 {
		return nil, errors.New("至少需要一个工作表")
	}
	var contentTypes strings.Builder
	contentTypes.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	contentTypes.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	contentTypes.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	for i := range sheets {
		fmt.Fprintf(&contentTypes, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	contentTypes.WriteString(`</Types>`)
	rootRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`
	var wb, wbRels strings.Builder
	wb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>`)
	wbRels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i, sh := range sheets {
		fmt.Fprintf(&wb, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, xmlEscape(sh.Name), i+1, i+1)
		fmt.Fprintf(&wbRels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	wb.WriteString(`</sheets></workbook>`)
	wbRels.WriteString(`</Relationships>`)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := []struct {
		name string
		data []byte
	}{
		{"[Content_Types].xml", []byte(contentTypes.String())},
		{"_rels/.rels", []byte(rootRels)},
		{"xl/workbook.xml", []byte(wb.String())},
		{"xl/_rels/workbook.xml.rels", []byte(wbRels.String())},
	}
	for i, sh := range sheets {
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
		for r, row := range sh.Rows {
			fmt.Fprintf(&sb, `<row r="%d">`, r+1)
			for c, cell := range row {
				ref := excelColName(c) + strconv.Itoa(r+1)
				if strings.HasPrefix(cell, "=") {
					// Preserve formula text as escaped literal string so no formula injection.
					cell = "'" + cell
				}
				fmt.Fprintf(&sb, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, xmlEscape(cell))
			}
			sb.WriteString(`</row>`)
		}
		sb.WriteString(`</sheetData></worksheet>`)
		files = append(files, struct {
			name string
			data []byte
		}{fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), []byte(sb.String())})
	}
	for _, f := range files {
		if e := zipWriteFile(zw, f.name, f.data); e != nil {
			return nil, e
		}
	}
	if e := zw.Close(); e != nil {
		return nil, e
	}
	return buf.Bytes(), nil
}

func xlsxReadSheets(data []byte) ([]documentSheet, error) {
	if len(data) == 0 || len(data) > maxDocumentBytes {
		return nil, errors.New("XLSX 文件为空或超过 8MB 上限")
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) > 1024 {
		return nil, errors.New("XLSX 压缩包无效")
	}
	parts := map[string][]byte{}
	total := 0
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > 4<<20 {
			return nil, errors.New("XLSX 内部文件过大")
		}
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(r, 4<<20+1))
		r.Close()
		if e != nil || len(b) > 4<<20 {
			return nil, errors.New("读取 XLSX 内部文件失败")
		}
		total += len(b)
		if total > 16<<20 {
			return nil, errors.New("XLSX 解压后过大")
		}
		parts[f.Name] = b
	}
	// Shared strings (t="s").
	var shared []string
	if raw, ok := parts["xl/sharedStrings.xml"]; ok {
		d := xml.NewDecoder(bytes.NewReader(raw))
		var cur strings.Builder
		inSI, inT := 0, 0
		for {
			tok, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, errors.New("XLSX sharedStrings 无法解析")
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "si" {
					cur.Reset()
					inSI++
				}
				if t.Name.Local == "t" && inSI > 0 {
					inT++
				}
			case xml.CharData:
				if inT > 0 {
					cur.Write([]byte(t))
				}
			case xml.EndElement:
				if t.Name.Local == "t" && inT > 0 {
					inT--
				}
				if t.Name.Local == "si" && inSI > 0 {
					inSI--
					shared = append(shared, cur.String())
				}
			}
		}
	}
	// Relationships.
	rels := map[string]string{}
	if raw, ok := parts["xl/_rels/workbook.xml.rels"]; ok {
		type rel struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		}
		var rr struct {
			Rel []rel `xml:"Relationship"`
		}
		if xml.Unmarshal(raw, &rr) == nil {
			for _, r := range rr.Rel {
				r.ID = strings.TrimSpace(r.ID)
				r.Target = strings.TrimPrefix(strings.TrimSpace(r.Target), "/")
				if !strings.HasPrefix(r.Target, "xl/") {
					r.Target = "xl/" + r.Target
				}
				rels[r.ID] = r.Target
			}
		}
	}
	type sheetRef struct {
		Name string `xml:"name,attr"`
		RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		Attr string `xml:"id,attr"`
		Rows [][]string
	}
	var sheetRefs []sheetRef
	if raw, ok := parts["xl/workbook.xml"]; ok {
		d := xml.NewDecoder(bytes.NewReader(raw))
		for {
			tok, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, errors.New("XLSX workbook.xml 无法解析")
			}
			if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
				var sr sheetRef
				for _, a := range se.Attr {
					switch a.Name.Local {
					case "name":
						sr.Name = a.Value
					case "id":
						sr.RID = a.Value
					}
				}
				sheetRefs = append(sheetRefs, sr)
			}
		}
	}
	if len(sheetRefs) == 0 {
		// Fallback: list worksheets by archive order.
		for i := 1; ; i++ {
			if _, ok := parts[fmt.Sprintf("xl/worksheets/sheet%d.xml", i)]; !ok {
				break
			}
			sheetRefs = append(sheetRefs, sheetRef{Name: fmt.Sprintf("Sheet%d", i)})
		}
	}
	if len(sheetRefs) == 0 {
		return nil, errors.New("XLSX 不包含工作表")
	}
	if len(sheetRefs) > 20 {
		return nil, errors.New("XLSX 工作表超过 20 个")
	}
	out := []documentSheet{}
	totalCells := 0
	for i, sr := range sheetRefs {
		target := rels[sr.RID]
		if target == "" {
			if sr.RID == "" {
				target = fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)
			} else {
				target = "xl/" + sr.RID
			}
		}
		raw, ok := parts[target]
		if !ok {
			raw, ok = parts[fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)]
		}
		if !ok {
			return nil, errors.New("XLSX 缺少工作表文件：" + sr.Name)
		}
		rows, e := parseXLSXSheet(raw, shared, &totalCells)
		if e != nil {
			return nil, e
		}
		if sr.Name == "" {
			sr.Name = fmt.Sprintf("Sheet%d", i+1)
		}
		out = append(out, documentSheet{Name: sr.Name, Rows: rows})
	}
	return out, nil
}

func parseXLSXSheet(raw []byte, shared []string, totalCells *int) ([][]string, error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var rows [][]string
	var curRow []string
	rowIdx, colIdx := 0, 0
	inRow, inCell, inT, inV := 0, 0, 0, 0
	cellType, cellText, cellVal := "", strings.Builder{}, strings.Builder{}
	flushCell := func() {
		if inCell == 0 {
			return
		}
		val := strings.TrimSpace(cellVal.String())
		text := cellText.String()
		switch cellType {
		case "s":
			if n, e := strconv.Atoi(val); e == nil && n >= 0 && n < len(shared) {
				text = shared[n]
			}
		case "inlineStr":
			// text captured via <is><t>
		case "b":
			if val == "1" {
				text = "TRUE"
			} else {
				text = "FALSE"
			}
		default:
			if text == "" {
				text = val
			}
		}
		for len(curRow) <= colIdx {
			curRow = append(curRow, "")
		}
		curRow[colIdx] = text
		(*totalCells)++
		if *totalCells > 50000 {
			// handled by caller check after parse; cap to avoid runaway
		}
		cellText.Reset()
		cellVal.Reset()
		cellType = ""
		inCell = 0
	}
	for {
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, errors.New("XLSX 工作表 XML 无法解析")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				curRow = []string{}
				colIdx = 0
				rowIdx++
				for _, a := range t.Attr {
					if a.Name.Local == "r" {
						if n, e := strconv.Atoi(a.Value); e == nil && n > 0 {
							rowIdx = n
						}
					}
				}
				for len(rows) < rowIdx-1 {
					rows = append(rows, []string{})
				}
				inRow++
			case "c":
				cellType = ""
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						ref := a.Value
						col := 0
						for len(ref) > 0 && ref[0] >= 'A' && ref[0] <= 'Z' {
							col = col*26 + int(ref[0]-'A'+1)
							ref = ref[1:]
						}
						if col > 0 {
							colIdx = col - 1
						}
					}
				}
				cellText.Reset()
				cellVal.Reset()
				inCell++
			case "t":
				if inCell > 0 {
					inT++
				}
			case "v":
				if inCell > 0 {
					inV++
				}
			}
		case xml.CharData:
			if inRow > 0 && inCell > 0 {
				if inT > 0 {
					cellText.Write([]byte(t))
				} else if inV > 0 {
					cellVal.Write([]byte(t))
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				if inT > 0 {
					inT--
				}
			case "v":
				if inV > 0 {
					inV--
				}
			case "c":
				flushCell()
			case "row":
				if inRow > 0 {
					for len(rows) < rowIdx {
						rows = append(rows, []string{})
					}
					rows[rowIdx-1] = curRow
					inRow--
				}
			}
		}
	}
	if *totalCells > 50000 {
		return nil, errors.New("XLSX 单元格数超过上限 50000")
	}
	if len(rows) > 5000 {
		return nil, errors.New("XLSX 行数超过上限 5000")
	}
	return rows, nil
}

func xlsxText(sheets []documentSheet) string {
	var b strings.Builder
	for i, sh := range sheets {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "## %s\n", sh.Name)
		for _, row := range sh.Rows {
			b.WriteString(strings.Join(row, "\t"))
			b.WriteByte('\n')
		}
	}
	return strings.TrimSpace(b.String())
}

func pdfASCII(s string) bool {
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

func pdfEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `(`, `\(`)
	s = strings.ReplaceAll(s, `)`, `\)`)
	return s
}

func pdfWrapLines(text string, maxLen int) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var lines []string
	for _, raw := range strings.Split(text, "\n") {
		if raw == "" {
			lines = append(lines, "")
			continue
		}
		for len(raw) > maxLen {
			cut := maxLen
			if i := strings.LastIndex(raw[:cut], " "); i > maxLen/2 {
				cut = i + 1
			}
			lines = append(lines, strings.TrimRight(raw[:cut], " "))
			raw = strings.TrimLeft(raw[cut:], " ")
		}
		lines = append(lines, raw)
	}
	return lines
}

func pdfGenerateTextASCII(text string) ([]byte, error) {
	lines := pdfWrapLines(text, 80)
	const linesPerPage = 45
	pages := [][]string{}
	for i := 0; i < len(lines); i += linesPerPage {
		end := i + linesPerPage
		if end > len(lines) {
			end = len(lines)
		}
		pages = append(pages, lines[i:end])
	}
	if len(pages) == 0 {
		pages = [][]string{{""}}
	}
	// Objects: 1 catalog, 2 pages, 3 font, then page/content pairs.
	objs := map[int][]byte{}
	kids := []string{}
	nextID := 4
	for _, pg := range pages {
		pageID, contentID := nextID, nextID+1
		nextID += 2
		kids = append(kids, fmt.Sprintf("%d 0 R", pageID))
		var content strings.Builder
		content.WriteString("BT\n/F1 12 Tf\n50 792 Td\n16 TL\n")
		for _, ln := range pg {
			fmt.Fprintf(&content, "(%s) Tj\nT*\n", pdfEscape(ln))
		}
		content.WriteString("ET\n")
		cs := []byte(content.String())
		objs[contentID] = []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cs), cs))
		objs[pageID] = []byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentID))
	}
	objs[1] = []byte("<< /Type /Catalog /Pages 2 0 R >>")
	objs[2] = []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	objs[3] = []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	maxID := 0
	for id := range objs {
		if id > maxID {
			maxID = id
		}
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, maxID+1)
	for id := 1; id <= maxID; id++ {
		offsets[id] = buf.Len()
		body := objs[id]
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", id, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", maxID+1)
	for id := 1; id <= maxID; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxID+1, xref)
	return buf.Bytes(), nil
}

// pdfGenerateText 生成 PDF：纯 ASCII 保持轻量 Helvetica 路径；包含中文/非 ASCII
// 时选择系统 TrueType 字体、子集化嵌入并生成 ToUnicode，自读回由调用方校验。
func pdfGenerateText(text string) ([]byte, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("PDF 草稿为空")
	}
	var data []byte
	var e error
	if pdfASCII(text) {
		data, e = pdfGenerateTextASCII(text)
	} else {
		f, gidRune, se := pdfSelectCJKFont(text)
		if se != nil {
			return nil, se
		}
		data, e = pdfGenerateTextCJK(text, f, gidRune)
	}
	if e != nil {
		return nil, e
	}
	// 生成后立即逐页自读回校验：中文不乱码、不丢字、每页非空且与原文（忽略排版空白）一致。
	if _, _, ve := verifyPDFRoundTrip(data, text); ve != nil {
		return nil, fmt.Errorf("PDF 生成后自读回校验失败：%w", ve)
	}
	return data, nil
}

func pdfReadPages(data []byte) ([]string, []string, error) {
	res, pe := pdfExtractText(data)
	if pe != nil {
		return nil, nil, errors.New("PDF 读取失败：" + pe.msg)
	}
	pages := append([]string{}, res.Pages...)
	hasText := false
	for _, p := range pages {
		if strings.TrimSpace(p) != "" {
			hasText = true
			break
		}
	}
	if !hasText {
		return pages, res.Warnings, errors.New("PDF 没有可提取的文本层（可能是扫描件或纯图片）")
	}
	return pages, res.Warnings, nil
}

func pdfReadText(data []byte) (string, []string, error) {
	pages, warns, e := pdfReadPages(data)
	if e != nil {
		return "", warns, e
	}
	text := strings.TrimSpace(strings.Join(pages, "\n\n"))
	return text, warns, nil
}

func pdfNormalizeCheckText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// verifyPDFRoundTrip 逐页读取生成的 PDF 并校验：每页有文本、无替换乱码字符、
// 拼接后的非空白字符与源文本完全一致（确保多页分页与换行不丢字、不串页）。
func verifyPDFRoundTrip(data []byte, source string) ([]string, []string, error) {
	pages, warns, e := pdfReadPages(data)
	if e != nil {
		return pages, warns, e
	}
	if len(pages) == 0 {
		return pages, warns, errors.New("逐页自读回得到 0 页")
	}
	for i, p := range pages {
		if strings.TrimSpace(p) == "" {
			return pages, warns, fmt.Errorf("第 %d 页自读回为空（可能内容溢出或页码树丢失）", i+1)
		}
		if strings.ContainsRune(p, '\uFFFD') {
			return pages, warns, fmt.Errorf("第 %d 页包含替换字符 U+FFFD，中文编码异常", i+1)
		}
	}
	src := []rune(pdfNormalizeCheckText(source))
	got := []rune(pdfNormalizeCheckText(strings.Join(pages, "\n")))
	if string(src) != string(got) {
		pos := 0
		for pos < len(src) && pos < len(got) && src[pos] == got[pos] {
			pos++
		}
		ctx := ""
		if pos < len(src) {
			end := min(pos+12, len(src))
			ctx = fmt.Sprintf(" 原文附近=%q", string(src[pos:end]))
		}
		gotCtx := ""
		if pos < len(got) {
			end := min(pos+12, len(got))
			gotCtx = fmt.Sprintf(" 读回附近=%q", string(got[pos:end]))
		}
		return pages, warns, fmt.Errorf("逐页自读回与原文不一致：页数=%d 原文字符=%d 读回字符=%d 首个差异位置=%d%s%s", len(pages), len(src), len(got), pos, ctx, gotCtx)
	}
	return pages, warns, nil
}

func ReadDocumentBytes(name string, data []byte) (documentView, error) {
	if len(data) == 0 || len(data) > maxDocumentBytes {
		return documentView{}, errors.New("文档为空或超过 8MB 上限")
	}
	format := documentFormatOf(name)
	if format == "" {
		return documentView{}, errors.New("仅支持读取 .docx / .xlsx / .pdf / .txt / .md 文档")
	}
	view := documentView{Name: name, Format: format, Size: len(data)}
	switch format {
	case "docx":
		text, e := docxReadAll(data)
		if e != nil {
			return view, e
		}
		view.Text = text
	case "xlsx":
		sheets, e := xlsxReadSheets(data)
		if e != nil {
			return view, e
		}
		view.Sheets = sheets
		view.Text = xlsxText(sheets)
	case "pdf":
		pages, warns, e := pdfReadPages(data)
		if e != nil {
			return view, e
		}
		view.Pages = pages
		view.Text = strings.TrimSpace(strings.Join(pages, "\n\n"))
		view.Warnings = warns
	case "text":
		if !utf8.Valid(data) {
			return view, errors.New("文本文件不是合法 UTF-8")
		}
		view.Text = strings.TrimSpace(string(data))
		if len([]rune(view.Text)) > 200000 {
			view.Text = string([]rune(view.Text)[:200000])
			view.Warnings = append(view.Warnings, "文本超过 20 万字符，已截断显示")
		}
	}
	return view, nil
}

func GenerateDocument(name, format string, d documentDraft) (documentArtifact, error) {
	f := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "."))
	var data []byte
	var e error
	switch f {
	case "docx":
		data, e = docxGenerate(d)
	case "xlsx":
		sheets, se := normalizeDraftSheets(d)
		if se != nil {
			return documentArtifact{}, se
		}
		data, e = xlsxGenerateSheets(sheets)
	case "pdf":
		blocks := documentDraftBlocks(d)
		if len(blocks) == 0 {
			return documentArtifact{}, errors.New("PDF 草稿为空：请提供 title/content/paragraphs/sections")
		}
		var lines []string
		for _, b := range blocks {
			if b.Heading != "" {
				lines = append(lines, b.Heading)
			}
			if b.Text != "" {
				lines = append(lines, b.Text)
			}
		}
		data, e = pdfGenerateText(strings.Join(lines, "\n"))
	default:
		return documentArtifact{}, errors.New("不支持的文档格式（支持 docx / xlsx / pdf）")
	}
	if e != nil {
		return documentArtifact{}, e
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "研伴文档." + f
	} else {
		if len(name) > 180 || strings.ContainsAny(name, `/\:`) || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 }) >= 0 {
			return documentArtifact{}, errors.New("文档名称不合法（不能包含路径分隔符或控制字符）")
		}
		if !strings.HasSuffix(strings.ToLower(name), "."+f) {
			name += "." + f
		}
	}
	doc, e := ReadDocumentBytes(name, data)
	if e != nil {
		return documentArtifact{}, errors.New("生成的文档自检失败：" + e.Error())
	}
	sum := sha256.Sum256(data)
	return documentArtifact{Name: name, Format: f, Base64: base64.StdEncoding.EncodeToString(data), SHA256: hex.EncodeToString(sum[:]), Size: len(data), Document: doc}, nil
}

func EditDocument(name string, data []byte, from, to string) (documentArtifact, error) {
	if from == "" {
		return documentArtifact{}, errors.New("from 不能为空")
	}
	if len(from) > 5000 || len(to) > 5000 {
		return documentArtifact{}, errors.New("查找/替换文本过长（上限 5000 字符）")
	}
	format := documentFormatOf(name)
	if format == "" || format == "text" {
		return documentArtifact{}, errors.New("仅支持编辑 .docx / .xlsx / .pdf 文档")
	}
	view, e := ReadDocumentBytes(name, data)
	if e != nil {
		return documentArtifact{}, e
	}
	if !strings.Contains(view.Text, from) && format != "xlsx" {
		return documentArtifact{}, errors.New("文档中未找到要替换的连续文字")
	}
	var out []byte
	switch format {
	case "docx":
		replaced := strings.ReplaceAll(view.Text, from, to)
		if replaced == view.Text {
			return documentArtifact{}, errors.New("文档中未找到要替换的连续文字")
		}
		var ps []string
		for _, ln := range strings.Split(replaced, "\n") {
			if strings.TrimSpace(ln) != "" {
				ps = append(ps, ln)
			}
		}
		out, e = docxGenerate(documentDraft{Paragraphs: ps})
	case "xlsx":
		changed := false
		sheets := make([]documentSheet, 0, len(view.Sheets))
		for _, sh := range view.Sheets {
			rows := make([][]string, 0, len(sh.Rows))
			for _, row := range sh.Rows {
				nr := make([]string, len(row))
				for i, cell := range row {
					if strings.Contains(cell, from) {
						nr[i] = strings.ReplaceAll(cell, from, to)
						changed = true
					} else {
						nr[i] = cell
					}
				}
				rows = append(rows, nr)
			}
			sheets = append(sheets, documentSheet{Name: sh.Name, Rows: rows})
		}
		if !changed {
			return documentArtifact{}, errors.New("文档中未找到要替换的连续文字")
		}
		out, e = xlsxGenerateSheets(sheets)
	case "pdf":
		replaced := strings.ReplaceAll(view.Text, from, to)
		if replaced == view.Text {
			return documentArtifact{}, errors.New("文档中未找到要替换的连续文字")
		}
		out, e = pdfGenerateText(replaced)
	}
	if e != nil {
		return documentArtifact{}, e
	}
	doc, e := ReadDocumentBytes(name, out)
	if e != nil {
		return documentArtifact{}, errors.New("编辑后的文档自检失败：" + e.Error())
	}
	sum := sha256.Sum256(out)
	return documentArtifact{Name: name, Format: format, Base64: base64.StdEncoding.EncodeToString(out), SHA256: hex.EncodeToString(sum[:]), Size: len(out), Document: doc}, nil
}
