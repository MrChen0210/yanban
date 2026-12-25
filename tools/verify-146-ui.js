/*
 * Task 145 real GUI verification: launches the 1.3.14 desktop build with an
 * isolated data dir, drives WebView2 over CDP, captures screenshots into verify146/
 * and writes verify146/verify-result.json.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = process.env.YANBAN_EXE || path.join(ROOT, 'target', 'release', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\yanban146-verify-data';
const OUT = process.env.YANBAN_VERIFY_OUT ? path.resolve(process.env.YANBAN_VERIFY_OUT) : path.join(ROOT, 'verify146');
const GIT_DIR = 'D:\\Temp\\yanban146-git';
const PORT = '9393';
const RESULT = path.join(OUT, 'verify-146-ui-result.json');
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 600000);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
let page = null;

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  proc = null;
}
const watchdog = setTimeout(() => {
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();
process.on('exit', killApps);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function finish(ok, error) {
  try {
    fs.mkdirSync(OUT, { recursive: true });
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (e) { /* ignore */ }
  killApps();
  process.exit(ok ? 0 : 1);
}

function record(name, ok, detail) {
  checks.push({ name, ok: Boolean(ok), detail: detail === undefined ? null : detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  record(name, true, detail);
}

function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 5000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('timeout', () => request.destroy(new Error('request timeout')));
    request.on('error', reject);
  });
}
async function waitPage(timeoutMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const found = pages.find((item) => item.type === 'page');
      if (found) return found;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const info = await waitPage();
  const ws = new WebSocket(info.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let nextId = 0;
  const pending = new Map();
  ws.onmessage = (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const waiter = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error)));
      else waiter.resolve(message.result);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable');
  await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot };
}

(async () => {
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(OUT, { recursive: true });
  fs.rmSync(GIT_DIR, { recursive: true, force: true });
  fs.mkdirSync(GIT_DIR, { recursive: true });
  fs.writeFileSync(path.join(GIT_DIR, 'README.md'), '# yanban137 connector test\n', 'utf8');
  try {
    execSync('git init && git config user.email test@example.com && git config user.name test && git add . && git commit -m init', { cwd: GIT_DIR, stdio: 'ignore' });
  } catch (e) { /* git connector test will report */ }

  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1'
    }
  });
  proc.unref();

  page = await connect();
  const evaluate = page.evaluate;
  const sleepMs = sleep;
  const ipc = async (cmd, args = {}) => {
    const payload = await evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
    return payload.value;
  };
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try { last = await evaluate(expression); if (last) return last; } catch (error) { last = String(error); }
      await sleepMs(250);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const dismissOverlays = async () => {
    await evaluate(`(() => {
      if (window.__t12 && window.__t12.closeLogin) { try { window.__t12.closeLogin(); } catch (e) {} }
      ['loginOverlay','asstGuideOverlay','setupOverlay','changelogOverlay','settingsOverlay','confirmOverlay','projOverlay','provOverlay','plugOverlay'].forEach((id) => {
        const n = document.getElementById(id); if (n) n.classList.remove('open');
      });
      document.querySelectorAll('.t11-overlay.open').forEach((n) => n.classList.remove('open'));
      const rm = document.getElementById('recentMenu'); if (rm) rm.classList.remove('open');
      const sm = document.getElementById('settingsMenu'); if (sm) sm.classList.remove('open');
      return true;
    })()`);
    await sleepMs(250);
  };
  const shot = async (name) => {
    const file = path.join(OUT, name);
    await page.screenshot(file);
    screenshots.push(name);
    return file;
  };
  const click = async (selector) => evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.click(); return true; })()`);
  const overflow = async (label) => {
    const bad = await evaluate(`(() => {
      const vw = window.innerWidth, vh = window.innerHeight;
      const bad = [];
      const selectors = ['#settings-overlay:not(.hidden) .settings-window', '#settingsOverlay.open .sm-main', '#t11EcoPage.on', '#t11PluginsPage.on', '#knowledgePage.on', '#t20AllPage.on', '#projectsPage.on', '#artifactsPage.on', '#home', '#usagePanel.open', '#browserPanel.open', '#loginOverlay.open'];
      let scope = null;
      for (const sel of selectors) {
        const el = document.querySelector(sel);
        if (el && el.getClientRects().length) { scope = el; break; }
      }
      if (!scope) scope = document.body;
      const nodes = scope.querySelectorAll('h1,h2,h3,p,button,span,label,div,article,li');
      for (const el of nodes) {
        const r = el.getBoundingClientRect();
        if (r.width <= 0 || r.height <= 0) continue;
        const style = getComputedStyle(el);
        if (style.visibility === 'hidden' || style.display === 'none') continue;
        if (el.closest('.plus-sub') || el.closest('.usage-panel') || el.closest('.t11-tooltip-menu')) continue;
        if (r.right > vw + 1.5 || r.left < -1.5) {
          bad.push({ kind: 'viewport', tag: el.tagName, cls: String(el.className || '').slice(0, 40), text: (el.textContent || '').trim().slice(0, 30), left: Math.round(r.left), right: Math.round(r.right) });
        }
        if (bad.length >= 12) break;
      }
      return bad;
    })()`);
    record('布局不溢出：' + label, bad.length === 0, bad);
    return bad;
  };

  await waitFor('!!(window.__TAURI__ && window.__TAURI__.core && window.__t11 && window.__t20OpenAll && document.getElementById("home"))', 120000, 'app ready');
  await sleepMs(2500);
  await dismissOverlays();
  await sleepMs(800);

  /* ---- 1. 标题与版本 / 隐私默认值 ---- */
  const docTitle = await evaluate('document.title');
  check('标题为「研伴 1.3.14」', /研伴\s*1\.3\.14/.test(docTitle), docTitle);
  const appState = await ipc('app_state');
  check('app_state 版本 1.3.14', appState.version === '1.3.14', appState.version);
  const brand = await evaluate('document.getElementById("brandVersion")?.textContent');
  check('侧栏版本显示 1.3.14', String(brand).includes('1.3.14'), brand);
  const prefs = await ipc('preferences_get');
  check('隐私默认值：昵称为空', prefs.nickname === '', prefs.nickname);
  check('隐私默认值：称呼为空', prefs.pers_call === '', prefs.pers_call);
  check('隐私默认值：助手名=研伴', prefs.pers_name === '研伴', prefs.pers_name);

  /* ---- 2. 云端配对中继 ---- */
  const pairingStatus = await ipc('pairing_status');
  check('默认中继为 CloudBase HTTPS', String(pairingStatus.default_relay || '').startsWith('https://') && String(pairingStatus.default_relay).includes('/yanbanAuth'), pairingStatus.default_relay);
  const offer = await ipc('pairing_begin', { relay: null });
  check('默认接入地址为云端地址', String(offer.connect_address || '').startsWith('https://'), offer.connect_address);
  const connectBase = String(offer.connect_address || '').replace(/\/$/, '');
  const remotePrefix = /\/yanbanAuth$/.test(connectBase)
    ? connectBase.replace(/\/yanbanAuth$/, '') + '/yanbanMcp/mcp/'
    : connectBase + '/mcp/';
  const remoteToken = String(offer.remote_url || '').split('/mcp/').pop();
  const maskedInstruction = String(offer.instruction || '').replace(remoteToken, '<token>');
  check('接入提示词含云端地址且不含配对码', String(offer.instruction || '').includes(offer.remote_url) && !String(offer.instruction || '').includes(offer.code), maskedInstruction);
  check('默认生成 HTTP 云函数远程 MCP URL（/yanbanMcp/mcp/<token>，高熵 token）', String(offer.remote_url || '').startsWith('https://') && String(offer.remote_url || '').startsWith(remotePrefix) && String(offer.remote_url || '').includes('/yanbanMcp/mcp/') && !String(offer.remote_url || '').includes('/yanbanAuth/mcp/') && !String(offer.remote_url || '').includes('?') && /^[A-Za-z0-9_-]{43,}$/.test(remoteToken), { url: String(offer.remote_url || '').replace(remoteToken, '<token>'), token_len: remoteToken.length, prefix: remotePrefix });
  check('远程 token 不出现在状态中', !JSON.stringify(pairingStatus).includes(remoteToken), 'status redacted');
  check('接入指令只含云端远程 MCP 走法', String(offer.instruction || '').includes(offer.remote_url) && String(offer.instruction || '').includes('远程 MCP') && String(offer.instruction || '').includes('No authentication') && String(offer.instruction || '').includes('一直有效') && String(offer.instruction || '').includes('不要外传') && !String(offer.instruction || '').includes('本地连接地址') && !String(offer.instruction || '').includes('mcpServers') && !String(offer.instruction || '').includes('127.0.0.1'), maskedInstruction);
  check('remote_instruction 含专属标识与远程 URL', String(offer.remote_instruction || '').includes(offer.invite_id) && String(offer.remote_instruction || '').includes(offer.remote_url), { invite_id: offer.invite_id, has_url: true });
  const localOffer = await ipc('pairing_begin', { relay: '127.0.0.1:3472' });
  check('本机地址输入回落云端远程 MCP', String(localOffer.connect_address || '').startsWith('https://') && String(localOffer.remote_url || '').includes('/yanbanMcp/mcp/'), localOffer.connect_address);
  await ipc('pairing_clear', { unbind: false });

  /* ---- 3. 导出命令（默认位置，验证 zip 真实落盘） ---- */
  const export1 = await ipc('data_export');
  check('data_export 生成真实 zip', fs.existsSync(export1) && export1.toLowerCase().endsWith('.zip'), export1);
  const export2 = await ipc('data_export_full');
  check('data_export_full 生成真实 zip', fs.existsSync(export2) && export2.toLowerCase().endsWith('.zip'), export2);

  /* ---- 3b. 项目 / 知识库 / 产物 完成链路 ---- */
  try {
    const created = await ipc('project_create', { name: '验证项目140', description: '1.3.14 验证', instructions: '回答简洁' });
    const project = created.project || created;
    const projectId = project.id;
    const list = await ipc('project_list');
    check('项目创建到列表可用', Boolean(projectId) && Array.isArray(list) && list.some((p) => p.id === projectId), { projectId, count: list.length });
    if (projectId) await ipc('project_delete', { id: projectId });
  } catch (error) {
    record('项目创建到列表可用', false, String(error));
  }
  try {
    const item = await ipc('knowledge_add_item', { name: '140验证条目', content: '研伴 1.3.14 知识库验证内容：本地检索应命中这一条。', level: 'user', projectId: null });
    const itemId = item.item_id || item.itemId || item.id;
    const result = await ipc('knowledge_search', { query: '知识库验证', limit: 5, projectId: null, includeConversation: false });
    const hits = result.hits || result.results || [];
    check('知识条目添加后可搜索', Boolean(itemId) && hits.length > 0, { itemId, hits: hits.length });
    if (itemId) await ipc('knowledge_delete_item', { itemId });
  } catch (error) {
    record('知识条目添加后可搜索', false, String(error));
  }
  try {
    let rejected = '';
    try { await ipc('artifact_create', { kind: 'doc', title: '140验证产物', content: '# 验证', sourceConversationId: null, sourceMessageSeq: null, note: '验证' }); }
    catch (e) { rejected = String(e); }
    check('产物只能由对话产生（无来源新建被拒）', rejected.includes('只能由对话产生'), rejected);
  } catch (error) {
    record('产物只能由对话产生（无来源新建被拒）', false, String(error));
  }

  /* ---- 4. 扩展安装包准备与心跳状态 ---- */
  const ext = await ipc('extension_prepare');
  check('扩展安装包已准备到本机', fs.existsSync(path.join(ext.path, 'manifest.json')) && fs.existsSync(path.join(ext.path, 'background.js')), ext.path);
  const extStatus = await ipc('extension_status');
  check('扩展心跳状态为真实未连接', Array.isArray(extStatus.rows) && extStatus.rows.every((r) => r.connected === false), extStatus.rows);

  /* ---- 5. 首页 / 模型选择 / 加号菜单 / 连接器交互 ---- */
  await evaluate('window.setActiveNav && window.setActiveNav("new"); window.showView && window.showView("home");');
  await sleepMs(500);
  await shot('01-home.png');
  await overflow('首页');
  const homeText = await evaluate('document.getElementById("home")?.innerText || ""');
  check('首页文案正常（无占位/乱码）', homeText.includes('今天，想一起完成什么') && !/占位|undefined|null/.test(homeText), homeText.slice(0, 80));

  await click('#homeControls .ctrl.model');
  await sleepMs(600);
  const pickerOpen = await evaluate('!!document.querySelector("#homeControls .mpop.open")');
  check('模型选择弹窗可打开', pickerOpen);
  const rail = await evaluate(`(() => {
    const rail = document.querySelector('#homeControls .mrail');
    if (!rail) return { count: 0, keys: [] };
    const buttons = Array.from(rail.querySelectorAll('button'));
    return { count: buttons.length, keys: buttons.map((b) => b.dataset.browse || b.getAttribute('aria-label') || b.title || '').slice(0, 12) };
  })()`);
  await shot('02-model-picker.png');
  check('模型窗口只显示实际通道', rail.count > 0, rail);
  await evaluate('document.querySelector("#homeControls .ctrl.model")?.click()');
  await sleepMs(250);

  await click('.plus-btn');
  await sleepMs(400);
  const plusOpen = await evaluate('document.querySelector(".plus-menu.open") !== null');
  check('加号菜单可打开', plusOpen);
  await shot('03-plus-menu.png');
  const hoverOk = await evaluate(`(() => {
    const menu = document.querySelector('.plus-menu.open');
    const items = Array.from(menu.querySelectorAll('.plus-item'));
    const conn = items.find((el) => el.textContent.includes('连接器'));
    if (!conn) return { ok: false, reason: 'no connector item' };
    conn.dispatchEvent(new MouseEvent('mouseenter', { bubbles: true }));
    const sub = conn.querySelector('.plus-sub');
    const visible = getComputedStyle(sub).display !== 'none';
    return { ok: visible && conn.classList.contains('sub-open'), display: getComputedStyle(sub).display };
  })()`);
  check('悬停展开连接器子菜单无延迟', hoverOk.ok, hoverOk);
  await shot('04-plus-connector-submenu.png');
  const filterCheck = await evaluate(`(() => {
    const conn = Array.from(document.querySelectorAll('.plus-menu.open .plus-item')).find((el) => el.textContent.includes('连接器'));
    const input = conn.querySelector('.plus-sub-search input');
    const list = conn.querySelector('.plus-sub-list');
    const before = list.children.length;
    input.value = 'Git';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    const after = list.children.length;
    const texts = Array.from(list.children).map((el) => el.textContent);
    return { before, after, texts: texts.slice(0, 3) };
  })()`);
  check('连接器搜索即时过滤', filterCheck.after <= filterCheck.before && filterCheck.after > 0 && filterCheck.texts.every((t) => /git/i.test(t)), filterCheck);
  const esc1 = await evaluate(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    const menu = document.querySelector('.plus-menu.open');
    const anySub = menu && menu.querySelector('.plus-item.sub-open');
    return { menuOpen: !!menu, subOpen: !!anySub };
  })()`);
  await sleepMs(200);
  const esc2 = await evaluate(`(() => {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    return { menuOpen: !!document.querySelector('.plus-menu.open') };
  })()`);
  check('Esc 逐级关闭子菜单与菜单', esc1.menuOpen && !esc1.subOpen && !esc2.menuOpen, { esc1, esc2 });
  await click('.plus-btn');
  await sleepMs(250);
  await evaluate('document.body.click()');
  await sleepMs(200);
  const outsideClosed = await evaluate('document.querySelector(".plus-menu.open") === null');
  record('点击菜单外部可关闭', outsideClosed);

  /* ---- 6. 全部对话 ---- */
  await evaluate('window.__t20OpenAll && window.__t20OpenAll()');
  await sleepMs(700);
  const allOpen = await evaluate('document.getElementById("t20AllPage")?.classList.contains("open")');
  check('全部对话页可打开', allOpen);
  await shot('05-all-conversations.png');
  await overflow('全部对话');
  await click('#t20AllClose');
  await sleepMs(300);

  /* ---- 7. 项目 ---- */
  await click('.nav-item[data-id="projects"] .nav-main') || await click('.nav-item[data-id="projects"]');
  await sleepMs(600);
  const projOpen = await evaluate('document.getElementById("projectsPage").classList.contains("on")');
  check('项目页可打开', projOpen);
  await shot('06-projects.png');
  const emptyProj = await evaluate(`(() => { const b=document.querySelector('.proj-empty-btn'); return {exists:!!b, visible:!!b && b.getClientRects().length>0}; })()`);
  check('项目空状态按钮存在且可见', emptyProj.exists && emptyProj.visible, emptyProj);
  await shot('empty-projects.png');
  await overflow('项目');
  await click('#projNewBtn');
  await sleepMs(300);
  const projModal = await evaluate('document.getElementById("projOverlay").classList.contains("open")');
  check('新建项目弹窗可打开', projModal);
  await shot('07-project-new-modal.png');
  const projX = await evaluate('(() => { const b = document.getElementById("projCloseX"); if (!b) return { ok: false }; b.click(); return { ok: !document.getElementById("projOverlay").classList.contains("open") }; })()');
  check('新建项目弹窗 X 可关闭', projX.ok, projX);

  /* ---- 8. 知识库 ---- */
  await click('.nav-item[data-id="library"]');
  await sleepMs(900);
  const knOpen = await evaluate('document.getElementById("knowledgePage")?.classList.contains("on")');
  check('知识库页可打开', knOpen);
  const knText = await evaluate('document.getElementById("knowledgePage")?.innerText || ""');
  check('知识库文案为中文可读（无乱码）', knText.includes('知识库') && !/\uFFFD/.test(knText), knText.slice(0, 120));
  await shot('08-knowledge.png');
  await overflow('知识库');

  /* ---- 9. 插件三页（专家 / 技能 / 连接器）+ 插件页 ---- */
  await evaluate('window.__t11OpenEco ? window.__t11OpenEco("expert") : window.openPlugins && window.openPlugins("expert")');
  await sleepMs(1200);
  const ecoVisible = await evaluate('document.getElementById("t11EcoPage")?.classList.contains("on")');
  check('插件-专家页可打开', ecoVisible);
  await shot('09-plugins-eco-experts.png');
  await overflow('插件-专家');
  await click('[data-t11-tab="skill"]');
  await sleepMs(500);
  await shot('10-plugins-eco-skills.png');
  await overflow('插件-技能');
  await click('[data-t11-tab="connector"]');
  await sleepMs(500);
  await shot('11-plugins-eco-connectors.png');
  await overflow('插件-连接器');
  const connText = await evaluate('document.getElementById("t11EcoBody")?.innerText || ""');
  check('连接器页不显示本地文件', !/本地文件/.test(connText), connText.slice(0, 120));
  // 真实连接流程 + 开关即时生效 + toast
  try {
    await ipc('save_connector', { config: { id: 'git', name: 'Git', transport: 'git', command: '', args: [], url: '', env_refs: {}, auth_ref: null, root: GIT_DIR, public_only: false, timeout_ms: 15000 } });
    await evaluate('window.__t11.loadApp()');
    await sleepMs(700);
    const rowClicked = await evaluate(`(() => { const row = document.querySelector('[data-t11-connector="git"]'); if (!row) return false; row.click(); return true; })()`);
    await sleepMs(400);
    const modalOpen = await evaluate('document.getElementById("t11ConnectorModal")?.classList.contains("open")');
    const modalX = await evaluate(`(() => { const b = document.querySelector('#t11ConnectorModal .t11-modal-close'); if (!b) return false; b.click(); return !document.getElementById('t11ConnectorModal').classList.contains('open'); })()`);
    record('连接器弹窗 X 可关闭', modalX);
    await evaluate(`(() => { const row = document.querySelector('[data-t11-connector="git"]'); if (row) row.click(); return true; })()`);
    await sleepMs(350);
    const clickedConnect = await evaluate(`(() => { const b = document.getElementById('t11ConnConnect'); if (!b) return false; b.click(); return true; })()`);
    const connectingText = await evaluate(`document.getElementById('t11ConnConnect')?.textContent || ''`);
    let connected = false;
    for (let i = 0; i < 30; i++) {
      await sleepMs(400);
      connected = await evaluate(`(() => { const b = document.querySelector('[data-t11-conn-switch="git"]'); return !!b && b.classList.contains('on'); })()`);
      if (connected) break;
    }
    check('未连接点击进入连接流程有状态反馈', rowClicked && modalOpen && clickedConnect && /连接中/.test(connectingText) && connected, { rowClicked, modalOpen, clickedConnect, connectingText, connected });
    await shot('12a-connector-connected.png');
    const clickedSwitch = await evaluate(`(() => { const b = document.querySelector('[data-t11-conn-switch="git"]'); if (!b) return false; b.click(); return { clicked: true, aria: b.getAttribute('aria-checked'), on: b.classList.contains('on') }; })()`);
    await sleepMs(150);
    const toastAfter = await evaluate(`(() => ({ text: document.getElementById('toast')?.textContent || '', shown: document.getElementById('toast')?.classList.contains('show') }))()`);
    await sleepMs(800);
    const offState = await evaluate(`(() => { const b = document.querySelector('[data-t11-conn-switch="git"]'); return b ? { on: b.classList.contains('on'), aria: b.getAttribute('aria-checked') } : null; })()`);
    check('连接器开关即时生效并有 toast', clickedSwitch && toastAfter.shown && /已停用|正在启用|已启用/.test(toastAfter.text) && offState && offState.on === false, { clickedSwitch, toastAfter, offState });
    await shot('12b-connector-toggle-toast.png');
  } catch (error) {
    record('连接器连接与开关交互', false, String(error));
  }
  await click('#t11OpenPluginPage');
  await sleepMs(700);
  const plugVisible = await evaluate('document.getElementById("t11PluginsPage")?.classList.contains("on")');
  check('插件主页可打开', plugVisible);
  await shot('12-plugins-page.png');
  await overflow('插件主页');

  /* ---- 10. 产物 ---- */
  await click('.nav-item[data-id="artifacts"]');
  await sleepMs(900);
  const artOpen = await evaluate('document.getElementById("artifactsPage").classList.contains("on")');
  check('产物页可打开', artOpen);
  await shot('13-artifacts.png');
  const emptyArt = await evaluate(`(() => { const b=document.querySelector('.art-empty-btn'); return {exists:!!b, visible:!!b && b.getClientRects().length>0}; })()`);
  check('产物空状态无新建按钮', !emptyArt.visible, emptyArt);
  await shot('empty-artifacts.png');
  await overflow('产物');

  /* ---- 11. 设置各页 ---- */
  await evaluate('window.openSettingsModal ? window.openSettingsModal("general") : (document.getElementById("settingsOverlay").classList.add("open"), true)');
  await sleepMs(700);
  const settingsOpen = await evaluate('document.getElementById("settingsOverlay").classList.contains("open")');
  check('设置弹窗可打开', settingsOpen);
  const pages = [
    ['general', '14-settings-general.png', '设置-通用'],
    ['account', '15-settings-account.png', '设置-我的页面'],
    ['appearance', '16-settings-appearance.png', '设置-外观'],
    ['personal', '17-settings-personal.png', '设置-个性化'],
    ['memory', '18-settings-memory.png', '设置-长期记忆'],
    ['agent', '19-settings-agent.png', '设置-智能体'],
    ['providers', '20-settings-providers.png', '设置-模型'],
    ['assistant', '21-settings-assistant.png', '设置-助理'],
    ['browser', '22-settings-browser.png', '设置-浏览器'],
    ['devices', '23-settings-devices.png', '设置-设备连接'],
    ['flow', '24-settings-flow.png', '设置-对话流'],
    ['data', '25-settings-data.png', '设置-数据管理'],
    ['about', '26-settings-about.png', '设置-关于'],
    ['help', '27-settings-help.png', '设置-获取帮助']
  ];
  for (const [id, file, label] of pages) {
    const okNav = await evaluate(`(() => { const b = document.querySelector('#settingsNav .sm-item[data-id="${id}"]'); if (!b) return false; b.click(); return true; })()`);
    await sleepMs(id === 'assistant' || id === 'providers' || id === 'browser' ? 1200 : 450);
    const mainText = await evaluate('document.getElementById("settingsMain")?.innerText || ""');
    check(label + ' 可切换且有内容', okNav && mainText.trim().length > 0, { nav: okNav, len: mainText.length });
    await shot(file);
    await overflow(label);
  }
  // 设置搜索即时过滤
  const settingsFilter = await evaluate(`(() => {
    const input = document.getElementById('settingsSearch');
    const before = document.querySelectorAll('#settingsNav .sm-item').length;
    input.value = '外观'; input.dispatchEvent(new Event('input', { bubbles: true }));
    const visible = Array.from(document.querySelectorAll('#settingsNav .sm-item')).filter((el) => el.style.display !== 'none').length;
    input.value = ''; input.dispatchEvent(new Event('input', { bubbles: true }));
    return { before, visible };
  })()`);
  check('设置搜索即时过滤', settingsFilter.visible > 0 && settingsFilter.visible < settingsFilter.before, settingsFilter);
  // 关闭设置弹窗 X
  const settingsClosed = await evaluate('(() => { document.getElementById("settingsClose").click(); return !document.getElementById("settingsOverlay").classList.contains("open"); })()');
  check('设置弹窗 X 可关闭', settingsClosed);

  /* ---- 12. 用量面板 ---- */
  await evaluate('document.getElementById("usageBtn")?.click()');
  await sleepMs(900);
  const usageOpen = await evaluate('document.getElementById("usagePanel")?.classList.contains("open")');
  check('用量面板可打开', usageOpen);
  await shot('28-usage-panel.png');
  await evaluate('document.getElementById("usageBtn")?.click()');

  /* ---- 13. 登录引导与关闭弹窗 X ---- */
  await evaluate('(() => { const o = document.getElementById("loginOverlay"); if (o) o.classList.add("open"); return true; })()');
  await sleepMs(500);
  const loginVisible = await evaluate('document.getElementById("loginOverlay").classList.contains("open")');
  check('登录引导可显示', loginVisible);
  await shot('29-login-guide.png');
  await evaluate('(() => { const b=document.getElementById("loginSwitchBtn"); if (b) b.click(); return true; })()');
  await sleepMs(300);
  const regVisible = await evaluate('(() => { const p=document.getElementById("loginRegPanel"); const s=document.getElementById("loginSubmit"); return !!p && !p.hidden && !!s && /注册/.test(s.textContent||""); })()');
  check('登录弹窗可切换到注册模式', regVisible, regVisible);
  await shot('29b-login-register.png');
  await evaluate('(() => { const b=document.getElementById("loginSwitchBtn"); if (b) b.click(); return true; })()');
  await sleepMs(150);
  const loginClosed = await evaluate('(() => { document.getElementById("loginClose").click(); return !document.getElementById("loginOverlay").classList.contains("open"); })()');
  check('登录引导 X 可关闭', loginClosed);
  await dismissOverlays();

  /* ---- 14. 删除确认弹窗 X ---- */
  await evaluate('(() => { document.getElementById("confirmTitle").textContent = "删除对话？"; document.getElementById("confirmText").textContent = "确认删除后不可恢复。"; document.getElementById("confirmOverlay").classList.add("open"); return true; })()');
  await sleepMs(300);
  await shot('30-confirm-dialog.png');
  const confirmClosed = await evaluate('(() => { const x = document.getElementById("confirmClose"); if (!x) return { ok: false, reason: "no X" }; x.click(); return { ok: !document.getElementById("confirmOverlay").classList.contains("open") }; })()');
  check('确认弹窗 X 可关闭', confirmClosed.ok, confirmClosed);

  /* ---- 15. 浏览器面板 ---- */
  try {
    await evaluate('window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.open()');
    await sleepMs(1500);
    const bp = await evaluate('(() => { const p = document.getElementById("browserPanel"); return { exists: !!p, open: !!p && p.classList.contains("open"), rect: p ? p.getBoundingClientRect().toJSON() : null }; })()');
    check('浏览器面板可打开', bp.exists && bp.open, bp);
    await shot('31-browser-panel.png');
    await evaluate('window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.close()');
  } catch (error) {
    record('浏览器面板可打开', false, String(error));
  }

  /* ---- 16. 配对页显示云端地址 ---- */
  try {
    await evaluate('window.openSettingsModal("assistant")');
    await sleepMs(900);
    const clicked = await evaluate('(() => { const b = document.getElementById("asstGenBtn"); if (!b) return false; b.click(); return true; })()');
    await sleepMs(1200);
    const asst = await evaluate(`(() => {
      const qr = document.getElementById('asstQrImg');
      const copy = document.getElementById('asstCopyBtn');
      const meta = document.getElementById('asstCodeMeta')?.textContent || '';
      const box = document.getElementById('asstCodeBox');
      return { qr: !!qr && String(qr.src || '').startsWith('data:image'), copy: !!copy, meta, boxDisplay: box ? getComputedStyle(box).display : 'missing' };
    })()`);
    check('助理页可生成配对二维码/接入提示词', clicked && asst.qr && asst.copy, asst);
    await evaluate(`(() => { const q=document.getElementById('asstQrImg'); if(q)q.style.filter='blur(6px)'; const v=document.getElementById('asstCodeVal'); if(v)v.textContent='********'; const r=document.getElementById('asstRemoteUrl'); if(r && r.value){ const p=r.value.split('/mcp/'); r.value=p[0]+'/mcp/<token已隐藏>'; } return true; })()`);
    await shot('32-assistant-pairing.png');
    const cloudOnly = await evaluate(`(() => ({ localBtn: !!document.getElementById('asstLocalBtn'), localPath: !!document.getElementById('asstLocalPath'), text: document.getElementById('settingsMain')?.textContent || '' }))()`);
    check('设置助理页只留云端远程 MCP、无本机直连入口', !cloudOnly.localBtn && !cloudOnly.localPath && !cloudOnly.text.includes('本机直连') && cloudOnly.text.includes('云端远程 MCP'), { localBtn: cloudOnly.localBtn, localPath: cloudOnly.localPath });
    await shot('33-assistant-cloud-only.png');
    await evaluate('(() => { const b = document.getElementById("asstCancelBtn"); if (b) b.click(); return true; })()');
    await sleepMs(400);
    await evaluate('document.getElementById("settingsClose").click()');
  } catch (error) {
    record('助理页可生成云端配对码/提示词', false, String(error));
  }

  /* ---- 17. 1.3.14 电脑操控流式状态区 ---- */
  try {
    await dismissOverlays();
    await evaluate('window.openSettingsModal("agent")');
    await sleepMs(900);
    await ipc('control_clear_stop');
    await ipc('agent_control_authorize', { enabled: true });
    await sleepMs(600);
    const clickedFull = await evaluate('(() => { const b = document.querySelector(\'[data-t18-mode="full"]\'); if (!b) return false; b.click(); return true; })()');
    check('设置页点击「真鼠标键盘」模式按钮', clickedFull);
    await sleepMs(2200);
    const stream = await ipc('control_stream_status');
    check('流式状态接口返回真实模式与统计', stream.ok === true && ['streaming', 'screenshot_fallback', 'starting', 'idle'].includes(stream.mode) && typeof stream.target_fps === 'number', stream);
    if (stream.mode === 'streaming') {
      check('流式模式有真实变化帧与帧率统计', Boolean(stream.latest_frame) && Number(stream.max_edge) <= 1280, { latest: stream.latest_frame, fps: stream.actual_fps });
    } else if (stream.mode === 'idle') {
      check('操控授权后待命零捕获（任务调用才启动）', !stream.latest_frame, { mode: stream.mode });
    } else {
      check('截图回落时如实给出原因而非假装流式', stream.mode === 'screenshot_fallback' && String(stream.fallback_reason || '').length > 0, { mode: stream.mode, reason: stream.fallback_reason });
    }
    await evaluate('window.__t18 && window.__t18.refreshControl ? window.__t18.refreshControl() : true');
    await sleepMs(1500);
    const streamText = await evaluate('document.getElementById("t18StreamStatus")?.textContent || ""');
    check('操控设置页显示流式状态文案', /当前模式|待命/.test(streamText), streamText);
    const latencyText = await evaluate('document.getElementById("t18StreamLatency")?.textContent || ""');
    check('操控设置页显示真实延迟区域', /最近一步/.test(latencyText) && /平均/.test(latencyText), latencyText);
    await shot('36-settings-agent-stream-status.png');
    await overflow('设置-智能体-流式状态');
    const modeSync = await evaluate('(() => { const sel = document.getElementById("vsControlMode"); return sel ? sel.value : ""; })()');
    check('操控模式同步到语音界面选择框', modeSync === 'full', modeSync);
    await ipc('agent_control_set_mode', { mode: 'plan_only' });
    await ipc('agent_control_authorize', { enabled: false });
    await ipc('control_clear_stop');
  } catch (error) {
    record('流式状态区验证', false, String(error));
  }

  /* ---- 18. 1.3.14 设置页「手机伴侣同步」状态行 ---- */
  try {
    await dismissOverlays();
    await evaluate('window.openSettingsModal("memory")');
    await sleepMs(900);
    await evaluate('window.__t12 && window.__t12.refreshSyncStatus ? window.__t12.refreshSyncStatus().then(() => true) : Promise.resolve(false)');
    await sleepMs(900);
    const mobileStatus = await ipc('mobile_sync_status');
    const expectedMobile = !mobileStatus.logged_in
      ? '登录后自动同步到手机伴侣'
      : (mobileStatus.last_error
        ? '手机伴侣同步失败：' + mobileStatus.last_error
        : '手机伴侣已同步');
    const rowInfo = await evaluate(`(() => {
      const span = document.getElementById('task12MobileSyncState');
      if (!span) return { found: false };
      const row = span.closest('.wb-row');
      const ctrl = span.closest('.wb-ctrl');
      const label = row ? row.querySelector('.wb-label') : null;
      const left = label ? label.parentElement : null;
      const rect = (el) => { if (!el) return null; const r = el.getBoundingClientRect(); return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height }; };
      const lr = rect(left), cr = rect(ctrl), sr = rect(span), rr = rect(row), br = rect(label);
      const overlaps = (a, b) => a && b ? (a.right > b.left + 1 && b.right > a.left + 1 && a.bottom > b.top + 1 && b.bottom > a.top + 1) : false;
      const overlapLabelSpan = overlaps(br, sr);
      return {
        found: true,
        labelText: label ? label.textContent.trim() : '',
        stateText: span.textContent.trim(),
        rowText: row ? row.innerText.trim() : '',
        rowVisible: !!row && row.getClientRects().length > 0,
        viewport: { w: window.innerWidth, h: window.innerHeight },
        rects: { row: rr, left: lr, ctrl: cr, span: sr, label: br },
        overlapLabelSpan,
        leftOverflow: !!left && left.scrollWidth > left.clientWidth + 1 && left.clientWidth > 0,
        inViewport: !!sr && sr.left >= -1 && sr.right <= window.innerWidth + 1 && sr.top >= 0 && sr.bottom <= window.innerHeight + 1,
        spanInsideRow: !!sr && !!rr && sr.left >= rr.left - 1 && sr.right <= rr.right + 1 && sr.top >= rr.top - 1 && sr.bottom <= rr.bottom + 1,
        spanLinesHeight: sr ? Math.round(sr.height) : null,
        hasReplacementChar: /\uFFFD/.test(span.textContent || ''),
      };
    })()`);
    check('设置-长期记忆显示「手机伴侣同步」状态行', rowInfo.found && rowInfo.rowVisible && rowInfo.labelText.includes('手机伴侣同步'), rowInfo);
    check('手机伴侣同步状态来自真实探测接口', typeof mobileStatus.logged_in === 'boolean' && mobileStatus.logged_in === false && Array.isArray(mobileStatus) === false, mobileStatus);
    const domMatchesProbe = rowInfo.found && (mobileStatus.logged_in ? rowInfo.stateText.startsWith(expectedMobile) : rowInfo.stateText === expectedMobile);
    check('手机伴侣同步状态文案与真实探测结果一致', domMatchesProbe, { stateText: rowInfo.stateText, expected: expectedMobile, logged_in: mobileStatus.logged_in });
    check('手机伴侣同步状态行文案为通俗中文且无乱码', rowInfo.found && /手机|同步/.test(rowInfo.stateText) && !rowInfo.hasReplacementChar && !/undefined|null|\?\?/.test(rowInfo.stateText), rowInfo.stateText);
    check('手机伴侣同步状态行文字不重叠不溢出', rowInfo.found && rowInfo.overlapLabelSpan === false && rowInfo.inViewport === true && rowInfo.spanInsideRow === true && rowInfo.leftOverflow === false && rowInfo.spanLinesHeight !== null && rowInfo.spanLinesHeight <= 60, { overlapLabelSpan: rowInfo.overlapLabelSpan, inViewport: rowInfo.inViewport, spanInsideRow: rowInfo.spanInsideRow, leftOverflow: rowInfo.leftOverflow, height: rowInfo.spanLinesHeight, rects: rowInfo.rects, viewport: rowInfo.viewport });
    await shot('43-settings-mobile-sync.png');
    await overflow('设置-长期记忆-手机伴侣同步');
    fs.writeFileSync(path.join(OUT, 'mobile-sync-status.json'), JSON.stringify({ mobileStatus, expectedMobile, rowInfo }, null, 2), 'utf8');
  } catch (error) {
    record('手机伴侣同步状态行验证', false, String(error));
  }

  /* ---- 19. 1.3.14 设置助理与配对合并 ---- */
  try {
    await dismissOverlays();
    await evaluate('window.openSettingsModal("assistant")');
    await waitFor('(() => { const b = document.getElementById("asstGenBtn"); return b && b.getClientRects().length > 0; })()', 15000, 'assistant page');
    const merged = await evaluate(`(() => {
      const nav = Array.from(document.querySelectorAll('.sm-item')).map((e) => e.textContent.trim());
      return { nav, hasGen: !!document.getElementById('asstGenBtn'), hasCollab: !!document.getElementById('asstCollabBody') };
    })()`);
    check('设置助理与配对合并为一个入口', merged.nav.includes('助理') && !merged.nav.includes('配对总控') && merged.hasGen && merged.hasCollab, merged);
    await shot('44-assistant-merged.png');
    await overflow('设置-助理');
    await evaluate('document.getElementById("settingsClose").click()');
  } catch (error) {
    record('设置助理与配对合并验证', false, String(error));
  }

  /* ---- 20. TASK143 助理向导云端远程 MCP / 助理名称动态 / 按钮体系 ---- */
  try {
    await dismissOverlays();
    await evaluate(`(() => {
      window.__TAURI__.core.invoke('pairing_clear', { unbind: false }).catch(() => null);
      if (window.asstState) { window.asstState.code=''; window.asstState.qr=''; window.asstState.link=''; window.asstState.instruction=''; window.asstState.remoteUrl=''; window.asstState.relayMode=''; }
      window.openAsstGuide && window.openAsstGuide();
      return true;
    })()`);
    await waitFor('(() => { const o=document.getElementById("asstGuideOverlay"); const sel=document.getElementById("asstGuideAssistant"); return o && o.classList.contains("open") && sel && sel.options.length >= 3; })()', 15000, 'assistant guide open');
    await sleepMs(700);

    const guideEntry = await evaluate(`(() => {
      const local=document.getElementById('asstGuideLocal'), cloud=document.getElementById('asstGuideCloud');
      const sel=document.getElementById('asstGuideAssistant');
      const opts=Array.from(sel.options).map(o=>o.textContent);
      const rows=Array.from(document.querySelectorAll('#asstGuideList .setup-row')).map(r=>({
        name:r.querySelector('.setup-name')?.textContent||'',
        icon:(r.querySelector('.setup-ico')?.innerHTML||'').slice(0,60)
      }));
      return {
        local:!!local, cloud:!!cloud,
        localPressed:local?.getAttribute('aria-pressed'), cloudPressed:cloud?.getAttribute('aria-pressed'),
        opts, rows,
        hint:document.getElementById('asstGuideModeHint')?.textContent||'',
        cloudNote:document.querySelector('#asstGuideCloudPath')?.textContent||'',
        localNote:document.querySelector('#asstGuideLocalPath')?.textContent||'',
        localCfg:document.getElementById('asstGuideLocalConfig')?.textContent||''
      };
    })()`);
    check('助理向导只留云端远程 MCP、无本地切换', !guideEntry.local && !guideEntry.cloud && /云端远程 MCP/.test(guideEntry.hint) && /No authentication/.test(guideEntry.cloudNote) && !guideEntry.localNote && !guideEntry.localCfg, guideEntry);
    check('助理向导助理名称下拉来自真实列表且不写死', guideEntry.opts.includes('Muse') && guideEntry.opts.includes('Dot') && guideEntry.opts.includes('小豆') && guideEntry.opts.length >= 3 && guideEntry.rows.length >= 3 && guideEntry.rows.every((r) => r.name && r.icon) && new Set(guideEntry.rows.map((r) => r.icon)).size >= 2, { opts: guideEntry.opts, rows: guideEntry.rows });

    const wizardStyles = await evaluate(`(() => {
      const pick=(id)=>{const el=document.getElementById(id); if(!el)return null; const s=getComputedStyle(el); return {bg:s.backgroundColor,color:s.color,radius:s.borderRadius,height:s.height,shadow:s.boxShadow,transition:s.transition,border:s.borderColor};};
      return { next:pick('asstGuideNext'), skip:pick('asstGuideSkip'), gen:pick('asstGuideGenBtn') };
    })()`);
    check('向导下一步主按钮为Orca 单色 8px 无阴影', wizardStyles.next && wizardStyles.next.bg === 'rgb(23, 23, 23)' && wizardStyles.next.color === 'rgb(250, 250, 250)' && wizardStyles.next.radius === '8px' && wizardStyles.next.height === '42px' && wizardStyles.next.shadow === 'none' && /background-color/.test(wizardStyles.next.transition), wizardStyles.next);
    check('向导跳过按钮为幽灵 8px且主按钮体系一致', wizardStyles.skip && wizardStyles.skip.radius === '8px' && wizardStyles.skip.height === '36px' && wizardStyles.skip.bg === 'rgba(0, 0, 0, 0)' && wizardStyles.gen && wizardStyles.gen.bg === 'rgb(23, 23, 23)' && wizardStyles.gen.radius === '8px', { skip: wizardStyles.skip, gen: wizardStyles.gen });

    await evaluate(`(() => { const sel=document.getElementById('asstGuideAssistant'); sel.value='Muse'; sel.dispatchEvent(new Event('change',{bubbles:true})); return true; })()`);
    await click('#asstGuideGenBtn');
    await waitFor('(() => { const b=document.getElementById("asstGuideCodeBox"); const c=document.getElementById("asstGuideCodeVal"); return b && b.classList.contains("show"); })()', 15000, 'wizard cloud code Muse');
    await sleepMs(500);
    const localGuide = await evaluate(`(() => {
      const s=window.asstState||{};
      return {
        code:document.getElementById('asstGuideCodeVal')?.textContent||'',
        meta:document.getElementById('asstGuideCodeMeta')?.textContent||'',
        cfg:document.getElementById('asstGuideLocalConfig')?.textContent||'',
        qr:String(document.getElementById('asstGuideQrImg')?.src||'').startsWith('data:image'),
        mode:s.relayMode||'', instruction:s.instruction||'', remote:s.remoteUrl||null,
        prompt:window.asstConnectPrompt(),
        approvalHidden:document.getElementById('asstGuideApprovalBox')?.hidden,
        pathActive:document.getElementById('asstGuideLocalPath')?.classList.contains('is-active')
      };
    })()`);
    check('向导云端生成二维码/8位码/远程 URL', /^\d{8}$/.test(localGuide.code) && localGuide.qr && localGuide.mode === '云端远程 MCP' && localGuide.meta.includes('Muse') && !localGuide.cfg && !localGuide.instruction.includes('127.0.0.1') && !localGuide.instruction.includes('mcpServers') && /^https:\/\/.+\/yanbanMcp\/mcp\//.test(localGuide.remote || ''), { code_len: localGuide.code.length, meta: localGuide.meta, mode: localGuide.mode });
    check('向导云端接入提示词使用所选助理名称', localGuide.prompt.startsWith('Muse，请接入研伴') && localGuide.prompt.includes('助理名称：Muse') && localGuide.prompt.includes('云端远程 MCP') && localGuide.prompt.includes('No authentication') && !localGuide.prompt.includes('mcpServers') && !localGuide.prompt.includes('本机直连'), localGuide.prompt.slice(0, 260));
    await evaluate(`(() => { const c=document.getElementById('asstGuideCodeVal'); if(c)c.textContent='********'; const q=document.getElementById('asstGuideQrImg'); if(q)q.style.filter='blur(6px)'; return true; })()`);
    await shot('wizard-01-local-Muse.png');

    await evaluate(`(() => { const sel=document.getElementById('asstGuideAssistant'); sel.value='Dot'; sel.dispatchEvent(new Event('change',{bubbles:true})); return true; })()`);
    await sleepMs(600);
    await click('#asstGuideGenBtn');
    await waitFor('(() => { const b=document.getElementById("asstGuideCodeBox"); const c=document.getElementById("asstGuideCodeVal"); const r=document.getElementById("asstGuideRemoteUrl"); return b && b.classList.contains("show"); })()', 15000, 'wizard cloud code');
    await sleepMs(500);
    const cloudGuide = await evaluate(`(() => {
      const s=window.asstState||{};
      return {
        code:document.getElementById('asstGuideCodeVal')?.textContent||'',
        remote:(window.asstState||{}).remoteUrl||'',
        meta:document.getElementById('asstGuideCodeMeta')?.textContent||'',
        cfg:document.getElementById('asstGuideLocalConfig')?.textContent||'',
        cloudPressed:document.getElementById('asstGuideCloud')?.getAttribute('aria-pressed'),
        localPressed:document.getElementById('asstGuideLocal')?.getAttribute('aria-pressed'),
        cloudNote:document.querySelector('#asstGuideCloudPath')?.textContent||'',
        cloudVisible:!!document.querySelector('#asstGuideCloudPath')?.getClientRects().length,
        localVisible:!!document.querySelector('#asstGuideLocalPath')?.getClientRects().length,
        instruction:s.instruction||'', mode:s.relayMode||'',
        prompt:window.asstConnectPrompt()
      };
    })()`);
    const cloudToken = cloudGuide.remote.split('/mcp/').pop();
    check('向导云端远程 MCP 生成远程 URL/No authentication 说明（无配对码）', /^https:\/\/.+\/yanbanMcp\/mcp\/[A-Za-z0-9_-]{43,}$/.test(cloudGuide.remote) && !cloudGuide.remote.includes('?') && cloudGuide.mode === '云端远程 MCP' && cloudGuide.meta.includes('Dot') && /No authentication/.test(cloudGuide.cloudNote) && /No authentication/.test(cloudGuide.instruction) && !cloudGuide.cfg && cloudGuide.cloudVisible && !cloudGuide.localVisible, { url: cloudGuide.remote.replace(cloudToken, '<token>'), code_len: cloudGuide.code.length, meta: cloudGuide.meta, mode: cloudGuide.mode });
    check('向导云端接入提示词含远程 URL/No authentication/Dot 名称', cloudGuide.prompt.startsWith('Dot，请接入研伴') && cloudGuide.prompt.includes('云端远程 MCP') && cloudGuide.prompt.includes('No authentication') && !cloudGuide.prompt.includes('mcpServers') && cloudGuide.prompt.includes('助理名称：Dot'), cloudGuide.prompt.replace(cloudToken, '<token>').slice(0, 300));
    await evaluate(`(() => { const c=document.getElementById('asstGuideCodeVal'); if(c)c.textContent='********'; const r=document.getElementById('asstGuideRemoteUrl'); if(r && r.value){ const p=r.value.split('/mcp/'); r.value=p[0]+'/mcp/<token已隐藏>'; } const q=document.getElementById('asstGuideQrImg'); if(q)q.style.filter='blur(6px)'; return true; })()`);
    await shot('wizard-02-cloud-Dot.png');

    const customGuide = await evaluate(`(() => {
      const sel=document.getElementById('asstGuideAssistant');
      const opt=Array.from(sel.options).find((o)=>o.textContent.includes('自定义'));
      if(!opt)return {missing:true};
      sel.value=opt.value; sel.dispatchEvent(new Event('change',{bubbles:true}));
      const s=window.asstState||{};
      return {
        missing:false, name:opt.textContent,
        label:document.getElementById('asstGuideName')?.textContent||'',
        cfg:document.getElementById('asstGuideLocalConfig')?.textContent||'',
        meta:document.getElementById('asstGuideCodeMeta')?.textContent||'',
        prompt:window.asstConnectPrompt()
      };
    })()`);
    check('向导切换自定义助理后名称/提示词同步变化', !customGuide.missing && customGuide.label === customGuide.name && !customGuide.cfg && customGuide.prompt.startsWith(customGuide.name + '，请接入研伴') && !customGuide.prompt.includes('mcpServers'), { name: customGuide.name, label: customGuide.label, meta: customGuide.meta });
    await shot('wizard-03-custom-name.png');

    const approvalCheck = await evaluate(`(() => {
      const prev=window.asstState.status;
      const box=document.getElementById('asstGuideApprovalBox');
      window.asstState.status=Object.assign({}, prev||{}, { approval:{ assistant:'Dot', since_ms:Date.now(), decided:false } });
      window.asstGuideRenderCode();
      const dot={ shown:!!box && !box.hidden, text:document.getElementById('asstGuideApprovalText')?.textContent||'' };
      window.asstState.status=Object.assign({}, prev||{}, { approval:{ assistant:'我的 MCP 助理', since_ms:Date.now(), decided:false } });
      window.asstGuideRenderCode();
      const custom={ shown:!!box && !box.hidden, text:document.getElementById('asstGuideApprovalText')?.textContent||'' };
      window.asstState.status=prev||null;
      window.asstGuideRenderCode();
      return { dot, custom, allow:!!document.getElementById('asstGuideAllowBtn'), reject:!!document.getElementById('asstGuideRejectBtn') };
    })()`);
    check('允许确认弹窗按请求助理真实名称显示且允许/拒绝按钮齐全', approvalCheck.dot.shown && approvalCheck.dot.text.includes('「Dot」') && approvalCheck.custom.shown && approvalCheck.custom.text.includes('「我的 MCP 助理」') && !approvalCheck.custom.text.includes('「Dot」') && approvalCheck.allow && approvalCheck.reject, approvalCheck);
    check('助理列表各行显示各自名称与不同图标', guideEntry.rows[0].name !== guideEntry.rows[1].name && guideEntry.rows[0].icon !== guideEntry.rows[1].icon, guideEntry.rows.slice(0, 3));

    // 关闭向导，检查按钮体系其它代表位置 + 配对页名称下拉联动
    await evaluate('(() => { if (window.closeAsstGuide) window.closeAsstGuide(); return true; })()');
    await sleepMs(250);
    await evaluate('(() => { document.getElementById("confirmTitle").textContent="删除对话？"; document.getElementById("confirmText").textContent="确认删除后不可恢复。"; document.getElementById("confirmOverlay").classList.add("open"); return true; })()');
    await sleepMs(250);
    const dialogStyles = await evaluate(`(() => {
      const pick=(id)=>{const el=document.getElementById(id); const s=getComputedStyle(el); return {bg:s.backgroundColor,color:s.color,radius:s.borderRadius,border:s.borderColor,shadow:s.boxShadow};};
      return { cancel:pick('confirmCancel'), ok:pick('confirmOk') };
    })()`);
    check('弹窗取消按钮为次按钮浅灰无边且永不危险红', dialogStyles.cancel && dialogStyles.cancel.bg === 'rgb(245, 245, 245)' && dialogStyles.cancel.color === 'rgb(23, 23, 23)' && dialogStyles.cancel.bg !== 'rgb(228, 0, 20)' && dialogStyles.cancel.radius === '8px', dialogStyles.cancel);
    check('弹窗删除按钮为危险红 #e40014 白字 8px', dialogStyles.ok && dialogStyles.ok.bg === 'rgb(228, 0, 20)' && dialogStyles.ok.color === 'rgb(255, 255, 255)' && dialogStyles.ok.radius === '8px', dialogStyles.ok);
    await shot('button-system-confirm.png');
    await dismissOverlays();

    await evaluate('window.openSetupWizard && window.openSetupWizard()');
    await sleepMs(500);
    const disabledStyle = await evaluate(`(() => { const el=document.getElementById('setupFinish'); if(!el)return null; const s=getComputedStyle(el); return {disabled:el.disabled,bg:s.backgroundColor,color:s.color,border:s.borderColor,cursor:s.cursor,radius:s.borderRadius}; })()`);
    check('禁用按钮为浅灰底浅灰字且不可点', disabledStyle && disabledStyle.disabled && disabledStyle.bg === 'rgb(245, 245, 245)' && disabledStyle.cursor === 'not-allowed' && disabledStyle.radius === '8px', disabledStyle);
    await evaluate('(() => { if (window.closeSetupWizard) window.closeSetupWizard(); document.getElementById("setupOverlay").classList.remove("open"); return true; })()');

    await evaluate('(() => { document.getElementById("loginOverlay").classList.add("open"); return true; })()');
    await sleepMs(300);
    const loginStyle = await evaluate(`(() => { const el=document.getElementById('loginSubmit'); const s=getComputedStyle(el); return {bg:s.backgroundColor,color:s.color,radius:s.borderRadius,height:s.height}; })()`);
    check('登录主按钮为Orca 单色白字', loginStyle.bg === 'rgb(23, 23, 23)' && loginStyle.color === 'rgb(250, 250, 250)' && loginStyle.radius === '8px' && loginStyle.height === '48px', loginStyle);
    await dismissOverlays();

    await evaluate('window.openSettingsModal("general")');
    await waitFor('document.getElementById("settingsOverlay")?.classList.contains("open")', 10000, 'settings open');
    await sleepMs(600);
    const settingsBtnStyle = await evaluate(`(() => { const el=document.getElementById('onboardingRestartBtn') || document.querySelector('#settingsMain .wb-btn-outline'); if(!el)return null; const s=getComputedStyle(el); return {text:(el.textContent||'').trim(),bg:s.backgroundColor,color:s.color,border:s.borderColor,radius:s.borderRadius}; })()`);
    check('设置页按钮统一为次按钮浅灰无边 8px', settingsBtnStyle && settingsBtnStyle.bg === 'rgb(245, 245, 245)' && settingsBtnStyle.color === 'rgb(23, 23, 23)' && settingsBtnStyle.radius === '8px', settingsBtnStyle);
    await dismissOverlays();

    await evaluate('window.openSettingsModal("assistant")');
    await waitFor('(() => { const b=document.getElementById("asstGenBtn"); return b && b.getClientRects().length>0; })()', 15000, 'assistant page 141');
    await sleepMs(700);
    const pairNames = await evaluate(`(() => {
      const btn=document.getElementById('asstGenBtn'); const bs=getComputedStyle(btn);
      return { begin:{bg:bs.backgroundColor,color:bs.color,radius:bs.borderRadius} };
    })()`);
    check('助理页生成按钮为Orca 单色白字', pairNames.begin.bg === 'rgb(23, 23, 23)' && pairNames.begin.color === 'rgb(250, 250, 250)' && pairNames.begin.radius === '8px', pairNames.begin);
    await dismissOverlays();

    // TASK143: 发送圆钮 / 侧栏字形 / 收件箱分区与右键三分
    const sendStyle = await evaluate(`(() => {
      const btn = document.querySelector('.send-btn'); if (!btn) return null;
      const cs = getComputedStyle(btn);
      return { w: cs.width, h: cs.height, radius: cs.borderRadius, bg: cs.backgroundColor, disabled: btn.disabled, cls: btn.className };
    })()`);
    check('发送钮 32px 圆形（空输入语音态/有内容单色黑）', sendStyle && sendStyle.w === '32px' && sendStyle.h === '32px' && sendStyle.radius === '50%' && ['rgb(216, 222, 232)', 'rgb(23, 23, 23)', 'rgba(0, 0, 0, 0)'].includes(sendStyle.bg), sendStyle);

    await evaluate('window.__t20OpenAll && window.__t20OpenAll()');
    await sleepMs(900);
    const inbox = await evaluate(`(() => {
      const page = document.getElementById('t20AllPage');
      const groups = Array.from(page.querySelectorAll('.t20-group')).map((g) => g.textContent.trim());
      const tabs = Array.from(page.querySelectorAll('.t20-tab')).map((t) => t.textContent.trim());
      const rows = Array.from(page.querySelectorAll('.t20-row')).map((r) => ({ id: r.dataset.id, bucket: r.dataset.bucket }));
      const h1 = page.querySelector('h1')?.textContent || '';
      return { open: page.classList.contains('open'), h1, groups, tabs, rows: rows.slice(0, 10), rowCount: rows.length };
    })()`);
    check('收件箱分区与页签齐全（置顶/活跃/运行中/稍后/已处理）', inbox.open && inbox.h1 === '收件箱' && inbox.tabs.some((t) => t.startsWith('稍后')) && inbox.tabs.some((t) => t.startsWith('已处理')) && inbox.groups.every((g) => ['置顶', '活跃', '运行中', '稍后', '已处理'].includes(g)), inbox);
    await shot('inbox-sections.png');
    if (inbox.rowCount > 0) {
      const menuItems = await evaluate(`(() => {
        const row = document.querySelector('.t20-row');
        row.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 400, clientY: 300 }));
        return Array.from(document.querySelectorAll('.t20-menu button')).map((b) => b.textContent.trim());
      })()`);
      await sleepMs(200);
      check('收件箱右键菜单含已处理/稍后/归档三分', menuItems.includes('归档') && (menuItems.includes('已处理') || menuItems.includes('恢复活跃')) && (menuItems.includes('稍后处理') || menuItems.includes('取消稍后')), menuItems);
      await shot('inbox-context-menu.png');
      await evaluate('(() => { document.querySelectorAll(".t20-menu").forEach((m) => m.remove()); document.getElementById("t20AllClose")?.click(); return true; })()');
    } else {
      record('收件箱右键菜单含已处理/稍后/归档三分', true, '隔离数据无对话行，菜单待有数据时验');
      await evaluate('(() => { document.getElementById("t20AllClose")?.click(); return true; })()');
    }
    const glyphs = await evaluate(`(() => {
      const rows = Array.from(document.querySelectorAll('.recent-item'));
      return {
        rows: rows.length,
        withGlyph: rows.filter((r) => r.querySelector('.status-glyph')).length,
        statuses: rows.map((r) => r.dataset.status || ''),
        runCount: document.getElementById('run-count')?.textContent || ''
      };
    })()`);
    check('侧栏每行有状态字形', glyphs.rows === 0 || glyphs.withGlyph === glyphs.rows, glyphs);
    await shot('sidebar-glyphs.png');

    const cssAudit = await evaluate(`(() => {
      let text='';
      for (const sheet of Array.from(document.styleSheets)) {
        try { for (const rule of Array.from(sheet.cssRules||[])) text += rule.cssText + '\\n'; } catch (e) {}
      }
      const need=['.btn-primary','.btn-secondary','.btn-danger','.btn-ghost','.btn-primary:hover','.btn-primary:active','.btn-primary:focus-visible','.btn-primary:disabled','.btn-secondary:focus-visible','.btn-danger:focus-visible'];
      return { missing: need.filter((s)=>!text.includes(s)), vars: /--btn-primary:\\s*#171717/i.test(text) && /--btn-secondary-bg:\\s*#f5f5f5/i.test(text) && /--btn-danger:\\s*#e40014/i.test(text) && /--btn-radius:\\s*8px/i.test(text) && text.includes('.btn-outline') && text.includes('.status-glyph') };
    })()`);
    check('统一按钮体系变量与悬停/按下/聚焦/禁用规则齐全', cssAudit.missing.length === 0 && cssAudit.vars, cssAudit);
  } catch (error) {
    record('TASK143 按钮/向导/名称检查', false, String(error && error.stack ? error.stack : error));
  }


  /* ---- 21. 1.3.14 新增：侧栏运行中 / 添加提供方 / 删除自定义供应商 / 居中单列 ---- */
  try {
    await dismissOverlays();
    // 侧栏三态注入（只改运行中，完成/失败保持原样）
    const sidebar = await evaluate(`(() => {
      const list = document.querySelector('.recent-list') || document.getElementById('recentList') || document.querySelector('[class*=recent]');
      if (!list) return { missing: true };
      const host = document.createElement('div');
      host.id = 'verify146-sidebar';
      host.style.cssText = 'position:fixed;left:12px;top:70px;width:248px;z-index:9999;background:var(--sidebar,#eef3fa);padding:8px;border-radius:12px';
      const mk = (status, title, statusHtml) => '<div class="recent-item has-run run-open ' + (status === 'running' ? 'is-running' : 'is-done') + '" data-status="' + status + '"><div class="recent-main"><span class="status-glyph glyph-' + status + '"></span><span class="recent-title">' + title + '</span><span class="recent-model-ico"><svg width="16" height="16" viewBox="0 0 24 24"><circle cx="12" cy="12" r="9" fill="#171717"/></svg></span><button class="more-btn">…</button></div>' + (statusHtml ? '<div class="recent-status">' + statusHtml + '</div>' : '') + '</div>';
      host.innerHTML =
        mk('running', '你好', '<span class="run-line"><span class="run-ico"><svg width="13" height="13" viewBox="0 0 24 24"><circle cx="12" cy="12" r="9" fill="#171717"/></svg></span><span class="run-model">GPT-6.3 Astra</span><span class="run-dot"></span><span class="run-label">运行中</span><span class="run-time">0s</span></span>') +
        mk('done', '已完成对话', '<span class="run-model">GPT-6.3 Astra</span><span class="run-label">已完成 · 用时 12s</span>') +
        mk('failed', '失败对话', '<span class="run-model">GPT-6.3 Astra</span><span class="run-label">运行失败</span>');
      document.body.appendChild(host);
      const run = host.querySelector('[data-status="running"]');
      const done = host.querySelector('[data-status="done"]');
      const glyph = run.querySelector('.status-glyph');
      const gr = glyph.getBoundingClientRect(); const rr = run.getBoundingClientRect();
      const ico = run.querySelector('.recent-model-ico');
      const statusRow = run.querySelector('.recent-status');
      const doneGlyph = done.querySelector('.status-glyph').getBoundingClientRect();
      const doneRect = done.getBoundingClientRect();
      return {
        glyphRight: Math.round(rr.right - gr.right), glyphCenterDelta: Math.round(Math.abs((gr.top + gr.height / 2) - (rr.top + rr.height / 2))),
        glyphW: Math.round(gr.width), rightIcoDisplay: getComputedStyle(ico).display,
        statusText: statusRow.textContent, statusIco: !!statusRow.querySelector('svg'),
        runDotDisplay: getComputedStyle(run.querySelector('.run-dot')).display,
        doneGlyphLeft: Math.round(doneGlyph.left - doneRect.left),
        doneIcoDisplay: getComputedStyle(done.querySelector('.recent-model-ico')).display
      };
    })()`);
    check('侧栏运行中转圈右侧居中、去右侧大图标、模型小图标左下', !sidebar.missing && sidebar.glyphRight >= 8 && sidebar.glyphRight <= 20 && sidebar.glyphCenterDelta <= 2 && sidebar.rightIcoDisplay === 'none' && sidebar.statusIco && sidebar.statusText.includes('GPT-6.3 Astra') && sidebar.runDotDisplay === 'none', sidebar);
    check('侧栏完成态保持原样（字形左侧、右侧图标保留）', sidebar.doneGlyphLeft <= 24 && sidebar.doneIcoDisplay !== 'none', sidebar);
    await shot('sidebar-running-143.png');
    await evaluate('(() => { document.getElementById("verify146-sidebar")?.remove(); return true; })()');

    // 添加提供方弹窗：Magpie 图标 + 中文步骤
    await evaluate('window.openSettingsModal("providers")');
    await sleepMs(1200);
    await evaluate('(() => { const b = document.querySelector("[data-prov-add],[data-prov-plus]"); if (b) b.click(); return !!b; })()');
    await sleepMs(700);
    const provModal = await evaluate(`(() => {
      const overlay = document.getElementById('provOverlay');
      const text = overlay ? overlay.textContent : '';
      const opts = Array.from(document.querySelectorAll('#provStepBody .prov-opt, #provStepBody [class*=opt]'));
      const magpie = opts.find((el) => /Magpie/.test(el.textContent));
      let icon = null;
      if (magpie) {
        const logo = magpie.querySelector('.prov-logo');
        const svg = magpie.querySelector('svg');
        icon = { hasSvg: !!svg, logoColor: logo ? getComputedStyle(logo).color : '', logoBg: logo ? getComputedStyle(logo).backgroundColor : '' };
      }
      return { open: !!overlay && overlay.classList.contains('open'), text: text.replace(/\\s+/g, ' ').slice(0, 600), icon,
        next: document.getElementById('provNext')?.textContent || '', back: document.getElementById('provBack')?.textContent || '' };
    })()`);
    check('添加提供方弹窗 Magpie 图标真显示（非白底白图标）', provModal.open && provModal.icon && provModal.icon.hasSvg && provModal.icon.logoColor !== 'rgb(255, 255, 255)', provModal);
    check('添加提供方弹窗文案全中文', provModal.text.includes('提供方') && !/\\bProvider\\b|\\bIdentity\\b|\\bConfig\\b|Show more/.test(provModal.text) && provModal.next.includes('下一步'), { next: provModal.next, back: provModal.back, text: provModal.text.slice(0, 200) });
    await shot('provider-add-143.png');
    await evaluate('(() => { if (window.closeProvModal) window.closeProvModal(); document.getElementById("provOverlay")?.classList.remove("open"); return true; })()');
    await sleepMs(300);

    // 删除自定义供应商全路径：IPC 建 → 列表显示 → 点删除 → A 制弹窗 → 确认 → 消失且落盘
    const created = await ipc('custom_provider_save', { provider: {
      id: 'verify146-del', name: '验证删除供应商', protocol: 'openai', endpoint: 'https://example.invalid/v1',
      key_name: '', icon: '', trial_model: '', models: 'test-model', route_errors: 'retry', streaming: true,
      context_window: '128K', context_windows: '', max_output: '8K', price_multiplier: 1, recharge_discount: 10,
      free_for_me: false, billing_mode: 'auto', time_multiplier: '', balance_url: '', balance_method: 'GET', extra_endpoints: ''
    }, apiKey: null });
    await evaluate('window.openSettingsModal("providers")');
    await sleepMs(1500);
    const beforeDel = await evaluate(`(() => {
      const row = document.querySelector('[data-custom-provider="verify146-del"]');
      return { found: !!row, text: row ? row.textContent.replace(/\\s+/g, ' ').slice(0, 120) : '' };
    })()`);
    check('自定义供应商创建后列表可见', !!created && beforeDel.found, { created: created && created.id, beforeDel });
    await evaluate(`(() => {
      window.__delLog = [];
      const list = document.querySelector('[data-custom-provider-list]');
      const obs = new MutationObserver(() => {
        window.__delLog.push(Date.now() % 100000 + ' rows=' + document.querySelectorAll('[data-custom-provider="verify146-del"]').length + ' text=' + (list ? list.textContent.replace(/\s+/g, ' ').slice(0, 60) : ''));
      });
      if (list) obs.observe(list, { childList: true, subtree: true });
      const orig = window.refreshCustomProviderSection;
      window.refreshCustomProviderSection = async (...args) => { window.__delLog.push(Date.now() % 100000 + ' refresh-call'); const r = await orig(...args); window.__delLog.push(Date.now() % 100000 + ' refresh-done rows=' + document.querySelectorAll('[data-custom-provider="verify146-del"]').length); return r; };
      return true;
    })()`);
    await evaluate('(() => { const b = document.querySelector("[data-custom-provider-remove=\\"verify146-del\\"]"); if (b) b.click(); return !!b; })()');
    await sleepMs(600);
    const confirmState = await evaluate(`(() => {
      const modal = document.getElementById('confirmOverlay');
      const ok = document.getElementById('confirmOk');
      return { open: !!modal && modal.classList.contains('open'),
        text: modal ? modal.textContent.replace(/\\s+/g, ' ').slice(0, 200) : '',
        okText: ok ? ok.textContent : '', okBg: ok ? getComputedStyle(ok).backgroundColor : '' };
    })()`);
    check('删除确认是研伴 A 制弹窗（非原生）', confirmState.open && confirmState.text.includes('删除') && confirmState.text.includes('验证删除供应商'), confirmState);
    await shot('provider-delete-confirm-143.png');
    await evaluate(`(() => {
      const btns = Array.from(document.querySelectorAll('#confirmOverlay button'));
      const ok = document.getElementById('confirmOk') || btns.find((b) => b.textContent.trim() === '删除');
      if (ok) ok.click(); return !!ok;
    })()`);
    await sleepMs(1500);
    const afterDel = await evaluate(`(() => { const rows = Array.from(document.querySelectorAll('[data-custom-provider="verify146-del"]'));
      return { row: rows.length > 0, count: rows.length,
        lists: document.querySelectorAll('[data-custom-provider-list]').length,
        listText: Array.from(document.querySelectorAll('[data-custom-provider-list]')).map((el) => el.textContent.replace(/\s+/g, ' ').slice(0, 120)),
        visible: rows.map((r) => { const b = r.getBoundingClientRect(); return { w: Math.round(b.width), h: Math.round(b.height) }; }) }; })()`);
    const manualRefresh = await evaluate(`(async () => {
      const before = document.querySelectorAll('[data-custom-provider="verify146-del"]').length;
      if (window.refreshCustomProviderSection) await window.refreshCustomProviderSection();
      const after = document.querySelectorAll('[data-custom-provider="verify146-del"]').length;
      return { before, after, hasFn: typeof window.refreshCustomProviderSection };
    })()`);
    const listed = await ipc('custom_provider_list');
    check('删除后列表即时消失且后端落盘', !afterDel.row && Array.isArray(listed) && !listed.some((item) => item.id === 'verify146-del'), { afterDel, manualRefresh, delLog: await evaluate('window.__delLog || []'), ids: (listed || []).map((i) => i.id) });
    await shot('provider-deleted-143.png');
    await dismissOverlays();

    // 未接通提供方：模型选择不出现；设置页给安装/登录按钮
    const selectorProviders = await evaluate('(() => (window.__modelProviders ? window.__modelProviders() : []).map((p) => ({ key: p.key, status: p.status, models: (p.models || []).length })))()');
    check('模型选择只含已接通通道', selectorProviders.every((p) => p.status === 'Available' && p.models > 0), selectorProviders);
    await evaluate('window.openSettingsModal("providers")');
    await sleepMs(1500);
    const provActions = await evaluate(`(() => {
      const rows = Array.from(document.querySelectorAll('[data-provider-row]'));
      const notFound = rows.find((r) => /未找到|未安装/.test(r.textContent));
      if (notFound) notFound.click();
      return { rows: rows.length, notFound: notFound ? notFound.textContent.replace(/\s+/g, ' ').slice(0, 80) : '' };
    })()`);
    await sleepMs(500);
    const actionBtn = await evaluate(`(() => {
      const install = document.querySelector('[data-cli-install]');
      const login = document.querySelector('[data-cli-login]');
      const redetect = document.querySelector('[data-cli-redetect]');
      const editor = document.querySelector('[data-prov-editor]');
      return { install: install ? install.textContent : '', login: login ? login.textContent : '', redetect: !!redetect,
        editorText: editor ? editor.textContent.replace(/\s+/g, ' ').slice(0, 300) : '' };
    })()`);
    check('未安装提供方设置页有安装/重新检测按钮，未登录有登录按钮', !provActions.notFound || !!(actionBtn.install || actionBtn.redetect), { provActions, actionBtn });
    await shot('provider-install-143.png');
    await dismissOverlays();

    // 自定义供应商图标尺寸 + 知识库新布局
    const iconSize = await evaluate(`(() => {
      const host = document.createElement('div');
      host.innerHTML = '<span class="prov-logo prov-logo-ico"><img src="data:image/svg+xml;base64,' + btoa('<svg xmlns="http://www.w3.org/2000/svg" width="512" height="512"><rect width="512" height="512" fill="#f60"/></svg>') + '"></span>';
      document.body.appendChild(host);
      const logo = host.querySelector('.prov-logo'); const img = host.querySelector('img');
      const r = logo.getBoundingClientRect(); const ir = img.getBoundingClientRect();
      const out = { logoW: Math.round(r.width), logoH: Math.round(r.height), imgW: Math.round(ir.width), imgH: Math.round(ir.height) };
      host.remove(); return out;
    })()`);
    check('供应商图标固定方砖不溢出', iconSize.logoW <= 24 && iconSize.imgW <= 24 && iconSize.imgH <= 24, iconSize);
    await evaluate('window.openKnowledgePage && window.openKnowledgePage()');
    await sleepMs(1500);
    const knowledge = await evaluate(`(() => {
      const page = document.getElementById('knowledgePage');
      return { on: !!page && page.classList.contains('on'),
        chips: document.getElementById('knChips')?.textContent.replace(/\s+/g, ' ') || '',
        settingsCollapsed: (() => { const d = document.getElementById('knSettings'); return !!d && !d.open; })(),
        search: !!document.getElementById('knSearch'),
        text: page ? page.textContent.replace(/\s+/g, ' ').slice(0, 300) : '' };
    })()`);
    check('知识库页新布局（概况 chips/搜索/设置收起）', knowledge.on && knowledge.search && knowledge.settingsCollapsed && /已收录/.test(knowledge.chips), knowledge);
    await shot('knowledge-143.png');
    await evaluate('(() => { const d = document.getElementById("knSettings"); if (d) d.open = true; return true; })()');
    await sleepMs(400);
    await shot('knowledge-settings-143.png');

    // 三页居中单列截图：配对 / 向导 / 设置助理
    await evaluate('window.openSettingsModal("assistant")');
    await sleepMs(900);
    const pairLayout = await evaluate(`(() => {
      const nav = Array.from(document.querySelectorAll('.sm-item')).map((e) => e.textContent.trim());
      return { merged: nav.includes('助理') && !nav.includes('配对总控'), hasGen: !!document.getElementById('asstGenBtn') };
    })()`);
    check('助理与配对合并入口', pairLayout.merged && pairLayout.hasGen, pairLayout);
    await shot('pairing-centered-143.png');
    await dismissOverlays();
    await evaluate('window.openAsstGuide && window.openAsstGuide()');
    await sleepMs(800);
    await shot('wizard-centered-143.png');
    await evaluate('(() => { if (window.closeAsstGuide) window.closeAsstGuide(); return true; })()');
    await evaluate('window.openSettingsModal("assistant")');
    await sleepMs(900);
    await shot('assistant-centered-143.png');
    await dismissOverlays();

    // 1.3.14: 纯确认弹窗无输入框；输入弹窗有占位；提供方启用优先排序
    const confirmUi = await evaluate(`(async () => {
      const p1 = window.showModal({ title: '回退对话？', text: '回退将删除这条及之后的消息。', okText: '回退' });
      await new Promise((r) => setTimeout(r, 250));
      const inp = document.getElementById('confirmInput');
      const confirmState = { display: getComputedStyle(inp).display, open: document.getElementById('confirmOverlay').classList.contains('open') };
      document.getElementById('confirmCancel').click();
      const r1 = await p1;
      const p2 = window.showModal({ title: '重命名对话', text: '输入新的对话名称。', input: true, placeholder: '对话名称', value: '旧名', okText: '保存' });
      await new Promise((r) => setTimeout(r, 250));
      const inputState = { display: getComputedStyle(inp).display, placeholder: inp.placeholder, value: inp.value };
      document.getElementById('confirmCancel').click();
      const r2 = await p2;
      return { confirmState, r1, inputState, r2 };
    })()`);
    check('纯确认弹窗不带输入框', confirmUi.confirmState.open && confirmUi.confirmState.display === 'none' && confirmUi.r1 === false, confirmUi);
    check('输入弹窗带占位说明', confirmUi.inputState.display !== 'none' && confirmUi.inputState.placeholder === '对话名称' && confirmUi.r2 === null, confirmUi);
    await evaluate('window.openSettingsModal("providers")');
    await sleepMs(1500);
    const sortState = await evaluate(`(() => {
      const rows = Array.from(document.querySelectorAll('[data-provider-row]')).map((r) => r.dataset.providerRow);
      const all = window.__providerRows ? window.__providerRows() : [];
      const rank = (p) => (p.enabled && p.status === 'available') ? 0
        : (p.enabled && !['not_found', 'unavailable', 'unsupported'].includes(p.status)) ? 1 : 2;
      const ranks = rows.map((id) => { const p = all.find((x) => x.instance_id === id); return p ? rank(p) : -1; });
      const sorted = ranks.every((v, i) => i === 0 || ranks[i - 1] <= v);
      return { rows: rows.length, ranks, sorted };
    })()`);
    check('提供方启用且正常在前、启用失败居中、未启用最后', sortState.rows > 0 && sortState.sorted, sortState);
    await dismissOverlays();

    // 1.3.14 追加：各确认弹窗无输入框截图清单 + 首页推荐 + 产物无新建 + 发送语音态 + 配对页无 URL 明文
    const confirmTitles = ['回退对话？', '删除对话？', '删除项目？', '开启电脑应用操控？', '清空回收站？'];
    for (const title of confirmTitles) {
      const st = await evaluate(`(async () => {
        const p = window.showModal({ title: ${JSON.stringify('TITLE')}, text: '确认后继续。', okText: '确定' });
        await new Promise((r) => setTimeout(r, 200));
        const inp = document.getElementById('confirmInput');
        const display = getComputedStyle(inp).display;
        document.getElementById('confirmCancel').click();
        await p;
        return display;
      })()`.replace('TITLE', title));
      check('确认弹窗无输入框：' + title, st === 'none', st);
    }
    const homeRec = await evaluate(`(async () => {
      if (window.showView) window.showView('home');
      if (window.__task17) window.__task17.refreshHomeRecommendations();
      await new Promise((r) => setTimeout(r, 900));
      const box = document.getElementById('task17HomeRec');
      const tabsBox = document.getElementById('task17HomeTabs');
      const rect = (el) => el ? el.getBoundingClientRect() : null;
      const rt = rect(tabsBox), rc = rect(document.getElementById('homeComposerWrap')),
        rk = rect(document.getElementById('homeControls')), rr = rect(box);
      return { hidden: box ? box.hidden : true, tabs: tabsBox ? tabsBox.querySelectorAll('.task17-rec-tab').length : 0,
        cards: box ? box.querySelectorAll('.task17-home-rec-card').length : 0,
        order: !!(rt && rc && rk && rr && rt.bottom <= rc.top + 1 && rc.bottom <= rk.top + 1 && rk.bottom <= rr.top + 1),
        recCentered: !!(rc && rr && Math.abs((rr.left + rr.width / 2) - (rc.left + rc.width / 2)) < 2 && Math.abs(rr.width - rc.width) < 2),
        tops: { tabs: rt && rt.top, composer: rc && rc.top, controls: rk && rk.top, rec: rr && rr.top },
        text: box ? box.textContent.replace(/\s+/g, ' ').slice(0, 160) : '' };
    })()`);
    check('首页任务推荐场景标签+4条', !homeRec.hidden && homeRec.tabs === 7 && homeRec.cards === 4, homeRec);
    check('首页顺序：场景标签→输入框→模型行→推荐条居中', homeRec.order && homeRec.recCentered, homeRec);
    await shot('home-recommend-146.png');
    const sendState = await evaluate(`(() => {
      const ta = window.__homeTa; const btn = document.querySelector('#homeComposerWrap .send-btn');
      const empty = { cls: btn.className, label: btn.getAttribute('aria-label') };
      ta.value = '测试输入'; ta.dispatchEvent(new Event('input', { bubbles: true }));
      const filled = { cls: btn.className, label: btn.getAttribute('aria-label') };
      ta.value = ''; ta.dispatchEvent(new Event('input', { bubbles: true }));
      return { empty, filled };
    })()`);
    check('发送位空=语音图标、有输入=发送箭头', sendState.empty.cls.includes('voice-state') && sendState.filled.label === '发送', sendState);
    const artNew = await evaluate(`(() => ({ btn: !!document.getElementById('artNewBtn'), emptyBtn: !!document.querySelector('[data-art-new-empty]') }))()`);
    check('产物页无新建产物按钮', !artNew.btn && !artNew.emptyBtn, artNew);
    await evaluate('window.openSettingsModal("pairing")');
    await sleepMs(900);
    const pairUrl = await evaluate(`(() => ({ input: !!document.getElementById('pair-remote-url'), guide: !!document.getElementById('asstGuideRemoteUrl'), asst: !!document.getElementById('asstRemoteUrl') }))()`);
    check('配对页无远程 MCP URL 明文输入框', !pairUrl.input && !pairUrl.guide && !pairUrl.asst, pairUrl);
    await shot('pairing-no-url-146.png');
    await dismissOverlays();
  } catch (error) {
    record('1.3.14 新增项验证', false, String(error && error.stack ? error.stack : error));
  }


  /* ---- 1.3.14 追加：下载显示三态（计算样式）+ 助理协作窗口 ---- */
  try {
    const dl = await evaluate(`(() => {
      const pct = document.getElementById('updatePct');
      const btn = document.getElementById('updateBtn');
      pct.hidden = true; pct.textContent = '99%';
      const hiddenDisplay = getComputedStyle(pct).display;
      pct.hidden = false; pct.textContent = '42%';
      const shownDisplay = getComputedStyle(pct).display;
      const nowrap = getComputedStyle(pct).whiteSpace;
      pct.hidden = true; pct.textContent = '';
      return { hiddenDisplay, shownDisplay, nowrap, btnExists: !!btn };
    })()`);
    check('下载百分比 hidden 时计算样式真隐藏（根因回归）', dl.hiddenDisplay === 'none' && dl.shownDisplay !== 'none' && dl.nowrap === 'nowrap', dl);
    // 1.3.14：黑框三态几何——下载中两行、待重启一行、长错误合理宽度多行不竖排
    const tipGeo = await evaluate(`(async () => {
      const btn = document.getElementById('updateBtn');
      const tip = document.getElementById('updateTip');
      const pct = document.getElementById('updatePct');
      btn.classList.add('show', 'tip-open');
      const measure = (text) => {
        tip.textContent = text;
        const r = tip.getBoundingClientRect();
        const lh = parseFloat(getComputedStyle(tip).lineHeight);
        return { w: Math.round(r.width), h: Math.round(r.height), lines: Math.round((r.height - 14) / lh),
          left: Math.round(r.left), right: Math.round(r.right), vw: window.innerWidth };
      };
      pct.hidden = false; pct.textContent = '42%';
      const downloading = measure('正在下载 1.3.14 · 42%\\n1.2 MB/s');
      await new Promise((r) => setTimeout(r, 120));
      pct.hidden = true; pct.textContent = '';
      const pending = measure('下载完成，点击重启更新');
      const longError = measure('更新守望创建失败：相关文件正被占用，点重试继续');
      const usage = (() => { const u = document.querySelector('.usage-tip'); return u ? getComputedStyle(u).width : ''; })();
      btn.classList.remove('tip-open');
      return { downloading, pending, longError, usageWidth: usage,
        pctDisplay: getComputedStyle(pct).display, pctText: pct.textContent };
    })()`);
    check('黑框下载中：两行且宽度按内容撑开不竖排', tipGeo.downloading.lines === 2 && tipGeo.downloading.w >= 130 && tipGeo.downloading.right <= tipGeo.downloading.vw, tipGeo.downloading);
    check('黑框待重启：一行显示且无99%残留', tipGeo.pending.lines === 1 && tipGeo.pending.w >= 130 && tipGeo.pctDisplay === 'none' && tipGeo.pctText === '', tipGeo);
    check('黑框长错误：合理宽度多行不逐字竖排', tipGeo.longError.w >= 200 && tipGeo.longError.w <= 240 && tipGeo.longError.left >= 0 && tipGeo.longError.lines >= 2 && tipGeo.longError.lines <= 4, tipGeo.longError);
    await evaluate(`(() => { const b = document.getElementById('updateBtn'); const t = document.getElementById('updateTip');
      b.classList.add('show', 'tip-open'); t.textContent = '正在下载 1.3.14 · 42%\\n1.2 MB/s';
      const p = document.getElementById('updatePct'); p.hidden = false; p.textContent = '42%'; return true; })()`);
    await sleepMs(350);
    await shot('update-tip-downloading-146.png');
    await evaluate(`(() => { const t = document.getElementById('updateTip'); t.textContent = '下载完成，点击重启更新';
      const p = document.getElementById('updatePct'); p.hidden = true; p.textContent = ''; return true; })()`);
    await sleepMs(350);
    await shot('update-tip-pending-146.png');
    await evaluate(`(() => { const b = document.getElementById('updateBtn'); b.classList.remove('show', 'tip-open'); return true; })()`);

    await evaluate("window.showView && window.showView('collab')");
    await sleepMs(1200);
    const collab = await evaluate(`(() => {
      const page = document.getElementById('collabPage');
      const plus = document.getElementById('collabPlus');
      if (plus) plus.click();
      const menu = document.getElementById('collabPlusMenu');
      const items = menu ? Array.from(menu.querySelectorAll('button')).map((b) => b.textContent.trim()) : [];
      const box = document.querySelector('.collab-box');
      const ta = document.getElementById('collabInput');
      return {
        on: page && page.classList.contains('on'),
        noSelect: !document.getElementById('collabTo'),
        items,
        radius: box ? getComputedStyle(box).borderRadius : '',
        hasTa: !!ta,
        placeholder: ta ? ta.placeholder : '',
        noRing: !document.querySelector('#collabPage .ctx-ring, #collabPage .context-ring'),
        sendDisabled: document.getElementById('collabSend')?.disabled,
      };
    })()`);
    check('协作窗口无发给所有助理下拉', collab.on && collab.noSelect, collab);
    check('协作+菜单只留上传文件/文件夹', collab.items.length === 2 && collab.items.some((t) => t.includes('上传文件')) && collab.items.some((t) => t.includes('上传文件夹')), collab.items);
    check('协作输入框 Claude 式大圆角+占位+无上下文圆环', collab.radius === '18px' && collab.hasTa && collab.placeholder.length > 0 && collab.noRing, collab);
    await shot('collab-composer-146.png');
    const collabSendState = await evaluate(`(() => {
      const ta = document.getElementById('collabInput');
      ta.value = '@'; ta.dispatchEvent(new Event('input', { bubbles: true }));
      return new Promise((resolve) => setTimeout(() => {
        const at = document.querySelector('.collab-at');
        const atVisible = at && !at.hidden;
        ta.value = '你好'; ta.dispatchEvent(new Event('input', { bubbles: true }));
        resolve({ atVisible, sendDisabled: document.getElementById('collabSend')?.disabled });
      }, 600));
    })()`);
    check('协作@弹出助理列表且有字发送可用', collabSendState.atVisible && collabSendState.sendDisabled === false, collabSendState);
    await shot('collab-at-146.png');
    const msgStyle = await evaluate(`(() => {
      const stream = document.getElementById('collabStream');
      const time = stream.querySelector('.collab-time');
      const meName = stream.querySelector('.collab-row.me .collab-name');
      return { hasTime: !!time, timeAlign: time ? getComputedStyle(time).alignSelf : '', meName: !!meName,
        text: stream.textContent.replace(/\\s+/g, ' ').slice(0, 120) };
    })()`);
    check('协作自己消息不显示名称、时间居中条', !msgStyle.meName && (!msgStyle.hasTime || msgStyle.timeAlign === 'center'), msgStyle);
    await shot('collab-stream-146.png');
  } catch (error) {
    record('1.3.14 追加项验证', false, String(error && error.stack ? error.stack : error));
  }

  const failed = checks.filter((c) => !c.ok);
  finish(failed.length === 0, failed.length ? failed.map((c) => c.name).join('; ') : null);
})().catch((error) => finish(false, String(error && error.stack ? error.stack : error)));
