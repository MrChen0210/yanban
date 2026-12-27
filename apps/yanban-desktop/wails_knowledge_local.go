package main

// 合并说明（1.3.25）：本地 1.3.24 知识库分类/标签/实体图/长期记忆/整理
// 功能，与服务器批次的导入/Office/语义检索并存。文档体仍存
// knowledge.json（服务器数组格式 + 删除墓碑）；分类与记忆存 sidecar
// knowledge-meta.json；1.3.24 的 v2 信封文件读入时自动迁移（见
// wails_knowledge.go readRaw）。knowledgeDB 在此仅作内存聚合视图。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type knowledgeCategory struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created_at_ms"`
}

// knowledgeMemory 长期记忆条目（mem0 思路的本地规则版）。
type knowledgeMemory struct {
	ID          string   `json:"id"`
	Text        string   `json:"text"`
	Scope       string   `json:"scope"` // user | project
	Source      string   `json:"source,omitempty"`
	DocID       string   `json:"doc_id,omitempty"`
	ChunkID     string   `json:"chunk_id,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Created     int64    `json:"created_at_ms"`
	UpdatedAtMS int64    `json:"updated_at_ms"`
	Revision    int      `json:"revision"` // 去重合并次数+1
}

// knowledgeDB 存储 v2 信封；旧版纯 []knowledgeDoc 读入时自动迁移。
type knowledgeDB struct {
	Version    int                 `json:"version"`
	Docs       []knowledgeDoc      `json:"docs"`
	Categories []knowledgeCategory `json:"categories"`
	Memories   []knowledgeMemory   `json:"memories"`
}

func knowledgeDefaultCategories() []knowledgeCategory {
	return []knowledgeCategory{
		{ID: "00000000000000000000000000000001", Name: "论文文献"},
		{ID: "00000000000000000000000000000002", Name: "实验记录"},
		{ID: "00000000000000000000000000000003", Name: "项目资料"},
	}
}

func knowledgeValidID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func knowledgeNewID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

// knowledgeCleanTags 清理标签：去空白/控制字符、去重、限长限量。
func knowledgeCleanTags(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tags {
		t = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, t))
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		if utf8.RuneCountInString(t) > 40 {
			t = string([]rune(t)[:40])
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func (db *knowledgeDB) categoryName(id string) string {
	for _, c := range db.Categories {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

func (db *knowledgeDB) categoryExists(id string) bool {
	return id != "" && db.categoryName(id) != ""
}

type knowledgeSearchOptions struct {
	Limit      int
	CategoryID string
	Tag        string
	Mode       string // hybrid | keyword
	Sort       string // relevance | recent
}

func knowledgeSearchMode(mode string) string {
	if mode == "keyword" {
		return "keyword"
	}
	return "hybrid"
}

func knowledgeHasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

func knowledgeDocInScope(doc knowledgeDoc, opt knowledgeSearchOptions) bool {
	if opt.CategoryID == "none" && doc.CategoryID != "" {
		return false
	}
	if opt.CategoryID != "" && opt.CategoryID != "none" && doc.CategoryID != opt.CategoryID {
		return false
	}
	if opt.Tag != "" && !knowledgeHasTag(doc.Tags, opt.Tag) {
		return false
	}
	return true
}

type knowledgeCategoryView struct {
	knowledgeCategory
	Documents int `json:"documents"`
	Ready     int `json:"ready"`
}

func knowledgeCategoryViews(db *knowledgeDB) []knowledgeCategoryView {
	out := make([]knowledgeCategoryView, 0, len(db.Categories)+1)
	uncat := knowledgeCategoryView{knowledgeCategory: knowledgeCategory{Name: "未分类"}}
	for _, c := range db.Categories {
		v := knowledgeCategoryView{knowledgeCategory: c}
		for _, d := range db.Docs {
			if d.CategoryID == c.ID {
				v.Documents++
				if d.Status == "ready" {
					v.Ready++
				}
			}
		}
		out = append(out, v)
	}
	for _, d := range db.Docs {
		if d.CategoryID == "" {
			uncat.Documents++
			if d.Status == "ready" {
				uncat.Ready++
			}
		}
	}
	return append(out, uncat)
}

func knowledgeOverview(db *knowledgeDB) map[string]any {
	ready, failed, chunks, chars := 0, 0, 0, 0
	tagCount := map[string]int{}
	for _, doc := range db.Docs {
		if doc.Status == "ready" {
			ready++
			chunks += doc.ChunkCount
			chars += doc.Chars
		} else {
			failed++
		}
		for _, t := range doc.Tags {
			tagCount[t]++
		}
	}
	type tagView struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	tags := []tagView{}
	for name, count := range tagCount {
		tags = append(tags, tagView{name, count})
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Name < tags[j].Name
	})
	entities := knowledgeEntityViews(db, 100000)
	relations := 0
	for _, e := range entities {
		relations += e.Relations
	}
	return map[string]any{
		"documents": len(db.Docs), "ready": ready, "failed": failed,
		"chunks": chunks, "chars": chars,
		"categories": knowledgeCategoryViews(db),
		"tags":       tags,
		"memories":   len(db.Memories),
		"entities":   len(entities), "relations": relations / 2,
		"engine": "bm25+entity-graph", "semantic_available": false,
		"semantic_note": "关键词全文检索 + 实体关系扩展（规则抽取，非模型）；语义检索（按意思找）尚未接入",
	}
}

// knowledgeBackfill 给旧文档补实体/摘要（内存版，organize 时落盘）。
func knowledgeBackfill(db *knowledgeDB) {
	for i := range db.Docs {
		if db.Docs[i].Status == "ready" && len(db.Docs[i].Entities) == 0 && len(db.Docs[i].Chunks) > 0 {
			knowledgeEnrichDoc(&db.Docs[i])
		}
	}
}

// knowledgeEnrichDoc 抽取文档实体/关键词、摘录摘要，并给每块标实体。
func knowledgeEnrichDoc(doc *knowledgeDoc) {
	var full strings.Builder
	for _, c := range doc.Chunks {
		full.WriteString(c.Text)
		full.WriteString("\n")
	}
	doc.Entities = knowledgeExtractEntities(doc.Name, full.String(), 14)
	doc.Summary = knowledgeExcerptSummary(full.String())
	for i := range doc.Chunks {
		var ents []string
		lower := strings.ToLower(doc.Chunks[i].Text)
		for _, e := range doc.Entities {
			if strings.Contains(lower, strings.ToLower(e)) {
				ents = append(ents, e)
			}
		}
		for _, e := range knowledgeRegexEntities(doc.Chunks[i].Text) {
			found := false
			for _, x := range ents {
				if strings.EqualFold(x, e) {
					found = true
				}
			}
			if !found {
				ents = append(ents, e)
			}
		}
		if len(ents) > 8 {
			ents = ents[:8]
		}
		doc.Chunks[i].Entities = ents
	}
}

func knowledgeExcerptSummary(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= 180 {
		return text
	}
	cut := 180
	for i := 120; i < 180 && i < len(runes); i++ {
		if strings.ContainsRune("。！？.!?", runes[i]) {
			cut = i + 1
		}
	}
	return string(runes[:cut]) + "…"
}

var (
	knowledgeCodeRe  = regexp.MustCompile(`\b[A-Za-z]{1,6}\d{1,4}(?:[-_][A-Za-z0-9]+)?\b`)
	knowledgeAcroRe  = regexp.MustCompile(`\b[A-Z][A-Z0-9]{1,9}\b`)
	knowledgeCapRe   = regexp.MustCompile(`\b[A-Z][a-z]{2,}(?:\s+[A-Z][a-z]{2,}){0,2}\b`)
	knowledgeUnitRe  = regexp.MustCompile(`\d+(?:\.\d+)?\s*(?:mg/L|μg/L|ug/L|g/L|mol/L|mmol/L|℃|%|mg/kg|μg/g)`)
	knowledgeQuoteRe = regexp.MustCompile(`[《「“]([^》」”]{2,24})[》」”]`)
)

// knowledgeRegexEntities 专名类实体：编号、缩略词、首字母大写词组、数值单位、引号术语。
func knowledgeRegexEntities(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] {
			return
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	for _, m := range knowledgeQuoteRe.FindAllStringSubmatch(text, 20) {
		add(m[1])
	}
	for _, re := range []*regexp.Regexp{knowledgeCodeRe, knowledgeUnitRe, knowledgeAcroRe, knowledgeCapRe} {
		for _, m := range re.FindAllString(text, 40) {
			// 句首普通英文词不是实体：单大写词且全小写尾巴时要求在文中出现≥2次或带空格词组
			if re == knowledgeCapRe && !strings.Contains(m, " ") &&
				strings.Count(text, m) < 2 {
				continue
			}
			add(m)
		}
	}
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

var knowledgeStopRunes = map[rune]bool{}

func init() {
	for _, r := range "的了和与及在是为对有也就不而等被把让从到于其这那之们我你他她它" { // 只停虚词；上下中年月等是实义字（地下水）不能杀
		knowledgeStopRunes[r] = true
	}
}

// knowledgeExtractEntities 规则抽取：标题词 + 专名类 + 高频中文词组（2-4 字）。
// 这是 LightRAG 实体抽取的无模型降级版，质量边界如实标注在界面上。
func knowledgeExtractEntities(title, text string, limit int) []string {
	type cand struct {
		name  string
		score float64
	}
	scores := map[string]float64{}
	bump := func(name string, w float64) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		scores[name] += w
	}
	for _, e := range knowledgeRegexEntities(text) {
		bump(e, 80+float64(min(20, strings.Count(text, e)))*2) // 专名/编号/单位优先于词组
	}
	// 标题去掉扩展名后的中文词组权重最高
	base := strings.TrimSuffix(title, filepath.Ext(title))
	for _, g := range knowledgeCJKGrams(base) {
		if len([]rune(g)) >= 3 {
			bump(g, 40)
		}
	}
	// 高频中文词组：频次 × 长度，含停用字整组淘汰
	counts := map[string]int{}
	for _, g := range knowledgeCJKGrams(text) {
		counts[g]++
	}
	for g, n := range counts {
		l := len([]rune(g))
		minFreq := 6
		if l >= 3 {
			minFreq = 3
		}
		if n >= minFreq {
			bump(g, math.Sqrt(float64(n))*float64(l)*float64(l-1)*2)
		}
	}
	var cands []cand
	for name, score := range scores {
		cands = append(cands, cand{name, score})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].name < cands[j].name
	})
	var out []string
	for _, c := range cands {
		// 已选长词包含的短词不再重复入选（如 地下水氟 已选则丢 地下水/下水氟）
		contained := false
		for _, picked := range out {
			if picked != c.name && (strings.Contains(picked, c.name) ||
				knowledgeSharesRun(picked, c.name, 3)) {
				contained = true
				break
			}
		}
		if contained {
			continue
		}
		out = append(out, c.name)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// knowledgeSharesRun 两词是否共享长度>=n 的连续子串（去滑窗重叠词组）。
func knowledgeSharesRun(a, b string, n int) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < n || len(rb) < n {
		return false
	}
	for i := 0; i+n <= len(ra); i++ {
		if strings.Contains(b, string(ra[i:i+n])) {
			return true
		}
	}
	return false
}

// knowledgeCJKGrams 中文连续段的 2-4 字词组（含停用字的丢弃）。
func knowledgeCJKGrams(text string) []string {
	var out []string
	var run []rune
	flush := func() {
		for l := 2; l <= 4; l++ {
			for i := 0; i+l <= len(run); i++ {
				g := run[i : i+l]
				bad := false
				for _, r := range g {
					if knowledgeStopRunes[r] {
						bad = true
						break
					}
				}
				if !bad {
					out = append(out, string(g))
				}
			}
		}
		run = run[:0]
	}
	for _, r := range text {
		if knowledgeIsCJK(r) {
			run = append(run, r)
			if len(run) > 2000 { // 防长文爆炸，分段刷
				flush()
			}
		} else if len(run) > 0 {
			flush()
		}
	}
	if len(run) > 0 {
		flush()
	}
	return out
}

// knowledgeAutoCategory 按文件名/实体/摘要的关键词猜分类；猜不中回未分类。
func knowledgeAutoCategory(db *knowledgeDB, doc knowledgeDoc) string {
	hay := strings.ToLower(doc.Name + " " + strings.Join(doc.Entities, " ") + " " + doc.Summary)
	rules := []struct {
		category string
		words    []string
	}{
		{"实验记录", []string{"实验", "记录", "样品", "浸提", "测定", "数据表", "lab", "experiment"}},
		{"论文文献", []string{"论文", "文献", "研究", "期刊", "abstract", "journal", "paper", "review", "综述"}},
		{"项目资料", []string{"项目", "方案", "报告", "计划", "需求", "project", "proposal"}},
	}
	for _, rule := range rules {
		for _, w := range rule.words {
			if strings.Contains(hay, w) {
				for _, c := range db.Categories {
					if c.Name == rule.category {
						return c.ID
					}
				}
				return ""
			}
		}
	}
	return ""
}

// knowledgeEntityNeighbors 查询实体 -> 共现邻居权重（同块共现次数）。
func knowledgeEntityNeighbors(db *knowledgeDB, query string, opt knowledgeSearchOptions) map[string]float64 {
	ql := strings.ToLower(query)
	// 查询词组（双字以上）与实体互含都算命中：查「地下水氟」应命中
	// 实体「地下水氟超标」，查长问句应命中其中的实体名。
	var qterms []string
	for _, t := range knowledgeTokenize(query) {
		if len([]rune(t)) >= 2 {
			qterms = append(qterms, t)
		}
	}
	matched := map[string]bool{}
	for _, doc := range db.Docs {
		if doc.Status != "ready" || !knowledgeDocInScope(doc, opt) {
			continue
		}
		for _, e := range doc.Entities {
			el := strings.ToLower(e)
			if len([]rune(e)) < 2 {
				continue
			}
			if strings.Contains(ql, el) || strings.Contains(el, ql) {
				matched[e] = true
				continue
			}
			for _, t := range qterms {
				if strings.Contains(el, t) {
					matched[e] = true
					break
				}
			}
		}
	}
	if len(matched) == 0 {
		return nil
	}
	neighbors := map[string]float64{}
	for _, doc := range db.Docs {
		if doc.Status != "ready" || !knowledgeDocInScope(doc, opt) {
			continue
		}
		for _, chunk := range doc.Chunks {
			hit := false
			for _, e := range chunk.Entities {
				if matched[e] {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			for _, e := range chunk.Entities {
				if !matched[e] {
					neighbors[e]++
				}
			}
		}
	}
	// 只留权重最高的 12 个邻居，避免扩展把结果冲淡
	if len(neighbors) > 12 {
		type kv struct {
			k string
			v float64
		}
		var list []kv
		for k, v := range neighbors {
			list = append(list, kv{k, v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].v > list[j].v })
		neighbors = map[string]float64{}
		for _, item := range list[:12] {
			neighbors[item.k] = item.v
		}
	}
	return neighbors
}

type knowledgeEntityView struct {
	Name      string `json:"name"`
	Documents int    `json:"documents"`
	Chunks    int    `json:"chunks"`
	Relations int    `json:"relations"`
}

func knowledgeEntityViews(db *knowledgeDB, limit int) []knowledgeEntityView {
	docs := map[string]map[string]bool{}
	chunks := map[string]int{}
	rel := map[string]map[string]bool{}
	for _, doc := range db.Docs {
		if doc.Status != "ready" {
			continue
		}
		for _, chunk := range doc.Chunks {
			for _, e := range chunk.Entities {
				if docs[e] == nil {
					docs[e] = map[string]bool{}
					rel[e] = map[string]bool{}
				}
				docs[e][doc.ID] = true
				chunks[e]++
				for _, other := range chunk.Entities {
					if other != e {
						rel[e][other] = true
					}
				}
			}
		}
	}
	out := []knowledgeEntityView{}
	for name := range chunks {
		out = append(out, knowledgeEntityView{name, len(docs[name]), chunks[name], len(rel[name])})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Chunks != out[j].Chunks {
			return out[i].Chunks > out[j].Chunks
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// knowledgeGraph 实体关系图：entity 为空给全局热门图，否则给该实体的邻居图。
func knowledgeGraph(db *knowledgeDB, entity string, limit int) map[string]any {
	edgeCount := map[[2]string]int{}
	nodeChunks := map[string]int{}
	for _, doc := range db.Docs {
		if doc.Status != "ready" {
			continue
		}
		for _, chunk := range doc.Chunks {
			ents := chunk.Entities
			for _, e := range ents {
				nodeChunks[e]++
			}
			for i := 0; i < len(ents); i++ {
				for j := i + 1; j < len(ents); j++ {
					a, b := ents[i], ents[j]
					if a > b {
						a, b = b, a
					}
					edgeCount[[2]string{a, b}]++
				}
			}
		}
	}
	type edge struct {
		From   string `json:"from"`
		To     string `json:"to"`
		Weight int    `json:"weight"`
	}
	var edges []edge
	keep := map[string]bool{}
	if entity != "" {
		keep[entity] = true
	}
	for pair, wgt := range edgeCount {
		if entity != "" && pair[0] != entity && pair[1] != entity {
			continue
		}
		edges = append(edges, edge{pair[0], pair[1], wgt})
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].Weight > edges[j].Weight })
	if len(edges) > limit*2 {
		edges = edges[:limit*2]
	}
	for _, e := range edges {
		keep[e.From] = true
		keep[e.To] = true
	}
	if entity == "" {
		// 全局图只留热门节点
		views := knowledgeEntityViews(db, limit)
		keep = map[string]bool{}
		for _, v := range views {
			keep[v.Name] = true
		}
		filtered := edges[:0]
		for _, e := range edges {
			if keep[e.From] && keep[e.To] {
				filtered = append(filtered, e)
			}
		}
		edges = filtered
	}
	type node struct {
		Name   string `json:"name"`
		Chunks int    `json:"chunks"`
	}
	nodes := []node{}
	for name := range keep {
		nodes = append(nodes, node{name, nodeChunks[name]})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Chunks > nodes[j].Chunks })
	if edges == nil {
		edges = []edge{}
	}
	return map[string]any{"entity": entity, "nodes": nodes, "edges": edges,
		"note": "实体由规则抽取（专名/编号/高频词组），同块共现为关系；非模型理解"}
}

func knowledgeRelatedDocs(db *knowledgeDB, doc knowledgeDoc, limit int) []map[string]any {
	mine := map[string]bool{}
	for _, e := range doc.Entities {
		mine[e] = true
	}
	type rel struct {
		doc    knowledgeDoc
		shared []string
	}
	var rels []rel
	for _, other := range db.Docs {
		if other.ID == doc.ID || other.Status != "ready" {
			continue
		}
		var shared []string
		for _, e := range other.Entities {
			if mine[e] {
				shared = append(shared, e)
			}
		}
		if len(shared) > 0 {
			rels = append(rels, rel{other, shared})
		}
	}
	sort.Slice(rels, func(i, j int) bool { return len(rels[i].shared) > len(rels[j].shared) })
	out := []map[string]any{}
	for _, r := range rels {
		out = append(out, map[string]any{"id": r.doc.ID, "name": r.doc.Name,
			"shared_entities": r.shared, "category_name": db.categoryName(r.doc.CategoryID)})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func knowledgeRelatedChunks(db *knowledgeDB, doc knowledgeDoc, chunk knowledgeChunk, limit int) []knowledgeHit {
	mine := map[string]bool{}
	for _, e := range chunk.Entities {
		mine[e] = true
	}
	if len(mine) == 0 {
		return []knowledgeHit{}
	}
	type rel struct {
		hit    knowledgeHit
		shared int
	}
	var rels []rel
	for _, other := range db.Docs {
		if other.Status != "ready" {
			continue
		}
		for _, c := range other.Chunks {
			if c.ID == chunk.ID {
				continue
			}
			shared := 0
			var first string
			for _, e := range c.Entities {
				if mine[e] {
					shared++
					if first == "" {
						first = e
					}
				}
			}
			if shared == 0 {
				continue
			}
			rels = append(rels, rel{knowledgeHit{
				DocID: other.ID, DocName: other.Name, ChunkID: c.ID,
				ChunkIndex: c.Index, Page: c.Page, Score: float64(shared),
				Snippet:      knowledgeSnippet(c.Text, []string{first}),
				CategoryName: db.categoryName(other.CategoryID),
				Entities:     c.Entities, Via: "实体关联：共享实体 " + first,
			}, shared})
		}
	}
	sort.Slice(rels, func(i, j int) bool { return rels[i].shared > rels[j].shared })
	out := []knowledgeHit{}
	for _, r := range rels {
		out = append(out, r.hit)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ---- 记忆条目（mem0 思路：写入去重合并、按相关性召回）----

type knowledgeMemoryHit struct {
	knowledgeMemory
	Score float64 `json:"score"`
}

func knowledgeMemorySimilarity(a, b string) float64 {
	setA, setB := map[string]bool{}, map[string]bool{}
	for _, t := range knowledgeTokenize(a) {
		setA[t] = true
	}
	for _, t := range knowledgeTokenize(b) {
		setB[t] = true
	}
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	inter := 0
	for t := range setA {
		if setB[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(setA)+len(setB)-inter)
}

func (s *knowledgeStore) knowledgeMemoryAdd(w http.ResponseWriter, q knowledgeRequest,
	db *knowledgeDB, save func() bool, emit func(any)) {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		text = strings.TrimSpace(q.Question)
	}
	if text == "" || utf8.RuneCountInString(text) > 4000 {
		knowledgeFail(w, 400, "invalid_memory", "记忆内容不能为空且不超过 4000 字")
		return
	}
	scope := q.Scope
	if scope == "" {
		scope = "user"
	}
	if scope != "user" && scope != "project" {
		knowledgeFail(w, 400, "invalid_scope", "记忆层级只能是 user 或 project")
		return
	}
	source := strings.TrimSpace(q.Source)
	docID, chunkID := q.ID, q.ChunkID
	if chunkID != "" {
		if chunk, doc, ok := knowledgeFindChunk(db.Docs, chunkID); ok {
			docID = doc.ID
			if source == "" {
				source = fmt.Sprintf("《%s》%s", doc.Name,
					knowledgeCiteLoc(knowledgeHit{Page: chunk.Page, ChunkIndex: chunk.Index}))
			}
		} else {
			knowledgeFail(w, 404, "chunk_not_found", "要收藏的原文块不存在")
			return
		}
	}
	if source == "" {
		source = "手动添加"
	}
	now := s.clock().UnixMilli()
	// 去重合并：与已有记忆高度相似则更新那条，不堆重复（mem0 的 update 思路）。
	for i := range db.Memories {
		if db.Memories[i].Scope != scope {
			continue
		}
		if knowledgeMemorySimilarity(db.Memories[i].Text, text) >= 0.8 {
			if utf8.RuneCountInString(text) >= utf8.RuneCountInString(db.Memories[i].Text) {
				db.Memories[i].Text = text
			}
			db.Memories[i].Source = source
			db.Memories[i].DocID = docID
			db.Memories[i].ChunkID = chunkID
			if tags := knowledgeCleanTags(q.Tags); len(tags) > 0 {
				db.Memories[i].Tags = tags
			}
			db.Memories[i].UpdatedAtMS = now
			db.Memories[i].Revision++
			if save() {
				emit(map[string]any{"memory": db.Memories[i], "merged": true})
			}
			return
		}
	}
	if len(db.Memories) >= 5000 {
		knowledgeFail(w, 409, "memory_limit", "记忆条目已达上限（5000）")
		return
	}
	id, err := knowledgeNewID()
	if err != nil {
		knowledgeFail(w, 500, "id_failed", "无法分配记忆编号")
		return
	}
	mem := knowledgeMemory{ID: id, Text: text, Scope: scope, Source: source,
		DocID: docID, ChunkID: chunkID, Tags: knowledgeCleanTags(q.Tags),
		Created: now, UpdatedAtMS: now, Revision: 1}
	db.Memories = append(db.Memories, mem)
	if save() {
		emit(map[string]any{"memory": mem, "merged": false})
	}
}

func knowledgeSearchMemories(db *knowledgeDB, query string, limit int) []knowledgeMemoryHit {
	terms := map[string]bool{}
	for _, t := range knowledgeTokenize(query) {
		terms[t] = true
	}
	out := []knowledgeMemoryHit{}
	for _, m := range db.Memories {
		score := 0.0
		seen := map[string]bool{}
		for _, t := range knowledgeTokenize(m.Text + " " + strings.Join(m.Tags, " ")) {
			if terms[t] && !seen[t] {
				seen[t] = true
				score += 1
				if len([]rune(t)) >= 2 {
					score += 1 // 双字/整词命中比单字更可信
				}
			}
		}
		if score > 0 {
			out = append(out, knowledgeMemoryHit{m, score})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].UpdatedAtMS > out[j].UpdatedAtMS
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// knowledgeOrganize 立即整理：重抽实体/摘要、记忆精确去重，返回真实计数报告。
func knowledgeOrganize(db *knowledgeDB) map[string]any {
	docs := 0
	for i := range db.Docs {
		if db.Docs[i].Status == "ready" {
			knowledgeEnrichDoc(&db.Docs[i])
			docs++
		}
	}
	seen := map[string]int{}
	kept := db.Memories[:0]
	removed := 0
	for _, m := range db.Memories {
		key := m.Scope + "\x00" + strings.Join(strings.Fields(strings.ToLower(m.Text)), " ")
		if idx, ok := seen[key]; ok {
			kept[idx].Revision += m.Revision
			if m.UpdatedAtMS > kept[idx].UpdatedAtMS {
				kept[idx].UpdatedAtMS = m.UpdatedAtMS
			}
			removed++
			continue
		}
		seen[key] = len(kept)
		kept = append(kept, m)
	}
	db.Memories = kept
	ov := knowledgeOverview(db)
	return map[string]any{
		"documents_reindexed": docs,
		"entities":            ov["entities"], "relations": ov["relations"],
		"memories": len(db.Memories), "duplicate_memories_removed": removed,
		"summary": fmt.Sprintf("已整理 %d 份文档，抽取 %v 个实体、%v 条关系；记忆 %d 条（合并重复 %d 条）",
			docs, ov["entities"], ov["relations"], len(db.Memories), removed),
	}
}

// ---- PDF 解析（纯标准库）----

// ---- sidecar：分类与长期记忆（knowledge-meta.json）----

type knowledgeMeta struct {
	Categories []knowledgeCategory `json:"categories"`
	Memories   []knowledgeMemory   `json:"memories"`
}

func (s *knowledgeStore) metaPath() string {
	return filepath.Join(filepath.Dir(s.path), "knowledge-meta.json")
}

// loadMetaLocked 读 sidecar；不存在时给默认分类。调用方须持有 s.mu
// （readRaw 迁移路径同在锁内）。
func (s *knowledgeStore) loadMetaLocked() knowledgeMeta {
	meta := knowledgeMeta{Categories: knowledgeDefaultCategories(), Memories: []knowledgeMemory{}}
	data, err := os.ReadFile(s.metaPath())
	if err != nil {
		return meta
	}
	var stored knowledgeMeta
	if json.Unmarshal(data, &stored) != nil {
		return meta
	}
	if stored.Categories != nil {
		meta.Categories = stored.Categories
	}
	if stored.Memories != nil {
		meta.Memories = stored.Memories
	}
	return meta
}

func (s *knowledgeStore) writeMetaLocked(meta knowledgeMeta) error {
	if meta.Categories == nil {
		meta.Categories = []knowledgeCategory{}
	}
	if meta.Memories == nil {
		meta.Memories = []knowledgeMemory{}
	}
	return durableWriteJSON(s.metaPath(), meta, 0600)
}

// loadDBLocked 把活跃文档与 sidecar 组装成内存聚合视图，并给旧文档
// 内存补齐实体/摘要（organize/下次写入时落盘）。
func (s *knowledgeStore) loadDBLocked(all []knowledgeDoc) *knowledgeDB {
	meta := s.loadMetaLocked()
	db := &knowledgeDB{Version: 2, Docs: all, Categories: meta.Categories, Memories: meta.Memories}
	knowledgeBackfill(db)
	return db
}

// saveDBLocked 落盘文档体（走服务器 write 合并/墓碑逻辑）与 sidecar。
func (s *knowledgeStore) saveDBLocked(db *knowledgeDB, all *[]knowledgeDoc, save func() bool) bool {
	*all = db.Docs
	if !save() {
		return false
	}
	if err := s.writeMetaLocked(knowledgeMeta{Categories: db.Categories, Memories: db.Memories}); err != nil {
		return false
	}
	return true
}

// knowledgeLocalAction 处理本地 1.3.24 动作；返回 true 表示已处理。
// save 落盘 *all 文档体（服务器中间件的 save 闭包）。
func (s *knowledgeStore) knowledgeLocalAction(w http.ResponseWriter, q knowledgeRequest, all *[]knowledgeDoc, save func() bool, emit func(any)) bool {
	switch q.Action {
	case "overview", "categories", "category_create", "category_rename", "category_delete",
		"update_doc", "entities", "graph", "memory_list", "memory_add", "memory_delete", "organize":
	default:
		return false
	}
	db := s.loadDBLocked(*all)
	saveDB := func() bool {
		if !s.saveDBLocked(db, all, save) {
			knowledgeFail(w, 500, "save_failed", "知识库保存失败")
			return false
		}
		return true
	}
	switch q.Action {
	case "overview":
		emit(knowledgeOverview(db))
	case "categories":
		emit(map[string]any{"categories": knowledgeCategoryViews(db)})
	case "category_create":
		name := strings.TrimSpace(q.Name)
		if name == "" || utf8.RuneCountInString(name) > 40 {
			knowledgeFail(w, 400, "invalid_category", "分类名不能为空且不超过 40 字")
			return true
		}
		for _, c := range db.Categories {
			if strings.EqualFold(c.Name, name) {
				knowledgeFail(w, 409, "category_exists", "已有同名分类")
				return true
			}
		}
		id, err := knowledgeNewID()
		if err != nil {
			knowledgeFail(w, 500, "id_failed", "无法分配分类编号")
			return true
		}
		cat := knowledgeCategory{ID: id, Name: name, Created: s.clock().UnixMilli()}
		db.Categories = append(db.Categories, cat)
		if saveDB() {
			emit(map[string]any{"category": cat, "categories": knowledgeCategoryViews(db)})
		}
	case "category_rename":
		name := strings.TrimSpace(q.Name)
		if name == "" || utf8.RuneCountInString(name) > 40 {
			knowledgeFail(w, 400, "invalid_category", "分类名不能为空且不超过 40 字")
			return true
		}
		found := false
		for i := range db.Categories {
			if db.Categories[i].ID == q.ID {
				db.Categories[i].Name = name
				found = true
			} else if strings.EqualFold(db.Categories[i].Name, name) {
				knowledgeFail(w, 409, "category_exists", "已有同名分类")
				return true
			}
		}
		if !found {
			knowledgeFail(w, 404, "not_found", "分类不存在")
			return true
		}
		if saveDB() {
			emit(map[string]any{"categories": knowledgeCategoryViews(db)})
		}
	case "category_delete":
		idx := -1
		for i, c := range db.Categories {
			if c.ID == q.ID {
				idx = i
			}
		}
		if idx < 0 {
			knowledgeFail(w, 404, "not_found", "分类不存在")
			return true
		}
		db.Categories = append(db.Categories[:idx], db.Categories[idx+1:]...)
		moved := 0
		for i := range db.Docs {
			if db.Docs[i].CategoryID == q.ID {
				db.Docs[i].CategoryID = ""
				moved++
			}
		}
		if saveDB() {
			emit(map[string]any{"ok": true, "moved_to_uncategorized": moved,
				"categories": knowledgeCategoryViews(db)})
		}
	case "update_doc":
		idx := -1
		for i, doc := range db.Docs {
			if doc.ID == q.ID {
				idx = i
			}
		}
		if idx < 0 {
			knowledgeFail(w, 404, "not_found", "文档不存在")
			return true
		}
		if q.CategoryID == "none" {
			db.Docs[idx].CategoryID = ""
		} else if q.CategoryID == "__auto__" {
			db.Docs[idx].CategoryID = knowledgeAutoCategory(db, db.Docs[idx])
		} else if q.CategoryID != "" {
			if !db.categoryExists(q.CategoryID) {
				knowledgeFail(w, 400, "invalid_category", "分类不存在")
				return true
			}
			db.Docs[idx].CategoryID = q.CategoryID
		}
		if q.Tags != nil {
			db.Docs[idx].Tags = knowledgeCleanTags(q.Tags)
		}
		if name := knowledgeCleanName(q.Name); name != "" {
			db.Docs[idx].Name = name
		}
		db.Docs[idx].UpdatedAtMS = s.clock().UnixMilli()
		if saveDB() {
			emit(map[string]any{"document": db.Docs[idx].summary()})
		}
	case "entities":
		emit(map[string]any{"entities": knowledgeEntityViews(db, knowledgeLimit(q.Limit, 40))})
	case "graph":
		emit(knowledgeGraph(db, strings.TrimSpace(q.Entity), knowledgeLimit(q.Limit, 40)))
	case "memory_list":
		mems := append([]knowledgeMemory(nil), db.Memories...)
		sort.Slice(mems, func(i, j int) bool { return mems[i].UpdatedAtMS > mems[j].UpdatedAtMS })
		if kw := strings.TrimSpace(q.Query); kw != "" {
			ids := map[string]bool{}
			for _, h := range knowledgeSearchMemories(db, kw, 100) {
				ids[h.ID] = true
			}
			filtered := mems[:0]
			for _, m := range mems {
				if ids[m.ID] {
					filtered = append(filtered, m)
				}
			}
			mems = filtered
		}
		if mems == nil {
			mems = []knowledgeMemory{}
		}
		emit(map[string]any{"memories": mems})
	case "memory_add":
		s.knowledgeMemoryAdd(w, q, db, saveDB, emit)
	case "memory_delete":
		idx := -1
		for i, m := range db.Memories {
			if m.ID == q.ID {
				idx = i
			}
		}
		if idx < 0 {
			knowledgeFail(w, 404, "not_found", "记忆条目不存在")
			return true
		}
		db.Memories = append(db.Memories[:idx], db.Memories[idx+1:]...)
		if saveDB() {
			emit(map[string]bool{"ok": true})
		}
	case "organize":
		report := knowledgeOrganize(db)
		if saveDB() {
			emit(map[string]any{"report": report, "overview": knowledgeOverview(db)})
		}
	}
	return true
}

// knowledgeFilterHitsScope 按分类/标签过滤服务器混合检索命中，并按
// sort=recent 改为最近优先。无过滤条件时原样返回。
func knowledgeFilterHitsScope(db *knowledgeDB, hits []knowledgeHit, q knowledgeRequest) []knowledgeHit {
	byID := map[string]knowledgeDoc{}
	for _, d := range db.Docs {
		byID[d.ID] = d
	}
	for i := range hits {
		if doc, ok := byID[hits[i].DocID]; ok {
			hits[i].CategoryID = doc.CategoryID
			hits[i].CategoryName = db.categoryName(doc.CategoryID)
			hits[i].Entities = doc.Entities
		}
	}
	if q.CategoryID == "" && q.Tag == "" && q.Sort != "recent" {
		return hits
	}
	out := hits[:0]
	for _, h := range hits {
		doc, ok := byID[h.DocID]
		if !ok || !knowledgeDocInScope(doc, knowledgeSearchOptions{CategoryID: q.CategoryID, Tag: q.Tag}) {
			continue
		}
		out = append(out, h)
	}
	if q.Sort == "recent" {
		sort.SliceStable(out, func(i, j int) bool {
			return byID[out[i].DocID].Created > byID[out[j].DocID].Created
		})
	}
	if out == nil {
		out = []knowledgeHit{}
	}
	return out
}
