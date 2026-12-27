/* 助理与 Bot 编排中心（Go/Wails 桌面）：
 * - 自动模板生成与手动新建 Bot 统一可视列表（Orca 角色 Bot 思路，独立实现）；
 * - 角色/模型编辑保存在本机偏好（后端统一 Bot 模板接口未下发前如实标注）；
 * - 派发走真后端 delegate_task（写入 delegation-runs.json，可用 list_delegation_runs 回读）；
 * - 微信小程序登录态读 /migration/auth/session，扫码走 __t12.showLogin；
 * - 同步状态读 /migration/collaboration sync-status + 本地知识库 status，不假报云同步成功。 */
(() => {
  'use strict';
  if (window.__TAURI__) return;
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  const LS_KEY = 'yb-assistant-bots-v1';
  const ROLES = ['协调者', '前端', '后端', '测试验收', '研究', '产品', '设计', '评审'];
  const TEMPLATES = [
    { id: 'dev-team', name: '软件开发四人组', roles: [['协调者', '拆分子任务并整合各 Bot 结果'], ['前端', '实现界面与交互代码'], ['后端', '实现 Go 接口与数据逻辑'], ['测试验收', '检查缺陷、回归测试并给出验收结论']] },
  ];
  let bots = loadBots();
  let runs = [];
  let runsErr = '';
  let runsLoading = false;
  let overlay = null;
  let currentTab = 'bots';
  let mainModel = '';
  let dispatchBusy = false;
  let lastDispatchOut = null;
  let dispatchErr = '';
  let syncInfo = { loading: false, loaded: false, session: null, sessionErr: '', collab: null, collabErr: '', kb: null, kbErr: '', msg: '' };

  function loadBots() {
    try { return JSON.parse(localStorage.getItem(LS_KEY) || '[]'); } catch (e) { return []; }
  }
  function saveBots() {
    try { localStorage.setItem(LS_KEY, JSON.stringify(bots)); } catch (e) { /* */ }
  }
  function isWails() {
    return new URLSearchParams(location.search).get('runtime') === 'wails';
  }
  async function post(path, body) {
    const r = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}), cache: 'no-store',
    });
    const text = await r.text();
    let j = null; try { j = JSON.parse(text); } catch (e) { /* text */ }
    if (!r.ok) throw new Error((j && (j.error || j.message || j.reason)) || text.trim().slice(0, 200) || ('HTTP ' + r.status));
    return j;
  }
  const eco = (action, args) => post('/migration/ecosystem', Object.assign({ action }, args || {}));

  function modelOptions(selected, includeInvalid) {
    const opts = [];
    if (typeof T3_PROVIDERS !== 'undefined') {
      T3_PROVIDERS.forEach((p) => {
        if (!p.enabled || p.status !== 'Available') return;
        (p.models || []).forEach((m) => {
          const id = (typeof chatModelIdFor === 'function') ? chatModelIdFor(p.key, m.name, m.id) : (m.chatId || m.id);
          if (id && !opts.some((o) => o.id === id)) opts.push({ id, label: m.name + ' · ' + p.name });
        });
      });
    }
    const found = opts.some((o) => o.id === selected);
    const invalidNote = includeInvalid && selected && !found ? '<option value="" selected disabled>⚠ 模型未接通：' + esc(selected) + '（请重选）</option>' : '';
    const html = invalidNote + opts.map((o) => '<option value="' + esc(o.id) + '"' + (o.id === selected ? ' selected' : '') + '>' + esc(o.label) + '</option>').join('');
    return html || '<option value="">暂无已接通模型</option>';
  }
  function isModelAvailable(id) {
    if (!id || typeof T3_PROVIDERS === 'undefined') return false;
    return T3_PROVIDERS.some((p) => p.enabled && p.status === 'Available' && (p.models || []).some((m) =>
      ((typeof chatModelIdFor === 'function') ? chatModelIdFor(p.key, m.name, m.id) : (m.chatId || m.id)) === id));
  }
  function ensureMainModel() {
    if (mainModel && isModelAvailable(mainModel)) return mainModel;
    if (typeof selectedChatModelId === 'function') {
      const cur = selectedChatModelId();
      if (cur && isModelAvailable(cur)) { mainModel = cur; return cur; }
    }
    if (typeof T3_PROVIDERS !== 'undefined') {
      for (const p of T3_PROVIDERS) {
        if (p.enabled && p.status === 'Available' && p.models && p.models[0]) {
          mainModel = (typeof chatModelIdFor === 'function') ? chatModelIdFor(p.key, p.models[0].name, p.models[0].id) : (p.models[0].chatId || p.models[0].id);
          return mainModel;
        }
      }
    }
    return mainModel;
  }
  function mkBot(role, model, by, promptHint) {
    return { id: 'bot-' + Date.now().toString(36) + '-' + Math.floor(Math.random() * 9999), name: role + ' Bot', role, model: model || ensureMainModel(), by: by || '手动新建', prompt: promptHint || ('你是团队的' + role + '，请专注完成分配给你的职责并输出可执行结论。'), status: 'idle', lastResult: '', lastRunId: '' };
  }

  function injectEntryButtons() {
    const head = document.querySelector('.collab-head');
    if (head && !document.getElementById('ahOpenCollabBtn')) {
      head.style.alignItems = 'center';
      const b = document.createElement('button');
      b.type = 'button'; b.id = 'ahOpenCollabBtn'; b.className = 'btn btn-secondary btn-sm ah-entry-btn';
      b.textContent = 'Bot 编排与同步';
      b.onclick = () => window.__assistantHubOpen('bots');
      head.appendChild(b);
    }
  }
  function ensureOverlay() {
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.className = 'ah-overlay';
    overlay.innerHTML = '<div class="ah-dialog" role="dialog" aria-modal="true" aria-label="助理与 Bot 编排">' +
      '<div class="ah-head"><div><h2>助理与 Bot 编排</h2><p>直连模型聊天在首页；这里按角色 Bot 编排派活，结果来自真实模型返回与后端派活账本。</p></div>' +
      '<button type="button" class="ah-close" id="ahClose" aria-label="关闭">×</button></div>' +
      '<div class="ah-tabs" role="tablist">' +
      '<button type="button" role="tab" data-ah-tab="bots">Bot 列表与派活</button>' +
      '<button type="button" role="tab" data-ah-tab="runs">派活记录</button>' +
      '<button type="button" role="tab" data-ah-tab="sync">微信小程序与同步</button>' +
      '</div><div class="ah-body" id="ahBody"></div></div>';
    document.body.appendChild(overlay);
    overlay.addEventListener('click', (e) => {
      if (e.target === overlay) closeHub();
      const tab = e.target.closest && e.target.closest('[data-ah-tab]');
      if (tab) { currentTab = tab.dataset.ahTab; if (currentTab === 'runs') refreshRuns(); render(); }
    });
    overlay.querySelector('#ahClose').onclick = closeHub;
    document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && overlay && overlay.classList.contains('open')) closeHub(); });
    return overlay;
  }
  function closeHub() { if (overlay) overlay.classList.remove('open'); }
  window.__assistantHubOpen = function (tab) {
    currentTab = tab || 'bots';
    ensureOverlay().classList.add('open');
    if (currentTab === 'runs') refreshRuns();
    render();
  };

  function render() {
    injectEntryButtons();
    if (!overlay || !overlay.classList.contains('open')) return;
    overlay.querySelectorAll('[data-ah-tab]').forEach((b) => b.classList.toggle('active', b.dataset.ahTab === currentTab));
    const body = document.getElementById('ahBody');
    if (currentTab === 'bots') body.innerHTML = botsTabHtml();
    else if (currentTab === 'runs') body.innerHTML = runsTabHtml();
    else body.innerHTML = syncTabHtml();
    bindCommon(body);
    if (currentTab === 'sync') bindSync(body);
  }

  function botsTabHtml() {
    ensureMainModel();
    const invalidCount = bots.filter((b) => !isModelAvailable(b.model)).length;
    return '<div class="ah-bar">' +
      '<label class="ah-inline">主协调模型 <select id="ahMainModel">' + modelOptions(mainModel, false) + '</select></label>' +
      '<span class="ah-sp"></span>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahTplDev">按模板生成：软件开发组</button>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahNewBot">＋ 手动新建 Bot</button>' +
      '</div>' +
      '<p class="ah-note">自动模板生成与手动新建的 Bot 使用同一列表与编辑表单。角色与模型配置保存在本机；后端统一 Bot 模板持久化接口待后端下批接口下发后接入。Bot 的角色设定与分工通过任务指令注入模型。</p>' +
      (invalidCount ? '<p class="ah-warn" role="alert">有 ' + invalidCount + ' 个 Bot 绑定的模型当前未接通，已标红，请重新选择模型后再派发。</p>' : '') +
      '<div class="ah-bot-grid">' + (bots.length ? bots.map(botCardHtml).join('') : '<div class="ah-empty">还没有 Bot。点「按模板生成」或「＋ 手动新建 Bot」。</div>') + '</div>' +
      '<div class="ah-dispatch">' +
      '<label for="ahGoal">统一目标（主协调模型拆解并分派给下方子 Bot，最大深度 1）</label>' +
      '<textarea id="ahGoal" rows="3" placeholder="例如：评审研伴模型选择器的交互并给出三项可落地改进…"></textarea>' +
      '<p class="cn-error" id="ahDispatchErr" role="alert">' + esc(dispatchErr) + '</p>' +
      '<div class="ah-bar"><button type="button" class="btn btn-primary" id="ahRunDispatch"' + (dispatchBusy || !bots.length ? ' disabled' : '') + '>' + (dispatchBusy ? '模型派活执行中（最长约 2 分钟）…' : '开始派活（真实调用模型）') + '</button>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahRefreshRunsBtn">回读后端派活账本</button></div>' +
      (lastDispatchOut ? '<div class="ah-last-run">' + renderRunSummary(lastDispatchOut) + '</div>' : '') +
      '</div>';
  }
  function botCardHtml(b) {
    const okModel = isModelAvailable(b.model);
    return '<article class="ah-bot-card' + (okModel ? '' : ' bad-model') + '">' +
      '<div class="ah-bot-top"><span class="ah-bot-avatar">' + esc((b.name || 'B').charAt(0)) + '</span>' +
      '<div class="ah-bot-title"><b>' + esc(b.name) + '</b><small>' + esc(b.by) + ' · ' + (b.status === 'done' ? '最近已完成' : b.status === 'failed' ? '最近失败' : b.status === 'running' ? '执行中' : '待命') + '</small></div>' +
      '<button type="button" class="ah-icon-btn" data-ah-del="' + esc(b.id) + '" title="删除 Bot" aria-label="删除 ' + esc(b.name) + '">×</button></div>' +
      '<div class="ah-bot-fields">' +
      '<label>名称<input type="text" data-ah-field="name" data-ah-id="' + esc(b.id) + '" value="' + esc(b.name) + '" maxlength="30"></label>' +
      '<label>角色<select data-ah-field="role" data-ah-id="' + esc(b.id) + '">' + ROLES.map((r) => '<option value="' + esc(r) + '"' + (r === b.role ? ' selected' : '') + '>' + esc(r) + '</option>').join('') + (ROLES.indexOf(b.role) === -1 ? '<option selected>' + esc(b.role) + '</option>' : '') + '</select></label>' +
      '<label class="ah-full">绑定模型<select data-ah-field="model" data-ah-id="' + esc(b.id) + '">' + modelOptions(b.model, true) + '</select></label>' +
      (!okModel ? '<small class="ah-bad-text ah-full">当前模型不在已接通目录中，请重选。</small>' : '') +
      '</div>' +
      (b.lastResult ? '<details class="ah-last-box"><summary>最近一次结果</summary><div class="ah-pre">' + esc(b.lastResult.slice(0, 3000)) + '</div></details>' : '') +
      '</article>';
  }
  function renderRunSummary(run) {
    const r = run.run || run;
    if (!r) return '';
    const nodes = r.nodes || [];
    return '<div class="ah-run-card"><div class="ah-run-meta"><b>' + esc(r.status || '') + '</b> · ' + esc(r.run_id || r.id || '') +
      ' · Token ' + (r.total_tokens != null ? r.total_tokens : '未返回') + (r.usage_source ? '（' + esc(r.usage_source) + '）' : '') +
      (r.error ? ' · 错误：' + esc(r.error) : '') + '</div>' +
      nodes.map((n) => '<details class="ah-node" ' + (n.depth === 0 ? 'open' : '') + '><summary><span>' + (n.depth === 0 ? '主协调模型' : '子 Bot') + '</span> ' + esc(n.model) + ' · ' + esc(n.status) + '</summary>' +
        (n.prompt ? '<div class="ah-node-prompt">任务：' + esc(n.prompt.slice(0, 500)) + '</div>' : '') +
        '<div class="ah-pre">' + esc(n.output || n.error || '（无文本输出）') + '</div></details>').join('') + '</div>';
  }
  function runsTabHtml() {
    return '<div class="ah-bar"><span class="ah-note">以下记录来自后端 delegation-runs.json（list_delegation_runs），重启应用后仍在。</span><span class="ah-sp"></span><button type="button" class="btn btn-secondary btn-sm" id="ahReloadRuns">刷新记录</button></div>' +
      (runsErr ? '<p class="cn-error" role="alert">' + esc(runsErr) + '</p>' : '') +
      (runsLoading ? '<p class="ah-empty">正在读取…</p>' : (runs.length ? runs.map(renderRunSummary).join('') : '<div class="ah-empty">暂无派活记录</div>'));
  }
  async function refreshRuns() {
    if (runsLoading) return;
    runsLoading = true; runsErr = '';
    try {
      const r = await eco('list_delegation_runs', { limit: 20 });
      runs = r.runs || [];
    } catch (e) { runsErr = '读取派活账本失败：' + String(e && e.message || e); runs = []; }
    finally { runsLoading = false; if (currentTab === 'runs' && overlay && overlay.classList.contains('open')) render(); }
  }

  async function fetchJson(url, opts) {
    const r = await fetch(url, opts || { cache: 'no-store' });
    const text = await r.text();
    let j = null; try { j = JSON.parse(text); } catch (e) { /* */ }
    if (!r.ok) throw new Error((j && (j.error || j.message)) || text.trim().slice(0, 120) || ('HTTP ' + r.status));
    return j;
  }
  async function refreshSyncPanel(keepMsg) {
    if (syncInfo.loading) return;
    const prevMsg = keepMsg || '';
    syncInfo.loading = true; syncInfo.msg = prevMsg; render();
    await Promise.all([
      fetchJson('/migration/auth/session').then((j) => { syncInfo.session = j; syncInfo.sessionErr = ''; }).catch((e) => { syncInfo.session = null; syncInfo.sessionErr = e.message; }),
      post('/migration/collaboration', { action: 'sync-status' }).then((j) => { syncInfo.collab = j.sync || j.sync_status || j; syncInfo.collabErr = ''; }).catch((e) => { syncInfo.collab = null; syncInfo.collabErr = e.message; }),
      post('/migration/knowledge', { action: 'status' }).then((j) => { syncInfo.kb = j; syncInfo.kbErr = ''; }).catch((e) => { syncInfo.kb = null; syncInfo.kbErr = e.message; }),
    ]);
    syncInfo.loading = false; syncInfo.loaded = true;
    if (prevMsg) syncInfo.msg = prevMsg;
    if (currentTab === 'sync' && overlay && overlay.classList.contains('open')) render();
  }
  function syncTabHtml() {
    const s = syncInfo.session || {};
    const logged = !!(s.logged_in || s.wechat_logged_in || s.connected || s.state === 'confirmed');
    const sync = syncInfo.collab || {};
    const kb = syncInfo.kb || {};
    return '<div class="ah-sync-grid">' +
      '<section class="ah-sync-card"><h3>微信小程序 / 账号登录</h3>' +
      (syncInfo.loading && !syncInfo.loaded ? '<p class="ah-note">正在查询登录状态…</p>' :
        syncInfo.sessionErr ? '<p class="cn-error" role="alert">读取登录状态失败：' + esc(syncInfo.sessionErr) + '</p>' :
        '<p>状态：<b>' + (logged ? '已登录' : '未登录') + '</b>' + (s.nickname ? ' · ' + esc(s.nickname) : '') + '</p>' +
        (s.email_masked ? '<p class="ah-note">绑定邮箱：' + esc(s.email_masked) + '</p>' : '') +
        (s.needs_email_binding ? '<p class="ah-warn">当前微信账号需要绑定邮箱后才能使用完整云同步。</p>' : '')) +
      '<div class="ah-bar">' + (logged ? '' : '<button type="button" class="btn btn-primary btn-sm" id="ahWechatLogin">微信扫码登录</button>') +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahReloadSync">刷新状态</button></div></section>' +
      '<section class="ah-sync-card"><h3>协作数据云同步</h3>' +
      (syncInfo.collabErr ? '<p class="cn-error" role="alert">读取同步状态失败：' + esc(syncInfo.collabErr) + '</p>' :
        '<p>云端连接：<b>' + (sync.cloud_connected ? '已连接' : '未连接') + '</b> · 状态：' + esc(sync.state || '未知') + '</p>' +
        '<p class="ah-note">待同步消息：' + (sync.pending != null ? sync.pending : '未返回') +
        (sync.last_success_at_ms ? ' · 上次成功：' + new Date(sync.last_success_at_ms).toLocaleString('zh-CN', { hour12: false }) : '') + '</p>' +
        (sync.last_error ? '<p class="cn-error">最近错误：' + esc(sync.last_error) + '</p>' : '')) +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahSyncPush">立即推送同步</button></section>' +
      '<section class="ah-sync-card"><h3>知识库同步边界</h3>' +
      (syncInfo.kbErr ? '<p class="ah-note">本地知识库状态读取失败：' + esc(syncInfo.kbErr) + '</p>' :
        '<p class="ah-note">本地知识库状态：' + esc(JSON.stringify(kb).slice(0, 240)) + '</p>') +
      '<p class="ah-warn">说明：当前后端仅提供本地知识库索引与向量状态，未提供知识库云端上传/下载接口；微信小程序与知识库云同步需等待后端正式接口下发，本面板不显示虚假「已同步」。</p></section>' +
      '</div><p class="ah-note" id="ahSyncMsg">' + esc(syncInfo.msg) + '</p>';
  }
  function bindSync(body) {
    if (currentTab === 'sync' && !syncInfo.loaded && !syncInfo.loading) refreshSyncPanel('');
    const on = (id, fn) => { const el = document.getElementById(id); if (el) el.onclick = fn; };
    on('ahWechatLogin', () => {
      closeHub();
      if (window.__t12 && typeof window.__t12.showLogin === 'function') window.__t12.showLogin();
      else { const ov = document.getElementById('loginOverlay'); if (ov) ov.classList.add('open'); }
    });
    on('ahReloadSync', () => refreshSyncPanel(''));
    on('ahSyncPush', async () => {
      try {
        await post('/migration/collaboration', { action: 'sync-push' });
        syncInfo.loaded = false; await refreshSyncPanel('同步推送请求已完成，以上显示后端最新状态。');
      } catch (e) {
        syncInfo.loaded = false; await refreshSyncPanel('同步推送失败：' + String(e && e.message || e));
      }
    });
  }

  function openNewBotModal() {
    const wrap = document.createElement('div');
    wrap.className = 'ah-sub-modal';
    wrap.innerHTML = '<div class="ah-sub-card"><h3>新建 Bot</h3>' +
      '<label>名称<input id="ahNbName" maxlength="30" placeholder="例如：论文润色助手"></label>' +
      '<label>角色<select id="ahNbRole">' + ROLES.map((r) => '<option>' + esc(r) + '</option>').join('') + '</select></label>' +
      '<label>绑定模型<select id="ahNbModel">' + modelOptions(mainModel, false) + '</select></label>' +
      '<label>角色任务设定<textarea id="ahNbPrompt" rows="3" placeholder="告诉这个 Bot 它擅长什么、输出什么格式"></textarea></label>' +
      '<p class="cn-error" id="ahNbErr" role="alert"></p>' +
      '<div class="ah-bar"><span class="ah-sp"></span><button type="button" class="btn btn-secondary btn-sm" id="ahNbCancel">取消</button><button type="button" class="btn btn-primary btn-sm" id="ahNbSave">创建 Bot</button></div></div>';
    overlay.querySelector('.ah-dialog').appendChild(wrap);
    wrap.querySelector('#ahNbCancel').onclick = () => wrap.remove();
    wrap.querySelector('#ahNbSave').onclick = () => {
      const name = wrap.querySelector('#ahNbName').value.trim();
      const model = wrap.querySelector('#ahNbModel').value;
      if (!name || !model) { wrap.querySelector('#ahNbErr').textContent = '请填写名称并选择已接通模型'; return; }
      const b = mkBot(wrap.querySelector('#ahNbRole').value, model, '手动新建', wrap.querySelector('#ahNbPrompt').value.trim());
      b.name = name;
      bots.push(b); saveBots(); wrap.remove(); render();
    };
  }

  async function dispatchBots(goalText) {
    if (dispatchBusy) return;
    dispatchErr = '';
    if (!isWails()) { dispatchErr = '当前为静态预览页（无桌面后端），请在真实 Wails 窗口中派发。'; render(); return; }
    const mm = ensureMainModel();
    if (!mm) { dispatchErr = '未找到已接通的模型，请先到「设置 · 模型」接通模型。'; render(); return; }
    const children = bots.map((b) => ({ id: b.id, model: b.model, prompt: '【角色】' + b.role + '（' + b.name + '）\n【角色职责】' + (b.prompt || b.role) + '\n【总目标】' + goalText }));
    const bad = bots.filter((b) => !isModelAvailable(b.model));
    if (bad.length) { dispatchErr = '以下 Bot 的模型未接通：' + bad.map((b) => b.name).join('、'); render(); return; }
    dispatchBusy = true;
    bots.forEach((b) => { b.status = 'running'; });
    render();
    try {
      const r = await eco('delegate_task', { goal: goalText, main_model: mm, children, max_depth: 1 });
      lastDispatchOut = r.run || r;
      const nodes = (lastDispatchOut && lastDispatchOut.nodes) || [];
      bots.forEach((b) => {
        const hit = nodes.find((n) => n.depth === 1 && n.prompt && n.prompt.indexOf('（' + b.name + '）') !== -1);
        if (hit) {
          b.status = hit.status === 'completed' ? 'done' : 'failed';
          b.lastResult = hit.output || hit.error || '';
          b.lastRunId = lastDispatchOut.run_id || '';
        } else { b.status = 'idle'; }
      });
      saveBots();
    } catch (err) {
      dispatchErr = '派活失败：' + String(err && err.message || err);
      bots.forEach((b) => { b.status = 'failed'; });
      saveBots();
    } finally { dispatchBusy = false; render(); }
  }

  function bindCommon(body) {
    body.querySelectorAll('[data-ah-field]').forEach((el) => {
      el.onchange = () => {
        const b = bots.find((x) => x.id === el.dataset.ahId);
        if (!b) return;
        b[el.dataset.ahField] = el.value;
        saveBots(); render();
      };
    });
    body.querySelectorAll('[data-ah-del]').forEach((btn) => {
      btn.onclick = () => { bots = bots.filter((b) => b.id !== btn.dataset.ahDel); saveBots(); render(); };
    });
    const on = (id, fn) => { const el = document.getElementById(id); if (el) el.onclick = fn; };
    const mmSel = document.getElementById('ahMainModel');
    if (mmSel) mmSel.onchange = () => { mainModel = mmSel.value; };
    on('ahNewBot', openNewBotModal);
    on('ahTplDev', () => {
      const tpl = TEMPLATES[0];
      tpl.roles.forEach(([role, hint], i) => {
        const b = mkBot(role, ensureMainModel(), '自动模板 · ' + tpl.name, hint);
        if (i === 0) b.name = '总控协调 Bot';
        bots.push(b);
      });
      saveBots(); render();
      if (typeof toast === 'function') toast('已按模板生成 4 个 Bot，可在卡片上修改各自模型');
    });
    on('ahRunDispatch', () => {
      const goal = (document.getElementById('ahGoal') || {}).value || '';
      if (!goal.trim()) { dispatchErr = '请先填写要派发的目标。'; render(); return; }
      dispatchBots(goal.trim());
    });
    on('ahRefreshRunsBtn', async () => { await refreshRuns(); currentTab = 'runs'; render(); });
    on('ahReloadRuns', refreshRuns);
  }

  window.__yanbanDelegateReal = async function (goal, botList, mainModelId) {
    const mm = mainModelId || ensureMainModel();
    const children = (botList || []).map((b) => ({ id: String(b.id || b.name), model: b.model, prompt: '【角色】' + b.role + '（' + b.name + '）\n【角色职责】' + (b.prompt || b.role) + '\n【总目标】' + goal }));
    const r = await eco('delegate_task', { goal, main_model: mm, children: children.length ? children : undefined, max_depth: children.length ? 1 : 0 });
    return r.run || r;
  };

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', injectEntryButtons);
  else injectEntryButtons();
})();
