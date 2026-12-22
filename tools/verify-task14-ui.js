/*
 * Task 14 real GUI verification:
 * B42 forced pre-send redaction (placeholders outbound, originals restored in reply,
 * redaction_log only kind/count/time, engine fault blocks request, no off switch)
 * B44 usage panel real sources (Magpie port, CLI session records, custom balance,
 * time ranges and used/remaining re-computation, Magpie disconnect -> 暂无数据,
 * bottom-left icon same source as panel, update icon unchanged).
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task14-verify';
const PORT = '9291';
const RESULT = 'D:\\Temp\\opencode\\task14-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const checks = [];
const screenshots = [];
let proc = null;
let echoServer = null;
let magpieProxy = null;
let proxyDown = false;
let echoBase = '';
let magpieProxyUrl = '';
let echoRequests = [];
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => {
  console.error('TASK14 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  stopApp();
  if (echoServer) { try { echoServer.close(); } catch (_) { } }
  if (magpieProxy) { try { magpieProxy.close(); } catch (_) { } }
  process.exit(ok ? 0 : 1);
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) { }
  proc = null;
}
process.on('exit', stopApp);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 8000 }, (res) => {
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
    } catch (_) { }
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
      YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1',
      YANBAN_PERMISSION_TIMEOUT_MS: '5000',
      YANBAN_REDACTION_FAULT_TEST: '1',
      YANBAN_USAGE_TEST_SEED: '1',
      YANBAN_USAGE_MAGPIE_URL: magpieProxyUrl
    }
  });
  proc.unref();
  await sleep(2600);
  const page = await connect();
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `!!window.__t12`, 90000, 'task12 bridge');
  return page;
}
async function shot(page, name) {
  const file = 'D:\\Temp\\opencode\\' + name;
  await page.screenshot(file);
  screenshots.push(file);
  return file;
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try {
      last = await page.evaluate(expression);
      if (last) return last;
    } catch (error) { last = { error: String(error) }; }
    await sleep(250);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}
async function ipc(page, cmd, args = {}) {
  const payload = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
  if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
  return payload.value;
}
async function ipcError(page, cmd, args = {}) {
  return page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) }))`);
}
async function waitTask(page, id, timeoutMs = 120000) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    const state = await ipc(page, 'session_state');
    const task = state.tasks.find((item) => item.id === id);
    last = { state, task };
    if (task && !['running', 'queued', 'paused'].includes(task.state)) return last;
    await sleep(800);
  }
  throw new Error('task did not finish: ' + JSON.stringify(last && last.task));
}
async function closeOnboarding(page) {
  await waitFor(page, `document.getElementById('loginOverlay') && document.getElementById('loginOverlay').classList.contains('open')`, 20000, 'login modal');
  await page.evaluate(`document.getElementById('loginClose').click()`);
  await sleep(600);
  if (await page.evaluate(`!!document.getElementById('asstGuideOverlay') && document.getElementById('asstGuideOverlay').classList.contains('open')`)) {
    await page.evaluate(`document.getElementById('asstGuideSkip').click()`);
    await sleep(500);
  }
  if (await page.evaluate(`!!document.getElementById('setupOverlay') && document.getElementById('setupOverlay').classList.contains('open')`)) {
    await page.evaluate(`document.getElementById('setupSkip').click()`);
    await sleep(500);
  }
}

(async () => {
  fs.mkdirSync('D:\\Temp\\opencode', { recursive: true });

  // Local OpenAI-compatible echo provider: it records the real outbound request and
  // returns the placeholders it saw, proving outbound redaction and local restore.
  echoServer = http.createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const headers = { 'Content-Type': 'application/json; charset=utf-8', Connection: 'close' };
      if (req.url.endsWith('/models')) {
        res.writeHead(200, headers);
        res.end(JSON.stringify({ object: 'list', data: [{ id: 'echo-model', object: 'model', owned_by: 'echo' }] }));
        return;
      }
      if (req.url.endsWith('/balance')) {
        res.writeHead(200, headers);
        res.end(JSON.stringify({ balance: 12.5, currency: 'USD' }));
        return;
      }
      if (req.url.endsWith('/chat/completions')) {
        let parsed = null;
        try { parsed = JSON.parse(body); } catch (_) { parsed = { raw: body }; }
        echoRequests.push({ path: req.url, body: parsed });
        const content = '已按占位符引用：{{SECRET_1}} / {{PHONE_1}} / {{EMAIL_1}} / {{ID_1}} / {{BANK_1}}';
        res.writeHead(200, headers);
        res.end(JSON.stringify({
          id: 'echo-response',
          object: 'chat.completion',
          choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 }
        }));
        return;
      }
      res.writeHead(404, headers);
      res.end('{}');
    });
  });
  await new Promise((resolve) => echoServer.listen(0, '127.0.0.1', resolve));
  echoBase = 'http://127.0.0.1:' + echoServer.address().port;

  // Transparent local proxy to the real Magpie gateway. Toggling proxyDown simulates
  // the gateway being disconnected without touching the real Magpie installation.
  magpieProxy = http.createServer((req, res) => {
    if (proxyDown) { try { req.socket.destroy(); } catch (_) { } return; }
    const target = http.request({ host: '127.0.0.1', port: 3425, path: req.url, method: req.method, headers: req.headers }, (upstream) => {
      res.writeHead(upstream.statusCode || 502, upstream.headers);
      upstream.pipe(res);
    });
    target.on('error', () => { try { res.writeHead(502); res.end(); } catch (_) { } });
    req.pipe(target);
  });
  await new Promise((resolve) => magpieProxy.listen(0, '127.0.0.1', resolve));
  magpieProxyUrl = 'http://127.0.0.1:' + magpieProxy.address().port;

  let page = await startApp(true);
  await closeOnboarding(page);

  /* 1. B42 出站脱敏与界面还原 */
  const provider = await ipc(page, 'custom_provider_save', {
    provider: {
      id: 'echo-provider', name: 'Echo Provider', protocol: 'openai', endpoint: echoBase + '/v1',
      keyName: '', icon: '', trialModel: 'echo-model', models: 'echo-model', routeErrors: 'retry',
      streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K',
      priceMultiplier: 1, rechargeDiscount: 10, freeForMe: false, billingMode: 'auto', timeMultiplier: '',
      balanceUrl: echoBase + '/balance', balanceMethod: 'GET', extraEndpoints: ''
    },
    apiKey: null
  });
  check('自定义测试通道保存并启用', provider && provider.id === 'echo-provider', provider && provider.id);
  await waitFor(page, `window.__TAURI__.core.invoke('model_registry').then(r => r.channels.some(c => c.id === 'echo-provider' && c.models.some(m => m.id === 'echo-model') && c.usable))`, 60000, 'echo provider registry');

  const fakeKey = 'sk-test-1234567890abcdef';
  const fakePhone = '13800138000';
  const fakeEmail = 'alice.test@example.com';
  const fakeId = '11010519491231002X';
  const fakeBank = '4111 1111 1111 1111';
  const prompt = '请原样引用以下内容：密钥 ' + fakeKey + '，手机 ' + fakePhone + '，邮箱 ' + fakeEmail + '，身份证 ' + fakeId + '，银行卡 ' + fakeBank + '。';
  let submitted = await ipc(page, 'submit_task', {
    message: prompt, channelId: 'echo-provider', model: 'echo-model', reasoningEffort: null,
    attachments: [], expertId: 'general', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true
  });
  let taskId = submitted.current_task_id;
  let finished = await waitTask(page, taskId);
  const outbound = echoRequests.filter((item) => item.path.endsWith('/chat/completions'));
  const outboundText = JSON.stringify(outbound);
  check('B42 出站请求已替换为编号占位符',
    outbound.length >= 1 && outboundText.includes('{{SECRET_1}}') && outboundText.includes('{{PHONE_1}}') &&
    outboundText.includes('{{EMAIL_1}}') && outboundText.includes('{{ID_1}}') && outboundText.includes('{{BANK_1}}'),
    outbound.map((item) => item.body && item.body.messages && item.body.messages.map((m) => String(m.content).slice(0, 160))));
  check('B42 出站请求不含任何原值', !outboundText.includes(fakeKey) && !outboundText.includes(fakePhone) && !outboundText.includes(fakeEmail) && !outboundText.includes(fakeId) && !outboundText.includes(fakeBank));
  const replyText = finished.state.messages.filter((m) => m.role === 'assistant').map((m) => m.text).join('\n');
  check('B42 模型回复中的占位符在本地还原为原值',
    replyText.includes(fakeKey) && replyText.includes(fakePhone) && replyText.includes(fakeEmail) && replyText.includes(fakeId) && replyText.includes(fakeBank),
    replyText.slice(0, 300));
  const redactionRows = await ipc(page, 'redaction_log_list', { limit: 50 });
  const redactionJson = JSON.stringify(redactionRows);
  const kinds = new Set(redactionRows.map((row) => row.kind));
  check('redaction_log 只记录类型/数量/时间',
    redactionRows.length >= 5 && ['secret', 'phone', 'email', 'id_card', 'bank_card'].every((kind) => kinds.has(kind)) &&
    redactionRows.every((row) => Object.keys(row).sort().join(',') === 'at_ms,count,id,kind,kind_label') &&
    !redactionJson.includes(fakeKey) && !redactionJson.includes(fakePhone) && !redactionJson.includes(fakeEmail) && !redactionJson.includes('{{SECRET_1}}'),
    redactionRows);
  const dbBytes = fs.existsSync(path.join(DATA, 'yanban.db')) ? fs.readFileSync(path.join(DATA, 'yanban.db')) : Buffer.alloc(0);
  const dbText = dbBytes.toString('utf8');
  check('脱敏映射不落盘：yanban.db 无原值与占位符映射',
    !dbText.includes(fakeKey) && !dbText.includes(fakePhone) && !dbText.includes(fakeEmail) && !dbText.includes('{{SECRET_1}}'),
    { db_bytes: dbBytes.length });

  // Settings only has a read-only explanation and the real redaction log.
  await page.evaluate(`window.openSettingsModal('data')`);
  await waitFor(page, `!!document.getElementById('redactionLogList')`, 10000, 'redaction data section');
  const settingsRedaction = await page.evaluate(`(() => { const list=document.getElementById('redactionLogList'); const section=list ? list.closest('.sm-section') : null; return { text: section ? section.innerText : '', switch: section ? !!section.querySelector('input,[role="switch"]') : null }; })()`);
  check('设置里脱敏为只读说明且没有关闭开关',
    settingsRedaction.text.includes('强制开启') && settingsRedaction.text.includes('原文不出本机') && settingsRedaction.switch === false, settingsRedaction);
  check('数据管理页显示真实脱敏记录', settingsRedaction.text.includes('密钥/令牌') || settingsRedaction.text.includes('手机号') || settingsRedaction.text.includes('邮箱'), settingsRedaction.text.slice(0, 400));
  await shot(page, 'task14-redaction-settings.png');
  await page.evaluate(`document.getElementById('settingsClose').click(); document.getElementById('settingsOverlay').classList.remove('open')`);

  /* 2. B42 引擎故障拦截 */
  const beforeFaultRequests = echoRequests.length;
  await ipc(page, 'redaction_fault_test', { enabled: true });
  const faultSubmit = await ipc(page, 'submit_task', {
    message: '这条消息只用于验证脱敏引擎故障拦截 ' + 'sk-test-1234567890abcdef',
    channelId: 'echo-provider', model: 'echo-model', reasoningEffort: null,
    attachments: [], expertId: 'general', skillIds: [], connectorIds: [], libraryItemIds: [], startNew: true
  });
  const faultFinished = await waitTask(page, faultSubmit.current_task_id);
  const faultText = faultFinished.state.messages.filter((m) => m.role === 'error').map((m) => m.text).join('\n');
  await ipc(page, 'redaction_fault_test', { enabled: false });
  check('B42 脱敏引擎故障时请求被拦截且文案可区分',
    faultText.includes('隐私脱敏失败') && faultText.includes('已拦截发送') && echoRequests.length === beforeFaultRequests,
    { fault: faultText.slice(0, 200), before: beforeFaultRequests, after: echoRequests.length });

  /* 3. B44 Magpie 真实端口数字与断开/恢复 */
  let snapshot = await ipc(page, 'refresh_usage');
  const magpieGroup = snapshot.groups.find((group) => group.id === 'magpie');
  let realQuotas = null;
  try { realQuotas = await getJson('http://127.0.0.1:3425/v1/magpie/quotas'); } catch (_) { realQuotas = null; }
  let expectedAmount = null;
  let expectedUnit = null;
  let expectedName = null;
  if (realQuotas && Array.isArray(realQuotas.data)) {
    for (const providerRow of realQuotas.data) {
      if (!Array.isArray(providerRow.windows)) continue;
      const window = providerRow.windows.find((item) => item.name === 'Total credits') || providerRow.windows.find((item) => typeof item.amount === 'number');
      if (window && typeof window.amount === 'number') {
        expectedAmount = window.amount;
        expectedUnit = window.unit || '';
        expectedName = String(providerRow.provider || '');
        break;
      }
    }
  }
  const knownBuckets = magpieGroup ? magpieGroup.buckets.filter((bucket) => ['known', 'partial'].includes(bucket.state)) : [];
  check('B44 Magpie 卡来自真实 Magpie 端口且有真实数字', !!magpieGroup && knownBuckets.length > 0, magpieGroup && magpieGroup.buckets.map((bucket) => ({ label: bucket.label, used: bucket.used, total: bucket.total, state: bucket.state })));
  if (expectedAmount !== null) {
    const match = knownBuckets.find((bucket) => bucket.label.toLowerCase().includes(expectedName.toLowerCase()) && Math.abs((bucket.used || 0) - expectedAmount) < 0.02);
    check('B44 面板数字与 Magpie 端口返回值一致', !!match, { expected: { provider: expectedName, amount: expectedAmount, unit: expectedUnit }, buckets: knownBuckets.map((bucket) => ({ label: bucket.label, used: bucket.used })) });
  }
  const customUsage = snapshot.groups.find((group) => group.id === 'custom:echo-provider');
  const customBucket = customUsage && customUsage.buckets[0];
  check('B44 自定义供应商卡来自真实余额接口', !!customBucket && customBucket.remaining === 12.5 && customBucket.unit === 'USD' && customBucket.state !== 'unknown', customBucket);
  const cliUsage = snapshot.groups.find((group) => group.id === 'cli-codex');
  check('B44 CLI 卡读取本机 Codex CLI 会话记录或明示暂无数据',
    !!cliUsage && cliUsage.buckets.length > 0 && cliUsage.buckets.every((bucket) => String(bucket.source).includes('~/.codex/sessions')),
    cliUsage && { buckets: cliUsage.buckets.map((bucket) => ({ label: bucket.label, state: bucket.state, source: bucket.source, reason: bucket.reason })), models: cliUsage.models.length });

  proxyDown = true;
  snapshot = await ipc(page, 'refresh_usage');
  const downGroup = snapshot.groups.find((group) => group.id === 'magpie');
  const downKnown = downGroup ? downGroup.buckets.filter((bucket) => ['known', 'partial'].includes(bucket.state)) : [];
  check('B44 断开 Magpie 后其卡没有编造数字', !!downGroup && downKnown.length === 0, downGroup && downGroup.buckets.map((bucket) => ({ state: bucket.state, used: bucket.used, reason: bucket.reason })));
  await page.evaluate(`document.getElementById('usageBtn').click()`);
  await waitFor(page, `document.getElementById('usagePanel').classList.contains('open')`, 10000, 'usage panel open');
  await sleep(1500);
  const downPanelText = await page.evaluate(`document.getElementById('usagePanel').innerText`);
  check('B44 断开 Magpie 后界面显示「暂无数据」', downPanelText.includes('暂无数据'), downPanelText.slice(0, 500));
  await shot(page, 'task14-usage-magpie-down.png');
  proxyDown = false;
  let upGroup = null;
  let upKnown = [];
  for (let attempt = 0; attempt < 8; attempt++) {
    await sleep(800);
    snapshot = await ipc(page, 'refresh_usage');
    upGroup = snapshot.groups.find((group) => group.id === 'magpie');
    upKnown = upGroup ? upGroup.buckets.filter((bucket) => ['known', 'partial'].includes(bucket.state)) : [];
    if (upKnown.length > 0) break;
  }
  check('B44 恢复 Magpie 后重新取到真实数字', upKnown.length > 0, upGroup && upGroup.buckets.map((bucket) => ({ state: bucket.state, reason: bucket.reason })));

  /* 4. B44 usage_events 时间范围真实重算 */
  const now = Date.now();
  await ipc(page, 'usage_test_seed', { channelId: 'magpie', model: 'seed', atMs: now - 10 * 86400000, requests: 2, totalTokens: 100 });
  await ipc(page, 'usage_test_seed', { channelId: 'magpie', model: 'seed', atMs: now - 40 * 86400000, requests: 3, totalTokens: 300 });
  const hToday = await ipc(page, 'usage_history', { range: 'today' });
  const h7d = await ipc(page, 'usage_history', { range: '7d' });
  const h30d = await ipc(page, 'usage_history', { range: '30d' });
  const hAll = await ipc(page, 'usage_history', { range: 'all' });
  check('B44 时间范围对 usage_events 真实重算',
    hToday.requests >= 1 && h7d.requests === hToday.requests && h30d.requests === hToday.requests + 2 && hAll.requests === hToday.requests + 5 &&
    h30d.total_tokens >= hToday.total_tokens + 100 && hAll.total_tokens >= hToday.total_tokens + 400,
    { today: hToday.requests, d7: h7d.requests, d30: h30d.requests, all: hAll.requests, tokens: { today: hToday.total_tokens, d30: h30d.total_tokens, all: hAll.total_tokens } });
  check('B44 usage_events 来自真实模型调用且不含密钥字段', hToday.channels.some((row) => row.reported_requests > 0 && row.total_tokens >= 15) && !JSON.stringify(hToday).includes('{{SECRET_1}}'), hToday.channels);
  await page.evaluate(`document.querySelector('#usagePanel [data-usage-range="30d"]').click()`);
  await sleep(900);
  const panel30 = await page.evaluate(`document.getElementById('usagePanel').innerText`);
  check('B44 面板切换 30 天范围后显示真实重算结果', panel30.includes('30 天') && panel30.includes(String(h30d.requests)) && !panel30.includes('暂无数据：本机 usage_events'), panel30.slice(0, 600));
  // 断开测试期间面板保存的是断开快照；点一次刷新从恢复后的同源快照重绘。
  await page.evaluate(`document.getElementById('usageRefresh').click()`);
  await sleep(2600);
  const usedText = await page.evaluate(`Array.from(document.querySelectorAll('#usagePanel .usage-q-pct')).map(e=>e.textContent).find(t=>/已用\\s+\\d/.test(t)) || ''`);
  const modeResult = await page.evaluate(`(() => { const btn=document.querySelector('#usagePanel [data-usage-mode="remain"]'); if(!btn) return null; btn.click(); return { clicked: true }; })()`);
  await sleep(400);
  const remainText = await page.evaluate(`Array.from(document.querySelectorAll('#usagePanel .usage-q-pct')).map(e=>e.textContent).find(t=>/剩余\\s+\\d/.test(t)) || ''`);
  check('B44 已用/剩余切换对真实百分比重算', !!modeResult && /已用\s+\d/.test(usedText) && /剩余\s+\d/.test(remainText), { used: usedText, mode: modeResult, remain: remainText });
  await page.evaluate(`document.querySelector('#usagePanel [data-usage-mode="used"]').click()`);
  await shot(page, 'task14-usage-panel.png');

  /* 5. 左下角图标与面板同源，更新图标规则不变 */
  const snapshotForIcon = await ipc(page, 'usage_snapshot');
  const iconGroup = snapshotForIcon.groups.find((group) => group.id === 'magpie');
  const iconKnown = iconGroup && iconGroup.buckets.find((bucket) => ['known', 'partial'].includes(bucket.state));
  const iconPanel = await page.evaluate(`document.getElementById('usagePanel').innerText`);
  const iconExists = await page.evaluate(`!!document.getElementById('usageBtn')`);
  check('B44 左下角用量图标与面板同一数据源',
    iconExists && !!iconKnown && iconPanel.includes('来源已读取') && iconPanel.includes(iconKnown.label.split(' · ').pop()),
    { icon: iconExists, bucket: iconKnown && { label: iconKnown.label, used: iconKnown.used, total: iconKnown.total } });
  const updateHidden = await page.evaluate(`(() => { const b=document.getElementById('updateBtn'); return b ? !b.classList.contains('show') : true; })()`);
  check('更新图标仍只在检测到新版时显示', updateHidden === true);

  // Data page screenshot after real log rows exists.
  await page.evaluate(`document.getElementById('usageBtn').click()`);
  await page.evaluate(`window.openSettingsModal('data')`);
  await waitFor(page, `!!document.getElementById('redactionLogList')`, 10000, 'redaction log after task');
  await shot(page, 'task14-redaction-log.png');
  await page.evaluate(`document.getElementById('settingsClose').click(); document.getElementById('settingsOverlay').classList.remove('open')`);

  finish(true, null);
})().catch((error) => {
  console.error('TASK14 UI VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});
