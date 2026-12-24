/*
 * Task 140B real GUI verification (custom provider Magpie-style icon fetch +
 * model checklist). Launches the 1.3.10 desktop build with an isolated data
 * dir, drives WebView2 over CDP, starts local mock HTTP servers for panel /
 * tile / website / models / probe paths, uses real network for api.deepseek.com,
 * captures screenshots + decoded icons into verify140b/ and writes
 * verify140b/verify-result.json.
 */
'use strict';
const crypto = require('crypto');
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = process.env.YANBAN_EXE || path.join(ROOT, 'target', 'release', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\yanban140b-verify-data';
const OUT = path.join(ROOT, 'verify140b');
const PORT = '9393';
const RESULT = path.join(OUT, 'verify-result.json');
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 600000);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
const evidence = {};
let proc = null;
const servers = [];

const PNG_1X1 = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl2n4sAAAAASUVORK5CYII=', 'base64');
const ICO_1X1 = Buffer.from('AAABAAEBAQEAAAAAACAAAABcAAAAAQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA==', 'base64');

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  proc = null;
}
const watchdog = setTimeout(() => { finish(false, 'watchdog timeout'); }, WATCHDOG_MS);
watchdog.unref();
process.on('exit', () => { killApps(); servers.forEach((server) => { try { server.close(); } catch (error) { /* none */ } }); });
process.on('SIGINT', () => finish(false, 'SIGINT'));
process.on('SIGTERM', () => finish(false, 'SIGTERM'));

function finish(ok, error) {
  try {
    fs.mkdirSync(OUT, { recursive: true });
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, evidence, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (error2) { /* ignore */ }
  killApps();
  servers.forEach((server) => { try { server.close(); } catch (error2) { /* none */ } });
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

function startMock(handler) {
  return new Promise((resolve) => {
    const server = http.createServer((req, res) => {
      const chunks = [];
      req.on('data', (chunk) => chunks.push(chunk));
      req.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8');
        try {
          handler(req, res, body, server);
        } catch (error) {
          res.writeHead(500, { 'Content-Type': 'text/plain' });
          res.end('mock error: ' + error);
        }
      });
    });
    server.listen(0, '127.0.0.1', () => {
      servers.push(server);
      const address = server.address();
      resolve({ base: 'http://127.0.0.1:' + address.port, port: address.port, server });
    });
  });
}
function send(res, status, contentType, body) {
  const payload = Buffer.isBuffer(body) ? body : Buffer.from(String(body), 'utf8');
  res.writeHead(status, { 'Content-Type': contentType, 'Content-Length': payload.length, Connection: 'close' });
  res.end(payload);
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
function decodeDataUrl(dataUrl) {
  const match = /^data:([^;,]+);base64,(.*)$/s.exec(String(dataUrl || ''));
  if (!match) return null;
  const mime = match[1].toLowerCase();
  const ext = mime === 'image/svg+xml' ? 'svg' : mime === 'image/png' ? 'png' : mime.includes('icon') ? 'ico' : mime === 'image/jpeg' ? 'jpg' : mime === 'image/webp' ? 'webp' : 'bin';
  const bytes = Buffer.from(match[2], 'base64');
  return { mime, ext, bytes, sha256: crypto.createHash('sha256').update(bytes).digest('hex') };
}
function saveDecoded(name, dataUrl) {
  const decoded = decodeDataUrl(dataUrl);
  if (!decoded) return null;
  const file = path.join(OUT, name + '.' + decoded.ext);
  fs.writeFileSync(file, decoded.bytes);
  const info = { file: path.basename(file), mime: decoded.mime, bytes: decoded.bytes.length, sha256: decoded.sha256 };
  evidence[name] = info;
  return { ...info, text: decoded.bytes.length <= 4096 ? decoded.bytes.toString('utf8') : undefined };
}

(async () => {
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(OUT, { recursive: true });

  let probeHits = { ok: 0, bad: 0 };
  const panelServer = await startMock((req, res) => {
    if (req.url === '/api/status') return send(res, 200, 'application/json', JSON.stringify({ success: true, message: '', data: { version: 'v1.0.0', system_name: 'Mock 面板站', logo: '/panel-logo.png' } }));
    if (req.url === '/panel-logo.png') return send(res, 200, 'image/png', PNG_1X1);
    if (req.url === '/') return send(res, 200, 'text/html; charset=utf-8', '<html><head><link rel="icon" href="/should-not-be-used.png"></head></html>');
    return send(res, 404, 'text/plain', 'not found');
  });
  const defaultPanelServer = await startMock((req, res) => {
    if (req.url === '/api/status') return send(res, 200, 'application/json', JSON.stringify({ success: true, message: '', data: { system_name: 'New API', logo: '/logo.png' } }));
    if (req.url === '/logo.png' || req.url === '/favicon.ico') return send(res, 200, 'image/png', PNG_1X1);
    if (req.url === '/') return send(res, 200, 'text/html; charset=utf-8', '<html><head><link rel="icon" href="/favicon.ico"></head></html>');
    return send(res, 404, 'text/plain', 'not found');
  });
  const websiteServer = await startMock((req, res) => {
    if (req.url === '/api/status') return send(res, 404, 'text/plain', 'not found');
    if (req.url === '/' || req.url === '/site') {
      return send(res, 200, 'text/html; charset=utf-8', '<html><head>' +
        '<link rel="icon" sizes="32x32" href="/icon32.png" type="image/png">' +
        '<link rel="icon" sizes="64x64" href="/icon64.png" type="image/png">' +
        '<link rel="icon" sizes="128x128" href="/icon128.png" type="image/png">' +
        '</head></html>');
    }
    if (req.url === '/icon32.png' || req.url === '/icon64.png' || req.url === '/icon128.png') return send(res, 200, 'image/png', PNG_1X1);
    return send(res, 404, 'text/plain', 'not found');
  });
  const apiServer = await startMock((req, res, body) => {
    if (req.url === '/api/status') return send(res, 404, 'text/plain', 'not found');
    if (req.url === '/v1/models' || req.url === '/models') {
      return send(res, 200, 'application/json', JSON.stringify({ object: 'list', data: [
        { id: 'deepseek-chat', display_name: 'DeepSeek Chat', owned_by: 'deepseek' },
        { id: 'claude-sonnet-4', display_name: 'Claude Sonnet 4', owned_by: 'anthropic' },
        { id: 'gpt-5-codex', display_name: 'GPT-5 Codex', owned_by: 'openai' },
        { id: 'mystery-model-x', display_name: 'Mystery Model X', owned_by: 'acme' },
      ] }));
    }
    if (req.url === '/v1/chat/completions' || req.url === '/chat/completions') {
      let parsed = {};
      try { parsed = JSON.parse(body || '{}'); } catch (error) { parsed = {}; }
      if (parsed.model === 'mystery-model-x') {
        probeHits.bad += 1;
        return send(res, 500, 'application/json', JSON.stringify({ error: { message: 'mock failure' } }));
      }
      probeHits.ok += 1;
      return send(res, 200, 'application/json', JSON.stringify({ id: 'chatcmpl-mock', object: 'chat.completion', choices: [{ index: 0, message: { role: 'assistant', content: 'OK' }, finish_reason: 'stop' }], usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 } }));
    }
    return send(res, 404, 'text/plain', 'not found');
  });

  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1' },
  });
  proc.unref();

  const page = await connect();
  const evaluate = page.evaluate;
  const sleepMs = sleep;
  const ipc = async (cmd, args = {}) => {
    const payload = await evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
    return payload.value;
  };
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try { last = await evaluate(expression); if (last) return last; } catch (error) { last = String(error); }
      await sleepMs(250);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const shot = async (name) => {
    const file = path.join(OUT, name);
    await page.screenshot(file);
    screenshots.push(name);
    return file;
  };
  const click = async (selector) => evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.click(); return true; })()`);
  const scrollTo = async (selector) => evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (!el) return false; el.scrollIntoView({ block: 'center', inline: 'nearest' }); return true; })()`);
  const setVal = async (selector, value) => evaluate(`(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return false;
    el.value = ${JSON.stringify(value)};
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  const checkRow = async (id) => evaluate(`(() => {
    const box = document.querySelector('[data-cp-model-check="${id}"]');
    if (!box) return false;
    if (!box.checked) box.click();
    return true;
  })()`);
  const uncheckRow = async (id) => evaluate(`(() => {
    const box = document.querySelector('[data-cp-model-check="${id}"]');
    if (!box) return false;
    if (box.checked) box.click();
    return true;
  })()`);
  const formState = async () => evaluate(`(() => {
    const preview = document.querySelector('#cpIconPreview img');
    const rows = Array.from(document.querySelectorAll('#cpModelList .cp-model-row')).map((row) => {
      const box = row.querySelector('[data-cp-model-check]');
      const status = row.querySelector('.cp-model-status');
      return {
        id: row.dataset.cpModelRow,
        name: (row.querySelector('.cp-model-name')?.childNodes[0]?.textContent || '').trim(),
        checked: !!(box && box.checked),
        hasSvg: !!row.querySelector('.cp-model-ico svg'),
        hasTile: !!row.querySelector('.cp-model-ico .ybm-tile, .cp-model-ico .cp-model-tile'),
        newTag: !!row.querySelector('.cp-new-tag'),
        status: status ? status.textContent.trim() : '',
        statusClass: status ? status.className : '',
      };
    });
    return {
      overlayOpen: !!document.querySelector('#cpOverlay.show'),
      iconSrc: preview ? preview.getAttribute('src') || '' : '',
      iconStatus: document.querySelector('#cpSaveStatus')?.textContent || '',
      iconHint: document.querySelector('#cpIconHint')?.textContent || '',
      modelStatus: document.querySelector('#cpModelStatus')?.textContent || '',
      modelCount: document.querySelector('#cpModelCount')?.textContent || '',
      rows,
      searchValue: document.querySelector('#cpModelSearch')?.value || '',
      onlySelected: !!document.querySelector('#cpOnlySelected')?.checked,
    };
  })()`);

  try {
    await waitFor('!!(window.__TAURI__ && window.__TAURI__.core && typeof window.openCustomProviderForm === "function" && document.getElementById("home"))', 120000, 'app ready');
    await sleepMs(2500);
    await evaluate(`(() => {
      if (window.__t12 && window.__t12.closeLogin) { try { window.__t12.closeLogin(); } catch (e) {} }
      ['loginOverlay','asstGuideOverlay','setupOverlay','changelogOverlay','settingsOverlay','confirmOverlay','provOverlay','plugOverlay'].forEach((id) => { const n = document.getElementById(id); if (n) n.classList.remove('open'); });
      return true;
    })()`);
    await sleepMs(500);

    /* ---- 1. Open custom provider form ---- */
    await evaluate('window.openCustomProviderForm({ mode: "custom" })');
    await waitFor('!!document.querySelector("#cpOverlay.show #cpModelList")', 10000, 'custom provider form');
    const initial = await evaluate(`(() => ({
      hasIconUrl: !!document.querySelector('#cpIconUrl'),
      hasModelSearch: !!document.querySelector('#cpModelSearch'),
      hasOnlySelected: !!document.querySelector('#cpOnlySelected'),
      hasModelManual: !!document.querySelector('#cpModelManual'),
      hasSelectAll: !!document.querySelector('#cpSelectAll'),
      hasClear: !!document.querySelector('#cpClearSelected'),
      noTextarea: !document.querySelector('#cpModels'),
      emptyText: document.querySelector('#cpModelList')?.textContent || '',
    }))()`);
    check('自定义供应商表单含图标 URL/官网输入与模型勾选工具栏', initial.hasIconUrl && initial.hasModelSearch && initial.hasOnlySelected && initial.hasModelManual && initial.hasSelectAll && initial.hasClear && initial.noTextarea, initial);
    check('模型区不再使用纯文本 textarea', initial.noTextarea && /还没有模型/.test(initial.emptyText), initial.emptyText);

    /* ---- 2. Icon paths: mock panel logo / default panel tile / website link / real api.deepseek.com ---- */
    await setVal('#cpName', 'Mock 面板站');
    await setVal('#cpBase', panelServer.base + '/v1');
    await click('#cpIconFetch');
    await waitFor(`(() => { const s = document.querySelector('#cpSaveStatus')?.textContent || ''; const img = document.querySelector('#cpIconPreview img'); return !!img && /面板|已获取/.test(s); })()`, 15000, 'mock panel logo');
    const panelUi = await formState();
    const panelDirect = await ipc('custom_provider_fetch_icon', { baseUrl: panelServer.base + '/v1', iconUrl: null, website: null, name: 'Mock 面板站' });
    const panelDecoded = saveDecoded('icon-mock-panel-logo', panelUi.iconSrc);
    await scrollTo('#cpIconPreview');
    await sleepMs(250);
    await shot('50b-custom-provider-icon-panel-logo.png');
    check('面板站 /api/status 自定义 logo 获取成功', /已获取站点图标（面板 \/api\/status logo）/.test(panelUi.iconStatus) && panelUi.iconSrc.startsWith('data:image/png;base64,') && panelDirect.source === 'panel-logo' && panelDecoded && panelDecoded.bytes > 0, { ui: panelUi.iconStatus, direct: { source: panelDirect.source, resolved_url: panelDirect.resolved_url }, file: panelDecoded });

    await setVal('#cpName', '默认面板站');
    await setVal('#cpBase', defaultPanelServer.base + '/v1');
    await click('#cpIconFetch');
    await waitFor(`(() => { const s = document.querySelector('#cpSaveStatus')?.textContent || ''; const src = document.querySelector('#cpIconPreview img')?.getAttribute('src') || ''; return /字砖/.test(s) && src.startsWith('data:image/svg+xml;base64,'); })()`, 15000, 'default panel tile');
    const tileUi = await formState();
    const tileDirect = await ipc('custom_provider_fetch_icon', { baseUrl: defaultPanelServer.base + '/v1', iconUrl: null, website: null, name: '默认面板站' });
    const tileDecoded = saveDecoded('icon-mock-default-panel-tile', tileUi.iconSrc);
    await scrollTo('#cpIconPreview');
    await sleepMs(250);
    await shot('50c-custom-provider-icon-tile-default-panel.png');
    check('面板默认图标忽略并降级为彩色首字母字砖', /彩色字砖/.test(tileUi.iconStatus) && /图标 URL/.test(tileUi.iconStatus) && tileUi.iconSrc.startsWith('data:image/svg+xml;base64,') && tileDirect.source === 'tile' && tileDirect.is_tile === true && tileDecoded && tileDecoded.bytes > 0, { ui: tileUi.iconStatus, direct: { source: tileDirect.source, letter: tileDirect.letter, color: tileDirect.color, tried: tileDirect.tried.slice(0, 4) }, file: tileDecoded });

    await setVal('#cpName', '官网图标站');
    await setVal('#cpBase', 'https://api.invalid.example/v1');
    await setVal('#cpIconUrl', websiteServer.base + '/site');
    await click('#cpIconFetch');
    await waitFor(`(() => { const s = document.querySelector('#cpSaveStatus')?.textContent || ''; const src = document.querySelector('#cpIconPreview img')?.getAttribute('src') || ''; return /已获取站点图标/.test(s) && src.startsWith('data:image/png;base64,'); })()`, 15000, 'website link icon');
    const websiteUi = await formState();
    const websiteDirect = await ipc('custom_provider_fetch_icon', { baseUrl: 'https://api.invalid.example/v1', iconUrl: null, website: websiteServer.base + '/site', name: '官网图标站' });
    const websiteDecoded = saveDecoded('icon-mock-website-link-64', websiteUi.iconSrc);
    check('手动填官网地址自动找图标（按尺寸选 64 最小 >=64）', /主页图标链接/.test(websiteUi.iconStatus) && websiteUi.iconSrc.startsWith('data:image/png;base64,') && websiteDirect.source === 'link' && String(websiteDirect.resolved_url || '').endsWith('/icon64.png') && websiteDecoded && websiteDecoded.bytes > 0, { ui: websiteUi.iconStatus, direct: { source: websiteDirect.source, resolved_url: websiteDirect.resolved_url }, file: websiteDecoded });

    await setVal('#cpName', 'DeepSeek 实测站');
    await setVal('#cpBase', 'https://api.deepseek.com/v1');
    await setVal('#cpIconUrl', '');
    await click('#cpIconFetch');
    await waitFor(`(() => { const s = document.querySelector('#cpSaveStatus')?.textContent || ''; const src = document.querySelector('#cpIconPreview img')?.getAttribute('src') || ''; return /已获取站点图标/.test(s) && src.startsWith('data:image/'); })()`, 30000, 'live deepseek icon');
    const liveUi = await formState();
    const liveDecoded = saveDecoded('icon-live-api-deepseek-com', liveUi.iconSrc);
    await scrollTo('#cpIconPreview');
    await sleepMs(250);
    await shot('50-custom-provider-icon-live-deepseek.png');
    check('真实网络 api.deepseek.com 子域名剥级获取到图标', liveUi.iconSrc.startsWith('data:image/') && /已获取站点图标/.test(liveUi.iconStatus) && liveDecoded && liveDecoded.bytes > 1000, { site: 'https://api.deepseek.com/v1', ui: liveUi.iconStatus, hint: liveUi.iconHint, file: liveDecoded ? { file: liveDecoded.file, mime: liveDecoded.mime, bytes: liveDecoded.bytes } : null });

    /* ---- 3. Model checklist from mock API ---- */
    await setVal('#cpName', 'Mock 模型站');
    await setVal('#cpBase', apiServer.base + '/v1');
    await setVal('#cpKey', 'sk-mock-local');
    await click('#cpFetchModels');
    await waitFor('document.querySelectorAll("#cpModelList .cp-model-row").length === 4', 20000, 'fetched model rows');
    await sleepMs(300);
    const fetched = await formState();
    const deepseekRow = fetched.rows.find((row) => row.id === 'deepseek-chat');
    const claudeRow = fetched.rows.find((row) => row.id === 'claude-sonnet-4');
    const mysteryRow = fetched.rows.find((row) => row.id === 'mystery-model-x');
    check('获取模型后逐行显示品牌图标+模型名+勾选框', fetched.rows.length === 4 && fetched.rows.every((row) => row.checked === true && (row.hasSvg || row.hasTile) && row.name) && deepseekRow && deepseekRow.name === 'DeepSeek Chat' && claudeRow && claudeRow.hasSvg && mysteryRow && mysteryRow.hasTile, { rows: fetched.rows, status: fetched.modelStatus, count: fetched.modelCount });
    await scrollTo('#cpModelList');
    await sleepMs(250);
    await shot('51-model-checklist.png');

    await setVal('#cpModelSearch', 'claude');
    await sleepMs(250);
    const searched = await formState();
    check('模型列表搜索过滤即时生效', searched.rows.length === 1 && searched.rows[0].id === 'claude-sonnet-4' && searched.rows[0].name === 'Claude Sonnet 4', searched.rows);
    await scrollTo('#cpModelList');
    await sleepMs(200);
    await shot('52-model-search-claude.png');
    await setVal('#cpModelSearch', '');
    await sleepMs(200);

    await uncheckRow('mystery-model-x');
    await evaluate('(() => { const box = document.querySelector("#cpOnlySelected"); box.checked = true; box.dispatchEvent(new Event("change", { bubbles: true })); return true; })()');
    await sleepMs(250);
    const onlySelectedState = await formState();
    check('“只看已选”折叠未选模型', onlySelectedState.onlySelected === true && onlySelectedState.rows.length === 3 && onlySelectedState.rows.every((row) => row.checked) && /已选 3 \/ 共 4/.test(onlySelectedState.modelCount), { count: onlySelectedState.modelCount, rows: onlySelectedState.rows.map((row) => row.id) });
    await scrollTo('#cpModelList');
    await sleepMs(200);
    await shot('53-model-only-selected.png');
    await evaluate('(() => { const box = document.querySelector("#cpOnlySelected"); box.checked = false; box.dispatchEvent(new Event("change", { bubbles: true })); return true; })()');
    await sleepMs(200);

    await checkRow('mystery-model-x');
    await click('#cpTestModels');
    await waitFor('!!document.querySelector("[data-cp-model-row=\\"mystery-model-x\\"] .cp-model-status.bad") && document.querySelectorAll("#cpModelList .cp-model-status.ok").length === 3', 30000, 'probe statuses');
    const probed = await formState();
    const probedMystery = probed.rows.find((row) => row.id === 'mystery-model-x');
    check('逐个检测结果标在行上（检测中/可用/失败）', probedMystery && /失败/.test(probedMystery.status) && probed.rows.filter((row) => /可用/.test(row.status)).length === 3 && /3\/4 个已选模型真实检测成功/.test(probed.modelStatus) && probeHits.ok === 3 && probeHits.bad === 1, { probeHits, status: probed.modelStatus, rows: probed.rows.map((row) => ({ id: row.id, status: row.status, cls: row.statusClass })) });
    await scrollTo('#cpModelList');
    await sleepMs(200);
    await shot('54-model-probe-status.png');

    /* ---- 4. Manual ID adds + checks, uncheck two, save only selected ---- */
    await evaluate('(() => { const box = document.querySelector("#cpModelSearch"); box.value = "model"; box.dispatchEvent(new Event("input", { bubbles: true })); return true; })()');
    await setVal('#cpModelManual', 'manual-model-z');
    await click('#cpAddModel');
    await sleepMs(250);
    await setVal('#cpModelSearch', '');
    await sleepMs(250);
    await uncheckRow('gpt-5-codex');
    await uncheckRow('mystery-model-x');
    const beforeSave = await formState();
    check('手动输入模型 ID 加入列表并自动勾选', beforeSave.rows.some((row) => row.id === 'manual-model-z' && row.checked) && /已选 3 \/ 共 5/.test(beforeSave.modelCount), { count: beforeSave.modelCount, rows: beforeSave.rows.map((row) => ({ id: row.id, checked: row.checked })) });

    await click('#cpSave');
    await waitFor('!document.querySelector("#cpOverlay.show")', 30000, 'save close');
    await waitFor('window.__TAURI__.core.invoke("custom_provider_list").then((items) => items.some((item) => item.name === "Mock 模型站"))', 15000, 'saved provider');
    const savedList = await ipc('custom_provider_list');
    const saved = savedList.find((item) => item.name === 'Mock 模型站');
    check('保存只存已勾选模型', saved && JSON.stringify(saved.models) === JSON.stringify(['deepseek-chat', 'claude-sonnet-4', 'manual-model-z']), saved ? saved.models : savedList);
    evidence.savedProvider = saved ? { id: saved.id, name: saved.name, models: saved.models, icon: String(saved.icon || '').slice(0, 40) } : null;

    /* ---- 5. Reopen preselects saved models + fetch marks new models ---- */
    await evaluate(`window.openCustomProviderForm({ providerId: ${JSON.stringify(saved.id)} })`);
    await waitFor('!!document.querySelector("#cpOverlay.show") && document.querySelectorAll("#cpModelList .cp-model-row").length === 3', 15000, 'reopened saved provider');
    await sleepMs(300);
    const reopened = await formState();
    check('已保存自定义供应商重新打开时已选模型预勾选显示', reopened.rows.length === 3 && reopened.rows.every((row) => row.checked) && /已选 3 \/ 共 3/.test(reopened.modelCount), { count: reopened.modelCount, rows: reopened.rows.map((row) => ({ id: row.id, checked: row.checked })) });
    await scrollTo('#cpModelList');
    await sleepMs(250);
    await shot('55-model-reopened-preselected.png');

    await click('#cpFetchModels');
    await waitFor('document.querySelectorAll("#cpModelList .cp-model-row").length === 5', 20000, 'refetched rows');
    await sleepMs(300);
    const refetched = await formState();
    const newRows = refetched.rows.filter((row) => row.newTag).map((row) => row.id);
    check('新模型标记（与已保存列表对比）且已选保持预勾选', newRows.length === 2 && newRows.includes('gpt-5-codex') && newRows.includes('mystery-model-x') && refetched.rows.filter((row) => row.checked).length === 3 && /已选 3 \/ 共 5/.test(refetched.modelCount), { count: refetched.modelCount, newRows, rows: refetched.rows.map((row) => ({ id: row.id, checked: row.checked, new: row.newTag })) });
    await scrollTo('#cpModelList');
    await sleepMs(250);
    await shot('56-model-new-badge.png');
    const layoutCheck = await evaluate(`(() => {
      const modal = document.querySelector('#cpOverlay .cp-modal');
      if (!modal) return { ok: false, reason: 'no modal' };
      const rect = modal.getBoundingClientRect();
      const bad = [];
      modal.querySelectorAll('input,button,select,textarea,.cp-model-row,.cp-model-name,.cp-model-status,.cp-icon-row').forEach((el) => {
        const r = el.getBoundingClientRect();
        if (r.width <= 0 || r.height <= 0) return;
        if (r.left < -1.5 || r.right > window.innerWidth + 1.5) bad.push({ cls: String(el.className || el.tagName).slice(0, 40), left: Math.round(r.left), right: Math.round(r.right) });
      });
      return { ok: bad.length === 0 && rect.left >= -1 && rect.right <= window.innerWidth + 1, bad: bad.slice(0, 8), rect: { left: Math.round(rect.left), right: Math.round(rect.right), width: Math.round(rect.width) }, viewport: window.innerWidth };
    })()`);
    check('自定义供应商弹窗布局不横向溢出', layoutCheck.ok === true, layoutCheck);

    await evaluate('window.closeCustomProviderForm && window.closeCustomProviderForm()');
    await ipc('custom_provider_remove', { id: saved.id });
    await sleepMs(300);

    const failed = checks.filter((item) => !item.ok);
    finish(failed.length === 0, failed.length ? failed.map((item) => item.name).join('; ') : null);
  } catch (error) {
    finish(false, String(error && error.stack ? error.stack : error));
  }
})().catch((error) => finish(false, String(error && error.stack ? error.stack : error)));
