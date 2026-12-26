// 系统托盘关闭确认（Go/Wails 版）：点关闭按钮时后端拦下，
// 本脚本轮询 /migration/window 弹选择框：最小化到托盘 / 直接关闭，
// 可勾选以后都按此选择。Tauri 旧版由 task15-bridge.js 处理。
(() => {
  'use strict';
  if (window.__TAURI__) return;
  let showing = false;

  function ensureDialog() {
    let overlay = document.getElementById('trayCloseOverlay');
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.id = 'trayCloseOverlay';
    overlay.style.cssText = 'position:fixed;inset:0;background:rgba(0,0,0,.35);display:none;align-items:center;justify-content:center;z-index:9999';
    overlay.innerHTML =
      '<div style="background:var(--surface,#fff);color:var(--text,#171717);border-radius:16px;padding:24px;width:min(420px,90vw);box-shadow:0 18px 50px rgba(0,0,0,.25)">' +
      '<h2 style="margin:0 0 8px;font-size:19px">关闭研伴？</h2>' +
      '<p style="margin:0;font-size:13.5px;line-height:1.7;opacity:.75">选择最小化到托盘，任务与配对连接将继续在后台运行；也可以直接退出研伴。</p>' +
      '<label style="display:flex;align-items:center;gap:9px;margin:18px 0;font-size:13px;cursor:pointer">' +
      '<input type="checkbox" id="trayCloseRemember" style="width:16px;height:16px">以后都按此选择，不再询问</label>' +
      '<div style="display:flex;justify-content:flex-end;gap:10px">' +
      '<button id="trayCloseCancel" class="btn btn-secondary" style="height:38px;padding:0 18px;border-radius:10px">取消</button>' +
      '<button id="trayCloseQuit" class="btn btn-secondary" style="height:38px;padding:0 18px;border-radius:10px">直接关闭</button>' +
      '<button id="trayCloseTray" class="btn btn-primary" style="height:38px;padding:0 18px;border-radius:10px">最小化到托盘</button>' +
      '</div></div>';
    document.body.appendChild(overlay);
    const hide = () => { overlay.style.display = 'none'; showing = false; };
    overlay.querySelector('#trayCloseCancel').onclick = hide;
    overlay.addEventListener('click', (e) => { if (e.target === overlay) hide(); });
    const choose = async (action) => {
      const remember = !!overlay.querySelector('#trayCloseRemember').checked;
      hide();
      try {
        await fetch('/migration/window', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action, remember }), cache: 'no-store'
        });
      } catch (_) { /* 后端不可用时保持窗口 */ }
    };
    overlay.querySelector('#trayCloseTray').onclick = () => choose('tray');
    overlay.querySelector('#trayCloseQuit').onclick = () => choose('quit');
    return overlay;
  }

  setInterval(async () => {
    if (showing) return;
    try {
      const reply = await fetch('/migration/window', { cache: 'no-store' });
      if (!reply.ok) return;
      const data = await reply.json();
      if (data.close_requested) {
        showing = true;
        const overlay = ensureDialog();
        overlay.querySelector('#trayCloseRemember').checked = false;
        overlay.style.display = 'flex';
        overlay.querySelector('#trayCloseTray').focus();
      }
    } catch (_) { /* 后端未就绪时静默 */ }
  }, 800);
})();
