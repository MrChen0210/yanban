package main

// BATCH10: 脱敏语料评测集（敏感样本 + 正常样本分组统计）。
// 仅使用明显虚构的样本（13800138000 / example 域 / 示例证件号），评测结果只回统计与样本名，
// 不回传原文；规则型（正则 + 二次校验 + 上下文），非 NER。

import "strings"

type redactEvalCase struct {
	Name  string
	Input string
	Label string // 空表示正常样本（不应被脱敏）；非空表示敏感样本的期望占位符标签
}

type redactCategoryStat struct {
	SensitiveTotal int `json:"sensitive_total"`
	SensitiveHit   int `json:"sensitive_hit"`
}

type redactEvalResult struct {
	Total                int                           `json:"total"`
	SensitiveTotal       int                           `json:"sensitive_total"`
	SensitiveHit         int                           `json:"sensitive_hit"`
	SensitiveMiss        int                           `json:"sensitive_miss"`
	NormalTotal          int                           `json:"normal_total"`
	NormalSafe           int                           `json:"normal_safe"`
	NormalFalsePositive  int                           `json:"normal_false_positive"`
	Misses               []string                      `json:"misses"`
	FalsePositives       []string                      `json:"false_positives"`
	Categories           map[string]redactCategoryStat `json:"categories"`
	Method               string                        `json:"method"`
	IsNER                bool                          `json:"is_ner"`
	Boundaries           []string                      `json:"boundaries"`
	RoundtripConsistency  int                           `json:"roundtrip_consistency"`
	SplitSurnameVocabulary int                         `json:"split_surname_vocabulary"`
}

func redactEvalSensitiveCases() []redactEvalCase {
	return []redactEvalCase{
		{Name: "phone_plain", Input: "联系电话：13800138000，请尽快回复", Label: "手机号"},
		{Name: "phone_hyphen", Input: "电话 138-0013-8000", Label: "手机号"},
		{Name: "phone_space_multi", Input: "手机 138  0013  8000", Label: "手机号"},
		{Name: "phone_dot", Input: "手机 138.0013.8000", Label: "手机号"},
		{Name: "phone_plus86_grouped", Input: "境外来电 +86 138-0013-8000", Label: "手机号"},
		{Name: "phone_cross_line", Input: "联系方式：\n13800138000", Label: "手机号"},
		{Name: "email_plain", Input: "邮箱：zhangsan@example.com", Label: "邮箱"},
		{Name: "email_fullwidth", Input: "邮箱：zhangsan＠example．com", Label: "邮箱"},
		{Name: "idcard", Input: "身份证号 110101199001011234", Label: "身份证"},
		{Name: "bankcard_grouped", Input: "银行卡 6222 0212 3456 7890 128", Label: "银行卡"},
		{Name: "api_key_sk", Input: "密钥 sk-proj-abcdefghijklmnop1234", Label: "密钥"},
		{Name: "api_key_github", Input: "token ghp_abcdefghijklmnopqrstuvwxyz123456", Label: "密钥"},
		{Name: "bearer_token", Input: "Authorization: Bearer abcdefghijklmnop123456", Label: "密钥"},
		{Name: "passport_cross_line", Input: "护照号码：\nE12345678", Label: "护照"},
		{Name: "hk_macao_permit", Input: "港澳通行证：C12345678", Label: "通行证"},
		{Name: "address_cross_line", Input: "家庭住址：\n北京市海淀区中关村大街1号", Label: "地址"},
		{Name: "name_context", Input: "姓名：张三丰，请核对", Label: "姓名"},
		// BATCH11 变形格式：零宽字符 / 中文数字 / 全角数字 / 换行拆断数字组（每类 >=2 条）
		{Name: "phone_zero_width", Input: "手机：138\u200b0013\u200b8000", Label: "手机号"},
		{Name: "bankcard_zero_width", Input: "银行卡 6222\u200b0212 3456 7890 128", Label: "银行卡"},
		{Name: "phone_chinese_numerals", Input: "联系电话：一三八零零一三八零零零", Label: "手机号"},
		{Name: "bankcard_chinese_numerals", Input: "银行卡：六二二二零二一二三四五六七八九零一二八", Label: "银行卡"},
		{Name: "phone_fullwidth_digits", Input: "电话：１３８００１３８０００", Label: "手机号"},
		{Name: "idcard_fullwidth_digits", Input: "身份证号：１１０１０１１９９００１０１１２３４", Label: "身份证"},
		{Name: "phone_newline_groups", Input: "手机：138\n0013\n8000", Label: "手机号"},
		{Name: "phone_hyphen_newline_groups", Input: "电话 138-\n0013-8000", Label: "手机号"},
		{Name: "bankcard_newline_groups", Input: "银行卡：6222\n0212\n3456\n7890\n128", Label: "银行卡"},
		// BATCH12: 繁体大写数字逐位映射 + 拆字式分隔（标点分隔数字/空格分隔姓名）
		{Name: "phone_traditional_upper", Input: "手机：壹叁捌零零壹叁捌零零零", Label: "手机号"},
		{Name: "bankcard_traditional_upper", Input: "银行卡：陆贰贰贰零贰壹贰叁肆伍陆柒捌玖零壹贰捌", Label: "银行卡"},
		{Name: "phone_comma_traditional_split", Input: "电话：138，0013，8000", Label: "手机号"},
		{Name: "phone_dunhao_traditional_split", Input: "手机：138、0013、8000", Label: "手机号"},
		{Name: "name_spaced_split", Input: "姓名：张 三，请核对", Label: "姓名"},
		{Name: "name_middot_split", Input: "我叫李·四，请多关照", Label: "姓名"},
		// BATCH13: 常见拆字姓氏有限词表（完整组合）
		{Name: "name_split_surname_lizi", Input: "联系人：木子李，请转交材料", Label: "姓名"},
		{Name: "name_split_surname_gongchang", Input: "弓长张今天提交了修改稿", Label: "姓名"},
		{Name: "name_split_surname_shuangkou", Input: "双口吕负责现场采样", Label: "姓名"},
		{Name: "name_split_surname_koutian", Input: "署名口天吴，日期明天", Label: "姓名"},
	}
}

func redactEvalNormalCases() []redactEvalCase {
	return []redactEvalCase{
		{Name: "order_id_context", Input: "订单编号：202612271234567890，订单号：6222021234567890128"},
		{Name: "waybill_phone_like", Input: "运单号：13800138000，请勿直接退款"},
		{Name: "version_strings", Input: "版本 v1.2.3.4，版本号：1.2.3.4，版本 1.3.20"},
		{Name: "dates_times", Input: "日期 2026-12-27 09:30:00，时间戳 1798335000"},
		{Name: "non_luhn_long_number", Input: "流水号 6222 0212 3456 7890 129"},
		{Name: "plain_text", Input: "今天天气不错，项目进度正常，请继续推进。"},
		{Name: "order_hiding_phone_shape", Input: "订单号：2026122713800138000123"},
		{Name: "normal_math", Input: "同比增长 12.5%，样本量 N=1024，区间 [-1.5, 3.25]。"},
		// BATCH11 误报控制：变形归一化域内的正常文本不得被误遮
		{Name: "normal_zero_width_text", Input: "第一行\u200b第二行，无敏感数字。"},
		{Name: "normal_chinese_numerals", Input: "今天买了两三斤苹果，十二点左右出发。"},
		{Name: "normal_fullwidth_numbers", Input: "数量：１２３４５ 个，金额：３８ 元。"},
		{Name: "normal_newline_order", Input: "订单号：2026\n12345678901234"},
		{Name: "normal_multiline_dates", Input: "日期 2026\n12\n27，分三行记录。"},
		// BATCH12: 繁体大写/拆字规则的正常防误报样本
		{Name: "normal_financial_chinese_capital", Input: "合同金额：壹佰贰拾叁元整，已核对。"},
		{Name: "normal_short_split_numbers", Input: "数量：12、34、56，不用拼接。"},
		{Name: "normal_name_spaced_no_context", Input: "名单里记录张 三未确认，暂不处理。"},
		// BATCH13: 拆字姓氏词表正常防误报（单段/普通词组不遮）
		{Name: "normal_split_surname_partial_muzi", Input: "“木子”两个字常见于拆字讲解，不应当脱敏。"},
		{Name: "normal_split_surname_partial_gongchang", Input: "弓长和双口只是偏旁名称，不是敏感信息。"},
		{Name: "normal_split_surname_teaching", Input: "课堂练习：分析“木”“子”与“李”的字形结构。"},
	}
}

func evalRedactionCorpus() redactEvalResult {
	res := redactEvalResult{
		Misses:         []string{},
		FalsePositives: []string{},
		Categories:     map[string]redactCategoryStat{},
		Method:         "规则型（正则 + 二次校验 + 上下文），非 NER",
		IsNER:          false,
		SplitSurnameVocabulary: len(redactSplitSurnameWords),
		Boundaries: []string{
			"规则型（正则 + 二次校验 + 上下文），非 NER；BATCH11/12 已归一化有限零宽字符集、全角数字、常用中文数字与繁体大写数字逐位（零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩）、数字间换行、标点分隔数字与空格/中间点分隔姓名；其他变形（拼音/谐音/异体符号/跨非数字行拆断）仍可能漏报",
			"拼音/谐音不做规则：如 yao san ba、san ba 等既可能是号码读音也可能是正常拼音文本，需语义判断，硬做会造成误报；请前端在提示中说明不要以谐音形式发送敏感号码",
			"BATCH13 拆字姓氏仅覆盖有限词表内的完整高频组合（如木子李/弓长张/双口吕等，" + "词表大小见 split_surname_vocabulary），单段偏旁（木子/弓长/双口）不命中以防误报；词表外的任意偏旁拆字仍需语义识别，不做硬规则，可能漏报",
			"跨非数字行拆断（如 138\\n备注\\n0013\\n8000）不合并：中间夹杂文字时无法区分同一号码与无关数字行，合并会引入跨段误报，需用户重新发送连续号码",
			"繁体大写数字仅逐位映射（壹叁捌→138），不解析“壹佰贰拾叁”这类数值语义；无效 Luhn 银行卡号仅在带“银行卡号：”上下文或密钥/密码规则中保护",
		},
	}
	for _, c := range redactEvalSensitiveCases() {
		res.Total++
		res.SensitiveTotal++
		cat := res.Categories[c.Label]
		cat.SensitiveTotal++
		masked, mapping, err := Redact(c.Input)
		hasLabel := false
		for p := range mapping {
			if strings.HasPrefix(p, "["+c.Label+"_") {
				hasLabel = true
				break
			}
		}
		rtOK := err == nil && masked != c.Input && len(mapping) > 0 && hasLabel && Restore(masked, mapping) == c.Input
		// 确保占位符确实替换了原文中的值，且原文里每个映射值都不再出现在 masked 中。
		if rtOK {
			for _, v := range mapping {
				if v == "" || strings.Contains(masked, v) {
					rtOK = false
					break
				}
			}
		}
		if rtOK {
			res.SensitiveHit++
			res.RoundtripConsistency++
			cat.SensitiveHit++
		} else {
			res.SensitiveMiss++
			res.Misses = append(res.Misses, c.Name)
		}
		res.Categories[c.Label] = cat
	}
	for _, c := range redactEvalNormalCases() {
		res.Total++
		res.NormalTotal++
		masked, mapping, err := Redact(c.Input)
		if err == nil && masked == c.Input && len(mapping) == 0 {
			res.NormalSafe++
		} else {
			res.NormalFalsePositive++
			res.FalsePositives = append(res.FalsePositives, c.Name)
		}
	}
	return res
}
