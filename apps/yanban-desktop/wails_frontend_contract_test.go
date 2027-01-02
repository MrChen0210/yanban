package main

import (
	"os"
	"strings"
	"testing"
)

// 前端定版（2026-12-27 主人定先改前端）：厂商预设 Alma 卡片、删导入/权限 UI、
// 模型/用量点击有即时反馈、设备页不重复扫码且已登录显已连接；
// 引导页原版双栏（左账号密码、右微信扫码），微信登录后绑邮箱+验证码+密码。防回退。
func TestFrontendContract(t *testing.T) {
	read := func(file string) string {
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		return string(body)
	}
	index := read("ui/index.html")
	for _, want := range []string{
		"已连接", "无需重新登录", "小程序还没做好，先不开放扫码",
		`aria-haspopup="dialog"`, "正在读取桌面登录状态",
		"微信扫码登录", `id="loginQr"`, `id="loginEmailPanel"`,
		`id="bindEmail"`, `id="bindCode"`, `id="bindPassword"`,
		"保存并继续", "微信登录后需绑定邮箱并设置密码",
		// 左下角菜单：登录/设置 + 2027-01-02 更新中心入口（检查更新菜单项与红点/版本号）；
		// 用量保持原图独立按钮，旧更新箭头由 update.js 隐藏
		`id="setLoginItem"`, `data-set-action="login"`, `data-set-action="settings"`,
		`class="usage-btn" id="usageBtn" aria-haspopup="dialog"`, `class="update-btn" id="updateBtn"`,
		`id="updateCenterMenuItem"`, `data-set-action="update"`, `id="updMenuDot"`, `id="updMenuVer"`,
		`plugin-hub-plus.js`, `src="update.js`,
		"loginItem.hidden=logged", "renderAccountMenu", "#usageBtn,#updateBtn",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	for _, stale := range []string{`data-set-action="account"`, `data-set-action="auth"`, `id="setHeadName"`, `data-set-action="usage"`, `id="setUpdateHint"`, `id="usageBtn" hidden`} {
		if strings.Contains(index, stale) {
			t.Errorf("index.html stale account-menu entry %q", stale)
		}
	}
	for _, stale := range []string{"导入对话", "接口权限开关已删"} {
		// 注释里可提已删，界面文案不得再出现入口；导入对话只许出现在已删注释中
		if stale == "导入对话" && strings.Count(index, stale) > 1 {
			t.Errorf("index.html still contains import-dialog entry")
		}
	}
	usage := read("ui/usage-panel.js")
	for _, want := range []string{"正在读取本机调用记录", "aria-busy", "/migration/usage"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage-panel.js missing %q", want)
		}
	}
	guide := read("ui/wails-guide.js")
	for _, want := range []string{
		"email_code_request", "email_bind", "needs_email_binding",
		"startWechat", "showEmailBind",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("wails-guide.js missing %q", want)
		}
	}
	// 手机全页适配：mobile.css 在 connectors 后、alma-square.css 最后加载
	if !strings.Contains(index, `href="mobile.css"`) ||
		strings.Index(index, `href="mobile.css"`) < strings.Index(index, `href="connectors.css"`) ||
		strings.Index(index, `href="alma-square.css"`) < strings.Index(index, `href="mobile.css"`) {
		t.Errorf("index.html must load mobile.css then alma-square.css last")
	}
	// 全站 Alma 直角细边框（2026-12-27 主人定）：全站直角，模型页 Alma 双栏，功能不变
	alma := read("ui/alma-square.css")
	for _, want := range []string{"全站 Alma 直角细边框层",
		"*,*::before,*::after{border-radius:0!important}",
		"--btn-radius:0px", ".prov-card .prov-left", ".prov-card .prov-row.sel",
		".cp-preset-card.sel", ".composer,.collab-composer",
		".settings-menu .set-item[hidden]"} {
		if !strings.Contains(alma, want) {
			t.Errorf("alma-square.css missing %q", want)
		}
	}
	if !strings.Contains(index, "if(window.innerWidth<=760)$('#sidebar').classList.add('hidden');") {
		t.Errorf("index.html missing mobile sidebar initial hide")
	}
	// 微信码必须正方形：容器与码图都钉 aspect-ratio，手机电脑都不许拉成长方形
	for _, want := range []string{".login-qr{width:212px;height:212px;aspect-ratio:1/1",
		".login-qr img{display:block;width:100%;height:100%;aspect-ratio:1/1;object-fit:contain"} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html missing square wechat qr %q", want)
		}
	}
	mobile := read("ui/mobile.css")
	for _, want := range []string{"@media (max-width:760px)", ".sidebar{position:fixed",
		".plug-inner", ".collab-page", ".settings-modal", ".prov-card", ".login-wrap",
		".login-qr{width:min(188px,72vw);height:auto;aspect-ratio:1/1"} {
		if !strings.Contains(mobile, want) {
			t.Errorf("mobile.css missing %q", want)
		}
	}
	// 引导页 Alma 式直角（2026-12-27 主人定）：三步全直角、双栏宽度恢复
	guideCSS := read("ui/guide-settings.css")
	for _, want := range []string{"Alma 式直角层",
		".login-overlay *,.setup-overlay *{border-radius:0!important}",
		".login-wrap{width:min(840px,100%)}",
		".login-right{padding:34px 36px 36px;background:var(--gs-blue-soft)"} {
		if !strings.Contains(guideCSS, want) {
			t.Errorf("guide-settings.css missing Alma square guide %q", want)
		}
	}
	if strings.Contains(guide, "border-radius:50%") || strings.Contains(guide, "border-radius:10px") {
		t.Errorf("wails-guide.js inline profile form must be square")
	}
	// 全站协调（2026-12-27 主人定）：背景去淡蓝、ClawChat 暖色光效、选项长说明改问号圈
	for _, want := range []string{"全站协调层", "--glow:#D97757", ".yb-help{",
		"border-radius:50%!important", ".yb-help:hover::after", "background:#F7F7F5"} {
		if !strings.Contains(alma, want) {
			t.Errorf("alma-square.css missing coordination %q", want)
		}
	}
	if strings.Contains(alma, "#EEF3FA") || strings.Contains(index, "#EEF3FA") {
		t.Errorf("light-blue background must not return")
	}
	if !strings.Contains(index, `src="help-tips.js`) {
		t.Errorf("index.html must load help-tips.js")
	}
	tips := read("ui/help-tips.js")
	for _, want := range []string{"yb-help", "data-tip", "MutationObserver", "MIN_LEN"} {
		if !strings.Contains(tips, want) {
			t.Errorf("help-tips.js missing %q", want)
		}
	}
	preset := read("ui/custom-provider-ui.js")
	for _, want := range []string{"cp-preset-grid", "ArrowDown", "provider_presets",
		// 自定义模型校验：未选厂商/未填密钥/未勾模型人话提示，换厂商清旧模型
		"请先选择一家厂商", "请填写 API 密钥", "还没有勾选模型", "换厂商后清掉上一家的模型勾选"} {
		if !strings.Contains(preset, want) {
			t.Errorf("custom-provider-ui.js missing %q", want)
		}
	}
	// 前端最后一版定版（2026-12-27 主人定）：令牌统一、筛选真功能
	for _, want := range []string{"前端最后一版定版层", "--accent:#D97757", "::selection"} {
		if !strings.Contains(alma, want) {
			t.Errorf("alma-square.css missing final %q", want)
		}
	}
	if strings.Contains(index, "筛选即将推出") || !strings.Contains(index, "recentFilterMode") {
		t.Errorf("recent filter must be real cycling filter")
	}
}

// 2027-01-02 前端增强契约：协作输入 @提及 图标镜像层与 IME 护栏、WorkBuddy 导入安全预算/已安装白名单过滤。
func TestFrontendMentionMirrorAndWbImportContract(t *testing.T) {
	read := func(file string) string {
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		return string(body)
	}
	index := read("ui/index.html")
	if !strings.Contains(index, `src="collab-mention-polish.js`) || !strings.Contains(index, `src="ime-anchor.js`) {
		t.Errorf("index.html must load collab-mention-polish.js and ime-anchor.js")
	}
	if strings.Index(index, `src="collab-mention-polish.js`) > strings.Index(index, `src="ime-anchor.js`) {
		t.Errorf("ime-anchor.js should load after collab-mention-polish.js")
	}
	mirror := read("ui/collab-mention-polish.js")
	for _, want := range []string{
		"cmx-highlight", "cmx-caret", "cmx-m-txt", "cmx-at-sym",
		"collabInput", "collabSetText", "collabInsertMention", "collabPickAt",
		"caret-color", "compositionstart", "compositionend",
	} {
		if !strings.Contains(mirror, want) {
			t.Errorf("collab-mention-polish.js missing %q", want)
		}
	}
	anchor := read("ui/ime-anchor.js")
	for _, want := range []string{"失锚护栏", "preventScroll", "compositionstart", "selectionStart"} {
		if !strings.Contains(anchor, want) {
			t.Errorf("ime-anchor.js missing %q", want)
		}
	}
	css := read("ui/workbuddy-align.css")
	for _, want := range []string{
		".cmx-highlight", ".cmx-m .cmx-at-sym", ".cmx-m .yb-tico",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("workbuddy-align.css missing %q", want)
		}
	}
	// @ 符号在名称前、图标居中且不再自带分隔字符；顺序不得回退成图标在前
	if strings.Index(mirror, `class="cmx-at-sym">@</span>' + iconHtmlFor`) < 0 {
		t.Errorf("collab-mention-polish.js must render @ before the member icon")
	}
	hub := read("ui/plugin-hub-plus.js")
	for _, want := range []string{
		"ECO_JSON_BYTE_BUDGET", "saveExpertSafe", "installSkillFolderSafe",
		"isWbItemCompleteForImport", "loadWbInstalledWhitelist", "applyWbListFilters",
		"wb-local-state.txt", // read_document 文本直读已安装清单，避免 32KB 请求体限制
	} {
		if !strings.Contains(hub, want) {
			t.Errorf("plugin-hub-plus.js missing %q", want)
		}
	}
	mock := read("ui/preview-mock.js")
	for _, want := range []string{"enforceEcoRoomArgs", "invalid ecosystem action arguments", "WB_MOCK_DAILY_PATH"} {
		if !strings.Contains(mock, want) {
			t.Errorf("preview-mock.js missing %q", want)
		}
	}
}

// 2027-01-02 前端增强契约（第二批）：连接器详情弹窗单一主操作（含已授权停用直接启用）、
// 技能中文标题/说明（内置词表 + SKILL.md frontmatter 渐进增强）与技能浮层展示。
func TestFrontendConnectorDetailAndSkillDisplayContract(t *testing.T) {
	read := func(file string) string {
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		return string(body)
	}
	conn := read("ui/connectors.js")
	for _, want := range []string{
		"openConnectorDetailModal", "cn-link-stage", "cn-modal-close", "cn-detail-actions",
		"plug-modal-cn", "已授权 · 已停用", `data-cn-action="enable"`, `data-cn-action="manage"`,
		"c.authorized && !c.enabled", // 已授权被手动停用：直接启用，不再索要密钥
		"__cnRestoreDetailFocus",
	} {
		if !strings.Contains(conn, want) {
			t.Errorf("connectors.js missing %q", want)
		}
	}
	index := read("ui/index.html")
	for _, want := range []string{
		"classList.remove('plug-modal-cn')",
		"__cnRestoreDetailFocus",
		"window.resolveSkillDisplay",
		"dataset.displayLabel",
		"data-rm-skill",
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	skill := read("ui/skills-repo.js")
	for _, want := range []string{
		"BUILTIN_SKILL_ZH", "window.resolveSkillDisplay", "window.getSkillSourceLabel",
		"parseFrontmatter", "scheduleEnrich", "patchSkillCardDom", "sk-avatar-icon",
		"read_document", "SKILL.md",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("skills-repo.js missing %q", want)
		}
	}
	orch := read("ui/orchestration.js")
	if !strings.Contains(orch, "resolveSkillDisplay") || !strings.Contains(orch, "o.label || o.name") {
		t.Errorf("orchestration.js must render resolved skill labels")
	}
	task := read("ui/wails-task-bridge.js")
	if !strings.Contains(task, "window.resolveSkillDisplay") {
		t.Errorf("wails-task-bridge.js skill recommendations must resolve display names")
	}
	t16 := read("ui/task16-bridge.js")
	if !strings.Contains(t16, "item.label || item.name") {
		t.Errorf("task16-bridge.js recommendation popup must show display names")
	}
	css := read("ui/workbuddy-align.css")
	for _, want := range []string{
		".plus-sub.plus-sub-skill", ".plug-grid.sk-grid", ".sk-card .sk-title-txt",
		"#plugModal.plug-modal-cn", ".cn-primary-action",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("workbuddy-align.css missing %q", want)
		}
	}
	if strings.Contains(css, "body#yanbanApp body#yanbanApp") {
		t.Errorf("workbuddy-align.css contains impossible double-body selector")
	}
}
