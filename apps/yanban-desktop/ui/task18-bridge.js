// Task 18 bridge: agent page (B23-B27), context ring/panel, voice dialog
// (B40/B41). All state and effects live in Rust; this file only renders real
// command results and persists through the shared preference store.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  let prefs = null;
  let controlState = null;
  let blocklist = [];
  let currentTaskId = null;
  let lastContext = null;

  async function loadPrefs() {
    try { prefs = await invoke('preferences_get'); } catch (error) { prefs = null; }
    return prefs;
  }

  function currentPrefs() {
    const base = prefs || {};
    const fromTask6 = window.__task6 && window.__task6.prefs ? window.__task6.prefs() : null;
    if (!fromTask6) return base;
    return Object.assign({}, base, { agent_team: fromTask6.agent_team, agent_economy: fromTask6.agent_economy, agent_search: fromTask6.agent_search });
  }

  /* ---------- generic modal helpers ---------- */
  function confirmDialog(title, text, okText) {
    return new Promise((resolve) => {
      const overlay = $('#confirmOverlay');
      if (!overlay) {
        if (typeof window.showModal === 'function') window.showModal({ title, text, okText: okText || '确定' }).then(resolve);
        else resolve(false);
        return;
      }
      $('#confirmTitle').textContent = title;
      $('#confirmText').textContent = text;
      const ok = $('#confirmOk');
      const cancel = $('#confirmCancel');
      const closeX = $('#confirmClose');
      const oldText = ok.textContent;
      const prevOk = ok.onclick;
      const prevCancel = cancel.onclick;
      const prevClose = closeX ? closeX.onclick : null;
      ok.textContent = okText || '确定';
      let done = false;
      const finish = (value) => {
        if (done) return;
        done = true;
        overlay.classList.remove('open');
        ok.textContent = oldText;
        ok.onclick = prevOk;
        cancel.onclick = prevCancel;
        if (closeX) closeX.onclick = prevClose;
        overlay.removeEventListener('click', onOverlay);
        document.removeEventListener('keydown', onKey, true);
        resolve(value);
      };
      const onOverlay = (event) => { if (event.target === overlay) finish(false); };
      const onKey = (event) => {
        if (event.key === 'Escape' && overlay.classList.contains('open')) {
          event.preventDefault(); event.stopPropagation(); finish(false);
        }
      };
      ok.onclick = (event) => { event.preventDefault(); event.stopPropagation(); finish(true); };
      cancel.onclick = (event) => { event.preventDefault(); event.stopPropagation(); finish(false); };
      if (closeX) closeX.onclick = (event) => { event.preventDefault(); event.stopPropagation(); finish(false); };
      overlay.addEventListener('click', onOverlay);
      document.addEventListener('keydown', onKey, true);
      overlay.classList.add('open');
      cancel.focus();
      overlay.dataset.t18 = '1';
    });
  }

  /* ================= B23-B27 agent page ================= */
  function controlSwitchHtml(on) {
    return '<button class="wb-switch' + (on ? ' on' : '') + '" id="t18ControlSwitch" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" aria-label="电脑应用操控"></button>';
  }

  function modeSegHtml(mode) {
    const labels = [['plan_only', '只规划'], ['background', '后台'], ['full', '真鼠标键盘'], ['explain', '只讲解画圈']];
    return '<div class="t18-mode-seg">' + labels.map(([id, label]) => '<button data-t18-mode="' + id + '" class="' + (mode === id ? 'on' : '') + '">' + label + '</button>').join('') + '</div>';
  }

  function blockedRowsHtml() {
    if (!blocklist.length) return '<div class="agent-blocked-empty" data-agent-blocked-empty>尚未添加应用</div>';
    return '<div class="agent-blocked-list">' + blocklist.map((app) =>
      '<div class="agent-blocked-row" data-t18-blocked="' + app.id + '"><span class="agent-blocked-ico" style="background:#7C8DA6">' + (app.app_name || '?').slice(0, 1) + '</span>' +
      '<span class="agent-blocked-name" title="' + escapeHtml(app.exe_path) + '">' + escapeHtml(app.app_name) + '</span>' +
      '<button class="wb-btn-outline btn btn-secondary" data-t18-blocked-remove="' + app.id + '">移除</button></div>').join('') + '</div>';
  }

  function escapeHtml(value) {
    return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  }

  window.smAgentHtml = function () {
    const p = currentPrefs();
    const teamOn = p.agent_team !== false;
    const economyOn = p.agent_economy !== false;
    const searchOn = p.agent_search !== false;
    const controlOn = p.agent_control === true;
    if (typeof wbGeneral !== 'undefined') {
      wbGeneral.agentTeam = teamOn ? '开启' : '关闭';
      wbGeneral.agentSearch = searchOn ? '开启' : '关闭';
      wbGeneral.agentEconomy = economyOn;
    }
    const icons = (typeof AGENT_APP_ICONS !== 'undefined' ? AGENT_APP_ICONS : []).map((entry) => '<span class="agent-app-ico" title="' + entry[0] + '" role="img" aria-label="' + entry[0] + '">' + entry[1] + '</span>').join('');
    return '<div class="wb-pers agent-page">' +
      '<div class="wb-card">' + wbRowHtml('智能体团队管理', '开启后，复杂任务（多文件/多步骤）由总控模型拆出至少 2 个子任务时自动并行编排；专家团任务不受此设置影响。', wbSelectHtml('agentTeam', ['开启', '关闭'])) + '<div class="agent-installed" id="t18TeamNote">复杂任务会在对话中显示「已拆为N个子任务」。</div></div>' +
      '<div class="wb-card">' + wbRowHtml('经济模式', '自动在上下文超过当前模型窗口 70% 时用当前模型摘要旧轮次（原文保留可展开），新任务默认优先低价可用通道。', wbSwitchHtml('agentEconomy', '经济模式')) + '<div class="agent-installed" id="t18EconomyNote">长对话触发压缩时会在对话中明确提示。</div></div>' +
      '<div class="wb-card">' + wbRowHtml('Agent全应用搜索', '统一搜索本地知识库、资料库与已连接的连接器（如腾讯文档），结果标注来源；未连接的来源会被跳过并标注原因。 <span class="agent-learn" data-agent-learn role="button" tabindex="0">了解更多</span>', wbSelectHtml('agentSearch', ['开启', '关闭'])) + '<div class="agent-apps">' + icons + '</div><div class="agent-installed" id="t18SearchScope">搜索范围以真实连接状态为准</div></div>' +
      '<div class="agent-cap"><span>电脑操控</span><span class="agent-beta">Beta</span></div>' +
      '<div class="wb-card">' +
      wbRowHtml('电脑应用操控', '安装成功后，研伴可使用电脑操控能力，你可以随时停止。使用过程中可能会截屏或读取窗口内容。', controlSwitchHtml(controlOn)) +
      '<div class="agent-installed" id="t18ControlVersion">读取内置组件版本…</div>' +
      '<div class="agent-installed" id="t18PauseNote" hidden>你已接管鼠标键盘，操控暂停。<button class="wb-btn-outline btn btn-secondary" data-t18-resume>恢复操控</button></div>' +
      '<div class="t18-control-box"><div class="t18-control-label">操控模式</div>' + modeSegHtml(p.agent_control_mode || 'plan_only') + '<div class="agent-installed" id="t18ControlModesNote">四模式会同步到语音界面与对话工具栏；Esc 随时全停。</div></div>' +
      '<div class="t18-control-box" id="t18StreamBox"><div class="t18-control-label">流式状态</div><div class="agent-installed" id="t18StreamStatus" data-t18-stream-status>读取流式状态…</div><div class="agent-installed" id="t18StreamLatency" data-t18-stream-latency></div></div>' +
      wbRowHtml('禁止研伴操作的应用', '执行层每次操控前校验目标进程路径与窗口标题，命中即拒绝并说明。', '<button class="wb-btn-outline btn btn-secondary" data-agent-add>添加应用</button><button class="wb-btn-outline btn btn-secondary" id="t18AddWindow">从运行窗口选择</button>') +
      '<div class="agent-blocked-add" id="agentBlockedAdd" hidden><input id="agentBlockedName" maxlength="80" placeholder="应用名称" aria-label="禁止操作的应用名称"><input id="agentBlockedPath" maxlength="1024" placeholder="程序完整路径（.exe）" aria-label="应用程序路径"><button class="wb-btn-outline btn btn-secondary" id="agentBlockedConfirm">添加</button></div>' +
      '<div data-agent-blocked>' + blockedRowsHtml() + '</div>' +
      '</div></div>';
  };

  async function refreshControlState(root) {
    try { controlState = await invoke('agent_control_status'); } catch (error) { controlState = null; }
    try { blocklist = await invoke('control_blocklist_list'); } catch (error) { blocklist = []; }
    const version = $('#t18ControlVersion', root);
    if (version && controlState) {
      version.textContent = '已安装内置电脑操控组件 v' + controlState.component_version + ' · 屏幕 ' + controlState.screen_width + '×' + controlState.screen_height + ' · 禁止 ' + controlState.blocklist_count + ' 个应用' + (controlState.paused ? ' · 已暂停（你已接管输入）' : '');
    }
    const pauseNote = $('#t18PauseNote', root);
    if (pauseNote && controlState) pauseNote.hidden = !controlState.paused;
    const resumeButton = $('[data-t18-resume]', root);
    if (resumeButton) resumeButton.onclick = async () => {
      try { await invoke('control_resume'); await refreshControlState(root); toast('电脑操控已恢复'); } catch (error) { toast(String(error)); }
    };
    const box = $('[data-agent-blocked]', root);
    if (box) box.innerHTML = blockedRowsHtml();
    $$('[data-t18-blocked-remove]', root).forEach((button) => {
      button.onclick = async () => {
        try { await invoke('control_blocklist_remove', { id: Number(button.dataset.t18BlockedRemove) }); await refreshControlState(root); toast('已移除，后续可操控该应用'); } catch (error) { toast(String(error)); }
      };
    });
    const sw = $('#t18ControlSwitch', root);
    if (sw && controlState) {
      sw.classList.toggle('on', !!controlState.enabled && !!controlState.authorized);
      sw.setAttribute('aria-checked', controlState.enabled && controlState.authorized ? 'true' : 'false');
      const vsMode = $('#vsControlMode');
      if (vsMode && vsMode.value !== controlState.mode) vsMode.value = controlState.mode;
      $$('[data-t18-mode]', root).forEach((item) => item.classList.toggle('on', item.dataset.t18Mode === controlState.mode));
    }
    await refreshStreamStatus(root);
  }

  let controlPollTimer = 0;
  function ensureControlPoll() {
    if (controlPollTimer) return;
    controlPollTimer = setInterval(() => {
      const box = $('#t18StreamStatus');
      if (box && box.getClientRects().length) refreshControlState(document).catch(() => {});
    }, 2200);
  }

  async function refreshStreamStatus(root) {
    let stream = null;
    try { stream = await invoke('control_stream_status'); } catch (error) { stream = null; }
    const line = $('#t18StreamStatus', root || document);
    const latency = $('#t18StreamLatency', root || document);
    if (!line) return;
    if (!stream || !stream.ok) { line.textContent = '流式状态暂时无法读取'; if (latency) latency.textContent = ''; return; }
    const modeText = stream.mode_label || (stream.mode === 'streaming' ? '流式' : stream.mode === 'screenshot_fallback' ? '截图回落' : '未运行');
    const fps = Number(stream.actual_fps || 0).toFixed(1);
    const frameAge = stream.last_frame_ms ? (Number(stream.last_frame_age_ms || 0) / 1000).toFixed(1) + ' 秒前' : '还没有变化帧';
    const reason = stream.fallback_reason ? (' · 回落原因：' + stream.fallback_reason) : (stream.skipped_reason ? (' · ' + stream.skipped_reason) : '');
    line.textContent = '当前模式：' + modeText + ' · 目标 ' + stream.target_fps + ' 帧/秒 · 实测 ' + fps + ' 帧/秒 · 最近变化帧：' + frameAge + ' · 长边 ≤ ' + stream.max_edge + ' 像素' + reason;
    if (latency) {
      const avg = stream.avg_latency || {};
      const last = stream.last_step;
      const fmt = (v) => (Number(v || 0) > 0 ? Number(v).toFixed(0) + ' 毫秒' : '—');
      const lastText = last ? ('最近一步：观察到可用 ' + fmt(last.observe_ms) + ' · 传输 ' + fmt(last.transport_ms) + ' · 推理首行 ' + fmt(last.inference_first_line_ms) + ' · 整段 ' + fmt(last.inference_total_ms) + ' · 派发执行 ' + fmt(last.dispatch_ms) + ' · 反馈新帧 ' + (last.feedback_pending ? '等待中' : fmt(last.feedback_ms))) : '最近一步：暂无（任务执行后显示真实耗时）';
      const avgText = '平均：观察 ' + fmt(avg.observe_ms) + ' · 传输 ' + fmt(avg.transport_ms) + ' · 派发 ' + fmt(avg.dispatch_ms) + ' · 已执行 ' + (stream.executed_lines || 0) + ' 条命令';
      latency.textContent = lastText + ' ｜ ' + avgText;
    }
  }

  window.initAgentUI = function (root) {
    refreshControlState(root).catch(() => {});
    ensureControlPoll();
    const sw = $('#t18ControlSwitch', root);
    if (sw) sw.onclick = async () => {
      const on = sw.classList.contains('on');
      if (on) {
        try { await invoke('agent_control_authorize', { enabled: false }); await loadPrefs(); await refreshControlState(root); toast('电脑应用操控已关闭'); } catch (error) { toast(String(error)); }
        return;
      }
      const ok = await confirmDialog('开启电脑应用操控？', '开启后研伴可截屏、读取窗口内容并注入鼠标键盘操作。发送、删除、付款、密码输入前必须逐一确认；按 Esc 可随时全停。请确认你已了解并授权。', '确认开启');
      if (!ok) return;
      try { await invoke('agent_control_authorize', { enabled: true }); await loadPrefs(); await refreshControlState(root); toast('电脑应用操控已开启'); } catch (error) { toast(String(error)); }
    };
    $$('[data-t18-mode]', root).forEach((button) => {
      button.onclick = async () => {
        try {
          await invoke('agent_control_set_mode', { mode: button.dataset.t18Mode });
          $$('[data-t18-mode]', root).forEach((item) => item.classList.toggle('on', item === button));
          await loadPrefs();
          paintControlChips();
          const voiceMode = $('#vsControlMode'); if (voiceMode) voiceMode.value = button.dataset.t18Mode;
          toast('操控模式已切换：' + button.textContent + '（重启后保持）');
        } catch (error) { toast(String(error)); }
      };
    });
    const add = $('[data-agent-add]', root);
    if (add) add.onclick = async () => {
      try {
        const path = await invoke('control_pick_exe');
        const name = path.split(/[\\/]/).pop().replace(/\.exe$/i, '');
        await invoke('control_blocklist_add', { appName: name, exePath: path });
        await refreshControlState(root);
        toast('已禁止研伴操作「' + name + '」');
      } catch (error) { if (String(error).includes('未选择')) return; toast(String(error)); }
    };
    const addWindow = $('#t18AddWindow', root);
    if (addWindow) addWindow.onclick = async () => {
      try {
        const windows = await invoke('control_windows');
        if (!windows.length) { toast('当前没有可见窗口'); return; }
        const dialog = document.createElement('dialog');
        dialog.className = 'agent-search-info';
        dialog.innerHTML = '<button type="button" class="modal-x" data-t18-win-x aria-label="取消" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button><h2 style="padding-right:32px">从运行窗口选择</h2><p>选择一个窗口，将其加入禁止列表。</p><div class="t18-window-list">' + windows.slice(0, 60).map((win, index) => '<button type="button" data-t18-win="' + index + '"><b>' + escapeHtml(win.title) + '</b><span>' + escapeHtml(win.exe_path || win.exe_name) + '</span></button>').join('') + '</div><div class="agent-search-info-foot"><button type="button" data-t18-win-cancel>取消</button></div>';
        document.body.appendChild(dialog);
        dialog.querySelectorAll('[data-t18-win]').forEach((button) => {
          button.onclick = async () => {
            const win = windows[Number(button.dataset.t18Win)];
            try {
              await invoke('control_blocklist_add', { appName: (win.exe_name || win.title).replace(/\.exe$/i, ''), exePath: win.exe_path || win.title });
              dialog.close(); dialog.remove(); await refreshControlState(root); toast('已禁止研伴操作该窗口');
            } catch (error) { toast(String(error)); }
          };
        });
        dialog.querySelector('[data-t18-win-cancel]').onclick = () => { dialog.close(); dialog.remove(); };
        dialog.querySelector('[data-t18-win-x]').onclick = () => { dialog.close(); dialog.remove(); };
        dialog.addEventListener('cancel', () => dialog.remove());
        dialog.showModal();
      } catch (error) { toast(String(error)); }
    };
    const confirm = $('#agentBlockedConfirm', root);
    if (confirm) confirm.onclick = async () => {
      const name = $('#agentBlockedName', root).value.trim();
      const path = $('#agentBlockedPath', root).value.trim();
      if (!name || !path) { toast('请填写应用名称和程序路径'); return; }
      try { await invoke('control_blocklist_add', { appName: name, exePath: path }); $('#agentBlockedAdd', root).hidden = true; await refreshControlState(root); toast('已禁止研伴操作「' + name + '」'); } catch (error) { toast(String(error)); }
    };
    const learn = $('[data-agent-learn]', root);
    if (learn) {
      const showLearn = async () => {
        let scope = null;
        try { scope = await invoke('agent_search_scope'); } catch (error) { /* fallback below */ }
        const dialog = document.createElement('dialog');
        dialog.className = 'agent-search-info';
        dialog.innerHTML = '<button type="button" class="modal-x" data-t18-learn-x aria-label="关闭" title="关闭"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button><h2 style="padding-right:32px">全应用搜索</h2>' +
          '<p><strong>搜索范围</strong>：' + escapeHtml(scope ? scope.scope : '本地知识库、资料库与已连接的连接器') + (scope && scope.connected && scope.connected.length ? '（当前已连接：' + escapeHtml(scope.connected.join('、')) + '）' : '（当前没有已连接的连接器）') + '。</p>' +
          '<p><strong>隐私</strong>：' + escapeHtml(scope ? scope.privacy : '本地索引只保存在本机、不出本机；连接器内容按该连接器的授权范围访问。') + '</p>' +
          '<p>' + escapeHtml(scope ? scope.skipped_rule : '未连接的来源会被跳过并标注原因。') + ' 关闭此开关后，统一搜索工具不可用。</p>' +
          '<div class="agent-search-info-foot"><button type="button">知道了</button></div>';
        document.body.appendChild(dialog);
        dialog.querySelector('.agent-search-info-foot button').onclick = () => { dialog.close(); dialog.remove(); };
        dialog.querySelector('[data-t18-learn-x]').onclick = () => { dialog.close(); dialog.remove(); };
        dialog.addEventListener('cancel', () => dialog.remove());
        dialog.showModal();
      };
      learn.onclick = showLearn;
      learn.onkeydown = (event) => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); showLearn(); } };
    }
    const searchNote = $('#t18SearchScope', root);
    if (searchNote) {
      invoke('agent_search_scope').then((scope) => {
        const connected = scope.connected && scope.connected.length ? scope.connected.join('、') : '当前没有已连接的连接器';
        searchNote.textContent = '搜索范围：本地知识库、资料库 + ' + connected + '（未连接来源自动跳过）';
      }).catch(() => {});
    }
  };

  /* ================= context ring + 278px panel ================= */
  const RING_CIRC = 2 * Math.PI * 6.5;
  function fmtTokens(value) {
    const amount = Number(value || 0);
    if (amount >= 1000000) return (amount / 1000000).toFixed(1) + 'M';
    if (amount >= 1000) return (amount / 1000).toFixed(1) + 'K';
    return String(Math.round(amount));
  }
  function installContextRings() {
    $$('.composer-bar').forEach((bar) => {
      if (bar.querySelector('.ctx-ring-wrap')) return;
      const wrap = document.createElement('span');
      wrap.className = 'ctx-ring-wrap';
      wrap.innerHTML = '<button class="ctx-ring" aria-label="上下文用量"><svg viewBox="0 0 16 16"><circle class="ctx-track" cx="8" cy="8" r="6.5" fill="none" stroke-width="2"></circle><circle class="ctx-arc" cx="8" cy="8" r="6.5" fill="none" stroke-width="2" stroke-linecap="round" stroke-dasharray="0 ' + RING_CIRC.toFixed(2) + '"></circle></svg></button><span class="ctx-tooltip">暂无上下文用量</span>';
      const voiceGroup = bar.querySelector('.voice-group');
      if (voiceGroup) bar.insertBefore(wrap, voiceGroup); else bar.appendChild(wrap);
      wrap.querySelector('.ctx-ring').onclick = (event) => { event.stopPropagation(); openContextPanel(); };
    });
  }
  const CONTROL_MODE_NAMES = { plan_only: '只规划', background: '后台', full: '真鼠标键盘', explain: '只讲解画圈' };
  function installControlChips() {
    $$('.composer-bar').forEach((bar) => {
      if (bar.querySelector('.t18-ctrl-chip')) return;
      const chip = document.createElement('button');
      chip.className = 't18-ctrl-chip';
      chip.type = 'button';
      chip.title = '切换电脑操控模式';
      chip.textContent = CONTROL_MODE_NAMES[(currentPrefs() || {}).agent_control_mode] || '只规划';
      chip.onclick = async (event) => {
        event.stopPropagation();
        const order = ['plan_only', 'background', 'full', 'explain'];
        const active = (currentPrefs() || {}).agent_control_mode || 'plan_only';
        const next = order[(order.indexOf(active) + 1) % order.length];
        try { await invoke('agent_control_set_mode', { mode: next }); await loadPrefs(); paintControlChips(); toast('电脑操控模式：' + CONTROL_MODE_NAMES[next]); } catch (error) { toast(String(error)); }
      };
      const anchor = bar.querySelector('.ctx-ring-wrap') || bar.querySelector('.voice-group');
      if (anchor) bar.insertBefore(chip, anchor); else bar.appendChild(chip);
    });
    paintControlChips();
  }
  function paintControlChips() {
    const p = currentPrefs() || {};
    $$('.t18-ctrl-chip').forEach((chip) => {
      chip.classList.toggle('on', p.agent_control === true);
      chip.textContent = CONTROL_MODE_NAMES[p.agent_control_mode] || '只规划';
    });
  }
  async function refreshContext() {
    installContextRings();
    installControlChips();
    let state = null;
    try { state = await invoke('session_state'); } catch (error) { return; }
    currentTaskId = state.current_task_id || null;
    let detail = null;
    if (currentTaskId) {
      try { detail = await invoke('context_detail', { taskId: currentTaskId }); } catch (error) { detail = null; }
    }
    lastContext = detail;
    const wrap = $$('.ctx-ring-wrap').find((item) => item.offsetParent !== null) || $('.ctx-ring-wrap');
    if (!wrap) return;
    const arc = wrap.querySelector('.ctx-arc');
    const tooltip = wrap.querySelector('.ctx-tooltip');
    if (!detail || !detail.total_tokens || !detail.window_tokens) {
      arc.setAttribute('stroke-dasharray', '0 ' + RING_CIRC.toFixed(2));
      tooltip.textContent = '暂无上下文用量';
      return;
    }
    const ratio = Math.max(0, Math.min(1, detail.total_tokens / detail.window_tokens));
    arc.setAttribute('stroke-dasharray', (ratio * RING_CIRC).toFixed(2) + ' ' + RING_CIRC.toFixed(2));
    tooltip.textContent = (ratio * 100).toFixed(1) + '% · ' + fmtTokens(detail.total_tokens) + ' / ' + fmtTokens(detail.window_tokens) + ' 上下文已使用';
    const panel = $('#ctxPanel');
    if (panel && panel.classList.contains('open')) renderContextPanel(detail);
  }
  function renderContextPanel(detail) {
    const pct = detail.window_tokens ? Math.min(100, detail.total_tokens / detail.window_tokens * 100) : 0;
    $('#ctxBig').textContent = detail.window_tokens ? pct.toFixed(1) + '%' : '—';
    $('#ctxSub').textContent = detail.window_tokens ? ('已使用 ' + fmtTokens(detail.total_tokens) + ' / ' + fmtTokens(detail.window_tokens)) : ('已使用 ' + fmtTokens(detail.total_tokens) + ' · 模型未报告上下文窗口');
    const colors = { system: '#7c6cf2', tools: '#2fbf71', conversation: '#f2a33a', connectors: '#8b5cf6', skills: '#ef6fa8' };
    const labels = [['system', '系统提示词'], ['tools', '工具及子智能体'], ['conversation', '对话消息'], ['connectors', '连接器及MCP'], ['skills', '技能']];
    const total = Math.max(1, detail.total_tokens);
    $('#ctxStack').innerHTML = labels.map(([key]) => '<i style="width:' + (Number(detail[key + '_tokens'] || 0) / total * 100).toFixed(2) + '%;background:' + colors[key] + '"></i>').join('');
    $('#ctxLegend').innerHTML = labels.map(([key, label]) => '<div class="ctx-legend-row"><span class="ctx-dot" style="background:' + colors[key] + '"></span><span>' + label + '</span><b>' + (Number(detail[key + '_tokens'] || 0) / total * 100).toFixed(1) + '%</b></div>').join('');
    $('#ctxWindow').textContent = (detail.window_tokens ? fmtTokens(detail.window_tokens) : '未知') + ' 上下文' + (detail.compacted_count ? ' · 已压缩 ' + detail.compacted_count + ' 条旧消息' : '');
    const slider = $('#ctxSlider'); if (slider) slider.remove();
  }
  function openContextPanel() {
    if (!currentTaskId) { toast('暂无上下文用量'); return; }
    invoke('context_detail', { taskId: currentTaskId }).then((detail) => {
      lastContext = detail;
      renderContextPanel(detail);
      const panel = $('#ctxPanel');
      const ring = $('.ctx-ring');
      const rect = (ring && ring.getBoundingClientRect) ? ring.getBoundingClientRect() : { left: 100, top: 100 };
      panel.style.left = Math.max(12, Math.min(window.innerWidth - 290, rect.left - 120)) + 'px';
      panel.style.top = Math.max(12, Math.min(window.innerHeight - 360, rect.top - 340)) + 'px';
      panel.classList.add('open');
    }).catch((error) => toast(String(error)));
  }
  $('#ctxPanelClose') && ($('#ctxPanelClose').onclick = () => $('#ctxPanel').classList.remove('open'));
  document.addEventListener('click', (event) => {
    const panel = $('#ctxPanel');
    if (!panel || !panel.classList.contains('open')) return;
    if (!event.target.closest('#ctxPanel') && !event.target.closest('.ctx-ring')) panel.classList.remove('open');
  }, true);
  setInterval(refreshContext, 1800);
  window.addEventListener('resize', () => { const panel = $('#ctxPanel'); if (panel) panel.classList.remove('open'); });

  /* ================= voice dialog B40/B41 ================= */
  const voice = { open: false, state: 'idle', status: null, pending: null, listening: false, muted: false, audio: null, speakToken: 0, turnToken: 0, prefired: false, prefinalText: '' };
  const vOverlay = $('#voiceOverlay');
  const vStatus = $('#voiceStatus');
  const vLine = $('#voiceLine');
  const vUser = $('#voiceUser');
  const vHint = $('#voiceHint');
  const vOrb = $('#voiceOrb');
  const vBars = vOrb ? Array.from(vOrb.querySelectorAll('i')) : [];
  let voiceRaf = 0;

  function setVoiceState(state, status, hint) {
    voice.state = state;
    if (vOverlay) vOverlay.dataset.state = state;
    if (status !== undefined && vStatus) vStatus.textContent = status;
    if (hint !== undefined && vHint) vHint.textContent = hint;
  }
  function orbTick(time) {
    if (!voice.open) return;
    vBars.forEach((bar, index) => {
      const center = 1 - Math.abs(index - 4) / 5.2;
      let value;
      if (voice.state === 'speaking') value = .22 + .78 * center * Math.abs(Math.sin(time / 190 + index * .85)) * (0.65 + 0.35 * Math.sin(time / 613 + index));
      else if (voice.state === 'listening') value = .30 + .70 * center * (0.10 + 0.08 * Math.sin(time / 520 + index * 1.3));
      else if (voice.state === 'thinking') value = .30 + .38 * center * (0.5 + 0.5 * Math.sin(time / 340 - index * .7));
      else value = .30 + .16 * center * (0.5 + 0.5 * Math.sin(time / 700 + index));
      bar.style.transform = 'scaleY(' + Math.max(.08, Math.min(1, value)).toFixed(3) + ')';
    });
    voiceRaf = requestAnimationFrame(orbTick);
  }
  async function loadVoiceStatus() {
    try { voice.status = await invoke('voice_status'); } catch (error) { voice.status = null; }
    return voice.status;
  }
  function fillVoiceSettings() {
    const status = voice.status;
    if (!status) return;
    const mode = $('#vsMode');
    if (mode) $$('button', mode).forEach((button) => button.classList.toggle('on', button.dataset.v === status.mode));
    const rate = $('#vsRate');
    if (rate) $$('button', rate).forEach((button) => button.classList.toggle('on', Number(button.dataset.v) === Number(status.rate)));
    const controlMode = $('#vsControlMode');
    if (controlMode) controlMode.value = (currentPrefs() || {}).agent_control_mode || 'plan_only';
    const select = $('#vsVoice');
    if (select) {
      select.innerHTML = status.presets.map((preset) => '<option value="' + preset.id + '"' + (preset.id === status.voice_id ? ' selected' : '') + (preset.available ? '' : ' disabled') + '>' + escapeHtml(preset.label) + (preset.available ? '' : '（不可用）') + '</option>').join('');
    }
    const sttEngine = $('#vsSttEngine');
    if (sttEngine) sttEngine.textContent = (status.recognition_engine || '未检测到系统语音识别') + (status.recognition_note ? ' · ' + status.recognition_note : '');
    const engineNote = $('#vsEngineNote');
    if (engineNote) engineNote.textContent = status.tts_engine_note || '';
    const model = status.model;
    if (model) {
      const stateLabel = { not_downloaded: '未下载', partial: '已断点', downloading: '下载中', verifying: '校验中', ready: '已就绪', failed: '失败' }[model.state] || model.state;
      $('#vsModelState').textContent = stateLabel + (status.tts_engine === 'voxcpm2' ? ' · 本地语音合成' : status.tts_engine === 'sapi_fallback' ? ' · 系统语音' : status.tts_engine === 'unavailable' ? ' · 语音引擎缺失' : '');
      $('#vsModelMeta').textContent = 'VoxCPM2 · ' + model.size_label + ' · ' + (model.files || []).map((file) => file.file_name).join(' + ') + (model.error ? ' · ' + model.error : '');
      $('#vsModelBar').style.width = (model.percent || 0) + '%';
      $('#vsModelDownload').disabled = model.state === 'downloading' || model.state === 'verifying' || model.ready;
      $('#vsModelCancel').disabled = !(model.state === 'downloading' || model.state === 'verifying');
      $('#vsModelDelete').disabled = model.state === 'not_downloaded' || model.state === 'downloading' || model.state === 'verifying';
    }
    const label = status.presets.find((preset) => preset.id === status.voice_id);
    const top = $('#vtModelLabel');
    if (top) top.textContent = '研伴 · VoxCPM2 · ' + (label ? label.label : '生活静姐');
    const pill = $('#voiceModelPill');
    if (pill) pill.textContent = (window.state && window.state.model) || '当前模型';
    const rec = $('#voiceHint');
    if (rec && !status.recognition_available) rec.textContent = '未检测到系统语音识别组件，可在下方打字';
  }
  async function playAudio(result) {
    return new Promise((resolve) => {
      try {
        const audio = new Audio('data:' + result.mime + ';base64,' + result.base64);
        voice.audio = audio;
        let settled = false;
        const finish = () => { if (settled) return; settled = true; resolve(); };
        audio.onended = finish;
        audio.onerror = finish;
        audio.play().catch(() => finish());
        setTimeout(finish, Math.max(2500, (result.size || 0) / 32));
      } catch (error) { resolve(); }
    });
  }
  function stopAudio() {
    if (voice.audio) { try { voice.audio.pause(); } catch (error) { /* ignore */ } voice.audio = null; }
  }
  async function speakVoice(text) {
    if (!voice.open || !text) return;
    const token = ++voice.speakToken;
    setVoiceState('speaking', '研伴正在说话', '点按任意处打断');
    if (vLine) vLine.textContent = text;
    try {
      const result = await invoke('voice_tts', { text: text.slice(0, 1200) });
      if (token !== voice.speakToken || !voice.open) return;
      await playAudio(result);
    } catch (error) {
      if (token !== voice.speakToken || !voice.open) return;
      if (vHint) vHint.textContent = '语音合成失败：' + String(error);
      await sleep(Math.min(6000, 900 + text.length * 60));
    }
    if (!voice.open || token !== voice.speakToken) return;
    setVoiceState('idle', '我在听', '直接说话就行，说完我来回答');
    startListening();
  }
  function stopRecognition() {
    voice.listening = false;
    invoke('voice_stt_stop').catch(() => {});
  }
  async function startListening() {
    if (!voice.open || voice.muted) return;
    if (voice.status && voice.status.mode === 'ptt') { setVoiceState('idle', '按住麦克风说话', '松开后我来回答'); return; }
    if (!voice.status || !voice.status.recognition_available) {
      setVoiceState('idle', '当前没有可用的语音识别', '可在下方打字继续');
      $('#voiceFallback') && $('#voiceFallback').classList.add('on');
      return;
    }
    stopRecognition();
    voice.prefired = false;
    voice.prefinalText = '';
    try {
      await invoke('voice_stt_start');
      voice.listening = true;
      setVoiceState('listening', '我在听', '直接说话就行，说完我来回答');
    } catch (error) {
      setVoiceState('idle', '语音识别启动失败', '可在下方打字继续');
      $('#voiceFallback') && $('#voiceFallback').classList.add('on');
    }
  }
  async function voiceCommand(text) {
    const compact = text.replace(/\s/g, '');
    let match = compact.match(/(?:打开|开)(?:右侧|内置)?浏览器(?:搜索|搜|查)(.+)/);
    if (match) { const query = match[1].replace(/^(一下|下)/, ''); if (window.__yanbanBrowserPanel) { window.__yanbanBrowserPanel.open(); window.__yanbanBrowserPanel.navigate(query); } return '好，我在右侧浏览器里帮你搜「' + query + '」。'; }
    if (/^(打开|开)(右侧|内置)?浏览器$/.test(compact)) { if (window.__yanbanBrowserPanel) window.__yanbanBrowserPanel.open(); return '浏览器打开了，就在右边。'; }
    if (/^(关闭|关掉)(右侧|内置)?浏览器$/.test(compact)) { if (window.__yanbanBrowserPanel) window.__yanbanBrowserPanel.close(); return '好，浏览器关上了。'; }
    const looksLikeControl = /(打开|启动|操控|输入|打字|写下|键入|保存|画圈|标注|记事本)/.test(compact);
    if (!looksLikeControl) return null;
    const p = currentPrefs() || {};
    if (!p.agent_control || !p.agent_control_authorized) return '电脑操控开关已关闭，控制工具不可用；先在设置里开启并授权。';
    try {
      const result = await invoke('control_voice_command', { text });
      if (result.handled) {
        if (result.status === 'confirmation_required') {
          const ok = await confirmDialog('危险动作需要确认', result.reason, '确认执行');
          if (!ok) { try { await invoke('control_cancel', { token: result.token }); } catch (error) { /* ignore */ } return '已取消该操作。'; }
          try { await invoke('control_confirm', { token: result.token }); } catch (error) { return '执行失败：' + String(error); }
          return '已按你的确认执行。';
        }
        const steps = (result.steps || []).map((step) => step.path ? (step.step + '：' + step.path) : (step.step === 'type' ? ('输入：' + step.text) : step.step)).join('，');
        return '已完成：' + (steps || '操控指令');
      }
      return result.reason || null;
    } catch (error) { return '没有执行：' + String(error); }
  }
  async function waitForTaskReply(taskId) {
    for (let index = 0; index < 180; index += 1) {
      await sleep(500);
      const snapshot = await invoke('session_state');
      const task = (snapshot.tasks || []).find((item) => item.id === taskId);
      if (task && (task.state === 'done' || task.state === 'failed' || task.state === 'stopped')) {
        const last = (snapshot.messages || []).slice().reverse().find((message) => message.role === 'assistant' || message.role === 'error');
        return last ? last.text : (task.state === 'done' ? '任务完成。' : '任务没有完成。');
      }
    }
    return '任务还在运行，完成后可以在对话里查看。';
  }
  async function handleVoiceTurn(text) {
    if (!voice.open) return;
    const turnToken = ++voice.turnToken;
    text = String(text || '').trim();
    if (!text) return;
    if (vUser) { vUser.textContent = text; vUser.classList.add('on'); }
    if (vLine) vLine.textContent = '';
    setVoiceState('thinking', '思考中', '');
    const direct = await voiceCommand(text);
    if (direct) {
      if (vUser) vUser.classList.remove('on');
      speakVoice(direct);
      return;
    }
    try {
      await window.sendMessage(text);
      const snapshot = await invoke('session_state');
      const taskId = snapshot.current_task_id;
      const reply = taskId ? await waitForTaskReply(taskId) : '我没有拿到任务记录。';
      if (vUser) vUser.classList.remove('on');
      if (voice.open && turnToken === voice.turnToken) speakVoice(reply);
    } catch (error) {
      if (vUser) vUser.classList.remove('on');
      speakVoice('抱歉，刚才没有发出去：' + String(error));
    }
  }
  async function openVoiceMode() {
    if (!voice.open) {
      voice.open = true;
      voice.muted = false;
      if (vOverlay) { vOverlay.hidden = false; requestAnimationFrame(() => vOverlay.classList.add('open')); }
      if (vUser) { vUser.textContent = ''; vUser.classList.remove('on'); }
      if (vLine) vLine.textContent = '';
      $('#voiceFallback') && $('#voiceFallback').classList.remove('on');
      $('#voiceMic') && $('#voiceMic').classList.remove('muted');
      cancelAnimationFrame(voiceRaf); voiceRaf = requestAnimationFrame(orbTick);
      setVoiceState('idle', '正在连接…', '');
      await loadVoiceStatus();
      fillVoiceSettings();
      setTimeout(() => { if (!voice.open) return; const call = (typeof wbGeneral !== 'undefined' && wbGeneral.persCall) ? wbGeneral.persCall + '，' : ''; speakVoice(call + '我在。想聊什么，直接说就行。'); }, 260);
    }
  }
  function closeVoiceMode() {
    if (!voice.open) return;
    voice.open = false;
    voice.turnToken += 1;
    voice.speakToken += 1;
    stopRecognition();
    stopAudio();
    cancelAnimationFrame(voiceRaf);
    $('#voiceSettings') && $('#voiceSettings').classList.remove('open');
    if (vOverlay) { vOverlay.classList.remove('open'); setTimeout(() => { vOverlay.hidden = true; }, 280); }
    setVoiceState('idle', '', '');
  }
  document.addEventListener('click', (event) => {
    const button = event.target.closest('.voice-group button');
    if (!button) return;
    event.preventDefault(); event.stopPropagation();
    openVoiceMode();
  }, true);
  function interruptSpeaking() {
    if (voice.state === 'speaking') { voice.speakToken += 1; voice.turnToken += 1; stopAudio(); setVoiceState('idle', '我在听', '点按已打断'); startListening(); return true; }
    return false;
  }
  if (vOverlay) {
    vOverlay.addEventListener('click', (event) => {
      if (event.target.closest('#voiceSettings') || event.target.closest('.voice-top') || event.target.closest('.voice-bottom') || event.target.closest('.voice-fallback')) return;
      interruptSpeaking();
    });
  }
  const voiceStage = $('#voiceStage');
  if (voiceStage) voiceStage.addEventListener('pointerdown', (event) => { event.preventDefault(); interruptSpeaking(); }, true);
  $('#voiceExit') && ($('#voiceExit').onclick = (event) => { event.stopPropagation(); closeVoiceMode(); });
  $('#voiceMic') && ($('#voiceMic').onclick = (event) => {
    event.stopPropagation();
    voice.muted = !voice.muted;
    $('#voiceMic').classList.toggle('muted', voice.muted);
    if (voice.muted) { stopRecognition(); setVoiceState('idle', '已静音', '点麦克风恢复'); }
    else { setVoiceState('idle', '我在听', ''); startListening(); }
  });
  $('#voiceMic') && ($('#voiceMic').onpointerdown = (event) => {
    if (!voice.status || voice.status.mode !== 'ptt') return;
    event.preventDefault(); event.stopPropagation();
    startListening();
  });
  $('#voiceMic') && ($('#voiceMic').onpointerup = (event) => {
    if (!voice.status || voice.status.mode !== 'ptt') return;
    event.preventDefault(); event.stopPropagation();
    stopRecognition();
  });
  $('#voicePlus') && ($('#voicePlus').onclick = (event) => {
    event.stopPropagation();
    closeVoiceMode();
    const input = $('#homeComposerWrap input[type=file]:not([webkitdirectory]), #dockComposerWrap input[type=file]:not([webkitdirectory])');
    if (input) input.click();
  });
  $('#voiceModelPill') && ($('#voiceModelPill').onclick = (event) => {
    event.stopPropagation();
    const pill = $('#voiceModelPill');
    toast('当前模型：' + (pill ? pill.textContent : '') + '（可在输入框下方切换）');
  });
  $('#voiceGear') && ($('#voiceGear').onclick = (event) => {
    event.stopPropagation();
    const panel = $('#voiceSettings');
    const open = panel.classList.toggle('open');
    $('#voiceGear').setAttribute('aria-expanded', open ? 'true' : 'false');
  });
  const voiceSettings = $('#voiceSettings');
  if (voiceSettings) {
    voiceSettings.addEventListener('click', async (event) => {
      const modeButton = event.target.closest('#vsMode button');
      if (modeButton) {
        try { await invoke('voice_set', { mode: modeButton.dataset.v }); await loadVoiceStatus(); fillVoiceSettings(); toast('说话方式已保存'); } catch (error) { toast(String(error)); }
        return;
      }
      const rateButton = event.target.closest('#vsRate button');
      if (rateButton) {
        try { await invoke('voice_set', { rate: Number(rateButton.dataset.v) }); await loadVoiceStatus(); fillVoiceSettings(); toast('语速已保存'); } catch (error) { toast(String(error)); }
        return;
      }
      if (event.target.closest('#vsModelDownload')) {
        try { await invoke('voice_model_download'); await refreshVoiceModel(); } catch (error) { toast(String(error)); }
      } else if (event.target.closest('#vsModelCancel')) {
        try { await invoke('voice_model_cancel'); await refreshVoiceModel(); } catch (error) { toast(String(error)); }
      } else if (event.target.closest('#vsModelDelete')) {
        try { await invoke('voice_model_delete'); await refreshVoiceModel(); toast('音色模型已删除，释放磁盘空间'); } catch (error) { toast(String(error)); }
      } else if (event.target.closest('#vsPreview')) {
        try { const result = await invoke('voice_preview', {}); if (voice.state !== 'speaking') await playAudio(result); } catch (error) { toast(String(error)); }
      }
    });
    voiceSettings.addEventListener('change', async (event) => {
      if (event.target.id === 'vsVoice') {
        try { await invoke('voice_set', { voiceId: event.target.value }); await loadVoiceStatus(); fillVoiceSettings(); toast('音色已保存（重启后保持）'); } catch (error) { toast(String(error)); }
      }
      if (event.target.id === 'vsControlMode') {
        try { await invoke('agent_control_set_mode', { mode: event.target.value }); await loadPrefs(); paintControlChips(); $$('[data-t18-mode]').forEach((item) => item.classList.toggle('on', item.dataset.t18Mode === event.target.value)); toast('电脑操控模式已保存（重启后保持）'); } catch (error) { toast(String(error)); }
      }
    });
  }
  async function refreshVoiceModel() {
    try { voice.status = await invoke('voice_status'); fillVoiceSettings(); } catch (error) { /* ignore */ }
  }
  tauri.event.listen('yanban://voice-model/progress', (event) => {
    const progress = event.payload || {};
    voice.status = voice.status || {};
    voice.status.model = Object.assign({}, voice.status.model || {}, { state: progress.state, percent: progress.percent, downloaded_bytes: progress.downloaded_bytes, total_bytes: progress.total_bytes });
    fillVoiceSettings();
  });
  tauri.event.listen('yanban://voice/stt', (event) => {
    const data = event.payload || {};
    if (!voice.open) return;
    if (data.status === 'ready') { voice.listening = true; setVoiceState('listening', '我在听', '直接说话就行，说完我来回答'); return; }
    if (data.status === 'partial' && data.text) {
      if (vLine) vLine.textContent = '听到：' + data.text;
      const controlPrefs = currentPrefs() || {};
      if (controlPrefs.agent_control && controlPrefs.agent_control_authorized && !voice.prefired && !voice.muted) {
        invoke('control_voice_partial', { text: data.text }).then((judge) => {
          if (judge && judge.start && !voice.prefired && voice.open) {
            voice.prefired = true;
            voice.prefinalText = data.text;
            setVoiceState('thinking', '已听到完整请求，提前开始', judge.reason || '边说边启动');
            handleVoiceTurn(data.text);
          }
        }).catch(() => {});
      }
      return;
    }
    if (data.status === 'result' && data.text) {
      stopRecognition();
      const input = $('#voiceFallbackInput');
      if (input) input.value = data.text;
      if (voice.prefired) {
        voice.prefired = false;
        const finalText = data.text;
        if (vUser) vUser.textContent = finalText;
        if (vLine) vLine.textContent = '';
        setVoiceState('thinking', '正在按完整请求继续', '已提前启动，最终转写已合并');
        return;
      }
      $('#voiceFallback') && $('#voiceFallback').classList.add('on');
      setVoiceState('idle', '已识别，可修改后发送', data.engine === 'windows_system' ? '识别引擎：Windows 系统语音识别（离线）' : '');
      if (input) input.focus();
      return;
    }
    if (data.status === 'error') {
      voice.listening = false;
      setVoiceState('idle', '语音识别不可用', data.reason || '可在下方打字继续');
      $('#voiceFallback') && $('#voiceFallback').classList.add('on');
    }
  });
  $('#voiceMicSettings') && ($('#voiceMicSettings').onclick = () => { invoke('voice_open_mic_settings').catch((error) => toast(String(error))); });
  $('#voiceFallback') && ($('#voiceFallback').onsubmit = (event) => {
    event.preventDefault();
    const input = $('#voiceFallbackInput');
    const text = input ? input.value.trim() : '';
    if (!text) return;
    input.value = '';
    handleVoiceTurn(text);
  });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && voice.open) { event.preventDefault(); closeVoiceMode(); }
  }, true);
  document.addEventListener('click', (event) => {
    if (!event.target.closest('#voiceSettings') && !event.target.closest('#voiceGear')) {
      $('#voiceSettings') && $('#voiceSettings').classList.remove('open');
    }
  }, true);

  /* ================= events: team banner + compaction ================= */
  function ensureTeamBanner() {
    ['#homeComposerWrap', '#dockComposerWrap'].forEach((selector) => {
      const wrap = $(selector);
      if (!wrap || wrap.querySelector('.team-plan-banner')) return;
      const banner = document.createElement('div');
      banner.className = 'team-plan-banner';
      banner.innerHTML = '<span class="team-plan-text"></span><button type="button">改为单跑</button>';
      wrap.insertBefore(banner, wrap.firstChild);
    });
  }
  function showTeamBanner(data) {
    ensureTeamBanner();
    const wrap = ($('#dockComposerWrap') && $('#dockComposerWrap').offsetParent ? $('#dockComposerWrap') : $('#homeComposerWrap')) || $('#homeComposerWrap');
    const banner = wrap && wrap.querySelector('.team-plan-banner');
    if (!banner) return;
    const text = banner.querySelector('.team-plan-text');
    if (data && data.fallback) { text.textContent = data.fallback; banner.classList.add('on'); setTimeout(() => banner.classList.remove('on'), 8000); return; }
    if (data && data.cancelled) { text.textContent = '团队编排已取消'; banner.classList.add('on'); setTimeout(() => banner.classList.remove('on'), 4000); return; }
    if (data && data.count) {
      text.textContent = '已拆为 ' + data.count + ' 个子任务，正在并行执行。';
      banner.classList.add('on');
      const button = banner.querySelector('button');
      button.onclick = async () => {
        try { await invoke('agent_team_cancel', { taskId: data.task_id }); text.textContent = '已改为单跑'; button.disabled = true; setTimeout(() => { banner.classList.remove('on'); button.disabled = false; }, 4000); }
        catch (error) { toast(String(error)); }
      };
      if (data.finished) setTimeout(() => banner.classList.remove('on'), 6000);
    }
  }
  tauri.event.listen('yanban://agent/team-plan', (event) => showTeamBanner(event.payload));
  tauri.event.listen('yanban://context/compacted', (event) => {
    const data = event.payload || {};
    const chat = $('#chat');
    if (!chat) return;
    const notice = document.createElement('details');
    notice.className = 'ctx-compact-notice';
    notice.innerHTML = '<summary>上下文已自动压缩（' + (data.before || 0) + ' 条旧消息已改为摘要，原文仍保留在对话中）</summary><pre></pre>';
    notice.querySelector('pre').textContent = data.summary || '';
    chat.appendChild(notice);
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
    toast('经济模式：上下文已压缩');
  });
  tauri.event.listen('yanban://control/stopped', (event) => {
    const reason = event.payload && event.payload.reason;
    if (reason === 'escape') toast('已按 Esc 全停电脑操控');
  });

  /* ================= init ================= */
  (async () => {
    await loadPrefs();
    ensureTeamBanner();
    installContextRings();
    installControlChips();
    refreshContext().catch(() => {});
    setInterval(() => {
      const box = $('#t18StreamStatus');
      if (box && box.getClientRects().length) refreshStreamStatus(document).catch(() => {});
    }, 1200);
  })();
  window.__t18 = {
    prefs: currentPrefs,
    refreshContext,
    refreshControl: () => refreshControlState(document),
    voiceStatus: () => voice.status,
    voiceOpen: () => voice.open,
    openVoiceMode,
    closeVoiceMode,
    showTeamBanner,
    blocklist: () => blocklist,
    voiceCommand,
    interruptSpeaking,
    transcribeWav: (path) => invoke('voice_stt_transcribe', { path }),
    fillRecognized: (text) => { const input = $('#voiceFallbackInput'); if (input) input.value = text; $('#voiceFallback') && $('#voiceFallback').classList.add('on'); },
    sendFallback: () => { const form = $('#voiceFallback'); if (form) form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })); },
  };
})();
