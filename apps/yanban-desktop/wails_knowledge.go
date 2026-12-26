package main

// 知识库全链路：导入真实资料（PDF / 纯文本 / Markdown）→ 分块 → BM25 全文检索
// → 命中片段带出处（文档名、页码、块号）→ 打开原文块全文。
// 交接规格：先把流程做通，导入显示能否检索和失败原因，搜索正文，
// 问答返回可打开的原文引用；先拿论文 PDF 走完整链路，再改排版。
//
// PDF 解析为纯标准库手写实现（离线环境不引第三方库），如实标注边界：
//   支持：FlateDecode / ASCIIHexDecode / ASCII85Decode / RunLengthDecode 流、
//         PNG/TIFF predictor、对象流 ObjStm（现代 PDF 的压缩对象）、
//         页面树 Kids 顺序与 Resources 继承、ToUnicode CMap（bfchar/bfrange）、
//         WinAnsi/Standard 编码、Differences 字形名（uniXXXX/uXXXX/常见名）、
//         Tj/TJ/'/" 文本算子与 Td/TD/T*/Tm 换行启发。
//   不支持（明确报错或警告，不装成功）：
//         加密 PDF（/Encrypt）、扫描件 OCR（无文本层）、LZW/JBIG2/JPX 图像流、
//         无 ToUnicode 的 CID 字体（CID 编号≠Unicode，中文无法还原）、
//         Type3 字体、/ActualText 标记、多栏复杂版式的阅读顺序重排
//         （按内容流顺序提取，双栏论文可能串行）。
//
// 问答（action=ask）当前只做检索引用，不调模型，响应 mode=retrieval-only
// 如实标注；prompt_context 是预留的模型拼接点（引用编号+出处+原文块），
// 接模型时把 question+prompt_context 发给已配置通道即可，引用回链不变。
// 语义检索（BGE/ONNX）评估见同目录 KNOWLEDGE-NOTES.md；当前引擎 BM25，
// status 动作如实返回 semantic_available=false，不冒充语义检索。
import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"crypto/rand"
	"crypto/sha256"
	"encoding/ascii85"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	knowledgeMaxFileBytes  = 64 * 1024 * 1024  // 单文件上限
	knowledgeMaxStoreBytes = 256 * 1024 * 1024 // 知识库 JSON 上限
	knowledgeMaxDocs       = 500
	knowledgeChunkRunes    = 600 // 分块目标长度（字）
	knowledgeChunkOverlap  = 80  // 块间重叠（字）
	knowledgeMinTextRunes  = 10  // 少于此视为无文本层
)

type knowledgeChunk struct {
	ID    string `json:"id"` // <docID>:<index>
	DocID string `json:"doc_id"`
	Index int    `json:"index"` // 文档内块号（0 起，界面显示 +1）
	Page  int    `json:"page"`  // PDF 页码（1 起）；纯文本为 0
	Text  string `json:"text"`
}

type knowledgeDoc struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Kind       string           `json:"kind"` // pdf | text
	SHA256     string           `json:"sha256"`
	SizeBytes  int64            `json:"size_bytes"`
	Pages      int              `json:"pages"`
	Chars      int              `json:"chars"` // 提取正文总字数
	ChunkCount int              `json:"chunk_count"`
	Status     string           `json:"status"` // ready | failed
	Error      string           `json:"error,omitempty"`
	ErrorCode  string           `json:"error_code,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
	Created    int64            `json:"created_at_ms"`
	Chunks     []knowledgeChunk `json:"chunks,omitempty"`
}

// summary 返回不带正文块的文档视图（列表/导入回执用）。
func (d knowledgeDoc) summary() knowledgeDoc {
	d.Chunks = nil
	return d
}

type knowledgeStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}

type knowledgeRequest struct {
	Action     string `json:"action"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	DataBase64 string `json:"data_base64"`
	Query      string `json:"query"`
	Question   string `json:"question"`
	ChunkID    string `json:"chunk_id"`
	Limit      int    `json:"limit"`
}

type knowledgeHit struct {
	DocID      string  `json:"doc_id"`
	DocName    string  `json:"doc_name"`
	ChunkID    string  `json:"chunk_id"`
	ChunkIndex int     `json:"chunk_index"`
	Page       int     `json:"page"`
	Score      float64 `json:"score"`
	Snippet    string  `json:"snippet"`
	Text       string  `json:"text,omitempty"` // ask 引用带原文块全文；search 不带，走 chunk 动作打开
}

func (s *knowledgeStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *knowledgeStore) read() ([]knowledgeDoc, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []knowledgeDoc{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, knowledgeMaxStoreBytes+1))
	if e != nil {
		return nil, e
	}
	var all []knowledgeDoc
	bad := errors.New("invalid knowledge database")
	if len(data) > knowledgeMaxStoreBytes || json.Unmarshal(data, &all) != nil || all == nil || len(all) > knowledgeMaxDocs {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, d := range all {
		if len(d.ID) != 32 || ids[d.ID] || d.Name == "" || (d.Status != "ready" && d.Status != "failed") {
			return nil, bad
		}
		if _, err := hex.DecodeString(d.ID); err != nil {
			return nil, bad
		}
		ids[d.ID] = true
	}
	return all, nil
}

func (s *knowledgeStore) write(all []knowledgeDoc) error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".knowledge-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(all); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}

func knowledgeFail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg, "code": code})
}

// knowledgeCleanName 清理展示名：取文件名、去控制字符、限长。
func knowledgeCleanName(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	name = filepath.Base(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	return name
}

func (s *knowledgeStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/knowledge" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			knowledgeFail(w, 405, "method_not_allowed", "只接受 POST 请求")
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			knowledgeFail(w, 415, "expected_json", "请求必须是 JSON")
			return
		}
		var q knowledgeRequest
		// base64 膨胀约 4/3，64MB 文件对应约 86MB 请求体。
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 96*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			knowledgeFail(w, 400, "invalid_request", "请求格式不正确")
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
		if e != nil {
			knowledgeFail(w, 500, "storage_unavailable", "知识库存储不可用（文件损坏或无权限）")
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		save := func() bool {
			if e = s.write(all); e != nil {
				knowledgeFail(w, 500, "save_failed", "知识库保存失败")
				return false
			}
			return true
		}
		switch q.Action {
		case "status":
			ready, failed, chunks, chars := 0, 0, 0, 0
			for _, doc := range all {
				if doc.Status == "ready" {
					ready++
					chunks += doc.ChunkCount
					chars += doc.Chars
				} else {
					failed++
				}
			}
			emit(map[string]any{
				"documents": len(all), "ready": ready, "failed": failed,
				"chunks": chunks, "chars": chars,
				"engine": "bm25", "semantic_available": false,
				"semantic_note": "按关键词检索正文；语义检索（按意思找）尚未接入",
			})
		case "list":
			out := make([]knowledgeDoc, 0, len(all))
			for _, doc := range all {
				out = append(out, doc.summary())
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
			emit(out)
		case "import":
			s.knowledgeImport(w, q, &all, save, emit)
		case "delete":
			idx := -1
			for i, doc := range all {
				if doc.ID == q.ID {
					idx = i
					break
				}
			}
			if idx < 0 {
				knowledgeFail(w, 404, "not_found", "文档不存在")
				return
			}
			all = append(all[:idx], all[idx+1:]...)
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "document":
			for _, doc := range all {
				if doc.ID == q.ID {
					emit(map[string]any{"document": doc})
					return
				}
			}
			knowledgeFail(w, 404, "not_found", "文档不存在")
		case "search":
			query := strings.TrimSpace(q.Query)
			if query == "" {
				knowledgeFail(w, 400, "empty_query", "搜索词不能为空")
				return
			}
			hits := knowledgeSearch(all, query, knowledgeLimit(q.Limit, 10))
			emit(map[string]any{"query": query, "engine": "bm25", "hits": hits})
		case "ask":
			question := strings.TrimSpace(q.Question)
			if question == "" {
				question = strings.TrimSpace(q.Query)
			}
			if question == "" {
				knowledgeFail(w, 400, "empty_question", "问题不能为空")
				return
			}
			hits := knowledgeSearch(all, question, knowledgeLimit(q.Limit, 5))
			// 引用带原文块全文，并组装预留的模型拼接上下文。
			var ctx strings.Builder
			for i := range hits {
				if chunk, doc, ok := knowledgeFindChunk(all, hits[i].ChunkID); ok {
					hits[i].Text = chunk.Text
					fmt.Fprintf(&ctx, "[%d] 《%s》%s\n%s\n\n", i+1, doc.Name, knowledgeCiteLoc(hits[i]), chunk.Text)
				}
			}
			emit(map[string]any{
				"question": question, "mode": "retrieval-only",
				"note":           "以下为检索到的原文引用，未调用模型生成回答；接入模型后将基于这些引用作答并标注出处",
				"citations":      hits,
				"prompt_context": ctx.String(),
			})
		case "chunk":
			chunk, doc, ok := knowledgeFindChunk(all, q.ChunkID)
			if !ok {
				knowledgeFail(w, 404, "chunk_not_found", "原文块不存在（文档可能已删除）")
				return
			}
			resp := map[string]any{
				"chunk": chunk, "doc_id": doc.ID, "doc_name": doc.Name,
				"page": chunk.Page, "chunk_index": chunk.Index, "text": chunk.Text,
			}
			if chunk.Index > 0 {
				resp["prev_chunk_id"] = fmt.Sprintf("%s:%d", doc.ID, chunk.Index-1)
			}
			if chunk.Index+1 < len(doc.Chunks) {
				resp["next_chunk_id"] = fmt.Sprintf("%s:%d", doc.ID, chunk.Index+1)
			}
			emit(resp)
		default:
			knowledgeFail(w, 400, "unknown_action", fmt.Sprintf("未知操作 %q", q.Action))
		}
	})
}

func knowledgeLimit(v, def int) int {
	if v <= 0 {
		return def
	}
	if v > 50 {
		return 50
	}
	return v
}

func knowledgeCiteLoc(h knowledgeHit) string {
	if h.Page > 0 {
		return fmt.Sprintf("第 %d 页 · 第 %d 块", h.Page, h.ChunkIndex+1)
	}
	return fmt.Sprintf("第 %d 块", h.ChunkIndex+1)
}

func knowledgeFindChunk(all []knowledgeDoc, chunkID string) (knowledgeChunk, knowledgeDoc, bool) {
	docID, idxStr, ok := strings.Cut(chunkID, ":")
	if !ok {
		return knowledgeChunk{}, knowledgeDoc{}, false
	}
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		return knowledgeChunk{}, knowledgeDoc{}, false
	}
	for _, doc := range all {
		if doc.ID == docID && idx >= 0 && idx < len(doc.Chunks) {
			return doc.Chunks[idx], doc, true
		}
	}
	return knowledgeChunk{}, knowledgeDoc{}, false
}

// knowledgeImport 处理导入：path（本机路径，用户在界面里选/填）或
// data_base64（界面文件选择器读入）。解析失败也留一条 failed 记录，
// 列表里能看到失败原因，可删除后重试；不把失败装成成功。
func (s *knowledgeStore) knowledgeImport(w http.ResponseWriter, q knowledgeRequest, all *[]knowledgeDoc, save func() bool, emit func(any)) {
	var data []byte
	name := knowledgeCleanName(q.Name)
	switch {
	case q.Path != "" && q.DataBase64 != "":
		knowledgeFail(w, 400, "ambiguous_source", "路径和文件内容只能给一个")
		return
	case q.Path != "":
		// 本机桌面应用、用户主动填写的路径；只读普通文件并限大小/扩展名。
		info, err := os.Stat(q.Path)
		if err != nil || !info.Mode().IsRegular() {
			knowledgeFail(w, 400, "file_not_found", "找不到这个文件，请检查路径")
			return
		}
		if info.Size() > knowledgeMaxFileBytes {
			knowledgeFail(w, 413, "too_large", "文件超过 64MB 上限")
			return
		}
		data, err = os.ReadFile(q.Path)
		if err != nil {
			knowledgeFail(w, 400, "file_unreadable", "文件读不了（可能被占用或无权限）")
			return
		}
		if name == "" {
			name = knowledgeCleanName(q.Path)
		}
	case q.DataBase64 != "":
		decoded, err := base64.StdEncoding.DecodeString(q.DataBase64)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(q.DataBase64)
		}
		if err != nil {
			knowledgeFail(w, 400, "invalid_base64", "文件内容编码不正确")
			return
		}
		if len(decoded) > knowledgeMaxFileBytes {
			knowledgeFail(w, 413, "too_large", "文件超过 64MB 上限")
			return
		}
		data = decoded
		if name == "" {
			name = "未命名.pdf"
		}
	default:
		knowledgeFail(w, 400, "missing_source", "请选择文件或填写本机路径")
		return
	}
	kind := ""
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		kind = "pdf"
	case ".txt", ".md", ".markdown":
		kind = "text"
	default:
		if bytes.Contains(data[:min(1024, len(data))], []byte("%PDF-")) {
			kind = "pdf"
		} else {
			knowledgeFail(w, 415, "unsupported_type", "只支持 PDF、纯文本（.txt）和 Markdown（.md）")
			return
		}
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	for _, doc := range *all {
		if doc.SHA256 == sumHex {
			emit(map[string]any{"document": doc.summary(), "duplicate": true})
			return
		}
	}
	if len(*all) >= knowledgeMaxDocs {
		knowledgeFail(w, 409, "doc_limit", "知识库文档数已达上限（500），请先删除不需要的")
		return
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		knowledgeFail(w, 500, "id_failed", "无法分配文档编号")
		return
	}
	doc := knowledgeDoc{
		ID: hex.EncodeToString(id[:]), Name: name, Kind: kind, SHA256: sumHex,
		SizeBytes: int64(len(data)), Created: s.clock().UnixMilli(),
	}
	var pages []string
	var warnings []string
	var parseErr *pdfError
	if kind == "pdf" {
		var res *pdfExtractResult
		res, parseErr = pdfExtractText(data)
		if parseErr == nil {
			pages, warnings = res.Pages, res.Warnings
			doc.Pages = len(pages)
		}
	} else {
		text := strings.TrimPrefix(string(data), "\ufeff")
		if !utf8.ValidString(text) {
			parseErr = &pdfError{"encoding", "文本不是 UTF-8 编码，无法导入；请另存为 UTF-8 后重试"}
		} else {
			pages = []string{text}
		}
	}
	if parseErr == nil {
		pageBase := 1
		if kind == "text" {
			pageBase = 0
		}
		doc.Chunks = knowledgeChunkPages(doc.ID, pages, pageBase)
		for _, p := range pages {
			doc.Chars += utf8.RuneCountInString(strings.TrimSpace(p))
		}
		if len(doc.Chunks) == 0 {
			parseErr = &pdfError{"no_text_layer", "没有提取到可检索的正文"}
		}
	}
	if parseErr != nil {
		doc.Status = "failed"
		doc.Error = parseErr.msg
		doc.ErrorCode = parseErr.code
		doc.Chunks = nil
		doc.ChunkCount = 0
		*all = append(*all, doc)
		if !save() {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(422)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": parseErr.msg, "code": parseErr.code, "document": doc.summary(),
		})
		return
	}
	doc.Status = "ready"
	doc.Warnings = warnings
	doc.ChunkCount = len(doc.Chunks)
	*all = append(*all, doc)
	if save() {
		emit(map[string]any{"document": doc.summary(), "duplicate": false})
	}
}

// ---- 分块与 BM25 检索 ----

// knowledgeChunkPages 按页分块：约 600 字一块、重叠 80 字，
// 优先在句末/段落处断开，块保留页码出处。
func knowledgeChunkPages(docID string, pages []string, pageBase int) []knowledgeChunk {
	var out []knowledgeChunk
	for pi, page := range pages {
		runes := []rune(strings.TrimSpace(page))
		start := 0
		for start < len(runes) {
			end := min(start+knowledgeChunkRunes, len(runes))
			if end < len(runes) {
				// 在后 40% 区间找最后一个句末/换行作为断点
				for i := end - 1; i > start+knowledgeChunkRunes*3/5; i-- {
					if strings.ContainsRune("。！？.!?\n", runes[i]) {
						end = i + 1
						break
					}
				}
			}
			text := strings.TrimSpace(string(runes[start:end]))
			if text != "" {
				idx := len(out)
				pageNum := 0
				if pageBase > 0 {
					pageNum = pi + pageBase
				}
				out = append(out, knowledgeChunk{
					ID: fmt.Sprintf("%s:%d", docID, idx), DocID: docID,
					Index: idx, Page: pageNum, Text: text,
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
	return out
}

func knowledgeIsCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// knowledgeTokenize 切词：英文/数字按词，中文按单字+双字（bigram）。
// 双字能区分「地下水」与单字散布，又不需要分词词典；代价是同义词不互通
// （如「氟化物」搜不到只写「氟含量」的段落），这正是语义检索要补的，
// 见 KNOWLEDGE-NOTES.md。
func knowledgeTokenize(s string) []string {
	var out []string
	var word, cjk []rune
	flushWord := func() {
		if len(word) > 0 {
			out = append(out, string(word))
			word = word[:0]
		}
	}
	flushCJK := func() {
		for i, r := range cjk {
			out = append(out, string(r))
			if i+1 < len(cjk) {
				out = append(out, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case knowledgeIsCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

// knowledgeSearch 对全部 ready 文档的块做 BM25（k1=1.2, b=0.75）。
// 个人知识库规模下每次查询全量扫块足够快（万级块毫秒量级），
// 不维护独立索引文件，避免索引与正文不一致；文档量级上十万块时
// 再考虑倒排索引落盘或向量混合检索。
func knowledgeSearch(all []knowledgeDoc, query string, limit int) []knowledgeHit {
	terms := []string{}
	seen := map[string]bool{}
	for _, t := range knowledgeTokenize(query) {
		if !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	hits := []knowledgeHit{}
	if len(terms) == 0 {
		return hits
	}
	type scored struct {
		doc   knowledgeDoc
		chunk knowledgeChunk
		tf    map[string]int
		dl    int
	}
	var corpus []scored
	df := map[string]int{}
	totalLen := 0
	for _, doc := range all {
		if doc.Status != "ready" {
			continue
		}
		for _, chunk := range doc.Chunks {
			tokens := knowledgeTokenize(chunk.Text)
			tf := map[string]int{}
			for _, t := range tokens {
				if seen[t] {
					tf[t]++
				}
			}
			if len(tf) == 0 {
				// 仍计入语料统计（N 与平均长度），但不参与打分
				corpus = append(corpus, scored{doc, chunk, nil, len(tokens)})
			} else {
				for t := range tf {
					df[t]++
				}
				corpus = append(corpus, scored{doc, chunk, tf, len(tokens)})
			}
			totalLen += len(tokens)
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
	for _, c := range corpus {
		if c.tf == nil {
			continue
		}
		score := 0.0
		for _, t := range terms {
			f := float64(c.tf[t])
			if f == 0 {
				continue
			}
			idf := math.Log(1 + (float64(n)-float64(df[t])+0.5)/(float64(df[t])+0.5))
			score += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(c.dl)/avgdl))
		}
		if score > 0 {
			hits = append(hits, knowledgeHit{
				DocID: c.doc.ID, DocName: c.doc.Name, ChunkID: c.chunk.ID,
				ChunkIndex: c.chunk.Index, Page: c.chunk.Page,
				Score:   math.Round(score*1000) / 1000,
				Snippet: knowledgeSnippet(c.chunk.Text, terms),
			})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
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

// knowledgeSnippet 截取首个命中词附近的片段（约前后 60/90 字）。
func knowledgeSnippet(text string, terms []string) string {
	runes := []rune(text)
	lower := []rune(strings.ToLower(text))
	best, bestLen := -1, 0
	for _, t := range terms {
		tr := []rune(t)
		for i := 0; i+len(tr) <= len(lower); i++ {
			match := true
			for j := range tr {
				if lower[i+j] != tr[j] {
					match = false
					break
				}
			}
			if match {
				if best < 0 || i < best {
					best, bestLen = i, len(tr)
				}
				break
			}
		}
	}
	if best < 0 {
		best = 0
	}
	start := max(0, best-60)
	end := min(len(runes), best+bestLen+90)
	snip := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start > 0 {
		snip = "…" + snip
	}
	if end < len(runes) {
		snip += "…"
	}
	return snip
}

// ---- PDF 解析（纯标准库）----

type pdfError struct {
	code string
	msg  string
}

func (e *pdfError) Error() string { return e.msg }

type pdfObject struct {
	num       int
	dict      string // stream 之前的字典原文（无 stream 时为整个对象体）
	stream    []byte
	hasStream bool
}

type pdfDocument struct {
	objs     map[int]*pdfObject
	warnings []string
	warned   map[string]bool
}

func (d *pdfDocument) warn(msg string) {
	if d.warned == nil {
		d.warned = map[string]bool{}
	}
	if !d.warned[msg] {
		d.warned[msg] = true
		d.warnings = append(d.warnings, msg)
	}
}

type pdfExtractResult struct {
	Pages    []string
	Warnings []string
}

var (
	pdfObjHeaderRe = regexp.MustCompile(`(?m)(?:^|[\r\n])(\d+)\s+(\d+)\s+obj\b`)
	pdfRefRe       = regexp.MustCompile(`(\d+)\s+\d+\s+R`)
)

// pdfExtractText 提取每页正文。失败返回带 code 的明确原因：
// not_pdf / encrypted / corrupt / no_text_layer / font_no_tounicode。
func pdfExtractText(data []byte) (*pdfExtractResult, *pdfError) {
	if !bytes.Contains(data[:min(1024, len(data))], []byte("%PDF-")) {
		return nil, &pdfError{"not_pdf", "这不是 PDF 文件（缺少 %PDF 文件头），可能已损坏或扩展名不对"}
	}
	// /Encrypt 出现在 trailer / xref 流字典里（文件头尾附近）；
	// 只查首尾，避免正文里出现该词误判。
	head := data[:min(8192, len(data))]
	tail := data[max(0, len(data)-256*1024):]
	if bytes.Contains(head, []byte("/Encrypt")) || bytes.Contains(tail, []byte("/Encrypt")) {
		return nil, &pdfError{"encrypted", "PDF 已加密，无法提取正文；请先用阅读器另存为未加密版本再导入"}
	}
	doc, perr := pdfParseObjects(data)
	if perr != nil {
		return nil, perr
	}
	pages := doc.extractPages()
	if len(pages) == 0 {
		return nil, &pdfError{"corrupt", "PDF 里找不到页面结构，文件可能已损坏"}
	}
	meaningful, empty := 0, 0
	for _, p := range pages {
		n := 0
		for _, r := range p {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
		meaningful += n
		if n == 0 {
			empty++
		}
	}
	if meaningful < knowledgeMinTextRunes {
		if doc.warned["cid-no-tounicode"] {
			return nil, &pdfError{"font_no_tounicode", "PDF 字体缺少 ToUnicode 映射，中文无法还原为可检索文本；可尝试用阅读器另存/打印为新 PDF 后再导入"}
		}
		return nil, &pdfError{"no_text_layer", "PDF 没有可提取的文本层，可能是扫描件或图片型 PDF；当前不支持 OCR，请先做文字识别再导入"}
	}
	if empty > 0 {
		doc.warnings = append(doc.warnings, fmt.Sprintf("%d 页未提取到文本（可能是扫描页/图片页），这些页无法检索", empty))
	}
	// 去掉内部标记类警告
	out := doc.warnings[:0]
	for _, wn := range doc.warnings {
		if wn != "cid-no-tounicode" {
			out = append(out, wn)
		}
	}
	return &pdfExtractResult{Pages: pages, Warnings: out}, nil
}

// pdfParseObjects 线性扫描全部间接对象（不依赖 xref 表，xref 损坏也能救），
// 增量更新时后出现的同号对象覆盖先前的；再展开对象流 ObjStm。
func pdfParseObjects(data []byte) (*pdfDocument, *pdfError) {
	doc := &pdfDocument{objs: map[int]*pdfObject{}}
	matches := pdfObjHeaderRe.FindAllSubmatchIndex(data, -1)
	for _, m := range matches {
		num, _ := strconv.Atoi(string(data[m[2]:m[3]]))
		bodyStart := m[1]
		obj := &pdfObject{num: num}
		// 先找 stream 关键字（字典之后），用 /Length 精确切流，
		// 避免流数据里出现 endobj/endstream 字样误切。
		searchEnd := min(len(data), bodyStart+1024*1024)
		rel := bytes.Index(data[bodyStart:searchEnd], []byte("stream"))
		endObj := bytes.Index(data[bodyStart:], []byte("endobj"))
		if rel >= 0 && (endObj < 0 || rel < endObj) {
			dictEnd := bodyStart + rel
			// "stream" 必须是独立关键字（前后是空白/字典结束）
			if dictEnd > bodyStart && (data[dictEnd-1] == '>' || data[dictEnd-1] == '\n' || data[dictEnd-1] == '\r' || data[dictEnd-1] == ' ') {
				obj.dict = string(data[bodyStart:dictEnd])
				streamStart := dictEnd + len("stream")
				if streamStart < len(data) && data[streamStart] == '\r' {
					streamStart++
				}
				if streamStart < len(data) && data[streamStart] == '\n' {
					streamStart++
				}
				if length, ok := pdfDictInt(obj.dict, "Length"); ok && length >= 0 && streamStart+length <= len(data) {
					obj.stream = data[streamStart : streamStart+length]
				} else if idx := bytes.Index(data[streamStart:], []byte("endstream")); idx >= 0 {
					obj.stream = bytes.TrimRight(data[streamStart:streamStart+idx], "\r\n")
				}
				obj.hasStream = obj.stream != nil
				doc.objs[num] = obj
				continue
			}
		}
		if endObj < 0 {
			continue
		}
		obj.dict = string(data[bodyStart : bodyStart+endObj])
		doc.objs[num] = obj
	}
	if len(doc.objs) == 0 {
		return nil, &pdfError{"corrupt", "PDF 结构损坏：找不到任何对象，无法解析"}
	}
	// 展开对象流：现代 PDF 把页面/字体字典压进 ObjStm，不展开就找不到页。
	for _, obj := range doc.objs {
		if !obj.hasStream || pdfDictName(obj.dict, "Type") != "ObjStm" {
			continue
		}
		decoded, err := pdfDecodeStream(obj)
		if err != nil {
			doc.warn("有压缩对象流解不开，部分页面结构可能缺失")
			continue
		}
		n, _ := pdfDictInt(obj.dict, "N")
		first, _ := pdfDictInt(obj.dict, "First")
		if n <= 0 || first <= 0 || first > len(decoded) {
			continue
		}
		fields := strings.Fields(string(decoded[:first]))
		for i := 0; i+1 < len(fields) && i/2 < n; i += 2 {
			num, e1 := strconv.Atoi(fields[i])
			off, e2 := strconv.Atoi(fields[i+1])
			if e1 != nil || e2 != nil {
				continue
			}
			start := first + off
			end := len(decoded)
			if i+3 < len(fields) {
				if nextOff, e := strconv.Atoi(fields[i+3]); e == nil {
					end = first + nextOff
				}
			}
			if start < 0 || start > end || end > len(decoded) {
				continue
			}
			if _, exists := doc.objs[num]; !exists {
				doc.objs[num] = &pdfObject{num: num, dict: string(decoded[start:end])}
			}
		}
	}
	return doc, nil
}

// pdfDecodeStream 按 /Filter 解码流数据。
func pdfDecodeStream(obj *pdfObject) ([]byte, error) {
	data := obj.stream
	filters := pdfDictFilters(obj.dict)
	for _, filter := range filters {
		var err error
		switch filter {
		case "FlateDecode", "Fl":
			data, err = pdfInflate(data)
		case "ASCIIHexDecode", "AHx":
			data, err = pdfASCIIHex(data)
		case "ASCII85Decode", "A85":
			data, err = pdfASCII85(data)
		case "RunLengthDecode", "RL":
			data = pdfRunLength(data)
		default:
			// LZWDecode / DCTDecode / JBIG2Decode / JPXDecode / CCITTFaxDecode 等
			return nil, fmt.Errorf("unsupported filter %s", filter)
		}
		if err != nil {
			return nil, err
		}
	}
	if predictor, ok := pdfDictInt(obj.dict, "Predictor"); ok && predictor > 1 {
		columns, _ := pdfDictInt(obj.dict, "Columns")
		colors, _ := pdfDictInt(obj.dict, "Colors")
		bpc, _ := pdfDictInt(obj.dict, "BitsPerComponent")
		if columns <= 0 {
			columns = 1
		}
		if colors <= 0 {
			colors = 1
		}
		if bpc <= 0 {
			bpc = 8
		}
		data = pdfUndoPredictor(data, predictor, columns, colors, bpc)
	}
	if len(data) > 128*1024*1024 {
		return nil, errors.New("stream too large")
	}
	return data, nil
}

func pdfInflate(data []byte) ([]byte, error) {
	if r, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
		defer r.Close()
		return io.ReadAll(io.LimitReader(r, 128*1024*1024+1))
	}
	r := flate.NewReader(bytes.NewReader(data))
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 128*1024*1024+1))
}

func pdfASCIIHex(data []byte) ([]byte, error) {
	var digits []byte
	for _, c := range data {
		if c == '>' {
			break
		}
		if !isPDFSpace(c) {
			digits = append(digits, c)
		}
	}
	if len(digits)%2 == 1 {
		digits = append(digits, '0')
	}
	return hex.DecodeString(string(digits))
}

func pdfASCII85(data []byte) ([]byte, error) {
	data = bytes.TrimSpace(data)
	data = bytes.TrimPrefix(data, []byte("<~"))
	if idx := bytes.Index(data, []byte("~>")); idx >= 0 {
		data = data[:idx]
	}
	dst := make([]byte, ascii85.MaxEncodedLen(len(data)))
	n, _, err := ascii85.Decode(dst, data, true)
	if err != nil {
		return nil, err
	}
	return dst[:n], nil
}

func pdfRunLength(data []byte) []byte {
	var out []byte
	for i := 0; i < len(data); {
		length := int(data[i])
		i++
		if length == 128 {
			break
		}
		if length < 128 {
			n := min(length+1, len(data)-i)
			out = append(out, data[i:i+n]...)
			i += n
		} else if i < len(data) {
			for j := 0; j < 257-length; j++ {
				out = append(out, data[i])
			}
			i++
		}
	}
	return out
}

func pdfUndoPredictor(data []byte, predictor, columns, colors, bpc int) []byte {
	rowSize := (colors*columns*bpc + 7) / 8
	bpp := max(1, (colors*bpc+7)/8)
	if predictor == 2 { // TIFF 横向差分（仅 8 位分量）
		if bpc != 8 {
			return data
		}
		out := append([]byte(nil), data...)
		for row := 0; row+rowSize <= len(out); row += rowSize {
			for i := bpp; i < rowSize; i++ {
				out[row+i] += out[row+i-bpp]
			}
		}
		return out
	}
	// PNG predictor：每行一个过滤字节
	var out []byte
	var prev []byte
	for pos := 0; pos+1+rowSize <= len(data); pos += 1 + rowSize {
		filter := data[pos]
		row := append([]byte(nil), data[pos+1:pos+1+rowSize]...)
		for i := range row {
			left, up, upLeft := 0, 0, 0
			if i >= bpp {
				left = int(row[i-bpp])
			}
			if prev != nil {
				up = int(prev[i])
				if i >= bpp {
					upLeft = int(prev[i-bpp])
				}
			}
			switch filter {
			case 1:
				row[i] += byte(left)
			case 2:
				row[i] += byte(up)
			case 3:
				row[i] += byte((left + up) / 2)
			case 4:
				row[i] += byte(pdfPaeth(left, up, upLeft))
			}
		}
		out = append(out, row...)
		prev = row
	}
	return out
}

func pdfPaeth(a, b, c int) int {
	p := a + b - c
	pa, pb, pc := pdfAbs(p-a), pdfAbs(p-b), pdfAbs(p-c)
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func pdfAbs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func isPDFSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == 0
}

// ---- 字典小工具（正则扫描字典原文，够用且不依赖完整 PDF 语法树）----

func pdfDictName(dict, key string) string {
	re := regexp.MustCompile(`/` + key + `\s*/([A-Za-z0-9_+\-.]+)`)
	if m := re.FindStringSubmatch(dict); m != nil {
		return m[1]
	}
	return ""
}

func pdfDictInt(dict, key string) (int, bool) {
	re := regexp.MustCompile(`/` + key + `\s+(-?\d+)`)
	m := re.FindStringSubmatch(dict)
	if m == nil {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	return v, err == nil
}

func pdfDictRef(dict, key string) (int, bool) {
	re := regexp.MustCompile(`/` + key + `\s+(\d+)\s+\d+\s+R`)
	m := re.FindStringSubmatch(dict)
	if m == nil {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	return v, err == nil
}

func pdfDictFilters(dict string) []string {
	idx := strings.Index(dict, "/Filter")
	if idx < 0 {
		return nil
	}
	rest := dict[idx+len("/Filter"):]
	rest = strings.TrimLeft(rest, " \t\r\n")
	if strings.HasPrefix(rest, "[") {
		end := strings.Index(rest, "]")
		if end < 0 {
			return nil
		}
		var out []string
		for _, m := range regexp.MustCompile(`/([A-Za-z0-9]+)`).FindAllStringSubmatch(rest[:end], -1) {
			out = append(out, m[1])
		}
		return out
	}
	if strings.HasPrefix(rest, "/") {
		name := regexp.MustCompile(`^/([A-Za-z0-9]+)`).FindStringSubmatch(rest)
		if name != nil {
			return []string{name[1]}
		}
	}
	return nil
}

// pdfSubDict 取 /Key << ... >> 的内联子字典原文（平衡匹配 >>）。
func pdfSubDict(dict, key string) (string, bool) {
	re := regexp.MustCompile(`/` + key + `\s*<<`)
	loc := re.FindStringIndex(dict)
	if loc == nil {
		return "", false
	}
	start := loc[1] - 2
	depth := 0
	for i := start; i+1 < len(dict); i++ {
		if dict[i] == '<' && dict[i+1] == '<' {
			depth++
			i++
		} else if dict[i] == '>' && dict[i+1] == '>' {
			depth--
			if depth == 0 {
				return dict[start : i+2], true
			}
			i++
		}
	}
	return "", false
}

// pdfDictArrayRefs 取 /Key [12 0 R 13 0 R] 或 /Key 12 0 R 的引用列表。
func pdfDictArrayRefs(dict, key string) []int {
	re := regexp.MustCompile(`/` + key + `\s*\[([^\]]*)\]`)
	if m := re.FindStringSubmatch(dict); m != nil {
		var out []int
		for _, r := range pdfRefRe.FindAllStringSubmatch(m[1], -1) {
			if v, err := strconv.Atoi(r[1]); err == nil {
				out = append(out, v)
			}
		}
		return out
	}
	if v, ok := pdfDictRef(dict, key); ok {
		return []int{v}
	}
	return nil
}

// ---- 字体与字符映射 ----

type pdfFont struct {
	subtype       string
	baseFont      string
	encoding      string // WinAnsiEncoding / StandardEncoding / Identity-H / UniGB-UCS2-H ...
	toUnicode     map[uint32]string
	codeLen       int             // 每字符编码字节数（ToUnicode codespace 或字体类型推断）
	differences   map[byte]string // Differences 字形名映射
	cidUnmappable bool            // Type0 且无 ToUnicode：CID≠Unicode，不产出乱码
	utf16Codes    bool            // /Encoding 为 UCS2/UTF16 类 CMap，编码即 UTF-16BE
}

func (d *pdfDocument) buildFont(dict string) *pdfFont {
	f := &pdfFont{
		subtype:  pdfDictName(dict, "Subtype"),
		baseFont: pdfDictName(dict, "BaseFont"),
		encoding: pdfDictName(dict, "Encoding"),
	}
	if encDict, ok := pdfSubDict(dict, "Encoding"); ok {
		if base := pdfDictName(encDict, "BaseEncoding"); base != "" {
			f.encoding = base
		}
		f.differences = pdfParseDifferences(encDict)
	}
	if ref, ok := pdfDictRef(dict, "ToUnicode"); ok {
		if obj := d.objs[ref]; obj != nil && obj.hasStream {
			if decoded, err := pdfDecodeStream(obj); err == nil {
				f.toUnicode, f.codeLen = pdfParseCMap(decoded)
			} else {
				d.warn("有字体的 ToUnicode 映射表解不开，相关文字可能缺失")
			}
		}
	}
	if f.codeLen == 0 {
		if f.subtype == "Type0" {
			f.codeLen = 2
		} else {
			f.codeLen = 1
		}
	}
	if strings.Contains(f.encoding, "UCS2") || strings.Contains(f.encoding, "UTF16") || strings.Contains(f.encoding, "UTF-16") {
		f.utf16Codes = true
		f.codeLen = 2
	}
	if f.subtype == "Type0" && f.toUnicode == nil && !f.utf16Codes {
		f.cidUnmappable = true
		d.warn("cid-no-tounicode")
	}
	if f.subtype == "Type3" {
		d.warn("含 Type3 字体，其文字可能提取不全")
	}
	return f
}

// pdfParseCMap 解析 ToUnicode CMap 的 bfchar / bfrange。
func pdfParseCMap(data []byte) (map[uint32]string, int) {
	text := string(data)
	out := map[uint32]string{}
	codeLen := 0
	hexVal := func(s string) (uint32, bool) {
		s = strings.Trim(s, "<>")
		if len(s)%2 == 1 {
			s = "0" + s
		}
		v, err := strconv.ParseUint(s, 16, 32)
		return uint32(v), err == nil
	}
	dstText := func(s string) string {
		s = strings.Trim(s, "<>")
		raw, err := hex.DecodeString(s)
		if err != nil {
			return ""
		}
		if len(raw) >= 2 && len(raw)%2 == 0 {
			units := make([]uint16, len(raw)/2)
			for i := range units {
				units[i] = uint16(raw[2*i])<<8 | uint16(raw[2*i+1])
			}
			return string(utf16.Decode(units))
		}
		return string(raw)
	}
	// codespacerange 决定编码字节数
	if idx := strings.Index(text, "begincodespacerange"); idx >= 0 {
		seg := text[idx:min(len(text), idx+512)]
		if m := regexp.MustCompile(`<([0-9A-Fa-f]+)>`).FindStringSubmatch(seg); m != nil {
			codeLen = len(m[1]) / 2
		}
	}
	for _, sec := range regexp.MustCompile(`(?s)beginbfchar(.*?)endbfchar`).FindAllStringSubmatch(text, -1) {
		for _, m := range regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`).FindAllStringSubmatch(sec[1], -1) {
			if code, ok := hexVal(m[1]); ok {
				out[code] = dstText(m[2])
				if codeLen == 0 {
					codeLen = len(m[1]) / 2
				}
			}
		}
	}
	for _, sec := range regexp.MustCompile(`(?s)beginbfrange(.*?)endbfrange`).FindAllStringSubmatch(text, -1) {
		// <lo> <hi> <dstStart> 形式
		for _, m := range regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`).FindAllStringSubmatch(sec[1], -1) {
			lo, ok1 := hexVal(m[1])
			hi, ok2 := hexVal(m[2])
			if !ok1 || !ok2 || hi < lo || hi-lo > 65536 {
				continue
			}
			if codeLen == 0 {
				codeLen = len(m[1]) / 2
			}
			base := []rune(dstText(m[3]))
			if len(base) == 0 {
				continue
			}
			for code := lo; code <= hi; code++ {
				r := append([]rune(nil), base...)
				r[len(r)-1] += rune(code - lo)
				out[code] = string(r)
			}
		}
		// <lo> <hi> [<d1> <d2> ...] 形式
		for _, m := range regexp.MustCompile(`(?s)<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*\[([^\]]*)\]`).FindAllStringSubmatch(sec[1], -1) {
			lo, ok := hexVal(m[1])
			if !ok {
				continue
			}
			if codeLen == 0 {
				codeLen = len(m[1]) / 2
			}
			for i, dm := range regexp.MustCompile(`<([0-9A-Fa-f]+)>`).FindAllStringSubmatch(m[3], -1) {
				out[lo+uint32(i)] = dstText(dm[1])
			}
		}
	}
	if len(out) == 0 {
		return nil, codeLen
	}
	return out, codeLen
}

// pdfParseDifferences 解析 /Differences [32 /space /exclam 65 /A ...]。
func pdfParseDifferences(encDict string) map[byte]string {
	idx := strings.Index(encDict, "/Differences")
	if idx < 0 {
		return nil
	}
	rest := encDict[idx:]
	start := strings.Index(rest, "[")
	end := strings.Index(rest, "]")
	if start < 0 || end < start {
		return nil
	}
	out := map[byte]string{}
	code := -1
	for _, tok := range strings.FieldsFunc(rest[start+1:end], func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		if strings.HasPrefix(tok, "/") {
			if code >= 0 && code <= 255 {
				if s, ok := pdfGlyphNameToUnicode(tok[1:]); ok {
					out[byte(code)] = s
				}
				code++
			}
		} else if v, err := strconv.Atoi(tok); err == nil {
			code = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var pdfGlyphNames = map[string]string{
	"space": " ", "exclam": "!", "quotedbl": "\"", "numbersign": "#", "dollar": "$",
	"percent": "%", "ampersand": "&", "quotesingle": "'", "parenleft": "(", "parenright": ")",
	"asterisk": "*", "plus": "+", "comma": ",", "hyphen": "-", "minus": "−", "period": ".",
	"slash": "/", "zero": "0", "one": "1", "two": "2", "three": "3", "four": "4",
	"five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "colon": ":",
	"semicolon": ";", "less": "<", "equal": "=", "greater": ">", "question": "?", "at": "@",
	"bracketleft": "[", "backslash": "\\", "bracketright": "]", "asciicircum": "^",
	"underscore": "_", "grave": "`", "braceleft": "{", "bar": "|", "braceright": "}",
	"asciitilde": "~", "bullet": "•", "endash": "–", "emdash": "—", "quoteleft": "‘",
	"quoteright": "’", "quotedblleft": "“", "quotedblright": "”", "ellipsis": "…",
	"fi": "fi", "fl": "fl", "ffi": "ffi", "ffl": "ffl", "ff": "ff",
	"degree": "°", "plusminus": "±", "multiply": "×", "divide": "÷", "mu": "µ",
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε",
	"lambda": "λ", "pi": "π", "sigma": "σ", "omega": "ω", "Delta": "Δ", "Omega": "Ω",
	"periodcentered": "·", "middot": "·", "nbspace": " ", "softhyphen": "-",
}

func pdfGlyphNameToUnicode(name string) (string, bool) {
	if dot := strings.Index(name, "."); dot > 0 {
		name = name[:dot] // 去掉 .alt 等变体后缀
	}
	if s, ok := pdfGlyphNames[name]; ok {
		return s, true
	}
	if len(name) == 1 {
		return name, true
	}
	// uniXXXX / uniXXXXYYYY... / uXXXXX
	if strings.HasPrefix(name, "uni") && len(name) > 3 && (len(name)-3)%4 == 0 {
		var rs []rune
		for i := 3; i+4 <= len(name); i += 4 {
			v, err := strconv.ParseUint(name[i:i+4], 16, 32)
			if err != nil {
				return "", false
			}
			rs = append(rs, rune(v))
		}
		return string(rs), true
	}
	if strings.HasPrefix(name, "u") && len(name) >= 5 && len(name) <= 7 {
		if v, err := strconv.ParseUint(name[1:], 16, 32); err == nil && v <= 0x10FFFF {
			return string(rune(v)), true
		}
	}
	return "", false
}

// WinAnsi（cp1252）0x80–0x9F 段映射，其余同 Latin-1。
var pdfWinAnsiHigh = map[byte]rune{
	0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†', 0x87: '‡',
	0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ', 0x8E: 'Ž',
	0x91: '‘', 0x92: '’', 0x93: '“', 0x94: '”', 0x95: '•', 0x96: '–', 0x97: '—',
	0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›', 0x9C: 'œ', 0x9E: 'ž', 0x9F: 'Ÿ',
}

func pdfWinAnsiByte(c byte) rune {
	if r, ok := pdfWinAnsiHigh[c]; ok {
		return r
	}
	return rune(c)
}

// decode 把内容流里的字符串字节按当前字体还原为 Unicode。
// 返回文本与无法映射的字符数（不产出乱码占位，计数供警告用）。
func (f *pdfFont) decode(b []byte) (string, int) {
	if f == nil {
		// 字体资源没解析到：猜 UTF-16BE 或 WinAnsi
		if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
			return pdfUTF16BE(b[2:]), 0
		}
		if len(b) >= 4 && len(b)%2 == 0 {
			zeros := 0
			for i := 0; i < len(b); i += 2 {
				if b[i] == 0 && b[i+1] >= 0x20 {
					zeros++
				}
			}
			if zeros*2 > len(b)/2 {
				return pdfUTF16BE(b), 0
			}
		}
		var sb strings.Builder
		for _, c := range b {
			sb.WriteRune(pdfWinAnsiByte(c))
		}
		return sb.String(), 0
	}
	if f.cidUnmappable {
		return "", len(b) / max(1, f.codeLen)
	}
	if f.utf16Codes {
		return pdfUTF16BE(b), 0
	}
	if f.toUnicode != nil {
		var sb strings.Builder
		unmapped := 0
		step := max(1, f.codeLen)
		for i := 0; i+step <= len(b); i += step {
			var code uint32
			for j := 0; j < step; j++ {
				code = code<<8 | uint32(b[i+j])
			}
			if s, ok := f.toUnicode[code]; ok {
				sb.WriteString(s)
			} else if code == 0x20 {
				sb.WriteByte(' ')
			} else {
				unmapped++
			}
		}
		return sb.String(), unmapped
	}
	// 简单字体单字节编码
	var sb strings.Builder
	unmapped := 0
	for _, c := range b {
		if f.differences != nil {
			if s, ok := f.differences[c]; ok {
				sb.WriteString(s)
				continue
			}
		}
		if c < 0x20 && c != '\t' {
			unmapped++
			continue
		}
		sb.WriteRune(pdfWinAnsiByte(c))
	}
	return sb.String(), unmapped
}

func pdfUTF16BE(b []byte) string {
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
	}
	return string(utf16.Decode(units))
}

// ---- 页面遍历与内容流文本提取 ----

func (d *pdfDocument) extractPages() []string {
	// 找 Catalog → /Pages，按 Kids 顺序遍历（页码以此为准）
	var rootRef int
	for _, obj := range d.objs {
		if pdfDictName(obj.dict, "Type") == "Catalog" {
			if ref, ok := pdfDictRef(obj.dict, "Pages"); ok {
				rootRef = ref
				break
			}
		}
	}
	var pages []string
	if rootRef > 0 {
		var walk func(ref int, inheritedResources string, depth int)
		walk = func(ref int, inheritedResources string, depth int) {
			if depth > 32 || len(pages) > 10000 {
				return
			}
			obj := d.objs[ref]
			if obj == nil {
				return
			}
			resources := d.resourcesDict(obj.dict)
			if resources == "" {
				resources = inheritedResources
			}
			kids := pdfDictArrayRefs(obj.dict, "Kids")
			if pdfDictName(obj.dict, "Type") == "Page" || len(kids) == 0 {
				pages = append(pages, d.extractPageText(obj, resources))
				return
			}
			for _, kid := range kids {
				walk(kid, resources, depth+1)
			}
		}
		walk(rootRef, "", 0)
	}
	if len(pages) > 0 {
		return pages
	}
	// 兜底 1：全部 /Type /Page 对象按编号排序
	var nums []int
	for num, obj := range d.objs {
		if pdfDictName(obj.dict, "Type") == "Page" {
			nums = append(nums, num)
		}
	}
	sort.Ints(nums)
	for _, num := range nums {
		obj := d.objs[num]
		pages = append(pages, d.extractPageText(obj, d.resourcesDict(obj.dict)))
	}
	if len(pages) > 0 {
		d.warn("未找到页面树，按对象顺序提取，页码可能不准")
		return pages
	}
	// 兜底 2：含 BT 文本算子的内容流按对象顺序当页面
	nums = nums[:0]
	for num, obj := range d.objs {
		if obj.hasStream && pdfDictName(obj.dict, "Type") == "" {
			nums = append(nums, num)
		}
	}
	sort.Ints(nums)
	for _, num := range nums {
		obj := d.objs[num]
		decoded, err := pdfDecodeStream(obj)
		if err != nil || !bytes.Contains(decoded, []byte("BT")) {
			continue
		}
		pages = append(pages, pdfCleanPageText(d.extractContentText(decoded, nil)))
	}
	if len(pages) > 0 {
		d.warn("未找到页面结构，按内容流顺序提取，页码可能不准")
	}
	return pages
}

// resourcesDict 取页面字典的 /Resources（引用或内联）原文。
func (d *pdfDocument) resourcesDict(pageDict string) string {
	if ref, ok := pdfDictRef(pageDict, "Resources"); ok {
		if obj := d.objs[ref]; obj != nil {
			return obj.dict
		}
		return ""
	}
	if sub, ok := pdfSubDict(pageDict, "Resources"); ok {
		return sub
	}
	return ""
}

// pageFonts 解析 Resources 里的 /Font 表：/F1 12 0 R 或内联字典。
func (d *pdfDocument) pageFonts(resources string) map[string]*pdfFont {
	fonts := map[string]*pdfFont{}
	if resources == "" {
		return fonts
	}
	fontDict := ""
	if ref, ok := pdfDictRef(resources, "Font"); ok {
		if obj := d.objs[ref]; obj != nil {
			fontDict = obj.dict
		}
	} else if sub, ok := pdfSubDict(resources, "Font"); ok {
		fontDict = sub
	}
	if fontDict == "" {
		return fonts
	}
	for _, m := range regexp.MustCompile(`/([A-Za-z0-9_+\-.]+)\s+(\d+)\s+\d+\s+R`).FindAllStringSubmatch(fontDict, -1) {
		if obj := d.objs[atoiSafe(m[2])]; obj != nil {
			fonts[m[1]] = d.buildFont(obj.dict)
		}
	}
	// 内联字体字典 /F1 << /Type /Font ... >>
	for _, m := range regexp.MustCompile(`/([A-Za-z0-9_+\-.]+)\s*<<`).FindAllStringSubmatch(fontDict, -1) {
		if _, exists := fonts[m[1]]; exists {
			continue
		}
		if sub, ok := pdfSubDict(fontDict, m[1]); ok && strings.Contains(sub, "/Font") {
			fonts[m[1]] = d.buildFont(sub)
		}
	}
	return fonts
}

func atoiSafe(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}

func (d *pdfDocument) extractPageText(page *pdfObject, resources string) string {
	fonts := d.pageFonts(resources)
	var content []byte
	for _, ref := range pdfDictArrayRefs(page.dict, "Contents") {
		obj := d.objs[ref]
		if obj == nil || !obj.hasStream {
			continue
		}
		decoded, err := pdfDecodeStream(obj)
		if err != nil {
			d.warn("有页面内容流用了不支持的压缩方式，该页文字可能缺失")
			continue
		}
		content = append(content, decoded...)
		content = append(content, '\n')
	}
	if len(content) == 0 {
		return ""
	}
	return pdfCleanPageText(d.extractContentText(content, fonts))
}

func pdfCleanPageText(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	blank := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			blank++
			if blank <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		blank = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// 内容流词法单元
type pdfToken struct {
	kind string // string | name | number | array | op
	str  []byte
	name string
	num  float64
	arr  []pdfToken
}

func pdfLexContent(data []byte) []pdfToken {
	var tokens []pdfToken
	i := 0
	for i < len(data) {
		c := data[i]
		if isPDFSpace(c) {
			i++
			continue
		}
		switch {
		case c == '%': // 注释到行尾
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				i++
			}
		case c == '(':
			s, n := pdfLexLiteralString(data[i:])
			tokens = append(tokens, pdfToken{kind: "string", str: s})
			i += n
		case c == '<' && i+1 < len(data) && data[i+1] == '<':
			// 内联字典（标记内容属性等）：跳过平衡的 << >>
			depth := 0
			for i+1 < len(data) {
				if data[i] == '<' && data[i+1] == '<' {
					depth++
					i += 2
				} else if data[i] == '>' && data[i+1] == '>' {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
			tokens = append(tokens, pdfToken{kind: "dict"})
		case c == '<':
			end := bytes.IndexByte(data[i:], '>')
			if end < 0 {
				i = len(data)
				break
			}
			raw, _ := pdfASCIIHex(data[i+1 : i+end])
			tokens = append(tokens, pdfToken{kind: "string", str: raw})
			i += end + 1
		case c == '[':
			// 数组：递归词法到匹配的 ]（TJ 用）
			depth := 1
			j := i + 1
			for j < len(data) && depth > 0 {
				if data[j] == '(' {
					_, n := pdfLexLiteralString(data[j:])
					j += n
					continue
				}
				if data[j] == '[' {
					depth++
				}
				if data[j] == ']' {
					depth--
				}
				j++
			}
			inner := pdfLexContent(data[i+1 : max(i+1, j-1)])
			tokens = append(tokens, pdfToken{kind: "array", arr: inner})
			i = j
		case c == ']':
			i++
		case c == '/':
			j := i + 1
			for j < len(data) && !isPDFSpace(data[j]) && !strings.ContainsRune("()<>[]{}/%", rune(data[j])) {
				j++
			}
			tokens = append(tokens, pdfToken{kind: "name", name: pdfDecodeName(string(data[i+1 : j]))})
			i = j
		case c == '\'' || c == '"':
			tokens = append(tokens, pdfToken{kind: "op", name: string(c)})
			i++
		default:
			j := i
			for j < len(data) && !isPDFSpace(data[j]) && !strings.ContainsRune("()<>[]{}/%'\"", rune(data[j])) {
				j++
			}
			word := string(data[i:j])
			if v, err := strconv.ParseFloat(word, 64); err == nil {
				tokens = append(tokens, pdfToken{kind: "number", num: v})
			} else if word != "" {
				tokens = append(tokens, pdfToken{kind: "op", name: word})
			}
			i = j
		}
	}
	return tokens
}

// pdfLexLiteralString 解析 ( ... ) 字面字符串，处理嵌套括号与转义。
func pdfLexLiteralString(data []byte) ([]byte, int) {
	var out []byte
	depth := 1
	i := 1
	for i < len(data) && depth > 0 {
		c := data[i]
		switch c {
		case '\\':
			i++
			if i >= len(data) {
				break
			}
			switch e := data[i]; {
			case e == 'n':
				out = append(out, '\n')
				i++
			case e == 'r':
				out = append(out, '\r')
				i++
			case e == 't':
				out = append(out, '\t')
				i++
			case e == 'b':
				out = append(out, '\b')
				i++
			case e == 'f':
				out = append(out, '\f')
				i++
			case e == '(' || e == ')' || e == '\\':
				out = append(out, e)
				i++
			case e == '\r' || e == '\n': // 行尾续行
				if e == '\r' && i+1 < len(data) && data[i+1] == '\n' {
					i++
				}
				i++
			case e >= '0' && e <= '7': // 八进制 \ddd
				v := 0
				for k := 0; k < 3 && i < len(data) && data[i] >= '0' && data[i] <= '7'; k++ {
					v = v*8 + int(data[i]-'0')
					i++
				}
				out = append(out, byte(v))
			default:
				out = append(out, e)
				i++
			}
		case '(':
			depth++
			out = append(out, c)
			i++
		case ')':
			depth--
			if depth > 0 {
				out = append(out, c)
			}
			i++
		default:
			out = append(out, c)
			i++
		}
	}
	return out, i
}

func pdfDecodeName(s string) string {
	if !strings.Contains(s, "#") {
		return s
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

// extractContentText 执行内容流里的文本算子，按流顺序拼正文。
// 阅读顺序不做版面重排：双栏论文可能左右栏串行（如实标注的边界）。
func (d *pdfDocument) extractContentText(content []byte, fonts map[string]*pdfFont) string {
	var sb strings.Builder
	var stack []pdfToken
	var cur *pdfFont
	lastY := math.NaN()
	unmapped, total := 0, 0
	newline := func() {
		s := sb.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			sb.WriteByte('\n')
		}
	}
	space := func() {
		s := sb.String()
		if s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") {
			sb.WriteByte(' ')
		}
	}
	show := func(b []byte) {
		text, un := cur.decode(b)
		unmapped += un
		total += un + utf8.RuneCountInString(text)
		sb.WriteString(text)
	}
	for _, tok := range pdfLexContent(content) {
		if tok.kind != "op" {
			stack = append(stack, tok)
			continue
		}
		switch tok.name {
		case "Tf":
			if len(stack) >= 2 && stack[len(stack)-2].kind == "name" {
				name := stack[len(stack)-2].name
				if f, ok := fonts[name]; ok {
					cur = f
				} else {
					cur = nil
					d.warn("有字体资源未解析到，相关文字按通用编码猜测，可能不准")
				}
			}
		case "Tj":
			if len(stack) >= 1 && stack[len(stack)-1].kind == "string" {
				show(stack[len(stack)-1].str)
			}
		case "TJ":
			if len(stack) >= 1 && stack[len(stack)-1].kind == "array" {
				for _, el := range stack[len(stack)-1].arr {
					if el.kind == "string" {
						show(el.str)
					} else if el.kind == "number" && el.num < -120 {
						space() // 字距调整明显拉开 = 词间空格
					}
				}
			}
		case "'", "\"":
			newline()
			if len(stack) >= 1 && stack[len(stack)-1].kind == "string" {
				show(stack[len(stack)-1].str)
			}
		case "Td", "TD":
			if len(stack) >= 2 {
				tx, ty := stack[len(stack)-2].num, stack[len(stack)-1].num
				if math.Abs(ty) > 1 {
					newline()
				} else if math.Abs(tx) > 1 {
					space()
				}
			}
		case "T*":
			newline()
		case "Tm":
			if len(stack) >= 6 {
				y := stack[len(stack)-1].num
				if !math.IsNaN(lastY) && math.Abs(y-lastY) > 2 {
					newline()
				}
				lastY = y
			}
		case "ET":
			newline()
			lastY = math.NaN()
		case "BI":
			// 内联图片：词法层已把二进制当普通词切碎，这里只保证不崩；
			// 图片数据里的字节不会进文本（没有 Tj 包裹）。
		}
		stack = stack[:0]
	}
	if total > 0 && unmapped*20 > total { // 无法映射超过 5%
		d.warn(fmt.Sprintf("约 %d%% 的字符无法映射（字体缺 ToUnicode 等），这部分文字检索不到", unmapped*100/total))
	}
	return sb.String()
}
