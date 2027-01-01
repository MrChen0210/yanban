// 在线升级（Go/Wails 版）：检查 -> 下载验哈希 -> 静默覆盖 -> 自动重启。
// 只经后端 POST /migration/update 驱动；版本号由后端单一来源提供，
// 前端不写死。
(() => {
  'use strict';
  const $ = (s, root) => (root || document).querySelector(s);
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };
  const escape = (v) => String(v == null ? '' : v).replace(/[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  let status = null;
  let polling = null;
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
    document.title = '研伴 ' + version;
  }

  const oldButton = $('#updateBtn');
  let button = oldButton;
  if (oldButton) { button = oldButton.cloneNode(true); oldButton.replaceWith(button); }
  const ico = button ? button.querySelector('#updateIco') : null;
  const pct = button ? button.querySelector('#updatePct') : null;
  const dot = button ? button.querySelector('#updateDot') : null;
  const tip = button ? button.querySelector('#updateTip') : null;
  const ICON_UP = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 13V3.5"/><path d="m7.5 8 4.5-4.5L16.5 8"/><path d="M4 16.5v2A2.5 2.5 0 0 0 6.5 21h11A2.5 2.5 0 0 0 20 18.5v-2"/></svg>';
  const ICON_RESTART = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>';
  const RING_C = 2 * Math.PI * 8;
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
  function setTip(text) {
    if (tip) tip.textContent = text;
    if (button) button.setAttribute('aria-label', text.replace(/\n/g, '，'));
  }
  function showButton() {
    if (!button) return;
    button.classList.add('show'); button.removeAttribute('aria-hidden'); button.tabIndex = 0;
  }
  function hideButton() {
    if (!button) return;
    button.classList.remove('show', 'tip-open');
    button.setAttribute('aria-hidden', 'true'); button.tabIndex = -1;
    if (pct) { pct.hidden = true; pct.textContent = ''; }
  }
  function aboutText(s) {
    switch (s.phase) {
      case 'checking': return '正在通过 GitHub 官方通道检查…';
      case 'latest': return '已是最新版本（' + s.current_version + '）';
      case 'available': return '发现新版本 ' + s.available_version + '，点右侧按钮下载（下载后会校验完整性）';
      case 'downloading': return '正在下载 ' + s.available_version + ' · ' +
        (s.total ? Math.floor((s.downloaded || 0) / Math.max(1, s.total) * 100) : 0) + '%';
      case 'verifying': return '下载完成，正在校验安装包…';
      case 'pending_restart': return s.available_version + ' 已下载并校验完成，点右侧按钮静默安装并自动重启';
      case 'installing': return '正在安装更新，研伴会自动重启…';
      case 'failed': return s.error || '更新失败，旧版本可继续使用';
      default: return '通过 GitHub 官方通道检查是否有新版本。启动后也会自动检查一次。';
    }
  }
  function render(s) {
    if (!s) return;
    status = s;
    applyVersion(s.current_version);
    const phase = s.phase || '', available = s.available_version || '';
    if (['idle', 'latest'].includes(phase) || (!available && phase !== 'failed')) { hideButton(); }
    else {
      showButton();
      if (dot) dot.hidden = phase !== 'available';
      button.classList.toggle('ready', phase === 'pending_restart');
      if (phase === 'downloading' || phase === 'verifying') {
        const percent = phase === 'verifying' ? 100
          : s.total ? Math.max(0, Math.min(100, Math.floor((s.downloaded || 0) / Math.max(1, s.total) * 100))) : 0;
        if (ico) ico.innerHTML = '<svg width="20" height="20" viewBox="0 0 20 20" fill="none" aria-hidden="true">' +
          '<circle cx="10" cy="10" r="8" stroke="var(--border-strong)" stroke-width="2.5"/>' +
          '<circle id="updateRing" cx="10" cy="10" r="8" stroke="#2F6BFF" stroke-width="2.5" stroke-linecap="round" stroke-dasharray="' + RING_C.toFixed(2) + '" stroke-dashoffset="' + (RING_C * (1 - percent / 100)).toFixed(2) + '" transform="rotate(-90 10 10)"/></svg>';
        if (pct) { pct.hidden = false; pct.textContent = percent + '%'; }
        if (phase === 'verifying') { speedSample = null; speedBps = 0; setTip('下载完成，正在校验安装包…'); }
        else setTip('正在下载 ' + available + ' · ' + percent + '%\n' + (downloadSpeed(s) || '测速中'));
      } else {
        speedSample = null; speedBps = 0;
        if (pct) { pct.hidden = true; pct.textContent = ''; }
        if (phase === 'pending_restart') { if (ico) ico.innerHTML = ICON_RESTART; setTip('下载并校验完成，点击安装并重启'); }
        else if (phase === 'installing') { if (ico) ico.innerHTML = ICON_RESTART; setTip('正在安装更新，研伴会自动重启…'); }
        else if (phase === 'failed') { if (ico) ico.innerHTML = ICON_UP; setTip('更新失败，点击重试\n' + (s.error || '')); }
        else if (phase === 'checking') { if (ico) ico.innerHTML = ICON_UP; setTip('正在检查更新…'); }
        else { if (ico) ico.innerHTML = ICON_UP; setTip('发现 ' + available + ' 版本，点击下载升级'); }
      }
    }
    if (s.error && phase === 'failed') {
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
      aboutBtn.disabled = ['checking', 'downloading', 'verifying', 'installing'].includes(phase);
      aboutBtn.textContent = phase === 'available' ? '下载 ' + available
        : phase === 'pending_restart' ? '安装并重启'
        : phase === 'downloading' ? '下载中…'
        : phase === 'verifying' ? '校验中…'
        : phase === 'installing' ? '安装中…'
        : phase === 'checking' ? '检查中…' : '检查更新';
    }
  }
  async function refresh() {
    try { render(await api('status')); } catch (_) { /* 后端未就绪时静默 */ }
  }
  function startPolling() {
    if (polling) return;
    polling = setInterval(async () => {
      await refresh();
      if (!status || !['checking', 'downloading', 'verifying', 'installing'].includes(status.phase)) {
        clearInterval(polling); polling = null;
      }
    }, 600);
  }
  async function act(action, opts) {
    const silent = !!(opts && opts.silent);
    const resultEl = $('#yanbanAboutUpdateResult');
    const btnEl = $('#yanbanAboutUpdateBtn');
    if (action === 'check') {
      if (resultEl) resultEl.textContent = '正在检查更新…';
      if (btnEl) { btnEl.disabled = true; btnEl.textContent = '检查中…'; }
      if (!silent) toast('正在检查更新…');
    }
    try {
      render(await api(action)); startPolling();
      if (action === 'check' && status && !silent) {
        if (status.phase === 'latest') toast('已是最新版本（' + status.current_version + '）');
        else if (status.phase === 'available') toast('发现新版本 ' + status.available_version);
        else if (status.phase === 'failed') toast(status.error || '检查更新失败');
      }
    } catch (e) {
      const msg = '检查更新失败：' + String(e.message || e);
      if (resultEl) resultEl.textContent = msg;
      if (btnEl) { btnEl.disabled = false; btnEl.textContent = '检查更新'; }
      if (!silent) toast(msg);
    }
  }
  async function activate(event) {
    if (event) { event.stopPropagation(); event.preventDefault(); }
    if (!status) { await refresh(); if (!status) return; }
    if (status.phase === 'downloading' || status.phase === 'verifying') {
      button.classList.toggle('tip-open'); return;
    }
    if (status.phase === 'available') { await act('download'); return; }
    if (status.phase === 'pending_restart') {
      const overlay = $('#restartOverlay');
      if (overlay) { overlay.classList.add('show'); overlay.removeAttribute('aria-hidden'); }
      await act('install');
      if (status && status.phase === 'failed' && overlay) {
        overlay.classList.remove('show'); overlay.setAttribute('aria-hidden', 'true');
      }
      return;
    }
    if (status.phase === 'failed') { await act('check'); }
  }
  if (button) {
    document.addEventListener('click', (e) => { if (!button.contains(e.target)) button.classList.remove('tip-open'); });
    button.addEventListener('mouseleave', () => button.classList.remove('tip-open'));
    button.addEventListener('click', activate);
    button.addEventListener('keydown', (e) => { if (e.key === 'Enter' || e.key === ' ') activate(e); });
  }

  window.__yanbanAboutHtml = function () {
    const version = (status && status.current_version) || window.__yanbanVersion || '读取中…';
    return '<div class="sm-section"><h3>检查更新</h3>' +
      '<div class="wb-card">' +
      '<div class="wb-row"><div><div class="wb-label">研伴</div>' +
      '<div class="wb-desc">当前版本由程序提供，不写死在界面里。</div></div>' +
      '<div class="wb-ctrl"><span class="sm-value" data-yanban-version="">' + escape(version) + '</span></div></div>' +
      '<div class="wb-row"><div><div class="wb-label">检查更新</div>' +
      '<div class="wb-desc" id="yanbanAboutUpdateResult">' + escape(status ? aboutText(status) : '通过 GitHub 官方通道检查是否有新版本。启动后也会自动检查一次。') + '</div></div>' +
      '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" id="yanbanAboutUpdateBtn">检查更新</button></div></div>' +
      '</div></div>';
  };
  document.addEventListener('click', (e) => {
    if (e.target && e.target.id === 'yanbanAboutUpdateBtn') {
      if (!status || ['idle', 'latest', 'failed'].includes(status.phase)) act('check');
      else activate(e);
    }
  });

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
    const close = () => {
      cl.classList.add('closing');
      setTimeout(() => { cl.classList.remove('show', 'closing'); cl.setAttribute('aria-hidden', 'true'); }, 150);
      api('whatsnew-ack').catch(() => {});
    };
    const ok = $('#clOk'), x = $('#clClose');
    if (ok) ok.onclick = close;
    if (x) x.onclick = close;
    cl.addEventListener('click', (e) => { if (e.target === cl) close(); }, { once: true });
  }

  refresh();
  setTimeout(() => { act('check', { silent: true }); }, 3000);
  window.__yanbanUpdate = { status: () => status, refresh, check: () => act('check'),
    activate: async () => {
      if (!status) await refresh();
      const phase = status && status.phase;
      if (['available', 'pending_restart', 'failed', 'downloading', 'verifying'].includes(phase)) { await activate(); return; }
      if (['checking', 'installing'].includes(phase)) return;
      toast('正在检查更新…');
      await act('check');
      if (status && status.phase === 'latest') toast('已是最新版本（' + status.current_version + '）');
    } };
})();
