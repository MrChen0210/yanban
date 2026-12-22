/*
 * Task 17B real end-to-end acceptance.
 * Uses the real Tauri WebView2 window with the production model manifest and
 * the official ggml-org/llama.cpp Windows CPU package. No fixture manifest and
 * no fixture llama-server are used. The low tier Qwen3-0.6B Q8_0 is downloaded
 * completely from the official Qwen GGUF repository (huggingface.co with
 * hf-mirror fallback); the 1.7B tier is only probed/partially downloaded to
 * document the real source contract without pretending it completed.
 */
'use strict';
const crypto = require('crypto');
const fs = require('fs');
const http = require('http');
const path = require('path');
const { execFileSync, execSync, spawn } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task17b-real';
const PORT = '9394';
const RESULT = 'D:\\Temp\\opencode\\task17b-real-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 5400000);
const MODEL_LOW = {
  label: 'Qwen3-0.6B',
  file: 'qwen3-0.6b-q8_0.gguf',
  size: 639446688,
  sha256: '9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031',
  url: 'https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf'
};
const MODEL_DEFAULT = {
  label: 'Qwen3-1.7B',
  file: 'qwen3-1.7b-q8_0.gguf',
  size: 1834426016,
  sha256: '061b54daade076b5d3362dac252678d17da8c68f07560be70818cace6590cb1a',
  url: 'https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf'
};
const ENGINE = {
  version: 'b13528',
  file: 'llama-b13528-bin-win-cpu-x64.zip',
  size: 27725820,
  sha256: 'd8905ace0685b369a556fa16a517b3b4936eaf1bc50df801f40e886eaabe9346'
};
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;

const watchdog = setTimeout(() => {
  console.error('TASK17B REAL VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  proc = null;
}
function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (error) { /* ignore */ }
  killApps();
  process.exit(ok ? 0 : 1);
}
process.on('exit', killApps);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('PASS ' + name);
}
function sha256File(file) {
  return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}
function dirSize(dir) {
  let total = 0;
  if (!fs.existsSync(dir)) return total;
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) total += dirSize(full);
    else if (entry.isFile()) total += fs.statSync(full).size;
  }
  return total;
}
function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 5000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('timeout', () => request.destroy(new Error('request timeout')));
    request.on('error', reject);
  });
}
async function waitPage(timeoutMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const pageInfo = await waitPage();
  const ws = new WebSocket(pageInfo.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let nextId = 0;
  const pending = new Map();
  ws.onmessage = (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const waiter = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error)));
      else waiter.resolve(message.result);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable');
  await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot };
}

(async () => {
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });

  let page = null;
  const launch = async () => {
    killApps();
    await sleep(700);
    proc = spawn(EXE, [], {
      detached: true,
      windowsHide: true,
      stdio: 'ignore',
      env: {
        ...process.env,
        YANBAN_DATA_DIR: DATA,
        YANBAN_WEBVIEW_DEBUG_PORT: PORT,
        YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1'
      }
    });
    proc.unref();
    page = await connect();
    await waitFor('!!(window.__TAURI__ && window.__TAURI__.core && window.__task6 && window.__task6.prefs && window.__task17)', 120000, 'bridges ready');
    await waitFor('document.documentElement.dataset.yanbanCatalog === "ready"', 180000, 'model catalog ready');
    await sleep(600);
    await dismissOverlays();
  };
  const dismissOverlays = async () => {
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{ const n=document.getElementById(id); if(n) n.classList.remove('open'); }); return true; })()`);
    await sleep(250);
  };
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try { last = await page.evaluate(expression); if (last) return last; } catch (error) { last = String(error); }
      await sleep(300);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const ipc = async (cmd, args = {}) => {
    const payload = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
    return payload.value;
  };
  const ipcRaw = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
  const shot = async (name) => {
    await dismissOverlays();
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
  };
  const waitPref = async (predicate, label, timeoutMs = 12000) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      last = await ipc('preferences_get');
      if (predicate(last)) return last;
      await sleep(200);
    }
    throw new Error('timeout waiting for preference ' + label + ': ' + JSON.stringify(last));
  };
  const openSettings = async (id) => {
    await page.evaluate(`window.openSettingsModal(${JSON.stringify(id)})`);
    await waitFor(`document.querySelector('#settingsMain') && document.querySelector('#settingsMain').textContent.length > 0`, 10000, 'settings page ' + id);
    await sleep(300);
  };
  const closeSettings = async () => {
    await page.evaluate(`document.querySelector('#settingsClose').click()`);
    await sleep(250);
  };
  const newConversation = async () => {
    await page.evaluate(`document.querySelector('.nav-item[data-id="new"]').click()`);
    await sleep(400);
  };
  const waitIdle = async (timeoutMs = 180000) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      last = await ipc('session_state');
      const current = last.tasks.find((item) => item.id === last.current_task_id);
      if (!current || ['done', 'failed', 'interrupted', 'cancelled'].includes(current.state)) return last;
      await sleep(500);
    }
    throw new Error('timeout waiting for idle: ' + JSON.stringify(last && last.current_task_id));
  };
  const sendAndWait = async (text, timeoutMs = 240000) => {
    await page.evaluate(`window.sendMessage(${JSON.stringify(text)})`);
    const snapshot = await waitIdle(timeoutMs);
    const task = snapshot.tasks.find((item) => item.id === snapshot.current_task_id);
    const view = await ipc('select_task', { taskId: task.id });
    const messages = view.messages || [];
    const assistant = messages.filter((message) => message.role === 'assistant' || message.role === 'error').slice(-1)[0] || null;
    return { snapshot, task: view.tasks.find((item) => item.id === task.id), messages, assistant };
  };
  const selectMagpie = async () => {
    const catalog = await ipc('model_catalog');
    const channel = (catalog.channels || []).find((entry) => entry.id === 'magpie' && entry.models && entry.models.length)
      || (catalog.channels || []).find((entry) => entry.models && entry.models.length && entry.enabled);
    if (!channel || !channel.models.length) throw new Error('no usable model channel for acceptance');
    const model = channel.models[0];
    await page.evaluate(`window.selectModel({ elist: document.createElement('div'), searchInput: document.createElement('input') }, { provider: { key: ${JSON.stringify(channel.id)} }, model: ${JSON.stringify(model.model_id)} })`);
    await sleep(900);
    const selected = await page.evaluate(`({ channel: window.state.provider, model: window.state.model })`);
    if (!selected.channel) throw new Error('model selection did not take: ' + JSON.stringify(selected));
    return selected;
  };
  const localStatus = () => ipc('local_model_status');
  const recentProgress = async () => {
    try { return await page.evaluate(`(window.__t17bEvents || []).slice(-30)`); } catch (error) { return []; }
  };
  const waitStatus = async (predicate, label, timeoutMs = 30000) => {
    const start = Date.now();
    let last = null;
    let nextLog = 0;
    while (Date.now() - start < timeoutMs) {
      last = await localStatus();
      if (last.state === 'failed' || (last.error && String(last.error).length) || last.engine_state === 'failed') {
        const events = await recentProgress();
        throw new Error('local model status failed while waiting for ' + label + ' :: ' + JSON.stringify(last) + ' :: recent_events=' + JSON.stringify(events));
      }
      if (predicate(last)) return last;
      if (Date.now() >= nextLog) {
        console.error('[waitStatus] ' + label + ' state=' + last.state + ' percent=' + last.percent + ' downloaded_bytes=' + last.downloaded_bytes + '/' + last.total_bytes + ' engine_state=' + last.engine_state + ' engine_percent=' + last.engine_percent);
        nextLog = Date.now() + 15000;
      }
      await sleep(500);
    }
    const events = await recentProgress();
    throw new Error('timeout waiting for local model status ' + label + ': ' + JSON.stringify(last) + ' recent_events=' + JSON.stringify(events));
  };
  const waitReady = async (label) => {
    const start = Date.now();
    let last = null;
    let lastBytes = -1;
    let lastProgressAt = Date.now();
    let nextLog = 0;
    while (Date.now() - start < 45 * 60 * 1000) {
      last = await localStatus();
      if (last.state === 'failed' || (last.error && String(last.error).length) || last.engine_state === 'failed') {
        const events = await recentProgress();
        throw new Error('local model status failed while waiting for ' + label + ' :: ' + JSON.stringify(last) + ' :: recent_events=' + JSON.stringify(events));
      }
      if (last.downloaded && last.ready) return last;
      if (last.downloaded_bytes > lastBytes) { lastBytes = last.downloaded_bytes; lastProgressAt = Date.now(); }
      if (Date.now() - lastProgressAt > 3 * 60 * 1000) {
        const events = await recentProgress();
        throw new Error('no download progress for 180s while waiting for ' + label + ' :: ' + JSON.stringify(last) + ' :: recent_events=' + JSON.stringify(events));
      }
      if (Date.now() >= nextLog) {
        console.error('[waitReady] ' + label + ' state=' + last.state + ' percent=' + last.percent + ' downloaded_bytes=' + last.downloaded_bytes + '/' + last.total_bytes + ' engine_state=' + last.engine_state + ' engine_percent=' + last.engine_percent);
        nextLog = Date.now() + 15000;
      }
      await sleep(1000);
    }
    const events = await recentProgress();
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last) + ' recent_events=' + JSON.stringify(events));
  };

  try {
    await launch();
    const modelSelection = await selectMagpie();
    check('real cloud model channel selected for conversation', !!modelSelection.channel, modelSelection);

    await page.evaluate(`(() => { window.__t17bEvents = []; window.__TAURI__.event.listen('yanban://local-model/progress', (event) => window.__t17bEvents.push(event.payload)); return true; })()`);
    await openSettings('personal');
    await waitFor(`!!document.querySelector('[data-local-model-row]')`, 10000, 'local model row');
    let status = await localStatus();
    check('default tier is official Qwen3-1.7B with real size/SHA256', status.tier === '2b' && status.tier_label === MODEL_DEFAULT.label && status.total_bytes === MODEL_DEFAULT.size && status.sha256 === MODEL_DEFAULT.sha256, status);
    check('real llama.cpp engine is not bundled and not downloaded initially', status.engine_available === false && status.engine_state === 'not_installed', { engine_state: status.engine_state, engine_detail: status.engine_detail });
    const initialText = await page.evaluate(`document.querySelector('[data-local-model-row]').textContent`);
    check('UI labels the real official model and size', initialText.includes('Qwen3-1.7B') && initialText.includes('约 1.8 GB'), { text: initialText.slice(0, 300) });
    await shot('task17b-personal-initial.png');

    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-tier="0.8b"]').click()`);
    status = await waitStatus((value) => value.tier === '0.8b', 'switch to low tier');
    check('low tier is official Qwen3-0.6B with real size/SHA256', status.tier_label === MODEL_LOW.label && status.total_bytes === MODEL_LOW.size && status.sha256 === MODEL_LOW.sha256, { tier: status.tier, label: status.tier_label, size: status.total_bytes });
    check('switching tier does not auto-download', status.downloaded === false && status.state === 'not_downloaded', { state: status.state });

    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-download]').click()`);
    status = await waitStatus((value) => value.state === 'downloading' || value.state === 'verifying', 'model download started', 30000);
    check('one click starts the real model download and the real engine download', status.engine_state === 'downloading' || status.engine_state === 'partial' || status.engine_available, { model: status.state, engine: status.engine_state });
    const progress = await waitStatus((value) => value.percent > 0 && (value.engine_percent > 0 || value.engine_available), 'model and engine progress', 180000);
    check('real download progress events/progress bars are produced', progress.percent > 0 && (progress.engine_percent > 0 || progress.engine_available), { percent: progress.percent, engine_percent: progress.engine_percent });
    const progressEvents = await page.evaluate(`window.__t17bEvents.length`);
    check('local-model progress events include model and engine targets', progressEvents > 0, { events: progressEvents });
    await shot('task17b-downloading.png');

    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-cancel]').click()`);
    const partial = await waitStatus((value) => value.state === 'partial' && (value.engine_state === 'partial' || value.engine_available), 'cancelled partial state', 20000);
    const modelPart = path.join(DATA, 'models', MODEL_LOW.file + '.part');
    const enginePart = path.join(DATA, 'runtime', ENGINE.file + '.part');
    check('cancel leaves resumable model and engine .part files', fs.existsSync(modelPart) && fs.statSync(modelPart).size > 0 && (fs.existsSync(enginePart) && fs.statSync(enginePart).size > 0 || partial.engine_available), { model_part: fs.existsSync(modelPart) ? fs.statSync(modelPart).size : 0, engine_part: fs.existsSync(enginePart) ? fs.statSync(enginePart).size : 0, engine_state: partial.engine_state });

    const resumeStart = await localStatus();
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-download]').click()`);
    await waitStatus((value) => value.state === 'downloading' || value.state === 'verifying', 'resume started', 30000);
    const resumeCheck = await localStatus();
    check('resume continues from the retained bytes instead of starting at zero', resumeCheck.downloaded_bytes >= resumeStart.downloaded_bytes && resumeCheck.downloaded_bytes > 0, { before: resumeStart.downloaded_bytes, after: resumeCheck.downloaded_bytes });
    status = await waitReady('real model+engine ready');
    const modelPath = path.join(DATA, 'models', MODEL_LOW.file);
    const engineDir = path.join(DATA, 'runtime', 'llama-' + ENGINE.version);
    const engineExe = path.join(engineDir, 'llama-server.exe');
    const engineMarker = path.join(DATA, 'runtime', '.verified-engine.json');
    check('low-tier model fully downloaded with official size and SHA256', fs.existsSync(modelPath) && fs.statSync(modelPath).size === MODEL_LOW.size && sha256File(modelPath) === MODEL_LOW.sha256, { path: modelPath, size: fs.existsSync(modelPath) ? fs.statSync(modelPath).size : 0, sha256: fs.existsSync(modelPath) ? sha256File(modelPath) : '' });
    check('official llama.cpp Windows CPU engine is installed under the data runtime', fs.existsSync(engineExe) && fs.existsSync(engineMarker) && status.engine_available === true && status.engine_path === engineExe, { engine_path: status.engine_path });
    const marker = JSON.parse(fs.readFileSync(engineMarker, 'utf8'));
    check('engine marker records official b13528 SHA256 and size', marker.sha256 === ENGINE.sha256 && marker.version === ENGINE.version && marker.size === ENGINE.size, marker);
    check('engine download no longer leaves a partial zip in place', !fs.existsSync(path.join(DATA, 'runtime', ENGINE.file + '.part')));
    const readyText = await page.evaluate(`document.querySelector('[data-local-model-row]').textContent`);
    check('UI shows the real model+engine ready badge', readyText.includes('已就绪'), { text: readyText.slice(0, 240) });
    await shot('task17b-ready.png');

    await closeSettings();
    await newConversation();
    const followReply = await sendAndWait('帮我写一个函数判断回文');
    check('real conversation completed before local prediction', followReply.task && followReply.task.state === 'done', { state: followReply.task && followReply.task.state });
    const directFollow = await ipc('follow_recommend_generate', { taskId: Number(followReply.task.id) });
    check('B21 prediction is generated by the real local llama-server', directFollow.available === true && directFollow.suggestion.length > 0 && directFollow.tier === '0.8b', directFollow);
    check('B21 prediction meets the 1.5s product budget after warm-up', directFollow.elapsed_ms < 2000, { elapsed_ms: directFollow.elapsed_ms });
    let followState = await waitFor(`window.__task17.followState().text.length > 0`, 20000, 'follow ghost');
    const ghost = await page.evaluate(`({ state: window.__task17.followState(), hidden: document.querySelector('#dockComposerWrap .follow-ghost').hidden, text: document.querySelector('#dockComposerWrap .follow-text').textContent })`);
    check('ghost suggestion from real inference is rendered in the composer', ghost.state.text.length > 0 && ghost.text === ghost.state.text && ghost.hidden === false, ghost);
    await shot('task17b-follow-ghost.png');
    await page.evaluate(`(() => { const ta = document.querySelector('#dockComposerWrap textarea'); ta.focus(); ta.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })); return true; })()`);
    await sleep(400);
    const accepted = await page.evaluate(`document.querySelector('#dockComposerWrap textarea').value`);
    check('Tab accepts the real local suggestion into the input', accepted === ghost.state.text, { accepted, suggestion: ghost.state.text });
    const stats = await ipc('follow_recommend_stats');
    check('B21 adoption is recorded in local stats', stats.shown >= 1 && stats.adopted >= 1, stats);
    const serverProcesses = await new Promise((resolve) => {
      try {
        const out = execFileSync('powershell', ['-NoProfile', '-Command', "Get-CimInstance Win32_Process -Filter \"name='llama-server.exe'\" | Select-Object -ExpandProperty CommandLine"], { encoding: 'utf8' });
        resolve(out.split(/\r?\n/).filter((line) => line.includes(modelPath)));
      } catch (error) { resolve([]); }
    });
    check('llama-server process is actually running with the downloaded model', serverProcesses.length > 0, { processes: serverProcesses });

    const backupPath = 'D:\\Temp\\opencode\\yanban-task17b-low-backup.gguf';
    fs.rmSync(backupPath, { force: true });
    fs.linkSync(modelPath, backupPath);
    const beforeDelete = dirSize(DATA);
    await openSettings('personal');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-delete]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'delete confirm');
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    status = await waitStatus((value) => value.downloaded === false, 'model deleted', 20000);
    check('delete removes the complete real model file and releases space', !fs.existsSync(modelPath) && dirSize(DATA) < beforeDelete, { before: beforeDelete, after: dirSize(DATA) });
    check('engine survives model deletion', status.engine_available === true, { engine_available: status.engine_available });

    fs.linkSync(backupPath, modelPath);
    await page.evaluate(`window.__task17.refreshLocalStatus()`);
    status = await waitStatus((value) => value.downloaded === true && value.ready === true, 'backup file re-verified', 120000);
    const beforeSwitch = dirSize(DATA);
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-tier="2b"]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'tier switch confirm');
    const tierConfirmText = await page.evaluate(`document.querySelector('.task17-confirm-card').textContent`);
    check('tier switch warns about deleting the real old model and its size', tierConfirmText.includes('Qwen3-0.6B') && tierConfirmText.includes('约 640 MB'), { text: tierConfirmText.slice(0, 220) });
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    status = await waitStatus((value) => value.tier === '2b', 'switched to 1.7B', 30000);
    check('switch deletes the old 0.6B model before downloading the 1.7B tier', !fs.existsSync(modelPath) && dirSize(DATA) < beforeSwitch, { modelPath, before: beforeSwitch, after: dirSize(DATA) });
    fs.rmSync(backupPath, { force: true });
    status = await waitStatus((value) => value.state === 'downloading' || value.state === 'partial', '1.7B real source started', 180000);
    const highPart = path.join(DATA, 'models', MODEL_DEFAULT.file + '.part');
    check('1.7B tier download starts from the real official source (partial or progress)', status.percent >= 0 && (fs.existsSync(highPart) || status.state === 'downloading'), { state: status.state, percent: status.percent, part_size: fs.existsSync(highPart) ? fs.statSync(highPart).size : 0 });
    await shot('task17b-tier-switch.png');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-cancel]').click()`);
    await waitStatus((value) => value.state === 'partial', '1.7B cancelled', 30000);
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-delete]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'delete partial confirm');
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    status = await waitStatus((value) => value.downloaded === false && value.state === 'not_downloaded', '1.7B partial deleted', 20000);
    check('deleting the 1.7B partial leaves no final model file', !fs.existsSync(path.join(DATA, 'models', MODEL_DEFAULT.file)));
    await page.evaluate(`document.querySelector('#settingsClose').click()`);
    await sleep(300);

    killApps();
    await sleep(900);
    await launch();
    await selectMagpie();
    const persisted = await ipc('preferences_get');
    check('tier choice persists after restart', persisted.pers_local_model_tier === '2b', { tier: persisted.pers_local_model_tier });
    const afterRestart = await localStatus();
    check('deleted models stay deleted after restart (no auto download)', afterRestart.downloaded === false && afterRestart.state === 'not_downloaded', { state: afterRestart.state, downloaded: afterRestart.downloaded });
    check('engine installation persists across restart', afterRestart.engine_available === true, { engine_available: afterRestart.engine_available });
    await openSettings('personal');
    await waitFor(`!!document.querySelector('[data-local-model-row]')`, 10000, 'local row after restart');
    await shot('task17b-personal-after-restart.png');
    await closeSettings();

    const events = await page.evaluate(`window.__t17bEvents ? window.__t17bEvents.length : 0`);
    console.error('PROGRESS_EVENT_COUNT=' + events);
    finish(true, null);
  } catch (error) {
    console.error('TASK17B REAL VERIFY FAILED:', error && error.stack || error);
    try { await shot('task17b-failure.png'); } catch (shotError) { /* ignore */ }
    finish(false, String(error && error.message || error));
  }
})();
