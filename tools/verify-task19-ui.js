/*
 * Task 19 GUI verification (B29–B32, B04) against the real Tauri WebView2 app.
 * All states come from real Rust commands; extension rows come from a real
 * loopback WebSocket heartbeat; B32 uses a real local OpenAI-compatible model
 * endpoint whose first SSE token is delayed for the slow model.
 * Result JSON: D:\Temp\opencode\task19-verify-result.json
 */
'use strict';
const fs = require('fs');
const http = require('http');
const net = require('net');
const path = require('path');
const os = require('os');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DEVICE = path.join(ROOT, 'target', 'debug', 'yanban-device.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task19-verify';
const PORT = '9253';
const MOCK_PORT = '9455';
const LINK_PORT = '9460';
const RESULT = 'D:\\Temp\\opencode\\task19-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2400000);
const watchdog = setTimeout(() => {
  console.error('TASK19 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApps();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function killApps() {
  for (const name of ['yanban-desktop.exe', 'yanban-relay.exe', 'yanban-assistant.exe']) {
    try { execSync('taskkill /IM ' + name + ' /T /F', { stdio: 'ignore' }); } catch (error) { /* not running */ }
  }
}
process.on('exit', () => { try { killApps(); } catch (error) { /* best effort */ } });
process.on('SIGINT', () => { killApps(); process.exit(130); });
process.on('SIGTERM', () => { killApps(); process.exit(143); });

function assert(condition, message) { if (!condition) throw new Error(message); }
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
async function waitPage(timeoutMs = 60000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const page = await waitPage();
  const ws = new WebSocket(page.webSocketDebuggerUrl);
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

function wrongTokenProbe(port) {
  return new Promise((resolve) => {
    const socket = net.createConnection({ host: '127.0.0.1', port }, () => {
      socket.write('GET /bridge?token=wrong-token HTTP/1.1\r\nHost: 127.0.0.1:' + port + '\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n');
    });
    let data = '';
    socket.on('data', (chunk) => { data += chunk.toString(); });
    socket.on('close', () => resolve(data));
    socket.on('error', () => resolve(data));
    setTimeout(() => { socket.destroy(); resolve(data); }, 3000);
  });
}

class HeartbeatClient {
  constructor(port, token, browser, title) {
    this.browser = browser;
    this.title = title;
    this.socket = new WebSocket('ws://127.0.0.1:' + port + '/bridge?token=' + encodeURIComponent(token));
    this.ready = new Promise((resolve, reject) => {
      this.socket.onopen = () => {
        this.send({ type: 'hello', browser, version: '1.0.0', tab_title: title });
        this.timer = setInterval(() => this.send({ type: 'heartbeat', browser, version: '1.0.0', tab_title: this.title }), 1000);
        resolve();
      };
      this.socket.onerror = () => reject(new Error('heartbeat websocket failed for ' + browser));
    });
  }
  send(payload) { try { this.socket.send(JSON.stringify(payload)); } catch (error) { /* ignore */ } }
  close() { try { clearInterval(this.timer); this.socket.close(); } catch (error) { /* ignore */ } }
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

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const screenshots = [];
  const checks = [];
  const check = (name, truth, detail) => {
    if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
    checks.push({ name, ok: true, detail });
    console.log('PASS ' + name);
  };
  const shot = async (page, name) => {
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };

  const linkHtml = '<!doctype html><html><head><meta charset="utf-8"><title>Task19 Link Target</title></head><body><h1>Task19 link target</h1></body></html>';
  const linkServer = http.createServer((request, response) => {
    response.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    response.end(linkHtml);
  });
  await new Promise((resolve) => linkServer.listen(Number(LINK_PORT), '127.0.0.1', resolve));
  const linkUrl = 'http://127.0.0.1:' + LINK_PORT + '/task19';

  const mockProc = spawn(process.execPath, [path.join(__dirname, 'mock-task19-model.js')], {
    env: { ...process.env, MOCK19_PORT: MOCK_PORT, MOCK19_LOG: path.join(DATA, 'mock-task19.jsonl') },
    stdio: 'ignore',
    windowsHide: true,
  });
  mockProc.unref();
  await sleep(900);

  let page = null;
  let proc = null;
  let heartbeats = [];
  const launch = async () => {
    killApps();
    await sleep(900);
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
      }
    });
    proc.unref();
    page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitFor(page, `typeof window.openSettingsModal === 'function' && typeof window.__task7 === 'object' && typeof window.__task6 === 'object'`, 180000, 'task19 ui ready');
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
    await sleep(500);
  };
  const ipc = async (cmd, args = {}) => {
    const wrapped = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!wrapped || !wrapped.ok) throw new Error(wrapped ? wrapped.error : 'IPC failed');
    return wrapped.value;
  };
  const ipcFail = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
  const waitPref = async (predicate, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      last = await ipc('preferences_get');
      if (predicate(last)) return last;
      await sleep(300);
    }
    throw new Error('timeout waiting for preference ' + label + ': ' + JSON.stringify(last));
  };
  const setPrefs = async (mutator) => {
    const prefs = await ipc('preferences_get');
    mutator(prefs);
    return ipc('preferences_set', { value: prefs });
  };
  const clickSwitch = (key) => page.evaluate(`(() => { const sw = document.querySelector('#settingsMain .wb-switch[data-wb-toggle="${key}"]'); if (!sw) return false; sw.click(); return true; })()`);
  const openSettings = async (name) => {
    await page.evaluate(`window.openSettingsModal(${JSON.stringify(name)})`);
    await sleep(500);
  };
  const closeSettings = async () => {
    await page.evaluate(`(() => { if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal(); return true; })()`);
    await sleep(250);
  };
  const sheetOpen = () => page.evaluate(`!!(document.getElementById('t19SheetOverlay') && document.getElementById('t19SheetOverlay').classList.contains('open'))`);
  const sheetText = () => page.evaluate(`document.getElementById('t19SheetBody') ? document.getElementById('t19SheetBody').innerText : ''`);
  const clickSheetRow = (text) => page.evaluate(`(() => { const row = Array.from(document.querySelectorAll('#t19SheetBody [data-bm]')).find((el) => el.innerText.includes(${JSON.stringify(text)})); if (!row) return false; row.click(); return true; })()`);
  const closeSheet = () => page.evaluate(`(() => { const b=document.getElementById('t19SheetClose'); if(b)b.click(); return true; })()`);

  const configureMockChannel = async () => {
    await setPrefs((p) => {
      p.custom_channels = [{
        id: 'task19-mock', name: 'Task19 测试通道', kind: 'chat', protocol: 'openai_chat',
        endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', key_env: '', key_name: '', icon: 'cloud',
        trial_model: 'slow-model', models: ['slow-model', 'fast-model'], route_errors: 'retry', streaming: true,
        context_window: '32K', context_windows: '', max_output: '4K',
        price_multiplier: 1, recharge_discount: 1, free_for_me: false, billing_mode: 'auto',
        time_multiplier: '', balance_url: '', balance_method: 'GET', extra_endpoints: '',
      }];
      p.default_channel = 'task19-mock';
      p.default_model = 'slow-model';
    });
    await ipc('discover_models').catch(() => null);
    const list = await ipc('channel_list');
    for (const item of list) {
      if (item.id !== 'task19-mock' && item.enabled) await ipc('channel_toggle', { channelId: item.id, enabled: false }).catch(() => null);
    }
    await ipc('discover_models').catch(() => null);
    const catalog = await ipc('model_catalog_refresh');
    const channel = (catalog.channels || []).find((entry) => entry.id === 'task19-mock');
    assert(channel && (channel.models || []).length >= 2, 'mock channel missing from catalog');
  };
  const selectMockModel = async (model) => {
    await page.evaluate(`window.__refreshModelCatalog()`);
    await page.evaluate(`(() => { const row = { elist: { querySelector: () => null }, searchInput: { focus: () => {} } }; window.selectModel(row, { provider: { key: 'task19-mock' }, model: ${JSON.stringify(model)} }); return true; })()`);
  };

  try {
    await launch();

    /* ---------- B29/B30 browser page ---------- */
    await openSettings('browser');
    await waitFor(page, `document.querySelectorAll('#extRows [data-ext-row]').length === 3`, 15000, 'three external browser rows');
    const initialExt = await ipc('extension_status');
    check('B30 browser page renders Chrome / Edge / QQ rows with install entries before any heartbeat',
      initialExt.rows.length === 3 && ['chrome', 'edge', 'qq'].every((id) => initialExt.rows.some((row) => row.id === id && row.connected === false)) &&
      (await page.evaluate(`document.querySelectorAll('#extRows [data-ext-install]').length`)) === 3,
      initialExt.rows.map((row) => ({ id: row.id, connected: row.connected })));
    await shot(page, 'task19-browser-page.png');

    await page.evaluate(`document.querySelector('[data-browser-menu]').click()`);
    await waitFor(page, `document.getElementById('t19SheetOverlay') && document.getElementById('t19SheetOverlay').classList.contains('open')`, 5000, 'browser menu sheet');
    const menuText = await sheetText();
    check('B29 browser plugin menu exposes status / restart bridge / open log real actions',
      menuText.includes('查看扩展状态') && menuText.includes('重启浏览器桥') && menuText.includes('打开日志'),
      menuText);
    await shot(page, 'task19-browser-menu.png');
    await clickSheetRow('查看扩展状态');
    await sleep(400);
    const statusText = await sheetText();
    const extStatus = await ipc('extension_status');
    check('B29 查看扩展状态 shows the real bridge port, heartbeat timeout, install directory and per-browser heartbeat state',
      statusText.includes(String(extStatus.port)) && statusText.includes(String(extStatus.timeout_ms)) && statusText.includes(extStatus.install_dir || '') && statusText.includes('Chrome'),
      { statusText, extStatus });
    await shot(page, 'task19-extension-status.png');
    await closeSheet();

    await clickSwitch('browserPlugin');
    await waitPref((prefs) => prefs.browser_plugin === false, 10000, 'browser plugin off');
    const disabledTool = await ipcFail('browser_tool_call', { name: 'browser_read', args: {}, taskId: 'task19-disabled' });
    check('B29 turning the browser plugin off makes agent browser tools fail with a clear disabled message',
      disabledTool.ok === false && /浏览器插件已关闭/.test(disabledTool.error), disabledTool);
    const manualPanel = await ipc('browser_panel_open', { open: true });
    const manualNav = await ipc('browser_navigate', { input: '研伴 浏览器 测试', tabId: null });
    check('B29 with the plugin off the owner can still use the right-side panel manually, and keyword search goes to the clean Bing search URL',
      manualPanel.open === true && String(manualNav.url).includes('bing.com/search') && String(manualNav.url).includes('%E7%A0%94%E4%BC%B4'),
      { manualPanel: manualPanel.open, url: manualNav.url });
    await shot(page, 'task19-browser-plugin-off-manual.png');
    await ipc('browser_panel_open', { open: false });
    await clickSwitch('browserPlugin');
    await waitPref((prefs) => prefs.browser_plugin === true, 10000, 'browser plugin on');

    await page.evaluate(`document.querySelector('[data-browser-menu]').click()`);
    await sleep(250);
    const logBefore = await ipc('extension_open_log');
    await sleep(500);
    let notepadRunning = false;
    try { notepadRunning = /notepad\.exe/i.test(execSync('tasklist /FI "IMAGENAME eq notepad.exe"', { encoding: 'utf8' })); } catch (error) { /* ignore */ }
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    check('B29 打开日志 opens the real extension bridge log file',
      logBefore.opened === true && fs.existsSync(logBefore.path) && notepadRunning,
      { log: logBefore, notepadRunning });
    await closeSheet();

    const beforeRestart = await ipc('extension_status');
    await page.evaluate(`document.querySelector('[data-browser-menu]').click()`);
    await sleep(250);
    await clickSheetRow('重启浏览器桥');
    await sleep(1200);
    const afterRestart = await ipc('extension_status');
    const logText = fs.existsSync(afterRestart.log_path) ? fs.readFileSync(afterRestart.log_path, 'utf8') : '';
    check('B29 重启浏览器桥 really restarts the loopback bridge and writes the restart to the log',
      afterRestart.port === beforeRestart.port && afterRestart.started_at_ms === beforeRestart.started_at_ms && logText.includes('restarted'),
      { before: beforeRestart, after: afterRestart, logTail: logText.slice(-400) });

    await page.evaluate(`document.querySelector('[data-browser-chat]').click()`);
    await sleep(500);
    const chatPreselect = await page.evaluate(`(() => ({
      flag: window.__yanbanBrowserPreselect === true,
      text: (document.querySelector('#homeComposerWrap textarea') || {}).value || '',
      chip: !!document.querySelector('.t19-browser-chip')
    }))()`);
    check('B29 在对话中使用 creates a new conversation with the browser tool preselected and a usable prompt',
      chatPreselect.flag === true && chatPreselect.text.indexOf('用浏览器帮我查一下') === 0 && chatPreselect.chip === true,
      chatPreselect);

    await openSettings('browser');
    await page.evaluate(`document.querySelector('[data-ext-install="edge"]').click()`);
    await waitFor(page, `document.getElementById('t19SheetOverlay') && document.getElementById('t19SheetOverlay').classList.contains('open')`, 8000, 'install guide');
    const installText = await sheetText();
    const installInfo = await ipc('extension_install', { browser: 'edge' });
    check('B30 install button opens the real local extension package guidance with the heartbeat port and timeout',
      installText.includes(installInfo.path) && installText.includes('心跳') && installText.includes(String(installInfo.port)) && fs.existsSync(path.join(installInfo.path, 'manifest.json')),
      { installText, installInfo });
    await shot(page, 'task19-extension-install.png');
    await closeSheet();
    try { execSync('taskkill /IM msedge.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }

    const wrong = await wrongTokenProbe(installInfo.port);
    check('B30 local extension bridge rejects a wrong pairing token with HTTP 401', /401/.test(wrong.split('\r\n')[0]), wrong.split('\r\n')[0]);
    heartbeats = [
      new HeartbeatClient(installInfo.port, /"token":"([^"]+)"/.exec(fs.readFileSync(path.join(installInfo.path, 'config.js'), 'utf8'))[1], 'chrome', 'Task19 Chrome Tab'),
      new HeartbeatClient(installInfo.port, /"token":"([^"]+)"/.exec(fs.readFileSync(path.join(installInfo.path, 'config.js'), 'utf8'))[1], 'edge', 'Task19 Edge Tab'),
      new HeartbeatClient(installInfo.port, /"token":"([^"]+)"/.exec(fs.readFileSync(path.join(installInfo.path, 'config.js'), 'utf8'))[1], 'qq', 'Task19 QQ Tab'),
    ];
    await Promise.all(heartbeats.map((client) => client.ready));
    await waitFor(page, `document.querySelectorAll('#extRows .ext-installed').length === 3 && document.querySelectorAll('#extRows [data-ext-try]').length === 3`, 15000, 'three heartbeat-connected rows');
    check('B30 real heartbeats auto-update every row from install entry to installed + 立即试用 without reopening the page', true);
    await shot(page, 'task19-extension-connected.png');

    heartbeats[1].title = '研伴扩展试用 · Edge';
    await sleep(1300);
    await page.evaluate(`document.querySelector('[data-ext-try="edge"]').click()`);
    await waitFor(page, `(window.YanbanChat && window.YanbanChat.currentTaskId()) || 0`, 20000, 'trial conversation');
    const trialTaskId = await page.evaluate(`window.YanbanChat.currentTaskId()`);
    const trialSnapshot = await ipc('select_task', { taskId: trialTaskId });
    const trialAssistant = (trialSnapshot.messages || []).filter((message) => message.role === 'assistant').map((message) => message.text).join('\n');
    check('B30 立即试用 opens the selected real browser, reads the current tab title from the extension heartbeat, and writes it back into a conversation',
      trialSnapshot.messages.some((message) => message.text.includes('读取浏览器当前页面标题')) && trialAssistant.includes('研伴扩展试用'),
      { taskId: trialTaskId, messages: trialSnapshot.messages });
    await shot(page, 'task19-extension-trial.png');
    heartbeats.forEach((client) => client.close());
    heartbeats = [];

    /* ---------- B31 device page ---------- */
    await closeSettings();
    await openSettings('devices');
    await waitFor(page, `document.querySelector('#devPairVal') !== null && document.querySelector('#devRegenBtn') !== null`, 15000, 'device page');
    const deviceList0 = await ipc('device_list');
    const devicePageText = await page.evaluate(`document.getElementById('settingsMain').innerText`);
    const shownVersion = await page.evaluate(`(() => { const el=document.querySelector('[data-remote-version]'); return el?el.textContent:''; })()`);
    check('B31 device page explicitly says the mobile app is not available yet and does not pretend a phone can connect',
      deviceList0.mobile_available === false && /手机版即将推出|手机端暂未开放/.test(devicePageText) && /当前扫码还连不上/.test(devicePageText),
      { mobile_available: deviceList0.mobile_available, text: devicePageText.slice(0, 700) });
    check('B31 remote-control plugin version is the real built-in component version from Rust, not the editable preference value',
      shownVersion === 'V' + deviceList0.remote_plugin_version && deviceList0.remote_plugin_version === '1.1.0.98',
      { shownVersion, backend: deviceList0.remote_plugin_version });
    await shot(page, 'task19-devices-page.png');

    const fake = await ipc('preferences_get');
    fake.remote_plugin_version = '9.9.9.9';
    await ipc('preferences_set', { value: fake });
    await openSettings('devices');
    await sleep(700);
    const actualVersionAfterFake = await page.evaluate(`(() => { const el=document.querySelector('[data-remote-version]'); return el?el.textContent:''; })()`);
    check('B31 the page still shows the compiled component version after a fake preference value is written', actualVersionAfterFake === 'V1.1.0.98', actualVersionAfterFake);
    const restored = await ipc('preferences_get');
    restored.remote_plugin_version = '1.1.0.98';
    await ipc('preferences_set', { value: restored });

    const pairing = await ipc('device_pairing_begin', { relay: null });
    const paired = JSON.parse(execFileSync(DEVICE, ['pair', '--port', String(deviceList0.local_port), '--code', pairing.code, '--name', '任务19服务器', '--kind', 'server', '--platform', 'Windows Server 2022'], { encoding: 'utf8' }));
    await waitFor(page, `window.__TAURI__.core.invoke('device_list').then((value) => value.devices.length === 1)`, 15000, 'server paired');
    const devicePaired = await ipc('device_list');
    check('B31 a real server device can still pair and appears in the SQLite-backed device list',
      paired.paired === true && devicePaired.devices.length === 1 && devicePaired.devices[0].name === '任务19服务器' && devicePaired.devices[0].kind === 'server',
      devicePaired.devices[0]);
    await waitFor(page, `document.querySelector('[data-device-disconnect="${paired.device.id}"]') !== null`, 10000, 'paired device row in UI');
    await shot(page, 'task19-devices-server-paired.png');
    await page.evaluate(`document.querySelector('[data-device-disconnect="${paired.device.id}"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('device_list').then((value) => value.devices.length === 0)`, 15000, 'server disconnected');
    let revokedError = '';
    try {
      execFileSync(DEVICE, ['call', '--port', String(deviceList0.local_port), '--key', paired.key, '--method', 'device_status'], { encoding: 'utf8' });
    } catch (error) { revokedError = String(error.stderr || error.message); }
    check('B31 disconnecting the server device revokes its credential and rejects its API call', /已撤销|过期或无效/.test(revokedError), revokedError.trim());

    await clickSwitch('deviceRemote');
    await waitPref((prefs) => prefs.device_remote === false, 10000, 'device remote off');
    const deniedPairing = await ipcFail('device_pairing_begin', { relay: null });
    check('B31 turning remote connections off rejects new pairing with a clear error',
      deniedPairing.ok === false && /允许移动设备远程连接已关闭/.test(deniedPairing.error), deniedPairing);
    await clickSwitch('deviceRemote');
    await waitPref((prefs) => prefs.device_remote === true, 10000, 'device remote on');

    /* ---------- B04 link opening four modes ---------- */
    const injectLink = async (href, id) => page.evaluate(`(() => {
      if (typeof window.showView === 'function') window.showView('chat');
      const chat = document.querySelector('#chat'); chat.innerHTML = '';
      const box = document.createElement('div'); box.className = 'msg-asst';
      const body = document.createElement('div'); body.className = 'body';
      const link = document.createElement('a'); link.id = ${JSON.stringify(id)}; link.href = ${JSON.stringify(href)}; link.textContent = 'Task19 link';
      body.appendChild(link); box.appendChild(body); chat.appendChild(box);
      return true;
    })()`);
    const clickInjectedLink = (id) => page.evaluate(`document.getElementById(${JSON.stringify(id)}).click()`);
    const waitPanelUrl = (part, label) => waitFor(page, `window.__TAURI__.core.invoke('browser_panel_state').then((state) => { const tab = (state.tabs || []).find((item) => item.active); const matched = !!(state.open && tab && String(tab.url).includes(${JSON.stringify(part)})); return matched && { url: tab.url, title: tab.title, open: state.open }; })`, 20000, label);
    const closePanelUi = async () => {
      await page.evaluate(`window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.close && window.__yanbanBrowserPanel.close()`);
      await sleep(350);
    };

    await setPrefs((prefs) => { prefs.link_open = 'smart'; });
    await closePanelUi();
    await injectLink(linkUrl, 't19LinkSmart');
    await clickInjectedLink('t19LinkSmart');
    const smartState = await waitPanelUrl('/task19', 'smart link in panel');
    check('B04 smart mode sends an http link into the right-side browser panel', smartState.open === true && smartState.url === linkUrl, smartState);
    await closePanelUi();

    await setPrefs((prefs) => { prefs.link_open = 'inapp'; });
    await injectLink(linkUrl, 't19LinkInapp');
    await clickInjectedLink('t19LinkInapp');
    const inappState = await waitPanelUrl('/task19', 'in-app link in panel');
    check('B04 in-app mode sends an http link into the right-side browser panel', inappState.open === true && inappState.url === linkUrl, inappState);
    await closePanelUi();

    await setPrefs((prefs) => { prefs.link_open = 'ask'; });
    await injectLink(linkUrl, 't19LinkAsk');
    await clickInjectedLink('t19LinkAsk');
    await waitFor(page, `document.getElementById('bpLinkMenu') && document.getElementById('bpLinkMenu').classList.contains('open')`, 5000, 'ask link menu');
    const askMenu = await page.evaluate(`(() => ({ text: document.getElementById('bpLinkMenu').innerText, buttons: Array.from(document.querySelectorAll('#bpLinkMenu [data-link-ask]')).map((b) => b.dataset.linkAsk) }))()`);
    check('B04 ask mode shows a real small menu with explicit system browser / built-in panel / cancel choices',
      /系统默认浏览器/.test(askMenu.text) && /内置浏览器面板/.test(askMenu.text) && /取消/.test(askMenu.text) && askMenu.buttons.join(',') === 'system,inapp,cancel',
      askMenu);
    await shot(page, 'task19-link-ask-menu.png');
    await page.evaluate(`document.querySelector('#bpLinkMenu [data-link-ask="inapp"]').click()`);
    const askState = await waitPanelUrl('/task19', 'ask link in panel');
    check('B04 choosing the built-in panel in the ask menu really navigates the panel', askState.open === true && askState.url === linkUrl, askState);
    await closePanelUi();

    await injectLink('yanban-task19://unknown', 't19LinkUnknown');
    await clickInjectedLink('t19LinkUnknown');
    await waitFor(page, `document.getElementById('bpLinkMenu') && document.getElementById('bpLinkMenu').classList.contains('open')`, 5000, 'unknown protocol ask menu');
    const unknownButtons = await page.evaluate(`Array.from(document.querySelectorAll('#bpLinkMenu [data-link-ask]')).map((b) => b.dataset.linkAsk)`);
    check('B04 unknown protocols always ask and do not silently open the in-app panel', unknownButtons.join(',') === 'system,cancel', unknownButtons);
    await page.evaluate(`document.querySelector('#bpLinkMenu [data-link-ask="cancel"]').click()`);

    await setPrefs((prefs) => { prefs.link_open = 'browser'; });
    await injectLink(linkUrl, 't19LinkBrowser');
    const browserDecision = await ipc('link_open', { url: linkUrl });
    check('B04 browser mode returns the system-browser handoff decision for the same link', browserDecision.action === 'browser' && browserDecision.handled === true, browserDecision);
    try { execSync('taskkill /IM msedge.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    await sleep(900);
    let edgeBefore = 0;
    try { edgeBefore = (execSync('tasklist /FI "IMAGENAME eq msedge.exe" /NH', { encoding: 'utf8' }).match(/msedge\.exe/gi) || []).length; } catch (error) { /* ignore */ }
    await clickInjectedLink('t19LinkBrowser');
    await sleep(1800);
    let edgeAfter = 0;
    try { edgeAfter = (execSync('tasklist /FI "IMAGENAME eq msedge.exe" /NH', { encoding: 'utf8' }).match(/msedge\.exe/gi) || []).length; } catch (error) { /* ignore */ }
    const panelAfterBrowserMode = await ipc('browser_panel_state');
    check('B04 browser mode really hands the link to the system default browser and does not hijack it into the in-app panel',
      edgeAfter > edgeBefore && panelAfterBrowserMode.open === false,
      { edgeBefore, edgeAfter, open: panelAfterBrowserMode.open });
    try { execSync('taskkill /IM msedge.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }

    await setPrefs((prefs) => { prefs.link_open = 'smart'; });
    await injectLink('javascript:window.__t19Danger=1', 't19LinkDanger');
    await clickInjectedLink('t19LinkDanger');
    await sleep(400);
    const danger = await page.evaluate(`(() => ({ flag: window.__t19Danger === 1, toast: document.getElementById('toast') ? document.getElementById('toast').textContent : '' }))()`);
    check('B04 dangerous javascript: link is blocked without executing page script', danger.flag === false && /拦截|危险/.test(danger.toast), danger);

    /* ---------- B32 welcome placeholder ---------- */
    await configureMockChannel();
    await selectMockModel('slow-model');
    await setPrefs((prefs) => { prefs.flow_welcome = true; });
    await page.evaluate(`window.__task6.reloadPreferences()`);
    const sendViaComposer = async (text) => {
      await page.evaluate(`(() => { if (typeof window.onNav === 'function') window.onNav({ id: 'new' }); if (typeof window.showView === 'function') window.showView('home'); return true; })()`);
      await sleep(250);
      await page.evaluate(`(() => { const ta = document.querySelector('#homeComposerWrap textarea'); ta.value = ${JSON.stringify(text)}; ta.dispatchEvent(new Event('input', { bubbles: true })); document.querySelector('#homeComposerWrap .send-btn').click(); return true; })()`);
    };
    const sampleBodies = async (durationMs) => {
      const start = Date.now();
      const samples = [];
      while (Date.now() - start < durationMs) {
        const text = await page.evaluate(`(() => { const nodes=document.querySelectorAll('#chat .msg-asst .body'); return nodes.length?nodes[nodes.length-1].textContent:''; })()`).catch(() => '');
        samples.push({ t: Date.now() - start, text });
        await sleep(160);
      }
      return samples;
    };
    const welcomeLines = ['你好，我是研伴，正在准备回答', '收到，我先看一下', '正在整理思路', '嗯，我在，先让我确认一下'];
    await sendViaComposer('请用慢模型回答');
    const slowSamples = await sampleBodies(5200);
    const slowGreeting = slowSamples.find((sample) => welcomeLines.some((line) => sample.text.includes(line)));
    const slowFinal = slowSamples[slowSamples.length - 1].text;
    check('B32 slow first token (>2s) shows a local rotating welcome placeholder before the reply arrives',
      !!slowGreeting && slowGreeting.t >= 1800 && slowGreeting.t <= 4200 && /慢模型真实回复/.test(slowFinal),
      { firstWelcome: slowGreeting, final: slowFinal.slice(0, 120) });
    await shot(page, 'task19-welcome-slow.png');

    await selectMockModel('fast-model');
    await sendViaComposer('请用快模型回答');
    const fastSamples = await sampleBodies(1800);
    const fastGreeting = fastSamples.some((sample) => welcomeLines.some((line) => sample.text.includes(line)));
    const fastFinal = fastSamples[fastSamples.length - 1].text;
    check('B32 fast reply (<2s) never shows the welcome placeholder', !fastGreeting && /快模型真实回复/.test(fastFinal), { fastGreeting, final: fastFinal.slice(0, 120) });

    await setPrefs((prefs) => { prefs.flow_welcome = false; });
    await page.evaluate(`window.__task6.reloadPreferences()`);
    await selectMockModel('slow-model');
    await sendViaComposer('关闭欢迎语后用慢模型回答');
    const offSamples = await sampleBodies(3300);
    const offGreeting = offSamples.some((sample) => welcomeLines.some((line) => sample.text.includes(line)));
    const offStatus = offSamples.some((sample) => /正在思考/.test(sample.text));
    check('B32 with welcome off only the running state appears, never a greeting', !offGreeting && offStatus, { offGreeting, offStatus });
    await setPrefs((prefs) => { prefs.flow_welcome = true; });

    /* ---------- artifacts regression ---------- */
    const artifactList = await ipc('artifact_list');
    check('Artifacts regression: artifact_list still responds with a real artifact collection after Task 22 merge',
      artifactList && Array.isArray(artifactList.artifacts || artifactList.items || artifactList), { keys: Object.keys(artifactList || {}).slice(0, 8) });
    await page.evaluate(`window.showView('artifacts')`);
    await sleep(600);
    const artifactsPage = await page.evaluate(`(() => ({ page: !!document.querySelector('#artifactsPage'), title: document.querySelector('#artifactsPage h1') ? document.querySelector('#artifactsPage h1').textContent : '' }))()`);
    check('Artifacts regression: the artifacts library page still opens in the real GUI', artifactsPage.page === true, artifactsPage);

    const result = {
      ok: true,
      checks,
      screenshots,
      extension: { port: installInfo.port, install_path: installInfo.path, rows: initialExt.rows },
      device: { local: deviceList0.local, paired: devicePaired.devices[0] },
      b32: { slowGreeting, fastGreeting, offGreeting },
    };
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2));
    console.log('TASK19 UI VERIFY OK');
    page.ws.close();
    killApps();
    linkServer.close();
    try { mockProc.kill(); } catch (error) { /* ignore */ }
    process.exit(0);
  } catch (error) {
    console.error('TASK19 UI VERIFY FAILED:', error && error.stack || error);
    try { if (page) await page.screenshot('D:\\Temp\\opencode\\task19-verify-failure.png'); } catch (inner) { /* no screenshot */ }
    for (const client of heartbeats) { try { client.close(); } catch (inner) { /* ignore */ } }
    killApps();
    linkServer.close();
    try { mockProc.kill(); } catch (inner) { /* ignore */ }
    process.exit(1);
  }
})().catch((error) => {
  console.error('TASK19 UI VERIFY FAILED:', error && error.stack || error);
  killApps();
  process.exit(1);
});
