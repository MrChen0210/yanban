package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func TestPDFBatch5LongChinesePaginationAndMixedLayout(t *testing.T) {
	var b strings.Builder
	b.WriteString("地下水氟研究报告（长文分页与混排测试）\n")
	for i := 1; i <= 90; i++ {
		fmt.Fprintf(&b, "第%02d段：采样点 S%02d 的氟含量为 %.1f mg/L，pH=7.2，Ca2+ 与 HCO3- 浓度稳定；请关注“健康风险”（高氟区），并复核报告编号 MARKER-%03d。\n",
			i, i, 0.5+float64(i%20)/10, i)
		if i%15 == 0 {
			b.WriteString("章节小结：本段包含 English words、数字 1234567890、标点符号，以及较长的连续中文文本用于验证自动换行与多页分页不会丢字或溢出页面。\n")
		}
	}
	longText := strings.TrimRight(b.String(), "\n")

	art, e := GenerateDocument("长文报告.pdf", "pdf", documentDraft{Title: "地下水氟研究报告（长文分页与混排测试）", Content: strings.Join(strings.Split(longText, "\n")[1:], "\n")})
	if e != nil {
		t.Fatalf("GenerateDocument long pdf: %v", e)
	}
	raw, e := base64.StdEncoding.DecodeString(art.Base64)
	if e != nil {
		t.Fatalf("base64: %v", e)
	}
	pages, warns, e := pdfReadPages(raw)
	if e != nil {
		t.Fatalf("pdfReadPages: %v warns=%v", e, warns)
	}
	if len(pages) < 3 {
		t.Fatalf("expected multi-page long PDF (>=3 pages), got %d pages", len(pages))
	}
	if len(art.Document.Pages) != len(pages) {
		t.Fatalf("document view pages=%d want %d", len(art.Document.Pages), len(pages))
	}
	// 逐页校验：每页非空、无替换乱码字符，拼接后与原文忽略排版空白完全一致。
	for i, p := range pages {
		if strings.TrimSpace(p) == "" {
			t.Fatalf("page %d empty", i+1)
		}
		if strings.ContainsRune(p, '\uFFFD') {
			t.Fatalf("page %d contains U+FFFD", i+1)
		}
	}
	srcNorm := pdfNormalizeCheckText(longText)
	gotNorm := pdfNormalizeCheckText(strings.Join(pages, "\n"))
	if srcNorm != gotNorm {
		sr, gr := []rune(srcNorm), []rune(gotNorm)
		pos := 0
		for pos < len(sr) && pos < len(gr) && sr[pos] == gr[pos] {
			pos++
		}
		t.Fatalf("long pdf roundtrip mismatch: pages=%d src=%d got=%d pos=%d srcCtx=%q gotCtx=%q",
			len(pages), len(sr), len(gr), pos, string(sr[pos:min(pos+16, len(sr))]), string(gr[pos:min(pos+16, len(gr))]))
	}
	for i := 1; i <= 90; i++ {
		marker := fmt.Sprintf("MARKER-%03d", i)
		if !strings.Contains(art.Document.Text, marker) {
			t.Fatalf("marker %s missing from readback", marker)
		}
	}
	// 首页包含开头标记，末页包含结尾标记，确认分页顺序正确。
	if !strings.Contains(pages[0], "MARKER-001") || !strings.Contains(pages[len(pages)-1], "MARKER-090") {
		t.Fatalf("page order wrong: first page has 001=%v last page has 090=%v",
			strings.Contains(pages[0], "MARKER-001"), strings.Contains(pages[len(pages)-1], "MARKER-090"))
	}

	// 版面校验：实际字体度量下每行宽度不超过 maxWidth（495pt），行首无闭合标点、行尾无开括号。
	f, _, e := pdfSelectCJKFont(longText)
	if e != nil {
		t.Fatalf("select font: %v", e)
	}
	const fontSize, maxWidth = 12.0, 495.0
	lines := pdfCJKLayoutLines(f, longText, fontSize, maxWidth)
	if len(lines) < len(pages)*10 {
		t.Fatalf("too few layout lines: %d for %d pages", len(lines), len(pages))
	}
	maxSeen := 0.0
	for i, ln := range lines {
		if ln == "" {
			continue
		}
		w := pdfCJKLineWidth(f, ln, fontSize)
		if w > maxSeen {
			maxSeen = w
		}
		if w > maxWidth+0.05 {
			t.Fatalf("line %d width %.2f exceeds maxWidth %.2f: %q", i, w, maxWidth, ln)
		}
		rs := []rune(ln)
		if i > 0 && pdfCJKIsClosing(rs[0]) {
			t.Fatalf("line %d starts with closing punctuation %q: %q", i, string(rs[0]), ln)
		}
		if pdfCJKIsOpening(rs[len(rs)-1]) {
			t.Fatalf("line %d ends with opening punctuation %q: %q", i, string(rs[len(rs)-1]), ln)
		}
		if strings.IndexFunc(ln, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			t.Fatalf("line %d contains control char: %q", i, ln)
		}
		if strings.IndexFunc(ln, unicode.IsControl) >= 0 {
			t.Fatalf("line %d contains control rune: %q", i, ln)
		}
	}
	// 每页最多 45 行（生成器固定 linesPerPage=45），页数应与行数分页一致。
	wantPages := (len(lines) + 44) / 45
	if wantPages != len(pages) {
		t.Fatalf("page count mismatch: layout lines=%d wantPages=%d actual=%d", len(lines), wantPages, len(pages))
	}
	t.Logf("long_pdf_pages=%d pdf_bytes=%d layout_lines=%d max_line_width=%.2f", len(pages), len(raw), len(lines), maxSeen)
}

func TestPDFBatch5TTCFontCollection(t *testing.T) {
	win := os.Getenv("WINDIR")
	if win == "" {
		win = `C:\Windows`
	}
	var ttcPath string
	for _, p := range []string{filepath.Join(win, "Fonts", "msyh.ttc"), filepath.Join(win, "Fonts", "simsun.ttc")} {
		if fi, e := os.Stat(p); e == nil && fi.Size() > 1024 {
			ttcPath = p
			break
		}
	}
	if ttcPath == "" {
		t.Skip("no system TTC Chinese font available on this machine")
	}
	raw, e := os.ReadFile(ttcPath)
	if e != nil {
		t.Fatalf("read ttc: %v", e)
	}
	faces, e := parseTTFFaces(raw)
	if e != nil || len(faces) == 0 {
		t.Fatalf("parseTTFFaces(%s): faces=%d err=%v", filepath.Base(ttcPath), len(faces), e)
	}
	cjkFaces := 0
	for _, f := range faces {
		if ttfFontHasAnyCJK(f) {
			cjkFaces++
		}
	}
	if cjkFaces == 0 {
		t.Fatalf("TTC %s parsed %d faces but none has CJK cmap", ttcPath, len(faces))
	}
	old := pdfFontCandidatesOverride
	pdfFontCandidatesOverride = []string{ttcPath}
	defer func() { pdfFontCandidatesOverride = old }()

	sample := "微软雅黑字体集合测试：中文 ABC 123 mg/L，标点（测试）。"
	f, _, e := pdfSelectCJKFont(sample)
	if e != nil {
		t.Fatalf("select TTC font: %v", e)
	}
	if f == nil || !strings.HasPrefix(f.name, filepath.Base(ttcPath)) {
		t.Fatalf("selected face name wrong: %+v", f)
	}
	pdf, e := pdfGenerateText(sample)
	if e != nil {
		t.Fatalf("generate with TTC: %v", e)
	}
	if len(pdf) >= 1<<20 || !bytes.Contains(pdf, []byte("/Type0")) || !bytes.Contains(pdf, []byte("/FontFile2")) {
		t.Fatalf("TTC generated pdf invalid: bytes=%d", len(pdf))
	}
	got, warns, e := pdfReadText(pdf)
	if e != nil || !strings.Contains(got, "中文 ABC 123 mg/L") || strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("TTC pdf readback wrong: err=%v warns=%v got=%q", e, warns, got)
	}

	// 损坏的 TTC 必须明确报错而不是 panic 或静默回退。
	bad := []byte("ttcf\x00\x01\x00\x00\x00\x00\x00\x02\x00\x00\x00\x04\x00\x00\x00\x08")
	if _, e := parseTTF(bad); e == nil || !strings.Contains(e.Error(), "TTC") {
		t.Fatalf("bad TTC should error with TTC reason: %v", e)
	}
	badPath := filepath.Join(t.TempDir(), "bad.ttc")
	_ = os.WriteFile(badPath, bad, 0600)
	pdfFontCandidatesOverride = []string{badPath}
	if _, e := pdfGenerateText("中文"); e == nil || !strings.Contains(e.Error(), "PDF 中文字体不可用") {
		t.Fatalf("bad TTC generate should fail truthfully: %v", e)
	}
	t.Logf("ttc_font=%s ttc_faces=%d ttc_cjk_faces=%d chosen_face=%s ttc_pdf_bytes=%d", filepath.Base(ttcPath), len(faces), cjkFaces, f.name, len(pdf))
}

func TestPDFBatch5ScannedAndEncryptedStillError(t *testing.T) {
	scanned := buildTestPDF(map[int][]byte{
		1:  []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2:  []byte("<< /Type /Pages /Kids [10 0 R] /Count 1 >>"),
		10: []byte("<< /Type /Page /Parent 2 0 R /Contents 30 0 R >>"),
		30: pdfStreamObject("", []byte("q 612 0 0 792 0 0 cm /Im1 Do Q"), true),
	}, "")
	if _, e := ReadDocumentBytes("扫描件.pdf", scanned); e == nil || !strings.Contains(e.Error(), "扫描件") {
		t.Fatalf("scanned PDF should report no text layer/scan error: %v", e)
	}
	encrypted := buildTestPDF(map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [] /Count 0 >>"),
	}, "/Encrypt 9 0 R")
	if _, e := ReadDocumentBytes("加密.pdf", encrypted); e == nil || !strings.Contains(e.Error(), "加密") {
		t.Fatalf("encrypted PDF should report encrypted error: %v", e)
	}
}