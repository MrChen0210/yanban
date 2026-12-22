/* FINAL-2 supplement verification A: items 1,2,4,5,6,7(probe),8,9,10,11(mock),12,13.
 * Real GUI window via WebView2 CDP, isolated data dir. Mock channel labelled.
 * Screenshots to disk only. Login/guide overlays closed before screenshots. */
'use strict';
const fs = require('fs'); const http = require('http'); const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final2d-gui';
const WORK = 'D:\\Temp\\opencode\\final2d-gui-work';
const SHOTS = 'D:\\Temp\\opencode\\final2-shots';
const PORT = '9491'; const MOCK_PORT = 9493;
const RESULT = 'D:\\Temp\\opencode\\final2-result-probe.json';
const MOCK_LOG = 'D:\\Temp\\opencode\\final2d-mock.jsonl';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function save() { try { fs.writeFileSync(RESULT, JSON.stringify({ total: results.length, pass: results.filter((r) => r.status === 'pass').length, fail: results.filter((r) => r.status === 'fail').length, results }, null, 2)); } catch (_) {} }
function record(s, n, st, d) { results.push({ section: s, name: n, status: st, detail: d === undefined ? null : d }); console.log(st.toUpperCase(), s, n, JSON.stringify(d).slice(0, 500)); save(); }
async function attempt(s, n, fn) { try { const d = await fn(); record(s, n, 'pass', d); return d; } catch (e) { record(s, n, 'fail', String(e && e.message || e).slice(0, 800)); return null; } }
const assert = (c, m) => { if (!c) throw new Error(m || 'assert failed'); };
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} }
function getJson(url) { return new Promise((resolve, reject) => { const req = http.get(url, { timeout: 5000 }, (res) => { let d = ''; res.on('data', (c) => (d += c)); res.on('end', () => { try { resolve(JSON.parse(d)); } catch (e) { reject(e); } }); }); req.on('timeout', () => req.destroy(new Error('t'))); req.on('error', reject); }); }
async function connect() {
  const start = Date.now(); let page = null;
  while (Date.now() - start < 90000) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); page = pages.find((p) => p.type === 'page'); if (page) break; } catch (_) {} await sleep(400); }
  if (!page) throw new Error('WebView2 debug endpoint not ready');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let id = 0; const pending = new Map();
  ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const i = ++id; pending.set(i, { resolve, reject }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable'); await send('Page.enable'); await send('Input.enable').catch(() => {});
  const evaluate = async (expression) => { const r = await Promise.race([send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }), sleep(45000).then(() => { throw new Error('evaluate timeout'); })]); if (r.exceptionDetails) throw new Error(((r.exceptionDetails.exception || {}).description || 'eval failed').slice(0, 500)); return r.result.value; };
  const screenshot = async (f) => { const s = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(f, Buffer.from(s.data, 'base64')); return f; };
  const mouse = async (x, y) => { await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }); await sleep(350); };
  return { evaluate, screenshot, mouse, send };
}
function launch() {
  const p = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK, YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } });
  p.unref(); return p;
}
let page = null;
const ev = (expr) => page.evaluate(expr);
const ipc = async (cmd, args = {}) => { const w = await ev(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`); if (!w.ok) throw new Error(cmd + ': ' + w.error); return w.value; };
const ipcRaw = (cmd, args = {}) => ev(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
async function waitFor(expr, timeoutMs, label) {
  const start = Date.now(); let last = null;
  while (Date.now() - start < timeoutMs) { try { last = await ev(expr); if (last) return last; } catch (e) { last = String(e).slice(0, 200); } await sleep(300); }
  throw new Error('timeout ' + label + ': ' + JSON.stringify(last).slice(0, 300));
}
const shot = async (name) => { await ev(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((i)=>{const n=document.getElementById(i); if(n)n.classList.remove('open');}); return true; })()`).catch(() => {}); return page.screenshot(path.join(SHOTS, name + '.png')); };
async function closeOverlays() {
  await ev(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((i)=>{const n=document.getElementById(i); if(n)n.classList.remove('open');}); window.confirm = () => true; window.__confirmAuto = true; return true; })()`);
}
async function waitTaskDone(taskId, timeoutMs = 120000) {
  const start = Date.now(); let task = null;
  while (Date.now() - start < timeoutMs) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === taskId) || (st.current_task_id === taskId ? st : null);
    const state = task && (task.state || st.state); if (['done', 'failed'].includes(state)) return { task, state, session: st }; await sleep(600); }
  return { task, state: 'timeout', session: await ipc('session_state') };
}
async function mockSubmit(message, startNew = true) {
  const snap = await ipc('submit_task', { message, channelId: 'mockfinal', model: 'mock-23', expertId: 'general', startNew });
  const r = await waitTaskDone(snap.current_task_id);
  return { snap, ...r };
}
function mockLog() { try { return fs.readFileSync(MOCK_LOG, 'utf8').trim().split('\n').filter(Boolean).map((l) => JSON.parse(l)); } catch (_) { return []; } }
const composerInfo = `(() => { const tas=[...document.querySelectorAll('.composer textarea')]; const ta=tas.find(t=>t.offsetParent!==null)||tas[0];
  const btns=[...document.querySelectorAll('.send-btn')]; const btn=btns.find(b=>b.offsetParent!==null)||btns[0];
  return { ta: !!ta, btn: !!btn, taRect: ta?ta.getBoundingClientRect().toJSON():null, placeholder: ta?ta.placeholder:null }; })()`;

(async () => {
  killApps(); await sleep(900); launch();
  page = await connect();
  await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri');
  await sleep(3500); await closeOverlays();
  const r1 = await ev(`(() => ({
    fns: ['showView','renderSession','selectTask','openTask','setView'].map(n=>[n,typeof window[n]]),
    recentUI: window.RecentUI?Object.keys(window.RecentUI):null,
    views:[...document.querySelectorAll('[id$="View"], .view')].map(v=>({id:v.id,cls:v.className.slice(0,40),vis:v.offsetParent!==null})).slice(0,20),
    homeControls: !!document.querySelector('#homeControls'),
    ctrlModel: !!document.querySelector('#homeControls .ctrl.model'),
    composers:[...document.querySelectorAll('.composer')].map(c=>({vis:c.offsetParent!==null,id:c.id,cls:c.className.slice(0,50)})),
    recentItems:[...document.querySelectorAll('.recent-item, [data-task-id]')].slice(0,5).map(n=>({cls:n.className.slice(0,50),tid:n.dataset.taskId||n.dataset.id,text:n.textContent.trim().slice(0,40)})),
    streamChildren: document.querySelector('#stream')?document.querySelector('#stream').children.length:-1,
    chatChildren: document.querySelector('#chat')?document.querySelector('#chat').children.length:-1,
    bodyCls: document.body.className
  }))()`);
  console.log(JSON.stringify(r1,null,1));
  const r2 = await ev(`(async () => {
    const items=[...document.querySelectorAll('.recent-item, [data-task-id]')];
    const t=items.find(n=>n.textContent.includes('产物回退'))||items[0];
    if(t)t.click();
    await new Promise(r=>setTimeout(r,2500));
    return { clicked:t?t.textContent.trim().slice(0,50):null,
      streamMsgs:[...document.querySelectorAll('#stream article.message')].map(n=>({cls:n.className,i:n.dataset.index,t:(n.querySelector('.message-body')||n).textContent.slice(0,35)})),
      bars:document.querySelectorAll('.msg-actions').length,
      chatChildren:document.querySelector('#chat')?document.querySelector('#chat').children.length:-1,
      composers:[...document.querySelectorAll('.composer')].map(c=>({vis:c.offsetParent!==null,id:c.id})) };
  })()`);
  console.log(JSON.stringify(r2,null,1));
  await shot('90-probe-chat');
  const r3 = await ev(`(async () => {
    const plus=[...document.querySelectorAll('.composer .plus-wrap button, .composer .plus-btn')].find(b=>b.offsetParent!==null);
    const info={plusFound:!!plus, plusCls:plus?plus.className:null};
    if(plus)plus.click();
    await new Promise(r=>setTimeout(r,1000));
    info.menus=[...document.querySelectorAll('.plus-menu, [class*="plus-menu"]')].map(m=>({cls:m.className.slice(0,60),vis:m.offsetParent!==null,items:[...m.querySelectorAll('*')].filter(n=>n.children.length===0).map(n=>n.textContent.trim()).filter(Boolean).slice(0,15)}));
    info.plusItems=[...document.querySelectorAll('.plus-item')].map(i=>({text:i.textContent.trim().slice(0,30),vis:i.offsetParent!==null}));
    return info;
  })()`);
  console.log(JSON.stringify(r3,null,1));
  await shot('91-probe-plus');
  killApps(); process.exit(0);
})().catch((e)=>{console.error('FATAL',e);killApps();process.exit(1);});
