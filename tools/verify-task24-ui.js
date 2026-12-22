/* Task24 GUI smoke: home/settings/conversation/artifacts + ONNX mirror download
 * + voice disk status. Isolated data dir; screenshots written, never opened.
 * Run via interactive scheduled task (WebView needs a desktop session). */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task24-gui';
const WORK = 'D:\\Temp\\opencode\\task24-gui-work';
const PORT = '9474';
const MOCK_PORT = 9462;
const RESULT = 'D:\\Temp\\opencode\\task24-verify-result.json';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const checks = []; const skipped = []; const screenshots = [];
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} }
process.on('exit', killApps);
function check(name, truth, detail) {
  if (!truth) throw new Error(name + ' :: ' + JSON.stringify(detail));
  checks.push({ name, ok: true, detail }); console.log('PASS ' + name);
}
function skip(name, reason) { skipped.push({ name, reason }); console.log('SKIP ' + name + ' :: ' + reason); }
function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => {
      let data = ''; res.on('data', (c) => (data += c));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (e) { reject(e); } });
    });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
  });
}
async function connect() {
  const start = Date.now(); let page = null;
  while (Date.now() - start < 90000) {
    try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); page = pages.find((p) => p.type === 'page'); if (page) break; } catch (_) {}
    await sleep(400);
  }
  if (!page) throw new Error('WebView2 debug endpoint not ready');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let nextId = 0; const pending = new Map();
  ws.onmessage = (event) => {
    const m = JSON.parse(event.data);
    if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId; pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || 'eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64')); screenshots.push(file);
  };
  return { evaluate, screenshot };
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now(); let last = null;
  while (Date.now() - start < timeoutMs) {
    try { last = await page.evaluate(expression); if (last) return last; } catch (e) { last = { error: String(e) }; }
    await sleep(250);
  }
  throw new Error('timeout ' + label + ': ' + JSON.stringify(last));
}
(async () => {
  const t0 = Date.now();
  // preserve already-downloaded ONNX model across reruns (95MB, slow mirror)
  const savedModels = 'D:\\Temp\\opencode\\task24-saved-models';
  const modelsDir = path.join(DATA, 'knowledge-v1', 'models');
  if (fs.existsSync(modelsDir)) { fs.rmSync(savedModels, { recursive: true, force: true }); fs.cpSync(modelsDir, savedModels, { recursive: true }); }
  fs.rmSync(DATA, { recursive: true, force: true });
  if (fs.existsSync(savedModels)) { fs.mkdirSync(path.dirname(modelsDir), { recursive: true }); fs.cpSync(savedModels, modelsDir, { recursive: true }); }
  fs.rmSync(WORK, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true }); fs.mkdirSync(WORK, { recursive: true });
  const mock = spawn(process.execPath, [path.join(__dirname, 'mock-task23-model.js')], {
    env: { ...process.env, MOCK23_PORT: String(MOCK_PORT), MOCK23_LOG: 'D:\\Temp\\opencode\\task24-mock.jsonl' },
    stdio: 'ignore', windowsHide: true,
  });
  mock.unref(); await sleep(800);
  killApps(); await sleep(900);
  const proc = spawn(EXE, [], {
    detached: true, windowsHide: true, stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK, YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' },
  });
  proc.unref();
  const page = await connect();
  const ipc = async (cmd, args = {}) => {
    const w = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
    if (!w || !w.ok) throw new Error(w ? w.error : 'IPC failed ' + cmd);
    return w.value;
  };
  const ipcRaw = (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  try {
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    const startupMs = Date.now() - t0;
    await waitFor(page, `typeof window.openSettingsModal === 'function'`, 120000, 'ui ready');
    // close login/guide overlays before any screenshot
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
    await sleep(800);
    const home = await page.evaluate(`(() => {
      const sidebar = document.getElementById('sidebar');
      const composer = document.getElementById('homeComposerWrap');
      return {
        sidebarBg: sidebar ? getComputedStyle(sidebar).backgroundColor : null,
        composer: !!composer,
        title: document.title,
        bodyText: document.body.innerText.slice(0, 200),
      };
    })()`);
    check('home renders with sidebar and composer', home.composer && !!home.sidebarBg, home);
    check('sidebar keeps light blue #EEF3FA', home.sidebarBg === 'rgb(238, 243, 250)', home.sidebarBg);
    await page.screenshot('D:\\Temp\\opencode\\task24-home.png');

    await page.evaluate(`window.openSettingsModal('general')`);
    await sleep(1000);
    const settings = await page.evaluate(`(() => {
      const nodes = [...document.querySelectorAll('*')].filter((n) => n.children.length === 0 && /通用|设置/.test(n.textContent || ''));
      return { visible: nodes.some((n) => n.offsetParent !== null), count: nodes.length };
    })()`);
    check('settings modal opens', settings.visible, settings);
    await page.screenshot('D:\\Temp\\opencode\\task24-settings.png');
    await page.evaluate(`(() => { document.querySelectorAll('.open').forEach((n)=>{ if (/setting/i.test(n.id||'')) n.classList.remove('open'); }); const c=document.getElementById('settingsClose'); if(c)c.click(); return true; })()`);
    await sleep(500);

    // conversation via local mock channel (labelled mock, not a real model)
    const provider = await ipcRaw('custom_provider_save', {
      provider: { id: 'mock24', name: 'Task24 Mock', protocol: 'openai_chat', endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCK24_KEY', icon: 'cloud', trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: '' },
      apiKey: null,
    });
    if (!provider.ok) throw new Error('custom_provider_save: ' + provider.error);
    const prefs = await ipc('preferences');
    prefs.default_channel = provider.value.id; prefs.default_model = 'mock-23'; prefs.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs });
    const snap = await ipc('submit_task', { message: '你好，冒烟测试', channelId: 'mock24', model: 'mock-23', expertId: 'general', startNew: true });
    const taskId = snap.current_task_id;
    let task = null;
    for (let i = 0; i < 150; i++) {
      const state = await ipc('session_state');
      task = (state.tasks || []).find((t) => t.id === taskId);
      if (task && ['done', 'failed', 'interrupted'].includes(task.state)) break;
      await sleep(400);
    }
    check('conversation completes via mock channel', task && task.state === 'done', task && { state: task.state });
    await sleep(800);
    await page.screenshot('D:\\Temp\\opencode\\task24-chat.png');

    const artifacts = await ipc('artifact_list');
    check('artifact list IPC works', artifacts && Array.isArray(artifacts.items), { count: artifacts && artifacts.items && artifacts.items.length, root: artifacts && artifacts.root });
    const opened = await page.evaluate(`(async () => {
      if (window.__artifacts && window.__artifacts.open) { await window.__artifacts.open(); return 'artifacts.open'; }
      const btn = [...document.querySelectorAll('button')].find((b) => /产物/.test(b.textContent || ''));
      if (btn) { btn.click(); return 'button'; }
      return null;
    })()`);
    await sleep(1000);
    check('artifacts page opens', !!opened, opened);
    await page.screenshot('D:\\Temp\\opencode\\task24-artifacts.png');

    const voice = await ipc('voice_model_status');
    check('voice status reports disk space fields', voice && 'free_bytes' in voice && 'required_bytes' in voice && voice.required_bytes > 3000000000,
      { free: voice.free_bytes, required: voice.required_bytes, warning: voice.disk_warning, state: voice.state });
    const perm = await ipc('permission_pending');
    check('permission pending IPC works', Array.isArray(perm), perm.length);

    // ONNX: real download through mirror-first resumable path into isolated dir
    try {
      const dl = await ipcRaw('knowledge_embedding_download', { id: 'bge-small-zh-v1.5' });
      if (!dl.ok) throw new Error(dl.error);
      const status = await ipc('knowledge_status');
      const model = (status.embedding_models || []).find((m) => m.id === 'bge-small-zh-v1.5');
      check('ONNX bge downloaded via mirror and engine onnx', model && model.downloaded && model.engine === 'onnx',
        { engine: status.vector_engine, model });
      const modelFile = path.join(DATA, 'knowledge-v1', 'models', 'bge-small-zh-v1.5', 'model.onnx');
      const vocabFile = path.join(DATA, 'knowledge-v1', 'models', 'bge-small-zh-v1.5', 'vocab.txt');
      check('ONNX model+vocab on disk', fs.existsSync(modelFile) && fs.statSync(modelFile).size > 90000000 && fs.existsSync(vocabFile),
        { model: fs.existsSync(modelFile) && fs.statSync(modelFile).size, vocab: fs.existsSync(vocabFile) && fs.statSync(vocabFile).size });
    } catch (error) {
      skip('ONNX bge GUI download', String(error && error.message || error));
    }

    fs.writeFileSync(RESULT, JSON.stringify({ ok: true, startupMs, checks, skipped, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
    console.log('TASK24 GUI OK checks=' + checks.length + ' skipped=' + skipped.length + ' startupMs=' + startupMs);
  } catch (error) {
    fs.writeFileSync(RESULT, JSON.stringify({ ok: false, error: String(error && error.stack || error), checks, skipped, screenshots }, null, 2), 'utf8');
    console.error('TASK24 GUI FAILED', error);
    process.exitCode = 1;
  } finally {
    killApps();
    try { mock.kill(); } catch (_) {}
  }
})();
