// 托盘右键菜单：窗口由 Rust 预创建，这里只转发两个真实动作。
(() => {
  const invoke = (cmd, payload) => window.__TAURI__.core.invoke(cmd, payload);
  const hide = () => invoke('hide_tray_menu').catch(() => {});
  document.getElementById('tray-open').onclick = () => invoke('tray_menu_action', { action: 'open' }).catch(() => {});
  document.getElementById('tray-quit').onclick = () => invoke('tray_menu_action', { action: 'quit' }).catch(() => {});
  document.addEventListener('keydown', event => { if (event.key === 'Escape') hide(); });
  window.addEventListener('blur', hide);
})();
