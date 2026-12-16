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
  desktop: { width: 1440, height: 900, mobile: false, dsf: 1 },
  mobile: { width: 390, height: 844, mobile: true, dsf: 2 },
};

// 页面清单（参数化）。prepare: home=不改; dom:x=直接显示静态面板; nav:x=点击导航触发真实 openPanel/加载器;
// modelui:x=打开 ModelUI 设置主从并定位到分区 x（通用/外观/模型通道/CLI/生态/定时/资料库/用量/更新/配对/数据同步）。
const PAGES = [
  { key: 'home', label: '首页/任务', prepare: 'none' },
  { key: 'projects', label: '项目', prepare: 'nav:projects' },
  { key: 'usage', label: '用量', prepare: 'nav:usage' },
  { key: 'skills', label: '技能库', prepare: 'nav:skills' },
  { key: 'connectors', label: '连接器', prepare: 'nav:connectors' },
  { key: 'ecosystem', label: '专家与专家团', prepare: 'nav:ecosystem' },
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
];

function parseArgs() {
  const a = { only: null, device: 'both', out: path.join(ROOT, '04-test/第7项-截图'), assertDom: process.argv.includes('--assert-dom') };
  for (const arg of process.argv.slice(2)) {
    const m = arg.match(/^--([a-z]+)=(.*)$/);
    if (!m) continue;
    if (m[1] === 'only') a.only = m[2].split(',').map(s => s.trim()).filter(Boolean);
    else if (m[1] === 'device') a.device = m[2];
    else if (m[1] === 'out') a.out = path.resolve(ROOT, m[2]);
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
  const REGISTRY = { channels: [
    { id: 'xingchi', name: '星驰 API（直连）', kind: 'http', status: 'available', catalogue_source: '在线目录', guidance: '星驰直连通道', models: [{ id: 'gpt-6.3-astra', name: 'gpt-6.3-astra', efforts: [{ value: 'max' }, { value: 'persistent' }] }] },
    { id: 'magpie', name: 'Magpie 网关', kind: 'http', status: 'unconfigured', catalogue_source: '本机网关', guidance: '导入配置后可用', models: [] },
  ], cli: [] };
  const USAGE = { schema_version: 1, windows: [], channels: [], note: '演示数据' };
  const PREFS = { appearance: 'light', telemetry: false };
  const PAIRING = { paired: false, status: '未配对', peers: [] };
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
  const route = (cmd) => {
    switch (cmd) {
      case 'app_state': return APP;
      case 'session_state': return SESSION;
      case 'recent_action': return SESSION;
      case 'select_task': return SESSION;
      case 'new_task': return SESSION;
      case 'model_registry': return REGISTRY;
      case 'discover_models': return REGISTRY;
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
  const invoke = (cmd) => Promise.resolve(route(cmd));
  const listen = () => Promise.resolve(() => {});
  window.__TAURI__ = {
    core: { invoke, convertFileSrc: (x) => x },
    event: { listen, once: listen, emit: () => Promise.resolve(), unlisten: () => {} },
    window: {}, path: {}, fs: {}, dialog: {}, shell: {}, os: {},
  };
  window.__TAURI_INTERNALS__ = window.__TAURI_INTERNALS__ || {};
}

function prepareExpr(prepare) {
  if (prepare === 'none') return '(() => { window.scrollTo(0,0); return true; })()';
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
  const devices = args.device === 'both' ? ['desktop', 'mobile'] : [args.device];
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
    await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: '(' + injectedMock.toString() + ')();' });

    const made = [];
    for (const dev of devices) {
      const spec = DEVICES[dev];
      const url = fileUrl(dev === 'mobile' ? MOBILE_INDEX : INDEX);
      await cdp.send('Emulation.setDeviceMetricsOverride', { width: spec.width, height: spec.height, deviceScaleFactor: spec.dsf, mobile: spec.mobile });
      await cdp.send('Page.navigate', { url });
      // 等待加载完成 + 稳定
      for (let i = 0; i < 60; i++) {
        const r = await cdp.send('Runtime.evaluate', { expression: 'document.readyState', returnByValue: true });
        if (r.result && r.result.value === 'complete') break;
        await sleep(100);
      }
      await sleep(1600);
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
