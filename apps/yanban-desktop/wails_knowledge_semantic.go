package main

// 知识库本地混合检索（不是神经网络向量模型，不冒充真语义嵌入）：
//   1) BM25 关键词精确打分（沿用原分词：中文单字+双字，英文/数字按词）；
//   2) 本地 TF-IDF 向量余弦：字符 1–3 gram + 英文词，向量在查询时基于已落盘
//      的文档块计算（个人知识库规模下无独立索引文件，删除/重启后结果天然一致）；
//   3) 领域同义/概念扩展：内置词表把同义、近义与常见概念改写归并到同一概念簇，
//      查询与正文任一侧命中簇内词时，给该侧向量加入簇内词的加权项，使
//      “字面不同但意思相近”的查询也能命中。
// 局限：同义表是内置的有限领域词表（水文地球化学/科研/办公通用），不是训练出来的
// 语言模型；词表外的隐喻、跨语言改写或复杂推理仍可能漏召回；精确关键词仍由 BM25 保底。
// 如实标注：engine=hybrid，semantic_available=true，semantic_mode=local_tfidf_synonym。

import (
	"math"
	"sort"
	"strings"
)

const (
	knowledgeHybridEngine   = "hybrid"
	knowledgeSemanticMode   = "local_tfidf_synonym"
	knowledgeSemanticVector = "tfidf-char-1to3gram+synonym-clusters-v1"
	knowledgeSemanticNote   = "本地混合检索：BM25 关键词 + 本地 TF-IDF（字符 1–3 gram）余弦 + 领域同义/概念扩展；不是神经网络嵌入模型，内置词表外的语义改写可能漏召回；检索结果随知识库落盘实时计算，删除/重启后一致"

	// 本地 embedding 模式（llama.cpp / OpenAI 兼容接口，见 wails_knowledge_vectors.go）。
	knowledgeSemanticModeEmbedding = "local_embedding_hybrid"
	knowledgeSemanticVectorEmbed   = "local-embedding-unit-vector-v1"
)

// 领域同义/概念簇：同一簇内词视为相近概念，用于查询与正文的本地扩展。
var knowledgeConceptClusters = [][]string{
	{"氟", "氟化物", "高氟", "氟含量", "含氟", "氟超标", "fluoride"},
	{"超标", "风险", "危害", "隐患", "健康", "安全", "暴露", "评价", "超标率", "影响", "毒性"},
	{"成因", "机制", "来源", "富集", "原因", "形成", "控制因素", "驱动", "影响因素", "因子", "来源解析"},
	{"地下水", "含水层", "水体", "潜水", "承压水", "饮用水", "饮水", "groundwater", "水化学"},
	{"去除", "治理", "修复", "处理", "净化", "降氟", "除氟", "控制措施"},
	{"检测", "测定", "分析", "实验", "测试", "监测", "采样", "化验"},
	{"分布", "空间", "区域", "变化", "趋势", "迁移", "富集规律"},
	{"数据", "统计", "模型", "计算", "回归", "相关", "预测", "模拟"},
	{"论文", "写作", "文献", "综述", "图表", "绘图", "投稿", "润色", "摘要"},
	{"吸附", "离子交换", "溶解", "沉淀", "矿物", "水岩作用", "阳离子交换"},
	{"pH", "碱性", "酸碱度", "碱度", "碳酸氢根", "HCO3"},
	{"钙", "Ca", "钙离子", "Ca2+", "方解石", "萤石"},
}

func knowledgeSemanticBaseTokens(s string) []string {
	base := knowledgeTokenize(s)
	// 额外加入中文字符 3-gram，提升语义匹配的区分度（1/2-gram 已由 knowledgeTokenize 提供）。
	var run []rune
	flush := func() {
		if len(run) >= 3 {
			for i := 0; i+3 <= len(run); i++ {
				base = append(base, string(run[i:i+3]))
			}
		}
		run = run[:0]
	}
	for _, r := range strings.ToLower(s) {
		if knowledgeIsCJK(r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	return base
}

func knowledgeSemanticExpand(text string) map[string]float64 {
	out := map[string]float64{}
	for _, t := range knowledgeSemanticBaseTokens(text) {
		out[t] += 1.0
	}
	low := strings.ToLower(text)
	for _, cluster := range knowledgeConceptClusters {
		matched := false
		for _, term := range cluster {
			if strings.Contains(low, strings.ToLower(term)) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		for _, term := range cluster {
			for _, t := range knowledgeSemanticBaseTokens(term) {
				out[t] += 0.35
			}
		}
	}
	return out
}

// knowledgeSearch 混合检索入口：BM25 精确关键词 + 本地 TF-IDF/同义扩展余弦融合。
func knowledgeSearch(all []knowledgeDoc, query string, limit int) []knowledgeHit {
	type chunkInfo struct {
		doc   knowledgeDoc
		chunk knowledgeChunk
		bm25  float64
		cos   float64
		match searchMatch
	}
	hits := []knowledgeHit{}
	if limit <= 0 {
		return hits
	}
	qInfo := newSearchQueryInfo(query)
	if qInfo.Empty || qInfo.TooLong {
		return hits
	}
	// --- BM25（与原实现相同 k1=1.2,b=0.75） ---
	exactTerms := []string{}
	seen := map[string]bool{}
	for _, t := range knowledgeTokenize(query) {
		if !seen[t] {
			seen[t] = true
			exactTerms = append(exactTerms, t)
		}
	}
	var corpus []chunkInfo
	df := map[string]int{}
	totalLen := 0
	// BATCH13 性能优化：doc_name 匹配按文档缓存一次（不再每个 chunk 重复算）；
	// 分词/tf 只做一次并复用于 BM25（不再二次分词）。
	nameMatches := map[string]searchMatch{}
	tfCache := make([]map[string]int, 0)
	dlCache := make([]int, 0)
	for _, doc := range all {
		if doc.Status != "ready" {
			continue
		}
		nameMatch, ok := nameMatches[doc.ID]
		if !ok {
			nameMatch = searchFieldMatchCached(qInfo, searchField{Name: "doc_name", Text: doc.Name, Weight: 20})
			nameMatches[doc.ID] = nameMatch
		}
		for _, chunk := range doc.Chunks {
			tokens := knowledgeTokenize(chunk.Text)
			tf := map[string]int{}
			for _, t := range tokens {
				if seen[t] {
					tf[t]++
				}
			}
			for t := range tf {
				df[t]++
			}
			dl := len(tokens)
			totalLen += dl
			contentMatch := searchFieldMatchCached(qInfo, searchField{Name: "content", Text: chunk.Text, Weight: 0})
			m := nameMatch
			if contentMatch.Score > m.Score {
				m = contentMatch
			}
			corpus = append(corpus, chunkInfo{doc: doc, chunk: chunk, match: m})
			tfCache = append(tfCache, tf)
			dlCache = append(dlCache, dl)
		}
	}
	n := len(corpus)
	if n == 0 {
		return hits
	}
	avgdl := float64(totalLen) / float64(n)
	if avgdl == 0 {
		avgdl = 1
	}
	const k1, b = 1.2, 0.75
	maxBM25 := 0.0
	for idx := range corpus {
		tf := tfCache[idx]
		dl := dlCache[idx]
		score := 0.0
		for _, t := range exactTerms {
			f := float64(tf[t])
			if f == 0 {
				continue
			}
			idf := math.Log(1 + (float64(n)-float64(df[t])+0.5)/(float64(df[t])+0.5))
			score += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(dl)/avgdl))
		}
		corpus[idx].bm25 = score
		if score > maxBM25 {
			maxBM25 = score
		}
	}
	// --- 本地 TF-IDF + 同义/概念扩展余弦（BATCH13：紧凑词项 ID 向量缓存） ---
	qVecRaw := knowledgeSemanticExpand(query)
	if len(qVecRaw) == 0 {
		return hits
	}
	docVecs := make([]compactSemanticVec, n)
	docDF := map[uint32]int{}
	for i := range corpus {
		vec := knowledgeSemanticCompactCached(corpus[i].chunk.Text)
		docVecs[i] = vec
		for _, term := range vec.terms {
			docDF[term.ID]++
		}
	}
	idfID := func(id uint32) float64 {
		return math.Log(float64(n+1)/float64(docDF[id]+1)) + 1.0
	}
	qVec := make(map[uint32]float64, len(qVecRaw))
	qNormSq := 0.0
	for t, tf := range qVecRaw {
		id := knowledgeSemanticIntern(t)
		w := tf * idfID(id)
		qVec[id] = w
		qNormSq += w * w
	}
	qNorm := math.Sqrt(qNormSq)
	if qNorm == 0 {
		return hits
	}
	// 用于召回的查询扩展词（原查询 token + 同义簇扩展 token）
	snippetTerms := append([]string{}, exactTerms...)
	expandedQuery := qVecRaw
	expKeys := make([]string, 0, len(expandedQuery))
	for t := range expandedQuery {
		expKeys = append(expKeys, t)
	}
	sort.Strings(expKeys)
	for _, t := range expKeys {
		if !seen[t] {
			seen[t] = true
			snippetTerms = append(snippetTerms, t)
		}
	}
	exactMulti := []string{}
	for _, t := range exactTerms {
		if len([]rune(t)) >= 2 {
			exactMulti = append(exactMulti, t)
		}
	}
	queryHasMulti := len(exactMulti) > 0
	const semMin = 0.12
	for i := range corpus {
		c := &corpus[i]
		vec := docVecs[i]
		dNormSq := 0.0
		dot := 0.0
		for _, term := range vec.terms {
			w := term.TF * idfID(term.ID)
			dNormSq += w * w
			if qw, ok := qVec[term.ID]; ok {
				dot += qw * w
			}
		}
		dNorm := math.Sqrt(dNormSq)
		cos := 0.0
		if dNorm > 0 {
			cos = dot / (qNorm * dNorm)
		}
		c.cos = cos
		bm25Norm := 0.0
		if maxBM25 > 0 {
			bm25Norm = c.bm25 / maxBM25
		}
		if c.bm25 <= 0 && cos < semMin && c.match.Score == 0 {
			continue
		}
		// 多字查询只靠单个汉字撞车的弱关键词命中不作为结果返回（避免“量子计算机”命中“机制”的“机”）；
		// 拼音/全文直接命中（match.Score>0）不受此弱关键词过滤影响。
		if c.bm25 > 0 && cos < semMin && queryHasMulti && c.match.Score == 0 {
			matchedMulti := false
			for _, t := range exactMulti {
				if tfCache[i][t] > 0 {
					matchedMulti = true
					break
				}
			}
			if !matchedMulti {
				continue
			}
		}
		// 融合：关键词精确匹配优先，语义相似补召回；两者都强时得分最高。
		fused := 0.45*bm25Norm + 0.55*cos
		if c.match.Score > 0 && fused < 0.5 {
			fused = 0.5
		}
		if fused <= 0 {
			continue
		}
		match := "hybrid"
		if c.bm25 <= 0 && cos < semMin && c.match.Score > 0 {
			match = c.match.Kind
			if match == "" {
				match = "pinyin"
			}
		} else if c.bm25 <= 0 {
			match = "semantic"
		} else if cos < semMin {
			match = "keyword"
		}
		hits = append(hits, knowledgeHit{
			DocID: c.doc.ID, DocName: c.doc.Name, ChunkID: c.chunk.ID,
			ChunkIndex: c.chunk.Index, Page: c.chunk.Page,
			SourceRef: c.chunk.SourceRef, Paragraph: c.chunk.Paragraph, Sheet: c.chunk.Sheet, Slide: c.chunk.Slide,
			OffsetStart: c.chunk.OffsetStart, OffsetEnd: c.chunk.OffsetEnd,
			Score:         math.Round(fused*1000) / 1000,
			SemanticScore: math.Round(cos*1000) / 1000,
			Match:         match,
			Snippet:       knowledgeSnippet(c.chunk.Text, snippetTerms),
			Source:        "knowledge",
			MatchKind:     c.match.Kind, MatchField: c.match.Field, rankTier: c.match.RankTier,
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].rankTier != hits[j].rankTier {
			return hits[i].rankTier > hits[j].rankTier
		}
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].DocName != hits[j].DocName {
			return hits[i].DocName < hits[j].DocName
		}
		return hits[i].ChunkIndex < hits[j].ChunkIndex
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// knowledgeHybridMeta 返回未启用本地 embedding 模型（或回退模式）时的引擎说明字段。
func knowledgeHybridMeta() map[string]any {
	return map[string]any{
		"engine":                  knowledgeHybridEngine,
		"semantic_available":      true,
		"semantic_mode":           knowledgeSemanticMode,
		"semantic_vector":         knowledgeSemanticVector,
		"semantic_vector_enabled": false,
		"semantic_note":           knowledgeSemanticNote,
	}
}
