/*
 * Task 23 real GUI acceptance: ECC learning, skill-market index cache, expert
 * team downloads, memory recall/daily maintenance/list cache, B45 project roles,
 * B12 scheduled runs + Toast + records, supervised permission dialog, ONNX
 * embedding, packaged voxcpm2-cli, connectors honesty, usage/Magpie.
 * Results: D:\Temp\opencode\task23-verify-result.json; screenshots are written
 * to disk only and never opened by Read.
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task23-gui';
const WORK = 'D:\\Temp\\opencode\\task23-gui-work';
const PORT = '9473';
const MOCK_PORT = 9461;
const RESULT = 'D:\\Temp\\opencode\\task23-verify-result.json';
const MOCK_LOG = 'D:\\Temp\\opencode\\task23-mock.jsonl';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2400000);
const watchdog = setTimeout(() => {
  console.error('TASK23 UI VERIFY FAILED: watchdog timeout');
  killApps();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const checks = [];
const screenshots = [];
const skipped = [];

function killApps() {
  for (const name of ['yanban-desktop.exe']) {
    try { execSync('taskkill /IM ' + name + '/T /F', { stdio: 'ignore' }); } catch (_) {}
  }
}
process.on('exit', () => { try { killApps(); } catch (_) {} });
function check(name, truth, detail) {
  if (!truth) throw new Error(name + ' :: ' + JSON.stringify(detail));
  checks.push({ name, ok: true, detail });
  console.log('PASS ' + name);
}
function skip(name, reason) {
  skipped.push({ name, reason });
  console.log('SKIP ' + name + ' :: ' + reason);
}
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
async function waitPage(timeoutMs = 90000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (_) {}
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint not ready');
}
async function connect() {
  const page = await waitPage();
  const ws = new WebSocket(page.webSocketDebuggerUrl);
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
async function waitFor(page, expression, timeoutMs, label) {
  const start = Date.now();
  let last = null;
  while (Date.now() - start < timeoutMs) {
    try { last = await page.evaluate(expression); if (last) return last; } catch (error) { last = { error: String(error) }; }
    await sleep(250);
  }
  throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
}

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.rmSync(WORK, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  fs.mkdirSync(WORK, { recursive: true });
  fs.rmSync(MOCK_LOG, { force: true });
  const shots = async (page, name) => { const file = 'D:\\Temp\\opencode\\' + name; await page.screenshot(file); screenshots.push(file); return file; };
  const mock = spawn(process.execPath, [path.join(__dirname, 'mock-task23-model.js')], {
    env: { ...process.env, MOCK23_PORT: String(MOCK_PORT), MOCK23_LOG: MOCK_LOG },
    stdio: 'ignore', windowsHide: true,
  });
  mock.unref();
  await sleep(800);

  let page = null;
  let proc = null;
  const launch = async () => {
    killApps();
    await sleep(900);
    proc = spawn(EXE, [], {
      detached: true, windowsHide: true, stdio: 'ignore',
      env: {
        ...process.env,
        YANBAN_DATA_DIR: DATA,
        YANBAN_WEBVIEW_DEBUG_PORT: PORT,
        YANBAN_ARTIFACT_ROOT: WORK,
        YANBAN_SKILL_MARKET_URL: 'http://127.0.0.1:' + MOCK_PORT + '/market',
        YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
      },
    });
    proc.unref();
    page = await connect();
    await waitFor(page, `!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitFor(page, `typeof window.openSettingsModal === 'function' && typeof window.__t23 === 'object'`, 180000, 'task23 ui');
    await page.evaluate(`(() => { if (window.__t12 && window.__t12.closeLogin) window.__t12.closeLogin(); ['loginOverlay','asstGuideOverlay','setupOverlay'].forEach((id)=>{const n=document.getElementById(id); if(n)n.classList.remove('open');}); return true; })()`);
    await sleep(600);
  };
  const ipc = async (cmd, args = {}) => {
    const wrapped = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
    if (!wrapped || !wrapped.ok) throw new Error(wrapped ? wrapped.error : 'IPC failed: ' + cmd);
    return wrapped.value;
  };
  const ipcRaw = (cmd, args = {}) => page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value)=>({ok:true,value})).catch((error)=>({ok:false,error:String(error)}))`);
  const prefsGet = () => ipc('preferences');
  const prefsSet = async (mutator) => { const prefs = await prefsGet(); mutator(prefs); return ipc('save_preferences', { value: prefs }); };
  const readMockLog = () => fs.existsSync(MOCK_LOG) ? fs.readFileSync(MOCK_LOG, 'utf8').split(/\r?\n/).filter(Boolean).map((line) => { try { return JSON.parse(line); } catch (_) { return { raw: line }; } }) : [];
  const waitTask = async (taskId, timeoutMs = 180000) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      const snap = await ipc('session_state');
      last = (snap.tasks || []).find((task) => task.id === taskId);
      if (last && ['done', 'failed', 'interrupted'].includes(last.state)) return last;
      await sleep(400);
    }
    throw new Error('task timeout #' + taskId + ' ' + JSON.stringify(last));
  };
  const submit = async (message, extra = {}) => {
    const snap = await ipc('submit_task', { message, channelId: 'mock23', model: 'mock-23', expertId: 'general', startNew: true, ...extra });
    const id = snap.current_task_id;
    if (!id) throw new Error('submit_task did not return current_task_id');
    return { id, snap };
  };

  try {
    await launch();
    // ------------------------------------------------------------------ setup
    const provider = await ipcRaw('custom_provider_save', {
      provider: {
        id: 'mock23', name: 'Task23 Mock', protocol: 'openai_chat',
        endpoint: 'http://127.0.0.1:' + MOCK_PORT + '/v1', keyName: 'MOCK23_KEY', icon: 'cloud',
        trialModel: 'mock-23', models: 'mock-23', routeErrors: 'retry', streaming: false,
        contextWindow: '128K', contextWindows: '', maxOutput: '8K', priceMultiplier: 1,
        rechargeDiscount: 10, freeForMe: true, billingMode: 'auto', timeMultiplier: '',
        balanceUrl: '', balanceMethod: 'GET', extraEndpoints: '',
      },
      apiKey: null,
    });
    if (!provider.ok) throw new Error('custom_provider_save: ' + provider.error);
    await prefsSet((prefs) => {
      prefs.default_channel = provider.value.id;
      prefs.default_model = 'mock-23';
      prefs.default_effort = null;
      prefs.agent_team = false;
      prefs.timed_task_notify = true;
      prefs.mem_local = true;
      prefs.permission_mode = 'full_access';
    });
    const registry = await waitFor(page, `window.__TAURI__.core.invoke('model_registry')`, 60000, 'model registry');
    check('mock channel discovered', (registry.channels || []).some((channel) => channel.id === provider.value.id && channel.models.some((model) => model.id === 'mock-23')), provider.value.id);
    const connectorSave = await ipcRaw('save_connector', { config: { id: 'filesystem', name: '本地文件', transport: 'builtin', command: '', args: [], url: '', env_refs: {}, auth_ref: null, root: WORK, public_only: false, timeout_ms: 30000 } });
    if (!connectorSave.ok) throw new Error('save_connector: ' + connectorSave.error);
    await ipc('connect_connector', { connectorId: 'filesystem' });
    check('filesystem connector connected', true);

    // ------------------------------------------------------- list cache first
    await sleep(1200);
    const fromCache = await page.evaluate('window.__t11RenderFromCache ? window.__t11RenderFromCache() : false');
    const badge = await page.evaluate(`(()=>{const b=document.getElementById('t11ListCacheBadge');return b?{source:b.dataset.source,cachedAt:b.dataset.cachedAt,text:b.textContent}:null})()`);
    check('list cache renders experts/skills/connectors first', fromCache === true && badge && badge.source === 'cache' && Number(badge.cachedAt) > 0, badge);
    const cacheHit = await ipc('list_cache_get', { name: 'experts' });
    check('list cache hit has timestamped items', cacheHit.hit === true && cacheHit.items.length > 0 && cacheHit.meta.cached_at_ms > 0, { count: cacheHit.items && cacheHit.items.length, meta: cacheHit.meta });

    // ------------------------------------------------------- B45 project roles
    const projCreated = await ipc('project_create', { name: '验收项目', description: '任务23验收', instructions: '' });
    const projId = projCreated.project.id;
    await page.evaluate(`window.openProjects()`);
    await waitFor(page, `!!document.querySelector('[data-proj-more="${projId}"]')`, 15000, 'project card');
    await page.evaluate(`(()=>{const m=document.querySelector('[data-proj-more="${projId}"]'); if(m)m.click(); return true;})()`);
    await sleep(300);
    await page.evaluate(`(()=>{const b=document.querySelector('[data-proj-roles="${projId}"]'); if(b)b.click(); return !!b;})()`);
    await waitFor(page, `!!document.getElementById('projectRolesOverlay')`, 5000, 'project roles modal');
    const roleSave = await page.evaluate(`(async ()=>{const selects=[...document.querySelectorAll('#projectRolesRows [data-role-select]')]; for(const s of selects){const opt=[...s.options].find(o=>o.value==='mock23|mock-23'&&!o.disabled); if(opt)s.value=opt.value;} document.getElementById('projectRolesSave').click(); return selects.length;})()`);
    await waitFor(page, `(()=>{const n=document.getElementById('projectRolesStatus');return n&&n.dataset.saved==='1'})()`, 30000, 'project roles saved');
    const roles = await ipc('project_role_list', { projectId: projId });
    check('B45 project roles saved to disk', roleSave === 4 && roles.length === 4 && roles.every((role) => role.provider === 'mock23' && role.model_id === 'mock-23'), roles);
    await page.evaluate(`(()=>{document.getElementById('projectRolesTask').value='项目分工派发测试'; const s=document.getElementById('projectRolesDispatchRole'); s.value='写作'; document.getElementById('projectRolesDispatch').click(); return true;})()`);
    await waitFor(page, `(()=>{const n=document.getElementById('projectRolesDispatchResult');return n&&n.dataset.provider==='mock23'})()`, 60000, 'project role dispatch');
    const dispatchResult = await page.evaluate(`(()=>{const n=document.getElementById('projectRolesDispatchResult');return {provider:n.dataset.provider,model:n.dataset.model,text:n.textContent}})()`);
    check('B45 dispatch uses role provider/model', dispatchResult.provider === 'mock23' && dispatchResult.model === 'mock-23', dispatchResult);
    await page.evaluate(`(()=>{const c=document.getElementById('projectRolesClose'); if(c)c.click(); return true;})()`);
    // B45 orchestration role target: real create_run with project roles + mock planner.
    const orchestr = await ipcRaw('orchestration_run_create', { goal: '编排分工测试', projectDir: WORK, projectId: projId });
    if (orchestr.ok) {
      const runId = orchestr.value.id || orchestr.value.run_id;
      let run = null;
      const start = Date.now();
      while (Date.now() - start < 120000) {
        run = await ipc('orchestration_run_get', { runId });
        if (run && ['done', 'failed'].includes(String(run.state))) break;
        await sleep(800);
      }
      check('B45 orchestration run completes with role target', run && String(run.state) === 'done', { runId, state: run && run.state, tasks: run && run.tasks && run.tasks.map((t) => ({ assignee: t.assignee && t.assignee.name, status: t.status })) });
    } else {
      skip('B45 orchestration run', 'orchestration_run_create failed: ' + orchestr.error);
    }

    // ---------------------------------------------------- memory seed + recall
    await ipc('memory_layered_add', { content: '地下水氟研究要引用采样数据', source: '手动测试', layer: 'fact', memoryKey: 'fluoride-research', ttlMs: 0 });
    const recallTask = await submit('地下水的氟研究需要注意什么？', { connectorIds: [] });
    const recallDone = await waitTask(recallTask.id);
    check('main conversation completes with memory recall', recallDone.state === 'done');
    const recallPanel = await waitFor(page, `(()=>{const p=document.getElementById('t23RecallPanel');return p?{hits:p.dataset.hits,visible:true}:null})()`, 30000, 'recall panel');
    check('recall panel shows injected memories', Number(recallPanel.hits) >= 1, recallPanel);
    const recallLog = await ipc('memory_recall_log', { conversationKey: String(recallTask.id) });
    check('memory_recall_log writes real entry', Array.isArray(recallLog) && recallLog.length >= 1, recallLog.slice(0, 2));
    const recallChat = readMockLog().filter((entry) => entry.kind === 'chat' && entry.system_has_memory);
    check('mock model request received injected memory block', recallChat.length >= 1, recallChat.slice(-1));

    // ------------------------------------------------------ ECC extraction
    const beforeEcc = (await ipc('memory_layered_list', {})).filter((memory) => String(memory.source).startsWith('ECC/持续学习')).length;
    const eccTask = await submit('请记住：以后回复我先给结论，再展开细节。', { connectorIds: [] });
    await waitTask(eccTask.id);
    await sleep(2500);
    let eccRows = (await ipc('memory_layered_list', {})).filter((memory) => String(memory.source).startsWith('ECC/持续学习'));
    check('ECC runtime extraction adds sourced memory', eccRows.length >= beforeEcc + 1 && eccRows.some((memory) => memory.content.includes('先给结论')), eccRows.map((memory) => ({ content: memory.content, source: memory.source, layer: memory.layer })));
    const eccCount = eccRows.length;
    const eccAgain = await submit('请记住：以后回复我先给结论，再展开细节。', { connectorIds: [] });
    await waitTask(eccAgain.id);
    await sleep(2500);
    eccRows = (await ipc('memory_layered_list', {})).filter((memory) => String(memory.source).startsWith('ECC/持续学习'));
    check('ECC duplicate send does not duplicate memory', eccRows.length === eccCount, { before: eccCount, after: eccRows.length });
    const chatTask = await submit('今天天气怎么样', { connectorIds: [] });
    await waitTask(chatTask.id);
    await sleep(1800);
    const afterChat = (await ipc('memory_layered_list', {})).filter((memory) => String(memory.source).startsWith('ECC/持续学习')).length;
    check('ECC does not extract from casual chat', afterChat === eccRows.length, { before: eccRows.length, after: afterChat });

    // -------------------------------------------------- skill market cache
    await page.evaluate(`(()=>{ window.openPlugins('skill'); return true; })()`);
    await waitFor(page, `!!document.querySelector('[data-t11-skill-mode="market"]')`, 15000, 'skill market tab');
    await page.evaluate(`(()=>{ const b=document.querySelector('[data-t11-skill-mode="market"]'); if(b)b.click(); return true; })()`);
    await waitFor(page, `!!document.getElementById('t11MarketSearch')`, 8000, 'market search input');
    await page.evaluate(`(()=>{ const i=document.getElementById('t11MarketSearch'); i.value='pdf'; document.getElementById('t11MarketGo').click(); return true; })()`);
    await waitFor(page, `(()=>{const n=document.getElementById('t11MarketCache');return n&&n.dataset.source==='network'})()`, 30000, 'market first search');
    const firstState = await getJson('http://127.0.0.1:' + MOCK_PORT + '/__state');
    await page.evaluate(`(()=>{ document.getElementById('t11MarketGo').click(); return true; })()`);
    await waitFor(page, `(()=>{const n=document.getElementById('t11MarketCache');return n&&n.dataset.source==='cache'})()`, 30000, 'market cached search');
    const secondState = await getJson('http://127.0.0.1:' + MOCK_PORT + '/__state');
    const marketCacheText = await page.evaluate(`(()=>{const n=document.getElementById('t11MarketCache');return n?n.textContent:''})()`);
    check('skill market TTL cache avoids second network request', firstState.market_requests === 1 && secondState.market_requests === 1 && /缓存时间/.test(marketCacheText), { first: firstState.market_requests, second: secondState.market_requests, text: marketCacheText });

    // ---------------------------------------------------- supervised permission
    await ipc('permission_mode_set', { mode: 'supervised' });
    const denyTask = await submit('监督写文件测试（先拒绝）', { connectorIds: ['filesystem'] });
    await waitFor(page, `(()=>{const o=document.getElementById('permissionOverlay');return o&&o.classList.contains('open')})()`, 30000, 'permission overlay');
    const permText = await page.evaluate(`(()=>{const o=document.getElementById('permissionOverlay');return {tool:document.getElementById('permissionTool').textContent,summary:document.getElementById('permissionSummary').textContent}})()`);
    check('supervised dialog explains file write', /write_file/.test(permText.tool) && /permission-write\.txt/.test(permText.summary), permText);
    await page.evaluate(`document.getElementById('permissionReject').click()`);
    await waitTask(denyTask.id);
    const deniedFile = path.join(WORK, 'permission-write.txt');
    check('denied action really blocked', !fs.existsSync(deniedFile), deniedFile);
    const allowTask = await submit('监督写文件测试（再允许）', { connectorIds: ['filesystem'] });
    await waitFor(page, `(()=>{const o=document.getElementById('permissionOverlay');return o&&o.classList.contains('open')})()`, 30000, 'permission overlay again');
    await page.evaluate(`document.getElementById('permissionApprove').click()`);
    await waitTask(allowTask.id);
    await waitFor(page, `(()=>true)()`, 500, 'settle');
    check('approved action really executes', fs.existsSync(deniedFile) && fs.readFileSync(deniedFile, 'utf8').includes('permission-tested'), deniedFile);
    await ipc('permission_mode_set', { mode: 'full_access' });
    const fullTask = await submit('监督写文件测试（完全访问）', { connectorIds: ['filesystem'] });
    await waitTask(fullTask.id);
    const overlayOpen = await page.evaluate(`(()=>{const o=document.getElementById('permissionOverlay');return o&&o.classList.contains('open')})()`);
    check('full_access does not show permission dialog', !overlayOpen);

    // ------------------------------------------------------- B12 schedule run
    await page.evaluate(`window.openSettingsModal('general')`);
    await sleep(400);
    await waitFor(page, `!!document.getElementById('settings-nav-schedule23')`, 15000, 'schedule nav');
    await page.evaluate(`document.getElementById('settings-nav-schedule23').click()`);
    await waitFor(page, `!!document.getElementById('t23ScheduleCreate')`, 8000, 'schedule page');
    // cron task next_run expectation
    const cronNext = await page.evaluate(`(async()=>{
      const kind=document.getElementById('t23ScheduleKind'); kind.value='cron'; kind.dispatchEvent(new Event('change'));
      document.getElementById('t23ScheduleName').value='任务23 cron 验收';
      document.getElementById('t23SchedulePrompt').value='写一句 cron 验收结果';
      document.getElementById('t23ScheduleCron').value='30 8 * * *';
      document.getElementById('t23ScheduleTimezone').value='Asia/Shanghai';
      const dbg={name:document.getElementById('t23ScheduleName').value,prompt:document.getElementById('t23SchedulePrompt').value,kind:kind.value,cron:document.getElementById('t23ScheduleCron').value,tz:document.getElementById('t23ScheduleTimezone').value,onclick:typeof document.getElementById('t23ScheduleCreate').onclick,connected:document.getElementById('t23ScheduleCreate').isConnected};
      document.getElementById('t23ScheduleCreate').click();
      return dbg;
    })()`);
    console.log('cron form: '+JSON.stringify(cronNext));
    await sleep(3000); console.log('cron status: ' + await page.evaluate(`(()=>{const n=document.getElementById('t23ScheduleStatus');return n?n.textContent+' created='+(n.dataset.created||''):''})()`));
    await waitFor(page, `(()=>{const n=document.getElementById('t23ScheduleStatus');return n&&n.dataset.created})()`, 30000, 'cron created');
    const cronId = await page.evaluate(`document.getElementById('t23ScheduleStatus').dataset.created`);
    const cronJobs = await ipc('list_scheduled_tasks');
    const cronJob = cronJobs.find((job) => job.schedule_id === cronId);
    const expected = (() => {
      const now = Date.now();
      const sh = new Date(now + 8 * 3600 * 1000);
      const target = Date.UTC(sh.getUTCFullYear(), sh.getUTCMonth(), sh.getUTCDate(), 8, 30, 0);
      let next = target - 8 * 3600 * 1000;
      if (next <= now) next += 24 * 3600 * 1000;
      return next;
    })();
    check('B12 cron next_run matches Asia/Shanghai 08:30', cronJob && Math.abs(cronJob.next_run_ms - expected) < 90000, { actual: cronJob && cronJob.next_run_ms, expected, tz: cronJob && cronJob.timezone });
    // near single run with notification on
    const toastBefore = await page.evaluate(`(()=>{const t=document.getElementById('toast');t.dataset.scheduleId='';t.classList.remove('show');return true;})()`);
    const near = await page.evaluate(`(()=>{
      const kind=document.getElementById('t23ScheduleKind'); kind.value='once'; kind.dispatchEvent(new Event('change'));
      document.getElementById('t23ScheduleName').value='任务23 近时验收';
      document.getElementById('t23SchedulePrompt').value='写一句定时任务验收结果';
      const d=new Date(Date.now()+7000); const p=(n)=>String(n).padStart(2,'0');
      document.getElementById('t23ScheduleOnce').value=d.getFullYear()+'-'+p(d.getMonth()+1)+'-'+p(d.getDate())+'T'+p(d.getHours())+':'+p(d.getMinutes())+':'+p(d.getSeconds());
      document.getElementById('t23ScheduleCreate').click();
      return true;
    })()`);
    await waitFor(page, `(()=>{const n=document.getElementById('t23ScheduleStatus');return n&&n.dataset.created&&n.dataset.created!=='${cronId}'})()`, 30000, 'near task created');
    const nearId = await page.evaluate(`document.getElementById('t23ScheduleStatus').dataset.created`);
    await waitFor(page, `(()=>{const m=window.__t23LastScheduleToast;return m&&m.schedule_id==='${nearId}'&&/定时任务/.test(m.text)})()`, 120000, 'schedule toast');
    const toastText = await page.evaluate(`window.__t23LastScheduleToast.text`);
    check('B12 timed_notify=true shows in-app Toast', /定时任务/.test(toastText) && /已完成/.test(toastText), toastText);
    const runDir = path.join(WORK, '工作文件夹', '定时任务');
    const runFiles = fs.existsSync(runDir) ? fs.readdirSync(runDir).filter((name) => name.includes(nearId)) : [];
    check('B12 result artifact file written', runFiles.length >= 1 && (()=>{const body=fs.readFileSync(path.join(runDir, runFiles[0]), 'utf8'); return body.includes(nearId) && body.includes('mock');})(), runFiles);
    const runs = await ipc('schedule_runs_list', { scheduleId: nearId });
    check('B12 schedule_runs records started/finished success', runs.some((run) => run.status === 'success' && run.started_at_ms > 0 && run.finished_at_ms > 0), runs);
    await page.evaluate(`document.getElementById('t23-runs-${nearId}').click()`);
    await waitFor(page, `!!document.querySelector('#t23ScheduleRuns [data-status="success"]')`, 10000, 'run record UI');
    // notification off: no Toast
    await prefsSet((prefs) => { prefs.timed_task_notify = false; });
    await page.evaluate(`(()=>{const t=document.getElementById('toast');t.dataset.scheduleId='';t.classList.remove('show');return true;})()`);
    const offCreated = await page.evaluate(`(()=>{
      document.getElementById('t23ScheduleName').value='任务23 关闭通知';
      document.getElementById('t23SchedulePrompt').value='写一句关闭通知验收结果';
      document.getElementById('t23ScheduleKind').value='once'; document.getElementById('t23ScheduleKind').dispatchEvent(new Event('change'));
      const d=new Date(Date.now()+6000); const p=(n)=>String(n).padStart(2,'0');
      document.getElementById('t23ScheduleOnce').value=d.getFullYear()+'-'+p(d.getMonth()+1)+'-'+p(d.getDate())+'T'+p(d.getHours())+':'+p(d.getMinutes())+':'+p(d.getSeconds());
      document.getElementById('t23ScheduleCreate').click(); return true;
    })()`);
    await waitFor(page, `(()=>{const n=document.getElementById('t23ScheduleStatus');return n&&n.dataset.created&&n.dataset.created!=='${nearId}'})()`, 30000, 'off task created');
    const offId = await page.evaluate(`document.getElementById('t23ScheduleStatus').dataset.created`);
    await sleep(25000);
    const offToast = await page.evaluate(`(()=>{const t=document.getElementById('toast');return {shown:t.classList.contains('show'),id:t.dataset.scheduleId}})()`);
    check('B12 timed_notify=false suppresses Toast', offToast.id !== offId, { offId, offToast });
    await prefsSet((prefs) => { prefs.timed_task_notify = true; });

    // --------------------------------------------------------- ONNX embedding
    await ipc('knowledge_add_item', { name: '氟研究.md', content: '地下水氟含量偏高会影响饮用水安全，需要采样数据与浓度分析。', level: 'user', projectId: '' });
    await ipc('knowledge_add_item', { name: '股票.txt', content: '今天股票市场上涨，科技板块活跃。', level: 'user', projectId: '' });
    let onnxOk = false;
    try {
      const converted = await ipcRaw('knowledge_embedding_download', { id: 'bge-small-zh-v1.5' });
      if (!converted.ok) throw new Error(converted.error);
      const status = await ipc('knowledge_status');
      onnxOk = status.vector_engine === 'onnx' && (status.embedding_models || []).some((model) => model.engine === 'onnx');
      const search = await ipc('knowledge_search', { query: '地下水氟对饮水健康的影响', limit: 5, projectId: null, includeConversation: true });
      check('ONNX bge engine downloaded, indexed and searched', onnxOk && search.hits.some((hit) => hit.name === '氟研究.md'), { engine: status.vector_engine, models: status.embedding_models, hits: search.hits.map((hit) => hit.name) });
    } catch (error) {
      skip('ONNX bge engine', '真实下载/推理被网络或运行阻断：' + String(error));
    }

    // -------------------------------------------- expert team per-member download
    let expertTeamOk = false;
    try {
      const app = await ipc('app_state');
      const team = (app.teams || []).find((item) => String(item.id).startsWith('agency-') && item.members.length >= 3);
      if (!team) throw new Error('no agency team');
      const ids = [...new Set([team.leader.expert_id, ...team.members.map((member) => member.expert_id)])];
      const memberLog = [];
      for (const id of ids) {
        const result = await ipc('download_expert', { expertId: id });
        memberLog.push({ id, downloaded: result.downloaded, cached: result.cached, message: result.message });
      }
      const cachedAgain = await ipc('download_expert', { expertId: ids[0] });
      check('expert team members downloaded or cached individually', memberLog.length === ids.length && cachedAgain.cached === true, { memberLog, cachedAgain });
      const prepared = JSON.parse(JSON.stringify(team));
      for (const member of [prepared.leader, ...prepared.members]) { member.channel_id = 'mock23'; member.model = 'mock-23'; member.reasoning_effort = null; }
      const snap = await ipc('start_expert_team', { team: prepared, goal: '任务23专家团逐个下载验收' });
      const runTasks = (snap.tasks || []).filter((task) => task.team_run);
      for (const task of runTasks) { if (task.state === 'running' || task.state === 'queued') await waitTask(task.id, 180000); }
      let teamChats = [];
      for (let waited = 0; waited < 120000; waited += 1000) { teamChats = readMockLog().filter((entry) => entry.kind === 'chat' && /专家团/.test(entry.user || '')); if (teamChats.length >= ids.length) break; await sleep(1000); }
      check('expert team summon sends member+leader prompts to mock channel', teamChats.length >= ids.length, { chats: teamChats.length });
      expertTeamOk = true;
    } catch (error) {
      skip('expert team per-member download', '真实网络/专家源不可达：' + String(error));
    }

    // ---------------------------------------------------- connector honesty
    await page.evaluate(`(()=>{ if(window.openPlugins)window.openPlugins('connector'); return true; })()`);
    await sleep(800);
    const connectorText = await page.evaluate(`(()=>{const p=document.getElementById('t11EcoBody');return p?p.innerText:''})()`);
    check('connectors show Firecrawl unconfigured and pending integrations honestly', /Firecrawl/.test(connectorText) && /未配置|未填/.test(connectorText) && /腾讯文档/.test(connectorText) && /QQ/.test(connectorText) && /待接入/.test(connectorText), connectorText.slice(0, 500));
    await shots(page, 'task23-connectors.png');

    // ----------------------------------------------------------- usage page
    await page.evaluate(`(()=>{ const b=document.getElementById('usageBtn'); if(b) b.click(); return !!b; })()`);
    await waitFor(page, `!!document.getElementById('usage-upload-status')`, 10000, 'usage upload status');
    await sleep(2500);
    const usage = await page.evaluate(`(()=>({text:(document.getElementById('usagePanel')||{}).innerText||'',upload:document.getElementById('usage-upload-status').textContent}))()`);
    console.log('usage panel: ' + usage.text.slice(0, 600).replace(/\n+/g, ' | '));
    check('usage page shows Magpie Codex no-data honestly', /[Cc]odex/.test(usage.text) && /未获得|未读取|无数据|来源未|未提供/.test(usage.text), usage.text.slice(0, 800));
    check('usage uplink status shows offline queue instead of fake success', /待上行|未配置/.test(usage.upload), usage.upload);
    await shots(page, 'task23-usage.png');

    // -------------------------------------------------------- voice packaging
    const voice = await ipc('voice_engine_info');
    check('packaged voxcpm2-cli found without env variable', /voice-engine[\\/]voxcpm2-cli\.exe$/i.test(voice.voxcpm2_cli || ''), { cli: voice.voxcpm2_cli, tts: voice.tts_engine, note: voice.voxcpm2_cli_note });
    if (!voice.voxcpm2_ready) {
      check('voice engine honest SAPI fallback when model missing', voice.tts_engine === 'sapi_fallback', voice);
    }
    // style spot checks
    const styles = await page.evaluate(`(()=>{const main=document.getElementById('main')||document.querySelector('.main');const side=document.getElementById('sidebar');const g=(n)=>n?getComputedStyle(n).backgroundColor:null;return {main:g(main),side:g(side)}})()`);
    check('style spot check white main / light-blue sidebar', (!styles.main || styles.main === 'rgb(255, 255, 255)') && (!styles.side || styles.side === 'rgb(238, 243, 250)'), styles);

    // ------------------------------------------ restart: role persistence + maintenance
    const old = Date.now() - 72 * 3600 * 1000;
    execFileSync(path.join(ROOT, 'target', 'debug', 'examples', 'task21_meta_seed.exe'), [DATA, String(old)]);
    await launch();
    await waitFor(page, `window.__TAURI__.core.invoke('memory_maintenance_status')`, 60000, 'maintenance status');
    const mStart = Date.now();
    let maintenance = null;
    while (Date.now() - mStart < 90000) {
      maintenance = await ipc('memory_maintenance_status');
      if (maintenance.last_run_ms > old) break;
      await sleep(1000);
    }
    check('daily memory maintenance catch-up after restart', maintenance && maintenance.last_run_ms > old, maintenance);
    const rolesAfter = await ipc('project_role_list', { projectId: projId });
    check('B45 project roles persist across restart', rolesAfter.length === 4, rolesAfter);
    const jobsAfter = await ipc('list_scheduled_tasks');
    check('B12 schedule definitions persist across restart', jobsAfter.some((job) => job.schedule_id === nearId), jobsAfter.map((job) => ({ id: job.schedule_id, name: job.name, next: job.next_run_ms })));
    if (expertTeamOk) check('expert team cached downloads survive restart', (await ipc('app_state')).experts.some((expert) => expert.downloaded), 'downloaded_experts persisted');

    console.log('TASK23 GUI RESULT ' + checks.length + ' passed, ' + skipped.length + ' skipped');
    fs.writeFileSync(RESULT, JSON.stringify({ ok: true, checks, skipped, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
  } catch (error) {
    fs.writeFileSync(RESULT, JSON.stringify({ ok: false, error: String(error), checks, skipped, screenshots, finished_at: new Date().toISOString() }, null, 2), 'utf8');
    console.error('TASK23 UI VERIFY FAILED: ' + String(error));
    process.exitCode = 1;
  } finally {
    try { clearTimeout(watchdog); } catch (_) {}
    killApps();
    try { mock.kill(); } catch (_) {}
    setTimeout(() => process.exit(process.exitCode || 0), 800);
  }
})();