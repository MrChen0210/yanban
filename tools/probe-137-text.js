'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\yanban137-text-data';
const OUT = path.join(ROOT, 'verify137');
const PORT = '9388';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
function kill() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {} }
function getJson(url) { return new Promise((res, rej) => { const q = http.get(url, { timeout: 5000 }, (r) => { let d = ''; r.on('data', (c) => d += c); r.on('end', () => { try { res(JSON.parse(d)); } catch (e) { rej(e); } }); }); q.on('timeout', () => q.destroy(new Error('timeout'))); q.on('error', rej); }); }
(async () => {
  kill();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const proc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' } });
  proc.unref();
  let info = null;
  for (let i = 0; i < 200 && !info; i++) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); info = pages.find((p) => p.type === 'page'); } catch (e) {} if (!info) await sleep(300); }
  if (!info) throw new Error('no page');
  const ws = new WebSocket(info.webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  let id = 0; const pending = new Map();
  ws.onmessage = (ev) => { const m = JSON.parse(ev.data); if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const i = ++id; pending.set(i, { resolve, reject }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable');
  const evaluate = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.text); return r.result.value; };
  for (let i = 0; i < 100; i++) { const ready = await evaluate('!!(window.__TAURI__ && window.__t11 && document.getElementById("home"))'); if (ready) break; await sleep(300); }
  await sleep(2000);
  await evaluate(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay','changelogOverlay'].forEach(id=>{const n=document.getElementById(id);if(n)n.classList.remove('open')}); return true; })()`);
  const dump = {};
  const grab = async (key, expr, wait) => { try { await evaluate(expr); await sleep(wait || 500); dump[key] = await evaluate('(() => { const a = document.querySelector(".t11-page.on, #home, #projectsPage.on, #artifactsPage.on, #knowledgePage.on, #t20AllPage.on, #settingsOverlay.open .sm-main, #settingsOverlay.open, #usagePanel.open, #browserPanel.open, #loginOverlay.open"); return (a || document.body).innerText; })()'); } catch (e) { dump[key] = 'ERROR ' + String(e); } };
  await grab('home', 'window.setActiveNav("new"); window.showView("home");');
  await grab('allConversations', 'window.__t20OpenAll();', 700);
  await evaluate('document.getElementById("t20AllClose")?.click()');
  await grab('projects', 'window.openProjects();', 700);
  await grab('knowledge', 'document.querySelector(".nav-item[data-id=library]").click();', 900);
  await grab('ecoExperts', 'window.__t11OpenEco("expert");', 900);
  await grab('ecoSkills', 'document.querySelector("[data-t11-tab=skill]").click();', 500);
  await grab('ecoConnectors', 'document.querySelector("[data-t11-tab=connector]").click();', 500);
  await grab('plugins', 'window.__t11OpenPlugins();', 700);
  await grab('artifacts', 'document.querySelector(".nav-item[data-id=artifacts]").click();', 900);
  await evaluate('window.openSettingsModal("general");');
  await sleep(500);
  for (const key of ['general','account','appearance','personal','memory','agent','providers','assistant','browser','devices','flow','data','about','help']) {
    await grab('settings-' + key, `document.querySelector('#settingsNav .sm-item[data-id="${key}"]').click();`, key === 'assistant' || key === 'providers' || key === 'browser' ? 1100 : 450);
  }
  await evaluate('document.getElementById("settingsClose")?.click()');
  await grab('usage', 'document.getElementById("usageBtn")?.click();', 900);
  await evaluate('document.getElementById("usageBtn")?.click()');
  await grab('login', 'document.getElementById("loginOverlay").classList.add("open");', 400);
  await evaluate('document.getElementById("loginOverlay").classList.remove("open")');
  await grab('browser', 'window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.open();', 1200);
  fs.writeFileSync(path.join(OUT, 'text-dump.json'), JSON.stringify(dump, null, 2), 'utf8');
  const issues = [];
  for (const [key, text] of Object.entries(dump)) {
    if (!text || typeof text !== 'string') continue;
    if (/\uFFFD/.test(text)) issues.push([key, 'mojibake']);
    if (/占位/.test(text)) issues.push([key, 'placeholder:' + text.match(/.{0,18}占位.{0,18}/)[0]]);
    if (/\b(Cancel|Back|Next|Confirm|Delete|Save|Settings)\b/.test(text)) issues.push([key, 'english:' + text.match(/\b(Cancel|Back|Next|Confirm|Delete|Save|Settings)\b/)[0]]);
    if (/undefined|null|NaN/.test(text)) issues.push([key, 'badvalue']);
  }
  fs.writeFileSync(path.join(OUT, 'text-issues.json'), JSON.stringify(issues, null, 2), 'utf8');
  console.log('dumped', Object.keys(dump).length, 'issues', JSON.stringify(issues));
  kill();
  process.exit(0);
})().catch((e) => { console.error(e); kill(); process.exit(1); });
