/*
 * Task 16B real GUI verification: connector icon group final geometry + home vertical centering.
 * Real Tauri WebView2 window, real Rust commands, DOM measurements and screenshots.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task16b-accept';
const ROOT_DIR = 'D:\\Temp\\opencode\\yanban-task16b-root';
const PORT = '9366';
const RESULT = 'D:\\Temp\\opencode\\task16b-accept-result.json';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 900000);
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
let proc = null;
const watchdog = setTimeout(() => {
  console.error('TASK16B UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  finish(false, 'watchdog timeout');
}, WATCHDOG_MS);
watchdog.unref();

function killApps() {
  try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (error) { /* none */ }
  proc = null;
}
function finish(ok, error) {
  try {
    fs.writeFileSync(RESULT, JSON.stringify({ ok, error: error || null, checks, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (error) { /* ignore */ }
  killApps();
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
    request.on('timeout', () => request.destroy(new Error('request timeout')));
    request.on('error', reject);
  });
}
async function waitPage(timeoutMs = 90000) {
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

(async () => {
  killApps();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(ROOT_DIR, { recursive: true });

  proc = spawn(EXE, [], {
    detached: true,
    windowsHide: true,
    stdio: 'ignore',
    env: {
      ...process.env,
      YANBAN_DATA_DIR: DATA,
      YANBAN_WEBVIEW_DEBUG_PORT: PORT,
      YANBAN_AUTH_ENDPOINT: 'http://127.0.0.1:1'
    }
  });
  proc.unref();

  const page = await connect();
  const waitFor = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try {
        last = await page.evaluate(expression);
        if (last) return last;
      } catch (error) { last = String(error); }
      await sleep(250);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const ipc = async (cmd, args = {}) => {
    const payload = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!payload.ok) throw new Error(cmd + ': ' + payload.error);
    return payload.value;
  };
  const dismissOverlays = async () => {
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{ const n=document.getElementById(id); if(n) n.classList.remove('open'); }); return true; })()`);
    await sleep(400);
  };
  const shot = async (name) => {
    await dismissOverlays();
    const file = 'D:\\Temp\\opencode\\' + name;
    await page.screenshot(file);
    screenshots.push(file);
    return file;
  };

  await waitFor('!!(window.__TAURI__ && window.__TAURI__.core && window.__t11 && window.__t11.state.app)', 120000, 'task11 bridge ready');
  await sleep(1500);
  await dismissOverlays();

  // Connect the built-in filesystem connector so the menu has a real on/off switch.
  await ipc('save_connector', {
    config: {
      id: 'filesystem', name: '本地文件', transport: 'builtin', command: '', args: [], url: '',
      env_refs: {}, auth_ref: null, root: ROOT_DIR, public_only: false, timeout_ms: 15000
    }
  });
  await ipc('connect_connector', { connectorId: 'filesystem' });
  const directory = await ipc('connector_directory');
  const filesystemCard = directory.cards.find((card) => card.id === 'filesystem');
  check('filesystem connector really connected for switch test', filesystemCard && filesystemCard.status === 'connected' && filesystemCard.tools.length > 0, { status: filesystemCard && filesystemCard.status, tools: filesystemCard && filesystemCard.tools.length });

  // Three selected connectors: GitHub + Tencent Docs + QQ Mail.
  await ipc('set_ecosystem_selection', { expertId: 'general', skillIds: [], connectorIds: ['github', 'tencent-docs', 'qq-mail'] });
  await page.evaluate('window.__t11.loadApp()');
  await page.evaluate('window.setActiveNav && window.setActiveNav("new"); window.showView && window.showView("home"); window.__t11.renderComposerTools();');
  await sleep(800);

  const normal = await page.evaluate(`(() => {
    const group = document.querySelector('#homeComposerWrap .t11-conn-group');
    const minis = Array.from(group.querySelectorAll('.t11-conn-mini'));
    const gr = group.getBoundingClientRect();
    const rects = minis.map((mini) => {
      const r = mini.getBoundingClientRect();
      const before = getComputedStyle(mini, '::before');
      const svg = mini.querySelector('svg');
      return {
        left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height,
        centerX: r.left + r.width / 2,
        beforeWidth: parseFloat(before.width), beforeHeight: parseFloat(before.height),
        svgWidth: svg ? svg.getBoundingClientRect().width : 0,
        svgHeight: svg ? svg.getBoundingClientRect().height : 0,
        zIndex: getComputedStyle(mini).zIndex,
        title: mini.getAttribute('title'),
        fill: svg ? (svg.querySelector('rect') || {}).getAttribute && svg.querySelector('rect').getAttribute('fill') : null
      };
    });
    return {
      display: getComputedStyle(group).display,
      groupWidth: gr.width, groupHeight: gr.height,
      borderRadius: getComputedStyle(group).borderRadius,
      background: getComputedStyle(group).backgroundColor,
      groupTitle: group.getAttribute('title'),
      groupAria: group.getAttribute('aria-label'),
      count: minis.length,
      rects,
      unionWidth: rects.length ? rects[rects.length - 1].right - rects[0].left : 0,
      centerDistance1: rects.length > 1 ? rects[1].centerX - rects[0].centerX : 0,
      centerDistance2: rects.length > 2 ? rects[2].centerX - rects[1].centerX : 0
    };
  })()`);
  check('connector group shows exactly 3 icons', normal.count === 3, normal);
  check('icon size is 16x16 and white disc is 18x18', normal.rects.every((r) => r.width === 16 && r.height === 16 && r.svgWidth === 16 && r.svgHeight === 16 && r.beforeWidth === 18 && r.beforeHeight === 18), normal.rects);
  check('icon center distance is 12px and union width is 40px', normal.centerDistance1 === 12 && normal.centerDistance2 === 12 && normal.unionWidth === 40, { centerDistance1: normal.centerDistance1, centerDistance2: normal.centerDistance2, unionWidth: normal.unionWidth });
  check('right icon sits above left icon (z-index rises left to right)', normal.rects.map((r) => Number(r.zIndex)).join(',') === '1,2,3', normal.rects.map((r) => r.zIndex));
  check('normal group is transparent with no native title/name', normal.background === 'rgba(0, 0, 0, 0)' && normal.groupTitle === null && normal.rects.every((r) => r.title === null), { background: normal.background, title: normal.groupTitle, iconTitles: normal.rects.map((r) => r.title) });
  check('group capsule is 56x32 with radius 16', normal.groupWidth === 56 && normal.groupHeight === 32 && normal.borderRadius === '16px', { width: normal.groupWidth, height: normal.groupHeight, radius: normal.borderRadius });
  check('three brand tiles use their own official rounded-square graphics', normal.rects[0].fill === '#EEF0F2' && normal.rects[1].fill === '#2B65F5' && normal.rects[2].fill === '#FFB800', normal.rects.map((r) => r.fill));
  await shot('task16b-conn-group-normal.png');

  const gr = await page.evaluate(`(() => { const r = document.querySelector('#homeComposerWrap .t11-conn-group').getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2, iconRects: Array.from(document.querySelectorAll('#homeComposerWrap .t11-conn-mini')).map((el) => { const b = el.getBoundingClientRect(); return { left: b.left, top: b.top, width: b.width, height: b.height }; }) }; })()`);
  await page.send('DOM.enable');
  await page.send('CSS.enable');
  const documentNode = await page.send('DOM.getDocument', { depth: -1 });
  const groupNode = await page.send('DOM.querySelector', { nodeId: documentNode.root.nodeId, selector: '#homeComposerWrap .t11-conn-group' });
  await page.send('CSS.forcePseudoState', { nodeId: groupNode.nodeId, forcedPseudoClasses: ['hover'] });
  await sleep(350);
  const hover = await page.evaluate(`(() => {
    const group = document.querySelector('#homeComposerWrap .t11-conn-group');
    const r = group.getBoundingClientRect();
    return {
      width: r.width, height: r.height,
      background: getComputedStyle(group).backgroundColor,
      borderRadius: getComputedStyle(group).borderRadius,
      iconRects: Array.from(group.querySelectorAll('.t11-conn-mini')).map((el) => { const b = el.getBoundingClientRect(); return { left: b.left, top: b.top, width: b.width, height: b.height }; })
    };
  })()`);
  check('hover capsule is 56x32 with #f0f0f0 background', hover.width === 56 && hover.height === 32 && hover.background === 'rgb(240, 240, 240)' && hover.borderRadius === '16px', hover);
  check('hover does not move or resize icons', JSON.stringify(hover.iconRects) === JSON.stringify(gr.iconRects), { before: gr.iconRects, after: hover.iconRects });
  await shot('task16b-conn-group-hover.png');
  await page.send('CSS.forcePseudoState', { nodeId: groupNode.nodeId, forcedPseudoClasses: [] });

  // Click opens the real switch menu.
  await page.evaluate(`document.querySelector('#homeComposerWrap .t11-conn-group').click()`);
  await waitFor(`document.getElementById('t11ConnectorMenu').classList.contains('open')`, 8000, 'connector menu');
  await sleep(250);
  const menu = await page.evaluate(`(() => {
    const menu = document.getElementById('t11ConnectorMenu');
    const r = menu.getBoundingClientRect();
    const switchEl = menu.querySelector('.t11-switch');
    const linkEl = menu.querySelector('.linkst');
    const rows = Array.from(menu.querySelectorAll('.t11-tooltip-row')).map((row) => row.getBoundingClientRect().height);
    return {
      width: r.width, height: r.height, rowHeights: rows,
      switchWidth: switchEl ? switchEl.getBoundingClientRect().width : 0,
      switchHeight: switchEl ? switchEl.getBoundingClientRect().height : 0,
      switchColor: switchEl ? getComputedStyle(switchEl).backgroundColor : null,
      switchOn: switchEl ? switchEl.classList.contains('on') : null,
      linkText: linkEl ? linkEl.textContent.trim() : null,
      linkHasIcon: linkEl ? !!linkEl.querySelector('svg') : false
    };
  })()`);
  check('connector menu is about 288x320 with 26x16 switches', menu.width === 288 && menu.height === 320 && menu.rowHeights.every((h) => h === 32) && menu.switchWidth === 26 && menu.switchHeight === 16, menu);
  check('off switch is #e6e6e6 and unconnected row shows chain link + connect', menu.switchOn === false && menu.switchColor === 'rgb(230, 230, 230)' && menu.linkHasIcon && /连接/.test(menu.linkText), menu);
  await shot('task16b-conn-menu.png');

  // Toggle filesystem on through the real menu switch, verify backend selection persists.
  await page.evaluate(`(() => { const menu = document.getElementById('t11ConnectorMenu'); const row = menu.querySelector('[data-t11-menu-conn="filesystem"]'); row.querySelector('.t11-switch').click(); })()`);
  await waitFor(`window.__t11.state.selection.connectorIds.includes('filesystem')`, 8000, 'filesystem selected in state');
  let appState = await ipc('app_state');
  check('menu switch really enables the connector and persists to backend', appState.ecosystem.selection.connector_ids.includes('filesystem'), appState.ecosystem.selection.connector_ids);
  await sleep(350);
  const onColor = await page.evaluate(`(() => { const sw = document.querySelector('#t11ConnectorMenu [data-t11-menu-conn="filesystem"] .t11-switch'); return sw ? { on: sw.classList.contains('on'), color: getComputedStyle(sw).backgroundColor } : null; })()`);
  check('on switch is #00c29a', onColor && onColor.on === true && onColor.color === 'rgb(0, 194, 154)', onColor);

  // Toggle it off again and verify backend selection drops it.
  await page.evaluate(`(() => { const menu = document.getElementById('t11ConnectorMenu'); const row = menu.querySelector('[data-t11-menu-conn="filesystem"]'); row.querySelector('.t11-switch').click(); })()`);
  await waitFor(`!window.__t11.state.selection.connectorIds.includes('filesystem')`, 8000, 'filesystem unselected in state');
  appState = await ipc('app_state');
  check('menu switch really disables the connector and persists to backend', !appState.ecosystem.selection.connector_ids.includes('filesystem'), appState.ecosystem.selection.connector_ids);

  // Restore the 3-icon selection and close the menu.
  await page.evaluate(`document.body.click()`);
  await ipc('set_ecosystem_selection', { expertId: 'general', skillIds: [], connectorIds: ['github', 'tencent-docs', 'qq-mail'] });
  await page.evaluate('window.__t11.loadApp()');
  await sleep(600);

  // Connector page: list/card uses same brand graphics at card size 46x48.
  await page.evaluate(`window.__t11OpenEco('connector')`);
  await waitFor(`document.getElementById('t11EcoPage').classList.contains('on') && document.querySelectorAll('[data-t11-connector]').length >= 6`, 15000, 'connector page');
  await sleep(500);
  const cards = await page.evaluate(`(() => Array.from(document.querySelectorAll('[data-t11-connector]')).map((row) => {
    const icon = row.querySelector('.t11-conn-icon');
    const svg = icon ? icon.querySelector('svg') : null;
    const br = icon ? icon.getBoundingClientRect() : null;
    return { id: row.dataset.t11Connector, width: br ? br.width : 0, height: br ? br.height : 0, svgWidth: svg ? svg.getBoundingClientRect().width : 0, svgHeight: svg ? svg.getBoundingClientRect().height : 0, hasSvg: !!svg };
  }))()`);
  const four = ['github', 'tencent-docs', 'qq-mail', 'tencent-cloud'];
  check('connector page card icons are 46x48 and share the four official graphics', four.every((id) => cards.some((card) => card.id === id && card.hasSvg && card.width === 46 && card.height === 48 && card.svgWidth === 46 && card.svgHeight === 46)), cards);
  await shot('task16b-connector-cards.png');

  // Plus menu connector list icons are 16px.
  await page.evaluate(`window.showView && window.showView('home'); window.setActiveNav && window.setActiveNav('new'); document.getElementById('scroll').scrollTop = 0;`);
  await sleep(500);
  await page.evaluate(`document.querySelector('#homeComposerWrap .plus-btn').click()`);
  await sleep(300);
  await page.evaluate(`(() => { const item = Array.from(document.querySelectorAll('#homeComposerWrap .plus-item')).find((el) => /连接器/.test(el.textContent)); item.click(); })()`);
  await sleep(400);
  const listIcons = await page.evaluate(`(() => Array.from(document.querySelectorAll('#homeComposerWrap .plus-sub-list .conn-ico')).map((el) => { const r = el.getBoundingClientRect(); return { width: r.width, height: r.height, radius: getComputedStyle(el).borderRadius, hasSvg: !!el.querySelector('svg') }; }))()`);
  check('connector list icons are 16px', listIcons.length >= 4 && listIcons.every((item) => item.width === 16 && item.height === 16 && item.hasSvg), listIcons);
  await shot('task16b-connector-list.png');
  await page.evaluate(`document.body.click()`);
  await sleep(200);

  // Home vertical centering (desktop real window size).
  await page.evaluate('window.showView && window.showView("home"); window.setActiveNav && window.setActiveNav("new"); document.getElementById("scroll").scrollTop = 0;');
  await sleep(600);
  const homeMetricsExpression = `(() => {
    const scroll = document.getElementById('scroll').getBoundingClientRect();
    const greeting = document.querySelector('#home .greeting').getBoundingClientRect();
    const composer = document.getElementById('homeComposerWrap').getBoundingClientRect();
    const controls = document.getElementById('homeControls').getBoundingClientRect();
    const groupTop = Math.min(greeting.top, composer.top, controls.top);
    const groupBottom = Math.max(greeting.bottom, composer.bottom, controls.bottom);
    const topSpace = groupTop - scroll.top;
    const bottomSpace = scroll.bottom - groupBottom;
    return { scrollTop: scroll.top, scrollBottom: scroll.bottom, groupTop, groupBottom, topSpace, bottomSpace, diff: Math.abs(topSpace - bottomSpace), viewport: { width: innerWidth, height: innerHeight } };
  })()`;
  const homeDesktop = await page.evaluate(homeMetricsExpression);
  check('desktop home group is vertically centered with balanced whitespace', homeDesktop.diff <= 2, homeDesktop);
  await shot('task16b-home-desktop.png');

  // Narrow/mobile viewport: still centered and scroll-safe when short.
  await page.send('Emulation.setDeviceMetricsOverride', { width: 420, height: 700, deviceScaleFactor: 1, mobile: true });
  await page.evaluate(`document.getElementById('sidebar') && document.getElementById('sidebar').classList.add('hidden'); document.getElementById('scroll').scrollTop = 0;`);
  await sleep(700);
  const homeNarrow = await page.evaluate(homeMetricsExpression);
  check('narrow home group is vertically centered with balanced whitespace', homeNarrow.diff <= 2, homeNarrow);
  await shot('task16b-home-narrow.png');

  await page.send('Emulation.setDeviceMetricsOverride', { width: 420, height: 300, deviceScaleFactor: 1, mobile: true });
  await page.evaluate(`document.getElementById('scroll').scrollTop = 0;`);
  await sleep(600);
  const shortMetrics = await page.evaluate(`(() => { const s = document.getElementById('scroll'); return { clientHeight: s.clientHeight, scrollHeight: s.scrollHeight, overflowY: getComputedStyle(s).overflowY, scrollable: s.scrollHeight > s.clientHeight }; })()`);
  check('short window keeps the home group scrollable', shortMetrics.overflowY === 'auto' && shortMetrics.scrollable, shortMetrics);
  await page.evaluate(`document.getElementById('scroll').scrollTop = 99999;`);
  await sleep(200);
  const scrolled = await page.evaluate(`document.getElementById('scroll').scrollTop`);
  check('short window can scroll to the bottom of the group', scrolled > 0, { scrollTop: scrolled });
  await shot('task16b-home-short.png');

  await page.send('Emulation.clearDeviceMetricsOverride');
  await sleep(300);

  fs.writeFileSync(RESULT, JSON.stringify({ ok: checks.every((item) => item.ok), checks, screenshots, metrics: { normal, hover, menu, homeDesktop, homeNarrow, shortMetrics, cards } }, null, 2), 'utf8');
  console.log('ALL TASK16B UI CHECKS PASSED');
  killApps();
  process.exit(0);
})().catch((error) => {
  finish(false, String(error && error.stack || error));
});

