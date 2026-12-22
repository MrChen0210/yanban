/*
 * Task 5 GUI + real pairing verification.
 * Real Tauri WebView2 window over CDP, real yanban-assistant MCP stdio client,
 * real relay process, real custom MCP assistant (yanban-mcp).
 * Screenshots and result JSON go to D:\Temp\opencode.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const net = require('net');
const path = require('path');
const { spawn, execSync } = require('child_process');

module.paths.unshift('D:\\Temp\\opencode\\task5-node\\node_modules');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const ASSIST = path.join(ROOT, 'target', 'debug', 'yanban-assistant.exe');
const MCP = path.join(ROOT, 'target', 'debug', 'yanban-mcp.exe');
const RELAY = path.join(ROOT, 'target', 'debug', 'yanban-relay.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task5-verify';
const MCPROOT = 'D:\\Temp\\opencode\\yanban-task5-mcp-root';
const MCPHOME = 'D:\\Temp\\opencode\\yanban-task5-mcp-home';
const PORT = '9242';
const RESULT = 'D:\\Temp\\opencode\\task5-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1500000);
const watchdog = setTimeout(() => {
  console.error('TASK5 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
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
  for (const name of ['yanban-desktop.exe', 'yanban-assistant.exe', 'yanban-relay.exe']) {
    try { execSync('taskkill /IM ' + name + ' /T /F', { stdio: 'ignore' }); } catch (error) { /* not running */ }
  }
}
process.on('exit', () => { try { killApps(); } catch (error) { /* best effort */ } });
process.on('SIGINT', () => { killApps(); process.exit(130); });
process.on('SIGTERM', () => { killApps(); process.exit(143); });

function maskCode(code) {
  if (!code) return '';
  const plain = String(code);
  return plain.length < 9 ? '******' : plain.slice(0, 4) + '……' + plain.slice(-4);
}

function assert(condition, message) { if (!condition) throw new Error(message); }
function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const port = server.address().port;
      server.close(() => resolve(port));
    });
  });
}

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
  const screenshotClip = async (file, clip) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false, clip });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot, screenshotClip };
}

class McpClient {
  constructor(home) {
    this.home = home;
    this.child = spawn(ASSIST, [], {
      env: { ...process.env, YANBAN_MCP_HOME: home },
      stdio: ['pipe', 'pipe', 'ignore']
    });
    this.buffer = '';
    this.nextId = 0;
    this.pending = new Map();
    this.child.stdout.on('data', (chunk) => {
      this.buffer += chunk.toString('utf8');
      let index;
      while ((index = this.buffer.indexOf('\n')) >= 0) {
        const line = this.buffer.slice(0, index).trim();
        this.buffer = this.buffer.slice(index + 1);
        if (!line) continue;
        let message;
        try { message = JSON.parse(line); } catch (error) { continue; }
        if (message.id && this.pending.has(message.id)) {
          const waiter = this.pending.get(message.id);
          this.pending.delete(message.id);
          waiter.resolve(message);
        }
      }
    });
  }
  request(method, params = {}, timeoutMs = 30000) {
    return new Promise((resolve, reject) => {
      const id = ++this.nextId;
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error('MCP timeout: ' + method));
      }, timeoutMs);
      this.pending.set(id, {
        resolve: (message) => { clearTimeout(timer); resolve(message); },
        reject: (error) => { clearTimeout(timer); reject(error); }
      });
      this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
    });
  }
  notify(method, params = {}) {
    this.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', method, params }) + '\n');
  }
  async initialize() {
    const reply = await this.request('initialize', {
      protocolVersion: '2025-11-25',
      capabilities: {},
      clientInfo: { name: 'task5-verify', version: '1' }
    });
    this.notify('notifications/initialized');
    return reply;
  }
  async tool(name, args = {}, timeoutMs = 40000) {
    const response = await this.request('tools/call', { name, arguments: args }, timeoutMs);
    const result = response.result || {};
    const text = result.content && result.content[0] ? result.content[0].text : JSON.stringify(result);
    let parsed = null;
    try { parsed = JSON.parse(text); } catch (error) { parsed = null; }
    return { isError: !!result.isError, text, parsed, raw: result };
  }
  stop() {
    try { this.child.stdin.end(); } catch (error) { /* ignore */ }
    try { this.child.kill(); } catch (error) { /* ignore */ }
  }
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

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.rmSync(MCPROOT, { recursive: true, force: true });
  fs.mkdirSync(MCPROOT, { recursive: true });
  fs.rmSync(MCPHOME, { recursive: true, force: true });
  fs.mkdirSync(MCPHOME, { recursive: true });
  fs.writeFileSync(path.join(MCPROOT, 'task5-custom-proof.txt'), 'task5 custom mcp proof');
  const screenshots = [];
  const checks = [];
  const check = (name, truth, detail) => {
    assert(truth, name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
    checks.push({ name, ok: true, detail });
  };
  const shot = async (page, name) => {
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };
  const failureModes = {};
  let mcp = null;
  let relay = null;
  killApps();
  await sleep(600);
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
  const page = await connect();
  try {
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitFor(page, `typeof window.openSettingsModal === 'function' && document.querySelector('#settingsMain') !== null`, 180000, 'app ui ready');
    const ipc = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)})`);
    await page.evaluate(`window.openSettingsModal('assistant')`);
    await waitFor(page, `document.querySelector('#asstGenBtn') !== null`, 30000, 'assistant page');
    await waitFor(page, `document.querySelector('[data-agent-row="muse"] [data-agent-status]').textContent !== '读取中…'`, 30000, 'assistant state loaded');

    const initial = await ipc('assistant_list');
    check('assistant_list returns Muse / Dot / 小豆 / custom with real initial state',
      initial.assistants.length === 4 &&
      ['muse', 'dot', 'xiaodou', 'custom'].every((id) => initial.assistants.some((item) => item.id === id)) &&
      initial.assistants.every((item) => item.connected === false),
      initial.assistants.map((item) => ({ id: item.id, connected: item.connected })));
    check('six interface permissions default to enabled',
      ['view', 'dispatch', 'model', 'tools', 'library', 'schedule'].every((key) => initial.permissions[key] && initial.permissions[key].enabled === true),
      Object.fromEntries(Object.entries(initial.permissions).map(([key, value]) => [key, value.enabled])));
    check('permission card is greyed out while no assistant is connected',
      await page.evaluate(`document.querySelector('#asstPermCard').classList.contains('disabled') && Array.from(document.querySelectorAll('[data-asst-perm]')).every((sw) => sw.disabled)`) === true);
    await shot(page, 'task5-assistant-initial.png');

    await page.evaluate(`document.querySelector('#asstGenBtn').click()`);
    await waitFor(page, `document.querySelector('#asstCodeBox').classList.contains('show') && document.querySelector('#asstCodeVal').textContent.length > 0`, 30000, 'pairing code');
    const code = await page.evaluate(`window.asstState.code`);
    const instruction = await page.evaluate(`window.asstState.instruction`);
    const pending = await ipc('pairing_status');
    check('generate pairing code creates a real 8-digit numeric one-time code and 5-minute pending state',
      /^\d{8}$/.test(code) &&
      pending.pending && pending.pending.expires_ms - Date.now() > 290000 && pending.pending.expires_ms - Date.now() <= 300000,
      { code: maskCode(code), expires_in_ms: pending.pending ? pending.pending.expires_ms - Date.now() : null });
    check('pairing status never exposes the pairing code',
      !JSON.stringify(pending).includes(code),
      { status_keys: Object.keys(pending) });
    check('B28 接入指令含专属标识与连接地址、不含配对码',
      !!instruction && /专属标识/.test(instruction) && /连接地址/.test(instruction) && !String(instruction).includes(code),
      { instruction_masked: String(instruction || '').replace(new RegExp(code, 'g'), '********') });
    check('B28 助理页不再显示二维码并可复制接入指令',
      await page.evaluate(`document.querySelector('#asstCodeBox .pair-qr') === null && !!document.querySelector('#asstCopyInstructBtn')`) === true);
    await shot(page, 'task5-pairing-code.png');

    mcp = new McpClient(MCPHOME + '-muse');
    const init = await mcp.initialize();
    check('real MCP client initializes yanban-assistant over stdio',
      init.result && init.result.serverInfo && init.result.serverInfo.name === 'yanban-assistant', init.result && init.result.serverInfo);
    const toolList = await mcp.request('tools/list', {});
    const toolNames = (toolList.result.tools || []).map((tool) => tool.name);
    check('MCP tools include pair/status/list_windows/list_actions', ['pair', 'status', 'list_windows', 'list_actions'].every((name) => toolNames.includes(name)), toolNames);
    const paired = await mcp.tool('pair', { code, assistant: 'Muse', confirm: true });
    check('external assistant pairs with the generated code and receives a long-term credential',
      paired.isError === false && paired.parsed && paired.parsed.paired === true && paired.parsed.status && paired.parsed.status.protocol === 'yanban-pair/1',
      { paired: paired.parsed && paired.parsed.paired, assistant: paired.parsed && paired.parsed.assistant, protocol: paired.parsed && paired.parsed.status && paired.parsed.status.protocol });
    const statusReply = await mcp.tool('status', {});
    const windowsReply = await mcp.tool('list_windows', {});
    const actionsReply = await mcp.tool('list_actions', {});
    check('status / list_windows / list_actions all succeed after pairing',
      statusReply.isError === false && windowsReply.isError === false && actionsReply.isError === false &&
      windowsReply.parsed && Array.isArray(windowsReply.parsed.tasks) && actionsReply.parsed && Array.isArray(actionsReply.parsed.actions),
      { status: statusReply.isError, windows: windowsReply.isError, actions: actionsReply.isError, action_count: actionsReply.parsed && actionsReply.parsed.actions ? actionsReply.parsed.actions.length : null });
    const searchAction = actionsReply.parsed.actions.find((action) => action.action === 'search_library_hits');
    check('list_actions includes parameter type and required metadata; Option limit is not required',
      searchAction &&
      searchAction.params.find((param) => param.name === 'query' && param.type === 'string' && param.required === true) &&
      searchAction.params.find((param) => param.name === 'limit' && param.type === 'integer' && param.required === false),
      searchAction && searchAction.params);

    const omitReply = await mcp.tool('action', { action: 'search_library_hits', params: { query: 'task5-option-omitted' } });
    check('Option parameter can be omitted without sending null', omitReply.isError === false, { isError: omitReply.isError, result: omitReply.parsed });
    await waitFor(page, `document.querySelector('[data-agent-row="muse"] .asst-dot.on') !== null && document.querySelector('[data-asst-agent="muse"]').textContent === '撤销'`, 15000, 'Muse connected in GUI');
    const connected = await ipc('assistant_list');
    check('assistant page shows Muse really connected (not hard-coded)', connected.assistants.find((item) => item.id === 'muse').connected === true && connected.any_connected === true);
    await shot(page, 'task5-assistant-connected.png');

    await waitFor(page, `document.querySelector('[data-asst-perm="dispatch"]').disabled === false`, 10000, 'permission switch enabled');
    await page.evaluate(`document.querySelector('[data-asst-perm="dispatch"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => value.permissions.dispatch.enabled === false)`, 10000, 'dispatch permission off');
    const denied = await mcp.tool('action', { action: 'new_task', params: {} });
    check('turning off 新建派发任务 makes MCP action new_task rejected with a clear permission error',
      denied.isError === true && /新建派发任务/.test(denied.text) && /已关闭/.test(denied.text), denied.text);
    await shot(page, 'task5-permission-off.png');
    await page.evaluate(`document.querySelector('[data-asst-perm="dispatch"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => value.permissions.dispatch.enabled === true)`, 10000, 'dispatch permission on');
    const allowed = await mcp.tool('action', { action: 'new_task', params: {} });
    check('re-enabling 新建派发任务 restores the action', allowed.isError === false, { isError: allowed.isError });

    const categoryChecks = [
      { key: 'view', label: '查看状态和任务', method: 'status' },
      { key: 'model', label: '选择智能体和模型', action: 'set_default_model' },
      { key: 'tools', label: '调用专家、技能与连接器', action: 'call_connector_tool' },
      { key: 'library', label: '读写资料库', action: 'list_library' },
      { key: 'schedule', label: '设定时任务', action: 'list_scheduled_tasks' }
    ];
    for (const item of categoryChecks) {
      await ipc('assistant_permissions_set', { key: item.key, enabled: false });
      const reply = item.method
        ? await mcp.tool(item.method, {})
        : await mcp.tool('action', { action: item.action, params: {} });
      check('permission switch ' + item.key + ' rejects its action category with a clear message',
        reply.isError === true && reply.text.includes(item.label) && reply.text.includes('已关闭'), reply.text);
      await ipc('assistant_permissions_set', { key: item.key, enabled: true });
    }

    await page.evaluate(`document.querySelector('[data-asst-agent="muse"]').click()`);
    await waitFor(page, `document.querySelector('[data-asst-agent="muse"]').textContent === '连接'`, 15000, 'Muse revoked in GUI');
    const revokedList = await ipc('assistant_list');
    check('revoking Muse clears the real binding in the GUI', revokedList.any_connected === false && revokedList.assistants.find((item) => item.id === 'muse').connected === false);
    const revokedStatus = await mcp.tool('status', {});
    check('after revoke the MCP interface immediately rejects access',
      revokedStatus.isError === true && /(已撤销|过期或无效)/.test(revokedStatus.text), revokedStatus.text);
    const afterRevoke = await ipc('pairing_status');
    check('pairing_status has no bound assistant after revoke', afterRevoke.bound === null);
    mcp.stop();
    mcp = null;
    await shot(page, 'task5-assistant-revoked.png');

    await page.evaluate(`document.querySelector('[data-asst-agent="custom"]').click()`);
    await waitFor(page, `document.querySelector('#asstCustomForm').hidden === false`, 10000, 'custom form');
    await page.evaluate(`(() => {
      const set = (id, value) => { const el = document.getElementById(id); el.value = value; el.dispatchEvent(new Event('change', { bubbles: true })); };
      set('asstCustomName', '本地测试助理');
      set('asstCustomCommand', ${JSON.stringify(MCP)});
      set('asstCustomArgs', ${JSON.stringify(MCPROOT)});
      document.querySelector('#asstCustomSave').click();
    })()`);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => { const item = value.assistants.find((entry) => entry.id === 'custom'); return !!(item && item.connected && item.tools.length >= 1); })`, 30000, 'custom assistant connected');
    const customList = await ipc('assistant_list');
    const customCard = customList.assistants.find((item) => item.id === 'custom');
    check('custom MCP assistant can be added through the UI and exposes real tools', customCard.connected === true && customCard.tools.includes('list_directory'), customCard.tools);
    const customCall = await ipc('assistant_mcp_call', { tool: 'list_directory', args: { path: '.' } });
    const customText = customCall && customCall.content && customCall.content[0] ? customCall.content[0].text : '';
    check('custom MCP assistant can call a real tool successfully', /task5-custom-proof\.txt/.test(customText), customText.slice(0, 300));
    await shot(page, 'task5-custom-assistant.png');
    await page.evaluate(`document.querySelector('[data-asst-agent="custom"]').click()`);
    await waitFor(page, `window.__TAURI__.core.invoke('assistant_list').then((value) => value.assistants.find((entry) => entry.id === 'custom').connected === false)`, 15000, 'custom assistant revoked');

    await page.evaluate(`window.selectSettings('devices')`);
    await waitFor(page, `document.querySelector('#devPairVal').textContent.length === 6 && document.querySelector('#devPairVal').textContent !== '------'`, 15000, 'device pairing code');
    const deviceCodeOne = await page.evaluate(`document.querySelector('#devPairVal').textContent`);
    const deviceQrOne = await page.evaluate(`document.querySelector('.dev-pair-bar .pair-qr .pair-qr-bg').getAttribute('src')`);
    await page.evaluate(`document.querySelector('#devRegenBtn').click()`);
    await waitFor(page, `document.querySelector('#devPairVal').textContent !== ${JSON.stringify(deviceCodeOne)}`, 15000, 'device pairing code regenerated');
    const deviceCodeTwo = await page.evaluate(`document.querySelector('#devPairVal').textContent`);
    const deviceQrTwo = await page.evaluate(`document.querySelector('.dev-pair-bar .pair-qr .pair-qr-bg').getAttribute('src')`);
    check('device page generates a real 6-character code and regenerates code plus QR together',
      /^[A-Z0-9]{6}$/.test(deviceCodeOne) && /^[A-Z0-9]{6}$/.test(deviceCodeTwo) && deviceCodeOne !== deviceCodeTwo && deviceQrOne !== deviceQrTwo,
      { first: maskCode(deviceCodeOne), second: maskCode(deviceCodeTwo), lengths: [deviceCodeOne.length, deviceCodeTwo.length], qr_changed: deviceQrOne !== deviceQrTwo });
    await shot(page, 'task5-device-pairing.png');

    const failInvite = await ipc('pairing_begin', { relay: null });
    const unusable = new McpClient(MCPHOME + '-errors');
    await unusable.initialize();
    let reply = await unusable.tool('pair', { code: failInvite.code, assistant: 'Test', confirm: true, relay: '127.0.0.1:1' });
    failureModes.relay_unreachable = { kind: '实测（真实 MCP 客户端指向不可达端口）', message: reply.text };
    check('failure mode: relay unreachable has its own message', /无法连接中继/.test(reply.text), reply.text);
    const relayPort = await freePort();
    relay = spawn(RELAY, ['127.0.0.1:' + relayPort], { stdio: 'ignore' });
    await sleep(600);
    reply = await unusable.tool('pair', { code: failInvite.code, assistant: 'Test', confirm: true, relay: '127.0.0.1:' + relayPort });
    failureModes.peer_offline = { kind: '实测（真实中继进程在线但无研伴注册）', message: reply.text };
    check('failure mode: peer offline is distinguished from relay failure', /对端不在线/.test(reply.text), reply.text);
    reply = await unusable.tool('pair', { code: 'ABC', assistant: 'Test', confirm: true });
    failureModes.invalid_code = { kind: '实测（真实 MCP 客户端提交无效格式码）', message: reply.text };
    check('failure mode: invalid code is distinguished', /配对码格式无效|配对码已过期或无效/.test(reply.text), reply.text);
    const canceledInvite = await ipc('pairing_begin', { relay: null });
    await ipc('pairing_clear', { unbind: false });
    reply = await unusable.tool('pair', { code: canceledInvite.code, assistant: 'Test', confirm: true });
    failureModes.expired_or_canceled = { kind: '实测（取消一次性码后立即尝试）+ 单测覆盖 5 分钟到期与 10 分钟锁定分支', message: reply.text };
    check('failure mode: expired/canceled code is distinguished', /配对码已过期或无效|已撤销/.test(reply.text), reply.text);
    unusable.stop();
    try { relay.kill(); } catch (error) { /* ignore */ }
    relay = null;

    const bindFile = path.join(DATA, 'pairing-v1', 'binding.bin');
    const assistantFile = path.join(DATA, 'assistant-v1', 'state.bin');
    const secretLeak = [bindFile, assistantFile].filter((file) => fs.existsSync(file)).some((file) => {
      const bytes = fs.readFileSync(file);
      return bytes.includes(Buffer.from(code)) || bytes.includes(Buffer.from(code.replace(/-/g, '')));
    });
    check('pairing code is not stored in plaintext in pairing or assistant vault files', secretLeak === false);

    const result = {
      ok: true,
      checks,
      screenshots,
      failureModes,
      pairing_instruction: { copied_style: '复制接入指令', contains_code: false, qr_removed: true },
      cargoAndRegression: 'run by tools/verify-task5-pairing.ps1'
    };
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2));
    console.log('TASK5 UI VERIFY OK');
    console.log(JSON.stringify(result, null, 2));
    page.ws.close();
    killApps();
    process.exit(0);
  } catch (error) {
    console.error('TASK5 UI VERIFY FAILED:', error && error.stack || error);
    try { await page.screenshot('D:\\Temp\\opencode\\task5-verify-failure.png'); } catch (inner) { /* no screenshot */ }
    if (mcp) mcp.stop();
    if (relay) { try { relay.kill(); } catch (inner) { /* ignore */ } }
    killApps();
    process.exit(1);
  }
})().catch((error) => {
  console.error('TASK5 UI VERIFY FAILED:', error && error.stack || error);
  killApps();
  process.exit(1);
});
