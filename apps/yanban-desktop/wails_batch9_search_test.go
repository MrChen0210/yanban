package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch9UnifiedSearchPinyinMixedRankingAndLimits(t *testing.T) {
	eco, _, _, _, skills, dir := newTestEcosystem(t)
	ast := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	eco.artifacts = ast
	mkArt := func(title, content string) {
		t.Helper()
		w := artifactCall(t, ast, mustJSONString(map[string]any{"action": "create", "title": title, "kind": "markdown", "content": content}))
		if w.Code != 200 {
			t.Fatalf("create artifact %s: %d %s", title, w.Code, w.Body)
		}
	}
	mkArt("地下", "纯标题精确")
	mkArt("地下水氟报告", "含氟地下水治理方案")
	mkArt("研究报告地下", "标题包含地下")
	mkArt("重庆银行长江音乐调查报告", "山城重庆银行长江音乐")
	mkArt("会计报告", "财务报销与会计")
	mkArt("厦门朝阳", "海边城市")

	searchArts := func(q string) []artifact {
		t.Helper()
		w := artifactCall(t, ast, mustJSONString(map[string]any{"action": "list", "query": q}))
		if w.Code != 200 {
			t.Fatalf("artifact search %q: %d %s", q, w.Code, w.Body)
		}
		var list []artifact
		_ = json.Unmarshal(w.Body.Bytes(), &list)
		return list
	}

	// 1) 排序：精确 > 前缀 > 包含，且结果带匹配来源。
	ranked := searchArts("地下")
	if len(ranked) != 3 || ranked[0].Title != "地下" || ranked[0].MatchKind != "exact" ||
		ranked[1].Title != "地下水氟报告" || ranked[1].MatchKind != "prefix" ||
		ranked[2].Title != "研究报告地下" || ranked[2].MatchKind != "contains" {
		t.Fatalf("artifact ranking wrong: %+v", ranked)
	}
	for _, a := range ranked {
		if a.SearchSource != "artifacts" || a.MatchField == "" {
			t.Fatalf("artifact match source/field missing: %+v", a)
		}
	}

	// 2) 全拼、首字母、大小写、空格、汉字+拼音混合。
	for _, q := range []string{"dixiashuifu", "dixia shui fu", "DXSFB", "地下水fu", "dixia水", "地下水 f"} {
		got := searchArts(q)
		if len(got) == 0 || got[0].Title != "地下水氟报告" || got[0].MatchKind != "pinyin" {
			t.Fatalf("pinyin/mixed query %q did not hit target: %+v", q, got)
		}
	}

	// 3) 多音字常见读音：重 chong/zhong、行 hang/xing、长 chang/zhang、乐 yue/le、调 diao/tiao、
	//    会 kuai/hui、朝 chao/zhao、厦 xia/sha。
	for _, q := range []string{"chongqing", "yinhang", "changjiang", "yinyue", "diaocha", "cqyhcj", "重庆diaocha"} {
		got := searchArts(q)
		found := false
		for _, a := range got {
			if a.Title == "重庆银行长江音乐调查报告" {
				found = true
				if a.MatchKind != "pinyin" {
					t.Fatalf("polyphone query %q match_kind=%s", q, a.MatchKind)
				}
			}
		}
		if !found {
			t.Fatalf("polyphone query %q did not hit 重庆银行长江音乐调查报告: %+v", q, got)
		}
	}
	for _, q := range []string{"kuaiji", "xiamen", "zhaoyang"} {
		if len(searchArts(q)) == 0 {
			t.Fatalf("polyphone query %q no hit", q)
		}
	}
	if got := searchArts("zzzz-no-such-title"); len(got) != 0 {
		t.Fatalf("no-result query returned hits: %+v", got)
	}
	// 超长查询明确 400 query_too_long。
	if w := artifactCall(t, ast, mustJSONString(map[string]any{"action": "list", "query": strings.Repeat("a", unifiedSearchMaxQueryRunes+1)})); w.Code != 400 || !strings.Contains(w.Body.String(), "query_too_long") {
		t.Fatalf("artifact long query not rejected: %d %s", w.Code, w.Body)
	}

	// 4) 专家搜索（query_experts）：多音字/全拼/首字母/排序/来源；超长报错。
	if _, e := ecoAction(t, eco, "save_expert", mustJSONString(map[string]any{"expert": map[string]any{
		"id": "chongqing-hydro", "name": "重庆水文专家", "department": "水文地质",
		"description": "擅长地下水氟治理与长江水质调查", "deliverables": []string{"调查报告"}, "persona": "你是水文专家。",
	}})); e != nil {
		t.Fatalf("save expert: %v", e)
	}
	queryExperts := func(q string) []expertView {
		t.Helper()
		res := mustEcoAction(t, eco, "query_experts", mustJSONString(map[string]any{"query": q}))
		raw, _ := json.Marshal(res)
		var out struct {
			Experts []expertView `json:"experts"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Experts
	}
	for _, q := range []string{"chongqing", "重庆水文专家", "shuiwen", "changjiang", "cqsw"} {
		got := queryExperts(q)
		found := false
		for _, v := range got {
			if v.ID == "chongqing-hydro" {
				found = true
				if v.SearchSource != "experts" || v.MatchKind == "" {
					t.Fatalf("expert query %q match fields missing: %+v", q, v)
				}
			}
		}
		if !found {
			t.Fatalf("expert query %q did not hit custom expert: %+v", q, got)
		}
	}
	exactExp := queryExperts("重庆水文专家")
	if len(exactExp) == 0 || exactExp[0].MatchKind != "exact" {
		t.Fatalf("expert exact rank wrong: %+v", exactExp)
	}
	if _, e := ecoAction(t, eco, "query_experts", mustJSONString(map[string]any{"query": strings.Repeat("x", unifiedSearchMaxQueryRunes+1)})); e == nil || !strings.Contains(e.Error(), "query_too_long") {
		t.Fatalf("expert long query not rejected: %v", e)
	}

	// 5) 技能搜索（skill_library）：全拼/混合/超长/来源。
	skillBody := "---\nname: chongqing-hydro-skill\ndescription: 重庆水文技能 除氟方案与水质分析\n---\n用于水质分析。\n"
	if _, e := skills.installSkillPackage(skillPackageInfo{Kind: "folder", Location: "fixture", Files: map[string][]byte{"SKILL.md": []byte(skillBody)}}); e != nil {
		t.Fatalf("install skill: %v", e)
	}
	for _, q := range []string{"chongqing", "shuizhi", "除氟", "重庆 shui"} {
		res := mustEcoAction(t, eco, "skill_library", mustJSONString(map[string]any{"query": q}))
		raw, _ := json.Marshal(res)
		var out struct {
			Skills []map[string]any `json:"skills"`
			Count  int              `json:"count"`
			State  string           `json:"query_state"`
		}
		_ = json.Unmarshal(raw, &out)
		if out.Count == 0 || len(out.Skills) == 0 || out.Skills[0]["match_kind"] == nil || out.Skills[0]["search_source"] != "skills" || out.State != "ok" {
			t.Fatalf("skill query %q wrong: %s", q, raw)
		}
	}
	if _, e := ecoAction(t, eco, "skill_library", mustJSONString(map[string]any{"query": strings.Repeat("y", unifiedSearchMaxQueryRunes+1)})); e == nil || !strings.Contains(e.Error(), "query_too_long") {
		t.Fatalf("skill long query not rejected: %v", e)
	}

	// 6) 知识库搜索（search_library_hits / list_library）：全拼/混合/多音字/来源/空与超长。
	if _, e := ecoAction(t, eco, "import_library_item", mustJSONString(map[string]any{"name": "地下水氟知识库.md", "text": "重庆银行长江音乐调查报告：地下水中氟含量超标需要除氟治理。"})); e != nil {
		t.Fatalf("import knowledge: %v", e)
	}
	if _, e := ecoAction(t, eco, "import_library_item", mustJSONString(map[string]any{"name": "无关文档.txt", "text": "普通会议安排。"})); e != nil {
		t.Fatalf("import knowledge2: %v", e)
	}
	for _, q := range []string{"dixiashuifu", "地下水 fu", "chongqing", "yinhang", "地下水氟知识库"} {
		res := mustEcoAction(t, eco, "search_library_hits", mustJSONString(map[string]any{"query": q}))
		raw, _ := json.Marshal(res)
		var out struct {
			Hits []knowledgeHit `json:"hits"`
		}
		_ = json.Unmarshal(raw, &out)
		if len(out.Hits) == 0 || out.Hits[0].DocName != "地下水氟知识库.md" || out.Hits[0].Source != "knowledge" || out.Hits[0].MatchKind == "" {
			t.Fatalf("knowledge query %q wrong: %s", q, raw)
		}
	}
	if _, e := ecoAction(t, eco, "search_library_hits", `{"query":""}`); e == nil || !strings.Contains(e.Error(), "query_empty") {
		t.Fatalf("knowledge empty query not explicit: %v", e)
	}
	if _, e := ecoAction(t, eco, "search_library_hits", mustJSONString(map[string]any{"query": strings.Repeat("z", unifiedSearchMaxQueryRunes+1)})); e == nil || !strings.Contains(e.Error(), "query_too_long") {
		t.Fatalf("knowledge long query not rejected: %v", e)
	}
	listLib := mustEcoAction(t, eco, "list_library", mustJSONString(map[string]any{"query": "dixiashui"}))
	if !strings.Contains(mustJSONString(listLib), "地下水氟知识库.md") {
		t.Fatalf("list_library pinyin query failed: %v", listLib)
	}

	// 7) 统一搜索 search_unified：四类来源都有标注；空查询/超长查询明确；无结果空数组。
	uni := mustEcoAction(t, eco, "search_unified", `{"query":"chongqing","limit":50}`)
	rawUni := mustJSONString(uni)
	for _, src := range []string{`"source":"artifacts"`, `"source":"experts"`, `"source":"skills"`, `"source":"knowledge"`} {
		if !strings.Contains(rawUni, src) {
			t.Fatalf("unified search missing source %s: %s", src, rawUni)
		}
	}
	if fmt.Sprint(uni["ranking"]) != "exact>prefix>contains>pinyin" || !strings.Contains(rawUni, `"match_kind":"pinyin"`) {
		t.Fatalf("unified search metadata/rank missing: %s", rawUni)
	}
	empty := mustEcoAction(t, eco, "search_unified", `{"query":"   "}`)
	if empty["query_state"] != "empty" || fmtInt9(empty["count"]) != 0 || empty["hint"] == nil {
		t.Fatalf("unified empty query contract wrong: %v", empty)
	}
	if _, e := ecoAction(t, eco, "search_unified", mustJSONString(map[string]any{"query": strings.Repeat("q", unifiedSearchMaxQueryRunes+1)})); e == nil || !strings.Contains(e.Error(), "query_too_long") {
		t.Fatalf("unified long query not rejected: %v", e)
	}
	none := mustEcoAction(t, eco, "search_unified", `{"query":"绝对不存在的关键词xyz"}`)
	if fmtInt9(none["count"]) != 0 || len(asAnySlice(none["results"])) != 0 || none["query_state"] != "ok" {
		t.Fatalf("unified no-result contract wrong: %v", none)
	}
}

func fmtInt9(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return -1
	}
}
