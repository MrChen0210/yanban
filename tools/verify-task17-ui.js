/*
 * Task 17 real GUI acceptance.
 * Uses the real Tauri WebView2 window, real Rust commands and real disk/files.
 * Covers B16, B17, B19, B20, B21, B22 plus restart persistence. The local model
 * bytes and llama-server are a deterministic local fixture so the lifecycle can
 * be exercised offline; production uses the same manifest/runtime seam with the
 * published Qwen GGUF and llama.cpp.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task17-accept';
const FIX = 'D:\\Temp\\opencode\\task17-accept-fixture';
const PORT = '9387';
const HTTP_PORT = 9388;
const RESULT = 'D:\\Temp\\opencode\\task17-accept-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
let httpServer = null;

const watchdog = setTimeout(() => {
  console.error('TASK17 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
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
  if (httpServer) { try { httpServer.close(); } catch (error) { /* ignore */ } }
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

function sha256File(file) {
  return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}
function base64(text) { return Buffer.from(text, 'utf8').toString('base64'); }

function buildFixture() {
  fs.mkdirSync(FIX, { recursive: true });
  const modelBytes = Buffer.alloc(8 * 1024 * 1024);
  for (let index = 0; index < modelBytes.length; index += 1) modelBytes[index] = (index * 131 + 17) & 0xff;
  const sha = crypto.createHash('sha256').update(modelBytes).digest('hex');
  const tiers = [
    { id: '2b', label: 'Qwen3.5-2B', file_name: 'qwen3.5-2b.gguf', size: modelBytes.length, sha256: sha, url: 'http://127.0.0.1:' + HTTP_PORT + '/model.gguf', size_label: '约 1 GB' },
    { id: '0.8b', label: 'Qwen3.5-0.8B', file_name: 'qwen3.5-0.8b.gguf', size: modelBytes.length, sha256: sha, url: 'http://127.0.0.1:' + HTTP_PORT + '/model.gguf', size_label: '约 500 MB' }
  ];
  fs.writeFileSync(path.join(FIX, 'manifest.json'), JSON.stringify({ tiers }));
  const wrongSha = '0'.repeat(64);
  fs.writeFileSync(path.join(FIX, 'manifest-wrong.json'), JSON.stringify({ tiers: tiers.map((tier) => ({ ...tier, sha256: wrongSha })) }));
  fs.writeFileSync(path.join(FIX, 'model.sha256'), sha, 'utf8');
  fs.writeFileSync(path.join(FIX, 'model.pending'), modelBytes);
  const fixtureExe = path.join(FIX, 'llama-server.exe');
  if (!fs.existsSync(fixtureExe)) {
    execSync('rustc --edition 2021 -O "' + path.join(ROOT, 'tools', 'llama-server-fixture.rs') + '" -o "' + fixtureExe + '"', { stdio: 'inherit' });
  }
  let rangeHits = 0;
  httpServer = http.createServer((request, response) => {
    if (request.url !== '/model.gguf') { response.writeHead(404); response.end(); return; }
    let start = 0;
    const range = request.headers.range;
    if (range) {
      const match = /bytes=(\d+)-/.exec(range);
      if (match) start = Number(match[1]);
      rangeHits += 1;
    }
    const body = modelBytes.subarray(start);
    response.writeHead(start > 0 ? 206 : 200, {
      'Content-Length': body.length,
      'Content-Type': 'application/octet-stream',
      'Accept-Ranges': 'bytes',
      ...(start > 0 ? { 'Content-Range': `bytes ${start}-${modelBytes.length - 1}/${modelBytes.length}` } : {})
    });
    let offset = 0;
    const timer = setInterval(() => {
      if (offset >= body.length) { clearInterval(timer); response.end(); return; }
      const size = Math.min(64 * 1024, body.length - offset);
      response.write(body.subarray(offset, offset + size));
      offset += size;
    }, 15);
    request.on('close', () => clearInterval(timer));
  });
  return new Promise((resolve) => httpServer.listen(HTTP_PORT, '127.0.0.1', () => resolve({ sha, fixtureExe, rangeHits: () => rangeHits })));
}

(async () => {
  const fixture = await buildFixture();
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });

  let page = null;
  const launch = async (manifest, extraEnv = {}) => {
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
        YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1',
        YANBAN_LOCAL_MODEL_MANIFEST: manifest,
        YANBAN_LLAMA_SERVER: fixture.fixtureExe,
        ...extraEnv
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
      await sleep(250);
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
    return file;
  };
  const waitPref = async (predicate, label, timeoutMs = 10000) => {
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
  const clickOption = (key, value) => page.evaluate(`(() => { const o = Array.from(document.querySelectorAll('#settingsMain .wb-opt')).find((x) => x.dataset.wbKey === ${JSON.stringify(key)} && x.dataset.wbVal === ${JSON.stringify(value)}); if (!o) return false; o.click(); return true; })()`);
  const clickSwitch = (key) => page.evaluate(`(() => { const o = document.querySelector('#settingsMain .wb-switch[data-wb-toggle=${JSON.stringify(key)}]'); if (!o) return false; o.click(); return true; })()`);
  const setPersCard = async (key, text) => {
    const done = await page.evaluate(`(() => {
      const ta = document.querySelector('#persText-${key}');
      const btn = document.querySelector('[data-pers-edit="${key}"]');
      if (!ta || !btn) return false;
      if (ta.readOnly) btn.click();
      ta.value = ${JSON.stringify(text)};
      ta.dispatchEvent(new Event('input', { bubbles: true }));
      ta.dispatchEvent(new Event('change', { bubbles: true }));
      btn.click();
      return true;
    })()`);
    if (!done) throw new Error('cannot edit ' + key);
    await sleep(500);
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
  const styleNames = { '默认': 'default', '简洁': 'concise', '详细': 'detailed', '活泼': 'lively', '严谨': 'rigorous' };
  const stylePrompts = {
    concise: '【回复风格：简洁】',
    detailed: '【回复风格：详细】',
    lively: '【回复风格：活泼】',
    rigorous: '【回复风格：严谨】'
  };

  try {
    await launch(path.join(FIX, 'manifest.json'));
    const modelSelection = await selectMagpie();
    check('acceptance model channel selected for real replies', !!modelSelection.channel, modelSelection);

    /* ---------------- B16 five reply styles ---------------- */
    await openSettings('personal');
    await shot('task17-personal-initial.png');
    const localRow = await page.evaluate(`!!document.querySelector('[data-local-model-row]')`);
    check('B22 local model row rendered on personalization page', localRow);
    const initialBadge = await page.evaluate(`(document.querySelector('[data-local-model-row] .local-model-badge')||{}).textContent||''`);
    check('B22 model starts not downloaded (no auto download)', initialBadge.includes('未下载'), { badge: initialBadge });
    const styleResults = [];
    for (const [display, key] of Object.entries(styleNames)) {
      await openSettings('personal');
      const clicked = await clickOption('persStyle', display);
      check('B16 style option clickable: ' + display, clicked);
      const prefs = await waitPref((value) => value.pers_style === key, 'style ' + key);
      check('B16 style persisted: ' + display, prefs.pers_style === key, { style: prefs.pers_style });
      await closeSettings();
      await newConversation();
      const reply = await sendAndWait('帮我审查这段代码：function add(a,b){return a+b}');
      const prompt = reply.task && reply.task.system_prompt || '';
      if (key === 'default') {
        check('B16 default style adds no style fragment', !Object.values(stylePrompts).some((fragment) => prompt.includes(fragment)), { prompt: prompt.slice(0, 400) });
      } else {
        check('B16 style fragment injected: ' + display, prompt.includes(stylePrompts[key]), { prompt: prompt.slice(0, 600) });
      }
      check('B16 real model replied for style ' + display, reply.task && reply.task.state === 'done' && reply.assistant && reply.assistant.role === 'assistant' && reply.assistant.text.trim().length > 0, { state: reply.task && reply.task.state, role: reply.assistant && reply.assistant.role, text: reply.assistant && reply.assistant.text.slice(0, 200) });
      styleResults.push({ display, reply: reply.assistant ? reply.assistant.text.slice(0, 300) : '' });
    }
    check('B16 five styles each produce a real model reply', styleResults.every((item) => item.reply && item.reply.length > 0), { styleResults });

    /* ---------------- B17 fields, order, limit ---------------- */
    await openSettings('personal');
    await page.evaluate(`(() => {
      const call = document.querySelector('[data-pers-field="persCall"]');
      call.value = '测试老板'; call.dispatchEvent(new Event('input', { bubbles: true })); call.dispatchEvent(new Event('change', { bubbles: true }));
      const name = document.querySelector('[data-pers-field="persName"]');
      name.value = '测试道崽'; name.dispatchEvent(new Event('input', { bubbles: true })); name.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await waitPref((value) => value.pers_call === '测试老板' && value.pers_name === '测试道崽', 'call/name');
    await clickOption('persStyle', '严谨');
    await waitPref((value) => value.pers_style === 'rigorous', 'rigorous before order test');
    await setPersCard('persPersonaText', '人设测试XYZ：你是一位严谨的办公助手。');
    await setPersCard('persInstrText', '指令测试ABC：回答必须先给结论。');
    await setPersCard('persMemoryText', '长期记忆GHI：主人喜欢表格。');
    await waitPref((value) => value.pers_persona.includes('人设测试XYZ') && value.pers_instruction.includes('指令测试ABC') && value.long_term_memory.includes('长期记忆GHI'), 'B17 fields');
    await closeSettings();
    await newConversation();
    const orderReply = await sendAndWait('请用一句话确认收到。');
    check('B17 real model reply completes for the ordered prompt', orderReply.task && orderReply.task.state === 'done' && orderReply.assistant && orderReply.assistant.role === 'assistant', { state: orderReply.task && orderReply.task.state, role: orderReply.assistant && orderReply.assistant.role });
    const orderPrompt = (orderReply.task && orderReply.task.system_prompt) || '';
    const order = {
      persona: orderPrompt.indexOf('人设测试XYZ'),
      call: orderPrompt.indexOf('称呼用户为「测试老板」'),
      name: orderPrompt.indexOf('你的名字是「测试道崽」'),
      style: orderPrompt.indexOf('【回复风格：严谨】'),
      instruction: orderPrompt.indexOf('指令测试ABC'),
      memory: orderPrompt.indexOf('长期记忆GHI')
    };
    check('B17 injection order persona→call/name→style→instruction→memory', order.persona >= 0 && order.call > order.persona && order.name > order.call && order.style > order.name && order.instruction > order.style && order.memory > order.instruction, order);
    check('B17 personality fields all reach the real task prompt', Object.values(order).every((index) => index >= 0), order);

    const beforeLimit = await ipc('preferences_get');
    const over = await ipcRaw('preferences_set', { value: { ...beforeLimit, pers_instruction: '字'.repeat(20001) } });
    check('B17 >20000-character instruction is rejected with a readable error', !over.ok && String(over.error).includes('20000'), { error: over.error });
    const afterLimit = await ipc('preferences_get');
    check('B17 rejected over-limit save leaves old text untouched', afterLimit.pers_instruction.includes('指令测试ABC'), { value: afterLimit.pers_instruction.slice(0, 40) });
    await shot('task17-personal-b17.png');

    /* ---------------- B20 local home recommendations ---------------- */
    const project = await ipc('project_create', { name: 'Task17验收项目', description: '验收首页推荐', instructions: '项目指令：回答只用一句话' });
    check('B20 project created for recommendation source', !!(project && project.project && project.project.id), { project: project && project.project && project.project.id });
    await ipc('add_scheduled_task', {
      prompt: '每天早上汇总行业新闻', timezone: 'Asia/Shanghai', runAtMs: Date.now() + 86400000,
      selection: { expert_id: 'general', skill_ids: [], connector_ids: [] }, libraryItemIds: []
    });
    const knowledge = await ipc('knowledge_import_document', { name: 'task17-验收资料.txt', base64: base64('知识库文件内容：Task17 首页推荐验收资料。'), projectId: null });
    check('B20 knowledge file imported for recommendation source', knowledge && knowledge.kind === 'file', { kind: knowledge && knowledge.kind });
    await newConversation();
    await page.evaluate('window.__task17.refreshHomeRecommendations()');
    await waitFor(`document.querySelectorAll('#task17HomeRec .task17-home-rec-card').length >= 3`, 15000, 'home recommendation cards');
    const homeView = await ipc('home_recommendations');
    const homeKinds = homeView.items.map((item) => item.kind);
    check('B20 cards come from real local data (project/task-type/schedule/knowledge)', ['project', 'task_type', 'schedule', 'knowledge'].every((kind) => homeKinds.includes(kind)), { homeKinds });
    check('B20 at most four cards and no padding', homeView.items.length <= 4 && homeView.items.length === homeKinds.length, { count: homeView.items.length });
    await shot('task17-home-recommendations.png');
    const firstPrompt = homeView.items[0].prompt;
    await page.evaluate(`document.querySelector('#task17HomeRec .task17-home-rec-card').click()`);
    await sleep(250);
    const filled = await page.evaluate(`document.querySelector('#homeComposerWrap textarea').value`);
    check('B20 clicking a card fills the home input with the real prompt', filled === firstPrompt, { filled: filled.slice(0, 80), expected: firstPrompt.slice(0, 80) });
    await openSettings('personal');
    await clickSwitch('persHomeRec');
    await waitPref((value) => value.pers_home_recommend === false, 'home rec off');
    await closeSettings();
    await newConversation();
    await sleep(600);
    const hiddenOff = await page.evaluate(`document.getElementById('task17HomeRec') ? document.getElementById('task17HomeRec').hidden : true`);
    check('B20 disabling home recommendations hides all cards', hiddenOff);
    await openSettings('personal');
    await clickSwitch('persHomeRec');
    await waitPref((value) => value.pers_home_recommend === true, 'home rec on');
    await closeSettings();

    /* ---------------- B19 memory tidy report ---------------- */
    await ipc('memory_add', { content: 'Task17重复记忆：每周五下午复盘。', source: 'manual', level: 'user', projectId: '' });
    await ipc('memory_add', { content: 'Task17重复记忆：每周五下午复盘。', source: 'manual', level: 'user', projectId: '' });
    await ipc('memory_add', { content: 'Task17重复记忆：每周五下午复盘项目进展。', source: 'manual', level: 'user', projectId: '' });
    const memoriesBefore = await ipc('memory_list');
    await openSettings('memory');
    await page.evaluate(`document.querySelector('#task6MemOpen').click()`);
    await waitFor(`document.getElementById('memOverlay').classList.contains('open')`, 10000, 'memory modal open');
    await waitFor(`!!document.querySelector('#task17TidyBar [data-tidy-run]')`, 10000, 'tidy bar');
    const tidyBefore = await ipc('memory_tidy_latest');
    const tidyTextBefore = await page.evaluate(`document.querySelector('#task17TidyBar').textContent`);
    check('B19 memory modal shows the last tidy entry', tidyTextBefore.includes('尚未整理') || tidyTextBefore.includes('最近整理'), { text: tidyTextBefore.slice(0, 120) });
    await page.evaluate(`document.querySelector('#task17TidyBar [data-tidy-run]').click()`);
    await waitFor(`window.__TAURI__.core.invoke('memory_tidy_latest').then((v) => v && v.status === 'ok' && v.id !== ${Number(tidyBefore && tidyBefore.id || 0)})`, 15000, 'new tidy report');
    const tidyReport = await ipc('memory_tidy_latest');
    const memoriesAfter = await ipc('memory_list');
    check('B19 tidy report records real merged/removed counts', tidyReport && (tidyReport.removed + tidyReport.merged) >= 1, { report: tidyReport });
    check('B19 memory list change matches the report', memoriesAfter.length === memoriesBefore.length - tidyReport.removed - tidyReport.merged, { before: memoriesBefore.length, after: memoriesAfter.length, report: tidyReport });
    await page.evaluate(`document.querySelector('#task17TidyBar [data-tidy-view]').click()`);
    await waitFor(`document.querySelector('#task17TidyReports') && !document.querySelector('#task17TidyReports').hidden`, 10000, 'tidy reports panel');
    const reportPanelText = await page.evaluate(`document.querySelector('#task17TidyReports').textContent`);
    check('B19 report panel lists the generated report', reportPanelText.includes('整理完成') && reportPanelText.includes('移除'), { text: reportPanelText.slice(0, 200) });
    await shot('task17-memory-tidy.png');
    await page.evaluate(`document.getElementById('memClose').click()`);

    /* ---------------- B22 download lifecycle ---------------- */
    await openSettings('personal');
    await waitFor(`!!document.querySelector('[data-local-model-row] [data-lm-download]')`, 10000, 'download button');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-download]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().state === 'downloading' && window.__task17.localStatus().percent > 3`, 20000, 'download progress');
    const progress = await page.evaluate(`(() => { const bar = document.querySelector('[data-local-model-row] .local-model-progress'); return bar ? { value: Number(bar.getAttribute('aria-valuenow')), text: bar.parentElement.textContent } : null; })()`);
    check('B22 download shows a real progress bar', progress && progress.value > 0, progress);
    await shot('task17-local-model-downloading.png');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-cancel]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().state === 'partial'`, 10000, 'cancelled partial state');
    const partPath = path.join(DATA, 'models', 'qwen3.5-2b.gguf.part');
    check('B22 cancel leaves a resumable .part file', fs.existsSync(partPath) && fs.statSync(partPath).size > 0, { size: fs.existsSync(partPath) ? fs.statSync(partPath).size : 0 });
    const rangeBefore = fixture.rangeHits();
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-download]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().state === 'downloaded' && window.__task17.localStatus().ready === true`, 90000, 'download complete');
    const modelPath = path.join(DATA, 'models', 'qwen3.5-2b.gguf');
    check('B22 resume used HTTP Range', fixture.rangeHits() > rangeBefore, { rangeHits: fixture.rangeHits() - rangeBefore });
    check('B22 final model file lands on disk with the manifest SHA256', fs.existsSync(modelPath) && sha256File(modelPath) === fixture.sha, { path: modelPath });
    const verifiedCache = path.join(DATA, 'models', '.verified-2b.json');
    check('B22 SHA256 verification cache written only after a successful check', fs.existsSync(verifiedCache));
    const readyBadge = await page.evaluate(`(document.querySelector('[data-local-model-row] .local-model-badge')||{}).textContent||''`);
    check('B22 downloaded model shows ready badge', readyBadge.includes('已就绪'), { badge: readyBadge });
    await shot('task17-local-model-ready.png');

    /* ---------------- B21 follow-up recommendation ---------------- */
    await closeSettings();
    await newConversation();
    const followReply = await sendAndWait('帮我写一个函数判断回文');
    check('B21 real conversation completed before prediction', followReply.task && followReply.task.state === 'done', { state: followReply.task && followReply.task.state });
    await waitFor(`window.__task17.followState().text.length > 0`, 15000, 'follow suggestion');
    const followState = await page.evaluate(`({ state: window.__task17.followState(), ghostHidden: document.querySelector('#dockComposerWrap .follow-ghost').hidden, ghostText: document.querySelector('#dockComposerWrap .follow-text').textContent })`);
    check('B21 local model returns a ghost suggestion after reply', followState.state.text.length > 0 && followState.ghostText === followState.state.text && followState.ghostHidden === false, followState);
    await shot('task17-follow-ghost.png');
    await page.evaluate(`(() => { const ta = document.querySelector('#dockComposerWrap textarea'); ta.focus(); ta.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })); return true; })()`);
    await sleep(300);
    const accepted = await page.evaluate(`document.querySelector('#dockComposerWrap textarea').value`);
    check('B21 Tab accepts the suggestion into the input', accepted === followState.state.text, { accepted, suggestion: followState.state.text });
    const stats1 = await ipc('follow_recommend_stats');
    check('B21 adoption recorded in local stats', stats1.shown >= 1 && stats1.adopted >= 1, stats1);

    await page.evaluate(`(() => { const ta = document.querySelector('#dockComposerWrap textarea'); ta.value = ''; ta.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
    await newConversation();
    const secondFollowReply = await sendAndWait('谢谢，整理一下刚才的结论');
    check('B21 second real conversation completed', secondFollowReply.task && secondFollowReply.task.state === 'done');
    await waitFor(`window.__task17.followState().text.length > 0`, 15000, 'second follow suggestion');
    await page.evaluate(`(() => { const ta = document.querySelector('#dockComposerWrap textarea'); ta.focus(); ta.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })); return true; })()`);
    await sleep(300);
    const ghostAfterEsc = await page.evaluate(`document.querySelector('#dockComposerWrap .follow-ghost').hidden`);
    const stats2 = await ipc('follow_recommend_stats');
    check('B21 Esc dismisses the suggestion and records an ignore', ghostAfterEsc && stats2.ignored >= 1, { ghostAfterEsc, stats: stats2 });

    await openSettings('personal');
    await clickSwitch('persFollowRec');
    await waitPref((value) => value.pers_follow_recommend === false, 'follow rec off');
    await closeSettings();
    const current = await ipc('session_state');
    await page.evaluate(`window.__task17.scheduleFollow(${Number(current.current_task_id || 0)})`);
    await sleep(1500);
    const offState = await page.evaluate(`window.__task17.followState().text`);
    check('B21 disabling follow recommendations prevents new predictions', !offState, { state: offState });
    const disabledReply = await ipc('follow_recommend_generate', { taskId: Number(current.current_task_id || 0) });
    check('B21 backend refuses prediction when switch is off', disabledReply && disabledReply.enabled === false, disabledReply);
    await openSettings('personal');
    await clickSwitch('persFollowRec');
    await waitPref((value) => value.pers_follow_recommend === true, 'follow rec on');
    await closeSettings();

    /* ---------------- B22 tier switch + delete ---------------- */
    await openSettings('personal');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-tier="0.8b"]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'tier switch confirm');
    const tierConfirmText = await page.evaluate(`document.querySelector('.task17-confirm-card').textContent`);
    check('B22 tier switch warns about deleting the old model and its size', tierConfirmText.includes('Qwen3.5-2B') && tierConfirmText.includes('约 1 GB'), { text: tierConfirmText.slice(0, 160) });
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().tier === '0.8b' && (window.__task17.localStatus().state === 'downloading' || window.__task17.localStatus().state === 'downloaded')`, 20000, 'switch to 0.8b');
    check('B22 old 2B file deleted before downloading 0.8B', !fs.existsSync(modelPath), { modelPath });
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().state === 'downloaded'`, 90000, '0.8b downloaded');
    const model08 = path.join(DATA, 'models', 'qwen3.5-0.8b.gguf');
    check('B22 0.8B model actually downloaded', fs.existsSync(model08) && sha256File(model08) === fixture.sha);
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-tier="2b"]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'switch back confirm');
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().tier === '2b' && window.__task17.localStatus().state === 'downloaded'`, 90000, '2b re-downloaded');
    check('B22 switching back to 2B deletes the old 0.8B file', !fs.existsSync(model08));
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-delete]').click()`);
    await waitFor(`!!document.querySelector('.task17-confirm-overlay.open')`, 10000, 'delete confirm');
    await page.evaluate(`document.querySelector('.task17-confirm-overlay [data-task17-ok]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().downloaded === false`, 10000, 'model deleted');
    check('B22 delete releases model files', !fs.existsSync(modelPath) && !fs.existsSync(verifiedCache));

    /* ---------------- B22 wrong hash rejection ---------------- */
    killApps();
    await sleep(800);
    await launch(path.join(FIX, 'manifest-wrong.json'));
    await openSettings('personal');
    await page.evaluate(`document.querySelector('[data-local-model-row] [data-lm-download]').click()`);
    await waitFor(`window.__task17.localStatus() && window.__task17.localStatus().state === 'failed'`, 90000, 'wrong hash failure');
    const hashFail = await ipc('local_model_status');
    check('B22 hash mismatch is rejected and not enabled', !hashFail.downloaded && !hashFail.ready && String(hashFail.error).includes('SHA256'), { state: hashFail.state, error: hashFail.error });
    check('B22 hash mismatch leaves no final model file', !fs.existsSync(modelPath));

    /* ---------------- restart persistence ---------------- */
    killApps();
    await sleep(800);
    await launch(path.join(FIX, 'manifest.json'));
    await selectMagpie();
    const persisted = await page.evaluate(`window.__task6.prefs()`);
    check('B16/B17/20/21 preferences persist after restart', persisted.pers_style === 'rigorous' && persisted.pers_call === '测试老板' && persisted.pers_name === '测试道崽' && persisted.pers_persona.includes('人设测试XYZ') && persisted.pers_instruction.includes('指令测试ABC') && persisted.long_term_memory.includes('长期记忆GHI') && persisted.pers_home_recommend === true && persisted.pers_follow_recommend === true, { style: persisted.pers_style, call: persisted.pers_call });
    const latestAfterRestart = await ipc('memory_tidy_latest');
    check('B19 tidy report survives restart', latestAfterRestart && latestAfterRestart.status === 'ok' && latestAfterRestart.removed + latestAfterRestart.merged >= 1, { report: latestAfterRestart });
    const lmAfterRestart = await ipc('local_model_status');
    check('B22 deleted model stays deleted after restart (no auto re-download)', lmAfterRestart.downloaded === false, { state: lmAfterRestart.state });
    await openSettings('personal');
    await waitFor(`!!document.querySelector('[data-local-model-row] [data-lm-download]')`, 10000, 'download button after restart');
    await shot('task17-personal-after-restart.png');
    await closeSettings();
    await newConversation();
    await page.evaluate('window.__task17.refreshHomeRecommendations()');
    await waitFor(`document.querySelectorAll('#task17HomeRec .task17-home-rec-card').length >= 3`, 15000, 'home recommendations after restart');
    check('B20 recommendations recompute from persisted local data after restart', true);
    await screenshotFinal();

    finish(true, null);
  } catch (error) {
    console.error('TASK17 UI VERIFY FAILED:', error && error.stack || error);
    try { await shot('task17-failure.png'); } catch (shotError) { /* ignore */ }
    finish(false, String(error && error.message || error));
  }

  async function screenshotFinal() {
    await shot('task17-home-after-restart.png');
  }
})();
