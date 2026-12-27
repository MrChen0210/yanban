package main

// BATCH10: 拼音映射覆盖率统计（真实计算内置映射，不伪造全量字表）。
// BATCH11: 在既有项目自建常用字表基础上，合入 Unicode Unihan 18.0.0（Unicode License v3）
// kGradeLevel 1-6 的 2632 字基准表的 kMandarin/kHanyuPinyin 读音（每字最多 3 个无声调读音）。
// BATCH12: 在基准表之外扩充 GB2312 一二级汉字 6763 字（同一 Unihan 数据源，Unicode License v3），
// 并新增 gb2312_* 覆盖率统计字段；基准表来源、许可与选取口径见 wails_pinyin_unihan_data.go。
// 仍未覆盖全部汉字，不虚报全量覆盖率。

import (
	"sort"
	"strings"
)

// pinyinCommonBenchmarkRaw 为 BATCH10 保留的项目自建示例表；BATCH11 起覆盖率基准改用
// Unihan kGradeLevel 1-6 的 2632 字基准表（pinyinUnihanBenchmarkRaw），此常量仅留作历史对照。
const pinyinCommonBenchmarkRaw = "的一是了我不人在他有这个上们来到时大地为子中你说生国年着就那和要她出也得里后自以会家可下而过天去能对小多然于心学么之都好看起发当没成只如事把还用第样道想作种开美总从无情己面最女但现前些所同日手又行意动方期它头经长儿回位分爱老因很给名法间斯知世什两次使身者被高已亲其进此话常与活正感" +
	"水文地质环境监测治理污染氟砷地下水土空气生态能源资源财政财务审计预算收入支出成本利润资产负债权益现金流量报表项目管理系统用户权限配置日志网络服务器数据库接口测试部署发布版本更新缓存队列消息任务调度执行超时取消重试失败错误异常安全加密脱敏备份恢复搜索查询推荐训练推理向量索引文档表格幻灯图片音视频脚本专家技能连接器资料库知识图谱协作房间记忆同步学习计划健康运动饮食睡眠体重血压心率"

const (
	pinyinCoverageDataSource    = "项目内人工整理的常用字映射（wails_pinyin_search.go）+ Unicode Unihan 18.0.0（2026-07-31）kMandarin/kHanyuPinyin/kGradeLevel 数据（覆盖 kGradeLevel 1-6 2632 字与 GB2312 一二级 6763 字的并集 7755 字，wails_pinyin_unihan_data.go）；非全量汉字数据源"
	pinyinCoverageLicense       = "既有项目自研数据随研伴项目代码许可使用；Unihan 部分为 Unicode License v3（https://www.unicode.org/license.txt, Copyright © Unicode, Inc.）"
	pinyinCoverageBoundary      = "规则/字符映射型，不含声调与分词；Unihan 基准字表覆盖 kGradeLevel 1-6 的 2632 个常用字，扩充映射另覆盖 GB2312 一二级汉字 6763 字（每字最多 3 个常见读音，多音组合封顶 32 变体）；未收录汉字不伪造全拼，仅保留原有首字母兜底；基准覆盖率仅反映对应基准字表，不代表全量汉字覆盖率"
	pinyinCoverageSelectionNote = "基准表选取口径：Unihan_DictionaryLikeData.txt 中 kGradeLevel=1..6 且 Unihan_Readings.txt 有 kMandarin 的汉字（共 2632 字）；扩充覆盖：GB2312-80 一二级汉字 6763 字（Python gb2312 codec 枚举 rows 0xB0-0xF7 cols 0xA1-0xFE）与基准表的并集 7755 字，kMandarin 主读音 + kHanyuPinyin 至多 3 个去重无声调读音；既有人工表保留并合并"
)

type pinyinCoverageStats struct {
	UniqueHanzi           int      `json:"unique_hanzi"`
	SyllableCount         int      `json:"syllable_count"`
	MultiReadingHanzi     int      `json:"multi_reading_hanzi"`
	MultiReadingSample    []string `json:"multi_reading_sample,omitempty"`
	CommonReferenceName   string   `json:"common_reference_name"`
	CommonReferenceSize   int      `json:"common_reference_size"`
	CommonCovered         int      `json:"common_covered"`
	CommonMissingCount    int      `json:"common_missing_count"`
	CommonCoveragePercent float64  `json:"common_coverage_percent"`
	CommonMissingSample   []string `json:"common_missing_sample,omitempty"`
	GB2312ReferenceName   string   `json:"gb2312_reference_name"`
	GB2312Size            int      `json:"gb2312_size"`
	GB2312Covered         int      `json:"gb2312_covered"`
	GB2312MissingCount    int      `json:"gb2312_missing_count"`
	GB2312CoveragePercent float64  `json:"gb2312_coverage_percent"`
	GB2312MissingSample   []string `json:"gb2312_missing_sample,omitempty"`
	DataSource            string   `json:"data_source"`
	License               string   `json:"license"`
	SelectionCriteria     string   `json:"selection_criteria"`
	Boundary              string   `json:"boundary"`
	IsNER                 bool     `json:"is_ner"`
}

func pinyinBenchmarkRunes() []rune {
	seen := map[rune]bool{}
	out := []rune{}
	for _, r := range pinyinUnihanBenchmarkRaw {
		if r < 0x4e00 || r > 0x9fff || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

func pinyinGB2312Runes() []rune {
	seen := map[rune]bool{}
	out := []rune{}
	for _, r := range pinyinGB2312BenchmarkRaw {
		if r < 0x4e00 || r > 0x9fff || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

func pinyinCoverage() pinyinCoverageStats {
	st := pinyinCoverageStats{
		SyllableCount:       len(pinyinSyllableChars),
		UniqueHanzi:         len(unifiedPinyinReadings),
		CommonReferenceName: pinyinUnihanBenchmarkName,
		GB2312ReferenceName: pinyinGB2312BenchmarkName,
		DataSource:          pinyinCoverageDataSource,
		License:             pinyinCoverageLicense,
		SelectionCriteria:   pinyinCoverageSelectionNote,
		Boundary:            pinyinCoverageBoundary,
		IsNER:               false,
	}
	multi := []string{}
	for r, reads := range unifiedPinyinReadings {
		if len(reads) > 1 {
			st.MultiReadingHanzi++
			multi = append(multi, string(r)+":"+strings.Join(reads, "/"))
		}
	}
	sort.Strings(multi)
	if len(multi) > 20 {
		multi = append([]string(nil), multi[:20]...)
	}
	st.MultiReadingSample = multi
	bench := pinyinBenchmarkRunes()
	st.CommonReferenceSize = len(bench)
	missing := []string{}
	for _, r := range bench {
		if len(unifiedPinyinReadings[r]) == 0 {
			st.CommonMissingCount++
			missing = append(missing, string(r))
		}
	}
	st.CommonCovered = st.CommonReferenceSize - st.CommonMissingCount
	if st.CommonReferenceSize > 0 {
		st.CommonCoveragePercent = float64(st.CommonCovered) * 100 / float64(st.CommonReferenceSize)
	}
	if len(missing) > 25 {
		missing = append([]string(nil), missing[:25]...)
	}
	st.CommonMissingSample = missing
	gb := pinyinGB2312Runes()
	st.GB2312Size = len(gb)
	gbMissing := []string{}
	for _, r := range gb {
		if len(unifiedPinyinReadings[r]) == 0 {
			st.GB2312MissingCount++
			gbMissing = append(gbMissing, string(r))
		}
	}
	st.GB2312Covered = st.GB2312Size - st.GB2312MissingCount
	if st.GB2312Size > 0 {
		st.GB2312CoveragePercent = float64(st.GB2312Covered) * 100 / float64(st.GB2312Size)
	}
	if len(gbMissing) > 25 {
		gbMissing = append([]string(nil), gbMissing[:25]...)
	}
	st.GB2312MissingSample = gbMissing
	return st
}
