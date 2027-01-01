/* 助理与 Bot 编排中心 + 微信小程序数据同步（对接后端第三阶段 commit ebe6cd8）。
 * Bot：POST /migration/projects 的 bot_list / bot_plan / bot_save / bot_confirm / bot_dispatch / bot_ack_usage / bot_delete。
 *   - 列表唯一数据源为后端 bot_list（落盘 project-bots-<账号键>.json），不用 localStorage 冒充持久化；
 *   - 后端同项目同时只允许一个 Bot running（bot_busy），批量派发为单 Bot 派发；不做并发齐发；
 *   - 派发只传 {action, bot_id, request_id}（后端拒绝任何 goal/model 覆盖字段）；
 *   - usage_unknown=true 需用户确认后调 bot_ack_usage（带最后一笔 request_id）解锁，不把未知改记为 0。
 * 同步：POST /migration/mobile/sync-status（action=status / sync-push，resolutions 带 revision）。
 *   - stale_resolution 丢弃旧选择 → 不带 resolutions 重新 sync-push → 用户重选后再提交；
 *   - knowledge 仅同步元数据白名单（不含正文/向量），在界面明确说明。
 */
(() => {
  'use strict';
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  const DEFAULT_ROLES = ['协调者', '前端', '后端', '测试验收', '研究', '产品', '设计', '评审'];
  const STATUS_TEXT = { ready: '待命', running: '执行中', completed: '已完成', failed: '失败', interrupted: '已中断' };
  let templateId = 'default';
  let bots = [];
  let roleModels = {};
  let reselectRoles = [];
  let accountKey = '';
  let botErr = '';
  let loadingBots = false;
  let actionBusy = '';
  let queueCancel = false;
  let pollTimer = null;
  let overlay = null;
  let currentTab = 'bots';
  const lastRequests = {};
  const reqCache = {};

  function uuid() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID();
    return 'req-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 12);
  }
  function isWails() { return new URLSearchParams(location.search).get('runtime') === 'wails'; }

  async function post(path, body) {
    const r = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}), cache: 'no-store',
    });
    const text = await r.text();
    let j = null; try { j = JSON.parse(text); } catch (e) { /* text */ }
    if (!r.ok) {
      const err = new Error(((j && j.error) || text.trim().slice(0, 200) || ('HTTP ' + r.status)) +
        (j && j.next_step ? '；' + j.next_step : ''));
      err.code = (j && j.error_code) || ('http_' + r.status);
      err.status = r.status;
      throw err;
    }
    return j;
  }
  const projApi = (body) => post('/migration/projects', Object.assign({ template_id: templateId }, body));
  const syncApi = (body) => post('/migration/mobile/sync-status', body);

  function modelList() {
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
    return opts;
  }
  function modelOptionsHtml(selected, allowEmpty) {
    const opts = modelList();
    const has = opts.some((o) => o.id === selected);
    let h = allowEmpty ? '<option value=""' + (!selected ? ' selected' : '') + '>默认（按角色映射）</option>' : '';
    if (selected && !has) h += '<option value="' + esc(selected) + '" selected>' + esc(selected) + '（当前未接通）</option>';
    h += opts.map((o) => '<option value="' + esc(o.id) + '"' + (o.id === selected ? ' selected' : '') + '>' + esc(o.label) + '</option>').join('');
    return h;
  }

  function injectEntryButtons() {
    try { document.querySelectorAll('#ahOpenCollabBtn').forEach((el) => el.remove()); } catch (e) {}
    return;
  }
  function ensureOverlay() {
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.className = 'ah-overlay';
    overlay.innerHTML = '<div class="ah-dialog" role="dialog" aria-modal="true" aria-label="助理与 Bot 编排">' +
      '<div class="ah-head"><div><h2>助理与 Bot 编排</h2><p>Bot 列表与角色模型映射由桌面后端按账号持久化；派活直接调用模型并记录真实状态。</p></div>' +
      '<button type="button" class="ah-close" id="ahClose" aria-label="关闭">×</button></div>' +
      '<div class="ah-tabs" role="tablist">' +
      '<button type="button" role="tab" data-ah-tab="bots">Bot 列表与派活</button>' +
      '<button type="button" role="tab" data-ah-tab="sync">微信小程序与数据同步</button>' +
      '</div><div class="ah-body" id="ahBody"></div></div>';
    document.body.appendChild(overlay);
    overlay.addEventListener('click', (e) => {
      if (e.target === overlay) { closeHub(); return; }
      const tab = e.target.closest && e.target.closest('[data-ah-tab]');
      if (tab) { currentTab = tab.dataset.ahTab; if (currentTab === 'bots') loadBots(true); else loadSyncSnapshot(); render(); }
    });
    overlay.querySelector('#ahClose').onclick = closeHub;
    document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && overlay && overlay.classList.contains('open')) closeHub(); });
    return overlay;
  }
  function closeHub() {
    queueCancel = true;
    stopPolling();
    if (overlay) overlay.classList.remove('open');
  }
  window.__assistantHubOpen = function () {
    closeHub();
    if (overlay) overlay.classList.remove('open');
    if (typeof window.openProjModal === 'function') window.openProjModal();
  };
  function applyBotPayload(r) {
    if (r.bots) {
      bots = r.bots;
      roleModels = r.role_models || {};
      reselectRoles = Array.isArray(r.reselect_roles) ? r.reselect_roles : [];
      if (r.account_key && accountKey && r.account_key !== accountKey) {
        botErr = '检测到账号已切换，已加载当前账号下的 Bot 列表。';
      }
      accountKey = r.account_key || accountKey;
    }
  }
  async function loadBots(silent) {
    if (!isWails()) { botErr = '当前为静态预览页，未连接桌面后端，Bot 列表无法读写。'; render(); return; }
    if (!silent) loadingBots = true;
    try {
      const r = await projApi({ action: 'bot_list' });
      applyBotPayload(r);
      botErr = '';
      schedulePollIfRunning();
    } catch (e) {
      botErr = '读取 Bot 列表失败：' + (e.message || e) + (e.code ? '（' + e.code + '）' : '');
      if (e.code === 'login_required' || e.code === 'account_changed') stopPolling();
    } finally {
      loadingBots = false;
      if (overlay && overlay.classList.contains('open') && currentTab === 'bots') render();
    }
  }
  function stopPolling() { if (pollTimer) { clearTimeout(pollTimer); pollTimer = null; } }
  function schedulePollIfRunning() {
    stopPolling();
    if (!overlay || !overlay.classList.contains('open') || queueCancel) return;
    if (!bots.some((b) => b.status === 'running')) return;
    pollTimer = setTimeout(() => loadBots(true), 2000);
  }

  function render() {
    injectEntryButtons();
    if (!overlay || !overlay.classList.contains('open')) return;
    overlay.querySelectorAll('[data-ah-tab]').forEach((b) => {
      b.classList.toggle('active', b.dataset.ahTab === currentTab);
      b.setAttribute('aria-selected', b.dataset.ahTab === currentTab ? 'true' : 'false');
    });
    const body = document.getElementById('ahBody');
    if (currentTab === 'bots') { body.innerHTML = botsHtml(); bindBots(body); }
    else { body.innerHTML = syncHtml(); bindSync(body); }
  }

  function statusBadge(b) {
    const st = b.status || 'ready';
    return '<span class="ah-st ah-st-' + esc(st) + '">' + esc(STATUS_TEXT[st] || st) + '</span>';
  }
  function botsHtml() {
    const staleSet = new Set(reselectRoles || []);
    const anyRunning = bots.some((b) => b.status === 'running');
    const roleKeys = Array.from(new Set(DEFAULT_ROLES.concat(Object.keys(roleModels || {})).concat(bots.map((b) => b.role || '')).filter(Boolean)));
    const mappingHtml = roleKeys.map((role) => {
      const bad = staleSet.has(role);
      const cur = roleModels[role] || '';
      return '<div class="ah-map-row' + (bad ? ' ah-map-bad' : '') + '">' +
        '<span class="ah-map-role">' + esc(role) + (bad ? ' <em class="ah-bad-text">模型已失联</em>' : '') + '</span>' +
        '<select data-ah-map-role="' + esc(role) + '">' + modelOptionsHtml(cur, true) + '</select></div>';
    }).join('');
    const cards = bots.map((b) => {
      const busy = !!actionBusy || b.status === 'running' || (anyRunning && b.status !== 'running');
      const lockUsage = !!b.usage_unknown;
      const lastReq = lastRequests[b.bot_id] || (Array.isArray(b.request_ids) && b.request_ids.length ? b.request_ids[b.request_ids.length - 1] : '');
      const canAck = lockUsage && !!lastReq;
      const dispatchDisabled = !!actionBusy || b.status === 'running' || anyRunning || !!b.needs_model || !b.model || lockUsage;
      return '<article class="ah-bot-card' + (b.needs_model || b.usage_unknown ? ' bad-model' : '') + '" data-bot-id="' + esc(b.bot_id) + '">' +
        '<div class="ah-bot-top"><span class="ah-bot-avatar">' + esc((b.name || b.role || 'B').charAt(0)) + '</span>' +
        '<div class="ah-bot-title"><b>' + esc(b.name || b.role) + '</b><small>' +
        (b.source === 'auto' ? '自动规划' : '手动新建') + ' · ' + esc(b.role) + '</small></div>' + statusBadge(b) + '</div>' +
        '<div class="ah-bot-fields">' +
        '<label>名称<input type="text" data-bf="name" value="' + esc(b.name || '') + '" maxlength="80"></label>' +
        '<label>角色<input type="text" data-bf="role" value="' + esc(b.role || '') + '" maxlength="80"></label>' +
        '<label class="ah-full">绑定模型<select data-bf="model">' + modelOptionsHtml(b.model || '', true) + '</select>' +
        '<small>' + (b.explicit_model ? '单独指定模型（优先于角色映射）' : '未单独指定时跟随角色映射') + '</small></label>' +
        '<label class="ah-full">任务目标（goal，模型按此文本执行）<textarea rows="2" data-bf="goal">' + esc(b.goal || '') + '</textarea></label>' +
        '</div>' +
        '<div class="ah-meta-line">权限 ' + esc(b.permission || 'readonly') + ' · 已派 ' + (b.dispatched || 0) + ' 次 · 上游 Token ' + (b.provider_tokens != null ? b.provider_tokens : 0) + '</div>' +
        (b.needs_model || !b.model ? '<p class="ah-warn">未绑定可用模型（needs_model=true），请选择模型保存或在上方确认角色映射。</p>' : '') +
        (lockUsage ? '<div class="ah-warn">上次运行用量未返回或中断，后端已锁定派发（usage_unknown=true）。<br><small>最后一笔 request_id：' + esc(lastReq || '未知') + '</small><br>' +
          '<button type="button" class="btn btn-secondary btn-sm" data-bot-ack="' + esc(b.bot_id) + '"' + (!canAck || actionBusy ? ' disabled' : '') + '>我已知晓，确认解锁下次派发</button>' +
          (!canAck ? ' <small class="ah-bad-text">缺少最后一笔 request_id，请刷新后重试</small>' : '') + '</div>' : '') +
        (b.output ? '<details class="ah-last-box" open><summary>模型输出</summary><div class="ah-pre">' + esc(b.output) + '</div></details>' : '') +
        (b.error ? '<p class="cn-error" role="alert">错误：' + esc(b.error) + '</p>' : '') +
        '<div class="ah-bar" style="margin-top:10px;margin-bottom:0">' +
        '<button type="button" class="btn btn-secondary btn-sm" data-bot-save="' + esc(b.bot_id) + '"' + (busy ? ' disabled' : '') + '>保存修改</button>' +
        '<button type="button" class="btn btn-primary btn-sm" data-bot-run="' + esc(b.bot_id) + '"' + (dispatchDisabled ? ' disabled' : '') + '>派发此 Bot</button>' +
        '<button type="button" class="btn btn-secondary btn-sm" data-bot-delete="' + esc(b.bot_id) + '"' + (busy || b.status === 'running' ? ' disabled title="Bot 运行中，等它跑完再删除"' : '') + '>删除 Bot</button>' +
        '</div></article>';
    }).join('');

    return '<div class="ah-bar">' +
      '<label class="ah-inline">模板 <select id="ahTplSel">' +
      '<option value="default"' + (templateId === 'default' ? ' selected' : '') + '>default（独立助理区）</option>' +
      '<option value="dev-team"' + (templateId === 'dev-team' ? ' selected' : '') + '>dev-team（软件开发四人组）</option>' +
      '</select></label>' +
      '<span class="ah-sp"></span>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahReloadBots"' + (loadingBots ? ' disabled' : '') + '>' + (loadingBots ? '刷新中…' : '刷新后端列表') + '</button>' +
      '</div>' +
      (botErr ? '<p class="cn-error" role="alert">' + esc(botErr) + '</p>' : '') +
      '<section class="ah-map-box"><div class="ah-bar" style="margin-bottom:8px"><b>角色 → 模型映射（按账号 + 模板持久化）</b><span class="ah-sp"></span>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahSaveMap"' + (actionBusy ? ' disabled' : '') + '>确认角色模型映射</button></div>' +
      '<div class="ah-map-grid">' + mappingHtml + '</div></section>' +
      '<section class="ah-create-box"><div class="ah-bar" style="margin-bottom:8px"><b>新建或规划 Bot</b></div>' +
      '<div class="ah-plan-row"><input type="text" id="ahPlanGoal" placeholder="输入目标（default 按分号/换行拆分；dev-team 生成四角色）" value="">' +
      '<select id="ahPlanModel" title="可选默认模型">' + modelOptionsHtml('', true) + '</select>' +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahPlanBtn"' + (actionBusy ? ' disabled' : '') + '>规划生成</button></div>' +
      '<div class="ah-plan-row"><input type="text" id="ahNewRole" placeholder="角色（如 前端）" style="max-width:150px">' +
      '<input type="text" id="ahNewGoal" placeholder="该 Bot 的职责与任务目标（必填）">' +
      '<select id="ahNewModel">' + modelOptionsHtml('', true) + '</select>' +
      '<button type="button" class="btn btn-primary btn-sm" id="ahNewBtn"' + (actionBusy ? ' disabled' : '') + '>手动新建</button></div>' +
      '<p class="ah-note" style="margin:6px 0 0">说明：规划生成即写入后端列表；省略模型时取已确认角色映射，无映射会标 needs_model。每张 Bot 卡片可删除（运行中的要等它跑完），删除后不可恢复。</p></section>' +
      (actionBusy ? '<div class="ah-warn">正在执行：' + esc(actionBusy) + '</div>' : '') +
      '<div class="ah-bot-grid">' + (cards || '<div class="ah-empty">' + (loadingBots ? '正在从后端读取…' : '当前模板下还没有 Bot，可用上方「规划生成」或「手动新建」。') + '</div>') + '</div>';
  }

  async function runBotById(botId) {
    const b = bots.find((x) => x.bot_id === botId);
    if (!b || actionBusy) return;
    actionBusy = '正在派发「' + (b.name || b.role) + '」';
    botErr = ''; render();
    try {
      const reqId = reqCache[botId] || uuid();
      reqCache[botId] = reqId;
      const r = await projApi({ action: 'bot_dispatch', bot_id: botId, request_id: reqId });
      delete reqCache[botId];
      lastRequests[botId] = reqId;
      if (r.deduplicated && typeof toast === 'function') toast('该请求已派发过（后端去重返回，未重复调用模型）');
      await loadBots(true);
      for (let i = 0; i < 150; i++) {
        if (queueCancel || !overlay || !overlay.classList.contains('open')) break;
        const cur = bots.find((x) => x.bot_id === botId);
        if (cur && cur.status !== 'running') break;
        await new Promise((r2) => setTimeout(r2, 1200));
        await loadBots(true);
      }
    } catch (e) {
      botErr = '派发失败：' + (e.message || e) + (e.code ? '（' + e.code + '）' : '');
      await loadBots(true);
    } finally {
      actionBusy = '';
      render();
    }
  }
  function bindBots(body) {
    const on = (id, fn) => { const el = document.getElementById(id); if (el) el.onclick = fn; };
    const tplSel = document.getElementById('ahTplSel');
    if (tplSel) tplSel.onchange = () => { templateId = tplSel.value; botErr = ''; loadBots(); };
    on('ahReloadBots', () => loadBots());
    on('ahSaveMap', async () => {
      const map = {};
      body.querySelectorAll('[data-ah-map-role]').forEach((sel) => { if (sel.value.trim()) map[sel.dataset.ahMapRole] = sel.value.trim(); });
      if (!Object.keys(map).length) { botErr = '请至少为一个角色选择已接通模型'; render(); return; }
      actionBusy = '正在保存角色模型映射'; render();
      try {
        await projApi({ action: 'bot_confirm', role_models: map });
        await loadBots(true);
        if (typeof toast === 'function') toast('角色模型映射已确认并落盘');
      } catch (e) { botErr = '确认映射失败：' + (e.message || e); }
      finally { actionBusy = ''; render(); }
    });
    on('ahPlanBtn', async () => {
      const goal = document.getElementById('ahPlanGoal').value.trim();
      const model = document.getElementById('ahPlanModel').value;
      if (!goal) { botErr = '请输入规划目标'; render(); return; }
      actionBusy = '正在生成 Bot 规划草案'; render();
      try {
        const args = { action: 'bot_plan', goal };
        if (model) args.model = model;
        await projApi(args);
        await loadBots(true);
      } catch (e) { botErr = '规划失败：' + (e.message || e); }
      finally { actionBusy = ''; render(); }
    });
    on('ahNewBtn', async () => {
      const role = document.getElementById('ahNewRole').value.trim();
      const goal = document.getElementById('ahNewGoal').value.trim();
      const model = document.getElementById('ahNewModel').value;
      if (!role || !goal) { botErr = '角色与任务目标必填'; render(); return; }
      actionBusy = '正在新建 Bot'; render();
      try {
        const args = { action: 'bot_save', role, goal };
        if (model) args.model = model;
        await projApi(args);
        await loadBots(true);
      } catch (e) { botErr = '新建失败：' + (e.message || e); }
      finally { actionBusy = ''; render(); }
    });
    body.querySelectorAll('[data-bot-save]').forEach((btn) => {
      btn.onclick = async () => {
        const id = btn.dataset.botSave;
        const card = btn.closest('.ah-bot-card');
        const val = (k) => (card.querySelector('[data-bf="' + k + '"]') || {}).value || '';
        actionBusy = '正在保存 Bot 配置'; render();
        try {
          const args = { action: 'bot_save', bot_id: id, name: val('name').trim(), role: val('role').trim(), goal: val('goal').trim() };
          const m = val('model');
          if (m) args.model = m;
          await projApi(args);
          await loadBots(true);
          if (typeof toast === 'function') toast('Bot 修改已保存到后端');
        } catch (e) { botErr = '保存失败：' + (e.message || e); }
        finally { actionBusy = ''; render(); }
      };
    });
    body.querySelectorAll('[data-bot-run]').forEach((btn) => { btn.onclick = () => runBotById(btn.dataset.botRun); });
    body.querySelectorAll('[data-bot-delete]').forEach((btn) => {
      btn.onclick = async () => {
        const id = btn.dataset.botDelete;
        const b = bots.find((x) => x.bot_id === id);
        if (!window.confirm('删除 Bot「' + ((b && (b.name || b.role)) || id) + '」？删除后不可恢复。')) return;
        actionBusy = '正在删除 Bot'; render();
        try {
          await projApi({ action: 'bot_delete', bot_id: id });
          await loadBots(true);
          if (typeof toast === 'function') toast('Bot 已删除');
        } catch (e) { botErr = '删除失败：' + (e.message || e); }
        finally { actionBusy = ''; render(); }
      };
    });
    body.querySelectorAll('[data-bot-ack]').forEach((btn) => {
      btn.onclick = async () => {
        const id = btn.dataset.botAck;
        const b = bots.find((x) => x.bot_id === id);
        const lastReq = lastRequests[id] || (b && b.request_ids && b.request_ids[b.request_ids.length - 1]);
        if (!window.confirm('确认已知晓上次运行未回报用量？此操作只解锁下一次派发，不会把未知用量改记为 0。')) return;
        actionBusy = '正在解除用量锁定'; render();
        try {
          await projApi({ action: 'bot_ack_usage', bot_id: id, request_id: lastReq });
          await loadBots(true);
        } catch (e) { botErr = '解锁失败：' + (e.message || e); }
        finally { actionBusy = ''; render(); }
      };
    });
  }

  let syncState = { session: null, sessionErr: '', snap: null, snapErr: '', loading: false, busy: '', msg: '', accountKey: '' };
  const KINDS = [['project', '项目'], ['conversation', '对话'], ['knowledge', '知识库元数据']];
  function selectedKinds() {
    return Array.from(document.querySelectorAll('[data-sync-kind]:checked')).map((el) => el.dataset.syncKind);
  }
  async function getJson(url) {
    const r = await fetch(url, { cache: 'no-store' });
    const j = await r.json().catch(() => null);
    if (!r.ok) throw new Error((j && j.error) || ('HTTP ' + r.status));
    return j;
  }
  async function loadSyncSnapshot() {
    syncState.loading = true;
    if (overlay && overlay.classList.contains('open') && currentTab === 'sync') render();
    try { syncState.session = await getJson('/migration/auth/session'); syncState.sessionErr = ''; }
    catch (e) { syncState.session = null; syncState.sessionErr = e.message; }
    try {
      const s = await syncApi({ action: 'status' });
      if (syncState.accountKey && s.account_key && syncState.accountKey !== s.account_key) syncState.msg = '账号已切换，已切换到当前账号的本地同步快照。';
      syncState.accountKey = s.account_key || syncState.accountKey;
      syncState.snap = s; syncState.snapErr = '';
    } catch (e) { syncState.snap = null; syncState.snapErr = e.message; }
    syncState.loading = false;
    if (overlay && overlay.classList.contains('open') && currentTab === 'sync') render();
  }
  function syncHtml() {
    const s = syncState.session || {};
    const logged = !!(s.logged_in || s.wechat_logged_in || s.connected || s.state === 'confirmed');
    const snap = syncState.snap || {};
    const conflicts = Array.isArray(snap.conflicts) ? snap.conflicts : [];
    const kindLabel = (k) => (KINDS.find((x) => x[0] === k) || [k, k])[1];
    return '<div class="ah-sync-grid">' +
      '<section class="ah-sync-card"><h3>微信 / 账号登录状态</h3>' +
      (syncState.loading ? '<p class="ah-note">正在读取…</p>' :
        syncState.sessionErr ? '<p class="cn-error" role="alert">读取登录状态失败：' + esc(syncState.sessionErr) + '</p>' :
        '<p>状态：<b>' + (logged ? '已登录' : '未登录') + '</b>' + (s.nickname ? ' · ' + esc(s.nickname) : '') +
        (snap.account_key ? ' · 账号键 ' + esc(String(snap.account_key).slice(0, 12)) + '…' : '') + '</p>' +
        (s.email_masked ? '<p class="ah-note">绑定邮箱：' + esc(s.email_masked) + '</p>' : '') +
        (s.needs_email_binding ? '<p class="ah-warn">该微信账号需先绑定邮箱后才能完成云同步。</p>' : '')) +
      '<div class="ah-bar">' + (logged ? '' : '<button type="button" class="btn btn-primary btn-sm" id="ahWechatLogin">微信扫码登录</button>') +
      '<button type="button" class="btn btn-secondary btn-sm" id="ahReloadSync"' + (syncState.loading ? ' disabled' : '') + '>刷新状态</button></div></section>' +
      '<section class="ah-sync-card"><h3>数据云同步（project / conversation / knowledge）</h3>' +
      (syncState.snapErr ? '<p class="cn-error" role="alert">读取同步快照失败：' + esc(syncState.snapErr) + '</p>' :
        '<p>状态：<b>' + esc(snap.state || 'idle') + '</b>' +
        (snap.last_sync_ms ? ' · 上次同步：' + new Date(snap.last_sync_ms).toLocaleString('zh-CN', { hour12: false }) : '') + '</p>' +
        '<p class="ah-note">上次记录：上传 ' + (snap.uploaded || 0) + ' · 下载 ' + (snap.downloaded || 0) + ' · 删除墓碑 ' + (snap.deleted || 0) + '</p>') +
      '<div class="ah-bar" style="margin-top:8px">' + KINDS.map(([k, label], i) =>
        '<label style="font-size:12.5px;display:inline-flex;align-items:center;gap:4px"><input type="checkbox" data-sync-kind="' + k + '"' + (i < 2 ? ' checked' : '') + '> ' + esc(label) + '</label>').join('') + '</div>' +
      (conflicts.length ? '<div class="ah-warn" role="alert" style="margin-top:10px"><b>存在 ' + conflicts.length + ' 条冲突（未覆盖任何一端数据），请逐条选择保留本地或云端后提交：</b>' +
        conflicts.map((c, i) => '<div class="ah-conf-row"><span>' + esc(kindLabel(c.kind)) + ' · ' + esc(c.sync_id) + '</span>' +
          '<select data-conf-idx="' + i + '" data-conf-kind="' + esc(c.kind) + '" data-conf-id="' + esc(c.sync_id) + '" data-conf-rev="' + esc(c.revision) + '">' +
          '<option value="">请选择处理方式</option><option value="local">保留本机版本</option><option value="remote">采用云端版本</option></select></div>').join('') +
        '<div style="margin-top:8px"><button type="button" class="btn btn-primary btn-sm" id="ahResolveBtn"' + (syncState.busy ? ' disabled' : '') + '>按所选方案解决冲突</button></div></div>' : '') +
      '<div class="ah-bar" style="margin-top:10px"><button type="button" class="btn btn-primary btn-sm" id="ahSyncPushBtn"' + (syncState.busy ? ' disabled' : '') + '>' + (syncState.busy ? esc(syncState.busy) : '立即双向同步（sync-push）') + '</button></div>' +
      (syncState.msg ? '<p class="ah-note" role="status">' + esc(syncState.msg) + '</p>' : '') + '</section>' +
      '<section class="ah-sync-card"><h3>数据边界说明</h3>' +
      '<p class="ah-note">知识库只同步元数据白名单（标题去路径、分类、大小、哈希、状态等），<b>不会上传原文、分块、向量或本地路径</b>；删除通过墓碑同步不会复活。账号隔离落盘在 accounts/&lt;账号键&gt;/ 下。云端未部署或不可达时后端会返回错误码，本面板如实显示，不假装已同步。</p></section></div>';
  }
  async function doSyncPush(body, label) {
    syncState.busy = label || '正在同步'; syncState.msg = ''; render();
    try {
      const r = await syncApi(body);
      syncState.accountKey = (r && r.account_key) || syncState.accountKey;
      syncState.snap = r; syncState.snapErr = '';
      if (r && r.state === 'conflict') syncState.msg = '同步发现冲突，未覆盖本地或云端数据，请在上方选择解决方案。';
      else if (r && r.state === 'synced') syncState.msg = '同步完成（上传 ' + (r.uploaded || 0) + '、下载 ' + (r.downloaded || 0) + '、删除 ' + (r.deleted || 0) + '）。';
      return r;
    } catch (e) {
      if (e.code === 'stale_resolution') {
        syncState.msg = '冲突版本已过期，正在重新同步以获取最新冲突…';
        render();
        try {
          const freshBody = { action: 'sync-push' };
          if (body.kinds) freshBody.kinds = body.kinds;
          const fresh = await syncApi(freshBody);
          syncState.snap = fresh; syncState.snapErr = '';
          syncState.msg = '云端状态已变化，已获取最新冲突列表，请重新选择冲突处理方式后再提交。';
        } catch (e2) {
          syncState.msg = '重新同步获取最新冲突失败：' + (e2.message || e2);
        }
      } else if (e.code === 'login_required') {
        syncState.msg = '需要先登录微信/账号：' + e.message;
      } else if (e.code === 'account_changed') {
        syncState.msg = '同步中账号已变化，本次同步已中止，请刷新后重试。';
        syncState.accountKey = '';
      } else {
        syncState.msg = '同步失败：' + (e.message || e) + (e.code ? '（' + e.code + '）' : '');
      }
      return null;
    } finally {
      syncState.busy = '';
      if (overlay && overlay.classList.contains('open') && currentTab === 'sync') render();
    }
  }
  function bindSync(body) {
    const on = (id, fn) => { const el = document.getElementById(id); if (el) el.onclick = fn; };
    on('ahWechatLogin', () => {
      closeHub();
      if (window.__t12 && typeof window.__t12.showLogin === 'function') window.__t12.showLogin();
      else { const ov = document.getElementById('loginOverlay'); if (ov) ov.classList.add('open'); }
    });
    on('ahReloadSync', loadSyncSnapshot);
    on('ahSyncPushBtn', () => {
      const kinds = selectedKinds();
      if (!kinds.length) { syncState.msg = '请至少勾选一种数据类型'; render(); return; }
      doSyncPush({ action: 'sync-push', kinds }, '正在同步');
    });
    on('ahResolveBtn', () => {
      const sel = Array.from(body.querySelectorAll('[data-conf-idx]'));
      const resolutions = [];
      for (const el of sel) {
        if (!el.value) { syncState.msg = '请为每一条冲突都选择「保留本机」或「采用云端」后再提交。'; render(); return; }
        resolutions.push({ kind: el.dataset.confKind, sync_id: el.dataset.confId, choice: el.value, revision: el.dataset.confRev });
      }
      if (!resolutions.length) return;
      const kinds = Array.from(new Set(resolutions.map((r) => r.kind)));
      doSyncPush({ action: 'sync-push', kinds, resolutions }, '正在提交冲突解决方案');
    });
  }

  // 项目子编排一次性派发复用后端 delegate_task（与上方按账号持久化的 bot_* 区分）
  const CONN_LABEL = { github: 'GitHub', txdoc: '腾讯文档', qqmail: 'QQ邮箱', cloudbase: '腾讯云 CloudBase', rea: 'REA 逆向分析（MCP）' };
  window.__yanbanDelegateReal = async function (goal, botList, mainModelId, opts) {
    opts = opts || {};
    const models = modelList();
    const mm = mainModelId || (models[0] && models[0].id) || '';
    if (!mm) throw new Error('没有已接通的模型可用于派发');
    const conns = (Array.isArray(opts.connectors) ? opts.connectors : [])
      .map((k) => String(k)).filter((k, i, a) => !!CONN_LABEL[k] && a.indexOf(k) === i);
    const connLine = conns.length
      ? '【本窗口共享连接器】' + conns.map((k) => CONN_LABEL[k]).join('、') + '（本窗口成员共同拥有这些连接器权限，可直接调用相应工具/接口）'
      : '';
    const children = (botList || []).map((b) => {
      const botId = String(b.id || b.bot_id || '');
      const skills = Array.isArray(b.skills) ? b.skills.slice() : [];
      const expType = b.expertType || '';
      const expName = b.expertName || '';
      let prompt = '【角色】' + (b.role || '助理') + '（' + (b.name || '') + '）\n【思考档位】' + (b.effort || '默认') + '\n【角色职责】' + (b.prompt || b.soul || b.role || '') + '\n【总目标】' + goal;
      if (skills.length) prompt += '\n【可用技能】' + skills.join('、') + '（按任务需要调用这些技能方法）';
      if (expType === 'expert') {
        const persona = String(b.expertPersona || '').trim();
        if (persona) prompt += '\n【专家角色增强】' + persona.slice(0, 600);
        else if (expName) prompt += '\n【专家角色增强】绑定专家：' + expName;
      } else if (expType === 'team' && expName) {
        prompt += '\n【协作专家团】' + expName + '（按团内专家分工协同完成任务）';
      }
      const PERM_TEXT = {
        readonly: '只读分析：只读取与分析资料，不修改或新建任何文件',
        confirm: '修改前先确认：改动或新建文件前先说明并征得主人确认',
        full: '允许直接读写工作文件夹并执行分析任务',
      };
      if (b.permission && PERM_TEXT[b.permission]) prompt += '\n【文件与工具权限】' + PERM_TEXT[b.permission];
      const bWorkdir = String(b.workdir || '').trim();
      if (bWorkdir) prompt += '\n【Bot 工作目录】' + bWorkdir + '（产出与中间文件优先保存到此目录）';
      if (connLine) prompt += '\n' + connLine;
      return {
        id: botId || undefined,
        bot_id: botId || undefined,
        model: b.model || mm,
        role: b.role || '助理',
        bot_name: b.name || b.role || '助理',
        window_id: opts.windowId ? String(opts.windowId) : undefined,
        effort: b.effort || '',
        permission: b.permission || '',
        workdir: bWorkdir || undefined,
        skills: skills,
        expert_type: expType,
        expert_id: b.expertId || '',
        expert_name: expName,
        prompt: prompt,
      };
    });
    let reqGoal = connLine ? (goal + '\n\n' + connLine) : goal;
    try { if (new TextEncoder().encode(reqGoal).length > 11900) reqGoal = goal; } catch (e) {}
    const body = { action: 'delegate_task', goal: reqGoal, main_model: mm, children: children.length ? children : undefined, max_depth: children.length ? 1 : 0 };
    if (conns.length) body.connectors = conns.slice();
    if (opts.projectId) body.project_id = String(opts.projectId);
    if (opts.windowId) body.window_id = String(opts.windowId);
    const r = await post('/migration/ecosystem', body);
    return r.run || r;
  };

  injectEntryButtons();
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', injectEntryButtons);
  else injectEntryButtons();
  if (overlay) overlay.classList.remove('open');
  window.addEventListener('DOMContentLoaded', function(){
    document.querySelectorAll('.ah-overlay.open').forEach(function(el){ el.classList.remove('open'); });
  });
})();
