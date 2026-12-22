/*
 * Task 12 real GUI verification: login modal (no SMS), register + password
 * strength, honest WeChat/network error state, onboarding order, local
 * profile/avatar, memory cloud switch and pending-conflict resolution.
 * Uses the real Tauri WebView2 window; no mock success is displayed.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task12-verify';
const PORT = '9283';
const RESULT = 'D:\\Temp\\opencode\\task12-verify-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 1800000);
const checks = [];
const screenshots = [];
let proc = null;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const watchdog = setTimeout(() => {
  console.error('TASK12 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2));
  } catch (e) { console.error('write result failed', e); }
  stopApp();
  process.exit(ok ? 0 : 1);
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  checks.push({ name, ok: true, detail });
  console.log('OK', name);
}
function stopApp() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (e) { }
  proc = null;
}
process.on('exit', stopApp);
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => {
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
    } catch (error) { }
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
  return { ws, evaluate, screenshot, send };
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
      YANBAN_PERMISSION_TIMEOUT_MS: '5000'
    }
  });
  proc.unref();
  await sleep(2500);
  const page = await connect();
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `!!window.__t12`, 90000, 'task12 bridge');
  await page.evaluate(`(() => { const close = document.querySelector('#changelogOverlay .cl-close, #clClose'); if (close && document.getElementById('changelogOverlay')?.classList.contains('open')) close.click(); return true; })()`);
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
    await sleep(300);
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
function makeTestPng(file) {
  const script = [
    'Add-Type -AssemblyName System.Drawing;',
    '$bmp = New-Object System.Drawing.Bitmap 120,80;',
    '$g = [System.Drawing.Graphics]::FromImage($bmp);',
    '$g.Clear([System.Drawing.Color]::FromArgb(46,107,230));',
    '$g.FillRectangle([System.Drawing.Brushes]::Orange,10,10,30,50);',
    '$bmp.Save(\'' + file.replace(/'/g, "''") + '\',[System.Drawing.Imaging.ImageFormat]::Png);',
    '$g.Dispose(); $bmp.Dispose();'
  ].join(' ');
  execFileSync('powershell', ['-NoProfile', '-Command', script], { stdio: 'ignore' });
}

(async () => {
  const page = await startApp(true);
  fs.mkdirSync('D:\\Temp\\opencode', { recursive: true });

  // 1. Login modal structure and real request failure.
  await waitFor(page, `document.getElementById('loginOverlay').classList.contains('open')`, 20000, 'fresh login modal');
  const modal = await page.evaluate(`(() => {
    const el = document.querySelector('#loginOverlay .login-modal');
    const r = el.getBoundingClientRect();
    return {
      width: r.width, height: r.height,
      hasSms: !!document.getElementById('tabSms') || !!document.getElementById('loginSmsPanel'),
      smsText: el.textContent.includes('短信') || el.textContent.includes('获取验证码'),
      hasWechat: !!document.getElementById('loginQr') && !!document.querySelector('.login-qr-badge svg'),
      hasAccount: !!document.getElementById('loginAccount') && !!document.getElementById('loginPassword')
    };
  })()`);
  check('登录弹窗尺寸约 860×520', modal.width >= 840 && modal.height >= 500, modal);
  check('登录弹窗无短信 tab/验证码入口', !modal.hasSms && !modal.smsText, modal);
  check('账号密码与微信扫码两路存在', modal.hasAccount && modal.hasWechat, modal);
  await shot(page, 'task12-login.png');

  await page.evaluate(`document.getElementById('loginSwitchBtn').click()`);
  await waitFor(page, `!document.getElementById('loginRegPanel').hidden`, 5000, 'register panel');
  await page.evaluate(`(() => { const input = document.getElementById('regPassword'); input.value = 'Task12Pass!'; input.dispatchEvent(new Event('input', { bubbles: true })); return document.querySelector('.pwd-strength').className; })()`);
  const strength = await page.evaluate(`document.querySelector('.pwd-strength').className`);
  check('注册态显示密码强度条', strength.includes('lv'), { cls: strength });
  await shot(page, 'task12-register.png');
  await page.evaluate(`document.getElementById('loginSwitchBtn').click()`);

  await waitFor(page, `document.getElementById('loginQrStatus').textContent.includes('网络不可达')`, 30000, 'wechat honest network error');
  const wechatText = await page.evaluate(`document.getElementById('loginQrStatus').textContent`);
  check('微信扫码真实请求失败如实报网络原因', /网络不可达/.test(wechatText) && !/已登录|成功/.test(wechatText), wechatText);
  await shot(page, 'task12-wechat-error.png');

  await page.evaluate(`document.getElementById('loginSubmit').click()`);
  const shake = await page.evaluate(`document.getElementById('loginAgree').classList.contains('shake') || document.getElementById('loginAgree').classList.contains('warn')`);
  check('协议未勾选抖动提示', shake === true);
  await page.evaluate(`(() => { document.getElementById('loginAgree').click(); document.getElementById('loginAccount').value = 'nobody@example.com'; document.getElementById('loginPassword').value = 'WrongPass123'; document.getElementById('loginSubmit').click(); return true; })()`);
  await waitFor(page, `document.getElementById('loginError').textContent.includes('网络不可达')`, 30000, 'login network error');
  check('登录失败如实区分原因且不假装成功', await page.evaluate(`document.getElementById('loginError').textContent`).then((text) => /网络不可达/.test(text)));

  // 2. Close via × goes to assistant guide, then model guide; onboarding order persisted.
  await page.evaluate(`document.getElementById('loginClose').click()`);
  await waitFor(page, `document.getElementById('asstGuideOverlay').classList.contains('open')`, 8000, 'assistant guide after close');
  await shot(page, 'task12-assistant-guide.png');
  await page.evaluate(`document.getElementById('asstGuideSkip').click()`);
  await waitFor(page, `document.getElementById('setupOverlay').classList.contains('open')`, 8000, 'model guide after assistant');
  await shot(page, 'task12-model-guide.png');
  await page.evaluate(`document.getElementById('setupSkip').click()`);
  const onboarding = await ipc(page, 'onboarding_get');
  check('首次引导顺序 登录→助理→模型', onboarding.login_done && onboarding.assistant_done && onboarding.model_done, onboarding);

  // 3. Local features usable logged out, memory cloud switch explained honestly.
  await page.evaluate(`window.openSettingsModal('memory')`);
  await waitFor(page, `!!document.getElementById('task12SyncState')`, 10000, 'memory page');
  const memoryPage = await page.evaluate(`({ state: document.getElementById('task12SyncState').textContent, hasSync: !!document.getElementById('task12SyncNow'), hasSwitch: !!document.querySelector('#settingsMain [data-wb-toggle="memCloud"]') })`);
  check('未登录云端记忆开关标注登录后同步', memoryPage.hasSwitch && memoryPage.state.includes('登录后同步'), memoryPage);
  await shot(page, 'task12-memory-page.png');
  const memory = await ipc(page, 'memory_add', { content: '任务12验证：未登录也可保存本地记忆', source: 'verify', level: 'user', projectId: '' });
  check('未登录本地记忆可正常新增', Boolean(memory.id) && Boolean(memory.sync_id), { id: memory.id, sync_id: memory.sync_id });
  await page.evaluate(`document.getElementById('task6MemOpen').click()`);
  await waitFor(page, `document.getElementById('memOverlay').classList.contains('open') && document.getElementById('memList').textContent.includes('任务12验证')`, 10000, 'local memory modal');
  await shot(page, 'task12-memory-local.png');
  await page.evaluate(`document.getElementById('memClose').click()`);

  // 4. Profile nickname immediate local effect and avatar crop/save.
  await page.evaluate(`window.openSettingsModal('account')`);
  await waitFor(page, `!!document.getElementById('accountNickname')`, 10000, 'account page');
  await page.evaluate(`(() => { const input = document.getElementById('accountNickname'); input.value = '任务12昵称'; input.dispatchEvent(new Event('change', { bubbles: true })); return true; })()`);
  await waitFor(page, `window.__TAURI__.core.invoke('preferences_get').then(p => p.nickname === '任务12昵称')`, 10000, 'local nickname');
  await waitFor(page, `document.querySelector('.nickname').textContent === '任务12昵称'`, 10000, 'sidebar nickname');
  const sidebarNickname = await page.evaluate(`document.querySelector('.nickname').textContent`);
  check('昵称本地即时生效并同步左下角', sidebarNickname === '任务12昵称', sidebarNickname);
  const avatarPath = 'D:\\Temp\\opencode\\task12-avatar.png';
  makeTestPng(avatarPath);
  const avatar = await ipc(page, 'profile_set_avatar', { path: avatarPath });
  check('头像选图裁方图并存 avatars/avatar.* + 哈希', avatar.path === 'avatars/avatar.png' && avatar.hash.length === 64 && avatar.size_bytes > 0, { path: avatar.path, hash: avatar.hash, size: avatar.size_bytes });
  await page.evaluate(`window.__t12.refreshSession()`);
  await sleep(600);
  const avatarData = await page.evaluate(`document.querySelector('.avatar img') ? document.querySelector('.avatar img').src.slice(0, 22) : ''`);
  check('左下角头像同步更新', avatarData.startsWith('data:image/png;base64'), avatarData);
  await page.evaluate(`window.openSettingsModal('account')`);
  await waitFor(page, `!!document.querySelector('#task12AvatarPreview img')`, 10000, 'profile avatar preview');
  await shot(page, 'task12-profile-avatar.png');
  const tooBig = 'D:\\Temp\\opencode\\task12-too-big.png';
  fs.writeFileSync(tooBig, Buffer.alloc(11 * 1024 * 1024));
  const tooBigResult = await ipcError(page, 'profile_set_avatar', { path: tooBig });
  check('头像超过 10MB 明确报错', !tooBigResult.ok && /10MB/.test(tooBigResult.error), tooBigResult);
  const badPath = 'D:\\Temp\\opencode\\task12-avatar.txt';
  fs.writeFileSync(badPath, 'not an image');
  const badResult = await ipcError(page, 'profile_set_avatar', { path: badPath });
  check('头像格式不支持明确报错', !badResult.ok && /格式不支持/.test(badResult.error), badResult);
  const emailResult = await ipcError(page, 'profile_email_change', { email: 'new@example.com' });
  check('未登录修改邮箱提示先登录不假装', !emailResult.ok && /请先登录/.test(emailResult.error), emailResult);

  // 5. Restart keeps onboarding silent and avatar persisted.
  stopApp();
  await sleep(1200);
  const page2 = await startApp(false);
  const loginOpen = await page2.evaluate(`document.getElementById('loginOverlay').classList.contains('open')`);
  check('引导完成后重启不再自动弹登录', loginOpen === false);
  const avatarAfterRestart = await page2.evaluate(`document.querySelector('.avatar img') ? document.querySelector('.avatar img').src.slice(0, 22) : ''`);
  check('头像重启保持', avatarAfterRestart.startsWith('data:image/png;base64'), avatarAfterRestart);

  // 6. Real pending conflict from the real merge path, then resolve explicitly.
  stopApp();
  await sleep(800);
  execFileSync('cargo', ['run', '-q', '-p', 'yanban-core', '--example', 'task12_seed_conflict', '--', DATA], { cwd: ROOT, stdio: 'inherit', timeout: 300000 });
  const page3 = await startApp(false);
  await page3.evaluate(`window.openSettingsModal('memory')`);
  await waitFor(page3, `!!document.getElementById('task6MemOpen')`, 10000, 'memory page after seed');
  await page3.evaluate(`document.getElementById('task6MemOpen').click()`);
  await waitFor(page3, `document.getElementById('memList').textContent.includes('待确认')`, 10000, 'pending conflict marker');
  const pendingCount = await page3.evaluate(`document.querySelectorAll('#memList [data-mem-resolve]').length`);
  const cloudVisible = await page3.evaluate(`document.getElementById('memList').textContent.includes('任务12云端账号数据不应在未登录时显示')`);
  check('记忆管理弹窗标「待确认」且未登录不显示云端数据', await page3.evaluate(`document.getElementById('memList').textContent.includes('任务12冲突验证：本机版本')`) && pendingCount >= 1 && !cloudVisible, { pendingCount, cloudVisible });
  await shot(page3, 'task12-memory-conflict.png');
  await page3.evaluate(`document.querySelector('#memList [data-mem-resolve]').click()`);
  await waitFor(page3, `!document.getElementById('memList').textContent.includes('待确认')`, 10000, 'conflict resolved');
  check('主人选择后冲突显式解决', await page3.evaluate(`document.getElementById('memList').textContent.includes('任务12冲突验证：本机版本')`), true);
  await shot(page3, 'task12-memory-resolved.png');

  // 7. Auth command errors are never fake successes.
  const session = await ipc(page3, 'auth_session');
  check('未登录状态如实返回 logged_in=false', session.logged_in === false, { logged_in: session.logged_in, endpoint_configured: session.endpoint_configured });
  const logout = await ipc(page3, 'auth_logout');
  check('未登录退出仍如实返回', logout.logged_in === false);

  finish(true);
})().catch((error) => {
  console.error('TASK12 UI VERIFY FAILED:', error && error.stack || error);
  finish(false, String(error && error.message || error));
});
