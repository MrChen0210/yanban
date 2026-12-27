package main

import (
	"strings"
	"testing"
)

func TestBatch11RedactionDeformationCorpusAndPinyinCoverage(t *testing.T) {
	// 1) 脱敏语料评测：BATCH11 新增零宽字符/中文数字/全角数字/换行拆断四类，每类 >=2 敏感样本 + 正常防误报样本。
	ev := evalRedactionCorpus()
	t.Logf("redaction corpus: total=%d sensitive=%d hit=%d miss=%d normal=%d safe=%d fp=%d roundtrip=%d",
		ev.Total, ev.SensitiveTotal, ev.SensitiveHit, ev.SensitiveMiss, ev.NormalTotal, ev.NormalSafe, ev.NormalFalsePositive, ev.RoundtripConsistency)
	if ev.SensitiveMiss != 0 || len(ev.Misses) != 0 {
		t.Fatalf("redaction sensitive corpus misses: %+v", ev)
	}
	if ev.NormalFalsePositive != 0 || len(ev.FalsePositives) != 0 {
		t.Fatalf("redaction normal false positives: %+v", ev)
	}
	if ev.SensitiveTotal < 25 || ev.NormalTotal < 13 || ev.RoundtripConsistency != ev.SensitiveHit {
		t.Fatalf("redaction corpus stats unexpected: %+v", ev)
	}
	if !strings.Contains(strings.Join(ev.Boundaries, "；"), "规则型") || ev.IsNER {
		t.Fatalf("redaction boundary/IsNER not declared honestly: %+v", ev)
	}
	// 新增四类每类具体敏感样本逐一检查占位符标签与还原一致性。
	byName := map[string]redactEvalCase{}
	for _, c := range redactEvalSensitiveCases() {
		byName[c.Name] = c
	}
	for _, name := range []string{
		"phone_zero_width", "bankcard_zero_width",
		"phone_chinese_numerals", "bankcard_chinese_numerals",
		"phone_fullwidth_digits", "idcard_fullwidth_digits",
		"phone_newline_groups", "bankcard_newline_groups",
	} {
		c, ok := byName[name]
		if !ok {
			t.Fatalf("missing sensitive case %s", name)
		}
		masked, mapping, err := Redact(c.Input)
		if err != nil {
			t.Fatalf("%s redact error: %v", name, err)
		}
		hasLabel := false
		for p := range mapping {
			if strings.HasPrefix(p, "["+c.Label+"_") {
				hasLabel = true
			}
		}
		if !hasLabel || masked == c.Input || Restore(masked, mapping) != c.Input || !strings.Contains(masked, "[") {
			t.Fatalf("%s deformation redact wrong: masked=%q mapping=%v", name, masked, mapping)
		}
	}
	// 正常样本：普通中文数字/全角数字/订单换行/零宽文本不得误遮。
	for _, c := range []struct{ name, input string }{
		{"normal_zero_width_text", "第一行\u200b第二行，无敏感数字。"},
		{"normal_chinese_numerals", "今天买了两三斤苹果，十二点左右出发。"},
		{"normal_fullwidth_numbers", "数量：１２３４５ 个，金额：３８ 元。"},
		{"normal_name_without_context", "张三丰今天来办公室开会。"},
	} {
		masked, mapping, err := Redact(c.input)
		if err != nil || masked != c.input || len(mapping) != 0 {
			t.Fatalf("%s should not be redacted: masked=%q mapping=%v err=%v", c.name, masked, mapping, err)
		}
	}
	// 中文数字归一化不能破坏姓名规则：“张三丰”仍须在“姓名：”上下文下脱敏并精确还原。
	if masked, mapping, err := Redact("姓名：张三丰，请核对"); err != nil || masked != "姓名：[姓名_1]，请核对" || Restore(masked, mapping) != "姓名：张三丰，请核对" {
		t.Fatalf("name context redaction broken by deformation normalization: masked=%q mapping=%v err=%v", masked, mapping, err)
	}

	// 2) 拼音覆盖扩充：基准表 >=1000 字（Unihan kGradeLevel 1-6 = 2632），unique_hanzi 明显提升、多音字补充。
	cov := pinyinCoverage()
	t.Logf("pinyin coverage: unique_hanzi=%d syllables=%d multi=%d benchmark=%d covered=%d percent=%.2f source=%s",
		cov.UniqueHanzi, cov.SyllableCount, cov.MultiReadingHanzi, cov.CommonReferenceSize, cov.CommonCovered, cov.CommonCoveragePercent, cov.DataSource)
	if cov.CommonReferenceSize < 1000 {
		t.Fatalf("benchmark table too small: %d", cov.CommonReferenceSize)
	}
	if cov.UniqueHanzi <= 1516 {
		t.Fatalf("unique_hanzi not improved from batch10 1516: %d", cov.UniqueHanzi)
	}
	if cov.CommonCovered != cov.CommonReferenceSize || cov.CommonMissingCount != 0 || cov.CommonCoveragePercent < 99 {
		t.Fatalf("benchmark coverage incomplete: %+v", cov)
	}
	if cov.MultiReadingHanzi <= 30 {
		t.Fatalf("multi-reading readings not expanded: %d", cov.MultiReadingHanzi)
	}
	for _, want := range []string{"Unihan", "Unicode License v3"} {
		if !strings.Contains(cov.DataSource, want) && !strings.Contains(cov.License, want) {
			t.Fatalf("coverage stats missing license/source %q: %+v", want, cov)
		}
	}
	if cov.SelectionCriteria == "" || cov.Boundary == "" || cov.IsNER {
		t.Fatalf("coverage metadata incomplete: %+v", cov)
	}
	// 多音字常见项：重(zhong/chong)、行(xing/hang)、长(chang/zhang) 及 Unihan 新增项 丁(ding/zheng)。
	for _, tc := range []struct {
		r    rune
		want []string
	}{
		{'重', []string{"zhong", "chong"}},
		{'行', []string{"xing", "hang"}},
		{'长', []string{"chang", "zhang"}},
		{'丁', []string{"ding", "zheng"}},
	} {
		opts := strings.Join(pinyinCharOptions(tc.r), ",")
		for _, w := range tc.want {
			if !strings.Contains(opts, w) {
				t.Fatalf("pinyin reading for %q missing %q: %s", string(tc.r), w, opts)
			}
		}
	}
	// 全拼 / 首字母 / 混合 / 多音搜索回归。
	if m := searchMatchSingle(newSearchQueryInfo("shuiwen"), "title", "水文监测报告", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("full pinyin query miss: %+v", m)
	}
	if m := searchMatchSingle(newSearchQueryInfo("swjc"), "title", "水文监测报告", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("initials pinyin query miss: %+v", m)
	}
	if m := searchMatchSingle(newSearchQueryInfo("水文 jiance"), "title", "水文监测报告", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("mixed query miss: %+v", m)
	}
	if m := searchMatchSingle(newSearchQueryInfo("chong"), "title", "重庆项目", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("multi-reading chong query miss: %+v", m)
	}
	if m := searchMatchSingle(newSearchQueryInfo("zheng"), "title", "丁项目", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("unihan multi-reading zheng query miss: %+v", m)
	}
	if m := searchMatchSingle(newSearchQueryInfo("zzzznotfound"), "title", "水文监测报告", 20); m.Score != 0 {
		t.Fatalf("unmatched query should miss: %+v", m)
	}
	// 扩展字全拼：Unihan 基准字“丙”(bing) 原本不在人工表，可被命中。
	if m := searchMatchSingle(newSearchQueryInfo("bing"), "title", "丙项目", 20); m.Kind != "pinyin" || m.Score <= 0 {
		t.Fatalf("unihan-added char full pinyin query miss: %+v", m)
	}
}
