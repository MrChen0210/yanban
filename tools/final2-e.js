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
const RESULT = 'D:\\Temp\\opencode\\final2-result-e.json';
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
fs.mkdirSync(SHOTS, { recursive: true});
const mock = spawn(process.execPath, [path.join(__dirname, 'mock-final2.js')], { env: {...process.env, MOCK2_PORT: String(MOCK_PORT), MOCK2_LOG: MOCK_LOG}, stdio: 'ignore', windowsHide: true});
mock.unref(); await sleep(800);
killApps(); await sleep(900); launch();
page = await connect();
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri');
await sleep(3500); await closeOverlays();
// restore mock default for item1
const prefs = await ipc('preferences');
prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23'; prefs.close_behavior = 'ask';
await ipc('save_preferences', { value: prefs});

let taskId1 = null;
const openTask = async (tid) => {
await ev(`(async () => { window.confirm=()=>true;
let item=document.querySelector('.recent-item[data-task-id="${tid}"]');
if(!item){ await new Promise(r=>setTimeout(r,2500)); item=document.querySelector('.recent-item[data-task-id="${tid}"]');}
if(item)item.click(); return!!item;})()`);
await sleep(2800);
};
await attempt('1消息操作', '构造产物对话点最近项打开操作行', async () => {
const a = await mockSubmit('第一问E请保存产物', true);
taskId1 = a.snap.current_task_id;
const b = await mockSubmit('第二问E请更新产物', false);
await openTask(taskId1);
const dom = await ev(`(() => ({
msgs:[...document.querySelectorAll('#chat.msg-user')].map(n=>({i:n.dataset.index,t:n.textContent.slice(0,35)})),
bars:document.querySelectorAll('#chat.msg-actions').length,
barBtns:[...document.querySelectorAll('#chat.msg-actions')].map(b=>[...b.querySelectorAll('[data-act]')].map(x=>x.dataset.act))}))()`);
await shot('95-chat-e');
assert(dom.bars >= 2, JSON.stringify(dom));
return { taskId: taskId1, stateA: a.state, stateB: b.state, dom};
});
await attempt('1消息操作', '复制真点✓+toast', async () => {
const r = await ev(`(async () => {
const bar=document.querySelector('#chat.msg-actions');
if(!bar)return {err:'no bar'};
const btn=bar.querySelector('[data-act="copy"]');
btn.click(); await new Promise(r=>setTimeout(r,1100));
const toast=document.querySelector('.toast, #toast, [class*="toast"]');
return { btnText:btn.textContent, toast:toast?toast.textContent.trim().slice(0,60):null};
})()`);
await shot('96-copy-e');
assert(!r.err && (r.btnText === '✓' || /已复制/.test(r.toast || '')), JSON.stringify(r));
return r;
});
await attempt('1消息操作', '编辑原地+取消恢复', async () => {
const r = await ev(`(async () => {
const bar=document.querySelector('#chat.msg-actions');
const btn=bar&&bar.querySelector('[data-act="edit"]');
if(!btn)return {err:'no edit'};
btn.click(); await new Promise(r=>setTimeout(r,700));
const box=document.querySelector('.t20-edit');
const info={box:!!box,value:box?box.querySelector('textarea').value.slice(0,50):null,hint:box?box.textContent.slice(0,80):null};
if(box)box.querySelector('[data-x="cancel"]').click();
await new Promise(r=>setTimeout(r,500));
info.gone=!document.querySelector('.t20-edit');
return info;
})()`);
await shot('97-edit-e');
assert(r.box && r.gone, JSON.stringify(r));
return r;
});
await attempt('1消息操作', '回退第二问截断+产物同步+回填', async () => {
const before = await ipc('artifact_list');
const bItems = Array.isArray(before)? before: (before.items || []);
const r = await ev(`(async () => {
window.confirm=()=>true;
const msgs=[...document.querySelectorAll('#chat.msg-user[data-index]')];
const target=msgs[msgs.length-1];
if(!target)return {err:'no msg'};
let bar=target.nextElementSibling;
if(!bar||!bar.classList.contains('msg-actions'))bar=[...document.querySelectorAll('#chat.msg-actions')].pop();
const btn=bar&&bar.querySelector('[data-act="rollback"]');
if(!btn)return {err:'no rollback',idx:target.dataset.index};
btn.click();
return {idx:target.dataset.index,text:target.textContent.slice(0,50)};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(5000);
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
await sleep(3500); await closeOverlays();
const st = await ipc('session_state');
const after = await ipc('artifact_list');
const aItems = Array.isArray(after)? after: (after.items || []);
const taVal = await ev(`(() => { const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null); return ta?ta.value.slice(0,60):null;})()`);
await shot('98-rollback-e');
const msgsAfter = (st.messages || []).map((m) => (m.text || '').slice(0, 45));
assert(!msgsAfter.some((t) => t.includes('第二问E')), 'second still ' + JSON.stringify(msgsAfter));
const pick = (items) => items.filter((x) => x.title === '回退补验产物').map((x) => ({ id: x.id.slice(-6), seqs: (x.versions || []).map((v) => v.source_message_seq), trashed: x.trashed, contents: (x.versions || []).map((v) => String(v.content || '').slice(0, 28))}));
return { clicked: r, beforeArts: pick(bItems), afterArts: pick(aItems), messages: msgsAfter, refill: taVal};
});
await attempt('1消息操作', '编辑真发送重生成(mock)', async () => {
await openTask(taskId1);
const r = await ev(`(async () => {
const msgs=[...document.querySelectorAll('#chat.msg-user[data-index]')];
const target=msgs[msgs.length-1];
if(!target)return {err:'no msg'};
let bar=target.nextElementSibling;
if(!bar||!bar.classList.contains('msg-actions'))bar=[...document.querySelectorAll('#chat.msg-actions')].pop();
const editBtn=bar&&bar.querySelector('[data-act="edit"]');
if(!editBtn)return {err:'no edit'};
editBtn.click(); await new Promise(r=>setTimeout(r,700));
const box=document.querySelector('.t20-edit');
if(!box)return {err:'no box'};
const ta=box.querySelector('textarea');
ta.value='编辑后的问题E EDIT2_MARKER'; ta.dispatchEvent(new Event('input',{bubbles:true}));
box.querySelector('[data-x="send"]').click();
return {sent:true};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(10000);
const st = await ipc('session_state');
const joined = (st.messages || []).map((m) => m.text || '').join('\n');
await shot('99-edit-sent-e');
assert(joined.includes('EDIT2_MARKER'), 'edited not in session ' + JSON.stringify((st.messages || []).map((m) => (m.text || '').slice(0, 40))));
return { state: st.state, messages: (st.messages || []).map((m) => (m.text || '').slice(0, 45))};
});

await attempt('4chip连接器', '专家chip真选开发工程师几何悬停清除', async () => {
const sel = await ev(`(async () => {
const plus=[...document.querySelectorAll('.composer.plus-btn')].find(b=>b.offsetParent!==null);
if(plus)plus.click();
await new Promise(r=>setTimeout(r,1000));
const items=[...document.querySelectorAll('.composer.plus-item')].filter(i=>i.offsetParent!==null);
const expertItem=items.find(i=>i.textContent.trim().startsWith('专家'));
if(expertItem){expertItem.dispatchEvent(new MouseEvent('mouseover',{bubbles:true}));expertItem.dispatchEvent(new MouseEvent('mouseenter',{bubbles:true}));}
await new Promise(r=>setTimeout(r,900));
const sub=[...document.querySelectorAll('.composer.plus-sub-item')].filter(i=>i.offsetParent!==null);
const target=sub.find(i=>i.textContent.includes('开发工程师'));
const picked=target?target.textContent.trim().slice(0,40):null;
if(target)target.click();
await new Promise(r=>setTimeout(r,1500));
const chips=[...document.querySelectorAll('.t11-expert-chip')].map(c=>({display:c.style.display,text:c.textContent.trim(),visible:c.offsetParent!==null}));
return { subCount:sub.length, picked, chips,
selection:window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null};
})()`);
const geo = await ev(`(() => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null&&c.style.display!=='none');
if(!chip)return {err:'hidden'};
const r=chip.getBoundingClientRect(),cs=getComputedStyle(chip);
return {w:r.width,h:r.height,x:r.x,y:r.y,bg:cs.backgroundColor,radius:cs.borderRadius,
ava:getComputedStyle(chip.querySelector('.ava')).display,xx:getComputedStyle(chip.querySelector('.xx')).display};})()`);
let hover = null;
if (!geo.err) {
await page.mouse(geo.x + geo.w / 2, geo.y + geo.h / 2);
hover = await ev(`(() => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null);
return {bg:getComputedStyle(chip).backgroundColor,ava:getComputedStyle(chip.querySelector('.ava')).display,xx:getComputedStyle(chip.querySelector('.xx')).display};})()`);
await shot('100-expert-chip-e');
await page.mouse(10, 10);
}
const cleared = await ev(`(async () => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null&&c.style.display!=='none');
if(chip)chip.click(); await new Promise(r=>setTimeout(r,1200));
return { selection:window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null};})()`);
assert(!geo.err && hover && hover.bg === 'rgb(240, 240, 240)' && hover.xx!== 'none', JSON.stringify({ sel, geo, hover}));
return { sel, geo, hover, cleared};
});

await attempt('5模型弹窗', '点Magpie模型行思考等级+Fast显隐', async () => {
await ev(`(async () => { const b=[...document.querySelectorAll('button')].find(x=>x.offsetParent!==null&&x.textContent.trim()==='新建');
if(b)b.click(); await new Promise(r=>setTimeout(r,1500)); return true;})()`);
const r = await ev(`(async () => {
const btn=document.querySelector('#homeControls.ctrl.model');
if(!btn)return {err:'no ctrl'};
btn.click(); await new Promise(r=>setTimeout(r,1300));
const rail=[...document.querySelectorAll('#homeControls.mrail.rail-btn')];
const mag=rail.find(b=>b.dataset.browse==='magpie:workbuddy')||rail.find(b=>b.dataset.browse==='magpie');
if(mag)mag.click(); await new Promise(r=>setTimeout(r,900));
const rows=[...document.querySelectorAll('#homeControls.mrow')];
if(rows[0])rows[0].click(); await new Promise(r=>setTimeout(r,1100));
return { browse:mag?mag.dataset.browse:null,
models:[...document.querySelectorAll('#homeControls.mrow-name')].map(n=>n.textContent),
efforts:[...document.querySelectorAll('#homeControls.erow-name')].map(n=>n.textContent),
speedSeg:(()=>{const s=document.querySelector('#homeControls.speed-seg');return s?getComputedStyle(s).display:null})(),
ctrlText:btn.textContent.trim()};
})()`);
await shot('101-model-efforts-e');
assert(!r.err && r.efforts.length >= 3, JSON.stringify(r));
return r;
});
await attempt('5模型弹窗', 'Magpie导入测试连接后开关去重默认', async () => {
await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1200));
const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='模型');
if(btn)btn.click(); await new Promise(r=>setTimeout(r,1800)); return true;})()`);
await ev(`(async () => {
const add=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='添加提供方');
if(add)add.click(); await new Promise(r=>setTimeout(r,1500));
let mag=document.querySelector('[data-prov-opt="magpie"]');
if(!mag){const more=document.querySelector('[data-prov-more]'); if(more){more.click(); await new Promise(r=>setTimeout(r,800));} mag=document.querySelector('[data-prov-opt="magpie"]');}
if(mag)mag.click(); await new Promise(r=>setTimeout(r,1200));
const test=document.querySelector('[data-mag-test]');
if(test)test.click();
return!!test;
})()`);
await sleep(6000);
const r = await ev(`(() => {
const switches=[...document.querySelectorAll('[data-mag-model]')].map(b=>{const row=b.closest('.mag-model-row');
return {on:b.classList.contains('on'),aria:b.getAttribute('aria-checked'),row:row?row.textContent.trim().slice(0,130):null,dupOff:row?row.classList.contains('dup-off'):null};});
return { switches, dupNotes:[...document.querySelectorAll('.mag-dup-note')].map(n=>n.textContent.trim()),
bodyHasImport:/导入/.test(document.body.textContent)};
})()`);
await shot('102-magpie-import-e');
assert(r.switches.length >= 1, JSON.stringify(r));
return r;
});

  await attempt('3暂停', '真实长回复暂停状态流转再发送恢复', async () => {
    const prefs2 = await ipc('preferences');
    prefs2.default_channel = 'magpie:workbuddy'; prefs2.default_model = 'workbuddy/deepseek-v4.1-flash'; prefs2.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs2 });
    await ev(`location.reload(); true`).catch(() => {});
    await sleep(4000);
    await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
    await sleep(3500); await closeOverlays();
    const sent = await ev(`(async () => {
      const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
      if(!ta)return {err:'no composer'};
      ta.focus(); ta.value='请详细写一篇不少于4000字的地下水氟研究报告，章节很多，慢慢写，不要简略，不要提前结束。';
      ta.dispatchEvent(new Event('input',{bubbles:true}));
      await new Promise(r=>setTimeout(r,600));
      const btn=[...document.querySelectorAll('.send-btn')].find(b=>b.offsetParent!==null);
      const ctrl=document.querySelector('#homeControls .ctrl.model');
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
    await shot('103-generating-e');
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
    await shot('104-paused-e');
    assert(!['running', 'queued'].includes(after.state), 'still running transitions=' + JSON.stringify(transitions));
    const snap = await ipc('submit_task', { message: '只回复两个字：恢复', channelId: 'magpie:workbuddy', model: 'workbuddy/deepseek-v4.1-flash', expertId: 'general', startNew: false });
    const start = Date.now(); let task = null;
    while (Date.now() - start < 180000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === snap.current_task_id);
      if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    await shot('105-resumed-e');
    assert(task && task.state === 'done', 'resume state=' + (task && task.state));
    return { sent, pauseSeen, mid: { state: mid.state, genLen: mid.generation ? String(mid.generation.text || '').length : null },
      transitions, after: { state: after.state, messages: (after.messages || []).map((m) => ({ role: m.role, len: (m.text || '').length, tail: (m.text || '').slice(-90) })) },
      dom, resumeState: task.state };
  });

  await attempt('12浏览器编排', '编排杀子任务重试(轮询kill)', async () => {
    let create = await ipcRaw('orchestration_run_create', { goal: '写一篇非常详细的地下水氟研究报告并保存为文件，篇幅要长', projectDir: WORK });
    if (!create.ok) { await sleep(6000); create = await ipcRaw('orchestration_run_create', { goal: '写一篇非常详细的地下水氟研究报告并保存为文件，篇幅要长', projectDir: WORK }); }
    assert(create.ok, create.error);
    const runId = create.value.id;
    let killed = null, attempts = [];
    const t0 = Date.now();
    while (Date.now() - t0 < 240000) {
      const get = await ipcRaw('orchestration_run_get', { runId });
      const tasks = get.ok ? (get.value.tasks || []) : [];
      const running = tasks.find((t) => ['running', 'queued'].includes(t.state || t.status));
      if (running) {
        const k = await ipcRaw('orchestration_task_kill', { runId, taskId: running.id });
        attempts.push({ state: running.state || running.status, ok: k.ok, err: k.error || null });
        if (k.ok) { killed = k; break; }
      }
      if (tasks.length && tasks.every((t) => ['done', 'failed', 'cancelled', 'killed'].includes(t.state || t.status))) break;
      await sleep(2500);
    }
    await sleep(4000);
    const afterKill = await ipcRaw('orchestration_run_get', { runId });
    const akTasks = afterKill.ok ? (afterKill.value.tasks || []) : [];
    let retry = null;
    const target = akTasks.find((t) => ['failed', 'cancelled', 'killed'].includes(t.state || t.status)) || akTasks[0];
    if (target) { retry = await ipcRaw('orchestration_task_retry', { runId, taskId: target.id }); await sleep(6000); }
    const afterRetry = await ipcRaw('orchestration_run_get', { runId });
    assert(killed, 'kill never ok attempts=' + JSON.stringify(attempts.slice(-6)) + ' tasks=' + JSON.stringify(akTasks.map((t) => t.state || t.status)));
    assert(retry && retry.ok, 'retry failed ' + (retry && retry.error));
    return { runId, attempts: attempts.slice(-6),
      tasksAfterKill: akTasks.map((t) => ({ id: t.id, state: t.state || t.status, error: String(t.error || '').slice(0, 200) })),
      runStateAfterRetry: afterRetry.ok ? afterRetry.value.state : afterRetry.error,
      tasksAfterRetry: afterRetry.ok ? (afterRetry.value.tasks || []).map((t) => ({ id: t.id, state: t.state || t.status })) : null };
  });

  save();
  console.log('FINAL2_E_DONE pass=' + results.filter((r) => r.status === 'pass').length + ' fail=' + results.filter((r) => r.status === 'fail').length);
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
