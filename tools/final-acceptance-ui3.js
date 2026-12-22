/* FINAL acceptance round 3: targeted rechecks. */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final-gui2';
const WORK = 'D:\\Temp\\opencode\\final-gui2-work';
const SHOTS = 'D:\\Temp\\opencode\\final-acceptance-shots';
const PORT = '9495';
const RESULT = 'D:\\Temp\\opencode\\final-acceptance-result3.json';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function record(s, n, st, d) { results.push({ section: s, name: n, status: st, detail: d }); console.log(st.toUpperCase(), s, n, JSON.stringify(d).slice(0, 320)); }
async function attempt(s, n, fn) { try { const d = await fn(); record(s, n, 'pass', d); return d; } catch (e) { record(s, n, 'fail', String(e.message || e).slice(0, 600)); return null; } }
const assert = (c, m) => { if (!c) throw new Error(m || 'assert'); };
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} }
function getJson(url) { return new Promise((resolve, reject) => { const req = http.get(url, { timeout: 5000 }, (res) => { let d = ''; res.on('data', (c) => (d += c)); res.on('end', () => { try { resolve(JSON.parse(d)); } catch (e) { reject(e); } }); }); req.on('timeout', () => req.destroy(new Error('t'))); req.on('error', reject); }); }
async function connect() {
  const start = Date.now(); let page = null;
  while (Date.now() - start < 90000) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); page = pages.find((p) => p.type === 'page'); if (page) break; } catch (_) {} await sleep(400); }
  if (!page) throw new Error('no debug endpoint');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let id = 0; const pending = new Map();
  ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const i = ++id; pending.set(i, { resolve, reject }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error((r.exceptionDetails.exception || {}).description || 'eval'); return r.result.value; };
  const screenshot = async (f) => { const s = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(f, Buffer.from(s.data, 'base64')); };
  return { evaluate, screenshot, close: () => { try { ws.close(); } catch (_) {} } };
}
function launch() { const p = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK, YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } }); p.unref(); return p; }

(async () => {
  killApps(); await sleep(1000); launch();
  const page = await connect();
  const ipc = async (cmd, args = {}) => { const w = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`); if (!w.ok) throw new Error(w.error); return w.value; };
  const ipcRaw = (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  const ev = (e) => page.evaluate(e);
  await sleep(3500);
  await ev(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((i)=>{const n=document.getElementById(i); if(n)n.classList.remove('open');}); return true; })()`);

  await attempt('八系统', '单实例进程详情', async () => {
    launch(); await sleep(4000); launch(); await sleep(6000);
    const out = execSync('powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \\"Name=\'yanban-desktop.exe\'\\" | Select-Object ProcessId,ParentProcessId,CreationDate | ConvertTo-Json"', { encoding: 'utf8' });
    const procs = JSON.parse(out);
    const list = Array.isArray(procs) ? procs : [procs];
    assert(list.length === 1, 'count=' + list.length + ' ' + out.slice(0, 300));
    return list;
  });

  let realChannel = 'magpie', realModel = 'workbuddy/deepseek-v4.1-flash';
  await attempt('三对话', '真实模型对话(思考等级置空后)', async () => {
    const prefs = await ipc('preferences');
    const before = { ch: prefs.default_channel, model: prefs.default_model, effort: prefs.default_effort };
    prefs.default_channel = realChannel; prefs.default_model = realModel; prefs.default_effort = null;
    await ipc('save_preferences', { value: prefs });
    const snap = await ipc('submit_task', { message: '只回复两个字：收到', channelId: realChannel, model: realModel, expertId: 'general', startNew: true });
    const taskId = snap.current_task_id; const start = Date.now(); let task = null;
    while (Date.now() - start < 180000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === taskId); if (task && ['done', 'failed'].includes(task.state)) break; await sleep(700); }
    assert(task && task.state === 'done', 'state=' + (task && task.state));
    await page.screenshot(path.join(SHOTS, '15-real-conversation.png'));
    return { before, state: task.state };
  });
  await attempt('十产物', '真实模型调artifact_save(复验)', async () => {
    const before = await ipc('artifact_list');
    const snap = await ipc('submit_task', { message: '请使用 artifact_save 工具创建一个标题为「验收真实产物」的文档产物，内容写一句话：地下水氟验收。必须真的调用工具，不要只文字回复。', channelId: realChannel, model: realModel, expertId: 'general', startNew: true });
    const taskId = snap.current_task_id; const start = Date.now(); let task = null;
    while (Date.now() - start < 240000) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === taskId); if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    const after = await ipc('artifact_list');
    return { state: task && task.state, before: (before.items || []).length, after: (after.items || []).length,
      titles: (after.items || []).map((i) => i.title) };
  });
  await attempt('十产物', '表格导出Excel+图表导出PNG', async () => {
    const sheet = await ipc('artifact_create', { kind: 'sheet', title: '验收表格', content: '样品,氟\nZK01,1.2\nZK02,0.8', sourceConversationId: null });
    const sid = sheet.id || (sheet.artifact && sheet.artifact.id);
    const chart = await ipc('artifact_create', { kind: 'chart', title: '验收图表', content: JSON.stringify({ type: 'bar', data: [1.2, 0.8] }), sourceConversationId: null });
    const cid = chart.id || (chart.artifact && chart.artifact.id);
    const out = {};
    for (const [id, fmt] of [[sid, 'xlsx'], [cid, 'png'], [sid, 'pdf']]) {
      const dest = path.join(WORK, 'export-' + fmt + '-' + id.slice(-4) + '.' + fmt);
      const r = await ipcRaw('artifact_export_to', { artifactId: id, format: fmt, version: null, path: dest });
      out[fmt] = r.ok && fs.existsSync(dest) ? { size: fs.statSync(dest).size, head: fs.readFileSync(dest).slice(0, 8).toString('hex') } : { error: (r.error || 'no file').slice(0, 160) };
    }
    return out;
  });
  await attempt('六编排', '浏览器https打开+读取+点击', async () => {
    const open = await ipcRaw('browser_open', { url: 'https://example.com/' });
    await sleep(5000);
    const read = await ipcRaw('browser_read');
    const status = await ipcRaw('browser_status');
    return { openOk: open.ok, openErr: open.error || null, readOk: read.ok,
      readSample: JSON.stringify(read.value || read.error).slice(0, 300),
      status: JSON.stringify(status.value || '').slice(0, 200) };
  });
  await attempt('八系统', '关闭行为选择action参数', async () => {
    const r = await ipcRaw('window_close_choice', { action: 'ask', remember: false });
    const tray = await ipcRaw('tray_info');
    return { ok: r.ok, err: r.error || null, tray: JSON.stringify(tray.value || '').slice(0, 200) };
  });
  await attempt('三对话', '消息回退入口DOM全搜', async () => {
    const s = await ev(`(() => {
      const all = [...document.querySelectorAll('button,[title],[aria-label]')].map((b)=>(b.title||b.getAttribute('aria-label')||b.innerText||'').trim()).filter(Boolean);
      return { rollback: all.filter((t)=>/回退|撤回|重新编辑/.test(t)), copy: all.filter((t)=>/复制/.test(t)).length, edit: all.filter((t)=>/编辑/.test(t)).length };
    })()`);
    return s;
  });
  await attempt('三对话', 'Superpowers指令注入检查(mock日志)', async () => {
    const log = fs.existsSync('D:\\Temp\\opencode\\final-mock2.jsonl') ? fs.readFileSync('D:\\Temp\\opencode\\final-mock2.jsonl', 'utf8') : '';
    return { bytes: log.length, hasSuperpowersZh: /Superpowers/.test(log), sample: log.slice(0, 300) };
  });

  fs.writeFileSync(RESULT, JSON.stringify({ total: results.length, pass: results.filter((r) => r.status === 'pass').length, fail: results.filter((r) => r.status === 'fail').length, results }, null, 2));
  console.log('FINAL_GUI3_DONE');
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); try { fs.writeFileSync(RESULT, JSON.stringify({ fatal: String(e), results }, null, 2)); } catch (_) {} killApps(); process.exit(1); });
