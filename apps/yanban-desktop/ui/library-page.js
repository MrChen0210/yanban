/* 资料库（纯前端重设）：只聚焦「任务成果」与「本地上传」两类文件 + 最近合并视图。
 * 任务成果按 项目文件夹 → 窗口子文件夹 → 文件 三层展示，本地窗口产物与任务产物实时合并。
 * 不改 Go 后端；上传文件元数据与小文件内容存 localStorage 供纯前端演示。 */
(() => {
  'use strict';
  if (window.__YANBAN_LIBRARY_PAGE_V1__) return;
  window.__YANBAN_LIBRARY_PAGE_V1__ = true;

  const LS_KEY = 'yanban-library-uploads-v1';
  const now = Date.now();
  let section = null;
  let artifacts = [];
  let projectsCache = [];
  let uploads = [];
  let loading = false;
  const view = { tab: 'recent', layout: 'list', group: 'all', query: '', type: 'all', sortBy: 'time', sortDir: 'desc' };
  const opened = new Map();
  function markOpened(key) {
    opened.set(key, Date.now());
    if (view.tab === 'recent' && section && !section.hidden) renderMain();
  }
  let panelReady = false;
  const hasPanel = it => panelReady && it.origin === 'artifact' && it.raw.versions?.length > 0;
  function syncArtifacts(items) {
    artifacts = items;
    panelReady = true;
    if (section && !section.hidden && !loading) renderMain();
  }
  const expanded = new Set();
  const filterCollapsed = new Set();
  let expandedInit = false;
  let lastFiltering = false;

  const ICON = {
    clock: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="8.2"/><path d="M12 7.5V12l3 1.8"/></svg>',
    tasks: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3.5" y="5" width="17" height="14" rx="2.5"/><path d="M3.5 9.5h17M8 9.5V19"/></svg>',
    upload: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 16V4.5M7.5 8.5 12 4l4.5 4.5"/><path d="M4 15v3a1.8 1.8 0 0 0 1.8 1.8h12.4A1.8 1.8 0 0 0 20 18v-3"/></svg>',
    search: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="10.8" cy="10.8" r="6.5"/><path d="m16 16 4.2 4.2"/></svg>',
    refresh: '<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M19 8a7.5 7.5 0 0 0-13-1.5L3.5 9M3.5 4.5V9H8M5 16a7.5 7.5 0 0 0 13 1.5l2.5-2.5M20.5 19.5V15H16"/></svg>',
    chevR: '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 5 7 7-7 7"/></svg>',
    chevD: '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="m5 9 7 7 7-7"/></svg>',
    folder: '<svg width="22" height="22" viewBox="0 0 24 24" aria-hidden="true"><path d="M2.5 6.6A2.1 2.1 0 0 1 4.6 4.5h4.8l2.1 2.2h7.9a2.1 2.1 0 0 1 2.1 2.1v1.2H2.5V6.6Z" fill="#2B9BF0"/><rect x="2.5" y="7.5" width="19" height="12" rx="2.3" fill="#58BDFF"/></svg>',
    monitor: '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4.5" width="18" height="13" rx="2"/><path d="M8 20.5h8M12 17.5v3"/></svg>',
    close: '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg>',
  };

  function toast(msg) { if (typeof window.toast === 'function') window.toast(msg); }
  function esc(s) { return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }

  function fmtDate(ms) {
    const d = new Date(Number(ms) || Date.now());
    return d.getFullYear() + '/' + String(d.getMonth() + 1).padStart(2, '0') + '/' + String(d.getDate()).padStart(2, '0');
  }
  function fmtSize(bytes) {
    const n = Number(bytes) || 0;
    if (!n) return '';
    if (n < 1024) return n + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1024 / 1024).toFixed(1) + ' MB';
  }
  function toDataUrl(text, mime) {
    return 'data:' + (mime || 'text/plain') + ';charset=utf-8;base64,' + btoa(unescape(encodeURIComponent(text)));
  }
  function dataUrlText(dataUrl) {
    try {
      const b64 = String(dataUrl || '').split(',')[1] || '';
      const bin = atob(b64);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      return new TextDecoder('utf-8').decode(bytes);
    } catch (e) { return ''; }
  }

  function catOfExt(name) {
    const m = String(name || '').match(/\.([a-z0-9]+)$/i);
    const e = m ? m[1].toLowerCase() : '';
    if (['csv', 'xlsx', 'xls', 'tsv'].includes(e)) return 'sheet';
    if (['html', 'htm', 'py', 'js', 'ts', 'json', 'css', 'java', 'c', 'cpp', 'sh'].includes(e)) return 'code';
    if (['png', 'jpg', 'jpeg', 'gif', 'svg', 'webp'].includes(e)) return 'image';
    if (['ppt', 'pptx'].includes(e)) return 'slides';
    return 'doc';
  }
  function artifactFileName(a) {
    const t = String(a.title || '未命名文件');
    if (/\.[a-z0-9]{2,5}$/i.test(t)) return t;
    const map = { web: '.html', sheet: '.csv', code: '.py', slides: '.pptx', doc: '.md', image: '.png' };
    return t + (map[a.kind] || '.md');
  }
  function taskGroupFor(a) {
    const known = {
      'art-3': ['研伴', '拉取 yanban 项目到本地'],
      'art-4': ['研伴', '拉取 yanban 项目到本地'],
      'art-1': ['研伴', '产品功能与交互优化'],
      'art-2': ['科研工作台', '渠道投放数据复盘'],
      'art-5': ['科研工作台', '年度总结汇报'],
    };
    if (known[a.id]) return known[a.id];
    return [a.project_name || a.project || '未关联项目', a.task_title || a.source_task || a.source || '未关联窗口'];
  }

  function readLsJson(key, fallback) {
    try { const raw = localStorage.getItem(key); return raw == null ? fallback : JSON.parse(raw); } catch (e) { return fallback; }
  }
  function findProjectObj(pid) {
    const hit = (projectsCache || []).find((p) => p && String(p.id) === String(pid));
    if (hit) return hit;
    try {
      const list = (window.__task6 && window.__task6.projects) ? (window.__task6.projects() || []) : (window.__orchProjects || []);
      return list.find((p) => p && String(p.id) === String(pid)) || null;
    } catch (e) { return null; }
  }
  function currentProjectName(pid, fallbackName) {
    const p = pid ? findProjectObj(pid) : null;
    return (p && p.name) || fallbackName || String(pid || '项目');
  }
  function isRealWailsBackend() {
    try { return new URLSearchParams(location.search).get('runtime') === 'wails' && !window.__YANBAN_PREVIEW_DEMO__; } catch (e) { return false; }
  }
  function readWindowsForPid(pid) {
    const p = findProjectObj(pid);
    if (isRealWailsBackend() && p && Array.isArray(p.windows) && p.windows.length) return p.windows;
    const fromLs = readLsJson('yanban-proj-windows-' + pid, null);
    if (Array.isArray(fromLs) && fromLs.length) return fromLs;
    if (p && Array.isArray(p.windows) && p.windows.length) return p.windows;
    const legacy = readLsJson('yanban-orch-rooms-' + pid, null);
    if (Array.isArray(legacy) && legacy.length) return legacy;
    return [];
  }
  function tombstoneMapFor(pid) {
    const arr = readLsJson('yanban-proj-window-tombstones-' + pid, []);
    const m = new Map();
    (Array.isArray(arr) ? arr : []).forEach((t) => { if (t && t.id != null) m.set(String(t.id), t); });
    const p = findProjectObj(pid);
    (p && Array.isArray(p.tombstones) ? p.tombstones : []).forEach((t) => {
      if (t && t.id != null && !m.has(String(t.id))) m.set(String(t.id), t);
    });
    return m;
  }
  function resolveWindowName(pid, wid, fallbackName) {
    const key = String(wid || '');
    const wins = readWindowsForPid(pid);
    const w = wins.find((x) => x && String(x.id) === key);
    if (w && w.name) return String(w.name);
    const tomb = tombstoneMapFor(pid).get(key);
    if (tomb) return String(tomb.name || fallbackName || '窗口') + '（已删除）';
    return String(fallbackName || wid || '未分组窗口');
  }
  function mainWindowIdFor(pid) {
    const wins = readWindowsForPid(pid);
    const m = wins.find((w) => w && w.isMain) || wins[0];
    return m ? String(m.id) : 'main';
  }

  function normArtifact(a) {
    const name = artifactFileName(a);
    const grp = taskGroupFor(a);
    const pid = String(a.project_id || a.projectId || '');
    const project = pid ? currentProjectName(pid, a.project_name || grp[0]) : String(a.project_name || a.project || grp[0]);
    const projectKey = pid || ('name:' + project);
    const wid = String(a.window_id || a.windowId || '');
    const rawWname = a.window_name || a.task_title || grp[1];
    const windowName = wid ? resolveWindowName(pid, wid, rawWname) : String(rawWname || '新任务成果');
    const windowKey = wid || ('name:' + windowName);
    const path = a.path || (a.meta && a.meta.path) || '';
    return {
      key: 'art:' + a.id, id: a.id, source: 'tasks', name, cat: catOfExt(name),
      sourceLabel: '任务成果', storage: '这台电脑', time: a.updatedAt || a.updated_at_ms || a.createdAt || a.created_at_ms || now,
      projectId: pid || projectKey, projectKey, project,
      windowId: wid || windowKey, windowKey, windowName, task: windowName,
      origin: 'artifact', path, raw: a,
    };
  }
  function normProjFiles() {
    const out = [];
    const prefix = 'yanban-proj-files-';
    const keys = [];
    try {
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (k && k.indexOf(prefix) === 0) keys.push(k);
      }
    } catch (e) {}
    keys.forEach((k) => {
      const pid = k.slice(prefix.length);
      const store = readLsJson(k, null);
      if (!store || !Array.isArray(store.files)) return;
      const mainWid = mainWindowIdFor(pid);
      store.files.forEach((f) => {
        if (!f || !f.path) return;
        if (!(f.windowId || f.isNew === true)) return;
        const wid = f.windowId ? String(f.windowId) : mainWid;
        const wname = resolveWindowName(pid, wid, f.windowName || wid);
        const pname = currentProjectName(pid, pid);
        const name = String(f.path).split('/').pop() || String(f.path);
        out.push({
          key: 'pf:' + pid + ':' + encodeURIComponent(f.path), id: 'pf:' + pid + ':' + f.path,
          source: 'tasks', isProjFile: true, origin: 'projFile', name, cat: catOfExt(name),
          sourceLabel: '项目文件', storage: '这台电脑', time: f.addedAt || f.updated_at_ms || now,
          projectId: pid, projectKey: pid, project: pname,
          windowId: wid, windowKey: wid, windowName: wname, task: wname,
          path: String(f.path), raw: f,
        });
      });
    });
    return out;
  }
  function allTaskItems() {
    const trash = view.tab === 'trash';
    const byId = new Map();
    for (const a of artifacts) {
      if (!a || !!(a.trashed || a.deleted_at_ms || a.deleted) !== trash) continue;
      byId.set(String(a.id), normArtifact(a));
    }
    const items = [...byId.values()];
    if (trash) return items;
    const key = it => JSON.stringify([it.projectKey, it.windowId, it.path]);
    const paths = new Set(items.filter(hasPanel).map(key));
    const local = normProjFiles().filter(it => !paths.has(key(it)));
    const localPaths = new Set(local.map(key));
    return items.filter(it => hasPanel(it) || !localPaths.has(key(it))).concat(local);
  }
  function normUpload(u) {
    const cat = catOfExt(u.name);
    return {
      key: 'up:' + u.id, id: u.id, source: 'uploads', name: u.name, cat,
      sourceLabel: '本地上传', storage: '这台电脑', time: u.mtime || now,
      raw: u,
    };
  }

  function seedUploads() {
    return [
      {
        id: 'u-seed-1', name: '课题实验数据汇总.csv', size: 186, mtime: now - 3600 * 1000 * 5,
        dataUrl: toDataUrl('样本编号,离子浓度(mg/L),pH,重复次数\nS-01,0.82,7.2,3\nS-02,1.15,7.4,3\nS-03,0.94,7.1,3\n', 'text/csv'),
      },
      {
        id: 'u-seed-2', name: '文献调研笔记.md', size: 342, mtime: now - 86400 * 1000 - 7200 * 1000,
        dataUrl: toDataUrl('# 文献调研笔记\n\n- 重点关注地下水中氟离子的迁移规律与吸附机理。\n- 对照组与实验组的 pH 需要保持一致。\n- 图表建议统一使用中文坐标轴标签。\n', 'text/markdown'),
      },
    ];
  }
  function loadUploads() {
    try {
      const raw = localStorage.getItem(LS_KEY);
      if (raw === null) {
        const seeds = seedUploads();
        localStorage.setItem(LS_KEY, JSON.stringify(seeds));
        return seeds;
      }
      const arr = JSON.parse(raw);
      return Array.isArray(arr) ? arr : [];
    } catch (e) { return seedUploads(); }
  }
  function saveUploads() {
    try { localStorage.setItem(LS_KEY, JSON.stringify(uploads)); }
    catch (e) { toast('浏览器本地存储空间不足，已仅保留小文件内容'); }
  }

  function iconBadge(item) {
    const c = item.cat;
    if (c === 'sheet') return '<span class="lib-fic" style="background:#E8F7EE;color:#1D9A50"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9"><rect x="4" y="4" width="16" height="16" rx="2"/><path d="M4 10h16M4 15h16M10 4v16"/></svg></span>';
    if (c === 'code') return '<span class="lib-fic" style="background:#EAF2FE;color:#2B7DE9"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="m8 7-5 5 5 5M16 7l5 5-5 5"/></svg></span>';
    if (c === 'image') return '<span class="lib-fic" style="background:#F2EBFE;color:#8B5CF6"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linejoin="round"><rect x="3.5" y="4.5" width="17" height="15" rx="2"/><circle cx="9" cy="9.5" r="1.6"/><path d="m4 17 5-5 4 4 3-3 4 4"/></svg></span>';
    if (c === 'slides') return '<span class="lib-fic" style="background:#FFF1E8;color:#EA7B2C"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round"><rect x="3.5" y="4.5" width="17" height="12" rx="2"/><path d="M12 16.5V21M8 21h8"/></svg></span>';
    return '<span class="lib-fic" style="background:#EAF2FE;color:#2B7DE9"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M6 3.5h8l4 4v13H6z"/><path d="M14 3.5v4h4M9 12h6M9 15.5h6"/></svg></span>';
  }

  function matches(it) {
    if (view.type !== 'all' && it.cat !== view.type) return false;
    const q = view.query.trim().toLowerCase();
    if (!q) return true;
    const rawTitle = it.raw && it.raw.task_title ? String(it.raw.task_title) : '';
    if (hasPanel(it) && window.ArtifactsUI.matches(it.raw, q)) return true;
    return (it.name + ' ' + it.sourceLabel + ' ' + (it.project || '') + ' ' + (it.windowName || '') + ' ' + (it.task || '') + ' ' + rawTitle).toLowerCase().includes(q);
  }
  function sortItems(list) {
    const arr = list.slice();
    arr.sort((a, b) => {
      let r = 0;
      if (view.sortBy === 'name') r = a.name.localeCompare(b.name, 'zh-CN');
      else r = (a.time || 0) - (b.time || 0);
      return view.sortDir === 'asc' ? r : -r;
    });
    return arr;
  }
  function initExpanded(groups) {
    if (expandedInit || !groups.length) return;
    expandedInit = true;
    expanded.add('p:' + groups[0].projectKey);
  }

  function taskGroups(items) {
    const pmap = new Map();
    items.forEach((it) => {
      if (!pmap.has(it.projectKey)) pmap.set(it.projectKey, { map: new Map(), label: it.project });
      const entry = pmap.get(it.projectKey);
      if (!entry.map.has(it.windowKey)) entry.map.set(it.windowKey, { label: it.windowName, files: [] });
      entry.map.get(it.windowKey).files.push(it);
    });
    const groups = Array.from(pmap.entries()).map(([projectKey, entry]) => {
      const windows = Array.from(entry.map.entries()).map(([windowKey, we]) => ({
        windowKey, windowName: we.label, files: sortItems(we.files),
        latest: we.files.reduce((m, f) => Math.max(m, Number(f.time) || 0), 0), count: we.files.length,
      }));
      windows.sort((a, b) => b.latest - a.latest || a.windowName.localeCompare(b.windowName, 'zh-CN'));
      const latest = windows.reduce((m, w) => Math.max(m, w.latest), 0);
      const count = windows.reduce((s, w) => s + w.count, 0);
      const pLabel = (weProjLabel(windows, entry.label));
      return { projectKey, project: pLabel, windows, latest, count };
    });
    groups.sort((a, b) => b.latest - a.latest || a.project.localeCompare(b.project, 'zh-CN'));
    return groups;
  }
  function weProjLabel(wins, fallback) { return fallback; }

  function fileRowHtml(it, inTree) {
    const sizeInfo = it.source === 'uploads' && it.raw.size ? fmtSize(it.raw.size) : '';
    const acts = view.tab === 'trash' ? '<button class="lib-act-btn" data-lib-act="restore" data-key="' + esc(it.key) + '">恢复</button>' :
      '<span class="lib-row-acts">' +
      '<button type="button" class="lib-act-btn" data-lib-act="preview" data-key="' + esc(it.key) + '">预览</button>' +
      '<button type="button" class="lib-act-btn" data-lib-act="download" data-key="' + esc(it.key) + '">下载</button>' +
      (it.source === 'uploads' ? '<button type="button" class="lib-act-btn danger" data-lib-act="remove" data-key="' + esc(it.key) + '">移除</button>' : '') +
      '</span>';
    const lvAttr = inTree ? ' data-level="3"' : '';
    return '<div class="lib-row lib-file-row"' + lvAttr + ' data-lib-file="' + esc(it.key) + '" role="button" tabindex="0">' +
      '<div class="lib-name-cell">' + iconBadge(it) + '<span class="lib-fname" title="' + esc(it.name) + (sizeInfo ? '（' + sizeInfo + '）' : '') + '">' + esc(it.name) + '</span>' + acts + '</div>' +
      '<div class="lib-c-sub">' + esc(it.sourceLabel) + '</div>' +
      '<div class="lib-c-sub" title="' + esc(it.project ? it.project + ' / ' + it.windowName : it.storage) + '">' + esc(it.project || it.storage) + (hasPanel(it) ? ' · v' + it.raw.versions.at(-1).version : '') + '</div>' +
      '<div class="lib-c-time">' + fmtDate(it.time) + '</div>' +
      '</div>';
  }

  function folderRowHtml(kind, key, label, count, level, open) {
    return '<div class="lib-row lib-folder-row" data-level="' + level + '" data-lib-toggle="' + esc(key) + '" role="button" tabindex="0" aria-expanded="' + (open ? 'true' : 'false') + '">' +
      '<div class="lib-name-cell folder">' +
      '<span class="lib-chev">' + (open ? ICON.chevD : ICON.chevR) + '</span>' + ICON.folder +
      '<span class="lib-folder-name">' + esc(label) + '</span><span class="lib-count">' + count + '</span>' +
      '</div><div></div><div></div><div></div></div>';
  }

  function findItem(key) {
    return allTaskItems().concat(uploads.map(normUpload)).find((x) => x.key === key) || null;
  }

  function renderMain() {
    if (!section) return;
    const main = section.querySelector('#libMainScroll');
    const titleEl = section.querySelector('#libMainTitle');
    const search = section.querySelector('#libSearchInput');
    const typeSel = section.querySelector('#libTypeSelect');
    const countEl = section.querySelector('#libCountInfo');
    const titles = { recent: '最近使用', tasks: '任务成果', uploads: '本地上传', stars: '我的收藏', trash: '成果回收站' };
    section.querySelector('#libGroup').hidden = view.tab !== 'tasks';
    section.querySelectorAll('[data-layout]').forEach(b => b.setAttribute('aria-pressed', b.dataset.layout === view.layout));
    main.classList.toggle('lib-grid', view.layout === 'grid');
    titleEl.textContent = titles[view.tab] || '资料库';
    search.placeholder = view.tab === 'uploads' ? '搜索上传文件' : '搜索文件、项目或成果正文';
    if (search.value !== view.query) search.value = view.query;
    if (typeSel.value !== view.type) typeSel.value = view.type;

    section.querySelectorAll('[data-lib-tab]').forEach((b) => b.classList.toggle('on', b.getAttribute('data-lib-tab') === view.tab));

    const taskItems = allTaskItems();
    const upItems = uploads.map(normUpload);
    const sortArrow = (col) => view.sortBy === col ? (view.sortDir === 'asc' ? ' ↑' : ' ↓') : '';
    const headHtml = '<div class="lib-table-head">' +
      '<div class="lib-th sortable" data-lib-sort="name" tabindex="0" role="button">名称' + sortArrow('name') + '</div>' +
      '<div class="lib-th">来源</div>' +
      '<div class="lib-th">项目 / 位置</div>' +
      '<div class="lib-th sortable" data-lib-sort="time" tabindex="0" role="button">' + (view.tab === 'recent' ? '最近使用' : '更新时间') + sortArrow('time') + '</div>' +
      '</div>';

    let bodyHtml = '';
    if (view.tab === 'tasks' && view.group !== 'all') {
      const filteredItems = taskItems.filter(matches);
      const groups = taskGroups(filteredItems);
      const filtering = !!(view.query.trim() || view.type !== 'all');
      if (!filtering && lastFiltering) filterCollapsed.clear();
      lastFiltering = filtering;
      if (!filtering) initExpanded(groups);
      countEl.textContent = '共 ' + filteredItems.length + ' 个任务文件';
      groups.forEach((g) => {
        const pk = 'p:' + g.projectKey;
        const pOpen = filtering ? !filterCollapsed.has(pk) : expanded.has(pk);
        if (view.group === 'project') {
          bodyHtml += folderRowHtml('project', pk, g.project, g.count, 1, pOpen);
          if (!pOpen) return;
        }
        g.windows.forEach((w) => {
          const wk = 'w:' + g.projectKey + ':' + encodeURIComponent(w.windowKey);
          const wOpen = filtering ? !filterCollapsed.has(wk) : expanded.has(wk);
          const flat = view.group === 'window';
          bodyHtml += folderRowHtml('window', wk, flat ? g.project + ' / ' + w.windowName : w.windowName, w.files.length, flat ? 1 : 2, wOpen);
          if (!wOpen) return;
          bodyHtml += w.files.map(function(f){ return fileRowHtml(f, true); }).join('');
        });
      });
      if (!groups.length) {
        bodyHtml = emptyHtml('没有匹配的任务成果文件', filtering ? '换个关键词或类型试试。' : '任务执行产生的文档、表格和代码会自动汇总到这里。', false);
      }
    } else {
      let pool = taskItems;
      if (view.tab === 'recent') {
        pool = taskItems.concat(upItems);
        pool.forEach(it => { it.time = Math.max(it.time, opened.get(it.key) || 0); });
      }
      if (view.tab === 'uploads') pool = upItems;
      if (view.tab === 'stars') pool = taskItems.filter(it => it.raw.star || it.raw.favorite);
      const list = sortItems(pool.filter(matches));
      bodyHtml = list.map(it => fileRowHtml(it, false)).join('');
      countEl.textContent = '共 ' + list.length + ' 个文件';
      if (!list.length) {
        bodyHtml = loading ? emptyHtml('正在读取资料库…', '', false) : !view.query && view.type === 'all' && view.tab !== 'uploads'
          ? emptyHtml(({ stars: '还没有收藏的成果', trash: '成果回收站为空' })[view.tab] || '暂无文件', view.tab === 'stars' ? '在成果预览中点击星标即可收藏。' : '', false)
          : view.tab === 'uploads' && !view.query && view.type === 'all'
          ? emptyHtml('还没有本地上传的文件', '点击右上角「上传文件」选择本地文件，或直接把文件拖进这个页面。', true)
          : emptyHtml('没有匹配的文件', '换个关键词或类型筛选试试。', false);
      }
    }
    main.innerHTML = headHtml + '<div class="lib-rows">' + bodyHtml + '</div>';
  }

  function emptyHtml(title, desc, showUploadBtn) {
    return '<div class="lib-empty"><div class="lib-empty-ico">' + ICON.folder + '</div><h3>' + esc(title) + '</h3><p>' + esc(desc) + '</p>' +
      (showUploadBtn ? '<button type="button" class="lib-btn primary" data-lib-upload>上传文件</button>' : '') + '</div>';
  }

  async function loadArtifacts() {
    if (loading) return;
    loading = true;
    const fetchList = (url, body) => fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || { action: 'list' }) })
      .then((r) => r.json()).catch(() => null);
    const projects = fetchList('/migration/projects');
    try {
      await window.ArtifactsUI.load();
    } catch (error) {
      const data = await fetchList('/migration/artifacts');
      const rows = Array.isArray(data) ? data : data?.items || data?.list;
      if (Array.isArray(rows)) { artifacts = rows; panelReady = false; }
      toast(rows ? '当前仅能预览文件，版本管理暂不可用' : '任务成果加载失败，请稍后刷新');
    }
    const pdata = await projects;
    projectsCache = Array.isArray(pdata) ? pdata : (Array.isArray(pdata && pdata.projects) ? pdata.projects : (Array.isArray(pdata && pdata.items) ? pdata.items : []));
    loading = false;
    if (section && !section.hidden) renderMain();
  }

  function handleUploadFiles(fileList) {
    const files = Array.from(fileList || []);
    if (!files.length) return;
    let done = 0;
    files.forEach((f) => {
      const finish = (dataUrl) => {
        uploads.unshift({ id: 'u-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6), name: f.name, size: f.size || 0, type: f.type || '', mtime: Date.now(), dataUrl: dataUrl || '' });
        done += 1;
        if (done === files.length) {
          saveUploads();
          view.tab = 'uploads';
          view.type = 'all';
          view.query = '';
          if (section && !section.hidden) renderMain();
          toast('已上传 ' + files.length + ' 个文件到本地上传');
        }
      };
      if (f.size <= 1.5 * 1024 * 1024) {
        const r = new FileReader();
        r.onload = () => finish(String(r.result || ''));
        r.onerror = () => finish('');
        r.readAsDataURL(f);
      } else finish('');
    });
  }

  function getItemText(it) {
    if (it.source === 'uploads') return Promise.resolve(it.raw.dataUrl ? dataUrlText(it.raw.dataUrl) : '');
    const v = it.raw.versions && it.raw.versions.length ? it.raw.versions[it.raw.versions.length - 1] : null;
    return Promise.resolve(v && v.content != null ? v.content : (it.raw.content || ''));
  }

  function downloadItem(it) {
    if (it.source === 'uploads') {
      if (!it.raw.dataUrl) { toast('该大文件在演示环境中仅记录了文件信息'); return; }
      const a = document.createElement('a');
      a.href = it.raw.dataUrl; a.download = it.name;
      document.body.appendChild(a); a.click(); a.remove();
      toast('已开始下载「' + it.name + '」');
      return;
    }
    getItemText(it).then((txt) => {
      const ext = (it.name.match(/\.[a-z0-9]+$/i) || [''])[0].toLowerCase();
      const blob = new Blob([txt], { type: ext === '.html' ? 'text/html;charset=utf-8' : (ext === '.csv' ? 'text/csv;charset=utf-8' : 'text/plain;charset=utf-8') });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url; a.download = it.name;
      document.body.appendChild(a); a.click(); a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1500);
      toast('已导出「' + it.name + '」');
    });
  }

  function closePreview() {
    const ov = document.getElementById('libPreviewOverlay');
    if (ov) ov.remove();
  }

  function openPreview(it) {
    closePreview();
    if (view.tab !== 'trash' && hasPanel(it)) return window.ArtifactsUI.openOne(it.id);
    if (document.body.classList.contains('art-open')) return window.ArtifactsUI.closeForFile(() => openFileDrawer(it));
    openFileDrawer(it);
  }

  function openFileDrawer(it) {
    if (view.tab !== 'trash') markOpened(it.key);
    const ov = document.createElement('div');
    ov.id = 'libPreviewOverlay';
    ov.className = 'lib-pv-overlay';
    ov.innerHTML =
      '<div class="lib-pv-modal" role="dialog" aria-modal="true" aria-label="文件预览">' +
      '<div class="lib-pv-head">' + iconBadge(it) + '<div class="lib-pv-title"><h3>' + esc(it.name) + '</h3><p>来源：' + esc(it.sourceLabel) + ' · 存储位置：' + esc(it.storage) + ' · 更新时间：' + fmtDate(it.time) + (it.raw.size ? ' · ' + fmtSize(it.raw.size) : '') + '</p></div>' +
      '<button type="button" class="lib-pv-close" data-pv-close aria-label="关闭预览">' + ICON.close + '</button></div>' +
      '<div class="lib-pv-body" id="libPvBody"><div class="lib-pv-loading">正在加载内容…</div></div>' +
      '<div class="lib-pv-foot"><div class="lib-pv-sp">' +
      (it.source === 'uploads' ? '<button type="button" class="lib-btn ghost danger" data-pv-remove>移除文件</button>' : '') +
      '</div><button type="button" class="lib-btn ghost" data-pv-close>关闭</button><button type="button" class="lib-btn primary" data-pv-download>下载文件</button></div>' +
      '</div>';
    document.body.appendChild(ov);

    ov.addEventListener('click', (e) => {
      if (e.target === ov || e.target.closest('[data-pv-close]')) { closePreview(); return; }
      if (e.target.closest('[data-pv-download]')) { downloadItem(it); return; }
      if (e.target.closest('[data-pv-remove]')) {
        uploads = uploads.filter((u) => u.id !== it.id);
        saveUploads(); closePreview(); renderMain();
        toast('已移除「' + it.name + '」'); return;
      }
    });

    const body = ov.querySelector('#libPvBody');
    if (it.cat === 'image' && it.raw.dataUrl) {
      body.innerHTML = '<div class="lib-pv-img-wrap"><img src="' + esc(it.raw.dataUrl) + '" alt="' + esc(it.name) + '"></div>';
      return;
    }
    getItemText(it).then((txt) => {
      if (it.cat === 'sheet') {
        const rows = String(txt).split(/\r?\n/).filter(Boolean).map((line) => line.split(','));
        body.innerHTML = '<div class="lib-pv-table-wrap"><table>' + rows.map((r, ri) => '<tr>' + r.map((c) => (ri === 0 ? '<th>' : '<td>') + esc(c) + (ri === 0 ? '</th>' : '</td>')).join('') + '</tr>').join('') + '</table></div>';
      } else if (it.raw.kind === 'web' || (it.source === 'uploads' && /\.html?$/i.test(it.name))) {
        body.innerHTML = '<div class="lib-pv-tabs"><button type="button" class="on" data-pv-view="page">页面预览</button><button type="button" data-pv-view="code">查看源码</button></div><div id="libPvSub"></div>';
        const sub = body.querySelector('#libPvSub');
        const showPage = () => { sub.innerHTML = ''; const f = document.createElement('iframe'); f.className = 'lib-pv-frame'; f.setAttribute('sandbox', ''); f.srcdoc = txt; sub.appendChild(f); };
        const showCode = () => { sub.innerHTML = '<pre class="lib-pv-pre">' + esc(txt) + '</pre>'; };
        body.querySelectorAll('[data-pv-view]').forEach((b) => b.addEventListener('click', () => {
          body.querySelectorAll('[data-pv-view]').forEach((x) => x.classList.toggle('on', x === b));
          if (b.getAttribute('data-pv-view') === 'page') showPage(); else showCode();
        }));
        showPage();
      } else if (!txt && it.source === 'uploads' && it.cat !== 'doc') {
        body.innerHTML = '<div class="lib-pv-binary"><p>该文件类型不支持在线预览，可点击「下载文件」后在本地打开。</p></div>';
      } else {
        body.innerHTML = '<pre class="lib-pv-pre">' + esc(txt || '（文件暂无文本内容）') + '</pre>';
      }
    });
  }

  function injectStyles() {
    if (document.getElementById('libraryPageStyles')) return;
    const st = document.createElement('style');
    st.id = 'libraryPageStyles';
    st.textContent = `
#libraryPage{--lib-bg:#FFFFFF;--lib-side:#F4F9FE;--lib-ink:#1D2733;--lib-sub:#7C8A9B;--lib-muted:#9AA6B4;--lib-line:rgba(30,80,140,.08);--lib-hover:rgba(88,166,232,.08);--lib-active:rgba(88,166,232,.14);--lib-accent:#4B97E8;
  flex:1 1 0;min-height:0;display:flex;overflow:hidden;background:var(--lib-bg);color:var(--lib-ink);font:14px/1.5 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;border-top:1px solid var(--lib-line)}
#libraryPage[hidden]{display:none!important}
html[data-theme="dark"] #libraryPage{--lib-bg:#23262B;--lib-side:#1B1E23;--lib-ink:#E8ECF2;--lib-sub:#9AA4B2;--lib-muted:#6F7987;--lib-line:rgba(255,255,255,.08);--lib-hover:rgba(124,194,255,.09);--lib-active:rgba(124,194,255,.16);--lib-accent:#7CC2FF}
#libraryPage *{box-sizing:border-box}
#libraryPage button{font-family:inherit}
#libraryPage .lib-side{width:210px;flex:0 0 210px;background:var(--lib-side);border-right:1px solid var(--lib-line);padding:16px 12px;display:flex;flex-direction:column;gap:4px}
#libraryPage .lib-side-head{display:flex;align-items:center;justify-content:space-between;padding:0 8px 14px}
#libraryPage .lib-side-head h2{font-size:17px;font-weight:600;margin:0;color:var(--lib-ink);letter-spacing:.2px}
#libraryPage .lib-head-acts{display:flex;align-items:center;gap:2px}
#libraryPage .lib-icon-btn{width:28px;height:28px;border:0;border-radius:8px!important;background:transparent;color:var(--lib-sub);display:inline-flex;align-items:center;justify-content:center;cursor:pointer;padding:0}
#libraryPage .lib-icon-btn:hover{background:var(--lib-hover);color:var(--lib-ink)}
#libraryPage .lib-nav-item{height:38px;padding:0 10px;border:0;border-radius:9px!important;background:transparent;color:var(--lib-ink);display:flex;align-items:center;gap:10px;font-size:14px;cursor:pointer;width:100%;text-align:left;transition:background .14s ease}
#libraryPage .lib-nav-item svg{color:var(--lib-sub)}
#libraryPage .lib-nav-item:hover{background:var(--lib-hover)}
#libraryPage .lib-nav-item.on{background:var(--lib-active);color:var(--lib-ink);font-weight:500}
#libraryPage .lib-nav-item.on svg{color:var(--lib-accent)}
#libraryPage .lib-side-foot{margin-top:auto;padding:10px 10px 2px;font-size:11.5px;color:var(--lib-muted);line-height:1.5}
#libraryPage .lib-main{flex:1;min-width:0;display:flex;flex-direction:column;background:var(--lib-bg);position:relative}
#libraryPage .lib-toolbar{display:flex;align-items:center;justify-content:space-between;gap:14px;padding:20px 132px 14px 22px;flex-wrap:wrap}
#libraryPage .lib-title-wrap{display:flex;align-items:center;gap:10px;color:var(--lib-ink)}
#libraryPage .lib-title-count{font-size:12px;font-weight:400;color:var(--lib-muted);margin-left:2px}
#libraryPage .lib-title-wrap svg{color:var(--lib-sub)}
#libraryPage .lib-title-wrap h1{font-size:17px;font-weight:600;margin:0;color:var(--lib-ink)}
#libraryPage .lib-tools{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
#libraryPage .lib-search{width:224px;height:34px;border:1px solid var(--lib-line);border-radius:10px!important;background:var(--lib-bg);display:flex;align-items:center;gap:7px;padding:0 11px;color:var(--lib-sub)}
#libraryPage .lib-search:focus-within{border-color:rgba(88,166,232,.5);box-shadow:0 0 0 3px rgba(88,166,232,.14)}
#libraryPage .lib-search input{border:0!important;outline:none;background:transparent;flex:1;min-width:0;font-size:13px;color:var(--lib-ink);box-shadow:none!important;padding:0}
#libraryPage .lib-search input::placeholder{color:var(--lib-muted)}
#libraryPage .lib-select{height:34px;padding:0 28px 0 11px;border:1px solid var(--lib-line);border-radius:10px!important;background:var(--lib-bg);color:var(--lib-ink);font-size:13px;outline:none;cursor:pointer}
#libraryPage .lib-btn{height:34px;padding:0 14px;border:1px solid var(--lib-line);border-radius:10px!important;font-size:13px;font-weight:500;cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:6px;transition:background .15s ease,color .15s ease}
#libraryPage .lib-btn.primary{background:var(--lib-accent);border-color:transparent;color:#fff}
#libraryPage .lib-btn.primary:hover{filter:brightness(.96)}
#libraryPage .lib-btn.ghost{background:var(--lib-bg);color:var(--lib-ink)}
#libraryPage .lib-btn.ghost:hover{background:var(--lib-hover)}
#libraryPage .lib-btn.danger,#libraryPage .lib-act-btn.danger{color:#D9534F}
html[data-theme="dark"] #libraryPage .lib-btn.primary{color:#10202F}
#libraryPage #libMainScroll{flex:1;min-height:0;overflow-y:auto;padding:0 22px 40px;scrollbar-width:thin}
#libraryPage .lib-table-head{display:grid;grid-template-columns:minmax(0,1fr) 104px 136px 112px;gap:12px;align-items:center;padding:6px 10px 10px;border-bottom:1px solid var(--lib-line);color:var(--lib-sub);font-size:12.5px;position:sticky;top:0;background:var(--lib-bg);z-index:2}
#libraryPage .lib-th.sortable{cursor:pointer;user-select:none}
#libraryPage .lib-th.sortable:hover{color:var(--lib-ink)}
#libraryPage .lib-rows{padding-top:6px}
#libraryPage .lib-row{display:grid;grid-template-columns:minmax(0,1fr) 104px 136px 112px;gap:12px;align-items:center;min-height:44px;padding:0 10px;border-radius:9px!important;cursor:pointer;transition:background .12s ease;color:var(--lib-ink);font-size:13.5px;outline:none}
#libraryPage .lib-row:hover{background:var(--lib-hover)}
#libraryPage .lib-name-cell{display:flex;align-items:center;gap:10px;min-width:0}
#libraryPage .lib-name-cell.folder{font-weight:600}
#libraryPage .lib-chev{display:inline-flex;align-items:center;justify-content:center;width:14px;color:var(--lib-sub);flex:0 0 14px}
#libraryPage .lib-folder-name{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
#libraryPage .lib-count{font-size:11.5px;color:var(--lib-muted);font-weight:400;background:var(--lib-hover);padding:0 7px;border-radius:999px!important;line-height:18px;flex:0 0 auto}
#libraryPage .lib-fic{width:24px;height:24px;border-radius:6px!important;display:inline-flex;align-items:center;justify-content:center;flex:0 0 24px}
#libraryPage .lib-fname{white-space:nowrap;overflow:hidden;text-overflow:ellipsis;min-width:0}
#libraryPage .lib-c-sub{color:var(--lib-sub);font-size:12.5px;white-space:nowrap}
#libraryPage .lib-c-time{color:var(--lib-muted);font-size:12.5px;white-space:nowrap}
#libraryPage .lib-loc{display:inline-flex;align-items:center;gap:5px;color:var(--lib-sub)}
#libraryPage .lib-row-acts{margin-left:auto;display:inline-flex;align-items:center;gap:2px;opacity:0;transition:opacity .12s ease;flex:0 0 auto;background:var(--lib-hover);border-radius:8px!important;padding:2px}
#libraryPage .lib-row:hover .lib-row-acts,#libraryPage .lib-file-row:focus-within .lib-row-acts{opacity:1}
#libraryPage .lib-act-btn{border:0;background:transparent;color:var(--lib-accent);font-size:12px;padding:3px 8px;border-radius:6px!important;cursor:pointer}
#libraryPage .lib-act-btn:hover{background:var(--lib-active)}
#libraryPage .lib-empty{padding:72px 20px;text-align:center;color:var(--lib-sub)}
#libraryPage .lib-empty-ico{display:flex;justify-content:center;transform:scale(1.7);margin-bottom:18px;opacity:.85}
#libraryPage .lib-empty h3{font-size:15px;color:var(--lib-ink);margin:0 0 6px}
#libraryPage .lib-empty p{font-size:13px;margin:0 0 16px;color:var(--lib-sub)}
#libraryPage .lib-drop-mask{position:absolute;inset:8px;border:2px dashed var(--lib-accent);border-radius:16px!important;background:rgba(88,166,232,.12);display:none;align-items:center;justify-content:center;font-size:15px;font-weight:600;color:var(--lib-accent);pointer-events:none;z-index:5}
#libraryPage .lib-main.drag-over .lib-drop-mask{display:flex}
#libraryPage .lib-footer{height:34px;padding:0 22px;border-top:1px solid var(--lib-line);display:flex;align-items:center;justify-content:space-between;font-size:11.5px;color:var(--lib-muted);flex:0 0 auto}
.lib-pv-overlay{position:fixed;inset:0;background:rgba(15,23,42,.36);backdrop-filter:blur(3px);display:flex;align-items:center;justify-content:center;z-index:120;padding:24px}
.lib-pv-modal{width:min(780px,96vw);max-height:88vh;background:var(--card,#fff);color:var(--ink,#1D2733);border-radius:20px!important;box-shadow:0 28px 70px -20px rgba(15,23,42,.3);display:flex;flex-direction:column;overflow:hidden;font:14px/1.6 system-ui,"PingFang SC","Microsoft YaHei",sans-serif}
html[data-theme="dark"] .lib-pv-modal{background:#23262B;color:#E8ECF2}
.lib-pv-head{display:flex;align-items:center;gap:12px;padding:18px 22px 14px;border-bottom:1px solid var(--border,rgba(0,0,0,.07))}
.lib-pv-title{flex:1;min-width:0}
.lib-pv-title h3{margin:0;font-size:16px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.lib-pv-title p{margin:3px 0 0;font-size:12px;color:var(--sub,#7C8A9B)}
.lib-pv-close{width:30px;height:30px;border:0;border-radius:8px!important;background:transparent;color:var(--sub,#7C8A9B);cursor:pointer;display:flex;align-items:center;justify-content:center}
.lib-pv-close:hover{background:rgba(88,166,232,.12)}
.lib-pv-body{flex:1;min-height:200px;max-height:58vh;overflow:auto;padding:18px 22px}
.lib-pv-pre{white-space:pre-wrap;word-break:break-word;margin:0;font:13px/1.75 ui-monospace,SFMono-Regular,Consolas,monospace;color:inherit}
.lib-pv-loading{text-align:center;color:var(--sub,#7C8A9B);padding:50px 0}
.lib-pv-img-wrap{text-align:center}
.lib-pv-img-wrap img{max-width:100%;max-height:52vh;border-radius:10px!important}
.lib-pv-table-wrap{overflow:auto}
.lib-pv-table-wrap table{border-collapse:collapse;width:100%;font-size:13px}
.lib-pv-table-wrap th,.lib-pv-table-wrap td{border:1px solid rgba(127,150,175,.22);padding:7px 11px;text-align:left}
.lib-pv-frame{width:100%;height:46vh;border:1px solid rgba(127,150,175,.25);border-radius:10px!important;background:#fff}
.lib-pv-tabs{display:flex;gap:8px;margin-bottom:10px}
.lib-pv-tabs button{border:1px solid rgba(127,150,175,.25);background:transparent;color:inherit;border-radius:999px!important;padding:4px 12px;font-size:12px;cursor:pointer}
.lib-pv-tabs button.on{background:#58A6E8;color:#fff;border-color:#58A6E8}
.lib-pv-binary{text-align:center;color:var(--sub,#7C8A9B);padding:40px 0}
.lib-pv-foot{display:flex;align-items:center;gap:10px;padding:14px 22px;border-top:1px solid var(--border,rgba(0,0,0,.07))}
.lib-pv-sp{flex:1;display:flex}
.lib-pv-foot .lib-btn{height:34px;padding:0 14px;border:1px solid rgba(127,150,175,.3);border-radius:10px!important;font-size:13px;cursor:pointer;background:transparent;color:inherit}
.lib-pv-foot .lib-btn.primary{background:#58A6E8;border-color:transparent;color:#fff}
.lib-pv-foot .lib-btn.danger{color:#D9534F}
@media (max-width:900px){
  #libraryPage .lib-toolbar{padding:18px 108px 12px 16px}
  #libraryPage .lib-side{width:158px;flex-basis:158px}
  #libraryPage .lib-table-head,#libraryPage .lib-row{grid-template-columns:minmax(0,1fr) 86px 92px}
  #libraryPage .lib-th:nth-child(3),#libraryPage .lib-row>div:nth-child(3){display:none}
}
@media (max-width:680px){
  #libraryPage{flex-direction:column;overflow-y:auto}
  #libraryPage .lib-side{width:100%;flex-basis:auto;flex-direction:row;flex-wrap:wrap;align-items:center;padding:10px 12px;border-right:0;border-bottom:1px solid var(--lib-line)}
  #libraryPage .lib-side-head{width:100%;padding-bottom:8px}
  #libraryPage .lib-nav-item{width:auto;padding:0 12px}
  #libraryPage .lib-side-foot{display:none}
  #libraryPage .lib-search{width:170px}
}
`;
    document.head.appendChild(st);
  }

  function buildDom() {
    injectStyles();
    const legacy = document.getElementById('knowledgeGoPage');
    if (legacy) { legacy.hidden = true; legacy.style.display = 'none'; }

    section = document.createElement('section');
    section.id = 'libraryPage';
    section.hidden = true;
    section.setAttribute('aria-label', '资料库');
    section.innerHTML =
      '<div class="lib-shell"><aside class="lib-side">' +
      '<div class="lib-side-head"><h2>资料库</h2><div class="lib-head-acts">' +
      '<button type="button" class="lib-icon-btn" id="libFocusSearchBtn" title="搜索文件" aria-label="搜索文件">' + ICON.search + '</button>' +
      '<button type="button" class="lib-icon-btn" id="libRefreshBtn" title="刷新列表" aria-label="刷新列表">' + ICON.refresh + '</button>' +
      '</div></div>' +
      '<button class="lib-nav-item" data-lib-tab="recent">' + ICON.clock + '最近使用</button>' +
      '<button class="lib-nav-item" data-lib-tab="stars">' + artStarSvg(false) + '我的收藏</button>' +
      '<button class="lib-nav-item" data-lib-tab="tasks">' + ICON.tasks + '任务成果</button>' +
      '<button class="lib-nav-item" data-lib-tab="uploads">' + ICON.upload + '本地上传</button>' +
      '<button class="lib-nav-item" data-lib-tab="trash"><svg viewBox="0 0 24 24"><path d="M4 6h16M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7m4-7v7"/></svg>成果回收站</button>' +
      '<button class="lib-side-foot lib-nav-item" id="libRoot">' + ICON.folder + '成果保存位置</button>' +
      '</aside>' +
      '<div class="lib-main" id="libMainArea">' +
      '<div class="lib-toolbar">' +
      '<div class="lib-title-wrap"><svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3.5" y="5" width="17" height="14" rx="2.5"/><path d="M3.5 9.5h17"/></svg><h1 id="libMainTitle">任务成果</h1><span id="libCountInfo" class="lib-title-count">共 0 个任务文件</span></div>' +
      '<div class="lib-tools">' +
      '<select class="lib-select" id="libGroup" aria-label="成果分组"><option value="all">全部成果</option><option value="project">按项目</option><option value="window">按窗口</option></select>' +
      '<label class="lib-search">' + ICON.search + '<input id="libSearchInput" type="text" placeholder="搜索任务文件" autocomplete="off" aria-label="搜索资料库文件"></label>' +
      '<select class="lib-select" id="libTypeSelect" aria-label="按文件类型筛选">' +
      '<option value="all">全部类型</option><option value="doc">文档</option><option value="sheet">表格</option><option value="code">网页与代码</option><option value="image">图片</option><option value="slides">演示文稿</option>' +
      '</select>' +
      '<div class="lib-layout"><button data-layout="list" aria-label="列表" title="列表"><svg viewBox="0 0 24 24"><path d="M4 6h1m4 0h11M4 12h1m4 0h11M4 18h1m4 0h11"/></svg></button><button data-layout="grid" aria-label="网格" title="网格"><svg viewBox="0 0 24 24"><path d="M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z"/></svg></button></div>' +
      '<select class="lib-select" id="libNew" aria-label="新建成果"><option value="">新建</option><option value="doc">文档</option><option value="sheet">表格</option><option value="chart">图表</option><option value="web">网页</option><option value="code">代码</option><option value="slides">演示文稿</option></select>' +
      '<button type="button" class="lib-btn primary" data-lib-upload>' + ICON.upload + '<span>上传文件</span></button>' +
      '<input type="file" id="libUploadInput" multiple hidden>' +
      '</div></div>' +
      '<div id="libMainScroll"></div>' +
      '<div class="lib-drop-mask">松开鼠标，将文件添加到「本地上传」</div>' +
      '</div></div>';

    const host = document.getElementById('scroll') || document.querySelector('main') || document.body;
    host.appendChild(section);

    const searchInput = section.querySelector('#libSearchInput');
    searchInput.addEventListener('input', () => { view.query = searchInput.value; renderMain(); });
    section.querySelector('#libTypeSelect').addEventListener('change', (e) => { view.type = e.target.value; renderMain(); });
    section.querySelector('#libFocusSearchBtn').addEventListener('click', () => { searchInput.focus(); });
    section.querySelector('#libRefreshBtn').onclick = () => loadArtifacts();
    section.querySelector('#libRoot').onclick = () => window.ArtifactsUI.editRoot();
    section.querySelector('#libGroup').onchange = e => { view.group = e.target.value; renderMain(); };
    section.querySelector('#libNew').onchange = e => {
      if (e.target.value) window.ArtifactsUI.create(e.target.value);
      e.target.value = '';
    };
    section.querySelectorAll('[data-layout]').forEach(b => b.onclick = () => { view.layout = b.dataset.layout; renderMain(); });
    section.querySelector('#libUploadInput').addEventListener('change', (e) => {
      handleUploadFiles(e.target.files);
      e.target.value = '';
    });

    const mainArea = section.querySelector('#libMainArea');
    let dragDepth = 0;
    mainArea.addEventListener('dragenter', (e) => { if (e.dataTransfer) { e.preventDefault(); dragDepth += 1; mainArea.classList.add('drag-over'); } });
    mainArea.addEventListener('dragover', (e) => { if (e.dataTransfer) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; } });
    mainArea.addEventListener('dragleave', () => { dragDepth = Math.max(0, dragDepth - 1); if (!dragDepth) mainArea.classList.remove('drag-over'); });
    mainArea.addEventListener('drop', (e) => {
      e.preventDefault(); dragDepth = 0; mainArea.classList.remove('drag-over');
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) handleUploadFiles(e.dataTransfer.files);
    });

    function toggleFolderKey(key) {
      const filtering = !!(view.query.trim() || view.type !== 'all');
      if (filtering) {
        if (filterCollapsed.has(key)) filterCollapsed.delete(key); else filterCollapsed.add(key);
      } else {
        if (expanded.has(key)) expanded.delete(key); else expanded.add(key);
      }
      renderMain();
      const match = Array.from(section.querySelectorAll('[data-lib-toggle]')).find((el) => el.getAttribute('data-lib-toggle') === key);
      if (match) { try { match.focus(); } catch (err) {} }
    }

    function doSort(col) {
      if (view.sortBy === col) view.sortDir = view.sortDir === 'asc' ? 'desc' : 'asc';
      else { view.sortBy = col; view.sortDir = col === 'time' ? 'desc' : 'asc'; }
      renderMain();
      const th = Array.from(section.querySelectorAll('[data-lib-sort]')).find((el) => el.getAttribute('data-lib-sort') === col);
      if (th) { try { th.focus(); } catch (err) {} }
    }

    section.addEventListener('click', (e) => {
      const t = e.target;
      const tabBtn = t.closest('[data-lib-tab]');
      if (tabBtn) {
        view.tab = tabBtn.getAttribute('data-lib-tab');
        view.type = 'all';
        section.querySelector('#libMainScroll').scrollTop = 0;
        view.query = '';
        renderMain();
        return;
      }
      if (t.closest('[data-lib-upload]')) { section.querySelector('#libUploadInput').click(); return; }
      const sortTh = t.closest('[data-lib-sort]');
      if (sortTh) { doSort(sortTh.getAttribute('data-lib-sort')); return; }
      const actBtn = t.closest('[data-lib-act]');
      if (actBtn) {
        e.stopPropagation();
        const it = findItem(actBtn.getAttribute('data-key'));
        if (!it) return;
        const act = actBtn.getAttribute('data-lib-act');
        if (act === 'restore') window.ArtifactsUI.restore(it.id);
        else if (act === 'preview') openPreview(it);
        else if (act === 'download') downloadItem(it);
        else if (act === 'remove') {
          uploads = uploads.filter((u) => u.id !== it.id);
          saveUploads(); renderMain();
          toast('已移除「' + it.name + '」');
        }
        return;
      }
      const tog = t.closest('[data-lib-toggle]');
      if (tog) { toggleFolderKey(tog.getAttribute('data-lib-toggle')); return; }
      const row = t.closest('[data-lib-file]');
      if (row) {
        const it = findItem(row.getAttribute('data-lib-file'));
        if (it) openPreview(it);
      }
    });
    section.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        if (e.target.matches && e.target.matches('[data-lib-sort]')) {
          e.preventDefault(); e.target.click(); return;
        }
        if (e.target.matches && e.target.matches('[data-lib-toggle],[data-lib-file]')) {
          e.preventDefault(); e.target.click(); return;
        }
      }
    });
  }

  function show(tab) {
    if (!section) buildDom();
    if (tab === 'tasks') {
      Object.assign(view, {tab, group:'all', query:'', type:'all'});
      section.querySelector('#libGroup').value = 'all';
    }
    if (typeof window.showView === 'function') {
      window.showView('placeholder');
    }
    const ph = document.getElementById('placeholder');
    if (ph) ph.classList.remove('on');
    const pp = document.getElementById('projectsPage');
    if (pp) pp.classList.remove('on');
    const home = document.getElementById('home');
    if (home) home.style.display = 'none';
    if (typeof window.setActiveNav === 'function') window.setActiveNav('library');
    else document.querySelectorAll('.nav-item').forEach((el) => { el.classList.toggle('active', !!(el.dataset && el.dataset.id === 'library')); });
    const legacy = document.getElementById('knowledgeGoPage');
    if (legacy) { legacy.hidden = true; legacy.style.display = 'none'; }
    section.hidden = false;
    uploads = loadUploads();
    renderMain();
    const sc = document.getElementById('scroll');
    if (sc) sc.scrollTop = 0;
    try { window.scrollTo(0, 0); } catch (e) {}
    return loadArtifacts();
  }

  function hide() { closePreview(); if (section) section.hidden = true; }

  window.YanbanKnowledgeGo = { show, hide, refresh: show, syncArtifacts, markOpened };

  window.addEventListener('yanban:proj-files-changed', () => {
    if (section && !section.hidden) renderMain();
  });
  window.addEventListener('storage', (e) => {
    if (!section || section.hidden || !e.key) return;
    if (e.key.indexOf('yanban-proj-files-') === 0 || e.key.indexOf('yanban-proj-windows-') === 0 || e.key.indexOf('yanban-proj-window-tombstones-') === 0) {
      renderMain();
    }
  });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    const ov = document.getElementById('libPreviewOverlay');
    if (ov) {
      e.preventDefault();
      e.stopImmediatePropagation();
      closePreview();
    }
  }, true);
})();
