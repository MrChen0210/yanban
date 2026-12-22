/* FINAL-2 supplement verification A: items 1,2,4,5,6,7(probe),8,9,10,11(mock),12,13.
 * Real GUI window via WebView2 CDP, isolated data dir. Mock channel labelled.
 * Screenshots to disk only. Login/guide overlays closed before screenshots. */
'use strict';
const fs = require('fs'); const http = require('http'); const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final2c-gui';
const WORK = 'D:\\Temp\\opencode\\final2c-gui-work';
const SHOTS = 'D:\\Temp\\opencode\\final2-shots';
const PORT = '9491'; const MOCK_PORT = 9490;
const RESULT = 'D:\\Temp\\opencode\\final2-result-c.json';
const MOCK_LOG = 'D:\\Temp\\opencode\\final2c-mock.jsonl';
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
await attempt('0准备C', 'mock通道+偏好+重载使选择器生效', async () => {
const provider = await ipcRaw('custom_provider_save', { provider: { id: 'mockfinal', name: 'Final2 Mock', protocol: 'openai_chat', endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCKFINAL_KEY', icon: 'cloud', trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: ''}});
assert(provider.ok, provider.error);
const prefs = await ipc('preferences');
prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23'; prefs.permission_mode = 'full_access'; prefs.close_behavior = 'ask';
await ipc('save_preferences', { value: prefs});
await ev(`location.reload(); true`).catch(() => {});
await sleep(4000);
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
await sleep(3000); await closeOverlays();
const ctrl = await ev(`(() => { const b=document.querySelector('#homeControls.ctrl.model');
return b? { text: b.textContent.trim(), visible: b.offsetParent!==null}: null;})()`);
return { ctrl};
});

/* 2 redo: paste+drop GUI send to done */
await attempt('2唤起附件', '拖放+粘贴后GUI发送mock完成且消息含正文', async () => {
await ev(`(() => { if (window.showView) window.showView('home'); return true;})()`);
await sleep(700);
const r = await ev(`(async () => {
const ta = [...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
const dt1 = new DataTransfer(); dt1.items.add(new File(['拖放 DROP2_MARKER'], 'd2.txt', { type: 'text/plain'}));
ta.dispatchEvent(new DragEvent('drop', { bubbles: true, dataTransfer: dt1}));
const dt2 = new DataTransfer(); dt2.items.add(new File(['粘贴 PASTE2_MARKER'], 'p2.txt', { type: 'text/plain'}));
ta.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, clipboardData: dt2}));
await new Promise(r=>setTimeout(r,1800));
const chips = [...document.querySelectorAll('.t20-chip')].map(c=>c.textContent.trim());
ta.focus(); ta.value = '请读附件回复'; ta.dispatchEvent(new Event('input', { bubbles: true}));
await new Promise(r=>setTimeout(r,500));
const btn = [...document.querySelectorAll('.send-btn')].find(b=>b.offsetParent!==null);
if (btn) btn.click();
return { chips, clicked:!!btn};
})()`);
await sleep(7000);
const st = await ipc('session_state');
const joined = (st.messages || []).map((m) => m.text || '').join('\n');
await shot('40-attach-send-done');
return { chips: r.chips, state: st.state, hasDrop: joined.includes('DROP2_MARKER'), hasPaste: joined.includes('PASTE2_MARKER'),
tasks: (st.tasks || []).map((t) => ({ id: t.id, state: t.state}))};
});

/* 1 redo with select_task */
let taskId1 = null;
await attempt('1消息操作', '构造产物对话并切到聊天视图DOM出现', async () => {
const a = await mockSubmit('第一问请保存产物', true);
taskId1 = a.snap.current_task_id;
const b = await mockSubmit('第二问请更新产物', false);
const list = await ipc('artifact_list');
const items = Array.isArray(list)? list: (list.items || []);
const same = items.filter((x) => x.title === '回退补验产物').map((x) => ({ id: x.id, source: x.source, seqs: (x.versions || []).map((v) => v.source_message_seq)}));
await ipcRaw('select_task', { taskId: taskId1});
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm=()=>true; return true;})()`);
await sleep(2000);
const dom = await ev(`(() => ({ userMsgs: [...document.querySelectorAll('#chat.msg-user[data-index]')].map(n=>({i:n.dataset.index,t:n.textContent.slice(0,40)})),
bars: document.querySelectorAll('#chat.msg-actions').length,
chatVisible: (()=>{const c=document.querySelector('#chat');return c?c.offsetParent!==null:null})()}))()`);
await shot('41-chat-msgs');
return { taskId: taskId1, stateA: a.state, stateB: b.state, same, dom};
});
await attempt('1消息操作', '复制真点✓反馈+toast', async () => {
const r = await ev(`(async () => {
const bar = document.querySelector('#chat.msg-actions');
if (!bar) return { err: 'no bar'};
const btn = bar.querySelector('[data-act="copy"]');
btn.click(); await new Promise(r=>setTimeout(r,900));
const toast = document.querySelector('.toast, #toast, [class*="toast"]');
return { btnText: btn.textContent, toast: toast? toast.textContent.trim().slice(0,60): null};
})()`);
await shot('42-msg-copy');
assert(!r.err, JSON.stringify(r));
return r;
});
await attempt('1消息操作', '编辑真点原地+取消', async () => {
const r = await ev(`(async () => {
const bar = document.querySelector('#chat.msg-actions');
const btn = bar && bar.querySelector('[data-act="edit"]');
if (!btn) return { err: 'no edit'};
btn.click(); await new Promise(r=>setTimeout(r,600));
const box = document.querySelector('.t20-edit');
const info = { box:!!box, value: box? box.querySelector('textarea').value.slice(0,50): null};
if (box) box.querySelector('[data-x="cancel"]').click();
await new Promise(r=>setTimeout(r,400));
info.gone =!document.querySelector('.t20-edit');
return info;
})()`);
assert(r.box && r.gone, JSON.stringify(r));
return r;
});
await attempt('1消息操作', '回退第二问→截断+产物同步回退+回填', async () => {
const before = await ipc('artifact_list');
const bItems = Array.isArray(before)? before: (before.items || []);
const r = await ev(`(async () => {
window.confirm = () => true;
const msgs = [...document.querySelectorAll('#chat.msg-user[data-index]')];
const target = msgs[msgs.length - 1];
if (!target) return { err: 'no msg'};
const bar = target.nextElementSibling;
const btn = bar && bar.querySelector('[data-act="rollback"]');
if (!btn) return { err: 'no rollback', idx: target.dataset.index};
btn.click();
return { idx: target.dataset.index, text: target.textContent.slice(0,50)};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(4000);
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload2');
await sleep(3000); await closeOverlays();
const st = await ipc('session_state');
const after = await ipc('artifact_list');
const aItems = Array.isArray(after)? after: (after.items || []);
const taVal = await ev(`(() => { const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null); return ta?ta.value.slice(0,60):null;})()`);
await shot('43-rollback');
return { clicked: r,
beforeArts: bItems.filter((x) => x.title === '回退补验产物').map((x) => ({ seqs: (x.versions || []).map((v) => v.source_message_seq), trashed: x.trashed})),
afterArts: aItems.filter((x) => x.title === '回退补验产物').map((x) => ({ seqs: (x.versions || []).map((v) => v.source_message_seq), trashed: x.trashed, contents: (x.versions || []).map((v) => String(v.content || '').slice(0, 30))})),
messages: (st.messages || []).map((m) => (m.text || '').slice(0, 40)), refill: taVal};
});
await attempt('1消息操作', '编辑真发送重生成(mock)', async () => {
await ipcRaw('select_task', { taskId: taskId1});
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm=()=>true; return true;})()`);
await sleep(1500);
const r = await ev(`(async () => {
const msgs = [...document.querySelectorAll('#chat.msg-user[data-index]')];
const target = msgs[msgs.length - 1];
if (!target) return { err: 'no msg'};
const bar = target.nextElementSibling;
const editBtn = bar && bar.querySelector('[data-act="edit"]');
if (!editBtn) return { err: 'no edit'};
editBtn.click(); await new Promise(r=>setTimeout(r,600));
const box = document.querySelector('.t20-edit');
if (!box) return { err: 'no box'};
const ta = box.querySelector('textarea');
ta.value = '编辑后的问题 EDIT2_MARKER'; ta.dispatchEvent(new Event('input', { bubbles: true}));
box.querySelector('[data-x="send"]').click();
return { sent: true};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(8000);
const st = await ipc('session_state');
const joined = (st.messages || []).map((m) => m.text || '').join('\n');
await shot('44-edit-sent');
return { hasEdited: joined.includes('EDIT2_MARKER'), state: st.state, messages: (st.messages || []).map((m) => (m.text || '').slice(0, 40))};
});

/* 4 expert chip non-general */
await attempt('4chip连接器', '专家chip选开发工程师+几何悬停清除', async () => {
await ev(`(() => { if (window.showView) window.showView('home'); return true;})()`);
await sleep(800);
const sel = await ev(`(async () => {
const plusBtn = document.querySelector('.composer.plus-wrap button,.composer.plus-btn');
if (plusBtn) plusBtn.click();
await new Promise(r=>setTimeout(r,800));
const items = [...document.querySelectorAll('.composer.plus-item')];
const expertItem = items.find(i=>i.textContent.startsWith('专家'));
if (expertItem) { expertItem.dispatchEvent(new MouseEvent('mouseover', { bubbles: true})); expertItem.click();}
await new Promise(r=>setTimeout(r,900));
const sub = [...document.querySelectorAll('.composer.plus-sub-item')].filter(i=>i.offsetParent!==null);
const target = sub.find(i=>i.textContent.includes('开发工程师')) || sub[1];
const picked = target? target.textContent.trim().slice(0,40): null;
if (target) target.click();
await new Promise(r=>setTimeout(r,1300));
const chip = document.querySelector('#t11ExpertChip');
return { picked, chipDisplay: chip? chip.style.display: null, chipText: chip? chip.textContent.trim(): null,
selection: window.__yanbanSelection? JSON.parse(JSON.stringify(window.__yanbanSelection)): null};
})()`);
const geo = await ev(`(() => { const chip=document.querySelector('#t11ExpertChip');
if (!chip || chip.style.display==='none') return { err:'hidden'};
const r=chip.getBoundingClientRect(), cs=getComputedStyle(chip);
return { w:r.width,h:r.height,x:r.x,y:r.y,bg:cs.backgroundColor,radius:cs.borderRadius,
ava:getComputedStyle(chip.querySelector('.ava')).display, xx:getComputedStyle(chip.querySelector('.xx')).display};})()`);
let hover = null;
if (!geo.err) {
await page.mouse(geo.x + geo.w / 2, geo.y + geo.h / 2);
hover = await ev(`(() => { const chip=document.querySelector('#t11ExpertChip');
return { bg:getComputedStyle(chip).backgroundColor, color:getComputedStyle(chip).color,
ava:getComputedStyle(chip.querySelector('.ava')).display, xx:getComputedStyle(chip.querySelector('.xx')).display};})()`);
await shot('45-expert-chip');
await page.mouse(10, 10);
}
const cleared = await ev(`(async () => { const chip=document.querySelector('#t11ExpertChip');
if (chip && chip.style.display!=='none') chip.click();
await new Promise(r=>setTimeout(r,1000));
return { display: chip?chip.style.display:null, selection: window.__yanbanSelection?JSON.parse(JSON.stringify(window.__yanbanSelection)):null};})()`);
return { sel, geo, hover, cleared};
});

  /* 5 model pop */
  await attempt('5模型弹窗', '左轨/Magpie/未接通/Fast/思考等级/+跳设置', async () => {
    await ev(`(() => { if (window.showView) window.showView('home'); return true; })()`);
    await sleep(800);
    const r = await ev(`(async () => {
      const btn = document.querySelector('#homeControls .ctrl.model');
      if (!btn) return { err: 'no model ctrl' };
      btn.click(); await new Promise(r=>setTimeout(r,1300));
      const pop = document.querySelector('#homeControls .mpop');
      const rail = [...document.querySelectorAll('#homeControls .mrail .rail-btn')].map(b=>({ browse:b.dataset.browse, tip:b.dataset.tip, label:b.getAttribute('aria-label'), cls:b.className }));
      const speed = [...document.querySelectorAll('#homeControls .speed-seg button')].map(b=>({ speed:b.dataset.speed, display:getComputedStyle(b).display, segDisplay:getComputedStyle(b.parentElement).display }));
      return { btnText: btn.textContent.trim(), popOpen: pop ? (pop.classList.contains('open') || getComputedStyle(pop).display!=='none') : false,
        popCls: pop ? pop.className : null, rail, speed,
        models: [...document.querySelectorAll('#homeControls .mrow-name')].map(n=>n.textContent).slice(0,8),
        efforts: [...document.querySelectorAll('#homeControls .erow-name')].map(n=>n.textContent) };
    })()`);
    await shot('46-model-pop');
    const perRail = await ev(`(async () => {
      const out = [];
      for (const b of [...document.querySelectorAll('#homeControls .mrail .rail-btn')]) {
        b.click(); await new Promise(r=>setTimeout(r,650));
        const notice = document.querySelector('#homeControls .mnotice');
        out.push({ browse: b.dataset.browse, tip: b.dataset.tip,
          notice: notice ? notice.textContent.trim().slice(0,90) : null,
          models: [...document.querySelectorAll('#homeControls .mrow-name')].map(n=>n.textContent).slice(0,5),
          efforts: [...document.querySelectorAll('#homeControls .erow-name')].map(n=>n.textContent),
          speedSegDisplay: (()=>{const s=document.querySelector('#homeControls .speed-seg');return s?getComputedStyle(s).display:null})() });
      }
      return out;
    })()`);
    await shot('47-model-rail');
    const jump = await ev(`(async () => {
      const railBtns = [...document.querySelectorAll('#homeControls .mrail .rail-btn')];
      const add = railBtns[railBtns.length - 1];
      const info = add ? { browse: add.dataset.browse, tip: add.dataset.tip, label: add.getAttribute('aria-label'), text: add.textContent.trim() } : null;
      if (add) add.click();
      await new Promise(r=>setTimeout(r,1800));
      const overlay = document.querySelector('#settingsOverlay');
      return { addBtn: info, settingsOpen: overlay ? overlay.classList.contains('open') : false,
        bodyHasModelPage: /Magpie|提供方/.test(document.body.textContent) };
    })()`);
    await shot('48-rail-add-jump');
    return { pop: r, perRail, jump };
  });
  await attempt('5模型弹窗', 'Magpie导入去重默认取消(添加提供方弹窗真流程)', async () => {
    const r = await ev(`(async () => {
      const rows = [...document.querySelectorAll('[data-provider-row]')];
      const mag = rows.find(n=>/Magpie/.test(n.textContent));
      if (mag) mag.click();
      await new Promise(r=>setTimeout(r,1500));
      const btns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null).map(b=>b.textContent.trim()).filter(Boolean);
      return { clicked: !!mag, btns: [...new Set(btns)].slice(0, 30),
        provModalOpen: (()=>{const m=document.querySelector('#provOverlay, .prov-overlay, [id*="prov"]');return m?m.className:null})() };
    })()`);
    await shot('49-magpie-row');
    const r2 = await ev(`(async () => {
      // try add/configure buttons related to magpie
      const cands = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null && /添加|配置|连接|导入/.test(b.textContent));
      const labels = cands.map(b=>b.textContent.trim().slice(0,30));
      return { labels: labels.slice(0,15) };
    })()`);
    return { page: r, cands: r2 };
  });

  /* 6 pinyin mark + sort cycle */
  await attempt('6产物', '拼音高亮mark+排序循环到名称', async () => {
    await ipcRaw('artifact_create', { kind: 'doc', title: '地下水氟分析报告', content: '# 地下水氟\nZK01', sourceConversationId: null });
    await ipcRaw('artifact_create', { kind: 'sheet', title: '土壤浸提数据表', content: '样品,氟\nZK01,1.2', sourceConversationId: null });
    const r = await ev(`(async () => {
      const nav = [...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='产物');
      if (nav) nav.click();
      await new Promise(r=>setTimeout(r,1800));
      const search = document.querySelector('#artSearch');
      search.focus(); search.value='dxs'; search.dispatchEvent(new Event('input',{bubbles:true}));
      await new Promise(r=>setTimeout(r,800));
      const marks = [...document.querySelectorAll('#artBody mark')].map(m=>m.textContent);
      const cards = [...document.querySelectorAll('[data-art-card] h3')].map(h=>h.textContent);
      search.value=''; search.dispatchEvent(new Event('input',{bubbles:true}));
      await new Promise(r=>setTimeout(r,600));
      const sorts = [];
      for (let i=0;i<4;i++){
        document.querySelector('#artSortBtn').click();
        await new Promise(r=>setTimeout(r,600));
        sorts.push({ label:(document.querySelector('#artSortLabel')||{}).textContent,
          titles:[...document.querySelectorAll('[data-art-card] h3')].map(h=>h.textContent) });
      }
      return { marks, cards, sorts };
    })()`);
    await shot('50-art-pinyin-mark');
    return r;
  });

  /* 11 superpowers excerpt */
  await attempt('11Superpowers', 'mock系统摘录对照(写代码vs闲聊)', async () => {
    const before = mockLog().length;
    await mockSubmit('帮我写代码实现登录功能并修bug', true);
    await mockSubmit('今天天气不错聊聊天', true);
    const logs = mockLog().slice(before).filter((l) => l.kind === 'chat');
    const seen = new Set(); const uniq = [];
    for (const l of logs) { const k = l.user; if (!seen.has(k)) { seen.add(k); uniq.push(l); } }
    return { chats: uniq.map((l) => ({ user: (l.user || '').slice(0, 30), len: l.system_len, sp: l.system_superpowers,
      excerpt: l.system_excerpt, skillBody: l.system_has_skill_body })) };
  });

  /* 8 plugin after-remove state */
  await attempt('8插件', '移除后技能条目状态+系统不再注入', async () => {
    const manifest = { schema_version: 1, id: 'final2c-plugin', name: '补验C插件', version: '1.0.0', description: 'c', author: 'final2', category: '测试',
      skills: [{ name: '补验C标记技能', description: '标记', instructions: 'PLUGIN2_MARKER_XYZ 标记技能正文。', category: '测试' }] };
    const up = await ipcRaw('plugin_upload', { filename: 'final2c.json', bytes: Array.from(Buffer.from(JSON.stringify(manifest), 'utf8')) });
    const lib1 = await ipc('skill_library');
    const findSkill = (lib) => {
      const text = JSON.stringify(lib);
      const m = text.match(/plugin-final2c-plugin-1/);
      return { present: !!m };
    };
    const before = mockLog().length;
    await ev(`(async () => {
      if (window.showView) window.showView('home');
      await new Promise(r=>setTimeout(r,600));
      const plusBtn = document.querySelector('.composer .plus-wrap button, .composer .plus-btn');
      if (plusBtn) plusBtn.click();
      await new Promise(r=>setTimeout(r,700));
      const items = [...document.querySelectorAll('.composer .plus-item')];
      const skillItem = items.find(i=>i.textContent.startsWith('技能'));
      if (skillItem) { skillItem.dispatchEvent(new MouseEvent('mouseover',{bubbles:true})); skillItem.click(); }
      await new Promise(r=>setTimeout(r,900));
      const sub = [...document.querySelectorAll('.composer .plus-sub-item')].filter(i=>i.offsetParent!==null);
      const target = sub.find(i=>i.textContent.includes('补验C标记技能'));
      if (target) target.click();
      await new Promise(r=>setTimeout(r,800));
      return { found: !!target };
    })()`);
    await mockSubmit('PLUGIN2 用标记技能', true);
    const markerBefore = mockLog().slice(before).some((l) => l.system_plugin_marker);
    const rem = await ipcRaw('plugin_remove', { pluginId: 'final2c-plugin' });
    const lib2 = await ipc('skill_library');
    const entryAfter = (() => {
      const walk = (o, path) => {
        if (!o || typeof o !== 'object') return null;
        if (o.id === 'plugin-final2c-plugin-1') return { path, keys: Object.keys(o), installed: o.installed, enabled: o.enabled, builtin: o.builtin };
        for (const [k, v] of Object.entries(o)) { const r = walk(v, path + '.' + k); if (r) return r; }
        return null;
      };
      return walk(lib2, 'lib');
    })();
    const before2 = mockLog().length;
    await mockSubmit('PLUGIN2 再用标记技能', true);
    const markerAfter = mockLog().slice(before2).some((l) => l.system_plugin_marker);
    return { up: up.ok, upErr: up.error || null, libBefore: findSkill(lib1), markerBefore,
      rem: rem.ok, entryAfter, markerAfter,
      selection: await ev(`window.__yanbanSelection ? JSON.parse(JSON.stringify(window.__yanbanSelection)) : null`) };
  });

  /* 7 scan-connect */
  await attempt('7助理扫码', '扫码弹窗二维码+30秒刷新旧码作废+倒计时+取消不改变生效', async () => {
    const status0 = await ipc('pairing_status');
    await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1200));
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='助理');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1500)); return true; })()`);
    const open = await ev(`(async () => {
      const gen=document.querySelector('#asstGenBtn');
      if(!gen)return {err:'no gen btn'};
      gen.click(); await new Promise(r=>setTimeout(r,2000));
      const img=document.querySelector('#asstQrImg');
      const meta=document.querySelector('#asstCodeMeta');
      return { genText:gen.textContent.trim(), qrSrcHead:img?String(img.src).slice(0,40):null, qrLen:img?String(img.src).length:0,
        meta:meta?meta.textContent.trim():null, countdown:meta?meta.dataset.countdown:null,
        copyBtn:!!document.querySelector('#asstCopyBtn'), cancelBtn:!!document.querySelector('#asstCancelBtn') };
    })()`);
    await shot('51-asst-qr');
    const inv1 = await ipc('pairing_status');
    // capture current link via copy? read from state through pairing_begin would replace; instead wait refresh and compare pending invite_id
    await sleep(32000);
    const after = await ev(`(() => { const img=document.querySelector('#asstQrImg'); const meta=document.querySelector('#asstCodeMeta');
      return { qrLen: img?String(img.src).length:0, meta: meta?meta.textContent.trim():null, countdown: meta?meta.dataset.countdown:null }; })()`);
    const inv2 = await ipc('pairing_status');
    await shot('52-asst-qr-refreshed');
    const cancel = await ev(`(async () => {
      const btn=document.querySelector('#asstCancelBtn');
      if(btn)btn.click();
      await new Promise(r=>setTimeout(r,1500));
      const box=document.querySelector('#asstCodeBox');
      return { clicked:!!btn, boxShown: box?box.classList.contains('show'):null,
        status:(document.querySelector('#asstPageStatus')||{}).textContent };
    })()`);
    const status1 = await ipc('pairing_status');
    return { boundBefore: status0.bound || null, open,
      inviteId1: inv1.pending && inv1.pending.invite_id, inviteId2: inv2.pending && inv2.pending.invite_id,
      refreshed: !!(inv1.pending && inv2.pending && inv1.pending.invite_id !== inv2.pending.invite_id),
      after, cancel, pendingAfterCancel: status1.pending || null, boundAfter: status1.bound || null };
  });

  /* assistant pair via MCP stdio child, approval allow/reject */
  async function assistantPair(code, name) {
    const exe = path.join(ROOT, 'target', 'debug', 'yanban-assistant.exe');
    const child = spawn(exe, [], { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true,
      env: { ...process.env, YANBAN_MCP_PROFILE: 'muse' } });
    let buf = ''; const lines = [];
    child.stdout.on('data', (d) => { buf += d.toString(); let i; while ((i = buf.indexOf('\n')) >= 0) { lines.push(buf.slice(0, i)); buf = buf.slice(i + 1); } });
    let errBuf = ''; child.stderr.on('data', (d) => { errBuf += d.toString(); });
    const send = (obj) => child.stdin.write(JSON.stringify(obj) + '\n');
    send({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2024-11-05', capabilities: {}, clientInfo: { name: 'final2', version: '1' } } });
    await sleep(1500);
    send({ jsonrpc: '2.0', method: 'notifications/initialized' });
    send({ jsonrpc: '2.0', id: 2, method: 'tools/list', params: {} });
    await sleep(1500);
    send({ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'pair', arguments: { code, assistant: name, confirm: true, address: '127.0.0.1:3472' } } });
    return { child, lines, getErr: () => errBuf.slice(0, 400) };
  }
  await attempt('7助理扫码', '助理发起连接→拒绝不改变生效', async () => {
    const inv = await ipc('pairing_begin', { relay: null });
    const pair = await assistantPair(inv.code, '补验助理甲');
    await sleep(5000);
    const st = await ipc('pairing_status');
    const dom = await ev(`(async () => {
      await new Promise(r=>setTimeout(r,2500));
      const box=document.querySelector('#asstApprovalBox');
      return { approvalShown: box?!box.hidden:null, text:(document.querySelector('#asstApprovalText')||{}).textContent };
    })()`);
    await shot('53-asst-approval');
    const rej = await ev(`(async () => { const b=document.querySelector('#asstRejectBtn'); if(b)b.click();
      await new Promise(r=>setTimeout(r,1800)); return { clicked:!!b }; })()`);
    await sleep(3000);
    const st2 = await ipc('pairing_status');
    try { pair.child.kill(); } catch (_) {}
    return { approval: st.approval || null, dom, rej, boundAfter: st2.bound || null, pendingAfter: st2.pending || null,
      mcpLines: pair.lines.map((l) => l.slice(0, 300)), mcpErr: pair.getErr() };
  });
  await attempt('7助理扫码', '助理发起连接→允许后生效', async () => {
    const inv = await ipc('pairing_begin', { relay: null });
    const pair = await assistantPair(inv.code, '补验助理甲');
    await sleep(5000);
    const st = await ipc('pairing_status');
    const allow = await ev(`(async () => {
      await new Promise(r=>setTimeout(r,2500));
      const b=document.querySelector('#asstAllowBtn'); if(b)b.click();
      await new Promise(r=>setTimeout(r,2500)); return { clicked:!!b }; })()`);
    await sleep(3000);
    const st2 = await ipc('pairing_status');
    const list = await ipcRaw('assistant_list');
    await shot('54-asst-allowed');
    try { pair.child.kill(); } catch (_) {}
    return { approval: st.approval || null, allow, bound: st2.bound || null, active: st2.active_assistant || null,
      assistants: list.ok ? (list.value.assistants || []).map((a) => ({ id: a.id, connected: a.connected, active: a.active })) : list.error,
      mcpLines: pair.lines.map((l) => l.slice(0, 300)), mcpErr: pair.getErr() };
  });

  /* 9 abnormal switches + browser page */
  await attempt('9设置开关', '浏览器页开关+模型启用开关+智能体操控开关复核', async () => {
    await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1200)); return true; })()`);
    const browserPage = await ev(`(async () => {
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && /浏览器/.test(b.textContent.trim()) && b.textContent.trim().length<=8);
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1500));
      const overlay=document.querySelector('#settingsOverlay')||document;
      const els=[...overlay.querySelectorAll('input[type="checkbox"], [role="switch"], .wb-switch')].filter(e=>e.offsetParent!==null);
      return { nav: btn?btn.textContent.trim():null, switches: els.map(e=>{const row=e.closest('.wb-row,li,div');
        return { label:(e.getAttribute('aria-label')||(row?row.textContent.trim().slice(0,50):'')), checked:e.type==='checkbox'?e.checked:(e.getAttribute('aria-checked')==='true'||e.classList.contains('on')) }; }) };
    })()`);
    const modelSwitch = await ev(`(async () => {
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='模型');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1800));
      const overlay=document.querySelector('#settingsOverlay')||document;
      const els=[...overlay.querySelectorAll('[role="switch"], .wb-switch, .prov-switch')].filter(e=>e.offsetParent!==null);
      const target=els.find(e=>/Magpie/.test(e.getAttribute('aria-label')||''));
      if(!target)return {err:'no magpie switch', labels:els.map(e=>e.getAttribute('aria-label'))};
      const before=target.getAttribute('aria-checked')==='true'||target.classList.contains('on');
      target.click(); await new Promise(r=>setTimeout(r,1500));
      const els2=[...overlay.querySelectorAll('[role="switch"], .wb-switch, .prov-switch')].filter(e=>e.offsetParent!==null);
      const t2=els2.find(e=>/Magpie/.test(e.getAttribute('aria-label')||''));
      const after=t2?(t2.getAttribute('aria-checked')==='true'||t2.classList.contains('on')):null;
      if(t2)t2.click(); await new Promise(r=>setTimeout(r,1200));
      return { label:target.getAttribute('aria-label'), before, after };
    })()`);
    const agentSwitch = await ev(`(async () => {
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='智能体');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1800));
      const overlay=document.querySelector('#settingsOverlay')||document;
      const els=[...overlay.querySelectorAll('[role="switch"], .wb-switch')].filter(e=>e.offsetParent!==null);
      const info=els.map(e=>{const row=e.closest('.wb-row,li,div');return {label:(e.getAttribute('aria-label')||(row?row.textContent.trim().slice(0,60):'')),checked:e.getAttribute('aria-checked')==='true'||e.classList.contains('on'),disabled:!!e.disabled};});
      const target=els.find(e=>/操控/.test(e.getAttribute('aria-label')||''));
      let flip=null;
      if(target){const b=target.getAttribute('aria-checked')==='true'||target.classList.contains('on');target.click();await new Promise(r=>setTimeout(r,1500));
        flip={before:b,after:target.getAttribute('aria-checked')==='true'||target.classList.contains('on')};}
      return { info, flip, toast:(document.querySelector('.toast,[class*="toast"]')||{}).textContent };
    })()`);
    await shot('55-settings-recheck');
    return { browserPage, modelSwitch, agentSwitch };
  });

  /* 10 dark via settings appearance */
  await attempt('10深色', '外观页真点深色+逐页漏白采样', async () => {
    const set = await ev(`(async () => {
      const btn=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='外观');
      if(btn)btn.click(); await new Promise(r=>setTimeout(r,1500));
      const dark=document.querySelector('[data-theme-val="dark"]');
      const labels=[...document.querySelectorAll('[data-theme-val]')].map(e=>e.dataset.themeVal+':'+e.textContent.trim().slice(0,20));
      if(dark)dark.click();
      await new Promise(r=>setTimeout(r,1500));
      return { labels, clicked:!!dark, theme:document.documentElement.getAttribute('data-theme'),
        bodyBg:getComputedStyle(document.body).backgroundColor };
    })()`);
    const scanExpr = `(() => {
      const out=[];
      for(const e of document.querySelectorAll('body *')){
        const r=e.getBoundingClientRect();
        if(r.width<60||r.height<24||r.bottom<0||r.top>innerHeight)continue;
        const cs=getComputedStyle(e);
        if(cs.display==='none'||cs.visibility==='hidden')continue;
        const m=cs.backgroundColor.match(/rgba?\\((\\d+),\\s*(\\d+),\\s*(\\d+)(?:,\\s*([\\d.]+))?\\)/);
        if(!m)continue;
        const rr=+m[1],gg=+m[2],bb=+m[3],aa=m[4]===undefined?1:+m[4];
        if(aa>0.9&&rr>242&&gg>242&&bb>242)out.push({cls:String(e.className&&e.className.baseVal!==undefined?'':e.className).slice(0,45),id:e.id||null,bg:cs.backgroundColor,w:Math.round(r.width),h:Math.round(r.height),text:(e.textContent||'').trim().slice(0,25)});
      }
      return {theme:document.documentElement.getAttribute('data-theme'),bodyBg:getComputedStyle(document.body).backgroundColor,whiteCount:out.length,offenders:out.slice(0,12)};
    })()`;
    const pages = {};
    pages.settings = await ev(scanExpr); await shot('56-dark-settings');
    await ev(`(async () => { document.querySelectorAll('.open').forEach(n=>{if(/settings/i.test(n.id||''))n.classList.remove('open')});
      if(window.showView)window.showView('home'); await new Promise(r=>setTimeout(r,1000)); return true; })()`);
    pages.home = await ev(scanExpr); await shot('57-dark-home');
    await ev(`(async () => { const nav=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='产物'); if(nav)nav.click(); await new Promise(r=>setTimeout(r,1600)); return true; })()`);
    pages.artifacts = await ev(scanExpr); await shot('58-dark-artifacts');
    await ev(`(async () => { const nav=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null&&b.textContent.trim()==='插件'); if(nav)nav.click(); await new Promise(r=>setTimeout(r,1600)); return true; })()`);
    pages.plugins = await ev(scanExpr); await shot('59-dark-plugins');
    await ev(`(async () => { if(window.showView)window.showView('home'); await new Promise(r=>setTimeout(r,800));
      const b=document.querySelector('#homeControls .ctrl.model'); if(b)b.click(); await new Promise(r=>setTimeout(r,1200)); return true; })()`);
    pages.modelPop = await ev(scanExpr); await shot('60-dark-modelpop');
    await ipcRaw('set_appearance', { appearance: 'light' });
    await ev(`(() => { document.documentElement.dataset.theme='light'; return true; })()`);
    return { set, pages };
  });

  /* 3 real pause + 11 real coding */
  let ch = null, model = null, effort = null;
  await attempt('3暂停', '真实Magpie通道选定', async () => {
    const reg = await ipc('model_registry');
    const out = [];
    for (const c of reg.channels || []) for (const m of c.models || []) if ((m.efforts || []).length) out.push({ ch: c.id, model: m.id, efforts: m.efforts.map((e) => e.value || e), def: m.default_effort });
    const pick = out.find((x) => x.ch === 'magpie') || out[0];
    assert(pick, 'no real channel');
    ch = pick.ch; model = pick.model; effort = pick.def || pick.efforts[0];
    const prefs = await ipc('preferences');
    prefs.default_channel = ch; prefs.default_model = model; prefs.default_effort = effort; prefs.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs });
    await ev(`location.reload(); true`).catch(() => {});
    await sleep(4000);
    await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload3');
    await sleep(3500); await closeOverlays();
    return pick;
  });
  await attempt('3暂停', '真实长回复点暂停→保留+已停止→再发送恢复', async () => {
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
      const info={ctrl:ctrl?ctrl.textContent.trim():null,disabled:btn?btn.disabled:null};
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
    await sleep(5000);
    const mid = await ipc('session_state');
    await shot('61-generating');
    await ev(`(() => { const b=[...document.querySelectorAll('.send-btn')].find(x=>x.offsetParent!==null&&x.dataset.t20Pause); if(b)b.click(); return !!b; })()`);
    await sleep(4500);
    const after = await ipc('session_state');
    const dom = await ev(`(() => ({ stopped:/已停止/.test(document.body.textContent),
      pauseGone:![...document.querySelectorAll('.send-btn')].some(b=>b.dataset.t20Pause),
      chatTail:(document.querySelector('#chat')||{textContent:''}).textContent.slice(-260) }))()`);
    await shot('62-paused');
    const snap = await ipc('submit_task', { message: '只回复两个字：恢复', channelId: ch, model, expertId: 'general', startNew: false });
    const start = Date.now(); let task = null;
    while (Date.now() - start < 180000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === snap.current_task_id);
      if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    await shot('63-resumed');
    return { sent, pauseSeen, mid: { state: mid.state, genLen: mid.generation ? String(mid.generation.text || '').length : null },
      after: { state: after.state, messages: (after.messages || []).map((m) => ({ role: m.role, len: (m.text || '').length, tail: (m.text || '').slice(-120) })) },
      dom, resumeState: task && task.state };
  });
  await attempt('11Superpowers', '真实通道写代码完成+标注', async () => {
    const snap = await ipc('submit_task', { message: '帮我修一个bug：写一个JS函数实现登录校验，只给代码和简短说明。', channelId: ch, model, expertId: 'general', startNew: true });
    const start = Date.now(); let task = null;
    while (Date.now() - start < 240000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === snap.current_task_id);
      if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    const st = await ipc('session_state');
    await shot('64-real-coding');
    return { state: task && task.state, lastMsg: (st.messages || []).slice(-1).map((m) => (m.text || '').slice(0, 300)) };
  });

  /* 12 browser form + orch kill */
  await attempt('12浏览器编排', '浏览器本地表单填表点击读回截图', async () => {
    const form = http.createServer((req, res) => {
      if (req.url.startsWith('/done')) { res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
        res.end('<html><body><h1 id="result">FORM_DONE_MARKER ' + decodeURIComponent(req.url) + '</h1></body></html>'); }
      else { res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
        res.end('<html><body><h1>补验表单</h1><form action="/done" method="get"><input id="name" name="name"><input id="note" name="note"><button id="submitBtn" type="submit">提交表单</button></form></body></html>'); }
    });
    await new Promise((r) => form.listen(9492, '127.0.0.1', r));
    try {
      const open = await ipcRaw('browser_open', { url: 'http://127.0.0.1:9492/' });
      await sleep(3500);
      const snap1 = await ipcRaw('browser_snapshot');
      const type1 = await ipcRaw('browser_type', { selector: '#name', text: '补验用户' });
      const type2 = await ipcRaw('browser_type', { selector: '#note', text: 'BROWSER_FILL_MARKER' });
      await sleep(700);
      const click = await ipcRaw('browser_click', { selector: '#submitBtn' });
      await sleep(3000);
      const read = await ipcRaw('browser_read');
      const shotRes = await ipcRaw('browser_screenshot');
      let shotInfo = null;
      if (shotRes.ok) {
        const s = typeof shotRes.value === 'string' ? shotRes.value : JSON.stringify(shotRes.value);
        shotInfo = { len: s.length, head: s.slice(0, 60) };
        const m = s.match(/data:image\/png;base64,([A-Za-z0-9+/=]+)/);
        if (m) fs.writeFileSync(path.join(SHOTS, '65-browser-form.png'), Buffer.from(m[1], 'base64'));
      }
      await shot('66-browser-panel');
      return { open: open.ok, openErr: open.error || null,
        snapshot: snap1.ok ? JSON.stringify(snap1.value).slice(0, 350) : snap1.error,
        type1: type1.ok, type1Err: type1.error || null, type2: type2.ok, type2Err: type2.error || null,
        click: click.ok, clickErr: click.error || null,
        read: read.ok ? JSON.stringify(read.value).slice(0, 500) : read.error,
        screenshot: shotRes.ok ? shotInfo : shotRes.error };
    } finally { form.close(); }
  });
  await attempt('12浏览器编排', '编排运行中杀子任务→报错→重试', async () => {
    const create = await ipcRaw('orchestration_run_create', { goal: '写一篇很长的地下水氟研究报告并保存为文件，内容要非常详细', projectDir: WORK });
    assert(create.ok, create.error);
    const runId = create.value.id;
    let tasks = [], killed = null, killState = null;
    const t0 = Date.now();
    while (Date.now() - t0 < 120000) {
      const get = await ipcRaw('orchestration_run_get', { runId });
      tasks = get.ok ? (get.value.tasks || []) : [];
      const running = tasks.find((t) => ['running', 'queued'].includes(t.state || t.status));
      if (running) {
        killState = running.state || running.status;
        killed = await ipcRaw('orchestration_task_kill', { runId, taskId: running.id });
        break;
      }
      if (tasks.length && tasks.every((t) => ['done', 'failed', 'cancelled', 'killed'].includes(t.state || t.status))) break;
      await sleep(700);
    }
    await sleep(3000);
    const afterKill = await ipcRaw('orchestration_run_get', { runId });
    const akTasks = afterKill.ok ? (afterKill.value.tasks || []) : [];
    let retry = null;
    const target = akTasks[0];
    if (target) { retry = await ipcRaw('orchestration_task_retry', { runId, taskId: target.id }); await sleep(4000); }
    const afterRetry = await ipcRaw('orchestration_run_get', { runId });
    return { runId, killState, killed: killed ? { ok: killed.ok, err: killed.error || null } : null,
      tasksAfterKill: akTasks.map((t) => ({ id: t.id, state: t.state || t.status, error: String(t.error || '').slice(0, 160) })),
      retry: retry ? { ok: retry.ok, err: retry.error || null } : null,
      runStateAfterRetry: afterRetry.ok ? afterRetry.value.state : afterRetry.error,
      tasksAfterRetry: afterRetry.ok ? (afterRetry.value.tasks || []).map((t) => ({ id: t.id, state: t.state || t.status })) : null };
  });

  /* 13 tray */
  await attempt('13托盘', '关闭窗口触发弹窗+勾选记住+最小化到托盘', async () => {
    const prefs0 = await ipc('preferences');
    prefs0.close_behavior = 'ask';
    await ipc('save_preferences', { value: prefs0 });
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>n.classList.remove('open')); return true; })()`);
    const ps = "$ps = Get-Process yanban-desktop -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 }; " +
      "$ps | ForEach-Object { \"$($_.Id) [$($_.MainWindowTitle)]\" }; " +
      "$p = $ps | Where-Object { $_.MainWindowTitle -match '研伴' } | Select-Object -First 1; " +
      "if (-not $p) { $p = $ps | Select-Object -First 1 }; " +
      "if ($p) { $p.CloseMainWindow() }";
    const out = execSync('powershell -NoProfile -Command "' + ps.replace(/"/g, '\\"') + '"', { encoding: 'utf8' });
    await sleep(2500);
    const dlg = await ev(`(() => { const o=document.querySelector('#closeChoiceOverlay');
      return { exists:!!o, shown:o?o.classList.contains('show'):false, text:o?o.textContent.trim().slice(0,100):null }; })()`);
    await shot('67-close-dialog');
    assert(dlg.shown, 'dialog not shown ' + JSON.stringify(dlg) + ' ps=' + out);
    await ev(`(async () => { document.querySelector('#closeChoiceRemember').click();
      await new Promise(r=>setTimeout(r,300));
      document.querySelector('#closeChoiceTray').click();
      await new Promise(r=>setTimeout(r,1500)); return true; })()`);
    const prefs1 = await ipc('preferences');
    const tray = await ipcRaw('tray_info');
    return { ps: out.trim(), dlg, closeBehavior: prefs1.close_behavior, tray: tray.ok ? tray.value : tray.error };
  });

  save();
  console.log('FINAL2_C_DONE pass=' + results.filter((r) => r.status === 'pass').length + ' fail=' + results.filter((r) => r.status === 'fail').length);
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
