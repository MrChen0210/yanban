package main

import (
	"encoding/json"
	"testing"
)

func TestBatch10PinyinCoverageAndRedactCorpusEvaluation(t *testing.T) {
	// 1) 拼音覆盖率统计来自真实映射计算。
	st := pinyinCoverage()
	if st.UniqueHanzi < 800 || st.SyllableCount < 380 || st.MultiReadingHanzi < 25 {
		t.Fatalf("pinyin coverage stats unexpectedly low: %+v", st)
	}
	if st.CommonReferenceSize < 250 || st.CommonCovered != st.CommonReferenceSize-st.CommonMissingCount ||
		st.CommonCoveragePercent < 95 || st.CommonMissingCount > st.CommonReferenceSize/20 {
		t.Fatalf("common benchmark coverage too low: %+v", st)
	}
	if st.CommonReferenceName == "" || st.DataSource == "" || st.License == "" || st.Boundary == "" || st.IsNER {
		t.Fatalf("coverage metadata/boundary missing: %+v", st)
	}
	if len(st.MultiReadingSample) == 0 || len(st.CommonMissingSample) > 25 {
		t.Fatalf("coverage sample fields wrong: %+v", st)
	}
	// 高频字与已修正的错误映射（BATCH9 映射中 的/是/看/什 缺失，街/接 误归 jiao，张/章 误归 zha，篇 误归 pu）。
	for r, want := range map[rune]string{'的': "de", '是': "shi", '看': "kan", '什': "shen", '街': "jie", '接': "jie", '张': "zhang", '篇': "pian"} {
		reads := unifiedPinyinReadings[r]
		found := false
		for _, rd := range reads {
			if rd == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("pinyin mapping for %q wrong: got %v want %s", string(r), reads, want)
		}
	}
	if r := unifiedPinyinReadings['街']; len(r) != 1 {
		t.Fatalf("街 must not map to extra syllable (was erroneously jiao): %v", r)
	}
	if r := unifiedPinyinReadings['张']; len(r) != 1 {
		t.Fatalf("张 must not map to extra syllable (was erroneously zha): %v", r)
	}
	if r := unifiedPinyinReadings['谁']; len(r) != 2 || r[0] != "shei" || r[1] != "shui" {
		t.Fatalf("谁 multi-reading shui/shei missing: %v", r)
	}

	eco, _, _, _, _, _ := newTestEcosystem(t)
	foundActions := map[string]bool{}
	for _, row := range eco.actions() {
		if name, _ := row["name"].(string); name != "" {
			foundActions[name] = true
		}
	}
	for _, want := range []string{"pinyin_coverage", "redact_eval"} {
		if !foundActions[want] {
			t.Fatalf("list_actions missing %s", want)
		}
	}
	covResp := mustEcoAction(t, eco, "pinyin_coverage", `{}`)
	covJSON, _ := json.Marshal(covResp)
	var covWrap struct {
		OK    bool                `json:"ok"`
		Stats pinyinCoverageStats `json:"pinyin_coverage_stats"`
	}
	if json.Unmarshal(covJSON, &covWrap) != nil || !covWrap.OK || covWrap.Stats.UniqueHanzi != st.UniqueHanzi ||
		covWrap.Stats.CommonReferenceSize != st.CommonReferenceSize || covWrap.Stats.CommonCovered != st.CommonCovered {
		t.Fatalf("pinyin_coverage action response wrong: %s", covJSON)
	}
	searchResp := mustEcoAction(t, eco, "search_unified", `{"query":"   "}`)
	if searchResp["query_state"] != "empty" {
		t.Fatalf("empty query state changed: %+v", searchResp)
	}
	searchJSON, _ := json.Marshal(searchResp)
	var searchWrap struct {
		Stats *pinyinCoverageStats `json:"pinyin_coverage_stats"`
	}
	if json.Unmarshal(searchJSON, &searchWrap) != nil || searchWrap.Stats == nil || searchWrap.Stats.UniqueHanzi != st.UniqueHanzi {
		t.Fatalf("search_unified missing pinyin_coverage_stats: %s", searchJSON)
	}

	// 2) 脱敏语料评测：敏感必脱敏、正常不误伤、还原一一对应，结果不回传原文。
	eval := evalRedactionCorpus()
	if eval.SensitiveTotal < 15 || eval.NormalTotal < 8 || eval.Total != eval.SensitiveTotal+eval.NormalTotal {
		t.Fatalf("corpus sizes wrong: %+v", eval)
	}
	if eval.SensitiveMiss != 0 || len(eval.Misses) != 0 {
		t.Fatalf("sensitive corpus misses: %+v misses=%v", eval, eval.Misses)
	}
	if eval.NormalFalsePositive != 0 || len(eval.FalsePositives) != 0 {
		t.Fatalf("normal corpus false positives: %+v false_positives=%v", eval, eval.FalsePositives)
	}
	if eval.SensitiveHit != eval.SensitiveTotal || eval.NormalSafe != eval.NormalTotal || eval.RoundtripConsistency != eval.SensitiveTotal {
		t.Fatalf("corpus hit/roundtrip stats wrong: %+v", eval)
	}
	if eval.IsNER || eval.Method == "" || len(eval.Boundaries) < 3 {
		t.Fatalf("corpus boundary metadata missing: %+v", eval)
	}
	for _, label := range []string{"手机号", "邮箱", "身份证", "银行卡", "密钥", "护照", "通行证", "地址", "姓名"} {
		cat, ok := eval.Categories[label]
		if !ok || cat.SensitiveTotal == 0 || cat.SensitiveHit != cat.SensitiveTotal {
			t.Fatalf("category %s not covered/hit: %+v", label, cat)
		}
	}
	redactResp := mustEcoAction(t, eco, "redact_eval", `{}`)
	raw, _ := json.Marshal(redactResp)
	if redactResp["ok"] != true || !json.Valid(raw) {
		t.Fatalf("redact_eval action response invalid: %s", raw)
	}
	var evWrap struct {
		Evaluation redactEvalResult `json:"evaluation"`
	}
	if json.Unmarshal(raw, &evWrap) != nil || evWrap.Evaluation.SensitiveTotal != eval.SensitiveTotal ||
		evWrap.Evaluation.SensitiveMiss != 0 || evWrap.Evaluation.NormalFalsePositive != 0 {
		t.Fatalf("redact_eval action result wrong: %s", raw)
	}
	// 回应中不得回传样本原文。
	for _, forbidden := range []string{"13800138000", "110101199001011234", "zhangsan@example.com"} {
		if string(raw) != "" && jsonContainsString(raw, forbidden) {
			t.Fatalf("redact_eval response leaked raw corpus sample %s", forbidden)
		}
	}
}

func jsonContainsString(data []byte, needle string) bool {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return false
	}
	var walk func(any) bool
	walk = func(x any) bool {
		switch t := x.(type) {
		case string:
			return t == needle || len(t) >= len(needle) && (len(needle) > 0 && containsSubstr(t, needle))
		case []any:
			for _, e := range t {
				if walk(e) {
					return true
				}
			}
		case map[string]any:
			for _, e := range t {
				if walk(e) {
					return true
				}
			}
		}
		return false
	}
	return walk(v)
}

func containsSubstr(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
