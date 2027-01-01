/* 全部对话页（桌面 Wails 与前端预览共用）：
 * 数据来源 POST /migration/chat action=list（与最近对话同一账本）；
 * 打开走 openRecent（wails）或同源 list/get 渲染（预览），删除走 action=delete 并二次确认。
 * 不编造后端未提供的时间戳/置顶/归档状态：仅当条目带有 updated_at_ms 时展示时间与分组。 */
(() => {
  'use strict';
  if (window.__yanbanAllChatsInstalled) return;
  window.__yanbanAllChatsInstalled = true;

  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"']/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };

  const ICONS = {
    chat: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5Z"/></svg>',
    search: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
    plus: '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>',
    x: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6 6 18"/></svg>',
    trash: '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 6h18M8 6V4.5A1.5 1.5 0 0 1 9.5 3h5A1.5 1.5 0 0 1 16 4.5V6M19 6l-.8 13a2 2 0 0 1-2 1.9H7.8a2 2 0 0 1-2-1.9L5 6M10 10.5v6M14 10.5v6"/></svg>',
    chev: '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>',
    empty: '<svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.5 8.5 0 0 1-8.5 8.5c-1.5 0-2.9-.4-4.1-1L3 20l1-5.4A8.5 8.5 0 1 1 21 11.5Z"/><path d="M8.5 11.5h7"/></svg>',
    warn: '<svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 8v4.5M12 16h.01"/></svg>',
  };

  const style = document.createElement('style');
  style.textContent = `
    html:root body#yanbanApp .yb-all{position:fixed;inset:0 0 0 var(--side-w,288px);z-index:95;overflow-y:auto;padding:38px 32px 56px;box-sizing:border-box;display:none;
      background:linear-gradient(165deg,#F2F8FF 0%,#E9F3FD 55%,#E4F0FC 100%);background-attachment:fixed}
    html:root body#yanbanApp .yb-all.open{display:block}
    html:root[data-theme="dark"] body#yanbanApp .yb-all{background:#182029}
    @media(max-width:760px){html:root body#yanbanApp .yb-all{inset:0;padding:20px 14px 40px}}
    .yb-all-inner{max-width:880px;margin:0 auto;width:100%;box-sizing:border-box}
    .yb-all-head{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;margin-bottom:22px}
    .yb-all-titlebox{min-width:0}
    .yb-all-titlerow{display:flex;align-items:center;gap:11px;flex-wrap:wrap}
    .yb-all-title-ico{width:36px;height:36px;flex:none;display:inline-flex;align-items:center;justify-content:center;border-radius:11px!important;background-color:#FFFFFF;color:#2F7DE1;box-shadow:0 2px 8px rgba(47,125,225,.12)!important;border:1px solid rgba(88,166,232,.18)}
    .yb-all h1{font-size:22px!important;font-weight:700!important;margin:0;color:#182A3A!important;letter-spacing:-.01em;line-height:1.25}
    html:root[data-theme="dark"] body#yanbanApp .yb-all h1{color:#EDF2F8!important}
    .yb-all-count{display:inline-flex;align-items:center;height:22px;padding:0 9px;border-radius:999px!important;background-color:rgba(88,166,232,.13);color:#2373B5;font-size:11.5px;font-weight:600}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-title-ico{background-color:#263242;color:#7CC2FF;border-color:rgba(124,194,255,.2)}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-count{background-color:rgba(124,194,255,.16);color:#8FC6FA}
    .yb-all-subtitle{margin:8px 0 0;font-size:12.5px;color:#5B7086;line-height:1.5}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-subtitle{color:#8FA3BA}
    .yb-all-head-acts{display:flex;align-items:center;gap:10px;flex:none}
    .yb-all button{font-family:inherit;cursor:pointer;box-sizing:border-box}
    .yb-all-new{height:36px;min-height:36px;padding:0 16px;display:inline-flex;align-items:center;gap:6px;border-radius:999px!important;font-size:13px;font-weight:600;
      color:#FFFFFF!important;border:1px solid #2F7DE1!important;background-color:#2F7DE1!important;background-image:none!important;box-shadow:none!important;transition:background-color .14s ease}
    .yb-all-new:hover{color:#FFFFFF!important;border-color:#2469C4!important;background-color:#2469C4!important;background-image:none!important;box-shadow:none!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-new{color:#10202F!important;border-color:#7CC2FF!important;background-color:#7CC2FF!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-new:hover{background-color:#96D0FF!important;border-color:#96D0FF!important}
    .yb-all-close{width:36px;height:36px;min-width:36px;padding:0;display:inline-flex;align-items:center;justify-content:center;border-radius:50%!important;
      color:#5B7086!important;border:1px solid rgba(88,166,232,.16)!important;background-color:rgba(255,255,255,.88)!important;background-image:none!important;box-shadow:none!important;transition:background-color .14s ease,color .14s ease}
    .yb-all-close:hover{color:#182A3A!important;border-color:rgba(88,166,232,.32)!important;background-color:#FFFFFF!important;background-image:none!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-close{color:#B6C5D6!important;background-color:#242E3B!important;border-color:rgba(255,255,255,.08)!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-close:hover{color:#FFFFFF!important;background-color:#2E3A49!important}
    .yb-all-bar{display:flex;align-items:center;gap:14px;margin-bottom:16px;flex-wrap:wrap}
    .yb-all-search-wrap{position:relative;flex:1 1 260px;max-width:520px}
    .yb-all-search-ico{position:absolute;left:13px;top:50%;transform:translateY(-50%);color:#6D8BA8;pointer-events:none;display:inline-flex}
    .yb-all input.yb-all-search{width:100%;height:40px!important;min-height:40px!important;padding:0 36px 0 38px!important;border-radius:12px!important;
      font:inherit;font-size:13.5px;color:#182A3A!important;border:1px solid rgba(88,166,232,.16)!important;background-color:rgba(255,255,255,.92)!important;
      background-image:none!important;box-shadow:none!important;outline:none!important;box-sizing:border-box}
    .yb-all input.yb-all-search::placeholder{color:#8BA1B8}
    .yb-all input.yb-all-search:focus{background-color:#FFFFFF!important;border-color:rgba(47,125,225,.42)!important;box-shadow:0 0 0 3px rgba(88,166,232,.14)!important;outline:none!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all input.yb-all-search{color:#E8EEF6!important;background-color:#222C38!important;border-color:rgba(124,194,255,.14)!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all input.yb-all-search:focus{background-color:#1E2732!important;border-color:rgba(124,194,255,.38)!important;box-shadow:0 0 0 3px rgba(124,194,255,.14)!important}
    .yb-all-clear{position:absolute;right:8px;top:50%;transform:translateY(-50%);width:24px;height:24px;padding:0;display:inline-flex;align-items:center;justify-content:center;
      border-radius:50%!important;color:#6B7F95!important;border:0!important;background-color:transparent!important;background-image:none!important;box-shadow:none!important}
    .yb-all-clear svg{width:13px;height:13px}
    .yb-all-clear:hover{color:#2373B5!important;background-color:rgba(88,166,232,.14)!important}
    .yb-all-clear[hidden]{display:none!important}
    .yb-all-hint{font-size:12px;color:#7A8EA5;margin-left:auto}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-hint{color:#8FA3BA}
    .yb-all-card{background-color:rgba(255,255,255,.94)!important;background-image:none!important;border:1px solid rgba(88,166,232,.14)!important;
      border-radius:20px!important;padding:8px;box-sizing:border-box;box-shadow:0 10px 30px rgba(24,58,96,.06)!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-card{background-color:#222B36!important;border-color:rgba(255,255,255,.07)!important;box-shadow:0 12px 32px rgba(0,0,0,.25)!important}
    .yb-all-group{display:flex;align-items:center;justify-content:space-between;font-size:11.5px;font-weight:600;color:#6B7F95;padding:10px 12px 6px;user-select:none}
    .yb-all-group:first-child{padding-top:6px}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-group{color:#8FA3BA}
    .yb-all-row{display:flex;align-items:center;gap:12px;padding:10px 12px;border-radius:13px;cursor:pointer;min-height:62px;box-sizing:border-box;outline:none;transition:background-color .12s ease}
    .yb-all-row:hover{background-color:rgba(88,166,232,.08)}
    .yb-all-row:focus-visible{background-color:rgba(88,166,232,.12);box-shadow:inset 0 0 0 1.5px rgba(47,125,225,.35)}
    .yb-all-row.is-current{background-color:rgba(47,125,225,.07)}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-row:hover{background-color:rgba(124,194,255,.08)}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-row.is-current{background-color:rgba(124,194,255,.12)}
    .yb-all-ico{width:34px;height:34px;flex:none;display:inline-flex;align-items:center;justify-content:center;border-radius:10px!important;background-color:rgba(88,166,232,.12);color:#2F7DE1}
    .yb-all-ico svg{width:17px;height:17px}
    .yb-all-row.is-current .yb-all-ico{background-color:#2F7DE1;color:#FFFFFF}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-ico{background-color:rgba(124,194,255,.13);color:#8FC6FA}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-row.is-current .yb-all-ico{background-color:#5FA8F5;color:#10202F}
    .yb-all-main{flex:1;min-width:0;display:flex;flex-direction:column;gap:4px}
    .yb-all-title{font-size:14px;font-weight:550;color:#182A3A;line-height:1.3;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-title{color:#E8EEF6}
    .yb-all-cur{display:inline-block;vertical-align:1px;margin-left:8px;padding:1px 7px;font-size:10.5px;font-weight:600;border-radius:999px!important;background-color:rgba(47,125,225,.12);color:#2373B5;line-height:1.4}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-cur{background-color:rgba(124,194,255,.16);color:#8FC6FA}
    .yb-all-meta{font-size:12px;color:#7A8EA5;line-height:1.35;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-meta{color:#8FA3BA}
    .yb-all-acts{display:flex;align-items:center;gap:8px;flex:none;color:#B0C2D4}
    .yb-all-del{width:30px;height:30px;min-height:30px;padding:0;display:inline-flex;align-items:center;justify-content:center;border-radius:8px!important;
      color:#8A9BAE!important;border:0!important;background-color:transparent!important;background-image:none!important;box-shadow:none!important;opacity:0;transition:opacity .12s ease,background-color .12s ease,color .12s ease}
    .yb-all-row:hover .yb-all-del,.yb-all-del:focus-visible{opacity:1}
    .yb-all-del:hover{color:#D14343!important;background-color:rgba(209,67,67,.11)!important;background-image:none!important;box-shadow:none!important}
    @media (hover:none){.yb-all-del{opacity:1}}
    .yb-all-state{padding:46px 20px 42px;display:flex;flex-direction:column;align-items:center;text-align:center;gap:10px}
    .yb-all-state-ico{width:60px;height:60px;border-radius:18px!important;display:inline-flex;align-items:center;justify-content:center;background-color:rgba(88,166,232,.1);color:#2F7DE1;margin-bottom:4px}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-state-ico{background-color:rgba(124,194,255,.12);color:#8FC6FA}
    .yb-all-state h3{margin:0;font-size:15px;font-weight:600;color:#1B2A38}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-state h3{color:#E8EEF6}
    .yb-all-state p{margin:0;font-size:12.5px;color:#7A8EA5;line-height:1.6;max-width:420px}
    .yb-all-state-acts{display:flex;align-items:center;gap:10px;margin-top:8px}
    .yb-all-ghost{height:34px;padding:0 16px;border-radius:999px!important;font-size:12.5px;font-weight:500;color:#2373B5!important;border:1px solid rgba(88,166,232,.28)!important;background-color:rgba(255,255,255,.9)!important;background-image:none!important;box-shadow:none!important}
    .yb-all-ghost:hover{background-color:#F0F7FF!important;border-color:rgba(88,166,232,.5)!important}
    html:root[data-theme="dark"] body#yanbanApp .yb-all-ghost{color:#A8D5FF!important;border-color:rgba(124,194,255,.26)!important;background-color:#263242!important}
    .yb-all-skel{display:flex;flex-direction:column;gap:10px;padding:12px 10px}
    .yb-all-sk{display:flex;align-items:center;gap:12px;padding:8px 6px}
    .yb-all-sk i,.yb-all-sk b{display:block;background-color:rgba(120,160,210,.14);border-radius:8px!important;animation:ybAllPulse 1.2s ease-in-out infinite}
    .yb-all-sk i{width:34px;height:34px;flex:none;border-radius:10px!important}
    .yb-all-sk div{flex:1;display:flex;flex-direction:column;gap:8px}
    .yb-all-sk b:first-child{width:46%;height:12px}
    .yb-all-sk b:last-child{width:26%;height:10px}
    @keyframes ybAllPulse{0%,100%{opacity:.5}50%{opacity:1}}
    @media (prefers-reduced-motion:reduce){.yb-all-sk i,.yb-all-sk b{animation:none!important}}
  `;
  document.head.appendChild(style);

  const page = document.createElement('div');
  page.className = 'yb-all';
  page.setAttribute('role', 'dialog');
  page.setAttribute('aria-modal', 'false');
  page.setAttribute('aria-label', '全部对话');
  page.hidden = true;
  page.innerHTML =
    '<div class="yb-all-inner">' +
      '<div class="yb-all-head">' +
        '<div class="yb-all-titlebox">' +
          '<div class="yb-all-titlerow"><span class="yb-all-title-ico">' + ICONS.chat + '</span><h1>全部对话</h1><span class="yb-all-count" id="ybAllCount">0</span></div>' +
          '<p class="yb-all-subtitle">查看并继续所有普通对话，也可以按标题快速查找</p>' +
        '</div>' +
        '<div class="yb-all-head-acts">' +
          '<button class="yb-all-new" id="ybAllNew" type="button">' + ICONS.plus + '<span>新建对话</span></button>' +
          '<button class="yb-all-close" id="ybAllClose" type="button" title="关闭（Esc）" aria-label="关闭全部对话页">' + ICONS.x + '</button>' +
        '</div>' +
      '</div>' +
      '<div class="yb-all-bar">' +
        '<div class="yb-all-search-wrap"><span class="yb-all-search-ico">' + ICONS.search + '</span>' +
          '<input type="text" class="yb-all-search" id="ybAllSearch" placeholder="搜索对话标题…" autocomplete="off" aria-label="搜索对话">' +
          '<button type="button" class="yb-all-clear" id="ybAllClear" title="清空搜索" aria-label="清空搜索" hidden>' + ICONS.x + '</button>' +
        '</div>' +
        '<span class="yb-all-hint" id="ybAllHint"></span>' +
      '</div>' +
      '<div class="yb-all-card" id="ybAllCard"></div>' +
    '</div>';
  document.body.appendChild(page);

  let rows = [];
  let query = '';
  let loadError = '';
  let loading = false;
  let openSeq = 0;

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
  function tsOf(c) { const t = Number(c && c.updated_at_ms); return isFinite(t) && t > 0 ? t : 0; }
  function countOf(c) {
    if (typeof c.message_count === 'number') return c.message_count;
    if (Array.isArray(c.messages)) return c.messages.length;
    return null;
  }

  function relTime(ts) {
    const diff = Date.now() - ts;
    if (diff < 60000) return '刚刚';
    if (diff < 3600000) return Math.max(1, Math.floor(diff / 60000)) + ' 分钟前';
    if (diff < 86400000) return Math.max(1, Math.floor(diff / 3600000)) + ' 小时前';
    const d = new Date(ts);
    return (d.getMonth() + 1) + '月' + d.getDate() + '日';
  }

  function groupKey(ts) {
    if (!ts) return '';
    const d = new Date(ts), now = new Date();
    const startToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
    const startDay = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    const days = Math.round((startToday - startDay) / 86400000);
    if (days <= 0) return '今天';
    if (days === 1) return '昨天';
    if (days < 7) return '最近 7 天';
    return '更早';
  }

  function metaHtml(c) {
    const parts = [];
    const cnt = countOf(c);
    if (cnt != null) parts.push(cnt + ' 条消息');
    const ts = tsOf(c);
    if (ts) parts.push(relTime(ts));
    return parts.join(' · ');
  }

  function rowHtml(c) {
    const cur = String(c.id) === String(window.__yanbanConvId || '');
    const meta = metaHtml(c);
    return '<div class="yb-all-row' + (cur ? ' is-current' : '') + '" tabindex="0" role="button" data-id="' + esc(c.id) + '">' +
      '<span class="yb-all-ico">' + ICONS.chat + '</span>' +
      '<div class="yb-all-main">' +
        '<div class="yb-all-title">' + esc(titleOf(c)) + (cur ? '<span class="yb-all-cur">当前对话</span>' : '') + '</div>' +
        (meta ? '<div class="yb-all-meta">' + esc(meta) + '</div>' : '') +
      '</div>' +
      '<div class="yb-all-acts">' +
        '<button type="button" class="yb-all-del" data-del="' + esc(c.id) + '" title="删除对话" aria-label="删除对话「' + esc(titleOf(c)) + '」">' + ICONS.trash + '</button>' +
        '<span class="yb-all-chev" aria-hidden="true">' + ICONS.chev + '</span>' +
      '</div></div>';
  }

  function renderList() {
    const card = page.querySelector('#ybAllCard');
    const cntEl = page.querySelector('#ybAllCount');
    const hint = page.querySelector('#ybAllHint');
    const clear = page.querySelector('#ybAllClear');
    if (!card) return;
    if (cntEl) cntEl.textContent = String(rows.length);
    if (clear) clear.hidden = !query;
    if (hint) hint.textContent = query.trim() ? '' : (rows.length ? '共 ' + rows.length + ' 个对话' : '');

    if (loading) {
      card.innerHTML = '<div class="yb-all-skel">' + [0, 1, 2].map(() => '<div class="yb-all-sk"><i></i><div><b></b><b></b></div></div>').join('') + '</div>';
      return;
    }
    if (loadError) {
      card.innerHTML = '<div class="yb-all-state"><span class="yb-all-state-ico">' + ICONS.warn + '</span><h3>读取对话列表失败</h3><p>' + esc(loadError) + '</p>' +
        '<div class="yb-all-state-acts"><button type="button" class="yb-all-new" data-act="retry">重试</button></div></div>';
      return;
    }
    const q = query.trim().toLowerCase();
    const shown = rows.filter((c) => !q || titleOf(c).toLowerCase().includes(q));
    if (!shown.length) {
      if (q) {
        card.innerHTML = '<div class="yb-all-state"><span class="yb-all-state-ico">' + ICONS.search + '</span><h3>没有找到匹配的对话</h3><p>换个关键词试试，或者清空搜索查看全部对话。</p>' +
          '<div class="yb-all-state-acts"><button type="button" class="yb-all-ghost" data-act="clear-query">清空搜索</button></div></div>';
      } else {
        card.innerHTML = '<div class="yb-all-state"><span class="yb-all-state-ico">' + ICONS.empty + '</span><h3>还没有普通对话</h3><p>在首页或侧栏「新建」开始一段对话后，会自动出现在这里。</p>' +
          '<div class="yb-all-state-acts"><button type="button" class="yb-all-new" data-act="new">' + ICONS.plus + '<span>新建对话</span></button></div></div>';
      }
      return;
    }
    const hasTs = shown.some((c) => tsOf(c) > 0);
    const ordered = shown.slice();
    if (hasTs) ordered.sort((a, b) => (tsOf(b) - tsOf(a)));

    let html = '', lastGroup = null;
    ordered.forEach((c) => {
      const g = groupKey(tsOf(c));
      if (hasTs && g !== lastGroup) {
        html += '<div class="yb-all-group"><span>' + esc(g || '全部对话') + '</span></div>';
        lastGroup = g;
      }
      html += rowHtml(c);
    });
    card.innerHTML = html;
  }

  async function openRow(conv) {
    if (!conv) return;
    closeAll();
    window.__yanbanOpenConvId = conv.id;
    const title = titleOf(conv);
    const wails = typeof window.isWailsRuntime === 'function' ? window.isWailsRuntime() : (new URLSearchParams(location.search).get('runtime') === 'wails');
    if (wails && typeof window.openRecent === 'function') {
      window.openRecent(title);
      return;
    }
    if (typeof window.showView === 'function') window.showView('chat');
    const chat = document.getElementById('chat');
    if (chat) chat.innerHTML = '';
    try { window.currentChatTitle = title; } catch (e) {}
    try {
      const all = await chatApi('list');
      const hit = (Array.isArray(all) ? all : []).filter((c) => String(c.id) === String(conv.id))[0] || conv;
      window.__yanbanConvId = hit.id || conv.id;
      const full = await chatApi('get', { id: hit.id });
      const msgs = (full && full.messages) || [];
      if (chat) chat.innerHTML = '';
      msgs.forEach((m) => {
        if (m.role === 'user' && typeof window.addUser === 'function') window.addUser(m.content);
        else if (typeof window.addAssistant === 'function') window.addAssistant(m.content);
      });
      if (!msgs.length && typeof window.addAssistant === 'function') window.addAssistant('这条对话还没有消息，在下方输入框继续发送。');
      if (typeof window.scrollBottom === 'function') window.scrollBottom();
      window.dispatchEvent(new CustomEvent('yanban:chat-opened', { detail: { convId: window.__yanbanConvId, title } }));
    } catch (err) {
      if (chat) chat.innerHTML = '';
      if (typeof window.addAssistant === 'function') window.addAssistant('读取对话失败：' + String(err && err.message || err));
    }
  }

  async function deleteRow(conv) {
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
      renderList();
      toast('已删除「' + titleOf(conv) + '」');
    } catch (err) {
      toast(String(err && err.message || err));
    }
  }

  function startNew() {
    closeAll();
    const nav = document.querySelector('.nav-item[data-id="new"]');
    if (nav) nav.click();
    else if (typeof window.showView === 'function') window.showView('home');
  }

  const searchInput = page.querySelector('#ybAllSearch');
  searchInput.addEventListener('input', () => {
    query = searchInput.value;
    renderList();
  });
  searchInput.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && query) { e.stopPropagation(); query = ''; searchInput.value = ''; renderList(); }
  });
  page.querySelector('#ybAllClose').addEventListener('click', closeAll);
  page.querySelector('#ybAllNew').addEventListener('click', startNew);
  page.querySelector('#ybAllClear').addEventListener('click', () => {
    query = ''; searchInput.value = ''; renderList(); searchInput.focus();
  });
  page.addEventListener('click', (e) => {
    const t = e.target;
    if (!t || !t.closest) return;
    const del = t.closest('[data-del]');
    if (del) {
      e.stopPropagation();
      deleteRow(rows.find((c) => String(c.id) === String(del.getAttribute('data-del'))));
      return;
    }
    const row = t.closest('.yb-all-row[data-id]');
    if (row) {
      openRow(rows.find((c) => String(c.id) === String(row.getAttribute('data-id'))));
      return;
    }
    const act = t.closest('[data-act]');
    if (act) {
      const kind = act.getAttribute('data-act');
      if (kind === 'new') startNew();
      else if (kind === 'retry') openAll();
      else if (kind === 'clear-query') { query = ''; searchInput.value = ''; renderList(); searchInput.focus(); }
    }
  });
  page.addEventListener('keydown', (e) => {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.classList && e.target.classList.contains('yb-all-row')) {
      e.preventDefault();
      openRow(rows.find((c) => String(c.id) === String(e.target.getAttribute('data-id'))));
    }
  });

  async function openAll() {
    try {
      if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
      else document.querySelectorAll('.settings-overlay.open').forEach((el) => el.classList.remove('open'));
    } catch (e) {}
    const seq = ++openSeq;
    page.hidden = false;
    page.classList.add('open');
    loadError = '';
    loading = true;
    renderList();
    try {
      const all = await chatApi('list');
      if (seq !== openSeq || !page.classList.contains('open')) return;
      rows = Array.isArray(all) ? all : [];
    } catch (err) {
      if (seq !== openSeq || !page.classList.contains('open')) return;
      rows = [];
      loadError = String(err && err.message || err);
    }
    loading = false;
    renderList();
    // 窄屏（手机宽度）打开页面时不自动聚焦搜索框，避免一进来就弹软键盘盖住列表
    if (window.innerWidth > 760) setTimeout(() => { try { searchInput.focus(); } catch (e) {} }, 40);
  }
  function closeAll() {
    openSeq++;
    page.classList.remove('open');
    page.hidden = true;
  }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && page.classList.contains('open')) closeAll();
  });
  document.addEventListener('click', (e) => {
    if (!page.classList.contains('open')) return;
    if (e.target.closest && e.target.closest('.sidebar')) closeAll();
  }, true);

  const viewAll = document.getElementById('viewAll');
  if (viewAll) {
    viewAll.style.cursor = 'pointer';
    viewAll.onclick = openAll;
  }
  window.__yanbanOpenAllChats = openAll;
  window.__yanbanCloseAllChats = closeAll;
})();
