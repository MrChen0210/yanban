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
    .t19-step{display:flex;gap:11px;padding:11px 0;border-top:1px solid var(--border)}
    .t19-step:first-child{border-top:none;padding-top:2px}
    .t19-step-no{width:24px;height:24px;flex:0 0 24px;border-radius:50%;background:var(--pill);color:var(--sub);display:flex;align-items:center;justify-content:center;font-size:12.5px;font-weight:600;margin-top:1px}
    .t19-step.on .t19-step-no{background:var(--primary);color:var(--on-primary)}
    .t19-step.done .t19-step-no{background:#14C38E;color:#fff}
    .t19-step-main{flex:1;min-width:0}
    .t19-step-main b{display:block;font-size:14px;font-weight:600;color:var(--ink);line-height:1.5}
    .t19-step-main p{margin:3px 0 0;font-size:13px;line-height:1.65;color:var(--sub)}
    .t19-step-main .t19-install-path{margin-top:8px}
    .t19-step-btns{display:flex;gap:8px;flex-wrap:wrap;margin-top:9px}
    .t19-step-btn{height:34px;padding:0 14px;border-radius:8px;background:var(--pill);color:var(--ink);font-size:13px}
    .t19-step-btn:hover{background:var(--hover)}
    .t19-step-btn.primary{background:var(--primary);color:var(--on-primary);font-weight:500}
    .t19-wait{display:flex;align-items:center;gap:8px;font-size:13px;color:var(--sub);margin-top:6px}
    .t19-wait-dot{width:8px;height:8px;border-radius:50%;background:#E8A33D;animation:t19Pulse 1.1s ease-in-out infinite}
    @keyframes t19Pulse{0%,100%{opacity:.35}50%{opacity:1}}
    .t19-warn{background:var(--input);border-radius:10px;padding:10px 12px;font-size:13px;line-height:1.65;color:var(--ink);margin-top:10px}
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
        ? '<button class="wb-btn-dark btn btn-primary" data-ext-try="' + id + '"' + disabled + '>立即试用</button>'
        : '<button class="wb-btn-outline btn btn-secondary" data-ext-install="' + id + '"' + disabled + '>安装 ' + icon('<path d="M7 17 17 7M9 7h8v8"/>', 14) + '</button>';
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

  const EXT_GUIDE = {
    chrome: { name: 'Chrome', url: 'chrome://extensions/', dev: '打开扩展管理页右上角的「开发者模式」开关', load: '点左上角「加载已解压的扩展程序」' },
    edge: { name: 'Edge', url: 'edge://extensions/', dev: '打开扩展管理页左侧的「开发人员模式」开关', load: '点「加载解压缩的扩展」' },
    qq: { name: 'QQ 浏览器', url: 'qqbrowser://extensions/', dev: '打开扩展管理页的「开发者模式」开关', load: '点「加载已解压的扩展程序」' }
  };
  let extGuideTimer = null;
  function stopExtGuidePolling() { if (extGuideTimer) { clearInterval(extGuideTimer); extGuideTimer = null; } }

  function copyText(text, done) {
    if (navigator.clipboard) navigator.clipboard.writeText(text).then(() => toast(done)).catch(() => toast(text));
    else toast(text);
  }

  async function openInstallSheet(browser) {
    const guide = EXT_GUIDE[browser] || EXT_GUIDE.chrome;
    stopExtGuidePolling();
    let info = null;
    let opened = null;
    let connected = false;
    let waitSeconds = 0;
    const body = openSheet({
      title: '安装 ' + guide.name + ' 研伴扩展',
      sub: '一共三步，装好后这里会自动显示已安装，不用回来刷新。',
      body: '<div class="wb-desc">正在准备扩展包…</div>',
      actions: [{ label: '先不装了', onClick: stopExtGuidePolling }]
    });

    function stepHtml(no, state, title, inner) {
      return '<div class="t19-step ' + state + '"><span class="t19-step-no">' + (state === 'done' ? '✓' : no) + '</span>' +
        '<div class="t19-step-main"><b>' + title + '</b>' + inner + '</div></div>';
    }
    function render() {
      if (!document.body.contains(body)) { stopExtGuidePolling(); return; }
      if (!info) return;
      const path = info.path || '';
      let html = stepHtml(1, 'done', '扩展包已准备到本机',
        '<p>下一步在浏览器里选中这个文件夹（第 3 步用），先不用打开它。</p>' +
        '<div class="t19-install-path">' + escHtml(path) + '</div>' +
        '<div class="t19-step-btns"><button class="t19-step-btn btn btn-secondary" data-guide="copy-path">复制这个路径</button></div>');
      if (info.source_available === false) {
        html += '<div class="t19-warn">提醒：扩展源码目录不可用，这个路径里可能没有完整文件。如果第 3 步加载时报错，说明这版安装包没带上扩展，请更新研伴后再试，或先用内置浏览器。</div>';
      }
      html += stepHtml(2, opened === true ? 'done' : 'on', '打开 ' + guide.name + ' 的扩展管理页',
        opened === true
          ? '<p>已经帮你打开了，切到 ' + guide.name + ' 窗口继续第 3 步。</p><div class="t19-step-btns"><button class="t19-step-btn btn btn-secondary" data-guide="open-page">没看到？再打开一次</button></div>'
          : opened === false
            ? '<p>没能自动打开（可能没找到 ' + guide.name + '，或它被系统拦下了）。请自己打开 ' + guide.name + '，在地址栏输入下面这串地址回车：</p>' +
              '<div class="t19-install-path">' + escHtml(guide.url) + '</div>' +
              '<div class="t19-step-btns"><button class="t19-step-btn primary btn btn-primary" data-guide="open-page">再试一次自动打开</button><button class="t19-step-btn btn btn-secondary" data-guide="copy-url">复制地址</button></div>'
            : '<p>点下面按钮，研伴会打开 ' + guide.name + ' 的扩展管理页，然后你切过去操作。</p>' +
              '<div class="t19-step-btns"><button class="t19-step-btn primary btn btn-primary" data-guide="open-page">打开扩展管理页</button></div>');
      html += stepHtml(3, connected ? 'done' : (opened === null ? '' : 'on'), '在扩展管理页里加载',
        '<p>' + guide.dev + '；然后' + guide.load + '，在弹出的文件夹选择框里选中第 1 步那个文件夹（可以把复制好的路径粘贴到选择框的路径栏）。列表里出现「研伴」扩展就装上了。</p>');
      if (connected) {
        html += '<div class="t19-warn">已收到扩展心跳，安装成功。可以关掉这个窗口，回到列表点「立即试用」。</div>';
      } else if (opened !== null) {
        html += '<div class="t19-wait"><span class="t19-wait-dot"></span><span>正在等扩展连上来…装好后这里会自动变成已安装（已等 ' + waitSeconds + ' 秒）</span></div>';
        if (waitSeconds >= 90) {
          html += '<div class="t19-warn">等了这么久还没连上，逐项检查：① ' + guide.name + ' 是否开着、扩展列表里有没有「研伴」且开关打开；② 第 3 步选的文件夹对不对（要选第 1 步的路径本身）；③ 公司/学校电脑可能被策略禁止装扩展，这种情况装不了，只能用内置浏览器；④ 防火墙是否拦了本机连接。改完不用重来，扩展连上后这里会自动更新。</div>' +
            '<div class="t19-step-btns"><button class="t19-step-btn btn btn-secondary" data-guide="open-page">重新打开扩展管理页</button><button class="t19-step-btn btn btn-secondary" data-guide="log">打开日志排查</button></div>';
        }
      }
      body.innerHTML = html;
      $$('[data-guide]', body).forEach((button) => {
        button.onclick = async () => {
          const act = button.dataset.guide;
          if (act === 'copy-path') copyText(path, '已复制扩展包路径');
          else if (act === 'copy-url') copyText(guide.url, '已复制扩展管理页地址');
          else if (act === 'log') { try { const r = await invoke('extension_open_log'); toast('已打开扩展日志：' + r.path); } catch (error) { toast(String(error)); } }
          else if (act === 'open-page') {
            button.disabled = true;
            try {
              const result = await invoke('extension_install', { browser });
              info = result;
              opened = result.opened === true;
              if (!opened) toast('没能自动打开 ' + guide.name + '，请按第 2 步手动打开');
            } catch (error) { opened = false; toast('打开失败：' + String(error)); }
            render();
          }
        };
      });
    }

    try {
      info = await invoke('extension_prepare');
    } catch (error) {
      body.innerHTML = '<div class="t19-warn">扩展包准备失败：' + escHtml(String(error)) + '<br>这一步没完成就装不了。可以先用内置浏览器（右侧面板），或重启研伴后再试一次安装。</div>';
      return;
    }
    render();
    refreshExt(document);
    extGuideTimer = setInterval(async () => {
      if (!document.body.contains(body) || !$('#t19SheetOverlay') || !$('#t19SheetOverlay').classList.contains('open')) { stopExtGuidePolling(); return; }
      waitSeconds += 2;
      try {
        const status = await invoke('extension_status');
        extState = status;
        const row = (status.rows || []).find((item) => item.id === browser);
        if (row && row.connected && !connected) {
          connected = true;
          stopExtGuidePolling();
          toast(guide.name + ' 扩展已安装并连上');
          refreshExt(document);
        }
      } catch (_) { }
      render();
    }, 2000);
  }

  function openInstallHelp() {
    openSheet({
      title: '安装帮助',
      sub: '连接外部浏览器需要装对应扩展，装好后研伴才能读取当前标签页标题。',
      body: '<div class="wb-desc" style="line-height:1.85">点对应浏览器右侧的「安装」，会打开分步引导：先把扩展包准备到本机，再打开浏览器扩展管理页，你打开开发者模式、加载第 1 步的文件夹即可。装好后引导页和列表都会自动显示已安装。\n\n装不上时先检查：浏览器版本是否过旧、是否被企业策略禁止装扩展（这种装不了，只能用内置浏览器）、防火墙是否拦了本机连接。</div>' +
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
      sub: '插件开关只控制智能体能否使用浏览器工具；关闭后右侧浏览器面板仍可由你手动使用。',
      body: '<div class="t19-list">' +
        '<button class="t19-list-row" data-bm="toggle"><div class="t19-list-main"><b>' + (on ? '停用浏览器插件' : '启用浏览器插件') + '</b><span>当前状态：' + (on ? '已启用' : '已停用') + '，立即生效并写入偏好</span></div></button>' +
        '<button class="t19-list-row" data-bm="status"><div class="t19-list-main"><b>查看扩展状态</b><span>本机扩展桥端口、心跳与每个浏览器的真实状态</span></div></button>' +
        '<button class="t19-list-row" data-bm="restart"><div class="t19-list-main"><b>重启浏览器桥</b><span>断开当前心跳连接并重新监听本机桥，扩展会自动重连</span></div></button>' +
        '<button class="t19-list-row" data-bm="log"><div class="t19-list-main"><b>打开日志</b><span>打开本机扩展桥日志文件，排查安装与心跳问题</span></div></button>' +
        '<button class="t19-list-row" data-bm="open"><div class="t19-list-main"><b>打开内置浏览器</b><span>右侧面板你可随时手动浏览，插件关闭也可用</span></div></button>' +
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
      ? '<button class="wb-btn-outline btn btn-secondary" data-device-disconnect="' + escHtml(device.id) + '">断开</button>'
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
      wbRowHtml('微信小程序「研伴AI助手」',
        '手机功能用微信小程序实现：微信扫码打开小程序，登录与桌面相同的研伴账号，即可同步查看项目、对话、产物，并从手机派任务给这台电脑执行。',
        '<button class="wb-btn-outline btn btn-secondary" id="devMiniQrBtn">显示小程序码</button>') +
      '<div id="devMiniQr" class="asst-note" hidden></div>' +
      wbRowHtml('打开指引', '也可以在微信里搜索「研伴AI助手」打开小程序；登录同一账号后自动同步，无需再配对。', '') +
      '</div>' +
      '<div class="wb-card"><div class="wb-cap">连接状态</div><div id="devSyncStatus"><div class="asst-note">正在读取手机伴侣同步状态…</div></div></div>' +
      '</div>';
  }

  function initDevices(root) {
    var btn = root.querySelector('#devMiniQrBtn');
    if (btn) btn.onclick = async function () {
      var box = root.querySelector('#devMiniQr');
      btn.disabled = true;
      try {
        var r = await invoke('auth_login_wechat_start');
        var img = r && (r.qr_image || r.qrImage || r.image);
        box.hidden = false;
        box.innerHTML = img
          ? '<img src="' + img + '" alt="研伴AI助手小程序码" style="width:180px;height:180px"><div>微信扫码打开「研伴AI助手」，登录同一账号即可同步。</div>'
          : '小程序码生成失败，请在微信里搜索「研伴AI助手」打开。';
      } catch (e) {
        box.hidden = false;
        box.textContent = '小程序码生成失败（' + String(e) + '），请在微信里搜索「研伴AI助手」打开。';
      } finally { btn.disabled = false; }
    };
    (async function () {
      var box = root.querySelector('#devSyncStatus');
      if (!box) return;
      try {
        var st = await invoke('mobile_sync_status');
        var sess = null;
        try { sess = await invoke('auth_session'); } catch (e) {}
        var logged = st && st.logged_in;
        var when = st && st.last_sync_ms ? new Date(st.last_sync_ms).toLocaleString() : '尚未同步';
        var account = sess && (sess.nickname || sess.account || sess.email) ? String(sess.nickname || sess.account || sess.email) : '';
        box.innerHTML =
          '<div class="asst-status">账号状态：' + (logged ? ('已登录' + (account ? '（' + account + '）' : '')) : '未登录（登录后手机小程序才能同步）') + '</div>' +
          '<div class="asst-status">手机伴侣同步：' + (st && st.syncing ? '同步中…' : ('上次同步 ' + when)) + ' · 已同步条目 ' + ((st && st.synced_items) || 0) + '</div>' +
          (st && st.last_task_note ? '<div class="asst-note">最近手机任务：' + st.last_task_note + '</div>' : '') +
          (st && st.last_error ? '<div class="asst-note">同步提示：' + st.last_error + '</div>' : '') +
          '<div class="asst-note">已连接设备以同一账号为准：桌面与小程序登录同一账号即互通，手机派的任务由这台电脑执行。</div>';
      } catch (e) {
        box.innerHTML = '<div class="asst-note">同步状态读取失败：' + String(e) + '</div>';
      }
    })();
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
