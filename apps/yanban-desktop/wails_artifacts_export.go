package main

// 产物多格式导出：Word/Excel/PDF 复用 wails_documents.go 的真生成器，
// 图表 PNG 用标准库绘图，演示 PPTX 生成最小合法 OOXML 包。
import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"sort"
	"strconv"
	"strings"
)

// artifactExportBytes 把某版本正文转成目标格式字节。
func artifactExportBytes(a artifact, content, format string) ([]byte, string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "md", "markdown":
		return []byte(content), ".md", nil
	case "txt", "text", "py":
		return []byte(content), "." + format, nil
	case "html":
		return []byte(content), ".html", nil
	case "csv":
		return []byte(sheetToCSV(content)), ".csv", nil
	case "json":
		return []byte(content), ".json", nil
	case "docx":
		doc, err := GenerateDocument(a.Title, "docx", documentDraft{Title: a.Title, Content: content})
		if err != nil {
			return nil, "", err
		}
		data, err := base64.StdEncoding.DecodeString(doc.Base64)
		return data, ".docx", err
	case "pdf":
		doc, err := GenerateDocument(a.Title, "pdf", documentDraft{Title: a.Title, Content: content})
		if err != nil {
			return nil, "", err
		}
		data, err := base64.StdEncoding.DecodeString(doc.Base64)
		return data, ".pdf", err
	case "xlsx":
		rows, err := artifactSheetRows(a, content)
		if err != nil {
			return nil, "", err
		}
		doc, err := GenerateDocument(a.Title, "xlsx", documentDraft{
			Title:  a.Title,
			Sheets: []documentSheet{{Name: "数据", Rows: rows}},
		})
		if err != nil {
			return nil, "", err
		}
		data, err := base64.StdEncoding.DecodeString(doc.Base64)
		return data, ".xlsx", err
	case "png":
		data, err := chartPNG(content)
		return data, ".png", err
	case "pptx":
		data, err := slidesPPTX(a.Title, content)
		return data, ".pptx", err
	}
	return nil, "", fmt.Errorf("不支持的导出格式 %q", format)
}

func parseSheetRows(content string) [][]string {
	text := strings.TrimSpace(content)
	if text == "" {
		return nil
	}
	first := strings.SplitN(text, "\n", 2)[0]
	if strings.Contains(first, "\t") && !strings.Contains(first, ",") {
		var rows [][]string
		for _, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) != "" {
				rows = append(rows, strings.Split(strings.TrimRight(line, "\r"), "\t"))
			}
		}
		return rows
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return [][]string{{content}}
	}
	return rows
}

func sheetToCSV(content string) string {
	rows := parseSheetRows(content)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.WriteAll(rows)
	w.Flush()
	return buf.String()
}

type chartData struct {
	Title          string   `json:"title"`
	Unit           string   `json:"unit"`
	Threshold      *float64 `json:"threshold"`
	ThresholdLabel string   `json:"thresholdLabel"`
	Data           [][]any  `json:"data"`
}

func parseChart(content string) (chartData, error) {
	var d chartData
	if err := json.Unmarshal([]byte(content), &d); err != nil || len(d.Data) == 0 {
		return d, errors.New("图表数据读不出来，无法导出")
	}
	return d, nil
}

func chartValue(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	}
	return 0
}

func artifactSheetRows(a artifact, content string) ([][]string, error) {
	if a.Kind == "chart" || a.Kind == "json" {
		if d, err := parseChart(content); err == nil {
			rows := [][]string{{"类别", "数值"}}
			for _, row := range d.Data {
				if len(row) >= 2 {
					rows = append(rows, []string{fmt.Sprint(row[0]), strconv.FormatFloat(chartValue(row[1]), 'f', -1, 64)})
				}
			}
			return rows, nil
		}
	}
	rows := parseSheetRows(content)
	if len(rows) == 0 {
		return nil, errors.New("表格是空的，无法导出 Excel")
	}
	return rows, nil
}

// chartPNG 绘制柱状图 PNG（与前端 chartSvg 同语义：超限值橙色）。
func chartPNG(content string) ([]byte, error) {
	d, err := parseChart(content)
	if err != nil {
		return nil, err
	}
	const W, H = 1440, 840
	const padL, padR, padT, padB = 110, 40, 70, 90
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	white := color.RGBA{255, 255, 255, 255}
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			img.Set(x, y, white)
		}
	}
	max := 0.0
	for _, row := range d.Data {
		if len(row) >= 2 {
			if v := chartValue(row[1]); v > max {
				max = v
			}
		}
	}
	if d.Threshold != nil && *d.Threshold*1.15 > max {
		max = *d.Threshold * 1.15
	}
	max *= 1.12
	if max <= 0 {
		max = 1
	}
	iw, ih := W-padL-padR, H-padT-padB
	grid := color.RGBA{236, 236, 234, 255}
	for g := 0; g <= 4; g++ {
		y := padT + ih - ih*g/4
		for x := padL; x < W-padR; x++ {
			img.Set(x, y, grid)
		}
	}
	blue := color.RGBA{47, 127, 224, 255}
	orange := color.RGBA{217, 119, 87, 255}
	n := len(d.Data)
	step := float64(iw) / float64(n)
	bw := int(step * 0.58)
	if bw > 92 {
		bw = 92
	}
	if bw < 4 {
		bw = 4
	}
	for i, row := range d.Data {
		if len(row) < 2 {
			continue
		}
		v := chartValue(row[1])
		bh := int(v / max * float64(ih))
		x0 := padL + int(step*float64(i)) + (int(step)-bw)/2
		c := blue
		if d.Threshold != nil && v > *d.Threshold {
			c = orange
		}
		for y := padT + ih - bh; y < padT+ih; y++ {
			for x := x0; x < x0+bw && x < W; x++ {
				if x >= 0 && y >= 0 {
					img.Set(x, y, c)
				}
			}
		}
	}
	if d.Threshold != nil {
		ty := padT + ih - int(*d.Threshold/max*float64(ih))
		for x := padL; x < W-padR; x++ {
			if (x/12)%2 == 0 {
				img.Set(x, ty, orange)
				if ty+1 < H {
					img.Set(x, ty+1, orange)
				}
			}
		}
	}
	axis := color.RGBA{212, 212, 209, 255}
	for x := padL; x < W-padR; x++ {
		img.Set(x, padT+ih, axis)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---- PPTX（最小合法 OOXML） ----

func pptxXmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;")
	return r.Replace(s)
}

type slidePage struct {
	Title string
	Lines []string
}

func parseSlides(content string) []slidePage {
	var pages []slidePage
	for _, part := range strings.Split(content, "\n---\n") {
		page := slidePage{}
		for _, line := range strings.Split(part, "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "#") {
				title := strings.TrimSpace(strings.TrimLeft(t, "# "))
				if page.Title == "" {
					page.Title = title
					continue
				}
				t = title
			}
			t = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(t, "- "), "* "))
			if page.Title == "" && len(page.Lines) == 0 {
				page.Title = t
				continue
			}
			page.Lines = append(page.Lines, t)
		}
		if page.Title == "" {
			page.Title = "未命名页"
		}
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		pages = []slidePage{{Title: "未命名演示"}}
	}
	return pages
}

func slidesPPTX(title, content string) ([]byte, error) {
	pages := parseSlides(content)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(body))
		return err
	}
	var contentTypes strings.Builder
	contentTypes.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/><Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/><Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/><Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>`)
	for i := range pages {
		fmt.Fprintf(&contentTypes, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, i+1)
	}
	contentTypes.WriteString(`</Types>`)
	if err := write("[Content_Types].xml", contentTypes.String()); err != nil {
		return nil, err
	}
	if err := write("_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`); err != nil {
		return nil, err
	}
	var pres strings.Builder
	pres.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:presentation xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>`)
	for i := range pages {
		fmt.Fprintf(&pres, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, i+2)
	}
	pres.WriteString(`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`)
	if err := write("ppt/presentation.xml", pres.String()); err != nil {
		return nil, err
	}
	var presRels strings.Builder
	presRels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>`)
	for i := range pages {
		fmt.Fprintf(&presRels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, i+2, i+1)
	}
	presRels.WriteString(`</Relationships>`)
	if err := write("ppt/_rels/presentation.xml.rels", presRels.String()); err != nil {
		return nil, err
	}
	if err := write("ppt/slideMasters/slideMaster1.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sldMaster xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/></p:spTree></p:cSld><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`); err != nil {
		return nil, err
	}
	if err := write("ppt/slideMasters/_rels/slideMaster1.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/></Relationships>`); err != nil {
		return nil, err
	}
	if err := write("ppt/slideLayouts/slideLayout1.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sldLayout xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld name="Blank"><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/></p:spTree></p:cSld></p:sldLayout>`); err != nil {
		return nil, err
	}
	if err := write("ppt/slideLayouts/_rels/slideLayout1.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`); err != nil {
		return nil, err
	}
	if err := write("ppt/theme/theme1.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Yanban"><a:themeElements><a:clrScheme name="Yanban"><a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1><a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="44546A"/></a:dk2><a:lt2><a:srgbClr val="E7E6E6"/></a:lt2><a:accent1><a:srgbClr val="4472C4"/></a:accent1><a:accent2><a:srgbClr val="ED7D31"/></a:accent2><a:accent3><a:srgbClr val="A5A5A5"/></a:accent3><a:accent4><a:srgbClr val="FFC000"/></a:accent4><a:accent5><a:srgbClr val="5B9BD5"/></a:accent5><a:accent6><a:srgbClr val="70AD47"/></a:accent6><a:hlink><a:srgbClr val="0563C1"/></a:hlink><a:folHlink><a:srgbClr val="954F72"/></a:folHlink></a:clrScheme><a:fontScheme name="Yanban"><a:majorFont><a:latin typeface="Microsoft YaHei"/></a:majorFont><a:minorFont><a:latin typeface="Microsoft YaHei"/></a:minorFont></a:fontScheme><a:fmtScheme name="Yanban"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst><a:lnStyleLst><a:ln><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln></a:lnStyleLst><a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst><a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`); err != nil {
		return nil, err
	}
	textBox := func(id int, name string, x, y, cx, cy int, lines []string, size int, bold bool) string {
		var b strings.Builder
		fmt.Fprintf(&b, `<p:sp><p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square"/><a:lstStyle/>`, id, name, x, y, cx, cy)
		if len(lines) == 0 {
			lines = []string{""}
		}
		for _, line := range lines {
			boldAttr := ""
			if bold {
				boldAttr = ` b="1"`
			}
			fmt.Fprintf(&b, `<a:p><a:r><a:rPr lang="zh-CN" sz="%d"%s/><a:t>%s</a:t></a:r></a:p>`, size, boldAttr, pptxXmlEscape(line))
		}
		b.WriteString(`</p:txBody></p:sp>`)
		return b.String()
	}
	names := make([]string, 0, len(pages))
	for i, page := range pages {
		slide := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><p:sld xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>` +
			textBox(2, "Title", 685800, 457200, 10820400, 1143000, []string{page.Title}, 3200, true) +
			textBox(3, "Body", 685800, 1828800, 10820400, 4572000, page.Lines, 1800, false) +
			`</p:spTree></p:cSld></p:sld>`
		name := fmt.Sprintf("ppt/slides/slide%d.xml", i+1)
		names = append(names, name)
		if err := write(name, slide); err != nil {
			return nil, err
		}
		if err := write(fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", i+1), `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`); err != nil {
			return nil, err
		}
	}
	sort.Strings(names)
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
