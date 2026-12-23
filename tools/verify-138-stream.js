/*
 * Task 138 streaming computer-control verification (scripted planner):
 * drives the real app over CDP, enables computer control, checks real
 * change-gated screen capture, feeds line commands through the same
 * parser/safety-gate/execution chain (not a real model call), exercises
 * safety regressions and records real latency numbers into verify138/.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = process.env.YANBAN_EXE || path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\yanban138-stream-data';
const OUT = path.join(ROOT, 'verify138');
const PORT = '9389';
const RESULT = path.join(OUT, 'stream-result.json');
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
let page = null;

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  proc = null;
}
const watchdog = setTimeout(() => finish(false, 'watchdog timeout'), 420000);
watchdog.unref();
process.on('exit', killApps);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function finish(ok, error) {
  try {
    fs.mkdirSync(OUT, { recursive: true });
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (e) { /* ignore */ }
  killApps();
  process.exit(ok ? 0 : 1);
}
function record(name, ok, detail) {
  checks.push({ name, ok: Boolean(ok), detail: detail === undefined ? null : detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  record(name, true, detail);
}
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
async function waitPage(timeoutMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const found = pages.find((item) => item.type === 'page');
      if (found) return found;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const info = await waitPage();
  const ws = new WebSocket(info.webSocketDebuggerUrl);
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
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(OUT, { recursive: true });
  const saveFile = 'D:\\Temp\\yanban138-notepad.txt';
  try { fs.rmSync(saveFile, { force: true }); } catch (e) { /* ignore */ }

  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' }
  });
  proc.unref();

  page = await connect();
  const evaluate = page.evaluate;
  const ipc = async (cmd, args = {}) => {
    const payload = await evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
    return payload.value;
  };
  const ipcResult = async (cmd, args = {}) => evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try { last = await evaluate(expression); if (last) return last; } catch (error) { last = String(error); }
      await sleep(250);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const dismissOverlays = async () => {
    await evaluate(`(() => {
      if (window.__t12 && window.__t12.closeLogin) { try { window.__t12.closeLogin(); } catch (e) {} }
      ['loginOverlay','asstGuideOverlay','setupOverlay','changelogOverlay','settingsOverlay','confirmOverlay','projOverlay','provOverlay','plugOverlay'].forEach((id) => {
        const n = document.getElementById(id); if (n) n.classList.remove('open');
      });
      return true;
    })()`);
    await sleep(250);
  };
  const shot = async (name) => {
    const file = path.join(OUT, name);
    await page.screenshot(file);
    screenshots.push(name);
    return file;
  };

  await waitFor('!!(window.__TAURI__ && window.__TAURI__.core && document.getElementById("home"))', 120000, 'app ready');
  await sleep(2200);
  await dismissOverlays();

  /* ---- 1. 开启操控 + 真实流式捕获 ---- */
  await ipc('control_clear_stop');
  const auth = await ipc('agent_control_authorize', { enabled: true });
  check('电脑操控已开启并授权', auth.enabled === true && auth.authorized === true, auth);
  await ipc('agent_control_set_mode', { mode: 'full' });
  await sleep(2500);
  let status = await ipc('control_stream_status');
  record('流式状态初始快照', true, status);
  check('流式状态字段真实存在', status.ok === true && typeof status.target_fps === 'number' && typeof status.max_edge === 'number' && status.max_edge <= 1280, status);
  if (status.mode === 'screenshot_fallback') {
    record('捕获失败时如实回落截图模式', Boolean(status.fallback_reason), { mode: status.mode, reason: status.fallback_reason });
  } else {
    check('捕获运行在流式模式', status.mode === 'streaming' || status.mode === 'starting', status.mode);
    await waitFor('(async () => { const s = await window.__TAURI__.core.invoke("control_stream_status"); return s.latest_frame && s.latest_frame.seq >= 1; })()', 12000, 'first stream frame');
    status = await ipc('control_stream_status');
    check('流式已产出真实变化帧', Boolean(status.latest_frame) && status.latest_frame.width > 0 && status.latest_frame.bytes > 1000, status.latest_frame);
    check('最新帧文件真实落盘', fs.existsSync(status.latest_frame.path), status.latest_frame.path);
    try { fs.copyFileSync(status.latest_frame.path, path.join(OUT, 'stream-frame-initial.jpg')); } catch (e) { /* ignore */ }
  }
  await shot('40-stream-initial.png');

  /* ---- 2. 任务一：打开记事本 -> 打字 -> 保存 ---- */
  const task1 = await ipc('control_stream_lines', {
    lines: 'launch "notepad.exe"\nwait 1500\nfocus "记事本"\nwait 300\ntype "研伴1.3.8流式验证 hello stream"\nwait 400\npress ctrl+s\nwait 900\ntype "' + saveFile.replace(/\\/g, '\\\\') + '"\nwait 300\npress enter\nwait 1200\n'
  });
  record('任务一逐行命令执行结果', true, task1);
  const task1Executed = (task1.results || []).filter((item) => item.status === 'executed' || item.status === 'done').length;
  check('任务一命令经流式解析器逐行执行', task1Executed >= 8, { executed: task1Executed, total: (task1.results || []).length });
  check('任务一延迟测量为真实正数', Number(task1.inference_first_line_ms) >= 0 && Number(task1.total_ms) > 0, { first: task1.inference_first_line_ms, total: task1.total_ms });
  let saved = false;
  for (let i = 0; i < 12 && !saved; i += 1) {
    saved = fs.existsSync(saveFile) && fs.statSync(saveFile).size > 0;
    if (!saved) await sleep(500);
  }
  if (saved) {
    const bytes = fs.readFileSync(saveFile);
    const text = bytes.toString('utf8');
    record('任务一保存文件存在', true, { path: saveFile, bytes: bytes.length, contains: text.includes('流式验证') });
    check('任务一保存文件内容包含输入文字', text.includes('流式验证'), text.slice(0, 120));
    try { fs.copyFileSync(saveFile, path.join(OUT, 'notepad-saved.txt')); } catch (e) { /* ignore */ }
  } else {
    record('任务一保存文件存在', false, { path: saveFile, note: '保存对话框未落盘（记录为未通过，不伪造）' });
  }
  try {
    const ss = await ipc('control_screenshot');
    if (ss && ss.path && fs.existsSync(ss.path)) fs.copyFileSync(ss.path, path.join(OUT, 'task1-notepad-screenshot.png'));
    record('任务一截图证据已保存', Boolean(ss && ss.path), ss);
  } catch (error) { record('任务一截图证据已保存', false, String(error)); }
  await shot('41-stream-task1.png');

  /* ---- 3. 任务二：切换窗口 -> 点击目标 ---- */
  const task2 = await ipc('control_stream_lines', {
    lines: 'launch "notepad.exe"\nwait 900\nfocus "记事本"\nwait 500\nclick 300 260\nwait 400\n'
  });
  record('任务二逐行命令执行结果', true, task2);
  const task2Executed = (task2.results || []).filter((item) => item.status === 'executed' || item.status === 'done').length;
  check('任务二窗口切换与点击均执行', task2Executed >= 4, { executed: task2Executed, results: task2.results });
  const fg = await ipc('control_foreground');
  check('任务二前台窗口已切换到目标窗口', String(fg.title || '').toLowerCase().includes('记事本') || String(fg.title || '').toLowerCase().includes('notepad'), fg);
  const clickResult = (task2.results || []).find((item) => item.action === 'click');
  check('任务二点击命令到达真实执行层', Boolean(clickResult) && clickResult.result && clickResult.result.status === 'done', clickResult);
  try {
    const ss = await ipc('control_screenshot');
    if (ss && ss.path && fs.existsSync(ss.path)) fs.copyFileSync(ss.path, path.join(OUT, 'task2-click-screenshot.png'));
    record('任务二截图证据已保存', Boolean(ss && ss.path), ss);
  } catch (error) { record('任务二截图证据已保存', false, String(error)); }
  await shot('42-stream-task2.png');

  /* ---- 4. 安全回归：危险动作确认 ---- */
  const danger = await ipcResult('control_stream_lines', { lines: 'type "密码 abc123"\n' });
  const dangerValue = danger.ok ? danger.value : null;
  const dangerFirst = dangerValue && dangerValue.results && dangerValue.results[0];
  check('危险动作（输入密码）触发单独确认', danger.ok && dangerFirst && dangerFirst.status === 'confirmation_required', dangerValue || danger);
  if (dangerFirst && dangerFirst.result && dangerFirst.result.token) {
    await ipcResult('control_cancel', { token: dangerFirst.result.token });
  }
  const pendingAfterCancel = await ipc('control_pending_count');
  check('取消确认后待确认队列清空', pendingAfterCancel === 0, pendingAfterCancel);

  /* ---- 5. 安全回归：Esc 全停中断命令队列 ---- */
  await ipc('control_clear_stop');
  await evaluate(`(() => { window.__streamEsc = window.__TAURI__.core.invoke('control_stream_lines', { lines: 'wait 3500\\ntype "不应输入的内容"\\n' }).then((v) => ({ ok: true, value: v })).catch((e) => ({ ok: false, error: String(e) })); return true; })()`);
  await sleep(450);
  await ipc('control_stop');
  const escResult = await evaluate('window.__streamEsc');
  const escValue = escResult && escResult.ok ? escResult.value : null;
  const escDropped = escValue && ((escValue.dropped || 0) > 0 || (escValue.results || []).some((item) => item.status === 'dropped'));
  check('Esc 全停中断正在执行的命令队列并丢弃剩余命令', Boolean(escResult && escResult.ok && escDropped), escValue || escResult);
  await ipc('control_clear_stop');
  await sleep(600);

  /* ---- 6. 安全回归：用户接管暂停 ---- */
  await ipc('control_pause');
  const pausedResult = await ipcResult('control_execute', { action: 'type', args: { text: '暂停时不应输入' } });
  check('用户接管后操控暂停并拒绝执行', pausedResult.ok === false && String(pausedResult.error).includes('暂停'), pausedResult);
  await ipc('control_resume');
  const resumed = await ipc('control_pause_status');
  check('恢复后暂停状态解除', resumed.paused === false, resumed);

  /* ---- 7. 安全回归：禁止应用列表拒绝 ---- */
  const blockedApp = await ipc('control_blocklist_add', { appName: 'notepad', exePath: 'C:\\Windows\\System32\\notepad.exe' });
  const blockedLaunch = await ipcResult('control_execute', { action: 'launch', args: { target: 'notepad.exe' } });
  check('禁止应用列表命中时拒绝启动', blockedLaunch.ok === false && String(blockedLaunch.error).includes('禁止'), blockedLaunch);
  await ipc('control_blocklist_remove', { id: blockedApp.id });

  /* ---- 8. 四模式语义 ---- */
  await ipc('agent_control_set_mode', { mode: 'plan_only' });
  const planOnly = await ipcResult('control_execute', { action: 'type', args: { text: '只规划不应输入' } });
  check('只规划模式拒绝执行操作', planOnly.ok === false && String(planOnly.error).includes('只规划'), planOnly);
  await ipc('agent_control_set_mode', { mode: 'explain' });
  const explain = await ipcResult('control_execute', { action: 'type', args: { text: '只讲解不应输入' } });
  check('只讲解模式拒绝执行操作', explain.ok === false && String(explain.error).includes('只讲解'), explain);
  await ipc('agent_control_set_mode', { mode: 'background' });
  const bgFocus = await ipc('control_execute', { action: 'focus', args: { title: '记事本' } });
  check('后台模式聚焦不抢占前台', bgFocus.status === 'done' && bgFocus.result && bgFocus.result.foreground === false, bgFocus);
  await ipc('agent_control_set_mode', { mode: 'full' });

  /* ---- 9. 快速决策（规则 + 本地模型状态如实标注） ---- */
  const decideRisk = await ipc('control_stream_decide', { text: '删除这个文件并付款', previousTitle: '记事本', currentTitle: '记事本', diffScore: 0 });
  check('快速决策识别危险动作', decideRisk.risky === true && decideRisk.risk === 4, decideRisk);
  const decideStale = await ipc('control_stream_decide', { text: '打开记事本', previousTitle: '记事本', currentTitle: '计算器', diffScore: 0 });
  check('快速决策识别目标窗口变化导致计划过期', decideStale.needs_replan === true, decideStale);
  const decideDiff = await ipc('control_stream_decide', { text: '打开记事本', previousTitle: '记事本', currentTitle: '记事本', diffScore: 60 });
  check('快速决策识别帧差过大导致计划过期', decideDiff.needs_replan === true, decideDiff);
  record('快速决策后端说明（未下载本地模型时明示回落）', true, { backend: decideRisk.backend, note: decideRisk.note });

  /* ---- 10. 语音 partial 完整度判断（本地规则；真实麦克风未验） ---- */
  const partial1 = await ipc('control_voice_partial', { text: '打开' });
  check('语音半句「打开」不提前启动', partial1.addressed === true && partial1.complete === false && partial1.start === false, partial1);
  const partial2 = await ipc('control_voice_partial', { text: '打开记事本，输入你好' });
  check('语音完整请求提前启动', partial2.complete === true && partial2.start === true, partial2);
  const partial3 = await ipc('control_voice_partial', { text: '停止' });
  check('语音整句停止词识别为停止', partial3.stop === true, partial3);

  /* ---- 11. 延迟日志与最终状态 ---- */
  await sleep(1800);
  const finalStatus = await ipc('control_stream_status');
  record('最终流式状态', true, finalStatus);
  const latencyPath = path.join(DATA, 'control', 'stream-latency.jsonl');
  if (fs.existsSync(latencyPath)) {
    const logText = fs.readFileSync(latencyPath, 'utf8');
    const lines = logText.trim().split(/\r?\n/).filter(Boolean);
    check('延迟 JSONL 日志真实落盘且有记录', lines.length > 0, { lines: lines.length, path: latencyPath });
    try {
      const first = JSON.parse(lines[0]);
      check('延迟日志包含观察/传输/推理/派发/反馈字段', ['observe_ms', 'transport_ms', 'inference_first_line_ms', 'inference_total_ms', 'dispatch_ms', 'feedback_ms'].every((key) => key in first), first);
    } catch (error) { record('延迟日志字段解析', false, String(error)); }
    try { fs.copyFileSync(latencyPath, path.join(OUT, 'stream-latency.jsonl')); } catch (e) { /* ignore */ }
  } else {
    record('延迟 JSONL 日志真实落盘且有记录', false, 'missing ' + latencyPath);
  }
  fs.writeFileSync(path.join(OUT, 'stream-status.json'), JSON.stringify(finalStatus, null, 2), 'utf8');
  if (finalStatus.latest_frame && finalStatus.latest_frame.path && fs.existsSync(finalStatus.latest_frame.path)) {
    try { fs.copyFileSync(finalStatus.latest_frame.path, path.join(OUT, 'stream-frame-final.jpg')); } catch (e) { /* ignore */ }
  }

  await ipc('agent_control_set_mode', { mode: 'plan_only' });
  await ipc('agent_control_authorize', { enabled: false });
  await ipc('control_clear_stop');

  const failed = checks.filter((c) => !c.ok);
  finish(failed.length === 0, failed.length ? failed.map((c) => c.name).join('; ') : null);
})().catch((error) => finish(false, String(error && error.stack ? error.stack : error)));
