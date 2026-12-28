package main

// 知识库可选本地真向量（llama.cpp / OpenAI 兼容 embedding 接口）：
//   - 接入点：环境变量 YANBAN_EMBEDDING_URL / YANBAN_LLAMA_EMBED_URL（完整 URL），
//     或 LLAMA_SERVER_URL（如 http://127.0.0.1:8080，自动补 /v1/embeddings）；
//     未显式配置时自动探测本机 llama.cpp 常见端口 127.0.0.1:8080 / 8081。
//   - 向量落盘：knowledge-vectors.json（与 knowledge.json 同目录，原子写入），
//     键为 chunk_id，向量做 L2 单位化（float32）；模型/维度变化时自动重建。
//   - 入库增量：只对索引中缺失或维度不符的块调用 embedding 接口；删除/重建时
//     同步清理向量文件，重启后删除的文档不会被旧向量召回。
//   - 回退：未配置/探测失败/请求失败/向量落盘失败时，自动回退第四批本地
//     TF-IDF+同义扩展混合检索；semantic_mode 如实标注 local_tfidf_synonym，
//     semantic_vector_enabled=false，并带 semantic_error / semantic_note。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	knowledgeVectorVersion      = 1
	knowledgeVectorMaxFileBytes = 256 << 20
	knowledgeVectorMaxResponse  = 16 << 20
	knowledgeVectorSemanticMin  = 0.30
	knowledgeVectorDefaultModel = "local"
)

type knowledgeVectorIndex struct {
	Version     int                  `json:"version"`
	Model       string               `json:"model"`
	Dim         int                  `json:"dim"`
	Vectors     map[string][]float32 `json:"vectors"`
	ChunkHashes map[string]string    `json:"chunk_hashes,omitempty"` // BATCH8: 增量重索引检测块内容是否变化
	UpdatedAtMS int64                `json:"updated_at_ms"`
}

func knowledgeChunkHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])[:24]
}

func (s *knowledgeStore) vectorIndexPath() string {
	ext := filepath.Ext(s.path)
	if ext == "" {
		return s.path + "-vectors.json"
	}
	return strings.TrimSuffix(s.path, ext) + "-vectors.json"
}

func newKnowledgeVectorIndex() knowledgeVectorIndex {
	return knowledgeVectorIndex{Version: knowledgeVectorVersion, Vectors: map[string][]float32{}, ChunkHashes: map[string]string{}}
}

func (s *knowledgeStore) readVectorIndexLocked() (knowledgeVectorIndex, error) {
	idx := newKnowledgeVectorIndex()
	path := s.vectorIndexPath()
	data, exists, recovered, backup, e := durableReadFile(path, knowledgeVectorMaxFileBytes, s.clock)
	if e != nil {
		return idx, e
	}
	if recovered {
		s.markRecoveredLocked(backup)
		return idx, nil
	}
	if !exists {
		return idx, nil
	}
	var got knowledgeVectorIndex
	bad := func() (knowledgeVectorIndex, error) {
		bp, ie := durableIsolateCorrupt(path, s.clock)
		if ie != nil {
			return idx, ie
		}
		s.markRecoveredLocked(bp)
		return idx, nil
	}
	if json.Unmarshal(data, &got) != nil || got.Version != knowledgeVectorVersion {
		return bad()
	}
	if got.Vectors == nil {
		got.Vectors = map[string][]float32{}
	}
	if got.ChunkHashes == nil {
		got.ChunkHashes = map[string]string{}
	}
	if len(got.Vectors) > 500000 {
		return bad()
	}
	return got, nil
}

func (s *knowledgeStore) writeVectorIndexLocked(idx knowledgeVectorIndex) error {
	if idx.Vectors == nil {
		idx.Vectors = map[string][]float32{}
	}
	idx.Version = knowledgeVectorVersion
	idx.UpdatedAtMS = s.clock().UnixMilli()
	return durableWriteJSON(s.vectorIndexPath(), idx, 0600)
}

func knowledgeNormalizeVector(v []float64) ([]float32, error) {
	if len(v) == 0 || len(v) > 16384 {
		return nil, fmt.Errorf("embedding 维度无效（%d）", len(v))
	}
	sum := 0.0
	for _, x := range v {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, errors.New("embedding 含非有限数值")
		}
		sum += x * x
	}
	if sum <= 0 {
		return nil, errors.New("embedding 为零向量")
	}
	norm := math.Sqrt(sum)
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(x / norm)
	}
	return out, nil
}

func knowledgeVectorCosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	dot := 0.0
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	if dot > 1 {
		dot = 1
	}
	if dot < -1 {
		dot = -1
	}
	return dot
}

func normalizeEmbeddingEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" {
		return raw
	}
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/embeddings"), strings.HasSuffix(p, "/embedding"):
		u.Path = p
	case strings.HasSuffix(p, "/v1"):
		u.Path = p + "/embeddings"
	default:
		u.Path = p + "/v1/embeddings"
	}
	return u.String()
}

func envEmbeddingURL() string {
	for _, k := range []string{"YANBAN_EMBEDDING_URL", "YANBAN_LLAMA_EMBED_URL"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return normalizeEmbeddingEndpoint(v)
		}
	}
	if v := strings.TrimSpace(os.Getenv("LLAMA_SERVER_URL")); v != "" {
		return normalizeEmbeddingEndpoint(v)
	}
	return ""
}

// embeddingResolutionLocked 返回候选 endpoint（按优先级）与模型名。
// 优先级：测试字段 embeddingURL/embeddingModel > embedding-config.json
// （enabled=false 时显式停用，返回空候选）> 环境变量 > 本机自动探测。
func (s *knowledgeStore) embeddingResolutionLocked() (candidates []string, explicit bool, model string) {
	cfg, cfgExists, _ := s.readEmbeddingConfigLocked()
	model = strings.TrimSpace(s.embeddingModel)
	if model == "" && cfgExists {
		model = strings.TrimSpace(cfg.Model)
	}
	if model == "" {
		model = strings.TrimSpace(os.Getenv("YANBAN_EMBEDDING_MODEL"))
	}
	if model == "" {
		model = knowledgeVectorDefaultModel
	}
	if u := strings.TrimSpace(s.embeddingURL); u != "" {
		return []string{normalizeEmbeddingEndpoint(u)}, true, model
	}
	if cfgExists {
		if !cfg.Enabled {
			return nil, true, model
		}
		if ep := strings.TrimSpace(cfg.Endpoint); ep != "" {
			return []string{normalizeEmbeddingEndpoint(ep)}, true, model
		}
		return nil, true, model
	}
	if u := envEmbeddingURL(); u != "" {
		return []string{u}, true, model
	}
	// 未显式配置：自动探测本机 llama.cpp 常见端口（不会越权访问外网）。
	return []string{
		"http://127.0.0.1:8080/v1/embeddings",
		"http://127.0.0.1:8081/v1/embeddings",
	}, false, model
}

func (s *knowledgeStore) embeddingHTTPClientLocked() *http.Client {
	if s.embeddingClient != nil {
		return s.embeddingClient
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (s *knowledgeStore) markEmbeddingFailedLocked(reason string) {
	s.embedProbeDone = true
	s.embedReady = false
	s.embedErr = connectorTruncate(strings.TrimSpace(reason), 300)
	s.embedRetryAfter = s.clock().Add(30 * time.Second)
}

// ensureEmbeddingLocked 探测/复用缓存的本地 embedding 服务可用性。
func (s *knowledgeStore) ensureEmbeddingLocked() (endpoint, model string, client *http.Client, dim int, ready bool, reason string) {
	now := s.clock()
	if s.embedProbeDone && (s.embedReady || now.Before(s.embedRetryAfter)) {
		if s.embedReady {
			return s.embedEndpoint, s.embedModelName, s.embeddingHTTPClientLocked(), s.embedDim, true, ""
		}
		return "", s.embedModelName, nil, 0, false, s.embedErr
	}
	candidates, explicit, model := s.embeddingResolutionLocked()
	onnxReason := ""
	if !explicit {
		// 未显式配置 HTTP embedding：内置 ONNX 模型就位则优先神经嵌入
		// （对齐 Rust knowledge_store 的 onnx 优先于 n-gram）；未就位或
		// 加载失败如实记录原因并继续本机 HTTP 自动探测。
		if endpoint, onnxModel, dim, reason, ok := s.tryOnnxEmbeddingLocked(); ok {
			s.embedProbeDone = true
			s.embedReady = true
			s.embedEndpoint = endpoint
			s.embedModelName = onnxModel
			s.embedDim = dim
			s.embedErr = ""
			s.embedRetryAfter = time.Time{}
			s.embedClient = s.embeddingHTTPClientLocked()
			return endpoint, onnxModel, s.embedClient, dim, true, ""
		} else {
			onnxReason = reason
		}
	}
	client = s.embeddingHTTPClientLocked()
	lastErr := ""
	if len(candidates) == 0 {
		lastErr = "embedding 配置已停用（enabled=false）"
	}
	for _, ep := range candidates {
		u, pe := url.Parse(ep)
		if pe != nil || u.Host == "" {
			lastErr = "embedding 端点 URL 不合法：" + connectorTruncate(ep, 120)
			break
		}
		timeout := 4 * time.Second
		if !explicit {
			timeout = 350 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		vecs, e := s.embedCallWithClient(ctx, client, ep, model, []string{"ping"})
		cancel()
		if e == nil && len(vecs) == 1 && len(vecs[0]) > 0 {
			s.embedProbeDone = true
			s.embedReady = true
			s.embedEndpoint = ep
			s.embedModelName = model
			s.embedDim = len(vecs[0])
			s.embedErr = ""
			s.embedRetryAfter = time.Time{}
			s.embedClient = client
			return ep, model, client, len(vecs[0]), true, ""
		}
		if e != nil {
			lastErr = e.Error()
		} else {
			lastErr = "embedding 探测返回空向量"
		}
		if explicit {
			break
		}
	}
	if lastErr == "" {
		lastErr = "未配置或未检测到本地 embedding 服务"
	}
	if onnxReason != "" {
		lastErr = "ONNX 嵌入不可用（" + onnxReason + "）；" + lastErr
	}
	lastErr = connectorTruncate(lastErr, 240)
	s.embedProbeDone = true
	s.embedReady = false
	s.embedModelName = model
	s.embedErr = lastErr
	s.embedClient = client
	if explicit {
		s.embedRetryAfter = now.Add(15 * time.Second)
	} else {
		s.embedRetryAfter = now.Add(60 * time.Second)
	}
	return "", model, nil, 0, false, lastErr
}

func parseEmbeddingResponse(body []byte, want int) ([][]float32, error) {
	type embItem struct {
		Index     *int      `json:"index"`
		Embedding []float64 `json:"embedding"`
	}
	var top struct {
		Data      []embItem `json:"data"`
		Embedding []float64 `json:"embedding"`
		Error     any       `json:"error"`
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("embedding 接口返回空响应")
	}
	if trimmed[0] == '[' {
		var arr []embItem
		if e := json.Unmarshal(trimmed, &arr); e != nil {
			return nil, errors.New("embedding 响应 JSON 解析失败")
		}
		top.Data = arr
	} else if e := json.Unmarshal(trimmed, &top); e != nil {
		return nil, errors.New("embedding 响应 JSON 解析失败")
	}
	if top.Error != nil && len(top.Data) == 0 && len(top.Embedding) == 0 {
		return nil, fmt.Errorf("embedding 接口错误：%s", connectorTruncate(fmt.Sprint(top.Error), 200))
	}
	items := top.Data
	if len(items) == 0 && len(top.Embedding) > 0 {
		items = []embItem{{Embedding: top.Embedding}}
	}
	if len(items) == 0 {
		return nil, errors.New("embedding 响应缺少向量数据")
	}
	out := make([][]float32, want)
	assigned := make([]bool, want)
	sequential := true
	for _, it := range items {
		if it.Index == nil || *it.Index != 0 {
			sequential = false
			break
		}
	}
	if len(items) == want && sequential {
		for i, it := range items {
			v, e := knowledgeNormalizeVector(it.Embedding)
			if e != nil {
				return nil, e
			}
			out[i] = v
			assigned[i] = true
		}
	} else {
		for i, it := range items {
			idx := i
			if it.Index != nil {
				idx = *it.Index
			}
			if idx < 0 || idx >= want {
				return nil, fmt.Errorf("embedding 响应 index 越界：%d", idx)
			}
			if assigned[idx] {
				return nil, fmt.Errorf("embedding 响应 index 重复：%d", idx)
			}
			v, e := knowledgeNormalizeVector(it.Embedding)
			if e != nil {
				return nil, e
			}
			out[idx] = v
			assigned[idx] = true
		}
	}
	dim := 0
	for i, v := range out {
		if !assigned[i] || len(v) == 0 {
			return nil, fmt.Errorf("embedding 响应缺少第 %d 条向量", i)
		}
		if dim == 0 {
			dim = len(v)
		} else if len(v) != dim {
			return nil, errors.New("embedding 响应向量维度不一致")
		}
	}
	return out, nil
}

// embedCallWithClient 调用本地 llama.cpp / OpenAI 兼容 embedding 接口。
// 支持 OpenAI `/v1/embeddings`（{"model","input":[...]}) 与 llama.cpp 旧式
// `/embedding`（{"content": "..."}），兼容 data[].embedding / embedding / 数组响应。
func (s *knowledgeStore) embedCallWithClient(ctx context.Context, client *http.Client, endpoint, model string, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	if endpoint == onnxEmbeddingEndpoint {
		return s.onnxEmbedTexts(texts)
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	u, e := url.Parse(endpoint)
	if e != nil || u.Host == "" {
		return nil, errors.New("embedding 接口地址不合法")
	}
	legacy := strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/embedding") &&
		!strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/embeddings")
	post := func(payload any) ([]byte, error) {
		raw, e := json.Marshal(payload)
		if e != nil {
			return nil, e
		}
		req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "yanban-desktop")
		resp, e := client.Do(req)
		if e != nil {
			return nil, fmt.Errorf("连接本地 embedding 服务失败：%w", e)
		}
		defer resp.Body.Close()
		body, e := io.ReadAll(io.LimitReader(resp.Body, knowledgeVectorMaxResponse+1))
		if e != nil {
			return nil, fmt.Errorf("读取 embedding 响应失败：%w", e)
		}
		if len(body) > knowledgeVectorMaxResponse {
			return nil, errors.New("embedding 响应超过 16MB 上限")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("embedding 接口返回 HTTP %d：%s", resp.StatusCode, connectorTruncate(strings.TrimSpace(string(body)), 200))
		}
		return body, nil
	}
	if legacy {
		out := make([][]float32, len(texts))
		for i, text := range texts {
			body, e := post(map[string]any{"content": text, "model": model})
			if e != nil {
				return nil, e
			}
			vecs, e := parseEmbeddingResponse(body, 1)
			if e != nil {
				return nil, e
			}
			out[i] = vecs[0]
		}
		return out, nil
	}
	body, e := post(map[string]any{"model": model, "input": texts})
	if e != nil {
		return nil, e
	}
	return parseEmbeddingResponse(body, len(texts))
}

type knowledgeVectorSyncResult struct {
	Active      bool
	Model       string
	Endpoint    string
	Dim         int
	Indexed     int
	Added       int
	Removed     int
	TotalChunks int
	Err         string
}

// syncVectorsLocked 同步向量索引：清理已删除块的旧向量；模型可用时只增量
// 计算缺失块的向量并原子落盘；不可用时保留清理结果并回退 TF-IDF 模式。
func (s *knowledgeStore) syncVectorsLocked(all []knowledgeDoc) knowledgeVectorSyncResult {
	res := knowledgeVectorSyncResult{}
	valid := map[string]knowledgeChunk{}
	for _, doc := range all {
		if doc.Status != "ready" {
			continue
		}
		for _, c := range doc.Chunks {
			valid[c.ID] = c
		}
	}
	res.TotalChunks = len(valid)
	idx, readErr := s.readVectorIndexLocked()
	reset := false
	if readErr != nil {
		idx = newKnowledgeVectorIndex()
		reset = true
	}
	if idx.Vectors == nil {
		idx.Vectors = map[string][]float32{}
	}
	if idx.ChunkHashes == nil {
		idx.ChunkHashes = map[string]string{}
	}
	changed := reset
	for id := range idx.Vectors {
		if _, ok := valid[id]; !ok {
			delete(idx.Vectors, id)
			delete(idx.ChunkHashes, id)
			res.Removed++
			changed = true
		}
	}
	// 块内容变化检测：同一 chunk id 文本变了，删除旧向量并强制重新 embedding（只影响该文档）。
	for id, c := range valid {
		h := knowledgeChunkHash(c.Text)
		if old, ok := idx.ChunkHashes[id]; ok && old != h {
			if _, has := idx.Vectors[id]; has {
				delete(idx.Vectors, id)
				res.Removed++
				changed = true
			}
			delete(idx.ChunkHashes, id)
		}
	}
	endpoint, model, client, dim, ready, reason := s.ensureEmbeddingLocked()
	if !ready {
		if changed && s.vectorIndexFileExistsLocked() {
			_ = s.writeVectorIndexLocked(idx)
		}
		res.Active = false
		res.Model = model
		res.Err = reason
		res.Indexed = len(idx.Vectors)
		return res
	}
	if idx.Model != model || idx.Dim != dim {
		if len(idx.Vectors) > 0 {
			res.Removed += len(idx.Vectors)
		}
		idx.Vectors = map[string][]float32{}
		idx.Model = model
		idx.Dim = dim
		changed = true
	}
	missing := make([]knowledgeChunk, 0)
	for id, c := range valid {
		if v, ok := idx.Vectors[id]; !ok || len(v) != dim {
			missing = append(missing, c)
		}
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].ID < missing[j].ID })
	if len(missing) > 0 {
		texts := make([]string, len(missing))
		for i, c := range missing {
			texts[i] = c.Text
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		vecs, e := s.embedCallWithClient(ctx, client, endpoint, model, texts)
		cancel()
		if e != nil {
			s.markEmbeddingFailedLocked(e.Error())
			if changed && s.vectorIndexFileExistsLocked() {
				_ = s.writeVectorIndexLocked(idx)
			}
			res.Active = false
			res.Model = model
			res.Endpoint = endpoint
			res.Err = connectorTruncate(e.Error(), 240)
			res.Indexed = len(idx.Vectors)
			return res
		}
		for i, c := range missing {
			idx.Vectors[c.ID] = vecs[i]
			idx.ChunkHashes[c.ID] = knowledgeChunkHash(c.Text)
		}
		res.Added = len(missing)
		changed = true
	}
	// 旧版向量文件没有 chunk_hashes：为仍有效且未重建的块补哈希（不重新 embedding）。
	for id, c := range valid {
		if _, has := idx.Vectors[id]; !has {
			continue
		}
		if _, ok := idx.ChunkHashes[id]; !ok {
			idx.ChunkHashes[id] = knowledgeChunkHash(c.Text)
			changed = true
		}
	}
	if idx.Model != model || idx.Dim != dim {
		idx.Model = model
		idx.Dim = dim
		changed = true
	}
	if changed {
		if e := s.writeVectorIndexLocked(idx); e != nil {
			res.Active = false
			res.Model = model
			res.Endpoint = endpoint
			res.Err = "向量索引落盘失败：" + connectorTruncate(e.Error(), 200)
			res.Indexed = len(idx.Vectors)
			return res
		}
	}
	res.Active = true
	res.Model = model
	res.Endpoint = endpoint
	res.Dim = dim
	res.Indexed = len(idx.Vectors)
	return res
}

func (s *knowledgeStore) vectorIndexFileExistsLocked() bool {
	_, e := os.Stat(s.vectorIndexPath())
	return e == nil
}

// pruneVectorIndexLocked 只同步删除：移除不存在文档块的向量并原子写回（无论
// 当前 embedding 服务是否可用都执行，避免删除后重启被旧向量召回）。
func (s *knowledgeStore) pruneVectorIndexLocked(all []knowledgeDoc) int {
	idx, e := s.readVectorIndexLocked()
	if e != nil || !s.vectorIndexFileExistsLocked() {
		return 0
	}
	valid := map[string]bool{}
	for _, doc := range all {
		for _, c := range doc.Chunks {
			valid[c.ID] = true
		}
	}
	if idx.ChunkHashes == nil {
		idx.ChunkHashes = map[string]string{}
	}
	removed := 0
	for id := range idx.Vectors {
		if !valid[id] {
			delete(idx.Vectors, id)
			delete(idx.ChunkHashes, id)
			removed++
		}
	}
	for id := range idx.ChunkHashes {
		if !valid[id] {
			delete(idx.ChunkHashes, id)
		}
	}
	if removed > 0 {
		_ = s.writeVectorIndexLocked(idx)
	}
	return removed
}

func (s *knowledgeStore) vectorMetaLocked(res knowledgeVectorSyncResult) map[string]any {
	meta := knowledgeHybridMeta()
	meta["semantic_indexed_chunks"] = res.Indexed
	meta["semantic_total_chunks"] = res.TotalChunks
	if res.Active {
		meta["semantic_mode"] = knowledgeSemanticModeEmbedding
		meta["semantic_vector"] = knowledgeSemanticVectorEmbed
		meta["semantic_vector_enabled"] = true
		meta["semantic_model"] = res.Model
		meta["semantic_endpoint"] = res.Endpoint
		meta["semantic_dim"] = res.Dim
		if res.Endpoint == onnxEmbeddingEndpoint {
			meta["semantic_note"] = "本地真向量模式：内置 BGE ONNX 神经嵌入（纯 Go 运行时真推理）计算向量并单位化落盘到 knowledge-vectors.json，与 BM25/TF-IDF 结果混合检索；模型=" + res.Model + "；模型不可用时自动回退本地 TF-IDF+同义扩展混合检索"
		} else {
			meta["semantic_note"] = "本地真向量模式：通过本机 llama.cpp/OpenAI 兼容 embedding 接口计算向量并单位化落盘到 knowledge-vectors.json，与 BM25/TF-IDF 结果混合检索；模型=" + res.Model + "；服务不可用时自动回退本地 TF-IDF+同义扩展混合检索"
		}
		if res.Err != "" {
			meta["semantic_error"] = res.Err
		}
		return meta
	}
	note := knowledgeSemanticNote
	if res.Err != "" {
		note += "；当前未启用本地真向量（" + res.Err + "），已回退第四批本地 TF-IDF+同义扩展混合检索"
		meta["semantic_error"] = res.Err
	} else {
		note += "；当前未检测到可用的本地 embedding 模型，已回退第四批本地 TF-IDF+同义扩展混合检索"
	}
	meta["semantic_note"] = note
	return meta
}

func knowledgeEmbeddingSnippetTerms(query string) []string {
	seen := map[string]bool{}
	var terms []string
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	for _, t := range knowledgeTokenize(query) {
		add(t)
	}
	for _, t := range knowledgeSemanticBaseTokens(query) {
		add(t)
	}
	for t := range knowledgeSemanticExpand(query) {
		add(t)
	}
	sort.Slice(terms, func(i, j int) bool {
		if len([]rune(terms[i])) != len([]rune(terms[j])) {
			return len([]rune(terms[i])) > len([]rune(terms[j]))
		}
		return terms[i] < terms[j]
	})
	return terms
}

// knowledgeSearchWithEmbeddingLocked 执行混合检索：若本地 embedding 可用则使用
// 落盘真向量余弦 + 关键词/TF-IDF 融合；不可用/请求失败则回退第四批 TF-IDF。
func (s *knowledgeStore) knowledgeSearchWithEmbeddingLocked(all []knowledgeDoc, query string, limit int) ([]knowledgeHit, map[string]any) {
	if limit <= 0 {
		return []knowledgeHit{}, s.vectorMetaLocked(s.syncVectorsLocked(all))
	}
	baseHits := knowledgeSearch(all, query, 100000)
	syncRes := s.syncVectorsLocked(all)
	if !syncRes.Active {
		if len(baseHits) > limit {
			baseHits = baseHits[:limit]
		}
		return baseHits, s.vectorMetaLocked(syncRes)
	}
	endpoint, model, client, dim, ready, reason := s.ensureEmbeddingLocked()
	if !ready || dim != syncRes.Dim {
		syncRes.Active = false
		syncRes.Err = reason
		if syncRes.Err == "" {
			syncRes.Err = "embedding 维度变化"
		}
		if len(baseHits) > limit {
			baseHits = baseHits[:limit]
		}
		return baseHits, s.vectorMetaLocked(syncRes)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	qVecs, e := s.embedCallWithClient(ctx, client, endpoint, model, []string{query})
	cancel()
	if e != nil || len(qVecs) != 1 || len(qVecs[0]) != dim {
		if e == nil {
			e = errors.New("查询 embedding 维度不匹配或返回为空")
		}
		s.markEmbeddingFailedLocked(e.Error())
		syncRes.Active = false
		syncRes.Err = connectorTruncate(e.Error(), 240)
		if len(baseHits) > limit {
			baseHits = baseHits[:limit]
		}
		return baseHits, s.vectorMetaLocked(syncRes)
	}
	qVec := qVecs[0]
	idx, e := s.readVectorIndexLocked()
	if e != nil {
		syncRes.Active = false
		syncRes.Err = e.Error()
		if len(baseHits) > limit {
			baseHits = baseHits[:limit]
		}
		return baseHits, s.vectorMetaLocked(syncRes)
	}
	baseByID := make(map[string]knowledgeHit, len(baseHits))
	for _, h := range baseHits {
		baseByID[h.ChunkID] = h
	}
	terms := knowledgeEmbeddingSnippetTerms(query)
	hits := make([]knowledgeHit, 0, len(baseHits)+4)
	seen := map[string]bool{}
	for _, doc := range all {
		if doc.Status != "ready" {
			continue
		}
		for _, chunk := range doc.Chunks {
			vec, ok := idx.Vectors[chunk.ID]
			if !ok || len(vec) != dim {
				continue
			}
			cos := knowledgeVectorCosine(qVec, vec)
			b, hasBase := baseByID[chunk.ID]
			if !hasBase && cos < knowledgeVectorSemanticMin {
				continue
			}
			h := knowledgeHit{
				DocID: doc.ID, DocName: doc.Name, ChunkID: chunk.ID,
				ChunkIndex: chunk.Index, Page: chunk.Page,
				SourceRef: chunk.SourceRef, Paragraph: chunk.Paragraph, Sheet: chunk.Sheet, Slide: chunk.Slide,
				OffsetStart: chunk.OffsetStart, OffsetEnd: chunk.OffsetEnd,
				Source: "knowledge",
			}
			if hasBase {
				h.Score = b.Score
				h.SemanticScore = b.SemanticScore
				h.Match = b.Match
				h.Snippet = b.Snippet
				h.MatchKind, h.MatchField, h.rankTier = b.MatchKind, b.MatchField, b.rankTier
				h.EmbeddingScore = math.Round(cos*1000) / 1000
				if cos >= knowledgeVectorSemanticMin {
					h.Match = "hybrid"
					h.Score = math.Round((0.45*b.Score+0.55*cos)*1000) / 1000
					if h.SemanticScore < h.EmbeddingScore {
						h.SemanticScore = h.EmbeddingScore
					}
				}
			} else {
				score := math.Round(0.55*cos*1000) / 1000
				if score <= 0 {
					continue
				}
				h.Score = score
				h.SemanticScore = math.Round(cos*1000) / 1000
				h.EmbeddingScore = math.Round(cos*1000) / 1000
				h.Match = "semantic"
				h.Snippet = knowledgeSnippet(chunk.Text, terms)
			}
			hits = append(hits, h)
			seen[chunk.ID] = true
		}
	}
	for _, b := range baseHits {
		if !seen[b.ChunkID] {
			hits = append(hits, b)
			seen[b.ChunkID] = true
		}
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
	return hits, s.vectorMetaLocked(syncRes)
}
