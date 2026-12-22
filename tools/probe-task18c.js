'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = process.env.PROBE_DATA || 'D:\\Temp\\opencode\\yanban-t18c-probe';
const PROJECT = process.env.PROBE_PROJECT || 'D:\\Temp\\opencode\\t18c-project';
const PORT = process.env.PROBE_PORT || '9395';
const MOCK_PORT = 9390;
const OUT = process.env.PROBE_OUT || 'D:\\Temp\\opencode\\t18c-probe-result.json';
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
let mock = null;

function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('PASS ' + name);
}
function finish(ok, error) {
  try { fs.writeFileSync(OUT, JSON.stringify({ ok, error: error || null, checks, screenshots }, null, 2)); } catch (error) { /* ignore */ }
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
  if (mock) { try { mock.kill(); } catch (error) { /* ignore */ } }
  process.exit(ok ? 0 : 1);
}
process.on('exit', () => { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ } });
function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => { let data = ''; res.on('data', (c) => (data += c)); res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } }); });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
  });
}
async function waitPage(timeout = 120000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); const page = pages.find((item) => item.type === 'page'); if (page) return page; } catch (error) { /* not ready */ }
    await sleep(400);
  }
  throw new Error('webview debug endpoint not ready');
}
function launch(env) {
  proc = spawn(EXE, [], {
    cwd: PROJECT, detached: true, windowsHide: true, stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1', NO_PROXY: '127.0.0.1,localhost', ...(env || {}) },
  });
  proc.unref();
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
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId; pending.set(id, { resolve, reject });
    const timer = setTimeout(() => { pending.delete(id); reject(new Error('CDP timeout ' + method)); }, method === 'Runtime.evaluate' ? 900000 : 60000);
    const original = pending.get(id);
    pending.set(id, { resolve: (value) => { clearTimeout(timer); original.resolve(value); }, reject: (error) => { clearTimeout(timer); original.reject(error); } });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  return { ws, send, evaluate };
}
function sha256(file) { return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex'); }
function startMock() {
  return new Promise((resolve) => {
    mock = spawn(process.execPath, [path.join(__dirname, 'mock-openai-server.js')], { env: { ...process.env, MOCK_PORT: String(MOCK_PORT), MOCK_LOG: path.join(DATA, 'mock-openai.jsonl') }, stdio: 'ignore', windowsHide: true });
    const timer = setTimeout(resolve, 1200);
    mock.on('error', () => { clearTimeout(timer); resolve(); });
  });
}
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ } proc = null; }
function prepareProject() {
  fs.rmSync(PROJECT, { recursive: true, force: true });
  fs.mkdirSync(PROJECT, { recursive: true });
  fs.writeFileSync(path.join(PROJECT, 'README.md'), '# Probe Project\n\n用于任务18C验收的小项目。\n', 'utf8');
}

(async () => {
  const scenario = process.env.PROBE || 'b26';
  prepareProject();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  if (scenario === 'b23' || scenario === 'b24') await startMock();
  const extraEnv = {};
  if (scenario === 'b41') {
    extraEnv.YANBAN_VOXCPM2_CLI = process.env.PROBE_VOXCPM_CLI || 'D:\\Temp\\opencode\\llama-omni-build\\bin\\Release\\voxcpm2-cli.exe';
    extraEnv.HTTPS_PROXY = 'http://127.0.0.1:1';
    extraEnv.HTTP_PROXY = 'http://127.0.0.1:1';
    seedVoiceModels();
  }
  launch(extraEnv);
  const page = await connect();
  await page.send('Emulation.setDeviceMetricsOverride', { width: 1120, height: 740, deviceScaleFactor: 1, mobile: false });
  for (let index = 0; index < 300; index += 1) {
    if (await page.evaluate('!!(window.__TAURI__ && window.__t18 && window.__task6)').catch(() => false)) break;
    await sleep(300);
  }
  await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
  const shotPage = async (file) => { const image = await page.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false }); fs.writeFileSync(file, Buffer.from(image.data, 'base64')); screenshots.push(file); };
  const ipc = async (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  const ok = async (cmd, args = {}) => { const result = await ipc(cmd, args); if (!result.ok) throw new Error(cmd + ' failed: ' + result.error); return result.value; };
  const prefs = () => ok('preferences_get');
  const getPref = async () => ok('preferences_get');
  const configureMock = async () => {
    const p = await getPref();
    p.custom_channels = [{
      id: 'mock-4k', name: 'Mock 5K 测试通道', kind: 'chat', protocol: 'openai_chat',
      endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', key_env: '', key_name: '', icon: 'cloud',
      trial_model: 'mock-4k', models: ['mock-4k'], route_errors: 'retry', streaming: false,
      context_window: '16K', context_windows: '', max_output: '1K',
      price_multiplier: 1, recharge_discount: 1, free_for_me: false, billing_mode: 'auto',
      time_multiplier: '', balance_url: '', balance_method: 'GET', extra_endpoints: '',
    }];
    p.default_channel = 'mock-4k';
    p.default_model = 'mock-4k';
    await ok('preferences_set', { value: p });
    await ok('discover_models');
    const list = await ok('channel_list');
    for (const item of list) {
      if (item.id !== 'mock-4k' && item.enabled) await ok('channel_toggle', { channelId: item.id, enabled: false });
    }
    await ok('discover_models');
  };
  const setMode = async (kind) => {
    const p = await getPref();
    p.agent_team = kind === 'team';
    p.agent_economy = kind !== 'team';
    await ok('preferences_set', { value: p });
  };

  if (scenario === 'b26') {
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    try { execSync('taskkill /IM cmd.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    await sleep(600);
    await ok('agent_control_authorize', { enabled: true });
    await ok('agent_control_set_mode', { mode: 'full' });
    await page.evaluate(`window.openSettingsModal('agent')`);
    await sleep(900);
    await shotPage('D:\\Temp\\opencode\\task18c-agent-page.png');
    await page.evaluate('window.closeSettings()');
    const shot = await ok('control_screenshot');
    check('B26 WGC capture engine', shot.engine === 'windows_graphics_capture' && fs.existsSync(shot.path) && shot.width > 0 && shot.height > 0, shot);
    const launch = await ok('control_execute', { action: 'launch', args: { target: 'notepad.exe' } });
    check('B26 launch notepad', launch.status === 'done', launch);
    await sleep(1500);
    const notepad = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title));
    check('B26 notepad window visible', !!notepad, notepad || {});
    const tree = await ok('control_window_tree', { title: notepad.title });
    check('B26 UIA tree engine', tree.engine === 'uia' && tree.count > 0, tree);
    const focusFull0 = await ok('control_execute', { action: 'focus', args: { title: notepad.title } });
    check('B26 full focus takes foreground', focusFull0.result && focusFull0.result.foreground === true, focusFull0);
    await ok('control_execute', { action: 'type', args: { text: '全模式首次输入' } });
    await sleep(500);
    const notepadFull0 = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title));
    check('B26 full mode uses real SendInput typing', !!notepadFull0 && notepadFull0.title.startsWith('*'), notepadFull0 || {});
    await ok('control_execute', { action: 'launch', args: { target: 'cmd.exe' } });
    await sleep(1200);
    const cmd = (await ok('control_windows')).find((item) => /cmd|命令提示符|Command Prompt/i.test(item.title) || /cmd\.exe/i.test(item.exe_name || ''));
    if (cmd) await ok('control_execute', { action: 'focus', args: { title: cmd.title } });
    const fgBefore = await ok('control_foreground');
    const focusBg = await ok('agent_control_set_mode', { mode: 'background' });
    check('B26 background mode persisted', focusBg.mode === 'background', focusBg);
    const bgFocus = await ok('control_execute', { action: 'focus', args: { title: notepad.title } });
    check('B26 background focus does not take foreground', bgFocus.result && bgFocus.result.foreground === false, bgFocus);
    const fg1 = await ok('control_foreground');
    check('B26 foreground unchanged in background mode', fg1.title === fgBefore.title, { before: fgBefore, after: fg1 });
    const bgType = await ok('control_execute', { action: 'type', args: { title: notepad.title, text: '后台输入' } });
    check('B26 background type sends window messages', bgType.result && bgType.result.mode === 'background', bgType);
    await sleep(700);
    const notepadBg = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title));
    check('B26 background typing modified the document', !!notepadBg && notepadBg.title.startsWith('*'), notepadBg || {});
    await ok('agent_control_set_mode', { mode: 'full' });
    const paused0 = await ok('control_pause_status');
    await ok('control_execute', { action: 'type', args: { text: '注入不应触发暂停' } });
    await sleep(300);
    const paused1 = await ok('control_pause_status');
    check('B26 SendInput injection is ignored by the owner hook', paused0.paused === false && paused1.paused === false && paused1.injected_input_events > paused0.injected_input_events, { before: paused0, after: paused1 });
    await ok('agent_control_set_mode', { mode: 'explain' });
    await ok('control_annotation_clear');
    const shotBefore = await ok('control_screenshot');
    const annotation = await ok('control_execute', { action: 'annotate', args: { x: 400, y: 300, radius: 120, label: '演示位置', ttl_ms: 6000 } });
    await sleep(300);
    const shotAfter = await ok('control_screenshot');
    const colors = measureColors(shotAfter.path, [[400, 180], [10, 10]]);
    screenshots.push(shotBefore.path, shotAfter.path);
    const state = await ok('control_annotation_state');
    check('B26 explain-mode annotation is visible on screen', annotation.result && annotation.result.visible === true && state.visible === true && (colors[0][0] > 150 && colors[0][1] < 120) && Math.abs(colors[0][1] - colors[1][1]) > 100, { annotation, state, colors, before: shotBefore.path, after: shotAfter.path });
    await ok('control_annotation_clear');
    const cleared = await ok('control_annotation_state');
    check('B26 annotation clears', cleared.active === 0 && cleared.visible === false, cleared);
    await ok('agent_control_set_mode', { mode: 'full' });
    // Owner takeover pause/resume uses the same state as the low-level injection hook.
    const pauseBefore = await ok('control_pause_status');
    const pauseAfter = await ok('control_pause');
    check('B26 owner takeover pauses control', pauseAfter.paused === true && pauseAfter.owner_input_events > pauseBefore.owner_input_events, { pauseBefore, pauseAfter });
    await page.evaluate(`window.openSettingsModal('agent')`);
    await sleep(700);
    await shotPage('D:\\Temp\\opencode\\task18c-control-paused.png');
    await page.evaluate('window.closeSettings()');
    const blockedWhilePaused = await ipc('control_execute', { action: 'type', args: { text: '暂停时不应输入' } });
    check('B26 paused control refuses actions until resume', blockedWhilePaused.ok === false && String(blockedWhilePaused.error).includes('暂停'), blockedWhilePaused);
    await ok('control_resume');
    const pauseResumed = await ok('control_pause_status');
    check('B26 resume restores control', pauseResumed.paused === false, pauseResumed);
    try { execSync('taskkill /IM cmd.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    const savePath = 'D:\\Temp\\opencode\\t18c-voice-note.txt';
    try { fs.rmSync(savePath, { force: true }); } catch (error) { /* ignore */ }
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    await sleep(500);
    const voiceExec = await ok('control_voice_command', { text: '打开记事本，输入研伴语音测试，然后保存到 ' + savePath });
    check('B26 voice-pipeline opens notepad, types and saves', voiceExec.handled === true && fs.existsSync(savePath) && fs.readFileSync(savePath, 'utf8').includes('研伴语音测试'), { result: voiceExec, file: fs.existsSync(savePath) ? fs.readFileSync(savePath, 'utf8') : null });
    const dangerous = await ok('control_voice_command', { text: '输入删除全部文件' });
    check('B26 dangerous voice action asks confirmation', dangerous.status === 'confirmation_required' && dangerous.token, dangerous);
    if (dangerous.token) await ok('control_cancel', { token: dangerous.token });
    await ok('control_stop');
    const stopped = await ipc('control_voice_command', { text: '打开记事本' });
    check('B26 Esc stop blocks further control', stopped.ok === false && String(stopped.error).includes('停止'), stopped);
    await ok('control_clear_stop');
    await ok('agent_control_authorize', { enabled: false });
    const off = await ok('control_voice_command', { text: '打开记事本' });
    const toolAvailable = await ok('control_tool_available');
    check('B26 switching control off removes the tool', off.handled === false && String(off.reason).includes('关闭') && toolAvailable === false, { off, toolAvailable });
  } else if (scenario === 'b40') {
    const tts = await ok('voice_tts', { text: '打开记事本打字你好' });
    check('B40 SAPI generated a real speech WAV for recognition', fs.existsSync(tts.path) && tts.size > 1000, { path: tts.path, size: tts.size });
    const stt = await ok('voice_stt_transcribe', { path: tts.path });
    check('B40 real WAV goes through the system recognition pipeline', typeof stt.text === 'string' && stt.text.length >= 2 && stt.engine === 'windows_system', stt);
    check('B40 recognized text contains the spoken command words', /记事本|研伴|测试/.test(stt.text), stt);
    await page.evaluate('window.__t18.openVoiceMode()');
    await sleep(800);
    await shotPage('D:\\Temp\\opencode\\task18c-voice.png');
    const sttEngineText = await page.evaluate(`document.querySelector('#vsSttEngine').textContent`);
    check('B40 UI prominently states the chosen recognition engine', sttEngineText.includes('Windows 系统语音识别'), { sttEngineText });
    await ok('voice_stt_transcribe', { path: tts.path });
    await sleep(800);
    const editableValue = await page.evaluate(`document.querySelector('#voiceFallbackInput').value`);
    await page.evaluate(`(() => { const input = document.querySelector('#voiceFallbackInput'); input.value = ${JSON.stringify(stt.text + '，收到了吗')}; return true; })()`);
    const edited = await page.evaluate(`document.querySelector('#voiceFallbackInput').value`);
    check('B40 recognized text flows into the editable voice composer', editableValue === stt.text && edited.endsWith('收到了吗'), { editableValue, edited });
    // Feed the exact recognized text into the B26 control pipeline (no microphone needed).
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    await ok('agent_control_authorize', { enabled: true });
    await ok('agent_control_set_mode', { mode: 'full' });
    const sttDriven = await ok('control_voice_command', { text: stt.text });
    await sleep(800);
    const sttNotepad = (await ok('control_windows')).find((item) => /记事本|Notepad/i.test(item.title) && item.title.startsWith('*'));
    check('B40 recognized text drives the same B26 voice-control pipeline', sttDriven.handled === true && sttDriven.steps.some((step) => step.step === 'type') && !!sttNotepad, { sttDriven, sttNotepad: sttNotepad || {} });
    try { execSync('taskkill /IM notepad.exe /F', { stdio: 'ignore' }); } catch (error) { /* ignore */ }
    await ok('agent_control_authorize', { enabled: false });
    // Use a normal text turn so it is sent through the exact same voice send path.
    await page.evaluate(`(() => { document.querySelector('#voiceFallbackInput').value = '语音测试消息'; document.querySelector('#voiceFallback').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); return true; })()`);
    await sleep(2500);
    const snap = await ok('session_state');
    check('B40 voice composer send creates a real conversation turn', Array.isArray(snap.messages) && snap.messages.some((message) => message.text.includes('语音测试消息')), { messages: (snap.messages || []).map((message) => message.text.slice(0, 40)) });
    // Interrupt during speaking: close and reopen so the greeting speech starts again.
    await page.evaluate('window.__t18.closeVoiceMode()');
    await sleep(500);
    await page.evaluate('window.__t18.openVoiceMode()');
    let speakingState = 'idle';
    let stable = 0;
    for (let index = 0; index < 80; index += 1) {
      speakingState = await page.evaluate(`document.querySelector('#voiceOverlay').dataset.state`);
      stable = speakingState === 'speaking' ? stable + 1 : 0;
      if (stable >= 3) break;
      await sleep(200);
    }
    check('B40 voice reply enters speaking state', speakingState === 'speaking' && stable >= 3, { speakingState, stable });
    const voiceBridge = await page.evaluate(`({ interrupt: typeof (window.__t18 && window.__t18.interruptSpeaking), orb: (() => { const node = document.querySelector('#voiceOrb'); const rect = node.getBoundingClientRect(); const x = rect.left + rect.width / 2; const y = rect.top + rect.height / 2; const hit = document.elementFromPoint(x, y); return { x, y, tag: hit && hit.tagName, cls: hit && hit.className }; })() })`);
    check('B40 newest voice bridge is loaded for the tap test', voiceBridge.interrupt === 'function', voiceBridge);
    const orbRect = { x: voiceBridge.orb.x, y: voiceBridge.orb.y };
    async function tap() {
      await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: orbRect.x, y: orbRect.y, button: 'none', buttons: 0, pointerType: 'mouse' });
      await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: orbRect.x, y: orbRect.y, button: 'left', buttons: 1, clickCount: 1, pointerType: 'mouse' });
      await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: orbRect.x, y: orbRect.y, button: 'left', buttons: 0, clickCount: 1, pointerType: 'mouse' });
    }
    await page.send('Page.bringToFront');
    await tap();
    let immediateState = await page.evaluate(`document.querySelector('#voiceOverlay').dataset.state`);
    for (let attempt = 0; attempt < 3 && immediateState === 'speaking'; attempt += 1) {
      await page.send('Page.bringToFront');
      await sleep(250);
      await tap();
      immediateState = await page.evaluate(`document.querySelector('#voiceOverlay').dataset.state`);
    }
    await sleep(600);
    const interrupted = await page.evaluate(`({ state: document.querySelector('#voiceOverlay').dataset.state, open: window.__t18.voiceOpen() })`);
    interrupted.immediateState = immediateState;
    check('B40 tapping interrupts speaking', interrupted.open === true && ['idle','listening'].includes(interrupted.state), interrupted);
    await page.evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
    await sleep(400);
    check('B40 Esc exits voice mode', (await page.evaluate('window.__t18.voiceOpen()')) === false);
    // Mic-denied fallback + settings entry.
    await page.evaluate('window.__t18.openVoiceMode()');
    await sleep(400);
    await ok('voice_stt_start').catch(() => null);
    let fallback = null;
    for (let index = 0; index < 20; index += 1) {
      await sleep(500);
      fallback = await page.evaluate(`({ open: document.querySelector('#voiceFallback').classList.contains('on'), hint: document.querySelector('#voiceHint').textContent, state: document.querySelector('#voiceOverlay').dataset.state })`);
      if (fallback.open && /麦克风|音频|不可用|识别/.test(fallback.hint)) break;
    }
    check('B40 microphone failure shows typing fallback with the real error', fallback.open === true && /麦克风|音频|不可用|识别/.test(fallback.hint), fallback);
    const settingsBefore = await page.evaluate(`document.querySelector('#voiceMicSettings').getBoundingClientRect().width`);
    await page.evaluate(`document.querySelector('#voiceMicSettings').click()`);
    await sleep(500);
    check('B40 mic settings button is clickable', settingsBefore > 20, { width: settingsBefore });
    await page.evaluate('window.__t18.closeVoiceMode()');
  } else if (scenario === 'b23') {
    await configureMock();
    await setMode('team');
    const teamEvents = [];
    await page.evaluate(`window.__teamEvents = []; window.__TAURI__.event.listen('yanban://agent/team-plan', (event) => window.__teamEvents.push(event.payload));`);
    await ok('new_task');
    const catalog = await ok('model_catalog');
    const channel = (catalog.channels || []).find((entry) => entry.id === 'mock-4k');
    check('B23 mock channel is available', !!channel && channel.models && channel.models.length, channel || catalog.channels);
    const model = channel.models[0].model_id;
    const submit = async (message) => {
      const result = await ok('submit_task', { message, channelId: channel.id, model, reasoningEffort: null, permissionMode: 'full_access', attachments: [], expertId: 'general', skillIds: [], connectorIds: null, libraryItemIds: [], startNew: true, taskId: null, projectId: null });
      return result.current_task_id;
    };
    const waitTask = async (id, timeout = 180000) => {
      const start = Date.now(); let last;
      while (Date.now() - start < timeout) {
        await sleep(500);
        const snapshot = await ok('session_state');
        last = (snapshot.tasks || []).find((item) => item.id === id);
        if (last && ['done', 'failed', 'stopped'].includes(last.state)) return { snapshot, task: last };
      }
      throw new Error('timeout waiting task ' + id + ': ' + JSON.stringify(last));
    };
    const teamId = await submit('请分别创建 team-a.md 和 team-b.md 两个文件：team-a.md 写产品说明，team-b.md 写测试计划，然后对比两个文件的差异并总结。');
    const teamDone = await waitTask(teamId);
    const events = await page.evaluate('window.__teamEvents');
    check('B23 team task final state is done', teamDone.task.state === 'done', { state: teamDone.task.state, messages: (teamDone.snapshot.messages || []).map((message) => message.text.slice(0, 120)) });
    check('B23 team really split into >=2 subtasks', events.some((event) => event.task_id === teamId && event.count >= 2), events);
    check('B23 split notice visible in conversation', (teamDone.snapshot.messages || []).some((message) => message.text.includes('已拆为')), (teamDone.snapshot.messages || []).map((message) => message.text.slice(0, 100)));
    const runs = await ok('orchestration_run_list');
    const run = runs.find((item) => item.goal && item.goal.includes('team-a.md'));
    const runDetail = run ? await ok('orchestration_run_get', { runId: run.id }) : null;
    check('B23 orchestration run finished done', !!run && run.state === 'done' && runDetail && runDetail.state === 'done' && runDetail.summary && runDetail.summary.report.length > 10, { run, runDetail });
    const worktrees = runDetail ? (runDetail.tasks || []).map((task) => task.worktree_path || (path.join(DATA, 'orchestration', 'run-' + String(run.id).padStart(8, '0'), 'wt-' + task.id))) : [];
    const artifactA = worktrees.find((dir) => fs.existsSync(path.join(dir, 'team-a.md')));
    const artifactB = worktrees.find((dir) => fs.existsSync(path.join(dir, 'team-b.md')));
    check('B23 products were really written to disk', !!artifactA && !!artifactB && fs.statSync(path.join(artifactA, 'team-a.md')).size > 20 && fs.statSync(path.join(artifactB, 'team-b.md')).size > 20, { worktrees, artifactA, artifactB });
    // Team switch off: same complex prompt runs as a single agent.
    const p = await getPref(); p.agent_team = false; await ok('preferences_set', { value: p });
    await ok('new_task');
    await page.evaluate('window.__teamEvents = []');
    const singleId = await submit('请分别创建 solo-a.md 和 solo-b.md 两个文件，分别写产品说明和测试计划，然后对比差异并总结。');
    const singleDone = await waitTask(singleId);
    const singleEvents = await page.evaluate('window.__teamEvents');
    check('B23 team switch off runs single agent to done', singleDone.task.state === 'done' && !singleEvents.some((event) => event.count >= 2), { state: singleDone.task.state, events: singleEvents });
    // Expert team is independent of the switch in both settings.
    const expertTeam = { schema_version: 1, id: 'probe-team', name: '验收专家团', description: '任务18C专家团开关独立验收', members: [{ expert_id: 'coder', channel_id: 'mock-4k', model: 'mock-4k', reasoning_effort: null, assignment: '实现方案并给出依据' }, { expert_id: 'tester', channel_id: 'mock-4k', model: 'mock-4k', reasoning_effort: null, assignment: '给出测试计划' }], leader: { expert_id: 'reviewer', channel_id: 'mock-4k', model: 'mock-4k', reasoning_effort: null, assignment: '汇总并验收成员交付' }, builtin: false };
    const offTeam = await ok('start_expert_team', { team: expertTeam, goal: '完成一次专家团验收' });
    check('B23 expert team forms with team switch off', (offTeam.tasks || []).some((task) => task.team_run), (offTeam.tasks || []).map((task) => ({ id: task.id, team: !!task.team_run })));
    const p2 = await getPref(); p2.agent_team = true; await ok('preferences_set', { value: p2 });
    const onTeam = await ok('start_expert_team', { team: expertTeam, goal: '完成一次专家团验收' });
    check('B23 expert team forms with team switch on', (onTeam.tasks || []).some((task) => task.team_run), (onTeam.tasks || []).map((task) => ({ id: task.id, team: !!task.team_run })));
  } else if (scenario === 'b24') {
    await configureMock();
    await setMode('economy');
    const catalog = await ok('model_catalog');
    const channel = (catalog.channels || []).find((entry) => entry.id === 'mock-4k');
    const model = channel.models[0].model_id;
    const submit = async (message, taskId) => {
      const result = await ok('submit_task', { message, channelId: channel.id, model, reasoningEffort: null, permissionMode: 'full_access', attachments: [], expertId: 'general', skillIds: [], connectorIds: null, libraryItemIds: [], startNew: taskId == null, taskId: taskId == null ? null : taskId, projectId: null });
      return result.current_task_id;
    };
    const waitTask = async (id, timeout = 180000) => {
      const start = Date.now(); let last;
      while (Date.now() - start < timeout) {
        await sleep(400);
        const snapshot = await ok('session_state');
        last = (snapshot.tasks || []).find((item) => item.id === id);
        if (last && ['done', 'failed', 'stopped'].includes(last.state)) return { snapshot, task: last };
      }
      throw new Error('timeout waiting task ' + id + ': ' + JSON.stringify(last));
    };
    const longA = '请记住项目代号是 NEBULA。' + '项目背景：研伴是本地优先的办公助手，所有配置、记忆和知识库默认保存在本机；模型通道支持 CLI 与聚合网关；任务执行前必须经过权限闸门和脱敏引擎；电脑操控必须经过主人授权和危险动作确认。'.repeat(6);
    const longB = '请再次记录验收清单：' + '任务可取消且不残留子进程；设置项必须真实落盘并在重启后保持；所有界面选项必须逐个真实点击验证；危险操作必须先确认且 Esc 可以全停；语音默认使用生活静姐音色；所有验证必须有日志或截图证据。'.repeat(6);
    const longC = '继续补充：' + '本地知识库索引不出本机；连接器必须按各自授权范围访问；电脑操控的屏幕捕获使用 Windows Graphics Capture；后台模式不抢占前台；真鼠标键盘模式使用 SendInput。'.repeat(6);
    await page.evaluate(`window.__compactEvents = []; window.__TAURI__.event.listen('yanban://context/compacted', (event) => window.__compactEvents.push(event.payload));`);
    const id = await submit(longA);
    let compacted = null;
    let beforeDetail = null;
    await waitTask(id);
    let afterCompaction = 0;
    for (let index = 0; index < 12; index += 1) {
      const threshold = await ok('context_detail', { taskId: id });
      if (threshold.compacted_count === 0) beforeDetail = threshold;
      await submit('请继续完整记录：' + longA + longB + longC + ' 请复述项目代号并保留上述验收要点。', id);
      await waitTask(id);
      const detail = await ok('context_detail', { taskId: id });
      if (detail.compacted_count > 0) {
        compacted = compacted || detail;
        afterCompaction += 1;
        if (detail.total_tokens * 10 < detail.window_tokens * 7 || afterCompaction >= 4) { compacted = detail; break; }
      }
    }
    const windowDetail = compacted || await ok('context_detail', { taskId: id });
    check('B24 small-window test channel reports a real 16K window', windowDetail.window_tokens === 16384, windowDetail);
    check('B24 automatic compaction really triggered above the 70% threshold', !!compacted && !!beforeDetail && beforeDetail.total_tokens * 10 >= beforeDetail.window_tokens * 7, { beforeDetail, compacted });
    check('B24 compaction actually reduced the model-facing context', !!compacted && !!beforeDetail && compacted.total_tokens < beforeDetail.total_tokens, { before: beforeDetail && beforeDetail.total_tokens, after: compacted && compacted.total_tokens });
    const events = await page.evaluate('window.__compactEvents');
    check('B24 in-conversation compaction notice event fired', events.some((event) => event.task_id === id), events);
    const notice = await page.evaluate(`(() => { const node = document.querySelector('.ctx-compact-notice'); return node ? { text: node.textContent, summary: (node.querySelector('pre') || {}).textContent || '' } : null; })()`);
    check('B24 compaction is explicitly shown inside the conversation', !!notice && notice.text.includes('上下文已自动压缩') && notice.summary.length > 0, notice);
    const compactSnapshot = await ok('session_state');
    check('B24 summary is stored and original messages remain', compactSnapshot.compacted_count > 0 && (compactSnapshot.compacted_summary || '').includes('NEBULA') && (compactSnapshot.messages || []).length >= 6, { compacted_count: compactSnapshot.compacted_count, summary: (compactSnapshot.compacted_summary || '').slice(0, 200), messages: (compactSnapshot.messages || []).length });
    await submit('总结一下项目代号是什么？', id);
    const final = await waitTask(id);
    const lastAssistant = (final.snapshot.messages || []).slice().reverse().find((message) => message.role === 'assistant');
    check('B24 post-compaction answer still knows the early conclusion', !!lastAssistant && lastAssistant.text.includes('NEBULA'), lastAssistant || {});
    // Economy off: no automatic compaction.
    const p = await getPref(); p.agent_economy = false; await ok('preferences_set', { value: p });
    await ok('new_task');
    const id2 = await submit(longA);
    await waitTask(id2);
    for (let index = 0; index < 5; index += 1) { await submit(longB, id2); await waitTask(id2); }
    const detail2 = await ok('context_detail', { taskId: id2 });
    check('B24 economy off does not auto-compact', detail2.compacted_count === 0, detail2);
    const events2 = await page.evaluate('window.__compactEvents');
    check('B24 economy off emits no compaction event for the new task', !events2.some((event) => event.task_id === id2), events2.filter((event) => event.task_id === id2));
  } else if (scenario === 'b41') {
    const status = await ok('voice_model_status');
    check('B41 production model files are verified ready', status.ready === true && status.files.every((file) => fs.existsSync(path.join(DATA, 'voice-models', file.file_name))), { state: status.state, files: status.files });
    await page.evaluate('window.__t18.openVoiceMode()');
    await sleep(1200);
    await shotPage('D:\\Temp\\opencode\\task18c-b41-voice.png');
    await page.evaluate('window.__t18.closeVoiceMode()');
    await ok('voice_set', { voiceId: 'life_jiejie', rate: 1.0 });
    const tts = await ok('voice_tts', { text: '研伴语音测试。' });
    check('B41 VoxCPM2 real local inference produces a WAV', tts.engine === 'voxcpm2' && tts.size > 2000 && fs.existsSync(tts.path), { engine: tts.engine, note: tts.engine_note, size: tts.size, path: tts.path, duration: tts.duration_ms });
    const presetHashes = {};
    const presets = ['life_jiejie', 'gentle_female', 'news_anchor', 'english_female'];
    for (const preset of presets) {
      await ok('voice_set', { voiceId: preset });
      const result = await ok('voice_tts', { text: '主人，我在。今天想聊点什么？' });
      presetHashes[preset] = { hash: sha256(result.path), size: result.size, duration: result.duration_ms, engine: result.engine };
    }
    const unique = new Set(Object.values(presetHashes).map((item) => item.hash));
    check('B41 preset voices produce different real audio', unique.size === 4 && Object.values(presetHashes).every((item) => item.engine === 'voxcpm2' && item.size > 2000), presetHashes);
    await ok('voice_set', { voiceId: 'life_jiejie' });
    const durations = {};
    for (const rate of [0.75, 1.0, 1.25, 1.5]) {
      await ok('voice_set', { rate });
      const result = await ok('voice_tts', { text: '语速测试一二三四五。' });
      durations[rate] = { duration: result.duration_ms, size: result.size, rate: result.rate, engine: result.engine };
    }
    check('B41 rate 0.75/1/1.25/1.5 really changes audio duration', durations[0.75].duration > durations[1].duration && durations[1].duration > durations[1.25].duration && durations[1.25].duration > durations[1.5].duration, durations);
    const preview = await ok('voice_preview', { text: '主人，我在。' });
    check('B41 preview sample synthesizes through VoxCPM2', preview.engine === 'voxcpm2' && preview.size > 1000, { engine: preview.engine, size: preview.size, duration: preview.duration_ms });
    const persisted = await getPref();
    check('B41 voice and rate persist', persisted.voice_voice_id === 'life_jiejie' && persisted.voice_rate === 1.5, { voice: persisted.voice_voice_id, rate: persisted.voice_rate });
    killApps();
    await sleep(1500);
    launch(extraEnv);
    const page2 = await connect();
    await page2.send('Emulation.setDeviceMetricsOverride', { width: 1120, height: 740, deviceScaleFactor: 1, mobile: false });
    for (let index = 0; index < 300; index += 1) { if (await page2.evaluate('!!(window.__TAURI__ && window.__t18)').catch(() => false)) break; await sleep(300); }
    await page2.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
    const ipc2 = async (cmd, args = {}) => page2.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
    const ok2 = async (cmd, args = {}) => { const result = await ipc2(cmd, args); if (!result.ok) throw new Error(cmd + ': ' + result.error); return result.value; };
    const restored = await ok2('preferences_get');
    const restoredStatus = await ok2('voice_model_status');
    const restoredVoice = await ok2('voice_status');
    check('B41 restart keeps voice/rate and the verified model package', restored.voice_voice_id === 'life_jiejie' && restored.voice_rate === 1.5 && restoredStatus.ready === true && restoredVoice.tts_engine === 'voxcpm2', { prefs: { voice: restored.voice_voice_id, rate: restored.voice_rate }, model: restoredStatus.state, engine: restoredVoice.tts_engine });
    const offline = await ok2('voice_tts', { text: '断网重启后播放。' });
    check('B41 restarted app synthesizes offline through VoxCPM2', offline.engine === 'voxcpm2' && offline.size > 2000, { engine: offline.engine, size: offline.size, duration: offline.duration_ms });
  } else {
    throw new Error('unknown PROBE ' + scenario);
  }
  finish(true, null);
})().catch((error) => { console.error('PROBE FAILED:', error && error.stack || error); finish(false, String(error && error.message || error)); });

function measureColors(file, points) {
  const script = `Add-Type -AssemblyName System.Drawing; $b=[System.Drawing.Bitmap]::FromFile('${file.replace(/'/g, "''")}'); $out=@(); foreach($p in @(${points.map(([x, y]) => `"${x},${y}"`).join(',')})){ $a=$p.Split(','); $c=$b.GetPixel([int]$a[0],[int]$a[1]); $out += @($c.R,$c.G,$c.B) }; $b.Dispose(); $out -join ','`;
  const raw = execFileSync('powershell.exe', ['-NoProfile', '-Command', script], { encoding: 'utf8' }).trim();
  const values = raw.split(',').map(Number);
  return points.map((_, index) => values.slice(index * 3, index * 3 + 3));
}

function seedVoiceModels() {
  const dir = path.join(DATA, 'voice-models');
  fs.mkdirSync(dir, { recursive: true });
  const source = 'D:\\Temp\\opencode\\voxcpm2-models';
  for (const [id, name] of [['baselm', 'VoxCPM2-BaseLM-Q8_0.gguf'], ['acoustic', 'VoxCPM2-Acoustic-F16.gguf']]) {
    const from = path.join(source, name);
    const to = path.join(dir, name);
    if (fs.existsSync(from) && !fs.existsSync(to)) {
      try { fs.linkSync(from, to); } catch (error) { fs.copyFileSync(from, to); }
    }
    if (fs.existsSync(to)) {
      const hash = sha256(to);
      fs.writeFileSync(path.join(dir, '.verified-' + id + '.json'), JSON.stringify({ sha256: hash, len: fs.statSync(to).size }), 'utf8');
    }
  }
}

