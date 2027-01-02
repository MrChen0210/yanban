// 在线升级与统一更新中心（Go/Wails 版）：菜单入口 + 更新详情弹窗 + 后台状态同步。
// 只经后端 POST /migration/update 驱动；版本号由后端单一来源提供，前端不写死。
(() => {
  'use strict';
  const $ = (s, root) => (root || document).querySelector(s);
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };
  const escape = (v) => String(v == null ? '' : v).replace(/[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const isPreviewDemo = () => Boolean(window.__YANBAN_PREVIEW_DEMO__);
  const DOT_PHASES = ['available', 'downloading', 'verifying', 'pending_restart'];
  const BUSY_PHASES = ['checking', 'downloading', 'verifying', 'installing'];
  const KEEP_PROGRESS_PHASES = ['downloading', 'verifying', 'pending_restart', 'installing'];

  let status = null;
  let polling = null;
  let uiChecking = false;
  let lastCheckedAt = 0;
  let lastAction = 'check';
  let lastTrigger = null;
  let lastBodySig = '';
  let checkSeq = 0;
  const notified = new Set();

  async function api(action) {
    const reply = await fetch('/migration/update', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action }), cache: 'no-store'
    });
    if (!reply.ok) throw new Error('更新服务暂时不可用，请稍后再试');
    return reply.json();
  }

  function applyVersion(version) {
    if (!version) return;
    window.__yanbanVersion = version;
    const brand = $('#brandVersion');
    if (brand) brand.textContent = version;
    document.querySelectorAll('[data-yanban-version]').forEach((el) => {
      el.textContent = el.dataset.yanbanVersion === 'footer' ? '研伴 ' + version : version;
    });
    const menuVer = $('#updMenuVer');
    if (menuVer) menuVer.textContent = 'V' + version;
    document.title = '研伴 ' + version;
  }

  // 旧更新箭头永久隐藏，所有交互收口到账户菜单与新弹窗。
  const oldButton = $('#updateBtn');
  const button = oldButton;
  const pct = button ? button.querySelector('#updatePct') : null;
  function hideButton() {
    if (!button) return;
    button.classList.remove('show', 'tip-open');
    button.setAttribute('aria-hidden', 'true');
    button.tabIndex = -1;
    if (pct) { pct.hidden = true; pct.textContent = ''; }
    button.style.display = 'none';
  }

  let settingsBtnDot = null;
  function ensureSettingsBtnDot() {
    const sb = $('#settingsBtn');
    if (!sb) return null;
    settingsBtnDot = $('#settingsBtnDot');
    if (!settingsBtnDot) {
      settingsBtnDot = document.createElement('span');
      settingsBtnDot.className = 'settings-btn-dot';
      settingsBtnDot.id = 'settingsBtnDot';
      settingsBtnDot.setAttribute('aria-hidden', 'true');
      settingsBtnDot.hidden = true;
      sb.appendChild(settingsBtnDot);
    }
    return settingsBtnDot;
  }

  function updateIndicators(s) {
    const phase = (s && s.phase) || '';
    const showDot = DOT_PHASES.includes(phase);
    const menuDot = $('#updMenuDot');
    if (menuDot) menuDot.hidden = !showDot;
    const btnDot = ensureSettingsBtnDot();
    if (btnDot) btnDot.hidden = !showDot;
    const item = $('#updateCenterMenuItem');
    if (item) {
      item.setAttribute('aria-label',
        !showDot ? '检查更新'
          : (phase === 'downloading' || phase === 'verifying') ? '检查更新，更新下载中'
            : '检查更新，有可用更新');
    }
    hideButton();
  }

  let speedSample = null, speedBps = 0;
  function formatSpeed(bps) {
    if (!bps || bps < 1) return '';
    if (bps < 1024) return Math.round(bps) + ' B/s';
    if (bps < 1024 * 1024) return (bps / 1024).toFixed(bps < 10 * 1024 ? 1 : 0) + ' KB/s';
    return (bps / 1024 / 1024).toFixed(1) + ' MB/s';
  }
  function downloadSpeed(s) {
    const now = Date.now(), downloaded = s.downloaded || 0;
    if (speedSample && downloaded >= speedSample.downloaded && now > speedSample.at) {
      const instant = (downloaded - speedSample.downloaded) * 1000 / (now - speedSample.at);
      speedBps = speedBps ? speedBps * 0.6 + instant * 0.4 : instant;
    }
    speedSample = { downloaded, at: now };
    return formatSpeed(speedBps);
  }

  function aboutText(s) {
    switch (s.phase) {
      case 'checking': return '正在通过官方更新通道检查…';
      case 'latest': return '已是最新版本（' + s.current_version + '）';
      case 'available': return '发现新版本 ' + s.available_version + '，可在更新中心查看详情并下载';
      case 'downloading': return '正在下载 ' + s.available_version + ' · ' +
        (s.total ? Math.floor((s.downloaded || 0) / Math.max(1, s.total) * 100) : 0) + '%';
      case 'verifying': return '下载完成，正在校验安装包…';
      case 'pending_restart': return s.available_version + ' 已下载并校验完成，重启后生效';
      case 'installing': return '正在安装更新，研伴会自动重启…';
      case 'failed': return s.error || '更新失败，旧版本可继续使用';
      default: return '通过官方更新通道检查是否有新版本。启动后也会自动检查一次。';
    }
  }

  // ---------- 更新详情弹窗 ----------
  let overlay = null, card = null, bodyEl = null, footEl = null;
  let primaryBtn = null, secondaryBtn = null, closeBtn = null, demoSelect = null;
  let currentChangelogUrl = '';

  function buildOverlay() {
    if (overlay) return overlay;
    overlay = document.createElement('div');
    overlay.className = 'uc-overlay';
    overlay.id = 'updateCenterOverlay';
    overlay.setAttribute('aria-hidden', 'true');
    overlay.innerHTML =
      '<div class="uc-card" role="dialog" aria-modal="true" aria-labelledby="ucTitle">' +
        '<div class="uc-head">' +
          '<h3 id="ucTitle">软件更新</h3>' +
          '<div class="uc-head-right">' +
            (isPreviewDemo() ?
              '<select class="uc-demo-select" id="ucDemoSelect" aria-label="演示场景">' +
                '<option value="available">演示：有更新</option>' +
                '<option value="latest">演示：已最新</option>' +
                '<option value="failed">演示：检查失败</option>' +
              '</select>' : '') +
            '<button type="button" class="uc-close" id="ucClose" aria-label="关闭">' +
              '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>' +
            '</button>' +
          '</div>' +
        '</div>' +
        '<div class="uc-body" id="ucBody"></div>' +
        '<div class="uc-foot" id="ucFoot">' +
          '<button type="button" class="uc-btn uc-btn-primary" id="ucPrimary">立即更新</button>' +
          '<button type="button" class="uc-btn uc-btn-secondary" id="ucSecondary">取消</button>' +
        '</div>' +
      '</div>';
    document.body.appendChild(overlay);
    card = $('.uc-card', overlay);
    bodyEl = $('#ucBody', overlay);
    footEl = $('#ucFoot', overlay);
    primaryBtn = $('#ucPrimary', overlay);
    secondaryBtn = $('#ucSecondary', overlay);
    closeBtn = $('#ucClose', overlay);
    demoSelect = $('#ucDemoSelect', overlay);

    closeBtn.addEventListener('click', () => close());
    overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });

    primaryBtn.addEventListener('click', () => {
      const s = status || {};
      if (uiChecking || s.phase === 'checking') return;
      if (s.phase === 'available') startDownload();
      else if (s.phase === 'pending_restart') startInstall();
      else if (s.phase === 'failed') retryFailed(s);
      else if (s.phase === 'latest' || s.phase === 'idle') close();
    });
    secondaryBtn.addEventListener('click', () => {
      const s = status || {};
      if (uiChecking || s.phase === 'checking') { close(); return; }
      if (s.phase === 'downloading') { cancelDownload(); return; }
      if (s.phase === 'verifying' || s.phase === 'installing') return;
      if (s.phase === 'latest' || s.phase === 'idle') { runCheck(); return; }
      close();
    });

    if (demoSelect) {
      demoSelect.addEventListener('change', async () => {
        const sc = demoSelect.value;
        if (typeof window.__previewSetUpdateScenario === 'function') {
          window.__previewSetUpdateScenario(sc);
          uiChecking = false;
          lastBodySig = '';
          lastCheckedAt = Date.now();
          await refresh();
          renderModal();
        }
      });
    }

    bodyEl.addEventListener('click', (e) => {
      const fullBtn = e.target && e.target.closest ? e.target.closest('#ucFullLog') : null;
      if (fullBtn && currentChangelogUrl) openExternal(currentChangelogUrl);
    });

    document.addEventListener('keydown', (e) => {
      if (!isOpen()) return;
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopImmediatePropagation();
        close();
      } else if (e.key === 'Tab') {
        trapFocus(e);
      }
    }, true);

    return overlay;
  }

  function isOpen() {
    return !!(overlay && overlay.classList.contains('open'));
  }

  function focusableItems() {
    if (!card) return [];
    return Array.from(card.querySelectorAll('button:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])'))
      .filter((el) => !el.hidden && el.getClientRects().length > 0);
  }

  function trapFocus(e) {
    const items = focusableItems();
    if (!items.length) { e.preventDefault(); return; }
    const first = items[0], last = items[items.length - 1];
    const active = document.activeElement;
    if (!card.contains(active)) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
    } else if (e.shiftKey && active === first) {
      e.preventDefault(); last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault(); first.focus();
    }
  }

  function focusInitial() {
    if (!isOpen()) return;
    if (primaryBtn && !primaryBtn.disabled && primaryBtn.getClientRects().length) primaryBtn.focus();
    else if (secondaryBtn && !secondaryBtn.disabled) secondaryBtn.focus();
    else if (closeBtn) closeBtn.focus();
  }

  async function open(triggerEl) {
    buildOverlay();
    lastTrigger = triggerEl || document.activeElement || $('#settingsBtn');
    lastBodySig = '';
    overlay.classList.add('open');
    overlay.setAttribute('aria-hidden', 'false');
    const cur = status && status.phase;
    if (status && KEEP_PROGRESS_PHASES.includes(cur)) {
      uiChecking = false;
      renderModal();
      setTimeout(focusInitial, 80);
      return;
    }
    if (!status) {
      uiChecking = true;
      renderModal();
      await refresh();
      if (!isOpen()) return;
      uiChecking = false;
      if (status && KEEP_PROGRESS_PHASES.includes(status.phase)) {
        renderModal();
        setTimeout(focusInitial, 80);
        return;
      }
    }
    await runCheck();
  }

  function close() {
    if (!isOpen()) return;
    if (status && status.phase === 'installing') return;
    overlay.classList.remove('open');
    overlay.setAttribute('aria-hidden', 'true');
    lastBodySig = '';
    uiChecking = false;
    const target = lastTrigger;
    if (target && document.contains(target) && target.getClientRects().length > 0) {
      try { target.focus(); } catch (_) { /* ignore */ }
    } else {
      const sb = $('#settingsBtn');
      if (sb) try { sb.focus(); } catch (_) { /* ignore */ }
    }
  }

  async function runCheck() {
    const seq = ++checkSeq;
    uiChecking = true;
    lastAction = 'check';
    lastBodySig = '';
    renderModal();
    await act('check', { silent: true });
    if (seq !== checkSeq) return;
    uiChecking = false;
    lastCheckedAt = Date.now();
    lastBodySig = '';
    renderModal();
    setTimeout(focusInitial, 80);
  }

  function retryKind(s) {
    const ek = (s && s.error_kind) || '';
    if (lastAction === 'download' || ek === 'download') return 'download';
    if (lastAction === 'install' || ek === 'install') return 'install';
    return 'check';
  }

  function retryFailed(s) {
    const kind = retryKind(s);
    if (kind === 'download') startDownload();
    else if (kind === 'install') startInstall();
    else runCheck();
  }

  async function startDownload() {
    lastAction = 'download';
    await act('download');
  }

  async function cancelDownload() {
    try {
      const next = await api('cancel');
      render(next);
      lastBodySig = '';
      renderModal();
      toast('已取消下载，已下载部分将保留，下次可继续');
    } catch (e) {
      toast('取消下载失败：' + String(e.message || e));
    }
  }

  function setRestartOverlay(show) {
    const ov = $('#restartOverlay');
    if (!ov) return;
    if (show) { ov.classList.add('show'); ov.removeAttribute('aria-hidden'); }
    else { ov.classList.remove('show'); ov.setAttribute('aria-hidden', 'true'); }
  }

  async function startInstall() {
    lastAction = 'install';
    setRestartOverlay(true);
    await act('install');
    if (status && status.phase === 'failed') {
      setRestartOverlay(false);
      render(status);
    }
  }

  function openExternal(url) {
    fetch('/migration/open-url', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url })
    }).then((r) => { if (!r.ok) throw new Error('open failed'); })
      .catch(() => { try { window.open(url, '_blank'); } catch (_) { /* ignore */ } });
  }

  function percentOf(s) {
    if ((s.phase || '') === 'verifying') return 100;
    return s.total ? Math.max(0, Math.min(100, Math.floor((s.downloaded || 0) / Math.max(1, s.total) * 100))) : 0;
  }

  function fmtDateCn(iso) {
    const m = String(iso || '').match(/^(\d{4})-(\d{2})-(\d{2})/);
    if (m) return Number(m[1]) + ' 年 ' + Number(m[2]) + ' 月 ' + Number(m[3]) + ' 日';
    const d = iso ? new Date(iso) : null;
    return d && !isNaN(d.getTime()) ? d.getFullYear() + ' 年 ' + (d.getMonth() + 1) + ' 月 ' + d.getDate() + ' 日' : '';
  }

  function fmtDateTime(ts) {
    if (!ts) return '';
    const d = new Date(ts);
    const p = (n) => String(n).padStart(2, '0');
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  function notesHtml(notes) {
    const groups = [
      { key: 'new', label: '新功能', cls: 'g-new', tagCls: 'tag-new' },
      { key: 'improved', label: '优化', cls: 'g-opt', tagCls: 'tag-opt' },
      { key: 'fixed', label: '修复', cls: 'g-fix', tagCls: 'tag-fix' },
    ];
    if (notes && typeof notes === 'object' && !Array.isArray(notes)) {
      let out = '';
      groups.forEach((g) => {
        const list = Array.isArray(notes[g.key]) ? notes[g.key].filter((x) => String(x || '').trim()) : [];
        if (!list.length) return;
        out += '<div class="uc-note-group ' + g.cls + '">' +
          '<span class="uc-tag ' + g.tagCls + '">' + g.label + '</span>' +
          '<ul class="uc-note-list">' + list.map((x) => '<li>' + escape(x) + '</li>').join('') + '</ul></div>';
      });
      return out || '<p class="uc-empty-note">本次更新包含稳定性优化与体验改进。</p>';
    }
    if (typeof notes === 'string' && notes.trim()) {
      const items = notes.split(/[\n;；]+/).map((x) => x.trim()).filter(Boolean);
      if (items.length) {
        return '<ul class="uc-note-list">' + items.map((x) => '<li>' + escape(x) + '</li>').join('') + '</ul>';
      }
    }
    return '<p class="uc-empty-note">本次更新包含稳定性优化与体验改进。</p>';
  }

  function renderModal() {
    if (!isOpen() || !bodyEl) return;
    const s = status || {};
    const phase = s.phase || 'idle';
    const mode = (uiChecking || phase === 'checking') ? 'checking'
      : phase === 'available' ? 'available'
        : (phase === 'downloading' || phase === 'verifying') ? phase
          : phase === 'pending_restart' ? 'pending_restart'
            : phase === 'installing' ? 'installing'
              : phase === 'failed' ? 'failed' : 'latest';
    const percent = percentOf(s);
    const dlMb = ((s.downloaded || 0) / 1048576).toFixed(1);
    const totalMb = s.total ? ((s.total / 1048576).toFixed(1)) : '';
    const speedText = mode === 'downloading' ? (downloadSpeed(s) || '测速中…') : '';
    if (mode !== 'downloading') { speedSample = null; speedBps = 0; }
    const pubText = fmtDateCn(s.published_at);
    const sig = [
      mode, s.current_version || '', s.available_version || '', pubText,
      JSON.stringify(s.release_notes || null), currentChangelogUrl ? '' : (s.full_changelog_url || ''),
      mode === 'downloading' || mode === 'verifying' ? percent : 0,
      dlMb, totalMb, mode === 'failed' ? (s.error || '') + '|' + (s.error_kind || '') + '|' + retryKind(s) : '',
      mode === 'latest' ? fmtDateTime(lastCheckedAt) : ''
    ].join('::');

    currentChangelogUrl = s.full_changelog_url || '';
    const installing = mode === 'installing';
    closeBtn.disabled = installing;
    closeBtn.style.visibility = installing ? 'hidden' : 'visible';

    if (sig !== lastBodySig) {
      const prevNotes = $('.uc-notes', bodyEl);
      const keepScroll = prevNotes ? prevNotes.scrollTop : 0;
      let html = '';
      if (mode === 'checking') {
        html = '<div class="uc-center-state uc-checking-state">' +
          '<div class="uc-spinner" aria-hidden="true"></div>' +
          '<div class="uc-state-title">正在检查更新…</div>' +
          '<div class="uc-state-sub">正在通过官方更新通道获取最新版本信息</div></div>';
      } else if (mode === 'available') {
        html = '<div class="uc-badge-row">' +
            '<span class="uc-badge">发现新版本</span>' +
            (pubText ? '<span class="uc-pubdate">' + escape(pubText) + '</span>' : '') +
          '</div>' +
          '<div class="uc-hero-title">研伴 V' + escape(s.available_version || '') + '</div>' +
          '<div class="uc-sub">当前版本 V' + escape(s.current_version || '') + ' · ' +
            escape(s.channel === 'stable' ? 'stable 稳定版' : (s.channel || 'stable')) + '</div>' +
          '<div class="uc-notes-head"><span class="uc-notes-label">更新内容</span>' +
            (currentChangelogUrl ? '<button type="button" class="uc-link" id="ucFullLog">完整日志 ›</button>' : '') +
          '</div>' +
          '<div class="uc-notes">' + notesHtml(s.release_notes) + '</div>';
      } else if (mode === 'downloading' || mode === 'verifying') {
        const verifying = mode === 'verifying';
        html = '<div class="uc-progress-wrap">' +
          '<div class="uc-dl-title">' + (verifying ? '正在校验研伴 V' + escape(s.available_version || '') : '正在下载研伴 V' + escape(s.available_version || '')) + '</div>' +
          '<div class="uc-progress-track"><div class="uc-progress-bar" style="width:' + percent + '%"></div></div>' +
          '<div class="uc-progress-meta">' +
            '<span>' + (verifying ? '安装包下载完成' : ('已下载 ' + dlMb + (totalMb ? ' MB / ' + totalMb + ' MB' : ' MB'))) + '</span>' +
            '<span>' + escape(verifying ? '正在校验安装包完整性…' : speedText) + '</span>' +
          '</div>' +
          '<div class="uc-dl-hint">下载完成后会自动校验安装包完整性，期间可正常使用研伴。</div></div>';
      } else if (mode === 'pending_restart') {
        html = '<div class="uc-ready-card">' +
          '<div class="uc-ready-title">更新已就绪</div>' +
          '<div class="uc-ready-desc">研伴 V' + escape(s.available_version || '') + ' 已下载并校验完成，重启后即可使用新版本。</div>' +
          '</div>';
      } else if (mode === 'installing') {
        html = '<div class="uc-center-state uc-checking-state">' +
          '<div class="uc-spinner" aria-hidden="true"></div>' +
          '<div class="uc-state-title">正在安装更新…</div>' +
          '<div class="uc-state-sub">安装完成后研伴将自动重启，请稍候</div></div>';
      } else if (mode === 'failed') {
        const rawErr = String(s.error || '');
        const friendly = !rawErr || /network|fetch|timeout|timed out|ECONN|ENOTFOUND|dial tcp|TLS|http/i.test(rawErr);
        const errTitle = (lastAction === 'download' || lastAction === 'install' || s.error_kind === 'download' || s.error_kind === 'install')
          ? '更新未完成' : '检查失败';
        html = '<div class="uc-fail-box">' +
          '<div class="uc-fail-icon" aria-hidden="true">' +
            '<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 7v6"/><circle cx="12" cy="16.8" r=".8" fill="currentColor"/></svg></div>' +
          '<div class="uc-fail-main">' +
            '<div class="uc-fail-title">' + errTitle + '</div>' +
            '<div class="uc-fail-desc">' + escape(friendly ? '无法连接更新服务器，请检查网络连接或稍后重试。' : rawErr) + '</div>' +
            (rawErr && !friendly ? '<div class="uc-fail-raw">' + escape(rawErr) + '</div>' : (rawErr && friendly && !/无法连接更新服务器/.test(rawErr) ? '<div class="uc-fail-raw">' + escape(rawErr) + '</div>' : '')) +
            '<div class="uc-fail-safe">当前版本可继续正常使用。</div>' +
          '</div></div>';
      } else {
        html = '<div class="uc-latest-box">' +
          '<div class="uc-latest-badge" aria-hidden="true">' +
            '<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="#16A34A" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg></div>' +
          '<div class="uc-latest-title">当前已是最新版本</div>' +
          '<div class="uc-latest-sub">研伴 V' + escape(s.current_version || '') + ' 已是最新，无需更新。</div>' +
          (lastCheckedAt ? '<div class="uc-latest-time">上次检查：' + escape(fmtDateTime(lastCheckedAt)) + '</div>' : '') +
        '</div>';
      }
      bodyEl.innerHTML = html;
      const nextNotes = $('.uc-notes', bodyEl);
      if (nextNotes && keepScroll) nextNotes.scrollTop = keepScroll;
      lastBodySig = sig;
    } else if (mode === 'downloading') {
      const sp = $('.uc-progress-meta span:last-child', bodyEl);
      if (sp) sp.textContent = speedText;
    }

    // 底部按钮：只更新文案与禁用态，不重建节点，避免打断焦点
    if (mode === 'checking') {
      primaryBtn.textContent = '检查中…'; primaryBtn.disabled = true;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = false;
    } else if (mode === 'available') {
      primaryBtn.textContent = '立即更新'; primaryBtn.disabled = false;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = false;
    } else if (mode === 'downloading') {
      primaryBtn.textContent = s.total ? '下载中 ' + percent + '%' : '下载中…'; primaryBtn.disabled = true;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = false;
    } else if (mode === 'verifying') {
      primaryBtn.textContent = '校验中…'; primaryBtn.disabled = true;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = true;
    } else if (mode === 'pending_restart') {
      primaryBtn.textContent = '立即重启更新'; primaryBtn.disabled = false;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = false;
    } else if (mode === 'installing') {
      primaryBtn.textContent = '正在安装…'; primaryBtn.disabled = true;
      secondaryBtn.textContent = '取消'; secondaryBtn.disabled = true;
    } else if (mode === 'failed') {
      const rk = retryKind(s);
      primaryBtn.textContent = rk === 'download' ? '重试下载' : rk === 'install' ? '重试安装' : '重试';
      primaryBtn.disabled = false;
      secondaryBtn.textContent = '关闭'; secondaryBtn.disabled = false;
    } else {
      primaryBtn.textContent = '完成'; primaryBtn.disabled = false;
      secondaryBtn.textContent = '重新检查'; secondaryBtn.disabled = false;
    }
    if (demoSelect) {
      demoSelect.disabled = false;
      if (s.phase === 'available' && demoSelect.value !== 'available') demoSelect.value = 'available';
      else if (s.phase === 'failed' && demoSelect.value !== 'failed') demoSelect.value = 'failed';
      else if (s.phase === 'latest' && demoSelect.value !== 'latest') demoSelect.value = 'latest';
    }
  }

  function render(s) {
    if (!s) return;
    const prevPhase = status && status.phase;
    status = s;
    applyVersion(s.current_version);
    updateIndicators(s);
    const phase = s.phase || '';
    if (phase !== 'installing' && (prevPhase === 'installing' || s.phase === 'latest' || s.phase === 'failed')) {
      if (phase === 'latest' && prevPhase === 'installing' && isPreviewDemo()) toast('演示环境已完成模拟更新');
      if (phase === 'failed' || prevPhase === 'installing' || phase === 'latest') setRestartOverlay(false);
    }
    if (s.error && phase === 'failed' && !isOpen()) {
      const key = (s.error_kind || '') + '|' + s.error;
      if (!notified.has(key)) { notified.add(key); toast(s.error); }
    }
    if (s.last_result && s.last_result.status === 'failed') {
      const key = 'result|' + (s.last_result.at || '') + '|' + s.last_result.reason;
      if (!notified.has(key)) {
        notified.add(key);
        toast(s.last_result.reason || '上次更新没装上，旧版本已保留');
        api('result-ack').catch(() => {});
      }
    }
    if (s.whats_new) showWhatsNew(s.whats_new);
    const aboutResult = $('#yanbanAboutUpdateResult');
    if (aboutResult) aboutResult.textContent = aboutText(s);
    const aboutBtn = $('#yanbanAboutUpdateBtn');
    if (aboutBtn) {
      aboutBtn.disabled = false;
      aboutBtn.textContent = phase === 'downloading' ? '查看进度' : '检查更新';
    }
    renderModal();
  }

  async function refresh() {
    try { const next = await api('status'); render(next); } catch (_) { /* 后端未就绪时静默 */ }
  }
  function startPolling() {
    if (polling) return;
    polling = setInterval(async () => {
      await refresh();
      if (!status || !BUSY_PHASES.includes(status.phase)) {
        clearInterval(polling); polling = null;
      }
    }, 500);
  }
  async function act(action, opts) {
    const silent = !!(opts && opts.silent);
    if (action === 'check') {
      const resultEl = $('#yanbanAboutUpdateResult');
      if (resultEl) resultEl.textContent = '正在检查更新…';
    }
    try {
      render(await api(action));
      startPolling();
      if (action === 'check' && status && !silent) {
        if (status.phase === 'latest') toast('已是最新版本（' + status.current_version + '）');
        else if (status.phase === 'available') toast('发现新版本 ' + status.available_version);
        else if (status.phase === 'failed') toast(status.error || '检查更新失败');
      }
    } catch (e) {
      const msg = (action === 'check' ? '检查更新失败：' : '更新操作失败：') + String(e.message || e);
      const resultEl = $('#yanbanAboutUpdateResult');
      if (resultEl) resultEl.textContent = msg;
      if (!silent) toast(msg);
    }
  }
  async function activate(event) {
    if (event) { event.stopPropagation(); event.preventDefault(); }
    open(event && event.currentTarget ? event.currentTarget : $('#settingsBtn'));
  }

  window.__yanbanAboutHtml = function () {
    const version = (status && status.current_version) || window.__yanbanVersion || '读取中…';
    return '<div class="sm-section"><h3>检查更新</h3>' +
      '<div class="wb-card">' +
      '<div class="wb-row"><div><div class="wb-label">研伴</div>' +
      '<div class="wb-desc">当前版本由程序提供，不写死在界面里。</div></div>' +
      '<div class="wb-ctrl"><span class="sm-value" data-yanban-version="">' + escape(version) + '</span></div></div>' +
      '<div class="wb-row"><div><div class="wb-label">检查更新</div>' +
      '<div class="wb-desc" id="yanbanAboutUpdateResult">' + escape(status ? aboutText(status) : '通过官方更新通道检查是否有新版本。启动后也会自动检查一次。') + '</div></div>' +
      '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" id="yanbanAboutUpdateBtn">检查更新</button></div></div>' +
      '</div></div>';
  };
  document.addEventListener('click', (e) => {
    const btn = e.target && e.target.closest ? e.target.closest('#yanbanAboutUpdateBtn') : null;
    if (btn) {
      e.preventDefault();
      e.stopPropagation();
      window.YanbanUpdateUI.open(btn);
    }
  }, true);

  let whatsNewShown = false;
  function fillSection(selector, items) {
    const section = $(selector);
    if (!section) return;
    const list = section.querySelector('.cl-list');
    if (!items || !items.length) { section.hidden = true; return; }
    section.hidden = false;
    if (list) list.innerHTML = items.map((item) => '<li>' + escape(item) + '</li>').join('');
  }
  function showWhatsNew(payload) {
    if (whatsNewShown || !payload) return;
    const cl = $('#changelogOverlay');
    if (!cl) return;
    whatsNewShown = true;
    const title = $('#clTitle');
    if (title) title.textContent = '研伴已更新到 ' + payload.version;
    const date = cl.querySelector('.cl-date');
    if (date) {
      const m = String(payload.published_at || '').match(/^(\d{4})-(\d{2})-(\d{2})/);
      date.textContent = m ? Number(m[1]) + ' 年 ' + Number(m[2]) + ' 月 ' + Number(m[3]) + ' 日' : '刚刚更新';
    }
    const notes = payload.notes || {};
    fillSection('.cl-section.new', notes.new);
    fillSection('.cl-section.opt', notes.improved);
    fillSection('.cl-section.fix', notes.fixed);
    const full = $('#clFull');
    if (full) {
      full.hidden = !payload.full_changelog_url;
      full.onclick = () => { if (payload.full_changelog_url) window.open(payload.full_changelog_url, '_blank'); };
    }
    cl.classList.remove('closing');
    cl.classList.add('show');
    cl.removeAttribute('aria-hidden');
    const closeCl = () => {
      cl.classList.add('closing');
      setTimeout(() => { cl.classList.remove('show', 'closing'); cl.setAttribute('aria-hidden', 'true'); }, 150);
      api('whatsnew-ack').catch(() => {});
    };
    const ok = $('#clOk'), x = $('#clClose');
    if (ok) ok.onclick = closeCl;
    if (x) x.onclick = closeCl;
    cl.addEventListener('click', (e) => { if (e.target === cl) closeCl(); }, { once: true });
  }

  window.YanbanUpdateUI = { open, close, isOpen };
  ensureSettingsBtnDot();
  refresh();
  setTimeout(() => { act('check', { silent: true }); }, 3000);
  window.__yanbanUpdate = { status: () => status, refresh, check: () => act('check'),
    activate: () => { window.YanbanUpdateUI.open($('#settingsBtn')); } };
})();
