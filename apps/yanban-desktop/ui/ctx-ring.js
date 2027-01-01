/* 上下文用量圆环（WorkBuddy 分段滑杆版）：
 * 圆环按钮 + 悬停百分比气泡 + 点击弹出分类用量卡 + 分段上下文滑杆 + 锚点 Tooltip + 顶部切换 Toast。
 * 数值按系统/工具/对话/MCP/技能估算汇总；纯前端同步切换，持久化键 yb-ctx-window-tokens。 */
(function () {
  'use strict';
  if (window.__YANBAN_CTX_RING_V2__) return;
  window.__YANBAN_CTX_RING_V2__ = true;

  var CIRC = 2 * Math.PI * 7;
  var CATS = [
    { name: '系统提示词', color: '#5B5CE2', key: 'system' },
    { name: '工具及子智能体', color: '#1DB981', key: 'tools' },
    { name: '对话消息', color: '#F5A623', key: 'conv' },
    { name: '连接器及MCP', color: '#9B59D0', key: 'mcp' },
    { name: '技能', color: '#EC4899', key: 'skills' },
  ];
  var STORAGE_KEY = 'yb-ctx-window-tokens';
  var DEFAULT_FALLBACK = [200000, 1000000];
  var TIERS_2 = ['default', 'extraLong'];
  var TIERS_3 = ['default', 'moderate', 'extraLong'];
  var TIER_ZH = { default: '默认', moderate: '适中', extraLong: '超长' };

  var preferredTokens = 200000;
  try {
    var savedRaw = localStorage.getItem(STORAGE_KEY);
    if (savedRaw !== null && String(savedRaw).trim() !== '') {
      var savedNum = Number(savedRaw);
      if (isFinite(savedNum) && Math.floor(savedNum) === savedNum && savedNum >= 4096) preferredTokens = savedNum;
    }
  } catch (e) {}

  var busyOverride = null;
  (function initBusyFromUrl() {
    try {
      var localEnv = location.protocol === 'file:' || location.hostname === 'localhost' || location.hostname === '127.0.0.1';
      if (!localEnv) return;
      var q = new URLSearchParams(location.search).get('ctxBusy');
      if (q === '1') busyOverride = true;
      else if (q === '0') busyOverride = false;
    } catch (e) {}
  })();

  var debugLengths = null;
  var options = DEFAULT_FALLBACK.slice();
  var openAnchor = null;
  var lastModelSig = null;
  var activeRunTitles = {};

  var segRefs = null; // {winBox, root, summary, track, rail, thumb, anchorsWrap, buttons:[]}
  var tipEl = null;
  var showTimer = null;
  var currentTipAnchor = null;
  var hoverSuppressed = false;
  var releasePoint = null;
  var lastInputWasKeyboard = false;
  var lastTouchAt = 0;
  var suppressNextClick = false;
  var activeDrag = null;

  var toastHost = null, toastEl = null, toastIco = null, toastText = null, toastKind = '';
  var toastCloseTimer = null, toastHideTimer = null, toastAnimTimer = null;

  var stackBars = [], legendPcts = [];
  var bigRaf = 0, bigTimer = null, bigTarget = null;

  function reducedMotion() {
    try { return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches); }
    catch (e) { return false; }
  }

  function injectStyle() {
    if (document.getElementById('ctxRingV2Style')) return;
    var st = document.createElement('style');
    st.id = 'ctxRingV2Style';
    st.textContent =
      '.ctx-ring-wrap{position:relative;display:inline-flex;align-items:center;margin-right:4px;vertical-align:middle}' +
      '.ctx-ring{width:30px;height:30px;border:0;border-radius:50%!important;background:transparent;display:inline-flex;align-items:center;justify-content:center;padding:0;cursor:pointer;color:var(--sub);box-shadow:none!important}' +
      '.ctx-ring:hover{background:var(--hover,rgba(88,166,232,.10))}' +
      '.ctx-ring svg{width:20px;height:20px;display:block;transform:none}' +
      '.ctx-ring .ctx-track{stroke:rgba(120,145,175,.24)}' +
      '.ctx-ring .ctx-arc{stroke:#58A6E8;transition:stroke-dashoffset .3s cubic-bezier(.4,0,.2,1)!important}' +
      'html[data-theme="dark"] .ctx-ring .ctx-track{stroke:rgba(255,255,255,.16)}' +
      'html[data-theme="dark"] .ctx-ring .ctx-arc{stroke:#7CC2FF}' +
      '.ctx-tooltip{position:absolute;left:50%;bottom:calc(100% + 9px);transform:translateX(-50%);width:max-content;max-width:calc(100vw - 32px);background:#3F3F46;color:#fff;font-size:12px;line-height:1.35;padding:6px 10px;border-radius:6px!important;white-space:nowrap;display:none;z-index:90;pointer-events:none;box-shadow:0 4px 14px rgba(0,0,0,.18)}' +
      '.ctx-tooltip::after{content:"";position:absolute;left:50%;top:100%;transform:translateX(-50%);border:5px solid transparent;border-top-color:#3F3F46;border-radius:0!important}' +
      '.ctx-ring-wrap:hover:not(.panel-open) .ctx-tooltip{display:block}' +
      'html:root body#yanbanApp #ctxPanel.ctx-panel{width:min(274px,calc(100vw - 24px))!important;background:#FFFFFF!important;color:#1D2733!important;border:1px solid rgba(15,23,42,.08)!important;border-radius:14px!important;box-shadow:0 14px 34px -12px rgba(15,35,70,.2),0 2px 6px rgba(15,35,70,.04)!important;padding:13px 15px 12px!important;z-index:130!important;text-align:left;box-sizing:border-box}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel.ctx-panel{background:#23262B!important;color:#E8ECF2!important;border-color:rgba(255,255,255,.09)!important}' +
      '#ctxPanel.ctx-panel.open{display:block!important}' +
      '#ctxPanel .ctx-panel-head{display:flex;align-items:center;justify-content:space-between;margin-bottom:7px}' +
      '#ctxPanel .ctx-panel-head h3{margin:0;font-size:12.5px;font-weight:600;color:inherit}' +
      '#ctxPanel .ctx-panel-close{width:22px;height:22px;min-width:0;border:0!important;background:transparent!important;color:#6E7683;border-radius:6px!important;cursor:pointer;display:flex;align-items:center;justify-content:center;padding:0;box-shadow:none!important}' +
      '#ctxPanel .ctx-panel-close:hover{background:rgba(120,145,175,.12)}' +
      '#ctxPanel .ctx-panel-head+div{display:flex;align-items:baseline;gap:8px;margin-bottom:10px;flex-wrap:wrap}' +
      '#ctxPanel .ctx-big-line{display:flex;align-items:baseline;gap:8px;margin-bottom:10px;flex-wrap:wrap}' +
      '#ctxPanel .ctx-big{font-size:21px;font-weight:700;letter-spacing:-.3px;line-height:1.2;color:inherit;font-variant-numeric:tabular-nums}' +
      '#ctxPanel .ctx-sub{font-size:11.5px;color:#6E7785}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-sub{color:#A5B0BE!important}' +
      '#ctxPanel .ctx-stack{display:flex;height:6px;border-radius:999px!important;overflow:hidden;background:rgba(120,145,175,.16);margin-bottom:11px}' +
      '#ctxPanel .ctx-stack i{display:block;height:100%;border-radius:0!important;transition:width .3s cubic-bezier(.2,0,0,1);flex:0 0 auto}' +
      '#ctxPanel .ctx-legend{display:flex;flex-direction:column;gap:6px}' +
      '#ctxPanel .ctx-legend-row{display:flex;align-items:center;gap:8px;font-size:12px;line-height:18px;color:inherit}' +
      '#ctxPanel .ctx-dot{width:7px;height:7px;border-radius:50%!important;flex:0 0 7px}' +
      '#ctxPanel .ctx-pct{margin-left:auto;color:#7A8494;font-variant-numeric:tabular-nums;font-size:11.5px}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-pct{color:#A5B0BE!important}' +
      '#ctxPanel .ctx-sep{height:1px;background:rgba(120,145,175,.16);margin:11px 0 8px}' +
      '#ctxPanel .ctx-window{font-size:12px;font-weight:500;color:inherit;border-radius:0!important}' +
      /* 分段滑杆 */
      '#ctxPanel .context-window-segmented{display:flex;flex-direction:column;gap:5px;width:100%;margin-top:0}' +
      '#ctxPanel .context-window-segmented__summary{color:#1D2733;font-size:12px;font-weight:500;line-height:18px;min-height:18px;text-align:center;font-variant-numeric:tabular-nums}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .context-window-segmented__summary{color:#E8ECF2!important}' +
      '#ctxPanel .context-window-segmented__track{position:relative;width:100%;height:24px;touch-action:none}' +
      '#ctxPanel .context-window-segmented__rail{position:absolute;inset:8px 4px;overflow:hidden;border-radius:9999px!important;background:#F2F2F2}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .context-window-segmented__rail{background:#1F1F1F!important}' +
      '#ctxPanel .context-window-segmented__rail:before{content:"";position:absolute;top:0;bottom:0;left:0;width:var(--wb-context-window-progress,0%);border-radius:9999px!important;background:linear-gradient(90deg,#40D1B3,#00C29A);transition:width .15s cubic-bezier(.4,0,.2,1)}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .context-window-segmented__rail:before{background:linear-gradient(90deg,#22CBA8,#18B897)!important}' +
      '#ctxPanel .context-window-segmented__thumb{position:absolute;z-index:1;top:1px;left:var(--wb-context-window-progress,0%);width:22px;height:22px;border:1px solid #E6E6E6;border-radius:9999px!important;background:#fff;box-shadow:0 1px 5px rgba(0,0,0,.14);pointer-events:none;transform:translate(var(--wb-context-window-thumb-offset,0%));transition:left .15s cubic-bezier(.4,0,.2,1),transform .15s cubic-bezier(.4,0,.2,1)}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .context-window-segmented__thumb{border-color:#3A3A3A!important;background:#fff}' +
      '#ctxPanel .context-window-segmented__track[data-dragging="true"] .context-window-segmented__rail:before,' +
      '#ctxPanel .context-window-segmented__track[data-dragging="true"] .context-window-segmented__thumb{transition:none!important}' +
      '#ctxPanel .context-window-segmented__anchors{position:relative;z-index:2;display:flex;align-items:center;justify-content:space-between;width:100%;height:100%}' +
      '#ctxPanel .context-window-segmented__anchor{position:relative;display:inline-flex;align-items:center;justify-content:center;width:22px;height:22px;padding:0;border:1px solid transparent;border-radius:9999px!important;background:transparent;cursor:pointer;box-shadow:none!important;outline:none;color:transparent;font-size:0;line-height:0}' +
      '#ctxPanel .context-window-segmented__anchor:before{content:"";width:5px;height:5px;border-radius:9999px!important;background:rgba(0,0,0,.1);transition:background-color .15s ease}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .context-window-segmented__anchor.context-window-segmented__anchor--upcoming:before{background:rgba(255,255,255,.2)!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-panel-head h3{color:#E8ECF2!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-big{color:#E8ECF2!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-legend-row{color:#E8ECF2!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-window{color:#E8ECF2!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-panel-close{color:#C9D1DC!important}' +
      'html:root[data-theme="dark"] body#yanbanApp #ctxPanel .ctx-panel-close:hover{background:rgba(255,255,255,.08)!important}' +
      '#ctxPanel .context-window-segmented__anchor.context-window-segmented__anchor--passed:before{background:rgba(255,255,255,.4)!important}' +
      '#ctxPanel .context-window-segmented__anchor.context-window-segmented__anchor--selected{cursor:grab;touch-action:none}' +
      '#ctxPanel .context-window-segmented__anchor.context-window-segmented__anchor--selected:before{display:none}' +
      '#ctxPanel .context-window-segmented__track[data-dragging="true"] .context-window-segmented__anchor--selected{cursor:grabbing}' +
      '#ctxPanel .context-window-segmented__anchor:focus-visible{outline:2px solid #00C29A;outline-offset:2px;border-radius:9999px!important}' +
      /* 滑杆 Tooltip（单实例挂 body） */
      '.ctx-seg-tooltip{position:fixed;box-sizing:border-box;width:max-content;max-width:min(240px,calc(100vw - 24px));margin:0;padding:8px 10px;border:0;border-radius:8px!important;background:rgba(0,0,0,.78);color:#fff;font-size:12px;font-weight:400;line-height:20px;text-align:left;white-space:normal;overflow-wrap:break-word;box-shadow:0 6px 20px rgba(0,0,0,.14);backdrop-filter:blur(4px);pointer-events:none;z-index:10200;visibility:hidden;opacity:0;transform:translateY(2px);transition:opacity .1s linear,transform .1s linear,visibility 0s linear .1s}' +
      '.ctx-seg-tooltip.is-visible{visibility:visible;opacity:1;transform:translateY(0);transition:opacity .15s cubic-bezier(.4,0,.2,1),transform .15s cubic-bezier(.4,0,.2,1),visibility 0s linear 0s}' +
      '.ctx-seg-tooltip::after{content:"";position:absolute;left:var(--arrow-x,50%);top:100%;width:0;height:0;border-radius:0!important;transform:translateX(-50%);border-left:5px solid transparent;border-right:5px solid transparent;border-top:6px solid rgba(0,0,0,.78)}' +
      '.ctx-seg-tooltip.is-bottom::after{bottom:100%;top:auto;border-top:0;border-bottom:6px solid rgba(0,0,0,.78)}' +
      'html[data-theme="dark"] .ctx-seg-tooltip{background:rgba(58,58,58,.96);box-shadow:0 8px 24px rgba(0,0,0,.35),inset 0 0 0 1px rgba(255,255,255,.08)}' +
      'html[data-theme="dark"] .ctx-seg-tooltip::after{border-top-color:rgba(58,58,58,.96)}' +
      'html[data-theme="dark"] .ctx-seg-tooltip.is-bottom::after{border-top-color:transparent;border-bottom-color:rgba(58,58,58,.96)}' +
      /* 顶部切换 Toast（单实例挂 body） */
      '.ctx-toast-host{position:fixed;top:24px;left:0;right:0;display:flex;justify-content:center;padding:0 16px;z-index:100010;pointer-events:none;box-sizing:border-box}' +
      '.ctx-toast-host[hidden]{display:none!important}' +
      '.ctx-toast{box-sizing:border-box;width:max-content;max-width:min(560px,100%);min-height:48px;padding:13px 20px;border:0;border-radius:12px!important;display:flex;align-items:center;background:#FFFFFF;color:#1F2329;font-size:14px;line-height:22px;font-weight:400;box-shadow:0 0 0 1px rgba(15,23,42,.05),0 10px 30px rgba(15,23,42,.10),0 2px 8px rgba(15,23,42,.05);pointer-events:none;opacity:1;transform:translateY(0)}' +
      '.ctx-toast-text{overflow-wrap:anywhere}' +
      '.ctx-toast-ico{flex:0 0 20px;width:20px;height:20px;margin-right:10px;border-radius:50%!important;display:inline-flex;align-items:center;justify-content:center;line-height:0}' +
      'html[data-theme="dark"] .ctx-toast{background-color:#2A2D33!important;color:#E8ECF2!important;box-shadow:0 0 0 1px rgba(255,255,255,.08),0 10px 30px rgba(0,0,0,.38)!important}' +
      '.ctx-toast.is-entering{animation:ctxToastIn .24s cubic-bezier(0,0,.2,1) both}' +
      '.ctx-toast.is-leaving{opacity:0;transform:translateY(-8px);transition:opacity .15s ease-in,transform .15s ease-in}' +
      '.ctx-toast.is-restoring{transition:none!important;opacity:1!important;transform:translateY(0)!important;animation:none!important}' +
      '@keyframes ctxToastIn{0%{opacity:0;transform:translateY(-16px)}to{opacity:1;transform:translateY(0)}}' +
      /* reduced motion */
      '@media (prefers-reduced-motion: reduce){' +
      '#ctxPanel .context-window-segmented__rail:before,#ctxPanel .context-window-segmented__thumb,#ctxPanel .context-window-segmented__anchor:before,#ctxPanel .ctx-stack i,.ctx-ring .ctx-arc{transition:none!important}' +
      '.ctx-seg-tooltip{transition:none!important;animation:none!important}' +
      '.ctx-toast{animation:none!important;transition:opacity .01s linear!important}' +
      '.ctx-toast.is-leaving{transition:opacity .01s linear!important}' +
      '}';
    document.head.appendChild(st);
  }

  function fmtK(v) {
    var n = Number(v || 0);
    if (n >= 1000) return (n / 1000).toFixed(1) + 'K';
    return String(Math.round(n));
  }
  function fmtPct(v) {
    var s = v.toFixed(1);
    return (s.slice(-2) === '.0' ? s.slice(0, -2) : s) + '%';
  }
  function fmtLen(v) {
    var n = Number(v);
    if (n >= 1e6 && n % 1e6 === 0) return (n / 1e6) + 'M';
    if (n >= 1e3 && n % 1e3 === 0) return (n / 1e3) + 'K';
    return String(v);
  }
  function clamp(v, min, max) { return Math.max(min, Math.min(max, v)); }

  function normalizeLengths(arr) {
    if (!Array.isArray(arr)) return [];
    var seen = {}, out = [];
    for (var i = 0; i < arr.length; i++) {
      var n = Number(arr[i]);
      if (!isFinite(n) || Math.floor(n) !== n || n < 4096) continue;
      if (seen[n]) continue;
      seen[n] = true;
      out.push(n);
    }
    out.sort(function (a, b) { return a - b; });
    return out;
  }
  function optionsFromLengths(arr) {
    var list = normalizeLengths(arr);
    if (list.length < 2) return null;
    if (list.length <= 3) return list;
    var mid = list[Math.floor((list.length - 1) / 2)];
    return [list[0], mid, list[list.length - 1]];
  }

  function findCatalogModel() {
    var st = window.state || {};
    var model = null;
    try {
      if (typeof window.currentCatalogModel === 'function') {
        model = window.currentCatalogModel(st.provider, st.model);
        if (!model && st.modelId) model = window.currentCatalogModel(st.provider, st.modelId);
      } else if (typeof currentCatalogModel === 'function') {
        model = currentCatalogModel(st.provider, st.model);
      }
    } catch (e) { model = null; }
    if (model) return model;

    var provs = [];
    try {
      if (typeof T3_PROVIDERS !== 'undefined' && Array.isArray(T3_PROVIDERS)) provs = T3_PROVIDERS;
      else if (Array.isArray(window.T3_PROVIDERS)) provs = window.T3_PROVIDERS;
    } catch (e) {}
    var fallback = null;
    for (var i = 0; i < provs.length; i++) {
      var p = provs[i];
      if (!p || !Array.isArray(p.models)) continue;
      for (var j = 0; j < p.models.length; j++) {
        var m = p.models[j];
        if (!m) continue;
        var hit = (st.modelId && (m.id === st.modelId || m.chatId === st.modelId)) ||
          (st.model && (m.name === st.model || m.id === st.model || m.chatId === st.model));
        if (!hit) continue;
        if (p.key === st.provider || p.id === st.provider) return m;
        if (!fallback) fallback = m;
      }
    }
    return fallback;
  }

  function computeModelOptions() {
    if (debugLengths !== null) return optionsFromLengths(debugLengths) || DEFAULT_FALLBACK.slice();
    var m = findCatalogModel();
    if (m) {
      var raw = Array.isArray(m.supportedContextWindows) ? m.supportedContextWindows
        : (Array.isArray(m.supported_context_windows) ? m.supported_context_windows : null);
      if (raw) {
        var opts = optionsFromLengths(raw);
        if (opts) return opts;
      }
    }
    return DEFAULT_FALLBACK.slice();
  }

  function modelSignature() {
    var st = window.state || {};
    return String(st.provider || '') + '|' + String(st.modelId || '') + '|' + String(st.model || '');
  }

  function getEffectiveTokens() {
    return options.indexOf(preferredTokens) >= 0 ? preferredTokens : options[0];
  }
  function getSelectedIndex() {
    var idx = options.indexOf(getEffectiveTokens());
    return idx >= 0 ? idx : 0;
  }
  function tierAt(idx) {
    return (options.length === 3 ? TIERS_3 : TIERS_2)[idx] || 'default';
  }

  function isBusy() {
    if (busyOverride !== null) return busyOverride;
    var title = null, rc = null;
    try { if (typeof currentChatTitle !== 'undefined') title = currentChatTitle; } catch (e) {}
    if (!title) title = window.currentChatTitle || null;
    try { if (typeof runningChats !== 'undefined') rc = runningChats; } catch (e) {}
    if (!rc && window.runningChats) rc = window.runningChats;
    if (rc && title && rc[title] && rc[title].phase === 'running') return true;
    if (title && activeRunTitles[title]) return true;
    return false;
  }

  function computeBreakdown() {
    var chatText = '';
    try { chatText = (document.getElementById('chat') || {}).innerText || ''; } catch (e) {}
    var draftLen = 0;
    document.querySelectorAll('.composer-wrap textarea').forEach(function (ta) {
      draftLen = Math.max(draftLen, (ta.value || '').length);
    });
    var convTokens = Math.max(4200, Math.round((chatText.length + draftLen) * 1.15) + 6200);
    var parts = { system: 3200, tools: 11800, conv: convTokens, mcp: 9200, skills: 1100 };
    var used = CATS.reduce(function (s, c) { return s + parts[c.key]; }, 0);
    return { parts: parts, used: used, win: getEffectiveTokens() };
  }

  /* ---------- 圆环入口 ---------- */
  function ensure() {
    var added = 0;
    document.querySelectorAll('.voice-group').forEach(function (g) {
      if (g.parentNode.querySelector('.ctx-ring-wrap')) return;
      added += 1;
      var w = document.createElement('span');
      w.className = 'ctx-ring-wrap';
      w.innerHTML = '<button type="button" class="ctx-ring" aria-label="上下文用量" title="上下文用量">' +
        '<svg viewBox="0 0 20 20"><circle class="ctx-track" cx="10" cy="10" r="7" fill="none" stroke-width="2.2"/>' +
        '<circle class="ctx-arc" cx="10" cy="10" r="7" fill="none" stroke-width="2.2" stroke-linecap="round" transform="rotate(-90 10 10)"/></svg></button>' +
        '<span class="ctx-tooltip"></span>';
      var arc = w.querySelector('.ctx-arc');
      arc.style.strokeDasharray = CIRC.toFixed(4) + ' ' + CIRC.toFixed(4);
      arc.style.strokeDashoffset = CIRC.toFixed(4);
      arc.setAttribute('stroke-dasharray', CIRC.toFixed(4));
      w.querySelector('.ctx-ring').addEventListener('click', function (e) {
        e.stopPropagation();
        togglePanel(w.querySelector('.ctx-ring'));
      });
      g.parentNode.insertBefore(w, g);
    });
    if (added) paint();
  }

  /* ---------- 滑杆骨架与原地更新 ---------- */
  function setTrackProgress(track, y) {
    var p = (Math.round(y * 10000) / 10000) + '%';
    var o = (Math.round(-y * 10000) / 10000) + '%';
    if (track.style.getPropertyValue('--wb-context-window-progress') !== p) track.style.setProperty('--wb-context-window-progress', p);
    if (track.style.getPropertyValue('--wb-context-window-thumb-offset') !== o) track.style.setProperty('--wb-context-window-thumb-offset', o);
  }
  function restoreTrackProgress() {
    if (!segRefs) return;
    var y = options.length > 1 ? (getSelectedIndex() / (options.length - 1)) * 100 : 0;
    setTrackProgress(segRefs.track, y);
  }

  function ensureSliderSkeleton() {
    var winBox = document.getElementById('ctxWindow');
    if (!winBox) return false;
    if (segRefs && segRefs.winBox === winBox && segRefs.track && segRefs.track.parentNode) return true;

    if (winBox.dataset.ctxSegBuilt !== '1' || !winBox.querySelector('.context-window-segmented__track')) {
      winBox.innerHTML = '';
      var root = document.createElement('div');
      root.className = 'context-window-segmented';
      var summary = document.createElement('div');
      summary.className = 'context-window-segmented__summary';
      summary.setAttribute('aria-live', 'polite');
      summary.setAttribute('aria-atomic', 'true');
      var track = document.createElement('div');
      track.className = 'context-window-segmented__track';
      track.setAttribute('role', 'radiogroup');
      track.setAttribute('aria-label', '上下文长度');
      var rail = document.createElement('span');
      rail.className = 'context-window-segmented__rail';
      rail.setAttribute('aria-hidden', 'true');
      var thumb = document.createElement('span');
      thumb.className = 'context-window-segmented__thumb';
      thumb.setAttribute('aria-hidden', 'true');
      var anchorsWrap = document.createElement('div');
      anchorsWrap.className = 'context-window-segmented__anchors';
      track.appendChild(rail);
      track.appendChild(thumb);
      track.appendChild(anchorsWrap);
      root.appendChild(summary);
      root.appendChild(track);
      winBox.appendChild(root);
      winBox.dataset.ctxSegBuilt = '1';
      segRefs = { winBox: winBox, root: root, summary: summary, track: track, rail: rail, thumb: thumb, anchorsWrap: anchorsWrap, buttons: [] };
      bindSliderEvents(track);
    } else {
      var exTrack = winBox.querySelector('.context-window-segmented__track');
      segRefs = {
        winBox: winBox,
        root: winBox.querySelector('.context-window-segmented'),
        summary: winBox.querySelector('.context-window-segmented__summary'),
        track: exTrack,
        rail: winBox.querySelector('.context-window-segmented__rail'),
        thumb: winBox.querySelector('.context-window-segmented__thumb'),
        anchorsWrap: winBox.querySelector('.context-window-segmented__anchors'),
        buttons: Array.prototype.slice.call(winBox.querySelectorAll('.context-window-segmented__anchor'))
      };
      bindSliderEvents(exTrack);
    }
    return true;
  }

  function updateSliderDom(animateSummary) {
    if (!ensureSliderSkeleton()) return;
    var track = segRefs.track, wrap = segRefs.anchorsWrap, btns = segRefs.buttons;
    while (btns.length < options.length) {
      var b = document.createElement('button');
      b.type = 'button';
      b.setAttribute('role', 'radio');
      wrap.appendChild(b);
      btns.push(b);
    }
    while (btns.length > options.length) {
      var last = btns.pop();
      if (last.parentNode) last.parentNode.removeChild(last);
    }

    var selIdx = getSelectedIndex();
    var eff = getEffectiveTokens();
    for (var i = 0; i < btns.length; i++) {
      var btn = btns[i], t = tierAt(i);
      var cls = 'context-window-segmented__anchor context-window-segmented__anchor--' +
        (i === selIdx ? 'selected' : (i < selIdx ? 'passed' : 'upcoming'));
      var checked = i === selIdx ? 'true' : 'false';
      var tab = i === selIdx ? '0' : '-1';
      var label = fmtLen(options[i]) + '，' + TIER_ZH[t] + '档';
      if (btn.className !== cls) btn.className = cls;
      if (btn.getAttribute('aria-checked') !== checked) btn.setAttribute('aria-checked', checked);
      if (btn.getAttribute('tabindex') !== tab) btn.setAttribute('tabindex', tab);
      if (btn.getAttribute('aria-label') !== label) btn.setAttribute('aria-label', label);
      if (btn.getAttribute('data-ctx-idx') !== String(i)) btn.setAttribute('data-ctx-idx', String(i));
    }

    var sumTxt = fmtLen(eff) + ' 上下文 · ' + TIER_ZH[tierAt(selIdx)];
    if (segRefs.summary.textContent !== sumTxt) {
      segRefs.summary.textContent = sumTxt;
      if (animateSummary && !reducedMotion() && typeof segRefs.summary.animate === 'function') {
        try { segRefs.summary.animate([{ opacity: 0.45 }, { opacity: 1 }], { duration: 150 }); } catch (e) {}
      }
    }
    restoreTrackProgress();
  }

  /* ---------- 滑杆 Tooltip ---------- */
  function ensureTooltip() {
    if (tipEl && tipEl.parentNode === document.body) return tipEl;
    tipEl = document.createElement('div');
    tipEl.className = 'ctx-seg-tooltip';
    tipEl.setAttribute('aria-hidden', 'true');
    tipEl.setAttribute('role', 'presentation');
    document.body.appendChild(tipEl);
    return tipEl;
  }

  function tooltipTextForIdx(idx) {
    var opt = options[idx];
    if (opt === undefined) return '';
    var t = tierAt(idx), val = fmtLen(opt);
    if (t === 'moderate') return '使用 ' + val + ' 上下文长度，适用于复杂任务，积分消耗将增加';
    if (t === 'extraLong') return '使用 ' + val + ' 上下文长度，适合长程任务，积分消耗较高';
    return '使用 ' + val + ' 上下文长度，适用于大部分任务，推荐使用';
  }

  function positionTooltip(anchor) {
    var tip = ensureTooltip();
    var r = anchor.getBoundingClientRect();
    var w = tip.offsetWidth, h = tip.offsetHeight;
    var vw = window.innerWidth || document.documentElement.clientWidth || 1280;
    var left = clamp(r.left + r.width / 2 - w / 2, 12, Math.max(12, vw - w - 12));
    var top = r.top - 14 - h;
    var isBottom = false;
    if (top < 8) {
      isBottom = true;
      top = r.bottom + 14;
    }
    var arrowX = clamp(r.left + r.width / 2 - left, 14, Math.max(14, w - 14));
    tip.classList.toggle('is-bottom', isBottom);
    tip.style.left = Math.round(left * 100) / 100 + 'px';
    tip.style.top = Math.round(top * 100) / 100 + 'px';
    tip.style.setProperty('--arrow-x', (Math.round(arrowX * 100) / 100) + 'px');
  }

  function showTip(anchor) {
    if (showTimer) { clearTimeout(showTimer); showTimer = null; }
    if (!anchor || !segRefs || !segRefs.track.contains(anchor)) return;
    var idx = Number(anchor.getAttribute('data-ctx-idx')) || 0;
    var tip = ensureTooltip();
    var txt = tooltipTextForIdx(idx);
    if (tip.textContent !== txt) tip.textContent = txt;
    positionTooltip(anchor);
    currentTipAnchor = anchor;
    if (!tip.classList.contains('is-visible')) tip.classList.add('is-visible');
  }

  function hideTip() {
    if (showTimer) { clearTimeout(showTimer); showTimer = null; }
    currentTipAnchor = null;
    if (tipEl) tipEl.classList.remove('is-visible');
  }

  /* ---------- Toast ---------- */
  var SUCCESS_SVG = '<svg viewBox="0 0 20 20" width="20" height="20" aria-hidden="true"><circle cx="10" cy="10" r="10" fill="#22C55E"/><path d="M5.8 10.2l2.7 2.7 5.7-5.8" fill="none" stroke="#FFF" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>';
  var ERROR_SVG = '<svg viewBox="0 0 20 20" width="20" height="20" aria-hidden="true"><circle cx="10" cy="10" r="10" fill="#EF4444"/><path d="M10 5.4v5.2" fill="none" stroke="#FFF" stroke-width="2" stroke-linecap="round"/><circle cx="10" cy="14.1" r="1.2" fill="#FFF"/></svg>';

  function ensureToast() {
    if (toastHost && toastHost.parentNode === document.body) return;
    toastHost = document.createElement('div');
    toastHost.className = 'ctx-toast-host';
    toastHost.hidden = true;
    toastEl = document.createElement('div');
    toastEl.className = 'ctx-toast';
    toastEl.setAttribute('role', 'status');
    toastEl.setAttribute('aria-live', 'polite');
    toastEl.setAttribute('aria-atomic', 'true');
    toastIco = document.createElement('span');
    toastIco.className = 'ctx-toast-ico';
    toastIco.setAttribute('aria-hidden', 'true');
    toastText = document.createElement('span');
    toastText.className = 'ctx-toast-text';
    toastEl.appendChild(toastIco);
    toastEl.appendChild(toastText);
    toastHost.appendChild(toastEl);
    document.body.appendChild(toastHost);
  }

  function startToastLeave() {
    toastCloseTimer = null;
    if (!toastHost || toastHost.hidden) return;
    toastEl.classList.remove('is-entering');
    toastEl.classList.add('is-leaving');
    if (toastHideTimer) clearTimeout(toastHideTimer);
    toastHideTimer = setTimeout(function () {
      toastHideTimer = null;
      if (toastEl && toastEl.classList.contains('is-leaving')) {
        toastHost.hidden = true;
        toastEl.classList.remove('is-leaving');
      }
    }, 160);
  }

  function showToast(kind, msg, durationMs) {
    ensureToast();
    var svg = kind === 'error' ? ERROR_SVG : SUCCESS_SVG;
    if (toastKind !== kind) {
      toastIco.innerHTML = svg;
      toastKind = kind;
    }
    if (toastText.textContent !== msg) toastText.textContent = msg;

    var wasHidden = toastHost.hidden;
    var wasLeaving = toastEl.classList.contains('is-leaving');
    if (toastCloseTimer) { clearTimeout(toastCloseTimer); toastCloseTimer = null; }
    if (toastHideTimer) { clearTimeout(toastHideTimer); toastHideTimer = null; }
    if (toastAnimTimer) { clearTimeout(toastAnimTimer); toastAnimTimer = null; }

    if (wasHidden) {
      toastEl.classList.remove('is-leaving', 'is-restoring', 'is-entering');
      toastHost.hidden = false;
      void toastEl.offsetWidth;
      toastEl.classList.add('is-entering');
      toastAnimTimer = setTimeout(function () {
        toastAnimTimer = null;
        if (toastEl) toastEl.classList.remove('is-entering');
      }, 260);
    } else if (wasLeaving) {
      toastEl.classList.remove('is-leaving');
      toastEl.classList.add('is-restoring');
      void toastEl.offsetWidth;
      toastEl.classList.remove('is-restoring');
    } else {
      toastEl.classList.remove('is-restoring');
      if (!reducedMotion() && typeof toastText.animate === 'function') {
        try { toastText.animate([{ opacity: 0.65 }, { opacity: 1 }], { duration: 120, easing: 'linear' }); } catch (e) {}
      }
    }

    toastCloseTimer = setTimeout(startToastLeave, durationMs || 2000);
  }

  /* ---------- 切档提交与模型同步 ---------- */
  function isRealBackendCtx() {
    try { return new URLSearchParams(location.search).get('runtime') === 'wails' && !window.__YANBAN_PREVIEW_DEMO__; } catch (e) { return false; }
  }
  function currentConvIdForCtx() {
    try { return window.__yanbanConvId ? String(window.__yanbanConvId) : ''; } catch (e) { return ''; }
  }
  function currentModelIdForCtx() {
    try {
      if (typeof window.__yanbanChatModelId === 'function') return String(window.__yanbanChatModelId() || '');
      if (typeof selectedChatModelId === 'function') return String(selectedChatModelId() || '');
    } catch (e) {}
    return '';
  }
  var ctxSyncSeq = 0, ctxBackendSynced = false;
  function postContextWindow(tokens) {
    return fetch('/migration/chat', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, cache: 'no-store',
      body: JSON.stringify({
        action: 'set_context_window', id: currentConvIdForCtx(),
        model: currentModelIdForCtx(), context_window: Number(tokens) || 0,
      }),
    }).then(function (r) {
      return r.text().then(function (t) {
        var d = null; try { d = t ? JSON.parse(t) : null; } catch (e) {}
        if (!r.ok || (d && d.ok === false)) throw new Error((d && (d.error || d.error_code)) || ('HTTP ' + r.status));
        return d || {};
      });
    });
  }
  function getContextWindowFromBackend() {
    return fetch('/migration/chat', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, cache: 'no-store',
      body: JSON.stringify({ action: 'get_context_window', id: currentConvIdForCtx(), model: currentModelIdForCtx() }),
    }).then(function (r) {
      return r.text().then(function (t) {
        var d = null; try { d = t ? JSON.parse(t) : null; } catch (e) {}
        if (!r.ok || (d && d.ok === false)) throw new Error((d && (d.error || d.error_code)) || ('HTTP ' + r.status));
        return d || {};
      });
    });
  }
  function adoptContextFromBackend() {
    if (!isRealBackendCtx()) return;
    var seq = ++ctxSyncSeq;
    getContextWindowFromBackend().then(function (res) {
      if (seq !== ctxSyncSeq) return;
      ctxBackendSynced = true;
      var stored = Number(res && res.context_window) || 0;
      if (stored >= 4096 && options.indexOf(stored) >= 0) {
        if (preferredTokens !== stored) {
          preferredTokens = stored;
          try { localStorage.setItem(STORAGE_KEY, String(stored)); } catch (e) {}
          updateSliderDom(false);
          paint();
        }
      } else {
        // 后端未设置或存的是当前模型不支持的档位：用当前生效档位回写，避免下一轮请求被拒。
        postContextWindow(getEffectiveTokens()).catch(function () {});
      }
    }).catch(function () { /* 后端不可达时保留本地缓存 */ });
  }
  function commitTokens(nextTokens, source) {
    var next = Number(nextTokens);
    var curEff = getEffectiveTokens();
    if (next === curEff || options.indexOf(next) < 0) {
      restoreTrackProgress();
      return false;
    }
    var prev = curEff;
    preferredTokens = next;
    try { localStorage.setItem(STORAGE_KEY, String(next)); } catch (e) {}
    updateSliderDom(true);
    paint();
    var busy = isBusy();
    if (!isRealBackendCtx()) {
      var msg = '上下文长度已切换至 ' + fmtLen(getEffectiveTokens()) + (busy ? '，将在下一轮对话生效' : '');
      showToast('success', msg, busy ? 2400 : 2000);
      return true;
    }
    ctxBackendSynced = true;
    var seq = ++ctxSyncSeq;
    postContextWindow(next).then(function (res) {
      if (seq !== ctxSyncSeq) return;
      var pending = !!(res && (res.pending || res.next_round)) || busy;
      var text = '上下文长度已切换至 ' + fmtLen(getEffectiveTokens()) + (pending ? '，将在下一轮对话生效' : '');
      showToast('success', text, pending ? 2400 : 2000);
    }).catch(function () {
      if (seq !== ctxSyncSeq) return;
      preferredTokens = prev;
      try { localStorage.setItem(STORAGE_KEY, String(prev)); } catch (e) {}
      updateSliderDom(false);
      paint();
      showToast('error', '上下文长度切换失败，请重试', 2000);
    });
    return true;
  }

  function resetDragState() {
    if (activeDrag) {
      var d = activeDrag;
      activeDrag = null;
      try { if (segRefs && segRefs.track.hasPointerCapture(d.pointerId)) segRefs.track.releasePointerCapture(d.pointerId); } catch (e) {}
    }
    if (segRefs && segRefs.track) segRefs.track.removeAttribute('data-dragging');
    restoreTrackProgress();
  }

  function silentSyncForModel() {
    options = computeModelOptions();
    resetDragState();
    hideTip();
    hoverSuppressed = false;
    updateSliderDom(false);
  }

  function checkModelSig() {
    var sig = modelSignature();
    if (sig === lastModelSig) return false;
    lastModelSig = sig;
    silentSyncForModel();
    if (isRealBackendCtx() && ctxBackendSynced) {
      var seq = ++ctxSyncSeq;
      postContextWindow(getEffectiveTokens()).catch(function () { if (seq === ctxSyncSeq) { /* 保留本地缓存，下轮切换会重试 */ } });
    }
    return true;
  }

  function setBigText(target, instant) {
    var big = document.getElementById('ctxBig');
    if (!big) return;
    var targetStr = target.toFixed(1) + '%';
    if (bigRaf) { cancelAnimationFrame(bigRaf); bigRaf = 0; }
    if (bigTimer) { clearTimeout(bigTimer); bigTimer = null; }
    var prevTarget = bigTarget;
    bigTarget = target;
    if (instant || reducedMotion() || prevTarget === null || big.dataset.inited !== '1') {
      big.textContent = targetStr;
      big.dataset.inited = '1';
      return;
    }
    if (big.textContent === targetStr) return;
    var from = parseFloat(big.textContent);
    if (!isFinite(from)) from = prevTarget || 0;
    var startTs = null;
    function step(ts) {
      if (startTs === null) startTs = ts;
      var t = clamp((ts - startTs) / 240, 0, 1);
      var eased = 1 - Math.pow(1 - t, 3);
      big.textContent = (from + (target - from) * eased).toFixed(1) + '%';
      if (t < 1) bigRaf = requestAnimationFrame(step);
      else { bigRaf = 0; big.textContent = targetStr; }
    }
    bigRaf = requestAnimationFrame(step);
    // 兜底：确保 260ms 后精确落在终值（含 5.0% 尾零）
    bigTimer = setTimeout(function () {
      bigTimer = null;
      if (bigRaf) { cancelAnimationFrame(bigRaf); bigRaf = 0; }
      if (bigTarget === target) big.textContent = targetStr;
    }, 260);
  }

  function paint() {
    checkModelSig();
    var info = computeBreakdown();
    var win = getEffectiveTokens();
    var ratio = info.used / win;
    var clamped = clamp(ratio, 0, 1);
    var pct = (clamped * 100).toFixed(1) + '%';
    var offsetStr = (CIRC * (1 - clamped)).toFixed(3);

    document.querySelectorAll('.ctx-ring-wrap').forEach(function (wrap) {
      var arc = wrap.querySelector('.ctx-arc');
      if (arc) {
        var fullDash = CIRC.toFixed(4) + ' ' + CIRC.toFixed(4);
        if (arc.style.strokeDasharray !== fullDash) arc.style.strokeDasharray = fullDash;
        if (arc.getAttribute('stroke-dasharray') !== CIRC.toFixed(4)) arc.setAttribute('stroke-dasharray', CIRC.toFixed(4));
        if (arc.dataset.ratio !== String(clamped)) {
          arc.dataset.ratio = String(clamped);
          arc.style.strokeDashoffset = offsetStr;
        }
      }
      var tip = wrap.querySelector('.ctx-tooltip');
      if (tip) {
        var nextTxt = pct + ' · ' + fmtK(info.used) + ' / ' + fmtK(win) + ' 上下文已使用';
        if (tip.textContent !== nextTxt) tip.textContent = nextTxt;
      }
    });

    var panel = document.getElementById('ctxPanel');
    if (panel && panel.classList.contains('open')) renderPanel(info, false);
  }

  function renderPanel(info, instantBig) {
    info = info || computeBreakdown();
    var win = getEffectiveTokens();
    var big = document.getElementById('ctxBig'), sub = document.getElementById('ctxSub'),
        stack = document.getElementById('ctxStack'), legend = document.getElementById('ctxLegend');
    if (!big || !stack || !legend) return;

    updateSliderDom(false);
    setBigText((info.used / win) * 100, !!instantBig);

    var subTxt = '已使用 ' + fmtK(info.used) + '/ ' + fmtLen(win);
    if (sub && sub.textContent !== subTxt) sub.textContent = subTxt;

    if (!stackBars.length || stackBars[0].parentNode !== stack || stack.children.length !== CATS.length) {
      stack.innerHTML = '';
      stackBars = [];
      CATS.forEach(function (c) {
        var i = document.createElement('i');
        i.style.background = c.color;
        stack.appendChild(i);
        stackBars.push(i);
      });
    }
    CATS.forEach(function (c, idx) {
      var w = Math.max(0.4, (info.parts[c.key] / win) * 100).toFixed(2) + '%';
      if (stackBars[idx].style.width !== w) stackBars[idx].style.width = w;
    });

    if (!legendPcts.length || legendPcts[0].closest('.ctx-legend-row').parentNode !== legend || legend.children.length !== CATS.length) {
      legend.innerHTML = '';
      legendPcts = [];
      CATS.forEach(function (c) {
        var row = document.createElement('div');
        row.className = 'ctx-legend-row';
        row.innerHTML = '<span class="ctx-dot" style="background:' + c.color + '"></span><span></span><span class="ctx-pct"></span>';
        row.children[1].textContent = c.name;
        legend.appendChild(row);
        legendPcts.push(row.children[2]);
      });
    }
    CATS.forEach(function (c, idx) {
      var t = fmtPct((info.parts[c.key] / win) * 100);
      if (legendPcts[idx].textContent !== t) legendPcts[idx].textContent = t;
    });
  }

  /* ---------- 滑杆事件状态机 ---------- */
  function anchorFromEvent(track, e) {
    var t = e.target;
    if (!t || !t.closest) return null;
    var a = t.closest('.context-window-segmented__anchor');
    return (a && track.contains(a)) ? a : null;
  }

  function bindSliderEvents(track) {
    if (track.dataset.ctxBound === '1') return;
    track.dataset.ctxBound = '1';

    track.addEventListener('pointerover', function (e) {
      var a = anchorFromEvent(track, e);
      if (!a) return;
      if (e.pointerType === 'touch' || activeDrag) return;
      if (Date.now() - lastTouchAt < 1000) return; // 触屏抬手后浏览器合成的 mouse pointerover 不弹提示
      if (hoverSuppressed) {
        if (releasePoint && (Math.abs(e.clientX - releasePoint.x) > 3 || Math.abs(e.clientY - releasePoint.y) > 3)) {
          hoverSuppressed = false;
          releasePoint = null;
        } else return;
      }
      if (showTimer) { clearTimeout(showTimer); showTimer = null; }
      if (tipEl && tipEl.classList.contains('is-visible')) {
        showTip(a); // 已可见：立即原地更新，不移除 is-visible、不重播
        return;
      }
      currentTipAnchor = a;
      showTimer = setTimeout(function () {
        showTimer = null;
        if (currentTipAnchor && !hoverSuppressed && !activeDrag && segRefs.track.contains(currentTipAnchor)) {
          showTip(currentTipAnchor);
        }
      }, 120);
    });

    track.addEventListener('pointerout', function (e) {
      var leavingTrack = !e.relatedTarget || !track.contains(e.relatedTarget);
      if (leavingTrack) {
        if (showTimer) { clearTimeout(showTimer); showTimer = null; }
        currentTipAnchor = null;
        if (!activeDrag) { hoverSuppressed = false; releasePoint = null; }
        hideTip();
        return;
      }
      if (anchorFromEvent(track, e) && showTimer) {
        clearTimeout(showTimer);
        showTimer = null;
        currentTipAnchor = null;
      }
    });

    track.addEventListener('pointerdown', function (e) {
      if (e.pointerType === 'touch') lastTouchAt = Date.now();
      if (e.pointerType === 'mouse' && e.button !== 0) return;
      lastInputWasKeyboard = false;
      hideTip();
      hoverSuppressed = true;
      if (activeDrag) return;

      var a = anchorFromEvent(track, e);
      var selIdx = getSelectedIndex();
      if (a && (Number(a.getAttribute('data-ctx-idx')) || 0) === selIdx && segRefs) {
        var btns = segRefs.buttons;
        var centers = btns.map(function (b) { var r = b.getBoundingClientRect(); return r.left + r.width / 2; });
        activeDrag = {
          pointerId: e.pointerId,
          pointerType: e.pointerType || 'mouse',
          startX: e.clientX,
          startY: e.clientY,
          startIndex: selIdx,
          originTokens: getEffectiveTokens(),
          centers: centers,
          moved: false,
          dx: 0
        };
        if (e.pointerType !== 'touch') e.preventDefault();
        try { track.setPointerCapture(e.pointerId); } catch (err) {}
      }
    });

    track.addEventListener('pointermove', function (e) {
      if (e.pointerType === 'mouse' && Date.now() - lastTouchAt > 120) lastTouchAt = 0;
      if (hoverSuppressed && releasePoint && (Math.abs(e.clientX - releasePoint.x) > 3 || Math.abs(e.clientY - releasePoint.y) > 3)) {
        hoverSuppressed = false;
        releasePoint = null;
      }
      if (!activeDrag || e.pointerId !== activeDrag.pointerId) return;
      var d = activeDrag;
      if (!d.moved) {
        if (Math.abs(e.clientX - d.startX) > 4 || Math.abs(e.clientY - d.startY) > 4) {
          d.moved = true;
          track.setAttribute('data-dragging', 'true');
        } else return;
      }
      var cs = d.centers;
      var minDx = cs[0] - cs[d.startIndex];
      var maxDx = cs[cs.length - 1] - cs[d.startIndex];
      d.dx = clamp(e.clientX - d.startX, minDx, maxDx);
      var span = cs[cs.length - 1] - cs[0];
      var prog = span > 0 ? ((cs[d.startIndex] + d.dx - cs[0]) / span) * 100 : 0;
      setTrackProgress(track, prog);
    });

    track.addEventListener('pointerup', function (e) {
      releasePoint = { x: e.clientX, y: e.clientY };
      if (!activeDrag) {
        return; // 保持 hoverSuppressed，直到指针真实移动/离开滑轨，屏蔽 click 后合成 pointerover
      }
      if (e.pointerId !== activeDrag.pointerId) return;
      var d = activeDrag;
      activeDrag = null; // 先置 null，避免 lostpointercapture 回滚误触发
      try { track.releasePointerCapture(e.pointerId); } catch (err) {}
      track.removeAttribute('data-dragging');

      suppressNextClick = true;
      setTimeout(function () { suppressNextClick = false; }, 0);

      if (d.moved) {
        var curX = d.centers[d.startIndex] + d.dx;
        var bestIdx = 0, bestDist = Infinity;
        for (var i = 0; i < d.centers.length; i++) {
          var dist = Math.abs(d.centers[i] - curX);
          if (dist < bestDist) { bestDist = dist; bestIdx = i; }
        }
        commitTokens(options[bestIdx], 'drag');
      }
      restoreTrackProgress();
    });

    function onDragAbort(e) {
      if (!activeDrag) return;
      if (e && e.pointerId !== undefined && activeDrag.pointerId !== e.pointerId) return;
      resetDragState(); // 不改档位、不弹 toast，不设置 suppressNextClick
    }
    track.addEventListener('pointercancel', onDragAbort);
    track.addEventListener('lostpointercapture', onDragAbort);

    track.addEventListener('click', function (e) {
      var a = anchorFromEvent(track, e);
      if (!a) return;
      if (suppressNextClick && e.detail !== 0) {
        e.preventDefault();
        return;
      }
      var idx = Number(a.getAttribute('data-ctx-idx')) || 0;
      commitTokens(options[idx], 'click');
    });

    track.addEventListener('keydown', function (e) {
      suppressNextClick = false;
      lastInputWasKeyboard = true;
      var a = anchorFromEvent(track, e);
      if (!a) return;
      var idx = Number(a.getAttribute('data-ctx-idx')) || 0;
      var key = e.key;
      var targetIdx = -1;
      if (key === 'ArrowLeft' || key === 'ArrowUp') targetIdx = Math.max(0, idx - 1);
      else if (key === 'ArrowRight' || key === 'ArrowDown') targetIdx = Math.min(options.length - 1, idx + 1);
      else if (key === 'Home') targetIdx = 0;
      else if (key === 'End') targetIdx = options.length - 1;
      else if (key === ' ' || key === 'Spacebar' || key === 'Enter') {
        e.preventDefault();
        if (idx !== getSelectedIndex()) commitTokens(options[idx], 'keyboard');
        return;
      }
      if (targetIdx < 0) return;
      e.preventDefault();
      if (targetIdx === idx) return; // 非循环边界：留在原地，不弹 toast
      var targetBtn = segRefs.buttons[targetIdx];
      if (targetBtn) targetBtn.focus();
      commitTokens(options[targetIdx], 'keyboard');
    });

    track.addEventListener('focusin', function (e) {
      var a = anchorFromEvent(track, e);
      if (!a) return;
      if (Date.now() - lastTouchAt < 1000) return; // 触屏点按引发的焦点不弹 tooltip
      var fv = false;
      try { fv = a.matches(':focus-visible'); } catch (err) {}
      if (lastInputWasKeyboard || fv) showTip(a);
    });

    track.addEventListener('focusout', function (e) {
      if (!e.relatedTarget || !track.contains(e.relatedTarget)) hideTip();
    });
  }

  /* ---------- 面板开关 ---------- */
  function positionPanel(anchorBtn) {
    var panel = document.getElementById('ctxPanel');
    if (!panel || !anchorBtn) return;
    var r = anchorBtn.getBoundingClientRect();
    var pw = panel.offsetWidth || 274;
    var left = Math.max(12, Math.min(window.innerWidth - pw - 12, r.left - 10));
    panel.style.left = left + 'px';
    panel.style.bottom = (window.innerHeight - r.top + 10) + 'px';
    panel.style.top = 'auto';
  }

  function closePanel(restoreFocus) {
    var panel = document.getElementById('ctxPanel');
    var prevAnchor = openAnchor;
    if (panel) panel.classList.remove('open');
    document.querySelectorAll('.ctx-ring-wrap.panel-open').forEach(function (w) { w.classList.remove('panel-open'); });
    openAnchor = null;
    hoverSuppressed = false;
    resetDragState();
    hideTip();
    if (restoreFocus) {
      var target = (prevAnchor && prevAnchor.isConnected) ? prevAnchor : document.querySelector('.ctx-ring');
      if (target && target.focus) {
        try { target.focus({ preventScroll: true }); } catch (e) { target.focus(); }
      }
    }
  }

  function togglePanel(btn) {
    var panel = document.getElementById('ctxPanel');
    if (!panel || !btn) return;
    var opening = !panel.classList.contains('open') || openAnchor !== btn;
    if (!opening) { closePanel(false); return; }
    openAnchor = btn;
    document.querySelectorAll('.ctx-ring-wrap').forEach(function (w) { w.classList.toggle('panel-open', w.contains(btn)); });
    hoverSuppressed = false;
    updateSliderDom(false);
    renderPanel(computeBreakdown(), true);
    positionPanel(btn);
    panel.classList.add('open');
  }

  function wrapSelectModel() {
    var fn = window.selectModel;
    if (typeof fn !== 'function' || fn.__ctxRingWrapped) return;
    var wrapped = function () {
      var ret = fn.apply(this, arguments);
      requestAnimationFrame(function () { paint(); });
      return ret;
    };
    wrapped.__ctxRingWrapped = true;
    try { window.selectModel = wrapped; } catch (e) {}
  }

  function findVisibleRingBtn() {
    var btns = document.querySelectorAll('.ctx-ring');
    for (var i = 0; i < btns.length; i++) {
      var r = btns[i].getBoundingClientRect();
      if (r.width > 0 && r.height > 0) return btns[i];
    }
    return btns[0] || null;
  }

  function initDebugApi() {
    window.__ctxRingDebug = {
      getState: function () {
        return {
          open: !!(document.getElementById('ctxPanel') && document.getElementById('ctxPanel').classList.contains('open')),
          tokens: getEffectiveTokens(),
          preferredTokens: preferredTokens,
          options: options.slice(),
          selectedIndex: getSelectedIndex(),
          busyOverride: busyOverride,
          isBusy: isBusy(),
          dragging: !!activeDrag,
          modelSignature: modelSignature()
        };
      },
      open: function () {
        var btn = findVisibleRingBtn();
        if (!btn) return false;
        var panel = document.getElementById('ctxPanel');
        if (panel && panel.classList.contains('open') && openAnchor === btn) return true;
        togglePanel(btn);
        return true;
      },
      close: function (restoreFocus) {
        closePanel(restoreFocus !== false);
      },
      setBusyOverride: function (v) {
        busyOverride = (v === true || v === false) ? v : null;
        return busyOverride;
      },
      setLengthsForTest: function (arr) {
        if (Array.isArray(arr)) debugLengths = normalizeLengths(arr);
        options = computeModelOptions();
        resetDragState();
        hideTip();
        updateSliderDom(false);
        paint();
        return options.slice();
      },
      clearLengthsForTest: function () {
        debugLengths = null;
        options = computeModelOptions();
        resetDragState();
        hideTip();
        updateSliderDom(false);
        paint();
      },
      refresh: function () {
        paint();
        return this.getState();
      },
      showErrorToast: function () {
        showToast('error', '上下文长度切换失败，请重试', 2000);
      }
    };
  }

  function init() {
    injectStyle();
    ensureTooltip();
    ensureToast();
    ensure();
    options = computeModelOptions();
    lastModelSig = modelSignature();
    updateSliderDom(false);
    paint();
    wrapSelectModel();
    initDebugApi();
    if (isRealBackendCtx()) adoptContextFromBackend();

    document.addEventListener('click', function (e) {
      var close = document.getElementById('ctxPanelClose');
      if (close && (e.target === close || close.contains(e.target))) { closePanel(true); return; }
      var panel = document.getElementById('ctxPanel');
      if (panel && panel.classList.contains('open') && e.target && e.target.closest &&
          !e.target.closest('#ctxPanel') && !e.target.closest('.ctx-ring')) {
        closePanel(false);
      }
      setTimeout(function () { if (checkModelSig()) paint(); }, 0);
    });

    document.addEventListener('keydown', function (e) {
      lastInputWasKeyboard = true;
      suppressNextClick = false;
      if (e.key === 'Escape') {
        var panel = document.getElementById('ctxPanel');
        hideTip();
        hoverSuppressed = false;
        if (activeDrag) resetDragState();
        if (panel && panel.classList.contains('open')) closePanel(true);
      }
    });
    document.addEventListener('pointerdown', function () {
      lastInputWasKeyboard = false;
    }, true);

    var panelEl = document.getElementById('ctxPanel');
    if (panelEl) {
      panelEl.addEventListener('focusout', function (e) {
        setTimeout(function () {
          if (!panelEl.classList.contains('open')) return;
          var ae = document.activeElement;
          if (!ae || (!panelEl.contains(ae) && !(ae.classList && ae.classList.contains('ctx-ring')))) {
            closePanel(false);
          }
        }, 0);
      });
    }

    window.addEventListener('scroll', function () { hideTip(); }, { capture: true, passive: true });
    document.addEventListener('input', function (e) {
      if (e.target && e.target.matches && e.target.matches('.composer-wrap textarea')) paint();
    });
    window.addEventListener('resize', function () { closePanel(false); });
    window.addEventListener('yanban:task-start', function (e) {
      var t = (e.detail && e.detail.title) || window.currentChatTitle;
      if (t) activeRunTitles[t] = true;
      paint();
    });
    window.addEventListener('yanban:task-done', function (e) {
      var t = e.detail && e.detail.title;
      if (t) delete activeRunTitles[t];
      else activeRunTitles = {};
      paint();
    });
    window.addEventListener('yanban:chat-opened', function () { paint(); adoptContextFromBackend(); });
    setInterval(function () { if (document.querySelector('.ctx-ring-wrap')) paint(); }, 12000);
    var obs = new MutationObserver(function () { ensure(); });
    obs.observe(document.body, { childList: true, subtree: true });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
