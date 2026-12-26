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
	if len(s) != 18 || s[0] == '0' {
		return false
	}
	year, e1 := strconv.Atoi(s[6:10])
	month, e2 := strconv.Atoi(s[10:12])
	day, e3 := strconv.Atoi(s[12:14])
	return e1 == nil && e2 == nil && e3 == nil &&
		year >= 1900 && year <= 2099 && month >= 1 && month <= 12 && day >= 1 && day <= 31
}

// 银行卡二次校验：去掉分隔符后 15–19 位、首位 3–6。不验 Luhn——宁可多遮长数字串，不可漏真卡号。
func redactValidBankCard(s string) bool {
	digits := strings.NewReplacer("-", "", " ", "").Replace(s)
	if len(digits) < 15 || len(digits) > 19 {
		return false
	}
	return digits[0] >= '3' && digits[0] <= '6'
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

// 规则顺序即优先级：密钥与结构化证件先行，避免被后面的宽泛数字规则抢先切碎。
var redactRules = []redactRule{
	{label: "密钥", re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{label: "密钥", group: 1, trim: redactTrimSuffixChars("."),
		re: regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9\-._~+/=]{8,})`)},
	{label: "密钥", group: 1,
		re: regexp.MustCompile(`(?i)\bBasic\s+([A-Za-z0-9+/=]{8,})`)},
	// 赋值式密钥的值限定为密钥常见字符集，避免把后面整段中文一起吞掉。
	{label: "密钥", group: 2, trim: redactTrimSuffixChars("."),
		re: regexp.MustCompile(`(?i)\b(api[_-]?key|apikey|access[_-]?token|auth[_-]?token|secret)\s*[:=]\s*["']?([A-Za-z0-9\-._~+/=]{4,256})`)},
	{label: "密码", group: 1, trim: redactTrimSuffixChars("。"),
		re: regexp.MustCompile(`(?:密码|口令)\s*[:：=]\s*([^\s，。；;\[\]]{4,})`)},
	{label: "密钥", re: regexp.MustCompile(`\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{label: "密钥", re: regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{20,}`)},
	{label: "密钥", re: regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{label: "密钥", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}`)},
	{label: "邮箱", re: regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)},
	{label: "身份证", validate: redactValidIDCard, boundaryDigit: true, extraBoundary: "Xx",
		re: regexp.MustCompile(`\d{17}[\dXx]`)},
	{label: "手机号", boundaryDigit: true,
		re: regexp.MustCompile(`1[3-9]\d[- ]\d{4}[- ]\d{4}`)},
	{label: "手机号", boundaryDigit: true,
		re: regexp.MustCompile(`(?:\+86[- ]?|86[- ]?)?1[3-9]\d{9}`)},
	{label: "电话", boundaryDigit: true,
		re: regexp.MustCompile(`0\d{2,3}[- ]\d{7,8}(?:[- ]\d{1,4})?`)},
	{label: "银行卡", validate: redactValidBankCard, boundaryDigit: true,
		re: regexp.MustCompile(`\d{4}(?:[- ]\d{4}){2,3}(?:[- ]\d{1,4})?`)},
	{label: "银行卡", validate: redactValidBankCard, boundaryDigit: true,
		re: regexp.MustCompile(`\d{15,19}`)},
	{label: "IP", validate: redactValidIPv4, boundaryDigit: true, extraBoundary: ".",
		re: regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)},
	{label: "护照", group: 1, re: regexp.MustCompile(`护照(?:号)?\s*[:：]?\s*([A-Za-z0-9]{6,12})`)},
	{label: "QQ", group: 1, re: regexp.MustCompile(`(?i)\bQQ\s*[:：]?\s*([1-9]\d{4,10})`)},
	{label: "微信", group: 1, re: regexp.MustCompile(`微信(?:号)?\s*[:：]\s*([A-Za-z][A-Za-z0-9_-]{5,19})`)},
	{label: "地址", group: 1, validate: redactValidAddress,
		re: regexp.MustCompile(`(?:家庭住址|住址|地址)\s*[:：]\s*([^\n。；;\[\]]{6,60})`)},
	{label: "姓名", group: 1, trim: redactTrimName, validate: redactValidName,
		re: regexp.MustCompile(`(?:本人姓名|姓名叫|名字叫|我的名字是|姓名|名字|我叫)\s*[:：是为]?\s*([\p{Han}]{2,4})`)},
}

// redactSpan 是文本中一处待替换区间 [start,end) 与其原值。
type redactSpan struct {
	start, end int
	value      string
}

// redactFind 返回某条规则在 text 中全部应替换区间（已过边界与二次校验）。
// 替换与脱敏后自检共用同一判定，保证自检不误报、替换不漏检。
func redactFind(text string, rule redactRule) []redactSpan {
	var spans []redactSpan
	for _, m := range rule.re.FindAllStringSubmatchIndex(text, -1) {
		gs, ge := m[2*rule.group], m[2*rule.group+1]
		if gs < 0 {
			continue
		}
		if rule.boundaryDigit {
			if m[0] > 0 && redactIsBoundaryByte(text[m[0]-1], rule.extraBoundary) {
				continue
			}
			if m[1] < len(text) && redactIsBoundaryByte(text[m[1]], rule.extraBoundary) {
				continue
			}
		}
		value := text[gs:ge]
		if rule.trim != nil {
			value = rule.trim(value) // trim 只削尾部，替换区间随之缩短，削掉的字符留在原文
		}
		if value == "" || (rule.validate != nil && !rule.validate(value)) {
			continue
		}
		spans = append(spans, redactSpan{start: gs, end: gs + len(value), value: value})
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
	// 自检：脱敏后仍有任一规则命中说明有漏网（如重叠样式），宁可报错拦下，不可带原值发出。
	for _, rule := range redactRules {
		if len(redactFind(masked, rule)) > 0 {
			return "", nil, errRedactInvalid
		}
	}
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
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
