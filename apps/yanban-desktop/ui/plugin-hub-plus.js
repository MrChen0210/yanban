/* 插件页增强（2027-01-02）：
 * 1) 专家页「添加 → 从 WorkBuddy 导入」：扫描本机 WorkBuddy 专家目录或读取用户选择的 WorkBuddy 文件夹，
 *    解析 plugin.json + agents/*.md + skills/，导入走 save_expert / expert_team_create / install_skill_folder 真接口；
 *    后端 scan_local_experts 扫到的标准 Markdown 专家走 import_local_expert 落盘。
 * 2) 技能页「添加 → 从仓库安装」：参考 skill-manager 的聚合目录 + 一键安装模式，内置经 GitHub 目录核验的精选技能库，
 *    支持中文/英文加权搜索、分类筛选、星标排序、直接粘贴 GitHub 链接安装、skills.sh 在线搜索；
 *    一键安装走 skill_market_install（纯 HTTPS 拉取技能目录文本，跳过脚本），失败自动回退 install_skill_git。 */
(function () {
  'use strict';

  var PM_STORE_CATALOG = [{"id":"pdf","title":"PDF 文档处理","cat":"办公文档","desc":"提取 PDF 正文与表格、创建与合并拆分 PDF、填写表单，办公与研究都能用。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/pdf","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/pdf"},{"id":"docx","title":"Word 专业排版","cat":"办公文档","desc":"创建、编辑与审阅 Word 文档，支持修订追踪、批注与样式保留。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/docx","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/docx"},{"id":"pptx","title":"PPT 演示制作","cat":"办公文档","desc":"从零生成或美化 PPT，负责页面结构、版式、配色与演讲内容编排。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/pptx","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/pptx"},{"id":"xlsx","title":"Excel 表格处理","cat":"办公文档","desc":"公式编写、数据透视、批量清洗与图表报表生成，表格任务一站搞定。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/xlsx","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/xlsx"},{"id":"doc-coauthoring","title":"协同撰写文档","cat":"办公文档","desc":"用结构化流程陪你打磨方案、技术规范与决策文档，先对齐大纲再逐节成稿。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/doc-coauthoring","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/doc-coauthoring"},{"id":"internal-comms","title":"内部汇报与沟通","cat":"办公文档","desc":"按职场常用格式撰写周报、状态同步、领导汇报与团队通知。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/internal-comms","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/internal-comms"},{"id":"systematic-debugging","title":"系统化调试","cat":"编程开发","desc":"遇到 Bug 或测试失败先定位根因再改代码，拒绝盲目试错，附验证闭环。","repo":"obra/superpowers","owner":"obra","subPath":"skills/systematic-debugging","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/systematic-debugging"},{"id":"test-driven-development","title":"测试驱动开发","cat":"编程开发","desc":"先写失败测试再写实现的红绿灯工作流，让新功能与修复都有测试兜底。","repo":"obra/superpowers","owner":"obra","subPath":"skills/test-driven-development","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/test-driven-development"},{"id":"code-review","title":"代码审查助手","cat":"编程开发","desc":"从正确性、安全、性能与可维护性角度审查代码变更，给出可执行修改建议。","repo":"github/awesome-copilot","owner":"github","subPath":".github/skills/code-review","branch":"main","stars":42622,"url":"https://github.com/github/awesome-copilot/tree/main/.github/skills/code-review"},{"id":"security-review","title":"安全审查清单","cat":"编程开发","desc":"在鉴权、用户输入、密钥与接口开发时执行系统安全检查，提前堵住漏洞。","repo":"affaan-m/everything-claude-code","owner":"affaan-m","subPath":"docs/zh-TW/skills/security-review","branch":"main","stars":333241,"url":"https://github.com/affaan-m/everything-claude-code/tree/main/docs/zh-TW/skills/security-review"},{"id":"brainstorming","title":"需求头脑风暴","cat":"编程开发","desc":"动手写代码前先澄清目标、约束与边界，把模糊想法打磨成清晰方案。","repo":"obra/superpowers","owner":"obra","subPath":"skills/brainstorming","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/brainstorming"},{"id":"writing-plans","title":"实施计划编写","cat":"编程开发","desc":"把需求拆成颗粒度适中、可直接执行与验收的分步实施计划。","repo":"obra/superpowers","owner":"obra","subPath":"skills/writing-plans","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/writing-plans"},{"id":"executing-plans","title":"按计划执行","cat":"编程开发","desc":"严格按既定实施计划逐步推进、逐段自检，确保执行不跑偏。","repo":"obra/superpowers","owner":"obra","subPath":"skills/executing-plans","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/executing-plans"},{"id":"mcp-builder","title":"MCP 服务开发","cat":"编程开发","desc":"构建高质量 MCP（模型上下文协议）服务器的权威指南与工具封装规范。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/mcp-builder","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/mcp-builder"},{"id":"webapp-testing","title":"Web 应用测试","cat":"编程开发","desc":"用 Playwright 自动化测试网页功能、调试交互问题并抓取截图验证。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/webapp-testing","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/webapp-testing"},{"id":"git-commit","title":"Git 提交助手","cat":"编程开发","desc":"分析代码改动并生成规范的 Conventional Commits 提交信息与暂存建议。","repo":"github/awesome-copilot","owner":"github","subPath":"skills/git-commit","branch":"main","stars":42622,"url":"https://github.com/github/awesome-copilot/tree/main/skills/git-commit"},{"id":"requesting-code-review","title":"提交前自审","cat":"编程开发","desc":"完成阶段性开发后主动发起结构化自审，在合并前发现潜在缺陷。","repo":"obra/superpowers","owner":"obra","subPath":"skills/requesting-code-review","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/requesting-code-review"},{"id":"deep-research","title":"深度调研报告","cat":"科研写作","desc":"多步骤自主检索与交叉验证，输出结构完整、论据扎实的深度研究报告。","repo":"sickn33/antigravity-awesome-skills","owner":"sickn33","subPath":"skills/deep-research","branch":"main","stars":56268,"url":"https://github.com/sickn33/antigravity-awesome-skills/tree/main/skills/deep-research"},{"id":"literature-review","title":"文献综述","cat":"科研写作","desc":"检索 PubMed、arXiv 等多个学术库，梳理研究脉络并撰写规范综述。","repo":"davila7/claude-code-templates","owner":"davila7","subPath":"cli-tool/components/skills/scientific/literature-review","branch":"main","stars":35385,"url":"https://github.com/davila7/claude-code-templates/tree/main/cli-tool/components/skills/scientific/literature-review"},{"id":"scientific-writing","title":"学术论文写作","cat":"科研写作","desc":"按学术规范以连贯段落撰写论文手稿，逻辑严密、论证清晰。","repo":"davila7/claude-code-templates","owner":"davila7","subPath":"cli-tool/components/skills/scientific/scientific-writing","branch":"main","stars":35385,"url":"https://github.com/davila7/claude-code-templates/tree/main/cli-tool/components/skills/scientific/scientific-writing"},{"id":"citation-management","title":"参考文献核验","cat":"科研写作","desc":"检索 Google Scholar 与 PubMed 核对文献元数据，生成准确引用格式。","repo":"davila7/claude-code-templates","owner":"davila7","subPath":"cli-tool/components/skills/scientific/citation-management","branch":"main","stars":35385,"url":"https://github.com/davila7/claude-code-templates/tree/main/cli-tool/components/skills/scientific/citation-management"},{"id":"humanizer","title":"去 AI 味润色","cat":"科研写作","desc":"识别并去除机械套话与 AI 腔，让文字读起来自然、有人的表达习惯。","repo":"davila7/claude-code-templates","owner":"davila7","subPath":"cli-tool/components/skills/productivity/humanizer","branch":"main","stars":35385,"url":"https://github.com/davila7/claude-code-templates/tree/main/cli-tool/components/skills/productivity/humanizer"},{"id":"summarize","title":"长文与音视频摘要","cat":"科研写作","desc":"把网页、长文或播客转录内容浓缩成重点摘要，快速抓住核心信息。","repo":"openclaw/openclaw","owner":"openclaw","subPath":"skills/summarize","branch":"main","stars":397277,"url":"https://github.com/openclaw/openclaw/tree/main/skills/summarize"},{"id":"autoresearch","title":"自主课题调研","cat":"科研写作","desc":"围绕给定课题自动拆解检索式、追踪资料来源并整理调研结论。","repo":"github/awesome-copilot","owner":"github","subPath":"skills/autoresearch","branch":"main","stars":42622,"url":"https://github.com/github/awesome-copilot/tree/main/skills/autoresearch"},{"id":"frontend-design","title":"前端界面设计","cat":"设计创意","desc":"打造精致、有设计感的生产级网页界面，摆脱千篇一律的模板感。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/frontend-design","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/frontend-design"},{"id":"canvas-design","title":"海报与视觉设计","cat":"设计创意","desc":"运用视觉设计原理创作海报、艺术插画与静态视觉作品（PNG / PDF）。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/canvas-design","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/canvas-design"},{"id":"web-artifacts-builder","title":"交互网页构建","cat":"设计创意","desc":"用 React、Tailwind 等现代前端栈搭建复杂多组件交互页面与应用原型。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/web-artifacts-builder","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/web-artifacts-builder"},{"id":"theme-factory","title":"主题配色工厂","cat":"设计创意","desc":"为幻灯片、文档与网页应用统一的专业配色与字体主题，内置多套预设。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/theme-factory","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/theme-factory"},{"id":"algorithmic-art","title":"生成艺术插画","cat":"设计创意","desc":"用代码与随机种子创作生成艺术、流场与几何图案，支持参数微调。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/algorithmic-art","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/algorithmic-art"},{"id":"ui-ux-pro-max","title":"UI/UX 设计智囊","cat":"设计创意","desc":"内置 50+ 风格、配色与字体搭配知识库，为界面设计提供系统级视觉决策。","repo":"nextlevelbuilder/ui-ux-pro-max-skill","owner":"nextlevelbuilder","subPath":".claude/skills/ui-ux-pro-max","branch":"main","stars":178080,"url":"https://github.com/nextlevelbuilder/ui-ux-pro-max-skill/tree/main/.claude/skills/ui-ux-pro-max"},{"id":"brand-guidelines","title":"品牌视觉规范","cat":"设计创意","desc":"为设计稿与文档统一应用品牌标准色、字体与版式规范，保持品牌一致性。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/brand-guidelines","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/brand-guidelines"},{"id":"sql-pro","title":"SQL 专家","cat":"数据分析","desc":"编写与优化复杂 SQL 查询、解释执行计划并给出索引与性能调优建议。","repo":"sickn33/antigravity-awesome-skills","owner":"sickn33","subPath":"plugins/aasb-aas-data-analytics/skills/sql-pro","branch":"main","stars":56268,"url":"https://github.com/sickn33/antigravity-awesome-skills/tree/main/plugins/aasb-aas-data-analytics/skills/sql-pro"},{"id":"data-storytelling","title":"数据叙事与洞察","cat":"数据分析","desc":"把枯燥的数字与表格讲成有逻辑的故事，提炼关键洞察与汇报主线。","repo":"sickn33/antigravity-awesome-skills","owner":"sickn33","subPath":"plugins/aasb-aas-data-analytics/skills/data-storytelling","branch":"main","stars":56268,"url":"https://github.com/sickn33/antigravity-awesome-skills/tree/main/plugins/aasb-aas-data-analytics/skills/data-storytelling"},{"id":"data-visualization","title":"数据可视化","cat":"数据分析","desc":"根据数据特征选择合适图表并遵循最佳实践，输出清晰美观的可视化。","repo":"kyegomez/swarms","owner":"kyegomez","subPath":"examples/single_agent/capabilities/skills/data-visualization","branch":"master","stars":7518,"url":"https://github.com/kyegomez/swarms/tree/master/examples/single_agent/capabilities/skills/data-visualization"},{"id":"jupyter-notebook","title":"Jupyter 分析笔记本","cat":"数据分析","desc":"创建与编辑 Jupyter Notebook，用于数据探索、实验记录与可复现教程。","repo":"openai/skills","owner":"openai","subPath":"skills/.curated/jupyter-notebook","branch":"main","stars":30955,"url":"https://github.com/openai/skills/tree/main/skills/.curated/jupyter-notebook"},{"id":"convert-excel-to-md","title":"表格转 Markdown","cat":"数据分析","desc":"将 Excel 工作表快速转换为干净的 Markdown 表格，方便写文档与报告。","repo":"github/awesome-copilot","owner":"github","subPath":"skills/convert-excel-to-md","branch":"main","stars":42622,"url":"https://github.com/github/awesome-copilot/tree/main/skills/convert-excel-to-md"},{"id":"skill-creator","title":"技能创建向导","cat":"效率工具","desc":"引导你把重复工作流程沉淀成规范的技能包，含脚本与资源组织方式。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/skill-creator","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/skill-creator"},{"id":"find-skills","title":"技能搜索发现","cat":"效率工具","desc":"当需要某类能力时帮你发现和推荐合适的社区技能，扩展助手能力边界。","repo":"vercel-labs/skills","owner":"vercel-labs","subPath":"skills/find-skills","branch":"main","stars":46118,"url":"https://github.com/vercel-labs/skills/tree/main/skills/find-skills"},{"id":"planning-with-files","title":"文件式任务规划","cat":"效率工具","desc":"用持久化 Markdown 文件跟踪复杂任务的计划、进度与关键结论。","repo":"davila7/claude-code-templates","owner":"davila7","subPath":"cli-tool/components/skills/workflow-automation/planning-with-files","branch":"main","stars":35385,"url":"https://github.com/davila7/claude-code-templates/tree/main/cli-tool/components/skills/workflow-automation/planning-with-files"},{"id":"verification-before-completion","title":"交付前自检","cat":"效率工具","desc":"宣布任务完成前先跑验证、拿证据，杜绝“看起来好了”的假完成。","repo":"obra/superpowers","owner":"obra","subPath":"skills/verification-before-completion","branch":"main","stars":347070,"url":"https://github.com/obra/superpowers/tree/main/skills/verification-before-completion"},{"id":"file-organizer","title":"文件整理归类","cat":"效率工具","desc":"智能整理本地文件与文件夹，按类型与用途归类，保持目录清爽。","repo":"ComposioHQ/awesome-claude-skills","owner":"ComposioHQ","subPath":"file-organizer","branch":"master","stars":82635,"url":"https://github.com/ComposioHQ/awesome-claude-skills/tree/master/file-organizer"},{"id":"claude-api","title":"模型 API 集成","cat":"效率工具","desc":"调用 Anthropic SDK 与 API 开发应用的官方最佳实践与代码范式。","repo":"anthropics/skills","owner":"anthropics","subPath":"skills/claude-api","branch":"main","stars":214337,"url":"https://github.com/anthropics/skills/tree/main/skills/claude-api"}];
  window.PM_SKILL_STORE_CATALOG = PM_STORE_CATALOG;

  var STORE_CATS = ['全部', '办公文档', '编程开发', '科研写作', '设计创意', '数据分析', '效率工具', '已安装'];
  var CAT_STYLE = {
    '办公文档': { bg: '#E8EFFD', color: '#2B579A' },
    '编程开发': { bg: '#E8F0FE', color: '#2B5BBA' },
    '科研写作': { bg: '#E5F6F1', color: '#0E7C6B' },
    '设计创意': { bg: '#F1EBFD', color: '#6B46C1' },
    '数据分析': { bg: '#E4F4EC', color: '#1E8A5A' },
    '效率工具': { bg: '#FFF3E0', color: '#B96A12' }
  };

  function byId(id) { return document.getElementById(id); }
  function esc(t) {
    return String(t == null ? '' : t).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function toast(msg) { if (typeof window.toast === 'function') window.toast(msg); }
  function sleep(ms) { return new Promise(function (r) { setTimeout(r, ms); }); }
  function errText(e) {
    var s = String((e && e.message) || e || '未知错误');
    return s.length > 180 ? s.slice(0, 180) + '…' : s;
  }
  function svg(paths, size) {
    var n = size || 16;
    return '<svg width="' + n + '" height="' + n + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + paths + '</svg>';
  }
  var ICO = {
    folder: svg('<path d="M3 7a2 2 0 0 1 2-2h4l2 2.5h8A2 2 0 0 1 21 9.5V18a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>', 16),
    refresh: svg('<path d="M20 12a8 8 0 1 1-2.3-5.6M20 3.5V8h-4.5"/>', 14),
    search: svg('<circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/>', 15),
    check: svg('<path d="m4.5 12.5 5 5 10-11"/>', 12),
    download: svg('<path d="M12 4v12m0 0 4-4m-4 4-4-4"/><path d="M4 16.5V19a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2.5"/>', 15),
    downloadSm: svg('<path d="M12 4v12m0 0 4-4m-4 4-4-4"/><path d="M4 16.5V19a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2.5"/>', 12),
    store: svg('<path d="M4 9.5 6 4h12l2 5.5M4 9.5h16M4 9.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19V9.5M9 20.5v-6h6v6"/>', 22),
    wb: svg('<path d="m12 3.5 8 4.2-8 4.3-8-4.3Z"/><path d="m4 12 8 4.3 8-4.3"/><path d="m4 16.3 8 4.2 8-4.2"/>', 22),
    star: '<svg width="12" height="12" viewBox="0 0 24 24" fill="#F2A93B" stroke="none" aria-hidden="true"><path d="m12 3 2.8 5.8 6.2.8-4.6 4.4 1.2 6.2L12 17.2 6.4 20.2l1.2-6.2L3 9.6l6.2-.8Z"/></svg>',
    ext: svg('<path d="M14 4h6v6M20 4l-8 8"/><path d="M18 13v5a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h5"/>', 13),
    chevR: svg('<path d="m9 6 6 6-6 6"/>', 13)
  };

  function eco(action, args) {
    return window.invokeAsst(action, args || {}).then(function (res) {
      if (res && res.ok === false && res.error) {
        throw new Error(typeof res.error === 'string' ? res.error : (res.error.message || '操作失败'));
      }
      return res;
    });
  }

  function fmtStars(n) {
    n = Number(n) || 0;
    if (n >= 10000) return (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
    if (n >= 1000) return (n / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
    return String(n);
  }

  function relTime(ts) {
    ts = Number(ts) || 0;
    if (!ts) return '';
    var diff = Date.now() - ts;
    if (diff < 3600000) return '刚刚用过';
    if (diff < 86400000 && new Date(ts).getDate() === new Date().getDate()) return '今天用过';
    var d = Math.floor(diff / 86400000);
    if (d <= 1) return '昨天用过';
    if (d < 30) return d + ' 天前用过';
    var dt = new Date(ts);
    return (dt.getMonth() + 1) + '月' + dt.getDate() + '日用过';
  }

  function safeWbId(prefix, raw) {
    var s = String(raw || '').toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/-+/g, '-').replace(/^[-._]+|[-._]+$/g, '');
    if (!s || !/^[a-z0-9]/.test(s)) {
      var h = 0, str = String(raw || '');
      for (var i = 0; i < str.length; i++) h = ((h * 31) + str.charCodeAt(i)) >>> 0;
      s = (s ? 'e-' + s : '') + h.toString(36);
    }
    var id = (prefix || 'wb-') + s;
    id = id.slice(0, 78).replace(/[-._]+$/, '');
    if (!/^[A-Za-z0-9]/.test(id)) id = 'wb-' + h8(raw);
    return id;
  }
  function h8(s) {
    var h = 2166136261, str = String(s || '');
    for (var i = 0; i < str.length; i++) { h ^= str.charCodeAt(i); h = Math.imul(h, 16777619) >>> 0; }
    return h.toString(36);
  }
  function kebabSkillName(s) {
    var k = String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').replace(/-+/g, '-');
    return k || ('skill-' + h8(s));
  }
  function cleanSkillDesc(s) {
    var d = String(s || 'WorkBuddy 专家附带技能').replace(/[\r\n]+/g, ' ').replace(/["\\]/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 150);
    d = d.replace(/^[!&*{}[\]|>%@`]+/, '').trim();
    return d || 'WorkBuddy 专家附带技能';
  }
  function b64OfBuf(buf) {
    var b = new Uint8Array(buf), s = '', i;
    for (i = 0; i < b.length; i += 0x8000) s += String.fromCharCode.apply(null, b.subarray(i, i + 0x8000));
    return btoa(s);
  }

  /* ================= 菜单与全局函数包装 ================= */
  function setupMenuAndHooks() {
    if (window.ICONS) {
      if (!window.ICONS.wbImport) window.ICONS.wbImport = svg('<path d="M12 3.5v11m0 0-4-4m4 4 4-4"/><path d="M4 16.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19v-2.5"/>', 16);
      if (!window.ICONS.store) window.ICONS.store = svg('<path d="M4 9.5 6 4h12l2 5.5M4 9.5h16M4 9.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19V9.5M9 20.5v-6h6v6"/>', 16);
    }
    if (window.PLUG_ADD_BY_TAB) {
      var ex = window.PLUG_ADD_BY_TAB.expert || (window.PLUG_ADD_BY_TAB.expert = []);
      if (!ex.some(function (it) { return it[0] === '从 WorkBuddy 导入'; })) {
        var idx = 0;
        ex.forEach(function (it, i) { if (it[0] === '上传专家') idx = i + 1; });
        ex.splice(idx, 0, ['从 WorkBuddy 导入', 'wbImport']);
      }
      var sk = window.PLUG_ADD_BY_TAB.skill || (window.PLUG_ADD_BY_TAB.skill = []);
      if (!sk.some(function (it) { return it[0] === '从仓库安装'; })) {
        sk.splice(1, 0, ['从仓库安装', 'store']);
      }
    }
    if (typeof window.plugAddAction === 'function' && !window.plugAddAction.__pmHubWrapped) {
      var origAdd = window.plugAddAction;
      var wAdd = function (name) {
        if (name === '从 WorkBuddy 导入') { openWbImportModal(); return; }
        if (name === '从仓库安装') { openSkillStoreModal(); return; }
        return origAdd.apply(this, arguments);
      };
      wAdd.__pmHubWrapped = true;
      window.plugAddAction = wAdd;
    }
    if (typeof window.openPlugModal === 'function' && !window.openPlugModal.__pmHubWrapped) {
      var origOpen = window.openPlugModal;
      var wOpen = function () {
        var m = byId('plugModal');
        if (m) m.classList.remove('pm-wide');
        return origOpen.apply(this, arguments);
      };
      wOpen.__pmHubWrapped = true;
      window.openPlugModal = wOpen;
    }
    if (typeof window.closePlugModal === 'function' && !window.closePlugModal.__pmHubWrapped) {
      var origClose = window.closePlugModal;
      var wClose = function () {
        var m = byId('plugModal');
        if (m) m.classList.remove('pm-wide');
        wbState.sess++;
        storeState.sess++;
        storeState.open = false;
        return origClose.apply(this, arguments);
      };
      wClose.__pmHubWrapped = true;
      window.closePlugModal = wClose;
    }
    if (typeof window.renderPlugins === 'function' && !window.renderPlugins.__pmHubWrapped) {
      var origRender = window.renderPlugins;
      var wRender = function () {
        var out = origRender.apply(this, arguments);
        try {
          if (window.plugState && window.plugState.tab === 'skill') {
            var createBtn = document.querySelector('#plugSections [data-skill-create]');
            if (createBtn && !document.querySelector('#plugSections [data-pm-open-store]')) {
              var wrap = document.createElement('div');
              wrap.className = 'pmx-sec-actions';
              var sb = document.createElement('button');
              sb.type = 'button';
              sb.className = 'plug-sec-action pmx-sec-entry';
              sb.setAttribute('data-pm-open-store', '1');
              sb.innerHTML = (window.ICONS && window.ICONS.store ? window.ICONS.store : '') + '<span>从仓库安装</span>';
              createBtn.parentNode.insertBefore(wrap, createBtn);
              wrap.appendChild(sb);
              wrap.appendChild(createBtn);
            }
          }
        } catch (e) { /* ignore */ }
        return out;
      };
      wRender.__pmHubWrapped = true;
      window.renderPlugins = wRender;
    }
    document.addEventListener('click', function (e) {
      var b = e.target && e.target.closest && e.target.closest('[data-pm-open-store]');
      if (b) { e.preventDefault(); e.stopPropagation(); openSkillStoreModal(); }
    }, true);
  }

  /* ================= 一、从 WorkBuddy 导入 ================= */
  var WB_CAT_STYLE = {
    '01-ProductDesign': ['设计', '#5B4BD6'],
    '02-Engineering': ['编程', '#2E6BE6'],
    '03-Data': ['数据', '#1E8A5A'],
    '04-Marketing': ['营销', '#D97A16'],
    '05-Finance': ['财务', '#2B579A'],
    '06-ContentCreative': ['写作', '#B4622A'],
    '07-Office': ['办公', '#33465E'],
    '08-Research': ['科研', '#0E7C6B']
  };

  var wbState = {
    // 留空：由桌面后端自动定位本机 WorkBuddy 专家插件目录（跨用户/自定义安装均可）；
    // 用户点「选择文件夹读取」时走浏览器 File API 直接读所选文件夹，不依赖此路径。
    root: '',
    loading: false,
    items: [],
    filterType: '全部',
    q: '',
    withSkills: true,
    importing: false,
    doneCount: 0,
    totalCount: 0,
    statusNote: '',
    importedKeys: {},
    openKeys: {},
    sess: 0
  };

  function wbDeptFor(catId, name, tags) {
    if (WB_CAT_STYLE[catId]) return WB_CAT_STYLE[catId].slice();
    var t = (name || '') + ' ' + (tags || []).join(' ');
    if (/地下水|GIS|文献|论文|学术|科研|材料|表征|化学/.test(t)) return ['科研', '#0E7C6B'];
    if (/小程序|CloudBase|Agent|代码|全栈|开发/.test(t)) return ['编程', '#2E6BE6'];
    if (/数据/.test(t)) return ['数据', '#1E8A5A'];
    if (/文档/.test(t)) return ['办公', '#33465E'];
    if (/电脑|系统|清理|网络|管家|路由/.test(t)) return ['办公', '#52687F'];
    return ['通用', '#52687F'];
  }

  function locZh(v) {
    if (v == null) return '';
    if (typeof v === 'object') return v.zh || v.en || '';
    return String(v);
  }

  /* 解析 agent Markdown：兼容 WorkBuddy 的嵌套 displayName/profession 与标准 frontmatter */
  function parseAgentMd(text) {
    var md = String(text || '').replace(/\r\n/g, '\n').replace(/^\uFEFF/, '');
    var fm = {}, body = md.trim();
    if (md.slice(0, 4) === '---\n') {
      var end = md.indexOf('\n---\n', 4);
      if (end > 0) {
        var head = md.slice(4, end);
        body = md.slice(end + 5).trim();
        var lines = head.split('\n'), i = 0;
        while (i < lines.length) {
          var ln = lines[i], m = /^([A-Za-z0-9_-]+):\s*(.*)$/.exec(ln);
          if (!m) { i++; continue; }
          var k = m[1], v = m[2].trim();
          if (v === '') {
            var sub = {}, arr = [], j = i + 1, hasSub = false, hasArr = false;
            while (j < lines.length && (lines[j].slice(0, 2) === '  ' || lines[j].trim() === '')) {
              var sl = lines[j].trim();
              if (sl.slice(0, 2) === '- ') { arr.push(sl.slice(2).trim().replace(/^["']|["']$/g, '')); hasArr = true; }
              else {
                var m2 = /^([A-Za-z0-9_-]+):\s*(.*)$/.exec(sl);
                if (m2) { sub[m2[1]] = m2[2].trim().replace(/^["']|["']$/g, ''); hasSub = true; }
              }
              j++;
            }
            fm[k] = hasSub ? sub : (hasArr ? arr : '');
            i = j;
            continue;
          }
          fm[k] = v.replace(/^["']|["']$/g, '');
          i++;
        }
      }
    }
    return { fm: fm, body: body };
  }

  /* ---------- WorkBuddy 导入安全与完整性过滤（2027-01-02 修复 invalid ecosystem action arguments） ---------- */
  // 后端 roomArgs 硬限制：去掉 action 后的参数 JSON 不得超过 32768 字节，且 DisallowUnknownFields；
  // normalizeCustomExpert 另有限制：persona 不得超过 16000 Unicode 字符、非空。
  var ECO_JSON_BYTE_BUDGET = 27000; // 27KB 预算，严格低于 32KB 硬上限，留足安全余量

  function utf8ByteLen(str) {
    var s = String(str || '');
    if (typeof TextEncoder !== 'undefined') {
      try { return new TextEncoder().encode(s).length; } catch (e) {}
    }
    try { return unescape(encodeURIComponent(s)).length; } catch (e) {}
    return s.length * 3;
  }

  function fitUtf8Budget(str, maxBytes, maxRunes) {
    var s = String(str || '');
    if (maxRunes && maxRunes > 0) {
      // 按 Unicode code point 截断，避免切坏代理对
      var arr = Array.from(s);
      if (arr.length > maxRunes) s = arr.slice(0, maxRunes).join('');
    }
    if (utf8ByteLen(s) <= maxBytes) return s;
    // 二分查找满足 UTF-8 字节预算的最大长度
    var lo = 0, hi = s.length;
    while (lo < hi) {
      var mid = Math.ceil((lo + hi) / 2);
      if (utf8ByteLen(s.slice(0, mid)) <= maxBytes) lo = mid; else hi = mid - 1;
    }
    // 避免截在代理对中间
    var out = s.slice(0, lo);
    if (out.length && out.charCodeAt(out.length - 1) >= 0xD800 && out.charCodeAt(out.length - 1) <= 0xDBFF) {
      out = out.slice(0, -1);
    }
    return out;
  }

  // 安全保存专家：只传后端 expertInputDef 允许的字段，persona 严格按 JSON 字节预算与 15500 字符双重限制裁剪
  function saveExpertSafe(expert) {
    var clean = {
      id: String(expert.id || '').slice(0, 78),
      name: fitUtf8Budget(expert.name || '导入专家', 900, 110),
      department: fitUtf8Budget(expert.department || '自定义', 240, 40),
      description: fitUtf8Budget(expert.description || '', 1800, 580),
      avatar_text: Array.from(String(expert.avatar_text || '专')).slice(0, 2).join(''),
      avatar_color: /^#[0-9A-Fa-f]{6}$/.test(String(expert.avatar_color || '')) ? expert.avatar_color : '#2B6CB0',
      deliverables: [],
      persona: ''
    };
    var rawPersona = String(expert.persona || '').trim();
    // 计算固定字段开销时必须将 persona 置空，避免把长文本自身误算进固定开销导致预算缩水
    var baseOverhead = utf8ByteLen(JSON.stringify({ expert: Object.assign({}, clean, { persona: '' }) }));
    var budget = ECO_JSON_BYTE_BUDGET - baseOverhead;
    clean.persona = fitUtf8Budget(rawPersona, Math.max(600, budget), 15500);
    // 双保险：确保最终序列化参数体严格低于预算
    var guard = 0;
    while (utf8ByteLen(JSON.stringify({ expert: clean })) > ECO_JSON_BYTE_BUDGET && guard++ < 8) {
      clean.persona = fitUtf8Budget(clean.persona, Math.floor(utf8ByteLen(clean.persona) * 0.85), 15000);
    }
    if (!clean.persona.trim()) clean.persona = fitUtf8Budget(expert.name || '专业助手', 1200, 400);
    return eco('save_expert', { expert: clean });
  }

  // 安装附带技能包：优先 directory（后端直读磁盘，不占 32KB 请求体）；否则对 files 按 27KB 预算装箱（优先保留 SKILL.md）
  function installSkillFolderSafe(options) {
    if (options && options.directory) {
      var dirBody = { directory: String(options.directory) };
      if (utf8ByteLen(JSON.stringify(dirBody)) <= ECO_JSON_BYTE_BUDGET) {
        return eco('install_skill_folder', dirBody);
      }
    }
    var rawFiles = (options && Array.isArray(options.files)) ? options.files : [];
    var cleanFiles = rawFiles.map(function (f) {
      if (!f || !f.path) return null;
      var o = { path: String(f.path).replace(/\\/g, '/') };
      if (typeof f.content === 'string' && f.content.length) o.content = f.content;
      else if (typeof f.bytes === 'string' && f.bytes.length) o.bytes = f.bytes;
      else o.content = '';
      return o;
    }).filter(Boolean);

    function sizeOf(arr) { return utf8ByteLen(JSON.stringify({ files: arr })); }
    if (sizeOf(cleanFiles) <= ECO_JSON_BYTE_BUDGET) {
      return eco('install_skill_folder', { files: cleanFiles });
    }
    // 超预算时优先保证 SKILL.md 完整装入，其他小附件按剩余预算挑选
    var mdFile = cleanFiles.filter(function (f) { return f.path === 'SKILL.md' || /\/SKILL\.md$/i.test(f.path); })[0];
    var restFiles = cleanFiles.filter(function (f) { return f !== mdFile; });
    var chosen = [];
    if (mdFile) {
      var mdObj = { path: 'SKILL.md' };
      // 优先 content 文本（比 base64 少 33% 体积开销）
      if (typeof mdFile.content === 'string' && mdFile.content) {
        mdObj.content = mdFile.content;
      } else {
        mdObj.bytes = mdFile.bytes || '';
      }
      if (sizeOf([mdObj]) > ECO_JSON_BYTE_BUDGET - 300) {
        // SKILL.md 本身超预算：转纯文本 content 并按字节截断（frontmatter 在文件开头不受影响）
        var txt = '';
        try {
          if (mdObj.bytes) {
            var bin = atob(mdObj.bytes);
            var u8 = new Uint8Array(bin.length);
            for (var i = 0; i < bin.length; i++) u8[i] = bin.charCodeAt(i);
            txt = new TextDecoder('utf-8').decode(u8);
          }
        } catch (e) {}
        if (!txt && typeof mdFile.content === 'string') txt = mdFile.content;
        mdObj = { path: 'SKILL.md', content: fitUtf8Budget(txt, ECO_JSON_BYTE_BUDGET - 500, 22000) };
      }
      chosen.push(mdObj);
    }
    // 按体积从小到大放入附属小文件（易装下更多辅助模板）
    restFiles.sort(function (a, b) {
      var sa = (a.content ? utf8ByteLen(a.content) : (a.bytes || '').length);
      var sb = (b.content ? utf8ByteLen(b.content) : (b.bytes || '').length);
      return sa - sb;
    });
    restFiles.forEach(function (f) {
      if (sizeOf(chosen.concat([f])) <= ECO_JSON_BYTE_BUDGET - 100) chosen.push(f);
    });
    if (!chosen.length) return Promise.reject(new Error('技能包缺少可用的 SKILL.md 或体积超出单次上限'));
    return eco('install_skill_folder', { files: chosen });
  }

  function normalizeAbsPath(p) {
    return String(p || '').replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
  }

  // 判断条目是否「文件完整可导入」：残缺目录、卸载空壳（无 plugin.json 或无真实人设正文）一律 false
  function isWbItemCompleteForImport(it) {
    if (!it || typeof it !== 'object') return false;
    var name = String(it.name || '').trim();
    if (!name) return false;
    if (it.sourceKind === 'local-md') {
      return it.valid !== false && !!String(it.filePath || it.path || '').trim();
    }
    // WorkBuddy 插件包：必须至少有一份真实非空人设正文（>= 20 个非空白字符），绝不靠占位假人设充数
    var agents = Array.isArray(it.agents) ? it.agents : [];
    var nonEmptyAgents = agents.filter(function (a) {
      return a && String(a.persona || '').replace(/\s+/g, '').length >= 20;
    });
    if (it.expertType === 'team') {
      return nonEmptyAgents.length >= 1;
    }
    var singleP = String(it.persona || '').replace(/\s+/g, '');
    return nonEmptyAgents.length >= 1 || singleP.length >= 20;
  }

  // 通过后端现有 read_document 接口读取本地 JSON 文件文本（name 传 .txt 使后端按文本原文返回）
  function readLocalJsonText(filePath) {
    return eco('read_document', { name: 'wb-local-state.txt', path: filePath }).then(function (res) {
      var txt = res && res.document && typeof res.document.text === 'string' ? res.document.text : '';
      if (!txt) throw new Error('文件内容为空');
      return txt;
    });
  }

  // 动态获取 WorkBuddy 当前已安装专家路径白名单（实时读 expert.json 的 recents，随用户安装/卸载自动变化）
  function loadWbInstalledWhitelist(sampleItems) {
    var paths = [];
    (sampleItems || []).forEach(function (it) {
      if (it && it.path) paths.push(String(it.path).replace(/\\/g, '/'));
    });
    // 推断 .workbuddy 根目录（如 C:/Users/xxx/.workbuddy）
    var wbHome = '';
    for (var i = 0; i < paths.length; i++) {
      var m = paths[i].match(/^(.*?\/\.workbuddy)(?=\/|$)/i);
      if (m) { wbHome = m[1]; break; }
    }
    if (!wbHome) return Promise.resolve(null);

    var dailyPath = wbHome + '/plugin-status-daily.json';
    return readLocalJsonText(dailyPath).then(function (dailyTxt) {
      var daily = JSON.parse(dailyTxt);
      if (!daily || typeof daily !== 'object') return null;
      var userKeys = Object.keys(daily).filter(function (k) { return k && typeof k === 'string'; });
      if (!userKeys.length) return null;
      var expPaths = [];
      userKeys.forEach(function (k) {
        // 常见键形如 "0a95...-personal"，对应 storage/user-0a95...-personal/global/expert.json
        var dir = k.indexOf('user-') === 0 ? k : ('user-' + k);
        expPaths.push(wbHome + '/storage/' + dir + '/global/expert.json');
      });
      // 兜底：也直接尝试已知名路径（若 wbHome 即 storage 根）
      return Promise.all(expPaths.map(function (ep) {
        return readLocalJsonText(ep).then(function (txt) { return JSON.parse(txt); }).catch(function () { return null; });
      })).then(function (docs) {
        var pathSet = {}, nameSet = {}, found = 0;
        docs.forEach(function (d) {
          if (!d || !Array.isArray(d.recents) || !d.recents.length) return;
          found++;
          d.recents.forEach(function (r) {
            if (!r) return;
            if (r.localPath) pathSet[normalizeAbsPath(r.localPath)] = true;
            if (r.pluginName) nameSet[String(r.pluginName)] = true;
          });
        });
        if (!found) return null;
        return { paths: pathSet, pluginNames: nameSet, ok: true };
      });
    }).catch(function () { return null; });
  }

  // 过滤主入口：先剔除文件残缺不可导入项，再在自动/缓存目录场景下剔除卸载残留（不在白名单中的插件包）
  function applyWbListFilters(rawItems, whitelist, applyWhitelist) {
    var kept = [], droppedIncomplete = 0, droppedRemnant = 0;
    (rawItems || []).forEach(function (it) {
      if (!isWbItemCompleteForImport(it)) {
        droppedIncomplete++;
        return;
      }
      if (applyWhitelist && whitelist && whitelist.ok && it.sourceKind === 'wb') {
        var pOk = it.path && whitelist.paths[normalizeAbsPath(it.path)];
        // 仅在 path 未命中时再按 pluginName 兜底（注意：不同目录同名时以 path 为准；无 path 才看名字）
        var nameOk = !it.path && it.key && whitelist.pluginNames[it.key];
        if (!pOk && !nameOk) {
          droppedRemnant++;
          return;
        }
      }
      kept.push(it);
    });
    return { kept: kept, droppedIncomplete: droppedIncomplete, droppedRemnant: droppedRemnant };
  }

  function filterNoteText(baseText, fRes, scannedTotal) {
    var extra = '';
    if (fRes && (fRes.droppedRemnant || fRes.droppedIncomplete)) {
      extra = '（已自动忽略 ' + (fRes.droppedRemnant || 0) + ' 个已卸载残留、' + (fRes.droppedIncomplete || 0) + ' 个文件残缺项）';
    }
    return baseText + extra;
  }

  function normalizeSeedItem(s) {
    var isTeam = s.expertType === 'team';
    return {
      key: String(s.key || s.dirName || s.name),
      sourceKind: 'wb',
      expertType: isTeam ? 'team' : 'agent',
      name: s.name || s.key,
      profession: s.profession || '',
      description: s.description || s.profession || '',
      version: s.version || '1.0.0',
      department: s.department || '自定义',
      color: s.color || '#33465E',
      tags: Array.isArray(s.tags) ? s.tags.slice(0, 3) : [],
      lastUsedAt: s.lastUsedAt || 0,
      initPrompt: s.initPrompt || '',
      path: s.path || '',
      filePath: '',
      skills: Array.isArray(s.skills) ? s.skills.map(function (x) { return { name: x.name, desc: x.desc || '' }; }) : [],
      skillFileGroups: null,
      agents: Array.isArray(s.agents) ? s.agents : [],
      persona: s.persona || (s.agents && s.agents[0] ? s.agents[0].persona : '') || '',
      selected: true,
      installed: false,
      status: '',
      statusMsg: ''
    };
  }

  function normalizeScannedEntry(e, idx) {
    var base = String(e.path || '').split(/[\\/]/).pop().replace(/\.md$/i, '');
    return {
      key: 'scan:' + (e.path || idx),
      sourceKind: 'local-md',
      expertType: 'agent',
      name: e.name || base,
      profession: e.department || '本地专家',
      description: e.description || '',
      version: '',
      department: e.department || '自定义',
      color: '#2B6CB0',
      tags: [],
      lastUsedAt: 0,
      initPrompt: '',
      path: e.path || '',
      filePath: e.path || '',
      skills: [],
      skillFileGroups: null,
      agents: [],
      persona: '',
      selected: !!e.valid,
      installed: false,
      status: e.valid ? '' : 'invalid',
      statusMsg: e.valid ? '' : (e.error || 'frontmatter 不符合研伴格式'),
      valid: !!e.valid
    };
  }

  function fetchExistingExperts() {
    return fetch('/migration/experts', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'list' }), cache: 'no-store'
    }).then(function (r) { return r.text().then(function (t) { try { return JSON.parse(t); } catch (e) { return {}; } }); })
      .then(function (j) { return { experts: (j && j.experts) || [], teams: (j && j.teams) || [] }; })
      .catch(function () { return { experts: [], teams: [] }; });
  }

  function computeWbInstalled() {
    return fetchExistingExperts().then(function (st) {
      var expIds = {}, expNames = {}, teamIds = {}, teamNames = {};
      st.experts.forEach(function (e) { expIds[e.id] = true; expNames[e.name] = true; });
      st.teams.forEach(function (t) { teamIds[t.id] = true; teamNames[t.name] = true; });
      wbState.items.forEach(function (it) {
        if (it.installed) return;
        var isTeam = it.expertType === 'team';
        var id = isTeam ? safeWbId('wb-team-', it.key) : safeWbId('wb-', it.key);
        if (isTeam) it.installed = !!(teamIds[id] || teamNames[it.name]);
        else it.installed = !!(expIds[id] || (it.sourceKind !== 'local-md' && expNames[it.name]));
        if (it.installed) it.selected = false;
      });
      wbState.importedKeys = {};
      wbState.items.forEach(function (it) { if (it.installed) wbState.importedKeys[it.key] = true; });
    });
  }

  function loadWbScan(rootOverride) {
    var sess = wbState.sess;
    if (rootOverride != null) wbState.root = rootOverride;
    wbState.loading = true;
    wbState.statusNote = '正在扫描目录…';
    renderWbBody();
    renderWbFooter();
    return eco('scan_local_experts', { root: wbState.root }).then(function (r) {
      if (sess !== wbState.sess) return null;
      if (!wbState.root && r && r.root) {
        wbState.root = String(r.root);
        var rootInp = byId('wbRootInput');
        if (rootInp && !rootInp.value.trim()) rootInp.value = wbState.root;
      }
      var rawItems = [], baseNote = '';
      if (r && Array.isArray(r.workbuddy) && r.workbuddy.length) {
        rawItems = r.workbuddy.map(normalizeSeedItem);
        baseNote = '已从 WorkBuddy 本机插件目录读取 ' + rawItems.length + ' 个候选包';
      } else if (r && Array.isArray(r.entries)) {
        r.entries.forEach(function (e, i) {
          if (e && e.valid) rawItems.push(normalizeScannedEntry(e, i));
        });
        baseNote = '后端扫描到 ' + r.entries.length + ' 个本地 Markdown，其中 ' + rawItems.length + ' 个可直接导入';
      }
      var hasPluginPkgs = rawItems.some(function (x) { return x.sourceKind === 'wb'; });
      var wlPromise = hasPluginPkgs ? loadWbInstalledWhitelist(rawItems) : Promise.resolve(null);
      return wlPromise.then(function (whitelist) {
        if (sess !== wbState.sess) return;
        var fRes = applyWbListFilters(rawItems, whitelist, hasPluginPkgs && !!(whitelist && whitelist.ok));
        // 若白名单读取成功但匹配后一项不剩（异常数据保护：避免把可用列表清空成误解），保留完整性过滤后的结果并注明
        var kept = fRes.kept;
        var droppedRem = fRes.droppedRemnant;
        if (whitelist && whitelist.ok && rawItems.length > 0 && kept.length === 0 && hasPluginPkgs) {
          fRes = applyWbListFilters(rawItems, null, false);
          kept = fRes.kept;
          droppedRem = 0;
          baseNote = 'WorkBuddy 已安装清单与目录未匹配上，已按文件完整性显示 ' + kept.length + ' 个可用包';
        } else {
          baseNote = filterNoteText(kept.length ? ('已就绪 ' + kept.filter(function (x) { return x.expertType === 'agent'; }).length + ' 个专家、' +
            kept.filter(function (x) { return x.expertType === 'team'; }).length + ' 个专家团（均为文件完整可导入项）') : '当前没有文件完整且已安装的 WorkBuddy 专家可导入', fRes);
        }
        wbState.items = kept;
        wbState.selectedExplicit = {};
        wbState.loading = false;
        wbState.statusNote = baseNote;
        return computeWbInstalled().then(function () {
          if (sess !== wbState.sess) return;
          renderWbAll();
        });
      });
    }).catch(function (err) {
      if (sess !== wbState.sess) return;
      wbState.loading = false;
      wbState.items = [];
      wbState.statusNote = '自动扫描未完成：' + errText(err) + '。可直接点击右侧「选择文件夹读取」选择本机 WorkBuddy 专家目录。';
      renderWbAll();
    });
  }

  /* 从真实 FileList（webkitdirectory 文件夹选择）解析 WorkBuddy 插件包 */
  function parseWbFileList(files) {
    var fileMap = {}, lowerMap = {};
    (files || []).forEach(function (f) {
      var p = (f.webkitRelativePath || f.name || '').replace(/\\/g, '/');
      if (!p || /(^|\/)(\.git|node_modules|__pycache__)\//.test(p)) return;
      fileMap[p] = f;
      lowerMap[p.toLowerCase()] = p;
    });
    function resolveP(p) { return fileMap[p] ? p : (lowerMap[p.toLowerCase()] || null); }

    var roots = [];
    Object.keys(fileMap).forEach(function (p) {
      if (p.slice(-'/.codebuddy-plugin/plugin.json'.length) === '/.codebuddy-plugin/plugin.json') {
        var b = p.slice(0, -'/.codebuddy-plugin/plugin.json'.length);
        if (!/\/skills\//.test(b)) roots.push(b);
      }
    });
    Object.keys(fileMap).forEach(function (p) {
      if (p.slice(-'/plugin.json'.length) === '/plugin.json' && p.slice(-'/.codebuddy-plugin/plugin.json'.length) !== '/.codebuddy-plugin/plugin.json') {
        var b2 = p.slice(0, -'/plugin.json'.length);
        if (/\/skills\/[^/]+\/[^/]+$/.test(b2)) return;
        if (roots.indexOf(b2) < 0) roots.push(b2);
      }
    });
    roots.sort();

    var chain = Promise.resolve([]);
    roots.forEach(function (baseDir) {
      chain = chain.then(function (acc) {
        var pjPath = resolveP(baseDir + '/.codebuddy-plugin/plugin.json') || resolveP(baseDir + '/plugin.json');
        if (!pjPath) return acc;
        return fileMap[pjPath].text().then(function (raw) {
          var pj;
          try { pj = JSON.parse(raw); } catch (e) { return acc; }
          var agentPrefix = baseDir + '/agents/';
          var agentPaths = [];
          if (Array.isArray(pj.agents) && pj.agents.length) {
            pj.agents.forEach(function (a) {
              var rel = String(a || '').replace(/^\.\//, '').replace(/^agents\//, 'agents/');
              var full = rel.indexOf('agents/') === 0 ? baseDir + '/' + rel : baseDir + '/' + rel;
              var rp = resolveP(full);
              if (rp && /\.md$/i.test(rp)) agentPaths.push(rp);
            });
          }
          Object.keys(fileMap).sort().forEach(function (p) {
            if (p.indexOf(agentPrefix) === 0 && /\.md$/i.test(p) && agentPaths.indexOf(p) < 0) agentPaths.push(p);
          });
          if (!agentPaths.length && !pj.agentName && !pj.expertType) return acc;

          var seq = Promise.resolve([]);
          agentPaths.forEach(function (ap) {
            seq = seq.then(function (list) {
              return fileMap[ap].text().then(function (txt) {
                var parsed = parseAgentMd(txt);
                var fm = parsed.fm;
                var baseName = ap.split('/').pop().replace(/\.md$/i, '');
                var dname = locZh(fm.displayName) || String(fm.name || baseName);
                var prof = locZh(fm.profession) || '';
                if (/^[\x20-\x7E]{1,8}$/.test(dname) && prof) dname = prof;
                list.push({
                  agentName: String(fm.name || baseName),
                  file: baseName,
                  name: String(dname || baseName),
                  profession: prof,
                  persona: parsed.body || ''
                });
                return list;
              });
            });
          });
          return seq.then(function (agents) {
            var leadKey = pj.agentName || '';
            var li = -1;
            agents.forEach(function (a, i) { if (a.agentName === leadKey || a.file === leadKey) li = i; });
            if (li > 0) agents.unshift(agents.splice(li, 1)[0]);

            var skillGroupsMap = {};
            var skRoot = baseDir + '/skills/';
            Object.keys(fileMap).forEach(function (p) {
              if (p.indexOf(skRoot) !== 0) return;
              var rest = p.slice(skRoot.length);
              var slash = rest.indexOf('/');
              if (slash <= 0) return;
              var skDir = rest.slice(0, slash), inner = rest.slice(slash + 1);
              if (!inner) return;
              if (!skillGroupsMap[skDir]) skillGroupsMap[skDir] = [];
              skillGroupsMap[skDir].push({ rel: inner, file: fileMap[p] });
            });
            var groups = Object.keys(skillGroupsMap).sort().map(function (skDir) {
              return { dir: skDir, files: skillGroupsMap[skDir] };
            });
            var skMeta = [], skReads = [];
            groups.forEach(function (g) {
              var mdF = g.files.filter(function (x) { return x.rel === 'SKILL.md'; })[0];
              if (!mdF) return;
              skReads.push(mdF.file.text().then(function (t) {
                var fm = parseAgentMd(t).fm;
                var nm = fm.name && /^[a-z0-9]+(-[a-z0-9]+)*$/.test(fm.name) ? fm.name : kebabSkillName(g.dir);
                var ds = (typeof fm.description === 'string' ? fm.description : '') || '';
                skMeta.push({ name: nm, desc: ds.replace(/[\r\n]+/g, ' ').slice(0, 100) });
              }).catch(function () {}));
            });

            return Promise.all(skReads).then(function () {
              var tags = (Array.isArray(pj.tags) ? pj.tags : []).map(locZh).filter(Boolean).slice(0, 3);
              var ds = wbDeptFor(pj.categoryId, locZh(pj.displayName) || pj.name || baseDir, tags);
              var etype = pj.expertType === 'team' ? 'team' : (pj.expertType === 'agent' ? 'agent' : (agents.length > 1 ? 'team' : 'agent'));
              var dirName = baseDir.split('/').pop() || baseDir;
              var name = locZh(pj.displayName) || locZh(pj.name) || dirName;
              var profName = locZh(pj.profession) || (tags[0] || '');
              var desc = locZh(pj.displayDescription) || String(pj.description || '') || profName;
              var item = {
                key: dirName,
                sourceKind: 'wb',
                expertType: etype,
                name: name,
                profession: profName,
                description: desc,
                version: String(pj.version || '1.0.0'),
                department: ds[0],
                color: ds[1],
                tags: tags,
                lastUsedAt: 0,
                initPrompt: locZh(pj.defaultInitPrompt),
                path: baseDir,
                filePath: '',
                skills: skMeta,
                skillFileGroups: groups.map(function (g) { return { dir: g.dir, files: g.files }; }),
                agents: agents,
                persona: agents[0] ? agents[0].persona : '',
                selected: true,
                installed: false,
                status: '',
                statusMsg: ''
              };
              return acc.concat([item]);
            });
          });
        });
      });
    });

    return chain.then(function (list) {
      if (list.length) {
        // 去重（同名目录 key 加后缀）
        var seen = {};
        list.forEach(function (it) {
          if (seen[it.key]) { seen[it.key]++; it.key = it.key + '-' + seen[it.key]; }
          else seen[it.key] = 1;
        });
        return list;
      }
      // 兼容纯 .md 专家文件夹
      var mdFiles = Object.keys(fileMap).filter(function (p) {
        return /\.md$/i.test(p) && !/(^|\/)(README|SKILL)\.md$/i.test(p);
      }).sort();
      var mseq = Promise.resolve([]);
      mdFiles.slice(0, 100).forEach(function (p) {
        mseq = mseq.then(function (acc) {
          return fileMap[p].text().then(function (txt) {
            var pr = parseAgentMd(txt);
            if (!pr.body.trim()) return acc;
            var bn = p.split('/').pop().replace(/\.md$/i, '');
            var nm = String(pr.fm.name || bn);
            acc.push({
              key: bn + '-' + h8(p).slice(0, 4),
              sourceKind: 'picked-md', expertType: 'agent', name: nm,
              profession: '', description: String(pr.fm.description || '').slice(0, 300),
              version: '', department: String(pr.fm.department || '自定义'), color: '#2B6CB0', tags: [],
              lastUsedAt: fileMap[p].lastModified || 0, initPrompt: '', path: p, filePath: '',
              skills: [], skillFileGroups: null, agents: [],
              persona: pr.body, selected: true, installed: false, status: '', statusMsg: ''
            });
            return acc;
          });
        });
      });
      return mseq;
    });
  }

  function pickWbFolder() {
    if (wbState.importing) return;
    var input = document.createElement('input');
    input.type = 'file';
    input.accept = '';
    input.multiple = true;
    input.setAttribute('webkitdirectory', '');
    input.setAttribute('directory', '');
    input.style.display = 'none';
    document.body.appendChild(input);
    var done = false;
    function cleanup() { input.remove(); }
    input.addEventListener('change', function () {
      if (done) return; done = true;
      var files = Array.from(input.files || []);
      cleanup();
      if (!files.length) return;
      var sess = wbState.sess;
      wbState.loading = true;
      wbState.statusNote = '正在读取所选文件夹中的 ' + files.length + ' 个文件…';
      renderWbBody();
      renderWbFooter();
      parseWbFileList(files).then(function (items) {
        if (sess !== wbState.sess) return null;
        var firstRel = (files[0].webkitRelativePath || '').split('/')[0] || '所选文件夹';
        // 仅当所选目录正是 WorkBuddy 插件缓存目录（含 marketplaces/.../plugins 批量包）时套用已安装白名单；
        // 用户主动点选单个独立专家目录或外部目录时，只按文件完整性过滤（尊重用户显式选择）。
        var isCacheDirScan = items.some(function (it) {
          var p = normalizeAbsPath(it && it.path);
          return /\/marketplaces\/[^/]+\/plugins$/.test(p) || (it.path && it.skillFileGroups && items.length > 3 && /\.workbuddy\//.test(p));
        });
        return loadWbInstalledWhitelist(items).then(function (whitelist) {
          if (sess !== wbState.sess) return;
          var applyWl = isCacheDirScan && !!(whitelist && whitelist.ok);
          var fRes = applyWbListFilters(items, whitelist, applyWl);
          wbState.items = fRes.kept;
          wbState.openKeys = {};
          var keepN = fRes.kept.length;
          return computeWbInstalled().then(function () {
            if (sess !== wbState.sess) return;
            wbState.loading = false;
            wbState.statusNote = keepN
              ? filterNoteText('已从「' + firstRel + '」读取到 ' + fRes.kept.filter(function (x) { return x.expertType === 'agent'; }).length + ' 个专家、' +
                  fRes.kept.filter(function (x) { return x.expertType === 'team'; }).length + ' 个专家团（仅显示文件完整可导入项）', fRes)
              : ('在「' + firstRel + '」中未找到文件完整可导入的专家包（已自动忽略卸载残留与残缺项）。');
            renderWbAll();
          });
        });
      }).catch(function (err) {
        if (sess !== wbState.sess) return;
        wbState.loading = false;
        wbState.statusNote = '读取所选文件夹失败：' + errText(err);
        renderWbAll();
      });
    });
    input.addEventListener('cancel', function () { if (!done) { done = true; cleanup(); } });
    input.click();
    return input;
  }
  window.__pmPickWbFolderForTest = pickWbFolder;

  function memberDisplayName(it, a, idx) {
    var n = String(a.name || '').trim();
    if (!n || /^[a-z0-9-]{3,}$/i.test(n) || n.length > 22) n = String(a.profession || '').trim() || it.name;
    if (n.length > 26) n = n.slice(0, 26);
    return n || ('成员' + (idx + 1));
  }

  function importWbSkillsForItem(it, res) {
    if (!wbState.withSkills) return Promise.resolve();
    var jobs = [];
    if (it.skillFileGroups && it.skillFileGroups.length) {
      it.skillFileGroups.slice(0, 40).forEach(function (g) {
        jobs.push({ group: g });
      });
    } else {
      (it.skills || []).slice(0, 40).forEach(function (sk) {
        jobs.push({ meta: sk });
      });
    }
    var seq = Promise.resolve();
    jobs.forEach(function (job) {
      seq = seq.then(function () {
        var buildP;
        if (job.group) {
          var files = job.group.files, total = 0;
          // SKILL.md 本体始终保留（后续 installSkillFolderSafe 按预算安全处理）；附属附件限小体积控制请求体大小
          var okFiles = files.filter(function (x) {
            if (!x.rel || x.rel.indexOf('..') >= 0 || x.rel.charAt(0) === '/') return false;
            if (x.rel === 'SKILL.md' || /\/SKILL\.md$/i.test(x.rel)) return true;
            if (x.file.size > 20 * 1024) return false;
            total += x.file.size;
            return total <= 20 * 1024;
          }).slice(0, 40);
          if (!okFiles.some(function (x) { return x.rel === 'SKILL.md'; })) return;
          var bp = Promise.resolve([]);
          okFiles.forEach(function (x) {
            bp = bp.then(function (arr) {
              return x.file.arrayBuffer().then(function (buf) {
                arr.push({ path: x.rel, bytes: b64OfBuf(buf) });
                return arr;
              });
            });
          });
          buildP = bp;
        } else {
          var nm = kebabSkillName(job.meta.name);
          var ds = cleanSkillDesc(job.meta.desc);
          var md = '---\nname: ' + nm + '\ndescription: ' + JSON.stringify(ds) + '\n---\n\n# ' + nm + '\n\n来自 WorkBuddy 专家包「' + it.name + '」的附带技能。\n';
          buildP = Promise.resolve([{ path: 'SKILL.md', content: md }]);
        }
        return buildP.then(function (payload) {
          if (!payload) return;
          var opts = { files: payload };
          // 若已知技能在磁盘上的目录，优先让后端直接读取目录（不占 32KB 请求体限制且保留完整附件）
          var absBase = String(it.path || '').replace(/\\/g, '/');
          var isAbsBase = /^[A-Za-z]:\//.test(absBase) || absBase.indexOf('/') === 0;
          if (isAbsBase && job.group && job.group.dir) {
            opts.directory = absBase.replace(/\/+$/, '') + '/skills/' + job.group.dir;
          } else if (isAbsBase && job.meta) {
            opts.directory = absBase.replace(/\/+$/, '') + '/skills/' + kebabSkillName(job.meta.name);
          }
          var handleOk = function (r2) {
            res.skillsAdded++;
            var sid = (r2 && (r2.skill_id || (r2.skill && r2.skill.id))) || (job.meta && kebabSkillName(job.meta.name)) || '';
            if (sid) return eco('set_skill_enabled', { skill_id: sid, enabled: true, auto_match: false }).catch(function () {});
          };
          var onErr = function (e2) {
            var em = errText(e2);
            if (/已安装|已存在|同名|冲突|exist/i.test(em)) { res.skillsSkipped++; return; }
            // directory 直读失败时（例如技能目录名与 name 不同）回退小体积 files 方式再试一次
            if (opts.directory && payload && payload.length) {
              opts.directory = '';
              return installSkillFolderSafe(opts).then(handleOk).catch(function (e3) {
                var em3 = errText(e3);
                if (/已安装|已存在|同名|冲突|exist/i.test(em3)) { res.skillsSkipped++; return; }
                res.skillsSkipped++;
                res.skillErrs.push(em3);
              });
            }
            res.skillsSkipped++;
            res.skillErrs.push(em);
          };
          if (opts.directory) {
            return installSkillFolderSafe(opts).then(handleOk).catch(onErr);
          }
          return installSkillFolderSafe(opts).then(handleOk).catch(onErr);
        });
      });
    });
    return seq;
  }

  function runWbImport() {
    if (wbState.importing || wbState.loading) return;
    var chosen = wbState.items.filter(function (it) {
      return it.selected && !it.installed && it.status !== 'invalid' && isWbItemCompleteForImport(it);
    });
    if (!chosen.length) { toast('请先勾选要导入的专家或专家团'); return; }

    var sess = wbState.sess;
    wbState.importing = true;
    wbState.doneCount = 0;
    wbState.totalCount = chosen.length;
    chosen.forEach(function (it) { it.status = ''; it.statusMsg = ''; });
    renderWbBody();
    renderWbFooter();

    var summary = { ok: 0, fail: 0, skillsAdded: 0, skillsSkipped: 0, skillErrs: [], names: [] };

    function updateRowDom(it, posText) {
      if (sess !== wbState.sess) return;
      renderWbBody(true);
      renderWbFooter(posText);
    }

    var chain = Promise.resolve();
    chosen.forEach(function (it, idx) {
      chain = chain.then(function () {
        it.status = 'importing';
        updateRowDom(it, '（' + (idx + 1) + '/' + chosen.length + '）正在导入「' + it.name + '」');
        var per = { skillsAdded: 0, skillsSkipped: 0, skillErrs: [] };

        var pMain;
        if (it.sourceKind === 'local-md') {
          pMain = eco('import_local_expert', { path: it.filePath }).then(function (r) {
            var eid = (r && r.expert && r.expert.id) || it.key;
            it._importedId = eid;
          });
        } else if (it.expertType !== 'team') {
          var persona = String(it.persona || (it.agents[0] && it.agents[0].persona) || '').trim();
          if (!persona) persona = '你是「' + it.name + '」（' + (it.profession || it.description || '专业助手') + '）。请结合用户的具体任务，给出专业、严谨、结构化且可直接落地的交付成果。';
          var expId = safeWbId('wb-', it.key);
          pMain = saveExpertSafe({
            id: expId,
            name: String(it.name || '导入专家'),
            department: String(it.department || '自定义'),
            description: String(it.description || it.profession || ''),
            avatar_text: String(it.name || '专').slice(0, 1),
            avatar_color: it.color || '#2B6CB0',
            persona: persona
          }).then(function (r) { it._importedId = (r && r.expert && r.expert.id) || expId; });
        } else {
          var members = (it.agents || []).filter(function (a) { return a && String(a.persona || '').trim(); }).slice(0, 16);
          if (!members.length) members = (it.agents || []).slice(0, 16);
          if (!members.length) {
            members = [{ agentName: 'lead', name: it.name, profession: it.profession, persona: it.description || it.name }];
          }
          var tMembers = [];
          var mseq = Promise.resolve();
          members.forEach(function (a, mi) {
            mseq = mseq.then(function () {
              var mName = memberDisplayName(it, a, mi);
              var mId = safeWbId('wb-', it.key + '-' + (a.agentName || a.file || mi));
              var mPersona = String(a.persona || '').trim() ||
                ('你是「' + it.name + '」专家团的成员「' + mName + '」，负责方向：' + (a.profession || it.description || '专业协作') + '。请在团长协调下高质量完成分工并给出专业结论。');
              return saveExpertSafe({
                id: mId, name: mName,
                department: String(it.department || '自定义'),
                description: String(a.profession || it.description || ''),
                avatar_text: mName.slice(0, 1), avatar_color: it.color || '#5B4BD6',
                persona: mPersona
              }).then(function (r) {
                var realId = (r && r.expert && r.expert.id) || mId;
                var realName = (r && r.expert && r.expert.name) || mName;
                tMembers.push({ expert_id: realId, role: mi === 0 ? '团长' : String(a.profession || '成员').slice(0, 24) });
                if (mi === 0) it._leaderName = realName;
              });
            });
          });
          pMain = mseq.then(function () {
            var teamId = safeWbId('wb-team-', it.key);
            return eco('expert_team_create', {
              id: teamId, team_id: teamId,
              name: String(it.name || '导入专家团').slice(0, 110),
              description: String(it.description || it.profession || '').slice(0, 900),
              avatar_text: String(it.name || '团').slice(0, 1),
              avatar_color: it.color || '#5B4BD6',
              leader: tMembers[0].expert_id,
              members: tMembers,
              deliverables: []
            });
          });
        }

        return pMain.then(function () {
          return importWbSkillsForItem(it, per);
        }).then(function () {
          it.status = 'done';
          it.installed = true;
          it.selected = false;
          it.statusMsg = per.skillErrs.length ? (per.skillsAdded + ' 个附带技能已装，' + per.skillErrs.length + ' 个未装上') : (per.skillsAdded ? ('附带安装 ' + per.skillsAdded + ' 个技能') : '');
          summary.ok++;
          summary.names.push(it.name);
          summary.skillsAdded += per.skillsAdded;
          summary.skillsSkipped += per.skillsSkipped;
          summary.skillErrs = summary.skillErrs.concat(per.skillErrs);
          wbState.doneCount = idx + 1;
          updateRowDom(it);
        }).catch(function (err) {
          it.status = 'error';
          it.statusMsg = errText(err);
          summary.fail++;
          wbState.doneCount = idx + 1;
          updateRowDom(it);
        });
      });
    });

    return chain.then(function () {
      wbState.importing = false;
      var reloads = [];
      if (typeof window.__reloadExperts === 'function') reloads.push(Promise.resolve(window.__reloadExperts()).catch(function () {}));
      if (summary.skillsAdded > 0 && typeof window.__reloadSkillLibrary === 'function') {
        reloads.push(Promise.resolve(window.__reloadSkillLibrary()).catch(function () {}));
      }
      if (summary.skillsAdded > 0) reloads.push(sleep(300).then(function () { return fetchExistingExperts(); }).then(function () {}).catch(function () {}));
      return Promise.all(reloads).then(function () {
        if (sess !== wbState.sess) return;
        renderWbBody();
        renderWbFooter();
        if (typeof renderPlugins === 'function' && window.state && state.view === 'plugins') {
          try { renderPlugins(); } catch (e) {}
        }
        if (summary.fail === 0) {
          toast('已从 WorkBuddy 导入 ' + summary.ok + ' 项' + (summary.skillsAdded ? ('及 ' + summary.skillsAdded + ' 个附带技能') : '') + '，可在插件页使用');
        } else {
          toast('导入完成：成功 ' + summary.ok + ' 项，失败 ' + summary.fail + ' 项（可在列表中查看失败原因并重试）');
        }
      });
    });
  }

  function filteredWbItems() {
    var q = wbState.q.trim().toLowerCase();
    return wbState.items.filter(function (it) {
      if (wbState.filterType === '专家' && it.expertType !== 'agent') return false;
      if (wbState.filterType === '专家团' && it.expertType !== 'team') return false;
      if (q) {
        var hay = (it.name + ' ' + it.description + ' ' + it.profession + ' ' + (it.tags || []).join(' ')).toLowerCase();
        if (hay.indexOf(q) < 0) return false;
      }
      return true;
    });
  }

  function wbRowHtml(it) {
    var isTeam = it.expertType === 'team';
    var checked = !!it.selected && !it.installed && !it.importingDisabled;
    var selCls = (checked && !wbState.importing) ? ' is-sel' : '';
    var expanded = !!wbState.openKeys[it.key];
    var disabled = wbState.importing || it.installed || it.status === 'invalid';

    var meta = [];
    if (it.version) meta.push('v' + esc(it.version));
    if (isTeam) {
      var leadA = (it.agents && it.agents[0]) || null;
      var leadNm = leadA ? memberDisplayName(it, leadA, 0) : '';
      meta.push((it.agents || []).length + ' 位成员' + (leadNm ? ' · 团长 ' + esc(leadNm) : ''));
    }
    if (it.skills && it.skills.length) meta.push('附带 ' + it.skills.length + ' 个技能包');
    var rt = relTime(it.lastUsedAt);
    if (rt) meta.push(esc(rt));
    else if (it.path && it.sourceKind === 'local-md') meta.push('本地文件');

    var statusSide = '';
    if (it.status === 'importing') {
      statusSide = '<span class="pmx-mini-tag"><span class="pmx-spin" style="margin-right:5px"></span>导入中…</span>';
    } else if (it.installed || it.status === 'done') {
      statusSide = '<span class="pmx-done-pill">' + ICO.check + '已导入</span>';
    }

    var detailHtml = '';
    if (expanded) {
      var personaPreview = '';
      if (isTeam && it.agents && it.agents.length) {
        personaPreview = String(it.agents[0].persona || '').slice(0, 800);
      } else {
        personaPreview = String(it.persona || '').slice(0, 800);
      }
      detailHtml = '<div class="pmx-item-more">' +
        (isTeam && it.agents && it.agents.length
          ? '<div>成员与分工：' + it.agents.map(function (a, i) {
              return '<span class="pmx-mini-tag" style="margin:2px 4px 2px 0;display:inline-block">' + esc(memberDisplayName(it, a, i)) + (a.profession ? '（' + esc(a.profession) + '）' : '') + '</span>';
            }).join('') + '</div>'
          : '') +
        (it.initPrompt ? '<div' + (isTeam ? ' style="margin-top:6px"' : '') + '>开场白参考：「' + esc(it.initPrompt) + '」</div>' : '') +
        (it.path ? '<div style="margin-top:6px;opacity:.85">来源位置：' + esc(it.path) + '</div>' : '') +
        (personaPreview ? '<div style="margin-top:6px;font-weight:600">角色人设节选（导入后可在专家详情中查看全文）：</div><pre class="pmx-persona-pre">' + esc(personaPreview) + '</pre>' : '') +
        '</div>';
    }

    return '<div class="pmx-item' + selCls + '" data-wb-row="' + esc(it.key) + '">' +
      '<div class="pmx-item-top">' +
      '<label class="pmx-item-chk" style="cursor:pointer">' +
      '<input type="checkbox" class="pmx-chk" data-wb-check="' + esc(it.key) + '"' + (checked ? ' checked' : '') + (disabled ? ' disabled' : '') + ' aria-label="选择 ' + esc(it.name) + '">' +
      '</label>' +
      '<span class="pmx-av" style="background-color:' + esc(it.color || '#33465E') + ';color:#fff" aria-hidden="true">' + esc(String(it.name || '专').charAt(0)) +
      (isTeam ? '<span class="pmx-av-badge">团</span>' : '') + '</span>' +
      '<div class="pmx-item-info" data-wb-expand="' + esc(it.key) + '" role="button" tabindex="0" aria-expanded="' + expanded + '">' +
      '<div class="pmx-item-name"><span>' + esc(it.name) + '</span>' +
      '<span class="pmx-tag-type ' + (isTeam ? 't-team' : 't-agent') + '">' + (isTeam ? '专家团' : '专家') + '</span>' +
      (it.tags || []).slice(0, 2).map(function (t) { return '<span class="pmx-mini-tag">' + esc(t) + '</span>'; }).join('') +
      '</div>' +
      (it.description ? '<div class="pmx-item-desc">' + esc(it.description) + '</div>' : '') +
      (meta.length ? '<div class="pmx-item-meta">' + meta.map(function (m) { return '<span>' + m + '</span>'; }).join('') + '</div>' : '') +
      (it.statusMsg ? '<div class="pmx-item-meta" style="color:' + (it.status === 'error' ? '#D92D20' : '#2373B5') + '!important;margin-top:5px">' + esc(it.statusMsg) + '</div>' : '') +
      '</div>' +
      '<div class="pmx-item-side">' + statusSide +
      '<button type="button" class="pmx-link" data-wb-expand="' + esc(it.key) + '">' + (expanded ? '收起' : '详情') + '</button>' +
      '</div>' +
      '</div>' +
      detailHtml +
      '</div>';
  }

  function renderWbBody(keepScroll) {
    var body = byId('wbBody');
    if (!body) return;
    var top = body.scrollTop;
    if (wbState.loading) {
      body.innerHTML = '<div class="pmx-empty"><span class="pmx-spin" style="width:22px;height:22px;border-width:3px"></span>' +
        '<div class="pmx-empty-title">正在扫描本机 WorkBuddy 目录…</div><div class="pmx-empty-desc">读取插件清单、角色人设与附带技能信息</div></div>';
      return;
    }
    var list = filteredWbItems();
    if (!wbState.items.length) {
      body.innerHTML = '<div class="pmx-empty" style="padding-top:30px">' + ICO.wb +
        '<div class="pmx-empty-title">还未读取到本机专家列表</div>' +
        '<div class="pmx-empty-desc">' + esc(wbState.statusNote || '可以点击下方按钮选择电脑上 .workbuddy 的 plugins/marketplaces/experts/plugins 目录，或任意专家文件夹。') + '</div>' +
        '<button type="button" class="pmx-act pmx-primary" data-wb-pick>' + ICO.folder + '选择 WorkBuddy 文件夹读取</button></div>';
      return;
    }
    if (!list.length) {
      body.innerHTML = '<div class="pmx-empty"><div class="pmx-empty-title">没有匹配的专家</div>' +
        '<div class="pmx-empty-desc">试试切换上方「全部 / 专家 / 专家团」筛选，或清空搜索关键词。</div></div>';
      return;
    }
    body.innerHTML = '<div class="pmx-list">' + list.map(wbRowHtml).join('') + '</div>';
    if (keepScroll) body.scrollTop = top;
  }

  function renderWbHeaderExtras() {
    var tools = byId('wbTools');
    if (!tools) return;
    var cntA = wbState.items.filter(function (x) { return x.expertType === 'agent'; }).length;
    var cntT = wbState.items.filter(function (x) { return x.expertType === 'team'; }).length;
    tools.querySelectorAll('[data-wb-filter]').forEach(function (b) {
      var v = b.dataset.wbFilter;
      var label = v === '全部' ? ('全部 (' + wbState.items.length + ')') : (v === '专家' ? ('专家 (' + cntA + ')') : ('专家团 (' + cntT + ')'));
      b.textContent = label;
      b.classList.toggle('active', wbState.filterType === v);
    });
    var qInput = byId('wbQ');
    if (qInput && qInput.value !== wbState.q) qInput.value = wbState.q;
  }

  function renderWbFooter(posText) {
    var info = byId('wbFootInfo'), go = byId('wbImportGo'), allChk = byId('wbSelectAll');
    if (!info || !go) return;
    var list = filteredWbItems();
    var selectable = list.filter(function (it) { return !it.installed && it.status !== 'invalid'; });
    var selCount = selectable.filter(function (it) { return it.selected; }).length;
    var totalSelectedAll = wbState.items.filter(function (it) { return it.selected && !it.installed && it.status !== 'invalid'; }).length;

    if (wbState.importing) {
      var pct = wbState.totalCount ? Math.round(wbState.doneCount * 100 / wbState.totalCount) : 0;
      info.innerHTML = '<span class="pmx-prog"><span class="pmx-prog-bar" style="width:' + pct + '%;display:block"></span></span>' +
        '<span>' + esc(posText || ('正在导入（' + wbState.doneCount + '/' + wbState.totalCount + '）')) + '</span>';
    } else {
      var skillTotal = wbState.items.filter(function (x) { return !x.installed; }).reduce(function (s, x) { return s + (x.skills ? x.skills.length : 0); }, 0);
      info.innerHTML = '<span>已勾选 <b>' + totalSelectedAll + '</b> 项' + (wbState.withSkills && skillTotal ? (' · 可选附带技能共 ' + skillTotal + ' 个') : '') + '</span>';
    }

    go.disabled = wbState.importing || totalSelectedAll === 0;
    go.textContent = wbState.importing ? ('导入中（' + wbState.doneCount + '/' + wbState.totalCount + '）') : ('导入所选 (' + totalSelectedAll + ')');

    if (allChk) {
      allChk.checked = selectable.length > 0 && selectable.every(function (x) { return x.selected; });
      allChk.indeterminate = selCount > 0 && !allChk.checked;
      allChk.disabled = wbState.importing;
    }
    renderWbHeaderExtras();
    var srcNote = byId('wbSrcNote'), dot = byId('wbSrcDot'), skToggle = byId('wbWithSkills');
    if (srcNote) srcNote.textContent = wbState.statusNote;
    if (dot) dot.classList.toggle('is-load', wbState.loading || wbState.importing);
    if (skToggle) skToggle.checked = wbState.withSkills;
  }

  function renderWbAll() {
    renderWbBody();
    renderWbFooter();
  }

  function openWbImportModal() {
    wbState.sess++;
    wbState.importing = false;
    wbState.filterType = '全部';
    wbState.q = '';
    wbState.openKeys = {};
    window.plugModalState = { kind: 'wb-import', name: '从 WorkBuddy 导入', connecting: false };

    var html =
      '<div class="pmx-head">' +
      '<span class="pmx-head-ico" aria-hidden="true">' + ICO.wb + '</span>' +
      '<div class="pmx-head-txt"><h3>从 WorkBuddy 导入</h3>' +
      '<p>把电脑上 WorkBuddy 已安装、使用过的专家与专家团一键迁移到研伴，保留人设、成员分工与附带技能</p></div>' +
      '</div>' +
      '<div class="pmx-src-wrap"><div class="pmx-src">' +
      '<div class="pmx-src-row">' +
      '<span class="pmx-src-lab"><span class="pmx-dot" id="wbSrcDot"></span>来源目录</span>' +
      '<input type="text" class="pmx-path-input" id="wbRootInput" value="' + esc(wbState.root) + '" placeholder="留空自动查找本机 WorkBuddy 专家目录，或填写/选择文件夹" spellcheck="false" aria-label="WorkBuddy 来源目录路径">' +
      '<button type="button" class="pmx-act pmx-ghost pmx-sm" id="wbRescanBtn" data-wb-rescan>' + ICO.refresh + '重新扫描</button>' +
      '<button type="button" class="pmx-act pmx-primary pmx-sm" data-wb-pick>' + ICO.folder + '选择文件夹读取</button>' +
      '</div>' +
      '<div class="pmx-src-note" id="wbSrcNote"></div>' +
      '</div></div>' +
      '<div class="pmx-src-wrap" style="padding-bottom:10px">' +
      '<div class="pmx-tools" id="wbTools">' +
      '<div class="pmx-seg" role="tablist" aria-label="按类型筛选">' +
      '<button type="button" class="pmx-seg-b active" data-wb-filter="全部">全部</button>' +
      '<button type="button" class="pmx-seg-b" data-wb-filter="专家">专家</button>' +
      '<button type="button" class="pmx-seg-b" data-wb-filter="专家团">专家团</button>' +
      '</div>' +
      '<div class="pmx-tools-r"><label class="pmx-search">' + ICO.search +
      '<input type="text" id="wbQ" placeholder="搜索名称、简介或标签…" autocomplete="off" aria-label="搜索可导入的专家"></label>' +
      '</div></div>' +
      '<div class="pmx-opts">' +
      '<span class="pmx-opts-l"><span>选择要导入的项目</span><button type="button" class="pmx-link" id="wbToggleAllLink">全选 / 全不选</button></span>' +
      '<label class="pmx-chk-label"><input type="checkbox" class="pmx-chk" id="wbWithSkills" checked>同时导入附带技能包</label>' +
      '</div>' +
      '</div>' +
      '<div class="pmx-body" id="wbBody"><div class="pmx-empty">准备读取…</div></div>' +
      '<div class="pmx-foot">' +
      '<div class="pmx-foot-info" id="wbFootInfo"></div>' +
      '<div class="pmx-foot-acts">' +
      '<button type="button" class="pmx-act pmx-ghost" data-plug-close>完成</button>' +
      '<button type="button" class="pmx-act pmx-primary" id="wbImportGo" data-wb-go>导入所选</button>' +
      '</div></div>';

    openPlugModal(html, '从 WorkBuddy 导入');
    byId('plugModal').classList.add('pm-wide');
    loadWbScan();
  }
  window.openWbImportModal = openWbImportModal;

  /* ================= 二、从仓库安装（skill-manager 式一键安装商店） ================= */
  var storeState = {
    open: false,
    sess: 0,
    q: '',
    cat: '全部',
    sort: '综合',
    itemsByKey: {},
    busy: {},
    installedIds: {},
    installedNames: {},
    onlineRows: null,
    onlineBusy: false,
    onlineErr: '',
    onlineQ: ''
  };

  function storeItemKey(it) { return (it.repo || '') + '::' + (it.subPath || it.id || it.title); }

  function formatItem(key, obj) { return obj; }

  function buildStoreMap() {
    PM_STORE_CATALOG.forEach(function (it) {
      var copy = Object.assign({}, it);
      copy.kind = 'curated';
      copy.key = storeItemKey(copy);
      storeState.itemsByKey[copy.key] = copy;
    });
  }

  function isStoreItemInstalled(it) {
    if (it.id && storeState.installedIds[it.id.toLowerCase()]) return true;
    if (it.title && storeState.installedNames[it.title.toLowerCase()]) return true;
    if (it.skillId && storeState.installedIds[String(it.skillId).toLowerCase()]) return true;
    return false;
  }

  function loadStoreInstalled(forceRender) {
    return eco('skill_library', {}).then(function (r) {
      var list = (r && (r.installed || r.skills)) || [];
      storeState.installedIds = {};
      storeState.installedNames = {};
      list.forEach(function (s) {
        if (s.id) storeState.installedIds[String(s.id).toLowerCase()] = true;
        if (s.name) storeState.installedNames[String(s.name).toLowerCase()] = true;
      });
      if (forceRender && storeState.open) renderStoreBody(true);
    }).catch(function () {});
  }

  function storeScore(it, q) {
    if (!q) return 1;
    var s = 0, ql = q.toLowerCase();
    if (it.title && it.title.toLowerCase().indexOf(ql) >= 0) s += 10;
    if (it.id && it.id.toLowerCase().indexOf(ql) >= 0) s += 10;
    if (it.desc && it.desc.toLowerCase().indexOf(ql) >= 0) s += 6;
    if ((it.owner && it.owner.toLowerCase().indexOf(ql) >= 0) || (it.repo && it.repo.toLowerCase().indexOf(ql) >= 0)) s += 3;
    if (it.cat && it.cat.toLowerCase().indexOf(ql) >= 0) s += 4;
    return s;
  }

  function parseGitHubLink(q) {
    q = String(q || '').trim();
    var m = /github\.com\/([^/\s]+)\/([^/\s]+?)(?:\.git)?(?:\/tree\/([^/\s]+)\/([^\s?#]+))?\/?$/i.exec(q);
    if (!m) return null;
    var owner = m[1], repo = m[2], sub = m[4] ? m[4].replace(/^\/+|\/+$/g, '') : '';
    if (/SKILL\.md$/i.test(sub)) sub = sub.replace(/\/SKILL\.md$/i, '');
    var id = sub ? sub.split('/').pop() : repo;
    return {
      key: 'custom:' + owner + '/' + repo + '/' + sub,
      kind: 'custom',
      id: id,
      title: '安装链接中的技能：' + id,
      en: owner + '/' + repo + (sub ? ' · ' + sub : ''),
      desc: '将从公开 GitHub 仓库 ' + owner + '/' + repo + (sub ? ' 的子目录 ' + sub : ' 根目录') + ' 拉取 SKILL.md 与配套文本资源安装（不执行脚本）。',
      repo: owner + '/' + repo,
      owner: owner,
      subPath: sub,
      url: sub ? ('https://github.com/' + owner + '/' + repo) : ('https://github.com/' + owner + '/' + repo),
      cat: '自定义仓库',
      stars: 0
    };
  }

  function storeListFiltered() {
    var q = storeState.q.trim();
    var rows = [];
    PM_STORE_CATALOG.forEach(function (it, idx) {
      var key = storeItemKey(it);
      var item = storeState.itemsByKey[key];
      if (!item) { item = Object.assign({ kind: 'curated', key: key }, it); storeState.itemsByKey[key] = item; }
      var sc = storeScore(item, q);
      if (sc <= 0) return;
      if (storeState.cat === '已安装') {
        if (!isStoreItemInstalled(item)) return;
      } else if (storeState.cat !== '全部') {
        if (item.cat !== storeState.cat) return;
      }
      rows.push({ item: item, sc: sc, idx: idx });
    });
    rows.sort(function (a, b) {
      if (q) {
        if (b.sc !== a.sc) return b.sc - a.sc;
        if (storeState.sort === '星标') return b.item.stars - a.item.stars;
        return (b.item.stars - a.item.stars) || (a.idx - b.idx);
      }
      if (storeState.sort === '星标') return b.item.stars - a.item.stars;
      return a.idx - b.idx;
    });
    var out = rows.map(function (r) { return r.item; });

    // 自定义 GitHub 链接置顶卡片
    var custom = parseGitHubLink(q);
    if (custom) {
      if (!storeState.itemsByKey[custom.key]) storeState.itemsByKey[custom.key] = custom;
      out.unshift(storeState.itemsByKey[custom.key]);
    }

    if (storeState.onlineRows && q && storeState.onlineQ === q) {
      storeState.onlineRows.forEach(function (m) {
        if (!m || !m.source || !m.skillId) return;
        var sub = m.skillId;
        // skills.sh 的 url 形如 https://skills.sh/<owner>/<repo>/<skillId>；仓库内子目录未知，传 skillId 由后端按后缀匹配 SKILL.md
        var item = {
          key: 'online:' + m.source + '/' + m.skillId,
          kind: 'online',
          id: m.skillId,
          title: m.skillId,
          en: m.source,
          desc: '来自 skills.sh 技能市场的社区技能，来源仓库 ' + m.source + '。点击安装将在线拉取 SKILL.md 与配套文本资源。',
          repo: m.source,
          owner: String(m.source).split('/')[0] || '',
          subPath: '',
          skillId: m.skillId,
          marketId: m.source + '/' + m.skillId,
          url: m.url || ('https://skills.sh/' + m.source + '/' + m.skillId),
          cat: '技能市场',
          stars: 0
        };
        if (!storeState.itemsByKey[item.key]) storeState.itemsByKey[item.key] = item;
        var found = out.some(function (x) { return x.key === item.key || (x.id === item.id && x.repo === item.repo); });
        if (!found) {
          var sc = storeScore(item, q);
          if (sc > 0 || storeState.cat === '全部') out.push(storeState.itemsByKey[item.key]);
        }
      });
    }
    return out;
  }

  function storeBtnHtml(it) {
    var key = it.key, k = esc(key);
    if (storeState.busy[key]) {
      return '<button type="button" class="pmx-inst is-busy" disabled><span class="pmx-spin"></span>安装中…</button>';
    }
    if (isStoreItemInstalled(it)) {
      return '<button type="button" class="pmx-inst is-done" data-store-installed="' + k + '" aria-label="已安装 ' + esc(it.title || it.id) + '">' + ICO.check + '已安装</button>';
    }
    return '<button type="button" class="pmx-inst" data-store-install="' + k + '" aria-label="安装 ' + esc(it.title || it.id) + '">' + ICO.downloadSm + '安装</button>';
  }

  function storeCardHtml(it) {
    var st = CAT_STYLE[it.cat] || { bg: '#E8F1FB', color: '#2563A8' };
    var letter = String(it.id || it.title || 'S').charAt(0).toUpperCase();
    var starHtml = it.stars ? '<span class="pmx-stars">' + ICO.star + fmtStars(it.stars) + '</span>' : '<span>skills.sh</span>';
    var link = it.url ? '<a class="pmx-s-link" href="' + esc(it.url) + '" target="_blank" rel="noopener noreferrer" title="查看来源仓库" aria-label="查看来源仓库">' + ICO.ext + '</a>' : '';
    return '<article class="pmx-scard' + (it.kind === 'custom' ? ' is-custom' : '') + '" data-store-card="' + esc(it.key) + '">' +
      '<div class="pmx-sc-top">' +
      '<span class="pmx-s-ico" style="background-color:' + st.bg + ';color:' + st.color + '" aria-hidden="true">' + esc(letter) + '</span>' +
      '<div class="pmx-s-names">' +
      '<div class="pmx-s-title" title="' + esc(it.title) + '">' + esc(it.title) + '</div>' +
      '<div class="pmx-s-en" title="' + esc(it.en || it.id) + '">' + esc(it.id !== it.title ? it.id : (it.en || '')) + '</div>' +
      '</div>' +
      '<div data-store-btn-wrap="' + esc(it.key) + '">' + storeBtnHtml(it) + '</div>' +
      '</div>' +
      '<p class="pmx-s-desc">' + esc(it.desc) + '</p>' +
      '<div class="pmx-s-meta">' + starHtml +
      '<span class="pmx-s-repo" title="' + esc(it.repo) + '">' + esc(it.kind === 'custom' ? 'GitHub 仓库' : it.repo) + '</span>' +
      link + '</div>' +
      '</article>';
  }

  function renderStoreBody(keepScroll) {
    var body = byId('storeBody');
    if (!body) return;
    var top = body.scrollTop;
    var list = storeListFiltered();
    var html = '';
    if (!list.length) {
      html += '<div class="pmx-empty"><div class="pmx-empty-title">' +
        (storeState.cat === '已安装' ? '还没有从商店安装的技能' : '精选库里没有找到「' + esc(storeState.q) + '」') + '</div>' +
        '<div class="pmx-empty-desc">' +
        (storeState.cat === '已安装' ? '切换到「全部」或分类标签，点击卡片上的「安装」即可一键添加。' : '可以换个中英文关键词，或直接粘贴 GitHub 仓库链接一键安装；也可以点下方按钮在线搜索技能市场。') +
        '</div></div>';
    } else {
      html += '<div class="pmx-grid">' + list.map(storeCardHtml).join('') + '</div>';
    }

    if (storeState.cat !== '已安装') {
      var q = storeState.q.trim();
      if (q.length >= 2 && !parseGitHubLink(q)) {
        if (storeState.onlineBusy) {
          html += '<button type="button" class="pmx-online-btn" disabled><span class="pmx-spin"></span>正在搜索 skills.sh 技能市场…</button>';
        } else {
          html += '<button type="button" class="pmx-online-btn" data-store-online="1">' + ICO.search + '在 skills.sh 在线市场继续搜索「' + esc(q) + '」的更多社区技能</button>';
        }
      }
      if (storeState.onlineErr) {
        html += '<p style="margin:8px 2px 0;font-size:12px;color:#C2410C!important;line-height:1.6">在线市场检索提示：' + esc(storeState.onlineErr) + '</p>';
      }
    }
    body.innerHTML = html;
    if (keepScroll) body.scrollTop = top;

    // toolbar active states
    document.querySelectorAll('#storeBar [data-store-cat]').forEach(function (b) {
      b.classList.toggle('active', b.dataset.storeCat === storeState.cat);
    });
    document.querySelectorAll('#storeBar [data-store-sort]').forEach(function (b) {
      b.classList.toggle('active', b.dataset.storeSort === storeState.sort);
    });
    var si = byId('storeQ');
    if (si && si.value !== storeState.q) si.value = storeState.q;

    var footL = byId('storeFootInfo');
    if (footL) {
      var installedTotal = PM_STORE_CATALOG.filter(function (it) { return isStoreItemInstalled(it); }).length;
      footL.innerHTML = '<span>精选库共 <b>' + PM_STORE_CATALOG.length + '</b> 个已核验技能 · 已安装 <b>' + installedTotal + '</b> 个</span>';
    }
  }

  function marketIdForItem(it) {
    if (it.marketId) return it.marketId;
    if (it.kind === 'custom' || it.subPath) {
      return it.repo + '/' + (it.subPath || 'SKILL.md');
    }
    return it.repo + '/' + (it.id || 'SKILL.md');
  }

  function shortErr(s) {
    s = String(s || '').replace(/^失败：/, '');
    return s.length > 110 ? s.slice(0, 110) + '…' : s;
  }

  function installStoreItem(key) {
    var it = storeState.itemsByKey[key];
    if (!it) return;
    if (storeState.busy[key]) return;
    if (isStoreItemInstalled(it)) { toast('「' + (it.title || it.id) + '」已安装'); return; }
    var sess = storeState.sess;
    storeState.busy[key] = true;
    updateStoreBtnDom(key);

    var repoUrl = 'https://github.com/' + it.repo;
    var pMarket = eco('skill_market_install', {
      market_id: marketIdForItem(it),
      id: it.skillId || it.id || '',
      query: it.skillId || it.id || ''
    });

    var pInstall = pMarket.then(function (r) {
      return { res: r, via: 'market' };
    }).catch(function (e1) {
      // 市场源限流 / 路径解析失败时回退 git 克隆子目录（不依赖 GitHub API 匿名额度）
      return eco('install_skill_git', { url: repoUrl, subdirectory: it.subPath || '' }).then(function (r) {
        return { res: r, via: 'git' };
      }).catch(function (e2) {
        var m1 = shortErr(e1), m2 = shortErr(e2);
        var both = m1 + '；Git：' + m2;
        if (/已安装|已存在|同名|exist/i.test(m1) || /已安装|已存在|同名|exist/i.test(m2)) {
          return { res: { ok: true, already: true }, via: 'dup' };
        }
        throw new Error(both);
      });
    });

    return pInstall.then(function (out) {
      delete storeState.busy[key];
      var r = out.res || {};
      var sid = r.skill_id || (r.skill && r.skill.id) || it.skillId || it.id || '';
      // 标记已安装（同时登记中英文标识，保证卡片立即变为已安装）
      storeState.installedIds[String(it.id || '').toLowerCase()] = true;
      if (it.skillId) storeState.installedIds[String(it.skillId).toLowerCase()] = true;
      if (it.title) storeState.installedNames[String(it.title).toLowerCase()] = true;
      if (sid) storeState.installedIds[String(sid).toLowerCase()] = true;

      // 尽力立即启用，确保可在对话「+ → 技能」直接调用
      if (sid) {
        eco('set_skill_enabled', { skill_id: sid, enabled: true, auto_match: false }).catch(function () {});
      }
      if (typeof window.__reloadSkillLibrary === 'function') {
        setTimeout(function () { window.__reloadSkillLibrary(); }, 60);
      }
      if (storeState.open && sess === storeState.sess) {
        updateStoreBtnDom(key);
        renderStoreFootOnly();
      }
      toast('已安装并启用「' + (it.title || it.id) + '」，可在技能页或对话「+ → 技能」中调用');
    }).catch(function (err) {
      delete storeState.busy[key];
      if (storeState.open && sess === storeState.sess) updateStoreBtnDom(key);
      toast('「' + (it.title || it.id) + '」安装失败：' + shortErr(err));
    });
  }

  function updateStoreBtnDom(key) {
    var wraps = document.querySelectorAll('#storeBody [data-store-btn-wrap]');
    for (var i = 0; i < wraps.length; i++) {
      if (wraps[i].getAttribute('data-store-btn-wrap') === key) {
        var it = storeState.itemsByKey[key];
        if (it) wraps[i].innerHTML = storeBtnHtml(it);
      }
    }
  }

  function renderStoreFootOnly() {
    var footL = byId('storeFootInfo');
    if (footL) {
      var installedTotal = PM_STORE_CATALOG.filter(function (it) { return isStoreItemInstalled(it); }).length;
      footL.innerHTML = '<span>精选库共 <b>' + PM_STORE_CATALOG.length + '</b> 个已核验技能 · 已安装 <b>' + installedTotal + '</b> 个</span>';
    }
  }

  function runStoreOnlineSearch() {
    var q = storeState.q.trim();
    if (q.length < 2 || storeState.onlineBusy) return;
    storeState.onlineBusy = true;
    storeState.onlineErr = '';
    storeState.onlineQ = q;
    renderStoreBody(true);
    fetch('/migration/skills/search?' + new URLSearchParams({ q: q }), { cache: 'no-store' })
      .then(function (r) { return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; }); })
      .then(function (out) {
        storeState.onlineBusy = false;
        if (storeState.q.trim() !== q) return;
        var rows = null;
        try { rows = JSON.parse(out.text); } catch (e) {}
        if (!out.ok || !Array.isArray(rows)) {
          storeState.onlineErr = (rows && rows.error) || (out.status === 404 ? '未连接桌面核心（技能市场在线接口不可用），可直接使用上方精选库或粘贴 GitHub 链接安装。' : '在线市场暂时不可达（HTTP ' + out.status + '）。');
          storeState.onlineRows = [];
        } else {
          storeState.onlineRows = rows.filter(function (m) {
            return m && m.source && m.skillId;
          });
          if (!storeState.onlineRows.length) toast('在线市场没有找到与「' + q + '」匹配的技能');
        }
        renderStoreBody(true);
      })
      .catch(function (err) {
        storeState.onlineBusy = false;
        storeState.onlineErr = '在线市场检索失败：' + errText(err);
        renderStoreBody(true);
      });
  }

  function openSkillStoreModal() {
    storeState.sess++;
    storeState.open = true;
    storeState.q = '';
    storeState.cat = '全部';
    storeState.sort = '综合';
    storeState.busy = {};
    storeState.onlineRows = null;
    storeState.onlineBusy = false;
    storeState.onlineErr = '';
    storeState.onlineQ = '';
    storeState.itemsByKey = {};
    buildStoreMap();
    window.plugModalState = { kind: 'skill-store', name: '从仓库安装', connecting: false };

    var chipsHtml = STORE_CATS.map(function (c) {
      return '<button type="button" class="pmx-chip' + (c === '全部' ? ' active' : '') + '" data-store-cat="' + esc(c) + '">' + esc(c) + '</button>';
    }).join('');

    var html =
      '<div class="pmx-head">' +
      '<span class="pmx-head-ico pmx-ico-store" aria-hidden="true">' + ICO.store + '</span>' +
      '<div class="pmx-head-txt"><h3>从仓库安装技能</h3>' +
      '<p>参考 skill-manager 聚合 GitHub 社区技能目录：支持中文搜索、星标排序与一键安装整个技能目录</p></div>' +
      '</div>' +
      '<div class="pmx-store-bar" id="storeBar">' +
      '<div class="pmx-store-search-row">' +
      '<label class="pmx-store-search">' + ICO.search +
      '<input type="text" id="storeQ" placeholder="搜索技能名称、中文用途或作者（也可直接粘贴 GitHub 技能链接）…" autocomplete="off" aria-label="搜索仓库技能"></label>' +
      '<div class="pmx-sort" role="group" aria-label="排序方式">' +
      '<button type="button" class="pmx-sort-b active" data-store-sort="综合">综合推荐</button>' +
      '<button type="button" class="pmx-sort-b" data-store-sort="星标">星标优先</button>' +
      '</div></div>' +
      '<div class="pmx-chips" role="tablist" aria-label="技能分类">' + chipsHtml + '</div>' +
      '</div>' +
      '<div class="pmx-body" id="storeBody"></div>' +
      '<div class="pmx-foot">' +
      '<div class="pmx-foot-info" id="storeFootInfo"></div>' +
      '<div class="pmx-foot-acts">' +
      '<button type="button" class="pmx-act pmx-ghost" data-store-git-form>' + ICO.folder + '从 Git 仓库 URL 安装…</button>' +
      '<button type="button" class="pmx-act pmx-primary" data-plug-close>完成</button>' +
      '</div></div>';

    openPlugModal(html, '从仓库安装技能');
    byId('plugModal').classList.add('pm-wide');
    renderStoreBody();
    loadStoreInstalled(true);
    setTimeout(function () {
      var s = byId('storeQ');
      if (s && storeState.open) { try { s.focus({ preventScroll: true }); } catch (e) { s.focus(); } }
    }, 80);
  }
  window.openSkillStoreModal = openSkillStoreModal;

  /* ================= 弹窗内部事件委托（绑定在常驻 #plugModal 上） ================= */
  function wireModalEvents() {
    var modal = byId('plugModal');
    if (!modal || modal.__pmHubWired) return;
    modal.__pmHubWired = true;

    modal.addEventListener('click', function (e) {
      var t = e.target;
      if (!t || !t.closest) return;

      /* ---- WorkBuddy 导入事件 ---- */
      if (t.closest('[data-wb-pick]')) { e.preventDefault(); pickWbFolder(); return; }
      if (t.closest('[data-wb-rescan]')) {
        e.preventDefault();
        var rootInp = byId('wbRootInput');
        var newRoot = rootInp ? rootInp.value.trim() : wbState.root;
        // 路径留空时由桌面后端自动定位本机 WorkBuddy 专家目录，再扫一次。
        loadWbScan(newRoot);
        return;
      }
      var filt = t.closest('[data-wb-filter]');
      if (filt) {
        if (wbState.importing) return;
        wbState.filterType = filt.dataset.wbFilter;
        renderWbBody();
        renderWbFooter();
        return;
      }
      if (t.closest('#wbToggleAllLink')) {
        if (wbState.importing) return;
        var list = filteredWbItems().filter(function (it) { return !it.installed && it.status !== 'invalid'; });
        var allOn = list.length > 0 && list.every(function (it) { return it.selected; });
        list.forEach(function (it) { it.selected = !allOn; });
        renderWbBody(true);
        renderWbFooter();
        return;
      }
      if (t.closest('[data-wb-go]')) { e.preventDefault(); runWbImport(); return; }
      var expEl = t.closest('[data-wb-expand]');
      if (expEl && !t.closest('label')) {
        var k = expEl.getAttribute('data-wb-expand');
        wbState.openKeys[k] = !wbState.openKeys[k];
        renderWbBody(true);
        renderWbFooter();
        return;
      }

      /* ---- 从仓库安装商店事件 ---- */
      if (t.closest('[data-store-git-form]')) {
        e.preventDefault();
        closePlugModal();
        if (typeof window.plugAddAction === 'function') {
          setTimeout(function () { window.plugAddAction('从 Git 安装技能'); }, 40);
        }
        return;
      }
      var catB = t.closest('[data-store-cat]');
      if (catB) {
        storeState.cat = catB.dataset.storeCat;
        renderStoreBody();
        return;
      }
      var sortB = t.closest('[data-store-sort]');
      if (sortB) {
        storeState.sort = sortB.dataset.storeSort;
        renderStoreBody(true);
        return;
      }
      var insB = t.closest('[data-store-install]');
      if (insB) {
        e.preventDefault();
        installStoreItem(insB.getAttribute('data-store-install'));
        return;
      }
      var doneB = t.closest('[data-store-installed]');
      if (doneB) {
        toast('已安装，可在技能页「已安装」区管理开关或卸载');
        return;
      }
      if (t.closest('[data-store-online]')) {
        e.preventDefault();
        runStoreOnlineSearch();
        return;
      }
    });

    modal.addEventListener('change', function (e) {
      var t = e.target;
      if (!t) return;
      if (t.hasAttribute('data-wb-check')) {
        var key = t.getAttribute('data-wb-check');
        wbState.items.forEach(function (it) { if (it.key === key) it.selected = !!t.checked; });
        var row = modal.querySelector('[data-wb-row="' + (window.CSS && CSS.escape ? CSS.escape(key) : key) + '"]');
        if (row) row.classList.toggle('is-sel', !!t.checked && !t.disabled);
        renderWbFooter();
        return;
      }
      if (t.id === 'wbWithSkills') {
        wbState.withSkills = !!t.checked;
        renderWbFooter();
      }
    });

    modal.addEventListener('input', function (e) {
      var t = e.target;
      if (!t) return;
      if (t.id === 'wbQ') {
        wbState.q = t.value;
        renderWbBody(true);
        renderWbFooter();
      } else if (t.id === 'storeQ') {
        storeState.q = t.value;
        storeState.onlineRows = null;
        storeState.onlineErr = '';
        renderStoreBody(true);
      } else if (t.id === 'wbRootInput') {
        wbState.root = t.value;
      }
    });

    modal.addEventListener('keydown', function (e) {
      var t = e.target;
      if (!t) return;
      if (t.id === 'wbRootInput' && e.key === 'Enter') {
        e.preventDefault();
        var v = t.value.trim();
        if (v) loadWbScan(v); else toast('目录路径不能为空');
      }
      if (t.hasAttribute('data-wb-expand') && (e.key === 'Enter' || e.key === ' ')) {
        e.preventDefault();
        var k = t.getAttribute('data-wb-expand');
        wbState.openKeys[k] = !wbState.openKeys[k];
        renderWbBody(true);
      }
    });
  }

  function init() {
    setupMenuAndHooks();
    wireModalEvents();
    buildStoreMap();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
