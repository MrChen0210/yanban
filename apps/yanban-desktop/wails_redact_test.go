package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 测试用敏感值均为虚构样式，不对应真实个人。
func TestRedactAllKinds(t *testing.T) {
	original := "姓名：张三丰，我叫李四。手机13812345678，座机010-87654321，" +
		"身份证110101199001011234，邮箱zhangsan@example.com，" +
		"银行卡6222 0212 3456 7890 123，服务器192.168.1.100，" +
		"密钥sk-proj-abcdef1234567890XYZ，请求头 Bearer abcdefgh12345678token，" +
		"api_key=abcd1234efgh5678，密码：hunter2pass，" +
		"住址：北京市朝阳区建国路88号3栋501室。QQ：123456789，微信：wxid_abc12345"
	masked, mapping, e := Redact(original)
	if e != nil {
		t.Fatalf("Redact: %v", e)
	}
	secrets := []string{"张三丰", "李四", "13812345678", "010-87654321", "110101199001011234",
		"zhangsan@example.com", "6222 0212 3456 7890 123", "192.168.1.100",
		"sk-proj-abcdef1234567890XYZ", "abcdefgh12345678token", "abcd1234efgh5678",
		"hunter2pass", "北京市朝阳区建国路88号3栋501室", "123456789", "wxid_abc12345"}
	for _, secret := range secrets {
		if strings.Contains(masked, secret) {
			t.Fatalf("secret %q leaked in masked: %s", secret, masked)
		}
	}
	for _, placeholder := range []string{"[姓名_1]", "[姓名_2]", "[手机号_1]", "[电话_1]", "[身份证_1]",
		"[邮箱_1]", "[银行卡_1]", "[IP_1]", "[密钥_1]", "[密码_1]", "[地址_1]", "[QQ_1]", "[微信_1]"} {
		if !strings.Contains(masked, placeholder) {
			t.Fatalf("placeholder %s missing in masked: %s", placeholder, masked)
		}
		if mapping[placeholder] == "" {
			t.Fatalf("mapping missing %s: %v", placeholder, mapping)
		}
	}
	// 上下文前缀保留，只遮原值
	if !strings.Contains(masked, "姓名：[姓名_1]") || !strings.Contains(masked, "Bearer [密钥_") {
		t.Fatalf("context prefix lost: %s", masked)
	}
	if got := Restore(masked, mapping); got != original {
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", got, original)
	}
}

func TestRedactSameValueSamePlaceholder(t *testing.T) {
	original := "手机13812345678，再说一次13812345678；密钥sk-abcdef1234567890，头 Bearer sk-abcdef1234567890"
	masked, mapping, e := Redact(original)
	if e != nil {
		t.Fatalf("Redact: %v", e)
	}
	if strings.Count(masked, "[手机号_1]") != 2 || strings.Contains(masked, "[手机号_2]") {
		t.Fatalf("same phone different placeholder: %s", masked)
	}
	if strings.Count(masked, "[密钥_1]") != 2 || len(mapping) != 2 {
		t.Fatalf("same key different placeholder: %s mapping=%v", masked, mapping)
	}
	if got := Restore(masked, mapping); got != original {
		t.Fatalf("round trip mismatch: %s", got)
	}
	// 原文自带占位符样式时新占位避开它，还原不误伤
	original = "示例[手机号_1]，真号13987654321"
	masked, mapping, e = Redact(original)
	if e != nil || !strings.Contains(masked, "示例[手机号_1]") || !strings.Contains(masked, "[手机号_2]") {
		t.Fatalf("reserved placeholder collision: %s err=%v", masked, e)
	}
	if got := Restore(masked, mapping); got != original {
		t.Fatalf("reserved round trip mismatch: %s", got)
	}
}

func TestRedactKeyStyles(t *testing.T) {
	original := "ghp_1234567890abcdefghij1234 AKIAIOSFODNN7EXAMPLE " +
		"AIzaSyA1234567890abcdefghijklmnopqrstu xoxb-1234567890-abcdefghij " +
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signaturepart123"
	masked, mapping, e := Redact(original)
	if e != nil {
		t.Fatalf("Redact: %v", e)
	}
	for _, secret := range strings.Fields(original) {
		if strings.Contains(masked, secret) {
			t.Fatalf("key %q leaked: %s", secret, masked)
		}
	}
	if len(mapping) != 5 {
		t.Fatalf("expected 5 keys masked, got %v (%s)", mapping, masked)
	}
	if got := Restore(masked, mapping); got != original {
		t.Fatalf("round trip mismatch: %s", got)
	}
}

func TestRedactNoHitAndInvalid(t *testing.T) {
	original := "今天讨论地下水氟的实验方案，样品编号 ZK01-40，浓度 1.5 mg/L，2026年12月26日完成。我叫他去吃饭。"
	masked, mapping, e := Redact(original)
	if e != nil || masked != original || mapping == nil || len(mapping) != 0 {
		t.Fatalf("no-hit text changed: %q mapping=%v err=%v", masked, mapping, e)
	}
	// 非法 IP、过长数字串中的手机号子串不应误遮
	original = "地址999.1.1.1，订单号0138123456789012"
	masked, mapping, e = Redact(original)
	if e != nil || masked != original || len(mapping) != 0 {
		t.Fatalf("false positive: %q mapping=%v err=%v", masked, mapping, e)
	}
	// 异常输入必须报错，供调用方拦下不发
	if _, _, e = Redact(string([]byte{0xff, 0xfe})); e == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
	if _, _, e = Redact(strings.Repeat("a", redactMaxBytes+1)); e == nil {
		t.Fatal("oversized text accepted")
	}
	if _, _, e = Redact("a\x00b"); e == nil {
		t.Fatal("NUL byte accepted")
	}
	// Restore 对空映射与未知占位符原样保留
	if got := Restore("[手机号_9]", nil); got != "[手机号_9]" {
		t.Fatalf("restore unknown changed: %s", got)
	}
}

func redactCall(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/redact", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	redactMiddleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestRedactMiddleware(t *testing.T) {
	w := redactCall(t, `{"action":"mask","text":"手机13812345678"}`)
	if w.Code != 200 {
		t.Fatalf("mask: %d %s", w.Code, w.Body)
	}
	var masked struct {
		Masked  string            `json:"masked"`
		Mapping map[string]string `json:"mapping"`
		Count   int               `json:"count"`
	}
	if json.Unmarshal(w.Body.Bytes(), &masked) != nil || masked.Masked != "手机[手机号_1]" ||
		masked.Count != 1 || masked.Mapping["[手机号_1]"] != "13812345678" {
		t.Fatalf("bad mask body %s", w.Body)
	}
	body, _ := json.Marshal(map[string]any{"action": "restore", "text": masked.Masked, "mapping": masked.Mapping})
	w = redactCall(t, string(body))
	var restored struct {
		Text string `json:"text"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &restored) != nil || restored.Text != "手机13812345678" {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{
		`{"action":"mask","text":"x","mapping":{"[手机号_1]":"1"}}`,
		`{"action":"restore","text":"x","mapping":{"not-a-placeholder":"1"}}`,
		`{"action":"mask","text":"x","unknown":1}`,
		`{"action":"nope","text":"x"}`,
	} {
		if w = redactCall(t, bad); w.Code != 400 {
			t.Fatalf("invalid accepted %s: %d", bad, w.Code)
		}
	}
}
