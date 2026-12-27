package main

// BATCH13: 搜索热路径有界缓存（只读共享数据，全部有上限）：
//   - knowledgeTokenize 缓存（分词结果复用，调用方只读）；
//   - 语义向量紧凑缓存：把语义扩展的 map[string]float64 转成全局词项 ID + tf 切片，
//     避免每块保存大 map 造成内存放大（10k 块原先约 160MB，紧凑后约 30-50MB）；
//   - searchQueryInfo 单字段匹配结果缓存（按查询 + 字段 + 文本哈希，重复查询免重算）。

import (
	"hash/fnv"
	"sort"
	"strconv"
	"sync"
)

type textSliceCache struct {
	mu      sync.Mutex
	entries map[string][]string
	bytes   int
	hits    int64
	misses  int64
}

var knowledgeTokenCache = &textSliceCache{entries: map[string][]string{}}

const (
	knowledgeTokenCacheMaxEntries = 24000
	knowledgeTokenCacheMaxBytes   = 48 << 20
)

func knowledgeTokenizeShared(s string) []string {
	c := knowledgeTokenCache
	c.mu.Lock()
	if v, ok := c.entries[s]; ok {
		c.hits++
		c.mu.Unlock()
		return v
	}
	c.misses++
	c.mu.Unlock()
	v := knowledgeTokenizeRaw(s)
	weight := len(s) + 32
	for _, t := range v {
		weight += len(t) + 16
	}
	c.mu.Lock()
	if _, exists := c.entries[s]; !exists {
		if len(c.entries) >= knowledgeTokenCacheMaxEntries || c.bytes+weight > knowledgeTokenCacheMaxBytes {
			c.entries = map[string][]string{}
			c.bytes = 0
		}
		c.entries[s] = v
		c.bytes += weight
	}
	c.mu.Unlock()
	return v
}

// 全局语义词项表（term -> 紧凑 ID）；词项字符串只存一份。
var knowledgeSemanticTerms = struct {
	mu   sync.RWMutex
	ids  map[string]uint32
	list []string
}{ids: map[string]uint32{}}

func knowledgeSemanticIntern(term string) uint32 {
	knowledgeSemanticTerms.mu.RLock()
	id, ok := knowledgeSemanticTerms.ids[term]
	knowledgeSemanticTerms.mu.RUnlock()
	if ok {
		return id
	}
	knowledgeSemanticTerms.mu.Lock()
	defer knowledgeSemanticTerms.mu.Unlock()
	if id, ok = knowledgeSemanticTerms.ids[term]; ok {
		return id
	}
	id = uint32(len(knowledgeSemanticTerms.list))
	knowledgeSemanticTerms.ids[term] = id
	knowledgeSemanticTerms.list = append(knowledgeSemanticTerms.list, term)
	return id
}

type semanticTermTF struct {
	ID uint32
	TF float64
}

type compactSemanticVec struct {
	terms  []semanticTermTF
	weight int
}

var knowledgeSemanticCompactCache = struct {
	mu      sync.Mutex
	entries map[string]compactSemanticVec
	bytes   int
	hits    int64
	misses  int64
}{entries: map[string]compactSemanticVec{}}

const (
	knowledgeSemanticCompactMaxEntries = 24000
	knowledgeSemanticCompactMaxBytes   = 128 << 20
)

func knowledgeSemanticCompactCached(text string) compactSemanticVec {
	c := &knowledgeSemanticCompactCache
	c.mu.Lock()
	if ent, ok := c.entries[text]; ok {
		c.hits++
		c.mu.Unlock()
		return ent
	}
	c.misses++
	c.mu.Unlock()
	raw := knowledgeSemanticExpand(text)
	terms := make([]semanticTermTF, 0, len(raw))
	for t, tf := range raw {
		terms = append(terms, semanticTermTF{ID: knowledgeSemanticIntern(t), TF: tf})
	}
	sort.Slice(terms, func(i, j int) bool { return terms[i].ID < terms[j].ID })
	vec := compactSemanticVec{terms: terms, weight: len(text) + 64 + len(terms)*24}
	c.mu.Lock()
	if _, exists := c.entries[text]; !exists {
		if len(c.entries) >= knowledgeSemanticCompactMaxEntries || c.bytes+vec.weight > knowledgeSemanticCompactMaxBytes {
			c.entries = map[string]compactSemanticVec{}
			c.bytes = 0
		}
		c.entries[text] = vec
		c.bytes += vec.weight
	}
	c.mu.Unlock()
	return vec
}

type searchMatchCacheEntry struct {
	match searchMatch
}

var searchFieldMatchCache = struct {
	mu      sync.Mutex
	entries map[string]searchMatchCacheEntry
	hits    int64
	misses  int64
}{entries: map[string]searchMatchCacheEntry{}}

const searchFieldMatchCacheMaxEntries = 60000

func searchTextHash(text string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return h.Sum64()
}

func searchFieldMatchCached(q searchQueryInfo, f searchField) searchMatch {
	if q.Empty || q.TooLong || q.Compact == "" {
		return searchMatch{}
	}
	key := q.Raw + "\x00" + f.Name + "\x00" + strconv.Itoa(f.Weight) + "\x00" +
		strconv.Itoa(len(f.Text)) + "\x00" + strconv.FormatUint(searchTextHash(f.Text), 16)
	c := &searchFieldMatchCache
	c.mu.Lock()
	if ent, ok := c.entries[key]; ok {
		c.hits++
		c.mu.Unlock()
		return ent.match
	}
	c.misses++
	c.mu.Unlock()
	m := q.Match(f)
	c.mu.Lock()
	if _, exists := c.entries[key]; !exists {
		if len(c.entries) >= searchFieldMatchCacheMaxEntries {
			c.entries = map[string]searchMatchCacheEntry{}
		}
		c.entries[key] = searchMatchCacheEntry{match: m}
	}
	c.mu.Unlock()
	return m
}

func searchBatch13CacheStats() map[string]any {
	knowledgeTokenCache.mu.Lock()
	tok := map[string]any{"entries": len(knowledgeTokenCache.entries), "bytes": knowledgeTokenCache.bytes, "hits": knowledgeTokenCache.hits, "misses": knowledgeTokenCache.misses}
	knowledgeTokenCache.mu.Unlock()
	knowledgeSemanticCompactCache.mu.Lock()
	sem := map[string]any{"entries": len(knowledgeSemanticCompactCache.entries), "bytes": knowledgeSemanticCompactCache.bytes, "hits": knowledgeSemanticCompactCache.hits, "misses": knowledgeSemanticCompactCache.misses}
	knowledgeSemanticCompactCache.mu.Unlock()
	searchFieldMatchCache.mu.Lock()
	match := map[string]any{"entries": len(searchFieldMatchCache.entries), "hits": searchFieldMatchCache.hits, "misses": searchFieldMatchCache.misses}
	searchFieldMatchCache.mu.Unlock()
	return map[string]any{"tokenize": tok, "semantic_compact": sem, "field_match": match}
}

func searchBatch13CacheReset() {
	knowledgeTokenCache.mu.Lock()
	knowledgeTokenCache.entries = map[string][]string{}
	knowledgeTokenCache.bytes = 0
	knowledgeTokenCache.hits, knowledgeTokenCache.misses = 0, 0
	knowledgeTokenCache.mu.Unlock()
	knowledgeSemanticCompactCache.mu.Lock()
	knowledgeSemanticCompactCache.entries = map[string]compactSemanticVec{}
	knowledgeSemanticCompactCache.bytes = 0
	knowledgeSemanticCompactCache.hits, knowledgeSemanticCompactCache.misses = 0, 0
	knowledgeSemanticCompactCache.mu.Unlock()
	searchFieldMatchCache.mu.Lock()
	searchFieldMatchCache.entries = map[string]searchMatchCacheEntry{}
	searchFieldMatchCache.hits, searchFieldMatchCache.misses = 0, 0
	searchFieldMatchCache.mu.Unlock()
}