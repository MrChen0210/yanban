'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const EXE = process.argv[2] || 'D:\\Temp\\yanban143-install\\yanban-desktop.exe';
const DATA = process.argv[3] || 'D:\\Temp\\yanban143-install-data';
const PORT = process.argv[4] || '9391';
const OUT = process.env.YANBAN_VERIFY_OUT ? path.resolve(process.env.YANBAN_VERIFY_OUT) : path.join(__dirname, '..', 'verify143');
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
let proc = null;
function kill() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ } }
function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 3000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('timeout', () => request.destroy(new Error('timeout')));
    request.on('error', reject);
  });
}
async function connect() {
  const start = Date.now();
  let info = null;
  while (Date.now() - start < 90000) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      info = pages.find((item) => item.type === 'page');
      if (info) break;
    } catch (error) { /* wait */ }
    await sleep(400);
  }
  if (!info) throw new Error('WebView2 debug endpoint did not become ready');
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
  kill();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(OUT, { recursive: true });
  proc = spawn(EXE, [], {
    detached: true, windowsHide: true, stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' }
  });
  proc.unref();
  const page = await connect();
  const start = Date.now();
  let ready = false;
  while (Date.now() - start < 60000) {
    try {
      ready = await page.evaluate('!!(window.__TAURI__ && window.__TAURI__.core && document.getElementById("home"))');
      if (ready) break;
    } catch (error) { /* wait */ }
    await sleep(500);
  }
  await sleep(2000);
  const title = await page.evaluate('document.title');
  const brand = await page.evaluate('document.getElementById("brandVersion")?.textContent || ""');
  const appState = await page.evaluate('window.__TAURI__.core.invoke("app_state")');
  const pairingStatus = await page.evaluate('window.__TAURI__.core.invoke("pairing_status")');
  const pairingPage = await page.evaluate('(async () => { window.openSettingsModal("pairing"); await new Promise((r) => setTimeout(r, 1200)); const b = document.getElementById("pair-begin"); const h = document.querySelector(".pair-help"); return { hasButton: !!b, help: h ? h.textContent.slice(0, 120) : "", placeholder: document.getElementById("pair-address")?.getAttribute("placeholder") || "" }; })()');
  await page.evaluate('(() => { const d = document.querySelector(".pair-help"); if (d) d.open = true; const b = document.getElementById("settingsClose"); if (b) b.click(); return true; })()');
  await page.evaluate('window.openSettingsModal("pairing")');
  await sleep(900);
  await page.screenshot(path.join(OUT, 'install-main.png'));
  await sleep(6000);
  const knowledge = await page.evaluate('(async () => { try { const v = await window.__TAURI__.core.invoke("knowledge_status"); return v; } catch (e) { return { error: String(e) }; } })()');
  const result = { ok: ready && /1\.3\.11/.test(title) && appState.version === '1.3.11' && String(brand).includes('1.3.11') && pairingPage.hasButton, ready, title, brand, version: appState.version, pairingStatus: { default_relay: pairingStatus.default_relay, bound: pairingStatus.bound }, pairingPage, knowledge, finished_at: new Date().toISOString() };
  fs.writeFileSync(path.join(OUT, 'install-verify.json'), JSON.stringify(result, null, 2) + '\n', 'utf8');
  console.log(JSON.stringify(result, null, 2));
  kill();
  process.exit(result.ok ? 0 : 1);
})().catch((error) => { kill(); console.error(error); process.exit(1); });
