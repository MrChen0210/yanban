/* 协作输入框 @提及 真实图标与文字协调优化
 * 设计原则：不改动现有原生 <textarea id="collabInput"> 的 value、事件、光标与中文输入逻辑（与并行改动零冲突），
 * 通过绝对定位的高亮镜像层把文本中的 @助理/@主人/@所有人 渲染为「真实专属图标 + 同字号同基线标签」，
 * 正文与标签在同一文本流中排版，天然字号一致、基线平齐；光标与选区用 DOM Range 精确绘制在镜像层上。
 */
(function () {
  'use strict';

  var NS = 'cmx';
  var host = null, ta = null, hl = null, inner = null, caretEl = null;
  var composing = false;
  var lastSig = '';
  var syncQueued = false;

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  }

  function isActiveCollab() {
    var page = document.getElementById('collabPage');
    if (!page) return false;
    var st = window.getComputedStyle(page);
    return st.display !== 'none' && st.visibility !== 'hidden';
  }

  function knownNames() {
    var list = [];
    function add(n) {
      n = String(n == null ? '' : n).trim();
      if (!n || n.charAt(0) === '@') return;
      if (list.indexOf(n) < 0) list.push(n);
    }
    try { if (typeof window.collabMembersList !== 'undefined' && Array.isArray(window.collabMembersList)) window.collabMembersList.forEach(add); } catch (e) {}
    try { if (typeof window.collabMembersList === 'undefined') { /* fallback read via global getter */ } } catch (e) {}
    // 尝试从协作页成员信息里补充常见成员（Muse/Dot 等在局部变量时读不到也能匹配）
    if (typeof window.collabMembersList === 'undefined') {
      ['Muse', 'Dot', '小豆'].forEach(add);
    }
    add('主人');
    try { if (typeof window.collabUserCall === 'function') add(window.collabUserCall()); } catch (e) {}
    add('所有人');
    add('全体');
    // 长名称优先，避免「小豆」与「小豆包」前缀冲突
    list.sort(function (a, b) { return b.length - a.length; });
    return list;
  }

  // 由于 collabMembersList 是顶层 var（非 window 属性在脚本作用域内 window 可读），稳妥起见用直接引用兜底
  function getMemberNames() {
    var arr = [];
    try { if (typeof collabMembersList !== 'undefined' && Array.isArray(collabMembersList)) arr = collabMembersList.slice(); } catch (e) {}
    var names = [];
    function push(n) { n = String(n || '').trim(); if (n && names.indexOf(n) < 0) names.push(n); }
    arr.forEach(push);
    push('主人');
    try { if (typeof collabUserCall === 'function') push(collabUserCall()); } catch (e) {}
    push('所有人'); push('全体');
    if (!arr.length) { push('Muse'); push('Dot'); push('小豆'); }
    names.sort(function (a, b) { return b.length - a.length; });
    return names;
  }

  function buildTokens(text) {
    var names = getMemberNames();
    var segs = [];
    var i = 0, plainStart = 0, n = text.length;
    while (i < n) {
      if (text.charAt(i) === '@') {
        var hit = '';
        for (var k = 0; k < names.length; k++) {
          var nm = names[k];
          if (text.substr(i + 1, nm.length) === nm) { hit = nm; break; }
        }
        if (hit) {
          if (i > plainStart) segs.push({ type: 'text', s: plainStart, e: i, text: text.slice(plainStart, i) });
          segs.push({ type: 'mention', s: i, e: i + 1 + hit.length, text: text.slice(i, i + 1 + hit.length), name: hit });
          i += 1 + hit.length;
          plainStart = i;
          continue;
        }
      }
      i++;
    }
    if (plainStart < n) segs.push({ type: 'text', s: plainStart, e: n, text: text.slice(plainStart, n) });
    return segs;
  }

  function iconHtmlFor(name) {
    try {
      if (typeof collabTargetIconHtml === 'function') return collabTargetIconHtml(name);
    } catch (e) {}
    return '<span class="yb-tico is-line"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="12" cy="8" r="3.5"/><path d="M5 19.5c1.4-3.5 4-5 7-5s5.6 1.5 7 5"/></svg></span>';
  }

  function renderHighlight(force) {
    if (!ta || !hl || !inner) return;
    var val = ta.value || '';
    if (!val) {
      if (hl.style.display !== 'none' || inner.innerHTML !== '') {
        inner.innerHTML = '';
        hl.style.display = 'none';
      }
      lastSig = '';
      syncOverlayGeometry();
      updateSelectionOverlay();
      return;
    }
    hl.style.display = '';
    // Sync geometry & typography with textarea so wrapping matches pixel-for-pixel
    syncOverlayGeometry();
    var segs = buildTokens(val);
    var html = '';
    for (var i = 0; i < segs.length; i++) {
      var sg = segs[i];
      if (sg.type === 'text') {
        html += '<span class="cmx-txt" data-s="' + sg.s + '" data-e="' + sg.e + '">' + esc(sg.text) + '</span>';
      } else {
        var isOwner = false;
        try { isOwner = (typeof collabIsOwnerKey === 'function' && collabIsOwnerKey(sg.name)); } catch (e) {}
        var cls = 'cmx-m' + (isOwner ? ' is-owner' : '');
        html += '<span class="' + cls + '" data-s="' + sg.s + '" data-e="' + sg.e + '"><span class="cmx-at-sym">@</span>' + iconHtmlFor(sg.name) + '<span class="cmx-m-txt">' + esc(sg.name) + '</span></span>';
      }
    }
    // Keep trailing newline height consistent
    html += '<span class="cmx-eof" data-s="' + val.length + '" data-e="' + val.length + '">\u200b</span>';
    var sig = val + '|' + html.length;
    if (force || sig !== lastSig || inner.dataset.len !== String(val.length)) {
      inner.innerHTML = html;
      inner.dataset.len = String(val.length);
      lastSig = sig;
    }
    syncScroll();
    updateSelectionOverlay();
  }

  function syncOverlayGeometry() {
    if (!ta || !hl) return;
    var wrap = ta.parentElement;
    if (!wrap) return;
    var cs = window.getComputedStyle(ta);
    var wr = wrap.getBoundingClientRect();
    var tr = ta.getBoundingClientRect();
    // Copy box & typography metrics
    hl.style.boxSizing = 'border-box';
    hl.style.left = (tr.left - wr.left) + 'px';
    hl.style.top = (tr.top - wr.top) + 'px';
    hl.style.width = tr.width + 'px';
    hl.style.height = tr.height + 'px';
    hl.style.paddingTop = cs.paddingTop;
    hl.style.paddingRight = cs.paddingRight;
    hl.style.paddingBottom = cs.paddingBottom;
    hl.style.paddingLeft = cs.paddingLeft;
    hl.style.fontFamily = cs.fontFamily;
    hl.style.fontSize = cs.fontSize;
    hl.style.fontWeight = cs.fontWeight;
    hl.style.fontStyle = cs.fontStyle;
    hl.style.lineHeight = cs.lineHeight;
    hl.style.letterSpacing = cs.letterSpacing;
    hl.style.textTransform = cs.textTransform;
    hl.style.borderTopWidth = cs.borderTopWidth;
    hl.style.borderLeftWidth = cs.borderLeftWidth;
    hl.style.borderRightWidth = cs.borderRightWidth;
    hl.style.borderBottomWidth = cs.borderBottomWidth;
    var textCol = cs.getPropertyValue('--cmx-orig-color');
    if (!textCol) {
      // capture original textarea text color once before ghosting
      if (!ta.dataset.cmxColor) {
        // temporarily read original color from CSS rule via a probe
        var probe = document.createElement('textarea');
        probe.className = ta.className;
        probe.style.cssText = 'position:fixed;left:-99999px;top:0;visibility:hidden;';
        document.body.appendChild(probe);
        ta.dataset.cmxColor = window.getComputedStyle(probe).color;
        document.body.removeChild(probe);
      }
      hl.style.setProperty('--cmx-text-color', ta.dataset.cmxColor || '#1F2937');
    }
  }

  function syncScroll() {
    if (!hl || !ta) return;
    hl.scrollTop = ta.scrollTop;
    hl.scrollLeft = ta.scrollLeft;
  }

  // Locate DOM boundary point corresponding to character index `pos` in textarea value
  function locatePosition(pos) {
    if (!inner) return null;
    var spans = inner.querySelectorAll('[data-s][data-e]');
    for (var i = 0; i < spans.length; i++) {
      var el = spans[i];
      var s = parseInt(el.getAttribute('data-s'), 10), e = parseInt(el.getAttribute('data-e'), 10);
      if (pos < s || pos > e) continue;
      // handle EOF marker
      if (el.classList.contains('cmx-eof')) return { node: el, offset: 0 };
      // If this is mention span: boundaries go OUTSIDE the pill (around icon), interior maps to text
      if (el.classList.contains('cmx-m')) {
        if (pos <= s) return { beforeEl: el };
        if (pos >= e) return { afterEl: el };
        var hostEl = el.querySelector('.cmx-m-txt') || el;
        var walker = document.createTreeWalker(hostEl, NodeFilter.SHOW_TEXT, null);
        var tn = walker.nextNode();
        if (!tn) return { afterEl: el };
          // DOM order inside mention is: '@' (.cmx-at-sym) -> icon (.yb-tico) -> name (.cmx-m-txt).
        // Character index s is '@' (s+1 maps right after icon, before first name letter).
        var local = pos - (s + 1);
        local = Math.max(0, Math.min(tn.nodeValue.length, local));
        return { node: tn, offset: local };
      }
      var tw = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, null);
      var tnode = tw.nextNode();
      if (!tnode) return { beforeEl: el };
      var off = Math.max(0, Math.min(tnode.nodeValue.length, pos - s));
      return { node: tnode, offset: off };
    }
    return { node: inner, offset: inner.childNodes.length };
  }

  // Use non-merging marker approach: keep reference to text nodes to avoid parent.normalize() merging across span boundaries
  function setCaretModeGhost(ghost) {
    if (!ta) return;
    // Use !important so external styles never override caret visibility
    ta.style.setProperty('caret-color', ghost ? 'transparent' : '#2373B5', 'important');
  }

  // Measure exact screen coordinates at a collapsed range by inserting a zero-width probe span
  function measureRangePoint(rng) {
    var marker = document.createElement('span');
    marker.className = 'cmx-probe';
    marker.style.cssText = 'display:inline-block;width:0;height:1em;padding:0;margin:0;border:0;vertical-align:baseline;background:transparent;';
    marker.textContent = '';
    var r = rng.cloneRange();
    var refNode = null, refOffset = 0;
    try {
      // insertNode inserts before boundary point and may split text nodes; measure then restore via parent normalize
      r.insertNode(marker);
      var mr = marker.getBoundingClientRect();
      // Remove marker and merge adjacent text nodes to keep DOM offsets stable
      var parent = marker.parentNode;
      if (parent) {
        parent.removeChild(marker);
        if (parent.normalize) parent.normalize();
      }
      return { left: mr.left, top: mr.top, height: mr.height, width: mr.width };
    } catch (e) {
      if (marker.parentNode) marker.parentNode.removeChild(marker);
      return null;
    }
  }

  function updateSelectionOverlay() {
    if (!hl || !ta || !inner) return;
    // remove old selection boxes
    var oldBoxes = hl.querySelectorAll('.cmx-sel-box');
    for (var i = 0; i < oldBoxes.length; i++) oldBoxes[i].parentNode.removeChild(oldBoxes[i]);

    var isFocused = document.activeElement === ta;
    // Native caret shown during composition (IME positioning), otherwise ghost caret
    setCaretModeGhost(!composing);
    if (!isFocused) {
      caretEl.style.display = 'none';
      return;
    }
    var st = ta.selectionStart, en = ta.selectionEnd;
    if (st === en) {
      if (composing) { caretEl.style.display = 'none'; return; }
      var pt = locatePosition(st);
      if (!pt) { caretEl.style.display = 'none'; return; }
      var rng = document.createRange();
      try {
        if (pt.beforeEl) { rng.setStartBefore(pt.beforeEl); rng.collapse(true); }
        else if (pt.afterEl) { rng.setStartAfter(pt.afterEl); rng.collapse(true); }
        else { rng.setStart(pt.node, pt.offset); rng.collapse(true); }
      } catch (e) { caretEl.style.display = 'none'; return; }
      // Ensure inner HTML is not mutated structurally by normalize(): guard by re-rendering after measuring if needed
      var r = measureRangePoint(rng);
      // normalize() on text spans can merge text nodes; if DOM nodes got normalized, re-render on next input (no structural loss)
      if (!r) { caretEl.style.display = 'none'; return; }
      caretEl.style.display = 'block';
      var hr = hl.getBoundingClientRect();
      var lh = parseFloat(window.getComputedStyle(ta).lineHeight) || r.height || 22;
      var caretH = Math.max(15, lh - 4);
      caretEl.style.left = (r.left - hr.left + hl.scrollLeft - 0.75) + 'px';
      caretEl.style.top = (r.top - hr.top + hl.scrollTop + Math.max(0, (r.height - lh) / 2) + 2) + 'px';
      caretEl.style.height = caretH + 'px';
      return;
    }
    caretEl.style.display = 'none';
    var p1 = locatePosition(st), p2 = locatePosition(en);
    if (!p1 || !p2) return;
    var srng = document.createRange();
    try {
      if (p1.beforeEl) srng.setStartBefore(p1.beforeEl);
      else if (p1.afterEl) srng.setStartAfter(p1.afterEl);
      else srng.setStart(p1.node, p1.offset);
      if (p2.beforeEl) srng.setEndBefore(p2.beforeEl);
      else if (p2.afterEl) srng.setEndAfter(p2.afterEl);
      else srng.setEnd(p2.node, p2.offset);
    } catch (e) { return; }
    var rs = srng.getClientRects();
    var hr2 = hl.getBoundingClientRect();
    for (var k = 0; k < rs.length; k++) {
      var rr = rs[k];
      if (rr.width <= 0.5 || rr.height <= 0.5) continue;
      var d = document.createElement('div');
      d.className = 'cmx-sel-box';
      d.style.left = (rr.left - hr2.left + hl.scrollLeft) + 'px';
      d.style.top = (rr.top - hr2.top + hl.scrollTop) + 'px';
      d.style.width = rr.width + 'px';
      d.style.height = rr.height + 'px';
      // insert before caret so caret stays on top
      hl.insertBefore(d, caretEl);
    }
  }

  function scheduleSync(force) {
    if (syncQueued) return;
    syncQueued = true;
    requestAnimationFrame(function () {
      syncQueued = false;
      renderHighlight(force);
    });
  }

  function mount() {
    var input = document.getElementById('collabInput');
    if (!input || input.tagName !== 'TEXTAREA') return false;
    if (input.dataset.cmxMounted === '1' && document.getElementById('cmxHighlight')) return true;

    ta = input;
    host = ta.parentElement;
    host.classList.add('cmx-wrap-on');

    hl = document.getElementById('cmxHighlight');
    if (!hl) {
      hl = document.createElement('div');
      hl.id = 'cmxHighlight';
      hl.className = 'cmx-highlight';
      hl.setAttribute('aria-hidden', 'true');
      inner = document.createElement('div');
      inner.className = 'cmx-inner';
      hl.appendChild(inner);
      caretEl = document.createElement('div');
      caretEl.className = 'cmx-caret';
      hl.appendChild(caretEl);
      ta.parentNode.insertBefore(hl, ta);
    } else {
      inner = hl.querySelector('.cmx-inner');
      caretEl = hl.querySelector('.cmx-caret');
    }

    ta.classList.add('cmx-ghost');
    ta.dataset.cmxMounted = '1';

    ta.addEventListener('input', function () { scheduleSync(true); });
    ta.addEventListener('scroll', function () { syncScroll(); });
    ta.addEventListener('focus', function () { setTimeout(function () { updateSelectionOverlay(); }, 0); });
    ta.addEventListener('blur', function () {
      if (caretEl) caretEl.style.display = 'none';
      var bs = hl.querySelectorAll('.cmx-sel-box');
      for (var i = 0; i < bs.length; i++) bs[i].parentNode.removeChild(bs[i]);
    });
    ta.addEventListener('keyup', function () { updateSelectionOverlay(); });
    ta.addEventListener('click', function () { setTimeout(updateSelectionOverlay, 0); });
    ta.addEventListener('mouseup', function () { updateSelectionOverlay(); });
    ta.addEventListener('select', function () { updateSelectionOverlay(); });
    ta.addEventListener('compositionstart', function () {
      composing = true;
      setCaretModeGhost(false);
      if (caretEl) caretEl.style.display = 'none';
    });
    ta.addEventListener('compositionend', function () {
      composing = false;
      setCaretModeGhost(true);
      scheduleSync(true);
      updateSelectionOverlay();
    });
    document.addEventListener('selectionchange', function () {
      if (document.activeElement === ta) updateSelectionOverlay();
    });

    // Wrap programmatic value writers so mirror always follows box.value mutations
    ['collabSetText', 'collabInsertMention', 'collabPickAt', 'collabAutoGrow'].forEach(function (fnName) {
      var orig = window[fnName];
      if (typeof orig === 'function' && !orig.__cmxWrapped) {
        var wrapped = function () {
          var res = orig.apply(this, arguments);
          scheduleSync(true);
          return res;
        };
        wrapped.__cmxWrapped = true;
        try { window[fnName] = wrapped; } catch (e) {}
      }
    });

    // Light heartbeat covers direct box.value assignments not passing through wrapped funcs
    setInterval(function () {
      if (!document.getElementById('collabInput') || ta !== document.getElementById('collabInput')) {
        // re-mount if node replaced
        mount();
        return;
      }
      var curLen = (ta.value || '').length;
      if (ta.value !== lastRenderedVal) {
        lastRenderedVal = ta.value;
        renderHighlight(false);
      } else if (document.activeElement === ta) {
        // keep caret in sync cheaply
        if (ta.dataset.cmxSel !== ta.selectionStart + ':' + ta.selectionEnd) {
          ta.dataset.cmxSel = ta.selectionStart + ':' + ta.selectionEnd;
          updateSelectionOverlay();
        }
      }
      if (isActiveCollab()) syncOverlayGeometry();
    }, 140);

    renderHighlight(true);
    return true;
  }

  var lastRenderedVal = '';

  function init() {
    var tries = 0;
    var timer = setInterval(function () {
      tries++;
      if (mount() || tries > 50) clearInterval(timer);
    }, 200);
    window.addEventListener('resize', function () { if (ta) scheduleSync(true); });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
