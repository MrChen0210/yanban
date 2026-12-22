'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-t18c-home';
const PORT = '9398';
const OUT = 'D:\\Temp\\opencode\\task18c-home-spacing.json';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
function getJson(url) { return new Promise((res, rej) => { const q = http.get(url, { timeout: 5000 }, (r) => { let d = ''; r.on('data', (c) => d += c); r.on('end', () => { try { res(JSON.parse(d)); } catch (e) { rej(e); } }); }); q.on('timeout', () => q.destroy(new Error('timeout'))); q.on('error', rej); }); }
(async () => {
  fs.rmSync(DATA, { recursive: true, force: true }); fs.mkdirSync(DATA, { recursive: true });
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {}
  const proc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' } });
  proc.unref();
  let info = null;
  for (let i = 0; i < 300; i++) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); info = pages.find((x) => x.type === 'page'); if (info) break; } catch (e) {} await sleep(400); }
  if (!info) throw new Error('page not ready');
  const ws = new WebSocket(info.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let id = 0; const pending = new Map();
  ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending.has(m.id)) { const q = pending.get(m.id); pending.delete(m.id); m.error ? q.reject(new Error(JSON.stringify(m.error))) : q.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((res, rej) => { const i = ++id; pending.set(i, { resolve: res, reject: rej }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable');
  const ev = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text); return r.result.value; };
  for (let i = 0; i < 300; i++) { if (await ev('!!(window.__TAURI__ && window.__task6)').catch(() => false)) break; await sleep(300); }
  await ev(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
  const measure = async (width, height, mobile) => {
    await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile });
    await sleep(700);
    return ev(`(() => { const wrap = document.querySelector('#homeComposerWrap'); const home = document.querySelector('#home'); const greeting = document.querySelector('#home .greeting'); return { marginTop: wrap ? getComputedStyle(wrap).marginTop : null, homeWidth: home ? home.getBoundingClientRect().width : 0, greetingTop: greeting ? greeting.getBoundingClientRect().top : 0, viewport: [innerWidth, innerHeight] }; })()`);
  };
  const desktop = await measure(1120, 740, false);
  const short = await measure(1120, 600, false);
  const mobile = await measure(420, 700, true);
  const ok = desktop.marginTop === '70px' && short.marginTop === '52px' && mobile.marginTop === '54px';
  fs.writeFileSync(OUT, JSON.stringify({ ok, desktop, short, mobile }, null, 2), 'utf8');
  console.log('HOME SPACING', ok ? 'PASS' : 'FAIL', JSON.stringify({ desktop: desktop.marginTop, short: short.marginTop, mobile: mobile.marginTop }));
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {}
  process.exit(ok ? 0 : 1);
})().catch((e) => { console.error(e); try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} process.exit(1); });