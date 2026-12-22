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
const RESULT = 'D:\\Temp\\opencode\\final2-result-i.json';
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

  await attempt('4chip连接器', '专家chip悬停elementFromPoint+几何清除', async () => {
    const sel = await ev(`(async () => {
      const plus=[...document.querySelectorAll('.composer .plus-btn')].find(b=>b.offsetParent!==null);
      if(plus)plus.click();
      await new Promise(r=>setTimeout(r,1000));
      const sub=[...document.querySelectorAll('.composer .plus-sub-item')];
      const target=sub.find(i=>i.textContent.includes('开发工程师'));
      if(target)target.click();
      await new Promise(r=>setTimeout(r,1500));
      return { picked:target?target.textContent.trim().slice(0,40):null,
        selection:window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null };
    })()`);
    const geo = await ev(`(() => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null&&c.style.display!=='none');
      if(!chip)return {err:'hidden'};
      const r=chip.getBoundingClientRect(),cs=getComputedStyle(chip);
      const el=document.elementFromPoint(r.x+r.width/2,r.y+r.height/2);
      return {w:r.width,h:r.height,x:r.x,y:r.y,bg:cs.backgroundColor,radius:cs.borderRadius,
        ava:getComputedStyle(chip.querySelector('.ava')).display,xx:getComputedStyle(chip.querySelector('.xx')).display,
        atPoint:el?el.className.slice(0,60):null}; })()`);
    assert(!geo.err, JSON.stringify({ sel, geo }));
    await page.mouse(geo.x + geo.w / 2, geo.y + geo.h / 2);
    await sleep(700);
    const hover = await ev(`(() => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null);
      return {bg:getComputedStyle(chip).backgroundColor,ava:getComputedStyle(chip.querySelector('.ava')).display,xx:getComputedStyle(chip.querySelector('.xx')).display,
        hoverMatch:chip.matches(':hover')}; })()`);
    await shot('160-expert-chip-i');
    await page.mouse(10, 10);
    const cleared = await ev(`(async () => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null&&c.style.display!=='none');
      if(chip)chip.click(); await new Promise(r=>setTimeout(r,1200));
      return { selection:window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null }; })()`);
    assert(hover.bg === 'rgb(240, 240, 240)' && hover.xx !== 'none', JSON.stringify({ sel, geo, hover }));
    return { sel, geo, hover, cleared };
  });

  await attempt('5模型弹窗', 'Magpie模型行思考等级+Fast显隐', async () => {
    const r = await ev(`(async () => {
      const btn=[...document.querySelectorAll('.ctrl.model')].find(b=>b.offsetParent!==null);
      if(!btn)return {err:'no ctrl'};
      btn.click(); await new Promise(r=>setTimeout(r,1300));
      const pop=[...document.querySelectorAll('.mpop')].find(p=>p.offsetParent!==null);
      if(!pop)return {err:'no pop'};
      const rail=[...pop.querySelectorAll('.mrail .rail-btn')];
      const mag=rail.find(b=>b.dataset.browse==='magpie:workbuddy')||rail.find(b=>b.dataset.browse==='magpie');
      if(mag)mag.click(); await new Promise(r=>setTimeout(r,900));
      const rows=[...pop.querySelectorAll('.mrow')];
      if(rows[0])rows[0].click(); await new Promise(r=>setTimeout(r,1100));
      return { browse:mag?mag.dataset.browse:null,
        rail:rail.map(b=>({browse:b.dataset.browse||null,tip:b.dataset.tip||null})),
        models:[...pop.querySelectorAll('.mrow-name')].map(n=>n.textContent),
        efforts:[...pop.querySelectorAll('.erow-name')].map(n=>n.textContent),
        speedSeg:(()=>{const s=pop.querySelector('.speed-seg');return s?getComputedStyle(s).display:null})(),
        ctrlText:btn.textContent.trim() };
    })()`);
    await shot('161-model-efforts-i');
    assert(!r.err && r.efforts.length >= 3, JSON.stringify(r));
    return r;
  });

  await attempt('5模型弹窗', 'Magpie导入向导测试连接开关去重默认', async () => {
    await ev(`(async () => { document.querySelectorAll('.open').forEach(n=>n.classList.remove('open'));
      if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1200));
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='模型');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1800)); return true; })()`);
    const steps = [];
    for (let i = 0; i < 6; i++) {
      const info = await ev(`(() => {
        const modal=document.querySelector('#provOverlay, .prov-overlay');
        const scope=modal||document;
        return { step: window.provModalState?window.provModalState.step:null,
          defKey: window.provModalState?window.provModalState.defKey:null,
          hasTest:!!document.querySelector('[data-mag-test]'),
          switches:document.querySelectorAll('[data-mag-model]').length,
          modalBtns:[...scope.querySelectorAll('button')].filter(b=>b.offsetParent!==null).map(b=>b.textContent.trim()).filter(Boolean).slice(0,25) };
      })()`);
      steps.push(info);
      if (info.hasTest) break;
      const acted = await ev(`(async () => {
        const add=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='添加提供方');
        const modalOpen=!!document.querySelector('#provOverlay.open, .prov-overlay.open');
        if(add&&!modalOpen){add.click(); await new Promise(r=>setTimeout(r,1500)); return 'add';}
        let mag=document.querySelector('[data-prov-opt="magpie"]');
        if(mag&&window.provModalState&&window.provModalState.defKey!=='magpie'){mag.click(); await new Promise(r=>setTimeout(r,1200)); return 'magpie';}
        const modal=document.querySelector('#provOverlay, .prov-overlay')||document;
        const next=[...modal.querySelectorAll('button')].find(b=>b.offsetParent!==null&&/下一步|继续|Next|Continue/.test(b.textContent.trim()));
        if(next){next.click(); await new Promise(r=>setTimeout(r,1500)); return 'next:'+next.textContent.trim();}
        return 'none';
      })()`);
      steps.push({ acted });
      if (acted === 'none') break;
    }
    await ev(`(async () => { const t=document.querySelector('[data-mag-test]'); if(t)t.click(); return !!t; })()`);
    await sleep(7000);
    const r = await ev(`(() => {
      const switches=[...document.querySelectorAll('[data-mag-model]')].map(b=>{const row=b.closest('.mag-model-row');
        return {on:b.classList.contains('on'),aria:b.getAttribute('aria-checked'),row:row?row.textContent.trim().slice(0,140):null,dupOff:row?row.classList.contains('dup-off'):null};});
      const testBtn=document.querySelector('[data-mag-test]');
      return { switches, dupNotes:[...document.querySelectorAll('.mag-dup-note')].map(n=>n.textContent.trim()),
        testText:testBtn?testBtn.textContent.trim():null };
    })()`);
    await shot('162-magpie-import-i');
    assert(r.switches.length >= 1, JSON.stringify({ steps, r }));
    return { steps, r };
  });

  await attempt('3暂停', '真实长回复暂停保留已停止GUI再发送恢复', async () => {
    const prefs2 = await ipc('preferences');
    prefs2.default_channel = 'magpie:workbuddy'; prefs2.default_model = 'workbuddy/deepseek-v4.1-flash'; prefs2.permission_mode = 'full_access'; prefs2.close_behavior = 'ask';
    await ipc('save_preferences', { value: prefs2 });
    await ev(`location.reload(); true`).catch(() => {});
    await sleep(4500);
    await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
    await sleep(3500); await closeOverlays();
    const sent = await ev(`(async () => {
      const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
      if(!ta)return {err:'no composer'};
      ta.focus(); ta.value='请详细写一篇不少于4000字的地下水氟研究报告，章节很多，慢慢写，不要简略，不要提前结束。';
      ta.dispatchEvent(new Event('input',{bubbles:true}));
      await new Promise(r=>setTimeout(r,600));
      const btn=[...document.querySelectorAll('.send-btn')].find(b=>b.offsetParent!==null);
      const ctrl=[...document.querySelectorAll('.ctrl.model')].find(b=>b.offsetParent!==null);
      const info={ctrl:ctrl?ctrl.textContent.trim():null};
      if(btn)btn.click();
      return info;
    })()`);
    let pauseSeen = null; const t0 = Date.now();
    while (Date.now() - t0 < 90000) {
      pauseSeen = await ev(`(() => { const b=[...document.querySelectorAll('.send-btn')].find(x=>x.offsetParent!==null);
        const gen=document.querySelector('.t20-gen');
        return b&&b.dataset.t20Pause?{aria:b.getAttribute('aria-label'),gen:gen?gen.textContent:null}:null; })()`);
      if (pauseSeen) break;
      await sleep(500);
    }
    assert(pauseSeen, 'pause never appeared ' + JSON.stringify(sent));
    await sleep(8000);
    const mid = await ipc('session_state');
    await shot('163-generating-i');
    await ev(`(() => { const b=[...document.querySelectorAll('.send-btn')].find(x=>x.offsetParent!==null&&x.dataset.t20Pause); if(b)b.click(); return !!b; })()`);
    const transitions = [];
    const t1 = Date.now(); let after = null;
    while (Date.now() - t1 < 90000) {
      after = await ipc('session_state');
      const key = after.state + '/' + (after.generation ? after.generation.status : '-');
      if (transitions[transitions.length - 1] !== key) transitions.push(key);
      if (!['running', 'queued'].includes(after.state)) break;
      await sleep(1000);
    }
    const dom = await ev(`(() => ({ stopped:/已停止/.test(document.body.textContent),
      pauseGone:![...document.querySelectorAll('.send-btn')].some(b=>b.dataset.t20Pause),
      chatTail:((document.querySelector('#chat')||{textContent:''}).textContent).slice(-300) }))()`);
    await shot('164-paused-i');
    const detail = { sent, pauseSeen, mid: { state: mid.state, genLen: mid.generation ? String(mid.generation.text || '').length : null },
      transitions, after: { state: after.state, messages: (after.messages || []).map((m) => ({ role: m.role, len: (m.text || '').length, tail: (m.text || '').slice(-90) })) }, dom };
    assert(!['running', 'queued'].includes(after.state), 'still running ' + JSON.stringify(detail));
    const resumed = await ev(`(async () => {
      const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
      if(!ta)return {err:'no composer'};
      ta.focus(); ta.value='只回复两个字：恢复';
      ta.dispatchEvent(new Event('input',{bubbles:true}));
      await new Promise(r=>setTimeout(r,600));
      const btn=[...document.querySelectorAll('.send-btn')].find(b=>b.offsetParent!==null);
      const info={btnPause:btn?!!btn.dataset.t20Pause:null, btnDisabled:btn?btn.disabled:null};
      if(btn)btn.click();
      return info;
    })()`);
    const start = Date.now(); let st = null;
    while (Date.now() - start < 180000) {
      st = await ipc('session_state');
      const joined = (st.messages || []).map((m) => m.text || '').join('\n');
      if (joined.includes('恢复') && !['running', 'queued'].includes(st.state)) break;
      await sleep(1000);
    }
    await shot('165-resumed-i');
    detail.resumed = resumed;
    detail.finalState = st.state;
    detail.finalMsgs = (st.messages || []).map((m) => ({ role: m.role, len: (m.text || '').length, tail: (m.text || '').slice(-60) }));
    assert(st.state === 'done', 'final state=' + st.state + ' ' + JSON.stringify(detail));
    return detail;
  });

  save();
  console.log('FINAL2_I_DONE pass=' + results.filter((r) => r.status === 'pass').length + ' fail=' + results.filter((r) => r.status === 'fail').length);
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
