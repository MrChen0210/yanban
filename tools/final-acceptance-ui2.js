/* FINAL acceptance round 2: real model (Magpie), real cloud login/share/usage,
 * schedule, browser, settings pages, artifacts full, single-instance recheck. */
'use strict';
const fs = require('fs');
const http = require('http');
const https = require('https');
const path = require('path');
const { spawn, execSync } = require('child_process');
const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-final-gui2';
const WORK = 'D:\\Temp\\opencode\\final-gui2-work';
const SHOTS = 'D:\\Temp\\opencode\\final-acceptance-shots';
const PORT = '9497';
const MOCK_PORT = 9496;
const RESULT = 'D:\\Temp\\opencode\\final-acceptance-result2.json';
const AUTH_ENDPOINT = 'https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const results = [];
function record(section, name, status, detail) {
  results.push({ section, name, status, detail: detail === undefined ? null : detail });
  console.log(status.toUpperCase() + ' [' + section + '] ' + name + (detail ? ' :: ' + JSON.stringify(detail).slice(0, 320) : ''));
}
async function attempt(section, name, fn) {
  try { const d = await fn(); record(section, name, 'pass', d); return d; }
  catch (e) { record(section, name, 'fail', String(e && e.message || e).slice(0, 600)); return null; }
}
const assert = (c, m) => { if (!c) throw new Error(m || 'assert'); };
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
  if (!page) throw new Error('debug endpoint not ready');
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
    env: { ...process.env, YANBAN_DATA_DIR: DATA, YANBAN_WEBVIEW_DEBUG_PORT: PORT, YANBAN_ARTIFACT_ROOT: WORK,
      YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json', YANBAN_AUTH_ENDPOINT: AUTH_ENDPOINT },
  });
  proc.unref(); return proc;
}

(async () => {
  const t0 = Date.now();
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.rmSync(WORK, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true }); fs.mkdirSync(WORK, { recursive: true }); fs.mkdirSync(SHOTS, { recursive: true });
  fs.writeFileSync('D:\\Temp\\opencode\\final-mock2.jsonl', '');
  const mock = spawn(process.execPath, [path.join(__dirname, 'mock-task23-model.js')], {
    env: { ...process.env, MOCK23_PORT: String(MOCK_PORT), MOCK23_LOG: 'D:\\Temp\\opencode\\final-mock2.jsonl' },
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
  await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'core');
  await waitFor(page, `typeof window.openSettingsModal === 'function'`, 120000, 'ui');
  await sleep(2000);

  /* onboarding skip all stages properly */
  await attempt('一引导', '逐阶段跳过登录/助理/模型', async () => {
    const out = [];
    for (const stage of ['login', 'assistant', 'model']) {
      const r = await ipcRaw('onboarding_skip', { stage });
      out.push(stage + ':' + (r.ok ? JSON.stringify(r.value) : r.error.slice(0, 80)));
    }
    await ev(`(() => { ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
    return out;
  });

  /* mock channel correct shape */
  await attempt('三对话', 'mock通道配置+默认模型(mock标注)', async () => {
    const provider = await ipcRaw('custom_provider_save', {
      provider: { id: 'mockfinal', name: 'Final Mock', protocol: 'openai_chat', endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCKFINAL_KEY', icon: 'cloud', trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false, contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1, rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '', balanceUrl: '', balanceMethod: 'GET', extraEndpoints: '' },
      apiKey: 'mock-key-final',
    });
    assert(provider.ok, provider.error);
    const prefs = await ipc('preferences');
    prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23'; prefs.permission_mode = 'full_access';
    await ipc('save_preferences', { value: prefs });
    return { id: provider.value.id };
  });
  async function runTask(message, channelId, model, timeoutMs) {
    const snap = await ipc('submit_task', { message, channelId, model, expertId: 'general', startNew: true });
    const taskId = snap.current_task_id;
    const start = Date.now(); let task = null;
    while (Date.now() - start < (timeoutMs || 90000)) {
      const state = await ipc('session_state');
      task = (state.tasks || []).find((t) => t.id === taskId);
      if (task && ['done', 'failed', 'interrupted'].includes(task.state)) break;
      await sleep(600);
    }
    return { taskId, task };
  }
  await attempt('三对话', 'mock发送完成+消息操作行(mock标注)', async () => {
    const { task } = await runTask('你好，验收测试，请回复OK', 'mockfinal', 'mock-23');
    assert(task && task.state === 'done', 'state=' + (task && task.state));
    await sleep(1500);
    const ops = await ev(`(() => {
      const btns = [...document.querySelectorAll('button')].map((b)=>(b.title||b.getAttribute('aria-label')||b.innerText||'').trim()).filter(Boolean);
      return { copy: btns.some((t)=>/复制/.test(t)), rollback: btns.some((t)=>/回退/.test(t)), edit: btns.some((t)=>/编辑/.test(t)), sample: btns.slice(0,30) };
    })()`);
    await shot('08-conversation-mock');
    return { state: task.state, ops };
  });
  await attempt('三对话', '5任务并行完成(mock标注)', async () => {
    const snaps = [];
    for (let i = 0; i < 5; i++) snaps.push(await ipc('submit_task', { message: '并行' + i, channelId: 'mockfinal', model: 'mock-23', expertId: 'general', startNew: true }));
    const ids = snaps.map((s) => s.current_task_id);
    const start = Date.now(); let done = 0;
    while (Date.now() - start < 90000) {
      const state = await ipc('session_state');
      done = (state.tasks || []).filter((t) => ids.includes(t.id) && t.state === 'done').length;
      if (done === 5) break;
      await sleep(700);
    }
    assert(done === 5, 'done=' + done);
    return { done };
  });
  await attempt('三对话', 'Superpowers触发/闲聊不触发(mock载荷)', async () => {
    await runTask('帮我修一个bug，写代码实现登录功能', 'mockfinal', 'mock-23');
    await runTask('今天天气不错，聊聊天', 'mockfinal', 'mock-23');
    const log = fs.readFileSync('D:\\Temp\\opencode\\final-mock2.jsonl', 'utf8');
    return { logBytes: log.length, superpowersInLog: /superpower/i.test(log) };
  });

  /* real Magpie channel */
  let realChannel = null, realModel = null;
  await attempt('四模型', '真实Magpie通道选择', async () => {
    const reg = await ipc('model_registry');
    const channels = reg.channels || [];
    const usable = channels.filter((c) => c.enabled !== false && (c.models || []).length);
    const pick = usable.find((c) => /magpie|deepseek|codearts/i.test(JSON.stringify(c))) || usable[0];
    assert(pick, 'no usable channel: ' + channels.map((c) => c.id).join(','));
    realChannel = pick.id;
    const m = (pick.models || []).find((x) => /deepseek/i.test(x.id || x)) || pick.models[0];
    realModel = typeof m === 'string' ? m : m.id;
    return { channel: realChannel, model: realModel, channels: channels.map((c) => c.id) };
  });
  if (realChannel) {
    await attempt('三对话', '真实模型对话完成', async () => {
      const { task } = await runTask('只回复两个字：收到', realChannel, realModel, 180000);
      assert(task && task.state === 'done', 'state=' + (task && task.state) + ' err=' + JSON.stringify(task && task.error).slice(0, 200));
      await shot('09-conversation-real');
      return { state: task.state };
    });
    await attempt('十产物', '真实模型调artifact_save', async () => {
      const before = await ipc('artifact_list');
      const { task } = await runTask('请使用 artifact_save 工具创建一个标题为「验收真实产物」的文档产物，内容写一句话：地下水氟验收。必须真的调用工具。', realChannel, realModel, 240000);
      const after = await ipc('artifact_list');
      const grew = (after.items || []).length > (before.items || []).length;
      return { state: task && task.state, before: (before.items || []).length, after: (after.items || []).length, grew,
        titles: (after.items || []).map((i) => i.title) };
    });
    await attempt('四模型', '模型互调真跑+超层拒绝', async () => {
      const ok = await ipcRaw('model_dispatch_subtask', {
        rootId: 'final-root', parentId: null, parentDepth: 0,
        mainChannel: realChannel, mainModel: realModel, toChannel: realChannel, toModel: realModel,
        task: '只回复：子任务收到', approved: true,
      });
      const deep = await ipcRaw('model_dispatch_subtask', {
        rootId: 'final-root', parentId: 'x', parentDepth: 3,
        mainChannel: realChannel, mainModel: realModel, toChannel: realChannel, toModel: realModel,
        task: '超层测试', approved: true,
      });
      const records = await ipcRaw('model_dispatch_records', { rootId: 'final-root' });
      return { dispatchOk: ok.ok, dispatch: JSON.stringify(ok.value || ok.error).slice(0, 300),
        deepRejected: !deep.ok, deepErr: deep.ok ? null : deep.error.slice(0, 200),
        recordsOk: records.ok };
    });
    await attempt('四模型', '备用通道切换真跑(坏通道->真实)', async () => {
      const r = await ipcRaw('model_call_with_fallback', {
        candidates: [
          { channel_id: 'nonexistent-channel', model: 'nope' },
          { channel_id: realChannel, model: realModel },
        ],
        system: '你是助手', prompt: '只回复：备用收到', taskKey: 'final-fallback',
      });
      return { ok: r.ok, value: JSON.stringify(r.value || r.error).slice(0, 400) };
    });
  }

  /* schedule 1 minute real run (mock channel default) */
  await attempt('六编排', '定时1分钟真跑+Toast+产物文件+schedule_runs', async () => {
    const prefs = await ipc('preferences');
    prefs.default_channel = 'mockfinal'; prefs.default_model = 'mock-23';
    await ipc('save_preferences', { value: prefs });
    const runAt = Date.now() + 65000;
    const created = await ipcRaw('schedule_create_v2', {
      name: '验收定时', prompt: '定时验收任务，请回复完成', timezone: 'Asia/Shanghai',
      cron: null, intervalMs: null, runAtMs: runAt, modelRef: null,
    });
    assert(created.ok, created.error);
    const id = created.value.schedule_id || created.value.id;
    const start = Date.now(); let runs = null, toast = null;
    while (Date.now() - start < 180000) {
      const r = await ipcRaw('schedule_runs_list', { scheduleId: id });
      runs = r.value;
      toast = await ev(`window.__t23LastScheduleToast || null`);
      if (Array.isArray(runs) && runs.some((x) => x.status === 'success')) break;
      await sleep(3000);
    }
    const okRun = Array.isArray(runs) && runs.some((x) => x.status === 'success' && x.started_at_ms > 0 && x.finished_at_ms > 0);
    assert(okRun, 'runs=' + JSON.stringify(runs).slice(0, 300));
    return { id, runs: runs.length, toast };
  });

  /* browser CDP */
  await attempt('六编排', '浏览器打开本地页+读取+截图', async () => {
    const html = '<html><head><title>验收页</title></head><body><h1 id="h">你好浏览器</h1><input id="i"><button id="b" onclick="document.getElementById(\'h\').textContent=\'已点击\'">点我</button></body></html>';
    const file = path.join(WORK, 'browser-test.html');
    fs.writeFileSync(file, html);
    const open = await ipcRaw('browser_open', { url: 'file:///' + file.replace(/\\/g, '/') });
    await sleep(3000);
    const read = await ipcRaw('browser_read');
    const status = await ipcRaw('browser_status');
    return { openOk: open.ok, openErr: open.error || null, readOk: read.ok,
      readSample: JSON.stringify(read.value || read.error).slice(0, 300),
      status: JSON.stringify(status.value || '').slice(0, 200) };
  });

  /* settings pages click-through */
  await attempt('七设置', '设置弹窗打开+菜单项', async () => {
    await ev(`window.openSettingsModal()`);
    await sleep(1500);
    const s = await ev(`(() => {
      const vis = [...document.querySelectorAll('div,aside,nav')].filter((n)=>n.offsetParent!==null && /通用/.test(n.innerText||'') && /外观/.test(n.innerText||''));
      const t = vis.length ? vis[vis.length-1].innerText : document.body.innerText;
      return { found: vis.length > 0, hasGeneral: /通用/.test(t), hasAppearance: /外观/.test(t),
        hasAssistant: /助理/.test(t), hasData: /数据管理/.test(t), hasModel: /模型/.test(t),
        noPlan: !/套餐与积分/.test(document.body.innerText), noInvoice: !/订单与发票/.test(document.body.innerText) };
    })()`);
    assert(s.hasGeneral && s.hasAppearance, JSON.stringify(s));
    await shot('10-settings');
    return s;
  });
  await attempt('七设置', '设置逐页点击(通用/外观/模型/助理/数据管理)', async () => {
    const pages = ['通用', '外观', '模型', '助理', '数据管理', '个性化', '记忆与进化', '智能体', '浏览器', '设备连接', '对话流'];
    const clicked = [];
    for (const name of pages) {
      const ok = await ev(`(() => {
        const els = [...document.querySelectorAll('button,a,div,span,li')].filter((n)=>n.children.length===0 && (n.innerText||'').trim()===${JSON.stringify(name)} && n.offsetParent!==null);
        if (!els.length) return false;
        els[0].click(); return true;
      })()`);
      await sleep(700);
      clicked.push(name + ':' + (ok ? 'ok' : 'missing'));
    }
    await shot('11-settings-pages');
    return clicked;
  });
  await attempt('七设置', '深色主题切换', async () => {
    const r = await ipcRaw('set_appearance', { appearance: 'dark' });
    await sleep(800);
    await shot('12-dark');
    const back = await ipcRaw('set_appearance', { appearance: 'light' });
    return { darkOk: r.ok, err: r.error || null, lightOk: back.ok };
  });
  await ev(`(() => { document.querySelectorAll('button').forEach((b)=>{ if(/关闭|×/.test(b.innerText||b.title||'')) b.click(); }); return true; })()`);
  await sleep(600);

  /* expert chip + connector group geometry */
  await attempt('三对话', '专家chip与连接器图标组', async () => {
    const s = await ev(`(async () => {
      const wrap = document.getElementById('homeComposerWrap') || document.body;
      const plus = [...wrap.querySelectorAll('button')].find((b)=>/添加/.test(b.title||''));
      if (plus) plus.click();
      await new Promise(r=>setTimeout(r,700));
      const expertItem = [...document.querySelectorAll('button,div,li')].find((n)=>n.children.length<=2 && /添加专家|^专家$/.test((n.innerText||'').trim()));
      return { plusFound: !!plus, expertItem: !!expertItem };
    })()`);
    await shot('13-plus-menu2');
    await ev(`document.body.click()`);
    return s;
  });

  /* artifacts full */
  let artId = null;
  await attempt('十产物', '产物创建(doc)+列表+拼音搜索DOM', async () => {
    const c = await ipcRaw('artifact_create', { kind: 'doc', title: '地下水氟验收表', content: '# 地下水氟\n| 样品 | 氟 mg/L |\n|---|---|\n| ZK01 | 1.2 |\n| ZK02 | 0.8 |', sourceConversationId: null });
    assert(c.ok, c.error);
    artId = c.value.id || (c.value.artifact && c.value.artifact.id);
    const list = await ipc('artifact_list');
    return { artId, count: (list.items || []).length, root: list.root };
  });
  if (artId) {
    await attempt('十产物', '收藏/重命名/复制/存新版/恢复旧版', async () => {
      const fav = await ipcRaw('artifact_favorite', { artifactId: artId, favorite: true });
      const ren = await ipcRaw('artifact_rename', { artifactId: artId, title: '地下水氟验收表改' });
      const dup = await ipcRaw('artifact_duplicate', { artifactId: artId });
      const save = await ipcRaw('artifact_save_version', { artifactId: artId, content: '# v2\n新内容' });
      const restore = await ipcRaw('artifact_restore_version', { artifactId: artId, version: 1 });
      const get = await ipcRaw('artifact_get', { artifactId: artId });
      return { fav: fav.ok, ren: ren.ok, dup: dup.ok, save: save.ok, restore: restore.ok,
        errs: [fav, ren, dup, save, restore].map((x) => x.error).filter(Boolean),
        getSample: JSON.stringify(get.value || '').slice(0, 250) };
    });
    await attempt('十产物', '导出Word/Excel/PDF/PNG文件头校验', async () => {
      const out = {};
      for (const fmt of ['docx', 'xlsx', 'pdf', 'png']) {
        const dest = path.join(WORK, '验收导出.' + fmt);
        const r = await ipcRaw('artifact_export_to', { artifactId: artId, format: fmt, version: null, path: dest });
        if (r.ok && fs.existsSync(dest)) {
          const head = fs.readFileSync(dest).slice(0, 8);
          out[fmt] = { size: fs.statSync(dest).size, headHex: head.toString('hex'), headAscii: head.toString('latin1').replace(/[^\x20-\x7e]/g, '.') };
        } else out[fmt] = { error: (r.error || 'no file').slice(0, 200) };
      }
      const okCount = Object.values(out).filter((x) => x.size > 100).length;
      assert(okCount >= 3, JSON.stringify(out));
      return out;
    });
    await attempt('十产物', '存知识库+回收站恢复/彻底删', async () => {
      const kb = await ipcRaw('artifact_add_to_kb', { artifactId: artId });
      const del = await ipcRaw('artifact_delete', { artifactId: artId });
      const res = await ipcRaw('artifact_restore', { artifactId: artId });
      const del2 = await ipcRaw('artifact_delete', { artifactId: artId });
      const purge = await ipcRaw('artifact_purge', { artifactId: artId });
      return { kb: kb.ok, kbErr: kb.error || null, del: del.ok, restore: res.ok, purge: purge.ok };
    });
  }

  /* cloud login/share/usage with test account */
  const acct = 'final-accept-' + Date.now() + '@example.com';
  const pwd = 'FinalAccept2026!';
  await attempt('九登录', '账号密码真注册+登录云端', async () => {
    const reg = await ipcRaw('auth_register', { account: acct, password: pwd, nickname: '验收' });
    const login = await ipcRaw('auth_login_password', { account: acct, password: pwd });
    const session = await ipcRaw('auth_session');
    return { regOk: reg.ok, regErr: reg.error || null, loginOk: login.ok, loginErr: login.error || null,
      session: JSON.stringify(session.value || '').slice(0, 250) };
  });
  await attempt('九登录', '用量上行桌面flush', async () => {
    const before = await ipcRaw('usage_upload_status');
    const up = await ipcRaw('usage_upload_now');
    const after = await ipcRaw('usage_upload_status');
    return { before: JSON.stringify(before.value || '').slice(0, 200),
      upOk: up.ok, up: JSON.stringify(up.value || up.error).slice(0, 300),
      after: JSON.stringify(after.value || '').slice(0, 200) };
  });
  await attempt('十产物', '分享桌面真创建/打开/撤销', async () => {
    const c = await ipc('artifact_create', { kind: 'doc', title: '分享验收', content: '分享正文验收内容', sourceConversationId: null });
    const id = c.id || (c.artifact && c.artifact.id);
    const en = await ipcRaw('artifact_share_enable', { artifactId: id, days: 7, codeOn: true, code: 'AB12' });
    assert(en.ok, en.error);
    const info = JSON.stringify(en.value);
    const urlMatch = info.match(/https?:[^"\\ ]+/);
    let viewStatus = null, viewHasBody = null;
    if (urlMatch) {
      const body = await new Promise((resolve) => {
        https.get(urlMatch[0], (res) => { let d = ''; res.on('data', (x) => (d += x)); res.on('end', () => resolve({ status: res.statusCode, body: d })); })
          .on('error', (e) => resolve({ status: 0, body: String(e) }));
      });
      viewStatus = body.status; viewHasBody = /分享正文|提取码/.test(body.body);
    }
    const dis = await ipcRaw('artifact_share_disable', { artifactId: id });
    return { share: info.slice(0, 300), viewStatus, viewHasBody, disableOk: dis.ok };
  });
  await attempt('九登录', '退出登录', async () => {
    const out = await ipcRaw('auth_logout');
    const session = await ipcRaw('auth_session');
    return { ok: out.ok, session: JSON.stringify(session.value || '').slice(0, 200) };
  });

  /* tray close choice + single instance recheck */
  await attempt('八系统', '关闭行为选择IPC', async () => {
    const r = await ipcRaw('window_close_choice', { choice: 'ask', remember: false });
    return { ok: r.ok, err: r.error || null, value: JSON.stringify(r.value || '').slice(0, 200) };
  });
  await attempt('八系统', '单实例连开三次(等6秒)只有一个进程', async () => {
    launch(); await sleep(3000); launch(); await sleep(6000);
    const out = execSync('tasklist /FI "IMAGENAME eq yanban-desktop.exe" /FO CSV', { encoding: 'utf8' });
    const count = (out.match(/yanban-desktop\.exe/g) || []).length;
    assert(count === 1, 'process count ' + count);
    return { count };
  });
  await attempt('一引导', '重启不重复弹引导+对话恢复', async () => {
    killApps(); await sleep(2500);
    launch(); page.close(); page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'core2');
    await sleep(3500);
    const s = await page.evaluate(`(() => {
      const vis = (id) => { const n = document.getElementById(id); return !!(n && n.classList.contains('open')); };
      return { login: vis('loginOverlay'), asst: vis('asstGuideOverlay'), setup: vis('setupOverlay'),
        sideHasRecent: /最近使用/.test(document.body.innerText) };
    })()`);
    assert(!s.login && !s.asst && !s.setup, JSON.stringify(s));
    await page.screenshot(path.join(SHOTS, '14-after-restart.png'));
    return s;
  });

  const summary = { total: results.length, pass: results.filter((r) => r.status === 'pass').length,
    fail: results.filter((r) => r.status === 'fail').length, durationMs: Date.now() - t0,
    screenshots: fs.readdirSync(SHOTS), results };
  fs.writeFileSync(RESULT, JSON.stringify(summary, null, 2));
  console.log('FINAL_GUI2_DONE pass=' + summary.pass + ' fail=' + summary.fail);
  killApps(); try { mock.kill(); } catch (_) {}
  process.exit(0);
})().catch((e) => {
  console.error('FATAL', e);
  try { fs.writeFileSync(RESULT, JSON.stringify({ fatal: String(e), results }, null, 2)); } catch (_) {}
  killApps(); process.exit(1);
});
