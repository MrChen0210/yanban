/*
 * Task 18 real GUI acceptance.
 * Covers B23-B27, B40, B41 plus the context ring/panel contract. Every check
 * uses the real Tauri WebView2, real Rust commands and real files. Voice-model
 * downloads use a deterministic local HTTP fixture so the same resumable
 * downloader can be exercised offline; the production manifest points at the
 * official VoxCPM2 GGUF files.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task18-accept';
const FIX = 'D:\\Temp\\opencode\\task18-accept-fixture';
const PROJECT = 'D:\\Temp\\opencode\\task18-accept-project';
const PORT = '9385';
const HTTP_PORT = 9386;
const RESULT = 'D:\\Temp\\opencode\\task18-accept-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2400000);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
let httpServer = null;

const watchdog = setTimeout(() => { console.error('TASK18 VERIFY FAILED: watchdog'); finish(false, 'watchdog timeout'); }, WATCHDOG_MS);
watchdog.unref();

function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ } proc = null; }
function finish(ok, error) {
  try { fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8'); } catch (error) { /* ignore */ }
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
    request.on('timeout', () => request.destroy(new Error('timeout')));
    request.on('error', reject);
  });
}
async function waitPage(timeoutMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); const page = pages.find((item) => item.type === 'page'); if (page) return page; } catch (error) { /* not up */ }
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
      const waiter = pending.get(message.id); pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error))); else waiter.resolve(message.result);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => { const id = ++nextId; pending.set(id, { resolve, reject }); ws.send(JSON.stringify({ id, method, params })); });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => { const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }); fs.writeFileSync(file, Buffer.from(shot.data, 'base64')); };
  return { ws, send, evaluate, screenshot };
}
function sha256File(file) { return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex'); }
function dirSize(dir) {
  if (!fs.existsSync(dir)) return 0;
  return fs.readdirSync(dir, { withFileTypes: true }).reduce((sum, entry) => sum + (entry.isDirectory() ? dirSize(path.join(dir, entry.name)) : fs.statSync(path.join(dir, entry.name)).size), 0);
}
function startFixtureServer() {
  return new Promise((resolve) => {
    httpServer = http.createServer((req, res) => {
      const name = decodeURIComponent(req.url.split('?')[0].replace(/^\//, ''));
      const file = path.join(FIX, name);
      if (!fs.existsSync(file)) { res.writeHead(404); res.end(); return; }
      const size = fs.statSync(file).size;
      const range = req.headers.range;
      if (range) {
        const match = /bytes=(\d+)-/.exec(range);
        const start = match ? Number(match[1]) : 0;
        res.writeHead(206, { 'Content-Length': size - start, 'Content-Range': 'bytes ' + start + '-' + (size - 1) + '/' + size });
        fs.createReadStream(file, { start }).pipe(res);
      } else {
        res.writeHead(200, { 'Content-Length': size });
        fs.createReadStream(file).pipe(res);
      }
    });
    httpServer.listen(HTTP_PORT, '127.0.0.1', resolve);
  });
}
function buildFixture() {
  fs.rmSync(FIX, { recursive: true, force: true });
  fs.mkdirSync(FIX, { recursive: true });
  const files = [];
  for (const [id, name, size] of [['baselm', 'VoxCPM2-BaseLM-Q8_0.gguf', 786432], ['acoustic', 'VoxCPM2-Acoustic-F16.gguf', 524288]]) {
    const bytes = crypto.randomBytes(size);
    fs.writeFileSync(path.join(FIX, name), bytes);
    files.push({ id, file_name: name, size, sha256: crypto.createHash('sha256').update(bytes).digest('hex'), url: 'http://127.0.0.1:' + HTTP_PORT + '/' + name, mirror_url: '' });
  }
  fs.writeFileSync(path.join(FIX, 'manifest.json'), JSON.stringify({ files }), 'utf8');
  return files;
}
function launch(env) {
  proc = spawn(EXE, [], { cwd: PROJECT, detached: true, windowsHide: true, stdio: 'ignore', env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1', ...(env || {}) } });
  proc.unref();
}
async function waitReady(page) {
  for (let index = 0; index < 300; index += 1) {
    const ready = await page.evaluate(`!!(window.__TAURI__ && window.__task6 && window.__t18)`).catch(() => false);
    if (ready) return;
    await sleep(400);
  }
  throw new Error('frontend bridges did not become ready');
}
async function closeOverlays(page) {
  await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
}

(async () => {
  const fixture = buildFixture();
  await startFixtureServer();
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.rmSync(PROJECT, { recursive: true, force: true });
  fs.mkdirSync(PROJECT, { recursive: true });
  fs.writeFileSync(path.join(PROJECT, 'README.md'), '# Task 18 project\n', 'utf8');
  launch({ YANBAN_VOICE_MODEL_MANIFEST: path.join(FIX, 'manifest.json') });
  let page = await connect();
  await page.send('Emulation.setDeviceMetricsOverride', { width: 1120, height: 740, deviceScaleFactor: 1, mobile: false });
  await waitReady(page);
  await closeOverlays(page);
  const ipc = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  const ok = async (cmd, args = {}) => { const result = await ipc(cmd, args); if (!result.ok) throw new Error(cmd + ' failed: ' + result.error); return result.value; };
  const pref = async () => ok('preferences_get');

  let prefs = await pref();
  check('B23/B24/B25/B26/B40/B41 defaults', prefs.agent_team === true && prefs.agent_economy === true && prefs.agent_search === true && prefs.agent_control === false && prefs.agent_control_authorized === false && prefs.agent_control_mode === 'plan_only' && prefs.voice_mode === 'hands' && prefs.voice_voice_id === 'life_jiejie' && prefs.voice_rate === 1, { agent_team: prefs.agent_team, agent_economy: prefs.agent_economy, agent_search: prefs.agent_search, agent_control: prefs.agent_control, voice_mode: prefs.voice_mode, voice_id: prefs.voice_voice_id, rate: prefs.voice_rate });

  await page.evaluate(`window.openSettingsModal('agent')`);
  await sleep(900);
  const agentText = await page.evaluate(`document.querySelector('#settingsMain').innerText`);
  check('agent page renders team/economy/search/control/blocklist sections', ['智能体团队管理', '经济模式', 'Agent全应用搜索', '电脑应用操控', '禁止研伴操作的应用'].every((text) => agentText.includes(text)), { text: agentText.slice(0, 500) });
  check('agent page shows the real built-in control component version', agentText.includes('内置 Rust 电脑操控组件 v' + (await ok('agent_control_status')).component_version), { text: agentText.slice(0, 500) });
  await page.screenshot('D:\\Temp\\opencode\\task18-agent-page.png'); screenshots.push('D:\\Temp\\opencode\\task18-agent-page.png');

  const clickOpt = (key, value) => page.evaluate(`(() => { const option = Array.from(document.querySelectorAll('#settingsMain .wb-opt')).find((item) => item.dataset.wbKey === ${JSON.stringify(key)} && item.dataset.wbVal === ${JSON.stringify(value)}); if (!option) return false; option.click(); return true; })()`);
  const clickToggle = (key) => page.evaluate(`(() => { const button = document.querySelector('#settingsMain .wb-switch[data-wb-toggle=${JSON.stringify(key)}]'); if (!button) return false; button.click(); return true; })()`);
  const waitPref = async (key, value, timeout = 10000) => { const start = Date.now(); let last; while (Date.now() - start < timeout) { last = await pref(); if (last[key] === value) return last; await sleep(250); } throw new Error('timeout waiting ' + key + ': ' + JSON.stringify(last && last[key])); };

  check('B23 team option is clicked through the real select', await clickOpt('agentTeam', '关闭')); await waitPref('agent_team', false); check('B23 team switch persists off', (await pref()).agent_team === false);
  check('B23 team option re-clicked on', await clickOpt('agentTeam', '开启')); await waitPref('agent_team', true);

  check('B24 economy switch click', await clickToggle('agentEconomy')); await waitPref('agent_economy', false); check('B24 economy persists off', (await pref()).agent_economy === false);
  check('B24 economy switch click back', await clickToggle('agentEconomy')); await waitPref('agent_economy', true);

  check('B25 search switch click', await clickOpt('agentSearch', '关闭')); await waitPref('agent_search', false);
  const searchOff = await ipc('agent_search', { query: 'NEBULA' });
  check('B25 search tool unavailable when the switch is off', searchOff.ok === false && String(searchOff.error).includes('已关闭'), searchOff);
  check('B25 search switch click back', await clickOpt('agentSearch', '开启')); await waitPref('agent_search', true);
  const knowledge = await ok('knowledge_add_item', { name: '代号测试资料', content: '研伴项目内部代号是 NEBULA-7，负责人是测试组。' });
  const searchOn = await ok('agent_search', { query: 'NEBULA', limit: 10 });
  check('B25 search returns real local hits with source', Array.isArray(searchOn.hits) && searchOn.hits.some((hit) => hit.item_id === knowledge.item_id), { hits: searchOn.hits.length });

  check('B26 control toggle opens authorization confirmation', await page.evaluate(`(() => { document.querySelector('#t18ControlSwitch').click(); return true; })()`));
  await sleep(300);
  check('B26 authorization dialog is visible', await page.evaluate(`document.querySelector('#confirmOverlay').classList.contains('open')`));
  await page.evaluate(`document.querySelector('#confirmOk').click()`);
  await waitPref('agent_control', true);
  check('B26 authorization and switch persist', (await pref()).agent_control_authorized === true);
  check('B26 mode switch click', await page.evaluate(`(() => { const button = Array.from(document.querySelectorAll('[data-t18-mode]')).find((item) => item.dataset.t18Mode === 'full'); if (!button) return false; button.click(); return true; })()`));
  await waitPref('agent_control_mode', 'full');
  const status = await ok('agent_control_status');
  check('B26 status reports the real screen and component version', status.screen_width > 0 && status.screen_height > 0 && /^\d+\.\d+\.\d+$/.test(status.component_version), { width: status.screen_width, height: status.screen_height, version: status.component_version });

  const blocked = await ok('control_blocklist_add', { appName: '命令提示符', exePath: 'C:\\Windows\\System32\\cmd.exe' });
  await page.evaluate(`window.initAgentUI(document.querySelector('#settingsMain'))`);
  await sleep(500);
  const blockedList = await ok('control_blocklist_list');
  check('B27 blocklist row is written to SQLite and rendered', blocked.id > 0 && blockedList.some((item) => item.id === blocked.id) && (await page.evaluate(`document.querySelector('[data-agent-blocked]').innerText`)).includes('命令提示符'));
  const blockedLaunch = await ipc('control_execute', { action: 'launch', args: { target: 'cmd.exe' } });
  check('B27 blocked target is explicitly rejected', blockedLaunch.ok === false && String(blockedLaunch.error).includes('已禁止'), blockedLaunch);

  const shot = await ok('control_screenshot');
  check('B26 screen capture really uses Windows Graphics Capture', fs.existsSync(shot.path) && shot.width > 0 && shot.height > 0 && fs.statSync(shot.path).size > 1000 && shot.engine === 'windows_graphics_capture', shot);
  const windows = await ok('control_windows');
  check('B26 real window list is available', Array.isArray(windows) && windows.length > 0 && windows.every((item) => 'title' in item && 'exe_path' in item), { count: windows.length });
  const launchResult = await ok('control_execute', { action: 'launch', args: { target: 'notepad.exe' } });
  check('B26 launch notepad succeeds after blocklist removal', launchResult.status === 'done');
  await sleep(1500);
  const notepad = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title));
  check('B26 launched process is visible as a real window', !!notepad, notepad || {});
  if (notepad) {
    const tree = await ok('control_window_tree', { title: notepad.title });
    check('B26 window tree really uses UI Automation', tree.engine === 'uia' && tree.count > 0, { engine: tree.engine, count: tree.count, fallback: tree.fallback_reason });
    await ok('control_execute', { action: 'focus', args: { title: notepad.title } });
    await sleep(300);
    await ok('control_execute', { action: 'type', args: { text: '研伴电脑操控测试' } });
    await sleep(500);
    const after = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title));
    check('B26 real SendInput typing marks the document modified', !!after && after.title.startsWith('*'), { before: notepad.title, after: after && after.title });
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
  }
  await ok('control_blocklist_remove', { id: blocked.id });
  check('B27 removing a blocklist row takes effect immediately', !(await ok('control_blocklist_list')).some((item) => item.id === blocked.id));

  await page.evaluate(`document.querySelector('#t18ControlSwitch').click()`);
  await waitPref('agent_control', false);
  check('B26 switching control off persists', (await pref()).agent_control === false);

  await page.evaluate(`window.__t18.openVoiceMode()`);
  await sleep(1600);
  const voiceUi = await page.evaluate(`({ open: window.__t18.voiceOpen(), hidden: document.querySelector('#voiceOverlay').hidden, options: Array.from(document.querySelectorAll('#vsVoice option')).map((option) => option.value), selected: document.querySelector('#vsVoice').value, model: document.querySelector('#vsModelMeta').textContent, state: document.querySelector('#voiceOverlay').dataset.state })`);
  check('B41 voice dialog opens with the default 生活静姐 preset', voiceUi.open && !voiceUi.hidden && voiceUi.options.length === 4 && voiceUi.selected === 'life_jiejie' && voiceUi.model.includes('VoxCPM2'), voiceUi);
  check('B41 VoxCPM2 model package size is disclosed', /VoxCPM2/.test(voiceUi.model) && /约 \d/.test(voiceUi.model), voiceUi.model);
  await page.screenshot('D:\\Temp\\opencode\\task18-voice.png'); screenshots.push('D:\\Temp\\opencode\\task18-voice.png');
  await page.evaluate(`document.querySelector('#vsRate button[data-v="1.5"]').click()`);
  await waitPref('voice_rate', 1.5);
  await page.evaluate(`(() => { const select = document.querySelector('#vsVoice'); select.value = 'gentle_female'; select.dispatchEvent(new Event('change', { bubbles: true })); })()`);
  await waitPref('voice_voice_id', 'gentle_female');
  check('B41 voice and rate selection persist', (await pref()).voice_rate === 1.5 && (await pref()).voice_voice_id === 'gentle_female');
  const tts = await ok('voice_tts', { text: '主人，我在。今天想聊点什么？' });
  check('B41 offline system voice synthesizes a real WAV while the model is absent', tts.size > 1000 && tts.mime === 'audio/wav' && Buffer.from(tts.base64, 'base64').slice(0, 4).toString() === 'RIFF' && tts.engine === 'sapi_fallback', { size: tts.size, voice: tts.voice, engine: tts.engine });
  await page.evaluate(`document.querySelector('#vsMode button[data-v="ptt"]').click()`);
  await waitPref('voice_mode', 'ptt');
  check('B40 push-to-talk mode persists', (await pref()).voice_mode === 'ptt');
  await page.evaluate(`document.querySelector('#vsMode button[data-v="hands"]').click()`);
  await waitPref('voice_mode', 'hands');
  await page.evaluate(`window.__t18.closeVoiceMode()`);

  const voiceModel0 = await ok('voice_model_status');
  check('B41 voice model starts not downloaded (not bundled)', voiceModel0.state === 'not_downloaded' && !voiceModel0.ready, { state: voiceModel0.state });
  await ok('voice_model_download');
  let voiceModel;
  for (let index = 0; index < 120; index += 1) {
    await sleep(500);
    voiceModel = await ok('voice_model_status');
    if (voiceModel.ready || voiceModel.state === 'failed') break;
  }
  check('B41 voice model download completes with real size and SHA verification', voiceModel.ready === true && voiceModel.files.every((item) => fs.existsSync(path.join(DATA, 'voice-models', item.file_name)) && fs.statSync(path.join(DATA, 'voice-models', item.file_name)).size === item.size), voiceModel);
  check('B41 downloaded voice model SHA256 matches the fixture source', voiceModel.files.every((item) => { const spec = fixture.find((entry) => entry.file_name === item.file_name); return spec && sha256File(path.join(DATA, 'voice-models', item.file_name)) === spec.sha256; }), voiceModel.files);
  const afterDownload = await ok('voice_status');
  check('B41 model without the real engine is reported unavailable, never faked', afterDownload.tts_engine === 'unavailable' && /推理引擎|voxcpm2-cli/.test(afterDownload.tts_engine_note), { engine: afterDownload.tts_engine, note: afterDownload.tts_engine_note });
  const noEngineTts = await ipc('voice_tts', { text: '引擎缺失测试' });
  check('B41 synthesis refuses instead of silently using SAPI when the engine is missing', noEngineTts.ok === false && /推理引擎|voxcpm2-cli/.test(String(noEngineTts.error)), noEngineTts);
  const beforeDelete = dirSize(path.join(DATA, 'voice-models'));
  voiceModel = await ok('voice_model_delete');
  check('B41 deleting the voice model releases its files', voiceModel.state === 'not_downloaded' && dirSize(path.join(DATA, 'voice-models')) < beforeDelete, { before: beforeDelete, after: dirSize(path.join(DATA, 'voice-models')) });

  // Context ring/panel geometry.
  const ring = await page.evaluate(`(() => { const el = document.querySelector('.ctx-ring svg'); const panel = document.querySelector('#ctxPanel'); return { ring: el ? el.getBoundingClientRect().width : 0, panel: getComputedStyle(panel).width, panelRadius: getComputedStyle(panel).borderRadius }; })()`);
  check('context ring is 16px and the panel is 278px wide', ring.ring === 16 && ring.panel === '278px', ring);

  // Real conversation, compaction, and B23 on/off.
  const catalog = await ok('model_catalog');
  const channel = (catalog.channels || []).find((entry) => entry.id === 'magpie' && entry.models && entry.models.length) || (catalog.channels || []).find((entry) => entry.models && entry.models.length);
  if (!channel) throw new Error('no usable model channel for task18 real checks');
  const model = channel.models[0].model_id;
  const submit = async (message, taskId) => {
    const result = await ok('submit_task', { message, channelId: channel.id, model, reasoningEffort: (channel.models[0].thinking_levels || [])[2] || null, permissionMode: 'full_access', attachments: [], expertId: 'general', skillIds: [], connectorIds: null, libraryItemIds: [], startNew: taskId == null, taskId: taskId == null ? null : taskId, projectId: null });
    return result.current_task_id;
  };
  const waitTask = async (id, timeout = 300000) => {
    const start = Date.now();
    let last;
    while (Date.now() - start < timeout) {
      await sleep(500);
      const snapshot = await ok('session_state');
      last = (snapshot.tasks || []).find((item) => item.id === id);
      if (last && ['done', 'failed', 'stopped'].includes(last.state)) return { snapshot, task: last };
    }
    throw new Error('timeout waiting task ' + id + ': ' + JSON.stringify(last));
  };
  const firstId = await submit('记住项目代号是 NEBULA，回复收到。');
  await waitTask(firstId);
  await submit('再确认一次项目代号。', firstId);
  await waitTask(firstId);
  await submit('请记录项目背景：研伴是一个面向 Windows 与手机的本地优先办公助手，所有配置、记忆和知识库默认保存在本机；模型通道支持 CLI 与 Magpie 聚合；任务执行前必须经过权限闸门和脱敏引擎；本项目当前阶段的验收重点是智能体页、电脑操控与语音。请用三句话复述这段背景，并保留关键名词。', firstId);
  await waitTask(firstId);
  await submit('请再次记录验收清单：第一，任务可取消且不残留子进程；第二，设置项必须真实落盘并在重启后保持；第三，所有界面选项必须逐个真实点击验证；第四，危险操作必须先确认且 Esc 可以全停；第五，语音默认使用生活静姐音色。请逐条确认收到。', firstId);
  await waitTask(firstId);
  await submit('总结一下我们刚才确认的代号和项目背景要点。', firstId);
  const final = await waitTask(firstId);
  check('B24 conversation has enough messages for compaction', (final.snapshot.messages || []).length >= 6, { messages: (final.snapshot.messages || []).length });
  const compact = await ok('context_compact', { taskId: firstId });
  const compactSnapshot = await ok('session_state');
  check('B24 model-generated summary is stored and original messages remain', compact.summary.length > 10 && compactSnapshot.compacted_count > 0 && (compactSnapshot.messages || []).length >= 6 && compactSnapshot.compacted_summary.includes('NEBULA'), { summary: compact.summary.slice(0, 120), compacted_count: compactSnapshot.compacted_count });

  await page.evaluate(`window.__teamEvents = []; window.__TAURI__.event.listen('yanban://agent/team-plan', (event) => window.__teamEvents.push(event.payload));`);
  await ok('new_task');
  const teamId = await submit('请分别创建 team-a.md 和 team-b.md 两个文件：team-a.md 写产品说明，team-b.md 写测试计划，然后对比两个文件的差异并总结。');
  const teamDone = await waitTask(teamId, 480000);
  const teamEvents = await page.evaluate(`window.__teamEvents`);
  check('B23 complex task is really split into >=2 subtasks and finishes done', teamDone.task.state === 'done' && teamEvents.some((event) => event.task_id === teamId && event.count >= 2), { events: teamEvents, state: teamDone.task.state });
  check('B23 split count is visible in the conversation', (teamDone.snapshot.messages || []).some((message) => message.text.includes('已拆为')), { messages: (teamDone.snapshot.messages || []).map((message) => message.text.slice(0, 80)) });
  const teamEvent = teamEvents.find((event) => event.task_id === teamId && event.run_id);
  const teamRun = teamEvent ? await ok('orchestration_run_get', { runId: teamEvent.run_id }) : null;
  check('B23 orchestration run has a successful summary', !!teamRun && teamRun.state === 'done' && teamRun.summary && teamRun.summary.report.length > 10, teamRun && { state: teamRun.state, summary: teamRun.summary });
  const teamWorktrees = teamRun ? teamRun.tasks.map((task) => task.worktree_path).filter(Boolean) : [];
  check('B23 team products really landed on disk', teamWorktrees.some((dir) => fs.existsSync(path.join(dir, 'team-a.md')) && fs.statSync(path.join(dir, 'team-a.md')).size > 20) && teamWorktrees.some((dir) => fs.existsSync(path.join(dir, 'team-b.md')) && fs.statSync(path.join(dir, 'team-b.md')).size > 20), teamWorktrees);
  prefs = await pref(); prefs.agent_team = false; await ok('preferences_set', { value: prefs });
  await page.evaluate(`window.__teamEvents = []`);
  await ok('new_task');
  const singleId = await submit('请分别创建 solo-a.md 和 solo-b.md 两个文件，分别写产品说明和测试计划，然后对比差异并总结。');
  const singleDone = await waitTask(singleId, 300000);
  const singleEvents = await page.evaluate(`window.__teamEvents`);
  check('B23 team switch off runs the same complex prompt as a single agent', singleDone.task.state === 'done' && !singleEvents.some((event) => event.task_id === singleId && event.count), { events: singleEvents, state: singleDone.task.state });

  // Persistence across restart.
  const persistBlock = await ok('control_blocklist_add', { appName: '记事本', exePath: 'C:\\Windows\\System32\\notepad.exe' });
  killApps(); await sleep(1200);
  launch({ YANBAN_VOICE_MODEL_MANIFEST: path.join(FIX, 'manifest.json') });
  page = await connect(); await waitReady(page); await closeOverlays(page);
  prefs = await ok('preferences_get');
  check('restart keeps B23 team off', prefs.agent_team === false);
  check('restart keeps B26 switch/mode/voice/rate', prefs.agent_control === false && prefs.agent_control_authorized === false && prefs.agent_control_mode === 'full' && prefs.voice_voice_id === 'gentle_female' && prefs.voice_rate === 1.5, { control: prefs.agent_control, authorized: prefs.agent_control_authorized, mode: prefs.agent_control_mode, voice: prefs.voice_voice_id, rate: prefs.voice_rate });
  const persistedBlock = await ok('control_blocklist_list');
  check('restart keeps B27 blocklist rows in SQLite', persistedBlock.some((item) => item.id === persistBlock.id && item.app_name === '记事本'), persistedBlock);
  await ok('control_blocklist_remove', { id: persistBlock.id });
  await page.screenshot('D:\\Temp\\opencode\\task18-after-restart.png'); screenshots.push('D:\\Temp\\opencode\\task18-after-restart.png');

  finish(true, null);
})().catch((error) => {
  console.error('TASK18 VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});
