/*
 * Task 2 GUI verification (Tauri WebView2 + CDP): model picker, thinking
 * levels, favorites/search/keyboard, channel sync, Magpie modal, usage panel,
 * recent-list model icons, selection persistence and a real Magpie stream.
 * Screenshots go to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task2-verify';
const PORT = '9235';
const RESULT = 'D:\\Temp\\opencode\\task2-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1200000);
const watchdog = setTimeout(() => {
  console.error('TASK2 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApp();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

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
  const page = await waitPage();
  const ws = new WebSocket(page.webSocketDebuggerUrl);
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
  await sleep(800);
  const proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json'
    }
  });
  proc.unref();
  return proc;
}
async function waitBridge(page, timeoutMs = 180000) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await page.evaluate(`(() => ({
        bridge: document.documentElement.dataset.yanbanBridge,
        catalog: document.documentElement.dataset.yanbanCatalog,
        trigger: !!document.querySelector('#homeControls .ctrl.model')
      }))()`);
      if (last.bridge === 'ready' && last.catalog === 'ready') return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(500);
  }
  throw new Error('bridge not ready: ' + JSON.stringify(last));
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
async function apiModels() {
  return getJson('http://127.0.0.1:3425/v1/models');
}
async function getSession(page) { return page.evaluate(`window.__TAURI__.core.invoke('session_state')`); }
function assert(condition, message, details) {
  if (!condition) throw new Error(message + (details ? ' :: ' + JSON.stringify(details) : ''));
}

async function openModelPopup(page) {
  return page.evaluate(`(() => {
    const button = document.querySelector('#homeControls .ctrl.model');
    if (!button) return false;
    button.click();
    return true;
  })()`);
}
async function closeModelPopup(page) {
  await page.evaluate(`window.closeMenus && window.closeMenus()`);
}
async function chooseModel(page, provider, modelName, effortIndex) {
  return page.evaluate(`(() => {
    const trigger = document.querySelector('#homeControls .ctrl.model');
    if (!window.state || !buttonIsOpen()) trigger.click();
    function buttonIsOpen(){return document.querySelector('#homeControls .mpop').classList.contains('open')}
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
async function submit(page, text, dock) {
  return page.evaluate(`(() => {
    const area = document.querySelector(${JSON.stringify(dock ? '#dockComposerWrap textarea' : '#homeComposerWrap textarea')});
    if (!area) return { error: 'composer missing' };
    area.value = ${JSON.stringify(text)};
    area.dispatchEvent(new Event('input', { bubbles: true }));
    area.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    return { clicked: true };
  })()`);
}
async function waitDone(page, previousTaskId, previousMessageCount = 0, timeoutMs = 180000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    const state = await getSession(page);
    const task = state.tasks.find((item) => item.id === state.current_task_id);
    const completed = task && task.state !== 'running' && task.state !== 'queued';
    const progressed = previousTaskId === null
      ? Boolean(task)
      : Boolean(task && task.id === previousTaskId && state.messages.length > previousMessageCount);
    if (completed && progressed) return state;
    await sleep(300);
  }
  throw new Error('task did not finish');
}
async function openSettingsProviders(page) {
  await page.evaluate(`window.openSettingsModal('providers')`);
  await waitFor(page, `document.querySelectorAll('#settingsMain [data-provider-row] [data-provider-switch]').length >= 10`, 60000, 'settings provider rows');
}
async function settingsToggle(page, providerId, enabled) {
  await page.evaluate(`(() => {
    const row = document.querySelector('#settingsMain [data-provider-row="${providerId}"]');
    if (!row) return false;
    const sw = row.querySelector('[data-provider-switch]');
    if (!sw) return false;
    const on = sw.classList.contains('on');
    if (on !== ${enabled}) sw.click();
    return true;
  })()`);
  await waitFor(page, `window.__TAURI__.core.invoke('provider_list').then((snapshot) => { const provider = snapshot.providers.find((item) => item.instance_id === ${JSON.stringify(providerId)}); return !!provider && provider.enabled === ${enabled}; })`, 60000, 'provider toggle ' + providerId);
  await waitFor(page, `window.__TAURI__.core.invoke('channel_list').then((list) => { const channel = list.find((item) => item.id === 'magpie'); return !!channel && channel.enabled === ${enabled}; })`, 60000, 'magpie channel sync ' + enabled);
  await waitFor(page, `(() => { const provider = (window.__modelProviders ? window.__modelProviders() : []).find((item) => item.key.indexOf('magpie') === 0); return ${enabled} ? !!provider : !provider; })()`, 60000, 'left rail sync ' + providerId);
}

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.rmSync('D:\\Temp\\opencode\\no-update.json', { force: true });
  await launchApp();
  let page = await connect();
  await waitBridge(page);
  const checks = [];
  const check = (name, truth, detail) => { assert(truth, name, detail); checks.push({ name, ok: true, detail }); };

  const raw = await apiModels();
  const rawById = new Map(raw.data.map((model) => [model.id, model]));
  const catalog = await page.evaluate(`window.__TAURI__.core.invoke('model_catalog')`);
  const channels = await page.evaluate(`window.__TAURI__.core.invoke('channel_list')`);
  const session = await getSession(page);
  check('builtin channel count = 17', channels.filter((channel) => channel.id.indexOf('magpie:') !== 0).length === 17, channels.map((c) => c.id));
  check('no default enabled channel without models', channels.filter((c) => c.enabled).every((c) => c.model_count > 0 && c.usable), channels.filter((c) => c.enabled).map((c) => ({ id: c.id, count: c.model_count, usable: c.usable })));
  check('session_state.model is non-empty', typeof session.model === 'string' && session.model.length > 0, session.model);
  const codearts = catalog.channels.find((channel) => channel.id === 'magpie:codearts');
  const workbuddy = catalog.channels.find((channel) => channel.id === 'magpie:workbuddy');
  check('Magpie codearts model count matches /v1/models', codearts.model_count === 1 && codearts.models[0].model_id === 'codearts/deepseek-v4.1-flash-1017', codearts);
  check('Magpie codearts thinking levels preserve source order', JSON.stringify(codearts.models[0].thinking_levels) === JSON.stringify(rawById.get('codearts/deepseek-v4.1-flash-1017').reasoning_levels), codearts.models[0].thinking_levels);
  check('Magpie workbuddy thinking levels preserve source order', JSON.stringify(workbuddy.models[0].thinking_levels) === JSON.stringify(rawById.get('workbuddy/deepseek-v4.1-flash').reasoning_levels), workbuddy.models[0].thinking_levels);
  check('Magpie multi-brand icons differ', codearts.models[0].brand_icon !== workbuddy.models[0].brand_icon, [codearts.models[0].brand_icon, workbuddy.models[0].brand_icon]);

  // Picker rails + no disabled channels.
  await openModelPopup(page);
  const rails = await page.evaluate(`[...document.querySelectorAll('#homeControls .mrail .rail-btn[data-browse]')].map((button) => button.dataset.browse)`);
  check('left rail includes Magpie and its provider subgroup', rails.includes('magpie') && rails.includes('magpie:codearts'), rails);
  check('left rail hides disabled channels', !rails.includes('deepseek') && !rails.includes('codex-cli'), rails);
  await page.screenshot('D:\\Temp\\opencode\\task2-model-popup.png');

  // Search filters the current (Magpie CodeArts) model column.
  await page.evaluate(`document.querySelector('#homeControls .mrail .rail-btn[data-browse="magpie:codearts"]').click()`);
  const searchResult = await page.evaluate(`(() => {
    const input = document.querySelector('#homeControls .msearch input');
    input.value = 'Flash 1017'; input.dispatchEvent(new Event('input', { bubbles: true }));
    const rows = [...document.querySelectorAll('#homeControls .mlist .mrow .mrow-name')].map((item) => item.textContent);
    input.value = ''; input.dispatchEvent(new Event('input', { bubbles: true }));
    return rows;
  })()`);
  check('search filters real models', searchResult.length === 1 && searchResult[0].includes('Flash 1017'), searchResult);

  // Keyboard: down/enter selects, right/left switches columns, Esc closes.
  const keyboard = await page.evaluate(`(() => {
    const input = document.querySelector('#homeControls .msearch input');
    input.focus();
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    const afterEnter = { provider: window.state.provider, model: window.state.model };
    input.focus();
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
    const inEffort = !!document.activeElement.closest('.elist');
    if (inEffort) document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
    const backInSearch = document.activeElement === input;
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    const closed = !document.querySelector('#homeControls .mpop').classList.contains('open');
    return { afterEnter, inEffort, backInSearch, closed };
  })()`);
  check('keyboard down/enter/right/left/Esc all work', keyboard.afterEnter.model && keyboard.inEffort && keyboard.backInSearch && keyboard.closed, keyboard);

  // Favorites persist through the backend.
  await openModelPopup(page);
  await page.evaluate(`document.querySelector('#homeControls .mrail .rail-btn[data-browse="magpie:codearts"]').click()`);
  const starred = await page.evaluate(`(() => {
    const row = [...document.querySelectorAll('#homeControls .mlist .mrow')].find((item) => (item.querySelector('.mrow-name') || {}).textContent === 'DeepSeek V4.1 Flash 1017');
    if (!row) return false;
    row.querySelector('.mrow-star').click();
    return true;
  })()`);
  await sleep(900);
  const favPrefs = await page.evaluate(`window.__TAURI__.core.invoke('preferences')`);
  check('favorite toggle persists to preferences', starred && favPrefs.favorite_models.some((item) => item.channel_id === 'magpie:codearts' && item.model === 'codearts/deepseek-v4.1-flash-1017'), favPrefs.favorite_models);
  const favRows = await page.evaluate(`(() => {
    document.querySelector('#homeControls .mrail .rail-btn[data-browse="fav"]').click();
    return [...document.querySelectorAll('#homeControls .mlist .mrow .mrow-name')].map((item) => item.textContent);
  })()`);
  check('favorites rail lists starred model', favRows.includes('DeepSeek V4.1 Flash 1017'), favRows);
  await closeModelPopup(page);

  // Select and persist a Magpie model + effort through the picker.
  const selected = await chooseModel(page, 'magpie:codearts', 'DeepSeek V4.1 Flash 1017', 2);
  check('picker selection resolves real model/levels', selected.provider === 'magpie:codearts' && selected.model === 'DeepSeek V4.1 Flash 1017' && selected.levels.join(',') === 'none,low,medium,high,xhigh,max', selected);
  await waitFor(page, `window.__TAURI__.core.invoke('preferences').then((prefs) => prefs.default_channel === 'magpie:codearts' && prefs.default_model === 'codearts/deepseek-v4.1-flash-1017' && prefs.default_effort === 'medium')`, 30000, 'model selection persisted with medium effort');
  const savedPrefs = await page.evaluate(`window.__TAURI__.core.invoke('preferences')`);
  check('model_select persists provider/model/effort/speed', savedPrefs.default_channel === 'magpie:codearts' && savedPrefs.default_model === 'codearts/deepseek-v4.1-flash-1017' && savedPrefs.default_effort === 'medium', savedPrefs);

  // Settings page reflects real channel status and syncs the left rail.
  await openSettingsProviders(page);
  await page.screenshot('D:\\Temp\\opencode\\task2-settings-models.png');
  const settingsRows = await page.evaluate(`[...document.querySelectorAll('#settingsMain [data-provider-row]')].map((row) => row.innerText)`);
  const realChannels = await page.evaluate(`window.__TAURI__.core.invoke('channel_list')`);
  check('settings model page lists real provider statuses', settingsRows.length >= 10 && settingsRows.some((row) => row.includes('Magpie')), settingsRows);
  check('settings provider status matches real channel state', realChannels.some((channel) => channel.id === 'magpie' && channel.enabled && channel.usable), realChannels.filter((channel) => channel.id === 'magpie' || channel.id.startsWith('magpie:')));
  await settingsToggle(page, 'magpie', false);
  await page.evaluate(`window.closeSettings && window.closeSettings(); window.closeSettingsModal && window.closeSettingsModal()`);
  await openModelPopup(page);
  const railsAfterOff = await page.evaluate(`[...document.querySelectorAll('#homeControls .mrail .rail-btn[data-browse]')].map((button) => button.dataset.browse)`);
  check('disabled provider disappears from left rail', !railsAfterOff.some((id) => id === 'magpie' || id.indexOf('magpie:') === 0), railsAfterOff);
  await closeModelPopup(page);
  await page.evaluate(`window.__TAURI__.core.invoke('provider_toggle',{instanceId:'magpie',enabled:true}).then(()=>window.__refreshModelCatalog())`);
  await sleep(1500);

  // Usage panel uses live Magpie numbers.
  await page.evaluate(`document.querySelector('#usageBtn').click()`);
  await waitFor(page, `document.querySelector('#usagePanel').classList.contains('open')`, 10000, 'usage panel');
  await sleep(3500);
  const usage = await page.evaluate(`window.__TAURI__.core.invoke('usage_snapshot')`);
  const usageText = await page.evaluate(`document.querySelector('#usagePanel').innerText`);
  const magpieGroup = usage.groups.find((group) => group.id === 'magpie');
  check('usage panel opens with today summary', usageText.includes('今日汇总'), usageText.slice(0, 200));
  check('usage comes from real Magpie quota windows', !!magpieGroup && magpieGroup.buckets.some((bucket) => bucket.state === 'known' || bucket.state === 'partial'), magpieGroup && magpieGroup.buckets.slice(0, 2));
  await page.screenshot('D:\\Temp\\opencode\\task2-usage.png');
  await page.evaluate(`document.querySelector('#usageBtn').click()`);

  // Magpie modal auto-detect shows the real catalogue.
  await openSettingsProviders(page);
  await page.evaluate(`document.querySelector('#settingsMain [data-prov-plus]').click()`);
  await sleep(300);
  await page.evaluate(`document.querySelector('[data-prov-opt="magpie"]').click()`);
  await sleep(200);
  await page.evaluate(`document.querySelector('#provNext').click()`);
  await sleep(300);
  await page.evaluate(`document.querySelector('#provNext').click()`);
  await waitFor(page, `window.provModalState && window.provModalState.magpie && window.provModalState.magpie.detected && window.provModalState.magpie.detected.found`, 60000, 'Magpie auto detection');
  const modal = await page.evaluate(`(() => ({
    models: window.provModalState.magpie.detected.models.map((model) => ({ name: model.display_name, provider: model.provider, levels: model.thinking_levels, brand: model.brand_icon, import: model.default_import })),
    text: document.querySelector('#provStepBody').innerText
  }))()`);
  check('Magpie modal imports the real model count', modal.models.length === raw.data.length, modal.models);
  check('Magpie modal preserves source thinking levels', modal.models.some((model) => model.name.includes('1017') && JSON.stringify(model.levels) === JSON.stringify(rawById.get('codearts/deepseek-v4.1-flash-1017').reasoning_levels)), modal.models);
  await page.screenshot('D:\\Temp\\opencode\\task2-magpie-config.png');
  await page.evaluate(`document.querySelector('#provCancel').click()`);
  await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);

  // Real Magpie stream + recent-list icon behaviour.
  await page.evaluate(`document.querySelector('#nav .nav-item[data-id="new"]').click()`);
  await sleep(400);
  await chooseModel(page, 'magpie:codearts', 'DeepSeek V4.1 Flash 1017', 2);
  const firstSubmit = await submit(page, '请只回复：任务二模型验证通过', false);
  assert(!firstSubmit.error, 'first submit failed', firstSubmit);
  const firstDone = await waitDone(page, null, 0, 180000);
  const firstTask = firstDone.tasks.find((task) => task.id === firstDone.current_task_id);
  check('real Magpie stream returns an assistant message', firstDone.messages.some((message) => message.role === 'assistant' && message.text.length > 0), firstDone.messages.map((m) => ({ role: m.role, length: m.text.length })));
  check('task records the real Magpie model', firstTask && firstTask.channel_id === 'magpie:codearts' && firstTask.model === 'codearts/deepseek-v4.1-flash-1017', firstTask);
  const iconBefore = await page.evaluate(`(() => { const row=[...document.querySelectorAll('#recentList .recent-item')].find((item)=>(item.querySelector('.recent-title')||{}).textContent===${JSON.stringify(firstTask.title)}); return row ? { title: row.querySelector('.recent-model-ico').title, aria: row.querySelector('.recent-model-ico').getAttribute('aria-label') } : null; })()`);
  check('recent list shows the last sent model icon', iconBefore && iconBefore.title === 'codearts/deepseek-v4.1-flash-1017', iconBefore);
  const changed = await chooseModel(page, 'magpie:workbuddy', 'DeepSeek V4.1 Flash', 1);
  const iconAfterPick = await page.evaluate(`(() => { const row=[...document.querySelectorAll('#recentList .recent-item')].find((item)=>(item.querySelector('.recent-title')||{}).textContent===${JSON.stringify(firstTask.title)}); return row ? row.querySelector('.recent-model-ico').title : null; })()`);
  check('changing model without sending keeps the recent icon', changed.model === 'DeepSeek V4.1 Flash' && iconAfterPick === 'codearts/deepseek-v4.1-flash-1017', { changed, iconAfterPick });
  const secondBaseline = await getSession(page);
  const secondSubmit = await submit(page, '请只回复：第二次发送图标更新', true);
  assert(!secondSubmit.error, 'second submit failed', secondSubmit);
  const secondDone = await waitDone(page, firstTask.id, secondBaseline.messages.length, 180000);
  const secondTask = secondDone.tasks.find((task) => task.id === secondDone.current_task_id);
  const iconAfterSend = await page.evaluate(`(() => { const row=[...document.querySelectorAll('#recentList .recent-item')].find((item)=>(item.querySelector('.recent-title')||{}).textContent===${JSON.stringify(firstTask.title)}); return row ? row.querySelector('.recent-model-ico').title : null; })()`);
  check('sending with a new model updates the recent icon', secondTask.model === 'workbuddy/deepseek-v4.1-flash' && iconAfterSend === 'workbuddy/deepseek-v4.1-flash', { model: secondTask.model, iconAfterSend });
  await page.screenshot('D:\\Temp\\opencode\\task2-chat.png');

  // Restart persistence.
  page.ws.close();
  killApp();
  await sleep(1200);
  await launchApp();
  page = await connect();
  await waitBridge(page);
  const restartPrefs = await page.evaluate(`window.__TAURI__.core.invoke('preferences')`);
  const restartSession = await getSession(page);
  const trigger = await page.evaluate(`(() => document.querySelector('#homeControls .mlabel').innerText)()`);
  check('selection survives restart', restartPrefs.default_channel === 'magpie:workbuddy' && restartPrefs.default_model === 'workbuddy/deepseek-v4.1-flash' && restartSession.model.length > 0, { restartPrefs, sessionModel: restartSession.model, trigger });
  await page.screenshot('D:\\Temp\\opencode\\task2-restart.png');

  const summary = { ok: true, checks, rawModelCount: raw.data.length, screenshots: ['D:\\Temp\\opencode\\task2-model-popup.png','D:\\Temp\\opencode\\task2-settings-models.png','D:\\Temp\\opencode\\task2-usage.png','D:\\Temp\\opencode\\task2-magpie-config.png','D:\\Temp\\opencode\\task2-chat.png','D:\\Temp\\opencode\\task2-restart.png'] };
  fs.writeFileSync(RESULT, JSON.stringify(summary, null, 2));
  console.log('TASK2 UI VERIFY OK');
  console.log(JSON.stringify(summary, null, 2));
  page.ws.close();
  process.exit(0);
})().catch(async (error) => {
  console.error('TASK2 UI VERIFY FAILED:', error && error.stack || error);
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
      fs.writeFileSync('D:\\Temp\\opencode\\task2-verify-failure.png', Buffer.from(shot.data, 'base64'));
    }
  } catch (inner) { console.error('debug capture failed:', inner.message); }
  killApp();
  process.exit(1);
});
