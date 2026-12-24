/*
 * Task 140 online-update verification against a local throttled HTTP source:
 *   1. bad hash          -> rejected, no exe/helper launched, retryable
 *   2. interrupted       -> rejected with human message, retry completes
 *   3. leftover .part    -> discarded and re-downloaded, never opened
 *   4. full upgrade      -> 1.3.7(patched-baseline) -> 1.3.11, progress/speed,
 *                           SHA256 verify, atomic .part->setup.exe rename,
 *                           helper launches setup, new version 1.3.11, prompt cleared.
 * Evidence (screenshots, JSON, server/update/helper logs) goes to verify140/.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const OUT = path.join(ROOT, 'verify143');
const BASE = 'D:\\Temp\\yanban140-update';
const INSTALL = path.join(BASE, 'install');
const OLD_EXE = path.join(BASE, 'old-1.3.7', 'yanban-desktop.exe');
const SETUP_DIR = path.join(ROOT, 'release-out', 'v1.3.11');
const SETUP_PATH = path.join(SETUP_DIR, 'yanban-1.3.11-setup.exe');
const SETUP_SIZE = fs.statSync(SETUP_PATH).size;
const SETUP_SHA = crypto.createHash('sha256').update(fs.readFileSync(SETUP_PATH)).digest('hex');
const PORT = 9398;
const SERVER_PORT = 39487;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let server = null;
let activePage = null;

function record(name, ok, detail) {
  checks.push({ name, ok: Boolean(ok), detail: detail === undefined ? null : detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
}
function check(name, truth, detail) {
  if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
  record(name, true, detail);
}
function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
}
function finish(ok, error) {
  try {
    fs.mkdirSync(OUT, { recursive: true });
    fs.writeFileSync(path.join(OUT, 'update-result.json'), JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (e) { /* ignore */ }
  try { killApps(); } catch (e) { /* ignore */ }
  try { if (server) server.close(); } catch (e) { /* ignore */ }
  process.exit(ok ? 0 : 1);
}
const watchdog = setTimeout(() => finish(false, 'watchdog timeout'), 900000);
watchdog.unref();
process.on('exit', () => { try { killApps(); } catch (e) { /* ignore */ } });

function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 3000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('timeout', () => request.destroy(new Error('request timeout')));
    request.on('error', reject);
  });
}

async function connectPort(port, timeoutMs = 60000) {
  const start = Date.now();
  let last = '';
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + port + '/json');
      const found = pages.find((item) => item.type === 'page');
      if (found) {
        const ws = new WebSocket(found.webSocketDebuggerUrl);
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
        const evaluateNoAwait = async (expression) => {
          const result = await send('Runtime.evaluate', { expression, awaitPromise: false, returnByValue: true });
          if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
          return result.result.value;
        };
        const screenshot = async (file) => {
          const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
          fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
          screenshots.push(path.basename(file));
        };
        return {
          ws, send, evaluate, evaluateNoAwait, screenshot,
          ipc: async (cmd, args = {}) => {
            const payload = await evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
            if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
            return payload.value;
          },
          ipcRaw: (cmd, args = {}) => evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`),
          close: () => { try { ws.close(); } catch (e) { /* ignore */ } }
        };
      }
    } catch (error) { last = String(error); }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint not ready: ' + last);
}

const serverState = { badHash: false, abortAfter: 0, throttleMs: 15, requests: [] };
function manifestJson() {
  const sha = serverState.badHash ? '0'.repeat(64) : SETUP_SHA;
  return JSON.stringify({
    schema_version: 1,
    version: '1.3.11',
    published_at: '2026-12-23',
    release_notes: {
      new: ['本地更新源验收'],
      improved: ['在线更新下载校验与改名'],
      fixed: ['修复 .part 被系统打开与 os error 0 误报']
    },
    full_changelog_url: '',
    windows: {
      name: 'yanban-1.3.11-setup.exe',
      url: `http://127.0.0.1:${SERVER_PORT}/yanban-1.3.11-setup.exe`,
      size: SETUP_SIZE,
      sha256: sha
    },
    sha256sums_url: `http://127.0.0.1:${SERVER_PORT}/SHA256SUMS.txt`
  });
}
function startServer() {
  return new Promise((resolve) => {
    server = http.createServer(async (req, res) => {
      const urlPath = (req.url || '').split('?')[0];
      serverState.requests.push({ at: Date.now(), method: req.method, path: urlPath, range: req.headers.range || '' });
      if (urlPath === '/update-stable.json') {
        const body = Buffer.from(manifestJson(), 'utf8');
        res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': body.length });
        res.end(body);
        return;
      }
      if (urlPath === '/SHA256SUMS.txt') {
        const sha = serverState.badHash ? '0'.repeat(64) : SETUP_SHA;
        const body = Buffer.from(`${sha} *yanban-1.3.11-setup.exe\n`, 'utf8');
        res.writeHead(200, { 'Content-Type': 'text/plain', 'Content-Length': body.length });
        res.end(body);
        return;
      }
      if (urlPath === '/yanban-1.3.11-setup.exe') {
        res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': SETUP_SIZE, 'Connection': 'close' });
        const fd = fs.openSync(SETUP_PATH, 'r');
        const buf = Buffer.alloc(128 * 1024);
        let sent = 0;
        try {
          while (sent < SETUP_SIZE) {
            if (res.destroyed || req.destroyed) break;
            let want = Math.min(buf.length, SETUP_SIZE - sent);
            if (serverState.abortAfter > 0) {
              const remain = serverState.abortAfter - sent;
              if (remain <= 0) {
                console.log(`[server] aborting connection after ${sent} bytes`);
                res.destroy();
                req.socket.destroy();
                break;
              }
              want = Math.min(want, remain);
            }
            const read = fs.readSync(fd, buf, 0, want, sent);
            if (read <= 0) break;
            const ok = res.write(buf.subarray(0, read));
            sent += read;
            if (!ok) await new Promise((done) => res.once('drain', done));
            if (serverState.throttleMs > 0) await sleep(serverState.throttleMs);
          }
          if (sent >= SETUP_SIZE) res.end();
        } catch (error) {
          /* client disconnected mid-write */
        } finally {
          try { fs.closeSync(fd); } catch (e) { /* ignore */ }
          try { if (!res.writableEnded) res.destroy(); } catch (e) { /* ignore */ }
        }
        return;
      }
      res.writeHead(404, { 'Content-Type': 'text/plain' });
      res.end('not found');
    });
    server.listen(SERVER_PORT, '127.0.0.1', () => resolve());
  });
}

function saveLogs(tag, dataDir) {
  const updateRoot = path.join(dataDir, 'updates-v2');
  for (const [name, dest] of [['update.log', `update-${tag}.log`], ['helper.log', `update-helper-${tag}.log`], ['state-v2.json', `update-state-${tag}.json`]]) {
    const src = path.join(updateRoot, name);
    if (fs.existsSync(src)) {
      try { fs.copyFileSync(src, path.join(OUT, dest)); } catch (e) { /* ignore */ }
    }
  }
  fs.writeFileSync(path.join(OUT, `update-server-${tag}.log`), serverState.requests.map((r) => JSON.stringify(r)).join('\n') + '\n', 'utf8');
}
function prepareData(tag, preseedPart) {
  const data = path.join(BASE, 'data-' + tag);
  fs.rmSync(data, { recursive: true, force: true });
  fs.mkdirSync(path.join(data, 'updates-v2'), { recursive: true });
  fs.writeFileSync(path.join(data, 'update-channel.json'), JSON.stringify({
    endpoint: `http://127.0.0.1:${SERVER_PORT}/update-stable.json`,
    environment: 'local-test'
  }), 'utf8');
  if (preseedPart) fs.writeFileSync(path.join(data, 'updates-v2', 'setup.part'), Buffer.alloc(4096, 0x5a));
  return data;
}
async function launchOld(data) {
  killApps();
  await sleep(600);
  const env = {
    ...process.env,
    YANBAN_DATA_DIR: data,
    YANBAN_UPDATE_ROOT: path.join(data, 'updates-v2'),
    YANBAN_WEBVIEW_DEBUG_PORT: String(PORT),
    YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1'
  };
  const proc = spawn(path.join(INSTALL, 'yanban-desktop.exe'), [], { detached: true, windowsHide: true, stdio: 'ignore', env });
  proc.unref();
  const page = await connectPort(PORT, 90000);
  activePage = page;
  const start = Date.now();
  while (Date.now() - start < 90000) {
    try {
      const ready = await page.evaluate('!!(window.__TAURI__ && window.__TAURI__.core && document.getElementById("brandVersion"))');
      if (ready) break;
    } catch (e) { /* app still loading */ }
    await sleep(300);
  }
  const version = await page.evaluate('window.__TAURI__.core.invoke("app_state").then(s => s.version).catch(() => document.title)');
  check('旧版应用启动为 1.3.7', String(version).includes('1.3.7'), version);
  return { data, proc, page };
}
async function openUpdatesPage(page) {
  await page.evaluate(`(() => {
    try { if (typeof window.closeSettings === 'function') window.closeSettings(); } catch (e) {}
    ['loginOverlay','settingsOverlay','setupOverlay','changelogOverlay','confirmOverlay'].forEach((id) => {
      const n = document.getElementById(id); if (n) n.classList.remove('open');
    });
    return true;
  })()`);
  await sleep(350);
}
async function hoverUpdate(page) {
  const pos = await page.evaluate(`(() => { const r = document.getElementById('updateBtn')?.getBoundingClientRect(); return r && r.width > 0 ? { x: r.left + r.width / 2, y: r.top + r.height / 2 } : null; })()`);
  if (pos) {
    await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: pos.x, y: pos.y });
    await sleep(350);
  }
}
async function uiSnapshot(page) {
  return page.evaluate(`(() => {
    const btn = document.getElementById('updateBtn');
    const pctEl = document.getElementById('updatePct');
    return {
      title: document.title,
      brand: document.getElementById('brandVersion')?.textContent || '',
      pct: pctEl && !pctEl.hidden ? (pctEl.textContent || '') : '',
      tip: document.getElementById('updateTip')?.textContent || '',
      updateBtnAriaHidden: btn?.getAttribute('aria-hidden'),
      updateBtnClass: btn?.className || '',
      buttonVisible: !!btn && btn.classList.contains('show')
    };
  })()`);
}
function hasExe(dir) { return fs.existsSync(path.join(dir, 'setup.exe')); }
function hasPart(dir) { return fs.existsSync(path.join(dir, 'setup.part')); }
function shaOf(file) { return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex'); }

async function scenarioBadHash() {
  const data = prepareData('badhash', false);
  const updateRoot = path.join(data, 'updates-v2');
  serverState.badHash = true; serverState.abortAfter = 0; serverState.throttleMs = 0; serverState.requests = [];
  const app = await launchOld(data);
  await openUpdatesPage(app.page);
  const found = await app.page.ipc('check_update');
  check('哈希错误场景：发现 1.3.11', found.available_version === '1.3.11' && found.phase === 'available', { phase: found.phase, available: found.available_version });
  const result = await app.page.ipcRaw('download_update');
  const status = await app.page.ipc('update_status');
  check('哈希不对：下载被拒且明示校验失败', result.ok === false && /校验失败|SHA-256/.test(String(result.error) + String(status.error)) && status.phase === 'failed' && status.error_kind === 'checksum_mismatch', { error: result.error, status: { phase: status.phase, error: status.error, error_kind: status.error_kind } });
  check('哈希不对：绝不产生 setup.exe 或启动 helper', !hasExe(updateRoot) && !fs.existsSync(path.join(updateRoot, 'helper.log')) && !hasPart(updateRoot), { exe: hasExe(updateRoot), part: hasPart(updateRoot), helper: fs.existsSync(path.join(updateRoot, 'helper.log')) });
  await sleep(900);
  const ui = await uiSnapshot(app.page);
  check('哈希不对：界面显示校验失败且保留重试入口', /校验失败/.test(ui.tip) && ui.buttonVisible === true, ui);
  await hoverUpdate(app.page);
  await app.page.screenshot(path.join(OUT, 'update-01-badhash-error.png'));
  fs.writeFileSync(path.join(OUT, 'update-badhash-status.json'), JSON.stringify({ status, ui }, null, 2), 'utf8');
  saveLogs('badhash', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioInterrupted() {
  const data = prepareData('interrupt', false);
  const updateRoot = path.join(data, 'updates-v2');
  serverState.badHash = false; serverState.abortAfter = 4 * 1024 * 1024; serverState.throttleMs = 5; serverState.requests = [];
  const app = await launchOld(data);
  await openUpdatesPage(app.page);
  const found = await app.page.ipc('check_update');
  check('断连场景：发现 1.3.11', found.available_version === '1.3.11', found.available_version);
  const first = await app.page.ipcRaw('download_update');
  const failed = await app.page.ipc('update_status');
  check('下载中断：不启动且提示可重试', first.ok === false && failed.phase === 'failed' && String(failed.error || '').includes('重试') && !/操作成功完成|os error 0/.test(String(failed.error || '')), { error: first.error, phase: failed.phase, statusError: failed.error });
  check('下载中断：没有改名/启动安装包', !hasExe(updateRoot) && !fs.existsSync(path.join(updateRoot, 'helper.log')), { exe: hasExe(updateRoot), helper: fs.existsSync(path.join(updateRoot, 'helper.log')) });
  await sleep(900);
  const uiFailed = await uiSnapshot(app.page);
  check('下载中断：界面显示人话错误与重试按钮', /重试/.test(uiFailed.tip) && uiFailed.buttonVisible === true, uiFailed);
  await hoverUpdate(app.page);
  await app.page.screenshot(path.join(OUT, 'update-02-interrupted-failed.png'));

  serverState.abortAfter = 0; serverState.throttleMs = 15;
  const retry = await app.page.ipcRaw('download_update');
  const pending = await app.page.ipc('update_status');
  check('中断后重试能完成下载并校验', retry.ok === true && pending.phase === 'pending_restart' && pending.downloaded === SETUP_SIZE && pending.error === null, { phase: pending.phase, downloaded: pending.downloaded, total: pending.total, error: pending.error });
  check('重试完成：setup.part 原子改名为校验通过的 setup.exe', hasExe(updateRoot) && !hasPart(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA, { exe: hasExe(updateRoot), part: hasPart(updateRoot) });
  await sleep(900);
  const uiPending = await uiSnapshot(app.page);
  check('重试完成：界面清除失败并显示待重启', !/更新失败|校验失败/.test(uiPending.tip) && uiPending.buttonVisible === true && /\bready\b/.test(uiPending.updateBtnClass), uiPending);
  await hoverUpdate(app.page);
  await app.page.screenshot(path.join(OUT, 'update-03-interrupted-retry-pending.png'));
  fs.writeFileSync(path.join(OUT, 'update-interrupt-status.json'), JSON.stringify({ failed, uiFailed, pending, uiPending }, null, 2), 'utf8');
  saveLogs('interrupt', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioLeftoverPart() {
  const data = prepareData('leftover', true);
  const updateRoot = path.join(data, 'updates-v2');
  check('预置残留 .part 存在', hasPart(updateRoot));
  serverState.badHash = false; serverState.abortAfter = 0; serverState.throttleMs = 10; serverState.requests = [];
  const app = await launchOld(data);
  await openUpdatesPage(app.page);
  await app.page.ipc('check_update');
  const result = await app.page.ipcRaw('download_update');
  const status = await app.page.ipc('update_status');
  check('残留 .part：重新下载完成且不打开旧残包', result.ok === true && status.phase === 'pending_restart' && hasExe(updateRoot) && !hasPart(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA, { ok: result.ok, phase: status.phase, exe: hasExe(updateRoot), part: hasPart(updateRoot) });
  check('残留 .part：未启动 helper/安装程序', !fs.existsSync(path.join(updateRoot, 'helper.log')));
  await sleep(800);
  const ui = await uiSnapshot(app.page);
  await app.page.screenshot(path.join(OUT, 'update-04-leftover-part-redownloaded.png'));
  fs.writeFileSync(path.join(OUT, 'update-leftover-status.json'), JSON.stringify({ status, ui }, null, 2), 'utf8');
  saveLogs('leftover', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioFullUpgrade() {
  const data = prepareData('success', false);
  const updateRoot = path.join(data, 'updates-v2');
  serverState.badHash = false; serverState.abortAfter = 0; serverState.throttleMs = 15; serverState.requests = [];
  const app = await launchOld(data);
  await openUpdatesPage(app.page);
  const found = await app.page.ipc('check_update');
  check('完整升级：旧版发现 1.3.11', found.available_version === '1.3.11' && found.phase === 'available', { phase: found.phase, available: found.available_version });
  await app.page.screenshot(path.join(OUT, 'update-05-available.png'));

  await app.page.evaluateNoAwait('window.__dl = window.__TAURI__.core.invoke("download_update").then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) })); "started"');
  const samples = [];
  let progressShot = false;
  let exeDuringDownload = false;
  let helperDuringDownload = false;
  const start = Date.now();
  while (Date.now() - start < 180000) {
    const status = await app.page.ipc('update_status');
    const ui = await uiSnapshot(app.page);
    const sample = { at: Date.now(), phase: status.phase, downloaded: status.downloaded, total: status.total, pct: ui.pct, tip: ui.tip, statusText: ui.status };
    samples.push(sample);
    if (status.phase === 'downloading' || status.phase === 'verifying') {
      if (hasExe(updateRoot)) exeDuringDownload = true;
      if (fs.existsSync(path.join(updateRoot, 'helper.log'))) helperDuringDownload = true;
    }
    if (status.phase === 'downloading' && status.downloaded > 0 && status.downloaded < status.total) {
      if (!progressShot && samples.length >= 4 && /%/.test(ui.pct) && /MB\/s|KB\/s|B\/s/.test(ui.pct)) {
        await hoverUpdate(app.page);
        await app.page.screenshot(path.join(OUT, 'update-06-downloading-progress.png'));
        progressShot = true;
      }
    }
    if (status.phase === 'pending_restart' || status.phase === 'failed') break;
    await sleep(250);
  }
  const dlResult = await app.page.evaluate('window.__dl');
  const copiedBytes = samples.filter((s) => s.phase === 'downloading' && s.downloaded > 0 && s.downloaded < SETUP_SIZE).map((s) => s.downloaded);
  check('完整升级：下载过程有真实进度递增', copiedBytes.length >= 2 && Math.max(...copiedBytes) > Math.min(...copiedBytes), { samples: copiedBytes.length, min: Math.min(...copiedBytes), max: Math.max(...copiedBytes), total: SETUP_SIZE, allDownloading: samples.filter((s) => s.phase === 'downloading').map((s) => s.downloaded) });
  check('完整升级：界面显示下载百分比与速度', progressShot === true && samples.some((s) => /%/.test(s.pct) && /MB\/s|KB\/s|B\/s/.test(s.pct)), samples.filter((s) => s.phase === 'downloading').slice(0, 8).map((s) => ({ pct: s.pct, tip: s.tip })));
  check('完整升级：下载期间没有 setup.exe/helper（不会把 .part 交给系统）', !exeDuringDownload && !helperDuringDownload, { exeDuringDownload, helperDuringDownload });
  check('完整升级：下载请求完整送达 1.3.11 安装包', serverState.requests.filter((r) => r.path === '/yanban-1.3.11-setup.exe').length === 1, serverState.requests);
  const pending = await app.page.ipc('update_status');
  check('完整升级：完成后校验通过、.part 改名为 setup.exe', dlResult.ok === true && pending.phase === 'pending_restart' && hasExe(updateRoot) && !hasPart(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA && pending.error === null, { result: dlResult.ok, phase: pending.phase, error: pending.error, exe: hasExe(updateRoot), part: hasPart(updateRoot) });
  await sleep(600);
  const uiPending = await uiSnapshot(app.page);
  const phaseAfterPending = await app.page.evaluate('window.__task15?.status()?.phase || ""');
  await hoverUpdate(app.page);
  await app.page.screenshot(path.join(OUT, 'update-07-pending-restart.png'));
  check('完整升级：待重启界面显示就绪且无失败提示', !/更新失败|校验失败/.test(uiPending.tip) && /\bready\b/.test(uiPending.updateBtnClass) && phaseAfterPending === 'pending_restart', { uiPending, phaseAfterPending });

  const clickedInstall = await app.page.evaluate('(() => { const b = document.getElementById("updateBtn"); if (!b) return false; b.click(); return true; })()');
  check('完整升级：点击侧栏更新按钮触发安装并重启', clickedInstall === true, clickedInstall);
  const deadline = Date.now() + 240000;
  let newPage = null;
  while (Date.now() < deadline) {
    await sleep(800);
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      if (!pages.find((item) => item.type === 'page')) continue;
      const probe = await connectPort(PORT, 5000);
      const version = await probe.evaluate('window.__TAURI__?.core ? window.__TAURI__.core.invoke("app_state").then(s => s.version).catch(() => "") : ""');
      if (String(version).includes('1.3.11')) { newPage = probe; break; }
      probe.close();
    } catch (error) { /* app restarting */ }
  }
  if (!newPage) throw new Error('new 1.3.11 app did not start after install_update');
  activePage = newPage;
  check('完整升级：helper 拉起新版且版本变为 1.3.11', true, await newPage.ipc('app_state'));
  await sleep(1800);
  const newStatus = await newPage.ipc('update_status');
  await openUpdatesPage(newPage);
  await sleep(700);
  const newUi = await uiSnapshot(newPage);
  check('完整升级：新版状态清除更新提示与失败信息', ['complete', 'latest'].includes(newStatus.phase) && newStatus.error === null && newStatus.error_kind === null && newStatus.available_version === null && !/更新失败|校验失败|新版本/.test(newUi.tip) && newUi.updateBtnAriaHidden === 'true' && newUi.buttonVisible === false && String(newUi.brand).includes('1.3.11'), { status: { phase: newStatus.phase, error: newStatus.error, error_kind: newStatus.error_kind, available: newStatus.available_version }, ui: newUi });
  await newPage.screenshot(path.join(OUT, 'update-08-upgraded-139.png'));
  const helperLogPath = path.join(updateRoot, 'helper.log');
  const helperLog = fs.existsSync(helperLogPath) ? fs.readFileSync(helperLogPath, 'utf8') : '';
  check('完整升级：helper 日志显示启动 setup.exe 并完成安装', /helper start setup=.*setup\.exe/.test(helperLog) && /setup completed; launching new version/.test(helperLog), helperLog);
  const installedVersion = execSync(`powershell -NoProfile -Command "(Get-Item '${path.join(INSTALL, 'yanban-desktop.exe')}').VersionInfo.FileVersion"`, { encoding: 'utf8' }).trim();
  check('完整升级：安装目录二进制版本为 1.3.11', installedVersion === '1.3.11', installedVersion);
  fs.writeFileSync(path.join(OUT, 'update-success-status.json'), JSON.stringify({ samples, pending, uiPending, newStatus, newUi, helperLog, requests: serverState.requests }, null, 2), 'utf8');
  saveLogs('success', data);
  newPage.close(); killApps(); await sleep(700);
}

(async () => {
  fs.mkdirSync(OUT, { recursive: true });
  killApps();
  fs.rmSync(INSTALL, { recursive: true, force: true });
  fs.mkdirSync(INSTALL, { recursive: true });
  fs.copyFileSync(OLD_EXE, path.join(INSTALL, 'yanban-desktop.exe'));
  fs.writeFileSync(path.join(INSTALL, 'install.json'), '{"scope":"User","desktop":false,"start":false,"portable":false}', 'utf8');
  fs.mkdirSync(path.join(INSTALL, 'voice-engine'), { recursive: true });
  fs.writeFileSync(path.join(OUT, 'update-setup-info.json'), JSON.stringify({ setup: SETUP_PATH, size: SETUP_SIZE, sha256: SETUP_SHA, old_baseline: OLD_EXE }, null, 2), 'utf8');
  await startServer();
  try {
    await scenarioBadHash();
    await scenarioInterrupted();
    await scenarioLeftoverPart();
    await scenarioFullUpgrade();
  } catch (error) {
    record('更新验收流程异常', false, String(error && error.stack ? error.stack : error));
    finish(false, String(error && error.stack ? error.stack : error));
    return;
  }
  const failed = checks.filter((c) => !c.ok);
  finish(failed.length === 0, failed.length ? failed.map((c) => c.name).join('; ') : null);
})();
