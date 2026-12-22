'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-t18c-b23real';
const PROJECT = 'D:\\Temp\\opencode\\t18c-b23real-project';
const PORT = '9396';
const OUT = 'D:\\Temp\\opencode\\t18c-b23real-result.json';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
function check(name, truth, detail) { if (!truth) throw new Error(name + ' :: ' + JSON.stringify(detail)); checks.push({ name, ok: true, detail }); console.log('PASS ' + name); }
function finish(ok, error) { try { fs.writeFileSync(OUT, JSON.stringify({ ok, error, checks }, null, 2)); } catch (e) {} try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {} process.exit(ok ? 0 : 1); }
function getJson(url) { return new Promise((res, rej) => { const q = http.get(url, { timeout: 5000 }, (r) => { let d = ''; r.on('data', (c) => d += c); r.on('end', () => { try { res(JSON.parse(d)); } catch (e) { rej(e); } }); }); q.on('timeout', () => q.destroy(new Error('timeout'))); q.on('error', rej); }); }
async function waitPage() { for (let i = 0; i < 300; i++) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); const p = pages.find((x) => x.type === 'page'); if (p) return p; } catch (e) {} await sleep(400); } throw new Error('page not ready'); }
(async () => {
  fs.rmSync(PROJECT, { recursive: true, force: true }); fs.mkdirSync(PROJECT, { recursive: true });
  fs.writeFileSync(path.join(PROJECT, 'README.md'), '# Real Team Probe\n', 'utf8');
  fs.rmSync(DATA, { recursive: true, force: true }); fs.mkdirSync(DATA, { recursive: true });
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) { /* none */ }
  const proc = spawn(EXE, [], { cwd: PROJECT, detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' } });
  proc.unref();
  const info = await waitPage();
  const ws = new WebSocket(info.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let id = 0; const pending = new Map();
  ws.onmessage = (e) => { const m = JSON.parse(e.data); if (m.id && pending.has(m.id)) { const q = pending.get(m.id); pending.delete(m.id); m.error ? q.reject(new Error(JSON.stringify(m.error))) : q.resolve(m.result); } };
  const send = (method, params = {}) => new Promise((res, rej) => { const i = ++id; pending.set(i, { resolve: res, reject: rej }); ws.send(JSON.stringify({ id: i, method, params })); });
  await send('Runtime.enable');
  const ev = async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text); return r.result.value; };
  for (let i = 0; i < 300; i++) { if (await ev('!!(window.__TAURI__ && window.__t18)').catch(() => false)) break; await sleep(300); }
  await ev(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
  const ipc = async (cmd, args = {}) => ev(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((v)=>({ok:true,value:v})).catch((e)=>({ok:false,error:String(e)}))`);
  const ok = async (cmd, args = {}) => { const r = await ipc(cmd, args); if (!r.ok) throw new Error(cmd + ': ' + r.error); return r.value; };
  const prefs = await ok('preferences_get'); prefs.agent_team = true; prefs.agent_economy = false; await ok('preferences_set', { value: prefs });
  const catalog = await ok('model_catalog');
  const channel = (catalog.channels || []).find((c) => c.usable && c.models && c.models.length && c.models[0].model_id);
  if (!channel) throw new Error('no usable real channel');
  const model = channel.models[0].model_id;
  console.log('channel', channel.id, model);
  await ok('new_task');
  const submit = await ok('submit_task', { message: '请分别创建 team-a.md 和 team-b.md 两个文件：team-a.md 写产品说明，team-b.md 写测试计划，然后对比两个文件的差异并总结。', channelId: channel.id, model, reasoningEffort: null, permissionMode: 'full_access', attachments: [], expertId: 'general', skillIds: [], connectorIds: null, libraryItemIds: [], startNew: true, taskId: null, projectId: null });
  const taskId = submit.current_task_id;
  let task; let snapshot;
  for (let i = 0; i < 900; i++) { await sleep(500); snapshot = await ok('session_state'); task = (snapshot.tasks || []).find((t) => t.id === taskId); if (task && ['done', 'failed', 'stopped'].includes(task.state)) break; }
  check('real model team task state', task && task.state === 'done', { state: task && task.state, messages: (snapshot.messages || []).map((m) => m.text.slice(0, 160)) });
  const runs = await ok('orchestration_run_list');
  const run = runs.find((r) => r.goal && r.goal.includes('team-a.md'));
  check('real model team run done', !!run && run.state === 'done', run);
  let detail = null;
  if (run) detail = await ok('orchestration_run_get', { runId: run.id });
  check('real model run summary present', detail && detail.summary && detail.summary.report.length > 20, detail && detail.summary);
  const worktrees = detail ? detail.tasks.map((t) => t.worktree_path).filter(Boolean) : [];
  const a = worktrees.find((dir) => fs.existsSync(path.join(dir, 'team-a.md')));
  const b = worktrees.find((dir) => fs.existsSync(path.join(dir, 'team-b.md')));
  check('real model products on disk', !!a && !!b && fs.statSync(path.join(a, 'team-a.md')).size > 20 && fs.statSync(path.join(b, 'team-b.md')).size > 20, { worktrees });
  finish(true, null);
})().catch((e) => { console.error(e); finish(false, String(e && e.message || e)); });