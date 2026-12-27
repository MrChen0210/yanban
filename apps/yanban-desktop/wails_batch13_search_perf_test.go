package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 构造 100 文档 × 100 块 = 10,000 条知识库分块语料（标题+正文混合中文）。
func batch13BuildSearchCorpus(t *testing.T) (*knowledgeStore, *ecosystemService, string) {
	t.Helper()
	dir := t.TempDir()
	ks := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	// 显式停用 embedding 探测，避免本地端口探测噪声影响性能基准（纯 TF-IDF/BM25 + 拼音路径）。
	ks.embedProbeDone = true
	ks.embedReady = false
	ks.embedErr = "benchmark: embedding disabled"
	ks.embedRetryAfter = time.Now().Add(24 * time.Hour)
	docs := make([]knowledgeDoc, 0, 100)
	baseCreated := int64(1798300000000)
	for d := 0; d < 100; d++ {
		var idBytes [16]byte
		idBytes[0] = byte(d + 1)
		id := hex.EncodeToString(idBytes[:])
		chunks := make([]knowledgeChunk, 0, 100)
		topics := []string{"水文监测", "地下水氟调查", "遥感影像解译", "Origin科研绘图", "ArcGIS空间分析", "水质评价"}
		for c := 0; c < 100; c++ {
			text := fmt.Sprintf("第%d号报告第%d段：%s记录。本段包含地下水样品氟含量与电导率数据，结合降雨量和地下水埋深分析变化趋势，形成监测结论与后续建议。",
				d+1, c+1, topics[(d+c)%len(topics)])
			chunks = append(chunks, knowledgeChunk{
				ID: id + ":" + fmt.Sprintf("%d", c), DocID: id, Index: c, Text: text,
				OffsetStart: 0, OffsetEnd: len(text), SourceRef: fmt.Sprintf("第%d段", c+1),
			})
		}
		docs = append(docs, knowledgeDoc{
			ID: id, Name: fmt.Sprintf("地下水研究报告%d", d+1), Kind: "text", Status: "ready",
			Created: baseCreated - int64(d)*1000, UpdatedAtMS: baseCreated - int64(d)*1000,
			Chunks: chunks, ChunkCount: len(chunks), Chars: 100 * 60,
		})
	}
	if err := ks.write(docs); err != nil {
		t.Fatal(err)
	}
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		ks, &skillInstallStore{root: filepath.Join(dir, "installed-skills")})
	// 校验确实有 10k chunks。
	all, e := ks.read()
	if e != nil {
		t.Fatal(e)
	}
	totalChunks := 0
	for _, doc := range all {
		totalChunks += len(doc.Chunks)
	}
	if totalChunks != 10000 {
		t.Fatalf("unexpected corpus chunks: %d", totalChunks)
	}
	return ks, eco, dir
}

func batch13UnifiedSearch(t *testing.T, eco *ecosystemService, query string) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"query": query, "limit": 10, "sources": []string{"knowledge"}})
	res, handled, err := eco.action("tester", "search_unified", raw)
	if !handled || err != nil {
		t.Fatalf("search_unified(%q) handled=%v err=%v", query, handled, err)
	}
	return res.(map[string]any)
}

// 模拟旧 Match 路径每查询逐条现算拼音变体（doc_name 每 chunk 重复 + content 每 chunk）。
func batch13LegacyVariantWork(ks *knowledgeStore) time.Duration {
	all, _ := ks.read()
	start := time.Now()
	for _, doc := range all {
		for _, ch := range doc.Chunks {
			_ = searchPinyinVariants(doc.Name, 32)
			if ini := artifactPinyinInitials(doc.Name); ini != "" {
				_ = ini
			}
			_ = searchPinyinVariants(ch.Text, 32)
			if ini := artifactPinyinInitials(ch.Text); ini != "" {
				_ = ini
			}
		}
	}
	return time.Since(start)
}

func TestBatch13UnifiedSearchPerformanceAndRareFallback(t *testing.T) {
	ks, eco, _ := batch13BuildSearchCorpus(t)
	searchPinyinCacheReset()
	searchBatch13CacheReset()
	defer func() {
		searchPinyinCacheReset()
		searchBatch13CacheReset()
	}()

	queries := []struct {
		name  string
		query string
	}{
		{"full_pinyin", "shuiwen"},
		{"initials", "swjc"},
		{"mixed", "地下水diaocha"},
	}
	type timing struct {
		query         string
		coldMs        float64
		warmAvgMs     float64
		hits          int
		matchKinds    []string
	}
	results := make([]timing, 0, len(queries))
	for _, q := range queries {
		start := time.Now()
		out := batch13UnifiedSearch(t, eco, q.query)
		cold := float64(time.Since(start).Microseconds()) / 1000.0
		count := int(out["count"].(int))
		kinds := []string{}
		if rows, ok := out["results"].([]unifiedSearchItem); ok {
			for i, r := range rows {
				if i >= 3 {
					break
				}
				kinds = append(kinds, r.MatchKind)
			}
		}
		warmStart := time.Now()
		runs := 3
		for i := 0; i < runs; i++ {
			_ = batch13UnifiedSearch(t, eco, q.query)
		}
		warmAvg := float64(time.Since(warmStart).Microseconds()) / 1000.0 / float64(runs)
		results = append(results, timing{q.query, cold, warmAvg, count, kinds})
		if count == 0 {
			t.Fatalf("query %q returned no hits on 10k corpus (kinds=%v)", q.query, kinds)
		}
	}
	legacy := batch13LegacyVariantWork(ks)
	stats := searchPinyinCacheStats()
	t.Logf("BATCH13 search perf 10k chunks: cache=%v index=%v", stats, searchBatch13CacheStats())
	for _, r := range results {
		t.Logf("query=%q cold=%.1fms warm_avg=%.1fms hits=%d top_match_kinds=%v", r.query, r.coldMs, r.warmAvgMs, r.hits, r.matchKinds)
	}
	t.Logf("legacy per-query variation work (10k*(name+content) regenerate) = %.1fms", float64(legacy.Microseconds())/1000.0)

	// 性能门槛（宽松但有区分力）：热查询应明显快于旧路径逐条现算，且不超过 2s。
	oldMs := float64(legacy.Microseconds()) / 1000.0
	for _, r := range results {
		if r.warmAvgMs > 2000 {
			t.Fatalf("warm query %q too slow: %.1fms", r.query, r.warmAvgMs)
		}
		if oldMs > 200 && r.warmAvgMs > oldMs {
			t.Fatalf("warm query %q (%.1fms) not faster than legacy variant work (%.1fms)", r.query, r.warmAvgMs, oldMs)
		}
	}

	// 生僻字兜底边界（独立小库）：
	rdir := t.TempDir()
	rks := &knowledgeStore{path: filepath.Join(rdir, "knowledge.json")}
	rks.embedProbeDone = true
	rks.embedRetryAfter = time.Now().Add(24 * time.Hour)
	docID := "00112233445566778899aabbccddeeff"
	rareText := "龘龘地下水研究记录：采集地下水样品并测定氟含量，记录水温与电导率。"
	if err := rks.write([]knowledgeDoc{{
		ID: docID, Name: "龘龘地下水研究", Kind: "text", Status: "ready",
		Created: 1798300000000, UpdatedAtMS: 1798300000000,
		Content: rareText, ChunkCount: 1,
		Chunks: []knowledgeChunk{{ID: docID + ":0", DocID: docID, Index: 0, Text: rareText, OffsetEnd: len(rareText)}},
	}}); err != nil {
		t.Fatal(err)
	}
	reco := newEcosystemService(rdir,
		&expertStore{path: filepath.Join(rdir, "experts-state.json")},
		&connectorStore{path: filepath.Join(rdir, "connectors-state.json"), getenv: func(string) string { return "" }},
		rks, &skillInstallStore{root: filepath.Join(rdir, "installed-skills")})
	cases := []struct {
		query     string
		wantHit   bool
		wantKinds []string
		note      string
	}{
		{"龘", true, []string{"contains", "exact", "prefix"}, "原文命中（未收录字直接按原字匹配）"},
		{"dxsyj", true, []string{"pinyin"}, "首字母兜底：已知字“地下水研究”首字母，未收录字跳过不伪造"},
		{"龘shui", true, []string{"pinyin"}, "混合查询：汉字原文段 + 已知字拼音段"},
		{"dada", false, nil, "未收录生僻字的全拼无映射，不伪造不命中（边界）"},
	}
	for _, c := range cases {
		out := batch13UnifiedSearch(t, reco, c.query)
		cnt := int(out["count"].(int))
		kinds := []string{}
		if rows, ok := out["results"].([]unifiedSearchItem); ok {
			for _, r := range rows {
				kinds = append(kinds, r.MatchKind)
			}
		}
		if c.wantHit && cnt == 0 {
			t.Fatalf("rare fallback query %q expected hit, got 0 (%s)", c.query, c.note)
		}
		if !c.wantHit && cnt != 0 {
			t.Fatalf("rare fallback query %q expected miss (boundary), got %d hits (%s)", c.query, cnt, c.note)
		}
		foundAllowed := true
		if c.wantHit && len(c.wantKinds) > 0 {
			foundAllowed = false
			for _, k := range kinds {
				for _, w := range c.wantKinds {
					if strings.Contains(k, w) {
						foundAllowed = true
					}
				}
			}
		}
		if c.wantHit && !foundAllowed {
			t.Fatalf("rare fallback query %q unexpected match kinds %v", c.query, kinds)
		}
		t.Logf("rare query=%q hits=%d kinds=%v note=%s", c.query, cnt, kinds, c.note)
	}
}