/*
 * Task 18 style comparison: real app vs latest FRONTEND-REFERENCE prototype.
 * Measures agent page base geometry and the voice dialog with the same DOM
 * queries on both sides. Screenshots are only written to disk, never opened.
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
const DATA = 'D:\\Temp\\opencode\\yanban-task18-style';
const APP_PORT = '9395';
const EDGE_PORT = '9396';
const EDGE_PROFILE = 'D:\\Temp\\opencode\\task18-edge-profile';
const OUT = 'D:\\Temp\\opencode\\task18-style-result.json';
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
    return { width: rect.width, height: rect.height, font: cs.fontSize, color: cs.color, background: cs.backgroundColor, radius: cs.borderRadius, padding: cs.padding, display: cs.display };
  };
  return {
    viewport: { width: window.innerWidth, height: window.innerHeight },
    main: getComputedStyle(document.querySelector('.main')).backgroundColor,
    sidebar: getComputedStyle(document.querySelector('.sidebar')).backgroundColor,
    card: css('#settingsMain .wb-card'),
    rowLabel: css('#settingsMain .wb-label'),
    switch: css('#settingsMain .wb-switch'),
    select: css('#settingsMain .wb-select-btn'),
    voice: css('#voiceOverlay'),
    voiceSettings: css('#voiceSettings'),
    voiceLine: css('#voiceLine'),
    voiceOrb: css('#voiceOrb'),
    voiceModelPill: css('#voiceModelPill'),
    voiceExit: css('#voiceExit'),
    ctxRing: css('.ctx-ring svg'),
    ctxPanel: css('#ctxPanel'),
    ctxPanelWidth: document.querySelector('#ctxPanel') ? getComputedStyle(document.querySelector('#ctxPanel')).width : ''
  };
})()`;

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
  await sleep(800);
  await prototype.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); document.querySelectorAll('.overlay,.login-overlay,.setup-overlay,.asst-guide-overlay').forEach((node)=>node.classList.remove('open')); document.querySelectorAll('[id$="Overlay"]').forEach((node)=>node.classList.remove('open')); if (typeof window.openSettingsModal==='function') window.openSettingsModal('agent'); return true; })()`);
  await sleep(700);
  const prototypeAgent = await prototype.evaluate(MEASURE);
  await prototype.screenshot('D:\\Temp\\opencode\\task18-prototype-agent.png'); screenshots.push('D:\\Temp\\opencode\\task18-prototype-agent.png');
  await prototype.evaluate(`(() => { const close=document.querySelector('#settingsClose'); if(close) close.click(); if (typeof window.openVoiceMode==='function') window.openVoiceMode(); return true; })()`);
  await sleep(700);
  await prototype.evaluate(`document.querySelector('#voiceGear').click()`);
  await sleep(300);
  const prototypeVoice = await prototype.evaluate(MEASURE);
  await prototype.screenshot('D:\\Temp\\opencode\\task18-prototype-voice.png'); screenshots.push('D:\\Temp\\opencode\\task18-prototype-voice.png');
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  appProc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: APP_PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' } });
  appProc.unref();
  const app = await connect(APP_PORT, 120000);
  await app.send('Emulation.setDeviceMetricsOverride', { width: 1120, height: 740, deviceScaleFactor: 1, mobile: false });
  for (let index = 0; index < 300; index += 1) {
    const ready = await app.evaluate(`!!(window.__TAURI__ && window.__task6 && window.__t18)`).catch(() => false);
    if (ready) break;
    await sleep(400);
  }
  await app.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); window.openSettingsModal('agent'); return true; })()`);
  await sleep(900);
  const appAgent = await app.evaluate(MEASURE);
  await app.screenshot('D:\\Temp\\opencode\\task18-app-agent.png'); screenshots.push('D:\\Temp\\opencode\\task18-app-agent.png');
  await app.evaluate(`(() => { const close=document.querySelector('#settingsClose'); if(close) close.click(); window.__t18.openVoiceMode(); return true; })()`);
  await sleep(1600);
  await app.evaluate(`document.querySelector('#voiceGear').click()`);
  await sleep(300);
  const appVoice = await app.evaluate(MEASURE);
  await app.screenshot('D:\\Temp\\opencode\\task18-app-voice.png'); screenshots.push('D:\\Temp\\opencode\\task18-app-voice.png');

  check('page base colors match the prototype (white main + #EEF3FA sidebar)', appAgent.main === prototypeAgent.main && appAgent.sidebar === prototypeAgent.sidebar, { app: [appAgent.main, appAgent.sidebar], prototype: [prototypeAgent.main, prototypeAgent.sidebar] });
  check('agent card radius/background matches prototype', appAgent.card && prototypeAgent.card && appAgent.card.radius === prototypeAgent.card.radius && appAgent.card.background === prototypeAgent.card.background, { app: appAgent.card, prototype: prototypeAgent.card });
  check('agent row label typography matches prototype', appAgent.rowLabel && prototypeAgent.rowLabel && appAgent.rowLabel.font === prototypeAgent.rowLabel.font && appAgent.rowLabel.color === prototypeAgent.rowLabel.color, { app: appAgent.rowLabel, prototype: prototypeAgent.rowLabel });
  check('agent switch geometry matches prototype', appAgent.switch && prototypeAgent.switch && appAgent.switch.width === prototypeAgent.switch.width && appAgent.switch.height === prototypeAgent.switch.height && appAgent.switch.radius === prototypeAgent.switch.radius, { app: appAgent.switch, prototype: prototypeAgent.switch });
  check('agent select geometry matches prototype', appAgent.select && prototypeAgent.select && appAgent.select.height === prototypeAgent.select.height && appAgent.select.radius === prototypeAgent.select.radius, { app: appAgent.select, prototype: prototypeAgent.select });
  check('voice overlay background matches prototype', appVoice.voice && prototypeVoice.voice && appVoice.voice.background === prototypeVoice.voice.background, { app: appVoice.voice && appVoice.voice.background, prototype: prototypeVoice.voice && prototypeVoice.voice.background });
  check('voice settings panel width/radius match prototype', appVoice.voiceSettings && prototypeVoice.voiceSettings && appVoice.voiceSettings.width === prototypeVoice.voiceSettings.width && appVoice.voiceSettings.radius === prototypeVoice.voiceSettings.radius, { app: appVoice.voiceSettings, prototype: prototypeVoice.voiceSettings });
  check('voice line/orb/exit geometry matches prototype', appVoice.voiceLine && prototypeVoice.voiceLine && appVoice.voiceLine.height === prototypeVoice.voiceLine.height && appVoice.voiceLine.font === prototypeVoice.voiceLine.font && appVoice.voiceOrb && prototypeVoice.voiceOrb && appVoice.voiceOrb.height === prototypeVoice.voiceOrb.height && appVoice.voiceExit && prototypeVoice.voiceExit && appVoice.voiceExit.width === prototypeVoice.voiceExit.width && appVoice.voiceExit.height === prototypeVoice.voiceExit.height, { app: { line: appVoice.voiceLine, orb: appVoice.voiceOrb, exit: appVoice.voiceExit }, prototype: { line: prototypeVoice.voiceLine, orb: prototypeVoice.voiceOrb, exit: prototypeVoice.voiceExit } });
  check('context ring is 16px and panel is 278px wide', appAgent.ctxRing && appAgent.ctxRing.width === 16 && appAgent.ctxPanelWidth === '278px', { ring: appAgent.ctxRing, panelWidth: appAgent.ctxPanelWidth });

  fs.writeFileSync('D:\\Temp\\opencode\\task18-style-measure.json', JSON.stringify({ appAgent, prototypeAgent, appVoice, prototypeVoice }, null, 2), 'utf8');
  finish(true, null);
})().catch((error) => { console.error(error && error.stack || error); finish(false, String(error && error.message || error)); });
