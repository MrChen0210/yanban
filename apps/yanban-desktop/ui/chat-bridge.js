// Core conversation bridge: binds the reference UI (FRONTEND-REFERENCE.html) to
// the real Tauri backend. Only the phase-1 conversation chain is wired here:
// send -> real model channel -> SSE deltas -> persisted messages; recent list
// operations; real running/unread/duration state; unlimited concurrency.
(() => {
  'use strict';

  const tauri = window.__TAURI__;
  const invoke = tauri && tauri.core && tauri.core.invoke;
  const listen = tauri && tauri.event && tauri.event.listen;
  const $ = (selector) => document.querySelector(selector);

  // Never let the reference prototype's sample rows stand in for real data.
  window.recents = [];
  window.archivedTasks = [];
  window.unreadChats = {};
  window.pinnedChats = {};
  window.chatModels = {};
  window.currentChatTitle = null;

  if (!invoke || !listen) {
    document.documentElement.dataset.yanbanBridge = 'no-tauri';
    const list = $('#recentList');
    if (list) {
      list.innerHTML = '';
      const empty = document.createElement('div');
      empty.className = 'recent-empty';
      empty.textContent = '未连接桌面核心，无法读取真实对话';
      list.appendChild(empty);
    }
    return;
  }

  document.documentElement.dataset.yanbanBridge = 'ready';

  // Login is a later phase; the reference prototype ships its login overlay
  // open by default, so keep it closed until a real AuthProvider is wired.
  const loginOverlay = document.getElementById('loginOverlay');
  if (loginOverlay) loginOverlay.classList.remove('open');

  const ESC_MAP = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ESC_MAP[ch]));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const toastError = (error) => { if (typeof window.toast === 'function') window.toast(String(error)); else console.error(error); };

  // B39：浏览器面板「添加到对话」的页面引用附件。发送时随 submit_task 一起交给模型。
  let browserAttachments = [];
  function renderBrowserAttachmentChips() {
    document.querySelectorAll('.chip-row').forEach((row) => {
      row.querySelectorAll('[data-browser-attachment]').forEach((chip) => chip.remove());
      browserAttachments.forEach((item, index) => {
        const chip = document.createElement('span');
        chip.className = 'chip';
        chip.dataset.browserAttachment = String(index);
        chip.textContent = item.name;
        chip.title = String(item.text || '').slice(0, 400);
        const remove = document.createElement('button');
        remove.type = 'button';
        remove.textContent = '×';
        remove.setAttribute('aria-label', '移除页面引用 ' + item.name);
        remove.onclick = () => { browserAttachments.splice(index, 1); renderBrowserAttachmentChips(); };
        chip.appendChild(remove);
        row.appendChild(chip);
      });
    });
  }
  window.__yanbanAddBrowserAttachment = function (item) {
    if (!item) return;
    browserAttachments.push({ name: String(item.name || '页面引用'), text: String(item.text || '') });
    renderBrowserAttachmentChips();
    toast('已添加到对话附件，发送后模型可引用页面内容');
  };
  window.__yanbanBrowserAttachments = () => browserAttachments.slice();

  const ZH_LEVEL = { none: '无', minimal: '极低', low: '低', medium: '中等', high: '高', xhigh: '极高', max: '最大', persistent: '持续' };
  const EN_LEVEL = { none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium', high: 'High', xhigh: 'Extra High', max: 'Max', persistent: 'Persistent' };
  const zhFor = (value) => ZH_LEVEL[value] || String(value || '');
  const enFor = (value) => EN_LEVEL[value] || String(value || '');

  const PERMISSION_KEYS = {
    '监督': 'supervised',
    '自动接受编辑': 'accept_edits',
    '自动': 'auto',
    '完全访问': 'full_access'
  };
  const PERMISSION_LABELS = {
    supervised: '监督',
    accept_edits: '自动接受编辑',
    auto: '自动',
    full_access: '完全访问'
  };
  const PERMISSION_DANGER_LABELS = {
    delete: '删除',
    format: '格式化',
    shutdown: '关机/重启',
    registry: '注册表',
    network_egress: '网络外发',
    system_write: '系统目录写入',
    outside_project: '项目外路径',
    destructive: '破坏性操作'
  };
  let permissionQueue = [];
  let activePermission = null;
  let permissionOverlay = null;

  let snapshot = null;
  let tasks = new Map();
  let currentTaskId = null;
  let currentTitle = null;
  let live = null;
  let runs = new Map();
  let runTickTimer = null;
  let menuTaskId = null;
  let recentMenuId = null;
  let catalog = [];
  let providers = [];
  let levels = [];
  let selected = { channel: '', model: '', modelId: '', effortId: null, effortZh: '' };
  let catalogReady = Promise.resolve();
  let refreshTimer = null;
  let refreshRunning = false;

  const extraStyle = document.createElement('style');
  extraStyle.textContent = [
    '.run-count{margin-left:6px;font-size:11px;line-height:1.4;color:var(--run-ink);background:var(--run-bg);border:1px solid rgba(74,144,217,.28);border-radius:999px;padding:1px 7px;display:none;white-space:nowrap}',
    '.msg-asst.msg-error .who span{color:var(--danger)}',
    '.msg-asst .who-ico{display:inline-flex;width:16px;height:16px;align-items:center;justify-content:center;font-size:16px;line-height:1}',
    '.msg-asst .who-ico svg{width:16px;height:16px}',
    '.msg-asst.msg-error .body{color:var(--danger)}',
    '.recent-item.is-flash{animation:bridge-flash .5s ease}',
    '@keyframes bridge-flash{0%{background:var(--run-bg)}100%{background:transparent}}',
    '.bridge-model-empty{display:inline-flex;align-items:center;gap:6px;font-size:12.5px;color:var(--sub);padding:4px 8px;border:1px solid var(--border);border-radius:999px}',
    '.perm-gate-overlay{position:fixed;inset:0;background:rgba(8,18,36,.46);display:none;align-items:center;justify-content:center;z-index:130;padding:20px}',
    '.perm-gate-overlay.open{display:flex}',
    '.perm-gate-card{width:min(430px,100%);background:var(--card);border:1px solid var(--border);border-radius:16px;box-shadow:0 24px 64px rgba(0,0,0,.30);padding:22px;color:var(--ink)}',
    '.perm-gate-head{display:flex;align-items:center;gap:11px;margin-bottom:12px}',
    '.perm-gate-badge{width:34px;height:34px;border-radius:10px;background:var(--run-bg,rgba(74,144,217,.12));color:var(--primary,#2f6db5);display:flex;align-items:center;justify-content:center;flex:0 0 auto}',
    '.perm-gate-head h3{font-size:16px;font-weight:600;margin:0;line-height:1.3}',
    '.perm-gate-sub{font-size:12px;color:var(--sub);margin-top:2px}',
    '.perm-gate-tool{font-size:13px;color:var(--sub);margin-top:2px}',
    '.perm-gate-tool b{color:var(--ink);font-weight:600}',
    '.perm-gate-summary{max-height:230px;overflow:auto;white-space:pre-wrap;word-break:break-word;font:12.5px/1.65 Consolas,"Cascadia Mono",monospace;background:var(--input,#f5f7fb);border:1px solid var(--border);border-radius:10px;padding:10px 12px;margin-top:10px}',
    '.perm-gate-meta{font-size:12px;color:var(--sub);margin-top:9px;line-height:1.6}',
    '.perm-gate-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:18px}',
    '.perm-gate-actions .sm-btn{min-width:82px}',
    '.perm-gate-approve{background:var(--primary);color:var(--on-primary)}',
    '.perm-gate-approve:hover{background:var(--primary-hover)}'
  ].join('\n');
  document.head.appendChild(extraStyle);

  function permissionLabel(key) {
    return PERMISSION_LABELS[key] || '完全访问';
  }

  function applyPermissionPreference(preferences) {
    const key = preferences && preferences.permission_mode;
    if (!window.state) return;
    window.state.perm = permissionLabel(key);
    if (typeof window.syncControls === 'function') window.syncControls();
  }

  window.permissionModeChanged = async function (label) {
    const key = PERMISSION_KEYS[label];
    if (!key) return;
    try {
      const view = await invoke('permission_mode_set', { mode: key });
      if (window.state && view && view.label) {
        window.state.perm = view.label;
        if (typeof window.syncControls === 'function') window.syncControls();
      }
    } catch (error) {
      toastError('权限模式保存失败：' + String(error));
    }
  };

  function ensurePermissionOverlay() {
    if (permissionOverlay) return permissionOverlay;
    const overlay = document.createElement('div');
    overlay.className = 'perm-gate-overlay';
    overlay.id = 'permissionOverlay';
    overlay.innerHTML =
      '<div class="perm-gate-card" role="alertdialog" aria-modal="true" aria-labelledby="permissionTitle" aria-describedby="permissionSummary">' +
        '<div class="perm-gate-head">' +
          '<span class="perm-gate-badge" aria-hidden="true"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-3.6 8-10V5l-8-3-8 3v7c0 6.4 8 10 8 10Z"/><path d="M12 8v5"/><path d="M12 16.5h.01"/></svg></span>' +
          '<div><h3 id="permissionTitle">权限</h3><div class="perm-gate-sub">工具执行前需要你的确认</div></div>' +
        '</div>' +
        '<div class="perm-gate-tool">工具：<b id="permissionTool"></b></div>' +
        '<div class="perm-gate-summary" id="permissionSummary"></div>' +
        '<div class="perm-gate-meta" id="permissionMeta"></div>' +
        '<div class="perm-gate-actions">' +
          '<button class="sm-btn" id="permissionReject" type="button">拒绝</button>' +
          '<button class="sm-btn perm-gate-approve" id="permissionApprove" type="button">批准</button>' +
        '</div>' +
      '</div>';
    document.body.appendChild(overlay);
    overlay.querySelector('#permissionReject').addEventListener('click', () => respondPermission(false));
    overlay.querySelector('#permissionApprove').addEventListener('click', () => respondPermission(true));
    permissionOverlay = overlay;
    return overlay;
  }

  function renderPermission(view) {
    activePermission = view;
    const overlay = ensurePermissionOverlay();
    overlay.querySelector('#permissionTool').textContent = (view.connector ? view.connector + ' / ' : '') + view.tool;
    overlay.querySelector('#permissionSummary').textContent = view.summary || '';
    const dangers = (view.dangers || []).map((key) => PERMISSION_DANGER_LABELS[key] || key);
    overlay.querySelector('#permissionMeta').textContent =
      '权限模式：' + (view.mode_label || permissionLabel(view.mode)) +
      (dangers.length ? ' · 风险：' + dangers.join('、') : '') +
      ' · ' + Math.max(1, Math.round((view.timeout_ms || 0) / 1000)) + ' 秒内未选择将默认拒绝';
    overlay.classList.add('open');
    const reject = overlay.querySelector('#permissionReject');
    reject.focus();
    // ask 提醒时机：请求真正显示（协调者读到）后才排未答提醒，未显示不催。
    invoke('permission_seen', { requestId: view.request_id }).catch(() => {});
    const reminderMs = Math.max(1000, Math.floor((view.timeout_ms || 60000) / 2));
    setTimeout(() => {
      if (activePermission && activePermission.request_id === view.request_id) {
        toast('仍在等待批准：' + view.tool + '（超时将默认拒绝）');
      }
    }, reminderMs);
  }

  function showNextPermission() {
    if (activePermission) return;
    const next = permissionQueue.shift();
    if (!next) {
      if (permissionOverlay) permissionOverlay.classList.remove('open');
      return;
    }
    renderPermission(next);
  }

  function closeActivePermission() {
    activePermission = null;
    if (permissionOverlay) permissionOverlay.classList.remove('open');
    showNextPermission();
  }

  async function respondPermission(allow) {
    const view = activePermission;
    if (!view) return;
    activePermission = null;
    if (permissionOverlay) permissionOverlay.classList.remove('open');
    try {
      await invoke('permission_respond', { requestId: view.request_id, allow });
    } catch (error) {
      toastError(String(error));
    }
    showNextPermission();
  }

  function onPermissionRequested(payload) {
    if (!payload || !payload.request_id) return;
    permissionQueue.push(payload);
    renderRecents();
    showNextPermission();
  }

  function onPermissionResolved(payload) {
    if (!payload || !payload.request_id) return;
    permissionQueue = permissionQueue.filter((item) => item.request_id !== payload.request_id);
    renderRecents();
    if (activePermission && activePermission.request_id === payload.request_id) {
      activePermission = null;
      if (permissionOverlay) permissionOverlay.classList.remove('open');
      if (payload.decision === 'timeout_denied') toast('等待批准超时，操作未执行');
      showNextPermission();
    }
  }

  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || !activePermission) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    respondPermission(false);
  }, true);

  function ensureRunCount() {
    let node = document.getElementById('run-count');
    if (!node) {
      const head = document.getElementById('recentHead');
      if (!head) return null;
      node = document.createElement('span');
      node.id = 'run-count';
      node.className = 'run-count';
      head.appendChild(node);
    }
    return node;
  }

  // 侧栏状态字形（TASK142）：优先级 待审批 > 需输入 > 运行中 > 失败 > 完成未读 > 空闲。
  function approvalTaskIds() {
    const ids = new Set();
    permissionQueue.forEach((item) => { if (item && item.task_id) ids.add(String(item.task_id)); });
    if (activePermission && activePermission.task_id) ids.add(String(activePermission.task_id));
    return ids;
  }
  function statusGlyph(task, approvals) {
    if (approvals.has(String(task.id))) return { kind: 'approval', label: '待审批', text: '?' };
    if (task.state === 'paused') return { kind: 'input', label: '需输入', text: '?' };
    if (task.state === 'running' || task.state === 'queued') return { kind: 'running', label: '运行中', text: '' };
    if (task.state === 'failed' || task.state === 'interrupted') return { kind: 'failed', label: task.state_label || '失败', text: '' };
    if (task.state === 'done' && task.unread) return { kind: 'done', label: '完成未读', text: '' };
    return { kind: 'idle', label: task.state_label || '空闲', text: '' };
  }
  function updateRunCount() {
    const node = ensureRunCount();
    if (!node) return;
    let running = 0;
    runs.forEach((run) => { if (run.phase === 'running') running += 1; });
    const approvals = approvalTaskIds();
    let waiting = 0;
    tasks.forEach((task) => {
      if (task.archived) return;
      const kind = statusGlyph(task, approvals).kind;
      if (kind === 'approval' || kind === 'input') waiting += 1;
    });
    const parts = [];
    if (waiting > 0) parts.push('等你 ' + waiting + ' 个');
    if (running > 0) parts.push('运行 ' + running);
    node.textContent = parts.join(' · ');
    node.style.display = parts.length ? '' : 'none';
    node.dataset.waiting = String(waiting);
  }

  function brandKey(channel, model) {
    const c = String(channel || '');
    const m = String(model || '');
    const mapped = window.__MODEL_BRAND || {};
    if (mapped[c + '|' + m]) return mapped[c + '|' + m];
    const lower = m.toLowerCase();
    if (/claude|opus|sonnet|haiku|fable/.test(lower)) return 'claude';
    if (/gemini/.test(lower)) return 'gemini';
    if (/deepseek/.test(lower)) return 'deepseek';
    if (/kimi|moonshot/.test(lower)) return 'kimi';
    if (/qwen|通义/.test(lower)) return 'qwen';
    if (/grok/.test(lower)) return 'grok';
    if (/muse/.test(lower)) return 'muse';
    if (/doubao|豆包|火山/.test(lower)) return 'doubao';
    if (/codearts|huawei|华为/.test(lower)) return 'codearts';
    if (/zhipu|glm|智谱/.test(lower)) return 'zhipu';
    if (/minimax/.test(lower)) return 'minimax';
    if (/hunyuan|混元|tencent|腾讯/.test(lower)) return 'hunyuan';
    if (/baidu|qianfan|千帆|文心/.test(lower)) return 'baidu';
    if (/antigravity|\bagy\b/.test(lower)) return 'antigravity';
    if (/workbuddy/.test(lower)) return 'workbuddy';
    if (/ollama/.test(lower)) return 'ollama';
    if (/lm studio|lmstudio/.test(lower)) return 'lmstudio';
    if (/gpt|codex|o[345](?:-|\b)/.test(lower)) return 'openai';
    if (c === 'xingchi') return 'openai';
    if (c === 'magpie') return 'magpie';
    if (c.indexOf('magpie:') === 0) {
      const group = c.slice('magpie:'.length);
      if (window.LOBE_ICONS && window.LOBE_ICONS[group]) return group;
      if (group === 'codearts') return 'codearts';
      if (group === 'workbuddy') return 'workbuddy';
      return group;
    }
    return window.LOBE_ICONS && window.LOBE_ICONS[c] ? c : '';
  }

  function modelIcon(channel, model) {
    const key = brandKey(channel, model);
    if (key && window.LOBE_ICONS && window.LOBE_ICONS[key] && typeof window.lobeIcon === 'function') {
      return window.lobeIcon(key);
    }
    const letter = String(model || channel || '·').trim().charAt(0).toUpperCase() || '·';
    return '<span class="run-ico-letter">' + esc(letter) + '</span>';
  }

  function providerIcon(channel) {
    const found = catalog.find((entry) => entry.id === channel);
    const model = found && found.models && found.models.length ? (found.models[0].display_name || found.models[0].model_id) : '';
    return modelIcon(channel, model);
  }

  function displayModel(channel, modelId) {
    const entry = catalog.find((item) => item.id === channel);
    const model = entry && entry.models.find((item) => item.model_id === modelId || item.display_name === modelId);
    return model ? (model.display_name || model.model_id) : (modelId || '');
  }

  function findModel(channel, display) {
    const entry = catalog.find((item) => item.id === channel);
    if (!entry) return null;
    return entry.models.find((model) => model.model_id === display || model.display_name === display) || null;
  }

  function levelsFor(model) {
    if (!model || !Array.isArray(model.efforts)) return [];
    return model.efforts.map((effort) => {
      const id = typeof effort === 'string' ? effort : effort.value;
      return {
        id,
        en: enFor(id),
        zh: zhFor(id),
        description: (effort && effort.description) || ''
      };
    });
  }

  function taskById(id) {
    return tasks.get(Number(id)) || null;
  }

  function findRow(id) {
    const wanted = String(id);
    let found = null;
    document.querySelectorAll('.recent-item').forEach((row) => {
      if (row.dataset.id === wanted) found = row;
    });
    return found;
  }

  function runElapsedSecs(run) {
    return Math.max(0, Math.floor((Date.now() - (run.startedAt || Date.now())) / 1000));
  }

  function runStatusHtml(run) {
    const icon = modelIcon(run.provider, run.model);
    const head = '<span class="run-line"><span class="run-ico">' + icon + '</span><span class="run-model">' + esc(run.model || run.provider || '') + '</span>';
    if (run.phase === 'running') {
      return head + '<span class="run-dot" aria-hidden="true"></span><span class="run-label">运行中</span><span class="run-time">' + runElapsedSecs(run) + 's</span></span>';
    }
    const label = run.phase === 'done' ? '已完成' : '已中止';
    return head + '<span class="run-check" aria-hidden="true">' + (run.phase === 'done' ? '✓' : '!') + '</span><span class="run-label">' + label + ' · 用时 ' + run.finalSecs + 's</span></span>';
  }

  function ensureRunTicker() {
    let anyRunning = false;
    runs.forEach((run) => { if (run.phase === 'running') anyRunning = true; });
    if (anyRunning && !runTickTimer) {
      runTickTimer = setInterval(() => {
        let still = false;
        runs.forEach((run) => {
          if (run.phase !== 'running') return;
          still = true;
          const row = findRow(run.id);
          const time = row && row.querySelector('.run-time');
          if (time) time.textContent = runElapsedSecs(run) + 's';
        });
        if (!still) {
          clearInterval(runTickTimer);
          runTickTimer = null;
        }
      }, 250);
    } else if (!anyRunning && runTickTimer) {
      clearInterval(runTickTimer);
      runTickTimer = null;
    }
  }

  function ensureRun(task) {
    if (!task || task.state !== 'running') return null;
    const key = String(task.id);
    let run = runs.get(key);
    if (!run) {
      run = {
        id: task.id,
        title: task.title,
        model: displayModel(task.channel_id, task.model),
        provider: task.channel_id,
        startedAt: task.started_at_ms || Date.now(),
        phase: 'running',
        finalSecs: 0,
        doneTimer: null
      };
      runs.set(key, run);
    } else {
      run.title = task.title;
      run.model = displayModel(task.channel_id, task.model);
      run.provider = task.channel_id;
      if (task.started_at_ms) run.startedAt = task.started_at_ms;
    }
    ensureRunTicker();
    return run;
  }

  function finishRun(task) {
    const key = String(task.id);
    const run = runs.get(key);
    if (!run || run.phase !== 'running') return;
    run.phase = task.state === 'done' ? 'done' : 'stopped';
    const duration = typeof task.duration_ms === 'number' ? task.duration_ms : (Date.now() - run.startedAt);
    run.finalSecs = Math.max(1, Math.round(duration / 1000));
    if (run.doneTimer) clearTimeout(run.doneTimer);
    run.doneTimer = setTimeout(() => {
      const current = runs.get(key);
      if (current === run) runs.delete(key);
      renderRecents();
    }, 3000);
    ensureRunTicker();
  }

  function modelIconHtml(channel, model) {
    return '<span class="recent-model-ico" title="' + esc(model) + '" aria-label="模型 ' + esc(model) + '">' + modelIcon(channel, model) + '</span>';
  }

  function renderRecents() {
    const list = $('#recentList');
    if (!list) return;
    list.innerHTML = '';
    const query = String(window.recentQuery || '').toLowerCase();
    const visible = [];
    tasks.forEach((task) => {
      if (task.archived) return;
      if (query && task.title.toLowerCase().indexOf(query) === -1) return;
      visible.push(task);
    });
    if (!visible.length) {
      const empty = document.createElement('div');
      empty.className = 'recent-empty';
      empty.textContent = query ? '没有匹配的对话' : '还没有对话';
      list.appendChild(empty);
    }
    const approvals = approvalTaskIds();
    visible.forEach((task) => {
      const run = runs.get(String(task.id));
      const glyph = statusGlyph(task, approvals);
      const row = document.createElement('div');
      row.className = 'recent-item' +
        (task.unread ? ' unread' : '') +
        (menuTaskId === task.id ? ' menu-open' : '') +
        (run ? ' has-run run-open ' + (run.phase === 'running' ? 'is-running' : 'is-done') : '');
      row.dataset.id = String(task.id);
      row.dataset.title = task.title;
      row.dataset.status = glyph.kind;

      const main = document.createElement('div');
      main.className = 'recent-main';
      if (task.pinned) {
        const pin = document.createElement('span');
        pin.className = 'pin-mark';
        pin.title = '已置顶';
        pin.innerHTML = window.PIN_ICON || '';
        main.appendChild(pin);
      }
      const glyphEl = document.createElement('span');
      glyphEl.className = 'status-glyph glyph-' + glyph.kind;
      glyphEl.title = glyph.label + (task.unread ? ' · 未读' : '');
      glyphEl.setAttribute('aria-label', glyph.label);
      glyphEl.textContent = glyph.text;
      main.appendChild(glyphEl);
      const title = document.createElement('span');
      title.className = 'recent-title';
      title.textContent = task.title;
      main.appendChild(title);
      const icon = document.createElement('span');
      icon.className = 'recent-model-ico';
      icon.title = task.model || task.channel_id;
      icon.setAttribute('aria-label', '模型 ' + (task.model || task.channel_id));
      icon.innerHTML = modelIcon(task.channel_id, task.model);
      main.appendChild(icon);
      const more = document.createElement('button');
      more.className = 'more-btn';
      more.title = '更多选项';
      more.setAttribute('aria-label', '「' + task.title + '」的更多选项');
      more.setAttribute('aria-haspopup', 'menu');
      more.innerHTML = window.ICONS.dots;
      more.onclick = (event) => {
        event.stopPropagation();
        if (window.recentMenuTitle === task.title) closeRecentMenu();
        else openRecentMenu(task.title, row);
      };
      main.appendChild(more);
      row.appendChild(main);

      if (run) {
        const status = document.createElement('div');
        status.className = 'recent-status';
        status.innerHTML = runStatusHtml(run);
        row.appendChild(status);
      }
      row.onclick = () => { if (!row.querySelector('.rename-input')) openTaskById(task.id); };
      row.oncontextmenu = (event) => { event.preventDefault(); openRecentMenu(task.title, row); };
      list.appendChild(row);
    });
    updateRunCount();
    ensureRunTicker();
  }

  function closeRecentMenu() {
    if (window.recentMenuTitle === null && menuTaskId === null) return;
    window.recentMenuTitle = null;
    menuTaskId = null;
    recentMenuId = null;
    const menu = $('#recentMenu');
    if (menu) menu.classList.remove('open');
    renderRecents();
  }

  function projectNames() {
    const recent = snapshot && snapshot.recent && snapshot.recent.state;
    if (!recent || !Array.isArray(recent.projects)) return [];
    return recent.projects.map((project) => project.name);
  }

  function openRecentMenu(title, row) {
    const task = Array.from(tasks.values()).find((item) => item.title === title);
    if (!task) return;
    window.recentMenuTitle = title;
    menuTaskId = task.id;
    recentMenuId = task.id;
    renderRecents();
    const menu = $('#recentMenu');
    if (!menu) return;
    const names = projectNames();
    menu.innerHTML =
      window.rmItem(task.pinned ? '取消置顶' : '置顶', 'P', 'pin') +
      window.rmItem('重命名', 'R', 'rename') +
      window.rmSubItem('添加到项目', 'project', names.concat(['新建项目…'])) +
      '<div class="rm-sep"></div>' +
      (task.inbox_state === 'settled' ? window.rmItem('恢复活跃', 'E', 'activate') : window.rmItem('已处理', 'E', 'settle')) +
      (task.inbox_state === 'snoozed' ? window.rmItem('取消稍后', 'S', 'activate') : window.rmItem('稍后处理', 'S', 'snooze')) +
      window.rmItem('归档', 'A', 'archive') +
      window.rmItem('删除', 'Backspace', 'delete', true);
    menu.classList.add('open');
    let liveRow = row;
    document.querySelectorAll('.recent-item').forEach((item) => { if (item.dataset.id === String(task.id)) liveRow = item; });
    const rect = liveRow.getBoundingClientRect();
    const menuHeight = menu.offsetHeight;
    let top = rect.bottom + 4;
    if (top + menuHeight > window.innerHeight - 8) top = Math.max(8, rect.top - 4 - menuHeight);
    menu.style.top = top + 'px';
    menu.style.left = Math.max(8, rect.right - menu.offsetWidth) + 'px';
    menu.querySelectorAll('.has-sub').forEach((item) => {
      item.addEventListener('click', (event) => {
        if (event.target.closest('[data-rm]')) return;
        event.stopPropagation();
        menu.querySelectorAll('.has-sub').forEach((candidate) => {
          candidate.classList.toggle('sub-open', candidate === item && !candidate.classList.contains('sub-open'));
        });
      });
    });
  }

  async function actionPin(task) {
    try {
      applySnapshot(await invoke('pin_task', { taskId: task.id, pinned: !task.pinned }));
      toast(task.pinned ? '已取消置顶' : '已置顶「' + task.title + '」');
    } catch (error) { toastError(error); }
  }

  async function actionArchive(task) {
    try {
      applySnapshot(await invoke('archive_task', { taskId: task.id, archived: true }));
      toast('已归档「' + task.title + '」');
    } catch (error) { toastError(error); }
  }

  async function actionProject(task, name) {
    if (!name) return;
    try {
      if (name === '新建项目…') {
        const created = typeof window.showModal === 'function'
          ? await window.showModal({ title: '新建项目', text: '输入新项目名称，当前对话将移动到该项目。', input: true, placeholder: '项目名称', okText: '创建项目' })
          : null;
        if (!created || !created.trim()) return;
        applySnapshot(await invoke('recent_action', { action: { kind: 'create_project', task_id: task.id, name: created.trim() } }));
        toast('已创建并移动到「' + created.trim() + '」');
        return;
      }
      const recent = snapshot && snapshot.recent && snapshot.recent.state;
      const project = recent && recent.projects.find((item) => item.name === name);
      if (!project) { toast('项目不存在'); return; }
      applySnapshot(await invoke('recent_action', { action: { kind: 'project', task_id: task.id, project_id: project.id } }));
      toast('已添加到项目「' + name + '」');
    } catch (error) { toastError(error); }
  }

  async function actionDelete(task) {
    if (typeof window.showModal === 'function') {
      const ok = await window.showModal({ title: '删除对话？', text: '将删除对话「' + task.title + '」，此操作无法撤销。', okText: '删除对话', danger: true });
      if (!ok) return;
      try {
        applySnapshot(await invoke('delete_task', { taskId: task.id }));
        if (currentTaskId === task.id) {
          currentTaskId = null;
          currentTitle = null;
          window.currentChatTitle = null;
          live = null;
          const chat = $('#chat');
          if (chat) chat.innerHTML = '';
          window.showView && window.showView('home');
        }
        toast('已删除「' + task.title + '」');
      } catch (error) { toastError(error); }
      return;
    }
    const title = $('#confirmTitle');
    const text = $('#confirmText');
    if (!title || !text) return;
    title.textContent = '删除对话？';
    text.textContent = '将删除对话「' + task.title + '」，此操作无法撤销。';
    $('#confirmOverlay').classList.add('open');
    setTimeout(() => $('#confirmCancel').focus(), 0);
    window.confirmCallback = async () => {
      try {
        applySnapshot(await invoke('delete_task', { taskId: task.id }));
        if (currentTaskId === task.id) {
          currentTaskId = null;
          currentTitle = null;
          window.currentChatTitle = null;
          live = null;
          const chat = $('#chat');
          if (chat) chat.innerHTML = '';
          window.showView && window.showView('home');
        }
        toast('已删除「' + task.title + '」');
      } catch (error) { toastError(error); }
    };
  }

  async function recentMenuAction(action, name) {
    const task = taskById(menuTaskId);
    closeRecentMenu();
    if (!task) return;
    if (action === 'pin') return actionPin(task);
    if (action === 'rename') { startRename(task.title); return; }
    if (action === 'project') return actionProject(task, name);
    if (action === 'settle' || action === 'snooze' || action === 'activate') {
      try {
        applySnapshot(await invoke('inbox_action', {
          taskId: task.id, action,
          snoozedUntilMs: action === 'snooze' ? Date.now() + 24 * 3600e3 : null
        }));
        toast(action === 'settle' ? '已处理「' + task.title + '」' : action === 'snooze' ? '已移到稍后，明天再看' : '已恢复活跃');
      } catch (error) { toastError(error); }
      return;
    }
    if (action === 'archive') return actionArchive(task);
    if (action === 'delete') return actionDelete(task);
  }

  function startRename(title) {
    let row = null;
    document.querySelectorAll('.recent-item').forEach((item) => { if (item.dataset.title === title) row = item; });
    if (!row) return;
    const span = row.querySelector('.recent-title');
    if (!span || row.querySelector('.rename-input')) return;
    const input = document.createElement('input');
    input.className = 'rename-input';
    input.value = title;
    input.setAttribute('aria-label', '重命名对话');
    span.replaceWith(input);
    input.focus();
    input.select();
    let done = false;
    const task = Array.from(tasks.values()).find((item) => item.title === title);
    async function commit(save) {
      if (done) return;
      done = true;
      const next = input.value.trim();
      if (save && next && next !== title && task) {
        try {
          const result = await invoke('rename_task', { taskId: task.id, title: next });
          applySnapshot(result);
          if (currentTaskId === task.id) {
            currentTitle = next;
            window.currentChatTitle = next;
          }
          toast('已重命名为「' + next + '」');
          return;
        } catch (error) { toastError(error); }
      }
      renderRecents();
    }
    input.addEventListener('click', (event) => event.stopPropagation());
    input.addEventListener('keydown', (event) => {
      event.stopPropagation();
      if (event.key === 'Enter') commit(true);
      else if (event.key === 'Escape') commit(false);
    });
    input.addEventListener('blur', () => commit(true));
  }

  const originalOnNav = window.onNav;
  window.onNav = function (nav) {
    if (nav.id === 'new') {
      startNewConversation();
      return;
    }
    leaveChat();
    if (typeof originalOnNav === 'function') originalOnNav(nav);
  };

  function leaveChat() {
    const wasCurrent = currentTaskId;
    currentTaskId = null;
    currentTitle = null;
    window.currentChatTitle = null;
    if (wasCurrent !== null) {
      invoke('new_task').then((result) => {
        if (currentTaskId === null) applySnapshot(result);
      }).catch(() => {});
    }
  }

  function startNewConversation() {
    leaveChat();
    window.setActiveNav && window.setActiveNav('new');
    window.showView && window.showView('home');
    const chat = $('#chat');
    if (chat) chat.innerHTML = '';
    live = null;
    if (window.innerWidth <= 760) {
      const sidebar = $('#sidebar');
      if (sidebar) sidebar.classList.add('hidden');
    }
    if (typeof window.focusComposer === 'function') window.focusComposer();
  }

  function messageNode(text, model, effort, isError, channel) {
    const node = document.createElement('div');
    node.className = 'msg-asst' + (isError ? ' msg-error' : '');
    // 回复头图标按实际回复模型的品牌（DeepSeek 显示 DeepSeek），与渠道无关，发送时定格
    node.innerHTML = '<div class="who"><span class="who-ico">' + modelIcon(channel || selected.channel, model) + '</span><span class="who-name"></span></div><div class="body"></div>';
    node.querySelector('.who-name').textContent = model + (effort ? ' · ' + effort : '');
    node.querySelector('.body').textContent = text;
    node.dataset.greeting = '正在处理…';
    return node;
  }

  function renderChat(result, task) {
    const chat = $('#chat');
    if (!chat) return;
    chat.innerHTML = '';
    const modelLabel = displayModel(task.channel_id, task.model) || task.model || task.channel_id;
    const effortLabel = zhFor(task.reasoning_effort);
    (result.messages || []).forEach((message) => {
      if (message.role === 'user') {
        const node = document.createElement('div');
        node.className = 'msg-user';
        node.dataset.index = message.index;
        node.textContent = message.text;
        chat.appendChild(node);
      } else if (message.role === 'assistant' || message.role === 'error') {
        const node = messageNode(message.text, modelLabel, effortLabel, message.role === 'error', task.channel_id);
        node.dataset.index = message.index;
        const flow = window.__yanbanFlow || {};
        if (flow.display === 'detailed' && message.reasoning) {
          const details = document.createElement('details');
          details.className = 'msg-reasoning';
          const summary = document.createElement('summary');
          summary.textContent = '思考过程（详细）';
          const body = document.createElement('div');
          body.textContent = message.reasoning;
          details.append(summary, body);
          node.querySelector('.body').before(details);
        }
        chat.appendChild(node);
      }
    });
    const generation = result.generation;
    if (task.state === 'running' && generation && generation.text) {
      const node = messageNode(generation.text, modelLabel, effortLabel, false, task.channel_id);
      node.dataset.taskId = String(task.id);
      chat.appendChild(node);
      live = {
        taskId: task.id,
        el: node.querySelector('.body'),
        seq: generation.sequence || 0,
        attempt: generation.attempt || 0,
        text: generation.text || '',
        reasoning: generation.reasoning || ''
      };
    } else {
      live = null;
    }
    if (window.ArtifactsUI && window.ArtifactsUI.attachTaskCards) {
      window.ArtifactsUI.attachTaskCards(task.id, chat);
    }
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
  }

  function applyTaskSelection(task) {
    if (!task) return;
    const model = findModel(task.channel_id, task.model) || findModelByAny(task.channel_id, task.model);
    const modelLabel = displayModel(task.channel_id, task.model) || task.model || '';
    selected.channel = task.channel_id;
    selected.model = modelLabel;
    selected.modelId = model ? model.model_id : task.model;
    levels = model ? levelsFor({ efforts: model.thinking_levels || [] }) : [];
    window.EFFORT_LEVELS = levels;
    const current = levels.find((level) => level.id === task.reasoning_effort) || levels.find((level) => level.zh === zhFor(task.reasoning_effort)) || levels[0] || null;
    selected.effortId = current ? current.id : null;
    selected.effortZh = current ? current.zh : zhFor(task.reasoning_effort);
    window.state.provider = task.channel_id;
    window.state.model = modelLabel;
    window.state.effort = selected.effortZh;
    if (typeof window.syncControls === 'function') window.syncControls();
  }

  function findModelByAny(channel, modelId) {
    const entry = catalog.find((item) => item.id === channel);
    if (!entry) return null;
    return entry.models.find((model) => model.model_id === modelId || model.display_name === modelId) || null;
  }

  async function openTaskById(id) {
    try {
      const result = await invoke('select_task', { taskId: Number(id) });
      const task = result.tasks.find((item) => item.id === Number(id));
      if (!task) { toast('找不到这项任务'); return; }
      currentTaskId = task.id;
      currentTitle = task.title;
      window.currentChatTitle = task.title;
      applySnapshot(result);
      applyTaskSelection(task);
      window.setActiveNav && window.setActiveNav('');
      window.showView && window.showView('chat');
      if (window.innerWidth <= 760) {
        const sidebar = $('#sidebar');
        if (sidebar) sidebar.classList.add('hidden');
      }
      renderChat(result, task);
      if (typeof window.focusComposer === 'function') window.focusComposer();
    } catch (error) { toastError(error); }
  }

  const WELCOME_LINES = [
    '你好，我是研伴，正在准备回答…',
    '收到，我先看一下，请稍等…',
    '正在整理思路，马上回来…',
    '嗯，我在，先让我确认一下…'
  ];

  function clearWelcome(state) {
    if (!state) return;
    if (state.welcomeTimer) { clearTimeout(state.welcomeTimer); state.welcomeTimer = null; }
    if (state.welcomeInterval) { clearInterval(state.welcomeInterval); state.welcomeInterval = null; }
  }

  function startLive(task) {
    const chat = $('#chat');
    if (!chat || !task) return;
    const modelLabel = displayModel(task.channel_id, task.model) || task.model || task.channel_id;
    const flow = window.__yanbanFlow || {};
    const welcomeOn = flow.welcome !== false;
    const node = messageNode(welcomeOn ? '' : '正在思考…', modelLabel, zhFor(task.reasoning_effort), false, task.channel_id);
    node.dataset.taskId = String(task.id);
    node.dataset.greeting = '正在处理…';
    chat.appendChild(node);
    live = {
      taskId: task.id,
      el: node.querySelector('.body'),
      seq: 0,
      attempt: 0,
      text: '',
      reasoning: '',
      firstToken: false,
      welcomeTimer: null,
      welcomeInterval: null
    };
    if (welcomeOn) {
      live.welcomeTimer = setTimeout(() => {
        if (!live || live.taskId !== task.id || live.firstToken) return;
        let index = 0;
        live.el.textContent = WELCOME_LINES[index];
        live.welcomeInterval = setInterval(() => {
          if (!live || live.taskId !== task.id || live.firstToken) { clearWelcome(live); return; }
          index = (index + 1) % WELCOME_LINES.length;
          live.el.textContent = WELCOME_LINES[index];
        }, 2800);
      }, 2000);
    }
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
  }

  function appendError(message) {
    const chat = $('#chat');
    if (!chat) return;
    const modelLabel = window.state.model || '';
    chat.appendChild(messageNode(message, modelLabel, window.state.effort || '', true, selected.channel));
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
  }

  function onDelta(payload) {
    if (!payload) return;
    const id = Number(payload.task_id);
    if (!Number.isFinite(id)) return;
    if (!live || live.taskId !== id) {
      if (currentTaskId !== id || !currentTitle) return;
      const task = taskById(id);
      if (task && task.state === 'running') {
        startLive(task);
        if (!live) return;
      } else {
        return;
      }
    }
    if (typeof payload.attempt === 'number' && payload.attempt > (live.attempt || 0)) {
      live.attempt = payload.attempt;
      live.seq = 0;
      live.text = '';
      live.reasoning = '';
    }
    if (typeof payload.seq === 'number') {
      if (payload.seq <= (live.seq || 0)) return;
      live.seq = payload.seq;
    }
    if (payload.text || payload.reasoning) {
      live.firstToken = true;
      clearWelcome(live);
    }
    if (payload.text) live.text = (live.text || '') + payload.text;
    if (payload.reasoning) live.reasoning = (live.reasoning || '') + payload.reasoning;
    if (live.el) {
      const flow = window.__yanbanFlow || {};
      live.el.textContent = live.text || (live.reasoning && flow.display === 'detailed' ? '思考中：' + live.reasoning.slice(-400) : '正在思考…');
      const chat = $('#chat');
      const scroll = $('#scroll');
      if (chat && scroll && scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 220) {
        scroll.scrollTop = scroll.scrollHeight;
      }
    }
  }

  function finalizeLive(task) {
    if (!live || live.taskId !== task.id) return;
    clearWelcome(live);
    if (snapshot && snapshot.current_task_id === task.id) {
      const last = (snapshot.messages || []).slice().reverse().find((message) => message.role === 'assistant' || message.role === 'error');
      if (last && live.el) {
        live.el.textContent = last.text;
        if (last.role === 'error') {
          const node = live.el.closest('.msg-asst');
          if (node) node.classList.add('msg-error');
        }
      }
    }
    live = null;
  }

  function syncRuns() {
    const alive = new Set();
    tasks.forEach((task) => {
      alive.add(String(task.id));
      if (task.state === 'running') ensureRun(task);
      else {
        const run = runs.get(String(task.id));
        if (run && run.phase === 'running') finishRun(task);
      }
    });
    Array.from(runs.keys()).forEach((key) => {
      if (!alive.has(key)) {
        const run = runs.get(key);
        if (run && run.doneTimer) clearTimeout(run.doneTimer);
        runs.delete(key);
      }
    });
    ensureRunTicker();
  }

  function applySnapshot(result) {
    snapshot = result;
    tasks = new Map();
    (result.tasks || []).forEach((task) => tasks.set(Number(task.id), task));
    window.unreadChats = {};
    window.pinnedChats = {};
    tasks.forEach((task) => {
      if (task.unread) window.unreadChats[task.title] = true;
      if (task.pinned) window.pinnedChats[task.title] = true;
    });
    if (currentTaskId !== null) {
      const task = tasks.get(Number(currentTaskId));
      if (!task) {
        currentTaskId = null;
        currentTitle = null;
        window.currentChatTitle = null;
        live = null;
      } else {
        currentTitle = task.title;
        window.currentChatTitle = task.title;
        if (task.state !== 'running') finalizeLive(task);
      }
    }
    window.archivedTasks = (result.tasks || []).filter((task) => task.archived).map((task) => ({
      title: task.title,
      id: task.id,
      date: typeof window.archiveDateText === 'function'
        ? window.archiveDateText(new Date(task.finished_at_ms || task.updated_at_ms || Date.now()))
        : new Date(task.finished_at_ms || task.updated_at_ms || Date.now()).toLocaleDateString('zh-CN')
    }));
    if (typeof window.refreshArchivedList === 'function') window.refreshArchivedList(document);
    syncRuns();
    renderRecents();
  }

  function scheduleRefresh() {
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(refreshSession, 120);
  }

  async function refreshSession() {
    if (refreshRunning) { scheduleRefresh(); return; }
    refreshRunning = true;
    try {
      applySnapshot(await invoke('session_state'));
    } catch (error) {
      // Keep the current view; a transient read must not blank the conversation.
    } finally {
      refreshRunning = false;
    }
  }

  async function sendMessage(text) {
    const prompt = String(text || '').trim();
    if (!prompt) return false;
    try { await catalogReady; } catch (error) { /* handled below */ }

    if (!selected.channel || !selected.modelId) {
      chooseSelection(null);
    }
    if (!selected.channel || !selected.modelId) {
      appendError('没有可用模型通道。请先确认本机 Magpie（127.0.0.1:3425）或星驰通道可用。');
      toast('没有可用模型通道');
      return false;
    }

    if (currentTaskId !== null) {
      try { applySnapshot(await invoke('session_state')); } catch (error) { /* keep the current view */ }
    }
    const existing = currentTaskId !== null ? taskById(currentTaskId) : null;
    const startNew = !existing || existing.state === 'running' || existing.state === 'paused' || existing.state === 'queued' || existing.archived;

    if (window.state.view !== 'chat' || startNew) {
      if (window.showView) window.showView('chat');
      if (window.setActiveNav) window.setActiveNav('');
      const chat = $('#chat');
      if (chat && startNew) chat.innerHTML = '';
      if (startNew) {
        currentTaskId = null;
        currentTitle = null;
        window.currentChatTitle = null;
        live = null;
      }
    }

    const userNode = document.createElement('div');
    userNode.className = 'msg-user';
    userNode.textContent = prompt;
    const chat = $('#chat');
    if (chat) chat.appendChild(userNode);
    if (typeof window.scrollBottom === 'function') window.scrollBottom();

    const effort = levels.find((level) => level.zh === window.state.effort) || levels.find((level) => level.id === selected.effortId) || null;
    selected.effortId = effort ? effort.id : null;
    selected.effortZh = effort ? effort.zh : '';
    window.state.effort = selected.effortZh;

    let result;
    try {
      result = await invoke('submit_task', {
        message: prompt,
        channelId: selected.channel,
        model: selected.modelId,
        reasoningEffort: selected.effortId,
        permissionMode: PERMISSION_KEYS[window.state.perm] || 'full_access',
        attachments: browserAttachments.concat(window.__t20ImageAttachments ? window.__t20ImageAttachments() : []),
        expertId: (window.__yanbanSelection && window.__yanbanSelection.expertId) || 'general',
        skillIds: (window.__yanbanSelection && window.__yanbanSelection.skillIds) || [],
        connectorIds: (window.__yanbanSelection && window.__yanbanSelection.connectorIds) || null,
        libraryItemIds: window.__yanbanLibraryIds ? Array.from(window.__yanbanLibraryIds) : [],
        startNew: Boolean(startNew),
        taskId: startNew ? null : currentTaskId,
        projectId: window.activeProjectId || null
      });
    } catch (error) {
      // 提交未入队：撤掉乐观用户气泡，草稿由输入框保留在可见处重试，不重复显示
      userNode.remove();
      appendError('请求失败：' + String(error));
      toastError(error);
      return false;
    }

    const task = result.tasks.find((item) => item.id === result.current_task_id);
    if (!task) {
      userNode.remove();
      appendError('后端没有返回任务记录');
      return false;
    }
    currentTaskId = task.id;
    currentTitle = task.title;
    window.currentChatTitle = task.title;
    browserAttachments = [];
    renderBrowserAttachmentChips();
    applyTaskSelection(task);
    applySnapshot(result);
    startLive(task);
    ensureRun(task);
    renderRecents();
    if (typeof window.focusComposer === 'function') window.focusComposer();
    return true;
  }

  window.openRecent = function (title) {
    const task = Array.from(tasks.values()).find((item) => item.title === title);
    if (task) openTaskById(task.id);
  };
  window.renderSearch = function (query) {
    const box = $('#searchResults');
    if (!box) return;
    box.innerHTML = '';
    const q = String(query || '').trim().toLowerCase();
    const hits = Array.from(tasks.values()).filter((task) => !task.archived && task.title.toLowerCase().indexOf(q) !== -1);
    if (!hits.length) {
      const empty = document.createElement('div');
      empty.className = 'search-empty';
      empty.textContent = '没有找到相关对话';
      box.appendChild(empty);
      return;
    }
    hits.forEach((task) => {
      const row = document.createElement('div');
      row.className = 'search-item';
      row.innerHTML = window.ICONS.chat + '<span></span>';
      row.querySelector('span').textContent = task.title;
      row.onclick = () => {
        if (typeof window.closeSearch === 'function') window.closeSearch();
        openTaskById(task.id);
      };
      box.appendChild(row);
    });
  };
  window.sendMessage = sendMessage;
  window.renderRecents = renderRecents;
  window.recentModelIcoHtml = function (taskOrTitle) {
    const task = typeof taskOrTitle === 'object'
      ? taskOrTitle
      : Array.from(tasks.values()).find((item) => item.title === taskOrTitle);
    if (!task) return '';
    return modelIconHtml(task.channel_id, task.model);
  };
  window.runStatusHtml = runStatusHtml;
  window.runElapsedSecs = runElapsedSecs;
  window.findRecentRow = function (titleOrId) {
    let found = null;
    document.querySelectorAll('.recent-item').forEach((row) => {
      if (row.dataset.id === String(titleOrId) || row.dataset.title === titleOrId) found = row;
    });
    return found;
  };
  window.openRecentMenu = openRecentMenu;
  window.closeRecentMenu = closeRecentMenu;
  window.recentMenuAction = recentMenuAction;
  window.startRename = startRename;
  window.providerIconHtml = providerIcon;
  window.modelBrandKey = brandKey;

  function modelByIdentity(channel, identity) {
    const entry = catalog.find((item) => item.id === channel);
    if (!entry) return null;
    return entry.models.find((model) => model.model_id === identity || model.display_name === identity || model.model_id === identity) || null;
  }

  function displayNameOf(model) {
    return model ? (model.display_name || model.model_id) : '';
  }

  function applyModelMaps() {
    window.__MODEL_BRAND = window.__MODEL_BRAND || {};
    window.__MODEL_SUPPORTS_FAST = window.__MODEL_SUPPORTS_FAST || {};
    catalog.forEach((channel) => {
      (channel.models || []).forEach((model) => {
        const name = displayNameOf(model);
        window.__MODEL_BRAND[channel.id + '|' + name] = model.brand_icon || '';
        window.__MODEL_BRAND[channel.id + '|' + model.model_id] = model.brand_icon || '';
        window.__MODEL_SUPPORTS_FAST[channel.id + '|' + name] = Boolean(model.supports_fast);
        window.__MODEL_SUPPORTS_FAST[channel.id + '|' + model.model_id] = Boolean(model.supports_fast);
      });
    });
  }

  function applyFavorites(settings) {
    if (!window.state) return;
    const favs = {};
    (settings && settings.favorite_models || []).forEach((favorite) => {
      const channel = providers.find((item) => item.key === favorite.channel_id);
      const model = channel && channel.models.find((item) => item.id === favorite.model);
      favs[favorite.channel_id + '|' + (model ? model.name : favorite.model)] = true;
    });
    window.state.favs = favs;
  }

  window.favoriteChanged = async function (provider, model) {
    try {
      const preferences = await invoke('model_favorite_toggle', { provider, modelId: (findModel(provider, model) || {}).model_id || model });
      applyFavorites(preferences);
      (window.controlRows || []).forEach((control) => {
        if (typeof window.renderModelList === 'function') window.renderModelList(control);
      });
    } catch (error) {
      toastError(error);
    }
  };
  window.speedChanged = function () { persistSelection(); };
  window.effortChanged = function (levelId) {
    const level = levels.find((item) => item.id === levelId) ||
      levels.find((item) => item.zh === window.state.effort) || null;
    selected.effortId = level ? level.id : null;
    selected.effortZh = level ? level.zh : '';
    if (level) window.state.effort = level.zh;
    persistSelection();
  };

  window.selectModel = function (row, item) {
    const model = modelByIdentity(item.provider.key, item.model);
    const display = model ? displayNameOf(model) : item.model;
    selected.channel = item.provider.key;
    selected.model = display;
    selected.modelId = model ? model.model_id : item.model;
    levels = model ? levelsFor({ efforts: model.thinking_levels || [] }) : [];
    window.EFFORT_LEVELS = levels;
    window.state.provider = item.provider.key;
    window.state.model = display;
    if (typeof window.syncControls === 'function') window.syncControls();
    const current = levels.find((level) => level.zh === window.state.effort) ||
      levels.find((level) => level.id === (model && model.default_thinking_level)) ||
      levels[0] || null;
    selected.effortId = current ? current.id : null;
    selected.effortZh = current ? current.zh : '';
    window.state.effort = selected.effortZh;
    if (typeof window.syncControls === 'function') window.syncControls();
    renderRecents();
    persistSelection();
    const focus = current && row.elist.querySelector('.erow[data-zh="' + current.zh + '"]');
    if (focus) focus.focus(); else row.searchInput.focus();
  };

  function statusText(channel) {
    if (channel.status === 'available' && channel.models && channel.models.length) return 'Available';
    if (channel.status === 'not_installed' || channel.status === 'unconfigured') return 'Not found';
    return 'Needs attention';
  }

  function iconForChannel(channel) {
    if (channel.id === 'magpie') return 'magpie';
    if (channel.id.indexOf('magpie:') === 0) {
      const group = channel.id.slice('magpie:'.length);
      if (window.LOBE_ICONS && window.LOBE_ICONS[group]) return group;
      return brandKey(channel.id, group);
    }
    if (window.LOBE_ICONS && window.LOBE_ICONS[channel.icon]) return channel.icon;
    return brandKey(channel.id, channel.models && channel.models.length ? channel.models[0].display_name : '');
  }

  function providersFromCatalog() {
    // 未安装/未登录/未接通的通道不进模型选择，避免点选后报错堵路；
    // 安装与登录引导在设置·模型页完成，接通后自动出现。
    return catalog.filter((channel) => channel.enabled && channel.status === 'available' && channel.models && channel.models.length).map((channel) => ({
      key: channel.id,
      name: channel.name,
      icon: iconForChannel(channel),
      glyph: '',
      color: '#1F1F1F',
      enabled: true,
      status: statusText(channel),
      detail: channel.detail || '',
      models: (channel.models || []).map((model) => ({
        name: model.display_name || model.model_id,
        id: model.model_id,
        efforts: model.thinking_levels || [],
        defaultEffort: model.default_thinking_level || null,
        supportsFast: Boolean(model.supports_fast),
        brandIcon: model.brand_icon || ''
      }))
    }));
  }

  function chooseSelection(preferences) {
    const usable = providers.filter((provider) => provider.status === 'Available' && provider.models.length);
    if (!usable.length) return false;
    let channel = null;
    let model = null;
    if (preferences) {
      channel = usable.find((item) => item.key === preferences.default_channel) || null;
      if (channel) model = channel.models.find((item) => item.id === preferences.default_model) || null;
    }
    if (!channel || !model) {
      channel = usable.find((item) => item.key.indexOf('magpie:') === 0) || usable.find((item) => item.key === 'magpie') || usable[0];
      model = channel.models[0];
    }
    const available = model ? levelsFor({ efforts: model.efforts }) : [];
    const effort = available.find((level) => level.id === (preferences && preferences.default_effort)) ||
      available.find((level) => level.id === model.defaultEffort) ||
      available[0] || null;
    selected.channel = channel.key;
    selected.model = model ? model.name : '';
    selected.modelId = model ? model.id : '';
    selected.effortId = effort ? effort.id : null;
    selected.effortZh = effort ? effort.zh : '';
    levels = available;
    window.EFFORT_LEVELS = levels;
    window.state.provider = channel.key;
    window.state.model = selected.model;
    window.state.effort = selected.effortZh;
    window.state.speed = preferences && preferences.default_speed === 'fast' ? 'Fast' : 'Standard';
    return true;
  }

  function rebuildControls() {
    const home = $('#homeControls');
    const dock = $('#dockControls');
    if (!providers.length) {
      window.T3_PROVIDERS = [];
      window.controlRows = [];
      const note = '<span class="bridge-model-empty">未检测到可用模型通道</span>';
      if (home) home.innerHTML = note;
      if (dock) dock.innerHTML = note;
      return;
    }
    window.T3_PROVIDERS = providers;
    window.EFFORT_LEVELS = levels;
    window.controlRows = [];
    if (home) {
      home.innerHTML = '';
      if (typeof window.buildControls === 'function') window.buildControls(home);
    }
    if (dock) {
      dock.innerHTML = '';
      if (typeof window.buildControls === 'function') window.buildControls(dock);
    }
    if (typeof window.syncControls === 'function') window.syncControls();
  }

  let persistTimer = null;
  function persistSelection() {
    clearTimeout(persistTimer);
    persistTimer = setTimeout(async () => {
      if (!selected.channel || !selected.modelId) return;
      try {
        await invoke('model_select', {
          provider: selected.channel,
          modelId: selected.modelId,
          thinkingLevel: selected.effortId || null,
          speed: window.state.speed === 'Fast' ? 'fast' : 'standard'
        });
      } catch (error) {
        toastError(error);
      }
    }, 250);
  }

  async function loadCatalog() {
    const result = await invoke('model_catalog');
    catalog = result.channels || [];
    applyModelMaps();
    providers = providersFromCatalog();
    let preferences = null;
    try { preferences = await invoke('preferences'); } catch (error) { /* defaults below */ }
    applyFavorites(preferences);
    applyPermissionPreference(preferences);
    if (!chooseSelection(preferences) && providers.length) {
      chooseSelection(null);
    }
    rebuildControls();
    document.documentElement.dataset.yanbanCatalog = 'ready';
    if (!providers.length) {
      toast('未发现可用模型通道：请确认本机 Magpie 或星驰配置');
    }
  }

  window.__refreshModelCatalog = async function () {
    catalog = (await invoke('model_catalog_refresh')).channels || [];
    applyModelMaps();
    providers = providersFromCatalog();
    let preferences = null;
    try { preferences = await invoke('preferences'); } catch (error) {}
    applyFavorites(preferences);
    applyPermissionPreference(preferences);
    if (!chooseSelection(preferences)) chooseSelection(null);
    rebuildControls();
    return catalog;
  };
  window.__modelProviders = function () { return providers; };
  window.__modelCatalog = function () { return catalog; };

  function attachEvents() {
    listen('task-updated', scheduleRefresh).catch(() => {});
    listen('yanban://session/changed', scheduleRefresh).catch(() => {});
    listen('yanban://task/state', scheduleRefresh).catch(() => {});
    const delta = (event) => onDelta(event && event.payload);
    listen('task-stream', delta).catch(() => {});
    listen('yanban://task/delta', delta).catch(() => {});
    listen('yanban://task/tool', (event) => { if (typeof window.__yanbanOnTool === 'function') window.__yanbanOnTool(event && event.payload); }).catch(() => {});
    listen('yanban://permission/request', (event) => onPermissionRequested(event && event.payload)).catch(() => {});
    listen('yanban://permission/resolved', (event) => onPermissionResolved(event && event.payload)).catch(() => {});
    listen('yanban://permission/mode', () => {
      invoke('preferences').then((preferences) => applyPermissionPreference(preferences)).catch(() => {});
    }).catch(() => {});
  }

  ['homeControls', 'dockControls'].forEach((id) => {
    const root = document.getElementById(id);
    if (!root) return;
    root.addEventListener('click', (event) => {
      if (!event.target.closest('.erow')) return;
      const level = levels.find((item) => item.zh === window.state.effort) || null;
      selected.effortId = level ? level.id : null;
      selected.effortZh = level ? level.zh : '';
      persistSelection();
    });
  });

  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && currentTaskId !== null) {
      invoke('select_task', { taskId: currentTaskId }).then((result) => applySnapshot(result)).catch(() => {});
    }
  });

  // The settings data page lists real archived tasks; its prototype restore
  // buttons only touched the mock arrays, so route them to the real backend.
  document.addEventListener('click', (event) => {
    const restore = event.target.closest('[data-arch-restore]');
    const remove = event.target.closest('[data-arch-delete]');
    if (!restore && !remove) return;
    const index = Number(((restore || remove).dataset.archRestore !== undefined)
      ? (restore || remove).dataset.archRestore
      : (restore || remove).dataset.archDelete);
    const item = (window.archivedTasks || [])[index];
    if (!item || item.id === undefined) return;
    event.preventDefault();
    event.stopPropagation();
    if (restore) {
      invoke('archive_task', { taskId: item.id, archived: false })
        .then((result) => { applySnapshot(result); toast('已恢复「' + item.title + '」到最近列表'); })
        .catch(toastError);
      return;
    }
    const title = $('#confirmTitle');
    const text = $('#confirmText');
    if (!title || !text) return;
    title.textContent = '删除归档任务？';
    text.textContent = '将永久删除归档任务「' + item.title + '」，此操作无法撤销。';
    $('#confirmOverlay').classList.add('open');
    window.confirmCallback = () => {
      invoke('delete_task', { taskId: item.id })
        .then((result) => { applySnapshot(result); toast('已删除「' + item.title + '」'); })
        .catch(toastError);
    };
  }, true);

  window.YanbanChat = {
    openTaskById: openTaskById,
    currentTaskId: function () { return currentTaskId; },
    currentTitle: function () { return currentTitle; }
  };

  async function boot() {
    providers = [];
    rebuildControls();
    renderRecents();
    catalogReady = loadCatalog().catch((error) => {
      toastError('模型通道探测失败：' + String(error));
      providers = [];
      rebuildControls();
      document.documentElement.dataset.yanbanCatalog = 'failed';
    });
    try {
      applySnapshot(await invoke('new_task'));
    } catch (error) {
      toastError(error);
    }
    await catalogReady;
    attachEvents();
    renderRecents();
  }

  boot();
})();