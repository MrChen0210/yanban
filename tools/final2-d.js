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
const RESULT = 'D:\\Temp\\opencode\\final2-result-d.json';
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
fs.rmSync(DATA, { recursive: true, force: true}); fs.rmSync(WORK, { recursive: true, force: true});
fs.mkdirSync(DATA, { recursive: true}); fs.mkdirSync(WORK, { recursive: true}); fs.mkdirSync(SHOTS, { recursive: true});
fs.writeFileSync(MOCK_LOG, '');
const mock = spawn(process.execPath, [path.join(__dirname, 'mock-final2.js')], { env: {...process.env, MOCK2_PORT: String(MOCK_PORT), MOCK2_LOG: MOCK_LOG}, stdio: 'ignore', windowsHide: true});
mock.unref(); await sleep(800);
killApps(); await sleep(900); launch();
page = await connect();
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri');
await waitFor(`typeof window.openSettingsModal === 'function'`, 120000, 'ui');
await sleep(2500);
for (const stage of ['login', 'assistant', 'model']) await ipcRaw('onboarding_skip', { stage});
await closeOverlays();
await attempt('0准备D', 'mock+偏好+重载', async () => {
const provider = await ipcRaw('custom_provider_save', { provider: { id: 'mockfinal', name: 'Final2 Mock', protocol: 'openai_chat', endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCKFINAL_KEY', icon: 'cloud', trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: ''}});
assert(provider.ok, provider.error);
const prefs = await ipc('preferences');
prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23'; prefs.permission_mode = 'full_access'; prefs.close_behavior = 'ask';
await ipc('save_preferences', { value: prefs});
await ev(`location.reload(); true`).catch(() => {});
await sleep(4000);
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
await sleep(3000); await closeOverlays();
return { ok: true};
});

let taskId1 = null;
await attempt('1消息操作', '构造产物对话+聊天DOM操作行出现(修复后)', async () => {
const a = await mockSubmit('第一问请保存产物', true);
taskId1 = a.snap.current_task_id;
const b = await mockSubmit('第二问请更新产物', false);
await ipcRaw('select_task', { taskId: taskId1});
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm=()=>true; return true;})()`);
await sleep(2500);
const dom = await ev(`(() => ({
streamMsgs: [...document.querySelectorAll('#stream article.message')].map(n=>({cls:n.className,i:n.dataset.index,t:(n.querySelector('.message-body')||n).textContent.slice(0,35)})),
bars: document.querySelectorAll('.msg-actions').length,
appActions: document.querySelectorAll('.message-actions').length}))()`);
await shot('70-chat-fixed');
assert(dom.bars >= 2, 'msg-actions bars=' + dom.bars + ' ' + JSON.stringify(dom));
return { taskId: taskId1, stateA: a.state, stateB: b.state, dom};
});
await attempt('1消息操作', '复制真点✓+toast', async () => {
const r = await ev(`(async () => {
const bar=document.querySelector('.msg-actions');
if(!bar)return {err:'no bar'};
const btn=bar.querySelector('[data-act="copy"]');
btn.click(); await new Promise(r=>setTimeout(r,1000));
const toast=document.querySelector('.toast, #toast, [class*="toast"]');
return { btnText:btn.textContent, toast:toast?toast.textContent.trim().slice(0,60):null};
})()`);
await shot('71-copy');
assert(!r.err && (r.btnText === '✓' || /已复制/.test(r.toast || '')), JSON.stringify(r));
return r;
});
await attempt('1消息操作', '编辑原地+取消恢复', async () => {
const r = await ev(`(async () => {
const bar=document.querySelector('.msg-actions');
const btn=bar&&bar.querySelector('[data-act="edit"]');
if(!btn)return {err:'no edit'};
btn.click(); await new Promise(r=>setTimeout(r,700));
const box=document.querySelector('.t20-edit');
const info={box:!!box,value:box?box.querySelector('textarea').value.slice(0,50):null,
hint:box?box.textContent.slice(0,70):null};
if(box)box.querySelector('[data-x="cancel"]').click();
await new Promise(r=>setTimeout(r,500));
info.gone=!document.querySelector('.t20-edit');
return info;
})()`);
await shot('72-edit');
assert(r.box && r.gone, JSON.stringify(r));
return r;
});
await attempt('1消息操作', '回退第二问截断+产物同步+回填', async () => {
const before = await ipc('artifact_list');
const bItems = Array.isArray(before)? before: (before.items || []);
const r = await ev(`(async () => {
window.confirm=()=>true;
const msgs=[...document.querySelectorAll('#stream article.message.user[data-index]')];
const target=msgs[msgs.length-1];
if(!target)return {err:'no msg'};
let bar=target.nextElementSibling;
if(!bar||!bar.classList.contains('msg-actions'))bar=[...document.querySelectorAll('.msg-actions')].pop();
const btn=bar&&bar.querySelector('[data-act="rollback"]');
if(!btn)return {err:'no rollback',idx:target.dataset.index,barCls:bar&&bar.className};
btn.click();
return {idx:target.dataset.index,text:(target.querySelector('.message-body')||target).textContent.slice(0,50)};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(4500);
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload2');
await sleep(3500); await closeOverlays();
const st = await ipc('session_state');
const after = await ipc('artifact_list');
const aItems = Array.isArray(after)? after: (after.items || []);
const taVal = await ev(`(() => { const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null); return ta?ta.value.slice(0,60):null;})()`);
await shot('73-rollback');
const msgsAfter = (st.messages || []).map((m) => (m.text || '').slice(0, 40));
assert(!msgsAfter.some((t) => t.includes('第二问')), 'second msg still present ' + JSON.stringify(msgsAfter));
return { clicked: r,
beforeArts: bItems.filter((x) => x.title === '回退补验产物').map((x) => ({ seqs: (x.versions || []).map((v) => v.source_message_seq), trashed: x.trashed})),
afterArts: aItems.filter((x) => x.title === '回退补验产物').map((x) => ({ seqs: (x.versions || []).map((v) => v.source_message_seq), trashed: x.trashed, contents: (x.versions || []).map((v) => String(v.content || '').slice(0, 30))})),
messages: msgsAfter, refill: taVal};
});
await attempt('1消息操作', '编辑真发送重生成(mock)', async () => {
await ipcRaw('select_task', { taskId: taskId1});
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm=()=>true; return true;})()`);
await sleep(2000);
const r = await ev(`(async () => {
const msgs=[...document.querySelectorAll('#stream article.message.user[data-index]')];
const target=msgs[msgs.length-1];
if(!target)return {err:'no msg'};
let bar=target.nextElementSibling;
if(!bar||!bar.classList.contains('msg-actions'))bar=[...document.querySelectorAll('.msg-actions')].pop();
const editBtn=bar&&bar.querySelector('[data-act="edit"]');
if(!editBtn)return {err:'no edit'};
editBtn.click(); await new Promise(r=>setTimeout(r,700));
const box=document.querySelector('.t20-edit');
if(!box)return {err:'no box'};
const ta=box.querySelector('textarea');
ta.value='编辑后的问题 EDIT2_MARKER'; ta.dispatchEvent(new Event('input',{bubbles:true}));
box.querySelector('[data-x="send"]').click();
return {sent:true};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(9000);
const st = await ipc('session_state');
const joined = (st.messages || []).map((m) => m.text || '').join('\n');
await shot('74-edit-sent');
assert(joined.includes('EDIT2_MARKER'), 'edited msg not in session');
return { state: st.state, messages: (st.messages || []).map((m) => (m.text || '').slice(0, 40))};
});

/* expert chip probe + model efforts + magpie import */
await attempt('4chip连接器', '专家chip真选非通用+几何悬停清除', async () => {
await ev(`(() => { if (window.showView) window.showView('home'); return true;})()`);
await sleep(900);
const probe = await ev(`(async () => {
const composers=[...document.querySelectorAll('.composer')].map(c=>({visible:c.offsetParent!==null,cls:c.className}));
const plusBtns=[...document.querySelectorAll('.composer.plus-wrap button,.composer.plus-btn')].map(b=>({visible:b.offsetParent!==null,text:b.textContent.trim().slice(0,20)}));
return { composers, plusBtns};
})()`);
const sel = await ev(`(async () => {
const plusBtn=[...document.querySelectorAll('.composer.plus-wrap button,.composer.plus-btn')].find(b=>b.offsetParent!==null);
if(plusBtn)plusBtn.click();
await new Promise(r=>setTimeout(r,900));
const items=[...document.querySelectorAll('.composer.plus-item')].filter(i=>i.offsetParent!==null);
const labels=items.map(i=>i.textContent.trim().slice(0,30));
const expertItem=items.find(i=>i.textContent.includes('专家'));
if(expertItem){expertItem.dispatchEvent(new MouseEvent('mouseover',{bubbles:true}));await new Promise(r=>setTimeout(r,600));expertItem.click();}
await new Promise(r=>setTimeout(r,1000));
const sub=[...document.querySelectorAll('.composer.plus-sub-item')].filter(i=>i.offsetParent!==null);
const subLabels=sub.map(i=>i.textContent.trim().slice(0,35));
const target=sub.find(i=>i.textContent.includes('开发工程师'))||sub.find(i=>!i.textContent.includes('通用'));
const picked=target?target.textContent.trim().slice(0,40):null;
if(target)target.click();
await new Promise(r=>setTimeout(r,1400));
const chip=document.querySelector('#t11ExpertChip');
const chips=[...document.querySelectorAll('.t11-expert-chip')].map(c=>({display:c.style.display,text:c.textContent.trim(),visible:c.offsetParent!==null}));
return { labels, subLabels:subLabels.slice(0,8), picked, chips,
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
return {bg:getComputedStyle(chip).backgroundColor,color:getComputedStyle(chip).color,
ava:getComputedStyle(chip.querySelector('.ava')).display,xx:getComputedStyle(chip.querySelector('.xx')).display};})()`);
await shot('75-expert-chip');
await page.mouse(10, 10);
}
const cleared = await ev(`(async () => { const chip=[...document.querySelectorAll('.t11-expert-chip')].find(c=>c.offsetParent!==null&&c.style.display!=='none');
if(chip)chip.click(); await new Promise(r=>setTimeout(r,1100));
return { selection:window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null};})()`);
assert(!geo.err && hover && hover.bg === 'rgb(240, 240, 240)', 'chip geo/hover ' + JSON.stringify({ sel, geo, hover}));
return { probe, sel, geo, hover, cleared};
});
await attempt('5模型弹窗', '点Magpie模型行思考等级档位+Fast显隐', async () => {
await ev(`(() => { if (window.showView) window.showView('home'); return true;})()`);
await sleep(800);
const r = await ev(`(async () => {
const btn=document.querySelector('#homeControls.ctrl.model');
btn.click(); await new Promise(r=>setTimeout(r,1200));
const rail=[...document.querySelectorAll('#homeControls.mrail.rail-btn')];
const mag=rail.find(b=>b.dataset.browse==='magpie:workbuddy')||rail.find(b=>b.dataset.browse==='magpie');
if(mag)mag.click(); await new Promise(r=>setTimeout(r,900));
const rows=[...document.querySelectorAll('#homeControls.mrow')];
if(rows[0])rows[0].click(); await new Promise(r=>setTimeout(r,1000));
return { railBrowse:mag?mag.dataset.browse:null,
models:[...document.querySelectorAll('#homeControls.mrow-name')].map(n=>n.textContent),
efforts:[...document.querySelectorAll('#homeControls.erow-name')].map(n=>n.textContent),
emodel:(document.querySelector('#homeControls.emodel')||{}).textContent,
speedSeg:(()=>{const s=document.querySelector('#homeControls.speed-seg');return s?getComputedStyle(s).display:null})(),
ctrlText:btn.textContent.trim()};
})()`);
await shot('76-model-efforts');
assert(r.efforts.length >= 3, 'efforts ' + JSON.stringify(r));
return r;
});
await attempt('5模型弹窗', '添加提供方→Magpie配置→导入开关去重默认', async () => {
await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1200));
const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='模型');
if(btn)btn.click(); await new Promise(r=>setTimeout(r,1800)); return true;})()`);
const r = await ev(`(async () => {
const add=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='添加提供方');
if(add)add.click(); await new Promise(r=>setTimeout(r,1800));
const opts=[...document.querySelectorAll('[data-prov-opt]')].map(b=>({kind:b.dataset.provOpt,text:b.textContent.trim().slice(0,30)}));
const more=document.querySelector('[data-prov-more]');
return { clickedAdd:!!add, opts, hasMore:!!more};
})()`);
await shot('77-add-provider');
const r2 = await ev(`(async () => {
let mag=document.querySelector('[data-prov-opt="magpie"]');
if(!mag){const more=document.querySelector('[data-prov-more]'); if(more){more.click(); await new Promise(r=>setTimeout(r,900));} mag=document.querySelector('[data-prov-opt="magpie"]');}
if(mag)mag.click(); await new Promise(r=>setTimeout(r,900));
const btns=[...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null).map(b=>b.textContent.trim()).filter(Boolean);
return { clickedMagpie:!!mag, btns:[...new Set(btns)].slice(0,25)};
})()`);
await shot('78-magpie-opt');
const r3 = await ev(`(async () => {
// advance wizard steps if present
for(let i=0;i<3;i++){
const next=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&/^(下一步|继续|Next|Continue)$/.test(b.textContent.trim()));
if(!next)break; next.click(); await new Promise(r=>setTimeout(r,1400));
}
const switches=[...document.querySelectorAll('[data-mag-model]')].map(b=>{const row=b.closest('.mag-model-row');
return {on:b.classList.contains('on'),checked:b.getAttribute('aria-checked'),row:row?row.textContent.trim().slice(0,110):null,dupOff:row?row.classList.contains('dup-off'):null};});
const bodyText=document.body.textContent;
return { switches, dupNotes:document.querySelectorAll('.mag-dup-note').length,
detect:(bodyText.match(/已检测到 Magpie 运行中[^·]*/)||bodyText.match(/未检测到本机 Magpie/)||[null])[0],
hasTestBtn:!!document.querySelector('[data-mag-test]')};
})()`);
await shot('79-magpie-import');
return { add: r, opt: r2, config: r3};
});

  /* 3 pause + 11 real with magpie:workbuddy */
  let ch = null, model = null, effort = null;
  await attempt('3暂停', '真实通道magpie:workbuddy选定', async () => {
    const reg = await ipc('model_registry');
    const chan = (reg.channels || []).find((c) => c.id === 'magpie:workbuddy') || (reg.channels || []).find((c) => c.id.startsWith('magpie:'));
    assert(chan && chan.models.length, 'no magpie subchannel ' + JSON.stringify((reg.channels || []).map((c) => c.id)));
    ch = chan.id; model = chan.models[0].id;
    effort = chan.models[0].default_effort || (chan.models[0].efforts || []).map((e) => e.value || e)[0];
    const prefs = await ipc('preferences');
    prefs.default_channel = ch; prefs.default_model = model; prefs.default_effort = effort; prefs.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs });
    await ev(`location.reload(); true`).catch(() => {});
    await sleep(4000);
    await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload3');
    await sleep(3500); await closeOverlays();
    const ctrl = await ev(`(() => { const b=document.querySelector('#homeControls .ctrl.model'); return b?b.textContent.trim():null; })()`);
    return { ch, model, effort, ctrl };
  });
  await attempt('3暂停', '真实长回复点暂停保留已停止再发送恢复', async () => {
    assert(ch, 'no channel');
    await ev(`(async () => { if (window.showView) window.showView('home'); await new Promise(r=>setTimeout(r,900)); return true; })()`);
    const sent = await ev(`(async () => {
      const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
      if(!ta)return {err:'no composer'};
      ta.focus(); ta.value='请详细写一篇不少于3000字的地下水氟研究报告，包含很多章节，慢慢写，不要简略。';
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
    assert(pauseSeen, 'pause btn never appeared sent=' + JSON.stringify(sent));
    await sleep(6000);
    const mid = await ipc('session_state');
    await shot('80-generating');
    await ev(`(() => { const b=[...document.querySelectorAll('.send-btn')].find(x=>x.offsetParent!==null&&x.dataset.t20Pause); if(b)b.click(); return !!b; })()`);
    await sleep(5000);
    const after = await ipc('session_state');
    const dom = await ev(`(() => ({ stopped:/已停止/.test(document.body.textContent),
      pauseGone:![...document.querySelectorAll('.send-btn')].some(b=>b.dataset.t20Pause),
      chatTail:((document.querySelector('#stream')||document.querySelector('#chat')||{textContent:''}).textContent).slice(-260) }))()`);
    await shot('81-paused');
    const snap = await ipc('submit_task', { message: '只回复两个字：恢复', channelId: ch, model, expertId: 'general', startNew: false });
    const start = Date.now(); let task = null;
    while (Date.now() - start < 180000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === snap.current_task_id);
      if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    await shot('82-resumed');
    assert(task && task.state === 'done', 'resume state=' + (task && task.state));
    return { sent, pauseSeen, mid: { state: mid.state, genLen: mid.generation ? String(mid.generation.text || '').length : null },
      after: { state: after.state, messages: (after.messages || []).map((m) => ({ role: m.role, len: (m.text || '').length, tail: (m.text || '').slice(-100) })) },
      dom, resumeState: task.state };
  });
  await attempt('11Superpowers', '真实通道写代码完成', async () => {
    const snap = await ipc('submit_task', { message: '帮我修一个bug：写一个JS函数实现登录校验，只给代码和简短说明。', channelId: ch, model, expertId: 'general', startNew: true });
    const start = Date.now(); let task = null;
    while (Date.now() - start < 240000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === snap.current_task_id);
      if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    const st = await ipc('session_state');
    await shot('83-real-coding');
    assert(task && task.state === 'done', 'state=' + (task && task.state));
    return { ch, model, state: task.state, lastMsg: (st.messages || []).slice(-1).map((m) => (m.text || '').slice(0, 280)) };
  });

  /* 12 orch kill */
  await attempt('12浏览器编排', '编排运行中杀子任务报错重试', async () => {
    let create = await ipcRaw('orchestration_run_create', { goal: '写一篇很长的地下水氟研究报告并保存为文件，内容要非常详细', projectDir: WORK });
    if (!create.ok) { await sleep(5000); create = await ipcRaw('orchestration_run_create', { goal: '写一篇很长的地下水氟研究报告并保存为文件，内容要非常详细', projectDir: WORK }); }
    assert(create.ok, create.error);
    const runId = create.value.id;
    let killed = null, killState = null, seenStates = [];
    const t0 = Date.now();
    while (Date.now() - t0 < 180000) {
      const get = await ipcRaw('orchestration_run_get', { runId });
      const tasks = get.ok ? (get.value.tasks || []) : [];
      seenStates = tasks.map((t) => t.state || t.status);
      const running = tasks.find((t) => ['running', 'queued'].includes(t.state || t.status));
      if (running) { killState = running.state || running.status;
        killed = await ipcRaw('orchestration_task_kill', { runId, taskId: running.id }); break; }
      if (tasks.length && tasks.every((t) => ['done', 'failed', 'cancelled', 'killed'].includes(t.state || t.status))) break;
      await sleep(600);
    }
    await sleep(3500);
    const afterKill = await ipcRaw('orchestration_run_get', { runId });
    const akTasks = afterKill.ok ? (afterKill.value.tasks || []) : [];
    let retry = null;
    if (akTasks[0]) { retry = await ipcRaw('orchestration_task_retry', { runId, taskId: akTasks[0].id }); await sleep(5000); }
    const afterRetry = await ipcRaw('orchestration_run_get', { runId });
    assert(killed && killed.ok, 'kill failed state=' + killState + ' seen=' + JSON.stringify(seenStates) + ' err=' + (killed && killed.error));
    assert(retry && retry.ok, 'retry failed ' + (retry && retry.error));
    return { runId, killState, tasksAfterKill: akTasks.map((t) => ({ id: t.id, state: t.state || t.status, error: String(t.error || '').slice(0, 180) })),
      runStateAfterRetry: afterRetry.ok ? afterRetry.value.state : afterRetry.error,
      tasksAfterRetry: afterRetry.ok ? (afterRetry.value.tasks || []).map((t) => ({ id: t.id, state: t.state || t.status })) : null };
  });

  /* 13 tray debug */
  await attempt('13托盘', '关闭窗口弹窗勾选记住最小化到托盘', async () => {
    const prefs0 = await ipc('preferences');
    prefs0.close_behavior = 'ask';
    await ipc('save_preferences', { value: prefs0 });
    await sleep(800);
    const prefsCheck = await ipc('preferences');
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>n.classList.remove('open'));
      if (window.showView) window.showView('home'); return true; })()`);
    await sleep(800);
    const ps = "Add-Type -Name W2 -Namespace X2 -MemberDefinition '[DllImport(\"user32.dll\")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l); [DllImport(\"user32.dll\")] public static extern bool IsWindowVisible(IntPtr h);'; " +
      "$ps = Get-Process yanban-desktop -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 }; " +
      "$ps | ForEach-Object { \"$($_.Id) handle=$($_.MainWindowHandle) visible=$([X2.W2]::IsWindowVisible($_.MainWindowHandle)) title=[$($_.MainWindowTitle)]\" }; " +
      "$p = $ps | Select-Object -First 1; " +
      "if ($p) { [X2.W2]::PostMessage($p.MainWindowHandle, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero) }";
    const out = execSync('powershell -NoProfile -Command "' + ps.replace(/"/g, '\\"') + '"', { encoding: 'utf8' });
    await sleep(3000);
    const dlg = await ev(`(() => { const o=document.querySelector('#closeChoiceOverlay');
      return { exists:!!o, shown:o?o.classList.contains('show'):false, text:o?o.textContent.trim().slice(0,100):null }; })()`);
    await shot('84-close-dialog');
    assert(dlg.shown, 'dialog not shown ' + JSON.stringify(dlg) + ' ps=' + out + ' prefs=' + prefsCheck.close_behavior);
    await ev(`(async () => { document.querySelector('#closeChoiceRemember').click();
      await new Promise(r=>setTimeout(r,300));
      document.querySelector('#closeChoiceTray').click();
      await new Promise(r=>setTimeout(r,1800)); return true; })()`);
    const prefs1 = await ipc('preferences');
    const tray = await ipcRaw('tray_info');
    assert(prefs1.close_behavior === 'tray', 'close_behavior=' + prefs1.close_behavior);
    return { ps: out.trim(), dlg, closeBehavior: prefs1.close_behavior, tray: tray.ok ? tray.value : tray.error };
  });

  save();
  console.log('FINAL2_D_DONE pass=' + results.filter((r) => r.status === 'pass').length + ' fail=' + results.filter((r) => r.status === 'fail').length);
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
