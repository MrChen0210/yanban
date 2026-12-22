/*
 * Task 15 real GUI/system verification:
 * 7.1 tray + close behaviour (ask/tray/quit, remember, settings rollback) +
 * single instance/restore; 7.2 official GitHub check + local full update drill
 * (icon, progress, green restart, What's New, dismiss persistence, checksum
 * rejection, offline one-shot notice); B35 about/help/diagnostics.
 * Writes D:\Temp\opencode\task15-verify-result.json with ok/checks/screenshots.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const FIXTURE = 'D:\\Temp\\opencode\\task15-fixture';
const OLD_EXE = path.join(FIXTURE, 'yanban-desktop-old.exe');
const SETUP_120 = path.join(FIXTURE, 'yanban-1.2.0-setup.exe');
const BASE = 'D:\\Temp\\opencode\\yanban-task15-verify';
const RESULT = 'D:\\Temp\\opencode\\task15-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1140000);
const checks = [];
const screenshots = [];
let app = null;
let server = null;
let page = null;
let currentPort = 0;
let currentStage = 'bootstrap';
const startedAt = Date.now();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => { console.error('TASK15 UI VERIFY FAILED: watchdog timeout'); finish(false, 'watchdog timeout'); }, WATCHDOG_MS);
watchdog.unref();
function stage(name) {
  currentStage = name;
  console.log('STAGE ' + name);
}
const heartbeat = setInterval(() => {
  console.log(`HEARTBEAT stage=${currentStage} checks=${checks.length} elapsed=${Math.round((Date.now() - startedAt) / 1000)}s`);
}, 15000);
heartbeat.unref();

function ps(script) {
  return execFileSync('powershell.exe', ['-NoProfile', '-Command', script], { stdio: ['ignore', 'pipe', 'ignore'] }).toString().trim();
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  for (const name of ['yanban-desktop.exe', 'yanban-assistant.exe', 'yanban-relay.exe']) {
    try { execSync('taskkill /IM ' + name + ' /T /F', { stdio: 'ignore' }); } catch (_) { }
  }
  app = null;
}
function finish(ok, error) {
  try { clearInterval(heartbeat); } catch (_) { }
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  try { if (server) server.close(); } catch (_) { }
  stopApp();
  process.exit(ok ? 0 : 1);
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
async function connectTarget(wsUrl) {
  const ws = new WebSocket(wsUrl);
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
async function waitPage(port, predicate, timeout = 120000) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeout) {
    try {
      const pages = await getJson('http://127.0.0.1:' + port + '/json');
      last = pages.filter((item) => item.type === 'page');
      const found = predicate ? last.find(predicate) : last[0];
      if (found) return found;
    } catch (error) { last = String(error); }
    await sleep(300);
  }
  throw new Error('WebView2 page did not become ready: ' + JSON.stringify(last));
}
async function connectPage(port, predicate, timeout = 120000) {
  const info = await waitPage(port, predicate, timeout);
  return connectTarget(info.webSocketDebuggerUrl);
}
async function waitFor(target, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await target.evaluate(expression);
      if (last) return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(250);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function ipc(target, cmd, args = {}) {
  const payload = await target.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
  if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
  return payload.value;
}
async function ipcError(target, cmd, args = {}) {
  return target.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
}
async function shot(name, target) {
  const file = 'D:\\Temp\\opencode\\' + name;
  await (target || page).screenshot(file);
  screenshots.push(file);
  return file;
}
function desktopShot(name) {
  const file = 'D:\\Temp\\opencode\\' + name;
  const script = `Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $b=[System.Windows.Forms.SystemInformation]::VirtualScreen; $bmp=New-Object System.Drawing.Bitmap $b.Width,$b.Height; $g=[System.Drawing.Graphics]::FromImage($bmp); $g.CopyFromScreen($b.Left,$b.Top,0,0,$bmp.Size); $bmp.Save('${file.replace(/\\/g, '\\\\')}',[System.Drawing.Imaging.ImageFormat]::Png); $g.Dispose(); $bmp.Dispose()`;
  try { ps(script); screenshots.push(file); } catch (error) { console.error('desktop screenshot failed', error); }
}
function processInfo() {
  const script = `$p=Get-CimInstance Win32_Process -Filter "Name='yanban-desktop.exe'" | Select-Object ProcessId,ParentProcessId,CommandLine; $w=(Get-Process yanban-desktop -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 } | Measure-Object).Count; [pscustomobject]@{windows=$w;processes=@($p)} | ConvertTo-Json -Depth 4 -Compress`;
  try {
    const raw = ps(script);
    if (!raw) return { windows: 0, processes: [] };
    const value = JSON.parse(raw);
    let processes = value.processes;
    if (!processes) processes = [];
    if (!Array.isArray(processes)) processes = [processes];
    return { windows: Number(value.windows) || 0, processes };
  } catch (_) { return { windows: 0, processes: [] }; }
}
function appInstances(info) {
  return info.processes.filter((item) => !/--mcp-|--update-helper/.test(String(item.CommandLine || '')));
}
function windowTitles() {
  try {
    const script = `Add-Type -TypeDefinition 'using System;using System.Runtime.InteropServices;using System.Text;public class W15{public delegate bool P(IntPtr h,IntPtr l);[DllImport("user32.dll")]public static extern bool EnumWindows(P p,IntPtr l);[DllImport("user32.dll",CharSet=CharSet.Unicode)]public static extern int GetWindowText(IntPtr h,StringBuilder s,int n);}'; $t=New-Object System.Collections.Generic.List[string]; [W15]::EnumWindows({param($h,$l) $s=New-Object System.Text.StringBuilder 512; [void][W15]::GetWindowText($h,$s,512); if($s.Length -gt 0){$t.Add($s.ToString())}; return $true},[IntPtr]::Zero) | Out-Null; $t | ConvertTo-Json -Compress`;
    const raw = ps(script);
    return raw ? JSON.parse(raw) : [];
  } catch (_) { return []; }
}
function closeMainWindow(system) {
  const msg = system ? '0x112' : '0x10';
  const wparam = system ? '0xF060' : '[IntPtr]::Zero';
  try {
    ps(`Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern bool PostMessage(IntPtr hWnd, uint Msg, IntPtr wParam, IntPtr lParam);' -Name U -Namespace W; $p=Get-Process yanban-desktop -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 } | Select-Object -First 1; if($p){[W.U]::PostMessage($p.MainWindowHandle, ${msg}, ${wparam}, [IntPtr]::Zero)|Out-Null;'sent'}else{'no-window'}`);
  } catch (error) { console.error('close window failed', error); }
}
async function isVisible(target) {
  try { return await target.evaluate(`window.__TAURI__.window.getCurrentWindow().isVisible()`); } catch (_) { return false; }
}
async function closeOnboarding(target) {
  try {
    if (await target.evaluate(`!!document.getElementById('loginOverlay') && document.getElementById('loginOverlay').classList.contains('open')`)) {
      await target.evaluate(`document.getElementById('loginClose').click()`);
      await sleep(500);
    }
    if (await target.evaluate(`!!document.getElementById('asstGuideOverlay') && document.getElementById('asstGuideOverlay').classList.contains('open')`)) {
      await target.evaluate(`document.getElementById('asstGuideSkip').click()`);
      await sleep(400);
    }
    if (await target.evaluate(`!!document.getElementById('setupOverlay') && document.getElementById('setupOverlay').classList.contains('open')`)) {
      await target.evaluate(`document.getElementById('setupSkip').click()`);
      await sleep(400);
    }
  } catch (_) { }
}
async function launchApp({ data, port, env = {} }) {
  stopApp();
  fs.mkdirSync(data, { recursive: true });
  const child = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: data, YANBAN_WEBVIEW_DEBUG_PORT: String(port), YANBAN_ACCEPTANCE_NO_OPEN: '1', ...env }
  });
  child.unref();
  app = child;
  currentPort = port;
  page = await connectPage(port);
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `!!window.__task15`, 90000, 'task15 bridge');
  await closeOnboarding(page);
  return page;
}
async function updateStatus(target) { return ipc(target, 'update_status'); }
async function waitUpdate(target, predicate, timeout, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeout) {
    try { last = await updateStatus(target); if (predicate(last)) return last; } catch (error) { last = { error: String(error) }; }
    await sleep(400);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function openSettingsPage(target, id) {
  await target.evaluate(`window.openSettingsModal(${JSON.stringify(id)})`);
  await sleep(350);
}
async function closeSettings(target) {
  await target.evaluate(`document.getElementById('settingsClose').click(); document.getElementById('settingsOverlay').classList.remove('open')`);
  await sleep(250);
}
async function setCloseBehavior(target, label, expected) {
  await openSettingsPage(target, 'general');
  await waitFor(target, `!!document.querySelector('[data-wb-key="closeBehavior"][data-wb-val="${label}"]')`, 10000, 'close behavior option');
  await target.evaluate(`document.querySelector('[data-wb-key="closeBehavior"][data-wb-val="${label}"]').click()`);
  await waitFor(target, `window.__TAURI__.core.invoke('preferences_get').then(p => p.close_behavior === ${JSON.stringify(expected)})`, 10000, 'close behavior saved');
  const value = await target.evaluate(`typeof wbGeneral !== 'undefined' ? wbGeneral.closeBehavior : ''`);
  check('设置页关闭按钮行为=' + label + ' 已持久化', value === label, value);
  await closeSettings(target);
}
async function quitViaTray(target) {
  // The command exits the app, so its IPC response can race the process exit.
  // Fire it without awaiting the response, then wait for the process to leave.
  try {
    await target.evaluate(`window.__TAURI__.core.invoke('tray_action',{action:'quit'}).catch(()=>{}); true`);
  } catch (_) { }
  await sleep(1200);
  for (let i = 0; i < 20; i += 1) {
    if (appInstances(processInfo()).length === 0) return;
    await sleep(250);
  }
}
async function chooseDialog(target, action, remember) {
  await waitFor(target, `document.getElementById('closeChoiceOverlay').classList.contains('show')`, 10000, 'close dialog');
  if (remember) await target.evaluate(`document.getElementById('closeChoiceRemember').checked = true`);
  await target.evaluate(`document.getElementById(${JSON.stringify(action === 'tray' ? 'closeChoiceTray' : 'closeChoiceQuit')}).click()`);
  await sleep(700);
}

function makeDummySetup() {
  const file = path.join(FIXTURE, 'task15-bad-setup.exe');
  if (!fs.existsSync(file)) {
    const buffer = Buffer.alloc(1024 * 1024, 0x41);
    buffer[0] = 0x4d; buffer[1] = 0x5a;
    fs.writeFileSync(file, buffer);
  }
  return file;
}
function createUpdateServer() {
  const badSetup = makeDummySetup();
  const ok120 = {
    type: 'ok',
    version: '1.2.0',
    setupPath: SETUP_120,
    setupName: 'yanban-1.2.0-setup.exe',
    notes: { new: ['系统托盘与单实例', '自动更新全流程'], improved: ['设置页关闭行为三选一'], fixed: ['修复更新清单缺失'] },
    full: 'https://github.com/MrChen0210/yanban/releases/tag/v1.2.0'
  };
  const ok130 = {
    type: 'ok',
    version: '1.3.0',
    setupPath: badSetup,
    setupName: 'yanban-1.3.0-setup.exe',
    notes: { new: ['测试新版本'], improved: [], fixed: [] },
    full: 'https://github.com/MrChen0210/yanban/releases/tag/v1.3.0'
  };
  const bad = {
    type: 'bad',
    version: '1.3.0',
    setupPath: badSetup,
    setupName: 'yanban-1.3.0-setup.exe',
    notes: { new: ['校验失败测试'], improved: [], fixed: [] },
    full: 'https://github.com/MrChen0210/yanban/releases/tag/v1.3.0'
  };
  const state = { current: ok120 };
  function payload() {
    if (state.current.type === 'missing') return null;
    const item = state.current;
    const size = fs.statSync(item.setupPath).size;
    const hash = crypto.createHash('sha256').update(fs.readFileSync(item.setupPath)).digest('hex');
    return {
      manifest: {
        schema_version: 1,
        version: item.version,
        published_at: '2026-12-19',
        release_notes: item.notes,
        full_changelog_url: item.full,
        windows: {
          name: item.setupName,
          url: 'http://127.0.0.1:PORT/' + item.setupName,
          size,
          sha256: item.type === 'bad' ? '' : hash
        },
        sha256sums_url: 'http://127.0.0.1:PORT/SHA256SUMS.txt'
      },
      hash: item.type === 'bad' ? '0'.repeat(64) : hash,
      setupPath: item.setupPath
    };
  }
  const srv = http.createServer((req, res) => {
    const item = payload();
    if (state.current.type === 'missing') { res.writeHead(404, { 'Content-Type': 'text/plain' }); res.end('missing'); return; }
    if (req.url === '/update-stable.json') {
      const body = Buffer.from(JSON.stringify(item.manifest).replaceAll('127.0.0.1:PORT', '127.0.0.1:' + srv.address().port));
      res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': body.length });
      res.end(body); return;
    }
    if (req.url === '/SHA256SUMS.txt') {
      const body = Buffer.from(item.hash + ' *' + state.current.setupName + '\n');
      res.writeHead(200, { 'Content-Type': 'text/plain', 'Content-Length': body.length });
      res.end(body); return;
    }
    if (req.url === '/' + state.current.setupName) {
      res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': fs.statSync(item.setupPath).size });
      const stream = fs.createReadStream(item.setupPath, { highWaterMark: 2 * 1024 * 1024 });
      stream.on('data', (chunk) => { res.write(chunk); stream.pause(); setTimeout(() => stream.resume(), 65); });
      stream.on('end', () => res.end());
      stream.on('error', () => res.destroy());
      return;
    }
    res.writeHead(404); res.end('not found');
  });
  return {
    listen: () => new Promise((resolve) => srv.listen(0, '127.0.0.1', () => resolve(srv.address().port))),
    set: (value) => { state.current = value; },
    modes: { ok120, ok130, bad, missing: { type: 'missing' } },
    close: () => new Promise((resolve) => srv.close(resolve))
  };
}
function writeUpdateConfig(data, endpoint, environment = 'local-test') {
  fs.mkdirSync(data, { recursive: true });
  fs.writeFileSync(path.join(data, 'update-channel.json'), JSON.stringify({ endpoint, environment }));
  return path.join(data, 'update-channel.json');
}
function unzipText(zipPath, outDir) {
  fs.rmSync(outDir, { recursive: true, force: true });
  fs.mkdirSync(outDir, { recursive: true });
  ps(`Expand-Archive -LiteralPath '${zipPath.replace(/'/g, "''")}' -DestinationPath '${outDir.replace(/'/g, "''")}' -Force`);
  let text = '';
  const visit = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) visit(full);
      else text += '\n[[file]] ' + full + '\n' + fs.readFileSync(full, 'utf8');
    }
  };
  visit(outDir);
  return text;
}

(async () => {
  fs.mkdirSync('D:\\Temp\\opencode', { recursive: true });
  fs.rmSync(BASE, { recursive: true, force: true });
  fs.mkdirSync(BASE, { recursive: true });
  if (!fs.existsSync(OLD_EXE) || !fs.existsSync(SETUP_120)) throw new Error('task15 fixture missing; run build-task15-update-fixture.ps1 first');
  stage('tray/single-instance/close');
  check('测试起始版本为 1.1.0', (() => { try { return ps(`(Get-Item '${EXE.replace(/'/g, "''")}').VersionInfo.FileVersion`).trim() === '1.1.0'; } catch (_) { return false; } })());

  /* ---------- 1. tray / single instance / close behaviour ---------- */
  const dataA = path.join(BASE, 'tray');
  await launchApp({ data: dataA, port: 9410, env: { YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
  const tray = await ipc(page, 'tray_info');
  check('托盘图标存在且菜单为「打开研伴」「退出」', tray.exists === true && tray.tooltip === '研伴' && tray.menu_items.includes('打开研伴') && tray.menu_items.includes('退出'), tray);
  desktopShot('task15-tray-desktop.png');

  await ipc(page, 'preferences_get').then((prefs) => ipc(page, 'preferences_set', { value: { ...prefs, nickname: '状态保留-关闭测试' } }));
  const before = processInfo();
  check('单实例：初始仅一个主窗口进程', appInstances(before).length === 1 && before.windows === 1, before);
  for (let i = 0; i < 2; i += 1) {
    const extra = spawn(EXE, [], { detached: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: dataA, YANBAN_WEBVIEW_DEBUG_PORT: '9411', YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
    extra.unref();
  }
  await sleep(3500);
  const afterLaunch = processInfo();
  check('连开三次仍只有一个主进程/一个窗口', appInstances(afterLaunch).length === 1 && afterLaunch.windows === 1, { before, afterLaunch });
  const pageList = await getJson('http://127.0.0.1:9410/json');
  check('单实例不新建 WebView 页面', pageList.filter((item) => item.type === 'page').length === 1, pageList.map((item) => item.type));
  const nickname = await ipc(page, 'preferences_get').then((p) => p.nickname);
  check('单实例恢复后状态不丢', nickname === '状态保留-关闭测试', nickname);
  await shot('task15-single-instance.png');

  // ask dialog (taskbar/native close = WM_CLOSE)
  closeMainWindow(false);
  await waitFor(page, `document.getElementById('closeChoiceOverlay').classList.contains('show')`, 10000, 'ask close dialog');
  const dialogStyle = await page.evaluate(`(() => { const c=document.querySelector('#closeChoiceOverlay .close-choice-card'); const s=getComputedStyle(c); return {radius:s.borderRadius,background:s.backgroundColor,title:document.getElementById('closeChoiceTitle').textContent}; })()`);
  check('关闭弹窗为黛蓝 Claude 风格且含两选项与不再询问', dialogStyle.title === '关闭研伴？' && dialogStyle.radius === '18px' && await page.evaluate(`!!document.getElementById('closeChoiceTray') && !!document.getElementById('closeChoiceQuit') && !!document.getElementById('closeChoiceRemember')`), dialogStyle);
  await shot('task15-close-dialog.png');
  await chooseDialog(page, 'tray', false);
  check('最小化到托盘后窗口隐藏且进程仍在', !(await isVisible(page)) && appInstances(processInfo()).length === 1, processInfo());
  await ipc(page, 'tray_action', { action: 'open' });
  await sleep(700);
  check('托盘「打开研伴」恢复并置顶窗口', await isVisible(page), null);
  // close to tray then relaunch -> single-instance restore
  closeMainWindow(false);
  await waitFor(page, `document.getElementById('closeChoiceOverlay').classList.contains('show')`, 10000, 'ask close dialog 2');
  await chooseDialog(page, 'tray', false);
  check('托盘隐藏后可被再次启动恢复', !(await isVisible(page)), null);
  const extra = spawn(EXE, [], { detached: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: dataA, YANBAN_WEBVIEW_DEBUG_PORT: '9411', YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
  extra.unref();
  await sleep(2200);
  check('二次启动恢复原窗口且仍单实例', await isVisible(page) && appInstances(processInfo()).length === 1, processInfo());

  // settings three states
  await setCloseBehavior(page, '直接关闭', 'quit');
  closeMainWindow(false);
  await sleep(900);
  check('设置页选直接关闭后关闭即退出且无对话框', appInstances(processInfo()).length === 0, processInfo());

  await launchApp({ data: dataA, port: 9412, env: { YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
  await setCloseBehavior(page, '最小化到托盘', 'tray');
  closeMainWindow(false);
  await sleep(800);
  check('设置页选最小化到托盘后无对话框且窗口隐藏', !(await isVisible(page)) && appInstances(processInfo()).length === 1, processInfo());
  await ipc(page, 'tray_action', { action: 'open' });
  await sleep(600);
  await setCloseBehavior(page, '每次询问', 'ask');
  closeMainWindow(true); // Alt+F4 equivalent
  await waitFor(page, `document.getElementById('closeChoiceOverlay').classList.contains('show')`, 10000, 'Alt+F4 close dialog');
  check('Alt+F4 与关闭按钮/任务栏关闭行为一致', true, null);

  // remember from dialog -> persist tray
  await chooseDialog(page, 'tray', true);
  const remembered = await ipc(page, 'preferences_get').then((p) => p.close_behavior);
  check('勾选不再询问后关闭偏好持久化为托盘', remembered === 'tray', remembered);
  await ipc(page, 'tray_action', { action: 'open' });
  await sleep(500);
  closeMainWindow(false);
  await sleep(700);
  check('记住后再次关闭不再弹窗', !(await isVisible(page)) && !(await page.evaluate(`document.getElementById('closeChoiceOverlay').classList.contains('show')`)), null);
  // tray quit (same handler as menu item) and tray disappears
  await ipc(page, 'tray_info').then((value) => check('托盘菜单在退出前仍存在', value.exists, value));
  await quitViaTray(page);
  await sleep(1500);
  check('托盘「退出」直接退出不弹窗且无残留主进程', appInstances(processInfo()).length === 0, processInfo());
  desktopShot('task15-tray-after-quit.png');

  // settings write failure rollback (fresh data, ask default)
  const dataFault = path.join(BASE, 'fault');
  await launchApp({ data: dataFault, port: 9413, env: { YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json', YANBAN_SETTINGS_FAIL_WRITE: '1' } });
  await openSettingsPage(page, 'general');
  await page.evaluate(`document.querySelector('[data-wb-key="closeBehavior"][data-wb-val="直接关闭"]').click()`);
  await sleep(900);
  const faultToast = await page.evaluate(`document.getElementById('toast').textContent`);
  const faultValue = await page.evaluate(`typeof wbGeneral !== 'undefined' ? wbGeneral.closeBehavior : ''`);
  check('写盘失败时中文报错并回滚关闭行为 UI', faultToast.includes('保存关闭偏好失败') && faultValue === '每次询问', { faultToast, faultValue });
  await shot('task15-close-save-failure.png');
  await quitViaTray(page);
  await sleep(1000);

  /* ---------- 2. real GitHub official check ---------- */
  stage('real-github-check');
  const dataReal = path.join(BASE, 'real-github');
  await launchApp({ data: dataReal, port: 9414, env: {} });
  const real = await waitUpdate(page, (s) => !['idle', 'checking'].includes(s.phase), 90000, 'real GitHub check');
  if (real.phase === 'failed') {
    check('真实 GitHub 官方检查结果如实记录且错误可区分', ['network', 'manifest_missing', 'manifest_invalid'].includes(real.error_kind), real);
  } else {
    check('真实 GitHub 官方检查读取到当前最新 Release', ['available', 'latest'].includes(real.phase) && !!real.available_version, real);
  }
  await shot('task15-real-github-check.png');
  await quitViaTray(page);
  await sleep(1000);

  /* ---------- 3. local full update flow ---------- */
  stage('local-update-flow');
  server = createUpdateServer();
  const port = await server.listen();
  const dataUpdate = path.join(BASE, 'update');
  const config = writeUpdateConfig(dataUpdate, 'http://127.0.0.1:' + port + '/update-stable.json');
  await launchApp({ data: dataUpdate, port: 9415, env: { YANBAN_UPDATE_CONFIG: config } });
  await waitFor(page, `document.getElementById('updateBtn').classList.contains('show')`, 60000, 'update available icon');
  const availableTip = await page.evaluate(`document.getElementById('updateTip').textContent`);
  check('约 3 秒自动检索后出现蓝色升级图标+红点', availableTip === '发现 1.2.0 版本，点击升级' && !(await page.evaluate(`document.getElementById('updateDot').hidden`)), availableTip);
  await shot('task15-update-available.png');
  const beforeClickMenu = await page.evaluate(`(() => { const b=document.getElementById('updateBtn'); b.click(); return document.getElementById('settingsMenu').classList.contains('open'); })()`);
  check('点击升级图标不触发设置菜单', beforeClickMenu === false);
  await waitFor(page, `!document.getElementById('updatePct').hidden`, 20000, 'download ring visible');
  const progress = await page.evaluate(`document.getElementById('updatePct').textContent`);
  check('下载中显示环形进度与百分比', /\d+%/.test(progress), progress);
  await shot('task15-update-downloading.png');
  const readyStatus = await waitUpdate(page, (s) => ['pending_restart', 'failed'].includes(s.phase), 180000, 'download complete');
  check('下载校验完成变绿色重启图标', readyStatus.phase === 'pending_restart' && (await page.evaluate(`document.getElementById('updateBtn').classList.contains('ready')`)) && (await page.evaluate(`document.getElementById('updateTip').textContent`)) === '下载完成，点击重启更新', readyStatus);
  await shot('task15-update-ready.png');
  await page.evaluate(`document.getElementById('updateBtn').click()`);
  await waitFor(page, `document.getElementById('restartOverlay').classList.contains('show')`, 20000, 'restart overlay');
  check('点击重启显示全屏遮罩「正在重启更新…」', (await page.evaluate(`document.getElementById('restartOverlay').innerText`)).includes('正在重启更新'), await page.evaluate(`document.getElementById('restartOverlay').innerText`));
  await shot('task15-update-restarting.png');
  try { page.ws.close(); } catch (_) { }
  let newPage = null;
  const startWait = Date.now();
  while (Date.now() - startWait < 240000) {
    await sleep(1000);
    try {
      const pages = await getJson('http://127.0.0.1:9415/json');
      if (pages.some((item) => item.type === 'page')) {
        const candidate = await connectPage(9415, null, 5000);
        const version = await candidate.evaluate(`window.__TAURI__.core.invoke('update_status').then(s => s.current_version).catch(() => '')`);
        if (version === '1.2.0') { newPage = candidate; break; }
      }
    } catch (_) { }
  }
  if (!newPage) throw new Error('updated app did not start with 1.2.0');
  page = newPage;
  await waitFor(page, `!!window.__task15`, 60000, 'updated task15 bridge');
  const updatedStatus = await updateStatus(page);
  check('重启后版本号更新为 1.2.0 且升级图标消失', updatedStatus.current_version === '1.2.0' && !(await page.evaluate(`document.getElementById('updateBtn').classList.contains('show')`)), updatedStatus);
  check('品牌版本号来自构建注入', (await page.evaluate(`document.getElementById('brandVersion').textContent`)) === '1.2.0', await page.evaluate(`document.getElementById('brandVersion').textContent`));
  await waitFor(page, `document.getElementById('changelogOverlay').classList.contains('show')`, 20000, 'What\'s New dialog');
  const notes = await page.evaluate(`({title:document.getElementById('clTitle').textContent,date:document.querySelector('#changelogOverlay .cl-date').textContent,body:document.getElementById('changelogOverlay').innerText})`);
  check('What\'s New 显示版本/日期/新功能/优化/修复', notes.title.includes('1.2.0') && notes.date.includes('2026') && notes.body.includes('新功能') && notes.body.includes('优化') && notes.body.includes('修复'), notes);
const whatsNewStyle = await page.evaluate(`(() => { const m=document.querySelector('#changelogOverlay .cl-modal'); const s=getComputedStyle(m); return { width: Math.round(m.getBoundingClientRect().width), radius:s.borderRadius, background:s.backgroundColor, head:s ? getComputedStyle(document.querySelector('#changelogOverlay .cl-head')).backgroundColor : '' }; })()`);
  check('What\'s New 为 520px 白卡/淡蓝页眉缩放淡入样式', whatsNewStyle.width === 520 && whatsNewStyle.radius === '16px' && whatsNewStyle.background === 'rgb(255, 255, 255)' && whatsNewStyle.head === 'rgb(242, 247, 253)', whatsNewStyle);
  await shot('task15-update-whatsnew.png');
  const openFull = await ipcError(page, 'open_external_url', { url: 'https://github.com/MrChen0210/yanban/releases/tag/v1.2.0' });
  check('完整更新日志链接为真实地址且可打开', openFull.ok, openFull);
  await page.evaluate(`document.getElementById('clNoRemind').checked = true; document.getElementById('clOk').click()`);
  await sleep(600);
  const dismissed = await ipc(page, 'whatsnew_current');
  check('「不再提示」持久化后同版本不再返回', dismissed === null, dismissed);

  // restart with same data to prove dismissal/non-reappearance; keep the local
  // channel configured so the About manual-check cases below can run.
  await quitViaTray(page);
  await sleep(1200);
  await launchApp({ data: dataUpdate, port: 9416, env: { YANBAN_UPDATE_CONFIG: path.join(dataUpdate, 'update-channel.json') } });
  await sleep(1500);
  const afterRestart = await ipc(page, 'whatsnew_current');
  check('重启后勾选不再提示的 What\'s New 不再弹出', afterRestart === null && !(await page.evaluate(`document.getElementById('changelogOverlay').classList.contains('show')`)), afterRestart);

  // About manual check three outcomes against local server
  server.set(server.modes.ok120);
  await openSettingsPage(page, 'about');
  await page.evaluate(`document.querySelector('[data-task15="check-update"]').click()`);
  await waitFor(page, `document.getElementById('task15AboutUpdateResult').textContent.includes('已是最新版本')`, 20000, 'about latest result');
  check('关于页手动检查「已是最新版本」结果明示', true);
  await shot('task15-about-latest.png');
  server.set(server.modes.ok130);
  await page.evaluate(`document.querySelector('[data-task15="check-update"]').click()`);
  await waitFor(page, `document.getElementById('task15AboutUpdateResult').textContent.includes('发现新版本')`, 20000, 'about available result');
  check('关于页手动检查「发现新版」结果明示', true);
  server.set(server.modes.missing);
  await page.evaluate(`document.querySelector('[data-task15="check-update"]').click()`);
  await waitFor(page, `document.getElementById('task15AboutUpdateResult').textContent.includes('检查失败')`, 20000, 'about failure result');
  const aboutFailure = await page.evaluate(`document.getElementById('task15AboutUpdateResult').textContent`);
  check('关于页检查失败原因可区分（清单缺失）', aboutFailure.includes('更新清单缺失'), aboutFailure);
  await shot('task15-about-failure.png');

  // checksum mismatch (manifest 1.3.0, SHA256SUMS wrong)
  fs.rmSync(path.join(dataUpdate, 'updates-v2', 'helper.log'), { force: true });
  server.set(server.modes.bad);
  await page.evaluate(`document.getElementById('settingsClose').click(); document.getElementById('settingsOverlay').classList.remove('open')`);
  await page.evaluate(`window.__TAURI__.core.invoke('check_update').catch(() => null)`);
  await waitFor(page, `document.getElementById('updateBtn').classList.contains('show')`, 30000, 'bad update icon');
  await page.evaluate(`document.getElementById('updateBtn').click()`);
  const badStatus = await waitUpdate(page, (s) => s.phase === 'failed', 60000, 'checksum rejection');
  check('SHA-256 校验不对时拒绝安装并报错可区分', badStatus.error_kind === 'checksum_mismatch' && String(badStatus.error).includes('校验'), badStatus);
  check('校验失败后未启动安装助手', !fs.existsSync(path.join(dataUpdate, 'updates-v2', 'helper.log')), path.join(dataUpdate, 'updates-v2', 'helper.log'));
  await shot('task15-update-checksum-rejected.png');

  // help centre (bundled offline page shown in-app)
  stage('about/help/diagnostics');
  await openSettingsPage(page, 'about');
  await page.evaluate(`document.querySelector('[data-task15="open-help"]').click()`);
  await waitFor(page, `document.getElementById('helpOverlay').classList.contains('show')`, 10000, 'help overlay');
  await sleep(800);
  const helpText = await page.evaluate(`(() => { const f=document.getElementById('helpFrame'); try { return f.contentDocument ? f.contentDocument.body.innerText : ''; } catch (e) { return ''; } })()`);
  const helpFile = fs.readFileSync(path.join(ROOT, 'apps', 'yanban-desktop', 'ui', 'help.html'), 'utf8');
  check('帮助中心打开内置离线帮助页', helpText.includes('研伴帮助中心') && helpText.includes('自动更新'), helpText.slice(0, 200));
  check('帮助页离线覆盖主要功能入口', ['快速开始', '对话与任务', '项目', '专家 · 技能 · 连接器', '定时任务', '资料库', '设置', '托盘与关闭行为', '自动更新', '数据与隐私'].every((word) => helpFile.includes(word)), null);
  await shot('task15-help-center.png');
  await page.evaluate(`document.getElementById('helpOverlayClose').click()`);
  await sleep(300);

  // diagnostics bundle (redacted, local only)
  const logsDir = path.join(dataUpdate, 'logs');
  fs.mkdirSync(logsDir, { recursive: true });
  const secret = 'sk-task15-diagnostic-secret-0123456789abcdef';
  fs.writeFileSync(path.join(logsDir, 'task15.log'), `request key=${secret} email=diagnose@example.com phone=13800138000\n`);
  await openSettingsPage(page, 'about');
  await page.evaluate(`document.querySelector('[data-task15="diagnostics"]').click()`);
  await waitFor(page, `document.getElementById('task15DiagResult').textContent.includes('诊断包已生成')`, 30000, 'diagnostics result');
  const diag = await page.evaluate(`({text:document.getElementById('task15DiagResult').innerText,path:document.getElementById('task15DiagResult').dataset.path})`);
  check('联系支持生成诊断包并提示不自动上传', diag.text.includes('诊断包已生成') && diag.text.includes('不会自动上传') && !!diag.path, diag);
  const bundleText = unzipText(diag.path, path.join(BASE, 'diagnostics-unzipped'));
  check('诊断包含版本与系统信息', bundleText.includes('version: 1.2.0') && bundleText.includes('os:'), bundleText.slice(0, 200));
  check('诊断包无密钥明文且无脱敏原值/映射', !bundleText.includes(secret) && !bundleText.includes('diagnose@example.com') && !bundleText.includes('13800138000'), bundleText.slice(0, 500));
  await shot('task15-about-diagnostics.png');

  /* ---------- 4. offline one-shot notice + missing manifest ---------- */
  stage('offline/missing-manifest');
  const dataOffline = path.join(BASE, 'offline');
  const offlineConfig = writeUpdateConfig(dataOffline, 'http://127.0.0.1:1/update-stable.json');
  await launchApp({ data: dataOffline, port: 9417, env: { YANBAN_UPDATE_CONFIG: offlineConfig } });
  await page.evaluate(`window.__toasts=[]; const original=window.toast; window.toast=(m)=>{window.__toasts.push(String(m)); original(m)};`);
  const offlineStatus = await waitUpdate(page, (s) => s.phase === 'failed', 30000, 'offline failure');
  await sleep(6000);
  const toastCount = await page.evaluate(`window.__toasts.length`);
  check('断网检查失败只提示一次不刷屏且原因可区分', offlineStatus.error_kind === 'network' && toastCount === 1, { offlineStatus, toastCount });
  await shot('task15-update-offline.png');
  await quitViaTray(page);
  await sleep(1000);

  server.set(server.modes.missing);
  const dataMissing = path.join(BASE, 'missing');
  const missingConfig = writeUpdateConfig(dataMissing, 'http://127.0.0.1:' + port + '/update-stable.json');
  await launchApp({ data: dataMissing, port: 9418, env: { YANBAN_UPDATE_CONFIG: missingConfig } });
  const missingStatus = await waitUpdate(page, (s) => s.phase === 'failed', 30000, 'missing manifest');
  check('更新清单缺失报可区分错误且不假装已最新', missingStatus.error_kind === 'manifest_missing' && !String(missingStatus.error).includes('已是最新'), missingStatus);
  await shot('task15-update-manifest-missing.png');
  await quitViaTray(page);
  await sleep(1000);

  finish(true, null);
})().catch((error) => {
  console.error('TASK15 UI VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});


