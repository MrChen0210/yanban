#!/usr/bin/env node
/*
 * 第 7 项「页面精致化」可重复截图工具（只读，不改产品 UI）。
 *
 * 用本机 Edge headless + CDP（Node 22 自带全局 WebSocket）加载真实
 * apps/yanban-desktop/ui/index.html（file://），注入最小 mock 后端（仅填充演示数据，
 * 不伪造功能），显示指定面板，按桌面 1440x900 / 移动 390x844 输出到 04-test/第7项-截图/。
 *
 * 用法：
 *   node tools/ui_screenshots.js                       # 全部页面，两种设备
 *   node tools/ui_screenshots.js --only home,settings  # 只截指定页面
 *   node tools/ui_screenshots.js --device desktop      # 只桌面
 *   node tools/ui_screenshots.js --out 04-test/第7项-截图
 *
 * 依赖：本机 Microsoft Edge（可用 EDGE_PATH 覆盖）；无需 npm 安装。
 */
'use strict';
const fs = require('fs');
const os = require('os');
const path = require('path');
const net = require('net');
const { spawn } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const INDEX = path.join(ROOT, 'apps/yanban-desktop/ui/index.html');
const MOBILE_INDEX = path.join(ROOT, 'apps/yanban-mobile/ui/index.html');

const DEVICES = {
  desktop: { width: 1440, height: 900, mobile: false, dsf: 1, index: 'desktop' },
  mobile: { width: 390, height: 844, mobile: true, dsf: 2, index: 'mobile' },   // 独立移动端 app（apps/yanban-mobile），非本次桌面改造范围
  deskwin: { width: 390, height: 844, mobile: true, dsf: 2, index: 'desktop' }, // 桌面壳在手机宽度下的响应式（V6 用）
  tablet: { width: 1000, height: 800, mobile: false, dsf: 1, index: 'desktop' }, // 761–1100 断点（V6 侧栏 186px）
};

// The screenshot harness renders the real index.html with mock IPC. Brand icons
// are compiled into the Rust binary in production; here we mirror the same map
// from the local source PNGs so the picker can be inspected offline.
const BRAND_ICON_DIR = path.join(ROOT, 'apps/yanban-desktop/ui/brand-icons');
const BRAND_ICON_MAP = (() => {
  const out = {};
  if (!fs.existsSync(BRAND_ICON_DIR)) return out;
  for (const file of fs.readdirSync(BRAND_ICON_DIR)) {
    if (!file.endsWith('.png')) continue;
    out[file.slice(0, -4)] = 'data:image/png;base64,' + fs.readFileSync(path.join(BRAND_ICON_DIR, file)).toString('base64');
  }
  return out;
})();

// 页面清单（参数化）。prepare: home=不改; dom:x=直接显示静态面板; nav:x=点击导航触发真实 openPanel/加载器;
// modelui:x=打开 ModelUI 设置主从并定位到分区 x（通用/外观/模型通道/CLI/生态/定时/资料库/用量/更新/配对/数据同步）。
const PAGES = [
  { key: 'home', label: '首页/任务', prepare: 'none' },
  { key: 'projects', label: '项目', prepare: 'nav:projects' },
  { key: 'usage', label: '用量', prepare: 'nav:usage' },
  { key: 'skills', label: '技能库', prepare: 'nav:skills' },
  { key: 'connectors', label: '连接器', prepare: 'nav:connectors' },
  { key: 'ecosystem', label: '专家与专家团', prepare: 'nav:ecosystem' },
  { key: 'agents', label: '智能体选择', prepare: 'nav:agents' },
  { key: 'discovery', label: '发现', prepare: 'nav:discovery' },
  { key: 'schedule', label: '定时任务', prepare: 'nav:schedule' },
  { key: 'library', label: '资料库', prepare: 'nav:library' },
  // 设置主从各分区（由 preferences.js ModelUI 渲染；模型提供方=模型通道分区）
  { key: 's-general', label: '设置-通用', prepare: 'modelui:general' },
  { key: 's-appearance', label: '设置-外观', prepare: 'modelui:appearance' },
  { key: 's-channels', label: '模型提供方/模型通道', prepare: 'modelui:channels' },
  { key: 's-cli', label: '设置-智能体CLI', prepare: 'modelui:cli' },
  { key: 's-ecosystem', label: '设置-生态管理', prepare: 'modelui:ecosystem' },
  { key: 's-schedule', label: '设置-定时', prepare: 'modelui:schedule' },
  { key: 's-library', label: '设置-资料库', prepare: 'modelui:library' },
  { key: 's-usage', label: '设置-用量', prepare: 'modelui:usage' },
  { key: 's-updates', label: '设置-更新', prepare: 'modelui:updates' },
  { key: 's-pairing', label: '设置-配对总控', prepare: 'modelui:pairing' },
  { key: 's-sync', label: '设置-数据同步', prepare: 'modelui:sync' },
  { key: 'close-dialog', label: '关闭确认弹窗', prepare: 'close-dialog' },
  { key: 'model-picker', label: '模型选择器', prepare: 'model-picker' },
  { key: 'model-picker-magpie', label: '模型选择器-Magpie', prepare: 'model-picker-magpie' },
];

function parseArgs() {
  const a = { only: null, device: 'desktop', out: path.join(ROOT, '04-test/第7项-截图'), assertDom: false, assertAgents: false, assertRegress: false, assertClose: false, assertPicker: false };
  const argv = process.argv.slice(2);
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--assert-dom') { a.assertDom = true; continue; }
    if (arg === '--assert-agents') { a.assertAgents = true; continue; }
    if (arg === '--assert-regress') { a.assertRegress = true; continue; }
    if (arg === '--assert-close') { a.assertClose = true; continue; }
    if (arg === '--assert-picker') { a.assertPicker = true; continue; }
    let key, val;
    const m = arg.match(/^--([a-z]+)=(.*)$/);
    if (m) { key = m[1]; val = m[2]; }
    else {
      const m2 = arg.match(/^--([a-z]+)$/);
      if (m2 && i + 1 < argv.length && !argv[i + 1].startsWith('--')) { key = m2[1]; val = argv[++i]; }
      else { continue; }
    }
    if (key === 'only') a.only = val.split(',').map(s => s.trim()).filter(Boolean);
    else if (key === 'device') a.device = val;
    else if (key === 'out') a.out = path.resolve(ROOT, val);
  }
  return a;
}

function edgePath() {
  if (process.env.EDGE_PATH && fs.existsSync(process.env.EDGE_PATH)) return process.env.EDGE_PATH;
  const cands = [
    'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    'C:/Program Files/Microsoft/Edge/Application/msedge.exe',
    'C:/Program Files/Google/Chrome/Application/chrome.exe',
    'C:/Program Files (x86)/Google/Chrome/Application/chrome.exe',
  ];
  for (const c of cands) if (fs.existsSync(c)) return c;
  throw new Error('未找到 Edge/Chrome，可用 EDGE_PATH 指定');
}

function fileUrl(p) {
  return 'file:///' + p.replace(/\\/g, '/').replace(/ /g, '%20');
}

// —— 注入到页面、在任何脚本之前运行的 mock 后端（仅演示数据，不改行为）——
function injectedMock() {
  const now = 1734500000000;
  const expert = (id, name, description, emoji, dept, deptName, tags) => ({
    id, name, description, emoji, department: dept, department_name: deptName, tags,
    version: '1.0.0', builtin: true, source_package: null, last_used_at_ms: null,
  });
  const APP = {
    version: '1.0.2',
    project_path: 'C:/Users/ChenYang/WorkBuddy/2026-12-16-09-50-14/yanban',
    channels: [
      { id: 'xingchi', name: '星驰 API（直连）', base_url: 'https://api.xingchiapi.com/v1', default_model: 'gpt-6.3-astra', wire_api: 'responses', reasoning_effort: 'max' },
      { id: 'magpie', name: 'Magpie 网关', base_url: 'http://127.0.0.1:3425/v1', default_model: '', wire_api: 'chat', reasoning_effort: null },
    ],
    experts: [
      expert('general', '通用助理', '日常任务与问答', '🧭', 'builtin', '研伴内置', ['通用']),
      expert('coder', '开发工程师', '代码开发、审查与验收', '💻', 'builtin', '研伴内置', ['开发']),
      expert('researcher', '文献调研', '资料检索与证据整理', '🔎', 'builtin', '研伴内置', ['调研']),
      expert('writer', '写作编辑', '结构、表达与文稿修订', '✍️', 'builtin', '研伴内置', ['写作']),
      expert('data-analyst', '数据分析师', '指标、计算与分析方法', '📊', 'builtin', '研伴内置', ['数据']),
      expert('product', '产品经理', '需求、优先级与验收条件', '📦', 'builtin', '研伴内置', ['产品']),
    ],
    teams: [
      { id: 'team-1', name: '产品评审团', description: '产品 + 开发 + 测试三方评审', builtin: true,
        leader: { expert_id: 'product', channel_id: 'xingchi', model: 'gpt-6.3-astra', reasoning_effort: 'max' },
        members: [{ expert_id: 'coder', channel_id: 'xingchi', model: 'gpt-6.3-astra', reasoning_effort: 'max' }] },
    ],
    skills: [
      { id: 'code-review', name: '代码审查', description: '审查代码风险与兼容性' },
      { id: 'deep-research', name: '深度调研', description: '多源检索与证据整理' },
    ],
    connectors: [
      { id: 'github', name: 'GitHub', kind: 'mcp-http', status: '受限' },
      { id: 'filesystem', name: '本地文件', kind: 'mcp-local', status: '未配置' },
    ],
    xingchi_configured: true,
    default_xingchi_model: 'gpt-6.3-astra',
    ecosystem: {
      schema_version: 1,
      selection: { expert_id: 'general', skill_ids: [], connector_ids: [] },
      connectors: [{ connector_id: 'github', status: 'unconfigured', last_error: null }, { connector_id: 'filesystem', status: 'unconfigured', last_error: null }],
      schedules: [], library: [], custom_experts: [], expert_last_used_at_ms: {}, installed_skills: [],
      skill_policy: { disabled_global: [], disabled_agents: {}, selected_agents: {} },
    },
    magpie: { schema_version: 1, status: 'unconfigured', status_label: '未配置', configured: false, name: '', base_url: '', models: [], loopback: true, api_key_env: null, api_key_env_set: false, last_probe: null },
    muse: { enabled: true, listening: false, loopback_only: true, port: 4271, protocol: 'wss', connected: false, last_auth_at_ms: null, token_configured: false, token_path: '', pairing: 'idle' },
  };
  const task = (id, title, state, stateLabel, mins) => ({
    project_id: 'default', group_id: null, unread: id === 2, created_at_ms: now - mins * 60000, updated_at_ms: now - mins * 30000,
    reasoning_effort: 'max', pending_effort: null, id, title, state, state_label: stateLabel,
    channel_id: 'xingchi', model: 'gpt-6.3-astra', pending_channel_id: null, pending_model: null,
    parent_task_id: null, depth: 0, pinned: id === 1, archived: false, verdict: null, acceptance_for: null, team_run: null,
  });
  const SESSION = {
    generation: { attempt: 0, status: 'idle', text: '', reasoning: '', message_index: null, sequence: 0 },
    failure: null,
    context_usage: { estimated_tokens: 1840, source: 'estimate', capacity: null, compressed_messages: 0, recommend_compression: false },
    recent: {
      state: {
        schema_version: 1, revision: 1, next_location_id: 1,
        preferences: { sort: 'recent', filter: 'all', grouping: 'none', project_id: null, utc_offset_minutes: 480 },
        projects: [{ id: 'default', name: 'yanban-1.0' }], groups: [],
      },
      sections: [{ id: 'recent', label: '最近对话', task_ids: [1, 2, 3] }],
      archived_count: 0,
    },
    reasoning_effort: 'max', pending_effort: null, current_task_id: 1, title: '为 Rust CSV 解析设计边界处理',
    tasks: [
      task(1, '为 Rust CSV 解析设计边界处理', 'done', '已完成', 30),
      task(2, '梳理本周任务并排出优先级', 'running', '运行中', 12),
      task(3, '把技术说明改成帮助文档', 'paused', '已暂停', 90),
    ],
    messages: [
      { reasoning: '', role: 'user', text: '为一个 Rust 命令行工具设计带边界处理的 CSV 解析函数。', attachments: [], input_text: '为一个 Rust 命令行工具设计带边界处理的 CSV 解析函数。', created_at_ms: now - 30 * 60000, index: 0 },
      { reasoning: '先识别输入输出与边界条件。', role: 'assistant', text: '按需求、实现、验证三部分给出。\n\n## 需求\n- 处理空字段、引号转义与 CRLF。\n- 错误时返回可读错误而非 panic。\n\n## 实现（要点）\n```rust\npub fn parse_csv(input: &str) -> Result<Vec<Vec<String>>, String> {\n    // 逐行状态机，跟踪引号内/外\n    todo!()\n}\n```\n\n## 验证\n- 覆盖空行、尾随逗号、未闭合引号。', attachments: [], input_text: '', created_at_ms: now - 29 * 60000, index: 1 },
    ],
    status: 'idle', state: 'idle', running: false,
    counts: { running: 1, queued: 0, paused: 1, done: 1, failed: 0 },
    max_concurrent: 3, max_depth: 2, expert_id: 'general', skill_ids: [], connector_ids: [], library_item_ids: [],
    channel_id: 'xingchi', model: 'gpt-6.3-astra', pending_channel_id: null, pending_model: null,
    parent_task_id: null, depth: 0, verdict: null, acceptance_for: null, team_run: null,
  };
  // —— 真实 Snapshot 形状（crates/yanban-core/src/model_registry.rs 的 Snapshot/Channel/Model）——
  // 字段与 Rust 序列化一致：id/name/provider/kind/icon/enabled/executable/path_source/version/status/detail/guidance/catalogue_source/models/checked_at_ms
  const MOCK_EFFORT_LABEL = { none: '无', minimal: '最小', low: '低', medium: '中等', high: '高', xhigh: '极高', max: '最大', ultra: '极限', persistent: '持续' };
  const mockBrand = (...parts) => {
    const raw = parts.filter(Boolean).join(' ').toLowerCase();
    const rules = [['gpt|openai|chatgpt', 'openai'], ['claude|anthropic', 'claude'], ['gemini|google', 'gemini'], ['deepseek', 'deepseek'], ['qwen|tongyi', 'qwen'], ['kimi|moonshot', 'kimi'], ['glm|zhipu', 'zhipu'], ['doubao|seed', 'doubao'], ['hunyuan', 'hunyuan'], ['ernie|baidu', 'baidu'], ['grok', 'grok'], ['mistral', 'mistral'], ['llama', 'meta'], ['minimax', 'minimax'], ['stepfun', 'stepfun'], ['sensenova', 'sensenova'], ['baichuan', 'baichuan'], ['internlm', 'internlm'], ['cohere', 'cohere'], ['nova', 'nova'], ['ollama', 'ollama'], ['openrouter', 'openrouter'], ['workbuddy', 'workbuddy'], ['codebuddy', 'codebuddy'], ['antigravity|agy-tui', 'antigravity'], ['codearts', 'huawei'], ['opencode', 'opencode'], ['tencent', 'tencent'], ['volcengine', 'volcengine'], ['alibaba|bailian|baillian', 'alibaba'], ['nvidia', 'nvidia'], ['perplexity', 'perplexity'], ['groq', 'groq'], ['gemma', 'gemma']];
    for (const [needle, slug] of rules) if (new RegExp(needle).test(raw)) return slug;
    return 'default';
  };
  const CHANNEL_BRAND = { 'codex-cli': 'codex', 'antigravity-agy': 'antigravity', 'claude-code': 'claudecode', 'workbuddy': 'workbuddy', magpie: 'magpie', xingchi: 'openai', ollama: 'ollama', deepseek: 'deepseek' };
  const M = (id, name, efforts, source) => ({ id, name: name || id, efforts: (efforts || []).map(v => (typeof v === 'string' ? { value: v, description: '', label: MOCK_EFFORT_LABEL[v] || '' } : v)), default_effort: null, effort_source: source || '目录提供', brand: mockBrand(id, name), brand_mono: ['openai', 'ollama', 'magpie'].includes(mockBrand(id, name)) });
  const CH = (o) => Object.assign({
    id: '', name: '', provider: '', kind: 'chat', icon: 'cloud', enabled: true, executable: null,
    path_source: '网络服务，无本地可执行文件要求', version: null, status: 'unconfigured',
    detail: '尚未探测', guidance: '在设置中探测并配置此通道', catalogue_source: '', models: [], checked_at_ms: now,
    brand: CHANNEL_BRAND[o && o.id] || mockBrand(o && o.id, o && o.provider, o && o.name),
    brand_mono: ['openai', 'ollama', 'magpie'].includes(CHANNEL_BRAND[o && o.id] || mockBrand(o && o.id, o && o.provider, o && o.name)),
  }, o);
  const REGISTRY = {
    schema_version: 1, checked_at_ms: now, channels: [
      // 4 个 CLI 提供方（kind=cli），覆盖 available / not_installed / not_logged_in / unsupported
      CH({ id: 'codex-cli', name: 'ChatGPT · Codex CLI', provider: 'OpenAI', kind: 'cli', icon: 'codex', enabled: true, path_source: '自动发现', version: '0.171.0', status: 'available', detail: '已检测到 codex 可执行文件', guidance: '', catalogue_source: '在线目录', models: [M('gpt-6.3-astra', 'GPT-6.3 Astra', ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'], 'codex app-server'), M('gpt-6.2-sol', 'GPT-6.2 Sol', ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'], 'codex app-server')] }),
      CH({ id: 'antigravity-agy', name: 'Antigravity · agy', provider: 'Google', kind: 'cli', icon: 'orbit', enabled: true, version: null, status: 'not_installed', detail: '未检测到 agy 可执行文件', guidance: '安装 Antigravity CLI 后重新探测', models: [] }),
      CH({ id: 'claude-code', name: 'Claude Code', provider: 'Anthropic', kind: 'cli', icon: 'spark', enabled: true, version: '1.0.60', status: 'not_logged_in', detail: '已安装 claude，但尚未登录', guidance: '运行 claude login 后重新探测', models: [] }),
      CH({ id: 'workbuddy', name: 'WorkBuddy', provider: '腾讯', kind: 'cli', icon: 'grid', enabled: false, version: null, status: 'unsupported', detail: '当前平台缺少接入接缝', guidance: '平台限制，暂不可用', models: [] }),
      // 模型通道（kind≠cli），覆盖 available / unconfigured / unavailable / error
      CH({ id: 'xingchi', name: '星驰直连', provider: '星驰', kind: 'responses', icon: 'star', enabled: true, status: 'available', detail: '星驰直连通道', guidance: '', catalogue_source: '在线目录', models: [M('gpt-6.3-astra', 'GPT-6.3 Astra', ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'], '星驰目录'), M('gpt-6.2-sol', 'GPT-6.2 Sol', ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'], '星驰目录')] }),
      CH({ id: 'magpie', name: 'Magpie', provider: 'Magpie', kind: 'chat', icon: 'gateway', enabled: true, status: 'unconfigured', detail: '尚未配置网关', guidance: '导入 Magpie 配置后可用', models: [] }),
      CH({ id: 'ollama', name: 'Ollama', provider: '本地服务', kind: 'ollama', icon: 'local', enabled: true, status: 'unavailable', detail: '本机未检测到 Ollama 服务', guidance: '启动 ollama serve 后重新探测', models: [] }),
      CH({ id: 'deepseek', name: 'DeepSeek', provider: 'DeepSeek', kind: 'chat', icon: 'cloud', enabled: true, status: 'error', detail: '上次探测请求失败', guidance: '检查网络后重新探测', models: [] }),
    ],
  };
  const USAGE = { schema_version: 1, windows: [], channels: [], note: '演示数据' };
  // preferences 与 REGISTRY 保持一致：默认走 xingchi；channels.enabled 与快照对齐
  const PREFS = {
    appearance: 'light', telemetry: false, close_behavior: 'ask',
    default_channel: 'xingchi', default_model: 'gpt-6.3-astra', default_effort: 'persistent',
    channels: {
      'codex-cli': { enabled: true, executable: '', endpoint: '', key_env: '' },
      'antigravity-agy': { enabled: true, executable: '', endpoint: '', key_env: '' },
      'claude-code': { enabled: true, executable: '', endpoint: '', key_env: '' },
      'workbuddy': { enabled: false, executable: '', endpoint: '', key_env: '' },
      xingchi: { enabled: true, executable: '', endpoint: '', key_env: '' },
      magpie: { enabled: true, executable: '', endpoint: '', key_env: '' },
      ollama: { enabled: true, executable: '', endpoint: '', key_env: '' },
      deepseek: { enabled: true, executable: '', endpoint: '', key_env: '' },
    },
  };
  // 真实 pairing_status 形状（未配对）
  const PAIRING = { schema_version: 1, local_port: 3473, local_ready: true, last_seen_ms: 0, default_relay: '', pending: null, bound: null, relay: null };
  const UPDATE = { available: false, current: '1.0.2', latest: '1.0.2', notes: '', status: '已是最新' };
  const SKILLVIEW = {
    skills: APP.skills.map(s => ({ id: s.id, name: s.name, description: s.description, category: '开发', trigger: '按需', instructions: '（演示）', scripts: [], resources: [] })),
    installed: [], policy: { disabled_global: [], disabled_agents: {}, selected_agents: {} },
    agents: [{ scope: 'expert:coder', name: '专家 · 开发工程师', skill_ids: ['code-review'] }],
    selection: { expert_id: 'general', skill_ids: [], connector_ids: [] },
    library_path: 'C:/data/skill-library-v1', injection: '',
  };
  const CONNVIEW = {
    schema_version: 1, project_id: 'default', task_id: '1',
    policy: { global: {}, projects: {}, tasks: {} }, traces: [], approvals: [],
    cards: [
      { id: 'github', name: 'GitHub', category: '开发', description: '仓库、Issue、PR 只读查询', official_url: 'https://docs.github.com/en/rest', guide: '无凭据时受限', api_status: '官方 REST', available: true, readiness: 'ready', status: 'blocked', message: '受限：GitHub 未配置只读凭据', config: null, tools: [], last_used_at_ms: null },
      { id: 'filesystem', name: '本地文件', category: '本地', description: '工作文件夹内列目录、读文件', official_url: '', guide: '选择工作文件夹', api_status: '内置 Rust MCP', available: true, readiness: 'ready', status: 'unconfigured', message: '未配置：连接并配置后才可使用', config: null, tools: [], last_used_at_ms: null },
    ],
  };
  const LIBITEMS = [
    { item_id: 'lib-1', name: '需求说明.md', category: '文档', path: 'docs/需求说明.md', project_id: 'default', bytes: 2048 },
    { item_id: 'lib-2', name: 'api.rs', category: '代码', path: 'src/api.rs', project_id: 'default', bytes: 5120 },
  ];
  const SCHED = [{ id: 's1', prompt: '每周一整理上周进展', run_at_ms: now + 3600000, timezone: 'Asia/Shanghai', enabled: true, selection: { expert_id: 'general', skill_ids: [], connector_ids: [] }, library_item_ids: [] }];
  const QEXPERTS = {
    total: APP.experts.length, matched: APP.experts.length, offset: 0,
    matched_ids: APP.experts.map(e => e.id),
    items: APP.experts,
  };
  const route = (cmd, payload) => {
    switch (cmd) {
      case 'app_state': return APP;
      case 'session_state': return SESSION;
      case 'recent_action': return SESSION;
      case 'select_task': return SESSION;
      case 'new_task': return SESSION;
      case 'model_registry': return REGISTRY;
      case 'discover_models': return REGISTRY;
      case 'brand_icons': return window.__YANBAN_BRAND_ICONS || {};
      case 'brand_icon': return (window.__YANBAN_BRAND_ICONS || {})[payload && payload.slug] || (window.__YANBAN_BRAND_ICONS || {}).default || '';
      case 'usage_snapshot': return USAGE;
      case 'refresh_usage': return USAGE;
      case 'preferences': return PREFS;
      case 'save_preferences': return PREFS;
      case 'pairing_status': return PAIRING;
      case 'update_status': return UPDATE;
      case 'muse_status': return APP.muse;
      case 'muse_pairing_token': return 'demo-pairing-token';
      case 'query_experts': return QEXPERTS;
      case 'skill_library': return SKILLVIEW;
      case 'connector_directory': return CONNVIEW;
      case 'list_library': return LIBITEMS;
      case 'search_library_hits': return [];
      case 'list_scheduled_tasks': return SCHED;
      case 'restore_credentials': return null;
      default: return null;
    }
  };
  const invoke = (cmd, payload) => {
    (window.__TAURI_CALLS__ = window.__TAURI_CALLS__ || []).push({ cmd, payload });
    if (cmd === 'set_close_behavior' && payload && payload.behavior) PREFS.close_behavior = payload.behavior;
    if (cmd === 'save_preferences' && payload && payload.value) Object.assign(PREFS, payload.value);
    return Promise.resolve(route(cmd, payload));
  };
  const listeners = {};
  const listen = (event, handler) => {
    (listeners[event] = listeners[event] || []).push(handler);
    return Promise.resolve(() => {});
  };
  window.__TAURI_EMIT__ = (event, payload) => {
    for (const handler of listeners[event] || []) handler({ payload });
  };
  window.__MOCK_PREFS__ = PREFS;
  window.__TAURI__ = {
    core: { invoke, convertFileSrc: (x) => x },
    event: { listen, once: listen, emit: () => Promise.resolve(), unlisten: () => {} },
    window: {}, path: {}, fs: {}, dialog: {}, shell: {}, os: {},
  };
  window.__TAURI_INTERNALS__ = window.__TAURI_INTERNALS__ || {};
}

function prepareExpr(prepare) {
  if (prepare === 'none') return '(() => { try { window.setView && window.setView(null); } catch(e){} window.scrollTo(0,0); return true; })()';
  if (prepare === 'close-dialog') return `(() => { const d=document.getElementById('close-dialog'); if(d) d.classList.remove('hidden'); const b=document.getElementById('close-dialog-tray'); if(b) b.focus(); return true; })()`;
  if (prepare === 'model-picker') return `(async () => { const b=document.getElementById('picker-trigger'); if(b) b.click(); await new Promise(r=>setTimeout(r,900)); return true; })()`;
  if (prepare === 'model-picker-magpie') return `(async () => {
    const registry = window.ModelUI.registry();
    const L={none:'无',minimal:'最小',low:'低',medium:'中等',high:'高',xhigh:'极高',max:'最大',ultra:'极限',persistent:'持续'};
    const E=v=>({value:v,description:'',label:L[v]||''});
    const rows = [
      { id:'magpie:codearts', name:'Magpie · CodeArts', provider:'codearts', kind:'chat', icon:'gateway', enabled:true, path_source:'', version:null, status:'available', detail:'真实目录 1 个模型', guidance:'', catalogue_source:'Magpie /v1/models', checked_at_ms:Date.now(), brand:'huawei', brand_mono:false, models:[
        { id:'codearts/deepseek-v4.1-flash-1017', name:'DeepSeek V4.1 Flash 1017', efforts:['none','low','medium','high','xhigh','max'].map(E), default_effort:null, effort_source:'Magpie supported_reasoning_levels', brand:'deepseek', brand_mono:false }
      ]},
      { id:'magpie:agy-tui', name:'Magpie · Antigravity', provider:'agy-tui', kind:'chat', icon:'gateway', enabled:true, path_source:'', version:null, status:'available', detail:'真实目录 4 个模型', guidance:'', catalogue_source:'Magpie /v1/models', checked_at_ms:Date.now(), brand:'antigravity', brand_mono:false, models:[
        { id:'agy-tui/gemini-4-neon', name:'Gemini 4 Neon', efforts:['low','medium','high','xhigh'].map(E), default_effort:null, effort_source:'Magpie supported_reasoning_levels', brand:'gemini', brand_mono:false },
        { id:'agy-tui/claude-opus-5-5', name:'Claude Opus 5.5', efforts:['low','medium','high'].map(E), default_effort:null, effort_source:'Magpie supported_reasoning_levels', brand:'claude', brand_mono:false }
      ]},
      { id:'magpie:doubao', name:'Magpie · 豆包', provider:'doubao', kind:'chat', icon:'gateway', enabled:true, path_source:'', version:null, status:'available', detail:'真实目录 1 个模型', guidance:'', catalogue_source:'Magpie /v1/models', checked_at_ms:Date.now(), brand:'doubao', brand_mono:false, models:[
        { id:'doubao/deepseek-v4-1-flash', name:'DeepSeek V4.1 Flash', efforts:['low','medium','high','xhigh','max'].map(E), default_effort:null, effort_source:'Magpie supported_reasoning_levels', brand:'deepseek', brand_mono:false }
      ]}
    ];
    registry.channels.push(...rows);
    document.getElementById('picker-popup').classList.remove('hidden');
    window.ModelUI.focusProvider('magpie:agy-tui');
    document.querySelector('.picker-model-row')?.click();
    await new Promise(r=>setTimeout(r,300));
    return true;
  })()`;

  const [kind, name] = prepare.split(':');
  if (kind === 'dom') {
    return `(() => { const id='panel-${name}'; const ws=document.getElementById('workspace'); if(ws) ws.className='is-panel'; const pp=document.getElementById('page-panel'); if(pp) pp.classList.remove('hidden'); document.querySelectorAll('.panel-content').forEach(p=>p.classList.toggle('hidden', p.id!==id)); document.querySelectorAll('nav .nav-item').forEach(n=>{ n.classList.toggle('active', n.dataset.panel==='${name}'); }); window.scrollTo(0,0); return true; })()`;
  }
  if (kind === 'modelui') {
    // 打开 ModelUI 设置主从，并定位到指定分区。
    return `(async () => { try { if (window.ModelUI && window.ModelUI.openSettings) { await window.ModelUI.openSettings('${name}'); } } catch(e){} await new Promise(r=>setTimeout(r,600)); const nav=document.getElementById('settings-nav-${name}'); if(nav) nav.scrollIntoView({block:'nearest'}); window.scrollTo(0,0); return true; })()`;
  }
  // nav: click the nav button so the real openPanel() runs (triggers loaders/mount show)
  return `(async () => { const b=document.querySelector('nav [data-panel="${name}"]'); if(b){ b.click(); } await new Promise(r=>setTimeout(r,450)); window.scrollTo(0,0); return true; })()`;
}

// —— 极简 CDP 客户端 ——
class CDP {
  constructor(ws) {
    this.ws = ws; this.id = 0; this.pending = new Map(); this.handlers = new Map();
    ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(typeof ev.data === 'string' ? ev.data : ev.data.toString());
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject } = this.pending.get(msg.id); this.pending.delete(msg.id);
        if (msg.error) reject(new Error(JSON.stringify(msg.error))); else resolve(msg.result);
      } else if (msg.method) {
        const hs = this.handlers.get(msg.method); if (hs) hs.forEach(h => h(msg.params));
      }
    });
  }
  send(method, params = {}) {
    const id = ++this.id;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }
  on(method, fn) { if (!this.handlers.has(method)) this.handlers.set(method, []); this.handlers.get(method).push(fn); }
}

const sleep = (ms) => new Promise(r => setTimeout(r, ms));

function freePort() {
  return new Promise((resolve) => {
    const srv = net.createServer();
    srv.listen(0, '127.0.0.1', () => { const p = srv.address().port; srv.close(() => resolve(p)); });
  });
}

async function waitDevtools(port, timeoutMs = 20000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const r = await fetch(`http://127.0.0.1:${port}/json/version`);
      if (r.ok) return await r.json();
    } catch (_) {}
    await sleep(200);
  }
  throw new Error('DevTools 未就绪（端口 ' + port + '）');
}

async function firstPageWs(port) {
  const r = await fetch(`http://127.0.0.1:${port}/json/list`);
  const list = await r.json();
  const page = list.find(t => t.type === 'page') || list[0];
  if (!page) throw new Error('没有可用的页面目标');
  return page.webSocketDebuggerUrl;
}

async function run() {
  const args = parseArgs();
  fs.mkdirSync(args.out, { recursive: true });
  if (!fs.existsSync(INDEX)) throw new Error('找不到 index.html: ' + INDEX);

  const pages = args.only ? PAGES.filter(p => args.only.includes(p.key)) : PAGES;
  const devices = args.device === 'both' ? ['desktop', 'deskwin'] : args.device.split(',').map(s => s.trim()).filter(Boolean);
  if (!pages.length) throw new Error('没有匹配的页面');

  const port = await freePort();
  const userDir = fs.mkdtempSync(path.join(os.tmpdir(), 'yanban-shot-'));
  const exe = edgePath();
  const child = spawn(exe, [
    '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--disable-extensions', '--mute-audio',
    `--remote-debugging-port=${port}`, `--user-data-dir=${userDir}`,
    '--window-size=1440,900', 'about:blank',
  ], { stdio: 'ignore' });

  let ws, cdp;
  try {
    await waitDevtools(port);
    const wsUrl = await firstPageWs(port);
    ws = new WebSocket(wsUrl);
    await new Promise((res, rej) => { ws.addEventListener('open', res); ws.addEventListener('error', rej); });
    cdp = new CDP(ws);
    await cdp.send('Page.enable');
    await cdp.send('Runtime.enable');
    await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: 'window.__YANBAN_BRAND_ICONS=' + JSON.stringify(BRAND_ICON_MAP) + ';(' + injectedMock.toString() + ')();' });

    const made = [];
    for (const dev of devices) {
      const spec = DEVICES[dev];
      const url = fileUrl(spec.index === 'mobile' ? MOBILE_INDEX : INDEX);
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: spec.width, height: spec.height, deviceScaleFactor: spec.dsf, mobile: spec.mobile });
      await cdp.send('Page.navigate', { url });
      // 等待加载完成 + 稳定
      for (let i = 0; i < 60; i++) {
        const r = await cdp.send('Runtime.evaluate', { expression: 'document.readyState', returnByValue: true });
        if (r.result && r.result.value === 'complete') break;
        await sleep(100);
      }
      await sleep(1600);
      if (args.assertPicker && dev === devices[0]) {
        const evalv = async expression => {
          const r = await cdp.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
          if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails));
          return r.result ? r.result.value : undefined;
        };
        await evalv(`document.getElementById('picker-popup').classList.add('hidden'); true`);
        await evalv(`document.getElementById('picker-trigger').click(); true`);
        await sleep(1400);
        const openData = JSON.parse(await evalv(`JSON.stringify((() => {
          const popup=document.getElementById('picker-popup');
          const providers=[...document.querySelectorAll('.provider-rail-item')].map(b=>({name:(b.querySelector('.provider-rail-name')||{}).textContent||'',icon:(b.querySelector('img')||{}).src||''}));
          const rows=[...document.querySelectorAll('.picker-model-row')].map(r=>({name:(r.querySelector('.picker-model-name')||{}).textContent||'',icon:(r.querySelector('img')||{}).src||'',selected:r.classList.contains('selected')}));
          const efforts=[...document.querySelectorAll('.effort-option')].map(x=>({text:x.textContent||'',title:x.title||''}));
          return {open:!popup.classList.contains('hidden'),providers,rows,efforts,trigger:(document.getElementById('picker-label-model')||{}).textContent||'',effortLabel:(document.getElementById('picker-label-effort')||{}).textContent||''};
        })())`));
        const fails=[];
        if(!openData.open) fails.push('模型选择器未打开');
        if(openData.providers.length<2) fails.push(`提供商图标不足: ${openData.providers.length}`);
        if(openData.providers.some(p=>!/^data:image\/png;base64,/.test(p.icon))) fails.push('存在没有内置 PNG 图标的提供商');
        if(openData.rows.length<2) fails.push(`模型行不足: ${openData.rows.length}`);
        if(openData.rows.some(r=>!/^data:image\/png;base64,/.test(r.icon))) fails.push('存在没有内置 PNG 图标的模型');
        if(!openData.rows.some(r=>r.selected)) fails.push('当前模型没有选中标记');
        if(openData.efforts.length<2) fails.push(`当前模型思考等级不足: ${openData.efforts.length}`);
        const brandChecks = JSON.parse(await evalv(`JSON.stringify((() => {
          const all = window.ModelUI.registry().channels.flatMap(c => (c.models || []).map(m => ({ id: m.id, brand: m.brand })));
          const model = id => (all.find(x => x.id === id) || {}).brand;
          const channel = id => (window.ModelUI.registry().channels.find(c => c.id === id) || {}).brand;
          const icons = window.ModelUI.brandIcons();
          return { gpt: model('gpt-6.3-astra'), xingchi: channel('xingchi'), workbuddy: channel('workbuddy'), iconCount: Object.keys(icons).length, openaiIcon: /^data:image\\/png;base64,/.test(icons.openai || '') };
        })())`));
        if(brandChecks.gpt!=='openai') fails.push(`GPT 品牌映射错误: ${brandChecks.gpt}`);
        if(brandChecks.xingchi!=='openai') fails.push(`星驰品牌映射错误: ${brandChecks.xingchi}`);
        if(brandChecks.workbuddy!=='workbuddy') fails.push(`WorkBuddy 品牌映射错误: ${brandChecks.workbuddy}`);
        if(brandChecks.workbuddy!=='workbuddy') fails.push(`WorkBuddy 品牌映射错误: ${brandChecks.workbuddy}`);
        if(brandChecks.iconCount<30) fails.push(`内置图标数量不足: ${brandChecks.iconCount}`);
        if(!brandChecks.openaiIcon) fails.push('OpenAI 品牌图标不是内置数据 URI');
        // 点击列表中的第二个模型，检查其思考等级数量与保存结果。
        await evalv(`document.querySelectorAll('.picker-model-row')[1]?.click(); true`);
        await sleep(300);
        const second = JSON.parse(await evalv(`JSON.stringify({model:(document.querySelectorAll('.picker-model-row')[1]?.querySelector('.picker-model-name')||{}).textContent||'',levels:document.querySelectorAll('.effort-option').length})`));
        if(!second.model) fails.push('第二个模型未渲染');
        if(second.levels<2) fails.push(`第二个模型思考等级不足: ${second.levels}`);
        await evalv(`document.querySelectorAll('.effort-option')[0]?.click(); true`);
        await sleep(500);
        const saved = JSON.parse(await evalv(`JSON.stringify({channel:window.__MOCK_PREFS__.default_channel,model:window.__MOCK_PREFS__.default_model,effort:window.__MOCK_PREFS__.default_effort,label:(document.getElementById('picker-label-model')||{}).textContent||'',effortLabel:(document.getElementById('picker-label-effort')||{}).textContent||''})`));
        if(saved.model!=='gpt-6.2-sol') fails.push(`选择第二个模型未保存: ${saved.model}`);
        if(!saved.effort) fails.push('思考等级未保存');
        if(saved.label!=='GPT-6.2 Sol') fails.push(`入口模型名未同步: ${saved.label}`);
        if(!saved.effortLabel) fails.push('入口思考等级未同步');
        // 搜索过滤
        await evalv(`document.getElementById('picker-trigger').click(); true`);
        await sleep(1200);
        await evalv(`(() => { const i=document.getElementById('picker-search'); i.value='Astra'; i.dispatchEvent(new Event('input',{bubbles:true})); return true; })()`);
        await sleep(250);
        const filtered = JSON.parse(await evalv(`JSON.stringify({rows:document.querySelectorAll('.picker-model-row').length,names:[...document.querySelectorAll('.picker-model-name')].map(x=>x.textContent)})`));
        if(filtered.rows!==1||!filtered.names[0].includes('Astra')) fails.push(`搜索过滤未生效: ${JSON.stringify(filtered)}`);
        await evalv(`document.getElementById('picker-popup').classList.add('hidden'); true`);
        console.log(`PICKER_ASSERT_DATA ${JSON.stringify({openData,fails})}`);
        if(fails.length){fails.forEach(f=>console.error('  X '+f));throw new Error(`模型选择器断言失败 ${fails.length} 项`);}
        console.log('PICKER 断言通过：提供商/模型图标均为本地 PNG，当前模型有选中标记，思考等级来自目录，选择后入口同步并可保存，搜索可过滤。');
      }
      if (args.assertClose && dev === devices[0]) {
        // 关闭流程：真实执行 closeflow.js，验证「每次询问 / 记住选择 / 直接关闭 / 改回询问」四条路径。
        const evalv = async expression => {
          const r = await cdp.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
          if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails));
          return r.result ? r.result.value : undefined;
        };
        const readState = async () => JSON.parse(await evalv(`JSON.stringify({
          hidden: document.getElementById('close-dialog').classList.contains('hidden'),
          remember: document.getElementById('close-dialog-remember').checked,
          prefs: window.__MOCK_PREFS__.close_behavior,
          calls: window.__TAURI_CALLS__.map(x => x.cmd)
        })`));
        const emitClose = async () => { await evalv(`window.__TAURI_CALLS__=[]; window.__TAURI_EMIT__('yanban-close-requested', {}); true`); await sleep(350); };
        const fails = [];
        const closeOptions = await evalv(`Array.from(document.querySelectorAll('#preference-close option')).map(o => o.value).join(',')`);
        if (closeOptions !== 'ask,tray,close') fails.push(`设置页关闭行为选项不符: ${closeOptions}`);
        const closeSelected = await evalv(`document.getElementById('preference-close').value`);
        if (closeSelected !== 'ask') fails.push(`设置页关闭行为默认值应为 ask，实际 ${closeSelected}`);
        // 设置页修改后立即保存（真实执行 preferences.js 的 change()）。
        await evalv(`(() => { const s=document.getElementById('preference-close'); s.value='tray'; s.dispatchEvent(new Event('change')); return true; })()`);
        await sleep(500);
        const savedClose = await evalv(`window.__MOCK_PREFS__.close_behavior`);
        if (savedClose !== 'tray') fails.push(`设置页修改未保存 tray（实际 ${savedClose}）`);
        await evalv(`(() => { const s=document.getElementById('preference-close'); s.value='ask'; s.dispatchEvent(new Event('change')); return true; })()`);
        await sleep(400);
        await evalv(`window.__MOCK_PREFS__.close_behavior='ask'; document.getElementById('close-dialog').classList.add('hidden'); true`);
        await emitClose();
        let st = await readState();
        if (st.hidden) fails.push('ask 路径：关闭事件未弹出确认框');
        if (!st.hidden && st.remember) fails.push('ask 路径：勾选框未默认清空');
        // 勾选「以后都按此选择」→ 最小化到托盘
        await evalv(`document.getElementById('close-dialog-remember').checked=true; document.getElementById('close-dialog-tray').click(); true`);
        await sleep(400);
        st = await readState();
        if (!st.hidden) fails.push('托盘路径：点击后弹窗未隐藏');
        if (st.prefs !== 'tray') fails.push(`托盘路径：未持久化 tray（实际 ${st.prefs}）`);
        if (!st.calls.includes('hide_main_window')) fails.push('托盘路径：未调用 hide_main_window');
        // 已保存 tray：下次关闭直接隐藏，不再弹窗
        await emitClose();
        st = await readState();
        if (!st.hidden) fails.push('tray 记忆路径：再次关闭不应弹窗');
        if (!st.calls.includes('hide_main_window')) fails.push('tray 记忆路径：未调用 hide_main_window');
        // 设置改为 close：直接退出
        await evalv(`window.__MOCK_PREFS__.close_behavior='close'; true`);
        await emitClose();
        st = await readState();
        if (!st.hidden) fails.push('close 记忆路径：不应弹窗');
        if (!st.calls.includes('quit_app')) fails.push('close 记忆路径：未调用 quit_app');
        // 改回 ask：重新弹窗
        await evalv(`window.__MOCK_PREFS__.close_behavior='ask'; true`);
        await emitClose();
        st = await readState();
        if (st.hidden) fails.push('改回 ask：关闭事件未重新弹窗');
        // 清理测试弹窗，避免污染后续截图
        await evalv(`document.getElementById('close-dialog').classList.add('hidden'); document.getElementById('app').inert=false; document.getElementById('close-dialog-remember').checked=false; window.__TAURI_CALLS__=[]; true`);
        console.log(`CLOSE_ASSERT_DATA ${JSON.stringify({ fails })}`);
        if (fails.length) { fails.forEach(f => console.error('  X ' + f)); throw new Error(`关闭流程断言失败 ${fails.length} 项`); }
        console.log('CLOSE 断言通过：ask 弹窗、勾选后持久化 tray、tray 记忆直接隐藏、close 记忆直接退出、改回 ask 重新弹窗。');
      }
      if (args.assertRegress && dev === devices[0]) {
        // G1/G4 回归：三面板(nav + panel)存在；首页问候语保留；生态页三个 Hub 卡片仍渲染。
        await cdp.send('Runtime.evaluate', { expression: `(() => { try { window.openPanel && window.openPanel('ecosystem'); } catch(e){} return true; })()`, returnByValue: true });
        await sleep(700);
        const reg = await cdp.send('Runtime.evaluate', { expression: `(() => {
          const ids = ['panel-ecosystem','panel-skills','panel-connectors','nav-eco','nav-skills','nav-connectors'];
          const present = {}; ids.forEach(id => present[id] = !!document.getElementById(id));
          const h1 = document.querySelector('.home-intro h1');
          const count = sel => document.querySelectorAll(sel).length;
          return JSON.stringify({ present, homeH1: h1 ? h1.textContent.trim() : null,
            experts: count('#experts > *'), skills: count('#skills > *'), connectors: count('#connectors > *') });
        })()`, returnByValue: true });
        const g = JSON.parse(reg.result.value);
        console.log('REGRESS_DATA ' + JSON.stringify(g));
        const gfails = [];
        for (const id of ['panel-ecosystem', 'panel-skills', 'panel-connectors', 'nav-eco', 'nav-skills', 'nav-connectors']) if (!g.present[id]) gfails.push('缺少 ' + id);
        if (g.homeH1 !== '今天，想一起完成什么？') gfails.push(`G4 首页问候语不符: ${g.homeH1}`);
        if (g.experts < 1) gfails.push(`G1 专家卡片未渲染(experts=${g.experts})`);
        if (g.skills < 1) gfails.push(`G1 技能卡片未渲染(skills=${g.skills})`);
        if (g.connectors < 1) gfails.push(`G1 连接器卡片未渲染(connectors=${g.connectors})`);
        console.log(`G1/G4 回归: 面板&导航存在=${!gfails.some(f=>/缺少/.test(f))} 首页h1="${g.homeH1}" 专家=${g.experts} 技能=${g.skills} 连接器=${g.connectors}`);
        if (gfails.length) { gfails.forEach(f => console.error('  X ' + f)); throw new Error(`G1/G4 回归断言失败 ${gfails.length} 项`); }
        console.log('G1/G4 回归断言通过：专家/技能/连接器三面板与导航均在、三 Hub 卡片已渲染、首页问候语保留。');
      }
      if (args.assertDom && dev === devices[0]) {
        // D1 回归断言：专家面板内必须恰有 1 个 .cloud-catalog，且 id 唯一（无重复挂载）。
        const chk = await cdp.send('Runtime.evaluate', {
          expression: `JSON.stringify({ eco: document.querySelectorAll('#panel-ecosystem .cloud-catalog').length, idCount: document.querySelectorAll('#cloud-catalog-experts').length })`,
          returnByValue: true,
        });
        const val = JSON.parse(chk.result.value);
        console.log(`DOM 断言: #panel-ecosystem .cloud-catalog=${val.eco}  #cloud-catalog-experts=${val.idCount}`);
        if (val.eco !== 1 || val.idCount !== 1) {
          throw new Error(`D1 断言失败：专家页云目录数量应为 1，实际 ${val.eco}（id 数 ${val.idCount}）`);
        }
        console.log('D1 断言通过：专家页云目录唯一');
      }
      if (args.assertAgents) {
        // 智能体页 DOM 状态断言（每个 device 都记录；主设备做完整行断言，窄屏/断点设备额外验 V6 文案与宽度）。
        try { await cdp.send('Runtime.evaluate', { expression: `(() => { try { window.ModelUI && window.ModelUI.closeSettings && window.ModelUI.closeSettings(); } catch(e){} return true; })()`, returnByValue: true }); } catch (_) {}
        await cdp.send('Runtime.evaluate', { expression: prepareExpr('nav:agents'), awaitPromise: true, returnByValue: true });
        await sleep(1300);
        await cdp.send('Runtime.evaluate', { expression: `(() => { if(!document.querySelector('#agents-provider-list .tp-row')){ try{ window.AgentHub && window.AgentHub.enter && window.AgentHub.enter(); }catch(e){} } return true; })()`, awaitPromise: true, returnByValue: true });
        await sleep(900);
        const expr = `(() => {
          function collect(listId, detailId){
            const rows = Array.from(document.querySelectorAll('#'+listId+' .tp-row'));
            return rows.map(r => {
              const statusEl = r.querySelector('.provider-status');
              const status = statusEl ? statusEl.getAttribute('data-status') : null;
              const label = statusEl ? statusEl.textContent.trim() : null;
              const usable = r.dataset.usable;
              const sw = r.querySelector('.tp-switch');
              const enabled = sw ? !!sw.checked : null;
              const main = r.querySelector('.tp-row-main');
              if (main) main.click();
              const detail = document.getElementById(detailId);
              const expanded = !!(detail && !detail.hidden);
              const defBtn = (detail && !detail.hidden) ? detail.querySelector('[data-act=\"default\"]') : null;
              const hasDefault = !!defBtn;
              const defaultText = defBtn ? defBtn.textContent.trim() : null;
              if (main) main.click();
              return { channel: r.dataset.channel, status, label, usable, enabled, switchDisabled: sw ? sw.disabled : null, expanded, hasDefault, defaultText };
            });
          }
          const providers = collect('agents-provider-list','agents-provider-detail');
          const channels = collect('agents-channel-list','agents-channel-detail');
          const blocks = {
            providers: !!document.getElementById('agents-providers'),
            channels: !!document.getElementById('agents-channels'),
            pairing: !!document.getElementById('agents-pairing'),
            scopeRow: !!document.querySelector('#panel-agents .tp-scope-row'),
          };
          const h1 = (sel) => { const e=document.querySelector(sel); return e?Math.round(e.getBoundingClientRect().height*10)/10:0; };
          const sb = document.getElementById('sidebar');
          const sbW = sb ? Math.round(sb.getBoundingClientRect().width) : 0;
          const accentHtml = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim();
          const navEcoAfter = getComputedStyle(document.getElementById('nav-eco'),'::after').content;
          return JSON.stringify({ providers, channels, blocks, rowH: h1('#agents-provider-list .tp-row'), rowHc: h1('#agents-channel-list .tp-row'), accentHtml, sbW, navEcoAfter });
        })()`;
        const resp = await cdp.send('Runtime.evaluate', { expression: expr, returnByValue: true });
        const data = JSON.parse(resp.result.value);
        console.log('AGENTS_ASSERT_DATA [' + dev + '] ' + JSON.stringify(data));
        console.log(`[${dev}] #sidebar=${data.sbW}px  rowH=${data.rowH}/${data.rowHc}px  accent="${data.accentHtml}"  navEco::after=${data.navEcoAfter}`);
        if (dev === devices[0]) {
          const EXPECT_STATUS = { 'codex-cli': 'available', 'antigravity-agy': 'not_installed', 'claude-code': 'not_logged_in', 'workbuddy': 'unsupported', xingchi: 'available', magpie: 'unconfigured', ollama: 'unavailable', deepseek: 'error' };
          const EXPECT_LABEL = { available: '可用', not_installed: '未安装', not_logged_in: '未登录', unsupported: '缺少接缝', unconfigured: '未配置', unavailable: '不可达', error: '异常' };
          const EXPECT_USABLE = { 'codex-cli': true, xingchi: true };
          const fails = [];
          const allRows = [...data.providers, ...data.channels];
          let statusPass = 0, defaultPass = 0;
          for (const row of allRows) {
            const expSt = EXPECT_STATUS[row.channel];
            const expLabel = row.enabled ? EXPECT_LABEL[expSt] : '已停用'; // 表 B：enabled=false 时副标题强制「已停用」
            if (row.status === expSt && row.label === expLabel) statusPass++; else fails.push(`状态不符 ${row.channel}: 期望 data-status=${expSt}/文案=${expLabel} 实际 ${row.status}/${row.label}`);
            const expUsable = !!EXPECT_USABLE[row.channel];
            if (row.hasDefault === expUsable && String(row.usable) === String(expUsable)) defaultPass++; else fails.push(`设为默认不符 ${row.channel}: 期望 usable=${expUsable} 实际 usable=${row.usable} hasDefault=${row.hasDefault}`);
          }
          if (!data.blocks.providers) fails.push('缺少「智能体提供方」块');
          if (!data.blocks.channels) fails.push('缺少「模型通道」块');
          if (!data.blocks.pairing) fails.push('缺少「配对总控」块');
          if (!data.blocks.scopeRow) fails.push('缺少作用域行');
          if (!(data.rowH >= 60 && data.rowH <= 72)) fails.push(`提供方行高异常: ${data.rowH}`);
          if (!(data.rowHc >= 60 && data.rowHc <= 72)) fails.push(`通道行高异常: ${data.rowHc}`);
          if (data.providers.length < 4) fails.push(`CLI 提供方不足 4 个: ${data.providers.length}`);
          if (String(data.accentHtml).toLowerCase() !== '#2e4a6e') fails.push(`V2 主色非 #2E4A6E: ${data.accentHtml}`);
          const rowsTotal = allRows.length;
          console.log(`AGENTS 断言: 行数=${rowsTotal}(providers ${data.providers.length}/channels ${data.channels.length}) 状态匹配 ${statusPass}/${rowsTotal} 设为默认匹配 ${defaultPass}/${rowsTotal}`);
          console.log(`AGENTS 块存在: providers=${data.blocks.providers} channels=${data.blocks.channels} pairing=${data.blocks.pairing} scopeRow=${data.blocks.scopeRow}`);
          console.log(`AGENTS 行高: provider=${data.rowH}px channel=${data.rowHc}px  V2 accent=${data.accentHtml}`);
          if (fails.length) { fails.forEach(f => console.error('  X ' + f)); throw new Error(`智能体页 DOM 断言失败 ${fails.length} 项`); }
          console.log('AGENTS 主设备断言通过：行 data-status 一一对应（enabled=false 显示「已停用」符合表 B）、不可用无「设为默认」、三段齐全、行高 64、主色 #2E4A6E。');
        }
        if (spec.width <= 760) {
          if (!/专家·技能·连接器/.test(String(data.navEcoAfter))) throw new Error(`[${dev}] V6 窄屏 #nav-eco 文案未生效: ${data.navEcoAfter}`);
          console.log(`[${dev}] V6 断言通过：窄屏(${spec.width}px)侧栏标签显示「专家·技能·连接器」(content=${data.navEcoAfter})`);
        }
        if (spec.width > 760 && spec.width <= 1100) {
          if (!(data.sbW >= 180 && data.sbW <= 192)) throw new Error(`[${dev}] V6 断点侧栏宽度非≈186px: ${data.sbW}`);
          console.log(`[${dev}] V6 断言通过：761–1100 侧栏≈186px (实测 ${data.sbW}px)`);
        }
      }
      for (const page of pages) {
        // 每个页面前先复位：关闭设置主从浮层、回到默认视图，避免上一页浮层覆盖。
        try {
          await cdp.send('Runtime.evaluate', { expression: `(() => { try { window.ModelUI && window.ModelUI.closeSettings && window.ModelUI.closeSettings(); } catch(e){} const ov=document.getElementById('settings-overlay'); if(ov) ov.classList.add('hidden'); document.body.classList.remove('settings-dialog-open'); const app=document.getElementById('app'); if(app) app.inert=false; return true; })()`, returnByValue: true });
        } catch (_) {}
        try {
          await cdp.send('Runtime.evaluate', { expression: prepareExpr(page.prepare), awaitPromise: true, returnByValue: true });
        } catch (e) { /* prepare 失败不阻塞其余页面 */ }
        await sleep(650);
        const shot = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
        const file = path.join(args.out, `${page.key}-${dev}.png`);
        fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
        made.push(file);
        console.log('saved', path.relative(ROOT, file));
      }
    }
    console.log(`\n完成 ${made.length} 张截图 -> ${path.relative(ROOT, args.out)}`);
  } finally {
    try { ws && ws.close(); } catch (_) {}
    try { child.kill(); } catch (_) {}
  }
}

run().catch(e => { console.error('截图失败：', e && e.message ? e.message : e); process.exit(1); });
