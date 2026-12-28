package main

// 隐私脱敏：强制开启、无开关（主人定版）。发给模型前本地占位替换，回复后本地还原。
// 原值只存在内存 mapping（占位符 -> 原值）里，绝不落盘、不打日志；调用方拿到 err 必须拦下不发。
// 同一原值在同一文本内永远同一占位符，如 [手机号_1]。识别靠样式与上下文，不是通用 NER：
// 裸中文姓名（无“姓名：/我叫”等上下文）识别不了，这是已知边界，靠其余样式兜底。
import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const redactMaxBytes = 1024 * 1024 // 单次脱敏文本上限，超限直接报错拦下

var errRedactInvalid = errors.New("redaction failed")

// redactRule 是一条识别规则：group 为要替换的捕获组（0 为整个匹配），上下文前缀保留不替换。
type redactRule struct {
	label    string
	re       *regexp.Regexp
	group    int
	validate func(string) bool // 样式命中后的二次校验，nil 表示直接命中
	trim     func(string) string
	// boundaryDigit 为真时，匹配前后紧挨数字（或 extraBoundary 里的字符）视为更长串的一部分，不命中。
	boundaryDigit bool
	extraBoundary string
}

func redactTrimSuffixChars(chars string) func(string) string {
	return func(s string) string {
		return strings.TrimRight(s, chars)
	}
}

// 姓名捕获在虚词处截断，如“张三的电话”“张三是学生”只替换“张三”；至少保留两个字。
func redactTrimName(s string) string {
	r := []rune(s)
	for i := 2; i < len(r); i++ {
		switch r[i] {
		case '的', '了', '呢', '啊', '吧', '是', '在', '有':
			return string(r[:i])
		}
	}
	return s
}

// 代词开头的捕获不是姓名，如“我叫他去吃饭”不遮；自检共用此判定，不会因此拦下正常文本。
func redactValidName(s string) bool {
	for _, r := range s {
		switch r {
		case '他', '她', '你', '我', '这', '谁', '哪':
			return false
		}
		return true
	}
	return false
}

// 身份证二次校验：首位非零、出生年月日 plausible。不验校验位——写错一位的身份证同样敏感，照样遮。
func redactValidIDCard(s string) bool {
	runes := []rune(strings.ToUpper(strings.TrimSpace(s)))
	if len(runes) != 18 {
		return false
	}
	last := runes[17]
	if last != 'X' && !(last >= '0' && last <= '9') {
		return false
	}
	normalized, ok := redactMixedDigits(string(runes[:17]))
	if !ok {
		return false
	}
	s = normalized + string(last)
	if len(s) != 18 || s[0] == '0' {
		return false
	}
	year, e1 := strconv.Atoi(s[6:10])
	month, e2 := strconv.Atoi(s[10:12])
	day, e3 := strconv.Atoi(s[12:14])
	return e1 == nil && e2 == nil && e3 == nil &&
		year >= 1900 && year <= 2099 && month >= 1 && month <= 12 && day >= 1 && day <= 31
}

// redactLuhnValid：银行卡 Luhn 校验，防止把普通订单号/长数字串误当银行卡脱敏。
func redactLuhnValid(digits string) bool {
	if len(digits) < 12 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		c := digits[i]
		if c < '0' || c > '9' {
			return false
		}
		n := int(c - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// 银行卡二次校验：去掉分隔符后 15–19 位、BIN 首位 3–6，且必须通过 Luhn 校验。
// BATCH9 起加 Luhn 防误报（普通订单号/版本串不再被误遮）；真正的无效卡号如需保护
// 请用“银行卡号：...”上下文或密码/密钥类规则，规则型脱敏边界见验收文档。
func redactValidBankCard(s string) bool {
	stripped := strings.NewReplacer("-", "", " ", "", "\t", "", "_", "", "、", "", "，", "", ",", "").Replace(s)
	digits, ok := redactMixedDigits(stripped)
	if !ok {
		return false
	}
	if len(digits) < 15 || len(digits) > 19 {
		return false
	}
	if digits[0] < '3' || digits[0] > '6' {
		return false
	}
	return redactLuhnValid(digits)
}

// redactContextSkip 检查匹配前紧邻的业务上下文字（如“订单号：”“版本 v”），
// 用于普通订单号/版本号防误报，不用于真实手机号/银行卡/地址等上下文。
func redactContextSkip(text string, start int, contexts []string) bool {
	if start <= 0 || start > len(text) {
		return false
	}
	prefix := strings.TrimRight(text[:start], " \t:：=")
	for _, ctx := range contexts {
		if strings.HasSuffix(prefix, ctx) {
			return true
		}
	}
	return false
}

func redactValidIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, e := strconv.Atoi(p)
		if e != nil || n < 0 || n > 255 || (len(p) > 1 && p[0] == '0') {
			return false
		}
	}
	return true
}

// 地址上下文二次校验：须含地址特征字，避免把“地址：见附件”这类普通话整段遮掉。
func redactValidAddress(s string) bool {
	return strings.ContainsAny(s, "省市区县乡镇村路街道巷号栋幢单元室楼层院") &&
		utf8.RuneCountInString(s) >= 6
}

// redactValidSpacedName 校验拆字式空格/点号分隔姓名（如“张 三”“李·四”）：去分隔后 2-4 个汉字且首字非代词。
func redactValidSpacedName(s string) bool {
	cleaned := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\u3000·•", r) {
			return -1
		}
		return r
	}, s)
	rr := []rune(cleaned)
	if len(rr) < 2 || len(rr) > 4 {
		return false
	}
	for _, r := range rr {
		if r < 0x4e00 || r > 0x9fff {
			return false
		}
	}
	return redactValidName(cleaned)
}

// BATCH13: 常见拆字姓氏有限词表（仅完整组合命中；如“木子李/弓长张/双口吕”）。
// 只覆盖高频、写法固定的组合，不做任意偏旁拆字；单段“木子/弓长/双口”不命中，避免正常用语误报。
var redactSplitSurnameWords = []string{
	"木子李", "弓长张", "双口吕", "口天吴", "古月胡", "文刀刘", "立早章", "木易杨",
	"言午许", "双木林", "三横王", "草头黄", "耳东陈", "人可何", "子小孙", "双人徐",
	"禾口程", "关耳郑", "宝盖宋", "撇捺邓", "日生星", "三点江", "人王全", "草化花",
}

func redactSplitSurnamePattern() string {
	words := append([]string{}, redactSplitSurnameWords...)
	// 长词优先，避免短组合抢先匹配前缀。
	sort.SliceStable(words, func(i, j int) bool {
		ri, rj := []rune(words[i]), []rune(words[j])
		if len(ri) != len(rj) {
			return len(ri) > len(rj)
		}
		return words[i] < words[j]
	})
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, regexp.QuoteMeta(w))
	}
	return strings.Join(parts, "|")
}

// 规则顺序即优先级：密钥与结构化证件先行，避免被后面的宽泛数字规则抢先切碎。
var redactRules = []redactRule{
	{label: "密钥", re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{label: "密钥", group: 1, trim: redactTrimSuffixChars("."),
		re: regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9\-._~+/=]{8,})`)},
	{label: "密钥", group: 1,
		re: regexp.MustCompile(`(?i)\bBasic\s+([A-Za-z0-9+/=]{8,})`)},
	// 赋值式密钥的值限定为密钥常见字符集，避免把后面整段中文一起吞掉。
	{label: "密钥", group: 2, trim: redactTrimSuffixChars("."),
		re: regexp.MustCompile(`(?i)\b(api[_-]?key|apikey|access[_-]?token|refresh[_-]?token|auth[_-]?token|id[_-]?token|client[_-]?secret|secret[_-]?key|access[_-]?key|private[_-]?key|secret|token)\s*[:=]\s*["']?([A-Za-z0-9\-._~+/=]{6,256})`)},
	{label: "密码", group: 1, trim: redactTrimSuffixChars("。"),
		re: regexp.MustCompile(`(?:密码|口令)\s*[:：=]\s*([^\s，。；;\[\]]{4,})`)},
	{label: "密钥", re: regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}`)},
	{label: "密钥", re: regexp.MustCompile(`(?i)\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{16,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{label: "密钥", re: regexp.MustCompile(`\bASIA[0-9A-Z]{16}\b`)},
	{label: "密钥", re: regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bya29\.[A-Za-z0-9_-]{16,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{label: "密钥", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}`)},
	{label: "邮箱", re: regexp.MustCompile(`[A-Za-z0-9._%+\-]+[@＠][A-Za-z0-9.\-．]+[.．][A-Za-z]{2,}`)},
	{label: "身份证", validate: redactValidIDCard, boundaryDigit: true, extraBoundary: "Xx",
		re: regexp.MustCompile(`\d{17}[\dXx]`)},
	// BATCH10/11: 分隔符任意分组、+86 前缀、全角/零宽/换行归一化与中文数字（逐位映射）。
	// D = 数字/中文数字/繁体大写数字；匹配值在 validate 中统一转 ASCII 数字校验。
	// BATCH12: 分隔符支持中英文逗号/顿号/下划线，覆盖“138，0013，8000”等拆字式分组。
	{label: "身份证", validate: redactValidIDCard, boundaryDigit: true, extraBoundary: "Xx",
		re: regexp.MustCompile(`[0-9零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩乙]{17}[0-9零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩乙Xx]`)},
	{label: "手机号", validate: redactValidPhone, boundaryDigit: true,
		re: regexp.MustCompile(`(?:\+86[ .\-]*|86[ .\-]*)?[1一幺壹][3-9三-九叁肆伍陆陸柒捌玖](?:[ .\-_、，,]*[0-9零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩乙]){9}`)},
	{label: "电话", boundaryDigit: true,
		re: regexp.MustCompile(`0\d{2,3}[- ]\d{7,8}(?:[- ]\d{1,4})?`)},
	{label: "银行卡", validate: redactValidBankCard, boundaryDigit: true,
		re: regexp.MustCompile(`[0-9零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩乙](?:[- _、，,]?[0-9零〇一二三四五六七八九幺壹贰貳叁參肆伍陆陸柒捌玖两兩乙]){14,18}`)},
	{label: "IP", validate: redactValidIPv4, boundaryDigit: true, extraBoundary: ".",
		re: regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)},
	{label: "护照", group: 1, re: regexp.MustCompile(`(?:中华人民共和国|中国)?护照(?:号码?|号)?\s*[:：]?\s*([A-Za-z0-9]{6,12})`)},
	{label: "通行证", group: 1,
		re: regexp.MustCompile(`(?:往来)?(?:港澳(?:居民来往内地)?|台湾|港澳台)(?:居民来往内地)?通行证(?:号码?|号)?\s*[:：]?\s*([A-Za-z0-9]{8,12})`)},
	{label: "QQ", group: 1, re: regexp.MustCompile(`(?i)\bQQ\s*[:：]?\s*([1-9]\d{4,10})`)},
	{label: "微信", group: 1, re: regexp.MustCompile(`微信(?:号)?\s*[:：]\s*([A-Za-z][A-Za-z0-9_-]{5,19})`)},
	{label: "地址", group: 1, validate: redactValidAddress,
		re: regexp.MustCompile(`(?:家庭住址|居住地址|户籍地址|通讯地址|收货地址|收件地址|工作地址|现住址|详细地址|住址|地址)\s*[:：]\s*([^\n。；;\[\]]{6,60})`)},
	{label: "地址", group: 1, validate: redactValidAddress,
		re: regexp.MustCompile(`(?:我|本人|他|她)?(?:家住|住在|居住于|现住在|现居)\s*[:：]?\s*([^\s，。；;\n\[\]]{6,60})`)},
	{label: "姓名", group: 1, trim: redactTrimName, validate: redactValidName,
		re: regexp.MustCompile(`(?:本人姓名|姓名叫|名字叫|我的名字是|姓名|名字|我叫)\s*[:：是为]?\s*([\p{Han}]{2,4})`)},
	// BATCH12: 拆字式姓名（空格/中间点分隔），如“姓名：张 三”“我叫李·四”，整段替换并精确还原原文。
	{label: "姓名", group: 1, validate: redactValidSpacedName,
		re: regexp.MustCompile(`(?:本人姓名|姓名叫|名字叫|我的名字是|姓名|名字|我叫)\s*[:：是为]?\s*([\p{Han}](?:[ \t\x{3000}·•][\p{Han}]){1,3})`)},
	// BATCH13: 常见拆字姓氏完整组合（木子李/弓长张/双口吕等），有限词表；仅完整组合命中，单段不遮。
	{label: "姓名", re: regexp.MustCompile(redactSplitSurnamePattern())},
}

// redactSpan 是文本中一处待替换区间 [start,end) 与其原值。
type redactSpan struct {
	start, end int
	value      string
}

// BATCH11 变形归一化：在归一化视图上匹配，再映射回原文区间整体替换。
// 覆盖零宽字符（ZWSP/ZWNJ/ZWJ/WORD JOINER/BOM/软连字符）、全角数字、中文数字
// （零〇一二三四五六七八九幺）以及被换行拆断的数字组（仅当前后都是数字时合并换行）。
// 归一化仅用于识别，不直接改写原文：占位符替换的是原文连续区间，Restore 可精确还原。
var redactChineseDigitMap = map[rune]byte{
	'零': '0', '〇': '0', '一': '1', '二': '2', '乙': '1', '三': '3', '四': '4',
	'五': '5', '六': '6', '七': '7', '八': '8', '九': '9', '幺': '1',
	// BATCH12: 繁体/大写数字逐位映射（仅逐位念号形态，不解析 拾佰仟万亿 数值）。
	'壹': '1', '贰': '2', '貳': '2', '叁': '3', '參': '3', '肆': '4',
	'伍': '5', '陆': '6', '陸': '6', '柒': '7', '捌': '8', '玖': '9',
	'两': '2', '兩': '2',
}

func redactIsZeroWidth(r rune) bool {
	switch r {
	case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u00ad':
		return true
	}
	return false
}

func redactRunDigit(r rune) (byte, bool) {
	if r >= '0' && r <= '9' {
		return byte(r), true
	}
	if r >= '\uff10' && r <= '\uff19' {
		return byte('0' + (r - '\uff10')), true
	}
	return 0, false
}

// redactMixedDigits 把 ASCII / 全角 / 中文数字逐字映射为 ASCII 数字串；遇到非数字返回 false。
func redactMixedDigits(s string) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		if d, ok := redactRunDigit(r); ok {
			b.WriteByte(d)
			continue
		}
		if d, ok := redactChineseDigitMap[r]; ok {
			b.WriteByte(d)
			continue
		}
		return "", false
	}
	return b.String(), true
}

// redactValidPhone 校验归一化后的手机号（允许 +86/86 前缀、分隔符与中文数字）。
func redactValidPhone(s string) bool {
	cleaned := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" .\t_、，,-", r) {
			return -1
		}
		return r
	}, s)
	if strings.HasPrefix(cleaned, "+") {
		cleaned = cleaned[1:]
	}
	digits, ok := redactMixedDigits(cleaned)
	if !ok {
		return false
	}
	if len(digits) == 13 && strings.HasPrefix(digits, "86") {
		digits = digits[2:]
	}
	if len(digits) != 11 || digits[0] != '1' || digits[1] < '3' || digits[1] > '9' {
		return false
	}
	return true
}

// redactBuildView 返回归一化文本 norm 及 norm 每字节对应的 raw 起止偏移（raw 字节下标）。
func redactBuildView(text string) (string, []int, []int) {
	type rawRune struct {
		r          rune
		start, end int
	}
	runes := make([]rawRune, 0, len(text))
	for i := 0; i < len(text); {
		r, sz := utf8.DecodeRuneInString(text[i:])
		runes = append(runes, rawRune{r: r, start: i, end: i + sz})
		i += sz
	}
	var b strings.Builder
	b.Grow(len(text))
	starts := make([]int, 0, len(text))
	ends := make([]int, 0, len(text))
	emitByte := func(c byte, start, end int) {
		b.WriteByte(c)
		starts = append(starts, start)
		ends = append(ends, end)
	}
	emitRune := func(r rune, start, end int) {
		s := string(r)
		for k := 0; k < len(s); k++ {
			starts = append(starts, start)
			ends = append(ends, end)
		}
		b.WriteString(s)
	}
	prevDigitLike := false // 上一个非分隔字符是数字（允许数字组尾部的 - . 空格后再换行）
	for i := 0; i < len(runes); {
		it := runes[i]
		if redactIsZeroWidth(it.r) {
			i++
			continue
		}
		if it.r == '\r' || it.r == '\n' {
			j := i
			for j < len(runes) && (runes[j].r == '\r' || runes[j].r == '\n') {
				j++
			}
			// 仅当前一有效字符是数字且换行（以及后续缩进空白）之后仍是数字时合并，
			// 避免跨段把无关的“行尾数字 + 行首数字”强行拼成敏感号码；
			// prevDigitLike 允许 138-\n0013 这类数字组末尾带连字符/空格再换行。
			nextDigit := false
			k := j
			for k < len(runes) && (runes[k].r == ' ' || runes[k].r == '\t') {
				k++
			}
			if k < len(runes) {
				if d, ok := redactRunDigit(runes[k].r); ok && d >= '0' && d <= '9' {
					nextDigit = true
				}
			}
			if prevDigitLike && nextDigit {
				i = k
				continue
			}
			emitByte('\n', it.start, runes[j-1].end)
			prevDigitLike = false
			i = j
			continue
		}
		if d, ok := redactRunDigit(it.r); ok {
			emitByte(d, it.start, it.end)
			prevDigitLike = true
			i++
			continue
		}
		emitRune(it.r, it.start, it.end)
		if !(it.r == ' ' || it.r == '\t' || it.r == '-' || it.r == '.') {
			prevDigitLike = false
		}
		i++
	}
	return b.String(), starts, ends
}

// redactFind 返回某条规则在 text 中全部应替换区间（已过边界与二次校验）。
// 替换与脱敏后自检共用同一判定，保证自检不误报、替换不漏检。
func redactFind(text string, rule redactRule) []redactSpan {
	var spans []redactSpan
	norm, starts, ends := redactBuildView(text)
	if len(norm) == 0 {
		return spans
	}
	for _, m := range rule.re.FindAllStringSubmatchIndex(norm, -1) {
		gs, ge := m[2*rule.group], m[2*rule.group+1]
		if gs < 0 || ge <= gs || ge > len(norm) {
			continue
		}
		if rule.boundaryDigit {
			if m[0] > 0 && redactIsBoundaryByte(norm[m[0]-1], rule.extraBoundary) {
				continue
			}
			if m[1] < len(norm) && redactIsBoundaryByte(norm[m[1]], rule.extraBoundary) {
				continue
			}
		}
		// 误报控制：订单号/运单号/流水号等业务编号后的长数字（即使碰巧是 15–19 位）
		// 或被“版本/版本号”修饰的 IPv4 形态版本号不按银行卡/手机号/IP 脱敏。
		switch rule.label {
		case "银行卡", "手机号", "电话":
			if redactContextSkip(norm, gs, []string{"订单号", "订单编号", "订单", "运单号", "快递单号", "工单号", "流水号", "发票号", "编号"}) {
				continue
			}
		case "IP":
			if m[0] > 0 && (norm[m[0]-1] == 'v' || norm[m[0]-1] == 'V') {
				continue
			}
			if redactContextSkip(norm, m[0], []string{"版本", "版本号", "version", "Version", "VERSION"}) {
				continue
			}
		}
		normValue := norm[gs:ge]
		if rule.trim != nil {
			trimmed := rule.trim(normValue)
			if trimmed == "" || !strings.HasPrefix(normValue, trimmed) {
				continue
			}
			ge = gs + len(trimmed)
			normValue = trimmed
		}
		if normValue == "" || (rule.validate != nil && !rule.validate(normValue)) {
			continue
		}
		rawStart, rawEnd := starts[gs], ends[ge-1]
		if rawStart < 0 || rawEnd <= rawStart || rawEnd > len(text) {
			continue
		}
		value := text[rawStart:rawEnd]
		if value == "" {
			continue
		}
		spans = append(spans, redactSpan{start: rawStart, end: rawEnd, value: value})
	}
	return spans
}

func redactIsBoundaryByte(b byte, extra string) bool {
	return (b >= '0' && b <= '9') || strings.IndexByte(extra, b) >= 0
}

var redactPlaceholderRe = regexp.MustCompile(`\[[^\[\]\s]{1,32}_\d+\]`)

// Redact 把文本中的敏感信息替换为占位符，返回脱敏文本与内存映射（占位符 -> 原值）。
// 无命中时原文原样返回、映射为空（非 nil）。异常输入或脱敏后自检仍有命中时返回 err，调用方必须拦下不发。
func Redact(text string) (string, map[string]string, error) {
	if len(text) > redactMaxBytes || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return "", nil, errRedactInvalid
	}
	mapping := map[string]string{}
	byValue := map[string]string{} // 原值 -> 占位符，保证同一原值同一占位
	counters := map[string]int{}
	// 原文里已有的占位符样式先占位，新占位符避开它们，防止 Restore 误还原原文自带文本。
	reserved := map[string]bool{}
	for _, p := range redactPlaceholderRe.FindAllString(text, -1) {
		reserved[p] = true
	}
	placeholder := func(label, value string) string {
		if p, ok := byValue[value]; ok {
			return p
		}
		for {
			counters[label]++
			p := fmt.Sprintf("[%s_%d]", label, counters[label])
			if !reserved[p] {
				byValue[value] = p
				mapping[p] = value
				return p
			}
		}
	}
	masked := text
	for _, rule := range redactRules {
		spans := redactFind(masked, rule)
		if len(spans) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		for _, sp := range spans {
			b.WriteString(masked[last:sp.start])
			b.WriteString(placeholder(rule.label, sp.value))
			last = sp.end
		}
		b.WriteString(masked[last:])
		masked = b.String()
	}
	// 自定义脱敏词（数据管理页维护）：与内置规则同一占位体系。
	masked = applyCustomWords(masked, placeholder)
	// 自检：脱敏后仍有任一规则命中说明有漏网（如重叠样式），宁可报错拦下，不可带原值发出。
	for _, rule := range redactRules {
		if len(redactFind(masked, rule)) > 0 {
			return "", nil, errRedactInvalid
		}
	}
	if customWordRemaining(masked) {
		return "", nil, errRedactInvalid
	}
	recordRedaction(mapping)
	return masked, mapping, nil
}

// Restore 把回复中的占位符还原为原值。映射为空或占位符不在映射中时原样保留。
// 多轮替换处理嵌套情形（如地址原值里含已被遮的手机号占位符）。
func Restore(text string, mapping map[string]string) string {
	if len(mapping) == 0 {
		return text
	}
	keys := make([]string, 0, len(mapping))
	for k, v := range mapping {
		if k != "" && v != "" {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	out := text
	for pass := 0; pass <= len(keys); pass++ {
		changed := false
		for _, k := range keys {
			if strings.Contains(out, k) {
				out = strings.ReplaceAll(out, k, mapping[k])
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return out
}

type redactRequest struct {
	Action  string            `json:"action"`
	Text    string            `json:"text"`
	Mapping map[string]string `json:"mapping"` // 仅 restore 带，内存传递，界面不得落盘或外发
	Words   []string          `json:"words"`   // words_set 带
	Limit   int               `json:"limit"`   // log_list 带
}

// redactMiddleware 处理 POST /migration/redact，动作 mask / restore，供界面联调。
// mask 返回 {masked, mapping, count}；restore 返回 {text}。映射含原值，只走本机内存通道。
func redactMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/redact" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q redactRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch q.Action {
		case "mask":
			if len(q.Mapping) > 0 {
				http.Error(w, "mapping not allowed for mask", 400)
				return
			}
			masked, mapping, e := Redact(q.Text)
			if e != nil {
				// 脱敏失败：明确报错供调用方拦下，绝不回退返回原文。
				http.Error(w, "redaction failed", 400)
				return
			}
			emit(map[string]any{"masked": masked, "mapping": mapping, "count": len(mapping)})
		case "restore":
			if len(q.Mapping) > 1000 {
				http.Error(w, "invalid mapping", 400)
				return
			}
			for k, v := range q.Mapping {
				if !redactPlaceholderRe.MatchString(k) || redactPlaceholderRe.FindString(k) != k ||
					v == "" || len(v) > 8192 {
					http.Error(w, "invalid mapping", 400)
					return
				}
			}
			emit(map[string]any{"text": Restore(q.Text, q.Mapping)})
		case "words_get":
			emit(redactWords.get())
		case "words_set":
			saved, e := redactWords.set(q.Words)
			if e != nil {
				http.Error(w, "自定义脱敏词保存失败："+e.Error(), 500)
				return
			}
			emit(saved)
		case "log_list":
			emit(redactionLogList(q.Limit))
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
