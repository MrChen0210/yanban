/*
 * Task 19 style comparison: same DOM measurements on the real app and the
 * latest FRONTEND-REFERENCE prototype for the Browser Beta and Device pages.
 * Screenshots are written to disk only and never opened by this script.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const PROTOTYPE = path.join(ROOT, 'FRONTEND-REFERENCE.html');
const EDGE = 'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe';
const DATA = 'D:\\Temp\\opencode\\yanban-task19-style';
const APP_PORT = '9254';
const EDGE_PORT = '9255';
const EDGE_PROFILE = 'D:\\Temp\\opencode\\task19-edge-profile';
const OUT = 'D:\\Temp\\opencode\\task19-style-result.json';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let appProc = null;
let edgeProc = null;

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  try { execSync('taskkill /IM msedge.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
}
function finish(ok, error) {
  fs.writeFileSync(OUT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  killApps();
  process.exit(ok ? 0 : 1);
}
process.on('exit', killApps);
function check(name, truth, detail) {
  if (!truth) throw new Error(name + ' :: ' + JSON.stringify(detail));
  checks.push({ name, ok: true, detail });
  console.log('PASS ' + name);
}
function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 3000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('error', reject);
    request.on('timeout', () => request.destroy(new Error('timeout')));
  });
}
async function connect(port, timeoutMs = 60000) {
  const start = Date.now();
  let pageInfo = null;
  while (Date.now() - start < timeoutMs) {
    try { const pages = await getJson('http://127.0.0.1:' + port + '/json'); pageInfo = pages.find((item) => item.type === 'page'); if (pageInfo) break; } catch (error) { /* not up */ }
    await sleep(400);
  }
  if (!pageInfo) throw new Error('CDP page did not appear on ' + port);
  const ws = new WebSocket(pageInfo.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let nextId = 0;
  const pending = new Map();
  ws.onmessage = (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const waiter = pending.get(message.id); pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error))); else waiter.resolve(message.result);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const id = ++nextId; pending.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params })); });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => { const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }); fs.writeFileSync(file, Buffer.from(shot.data, 'base64')); };
  return { send, evaluate, screenshot };
}

const MEASURE = `(() => {
  const css = (selector) => {
    const el = document.querySelector(selector);
    if (!el) return null;
    const cs = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    return { width: Math.round(rect.width * 100) / 100, height: Math.round(rect.height * 100) / 100, font: cs.fontSize, color: cs.color, background: cs.backgroundColor, radius: cs.borderRadius, padding: cs.padding, gap: cs.gap, display: cs.display };
  };
  return {
    main: getComputedStyle(document.querySelector('.main')).backgroundColor,
    sidebar: getComputedStyle(document.querySelector('.sidebar')).backgroundColor,
    card: css('#settingsMain .wb-card'),
    browserRow: css('#settingsMain .ext-row'),
    browserIcon: css('#settingsMain .ext-ico'),
    browserLabel: css('#settingsMain .ext-row .wb-label'),
    browserSwitch: css('#settingsMain .wb-switch'),
    qrBar: css('#settingsMain .dev-qr-bar'),
    qrBox: css('#settingsMain .dev-qr-bar .pair-qr'),
    qrTitle: css('#settingsMain .dev-qr-title'),
    qrMeta: css('#settingsMain .dev-qr-meta'),
    wbVer: css('#settingsMain .wb-ver')
  };
})()`;

async function closeOverlays(page) {
  await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); document.querySelectorAll('.overlay,.login-overlay,.setup-overlay,.asst-guide-overlay').forEach((node)=>node.classList.remove('open')); document.querySelectorAll('[id$="Overlay"]').forEach((node)=>node.classList.remove('open')); return true; })()`);
}

(async () => {
  if (!fs.existsSync(PROTOTYPE)) throw new Error('prototype missing');
  if (!fs.existsSync(EDGE)) throw new Error('Edge missing');
  if (!fs.existsSync(EXE)) throw new Error('desktop exe missing');
  killApps();
  fs.rmSync(EDGE_PROFILE, { recursive: true, force: true });
  edgeProc = spawn(EDGE, ['--headless=new', '--disable-gpu', '--no-first-run', '--window-size=1120,740', '--allow-file-access-from-files', '--remote-debugging-port=' + EDGE_PORT, '--user-data-dir=' + EDGE_PROFILE, 'file:///' + PROTOTYPE.replace(/\\/g, '/')], { detached: true, stdio: 'ignore', windowsHide: true });
  edgeProc.unref();
  const prototype = await connect(EDGE_PORT);
  await prototype.send('Emulation.setDeviceMetricsOverride', { width: 1028, height: 740, deviceScaleFactor: 1, mobile: false });
  await sleep(900);
  await closeOverlays(prototype);
  await prototype.evaluate(`window.openSettingsModal('browser')`);
  await sleep(700);
  const prototypeBrowser = await prototype.evaluate(MEASURE);
  await prototype.screenshot('D:\\Temp\\opencode\\task19-prototype-browser.png'); screenshots.push('D:\\Temp\\opencode\\task19-prototype-browser.png');
  await prototype.evaluate(`window.openSettingsModal('devices')`);
  await sleep(700);
  const prototypeDevices = await prototype.evaluate(MEASURE);
  await prototype.screenshot('D:\\Temp\\opencode\\task19-prototype-devices.png'); screenshots.push('D:\\Temp\\opencode\\task19-prototype-devices.png');

  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  appProc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: APP_PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1', YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
  appProc.unref();
  const app = await connect(APP_PORT, 120000);
  await app.send('Emulation.setDeviceMetricsOverride', { width: 1120, height: 740, deviceScaleFactor: 1, mobile: false });
  for (let index = 0; index < 300; index += 1) {
    const ready = await app.evaluate(`!!(window.__TAURI__ && window.__task6 && window.__task7)`).catch(() => false);
    if (ready) break;
    await sleep(400);
  }
  await closeOverlays(app);
  await app.evaluate(`window.openSettingsModal('browser')`);
  await sleep(900);
  const appBrowser = await app.evaluate(MEASURE);
  await app.screenshot('D:\\Temp\\opencode\\task19-app-browser.png'); screenshots.push('D:\\Temp\\opencode\\task19-app-browser.png');
  await app.evaluate(`window.openSettingsModal('devices')`);
  await sleep(1100);
  const appDevices = await app.evaluate(MEASURE);
  await app.screenshot('D:\\Temp\\opencode\\task19-app-devices.png'); screenshots.push('D:\\Temp\\opencode\\task19-app-devices.png');

  check('page base colors match the prototype (white main + #EEF3FA sidebar)', appBrowser.main === prototypeBrowser.main && appBrowser.sidebar === prototypeBrowser.sidebar, { app: [appBrowser.main, appBrowser.sidebar], prototype: [prototypeBrowser.main, prototypeBrowser.sidebar] });
  check('browser card radius/background matches prototype', appBrowser.card && prototypeBrowser.card && appBrowser.card.radius === prototypeBrowser.card.radius && appBrowser.card.background === prototypeBrowser.card.background, { app: appBrowser.card, prototype: prototypeBrowser.card });
  check('browser external row padding/gap matches prototype', appBrowser.browserRow && prototypeBrowser.browserRow && appBrowser.browserRow.padding === prototypeBrowser.browserRow.padding && appBrowser.browserRow.gap === prototypeBrowser.browserRow.gap, { app: appBrowser.browserRow, prototype: prototypeBrowser.browserRow });
  check('browser external icon is the same 36px square in app and prototype', appBrowser.browserIcon && prototypeBrowser.browserIcon && appBrowser.browserIcon.width === 36 && prototypeBrowser.browserIcon.width === 36 && appBrowser.browserIcon.height === prototypeBrowser.browserIcon.height, { app: appBrowser.browserIcon, prototype: prototypeBrowser.browserIcon });
  check('browser row label typography matches prototype', appBrowser.browserLabel && prototypeBrowser.browserLabel && appBrowser.browserLabel.font === prototypeBrowser.browserLabel.font && appBrowser.browserLabel.color === prototypeBrowser.browserLabel.color, { app: appBrowser.browserLabel, prototype: prototypeBrowser.browserLabel });
  check('browser switch geometry matches prototype', appBrowser.browserSwitch && prototypeBrowser.browserSwitch && appBrowser.browserSwitch.width === prototypeBrowser.browserSwitch.width && appBrowser.browserSwitch.height === prototypeBrowser.browserSwitch.height && appBrowser.browserSwitch.radius === prototypeBrowser.browserSwitch.radius, { app: appBrowser.browserSwitch, prototype: prototypeBrowser.browserSwitch });
  check('device QR bar background/radius/padding matches the latest prototype', appDevices.qrBar && prototypeDevices.qrBar && appDevices.qrBar.background === prototypeDevices.qrBar.background && appDevices.qrBar.radius === prototypeDevices.qrBar.radius && appDevices.qrBar.padding === prototypeDevices.qrBar.padding, { app: appDevices.qrBar, prototype: prototypeDevices.qrBar });
  check('device QR box size/radius matches prototype', appDevices.qrBox && prototypeDevices.qrBox && appDevices.qrBox.width === prototypeDevices.qrBox.width && appDevices.qrBox.height === prototypeDevices.qrBox.height && appDevices.qrBox.radius === prototypeDevices.qrBox.radius, { app: appDevices.qrBox, prototype: prototypeDevices.qrBox });
  check('device QR title/meta typography matches prototype', appDevices.qrTitle && prototypeDevices.qrTitle && appDevices.qrTitle.font === prototypeDevices.qrTitle.font && appDevices.qrMeta && prototypeDevices.qrMeta && appDevices.qrMeta.font === prototypeDevices.qrMeta.font, { app: [appDevices.qrTitle, appDevices.qrMeta], prototype: [prototypeDevices.qrTitle, prototypeDevices.qrMeta] });
  check('device plugin version typography matches prototype', appDevices.wbVer && prototypeDevices.wbVer && appDevices.wbVer.font === prototypeDevices.wbVer.font && appDevices.wbVer.color === prototypeDevices.wbVer.color, { app: appDevices.wbVer, prototype: prototypeDevices.wbVer });

  finish(true);
})().catch((error) => {
  finish(false, error && error.stack || String(error));
});
