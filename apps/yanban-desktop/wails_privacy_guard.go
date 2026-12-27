package main

// BATCH8: 统一隐私脱敏守卫（所有离开本机或写入日志/错误/验收状态的路径）。
// 脱敏默认全开、不可关闭：生产唯一实现是 Redact（chatRedact 变量仅测试可注入失败）。
// 占位符映射只活在内存中，不落盘、不打日志；任一路径脱敏失败必须拦截，不允许回退原文。

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

var errPrivacyBlocked = errors.New("privacy_redaction_failed: 隐私脱敏失败，已拦截外发/落盘")

func privacyRedactOutbound(text string) (string, map[string]string, error) {
	if chatRedact == nil {
		return "", nil, errPrivacyBlocked
	}
	masked, mapping, e := chatRedact(text)
	if e != nil {
		return "", nil, errPrivacyBlocked
	}
	return masked, mapping, nil
}

// privacyRedactTexts redacts multiple independent strings with one shared placeholder namespace,
// so different original values never collide on the same [标签_1] placeholder.
func privacyRedactTexts(texts []string) ([]string, map[string]string, error) {
	if len(texts) == 0 {
		return []string{}, map[string]string{}, nil
	}
	if chatRedact == nil {
		return nil, nil, errPrivacyBlocked
	}
	reserved := map[string]bool{}
	for _, t := range texts {
		for _, p := range redactPlaceholderRe.FindAllString(t, -1) {
			reserved[p] = true
		}
	}
	mapping := map[string]string{}
	byValue := map[string]string{}
	counters := map[string]int{}
	out := make([]string, len(texts))
	for i, text := range texts {
		masked, local, e := chatRedact(text)
		if e != nil {
			return nil, nil, errPrivacyBlocked
		}
		if len(local) == 0 {
			out[i] = masked
			continue
		}
		remap := map[string]string{}
		for lp, val := range local {
			if gv, ok := byValue[val]; ok {
				remap[lp] = gv
				continue
			}
			label := "信息"
			if idx := strings.LastIndex(lp, "_"); idx > 1 {
				label = lp[1:idx]
			}
			var gp string
			for {
				counters[label]++
				gp = "[" + label + "_" + itoa(counters[label]) + "]"
				if !reserved[gp] && mapping[gp] == "" {
					break
				}
			}
			mapping[gp] = val
			byValue[val] = gp
			remap[lp] = gp
		}
		rewrite := func(s string) string {
			return redactPlaceholderRe.ReplaceAllStringFunc(s, func(p string) string {
				if g, ok := remap[p]; ok {
					return g
				}
				return p
			})
		}
		for lp, gv := range remap {
			mapping[gv] = rewrite(local[lp])
		}
		out[i] = rewrite(masked)
	}
	return out, mapping, nil
}

func privacyRedactForLog(s string) string {
	masked, _, e := privacyRedactOutbound(s)
	if e != nil {
		return "[已拦截：隐私脱敏失败]"
	}
	return masked
}

// privacySanitizeMessage combines explicit secret scrubbing with PII redaction for error text.
func privacySanitizeMessage(msg string, secrets ...string) string {
	if msg == "" {
		return ""
	}
	for _, sec := range secrets {
		if sec != "" && len(sec) >= 4 {
			msg = strings.ReplaceAll(msg, sec, "[redacted]")
		}
	}
	return privacyRedactForLog(msg)
}

func privacySanitizeError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	return errors.New(privacySanitizeMessage(err.Error(), secrets...))
}

func privacyRestoreValue(v any, mapping map[string]string) any {
	if len(mapping) == 0 || v == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return Restore(x, mapping)
	case []any:
		for i := range x {
			x[i] = privacyRestoreValue(x[i], mapping)
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = privacyRestoreValue(x[k], mapping)
		}
		return x
	default:
		return v
	}
}

func privacyRedactJSON(raw json.RawMessage) (json.RawMessage, map[string]string, error) {
	return privacyRedactJSONSkip(raw, nil)
}

// privacyRedactJSONSkip redacts string values except those under skipKeys.
// Connector routing/identifier fields (recipient owner/repo/file_id/operation_id)
// must remain functional; free-form content fields (subject/body/title/text/query)
// are always redacted.
func privacyRedactJSONSkip(raw json.RawMessage, skipKeys map[string]bool) (json.RawMessage, map[string]string, error) {
	if len(strings.TrimSpace(string(raw))) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return raw, nil, nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		// 交给原调用方报 invalid_args，不做猜测性改写。
		return raw, nil, nil
	}
	if v == nil {
		return raw, nil, nil
	}
	values := []string{}
	var collect func(any, string)
	collect = func(x any, key string) {
		switch t := x.(type) {
		case string:
			if skipKeys != nil && skipKeys[key] {
				return
			}
			values = append(values, t)
		case []any:
			for _, e := range t {
				collect(e, key)
			}
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				collect(t[k], k)
			}
		}
	}
	collect(v, "")
	if len(values) == 0 {
		return raw, nil, nil
	}
	masked, mapping, e := privacyRedactTexts(values)
	if e != nil {
		return nil, nil, e
	}
	it := 0
	var rebuild func(any, string) any
	rebuild = func(x any, key string) any {
		switch t := x.(type) {
		case string:
			if skipKeys != nil && skipKeys[key] {
				return t
			}
			s := masked[it]
			it++
			return s
		case []any:
			for i := range t {
				t[i] = rebuild(t[i], key)
			}
			return t
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				t[k] = rebuild(t[k], k)
			}
			return t
		default:
			return x
		}
	}
	v = rebuild(v, "")
	out, e := json.Marshal(v)
	if e != nil {
		return raw, nil, nil
	}
	return out, mapping, nil
}

func privacyCollectSecrets(maps ...map[string]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range maps {
		for _, v := range m {
			v = strings.TrimSpace(v)
			if len(v) >= 4 && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}
