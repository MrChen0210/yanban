/*
 * Task 145 incremental-update verification against a local HTTP source:
 * bad hash / interrupted+Range resume / leftover .part / 1.3.13->1.3.14
 * transition (update setup, model preserved) / constructed patch /
 * tampered patch fallback / model-missing full package.
 * Evidence goes to verify146/.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const OUT = path.join(ROOT, 'verify146');
const BASE = 'D:\\Temp\\yanban146-update';
const INSTALL = path.join(BASE, 'install');
const OLD_EXE = path.join(ROOT, 'release-out', 'v1.3.14', 'yanban-desktop-1.3.13.exe');
const SETUP_DIR = path.join(ROOT, 'release-out', 'v1.3.14');
const SETUP_PATH = path.join(SETUP_DIR, 'yanban-1.3.14-setup.exe');
const FULL_PATH = path.join(SETUP_DIR, 'Yanban-1.3.14-full.exe');
const FULL_SIZE = fs.statSync(FULL_PATH).size;
const FULL_SHA = crypto.createHash('sha256').update(fs.readFileSync(FULL_PATH)).digest('hex');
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

const serverState = { badHash: false, abortAfter: 0, throttleMs: 5, requests: [], version: '1.3.14', tamperPatch: false, served: {} };
const ASSETS = {};
function registerAsset(name, file) {
  ASSETS[name] = { file, size: fs.statSync(file).size, sha: shaOf(file) };
  return ASSETS[name];
}
function assetJson(name) {
  const a = ASSETS[name];
  return { name, url: `http://127.0.0.1:${SERVER_PORT}/${name}`, size: a.size, sha256: a.sha };
}
function manifestJson() {
  const v = serverState.version;
  const setupName = `yanban-${v}-setup.exe`;
  const sha = serverState.badHash ? '0'.repeat(64) : ASSETS[setupName].sha;
  return JSON.stringify({
    schema_version: 1, version: v, published_at: '2026-12-25',
    release_notes: { new: ['本地增量更新验收'], improved: [], fixed: [] },
    full_changelog_url: '',
    windows: { name: setupName, url: `http://127.0.0.1:${SERVER_PORT}/${setupName}`, size: ASSETS[setupName].size, sha256: sha },
    sha256sums_url: `http://127.0.0.1:${SERVER_PORT}/SHA256SUMS.txt`
  });
}
function manifestV2Json() {
  const v = serverState.version;
  const body = {
    schema_version: 2, version: v, published_at: '2026-12-25',
    release_notes: { new: ['本地增量更新验收'], improved: [], fixed: [] },
    full_changelog_url: '',
    windows: assetJson(`yanban-${v}-setup.exe`),
    sha256sums_url: `http://127.0.0.1:${SERVER_PORT}/SHA256SUMS.txt`
  };
  const fullName = `Yanban-${v}-full.exe`;
  if (ASSETS[fullName]) body.full = assetJson(fullName);
  if (serverState.patch) body.patch = serverState.patch;
  return JSON.stringify(body);
}
function sumsText() {
  const lines = [];
  for (const [name, a] of Object.entries(ASSETS)) {
    if (!name.includes(serverState.version)) continue;
    const sha = serverState.badHash && name.endsWith('-setup.exe') ? '0'.repeat(64) : a.sha;
    lines.push(`${sha} *${name}`);
  }
  return lines.join('\n') + '\n';
}
function startServer() {
  return new Promise((resolve) => {
    server = http.createServer(async (req, res) => {
      const urlPath = (req.url || '').split('?')[0];
      serverState.requests.push({ at: Date.now(), method: req.method, path: urlPath, range: req.headers.range || '' });
      if (urlPath === '/update-stable.json' || urlPath === '/update-stable-v2.json') {
        const body = Buffer.from(urlPath.endsWith('v2.json') ? manifestV2Json() : manifestJson(), 'utf8');
        res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': body.length });
        res.end(body);
        return;
      }
      if (urlPath === '/SHA256SUMS.txt') {
        const body = Buffer.from(sumsText(), 'utf8');
        res.writeHead(200, { 'Content-Type': 'text/plain', 'Content-Length': body.length });
        res.end(body);
        return;
      }
      const name = decodeURIComponent(urlPath.slice(1));
      const asset = ASSETS[name];
      if (!asset) { res.writeHead(404); res.end('not found'); return; }
      let start = 0;
      const range = /^bytes=(\d+)-$/.exec(req.headers.range || '');
      if (range) start = Number(range[1]);
      if (start >= asset.size) { res.writeHead(416); res.end(); return; }
      const headers = { 'Content-Type': 'application/octet-stream', 'Content-Length': asset.size - start, 'Connection': 'close' };
      if (start > 0) headers['Content-Range'] = `bytes ${start}-${asset.size - 1}/${asset.size}`;
      res.writeHead(start > 0 ? 206 : 200, headers);
      const fd = fs.openSync(asset.file, 'r');
      const buf = Buffer.alloc(256 * 1024);
      let sent = start;
      serverState.served[name] = serverState.served[name] || 0;
      try {
        while (sent < asset.size) {
          if (res.destroyed || req.destroyed) break;
          let want = Math.min(buf.length, asset.size - sent);
          if (serverState.abortAfter > 0 && start === 0) {
            const remain = serverState.abortAfter - sent;
            if (remain <= 0) { res.destroy(); req.socket.destroy(); break; }
            want = Math.min(want, remain);
          }
          const read = fs.readSync(fd, buf, 0, want, sent);
          if (read <= 0) break;
          let chunk = buf.subarray(0, read);
          if (serverState.tamperPatch && name.endsWith('.patch') && sent === 0) {
            chunk = Buffer.from(chunk); chunk[10] ^= 0xff;
          }
          const ok = res.write(chunk);
          sent += read;
          serverState.served[name] += read;
          if (!ok) await new Promise((done) => res.once('drain', done));
          if (serverState.throttleMs > 0) await sleep(serverState.throttleMs);
        }
        if (sent >= asset.size) res.end();
      } catch (error) { /* client gone */ } finally {
        try { fs.closeSync(fd); } catch (e) { /* ignore */ }
        try { if (!res.writableEnded) res.destroy(); } catch (e) { /* ignore */ }
      }
    });
    server.listen(SERVER_PORT, '127.0.0.1', () => resolve());
  });
}
function saveLogs(tag, dataDir) {
  const updateRoot = path.join(dataDir, 'updates-v2');
  for (const [name, dest] of [['update.log', `update-${tag}.log`], ['helper.log', `update-helper-${tag}.log`], ['state-v2.json', `update-state-${tag}.json`]]) {
    const src = path.join(updateRoot, name);
    if (fs.existsSync(src)) { try { fs.copyFileSync(src, path.join(OUT, dest)); } catch (e) { /* ignore */ } }
  }
  fs.writeFileSync(path.join(OUT, `update-server-${tag}.log`), serverState.requests.map((r) => JSON.stringify(r)).join('\n') + '\n', 'utf8');
}
function prepareData(tag, preseedPart) {
  const data = path.join(BASE, 'data-' + tag);
  fs.rmSync(data, { recursive: true, force: true });
  fs.mkdirSync(path.join(data, 'updates-v2'), { recursive: true });
  fs.writeFileSync(path.join(data, 'update-channel.json'), JSON.stringify({
    endpoint: `http://127.0.0.1:${SERVER_PORT}/update-stable.json`, environment: 'local-test'
  }), 'utf8');
  if (preseedPart) fs.writeFileSync(path.join(data, 'updates-v2', 'setup.part'), Buffer.alloc(4096, 0x5a));
  return data;
}
async function launchApp(data, expectVersion) {
  killApps();
  await sleep(600);
  const env = { ...process.env, YANBAN_DATA_DIR: data, YANBAN_UPDATE_ROOT: path.join(data, 'updates-v2'),
    YANBAN_WEBVIEW_DEBUG_PORT: String(PORT), YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' };
  const proc = spawn(path.join(INSTALL, 'yanban-desktop.exe'), [], { detached: true, windowsHide: true, stdio: 'ignore', env });
  proc.unref();
  const page = await connectPort(PORT, 90000);
  activePage = page;
  const start = Date.now();
  while (Date.now() - start < 90000) {
    try {
      if (await page.evaluate('!!(window.__TAURI__ && window.__TAURI__.core && document.getElementById("brandVersion"))')) break;
    } catch (e) { /* loading */ }
    await sleep(300);
  }
  const version = await page.evaluate('window.__TAURI__.core.invoke("app_state").then(s => s.version).catch(() => document.title)');
  check(`应用启动为 ${expectVersion}`, String(version).includes(expectVersion), version);
  return { data, proc, page };
}
async function uiSnapshot(page) {
  return page.evaluate(`(() => {
    const btn = document.getElementById('updateBtn');
    const pctEl = document.getElementById('updatePct');
    return {
      brand: document.getElementById('brandVersion')?.textContent || '',
      pct: pctEl ? (pctEl.textContent || '') : '',
      pctDisplay: pctEl ? getComputedStyle(pctEl).display : '',
      tip: document.getElementById('updateTip')?.textContent || '',
      updateBtnClass: btn?.className || '',
      buttonVisible: !!btn && btn.classList.contains('show')
    };
  })()`);
}
async function hoverUpdate(page) {
  const pos = await page.evaluate(`(() => { const r = document.getElementById('updateBtn')?.getBoundingClientRect(); return r && r.width > 0 ? { x: r.left + r.width / 2, y: r.top + r.height / 2 } : null; })()`);
  if (pos) { await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: pos.x, y: pos.y }); await sleep(400); }
}
function hasExe(dir) { return fs.existsSync(path.join(dir, 'setup.exe')); }
function hasPart(dir) { return fs.existsSync(path.join(dir, 'setup.part')); }
function shaOf(file) { return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex'); }
function resetServer(version) {
  serverState.badHash = false; serverState.abortAfter = 0; serverState.throttleMs = 5;
  serverState.requests = []; serverState.served = {}; serverState.version = version;
  serverState.tamperPatch = false; serverState.patch = null;
}


async function whatsNewShown(page) {
  return page.evaluate('(() => { const cl = document.getElementById("changelogOverlay") || document.querySelector(".cl-overlay"); const modal = document.querySelector(".cl-modal"); return { show: !!(cl && cl.classList.contains("show")), title: document.getElementById("clTitle")?.textContent || "", noRemind: !!document.getElementById("clNoRemind") }; })()');
}
async function closeWhatsNew(page) {
  await page.evaluate('document.getElementById("clOk")?.click()');
  await sleep(600);
}

async function scenarioBadHash() {
  const data = prepareData('badhash', false);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.14'); serverState.badHash = true; serverState.throttleMs = 0;
  const app = await launchApp(data, '1.3.13');
  const found = await app.page.ipc('check_update');
  check('哈希错误：发现 1.3.14 且总大小为更新版', found.available_version === '1.3.14' && found.total === SETUP_SIZE, { total: found.total, setup: SETUP_SIZE });
  const result = await app.page.ipcRaw('download_update');
  const status = await app.page.ipc('update_status');
  check('哈希不对：被拒且校验失败', result.ok === false && /校验失败|SHA-256|不一致/.test(String(result.error) + String(status.error)) && status.phase === 'failed', { error: result.error, phase: status.phase });
  check('哈希不对：无 setup.exe/helper/part', !hasExe(updateRoot) && !hasPart(updateRoot) && !fs.existsSync(path.join(updateRoot, 'helper.log')));
  saveLogs('badhash', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioInterruptedResume() {
  const data = prepareData('interrupt', false);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.15'); serverState.abortAfter = 4 * 1024 * 1024;
  const app = await launchApp(data, '1.3.14');
  await app.page.ipc('check_update');
  const first = await app.page.ipcRaw('download_update');
  const failed = await app.page.ipc('update_status');
  const partSize = hasPart(updateRoot) ? fs.statSync(path.join(updateRoot, 'setup.part')).size : 0;
  check('下载中断：失败可重试且 .part 保留断点', first.ok === false && failed.phase === 'failed' && partSize > 0 && partSize < SETUP_SIZE && !hasExe(updateRoot), { partSize, error: first.error });
  serverState.abortAfter = 0; serverState.requests = []; serverState.served = {};
  const retry = await app.page.ipcRaw('download_update');
  const pending = await app.page.ipc('update_status');
  const rangeReq = serverState.requests.find((r) => r.range && r.path.endsWith('-setup.exe'));
  check('断点续传：重试带 Range 且只补剩余字节', retry.ok === true && pending.phase === 'pending_restart' && Boolean(rangeReq) && (serverState.served['yanban-1.3.15-setup.exe'] || 0) < SETUP_SIZE, { range: rangeReq && rangeReq.range, served: serverState.served });
  check('续传完成：改名 setup.exe 且哈希对', hasExe(updateRoot) && !hasPart(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA);
  await sleep(700);
  const ui = await uiSnapshot(app.page);
  check('待重启：百分比真隐藏无 99% 残留', ui.pctDisplay === 'none' && !/99%|MB\/s/.test(ui.pct), ui);
  await hoverUpdate(app.page);
  await app.page.screenshot(path.join(OUT, 'update-03-pending-no-residue-146.png'));
  saveLogs('interrupt', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioLeftoverPart() {
  const data = prepareData('leftover', true);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.14');
  const app = await launchApp(data, '1.3.13');
  await app.page.ipc('check_update');
  const result = await app.page.ipcRaw('download_update');
  check('残留 .part（无元数据）：丢弃重下完成', result.ok === true && hasExe(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA);
  saveLogs('leftover', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioTransitionUpgrade(modelShaBefore) {
  const data = prepareData('success', false);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.14'); serverState.throttleMs = 8;
  const app = await launchApp(data, '1.3.13');
  const found = await app.page.ipc('check_update');
  check('过渡跳：1.3.13 发现 1.3.14，下载量为更新版大小', found.available_version === '1.3.14' && found.total === SETUP_SIZE && SETUP_SIZE < 40 * 1024 * 1024, { total: found.total });
  await app.page.evaluateNoAwait('window.__dl = window.__TAURI__.core.invoke("download_update").then(v => ({ ok: true, value: v })).catch(e => ({ ok: false, error: String(e) })); "started"');
  let progressShot = false; const samples = [];
  const start = Date.now();
  while (Date.now() - start < 180000) {
    const status = await app.page.ipc('update_status');
    const ui = await uiSnapshot(app.page);
    samples.push({ phase: status.phase, downloaded: status.downloaded, pct: ui.pct, tip: ui.tip });
    if (!progressShot && status.phase === 'downloading' && status.downloaded > 0 && status.downloaded < status.total) {
      await hoverUpdate(app.page);
      const ui2 = await uiSnapshot(app.page);
      samples.push({ phase: 'hover', pct: ui2.pct, tip: ui2.tip });
      await app.page.screenshot(path.join(OUT, 'update-06-downloading-hover-blackbox-146.png'));
      progressShot = true;
    }
    if (status.phase === 'pending_restart' || status.phase === 'failed') break;
    await sleep(250);
  }
  const dl = await app.page.evaluate('window.__dl');
  check('过渡跳：下载完成校验通过', dl.ok === true && hasExe(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === SETUP_SHA, dl);
  check('下载显示：常驻只有百分比（旧客户端）、黑框有进度', samples.some((s) => /^\d+%$/.test(s.pct || '')) && samples.some((s) => /正在下载/.test(s.tip || '')), samples.slice(0, 10));
  check('过渡跳：实际下载字节=更新版大小（非全量）', (serverState.served['yanban-1.3.14-setup.exe'] || 0) === SETUP_SIZE, serverState.served);
  const clicked = await app.page.evaluate('(() => { const b = document.getElementById("updateBtn"); if (!b) return false; b.click(); return true; })()');
  check('过渡跳：点击更新触发安装重启', clicked === true);
  const deadline = Date.now() + 240000;
  let newPage = null;
  while (Date.now() < deadline) {
    await sleep(800);
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      if (!pages.find((item) => item.type === 'page')) continue;
      const probe = await connectPort(PORT, 5000);
      const version = await probe.evaluate('window.__TAURI__?.core ? window.__TAURI__.core.invoke("app_state").then(s => s.version).catch(() => "") : ""');
      if (String(version).includes('1.3.14')) { newPage = probe; break; }
      probe.close();
    } catch (error) { /* restarting */ }
  }
  if (!newPage) throw new Error('new 1.3.14 app did not start');
  activePage = newPage;
  check('过渡跳：新版 1.3.14 启动', true);
  const modelPath = path.join(INSTALL, 'models', 'bge-small-zh-v1.5', 'model.onnx');
  check('过渡跳：已有模型保留且哈希不变', fs.existsSync(modelPath) && shaOf(modelPath) === modelShaBefore);
  await sleep(1200);
  const wn1 = await whatsNewShown(newPage);
  check('更新日志：升级后首次打开弹一次且无不再提示勾选', wn1.show && wn1.title.includes('1.3.14') && !wn1.noRemind, wn1);
  await newPage.screenshot(path.join(OUT, 'update-08-upgraded-1314.png'));
  await closeWhatsNew(newPage);
  saveLogs('success', data);
  newPage.close(); killApps(); await sleep(700);
  const again = await launchApp(data, '1.3.14');
  await sleep(1200);
  const wn2 = await whatsNewShown(again.page);
  check('更新日志：关闭后重启不再弹', !wn2.show, wn2);
  const manual = await again.page.ipc('whatsnew_latest');
  check('更新日志：主动查看入口仍可取到', !!manual && manual.version === '1.3.14', manual && manual.version);
  again.page.close(); killApps(); await sleep(700);
}

function makePatchFixture() {
  // 构造下一版主程序：1.3.14 exe 尾部附加标记（仍可运行），补丁由 yanban-patch 生成。
  const baseExe = path.join(INSTALL, 'yanban-desktop.exe');
  const targetExe = path.join(BASE, 'target-1.3.15.exe');
  const target = Buffer.concat([fs.readFileSync(baseExe), Buffer.from('\nYANBAN-1.3.15-CONSTRUCTED\n')]);
  fs.writeFileSync(targetExe, target);
  const patchPath = path.join(BASE, 'yanban-1.3.15-from-1.3.14.patch');
  const out = execSync(`"${path.join(ROOT, 'target', 'release', 'yanban-patch.exe')}" "${baseExe}" "${targetExe}" "${patchPath}" ${16 * 1024 * 1024}`, { encoding: 'utf8' });
  const info = JSON.parse(out.trim().split('\n').pop());
  registerAsset('yanban-1.3.15-from-1.3.14.patch', patchPath);
  // 1.3.15 的更新版/完整版用 1.3.14 的包冒充资产（只验下载选择，不真装）。
  fs.copyFileSync(SETUP_PATH, path.join(BASE, 'yanban-1.3.15-setup.exe'));
  registerAsset('yanban-1.3.15-setup.exe', path.join(BASE, 'yanban-1.3.15-setup.exe'));
  fs.copyFileSync(FULL_PATH, path.join(BASE, 'Yanban-1.3.15-full.exe'));
  registerAsset('Yanban-1.3.15-full.exe', path.join(BASE, 'Yanban-1.3.15-full.exe'));
  return { targetExe, targetSha: shaOf(targetExe), info };
}

async function scenarioPatch(fixture) {
  const data = prepareData('patch', false);
  resetServer('1.3.15');
  serverState.patch = {
    name: 'yanban-1.3.15-from-1.3.14.patch',
    url: `http://127.0.0.1:${SERVER_PORT}/yanban-1.3.15-from-1.3.14.patch`,
    size: ASSETS['yanban-1.3.15-from-1.3.14.patch'].size,
    sha256: ASSETS['yanban-1.3.15-from-1.3.14.patch'].sha,
    base_version: '1.3.14', base_sha256: fixture.info.base_sha256,
    target_sha256: fixture.info.target_sha256, target_size: fixture.info.target_size
  };
  const app = await launchApp(data, '1.3.14');
  const found = await app.page.ipc('check_update');
  check('补丁：检查时总大小=补丁大小', found.total === serverState.patch.size && found.total < SETUP_SIZE, { total: found.total, patch: serverState.patch.size });
  const dl = await app.page.ipcRaw('download_update');
  const status = await app.page.ipc('update_status');
  check('补丁：下载还原验哈希完成待重启', dl.ok === true && status.phase === 'pending_restart', { dl, status: status.phase });
  check('补丁：实际下载字节=补丁大小', (serverState.served['yanban-1.3.15-from-1.3.14.patch'] || 0) === serverState.patch.size, serverState.served);
  const restored = path.join(data, 'updates-v2', 'restored-desktop.exe');
  check('补丁：还原产物哈希=目标哈希', fs.existsSync(restored) && shaOf(restored) === fixture.targetSha);
  const clicked = await app.page.evaluate('(() => { const b = document.getElementById("updateBtn"); if (!b) return false; b.click(); return true; })()');
  check('补丁：点击更新触发替换重启', clicked === true);
  const deadline = Date.now() + 180000;
  let relaunched = false;
  while (Date.now() < deadline) {
    await sleep(800);
    if (shaOf(path.join(INSTALL, 'yanban-desktop.exe')) === fixture.targetSha) {
      try {
        const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
        if (pages.find((item) => item.type === 'page')) { relaunched = true; break; }
      } catch (error) { /* restarting */ }
    }
  }
  check('补丁：主程序已替换为目标且新版拉起', relaunched);
  check('补丁：旧版备份存在（启动成功后清理）', fs.existsSync(path.join(INSTALL, 'yanban-desktop.exe.bak')));
  try {
    const probe = await connectPort(PORT, 15000);
    await sleep(1000);
    const wn3 = await whatsNewShown(probe);
    const latest = await probe.evaluate('window.__TAURI__.core.invoke("whatsnew_latest").catch(() => null)');
    // 构造版主程序版本号仍是 1.3.14，弹窗按版本门控不会弹；验 pending 已记 1.3.15。
    check('更新日志：再升一版 pending 已记新版本', !!latest && latest.version === '1.3.15', { wn3, latest: latest && latest.version });
    await closeWhatsNew(probe);
    probe.close();
  } catch (e) { check('更新日志：再升一版再弹一次', false, String(e)); }
  saveLogs('patch', data);
  killApps(); await sleep(700);
  // 还原安装目录为 1.3.14 主程序供后续场景。
  fs.copyFileSync(path.join(ROOT, 'target', 'release', 'yanban-desktop.exe'), path.join(INSTALL, 'yanban-desktop.exe'));
  try { fs.rmSync(path.join(INSTALL, 'yanban-desktop.exe.bak'), { force: true }); } catch (e) { /* ignore */ }
}

async function scenarioPatchTamperFallback(fixture) {
  const data = prepareData('patch-tamper', false);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.15'); serverState.tamperPatch = true;
  serverState.patch = {
    name: 'yanban-1.3.15-from-1.3.14.patch',
    url: `http://127.0.0.1:${SERVER_PORT}/yanban-1.3.15-from-1.3.14.patch`,
    size: ASSETS['yanban-1.3.15-from-1.3.14.patch'].size,
    sha256: ASSETS['yanban-1.3.15-from-1.3.14.patch'].sha,
    base_version: '1.3.14', base_sha256: fixture.info.base_sha256,
    target_sha256: fixture.info.target_sha256, target_size: fixture.info.target_size
  };
  const app = await launchApp(data, '1.3.14');
  await app.page.ipc('check_update');
  const dl = await app.page.ipcRaw('download_update');
  const status = await app.page.ipc('update_status');
  check('补丁篡改：拒绝补丁并自动回退组件包', dl.ok === true && status.phase === 'pending_restart' && hasExe(updateRoot) && !fs.existsSync(path.join(updateRoot, 'restored-desktop.exe')), { dl: dl.ok, phase: status.phase });
  saveLogs('patch-tamper', data);
  app.page.close(); killApps(); await sleep(700);
}

async function scenarioFullWhenModelMissing(fixture) {
  const modelDir = path.join(INSTALL, 'models');
  const stash = path.join(BASE, 'models-stash');
  fs.rmSync(stash, { recursive: true, force: true });
  fs.renameSync(modelDir, stash);
  try {
    const data = prepareData('full-nomodel', false);
    const updateRoot = path.join(data, 'updates-v2');
    resetServer('1.3.15');
    serverState.patch = {
      name: 'yanban-1.3.15-from-1.3.14.patch',
      url: `http://127.0.0.1:${SERVER_PORT}/yanban-1.3.15-from-1.3.14.patch`,
      size: ASSETS['yanban-1.3.15-from-1.3.14.patch'].size,
      sha256: ASSETS['yanban-1.3.15-from-1.3.14.patch'].sha,
      base_version: '1.3.14', base_sha256: fixture.info.base_sha256,
      target_sha256: fixture.info.target_sha256, target_size: fixture.info.target_size
    };
    const app = await launchApp(data, '1.3.14');
    const found = await app.page.ipc('check_update');
    check('模型缺失：总大小=完整版（不走补丁）', found.total === FULL_SIZE, { total: found.total, full: FULL_SIZE });
    const dl = await app.page.ipcRaw('download_update');
    check('模型缺失：下载完整版完成校验', dl.ok === true && hasExe(updateRoot) && shaOf(path.join(updateRoot, 'setup.exe')) === FULL_SHA, dl);
    saveLogs('full-nomodel', data);
    app.page.close(); killApps(); await sleep(700);
  } finally {
    fs.rmSync(modelDir, { recursive: true, force: true });
    fs.renameSync(stash, modelDir);
  }
}


async function scenarioWatcherOccupied() {
  // 守望占用（1.3.14 根因回归）：旧 install-helper.exe 正被进程握住时，
  // 点更新不得报 os error 32，须换唯一名助手完成安装重启。
  const data = prepareData('watcher-occupied', false);
  const updateRoot = path.join(data, 'updates-v2');
  resetServer('1.3.15');
  const app = await launchApp(data, '1.3.14');
  await app.page.ipc('check_update');
  const dl = await app.page.ipcRaw('download_update');
  const pending = await app.page.ipc('update_status');
  check('守望占用：下载完成待重启', dl.ok === true && pending.phase === 'pending_restart', { dl: dl.ok, phase: pending.phase });
  const lockedHelper = path.join(updateRoot, 'install-helper.exe');
  fs.copyFileSync(path.join(INSTALL, 'yanban-desktop.exe'), lockedHelper);
  const holder = spawn(lockedHelper, ['--update-watcher', path.join(data, 'never-result.json'), INSTALL],
    { detached: true, windowsHide: true, stdio: 'ignore' });
  holder.unref();
  await sleep(800);
  const clicked = await app.page.evaluate('(() => { const b = document.getElementById("updateBtn"); if (!b) return false; b.click(); return true; })()');
  check('守望占用：点击更新触发安装', clicked === true);
  const deadline = Date.now() + 180000;
  let relaunched = false; let uniqueHelper = null;
  while (Date.now() < deadline) {
    await sleep(800);
    try {
      uniqueHelper = fs.readdirSync(updateRoot).find((n) => /^install-helper-\d+-\d+\.exe$/.test(n)) || uniqueHelper;
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      if (pages.find((item) => item.type === 'page')) {
        const probe = await connectPort(PORT, 5000);
        const st = await probe.evaluate('window.__TAURI__?.core ? window.__TAURI__.core.invoke("update_status").catch(() => null) : null');
        const ver = await probe.evaluate('window.__TAURI__?.core ? window.__TAURI__.core.invoke("app_state").then(s => s.version).catch(() => "") : ""');
        probe.close();
        if (String(ver).includes('1.3.14') && uniqueHelper) {
          check('守望占用：无 os error 报错', !st || !/os error|守望创建失败|助手创建失败/.test(String(st.error || '')), st && st.error);
          relaunched = true; break;
        }
      }
    } catch (error) { /* restarting */ }
  }
  check('守望占用：换唯一名助手且新版拉起', relaunched && !!uniqueHelper, { uniqueHelper });
  try { execSync('taskkill /IM install-helper.exe /T /F', { stdio: 'ignore' }); } catch (e) { /* none */ }
  saveLogs('watcher-occupied', data);
  killApps(); await sleep(700);
}

(async () => {
  fs.mkdirSync(OUT, { recursive: true });
  killApps();
  fs.rmSync(INSTALL, { recursive: true, force: true });
  fs.mkdirSync(INSTALL, { recursive: true });
  fs.copyFileSync(OLD_EXE, path.join(INSTALL, 'yanban-desktop.exe'));
  fs.writeFileSync(path.join(INSTALL, 'install.json'), '{"scope":"User","desktop":false,"start":false,"portable":false}', 'utf8');
  const modelSrc = path.join(ROOT, 'apps', 'yanban-desktop', 'models', 'bge-small-zh-v1.5');
  const modelDst = path.join(INSTALL, 'models', 'bge-small-zh-v1.5');
  fs.mkdirSync(modelDst, { recursive: true });
  fs.copyFileSync(path.join(modelSrc, 'model.onnx'), path.join(modelDst, 'model.onnx'));
  fs.copyFileSync(path.join(modelSrc, 'vocab.txt'), path.join(modelDst, 'vocab.txt'));
  const modelShaBefore = shaOf(path.join(modelDst, 'model.onnx'));
  registerAsset('yanban-1.3.14-setup.exe', SETUP_PATH);
  registerAsset('Yanban-1.3.14-full.exe', FULL_PATH);
  fs.writeFileSync(path.join(OUT, 'update-assets-info.json'), JSON.stringify({ setup_size: SETUP_SIZE, setup_sha: SETUP_SHA, full_size: FULL_SIZE, full_sha: FULL_SHA }, null, 2), 'utf8');
  await startServer();
  try {
    await scenarioBadHash();
    await scenarioLeftoverPart();
    await scenarioTransitionUpgrade(modelShaBefore);
    const fixture = makePatchFixture();
    await scenarioInterruptedResume();
    fs.writeFileSync(path.join(OUT, 'patch-fixture.json'), JSON.stringify(fixture.info, null, 2), 'utf8');
    check('补丁构造：补丁远小于组件包', fixture.info.patch_size < SETUP_SIZE / 2, fixture.info);
    await scenarioPatch(fixture);
    await scenarioPatchTamperFallback(fixture);
    await scenarioFullWhenModelMissing(fixture);
    await scenarioWatcherOccupied();
  } catch (error) {
    record('更新验收流程异常', false, String(error && error.stack ? error.stack : error));
    finish(false, String(error && error.stack ? error.stack : error));
    return;
  }
  const failed = checks.filter((c) => !c.ok);
  finish(failed.length === 0, failed.length ? failed.map((c) => c.name).join('; ') : null);
})();
