/* 上下文圆环（Go/Wails）：注入输入框工具栏，点击打开上下文用量面板。
 * 数值来自 wails-task-bridge 的 context_detail：对话消息 + 注入记忆
 * 的 token 粗估（界面标注估算）；模型窗口只在后端真报告时显示，
 * 未知就如实说未知，不画假百分比。旧版是静态弧 + 静态 0% 面板。 */
(function () {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  var CIRC = 2 * Math.PI * 6.5;
  var lastDetail = null;
  var refreshing = false;

  function fmtTokens(v) {
    var n = Number(v || 0);
    if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
    if (n >= 1000) return (n / 1000).toFixed(1) + 'K';
    return String(Math.round(n));
  }

  function ensure() {
    document.querySelectorAll('.voice-group').forEach(function (g) {
      if (g.parentNode.querySelector('.ctx-ring-wrap')) return;
      var w = document.createElement('span');
      w.className = 'ctx-ring-wrap';
      w.innerHTML = '<button class="ctx-ring" aria-label="上下文用量" title="上下文用量（估算）">' +
        '<svg viewBox="0 0 16 16" width="18" height="18">' +
        '<circle cx="8" cy="8" r="6.5" fill="none" stroke="var(--border)" stroke-width="2"/>' +
        '<circle class="ctx-arc" cx="8" cy="8" r="6.5" fill="none" stroke="var(--accent,#0e6b5c)" stroke-width="2" ' +
        'stroke-linecap="round" stroke-dasharray="0 ' + CIRC.toFixed(2) + '" transform="rotate(-90 8 8)"/></svg></button>' +
        '<span class="ctx-tooltip">暂无上下文用量</span>';
      w.querySelector('.ctx-ring').onclick = function (e) {
        e.stopPropagation();
        togglePanel();
      };
      g.parentNode.insertBefore(w, g);
    });
  }

  function paint(detail) {
    lastDetail = detail;
    document.querySelectorAll('.ctx-ring-wrap').forEach(function (wrap) {
      var arc = wrap.querySelector('.ctx-arc');
      var tip = wrap.querySelector('.ctx-tooltip');
      if (!detail || !detail.total_tokens) {
        arc.setAttribute('stroke-dasharray', '0 ' + CIRC.toFixed(2));
        if (tip) tip.textContent = '暂无上下文用量';
        return;
      }
      if (detail.window_tokens) {
        var ratio = Math.max(0, Math.min(1, detail.total_tokens / detail.window_tokens));
        arc.setAttribute('stroke-dasharray', (ratio * CIRC).toFixed(2) + ' ' + CIRC.toFixed(2));
        if (tip) tip.textContent = (ratio * 100).toFixed(1) + '% · 约 ' + fmtTokens(detail.total_tokens) +
          ' / ' + fmtTokens(detail.window_tokens) + ' 上下文已使用（估算）';
      } else {
        arc.setAttribute('stroke-dasharray', (0.25 * CIRC).toFixed(2) + ' ' + CIRC.toFixed(2));
        if (tip) tip.textContent = '约 ' + fmtTokens(detail.total_tokens) + ' tokens（估算）· 模型未报告上下文窗口';
      }
    });
    var panel = document.getElementById('ctxPanel');
    if (panel && panel.classList.contains('open')) renderPanel(detail);
  }

  function renderPanel(detail) {
    var big = document.getElementById('ctxBig');
    var sub = document.getElementById('ctxSub');
    var stack = document.getElementById('ctxStack');
    var legend = document.getElementById('ctxLegend');
    var win = document.getElementById('ctxWindow');
    if (!big || !sub || !stack || !legend || !win) return;
    if (!detail || !detail.total_tokens) {
      big.textContent = '—';
      sub.textContent = '当前对话还没有消息，暂无上下文用量';
      stack.innerHTML = '';
      legend.innerHTML = '';
      win.textContent = '';
      return;
    }
    var rows = [
      ['对话消息', detail.conversation_tokens || 0, '#f2a33a'],
      ['注入的共享记忆', detail.system_tokens || 0, '#7c6cf2'],
    ];
    var total = Math.max(1, detail.total_tokens);
    if (detail.window_tokens) {
      big.textContent = Math.min(100, detail.total_tokens / detail.window_tokens * 100).toFixed(1) + '%';
      sub.textContent = '已使用约 ' + fmtTokens(detail.total_tokens) + ' / ' + fmtTokens(detail.window_tokens) + '（估算）';
    } else {
      big.textContent = '约 ' + fmtTokens(detail.total_tokens);
      sub.textContent = 'tokens（估算）· 当前模型未报告上下文窗口，不显示百分比';
    }
    stack.innerHTML = rows.map(function (r) {
      return '<i style="width:' + (r[1] / total * 100).toFixed(2) + '%;background:' + r[2] + '"></i>';
    }).join('');
    legend.innerHTML = rows.map(function (r) {
      return '<div class="ctx-legend-row"><span class="ctx-dot" style="background:' + r[2] + '"></span>' +
        '<span>' + r[0] + '</span><b>约 ' + fmtTokens(r[1]) + '</b></div>';
    }).join('') +
      '<div class="ctx-legend-row"><span class="ctx-dot" style="background:#c9ced6"></span>' +
      '<span>系统提示词 / 工具 / 技能</span><b>后端未报告</b></div>';
    win.innerHTML = (detail.window_tokens ? fmtTokens(detail.window_tokens) + ' 上下文窗口（后端报告）' : '上下文窗口未知') +
      ' · 估算口径：中文约 1 字 1 token' +
      '<div style="margin-top:10px"><button type="button" id="ctxRecallBtn" class="wb-btn-outline btn btn-secondary">查看本轮注入的记忆</button></div>';
    var btn = document.getElementById('ctxRecallBtn');
    if (btn) btn.onclick = function () {
      if (window.__t21 && window.__t21.showRecall) {
        window.__t21.showRecall(window.__yanbanConvId || '', '').catch(function (e) {
          if (typeof window.toast === 'function') window.toast(String(e && e.message || e));
        });
      } else if (typeof window.toast === 'function') {
        window.toast('记忆召回模块未加载');
      }
    };
  }

  function refresh() {
    if (refreshing || !window.__yanbanInvoke) return Promise.resolve();
    refreshing = true;
    return window.__yanbanInvoke('context_detail', { taskId: window.__yanbanConvId || '' })
      .then(paint)
      .catch(function () { /* 读不到保持上次，不编造 */ })
      .finally(function () { refreshing = false; });
  }

  function togglePanel() {
    var panel = document.getElementById('ctxPanel');
    if (!panel) return;
    var opening = !panel.classList.contains('open');
    panel.classList.toggle('open', opening);
    if (opening) {
      renderPanel(lastDetail);
      refresh();
    }
  }

  new MutationObserver(ensure).observe(document.body, { childList: true, subtree: true });
  ensure();
  document.addEventListener('click', function (e) {
    var close = document.getElementById('ctxPanelClose');
    if (close && (e.target === close || close.contains(e.target))) {
      document.getElementById('ctxPanel').classList.remove('open');
      return;
    }
    var panel = document.getElementById('ctxPanel');
    if (panel && panel.classList.contains('open') &&
        !e.target.closest('#ctxPanel') && !e.target.closest('.ctx-ring')) {
      panel.classList.remove('open');
    }
  });
  window.addEventListener('yanban:task-done', refresh);
  window.addEventListener('yanban:chat-opened', refresh);
  setInterval(function () {
    if (document.querySelector('.ctx-ring-wrap')) refresh();
  }, 15000);
  refresh();
})();
