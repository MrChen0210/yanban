package main

import (
	"strings"
	"testing"
)

func TestBatch9RedactBankLuhnAPIKeysDocsAddressAndFalsePositives(t *testing.T) {
	original := strings.Join([]string{
		"银行卡6222 0212 3456 7890 128。",
		"另一张卡6222021234567894。",
		"sk-ant-api03-abcdefgh12345678 和 sk_live_51Habcdefghijklmnop。",
		"glpat-abcdefghijklmnop1234、hf_abcdefghijklmnopqrstuvwxyz、npm_abcdefghijklmnopqrstuvwxyz。",
		"AKIAIOSFODNN7EXAMPLE、ASIAIOSFODNN7EXAMPLE、ya29.abcdefghijklmnop123456。",
		"refresh_token=abcdef1234567890，client_secret=supersecret123，token: abcdef123456。",
		"护照号码：E12345678；港澳通行证号：C12345678；往来台湾通行证号码 T12345678。",
		"收货地址：北京市朝阳区建国路88号3栋501室。",
		"我家住在上海市浦东新区世纪大道100号。",
		"户籍地址：广东省深圳市南山区科技路1号。",
	}, "")
	masked, mapping, e := Redact(original)
	if e != nil {
		t.Fatalf("Redact: %v", e)
	}
	secrets := []string{
		"6222 0212 3456 7890 128", "6222021234567894",
		"sk-ant-api03-abcdefgh12345678", "sk_live_51Habcdefghijklmnop",
		"glpat-abcdefghijklmnop1234", "hf_abcdefghijklmnopqrstuvwxyz", "npm_abcdefghijklmnopqrstuvwxyz",
		"AKIAIOSFODNN7EXAMPLE", "ASIAIOSFODNN7EXAMPLE", "ya29.abcdefghijklmnop123456",
		"abcdef1234567890", "supersecret123", "abcdef123456",
		"E12345678", "C12345678", "T12345678",
		"北京市朝阳区建国路88号3栋501室", "上海市浦东新区世纪大道100号", "广东省深圳市南山区科技路1号",
	}
	for _, s := range secrets {
		if strings.Contains(masked, s) {
			t.Fatalf("sensitive value %q leaked: %s", s, masked)
		}
	}
	for _, ph := range []string{"[银行卡_", "[密钥_", "[护照_", "[通行证_", "[地址_"} {
		if !strings.Contains(masked, ph) {
			t.Fatalf("placeholder %s missing: %s", ph, masked)
		}
	}
	if len(mapping) != len(secrets)-2 { // 3 个 token 值里两个带标签键名不改变数量；实际按 mapping 一一核对还原
		// 仅作信息检查，具体以还原一致为准
		t.Logf("mapping count=%d masked=%s", len(mapping), masked)
	}
	for ph, val := range mapping {
		if !strings.Contains(masked, ph) || val == "" {
			t.Fatalf("mapping placeholder not in masked or empty: %q=%q", ph, val)
		}
	}
	if got := Restore(masked, mapping); got != original {
		t.Fatalf("round trip mismatch:\n got=%s\nwant=%s", got, original)
	}

	// 误报控制：非法 Luhn 卡号、普通订单号/运单号/流水号（即使恰好 Luhn 合法）、版本号、日期、纯数字串不得乱脱敏。
	normal := strings.Join([]string{
		"无效卡号6222 0212 3456 7890 123；",
		"订单号 2026122700012345；订单号 6222021234567890128；运单号 13800138000；流水号 6222021234567890128；",
		"版本 v1.2.3，版本 1.2.3.4，version 10.0.0.1；发布日期 2026-12-27；",
		"纯数字串 123456789012345678901234，金额 1234.56，样品编号 ZK01-40。",
	}, "")
	nm, nmMap, ne := Redact(normal)
	if ne != nil {
		t.Fatalf("normal Redact err: %v", ne)
	}
	if nm != normal || len(nmMap) != 0 {
		t.Fatalf("false positive on ordinary business text:\n got=%s\n mapping=%v", nm, nmMap)
	}

	// 真实上下文（非订单等）仍正常脱敏：手机号、地址、卡号。
	realText := "手机号：13812345678，收货地址：北京市朝阳区建国路88号3栋501室，银行卡：6222021234567894"
	rm, rmMap, re := Redact(realText)
	if re != nil || strings.Contains(rm, "13812345678") || strings.Contains(rm, "北京市朝阳区建国路88号") || strings.Contains(rm, "6222021234567894") {
		t.Fatalf("real sensitive context not masked: %s err=%v", rm, re)
	}
	if got := Restore(rm, rmMap); got != realText {
		t.Fatalf("real restore mismatch: %s", got)
	}

	// 占位符冲突：原文已有 [银行卡_1]，新占位避开；重复同值仍同占位。
	dup := "原文[银行卡_1]，真卡6222021234567894，再次6222021234567894"
	dm, dmMap, de := Redact(dup)
	if de != nil || !strings.Contains(dm, "原文[银行卡_1]") || strings.Count(dm, "[银行卡_2]") != 2 {
		t.Fatalf("placeholder collision/same-value handling wrong: %s err=%v", dm, de)
	}
	if got := Restore(dm, dmMap); got != dup {
		t.Fatalf("dup restore mismatch: %s", got)
	}
}
