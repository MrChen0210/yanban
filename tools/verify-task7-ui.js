/*
 * Task 7 GUI verification: real built-in WebView2 browser over CDP, real
 * extension heartbeat bridge, real device pairing protocol, real GUI screenshots.
 * Result JSON: D:\Temp\opencode\task7-verify-result.json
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
const DATA = 'D:\\Temp\\opencode\\yanban-task7-verify';
const PORT = '9244';
const RESULT = 'D:\\Temp\\opencode\\task7-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2400000);
const watchdog = setTimeout(() => {
  console.error('TASK7 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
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

function captureWindow(titlePart, file) {
  const script = [
    'param([string]$Title,[string]$Out)',
    'Add-Type -AssemblyName System.Drawing',
    'Add-Type @"',
    'using System;',
    'using System.Runtime.InteropServices;',
    'using System.Text;',
    'public class YanbanWin {',
    '  public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);',
    '  [DllImport("user32.dll")] public static extern bool EnumWindows(EnumWindowsProc cb, IntPtr lParam);',
    '  [DllImport("user32.dll")] public static extern int GetWindowText(IntPtr hWnd, StringBuilder text, int count);',
    '  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);',
    '  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);',
    '  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);',
    '  public struct RECT { public int Left, Top, Right, Bottom; }',
    '}',
    '"@',
    '$script:found = [IntPtr]::Zero',
    '$cb = [YanbanWin+EnumWindowsProc]{ param($h,$l) if([YanbanWin]::IsWindowVisible($h)){ $sb=New-Object System.Text.StringBuilder 512; [void][YanbanWin]::GetWindowText($h,$sb,512); if($sb.ToString() -like "*$Title*"){ $script:found=$h; return $false } }; return $true }',
    '[void][YanbanWin]::EnumWindows($cb,[IntPtr]::Zero)',
    'if($script:found -eq [IntPtr]::Zero){ exit 2 }',
    '[void][YanbanWin]::SetForegroundWindow($script:found)',
    'Start-Sleep -Milliseconds 500',
    '$r=New-Object YanbanWin+RECT',
    '[void][YanbanWin]::GetWindowRect($script:found,[ref]$r)',
    '$w=$r.Right-$r.Left; $h=$r.Bottom-$r.Top',
    'if($w -le 0 -or $h -le 0){ exit 3 }',
    '$bmp=New-Object System.Drawing.Bitmap $w,$h',
    '$g=[System.Drawing.Graphics]::FromImage($bmp)',
    '$g.CopyFromScreen($r.Left,$r.Top,0,0,$bmp.Size)',
    '$bmp.Save($Out,[System.Drawing.Imaging.ImageFormat]::Png)',
    '$g.Dispose(); $bmp.Dispose()'
  ].join('\r\n');
  const scriptFile = 'D:\\Temp\\opencode\\task7-capture-window.ps1';
  fs.writeFileSync(scriptFile, script, 'utf8');
  try {
    execFileSync('powershell', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', scriptFile, titlePart, file], { stdio: 'ignore' });
    return fs.existsSync(file) && fs.statSync(file).size > 1000;
  } catch (error) {
    return false;
  }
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
        this.timer = setInterval(() => this.send({ type: 'heartbeat', browser, version: '1.0.0', tab_title: title }), 1000);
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

  const html = '<!doctype html><html><head><meta charset="utf-8"><title>研伴浏览器测试页 Task7</title></head>' +
    '<body><h1>内置浏览器真实页面</h1><div id="clicked"></div><div id="input-result"></div>' +
    '<button id="click-target" onclick="document.getElementById(\'clicked\').textContent=\'已点击\'">点击我</button>' +
    '<input id="input-target" oninput="document.getElementById(\'input-result\').textContent=this.value"></body></html>';
  const testServer = http.createServer((request, response) => {
    response.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    response.end(html);
  });
  await new Promise((resolve) => testServer.listen(0, '127.0.0.1', resolve));
  const testUrl = 'http://127.0.0.1:' + testServer.address().port + '/';
  const expectedTitle = /<title>([^<]+)<\/title>/.exec(html)[1];

  let page = null;
  let proc = null;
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
        YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json'
      }
    });
    proc.unref();
    page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitFor(page, `typeof window.openSettingsModal === 'function' && typeof window.__task7 === 'object' && document.querySelector('#settingsMain') !== null`, 180000, 'task7 ui ready');
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 180000, 'model catalog ready');
    await sleep(500);
  };
  const ipc = async (cmd, args = {}) => {
    const wrapped = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!wrapped || !wrapped.ok) throw new Error(wrapped ? wrapped.error : 'IPC failed');
    return wrapped.value;
  };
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
  const clickSwitch = (key) => page.evaluate(`(() => { const sw = document.querySelector('#settingsMain .wb-switch[data-wb-toggle="${key}"]'); if (!sw) return false; sw.click(); return true; })()`);

  let heartbeats = [];
  try {
    await launch();

    /* ---------- 1. browser page initial + built-in browser ---------- */
    await page.evaluate(`window.openSettingsModal('browser')`);
    await waitFor(page, `document.querySelectorAll('#extRows [data-ext-row]').length === 3`, 15000, 'three external browser rows');
    const initialExt = await ipc('extension_status');
    check('external browser rows are Chrome / Edge / QQ and all show install entry before any heartbeat',
      initialExt.rows.length === 3 &&
      ['chrome', 'edge', 'qq'].every((id) => initialExt.rows.some((row) => row.id === id && row.connected === false)) &&
      await page.evaluate(`document.querySelectorAll('#extRows [data-ext-install]').length === 3`) === true,
      initialExt.rows.map((row) => ({ id: row.id, connected: row.connected })));
    await shot(page, 'task7-browser-page.png');

    const browserInitial = await ipc('browser_status');
    check('built-in browser starts closed with browser plugin enabled and real WebView2/CDP contract',
      browserInitial.enabled === true && browserInitial.open === false && browserInitial.protocol === 'CDP' && browserInitial.engine === 'WebView2',
      browserInitial);

    const browserOpen = await ipc('browser_tool_call', { name: 'browser_open', args: { url: testUrl }, taskId: 'task7-verify' });
    const browserRead = await ipc('browser_tool_call', { name: 'browser_read', args: {}, taskId: 'task7-verify' });
    check('Agent browser tool opens a real page and read-back title matches the actual page title',
      browserOpen.url === testUrl && browserRead.title === expectedTitle && /内置浏览器真实页面/.test(browserRead.text),
      { url: browserRead.url, title: browserRead.title, expected: expectedTitle, text: browserRead.text.slice(0, 80) });
    const browserStatusOpen = await ipc('browser_status');
    check('built-in browser window is really open and exposes its own CDP port', browserStatusOpen.open === true && browserStatusOpen.port >= 1024, browserStatusOpen);

    const clicked = await ipc('browser_tool_call', { name: 'browser_click', args: { selector: '#click-target' }, taskId: 'task7-verify' });
    const afterClick = await ipc('browser_read');
    check('Agent browser click really triggers the page handler', clicked.ok === true && /已点击/.test(afterClick.text), { clicked, text: afterClick.text });
    const typed = await ipc('browser_tool_call', { name: 'browser_type', args: { selector: '#input-target', text: 'task7-real-input' }, taskId: 'task7-verify' });
    const afterType = await ipc('browser_read');
    check('Agent browser input really changes the page input value', typed.ok === true && /task7-real-input/.test(afterType.text), { typed, text: afterType.text });
    const browserShot = await ipc('browser_tool_call', { name: 'browser_screenshot', args: {}, taskId: 'task7-verify' });
    check('Agent browser screenshot saves a real PNG from the built-in browser', fs.existsSync(browserShot.path) && fs.statSync(browserShot.path).size > 1000, browserShot);
    screenshots.push(browserShot.path);
    const windowShot = 'D:\\Temp\\opencode\\task7-builtin-browser-window.png';
    const windowShotOk = captureWindow('研伴浏览器', windowShot);
    if (windowShotOk) screenshots.push(windowShot);
    check('real OS screenshot of the built-in browser window captured', windowShotOk === true, { file: windowShot });
    await shot(page, 'task7-browser-tools.png');

    /* ---------- 2. browser plugin switch off/on ---------- */
    await clickSwitch('browserPlugin');
    await waitPref((prefs) => prefs.browser_plugin === false, 10000, 'browser plugin off');
    let disabled;
    try {
      await ipc('browser_tool_call', { name: 'browser_read', args: {}, taskId: 'task7-verify' });
      disabled = null;
    } catch (error) { disabled = String(error); }
    check('turning the browser plugin off makes Agent browser tools fail with a clear unavailable error',
      disabled && /浏览器插件已关闭/.test(disabled), disabled);
    await shot(page, 'task7-browser-plugin-off.png');
    await clickSwitch('browserPlugin');
    await waitPref((prefs) => prefs.browser_plugin === true, 10000, 'browser plugin on');
    const restored = await ipc('browser_tool_call', { name: 'browser_read', args: {}, taskId: 'task7-verify' });
    check('re-enabling the browser plugin restores Agent browser tools', restored.title === expectedTitle, restored.title);
    await ipc('browser_close');

    /* ---------- 3. external extension heartbeat ---------- */
    const info = await ipc('extension_prepare');
    const manifest = path.join(info.path, 'manifest.json');
    const background = path.join(info.path, 'background.js');
    const configFile = path.join(info.path, 'config.js');
    check('packaged extension source is a real loadable directory with manifest, background and generated bridge config',
      fs.existsSync(manifest) && fs.existsSync(background) && fs.existsSync(configFile) &&
      JSON.parse(fs.readFileSync(manifest, 'utf8')).manifest_version === 3 &&
      fs.readFileSync(background, 'utf8').includes('WebSocket') &&
      fs.existsSync(info.source_path),
      { path: info.path, source: info.source_path, files: fs.readdirSync(info.path) });
    const configText = fs.readFileSync(configFile, 'utf8');
    const token = /"token":"([^"]+)"/.exec(configText)[1];
    const wrongResponse = await wrongTokenProbe(info.port);
    check('local extension bridge rejects a wrong pairing token with HTTP 401', /401/.test(wrongResponse.split('\r\n')[0]), wrongResponse.split('\r\n')[0]);

    heartbeats = [
      new HeartbeatClient(info.port, token, 'chrome', 'Task7 Chrome Tab'),
      new HeartbeatClient(info.port, token, 'edge', 'Task7 Edge Tab'),
      new HeartbeatClient(info.port, token, 'qq', 'Task7 QQ Tab')
    ];
    await Promise.all(heartbeats.map((client) => client.ready));
    await waitFor(page, `window.__TAURI__.core.invoke('extension_status').then((value) => value.rows.every((row) => row.connected))`, 15000, 'three extension heartbeats');
    const connectedExt = await ipc('extension_status');
    check('real heartbeats make Chrome / Edge / QQ all report connected with the real tab titles',
      connectedExt.rows.every((row) => row.connected && row.tab_title.indexOf('Task7') === 0),
      connectedExt.rows.map((row) => ({ id: row.id, connected: row.connected, tab_title: row.tab_title })));
    await waitFor(page, `document.querySelector('#extRows [data-ext-row="edge"] .ext-installed') !== null && document.querySelector('#extRows [data-ext-try="edge"]') !== null`, 10000, 'edge connected UI');
    check('Edge row shows the real installed badge and enables 立即试用 only after heartbeat arrives', true);
    await shot(page, 'task7-extension-connected.png');

    heartbeats[2].close();
    await sleep(9500);
    await waitFor(page, `window.__TAURI__.core.invoke('extension_status').then((value) => value.rows.find((row) => row.id === 'qq').connected === false)`, 15000, 'QQ heartbeat timeout');
    const timeoutExt = await ipc('extension_status');
    check('stopping QQ heartbeats falls the QQ row back to not connected after the timeout',
      timeoutExt.rows.find((row) => row.id === 'qq').connected === false &&
      await page.evaluate(`document.querySelector('#extRows [data-ext-row="qq"] [data-ext-install]') !== null`) === true,
      timeoutExt.rows.find((row) => row.id === 'qq'));
    await shot(page, 'task7-extension-timeout.png');
    heartbeats.forEach((client) => client.close());
    heartbeats = [];

    /* ---------- 4. device pairing full flow ---------- */
    await page.evaluate(`window.openSettingsModal('devices')`);
    await waitFor(page, `document.querySelector('#devPairVal') !== null && document.querySelector('#devList [data-device-row="local-windows"]') !== null`, 20000, 'device page');
    const deviceInitial = await ipc('device_list');
    const hostName = os.hostname();
    check('local device row uses the real hostname and Windows system information',
      deviceInitial.local.name.toLowerCase() === hostName.toLowerCase() && /Windows/i.test(deviceInitial.local.platform) && deviceInitial.local.version,
      { local: deviceInitial.local, expected_hostname: hostName });
    await page.evaluate(`document.querySelector('#settingsMain').scrollTop = document.querySelector('#settingsMain').scrollHeight`);
    await sleep(350);
    await shot(page, 'task7-devices-before.png');
    await waitFor(page, `document.querySelector('#devPairVal').textContent.length === 6 && document.querySelector('#devPairVal').textContent !== '------'`, 15000, 'device pairing code');
    const pairingCode = await page.evaluate(`document.querySelector('#devPairVal').textContent`);

    const paired = JSON.parse(execFileSync(DEVICE, ['pair', '--port', String(deviceInitial.local_port), '--code', pairingCode, '--name', 'Pixel 9 测试机', '--kind', 'phone', '--platform', 'Android 15'], { encoding: 'utf8' }));
    await waitFor(page, `window.__TAURI__.core.invoke('device_list').then((value) => value.devices.length === 1)`, 15000, 'device in list');
    await waitFor(page, `document.querySelector('[data-device-row="${paired.device.id}"]') !== null`, 10000, 'device row in UI');
    const devicePaired = await ipc('device_list');
    check('real pairing handshake adds the device to the SQLite registry list with real name/type/time',
      paired.paired === true && paired.key.length === 64 &&
      devicePaired.devices.length === 1 &&
      devicePaired.devices[0].name === 'Pixel 9 测试机' &&
      devicePaired.devices[0].kind === 'phone' &&
      devicePaired.devices[0].paired_at_ms > 0,
      devicePaired.devices[0]);
    await page.evaluate(`document.querySelector('#settingsMain').scrollTop = document.querySelector('#settingsMain').scrollHeight`);
    await sleep(350);
    await shot(page, 'task7-devices-paired.png');

    const deviceCall = JSON.parse(execFileSync(DEVICE, ['call', '--port', String(deviceInitial.local_port), '--key', paired.key, '--method', 'device_status'], { encoding: 'utf8' }));
    check('paired device can call the real device API before disconnect', deviceCall.type === 'device_status' && typeof deviceCall.task_count === 'number', { type: deviceCall.type, task_count: deviceCall.task_count });

    await page.evaluate(`document.querySelector('[data-device-disconnect="${paired.device.id}"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('device_list').then((value) => value.devices.length === 0)`, 15000, 'device disconnected');
    let afterDisconnect;
    try {
      execFileSync(DEVICE, ['call', '--port', String(deviceInitial.local_port), '--key', paired.key, '--method', 'device_status'], { encoding: 'utf8' });
      afterDisconnect = null;
    } catch (error) {
      afterDisconnect = String(error.stderr || error.message);
    }
    check('after UI disconnect the device credential is revoked and its API call is explicitly rejected',
      afterDisconnect && /(已撤销|过期或无效)/.test(afterDisconnect), afterDisconnect && afterDisconnect.trim());
    await page.evaluate(`document.querySelector('#settingsMain').scrollTop = document.querySelector('#settingsMain').scrollHeight`);
    await sleep(350);
    await shot(page, 'task7-devices-after-disconnect.png');

    /* ---------- 5. switches off + restart persistence ---------- */
    await clickSwitch('deviceRemote');
    await waitPref((prefs) => prefs.device_remote === false, 10000, 'device remote off');
    let pairingDenied;
    try {
      await ipc('device_pairing_begin', { relay: null });
      pairingDenied = null;
    } catch (error) { pairingDenied = String(error); }
    check('turning 允许移动设备远程连接 off rejects new device pairing with a clear error',
      pairingDenied && /允许移动设备远程连接已关闭/.test(pairingDenied), pairingDenied);
    await clickSwitch('remotePlugin');
    await waitPref((prefs) => prefs.remote_plugin === false, 10000, 'remote plugin off');
    await page.evaluate(`document.querySelector('#settingsMain').scrollTop = 0`);
    await sleep(250);
    await shot(page, 'task7-devices-switches-off.png');

    page.ws.close();
    killApps();
    await sleep(1200);
    await launch();
    await page.evaluate(`window.openSettingsModal('devices')`);
    await waitFor(page, `document.querySelector('.wb-switch[data-wb-toggle="remotePlugin"]') !== null`, 20000, 'devices page after restart');
    const restartedPrefs = await waitPref((prefs) => prefs.remote_plugin === false && prefs.device_remote === false, 10000, 'restarted switch values');
    const restartedUi = await page.evaluate(`(() => {
      const device = document.querySelector('.wb-switch[data-wb-toggle="deviceRemote"]');
      const remote = document.querySelector('.wb-switch[data-wb-toggle="remotePlugin"]');
      const version = document.querySelector('#settingsMain .wb-ver');
      return { deviceOn: !!(device && device.classList.contains('on')), remoteOn: !!(remote && remote.classList.contains('on')), version: version ? version.textContent : '' };
    })()`);
    check('remote control switch and version are persisted across a real application restart',
      restartedPrefs.remote_plugin === false && restartedPrefs.remote_plugin_version === '1.1.0.98' &&
      restartedUi.deviceOn === false && restartedUi.remoteOn === false && /V1\.1\.0\.98/.test(restartedUi.version),
      { prefs: { device_remote: restartedPrefs.device_remote, remote_plugin: restartedPrefs.remote_plugin, version: restartedPrefs.remote_plugin_version }, ui: restartedUi });
    await page.evaluate(`document.querySelector('#settingsMain').scrollTop = 0`);
    await sleep(250);
    await shot(page, 'task7-devices-after-restart.png');

    const result = {
      ok: true,
      checks,
      screenshots,
      browser: { url: testUrl, expected_title: expectedTitle, read_title: browserRead.title, screenshot: browserShot.path },
      extension: { bridge_port: info.port, install_path: info.path, rows: connectedExt.rows },
      device: { local: deviceInitial.local, paired: devicePaired.devices[0] },
      cargoAndRegression: 'run by tools/verify-task7-browser.ps1'
    };
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2));
    console.log('TASK7 UI VERIFY OK');
    page.ws.close();
    killApps();
    testServer.close();
    process.exit(0);
  } catch (error) {
    console.error('TASK7 UI VERIFY FAILED:', error && error.stack || error);
    try { if (page) await page.screenshot('D:\\Temp\\opencode\\task7-verify-failure.png'); } catch (inner) { /* no screenshot */ }
    for (const client of heartbeats) { try { client.close(); } catch (inner) { /* ignore */ } }
    killApps();
    testServer.close();
    process.exit(1);
  }
})().catch((error) => {
  console.error('TASK7 UI VERIFY FAILED:', error && error.stack || error);
  killApps();
  process.exit(1);
});
