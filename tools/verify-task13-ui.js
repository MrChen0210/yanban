/*
 * Task 13 rework GUI verification: connector residue cleanup, B25 copy/privacy,
 * B28 8-digit pairing + instruction (no QR) + lockout, onboarding state machine,
 * login without SMS, B07 manual proxy input/validation/persistence, browser panel
 * B36–B39 (tabs/bookmarks/history/downloads/find/zoom/adapt/add-to-chat), three
 * window layouts and settings menu composition. Real Tauri WebView2 window.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const ASSIST = path.join(ROOT, 'target', 'debug', 'yanban-assistant.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task13-verify';
const MCPHOME = 'D:\\Temp\\opencode\\yanban-task13-mcp-home';
const PORT = '9289';
const RESULT = 'D:\\Temp\\opencode\\task13-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const checks = [];
const screenshots = [];
let proc = null;
let mcp = null;
let server = null;
let testUrl = '';
let downloadUrl = '';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => {
  console.error('TASK13 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  stopApp();
  if (mcp) mcp.stop();
  if (server) { try { server.close(); } catch (_) { } }
  process.exit(ok ? 0 : 1);
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) { }
  try { execSync('taskkill /IM yanban-assistant.exe /T /F', { stdio: 'ignore' }); } catch (_) { }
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
    } catch (_) { }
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
  return { ws, send, evaluate, screenshot };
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
      YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1',
      YANBAN_PERMISSION_TIMEOUT_MS: '5000'
    }
  });
  proc.unref();
  await sleep(2500);
  const page = await connect();
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `!!window.__t12 && !!window.__yanbanBrowserPanel`, 90000, 'bridges');
  await page.evaluate(`(() => { const close = document.querySelector('#changelogOverlay .cl-close, #clClose'); if (close && document.getElementById('changelogOverlay')?.classList.contains('open')) close.click(); return true; })()`);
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
    await sleep(250);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function ipc(page, cmd, args = {}) {
  const payload = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
  if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
  return payload.value;
}
async function ipcError(page, cmd, args = {}) {
  return page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
}
async function mutatePrefs(page, mutator) {
  let lastError = '';
  for (let i = 0; i < 8; i++) {
    try {
      const prefs = await ipc(page, 'preferences_get');
      mutator(prefs);
      return await ipc(page, 'preferences_set', { value: prefs });
    } catch (error) {
      lastError = String(error);
      if (!/已被另一操作修改/.test(lastError)) throw error;
      await sleep(350);
    }
  }
  throw new Error('preferences_set: ' + lastError);
}

class McpClient {
  constructor(home) {
    this.home = home;
    this.child = spawn(ASSIST, [], { env: { ...process.env, YANBAN_MCP_HOME: home }, stdio: ['pipe', 'pipe', 'ignore'] });
    this.buffer = '';
    this.pending = new Map();
    this.nextId = 0;
    this.child.stdout.on('data', (chunk) => {
      this.buffer += chunk.toString('utf8');
      let index;
      while ((index = this.buffer.indexOf('\n')) >= 0) {
        const line = this.buffer.slice(0, index).trim();
        this.buffer = this.buffer.slice(index + 1);
        if (!line) continue;
        let message;
        try { message = JSON.parse(line); } catch (_) { continue; }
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
      this.pending.set(id, { resolve: (m) => { clearTimeout(timer); resolve(m); } });
      this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
    });
  }
  notify(method, params = {}) { this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', method, params }) + '\n'); }
  async initialize() {
    const reply = await this.request('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'task13-verify', version: '1' } });
    this.notify('notifications/initialized');
    return reply;
  }
  async tool(name, args = {}, timeoutMs = 40000) {
    const response = await this.request('tools/call', { name, arguments: args }, timeoutMs);
    const result = response.result || {};
    const text = result.content && result.content[0] ? result.content[0].text : JSON.stringify(result);
    return { isError: !!result.isError, text };
  }
  stop() { try { this.child.stdin.end(); } catch (_) { } try { this.child.kill(); } catch (_) { } }
}

(async () => {
  fs.mkdirSync('D:\\Temp\\opencode', { recursive: true });
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.rmSync(MCPHOME, { recursive: true, force: true });
  fs.mkdirSync(MCPHOME, { recursive: true });

  // Real local test page + file for browser panel.
  const pageHtml = '<!doctype html><html><head><meta charset="utf-8"><title>Task13 Real Page</title></head><body>' +
    '<h1>TASK13 BROWSER REAL PAGE</h1><p>研伴测试 第一次</p><p>研伴测试 第二次 研伴测试</p>' +
    '<button id="click-target" onclick="document.getElementById(\'clicked\').textContent=\'已点击\'">按钮</button><div id="clicked"></div>' +
    '</body></html>';
  const fileBytes = Buffer.alloc(256 * 1024, 0x42);
  const challengeHtml = '<!doctype html><html><head><meta charset="utf-8"><title>Task13 验证码页</title></head><body><h1>安全验证</h1><p>请输入短信验证码或扫码完成二次验证</p><input id="code"></body></html>';
  server = http.createServer((req, res) => {
    if (req.url.startsWith('/file.bin')) {
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': fileBytes.length });
      res.end(fileBytes);
      return;
    }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
    res.end(req.url.startsWith('/challenge') ? challengeHtml : pageHtml);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  testUrl = 'http://127.0.0.1:' + server.address().port + '/page';
  downloadUrl = 'http://127.0.0.1:' + server.address().port + '/file.bin';

  let page = await startApp(true);

  /* 1. 登录界面无短信 tab */
  await waitFor(page, `document.getElementById('loginOverlay').classList.contains('open')`, 20000, 'fresh login modal');
  const loginInfo = await page.evaluate(`(() => { const el = document.querySelector('#loginOverlay .login-modal'); const text = el.textContent; return { smsTab: !!document.getElementById('tabSms') || !!document.getElementById('loginSmsPanel'), smsText: text.includes('短信') || text.includes('获取验证码') }; })()`);
  check('登录/注册界面无短信 tab 与验证码入口', !loginInfo.smsTab && !loginInfo.smsText, loginInfo);
  await shot(page, 'task13-login-no-sms.png');

  /* 2. 全新数据引导顺序 登录→助理→模型，跳过后不重复 */
  await page.evaluate(`document.getElementById('loginClose').click()`);
  await waitFor(page, `document.getElementById('asstGuideOverlay').classList.contains('open')`, 8000, 'assistant guide');
  await shot(page, 'task13-onboarding-assistant.png');
  await page.evaluate(`document.getElementById('asstGuideSkip').click()`);
  await waitFor(page, `document.getElementById('setupOverlay').classList.contains('open')`, 8000, 'model guide');
  await page.evaluate(`document.getElementById('setupSkip').click()`);
  await sleep(500);
  let onboarding = await ipc(page, 'onboarding_get');
  check('全新数据引导顺序 登录→助理→模型并记录 skipped[]',
    onboarding.login_done && onboarding.assistant_done && onboarding.model_done && onboarding.skipped.includes('assistant') && onboarding.skipped.includes('model'),
    onboarding);
  await page.evaluate(`document.getElementById('settingsOverlay').classList.remove('open')`);

  /* 3. 设置里重新运行引导 */
  await page.evaluate(`window.openSettingsModal('general')`);
  await waitFor(page, `document.getElementById('onboardingRestartBtn') !== null`, 8000, 'restart guide button');
  await shot(page, 'task13-onboarding-restart-button.png');
  await page.evaluate(`document.getElementById('onboardingRestartBtn').click()`);
  await waitFor(page, `document.getElementById('loginOverlay').classList.contains('open')`, 8000, 'login after guide restart');
  const restarted = await ipc(page, 'onboarding_get');
  check('设置里可重走引导：状态清空并重新打开登录', restarted.login_done === false && restarted.assistant_done === false && restarted.model_done === false && restarted.skipped.length === 0, restarted);
  await page.evaluate(`document.getElementById('loginClose').click()`);
  await waitFor(page, `document.getElementById('asstGuideOverlay').classList.contains('open')`, 8000, 'assistant guide rerun');
  await page.evaluate(`document.getElementById('asstGuideSkip').click()`);
  await waitFor(page, `document.getElementById('setupOverlay').classList.contains('open')`, 8000, 'model guide rerun');
  await page.evaluate(`document.getElementById('setupSkip').click()`);
  await sleep(500);

  /* 4. 连接器清单清理 */
  const directory = await ipc(page, 'connector_directory');
  const appState = await ipc(page, 'app_state');
  const forbidden = ['ima', 'tencent-meeting', 'tdx', 'tencent-stock'];
  const forbiddenNames = ['ima', '腾讯会议', '通达信', '腾讯自选股'];
  check('后端连接器目录无 ima / 腾讯会议 / 通达信 / 腾讯自选股',
    forbidden.every((id) => !directory.cards.some((card) => card.id === id)) && forbiddenNames.every((name) => !directory.cards.some((card) => card.name === name)),
    directory.cards.map((card) => card.id));
  check('app_state 连接器与 +菜单数据源无四者残留',
    forbidden.every((id) => !(appState.connectors || []).some((item) => item.id === id)),
    (appState.connectors || []).map((item) => item.id));
  await page.evaluate(`window.__t11OpenEco('connector')`);
  await waitFor(page, `document.getElementById('t11EcoPage').classList.contains('on')`, 15000, 'connector page');
  const connectorDom = await page.evaluate(`Array.from(document.querySelectorAll('[data-t11-connector]')).map((el) => ({ id: el.dataset.t11Connector, text: el.innerText }))`);
  check('连接器页面无四者残留入口',
    forbidden.every((id) => !connectorDom.some((row) => row.id === id)) && forbiddenNames.every((name) => !connectorDom.some((row) => row.text.includes(name))),
    connectorDom);
  await shot(page, 'task13-connector-clean.png');
  await page.evaluate(`window.showView('home'); window.setActiveNav('new');`);

  /* 5. B25 文案与了解更多说明窗 */
  await page.evaluate(`window.openSettingsModal('agent')`);
  await waitFor(page, `document.getElementById('settingsMain').innerText.includes('Agent全应用搜索')`, 8000, 'agent page');
  const b25 = await page.evaluate(`(() => { const text = document.getElementById('settingsMain').innerText; return { text, oldResidue: /ima|腾讯会议|腾讯网盘/.test(text) }; })()`);
  check('B25 文案只写真实可搜范围且删旧腾讯应用表述',
    b25.text.includes('本地知识库') && b25.text.includes('腾讯文档') && !b25.oldResidue, b25.text.slice(0, 300));
  await page.evaluate(`document.querySelector('[data-agent-learn]').click()`);
  await waitFor(page, `!!document.querySelector('dialog.agent-search-info[open]')`, 8000, 'agent search info dialog');
  const b25Learn = await page.evaluate(`document.querySelector('dialog.agent-search-info').textContent`);
  check('B25「了解更多」说明窗写清范围与隐私',
    /搜索范围/.test(b25Learn) && /本地索引/.test(b25Learn) && /不出本机/.test(b25Learn) && /授权/.test(b25Learn) && !/ima|腾讯会议/.test(b25Learn), b25Learn);
  await shot(page, 'task13-b25-learn.png');
  await page.evaluate(`document.querySelector('dialog.agent-search-info button').click()`);
  await page.evaluate(`document.getElementById('settingsClose').click()`);
  await page.evaluate(`document.getElementById('settingsOverlay').classList.remove('open')`);

  await mutatePrefs(page, (prefs) => { prefs.agent_search = false; });
  const searchOff = await ipcError(page, 'agent_search', { query: '研伴' });
  check('B25 关闭时统一搜索工具不可用', !searchOff.ok && /已关闭/.test(searchOff.error), searchOff.error);
  await mutatePrefs(page, (prefs) => { prefs.agent_search = true; });
  const searchOn = await ipc(page, 'agent_search', { query: '研伴', limit: 5 });
  check('B25 开启时返回真实范围与未连接来源标注', searchOn.scope.includes('本地知识库') && searchOn.privacy.includes('不出本机') && Array.isArray(searchOn.skipped), { scope: searchOn.scope, skipped: searchOn.skipped });

  /* 6. B28 配对：8 位码、2 分钟、指令复制、无二维码、错码锁定、旧码失效 */
  await page.evaluate(`window.openSettingsModal('assistant')`);
  await waitFor(page, `document.getElementById('asstGenBtn') !== null`, 10000, 'assistant page');
  await page.evaluate(`document.getElementById('asstGenBtn').click()`);
  await waitFor(page, `document.getElementById('asstCodeVal').textContent.length > 0`, 20000, 'pairing code');
  const pairCode = await page.evaluate(`window.asstState.code`);
  const pairInstruction = await page.evaluate(`window.asstState.instruction`);
  const pairStatus = await ipc(page, 'pairing_status');
  check('B28 主配对为 8 位数字且 2 分钟有效',
    /^\d{8}$/.test(pairCode) && pairStatus.pending && pairStatus.pending.expires_ms - Date.now() > 110000 && pairStatus.pending.expires_ms - Date.now() <= 120000,
    { code: pairCode, expires_in_ms: pairStatus.pending ? pairStatus.pending.expires_ms - Date.now() : null });
  check('B28 接入指令含专属标识与连接地址且不含配对码',
    !!pairInstruction && /专属标识/.test(pairInstruction) && /连接地址/.test(pairInstruction) && !pairInstruction.includes(pairCode),
    String(pairInstruction || '').replace(new RegExp(pairCode, 'g'), '********'));
  const qrDom = await page.evaluate(`({ qr: !!document.querySelector('#asstCodeBox .pair-qr'), copyInstruction: !!document.getElementById('asstCopyInstructBtn'), codeLabel: document.getElementById('asstCodeBox').innerText })`);
  check('B28 助理页无二维码、可复制接入指令、配对码单独显示', !qrDom.qr && qrDom.copyInstruction && qrDom.codeLabel.includes(pairCode), qrDom);
  await page.send('Browser.grantPermissions', { origin: 'http://tauri.localhost', permissions: ['clipboardReadWrite', 'clipboardSanitizedWrite'] }).catch(() => {});
  await page.evaluate(`window.focus(); document.getElementById('asstCopyInstructBtn').click()`);
  await sleep(500);
  const clipboardInstruction = await page.evaluate(`navigator.clipboard.readText().then((text) => text).catch((error) => 'ERROR:' + String(error))`);
  const clipboardNormalized = String(clipboardInstruction).replace(/\r\n/g, '\n');
  const instructionNormalized = String(pairInstruction).replace(/\r\n/g, '\n');
  check('B28 点击复制后粘贴核对指令含专属标识且不含配对码',
    clipboardNormalized === instructionNormalized && /专属标识/.test(clipboardNormalized) && /连接地址/.test(clipboardNormalized) && !clipboardNormalized.includes(pairCode),
    { clipboard: clipboardNormalized.replace(new RegExp(pairCode, 'g'), '********').slice(0, 200) });
  await shot(page, 'task13-pairing-instruction.png');

  mcp = new McpClient(MCPHOME);
  await mcp.initialize();
  const oldCode = await mcp.tool('pair', { code: 'ABCDEFGHIJKLMNOPQRSTUVWX', assistant: 'Old', confirm: true });
  check('B28 旧 24 位配对码失效', oldCode.isError && /24 位|格式无效/.test(oldCode.text), oldCode.text);
  const wrong = await mcp.tool('pair', { code: pairCode === '00000000' ? '11111111' : '00000000', assistant: 'Wrong', confirm: true });
  check('B28 错码被拒绝且暴露可区分原因', wrong.isError && /配对码已过期或无效|格式无效/.test(wrong.text), wrong.text);
  for (let i = 0; i < 4; i++) await mcp.tool('pair', { code: pairCode === '00000000' ? '11111111' : '00000000', assistant: 'Wrong', confirm: true });
  await sleep(300);
  const locked = await ipc(page, 'pairing_status');
  check('B28 错码 5 次后锁定 10 分钟', locked.locked === true && locked.attempts_left === 0 && locked.locked_until_ms - Date.now() > 550000, { locked: locked.locked, until_in_ms: locked.locked_until_ms - Date.now() });
  const regen = await ipcError(page, 'pairing_begin', { relay: null });
  check('B28 锁定期内重新生成被拒绝', !regen.ok && /锁定/.test(regen.error), regen.error);
  await page.evaluate(`document.getElementById('settingsClose').click()`);
  await page.evaluate(`document.getElementById('settingsOverlay').classList.remove('open')`);

  /* 7. B07 手动代理输入/校验/持久化 */
  await page.evaluate(`window.openSettingsModal('general')`);
  await waitFor(page, `document.querySelector('.wb-opt[data-wb-key="proxy"][data-wb-val="手动代理"]') !== null`, 8000, 'proxy option');
  await page.evaluate(`document.querySelector('.wb-opt[data-wb-key="proxy"][data-wb-val="手动代理"]').click()`);
  await waitFor(page, `document.getElementById('proxyUrlInput').hidden === false`, 5000, 'manual proxy input');
  await page.evaluate(`(() => { document.getElementById('proxyUrlInput').value = 'not-a-url'; document.getElementById('proxyUrlSave').click(); return true; })()`);
  await waitFor(page, `document.getElementById('toast').textContent.length > 0`, 8000, 'invalid proxy error');
  const invalidToast = await page.evaluate(`document.getElementById('toast').textContent`);
  const afterInvalid = await ipc(page, 'preferences_get');
  check('B07 非法代理地址明确报错且不落盘', /代理地址|格式/.test(invalidToast) && afterInvalid.proxy_mode !== 'manual', { toast: invalidToast, mode: afterInvalid.proxy_mode });
  await page.evaluate(`(() => { document.getElementById('proxyUrlInput').value = 'http://127.0.0.1:7890'; document.getElementById('proxyUrlSave').click(); return true; })()`);
  await sleep(500);
  let proxyPrefs = null;
  for (let i = 0; i < 30; i++) {
    proxyPrefs = await ipc(page, 'preferences_get');
    if (proxyPrefs.proxy_mode === 'manual' && proxyPrefs.proxy_url === 'http://127.0.0.1:7890') break;
    await sleep(300);
  }
  check('B07 合法代理地址落盘并回显', proxyPrefs.proxy_mode === 'manual' && proxyPrefs.proxy_url === 'http://127.0.0.1:7890' && (await page.evaluate(`document.getElementById('proxyUrlInput').value`)) === 'http://127.0.0.1:7890', proxyPrefs);
  await shot(page, 'task13-proxy-manual.png');
  await page.evaluate(`document.getElementById('settingsClose').click()`);
  await page.evaluate(`document.getElementById('settingsOverlay').classList.remove('open')`);

  /* 8. 浏览器面板 B36–B39 */
  await page.evaluate(`window.__yanbanBrowserPanel.open()`);
  await waitFor(page, `document.getElementById('browserPanel').classList.contains('open')`, 10000, 'browser panel open');
  await page.evaluate(`window.__yanbanBrowserPanel.navigate(${JSON.stringify(testUrl)})`);
  await waitFor(page, `document.getElementById('bpAddr').value.startsWith('http://127.0.0.1')`, 20000, 'browser real page');
  let panelState = await ipc(page, 'browser_panel_state');
  check('B36 面板打开并加载真实页面', panelState.tabs.length >= 1 && panelState.tabs.some((tab) => tab.url === testUrl), panelState.tabs.map((tab) => ({ url: tab.url, title: tab.title })));
  await page.evaluate(`document.getElementById('bpStar').click()`);
  await waitFor(page, `document.querySelectorAll('.bp-bm-chip').length === 1`, 8000, 'bookmark bar chip');
  panelState = await ipc(page, 'browser_panel_state');
  check('B37 收藏星标与书签栏同步', panelState.bookmarks.length === 1 && panelState.bookmarks[0].url === testUrl, panelState.bookmarks);

  await ipc(page, 'browser_tab_create', { url: testUrl + '?tab=2' });
  await ipc(page, 'browser_tab_create', { url: testUrl + '?tab=3' });
  await ipc(page, 'browser_tab_create', { url: testUrl + '?tab=4' });
  await page.evaluate(`window.__yanbanBrowserPanel.refresh()`);
  await waitFor(page, `document.querySelectorAll('.bp-tab').length === 4`, 10000, 'four tabs');
  const fourth = await page.evaluate(`document.querySelectorAll('.bp-tab')[3].dataset.tab`);
  await page.evaluate(`document.querySelector('.bp-tab[data-tab="${fourth}"] [data-close]').click()`);
  await waitFor(page, `document.querySelectorAll('.bp-tab').length === 3`, 10000, 'tab closed');
  const first = await page.evaluate(`document.querySelectorAll('.bp-tab')[0].dataset.tab`);
  await page.evaluate(`document.querySelector('.bp-tab[data-tab="${first}"]').click()`);
  await waitFor(page, `document.querySelector('.bp-tab.on').dataset.tab === "${first}"`, 10000, 'tab switched');
  check('B36 三个标签切换与关闭真实生效', await page.evaluate(`document.querySelectorAll('.bp-tab').length`) === 3);
  await ipc(page, 'browser_tab_zoom', { tabId: first, zoom: 150 });
  await ipc(page, 'browser_tab_adapt', { tabId: first, mode: 'desktop' });
  await page.evaluate(`window.__yanbanBrowserPanel.refresh()`);
  await waitFor(page, `document.getElementById('bpZoom').textContent === '150%'`, 8000, 'zoom badge');
  check('B38 缩放 50–200% 每标签记忆、徽标回显', await page.evaluate(`document.getElementById('bpZoom').textContent`) === '150%');
  await page.evaluate(`document.getElementById('bpZoom').click()`);
  await waitFor(page, `document.getElementById('bpZoom').textContent === '100%'`, 5000, 'zoom reset');
  check('B38 徽标一键重置缩放', await page.evaluate(`document.getElementById('bpZoom').textContent`) === '100%');
  const zoomMax = await ipc(page, 'browser_tab_zoom', { tabId: first, zoom: 200 });
  const zoomMaxTab = zoomMax.tabs.find((tab) => tab.id === first);
  const zoomMin = await ipc(page, 'browser_tab_zoom', { tabId: first, zoom: 50 });
  const zoomMinTab = zoomMin.tabs.find((tab) => tab.id === first);
  check('B38 缩放边界 50%/200% 真实接受', zoomMaxTab && zoomMaxTab.zoom === 200 && zoomMinTab && zoomMinTab.zoom === 50, { max: zoomMaxTab && zoomMaxTab.zoom, min: zoomMinTab && zoomMinTab.zoom });
  await ipc(page, 'browser_tab_zoom', { tabId: first, zoom: 150 });
  panelState = await ipc(page, 'browser_tab_adapt', { tabId: first, mode: 'desktop' });
  let firstTab = panelState.tabs.find((tab) => tab.id === first);
  check('B38 两适配模式每标签记忆（桌面版整页）', firstTab && firstTab.adapt_mode === 'desktop', firstTab);
  const adaptBack = await ipc(page, 'browser_tab_adapt', { tabId: first, mode: 'adaptive' });
  const adaptiveTab = adaptBack.tabs.find((tab) => tab.id === first);
  check('B38 两适配模式可切换回自适应宽度', adaptiveTab && adaptiveTab.adapt_mode === 'adaptive', adaptiveTab);
  await ipc(page, 'browser_tab_adapt', { tabId: first, mode: 'desktop' });
  firstTab = (await ipc(page, 'browser_panel_state')).tabs.find((tab) => tab.id === first);

  // Ctrl+F page find on the real page.
  await page.evaluate(`document.getElementById('bpFindInput').value = '研伴测试'; document.getElementById('bpFindInput').dispatchEvent(new Event('input'));`);
  await waitFor(page, `/1\\/3|2\\/3|3\\/3/.test(document.getElementById('bpFindCount').textContent)`, 8000, 'find count');
  const findCount = await page.evaluate(`document.getElementById('bpFindCount').textContent`);
  await page.evaluate(`document.getElementById('bpFindInput').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter'}));`);
  await sleep(400);
  const findNext = await page.evaluate(`document.getElementById('bpFindCount').textContent`);
  check('B38 页内查找高亮计数与上下跳', /\/3$/.test(findCount) && /\/3$/.test(findNext) && findCount !== findNext, { findCount, findNext });
  await shot(page, 'task13-browser-find.png');
  await page.evaluate(`document.getElementById('bpFindClose').click()`);

  // Bing keyword search (clean /search URL).
  await ipc(page, 'browser_tab_create', { url: '研伴 测试' });
  await sleep(2500);
  panelState = await ipc(page, 'browser_panel_state');
  const bingTab = panelState.tabs.find((tab) => tab.id === panelState.active);
  check('B36 关键词走 Bing 干净搜索页', bingTab && /^https:\/\/(www|cn)\.bing\.com\/search\?q=/.test(bingTab.url) && !/bing\.com\/\?$/.test(bingTab.url), bingTab && bingTab.url);
  await shot(page, 'task13-browser-bing.png');
  await page.evaluate(`document.querySelector('.bp-tab.on [data-close]').click()`);
  await sleep(600);

  // History completion in the address bar.
  await page.evaluate(`(() => { const a=document.getElementById('bpAddr'); a.focus(); a.value='127.0.0.1'; a.dispatchEvent(new Event('input',{bubbles:true})); return true; })()`);
  await waitFor(page, `document.getElementById('bpSuggest').classList.contains('open')`, 8000, 'history completion');
  const suggestRows = await page.evaluate(`document.querySelectorAll('#bpSuggest button').length`);
  check('B36 地址栏历史补全', suggestRows > 0, { rows: suggestRows });
  await shot(page, 'task13-browser-history-suggest.png');
  await page.evaluate(`document.getElementById('bpAddr').blur(); document.getElementById('bpSuggest').classList.remove('open');`);
  const historyAll = await ipc(page, 'browser_history', { query: '', limit: 100 });
  check('B37 历史真实落库', historyAll.history.length >= 3, historyAll.history.length);
  const deleteHistory = await ipc(page, 'browser_history_delete', { id: historyAll.history[0].id });
  check('B37 历史可单删', deleteHistory.removed === true, deleteHistory);

  // Downloads to the system Downloads directory with DB progress.
  const download = await ipc(page, 'browser_download_url', { url: downloadUrl });
  const downloadRecord = await ipc(page, 'browser_downloads');
  const recorded = downloadRecord.downloads.find((item) => item.file_name === download.file_name);
  check('B37 下载真实落盘并有记录（系统下载目录）', fs.existsSync(download.path) && fs.statSync(download.path).size === fileBytes.length && /Downloads/i.test(download.path) && recorded && recorded.status === 'done' && recorded.received_bytes === fileBytes.length, { path: download.path, record: recorded });
  await page.evaluate(`document.getElementById('bpDownloadsBtn').click()`);
  await waitFor(page, `document.getElementById('bpPop').classList.contains('open') && document.getElementById('bpPop').innerText.includes('.bin')`, 8000, 'downloads popup');
  const downloadsText = await page.evaluate(`document.getElementById('bpPop').innerText`);
  check('B37 下载弹窗显示真实文件名与完成状态', downloadsText.includes(download.file_name) && downloadsText.includes('已完成'), downloadsText);
  await shot(page, 'task13-browser-downloads.png');
  await page.evaluate(`document.getElementById('bpPop').classList.remove('open')`);

  // Add current page to conversation as an attachment chip.
  await page.evaluate(`document.querySelector('.bp-tab.on').click()`);
  await sleep(500);
  await page.evaluate(`document.getElementById('bpAddChat').click()`);
  await waitFor(page, `(window.__yanbanBrowserAttachments ? window.__yanbanBrowserAttachments().length : 0) >= 1`, 8000, 'browser attachment stored');
  const attachmentInfo = await page.evaluate(`({ stored: window.__yanbanBrowserAttachments(), chips: document.querySelectorAll('.chip-row .chip[data-browser-attachment]').length })`);
  check('B39 面板「添加到对话」生成附件 chip', attachmentInfo.stored.length >= 1 && attachmentInfo.chips >= 1 && attachmentInfo.stored[0].text.includes(testUrl), { stored: attachmentInfo.stored.map((item) => item.name), chips: attachmentInfo.chips });
  await shot(page, 'task13-browser-add-to-chat.png');

  // Real model round-trip proves the browser attachment reaches the prompt and can be quoted.
  // Use direct connection for the real model call; manual proxy is restored afterwards.
  await mutatePrefs(page, (prefs) => { prefs.proxy_mode = 'direct'; prefs.proxy_url = 'http://127.0.0.1:7890'; });
  const registry = await ipc(page, 'model_registry');
  const channel = registry.channels.find((item) => item.id === 'magpie:workbuddy' && item.models.length) || registry.channels.find((item) => item.id === 'magpie' && item.models.length) || registry.channels.find((item) => item.models.length);
  if (!channel || !channel.models.length) throw new Error('没有可用模型通道，无法验证浏览器附件引用');
  const modelId = channel.models[0].id;
  const effort = channel.models[0].efforts && channel.models[0].efforts.length ? channel.models[0].efforts[0].value : null;
  const submitted = await ipc(page, 'submit_task', {
    message: '请严格引用附件中的页面标题原文回答，只输出标题。',
    channelId: channel.id, model: modelId, reasoningEffort: effort,
    attachments: attachmentInfo.stored, expertId: 'general', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true
  });
  const sendTaskId = submitted.current_task_id;
  let sendReply = null;
  for (let i = 0; i < 120; i++) {
    const state = await ipc(page, 'session_state');
    const task = state.tasks.find((item) => item.id === sendTaskId);
    if (task && !['running', 'queued', 'paused'].includes(task.state)) {
      sendReply = state.messages.filter((item) => item.role === 'assistant').map((item) => item.text).join(' ');
      break;
    }
    await sleep(1000);
  }
  check('B39 发送后模型能引用添加的页面内容', Boolean(sendReply && /Task13 Real Page/.test(sendReply)), { reply: sendReply ? sendReply.slice(0, 200) : null });
  await mutatePrefs(page, (prefs) => { prefs.proxy_mode = 'manual'; prefs.proxy_url = 'http://127.0.0.1:7890'; });

  // Agent shares the same panel and can be taken over (badgelogic via real tool path).
  const agentOpen = await ipc(page, 'browser_tool_call', { name: 'browser_open', args: { url: testUrl + '?agent=1' }, taskId: 'task13-verify' });
  const agentState = await ipc(page, 'browser_panel_state');
  check('B36 智能体与主人共用同一面板并标记使用中', agentOpen && agentState.tabs.some((tab) => tab.agent), agentState.tabs.map((tab) => ({ title: tab.title, agent: tab.agent })));
  const snapshot = await ipc(page, 'browser_tool_call', { name: 'browser_snapshot', args: {}, taskId: 'task13-verify' });
  const clickTarget = (snapshot.items || []).find((item) => item.label.includes('按钮'));
  const snapshotClick = clickTarget ? await ipc(page, 'browser_tool_call', { name: 'browser_click', args: { snapshot_id: clickTarget.id }, taskId: 'task13-verify' }) : null;
  await sleep(500);
  const afterSnapshotClick = await ipc(page, 'browser_read');
  check('B39 结构化 Snapshot 编号点击真实生效', !!clickTarget && snapshotClick && afterSnapshotClick.text.includes('已点击'), { target: clickTarget, text: afterSnapshotClick.text.slice(0, 120) });
  await ipc(page, 'browser_agent_takeover');
  const blocked = await ipcError(page, 'browser_tool_call', { name: 'browser_read', args: {}, taskId: 'task13-verify' });
  check('B36 主人接管后智能体操作暂停', !blocked.ok && /接管|暂停/.test(blocked.error), blocked.error);
  await ipc(page, 'browser_agent_resume');
  await shot(page, 'task13-browser-agent.png');

  // B39 扫码/验证码页面智能体停下交接主人。
  await ipc(page, 'browser_tab_create', { url: 'http://127.0.0.1:' + server.address().port + '/challenge' });
  await sleep(1200);
  const handoff = await ipc(page, 'browser_tool_call', { name: 'browser_snapshot', args: {}, taskId: 'task13-verify' });
  const handoffState = await ipc(page, 'browser_panel_state');
  check('B39 扫码/验证码页智能体停下并交接主人', handoff.handoff === true && /验证码|扫码|二次验证/.test(handoff.message) && handoffState.agent_paused === true, { handoff: handoff.handoff, message: handoff.message, paused: handoffState.agent_paused });
  await page.evaluate(`document.querySelector('.bp-tab.on [data-close]').click()`);
  await ipc(page, 'browser_agent_resume');
  await sleep(400);

  // Three-tier layout screenshots and non-overlap checks.
  const setViewport = async (width, height) => {
    await page.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false });
    await sleep(450);
  };
  await page.evaluate(`window.__yanbanBrowserPanel.open()`);
  await setViewport(1440, 900);
  const wide = await page.evaluate(`(() => { const m=document.querySelector('.main').getBoundingClientRect(); const p=document.getElementById('browserPanel'); const r=p.getBoundingClientRect(); return { main: m.width, panel: r.width, panelPos: getComputedStyle(p).position, overflow: document.documentElement.scrollWidth > innerWidth + 1 }; })()`);
  check('三档布局：桌面宽面板并排且对话区≥460px', wide.main >= 460 && wide.panel > 300 && wide.panelPos !== 'fixed' && !wide.overflow, wide);
  await shot(page, 'task13-layout-wide.png');
  await setViewport(1100, 800);
  const medium = await page.evaluate(`(() => { const p=document.getElementById('browserPanel'); const r=p.getBoundingClientRect(); return { pos: getComputedStyle(p).position, width: r.width, left: r.left, right: r.right, overflow: document.documentElement.scrollWidth > innerWidth + 1 }; })()`);
  check('三档布局：中等窗浏览器面板浮层不溢出', medium.pos === 'fixed' && medium.left >= 0 && medium.right <= 1101 && !medium.overflow, medium);
  await shot(page, 'task13-layout-medium.png');
  await setViewport(720, 800);
  const narrow = await page.evaluate(`(() => { const p=document.getElementById('browserPanel'); const r=p.getBoundingClientRect(); const top=document.querySelector('.topbar'); return { width: r.width, inner: innerWidth, pos: getComputedStyle(p).position, pen: !!top.querySelector('[data-pen],.pen-btn,.topbar-pen'), newNav: !!document.querySelector('.nav-item[data-id="new"]'), overflow: document.documentElement.scrollWidth > innerWidth + 1 }; })()`);
  check('三档布局：窄窗全屏面板、无笔图标、侧栏新建保留', narrow.width === narrow.inner && narrow.pos === 'fixed' && !narrow.pen && narrow.newNav && !narrow.overflow, narrow);
  await shot(page, 'task13-layout-narrow.png');
  await page.send('Emulation.clearDeviceMetricsOverride');
  await sleep(400);
  await page.evaluate(`window.__yanbanBrowserPanel.close()`);

  /* 9. 设置菜单无「多 Agent 编排」，智能体页团队管理保留 */
  const menuText = await page.evaluate(`document.getElementById('settingsNav').innerText`);
  check('设置菜单无单独的「多 Agent 编排」入口', !menuText.includes('多 Agent 编排'), menuText);
  await page.evaluate(`window.openSettingsModal('agent')`);
  await waitFor(page, `document.getElementById('settingsMain').innerText.includes('智能体团队管理')`, 8000, 'agent team switch');
  const agentPage = await page.evaluate(`(() => ({ text: document.getElementById('settingsMain').innerText, switch: !!document.querySelector('[data-wb-key="agentTeam"]') }))()`);
  check('编排功能保留：智能体页团队管理开关仍在', agentPage.text.includes('智能体团队管理') && agentPage.switch, { text: agentPage.text.slice(0, 200), switch: agentPage.switch });
  await page.evaluate(`document.getElementById('settingsClose').click()`);
  await page.evaluate(`document.getElementById('settingsOverlay').classList.remove('open')`);

  /* 10. 重启：onboarding 不再弹、代理回显、浏览器标签/书签/缩放/适配/历史恢复 */
  const beforeRestartTabs = (await ipc(page, 'browser_panel_state')).tabs.length;
  await page.ws.close();
  page = await startApp(false);
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core after restart');
  await sleep(1800);
  const overlays = await page.evaluate(`({ login: document.getElementById('loginOverlay').classList.contains('open'), asst: document.getElementById('asstGuideOverlay').classList.contains('open'), model: document.getElementById('setupOverlay').classList.contains('open') })`);
  check('重启后 onboarding 不再重复弹出', !overlays.login && !overlays.asst && !overlays.model, overlays);
  const restartPrefs = await ipc(page, 'preferences_get');
  check('B07 手动代理重启保持并回显', restartPrefs.proxy_mode === 'manual' && restartPrefs.proxy_url === 'http://127.0.0.1:7890', { mode: restartPrefs.proxy_mode, url: restartPrefs.proxy_url });
  await page.evaluate(`window.__yanbanBrowserPanel.open()`);
  await sleep(1800);
  const restored = await ipc(page, 'browser_panel_state');
  check('B36 重启恢复上次标签（默认开启）', restored.tabs.length === beforeRestartTabs && restored.tabs.some((tab) => tab.url.startsWith(testUrl)), { before: beforeRestartTabs, after: restored.tabs.length, tabs: restored.tabs.map((tab) => tab.url) });
  const restoredFirst = restored.tabs.find((tab) => tab.url.startsWith(testUrl));
  check('B38 重启保持每标签缩放与适配模式', restoredFirst && restoredFirst.zoom === 150 && restoredFirst.adapt_mode === 'desktop', restoredFirst);
  const restoredBookmarks = restored.bookmarks || [];
  check('B37 重启后书签仍保留', restoredBookmarks.some((item) => item.url === testUrl), restoredBookmarks);
  await waitFor(page, `document.querySelectorAll('.bp-bm-chip').length >= 1`, 8000, 'bookmark bar restored');
  const restoredHistory = await ipc(page, 'browser_history', { query: '', limit: 100 });
  check('B37 重启后历史仍保留', restoredHistory.history.length >= 2, restoredHistory.history.length);
  const downloadsAfter = await ipc(page, 'browser_downloads');
  check('B37 重启后下载记录仍保留', downloadsAfter.downloads.some((item) => item.file_name === download.file_name), downloadsAfter.downloads.length);
  await shot(page, 'task13-restart-restored.png');
  const cleared = await ipc(page, 'browser_history_clear');
  check('B37 历史可全清', cleared.removed >= 0 && (await ipc(page, 'browser_history', { query: '', limit: 10 })).history.length === 0, cleared);

  finish(true, null);
})().catch((error) => {
  console.error('TASK13 UI VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});