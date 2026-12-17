/* =====================================================================
 * 研伴 1.2.0 · 移动端（Android）交互壳 —— 工作流 B
 * 构建：底部 Tab 导航 / 独立全屏会话列表 / 首页横向快捷标签 / 键盘让位。
 * 仅增强移动端 DOM，不改变任何已有 IPC/业务逻辑；复用 recent.js 渲染的
 * #task-list、app.js 的 setView/openPanel、preferences.js 的 ModelUI 设置面板。
 * 最后加载，确保依赖（$ / setView / activePanel / ModelUI）就绪。
 * ===================================================================== */
(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const narrow = window.matchMedia('(max-width: 760px), (max-height: 500px) and (pointer: coarse)');
  const app = $('app');
  if (!app) return;

  // app.js 的 UI 函数通过末尾的 window.YanbanUI 显式导出；这里做多级兜底，
  // 避免依赖“函数声明是否挂到 window”的实现细节。
  const getUI = () => window.YanbanUI || {};
  const doSetView = (panel) => {
    const y = getUI();
    if (typeof y.setView === 'function') return y.setView(panel);
    if (typeof setView === 'function') return setView(panel);
    if (typeof window.setView === 'function') return window.setView(panel);
  };
  const doOpenPanel = (panel) => {
    const y = getUI();
    if (typeof y.openPanel === 'function') return y.openPanel(panel);
    if (typeof openPanel === 'function') return openPanel(panel);
    if (typeof window.openPanel === 'function') return window.openPanel(panel);
  };
  const doSyncSend = () => {
    const y = getUI();
    if (typeof y.syncComposerSend === 'function') return y.syncComposerSend();
    if (typeof syncComposerSend === 'function') return syncComposerSend();
    if (typeof window.syncComposerSend === 'function') return window.syncComposerSend();
  };
  const doStartNew = () => {
    const y = getUI();
    if (typeof y.startNew === 'function') return y.startNew();
    const nt = $('new-task');
    if (nt) return nt.click();
  };

  /* ---------------- 1) 底部 Tab 导航（首页 / 会话 / 专家 / 设置） ---------------- */
  const TABS = [
    { key: 'home', label: '首页', svg: '<path d="M4 11.2 12 4l8 7.2M6 10v10h12V10"/>' },
    { key: 'sessions', label: '会话', svg: '<path d="M4 5.5h16v11H9l-4 3.5v-3.5H4z"/>' },
    { key: 'experts', label: '专家', use: '#nav-experts-icon' },
    { key: 'settings', label: '设置', use: '#nav-settings-icon' },
  ];
  const tabbar = document.createElement('nav');
  tabbar.id = 'tabbar';
  tabbar.setAttribute('aria-label', '主导航');
  const tabEls = {};
  for (const t of TABS) {
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'tab';
    b.dataset.tab = t.key;
    b.setAttribute('aria-label', t.label);
    const icon = t.use
      ? '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><use href="' + t.use + '"/></svg>'
      : '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + t.svg + '</svg>';
    b.innerHTML = icon + '<span class="tab-label">' + t.label + '</span>';
    b.addEventListener('click', () => onTab(t.key));
    tabEls[t.key] = b;
    tabbar.appendChild(b);
  }
  app.appendChild(tabbar);

  function setActive(key) {
    for (const k in tabEls) tabEls[k].classList.toggle('active', k === key);
  }

  /* ---------------- 2) 独立全屏会话列表 ---------------- */
  const sessions = document.createElement('section');
  sessions.id = 'mobile-sessions';
  sessions.setAttribute('aria-label', '会话列表');
  sessions.innerHTML =
    '<div class="ms-head"><strong class="ms-title">会话</strong>' +
    '<button class="ms-new" type="button" aria-label="新建任务" title="新建任务">＋</button></div>' +
    '<div class="ms-tools"></div>' +
    '<div class="ms-scroll" id="mobile-sessions-list"></div>';
  app.appendChild(sessions);
  const msTools = sessions.querySelector('.ms-tools');
  const msScroll = $('mobile-sessions-list');
  sessions.querySelector('.ms-new').addEventListener('click', () => {
    closeSessions();
    doStartNew();
    setActive('home');
  });

  // 记录被移动的“最近对话”节点，关闭时原位还原，避免破坏侧栏。
  let moved = [];
  function moveInto(node, parent, before) {
    if (!node || !parent) return;
    moved.push({ node, parent: node.parentNode, next: node.nextSibling });
    parent.insertBefore(node, before || null);
  }
  function restoreMoved() {
    for (let i = moved.length - 1; i >= 0; i--) {
      const m = moved[i];
      if (m.parent) m.parent.insertBefore(m.node, m.next);
    }
    moved = [];
  }
  function openSessions() {
    if (!moved.length) {
      moveInto($('recent-toolbar'), msTools, null);
      moveInto($('recent-label'), msScroll, msScroll.firstChild);
      moveInto($('recent-summary'), msScroll, msScroll.firstChild);
      moveInto($('task-list'), msScroll, null);
      moveInto($('archived-toggle'), msScroll, null);
    }
    sessions.classList.add('open');
    setActive('sessions');
  }
  function closeSessions() {
    if (!sessions.classList.contains('open')) return;
    sessions.classList.remove('open');
    restoreMoved();
    syncActiveFromWorkspace();
  }
  // 点击会话行进入对话后关闭会话页（recent.js 的点击处理先执行）。
  sessions.addEventListener('click', (e) => {
    if (e.target.closest('.task-item')) setTimeout(closeSessions, 0);
  }, true);

  /* ---------------- 3) 首页横向快捷标签 ---------------- */
  const intro = document.querySelector('.home-intro');
  if (intro) {
    const tags = document.createElement('nav');
    tags.className = 'quick-tags';
    tags.setAttribute('aria-label', '快捷开始');
    const PROMPTS = [
      ['整理资料', '帮我整理这些资料，提炼成要点：'],
      ['写段代码', '帮我写一段代码，需求是：'],
      ['做个计划', '帮我制定一个分步骤的执行计划：'],
      ['总结要点', '请把下面内容总结成要点：'],
      ['翻译成英文', '请把下面的内容翻译成英文：'],
      ['解释一下', '请解释一下这个概念：'],
    ];
    for (const [label, prefix] of PROMPTS) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'tag';
      b.textContent = label;
      b.addEventListener('click', () => {
        const inp = $('input');
        if (!inp) return;
        inp.value = prefix;
        inp.focus();
        try { inp.setSelectionRange(inp.value.length, inp.value.length); } catch (_) {}
        doSyncSend();
      });
      tags.appendChild(b);
    }
    intro.appendChild(tags);
  }

  /* ---------------- 4) Tab 点击行为 ---------------- */
  function onTab(key) {
    if (key === 'home') {
      closeSessions();
      setActive('home');
      // 无 current task 时 setView(null) 落到首页；有 current task 时显示当前对话（不强制清空）。
      doSetView(null);
    } else if (key === 'sessions') {
      openSessions();
    } else if (key === 'experts') {
      closeSessions();
      setActive('experts');
      doOpenPanel('ecosystem');
    } else if (key === 'settings') {
      closeSessions();
      setActive('settings');
      if (window.ModelUI && window.ModelUI.openSettings) window.ModelUI.openSettings('general');
      else doOpenPanel('settings');
    }
  }

  /* ---------------- 5) Tab 高亮与视图同步 ---------------- */
  function syncActiveFromWorkspace() {
    if (sessions.classList.contains('open')) { setActive('sessions'); return; }
    const overlay = $('settings-overlay');
    if (overlay && !overlay.classList.contains('hidden')) { setActive('settings'); return; }
    const ws = $('workspace');
    const cls = ws ? ws.className : '';
    if (cls.indexOf('is-panel') !== -1) {
      const y = getUI();
      const ap = (typeof y.activePanel === 'function') ? y.activePanel : (typeof window.activePanel === 'function' ? window.activePanel : null);
      const panel = ap ? ap() : null;
      setActive(panel === 'ecosystem' ? 'experts' : null);
    } else {
      setActive('home');
    }
  }
  const ws = $('workspace');
  if (ws) new MutationObserver(syncActiveFromWorkspace).observe(ws, { attributes: true, attributeFilter: ['class'] });
  const overlay = $('settings-overlay');
  if (overlay) new MutationObserver(syncActiveFromWorkspace).observe(overlay, { attributes: true, attributeFilter: ['class'] });
  syncActiveFromWorkspace();

  /* ---------------- 6) 键盘兜底：Tauri WebView 不随键盘收缩 100dvh 时，
       用 visualViewport 估算键盘高度并撑起 #app 底部内边距，使 composer/发送键上移可见。
       同时兼容“布局视口已自行收缩(100dvh 生效)”的设备，避免重复补偿；首页无键盘态不误判。 ---------------- */
  const getVV = () => (window.visualViewport || null);
  const input = $('input');
  let baseInner = window.innerHeight;
  let baseVV = (() => { const v = getVV(); return v ? (v.height + v.offsetTop) : window.innerHeight; })();

  function resetKeyboard() {
    document.documentElement.style.setProperty('--kb-height', '0px');
    document.body.classList.remove('kbd-open');
    baseInner = Math.max(baseInner, window.innerHeight);
    const v = getVV();
    baseVV = Math.max(baseVV, v ? (v.height + v.offsetTop) : window.innerHeight);
  }

  function recomputeKeyboard() {
    const curInner = window.innerHeight;
    const v = getVV();
    const curVV = v ? (v.height + v.offsetTop) : curInner;
    const vvKb = Math.max(0, baseVV - curVV);          // 键盘在视觉视口上的占位
    const layoutKb = Math.max(0, baseInner - curInner); // 布局视口已自行收缩（100dvh 已处理）的量
    const kb = Math.max(0, vvKb - layoutKb);           // 仍需用底部内边距兜底的高度
    const open = vvKb > 80;                            // 阈值 80px，避免无键盘态误判
    if (!open) { baseVV = Math.max(baseVV, curVV); baseInner = Math.max(baseInner, curInner); }
    document.documentElement.style.setProperty('--kb-height', (open ? Math.round(kb) : 0) + 'px');
    document.body.classList.toggle('kbd-open', open && narrow.matches);
  }

  const vv = getVV();
  if (vv) {
    vv.addEventListener('resize', recomputeKeyboard, { passive: true });
    vv.addEventListener('scroll', recomputeKeyboard, { passive: true });
  }
  window.addEventListener('resize', recomputeKeyboard);
  window.addEventListener('orientationchange', () => {
    baseInner = window.innerHeight;
    const v = getVV();
    baseVV = v ? (v.height + v.offsetTop) : window.innerHeight;
    setTimeout(recomputeKeyboard, 350);
  });
  if (input) {
    input.addEventListener('focus', () => { if (narrow.matches) setTimeout(recomputeKeyboard, 300); });
    input.addEventListener('blur', () => setTimeout(resetKeyboard, 60));
  }
  narrow.addEventListener('change', () => {
    if (!narrow.matches) { resetKeyboard(); closeSessions(); }
  });
  recomputeKeyboard();

  // 供其它脚本/测试调用
  window.MobileShell = { openSessions, closeSessions, setActive };
})();
