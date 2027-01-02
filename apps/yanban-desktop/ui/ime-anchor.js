/* WebView2 中文输入法候选窗失锚护栏（Windows 桌面端专用）
 * 根因：WebView2 在窗口移动/缩放后 Chromium 缓存的 caret 矩形过期，输入法拿不到有效锚点，
 * 候选窗回落到屏幕/窗口左上角（约 100% 复现于 resize 后立即打字），Alt+Tab 才自愈。
 * 修法：窗口几何稳定 140ms 后，对当前聚焦的可编辑元素做「真实 blur → 60ms → focus + 还原选区/滚动」，
 * 迫使渲染进程重新上报 TextInputState；组字中不打断，等 compositionend 再补做。
 * 仅真实 Wails 桌面运行时 + Windows WebView2 生效，浏览器/预览不受影响。 */
(function () {
  'use strict';
  if (typeof wails === 'undefined') return;
  var ua = navigator.userAgent || '';
  if (!/Windows/i.test(ua) || !/Edg\//.test(ua)) return;

  var resizeTimer = 0;
  var pending = false;
  var composing = false;

  function isEditable(el) {
    if (!el || el.nodeType !== 1) return false;
    if (el.isContentEditable) return true;
    var tag = el.tagName;
    if (tag === 'TEXTAREA') return !el.disabled && !el.readOnly;
    if (tag === 'INPUT') {
      var t = (el.getAttribute('type') || 'text').toLowerCase();
      if (['button', 'checkbox', 'radio', 'submit', 'reset', 'file', 'range', 'color', 'image', 'hidden'].indexOf(t) >= 0) return false;
      return !el.disabled && !el.readOnly;
    }
    return false;
  }

  function reanchor() {
    if (composing) { pending = true; return; }
    var el = document.activeElement;
    if (!isEditable(el)) return;
    var start = null, end = null, scrollTop = null;
    try {
      if (typeof el.selectionStart === 'number' && typeof el.selectionEnd === 'number') {
        start = el.selectionStart;
        end = el.selectionEnd;
      }
    } catch (e) {}
    try { scrollTop = el.scrollTop; } catch (e) {}
    try { el.blur(); } catch (e) {}
    setTimeout(function () {
      if (document.activeElement === el) return;
      try { el.focus({ preventScroll: true }); } catch (e) { try { el.focus(); } catch (e2) {} }
      try {
        if (start !== null && end !== null && typeof el.setSelectionRange === 'function') {
          el.setSelectionRange(start, end);
        }
      } catch (e) {}
      try { if (scrollTop !== null) el.scrollTop = scrollTop; } catch (e) {}
    }, 60);
  }

  function schedule() {
    if (resizeTimer) clearTimeout(resizeTimer);
    resizeTimer = setTimeout(function () {
      resizeTimer = 0;
      reanchor();
    }, 140);
  }

  document.addEventListener('compositionstart', function () { composing = true; }, true);
  document.addEventListener('compositionend', function () {
    composing = false;
    if (pending) { pending = false; schedule(); }
  }, true);
  window.addEventListener('resize', schedule);
  window.addEventListener('orientationchange', schedule);
  if (window.visualViewport) window.visualViewport.addEventListener('resize', schedule);
})();
