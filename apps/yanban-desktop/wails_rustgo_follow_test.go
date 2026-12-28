package main

// Rust→Go 收尾接线二测试：follow_recommend_generate 真生成链、
// personal context 注入聊天主链（共享记忆只注一次）、builtin packs
// coding directive 条件注入与 ECC 常驻去重。本地模型用 fake 注入
// 真跑组装/清洗/抑制逻辑；模型未就绪路径用真 manager（空目录）
// 验证如实报错，不伪造建议。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type followFakeModel struct {
	warmErr    error
	predictErr error
	output     string
	delay      time.Duration
	gotPrompt  string
	gotTier    string
}

func (f *followFakeModel) syncTier(tier string) error { f.gotTier = tier; return nil }
func (f *followFakeModel) warmEngine() error          { return f.warmErr }
func (f *followFakeModel) predict(prompt string) (string, error) {
	f.gotPrompt = prompt
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	return f.output, f.predictErr
}

func followTestService(t *testing.T, mutate func(*settings)) (*ecosystemService, string) {
	t.Helper()
	dir := t.TempDir()
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	v := settings{}
	normalizeSettings(&v)
	if mutate != nil {
		mutate(&v)
	}
	if err := prefs.write(v); err != nil {
		t.Fatal(err)
	}
	return &ecosystemService{path: filepath.Join(dir, "ecosystem-state.json"), prefs: prefs}, dir
}

func followGenerate(t *testing.T, svc *ecosystemService, params string) map[string]any {
	t.Helper()
	result, handled, err := svc.action("desktop", "follow_recommend_generate", json.RawMessage(params))
	if !handled || err != nil {
		t.Fatalf("follow_recommend_generate 未处理/报错：handled=%v err=%v", handled, err)
	}
	return result.(map[string]any)
}

const followRounds = `{"rounds":[{"role":"user","text":"地下水氟怎么测"},{"role":"assistant","text":"可用离子色谱法测氟离子浓度"}]}`

func TestRustGoFollowGenerateRealPredict(t *testing.T) {
	svc, _ := followTestService(t, nil)
	fake := &followFakeModel{output: "「把测定步骤整理成清单。」\n多余第二行"}
	svc.followModel = fake
	got := followGenerate(t, svc, followRounds)
	if got["enabled"] != true || got["available"] != true ||
		got["suggestion"] != "把测定步骤整理成清单" || got["tier"] != "2b" {
		t.Fatalf("真生成结果不对：%v", got)
	}
	if !strings.Contains(fake.gotPrompt, "用户：地下水氟怎么测") ||
		!strings.Contains(fake.gotPrompt, "研伴：可用离子色谱法") ||
		!strings.HasSuffix(fake.gotPrompt, "用户会说：") {
		t.Fatalf("predict prompt 组装不对：%q", fake.gotPrompt)
	}
	if fake.gotTier != "2b" {
		t.Fatalf("档位未同步：%q", fake.gotTier)
	}
	// 目录里有本 action（list_actions 可见）。
	found := false
	for _, row := range svc.actions() {
		if row["name"] == "follow_recommend_generate" {
			found = true
		}
	}
	if !found {
		t.Fatal("list_actions 缺 follow_recommend_generate")
	}
}

func TestRustGoFollowGenerateHonestUnavailable(t *testing.T) {
	// 开关关：enabled=false，不调用模型。
	svc, _ := followTestService(t, func(v *settings) {
		off := false
		v.PersFollowRec = &off
	})
	svc.followModel = &followFakeModel{output: "不该出现"}
	if got := followGenerate(t, svc, followRounds); got["enabled"] != false ||
		got["available"] != false || got["suggestion"] != "" {
		t.Fatalf("开关关应如实不可用：%v", got)
	}

	// 轮次不足 / 缺对话标识 / 对话不存在。
	svc, _ = followTestService(t, nil)
	svc.followModel = &followFakeModel{output: "继续讲讲"}
	if got := followGenerate(t, svc, `{"rounds":[{"role":"user","text":"你好"}]}`); got["available"] != false ||
		!strings.Contains(got["reason"].(string), "轮次不足") {
		t.Fatalf("轮次不足应如实报：%v", got)
	}
	if got := followGenerate(t, svc, `{}`); got["available"] != false {
		t.Fatalf("缺对话标识应如实报：%v", got)
	}
	svc.followChat = newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	if got := followGenerate(t, svc, `{"task_id":"0123456789abcdef0123456789abcdef"}`); got["available"] != false ||
		!strings.Contains(got["reason"].(string), "对话不存在") {
		t.Fatalf("对话不存在应如实报：%v", got)
	}

	// 模型未接线 / 预热失败（未下载）/ predict 失败 / 输出不合格。
	svc.followModel = nil
	if got := followGenerate(t, svc, followRounds); got["available"] != false ||
		!strings.Contains(got["reason"].(string), "未接通") {
		t.Fatalf("模型未接线应如实报：%v", got)
	}
	svc.followModel = &followFakeModel{warmErr: errors.New("本地预测模型未下载")}
	if got := followGenerate(t, svc, followRounds); got["available"] != false ||
		got["reason"] != "本地预测模型未下载" || got["suggestion"] != "" {
		t.Fatalf("模型未下载应如实报不伪造：%v", got)
	}
	svc.followModel = &followFakeModel{predictErr: errors.New("本地预测超时")}
	if got := followGenerate(t, svc, followRounds); got["available"] != false ||
		got["reason"] != "本地预测超时" {
		t.Fatalf("predict 失败应如实报：%v", got)
	}
	svc.followModel = &followFakeModel{output: strings.Repeat("长", 31)}
	if got := followGenerate(t, svc, followRounds); got["available"] != false ||
		!strings.Contains(got["reason"].(string), "≤30字") {
		t.Fatalf("超长输出应放弃：%v", got)
	}
}

func TestRustGoFollowGenerateRealManagerNotReady(t *testing.T) {
	// 真 manager + 空目录：模型文件不存在，warm 必须如实报未下载，
	// 证明接的是真 predict 链而不是模板句。
	svc, dir := followTestService(t, nil)
	svc.followModel = followManagerAdapter{manager: newLocalModelManager(dir, "2b", nil)}
	got := followGenerate(t, svc, followRounds)
	if got["available"] != false || got["suggestion"] != "" ||
		!strings.Contains(got["reason"].(string), "未下载") {
		t.Fatalf("真 manager 未就绪应如实报：%v", got)
	}
}

func TestRustGoFollowGenerateFromConversationAndIgnored(t *testing.T) {
	svc, _ := followTestService(t, nil)
	chat := newChatStore(filepath.Join(t.TempDir(), "chat.json"))
	capture := &eccCaptureModel{}
	chat.models["capture"] = capture
	conv, err := chat.createConversation()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chat.performSend(context.Background(),
		chatRequest{ID: conv.ID, Model: "capture", Text: "帮我总结氟的测定方法"}); err != nil {
		t.Fatal(err)
	}
	svc.followChat = chat
	svc.followModel = &followFakeModel{output: "整理成要点清单"}
	got := followGenerate(t, svc, `{"task_id":"`+conv.ID+`"}`)
	if got["available"] != true || got["suggestion"] != "整理成要点清单" {
		t.Fatalf("按会话 id 生成不对：%v", got)
	}
	// 最近被忽略过的建议抑制重复（反馈走真后端 SQLite）。
	if _, handled, err := svc.action("desktop", "follow_recommend_feedback",
		json.RawMessage(`{"task_id":0,"suggestion":"整理成要点清单","adopted":false,"tier":"2b"}`)); !handled || err != nil {
		t.Fatalf("feedback 未处理：%v %v", handled, err)
	}
	got = followGenerate(t, svc, `{"task_id":"`+conv.ID+`"}`)
	if got["available"] != false || !strings.Contains(got["reason"].(string), "已被忽略") {
		t.Fatalf("忽略抑制未生效：%v", got)
	}
}

func TestRustGoFollowGenerateReadonlyAllowed(t *testing.T) {
	svc, _ := followTestService(t, func(v *settings) { v.Permission = permReadonly })
	svc.followModel = &followFakeModel{output: "继续深入讲讲"}
	if got := followGenerate(t, svc, followRounds); got["available"] != true {
		t.Fatalf("只读档应放行本地预测生成：%v", got)
	}
}

// ---------- personal 注入 ----------

func followChatFixture(t *testing.T, mutate func(*settings)) (*chatStore, *eccCaptureModel, string) {
	t.Helper()
	dir := t.TempDir()
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	v := settings{PersStyle: "rigorous", PersCall: "主人", PersName: "小研",
		PersInstruction: "先查后答", PersPersona: "严谨助手人设", LongTermMemory: "研究地下水氟"}
	normalizeSettings(&v)
	if mutate != nil {
		mutate(&v)
	}
	if err := prefs.write(v); err != nil {
		t.Fatal(err)
	}
	chat := newChatStore(filepath.Join(dir, "chat.json"))
	chat.prefs = prefs
	mem := &sharedMemory{path: filepath.Join(dir, "shared-memory.json")}
	if _, _, err := mem.write("desktop", "共享记忆条目甲"); err != nil {
		t.Fatal(err)
	}
	chat.memory = mem
	capture := &eccCaptureModel{}
	chat.models["capture"] = capture
	conv, err := chat.createConversation()
	if err != nil {
		t.Fatal(err)
	}
	return chat, capture, conv.ID
}

func joinedMessages(msgs []chatMessage) string {
	parts := make([]string, len(msgs))
	for i, m := range msgs {
		parts[i] = m.Role + ":" + m.Content
	}
	return strings.Join(parts, "\n---\n")
}

func TestRustGoPersonalInjectedOnChatSend(t *testing.T) {
	chat, capture, id := followChatFixture(t, nil)
	saved, err := chat.performSend(context.Background(), chatRequest{
		ID: id, Model: "capture", Text: "氟含量怎么测", SystemContext: "【专家设定】叠加层标记",
	})
	if err != nil {
		t.Fatal(err)
	}
	sent := joinedMessages(capture.got)
	for _, want := range []string{"严谨助手人设", "称呼用户为「主人」", "你的名字是「小研」",
		"【回复风格：严谨】", "先查后答", "研究地下水氟", "共享记忆条目甲", "叠加层标记"} {
		if !strings.Contains(sent, want) {
			t.Fatalf("模型输入缺 personal 内容 %q：\n%s", want, sent)
		}
	}
	// 共享记忆只注一次（并入 personal 组装，不再单独一份）。
	if n := strings.Count(sent, "共享记忆条目甲"); n != 1 {
		t.Fatalf("共享记忆注入了 %d 次，应只一次", n)
	}
	if n := strings.Count(sent, "yanban-long-term-memory"); n != 2 { // 开+闭标签
		t.Fatalf("长期记忆块应只一份，标签出现 %d 次", n)
	}
	// 顺序：ECC 常驻 → personal → 叠加层 → 用户消息；非代码请求无 directive。
	if !(strings.Index(sent, eccRuleMarker) < strings.Index(sent, "严谨助手人设") &&
		strings.Index(sent, "严谨助手人设") < strings.Index(sent, "叠加层标记") &&
		strings.Index(sent, "叠加层标记") < strings.Index(sent, "氟含量怎么测")) {
		t.Fatalf("注入顺序不对：\n%s", sent)
	}
	if strings.Contains(sent, codingDirectiveMarker) {
		t.Fatal("非代码请求不应注入 coding directive")
	}
	// 落盘历史不含注入内容。
	if strings.Contains(joinedMessages(saved.Messages), "严谨助手人设") {
		t.Fatal("personal 上下文不该落盘进会话历史")
	}
}

func TestRustGoPersonalMemLocalOffAndRedaction(t *testing.T) {
	chat, capture, id := followChatFixture(t, func(v *settings) {
		off := false
		v.MemLocal = &off
		v.PersInstruction = "联系电话13812345678先查后答"
	})
	if _, err := chat.performSend(context.Background(),
		chatRequest{ID: id, Model: "capture", Text: "你好"}); err != nil {
		t.Fatal(err)
	}
	sent := joinedMessages(capture.got)
	if strings.Contains(sent, "共享记忆条目甲") {
		t.Fatal("mem_local=false 时共享记忆不应注入")
	}
	if !strings.Contains(sent, "严谨助手人设") || !strings.Contains(sent, "研究地下水氟") {
		t.Fatalf("mem_local=false 不应影响 personal 其余部分：\n%s", sent)
	}
	// personal 含用户数据，必须脱敏后才发模型。
	if strings.Contains(sent, "13812345678") || !strings.Contains(sent, "[手机号_1]") {
		t.Fatalf("personal 指令未脱敏：\n%s", sent)
	}
}

func TestRustGoPersonalBudgetTruncation(t *testing.T) {
	chat, capture, id := followChatFixture(t, func(v *settings) {
		v.LongTermMemory = strings.Repeat("记", 4000)
		v.PersPersona = strings.Repeat("人", 500)
		v.PersInstruction = strings.Repeat("令", 300)
	})
	// 窗口 3000 → 预算 max(2000, 3000-base-750)=2000，记忆先截。
	chat.contextWindowFor = func(string) int { return 3000 }
	if _, err := chat.performSend(context.Background(),
		chatRequest{ID: id, Model: "capture", Text: "你好"}); err != nil {
		t.Fatal(err)
	}
	sent := joinedMessages(capture.got)
	if !strings.Contains(sent, strings.Repeat("令", 300)) {
		t.Fatal("预算截断时用户指令必须完整保留")
	}
	if strings.Contains(sent, strings.Repeat("记", 4000)) || !strings.Contains(sent, "已截断") {
		t.Fatal("长期记忆应按预算截断并标注")
	}
	if strings.Contains(sent, "共享记忆条目甲") {
		t.Fatal("超预算时本地（共享）记忆应先整段丢弃")
	}
}

func TestRustGoPersonalPrefsNilFallback(t *testing.T) {
	// prefs 未接线（夹具）：personal 不注入，共享记忆走原路径只注一次。
	dir := t.TempDir()
	chat := newChatStore(filepath.Join(dir, "chat.json"))
	mem := &sharedMemory{path: filepath.Join(dir, "shared-memory.json")}
	if _, _, err := mem.write("desktop", "共享记忆条目甲"); err != nil {
		t.Fatal(err)
	}
	chat.memory = mem
	msgs, _, err := chat.modelInputMessages([]chatMessage{{Role: "user", Content: "还记得我吗"}}, nil)
	if err != nil || len(msgs) != 2 || !strings.Contains(msgs[0].Content, "共享记忆条目甲") ||
		strings.Contains(msgs[0].Content, "yanban-persona") {
		t.Fatalf("prefs nil 回退不对：%v %v", msgs, err)
	}
}

// ---------- coding directive 条件注入 ----------

func TestRustGoCodingDirectiveConditionalAndECCdedup(t *testing.T) {
	chat, capture, id := followChatFixture(t, nil)
	if _, err := chat.performSend(context.Background(),
		chatRequest{ID: id, Model: "capture", Text: "帮我写代码修复这个 bug"}); err != nil {
		t.Fatal(err)
	}
	sent := joinedMessages(capture.got)
	if !strings.Contains(sent, codingDirectiveMarker) {
		t.Fatalf("代码类请求应注入 merged directive：\n%.500s", sent)
	}
	// ECC 去重：常驻三条在，ecc pack 全文不在（以 pack 技能名标头判定）。
	if !strings.Contains(sent, eccRuleMarker) || !strings.Contains(sent, "安全审查（常驻）") {
		t.Fatal("ECC 常驻规则应仍在")
	}
	skills, err := builtinPackSkills()
	if err != nil {
		t.Fatal(err)
	}
	for _, sk := range skills {
		if strings.HasPrefix(sk.ID, "ecc-") && strings.Contains(sent, "【"+sk.Name+"】") {
			t.Fatalf("ecc pack 全文 %s 与常驻规则重复注入", sk.ID)
		}
	}
	// Superpowers/Ponytail 段在；using-superpowers 不每轮注入。
	if !strings.Contains(sent, "ponytail") && !strings.Contains(sent, "Ponytail") {
		t.Fatal("directive 缺 Ponytail 段")
	}
	using := builtinPacksUsingSuperpowersInstruction()
	if using != "" && strings.Contains(sent, using) {
		t.Fatal("using-superpowers 不应每轮全量注入")
	}
	// 顺序：ECC → directive → personal。
	if !(strings.Index(sent, eccRuleMarker) < strings.Index(sent, codingDirectiveMarker) &&
		strings.Index(sent, codingDirectiveMarker) < strings.Index(sent, "严谨助手人设")) {
		t.Fatal("directive 应在 ECC 之后、personal 之前")
	}
	if n := len([]rune(chat.codingDirectiveForPrompt("写代码", nil))); n > 8000 {
		t.Fatalf("directive 超预算：%d rune", n)
	}
	// 意图选段：bug 轮带 debugging、不带 brainstorming；设计轮反之。
	bugD := chat.codingDirectiveForPrompt("修复这个 bug 报错", nil)
	designD := chat.codingDirectiveForPrompt("设计一个新功能方案", nil)
	skills2, _ := builtinPackSkills()
	nameOf := func(id string) string {
		for _, sk := range skills2 {
			if sk.ID == id {
				return "【" + sk.Name + "】"
			}
		}
		return ""
	}
	if !strings.Contains(bugD, nameOf("superpowers-systematic-debugging")) ||
		strings.Contains(bugD, nameOf("superpowers-brainstorming")) {
		t.Fatal("bug 轮选段不对")
	}
	if !strings.Contains(designD, nameOf("superpowers-brainstorming")) ||
		strings.Contains(designD, nameOf("superpowers-systematic-debugging")) {
		t.Fatal("设计轮选段不对")
	}

	// 重复注入不叠加；已选技能不重复；停用技能剔除。
	msgs := chat.injectCodingDirective("写代码", capture.got)
	if strings.Count(joinedMessages(msgs), codingDirectiveMarker) != 1 {
		t.Fatal("directive 重复注入叠加了")
	}
	existing := []chatMessage{{Role: "system", Content: "【技能 ponytail】已选正文"}}
	d := chat.codingDirectiveForPrompt("写代码", existing)
	if strings.Contains(d, "【技能 ponytail】") || strings.Count(d, "ponytail") > 2 {
		// ponytail 全文段标头形如【Ponytail...】，已选时应整段剔除；
		// 其余段提及 ponytail 一词可接受，这里只查段标头缺失。
		for _, sk := range skills {
			if sk.ID == "ponytail" && strings.Contains(d, "【"+sk.Name+"】") {
				t.Fatal("已显式选入的 ponytail 在 directive 里重复")
			}
		}
	}
	if chat.codingDirectiveForPrompt("今天天气怎么样", nil) != "" {
		t.Fatal("闲聊不应注入 directive")
	}
}

func TestRustGoCodingDirectiveSkillPolicyDisabled(t *testing.T) {
	dir := t.TempDir()
	eco := newEcosystemService(dir, nil, nil, nil, nil)
	eco.mu.Lock()
	st := emptyEcosystemState()
	st.SkillPolicy.Disabled = []string{"ponytail", "superpowers-brainstorming"}
	err := eco.saveStateLocked(st)
	eco.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	chat := newChatStore(filepath.Join(dir, "chat.json"))
	chat.ecosystem = eco
	d := chat.codingDirectiveForPrompt("帮我重构这个函数", nil)
	if d == "" {
		t.Fatal("代码请求应有 directive")
	}
	skills, _ := builtinPackSkills()
	for _, sk := range skills {
		if (sk.ID == "ponytail" || sk.ID == "superpowers-brainstorming") &&
			strings.Contains(d, "【"+sk.Name+"】") {
			t.Fatalf("被停用的 %s 仍在 directive 里", sk.ID)
		}
	}
}

type followStreamCapture struct{ got []chatMessage }

func (m *followStreamCapture) reply(context.Context, []chatMessage) (string, error) {
	return "", errors.New("must stream")
}
func (m *followStreamCapture) stream(_ context.Context, messages []chatMessage, emit func(string) error) error {
	m.got = messages
	return emit("好")
}

func TestRustGoPersonalAndDirectiveOnStreamPath(t *testing.T) {
	chat, _, id := followChatFixture(t, nil)
	stream := &followStreamCapture{}
	chat.models["stream-capture"] = stream
	body, _ := json.Marshal(chatRequest{Action: "stream", ID: id, Model: "stream-capture", Text: "帮我重构这个函数"})
	r := httptest.NewRequest("POST", "/migration/chat", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	chat.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("stream: %d %s", w.Code, w.Body)
	}
	sent := joinedMessages(stream.got)
	for _, want := range []string{eccRuleMarker, codingDirectiveMarker, "严谨助手人设", "共享记忆条目甲"} {
		if !strings.Contains(sent, want) {
			t.Fatalf("stream 路径缺注入 %q", want)
		}
	}
	if n := strings.Count(sent, "共享记忆条目甲"); n != 1 {
		t.Fatalf("stream 路径共享记忆注入 %d 次", n)
	}
}
