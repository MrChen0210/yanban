/* 引导页 + 设置壳精修的配套注入（样式见 guide-settings.css）。
   只做两件事，不改任何业务逻辑：
   1. 登录 / 连接助理 / 设置模型三段引导顶部加统一进度；
   2. 设置主区标当前页（供 CSS 区分并行批次的页面），并给未改页加页头。
   模型 / 助理 / 浏览器 / 设备 / 关于（升级）页不加页头、内容区不归本文件管。 */
(function () {
  'use strict';

  /* ---------- 1. 引导三段进度 ---------- */
  var STEPS = ['登录', '连接助理', '设置模型'];
  function progressHtml(current) {
    var parts = ['<div class="gs-brand"><img src="yanban-icon.png" alt=""><span>研伴</span></div>',
                 '<div class="gs-steps" aria-label="引导进度">'];
    STEPS.forEach(function (label, i) {
      var n = i + 1;
      var cls = n === current ? ' cur' : (n < current ? ' done' : '');
      var mark = n < current
        ? '<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m4.5 12.5 5 5 10-11"/></svg>'
        : String(n);
      if (i) parts.push('<span class="gs-step-line" aria-hidden="true"></span>');
      parts.push('<span class="gs-step' + cls + '"' + (n === current ? ' aria-current="step"' : '') +
                 '><i>' + mark + '</i><span>' + label + '</span></span>');
    });
    parts.push('</div>');
    return parts.join('');
  }
  function injectProgress(modalSelector, current) {
    var modal = document.querySelector(modalSelector);
    if (!modal || modal.querySelector(':scope > .gs-progress')) return;
    var bar = document.createElement('div');
    bar.className = 'gs-progress';
    bar.innerHTML = progressHtml(current);
    modal.insertBefore(bar, modal.firstChild);
  }
  injectProgress('.login-modal', 1);
  injectProgress('#asstGuideModal', 2);
  injectProgress('#setupModal', 3);

  /* ---------- 2. 设置：当前页标记 + 未改页页头 ---------- */
  var PARALLEL_PAGES = { providers: 1, assistant: 1, browser: 1, devices: 1, about: 1 };
  var PAGE_DESC = {
    general: '语言、主题与日常偏好，改动即时生效。',
    account: '管理你的资料与绑定账号。',
    appearance: '选择界面主题与强调色。',
    personal: '告诉研伴怎么称呼你、用什么语气回复。',
    memory: '研伴记住的内容，以及它如何从对话里学习。',
    agent: '智能体的默认行为与可用应用。',
    flow: '对话的展示方式与过程细节。',
    data: '归档、导出与清理你的数据。',
    help: '使用指南与问题反馈。'
  };
  var main = document.getElementById('settingsMain');
  var nav = document.getElementById('settingsNav');
  if (!main || !nav) return;

  function currentPage() {
    var active = nav.querySelector('.sm-item.active');
    return active ? (active.dataset.page || active.dataset.id || '') : '';
  }
  function syncPage() {
    var id = currentPage();
    if (!id) return;
    if (main.dataset.page !== id) main.dataset.page = id;
    if (PARALLEL_PAGES[id]) return;
    if (main.querySelector(':scope > .gs-page-head')) return;
    var active = nav.querySelector('.sm-item.active');
    var title = active ? (active.dataset.label || active.textContent.replace(/Beta/g, '').trim()) : '';
    if (!title) return;
    var head = document.createElement('div');
    head.className = 'gs-page-head';
    var h = document.createElement('h3');
    h.textContent = title;
    head.appendChild(h);
    if (PAGE_DESC[id]) {
      var p = document.createElement('p');
      p.textContent = PAGE_DESC[id];
      head.appendChild(p);
    }
    main.insertBefore(head, main.firstChild);
    /* 页内首个小节标题与页头同名时藏掉，避免「数据管理 / 数据管理」叠两遍 */
    var dup = main.querySelector(':scope > .sm-section > h3');
    if (dup && dup.textContent.trim() === title) dup.style.display = 'none';
  }
    /* 观察回调是微任务、赶在绘制前，换页当帧就标对页，不会闪一帧错样式；
     插入页头触发的二次回调会被上面的查重挡住，不会循环。 */
  new MutationObserver(syncPage).observe(main, { childList: true });
  syncPage();
})();
