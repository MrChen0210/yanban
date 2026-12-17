// Presentation only: loading starts independently; no network awaited here.
(() => {
  const splash = document.getElementById('startup-splash');
  const started = performance.now();
  const trace = { started, ended: null, reason: null, ready: null };
  let timer, readyTimer;
  const diag = (level, message) => {
    try {
      Promise.resolve(window.__TAURI__?.core?.invoke('client_log', { level, message: String(message) })).catch(() => {});
    } catch (_) {}
  };
  diag('info', `startup.js executed readyState=${document.readyState}`);
  window.addEventListener('DOMContentLoaded', () => diag('info', 'DOMContentLoaded'));
  window.addEventListener('load', () => diag('info', 'window.load'));
  // Surface script errors instead of leaving a silent blank window (white screen).
  window.addEventListener('error', e => {
    try { console.error('[yanban] 脚本错误：', e.message, e.filename, e.lineno); } catch (_) {}
    diag('error', `${e.message} @ ${e.filename || ''}:${e.lineno || 0}:${e.colno || 0}`);
    document.documentElement.dataset.lastError = String(e.message || 'error');
  });
  window.addEventListener('unhandledrejection', e => {
    try { console.error('[yanban] 未处理的异常：', e.reason); } catch (_) {}
    diag('error', `unhandledrejection ${e.reason}`);
  });
  function finish(reason) {
    if (trace.ended !== null) return;
    trace.ended = performance.now(); trace.reason = reason; clearTimeout(timer); clearTimeout(readyTimer);
    const ms = Math.round(trace.ended - trace.started);
    // Cold-start timing: time from script start until the main workspace is interactive.
    window.__YANBAN_STARTUP_MS = ms;
    try { document.documentElement.dataset.startupMs = String(ms); console.log('[yanban] 主界面就绪用时 ' + ms + 'ms（' + reason + '）'); } catch (_) {}
    splash.classList.add('hidden'); splash.setAttribute('aria-hidden', 'true');
    document.removeEventListener('keydown', onKey);
    if (!window.matchMedia?.('(pointer: coarse)').matches) document.getElementById('input')?.focus({ preventScroll: true });
  }
  function onKey(e) { if (e.key === 'Escape') { e.preventDefault(); finish('escape'); } }
  document.getElementById('startup-skip').onclick = () => finish('skip');
  document.addEventListener('keydown', onKey);
  // CSS also hides at 900 ms if any later script fails. Never block the workspace.
  timer = setTimeout(() => finish('deadline'), 900);
  window.YanbanStartup = { trace, ready() {
    trace.ready = performance.now();
    // 就绪后尽快收起启动页；仅保留最短 160ms 以免闪烁（原 360ms 属人为延迟）。
    readyTimer = setTimeout(() => finish('ready'), Math.max(0, 160 - (performance.now() - started)));
  } };
})();
