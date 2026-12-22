/*
 * Task 3 GUI verification (Tauri WebView2 + CDP):
 * real model tool calls trigger the four permission modes, approval dialog
 * (approve/reject/Esc/timeout/cancel), side-effect checks, audit log, chip sync
 * and restart persistence.
 * Screenshots and the result JSON go to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task3-verify';
const PORT = '9238';
const RESULT = 'D:\\Temp\\opencode\\task3-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1200000);
const watchdog = setTimeout(() => {
  console.error('TASK3 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApp();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const sideEffects = [
  'task3-supervised-write.txt',
  'task3-supervised-command.txt',
  'task3-accepted-edit.txt',
  'task3-accept-command.txt',
  'task3-auto-write.txt',
  'task3-auto-victim.txt',
  'task3-auto-deleted.txt',
  'task3-full-write.txt',
  'task3-full-command.txt',
  'task3-timeout.txt',
  'task3-cancel.txt'
];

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
async function waitPage(timeoutMs = 30000) {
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
    if (result.exceptionDetails) {
      throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    }
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot };
}
function killApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* already stopped */ }
}
process.on('exit', () => { try { killApp(); } catch (error) { /* best effort */ } });
process.on('SIGINT', () => { killApp(); process.exit(130); });
process.on('SIGTERM', () => { killApp(); process.exit(143); });
async function launchApp() {
  killApp();
  await sleep(900);
  const proc = spawn(EXE, [], {
    cwd: ROOT,
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
      YANBAN_PERMISSION_TIMEOUT_MS: '6000'
    }
  });
  proc.unref();
  return proc;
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
async function waitBridge(page, timeoutMs = 180000) {
  return waitFor(page, `(() => {
    if (document.documentElement.dataset.yanbanBridge !== 'ready') return null;
    if (document.documentElement.dataset.yanbanCatalog !== 'ready') return null;
    const trigger = document.querySelector('#homeControls .ctrl.model');
    if (!trigger) return null;
    return { bridge: 'ready', catalog: 'ready', trigger: true };
  })()`, timeoutMs, 'bridge/catalog');
}
function assert(condition, message, details) {
  if (!condition) throw new Error(message + (details ? ' :: ' + JSON.stringify(details) : ''));
}
async function getSession(page) { return page.evaluate(`window.__TAURI__.core.invoke('session_state')`); }
async function getPreferences(page) { return page.evaluate(`window.__TAURI__.core.invoke('preferences')`); }
async function getAudits(page, limit) { return page.evaluate(`window.__TAURI__.core.invoke('permission_audit_list',{limit:${Number(limit) || 100}})`); }
async function getPending(page) { return page.evaluate(`window.__TAURI__.core.invoke('permission_pending')`); }

async function installTracking(page) {
  await page.evaluate(`(() => {
    window.__permSeen = [];
    window.__permResolved = [];
    if (!window.__permTrackingInstalled) {
      window.__permTrackingInstalled = true;
      window.__TAURI__.event.listen('yanban://permission/request', (event) => { window.__permSeen.push(event.payload); });
      window.__TAURI__.event.listen('yanban://permission/resolved', (event) => { window.__permResolved.push(event.payload); });
    }
    return true;
  })()`);
}
async function permCount(page) { return page.evaluate('window.__permSeen.length'); }
async function permResolvedCount(page) { return page.evaluate('window.__permResolved.length'); }
async function waitPermission(page, before, timeoutMs = 120000) {
  return waitFor(page, `(() => {
    if (!window.__permSeen || window.__permSeen.length <= ${before}) return null;
    const overlay = document.querySelector('#permissionOverlay');
    if (!overlay || !overlay.classList.contains('open')) return null;
    return {
      view: window.__permSeen[window.__permSeen.length - 1],
      tool: document.querySelector('#permissionTool').textContent,
      summary: document.querySelector('#permissionSummary').textContent,
      meta: document.querySelector('#permissionMeta').textContent,
      focus: document.activeElement && document.activeElement.id
    };
  })()`, timeoutMs, 'permission dialog');
}
async function submitExpectPermission(page, prompt, timeoutMs = 150000) {
  let lastError = 'permission dialog was not requested';
  for (let attempt = 0; attempt < 2; attempt += 1) {
    const before = await permCount(page);
    const taskId = await submitAndGetTask(page, prompt);
    const start = Date.now();
    while (Date.now() - start < timeoutMs) {
      if ((await permCount(page)) > before) {
        const dialog = await waitPermission(page, before, 8000);
        return { before, taskId, dialog };
      }
      const state = await getSession(page);
      const task = state.tasks.find((item) => item.id === taskId);
      if (task && task.state !== 'running' && task.state !== 'queued' && task.state !== 'paused') break;
      await sleep(300);
    }
    lastError = 'permission dialog was not requested for task ' + taskId;
    try { await page.evaluate(`window.__TAURI__.core.invoke('cancel_task',{taskId:${taskId}})`); } catch (error) { /* already done */ }
  }
  throw new Error(lastError);
}
async function clickReject(page) {
  await page.evaluate(`document.querySelector('#permissionReject').click()`);
}
async function pressEsc(page) {
  await page.evaluate(`document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}))`);
}
async function clickApprove(page) {
  await page.evaluate(`document.querySelector('#permissionApprove').click()`);
}

async function openPermissionChip(page) {
  const visible = await page.evaluate(`(() => {
    const button = [...document.querySelectorAll('.ctrl.perm')].find((item) => item.getClientRects().length);
    if (!button) return false;
    button.click();
    return true;
  })()`);
  assert(visible, 'permission chip not visible');
  return waitFor(page, `(() => {
    const pop = [...document.querySelectorAll('.ppop')].find((item) => item.classList.contains('open'));
    return !!pop;
  })()`, 5000, 'permission popover');
}
async function setPermissionMode(page, label, key) {
  await openPermissionChip(page);
  const clicked = await page.evaluate(`(() => {
    const pop = [...document.querySelectorAll('.ppop')].find((item) => item.classList.contains('open'));
    if (!pop) return false;
    const choice = [...pop.querySelectorAll('button[data-perm]')].find((item) => item.dataset.perm === ${JSON.stringify(label)});
    if (!choice) return false;
    choice.click();
    return true;
  })()`);
  assert(clicked, 'permission choice missing: ' + label);
  await waitFor(page, `window.__TAURI__.core.invoke('preferences').then((prefs) => prefs.permission_mode === ${JSON.stringify(key)})`, 15000, 'permission preference ' + key);
  await waitFor(page, `(() => {
    const label = [...document.querySelectorAll('.ctrl.perm .pval')].find((item) => item.getClientRects().length);
    return !!label && label.textContent === ${JSON.stringify(label)};
  })()`, 10000, 'permission chip label ' + label);
}

async function chooseModel(page, provider, modelName, effortIndex) {
  return page.evaluate(`(() => {
    const trigger = document.querySelector('#homeControls .ctrl.model');
    if (!trigger) return { error: 'model trigger missing' };
    const pop = document.querySelector('#homeControls .mpop');
    if (!pop.classList.contains('open')) trigger.click();
    const rail = document.querySelector('#homeControls .mrail .rail-btn[data-browse="' + ${JSON.stringify(provider)} + '"]');
    if (rail) rail.click();
    const rows = [...document.querySelectorAll('#homeControls .mlist .mrow')];
    const row = rows.find((item) => (item.querySelector('.mrow-name') || {}).textContent === ${JSON.stringify(modelName)}) || rows[0];
    if (!row) return { error: 'model row missing', rows: rows.map((item) => (item.querySelector('.mrow-name') || {}).textContent) };
    row.click();
    const efforts = [...document.querySelectorAll('#homeControls .elist .erow')];
    if (efforts.length) efforts[Math.max(0, Math.min(efforts.length - 1, ${Number.isInteger(effortIndex) ? effortIndex : 0}))].click();
    window.closeMenus && window.closeMenus();
    return { provider: window.state.provider, model: window.state.model, effort: window.state.effort, levels: (window.EFFORT_LEVELS || []).map((level) => level.id) };
  })()`);
}
async function newConversation(page) {
  await page.evaluate(`document.querySelector('#nav .nav-item[data-id="new"]').click()`);
  await sleep(450);
}
async function submit(page, text) {
  return page.evaluate(`(() => {
    const areas = [...document.querySelectorAll('#homeComposerWrap textarea, #dockComposerWrap textarea')];
    const area = areas.find((item) => item.getClientRects().length) || areas[0];
    if (!area) return { error: 'composer missing' };
    area.value = ${JSON.stringify(text)};
    area.dispatchEvent(new Event('input', { bubbles: true }));
    area.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    return { clicked: true };
  })()`);
}
async function submitAndGetTask(page, text) {
  const before = await getSession(page);
  await newConversation(page);
  const sent = await submit(page, text);
  assert(!sent.error, 'submit failed', sent);
  const state = await waitFor(page, `(() => window.__TAURI__.core.invoke('session_state').then((state) => {
    if (!state.current_task_id) return null;
    if (state.current_task_id === ${JSON.stringify(before.current_task_id)} && state.messages.length <= ${before.messages.length}) return null;
    return state;
  }))()`, 60000, 'task creation');
  return state.current_task_id;
}
async function waitTaskDone(page, taskId, timeoutMs = 180000) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    last = await getSession(page);
    const task = last.tasks.find((item) => item.id === taskId);
    if (task && task.state !== 'running' && task.state !== 'queued' && task.state !== 'paused') return last;
    await sleep(350);
  }
  throw new Error('task ' + taskId + ' did not finish: ' + JSON.stringify(last && last.tasks.find((item) => item.id === taskId)));
}
function file(name) { return path.join(ROOT, name); }
function exists(name) { return fs.existsSync(file(name)); }
function content(name) { return fs.readFileSync(file(name), 'utf8'); }
function cleanSideEffects() {
  for (const name of sideEffects) { try { fs.rmSync(file(name), { force: true }); } catch (error) { /* ignore */ } }
}
function cleanData() {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
}

(async () => {
  cleanData();
  cleanSideEffects();
  fs.rmSync('D:\\Temp\\opencode\\no-update.json', { force: true });
  await launchApp();
  let page = await connect();
  await waitBridge(page);
  await installTracking(page);
  const checks = [];
  const check = (name, truth, detail) => { assert(truth, name, detail); checks.push({ name, ok: true, detail }); };

  // 0. Fresh data directory must default to full access; chip popup screenshot.
  const freshPrefs = await getPreferences(page);
  check('fresh data defaults to full access', freshPrefs.permission_mode === 'full_access', freshPrefs.permission_mode);
  const freshChip = await page.evaluate(`(() => {
    const label = [...document.querySelectorAll('.ctrl.perm .pval')].find((item) => item.getClientRects().length);
    return label ? label.textContent : null;
  })()`);
  check('chip starts on 完全访问', freshChip === '完全访问', freshChip);
  await openPermissionChip(page);
  await page.screenshot('D:\\Temp\\opencode\\task3-permission-popup.png');
  await page.evaluate(`document.querySelector('.ppop.open button[data-perm="完全访问"]').click()`);
  await sleep(300);

  // Pick the real Magpie model used by all prompts.
  const selected = await chooseModel(page, 'magpie:codearts', 'DeepSeek V4.1 Flash 1017', 2);
  check('real Magpie model selected', selected.provider === 'magpie:codearts' && selected.model === 'DeepSeek V4.1 Flash 1017', selected);
  await sleep(900);
  const connector = await waitFor(page, `window.__TAURI__.core.invoke('connector_directory').then((view) => {
    const card = view.cards.find((item) => item.id === 'filesystem' || (item.entry && item.entry.id === 'filesystem'));
    return card && card.status === 'connected' ? { status: card.status, tools: card.tools.map((tool) => tool.name) } : null;
  })`, 60000, 'filesystem connector');
  check('built-in filesystem tool list includes run_command', connector.tools.includes('write_file') && connector.tools.includes('run_command'), connector);

  // 1. Supervised: file edit must prompt; Esc rejects; file must not be created.
  await setPermissionMode(page, '监督', 'supervised');
  let expect = await submitExpectPermission(page, '请只调用 write_file 这一个工具完成任务：path 填 "task3-supervised-write.txt"，content 填 "supervised"。不要调用其他工具，不要直接回答。');
  let before = expect.before;
  let taskId = expect.taskId;
  let dialog = expect.dialog;
  check('supervised write_file raises approval dialog', dialog.tool.includes('write_file'), dialog);
  check('approval dialog shows file path summary', dialog.summary.includes('task3-supervised-write.txt'), dialog.summary);
  check('reject button is the safe default focus', dialog.focus === 'permissionReject', dialog.focus);
  await page.screenshot('D:\\Temp\\opencode\\task3-permission-request-supervised.png');
  await pressEsc(page);
  await waitTaskDone(page, taskId);
  check('Esc rejection leaves file uncreated', !exists('task3-supervised-write.txt'));
  const escAudit = (await getAudits(page, 50)).find((item) => item.tool === 'write_file' && item.mode === 'supervised' && item.decision === 'user_denied');
  check('Esc rejection audited as user_denied', !!escAudit && escAudit.summary.includes('task3-supervised-write.txt'), escAudit);

  // Supervised: command must prompt; click reject; side effect must not exist.
  expect = await submitExpectPermission(page, '请只调用 run_command 这一个工具，command 参数严格填 "echo SUPERVISED > task3-supervised-command.txt"。不要调用其他工具，不要直接回答。');
  before = expect.before;
  taskId = expect.taskId;
  dialog = expect.dialog;
  check('supervised run_command raises approval dialog', dialog.tool.includes('run_command'), dialog);
  check('approval dialog shows raw command summary', dialog.summary.includes('echo SUPERVISED > task3-supervised-command.txt'), dialog.summary);
  await clickReject(page);
  await waitTaskDone(page, taskId);
  check('rejected command did not execute', !exists('task3-supervised-command.txt'));

  // 2. Accept edits: write_file auto-approves without any dialog; command still prompts and executes after approval.
  await setPermissionMode(page, '自动接受编辑', 'accept_edits');
  before = await permCount(page);
  taskId = await submitAndGetTask(page, '请必须调用 write_file 工具完成任务：path 填 "task3-accepted-edit.txt"，content 填 "accept-edits"。不要直接回答，先调用工具。');
  await waitTaskDone(page, taskId);
  const seenAfterEdit = await permCount(page);
  check('accept edits writes file without approval dialog', seenAfterEdit === before && exists('task3-accepted-edit.txt') && content('task3-accepted-edit.txt').includes('accept-edits'), { seenAfterEdit, before, text: exists('task3-accepted-edit.txt') ? content('task3-accepted-edit.txt') : null });
  expect = await submitExpectPermission(page, '请只调用 run_command 这一个工具，command 参数严格填 "echo ACCEPTED > task3-accept-command.txt"。不要调用其他工具，不要直接回答。');
  before = expect.before;
  taskId = expect.taskId;
  dialog = expect.dialog;
  check('accept edits still prompts for commands', dialog.tool.includes('run_command'), dialog);
  await clickApprove(page);
  await waitTaskDone(page, taskId);
  check('approved command executes after approval', exists('task3-accept-command.txt') && content('task3-accept-command.txt').includes('ACCEPTED'), exists('task3-accept-command.txt') ? content('task3-accept-command.txt') : null);
  const approvedAudit = (await getAudits(page, 60)).find((item) => item.tool === 'run_command' && item.mode === 'accept_edits' && item.decision === 'user_approved');
  check('user approval audited', !!approvedAudit, approvedAudit);

  // 3. Auto: ordinary write passes; dangerous delete prompts and rejection keeps the victim.
  await setPermissionMode(page, '自动', 'auto');
  before = await permCount(page);
  taskId = await submitAndGetTask(page, '请必须调用 write_file 工具完成任务：path 填 "task3-auto-write.txt"，content 填 "auto-normal"。不要直接回答，先调用工具。');
  await waitTaskDone(page, taskId);
  check('auto mode ordinary write runs without dialog', (await permCount(page)) === before && exists('task3-auto-write.txt'), { seen: await permCount(page), before });
  fs.writeFileSync(file('task3-auto-victim.txt'), 'keep-me');
  expect = await submitExpectPermission(page, '请只调用 run_command 这一个工具，command 参数严格填 "del task3-auto-victim.txt"。不要调用 list_directory 或其他工具，不要直接回答。');
  before = expect.before;
  taskId = expect.taskId;
  dialog = expect.dialog;
  check('auto mode dangerous delete prompts', dialog.tool.includes('run_command') && (dialog.view.dangers || []).includes('delete'), dialog);
  await clickReject(page);
  await waitTaskDone(page, taskId);
  check('rejected auto delete keeps victim file', exists('task3-auto-victim.txt') && content('task3-auto-victim.txt') === 'keep-me');

  // 4. Full access: write and command execute without any dialog.
  await setPermissionMode(page, '完全访问', 'full_access');
  before = await permCount(page);
  taskId = await submitAndGetTask(page, '请必须调用 write_file 工具完成任务：path 填 "task3-full-write.txt"，content 填 "full-access"。不要直接回答，先调用工具。');
  await waitTaskDone(page, taskId);
  check('full access write runs without dialog', (await permCount(page)) === before && exists('task3-full-write.txt'), { seen: await permCount(page), before });
  before = await permCount(page);
  taskId = await submitAndGetTask(page, '请必须调用 run_command 工具，command 参数填 "echo FULL > task3-full-command.txt"。不要直接回答，先调用工具。');
  await waitTaskDone(page, taskId);
  check('full access command runs without dialog', (await permCount(page)) === before && exists('task3-full-command.txt') && content('task3-full-command.txt').includes('FULL'), { seen: await permCount(page), before });

  // 5. Timeout defaults to deny and leaves no side effect.
  await setPermissionMode(page, '监督', 'supervised');
  const timeoutStarted = Date.now();
  expect = await submitExpectPermission(page, '请只调用 write_file 这一个工具完成任务：path 填 "task3-timeout.txt"，content 填 "timeout"。不要调用其他工具，不要直接回答。');
  before = expect.before;
  taskId = expect.taskId;
  dialog = expect.dialog;
  const timeoutMs = Number(dialog.view.timeout_ms || 0);
  check('approval timeout is reported and test override active', timeoutMs === 6000, timeoutMs);
  await waitFor(page, `window.__permResolved.some((item) => item.request_id === ${JSON.stringify(dialog.view.request_id)} && item.decision === 'timeout_denied')`, timeoutMs + 15000, 'timeout resolution');
  await waitTaskDone(page, taskId);
  check('timeout denied after configured duration', Date.now() - timeoutStarted >= timeoutMs - 500, Date.now() - timeoutStarted);
  check('timeout leaves file uncreated', !exists('task3-timeout.txt'));
  const timeoutAudit = (await getAudits(page, 80)).find((item) => item.tool === 'write_file' && item.mode === 'supervised' && item.decision === 'timeout_denied');
  check('timeout denial audited', !!timeoutAudit, timeoutAudit);

  // 6. Stopping a task cancels its pending approval without side effects.
  expect = await submitExpectPermission(page, '请只调用 write_file 这一个工具完成任务：path 填 "task3-cancel.txt"，content 填 "cancel"。不要调用其他工具，不要直接回答。');
  before = expect.before;
  taskId = expect.taskId;
  dialog = expect.dialog;
  await page.evaluate(`window.__TAURI__.core.invoke('cancel_task',{taskId:${taskId}})`);
  await waitFor(page, `window.__permResolved.some((item) => item.request_id === ${JSON.stringify(dialog.view.request_id)} && item.decision === 'cancelled')`, 15000, 'cancel resolution');
  await waitTaskDone(page, taskId);
  const pending = await getPending(page);
  check('pending approvals empty after task stop', pending.length === 0, pending);
  check('cancelled approval leaves file uncreated', !exists('task3-cancel.txt'));
  const cancelAudit = (await getAudits(page, 100)).find((item) => item.tool === 'write_file' && item.mode === 'supervised' && item.decision === 'cancelled');
  check('cancelled approval audited', !!cancelAudit, cancelAudit);

  // 7. Audit log completeness + no secrets.
  const audits = await getAudits(page, 200);
  const decisions = new Set(audits.map((item) => item.decision));
  const modes = new Set(audits.map((item) => item.mode));
  const tools = new Set(audits.map((item) => item.tool));
  check('audit covers auto_allow/user_approved/user_denied/timeout_denied/cancelled', ['auto_allow','user_approved','user_denied','timeout_denied','cancelled'].every((item) => decisions.has(item)), [...decisions]);
  check('audit covers all four permission modes', ['supervised','accept_edits','auto','full_access'].every((item) => modes.has(item)), [...modes]);
  check('audit includes both write_file and run_command tools', tools.has('write_file') && tools.has('run_command'), [...tools]);
  check('audit records timestamps, summaries and rule names', audits.every((item) => item.at_ms > 0 && item.requested_at_ms > 0 && typeof item.summary === 'string' && item.summary.length > 0 && typeof item.rule === 'string' && item.rule.length > 0), audits.slice(0, 2));
  check('audit contains no secret plaintext', audits.every((item) => !JSON.stringify(item).match(/sk-[A-Za-z0-9_-]{6,}|github_pat_|ghp_/)), audits.length);
  const auditPath = await page.evaluate(`window.__TAURI__.core.invoke('permission_audit_path')`);
  check('audit file exists and is readable', fs.existsSync(auditPath) && fs.readFileSync(auditPath, 'utf8').trim().split('\n').length >= audits.length, auditPath);
  await page.screenshot('D:\\Temp\\opencode\\task3-chat-permission-denied.png');

  // 8. Chip selection persists across restart.
  await setPermissionMode(page, '监督', 'supervised');
  const preRestart = await getPreferences(page);
  page.ws.close();
  killApp();
  await sleep(1300);
  await launchApp();
  page = await connect();
  await waitBridge(page);
  await installTracking(page);
  const restartPrefs = await getPreferences(page);
  const restartChip = await page.evaluate(`(() => {
    const label = [...document.querySelectorAll('.ctrl.perm .pval')].find((item) => item.getClientRects().length);
    return label ? label.textContent : null;
  })()`);
  const restartAudits = await getAudits(page, 5);
  check('permission mode survives restart', preRestart.permission_mode === 'supervised' && restartPrefs.permission_mode === 'supervised' && restartChip === '监督', { preRestart: preRestart.permission_mode, restartPrefs: restartPrefs.permission_mode, restartChip });
  check('audit records survive restart', restartAudits.length >= 5 && restartAudits.some((item) => item.decision === 'timeout_denied'), restartAudits.length);
  await page.screenshot('D:\\Temp\\opencode\\task3-restart-supervised.png');

  const summary = {
    ok: true,
    checks,
    screenshots: [
      'D:\\Temp\\opencode\\task3-permission-popup.png',
      'D:\\Temp\\opencode\\task3-permission-request-supervised.png',
      'D:\\Temp\\opencode\\task3-chat-permission-denied.png',
      'D:\\Temp\\opencode\\task3-restart-supervised.png'
    ],
    auditPath,
    auditCount: audits.length,
    auditDecisions: [...decisions],
    auditModes: [...modes]
  };
  fs.writeFileSync(RESULT, JSON.stringify(summary, null, 2));
  console.log('TASK3 UI VERIFY OK');
  console.log(JSON.stringify(summary, null, 2));
  page.ws.close();
  killApp();
  cleanSideEffects();
  process.exit(0);
})().catch(async (error) => {
  console.error('TASK3 UI VERIFY FAILED:', error && error.stack || error);
  try {
    const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
    const pageInfo = pages.find((item) => item.type === 'page');
    if (pageInfo) {
      const ws = new WebSocket(pageInfo.webSocketDebuggerUrl);
      await new Promise((resolve) => (ws.onopen = resolve));
      let id = 0;
      const send = (method, params = {}) => new Promise((resolve) => {
        const current = ++id;
        ws.onmessage = (event) => { const message = JSON.parse(event.data); if (message.id === current) resolve(message.result); };
        ws.send(JSON.stringify({ id: current, method, params }));
      });
      await send('Runtime.enable');
      const shot = await send('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync('D:\\Temp\\opencode\\task3-verify-failure.png', Buffer.from(shot.data, 'base64'));
    }
  } catch (inner) { console.error('debug capture failed:', inner.message); }
  fs.writeFileSync(RESULT, JSON.stringify({ ok: false, error: String(error && error.stack || error), checks: [] }, null, 2));
  killApp();
  process.exit(1);
});
