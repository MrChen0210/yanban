/* 选项旁长说明改小问号圈（2026-12-27 主人定）：
   设置行里标签下的一长串字收进标签旁的 ? 圈，鼠标悬停/键盘聚焦/手机点按显示详情。
   只收「选项说明」：.wb-row/.sm-row 内的 .wb-desc/.sm-desc 且文字较长；
   状态类短字（未绑定、已连接等）原样保留，不藏状态。动态渲染的行靠观察器补收。 */
(function () {
  'use strict';
  var MIN_LEN = 12; /* 短于此多半是状态，不收 */
  // 共用 body 下的浮层，避免设置页滚动区域裁掉说明。
  var anchor, layer, frame;
  var visibility = new IntersectionObserver(function (entries) {
    entries.forEach(function (entry) {
      if (entry.target === anchor && !entry.isIntersecting) hide();
    });
  });
  function hide() {
    if (!anchor) return;
    visibility.disconnect();
    anchor = null;
    layer.hidden = true;
    cancelAnimationFrame(frame);
    frame = 0;
  }
  function position() {
    frame = 0;
    if (!anchor) return;
    var r = anchor.getBoundingClientRect();
    if (!r.width || !r.height) return hide();
    var edge = 12, gap = 8;
    var width = document.documentElement.clientWidth;
    var height = document.documentElement.clientHeight;
    var box = layer.getBoundingClientRect();
    var above = r.top - gap - edge, below = height - edge - r.bottom - gap;
    var first = anchor.closest('.wb-row:first-child,.sm-row:first-child');
    var down = below >= box.height ? first || above < box.height : above < box.height && below > above;
    var top = down ? r.bottom + gap : r.top - gap - box.height;
    layer.style.left = Math.max(edge, Math.min(r.left - 8, width - edge - box.width)) + 'px';
    layer.style.top = Math.max(edge, Math.min(top, height - edge - box.height)) + 'px';
  }
  function follow() {
    if (anchor && !frame) frame = requestAnimationFrame(position);
  }
  function show(button) {
    if (anchor === button) return;
    hide();
    anchor = button;
    layer.textContent = button.dataset.tip;
    layer.hidden = false;
    visibility.observe(button);
    position();
  }
  function makeTip(text, labelText) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'yb-help';
    b.textContent = '?';
    b.setAttribute('data-tip', text);
    b.setAttribute('aria-label', (labelText ? labelText + '：' : '') + text);
    /* 点问号只看详情，不触发所在行/卡片的点击 */
    b.addEventListener('click', function (e) { e.preventDefault(); e.stopPropagation(); b.focus(); show(b); });
    b.addEventListener('mouseenter', function () { show(b); });
    b.addEventListener('focus', function () { show(b); });
    b.addEventListener('mouseleave', function () {
      if (anchor === b && document.activeElement !== b) hide();
    });
    b.addEventListener('blur', function () { if (anchor === b) hide(); });
    return b;
  }
  function convertDesc(desc) {
    if (!desc || desc.dataset.ybTipped) return;
    var text = (desc.textContent || '').trim();
    if (text.length < MIN_LEN) return;
    var row = desc.closest('.wb-row,.sm-row,.wb-text-head');
    if (!row) return;
    var label = row.querySelector('.wb-label,.sm-label');
    if (!label || label.querySelector('.yb-help')) return;
    desc.dataset.ybTipped = '1';
    label.appendChild(makeTip(text, (label.textContent || '').trim()));
    desc.remove();
  }
  function scan(root) {
    if (!root || root.nodeType !== 1) return;
    if (root.matches && root.matches('.wb-desc,.sm-desc')) convertDesc(root);
    root.querySelectorAll('.wb-row .wb-desc,.sm-row .sm-desc,.wb-text-head .wb-desc')
      .forEach(convertDesc);
  }
  function start() {
    layer = document.createElement('div');
    layer.className = 'yb-help-tip';
    layer.hidden = true;
    // 按钮 aria-label 已包含全文，避免读屏重复播报。
    layer.setAttribute('aria-hidden', 'true');
    document.body.appendChild(layer);
    window.addEventListener('scroll', follow, true);
    window.addEventListener('resize', follow);
    window.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || !anchor) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      hide();
    }, true);
    var overlay = document.getElementById('settingsOverlay');
    if (overlay) new MutationObserver(function () {
      if (!overlay.classList.contains('open')) hide();
    }).observe(overlay, { attributeFilter: ['class'] });
    scan(document.body);
    new MutationObserver(function (muts) {
      muts.forEach(function (m) {
        m.addedNodes.forEach(function (n) { if (n.nodeType === 1) scan(n); });
      });
    }).observe(document.body, { childList: true, subtree: true });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
  window.YanbanHelpTips = { scan: scan };
})();
