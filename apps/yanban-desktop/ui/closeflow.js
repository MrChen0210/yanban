// 关闭按钮行为：默认每次询问；可保存为「最小化到托盘」或「直接关闭」。
// 真正的窗口关闭已被 Rust 端拦截（CloseRequested → yanban-close-requested），
// 本文件只负责弹窗与调用真实命令，不改动其它功能。
(() => {
  const $ = id => document.getElementById(id);
  const invoke = (cmd, payload) => window.__TAURI__.core.invoke(cmd, payload);
  const app = $('app');
  let busy = false;
  const dialog = $('close-dialog');
  const isHidden = () => dialog.classList.contains('hidden');

  function openDialog() {
    if (!isHidden()) return;
    $('close-dialog-remember').checked = false;
    dialog.classList.remove('hidden');
    app.inert = true;
    $('close-dialog-tray').focus();
  }
  function closeDialog() {
    dialog.classList.add('hidden');
    if (!document.body.classList.contains('settings-dialog-open')) app.inert = false;
  }
  async function execute(kind) {
    if (busy) return;
    busy = true;
    try {
      if ($('close-dialog-remember').checked) {
        try {
          await invoke('set_close_behavior', { behavior: kind === 'tray' ? 'tray' : 'close' });
          if (window.ModelUI?.syncRegistry) await window.ModelUI.syncRegistry();
        } catch (error) {
          console.warn('[yanban] 保存关闭行为失败：', error);
        }
      }
      closeDialog();
      if (kind === 'tray') await invoke('hide_main_window');
      else await invoke('quit_app');
    } catch (error) {
      console.warn('[yanban] 关闭操作失败：', error);
    } finally {
      busy = false;
    }
  }

  $('close-dialog-tray').onclick = () => execute('tray');
  $('close-dialog-quit').onclick = () => execute('close');
  dialog.onclick = event => { if (event.target === dialog) closeDialog(); };
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !isHidden()) { event.preventDefault(); closeDialog(); }
  });

  async function onCloseRequested() {
    try {
      const prefs = await invoke('preferences');
      if (prefs.close_behavior === 'tray') { await invoke('hide_main_window'); return; }
      if (prefs.close_behavior === 'close') { await invoke('quit_app'); return; }
    } catch (_) { /* 读取失败时按“每次询问”处理，绝不静默退出 */ }
    openDialog();
  }

  if (window.__TAURI__?.event?.listen) {
    window.__TAURI__.event.listen('yanban-close-requested', onCloseRequested).catch(() => {});
  }
})();
