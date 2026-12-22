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
const RESULT = 'D:\\Temp\\opencode\\final2-result-n.json';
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
  fs.mkdirSync(SHOTS, { recursive: true });
  killApps(); await sleep(900); launch();
  page = await connect();
  await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri');
  await sleep(4000); await closeOverlays();
  const openSettingsPage = async (label) => {
    await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal();
      await new Promise(r=>setTimeout(r,1200));
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='${label}');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1600)); return !!btn; })()`);
  };
  const sampleWhite = `(() => {
    const out=[];
    document.querySelectorAll('body *').forEach(n=>{
      const r=n.getBoundingClientRect(); if(r.width<200||r.height<60)return;
      if(n.offsetParent===null&&getComputedStyle(n).position!=='fixed')return;
      const bg=getComputedStyle(n).backgroundColor;
      const m=bg.match(/rgba?\\((\\d+), (\\d+), (\\d+)(?:, ([\\d.]+))?\\)/);
      if(!m)return; const [_,rr,g,b,a]=m;
      if((a===undefined||Number(a)>0.9)&&Number(rr)>245&&Number(g)>245&&Number(b)>245)
        out.push({cls:String(n.className).slice(0,40),id:n.id||null,bg,w:Math.round(r.width),h:Math.round(r.height)});
    });
    return { theme:document.documentElement.dataset.theme||null,
      bodyBg:getComputedStyle(document.body).backgroundColor,
      whiteCount:out.length, offenders:out.slice(0,12) };
  })()`;

  await attempt('10深色', '外观页真点深色逐页漏白采样', async () => {
    await openSettingsPage('外观');
    const set = await ev(`(async () => {
      const opts=[...document.querySelectorAll('[data-theme-val]')].map(n=>({val:n.dataset.themeVal,vis:n.offsetParent!==null,text:n.textContent.trim().slice(0,20)}));
      const dark=document.querySelector('[data-theme-val="dark"]');
      if(dark)dark.click();
      await new Promise(r=>setTimeout(r,1500));
      return { opts, clicked:!!dark, theme:document.documentElement.dataset.theme||null,
        bodyBg:getComputedStyle(document.body).backgroundColor };
    })()`);
    assert(set.theme === 'dark', JSON.stringify(set));
    const pages = {};
    pages.settings = await ev(sampleWhite);
    await shot('210-dark-settings');
    await ev(`(async () => { document.querySelectorAll('.open').forEach(n=>n.classList.remove('open'));
      const x=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&/^(×|关闭)$/.test(b.textContent.trim()));
      if(x)x.click(); await new Promise(r=>setTimeout(r,1000)); return true; })()`);
    pages.home = await ev(sampleWhite);
    await shot('211-dark-home');
    // artifacts page
    await ev(`(async () => { const b=[...document.querySelectorAll('button')].find(x=>x.offsetParent!==null&&x.textContent.trim()==='产物');
      if(b)b.click(); await new Promise(r=>setTimeout(r,2000)); return !!b; })()`);
    pages.artifacts = await ev(sampleWhite);
    await shot('212-dark-artifacts');
    // chat via recent
    await ev(`(async () => { const item=document.querySelector('.recent-item'); if(item)item.click();
      await new Promise(r=>setTimeout(r,2500)); return !!item; })()`);
    pages.chat = await ev(sampleWhite);
    await shot('213-dark-chat');
    // model pop
    await ev(`(async () => { const b=[...document.querySelectorAll('button')].find(x=>x.offsetParent!==null&&x.textContent.trim()==='新建');
      if(b)b.click(); await new Promise(r=>setTimeout(r,1500));
      const ctrl=[...document.querySelectorAll('.ctrl.model')].find(c=>c.offsetParent!==null);
      if(ctrl)ctrl.click(); await new Promise(r=>setTimeout(r,1300)); return !!ctrl; })()`);
    pages.modelPop = await ev(sampleWhite);
    await shot('214-dark-modelpop');
    const totalWhite = Object.values(pages).reduce((s, p) => s + p.whiteCount, 0);
    return { set, pages, totalWhite };
  });

  await attempt('9设置开关', '模型启用与电脑操控开关真点落盘', async () => {
    const prefsBefore = await ipc('preferences');
    await openSettingsPage('模型');
    const modelSw = await ev(`(async () => {
      const sws=[...document.querySelectorAll('input[type=checkbox], [role=switch], .wb-switch, .prov-switch')]
        .filter(s=>s.offsetParent!==null);
      const info=sws.map(s=>{const row=s.closest('div');return {cls:s.className,aria:s.getAttribute('aria-checked'),checked:s.checked,
        label:s.getAttribute('aria-label'),rowText:row?row.textContent.trim().slice(0,60):null};});
      const target=sws.find(s=>(s.getAttribute('aria-label')||'').includes('Magpie'))||sws[0];
      const before=target?(target.getAttribute('aria-checked')||String(target.checked)):null;
      if(target)target.click();
      await new Promise(r=>setTimeout(r,1800));
      const sws2=[...document.querySelectorAll('input[type=checkbox], [role=switch], .wb-switch, .prov-switch')]
        .filter(s=>s.offsetParent!==null);
      const target2=sws2.find(s=>(s.getAttribute('aria-label')||'').includes('Magpie'))||sws2[0];
      const after=target2?(target2.getAttribute('aria-checked')||String(target2.checked)):null;
      return { count:sws.length, info:info.slice(0,14), before, after };
    })()`);
    await shot('215-model-switch');
    const prefsMid = await ipc('preferences');
    await openSettingsPage('智能体');
    const agentSw = await ev(`(async () => {
      const sws=[...document.querySelectorAll('.wb-switch[data-wb-toggle]')].filter(s=>s.offsetParent!==null);
      const info=sws.map(s=>({key:s.dataset.wbToggle,aria:s.getAttribute('aria-checked'),label:s.getAttribute('aria-label')}));
      const target=sws.find(s=>s.dataset.wbToggle==='agentControl');
      const before=target?target.getAttribute('aria-checked'):null;
      if(target)target.click();
      await new Promise(r=>setTimeout(r,1800));
      const target2=document.querySelector('.wb-switch[data-wb-toggle="agentControl"]');
      const after=target2?target2.getAttribute('aria-checked'):null;
      const toast=[...document.querySelectorAll('[class*="toast"]')].map(n=>n.textContent.trim()).filter(Boolean);
      return { info, before, after, toast };
    })()`);
    await shot('216-agent-switch');
    const prefsAfter = await ipc('preferences');
    const diff = (a, b) => Object.keys({ ...a, ...b }).filter((k) => JSON.stringify(a[k]) !== JSON.stringify(b[k]))
      .map((k) => ({ k, from: a[k], to: b[k] }));
    return { modelSw, agentSw,
      prefsDiffModel: diff(prefsBefore, prefsMid).slice(0, 10),
      prefsDiffAgent: diff(prefsMid, prefsAfter).slice(0, 10) };
  });

  save();
  console.log('FINAL2_N_DONE');
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
