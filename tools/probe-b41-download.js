'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-t18c-b41dl';
const PORT = '9397';
const OUT = 'D:\\Temp\\opencode\\t18c-b41dl-result.json';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const checks = [];
function check(name, truth, detail) { if (!truth) throw new Error(name + ' :: ' + JSON.stringify(detail)); checks.push({ name, ok: true, detail }); console.log('PASS ' + name); }
function finish(ok, error) { try { fs.writeFileSync(OUT, JSON.stringify({ ok, error, checks }, null, 2)); } catch (e) {} try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {} process.exit(ok ? 0 : 1); }
function getJson(url) { return new Promise((res, rej) => { const q = http.get(url, { timeout: 5000 }, (r) => { let d = ''; r.on('data', (c) => d += c); r.on('end', () => { try { res(JSON.parse(d)); } catch (e) { rej(e); } }); }); q.on('timeout', () => q.destroy(new Error('timeout'))); q.on('error', rej); }); }
function sha(file) { return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex'); }
async function waitPage() { for (let i = 0; i < 300; i++) { try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); const p = pages.find((x) => x.type === 'page'); if (p) return p; } catch (e) {} await sleep(400); } throw new Error('page not ready'); }
(async () => {
  fs.rmSync(DATA, { recursive: true, force: true }); fs.mkdirSync(DATA, { recursive: true });
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) {}
  const proc = spawn(EXE, [], { detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1', NO_PROXY: '127.0.0.1,localhost' } });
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
  let status = await ok('voice_model_status');
  check('production manifest starts not downloaded', status.state === 'not_downloaded' && !status.ready, status);
  check('production package size is disclosed before download', status.total_bytes === 3552406272 && /3\.31 GB/.test(status.size_label), { total_bytes: status.total_bytes, size_label: status.size_label });
  await ok('voice_model_download');
  let reached = false;
  for (let i = 0; i < 240; i++) {
    await sleep(500);
    status = await ok('voice_model_status');
    if (status.downloaded_bytes > 8 * 1024 * 1024 || status.percent > 1) { reached = true; break; }
    if (status.state === 'failed') throw new Error('download failed: ' + status.error);
  }
  check('production download starts and transfers real bytes', reached, status);
  status = await ok('voice_model_cancel');
  check('cancel keeps a resumable partial file', status.state !== 'ready' && status.downloaded_bytes > 0, status);
  const parts = [];
  for (const file of status.files) { const part = path.join(DATA, 'voice-models', file.file_name + '.part'); if (fs.existsSync(part) && fs.statSync(part).size > 0) parts.push({ file: file.file_name, bytes: fs.statSync(part).size }); }
  check('real .part file exists after cancel', parts.length > 0, parts);
  const before = status.downloaded_bytes;
  await ok('voice_model_download');
  let ready = null;
  for (let i = 0; i < 3600; i++) {
    await sleep(500);
    status = await ok('voice_model_status');
    if (status.ready || status.state === 'failed') { ready = status; break; }
    if (i % 120 === 0) console.log('progress', status.state, status.percent, status.downloaded_bytes);
  }
  check('resume continues the same component to ready', !!ready && ready.ready && ready.downloaded_bytes >= before, ready);
  check('downloaded production files match declared sizes and SHA256', ready.files.every((file) => { const p = path.join(DATA, 'voice-models', file.file_name); return fs.existsSync(p) && fs.statSync(p).size === file.size; }) && ready.files[0] && sha(path.join(DATA, 'voice-models', ready.files[0].file_name)) === '0113177abd11303503bf0b705e1613ec5f0a8508cc74a7dfd0f99312b962a962' && sha(path.join(DATA, 'voice-models', ready.files[1].file_name)) === '5bde898488ad635ff55d24da53543768fa33d5e5cdc538ce190e5ef831038e85', ready.files);
  const total = ready.total_bytes;
  const deleted = await ok('voice_model_delete');
  const remaining = fs.existsSync(path.join(DATA, 'voice-models')) ? fs.readdirSync(path.join(DATA, 'voice-models')).filter((name) => name.endsWith('.gguf') || name.endsWith('.part')) : [];
  check('delete releases all production model bytes', deleted.state === 'not_downloaded' && remaining.length === 0 && total === 3552406272, { deleted, remaining, total });
  finish(true, null);
})().catch((e) => { console.error(e); finish(false, String(e && e.message || e)); });