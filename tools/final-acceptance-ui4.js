/* FINAL round 4 */
'use strict';
const fs = require('fs'); const http = require('http'); const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final-gui2';
const WORK = 'D:\\Temp\\opencode\\final-gui2-work';
const SHOTS = 'D:\\Temp\\opencode\\final-acceptance-shots';
const PORT = '9493'; const RESULT = 'D:\\Temp\\opencode\\final-acceptance-result4.json';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function record(s, n, st, d) { results.push({ section: s, name: n, status: st, detail: d }); console.log(st.toUpperCase(), s, n, JSON.stringify(d).slice(0, 400)); }
async function attempt(s, n, fn) { try { const d = await fn(); record(s, n, 'pass', d); return d; } catch (e) { record(s, n, 'fail', String(e.message || e).slice(0, 600)); return null; } }
const assert = (c, m) => { if (!c) throw new Error(m || 'assert'); };
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} }
function getJson(url) { return new Promise((resolve, reject) => { const req = http.get(url, { timeout: 5000 }, (res) => { let d = ''; res.on('data', (c) => (d += c)); res.on('end', () => { try { resolve(JSON.parse(d)); } catch (e) { reject(e); } }); }); req.on('timeout', () => req.destroy(new Error('t'))); req.on('error', reject); }); }
async function connect() {
  const start = Date.now(); let page = null;
  while (Date.now() - start < 90000) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); page = pages.find((p) => p.type === 'page'); if (page) break; } catch (_) {} await sleep(400); }
  if (!page) throw new Error('no endpoint');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let id = 0; const pending = new Map();
  ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const i = ++id; pending.set(i, { resolve, reject }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error((r.exceptionDetails.exception || {}).description || 'eval'); return r.result.value; };
  const screenshot = async (f) => { const s = await send('Page.captureScreenshot', { format: 'png' }); fs.writeFileSync(f, Buffer.from(s.data, 'base64')); };
  return { evaluate, screenshot };
}
function launch() { const p = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK, YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' } }); p.unref(); return p; }
(async () => {
  killApps(); await sleep(1000); launch(); await sleep(6000);
  await attempt('八系统', '子进程命令行与窗口数', async () => {
    const out = execSync('powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \\"Name=\'yanban-desktop.exe\'\\" | Select-Object ProcessId,ParentProcessId,CommandLine | ConvertTo-Json"', { encoding: 'utf8' });
    launch(); await sleep(5000);
    const out2 = execSync('powershell -NoProfile -Command "(Get-Process yanban-desktop -ErrorAction SilentlyContinue | Where-Object {$_.MainWindowTitle}).Count"', { encoding: 'utf8' });
    return { procs: out.slice(0, 600), windowedCount: out2.trim() };
  });
  const page = await connect();
  const ipc = async (cmd, args = {}) => { const w = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`); if (!w.ok) throw new Error(w.error); return w.value; };
  const ipcRaw = (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  await sleep(2500);
  await page.evaluate(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((i)=>{const n=document.getElementById(i); if(n)n.classList.remove('open');}); return true; })()`);

  let ch = null, model = null, effort = null;
  await attempt('四模型', '真实通道思考等级清单', async () => {
    const reg = await ipc('model_registry');
    const out = [];
    for (const c of reg.channels || []) {
      for (const m of c.models || []) {
        if ((m.efforts || []).length) out.push({ ch: c.id, model: m.id, efforts: m.efforts.map((e) => e.value || e), def: m.default_effort });
      }
    }
    const pick = out.find((x) => x.ch === 'magpie') || out[0];
    assert(pick, 'no channel with efforts');
    ch = pick.ch; model = pick.model; effort = pick.def || pick.efforts[0];
    return { pick, totalWithEfforts: out.length };
  });
  async function runReal(message, timeoutMs) {
    const prefs = await ipc('preferences');
    prefs.default_channel = ch; prefs.default_model = model; prefs.default_effort = effort;
    await ipc('save_preferences', { value: prefs });
    const snap = await ipc('submit_task', { message, channelId: ch, model, expertId: 'general', startNew: true });
    const taskId = snap.current_task_id; const start = Date.now(); let task = null;
    while (Date.now() - start < timeoutMs) { const st = await ipc('session_state'); task = (st.tasks || []).find((t) => t.id === taskId); if (task && ['done', 'failed'].includes(task.state)) break; await sleep(800); }
    return task;
  }
  if (ch) {
    await attempt('三对话', '真实模型对话完成(正确思考等级)', async () => {
      const task = await runReal('只回复两个字：收到', 180000);
      assert(task && task.state === 'done', 'state=' + (task && task.state));
      await page.screenshot(path.join(SHOTS, '16-real-conversation.png'));
      return { ch, model, effort, state: task.state };
    });
    await attempt('十产物', '真实模型调artifact_save', async () => {
      const before = await ipc('artifact_list');
      const task = await runReal('请使用 artifact_save 工具创建一个标题为「验收真实产物」的文档产物，内容写一句话：地下水氟验收。必须真的调用工具，不要只文字回复。', 240000);
      const after = await ipc('artifact_list');
      return { state: task && task.state, before: (before.items || []).length, after: (after.items || []).length, titles: (after.items || []).map((i) => i.title) };
    });
  }
  await attempt('三对话', '消息悬停操作行(复制/回退/编辑)', async () => {
    const s = await page.evaluate(`(async () => {
      const msgs = document.querySelectorAll('[class*="msg"],[class*="message"]');
      for (const m of msgs) { m.dispatchEvent(new MouseEvent('mouseover', { bubbles: true })); }
      await new Promise(r=>setTimeout(r,800));
      const all = [...document.querySelectorAll('button,[title],[aria-label]')].map((b)=>(b.title||b.getAttribute('aria-label')||b.innerText||'').trim()).filter(Boolean);
      return { msgCount: msgs.length, rollback: all.filter((t)=>/回退/.test(t)), copy: all.filter((t)=>/复制/.test(t)).length, edit: all.filter((t)=>/编辑/.test(t)).length };
    })()`);
    await page.screenshot(path.join(SHOTS, '17-message-ops.png'));
    return s;
  });
  await attempt('五生态', 'Superpowers技能启用状态', async () => {
    const lib = await ipcRaw('skill_library');
    const text = JSON.stringify(lib.value || '');
    const idx = text.toLowerCase().indexOf('superpower');
    return { ok: lib.ok, sample: idx >= 0 ? text.slice(Math.max(0, idx - 100), idx + 300) : 'not found' };
  });
  await attempt('八系统', '关闭行为tray/quit参数+记住', async () => {
    const r = await ipcRaw('window_close_choice', { action: 'tray', remember: true });
    const prefs = await ipc('preferences');
    return { ok: r.ok, err: r.error || null, closeBehavior: prefs.close_behavior };
  });
  fs.writeFileSync(RESULT, JSON.stringify({ total: results.length, pass: results.filter((r) => r.status === 'pass').length, fail: results.filter((r) => r.status === 'fail').length, results }, null, 2));
  console.log('FINAL_GUI4_DONE');
  killApps(); process.exit(0);
})().catch((e) => { console.error('FATAL', e); try { fs.writeFileSync(RESULT, JSON.stringify({ fatal: String(e), results }, null, 2)); } catch (_) {} killApps(); process.exit(1); });
