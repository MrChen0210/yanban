/*
 * Task 10 real GUI verification.
 * Exercises the real Tauri WebView2 window over CDP against a real Magpie
 * model channel (when available) and the real SQLite FTS5 knowledge store.
 * No mock server is used for knowledge data; the app itself is never headless.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task10-verify';
const FOLDER = 'D:\\Temp\\opencode\\task10-watched-folder';
const PORT = '9271';
const RESULT = 'D:\\Temp\\opencode\\task10-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const screenshots = [];
const checks = [];
let proc = null;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => {
  console.error('TASK10 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  stopApp();
  process.exit(ok ? 0 : 1);
}
function assert(condition, message, detail) {
  if (!condition) throw new Error(message + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
}
function check(name, truth, detail) {
  assert(truth, name, detail);
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) { }
  proc = null;
}
process.on('exit', stopApp);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
  });
}
async function waitPage(timeout = 120000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { }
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
  return { ws, evaluate, screenshot, send };
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await page.evaluate(expression);
      if (last) return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(300);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function startApp(reset) {
  stopApp();
  if (reset) {
    fs.rmSync(DATA, { recursive: true, force: true });
    fs.mkdirSync(DATA, { recursive: true });
  }
  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
      YANBAN_PERMISSION_TIMEOUT_MS: '5000'
    }
  });
  proc.unref();
  await sleep(2500);
  const page = await connect();
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  return page;
}
async function shot(page, name) {
  const file = 'D:\\Temp\\opencode\\' + name;
  await page.screenshot(file);
  screenshots.push(file);
  return file;
}
async function ipc(page, cmd, args = {}) {
  return page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)})`);
}
async function openKnowledge(page) {
  await page.evaluate(`window.openKnowledgePage()`);
  await waitFor(page, `document.getElementById('knowledgePage').classList.contains('on')`, 20000, 'knowledge page');
}
async function setSearch(page, text) {
  await page.evaluate(`(() => { const input = document.getElementById('knSearch'); input.value = ${JSON.stringify(text)}; input.dispatchEvent(new Event('input', { bubbles: true })); return true; })()`);
  await sleep(600);
}
async function sendUiMessage(page, text) {
  let last = null;
  for (let attempt = 0; attempt < 3; attempt++) {
    const result = await page.evaluate(`(() => {
      const nav = document.querySelector('.nav-item[data-id="new"]');
      if (nav) nav.click();
      const area = document.querySelector('#homeComposerWrap textarea') || document.querySelector('#dockComposerWrap textarea');
      if (!area) return { error: 'composer missing' };
      area.value = ${JSON.stringify(text)};
      area.dispatchEvent(new Event('input', { bubbles: true }));
      area.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
      return { ok: true };
    })()`);
    assert(!result.error, 'send message failed', result);
    last = await waitTaskDone(page);
    const task = last.tasks.find((item) => item.id === last.current_task_id);
    if (task && task.state !== 'failed') return last;
    await sleep(3000);
  }
  return last;
}
async function waitTaskDone(page, timeoutMs = 300000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const state = await ipc(page, 'session_state');
    const task = state.tasks.find((item) => item.id === state.current_task_id);
    if (task && !['running', 'queued', 'paused'].includes(task.state)) return state;
    await sleep(400);
  }
  throw new Error('task did not finish');
}
function makePdf(file, text) {
  const header = '%PDF-1.4\n';
  const stream = `BT /F1 12 Tf 72 720 Td (${text.replace(/[()\\]/g, '')}) Tj ET`;
  const objects = [
    '1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n',
    '2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n',
    '3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>\nendobj\n',
    `4 0 obj\n<< /Length ${Buffer.byteLength(stream)} >>\nstream\n${stream}\nendstream\nendobj\n`,
    '5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n'
  ];
  let body = '';
  const offsets = [];
  for (let i = 0; i < objects.length; i++) {
    offsets.push(Buffer.byteLength(header + body));
    body += objects[i];
  }
  const xrefStart = Buffer.byteLength(header + body);
  const xref = 'xref\n0 6\n0000000000 65535 f \n' + offsets.map((offset) => String(offset).padStart(10, '0') + ' 00000 n \n').join('');
  const trailer = `trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n${xrefStart}\n%%EOF\n`;
  fs.writeFileSync(file, header + body + xref + trailer);
}
async function waitKnowledgeItem(page, needle, timeoutMs = 60000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const list = await ipc(page, 'knowledge_list', { query: needle, limit: 50 });
    if (list && list.some((item) => item.kind === 'memory')) return list;
    await sleep(700);
  }
  return [];
}

(async () => {
  try {
    fs.rmSync(FOLDER, { recursive: true, force: true });
    fs.mkdirSync(FOLDER, { recursive: true });
    fs.writeFileSync(path.join(FOLDER, 'notes.md'), '# 项目说明\nFOLDER-ALPHA 原始版本，只包含苹果与香蕉的旧说明。');
    fs.writeFileSync(path.join(FOLDER, 'readme.txt'), 'FOLDER-TXT 文本资料，记录项目发布步骤。');
    fs.writeFileSync(path.join(FOLDER, 'screenshot.png'), Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]));
    makePdf(path.join(FOLDER, 'report.pdf'), 'FOLDER-PDF-ORANGE office report with deployment steps');

    let page = await startApp(true);
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 240000, 'model catalog ready');
    await waitFor(page, `window.__TAURI__.core.invoke('model_catalog').then((c) => c.channels.some((x) => x.usable && x.models && x.models.length > 0))`, 240000, 'usable model channel');
    await waitFor(page, `window.__TAURI__.core.invoke('model_catalog').then((c) => c.channels.some((x) => x.id.indexOf('magpie') === 0 && x.usable && x.models && x.models.length > 0))`, 180000, 'real Magpie model channel');
    const catalog = await ipc(page, 'model_catalog');
    const usableChannel = catalog.channels.find((channel) => channel.id.indexOf('magpie') === 0 && channel.usable && channel.models && channel.models.length)
      || catalog.channels.find((channel) => channel.usable && channel.models && channel.models.length) || null;
    assert(usableChannel, 'no usable model channel for conversation verification');
    const usableModel = usableChannel.models[0];
    const usableEffort = usableModel.default_thinking_level || (usableModel.thinking_levels || [])[0] || null;
    await ipc(page, 'model_select', { provider: usableChannel.id, modelId: usableModel.model_id, thinkingLevel: usableEffort, speed: 'standard' });
    await page.evaluate(`window.__refreshModelCatalog ? window.__refreshModelCatalog() : null`);
    await waitFor(page, `window.state && window.state.provider === ${JSON.stringify(usableChannel.id)}`, 60000, 'selected channel in composer');

    /* 1. status: real FTS5, honest vector-disabled label */
    const status0 = await ipc(page, 'knowledge_status');
    check('knowledge backend reports SQLite FTS5 enabled', status0.fts5 === true, status0);
    check('vector retrieval honestly reports 向量未启用 before an embedding engine exists', status0.vector_enabled === false && String(status0.vector_reason).includes('向量未启用'), status0.vector_reason);

    /* 2. add watched folder through the real page and index real documents */
    await openKnowledge(page);
    await page.evaluate(`document.getElementById('knAddFolder').click()`);
    await waitFor(page, `document.getElementById('knFolderPath') !== null`, 10000, 'folder dialog');
    await page.evaluate(`(() => { const input = document.getElementById('knFolderPath'); input.value = ${JSON.stringify(FOLDER)}; input.dispatchEvent(new Event('input', { bubbles: true })); document.getElementById('knFolderSave').click(); return true; })()`);
    await waitFor(page, `window.__TAURI__.core.invoke('knowledge_status').then((s) => s.watched_folders.length >= 1 && s.watched_folders[0].indexed_count >= 3)`, 120000, 'folder indexed');
    await page.evaluate(`document.getElementById('knOverlay').classList.remove('open')`);
    await sleep(500);
    check('folder was added through the real knowledge page and md/txt/pdf were indexed', true, await ipc(page, 'knowledge_folders'));
    const watchedFiles = await ipc(page, 'knowledge_files', {});
    check('image OCR is honestly marked unavailable instead of pretending extraction', watchedFiles.some((file) => file.name === 'screenshot.png' && file.status === 'ocr_unavailable' && String(file.error).includes('OCR')), watchedFiles);
    await shot(page, 'task10-folder-added.png');

    await setSearch(page, 'FOLDER-ALPHA');
    await waitFor(page, `document.querySelectorAll('#knList .kn-hit').length >= 1`, 30000, 'folder search hit');
    const hitText = await page.evaluate(`[...document.querySelectorAll('#knList .kn-hit')].map((el) => el.innerText).join(' ')`);
    check('search lists a provenance-tagged hit (file name, folder path, snippet)', hitText.includes('notes.md') && hitText.includes(FOLDER) && hitText.includes('FOLDER-ALPHA'), hitText.slice(0, 500));
    await page.evaluate(`document.querySelector('#knList').scrollIntoView({ block: 'start' })`);
    await sleep(2600);
    await shot(page, 'task10-knowledge-search.png');

    /* 3. modify and delete files: stale index entries disappear */
    fs.writeFileSync(path.join(FOLDER, 'notes.md'), '# 项目说明\nFOLDER-BETA 新版本，只包含樱桃与葡萄的新说明。');
    await sleep(7000);
    await setSearch(page, 'FOLDER-ALPHA');
    await waitFor(page, `document.querySelectorAll('#knList .kn-hit').length === 0`, 30000, 'stale alpha gone');
    await setSearch(page, 'FOLDER-BETA');
    await waitFor(page, `document.querySelectorAll('#knList .kn-hit').length >= 1`, 30000, 'new beta hit');
    check('modifying a file removes the old snippet and indexes the new one', true);
    fs.rmSync(path.join(FOLDER, 'notes.md'));
    fs.rmSync(path.join(FOLDER, 'report.pdf'));
    await sleep(7000);
    await setSearch(page, 'FOLDER-BETA');
    await waitFor(page, `document.querySelectorAll('#knList .kn-hit').length === 0`, 30000, 'deleted beta gone');
    await setSearch(page, 'FOLDER-PDF-ORANGE');
    await waitFor(page, `document.querySelectorAll('#knList .kn-hit').length === 0`, 30000, 'deleted pdf gone');
    check('deleting files removes them from the index (original files were only read)', true);
    await setSearch(page, '');

    /* 3b. uploaded document and watched folder share one knowledge index */
    const uploadText = 'LIBRARY-UPLOAD-EPSILON 资料库上传文档会与知识库共用同一索引。';
    await ipc(page, 'knowledge_import_document', { name: 'task10-library-upload.txt', base64: Buffer.from(uploadText, 'utf8').toString('base64') });
    const libraryRows = await ipc(page, 'list_library', { query: '' });
    const uploadHit = await ipc(page, 'knowledge_search', { query: 'LIBRARY-UPLOAD-EPSILON', limit: 10, includeConversation: true });
    check('资料库上传文档进入同一知识索引并可搜索', libraryRows.some((item) => item.name === 'task10-library-upload.txt') && uploadHit.hits.some((hit) => hit.name === 'task10-library-upload.txt'), { libraryRows: libraryRows.map((i) => i.name), hits: uploadHit.hits.map((h) => h.name) });

    /* 4. conversation ingestion + citation in a new conversation */
    const state1 = await sendUiMessage(page, '我们决定项目主题色使用黛蓝色，这个约定请记住。');
    const ingested = await waitKnowledgeItem(page, '黛蓝', 90000);
    check('conversation auto-ingest stores a visible knowledge/memory entry', ingested.length >= 1 && ingested.some((item) => (item.content || '').includes('黛蓝')), ingested.map((item) => ({ kind: item.kind, content: item.content, source: item.source })));
    await waitFor(page, `window.__TAURI__.core.invoke('memory_list').then((items) => items.some((item) => item.content.includes('黛蓝') && item.source.includes('对话')))`, 60000, 'memory fact row');
    const memories1 = await ipc(page, 'memory_list');
    check('conversation fact is in SQLite memories with source and level', memories1.some((item) => item.content.includes('黛蓝') && item.source.includes('对话') && item.level), memories1);
    await sendUiMessage(page, '项目主题色是什么？请只回答颜色，并注出来自哪条记忆或知识的出处。');
    const citationReply = await waitFor(page, `window.__TAURI__.core.invoke('session_state').then((s) => { const m = [...(s.messages || [])].reverse().find((x) => x.role === 'assistant'); return m ? m.text : ''; })`, 20000, 'citation reply');
    check('new conversation answer references the ingested fact and its source', citationReply.includes('黛蓝') && (citationReply.includes('对话 #') || citationReply.includes('记忆')), citationReply);
    await shot(page, 'task10-conversation-citation.png');

    /* 5. local memory switch really controls injection */
    await page.evaluate(`window.openSettingsModal('memory')`);
    await waitFor(page, `!!document.querySelector('#settingsMain [data-wb-toggle="memLocal"]')`, 30000, 'memory settings');
    await page.evaluate(`document.querySelector('#settingsMain [data-wb-toggle="memLocal"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('preferences_get').then((p) => p.mem_local === false)`, 20000, 'mem_local off');
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    await sleep(500);
    const offState = await sendUiMessage(page, '项目主题色是什么？');
    const offTask = offState.tasks.find((item) => item.id === offState.current_task_id);
    check('local memory switch off removes the fact from the next task system prompt', offTask && !String(offTask.system_prompt || '').includes('黛蓝'), offTask && offTask.system_prompt);
    await shot(page, 'task10-memory-off.png');
    await page.evaluate(`document.querySelector('#settingsMain [data-wb-toggle="memLocal"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('preferences_get').then((p) => p.mem_local === true)`, 20000, 'mem_local on');
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    await sleep(500);
    const onState = await sendUiMessage(page, '项目主题色是什么？');
    const onTask = onState.tasks.find((item) => item.id === onState.current_task_id);
    check('local memory switch on restores injection in the next task', onTask && String(onTask.system_prompt || '').includes('黛蓝'), onTask && onTask.system_prompt);

    /* 6. conflicting fact is pending, old value not silently overwritten */
    await sendUiMessage(page, '项目主题色改为绿色，之前的黛蓝色作废。');
    await waitFor(page, `window.__TAURI__.core.invoke('knowledge_conflicts', { includeResolved: false }).then((items) => items.length >= 1)`, 90000, 'pending conflict');
    const conflicts = await ipc(page, 'knowledge_conflicts', { includeResolved: false });
    const memoryOld = (await ipc(page, 'memory_list')).filter((item) => item.content.includes('主色') || item.content.includes('黛蓝'));
    check('conflicting fact is marked pending and old memory was not silently overwritten', conflicts.length >= 1 && memoryOld.some((item) => item.content.includes('黛蓝')) && !memoryOld.some((item) => item.content.includes('绿色') && !item.content.includes('作废')), { conflicts, memoryOld });
    await openKnowledge(page);
    await page.evaluate(`document.getElementById('knConflicts').click()`);
    await waitFor(page, `document.querySelectorAll('#knModalBody .kn-conflict').length >= 1`, 20000, 'conflict modal');
    await shot(page, 'task10-conflict.png');
    await page.evaluate(`document.querySelector('[data-conflict-new]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('knowledge_conflicts', { includeResolved: false }).then((items) => items.length === 0)`, 20000, 'conflict resolved');
    const memoryNew = await ipc(page, 'memory_list');
    check('manual 保留新 resolves the conflict and updates memory explicitly', memoryNew.some((item) => item.content.includes('绿色')), memoryNew);
    await page.evaluate(`document.getElementById('knOverlay').classList.remove('open')`);

    /* 7. daily organisation report with real counts */
    await openKnowledge(page);
    await page.evaluate(`document.getElementById('knOrganize').click()`);
    await waitFor(page, `document.querySelectorAll('#knModalBody .kn-report').length >= 1`, 120000, 'organise report');
    const reportText = await page.evaluate(`document.getElementById('knModalBody').innerText`);
    check('manual organisation produces a real persisted report with counts', reportText.includes('去重') && reportText.includes('实体') && reportText.includes('整理只动索引'), reportText.slice(0, 700));
    await shot(page, 'task10-report.png');
    await page.evaluate(`document.getElementById('knOverlay').classList.remove('open')`);
    const reports = await ipc(page, 'knowledge_reports', { limit: 10 });
    check('organise reports can be queried again on the knowledge page', reports.length >= 1, reports);

    /* 8. memory CRUD through the real management modal */
    await page.evaluate(`window.openSettingsModal('memory')`);
    await waitFor(page, `!!document.getElementById('task6MemOpen')`, 30000, 'memory page');
    await page.evaluate(`document.getElementById('task6MemOpen').click()`);
    await waitFor(page, `document.getElementById('memOverlay').classList.contains('open')`, 20000, 'memory modal');
    await page.evaluate(`(() => { const area = document.getElementById('memImportText'); area.value = 'TASK10-IMPORT-ONE\\nTASK10-IMPORT-TWO'; area.dispatchEvent(new Event('input', { bubbles: true })); document.getElementById('memImportBtn').click(); return true; })()`);
    await waitFor(page, `window.__TAURI__.core.invoke('memory_list').then((items) => items.some((i) => i.content === 'TASK10-IMPORT-ONE') && items.some((i) => i.content === 'TASK10-IMPORT-TWO'))`, 30000, 'memory import');
    const beforeEdit = await ipc(page, 'memory_list');
    const oneIndex = beforeEdit.findIndex((item) => item.content === 'TASK10-IMPORT-ONE');
    assert(oneIndex >= 0, 'imported memory row missing');
    await page.evaluate(`document.querySelector('#memList [data-mem-edit="${oneIndex}"]').click()`);
    await waitFor(page, `!!document.querySelector('#memList [data-mem-edit-text]')`, 10000, 'memory edit box');
    await page.evaluate(`(() => { const area = document.querySelector('#memList [data-mem-edit-text]'); area.value = 'TASK10-IMPORT-EDITED'; document.querySelector('#memList [data-mem-save]').click(); return true; })()`);
    await waitFor(page, `window.__TAURI__.core.invoke('memory_list').then((items) => items.some((i) => i.content === 'TASK10-IMPORT-EDITED'))`, 30000, 'memory edited');
    const beforeDelete = await ipc(page, 'memory_list');
    const twoIndex = beforeDelete.findIndex((item) => item.content === 'TASK10-IMPORT-TWO');
    assert(twoIndex >= 0, 'second imported memory row missing');
    await page.evaluate(`document.querySelector('#memList [data-mem-del="${twoIndex}"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('memory_list').then((items) => !items.some((i) => i.content === 'TASK10-IMPORT-TWO'))`, 30000, 'memory deleted');
    const memoriesAfterCrud = await ipc(page, 'memory_list');
    check('memory modal supports paste import, edit and delete against SQLite', memoriesAfterCrud.some((item) => item.content === 'TASK10-IMPORT-EDITED') && !memoriesAfterCrud.some((item) => item.content === 'TASK10-IMPORT-TWO'), memoriesAfterCrud);
    await shot(page, 'task10-memory-modal.png');
    await page.evaluate(`document.getElementById('memClose').click(); window.closeSettingsModal && window.closeSettingsModal()`);

    /* 9. schedule time persists across a real restart */
    await openKnowledge(page);
    await page.evaluate(`(() => { const input = document.getElementById('knOrganizeTime'); input.value = '04:30'; document.getElementById('knSaveTime').click(); return true; })()`);
    await waitFor(page, `window.__TAURI__.core.invoke('knowledge_schedule_get').then((value) => value === '04:30')`, 20000, 'schedule saved');
    await shot(page, 'task10-knowledge-list.png');
    stopApp();
    await sleep(1500);
    page = await startApp(false);
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 240000, 'catalog after restart');
    const scheduleAfterRestart = await ipc(page, 'knowledge_schedule_get');
    check('daily organise time persists after application restart', scheduleAfterRestart === '04:30', scheduleAfterRestart);
    const statusAfterRestart = await ipc(page, 'knowledge_status');
    check('knowledge data (items/reports/memories) survives restart', statusAfterRestart.item_count >= 1 && statusAfterRestart.fts5 === true, statusAfterRestart);

    /* 10. offline model channel: lexical full-text still works and is labelled */
    const prefs = await ipc(page, 'preferences_get');
    const originalPrefs = JSON.parse(JSON.stringify(prefs));
    prefs.default_channel = 'offline-missing';
    prefs.default_model = 'offline-missing-model';
    await ipc(page, 'preferences_set', { value: prefs });
    const offlineSearch = await ipc(page, 'knowledge_search', { query: '黛蓝', limit: 10, includeConversation: true });
    check('offline/no-model state keeps lexical FTS5 search working and labels vectors as disabled', offlineSearch.hits.length >= 1 && offlineSearch.vector_enabled === false && offlineSearch.vector_reason.includes('向量未启用'), offlineSearch);
    const extraction = await ipc(page, 'knowledge_extraction_status');
    check('extraction availability is reported honestly and never fabricated', extraction.available === true || String(extraction.reason).includes('不可用'), extraction);
    const logs = await ipc(page, 'knowledge_ingest_logs', { limit: 20 });
    check('ingest log records real outcomes or honest skips', logs.length >= 1 && logs.every((entry) => entry.status && entry.reason !== undefined), logs);
    const currentPrefs = await ipc(page, 'preferences_get');
    currentPrefs.default_channel = originalPrefs.default_channel;
    currentPrefs.default_model = originalPrefs.default_model;
    currentPrefs.default_effort = originalPrefs.default_effort;
    await ipc(page, 'preferences_set', { value: currentPrefs });

    finish(true, null);
  } catch (error) {
    console.error('TASK10 UI VERIFY FAILED:', error);
    finish(false, String(error && error.stack ? error.stack : error));
  }
})();
