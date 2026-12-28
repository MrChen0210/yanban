/* 全部对话页（Go/Wails）：侧栏「查看全部」的整页列表。
 * 数据唯一来源 POST /migration/chat action=list（与侧栏最近对话同一账本）；
 * 打开走 index 的 openRecent（按 id 精确打开），删除走 action=delete 真落盘。
 * 后端对话记录没有置顶/归档/时间戳字段，这里不编造这些状态。 */
(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"']/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };

  const style = document.createElement('style');
  style.textContent = [
    '.yb-all{position:fixed;inset:0 0 0 var(--side-w,288px);background:var(--main,#F2F2F3);z-index:90;overflow:auto;padding:40px 24px 64px;display:none}',
    '@media(max-width:760px){.yb-all{inset:0;padding:20px 16px}}',
    '.yb-all.open{display:block}.yb-all-inner{max-width:760px;margin:0 auto}',
    '.yb-all-head{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:20px}',
    '.yb-all h1{font-size:28px;font-weight:600;letter-spacing:-.01em;margin:0;color:var(--ink,#191919)}',
    '.yb-all-bar{display:flex;gap:10px;align-items:center;margin-bottom:8px;flex-wrap:wrap}',
    '.yb-all-search{flex:1;min-width:180px;height:40px;border:1px solid var(--border,#e5e7eb);border-radius:12px;padding:0 14px;font:inherit;background:var(--card,#fff);color:var(--ink,#191919);outline:none}',
    '.yb-all-search:focus{border-color:#b9c8dd}',
    '.yb-all-btn{height:36px;padding:0 16px;border-radius:999px;border:1px solid var(--border,#e5e7eb);background:var(--card,#fff);color:var(--ink,#191919);font:inherit;font-size:13.5px;cursor:pointer}',
    '.yb-all-btn.primary{background:var(--primary,#2E6BE6);border-color:transparent;color:#fff}',
    '.yb-all-card{background:var(--card,#fff);border-radius:20px;padding:6px}',
    '.yb-all-row{display:flex;align-items:center;gap:12px;padding:12px;border-radius:14px;cursor:pointer}',
    '.yb-all-row:hover{background:var(--hover,#f5f8fc)}',
    '.yb-all-row:focus-visible{outline:2px solid #b9c8dd;outline-offset:-2px}',
    '.yb-all-main{flex:1;min-width:0}',
    '.yb-all-title{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:15px;color:var(--ink,#1e1e1e)}',
    '.yb-all-sub{font-size:12.5px;color:var(--sub,#9a9a9a);margin-top:2px}',
    '.yb-all-del{border:none;background:transparent;cursor:pointer;font-size:13px;color:var(--sub,#8a8a8a);padding:6px 10px;border-radius:8px;flex:0 0 auto}',
    '.yb-all-del:hover{background:#f0f0f0;color:var(--danger,#c0392b)}',
    '.yb-all-empty{color:var(--sub,#8a8a8a);padding:32px 12px;text-align:center}',
  ].join('\n');
  document.head.appendChild(style);

  const page = document.createElement('div');
  page.className = 'yb-all';
  page.setAttribute('role', 'dialog');
  page.setAttribute('aria-label', '全部对话');
  document.body.appendChild(page);

  let rows = [];
  let query = '';
  let loadError = '';

  async function chatApi(action, data) {
    const r = await fetch('/migration/chat', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({}, data || {}, { action })), cache: 'no-store',
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error((body && (body.error || body.message)) || ('对话服务未响应（HTTP ' + r.status + '）'));
    return body;
  }

  function titleOf(c) {
    const t = String((c && c.title) || '').trim();
    return t && t !== 'New conversation' ? t : '未命名对话';
  }

  function render() {
    const q = query.trim().toLowerCase();
    const shown = rows.filter((c) => !q || titleOf(c).toLowerCase().includes(q));
    page.innerHTML = '<div class="yb-all-inner"><div class="yb-all-head"><h1>全部对话</h1><span>' +
      '<button class="yb-all-btn primary" id="ybAllNew" type="button">新建对话</button> ' +
      '<button class="yb-all-btn" id="ybAllClose" type="button">关闭</button></span></div>' +
      '<div class="yb-all-bar"><input class="yb-all-search" id="ybAllSearch" placeholder="搜索对话" value="' + esc(query) + '" aria-label="搜索对话"></div>' +
      (loadError
        ? '<p class="yb-all-empty">读取对话失败：' + esc(loadError) + ' <button class="yb-all-btn" id="ybAllRetry" type="button">重试</button></p>'
        : shown.length
          ? '<div class="yb-all-card">' + shown.map((c) =>
            '<div class="yb-all-row" tabindex="0" data-id="' + esc(c.id) + '">' +
            '<span class="yb-all-main"><span class="yb-all-title">' + esc(titleOf(c)) + '</span>' +
            (String(c.id) === String(window.__yanbanConvId || '')
              ? '<span class="yb-all-sub" style="display:block">当前对话</span>' : '') +
            '</span><button class="yb-all-del" type="button" data-del="' + esc(c.id) + '" aria-label="删除对话「' + esc(titleOf(c)) + '」">删除</button></div>').join('') + '</div>'
          : '<p class="yb-all-empty">' + (q ? '没有符合条件的对话。' : '还没有对话，点「新建对话」开始。') + '</p>') +
      '</div>';
    const search = page.querySelector('#ybAllSearch');
    search.oninput = (e) => {
      query = e.target.value;
      const pos = e.target.selectionStart;
      render();
      const s = page.querySelector('#ybAllSearch');
      s.focus(); s.setSelectionRange(pos, pos);
    };
    page.querySelector('#ybAllClose').onclick = closeAll;
    page.querySelector('#ybAllNew').onclick = () => {
      closeAll();
      const nav = document.querySelector('.nav-item[data-id="new"]');
      if (nav) nav.click();
      else if (typeof window.showView === 'function') window.showView('home');
    };
    const retry = page.querySelector('#ybAllRetry');
    if (retry) retry.onclick = () => openAll();
    page.querySelectorAll('.yb-all-row').forEach((row) => {
      const open = () => {
        const conv = rows.find((c) => String(c.id) === row.dataset.id);
        if (!conv) return;
        closeAll();
        window.__yanbanOpenConvId = conv.id;
        if (typeof window.openRecent === 'function') window.openRecent(titleOf(conv));
      };
      row.onclick = (e) => { if (!e.target.closest('[data-del]')) open(); };
      row.onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open(); } };
    });
    page.querySelectorAll('[data-del]').forEach((btn) => {
      btn.onclick = async (e) => {
        e.stopPropagation();
        const conv = rows.find((c) => String(c.id) === btn.dataset.del);
        if (!conv) return;
        const ok = typeof window.showModal === 'function'
          ? await window.showModal({ title: '删除对话？', text: '将删除对话「' + titleOf(conv) + '」，此操作无法撤销。', okText: '删除对话', danger: true })
          : false;
        if (!ok) return;
        try {
          await chatApi('delete', { id: conv.id });
          rows = rows.filter((c) => String(c.id) !== String(conv.id));
          if (String(window.__yanbanConvId || '') === String(conv.id)) window.__yanbanConvId = null;
          if (typeof window.loadRecentConversations === 'function') window.loadRecentConversations();
          render();
          toast('已删除「' + titleOf(conv) + '」');
        } catch (err) { toast(String(err && err.message || err)); }
      };
    });
  }

  async function openAll() {
    page.classList.add('open');
    loadError = '';
    render();
    try {
      const all = await chatApi('list');
      rows = Array.isArray(all) ? all : [];
    } catch (err) {
      rows = [];
      loadError = String(err && err.message || err);
    }
    if (page.classList.contains('open')) render();
  }
  function closeAll() { page.classList.remove('open'); }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && page.classList.contains('open')) closeAll();
  });
  document.addEventListener('click', (e) => {
    if (!page.classList.contains('open')) return;
    if (e.target.closest('.sidebar') && !e.target.closest('#viewAll')) closeAll();
  }, true);

  const viewAll = document.getElementById('viewAll');
  if (viewAll) {
    viewAll.onclick = openAll;
    viewAll.style.cursor = 'pointer';
    viewAll.setAttribute('role', 'button');
    viewAll.setAttribute('tabindex', '0');
    viewAll.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openAll(); }
    });
  }
  window.__yanbanOpenAllChats = openAll;
})();
