package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// Library helpers shared by the assistant room ecosystem actions and the
// single-item context injection used when a task dispatches to a real model.

func (s *knowledgeStore) libraryList(query string) ([]knowledgeDoc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return nil, e
	}
	qInfo := newSearchQueryInfo(query)
	type libRank struct {
		doc   knowledgeDoc
		score int
	}
	ranked := make([]libRank, 0, len(all))
	for _, doc := range all {
		score := 0
		if !qInfo.Empty {
			if qInfo.TooLong {
				continue
			}
			m := qInfo.Match(
				searchField{Name: "name", Text: doc.Name, Weight: 20},
				searchField{Name: "project_id", Text: doc.ProjectID, Weight: 5},
			)
			if m.Score == 0 {
				continue
			}
			score = m.Score
		}
		ranked = append(ranked, libRank{doc: doc.summary(), score: score})
	}
	// 非空查询按匹配等级排序；空查询/同分保持 newest first + ID 稳定顺序。
	for i := 1; i < len(ranked); i++ {
		for j := i; j > 0; j-- {
			a, b := ranked[j], ranked[j-1]
			better := false
			if a.score != b.score {
				better = a.score > b.score
			} else {
				better = a.doc.Created > b.doc.Created || (a.doc.Created == b.doc.Created && a.doc.ID < b.doc.ID)
			}
			if !better {
				break
			}
			ranked[j], ranked[j-1] = ranked[j-1], ranked[j]
		}
	}
	out := make([]knowledgeDoc, 0, len(ranked))
	for _, r := range ranked {
		out = append(out, r.doc)
	}
	return out, nil
}

func (s *knowledgeStore) libraryByID(id string) (knowledgeDoc, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return knowledgeDoc{}, false, e
	}
	for _, doc := range all {
		if doc.ID == id {
			return doc, true, nil
		}
	}
	return knowledgeDoc{}, false, nil
}

func (s *knowledgeStore) searchLibraryWithMeta(query string, limit int) ([]knowledgeHit, map[string]any, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil, errWith("query_empty", "搜索词不能为空")
	}
	if len([]rune(query)) > unifiedSearchMaxQueryRunes {
		return nil, nil, errWith("query_too_long", "搜索词过长（最多 128 个字）")
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return nil, nil, e
	}
	hits, meta := s.knowledgeSearchWithEmbeddingLocked(all, query, limit)
	return hits, meta, nil
}

func (s *knowledgeStore) searchLibrary(query string, limit int) ([]knowledgeHit, error) {
	hits, _, e := s.searchLibraryWithMeta(query, limit)
	return hits, e
}

func (s *knowledgeStore) deleteLibrary(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return false, e
	}
	idx := -1
	for i, doc := range all {
		if doc.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	// BATCH13: 删除墓碑参与跨进程合并，防止旧进程复活。
	tomb := all[idx]
	nowMS := s.clock().UnixMilli()
	if nowMS <= knowledgeDocUpdatedMS(tomb) {
		nowMS = knowledgeDocUpdatedMS(tomb) + 1
	}
	tomb.Status = "deleted"
	tomb.UpdatedAtMS = nowMS
	tomb.Error = ""
	tomb.ErrorCode = "deleted"
	tomb.Chunks = nil
	tomb.Content = ""
	tomb.ChunkCount = 0
	tomb.Chars = 0
	tomb.Pages = 0
	tomb.Warnings = nil
	all[idx] = tomb
	if e := s.write(all); e != nil {
		return false, e
	}
	active := make([]knowledgeDoc, 0, len(all))
	for _, doc := range all {
		if !knowledgeTombstone(doc) {
			active = append(active, doc)
		}
	}
	_ = s.pruneVectorIndexLocked(active)
	return true, nil
}

// importLibrary imports plain text or a local PDF/TXT/MD path into the same
// knowledge store used by /migration/knowledge, so both surfaces share data.
func (s *knowledgeStore) importLibrary(name, text, path, projectID string) (knowledgeDoc, bool, int, string, error) {
	text = strings.TrimSpace(text)
	path = strings.TrimSpace(path)
	name = knowledgeCleanName(name)
	if len(projectID) > 128 {
		return knowledgeDoc{}, false, 400, "project_id is too long", errors.New("project_id is too long")
	}
	if text != "" && path != "" {
		return knowledgeDoc{}, false, 400, "text 和 path 只能给一个", errors.New("ambiguous source")
	}
	var data []byte
	switch {
	case path != "":
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return knowledgeDoc{}, false, 400, "找不到这个文件，请检查路径", errors.New("file not found")
		}
		if info.Size() > knowledgeMaxFileBytes {
			return knowledgeDoc{}, false, 413, "文件超过 64MB 上限", errors.New("file too large")
		}
		data, err = os.ReadFile(path)
		if err != nil {
			return knowledgeDoc{}, false, 400, "文件读不了（可能被占用或无权限）", err
		}
		if name == "" {
			name = knowledgeCleanName(path)
		}
	case text != "":
		if len(text) > 1<<20 {
			return knowledgeDoc{}, false, 413, "text 超过 1MB 上限，较大文件请用 path 导入", errors.New("text too large")
		}
		if !utf8.ValidString(text) {
			return knowledgeDoc{}, false, 400, "文本不是 UTF-8 编码", errors.New("invalid utf8")
		}
		data = []byte(text)
		if name == "" {
			name = "未命名资料.md"
		}
	default:
		return knowledgeDoc{}, false, 400, "请提供 text 或 path", errors.New("missing source")
	}
	kind := knowledgeKindForName(name, data)
	if kind == "" {
		return knowledgeDoc{}, false, 415, "只支持 PDF、DOCX、XLSX、PPTX、纯文本（.txt）和 Markdown（.md）", errors.New("unsupported type")
	}
	if kind == "text" && !utf8.Valid(data) {
		return knowledgeDoc{}, false, 400, "文本不是 UTF-8 编码，无法导入", errors.New("invalid utf8")
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return knowledgeDoc{}, false, 500, "知识库存储不可用", e
	}
	for _, doc := range all {
		if doc.SHA256 == sumHex {
			return doc.summary(), true, 200, "", nil
		}
	}
	if len(all) >= knowledgeMaxDocs {
		return knowledgeDoc{}, false, 409, "知识库文档数已达上限（500）", errors.New("doc limit")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return knowledgeDoc{}, false, 500, "无法分配文档编号", err
	}
	nowMS := s.clock().UnixMilli()
	doc := knowledgeDoc{
		ID: hex.EncodeToString(id[:]), Name: name, Kind: kind, SHA256: sumHex,
		SizeBytes: int64(len(data)), Created: nowMS, UpdatedAtMS: nowMS, ProjectID: projectID,
	}
	parsed, parseErr := knowledgeParseInput(name, data)
	if parseErr == nil {
		doc.Kind = parsed.Kind
		doc.Pages = parsed.Pages
		doc.Warnings = parsed.Warnings
		doc.Chunks, doc.Content, doc.Chars = knowledgeBuildChunks(doc.ID, parsed.Blocks)
		doc.ChunkCount = len(doc.Chunks)
		if len(doc.Chunks) == 0 {
			parseErr = knowledgeOfficeError("no_text_layer", "没有提取到可检索的正文")
		}
	}
	if parseErr != nil {
		doc.Status = "failed"
		doc.Error = parseErr.msg
		doc.ErrorCode = parseErr.code
		doc.Chunks = nil
		doc.Content = ""
		doc.ChunkCount = 0
		all = append(all, doc)
		if e := s.write(all); e != nil {
			return knowledgeDoc{}, false, 500, "知识库保存失败", e
		}
		return doc.summary(), false, 422, parseErr.msg, errors.New(parseErr.msg)
	}
	doc.Status = "ready"
	all = append(all, doc)
	if e := s.write(all); e != nil {
		return knowledgeDoc{}, false, 500, "知识库保存失败", e
	}
	_ = s.syncVectorsLocked(all)
	return doc.summary(), false, 200, "", nil
}

// libraryContext builds the bounded text block injected into a real model task
// for explicitly selected library items.
func (s *knowledgeStore) libraryContext(ids []string, query string) (string, error) {
	if len(ids) == 0 {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return "", e
	}
	byID := map[string]knowledgeDoc{}
	for _, doc := range all {
		byID[doc.ID] = doc
	}
	var b strings.Builder
	b.WriteString("以下是从研伴资料库按所选条目检索出的原文摘录（只可引用这些真实内容，不得编造）：\n")
	const maxRunes = 8000
	cur := 0
	for _, id := range ids {
		doc, ok := byID[id]
		if !ok {
			return "", fmt.Errorf("library item not found: %s", id)
		}
		if doc.Status != "ready" || len(doc.Chunks) == 0 {
			return "", fmt.Errorf("library item is not ready: %s", doc.Name)
		}
		var chosen []knowledgeChunk
		if strings.TrimSpace(query) != "" {
			hits := knowledgeSearch([]knowledgeDoc{doc}, query, 3)
			seen := map[string]bool{}
			for _, h := range hits {
				if ck, _, ok := knowledgeFindChunk([]knowledgeDoc{doc}, h.ChunkID); ok && !seen[ck.ID] {
					seen[ck.ID] = true
					chosen = append(chosen, ck)
				}
			}
		}
		if len(chosen) == 0 {
			for i := 0; i < len(doc.Chunks) && i < 2; i++ {
				chosen = append(chosen, doc.Chunks[i])
			}
		}
		for _, ck := range chosen {
			loc := fmt.Sprintf("块 %d", ck.Index+1)
			if ck.Page > 0 {
				loc = fmt.Sprintf("第 %d 页 · 块 %d", ck.Page, ck.Index+1)
			}
			block := fmt.Sprintf("《%s》%s：\n%s\n", doc.Name, loc, ck.Text)
			n := utf8.RuneCountInString(block)
			if cur+n > maxRunes {
				remain := maxRunes - cur
				if remain > 80 {
					r := []rune(block)
					b.WriteString(string(r[:remain]))
				}
				return strings.TrimSpace(b.String()), nil
			}
			b.WriteString(block)
			cur += n
		}
	}
	return strings.TrimSpace(b.String()), nil
}
