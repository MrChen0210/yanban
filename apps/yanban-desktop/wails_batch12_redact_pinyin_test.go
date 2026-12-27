package main

import (
	"strings"
	"testing"
)

func TestBatch12RedactionDeformationAndPinyinCoverage(t *testing.T) {
	res := evalRedactionCorpus()
	t.Logf("redact eval: total=%d sensitive=%d hit=%d miss=%d normal=%d safe=%d fp=%d roundtrip=%d",
		res.Total, res.SensitiveTotal, res.SensitiveHit, res.SensitiveMiss,
		res.NormalTotal, res.NormalSafe, res.NormalFalsePositive, res.RoundtripConsistency)
	if res.SensitiveMiss != 0 || res.NormalFalsePositive != 0 {
		t.Fatalf("redact eval regression: miss=%v fp=%v", res.Misses, res.FalsePositives)
	}
	if res.SensitiveTotal < 32 || res.NormalTotal < 16 || res.RoundtripConsistency != res.SensitiveTotal {
		t.Fatalf("batch12 corpus not expanded as expected: %+v", res)
	}
	// 繁体大写数字逐位、逗号/顿号分隔手机号、空格/中间点分隔姓名：必须脱敏且可精确还原。
	sensitive := []struct{ name, input string }{
		{"phone_traditional_upper", "手机：壹叁捌零零壹叁捌零零零"},
		{"bankcard_traditional_upper", "银行卡：陆贰贰贰零贰壹贰叁肆伍陆柒捌玖零壹贰捌"},
		{"phone_comma_traditional_split", "电话：138，0013，8000"},
		{"phone_dunhao_traditional_split", "手机：138、0013、8000"},
		{"name_spaced_split", "姓名：张 三，请核对"},
		{"name_middot_split", "我叫李·四，请多关照"},
	}
	for _, c := range sensitive {
		masked, mapping, err := Redact(c.input)
		if err != nil || masked == c.input || Restore(masked, mapping) != c.input || !strings.Contains(masked, "[") {
			t.Fatalf("%s redact wrong: masked=%q mapping=%v err=%v", c.name, masked, mapping, err)
		}
	}
	// 误报控制：金额大写数值语义、短分隔数字、无姓名上下文的空格文本不得被脱敏。
	for _, c := range []struct{ name, input string }{
		{"normal_financial_chinese_capital", "合同金额：壹佰贰拾叁元整，已核对。"},
		{"normal_short_split_numbers", "数量：12、34、56，不用拼接。"},
		{"normal_name_spaced_no_context", "名单里记录张 三未确认，暂不处理。"},
	} {
		masked, mapping, err := Redact(c.input)
		if err != nil || masked != c.input || len(mapping) != 0 {
			t.Fatalf("%s false positive: masked=%q mapping=%v err=%v", c.name, masked, mapping, err)
		}
	}
	// 边界如实写明：拼音/谐音、任意偏旁拆字、跨非数字行拆断不做规则。
	boundaries := strings.Join(res.Boundaries, "\n")
	for _, want := range []string{"拼音/谐音", "拆字", "跨非数字行", "繁体大写"} {
		if !strings.Contains(boundaries, want) {
			t.Fatalf("redact eval boundaries missing %q: %s", want, boundaries)
		}
	}

	// 拼音覆盖扩充：kGradeLevel 1-6（2632）之外扩到 GB2312 6763 字，并新增 gb2312_* 统计字段。
	cov := pinyinCoverage()
	t.Logf("pinyin coverage: unique_hanzi=%d syllables=%d multi=%d benchmark=%d covered=%d percent=%.2f gb2312_size=%d gb2312_covered=%d gb2312_missing=%d gb2312_percent=%.2f",
		cov.UniqueHanzi, cov.SyllableCount, cov.MultiReadingHanzi,
		cov.CommonReferenceSize, cov.CommonCovered, cov.CommonCoveragePercent,
		cov.GB2312Size, cov.GB2312Covered, cov.GB2312MissingCount, cov.GB2312CoveragePercent)
	if cov.CommonReferenceSize != 2632 || cov.CommonCovered != 2632 || cov.CommonMissingCount != 0 {
		t.Fatalf("grade benchmark regression: %+v", cov)
	}
	if cov.GB2312Size != 6763 || cov.GB2312Covered != 6763 || cov.GB2312MissingCount != 0 || cov.GB2312CoveragePercent < 99.99 {
		t.Fatalf("gb2312 coverage incomplete: %+v", cov)
	}
	if cov.UniqueHanzi <= 3262 || cov.MultiReadingHanzi <= 884 {
		t.Fatalf("unique/multi not improved from batch11 (3262/884): %+v", cov)
	}
	for _, want := range []string{"GB2312", "Unihan", "Unicode License v3"} {
		if !strings.Contains(cov.DataSource+" "+cov.License+" "+cov.SelectionCriteria, want) {
			t.Fatalf("coverage metadata missing %q: %+v", want, cov)
		}
	}
	if cov.Boundary == "" || cov.IsNER || len(cov.GB2312MissingSample) != 0 {
		t.Fatalf("coverage boundary/missing fields wrong: %+v", cov)
	}
	// 搜索回归：GB2312 新增字（淼、鑫）全拼与多音读音可命中；已有常用字回归保持。
	for _, tc := range []struct {
		query, text string
	}{
		{"miaomiao", "淼淼监测站"},
		{"xun", "鑫鑫材料"},
		{"xin", "鑫鑫材料"},
		{"shuiwen", "水文监测报告"},
		{"swjc", "水文监测报告"},
		{"水文 jiance", "水文监测报告"},
	} {
		if m := searchMatchSingle(newSearchQueryInfo(tc.query), "title", tc.text, 20); m.Kind != "pinyin" || m.Score <= 0 {
			t.Fatalf("pinyin search regression query=%q text=%q match=%+v", tc.query, tc.text, m)
		}
	}
	if opts := strings.Join(pinyinCharOptions('淼'), ","); !strings.Contains(opts, "miao") {
		t.Fatalf("GB2312-only char reading missing: %s", opts)
	}
}
