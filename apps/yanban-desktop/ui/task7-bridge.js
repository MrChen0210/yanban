/* Task 7 bridge: real built-in browser status, external extension heartbeat
 * status, and SQLite-backed device registry UI. All states shown here come from
 * Rust commands; nothing is hard-coded as installed or connected. */
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };

  const STYLE = document.createElement('style');
  STYLE.textContent = `
    .dev-qr-bar{display:flex;align-items:center;gap:14px 22px;flex-wrap:wrap;background:var(--input);border-radius:14px;padding:14px 18px;margin:0 0 18px}
    .dev-qr-main{display:flex;flex-direction:column;align-items:flex-start;gap:2px;flex:1;min-width:0}
    .dev-qr-bar .pair-qr{margin-left:auto}
    .dev-qr-title{font-size:15px;font-weight:600;color:var(--ink);margin-bottom:3px}
    .dev-qr-meta{font-size:13px;color:var(--sub);line-height:1.6}
    .dev-server-code{font-size:12.5px;color:var(--sub);margin-top:8px;line-height:1.6}
    .dev-server-code b{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;letter-spacing:2px;color:var(--ink);font-weight:600}
    @keyframes rbIn{from{opacity:0;transform:scale(.97)}to{opacity:1;transform:scale(1)}}
    .t19-sheet-overlay{position:fixed;inset:0;background:rgba(15,23,42,.45);-webkit-backdrop-filter:blur(2px);backdrop-filter:blur(2px);z-index:138;display:none;align-items:center;justify-content:center;padding:20px}
    .t19-sheet-overlay.open{display:flex}
    .t19-sheet{width:min(520px,100%);max-height:min(86dvh,760px);overflow-y:auto;background:var(--card);border-radius:18px;box-shadow:0 24px 64px rgba(0,0,0,.26);padding:22px;animation:rbIn .18s cubic-bezier(.22,1,.36,1)}
    .t19-sheet-head{display:flex;align-items:center;gap:12px}
    .t19-sheet-head h2{font-size:18px;font-weight:600;color:var(--ink);flex:1;min-width:0;margin:0}
    .t19-sheet-x{width:32px;height:32px;flex:0 0 32px;border-radius:8px;display:flex;align-items:center;justify-content:center;color:var(--sub)}
    .t19-sheet-x:hover{background:var(--hover);color:var(--ink)}
    .t19-sheet-sub{margin-top:8px;font-size:13.5px;line-height:1.65;color:var(--sub)}
    .t19-sheet-body{margin-top:16px}
    .t19-sheet-foot{display:flex;gap:10px;justify-content:flex-end;margin-top:20px;flex-wrap:wrap}
    .t19-sheet-btn{height:40px;padding:0 20px;border-radius:10px;background:var(--pill);color:var(--ink);font-size:14.5px}
    .t19-sheet-btn:hover{background:var(--hover)}
    .t19-sheet-btn.primary{background:var(--primary);color:var(--on-primary);font-weight:500}
    .t19-list{display:flex;flex-direction:column}
    .t19-list-row{display:flex;align-items:center;gap:11px;padding:12px 4px;border-top:1px solid var(--border);text-align:left;width:100%;min-width:0;background:transparent}
    .t19-list-row:first-child{border-top:none}
    button.t19-list-row:hover{background:var(--hover);border-radius:10px}
    .t19-list-main{flex:1;min-width:0}
    .t19-list-main b{display:block;font-size:14.5px;font-weight:600;color:var(--ink)}
    .t19-list-main span{display:block;font-size:12.5px;color:var(--sub);margin-top:2px;line-height:1.5}
    .t19-kv{display:grid;grid-template-columns:92px 1fr;gap:8px 12px;font-size:13px;line-height:1.6}
    .t19-kv dt{color:var(--sub)}
    .t19-kv dd{margin:0;color:var(--ink);word-break:break-all}
    .t19-status-dot{width:8px;height:8px;flex:0 0 8px;border-radius:50%;background:var(--switch-off);display:inline-block}
    .t19-status-dot.on{background:#14C38E}
    .t19-browser-chip{height:28px;display:inline-flex;align-items:center;gap:6px;padding:0 9px;margin-left:6px;border-radius:999px;background:var(--pill);color:var(--ink);font-size:12.5px;white-space:nowrap}
    .t19-browser-chip svg{width:14px;height:14px}
    .t19-install-path{font-size:12.5px;color:var(--ink);background:var(--input);border-radius:10px;padding:10px 12px;word-break:break-all;line-height:1.6}
  `;
  document.head.appendChild(STYLE);

  let extState = { rows: [] };
  let deviceState = null;
  let pairCode = null;
  let pairQr = null;
  let pairExpires = 0;
  let pairTimer = null;
  let extTimer = null;

  function currentPrefs() {
    return (window.__task6 && window.__task6.prefs && window.__task6.prefs()) || {};
  }

  function sheetIcon(paths, size) {
    return typeof icon === 'function' ? icon(paths, size) : '';
  }

  function closeSheet() {
    const overlay = $('#t19SheetOverlay');
    if (overlay) overlay.classList.remove('open');
  }

  function openSheet(options) {
    let overlay = $('#t19SheetOverlay');
    if (!overlay) {
      overlay = document.createElement('div');
      overlay.id = 't19SheetOverlay';
      overlay.className = 't19-sheet-overlay';
      overlay.innerHTML = '<div class="t19-sheet" role="dialog" aria-modal="true" aria-labelledby="t19SheetTitle">' +
        '<div class="t19-sheet-head"><h2 id="t19SheetTitle"></h2><button class="t19-sheet-x" id="t19SheetClose" aria-label="关闭">' + sheetIcon('<path d="M6 6l12 12M18 6 6 18"/>', 16) + '</button></div>' +
        '<p class="t19-sheet-sub" id="t19SheetSub" hidden></p><div class="t19-sheet-body" id="t19SheetBody"></div><div class="t19-sheet-foot" id="t19SheetFoot"></div></div>';
      document.body.appendChild(overlay);
      overlay.addEventListener('click', (event) => { if (event.target === overlay) closeSheet(); });
      document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape' && overlay.classList.contains('open')) { event.stopPropagation(); closeSheet(); }
      }, true);
    }
    $('#t19SheetTitle', overlay).textContent = options.title || '';
    const sub = $('#t19SheetSub', overlay);
    sub.textContent = options.sub || '';
    sub.hidden = !options.sub;
    const body = $('#t19SheetBody', overlay);
    body.innerHTML = options.body || '';
    const foot = $('#t19SheetFoot', overlay);
    foot.innerHTML = '';
    (options.actions || [{ label: '关闭' }]).forEach((action) => {
      const button = document.createElement('button');
      button.className = 't19-sheet-btn' + (action.primary ? ' primary' : '');
      button.textContent = action.label;
      button.onclick = () => { if (action.onClick) action.onClick(body, button); if (!action.keepOpen) closeSheet(); };
      foot.appendChild(button);
    });
    $('#t19SheetClose', overlay).onclick = closeSheet;
    overlay.classList.add('open');
    if (options.onOpen) options.onOpen(body);
    return body;
  }

  function iconOf(id, size) {
    if (typeof extIcoSvg === 'function' && (id === 'chrome' || id === 'edge')) return extIcoSvg(id);
    return typeof icon === 'function'
      ? icon('<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>', size || 20)
      : '';
  }

  function extRowsHtml() {
    const byId = {};
    (extState.rows || []).forEach((row) => { byId[row.id] = row; });
    const pluginOn = currentPrefs().browser_plugin !== false;
    return ['chrome', 'edge', 'qq'].map((id) => {
      const row = byId[id] || { id, name: id, connected: false };
      const name = row.name || id;
      const connected = row.connected === true;
      const disabled = pluginOn ? '' : ' disabled style="opacity:.45"';
      const action = connected
        ? '<button class="wb-btn-dark" data-ext-try="' + id + '"' + disabled + '>立即试用</button>'
        : '<button class="wb-btn-outline" data-ext-install="' + id + '"' + disabled + '>安装 ' + icon('<path d="M7 17 17 7M9 7h8v8"/>', 14) + '</button>';
      const desc = connected
        ? ('扩展心跳正常' + (row.tab_title ? ' · 当前标签页：' + escHtml(row.tab_title) : ''))
        : '安装此扩展程序，连接到 ' + name + ' 浏览器（仅心跳到达后显示已安装）';
      return '<div class="ext-row" data-ext-row="' + id + '" data-ext-connected="' + connected + '"><span class="ext-ico">' + iconOf(id, 36) + '</span>' +
        '<div class="ext-main"><div class="ext-title"><span class="wb-label">' + escHtml(name) + ' · 研伴扩展程序</span>' +
        (connected ? '<span class="ext-installed">已安装</span>' : '') + '</div>' +
        '<div class="wb-desc">' + desc + '</div></div>' +
        '<div class="wb-ctrl">' + action + '</div></div>';
    }).join('');
  }

  async function refreshExt(root) {
    try {
      extState = await invoke('extension_status');
      const host = $('#extRows', root || document);
      if (host) host.innerHTML = extRowsHtml();
      bindExtButtons(root || document);
    } catch (error) {
      const host = $('#extRows', root || document);
      if (host) host.innerHTML = '<div class="wb-desc">读取扩展状态失败：' + escHtml(String(error)) + '</div>';
    }
  }

  function installSheetBody(info) {
    const steps = (info.steps || []).map((step) => '<li>' + escHtml(step) + '</li>').join('');
    return '<div class="t19-install-path" data-ext-path="' + escHtml(info.path) + '">' + escHtml(info.path) + '</div>' +
      '<div class="t19-kv" style="margin-top:12px"><dt>扩展桥端口</dt><dd>' + escHtml(String(info.port || '')) + '</dd>' +
      '<dt>心跳超时</dt><dd>' + escHtml(String(info.heartbeat_timeout_ms || extState.timeout_ms || 8000)) + ' ms</dd>' +
      '<dt>源码目录</dt><dd>' + escHtml(info.source_path || '') + (info.source_available ? '（已打包）' : '（源码目录不可用）') + '</dd></div>' +
      '<ol class="wb-desc" style="margin-top:12px">' + steps + '</ol>' +
      '<div class="wb-desc" style="margin-top:10px">' + (info.opened ? ('已打开 ' + escHtml(info.browser || '') + ' 的扩展管理页；') : '未能自动打开浏览器扩展页，请按上面路径手动打开。') + '装上后本页会通过真实心跳自动变为「已安装」。</div>';
  }

  async function openInstallSheet(browser) {
    try {
      const info = await invoke('extension_install', { browser });
      openSheet({
        title: '安装 ' + (browser === 'edge' ? 'Edge' : browser === 'chrome' ? 'Chrome' : 'QQ') + ' 研伴扩展',
        sub: '扩展源码已准备到本机真实目录。浏览器打开后按开发者模式加载该目录，心跳到达即显示已安装。',
        body: installSheetBody(info),
        actions: [
          { label: '复制安装路径', onClick: () => { if (navigator.clipboard) navigator.clipboard.writeText(info.path).then(() => toast('已复制扩展安装路径')).catch(() => toast(info.path)); else toast(info.path); } },
          { label: '关闭', primary: true }
        ],
        onOpen: () => { refreshExt(document); startExtPolling(); }
      });
    } catch (error) { toast(String(error)); }
  }

  function openInstallHelp() {
    openSheet({
      title: '安装帮助',
      sub: '连接外部浏览器需要装对应扩展，装好后研伴才能读取当前标签页标题。',
      body: '<div class="wb-desc" style="line-height:1.85">1. 点对应浏览器右侧的「安装」，研伴会把扩展源码准备到本机并打开扩展管理页。\n2. 打开「开发者模式」，选择「加载已解压的扩展程序」，选中上方真实目录。\n3. 扩展启动后每 3 秒向本机桥发送心跳，状态会变为「已安装」。\n\n装不上时先检查：浏览器版本是否过旧、是否被企业策略禁止装扩展、本机扩展桥端口是否被防火墙拦截。</div>' +
        '<div class="t19-kv" style="margin-top:14px"><dt>扩展桥端口</dt><dd>' + escHtml(String(extState.port || '')) + '</dd><dt>心跳超时</dt><dd>' + escHtml(String(extState.timeout_ms || 8000)) + ' ms</dd><dt>安装目录</dt><dd>' + escHtml(extState.install_dir || '') + '</dd></div>',
      actions: [{ label: '知道了', primary: true }]
    });
  }

  async function openExtensionStatus() {
    try {
      const status = await invoke('extension_status');
      const rows = (status.rows || []).map((row) =>
        '<div class="t19-list-row"><span class="t19-status-dot ' + (row.connected ? 'on' : '') + '"></span><div class="t19-list-main"><b>' + escHtml(row.name) + ' · ' + (row.connected ? '已连接' : '未连接') + '</b><span>' +
        (row.connected ? ('版本 ' + escHtml(row.version || '未知') + ' · 当前标签页：' + escHtml(row.tab_title || '（无标题）')) : '未收到真实扩展心跳') + '</span></div></div>'
      ).join('');
      openSheet({
        title: '扩展状态',
        sub: '状态完全来自本机扩展桥收到的真实心跳，没有任何预置安装状态。',
        body: rows + '<div class="t19-kv" style="margin-top:14px"><dt>桥接端口</dt><dd>' + escHtml(String(status.port || '')) + '</dd><dt>心跳超时</dt><dd>' + escHtml(String(status.timeout_ms || 8000)) + ' ms</dd><dt>安装目录</dt><dd>' + escHtml(status.install_dir || '') + '</dd><dt>日志文件</dt><dd>' + escHtml(status.log_path || '') + '</dd></div>',
        actions: [{ label: '刷新', keepOpen: true, onClick: () => openExtensionStatus() }, { label: '关闭', primary: true }]
      });
    } catch (error) { toast(String(error)); }
  }

  function startExtPolling() {
    if (extTimer) clearInterval(extTimer);
    extTimer = setInterval(() => {
      const host = $('#extRows');
      if (!host || !document.body.contains(host)) { clearInterval(extTimer); extTimer = null; return; }
      refreshExt(document);
    }, 3000);
  }

  function browserPreselectChip() {
    const composer = document.querySelector('#homeComposerWrap .composer') || document.querySelector('#dockComposerWrap .composer');
    if (!composer) return;
    let chip = composer.querySelector('.t19-browser-chip');
    if (!chip) {
      chip = document.createElement('span');
      chip.className = 't19-browser-chip';
      chip.innerHTML = sheetIcon('<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>', 14) + '<span>浏览器</span>';
      const bar = composer.querySelector('.composer-bar');
      if (bar) bar.appendChild(chip);
    }
  }

  document.addEventListener('click', (event) => {
    const sw = event.target && event.target.closest ? event.target.closest('.wb-switch[data-wb-toggle]') : null;
    if (!sw) return;
    const key = sw.dataset.wbToggle;
    if (key === 'browserPlugin') {
      setTimeout(() => { if ($('#extRows')) refreshExt(document); }, 360);
    } else if (key === 'deviceRemote' || key === 'remotePlugin') {
      setTimeout(() => { if ($('.devices-page') && typeof window.openSettingsModal === 'function') window.openSettingsModal('devices'); }, 360);
    }
  }, true);

  async function startBrowserChat() {
    closeSheet();
    if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
    if (typeof window.onNav === 'function') window.onNav({ id: 'new' });
    window.__yanbanBrowserPreselect = true;
    await new Promise((resolve) => setTimeout(resolve, 120));
    const input = document.querySelector('#homeComposerWrap textarea') || document.querySelector('#dockComposerWrap textarea');
    if (input) {
      input.value = '用浏览器帮我查一下：';
      input.dispatchEvent(new Event('input', { bubbles: true }));
      input.focus();
      try { input.setSelectionRange(input.value.length, input.value.length); } catch (_) {}
    }
    browserPreselectChip();
    toast('已新建对话并预选浏览器工具');
  }

  async function runExtensionTrial(browser) {
    try {
      const result = await invoke('extension_try', { browser });
      if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
      if (result.snapshot && result.snapshot.current_task_id && window.YanbanChat && window.YanbanChat.openTaskById) {
        await window.YanbanChat.openTaskById(result.snapshot.current_task_id);
      }
      toast((result.browser_name || browser) + ' 扩展已读取当前页面标题：' + result.title);
    } catch (error) { toast(String(error)); }
  }

  function bindExtButtons(root) {
    $$('[data-ext-install]', root).forEach((button) => {
      button.onclick = () => openInstallSheet(button.dataset.extInstall);
    });
    $$('[data-ext-try]', root).forEach((button) => {
      button.onclick = () => runExtensionTrial(button.dataset.extTry);
    });
    const help = $('[data-ext-help]', root);
    if (help) help.onclick = openInstallHelp;
    const menu = $('[data-browser-menu]', root);
    if (menu) menu.onclick = openBrowserMenu;
    const chat = $('[data-browser-chat]', root);
    if (chat) chat.onclick = startBrowserChat;
  }

  function openBrowserMenu() {
    const prefs = currentPrefs();
    const on = prefs.browser_plugin !== false;
    openSheet({
      title: '浏览器插件',
      sub: '插件开关只控制智能体能否使用浏览器工具；关闭后右侧浏览器面板仍可由主人手动使用。',
      body: '<div class="t19-list">' +
        '<button class="t19-list-row" data-bm="toggle"><div class="t19-list-main"><b>' + (on ? '停用浏览器插件' : '启用浏览器插件') + '</b><span>当前状态：' + (on ? '已启用' : '已停用') + '，立即生效并写入偏好</span></div></button>' +
        '<button class="t19-list-row" data-bm="status"><div class="t19-list-main"><b>查看扩展状态</b><span>本机扩展桥端口、心跳与每个浏览器的真实状态</span></div></button>' +
        '<button class="t19-list-row" data-bm="restart"><div class="t19-list-main"><b>重启浏览器桥</b><span>断开当前心跳连接并重新监听本机桥，扩展会自动重连</span></div></button>' +
        '<button class="t19-list-row" data-bm="log"><div class="t19-list-main"><b>打开日志</b><span>打开本机扩展桥日志文件，排查安装与心跳问题</span></div></button>' +
        '<button class="t19-list-row" data-bm="open"><div class="t19-list-main"><b>打开内置浏览器</b><span>右侧面板主人可随时手动浏览，插件关闭也可用</span></div></button>' +
        '<button class="t19-list-row" data-bm="help"><div class="t19-list-main"><b>安装帮助</b><span>Chrome / Edge / QQ 扩展安装步骤与排障</span></div></button></div>',
      actions: [{ label: '关闭' }],
      onOpen: (body) => {
        body.querySelectorAll('[data-bm]').forEach((button) => {
          button.onclick = async () => {
            const action = button.dataset.bm;
            if (action === 'toggle') {
              const sw = document.querySelector('#settingsMain .wb-switch[data-wb-toggle="browserPlugin"]');
              if (sw) sw.click();
              closeSheet();
              toast(on ? '浏览器插件已停用' : '浏览器插件已启用');
            } else if (action === 'status') { closeSheet(); await openExtensionStatus(); }
            else if (action === 'restart') {
              try {
                const status = await invoke('extension_restart');
                await refreshExt(document);
                toast('浏览器桥已重启，端口 ' + (status.port || '') + '；扩展会自动重连');
              } catch (error) { toast(String(error)); }
            } else if (action === 'log') {
              try { const result = await invoke('extension_open_log'); toast('已打开扩展桥日志：' + result.path); }
              catch (error) { toast(String(error)); }
            } else if (action === 'open') {
              closeSheet();
              if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
              if (window.__yanbanBrowserPanel && window.__yanbanBrowserPanel.open) window.__yanbanBrowserPanel.open();
            } else if (action === 'help') { closeSheet(); openInstallHelp(); }
          };
        });
      }
    });
  }

  function browserHtml() {
    return '<div class="wb-pers browser-page">' +
      '<div class="wb-card">' +
      wbRowHtml('浏览器插件', '安装后即可操作内置浏览器；操作 Chrome、Edge 等外部浏览器需再装对应扩展程序',
        '<button class="wb-icon-btn" data-browser-menu aria-label="浏览器插件更多操作" title="更多操作">' +
        icon('<circle cx="5" cy="12" r="1.6" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.6" fill="currentColor" stroke="none"/><circle cx="19" cy="12" r="1.6" fill="currentColor" stroke="none"/>', 20) + '</button>' +
        '<button class="wb-icon-btn" data-browser-chat aria-label="在对话中使用浏览器" title="在对话中使用">' +
        icon('<path d="M21 11.5a8.5 8.5 0 0 1-8.5 8.5c-1.5 0-2.9-.4-4.1-1L3 20l1.1-5.2A8.5 8.5 0 1 1 21 11.5Z"/>', 19) + '</button>' +
        wbSwitchHtml('browserPlugin', '浏览器插件')) +
      wbRowHtml('恢复上次标签', '重启研伴后恢复上次打开的浏览器标签页（默认开启）。', wbSwitchHtml('browserRestoreTabs', '恢复上次标签')) +
      '</div>' +
      '<div><div class="wb-cap-row"><div class="wb-cap">连接外部浏览器</div>' +
      '<button class="wb-cap-link" data-ext-help>安装遇到问题？</button></div>' +
      '<div class="wb-card" id="extRows">' + extRowsHtml() + '</div>' +
      '<div id="extInstallInfo"></div></div></div>';
  }

  function initBrowser(root) {
    bindExtButtons(root);
    refreshExt(root);
    startExtPolling();
    if (!window.__task7ExtListening) {
      window.__task7ExtListening = true;
      tauri.event.listen('yanban://browser/extension', (event) => {
        extState = event.payload || extState;
        const host = $('#extRows');
        if (host) host.innerHTML = extRowsHtml();
        bindExtButtons(document);
      }).catch(() => {});
    }
  }

  function deviceRowsHtml() {
    const data = deviceState;
    if (!data) return '<div class="wb-desc">读取中…</div>';
    const rows = [];
    rows.push(deviceRowHtml(data.local));
    (data.devices || []).forEach((device) => rows.push(deviceRowHtml(device)));
    if (!rows.length) rows.push('<div class="wb-desc">暂无已配对设备</div>');
    return rows.join('');
  }

  function deviceRowHtml(device) {
    if (!device) return '';
    const isLocal = device.local === true;
    const paired = device.paired_at_ms ? new Date(device.paired_at_ms).toLocaleString() : '';
    const seen = device.last_seen_ms ? new Date(device.last_seen_ms).toLocaleString() : '';
    const desc = [device.kind_label || device.kind, device.platform, paired ? '配对于 ' + paired : '', seen ? '最近活动 ' + seen : '']
      .filter(Boolean).join(' · ');
    const action = device.can_disconnect
      ? '<button class="wb-btn-outline" data-device-disconnect="' + escHtml(device.id) + '">断开</button>'
      : '<span class="wb-desc">当前设备</span>';
    return '<div class="wb-row" data-device-row="' + escHtml(device.id) + '"><div><div class="wb-label">' +
      escHtml(device.name || '未命名设备') + (isLocal ? ' <span class="ext-installed">本机</span>' : '') +
      '</div><div class="wb-desc">' + escHtml(desc) + '</div></div><div class="wb-ctrl">' + action + '</div></div>';
  }

  function renderPairing(root) {
    const val = $('#devPairVal', root);
    const meta = $('#devPairMeta', root);
    const qr = $('.dev-qr-bar .pair-qr', root);
    if (!val || !meta) return;
    if (!pairCode) {
      val.textContent = '------';
      meta.textContent = '手机版即将推出：手机端暂未开放，当前扫码还连不上；服务器设备仍可用配对码连接。';
      return;
    }
    val.textContent = pairCode;
    if (qr && typeof setPairQr === 'function') setPairQr(qr, pairCode, pairQr);
    const left = pairExpires - Date.now();
    meta.textContent = left > 0
      ? '手机版即将推出：手机端暂未开放，当前扫码还连不上；服务器设备仍可用下方配对码连接 · ' + Math.ceil(left / 1000) + ' 秒后刷新'
      : '二维码已过期，请点「刷新二维码」重新生成。';
  }

  async function regenPairing(root) {
    const meta = $('#devPairMeta', root);
    try {
      const result = await invoke('device_pairing_begin', { relay: null });
      pairCode = result.code;
      pairQr = result.qr;
      pairExpires = result.expires_ms;
      renderPairing(root);
    } catch (error) {
      pairCode = null;
      if (meta) meta.textContent = String(error);
    }
  }

  async function refreshDevices(root) {
    try {
      deviceState = await invoke('device_list');
      const list = $('#devList', root || document);
      if (list) list.innerHTML = deviceRowsHtml();
      if (list) bindDeviceButtons(root || document);
      const versionNode = $('[data-remote-version]', root || document);
      if (versionNode && deviceState && deviceState.remote_plugin_version) {
        versionNode.textContent = 'V' + deviceState.remote_plugin_version;
        versionNode.dataset.remoteVersion = deviceState.remote_plugin_version;
      }
    } catch (error) {
      const list = $('#devList', root || document);
      if (list) list.innerHTML = '<div class="wb-desc">读取设备列表失败：' + escHtml(String(error)) + '</div>';
    }
  }

  function bindDeviceButtons(root) {
    $$('[data-device-disconnect]', root).forEach((button) => {
      button.onclick = async () => {
        try {
          deviceState = await invoke('device_disconnect', { id: button.dataset.deviceDisconnect });
          const list = $('#devList', root);
          if (list) { list.innerHTML = deviceRowsHtml(); bindDeviceButtons(root); }
          toast('设备已断开，凭据已撤销');
        } catch (error) { toast(String(error)); }
      };
    });
  }

  // 设备配对二维码（权威后端生成 data URI；无图片时前端用同一算法兜底绘制）
  
function qrGfMul(x,y){
 var z=0;
 for(var i=7;i>=0;i--){
  z=(z<<1)^((z>>>7)*0x11D);
  if(((y>>>i)&1)!==0)z^=x;
 }
 return z&0xFF;
}
function qrRsDivisor(deg){
 var result=[],i,j,root=1;
 for(i=0;i<deg;i++)result.push(0);
 result[deg-1]=1;
 for(i=0;i<deg;i++){
  for(j=0;j<result.length;j++){
   result[j]=qrGfMul(result[j],root);
   if(j+1<result.length)result[j]^=result[j+1];
  }
  root=qrGfMul(root,0x02);
 }
 return result;
}
function qrRsRemainder(data,divisor){
 var result=divisor.map(function(){return 0});
 data.forEach(function(b){
  var factor=b^result.shift();
  result.push(0);
  divisor.forEach(function(coef,i){result[i]^=qrGfMul(coef,factor)});
 });
 return result;
}
function qrMatrix(text){
 var size=25,dataCw=22,ecCw=22,i,j;
 var bits=[];
 function pushBits(val,len){for(var k=len-1;k>=0;k--)bits.push((val>>>k)&1)}
 pushBits(0x4,4);pushBits(text.length,8);
 for(i=0;i<text.length;i++)pushBits(text.charCodeAt(i)&0xFF,8);
 var cap=dataCw*8;
 pushBits(0,Math.min(4,cap-bits.length));
 while(bits.length%8)bits.push(0);
 for(i=0;bits.length<cap;i++)pushBits(i%2?0x11:0xEC,8);
 var data=[];
 for(i=0;i<bits.length;i+=8){
  var b=0;for(j=0;j<8;j++)b=(b<<1)|bits[i+j];
  data.push(b);
 }
 var all=data.concat(qrRsRemainder(data,qrRsDivisor(ecCw)));
 var allBits=[];
 all.forEach(function(b){for(var k=7;k>=0;k--)allBits.push((b>>>k)&1)});
 for(i=0;i<7;i++)allBits.push(0);
 var mod=[],fn=[];
 for(i=0;i<size;i++){mod.push(new Array(size).fill(0));fn.push(new Array(size).fill(false))}
 function setFn(x,y,v){
  if(x>=0&&x<size&&y>=0&&y<size){mod[y][x]=v?1:0;fn[y][x]=true}
 }
 for(i=0;i<size;i++){setFn(6,i,i%2===0);setFn(i,6,i%2===0)}
 [[3,3],[size-4,3],[3,size-4]].forEach(function(c){
  for(var dy=-4;dy<=4;dy++)for(var dx=-4;dx<=4;dx++){
   var dist=Math.max(Math.abs(dx),Math.abs(dy));
   setFn(c[0]+dx,c[1]+dy,dist!==2&&dist!==4);
  }
 });
 for(var dy=-2;dy<=2;dy++)for(var dx=-2;dx<=2;dx++)
  setFn(18+dx,18+dy,Math.max(Math.abs(dx),Math.abs(dy))!==1);
 var fmtData=(3<<3)|0,rem=fmtData;
 for(i=0;i<10;i++)rem=(rem<<1)^((rem>>>9)*0x537);
 var fmt=((fmtData<<10)|rem)^0x5412;
 function fmtBit(k){return ((fmt>>>k)&1)!==0}
 for(i=0;i<=5;i++)setFn(8,i,fmtBit(i));
 setFn(8,7,fmtBit(6));setFn(8,8,fmtBit(7));setFn(7,8,fmtBit(8));
 for(i=9;i<15;i++)setFn(14-i,8,fmtBit(i));
 for(i=0;i<8;i++)setFn(size-1-i,8,fmtBit(i));
 for(i=8;i<15;i++)setFn(8,size-15+i,fmtBit(i));
 setFn(8,size-8,true);
 var idx=0;
 for(var right=size-1;right>=1;right-=2){
  if(right===6)right=5;
  for(var vert=0;vert<size;vert++){
   for(j=0;j<2;j++){
    var x=right-j,upward=((right+1)&2)===0,y=upward?size-1-vert:vert;
    if(!fn[y][x]){
     var bit=idx<allBits.length?allBits[idx]:0;
     if((x+y)%2===0)bit^=1;
     mod[y][x]=bit;idx++;
    }
   }
  }
 }
 return mod;
}
  function pairQrHtml(){
    return '<span class="pair-qr" role="img" aria-label="设备配对二维码"><span class="pair-qr-svg"></span></span>';
  }
  function setPairQr(el,code,image){
    if(!el||!code)return;
    var key=code+'|'+(image?'img':'svg');
    if(el.dataset.code===key)return;
    el.dataset.code=key;
    var box=el.querySelector('.pair-qr-svg');
    if(image&&box){box.innerHTML='<img class="pair-qr-bg" src="'+image+'" alt="">';return;}
    var mod=qrMatrix('YANBAN:'+code),size=mod.length,d='';
    for(var y=0;y<size;y++)for(var x=0;x<size;x++)
     if(mod[y][x])d+='M'+(x+2)+' '+(y+2)+'h1v1h-1z';
    box.innerHTML='<svg viewBox="0 0 '+(size+4)+' '+(size+4)+'" aria-hidden="true"><rect width="'+(size+4)+'" height="'+(size+4)+'" fill="#fff"/><path d="'+d+'" fill="#1F1F1F"/></svg>';
  }
  function devicesHtml() {
    return '<div class="wb-pers devices-page">' +
      '<div class="wb-card">' +
      wbRowHtml('设备连接 <span class="wb-beta">即将推出</span>',
        '设备连接功能正在开发中，敬请期待。推出后可用手机连接这台电脑，同步查看任务、会话与产物；当前版本暂不支持添加设备。', '') +
      '</div></div>';
  }

  function initDevices(root) {
    /* 设备连接尚未推出：不生成配对码、不显示连接状态。 */
  }

  window.__task7 = {
    browserHtml,
    initBrowser,
    devicesHtml,
    initDevices,
    refreshExt,
    refreshDevices
  };
})();
