/* 选项旁长说明改小问号圈（2026-12-27 主人定）：
   设置行里标签下的一长串字收进标签旁的 ? 圈，鼠标悬停/键盘聚焦/手机点按显示详情。
   只收「选项说明」：.wb-row/.sm-row 内的 .wb-desc/.sm-desc 且文字较长；
   状态类短字（未绑定、已连接等）原样保留，不藏状态。动态渲染的行靠观察器补收。 */
(function () {
  'use strict';
  var MIN_LEN = 12; /* 短于此多半是状态，不收 */
  function makeTip(text, labelText) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'yb-help';
    b.textContent = '?';
    b.setAttribute('data-tip', text);
    b.setAttribute('aria-label', (labelText ? labelText + '：' : '') + text);
    /* 点问号只看详情，不触发所在行/卡片的点击 */
    b.addEventListener('click', function (e) { e.preventDefault(); e.stopPropagation(); b.focus(); });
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
