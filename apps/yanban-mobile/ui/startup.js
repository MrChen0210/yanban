// Presentation only: loading starts independently; no network awaited here.
(() => {
  const splash = document.getElementById('startup-splash');
  const started = performance.now();
  const trace = { started, ended: null, reason: null, ready: null };
  let timer, readyTimer;
  function finish(reason) {
    if (trace.ended !== null) return;
    trace.ended = performance.now(); trace.reason = reason; clearTimeout(timer); clearTimeout(readyTimer);
    splash.classList.add('hidden'); splash.setAttribute('aria-hidden', 'true');
    document.removeEventListener('keydown', onKey);
    if (!/Android/i.test(navigator.userAgent) && !window.matchMedia?.('(max-width: 760px)').matches && !window.matchMedia?.('(pointer: coarse)').matches) document.getElementById('input')?.focus({ preventScroll: true });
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
