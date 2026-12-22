/*
 * Task 17 style comparison: measures the real app pages and the latest
 * FRONTEND-REFERENCE prototype with the same DOM queries, saves both screenshots
 * and asserts the shared personalization/memory values match. Images are only
 * written to disk, never opened by the agent.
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
const DATA = 'D:\\Temp\\opencode\\yanban-task17-style';
const APP_PORT = '9392';
const EDGE_PORT = '9393';
const EDGE_PROFILE = 'D:\\Temp\\opencode\\task17-edge-profile';
const OUT = 'D:\\Temp\\opencode\\task17-style-result.json';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
let appProc = null;
let edgeProc = null;
const checks = [];
const screenshots = [];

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
    try {
      const pages = await getJson('http://127.0.0.1:' + port + '/json');
      pageInfo = pages.find((item) => item.type === 'page');
      if (pageInfo) break;
    } catch (error) { /* not up */ }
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
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { send, evaluate, screenshot };
}
const HOME_MEASURE = `(() => {
  const home = document.querySelector('#home');
  const greeting = document.querySelector('.greeting h1');
  const composer = document.querySelector('#homeComposerWrap .composer');
  const h = home ? home.getBoundingClientRect() : null;
  const c = composer ? composer.getBoundingClientRect() : null;
  return { width: h ? h.width : 0, top: h ? h.top : 0, bottom: h ? h.bottom : 0, greetingFont: greeting ? getComputedStyle(greeting).fontSize : '', composerWidth: c ? c.width : 0 };
})()`;
const MEASURE = `(() => {
  const css = (selector) => {
    const el = document.querySelector(selector);
    if (!el) return null;
    const cs = getComputedStyle(el);
    const r = el.getBoundingClientRect();
    return { font: cs.fontSize, color: cs.color, background: cs.backgroundColor, radius: cs.borderRadius, padding: cs.padding, width: r.width, height: r.height };
  };
  return {
    viewport: { width: window.innerWidth, height: window.innerHeight, dpr: window.devicePixelRatio },
    main: getComputedStyle(document.querySelector('.main')).backgroundColor,
    sidebar: getComputedStyle(document.querySelector('.sidebar')).backgroundColor,
    card: css('#settingsMain .wb-card'),
    settingsModal: css('#settingsModal'),
    settingsMain: css('#settingsMain'),
    settingsSide: css('#settingsOverlay .sm-side'),
    localRow: css('[data-local-model-row]'),
    localLabel: css('[data-local-model-row] .wb-label'),
    localBadge: css('[data-local-model-row] .local-model-badge'),
    tierButton: css('[data-local-model-row] .local-model-tiers button'),
    textarea: css('#persText-persPersonaText'),
    memoryModal: css('#memOverlay .mem-modal'),
    memoryHead: css('#memOverlay .mem-modal-head h2')
  };
})()`;
(async () => {
  if (!fs.existsSync(PROTOTYPE)) throw new Error('prototype missing');
  if (!fs.existsSync(EDGE)) throw new Error('Edge missing');
  killApps();
  fs.rmSync(EDGE_PROFILE, { recursive: true, force: true });
  edgeProc = spawn(EDGE, ['--headless=new', '--disable-gpu', '--no-first-run', '--window-size=1120,740', '--allow-file-access-from-files', '--remote-debugging-port=' + EDGE_PORT, '--user-data-dir=' + EDGE_PROFILE, 'file:///' + PROTOTYPE.replace(/\\/g, '/')], { detached: true, stdio: 'ignore', windowsHide: true });
  edgeProc.unref();
  const prototype = await connect(EDGE_PORT);
  await prototype.send('Emulation.setDeviceMetricsOverride', { width: 1028, height: 740, deviceScaleFactor: 1, mobile: false });
  await sleep(800);
  await prototype.evaluate(`(() => {
    if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin();
    document.querySelectorAll('.overlay,.login-overlay,.setup-overlay,.asst-guide-overlay').forEach((node) => node.classList.remove('open'));
    document.querySelectorAll('[id$="Overlay"]').forEach((node) => node.classList.remove('open'));
    if (typeof window.selectSettings === 'function') { if (typeof window.openSettingsModal === 'function') window.openSettingsModal('personal'); else { const overlay = document.getElementById('settingsOverlay'); if (overlay) overlay.classList.add('open'); window.selectSettings('personal'); } }
    return true;
  })()`);
  await sleep(800);
  const prototypeMeasure = await prototype.evaluate(MEASURE);
  await prototype.screenshot(path.join('D:\\Temp\\opencode', 'task17-prototype-personal.png'));
  screenshots.push('D:\\Temp\\opencode\\task17-prototype-personal.png');
  await prototype.evaluate(`(() => { if (typeof window.selectSettings === 'function') window.selectSettings('memory'); if (typeof window.openMemModal === 'function') window.openMemModal(); return true; })()`);
  await sleep(500);
  await prototype.screenshot(path.join('D:\\Temp\\opencode', 'task17-prototype-memory.png'));
  screenshots.push('D:\\Temp\\opencode\\task17-prototype-memory.png');
  const prototypeMemory = await prototype.evaluate(MEASURE);
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  appProc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: APP_PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' } });
  appProc.unref();
  const app = await connect(APP_PORT, 120000);
  for (let index = 0; index < 300; index += 1) {
    const ready = await app.evaluate(`!!(window.__TAURI__ && window.__task6 && window.__task17)`).catch(() => false);
    if (ready) break;
    await sleep(400);
  }
  await app.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); window.openSettingsModal('personal'); return true; })()`);
  await sleep(900);
  const appMeasure = await app.evaluate(MEASURE);
  await app.screenshot(path.join('D:\\Temp\\opencode', 'task17-app-personal.png'));
  screenshots.push('D:\\Temp\\opencode\\task17-app-personal.png');
  await app.evaluate(`window.openSettingsModal('memory')`);
  await sleep(500);
  await app.evaluate(`document.querySelector('#task6MemOpen').click()`);
  await sleep(600);
  await app.screenshot(path.join('D:\\Temp\\opencode', 'task17-app-memory.png'));
  screenshots.push('D:\\Temp\\opencode\\task17-app-memory.png');
  const appMemory = await app.evaluate(MEASURE);

  check('page base colors match the prototype (white main + #EEF3FA sidebar)', appMeasure.main === prototypeMeasure.main && appMeasure.sidebar === prototypeMeasure.sidebar, { app: [appMeasure.main, appMeasure.sidebar], prototype: [prototypeMeasure.main, prototypeMeasure.sidebar] });
  console.log('VIEWPORTS', JSON.stringify({ app: appMeasure.viewport, prototype: prototypeMeasure.viewport }));
  check('settings modal/sidebar/main geometry matches prototype', ['settingsModal','settingsMain','settingsSide'].every((key) => appMeasure[key] && prototypeMeasure[key] && appMeasure[key].width === prototypeMeasure[key].width && appMeasure[key].height === prototypeMeasure[key].height), { app: { modal: appMeasure.settingsModal, main: appMeasure.settingsMain, side: appMeasure.settingsSide }, prototype: { modal: prototypeMeasure.settingsModal, main: prototypeMeasure.settingsMain, side: prototypeMeasure.settingsSide } });
  for (const key of ['card', 'localLabel', 'localBadge', 'tierButton', 'textarea']) {
    const appValue = appMeasure[key];
    const prototypeValue = prototypeMeasure[key];
    check('personal page ' + key + ' geometry/typography matches prototype', appValue && prototypeValue && appValue.font === prototypeValue.font && appValue.radius === prototypeValue.radius && appValue.height === prototypeValue.height, { app: appValue, prototype: prototypeValue });
  }
  check('memory modal width/radius match prototype', appMemory.memoryModal && prototypeMemory.memoryModal && appMemory.memoryModal.width === prototypeMemory.memoryModal.width && appMemory.memoryModal.radius === prototypeMemory.memoryModal.radius, { app: appMemory.memoryModal, prototype: prototypeMemory.memoryModal });
  check('memory modal title typography matches prototype', appMemory.memoryHead && prototypeMemory.memoryHead && appMemory.memoryHead.font === prototypeMemory.memoryHead.font && appMemory.memoryHead.color === prototypeMemory.memoryHead.color, { app: appMemory.memoryHead, prototype: prototypeMemory.memoryHead });

  fs.writeFileSync('D:\\Temp\\opencode\\task17-style-measure.json', JSON.stringify({ app: appMeasure, prototype: prototypeMeasure, appMemory, prototypeMemory }, null, 2), 'utf8');
  finish(true, null);
})().catch((error) => {
  console.error(error && error.stack || error);
  finish(false, String(error && error.message || error));
});