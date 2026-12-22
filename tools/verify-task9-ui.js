/*
 * Task 9 rework GUI verification.
 * Real Tauri WebView2 window over CDP:
 *  - model onboarding custom provider entries
 *  - full-field custom provider form from settings (Magpie real endpoint)
 *  - local real HTTP Anthropic-shape protocol simulator through the adapter
 *  - model picker left rail + a real message round-trip
 *  - two real yanban-assistant MCP clients proving mutual exclusion
 * Screenshots and result JSON go to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const ASSIST = path.join(ROOT, 'target', 'debug', 'yanban-assistant.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task9-verify';
const MCPHOME = 'D:\\Temp\\opencode\\yanban-task9-mcp';
const PORT = '9251';
const SIM_PORT = 34321;
const RESULT = 'D:\\Temp\\opencode\\task9-verify-result.json';
const REQUEST_LOG = 'D:\\Temp\\opencode\\task9-protocol-requests.jsonl';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const watchdog = setTimeout(() => {
  console.error('TASK9 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApps();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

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
function killApps() {
  for (const name of ['yanban-desktop.exe', 'yanban-assistant.exe', 'yanban-relay.exe']) {
    try { execSync('taskkill /IM ' + name + ' /T /F', { stdio: 'ignore' }); } catch (error) { }
  }
}
process.on('exit', () => { try { killApps(); } catch (error) { } });
process.on('SIGINT', () => { killApps(); process.exit(130); });
process.on('SIGTERM', () => { killApps(); process.exit(143); });
function assert(condition, message, detail) {
  if (!condition) throw new Error(message + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
}
async function waitPage(timeoutMs = 60000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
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
  return { ws, evaluate, screenshot };
}
class McpClient {
  constructor(home) {
    this.home = home;
    this.child = spawn(ASSIST, [], { env: { ...process.env, YANBAN_MCP_HOME: home }, stdio: ['pipe', 'pipe', 'ignore'] });
    this.buffer = '';
    this.nextId = 0;
    this.pending = new Map();
    this.child.stdout.on('data', (chunk) => {
      this.buffer += chunk.toString('utf8');
      let index;
      while ((index = this.buffer.indexOf('\n')) >= 0) {
        const line = this.buffer.slice(0, index).trim();
        this.buffer = this.buffer.slice(index + 1);
        if (!line) continue;
        let message;
        try { message = JSON.parse(line); } catch (error) { continue; }
        if (message.id && this.pending.has(message.id)) {
          const waiter = this.pending.get(message.id);
          this.pending.delete(message.id);
          waiter.resolve(message);
        }
      }
    });
  }
  request(method, params = {}, timeoutMs = 30000) {
    return new Promise((resolve, reject) => {
      const id = ++this.nextId;
      const timer = setTimeout(() => { this.pending.delete(id); reject(new Error('MCP timeout: ' + method)); }, timeoutMs);
      this.pending.set(id, {
        resolve: (message) => { clearTimeout(timer); resolve(message); },
        reject: (error) => { clearTimeout(timer); reject(error); }
      });
      this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
    });
  }
  notify(method, params = {}) { this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', method, params }) + '\n'); }
  async initialize() {
    const reply = await this.request('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'task9-verify', version: '1' } });
    this.notify('notifications/initialized');
    return reply;
  }
  async tool(name, args = {}, timeoutMs = 45000) {
    const response = await this.request('tools/call', { name, arguments: args }, timeoutMs);
    const result = response.result || {};
    const text = result.content && result.content[0] ? result.content[0].text : JSON.stringify(result);
    let parsed = null;
    try { parsed = JSON.parse(text); } catch (error) { parsed = null; }
    return { isError: !!result.isError, text, parsed, raw: result };
  }
  stop() { try { this.child.stdin.end(); } catch (error) { } try { this.child.kill(); } catch (error) { } }
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await page.evaluate(expression);
      if (last) return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(250);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
function startProtocolSimulator() {
  try { fs.rmSync(REQUEST_LOG, { force: true }); } catch (error) { }
  const server = http.createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      fs.appendFileSync(REQUEST_LOG, JSON.stringify({ at: Date.now(), method: req.method, path: req.url, headers: { 'x-api-key': req.headers['x-api-key'] ? 'present' : 'absent', 'anthropic-version': req.headers['anthropic-version'] || '' }, body }) + '\n');
      const send = (status, payload, type = 'application/json') => {
        res.writeHead(status, { 'content-type': type, 'access-control-allow-origin': '*' });
        res.end(typeof payload === 'string' ? payload : JSON.stringify(payload));
      };
      if (req.method === 'GET' && req.url === '/v1/models') {
        send(200, { data: [{ id: 'claude-sim', display_name: 'Claude Sim', type: 'model' }], has_more: false });
        return;
      }
      if (req.method === 'POST' && req.url === '/v1/messages') {
        let parsed = {};
        try { parsed = JSON.parse(body || '{}'); } catch (error) { }
        if (parsed.stream) {
          const events = [
            ['message_start', { type: 'message_start', message: { id: 'msg_sim', type: 'message', role: 'assistant', usage: { input_tokens: 6, output_tokens: 0 } } }],
            ['content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'text', text: '' } }],
            ['content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: '协议模拟回复通过' } }],
            ['content_block_stop', { type: 'content_block_stop', index: 0 }],
            ['message_delta', { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 8 } }],
            ['message_stop', { type: 'message_stop' }]
          ];
          res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
          for (const [event, payload] of events) res.write('event: ' + event + '\ndata: ' + JSON.stringify(payload) + '\n\n');
          res.end();
        } else {
          send(200, { id: 'msg_sim', type: 'message', role: 'assistant', content: [{ type: 'text', text: 'OK' }], stop_reason: 'end_turn', usage: { input_tokens: 6, output_tokens: 2 } });
        }
        return;
      }
      send(404, { error: { type: 'not_found', message: 'unknown path' } });
    });
  });
  return new Promise((resolve) => server.listen(SIM_PORT, '127.0.0.1', () => resolve(server)));
}
async function submit(page, text) {
  return page.evaluate(`(() => {
    const area = document.querySelector('#homeComposerWrap textarea') || document.querySelector('#dockComposerWrap textarea');
    if (!area) return { error: 'composer missing' };
    area.value = ${JSON.stringify(text)};
    area.dispatchEvent(new Event('input', { bubbles: true }));
    area.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    return { clicked: true };
  })()`);
}
async function waitDone(page, timeoutMs = 240000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const state = await page.evaluate(`window.__TAURI__.core.invoke('session_state')`);
    const task = state.tasks.find((item) => item.id === state.current_task_id);
    if (task && task.state !== 'running' && task.state !== 'queued') return state;
    await sleep(400);
  }
  throw new Error('task did not finish');
}
async function customFormFill(page, fields) {
  await page.evaluate(`(() => {
    const set = (id, value) => { const el = document.getElementById(id); if (!el) throw new Error('missing ' + id); el.value = value; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); };
    set('cpName', ${JSON.stringify(fields.name)});
    set('cpId', ${JSON.stringify(fields.id || '')});
    set('cpBase', ${JSON.stringify(fields.base)});
    set('cpTrial', ${JSON.stringify(fields.trial || '')});
    set('cpKeyName', ${JSON.stringify(fields.keyName || '')});
    set('cpModels', ${JSON.stringify(fields.models || '')});
    const adv = document.getElementById('cpAdvanced'); if (adv) adv.open = true;
    if (${JSON.stringify(fields.protocol || '')}) {
      const button = document.querySelector('[data-cp-protocol="' + ${JSON.stringify(fields.protocol || '')} + '"]');
      if (button) button.click();
    }
    return true;
  })()`);
}
async function clickAndWaitDetected(page) {
  await page.evaluate(`document.getElementById('cpDetect').click()`);
  await waitFor(page, `document.getElementById('cpDetectStatus').textContent.indexOf('检测成功') >= 0`, 120000, 'protocol detection');
  return page.evaluate(`document.getElementById('cpDetectStatus').textContent`);
}
(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.rmSync(MCPHOME, { recursive: true, force: true });
  fs.rmSync('D:\\Temp\\opencode\\no-update.json', { force: true });
  const simulator = await startProtocolSimulator();
  const screenshots = [];
  const checks = [];
  const check = (name, truth, detail) => {
    assert(truth, name, detail);
    checks.push({ name, ok: true, detail });
  };
  const shot = async (page, name) => {
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };
  let muse = null;
  let dot = null;
  killApps();
  await sleep(700);
  const proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json'
    }
  });
  proc.unref();
  const page = await connect();
  try {
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 120000, 'tauri core');
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 240000, 'catalog ready');
    const ipc = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)})`);

    // ---------- onboarding: model step entries ----------
    const loginWasOpen = await page.evaluate(`document.querySelector('#loginOverlay').classList.contains('open')`);
    const loginEntry = await page.evaluate(`!!document.getElementById('loginClose')`);
    check('first-run login entry exists in the real GUI', loginEntry === true, { loginOverlayOpenAtBoot: loginWasOpen });
    await page.evaluate(`document.getElementById('loginClose').click()`);
    await waitFor(page, `document.getElementById('asstGuideOverlay').classList.contains('open')`, 30000, 'assistant guide');
    await page.evaluate(`document.getElementById('asstGuideNext').click()`);
    await waitFor(page, `document.getElementById('setupOverlay').classList.contains('open') && !!document.querySelector('[data-setup-custom]')`, 30000, 'model onboarding list');
    const setupRows = await page.evaluate(`document.querySelector('#setupBody').innerText`);
    check('model onboarding shows + 自定义供应商 and 自选提供方 entries', setupRows.includes('自定义供应商') && setupRows.includes('自选提供方'), setupRows.slice(0, 500));
    await shot(page, 'task9-model-onboarding.png');
    await page.evaluate(`document.querySelector('[data-setup-custom]').click()`);
    await waitFor(page, `document.getElementById('cpOverlay').classList.contains('show')`, 30000, 'onboarding custom provider form');
    await customFormFill(page, { name: '引导添加 Magpie', id: 'onboarding-magpie', base: 'http://127.0.0.1:3425/v1', trial: 'workbuddy/deepseek-v4.1-flash', keyName: '引导密钥', models: '' });
    await clickAndWaitDetected(page);
    await page.evaluate(`document.getElementById('cpFetchModels').click()`);
    await waitFor(page, `document.getElementById('cpModelStatus').textContent.indexOf('个模型') >= 0`, 60000, 'onboarding models fetched');
    await page.evaluate(`document.getElementById('cpTestModels').click()`);
    await waitFor(page, `document.querySelectorAll('#cpModelResults .cp-detect-row.ok').length >= 1`, 120000, 'onboarding model probe');
    await page.evaluate(`document.getElementById('cpSave').click()`);
    await waitFor(page, `!document.getElementById('cpOverlay').classList.contains('show')`, 60000, 'onboarding custom provider saved');
    await waitFor(page, `document.getElementById('setupFinish').disabled === false`, 30000, 'onboarding finish enabled by custom provider');
    const onboardingCatalog = await ipc('model_catalog');
    const onboardingChannel = onboardingCatalog.channels.find((channel) => channel.id === 'onboarding-magpie');
    check('onboarding custom provider counts as at least one usable provider and enters the catalogue', onboardingChannel && onboardingChannel.usable && onboardingChannel.models.length === 2, onboardingChannel && { usable: onboardingChannel.usable, models: onboardingChannel.models.map((m) => m.model_id) });
    await shot(page, 'task9-onboarding-custom-saved.png');
    await page.evaluate(`document.getElementById('setupFinish').click()`);
    await waitFor(page, `!document.getElementById('setupOverlay').classList.contains('open')`, 30000, 'onboarding finished');

    // ---------- settings full-field custom provider with real Magpie ----------
    await page.evaluate(`window.openSettingsModal('providers')`);
    await waitFor(page, `!!document.querySelector('[data-prov-custom]')`, 60000, 'settings provider page');
    await page.evaluate(`document.querySelector('[data-prov-custom]').click()`);
    await waitFor(page, `document.getElementById('cpOverlay').classList.contains('show')`, 30000, 'settings custom provider form');
    await customFormFill(page, { name: '设置添加 Magpie', id: 'settings-magpie', base: 'http://127.0.0.1:3425/v1', trial: 'workbuddy/deepseek-v4.1-flash', keyName: '本机密钥名称', models: '' });
    await clickAndWaitDetected(page);
    await page.evaluate(`document.getElementById('cpFetchModels').click()`);
    await waitFor(page, `document.getElementById('cpModelStatus').textContent.indexOf('个模型') >= 0`, 60000, 'settings models fetched');
    await page.evaluate(`document.getElementById('cpTestModels').click()`);
    await waitFor(page, `document.querySelectorAll('#cpModelResults .cp-detect-row').length >= 2`, 300000, 'settings per-model probe');
    const perModelRows = await page.evaluate(`[...document.querySelectorAll('#cpModelResults .cp-detect-row')].map((row) => ({ ok: row.classList.contains('ok'), text: row.innerText }))`);
    check('each selected model is probed one by one with a real result row', perModelRows.length >= 2 && perModelRows.every((row) => row.text.indexOf('ms') >= 0) && perModelRows.some((row) => row.ok), perModelRows);
    await page.evaluate(`(() => {
      document.getElementById('cpAdvanced').open = true;
      const set = (id, value) => { const el = document.getElementById(id); el.value = value; el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); };
      document.querySelector('[data-cp-context="256K"]').click();
      document.querySelector('[data-cp-max="32K"]').click();
      set('cpContextWindows', 'codearts/deepseek-v4.1-flash-1017=400K');
      set('cpPrice', '1.35');
      set('cpDiscount', '9.5');
      set('cpRouteErrors', 'retry');
      set('cpStreaming', 'true');
      set('cpFree', 'false');
      set('cpTimeMultiplier', '00:00-08:00=0.9');
      set('cpBalanceUrl', 'http://127.0.0.1:3425/v1/magpie/accounts');
      set('cpBalanceMethod', 'GET');
      set('cpExtraEndpoints', 'models=/models\\nchat=/chat/completions');
      document.querySelector('[data-cp-billing="paygo"]').click();
    })()`);
    await shot(page, 'task9-custom-provider-form.png');
    await page.evaluate(`(() => { const body = document.querySelector('.cp-body'); if (body) body.scrollTop = body.scrollHeight; })()`);
    await shot(page, 'task9-custom-provider-advanced.png');
    await page.evaluate(`(() => { const body = document.querySelector('.cp-body'); if (body) body.scrollTop = 0; })()`);
    await page.evaluate(`document.getElementById('cpSave').click()`);
    await waitFor(page, `!document.getElementById('cpOverlay').classList.contains('show')`, 60000, 'settings custom provider saved');
    const savedView = await ipc('custom_provider_get', { id: 'settings-magpie' });
    check('advanced custom provider fields persist and read back in the same form', savedView.price_multiplier === 1.35 && savedView.recharge_discount === 9.5 && savedView.context_window === '256K' && savedView.context_windows === 'codearts/deepseek-v4.1-flash-1017=400K' && savedView.max_output === '32K' && savedView.billing_mode === 'paygo' && savedView.time_multiplier === '00:00-08:00=0.9' && savedView.balance_method === 'GET' && savedView.route_errors === 'retry' && savedView.streaming === true && savedView.key_name === '本机密钥名称', savedView);
    const settingsCatalog = await ipc('model_catalog');
    const settingsChannel = settingsCatalog.channels.find((channel) => channel.id === 'settings-magpie');
    check('settings custom provider is usable and real catalogue has two models', settingsChannel && settingsChannel.usable && settingsChannel.model_count === 2, settingsChannel && { usable: settingsChannel.usable, count: settingsChannel.model_count });
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    await sleep(500);

    // ---------- model picker left rail + real message ----------
    await page.evaluate(`document.querySelector('#homeControls .ctrl.model').click()`);
    await waitFor(page, `document.querySelector('#homeControls .mpop').classList.contains('open')`, 15000, 'model popup');
    const rails = await page.evaluate(`[...document.querySelectorAll('#homeControls .mrail .rail-btn[data-browse]')].map((button) => button.dataset.browse)`);
    check('custom provider appears in the model picker left rail', rails.includes('settings-magpie') && rails.includes('onboarding-magpie'), rails);
    await shot(page, 'task9-model-rail.png');
    const picked = await page.evaluate(`(() => {
      const rail = document.querySelector('#homeControls .mrail .rail-btn[data-browse="settings-magpie"]');
      if (!rail) return { error: 'rail missing' };
      rail.click();
      const rows = [...document.querySelectorAll('#homeControls .mlist .mrow')];
      const row = rows.find((item) => (item.querySelector('.mrow-name') || {}).textContent === 'DeepSeek V4.1 Flash') || rows[0];
      if (!row) return { error: 'model row missing', rows: rows.map((item) => (item.querySelector('.mrow-name') || {}).textContent) };
      row.click();
      window.closeMenus && window.closeMenus();
      return { provider: window.state.provider, model: window.state.model, channel: window.__TAURI__.core ? null : null };
    })()`);
    check('selecting the custom provider model updates the composer state', picked.provider === 'settings-magpie' && picked.model === 'DeepSeek V4.1 Flash', picked);
    await waitFor(page, `window.__TAURI__.core.invoke('preferences').then((prefs) => prefs.default_channel === 'settings-magpie' && prefs.default_model === 'workbuddy/deepseek-v4.1-flash')`, 30000, 'custom selection persisted');
    await page.evaluate(`(() => { const nav = document.querySelector('.nav-item[data-id="new"]'); if (nav) nav.click(); })()`);
    await sleep(300);
    const submitted = await submit(page, '请只回复：任务9自定义供应商通过');
    assert(!submitted.error, 'submit failed', submitted);
    const done = await waitDone(page);
    const lastAssistant = [...done.messages].reverse().find((message) => message.role === 'assistant');
    check('custom provider chat returns a real model reply', !!lastAssistant && lastAssistant.text.includes('任务9自定义供应商通过'), done.messages.map((m) => ({ role: m.role, text: (m.text || '').slice(0, 80) })));
    const doneTask = done.tasks.find((task) => task.id === done.current_task_id);
    check('custom provider task records the custom channel and model', doneTask && doneTask.channel_id === 'settings-magpie' && doneTask.model === 'workbuddy/deepseek-v4.1-flash', doneTask && { channel: doneTask.channel_id, model: doneTask.model });
    await shot(page, 'task9-custom-chat.png');

    // ---------- Anthropic-shape protocol simulation through the adapter ----------
    await page.evaluate(`window.openSettingsModal('providers')`);
    await waitFor(page, `!!document.querySelector('[data-prov-custom]')`, 30000, 'settings provider page again');
    await page.evaluate(`document.querySelector('[data-prov-custom]').click()`);
    await waitFor(page, `document.getElementById('cpOverlay').classList.contains('show')`, 30000, 'anthropic sim form');
    await customFormFill(page, { name: 'Anthropic 协议模拟', id: 'anthropic-sim', base: 'http://127.0.0.1:' + SIM_PORT + '/v1', trial: 'claude-sim', models: '' });
    const detectText = await clickAndWaitDetected(page);
    const anthropicSelected = await page.evaluate(`document.querySelector('[data-cp-protocol="anthropic"]').classList.contains('sel')`);
    check('protocol detection identifies the Anthropic-shape simulator (marked protocol simulation)', anthropicSelected && detectText.includes('Anthropic'), { detectText, anthropicSelected });
    await page.evaluate(`document.getElementById('cpFetchModels').click()`);
    await waitFor(page, `document.getElementById('cpModelStatus').textContent.indexOf('个模型') >= 0`, 30000, 'sim models fetched');
    await page.evaluate(`document.getElementById('cpTestModels').click()`);
    await waitFor(page, `document.querySelectorAll('#cpModelResults .cp-detect-row.ok').length >= 1`, 60000, 'sim model probe');
    await page.evaluate(`document.getElementById('cpSave').click()`);
    await waitFor(page, `!document.getElementById('cpOverlay').classList.contains('show')`, 30000, 'sim provider saved');
    const simCatalog = await ipc('model_catalog');
    const simChannel = simCatalog.channels.find((channel) => channel.id === 'anthropic-sim');
    check('simulated Anthropic provider exposes its real model catalogue through the adapter', simChannel && simChannel.usable && simChannel.models.some((model) => model.model_id === 'claude-sim'), simChannel && simChannel.models.map((model) => model.model_id));
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    const simSubmit = await ipc('submit_task', { message: '请通过模拟协议回复', channelId: 'anthropic-sim', model: 'claude-sim', startNew: true });
    assert(!!simSubmit, 'sim submit failed');
    const simDone = await waitDone(page);
    const simAssistant = [...simDone.messages].reverse().find((message) => message.role === 'assistant');
    check('Anthropic adapter streams a real reply (protocol simulation)', !!simAssistant && simAssistant.text.includes('协议模拟回复通过'), simDone.messages.map((m) => ({ role: m.role, text: (m.text || '').slice(0, 80) })));
    const requestLog = fs.readFileSync(REQUEST_LOG, 'utf8');
    check('adaptation evidence records the real Anthropic /v1/messages request body', requestLog.includes('/v1/messages') && requestLog.includes('claude-sim') && requestLog.includes('max_tokens'), requestLog.split('\n').filter(Boolean).slice(0, 4));
    await shot(page, 'task9-anthropic-protocol-sim.png');

    // ---------- assistant mutual exclusion with two real MCP clients ----------
    await page.evaluate(`window.openSettingsModal('assistant')`);
    await waitFor(page, `!!document.getElementById('asstGenBtn')`, 30000, 'assistant page');
    const inviteMuse = await ipc('assistant_connect', { id: 'muse' });
    muse = new McpClient(MCPHOME + '-muse');
    await muse.initialize();
    const pairMuse = await muse.tool('pair', { code: inviteMuse.invite.code, assistant: 'Muse', confirm: true });
    check('first real MCP assistant pairs as Muse', pairMuse.isError === false && pairMuse.parsed && pairMuse.parsed.paired === true, pairMuse.text);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => { const item = value.assistants.find((entry) => entry.id === 'muse'); return !!(item && item.connected && item.active); })`, 30000, 'Muse active');
    const inviteDot = await ipc('assistant_connect', { id: 'dot' });
    dot = new McpClient(MCPHOME + '-dot');
    await dot.initialize();
    const pairDot = await dot.tool('pair', { code: inviteDot.invite.code, assistant: 'Dot', confirm: true });
    check('second real MCP assistant pairs as Dot while Muse stays connected', pairDot.isError === false && pairDot.parsed && pairDot.parsed.paired === true, pairDot.text);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => { const dot = value.assistants.find((entry) => entry.id === 'dot'); const muse = value.assistants.find((entry) => entry.id === 'muse'); return !!(dot && dot.connected && dot.active && muse && muse.connected && !muse.active); })`, 30000, 'Dot auto active');
    await waitFor(page, `!!document.querySelector('[data-asst-activate="muse"]') && document.querySelector('[data-agent-row="dot"] [data-agent-status]').textContent.includes('当前生效')`, 15000, 'assistant page mutual exclusion state');
    const mutexSnapshot = await ipc('assistant_list');
    const museCard = mutexSnapshot.assistants.find((item) => item.id === 'muse');
    const dotCard = mutexSnapshot.assistants.find((item) => item.id === 'dot');
    const xiaodouCard = mutexSnapshot.assistants.find((item) => item.id === 'xiaodou');
    check('assistant page shows connected-active, connected-inactive and not-connected states', museCard.status === '已连接 · 未生效' && dotCard.status === '已连接 · 当前生效' && xiaodouCard.status === '未连接' && mutexSnapshot.active_id === 'dot', { muse: museCard.status, dot: dotCard.status, xiaodou: xiaodouCard.status });
    await shot(page, 'task9-assistant-mutex.png');
    await page.evaluate(`window.confirm = () => true; document.querySelector('[data-asst-activate="muse"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => value.active_id === 'muse')`, 30000, 'switch to Muse');
    const dotRejected = await dot.tool('status', {});
    check('non-effective assistant interface calls are rejected with the active assistant name', dotRejected.isError === true && dotRejected.text.includes('Muse') && dotRejected.text.includes('未生效'), dotRejected.text);
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    await page.evaluate(`openAsstGuide()`);
    await waitFor(page, `document.getElementById('asstGuideOverlay').classList.contains('open') && document.querySelector('#asstGuideList').innerText.includes('已连接 · 当前生效')`, 30000, 'assistant guide statuses');
    const guideText = await page.evaluate(`document.querySelector('#asstGuideList').innerText`);
    check('login assistant guide shows the same active/inactive/not-connected states', guideText.includes('已连接 · 当前生效') && guideText.includes('已连接 · 未生效') && guideText.includes('未连接'), guideText);
    await shot(page, 'task9-assistant-guide-mutex.png');
    await page.evaluate(`closeAsstGuide()`);
    const revoked = await ipc('assistant_revoke', { id: 'muse' });
    check('revoking the active assistant does not auto-promote the other connection', revoked.active_id === null && revoked.assistants.find((item) => item.id === 'muse').connected === false && revoked.assistants.find((item) => item.id === 'dot').connected === true && revoked.assistants.find((item) => item.id === 'dot').status === '已连接 · 未生效', revoked.assistants.map((item) => ({ id: item.id, connected: item.connected, active: item.active, status: item.status })));
    const noActiveRejected = await dot.tool('status', {});
    check('with no effective assistant, the connected inactive assistant is still rejected and told no one is active', noActiveRejected.isError === true && noActiveRejected.text.includes('未生效') && noActiveRejected.text.includes('无'), noActiveRejected.text);
    const activated = await ipc('assistant_activate', { id: 'dot' });
    check('manual set-active restores Dot as the single effective assistant', activated.active_id === 'dot' && activated.assistants.find((item) => item.id === 'dot').active === true, activated.assistants.map((item) => ({ id: item.id, active: item.active })));
    const dotOk = await dot.tool('status', {});
    check('effective assistant can call the interface after manual activation', dotOk.isError === false, dotOk.text.slice(0, 200));
    await ipc('assistant_revoke', { id: 'dot' });
    muse.stop(); muse = null;
    dot.stop(); dot = null;

    const summary = {
      ok: true,
      checks,
      screenshots,
      protocolSimulation: {
        label: '协议模拟',
        server: 'http://127.0.0.1:' + SIM_PORT + '/v1',
        requestLog: REQUEST_LOG
      },
      evidence: {
        onboardingChannel: onboardingChannel && { id: onboardingChannel.id, models: onboardingChannel.models.map((model) => model.model_id) },
        settingsChannel: settingsChannel && { id: settingsChannel.id, models: settingsChannel.models.map((model) => model.model_id) },
        advancedReadback: savedView && { price_multiplier: savedView.price_multiplier, recharge_discount: savedView.recharge_discount, context_window: savedView.context_window, context_windows: savedView.context_windows, max_output: savedView.max_output, billing_mode: savedView.billing_mode, time_multiplier: savedView.time_multiplier, balance_url: savedView.balance_url, balance_method: savedView.balance_method },
        assistant: { muse: museCard, dot: dotCard, active_after_revoke: revoked.active_id, active_after_activate: activated.active_id }
      }
    };
    fs.writeFileSync(RESULT, JSON.stringify(summary, null, 2));
    console.log('TASK9 UI VERIFY OK');
    console.log(JSON.stringify({ ok: true, checks: checks.length, screenshots }, null, 2));
    page.ws.close();
    simulator.close();
    killApps();
    process.exit(0);
  } catch (error) {
    console.error('TASK9 UI VERIFY FAILED:', error && error.stack || error);
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const pageInfo = pages.find((item) => item.type === 'page');
      if (pageInfo) {
        const ws = new WebSocket(pageInfo.webSocketDebuggerUrl);
        await new Promise((resolve) => (ws.onopen = resolve));
        let id = 0;
        const send = (method, params = {}) => new Promise((resolve) => {
          const current = ++id;
          ws.onmessage = (event) => { const message = JSON.parse(event.data); if (message.id === current) resolve(message.result); };
          ws.send(JSON.stringify({ id: current, method, params }));
        });
        await send('Runtime.enable');
        const shot = await send('Page.captureScreenshot', { format: 'png' });
        fs.writeFileSync('D:\\Temp\\opencode\\task9-verify-failure.png', Buffer.from(shot.data, 'base64'));
      }
    } catch (shotError) { }
    try { if (muse) muse.stop(); if (dot) dot.stop(); } catch (error2) { }
    try { simulator.close(); } catch (error3) { }
    killApps();
    const failure = { ok: false, checks, screenshots, error: String(error && error.stack || error) };
    fs.writeFileSync(RESULT, JSON.stringify(failure, null, 2));
    process.exit(1);
  }
})().catch((error) => { console.error(error && error.stack || error); killApps(); process.exit(1); });
