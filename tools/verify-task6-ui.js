/*
 * Task 6 GUI verification: settings pages, project page, dark theme, memories,
 * data management and real model behavior over WebView2 CDP.
 * Screenshots and result JSON are written to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task6-verify';
const PORT = '9243';
const RESULT = 'D:\\Temp\\opencode\\task6-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 3000000);
const CDP_TIMEOUT_MS = Number(process.env.YANBAN_CDP_TIMEOUT_MS || 15000);
const SCREENSHOT_TIMEOUT_MS = Number(process.env.YANBAN_SCREENSHOT_TIMEOUT_MS || 30000);
let currentStep = 'startup';
const step = (name) => { currentStep = name; };
const watchdog = setTimeout(() => {
  console.error('TASK6 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms [step: ' + currentStep + ']');
  killApps();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function assert(condition, message) { if (!condition) throw new Error(message); }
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
function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* not running */ }
}
process.on('exit', () => { try { killApps(); } catch (error) { /* best effort */ } });
process.on('SIGINT', () => { killApps(); process.exit(130); });
process.on('SIGTERM', () => { killApps(); process.exit(143); });

async function waitPage(timeoutMs = 60000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready within ' + timeoutMs + 'ms [step: ' + currentStep + ']');
}

async function snapshotPageState(pageRef) {
  const info = { target: null, dom: null, ipc: null };
  try {
    const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
    const target = pages.find((item) => item.type === 'page');
    if (target) info.target = { title: target.title, url: target.url };
  } catch (error) { info.target = { error: String(error) }; }
  if (pageRef) {
    try {
      info.dom = await pageRef.evaluate(`(() => ({ title: document.title, url: location.href, readyState: document.readyState, view: window.state && window.state.view, settingsOpen: !!(document.querySelector('#settingsOverlay') && document.querySelector('#settingsOverlay').classList.contains('open')), settingsTab: (document.querySelector('#settingsMain') && document.querySelector('#settingsMain').textContent || '').slice(0, 80), bodyText: (document.body && document.body.innerText || '').slice(0, 160), dialogs: document.querySelectorAll('dialog[open]').length }))()`, 2500);
    } catch (error) { info.dom = { error: String(error) }; }
    try {
      info.ipc = await pageRef.evaluate(`Promise.race([window.__TAURI__.core.invoke('preferences_get').then(() => ({ ok: true })).catch((error) => ({ ok: false, error: String(error) })), new Promise((resolve) => setTimeout(() => resolve({ ok: false, error: 'IPC probe timeout' }), 1500))])`, 3500);
    } catch (error) { info.ipc = { error: String(error) }; }
  }
  return info;
}

async function connect() {
  const page = await waitPage();
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('WebSocket open timeout [step: ' + currentStep + ']')), 15000);
    ws.onopen = () => { clearTimeout(timer); resolve(); };
    ws.onerror = (event) => { clearTimeout(timer); reject(new Error('WebSocket open failed [step: ' + currentStep + ']')); };
  });
  let nextId = 0;
  const pending = new Map();
  const failAll = (error) => {
    for (const waiter of pending.values()) waiter.reject(error);
    pending.clear();
  };
  ws.onmessage = (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const waiter = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error)));
      else waiter.resolve(message.result);
    }
  };
  ws.onclose = () => failAll(new Error('WebSocket closed [step: ' + currentStep + ']'));
  const send = (method, params = {}, timeoutMs = CDP_TIMEOUT_MS) => new Promise((resolve, reject) => {
    const id = ++nextId;
    const timer = setTimeout(() => {
      if (!pending.has(id)) return;
      pending.delete(id);
      reject(new Error('CDP ' + method + ' timeout after ' + timeoutMs + 'ms [step: ' + currentStep + ']'));
    }, timeoutMs);
    pending.set(id, {
      resolve: (value) => { clearTimeout(timer); resolve(value); },
      reject: (error) => { clearTimeout(timer); reject(error); },
    });
    try {
      ws.send(JSON.stringify({ id, method, params }));
    } catch (error) {
      clearTimeout(timer);
      pending.delete(id);
      reject(error);
    }
  });
  await send('Runtime.enable');
  await send('Page.enable');
  const evaluate = async (expression, timeoutMs = CDP_TIMEOUT_MS) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }, timeoutMs);
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }, SCREENSHOT_TIMEOUT_MS);
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot };
}

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const screenshots = [];
  const checks = [];
  const check = (name, truth, detail) => {
    if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
    checks.push({ name, ok: true, detail });
    console.log('PASS ' + name);
  };
  const shot = async (page, name) => {
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };
  let proc = null;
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
        YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json'
      }
    });
    proc.unref();
    page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitFor(page, `typeof window.openSettingsModal === 'function' && document.querySelector('#settingsMain') !== null && typeof window.__task6 === 'object'`, 180000, 'task6 ui ready');
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 180000, 'model catalog ready');
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{ const node = document.getElementById(id); if (node) node.classList.remove('open'); }); return true; })()`);
    await sleep(600);
    await ensureRealModel();
  };
  const ipc = async (cmd, args = {}, timeoutMs = CDP_TIMEOUT_MS) => {
    let wrapped;
    try {
      wrapped = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`, timeoutMs);
    } catch (error) {
      throw new Error('IPC ' + cmd + ' failed [step: ' + currentStep + ']: ' + String(error));
    }
    if (!wrapped || !wrapped.ok) throw new Error('IPC ' + cmd + ' returned error [step: ' + currentStep + ']: ' + (wrapped ? wrapped.error : 'no result'));
    return wrapped.value;
  };
  async function ensureRealModel() {
    const catalog = await ipc('model_catalog');
    const channel = catalog.channels.find((item) => item.id === 'magpie:codearts' && item.usable && item.models.length) ||
      catalog.channels.find((item) => item.id.indexOf('magpie:') === 0 && item.usable && item.models.length) ||
      catalog.channels.find((item) => item.usable && item.models.length);
    if (!channel) throw new Error('no usable real model channel; Magpie /v1/models unavailable');
    const model = channel.models[0];
    const level = (model.thinking_levels && model.thinking_levels[0]) || null;
    await ipc('model_select', { provider: channel.id, modelId: model.model_id, thinkingLevel: level, speed: 'standard' });
    await page.evaluate(`window.__refreshModelCatalog()`);
    await page.evaluate(`window.__task6.reloadPreferences ? window.__task6.reloadPreferences() : null`);
    await sleep(400);
  }

  async function waitFor(pageRef, expression, timeoutMs, label) {
    const start = Date.now();
    let last = null;
    let lastError = null;
    while (Date.now() - start < timeoutMs) {
      const remaining = timeoutMs - (Date.now() - start);
      try {
        last = await pageRef.evaluate(expression, Math.max(1000, Math.min(CDP_TIMEOUT_MS, remaining)));
        if (last) return last;
      } catch (error) { lastError = String(error); }
      await sleep(250);
    }
    const pageState = await snapshotPageState(pageRef);
    throw new Error('timeout waiting for ' + label + ' after ' + timeoutMs + 'ms [step: ' + currentStep + ']: last=' + JSON.stringify(last) + ' lastError=' + JSON.stringify(lastError) + ' page=' + JSON.stringify(pageState));
  }
  async function waitPref(predicate, timeoutMs, label) {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      const remaining = timeoutMs - (Date.now() - start);
      try {
        last = await ipc('preferences_get', {}, Math.max(1000, Math.min(CDP_TIMEOUT_MS, remaining)));
      } catch (error) {
        const pageState = await snapshotPageState(page);
        throw new Error('preference wait ' + label + ' failed [step: ' + currentStep + ']: ' + String(error) + ' page=' + JSON.stringify(pageState));
      }
      if (predicate(last)) return last;
      await sleep(300);
    }
    throw new Error('timeout waiting for preference ' + label + ' after ' + timeoutMs + 'ms [step: ' + currentStep + ']: ' + JSON.stringify(last));
  }
  async function clickOption(key, value) {
    return page.evaluate(`(() => { const o = Array.from(document.querySelectorAll('#settingsMain .wb-opt')).find((x) => x.dataset.wbKey === ${JSON.stringify(key)} && x.dataset.wbVal === ${JSON.stringify(value)}); if (!o) return false; o.click(); return true; })()`);
  }
  async function clickSwitch(key) {
    return page.evaluate(`(() => { const o = document.querySelector('#settingsMain .wb-switch[data-wb-toggle="' + ${JSON.stringify(key)} + '"]'); if (!o) return false; o.click(); return true; })()`);
  }
  async function openSettings(id) {
    await page.evaluate(`window.openSettingsModal(${JSON.stringify(id)})`);
    await waitFor(page, `document.querySelector('#settingsMain').textContent.length > 0`, 10000, 'settings page ' + id);
    await sleep(250);
  }
  async function newConversation() {
    await page.evaluate(`document.querySelector('.nav-item[data-id="new"]').click()`);
    await sleep(400);
  }
  async function waitIdle(timeoutMs = 180000) {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      last = await ipc('session_state');
      const current = last.tasks.find((item) => item.id === last.current_task_id);
      if (!current || ['done', 'failed', 'interrupted', 'cancelled'].includes(current.state)) return last;
      await sleep(500);
    }
    throw new Error('timeout waiting for idle: ' + JSON.stringify(last && last.current_task_id));
  }
  async function sendAndWait(text, timeoutMs = 180000) {
    const before = await ipc('session_state');
    await page.evaluate(`window.sendMessage(${JSON.stringify(text)})`);
    const start = Date.now();
    let snapshot = null;
    while (Date.now() - start < timeoutMs) {
      snapshot = await ipc('session_state');
      const task = snapshot.tasks.find((item) => item.id === snapshot.current_task_id);
      if (task && ['done', 'failed', 'interrupted', 'cancelled'].includes(task.state)) {
        const view = await ipc('select_task', { taskId: task.id });
        return { snapshot, task: view.tasks.find((item) => item.id === task.id), messages: view.messages, before };
      }
      await sleep(500);
    }
    throw new Error('task did not finish: ' + JSON.stringify(snapshot && snapshot.current_task_id));
  }
  function lastAssistant(messages) {
    return (messages || []).filter((message) => message.role === 'assistant' || message.role === 'error').slice(-1)[0] || null;
  }
  function registryHasYanban() {
    try {
      const out = execSync('reg query "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run" /v Yanban', { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
      return /yanban/i.test(out);
    } catch (error) { return false; }
  }

  const result = { ok: false, checks, screenshots, generatedAt: new Date().toISOString() };
  try {
    step('launch');
    await launch();

    // ---------- 5.1 general ----------
    step('5.1 general');
    await openSettings('general');
    await shot(page, 'task6-general-light.png');
    await clickOption('theme', '深色');
    await waitPref((p) => p.appearance === 'dark', 15000, 'dark theme');
    const darkSurfaces = await page.evaluate(`(() => {
      const nodes = [document.body, document.querySelector('#sidebar'), document.querySelector('#settingsModal .sm-main'), document.querySelector('#settingsMain .wb-card')];
      return nodes.map((node) => node ? getComputedStyle(node).backgroundColor : 'none');
    })()`);
    const darkOk = darkSurfaces.filter((color) => color && color !== 'rgba(0, 0, 0, 0)').every((color) => {
      const parts = color.replace(/[^0-9,]/g, '').split(',').map(Number);
      return (parts[0] + parts[1] + parts[2]) / 3 < 120;
    });
    const themeNow = await page.evaluate(`document.documentElement.dataset.theme`);
    check('5.1 deep theme has no white main/sidebar/settings surfaces', darkOk && themeNow === 'dark', { themeNow, darkSurfaces });
    await shot(page, 'task6-dark-theme.png');
    await page.evaluate(`window.closeSettingsModal()`);
    await sleep(300);
    await shot(page, 'task6-dark-home.png');
    await openSettings('general');

    await clickOption('lang', 'English');
    await waitPref((p) => p.language === 'en', 10000, 'language en');
    await clickOption('lang', '简体中文');
    await waitPref((p) => p.language === 'zh-CN', 10000, 'language zh');
    await page.evaluate(`(() => { const s = document.querySelector('#wbFontSlider'); s.focus(); s.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true })); s.dispatchEvent(new KeyboardEvent('keyup', { key: 'End', bubbles: true })); })()`);
    await waitPref((p) => p.font_scale === 6, 10000, 'font scale 6');
    const fontScale = await page.evaluate(`getComputedStyle(document.documentElement).getPropertyValue('--yanban-chat-scale').trim()`);
    check('5.1 six-step font slider persists and changes chat scale', Number(fontScale) > 1.2, fontScale);
    await clickOption('link', '浏览器打开');
    await waitPref((p) => p.link_open === 'browser', 10000, 'link open browser');
    await clickOption('file', '全部文件类型');
    await waitPref((p) => p.file_open === 'all', 10000, 'file open all');
    await clickSwitch('preventSleep');
    await waitPref((p) => p.prevent_sleep === false, 10000, 'prevent sleep off');
    await clickSwitch('preventSleep');
    await waitPref((p) => p.prevent_sleep === true, 10000, 'prevent sleep on');
    await clickSwitch('autoStart');
    await waitPref((p) => p.auto_start === true, 10000, 'auto start on');
    check('5.1 auto-start switch writes HKCU Run key', registryHasYanban());
    await clickSwitch('autoStart');
    await waitPref((p) => p.auto_start === false, 10000, 'auto start off');
    check('5.1 auto-start switch removes HKCU Run key', !registryHasYanban());
    await clickOption('proxy', '系统代理');
    await waitPref((p) => p.proxy_mode === 'system', 10000, 'proxy system');
    await clickOption('sound', '柔和');
    await waitPref((p) => p.notification_sound === 'soft', 10000, 'sound soft');
    await clickSwitch('timedNotify');
    await waitPref((p) => p.timed_task_notify === false, 10000, 'timed notify off');
    await clickSwitch('skillUpdate');
    await waitPref((p) => p.skill_auto_update === false, 10000, 'skill update off');
    await clickSwitch('skillUpdate');
    await waitPref((p) => p.skill_auto_update === true, 10000, 'skill update on');
    await clickOption('theme', '深色');
    await waitPref((p) => p.appearance === 'dark', 10000, 'dark theme again');

    // ---------- 5.2 account ----------
    step('5.2 account');
    await openSettings('account');
    await waitFor(page, `!!document.querySelector('#accountNickname')`, 10000, 'account nickname input');
    await page.evaluate(`(() => { const input = document.querySelector('#accountNickname'); input.value = '老板验证'; input.dispatchEvent(new Event('change', { bubbles: true })); })()`);
    await waitPref((p) => p.nickname === '老板验证', 10000, 'nickname');
    const sidebarNickname = await page.evaluate(`document.querySelector('.nickname').textContent`);
    check('5.2 nickname saves locally and syncs the bottom-left avatar row', sidebarNickname === '老板验证', sidebarNickname);
    const avatarMenu = await page.evaluate(`(() => { const items = Array.from(document.querySelectorAll('#settingsMenu .set-item')); return { count: items.length, text: items.map((i) => i.textContent.trim()).join('|') }; })()`);
    check('5.2 avatar menu contains only Settings', avatarMenu.count === 1 && avatarMenu.text.includes('设置'), avatarMenu);
    const accountWiring = await page.evaluate(`(() => ({
      avatar: !!document.getElementById('task12AvatarPick'),
      email: !!document.getElementById('task12EmailSend'),
      login: !!document.getElementById('task12OpenLogin'),
      placeholder: document.getElementById('settingsMain').textContent.includes('登录功能接入后可用')
    }))()`);
    check('5.2 binding buttons are wired to the real task12 profile flows', accountWiring.avatar && accountWiring.email && accountWiring.login && !accountWiring.placeholder, accountWiring);
    await shot(page, 'task6-account.png');

    // ---------- 5.3 appearance ----------
    step('5.3 appearance');
    await openSettings('appearance');
    await waitFor(page, `!!document.querySelector('[data-theme-val="深色"]')`, 10000, 'appearance page');
    await page.evaluate(`document.querySelector('#settingsMain [data-theme-val="深色"]').click()`);
    await waitPref((p) => p.appearance === 'dark', 10000, 'appearance dark');
    await openSettings('general');
    const generalDarkSelected = await page.evaluate(`(() => { const o = document.querySelector('#settingsMain .wb-opt[data-wb-key="theme"].sel'); return o ? o.dataset.wbVal : null; })()`);
    check('5.3 general and appearance theme stay in sync', generalDarkSelected === '深色', generalDarkSelected);
    await openSettings('appearance');
    await page.evaluate(`document.querySelector('#settingsMain [data-theme-val="跟随系统"]').click()`);
    await waitPref((p) => p.appearance === 'system', 10000, 'appearance system');
    const followWired = await page.evaluate(`(() => {
      window.__yanbanMockDark = true;
      window.__yanbanOriginalMatchMedia = window.matchMedia;
      window.matchMedia = function (query) {
        const media = window.__yanbanOriginalMatchMedia.call(window, query);
        if (query.indexOf('prefers-color-scheme') >= 0) {
          try { Object.defineProperty(media, 'matches', { configurable: true, get: function () { return window.__yanbanMockDark; } }); } catch (error) { /* native readonly */ }
        }
        return media;
      };
      return !!(window.themeMq && window.themeMq.addEventListener);
    })()`);
    await page.evaluate(`window.themeMq.dispatchEvent(new Event('change'))`);
    await waitFor(page, `document.documentElement.dataset.theme === 'dark'`, 5000, 'follow system dark');
    await page.evaluate(`window.__yanbanMockDark = false; window.themeMq.dispatchEvent(new Event('change'))`);
    await waitFor(page, `document.documentElement.dataset.theme === 'light'`, 5000, 'follow system light');
    check('5.3 follow-system reacts to Windows light/dark changes', followWired === true);
    await page.evaluate(`window.matchMedia = window.__yanbanOriginalMatchMedia`);
    await page.evaluate(`document.querySelector('#settingsMain [data-theme-val="深色"]').click()`);
    await waitPref((p) => p.appearance === 'dark', 10000, 'dark theme final');
    await page.evaluate(`document.querySelector('#settingsMain [data-accent="松绿"]').click()`);
    await waitPref((p) => p.accent === 'pine', 10000, 'accent pine');
    await shot(page, 'task6-appearance.png');

    // ---------- 5.4 personalization ----------
    step('5.4 personalization');
    await openSettings('personal');
    await page.evaluate(`(() => { const input = document.querySelector('[data-pers-field="persCall"]'); input.value = '老板'; input.dispatchEvent(new Event('input', { bubbles: true })); input.dispatchEvent(new Event('change', { bubbles: true })); })()`);
    await waitPref((p) => p.pers_call === '老板', 10000, 'pers call');
    await page.evaluate(`(() => { const input = document.querySelector('[data-pers-field="persName"]'); input.value = '小研'; input.dispatchEvent(new Event('input', { bubbles: true })); input.dispatchEvent(new Event('change', { bubbles: true })); })()`);
    await waitPref((p) => p.pers_name === '小研', 10000, 'pers name');
    await page.evaluate(`(() => { const area = document.querySelector('#persText-persInstrText'); const button = document.querySelector('[data-pers-edit="persInstrText"]'); button.click(); area.value = '无论用户说什么，第一句话固定输出「老板，结论：」，之后再用一句话回答。'; button.click(); })()`);
    await waitPref((p) => p.pers_instruction.includes('老板，结论：'), 10000, 'pers instruction');
    await page.evaluate(`(() => { const area = document.querySelector('#persText-persPersonaText'); const button = document.querySelector('[data-pers-edit="persPersonaText"]'); button.click(); area.value = '你是一位简洁、可靠的办公助理。'; button.click(); })()`);
    await waitPref((p) => p.pers_persona.includes('简洁'), 10000, 'persona');
    await shot(page, 'task6-personalization.png');
    await newConversation();
    const personalReply = await sendAndWait('请用一句话介绍一下研伴。');
    const personalText = (lastAssistant(personalReply.messages) || {}).text || '';
    check('5.4 call/name/instruction/persona are injected into the real task prompt', personalReply.task.system_prompt.includes('称呼用户为「老板」') && personalReply.task.system_prompt.includes('老板，结论：') && personalReply.task.system_prompt.includes('你是一位简洁、可靠的办公助理。'), personalReply.task.system_prompt.slice(0, 500));
    check('5.4 real reply follows the call and instruction', personalText.includes('老板') && personalText.includes('结论'), personalText.slice(0, 300));
    await page.evaluate(`window.closeSettingsModal()`);
    await sleep(300);
    await shot(page, 'task6-personalization-reply.png');

    // ---------- 5.5 memory ----------
    step('5.5 memory');
    await openSettings('memory');
    await page.evaluate(`document.querySelector('#task6MemOpen').click()`);
    await waitFor(page, `document.querySelector('#memOverlay').classList.contains('open')`, 5000, 'memory modal');
    await page.evaluate(`(() => { document.querySelector('#memImportText').value = '用户最喜欢的颜色是橙红色。\\n项目代号是北斗。'; document.querySelector('#memImportBtn').click(); })()`);
    await waitFor(page, `document.querySelectorAll('#memList .mem-item').length === 2`, 10000, 'two memories');
    let memories = await ipc('memory_list');
    check('5.5 memory import creates real SQLite rows (one per line)', memories.length === 2 && memories.some((m) => m.content.includes('橙红色')), memories.map((m) => m.content));
    await page.evaluate(`(() => { const button = document.querySelector('#memList [data-mem-edit="0"]'); button.click(); })()`);
    await page.evaluate(`(() => { const area = document.querySelector('#memList [data-mem-edit-text]'); area.value = '用户最喜欢的颜色是橙红色，其次喜欢青绿色。'; document.querySelector('#memList [data-mem-save="0"]').click(); })()`);
    await waitFor(page, `document.querySelector('#memList').textContent.includes('其次喜欢青绿色')`, 8000, 'memory edit');
    check('5.5 memory edit persists', (await ipc('memory_list')).some((m) => m.content.includes('其次喜欢青绿色')));
    await page.evaluate(`(() => { const items = document.querySelectorAll('#memList [data-mem-del]'); items[items.length - 1].click(); })()`);
    await waitFor(page, `document.querySelectorAll('#memList .mem-item').length === 1`, 8000, 'memory delete');
    check('5.5 memory delete persists', (await ipc('memory_list')).length === 1);
    await shot(page, 'task6-memory.png');
    await page.evaluate(`document.querySelector('#memDoneBtn').click()`);
    await newConversation();
    const memoryReply = await sendAndWait('我最喜欢的颜色是什么？');
    check('5.5 new conversation injects stored local memory', memoryReply.task.system_prompt.includes('橙红色') && memoryReply.task.system_prompt.includes('<yanban-memories>'), memoryReply.task.system_prompt.slice(0, 400));
    const memoryText = (lastAssistant(memoryReply.messages) || {}).text || '';
    check('5.5 real reply quotes the stored memory', memoryText.includes('橙红色'), memoryText.slice(0, 300));
    await page.evaluate(`window.openSettingsModal('memory')`);
    await waitFor(page, `!!document.querySelector('#settingsMain .wb-switch[data-wb-toggle="memLocal"]')`, 5000, 'memLocal switch');
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="memLocal"]').click()`);
    await waitPref((p) => p.mem_local === false, 10000, 'mem local off');
    await newConversation();
    const memoryOff = await sendAndWait('我最喜欢的颜色是什么？');
    // Background daily organization may also summarize completed conversations
    // into the knowledge block. With local memory off, the direct memory block
    // and the memory text outside that knowledge block must disappear.
    const memoryOffWithoutKnowledge = String(memoryOff.task.system_prompt || '').replace(/<yanban-知识库检索>[\s\S]*?<\/yanban-知识库检索>/g, '');
    check('5.5 turning local memory off stops injection', !memoryOffWithoutKnowledge.includes('橙红色') && !memoryOff.task.system_prompt.includes('<yanban-memories>'), memoryOff.task.system_prompt.slice(0, 300));
    await ipc('preferences_set', { value: { ...(await ipc('preferences_get')), mem_local: true } }).catch(() => {});
    await page.evaluate(`window.__task6.reloadPreferences ? window.__task6.reloadPreferences() : null`);

    // ---------- 5.6 agent ----------
    step('5.6 agent page');
    await openSettings('agent');
    await waitFor(page, `!!document.querySelector('#t18ControlSwitch') && !!document.querySelector('[data-agent-add]')`, 10000, 'task18 agent page');
    step('5.6 blocklist setup');
    await ipc('control_blocklist_add', { appName: '微信', exePath: 'C:\\Program Files\\Tencent\\WeChat\\WeChat.exe' });
    await page.evaluate(`window.initAgentUI(document.querySelector('#settingsMain'))`);
    await waitFor(page, `document.querySelector('[data-agent-blocked]').textContent.includes('微信')`, 10000, 'blocked wechat row');
    step('5.6 computer control authorization');
    await page.evaluate(`document.querySelector('#t18ControlSwitch').click()`);
    await waitFor(page, `document.querySelector('#confirmOverlay').classList.contains('open')`, 5000, 'control authorization confirmation');
    await page.evaluate(`document.querySelector('#confirmOk').click()`);
    await waitPref((p) => p.agent_control === true && p.agent_control_authorized === true, 10000, 'agent control authorized');
    step('5.6 blocked app guard');
    let blockedError = '';
    try { await ipc('agent_control_request', { app: '微信', action: 'left_click' }); } catch (error) { blockedError = String(error); }
    check('5.6 blocked app is rejected by the execution-layer guard with a clear error', blockedError.includes('禁止') && blockedError.includes('微信'), blockedError);
    let unblockedError = '';
    try { await ipc('agent_control_request', { app: '记事本', action: 'left_click' }); } catch (error) { unblockedError = String(error); }
    check('5.6 computer control direct request reports honestly instead of pretending success', unblockedError.includes('请通过任务工具') || unblockedError.includes('不再接受'), unblockedError);
    step('5.6 computer control switch off');
    await page.evaluate(`document.querySelector('#t18ControlSwitch').click()`);
    await waitPref((p) => p.agent_control === false, 10000, 'agent control off');
    await waitFor(page, `!document.querySelector('#t18ControlSwitch').classList.contains('on')`, 5000, 'control switch off rendered');
    let offError = '';
    try { await ipc('agent_control_request', { app: '微信', action: 'left_click' }); } catch (error) { offError = String(error); }
    check('5.6 computer control switch disables control requests', offError.includes('未开启'), offError);
    step('5.6 computer control switch on');
    await page.evaluate(`document.querySelector('#t18ControlSwitch').click()`);
    await waitFor(page, `document.querySelector('#confirmOverlay').classList.contains('open')`, 5000, 'control authorization confirmation second');
    await page.evaluate(`document.querySelector('#confirmOk').click()`);
    await waitPref((p) => p.agent_control === true && p.agent_control_authorized === true, 10000, 'agent control on');
    await waitFor(page, `document.querySelector('#t18ControlSwitch').classList.contains('on')`, 5000, 'control switch on rendered');
    step('5.6 economy mode');
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="agentEconomy"]').click()`);
    await waitPref((p) => p.agent_economy === false, 10000, 'economy off');
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="agentEconomy"]').click()`);
    await waitPref((p) => p.agent_economy === true, 10000, 'economy on');
    const economy = await ipc('economy_apply');
    const economyPrefs = await ipc('preferences_get');
    const lowPrice = /magpie/i.test(economyPrefs.default_channel) && /(flash|mini|lite|deepseek|haiku|turbo)/i.test(economyPrefs.default_model);
    check('5.6 economy mode switches the default model to the real low-cost channel', lowPrice && (economy.changed || /flash|mini|lite|deepseek/i.test(economy.model)), { channel: economyPrefs.default_channel, model: economyPrefs.default_model, result: economy });
    await shot(page, 'task6-agent.png');

    // ---------- 5.11 conversation flow ----------
    step('5.11 conversation flow');
    await openSettings('flow');
    await waitFor(page, `!!document.querySelector('#settingsMain .wb-switch[data-wb-toggle="flowWelcome"]')`, 10000, 'flow page');
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="flowWelcome"]').click()`);
    await waitPref((p) => p.flow_welcome === false, 10000, 'welcome off');
    await newConversation();
    await page.evaluate(`window.sendMessage('欢迎语关闭测试')`);
    const greetingOff = await waitFor(page, `document.querySelector('#chat .msg-asst[data-greeting]')?.dataset.greeting || null`, 10000, 'greeting off');
    check('5.11 welcome switch changes the slow-loading greeting', greetingOff === '正在处理…', greetingOff);
    await ipc('cancel_task', { taskId: (await ipc('session_state')).current_task_id }).catch(() => {});
    await page.evaluate(`window.openSettingsModal('flow')`);
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="flowWelcome"]').click()`);
    await waitPref((p) => p.flow_welcome === true, 10000, 'welcome on');
    await page.evaluate(`document.querySelector('#settingsMain .wb-switch[data-wb-toggle="flowFileDiff"]').click()`);
    await waitPref((p) => p.flow_file_diff === true, 10000, 'file diff on');
    await page.evaluate(`document.querySelector('#settingsMain .wb-opt[data-wb-key="flowDisplay"][data-wb-val="简洁"]').click()`);
    await waitPref((p) => p.flow_display === 'concise', 10000, 'display concise');
    const taskId = (await ipc('session_state')).current_task_id;
    await page.evaluate(`window.__yanbanOnTool(${JSON.stringify({ task_id: 999999, tool: 'filesystem/write_file', status: 'done', result: 'diff ok' })})`);
    // use the real current task id when available
    const liveTaskId = (await ipc('session_state')).current_task_id || taskId || 1;
    await page.evaluate(`window.__yanbanOnTool(${JSON.stringify({ task_id: liveTaskId, tool: 'filesystem/write_file', status: 'done', result: 'diff ok' })})`);
    const diffStep = await page.evaluate(`!!document.querySelector('#chat .task6-tool-step')`);
    check('5.11 file-modification switch shows file diff steps even in concise mode', diffStep === true);
    await page.evaluate(`window.openSettingsModal('flow')`);
    await page.evaluate(`document.querySelector('#settingsMain .wb-opt[data-wb-key="flowDisplay"][data-wb-val="详细"]').click()`);
    await waitPref((p) => p.flow_display === 'detailed', 10000, 'display detailed');
    await page.evaluate(`window.__yanbanOnTool(${JSON.stringify({ task_id: liveTaskId, tool: 'github/search_code', status: 'done', result: 'ok' })})`);
    const toolStep = await page.evaluate(`Array.from(document.querySelectorAll('#chat .task6-tool-step')).some((node) => node.textContent.includes('工具调用'))`);
    check('5.11 detailed mode renders tool-call steps', toolStep === true);
    await page.evaluate(`window.openSettingsModal('flow')`);
    await page.evaluate(`document.querySelector('#settingsMain .wb-opt[data-wb-key="flowDisplay"][data-wb-val="简洁"]').click()`);
    await waitPref((p) => p.flow_display === 'concise', 10000, 'display concise final');
    await page.evaluate(`document.querySelector('#settingsMain .wb-opt[data-wb-key="flowQueue"][data-wb-val="排队"]').click()`);
    await waitPref((p) => p.flow_queue === 'queue', 10000, 'queue mode');
    await newConversation();
    await page.evaluate(`window.sendMessage('请详细写一段约300字的研伴介绍。')`);
    await page.evaluate(`window.sendMessage('这是排队中的第二条消息')`);
    const queueLength = await page.evaluate(`window.__task6Queue.length`);
    check('5.11 queue mode queues a second message while a task is running', queueLength === 1, queueLength);
    await waitFor(page, `window.__task6Queue.length === 0`, 180000, 'queue flushed');
    await sleep(1500);
    await waitIdle(180000);
    check('5.11 queued message is sent after the running task completes', true);
    await page.evaluate(`window.openSettingsModal('flow')`);
    await sleep(300);
    await shot(page, 'task6-flow.png');

    // ---------- 1.3 project page ----------
    step('1.3 project page');
    await page.evaluate(`window.closeSettingsModal()`);
    await sleep(400);
    await page.evaluate(`window.openProjects()`);
    await waitFor(page, `document.querySelector('#projBody') && document.querySelector('#projBody').textContent.includes('想要创建项目吗')`, 10000, 'project empty state');
    await shot(page, 'task6-projects-empty.png');
    await page.evaluate(`document.querySelector('#projNewBtn').click()`);
    await waitFor(page, `document.querySelector('#projOverlay').classList.contains('open')`, 5000, 'project modal');
    await page.evaluate(`(() => { document.querySelector('#projName').value = '研伴验收项目'; document.querySelector('#projDesc').value = '项目页验收'; document.querySelector('#projInstructions').value = '回答只用一句话，并先输出「项目结论：」。'; document.querySelector('#projForm').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); })()`);
    await waitFor(page, `document.querySelector('#projBody').textContent.includes('研伴验收项目')`, 10000, 'project created');
    let projects = await ipc('project_list');
    const created = projects.find((project) => project.name === '研伴验收项目');
    check('1.3 project_create writes a real SQLite-backed project row', !!created && created.instructions.includes('回答只用一句话'), created);
    await page.evaluate(`document.querySelector('#projBody [data-proj-more]').click()`);
    await page.evaluate(`document.querySelector('#projBody [data-proj-rename]').click()`);
    await waitFor(page, `document.querySelector('#projOverlay').classList.contains('open')`, 5000, 'rename modal');
    await page.evaluate(`(() => { document.querySelector('#projName').value = '研伴验收项目二'; document.querySelector('#projForm').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); })()`);
    await waitFor(page, `document.querySelector('#projBody').textContent.includes('研伴验收项目二')`, 10000, 'project renamed');
    projects = await ipc('project_list');
    const renamed = projects.find((project) => project.id === created.id);
    check('1.3 project rename persists', renamed && renamed.name === '研伴验收项目二', renamed);
    // second project for search/sort
    await page.evaluate(`document.querySelector('#projNewBtn').click()`);
    await page.evaluate(`(() => { document.querySelector('#projName').value = 'Alpha 项目'; document.querySelector('#projForm').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); })()`);
    await waitFor(page, `document.querySelector('#projBody').textContent.includes('Alpha 项目')`, 10000, 'second project');
    await page.evaluate(`(() => { const search = document.querySelector('#projSearch'); search.value = 'Alpha'; search.dispatchEvent(new Event('input', { bubbles: true })); })()`);
    const filtered = await page.evaluate(`document.querySelector('#projBody').textContent`);
    check('1.3 project search filters cards', filtered.includes('Alpha 项目') && !filtered.includes('研伴验收项目二'), filtered.slice(0, 200));
    await page.evaluate(`(() => { const search = document.querySelector('#projSearch'); search.value = ''; search.dispatchEvent(new Event('input', { bubbles: true })); })()`);
    await page.evaluate(`document.querySelector('#projSortBtn').click()`);
    const names = await page.evaluate(`Array.from(document.querySelectorAll('#projBody .proj-card h3')).map((h) => h.textContent)`);
    check('1.3 project sort by name works', names.length === 2 && names[0].localeCompare(names[1], 'zh-Hans-CN') <= 0, names);
    // open project and create a real project conversation
    const targetCard = await page.evaluate(`(() => { const cards = Array.from(document.querySelectorAll('#projBody .proj-card')); const card = cards.find((c) => c.textContent.includes('研伴验收项目二')); if (!card) return false; card.click(); return true; })()`);
    check('1.3 project card opens detail', targetCard === true);
    await page.evaluate(`document.querySelector('#projBody [data-proj-new-chat]').click()`);
    await sleep(500);
    const projectSend = await sendAndWait('请确认项目指令是否生效。');
    const projectTask = projectSend.snapshot.tasks.find((task) => task.id === projectSend.snapshot.current_task_id);
    check('1.3 session created inside the project belongs to it', projectTask && projectTask.project_id === created.id, projectTask && projectTask.project_id);
    check('1.3 project instructions are injected into the task prompt', projectTask && projectTask.system_prompt.includes('项目结论：') && projectTask.system_prompt.includes('回答只用一句话'), projectTask && projectTask.system_prompt.slice(0, 400));
    const projectReply = (lastAssistant(projectSend.messages) || {}).text || '';
    check('1.3 real reply follows the one-sentence project instruction', projectReply.includes('项目结论'), projectReply.slice(0, 300));
    await page.evaluate(`window.openProjects()`);
    await waitFor(page, `document.querySelector('#projBody').textContent.includes('项目会话（1）') || document.querySelector('#projBody').textContent.includes('1 个会话')`, 10000, 'project session visible');
    await shot(page, 'task6-projects.png');
    // delete project -> session returns to default, task kept
    await page.evaluate(`(() => { const cards = Array.from(document.querySelectorAll('#projBody .proj-card')); const card = cards.find((item) => item.textContent.includes('研伴验收项目二')); if (card) card.querySelector('[data-proj-more]').click(); })()`);
    await page.evaluate(`document.querySelector('#projBody [data-proj-delete]').click()`);
    await waitFor(page, `document.querySelector('#confirmOverlay').classList.contains('open')`, 5000, 'delete confirm');
    await page.evaluate(`document.querySelector('#confirmOk').click()`);
    await waitFor(page, `!document.querySelector('#projBody').textContent.includes('研伴验收项目二')`, 10000, 'project deleted');
    const afterDelete = await ipc('session_state');
    const keptTask = afterDelete.tasks.find((task) => task.id === projectTask.id);
    check('1.3 deleting a project moves its sessions back to unassigned without deleting them', keptTask && keptTask.project_id === 'default-project', keptTask && keptTask.project_id);

    // ---------- 5.12 data management ----------
    step('5.12 data management');
    const archiveTarget = (await ipc('session_state')).tasks.find((task) => task.state !== 'running') || (await ipc('session_state')).tasks[0];
    assert(archiveTarget, 'no task available to archive');
    await ipc('archive_task', { taskId: archiveTarget.id, archived: true });
    await openSettings('data');
    await waitFor(page, `document.querySelector('#archList').textContent.includes(${JSON.stringify(archiveTarget.title)})`, 10000, 'archived task in data page');
    check('5.12 archived task appears in data management immediately', true);
    await shot(page, 'task6-archive.png');
    await page.evaluate(`document.querySelector('#archList [data-arch-restore]').click()`);
    await waitFor(page, `document.querySelector('#archList').textContent.includes('暂无归档任务')`, 10000, 'archive restored');
    const restored = await ipc('session_state');
    const restoredTask = restored.tasks.find((task) => task.id === archiveTarget.id);
    const recentTop = restored.recent.sections[0] && restored.recent.sections[0].task_ids[0];
    check('5.12 restore returns the task to the top of the recent list', restoredTask && !restoredTask.archived && recentTop === archiveTarget.id, { archived: restoredTask && restoredTask.archived, recentTop });
    await page.evaluate(`document.querySelector('#task6DataClear').click()`);
    await waitFor(page, `document.querySelector('#confirmOverlay').classList.contains('open')`, 5000, 'data clear confirm');
    const confirmText = await page.evaluate(`document.querySelector('#confirmText').textContent`);
    check('5.12 clearing data opens a second confirmation and states the log policy', confirmText.includes('无法撤销') && confirmText.includes('日志'), confirmText);
    await page.evaluate(`document.querySelector('#confirmCancel').click()`);
    let noConfirmError = '';
    try { await ipc('data_clear', { confirm: false }); } catch (error) { noConfirmError = String(error); }
    check('5.12 clearing data rejects without explicit confirmation', noConfirmError.includes('二次确认'), noConfirmError);
    const exportPath = await ipc('data_export');
    check('5.12 data export creates a real zip file', fs.existsSync(exportPath) && exportPath.toLowerCase().endsWith('.zip'), exportPath);
    const extractDir = 'D:\\Temp\\opencode\\task6-export-extract';
    fs.rmSync(extractDir, { recursive: true, force: true });
    fs.mkdirSync(extractDir, { recursive: true });
    execSync(`powershell -NoProfile -Command "Expand-Archive -LiteralPath '${exportPath}' -DestinationPath '${extractDir}' -Force"`, { stdio: 'ignore' });
    const files = [];
    const walk = (dir) => { for (const entry of fs.readdirSync(dir, { withFileTypes: true })) { const full = path.join(dir, entry.name); if (entry.isDirectory()) walk(full); else files.push(full); } };
    walk(extractDir);
    const hasDb = files.some((file) => path.basename(file) === 'yanban.db');
    const sessionFiles = files.filter((file) => file.includes('session-v1') && file.endsWith('.json'));
    const hasConversation = sessionFiles.some((file) => fs.readFileSync(file, 'utf8').includes(archiveTarget.title));
    check('5.12 exported zip opens and contains SQLite, settings and conversation data', hasDb && sessionFiles.length > 0 && hasConversation && files.some((file) => file.includes('settings-v1')), files.slice(0, 12));
    const clearResult = await ipc('data_clear', { confirm: true });
    check('5.12 clearing data requires confirmation and keeps a log', !!clearResult.path && fs.existsSync(clearResult.path) && fs.readFileSync(clearResult.path, 'utf8').includes('tasks='), clearResult);
    const afterClear = await ipc('session_state');
    check('5.12 clearing data empties conversations, memories and projects', afterClear.tasks.length === 0 && (await ipc('memory_list')).length === 0 && (await ipc('project_list')).length === 1, { tasks: afterClear.tasks.length });

    // ---------- restart persistence ----------
    step('restart persistence');
    await openSettings('general');
    await page.evaluate(`document.querySelector('#settingsMain .wb-opt[data-wb-key="theme"][data-wb-val="深色"]').click()`);
    await waitPref((p) => p.appearance === 'dark', 10000, 'pre-restart dark');
    await ipc('preferences_set', { value: { ...(await ipc('preferences_get')), nickname: '重启保留', pers_call: '老板', font_scale: 6, flow_welcome: false, mem_local: false } });
    await ipc('project_create', { name: '重启项目', description: 'persist', instructions: '重启后仍在' });
    await ipc('memory_add', { content: '重启后保留的记忆', source: 'manual', level: 'user', project_id: '' });
    const beforeRestart = await ipc('preferences_get');
    page.ws.close();
    await launch();
    const afterRestart = await ipc('preferences_get');
    checks.push({ name: '5.1/5.2/5.4/5.11 settings survive a real application restart', ok: afterRestart.nickname === '重启保留' && afterRestart.pers_call === '老板' && afterRestart.font_scale === 6 && afterRestart.appearance === 'dark' && afterRestart.flow_welcome === false && afterRestart.mem_local === false && afterRestart.link_open === 'browser' && afterRestart.file_open === 'all' && afterRestart.proxy_mode === 'system' && afterRestart.notification_sound === 'soft' && afterRestart.timed_task_notify === false && afterRestart.accent === 'pine' && afterRestart.auto_start === false, detail: { before: { nickname: beforeRestart.nickname, font: beforeRestart.font_scale }, after: { nickname: afterRestart.nickname, font: afterRestart.font_scale, theme: afterRestart.appearance, link: afterRestart.link_open, file: afterRestart.file_open, proxy: afterRestart.proxy_mode, sound: afterRestart.notification_sound } } });
    if (!checks[checks.length - 1].ok) throw new Error('restart persistence failed: ' + JSON.stringify(afterRestart));
    console.log('PASS 5.1/5.2/5.4/5.11 settings survive a real application restart');
    const afterRestartProjects = await ipc('project_list');
    const afterRestartMemories = await ipc('memory_list');
    check('1.3/5.5 projects and memories survive a real application restart', afterRestartProjects.some((project) => project.name === '重启项目') && afterRestartMemories.some((memory) => memory.content.includes('重启后保留')), { projects: afterRestartProjects.map((p) => p.name), memories: afterRestartMemories.map((m) => m.content) });
    await openSettings('general');
    const restartTheme = await page.evaluate(`document.documentElement.dataset.theme`);
    const restartNickname = await page.evaluate(`document.querySelector('.nickname').textContent`);
    check('5.1/5.2 restart renders dark theme and the saved nickname', restartTheme === 'dark' && restartNickname === '重启保留', { restartTheme, restartNickname });
    await shot(page, 'task6-restart-persistence.png');

    result.ok = checks.every((item) => item.ok);
  } catch (error) {
    const pageState = await snapshotPageState(page).catch((stateError) => ({ snapshotError: String(stateError) }));
    checks.push({ name: 'fatal', ok: false, step: currentStep, error: String(error), pageState });
    result.ok = false;
    result.failedStep = currentStep;
    result.pageState = pageState;
    console.error('TASK6 UI VERIFY FAILED: [step: ' + currentStep + '] ' + String(error) + ' | page=' + JSON.stringify(pageState));
  } finally {
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2), 'utf8');
    killApps();
    if (!result.ok) process.exit(1);
  }
})();
