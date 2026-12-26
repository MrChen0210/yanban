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
// 语义检索（BGE/ONNX）评估见同目录 KNOWLEDGE-NOTES.md；status 如实返回
// semantic_available=false，不冒充语义检索。
//
// 重做（2026-12-26，主人定）：分类/标签 + 真后端，借 LightRAG / mem0 思路
// 但不整包引入、不用模型：
//   - LightRAG 双层检索的本地规则版：低层=块 BM25；高层=导入时规则抽取
//     实体/关键词（专名、编号、数值单位、引号术语、高频中文词组），同块
//     共现成关系图，查询命中实体后沿关系扩展到相关块（via 标明来源）。
//     抽取是规则不是 LLM，界面/status 如实标注，不冒充语义理解。
//   - mem0 记忆条目的本地版：手动条目/收藏原文为长期记忆，scope 分
//     user/project，新增时与已有记忆做相似度去重合并（revision+1），
//     搜索/提问同时召回记忆并标明来源。
//   - 存储 v2 信封 {version,docs,categories,memories}；旧版纯数组
//     knowledge.json 自动迁移读入，下次写入落 v2，不丢旧文档。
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
	ID       string   `json:"id"` // <docID>:<index>
	DocID    string   `json:"doc_id"`
	Index    int      `json:"index"` // 文档内块号（0 起，界面显示 +1）
	Page     int      `json:"page"`  // PDF 页码（1 起）；纯文本为 0
	Text     string   `json:"text"`
	Entities []string `json:"entities,omitempty"` // 规则抽取的实体/关键词（关系图节点）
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
	Updated    int64            `json:"updated_at_ms,omitempty"`
	CategoryID string           `json:"category_id,omitempty"` // 空=未分类
	Tags       []string         `json:"tags,omitempty"`
	Entities   []string         `json:"entities,omitempty"`
	Summary    string           `json:"summary,omitempty"` // 首段摘录式摘要（非模型生成）
	Chunks     []knowledgeChunk `json:"chunks,omitempty"`
}

type knowledgeCategory struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created_at_ms"`
}

// knowledgeMemory 长期记忆条目（mem0 思路的本地规则版）。
type knowledgeMemory struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Scope    string   `json:"scope"` // user | project
	Source   string   `json:"source,omitempty"`
	DocID    string   `json:"doc_id,omitempty"`
	ChunkID  string   `json:"chunk_id,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Created  int64    `json:"created_at_ms"`
	Updated  int64    `json:"updated_at_ms"`
	Revision int      `json:"revision"` // 去重合并次数+1
}

// knowledgeDB 存储 v2 信封；旧版纯 []knowledgeDoc 读入时自动迁移。
type knowledgeDB struct {
	Version    int                 `json:"version"`
	Docs       []knowledgeDoc      `json:"docs"`
	Categories []knowledgeCategory `json:"categories"`
	Memories   []knowledgeMemory   `json:"memories"`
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
	Action          string   `json:"action"`
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Path            string   `json:"path"`
	DataBase64      string   `json:"data_base64"`
	Query           string   `json:"query"`
	Question        string   `json:"question"`
	ChunkID         string   `json:"chunk_id"`
	Limit           int      `json:"limit"`
	CategoryID      string   `json:"category_id"` // "__auto__"=自动分类，"none"=未分类
	Tags            []string `json:"tags"`
	Tag             string   `json:"tag"`
	Mode            string   `json:"mode"` // hybrid（默认）| keyword
	Sort            string   `json:"sort"` // relevance（默认）| recent
	Entity          string   `json:"entity"`
	Text            string   `json:"text"`
	Scope           string   `json:"scope"`
	Source          string   `json:"source"`
	IncludeMemories *bool    `json:"include_memories"`
}

type knowledgeHit struct {
	DocID        string   `json:"doc_id"`
	DocName      string   `json:"doc_name"`
	ChunkID      string   `json:"chunk_id"`
	ChunkIndex   int      `json:"chunk_index"`
	Page         int      `json:"page"`
	Score        float64  `json:"score"`
	Snippet      string   `json:"snippet"`
	Text         string   `json:"text,omitempty"` // ask 引用带原文块全文；search 不带，走 chunk 动作打开
	CategoryID   string   `json:"category_id,omitempty"`
	CategoryName string   `json:"category_name,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Entities     []string `json:"entities,omitempty"`
	MatchedTerms []string `json:"matched_terms,omitempty"`
	Via          string   `json:"via,omitempty"` // 正文命中 / 实体关联：X（图扩展）
}

func (s *knowledgeStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// 默认分类（固定 ID，用户可改名/删除；删除后文档回未分类）。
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

func (s *knowledgeStore) read() (*knowledgeDB, error) {
	db := &knowledgeDB{Version: 2, Docs: []knowledgeDoc{},
		Categories: knowledgeDefaultCategories(), Memories: []knowledgeMemory{}}
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return db, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, knowledgeMaxStoreBytes+1))
	if e != nil {
		return nil, e
	}
	bad := errors.New("invalid knowledge database")
	if len(data) > knowledgeMaxStoreBytes {
		return nil, bad
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// 旧版 v1：纯文档数组，迁移读入（分类用默认、记忆为空）。
		if json.Unmarshal(data, &db.Docs) != nil || db.Docs == nil {
			return nil, bad
		}
	} else {
		var stored knowledgeDB
		if json.Unmarshal(data, &stored) != nil || stored.Version != 2 {
			return nil, bad
		}
		db = &stored
		if db.Docs == nil {
			db.Docs = []knowledgeDoc{}
		}
		if db.Categories == nil {
			db.Categories = []knowledgeCategory{}
		}
		if db.Memories == nil {
			db.Memories = []knowledgeMemory{}
		}
	}
	if len(db.Docs) > knowledgeMaxDocs || len(db.Categories) > 200 || len(db.Memories) > 5000 {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, d := range db.Docs {
		if !knowledgeValidID(d.ID) || ids[d.ID] || d.Name == "" ||
			(d.Status != "ready" && d.Status != "failed") {
			return nil, bad
		}
		ids[d.ID] = true
	}
	catIDs := map[string]bool{}
	for _, c := range db.Categories {
		if !knowledgeValidID(c.ID) || catIDs[c.ID] || strings.TrimSpace(c.Name) == "" {
			return nil, bad
		}
		catIDs[c.ID] = true
	}
	memIDs := map[string]bool{}
	for _, m := range db.Memories {
		if !knowledgeValidID(m.ID) || memIDs[m.ID] || strings.TrimSpace(m.Text) == "" {
			return nil, bad
		}
		memIDs[m.ID] = true
	}
	// 文档指向已删分类时回未分类，不让悬空引用卡死列表。
	for i := range db.Docs {
		if db.Docs[i].CategoryID != "" && !catIDs[db.Docs[i].CategoryID] {
			db.Docs[i].CategoryID = ""
		}
	}
	return db, nil
}

func (s *knowledgeStore) write(db *knowledgeDB) error {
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
	if e = enc.Encode(db); e == nil {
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
		db, e := s.read()
		if e != nil {
			knowledgeFail(w, 500, "storage_unavailable", "知识库存储不可用（文件损坏或无权限）")
			return
		}
		// 旧文档没有实体/摘要：内存里补齐展示，organize/下次写入时落盘。
		knowledgeBackfill(db)
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		save := func() bool {
			if e = s.write(db); e != nil {
				knowledgeFail(w, 500, "save_failed", "知识库保存失败")
				return false
			}
			return true
		}
		includeMem := q.IncludeMemories == nil || *q.IncludeMemories
		switch q.Action {
		case "status", "overview":
			emit(knowledgeOverview(db))
		case "list":
			out := make([]knowledgeDoc, 0, len(db.Docs))
			for _, doc := range db.Docs {
				if q.CategoryID == "none" && doc.CategoryID != "" {
					continue
				}
				if q.CategoryID != "" && q.CategoryID != "none" && doc.CategoryID != q.CategoryID {
					continue
				}
				if q.Tag != "" && !knowledgeHasTag(doc.Tags, q.Tag) {
					continue
				}
				if kw := strings.ToLower(strings.TrimSpace(q.Query)); kw != "" &&
					!strings.Contains(strings.ToLower(doc.Name), kw) &&
					!strings.Contains(strings.ToLower(strings.Join(doc.Tags, " ")), kw) &&
					!strings.Contains(strings.ToLower(strings.Join(doc.Entities, " ")), kw) {
					continue
				}
				out = append(out, doc.summary())
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
			emit(out)
		case "categories":
			emit(map[string]any{"categories": knowledgeCategoryViews(db)})
		case "category_create":
			name := strings.TrimSpace(q.Name)
			if name == "" || utf8.RuneCountInString(name) > 40 {
				knowledgeFail(w, 400, "invalid_category", "分类名不能为空且不超过 40 字")
				return
			}
			for _, c := range db.Categories {
				if strings.EqualFold(c.Name, name) {
					knowledgeFail(w, 409, "category_exists", "已有同名分类")
					return
				}
			}
			id, err := knowledgeNewID()
			if err != nil {
				knowledgeFail(w, 500, "id_failed", "无法分配分类编号")
				return
			}
			cat := knowledgeCategory{ID: id, Name: name, Created: s.clock().UnixMilli()}
			db.Categories = append(db.Categories, cat)
			if save() {
				emit(map[string]any{"category": cat, "categories": knowledgeCategoryViews(db)})
			}
		case "category_rename":
			name := strings.TrimSpace(q.Name)
			if name == "" || utf8.RuneCountInString(name) > 40 {
				knowledgeFail(w, 400, "invalid_category", "分类名不能为空且不超过 40 字")
				return
			}
			found := false
			for i := range db.Categories {
				if db.Categories[i].ID == q.ID {
					db.Categories[i].Name = name
					found = true
				} else if strings.EqualFold(db.Categories[i].Name, name) {
					knowledgeFail(w, 409, "category_exists", "已有同名分类")
					return
				}
			}
			if !found {
				knowledgeFail(w, 404, "not_found", "分类不存在")
				return
			}
			if save() {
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
				return
			}
			db.Categories = append(db.Categories[:idx], db.Categories[idx+1:]...)
			moved := 0
			for i := range db.Docs {
				if db.Docs[i].CategoryID == q.ID {
					db.Docs[i].CategoryID = ""
					moved++
				}
			}
			if save() {
				emit(map[string]any{"ok": true, "moved_to_uncategorized": moved,
					"categories": knowledgeCategoryViews(db)})
			}
		case "import":
			s.knowledgeImport(w, q, db, save, emit)
		case "update_doc":
			idx := -1
			for i, doc := range db.Docs {
				if doc.ID == q.ID {
					idx = i
				}
			}
			if idx < 0 {
				knowledgeFail(w, 404, "not_found", "文档不存在")
				return
			}
			if q.CategoryID == "none" {
				db.Docs[idx].CategoryID = ""
			} else if q.CategoryID != "" && q.CategoryID != "__auto__" {
				if !db.categoryExists(q.CategoryID) {
					knowledgeFail(w, 400, "invalid_category", "分类不存在")
					return
				}
				db.Docs[idx].CategoryID = q.CategoryID
			}
			if q.Tags != nil {
				db.Docs[idx].Tags = knowledgeCleanTags(q.Tags)
			}
			if name := knowledgeCleanName(q.Name); name != "" {
				db.Docs[idx].Name = name
			}
			db.Docs[idx].Updated = s.clock().UnixMilli()
			if save() {
				emit(map[string]any{"document": db.Docs[idx].summary()})
			}
		case "delete":
			idx := -1
			for i, doc := range db.Docs {
				if doc.ID == q.ID {
					idx = i
					break
				}
			}
			if idx < 0 {
				knowledgeFail(w, 404, "not_found", "文档不存在")
				return
			}
			db.Docs = append(db.Docs[:idx], db.Docs[idx+1:]...)
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "document":
			for _, doc := range db.Docs {
				if doc.ID == q.ID {
					emit(map[string]any{"document": doc,
						"category_name": db.categoryName(doc.CategoryID),
						"related":       knowledgeRelatedDocs(db, doc, 5)})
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
			hits := knowledgeSearch(db, query, knowledgeSearchOptions{
				Limit: knowledgeLimit(q.Limit, 10), CategoryID: q.CategoryID,
				Tag: q.Tag, Mode: q.Mode, Sort: q.Sort})
			resp := map[string]any{"query": query, "engine": "bm25+entity-graph",
				"mode": knowledgeSearchMode(q.Mode), "hits": hits}
			if includeMem {
				resp["memories"] = knowledgeSearchMemories(db, query, 5)
			}
			emit(resp)
		case "ask":
			question := strings.TrimSpace(q.Question)
			if question == "" {
				question = strings.TrimSpace(q.Query)
			}
			if question == "" {
				knowledgeFail(w, 400, "empty_question", "问题不能为空")
				return
			}
			hits := knowledgeSearch(db, question, knowledgeSearchOptions{
				Limit: knowledgeLimit(q.Limit, 5), CategoryID: q.CategoryID,
				Tag: q.Tag, Mode: q.Mode})
			var ctx strings.Builder
			for i := range hits {
				if chunk, doc, ok := knowledgeFindChunk(db.Docs, hits[i].ChunkID); ok {
					hits[i].Text = chunk.Text
					fmt.Fprintf(&ctx, "[%d] 《%s》%s\n%s\n\n", i+1, doc.Name, knowledgeCiteLoc(hits[i]), chunk.Text)
				}
			}
			var mems []knowledgeMemoryHit
			if includeMem {
				mems = knowledgeSearchMemories(db, question, 5)
				for _, m := range mems {
					fmt.Fprintf(&ctx, "[记忆] %s（来源：%s）\n\n", m.Text, m.Source)
				}
			}
			emit(map[string]any{
				"question": question, "mode": "retrieval-only",
				"note":           "以下为检索到的原文引用与长期记忆，未调用模型生成回答；接入模型后将基于这些引用作答并标注出处",
				"citations":      hits,
				"memories":       mems,
				"prompt_context": ctx.String(),
			})
		case "chunk":
			chunk, doc, ok := knowledgeFindChunk(db.Docs, q.ChunkID)
			if !ok {
				knowledgeFail(w, 404, "chunk_not_found", "原文块不存在（文档可能已删除）")
				return
			}
			resp := map[string]any{
				"chunk": chunk, "doc_id": doc.ID, "doc_name": doc.Name,
				"category_name": db.categoryName(doc.CategoryID),
				"page":          chunk.Page, "chunk_index": chunk.Index, "text": chunk.Text,
				"entities": chunk.Entities,
				"citation": fmt.Sprintf("《%s》%s", doc.Name, knowledgeCiteLoc(knowledgeHit{Page: chunk.Page, ChunkIndex: chunk.Index})),
				"related":  knowledgeRelatedChunks(db, doc, chunk, 5),
			}
			if chunk.Index > 0 {
				resp["prev_chunk_id"] = fmt.Sprintf("%s:%d", doc.ID, chunk.Index-1)
			}
			if chunk.Index+1 < len(doc.Chunks) {
				resp["next_chunk_id"] = fmt.Sprintf("%s:%d", doc.ID, chunk.Index+1)
			}
			emit(resp)
		case "entities":
			emit(map[string]any{"entities": knowledgeEntityViews(db, knowledgeLimit(q.Limit, 40))})
		case "graph":
			emit(knowledgeGraph(db, strings.TrimSpace(q.Entity), knowledgeLimit(q.Limit, 40)))
		case "memory_list":
			mems := append([]knowledgeMemory(nil), db.Memories...)
			sort.Slice(mems, func(i, j int) bool { return mems[i].Updated > mems[j].Updated })
			if kw := strings.TrimSpace(q.Query); kw != "" {
				hits := knowledgeSearchMemories(db, kw, 100)
				ids := map[string]bool{}
				for _, h := range hits {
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
			s.knowledgeMemoryAdd(w, q, db, save, emit)
		case "memory_delete":
			idx := -1
			for i, m := range db.Memories {
				if m.ID == q.ID {
					idx = i
				}
			}
			if idx < 0 {
				knowledgeFail(w, 404, "not_found", "记忆条目不存在")
				return
			}
			db.Memories = append(db.Memories[:idx], db.Memories[idx+1:]...)
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "organize":
			report := knowledgeOrganize(db)
			if save() {
				emit(map[string]any{"report": report, "overview": knowledgeOverview(db)})
			}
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
func (s *knowledgeStore) knowledgeImport(w http.ResponseWriter, q knowledgeRequest, db *knowledgeDB, save func() bool, emit func(any)) {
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
	if q.CategoryID != "" && q.CategoryID != "__auto__" && q.CategoryID != "none" &&
		!db.categoryExists(q.CategoryID) {
		knowledgeFail(w, 400, "invalid_category", "分类不存在")
		return
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	for i := range db.Docs {
		if db.Docs[i].SHA256 == sumHex {
			// 重复导入不复制正文；但用户这次选的分类/标签要生效。
			updated := false
			if q.CategoryID == "none" && db.Docs[i].CategoryID != "" {
				db.Docs[i].CategoryID = ""
				updated = true
			} else if q.CategoryID != "" && q.CategoryID != "__auto__" &&
				db.Docs[i].CategoryID != q.CategoryID {
				db.Docs[i].CategoryID = q.CategoryID
				updated = true
			}
			if tags := knowledgeCleanTags(q.Tags); len(tags) > 0 {
				db.Docs[i].Tags = tags
				updated = true
			}
			if updated {
				db.Docs[i].Updated = s.clock().UnixMilli()
				if !save() {
					return
				}
			}
			emit(map[string]any{"document": db.Docs[i].summary(), "duplicate": true,
				"classification_updated": updated,
				"category_name":          db.categoryName(db.Docs[i].CategoryID)})
			return
		}
	}
	if len(db.Docs) >= knowledgeMaxDocs {
		knowledgeFail(w, 409, "doc_limit", "知识库文档数已达上限（500），请先删除不需要的")
		return
	}
	id, err := knowledgeNewID()
	if err != nil {
		knowledgeFail(w, 500, "id_failed", "无法分配文档编号")
		return
	}
	doc := knowledgeDoc{
		ID: id, Name: name, Kind: kind, SHA256: sumHex,
		SizeBytes: int64(len(data)), Created: s.clock().UnixMilli(),
		Tags: knowledgeCleanTags(q.Tags),
	}
	if q.CategoryID != "" && q.CategoryID != "__auto__" && q.CategoryID != "none" {
		doc.CategoryID = q.CategoryID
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
		db.Docs = append(db.Docs, doc)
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
	knowledgeEnrichDoc(&doc) // 实体/关键词 + 摘录摘要 + 块实体（关系图）
	autoCategory := false
	if q.CategoryID == "" || q.CategoryID == "__auto__" {
		if catID := knowledgeAutoCategory(db, doc); catID != "" {
			doc.CategoryID = catID
			autoCategory = true
		}
	}
	db.Docs = append(db.Docs, doc)
	if save() {
		emit(map[string]any{"document": doc.summary(), "duplicate": false,
			"auto_category": autoCategory,
			"category_name": db.categoryName(doc.CategoryID)})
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

// knowledgeSearch 双层检索（LightRAG 思路的本地规则版）：
// 低层对全部 ready 文档的块做 BM25（k1=1.2, b=0.75），标题/标签/分类
// 命中给整篇加权；高层（mode=hybrid，默认）把查询命中的实体沿同块共现
// 关系扩展，含关联实体的块得到封顶加权并在 via 标明，不冒充语义检索。
// 个人知识库规模下每次查询全量扫块足够快，不维护独立索引文件。
func knowledgeSearch(db *knowledgeDB, query string, opt knowledgeSearchOptions) []knowledgeHit {
	limit := opt.Limit
	if limit <= 0 {
		limit = 10
	}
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
	for _, doc := range db.Docs {
		if doc.Status != "ready" || !knowledgeDocInScope(doc, opt) {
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
			for t := range tf {
				df[t]++
			}
			corpus = append(corpus, scored{doc, chunk, tf, len(tokens)})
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
	type ranked struct {
		hit     knowledgeHit
		created int64
	}
	var rankedHits []ranked
	byChunk := map[string]int{}
	maxScore := 0.0
	for _, c := range corpus {
		score := 0.0
		var matched []string
		for _, t := range terms {
			f := float64(c.tf[t])
			if f == 0 {
				continue
			}
			matched = append(matched, t)
			idf := math.Log(1 + (float64(n)-float64(df[t])+0.5)/(float64(df[t])+0.5))
			score += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(c.dl)/avgdl))
		}
		// 标题/标签/实体字面命中：整篇相关，但只给小加权不盖过正文。
		meta := strings.ToLower(c.doc.Name + " " + strings.Join(c.doc.Tags, " ") +
			" " + strings.Join(c.doc.Entities, " "))
		metaHit := false
		for _, t := range terms {
			if len([]rune(t)) >= 2 && strings.Contains(meta, t) {
				metaHit = true
				break
			}
		}
		if score == 0 && !metaHit {
			continue
		}
		if metaHit {
			score += 0.3
		}
		via := "正文命中"
		if len(matched) == 0 {
			via = "标题/标签命中"
			snippetTerms := terms
			_ = snippetTerms
		}
		hit := knowledgeHit{
			DocID: c.doc.ID, DocName: c.doc.Name, ChunkID: c.chunk.ID,
			ChunkIndex: c.chunk.Index, Page: c.chunk.Page, Score: score,
			Snippet:    knowledgeSnippet(c.chunk.Text, terms),
			CategoryID: c.doc.CategoryID, CategoryName: db.categoryName(c.doc.CategoryID),
			Tags: c.doc.Tags, Entities: c.chunk.Entities,
			MatchedTerms: matched, Via: via,
		}
		byChunk[hit.ChunkID] = len(rankedHits)
		rankedHits = append(rankedHits, ranked{hit, c.doc.Created})
		if score > maxScore {
			maxScore = score
		}
	}
	// 高层：实体关系扩展。查询命中的实体 -> 共现邻居 -> 含邻居的块。
	if knowledgeSearchMode(opt.Mode) == "hybrid" {
		neighbors := knowledgeEntityNeighbors(db, query, opt)
		if len(neighbors) > 0 {
			capBoost := maxScore * 0.25
			if capBoost == 0 {
				capBoost = 0.5
			}
			maxWeight := 0.0
			for _, wgt := range neighbors {
				if wgt > maxWeight {
					maxWeight = wgt
				}
			}
			for _, c := range corpus {
				bestEntity, bestWeight := "", 0.0
				for _, ent := range c.chunk.Entities {
					if wgt, ok := neighbors[ent]; ok && wgt > bestWeight {
						bestEntity, bestWeight = ent, wgt
					}
				}
				if bestEntity == "" || maxWeight == 0 {
					continue
				}
				boost := capBoost * bestWeight / maxWeight
				if idx, ok := byChunk[c.chunk.ID]; ok {
					rankedHits[idx].hit.Score += boost
					strong := false
					for _, t := range rankedHits[idx].hit.MatchedTerms {
						if len([]rune(t)) >= 2 {
							strong = true
						}
					}
					if strong {
						rankedHits[idx].hit.Via = "正文命中 · 实体关联：" + bestEntity
					} else {
						// 只靠单字擦边命中的，诚实标为实体关联召回
						rankedHits[idx].hit.Via = "实体关联：" + bestEntity
					}
					continue
				}
				hit := knowledgeHit{
					DocID: c.doc.ID, DocName: c.doc.Name, ChunkID: c.chunk.ID,
					ChunkIndex: c.chunk.Index, Page: c.chunk.Page, Score: boost,
					Snippet:    knowledgeSnippet(c.chunk.Text, []string{bestEntity}),
					CategoryID: c.doc.CategoryID, CategoryName: db.categoryName(c.doc.CategoryID),
					Tags: c.doc.Tags, Entities: c.chunk.Entities,
					Via: "实体关联：" + bestEntity,
				}
				byChunk[hit.ChunkID] = len(rankedHits)
				rankedHits = append(rankedHits, ranked{hit, c.doc.Created})
			}
		}
	}
	sort.Slice(rankedHits, func(i, j int) bool {
		if opt.Sort == "recent" && rankedHits[i].created != rankedHits[j].created {
			return rankedHits[i].created > rankedHits[j].created
		}
		if rankedHits[i].hit.Score != rankedHits[j].hit.Score {
			return rankedHits[i].hit.Score > rankedHits[j].hit.Score
		}
		if rankedHits[i].hit.DocName != rankedHits[j].hit.DocName {
			return rankedHits[i].hit.DocName < rankedHits[j].hit.DocName
		}
		return rankedHits[i].hit.ChunkIndex < rankedHits[j].hit.ChunkIndex
	})
	if len(rankedHits) > limit {
		rankedHits = rankedHits[:limit]
	}
	for _, r := range rankedHits {
		r.hit.Score = math.Round(r.hit.Score*1000) / 1000
		hits = append(hits, r.hit)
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

// ---- 分类 / 实体图 / 记忆（重做新增）----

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
				Entities:     c.Entities, Via: "共享实体：" + first,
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
			db.Memories[i].Updated = now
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
		Created: now, Updated: now, Revision: 1}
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
		return out[i].Updated > out[j].Updated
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
			if m.Updated > kept[idx].Updated {
				kept[idx].Updated = m.Updated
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
