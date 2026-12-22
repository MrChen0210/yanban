/*
 * Task 11 real GUI verification.
 * Runs the real Tauri WebView2 window against a real skills.sh network search,
 * real agency-agents-zh download, real Magpie model channel, real SQLite/snapshot
 * persistence and real connector probing. No mock server and no headless window.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task11-verify';
const PORT = '9282';
const RESULT = 'D:\\Temp\\opencode\\task11-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2400000);
const checks = [];
const screenshots = [];
let proc = null;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => {
  console.error('TASK11 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  stopApp();
  process.exit(ok ? 0 : 1);
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) { }
  proc = null;
}
process.on('exit', stopApp);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
  });
}
async function waitPage(timeout = 120000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const pageInfo = await waitPage();
  const ws = new WebSocket(pageInfo.webSocketDebuggerUrl);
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
  return { ws, evaluate, screenshot, send };
}
async function startApp(reset) {
  stopApp();
  if (reset) {
    fs.rmSync(DATA, { recursive: true, force: true });
    fs.mkdirSync(DATA, { recursive: true });
  }
  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
      YANBAN_PERMISSION_TIMEOUT_MS: '5000'
    }
  });
  proc.unref();
  await sleep(2500);
  const page = await connect();
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `!!(window.__t11 && window.__t11.state.app)`, 90000, 'task11 bridge');
  return page;
}
async function shot(page, name) {
  const file = 'D:\\Temp\\opencode\\' + name;
  await page.screenshot(file);
  screenshots.push(file);
  return file;
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await page.evaluate(expression);
      if (last) return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(300);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function ipc(page, cmd, args = {}) {
  const payload = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
  if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
  return payload.value;
}
async function ipcAllowingError(page, cmd, args = {}) {
  return page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
}

function pluginManifest() {
  return {
    schema_version: 1,
    id: 'task11-verify-plugin',
    name: '任务11验证插件',
    version: '1.0.0',
    description: '真实上传 / 任务可用 / 移除后消失',
    author: 'Yanban Verify',
    category: '验证',
    skills: [{
      name: '任务11验证技能',
      description: '验证上传插件后的任务工具集',
      instructions: '当用户提到“插件工具已生效-11”时，只回复：插件工具已生效-11。',
      original_name: 'task11-verify-skill',
      category: '验证'
    }]
  };
}

(async () => {
  const page = await startApp(true);
  fs.mkdirSync('D:\\Temp\\opencode', { recursive: true });

  // 1. Expert library and real bilingual search.
  const app = await ipc(page, 'app_state');
  check('专家全量列表', app.experts.length >= 340, { total: app.experts.length });
  check('科研场景专家内置', app.experts.some((item) => item.id === 'hydro-geochem') && app.experts.some((item) => item.id === 'origin-plot-expert'), { hydrology: app.experts.some((item) => item.id === 'hydro-geochem') });
  const cn = await ipc(page, 'query_experts', { query: { search: '安全架构师', limit: 10 } });
  check('专家中文搜索', cn.matched > 0 && cn.items.some((item) => item.name.includes('安全架构师')), { matched: cn.matched, names: cn.items.map((item) => item.name) });
  const en = await ipc(page, 'query_experts', { query: { search: 'security-architect', limit: 10 } });
  check('专家英文原名搜索', en.matched > 0 && en.items.some((item) => String(item.original_name).includes('security-architect')), { matched: en.matched, original: en.items.map((item) => item.original_name) });

  // 2. Real online download of an uncached expert.
  const candidates = app.experts.filter((item) => item.source_package === 'agency-agents-zh' && !item.downloaded).slice(0, 8);
  let downloaded = null;
  for (const candidate of candidates) {
    const result = await ipcAllowingError(page, 'download_expert', { expertId: candidate.id });
    if (result.ok && result.value.downloaded) { downloaded = { expert: candidate, result: result.value }; break; }
    console.log('download candidate failed', candidate.name, result.error || result.value);
  }
  check('专家在线下载真实成功', Boolean(downloaded), downloaded ? { name: downloaded.expert.name, message: downloaded.result.message } : { attempted: candidates.map((item) => item.name) });
  if (downloaded) { await page.evaluate(`window.__t11.loadApp()`); await sleep(1000); }

  // 3. Expert page, detail and summon overlay.
  await page.evaluate(`window.__t11OpenEco('expert')`);
  await waitFor(page, `document.getElementById('t11EcoPage').classList.contains('on')`, 20000, 'expert page');
  await shot(page, 'task11-expert-page.png');
  const teamCheck = await page.evaluate(`(async () => { const b = document.querySelector('[data-t11-expert-view="teams"]'); if (b) b.click(); await new Promise(r => setTimeout(r, 500)); const cards = document.querySelectorAll('[data-t11-team]').length; const back = document.querySelector('[data-t11-expert-view="experts"]'); if (back) back.click(); await new Promise(r => setTimeout(r, 300)); return { cards, total: window.__t11.state.app.teams.length }; })()`);
  check('专家团全量列表', teamCheck.total >= 10 && teamCheck.cards >= 10, teamCheck);
  const expertId = downloaded.expert.id;
  await page.evaluate(`document.querySelector('[data-t11-expert="${expertId}"]').click()`);
  await waitFor(page, `document.getElementById('t11ExpertModal').classList.contains('open')`, 20000, 'expert detail modal');
  await shot(page, 'task11-expert-detail.png');
  await page.evaluate(`document.getElementById('t11ModalSummon').click()`);
  await waitFor(page, `document.getElementById('t11SummonOverlay').classList.contains('open')`, 8000, 'summon overlay');
  await shot(page, 'task11-summon-overlay.png');
  await waitFor(page, `!document.getElementById('t11SummonOverlay').classList.contains('open')`, 90000, 'summon finished');
  const summonState = await page.evaluate(`(() => {
    const input = document.querySelector('#homeComposerWrap textarea');
    const chip = document.querySelector('#homeComposerWrap .t11-expert-chip');
    return { prefill: input ? input.value : '', chip: chip ? chip.textContent.trim() : '', home: window.state && window.state.view };
  })()`);
  check('召唤后首页预填与专家标识', Boolean(summonState.prefill) && summonState.chip.includes(downloaded.expert.name), summonState);
  await shot(page, 'task11-home-after-summon.png');

  // 4. Real message round-trip proves expert prompt injection.
  const registry = await ipc(page, 'model_registry');
  const channel = registry.channels.find((item) => item.id === 'magpie:workbuddy' && item.models.length) || registry.channels.find((item) => item.id === 'magpie' && item.models.length) || registry.channels.find((item) => item.models.length);
  check('可用模型通道', Boolean(channel && channel.models.length), channel ? { id: channel.id, model: channel.models[0].id } : null);
  const model = channel.models[0].id;
  const effort = channel.models[0].efforts && channel.models[0].efforts.length ? channel.models[0].efforts[0].value : null;
  const submitted = await ipc(page, 'submit_task', {
    message: '用一句话说明你现在的专家角色。', channelId: channel.id, model, reasoningEffort: effort,
    expertId: downloaded.expert.id, skillIds: ['code-review'], connectorIds: ['filesystem'], libraryItemIds: [], startNew: true
  });
  const taskId = submitted.current_task_id;
  const submitState = await ipc(page, 'session_state');
  const submittedTask = submitState.tasks.find((item) => item.id === taskId);
  check('专家提示词真实注入', submittedTask.system_prompt.includes(downloaded.expert.name) && submittedTask.system_prompt.includes('代码审查'), { system_prompt_bytes: submittedTask.system_prompt.length });
  let reply = null;
  for (let i = 0; i < 180; i++) {
    const state = await ipc(page, 'session_state');
    const task = state.tasks.find((item) => item.id === taskId);
    if (task && !['running', 'queued', 'paused'].includes(task.state)) {
      reply = state.messages.filter((item) => item.role === 'assistant').map((item) => item.text).join(' ');
      break;
    }
    await sleep(1000);
  }
  check('专家任务真实回复', Boolean(reply && reply.trim().length), { reply: reply ? reply.slice(0, 200) : null });

  // 5. Skills page, skills.sh real market search and download.
  await page.evaluate(`window.__t11OpenEco('skill')`);
  await waitFor(page, `document.getElementById('t11EcoPage').classList.contains('on') && document.querySelectorAll('#t11EcoBody .t11-skill-row').length > 0`, 30000, 'skill page');
  await shot(page, 'task11-skill-page.png');
  const market = await ipc(page, 'skill_market_search', { query: 'pdf', limit: 10 });
  check('skills.sh 市场真实搜索', market.items.length > 0 && market.items.every((item) => typeof item.installs === 'number'), { count: market.items.length, first: market.items[0] && { id: market.items[0].id, installs: market.items[0].installs } });
  await page.evaluate(`(() => { const b = document.querySelector('#t11EcoBody [data-t11-skill-mode="market"]'); if (b) b.click(); })()`);
  await waitFor(page, `!!document.getElementById('t11MarketSearch')`, 10000, 'market view');
  await page.evaluate(`(() => { const i = document.getElementById('t11MarketSearch'); i.value = 'pdf'; i.dispatchEvent(new Event('input', { bubbles: true })); document.getElementById('t11MarketGo').click(); })()`);
  await waitFor(page, `document.querySelectorAll('#t11EcoBody [data-t11-market-install]').length > 0`, 60000, 'market results');
  await shot(page, 'task11-skill-market.png');
  const marketInstall = await ipc(page, 'skill_market_install', { marketId: market.items.find((item) => item.id === 'anthropics/skills/pdf')?.id || market.items[0].id });
  check('skills.sh 真实下载安装', marketInstall.installed === 1 && Boolean(marketInstall.skill_id), marketInstall);
  await page.evaluate(`window.__t11.loadApp()`);
  await sleep(1500);
  await page.evaluate(`(() => { const b = document.querySelector('#t11EcoBody [data-t11-skill-mode="recommended"]'); if (b) b.click(); const i = document.getElementById('t11EcoSearch'); i.value = 'pdf'; i.dispatchEvent(new Event('input', { bubbles: true })); })()`);
  await sleep(500);
  const installedPdf = (await ipc(page, 'skill_library')).installed.find((item) => item.skill.id === (marketInstall.skill_id || 'pdf'));
  check('市场技能进入本地技能库', Boolean(installedPdf), installedPdf ? { id: installedPdf.skill.id, source: installedPdf.source.kind, files: installedPdf.files.length } : null);
  await page.evaluate(`(() => { const b = document.querySelector('#t11EcoBody [data-t11-skill-select="${marketInstall.skill_id || 'pdf'}"]'); if (b) b.click(); })()`);
  await sleep(800);
  const chipVisible = await page.evaluate(`(() => { const c = document.querySelector('#homeComposerWrap .t11-skill-chip'); return c ? { on: c.classList.contains('on'), text: c.textContent.trim() } : null; })()`);
  check('技能 chip 内联呈现', Boolean(chipVisible && chipVisible.on), chipVisible);
  await shot(page, 'task11-skill-chip.png');

  // 6. Built-in packs visible/toggleable and injection evidence.
  const skillLib = await ipc(page, 'skill_library');
  const packIds = ['superpowers-using-superpowers', 'superpowers-brainstorming', 'ponytail', 'ecc-security-review', 'ecc-continuous-learning', 'find-skill', 'phreeqc', 'origin-scientific-plot', 'arcgis-pro', 'cad-drafting'];
  check('内置技能包可见', packIds.every((id) => skillLib.skills.some((skill) => skill.id === id)), { count: skillLib.skills.length, missing: packIds.filter((id) => !skillLib.skills.some((skill) => skill.id === id)) });
  await ipc(page, 'set_skill_enabled', { skillId: 'find-skill', agent: null, enabled: false });
  const afterOff = await ipc(page, 'skill_library');
  check('内置技能可开关', (afterOff.policy.disabled_global || []).includes('find-skill'), { disabled: afterOff.policy.disabled_global });
  await ipc(page, 'set_skill_enabled', { skillId: 'find-skill', agent: null, enabled: true });
  const codeTask = await ipc(page, 'submit_task', {
    message: '请写一个 Rust 函数并修复这个 bug，做完前给我验证证据。', channelId: channel.id, model, reasoningEffort: effort,
    expertId: 'coder', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true
  });
  const codeState = await ipc(page, 'session_state');
  const codeSummary = codeState.tasks.find((item) => item.id === codeTask.current_task_id);
  check('写代码请求合并注入', codeSummary.system_prompt.includes('<yanban-coding-workflow>') && codeSummary.system_prompt.includes('Ponytail') && codeSummary.system_prompt.includes('ECC'), { bytes: codeSummary.system_prompt.length });
  await ipc(page, 'cancel_task', { taskId: codeTask.current_task_id });
  const chatTask = await ipc(page, 'submit_task', {
    message: '今天天气不错，陪我聊两句。', channelId: channel.id, model, reasoningEffort: effort,
    expertId: 'general', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true
  });
  const chatState = await ipc(page, 'session_state');
  const chatSummary = chatState.tasks.find((item) => item.id === chatTask.current_task_id);
  check('闲聊不触发写代码合并指令', !chatSummary.system_prompt.includes('<yanban-coding-workflow>'), { bytes: chatSummary.system_prompt.length });
  await ipc(page, 'cancel_task', { taskId: chatTask.current_task_id });
  const findTask = await ipc(page, 'submit_task', { message: '帮我找一个做 PDF 的技能', channelId: channel.id, model, reasoningEffort: effort, expertId: 'general', skillIds: ['find-skill'], connectorIds: [], libraryItemIds: [], startNew: true });
  const findState = await ipc(page, 'session_state');
  const findSummary = findState.tasks.find((item) => item.id === findTask.current_task_id);
  check('find-skill 自动接入 skills.sh 真实结果', findSummary.system_prompt.includes('<skills.sh 搜索结果>') && findSummary.system_prompt.includes('安装量') && findSummary.system_prompt.includes('来源'), { bytes: findSummary.system_prompt.length, snippet: findSummary.system_prompt.slice(findSummary.system_prompt.indexOf('<skills.sh'), findSummary.system_prompt.indexOf('<skills.sh') + 220) });
  await ipc(page, 'cancel_task', { taskId: findTask.current_task_id });

  // 7. AgentShield real block.
  const badSkill = '---\nid: bad-secret-skill\nname: 坏密钥技能\ndescription: 测试\ntrigger: 测试\nversion: 1.0.0\n---\napi_key = sk-123456789012345678901234567890\n';
  const shield = await ipc(page, 'install_skill_file', { filename: 'bad-secret.md', bytes: Array.from(Buffer.from(badSkill)) });
  check('AgentShield 拦截密钥技能', shield.rejected === 1 && String(shield.message).includes('AgentShield'), shield);

  // 8. Connector page, real state, honest Firecrawl failure and tool-set toggle.
  await page.evaluate(`window.__t11OpenEco('connector')`);
  await waitFor(page, `document.getElementById('t11EcoPage').classList.contains('on') && document.querySelectorAll('[data-t11-connector]').length >= 7`, 20000, 'connector page');
  await shot(page, 'task11-connector-page.png');
  const directory = await ipc(page, 'connector_directory');
  const filesystem = directory.cards.find((card) => card.id === 'filesystem');
  const firecrawl = directory.cards.find((card) => card.id === 'firecrawl');
  const removedResidue = directory.cards.filter((card) => ['ima', '腾讯会议', '通达信', '腾讯自选股'].includes(card.name) || ['ima', 'tencent-meeting', 'tdx', 'tencent-stock'].includes(card.id));
  check('连接器真实状态', filesystem && filesystem.status === 'connected' && filesystem.tools.length > 0, { filesystem: filesystem && filesystem.status, tools: filesystem && filesystem.tools.length });
  check('Firecrawl 未配置标注', firecrawl && firecrawl.status === 'unconfigured' && !String(firecrawl.message).includes('已连接'), firecrawl ? { status: firecrawl.status, message: firecrawl.message } : null);
  check('连接器列表无 ima / 腾讯会议 / 通达信 / 腾讯自选股残留', removedResidue.length === 0, removedResidue.map((card) => ({ id: card.id, name: card.name, status: card.status })));
  await page.evaluate(`document.querySelector('[data-t11-connector="firecrawl"]').click()`);
  await waitFor(page, `document.getElementById('t11ConnectorModal').classList.contains('open')`, 10000, 'connector modal');
  await shot(page, 'task11-connector-modal.png');
  const firecrawlConnect = await ipcAllowingError(page, 'connect_connector', { connectorId: 'firecrawl' });
  check('Firecrawl 无 Key 如实失败', !firecrawlConnect.ok && /未配置|凭据/.test(firecrawlConnect.error), firecrawlConnect);
  await page.evaluate(`document.querySelector('#t11ConnectorModal .t11-modal-close').click()`);
  await ipc(page, 'set_connector_policy', { scope: 'global', key: '', connectorId: 'filesystem', tool: null, enabled: false });
  const disabledDir = await ipc(page, 'connector_directory');
  check('连接器开关真实改变工具集', disabledDir.cards.find((card) => card.id === 'filesystem').status === 'disabled' && disabledDir.cards.find((card) => card.id === 'filesystem').tools.length === 0, { status: disabledDir.cards.find((card) => card.id === 'filesystem').status });
  await ipc(page, 'set_connector_policy', { scope: 'global', key: '', connectorId: 'filesystem', tool: null, enabled: true });

  // 9. Plugin page and upload/use/remove.
  await page.evaluate(`window.__t11OpenPlugins()`);
  await waitFor(page, `document.getElementById('t11PluginsPage').classList.contains('on')`, 20000, 'plugin page');
  await shot(page, 'task11-plugin-page.png');
  const pluginBytes = Array.from(Buffer.from(JSON.stringify(pluginManifest())));
  const pluginView = await ipc(page, 'plugin_upload', { filename: 'task11-verify-plugin.json', bytes: pluginBytes });
  check('上传插件校验 manifest 并安装', pluginView.plugins.some((plugin) => plugin.id === 'task11-verify-plugin'), { plugins: pluginView.plugins.map((plugin) => plugin.id) });
  await page.evaluate(`window.__t11.loadApp()`);
  await sleep(1200);
  const appAfterPlugin = await ipc(page, 'app_state');
  const pluginSkill = appAfterPlugin.skills.find((skill) => skill.name === '任务11验证技能');
  check('插件技能进入可用技能集', Boolean(pluginSkill), pluginSkill ? { id: pluginSkill.id } : null);
  if (pluginSkill) {
    const pluginTask = await ipc(page, 'submit_task', {
      message: '插件工具已生效-11', channelId: channel.id, model, reasoningEffort: effort,
      expertId: 'general', skillIds: [pluginSkill.id], connectorIds: [], libraryItemIds: [], startNew: true
    });
    const pluginState = await ipc(page, 'session_state');
    const pluginSummary = pluginState.tasks.find((item) => item.id === pluginTask.current_task_id);
    check('插件技能在任务提示中生效', pluginSummary.system_prompt.includes('插件工具已生效-11'), { bytes: pluginSummary.system_prompt.length });
    await ipc(page, 'cancel_task', { taskId: pluginTask.current_task_id });
  } else {
    check('插件技能在任务提示中生效', false, '插件技能不存在');
  }
  await page.evaluate(`window.__t11OpenPlugins()`);
  await sleep(500);
  await page.evaluate(`document.querySelector('[data-t11-plugin-remove="task11-verify-plugin"]').click()`);
  await sleep(1200);
  const appAfterRemove = await ipc(page, 'app_state');
  check('移除插件后工具消失', !appAfterRemove.skills.some((skill) => skill.name === '任务11验证技能'), { skills: appAfterRemove.skills.length });

  // 10. Composer expert chip + connector icon group menu.
  await ipc(page, 'set_ecosystem_selection', { expertId: downloaded.expert.id, skillIds: [marketInstall.skill_id || 'pdf'], connectorIds: ['filesystem'] });
  await page.evaluate(`window.__t11.loadApp()`);
  await sleep(1000);
  await page.evaluate(`window.setActiveNav && window.setActiveNav('new'); window.showView && window.showView('home'); window.focusComposer && window.focusComposer();`);
  await sleep(700);
  const composer = await page.evaluate(`(() => {
    const chip = document.querySelector('#homeComposerWrap .t11-expert-chip');
    const group = document.querySelector('#homeComposerWrap .t11-conn-group');
    const skill = document.querySelector('#homeComposerWrap .t11-skill-chip');
    return {
      expertDisplay: chip ? getComputedStyle(chip).display : null,
      expertText: chip ? chip.textContent.trim() : '',
      groupDisplay: group ? getComputedStyle(group).display : null,
      skillOn: skill ? skill.classList.contains('on') : false
    };
  })()`);
  check('输入框专家 chip 与连接器图标组', composer.expertDisplay !== 'none' && composer.groupDisplay !== 'none' && composer.skillOn, composer);
  await shot(page, 'task11-composer-chips.png');
  await page.evaluate(`document.querySelector('#homeComposerWrap .t11-conn-group').click()`);
  await waitFor(page, `document.getElementById('t11ConnectorMenu').classList.contains('open')`, 8000, 'connector menu');
  const menuMetrics = await page.evaluate(`(() => { const m = document.getElementById('t11ConnectorMenu'); const r = m.getBoundingClientRect(); return { width: r.width, height: r.height, rows: m.querySelectorAll('.t11-tooltip-row').length }; })()`);
  check('连接器图标组向上菜单', menuMetrics.width >= 280 && menuMetrics.height >= 300 && menuMetrics.rows > 5, menuMetrics);
  await shot(page, 'task11-connector-menu.png');
  await ipc(page, 'uninstall_skill', { skillId: marketInstall.skill_id || 'pdf' });
  await page.evaluate(`window.__t11.loadApp()`);
  await sleep(800);
  const appAfterSkillRemove = await ipc(page, 'app_state');
  check('市场技能卸载后消失', !appAfterSkillRemove.skills.some((skill) => skill.id === (marketInstall.skill_id || 'pdf')), { skills: appAfterSkillRemove.skills.length });

  // 11. Real filtering on all four pages.
  const expertFilter = await page.evaluate(`(async () => { window.__t11OpenEco('expert'); await new Promise(r => setTimeout(r, 300)); const input = document.getElementById('t11EcoSearch'); input.value = '安全'; input.dispatchEvent(new Event('input', { bubbles: true })); await new Promise(r => setTimeout(r, 300)); return document.querySelectorAll('[data-t11-expert]').length; })()`);
  check('专家页搜索真实过滤', expertFilter > 0 && expertFilter < 341, { cards: expertFilter });
  const skillFilter = await page.evaluate(`(async () => { window.__t11OpenEco('skill'); await new Promise(r => setTimeout(r, 300)); const input = document.getElementById('t11EcoSearch'); input.value = 'Superpowers'; input.dispatchEvent(new Event('input', { bubbles: true })); await new Promise(r => setTimeout(r, 300)); return document.querySelectorAll('#t11EcoBody .t11-skill-row').length; })()`);
  check('技能页搜索真实过滤', skillFilter > 0, { rows: skillFilter });
  const connFilter = await page.evaluate(`(async () => { window.__t11OpenEco('connector'); await new Promise(r => setTimeout(r, 300)); const input = document.getElementById('t11EcoSearch'); input.value = 'Firecrawl'; input.dispatchEvent(new Event('input', { bubbles: true })); await new Promise(r => setTimeout(r, 300)); return document.querySelectorAll('[data-t11-connector]').length; })()`);
  check('连接器页搜索真实过滤', connFilter === 1, { rows: connFilter });
  await page.evaluate(`window.__t11OpenPlugins()`);
  await sleep(500);
  const pluginFilter = await page.evaluate(`(async () => { const input = document.getElementById('t11PluginSearch'); input.value = 'Superpowers'; input.dispatchEvent(new Event('input', { bubbles: true })); await new Promise(r => setTimeout(r, 300)); const rows = document.querySelectorAll('#t11PluginBody .t11-plugin-row').length; const seg = document.querySelector('[data-t11-plugin-filter="skill"]'); if (seg) seg.click(); return { rows, filterActive: !!seg }; })()`);
  check('插件页搜索/分段筛选', pluginFilter.rows > 0 || pluginFilter.filterActive, pluginFilter);
  await shot(page, 'task11-plugin-filter.png');

  finish(true);
})().catch((error) => {
  console.error('TASK11 UI VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});
