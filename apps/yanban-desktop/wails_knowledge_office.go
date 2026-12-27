package main

// BATCH8: 知识库多格式导入解析（标准库 zip + encoding/xml，无重依赖）。
// 支持 PDF / DOCX / XLSX / PPTX / TXT / MD：
//   - 解析失败明确返回错误码与原因，不把失败装成成功；
//   - 每块保留原文偏移（doc.content 的 UTF-8 字节区间）与页码/段落/工作表/幻灯片引用；
//   - 增量重索引：同一文档未变不重复嵌入；变更只重建该文档块并清理其旧向量；
//   - 删除文档同时清除块与向量残留；
//   - 压缩包防御：限制条目数、单条目与总解压大小，拒绝路径穿越与加密/损坏包。

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// BATCH9: 压缩包防护上限作为包级变量（生产默认值不变），便于测试用小限额验证
// zip bomb / 条目数 / 总解压大小分支，不必构造百 MB 级 fixture。
var (
	knowledgeOfficeMaxFiles            = 2000
	knowledgeOfficeMaxEntryBytes int64 = 32 << 20
	knowledgeOfficeMaxTotalBytes int64 = 128 << 20
)

type knowledgeBlock struct {
	Text      string `json:"text"`
	Page      int    `json:"page,omitempty"`      // PDF 页码 1 起
	Paragraph int    `json:"paragraph,omitempty"` // DOCX/TXT/MD 段落号 1 起；XLSX 行号
	Sheet     string `json:"sheet,omitempty"`     // XLSX 工作表名
	Slide     int    `json:"slide,omitempty"`     // PPTX 幻灯片号 1 起
	SourceRef string `json:"source_ref,omitempty"`
}

type knowledgeParsedDoc struct {
	Kind     string
	Blocks   []knowledgeBlock
	Content  string
	Pages    int
	Warnings []string
	Chunks   []knowledgeChunk
}

func knowledgeOfficeError(code, msg string) *pdfError { return &pdfError{code: code, msg: msg} }

func knowledgeParseInput(name string, data []byte) (*knowledgeParsedDoc, *pdfError) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".pdf":
		return knowledgeParsePDF(data)
	case ".txt", ".md", ".markdown":
		return knowledgeParseTextLike(ext, data)
	case ".docx":
		return knowledgeParseDOCX(data)
	case ".xlsx":
		return knowledgeParseXLSX(data)
	case ".pptx":
		return knowledgeParsePPTX(data)
	default:
		if bytes.Contains(data[:min(1024, len(data))], []byte("%PDF-")) {
			return knowledgeParsePDF(data)
		}
		return nil, knowledgeOfficeError("unsupported_type", "只支持 PDF、DOCX、XLSX、PPTX、纯文本（.txt）和 Markdown（.md）")
	}
}

func knowledgeParsePDF(data []byte) (*knowledgeParsedDoc, *pdfError) {
	res, pe := pdfExtractText(data)
	if pe != nil {
		return nil, pe
	}
	out := &knowledgeParsedDoc{Kind: "pdf", Pages: len(res.Pages), Warnings: res.Warnings}
	for i, p := range res.Pages {
		text := strings.TrimSpace(p)
		if text == "" {
			continue
		}
		out.Blocks = append(out.Blocks, knowledgeBlock{
			Text: text, Page: i + 1, SourceRef: fmt.Sprintf("第 %d 页", i+1),
		})
	}
	return out, nil
}

func knowledgeParseTextLike(ext string, data []byte) (*knowledgeParsedDoc, *pdfError) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if !utf8.ValidString(text) {
		return nil, knowledgeOfficeError("encoding", "文本不是 UTF-8 编码，无法导入；请另存为 UTF-8 后重试")
	}
	out := &knowledgeParsedDoc{Kind: "text"}
	parts := strings.Split(text, "\n\n")
	if len(parts) == 1 {
		parts = strings.Split(text, "\n")
	}
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		n := len(out.Blocks) + 1
		out.Blocks = append(out.Blocks, knowledgeBlock{
			Text: trimmed, Page: 0, Paragraph: n, SourceRef: fmt.Sprintf("第 %d 段", n),
		})
	}
	out.Pages = 0
	return out, nil
}

// ---------------- zip helpers ----------------

type knowledgeOfficeZip struct {
	files map[string]*zip.File
	lower map[string]string // lowercase -> actual name (OPC part names are case-insensitive in practice)
}

func knowledgeOpenOfficeZip(data []byte, code, label string) (*knowledgeOfficeZip, *pdfError) {
	if len(data) == 0 {
		return nil, knowledgeOfficeError(code, label+"文件为空")
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return nil, knowledgeOfficeError(code, label+"压缩结构损坏或已加密："+e.Error())
	}
	if len(z.File) > knowledgeOfficeMaxFiles {
		return nil, knowledgeOfficeError("too_large", fmt.Sprintf("%s 条目数超过 %d 上限", label, knowledgeOfficeMaxFiles))
	}
	out := &knowledgeOfficeZip{files: map[string]*zip.File{}, lower: map[string]string{}}
	var total uint64
	for _, f := range z.File {
		rawName := f.Name
		if rawName == "" || strings.HasPrefix(rawName, "__MACOSX/") {
			continue
		}
		if strings.HasPrefix(rawName, "/") || strings.Contains(rawName, "\\") || strings.Contains(rawName, ":") {
			return nil, knowledgeOfficeError(code, label+"压缩包包含非法绝对路径："+rawName)
		}
		name := strings.TrimPrefix(filepath.ToSlash(rawName), "/")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(name)))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") || strings.Contains(clean, "/..") {
			return nil, knowledgeOfficeError(code, label+"压缩包包含非法路径："+f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Flags&0x1 != 0 {
			return nil, knowledgeOfficeError("zip_encrypted", label+"压缩包条目已加密，当前不支持解密："+name)
		}
		if int64(f.UncompressedSize64) > knowledgeOfficeMaxEntryBytes {
			return nil, knowledgeOfficeError("too_large", fmt.Sprintf("%s 压缩包内单文件解压后超过 %d 字节上限：%s", label, knowledgeOfficeMaxEntryBytes, name))
		}
		total += f.UncompressedSize64
		if int64(total) > knowledgeOfficeMaxTotalBytes {
			return nil, knowledgeOfficeError("too_large", fmt.Sprintf("%s 解压后总大小超过 %d 字节上限", label, knowledgeOfficeMaxTotalBytes))
		}
		out.files[clean] = f
		out.lower[strings.ToLower(clean)] = clean
	}
	return out, nil
}

func (z *knowledgeOfficeZip) read(part string) ([]byte, bool, *pdfError) {
	name := strings.TrimPrefix(filepath.ToSlash(part), "/")
	actual, ok := z.lower[strings.ToLower(name)]
	if !ok {
		return nil, false, nil
	}
	f := z.files[actual]
	rc, e := f.Open()
	if e != nil {
		return nil, true, knowledgeOfficeError("corrupt_office", "无法读取 OOXML 条目 "+name+"："+e.Error())
	}
	defer rc.Close()
	raw, e := io.ReadAll(io.LimitReader(rc, knowledgeOfficeMaxEntryBytes+1))
	if e != nil {
		return nil, true, knowledgeOfficeError("corrupt_office", "读取 OOXML 条目 "+name+" 失败："+e.Error())
	}
	if int64(len(raw)) > knowledgeOfficeMaxEntryBytes {
		return nil, true, knowledgeOfficeError("too_large", fmt.Sprintf("OOXML 条目解压后超过 %d 字节：%s", knowledgeOfficeMaxEntryBytes, name))
	}
	return raw, true, nil
}

// ---------------- XML token helpers ----------------

type knowledgeXMLCollector struct {
	stack  []string
	attrs  []map[string]string
	text   []strings.Builder
	inText int
}

func knowledgeXMLAttrs(attrs []xml.Attr) map[string]string {
	out := map[string]string{}
	for _, a := range attrs {
		out[a.Name.Local] = a.Value
	}
	return out
}

func knowledgeDecodeXML(raw []byte, fn func(xml.Token) error) error {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	for {
		tok, e := dec.Token()
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
		if fn != nil {
			if e := fn(tok); e != nil {
				return e
			}
		}
	}
}

// knowledgeExtractXMLParagraphs walks an OOXML part and collects paragraphs
// (<p> locally) from text (<t>), preserving run/space/tab/break boundaries.
func knowledgeExtractXMLParagraphs(raw []byte, paragraphLocal, textLocal string) ([]string, error) {
	out := []string{}
	var cur strings.Builder
	depth := 0
	collecting := false
	textDepth := 0
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if local == paragraphLocal {
				if depth == 0 {
					cur.Reset()
					collecting = true
				}
				depth++
			}
			if collecting && local == textLocal {
				if textDepth == 0 && cur.Len() > 0 {
					// 独立 <t> 之间不自动补空格；制表/换行由对应元素处理。
				}
				textDepth++
			}
			if collecting {
				switch local {
				case "tab":
					if textDepth == 0 {
						cur.WriteByte('\t')
					}
				case "br", "cr":
					if textDepth == 0 {
						cur.WriteByte('\n')
					}
				}
			}
		case xml.CharData:
			if collecting && textDepth > 0 {
				cur.Write(t)
			}
		case xml.EndElement:
			local := t.Name.Local
			if collecting && local == textLocal && textDepth > 0 {
				textDepth--
			}
			if local == paragraphLocal && depth > 0 {
				depth--
				if depth == 0 && collecting {
					text := strings.TrimSpace(cur.String())
					if text != "" {
						out = append(out, text)
					}
					cur.Reset()
					collecting = false
				}
			}
		}
		return nil
	})
	return out, err
}

// ---------------- DOCX ----------------

// knowledgeExtractDOCXBlocks walks word/document.xml in document order:
// normal paragraphs become blocks; table rows become blocks containing cells
// joined with " | " in row/column order, with empty cells preserved in row text.
func knowledgeExtractDOCXBlocks(raw []byte) ([]knowledgeBlock, error) {
	blocks := []knowledgeBlock{}
	nextPara := 0
	emit := func(text, suffix string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		nextPara++
		blocks = append(blocks, knowledgeBlock{
			Text: text, Paragraph: nextPara,
			SourceRef: fmt.Sprintf("第 %d 段%s", nextPara, suffix),
		})
	}
	tblDepth, tblRows := 0, 0
	inCell := false
	inPara, inText := false, false
	var para strings.Builder
	cellLines := []string{}
	rowCells := []string{}
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			switch local {
			case "tbl":
				tblDepth++
				if tblDepth == 1 {
					tblRows = 0
				}
			case "tr":
				if tblDepth > 0 {
					rowCells = []string{}
				}
			case "tc":
				if tblDepth > 0 {
					inCell = true
					cellLines = []string{}
				}
			case "p":
				inPara = true
				inText = false
				para.Reset()
			case "t":
				if inPara {
					inText = true
				}
			case "tab":
				if inPara && !inText {
					para.WriteByte('\t')
				}
			case "br", "cr":
				if inPara && !inText {
					para.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inPara && inText {
				para.Write(t)
			}
		case xml.EndElement:
			local := t.Name.Local
			switch local {
			case "t":
				inText = false
			case "p":
				if inPara {
					text := strings.TrimSpace(para.String())
					if text != "" {
						if tblDepth > 0 && inCell {
							cellLines = append(cellLines, text)
						} else if tblDepth == 0 {
							emit(text, "")
						}
					}
					para.Reset()
					inPara = false
					inText = false
				}
			case "tc":
				if tblDepth > 0 && inCell {
					rowCells = append(rowCells, strings.Join(cellLines, "\n"))
					cellLines = nil
					inCell = false
				}
			case "tr":
				if tblDepth > 0 {
					tblRows++
					rowText := strings.TrimSpace(strings.Join(rowCells, " | "))
					if rowText != "" {
						emit(rowText, fmt.Sprintf("（表格第 %d 行）", tblRows))
					}
					rowCells = nil
				}
			case "tbl":
				if tblDepth > 0 {
					tblDepth--
					if tblDepth == 0 {
						tblRows = 0
					}
				}
			}
		}
		return nil
	})
	return blocks, err
}

func knowledgeParseDOCX(data []byte) (*knowledgeParsedDoc, *pdfError) {
	z, pe := knowledgeOpenOfficeZip(data, "corrupt_docx", "DOCX ")
	if pe != nil {
		return nil, pe
	}
	docXML, ok, pe := z.read("word/document.xml")
	if pe != nil {
		return nil, pe
	}
	if !ok {
		return nil, knowledgeOfficeError("corrupt_docx", "DOCX 缺少 word/document.xml，文件可能损坏或不是有效 DOCX")
	}
	blocks, e := knowledgeExtractDOCXBlocks(docXML)
	if e != nil {
		return nil, knowledgeOfficeError("corrupt_docx", "DOCX XML 解析失败："+e.Error())
	}
	out := &knowledgeParsedDoc{Kind: "docx", Blocks: blocks}
	if len(out.Blocks) == 0 {
		return nil, knowledgeOfficeError("no_text_layer", "DOCX 没有提取到可检索的正文")
	}
	return out, nil
}

// ---------------- XLSX ----------------

func knowledgeParseSharedStrings(raw []byte) ([]string, error) {
	out := []string{}
	if len(raw) == 0 {
		return out, nil
	}
	var cur strings.Builder
	inSI := false
	inT := false
	siDepth := 0
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				if siDepth == 0 {
					cur.Reset()
					inSI = true
				}
				siDepth++
			case "t":
				if inSI {
					inT = true
				}
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "si":
				if siDepth > 0 {
					siDepth--
					if siDepth == 0 {
						out = append(out, cur.String())
						cur.Reset()
						inSI = false
					}
				}
			}
		}
		return nil
	})
	return out, err
}

func knowledgeParseXLSXWorkbook(raw []byte) ([]struct{ Name, RID string }, error) {
	sheets := []struct{ Name, RID string }{}
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
			attrs := knowledgeXMLAttrs(se.Attr)
			sheets = append(sheets, struct{ Name, RID string }{Name: attrs["name"], RID: attrs["id"]})
		}
		return nil
	})
	return sheets, err
}

func knowledgeParseXLSXRels(raw []byte) (map[string]string, error) {
	rels := map[string]string{}
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			attrs := knowledgeXMLAttrs(se.Attr)
			if attrs["Id"] != "" && attrs["Target"] != "" {
				rels[attrs["Id"]] = attrs["Target"]
			}
		}
		return nil
	})
	return rels, err
}

func knowledgeNormalizeXLSXTarget(target string) string {
	t := strings.ReplaceAll(strings.TrimSpace(target), "\\", "/")
	t = strings.TrimPrefix(t, "/")
	if strings.HasPrefix(t, "xl/") {
		return t
	}
	if strings.HasPrefix(t, "../") {
		t = strings.TrimPrefix(t, "../")
	}
	return filepath.ToSlash(filepath.Clean(filepath.Join("xl", t)))
}

type knowledgeXLSXRow struct {
	Row      int
	Cells    []string
	FirstRef string
}

func knowledgeXLSXFormatIsDate(format string) bool {
	// 去掉引号字面量和 [Red]/[$-409] 等方括号段后再判断日期/时间占位符。
	var b strings.Builder
	inQuote, inBracket := false, false
	for _, r := range format {
		switch r {
		case '"':
			inQuote = !inQuote
		case '[':
			if !inQuote {
				inBracket = true
			}
		case ']':
			if !inQuote {
				inBracket = false
			}
		default:
			if !inQuote && !inBracket {
				b.WriteRune(r)
			}
		}
	}
	low := strings.ToLower(b.String())
	for _, ch := range []string{"y", "d", "h", "s"} {
		if strings.Contains(low, ch) {
			return true
		}
	}
	// m 可能是分钟/月；只要没有纯数字格式上下文就视为日期/时间格式。
	return strings.Contains(low, "m")
}

func knowledgeParseXLSXStyles(raw []byte) []bool {
	if len(raw) == 0 {
		return nil
	}
	custom := map[string]string{}
	styles := []bool{}
	inCellXfs := false
	cellXfsDepth := 0
	_ = knowledgeDecodeXML(raw, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := knowledgeXMLAttrs(t.Attr)
			switch t.Name.Local {
			case "numFmt":
				if attrs["numFmtId"] != "" {
					custom[attrs["numFmtId"]] = attrs["formatCode"]
				}
			case "cellXfs":
				inCellXfs = true
				cellXfsDepth = 0
			case "xf":
				if inCellXfs && cellXfsDepth == 0 {
					cellXfsDepth++
					id := attrs["numFmtId"]
					date := false
					if n, e := strconv.Atoi(id); e == nil {
						date = (n >= 14 && n <= 22) || (n >= 27 && n <= 36) || (n >= 45 && n <= 47) || (n >= 50 && n <= 58)
					}
					if fc, ok := custom[id]; ok && knowledgeXLSXFormatIsDate(fc) {
						date = true
					}
					styles = append(styles, date)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "xf":
				if inCellXfs && cellXfsDepth > 0 {
					cellXfsDepth--
				}
			case "cellXfs":
				inCellXfs = false
			}
		}
		return nil
	})
	return styles
}

func knowledgeExcelSerialDate(serial float64) string {
	if math.IsNaN(serial) || math.IsInf(serial, 0) || serial < 0 || serial > 2958465 {
		return strconv.FormatFloat(serial, 'f', -1, 64)
	}
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if serial < 60 {
		// Excel 1900 闰年 bug：serial 1 = 1900-01-01，serial 59 = 1900-02-28。
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	days := int(math.Floor(serial))
	secs := int64(math.Round((serial - float64(days)) * 86400))
	t := base.AddDate(0, 0, days).Add(time.Duration(secs) * time.Second)
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04:05")
}

func knowledgeParseWorksheetRows(raw []byte, shared []string, dateStyles []bool) ([]knowledgeXLSXRow, []string, error) {
	rows := []knowledgeXLSXRow{}
	warnings := []string{}
	curRow := 0
	curRowName := ""
	curCells := []string{}
	firstRef := ""
	cellRef, cellType, cellStyle := "", "", ""
	haveCell := false
	valueText, inlineText, formulaText := "", "", ""
	inV, inIS, inT, inF := false, false, false, false
	hasFormula := false
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := knowledgeXMLAttrs(t.Attr)
			switch t.Name.Local {
			case "row":
				curRow = 0
				if n, e := strconv.Atoi(attrs["r"]); e == nil && n > 0 {
					curRow = n
				}
				curRowName = attrs["r"]
				curCells = []string{}
				firstRef = ""
			case "c":
				cellRef = attrs["r"]
				cellType = strings.ToLower(attrs["t"])
				cellStyle = attrs["s"]
				haveCell = true
				valueText, inlineText, formulaText = "", "", ""
				hasFormula = false
			case "f":
				if haveCell {
					inF = true
					hasFormula = true
				}
			case "v":
				if haveCell && !inF {
					inV = true
				}
			case "is":
				if haveCell {
					inIS = true
				}
			case "t":
				if inIS {
					inT = true
				}
			}
		case xml.CharData:
			if inF {
				formulaText += string(t)
			} else if inV {
				valueText += string(t)
			} else if inT {
				inlineText += string(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "f":
				inF = false
			case "v":
				inV = false
			case "t":
				inT = false
			case "is":
				inIS = false
			case "c":
				if haveCell {
					rawVal := strings.TrimSpace(valueText)
					display := ""
					isDateStyle := false
					if idx, e := strconv.Atoi(strings.TrimSpace(cellStyle)); e == nil && idx >= 0 && idx < len(dateStyles) {
						isDateStyle = dateStyles[idx]
					}
					switch cellType {
					case "s":
						if idx, e := strconv.Atoi(rawVal); e == nil && idx >= 0 && idx < len(shared) {
							display = shared[idx]
						}
					case "inlineStr":
						display = inlineText
					case "b":
						if rawVal == "1" {
							display = "布尔:TRUE"
						} else if rawVal == "0" {
							display = "布尔:FALSE"
						} else if rawVal != "" {
							display = "布尔:" + rawVal
						}
					case "e":
						display = "错误:" + rawVal
					case "d":
						if rawVal != "" {
							display = "日期:" + rawVal
						}
					default:
						if isDateStyle && rawVal != "" {
							if n, e := strconv.ParseFloat(rawVal, 64); e == nil {
								display = "日期:" + knowledgeExcelSerialDate(n)
							} else {
								display = rawVal
							}
						} else if hasFormula && cellType == "str" {
							display = rawVal
						} else {
							display = rawVal
						}
					}
					if hasFormula {
						formula := strings.TrimSpace(formulaText)
						if formula == "" {
							formula = "(未知公式)"
						}
						if strings.TrimSpace(display) != "" {
							display = "公式:" + formula + " 缓存值:" + display
						} else {
							display = "公式:" + formula + "（无缓存值）"
							warnings = append(warnings, fmt.Sprintf("工作表单元格 %s 公式没有缓存值", pickID(cellRef, fmt.Sprintf("R%d", curRow))))
						}
					}
					display = strings.TrimSpace(display)
					if display != "" {
						if firstRef == "" {
							firstRef = strings.TrimSpace(cellRef)
						}
						curCells = append(curCells, display)
					}
					haveCell = false
					valueText, inlineText, formulaText = "", "", ""
					inV, inIS, inT, inF = false, false, false, false
				}
			case "row":
				if len(curCells) > 0 {
					rowNum := curRow
					if rowNum <= 0 && curRowName != "" {
						rowNum, _ = strconv.Atoi(curRowName)
					}
					ref := firstRef
					if ref == "" {
						ref = fmt.Sprintf("A%d", rowNum)
					}
					rows = append(rows, knowledgeXLSXRow{Row: rowNum, Cells: append([]string{}, curCells...), FirstRef: ref})
				}
				curCells = []string{}
			}
		}
		return nil
	})
	return rows, warnings, err
}

func knowledgeParseXLSX(data []byte) (*knowledgeParsedDoc, *pdfError) {
	z, pe := knowledgeOpenOfficeZip(data, "corrupt_xlsx", "XLSX ")
	if pe != nil {
		return nil, pe
	}
	wbRaw, ok, pe := z.read("xl/workbook.xml")
	if pe != nil {
		return nil, pe
	}
	if !ok {
		return nil, knowledgeOfficeError("corrupt_xlsx", "XLSX 缺少 xl/workbook.xml，文件可能损坏或不是有效 XLSX")
	}
	sheets, e := knowledgeParseXLSXWorkbook(wbRaw)
	if e != nil {
		return nil, knowledgeOfficeError("corrupt_xlsx", "XLSX workbook XML 解析失败："+e.Error())
	}
	rels := map[string]string{}
	if relRaw, ok, pe := z.read("xl/_rels/workbook.xml.rels"); pe != nil {
		return nil, pe
	} else if ok {
		if r, e := knowledgeParseXLSXRels(relRaw); e == nil {
			rels = r
		}
	}
	shared := []string{}
	if ssRaw, ok, pe := z.read("xl/sharedStrings.xml"); pe != nil {
		return nil, pe
	} else if ok {
		if ss, e := knowledgeParseSharedStrings(ssRaw); e != nil {
			return nil, knowledgeOfficeError("corrupt_xlsx", "XLSX sharedStrings XML 解析失败："+e.Error())
		} else {
			shared = ss
		}
	}
	var dateStyles []bool
	if stylesRaw, ok, pe := z.read("xl/styles.xml"); pe != nil {
		return nil, pe
	} else if ok {
		dateStyles = knowledgeParseXLSXStyles(stylesRaw)
	}
	out := &knowledgeParsedDoc{Kind: "xlsx"}
	for i, sh := range sheets {
		target := rels[sh.RID]
		if target == "" {
			target = fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		}
		part := knowledgeNormalizeXLSXTarget(target)
		sheetRaw, ok, pe := z.read(part)
		if pe != nil {
			return nil, pe
		}
		if !ok {
			// 有的生成器 rels 缺失/大小写不同：回退按序号找 worksheet。
			sheetRaw, ok, pe = z.read(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1))
			if pe != nil {
				return nil, pe
			}
		}
		if !ok {
			return nil, knowledgeOfficeError("corrupt_xlsx", "XLSX 缺少工作表数据："+sh.Name)
		}
		rows, rowWarnings, e := knowledgeParseWorksheetRows(sheetRaw, shared, dateStyles)
		if e != nil {
			return nil, knowledgeOfficeError("corrupt_xlsx", fmt.Sprintf("XLSX 工作表 %s XML 解析失败：%v", sh.Name, e))
		}
		sheetName := strings.TrimSpace(sh.Name)
		if sheetName == "" {
			sheetName = fmt.Sprintf("Sheet%d", i+1)
		}
		for _, w := range rowWarnings {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s：%s", sheetName, w))
		}
		for _, row := range rows {
			rowNum := row.Row
			if rowNum <= 0 {
				rowNum = len(out.Blocks) + 1
			}
			ref := fmt.Sprintf("%s!A%d", sheetName, rowNum)
			if row.FirstRef != "" {
				ref = fmt.Sprintf("%s!%s", sheetName, row.FirstRef)
			}
			out.Blocks = append(out.Blocks, knowledgeBlock{
				Text: strings.Join(row.Cells, " | "), Paragraph: rowNum, Sheet: sheetName, SourceRef: ref,
			})
		}
	}
	if len(out.Blocks) == 0 {
		return nil, knowledgeOfficeError("no_text_layer", "XLSX 没有提取到可检索的单元格文本")
	}
	return out, nil
}

// ---------------- PPTX ----------------

func knowledgeSlideNumber(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	base = strings.TrimPrefix(base, "slide")
	n, _ := strconv.Atoi(base)
	return n
}

func knowledgeParsePPTXNotes(z *knowledgeOfficeZip, slidePart string, slideNum int) ([]string, *pdfError, bool) {
	if z == nil {
		return nil, nil, false
	}
	base := pathpkg.Base(strings.ReplaceAll(slidePart, "\\", "/"))
	relsPart := "ppt/slides/_rels/" + base + ".rels"
	raw, ok, pe := z.read(relsPart)
	if pe != nil {
		return nil, pe, false
	}
	if !ok {
		return nil, nil, false
	}
	targets := []string{}
	err := knowledgeDecodeXML(raw, func(tok xml.Token) error {
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			attrs := knowledgeXMLAttrs(se.Attr)
			typ, tgt := strings.ToLower(attrs["Type"]), strings.TrimSpace(attrs["Target"])
			if tgt != "" && (strings.Contains(typ, "notesslide") || strings.Contains(strings.ToLower(tgt), "notesslide")) {
				targets = append(targets, tgt)
			}
		}
		return nil
	})
	if err != nil {
		return nil, knowledgeOfficeError("corrupt_pptx", fmt.Sprintf("PPTX 第 %d 张幻灯片备注关系解析失败：%v", slideNum, err)), false
	}
	paras := []string{}
	for _, tgt := range targets {
		t := strings.TrimPrefix(strings.ReplaceAll(tgt, "\\", "/"), "/")
		var part string
		if strings.HasPrefix(strings.ToLower(t), "ppt/") {
			part = pathpkg.Clean(t)
		} else {
			part = pathpkg.Clean(pathpkg.Join("ppt/slides", t))
		}
		notesRaw, ok, pe := z.read(part)
		if pe != nil {
			return nil, pe, false
		}
		if !ok {
			continue
		}
		ps, e := knowledgeExtractXMLParagraphs(notesRaw, "p", "t")
		if e != nil {
			return nil, knowledgeOfficeError("corrupt_pptx", fmt.Sprintf("PPTX 第 %d 张幻灯片备注 XML 解析失败：%v", slideNum, e)), false
		}
		for _, p := range ps {
			if strings.TrimSpace(p) != "" {
				paras = append(paras, strings.TrimSpace(p))
			}
		}
		return paras, nil, len(paras) > 0
	}
	return nil, nil, false
}

func knowledgeParsePPTX(data []byte) (*knowledgeParsedDoc, *pdfError) {
	z, pe := knowledgeOpenOfficeZip(data, "corrupt_pptx", "PPTX ")
	if pe != nil {
		return nil, pe
	}
	slides := []string{}
	for name := range z.files {
		low := strings.ToLower(name)
		if strings.HasPrefix(low, "ppt/slides/slide") && strings.HasSuffix(low, ".xml") && !strings.Contains(low, "/_rels/") {
			slides = append(slides, name)
		}
	}
	if len(slides) == 0 {
		return nil, knowledgeOfficeError("corrupt_pptx", "PPTX 缺少 ppt/slides/slide*.xml，文件可能损坏或不是有效 PPTX")
	}
	sort.Slice(slides, func(i, j int) bool {
		ni, nj := knowledgeSlideNumber(slides[i]), knowledgeSlideNumber(slides[j])
		if ni != nj {
			return ni < nj
		}
		return slides[i] < slides[j]
	})
	out := &knowledgeParsedDoc{Kind: "pptx", Pages: len(slides)}
	for idx, part := range slides {
		raw, ok, pe := z.read(part)
		if pe != nil {
			return nil, pe
		}
		if !ok {
			return nil, knowledgeOfficeError("corrupt_pptx", "PPTX 缺少幻灯片："+part)
		}
		paras, e := knowledgeExtractXMLParagraphs(raw, "p", "t")
		if e != nil {
			return nil, knowledgeOfficeError("corrupt_pptx", fmt.Sprintf("PPTX 第 %d 张幻灯片 XML 解析失败：%v", idx+1, e))
		}
		slideNum := knowledgeSlideNumber(part)
		if slideNum <= 0 {
			slideNum = idx + 1
		}
		if len(paras) > 0 {
			out.Blocks = append(out.Blocks, knowledgeBlock{
				Text: strings.Join(paras, "\n"), Slide: slideNum, SourceRef: fmt.Sprintf("第 %d 张幻灯片", slideNum),
			})
		}
		// 备注文本（有则提取并单独标注来源：第 N 张幻灯片备注）。
		notes, npe, hasNotes := knowledgeParsePPTXNotes(z, part, slideNum)
		if npe != nil {
			return nil, npe
		}
		if hasNotes && len(notes) > 0 {
			out.Blocks = append(out.Blocks, knowledgeBlock{
				Text: strings.Join(notes, "\n"), Slide: slideNum, SourceRef: fmt.Sprintf("第 %d 张幻灯片备注", slideNum),
			})
		}
	}
	if len(out.Blocks) == 0 {
		return nil, knowledgeOfficeError("no_text_layer", "PPTX 没有提取到可检索的文本")
	}
	return out, nil
}

// ---------------- chunking with verifiable offsets ----------------

// knowledgeBuildChunks creates chunks per block with UTF-8 byte offsets into the
// returned full content string. Chunks never cross page/sheet/slide/paragraph
// boundaries, so citations are exact; overlap stays inside the same block.
func knowledgeBuildChunks(docID string, blocks []knowledgeBlock) ([]knowledgeChunk, string, int) {
	var full strings.Builder
	out := []knowledgeChunk{}
	chars := 0
	for _, b := range blocks {
		text := strings.TrimSpace(b.Text)
		if text == "" {
			continue
		}
		if full.Len() > 0 {
			full.WriteString("\n\n")
		}
		blockStart := full.Len()
		full.WriteString(text)
		chars += utf8.RuneCountInString(text)
		runes := []rune(text)
		start := 0
		for start < len(runes) {
			end := min(start+knowledgeChunkRunes, len(runes))
			if end < len(runes) {
				for i := end - 1; i > start+knowledgeChunkRunes*3/5; i-- {
					if strings.ContainsRune("。！？.!?\n", runes[i]) {
						end = i + 1
						break
					}
				}
			}
			sTrim, eTrim := start, end
			for sTrim < eTrim && (runes[sTrim] == ' ' || runes[sTrim] == '\t' || runes[sTrim] == '\n' || runes[sTrim] == '\r') {
				sTrim++
			}
			for eTrim > sTrim && (runes[eTrim-1] == ' ' || runes[eTrim-1] == '\t' || runes[eTrim-1] == '\n' || runes[eTrim-1] == '\r') {
				eTrim--
			}
			if eTrim > sTrim {
				chunkText := string(runes[sTrim:eTrim])
				localStart := len(string(runes[:sTrim]))
				idx := len(out)
				out = append(out, knowledgeChunk{
					ID: fmt.Sprintf("%s:%d", docID, idx), DocID: docID, Index: idx,
					Page: b.Page, Paragraph: b.Paragraph, Sheet: b.Sheet, Slide: b.Slide,
					SourceRef: b.SourceRef, OffsetStart: blockStart + localStart,
					OffsetEnd: blockStart + localStart + len(chunkText), Text: chunkText,
				})
			}
			if end >= len(runes) {
				break
			}
			next := end - knowledgeChunkOverlap
			if next <= start {
				next = start + 1
			}
			start = next
		}
	}
	return out, full.String(), chars
}

func knowledgeChunkSourceText(doc knowledgeDoc, chunk knowledgeChunk) (string, bool) {
	if chunk.OffsetStart < 0 || chunk.OffsetEnd < chunk.OffsetStart || chunk.OffsetEnd > len(doc.Content) {
		return "", false
	}
	return doc.Content[chunk.OffsetStart:chunk.OffsetEnd], true
}
