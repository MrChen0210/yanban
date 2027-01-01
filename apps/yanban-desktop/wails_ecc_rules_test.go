package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ECC 内置规则：默认全开、注入 system、逐条可关、旧存档/旧客户端不冲开关。

type eccCaptureModel struct{ got []chatMessage }

func (m *eccCaptureModel) reply(_ context.Context, messages []chatMessage) (string, error) {
	m.got = messages
	return "好", nil
}

func eccPrefs(t *testing.T, body string) *preferences {
	t.Helper()
	path := filepath.Join(t.TempDir(), "preferences.json")
	if body != "" {
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	return &preferences{path: path}
}

func TestECCDefaultOnAndInjected(t *testing.T) {
	// 无存档、旧存档（无 ecc 字段）、未接线（nil）三种情况都默认全开。
	for name, prefs := range map[string]*preferences{
		"no-file":  eccPrefs(t, ""),
		"old-file": eccPrefs(t, `{"appearance":"dark","font_scale":5}`),
		"nil":      nil,
	} {
		out := injectECCRules(prefs, []chatMessage{{"user", "你好"}})
		if len(out) != 2 || out[0].Role != "system" || out[1].Content != "你好" {
			t.Fatalf("%s: 未注入 system 规则: %+v", name, out)
		}
		for _, want := range []string{eccRuleMarker, "安全审查", "持续学习", "研究优先",
			"密钥绝不硬编码", "参数化", "instinct", "先查现成方案"} {
			if !strings.Contains(out[0].Content, want) {
				t.Fatalf("%s: 规则缺 %q", name, want)
			}
		}
		// 重复注入不叠加。
		if again := injectECCRules(prefs, out); len(again) != 2 {
			t.Fatalf("%s: 重复注入叠加了: %d 条", name, len(again))
		}
	}
}

func TestECCPerRuleSwitch(t *testing.T) {
	prefs := eccPrefs(t, `{"appearance":"system","font_scale":3,`+
		`"ecc_security_review":false,"ecc_continuous_learning":true,"ecc_research_first":false}`)
	text := eccRuleText(prefs)
	if strings.Contains(text, "安全审查（常驻）") || strings.Contains(text, "研究优先（常驻）") ||
		!strings.Contains(text, "持续学习（常驻）") {
		t.Fatalf("逐条开关不生效: %s", text)
	}
	allOff := eccPrefs(t, `{"appearance":"system","font_scale":3,`+
		`"ecc_security_review":false,"ecc_continuous_learning":false,"ecc_research_first":false}`)
	in := []chatMessage{{"user", "你好"}}
	if out := injectECCRules(allOff, in); len(out) != 1 || eccPromptPrefix(allOff) != "" {
		t.Fatalf("全关后仍注入: %+v", out)
	}
}

func TestECCPreferencesRoundTripAndLegacyPut(t *testing.T) {
	prefs := eccPrefs(t, "")
	// GET 默认明确返回三条开启，设置页不用猜。
	got := call(t, prefs, "GET", "", 200)
	for _, field := range []string{`"ecc_security_review":true`,
		`"ecc_continuous_learning":true`, `"ecc_research_first":true`} {
		if !strings.Contains(got, field) {
			t.Fatalf("GET 缺默认开启 %s: %s", field, got)
		}
	}
	// 关掉安全审查后，旧客户端只带 appearance/font_scale 的 PUT 不许冲掉。
	call(t, prefs, "PUT", `{"appearance":"dark","font_scale":4,`+
		`"ecc_security_review":false,"ecc_continuous_learning":true,"ecc_research_first":true}`, 200)
	call(t, prefs, "PUT", `{"appearance":"light","font_scale":2}`, 200)
	got = call(t, prefs, "GET", "", 200)
	if !strings.Contains(got, `"appearance":"light"`) ||
		!strings.Contains(got, `"ecc_security_review":false`) {
		t.Fatalf("旧客户端 PUT 冲掉了 ECC 开关: %s", got)
	}
	if s, _, _ := eccEnabled(prefs); s {
		t.Fatal("关掉的安全审查仍生效")
	}
}

func TestECCInjectedOnChatSendPath(t *testing.T) {
	// 主对话 send 全路径：模型收到 system 规则，会话落盘不含规则。
	s := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	s.prefs = eccPrefs(t, "")
	capture := &eccCaptureModel{}
	s.models["capture"] = capture
	c, e := s.createConversation()
	if e != nil {
		t.Fatal(e)
	}
	saved, e := s.performSend(context.Background(),
		chatRequest{ID: c.ID, Model: "capture", Text: "帮我写个接口"})
	if e != nil {
		t.Fatal(e)
	}
	// ECC 常驻在最前；代码类请求另有 coding directive 条件注入、
	// personal 上下文随后（wails_rustgo_follow.go），用户消息在最后。
	joined := ""
	for _, m := range capture.got {
		joined += m.Role + ":" + m.Content + "\n"
	}
	if len(capture.got) < 2 || capture.got[0].Role != "system" ||
		!strings.Contains(capture.got[0].Content, eccRuleMarker) ||
		capture.got[len(capture.got)-1].Content != "帮我写个接口" ||
		!strings.Contains(joined, codingDirectiveMarker) {
		t.Fatalf("模型未收到常驻规则: %+v", capture.got)
	}
	if len(saved.Messages) != 2 || strings.Contains(saved.Messages[0].Content, eccRuleMarker) {
		t.Fatalf("规则不该落盘进会话历史: %+v", saved.Messages)
	}
}

func TestECCInjectedOnExpertPrompt(t *testing.T) {
	s := &expertStore{prefs: eccPrefs(t, ""),
		path: filepath.Join(t.TempDir(), "experts-state.json")}
	body, _ := json.Marshal(expertRequest{Action: "run", ID: builtinExperts[0].ID, Input: "分析氟含量"})
	r := httptest.NewRequest("POST", "/migration/experts", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), eccRuleMarker) {
		t.Fatalf("专家任务未带常驻规则: %d %s", w.Code, w.Body)
	}
}

func TestECCSettingsUIWired(t *testing.T) {
	// 设置 → 智能体三开关与技能页常驻文案必须在真实 UI 文件里，
	// 且开关走 /migration/preferences 真落盘（不是只改界面状态）。
	task6, e := frontend.ReadFile("ui/task6-bridge.js")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"ECC 内置规则", "自动生效",
		"ecc_security_review", "ecc_continuous_learning", "ecc_research_first",
		"bindECCSwitches", "/migration/preferences"} {
		if !strings.Contains(string(task6), want) {
			t.Fatalf("task6-bridge.js 缺 ECC 设置接线 %q", want)
		}
	}
	index, e := frontend.ReadFile("ui/index.html")
	if e != nil {
		t.Fatal(e)
	}
	if strings.Count(string(index), "data-ecc-field") != 3 {
		t.Fatal("index.html 智能体页应有三个 ECC 开关")
	}
	if !strings.Contains(string(index), "以上规则已内置于智能体，每次任务自动生效") {
		t.Fatal("智能体页 ECC 常驻文案缺失")
	}
}
