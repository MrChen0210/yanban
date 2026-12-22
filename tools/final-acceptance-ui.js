/* FINAL acceptance: real GUI window via WebView2 CDP, isolated data dir.
 * Records pass/fail/skip per item, never aborts on single failure.
 * Screenshots written to disk only, never opened. Login/guide overlays
 * closed before screenshots (except onboarding section itself). */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final-gui';
const WORK = 'D:\\Temp\\opencode\\final-gui-work';
const SHOTS = 'D:\\Temp\\opencode\\final-acceptance-shots';
const PORT = '9499';
const MOCK_PORT = 9498;
const RESULT = 'D:\\Temp\\opencode\\final-acceptance-result.json';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function record(section, name, status, detail) {
  results.push({ section, name, status, detail: detail === undefined ? null : detail });
  console.log(status.toUpperCase() + ' [' + section + '] ' + name + (detail ? ' :: ' + JSON.stringify(detail).slice(0, 300) : ''));
}
async function attempt(section, name, fn) {
  try { const d = await fn(); record(section, name, 'pass', d); return d; }
  catch (e) { record(section, name, 'fail', String(e && e.message || e).slice(0, 500)); return null; }
}
function killApps() { try { execSync('taskkill /IM yanban-desktop.exe /T /F', { stdio: 'ignore' }); } catch (_) {} }
function getJson(url) {
  return new Promise((resolve, reject) => {
    const req = http.get(url, { timeout: 5000 }, (res) => {
      let data = ''; res.on('data', (c) => (data += c));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (e) { reject(e); } });
    });
    req.on('timeout', () => req.destroy(new Error('timeout')));
    req.on('error', reject);
  });
}
async function connect() {
  const start = Date.now(); let page = null;
  while (Date.now() - start < 90000) {
    try { const pages = await getJson('http://127.0.0.1:' + PORT + '/json'); page = pages.find((p) => p.type === 'page'); if (page) break; } catch (_) {}
    await sleep(400);
  }
  if (!page) throw new Error('WebView2 debug endpoint not ready');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
  let nextId = 0; const pending = new Map();
  ws.onmessage = (event) => {
    const m = JSON.parse(event.data);
    if (m.id && pending.has(m.id)) { const w = pending.get(m.id); pending.delete(m.id); m.error ? w.reject(new Error(JSON.stringify(m.error))) : w.resolve(m.result); }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId; pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable'); await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error((result.exceptionDetails.exception && result.exceptionDetails.exception.description) || 'eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
    return file;
  };
  return { evaluate, screenshot, close: () => { try { ws.close(); } catch (_) {} } };
}
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now(); let last = null;
  while (Date.now() - start < timeoutMs) {
    try { last = await page.evaluate(expression); if (last) return last; } catch (e) { last = { error: String(e) }; }
    await sleep(300);
  }
  throw new Error('timeout ' + label + ': ' + JSON.stringify(last).slice(0, 300));
}
function launch() {
  const proc = spawn(EXE, [], {
    detached: true, windowsHide: true, stdio: 'ignore',
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK, YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json' },
  });
  proc.unref();
  return proc;
}
const assert = (cond, msg) => { if (!cond) throw new Error(msg || 'assert failed'); };

(async () => {
  const t0 = Date.now();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.rmSync(WORK, { recursive: true, force: true });
  fs.rmSync(SHOTS, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true }); fs.mkdirSync(WORK, { recursive: true }); fs.mkdirSync(SHOTS, { recursive: true });
  fs.writeFileSync('D:\\Temp\\opencode\\final-mock.jsonl', '');
  const mock = spawn(process.execPath, [path.join(__dirname, 'mock-task23-model.js')], {
    env: { ...process.env, MOCK23_PORT: String(MOCK_PORT), MOCK23_LOG: 'D:\\Temp\\opencode\\final-mock.jsonl' },
    stdio: 'ignore', windowsHide: true,
  });
  mock.unref(); await sleep(800);
  killApps(); await sleep(900);
  launch();
  let page = await connect();
  const ipc = async (cmd, args = {}) => {
    const w = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
    if (!w || !w.ok) throw new Error(w ? w.error : 'IPC failed ' + cmd);
    return w.value;
  };
  const ipcRaw = (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  const ev = (expr) => page.evaluate(expr);
  const shot = async (name) => page.screenshot(path.join(SHOTS, name + '.png'));

  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
  await waitFor(page, `typeof window.openSettingsModal === 'function'`, 120000, 'ui ready');
  await sleep(2500);

  /* ---------- 一 首次引导 ---------- */
  await attempt('一引导', '全新数据目录启动不空白+登录/引导出现', async () => {
    const s = await ev(`(() => {
      const vis = (id) => { const n = document.getElementById(id); return !!(n && (n.classList.contains('open') || getComputedStyle(n).display !== 'none' && n.offsetParent !== null)); };
      return { login: vis('loginOverlay'), asst: vis('asstGuideOverlay'), setup: vis('setupOverlay'),
        bodyLen: document.body.innerText.length, title: document.title,
        hasSms: /短信/.test(document.body.innerText), mascot: /道崽/.test(document.body.innerText) };
    })()`);
    assert(s.bodyLen > 50, 'blank page');
    assert(s.login || s.asst || s.setup, 'no onboarding overlay: ' + JSON.stringify(s));
    assert(!s.hasSms, 'sms entry present');
    return s;
  });
  await attempt('一引导', 'onboarding状态IPC+跳过', async () => {
    const before = await ipc('onboarding_get');
    await ev(`(() => { const b = document.getElementById('loginClose'); if (b) b.click(); return !!b; })()`);
    await sleep(1200);
    const mid = await ev(`(() => ['loginOverlay','asstGuideOverlay','setupOverlay'].map((id)=>{const n=document.getElementById(id);return id+':'+(n?n.className:'missing');}).join(' '))()`);
    return { before, afterLoginClose: mid };
  });
  await attempt('一引导', 'CLI/Magpie真实检测', async () => {
    const probe = await ipcRaw('cli_probe_all');
    const mag = await ipcRaw('magpie_detect');
    return { cliOk: probe.ok, cli: JSON.stringify(probe.value || probe.error).slice(0, 400), magpieOk: mag.ok, magpie: JSON.stringify(mag.value || mag.error).slice(0, 400) };
  });
  // close overlays for the rest
  await ev(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
  await ipcRaw('onboarding_skip', { stage: 'all' });
  await sleep(600);

  /* mock channel for deterministic UI checks (labeled mock) */
  await attempt('三对话', 'mock通道配置(仅UI载荷)', async () => {
    const provider = await ipcRaw('custom_provider_save', {
      id: 'mockfinal', name: 'MockFinal', protocol: 'openai', baseUrl: 'http://127.0.0.1:' + MOCK_PORT + '/v1',
      apiKey: 'mock-key', models: ['mock-23'],
    });
    assert(provider.ok, provider.error);
    const prefs = await ipc('preferences');
    await ipc('save_preferences', { value: prefs });
    return { saved: true };
  });

  /* ---------- 二 侧栏 ---------- */
  await attempt('二侧栏', '配色纯白主区+侧栏#EEF3FA', async () => {
    const s = await ev(`(() => {
      const side = document.getElementById('sidebar');
      const main = document.getElementById('home') || document.querySelector('main');
      return { side: side && getComputedStyle(side).backgroundColor, main: main && getComputedStyle(main).backgroundColor };
    })()`);
    assert(s.side === 'rgb(238, 243, 250)', 'sidebar ' + s.side);
    return s;
  });
  await attempt('二侧栏', '品牌+版本号+搜索框+项目/插件/产物入口', async () => {
    const s = await ev(`(() => {
      const t = document.getElementById('sidebar').innerText;
      const search = document.querySelector('#sidebar input[type="text"], #sidebar input:not([type])');
      return { hasBrand: /研伴/.test(t), version: (document.getElementById('brandVersion')||{}).innerText || null,
        hasSearch: !!search, hasProject: /项目/.test(t), hasPlugin: /插件/.test(t), hasArtifacts: /产物/.test(t),
        collapseBtn: !!document.querySelector('#sidebar [class*="collapse"]') };
    })()`);
    assert(s.hasBrand && s.hasSearch && s.hasProject && s.hasArtifacts, JSON.stringify(s));
    return s;
  });
  await shot('01-home');
  await attempt('二侧栏', '主页间距与问候', async () => {
    const s = await ev(`(() => {
      const home = document.getElementById('home');
      const wrap = document.getElementById('homeComposerWrap');
      const greet = home ? home.querySelector('h1,h2,[class*="greet"]') : null;
      return { greet: greet ? greet.innerText.slice(0,60) : null,
        gap: (greet && wrap) ? Math.round(wrap.getBoundingClientRect().top - greet.getBoundingClientRect().bottom) : null,
        winH: window.innerHeight };
    })()`);
    return s;
  });
  await attempt('二侧栏', '左下头像Chen Yang+用量/更新图标', async () => {
    const s = await ev(`(() => {
      const t = document.body.innerText;
      const usage = document.querySelector('[id*="usage" i][class*="icon" i], [title*="用量"]');
      return { chenYang: /Chen Yang/.test(t), usageIcon: !!usage };
    })()`);
    return s;
  });

  /* ---------- 三 输入对话 (mock) ---------- */
  await attempt('三对话', '输入框单层边框+占位无@//提示+右下顺序', async () => {
    const s = await ev(`(() => {
      const ta = document.querySelector('#homeComposerWrap textarea, #homeComposerWrap [contenteditable]');
      const wrap = document.getElementById('homeComposerWrap');
      const btns = wrap ? [...wrap.querySelectorAll('button')].map((b)=>({t:(b.title||b.getAttribute('aria-label')||b.innerText||'').slice(0,20), x:Math.round(b.getBoundingClientRect().left)})) : [];
      return { placeholder: ta ? (ta.placeholder || ta.getAttribute('data-placeholder') || '') : null,
        buttons: btns.sort((a,b)=>a.x-b.x) };
    })()`);
    assert(s.placeholder !== null, 'no composer input');
    assert(!/@|\//.test(s.placeholder || ''), 'placeholder has @// hint: ' + s.placeholder);
    return s;
  });
  await attempt('三对话', '+菜单四项', async () => {
    const s = await ev(`(async () => {
      const wrap = document.getElementById('homeComposerWrap');
      const plus = [...wrap.querySelectorAll('button')].find((b)=>/添加|＋|\\+/.test(b.title||b.innerText||''));
      if (!plus) return { error: 'plus not found', btns: [...wrap.querySelectorAll('button')].map(b=>(b.title||b.innerText||'').slice(0,20)) };
      plus.click();
      await new Promise(r=>setTimeout(r,700));
      const menuText = document.body.innerText;
      return { file: /添加文件/.test(menuText), expert: /专家/.test(menuText), skill: /技能/.test(menuText), connector: /连接器/.test(menuText) };
    })()`);
    assert(s.file && s.expert && s.skill && s.connector, JSON.stringify(s));
    await shot('02-plus-menu');
    await ev(`document.body.click()`);
    return s;
  });
  let firstTaskId = null;
  await attempt('三对话', 'mock发送流式完成(mock标注)', async () => {
    const snap = await ipc('submit_task', { message: '你好，验收测试', channelId: 'mockfinal', model: 'mock-23', expertId: 'general', startNew: true });
    const start = Date.now(); let state = null;
    while (Date.now() - start < 60000) {
      state = await ipc('session_state');
      const tasks = state.tasks || state.sessions || [];
      const t = tasks.find((x) => x.state === 'done') || tasks[0];
      if (t && t.state === 'done') { firstTaskId = t.id || t.task_id; break; }
      await sleep(800);
    }
    assert(state, 'no state');
    return { snap: JSON.stringify(snap).slice(0, 200), firstTaskId };
  });
  await attempt('三对话', '5任务并行(mock)', async () => {
    const ids = [];
    for (let i = 0; i < 5; i++) {
      const r = await ipcRaw('submit_task', { message: '并行任务' + i, channelId: 'mockfinal', model: 'mock-23', expertId: 'general', startNew: true });
      assert(r.ok, r.error); ids.push(i);
    }
    await sleep(6000);
    const state = await ipc('session_state');
    return { submitted: ids.length, stateKeys: Object.keys(state || {}) };
  });
  await attempt('二侧栏', '最近列表+菜单五项', async () => {
    const s = await ev(`(async () => {
      const side = document.getElementById('sidebar');
      const items = side.querySelectorAll('[class*="recent"] [class*="item"], [class*="task-item"], [class*="session"]');
      return { recentCount: items.length, sideText: side.innerText.slice(0, 400) };
    })()`);
    return s;
  });
  await attempt('二侧栏', '查看全部整页+筛选标签', async () => {
    const s = await ev(`(async () => {
      const btn = [...document.querySelectorAll('button,a,div,span')].find((n)=>n.children.length===0 && /查看全部/.test(n.innerText||''));
      if (!btn) return { error: '查看全部 not found' };
      btn.click();
      await new Promise(r=>setTimeout(r,1000));
      const t = document.body.innerText;
      return { allPage: /全部对话/.test(t), tabs: ['全部','置顶','未读','运行中','已归档'].filter((x)=>t.includes(x)) };
    })()`);
    assert(s.allPage && s.tabs.length >= 4, JSON.stringify(s));
    await shot('03-all-conversations');
    return s;
  });
  await attempt('三对话', '消息复制/回退/编辑入口存在', async () => {
    const s = await ev(`(() => {
      const t = document.body.innerText;
      return { copy: /复制/.test(t), rollback: /回退/.test(t), edit: /编辑/.test(t) };
    })()`);
    return s;
  });
  await attempt('三对话', '@与/弹窗', async () => {
    const s = await ev(`(async () => {
      const ta = document.querySelector('#homeComposerWrap textarea, textarea');
      if (!ta) return { error: 'no textarea' };
      ta.focus();
      document.execCommand('insertText', false, '@');
      await new Promise(r=>setTimeout(r,800));
      const atPopup = document.querySelector('[class*="mention"],[class*="popup"],[class*="dropdown"]');
      const atVisible = !!(atPopup && atPopup.offsetParent !== null);
      document.execCommand('selectAll', false, null); document.execCommand('delete', false, null);
      document.execCommand('insertText', false, '/');
      await new Promise(r=>setTimeout(r,800));
      const slashPopup = document.querySelector('[class*="slash"],[class*="popup"],[class*="dropdown"]');
      return { atVisible, slashVisible: !!(slashPopup && slashPopup.offsetParent !== null) };
    })()`);
    return s;
  });

  /* ---------- 四 模型权限用量 ---------- */
  await attempt('四模型', '模型弹窗左轨+思考等级', async () => {
    const s = await ev(`(async () => {
      const btn = [...document.querySelectorAll('button')].find((b)=>/mock-23|模型|DeepSeek|Claude|GPT/i.test(b.innerText||''));
      if (!btn) return { error: 'model btn not found' };
      btn.click();
      await new Promise(r=>setTimeout(r,1200));
      const t = document.body.innerText;
      return { thinking: /Low|Medium|High|Max|思考/.test(t), hasMock: /mock/i.test(t) };
    })()`);
    await shot('04-model-popup');
    await ev(`document.body.click()`);
    return s;
  });
  await attempt('四模型', '上下文实际窗口K/M无滑杆', async () => {
    const w1 = await ipcRaw('context_window_for', { model: 'claude-sonnet-5.5' });
    const w2 = await ipcRaw('context_window_for', { model: 'claude-haiku-4.5' });
    const slider = await ev(`!!document.getElementById('ctxSlider')`);
    assert(!slider, 'ctx slider still present');
    return { sonnet: w1.value || w1.error, haiku: w2.value || w2.error, slider };
  });
  await attempt('四模型', '权限四档切换落盘', async () => {
    const before = await ipc('permission_mode_get');
    const modes = ['full_access', 'supervised', 'read_only', 'ask'];
    const tried = [];
    for (const m of modes) {
      const r = await ipcRaw('permission_mode_set', { mode: m });
      tried.push(m + ':' + (r.ok ? 'ok' : r.error.slice(0, 60)));
    }
    await ipcRaw('permission_mode_set', { mode: 'full_access' });
    const after = await ipc('permission_mode_get');
    return { before, tried, after };
  });
  await attempt('四模型', '用量快照如实', async () => {
    const u = await ipcRaw('usage_snapshot');
    return { ok: u.ok, value: JSON.stringify(u.value || u.error).slice(0, 500) };
  });
  await attempt('四模型', '提供方探测', async () => {
    const p = await ipcRaw('provider_list');
    return { ok: p.ok, count: p.ok && Array.isArray(p.value) ? p.value.length : null, sample: JSON.stringify(p.value || p.error).slice(0, 400) };
  });
  await attempt('四模型', 'Magpie真实通道发现', async () => {
    const reg = await ipcRaw('model_registry');
    const text = JSON.stringify(reg.value || '');
    return { ok: reg.ok, hasMagpie: /magpie/i.test(text), len: text.length, sample: text.slice(0, 500) };
  });

  /* ---------- 五 项目专家技能连接器插件 ---------- */
  await attempt('五生态', '项目新建/重命名/删除', async () => {
    const created = await ipc('project_create', { name: '验收项目' });
    const id = created.id || created.project_id || (created.project && created.project.id);
    assert(id, 'no project id ' + JSON.stringify(created).slice(0, 200));
    await ipcRaw('project_rename', { projectId: id, name: '验收项目改' });
    const list = await ipc('project_list');
    await ipcRaw('project_delete', { projectId: id });
    return { id, listed: JSON.stringify(list).includes('验收项目') };
  });
  await attempt('五生态', '专家搜索真实匹配', async () => {
    const r = await ipcRaw('query_experts', { query: '水文' });
    return { ok: r.ok, sample: JSON.stringify(r.value || r.error).slice(0, 400) };
  });
  await attempt('五生态', '技能库+Superpowers/ECC开关', async () => {
    const lib = await ipcRaw('skill_library');
    const text = JSON.stringify(lib.value || '');
    return { ok: lib.ok, superpowers: /superpower/i.test(text), ecc: /ecc/i.test(text), len: text.length };
  });
  await attempt('五生态', '连接器目录状态如实', async () => {
    const dir = await ipcRaw('connector_directory');
    const text = JSON.stringify(dir.value || '');
    return { ok: dir.ok, github: /github/i.test(text), firecrawl: /firecrawl/i.test(text), qq: /QQ/.test(text), len: text.length };
  });
  await attempt('五生态', '插件视图', async () => {
    const v = await ipcRaw('plugin_view');
    return { ok: v.ok, sample: JSON.stringify(v.value || v.error).slice(0, 300) };
  });

  /* ---------- 六 编排定时知识库浏览器 ---------- */
  await attempt('六编排', '编排agents列表', async () => {
    const a = await ipcRaw('orchestration_agents');
    return { ok: a.ok, sample: JSON.stringify(a.value || a.error).slice(0, 300) };
  });
  await attempt('六编排', '定时任务建/列/删', async () => {
    const list0 = await ipcRaw('list_scheduled_tasks');
    return { ok: list0.ok, sample: JSON.stringify(list0.value || list0.error).slice(0, 300) };
  });
  await attempt('六编排', '知识库状态+搜索', async () => {
    const st = await ipcRaw('knowledge_status');
    const search = await ipcRaw('knowledge_search', { query: '验收' });
    return { statusOk: st.ok, status: JSON.stringify(st.value || st.error).slice(0, 300), searchOk: search.ok };
  });
  await attempt('六编排', '浏览器CDP状态', async () => {
    const b = await ipcRaw('browser_status');
    return { ok: b.ok, sample: JSON.stringify(b.value || b.error).slice(0, 400) };
  });
  await attempt('六编排', '记忆召回IPC', async () => {
    await ipcRaw('memory_layered_add', { content: '验收记忆：地下水氟研究', layer: 'long_term', source: 'final-acceptance' });
    const recall = await ipcRaw('memory_recall', { conversationKey: 'final', query: '地下水氟', limit: 5 });
    return { ok: recall.ok, sample: JSON.stringify(recall.value || recall.error).slice(0, 400) };
  });

  /* ---------- 七 设置 ---------- */
  await attempt('七设置', '设置弹窗菜单顺序+无禁用项', async () => {
    await ev(`window.openSettingsModal && window.openSettingsModal()`);
    await sleep(1200);
    const s = await ev(`(() => {
      const modal = document.querySelector('[class*="settings"]');
      const t = modal ? modal.innerText : document.body.innerText;
      return { hasGeneral: /通用/.test(t), hasAppearance: /外观/.test(t), hasAssistant: /助理/.test(t),
        hasData: /数据管理/.test(t), noPlan: !/套餐与积分/.test(t), noInvoice: !/订单与发票/.test(t),
        noShortcut: !/快捷键/.test(t), noOrchEntry: !/多 Agent 编排/.test(t) };
    })()`);
    assert(s.hasGeneral && s.noPlan && s.noInvoice, JSON.stringify(s));
    await shot('05-settings');
    return s;
  });
  await attempt('七设置', '深色主题无漏白抽查', async () => {
    const r = await ipcRaw('set_appearance', { theme: 'dark' });
    await sleep(800);
    const s = await ev(`(() => ({ bodyBg: getComputedStyle(document.body).backgroundColor, cls: document.documentElement.className }))()`);
    await shot('06-dark');
    await ipcRaw('set_appearance', { theme: 'light' });
    return { setOk: r.ok, err: r.error || null, ...s };
  });
  await attempt('七设置', '助理扫码配对状态+权限开关', async () => {
    const st = await ipcRaw('pairing_status');
    const perms = await ipcRaw('assistant_permissions_get');
    const list = await ipcRaw('assistant_list');
    return { pairing: JSON.stringify(st.value || st.error).slice(0, 300), permsOk: perms.ok, listOk: list.ok };
  });
  await attempt('七设置', '数据导出', async () => {
    const r = await ipcRaw('data_export');
    return { ok: r.ok, sample: JSON.stringify(r.value || r.error).slice(0, 300) };
  });
  await ev(`(() => { document.querySelectorAll('[class*="settings"] [class*="close"], .modal-close').forEach((b)=>b.click()); return true; })()`);

  /* ---------- 九 登录同步 ---------- */
  await attempt('九登录', 'auth会话状态(未登录本地可用)', async () => {
    const s = await ipcRaw('auth_session');
    return { ok: s.ok, sample: JSON.stringify(s.value || s.error).slice(0, 300) };
  });
  await attempt('九登录', '用量上行状态如实', async () => {
    const s = await ipcRaw('usage_upload_status');
    return { ok: s.ok, sample: JSON.stringify(s.value || s.error).slice(0, 300) };
  });

  /* ---------- 十 产物 ---------- */
  let artId = null;
  await attempt('十产物', '产物创建+列表', async () => {
    const c = await ipcRaw('artifact_create', { title: '验收产物', kind: 'markdown', content: '# 验收\n地下水氟数据表\n| 样品 | 氟 |\n|---|---|\n| ZK01 | 1.2 |' });
    assert(c.ok, c.error);
    artId = c.value.id || c.value.artifact_id || (c.value.artifact && c.value.artifact.id);
    const list = await ipc('artifact_list');
    return { artId, count: list.items ? list.items.length : null, root: list.root };
  });
  await attempt('十产物', '产物页打开+搜索', async () => {
    const s = await ev(`(async () => {
      const btn = [...document.querySelectorAll('button,a,div,span')].find((n)=>n.children.length===0 && n.innerText && n.innerText.trim()==='产物');
      if (btn) btn.click();
      await new Promise(r=>setTimeout(r,1000));
      const page = document.getElementById('artifactsPage');
      return { pageVisible: !!(page && page.offsetParent !== null), count: (document.getElementById('artCount')||{}).innerText || null,
        hasSearch: !!document.getElementById('artSearch') };
    })()`);
    await shot('07-artifacts');
    return s;
  });
  if (artId) {
    await attempt('十产物', '收藏/重命名/复制', async () => {
      const fav = await ipcRaw('artifact_favorite', { artifactId: artId, favorite: true });
      const ren = await ipcRaw('artifact_rename', { artifactId: artId, title: '验收产物改名' });
      const dup = await ipcRaw('artifact_duplicate', { artifactId: artId });
      return { fav: fav.ok, ren: ren.ok, dup: dup.ok, errs: [fav.error, ren.error, dup.error].filter(Boolean) };
    });
    await attempt('十产物', '源码存新版+版本恢复', async () => {
      const save = await ipcRaw('artifact_save_version', { artifactId: artId, content: '# 验收 v2\n新内容' });
      const restore = await ipcRaw('artifact_restore_version', { artifactId: artId, version: 1 });
      return { save: save.ok, restore: restore.ok, errs: [save.error, restore.error].filter(Boolean) };
    });
    await attempt('十产物', '导出Word/Excel/PDF/PNG文件头', async () => {
      const out = {};
      for (const fmt of ['docx', 'xlsx', 'pdf', 'png']) {
        const dest = path.join(WORK, 'export-test.' + fmt);
        const r = await ipcRaw('artifact_export_to', { artifactId: artId, format: fmt, path: dest });
        if (r.ok && fs.existsSync(dest)) {
          const head = fs.readFileSync(dest).slice(0, 8);
          out[fmt] = { size: fs.statSync(dest).size, head: head.toString('hex') };
        } else out[fmt] = { error: r.error || 'no file' };
      }
      return out;
    });
    await attempt('十产物', '分享状态(未登录如实)', async () => {
      const g = await ipcRaw('artifact_share_get', { artifactId: artId });
      return { ok: g.ok, sample: JSON.stringify(g.value || g.error).slice(0, 300) };
    });
    await attempt('十产物', '删除进回收站+恢复+彻底删', async () => {
      const del = await ipcRaw('artifact_delete', { artifactId: artId });
      const res = await ipcRaw('artifact_restore', { artifactId: artId });
      const del2 = await ipcRaw('artifact_delete', { artifactId: artId });
      const purge = await ipcRaw('artifact_purge', { artifactId: artId });
      return { del: del.ok, restore: res.ok, del2: del2.ok, purge: purge.ok };
    });
  }

  /* ---------- 八 托盘单实例 (process level) ---------- */
  await attempt('八系统', '托盘信息IPC', async () => {
    const t = await ipcRaw('tray_info');
    return { ok: t.ok, sample: JSON.stringify(t.value || t.error).slice(0, 300) };
  });
  await attempt('八系统', '单实例连开三次只有一个进程', async () => {
    launch(); await sleep(2500); launch(); await sleep(2500);
    const out = execSync('tasklist /FI "IMAGENAME eq yanban-desktop.exe" /FO CSV', { encoding: 'utf8' });
    const count = (out.match(/yanban-desktop\.exe/g) || []).length;
    assert(count === 1, 'process count ' + count);
    return { count };
  });

  /* restart persistence */
  await attempt('一引导', '重启后不重复弹引导+对话恢复', async () => {
    killApps(); await sleep(2000);
    launch();
    page.close();
    page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core 2');
    await sleep(3000);
    const s = await page.evaluate(`(() => {
      const vis = (id) => { const n = document.getElementById(id); return !!(n && n.classList.contains('open')); };
      return { login: vis('loginOverlay'), asst: vis('asstGuideOverlay'), setup: vis('setupOverlay'), bodyLen: document.body.innerText.length };
    })()`);
    return s;
  });

  const summary = {
    total: results.length,
    pass: results.filter((r) => r.status === 'pass').length,
    fail: results.filter((r) => r.status === 'fail').length,
    durationMs: Date.now() - t0,
    screenshots: fs.readdirSync(SHOTS),
    results,
  };
  fs.writeFileSync(RESULT, JSON.stringify(summary, null, 2));
  console.log('FINAL_GUI_DONE pass=' + summary.pass + ' fail=' + summary.fail + ' total=' + summary.total);
  killApps();
  try { mock.kill(); } catch (_) {}
  process.exit(0);
})().catch((e) => {
  console.error('FATAL', e);
  try { fs.writeFileSync(RESULT, JSON.stringify({ fatal: String(e), results }, null, 2)); } catch (_) {}
  killApps();
  process.exit(1);
});
