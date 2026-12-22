// B36–B39 右侧浏览器面板：真实标签/书签/历史/下载/页内查找/缩放适配。
// 页面内容由 Rust 创建的真实 WebView2 子视图承载（每标签独立 CDP target），
// 这里的 DOM 只负责工具栏与列表，绝不伪造页面内容。
(() => {
  'use strict';
  if (!window.__TAURI__ || !window.__TAURI__.core) return;
  const invoke = (cmd, args) => window.__TAURI__.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const esc = (value) => String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const icon = (paths, size) => '<svg width="' + (size || 16) + '" height="' + (size || 16) + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + paths + '</svg>';
  const ICON = {
    back: icon('<path d="m14.5 5.5-6.5 6.5 6.5 6.5"/>'),
    fwd: icon('<path d="m9.5 5.5 6.5 6.5-6.5 6.5"/>'),
    reload: icon('<path d="M20 12a8 8 0 1 1-2.3-5.6M20 3.5V8h-4.5"/>'),
    stop: icon('<rect x="6" y="6" width="12" height="12" rx="2"/>'),
    copy: icon('<path d="M10 14a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 10a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>'),
    download: icon('<path d="M12 4v11m0 0 4.5-4.5M12 15 7.5 10.5"/><path d="M4 17.5V19a1.5 1.5 0 0 0 1.5 1.5h13A1.5 1.5 0 0 0 20 19v-1.5"/>'),
    more: icon('<circle cx="12" cy="5" r="1.7" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.7" fill="currentColor" stroke="none"/><circle cx="12" cy="19" r="1.7" fill="currentColor" stroke="none"/>'),
    search: icon('<circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/>'),
    plus: icon('<path d="M12 5v14M5 12h14"/>'),
    star: icon('<path d="m12 3.6 2.6 5.3 5.8.8-4.2 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.6 9.7l5.8-.8Z"/>'),
    close: icon('<path d="M6 6l12 12M18 6 6 18"/>', 12),
    addChat: icon('<path d="M21 11.5a8.4 8.4 0 0 1-11.8 7.6L4 21l1.9-5.2A8.4 8.4 0 1 1 21 11.5Z"/><path d="M12 8v7M8.5 11.5h7"/>'),
  };
  const BP_COLORS = ['#274B73', '#2F7FE0', '#D97757', '#3D8B6D', '#7A5FA8', '#C0533F', '#4A6FA5', '#8A6D3B'];
  const color = (text) => { let h = 0; for (let i = 0; i < text.length; i++) h = (h * 31 + text.charCodeAt(i)) >>> 0; return BP_COLORS[h % BP_COLORS.length]; };
  const host = (url) => { try { return new URL(url).hostname.replace(/^www\./, ''); } catch (_) { return url || ''; } };
  const fav = (title, url) => '<span class="bp-fav" style="background:' + color(host(url || title || '')) + '">' + esc((title || host(url) || '?').trim().charAt(0).toUpperCase()) + '</span>';

  let panel = { open: false, tabs: [], active: null, agent_paused: false, bookmarks: [], downloads: [] };
  let popupOpen = false;
  let findOpen = false;
  let lastHistory = [];
  let pollTimer = null;
  let resizeTimer = null;

  const toggle = document.createElement('button');
  toggle.className = 'bp-toggle';
  toggle.id = 'bpToggle';
  toggle.setAttribute('aria-label', '打开右侧面板');
  toggle.setAttribute('aria-expanded', 'false');
  toggle.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/></svg><span class="bp-tip" role="tooltip">打开右侧面板&nbsp;&nbsp;Ctrl+Shift+B</span>';
  const topbar = document.querySelector('.topbar');
  if (topbar) topbar.appendChild(toggle);

  const aside = document.createElement('aside');
  aside.className = 'browser-panel';
  aside.id = 'browserPanel';
  aside.setAttribute('aria-label', '内置浏览器');
  aside.setAttribute('aria-hidden', 'true');
  aside.innerHTML =
    '<div class="bp-resize" id="bpResize" title="拖动调整宽度"></div>' +
    '<div class="bp-inner">' +
      '<div class="bp-toolbar">' +
        '<button class="bp-tbtn" id="bpBack" aria-label="后退" title="后退">' + ICON.back + '</button>' +
        '<button class="bp-tbtn" id="bpFwd" aria-label="前进" title="前进">' + ICON.fwd + '</button>' +
        '<form class="bp-addr" id="bpAddrForm"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg>' +
        '<input id="bpAddr" type="text" placeholder="搜索或输入网址" autocomplete="off" spellcheck="false" aria-label="搜索或输入网址">' +
        '<button type="button" class="bp-star" id="bpStar" aria-label="收藏此页" title="收藏此页">' + ICON.star + '</button>' +
        '<button type="button" class="bp-zoom" id="bpZoom" title="点击重置缩放">100%</button></form>' +
        '<button class="bp-tbtn" id="bpReload" aria-label="刷新" title="刷新">' + ICON.reload + '</button>' +
        '<button class="bp-tbtn" id="bpStop" aria-label="停止" title="停止加载">' + ICON.stop + '</button>' +
        '<button class="bp-tbtn" id="bpAddChat" aria-label="添加到对话" title="添加到对话">' + ICON.addChat + '</button>' +
        '<button class="bp-tbtn" id="bpDownloadsBtn" aria-label="下载" title="下载">' + ICON.download + '<span class="bp-dot"></span></button>' +
        '<button class="bp-tbtn" id="bpMore" aria-label="更多" title="更多" aria-haspopup="menu" aria-expanded="false">' + ICON.more + '</button>' +
        '<div class="bp-find" id="bpFind"><input id="bpFindInput" type="text" placeholder="在页面中查找" autocomplete="off" aria-label="在页面中查找"><span class="bp-find-count" id="bpFindCount"></span><button id="bpFindPrev" aria-label="上一个">' + icon('<path d="m6 14.5 6-6 6 6"/>', 14) + '</button><button id="bpFindNext" aria-label="下一个">' + icon('<path d="m6 9.5 6 6 6-6"/>', 14) + '</button><button id="bpFindClose" aria-label="关闭查找">' + ICON.close + '</button></div>' +
        '<div class="bp-suggest" id="bpSuggest"></div>' +
      '</div>' +
      '<div class="bp-progress" id="bpProgress"><i></i></div>' +
      '<div class="bp-tabs" id="bpTabs" role="tablist" aria-label="浏览器标签页"></div>' +
      '<div class="bp-bookmarks-bar" id="bpBookmarksBar" aria-label="书签栏"></div>' +
      '<div class="bp-body" id="bpBody">' +
        '<div class="bp-page-area" id="bpPageArea"></div>' +
        '<div class="bp-newtab" id="bpNewtab"></div>' +
        '<div class="bp-pop" id="bpPop" role="menu"></div>' +
        '<div class="bp-agent-bar" id="bpAgentBar"><span id="bpAgentText"></span><button id="bpAgentAction"></button></div>' +
      '</div>' +
    '</div>';
  const app = document.querySelector('.app');
  if (app) app.appendChild(aside);

  const addr = $('#bpAddr');
  const newtab = $('#bpNewtab');
  const pop = $('#bpPop');
  const findBar = $('#bpFind');

  function activeTab() { return (panel.tabs || []).find((tab) => tab.id === panel.active) || null; }
  function panelWidth() { return aside.getBoundingClientRect().width || 0; }

  async function refresh() {
    try {
      panel = await invoke('browser_panel_state');
    } catch (error) { toast(String(error)); return; }
    render();
  }

  function render() {
    renderTabs();
    renderBookmarksBar();
    const tab = activeTab();
    $('#bpBack').disabled = !tab || !tab.url;
    $('#bpFwd').disabled = !tab || !tab.url;
    if (document.activeElement !== addr) addr.value = tab ? (tab.url || '') : '';
    $('#bpZoom').textContent = (tab ? tab.zoom : 100) + '%';
    renderStar();
    renderNewtab();
    const isNewtab = !tab || !tab.url;
    newtab.hidden = !isNewtab;
    renderAgentBar();
    syncBounds();
  }

  function renderTabs() {
    const box = $('#bpTabs');
    box.innerHTML = (panel.tabs || []).map((tab) =>
      '<div class="bp-tab' + (tab.active ? ' on' : '') + '" role="tab" aria-selected="' + (tab.active ? 'true' : 'false') + '" data-tab="' + esc(tab.id) + '" title="' + esc(tab.title || tab.url || '新标签页') + '">' +
      fav(tab.title || tab.url || '新标签页', tab.url) +
      '<span class="bp-tt">' + esc(tab.title || '新标签页') + '</span>' +
      (tab.agent ? '<span class="bp-agent-badge">智能体使用中</span>' : '') +
      '<button class="bp-tx" data-close="' + esc(tab.id) + '" aria-label="关闭标签页">' + ICON.close + '</button></div>'
    ).join('') + '<button class="bp-newtab-btn" id="bpAddTab" aria-label="新建标签页" title="新建标签页">' + ICON.plus + '</button>';
    $$('.bp-tab', box).forEach((el) => {
      el.onclick = (event) => { if (event.target.closest('[data-close]')) return; switchTab(el.dataset.tab); };
    });
    $$('[data-close]', box).forEach((button) => {
      button.onclick = (event) => { event.stopPropagation(); closeTab(button.dataset.close); };
    });
    const add = $('#bpAddTab');
    if (add) add.onclick = newTab;
  }

  function renderBookmarksBar() {
    const bar = $('#bpBookmarksBar');
    const rows = panel.bookmarks || [];
    bar.classList.toggle('has-items', rows.length > 0);
    bar.innerHTML = rows.map((item) => '<button class="bp-bm-chip" data-bm-url="' + esc(item.url) + '" title="' + esc(item.title) + '">' + fav(item.title, item.url) + '<span>' + esc(item.title) + '</span></button>').join('');
    $$('[data-bm-url]', bar).forEach((button) => { button.onclick = () => navigateInput(button.dataset.bmUrl); });
  }

  function renderStar() {
    const tab = activeTab();
    const on = !!(tab && tab.url && (panel.bookmarks || []).some((bookmark) => bookmark.url === tab.url));
    const star = $('#bpStar');
    star.classList.toggle('on', on);
    star.querySelector('svg').setAttribute('fill', on ? 'currentColor' : 'none');
    star.setAttribute('aria-label', on ? '取消收藏' : '收藏此页');
  }

  function renderNewtab() {
    const now = new Date();
    const week = ['日', '一', '二', '三', '四', '五', '六'][now.getDay()];
    const hm = String(now.getHours()).padStart(2, '0') + ':' + String(now.getMinutes()).padStart(2, '0');
    newtab.innerHTML = '<div class="bp-clock"><div class="bp-time">' + hm + '</div><div class="bp-date">' + (now.getMonth() + 1) + '月' + now.getDate() + '日 星期' + week + '</div></div>' +
      '<form class="bp-search" id="bpNtSearchForm">' + ICON.search + '<input id="bpNtSearchInput" type="text" placeholder="搜索或输入网址" autocomplete="off" aria-label="搜索或输入网址"><span class="bp-engine">Bing</span></form>' +
      '<section class="bp-sec"><h3>最近访问</h3><div class="bp-recent-list" id="bpRecentList"></div></section>' +
      '<div class="bp-empty-note" style="margin-top:28px">本版浏览器不提供隐身模式，访问与下载会记录在本机历史中。</div>';
    $('#bpNtSearchForm').onsubmit = (event) => { event.preventDefault(); navigateInput($('#bpNtSearchInput').value); };
    renderRecent();
    setTimeout(() => { const input = $('#bpNtSearchInput'); if (input) input.focus(); }, 60);
  }

  async function renderRecent() {
    try {
      const result = await invoke('browser_history', { query: '', limit: 6 });
      lastHistory = result.history || [];
      const list = $('#bpRecentList');
      if (!list) return;
      list.innerHTML = lastHistory.length ? lastHistory.map((item) =>
        '<button class="bp-recent-item" data-history-url="' + esc(item.url) + '">' + fav(item.title, item.url) +
        '<span class="bp-rt"><b>' + esc(item.title || host(item.url)) + '</b><small>' + esc(host(item.url)) + '</small></span></button>'
      ).join('') : '<div class="bp-empty-note">还没有访问记录，输入网址或关键词开始浏览。</div>';
      $$('[data-history-url]', list).forEach((button) => { button.onclick = () => navigateInput(button.dataset.historyUrl); });
    } catch (_) { }
  }

  function renderAgentBar() {
    const bar = $('#bpAgentBar');
    const tab = activeTab();
    if (panel.agent_paused) {
      bar.classList.add('on');
      $('#bpAgentText').textContent = '你已接管浏览器，智能体已暂停';
      $('#bpAgentAction').textContent = '交还智能体';
      $('#bpAgentAction').onclick = async () => { await invoke('browser_agent_resume'); await refresh(); };
    } else if (tab && tab.agent) {
      bar.classList.add('on');
      $('#bpAgentText').textContent = '智能体正在使用此标签页';
      $('#bpAgentAction').textContent = '接管';
      $('#bpAgentAction').onclick = async () => { await invoke('browser_agent_takeover'); await refresh(); toast('已接管，智能体操作已暂停'); };
    } else {
      bar.classList.remove('on');
    }
  }

  let boundsBusy = false;
  let boundsQueued = false;
  async function syncBounds() {
    if (!panel.open) return;
    if (boundsBusy) { boundsQueued = true; return; }
    const area = $('#bpPageArea');
    if (!area) return;
    const rect = area.getBoundingClientRect();
    if (rect.width < 10 || rect.height < 10) return;
    const tab = activeTab();
    const visible = !popupOpen && !!(tab && tab.url);
    boundsBusy = true;
    try {
      await invoke('browser_panel_bounds', { x: rect.left, y: rect.top, width: rect.width, height: rect.height, visible });
    } catch (_) { }
    boundsBusy = false;
    if (boundsQueued) { boundsQueued = false; syncBounds(); }
  }

  async function openPanel() {
    panel.open = true;
    aside.classList.add('open');
    aside.setAttribute('aria-hidden', 'false');
    toggle.classList.add('on');
    toggle.setAttribute('aria-expanded', 'true');
    toggle.setAttribute('aria-label', '关闭右侧面板');
    try { panel = await invoke('browser_panel_open', { open: true }); } catch (error) { toast(String(error)); }
    render();
    setTimeout(syncBounds, 320);
    clearInterval(pollTimer);
    pollTimer = setInterval(async () => {
      if (!panel.open) return;
      try {
        panel = await invoke('browser_panel_state');
        renderTabs();
        const tab = activeTab();
        if (tab && document.activeElement !== addr) addr.value = tab.url || '';
        renderStar();
        renderAgentBar();
      } catch (_) { }
    }, 2000);
    clearInterval(window.__bpClock);
    window.__bpClock = setInterval(() => { if (panel.open && !newtab.hidden) renderNewtab(); }, 20000);
  }

  function closePanel() {
    panel.open = false;
    aside.classList.remove('open');
    aside.setAttribute('aria-hidden', 'true');
    toggle.classList.remove('on');
    toggle.setAttribute('aria-expanded', 'false');
    toggle.setAttribute('aria-label', '打开右侧面板');
    closePop();
    closeFind();
    invoke('browser_panel_open', { open: false }).catch(() => {});
    clearInterval(pollTimer);
    clearInterval(window.__bpClock);
  }

  toggle.onclick = () => { panel.open ? closePanel() : openPanel(); };

  async function newTab() {
    try {
      panel = await invoke('browser_tab_create', {});
      render();
      setTimeout(syncBounds, 80);
    } catch (error) { toast(String(error)); }
  }

  async function switchTab(id) {
    try {
      panel = await invoke('browser_tab_select', { id });
      render();
      setTimeout(syncBounds, 120);
    } catch (error) { toast(String(error)); }
  }

  async function closeTab(id) {
    try { panel = await invoke('browser_tab_close', { id }); render(); setTimeout(syncBounds, 80); }
    catch (error) { toast(String(error)); }
  }

  async function navigateInput(raw) {
    const value = String(raw || '').trim();
    if (!value) return;
    closePop();
    $('#bpProgress').classList.add('loading');
    try {
      const result = await invoke('browser_navigate', { input: value });
      if (result.title) addr.value = result.url || value;
      await refresh();
      await renderRecent();
    } catch (error) { toast(String(error)); }
    finally { $('#bpProgress').classList.remove('loading'); }
    setTimeout(syncBounds, 120);
  }

  $('#bpAddrForm').onsubmit = (event) => { event.preventDefault(); navigateInput(addr.value); addr.blur(); };
  $('#bpBack').onclick = async () => { try { await invoke('browser_back'); await refresh(); } catch (error) { toast(String(error)); } };
  $('#bpFwd').onclick = async () => { try { await invoke('browser_forward'); await refresh(); } catch (error) { toast(String(error)); } };
  $('#bpReload').onclick = async () => { try { $('#bpProgress').classList.add('loading'); await invoke('browser_reload'); await refresh(); } catch (error) { toast(String(error)); } finally { setTimeout(() => $('#bpProgress').classList.remove('loading'), 300); } };
  $('#bpStop').onclick = async () => { try { await invoke('browser_stop'); $('#bpProgress').classList.remove('loading'); } catch (error) { toast(String(error)); } };
  $('#bpZoom').onclick = async () => { try { panel = await invoke('browser_tab_zoom', { tabId: null, zoom: 100 }); render(); } catch (error) { toast(String(error)); } };

  $('#bpStar').onclick = async () => {
    const tab = activeTab();
    if (!tab || !tab.url) { toast('打开一个页面后再收藏'); return; }
    try {
      const existing = (panel.bookmarks || []).find((bookmark) => bookmark.url === tab.url);
      if (existing) await invoke('browser_bookmark_remove', { id: existing.id });
      else await invoke('browser_bookmark_add', { url: tab.url, title: tab.title || host(tab.url) });
      await refresh();
      toast(existing ? '已取消收藏' : '已收藏到书签');
    } catch (error) { toast(String(error)); }
  };

  $('#bpAddChat').onclick = async () => {
    try {
      const result = await invoke('browser_add_to_chat');
      const text = '页面标题：' + (result.title || '') + '\n网址：' + (result.url || '') + (result.selection ? '\n选中文本：' + result.selection : '');
      if (typeof window.__yanbanAddBrowserAttachment === 'function') {
        window.__yanbanAddBrowserAttachment({ name: (result.title || host(result.url)) + ' · 页面引用', text });
      } else {
        await navigator.clipboard.writeText(text);
        toast('页面信息已复制，可粘贴到对话');
      }
    } catch (error) { toast(String(error)); }
  };

  /* ---------- address history completion ---------- */
  let suggestTimer = null;
  addr.addEventListener('input', () => {
    clearTimeout(suggestTimer);
    const query = addr.value.trim();
    if (!query) { $('#bpSuggest').classList.remove('open'); return; }
    suggestTimer = setTimeout(async () => {
      try {
        const result = await invoke('browser_history', { query, limit: 6 });
        const rows = result.history || [];
        if (!rows.length) { $('#bpSuggest').classList.remove('open'); return; }
        const box = $('#bpSuggest');
        box.innerHTML = rows.map((item) => '<button data-suggest-url="' + esc(item.url) + '"><span>' + esc(item.title || host(item.url)) + '</span><small>' + esc(host(item.url)) + '</small></button>').join('');
        box.classList.add('open');
        $$('[data-suggest-url]', box).forEach((button) => {
          button.onmousedown = (event) => { event.preventDefault(); addr.value = button.dataset.suggestUrl; box.classList.remove('open'); navigateInput(button.dataset.suggestUrl); };
        });
      } catch (_) { }
    }, 180);
  });
  addr.addEventListener('focus', () => addr.select());
  addr.addEventListener('blur', () => setTimeout(() => $('#bpSuggest').classList.remove('open'), 150));

  /* ---------- popups / history / bookmarks / downloads ---------- */
  function closePop() {
    popupOpen = false;
    pop.classList.remove('open');
    pop.innerHTML = '';
    const more = $('#bpMore');
    if (more) more.setAttribute('aria-expanded', 'false');
    setTimeout(syncBounds, 30);
  }

  function openPop(html) {
    popupOpen = true;
    pop.innerHTML = html;
    pop.classList.add('open');
    setTimeout(syncBounds, 30);
  }

  function timeText(ms) {
    const date = new Date(ms);
    const now = new Date();
    const hm = String(date.getHours()).padStart(2, '0') + ':' + String(date.getMinutes()).padStart(2, '0');
    return date.toDateString() === now.toDateString() ? '今天 ' + hm : (date.getMonth() + 1) + '月' + date.getDate() + '日 ' + hm;
  }

  async function showHistory(query, keepFocus) {
    try {
      const result = await invoke('browser_history', { query: query || '', limit: 200 });
      const rows = result.history || [];
      openPop('<h4>历史记录' + (rows.length ? '<button id="bpClearHistory">清空</button>' : '') + '</h4>' +
        '<input class="bp-pop-search" id="bpHistorySearch" type="search" placeholder="搜索历史记录" aria-label="搜索历史记录" value="' + esc(query || '') + '">' +
        (rows.length ? rows.map((item) => '<button class="bp-pop-item" data-pop-url="' + esc(item.url) + '">' + fav(item.title, item.url) + '<span class="bp-rt"><b>' + esc(item.title || host(item.url)) + '</b><small>' + esc(host(item.url)) + ' · ' + timeText(item.visited_at_ms) + '</small></span><span data-history-del="' + item.id + '" role="button" aria-label="删除这条历史">' + ICON.close + '</span></button>').join('') : '<div class="bp-pop-empty">' + (query ? '没有匹配的历史记录。' : '还没有访问记录。') + '</div>'));
      const search = $('#bpHistorySearch');
      let timer = null;
      search.oninput = () => { clearTimeout(timer); timer = setTimeout(() => showHistory(search.value, true), 220); };
      if (keepFocus) { search.focus(); search.setSelectionRange(search.value.length, search.value.length); }
      $$('[data-pop-url]', pop).forEach((button) => { button.onclick = (event) => { if (event.target.closest('[data-history-del]')) return; closePop(); navigateInput(button.dataset.popUrl); }; });
      $$('[data-history-del]', pop).forEach((button) => { button.onclick = async (event) => { event.stopPropagation(); await invoke('browser_history_delete', { id: Number(button.dataset.historyDel) }); showHistory(search.value, true); }; });
      const clear = $('#bpClearHistory');
      if (clear) clear.onclick = async () => { await invoke('browser_history_clear'); showHistory('', true); toast('历史记录已清空'); };
    } catch (error) { toast(String(error)); }
  }

  function showBookmarks() {
    const rows = panel.bookmarks || [];
    openPop('<h4>书签</h4>' + (rows.length ? rows.map((item) => '<button class="bp-pop-item" data-pop-url="' + esc(item.url) + '">' + fav(item.title, item.url) + '<span class="bp-rt"><b>' + esc(item.title) + '</b><small>' + esc(host(item.url)) + '</small></span><span data-bookmark-del="' + item.id + '" role="button" aria-label="删除书签">' + ICON.close + '</span></button>').join('') : '<div class="bp-pop-empty">还没有书签。打开页面后点地址栏里的星标收藏。</div>'));
    $$('[data-pop-url]', pop).forEach((button) => { button.onclick = (event) => { if (event.target.closest('[data-bookmark-del]')) return; closePop(); navigateInput(button.dataset.popUrl); }; });
    $$('[data-bookmark-del]', pop).forEach((button) => { button.onclick = async (event) => { event.stopPropagation(); await invoke('browser_bookmark_remove', { id: Number(button.dataset.bookmarkDel) }); await refresh(); showBookmarks(); }; });
  }

  async function showDownloads() {
    await refresh();
    const rows = panel.downloads || [];
    openPop('<h4>下载内容</h4>' + (rows.length ? rows.map((item) => '<div class="bp-pop-item"><span class="bp-rt"><b>' + esc(item.file_name) + '</b><small>' + (item.status === 'done' ? '已完成' : item.status === 'running' ? '下载中 ' + Math.round(item.received_bytes / Math.max(1, item.total_bytes) * 100) + '%' : esc(item.status)) + ' · ' + timeText(item.created_at_ms) + '</small></span><button class="bp-tbtn" data-dl-open="' + item.id + '" title="打开文件" aria-label="打开文件">' + ICON.download + '</button><button class="bp-tbtn" data-dl-folder="' + item.id + '" title="打开文件夹" aria-label="打开文件夹">' + icon('<path d="M3 7h6l2 2h10v10H3Z"/>') + '</button></div>').join('') : '<div class="bp-pop-empty">还没有下载内容。打开页面后可在「更多」里下载当前页链接。</div>'));
    $$('[data-dl-open]', pop).forEach((button) => { button.onclick = () => invoke('browser_download_open', { id: Number(button.dataset.dlOpen) }).catch((error) => toast(String(error))); });
    $$('[data-dl-folder]', pop).forEach((button) => { button.onclick = () => invoke('browser_download_folder', { id: Number(button.dataset.dlFolder) }).catch((error) => toast(String(error))); });
  }

  $('#bpDownloadsBtn').onclick = (event) => { event.stopPropagation(); popupOpen ? closePop() : showDownloads(); };
  $('#bpMore').onclick = (event) => {
    event.stopPropagation();
    if (popupOpen) { closePop(); return; }
    $('#bpMore').setAttribute('aria-expanded', 'true');
    const tab = activeTab();
    openPop(
      '<button class="bp-pop-item" data-act="newtab">' + ICON.plus + '新建标签页</button>' +
      '<button class="bp-pop-item" data-act="history">' + icon('<path d="M3.5 12a8.5 8.5 0 1 1 2.5 6M3.5 12H8M3.5 12l1-4.5M12 7.5V12l3 2"/>') + '历史记录</button>' +
      '<button class="bp-pop-item" data-act="bookmarks">' + ICON.star + '书签</button>' +
      '<button class="bp-pop-item" data-act="downloads">' + ICON.download + '下载内容</button>' +
      '<div class="bp-pop-sep"></div>' +
      '<button class="bp-pop-item" data-act="find">' + ICON.search + '在页面中查找<span style="margin-left:auto;color:var(--ph);font-size:12px">Ctrl+F</span></button>' +
      '<button class="bp-pop-item" data-act="copy">' + ICON.copy + '复制链接</button>' +
      '<button class="bp-pop-item" data-act="chat">' + ICON.addChat + '添加到对话</button>' +
      '<button class="bp-pop-item" data-act="download-current">' + ICON.download + '下载当前页链接</button>' +
      '<div class="bp-pop-sep"></div>' +
      '<button class="bp-pop-item" data-act="adapt">' + icon('<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M7 9h10M7 13h6"/>') + '页面适配：' + (tab && tab.adapt_mode === 'desktop' ? '桌面版整页适配' : '自适应宽度') + '<span style="margin-left:auto;color:var(--ph);font-size:12px">切换</span></button>' +
      '<button class="bp-pop-item" data-act="zoom-out">' + icon('<circle cx="11" cy="11" r="7"/><path d="M8 11h6"/>') + '缩小页面</button>' +
      '<button class="bp-pop-item" data-act="zoom-in">' + icon('<circle cx="11" cy="11" r="7"/><path d="M8 11h6M11 8v6"/>') + '放大页面</button>' +
      '<div class="bp-pop-sep"></div>' +
      '<button class="bp-pop-item" data-act="close">' + icon('<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/>') + '关闭右侧面板<span style="margin-left:auto;color:var(--ph);font-size:12px">Ctrl+Shift+B</span></button>'
    );
    $$('[data-act]', pop).forEach((button) => {
      button.onclick = async () => {
        const act = button.dataset.act;
        const tab = activeTab();
        if (act === 'newtab') { closePop(); newTab(); }
        else if (act === 'history') { await showHistory(''); }
        else if (act === 'bookmarks') showBookmarks();
        else if (act === 'downloads') await showDownloads();
        else if (act === 'find') { closePop(); openFind(); }
        else if (act === 'copy') { closePop(); if (tab && tab.url) { await navigator.clipboard.writeText(tab.url); toast('链接已复制'); } else toast('当前是新标签页，没有可复制的链接'); }
        else if (act === 'chat') { closePop(); $('#bpAddChat').click(); }
        else if (act === 'download-current') { closePop(); if (!tab || !tab.url) toast('打开一个页面后再下载链接'); else { try { const result = await invoke('browser_download_url', { url: tab.url }); toast('已下载：' + result.file_name + ' → ' + result.path); await refresh(); } catch (error) { toast(String(error)); } } }
        else if (act === 'adapt') { closePop(); try { panel = await invoke('browser_tab_adapt', { tabId: null, mode: tab && tab.adapt_mode === 'desktop' ? 'adaptive' : 'desktop' }); render(); toast(tab && tab.adapt_mode === 'desktop' ? '已切换为自适应宽度' : '已切换为桌面版整页适配'); } catch (error) { toast(String(error)); } }
        else if (act === 'zoom-in') { closePop(); panel = await invoke('browser_tab_zoom', { tabId: null, zoom: Math.min(200, ((tab && tab.zoom) || 100) + 10) }); render(); }
        else if (act === 'zoom-out') { closePop(); panel = await invoke('browser_tab_zoom', { tabId: null, zoom: Math.max(50, ((tab && tab.zoom) || 100) - 10) }); render(); }
        else if (act === 'close') { closePop(); closePanel(); }
      };
    });
  };
  document.addEventListener('click', (event) => { if (popupOpen && !pop.contains(event.target) && !event.target.closest('#bpMore') && !event.target.closest('#bpDownloadsBtn')) closePop(); });

  /* ---------- page find ---------- */
  function openFind() {
    findOpen = true;
    findBar.classList.add('open');
    const input = $('#bpFindInput');
    input.focus();
    input.select();
    runFind(0);
  }
  function closeFind() {
    findOpen = false;
    findBar.classList.remove('open');
    $('#bpFindCount').textContent = '';
    invoke('browser_find', { query: '', direction: 0 }).catch(() => {});
  }
  async function runFind(direction) {
    try {
      const result = await invoke('browser_find', { query: $('#bpFindInput').value.trim(), direction: direction || 0 });
      $('#bpFindCount').textContent = result.count ? (result.index || 1) + '/' + result.count : '0/0';
    } catch (_) { $('#bpFindCount').textContent = ''; }
  }
  $('#bpFindInput').addEventListener('input', () => runFind(0));
  $('#bpFindInput').addEventListener('keydown', (event) => {
    if (event.key === 'Enter') { event.preventDefault(); runFind(event.shiftKey ? -1 : 1); }
    if (event.key === 'Escape') closeFind();
  });
  $('#bpFindNext').onclick = () => runFind(1);
  $('#bpFindPrev').onclick = () => runFind(-1);
  $('#bpFindClose').onclick = closeFind;

  /* ---------- resize / shortcuts ---------- */
  const BP_MIN = 320;
  const BP_MAX = 1400;
  const BP_DEFAULT = 820;
  function bpCap() {
    if (window.innerWidth <= 760) return window.innerWidth;
    if (window.innerWidth <= 1280) return Math.round(window.innerWidth * 0.78);
    const side = document.querySelector('.sidebar');
    const sideW = side ? side.getBoundingClientRect().width : 288;
    return Math.max(BP_MIN, window.innerWidth - sideW - 420);
  }
  function bpClamp(width) { return Math.round(Math.max(BP_MIN, Math.min(width, Math.min(BP_MAX, bpCap())))); }
  function bpSetWidth(width, persist) {
    const clamped = bpClamp(width);
    aside.style.setProperty('--bp-w', clamped + 'px');
    const handle = $('#bpResize');
    if (handle) handle.setAttribute('aria-valuenow', String(clamped));
    if (persist) { try { localStorage.setItem('yanban-bp-width', String(clamped)); } catch (_) { } }
    return clamped;
  }
  (function () {
    const handle = $('#bpResize');
    handle.setAttribute('role', 'separator');
    handle.setAttribute('aria-orientation', 'vertical');
    handle.setAttribute('aria-label', '拖动调整浏览器面板宽度，双击恢复默认宽度');
    handle.setAttribute('aria-valuemin', String(BP_MIN));
    handle.setAttribute('aria-valuemax', String(BP_MAX));
    handle.tabIndex = 0;
    handle.title = '拖动调整宽度（双击恢复默认）';
    try {
      const saved = Number(localStorage.getItem('yanban-bp-width'));
      if (saved >= BP_MIN) bpSetWidth(saved, false);
    } catch (_) { }
    let dragging = false;
    let rafId = 0;
    let pendingX = null;
    function applyPending() {
      rafId = 0;
      if (pendingX == null) return;
      bpSetWidth(window.innerWidth - pendingX, false);
      pendingX = null;
      syncBounds();
    }
    handle.addEventListener('pointerdown', (event) => {
      if (window.innerWidth <= 760 || event.button !== 0) return;
      dragging = true; aside.classList.add('dragging');
      try { handle.setPointerCapture(event.pointerId); } catch (_) { }
      event.preventDefault();
    });
    handle.addEventListener('pointermove', (event) => {
      if (!dragging) return;
      pendingX = event.clientX;
      if (!rafId) rafId = requestAnimationFrame(applyPending);
    });
    function end() {
      if (!dragging) return;
      dragging = false; aside.classList.remove('dragging');
      if (rafId) { cancelAnimationFrame(rafId); rafId = 0; }
      if (pendingX != null) { bpSetWidth(window.innerWidth - pendingX, true); pendingX = null; }
      else bpSetWidth(panelWidth() || BP_DEFAULT, true);
      syncBounds();
    }
    handle.addEventListener('pointerup', end);
    handle.addEventListener('pointercancel', end);
    handle.addEventListener('dblclick', () => { bpSetWidth(BP_DEFAULT, true); syncBounds(); });
    handle.addEventListener('keydown', (event) => {
      const step = event.shiftKey ? 40 : 12;
      const current = panelWidth() || BP_DEFAULT;
      if (event.key === 'ArrowLeft') { event.preventDefault(); bpSetWidth(current + step, true); syncBounds(); }
      else if (event.key === 'ArrowRight') { event.preventDefault(); bpSetWidth(current - step, true); syncBounds(); }
      else if (event.key === 'Home') { event.preventDefault(); bpSetWidth(BP_DEFAULT, true); syncBounds(); }
    });
  })();
  window.addEventListener('resize', () => { clearTimeout(resizeTimer); resizeTimer = setTimeout(() => { if (panel.open) bpSetWidth(panelWidth() || BP_DEFAULT, false); syncBounds(); }, 80); });
  document.addEventListener('keydown', (event) => {
    const mod = event.ctrlKey || event.metaKey;
    if (mod && event.shiftKey && (event.key === 'B' || event.key === 'b')) { event.preventDefault(); panel.open ? closePanel() : openPanel(); return; }
    if (!panel.open) return;
    if (mod && (event.key === 't' || event.key === 'T') && aside.contains(document.activeElement)) { event.preventDefault(); newTab(); return; }
    if (mod && (event.key === 'f' || event.key === 'F') && aside.contains(document.activeElement)) { event.preventDefault(); openFind(); return; }
    if (event.key === 'Escape') { closePop(); closeFind(); }
  });

  /* ---------- agent events ---------- */
  window.__TAURI__.event.listen('yanban://browser/agent', () => { if (panel.open) refresh(); }).catch(() => { });
  window.__TAURI__.event.listen('yanban://browser/tab', () => { if (panel.open) refresh(); }).catch(() => { });
  window.__TAURI__.event.listen('yanban://browser/download', () => { if (panel.open) refresh(); }).catch(() => { });

  /* ---------- B04 ask menu ---------- */
  let linkMenuTimer = null;
  function closeLinkMenu(choice) {
    const menu = $('#bpLinkMenu');
    if (menu) menu.classList.remove('open');
    if (linkMenuTimer) { clearTimeout(linkMenuTimer); linkMenuTimer = null; }
    const resolve = window.__yanbanLinkMenuResolve;
    window.__yanbanLinkMenuResolve = null;
    if (resolve) resolve(choice || 'cancel');
  }
  function askLinkMenu(url, anchor) {
    return new Promise((resolve) => {
      let menu = $('#bpLinkMenu');
      if (!menu) {
        menu = document.createElement('div');
        menu.id = 'bpLinkMenu';
        menu.className = 'bp-link-menu';
        menu.setAttribute('role', 'menu');
        document.body.appendChild(menu);
        document.addEventListener('click', (event) => { if (!menu.contains(event.target)) closeLinkMenu('cancel'); }, true);
        document.addEventListener('keydown', (event) => { if (event.key === 'Escape') { event.stopPropagation(); closeLinkMenu('cancel'); } }, true);
      }
      const http = /^https?:/i.test(url);
      menu.innerHTML =
        '<button data-link-ask="system">' + icon('<path d="M14 4h6v6M20 4l-9 9"/><path d="M19 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h5"/>', 15) + (http ? '系统默认浏览器' : '用系统默认程序打开') + '</button>' +
        (http ? '<button data-link-ask="inapp">' + icon('<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/>', 15) + '内置浏览器面板</button>' : '') +
        '<button data-link-ask="cancel">' + icon('<path d="M6 6l12 12M18 6 6 18"/>', 15) + '取消</button>';
      const rect = anchor || { left: 24, bottom: 80, top: 60 };
      const left = Math.max(8, Math.min(window.innerWidth - 196, rect.left || 8));
      const top = Math.max(8, Math.min(window.innerHeight - 130, (rect.bottom || rect.top || 60) + 6));
      menu.style.left = left + 'px';
      menu.style.top = top + 'px';
      menu.classList.add('open');
      window.__yanbanLinkMenuResolve = resolve;
      menu.querySelectorAll('[data-link-ask]').forEach((button) => {
        button.onclick = (event) => { event.stopPropagation(); closeLinkMenu(button.dataset.linkAsk); };
      });
    });
  }
  window.__yanbanLinkAskMenu = askLinkMenu;

  /* ---------- chat links ---------- */
  // B04: all strategies are decided by Rust `link_open` so the four persisted
  // modes (smart/browser/inapp/ask) behave exactly as configured.
  document.addEventListener('click', async (event) => {
    const link = event.target.closest && event.target.closest('#chat a[href], .message-body a[href]');
    if (!link) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    const url = link.href;
    let decision;
    try { decision = await invoke('link_open', { url }); }
    catch (error) { toast(String(error)); return; }
    if (decision.action === 'browser') return;
    if (decision.action === 'ask') {
      const choice = window.__yanbanLinkAskMenu
        ? await window.__yanbanLinkAskMenu(decision.url, link.getBoundingClientRect())
        : ((typeof window.showModal === 'function' ? await window.showModal({ title: '打开链接', text: '是否使用系统浏览器打开？取消则在内置浏览器面板打开。', okText: '系统浏览器' }) : true) ? 'system' : 'inapp');
      if (choice === 'system') { try { await invoke('link_open_browser', { url: decision.url }); } catch (error) { toast(String(error)); } return; }
      if (choice === 'cancel') return;
    }
    if (!panel.open) await openPanel();
    navigateInput(decision.url);
  }, true);

  window.__yanbanBrowserPanel = { open: openPanel, close: closePanel, navigate: navigateInput, refresh, state: () => panel };
  setTimeout(() => { if (panel.open) refresh(); }, 1200);
})();
