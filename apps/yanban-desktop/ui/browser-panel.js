// 内置浏览器面板（ego-lite 机制）：Space 独立窗口真打开网页（本机 Edge/Chrome，
// CDP 驱动，共享研伴浏览器登录态），面板负责 Space/标签/Snapshot/接管停止。
// Snapshot 是 DOM 结构化文本（@N 引用），不靠截图；点 @N 行即可点击该元素。
(() => {
  'use strict';
  const $ = (s, r) => (r || document).querySelector(s);
  const esc = (v) => String(v == null ? '' : v).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };

  async function api(action, extra) {
    const res = await fetch('/migration/browser', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action }, extra || {})),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok || data.ok === false) throw new Error(data.error || ('浏览器请求失败 ' + res.status));
    return data;
  }

  let spaces = [];
  let currentId = null;
  let open = false;
  let poll = null;
  let busy = false;

  const toggle = document.createElement('button');
  toggle.className = 'bp-toggle';
  toggle.id = 'bpToggle';
  toggle.setAttribute('aria-label', '打开浏览器面板');
  toggle.setAttribute('aria-expanded', 'false');
  toggle.innerHTML = '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="M15 4v16"/></svg><span class="bp-tip" role="tooltip">浏览器 Space&nbsp;&nbsp;Ctrl+Shift+B</span>';
  const topbar = document.querySelector('.topbar');
  if (topbar) topbar.appendChild(toggle);

  const aside = document.createElement('aside');
  aside.className = 'browser-panel';
  aside.id = 'browserPanel';
  aside.setAttribute('aria-label', '内置浏览器');
  aside.setAttribute('aria-hidden', 'true');
  aside.innerHTML =
    '<div class="bp-inner">' +
      '<div class="bp-toolbar">' +
        '<button class="bp-tbtn" id="bpBack" aria-label="后退" title="后退"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m14.5 5.5-6.5 6.5 6.5 6.5"/></svg></button>' +
        '<button class="bp-tbtn" id="bpFwd" aria-label="前进" title="前进"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="m9.5 5.5 6.5 6.5-6.5 6.5"/></svg></button>' +
        '<form class="bp-addr" id="bpAddrForm"><input id="bpAddr" type="text" placeholder="用 Bing 搜索，或输入网址" autocomplete="off" spellcheck="false" aria-label="用 Bing 搜索，或输入网址"></form>' +
        '<button class="bp-tbtn" id="bpReload" aria-label="刷新" title="刷新"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M20 12a8 8 0 1 1-2.3-5.6M20 3.5V8h-4.5"/></svg></button>' +
        '<button class="bp-tbtn" id="bpClose" aria-label="关闭浏览器面板，返回研伴" title="关闭浏览器面板，返回研伴"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg></button>' +
      '</div>' +
      '<div class="bp-spacebar" id="bpSpaces" role="tablist" aria-label="浏览器 Space"></div>' +
      '<div class="bp-tabs" id="bpTabs" role="tablist" aria-label="Space 标签页"></div>' +
      '<div class="bp-agent-bar" id="bpAgentBar"><span id="bpAgentText"></span>' +
        '<button id="bpTakeover">接管</button><button id="bpResume" hidden>交还智能体</button><button id="bpStopSpace">停止 Space</button></div>' +
      '<div class="bp-body">' +
        '<p class="bp-hint">在上方输入关键词用 Bing 搜索，或输入网址回车打开。网页在独立窗口真打开。</p>' +
        '<details class="bp-agent-details"><summary>智能体操作详情</summary>' +
        '<div class="bp-snap-head"><span>页面 Snapshot（DOM 结构，点 @N 行点击元素）</span><button id="bpSnapBtn">刷新 Snapshot</button></div>' +
        '<div class="bp-fill-row"><input id="bpFillRef" type="text" inputmode="numeric" placeholder="@N" aria-label="元素引用编号">' +
        '<input id="bpFillText" type="text" placeholder="要填入的文字" aria-label="要填入的文字">' +
        '<button id="bpFillBtn">填入</button><button id="bpFillSubmitBtn">填入并回车</button></div>' +
        '<pre class="bp-snap" id="bpSnap">还没有打开网页。在上方输入关键词或网址回车即可。</pre>' +
        '</details>' +
      '</div>' +
    '</div>';
  const app = document.querySelector('.app');
  if (app) app.appendChild(aside);

  const current = () => spaces.find((s) => s.id === currentId && s.state !== 'stopped') ||
    spaces.find((s) => s.state !== 'stopped') || null;

  function render() {
    const cur = current();
    if (cur) currentId = cur.id;
    const bar = $('#bpSpaces');
    bar.innerHTML = spaces.filter((s) => s.state !== 'stopped').map((s) =>
      '<button class="bp-space' + (cur && s.id === cur.id ? ' on' : '') + '" data-space="' + esc(s.id) + '" title="' + esc(s.login || '') + '">' +
      esc(s.name) + (s.isolated ? ' · 隔离' : '') +
      (s.state === 'user-control' ? ' · 你已接管' : ' · 智能体可用') + '</button>'
    ).join('') +
      '<button class="bp-space bp-space-new" id="bpNewSpace">＋ 新建 Space</button>' +
      '<button class="bp-space bp-space-new" id="bpNewIsolated" title="独立 cookie 罐，创建时播种共享登录 cookie，之后互不回流">＋ 隔离 Space</button>';
    bar.querySelectorAll('[data-space]').forEach((b) => { b.onclick = () => { currentId = b.dataset.space; render(); snapshot(); }; });
    $('#bpNewSpace').onclick = () => createSpace(false);
    $('#bpNewIsolated').onclick = () => createSpace(true);

    const tabs = $('#bpTabs');
    tabs.innerHTML = cur ? (cur.tabs || []).map((t) =>
      '<div class="bp-tab' + (t.active ? ' on' : '') + '" role="tab" data-tab="' + esc(t.target_id) + '" title="' + esc(t.url) + '">' +
      '<span class="bp-tt">' + esc(t.title || t.url || '新标签页') + '</span>' +
      '<button class="bp-tx" data-close-tab="' + esc(t.target_id) + '" aria-label="关闭标签页">×</button></div>'
    ).join('') + '<button class="bp-newtab-btn" id="bpNewTab" aria-label="新建标签页" title="新建标签页">＋</button>' : '';
    tabs.querySelectorAll('[data-tab]').forEach((el) => {
      el.onclick = (e) => { if (e.target.closest('[data-close-tab]')) return; call('select_tab', { space_id: cur.id, target_id: el.dataset.tab }); };
    });
    tabs.querySelectorAll('[data-close-tab]').forEach((b) => {
      b.onclick = (e) => { e.stopPropagation(); call('close_tab', { space_id: cur.id, target_id: b.dataset.closeTab }); };
    });
    const nt = $('#bpNewTab');
    if (nt) nt.onclick = () => call('new_tab', { space_id: cur.id, url: $('#bpAddr').value.trim() });

    const agentBar = $('#bpAgentBar');
    if (cur) {
      agentBar.classList.add('on');
      $('#bpAgentText').textContent = cur.state === 'user-control'
        ? '你已接管「' + cur.name + '」，智能体已暂停'
        : '「' + cur.name + '」智能体可用（' + (cur.login || '') + '）';
      $('#bpTakeover').hidden = cur.state === 'user-control';
      $('#bpResume').hidden = cur.state !== 'user-control';
    } else {
      agentBar.classList.remove('on');
    }
    const activeTab = cur && (cur.tabs || []).find((t) => t.active);
    if (activeTab && document.activeElement !== $('#bpAddr')) $('#bpAddr').value = activeTab.url || '';
  }

  async function refresh() {
    try {
      const data = await api('state');
      spaces = data.spaces || [];
      render();
    } catch (e) { /* 面板关着时静默 */ }
  }

  async function call(action, extra) {
    if (busy) return;
    busy = true;
    try {
      const data = await api(action, extra);
      if (data.spaces) { spaces = data.spaces; }
      if (data.space_id) currentId = data.space_id;
      render();
      return data;
    } catch (e) { toast(e.message); }
    finally { busy = false; }
  }

  async function createSpace(isolated) {
    const url = $('#bpAddr').value.trim();
    const data = await call('create_space', { url, isolated, name: isolated ? '隔离 Space' : '我的 Space' });
    if (data) { toast(isolated ? '隔离窗口已打开' : '浏览器已打开，网页在独立窗口'); snapshot(); }
  }

  async function snapshot() {
    const cur = current();
    if (!cur) return;
    try {
      const data = await api('snapshot', { space_id: cur.id });
      const snap = data.snapshot;
      const box = $('#bpSnap');
      box.innerHTML = esc(snap.title + '  ' + snap.url + '\n').replace(/\n/g, '<br>') +
        esc(snap.content).split('\n').map((line) => {
          const m = line.match(/@(\d+)/);
          return m ? '<span class="bp-ref-line" data-ref="' + m[1] + '" title="点击这个元素">' + line + '</span>' : line;
        }).join('\n') + (snap.truncated ? '\n…（Snapshot 已截断）' : '');
      box.querySelectorAll('[data-ref]').forEach((el) => {
        el.onclick = async () => {
          $('#bpFillRef').value = el.dataset.ref;
          await call('act', { space_id: cur.id, act: { kind: 'click', ref: Number(el.dataset.ref) } });
          snapshot();
        };
      });
    } catch (e) { $('#bpSnap').textContent = e.message; }
  }

  $('#bpAddrForm').onsubmit = async (e) => {
    e.preventDefault();
    const cur = current();
    const url = $('#bpAddr').value.trim();
    if (!url) return;
    if (!cur) { await createSpace(false); return; }
    await call('navigate', { space_id: cur.id, url });
    snapshot();
  };
  $('#bpBack').onclick = async () => { const c = current(); if (c) { await call('act', { space_id: c.id, act: { kind: 'back' } }); snapshot(); } };
  $('#bpFwd').onclick = async () => { const c = current(); if (c) { await call('act', { space_id: c.id, act: { kind: 'forward' } }); snapshot(); } };
  $('#bpReload').onclick = async () => { const c = current(); if (c) { await call('act', { space_id: c.id, act: { kind: 'reload' } }); snapshot(); } };
  $('#bpSnapBtn').onclick = snapshot;
  $('#bpTakeover').onclick = async () => { const c = current(); if (c) { await call('takeover', { space_id: c.id }); toast('已接管，智能体操作已暂停，Space 窗口已置前'); } };
  $('#bpResume').onclick = async () => { const c = current(); if (c) { await call('resume', { space_id: c.id }); toast('已交还智能体'); } };
  $('#bpStopSpace').onclick = async () => { const c = current(); if (c) { await call('stop_space', { space_id: c.id }); $('#bpSnap').textContent = 'Space 已停止。'; } };
  async function fill(submit) {
    const c = current();
    const ref = Number($('#bpFillRef').value);
    if (!c || !ref) { toast('先刷新 Snapshot，填 @N 编号'); return; }
    await call('act', { space_id: c.id, act: { kind: 'fill', ref, text: $('#bpFillText').value, submit } });
    snapshot();
  }
  $('#bpFillBtn').onclick = () => fill(false);
  $('#bpFillSubmitBtn').onclick = () => fill(true);

  function setOpen(v) {
    open = v;
    aside.classList.toggle('open', v);
    aside.setAttribute('aria-hidden', v ? 'false' : 'true');
    toggle.classList.toggle('on', v);
    toggle.setAttribute('aria-expanded', v ? 'true' : 'false');
    clearInterval(poll);
    if (v) { refresh().then(snapshot); poll = setInterval(refresh, 3000); }
  }
  toggle.onclick = () => setOpen(!open);
  $('#bpClose').onclick = () => setOpen(false);
  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && (e.key === 'B' || e.key === 'b')) { e.preventDefault(); setOpen(!open); }
    else if (e.key === 'Escape' && open) { setOpen(false); }
  });

  // 链接「应用内打开」：打开面板并在 Space 里真导航（无 Space 先建）。
  async function navigate(url) {
    setOpen(true);
    const target = String(url || '').trim();
    if (!target) return;
    await refresh();
    const cur = current();
    if (!cur) {
      $('#bpAddr').value = target;
      await createSpace(false);
      return;
    }
    $('#bpAddr').value = target;
    await call('navigate', { space_id: cur.id, url: target });
    snapshot();
  }

  window.__yanbanBrowserPanel = { open: () => setOpen(true), close: () => setOpen(false), refresh, snapshot, navigate };
})();
