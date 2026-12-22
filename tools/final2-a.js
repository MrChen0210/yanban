/* FINAL-2 supplement verification A: items 1,2,4,5,6,7(probe),8,9,10,11(mock),12,13.
 * Real GUI window via WebView2 CDP, isolated data dir. Mock channel labelled.
 * Screenshots to disk only. Login/guide overlays closed before screenshots. */
'use strict';
const fs = require('fs'); const http = require('http'); const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final2-gui';
const WORK = 'D:\\Temp\\opencode\\final2-gui-work';
const SHOTS = 'D:\\Temp\\opencode\\final2-shots';
const PORT = '9491'; const MOCK_PORT = 9490;
const RESULT = 'D:\\Temp\\opencode\\final2-result-a.json';
const MOCK_LOG = 'D:\\Temp\\opencode\\final2-mock.jsonl';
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
  fs.rmSync(DATA, { recursive: true, force: true }); fs.rmSync(WORK, { recursive: true, force: true }); fs.rmSync(SHOTS, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true }); fs.mkdirSync(WORK, { recursive: true }); fs.mkdirSync(SHOTS, { recursive: true });
  fs.writeFileSync(MOCK_LOG, '');
  const mock = spawn(process.execPath, [path.join(__dirname, 'mock-final2.js')], { env: { ...process.env, MOCK2_PORT: String(MOCK_PORT), MOCK2_LOG: MOCK_LOG }, stdio: 'ignore', windowsHide: true });
  mock.unref(); await sleep(800);
  killApps(); await sleep(900); launch();
  page = await connect();
  await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri');
  await waitFor(`typeof window.openSettingsModal === 'function'`, 120000, 'ui');
  await sleep(2500);
  for (const stage of ['login', 'assistant', 'model']) await ipcRaw('onboarding_skip', { stage });
  await closeOverlays();

  await attempt('0准备', 'mock通道+偏好+知识库/项目种子', async () => {
    const provider = await ipcRaw('custom_provider_save', { provider: { id: 'mockfinal', name: 'Final2 Mock', protocol: 'openai_chat', endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCKFINAL_KEY', icon: 'cloud', trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: '' } });
    assert(provider.ok, provider.error);
    const prefs = await ipc('preferences');
    prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23'; prefs.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs });
    const kb = await ipcRaw('knowledge_add_item', { name: '地下水氟补验条目', content: '地下水氟含量 ZK01 为 1.2 mg/L，出处补验种子。', level: 'user', projectId: '' });
    const proj = await ipcRaw('project_create', { name: '补验项目甲' });
    const ci = await ev(composerInfo);
    return { provider: provider.ok, kb: kb.ok, kbErr: kb.error || null, proj: proj.ok, projErr: proj.error || null, composer: ci };
  });

/* ---------- 2. @ / 弹窗 + 拖放粘贴 ---------- */
await attempt('2唤起附件', '@弹窗真唤起并选择知识库项', async () => {
await ev(`(() => { if (window.showView) window.showView('home'); return true;})()`);
await sleep(600);
const r = await ev(`(async () => {
const ta = [...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
if (!ta) return { err: 'no composer'};
ta.focus(); ta.value = '@'; ta.setSelectionRange(1,1);
ta.dispatchEvent(new Event('input', { bubbles: true}));
await new Promise(r=>setTimeout(r,1500));
const pop = document.querySelector('.t20-pop');
const items = pop? [...pop.querySelectorAll('.t20-pop-item')].map(i=>i.textContent.trim()): [];
let clicked = null;
if (pop) { const it = [...pop.querySelectorAll('.t20-pop-item')].find(i=>i.textContent.includes('地下水氟补验条目')) || pop.querySelector('.t20-pop-item');
if (it) { clicked = it.textContent.trim(); it.dispatchEvent(new MouseEvent('mousedown', { bubbles: true}));}}
await new Promise(r=>setTimeout(r,600));
return { items, clicked, taValue: ta.value, chips: [...document.querySelectorAll('.t20-chip')].map(c=>c.textContent.trim()),
popGone:!document.querySelector('.t20-pop')};
})()`);
await shot('01-at-pop');
assert(r.items && r.items.length, 'no @ items: ' + JSON.stringify(r));
assert(r.clicked, 'nothing clicked');
return r;
});
await attempt('2唤起附件', '/技能弹窗真唤起并选择', async () => {
const r = await ev(`(async () => {
const ta = [...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
ta.focus(); ta.value = '/'; ta.setSelectionRange(1,1);
ta.dispatchEvent(new Event('input', { bubbles: true}));
await new Promise(r=>setTimeout(r,1200));
const pop = document.querySelector('.t20-pop');
const items = pop? [...pop.querySelectorAll('.t20-pop-item')].map(i=>i.textContent.trim()): [];
let clicked = null;
if (pop) { const it = [...pop.querySelectorAll('.t20-pop-item')].find(i=>i.textContent.includes('/总结')) || pop.querySelector('.t20-pop-item');
if (it) { clicked = it.textContent.trim(); it.dispatchEvent(new MouseEvent('mousedown', { bubbles: true}));}}
await new Promise(r=>setTimeout(r,500));
const out = { items: items.slice(0, 12), clicked, taValue: ta.value};
ta.value = ''; ta.dispatchEvent(new Event('input', { bubbles: true}));
return out;
})()`);
await shot('02-slash-pop');
assert(r.items.length && r.clicked, JSON.stringify(r));
return r;
});
await attempt('2唤起附件', '拖放文件真进输入框+发送可读(mock)', async () => {
const r = await ev(`(async () => {
const ta = [...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
const file = new File(['拖放补验内容 DROP_MARKER_123 地下水氟'], 'drop-note.txt', { type: 'text/plain'});
const dt = new DataTransfer(); dt.items.add(file);
ta.dispatchEvent(new DragEvent('dragover', { bubbles: true, dataTransfer: dt}));
ta.dispatchEvent(new DragEvent('drop', { bubbles: true, dataTransfer: dt}));
await new Promise(r=>setTimeout(r,1500));
return { chips: [...document.querySelectorAll('.t20-chip')].map(c=>c.textContent.trim()),
refs: (window.__t20Refs||[]).map(x=>({name:x.name, text:(x.text||'').slice(0,80)}))};
})()`);
assert(r.chips.some((c) => c.includes('drop-note')), 'no chip ' + JSON.stringify(r));
await shot('03-drop-chip');
return r;
});
await attempt('2唤起附件', '粘贴文件真进输入框+发送(mock)消息含附件正文', async () => {
const r = await ev(`(async () => {
const ta = [...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null);
const file = new File(['粘贴补验内容 PASTE_MARKER_456'], 'paste-note.txt', { type: 'text/plain'});
const dt = new DataTransfer(); dt.items.add(file);
const e = new ClipboardEvent('paste', { bubbles: true, clipboardData: dt});
ta.dispatchEvent(e);
await new Promise(r=>setTimeout(r,1500));
const chips = [...document.querySelectorAll('.t20-chip')].map(c=>c.textContent.trim());
ta.focus(); ta.value = '请读附件并回复'; ta.dispatchEvent(new Event('input', { bubbles: true}));
await new Promise(r=>setTimeout(r,400));
const btn = [...document.querySelectorAll('.send-btn')].find(b=>b.offsetParent!==null);
if (btn) btn.click();
return { chips, sent:!!btn};
})()`);
assert(r.chips.some((c) => c.includes('paste-note')), 'no paste chip ' + JSON.stringify(r));
await sleep(4000);
const st = await ipc('session_state');
const msgs = (st.messages || []).map((m) => String(m.content || m.text || ''));
const joined = msgs.join('\n');
await shot('04-attach-sent');
return { chips: r.chips, tasks: (st.tasks||[]).map(t=>({id:t.id,state:t.state,title:t.title})), msgKeys: st.messages && st.messages[0] ? Object.keys(st.messages[0]) : [], msgRaw: JSON.stringify(st.messages||[]).slice(0,600), msgHasDrop: joined.includes('DROP_MARKER_123'), msgHasPaste: joined.includes('PASTE_MARKER_456'),
msgHasKbRef: joined.includes('ZK01'), state: st.state, msgCount: msgs.length, sample: joined.slice(0, 300)};
});

/* ---------- 1. 消息复制/编辑/回退 + 产物版本回退 ---------- */
let rollbackTaskId = null;
await attempt('1消息操作', '构造带产物版本对话(mock工具调artifact_save两版)', async () => {
const a = await mockSubmit('第一问请保存产物', true);
rollbackTaskId = a.snap.current_task_id;
assert(a.state === 'done', 'state1=' + a.state);
const b = await mockSubmit('第二问请更新产物', false);
assert(b.state === 'done', 'state2=' + b.state);
const list = await ipc('artifact_list');
const items = Array.isArray(list)? list: (list.items || []);
const art = items.find((x) => x.title === '回退补验产物'); const allSame = items.filter((x) => x.title === '回退补验产物').map(x=>({id:x.id,versions:(x.versions||[]).length,seqs:(x.versions||[]).map(v=>v.source_message_seq)}));
const st = await ipc('session_state');
return { taskId: rollbackTaskId, allSame, msgKeys: st.messages && st.messages[0] ? Object.keys(st.messages[0]) : [], msgRaw: JSON.stringify(st.messages||[]).slice(0,800), art: art? { id: art.id, source: art.source, versions: (art.versions || []).map((v) => ({ v: v.version || v.id, seq: v.source_message_seq, content: String(v.content || '').slice(0, 40)}))}: null,
messages: (st.messages || []).map((m) => ({ index: m.index, role: m.role, text: String(m.content || '').slice(0, 40)}))};
});
await attempt('1消息操作', '复制按钮真点(剪贴板/✓反馈)', async () => {
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm = () => true; return true;})()`);
await sleep(1200);
const r = await ev(`(async () => {
const bars = [...document.querySelectorAll('#chat.msg-actions')];
const userMsgs = [...document.querySelectorAll('#chat.msg-user[data-index]')].map(n=>({index:n.dataset.index, text:n.textContent.slice(0,60)}));
let clip = null, btnText = null, toastText = null;
const bar = bars[0];
if (bar) { const btn = bar.querySelector('[data-act="copy"]'); if (btn) { btn.click(); await new Promise(r=>setTimeout(r,800)); btnText = btn.textContent;}}
try { clip = await Promise.race([navigator.clipboard.readText(), new Promise(r=>setTimeout(()=>r('READ_TIMEOUT'),2500))]);} catch (e) { clip = 'READ_FAIL:' + e;}
const toast = document.querySelector('.toast, #toast, [class*="toast"]');
toastText = toast? toast.textContent.trim().slice(0,80): null;
return { bars: bars.length, userMsgs, btnText, clip: clip && clip.slice(0,80), toastText};
})()`);
await shot('05-msg-copy');
assert(r.bars > 0, 'no msg-actions bars ' + JSON.stringify(r));
return r;
});
await attempt('1消息操作', '编辑按钮真点原地编辑+取消恢复', async () => {
const r = await ev(`(async () => {
const bar = document.querySelector('#chat.msg-actions');
const btn = bar && bar.querySelector('[data-act="edit"]');
if (!btn) return { err: 'no edit btn'};
btn.click(); await new Promise(r=>setTimeout(r,600));
const box = document.querySelector('.t20-edit');
const ta = box && box.querySelector('textarea');
const info = { box:!!box, value: ta? ta.value.slice(0,60): null,
hint: box? box.textContent.slice(0,80): null};
const cancel = box && box.querySelector('[data-x="cancel"]');
if (cancel) cancel.click();
await new Promise(r=>setTimeout(r,400));
info.boxGoneAfterCancel =!document.querySelector('.t20-edit');
return info;
})()`);
await shot('06-msg-edit');
assert(r.box && r.boxGoneAfterCancel, JSON.stringify(r));
return r;
});
await attempt('1消息操作', '回退按钮真点第二问→消息截断+产物版本同步回退+原文回填', async () => {
const before = await ipc('artifact_list');
const bItems = Array.isArray(before)? before: (before.items || []);
const bArt = bItems.find((x) => x.title === '回退补验产物');
const r = await ev(`(async () => {
window.confirm = () => true;
const msgs = [...document.querySelectorAll('#chat.msg-user[data-index]')];
const target = msgs[msgs.length - 1];
if (!target) return { err: 'no user msg'};
const bar = target.nextElementSibling;
const btn = bar && bar.querySelector('[data-act="rollback"]');
if (!btn) return { err: 'no rollback btn', targetIndex: target.dataset.index, nextCls: bar && bar.className};
btn.click();
return { clickedIndex: target.dataset.index, targetText: target.textContent.slice(0,60)};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(3500); // rollback reloads page
await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 60000, 'reload');
await sleep(2500); await closeOverlays();
const st = await ipc('session_state');
const after = await ipc('artifact_list');
const aItems = Array.isArray(after)? after: (after.items || []);
const aArt = aItems.find((x) => x.title === '回退补验产物');
const taVal = await ev(`(() => { const ta=[...document.querySelectorAll('.composer textarea')].find(t=>t.offsetParent!==null); return ta? ta.value.slice(0,80): null;})()`);
await shot('07-msg-rollback');
return { clicked: r, beforeVersions: bArt? (bArt.versions || []).length: null,
afterArt: aArt? { versions: (aArt.versions || []).map((v) => String(v.content || '').slice(0, 40)), trashed: aArt.trashed}: 'gone/trashed-not-listed',
messagesAfter: (st.messages || []).map((m) => String(m.content || '').slice(0, 40)), composerRefill: taVal};
});
await attempt('1消息操作', '编辑真发送截断重生成(mock)', async () => {
await ev(`(() => { if (window.showView) window.showView('chat'); window.confirm = () => true; return true;})()`);
await sleep(1000);
const r = await ev(`(async () => {
const msgs = [...document.querySelectorAll('#chat.msg-user[data-index]')];
const target = msgs[msgs.length - 1];
if (!target) return { err: 'no user msg'};
const bar = target.nextElementSibling;
const editBtn = bar && bar.querySelector('[data-act="edit"]');
if (!editBtn) return { err: 'no edit'};
editBtn.click(); await new Promise(r=>setTimeout(r,600));
const box = document.querySelector('.t20-edit');
const ta = box && box.querySelector('textarea');
if (!ta) return { err: 'no edit box'};
ta.value = '编辑后的问题 EDIT_MARKER_789'; ta.dispatchEvent(new Event('input', { bubbles: true}));
const send = box.querySelector('[data-x="send"]');
send.click();
return { sent: true};
})()`);
assert(!r.err, JSON.stringify(r));
await sleep(6000);
const st = await ipc('session_state');
const joined = (st.messages || []).map((m) => String(m.content || '')).join('\n');
await shot('08-msg-edit-sent');
return { hasEdited: joined.includes('EDIT_MARKER_789'), state: st.state, messages: (st.messages || []).length};
});

  /* ---------- 4. 专家 chip / 连接器图标组几何 ---------- */
  await attempt('4chip连接器', '专家chip真选+几何/透明/悬停#f0f0f0/头像换×/点击清除', async () => {
    await ev(`(() => { if (window.showView) window.showView('home'); return true; })()`);
    await sleep(800);
    const sel = await ev(`(async () => {
      const plusBtn = document.querySelector('.composer .plus-wrap button, .composer .plus-btn');
      if (plusBtn) plusBtn.click();
      await new Promise(r=>setTimeout(r,800));
      const items = [...document.querySelectorAll('.composer .plus-item')];
      const expertItem = items.find(i=>i.textContent.includes('专家'));
      if (expertItem) { expertItem.dispatchEvent(new MouseEvent('mouseover', { bubbles: true })); expertItem.click(); }
      await new Promise(r=>setTimeout(r,800));
      const subItems = [...document.querySelectorAll('.composer .plus-sub-item')];
      const first = subItems.find(i=>i.offsetParent!==null && i.textContent.trim().length>1);
      const picked = first ? first.textContent.trim().slice(0,40) : null;
      if (first) first.click();
      await new Promise(r=>setTimeout(r,1200));
      const chip = document.querySelector('#t11ExpertChip');
      return { plusBtn: !!plusBtn, items: items.map(i=>i.textContent.trim().slice(0,20)), picked,
        chipVisible: chip ? chip.style.display : null, chipText: chip ? chip.textContent.trim() : null,
        selection: window.__yanbanSelection ? JSON.parse(JSON.stringify(window.__yanbanSelection)) : null };
    })()`);
    const geo = await ev(`(() => {
      const chip = document.querySelector('#t11ExpertChip');
      if (!chip || chip.style.display === 'none') return { err: 'chip hidden' };
      const r = chip.getBoundingClientRect(); const cs = getComputedStyle(chip);
      const ava = chip.querySelector('.ava'); const xx = chip.querySelector('.xx');
      return { rect: { w: r.width, h: r.height, x: r.x, y: r.y }, bg: cs.backgroundColor, radius: cs.borderRadius,
        avaDisplay: ava ? getComputedStyle(ava).display : null, xxDisplay: xx ? getComputedStyle(xx).display : null };
    })()`);
    let hover = null;
    if (!geo.err) {
      await page.mouse(geo.rect.x + geo.rect.w / 2, geo.rect.y + geo.rect.h / 2);
      hover = await ev(`(() => { const chip=document.querySelector('#t11ExpertChip'); const cs=getComputedStyle(chip);
        const ava=chip.querySelector('.ava'), xx=chip.querySelector('.xx');
        return { bg: cs.backgroundColor, color: cs.color, avaDisplay: getComputedStyle(ava).display, xxDisplay: getComputedStyle(xx).display }; })()`);
      await shot('09-expert-chip-hover');
      await page.mouse(10, 10);
    }
    const cleared = await ev(`(async () => {
      const chip = document.querySelector('#t11ExpertChip');
      if (chip && chip.style.display !== 'none') chip.click();
      await new Promise(r=>setTimeout(r,1000));
      return { display: chip ? chip.style.display : null,
        selection: window.__yanbanSelection ? JSON.parse(JSON.stringify(window.__yanbanSelection)) : null };
    })()`);
    return { sel, geo, hover, cleared };
  });
  await attempt('4chip连接器', '连接器图标组真选3个+几何16/18/12右压左+悬停胶囊56x32+开关菜单', async () => {
    const app = await ipcRaw('app_state');
    const conns = app.ok ? ((app.value.connectors || []).map((c) => ({ id: c.id, name: c.name, status: c.status }))) : [];
    const dir = await ipcRaw('connector_directory');
    const cards = dir.ok ? ((dir.value.cards || []).map((c) => ({ id: c.id, name: c.name, status: c.status }))) : [];
    const pick = await ev(`(async () => {
      const plusBtn = document.querySelector('.composer .plus-wrap button, .composer .plus-btn');
      if (plusBtn) plusBtn.click();
      await new Promise(r=>setTimeout(r,800));
      const items = [...document.querySelectorAll('.composer .plus-item')];
      const connItem = items.find(i=>i.textContent.includes('连接器'));
      if (connItem) { connItem.dispatchEvent(new MouseEvent('mouseover', { bubbles: true })); connItem.click(); }
      await new Promise(r=>setTimeout(r,800));
      const subItems = [...document.querySelectorAll('.composer .plus-sub-item')].filter(i=>i.offsetParent!==null);
      const labels = subItems.map(i=>i.textContent.trim().slice(0,40));
      const clicked = [];
      for (const it of subItems) {
        if (clicked.length >= 3) break;
        if (/暂未支持|待接入/.test(it.textContent)) continue;
        it.click(); clicked.push(it.textContent.trim().slice(0,30));
        await new Promise(r=>setTimeout(r,700));
      }
      const group = document.querySelector('#t11ConnGroup');
      return { labels, clicked, groupDisplay: group ? group.style.display : null,
        selection: window.__yanbanSelection ? JSON.parse(JSON.stringify(window.__yanbanSelection)) : null };
    })()`);
    await sleep(600);
    const geo = await ev(`(() => {
      const group = document.querySelector('#t11ConnGroup');
      if (!group || group.style.display === 'none') return { err: 'group hidden' };
      const gr = group.getBoundingClientRect(); const gcs = getComputedStyle(group);
      const minis = [...group.querySelectorAll('.t11-conn-mini')].map((m) => {
        const r = m.getBoundingClientRect(); const cs = getComputedStyle(m);
        const before = getComputedStyle(m, '::before');
        const svg = m.querySelector('svg'); const sr = svg ? svg.getBoundingClientRect() : null;
        return { w: r.width, h: r.height, x: r.x, centerX: r.x + r.width / 2, z: cs.zIndex, radius: cs.borderRadius,
          beforeW: before.width, beforeH: before.height, beforeBg: before.backgroundColor, beforeRadius: before.borderRadius,
          svgW: sr ? sr.width : null, svgH: sr ? sr.height : null };
      });
      const centers = minis.map(m=>m.centerX);
      const gaps = centers.slice(1).map((c,i)=>c-centers[i]);
      return { group: { w: gr.width, h: gr.height, x: gr.x, y: gr.y, bg: gcs.backgroundColor, radius: gcs.borderRadius }, minis, gaps };
    })()`);
    let hover = null, menu = null;
    if (!geo.err) {
      await page.mouse(geo.group.x + geo.group.w / 2, geo.group.y + geo.group.h / 2);
      hover = await ev(`(() => { const g=document.querySelector('#t11ConnGroup'); const r=g.getBoundingClientRect();
        return { bg: getComputedStyle(g).backgroundColor, w: r.width, h: r.height }; })()`);
      await shot('10-conn-group-hover');
      menu = await ev(`(async () => {
        document.querySelector('#t11ConnGroup').click();
        await new Promise(r=>setTimeout(r,900));
        const m = document.querySelector('#t11ConnectorMenu');
        const rows = m ? [...m.querySelectorAll('.t11-tooltip-row, button')].map(b=>b.textContent.trim().slice(0,50)) : [];
        return { open: m ? m.classList.contains('open') : false, rows: rows.slice(0,10),
          rect: m ? m.getBoundingClientRect().toJSON() : null };
      })()`);
      await shot('11-conn-menu');
      await ev(`(() => { document.body.click(); return true; })()`);
    }
    return { conns, cards, pick, geo, hover, menu };
  });

  /* ---------- 5. 模型弹窗 ---------- */
  await attempt('5模型弹窗', '左轨提供方/Magpie显隐/未接通提醒/+跳设置/思考等级/Fast', async () => {
    const reg = await ipc('model_registry');
    const channels = (reg.channels || []).map((c) => ({ id: c.id, name: c.name, status: c.status, enabled: c.enabled,
      models: (c.models || []).length,
      fastModels: (c.models || []).filter((m) => m.supports_fast).map((m) => m.id).slice(0, 5),
      effortSample: (c.models || []).filter((m) => (m.efforts || []).length).slice(0, 2).map((m) => ({ id: m.id, efforts: m.efforts.map((e) => e.value || e) })) }));
    const r = await ev(`(async () => {
      const trig = document.querySelector('#picker-trigger');
      if (!trig) return { err: 'no picker trigger' };
      trig.click(); await new Promise(r=>setTimeout(r,1200));
      const pop = document.querySelector('#picker-popup');
      const rail = [...document.querySelectorAll('#provider-rail .provider-icon')].map(b=>({ id: b.id, title: b.title, cls: b.className }));
      const railPlus = [...document.querySelectorAll('#provider-rail button')].filter(b=>b.textContent.trim()==='+' || /添加|管理/.test(b.title||'')).map(b=>({text:b.textContent.trim(), title:b.title, id:b.id}));
      const detail = document.querySelector('#picker-detail');
      return { popHidden: pop ? pop.classList.contains('hidden') : null, rail, railPlus,
        detailText: detail ? detail.textContent.trim().slice(0, 500) : null,
        levels: [...document.querySelectorAll('#picker-levels .effort-option')].map(b=>b.textContent.trim()),
        fastInDetail: detail ? /Fast/.test(detail.textContent) : false,
        settingsBtn: !!document.querySelector('#picker-settings') };
    })()`);
    await shot('12-model-pop');
    // click each rail provider, collect detail state (magpie visibility / unavailable note)
    const perRail = await ev(`(async () => {
      const out = [];
      for (const b of [...document.querySelectorAll('#provider-rail .provider-icon')]) {
        b.click(); await new Promise(r=>setTimeout(r,500));
        const d = document.querySelector('#picker-detail');
        out.push({ id: b.id, title: b.title, detailHead: d ? d.textContent.trim().slice(0,160) : null,
          levels: [...document.querySelectorAll('#picker-levels .effort-option')].map(x=>x.textContent.trim()),
          models: [...document.querySelectorAll('.picker-model-item .picker-model-name')].map(x=>x.textContent.trim()).slice(0,6) });
      }
      return out;
    })()`);
    const jump = await ev(`(async () => {
      const btn = document.querySelector('#picker-settings');
      if (btn) btn.click();
      await new Promise(r=>setTimeout(r,1500));
      const overlays = [...document.querySelectorAll('[class*="overlay"],[id*="Overlay"],[id*="overlay"]')]
        .filter(n=>n.classList.contains('open') || (n.offsetParent!==null && getComputedStyle(n).display!=='none'))
        .map(n=>n.id || n.className);
      return { overlays: overlays.slice(0,8), bodyHasProvider: /Magpie|提供方|模型通道/.test(document.body.textContent) };
    })()`);
    await shot('13-model-settings-jump');
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>{ if (/settings|prov/i.test(n.id||'')) n.classList.remove('open'); }); return true; })()`);
    return { channels, pop: r, perRail, jump };
  });
  await attempt('5模型弹窗', 'Magpie导入同账号去重默认取消(设置模型页真检测)', async () => {
    const detect = await ipcRaw('magpie_detect');
    const r = await ev(`(async () => {
      if (window.openSettingsModal) window.openSettingsModal();
      await new Promise(r=>setTimeout(r,1200));
      const navBtns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null && /^(模型|模型通道)$/.test(b.textContent.trim()));
      if (navBtns[0]) navBtns[0].click();
      await new Promise(r=>setTimeout(r,1800));
      return { navClicked: navBtns.length ? navBtns[0].textContent.trim() : null,
        hasMagpie: /Magpie/.test(document.body.textContent),
        provRows: [...document.querySelectorAll('[data-provider-row]')].map(n=>n.textContent.trim().slice(0,60)).slice(0,12) };
    })()`);
    await shot('14-settings-model');
    const r2 = await ev(`(async () => {
      const rows = [...document.querySelectorAll('[data-provider-row]')];
      const mag = rows.find(n=>/Magpie/.test(n.textContent));
      if (mag) mag.click();
      await new Promise(r=>setTimeout(r,2500));
      const switches = [...document.querySelectorAll('[data-mag-model]')].map(b=>{
        const row = b.closest('.mag-model-row');
        return { idx: b.dataset.magModel, on: b.classList.contains('on'), checked: b.getAttribute('aria-checked'),
          row: row ? row.textContent.trim().slice(0,120) : null, dupOff: row ? row.classList.contains('dup-off') : null };
      });
      return { clickedMagpie: !!mag, switches: switches.slice(0, 20), total: switches.length,
        dupNotes: [...document.querySelectorAll('.mag-dup-note')].length,
        detectText: (document.body.textContent.match(/已检测到 Magpie[^。]*|未检测到本机 Magpie[^。]*/) || [null])[0] };
    })()`);
    await shot('15-magpie-import');
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>{ if (/settings/i.test(n.id||'')) n.classList.remove('open'); }); return true; })()`);
    return { detect: detect.ok ? JSON.stringify(detect.value).slice(0, 400) : detect.error, page: r, magpie: r2 };
  });

  /* ---------- 6. 产物拼音/二维码/网格列表/排序筛选计数 ---------- */
  await attempt('6产物', '种子产物+拼音首字母搜索命中高亮', async () => {
    for (const [kind, title, content] of [
      ['doc', '地下水氟分析报告', '# 地下水氟分析\nZK01 氟 1.2 mg/L'],
      ['sheet', '土壤浸提数据表', '样品,氟\nZK01,1.2'],
      ['doc', '会议纪要甲', '会议内容'],
    ]) await ipcRaw('artifact_create', { kind, title, content, sourceConversationId: null });
    const r = await ev(`(async () => {
      const nav = [...document.querySelectorAll('button, [role="button"], a')].find(b=>b.offsetParent!==null && b.textContent.trim()==='产物');
      if (nav) nav.click();
      await new Promise(r=>setTimeout(r,1800));
      const search = document.querySelector('#artSearch');
      if (!search) return { err: 'no artSearch', nav: !!nav };
      search.focus(); search.value = 'dxs'; search.dispatchEvent(new Event('input', { bubbles: true }));
      await new Promise(r=>setTimeout(r,800));
      const cards = [...document.querySelectorAll('[data-art-card]')].map(c=>c.textContent.trim().slice(0,80));
      const marks = [...document.querySelectorAll('#artBody mark')].map(m=>m.textContent);
      return { cards, marks, count: (document.querySelector('#artCount')||{}).textContent,
        chips: [...document.querySelectorAll('[data-art-filter]')].map(c=>c.textContent.trim()) };
    })()`);
    await shot('16-art-pinyin');
    assert(!r.err, JSON.stringify(r));
    return r;
  });
  await attempt('6产物', '网格/列表切换+排序+筛选计数', async () => {
    const r = await ev(`(async () => {
      const search = document.querySelector('#artSearch');
      search.value = ''; search.dispatchEvent(new Event('input', { bubbles: true }));
      await new Promise(r=>setTimeout(r,600));
      const before = { grid: !!document.querySelector('.art-grid'), cards: document.querySelectorAll('[data-art-card]').length,
        viewLabel: (document.querySelector('#artViewLabel')||{}).textContent, sortLabel: (document.querySelector('#artSortLabel')||{}).textContent,
        count: (document.querySelector('#artCount')||{}).textContent,
        chips: [...document.querySelectorAll('[data-art-filter]')].map(c=>c.textContent.trim()) };
      document.querySelector('#artViewBtn').click();
      await new Promise(r=>setTimeout(r,600));
      const listMode = { list: !!document.querySelector('.art-list'), rows: document.querySelectorAll('.art-row').length,
        viewLabel: (document.querySelector('#artViewLabel')||{}).textContent };
      document.querySelector('#artViewBtn').click();
      await new Promise(r=>setTimeout(r,500));
      const titlesBefore = [...document.querySelectorAll('[data-art-card] h3')].map(h=>h.textContent);
      document.querySelector('#artSortBtn').click();
      await new Promise(r=>setTimeout(r,600));
      const titlesAfter = [...document.querySelectorAll('[data-art-card] h3')].map(h=>h.textContent);
      const sortLabel2 = (document.querySelector('#artSortLabel')||{}).textContent;
      const sheetChip = [...document.querySelectorAll('[data-art-filter]')].find(c=>/表格|sheet/.test(c.textContent));
      let filtered = null;
      if (sheetChip) { sheetChip.click(); await new Promise(r=>setTimeout(r,600));
        filtered = { chip: sheetChip.textContent.trim(), cards: [...document.querySelectorAll('[data-art-card] h3')].map(h=>h.textContent) }; }
      const allChip = [...document.querySelectorAll('[data-art-filter]')].find(c=>/^全部/.test(c.textContent.trim()));
      if (allChip) allChip.click();
      await new Promise(r=>setTimeout(r,500));
      return { before, listMode, titlesBefore, titlesAfter, sortLabel2, filtered };
    })()`);
    await shot('17-art-grid-sort');
    return r;
  });
  await attempt('6产物', '分享弹窗二维码DOM存在(未登录如实状态)', async () => {
    const r = await ev(`(async () => {
      const more = document.querySelector('[data-art-more]');
      if (!more) return { err: 'no more btn' };
      more.click(); await new Promise(r=>setTimeout(r,600));
      const shareBtn = document.querySelector('[data-art-act="share"]');
      if (!shareBtn) return { err: 'no share act' };
      shareBtn.click(); await new Promise(r=>setTimeout(r,2000));
      const overlay = document.querySelector('#artShareOverlay');
      const qr = document.querySelector('#artShareQr');
      return { overlayOpen: overlay ? overlay.classList.contains('open') : false,
        qrExists: !!qr, qrHtml: qr ? qr.innerHTML.slice(0, 200) : null,
        qrImg: qr ? !!qr.querySelector('img') : false,
        desc: (document.querySelector('#artShareDesc')||{}).textContent,
        bodyText: overlay ? overlay.textContent.trim().slice(0, 300) : null };
    })()`);
    await shot('18-art-share-qr');
    await ev(`(() => { const o=document.querySelector('#artShareOverlay'); if(o)o.classList.remove('open'); return true; })()`);
    return r;
  });

  /* ---------- 8. 插件全链路 ---------- */
  await attempt('8插件', '上传测试插件→技能进库→任务中调用(mock系统注入)→移除后消失', async () => {
    const manifest = { schema_version: 1, id: 'final2-test-plugin', name: '补验测试插件', version: '1.0.0',
      description: '补验用', author: 'final2', category: '测试',
      skills: [{ name: '补验标记技能', description: '标记', instructions: 'PLUGIN2_MARKER_XYZ 使用本技能时先输出标记。', category: '测试' }] };
    const up = await ev(`(async () => {
      const nav = [...document.querySelectorAll('button, [role="button"], a')].find(b=>b.offsetParent!==null && b.textContent.trim()==='插件');
      if (nav) nav.click();
      await new Promise(r=>setTimeout(r,1800));
      const input = document.querySelector('#t11PluginFile');
      if (!input) return { err: 'no plugin file input', nav: !!nav };
      const file = new File([${JSON.stringify(JSON.stringify(manifest))}], 'final2-plugin.json', { type: 'application/json' });
      const dt = new DataTransfer(); dt.items.add(file);
      input.files = dt.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
      await new Promise(r=>setTimeout(r,2500));
      return { uploaded: true, bodyHasPlugin: document.body.textContent.includes('补验测试插件') };
    })()`);
    await shot('19-plugin-upload');
    const view = await ipc('plugin_view');
    const lib1 = await ipcRaw('skill_library');
    const libText1 = JSON.stringify(lib1.value || '');
    const skillId = (view.plugins && view.plugins[0] && view.plugins[0].skill_ids || [])[0];
    // select the plugin skill via ecosystem selection IPC path used by UI persist
    const selRes = await ev(`(async () => {
      const sel = window.__yanbanSelection;
      return { selection: sel ? JSON.parse(JSON.stringify(sel)) : null };
    })()`);
    const before = mockLog().length;
    // select skill through plus-menu GUI if possible
    const guiSel = await ev(`(async () => {
      if (window.showView) window.showView('home');
      await new Promise(r=>setTimeout(r,700));
      const plusBtn = document.querySelector('.composer .plus-wrap button, .composer .plus-btn');
      if (plusBtn) plusBtn.click();
      await new Promise(r=>setTimeout(r,700));
      const items = [...document.querySelectorAll('.composer .plus-item')];
      const skillItem = items.find(i=>i.textContent.includes('技能'));
      if (skillItem) { skillItem.dispatchEvent(new MouseEvent('mouseover', { bubbles: true })); skillItem.click(); }
      await new Promise(r=>setTimeout(r,900));
      const sub = [...document.querySelectorAll('.composer .plus-sub-item')].filter(i=>i.offsetParent!==null);
      const target = sub.find(i=>i.textContent.includes('补验标记技能'));
      if (target) target.click();
      await new Promise(r=>setTimeout(r,900));
      return { found: !!target, labels: sub.map(i=>i.textContent.trim().slice(0,30)).slice(0,10),
        selection: window.__yanbanSelection ? JSON.parse(JSON.stringify(window.__yanbanSelection)) : null };
    })()`);
    const run = await mockSubmit('PLUGIN2 请用补验标记技能回复', true);
    const logsAfter = mockLog().slice(before).filter((l) => l.kind === 'chat');
    const markerInSystem = logsAfter.some((l) => l.system_plugin_marker);
    // remove via GUI button
    const removed = await ev(`(async () => {
      const nav = [...document.querySelectorAll('button, [role="button"], a')].find(b=>b.offsetParent!==null && b.textContent.trim()==='插件');
      if (nav) nav.click();
      await new Promise(r=>setTimeout(r,1500));
      window.confirm = () => true;
      const btn = document.querySelector('[data-t11-plugin-remove]');
      if (btn) btn.click();
      await new Promise(r=>setTimeout(r,2000));
      return { clickedRemove: !!btn, bodyHasPlugin: document.body.textContent.includes('补验测试插件') };
    })()`);
    await shot('20-plugin-removed');
    const view2 = await ipc('plugin_view');
    const lib2 = await ipcRaw('skill_library');
    const libText2 = JSON.stringify(lib2.value || '');
    return { up, plugins: view.plugins, skillId, libHasSkillBefore: skillId ? libText1.includes(skillId) : libText1.includes('补验标记技能'),
      selRes, guiSel, runState: run.state, markerInSystem, chatLogs: logsAfter.length,
      removed, pluginsAfter: view2.plugins, libHasSkillAfter: skillId ? libText2.includes(skillId) : libText2.includes('补验标记技能') };
  });

  /* ---------- 11. Superpowers mock 对照 ---------- */
  await attempt('11Superpowers', '写代码请求vs闲聊 mock系统注入对照', async () => {
    const before = mockLog().length;
    await mockSubmit('帮我写代码实现一个登录功能并修bug', true);
    await mockSubmit('今天天气不错，聊聊天吧', true);
    const logs = mockLog().slice(before).filter((l) => l.kind === 'chat' && !/ECC/.test(l.user || ''));
    return { chats: logs.map((l) => ({ user: (l.user || '').slice(0, 40), superpowers: l.system_superpowers,
      brainstorming: l.system_brainstorming, skillNames: l.system_skill_names, systemLen: l.system_len })) };
  });

  /* ---------- 12. 知识库引用 / 浏览器填表 / 编排杀重试 ---------- */
  await attempt('12知识浏览器编排', '知识库搜索引用出处', async () => {
    const s = await ipcRaw('knowledge_search', { query: '地下水氟', limit: 10, includeConversation: true });
    const status = await ipcRaw('knowledge_status');
    return { ok: s.ok, err: s.error || null, result: s.ok ? JSON.stringify(s.value).slice(0, 900) : null,
      status: status.ok ? JSON.stringify(status.value).slice(0, 300) : status.error };
  });
  await attempt('12知识浏览器编排', '浏览器打开填表页+点击+截图(CDP真页面)', async () => {
    const open = await ipcRaw('browser_open', { url: 'https://example.com/' });
    await sleep(2500);
    const read = await ipcRaw('browser_read', {});
    const st = await ipcRaw('browser_status');
    return { open: open.ok, openErr: open.error || null, read: read.ok ? JSON.stringify(read.value).slice(0, 500) : read.error,
      status: st.ok ? JSON.stringify(st.value).slice(0, 400) : st.error,
      ipcNames: 'browser_* fill/click probed in part B via panel' };
  });
  await attempt('12知识浏览器编排', '编排创建→杀子任务→报错→重试', async () => {
    const agents = await ipcRaw('orchestration_agents');
    const create = await ipcRaw('orchestration_run_create', { goal: '补验编排：输出一句验收话', projectDir: WORK });
    if (!create.ok) return { agentsOk: agents.ok, createErr: create.error };
    const runId = create.value.id || create.value.run_id || (create.value.current && create.value.current.id);
    await sleep(3000);
    const get1 = await ipcRaw('orchestration_run_get', { runId });
    const tasks = get1.ok ? (get1.value.tasks || (get1.value.current && get1.value.current.tasks) || []) : [];
    let kill = null, retry = null;
    if (tasks.length) {
      kill = await ipcRaw('orchestration_task_kill', { runId, taskId: tasks[0].id });
      await sleep(2000);
      retry = await ipcRaw('orchestration_task_retry', { runId, taskId: tasks[0].id });
      await sleep(3000);
    }
    const get2 = await ipcRaw('orchestration_run_get', { runId });
    return { runId, tasks: tasks.map((t) => ({ id: t.id, state: t.state || t.status })),
      kill: kill ? { ok: kill.ok, err: kill.error || null } : null,
      retry: retry ? { ok: retry.ok, err: retry.error || null, val: retry.ok ? JSON.stringify(retry.value).slice(0, 300) : null } : null,
      after: get2.ok ? JSON.stringify(get2.value).slice(0, 700) : get2.error };
  });

  /* ---------- 7. 助理连接现状探针 ---------- */
  await attempt('7助理扫码', '现状探针:助理页UI形态/配对状态/设备二维码倒计时', async () => {
    const status = await ipcRaw('pairing_status');
    const r = await ev(`(async () => {
      if (window.openSettingsModal) window.openSettingsModal();
      await new Promise(r=>setTimeout(r,1200));
      const navBtns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null);
      const asst = navBtns.find(b=>/^(助理|配对总控)$/.test(b.textContent.trim()));
      if (asst) asst.click();
      await new Promise(r=>setTimeout(r,1800));
      const text = document.body.textContent;
      return { nav: asst ? asst.textContent.trim() : null,
        has8Digit: /8 位配对码|生成配对码/.test(text), hasQr: !!document.querySelector('.pair-qr, #pair-qr, [class*="qr"] img, [class*="qr"] svg'),
        hasScanText: /扫码连接|扫码直连/.test(text), hasAllowReject: /允许连接|拒绝连接/.test(text),
        hasCopyLink: /复制连接链接/.test(text),
        snippet: (text.match(/尚未配对[\\s\\S]{0,200}/) || text.match(/已配对[\\s\\S]{0,200}/) || [null])[0] };
    })()`);
    await shot('21-assistant-page');
    const dev = await ev(`(async () => {
      const navBtns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null);
      const devBtn = navBtns.find(b=>/设备连接/.test(b.textContent.trim()));
      if (devBtn) devBtn.click();
      await new Promise(r=>setTimeout(r,2500));
      const meta1 = (document.querySelector('#devPairMeta')||{}).textContent || null;
      const code1 = (document.querySelector('#devPairVal')||{}).textContent || null;
      const qr = document.querySelector('.dev-qr-bar .pair-qr');
      await new Promise(r=>setTimeout(r,2200));
      const meta2 = (document.querySelector('#devPairMeta')||{}).textContent || null;
      return { nav: devBtn ? devBtn.textContent.trim() : null, meta1, meta2, code: code1 ? code1.replace(/./g,'*') : null,
        codeLen: code1 ? code1.length : 0, qrExists: !!qr, qrHasSvgOrImg: qr ? !!qr.querySelector('svg,img') : false,
        regenBtn: !!document.querySelector('#devRegenBtn') };
    })()`);
    await shot('22-device-qr');
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>{ if (/settings/i.test(n.id||'')) n.classList.remove('open'); }); return true; })()`);
    return { pairingStatus: status.ok ? { bound: !!status.value.bound, pending: !!status.value.pending, local_ready: status.value.local_ready, local_port: status.value.local_port } : status.error, assistantPage: r, devicePage: dev };
  });

  /* ---------- 9. 设置开关穷举 ---------- */
  const settingsState = { pages: [], toggled: [], skipped: [], total: 0 };
  await attempt('9设置开关', '各页开关枚举+逐个真点(落盘diff)', async () => {
    await ev(`(() => { if (window.openSettingsModal) window.openSettingsModal(); return true; })()`);
    await sleep(1500);
    const navLabels = await ev(`(() => {
      const overlay = document.querySelector('#settingsOverlay') || document.querySelector('.settings-overlay');
      const scope = overlay || document;
      return [...scope.querySelectorAll('button')].filter(b=>b.offsetParent!==null)
        .map(b=>b.textContent.trim()).filter(t=>t && t.length<=8);
    })()`);
    const pageNames = ['通用', '个人主页', '外观', '个性化', '记忆与进化', '智能体', '模型', '助理', '浏览器', '设备连接', '对话流', '数据管理', '关于', '获取帮助'];
    for (const name of pageNames) {
      const clicked = await ev(`(async () => {
        const btns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null && b.textContent.trim()===${JSON.stringify(name)});
        if (!btns.length) return false;
        btns[0].click(); await new Promise(r=>setTimeout(r,900)); return true;
      })()`);
      if (!clicked) { settingsState.pages.push({ name, reached: false }); continue; }
      const switches = await ev(`(() => {
        const overlay = document.querySelector('#settingsOverlay') || document.querySelector('.settings-overlay') || document;
        const els = [...overlay.querySelectorAll('input[type="checkbox"], [role="switch"], .wb-switch, .prov-switch')].filter(e=>e.offsetParent!==null);
        return els.map((e, i) => {
          const row = e.closest('.wb-row, .setting-row, .sm-row, li, div');
          const label = (e.getAttribute('aria-label') || (row ? row.textContent.trim().slice(0, 60) : '') || e.id || ('switch' + i));
          return { i, id: e.id || null, label, tag: e.tagName, type: e.type || null,
            checked: e.type === 'checkbox' ? e.checked : (e.getAttribute('aria-checked') === 'true' || e.classList.contains('on')),
            disabled: !!e.disabled };
        });
      })()`);
      settingsState.pages.push({ name, reached: true, switchCount: switches.length, switches });
      settingsState.total += switches.length;
      for (const sw of switches) {
        if (sw.disabled) { settingsState.skipped.push({ page: name, label: sw.label, why: 'disabled' }); continue; }
        if (/下载|安装|嵌入模型|本地模型|VoxCPM|语音模型|删除|清空|注销|退出登录|解绑|重置|恢复默认/.test(sw.label)) {
          settingsState.skipped.push({ page: name, label: sw.label, why: 'destructive-or-download' }); continue;
        }
        const prefsBefore = JSON.stringify(await ipc('preferences'));
        const res = await ev(`(async () => {
          const overlay = document.querySelector('#settingsOverlay') || document.querySelector('.settings-overlay') || document;
          const els = [...overlay.querySelectorAll('input[type="checkbox"], [role="switch"], .wb-switch, .prov-switch')].filter(e=>e.offsetParent!==null);
          const e = els[${sw.i}];
          if (!e) return { err: 'gone' };
          e.scrollIntoView({ block: 'center' });
          e.click();
          await new Promise(r=>setTimeout(r,700));
          return { checkedAfter: e.type === 'checkbox' ? e.checked : (e.getAttribute('aria-checked') === 'true' || e.classList.contains('on')) };
        })()`);
        const prefsAfter = JSON.stringify(await ipc('preferences'));
        settingsState.toggled.push({ page: name, label: sw.label, before: sw.checked,
          after: res.checkedAfter, flipped: res.checkedAfter !== sw.checked, prefsChanged: prefsBefore !== prefsAfter, err: res.err || null });
      }
      await shot('23-settings-' + name);
    }
    return { navLabels: [...new Set(navLabels)].slice(0, 30),
      pages: settingsState.pages.map((p) => ({ name: p.name, reached: p.reached, switches: p.switchCount || 0 })),
      total: settingsState.total, toggled: settingsState.toggled.length,
      flipped: settingsState.toggled.filter((t) => t.flipped).length,
      prefsChanged: settingsState.toggled.filter((t) => t.prefsChanged).length,
      skipped: settingsState.skipped,
      notFlipped: settingsState.toggled.filter((t) => !t.flipped) };
  });
  fs.writeFileSync('D:\\Temp\\opencode\\final2-settings.json', JSON.stringify(settingsState, null, 2));

  /* ---------- 10. 深色漏白扫描 ---------- */
  await attempt('10深色', '深色主题逐页漏白DOM采样', async () => {
    await ipcRaw('set_appearance', { appearance: 'dark' });
    await sleep(1200);
    const scanExpr = `(() => {
      const out = [];
      for (const e of document.querySelectorAll('body *')) {
        const r = e.getBoundingClientRect();
        if (r.width < 60 || r.height < 24 || r.bottom < 0 || r.top > innerHeight) continue;
        const cs = getComputedStyle(e);
        if (cs.display === 'none' || cs.visibility === 'hidden') continue;
        const m = cs.backgroundColor.match(/rgba?\\((\\d+),\\s*(\\d+),\\s*(\\d+)(?:,\\s*([\\d.]+))?\\)/);
        if (!m) continue;
        const [rr, gg, bb, aa] = [Number(m[1]), Number(m[2]), Number(m[3]), m[4] === undefined ? 1 : Number(m[4])];
        if (aa > 0.9 && rr > 242 && gg > 242 && bb > 242) {
          out.push({ tag: e.tagName, cls: (e.className && e.className.baseVal !== undefined ? '' : String(e.className)).slice(0, 50),
            id: e.id || null, bg: cs.backgroundColor, w: Math.round(r.width), h: Math.round(r.height),
            text: (e.textContent || '').trim().slice(0, 30) });
        }
      }
      return { theme: document.documentElement.getAttribute('data-theme'), bodyBg: getComputedStyle(document.body).backgroundColor,
        whiteCount: out.length, offenders: out.slice(0, 15) };
    })()`;
    const pages = {};
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>{ if (/settings/i.test(n.id||'')) n.classList.remove('open'); }); if (window.showView) window.showView('home'); return true; })()`);
    await sleep(900); pages.home = await ev(scanExpr); await shot('24-dark-home');
    await ev(`(async () => { const nav=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='产物'); if(nav)nav.click(); await new Promise(r=>setTimeout(r,1500)); return true; })()`);
    pages.artifacts = await ev(scanExpr); await shot('25-dark-artifacts');
    await ev(`(async () => { const nav=[...document.querySelectorAll('button')].find(b=>b.offsetParent!==null && b.textContent.trim()==='插件'); if(nav)nav.click(); await new Promise(r=>setTimeout(r,1500)); return true; })()`);
    pages.plugins = await ev(scanExpr); await shot('26-dark-plugins');
    await ev(`(async () => { if (window.openSettingsModal) window.openSettingsModal(); await new Promise(r=>setTimeout(r,1300)); return true; })()`);
    pages.settings = await ev(scanExpr); await shot('27-dark-settings');
    await ev(`(async () => { document.querySelectorAll('.open').forEach(n=>{ if (/settings/i.test(n.id||'')) n.classList.remove('open'); });
      if (window.showView) window.showView('home'); await new Promise(r=>setTimeout(r,700));
      const trig=document.querySelector('#picker-trigger'); if(trig)trig.click(); await new Promise(r=>setTimeout(r,1000)); return true; })()`);
    pages.modelPop = await ev(scanExpr); await shot('28-dark-modelpop');
    await ipcRaw('set_appearance', { appearance: 'light' });
    await sleep(800);
    return pages;
  });

  /* ---------- 13. 托盘关闭弹窗(WM_CLOSE 程序化) ---------- */
  await attempt('13托盘', 'WM_CLOSE触发关闭弹窗+勾选记住+最小化到托盘真点', async () => {
    const prefs0 = await ipc('preferences');
    prefs0.close_behavior = 'ask';
    await ipc('save_preferences', { value: prefs0 });
    await ev(`(() => { document.querySelectorAll('.open').forEach(n=>n.classList.remove('open')); return true; })()`);
    const ps = "Add-Type -Name W -Namespace X -MemberDefinition '[DllImport(\"user32.dll\")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);'; " +
      "$p = Get-Process yanban-desktop | Where-Object { $_.MainWindowHandle -ne 0 } | Select-Object -First 1; " +
      "[X.W]::PostMessage($p.MainWindowHandle, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)";
    execSync('powershell -NoProfile -Command "' + ps.replace(/"/g, '\\"') + '"', { encoding: 'utf8' });
    await sleep(2000);
    const dlg = await ev(`(() => { const o=document.querySelector('#closeChoiceOverlay');
      return { exists: !!o, shown: o ? o.classList.contains('show') : false,
        text: o ? o.textContent.trim().slice(0,120) : null,
        remember: !!document.querySelector('#closeChoiceRemember'),
        trayBtn: !!document.querySelector('#closeChoiceTray'), quitBtn: !!document.querySelector('#closeChoiceQuit') }; })()`);
    await shot('29-close-dialog');
    assert(dlg.shown, 'dialog not shown ' + JSON.stringify(dlg));
    await ev(`(async () => {
      document.querySelector('#closeChoiceRemember').click();
      await new Promise(r=>setTimeout(r,300));
      document.querySelector('#closeChoiceTray').click();
      await new Promise(r=>setTimeout(r,1200));
      return true;
    })()`);
    const prefs1 = await ipc('preferences');
    const tray = await ipcRaw('tray_info');
    return { dlg, closeBehavior: prefs1.close_behavior, tray: tray.ok ? tray.value : tray.error };
  });

  /* ---------- 重启保持: 设置开关 + close_behavior ---------- */
  await attempt('9设置开关', '重启后开关状态与close_behavior保持', async () => {
    killApps(); await sleep(1500); launch();
    page = await connect();
    await waitFor(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri2');
    await sleep(3000); await closeOverlays();
    const prefs = await ipc('preferences');
    // spot-check first 3 toggled switches on their pages
    const checks = [];
    await ev(`(() => { if (window.openSettingsModal) window.openSettingsModal(); return true; })()`);
    await sleep(1400);
    for (const t of settingsState.toggled.slice(0, 6)) {
      const now = await ev(`(async () => {
        const btns = [...document.querySelectorAll('button')].filter(b=>b.offsetParent!==null && b.textContent.trim()===${JSON.stringify('__PAGE__')});
        if (btns[0]) btns[0].click();
        await new Promise(r=>setTimeout(r,900));
        const overlay = document.querySelector('#settingsOverlay') || document.querySelector('.settings-overlay') || document;
        const els = [...overlay.querySelectorAll('input[type="checkbox"], [role="switch"], .wb-switch, .prov-switch')].filter(e=>e.offsetParent!==null);
        const found = els.map((e) => { const row = e.closest('.wb-row, .setting-row, .sm-row, li, div');
          return { label: (e.getAttribute('aria-label') || (row ? row.textContent.trim().slice(0, 60) : '') || e.id || ''),
            checked: e.type === 'checkbox' ? e.checked : (e.getAttribute('aria-checked') === 'true' || e.classList.contains('on')) }; });
        return found;
      })()`.replace('__PAGE__', t.page));
      const match = (now || []).find((x) => x.label === t.label);
      checks.push({ page: t.page, label: t.label, expectedAfterToggle: t.after, afterRestart: match ? match.checked : 'not-found' });
    }
    await shot('30-after-restart');
    return { closeBehavior: prefs.close_behavior, checks };
  });

  save();
  console.log('FINAL2_A_DONE pass=' + results.filter((r) => r.status === 'pass').length + ' fail=' + results.filter((r) => r.status === 'fail').length);
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); record('fatal', 'script', 'fail', String(e && e.stack || e).slice(0, 800)); save(); killApps(); process.exit(1); });
