package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestBatch6PDFExternalFixtureGenerate 生成与第五批测试同款的中文长文 PDF 到外部路径，
// 并写出自读回元数据供独立外部解析器（Windows.Data.Pdf WinRT + OCR）核对。
func TestBatch6PDFExternalFixtureGenerate(t *testing.T) {
	out := strings.TrimSpace(os.Getenv("YANBAN_PDF_FIXTURE_OUT"))
	if out == "" {
		t.Skip("set YANBAN_PDF_FIXTURE_OUT to write Chinese long PDF fixture")
	}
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
		t.Fatalf("self readback failed: %v warns=%v", e, warns)
	}
	if len(pages) < 3 || !strings.Contains(pages[0], "MARKER-001") || !strings.Contains(pages[len(pages)-1], "MARKER-090") {
		t.Fatalf("self readback basis unexpected: pages=%d", len(pages))
	}
	charCounts := make([]int, len(pages))
	for i, p := range pages {
		charCounts[i] = len([]rune(strings.TrimSpace(p)))
		if charCounts[i] == 0 || strings.ContainsRune(p, '\uFFFD') {
			t.Fatalf("self readback page %d empty or replacement rune", i+1)
		}
	}
	if e := os.WriteFile(out, raw, 0644); e != nil {
		t.Fatalf("write fixture: %v", e)
	}
	sum := sha256.Sum256(raw)
	meta := map[string]any{
		"file": out, "bytes": len(raw), "sha256": hex.EncodeToString(sum[:]),
		"pages": len(pages), "page_char_counts": charCounts, "warnings": warns,
		"self_read_first_has_marker_001": strings.Contains(pages[0], "MARKER-001"),
		"self_read_last_has_marker_090":  strings.Contains(pages[len(pages)-1], "MARKER-090"),
		"first_expected_title":           "地下水氟研究报告",
		"first_expected_marker":          "MARKER-001",
		"last_expected_marker":           "MARKER-090",
		"generated_at":                   time.Now().Format(time.RFC3339),
	}
	metaRaw, _ := json.MarshalIndent(meta, "", "  ")
	metaPath := out + ".meta.json"
	if e := os.WriteFile(metaPath, metaRaw, 0644); e != nil {
		t.Fatalf("write meta: %v", e)
	}
	t.Logf("pdf_fixture file=%s bytes=%d pages=%d sha256=%s meta=%s first_chars=%d last_chars=%d", out, len(raw), len(pages), meta["sha256"], metaPath, charCounts[0], charCounts[len(charCounts)-1])
}
