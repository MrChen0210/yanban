// 内置共享浏览器（ego 页面识别机制）：一个浏览器环境、一套实时登录态，人与模型共用。
// 模型/助理通过 yanban_browser_*（本地 MCP）读取 DOM Snapshot（@N 元素引用）并精准点击/输入；
// 面板负责展示模型看到的页面元素、手动导航、偶尔人工登录以及一键把当前网页交给当前对话分析。
(() => {
  'use strict';
  const $ = (s, r) => (r || document).querySelector(s);
  const esc = (v) => String(v == null ? '' : v).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };
  const SHARED_NAME = '研伴浏览器';

  async function api(action, extra) {
    const res = await fetch('/migration/browser', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action }, extra || {})),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok || data.ok === false) throw new Error(data.error || ('浏览器请求失败 ' + res.status));
    if (action === 'act' && data.result && data.result.ok === false) {
      throw new Error(data.result.error || '元素操作失败');
    }
    return data;
  }

  let spaces = [];
  let currentId = null;
  let open = false;
  let poll = null;
  let busy = false;
  let snapData = null; // { title, url, content, truncated, updatedAt }
  let viewMode = 'els'; // 'els' | 'raw'
  let selectedRef = 0;

  const toggle = document.createElement('button');
  toggle.className = 'bp-toggle';
  toggle.id = 'bpToggle';
  toggle.type = 'button';
  toggle.setAttribute('aria-label', '打开内置浏览器');
  toggle.setAttribute('aria-expanded', 'false');
  toggle.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/></svg><span class="bp-tip" role="tooltip">共享浏览器（模型可读可操作）&nbsp;&nbsp;Ctrl+Shift+B</span>';
  const topbar = document.querySelector('.topbar');
  if (topbar) topbar.appendChild(toggle);

  const aside = document.createElement('aside');
  aside.className = 'browser-panel';
  aside.id = 'browserPanel';
  aside.setAttribute('aria-label', '内置共享浏览器');
  aside.setAttribute('aria-hidden', 'true');
  aside.innerHTML =
    '<div class="bp-resize" id="bpResize" role="separator" aria-orientation="vertical" tabindex="0" aria-label="左右拉伸调整浏览器面板宽度" title="左右拖动调整宽度，双击恢复默认"><i class="bp-resize-grip" aria-hidden="true"></i></div>' +
    '<div class="bp-inner">' +
      '<div class="bp-toolbar">' +
        '<button class="bp-tbtn" id="bpBack" aria-label="后退" title="后退"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m14.5 5.5-6.5 6.5 6.5 6.5"/></svg></button>' +
        '<button class="bp-tbtn" id="bpFwd" aria-label="前进" title="前进"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m9.5 5.5 6.5 6.5-6.5 6.5"/></svg></button>' +
        '<form class="bp-addr" id="bpAddrForm"><svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg><input id="bpAddr" type="text" placeholder="输入网址或搜索词，打开网页供模型读取分析" autocomplete="off" spellcheck="false" aria-label="输入网址或搜索词"></form>' +
        '<button class="bp-tbtn" id="bpReload" aria-label="刷新网页" title="刷新网页"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M20 12a8 8 0 1 1-2.3-5.6M20 3.5V8h-4.5"/></svg></button>' +
        '<button class="bp-tbtn" id="bpClose" aria-label="收起浏览器面板" title="收起面板（网页保持打开）"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg></button>' +
      '</div>' +
      '<div class="bp-shared-bar">' +
        '<span class="bp-live-dot" aria-hidden="true"></span><span class="bp-shared-title">共享浏览器</span><span class="bp-shared-sub" id="bpSharedState">同一登录环境 · 模型与主人共用</span>' +
        '<div class="bp-shared-acts"><button type="button" id="bpSendToChat" class="bp-btn-sm primary" title="把当前网页内容填入当前任务输入框">交给当前对话分析</button><button type="button" id="bpCopyPrompt" class="bp-btn-sm" title="复制模型自动操控浏览器的标准指令">模型指令</button></div>' +
      '</div>' +
      '<div class="bp-tabs" id="bpTabs" role="tablist" aria-label="浏览器标签页"></div>' +
      '<div class="bp-body">' +
        '<div class="bp-viewbar">' +
          '<div class="bp-viewseg" role="tablist" aria-label="页面读取视图">' +
            '<button type="button" class="on" data-bp-view="els" role="tab" aria-selected="true">页面元素</button>' +
            '<button type="button" data-bp-view="raw" role="tab" aria-selected="false">结构原文</button>' +
          '</div>' +
          '<button type="button" id="bpSnapBtn" class="bp-btn-sm">读取最新页面</button>' +
        '</div>' +
        '<div id="bpElsPane" class="bp-els-pane">' +
          '<div class="bp-meta-row"><span id="bpSnapMeta">尚未读取页面</span></div>' +
          '<div class="bp-filter-row"><input id="bpElFilter" type="text" placeholder="筛选按钮、输入框、链接或 @编号…" autocomplete="off" aria-label="筛选页面元素"></div>' +
          '<div class="bp-el-list" id="bpElList"><div class="bp-empty">在上方输入网址回车，或打开共享浏览器窗口后点「读取最新页面」。模型看到的就是这份元素结构。</div></div>' +
          '<div class="bp-fill-row" title="先点选一个输入框元素，再输入文字填入">' +
            '<input id="bpFillRef" type="text" inputmode="numeric" placeholder="@编号" aria-label="元素编号">' +
            '<input id="bpFillText" type="text" placeholder="填入文字…" aria-label="要填入的文字">' +
            '<button type="button" id="bpFillBtn">填入</button>' +
            '<button type="button" id="bpFillSubmitBtn" class="primary">填入回车</button>' +
          '</div>' +
          '<div class="bp-page-ops">' +
            '<span class="bp-ops-hint">操作当前页面：</span>' +
            '<button type="button" id="bpScrollDown">向下滚动</button><button type="button" id="bpScrollUp">向上滚动</button>' +
            '<span class="bp-page-tip">网页窗口可人工登录/浏览，模型始终可操作</span>' +
          '</div>' +
        '</div>' +
        '<div id="bpRawPane" class="bp-raw-pane" hidden>' +
          '<div class="bp-raw-head"><span>模型读取到的原始 DOM Snapshot（@N 为可交互元素）</span><button type="button" id="bpCopySnap" class="bp-btn-sm">复制结构</button></div>' +
          '<pre class="bp-snap" id="bpSnap">还没有读取到页面结构。打开网页后点「读取最新页面」。</pre>' +
        '</div>' +
      '</div>' +
    '</div>';
  const app = document.querySelector('.app');
  if (app) app.appendChild(aside);

  // ---------- 只在可以开始任务的地方显示 ----------
  function isShown(el) {
    if (!el) return false;
    const cs = getComputedStyle(el);
    return cs.display !== 'none' && cs.visibility !== 'hidden' && el.getClientRects().length > 0;
  }
  function anyBlockingModalOpen() {
    const ids = ['loginOverlay', 'settingsOverlay', 'projOverlay', 'plugOverlay', 'memOverlay', 'artRenameOverlay',
      'orchBotOverlay', 'orchBotSettingsOverlay', 'orchRoomMgrOverlay', 'orchBotTeamOverlay', 'orchWinConnOverlay', 'orchWinConfirmOverlay',
      'bthEditorOverlay', 'cpOverlay', 'guideOverlay', 'yaProjArchModal', 'confirmOverlay'];
    for (const id of ids) { const el = document.getElementById(id); if (el && !el.hidden && isShown(el)) return true; }
    return false;
  }
  function isTaskContext() {
    if (anyBlockingModalOpen()) return false;
    const lp = document.getElementById('libraryPage'), bp = document.getElementById('botHubPage');
    if (lp && !lp.hidden && isShown(lp)) return false;
    if (bp && !bp.hidden && isShown(bp)) return false;
    const st = window.state || {};
    // 项目窗口（打开具体项目，而不是项目列表页）
    const pp = document.getElementById('projectsPage'), ov = document.getElementById('orchView');
    if (pp && pp.classList.contains('on') && ov && isShown(ov) && (pp.classList.contains('orch-on') || getComputedStyle(ov).display !== 'none')) {
      const pb = document.getElementById('projBody');
      if (!pb || !isShown(pb)) return true;
    }
    // 对话窗口
    const chat = document.getElementById('chat');
    if (st.view === 'chat' && chat && chat.classList.contains('on')) return true;
    // 新建窗口（首页）
    const home = document.getElementById('home'), activeNav = document.querySelector('#nav .nav-item.active');
    if (st.view === 'home' && home && getComputedStyle(home).display !== 'none' && (!activeNav || activeNav.dataset.id === 'new')) return true;
    // 助理协作（任务讨论与派发窗口）
    const cp = document.getElementById('collabPage');
    if (st.view === 'collab' && cp && cp.classList.contains('on')) return true;
    return false;
  }

  let syncRaf = 0;
  function syncVisibility() {
    const ok = isTaskContext();
    const disp = ok ? '' : 'none';
    if (toggle.style.display !== disp) toggle.style.display = disp;
    if (toggle.hidden === ok) toggle.hidden = !ok;
    if (!ok && open) setOpen(false);
  }
  function scheduleSync() {
    if (syncRaf) return;
    syncRaf = requestAnimationFrame(() => { syncRaf = 0; syncVisibility(); });
  }
  if (window.MutationObserver) {
    const mo = new MutationObserver(scheduleSync);
    mo.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['class', 'style', 'hidden'] });
  }
  document.addEventListener('click', () => setTimeout(scheduleSync, 0), true);
  window.addEventListener('hashchange', scheduleSync);
  setInterval(scheduleSync, 1200);
  syncVisibility();

  // ---------- 左右拉伸（保留原机制） ----------
  const WIDTH_KEY = 'yb-browser-panel-width';
  const DEFAULT_W = 680;
  const MIN_W = 320;
  const RESERVE_MAIN_W = 300;
  const resizeHandle = $('#bpResize');
  let panelW = DEFAULT_W;

  function sideWidth() {
    const sb = document.querySelector('.sidebar');
    if (sb) {
      const r = sb.getBoundingClientRect(), cs = getComputedStyle(sb);
      if (cs.display !== 'none' && r.width > 0) return r.width;
    }
    return 0;
  }
  function isOverlayMode() { const vw = window.innerWidth; return vw <= 1280 && vw > 760; }
  function bounds() {
    const vw = window.innerWidth;
    if (vw <= 760) return { min: MIN_W, max: vw };
    if (isOverlayMode()) return { min: MIN_W, max: Math.max(MIN_W, Math.round(vw * 0.86)) };
    const maxByMain = vw - sideWidth() - RESERVE_MAIN_W;
    return { min: MIN_W, max: Math.max(MIN_W, maxByMain) };
  }
  function defaultWidth() {
    const vw = window.innerWidth;
    if (vw <= 760) return vw;
    if (isOverlayMode()) return Math.min(DEFAULT_W, Math.round(vw * 0.78));
    return Math.max(MIN_W, Math.min(DEFAULT_W, vw - sideWidth() - 420));
  }
  function clampWidth(px) {
    const b = bounds(), n = Number(px);
    if (!Number.isFinite(n)) return Math.round(defaultWidth());
    return Math.round(Math.min(b.max, Math.max(b.min, n)));
  }
  function savedWidth() {
    try {
      const raw = localStorage.getItem(WIDTH_KEY);
      if (!raw) return null;
      const n = Number(raw);
      return Number.isFinite(n) && n > 0 ? n : null;
    } catch (e) { return null; }
  }
  function applyWidth(px, persist) {
    panelW = clampWidth(px);
    aside.style.setProperty('--bp-w', panelW + 'px');
    const b = bounds();
    if (resizeHandle) {
      resizeHandle.setAttribute('aria-valuemin', String(b.min));
      resizeHandle.setAttribute('aria-valuemax', String(b.max));
      resizeHandle.setAttribute('aria-valuenow', String(panelW));
    }
    if (persist) { try { localStorage.setItem(WIDTH_KEY, String(panelW)); } catch (e) {} }
    return panelW;
  }
  applyWidth(savedWidth() || defaultWidth(), false);

  if (resizeHandle) {
    let dragState = null;
    const endDrag = (ev) => {
      if (!dragState) return;
      dragState = null;
      aside.classList.remove('dragging');
      document.body.style.removeProperty('cursor');
      try { if (ev && ev.pointerId != null && resizeHandle.hasPointerCapture(ev.pointerId)) resizeHandle.releasePointerCapture(ev.pointerId); } catch (e) {}
      applyWidth(panelW, true);
    };
    resizeHandle.addEventListener('pointerdown', (e) => {
      if (e.button !== 0 || window.innerWidth <= 760) return;
      e.preventDefault(); e.stopPropagation();
      dragState = { startX: e.clientX, startW: panelW };
      aside.classList.add('dragging');
      document.body.style.cursor = 'col-resize';
      try { resizeHandle.setPointerCapture(e.pointerId); } catch (err) {}
    });
    window.addEventListener('pointermove', (e) => {
      if (!dragState) return;
      applyWidth(dragState.startW - (e.clientX - dragState.startX), false);
    });
    window.addEventListener('pointerup', endDrag);
    window.addEventListener('pointercancel', endDrag);
    resizeHandle.addEventListener('lostpointercapture', endDrag);
    resizeHandle.addEventListener('dblclick', (e) => { e.preventDefault(); applyWidth(defaultWidth(), true); toast('浏览器面板已恢复默认宽度'); });
    resizeHandle.addEventListener('keydown', (e) => {
      const step = e.shiftKey ? 80 : 24;
      if (e.key === 'ArrowLeft') { e.preventDefault(); applyWidth(panelW + step, true); }
      else if (e.key === 'ArrowRight') { e.preventDefault(); applyWidth(panelW - step, true); }
      else if (e.key === 'Home' || e.key === 'Enter') { e.preventDefault(); applyWidth(defaultWidth(), true); }
    });
  }
  let resizeRaf = 0;
  window.addEventListener('resize', () => {
    if (resizeRaf) cancelAnimationFrame(resizeRaf);
    resizeRaf = requestAnimationFrame(() => { resizeRaf = 0; applyWidth(panelW, true); scheduleSync(); });
  });

  // ---------- 单一共享 Space ----------
  function isLiveShared(s) { return s && s.state !== 'stopped' && !s.isolated; }
  function current() {
    return spaces.find((s) => s.id === currentId && isLiveShared(s)) ||
      spaces.find((s) => s.name === SHARED_NAME && isLiveShared(s)) ||
      spaces.find(isLiveShared) || null;
  }

  function render() {
    const cur = current();
    if (cur) currentId = cur.id;
    const sub = $('#bpSharedState');
    if (sub) sub.textContent = cur
      ? (cur.state === 'user-control' ? '状态同步中…' : '同一登录环境 · 模型与主人共用')
      : '打开网页后自动创建共享环境';
    const tabs = $('#bpTabs');
    tabs.innerHTML = cur ? (cur.tabs || []).map((t) =>
      '<div class="bp-tab' + (t.active ? ' on' : '') + '" role="tab" data-tab="' + esc(t.target_id) + '" title="' + esc(t.url) + '">' +
      '<span class="bp-tt">' + esc(t.title || t.url || '新标签页') + '</span>' +
      '<button type="button" class="bp-tx" data-close-tab="' + esc(t.target_id) + '" aria-label="关闭标签页">×</button></div>'
    ).join('') + '<button type="button" class="bp-newtab-btn" id="bpNewTab" aria-label="新建标签页" title="在同一浏览器新开标签">＋</button>' : '';
    tabs.querySelectorAll('[data-tab]').forEach((el) => {
      el.onclick = (e) => { if (e.target.closest('[data-close-tab]')) return; switchTab(cur.id, el.dataset.tab); };
    });
    tabs.querySelectorAll('[data-close-tab]').forEach((b) => {
      b.onclick = (e) => { e.stopPropagation(); closeTab(cur.id, b.dataset.closeTab); };
    });
    const nt = $('#bpNewTab');
    if (nt) nt.onclick = () => openNewTab('');
    const activeTab = cur && (cur.tabs || []).find((t) => t.active);
    if (activeTab && document.activeElement !== $('#bpAddr')) $('#bpAddr').value = activeTab.url || '';
  }

  async function refresh() {
    try {
      const data = await api('state');
      spaces = data.spaces || [];
      // 若历史 Space 曾被接管卡在 user-control，自动交还使模型可用（同一环境不分你我）
      const cur = current();
      if (cur && cur.state === 'user-control') {
        try { await api('resume', { space_id: cur.id }); cur.state = 'agent'; } catch (e) {}
      }
      render();
    } catch (e) { /* 静默 */ }
  }

  async function ensureSharedSpace(createIfMissing, url) {
    await refresh();
    let cur = current();
    if (!cur && createIfMissing) {
      const d = await api('create_space', { name: SHARED_NAME, url: url || '', isolated: false });
      if (d.spaces) spaces = d.spaces;
      if (d.space_id) currentId = d.space_id;
      if (!spaces.length) await refresh();
      cur = current();
    }
    return cur;
  }

  async function call(action, extra) {
    if (busy) return null;
    busy = true;
    try {
      const data = await api(action, extra);
      if (data.spaces) spaces = data.spaces;
      if (data.space_id) currentId = data.space_id;
      render();
      return data;
    } catch (e) { toast(e.message); return null; }
    finally { busy = false; }
  }

  async function openUrlInShared(rawUrl, newTab) {
    const url = String(rawUrl || '').trim();
    const cur = await ensureSharedSpace(true, newTab ? '' : url);
    if (!cur) return;
    if (!url && newTab) { await call('new_tab', { space_id: cur.id, url: '' }); await snapshot(true); return; }
    if (!url) { toast('先输入网址或搜索词'); $('#bpAddr').focus(); return; }
    const d = await call(newTab ? 'new_tab' : 'navigate', { space_id: cur.id, url });
    if (d) await snapshot(true);
  }
  async function openNewTab(url) { await openUrlInShared(url || '', true); }
  async function switchTab(spaceId, targetId) {
    if (await call('select_tab', { space_id: spaceId, target_id: targetId })) await snapshot(true);
  }
  async function closeTab(spaceId, targetId) {
    if (await call('close_tab', { space_id: spaceId, target_id: targetId })) await snapshot(true);
  }

  // ---------- 页面 Snapshot（DOM 结构识别） ----------
  function parseElements(content) {
    const out = [];
    String(content || '').split('\n').forEach((line) => {
      const m = line.match(/^\s*@(\d+)\s+(\S+)(?:\s+"([^"]*)")?(.*)$/);
      if (m) out.push({ ref: Number(m[1]), role: m[2] || 'el', name: m[3] || '', extra: (m[4] || '').trim(), raw: line.trim() });
    });
    return out;
  }
  function roleLabel(role) {
    if (role === 'button') return { txt: '按钮', cls: 'b' };
    if (role === 'textbox' || role === 'searchbox') return { txt: '输入框', cls: 't' };
    if (role === 'link') return { txt: '链接', cls: 'l' };
    if (role === 'combobox') return { txt: '下拉框', cls: 'c' };
    if (role === 'checkbox' || role === 'radio' || role === 'switch') return { txt: '选项', cls: 'k' };
    return { txt: role || '元素', cls: 'o' };
  }

  function renderSnapshot() {
    const meta = $('#bpSnapMeta'), listEl = $('#bpElList'), pre = $('#bpSnap');
    if (!snapData) {
      meta.textContent = '尚未读取页面';
      pre.textContent = '还没有读取到页面结构。打开网页后点「读取最新页面」。';
      return;
    }
    const all = parseElements(snapData.content);
    const buttons = all.filter((e) => e.role === 'button').length;
    const inputs = all.filter((e) => e.role === 'textbox' || e.role === 'combobox').length;
    const links = all.filter((e) => e.role === 'link').length;
    const timeStr = snapData.updatedAt ? new Date(snapData.updatedAt).toLocaleTimeString('zh-CN', { hour12: false }) : '';
    meta.textContent = '可交互 ' + all.length + ' 个（按钮 ' + buttons + ' · 输入 ' + inputs + ' · 链接 ' + links + '）' + (snapData.truncated ? ' · 长页已截断' : '') + (timeStr ? ' · ' + timeStr : '');

    // 原文视图
    pre.innerHTML = (esc(snapData.title) + '  ' + esc(snapData.url) + '\n').replace(/\n/g, '<br>') +
      String(snapData.content || '').split('\n').map((line) => {
        const m = line.match(/@(\d+)/);
        return m ? '<span class="bp-ref-line" data-ref="' + m[1] + '" title="选中此元素">' + esc(line) + '</span>' : esc(line);
      }).join('\n') + (snapData.truncated ? '\n…（Snapshot 已截断）' : '');
    pre.querySelectorAll('[data-ref]').forEach((el) => {
      el.onclick = () => selectRef(Number(el.dataset.ref));
    });

    // 元素列表视图（保留滚动与筛选）
    const keepTop = listEl.scrollTop, q = String($('#bpElFilter').value || '').trim().toLowerCase();
    const shown = all.filter((e) => !q || (e.name + ' ' + e.role + ' @' + e.ref + ' ' + e.extra).toLowerCase().indexOf(q) >= 0);
    listEl.innerHTML = shown.length ? shown.map((e) => {
      const r = roleLabel(e.role), on = selectedRef === e.ref;
      const hint = e.extra && e.extra.indexOf('-> ') === 0 ? e.extra.slice(3) : (e.extra || '');
      return '<div class="bp-el-row' + (on ? ' sel' : '') + '" data-el-ref="' + e.ref + '">' +
        '<span class="bp-el-badge ' + r.cls + '">' + esc(r.txt) + '</span>' +
        '<span class="bp-el-ref">@' + e.ref + '</span>' +
        '<span class="bp-el-name" title="' + esc(e.name || e.raw) + '">' + esc(e.name || e.raw) + '</span>' +
        (hint ? '<span class="bp-el-extra" title="' + esc(hint) + '">' + esc(hint.slice(0, 32)) + '</span>' : '') +
        '<button type="button" class="bp-el-click" data-el-click="' + e.ref + '" title="点击该元素（与模型 act click 同一机制）">点击</button>' +
        '</div>';
    }).join('') : '<div class="bp-empty">' + (all.length ? '没有匹配筛选条件的元素。' : '当前页面未识别到可交互元素，可点「读取最新页面」重试。') + '</div>';
    listEl.scrollTop = keepTop;
    listEl.querySelectorAll('[data-el-ref]').forEach((row) => {
      const ref = Number(row.dataset.elRef);
      row.onclick = (e) => { if (e.target.closest('[data-el-click]')) return; selectRef(ref); };
    });
    listEl.querySelectorAll('[data-el-click]').forEach((btn) => {
      btn.onclick = (e) => { e.stopPropagation(); clickRef(Number(btn.dataset.elClick)); };
    });
  }

  function selectRef(ref) {
    selectedRef = ref;
    $('#bpFillRef').value = ref ? ('@' + ref) : '';
    renderSnapshot();
  }

  async function snapshot(showToast) {
    const cur = current();
    if (!cur) {
      if (showToast) toast('请先打开一个网页');
      return;
    }
    try {
      const data = await api('snapshot', { space_id: cur.id });
      const s = data.snapshot;
      if (s && typeof s === 'object') {
        snapData = { title: s.title || '', url: s.url || '', content: s.content || '', truncated: !!s.truncated, updatedAt: Date.now() };
      } else {
        snapData = { title: '演示页面', url: cur.url || $('#bpAddr').value, content: String(s || ''), truncated: false, updatedAt: Date.now() };
      }
      render();
      renderSnapshot();
      if (showToast) toast('已读取当前页面结构（' + parseElements(snapData.content).length + ' 个可交互元素）');
    } catch (e) {
      if (showToast) toast(e.message);
    }
  }

  async function doAct(act, afterMsg) {
    let cur = current();
    if (!cur) { toast('请先打开一个网页'); return; }
    const d = await call('act', { space_id: cur.id, act });
    if (d) {
      if (afterMsg) toast(afterMsg);
      await snapshot(false);
    }
  }

  async function clickRef(ref) {
    if (!ref) { toast('先点选一个元素或填写 @编号'); return; }
    selectRef(ref);
    await doAct({ kind: 'click', ref }, '已点击 @' + ref);
  }

  async function fillRef(submit) {
    const rawRef = String($('#bpFillRef').value || '').replace(/^@/, '').trim();
    const ref = Number(rawRef || selectedRef);
    if (!ref) { toast('先点选下方一个输入框元素，或在左侧填 @编号'); $('#bpFillRef').focus(); return; }
    await doAct({ kind: submit ? 'fill' : 'fill', ref, text: $('#bpFillText').value, submit: !!submit }, submit ? '已填入并回车' : '已填入文字');
    if (!submit) $('#bpFillText').value = '';
  }

  function setViewMode(mode) {
    viewMode = mode === 'raw' ? 'raw' : 'els';
    aside.querySelectorAll('[data-bp-view]').forEach((b) => {
      const on = b.dataset.bpView === viewMode;
      b.classList.toggle('on', on); b.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    $('#bpElsPane').hidden = viewMode !== 'els';
    $('#bpRawPane').hidden = viewMode !== 'raw';
  }

  // ---------- 交给当前对话分析 & 模型指令 ----------
  function insertIntoActiveComposer(text) {
    // 项目窗口输入框优先
    const orchInp = document.getElementById('orchInput');
    if (orchInp && isShown(orchInp)) {
      orchInp.value = (orchInp.value.trim() ? orchInp.value.replace(/\s*$/, '') + '\n\n' : '') + text;
      orchInp.dispatchEvent(new Event('input', { bubbles: true }));
      orchInp.focus(); return '项目窗口输入框';
    }
    // 对话窗口输入框
    const chatBox = (document.getElementById('chat') && document.getElementById('chat').classList.contains('on'))
      ? (document.querySelector('#dock textarea, #chat textarea')) : null;
    const homeBox = (document.getElementById('home') && getComputedStyle(document.getElementById('home')).display !== 'none')
      ? (document.querySelector('#home textarea')) : null;
    const box = chatBox || homeBox || document.querySelector('#chat textarea, #dock textarea, #home textarea');
    if (box) {
      box.value = (box.value.trim() ? box.value.replace(/\s*$/, '') + '\n\n' : '') + text;
      box.dispatchEvent(new Event('input', { bubbles: true }));
      box.focus();
      box.scrollIntoView({ block: 'nearest' });
      return '当前对话输入框';
    }
    return '';
  }

  async function sendPageToChat() {
    let cur = current();
    if (!cur) {
      const url = $('#bpAddr').value.trim();
      if (!url) { toast('先输入网址或打开一个网页'); $('#bpAddr').focus(); return; }
      await openUrlInShared(url, false);
      cur = current();
    }
    if (!cur) return;
    await snapshot(false);
    if (!snapData) { toast('还没读到网页内容，请稍后重试'); return; }
    const body = String(snapData.content || '').slice(0, 6000);
    const prompt = '请阅读并分析这个网页（已为你通过内置共享浏览器打开）：\n标题：' + (snapData.title || '未命名') +
      '\n网址：' + (snapData.url || '') +
      '\n以下是页面 DOM 结构（@N 为可交互元素，需要操作时可调用 yanban_browser_act 按 ref 点击或输入）：\n' + body +
      (snapData.truncated || String(snapData.content || '').length > 6000 ? '\n（内容较长已节选，如需完整内容可用 yanban_browser_snapshot 继续读取）' : '') +
      '\n\n请先概括页面主要内容并说明关键按钮与可操作项。';
    const where = insertIntoActiveComposer(prompt);
    if (where) {
      toast('已填入' + where + '，检查无误后点发送即可让模型分析');
    } else {
      // 当前不在输入页则跳到新建窗口并填入
      if (typeof window.onNav === 'function') window.onNav({ id: 'new', label: '新建' });
      setTimeout(() => {
        if (insertIntoActiveComposer(prompt)) toast('已填入新建窗口输入框，点击发送即可让模型分析');
        else { copyText(prompt); toast('已复制网页结构，粘贴到对话发送即可分析'); }
      }, 120);
    }
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).catch(() => {});
  }

  const MODEL_BROWSER_GUIDE = [
    '内置浏览器使用规则（ego 共享模式）：',
    '1. 研伴只有一个共享内置浏览器（同一登录环境），人和模型共用，不分「我的/它的」，不要创建 isolated=true 的隔离浏览器，也不要重复新建 Space。',
    '2. 先用 yanban_browser_list_spaces 查看：优先选名称「研伴浏览器」且 state != stopped 且 isolated=false 的 space_id；若一个都没有，才用 yanban_browser_create_space（isolated=false）打开一次。',
    '3. 看页面不靠截图：调用 yanban_browser_snapshot(space_id, max_length) 读取 DOM 结构文本，里面每个可交互元素带 @N 编号、角色（button/textbox/link 等）和名称。',
    '4. 操作页面调用 yanban_browser_act：点击传 kind="click", ref=N；输入传 kind="fill", ref=N, text="...", submit=true；按键 kind="press", key="Enter"；滚动 kind="scroll", text="up"/"down"；也可用 selector 或 role+name 定位。',
    '5. 每次点击或导航后先重新 snapshot 拿最新 @N（DOM 变化后旧编号可能失效）。遇到登录页需要人工输入密码或扫码时，提示主人在共享浏览器窗口里操作一下，主人登录完你直接继续 snapshot 读取即可，无需切换或接管。',
  ].join('\n');

  // ---------- 事件绑定 ----------
  $('#bpAddrForm').onsubmit = (e) => { e.preventDefault(); openUrlInShared($('#bpAddr').value, false); };
  $('#bpBack').onclick = () => doAct({ kind: 'back' });
  $('#bpFwd').onclick = () => doAct({ kind: 'forward' });
  $('#bpReload').onclick = () => doAct({ kind: 'reload' });
  $('#bpSnapBtn').onclick = () => snapshot(true);
  $('#bpElFilter').addEventListener('input', renderSnapshot);
  $('#bpFillBtn').onclick = () => fillRef(false);
  $('#bpFillSubmitBtn').onclick = () => fillRef(true);
  $('#bpFillRef').addEventListener('input', () => {
    selectedRef = Number(String($('#bpFillRef').value || '').replace(/^@/, '')) || 0;
  });
  $('#bpScrollDown').onclick = () => doAct({ kind: 'scroll', text: 'down' });
  $('#bpScrollUp').onclick = () => doAct({ kind: 'scroll', text: 'up' });
  $('#bpSendToChat').onclick = sendPageToChat;
  $('#bpCopySnap').onclick = () => { if (snapData) { copyText(snapData.title + '\n' + snapData.url + '\n' + snapData.content); toast('已复制页面 DOM 结构'); } };
  $('#bpCopyPrompt').onclick = () => { copyText(MODEL_BROWSER_GUIDE); toast('已复制模型操控浏览器指令，发给助手即可按规则使用共享浏览器'); };
  aside.querySelectorAll('[data-bp-view]').forEach((b) => { b.onclick = () => setViewMode(b.dataset.bpView); });

  function setOpen(v) {
    if (v && !isTaskContext()) { toast('浏览器面板可在新建窗口、对话窗口或项目窗口中打开'); return; }
    open = !!v;
    aside.classList.toggle('open', open);
    aside.setAttribute('aria-hidden', open ? 'false' : 'true');
    toggle.classList.toggle('on', open);
    toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
    clearInterval(poll); poll = null;
    if (open) {
      applyWidth(panelW, false);
      ensureSharedSpace(true, '').then(() => snapshot(false));
      poll = setInterval(async () => { await refresh(); }, 3000);
    }
    scheduleSync();
  }
  toggle.onclick = () => setOpen(!open);
  $('#bpClose').onclick = () => setOpen(false);
  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && (e.key === 'B' || e.key === 'b')) {
      if (!open && !isTaskContext()) return;
      e.preventDefault(); setOpen(!open);
    } else if (e.key === 'Escape' && open) { setOpen(false); }
  });

  async function navigate(url) {
    if (!isTaskContext()) {
      if (typeof window.onNav === 'function') window.onNav({ id: 'new', label: '新建' });
      await new Promise((r) => setTimeout(r, 100));
    }
    setOpen(true);
    const target = String(url || '').trim();
    if (target) await openUrlInShared(target, false);
    else { await ensureSharedSpace(true, ''); await snapshot(false); }
  }

  window.__yanbanBrowserPanel = {
    open: () => { setOpen(true); }, close: () => setOpen(false), toggle: () => setOpen(!open),
    refresh, snapshot, navigate, sendPageToChat,
    isOpen: () => open, isTaskContext, syncVisibility,
    getSharedSpaceId: () => (current() && current().id) || null,
    getWidth: () => panelW, setWidth: (w) => applyWidth(w, true), resetWidth: () => applyWidth(defaultWidth(), true), bounds,
  };
})();
