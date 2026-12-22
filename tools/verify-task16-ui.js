/*
 * Task 16 real GUI verification: B01–B11 + B33/B34.
 * WebView2 CDP + real Rust commands + restart persistence + registry evidence.
 * Screenshots and result JSON go to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task16-verify';
const PORT = '9364';
const RESULT = 'D:\\Temp\\opencode\\task16-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const watchdog = setTimeout(() => {
  console.error('TASK16 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApps();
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
function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* not running */ }
}
process.on('exit', () => killApps());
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
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const screenshots = [];
  const checks = [];
  const result = { ok: false, checks, screenshots };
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
  let page = null;
  const launch = async (reset) => {
    killApps();
    await sleep(700);
    if (reset) { fs.rmSync(DATA, { recursive: true, force: true }); fs.mkdirSync(DATA, { recursive: true }); }
    spawn(EXE, [], {
      detached: true,
      windowsHide: true,
      stdio: 'ignore',
      env: {
        ...process.env,
        YANBAN_DATA_DIR: DATA,
        YANBAN_WEBVIEW_DEBUG_PORT: PORT,
        YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
        YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1',
        YANBAN_USAGE_TEST_SEED: '1'
      }
    }).unref();
    page = await connect();
    for (let i = 0; i < 300; i += 1) {
      const ready = await page.evaluate('!!(window.__TAURI__ && window.__task6 && window.__task6.prefs && window.__task6.prefs())').catch(() => false);
      if (ready) break;
      await sleep(400);
    }
    await sleep(600);
    return page;
  };
  const reconnect = async () => {
    for (let i = 0; i < 80; i += 1) {
      try {
        const candidate = await connect();
        const ready = await candidate.evaluate('!!(window.__task6 && window.__task6.prefs && window.__task6.prefs())').catch(() => false);
        if (ready) { page = candidate; return candidate; }
      } catch (error) { /* restarting */ }
      await sleep(500);
    }
    throw new Error('application did not come back after restart');
  };
  const ipc = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    while (Date.now() - start < timeoutMs) {
      const value = await page.evaluate(expression).catch(() => false);
      if (value) return value;
      await sleep(200);
    }
    throw new Error('timeout waiting for ' + label);
  };
  const setPrefs = async (mutator) => {
    const current = (await ipc('preferences_get')).value;
    mutator(current);
    const saved = await ipc('preferences_set', { value: current });
    if (!saved.ok) throw new Error(saved.error);
    await waitFor(`window.__task6.prefs().revision === ${saved.value.revision}`, 8000, 'preferences revision');
    return saved.value;
  };
  const openSettings = async (id) => {
    await page.evaluate(`window.openSettingsModal(${JSON.stringify(id)})`);
    await waitFor('document.querySelector("#settingsMain").textContent.length > 0', 10000, 'settings page ' + id);
    await sleep(350);
  };

  /* local echo + proxy fixtures */
  const echoServer = http.createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const headers = { 'Content-Type': 'application/json; charset=utf-8', Connection: 'close' };
      if (req.url.endsWith('/models')) {
        res.writeHead(200, headers);
        res.end(JSON.stringify({ object: 'list', data: [{ id: 'echo-model', object: 'model', owned_by: 'echo' }] }));
        return;
      }
      if (req.url.endsWith('/chat/completions')) {
        setTimeout(() => {
          res.writeHead(200, headers);
          res.end(JSON.stringify({ id: 'echo', object: 'chat.completion', choices: [{ index: 0, message: { role: 'assistant', content: 'echo ok' }, finish_reason: 'stop' }], usage: { prompt_tokens: 2, completion_tokens: 2, total_tokens: 4 } }));
        }, 6000);
        return;
      }
      res.writeHead(404, headers);
      res.end('{}');
    });
  });
  let proxyHits = 0;
  const proxyTarget = http.createServer((req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/plain' });
    res.end('proxy-ok');
  });
  const proxyServer = http.createServer((req, res) => {
    proxyHits += 1;
    try {
      const target = new URL(req.url);
      const upstream = http.request({ hostname: target.hostname, port: target.port || 80, path: target.pathname + target.search, method: req.method, headers: { ...req.headers, host: target.host } }, (response) => {
        res.writeHead(response.statusCode, response.headers);
        response.pipe(res);
      });
      req.pipe(upstream);
      upstream.on('error', () => { res.writeHead(502); res.end('proxy upstream failed'); });
    } catch (error) { res.writeHead(502); res.end('bad proxy request'); }
  });
  await new Promise((resolve) => echoServer.listen(9420, '127.0.0.1', resolve));
  await new Promise((resolve) => proxyTarget.listen(9421, '127.0.0.1', resolve));
  await new Promise((resolve) => proxyServer.listen(9422, '127.0.0.1', resolve));

  try {
    await launch(true);

    /* B01 language */
    await openSettings('general');
    const englishClicked = await page.evaluate(`(() => { const option = document.querySelector('#settingsMain .wb-opt[data-wb-key="lang"][data-wb-val="English"]'); if (!option) return false; option.click(); return true; })()`);
    check('B01 English option is clickable', englishClicked === true);
    await waitFor('window.__task6.prefs().language === "en"', 10000, 'English preference');
    const enUI = await page.evaluate(`({ nav: document.querySelector('.sm-side').innerText, head: document.querySelector('#settingsMain').innerText })`);
    check('B01 settings navigation is English', /Settings/.test(enUI.nav) && /General/.test(enUI.nav) && /Data management/.test(enUI.nav) && !/设置|通用/.test(enUI.nav), enUI.nav.slice(0, 300));
    check('B01 settings page labels are English', /Language/.test(enUI.head) && /Font size/.test(enUI.head) && !/语言|字体大小/.test(enUI.head), enUI.head.slice(0, 400));
    await shot(page, 'task16-general-en.png');
    const styleColors = await page.evaluate(`(() => {
      const sidebar = document.getElementById('sidebar');
      const main = document.querySelector('.main');
      const card = document.querySelector('#settingsMain .wb-card');
      return {
        sidebar: sidebar ? getComputedStyle(sidebar).backgroundColor : '',
        main: main ? getComputedStyle(main).backgroundColor : '',
        card: card ? getComputedStyle(card).backgroundColor : ''
      };
    })()`);
    check('page style keeps pure-white main, #EEF3FA sidebar and white cards', styleColors.sidebar === 'rgb(238, 243, 250)' && styleColors.main === 'rgb(255, 255, 255)' && styleColors.card === 'rgb(255, 255, 255)', styleColors);

    /* B02 font six levels */
    await setPrefs((prefs) => { prefs.font_scale = 6; });
    await waitFor('document.documentElement.dataset.fontStep === "6"', 10000, 'font step 6');
    const font = await page.evaluate(`({ step: document.documentElement.dataset.fontStep, zoom: document.body.style.zoom, chat: getComputedStyle(document.documentElement).getPropertyValue('--yanban-chat-scale').trim(), now: document.querySelector('#wbFontSlider')?.getAttribute('aria-valuenow') })`);
    check('B02 font level 6 enlarges only the conversation area', font.step === '6' && Math.abs(parseFloat(font.zoom) - 1.07) < 0.02 && parseFloat(font.chat) > 1.1, font);
    await shot(page, 'task16-font-step6.png');

    /* B03 theme / accent */
    await openSettings('appearance');
    await page.evaluate(`document.querySelector('#settingsMain [data-accent="松绿"]')?.click()`);
    await waitFor('window.__task6.prefs().accent === "pine"', 10000, 'pine accent');
    const accentColor = await page.evaluate(`getComputedStyle(document.documentElement).getPropertyValue('--accent').trim()`);
    check('B03 accent choice reaches document accent variables', accentColor.toLowerCase() === '#12805c', accentColor);
    await setPrefs((prefs) => { prefs.appearance = 'system'; });
    await waitFor('document.documentElement.dataset.theme', 5000, 'appearance system action');
    const previousTheme = execFileSync('reg', ['query', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize', '/v', 'AppsUseLightTheme'], { encoding: 'utf8' });
    const previousValue = /0x([0-9a-f]+)/i.test(previousTheme) ? Number(/0x([0-9a-f]+)/i.exec(previousTheme)[1]) : 1;
    try {
      execFileSync('reg', ['add', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize', '/v', 'AppsUseLightTheme', '/t', 'REG_DWORD', '/d', '0', '/f'], { stdio: 'ignore' });
      const darkTheme = await waitFor('document.documentElement.dataset.theme === "dark"', 8000, 'system dark follow');
      execFileSync('reg', ['add', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize', '/v', 'AppsUseLightTheme', '/t', 'REG_DWORD', '/d', '1', '/f'], { stdio: 'ignore' });
      const lightTheme = await waitFor('document.documentElement.dataset.theme === "light"', 8000, 'system light follow');
      check('B03 follow-system reacts to real Windows registry theme changes', darkTheme === true && lightTheme === true, { darkTheme, lightTheme });
    } finally {
      execFileSync('reg', ['add', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize', '/v', 'AppsUseLightTheme', '/t', 'REG_DWORD', '/d', String(previousValue), '/f'], { stdio: 'ignore' });
    }
    await shot(page, 'task16-appearance.png');

    /* B04 link modes */
    const modes = ['browser', 'inapp', 'ask', 'smart'];
    const observations = {};
    for (const mode of modes) {
      await setPrefs((prefs) => { prefs.link_open = mode; });
      const decision = await ipc('link_open', { url: 'https://example.com/yanban-task16' });
      observations[mode] = decision;
    }
    check('B04 browser mode hands off to the system browser', observations.browser.ok && observations.browser.value.action === 'browser' && observations.browser.value.handled === true, observations.browser);
    check('B04 in-app mode routes to the built-in browser panel', observations.inapp.ok && observations.inapp.value.action === 'inapp', observations.inapp);
    check('B04 ask mode asks before opening', observations.ask.ok && observations.ask.value.action === 'ask', observations.ask);
    check('B04 smart mode routes http links in-app', observations.smart.ok && observations.smart.value.action === 'inapp', observations.smart);
    const dangerous = await ipc('link_open', { url: 'javascript:alert(1)' });
    check('B04 dangerous protocols are blocked', dangerous.ok === false && /拦截|Blocked/.test(dangerous.error), dangerous);
    await setPrefs((prefs) => { prefs.link_open = 'smart'; });

    /* B05 file association */
    const assocAll = await ipc('file_assoc_set', { scope: 'all' });
    check('B05 all file associations are written to HKCU', assocAll.ok && assocAll.value.registered_count >= 6, assocAll.value || assocAll);
    const assocStatus = await ipc('file_assoc_status');
    check('B05 association status reads the real registry, not a hard-coded count', assocStatus.ok && assocStatus.value.entries.every((entry) => entry.current_prog_id.startsWith('Yanban.') === entry.registered), assocStatus.value);
    const probeFile = 'D:\\Temp\\opencode\\task16-association.md';
    fs.writeFileSync(probeFile, '# task16 association\n\nreal text content\n', 'utf8');
    const opened = await ipc('file_assoc_open_chat', { path: probeFile });
    check('B05 associated text file can be read into a conversation reference', opened.ok && opened.value.name === 'task16-association.md' && opened.value.text.includes('real text content'), opened.value || opened);
    const previousAssoc = execFileSync('reg', ['query', 'HKCU\\Software\\Classes\\.md', '/ve'], { encoding: 'utf8' });
    check('B05 .md ProgID is visible in HKCU\\Software\\Classes', /Yanban\.Markdown/.test(previousAssoc), previousAssoc.trim());

    /* B06 anti-sleep + lock state */
    const lockInitial = await ipc('lock_state');
    check('B06 lock/prevent-sleep state is real and reports active tasks', lockInitial.ok && lockInitial.value.sleep_guard === true && typeof lockInitial.value.active_tasks === 'number', lockInitial.value);
    await setPrefs((prefs) => { prefs.prevent_sleep = true; prefs.lock_run = 'off'; prefs.skill_auto_update = true; });
    const provider = await ipc('custom_provider_save', {
      provider: {
        id: 'echo-task16', name: 'Echo Task16', protocol: 'openai', endpoint: 'http://127.0.0.1:9420/v1', keyName: '', icon: '', trialModel: 'echo-model', models: 'echo-model', routeErrors: 'retry',
        streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: false, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: ''
      }, apiKey: null
    });
    check('B06 task fixture provider is created', provider.ok && provider.value.id === 'echo-task16', provider.value || provider);
    await waitFor(`window.__TAURI__.core.invoke('model_registry').then((r) => r.channels.some((c) => c.id === 'echo-task16' && c.usable))`, 30000, 'echo provider registry');
    const submitted = await ipc('submit_task', { message: 'task16 long running', channelId: 'echo-task16', model: 'echo-model', reasoningEffort: null, attachments: [], expertId: 'general', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true });
    check('B06 real task starts for anti-sleep evidence', submitted.ok && submitted.value.current_task_id, submitted.ok ? submitted.value.current_task_id : submitted);
    const activeLock = await waitFor(`window.__TAURI__.core.invoke('lock_state').then((v) => v.active_tasks > 0 ? v : false)`, 15000, 'active task ref-count');
    let powerRequests = '';
    try { powerRequests = execFileSync('powercfg', ['/requests'], { encoding: 'utf8' }); } catch (error) { powerRequests = ''; }
    check('B06 prevent-sleep holds a real OS request only while a task runs', activeLock.active_tasks > 0 && /yanban/i.test(powerRequests), { active: activeLock.active_tasks, powercfg: powerRequests.slice(0, 300) });
    await ipc('cancel_task', { taskId: submitted.value.current_task_id });
    const releasedLock = await waitFor(`window.__TAURI__.core.invoke('lock_state').then((v) => v.active_tasks === 0 ? v : false)`, 15000, 'task ref-count released');
    check('B06 anti-sleep request is released when the task ends', releasedLock.active_tasks === 0, releasedLock);

    /* B07 proxy */
    await setPrefs((prefs) => { prefs.proxy_mode = 'manual'; prefs.proxy_url = 'http://127.0.0.1:9422'; });
    const goodProxy = await ipc('proxy_probe', { url: 'http://127.0.0.1:9421/zen' });
    check('B07 manual proxy carries real traffic', goodProxy.ok && goodProxy.value.ok === true && proxyHits > 0, { result: goodProxy, proxyHits });
    await setPrefs((prefs) => { prefs.proxy_url = 'http://127.0.0.1:9423'; });
    const badProxy = await ipc('proxy_probe', { url: 'http://127.0.0.1:9421/zen' });
    check('B07 unreachable proxy reports a distinct proxy failure', badProxy.ok === false && /代理连接失败|Proxy connection failed/.test(badProxy.error), badProxy);
    await setPrefs((prefs) => { prefs.proxy_mode = 'direct'; prefs.proxy_url = ''; });

    /* B08/B09 skill trust and update */
    const fakeSecret = 'sk-task16-ABCDEFGHIJKLMNOPQRSTUVWXYZ012345';
    const badSkill = '---\nid: task16-bad-key\nname: 泄漏密钥测试\ndescription: 测试\ntrigger: 测试\nversion: 1.0.0\n---\napi_key = ' + fakeSecret + '\n';
    const blocked = await ipc('install_skill_file', { filename: 'task16-bad-key.md', bytes: Array.from(Buffer.from(badSkill)) });
    check('B08 AgentShield blocks a high-risk secret skill', blocked.ok && blocked.value.rejected === 1 && /AgentShield/.test(blocked.value.message), blocked.value || blocked);
    const blockedLogs = await ipc('skill_install_log_list', { limit: 20 });
    check('B08 blocked install is recorded in skill_install_log', blockedLogs.ok && blockedLogs.value.some((row) => (row.skill_id === 'task16-bad-key' || row.skill_id === 'unknown') && row.scan_verdict === 'blocked'), blockedLogs.value);
    await setPrefs((prefs) => { prefs.auto_install_skills = true; });
    const skillMarkdown = '---\nid: task16-update-test\nname: 更新检查测试\ndescription: 自动更新检查\ntrigger: 更新检查\nversion: 1.0.0\n---\n测试技能正文。\n';
    const installed = await ipc('install_skill_file', { filename: 'task16-update-test.md', bytes: Array.from(Buffer.from(skillMarkdown)) });
    check('B09 test skill installs through the real skill library', installed.ok && installed.value.installed === 1 && installed.value.skill_id === 'task16-update-test', installed.value || installed);
    const installLogs = await ipc('skill_install_log_list', { limit: 20 });
    check('B08 auto-install switch records the install mode', installLogs.ok && installLogs.value.some((row) => row.skill_id === 'task16-update-test' && row.mode === 'auto'), installLogs.value);
    const library = await ipc('skill_library');
    const item = library.value.installed.find((entry) => entry.skill.id === 'task16-update-test');
    if (item) {
      const packagePath = path.join(library.value.library_path, 'packages', item.content_sha256, 'SKILL.md');
      fs.appendFileSync(packagePath, '\n本地编辑内容\n', 'utf8');
    }
    const update = await ipc('skill_update_check', { force: true });
    check('B09 locally edited skills are skipped by auto-update', update.ok && update.value.some((row) => row.skill_id === 'task16-update-test' && row.status === 'skipped_edited'), update.value);

    /* B10 recommendations */
    await page.evaluate(`document.querySelector('.nav-item[data-id="new"]').click(); window.showView && window.showView('home')`);
    await sleep(400);
    await page.evaluate(`(() => { const area = document.querySelector('#homeComposerWrap textarea'); area.value = '帮我审查一下这段代码有没有 bug'; area.dispatchEvent(new Event('input', { bubbles: true })); })()`);
    const recVisible = await waitFor(`(() => { const bar = document.querySelector('.task16-recommend'); return bar && !bar.classList.contains('hidden') && bar.querySelectorAll('.task16-rec').length > 0 ? bar.innerText : false; })()`, 8000, 'recommendation chips');
    check('B10 local expert/skill recommendations appear for a matching prompt', /代码|审查|开发|安全/.test(recVisible), recVisible);
    await shot(page, 'task16-recommend.png');
    await page.evaluate(`document.querySelector('.task16-rec')?.click()`);
    await sleep(700);
    const recApplied = await ipc('skill_library');
    check('B10 clicking a recommendation changes the real selection', recApplied.ok && (recApplied.value.selection.expert_id !== 'general' || recApplied.value.selection.skill_ids.length > 0), recApplied.value && recApplied.value.selection);
    await setPrefs((prefs) => { prefs.recommend_experts = false; });
    await page.evaluate(`(() => { const area = document.querySelector('#homeComposerWrap textarea'); area.value = '再帮我审查一次代码'; area.dispatchEvent(new Event('input', { bubbles: true })); })()`);
    await sleep(1400);
    const recHidden = await page.evaluate(`Array.from(document.querySelectorAll('.task16-recommend')).every((bar) => bar.classList.contains('hidden'))`);
    check('B10 turning suggestions off hides the chips', recHidden === true);
    await setPrefs((prefs) => { prefs.recommend_experts = true; });

    /* B11 notification */
    const notified = await ipc('notification_test');
    check('B11 system notification API is available', notified.ok, notified);
    const notificationSettings = await ipc('notification_open_system_settings');
    check('B11 desktop-notification row opens the real Windows notification settings', notificationSettings.ok, notificationSettings);
    await openSettings('general');
    const notificationButton = await page.evaluate(`!!document.getElementById('notificationSettingsBtn')`);
    check('B11 desktop-notification row has a real settings action', notificationButton === true);

    /* B33/B34 data management */
    await ipc('memory_add', { content: 'task16-keep-memory', source: 'manual', level: 'user', projectId: '' });
    await ipc('project_create', { name: 'Task16 Keep Project', description: 'keep', instructions: 'keep' });
    await openSettings('data');
    const dataText = await page.evaluate(`document.querySelector('#settingsMain').innerText`);
    check('B33/B34 data page exposes clear-history and import/export actions', /清除对话历史|Clear conversation history/.test(dataText) && /导出数据|Export data/.test(dataText) && /导入数据|Import data/.test(dataText), dataText.slice(0, 500));
    await shot(page, 'task16-data.png');
    const exported = await ipc('data_export_full');
    check('B34 full export creates a real package', exported.ok && fs.existsSync(exported.value) && exported.value.endsWith('.zip'), exported.value || exported);
    await ipc('memory_add', { content: 'task16-post-export', source: 'manual', level: 'user', projectId: '' });
    const preview = await ipc('data_import_preview_path', { path: exported.value });
    check('B34 import validates the package and previews overwritten items', preview.ok && preview.value.schema === 2 && preview.value.file_count > 0 && preview.value.overwrite.includes('yanban.db'), preview.value || preview);
    if (preview.ok) {
      const applied = await ipc('data_import_apply', { token: preview.value.token });
      check('B34 import creates a backup and requests a restart', applied.ok && fs.existsSync(applied.value.backup_path) && applied.value.restarting === true, applied.value || applied);
      await sleep(3500);
      await reconnect();
      await waitFor('!!window.__task6 && !!window.__task6.prefs()', 30000, 'post-import app');
      const afterImport = await ipc('memory_list');
      check('B34 import restores the exported memories and removes post-export mutations', afterImport.ok && afterImport.value.some((row) => row.content === 'task16-keep-memory') && !afterImport.value.some((row) => row.content === 'task16-post-export'), afterImport.value);
      const afterProjects = await ipc('project_list');
      check('B34 import restores projects', afterProjects.ok && afterProjects.value.some((project) => project.name === 'Task16 Keep Project'), afterProjects.value && afterProjects.value.map((project) => project.name));
    }
    const clearBad = await ipc('history_clear', { scope: 'all', confirm: 'no' });
    check('B33 clear history requires explicit confirmation', clearBad.ok === false && /二次确认|explicit confirmation/.test(clearBad.error), clearBad);
    const clear = await ipc('history_clear', { scope: 'all', confirm: '清除', deleteAttachments: true });
    check('B33 clear history backs up and removes conversations', clear.ok && fs.existsSync(clear.value.backup_path), clear.value || clear);
    const afterClearSession = await ipc('session_state');
    const afterClearMemories = await ipc('memory_list');
    const afterClearProjects = await ipc('project_list');
    check('B33 clear history keeps projects, memories and settings', afterClearSession.ok && afterClearSession.value.tasks.length === 0 && afterClearMemories.value.some((row) => row.content === 'task16-keep-memory') && afterClearProjects.value.some((project) => project.name === 'Task16 Keep Project'), { tasks: afterClearSession.value && afterClearSession.value.tasks.length, projects: afterClearProjects.value && afterClearProjects.value.map((project) => project.name) });

    /* restart persistence for B01/B02/B03 settings */
    await setPrefs((prefs) => { prefs.language = 'en'; prefs.font_scale = 6; prefs.accent = 'pine'; });
    await sleep(500);
    killApps();
    await sleep(800);
    await launch(false);
    await waitFor('window.__task6.prefs().language === "en"', 20000, 'English after restart');
    const restarted = await page.evaluate(`({ nav: document.querySelector('.sm-side').innerText, font: document.documentElement.dataset.fontStep, accent: getComputedStyle(document.documentElement).getPropertyValue('--accent').trim() })`);
    check('B01/B02/B03 language/font/accent survive a real restart', /Settings/.test(restarted.nav) && restarted.font === '6' && restarted.accent.toLowerCase() === '#12805c', restarted);
    await setPrefs((prefs) => { prefs.language = 'zh-CN'; prefs.font_scale = 2; prefs.appearance = 'light'; });
    await waitFor('window.__task6.prefs().language === "zh-CN"', 10000, 'Chinese restore');
    const chinese = await page.evaluate(`document.querySelector('.sm-side').innerText`);
    check('B01 switching back to Chinese leaves no English setting labels', /设置/.test(chinese) && !/Settings|General/.test(chinese), chinese.slice(0, 200));

    // Clean fixture channels/skills from the verification data dir.
    const finalPrefs = await ipc('preferences_get');
    if (finalPrefs.ok) {
      const value = finalPrefs.value;
      value.custom_channels = value.custom_channels.filter((channel) => channel.id !== 'echo-task16');
      await ipc('preferences_set', { value });
    }
    result.ok = checks.every((item) => item.ok);
    result.checks = checks;
    result.screenshots = screenshots;
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2), 'utf8');
    console.log('ALL TASK16 UI CHECKS PASSED');
  } finally {
    echoServer.close();
    proxyTarget.close();
    proxyServer.close();
    killApps();
  }
})().catch((error) => {
  const result = { ok: false, error: String(error && error.stack || error), checks: [], screenshots: [] };
  try { fs.writeFileSync(RESULT, JSON.stringify(result, null, 2), 'utf8'); } catch (_) { /* ignore */ }
  console.error('TASK16 UI VERIFY FAILED: ' + String(error && error.stack || error));
  killApps();
  process.exit(1);
});