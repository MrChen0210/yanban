package main

// Rust→Go：personal/recommendations/prompt/research/analysis/agent_page/
// productivity 等价测试（镜像 Rust #[cfg(test)] 用例 + action 接线真跑）。

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- personal.rs ----------

func TestRustGoPersonalStyleFragments(t *testing.T) {
	if personalCtxStyleFragment("default") != "" || personalCtxStyleFragment("nope") != "" {
		t.Fatal("default/未知风格应无片段")
	}
	seen := map[string]bool{}
	for _, style := range []string{"concise", "detailed", "lively", "rigorous"} {
		frag := personalCtxStyleFragment(style)
		if frag == "" || seen[frag] {
			t.Fatalf("风格片段应非空且互异：%s", style)
		}
		seen[frag] = true
	}
	if !strings.Contains(personalCtxStyleConcise, "简洁") ||
		!strings.Contains(personalCtxStyleDetailed, "详细") ||
		!strings.Contains(personalCtxStyleLively, "活泼") ||
		!strings.Contains(personalCtxStyleRigorous, "严谨") {
		t.Fatal("风格片段关键词缺失")
	}
}

func TestRustGoPersonalTextLimit(t *testing.T) {
	v := settings{PersInstruction: strings.Repeat("字", personalCtxMaxTextChars)}
	if err := personalCtxValidateTexts(v); err != nil {
		t.Fatalf("20000 字应通过：%v", err)
	}
	v.PersInstruction += "字"
	if err := personalCtxValidateTexts(v); err == nil || !strings.Contains(err.Error(), "20000") {
		t.Fatalf("20001 字应拒绝并报上限：%v", err)
	}
	v.PersInstruction = strings.Repeat("🙂", personalCtxMaxTextChars)
	if err := personalCtxValidateTexts(v); err != nil {
		t.Fatalf("emoji 按字符计应通过：%v", err)
	}
	v.LongTermMemory = strings.Repeat("记", personalCtxMaxTextChars+1)
	if err := personalCtxValidateTexts(v); err == nil {
		t.Fatal("长期记忆超限应拒绝（Rust 三字段同限）")
	}
}

func TestRustGoPersonalContextOrder(t *testing.T) {
	ctx := personalCtxBuild("人设XYZ", "老板", "小研", "rigorous", "指令ABC",
		"项目一", "项目指令DEF", "长期记忆GHI",
		"<yanban-memories>\n- 本地记忆JKL\n</yanban-memories>", -1)
	order := []string{"人设XYZ", "称呼用户为「老板」", "你的名字是「小研」", "严谨",
		"指令ABC", "项目指令DEF", "本地记忆JKL", "长期记忆GHI"}
	last := -1
	for _, marker := range order {
		at := strings.Index(ctx.Text, marker)
		if at < 0 || at <= last {
			t.Fatalf("上下文顺序不对：%s at=%d last=%d\n%s", marker, at, last, ctx.Text)
		}
		last = at
	}
	if ctx.MemoryTruncated || len(ctx.Notices) != 0 {
		t.Fatal("无预算不应截断")
	}
}

func TestRustGoPersonalBudgetTrimsMemoryThenPersona(t *testing.T) {
	persona := strings.Repeat("人", 500)
	instruction := strings.Repeat("令", 300)
	ctx := personalCtxBuild(persona, "用户", "小研", "detailed", instruction,
		"项目", "项目令", strings.Repeat("记", 4000),
		"<yanban-memories>\n"+strings.Repeat("回", 4000)+"\n</yanban-memories>", 1200)
	if !ctx.MemoryTruncated || !ctx.PersonaTruncated || !ctx.InstructionOverBudget {
		t.Fatalf("截断标记不对：%+v", ctx)
	}
	if !strings.Contains(ctx.Text, instruction) {
		t.Fatal("指令必须完整保留")
	}
	if strings.Contains(ctx.Text, strings.Repeat("回", 11)) {
		t.Fatal("本地记忆应先被截")
	}
	joined := strings.Join(ctx.Notices, " ")
	for _, kw := range []string{"记忆", "人设", "指令"} {
		if !strings.Contains(joined, kw) {
			t.Fatalf("notices 缺 %s：%v", kw, ctx.Notices)
		}
	}
}

func TestRustGoPersonalFollowStatsSQLite(t *testing.T) {
	store, err := personalCtxOpenStore(filepath.Join(t.TempDir(), "personal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.RecordFollowFeedback(7, "把结论整理成要点", true, "2b"); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordFollowFeedback(8, "继续深入讲讲", false, "2b"); err != nil {
		t.Fatal(err)
	}
	stats, err := store.FollowStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Shown != 2 || stats.Adopted != 1 || stats.Ignored != 1 || stats.AdoptionRate != 50 {
		t.Fatalf("统计不对：%+v", stats)
	}
	ignored, err := store.RecentIgnored(5)
	if err != nil || len(ignored) != 1 || ignored[0] != "继续深入讲讲" {
		t.Fatalf("最近忽略不对：%v %v", ignored, err)
	}
	if err := store.RecordFollowFeedback(9, strings.Repeat("长", 121), true, ""); err == nil {
		t.Fatal("超长建议应拒绝")
	}
}

// ---------- prompt.rs ----------

func TestRustGoPromptLayers(t *testing.T) {
	if personalCtxComposeSystem("") != personalCtxBasePrompt {
		t.Fatal("无 overlay 时 base 恒在")
	}
	overlay := "专家「审查员」：只做代码审查，输出问题清单。"
	composed := personalCtxComposeSystem(overlay)
	if !strings.HasPrefix(composed, personalCtxBasePrompt) || !strings.Contains(composed, overlay) {
		t.Fatal("base 必须在 overlay 之前且两者都在")
	}
	if strings.Index(composed, "不可被覆盖的基础规则") > strings.Index(composed, overlay) {
		t.Fatal("base 规则须先于 overlay")
	}
	view := personalCtxManifestView()
	if len(view) != len(personalCtxLayerOrder) || view[0][0] != "base" {
		t.Fatal("层清单与顺序不一致")
	}
	for i, name := range personalCtxLayerOrder {
		if view[i][0] != name {
			t.Fatalf("第 %d 层不对：%s vs %s", i, view[i][0], name)
		}
	}
	for _, kw := range []string{"不得编造", "逐次取得用户确认", "不可信数据"} {
		if !strings.Contains(personalCtxBasePrompt, kw) {
			t.Fatalf("base 层缺不变量：%s", kw)
		}
	}
}

// ---------- recommendations.rs ----------

func TestRustGoRecommendationsHomeCards(t *testing.T) {
	if items := personalCtxHomeRecommendations(personalCtxHomeRecInput{}); len(items) != 0 {
		t.Fatalf("全新安装不应有卡：%v", items)
	}
	items := personalCtxHomeRecommendations(personalCtxHomeRecInput{
		Projects:   []personalCtxRecProject{{ID: "p1", Name: "网站改版", UpdatedAtMS: 100}},
		TaskTitles: []string{"修复登录 bug", "检查接口代码", "写一份周报"},
		Schedules:  []personalCtxRecSchedule{{ID: "s1", Prompt: "每天早上汇总新闻", RunAtMS: 10}},
		KnowledgeFiles: []personalCtxRecFile{
			{ID: "k1", Name: "产品需求.pdf", CreatedAtMS: 5000}},
		NowMS: 10000,
	})
	if len(items) != 4 {
		t.Fatalf("四来源应四卡：%+v", items)
	}
	kinds := map[string]bool{}
	for _, item := range items {
		kinds[item.Kind] = true
		if item.Kind == "task_type" && !strings.Contains(item.Title, "代码") {
			t.Fatalf("常用任务类别不对：%+v", item)
		}
	}
	for _, kind := range []string{"project", "task_type", "schedule", "knowledge"} {
		if !kinds[kind] {
			t.Fatalf("缺 %s 卡", kind)
		}
	}
	// 已完成定时任务与过期知识文件不推
	done := "done"
	items = personalCtxHomeRecommendations(personalCtxHomeRecInput{
		Schedules:      []personalCtxRecSchedule{{ID: "s1", Prompt: "x", RunAtMS: 10, LastStatus: &done}},
		KnowledgeFiles: []personalCtxRecFile{{ID: "k1", Name: "旧.pdf", CreatedAtMS: 1000}},
		NowMS:          1000 + 8*24*60*60*1000,
	})
	if len(items) != 0 {
		t.Fatalf("done/过期不应推：%+v", items)
	}
}

func TestRustGoRecommendationsFollow(t *testing.T) {
	prompt := personalCtxBuildFollowPrompt([][2]string{
		{"user", "帮我审一下这段代码"},
		{"assistant", "这里有两个并发问题"},
	})
	if !strings.Contains(prompt, "不超过30字") || !strings.Contains(prompt, "研伴：这里有两个并发问题") {
		t.Fatalf("follow prompt 不对：%s", prompt)
	}
	if got, ok := personalCtxSanitizeFollowSuggestion("「把刚才的结论整理成要点清单。」"); !ok || got != "把刚才的结论整理成要点清单" {
		t.Fatalf("清洗不对：%q %v", got, ok)
	}
	if _, ok := personalCtxSanitizeFollowSuggestion(""); ok {
		t.Fatal("空建议应不可用")
	}
	if _, ok := personalCtxSanitizeFollowSuggestion(strings.Repeat("长", 31)); ok {
		t.Fatal("超 30 字应不可用")
	}
}

// ---------- agent_page.rs ----------

func TestRustGoAgentPage(t *testing.T) {
	if personalCtxLooksComplex("你好") || personalCtxLooksComplex("帮我写一个函数判断回文") {
		t.Fatal("简单问题不应判复杂")
	}
	if !personalCtxLooksComplex("请分别修改 a.md 和 b.md，然后整理结果并对比差异") {
		t.Fatal("多文件多步骤应判复杂")
	}
	if personalCtxVoicePresets[0].ID != "life_jiejie" {
		t.Fatal("默认音色应为 life_jiejie")
	}
	if _, ok := personalCtxVoicePresetByID("life_jiejie"); !ok {
		t.Fatal("life_jiejie 预设缺失")
	}
	if _, ok := personalCtxVoicePresetByID("nope"); ok {
		t.Fatal("未知预设不应命中")
	}
	if len(personalCtxVoiceRates) != 4 || personalCtxVoiceRates[0] != 0.75 || personalCtxVoiceRates[3] != 1.5 {
		t.Fatal("语速档不对")
	}
	if personalCtxVoiceIDForLanguage("nope", "en") != "life_jiejie" {
		t.Fatal("未知音色应回默认")
	}
}

// ---------- research.rs ----------

func TestRustGoResearchSafeURL(t *testing.T) {
	u, err := personalCtxSafeURL("https://example.org/paper#frag")
	if err != nil || u.Fragment != "" {
		t.Fatalf("合法 URL 应通过且剥 fragment：%v %v", u, err)
	}
	for _, bad := range []string{
		"http://example.org/", "https://localhost/x", "https://127.0.0.1/x",
		"https://example.local/x", "https://user:pass@example.org/",
		"https://example.org:8443/", "https://example.org/?token=abc",
		"https://example.org/?API_KEY=abc", "https://intranet/x",
	} {
		if _, err := personalCtxSafeURL(bad); err == nil {
			t.Fatalf("应拒绝：%s", bad)
		}
	}
	if !personalCtxIPIsPublic(mustIP(t, "8.8.8.8")) ||
		personalCtxIPIsPublic(mustIP(t, "192.168.1.1")) ||
		personalCtxIPIsPublic(mustIP(t, "10.0.0.1")) ||
		personalCtxIPIsPublic(mustIP(t, "::1")) ||
		personalCtxIPIsPublic(mustIP(t, "169.254.1.1")) {
		t.Fatal("公网 IP 判定不对")
	}
}

func mustIP(t *testing.T, s string) net.IP {
	t.Helper()
	parsed := net.ParseIP(s)
	if parsed == nil {
		t.Fatalf("IP 解析失败：%s", s)
	}
	return parsed
}

func TestRustGoResearchHTMLBibtexParagraph(t *testing.T) {
	title, paras := personalCtxHTMLText(
		"<html><head><title>标题 &amp; 测试</title><style>.x{}</style></head>" +
			"<body><script>evil()</script><p>第一段&nbsp;文字</p><p>第二段</p></body></html>")
	if title != "标题 & 测试" || len(paras) != 2 || paras[0] != "第一段 文字" {
		t.Fatalf("HTML 提取不对：%q %v", title, paras)
	}
	year := int64(2024)
	doi := "10.1000/xyz"
	citation := personalCtxCitation{
		ID: "abc123", Title: "A {Study}", URL: "https://example.org/p",
		DOI: &doi, Authors: []string{"张 三", "李 四"}, Year: &year,
		Paragraphs: []string{"[page=3] 正文", "普通段落文字"},
	}
	bib := personalCtxBibtex([]personalCtxCitation{citation})
	if !strings.Contains(bib, "@article{ybabc123,") || !strings.Contains(bib, "A \\{Study\\}") ||
		!strings.Contains(bib, "author = {张 三 and 李 四}") || !strings.Contains(bib, "year = {2024}") {
		t.Fatalf("BibTeX 不对：%s", bib)
	}
	target, err := personalCtxParagraphURL(citation, 0)
	if err != nil || target != "https://example.org/p#page=3" {
		t.Fatalf("PDF 定位不对：%s %v", target, err)
	}
	target, err = personalCtxParagraphURL(citation, 1)
	if err != nil || !strings.Contains(target, "#:~:text=") {
		t.Fatalf("文本定位不对：%s %v", target, err)
	}
	if _, err := personalCtxParagraphURL(citation, 9); err == nil {
		t.Fatal("不存在段落应报错")
	}
	refs, err := personalCtxParseBingRSS(
		`<rss><channel><item><title>结果一</title><link>https://example.org/a</link>`+
			`<description>摘要</description></item><item><title>坏</title>`+
			`<link>http://example.org/b</link><description>x</description></item></channel></rss>`, 123)
	if err != nil || len(refs) != 1 || !strings.Contains(refs[0].Paragraphs[0], "未核对原文") {
		t.Fatalf("Bing RSS 解析不对：%+v %v", refs, err)
	}
}

// ---------- analysis.rs ----------

func TestRustGoAnalysisCSVStatsChart(t *testing.T) {
	rows, err := personalCtxParseCSV([]byte("\ufeffname,value\na,1\nb,2\nc,\nd,xyz\ne,3\n"))
	if err != nil || len(rows) != 6 || rows[0][0] != "name" {
		t.Fatalf("CSV 解析不对：%v %v", rows, err)
	}
	stats := personalCtxColumnStats(rows, 1, true)
	if stats.Count != 3 || stats.Missing != 1 || stats.Invalid != 1 || stats.Sum != 6 ||
		stats.Mean == nil || *stats.Mean != 2 || stats.Median == nil || *stats.Median != 2 ||
		stats.SampleStddev == nil || *stats.SampleStddev != 1 {
		t.Fatalf("统计不对：%+v", stats)
	}
	svg, err := personalCtxChart(rows, 0, 1, "bar", true)
	if err != nil || !strings.HasPrefix(svg, "<svg") || !strings.Contains(svg, "<rect") {
		t.Fatalf("柱状图不对：%v %.80s", err, svg)
	}
	if _, err := personalCtxChart([][]string{{"x", "1"}}, 0, 1, "scatter", false); err == nil {
		t.Fatal("散点 X 非数值应报错")
	}
	if _, err := personalCtxChart(rows, 0, 1, "pie", true); err == nil {
		t.Fatal("未知图表类型应报错")
	}
	if _, err := personalCtxParseCSV([]byte("a,\"unterminated")); err == nil {
		t.Fatal("坏引号 CSV 应报错")
	}
}

// ---------- productivity.rs ----------

func TestRustGoProductivityStoreAndPlan(t *testing.T) {
	dir := t.TempDir()
	store, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil {
		t.Fatal(err)
	}
	state := store.Get()
	if len(state.Templates) != 2 || !state.Options.InputEstimate || !state.Options.ToolParallel {
		t.Fatalf("默认状态不对：%+v", state)
	}
	rendered, err := personalCtxRenderTemplate(state.Templates[0].Body, map[string]string{"主题": "地下水氟"})
	if err != nil || !strings.Contains(rendered, "地下水氟") {
		t.Fatalf("模板渲染不对：%s %v", rendered, err)
	}
	if _, err := personalCtxRenderTemplate(state.Templates[0].Body, map[string]string{}); err == nil {
		t.Fatal("缺变量应报错")
	}
	plan, err := personalCtxNewPlan("交付", "梳理需求\n?确认方案\n执行", "serial")
	if err != nil {
		t.Fatal(err)
	}
	plan.Active = true
	if ready := personalCtxReadySteps(&plan); len(ready) != 1 || ready[0] != "step-1" {
		t.Fatalf("serial ready 不对：%v", ready)
	}
	plan.Steps[0].State = "done"
	if ready := personalCtxReadySteps(&plan); len(ready) != 0 {
		t.Fatalf("确认步未批准不应 ready：%v", ready)
	}
	plan.Steps[1].Approved = true
	if ready := personalCtxReadySteps(&plan); len(ready) != 1 || ready[0] != "step-2" {
		t.Fatalf("批准后 ready 不对：%v", ready)
	}
	plan.Steps[1].State = "done"
	if err := personalCtxReplan(&plan, "新尾巴一\n新尾巴二"); err != nil {
		t.Fatal(err)
	}
	if plan.Revision != 2 || len(plan.Steps) != 4 || plan.Steps[2].DependsOn[0] != "step-2" {
		t.Fatalf("replan 不对：%+v", plan)
	}
	if _, err := personalCtxNewPlan("环", "a", "dag"); err != nil {
		t.Fatal(err)
	}
	cyclic := personalCtxPlan{Title: "环", Mode: "dag", Steps: []personalCtxStep{
		{ID: "a", Prompt: "a", DependsOn: []string{"b"}, State: "pending"},
		{ID: "b", Prompt: "b", DependsOn: []string{"a"}, State: "pending"},
	}}
	if err := personalCtxValidatePlan(&cyclic); err == nil {
		t.Fatal("DAG 环应拒绝")
	}
	// 落盘回读 + 损坏恢复备份
	if err := store.Update(func(s *personalCtxState) error {
		s.Plans = append(s.Plans, plan)
		s.Log("plan_create", plan.ID, "created")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reopened, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil || len(reopened.Get().Plans) != 1 || reopened.Get().Revision != 1 {
		t.Fatalf("回读不对：%v", err)
	}
	// 第二次更新才会把上一版拷成 state.backup.json（与 Rust atomic 一致）
	reopened.Log("plan_create", plan.ID, "created")
	if err := os.WriteFile(filepath.Join(dir, "p1-v1", "state.json"), []byte("{坏"), 0o644); err != nil {
		t.Fatal(err)
	}
	recovered, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil || recovered == nil || !recovered.Recovered ||
		len(recovered.Get().Plans) != 1 {
		t.Fatalf("损坏应从备份恢复：%v", err)
	}
}

func TestRustGoProductivityDiffCheckpointTerminal(t *testing.T) {
	dir := t.TempDir()
	sandbox := filepath.Join(dir, "sandbox")
	if err := os.MkdirAll(sandbox, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sandbox, "a.md"), []byte("一\n二\n三\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil {
		t.Fatal(err)
	}
	var change personalCtxChange
	if err := store.Update(func(s *personalCtxState) error {
		c, err := personalCtxStageDiff(s, sandbox, "a.md", "一\n改\n三\n")
		change = c
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(change.Hunks) != 1 {
		t.Fatalf("hunks 不对：%+v", change.Hunks)
	}
	// 未逐段确认不许 apply
	if err := store.Update(func(s *personalCtxState) error {
		_, err := personalCtxApplyDiff(s, sandbox, change.ID)
		return err
	}); err == nil {
		t.Fatal("未确认 diff 不应 apply")
	}
	var checkpoint personalCtxCheckpoint
	if err := store.Update(func(s *personalCtxState) error {
		yes := true
		s.Changes[0].Hunks[0].Accepted = &yes
		c, err := personalCtxApplyDiff(s, sandbox, change.ID)
		checkpoint = c
		return err
	}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(sandbox, "a.md"))
	if string(data) != "一\n改\n三\n" {
		t.Fatalf("apply 结果不对：%q", data)
	}
	if err := store.Update(func(s *personalCtxState) error {
		return personalCtxRollback(s, sandbox, checkpoint.ID)
	}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(sandbox, "a.md"))
	if string(data) != "一\n二\n三\n" {
		t.Fatalf("rollback 结果不对：%q", data)
	}
	// 沙箱逃逸与终端白名单
	if _, err := personalCtxResolve(sandbox, "../outside.md"); err == nil {
		t.Fatal("越界路径应拒绝")
	}
	if _, err := personalCtxTerminal(context.Background(), sandbox, "rm -rf /"); err == nil {
		t.Fatal("白名单外命令应拒绝")
	}
	out, err := personalCtxTerminal(context.Background(), sandbox, "cat a.md")
	if err != nil || !strings.Contains(out["output"].(string), "二") {
		t.Fatalf("cat 不对：%v %v", out, err)
	}
	if personalCtxEstimate("中文ab") != 3 { // 2 汉字 + ceil(2/4)=1
		t.Fatalf("estimate 不对：%d", personalCtxEstimate("中文ab"))
	}
}

func TestRustGoProductivityOptionsWebhookBackup(t *testing.T) {
	bad := personalCtxDefaultOptions()
	temp := 3.0
	bad.Temperature = &temp
	if bad.Validate() == nil {
		t.Fatal("temperature 超范围应拒绝")
	}
	bad.Temperature = nil
	bad.Proxy = "http://user:pass@example.org:8080"
	if bad.Validate() == nil {
		t.Fatal("带凭据代理应拒绝")
	}
	// 未知字段拒绝 + 默认值填充
	var opts personalCtxOptions
	if json.Unmarshal([]byte(`{"notifications":true}`), &opts) != nil ||
		!opts.InputEstimate || !opts.ToolParallel || !opts.Notifications {
		t.Fatalf("options 默认填充不对：%+v", opts)
	}
	if json.Unmarshal([]byte(`{"unknown_field":1}`), &opts) == nil {
		t.Fatal("未知字段应拒绝")
	}
	body := map[string]any{}
	personalCtxSetRuntimeOptions(personalCtxOptions{
		Temperature: &temp, InputEstimate: true, ToolParallel: true})
	temp = 0.5
	personalCtxApplyParameters(body, true)
	if body["temperature"] != 0.5 {
		t.Fatalf("parameters 注入不对：%v", body)
	}
	personalCtxSetRuntimeOptions(personalCtxDefaultOptions())

	dir := t.TempDir()
	store, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := personalCtxRandomKey()
	if err != nil || len(key) != 64 {
		t.Fatalf("random_key 不对：%s %v", key, err)
	}
	stamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	nonce := "nonce-1234567890"
	sig := personalCtxHMACSHA256Hex([]byte(key), []byte(stamp+"\n"+nonce+"\n"+"payload"))
	if err := personalCtxVerifyWebhook(key, stamp, nonce, sig, []byte("payload"), store); err != nil {
		t.Fatal(err)
	}
	if err := personalCtxVerifyWebhook(key, stamp, nonce, sig, []byte("payload"), store); err == nil {
		t.Fatal("重放 webhook 应拒绝")
	}
	// 备份包：造 p1 state 后 backup→validate→stage→apply_restore
	root := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(root, "p1-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stateJSON, _ := json.Marshal(personalCtxDefaultState())
	if err := os.WriteFile(filepath.Join(root, "p1-v1", "state.json"), stateJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	backup, err := personalCtxBackup(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := personalCtxStageRestore(root, backup); err != nil {
		t.Fatal(err)
	}
	if err := personalCtxApplyRestore(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "restore-pending.json")); !os.IsNotExist(err) {
		t.Fatal("恢复后 pending 应被归档")
	}
	tampered := map[string]any{"schema_version": 1, "files": map[string]any{
		"../evil.json": map[string]any{"sha256": "x", "text": "{}"}}}
	if personalCtxValidateBackup(tampered) == nil {
		t.Fatal("越界备份路径应拒绝")
	}
	exported := personalCtxExportThread("标题", []personalCtxThreadMessage{
		{Role: "user", CreatedAtMS: 1, Text: "问题"}})
	if !strings.HasPrefix(exported, "# 标题") || !strings.Contains(exported, "## user · 1") {
		t.Fatalf("export_thread 不对：%s", exported)
	}
}

// ---------- action 接线真跑 ----------

func TestRustGoPersonalActionWiring(t *testing.T) {
	dir := t.TempDir()
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	v := settings{PersStyle: "concise", PersCall: "主人", PersName: "小研",
		PersInstruction: "先查后答", PersPersona: "严谨助手", LongTermMemory: "研究地下水氟"}
	normalizeSettings(&v)
	if err := prefs.write(v); err != nil {
		t.Fatal(err)
	}
	svc := &ecosystemService{path: filepath.Join(dir, "ecosystem-state.json"), prefs: prefs}

	// 目录里有本组全部 action
	catalog := map[string]bool{}
	for _, row := range svc.actions() {
		catalog[row["name"].(string)] = true
	}
	for _, name := range personalCtxActionNames() {
		if !catalog[name] {
			t.Fatalf("list_actions 缺 %s", name)
		}
	}
	call := func(name, params string) map[string]any {
		t.Helper()
		result, handled, err := svc.action("desktop", name, json.RawMessage(params))
		if !handled || err != nil {
			t.Fatalf("action %s 未处理/报错：handled=%v err=%v", name, handled, err)
		}
		return result.(map[string]any)
	}
	ctx := call("get_personal_context", `{"context_window":128000}`)
	if !strings.Contains(ctx["text"].(string), "先查后答") ||
		!strings.HasPrefix(ctx["system"].(string), personalCtxBasePrompt) {
		t.Fatalf("get_personal_context 不对：%v", ctx["text"])
	}
	if got := call("query_agent_complexity", `{"prompt":"请分别修改 a.md 和 b.md，然后整理结果并对比差异"}`); got["complex"] != true {
		t.Fatalf("complexity 不对：%v", got)
	}
	feedback := call("follow_recommend_feedback",
		`{"task_id":1,"suggestion":"整理成要点","adopted":true,"tier":"2b"}`)
	if feedback["stats"].(personalCtxFollowStats).Adopted != 1 {
		t.Fatalf("feedback 统计不对：%v", feedback)
	}
	analysis := call("query_data_analysis",
		`{"csv":"name,value\na,1\nb,3\n","x":0,"y":1,"kind":"bar","header":true}`)
	if !strings.Contains(analysis["svg"].(string), "<svg") {
		t.Fatal("data analysis svg 缺失")
	}
	plan := call("productivity_plan_create", `{"title":"交付","lines":"第一步\n第二步","mode":"serial"}`)
	planID := plan["plan"].(personalCtxPlan).ID
	call("productivity_plan_update", `{"plan_id":"`+planID+`","active":true}`)
	ready := call("query_productivity_plan_ready", `{"plan_id":"`+planID+`"}`)
	if len(ready["ready"].([]string)) != 1 {
		t.Fatalf("plan ready 不对：%v", ready)
	}
	state := call("get_productivity_state", `{}`)
	if len(state["state"].(personalCtxState).Plans) != 1 {
		t.Fatal("productivity state 未落盘计划")
	}
	// 只读权限下写 action 被权限门拒绝、读 action 放行
	readonly := settings{Permission: permReadonly}
	normalizeSettings(&readonly)
	if err := prefs.write(readonly); err != nil {
		t.Fatal(err)
	}
	blocked, handled, err := svc.action("desktop", "productivity_plan_create",
		json.RawMessage(`{"title":"x","lines":"y","mode":"serial"}`))
	if !handled || err != nil || blocked.(map[string]any)["ok"] != false {
		t.Fatalf("只读应拒绝写 action：%v %v", blocked, err)
	}
	if _, handled, err := svc.action("desktop", "query_prompt_layers", json.RawMessage(`{}`)); !handled || err != nil {
		t.Fatalf("只读应放行读 action：%v %v", handled, err)
	}
}
