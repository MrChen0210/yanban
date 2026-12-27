package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ttfTableDirForTest(t *testing.T, data []byte) (map[string]bool, int) {
	t.Helper()
	if len(data) < 12 || binary.BigEndian.Uint32(data[:4]) != 0x00010000 {
		t.Fatalf("bad subset sfnt header")
	}
	nt := int(binary.BigEndian.Uint16(data[4:6]))
	names := map[string]bool{}
	var maxpOff int
	for i := 0; i < nt; i++ {
		p := 12 + i*16
		if p+16 > len(data) {
			t.Fatalf("subset dir truncated")
		}
		tag := string(data[p : p+4])
		off := binary.BigEndian.Uint32(data[p+8 : p+12])
		ln := binary.BigEndian.Uint32(data[p+12 : p+16])
		if uint64(off)+uint64(ln) > uint64(len(data)) {
			t.Fatalf("subset table %s out of bounds", tag)
		}
		names[tag] = true
		if tag == "maxp" {
			maxpOff = int(off)
		}
	}
	if maxpOff+6 > len(data) {
		t.Fatalf("subset missing maxp")
	}
	return names, int(binary.BigEndian.Uint16(data[maxpOff+4 : maxpOff+6]))
}

// TestPDFChineseSubsetEmbedding 验证：中文/中英混合 PDF 生成后自读回一致；
// PDF 中确实嵌入了子集化 TrueType 字体（可被独立解析），体积远小于原字体。
func TestPDFChineseSubsetEmbedding(t *testing.T) {
	text := "地下水氟研究报告\n采样点 S1 氟含量 1.2 mg/L，需关注健康风险。\n第二段：水文地球化学分析（pH、Ca2+、HCO3-）。"
	pdf, e := pdfGenerateText(text)
	if e != nil {
		t.Fatalf("generate chinese pdf: %v", e)
	}
	got, warns, e := pdfReadText(pdf)
	if e != nil {
		t.Fatalf("read back chinese pdf: %v (warns=%v)", e, warns)
	}
	for _, want := range []string{"地下水氟研究报告", "采样点 S1 氟含量 1.2 mg/L", "第二段：水文地球化学分析", "pH、Ca2+、HCO3-"} {
		if !strings.Contains(got, want) {
			t.Fatalf("read back missing %q:\n%s", want, got)
		}
	}
	if !bytes.Contains(pdf, []byte("/Subtype /Type0")) || !bytes.Contains(pdf, []byte("/FontFile2")) || !bytes.Contains(pdf, []byte("/ToUnicode")) {
		t.Fatal("pdf missing Type0/FontFile2/ToUnicode objects")
	}
	// 解析 FontFile2（Flate）并检查其是合法 TrueType 子集
	idx := bytes.Index(pdf, []byte("/Length1 "))
	if idx < 0 {
		t.Fatal("no Length1 in font stream")
	}
	// find "stream\n" after /Length1 dictionary
	sidx := bytes.Index(pdf[idx:], []byte("stream\n"))
	if sidx < 0 {
		t.Fatal("no font stream")
	}
	sidx += idx + len("stream\n")
	eidx := bytes.Index(pdf[sidx:], []byte("\nendstream"))
	if eidx < 0 {
		t.Fatal("no endstream")
	}
	zr, e := zlib.NewReader(bytes.NewReader(pdf[sidx : sidx+eidx]))
	if e != nil {
		t.Fatalf("font stream zlib: %v", e)
	}
	sub, e := io.ReadAll(zr)
	_ = zr.Close()
	if e != nil || len(sub) == 0 {
		t.Fatalf("font stream decode: %v", e)
	}
	names, glyphCount := ttfTableDirForTest(t, sub)
	for _, req := range []string{"glyf", "head", "hhea", "hmtx", "loca", "maxp"} {
		if !names[req] {
			t.Fatalf("subset TTF missing %s", req)
		}
	}
	if glyphCount >= 20000 || glyphCount > 12000 {
		t.Fatalf("subset glyph count not reduced: %d", glyphCount)
	}
	t.Logf("chinese_pdf_bytes=%d subset_ttf_bytes=%d subset_glyphs=%d", len(pdf), len(sub), glyphCount)
	if len(pdf) > 1<<20 {
		t.Fatalf("pdf too large: %d", len(pdf))
	}
	// 对比原字体体积，确认子集化显著变小
	for _, cp := range pdfCJKFontCandidates() {
		if fi, err := os.Stat(cp); err == nil && fi.Size() > 0 {
			if int64(len(sub)) >= fi.Size()/2 {
				t.Fatalf("subset font %d not smaller than half source %d", len(sub), fi.Size())
			}
			break
		}
	}
	// 编辑中文内容（替换中文/数字）后自读回
	art, e := GenerateDocument("报告.pdf", "pdf", documentDraft{Title: "地下水氟研究报告", Content: text})
	if e != nil {
		t.Fatalf("GenerateDocument: %v", e)
	}
	raw, _ := base64.StdEncoding.DecodeString(art.Base64)
	edited, e := EditDocument("报告.pdf", raw, "1.2 mg/L", "2.4 mg/L")
	if e != nil {
		t.Fatalf("EditDocument chinese: %v", e)
	}
	if !strings.Contains(edited.Document.Text, "氟含量 2.4 mg/L") || !strings.Contains(edited.Document.Text, "地下水氟研究报告") {
		t.Fatalf("edited chinese pdf read wrong: %+v", edited.Document)
	}
	edited2, e := EditDocument("报告.pdf", raw, "水文地球化学", "水文化学分析")
	if e != nil || !strings.Contains(edited2.Document.Text, "水文化学分析") {
		t.Fatalf("edit chinese phrase: %v %+v", e, edited2.Document)
	}
}

func TestPDFChineseMissingFontErrorsTruthfully(t *testing.T) {
	old := pdfFontCandidatesOverride
	pdfFontCandidatesOverride = []string{filepath.Join(t.TempDir(), "no-such-font.ttf")}
	defer func() { pdfFontCandidatesOverride = old }()
	if _, e := pdfGenerateText("中文标题"); e == nil || !strings.Contains(e.Error(), "PDF 中文字体不可用") {
		t.Fatalf("missing font should fail truthfully: %v", e)
	}
	// 缺少字形的字符如实报错
	pdfFontCandidatesOverride = nil
	if _, e := pdfGenerateText("测试😀字符"); e == nil || !strings.Contains(e.Error(), "PDF 中文字体不可用") {
		t.Fatalf("missing glyph should fail truthfully: %v", e)
	}
}
