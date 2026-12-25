// Task 15: tray/close behaviour, real update indicator + What's New and B35
// about/help/diagnostics. Rendering and IPC only; the Rust side owns state.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const escape = (value) => String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));

  let lastStatus = null;
  let version = '';
  const notifiedErrors = new Set();
  let pendingWhatsNew = null;

  function friendlyError(status) {
    if (!status) return '未知错误';
    if (status.error_kind === 'network') return '网络连接失败（断网或代理不可用）';
    if (status.error_kind === 'manifest_missing') return '更新信息缺失，请稍后再试';
    if (status.error_kind === 'checksum_missing') return '安装包完整性校验信息缺失';
    if (status.error_kind === 'checksum_mismatch') return '安装包校验失败，已拒绝安装';
    if (status.error_kind === 'manifest_invalid') return '更新信息格式错误';
    return status.error || '检查失败';
  }

  function notifyUpdateError(status) {
    if (!status || !status.error) return;
    if (status.phase === 'pending_restart' && status.error_kind === 'install_failed') {
      const key = 'install|' + status.error;
      if (notifiedErrors.has(key)) return;
      notifiedErrors.add(key);
      toast(status.error);
      return;
    }
    if (status.phase !== 'failed') return;
    const key = (status.error_kind || '') + '|' + status.error;
    if (notifiedErrors.has(key)) return;
    notifiedErrors.add(key);
    toast('检查更新失败：' + friendlyError(status));
  }

  /* ---------- real update indicator ---------- */
  const oldButton = $('#updateBtn');
  let button = oldButton;
  if (oldButton) {
    button = oldButton.cloneNode(true);
    oldButton.replaceWith(button);
  }
  const ico = button ? button.querySelector('#updateIco') : null;
  const pct = button ? button.querySelector('#updatePct') : null;
  const dot = button ? button.querySelector('#updateDot') : null;
  const tip = button ? button.querySelector('#updateTip') : null;
  const ICON_UP = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 13V3.5"/><path d="m7.5 8 4.5-4.5L16.5 8"/><path d="M4 16.5v2A2.5 2.5 0 0 0 6.5 21h11A2.5 2.5 0 0 0 20 18.5v-2"/></svg>';
  const ICON_RESTART = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>';
  const RING_C = 2 * Math.PI * 8;
  function ringSvg() {
    return '<svg width="20" height="20" viewBox="0 0 20 20" fill="none" aria-hidden="true">' +
      '<circle cx="10" cy="10" r="8" stroke="var(--border-strong)" stroke-width="2.5"/>' +
      '<circle id="updateRing" cx="10" cy="10" r="8" stroke="#2F6BFF" stroke-width="2.5" stroke-linecap="round" stroke-dasharray="' + RING_C.toFixed(2) + '" stroke-dashoffset="' + RING_C.toFixed(2) + '" transform="rotate(-90 10 10)"/></svg>';
  }
  function setTip(text) {
    if (tip) tip.textContent = text;
    if (button) button.setAttribute('aria-label', text.replace(/\n/g, '，'));
  }
  // 当前下载速度：用相邻两次状态轮询的已下载字节差估算，指数平滑避免跳动。
  let speedSample = null; // { downloaded, at }
  let speedBps = 0;
  function formatSpeed(bps) {
    if (!bps || bps < 1) return '';
    if (bps < 1024) return Math.round(bps) + ' B/s';
    if (bps < 1024 * 1024) return (bps / 1024).toFixed(bps < 10 * 1024 ? 1 : 0) + ' KB/s';
    return (bps / 1024 / 1024).toFixed(1) + ' MB/s';
  }
  function downloadSpeed(status) {
    const now = Date.now();
    const downloaded = status.downloaded || 0;
    if (speedSample && downloaded >= speedSample.downloaded && now > speedSample.at) {
      const instant = (downloaded - speedSample.downloaded) * 1000 / (now - speedSample.at);
      speedBps = speedBps ? speedBps * 0.6 + instant * 0.4 : instant;
    }
    speedSample = { downloaded, at: now };
    return formatSpeed(speedBps);
  }
  function resetSpeed() { speedSample = null; speedBps = 0; }
  function showButton() {
    if (!button) return;
    button.classList.add('show');
    button.removeAttribute('aria-hidden');
    button.tabIndex = 0;
  }
  function hideButton() {
    if (!button) return;
    button.classList.remove('show', 'tip-open');
    button.setAttribute('aria-hidden', 'true');
    button.tabIndex = -1;
    // 清掉旧进度文字，防止下次显示时闪出上一轮的百分比/速度
    if (pct) { pct.hidden = true; pct.textContent = ''; }
  }
  function renderUpdate(status) {
    lastStatus = status || lastStatus;
    if (!status) { hideButton(); return; }
    const phase = status.phase || '';
    const available = status.available_version || '';
    if (['idle', 'latest', 'complete'].includes(phase)) { hideButton(); return; }
    const relevant = available || ['available', 'downloading', 'verifying', 'pending_restart', 'pending_system', 'installing'].includes(phase);
    if (!relevant) { hideButton(); return; }
    showButton();
    if (dot) dot.hidden = phase !== 'available';
    if (button) button.classList.toggle('ready', phase === 'pending_restart' || phase === 'pending_system');
    if (phase === 'downloading' || phase === 'verifying') {
      // 校验中 = 已下载完，常驻进度直接 100%，不许卡在下载末尾的 99%
      const percent = phase === 'verifying' ? 100
        : status.total ? Math.max(0, Math.min(100, Math.floor((status.downloaded || 0) / Math.max(1, status.total) * 100))) : 0;
      if (ico) ico.innerHTML = ringSvg();
      const ring = ico ? ico.querySelector('#updateRing') : null;
      if (ring) ring.style.strokeDashoffset = (RING_C * (1 - percent / 100)).toFixed(2);
      if (phase === 'verifying') {
        resetSpeed();
        if (pct) { pct.hidden = false; pct.textContent = '100%'; }
        setTip('下载完成，正在校验更新…');
      } else {
        const speed = downloadSpeed(status);
        // 常驻只显示进度；速度只进悬停/点击的黑框第二行（主人 2026-12-24 定）
        if (pct) { pct.hidden = false; pct.textContent = percent + '%'; }
        setTip('正在下载 ' + available + ' · ' + percent + '%\n' + (speed || '测速中'));
      }
      return;
    }
    resetSpeed();
    // 完成/待重启：常驻只留绿色重启图标，百分比与速度一律收起并清空文字，
    // 不许残留下载末尾的 99% / 速度（黑框里只说待重启）。
    if (button) button.classList.remove('tip-open');
    if (pct) { pct.hidden = true; pct.textContent = ''; }
    if (phase === 'pending_restart' || phase === 'pending_system') {
      if (ico) ico.innerHTML = ICON_RESTART;
      setTip(status.error ? status.error : '下载完成，点击重启更新');
      return;
    }
    if (ico) ico.innerHTML = phase === 'installing' ? ICON_RESTART : ICON_UP;
    if (phase === 'available') setTip('发现 ' + available + ' 版本，点击升级');
    else if (phase === 'installing') setTip('正在重启更新…');
    else if (phase === 'failed') setTip(status.error ? '更新失败：' + status.error : '更新失败，点击重试');
    else setTip('正在准备 ' + available);
  }
  async function activateUpdate(event) {
    if (event) { event.stopPropagation(); event.preventDefault(); }
    // 下载/校验中点击只开关黑框（进度+速度），不触发下载/重启
    if (button && lastStatus && (lastStatus.phase === 'downloading' || lastStatus.phase === 'verifying')) {
      button.classList.toggle('tip-open');
      return;
    }
    if (typeof window.closeSettings === 'function') window.closeSettings();
    if (typeof closeSettings === 'function') closeSettings();
    if (typeof closeUsagePanel === 'function') closeUsagePanel();
    try {
      let status = await invoke('update_status');
      if (status.phase === 'available' || (status.phase === 'failed' && status.available_version)) {
        status = await invoke('download_update');
        renderUpdate(status);
      } else if (status.phase === 'pending_restart' || status.phase === 'pending_system') {
        const overlay = $('#restartOverlay');
        if (overlay) { overlay.classList.add('show'); overlay.removeAttribute('aria-hidden'); }
        try {
          await invoke('install_update');
        } catch (error) {
          if (overlay) { overlay.classList.remove('show'); overlay.setAttribute('aria-hidden', 'true'); }
          throw error;
        }
      }
    } catch (error) {
      toast(String(error));
    }
  }
  if (button) {
    document.addEventListener('click', (event) => {
      if (!button.contains(event.target)) button.classList.remove('tip-open');
    });
    button.addEventListener('mouseleave', () => button.classList.remove('tip-open'));
    button.addEventListener('click', activateUpdate);
    button.addEventListener('keydown', (event) => {
      if (event.key === 'Enter' || event.key === ' ') activateUpdate(event);
    });
  }

  /* ---------- What's New dialog ---------- */
  const cl = $('#changelogOverlay');
  function noteHtml(item) {
    const text = escape(item);
    const match = text.match(/^\*\*(.+?)\*\*[：:]\s*(.*)$/);
    return match ? '<b>' + match[1] + '</b>：' + match[2] : text;
  }
  function fillSection(selector, items) {
    const section = cl ? cl.querySelector(selector) : null;
    if (!section) return;
    const list = section.querySelector('.cl-list');
    if (!items || !items.length) { section.hidden = true; return; }
    section.hidden = false;
    if (list) list.innerHTML = items.map((item) => '<li>' + noteHtml(item) + '</li>').join('');
  }
  function formatDate(value) {
    const text = String(value || '');
    const match = text.match(/^(\d{4})-(\d{2})-(\d{2})/);
    if (match) return Number(match[1]) + ' 年 ' + Number(match[2]) + ' 月 ' + Number(match[3]) + ' 日';
    return text || '刚刚更新';
  }
  function showWhatsNew(payload) {
    if (!cl || !payload) return;
    pendingWhatsNew = payload;
    const title = $('#clTitle');
    if (title) title.textContent = '研伴已更新到 ' + payload.version;
    const date = cl.querySelector('.cl-date');
    if (date) date.textContent = formatDate(payload.published_at);
    const notes = payload.notes || {};
    fillSection('.cl-section.new', notes.new);
    fillSection('.cl-section.opt', notes.improved);
    fillSection('.cl-section.fix', notes.fixed);
    cl.classList.remove('closing');
    cl.classList.add('show');
    cl.removeAttribute('aria-hidden');
    setTimeout(() => { const ok = $('#clOk'); if (ok) ok.focus(); }, 60);
  }
  function closeWhatsNew() {
    if (!cl || !cl.classList.contains('show')) return;
    const done = () => {
      cl.classList.add('closing');
      setTimeout(() => {
        cl.classList.remove('show');
        cl.classList.remove('closing');
        cl.setAttribute('aria-hidden', 'true');
      }, 150);
    };
    // 更新后只弹一次：任何关闭方式都按版本记已看，重启不再弹。
    if (pendingWhatsNew) {
      invoke('whatsnew_dismiss', { version: pendingWhatsNew.version }).then(done).catch(() => done());
    } else {
      done();
    }
  }
  if (cl) {
    $('#clClose').addEventListener('click', closeWhatsNew);
    $('#clOk').addEventListener('click', closeWhatsNew);
    $('#clFull').addEventListener('click', () => {
      if (!pendingWhatsNew || !pendingWhatsNew.full_changelog_url) { toast('完整更新日志地址缺失'); return; }
      invoke('open_external_url', { url: pendingWhatsNew.full_changelog_url }).catch((error) => toast(String(error)));
    });
    cl.addEventListener('click', (event) => { if (event.target === cl) closeWhatsNew(); });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && cl.classList.contains('show')) closeWhatsNew();
    });
  }
  function refreshWhatsNew() {
    return invoke('whatsnew_current').then((payload) => { if (payload) showWhatsNew(payload); }).catch(() => {});
  }

  /* ---------- B35 about / help ---------- */
  function pageHtml(id) {
    const current = lastStatus ? lastStatus.current_version : version;
    if (id === 'about') {
      return '<div class="sm-section"><div class="about-brand"><svg class="leaf" viewBox="0 0 52 52" aria-hidden="true"><use href="#yanban-leaf"/></svg>' +
        '<div><h3 style="margin:0 0 4px">研伴</h3><p class="preferences-description" id="task15AboutVersion">版本 ' + escape(current) + ' · ' + escape(lastStatus ? lastStatus.channel : 'stable') + ' 通道</p></div></div>' +
        '<div class="wb-card">' +
        '<div class="wb-row"><div><div class="wb-label">检查更新</div><div class="wb-desc" id="task15AboutUpdateResult">通过 GitHub 官方通道检查是否有新版本。</div></div>' +
        '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="check-update">检查更新</button></div></div>' +
        '<div class="wb-row"><div><div class="wb-label">更新日志</div><div class="wb-desc">查看当前版本的更新内容，弹窗只在更新后首次打开时出现。</div></div><div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="whatsnew">查看更新日志</button></div></div>' +
        '<div class="wb-row"><div><div class="wb-label">当前版本</div><div class="wb-desc">构建时注入的真实版本号，不写死。</div></div><div class="wb-ctrl"><span class="sm-value">' + escape(current) + '</span></div></div>' +
        '</div></div>' +
        '<div class="sm-section"><div class="wb-cap">帮助与支持</div><div class="wb-card">' +
        '<div class="wb-row"><div><div class="wb-label">帮助中心</div><div class="wb-desc">打开随安装包打包的离线帮助页，覆盖主要功能入口。</div></div><div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="open-help">打开</button></div></div>' +
        '<div class="wb-row"><div><div class="wb-label">联系支持</div><div class="wb-desc">生成诊断包（日志脱敏 + 版本 + 系统信息）并打开反馈渠道，由你确认后发送。</div></div><div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="diagnostics">生成诊断包</button></div></div>' +
        '<div class="wb-desc" id="task15DiagResult"></div>' +
        '</div></div>';
    }
    if (id === 'help') {
      return '<div class="sm-section"><h3>获取帮助</h3>' +
        '<p class="preferences-description">帮助中心为本地打包文档，断网也可查看。遇到问题时先生成诊断包，再通过反馈渠道发送给支持团队。</p>' +
        '<div class="wb-card">' +
        '<div class="wb-row"><div><div class="wb-label">帮助中心</div><div class="wb-desc">对话、项目、插件、定时任务、资料库、设置、托盘与更新说明。</div></div><div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="open-help">打开帮助中心</button></div></div>' +
        '<div class="wb-row"><div><div class="wb-label">联系支持</div><div class="wb-desc">诊断包只在本机生成，不会自动上传；打开反馈页后由你确认发送。</div></div><div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-task15="diagnostics">生成诊断包</button></div></div>' +
        '<div class="wb-desc" id="task15DiagResult"></div>' +
        '</div></div>';
    }
    return '';
  }
  window.__task15PageHtml = pageHtml;

  /* ---------- built-in offline help page (in-app overlay) ---------- */
  function openHelp() {
    let overlay = $('#helpOverlay');
    if (!overlay) {
      const style = document.createElement('style');
      style.textContent = `
        .help-overlay{position:fixed;inset:0;background:rgba(20,40,70,.38);backdrop-filter:blur(2px);display:flex;align-items:center;justify-content:center;z-index:150;padding:22px;opacity:0;visibility:hidden;transition:opacity .18s ease}
        .help-overlay.show{opacity:1;visibility:visible}
        .help-card{width:min(1000px,96vw);height:min(760px,94vh);background:#fff;border:1px solid #DCE8F5;border-radius:18px;box-shadow:0 24px 64px rgba(15,35,70,.28);display:flex;flex-direction:column;overflow:hidden;transform:scale(.96);transition:transform .18s cubic-bezier(.34,1.4,.64,1)}
        .help-overlay.show .help-card{transform:scale(1)}
        .help-head{height:58px;flex:0 0 auto;display:flex;align-items:center;justify-content:space-between;padding:0 20px;background:#F2F7FD;border-bottom:1px solid #DFEAF7;color:#274B73;font-weight:600;font-size:15px}
        .help-close{width:32px;height:32px;border-radius:8px;display:flex;align-items:center;justify-content:center;color:#52687F}
        .help-close:hover{background:#DFEAF7}
        .help-frame{flex:1;border:0;width:100%;height:100%;background:#fff}
        html[data-theme="dark"] .help-card{background:#262624;border-color:#3E3E3A}
        html[data-theme="dark"] .help-head{background:#30302E;border-bottom-color:#3E3E3A;color:#F5F4F0}
      `;
      document.head.appendChild(style);
      overlay = document.createElement('div');
      overlay.className = 'help-overlay';
      overlay.id = 'helpOverlay';
      overlay.setAttribute('aria-hidden', 'true');
      overlay.innerHTML = '<div class="help-card" role="dialog" aria-modal="true" aria-label="研伴帮助中心">' +
        '<div class="help-head"><span>帮助中心</span><button class="help-close" id="helpOverlayClose" aria-label="关闭帮助中心" title="关闭"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button></div>' +
        '<iframe class="help-frame" id="helpFrame" src="help.html" title="研伴帮助中心"></iframe></div>';
      document.body.appendChild(overlay);
      $('#helpOverlayClose').onclick = closeHelp;
      overlay.addEventListener('click', (event) => { if (event.target === overlay) closeHelp(); });
      document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && overlay.classList.contains('show')) closeHelp(); });
    }
    overlay.classList.add('show');
    overlay.removeAttribute('aria-hidden');
  }
  function closeHelp() {
    const overlay = $('#helpOverlay');
    if (!overlay) return;
    overlay.classList.remove('show');
    overlay.setAttribute('aria-hidden', 'true');
  }
  window.__task15OpenHelp = openHelp;
  tauri.event.listen('yanban://help/open', () => openHelp()).catch(() => { });

  function bindAboutActions() {
    const main = $('#settingsMain');
    if (!main || main.dataset.task15Bound) return;
    main.dataset.task15Bound = '1';
    main.addEventListener('click', async (event) => {
      const action = event.target.closest('[data-task15]');
      if (!action) return;
      event.preventDefault();
      event.stopPropagation();
      const kind = action.dataset.task15;
      const result = $('#task15AboutUpdateResult');
      const diag = $('#task15DiagResult');
      if (kind === 'check-update') {
        if (result) result.textContent = '正在检查更新…';
        action.disabled = true;
        try {
          const status = await invoke('check_update');
          renderUpdate(status);
          if (result) {
            if (status.phase === 'latest') result.textContent = '已是最新版本（' + status.current_version + '）';
            else if (status.phase === 'available') result.textContent = '发现新版本 ' + status.available_version;
            else if (status.phase === 'downloading') result.textContent = '正在下载 ' + status.available_version + ' · ' + (status.total ? Math.floor((status.downloaded || 0) / Math.max(1, status.total) * 100) : 0) + '%';
            else if (status.phase === 'failed') result.textContent = '检查失败：' + friendlyError(status);
            else result.textContent = '检查结果：' + (status.phase || '未知');
          }
        } catch (error) {
          if (result) result.textContent = '检查失败：' + String(error);
        } finally { action.disabled = false; }
      } else if (kind === 'whatsnew') {
        try {
          const payload = await invoke('whatsnew_latest');
          if (payload) showWhatsNew(payload);
          else toast('暂无更新日志（更新到新版本后这里可查看）');
        } catch (error) { toast(String(error)); }
      } else if (kind === 'open-help') {
        openHelp();
      } else if (kind === 'diagnostics') {
        if (diag) diag.textContent = '正在生成诊断包…';
        action.disabled = true;
        try {
          const bundle = await invoke('support_diagnostics');
          if (diag) {
            diag.innerHTML = '诊断包已生成：<code>' + escape(bundle.path) + '</code>（不会自动上传）。' +
              ' <button class="wb-btn-outline btn btn-secondary" data-task15="reveal-diagnostics">在文件夹中显示</button>';
            diag.dataset.path = bundle.path;
          }
          invoke('open_feedback').catch((error) => toast(String(error)));
        } catch (error) {
          if (diag) diag.textContent = '诊断包生成失败：' + String(error);
        } finally { action.disabled = false; }
      } else if (kind === 'reveal-diagnostics') {
        const path = diag && diag.dataset.path;
        if (path) invoke('reveal_diagnostics', { path }).catch((error) => toast(String(error)));
      }
    }, true);
  }
  bindAboutActions();

  /* ---------- close behaviour dialog ---------- */
  function installCloseDialog() {
    if ($('#closeChoiceOverlay')) return;
    const style = document.createElement('style');
    style.textContent = `
      .close-choice-overlay{position:fixed;inset:0;background:rgba(20,40,70,.38);backdrop-filter:blur(2px);display:flex;align-items:center;justify-content:center;z-index:150;opacity:0;visibility:hidden;transition:opacity .18s ease}
      .close-choice-overlay.show{opacity:1;visibility:visible}
      .close-choice-card{position:relative;width:min(430px,92vw);background:#fff;color:#1F2D3D;border:1px solid #DCE8F5;border-radius:18px;box-shadow:0 24px 64px rgba(15,35,70,.28);padding:26px 26px 20px;transform:scale(.94);transition:transform .18s cubic-bezier(.34,1.4,.64,1)}
      .close-choice-overlay.show .close-choice-card{transform:scale(1)}
      .close-choice-head{display:flex;gap:14px;align-items:flex-start;padding-right:34px}
      .close-choice-x{position:absolute;top:12px;right:12px;width:30px;height:30px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;color:#63768D}
      .close-choice-x:hover{background:#EEF3FA;color:#274B73}
      html[data-theme="dark"] .close-choice-x{color:#B8B5AD}
      html[data-theme="dark"] .close-choice-x:hover{background:#30302E;color:#F5F4F0}
      .close-choice-icon{flex:0 0 auto;width:44px;height:44px;border-radius:13px;background:#EEF3FA;display:flex;align-items:center;justify-content:center;color:#274B73}
      .close-choice-card h2{margin:0 0 6px;font-size:19px;color:#274B73;font-weight:600}
      .close-choice-card p{margin:0;font-size:13.5px;line-height:1.7;color:#63768D}
      .close-choice-remember{display:flex;align-items:center;gap:9px;margin:20px 0 18px;font-size:13px;color:#52687F;cursor:pointer;user-select:none}
      .close-choice-remember input{width:16px;height:16px;accent-color:#274B73}
      .close-choice-actions{display:flex;justify-content:flex-end;gap:10px}
      .close-choice-actions button{height:38px;padding:0 18px;border-radius:10px;font-size:13.5px;font-weight:500;transition:background .15s ease,transform .12s ease}
      .close-choice-actions button:active{transform:scale(.97)}
      .close-choice-secondary{background:#fff;border:1px solid #C9D9EA;color:#40556D}
      .close-choice-secondary:hover{background:#F2F7FD}
      .close-choice-primary{background:#274B73;border:1px solid #274B73;color:#fff}
      .close-choice-primary:hover{background:#1F3E61}
      html[data-theme="dark"] .close-choice-card{background:#262624;color:#F5F4F0;border-color:#3E3E3A}
      html[data-theme="dark"] .close-choice-icon{background:#30302E;color:#9EC1E8}
      html[data-theme="dark"] .close-choice-card h2{color:#F5F4F0}
      html[data-theme="dark"] .close-choice-card p{color:#B8B5AD}
      html[data-theme="dark"] .close-choice-secondary{background:#30302E;border-color:#55534C;color:#E8E6DC}
    `;
    document.head.appendChild(style);
    const overlay = document.createElement('div');
    overlay.className = 'close-choice-overlay';
    overlay.id = 'closeChoiceOverlay';
    overlay.setAttribute('aria-hidden', 'true');
    overlay.innerHTML = '<div class="close-choice-card" role="dialog" aria-modal="true" aria-labelledby="closeChoiceTitle">' +
      '<button type="button" class="close-choice-x" id="closeChoiceCancel" aria-label="取消关闭" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button>' +
      '<div class="close-choice-head"><span class="close-choice-icon"><svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"><rect x="4" y="5" width="16" height="12" rx="2.5"/><path d="M9 21h6M12 17v4"/></svg></span>' +
      '<div><h2 id="closeChoiceTitle">关闭研伴？</h2><p>选择最小化到托盘，任务与配对连接将继续在后台运行；也可以直接退出研伴。</p></div></div>' +
      '<label class="close-choice-remember"><input type="checkbox" id="closeChoiceRemember"><span>以后都按此选择，不再询问</span></label>' +
      '<div class="close-choice-actions"><button type="button" class="close-choice-secondary btn btn-secondary" id="closeChoiceQuit">直接关闭</button>' +
      '<button type="button" class="close-choice-primary btn btn-primary" id="closeChoiceTray">最小化到托盘</button></div></div>';
    document.body.appendChild(overlay);

    function hide() {
      overlay.classList.remove('show');
      overlay.setAttribute('aria-hidden', 'true');
    }
    function cancel() {
      // X / Esc / 点击遮罩 = 取消关闭：软件继续开着，不选最小化或关闭，也不记住选择。
      const remember = $('#closeChoiceRemember');
      if (remember) remember.checked = false;
      hide();
    }
    async function choose(action) {
      const remember = !!$('#closeChoiceRemember').checked;
      try {
        await invoke('window_close_choice', { action, remember });
        hide();
      } catch (error) {
        toast(String(error));
        try {
          await invoke('preferences_get');
          if (typeof wbGeneral !== 'undefined' && typeof applyPrefsToWb === 'function') {
            applyPrefsToWb();
          }
        } catch (_) { }
      }
    }
    $('#closeChoiceCancel').onclick = cancel;
    $('#closeChoiceQuit').onclick = () => choose('quit');
    $('#closeChoiceTray').onclick = () => choose('tray');
    overlay.addEventListener('click', (event) => { if (event.target === overlay) cancel(); });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && overlay.classList.contains('show')) cancel();
    });
    tauri.event.listen('yanban://window/close-requested', () => {
      const remember = $('#closeChoiceRemember');
      if (remember) remember.checked = false;
      overlay.classList.add('show');
      overlay.removeAttribute('aria-hidden');
      $('#closeChoiceTray').focus();
    }).catch(() => { });
  }
  installCloseDialog();

  /* ---------- boot ---------- */
  async function refreshStatus() {
    try {
      const status = await invoke('update_status');
      lastStatus = status;
      if (status.current_version && status.current_version !== version) {
        version = status.current_version;
        const brand = $('#brandVersion');
        if (brand) brand.textContent = version;
        document.title = '研伴 ' + version;
      }
      renderUpdate(status);
      notifyUpdateError(status);
    } catch (error) {
      renderUpdate(null);
    }
  }
  tauri.event.listen('update-status', (event) => {
    lastStatus = event.payload;
    renderUpdate(event.payload);
    notifyUpdateError(event.payload);
    if (event.payload && event.payload.current_version) {
      version = event.payload.current_version;
      const brand = $('#brandVersion');
      if (brand) brand.textContent = version;
    }
  }).catch(() => { });
  refreshStatus();
  refreshWhatsNew();
  setInterval(refreshStatus, 1200);

  window.__task15 = {
    status: () => lastStatus,
    refreshStatus,
    refreshWhatsNew,
    showWhatsNew,
    friendlyError,
    notifications: () => Array.from(notifiedErrors)
  };
})();
