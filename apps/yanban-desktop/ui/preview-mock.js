/* 研伴纯前端功能演示层（仅本地 HTTP 静态预览生效）。
 * 不连接 Go 后端：接管 /migration/* 请求并在浏览器内存中维护状态，
 * 让安装、登录、启停、增删改查、对话流式回复、导出等交互全部可点可用。
 * 正式 Wails 桌面版（wails.localhost 等来源）不会触发本文件逻辑。
 */
(() => {
  'use strict';

  const host = location.hostname;
  const isFilePreview = location.protocol === 'file:';
  const isLocalPreview = (((location.protocol === 'http:' || location.protocol === 'https:') &&
    (host === 'localhost' || host === '127.0.0.1')) || isFilePreview) &&
    new URLSearchParams(location.search).get('demo') !== '0';
  if (!isLocalPreview || window.__YANBAN_PREVIEW_DEMO__) return;

  window.__YANBAN_PREVIEW_DEMO__ = true;
  const url = new URL(location.href);
  url.searchParams.set('runtime', 'wails');
  url.searchParams.set('preview', '1');
  try { history.replaceState(null, '', url.pathname + url.search + url.hash); } catch (e) { /* file:// 下忽略 */ }

  const DEMO_QR_BASE64 = 'data:image/png;base64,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';
  const now = Date.now();
  const clone = (v) => JSON.parse(JSON.stringify(v));
  const uid = (prefix) => prefix + '-' + Math.random().toString(36).slice(2, 9);
  const toast = (msg) => { if (typeof window.toast === 'function') window.toast(String(msg)); };

  // 演示模式下弹确认直接视为用户确认，避免原生阻塞弹窗打断浏览；prompt 用默认值。
  window.confirm = () => true;
  window.prompt = (msg, def) => (def !== undefined ? String(def) : '');
  window.open = (u) => {
    toast('演示模式：已模拟打开外部页面/授权窗口（不跳转外部站点）');
    return { focus() {}, close() {} };
  };

  const EFFORTS = ['low', 'medium', 'high', 'xhigh'];
  const CLI_CATALOG = {
    claude: {
      label: 'Claude Code',
      models: [
        { id: 'claude-sonnet-4-5', display_name: 'Claude Sonnet 4.5', efforts: EFFORTS, default_effort: 'high' },
        { id: 'claude-opus-4-5', display_name: 'Claude Opus 4.5', efforts: EFFORTS, default_effort: 'high' },
        { id: 'claude-haiku-4-5', display_name: 'Claude Haiku 4.5', efforts: EFFORTS, default_effort: 'medium' },
      ],
    },
    codex: {
      label: 'Codex CLI',
      models: [
        { id: 'gpt-5.2-codex', display_name: 'GPT-5.2 Codex', efforts: EFFORTS, default_effort: 'high' },
        { id: 'gpt-5.1-codex-mini', display_name: 'GPT-5.1 Codex Mini', efforts: ['low', 'medium', 'high'], default_effort: 'medium' },
      ],
    },
    antigravity: {
      label: 'Antigravity CLI',
      models: [
        { id: 'gemini-3-pro', display_name: 'Gemini 3 Pro', efforts: EFFORTS, default_effort: 'high' },
        { id: 'gemini-3-flash', display_name: 'Gemini 3 Flash', efforts: ['minimal', 'low', 'medium', 'high'], default_effort: 'low' },
      ],
    },
  };

  // 初始：Claude Code 已接通；Codex / Antigravity 留给你亲手点「安装」「登录」。
  const clis = {
    claude: { id: 'claude', detected: true, version: '2.1.18', loggedIn: true },
    codex: { id: 'codex', detected: true, version: '1.0.0-demo', loggedIn: false },
    antigravity: { id: 'antigravity', detected: true, version: '1.0.0-demo', loggedIn: false },
  };
  const cliConfigs = {
    claude: { label: 'Claude Code', executable: '', env: [{ key: 'ANTHROPIC_DEFAULT_MODEL', value: 'claude-sonnet-4-5' }] },
    codex: { label: 'Codex CLI', executable: '', env: [] },
    antigravity: { label: 'Antigravity CLI', executable: '', env: [] },
  };
  const loginSessions = {};
  let magpieAvailable = true;
  const magpieModels = [
    { id: 'deepseek-v4-flash', display_name: 'DeepSeek V4 Flash', name: 'DeepSeek V4 Flash', efforts: EFFORTS, default_effort: 'high' },
    { id: 'qwen3-max', display_name: 'Qwen3 Max', name: 'Qwen3 Max', efforts: ['low', 'medium', 'high'], default_effort: 'medium' },
    { id: 'kimi-k3', display_name: 'Kimi K3', name: 'Kimi K3', efforts: ['low', 'high', 'max'], default_effort: 'high' },
    { id: 'glm-4.5-air', display_name: 'GLM-4.5 Air', name: 'GLM-4.5 Air', efforts: [], default_effort: '' },
    { id: 'glm-4.5-flash', display_name: 'GLM-4.5 Flash', name: 'GLM-4.5 Flash', efforts: ['medium'], default_effort: 'medium' },
  ];
  const presetStore = [];
  const customListFallback = [];

  const skills = [
    { id: 'pdf', name: 'PDF 文档解析', description: '提取 PDF 正文、表格与批注，支持引用定位', enabled: true, auto_match: true, selected: true, source_kind: 'bundled', scope: 'user', source: '内置技能包' },
    { id: 'docx', name: 'Word 文档处理', description: '生成与编辑 Word 文档，套用样式、目录与页眉页脚', enabled: true, auto_match: true, selected: false, source_kind: 'bundled', scope: 'user', source: '内置技能包' },
    { id: 'pptx', name: 'PPT 演示制作', description: '从大纲生成结构化演示文稿，配版式与演讲备注', enabled: true, auto_match: false, selected: false, source_kind: 'bundled', scope: 'user', source: '内置技能包' },
    { id: 'xlsx', name: 'Excel 表格处理', description: '公式、透视表与批量数据清洗，输出可交付报表', enabled: true, auto_match: true, selected: false, source_kind: 'filesystem', scope: 'project', source: '' },
    { id: 'code-review', name: '代码审查助手', description: '审查代码变更中的缺陷、安全风险与可维护性问题', enabled: false, auto_match: false, selected: false, source_kind: 'filesystem', scope: 'user', source: '' },
  ];
  const marketCatalog = [
    { skillId: 'frontend-design', source: 'anthropics/skills', url: 'https://skills.sh/anthropics/skills/frontend-design' },
    { skillId: 'web-artifacts-builder', source: 'anthropics/skills', url: 'https://skills.sh/anthropics/skills/web-artifacts-builder' },
    { skillId: 'canvas-design', source: 'anthropics/skills', url: 'https://skills.sh/anthropics/skills/canvas-design' },
    { skillId: 'brand-guidelines', source: 'anthropics/skills', url: 'https://skills.sh/anthropics/skills/brand-guidelines' },
  ];

  const expertSeed = [
    ['senior-dev', '高级开发工程师', '编程', '架构设计与复杂代码实现，擅长系统重构与性能优化', '#33465E'],
    ['pm', '产品经理', '产品', '需求拆解、PRD 撰写、优先级排期与路线图规划', '#5B4BD6'],
    ['ux', 'UX 设计师', '设计', '界面交互、视觉规范、可用性走查与设计系统搭建', '#0E7C6B'],
    ['data', '数据分析师', '数据', '数据清洗、指标体系、归因分析与图表看板', '#1E8A5A'],
    ['frontend', '前端工程师', '编程', '像素级页面实现、组件化、响应式布局与交互动效', '#2E6BE6'],
    ['growth', '市场营销专家', '营销', '品牌定位、渠道投放与增长活动策划', '#B7472A'],
    ['excel', 'Excel 专家', '数据', '复杂公式、透视汇总与自动化报表模板', '#217346'],
    ['legal', '法务顾问', '职能', '合同条款审查、合规风险识别与修改建议', '#52687F'],
  ];
  let expertStore = {
    experts: expertSeed.map(([id, name, department, description, color], i) => ({
      id, name, department, description, avatar_text: name.charAt(0), avatar_color: color,
      use_count: 128 - i * 13, pinned: i === 0, custom: false, remote: false,
      last_used_at_ms: now - i * 3600000,
      deliverables: ['结构化执行方案', '可直接使用的交付成果', '风险与下一步建议清单'],
      persona: '你是「' + name + '」。请先厘清目标与边界，再给出结构化、可落地的专业交付物，结论明确、避免空话。',
    })),
    teams: [
      { id: 'team-product', name: '产品研发团', description: '从需求到上线：产品、设计、开发、测试全流程协作', avatar_text: '研', avatar_color: '#0E7C6B', custom: false, members: [
        { expert_id: 'pm', role: '团长 · 拆解需求、排优先级、汇总交付' },
        { expert_id: 'ux', role: '界面与交互规格、状态与动效说明' },
        { expert_id: 'senior-dev', role: '架构设计与核心代码实现' },
        { expert_id: 'frontend', role: '页面落地与交互自测' },
      ] },
      { id: 'team-growth', name: '增长营销团', description: '市场洞察、内容策划、投放与数据复盘协同', avatar_text: '增', avatar_color: '#B7472A', custom: false, members: [
        { expert_id: 'growth', role: '团长 · 增长策略与预算分配' },
        { expert_id: 'data', role: '转化漏斗分析与效果复盘' },
      ] },
    ],
  };

  const connectorDefs = [
    { id: 'github', name: 'GitHub', description: '仓库、议题与拉取请求管理', auth_type: 'token', fields: [
      { key: 'token', label: 'Personal Access Token', type: 'password', secret: true, required: true, help: '需要 repo 与 read:org 权限' },
    ], tools: [{ name: 'search_repositories', description: '按关键词搜索仓库', params: { query: { description: '搜索关键词' } } }, { name: 'list_issues', description: '列出指定仓库的议题', params: { owner: { description: '所有者' }, repo: { description: '仓库名' } } }] },
    { id: 'tencent-docs', name: '腾讯文档', description: '在线文档、表格与幻灯片读写', auth_type: 'oauth', fields: [
      { key: 'client_id', label: '应用 Client ID', type: 'text', placeholder: '请输入开放平台 Client ID' },
    ], tools: [{ name: 'search_docs', description: '搜索云文档', params: { keyword: { description: '标题关键词' } } }] },
    { id: 'qq-mail', name: 'QQ邮箱', description: '邮件收发、搜索与收件箱整理', auth_type: 'token', fields: [
      { key: 'email', label: 'QQ 邮箱地址', type: 'email', required: true, placeholder: 'name@qq.com' },
      { key: 'auth_code', label: 'IMAP/SMTP 授权码', type: 'password', secret: true, required: true },
    ], tools: [{ name: 'search_mail', description: '按主题搜索邮件', params: { query: { description: '关键词' } } }] },
    { id: 'tencent-ses', name: '腾讯云 SES 邮件', description: '腾讯云邮件推送 SES 收发：发信与专属收件箱收信', auth_type: 'token', fields: [
      { key: 'access_token', label: '邮箱访问令牌', type: 'password', secret: true, required: true },
      { key: 'from_address', label: '默认发信地址（可选）', type: 'email', placeholder: 'noreply@mail.hebiace.xyz' },
      { key: 'endpoint', label: '收信云服务地址（可选）', type: 'url' },
    ], tools: [
      { name: 'send_email', description: '发送邮件' }, { name: 'list_emails', description: '收件箱列表' },
      { name: 'read_email', description: '读取正文' }, { name: 'check_connection', description: '检查状态' },
    ] },
    { id: 'tencent-cloudbase', name: '腾讯云 CloudBase', description: '云函数、云数据库与云存储调用', auth_type: 'token', fields: [
      { key: 'secret_id', label: 'SecretId', type: 'text', secret: true, required: true },
      { key: 'secret_key', label: 'SecretKey', type: 'password', secret: true, required: true },
      { key: 'env_id', label: '环境 ID', type: 'text', placeholder: 'cloudbase-env-xxx' },
    ], tools: [] },
    { id: 'rea-reverse', name: 'REA 逆向工程助手', description: '自有或已授权软件的逆向分析与 MCP 工具连接', availability: 'available', auth_type: 'none', fields: [
      { key: 'engine_path', label: '分析引擎路径', type: 'text', placeholder: '留空自动查找' },
      { key: 'channel', label: '工具通道', type: 'select', options: ['稳定通道', '预览通道'] },
    ], tools: [] },
  ];
  const connectorsState = connectorDefs.map((d, i) => ({
    ...clone(d), availability: 'available', availability_note: '',
    enabled: i === 0, authorized: i === 0, configured: i === 0,
    values: i === 0 ? { token: '' } : {}, secrets: i === 0 ? { token: { set: true, mask: 'ghp_****9a2f' } } : {},
  }));

  const conversations = [
    { id: 'conv-demo-1', title: '研伴前端视觉走查与改版', updated_at_ms: now - 18 * 60000, messages: [
      { role: 'user', content: '帮我梳理一下研伴首页、插件页和设置页的视觉层级，给出改版建议。' },
      { role: 'assistant', content: '我把三个页面的视觉层级按「第一眼焦点 → 主操作区 → 次级信息」梳理了一遍：\n\n1. 首页：目前焦点集中在中央问候语与输入框，建议强化模型/智能体切换入口的可见性。\n2. 插件页：卡片信息密度偏平均，可把「安装状态」和「启用开关」统一到右侧固定栏。\n3. 设置页：左侧分组已经清晰，建议让右侧表单行的标签与控件垂直对齐。\n\n如果你认可这个方向，我可以继续按页面逐个改前端代码。' },
    ] },
    { id: 'conv-demo-2', title: '季度竞品分析周报生成', updated_at_ms: now - 3 * 3600000, messages: [
      { role: 'user', content: '根据这周收集的公开信息整理一份竞品动态摘要。' },
      { role: 'assistant', content: '本周竞品动态摘要：\n- A 产品上线了多智能体编排功能；\n- B 产品下调了轻量模型调用价格；\n- C 产品新增本地知识库权限隔离。\n\n已整理为可直接放进周报的 3 段要点。' },
    ] },
    { id: 'conv-demo-3', title: 'Python 数据处理脚本优化', updated_at_ms: now - 26 * 3600000, messages: [
      { role: 'user', content: '处理大 CSV 时内存占用太高，有什么优化办法？' },
      { role: 'assistant', content: '可以改用分块读取（chunksize）、按需指定 dtype，并将 object 列转为 category，通常能把峰值内存降低 60% 以上。' },
    ] },
  ];

  const PROJECTS_LS_KEY = 'yanban-preview-projects-v1';
  const defaultProjects = [
    {
      id: 'proj-1', name: '研伴', description: '研伴产品功能迭代与本地工程协作', instructions: '优先保证浅色风格一致，产出写入项目目录。',
      created_at_ms: now - 86400000 * 6, updated_at_ms: now - 1800000,
      bots: [
        { id: 'bot-yb-1', name: '文献调研', role: '文献调研', model: '', modelName: '', effort: '', tone: 0, status: 'idle', prompt: '检索梳理文献与产品资料' },
        { id: 'bot-yb-2', name: 'Origin 绘图', role: '科研绘图', model: '', modelName: '', effort: '', tone: 3, status: 'idle', prompt: '绘制规范图表并整理可视化产出' },
        { id: 'bot-yb-3', name: '数据分析', role: '数据分析', model: '', modelName: '', effort: '', tone: 2, status: 'idle', prompt: '数据清洗、统计分析与指标解读' },
        { id: 'bot-yb-4', name: '论文写作', role: '论文写作', model: '', modelName: '', effort: '', tone: 4, status: 'idle', prompt: '起草与润色结构化文稿' },
      ],
      windows: [
        { id: 'w-yb-product', name: '产品功能与交互优化', goal: '', groupEnabled: true, botIds: ['bot-yb-1', 'bot-yb-2', 'bot-yb-3', 'bot-yb-4'], connectors: ['github'], createdAt: now - 86400000 * 5, isMain: true },
        { id: 'w-yb-clone', name: '拉取 yanban 项目到本地', goal: '', groupEnabled: true, botIds: ['bot-yb-1', 'bot-yb-2'], connectors: [], createdAt: now - 86400000 * 4, isMain: false },
      ],
    },
    {
      id: 'proj-2', name: '科研工作台', description: '科研数据复盘与年度汇报整理', instructions: '输出数据图表与结论摘要。',
      created_at_ms: now - 86400000 * 15, updated_at_ms: now - 86400000 * 2,
      bots: [
        { id: 'bot-yb-5', name: '数据分析', role: '数据分析', model: '', modelName: '', effort: '', tone: 2, status: 'idle', prompt: '渠道数据复盘与统计' },
        { id: 'bot-yb-6', name: '论文写作', role: '论文写作', model: '', modelName: '', effort: '', tone: 4, status: 'idle', prompt: '年度总结与汇报文稿' },
      ],
      windows: [
        { id: 'w-yb-ops', name: '渠道投放数据复盘', goal: '', groupEnabled: true, botIds: ['bot-yb-5', 'bot-yb-6'], connectors: [], createdAt: now - 86400000 * 10, isMain: true },
        { id: 'w-yb-year', name: '年度总结汇报', goal: '', groupEnabled: true, botIds: ['bot-yb-6'], connectors: [], createdAt: now - 86400000 * 9, isMain: false },
      ],
    },
    { id: 'proj-3', name: '企业知识库整理', description: '产品手册、技术白皮书与常见问题归档', instructions: '按主题分类并打上标签。', created_at_ms: now - 86400000 * 20, updated_at_ms: now - 86400000 * 5 },
  ];
  const projects = (() => {
    try { const raw = localStorage.getItem(PROJECTS_LS_KEY); if (raw !== null) { const arr = JSON.parse(raw); if (Array.isArray(arr)) return arr; } } catch (e) {}
    return JSON.parse(JSON.stringify(defaultProjects));
  })();
  // Seed upgrade: ensure demo projects carry the multi-window demo defaults on previously cached mock lists.
  (() => {
    let dirty = false;
    ['proj-1', 'proj-2'].forEach((id) => {
      const def = defaultProjects.find((d) => d.id === id);
      let cur = projects.find((p) => String(p.id) === id);
      if (def && cur && !Array.isArray(cur.windows)) {
        cur.name = def.name; cur.bots = clone(def.bots); cur.windows = clone(def.windows);
        dirty = true;
      } else if (def && !cur) {
        projects.unshift(clone(def)); dirty = true;
      }
      if (def && cur && Array.isArray(cur.windows)) {
        cur.windows.forEach((w) => {
          if (w && w.id === 'w-yb-product' && w.connectors === undefined) { w.connectors = ['github']; dirty = true; }
        });
      }
    });
    if (dirty) { try { localStorage.setItem(PROJECTS_LS_KEY, JSON.stringify(projects)); } catch (e) {} }
  })();
  const saveMockProjects = () => { try { localStorage.setItem(PROJECTS_LS_KEY, JSON.stringify(projects)); } catch (e) {} };

  let artifacts = [
    { id: 'art-1', project_id: 'proj-1', project_name: '研伴', window_id: 'w-yb-product', window_name: '产品功能与交互优化', task_title: '产品功能与交互优化', kind: 'doc', title: '研伴 1.3.31 产品功能清单', favorite: true, in_kb: true, created_at_ms: now - 86400000 * 3, updated_at_ms: now - 3600000, versions: [
      { version: 1, content: '# 研伴 1.3.31 产品功能清单\n\n## 核心能力\n- 多模型通道：Claude Code、Codex、Magpie、自定义 API\n- 多 Agent 编排与专家团协作\n- 技能市场与自定义技能\n- 本地知识库与混合检索\n- 产物导出（Word / Excel / PDF / PNG）\n\n## 隐私安全\n发送前强制本地脱敏，密钥加密保存在本机。', created_at_ms: now - 86400000 * 3, note: '初稿' },
      { version: 2, content: '# 研伴 1.3.31 产品功能清单（修订版）\n\n## 核心能力\n- 多模型通道与一键安装引导\n- 专家、专家团与多助理小房间协作\n- 技能安装与启用开关\n- 知识库文档导入、检索、记忆与实体关系图\n- 产物版本管理、收藏与多格式导出\n- 共享内置浏览器与页面元素识别\n\n## 隐私安全\n本地脱敏默认开启，权限四档可控。', created_at_ms: now - 3600000, note: '补充最新能力' },
    ] },
    { id: 'art-2', project_id: 'proj-2', project_name: '科研工作台', window_id: 'w-yb-ops', window_name: '渠道投放数据复盘', task_title: '渠道投放数据复盘', kind: 'sheet', title: '12 月渠道投放转化数据表', favorite: false, in_kb: false, created_at_ms: now - 86400000 * 4, updated_at_ms: now - 86400000, versions: [
      { version: 1, content: '渠道,曝光,点击,注册,付费,转化率\n小红书,120000,8400,2100,318,15.1%\nB站,98000,6700,1620,226,13.9%\n知乎,45000,3900,980,142,14.5%', created_at_ms: now - 86400000, note: '' },
    ] },
    { id: 'art-3', project_id: 'proj-1', project_name: '研伴', window_id: 'w-yb-clone', window_name: '拉取 yanban 项目到本地', task_title: '拉取 yanban 项目到本地', kind: 'web', title: '活动落地页原型 index.html', favorite: false, in_kb: false, created_at_ms: now - 86400000 * 2, updated_at_ms: now - 7200000, versions: [
      { version: 1, content: '<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px;background:#f7f7f5"><h1>研伴 · 你的 AI 总控台</h1><p>接入 Claude Code、Codex、Magpie，一个桌面应用调度所有智能体。</p><button style="padding:12px 28px;border-radius:8px;background:#1f1f1f;color:#fff;border:0">立即体验</button></body></html>', created_at_ms: now - 7200000, note: '首版原型' },
    ] },
    { id: 'art-4', project_id: 'proj-1', project_name: '研伴', window_id: 'w-yb-clone', window_name: '拉取 yanban 项目到本地', task_title: '拉取 yanban 项目到本地', kind: 'code', title: 'batch_clean.py', favorite: false, in_kb: false, created_at_ms: now - 86400000 * 5, updated_at_ms: now - 86400000 * 3, versions: [
      { version: 1, content: 'import pandas as pd\n\ndef clean(path):\n    return pd.read_csv(path).dropna().drop_duplicates()\n', created_at_ms: now - 86400000 * 3, note: '' },
    ] },
    { id: 'art-5', project_id: 'proj-2', project_name: '科研工作台', window_id: 'w-yb-year', window_name: '年度总结汇报', task_title: '年度总结汇报', kind: 'slides', title: '年度述职汇报框架.pptx', favorite: false, in_kb: false, created_at_ms: now - 86400000 * 6, updated_at_ms: now - 86400000 * 4, versions: [
      { version: 1, content: '## 1. 年度核心成果\n## 2. 重点项目复盘\n## 3. 数据与增长指标\n## 4. 明年规划与资源诉求', created_at_ms: now - 86400000 * 4, note: '' },
    ] },
  ];

  const knowledge = {
    categories: [{ id: 'cat-1', name: '产品资料', documents: 2 }, { id: 'cat-2', name: '技术文档', documents: 1 }],
    docs: [
      { id: 'doc-1', name: '研伴产品白皮书 v1.3.pdf', kind: 'pdf', pages: 24, chunk_count: 48, chars: 36200, size_bytes: 2849120, status: 'ready', category_id: 'cat-1', tags: ['产品', '白皮书'], summary: '介绍研伴多智能体编排、隐私脱敏与本地优先架构。', entities: ['研伴', 'Claude Code', '本地脱敏'], created_at_ms: now - 86400000 * 4, error: '', warnings: [] },
      { id: 'doc-2', name: 'Q4 运营复盘纪要.md', kind: 'text', pages: 0, chunk_count: 9, chars: 6820, size_bytes: 18320, status: 'ready', category_id: 'cat-1', tags: ['运营', '复盘'], summary: '记录 Q4 各渠道增长数据、转化瓶颈与改进动作。', entities: ['转化率', 'Q4'], created_at_ms: now - 86400000 * 2, error: '', warnings: [] },
      { id: 'doc-3', name: '模型网关接入指南.txt', kind: 'text', pages: 0, chunk_count: 14, chars: 11200, size_bytes: 22640, status: 'ready', category_id: 'cat-2', tags: ['API', 'Magpie'], summary: '说明 Magpie 本地网关端口、OpenAI 兼容协议与密钥配置方式。', entities: ['Magpie', 'OpenAI', '3425'], created_at_ms: now - 86400000, error: '', warnings: [] },
    ],
    memories: [
      { id: 'km-1', text: '研伴默认开启本地隐私脱敏，不托管用户 API Key。', scope: 'user', source: '手动添加', updated_at_ms: now - 7200000, revision: 2, tags: ['隐私'] },
      { id: 'km-2', text: '产品周报优先使用简洁中文结论，控制在 500 字以内。', scope: 'user', source: 'Q4 运营复盘纪要.md', updated_at_ms: now - 86400000, revision: 1, tags: ['写作偏好'] },
    ],
  };

  const delegations = [
    { run_id: 'run-demo-01', goal: '调研多 Agent 桌面控制台的交互模式', status: 'completed', created_at_ms: now - 86400000 },
    { run_id: 'run-demo-02', goal: '生成研伴新用户上手流程文案', status: 'completed', created_at_ms: now - 3600000 },
  ];

  const prefs = {
    appearance: (function(){try{return JSON.parse(localStorage.getItem('yanban-preferences')||'{}').appearance==='dark'?'dark':'light'}catch(e){return 'light'}})(), font_scale: 3, accent: 'default', default_channel: 'cli:claude', default_model: 'claude-sonnet-4-5',
    default_effort: 'high', favorite_models: [{ channel_id: 'cli:claude:claude-sonnet-4-5', model: 'claude-sonnet-4-5' }],
    link_open: 'smart', file_open: 'one_type',
  };
  const memories = [
    { id: 'mem-1', content: '主人偏好结论先行，再展开依据。', from: '手动添加', created_at_ms: now - 86400000 },
    { id: 'mem-2', content: '前端交付默认纯 HTML/CSS/JS，不引入复杂构建链。', from: '对话沉淀', created_at_ms: now - 3600000 },
  ];
  const redactWords = ['演示用户', '13800138000'];
  let botSeq = 4;
  const bots = [
    { id: 'bot-1', name: '代码实现 Bot', role: '前端', model: 'cli:claude:claude-sonnet-4-5', status: 'ready', goal: '实现并自测前端页面组件', updated_at_ms: now - 3600000 },
    { id: 'bot-2', name: '验收测试 Bot', role: '测试验收', model: 'cli:claude:claude-haiku-4-5', status: 'ready', goal: '核对验收清单并输出测试报告', updated_at_ms: now - 7200000 },
  ];

  const room = {
    members: [
      { id: 'm-muse', name: 'Muse', icon_key: 'muse', state: 'bound', paused: false },
      { id: 'm-xiaodou', name: '小豆', state: 'bound', paused: false },
      { id: 'm-dot', name: 'Dot', state: 'bound', paused: false },
    ],
    messages: [
      { id: 101, from: 'Muse', to: 'Dot', ts_ms: now - 12 * 60000, text: '前端页面骨架我已经搭好了，插件页的卡片和开关也加上了，麻烦你帮我看一下交互状态齐不齐。', recipients: ['Dot'], mentions: ['Dot'], kind: '' },
      { id: 102, from: 'Dot', to: 'Muse', ts_ms: now - 10 * 60000, text: '我看过了：启用开关、安装状态、空态都有。建议再补一下「安装中」的过渡反馈和详情弹窗里的返回路径。', recipients: ['Muse'], mentions: ['Muse'], kind: '' },
      { id: 103, from: 'Owner', to: '', ts_ms: now - 5 * 60000, text: '很好，你们俩把设置页里的模型安装流程也串一遍，在演示模式里点安装就能变成已安装。', recipients: [], mentions: [], kind: '' },
      { id: 104, from: 'Muse', to: 'Owner', ts_ms: now - 4 * 60000, text: '收到，我来负责模型安装和列表状态刷新。', recipients: ['Owner'], mentions: [], kind: '' },
    ],
    tasks: [{ Title: '插件页状态补齐', Worker: 'm-muse', Reviewer: 'm-dot', State: 'approved', Files: ['apps/yanban-desktop/ui/index.html'] }],
    stopped: false,
    _runId: 1,
    progress: {
      id: 'pt-seed',
      goal: '串好设置页模型安装流程并核对插件页交互状态',
      lead: 'Muse',
      status: 'running',
      items: [
        { id: 'it-1', title: '核对插件页交互状态（启用开关、安装状态、空态）', status: 'done', owners: ['Muse', 'Dot'], topic: '' },
        { id: 'it-2', title: '补齐「安装中」过渡反馈与详情弹窗返回路径建议', status: 'done', owners: ['Dot'], topic: '' },
        { id: 'it-3', title: '打通设置页模型安装与列表状态刷新', status: 'active', owners: ['Muse', 'Dot'], topic: '点击安装后如何流转为「安装中 → 已安装」，以及安装完成后列表如何自动刷新' },
        { id: 'it-4', title: '本地配置写入与模型通道权限确认', status: 'pending', owners: ['Muse'], topic: '' },
        { id: 'it-5', title: '交叉复验与结果汇总交付', status: 'pending', owners: ['Dot', 'Muse'], topic: '' },
      ],
      bots: [
        { name: 'Muse', items: [{ text: '梳理插件页骨架与卡片开关', status: 'done' }, { text: '串联模型安装与列表状态刷新', status: 'active' }, { text: '汇总执行结果并 @主人 汇报', status: 'pending' }] },
        { name: 'Dot', items: [{ text: '核对交互状态与返回路径', status: 'done' }, { text: '复验安装状态过渡与刷新时机', status: 'active' }, { text: '输出交叉验收意见', status: 'pending' }] },
      ],
      approvals: [],
    },
  };

  let nextMsgId = 105;
  const onbDefault = () => ({ login_done: false, assistant_done: false, model_done: false, skipped: [] });
  let onbState = onbDefault();
  try {
    const savedOnb = JSON.parse(sessionStorage.getItem('ybPreviewOnb') || 'null');
    if (savedOnb && typeof savedOnb === 'object') {
      onbState = Object.assign(onbDefault(), savedOnb, { skipped: Array.isArray(savedOnb.skipped) ? savedOnb.skipped : [] });
    }
  } catch (e) { /* ignore corrupted session state */ }
  const saveOnb = () => { try { sessionStorage.setItem('ybPreviewOnb', JSON.stringify(onbState)); } catch (e) {} };
  let wechatSession = { state: 'anonymous' };
  let qrPollCount = 0;
  window.__previewResetAuth = () => { wechatSession = { state: 'anonymous' }; qrPollCount = 0; };

  function roleOutput(role, goal) {
    const r = String(role || '助理');
    const brief = String(goal || '').slice(0, 40);
    if (/绘图|图表|origin/i.test(r)) {
      return '【科研绘图建议（演示产出）】\n针对「' + brief + '」推荐三类图型：1) 氟离子浓度分组箱线图叠加散点（展示分布与异常点）；2) 采样点空间分布热图/气泡地图（色带用蓝→青→绿低饱和渐变）；3) 沿程变化折线图（多断面分面小图）。\n配色建议：蓝绿主色 #2B8CBE / #41B6C4，色盲友好（避免红绿直撞）；坐标轴标注单位 mg/L、对数轴注明 log10；误差棒统一用 95% 置信区间并在图注写明样本量 n 与统计检验方法。';
    }
    if (/数据|统计|分析/.test(r)) {
      return '【数据分析方案（演示产出）】\n1) 清洗：按检出限标记 <LOD 值（建议取 LOD/2 或 0.5×LOD 敏感性对比），用箱线图 IQR×1.5 与孤立森林双重核查异常值，缺失值单独标记不盲目填补；\n2) 检验：先 Shapiro-Wilk 检验正态性，满足正态用 Pearson 相关与单因素方差分析（Tukey 事后校正），非正态改 Spearman 秩相关与 Kruskal-Wallis 检验（Dunn 校正）；\n3) 复现流程：输出清洗前后样本数对照表、p 值 BH-FDR 校正列与可复现脚本参数清单。';
    }
    if (/代码|前端|实现/.test(r)) {
      return '【代码实现拆解（演示产出）】\n1) 模块划分：io_loader（读取校验）、clean_pipeline（清洗规则纯函数）、stats_report（统计与图表参数聚合）、cli（参数解析与批处理入口）；\n2) 函数签名：cleanSamples(rows: Array<Record>, options: {lod:number}) -> {clean:Array, dropped:Array, summary:Object}；\n3) 边界异常：空表/列名缺失/非数值字符串统一抛带行号的类型错误；测试用例覆盖 LOD 边界、重复样本、全缺失分组与极端离群值。';
    }
    if (/写作|润色|论文/.test(r)) {
      return '【论文写作润色（演示产出）】\nIMRaD 结构建议：方法段先交代样品前处理与仪器校准参数，结果段只陈述统计量（中位数、IQR、ρ、p），讨论段再把地下水氟富集与水文地球化学机制（水岩作用、pH/ Eh 控制）对应起来。\n句式对比：原句「氟离子含量变化很大而且和 pH 有关系」→ 润色后「地下水 F⁻ 浓度呈右偏分布（中位数 x mg/L），与 pH 呈显著正相关（Spearman ρ = …，FDR 校正后 p < 0.05）」。（演示产出）';
    }
    if (/文献|调研|综述|研究/.test(r)) {
      return '【文献调研检索方案（演示产出）】\n1) 3 组检索关键词：① "groundwater fluoride" AND ("hydrogeochemistry" OR "water-rock interaction")；② "fluoride enrichment" AND ("pH" OR "alkalinity")；③ 中文「地下水 氟离子 富集 控制因素」；建议检索 Web of Science、Scopus、CNKI 与 USGS 报告库。\n2) 近五年进展脉络：从单指标空间统计转向多同位素示踪（δ²H/δ¹⁸O、⁸⁷Sr/⁸⁶Sr）与机器学习源解析耦合，强调气候驱动稀释-浓缩效应；\n3) 方法学对比与精读优先级：优先精读同位素+水化学联合归因方法论文 3–5 篇，再读区域统计综述 2 篇。（演示产出）';
    }
    return '【目标拆解与执行方案（演示产出）】\n围绕「' + brief + '」按四步推进：1. 明确目标边界与验收口径（指标、样本范围、交付格式）；2. 三步执行：资料/数据归集 → 专业分析与交叉核验 → 形成结论与图表草稿；3. 交付清单：结论摘要 1 页、可复现步骤清单、关键证据索引；4. 风险提醒：样本代表性不足与因果混淆需单独标注并给出敏感性验证。';
  }

  const jsonResponse = (body, status = 200) => new Response(JSON.stringify(body === undefined ? {} : body), {
    status, headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });

  function chatModelIds() {
    const out = [];
    for (const kind of ['claude', 'codex', 'antigravity']) {
      if (clis[kind].detected && clis[kind].loggedIn) {
        for (const m of CLI_CATALOG[kind].models) out.push('cli:' + kind + ':' + m.id);
      }
    }
    if (magpieAvailable) for (const m of magpieModels) out.push('magpie:' + m.id);
    for (const p of presetStore) for (const m of (p.models || [])) out.push('preset:' + p.preset_id + ':' + m);
    return out;
  }

  function backendModelEntries() {
    const out = [];
    for (const kind of ['claude', 'codex', 'antigravity']) {
      if (clis[kind].detected && clis[kind].loggedIn) {
        for (const m of CLI_CATALOG[kind].models) {
          out.push({ id: 'cli:' + kind + ':' + m.id, name: m.id, display_name: m.display_name, channel: kind, efforts: m.efforts, default_effort: m.default_effort });
        }
      }
    }
    if (magpieAvailable) {
      for (const m of magpieModels) out.push({ id: 'magpie:' + m.id, name: m.id, display_name: m.display_name, channel: 'magpie', efforts: m.efforts, default_effort: m.default_effort || '' });
    }
    for (const p of presetStore) {
      for (const m of (p.models || [])) out.push({ id: 'preset:' + p.preset_id + ':' + m, name: m, display_name: m, provider_name: p.name, efforts: EFFORTS });
    }
    return out;
  }

  function findArtifact(id) { return artifacts.find((a) => a.id === id); }
  function artResult(a) { return { artifact: clone(a) }; }

  // ---- 助理协作演示编排（机制参考 Orca/Alma：内部分工静默讨论 -> 审批门 -> 单负责人 @主人 汇报结果） ----
  const simScale = () => { const v = Number(window.__ybMockTimeScale); return (Number.isFinite(v) && v > 0) ? v : 1; };
  const simLater = (fn, ms, runId) => { setTimeout(() => { if (room._runId === runId) fn(); }, Math.max(15, Math.round(ms * simScale()))); };
  function pushRoomMsg(m) {
    room.messages.push(Object.assign({ id: nextMsgId++, from: 'Muse', to: '', ts_ms: Date.now(), text: '', recipients: [], mentions: [], kind: '' }, m));
  }
  function cleanGoal(raw) {
    return String(raw || '').replace(/@[^\s@]+/g, '').replace(/[\n\r]+/g, ' ').replace(/\s+/g, ' ').trim();
  }
  function shortGoal(raw) {
    const c = cleanGoal(raw) || '本次任务';
    return c.length > 16 ? c.slice(0, 16) + '…' : c;
  }
  function setSimItem(idx, status, topic) {
    if (room.progress && room.progress.items[idx]) {
      room.progress.items[idx].status = status;
      if (topic !== undefined) room.progress.items[idx].topic = topic;
    }
  }
  function setBotSim(name, doneIdx, activeIdx) {
    if (!room.progress || !Array.isArray(room.progress.bots)) return;
    const b = room.progress.bots.find((x) => x.name === name);
    if (!b) return;
    b.items.forEach((it, i) => { it.status = i <= doneIdx ? 'done' : (i === activeIdx ? 'active' : 'pending'); });
  }
  function startCollabSimTask(rawText, mentions, mentionAll) {
    room._runId = (room._runId || 0) + 1;
    const runId = room._runId;
    const bound = room.members.filter((m) => m.state === 'bound').map((m) => m.name);
    const cleanMentions = mentions.filter((n) => bound.indexOf(n) >= 0);
    const lead = cleanMentions.length ? cleanMentions[0] : (bound[0] || 'Muse');
    const peer = cleanMentions.length ? (cleanMentions.find((n) => n !== lead) || null) : (bound.find((n) => n !== lead) || null);
    const t = shortGoal(rawText);
    const owners0 = peer ? [lead, peer] : [lead];
    pushRoomMsg({ from: 'Owner', to: bodyToLabel(mentions), text: rawText, recipients: cleanMentions, mentions: cleanMentions });
    function bodyToLabel(ms) { return (ms || []).join('、'); }

    room.progress = {
      id: 'pt-' + Date.now(), goal: cleanGoal(rawText) || rawText, lead, status: 'running',
      items: [
        { id: 'i0', title: '明确「' + t + '」目标边界与验收标准', status: 'active', owners: [lead], topic: '确认改动范围与不做什么' },
        { id: 'i1', title: '讨论实现方案与分工边界', status: 'pending', owners: owners0, topic: '' },
        { id: 'i2', title: '确认核心变更与写入权限（需主人审批）', status: 'pending', owners: [lead], topic: '' },
        { id: 'i3', title: '落地实现并联调关键流程', status: 'pending', owners: owners0, topic: '' },
        { id: 'i4', title: '交叉复验并汇总交付结果', status: 'pending', owners: peer ? [peer, lead] : [lead], topic: '' },
      ],
      bots: [
        { name: lead, items: [{ text: '梳理现状并拆解子任务', status: 'active' }, { text: '完成核心实现与联调', status: 'pending' }, { text: '汇总结果并 @主人 汇报', status: 'pending' }] },
      ],
      approvals: [],
    };
    if (peer) room.progress.bots.push({ name: peer, items: [{ text: '梳理状态与边界清单', status: 'pending' }, { text: '复核关键交互与异常分支', status: 'pending' }, { text: '输出交叉复验意见', status: 'pending' }] });

    pushRoomMsg({ from: lead, to: peer || '', text: '收到，我把这件事拆成清单来推进' + (peer ? '，先和 @' + peer + ' 对齐一下方案与分工' : '，先确认好目标边界') + '。', recipients: peer ? [peer] : [] });

    simLater(() => {
      setSimItem(0, 'done');
      setSimItem(1, 'active', '先跑通主流程，还是先把异常边界一次列全？');
      setBotSim(lead, 0, 1);
      if (peer) setBotSim(peer, -1, 0);
      pushRoomMsg({ from: lead, to: peer || '', text: '我把方案拆成入口梳理、主流程实现、异常分支兜底三块，你看先跑主流程再补边界，还是一起定好状态机？', recipients: peer ? [peer] : [] });
    }, 2200, runId);

    simLater(() => {
      if (peer) {
        pushRoomMsg({ from: peer, to: lead, text: '先把状态机定清楚更稳：空闲、进行中、已完成三种状态的切换和回退规则先对齐，后面实现就不容易返工。', recipients: [lead] });
      } else {
        pushRoomMsg({ from: lead, to: '', text: '方案已经理清，接下来确认需要写入权限的环节。' });
      }
    }, 4400, runId);

    simLater(() => {
      setSimItem(1, 'done');
      setSimItem(2, 'active', '');
      if (peer) setBotSim(peer, 0, 1);
      room.progress.status = 'awaiting_approval';
      room.progress.approvals = [{
        id: 'ap-' + Date.now(), title: '执行权限与配置写入审批',
        reason: lead + ' 准备落地方案（涉及本地配置写入与命令执行），按约定先请你批准后再继续。',
        requester: lead, status: 'pending', ts_ms: Date.now(),
      }];
    }, 6800, runId);
  }

  function finishSimRemaining(allow, runId, approvalItem) {
    const p = room.progress;
    if (!p) return;
    const lead = p.lead || 'Muse';
    const peer = (p.bots || []).map((b) => b.name).find((n) => n !== lead) || null;
    if (!allow) {
      setSimItem(2, 'done', '');
      p.items[2].note = '未批准 · 已跳过';
      [3, 4].forEach((i) => { setSimItem(i, 'done'); p.items[i].note = '未执行'; });
      (p.bots || []).forEach((b) => b.items.forEach((it) => { it.status = 'done'; }));
      p.status = 'done';
      pushRoomMsg({ from: lead, to: 'Owner', result: true, text: '@主人 收到，这项变更我没有执行，现有配置保持不动；不需要权限的前置梳理已完成，如需换方案随时告诉我。' });
      return;
    }
    setSimItem(2, 'done');
    setSimItem(3, 'active', '按批准方案落地主流程并接入状态联动');
    setBotSim(lead, 0, 1);
    if (peer) setBotSim(peer, 1, 2);

    simLater(() => {
      pushRoomMsg({ from: lead, to: '', text: '主流程和列表状态刷新已经接好，现在逐项核对状态切换和回退分支。' });
    }, 2000, runId);

    simLater(() => {
      setSimItem(3, 'done');
      setSimItem(4, 'active', '交叉复验关键流程与异常边界');
      setBotSim(lead, 1, 2);
      pushRoomMsg({ from: peer || lead, to: lead, text: '我来交叉复验一遍关键流程和异常分支，核对完把结论汇总给你。', recipients: peer ? [lead] : [] });
    }, 4400, runId);

    simLater(() => {
      setSimItem(4, 'done');
      (p.bots || []).forEach((b) => b.items.forEach((it) => { it.status = 'done'; }));
      p.status = 'done';
      pushRoomMsg({ from: lead, to: 'Owner', result: true, text: '@主人 任务已完成：清单里的各项都已落地并交叉核验通过，主流程与状态联动正常。详细结果和改动说明已整理好，可直接查看。' });
    }, 6800, runId);
  }

  function decideCollabSimApproval(approvalId, allow) {
    if (!room.progress || !Array.isArray(room.progress.approvals)) return;
    const ap = room.progress.approvals.find((a) => a.id === approvalId && a.status === 'pending')
      || room.progress.approvals.find((a) => a.status === 'pending');
    if (!ap) return;
    ap.status = allow ? 'approved' : 'rejected';
    const runId = room._runId;
    finishSimRemaining(allow, runId, ap);
  }

  async function handleApi(pathname, method, body, searchParams) {
    // ---- 模型 CLI / 安装 / 登录 ----
    if (pathname === '/migration/cli' && method === 'GET') {
      return Object.values(clis).map((c) => ({ id: c.id, detected: c.detected, logged_in: !!c.loggedIn, version: c.version || '', path: c.detected ? 'C:/demo/bin/' + c.id + '.cmd' : '' }));
    }
    if (pathname === '/migration/cli/install') {
      const id = body.id || body.kind;
      if (clis[id]) { clis[id].detected = true; clis[id].version = '1.0.0-demo'; clis[id].loggedIn = false; }
      return { installed: true, detected: true, login: 'unknown', id, version: '1.0.0-demo', message: '已完成安装（前端演示），下一步请登录' };
    }
    if (pathname === '/migration/cli/login') {
      const id = body.id || body.kind || 'claude';
      const sid = uid('login');
      const isAgy = id === 'antigravity' || id === 'agy';
      const url = isAgy ? 'https://accounts.google.com/o/oauth2/auth?client_id=demo-agy' : ('https://demo-login.local/auth/' + id);
      loginSessions[sid] = { id: sid, kind: id, polls: 0, url, codeSubmitted: !isAgy, cancelled: false };
      if (clis[id]) {
        clis[id].detected = true;
        if (!isAgy) clis[id].loggedIn = true;
      }
      return { id: sid, url, auth_url: url, login_url: url, message: isAgy ? '已打开 Google 授权页，请复制页面授权码粘贴回研伴' : '已打开授权窗口（演示模式已完成授权，正在同步状态）' };
    }
    if (pathname.startsWith('/migration/cli/login/status')) {
      const sid = searchParams.get('id') || '';
      const sess = loginSessions[sid];
      if (!sess) return { ok: true, id: sid, state: 'failed', message: '登录会话不存在或已结束' };
      sess.polls += 1;
      if (sess.cancelled) return { ok: true, id: sid, state: 'cancelled', message: '登录已取消' };
      const isAgy = sess.kind === 'antigravity' || sess.kind === 'agy';
      if (isAgy && !sess.codeSubmitted) {
        return {
          ok: true, id: sid, state: 'running', server_state: 'pending', needs_input: true,
          url: sess.url, login_url: sess.url,
          message: '请在浏览器完成 Google 授权，把页面给的授权码粘贴回研伴',
          output: 'Paste the authorization code shown on the page:'
        };
      }
      if (clis[sess.kind]) clis[sess.kind].loggedIn = true;
      return { ok: true, id: sid, state: 'succeeded', needs_input: false, message: (CLI_CATALOG[sess.kind] || {}).label ? (CLI_CATALOG[sess.kind].label + ' 登录成功，已接通（演示）') : '登录成功，已接通' };
    }
    if (pathname === '/migration/cli/login/input') {
      const sid = body.id || body.session_id || '';
      const text = String(body.text || '').trim();
      const sess = loginSessions[sid];
      if (sess && text) {
        sess.codeSubmitted = true;
        if (clis[sess.kind]) { clis[sess.kind].detected = true; clis[sess.kind].loggedIn = true; }
      }
      return { ok: true };
    }
    if (pathname === '/migration/cli/login/cancel') {
      const sid = body.id || body.session_id || '';
      if (loginSessions[sid]) loginSessions[sid].cancelled = true;
      return { ok: true };
    }
    if (pathname === '/migration/cli/config') {
      if (method === 'POST' || method === 'PUT') {
        const cfg = cliConfigs[body.id] || (cliConfigs[body.id] = { label: body.id, executable: '', env: [] });
        if (body.label !== undefined) cfg.label = body.label;
        if (body.executable !== undefined) cfg.executable = body.executable;
        if (body.env !== undefined) cfg.env = body.env;
      }
      return { providers: clone(cliConfigs) };
    }
    if (pathname === '/migration/models') return backendModelEntries();
    if (pathname === '/migration/magpie' || pathname === '/migration/magpie-models') {
      if (method === 'POST' && body.action === 'disconnect') { magpieAvailable = false; return { ok: true, available: false }; }
      if (method === 'POST' && body.action === 'models' && body.endpoint) magpieAvailable = true;
      return { available: magpieAvailable, base_url: 'http://127.0.0.1:3425', models: magpieAvailable ? magpieModels : [], imported_count: magpieAvailable ? magpieModels.length : 0, accounts: [{ name: '主账号 · Max 套餐', status: 'active' }] };
    }
    if (pathname === '/migration/provider-presets') {
      if (method === 'GET') {
        return [
          { id: 'deepseek', name: 'DeepSeek', endpoint: 'https://api.deepseek.com/v1', models: ['deepseek-chat', 'deepseek-reasoner'], saved: presetStore.some((p) => p.preset_id === 'deepseek') },
          { id: 'kimi', name: 'Kimi（月之暗面）', endpoint: 'https://api.moonshot.cn/v1', models: ['kimi-k3', 'kimi-k2.5'], saved: presetStore.some((p) => p.preset_id === 'kimi') },
          { id: 'qwen', name: '通义千问', endpoint: 'https://dashscope.aliyuncs.com/compatible-mode/v1', models: ['qwen3-max', 'qwen-plus'], saved: presetStore.some((p) => p.preset_id === 'qwen') },
          { id: 'openai', name: 'OpenAI', endpoint: 'https://api.openai.com/v1', models: ['gpt-5.2'], saved: presetStore.some((p) => p.preset_id === 'openai') },
          ...presetStore.map((p) => ({ ...p, saved: true })),
        ];
      }
      if (body.action === 'save') {
        const idx = presetStore.findIndex((p) => p.preset_id === body.preset_id);
        const item = { id: body.preset_id, preset_id: body.preset_id, name: body.name, endpoint: body.endpoint, model: body.model, models: body.models || [body.model] };
        if (idx >= 0) presetStore[idx] = item; else presetStore.push(item);
        return { ok: true, preset: item };
      }
      if (body.action === 'delete') {
        for (let i = presetStore.length - 1; i >= 0; i--) if (presetStore[i].preset_id === body.preset_id) presetStore.splice(i, 1);
        return { ok: true };
      }
      return { ok: true };
    }
    if (pathname === '/migration/provider') return { ok: true, model: body.model || 'demo-model' };
    if (pathname === '/migration/custom-provider-protocol') {
      const list = (body.models || ['deepseek-chat', 'deepseek-reasoner', 'gpt-5.2-mini']).map((m) => typeof m === 'string' ? m : (m.id || m.model));
      if (body.action === 'custom_provider_detect') {
        return { ok: true, detected: 'openai_chat', detected_label: 'OpenAI 兼容', models: [{ id: 'deepseek-chat', name: 'deepseek-chat' }, { id: 'deepseek-reasoner', name: 'deepseek-reasoner' }], attempts: [{ protocol: 'openai_chat', label: 'OpenAI 兼容', ok: true, message: '目录接口返回 2 个模型（演示）', latency_ms: 128 }] };
      }
      return list.map((model) => ({ model, id: model, ok: true, message: '连接测试通过 · 132ms（演示）', latency_ms: 132 }));
    }

    // ---- 对话 ----
    if (pathname === '/migration/chat') {
      const action = body.action || 'list';
      if (action === 'models') return chatModelIds();
      if (action === 'list') return conversations.map((c) => ({ id: c.id, title: c.title, updated_at_ms: c.updated_at_ms, message_count: c.messages.length }));
      if (action === 'create') {
        const c = { id: uid('conv'), title: 'New conversation', updated_at_ms: Date.now(), messages: [] };
        conversations.unshift(c);
        return { id: c.id, title: c.title };
      }
      if (action === 'get') {
        const c = conversations.find((x) => x.id === body.id) || conversations[0];
        return clone(c || { id: body.id, title: '对话', messages: [] });
      }
      if (action === 'delete' || action === 'remove') {
        const i = conversations.findIndex((x) => x.id === (body.id || body.conv_id));
        if (i >= 0) conversations.splice(i, 1);
        return { ok: true };
      }
      if (action === 'stream') {
        const c = conversations.find((x) => x.id === body.id);
        const promptText = String(body.text || '你好');
        const reply = '这是演示模式下的前端模拟回复（未连接后端模型）。\n\n收到你的指令：「' + promptText.slice(0, 120) + '」\n\n在当前纯前端演示环境中：\n- 所有功能页面、弹窗和设置项都可以直接打开浏览；\n- 安装、登录、启停、保存等按钮会直接更新界面状态；\n- 数据只保存在当前浏览器内存中，刷新后恢复初始示例。';
        const fullConv = { id: (c || {}).id || uid('conv'), title: promptText.replace(/^【[^】]+】\s*/, '').slice(0, 22) || '新的对话', messages: [{ role: 'user', content: promptText }, { role: 'assistant', content: reply }] };
        if (c) { c.messages.push({ role: 'user', content: promptText }, { role: 'assistant', content: reply }); c.title = fullConv.title; c.updated_at_ms = Date.now(); }
        const stream = new ReadableStream({
          async start(controller) {
            const enc = new TextEncoder();
            const chunks = reply.match(/[\s\S]{1,18}/g) || [reply];
            for (const ch of chunks) {
              controller.enqueue(enc.encode(JSON.stringify({ type: 'delta', delta: ch }) + '\n'));
              await new Promise((r) => setTimeout(r, 45));
            }
            controller.enqueue(enc.encode(JSON.stringify({ type: 'end', state: 'complete', conversation: fullConv }) + '\n'));
            controller.close();
          },
        });
        return new Response(stream, { status: 200, headers: { 'Content-Type': 'application/x-ndjson; charset=utf-8' } });
      }
      return { ok: true };
    }

    // ---- 技能 / 专家 / 生态 / 编排 ----
    if (pathname === '/migration/skills/search') {
      const q = (searchParams.get('q') || '').toLowerCase();
      const filtered = marketCatalog.filter((m) => m.skillId.toLowerCase().includes(q)) ;
      return (filtered.length ? filtered : marketCatalog.slice(0, 2)).filter((m) => !skills.some((s) => s.id === m.skillId)).concat(filtered.length ? [] : []).slice(0, 4);
    }
    if (pathname === '/migration/skills/inspect') {
      const id = searchParams.get('id') || 'demo-skill';
      const source = searchParams.get('source') || 'anthropics/skills';
      return { ID: id, Source: source, Revision: '8f3a2c91d0e4', Digest: 'sha256:demo-preview', Text: '---\nname: ' + id + '\ndescription: 演示技能说明，安装后可在对话中通过 /' + id + ' 调用。\n---\n\n# ' + id + '\n\n## 执行步骤\n1. 理解用户的任务目标与约束条件。\n2. 按专业最佳实践拆解步骤并逐一执行。\n3. 输出结构化结果，并附上自检清单与注意事项。\n\n> 本预览来自前端演示数据，不会写入你的电脑磁盘。' };
    }
    if (pathname === '/migration/skills/install') {
      const id = body.ID || body.id || 'skill';
      if (!skills.some((s) => s.id === id)) {
        skills.unshift({ id, name: id, description: '从 skills.sh 市场安装的技能（演示），支持自动匹配与手动调用。', enabled: true, auto_match: true, selected: false, source_kind: 'remote', scope: 'user', source: body.Source || 'skills.sh' });
      }
      return { ok: true, id, installed: true };
    }
    if (pathname === '/migration/experts' && !window.__YANBAN_EXPERT_PINS_RESTORED__) {
      window.__YANBAN_EXPERT_PINS_RESTORED__ = true;
      try {
        const saved = JSON.parse(localStorage.getItem('yanban-demo-expert-pins') || '{}') || {};
        expertStore.experts.forEach((ex) => {
          if (!Object.prototype.hasOwnProperty.call(saved, ex.id)) return;
          if (saved[ex.id] > 0) { ex.pinned = true; ex.pinned_at_ms = saved[ex.id]; }
          else ex.pinned = false;
        });
      } catch (_) {}
    }
    if (pathname === '/migration/experts') {
      if (body.action === 'pin' || body.action === 'unpin') {
        const target = expertStore.experts.find((x) => x.id === body.id);
        if (!target) return { error: 'expert not found', ok: false };
        const isPin = body.action === 'pin';
        target.pinned = isPin;
        target.pinned_at_ms = isPin ? Date.now() : 0;
        try {
          const saved = JSON.parse(localStorage.getItem('yanban-demo-expert-pins') || '{}') || {};
          saved[target.id] = isPin ? target.pinned_at_ms : -1;
          localStorage.setItem('yanban-demo-expert-pins', JSON.stringify(saved));
        } catch (_) {}
        return { ok: true, expert: clone(target) };
      }
      if (body.action === 'list') {
        const ordered = {
          experts: clone(expertStore.experts).sort((a, b) => Number(!!b.pinned) - Number(!!a.pinned) || ((b.pinned_at_ms || b.last_used_at_ms || 0) - (a.pinned_at_ms || a.last_used_at_ms || 0))),
          teams: clone(expertStore.teams),
        };
        return ordered;
      }
      if (body.action === 'touch') {
        const e = expertStore.experts.find((x) => x.id === body.id);
        if (e) { e.use_count += 1; e.last_used_at_ms = Date.now(); }
        return { ok: true };
      }
      return { ok: true, experts: clone(expertStore.experts), teams: clone(expertStore.teams) };
    }
    if (pathname === '/migration/ecosystem') {
      switch (body.action) {
        case 'skill_library': return { installed: clone(skills), skills: clone(skills) };
        case 'set_skill_enabled': {
          const s = skills.find((x) => x.id === body.skill_id);
          if (s) { if (body.enabled !== undefined) s.enabled = !!body.enabled; if (body.auto_match !== undefined) s.auto_match = !!body.auto_match; if (!s.enabled) s.selected = false; }
          return { ok: true };
        }
        case 'select_skill': {
          const s = skills.find((x) => x.id === body.skill_id);
          if (s) s.selected = !!body.selected;
          return { ok: true };
        }
        case 'uninstall_skill': {
          const i = skills.findIndex((x) => x.id === body.skill_id);
          if (i >= 0) skills.splice(i, 1);
          return { ok: true };
        }
        case 'skill_create': {
          const id = body.name || uid('skill');
          const s = { id, name: id, description: body.description || '', enabled: true, auto_match: true, selected: false, source_kind: 'filesystem', scope: body.scope || 'user', source: '' };
          if (!skills.some((x) => x.id === id)) skills.unshift(s);
          return { ok: true, skill: s };
        }
        case 'install_skill_file': case 'install_skill_folder': case 'install_skill_git': {
          const id = (body.filename || body.url || 'imported-skill').replace(/\.[^.]+$/, '').split('/').pop() || 'imported-skill';
          if (!skills.some((s) => s.id === id)) skills.unshift({ id, name: id, description: '通过导入安装的技能（演示）', enabled: true, auto_match: true, selected: false, source_kind: 'filesystem', scope: 'user', source: body.url || '本地导入' });
          return { ok: true, id };
        }
        case 'delegate_task': {
          const runId = uid('run');
          const goal = String(body.goal || '');
          const children = Array.isArray(body.children) ? body.children : [];
          let nodes;
          if (children.length) {
            nodes = children.map((c) => {
              const p = String((c && c.prompt) || '');
              const role = (c && c.role) || ((p.match(/【角色】([^\n（]+)/) || [])[1]) || '助理';
              const botName = (c && c.bot_name) || ((p.match(/（([^）]+)）/) || [])[1]) || role;
              return { depth: 1, status: 'completed', role: String(role).trim(), bot_name: String(botName || role).trim(), model: (c && c.model) || '', output: roleOutput(role, goal) };
            });
          } else {
            const coordOut = '【协调者总控拆解（演示产出）】\n已收到任务「' + goal.slice(0, 40) + '」。建议按 3 步推进：1) 先明确数据/资料口径与交付标准；2) 拆成「文献脉络—数据统计—图表表达」三条并行子线交叉验证；3) 汇总成带引用的结论与执行清单。建议邀请「文献调研」「数据分析」「科研绘图」角色的 bot 进群后分别认领子任务。';
            nodes = [{ depth: 1, status: 'completed', role: '协调者总控', bot_name: '协调者总控', model: body.main_model || '', output: coordOut }];
          }
          const finalOutput = nodes.map((n) => '【' + n.bot_name + '】\n' + n.output).join('\n\n');
          const run = { run_id: runId, goal: goal.slice(0, 80), status: 'completed', created_at_ms: Date.now(), total_tokens: 1200 + (children.length || 1) * 860, usage_source: '演示统计', final_output: finalOutput, nodes };
          delegations.unshift(run);
          return { run, run_id: runId, status: 'completed' };
        }
        case 'list_delegation_runs': return { runs: delegations.slice(0, body.limit || 20) };
        case 'summon_expert': return { ok: true };
        case 'save_expert': {
          const ex = body.expert || {};
          const item = { id: ex.id || uid('ex'), name: ex.name || '自定义专家', department: ex.department || '通用', description: ex.description || '', avatar_text: (ex.name || '专').charAt(0), avatar_color: '#5B4BD6', use_count: 0, pinned: false, custom: true, persona: ex.system_prompt || '', deliverables: [] };
          const idx = expertStore.experts.findIndex((x) => x.id === item.id);
          if (idx >= 0) expertStore.experts[idx] = item; else expertStore.experts.unshift(item);
          return { ok: true, expert: item };
        }
        case 'expert_team_create': {
          const team = { id: uid('team'), name: body.name || '新专家团', description: body.description || '', avatar_text: (body.name || '团').charAt(0), avatar_color: '#0E7C6B', custom: true, members: expertStore.experts.slice(0, 3).map((e, i) => ({ expert_id: e.id, role: i === 0 ? '团长 · 统筹' : '核心成员' })) };
          expertStore.teams.unshift(team);
          return { ok: true, team };
        }
        case 'connector_create': {
          const id = 'custom-' + Date.now().toString(36);
          connectorsState.push({ id, name: body.name || '自定义连接器', description: body.url || '自定义 MCP 服务', custom: true, availability: 'available', auth_type: 'token', enabled: false, authorized: false, configured: false, values: {}, secrets: {}, fields: [{ key: 'api_key', label: 'API Key', type: 'password', secret: true }], tools: [{ name: 'ping', description: '连通性测试', params: {} }] });
          return { ok: true, id };
        }
        case 'delete_connector': {
          const i = connectorsState.findIndex((c) => c.id === body.connector_id && c.custom);
          if (i >= 0) connectorsState.splice(i, 1);
          return { ok: true };
        }
        case 'export_user_data': return { ok: true, path: 'C:/demo/Documents/研伴备份-demo.zip', out_path: 'C:/demo/Documents/研伴备份-demo.zip' };
        case 'clear_user_data': return { ok: true };
        default: return { ok: true, items: [], list: [] };
      }
    }

    // ---- 连接器 ----
    if (pathname === '/migration/connectors') {
      if (body.action === 'list') return { connectors: clone(connectorsState) };
      const c = connectorsState.find((x) => x.id === body.id);
      if (!c) return { ok: false, error: '连接器不存在' };
      if (body.action === 'oauth_device_start') return { ok: true, status: 'pending_authorization', connected: false, authorized: false, connector_id: 'github', device_code: 'demo-device', user_code: 'ABCD-1234', verification_uri: 'https://github.com/login/device', verification_uri_complete: 'https://github.com/login/device?user_code=ABCD-1234', interval: 5, expires_in: 900 };
      if (body.action === 'oauth_device_poll') {
        if (!c.__demoPolls) c.__demoPolls = 0;
        c.__demoPolls += 1;
        if (c.__demoPolls < 2) return { ok: true, status: 'pending_authorization', connected: false, authorized: false, reason: 'authorization_pending' };
        c.authorized = true; c.configured = true; c.enabled = true;
        return { ok: true, status: 'authorized', connected: true, authorized: true, connector: clone(c) };
      }
      if (body.action === 'oauth_callback') { c.authorized = true; c.configured = true; c.enabled = true; return { ok: true, connector: clone(c) }; }
      if (body.action === 'configure') {
        Object.assign(c.values, body.values || {});
        for (const [k, v] of Object.entries(body.values || {})) {
          const f = (c.fields || []).find((x) => x.key === k);
          if (f && f.secret && v) c.secrets[k] = { set: true, mask: '****' + String(v).slice(-4) };
        }
        c.configured = true;
        c.authorized = true;
        return { ok: true, connector: clone(c) };
      }
      if (body.action === 'toggle') { c.enabled = !!body.enabled; c.configured = true; c.authorized = true; return { ok: true, connector: clone(c) }; }
      if (body.action === 'authorize') { c.authorized = true; c.configured = true; return { ok: true, authorize_url: location.origin + '/help.html', note: '演示模式已完成授权回调' }; }
      if (body.action === 'delete') { c.enabled = false; c.authorized = false; c.configured = false; c.values = {}; c.secrets = {}; return { ok: true, connector: clone(c) }; }
      if (body.action === 'call_tool' && body.id === 'qq-mail') {
        if (body.tool === 'check_connection') return { ok: true, executed: true, status: 'executed', result: { authenticated: true, mailbox: 'INBOX', messages: 3, imap_host: 'imap.qq.com' } };
        if (body.tool === 'list_emails') return { ok: true, executed: true, status: 'executed', result: { total: 1, unread: 0, count: 1, items: [{ id: '101', uid: '101', from: 'demo@qq.com', subject: 'IMAP 演示邮件', snippet: '', receivedAtMs: now - 3600000, read: true, attachmentCount: 0, hasHtml: false }] } };
        if (body.tool === 'read_email') return { ok: true, executed: true, status: 'executed', result: { item: { id: '101', from: 'demo@qq.com', to: 'me@qq.com', subject: 'IMAP 演示邮件', text: '这是演示正文', html: '', attachments: [], receivedAtMs: now - 3600000, read: true } } };
      }
      if (body.action === 'call_tool' && body.id === 'tencent-ses') {
        const args = body.args || {};
        c.__sesSent = c.__sesSent || [];
        c.__sesMails = c.__sesMails || [
          { id: 'm_demo_1', from: 'Alice <alice@example.com>', to: 'inbox@mail.hebiace.xyz', subject: '欢迎使用研伴 SES 邮箱', text: '这是预览环境中的示例邮件正文。\n\n配置好真实 SES 回调地址后，外部发来的邮件会自动出现在这里。', receivedAtMs: now - 15 * 60000, read: false, attachments: [] },
          { id: 'm_demo_2', from: 'notice@example.org', to: 'inbox@mail.hebiace.xyz', subject: '季度账单已生成', text: '您本月的邮件推送服务账单已生成，可在腾讯云控制台查看。', receivedAtMs: now - 2 * 3600000, read: true, attachments: [{ name: 'bill.pdf' }] },
        ];
        let result = {};
        if (body.tool === 'check_connection') result = { configured: true, sesConfigured: true, from: c.values.from_address || 'noreply@mail.hebiace.xyz', callbackUrl: 'https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanSesMail?action=inbound&key=preview-token', stats: { total: c.__sesMails.length, unread: c.__sesMails.filter((m) => !m.read).length } };
        else if (body.tool === 'send_email') {
          result = { accepted: true, messageId: 'preview-ses-msg-' + (c.__sesSent.length + 1), mode: 'simple' };
          c.__sesSent.push({ to: args.to, subject: args.subject });
        } else if (body.tool === 'list_emails') {
          let arr = c.__sesMails.slice().sort((a, b) => b.receivedAtMs - a.receivedAtMs);
          if (args.unread_only === true || args.unread_only === 'true') arr = arr.filter((m) => !m.read);
          if (args.keyword) arr = arr.filter((m) => (m.subject + m.from + m.text).toLowerCase().includes(String(args.keyword).toLowerCase()));
          result = { items: arr.map((m) => ({ id: m.id, from: m.from, to: m.to, subject: m.subject, snippet: m.text.slice(0, 80), receivedAtMs: m.receivedAtMs, read: m.read, attachmentCount: m.attachments.length, hasHtml: false })), total: arr.length, unread: c.__sesMails.filter((m) => !m.read).length };
        } else if (body.tool === 'read_email') {
          const m = c.__sesMails.find((x) => x.id === args.id);
          if (!m) return { ok: true, status: 'failed', executed: false, message: '邮件不存在' };
          m.read = true;
          result = { item: Object.assign({}, m) };
        }
        return { ok: true, executed: true, status: 'executed', tool: body.tool, result };
      }
      if (body.action === 'call_tool') return { ok: true, executed: true, status: 'completed', tool: body.tool, result: { total_count: 3, items: [{ full_name: 'demo/yanban', stars: 1 }, { full_name: 'demo/frontend-kit', stars: 42 }], note: '演示工具返回结果' } };
      return { ok: true, connector: clone(c) };
    }
    if (pathname === '/migration/rea') {
      if (body.action === 'detect') return { version: '0.9.4', note: '演示环境工具链检测结果', tools: [{ name: 'Ghidra', detected: true, version: '11.2', required: false, hint: '可从官网下载', source: '官方站' }, { name: 'radare2', detected: true, version: '5.9.8', required: true, hint: 'winget 安装', source: 'GitHub' }, { name: 'angr', detected: false, version: '', required: false, hint: 'pip install angr', source: 'PyPI' }] };
      if (body.action === 'skill-install') {
        if (!skills.some((s) => s.id === 'rea-reverse')) skills.unshift({ id: 'rea-reverse', name: 'REA 逆向分析技能', description: '使用 REA 工具链进行静态与动态逆向分析（内置技能）', enabled: true, auto_match: true, selected: false, source_kind: 'bundled', scope: 'user' });
        return { ok: true, already_installed: false, note: 'REA 逆向分析技能已加入技能库（演示）。' };
      }
      if (body.action === 'mcp-probe') return { ok: true, server: 'rea-mcp', version: '0.9.4', tool_count: 14, sample_tools: ['analyze_binary', 'decompile_function', 'list_strings', 'trace_calls', 'find_xrefs'], note: '演示模式握手成功' };
      return { ok: true };
    }

    // ---- 项目 / 偏好 / 记忆 / 用量 / 脱敏 / 数据 ----
    if (pathname === '/migration/projects') {
      const action = body.action;
      if (action === 'list') return clone(projects);
      if (action === 'open_folder') {
        const target = projects.find((x) => String(x.id) === String(body.id));
        const path = body.path || (target && target.rootPath) || '';
        return { ok: true, preview: true, path };
      }
      if (action === 'create') {
        const rootPath = body.rootPath || body.root_path || body.folderPath || '';
        const p = {
          id: uid('proj'), name: body.name || '未命名项目',
          description: body.description || '', instructions: body.instructions || '',
          rootPath, folderPath: rootPath,
          created_at_ms: Date.now(), updated_at_ms: Date.now()
        };
        if (Array.isArray(body.windows)) p.windows = clone(body.windows);
        if (Array.isArray(body.rooms)) p.rooms = clone(body.rooms);
        if (Array.isArray(body.bots)) p.bots = clone(body.bots);
        projects.unshift(p);
        saveMockProjects();
        return clone(p);
      }
      if (action === 'update') {
        const p = projects.find((x) => String(x.id) === String(body.id));
        if (p) {
          Object.assign(p, { name: body.name ?? p.name, description: body.description ?? p.description, instructions: body.instructions ?? p.instructions, updated_at_ms: Date.now() });
          const rp = body.rootPath || body.root_path;
          if (rp) { p.rootPath = rp; p.folderPath = rp; }
          if (Array.isArray(body.windows)) p.windows = clone(body.windows);
        if (Array.isArray(body.rooms)) p.rooms = clone(body.rooms);
          if (Array.isArray(body.bots)) p.bots = clone(body.bots);
        }
        saveMockProjects();
        return { ok: true, project: p };
      }
      if (action === 'delete') {
        const i = projects.findIndex((x) => String(x.id) === String(body.id));
        if (i >= 0) projects.splice(i, 1);
        saveMockProjects();
        return { ok: true };
      }
      if (action === 'bot_list') return { bots: clone(bots), account_key: 'demo-owner' };
      if (action === 'bot_save' || action === 'bot_plan') {
        const b = body.bot || body;
        const item = { id: b.id || ('bot-' + (botSeq++)), name: b.name || (b.role || '角色') + ' Bot', role: b.role || '执行', model: b.model || 'cli:claude:claude-sonnet-4-5', status: 'ready', goal: b.goal || b.prompt || '', updated_at_ms: Date.now() };
        if (!bots.some((x) => x.id === item.id)) bots.push(item);
        return { ok: true, bot: item, bots: clone(bots) };
      }
      if (action === 'bot_confirm' || action === 'bot_dispatch') {
        const b = bots.find((x) => x.id === body.bot_id);
        if (b) b.status = action === 'bot_dispatch' ? 'running' : 'ready';
        return { ok: true, status: 'dispatched', request_id: uid('req'), bots: clone(bots) };
      }
      if (action === 'bot_ack_usage' || action === 'bot_delete') {
        if (action === 'bot_delete') { const i = bots.findIndex((x) => x.id === body.bot_id); if (i >= 0) bots.splice(i, 1); }
        return { ok: true, bots: clone(bots) };
      }
      return { ok: true };
    }
    if (pathname === '/migration/mobile/sync-status') return { ok: true, synced_at_ms: Date.now(), revision: 12, pending: 0, conflicts: [], summary: { experts: 8, skills: skills.length, knowledge_meta: knowledge.docs.length } };
    if (pathname === '/migration/preferences') {
      if (method === 'PUT' || method === 'POST') Object.assign(prefs, body || {});
      return clone(prefs);
    }
    if (pathname === '/migration/memory') {
      if (body.action === 'list') return clone(memories);
      if (body.action === 'write') { memories.unshift({ id: uid('mem'), content: body.content || body.text || '', from: '手动添加', created_at_ms: Date.now() }); return clone(memories); }
      if (body.action === 'update') { const m = memories.find((x) => x.id === body.id); if (m) m.content = body.content || body.text || m.content; return { ok: true }; }
      if (body.action === 'delete') { const i = memories.findIndex((x) => x.id === body.id); if (i >= 0) memories.splice(i, 1); return { ok: true }; }
      if (body.action === 'import') { for (const line of (body.lines || [])) if (String(line).trim()) memories.push({ id: uid('mem'), content: String(line).trim(), from: '导入', created_at_ms: Date.now() }); return clone(memories); }
      return { ok: true };
    }
    if (pathname === '/migration/usage') {
      return { total_tokens: 128640, input_tokens: 96420, output_tokens: 32220, total_requests: 268, success_requests: 261, failed_requests: 7, avg_duration_ms: 3420, by_model: [{ name: 'claude-sonnet-4-5', requests: 168, total_tokens: 86400 }, { name: 'deepseek-v4-flash', requests: 72, total_tokens: 31200 }, { name: 'gpt-5.2-codex', requests: 28, total_tokens: 11040 }], by_channel: [{ name: 'Claude Code', requests: 168, total_tokens: 86400 }, { name: 'Magpie', requests: 72, total_tokens: 31200 }], by_day: [{ date: '12-23', total_tokens: 18200 }, { date: '12-24', total_tokens: 22400 }, { date: '12-25', total_tokens: 16900 }, { date: '12-26', total_tokens: 24800 }, { date: '12-27', total_tokens: 19600 }, { date: '12-28', total_tokens: 14140 }, { date: '12-29', total_tokens: 12600 }] };
    }
    if (pathname === '/migration/magpie-quota') return { ok: true, windows: [{ label: '5 小时窗口', used: 32, remaining: 68, reset_at: now + 3600000 }, { label: '本周窗口', used: 41, remaining: 59, reset_at: now + 86400000 * 3 }] };
    if (pathname === '/migration/redact') {
      if (body.action === 'mask') {
        let masked = String(body.text || ''), count = 0;
        for (const w of redactWords) { if (w && masked.includes(w)) { masked = masked.split(w).join('[已脱敏]'); count++; } }
        return { masked, mapping: count ? { '[已脱敏_1]': 'demo' } : {} };
      }
      if (body.action === 'words_get') return { words: clone(redactWords) };
      if (body.action === 'words_set') { redactWords.splice(0, redactWords.length, ...(body.words || [])); return { ok: true, words: clone(redactWords) }; }
      return { items: [{ at_ms: now - 60000, kind: '手机号', count: 1 }], logs: [] };
    }
    if (pathname === '/migration/platform-settings') return { ok: true, files: [] };
    if (pathname === '/migration/knowledge') return handleKnowledge(body);
    if (pathname === '/migration/artifacts') return handleArtifacts(body);

    // ---- 本地模型 / 编排 / 语音 / 浏览器 / 协作 / 助理 ----
    if (pathname === '/migration/local-model') {
      if (body.action === 'local_model_download') return { ok: true, state: 'downloaded', percent: 100, tier: body.tier || 'balanced' };
      if (body.action === 'local_model_delete') return { ok: true, state: 'not_downloaded', percent: 0 };
      return {
        tier: '0.8b', state: 'not_downloaded', percent: 0, downloaded: false, ready: false, downloaded_bytes: 0,
        tiers: [
          { id: '0.8b', label: 'Qwen3-0.6B', size_label: '约 640 MB', downloaded: false },
          { id: '2b', label: 'Qwen3-1.7B', size_label: '约 1.8 GB', downloaded: false },
        ],
        engine_available: false, engine_state: 'not_downloaded', engine_size_label: '约 28 MB', engine_percent: 0,
      };
    }
    if (pathname === '/migration/orchestration') {
      const act = String(body.action || '');
      if (act.indexOf('get') >= 0) return { tasks: [] };
      return [];
    }
    if (pathname === '/migration/voice') {
      return { ok: true, call: { recognition_available: true, tts_available: true, state: 'idle' }, events: [], packs: [{ id: 'speak', name: '大肥鱼说话包', downloaded: false, size_mb: 320 }, { id: 'sing', name: '大肥鱼唱歌包', downloaded: false, size_mb: 460 }] };
    }
    if (pathname === '/migration/browser') {
      // 与 Go wails_browser_ego.go 对齐的有状态演示：单一共享浏览器（共享登录态），DOM Snapshot 带 @N 元素
      const sim = window.__YB_BROWSER_SIM__ || (window.__YB_BROWSER_SIM__ = {
        seq: 0, tseq: 0, values: {}, spaces: [],
      });
      const normUrl = (u) => {
        u = String(u || '').trim();
        if (!u || u === 'about:blank') return 'https://www.bing.com';
        if (u.indexOf('://') < 0 && u.indexOf('about:') !== 0) {
          return (u.indexOf('.') >= 0 && u.indexOf(' ') < 0) ? 'https://' + u : 'https://www.bing.com/search?q=' + encodeURIComponent(u);
        }
        return u;
      };
      const titleOf = (u) => {
        try {
          const p = new URL(u);
          if (p.hostname.indexOf('bing.com') >= 0) return p.searchParams.get('q') ? p.searchParams.get('q') + ' - 搜索' : 'Bing';
          if (p.hostname.indexOf('demo.yanban.local') >= 0) return p.pathname.indexOf('login') >= 0 ? '账号登录 · 演示站点' : '个人中心 · 演示站点';
          if (p.hostname.indexOf('github.com') >= 0) return 'GitHub · Trending';
          return p.hostname.replace(/^www\./, '');
        } catch (e) { return u; }
      };
      const activeTab = (sp) => (sp.tabs || []).find((t) => t.active) || (sp.tabs || [])[0] || null;
      const gotoUrl = (sp, rawUrl, push) => {
        const u = normUrl(rawUrl);
        let t = activeTab(sp);
        if (!t) { t = { target_id: 'tab-' + (++sim.tseq), title: '', url: u, active: true, hist: [u], hi: 0 }; sp.tabs = [t]; }
        if (push !== false) { t.hist = (t.hist || [t.url]).slice(0, (t.hi || 0) + 1); t.hist.push(u); t.hi = t.hist.length - 1; }
        t.url = u; t.title = titleOf(u); t.active = true;
      };
      const listSpaces = () => sim.spaces.map((sp) => ({
        id: sp.id, name: sp.name, owner: sp.owner || 'user', state: sp.state || 'agent', isolated: !!sp.isolated,
        login: '共享登录态（实时）', created_at_ms: sp.created_at_ms || Date.now(),
        tabs: sp.state === 'stopped' ? [] : sp.tabs.map((t) => ({ target_id: t.target_id, title: t.title || titleOf(t.url), url: t.url, active: !!t.active })),
      }));
      const buildContent = (url) => {
        const u = url || 'https://www.bing.com';
        if (u.indexOf('demo.yanban.local/login') >= 0) {
          return [
            'heading "登录你的账号"',
            'text "这是共享浏览器演示站点，你可以直接操作登录，模型也能看到同一页面。"',
            '@1 textbox "邮箱"' + (sim.values['1'] ? ' value="' + sim.values['1'] + '"' : ''),
            '@2 textbox "密码"' + (sim.values['2'] ? ' value="••••••"' : ''),
            '@3 button "登录并继续"',
            'text "演示环境：填任意邮箱密码即可进入个人中心"',
          ].join('\n');
        }
        if (u.indexOf('demo.yanban.local/account') >= 0) {
          return [
            'heading "个人中心（已登录）"',
            'text "当前账号：' + (sim.account || 'demo@yanban.cn') + ' · 登录状态已保存在共享浏览器环境"',
            '@1 button "导出本月报告"',
            '@2 button "新建研究项目"',
            '@3 button "退出登录"',
            'link "返回首页" -> https://www.bing.com',
            'text "本周已运行 12 次任务，产出 8 份报告。"',
          ].join('\n');
        }
        const q = (() => { try { return new URL(u).searchParams.get('q') || ''; } catch (e) { return ''; } })();
        const inputVal = sim.values['1'] !== undefined ? sim.values['1'] : q;
        return [
          'navigation "顶部导航"',
          '@1 textbox "搜索框"' + (inputVal ? ' value="' + inputVal.replace(/"/g, '') + '"' : ''),
          '@2 button "搜索"',
          '@3 button "登录"',
          '@4 link "GitHub Trending" -> https://github.com/trending',
          '@5 link "帮助文档" -> https://example.com/docs',
          'heading "' + (q ? q + ' 搜索结果' : 'Bing 搜索') + '"',
          'text "研伴浏览器支持模型按 DOM 结构读取按钮与输入框，无需截图识别。"',
          '@6 link "了解多智能体协作" -> https://example.com/multi-agent',
          'text "登录状态在共享窗口内实时保留，人和模型看到的是同一个页面。"',
          '@7 button "筛选结果"',
        ].join('\n');
      };
      const act = body.action;
      if (act === 'state') return { ok: true, running: sim.spaces.some((x) => x.state !== 'stopped'), browser: 'Microsoft Edge（演示）', profile: 'browser-profile', spaces: listSpaces() };
      if (act === 'create_space') {
        const sp = { id: 'space-' + (++sim.seq), name: body.name || '研伴浏览器', owner: 'user', state: 'agent', isolated: !!body.isolated, created_at_ms: Date.now(), tabs: [] };
        gotoUrl(sp, body.url || 'https://www.bing.com');
        sim.spaces.push(sp);
        return { ok: true, space_id: sp.id, spaces: listSpaces() };
      }
      const sp = sim.spaces.find((x) => x.id === body.space_id);
      if (act === 'navigate' || act === 'new_tab') {
        if (!sp) return { ok: false, error: 'Space 不存在' };
        if (act === 'new_tab') {
          sp.tabs.forEach((t) => { t.active = false; });
          const t = { target_id: 'tab-' + (++sim.tseq), title: '', url: '', active: true, hist: [], hi: 0 };
          sp.tabs.push(t); gotoUrl(sp, body.url || 'https://www.bing.com');
        } else gotoUrl(sp, body.url);
        return { ok: true, spaces: listSpaces() };
      }
      if (act === 'select_tab' || act === 'close_tab') {
        if (!sp) return { ok: false, error: 'Space 不存在' };
        if (act === 'select_tab') { sp.tabs.forEach((t) => { t.active = t.target_id === body.target_id; }); }
        else {
          sp.tabs = sp.tabs.filter((t) => t.target_id !== body.target_id);
          if (!sp.tabs.length) gotoUrl(sp, 'https://www.bing.com');
          else if (!sp.tabs.some((t) => t.active)) sp.tabs[0].active = true;
        }
        return { ok: true, spaces: listSpaces() };
      }
      if (act === 'snapshot') {
        if (!sp) return { ok: false, error: 'Space 不存在' };
        const t = activeTab(sp), content = buildContent(t.url), cnt = (content.match(/@\d+/g) || []).length;
        return { ok: true, snapshot: { title: titleOf(t.url), url: t.url, content, ref_count: cnt, truncated: false, space_id: sp.id, space_name: sp.name } };
      }
      if (act === 'act') {
        if (!sp) return { ok: false, error: 'Space 不存在' };
        const a = body.act || {}, t = activeTab(sp);
        if (a.kind === 'fill') {
          sim.values[String(a.ref)] = String(a.text || '');
          if (a.submit) {
            if (a.ref === 1) gotoUrl(sp, 'https://www.bing.com/search?q=' + encodeURIComponent(a.text || ''));
          }
        } else if (a.kind === 'click') {
          if (t.url.indexOf('demo.yanban.local/login') >= 0) {
            if (a.ref === 3) { sim.account = sim.values['1'] || 'demo@yanban.cn'; gotoUrl(sp, 'https://demo.yanban.local/account'); }
          } else if (t.url.indexOf('demo.yanban.local/account') >= 0) {
            if (a.ref === 3) { gotoUrl(sp, 'https://www.bing.com'); }
          } else {
            if (a.ref === 2 && (sim.values['1'] || '').trim()) gotoUrl(sp, 'https://www.bing.com/search?q=' + encodeURIComponent(sim.values['1']));
            else if (a.ref === 3) gotoUrl(sp, 'https://demo.yanban.local/login');
            else if (a.ref === 4) gotoUrl(sp, 'https://github.com/trending');
            else if (a.ref === 6) gotoUrl(sp, 'https://example.com/multi-agent');
          }
        } else if (a.kind === 'back' && t.hist && t.hi > 0) { t.hi--; t.url = t.hist[t.hi]; t.title = titleOf(t.url); }
        else if (a.kind === 'forward' && t.hist && t.hi < t.hist.length - 1) { t.hi++; t.url = t.hist[t.hi]; t.title = titleOf(t.url); }
        return { ok: true, result: { ok: true, ref: a.ref || 0, kind: a.kind }, spaces: listSpaces() };
      }
      if (act === 'resume' || act === 'takeover') { if (sp) sp.state = act === 'resume' ? 'agent' : 'user-control'; return { ok: true, spaces: listSpaces() }; }
      if (act === 'stop_space') { if (sp) sp.state = 'stopped'; return { ok: true, spaces: listSpaces() }; }
      return { ok: true, spaces: listSpaces() };
    }
    if (pathname === '/migration/room-pair') {
      if (body.action === 'invite') {
        const m = { id: uid('member'), name: body.name || '新助理', state: 'invited', paused: false };
        room.members.push(m);
        const base = (location.protocol === 'http:' || location.protocol === 'https:') ? location.origin : 'https://pair.yanban.cn';
        return { id: m.id, url: base + '/pair/' + m.id, code: m.id.slice(-6) };
      }
      if (body.action === 'simulate_pending') {
        const name = String(body.name || '').trim().toLowerCase();
        const target = room.members.find((m) => m.state === 'invited' && name && m.name.toLowerCase() === name) ||
          room.members.slice().reverse().find((m) => m.state === 'invited');
        if (target) target.state = 'pending';
        return { ok: true, members: clone(room.members) };
      }
      if (body.action === 'allow') { const m = room.members.find((x) => x.id === body.id); if (m) m.state = 'bound'; return { ok: true }; }
      if (body.action === 'deny' || body.action === 'remove') { const i = room.members.findIndex((x) => x.id === body.id); if (i >= 0) room.members.splice(i, 1); return { ok: true }; }
      if (body.action === 'stop' || body.action === 'resume') { room.stopped = body.action === 'stop'; return { ok: true, stopped: room.stopped }; }
      if (body.action === 'pause' || body.action === 'unpause') { const m = room.members.find((x) => x.id === body.id); if (m) m.paused = body.action === 'pause'; return { ok: true }; }
      if (body.action === 'list') return { members: clone(room.members) };
      const pendingApprovals = room.progress && Array.isArray(room.progress.approvals) ? room.progress.approvals.filter((a) => a.status === 'pending') : [];
      const progClone = room.progress ? Object.assign(clone(room.progress), { approvals: pendingApprovals }) : null;
      return { members: clone(room.members), messages: clone(room.messages), tasks: clone(room.tasks), shared_memory: ['研伴前端统一使用中性灰浅色体系'], stopped: room.stopped, progress: progClone, approvals: pendingApprovals, collab: { enabled: true, max_rounds: 6, auto_dispatch: true } };
    }
    if (pathname === '/migration/collaboration') {
      if (body.action === 'send') {
        const mentions = Array.isArray(body.mentions) ? body.mentions : [];
        const members = room.members.filter(m => m.state === 'bound' && (body.mention_all || mentions.includes(m.id) || mentions.includes(m.name)));
        if (mentions.length && !members.length) return {ok:false};
        startCollabSimTask(String(body.text || ''), members.map(m => m.name), body.mention_all);
        return { ok: true, message: { mention_ids: members.map(m => m.id) } };
      }
      if (body.action === 'approval_decide') {
        decideCollabSimApproval(String(body.approval_id || ''), !!body.allow);
        return { ok: true };
      }
      if (body.action === 'stop_all' || body.action === 'stop') {
        room._runId = (room._runId || 0) + 1;
        if (room.progress && room.progress.status !== 'done') room.progress.status = 'stopped';
        return { ok: true };
      }
      if (body.action === 'resume' || body.action === 'resume_all' || body.action === 'continue') {
        if (room.progress && room.progress.status === 'stopped') {
          room.progress.status = 'running';
          const runId = room._runId || 0;
          const items = room.progress.items || [];
          const alreadyApproval = !!(items[2] && items[2].status === 'done');
          simLater(function () {
            if (!room.progress || room.progress.status !== 'running') return;
            const lead = room.progress.lead || 'Muse';
            if (!alreadyApproval) {
              setSimItem(1, 'done');
              setSimItem(2, 'active', '');
              room.progress.status = 'awaiting_approval';
              room.progress.approvals = [{
                id: 'ap-' + Date.now(), title: '执行权限与配置写入审批',
                reason: lead + ' 准备落地方案（涉及本地配置写入与命令执行），按约定先请你批准后再继续。',
                requester: lead, status: 'pending', ts_ms: Date.now(),
              }];
            } else {
              finishSimRemaining(true, runId, null);
            }
          }, 900, runId);
        }
        return { ok: true };
      }
      return { ok: true };
    }
    if (pathname === '/migration/attachment-add') return { ok: true, name: body.name, path: 'C:/demo/uploads/' + (body.name || 'file.txt'), text: '演示附件内容摘要' };
    if (pathname === '/migration/update') return { current_version: '1.3.31', available_version: '', phase: 'latest', error: '' };
    if (pathname === '/migration/app-ready') return { ok: true };
    if (pathname === '/migration/onboarding') {
      if (method === 'POST') {
        const act = body.action;
        const stage = String(body.stage || '');
        if (act === 'mark' && ['login', 'assistant', 'model'].includes(stage)) onbState[stage + '_done'] = true;
        else if (act === 'skip' && stage && !onbState.skipped.includes(stage)) onbState.skipped.push(stage);
        else if (act === 'restart') { onbState = onbDefault(); wechatSession = { state: 'anonymous' }; qrPollCount = 0; }
        saveOnb();
      }
      return clone(onbState);
    }
    if (pathname === '/migration/wechat/qr') {
      const act = body.Action || body.action;
      if (method === 'GET' || !act) return clone(wechatSession);
      if (act === 'forget' || act === 'logout') { wechatSession = { state: 'anonymous' }; return clone(wechatSession); }
      if (act === 'start') {
        qrPollCount = 0;
        wechatSession = { state: 'pending', image: DEMO_QR_BASE64, expires: Date.now() + 300000, message: '微信扫码预览（也可直接用左侧账号密码登录）' };
        return clone(wechatSession);
      }
      if (act === 'poll') {
        // 轮询只反映真实状态，不再自动确认；停留扫码页直到用户主动确认。
        if (wechatSession.state === 'pending') qrPollCount += 1;
        return clone(wechatSession);
      }
      if (act === 'confirm_demo') {
        // 首次扫码登录：进入「头像昵称 + 绑定邮箱 + 设置密码」同屏页。
        wechatSession = { state: 'confirmed', nickname: '', avatar: '', email_masked: '', needs_email_binding: true, needs_profile: false, password_set: false, account: 'wechat-demo', persisted: true };
        return clone(wechatSession);
      }
      if (act === 'password_reset_code') {
        return Object.assign({}, clone(wechatSession), { reset_code_sent: true });
      }
      if (act === 'password_reset') {
        const em = String(body.email || 'user@example.com');
        const parts = em.split('@');
        wechatSession = { state: 'confirmed', nickname: (parts[0] || '演示用户').slice(0, 20), avatar: '', email_masked: (em.slice(0, 2) + '***@' + (parts[1] || 'example.com')), needs_email_binding: false, needs_profile: false, password_set: true, account: em, persisted: true };
        return clone(wechatSession);
      }
      if (act === 'password_login' || act === 'register') {
        wechatSession = { state: 'confirmed', nickname: body.account || '演示用户', avatar: '', email_masked: 'demo***@example.com', needs_email_binding: false, needs_profile: false, password_set: true, account: body.account || 'demo-owner', persisted: true };
        return clone(wechatSession);
      }
      if (act === 'email_code_request') return Object.assign({}, clone(wechatSession), { state: 'confirmed', email_code_sent: true });
      if (act === 'email_bind') {
        const em = String(body.email || 'demo@example.com');
        const parts = em.split('@');
        wechatSession = Object.assign({}, wechatSession, { state: 'confirmed', email_masked: (em.slice(0, 2) + '***@' + (parts[1] || 'example.com')), needs_email_binding: false, password_set: true });
        return clone(wechatSession);
      }
      if (act === 'set_nickname') { wechatSession.nickname = body.nickname || wechatSession.nickname; return clone(wechatSession); }
      if (act === 'set_avatar') {
        if (body.bytes_base64) wechatSession.avatar = 'data:image/' + (body.extension === 'jpeg' ? 'jpeg' : 'png') + ';base64,' + body.bytes_base64;
        return clone(wechatSession);
      }
      return clone(wechatSession);
    }
    if (pathname === '/migration/auth/session') return { logged_in: wechatSession.state === 'confirmed', nickname: wechatSession.nickname || '' };
    return { ok: true };
  }

  function handleKnowledge(body) {
    const cats = knowledge.categories.map((c) => ({ ...c, documents: knowledge.docs.filter((d) => d.category_id === c.id).length }));
    const tagMap = {};
    knowledge.docs.forEach((d) => (d.tags || []).forEach((t) => { tagMap[t] = (tagMap[t] || 0) + 1; }));
    switch (body.action) {
      case 'overview': return { documents: knowledge.docs.length, ready: knowledge.docs.filter((d) => d.status === 'ready').length, failed: 0, chunks: knowledge.docs.reduce((s, d) => s + d.chunk_count, 0), memories: knowledge.memories.length, entities: 18, relations: 26, categories: cats, tags: Object.entries(tagMap).map(([name, count]) => ({ name, documents: count, count })), semantic_note: '（演示数据）' };
      case 'status': return { auto_ingest: true, ready: true };
      case 'auto_ingest_set': return { auto_ingest: !!body.enabled };
      case 'list': {
        let docs = knowledge.docs;
        if (body.category_id) docs = docs.filter((d) => d.category_id === body.category_id);
        if (body.tag) docs = docs.filter((d) => (d.tags || []).includes(body.tag));
        return clone(docs);
      }
      case 'document': {
        const d = knowledge.docs.find((x) => x.id === body.id) || knowledge.docs[0];
        return { document: { ...clone(d), chunks: [{ id: 'chunk-1', seq: 1, text: d.summary + '\n\n本段为演示原文块内容，正式版中这里显示从文件中切分出的完整段落，并支持定位与引用。' }, { id: 'chunk-2', seq: 2, text: '补充说明：研伴的知识库在本地保存原文与索引，支持按分类、标签过滤以及关键词 + 实体关系混合检索。' }] }, category_name: (cats.find((c) => c.id === d.category_id) || {}).name || '', related: [] };
      }
      case 'chunk': return { chunk_id: body.chunk_id, citation: '《研伴产品白皮书 v1.3.pdf》 · 第 1 块', text: '研伴支持多模型接入与本地隐私脱敏。知识库中的实体关系由规则抽取，用于扩展关键词检索召回范围。', entities: ['研伴', '本地脱敏'], category_name: '产品资料', prev_chunk_id: '', next_chunk_id: '', related: [] };
      case 'search': return { mode: 'hybrid', hits: [{ doc_name: knowledge.docs[0].name, chunk_id: 'chunk-1', snippet: '与「' + (body.query || '') + '」相关：研伴支持多模型接入、专家编排与本地隐私脱敏，知识库原文保留完整引用定位。', score: 0.92, via: '关键词+实体', category_name: '产品资料', tags: ['产品'], entities: ['研伴'], matched_terms: [body.query || ''] }], memories: knowledge.memories.slice(0, 1) };
      case 'ask': return { citations: [{ doc_name: knowledge.docs[0].name, chunk_id: 'chunk-1', snippet: '引用原文：研伴本地优先架构与脱敏说明（演示检索结果，不调用模型生成答案）。', score: 0.95, via: '原文引用' }], memories: [], note: '知识库问答演示：仅返回命中原文引用。' };
      case 'memory_list': return { memories: clone(knowledge.memories) };
      case 'memory_add': { const m = { id: uid('km'), text: body.text || '', scope: body.scope || 'user', source: '手动添加', updated_at_ms: Date.now(), revision: 1, tags: [] }; knowledge.memories.unshift(m); return { ...m, merged: false }; }
      case 'memory_delete': { const i = knowledge.memories.findIndex((m) => m.id === body.id); if (i >= 0) knowledge.memories.splice(i, 1); return { ok: true }; }
      case 'entities': return { entities: [{ name: '研伴', count: 12 }, { name: 'Claude Code', count: 7 }, { name: 'Magpie', count: 5 }, { name: '本地脱敏', count: 4 }, { name: 'OpenAI', count: 3 }] };
      case 'graph': return { edges: [{ from: body.entity, to: '本地脱敏', weight: 6 }, { from: body.entity, to: 'Claude Code', weight: 4 }, { from: body.entity, to: 'Magpie', weight: 2 }] };
      case 'organize': return { report: { summary: '去重合并 1 条记忆，重建 3 份文档的实体索引（演示）' } };
      case 'import': {
        const name = body.name || '新导入资料.txt';
        const d = { id: uid('doc'), name, kind: name.endsWith('.pdf') ? 'pdf' : 'text', pages: name.endsWith('.pdf') ? 8 : 0, chunk_count: 6, chars: 4200, size_bytes: 12800, status: 'ready', category_id: body.category_id || '', tags: body.tags || [], summary: '刚刚导入的演示资料摘要。', entities: ['研伴'], created_at_ms: Date.now(), warnings: [] };
        knowledge.docs.unshift(d);
        return { document: clone(d), category_name: '', auto_category: false, duplicate: false, classification_updated: false };
      }
      case 'update_doc': { const d = knowledge.docs.find((x) => x.id === body.id); if (d) { if (body.category_id !== undefined) d.category_id = body.category_id; if (body.tags !== undefined) d.tags = body.tags; } return { ok: true }; }
      case 'delete': { const i = knowledge.docs.findIndex((x) => x.id === body.id); if (i >= 0) knowledge.docs.splice(i, 1); return { ok: true }; }
      case 'category_create': { knowledge.categories.push({ id: uid('cat'), name: body.name || '新分类', documents: 0 }); return { ok: true }; }
      case 'category_rename': { const c = knowledge.categories.find((x) => x.id === body.id); if (c) c.name = body.name; return { ok: true }; }
      case 'category_delete': { const i = knowledge.categories.findIndex((x) => x.id === body.id); if (i >= 0) knowledge.categories.splice(i, 1); return { ok: true }; }
      default: return { ok: true };
    }
  }

  function handleArtifacts(body) {
    switch (body.action) {
      case 'list': return clone(artifacts);
      case 'root': return { base: 'C:/demo', artifacts_dir: 'C:/demo/Documents/研伴产物', configurable: true };
      case 'create': {
        const a = { id: uid('art'), kind: body.kind || 'doc', title: body.title || '未命名产物', favorite: false, in_kb: false, created_at_ms: Date.now(), updated_at_ms: Date.now(), versions: [{ version: 1, content: body.content || '', created_at_ms: Date.now(), note: '创建' }] };
        artifacts.unshift(a); return artResult(a);
      }
      case 'add-version': {
        const a = findArtifact(body.id); if (!a) return { error: '产物不存在' };
        a.versions.push({ version: a.versions.length + 1, content: body.content || '', created_at_ms: Date.now(), note: body.note || '编辑保存' }); a.updated_at_ms = Date.now();
        return artResult(a);
      }
      case 'restore-version': { const a = findArtifact(body.id); if (a) a.updated_at_ms = Date.now(); return artResult(a); }
      case 'favorite': { const a = findArtifact(body.id); if (a) a.favorite = body.favorite; return artResult(a); }
      case 'rename': { const a = findArtifact(body.id); if (a) { a.title = body.title; a.updated_at_ms = Date.now(); } return artResult(a); }
      case 'duplicate': { const a = findArtifact(body.id); if (a) { const cp = clone(a); cp.id = uid('art'); cp.title = a.title + '（副本）'; cp.created_at_ms = Date.now(); artifacts.unshift(cp); return artResult(cp); } return { error: '不存在' }; }
      case 'delete': { const a = findArtifact(body.id); if (a) a.deleted_at_ms = Date.now(); return { ok: true }; }
      case 'restore': { const a = findArtifact(body.id); if (a) a.deleted_at_ms = 0; return artResult(a); }
      case 'purge': { artifacts = artifacts.filter((x) => x.id !== body.id); return { ok: true }; }
      case 'empty-trash': { artifacts = artifacts.filter((x) => !(x.deleted_at_ms > 0)); return { ok: true }; }
      case 'mark-kb': { const a = findArtifact(body.id); if (a) a.in_kb = true; return artResult(a); }
      case 'root-set': return { base: 'C:/demo', artifacts_dir: body.path || 'C:/demo/Documents/研伴产物', configurable: true };
      case 'export-format': return { ok: true, path: 'C:/demo/Documents/研伴产物/' + ((findArtifact(body.id) || {}).title || '产物') + '.' + (body.format || 'docx'), saved: true, format: body.format };
      case 'share-get': { const a = findArtifact(body.id) || {}; return { enabled: !!a.shared, days: a.share_days || 7, code_on: !!a.share_code_on, code: a.share_code || '8624', url: a.share_url || '', expires_at: a.share_expires_at_ms || 0, qr_data: a.shared ? DEMO_QR_BASE64 : null, configured: true, logged_in: true }; }
      case 'share-enable': { const a = findArtifact(body.id); if (a) { a.shared = true; a.share_url = location.origin + '/share/demo-' + a.id.slice(-4); a.share_code = String(Math.floor(1000 + Math.random() * 9000)); a.share_code_on = body.code_on; a.share_days = body.days || 7; a.share_expires_at_ms = Date.now() + (body.days || 7) * 86400000; } return { enabled: true, days: (a || {}).share_days || 7, code_on: !!(a && a.share_code_on), code: (a || {}).share_code || '8624', url: (a || {}).share_url || '', expires_at: (a || {}).share_expires_at_ms || 0, qr_data: DEMO_QR_BASE64, configured: true, logged_in: true }; }
      case 'share-disable': { const a = findArtifact(body.id); if (a) { a.shared = false; a.share_url = ''; } return { enabled: false, days: 7, code_on: false, code: '', url: '', expires_at: 0, qr_data: null, configured: true, logged_in: true }; }
      default: return { ok: true };
    }
  }

  // ---- 拦截 fetch ----
  const rawFetch = window.fetch ? window.fetch.bind(window) : null;
  window.fetch = function (input, init = {}) {
    const urlStr = typeof input === 'string' ? input : (input && input.url) || '';
    let parsed;
    try { parsed = new URL(urlStr, location.href); } catch (e) { return rawFetch ? rawFetch(input, init) : Promise.reject(e); }
    const mIdx = parsed.pathname.indexOf('/migration/');
    const apiPath = mIdx >= 0 ? parsed.pathname.slice(mIdx) : '';
    if (!apiPath) {
      return rawFetch ? rawFetch(input, init) : Promise.resolve(new Response('', { status: 200 }));
    }
    const method = String(init.method || (input && input.method) || 'GET').toUpperCase();
    let body = {};
    if (init.body) {
      try { body = typeof init.body === 'string' ? JSON.parse(init.body) : {}; } catch (e) { body = {}; }
    }
    return new Promise((resolve) => {
      setTimeout(() => {
        Promise.resolve()
          .then(() => handleApi(apiPath, method, body, parsed.searchParams))
          .then((data) => resolve(data instanceof Response ? data : jsonResponse(data)))
          .catch((err) => {
            console.error('[preview-mock]', parsed.pathname, err);
            resolve(jsonResponse({ ok: false, error: String(err && err.message || err) }, 500));
          });
      }, 120);
    });
  };

  // ---- 预览模式专属：清理「即将推出 / 后端未接通」阻断项并提供干净预览反馈（正式版不受影响） ----
  const previewDetailFeedback = (label) => {
    toast('已打开「' + (label || '功能') + '」演示面板');
  };
  document.addEventListener('click', (e) => {
    const t = e.target && e.target.closest ? e.target : null;
    if (!t || !t.closest) return;
    const actEl = t.closest('[data-preview-act]');
    if (actEl) {
      e.preventDefault();
      e.stopPropagation();
      previewDetailFeedback(actEl.dataset.previewAct || actEl.textContent.trim());
      return;
    }
    const toastBtn = t.closest('[data-toast]');
    if (toastBtn && /即将推出|后端未接通/.test(toastBtn.dataset.toast || '')) {
      e.preventDefault();
      e.stopPropagation();
      previewDetailFeedback(toastBtn.textContent.trim() || toastBtn.dataset.toast.replace(/即将推出.*/, ''));
      return;
    }
    const disBtn = t.closest('button[disabled], .wb-btn-outline[disabled]');
    if (disBtn && /即将推出/.test((disBtn.title || '') + ' ' + disBtn.textContent)) {
      e.preventDefault();
      e.stopPropagation();
      disBtn.disabled = false;
      previewDetailFeedback(disBtn.textContent.replace('即将推出', '').trim() || '该功能');
    }
  }, true);

  const scrubPreviewNodes = () => {
    if (!window.__YANBAN_PREVIEW_DEMO__ || !document.body) return;
    document.querySelectorAll('.wb-beta').forEach((el) => {
      if ((el.textContent || '').trim() === '即将推出' && el.parentNode) el.parentNode.removeChild(el);
    });
    document.querySelectorAll('button[title*="即将推出"]').forEach((btn) => {
      if (btn.disabled) {
        btn.disabled = false;
        btn.removeAttribute('title');
        if (btn.textContent.trim() === '绑定即将推出') btn.textContent = '绑定';
        if (!btn.dataset.previewAct) btn.dataset.previewAct = btn.textContent.trim() || '该功能';
      }
    });
    const vs = document.getElementById('vsControlMode');
    if (vs) {
      if (vs.disabled) vs.disabled = false;
      if (vs.title) vs.removeAttribute('title');
    }
    const vsLabel = document.getElementById('vsControlLabel');
    if (vsLabel && vsLabel.textContent !== '电脑操控') vsLabel.textContent = '电脑操控';
  };
  let scrubQueued = false;
  const scheduleScrub = () => {
    if (scrubQueued) return;
    scrubQueued = true;
    setTimeout(() => { scrubQueued = false; scrubPreviewNodes(); }, 60);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => { scrubPreviewNodes(); scheduleScrub(); });
  else { scrubPreviewNodes(); }
  window.addEventListener('load', scrubPreviewNodes);

  // ---- 补充：wails-projects 的 __yanbanWails 未识别的命令回落到 __yanbanInvoke ----
  window.addEventListener('DOMContentLoaded', () => {
    setTimeout(() => {
      if (window.__yanbanWails && window.__yanbanInvoke) {
        const orig = window.__yanbanWails.invoke.bind(window.__yanbanWails);
        window.__yanbanWails.invoke = async (cmd, args) => {
          try { return await orig(cmd, args); }
          catch (e) {
            if (/尚未迁移|unavailable/i.test(String(e && e.message || e))) return window.__yanbanInvoke(cmd, args || {});
            throw e;
          }
        };
      }
    }, 50);

    const head = document.querySelector('.collab-head');
    if (head) {
      const demo = document.createElement('button');
      demo.type = 'button'; demo.id = 'ybPhoneDemo'; demo.textContent = '模拟手机任务';
      demo.onclick = () => {
        const available = room.members.filter(m => m.state === 'bound' && !m.paused && !room.stopped);
        const pref = JSON.parse(localStorage.getItem('yanban-default-lead') || 'null');
        const lead = available.length === 1 ? available[0] : available.find(m => m.id === (pref?.id || 'm-muse'));
        const names = available.map(m => m.name);
        if (!available.length) return window.toast('模拟 · 暂无可用助理');
        const tag = '【模拟手机任务 #' + nextMsgId + '】';
        pushRoomMsg({from:'Owner', to:names.join('、'), recipients:names, mentions:names, text:tag+'请研伴检查插件页交互，并整理验收清单。'});
        available.filter(m => m !== lead).forEach((m,i) => pushRoomMsg({from:m.name, text:tag+['建议核对开关状态和错误提示。','建议补充窄屏与键盘操作检查。'][i%2]}));
        if (lead) pushRoomMsg({from:lead.name, text:tag+(names.length === 1 ? '目前只有我可用，我会独立处理并汇报。' : '我来统一分配交互检查和验收清单整理，再汇总反馈。')});
        else pushRoomMsg({from:'Owner', text:tag+'默认协调助理不可用，等待确认，未派发。'});
        window.refreshCollab();
      };
      head.appendChild(demo);
    }
    // 在预览模式注入一个不抢眼的「功能导览」抽屉入口，方便一次看全所有页面与弹窗。
    const style = document.createElement('style');
    style.textContent = `
      #demoHubBtn{position:fixed;right:18px;bottom:18px;z-index:180;display:inline-flex;align-items:center;gap:7px;padding:9px 14px;border-radius:999px;background:var(--card,#fff);color:var(--ink,#1f1f1f);font:13px/1.2 -apple-system,"Segoe UI","Microsoft YaHei",sans-serif;box-shadow:0 4px 16px rgba(0,0,0,.08);cursor:pointer;border:1px solid var(--border,#e5e5e3)}
      #demoHubBtn:hover{background:var(--hover,#f0f0ee)}
      #demoHubDrawer{position:fixed;right:18px;bottom:64px;width:320px;max-height:74vh;overflow:auto;z-index:181;background:var(--card,#fff);color:var(--ink,#1f1f1f);border:1px solid var(--border,#e5e5e3);border-radius:16px;box-shadow:0 20px 56px rgba(15,23,42,.22);padding:14px;display:none;font:13px/1.5 -apple-system,"Segoe UI","Microsoft YaHei",sans-serif}
      #demoHubDrawer.open{display:block}
      #demoHubDrawer h4{margin:10px 4px 6px;font-size:11.5px;color:var(--sub,#6f6f6f);font-weight:600;letter-spacing:.04em}
      #demoHubDrawer h4:first-child{margin-top:2px}
      #demoHubDrawer .dh-grid{display:grid;grid-template-columns:1fr 1fr;gap:6px}
      #demoHubDrawer button.dh-item{border:1px solid var(--border,#e5e5e3);background:var(--hover,#f4f4f2);color:var(--ink,#1f1f1f);border-radius:8px;padding:7px 9px;text-align:left;font-size:12.5px;cursor:pointer}
      #demoHubDrawer button.dh-item:hover{background:var(--sel,#e9e9e6);border-color:var(--border-strong,#d4d4d1)}
      #demoHubDrawer .dh-note{font-size:11.5px;color:var(--sub,#6f6f6f);padding:4px;margin-bottom:4px}
    `;
    document.head.appendChild(style);
    const btn = document.createElement('button');
    btn.id = 'demoHubBtn';
    btn.innerHTML = '<span>✦</span><span>功能导览 · 演示模式</span>';
    btn.title = '一键打开所有功能页面与弹窗';
    const drawer = document.createElement('div');
    drawer.id = 'demoHubDrawer';
    btn.onclick = () => drawer.classList.toggle('open');
    document.body.appendChild(btn);
    document.body.appendChild(drawer);

    const closeAllOverlays = () => {
      document.querySelectorAll('.overlay.open,.plug-overlay.open,.settings-overlay.open,.mem-overlay.open,.prov-overlay.open,.proj-overlay.open,.art-overlay.open,.confirm-overlay.open,.cl-overlay.open,.login-overlay.open,.setup-overlay').forEach((el) => {
        el.classList.remove('open');
      });
    };
    const run = (fn) => {
      closeAllOverlays();
      drawer.classList.remove('open');
      try { fn(); } catch (e) { console.error(e); toast('打开失败：' + (e && e.message || e)); }
    };

    const groups = [];
    groups.push(['主功能页面（左侧导航也有）', [
      ['首页对话', () => onNav({ id: 'new', label: '新建' })],
      ['项目空间', () => openProjects()],
      ['资料库', () => onNav({ id: 'library', label: '资料库' })],
      ['任务成果', () => openArtifacts()],
      ['插件 · 专家', () => openPlugins('expert')],
      ['插件 · 专家团', () => { openPlugins('expert'); plugState.expertView = '专家团'; renderPlugins(); }],
      ['插件 · 技能', () => openPlugins('skill')],
      ['插件 · 连接器', () => openPlugins('connector')],
      ['助理协作小房间', () => openCollab()],
      ['已安装插件下拉', () => { openPlugins('skill'); document.getElementById('plugAdd').click(); }],
      ['内置浏览器面板', () => { const t = document.getElementById('bpToggle'); if (t) t.click(); }],
      ['成果预览面板', async () => { await openArtifacts(); document.querySelector('#libraryPage [data-lib-file^="art:"]')?.click(); }],
    ]]);
    groups.push(['设置中心（共 15 个标签）', []]);
    const settingsItems = [];
    if (typeof SM_GROUPS !== 'undefined') {
      SM_GROUPS.forEach((g) => (g.items || []).forEach((it) => settingsItems.push([it.label, () => openSettingsModal(it.id)])));
    }
    if (!settingsItems.length) settingsItems.push(['通用', () => openSettingsModal('general')], ['模型', () => openSettingsModal('providers')]);
    groups.push(['全部设置子页面', settingsItems]);
    groups.push(['弹窗 / 向导弹窗', [
      ['全局搜索', () => openSearch()],
      ['模型用量面板', () => { const b = document.getElementById('usageBtn') || document.querySelector('[data-usage-toggle]') || document.getElementById('settingsMenuBtn'); if (b) b.click(); else openSettingsModal('providers'); }],
      ['管理云端记忆', () => openMemModal()],
      ['添加模型提供方', () => openSettingsModal('providers')],
      ['模型配置向导', () => openSetupWizard()],
      ['连接助理向导', () => openAsstGuide()],
      ['登录研伴弹窗', () => {
        document.getElementById('loginOverlay').classList.add('open');
        if (window.setLoginMode) window.setLoginMode('pwd');
        const qr = document.getElementById('loginQr');
        if (qr) qr.innerHTML = '<img src="' + DEMO_QR_BASE64 + '" alt="微信登录小程序码（演示）">';
        const st = document.getElementById('loginQrStatus');
        if (st) { st.textContent = '演示二维码 · 可用左侧账号密码直接登录'; st.className = 'login-qr-status ok'; }
      }],
      ['微信扫码登录视图', () => {
        document.getElementById('loginOverlay').classList.add('open');
        if (window.setLoginMode) window.setLoginMode('pwd');
        const qr = document.getElementById('loginQr');
        if (qr) qr.innerHTML = '<img src="' + DEMO_QR_BASE64 + '" alt="微信登录小程序码（演示）">';
      }],
      ['帮助中心', () => { openSettingsModal('help'); setTimeout(() => { const b = document.getElementById('smHelpOpenBtn'); if (b) b.click(); }, 150); }],
      ['更新日志', () => document.getElementById('changelogOverlay').classList.add('open')],
    ]]);
    groups.push(['账号与助理协作配置（新）', [
      ['新建项目与 Bot 团队（三步向导）', () => { window.openProjModal && window.openProjModal(); }],
      ['项目列表（点卡片进项目群）', () => { openProjects(); }],
      ['个人主页数据同步（单按钮）', () => { openSettingsModal('account'); }],
      ['CLI 登录体验（Codex / Antigravity）', () => { openSettingsModal('providers'); setTimeout(() => toast('在左侧点 Codex CLI 或 Antigravity CLI，再点右侧「登录」体验浏览器授权'), 300); }],
      ['模型配置向导（新浏览器登录卡）', () => openSetupWizard()],
    ]]);
    groups.push(['更多工具', [
      ['创建技能弹窗', () => { openPlugins('skill'); openSkillCreateModal(); }],
    ]]);
    groups.push(['新手引导（重绘版）', [
      ['第 1 步 · 登录与账号', () => { location.href = location.origin + location.pathname + '?guide=1'; }],
      ['第 2 步 · 连接助理', () => { location.href = location.origin + location.pathname + '?guide=assistant'; }],
      ['第 3 步 · 设置模型', () => { location.href = location.origin + location.pathname + '?guide=model'; }],
      ['全流程重跑（从第 1 步开始）', () => { try { localStorage.removeItem('ybPreviewGuideDone'); } catch (e) {} location.href = location.origin + location.pathname + '?guide=1'; }],
    ]]);

    drawer.innerHTML = '<div class="dh-note">纯前端演示：所有数据在内存中模拟，点击安装/连接/保存立即生效。可从这里一键打开每个功能页面。</div>' +
      groups.map(([title, items], gi) => title === '设置中心（共 15 个标签）' ? '' : '<h4>' + title + '</h4><div class="dh-grid">' + items.map((it, ii) => '<button type="button" class="dh-item" data-g="' + gi + '" data-i="' + ii + '">' + it[0] + '</button>').join('') + '</div>').join('');
    drawer.addEventListener('click', (e) => {
      const b = e.target.closest('.dh-item');
      if (!b) return;
      e.stopPropagation(); e.preventDefault();
      const group = groups[Number(b.dataset.g)];
      const item = group && group[1][Number(b.dataset.i)];
      if (item) run(item[1]);
    });

    // 避免右下角导览按钮挡住发送/主按钮（设置弹窗打开时自动隐藏）
    const syncHubVis = () => {
      const anyOpen = document.querySelector('.settings-overlay.open,.plug-overlay.open,.login-overlay.open,.setup-overlay.open');
      const nextDisp = anyOpen ? 'none' : 'inline-flex';
      if (btn.style.display !== nextDisp) btn.style.display = nextDisp;
      if (anyOpen && drawer.classList.contains('open')) drawer.classList.remove('open');
    };
    new MutationObserver(syncHubVis).observe(document.body, { attributes: true, attributeFilter: ['class'], subtree: true });
    scrubPreviewNodes();
    new MutationObserver(scheduleScrub).observe(document.body, { childList: true, subtree: true });
  });
})();
