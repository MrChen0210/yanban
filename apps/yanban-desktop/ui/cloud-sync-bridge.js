/* 研伴微信扫码登录优先 + 桌面↔小程序云端同步桥接（v2）。
 * 仅在真实 Wails 桌面端启用；纯前端预览（preview=1 / localhost / file://）不发起真实轮询。 */
(() => {
  'use strict';
  if (window.__YANBAN_CLOUD_SYNC_BRIDGE_V2__) return;
  window.__YANBAN_CLOUD_SYNC_BRIDGE_V2__ = true;

  const qs = new URLSearchParams(location.search);
  const host = String(location.hostname || '');
  const isRealWails = qs.get('preview') !== '1' && !['localhost', '127.0.0.1', ''].includes(host);
  const LAST_SYNC_KEY = 'yanban-miniapp-last-sync';
  const EXACT_KEYS = [
    'yanban-local-uploads-v1', 'yanban-pinned-projects', 'yanban-orch-recent-windows',
    // 跨设备同步：协调助理配置、归档标记、Bot 工坊模板库（都是纯 JSON，不含凭据）
    'yanban-default-lead', 'yanban-archive-projects-v1', 'yanban-archive-winflags-v1', 'yanban-archive-convflags-v1',
    'yanban-global-bots-v1'
  ];
  const PREFIXES = [
    'yanban-proj-root-', 'yanban-proj-windows-', 'yanban-proj-window-tombstones-',
    'yanban-proj-folders-', 'yanban-proj-meta-',
    'yanban-orch-windows-', 'yanban-orch-rooms-', 'yanban-orch-bots-', 'yanban-orch-msgs-', 'yanban-proj-files-',
    'yanban-orch-rec-', 'yanban-project-lead-'
  ];

  function allowedKey(k) {
    return EXACT_KEYS.indexOf(k) >= 0 || PREFIXES.some((p) => k.indexOf(p) === 0);
  }

  function collectUI() {
    const out = {};
    try {
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (!k || !allowedKey(k)) continue;
        let raw = localStorage.getItem(k);
        if (raw == null) continue;
        if (k === 'yanban-local-uploads-v1') {
          // 只同步用户真实上传，不上传界面预置的两条演示种子数据。
          try {
            const list = JSON.parse(raw);
            if (Array.isArray(list)) {
              const real = list.filter((u) => u && u.id !== 'u-seed-1' && u.id !== 'u-seed-2');
              raw = JSON.stringify(real);
            }
          } catch (_) { /* 后端再做安全校验 */ }
        }
        if (raw.length <= 7.5 * 1024 * 1024) out[k] = raw;
      }
    } catch (_) {}
    return out;
  }

  function mergeTombstonesJSON(oldRaw, newRaw) {
    try {
      const a = JSON.parse(oldRaw || '[]');
      const b = JSON.parse(newRaw || '[]');
      if (!Array.isArray(b)) return newRaw;
      const byId = {};
      (Array.isArray(a) ? a : []).concat(b).forEach((t) => {
        if (!t || t.id == null) return;
        const id = String(t.id);
        if (!byId[id]) byId[id] = { id, name: String(t.name || ''), deletedAt: Number(t.deletedAt) || 0 };
        else byId[id].deletedAt = Math.max(byId[id].deletedAt, Number(t.deletedAt) || 0);
      });
      const out = Object.keys(byId).map((k) => byId[k]).sort((x, y) => x.deletedAt - y.deletedAt).slice(-200);
      return JSON.stringify(out);
    } catch (_) {
      return newRaw;
    }
  }

  function hasOpenDialog() {
    try {
      const nodes = document.querySelectorAll('.orch-modal-mask, [role="dialog"][aria-modal="true"], .pe-modal-mask');
      for (let i = 0; i < nodes.length; i++) {
        const el = nodes[i];
        const st = window.getComputedStyle(el);
        if (!el.hidden && st.display !== 'none' && st.visibility !== 'hidden') return true;
      }
    } catch (_) {}
    return false;
  }

  let refreshTimer = null;
  let lastRefreshAt = 0;
  async function refreshAfterSync() {
    if (!isRealWails) return;
    lastRefreshAt = Date.now();
    try {
      const refreshBtn = document.getElementById('libRefreshBtn');
      if (refreshBtn && refreshBtn.offsetParent !== null) refreshBtn.click();
      window.dispatchEvent(new CustomEvent('yanban:proj-files-changed', { detail: {} }));
      window.dispatchEvent(new CustomEvent('yanban-cloudsync-applied'));
      // 同步拿到的归档标记 / Bot 工坊 / 协调助理配置直接生效：刷新对应界面
      try { if (window.YanbanArchive && typeof window.YanbanArchive.refreshAll === 'function') window.YanbanArchive.refreshAll(); } catch (_) {}
      try { if (window.YanbanBotHub && typeof window.YanbanBotHub.reload === 'function') window.YanbanBotHub.reload(); } catch (_) {}

      // 1) 拉取后端最新项目列表并更新前端内存项目池（含 windows / tombstones / bots）。
      let freshList = null;
      try {
        const res = await fetch('/migration/projects', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'list' }), cache: 'no-store'
        });
        const data = await res.json().catch(() => null);
        const arr = Array.isArray(data) ? data : (data && (data.projects || data.items)) || null;
        if (Array.isArray(arr)) freshList = arr.filter((p) => p && p.id && p.id !== 'default-project');
      } catch (_) {}

      if (Array.isArray(freshList)) {
        const prev = Array.isArray(window.__orchProjects) ? window.__orchProjects : [];
        const byId = {};
        const order = [];
        freshList.forEach((p) => {
          const id = String(p.id);
          if (!byId[id]) order.push(id);
          byId[id] = p;
        });
        prev.forEach((p) => {
          if (!p || p.id == null) return;
          const id = String(p.id);
          if (!byId[id]) { order.push(id); byId[id] = p; }
        });
        const next = order.map((id) => byId[id]);
        window.__orchProjects = next;
        if (window.__orch && typeof window.__orch === 'object') window.__orch._projectList = next;
      }

      try { if (typeof window.__refreshSideTree === 'function') window.__refreshSideTree(); } catch (_) {}
      try { if (typeof window.__refreshSideBots === 'function') window.__refreshSideBots(); } catch (_) {}

      // 2) 若用户正打开项目工作区：无编辑弹窗时用后端最新项目重载当前窗口，并保留未发送草稿。
      const page = document.getElementById('projectsPage');
      const dbg = window.__orchDebug;
      const st = dbg && dbg.state;
      if (Array.isArray(freshList) && page && page.classList.contains('orch-on') && st && st.projId &&
          typeof window.__orchOpen === 'function' && !hasOpenDialog()) {
        const curPid = String(st.projId);
        const freshP = freshList.filter((p) => String(p.id) === curPid)[0];
        if (freshP) {
          const curWid = st.activeWindowId || st.activeRoomId || '';
          const input = document.getElementById('orchInput');
          if (input && typeof input.value === 'string' && curWid) {
            st._drafts = st._drafts || {};
            st._drafts[curPid + ':' + curWid] = input.value;
          }
          window.__orchOpen(freshP, { windowId: curWid });
          if (input && st._drafts && curWid) {
            const newInput = document.getElementById('orchInput');
            const draft = st._drafts[curPid + ':' + curWid];
            if (newInput && typeof draft === 'string' && newInput.value !== draft) newInput.value = draft;
          }
        }
      }
    } catch (_) { /* 刷新失败不影响下一轮同步 */ }
  }

  function scheduleRefreshAfterSync(immediate) {
    if (!isRealWails) return;
    if (immediate && Date.now() - lastRefreshAt > 8000) {
      refreshAfterSync();
      return;
    }
    if (refreshTimer) return;
    refreshTimer = setTimeout(() => {
      refreshTimer = null;
      refreshAfterSync();
    }, 4000);
  }

  function applyUI(ui) {
    if (!ui || typeof ui !== 'object') return false;
    let changed = false;
    try {
      Object.keys(ui).forEach((k) => {
        if (!allowedKey(k) || typeof ui[k] !== 'string') return;
        let next = ui[k];
        if (k.indexOf('yanban-proj-window-tombstones-') === 0) {
          next = mergeTombstonesJSON(localStorage.getItem(k), next);
        }
        if (localStorage.getItem(k) !== next) {
          try { localStorage.setItem(k, next); changed = true; } catch (_) {}
        }
      });
      if (changed) scheduleRefreshAfterSync(false);
    } catch (_) {}
    return changed;
  }

  function buildSyncPayload() {
    return { action: 'sync-push', ui: collectUI() };
  }

  async function postJSON(url, body, timeoutMs) {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), timeoutMs || 120000);
    try {
      const res = await fetch(url, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body), signal: ctrl.signal
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok || data.ok === false) {
        const err = new Error(data.message || data.error || ('HTTP ' + res.status));
        err.code = data.error_code || '';
        throw err;
      }
      return data;
    } finally {
      clearTimeout(timer);
    }
  }

  const state = { loggedIn: false, running: false, lastRunAt: 0, lastAccount: '', timer: null, started: false };

  async function isLoggedIn() {
    const res = await fetch('/migration/auth/session', { cache: 'no-store' });
    if (!res.ok) return false;
    const data = await res.json().catch(() => ({}));
    return Boolean(data && (data.logged_in || data.wechat_logged_in));
  }

  async function syncNow(opts) {
    const manual = !!(opts && opts.manual);
    if (state.running) return { skipped: true };
    if (!manual && Date.now() - state.lastRunAt < 12000) return { skipped: true };
    state.running = true;
    try {
      if (!(await isLoggedIn())) {
        state.loggedIn = false;
        return { loggedIn: false };
      }
      const data = await postJSON('/migration/mobile/sync-status', buildSyncPayload(), 180000);
      state.lastRunAt = Date.now();
      if (data.last_sync_ms) {
        try { localStorage.setItem(LAST_SYNC_KEY, String(Date.now())); } catch (_) {}
        const dbg = window.__pjwDebug && window.__pjwDebug.syncState;
        if (dbg) { dbg.lastAt = Date.now(); dbg.justDone = !(Array.isArray(data.conflicts) && data.conflicts.length); }
      }
      const uiChanged = applyUI(data.ui);
      if (uiChanged || Number(data.downloaded || 0) > 0 || Number(data.deleted || 0) > 0 || Number(data.uploaded || 0) > 0) {
        scheduleRefreshAfterSync(true);
      }
      return data;
    } finally {
      state.running = false;
    }
  }

  async function tick() {
    try {
      const logged = await isLoggedIn();
      const becameLoggedIn = logged && !state.loggedIn;
      state.loggedIn = logged;
      if (becameLoggedIn) {
        state.lastRunAt = 0;
        await syncNow();
      } else if (logged && document.visibilityState === 'visible' && Date.now() - state.lastRunAt >= 60000) {
        await syncNow();
      }
    } catch (_) { /* 网络波动不打扰桌面使用 */ }
  }

  // ---- 保留原左右两栏登录弹窗，仅轻量更新右侧微信扫码区文案 ----

  function polishQRPanel() {
    const right = document.querySelector('.login-modal .login-right');
    if (!right) return;
    const note = right.querySelector('.login-qr-note');
    if (note && note.textContent !== '小程序确认后自动同步头像昵称与云端对话、文件、资料库') {
      note.textContent = '小程序确认后自动同步头像昵称与云端对话、文件、资料库';
    }
    const sub = right.querySelector('.login-qr-sub');
    if (sub && sub.textContent !== '微信扫一扫，在「研伴」小程序里确认登录') {
      sub.textContent = '微信扫一扫，在「研伴」小程序里确认登录';
    }
  }

  function start() {
    polishQRPanel();
    const overlay = document.getElementById('loginOverlay');
    if (overlay) {
      new MutationObserver(polishQRPanel).observe(overlay, { attributes: true, childList: true, subtree: true });
    }
    if (!isRealWails) return;
    setTimeout(() => { tick(); }, 1800);
    state.timer = setInterval(tick, 12000);
    window.addEventListener('online', () => setTimeout(() => { state.lastRunAt = 0; tick(); }, 1000));
    window.addEventListener('focus', () => { if (Date.now() - state.lastRunAt >= 45000) tick(); });
  }

  window.YanbanCloudSync = { collectUI, buildSyncPayload, syncNow, applyUI, refreshAfterSync };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
