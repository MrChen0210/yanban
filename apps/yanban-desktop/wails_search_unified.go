package main

// BATCH9: 统一全文 + 拼音搜索入口（产物/专家/技能/知识库）。
// 排序：精确 > 前缀 > 包含 > 拼音；来源标注 source=artifacts|experts|skills|knowledge；
// 空查询明确返回 query_state=empty（不执行模糊匹配），超长查询（>128 字）明确报 query_too_long。

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

type unifiedSearchItem struct {
	Source     string `json:"source"`
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	MatchKind  string `json:"match_kind"`
	MatchField string `json:"match_field,omitempty"`
	Score      int    `json:"score"`
	Data       any    `json:"data,omitempty"`
}

func searchSkillRowMatch(q searchQueryInfo, row map[string]any) searchMatch {
	strSlice := func(v any) string {
		switch xs := v.(type) {
		case []string:
			return strings.Join(xs, "\n")
		case []any:
			parts := make([]string, 0, len(xs))
			for _, x := range xs {
				parts = append(parts, fmt.Sprint(x))
			}
			return strings.Join(parts, "\n")
		default:
			return ""
		}
	}
	return q.Match(
		searchField{Name: "name", Text: fmt.Sprint(row["name"]), Weight: 20},
		searchField{Name: "id", Text: fmt.Sprint(row["id"]), Weight: 5},
		searchField{Name: "description", Text: fmt.Sprint(row["description"]), Weight: 0},
		searchField{Name: "source", Text: fmt.Sprint(row["source"]), Weight: 0},
		searchField{Name: "source_location", Text: fmt.Sprint(row["source_location"]), Weight: 0},
		searchField{Name: "files", Text: strSlice(row["files"]), Weight: 0},
		searchField{Name: "scripts", Text: strSlice(row["scripts"]), Weight: 0},
	)
}

func (s *ecosystemService) actionSearchUnified(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query   string   `json:"query"`
		Limit   int      `json:"limit"`
		Sources []string `json:"sources"`
	}
	if len(strings.TrimSpace(string(raw))) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	qInfo := newSearchQueryInfo(in.Query)
	base := map[string]any{
		"ok": true, "query": qInfo.Raw, "limit": in.Limit,
		"ranking":               "exact>prefix>contains>pinyin",
		"pinyin_coverage":       "builtin-common-hanzi-full+initials-multi-reading (非全量拼音引擎；生僻字/未收录字不伪造全拼)",
		"pinyin_coverage_stats": pinyinCoverage(),
	}
	if qInfo.TooLong {
		return nil, true, errWith("query_too_long", "搜索词过长（最多 128 个字）")
	}
	if qInfo.Empty {
		base["query_state"] = "empty"
		base["count"] = 0
		base["results"] = []unifiedSearchItem{}
		base["hint"] = "搜索词为空，请输入关键词后再搜索"
		return base, true, nil
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	wanted := map[string]bool{}
	for _, src := range in.Sources {
		src = strings.ToLower(strings.TrimSpace(src))
		if src != "" {
			wanted[src] = true
		}
	}
	allow := func(src string) bool { return len(wanted) == 0 || wanted[src] }

	results := []unifiedSearchItem{}
	bySource := map[string]int{}

	// 1) 产物
	if allow("artifacts") {
		ast := s.artifacts
		if ast == nil {
			ast = &artifactStore{path: filepath.Join(filepath.Dir(s.path), "artifacts.json")}
		}
		ast.mu.Lock()
		all, e := ast.read()
		ast.mu.Unlock()
		if e != nil {
			return nil, true, errors.New("artifact storage unavailable")
		}
		for _, a := range all {
			if a.DeletedAt > 0 {
				continue
			}
			m := artifactMatchInfo(a, qInfo)
			if m.Score == 0 {
				continue
			}
			pub := artifactPublic(a)
			pub.MatchKind, pub.MatchField, pub.SearchSource = m.Kind, m.Field, "artifacts"
			results = append(results, unifiedSearchItem{
				Source: "artifacts", Kind: "artifact", ID: a.ID, Title: a.Title, Subtitle: a.Kind,
				MatchKind: m.Kind, MatchField: m.Field, Score: m.Score, Data: pub,
			})
			bySource["artifacts"]++
		}
	}

	// 2) 专家 + 专家团
	if allow("experts") && s.experts != nil {
		_, views, teams, e := s.expertState()
		if e != nil {
			return nil, true, e
		}
		for _, v := range views {
			m := expertSearchMatch(qInfo, v.Name, v.Department, v.Description, v.ID, v.Deliverables)
			if m.Score == 0 {
				continue
			}
			cp := v
			cp.MatchKind, cp.MatchField, cp.SearchSource = m.Kind, m.Field, "experts"
			results = append(results, unifiedSearchItem{
				Source: "experts", Kind: "expert", ID: v.ID, Title: v.Name, Subtitle: v.Department,
				MatchKind: m.Kind, MatchField: m.Field, Score: m.Score, Data: cp,
			})
			bySource["experts"]++
		}
		// 专家团匹配（成员名/描述/团名）
		expertStateLocked := func() expertState { st, _, _, _ := s.expertState(); return st }
		st := expertStateLocked()
		for _, t := range teams {
			var desc strings.Builder
			desc.WriteString(t.Description)
			for _, mem := range t.Members {
				desc.WriteString("\n" + mem.Role)
				if def, ok := expertInState(st, mem.ExpertID); ok {
					desc.WriteString("\n" + def.Name)
				}
			}
			m := qInfo.Match(
				searchField{Name: "name", Text: t.Name, Weight: 20},
				searchField{Name: "id", Text: t.ID, Weight: 5},
				searchField{Name: "description", Text: desc.String(), Weight: 0},
			)
			if m.Score == 0 {
				continue
			}
			cp := t
			cp.MatchKind, cp.MatchField, cp.SearchSource = m.Kind, m.Field, "experts"
			results = append(results, unifiedSearchItem{
				Source: "experts", Kind: "expert_team", ID: t.ID, Title: t.Name, Subtitle: t.Description,
				MatchKind: m.Kind, MatchField: m.Field, Score: m.Score, Data: cp,
			})
			bySource["experts"]++
		}
	}

	// 3) 技能
	if allow("skills") && s.skills != nil {
		s.mu.Lock()
		st, e := s.loadStateLocked()
		s.mu.Unlock()
		if e != nil {
			return nil, true, e
		}
		rows, e := s.installedSkillRows(st)
		if e != nil {
			return nil, true, e
		}
		for _, row := range rows {
			m := searchSkillRowMatch(qInfo, row)
			if m.Score == 0 {
				continue
			}
			cp := map[string]any{}
			for k, v := range row {
				cp[k] = v
			}
			cp["match_kind"], cp["match_field"], cp["search_source"], cp["match_score"] = m.Kind, m.Field, "skills", m.Score
			results = append(results, unifiedSearchItem{
				Source: "skills", Kind: "skill", ID: fmt.Sprint(row["id"]), Title: fmt.Sprint(row["name"]),
				Subtitle: fmt.Sprint(row["description"]), MatchKind: m.Kind, MatchField: m.Field, Score: m.Score, Data: cp,
			})
			bySource["skills"]++
		}
	}

	// 4) 知识库
	if allow("knowledge") && s.knowledge != nil {
		hits, _, e := s.knowledge.searchLibraryWithMeta(qInfo.Raw, limit)
		if e != nil {
			return nil, true, e
		}
		for _, h := range hits {
			results = append(results, unifiedSearchItem{
				Source: "knowledge", Kind: "knowledge_hit", ID: h.ChunkID, Title: h.DocName, Subtitle: h.Snippet,
				MatchKind: h.MatchKind, MatchField: h.MatchField, Score: 100 + h.rankTier*100, Data: h,
			})
			bySource["knowledge"]++
		}
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if results[i].Source != results[j].Source {
			return results[i].Source < results[j].Source
		}
		if results[i].Title != results[j].Title {
			return results[i].Title < results[j].Title
		}
		return results[i].ID < results[j].ID
	})
	total := len(results)
	if len(results) > limit {
		results = results[:limit]
	}
	base["query_state"] = "ok"
	base["count"] = len(results)
	base["total"] = total
	base["results"] = results
	base["by_source"] = bySource
	return base, true, nil
}
