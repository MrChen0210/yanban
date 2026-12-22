/*
 * Task 4 GUI verification (Tauri WebView2 + CDP): provider page, real CLI
 * detection, three-step add modal, Magpie config, environment injection and
 * model picker rail sync. Real window only; screenshots and result JSON go to
 * D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task4-verify';
const PORT = '9237';
const RESULT = 'D:\\Temp\\opencode\\task4-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1200000);
const watchdog = setTimeout(() => {
  console.error('TASK4 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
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
function run(command) {
  return execSync(command, { cwd: ROOT, encoding: 'utf8', maxBuffer: 32 * 1024 * 1024, stdio: ['ignore', 'pipe', 'ignore'], timeout: 60000 }).trim();
}
function versionOf(text) {
  const match = String(text).replace(/\r/g, '').match(/\b(v?\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?)\b/);
  return match ? match[1].replace(/^v/i, '') : '';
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
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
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
  await sleep(700);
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
function assert(condition, message) { if (!condition) throw new Error(message); }

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const screenshots = [];
  const checks = [];
  const check = (name, truth, detail) => { assert(truth, name + (detail ? ' :: ' + JSON.stringify(detail) : '')); checks.push({ name, ok: true, detail }); };
  const shot = async (page, name) => {
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };
  await launchApp();
  let page = await connect();
  try {
    await waitFor(page, `document.documentElement.dataset.yanbanCatalog === 'ready'`, 180000, 'catalog ready');

    const codexVersion = versionOf(run('codex --version'));
    const codexBundle = JSON.parse(run('codex debug models --bundled'));
    const codexOfficial = (codexBundle.models || []).filter((model) => model.visibility !== 'hide');
    const opencodeVersion = versionOf(run('opencode --version'));
    const opencodeList = run('opencode models').replace(/\r/g, '').split('\n').map((line) => line.trim()).filter(Boolean);
    const opencodeVerbose = run('opencode models --verbose');
    const rawGateway = await getJson('http://127.0.0.1:3425/v1/models');

    const definitions = await page.evaluate(`window.__TAURI__.core.invoke('provider_definitions')`);
    check('provider order is Codex, Claude, Grok Build, fx, OpenCode, Antigravity, Kiro, Muse Code, Pi, Magpie',
      JSON.stringify(definitions.map((item) => item.kind)) === JSON.stringify(['codex','claude','grok','fx','opencode','antigravity','kiro','muse','pi','magpie']),
      definitions.map((item) => item.kind));
    check('fx is folded and Kiro is Early Access folded', definitions.find((item) => item.kind === 'fx').folded && definitions.find((item) => item.kind === 'kiro').folded && definitions.find((item) => item.kind === 'kiro').early_access);

    const firstSnapshot = await page.evaluate(`window.__TAURI__.core.invoke('provider_list',{force:true})`);
    const providers = firstSnapshot.providers;
    check('provider page lists ten built-in providers with Magpie last', providers.length === 10 && providers[9].kind === 'magpie', providers.map((item) => item.kind));
    const codex = providers.find((item) => item.kind === 'codex');
    const claude = providers.find((item) => item.kind === 'claude');
    const opencode = providers.find((item) => item.kind === 'opencode');
    const antigravity = providers.find((item) => item.kind === 'antigravity');
    const magpie = providers.find((item) => item.kind === 'magpie');
    check('Codex reports the real CLI version', codex.version === codexVersion, { detected: codex.version, cli: codexVersion });
    check('Codex reports real not-logged-in state and real model catalogue',
      codex.login === 'not_logged_in' && codex.status === 'not_logged_in' && codex.models.length === codexOfficial.length &&
      codex.models.every((model) => codexOfficial.some((official) => official.slug === model.id)),
      { login: codex.login, status: codex.status, ui: codex.models.length, official: codexOfficial.length });
    check('Codex thinking levels preserve official English order',
      JSON.stringify(codex.models.find((model) => model.id === 'gpt-6.3-astra').thinking_levels) ===
      JSON.stringify(codexOfficial.find((model) => model.slug === 'gpt-6.3-astra').supported_reasoning_levels.map((level) => level.effort)),
      codex.models.find((model) => model.id === 'gpt-6.3-astra').thinking_levels);
    check('OpenCode reports the real CLI version', opencode.version === opencodeVersion, { detected: opencode.version, cli: opencodeVersion });
    check('OpenCode model count matches CLI output', opencode.models.length === opencodeList.length && opencode.models.every((model) => opencodeList.includes(model.id)), { ui: opencode.models.length, cli: opencodeList.length });
    const deepseekBlockStart = opencodeVerbose.indexOf('opencode/deepseek-v4.1-flash-free');
    const deepseekBlockEnd = opencodeVerbose.indexOf('\nopencode/', deepseekBlockStart + 10);
    const deepseekBlock = opencodeVerbose.slice(deepseekBlockStart, deepseekBlockEnd > 0 ? deepseekBlockEnd : undefined);
    const deepseekLevels = [...deepseekBlock.matchAll(/"reasoningEffort"\s*:\s*"([^"]+)"/g)].map((match) => match[1]);
    const uiDeepseek = opencode.models.find((model) => model.id === 'opencode/deepseek-v4.1-flash-free');
    check('OpenCode thinking levels match official verbose catalogue', JSON.stringify(uiDeepseek.thinking_levels) === JSON.stringify(deepseekLevels), { ui: uiDeepseek.thinking_levels, cli: deepseekLevels });
    check('Claude is honestly Not found on this machine', claude.status === 'not_found' && claude.failure && claude.failure.kind === 'not_installed', claude);
    check('Antigravity is honestly Not found on this machine', antigravity.status === 'not_found' && antigravity.failure && antigravity.failure.kind === 'not_installed', antigravity);
    check('Magpie is last, available and imports the real gateway catalogue', magpie.status === 'available' && magpie.models.length === rawGateway.data.length && magpie.models.every((model) => rawGateway.data.some((item) => item.id === model.id)), { ui: magpie.models.length, gateway: rawGateway.data.length });

    const cachedOne = await page.evaluate(`window.__TAURI__.core.invoke('provider_list')`);
    const cachedTwo = await page.evaluate(`window.__TAURI__.core.invoke('provider_list')`);
    const cacheProbeA = cachedOne.providers.find((item) => item.kind === 'codex').checked_at_ms;
    const cacheProbeB = cachedTwo.providers.find((item) => item.kind === 'codex').checked_at_ms;
    check('provider probe result is cached for 60 seconds', cacheProbeA === cacheProbeB && cachedTwo.ttl_ms === 60000, { first: cacheProbeA, second: cacheProbeB, ttl: cachedTwo.ttl_ms });

    const cli = await page.evaluate(`window.__TAURI__.core.invoke('cli_probe_all')`);
    const cliCodex = cli.find((item) => item.kind === 'codex');
    const cliOpen = cli.find((item) => item.kind === 'opencode');
    const cliClaude = cli.find((item) => item.kind === 'claude');
    const cliAntigravity = cli.find((item) => item.kind === 'antigravity');
    const cliWorkBuddy = cli.find((item) => item.kind === 'workbuddy');
    check('CLI probe table covers Codex, Claude, Antigravity, OpenCode and WorkBuddy', cli.length === 5, cli.map((item) => item.kind));
    check('CLI probe versions match official output', cliCodex.version === codexVersion && cliOpen.version === opencodeVersion, { codex: cliCodex.version, opencode: cliOpen.version });
    check('CLI probe distinguishes missing CLIs', cliClaude.status === 'not_found' && cliAntigravity.status === 'not_found');
    const workbuddyVersion = (() => { try { return JSON.parse(fs.readFileSync(path.join(process.env.USERPROFILE, '.workbuddy', 'last-launch.json'), 'utf8')).version; } catch (error) { return ''; } })();
    const workbuddyInstalled = workbuddyVersion !== '';
    if (workbuddyInstalled) {
      check('WorkBuddy 已安装时识别真实版本', cliWorkBuddy.installed === true && cliWorkBuddy.version === workbuddyVersion && cliWorkBuddy.login === 'logged_in', { detected: cliWorkBuddy.version, local: workbuddyVersion, login: cliWorkBuddy.login });
      check('WorkBuddy 无可核验 CLI 模型目录时不伪造', cliWorkBuddy.models.length === 0 && cliWorkBuddy.status === 'unavailable' && /未提供可核验/.test(cliWorkBuddy.detail), cliWorkBuddy);
    } else {
      check('WorkBuddy 未安装时如实显示未检测到（detected=null）', cliWorkBuddy.installed === false && cliWorkBuddy.version === null && cliWorkBuddy.status === 'not_found' && /未检测到|未安装/.test(String(cliWorkBuddy.detail || '')), cliWorkBuddy);
      check('WorkBuddy 未安装时不伪造模型目录', cliWorkBuddy.models.length === 0 && !cliWorkBuddy.models_source, cliWorkBuddy);
    }

    await page.evaluate(`window.openSettingsModal('providers')`);
    await waitFor(page, `document.querySelectorAll('#settingsMain [data-provider-row] [data-provider-switch]').length >= 10`, 60000, 'provider rows');
    await waitFor(page, `document.querySelector('#settingsMain [data-provider-row="codex"]') !== null`, 60000, 'codex row');
    await shot(page, 'task4-provider-page.png');
    const providerListText = await page.evaluate(`document.querySelector('#settingsMain [data-prov-list]').innerText`);
    check('provider list shows real statuses and versions', providerListText.includes('Codex') && providerListText.includes('v' + codexVersion) && providerListText.includes('Not logged in') && providerListText.includes('Not found'), providerListText.slice(0, 500));

    await page.evaluate(`document.querySelector('#settingsMain [data-provider-row="codex"]').click()`);
    await waitFor(page, `document.querySelector('#settingsMain [data-prov-editor]').innerText.includes('v${codexVersion}')`, 10000, 'codex editor version');
    const codexEditor = await page.evaluate(`document.querySelector('#settingsMain [data-prov-editor]').innerText`);
    const codexModelRows = await page.evaluate(`document.querySelectorAll('#settingsMain [data-prov-editor] .prov-model-row').length`);
    check('Codex status row shows real version/login/model count', codexEditor.includes('v' + codexVersion) && codexEditor.includes('Not logged in') && codexModelRows === codexOfficial.length, { rows: codexModelRows, official: codexOfficial.length });
    await shot(page, 'task4-cli-status-codex.png');
    await page.evaluate(`document.querySelector('#settingsMain [data-provider-row="opencode"]').click()`);
    await waitFor(page, `document.querySelector('#settingsMain [data-prov-editor]').innerText.includes('v${opencodeVersion}')`, 10000, 'opencode editor version');
    const opencodeEditor = await page.evaluate(`document.querySelector('#settingsMain [data-prov-editor]').innerText`);
    check('OpenCode editor shows official model count and thinking levels', opencodeEditor.includes(opencodeList.length + ' 个模型') && opencodeEditor.includes('DeepSeek V4.1 Flash 1214 Free') && opencodeEditor.includes('low') && opencodeEditor.includes('high') && opencodeEditor.includes('max'), opencodeEditor.slice(0, 800));
    await shot(page, 'task4-cli-status-opencode.png');

    await page.evaluate(`(() => { const refresh=document.querySelector('#settingsMain [data-prov-refresh]'); refresh.click(); })()`);
    const checkingText = await page.evaluate(`document.querySelector('#settingsMain [data-prov-list]').innerText`);
    check('refresh immediately shows Checking provider status before the probe completes', checkingText.includes('Checking provider status'), checkingText.slice(0, 300));
    await waitFor(page, `document.querySelectorAll('#settingsMain [data-prov-list] .prov-status').length >= 10 && !document.querySelector('#settingsMain [data-prov-list]').innerText.includes('Checking provider status')`, 60000, 'provider refresh finish');

    await page.evaluate(`window.closeSettings && window.closeSettings(); window.closeSettingsModal && window.closeSettingsModal()`);
    await page.evaluate(`document.querySelector('#homeControls .ctrl.model').click()`);
    await waitFor(page, `document.querySelector('#homeControls .mrail .rail-btn[data-browse="codex-cli"]') !== null`, 30000, 'codex rail warning');
    const codexRail = await page.evaluate(`(() => { const b=document.querySelector('#homeControls .mrail .rail-btn[data-browse="codex-cli"]'); return { cls:b.className, label:b.getAttribute('aria-label'), tip:b.dataset.tip }; })()`);
    check('enabled but not connected Codex appears in model rail with a warning', /warn/.test(codexRail.cls) && /未接通/.test(codexRail.label), codexRail);
    await shot(page, 'task4-model-rail-warning.png');
    await page.evaluate(`window.closeMenus && window.closeMenus()`);

    await page.evaluate(`window.openSettingsModal('providers')`);
    await waitFor(page, `document.querySelector('#settingsMain [data-provider-row="codex"]') !== null`, 30000, 'codex row again');
    await page.evaluate(`document.querySelector('#settingsMain [data-provider-row="codex"] [data-provider-switch]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('provider_list').then((snapshot) => { const item=snapshot.providers.find((p)=>p.instance_id==='codex'); return item && item.enabled===false; })`, 30000, 'codex provider disabled');
    await page.evaluate(`window.__refreshModelCatalog()`);
    await waitFor(page, `(window.__modelProviders() || []).every((item) => item.key !== 'codex-cli')`, 30000, 'codex rail removed');
    await page.evaluate(`window.closeSettingsModal && window.closeSettingsModal()`);
    await page.evaluate(`document.querySelector('#homeControls .ctrl.model').click()`);
    await waitFor(page, `document.querySelector('#homeControls .mrail') !== null`, 10000, 'model popup after codex off');
    const codexGone = await page.evaluate(`document.querySelector('#homeControls .mrail .rail-btn[data-browse="codex-cli"]') === null`);
    check('disabled provider disappears from model rail', codexGone);
    await page.evaluate(`window.closeMenus && window.closeMenus()`);

    await page.evaluate(`window.openSettingsModal('providers')`);
    await waitFor(page, `document.querySelector('#settingsMain [data-provider-row="codex"]') !== null`, 30000, 'codex row restore');
    await page.evaluate(`document.querySelector('#settingsMain [data-provider-row="codex"] [data-provider-switch]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('provider_list').then((snapshot) => { const item=snapshot.providers.find((p)=>p.instance_id==='codex'); return item && item.enabled===true; })`, 30000, 'codex provider restored');
    await page.evaluate(`window.__refreshModelCatalog()`);
    await waitFor(page, `(window.__modelProviders() || []).some((item) => item.key === 'codex-cli')`, 30000, 'codex rail restored');

    await page.evaluate(`document.querySelector('#settingsMain [data-prov-plus]').click()`);
    await waitFor(page, `document.querySelector('#provOverlay').classList.contains('open')`, 10000, 'add modal');
    const step0Options = await page.evaluate(`[...document.querySelectorAll('[data-prov-opt]')].map((item) => item.dataset.provOpt)`);
    check('three-step add Step 0 shows a two-column provider grid with Magpie last', step0Options.length === 8 && step0Options[step0Options.length - 1] === 'magpie' && step0Options.includes('codex') && step0Options.includes('opencode'), step0Options);
    await shot(page, 'task4-add-step0.png');
    await page.evaluate(`document.querySelector('[data-prov-more]').click()`);
    await sleep(250);
    const expandedOptions = await page.evaluate(`[...document.querySelectorAll('[data-prov-opt]')].map((item) => item.dataset.provOpt)`);
    check('Show more reveals fx and Kiro while Magpie stays last', expandedOptions.length === 10 && expandedOptions.includes('fx') && expandedOptions.includes('kiro') && expandedOptions[expandedOptions.length - 1] === 'magpie', expandedOptions);
    await page.evaluate(`document.querySelector('[data-prov-opt="pi"]').click()`);
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await sleep(250);
    await page.evaluate(`(() => { document.querySelector('#provLabel').value='Pi Dev'; document.querySelector('#provInstanceId').value='pi-dev'; })()`);
    await shot(page, 'task4-add-step1.png');
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await sleep(250);
    await shot(page, 'task4-add-step2.png');
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await waitFor(page, `document.querySelector('#settingsMain [data-provider-row="pi-dev"]') !== null`, 30000, 'pi-dev added');
    const piSelected = await page.evaluate(`document.querySelector('#settingsMain [data-provider-row="pi-dev"]').classList.contains('sel')`);
    check('three-step add completes, adds the instance and selects it', piSelected);
    const piEditor = await page.evaluate(`document.querySelector('#settingsMain [data-prov-editor]').innerText`);
    check('added provider editor opens', piEditor.includes('Pi Dev'), piEditor.slice(0, 200));

    const plainKey = 'YANBAN_TASK4_PLAIN';
    const plainValue = 'task4-ok-' + Date.now().toString(36);
    const secretKey = 'TASK4_API_KEY';
    const secretValue = 'sk' + '-task4-' + Date.now().toString(36);
    await page.evaluate(`document.querySelector('#settingsMain [data-env-add]').click()`);
    await sleep(150);
    await page.evaluate(`(() => { const row=[...document.querySelectorAll('#settingsMain [data-env-row]')].pop(); row.querySelector('[data-env-key]').value='${plainKey}'; row.querySelector('[data-env-val]').value='${plainValue}'; row.querySelector('[data-env-val]').dispatchEvent(new Event('change',{bubbles:true})); })()`);
    await sleep(500);
    await page.evaluate(`document.querySelector('#settingsMain [data-env-add]').click()`);
    await sleep(150);
    await page.evaluate(`(() => { const row=[...document.querySelectorAll('#settingsMain [data-env-row]')].pop(); row.querySelector('[data-env-key]').value='${secretKey}'; row.querySelector('[data-env-val]').value='${secretValue}'; row.querySelector('[data-env-val]').dispatchEvent(new Event('change',{bubbles:true})); })()`);
    await sleep(700);
    const audit = await page.evaluate(`window.__TAURI__.core.invoke('provider_env_audit',{instanceId:'pi-dev'})`);
    check('environment rows persist through SQLite and secret entries are vault references', audit.length === 2 && audit.find((row) => row.key === secretKey).stored_kind === 'vault' && audit.find((row) => row.key === plainKey).stored_kind === 'plain', audit);
    const plainCheck = await page.evaluate(`window.__TAURI__.core.invoke('provider_env_check',{instanceId:'pi-dev',key:'${plainKey}'})`);
    const secretCheck = await page.evaluate(`window.__TAURI__.core.invoke('provider_env_check',{instanceId:'pi-dev',key:'${secretKey}'})`);
    check('saved environment is readable by a real child process (masked)', plainCheck.ok && plainCheck.masked !== plainValue && plainCheck.masked.startsWith('ta') && plainCheck.masked.endsWith(plainValue.slice(-2)), plainCheck);
    check('secret environment is readable by a real child process through the vault (masked)', secretCheck.ok && secretCheck.masked !== secretValue && secretCheck.masked.startsWith('sk') && secretCheck.masked.endsWith(secretValue.slice(-2)), secretCheck);
    const leaked = [];
    const walk = (directory) => {
      for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
        const full = path.join(directory, entry.name);
        if (entry.isDirectory()) walk(full);
        else {
          try {
            const bytes = fs.readFileSync(full);
            if (bytes.includes(Buffer.from(secretValue))) leaked.push(full);
          } catch (error) { /* unreadable */ }
        }
      }
    };
    walk(DATA);
    check('secret environment value never appears in plaintext under the data directory', leaked.length === 0, leaked);
    await shot(page, 'task4-environment.png');

    await page.evaluate(`document.querySelector('#settingsMain [data-prov-plus]').click()`);
    await waitFor(page, `document.querySelector('#provOverlay').classList.contains('open')`, 10000, 'magpie modal');
    await page.evaluate(`document.querySelector('[data-prov-opt="magpie"]').click()`);
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await sleep(250);
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await waitFor(page, `window.provModalState && window.provModalState.magpie && window.provModalState.magpie.detected && window.provModalState.magpie.detected.found`, 60000, 'magpie auto detection');
    const magpieModal = await page.evaluate(`(() => ({
      models: window.provModalState.magpie.detected.models.map((model) => ({ name: model.display_name, provider: model.provider, levels: model.thinking_levels, import: model.default_import })),
      text: document.querySelector('#provStepBody').innerText
    }))()`);
    check('Magpie Config step reads the real local gateway catalogue', magpieModal.models.length === rawGateway.data.length, magpieModal.models);
    await page.evaluate(`document.querySelector('[data-mag-test]').click()`);
    await waitFor(page, `window.provModalState && window.provModalState.magpie && window.provModalState.magpie.test === 'ok'`, 60000, 'magpie connection test');
    await shot(page, 'task4-magpie-config.png');
    await page.evaluate(`document.querySelector('#provNext').click()`);
    await waitFor(page, `document.querySelector('#settingsMain [data-provider-row="magpie"]') !== null`, 30000, 'magpie added');
    const finalMagpie = await page.evaluate(`window.__TAURI__.core.invoke('provider_list').then((snapshot) => snapshot.providers.find((p) => p.instance_id === 'magpie'))`);
    check('Magpie provider remains available with real models after the add flow', finalMagpie.enabled && finalMagpie.status === 'available' && finalMagpie.models.length === rawGateway.data.length, { status: finalMagpie.status, models: finalMagpie.models.length });
    await shot(page, 'task4-provider-final.png');

    const result = {
      ok: true,
      checks,
      screenshots,
      cli: cli.map((item) => ({ kind: item.kind, installed: item.installed, version: item.version, login: item.login, models: item.models.length, status: item.status, failure: item.failure })),
      providerKinds: definitions.map((item) => item.kind)
    };
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2));
    console.log('TASK4 UI VERIFY OK');
    console.log(JSON.stringify(result, null, 2));
    page.ws.close();
    killApp();
    process.exit(0);
  } catch (error) {
    console.error('TASK4 UI VERIFY FAILED:', error && error.stack || error);
    try { await page.screenshot('D:\\Temp\\opencode\\task4-verify-failure.png'); } catch (inner) { /* no screenshot */ }
    killApp();
    process.exit(1);
  }
})().catch((error) => {
  console.error('TASK4 UI VERIFY FAILED:', error && error.stack || error);
  killApp();
  process.exit(1);
});
