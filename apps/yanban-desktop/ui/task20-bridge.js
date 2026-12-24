// Task20 bridge: 全部对话整页、消息操作行、@//唤起、拖放粘贴附件、
// 生成中状态/暂停、模型互调标注。状态与效果都在 Rust，本文件只渲染真实结果。
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => Array.from((r || document).querySelectorAll(s));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  const style = document.createElement('style');
  style.textContent = [
    '.t20-all{position:fixed;inset:0 0 0 var(--side-w,288px);background:var(--card,#fff);z-index:90;overflow:auto;padding:40px 24px 64px;display:none}',
    '@media(max-width:760px){.t20-all{inset:0;padding:20px 16px}}',
    '.t20-all.open{display:block}.t20-all-inner{max-width:760px;margin:0 auto}.t20-all-head{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:20px}.t20-all h1{font-size:28px;font-weight:600;letter-spacing:-.01em;margin:0;color:#191919}',
    '.t20-all-bar{display:flex;gap:10px;align-items:center;margin-bottom:8px;flex-wrap:wrap}',
    '.t20-all-search{flex:1;min-width:180px;height:40px;border:1px solid var(--border,#e5e7eb);border-radius:12px;padding:0 14px;font:inherit;background:#fafafa;outline:none}.t20-all-search:focus{background:#fff;border-color:#b9c8dd}',
    '.t20-tabs{display:flex;gap:4px;margin:10px 0 6px;flex-wrap:wrap}',
    '.t20-tab{border:none;background:transparent;border-radius:999px;padding:5px 12px;cursor:pointer;font:inherit;font-size:13.5px;color:#6b7280}.t20-tab:hover{background:#f0f3f8;color:#191919}',
    '.t20-tab.on{background:#eef3fa;color:#191919;font-weight:600}',
    '.t20-group{font-size:12.5px;font-weight:600;color:#9a9a9a;margin:26px 0 4px;padding:0 12px}',
    '.t20-card{background:transparent}',
    '.t20-row{display:flex;align-items:center;gap:12px;padding:12px;border-radius:12px;cursor:pointer}',
    '.t20-row:hover{background:#f5f8fc}.t20-row:focus-visible{outline:2px solid #b9c8dd;outline-offset:-2px}',
    '.t20-row-main{flex:1;min-width:0}.t20-row-title{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:15px;color:#1e1e1e}.t20-row-sub{font-size:12.5px;color:#9a9a9a;margin-top:2px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}',
    '.t20-row-meta{font-size:12.5px;color:#8a8a8a;white-space:nowrap}',
    '.t20-row-menu{border:none;background:transparent;cursor:pointer;font-size:16px;color:#8a8a8a;padding:2px 8px;border-radius:8px;opacity:0}.t20-row:hover .t20-row-menu,.t20-row:focus-within .t20-row-menu{opacity:1}@media(hover:none){.t20-row-menu{opacity:1}}',
    '.t20-row-menu:hover{background:#f0f0f0}',
    '.t20-menu{position:fixed;background:#fff;border:1px solid var(--border,#e5e7eb);border-radius:12px;box-shadow:0 12px 36px rgba(0,0,0,.14);z-index:130;padding:6px;min-width:170px}',
    '.t20-menu button{display:block;width:100%;text-align:left;border:none;background:transparent;padding:8px 12px;border-radius:8px;cursor:pointer;font:inherit;font-size:13.5px}',
    '.t20-menu button:hover{background:#f0f0f0}',
    '.msg-actions{display:flex;justify-content:flex-end;align-items:center;gap:4px;opacity:0;transition:opacity .15s;margin:2px 0 8px;align-self:flex-end}',
    '.msg-user:hover+.msg-actions,article.message.user:hover+.msg-actions,.msg-actions:hover,.msg-actions:focus-within{opacity:1}',
    '@media(hover:none){.msg-actions{opacity:1}}',
    '.msg-actions time{font-size:12px;color:#9a9a9a;margin-right:4px}',
    '.msg-actions button{width:26px;height:26px;border:none;background:transparent;border-radius:8px;cursor:pointer;color:#6b7280;font-size:14px}',
    '.msg-actions button:hover{background:#f0f0f0}',
    '.t20-edit{align-self:flex-end;width:min(560px,90%);background:#f7f7f7;border-radius:14px;padding:12px}',
    '.t20-edit textarea{width:100%;border:none;background:transparent;resize:vertical;font:inherit;font-size:15px;outline:none}',
    '.t20-edit-bar{display:flex;justify-content:space-between;align-items:center;margin-top:8px;font-size:12px;color:#8a8a8a}',
    '.t20-btn{border:1px solid var(--border,#e5e7eb);background:#fff;border-radius:999px;padding:6px 16px;cursor:pointer;font:inherit}',
    '.t20-btn.black{background:#191919;color:#fff;border-color:#191919}.t20-btn:disabled{opacity:.4;cursor:default}',
    '.t20-pop{position:fixed;background:#fff;border:1px solid var(--border,#e5e7eb);border-radius:14px;box-shadow:0 16px 44px rgba(0,0,0,.16);z-index:140;min-width:280px;max-width:380px;max-height:320px;overflow:auto;padding:6px}',
    '.t20-pop-item{padding:9px 12px;border-radius:9px;cursor:pointer;font-size:14px;display:flex;gap:8px;align-items:center}',
    '.t20-pop-item.on,.t20-pop-item:hover{background:#eef3fa}.t20-pop-kind{font-size:11.5px;color:#8a8a8a;margin-left:auto}',
    '.t20-chip{display:inline-flex;align-items:center;gap:6px;background:#eef3fa;border-radius:999px;padding:4px 6px 4px 12px;font-size:13px;margin:2px 4px 2px 0}',
    '.t20-chip button{border:none;background:transparent;cursor:pointer;color:#6b7280}',
    '.t20-chip-pending{opacity:.65}.t20-chip-failed{background:#fdecec;color:#9b1c1c}',
    '.t20-gen{align-self:flex-start;font-size:13px;color:#7f7f7f;margin:6px 0}',
    '.t20-dispatch{align-self:flex-start;background:#eef3fa;border-radius:12px;padding:9px 14px;font-size:13.5px;margin:6px 0;display:flex;gap:10px;align-items:center}',
    '.send-btn.t20-pause{background:#171717!important;color:#fafafa!important}',
    '.t20-row-title.unread{font-weight:700}',
    '.t20-inbox-note{font-size:12.5px;color:#8a8a8a;margin:2px 0 10px;padding:0 12px}',
  ].join('\n');
  document.head.appendChild(style);

  /* ---------- 全部对话整页 ---------- */
  const PINYIN = { '地': 'd', '下': 'x', '水': 's', '研': 'y', '究': 'j', '实': 's', '验': 'y', '土': 't', '壤': 'r', '氟': 'f', '论': 'l', '文': 'w', '报': 'b', '告': 'g', '项': 'x', '目': 'm', '知': 'z', '识': 's', '库': 'k', '模': 'm', '型': 'x', '定': 'd', '时': 's', '任': 'r', '务': 'w', '对': 'd', '话': 'h', '新': 'x', '建': 'j', '会': 'h', '议': 'y', '数': 's', '据': 'j', '分': 'f', '析': 'x' };
  const initials = (s) => Array.from(String(s || '')).map((c) => PINYIN[c] || (/[a-z0-9]/i.test(c) ? c.toLowerCase() : '')).join('');
  function relTime(ms) {
    const diff = Date.now() - ms;
    if (diff < 60e3) return '刚刚';
    if (diff < 3600e3) return Math.floor(diff / 60e3) + '分钟前';
    const d = new Date(ms); const today = new Date(); today.setHours(0, 0, 0, 0);
    const hm = String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
    if (ms >= today.getTime()) return hm;
    if (ms >= today.getTime() - 86400e3) return '昨天 ' + hm;
    return (d.getMonth() + 1) + '月' + d.getDate() + '日 ' + hm;
  }
  let allFilter = 'all'; let allQuery = ''; let allSort = 'recent'; let allTasks = [];
  const page = document.createElement('div');
  page.className = 't20-all'; page.id = 't20AllPage'; page.setAttribute('role', 'dialog'); page.setAttribute('aria-label', '全部对话');
  document.body.appendChild(page);
  async function openAll() {
    try { const state = await invoke('session_state'); allTasks = state.tasks || []; } catch (e) { toast(String(e)); return; }
    renderAll(); page.classList.add('open');
    const search = $('#t20AllSearch'); if (search) search.focus();
  }
  function closeAll() { page.classList.remove('open'); }
  // 收件箱分区（TASK142）：置顶 / 活跃 / 运行中 / 稍后 / 已处理。
  function inboxBucket(t) {
    if (t.inbox_state === 'settled') return '已处理';
    if (t.inbox_state === 'snoozed' && (t.snoozed_until_ms || 0) > Date.now()) return '稍后';
    if (t.pinned) return '置顶';
    if (['running', 'queued', 'paused'].includes(t.state)) return '运行中';
    return '活跃';
  }
  function filtered() {
    let rows = allTasks.slice();
    if (allFilter === 'pinned') rows = rows.filter((t) => t.pinned && !t.archived);
    else if (allFilter === 'unread') rows = rows.filter((t) => t.unread && !t.archived);
    else if (allFilter === 'running') rows = rows.filter((t) => ['running', 'queued'].includes(t.state) && !t.archived);
    else if (allFilter === 'snoozed') rows = rows.filter((t) => !t.archived && inboxBucket(t) === '稍后');
    else if (allFilter === 'settled') rows = rows.filter((t) => !t.archived && inboxBucket(t) === '已处理');
    else if (allFilter === 'archived') rows = rows.filter((t) => t.archived);
    else rows = rows.filter((t) => !t.archived);
    if (allQuery) { const q = allQuery.toLowerCase(); rows = rows.filter((t) => String(t.title || '').toLowerCase().includes(q) || initials(t.title).includes(q)); }
    rows.sort((a, b) => allSort === 'title' ? String(a.title).localeCompare(String(b.title), 'zh') : (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
    return rows;
  }
  function groupOf(t) {
    if (allFilter === 'all') return inboxBucket(t);
    const today = new Date(); today.setHours(0, 0, 0, 0);
    const ms = t.updated_at_ms || t.created_at_ms || 0;
    if (ms >= today.getTime()) return '今天';
    if (ms >= today.getTime() - 86400e3) return '昨天';
    if (ms >= today.getTime() - 7 * 86400e3) return '最近 7 天';
    if (ms >= today.getTime() - 30 * 86400e3) return '最近 30 天';
    return '更早';
  }
  function renderAll() {
    const counts = { all: allTasks.filter((t) => !t.archived).length, pinned: allTasks.filter((t) => t.pinned && !t.archived).length,
      unread: allTasks.filter((t) => t.unread && !t.archived).length, running: allTasks.filter((t) => ['running', 'queued'].includes(t.state) && !t.archived).length,
      snoozed: allTasks.filter((t) => !t.archived && inboxBucket(t) === '稍后').length,
      settled: allTasks.filter((t) => !t.archived && inboxBucket(t) === '已处理').length,
      archived: allTasks.filter((t) => t.archived).length };
    const tabs = [['all', '收件箱'], ['pinned', '置顶'], ['unread', '未读'], ['running', '运行中'], ['snoozed', '稍后'], ['settled', '已处理'], ['archived', '已归档']];
    const rows = filtered();
    const groups = [];
    rows.forEach((t) => { const g = groupOf(t); let bucket = groups.find((x) => x.name === g); if (!bucket) { bucket = { name: g, rows: [] }; groups.push(bucket); } bucket.rows.push(t); });
    const order = ['置顶', '活跃', '运行中', '稍后', '已处理', '今天', '昨天', '最近 7 天', '最近 30 天', '更早'];
    groups.sort((a, b) => order.indexOf(a.name) - order.indexOf(b.name));
    page.innerHTML = '<div class="t20-all-inner"><div class="t20-all-head"><h1>收件箱</h1><span><button class="t20-btn black btn btn-primary" id="t20AllNew">新建对话</button> <button class="t20-btn btn btn-secondary" id="t20AllClose">关闭</button></span></div><div class="t20-all-bar">' +
      '<input class="t20-all-search" id="t20AllSearch" placeholder="搜索对话（支持拼音首字母）" value="' + esc(allQuery) + '" aria-label="搜索对话">' +
      '<select id="t20AllSort" aria-label="排序"><option value="recent">最近更新</option><option value="title">按标题</option></select></div>' +
      '<div class="t20-tabs" role="tablist">' + tabs.map(([k, label]) => '<button class="t20-tab' + (allFilter === k ? ' on' : '') + '" data-filter="' + k + '" role="tab">' + label + ' ' + counts[k] + '</button>').join('') + '</div>' +
      (rows.length ? groups.map((g) => '<div class="t20-group">' + g.name + '</div><div class="t20-card">' + g.rows.map((t) =>
        '<div class="t20-row" tabindex="0" data-id="' + t.id + '" data-bucket="' + inboxBucket(t) + '"><span class="t20-row-main"><span class="t20-row-title' + (t.unread ? ' unread' : '') + '">' + esc(t.title || '未命名对话') + '</span>' +
        '<span class="t20-row-sub" style="display:block">' + [inboxBucket(t), t.state_label || '', t.pinned ? '置顶' : '', t.unread ? '未读' : '', t.model || ''].filter(Boolean).map(esc).join(' · ') + '</span></span>' +
        '<span class="t20-row-meta">' + relTime(t.updated_at_ms || t.created_at_ms || Date.now()) + '</span>' +
        '<button class="t20-row-menu" data-menu="' + t.id + '" aria-label="对话菜单">⋯</button></div>').join('') + '</div>').join('')
        : '<p style="color:#8a8a8a;padding:32px 12px;text-align:center">没有符合条件的对话。' + (allQuery || allFilter !== 'all' ? ' <button class="t20-btn btn btn-secondary" id="t20AllClear">清除筛选</button>' : '') + '</p>') + '</div>';
    $('#t20AllSort').value = allSort;
    $('#t20AllSearch').oninput = (e) => { allQuery = e.target.value.trim(); const pos = e.target.selectionStart; renderAll(); const s = $('#t20AllSearch'); s.focus(); s.setSelectionRange(pos, pos); };
    $('#t20AllSort').onchange = (e) => { allSort = e.target.value; renderAll(); };
    $('#t20AllClose').onclick = closeAll;
    $('#t20AllNew').onclick = async () => { closeAll(); try { await invoke('new_task'); } catch (e) { toast(String(e)); } if (window.showView) window.showView('home'); };
    const clear = $('#t20AllClear'); if (clear) clear.onclick = () => { allQuery = ''; allFilter = 'all'; renderAll(); };
    $$('.t20-tab', page).forEach((b) => { b.onclick = () => { allFilter = b.dataset.filter; renderAll(); }; });
    $$('.t20-row', page).forEach((row) => {
      const open = async () => { closeAll(); try { await invoke('select_task', { taskId: Number(row.dataset.id) }); if (window.showView) window.showView('chat'); } catch (e) { toast(String(e)); } };
      row.onclick = (e) => { if (!e.target.closest('[data-menu]')) open(); };
      row.oncontextmenu = (e) => { e.preventDefault(); rowMenu(row, allTasks.find((t) => String(t.id) === row.dataset.id), e.clientX, e.clientY); };
      row.onkeydown = (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open(); } };
    });
    $$('[data-menu]', page).forEach((btn) => { btn.onclick = (e) => { e.stopPropagation(); rowMenu(btn, allTasks.find((t) => String(t.id) === btn.dataset.menu)); }; });
  }
  function rowMenu(anchor, task, clientX, clientY) {
    $$('.t20-menu').forEach((m) => m.remove());
    if (!task) return;
    const menu = document.createElement('div'); menu.className = 't20-menu';
    // Settle / Snooze / Archive 三分（TASK142），右键与 ⋯ 共用。
    const items = task.archived ? [['恢复', 'restore'], ['删除', 'delete']]
      : [
          ...(task.inbox_state === 'settled' ? [['恢复活跃', 'activate']] : [['已处理', 'settle']]),
          ...(task.inbox_state === 'snoozed' ? [['取消稍后', 'activate']] : [['稍后处理', 'snooze']]),
          [task.pinned ? '取消置顶' : '置顶', 'pin'], ['重命名', 'rename'], ['归档', 'archive'], ['删除', 'delete']
        ];
    menu.innerHTML = items.map(([label, act]) => '<button data-act="' + act + '">' + label + '</button>').join('');
    document.body.appendChild(menu);
    const r = anchor.getBoundingClientRect();
    menu.style.left = Math.min(window.innerWidth - 190, clientX != null ? clientX : r.left) + 'px';
    menu.style.top = ((clientY != null ? clientY : r.bottom) + 4) + 'px';
    menu.onclick = async (e) => {
      const act = e.target.dataset.act; if (!act) return; menu.remove();
      try {
        if (act === 'settle') { await invoke('inbox_action', { taskId: task.id, action: 'settle' }); toast('已处理'); }
        else if (act === 'snooze') { await invoke('inbox_action', { taskId: task.id, action: 'snooze', snoozedUntilMs: Date.now() + 24 * 3600e3 }); toast('已移到稍后，明天再看'); }
        else if (act === 'activate') { await invoke('inbox_action', { taskId: task.id, action: 'activate' }); toast('已恢复活跃'); }
        else if (act === 'pin') await invoke('pin_task', { taskId: task.id, pinned: !task.pinned });
        else if (act === 'archive') await invoke('archive_task', { taskId: task.id, archived: true });
        else if (act === 'restore') await invoke('archive_task', { taskId: task.id, archived: false });
        else if (act === 'delete') { const ok = typeof window.showModal === 'function' ? await window.showModal({ title: '删除对话？', text: '将删除对话「' + task.title + '」，此操作无法撤销。', okText: '删除对话', danger: true }) : false; if (!ok) return; await invoke('delete_task', { taskId: task.id }); }
        else if (act === 'rename') { const title = typeof window.showModal === 'function' ? await window.showModal({ title: '重命名对话', text: '输入新的对话名称。', input: true, placeholder: '对话名称', value: task.title || '', okText: '保存' }) : null; if (!title || !String(title).trim()) return; await invoke('rename_task', { taskId: task.id, title: String(title).trim() }); }
        const state = await invoke('session_state'); allTasks = state.tasks || []; renderAll();
      } catch (err) { toast(String(err)); }
    };
    setTimeout(() => document.addEventListener('click', function off(ev) { if (!menu.contains(ev.target)) { menu.remove(); document.removeEventListener('click', off); } }), 0);
  }
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && page.classList.contains('open')) closeAll(); });
  /* 点侧栏任意导航（新建/项目/知识库/产物/插件/搜索/最近/设置）先关全部对话层，再走原导航 */
  document.addEventListener('click', (e) => {
    if (!page.classList.contains('open')) return;
    if (e.target.closest('.sidebar') && !e.target.closest('#viewAll')) closeAll();
  }, true);
  const viewAll = $('#viewAll');
  if (viewAll) { viewAll.onclick = openAll; viewAll.style.cursor = 'pointer'; }
  window.__t20OpenAll = openAll;

  /* ---------- 消息操作行：复制/回退/编辑 ---------- */
  let messageCache = { taskId: null, messages: [] };
  async function refreshMessages() {
    try { const s = await invoke('session_state'); messageCache = { taskId: s.current_task_id, messages: s.messages || [] }; } catch (e) { /* keep */ }
    return messageCache;
  }
  function composerTextarea() { return $$('.composer textarea').find((t) => t.offsetParent !== null) || $('.composer textarea'); }
  async function rollbackTo(index) {
    await refreshMessages();
    const taskId = messageCache.taskId;
    let hasArtifacts = false;
    try { const list = await invoke('artifact_list'); hasArtifacts = (list || []).some((a) => String(a.source) === String(taskId) && (a.versions || []).some((v) => v.source_message_seq != null && v.source_message_seq >= index)); } catch (e) { /* 无产物接口时按无产物 */ }
    const text = hasArtifacts ? '回退将删除这条及之后的消息，产物一并回退至此消息前版本。' : '当前对话无产物版本，回退将仅回退对话内容。';
    const ok = typeof window.showModal === 'function' ? await window.showModal({ title: '回退对话？', text, okText: '回退' }) : false;
    if (!ok) return null;
    const result = await invoke('rollback_task', { taskId, messageIndex: index });
    return result;
  }
  function decorateMessages() {
    $$('#stream article.message.user[data-index], #chat .msg-user[data-index]').forEach((node) => {
      if (node.dataset.t20) return; node.dataset.t20 = '1';
      const index = Number(node.dataset.index);
      const bodyEl = node.querySelector('.message-body'); const original = bodyEl ? bodyEl.textContent : node.textContent;
      const bar = document.createElement('div'); bar.className = 'msg-actions';
      const msg = messageCache.messages.find((m) => m.index === index);
      const time = msg && msg.created_at_ms ? relTime(msg.created_at_ms) : '';
      bar.innerHTML = '<time>' + esc(time) + '</time>' +
        '<button data-act="copy" title="复制" aria-label="复制">⧉</button>' +
        '<button data-act="rollback" title="回退" aria-label="回退">↩</button>' +
        '<button data-act="edit" title="编辑" aria-label="编辑">✎</button>';
      node.after(bar);
      bar.onclick = async (e) => {
        const act = e.target.dataset.act; if (!act) return;
        if (act === 'copy') {
          try { await navigator.clipboard.writeText(original); e.target.textContent = '✓'; toast('已复制'); setTimeout(() => { e.target.textContent = '⧉'; }, 1200); }
          catch (err) { toast('复制失败：' + err); }
        } else if (act === 'rollback') {
          try { const r = await rollbackTo(index); if (!r) return; const ta = composerTextarea(); if (ta) { ta.value = r.removed_text || original; ta.dispatchEvent(new Event('input', { bubbles: true })); ta.focus(); } toast('已回退，原文已回填输入框'); location.reload(); }
          catch (err) { toast(String(err)); }
        } else if (act === 'edit') {
          if ($('.t20-edit')) return;
          const box = document.createElement('div'); box.className = 't20-edit';
          box.innerHTML = '<textarea rows="3" aria-label="编辑消息"></textarea><div class="t20-edit-bar"><span>ⓘ 编辑后将从此处重新开始对话，产物也将回退至此信息前版本</span><span><button class="t20-btn btn btn-secondary" data-x="cancel">取消</button> <button class="t20-btn black btn btn-primary" data-x="send">发送</button></span></div>';
          node.after(box); node.style.display = 'none'; bar.style.display = 'none';
          const ta = $('textarea', box); ta.value = original; ta.focus();
          const sendBtn = $('[data-x="send"]', box);
          ta.oninput = () => { sendBtn.disabled = !ta.value.trim(); };
          box.onclick = async (ev) => {
            const x = ev.target.dataset.x; if (!x) return;
            if (x === 'cancel') { box.remove(); node.style.display = ''; bar.style.display = ''; return; }
            const text = ta.value.trim(); if (!text) return;
            try { const r = await rollbackTo(index); if (!r) return; box.remove(); if (window.sendMessage) await window.sendMessage(text); }
            catch (err) { toast(String(err)); }
          };
        }
      };
    });
  }
  const chat = $('#chat');
  if (chat) new MutationObserver(() => decorateMessages()).observe(chat, { childList: true });
  const stream = $('#stream');
  if (stream) new MutationObserver(() => decorateMessages()).observe(stream, { childList: true });
  refreshMessages().then(decorateMessages);

  /* ---------- 生成中：已处理 Xs/思考中 + 发送钮变暂停 ---------- */
  let genStart = null; let genNode = null;
  setInterval(async () => {
    let state; try { state = await invoke('session_state'); } catch (e) { return; }
    messageCache = { taskId: state.current_task_id, messages: state.messages || [] };
    decorateMessages();
    const running = ['running', 'queued'].includes(state.state);
    $$('.send-btn').forEach((btn) => {
      if (running && !btn.dataset.t20Pause) {
        btn.dataset.t20Pause = '1'; btn.classList.add('t20-pause'); btn.setAttribute('aria-label', '暂停生成');
        btn.dataset.t20Html = btn.innerHTML; btn.innerHTML = '<span style="display:block;width:12px;height:12px;background:#fff;border-radius:3px"></span>';
        btn.disabled = false; btn.classList.remove('disabled');
        btn._t20Onclick = btn.onclick;
        btn.onclick = async (e) => { e.preventDefault(); e.stopPropagation(); try { await invoke('stop_generation', { taskId: state.current_task_id }); toast('已停止，已生成部分已保留'); } catch (err) { toast(String(err)); } };
      } else if (!running && btn.dataset.t20Pause) {
        delete btn.dataset.t20Pause; btn.classList.remove('t20-pause'); btn.setAttribute('aria-label', '发送');
        if (btn.dataset.t20Html) btn.innerHTML = btn.dataset.t20Html;
        btn.onclick = btn._t20Onclick || null; delete btn._t20Onclick;
      }
    });
    if (running) {
      if (!genStart) { genStart = Date.now(); genNode = document.createElement('div'); genNode.className = 't20-gen'; if (chat) chat.appendChild(genNode); }
      const secs = Math.floor((Date.now() - genStart) / 1000);
      const hasText = state.generation && state.generation.text;
      if (genNode) genNode.textContent = hasText ? '已处理 ' + secs + 's' : '已处理 ' + secs + 's · 思考中';
    } else if (genStart) {
      genStart = null; if (genNode) { genNode.remove(); genNode = null; }
    }
  }, 1000);

  /* ---------- @ / 唤起 + 拖放粘贴附件 ---------- */
  const refs = []; // {name, text}
  const pendingRefs = []; // 正在解析 {name}
  const failedRefs = []; // 解析失败 {name,error}，可见可移除，不随消息发出
  const idleWaiters = [];
  window.__t20Refs = refs;
  function notifyIdle() {
    if (pendingRefs.length) return;
    idleWaiters.splice(0).forEach((resolve) => resolve());
  }
  function waitAttachmentsIdle() {
    if (!pendingRefs.length) return Promise.resolve();
    return new Promise((resolve) => idleWaiters.push(resolve));
  }
  function renderChips() {
    $$('.composer .chip-row').forEach((row) => {
      $$('.t20-chip', row).forEach((c) => c.remove());
      pendingRefs.forEach((ref) => {
        const chip = document.createElement('span'); chip.className = 't20-chip t20-chip-pending';
        chip.textContent = '正在解析：' + ref.name;
        row.appendChild(chip);
      });
      failedRefs.forEach((ref, i) => {
        const chip = document.createElement('span'); chip.className = 't20-chip t20-chip-failed';
        chip.innerHTML = esc('解析失败：' + ref.name) + '<button aria-label="移除失败附件">×</button>';
        chip.title = ref.error || '';
        $('button', chip).onclick = () => { failedRefs.splice(i, 1); renderChips(); };
        row.appendChild(chip);
      });
      refs.forEach((ref, i) => {
        const chip = document.createElement('span'); chip.className = 't20-chip';
        chip.innerHTML = esc(ref.name) + '<button aria-label="移除附件">×</button>';
        $('button', chip).onclick = () => { refs.splice(i, 1); renderChips(); };
        row.appendChild(chip);
      });
      row.classList.toggle('on', row.children.length > 0);
    });
    $$('.composer textarea').forEach((ta) => ta.dispatchEvent(new Event('input', { bubbles: true })));
  }
  async function addFile(file) {
    const pending = { name: file.name || '附件' };
    pendingRefs.push(pending); renderChips();
    try {
      if (file.size > 100 * 1024 * 1024) throw new Error('附件超过单文件 100MB 上限：' + file.name);
      const buf = new Uint8Array(await file.arrayBuffer());
      let binary = ''; const chunk = 0x8000;
      for (let i = 0; i < buf.length; i += chunk) binary += String.fromCharCode.apply(null, buf.subarray(i, i + chunk));
      const att = await invoke('attachment_add', { name: file.name, base64: btoa(binary) });
      refs.push({ name: att.name, text: att.text || '', kind: att.kind || '' });
      toast(att.deduplicated ? '附件已存在（哈希去重）：' + att.name : '已添加附件：' + att.name);
      return true;
    } catch (e) {
      failedRefs.push({ name: pending.name, error: String(e) });
      toast('附件解析失败：' + pending.name + '（' + String(e) + '）');
      return false;
    } finally {
      const i = pendingRefs.indexOf(pending); if (i >= 0) pendingRefs.splice(i, 1);
      renderChips(); notifyIdle();
    }
  }
  async function addFiles(files) {
    const list = Array.from(files || []);
    const results = await Promise.all(list.map(addFile));
    return results.filter(Boolean).length;
  }
  // 发送组装：按钮与 Enter 共用同一条路。compose 只拼文本不清空队列，
  // 提交成功后由 commit 移除本次用掉的附件；失败则文本与附件都保留可重试。
  function composeMessage(text) {
    const snapshot = refs.slice();
    if (!snapshot.length || String(text).includes('【附件引用】')) return { text: String(text), refs: snapshot };
    // 图片不拼进文本（信封 base64 会污染气泡与草稿），走结构化 attachments 视觉载荷；
    // 文本里只留一行标记说明本条带了哪张图。
    const textRefs = snapshot.filter((r) => r.kind !== 'image');
    const imageRefs = snapshot.filter((r) => r.kind === 'image');
    let out = String(text);
    if (imageRefs.length) out += '\n\n' + imageRefs.map((r) => '【图片附件《' + r.name + '》，原图随本条消息发送给支持视觉的模型】').join('\n');
    if (textRefs.length) out = '【附件引用】\n' + textRefs.map((r) => '《' + r.name + '》\n' + r.text).join('\n\n') + '\n\n' + out;
    return { text: out, refs: snapshot };
  }
  function imageAttachments() {
    return refs.filter((r) => r.kind === 'image').map((r) => ({ name: r.name, text: r.text }));
  }
  function commitRefs(snapshot) {
    (snapshot || []).forEach((ref) => { const i = refs.indexOf(ref); if (i >= 0) refs.splice(i, 1); });
    renderChips();
  }
  window.__t20AddFiles = addFiles;
  window.__t20Compose = composeMessage;
  window.__t20CommitRefs = commitRefs;
  window.__t20PendingCount = () => pendingRefs.length;
  window.__t20FailedRefs = () => failedRefs.map((r) => r.name);
  window.__t20WaitIdle = waitAttachmentsIdle;
  window.__t20ImageAttachments = imageAttachments;
  document.addEventListener('dragover', (e) => { if (e.target.closest('.composer,#chat')) e.preventDefault(); });
  document.addEventListener('drop', (e) => {
    if (!e.target.closest('.composer,#chat')) return;
    e.preventDefault();
    Array.from(e.dataTransfer.files || []).forEach(addFile);
  });
  // 粘贴只在这里处理一次：files 优先（含图片），files 为空时才从 items 取图片，
  // 避免输入框级与文档级两个监听把同一张图片添加两次。
  document.addEventListener('paste', (e) => {
    if (!e.target.closest('.composer')) return;
    let files = Array.from((e.clipboardData && e.clipboardData.files) || []);
    if (!files.length) {
      files = Array.from((e.clipboardData && e.clipboardData.items) || [])
        .filter((item) => item.type && item.type.indexOf('image') === 0)
        .map((item) => item.getAsFile()).filter(Boolean);
    }
    if (files.length) { e.preventDefault(); files.forEach(addFile); }
  });
  // 发送组装统一走 composeMessage（见上），按钮/Enter 同路，不再靠点击捕获拼接。

  let pop = null; let popItems = []; let popIndex = 0; let popTa = null; let popTrigger = '';
  function closePop() { if (pop) { pop.remove(); pop = null; } }
  async function openPop(ta, trigger) {
    closePop(); popTa = ta; popTrigger = trigger; popIndex = 0;
    let items = [];
    if (trigger === '@') {
      try { (await invoke('knowledge_list', { query: '', limit: 8 })).forEach((k) => items.push({ label: k.name, kind: '知识库', insert: '@' + k.name + ' ', ref: { name: k.name, text: k.content || k.snippet || '' } })); } catch (e) { /* ignore */ }
      try { (await invoke('project_list')).forEach((p) => items.push({ label: p.name, kind: '项目', insert: '@项目:' + p.name + ' ', projectId: p.id })); } catch (e) { /* ignore */ }
      try { const state = await invoke('app_state'); (state.experts || []).slice(0, 6).forEach((x) => items.push({ label: x.name || x.id, kind: '专家', insert: '@专家:' + (x.name || x.id) + ' ', expertId: x.id })); } catch (e) { /* ignore */ }
      items.push({ label: '添加文件…', kind: '文件', action: 'file' });
    } else {
      items = [{ label: '/ponytail', kind: '指令', insert: '/ponytail ' }, { label: '/审查代码', kind: '技能', insert: '请审查以下代码：' },
        { label: '/总结', kind: '技能', insert: '请总结以下内容：' }, { label: '/翻译', kind: '技能', insert: '请翻译以下内容：' }];
      try { const state = await invoke('app_state'); (state.skills || []).slice(0, 8).forEach((s) => items.push({ label: '/' + (s.name || s.id), kind: '已装技能', insert: '/' + (s.name || s.id) + ' ' })); } catch (e) { /* ignore */ }
    }
    popItems = items;
    pop = document.createElement('div'); pop.className = 't20-pop'; pop.setAttribute('role', 'listbox');
    pop.innerHTML = items.map((it, i) => '<div class="t20-pop-item' + (i === 0 ? ' on' : '') + '" data-i="' + i + '">' + esc(it.label) + '<span class="t20-pop-kind">' + esc(it.kind) + '</span></div>').join('') || '<div class="t20-pop-item">无可用项</div>';
    document.body.appendChild(pop);
    const r = ta.getBoundingClientRect();
    pop.style.left = r.left + 'px'; pop.style.top = Math.max(12, r.top - pop.offsetHeight - 8) + 'px';
    $$('.t20-pop-item', pop).forEach((el) => { el.onmousedown = (e) => { e.preventDefault(); choosePop(Number(el.dataset.i)); }; });
  }
  function choosePop(i) {
    const item = popItems[i]; if (!item || !popTa) { closePop(); return; }
    if (item.action === 'file') {
      closePop();
      const input = document.createElement('input'); input.type = 'file'; input.multiple = true;
      input.onchange = () => Array.from(input.files || []).forEach(addFile); input.click(); return;
    }
    const ta = popTa; const pos = ta.selectionStart || ta.value.length;
    ta.value = ta.value.slice(0, pos - 1) + item.insert + ta.value.slice(pos);
    if (item.ref) { refs.push(item.ref); renderChips(); }
    if (item.expertId && window.__t11SelectExpert) window.__t11SelectExpert(item.expertId);
    if (item.projectId) {
      invoke('session_state').then((snap) => {
        const prefs = (snap && snap.recent && snap.recent.state && snap.recent.state.preferences) || {};
        return invoke('recent_action', { action: { kind: 'preferences', preferences: Object.assign({}, prefs, { project_id: item.projectId, utc_offset_minutes: -new Date().getTimezoneOffset() }) } });
      }).then(() => toast('已切换到项目「' + item.label + '」，新对话将建在此项目下')).catch((e) => toast('切换项目失败：' + String(e)));
    }
    ta.dispatchEvent(new Event('input', { bubbles: true })); ta.focus(); closePop();
  }
  document.addEventListener('input', (e) => {
    const ta = e.target.closest && e.target.closest('.composer textarea');
    if (!ta) return;
    const pos = ta.selectionStart || 0;
    const before = ta.value.slice(0, pos);
    const last = before.slice(-1);
    if ((last === '@' || last === '/') && (pos === 1 || /\s/.test(before.slice(-2, -1)))) openPop(ta, last);
    else if (pop && !before.includes(popTrigger)) closePop();
  });
  document.addEventListener('keydown', (e) => {
    if (!pop) return;
    if (e.key === 'Escape') { closePop(); }
    else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      popIndex = (popIndex + (e.key === 'ArrowDown' ? 1 : -1) + popItems.length) % Math.max(1, popItems.length);
      $$('.t20-pop-item', pop).forEach((el, i) => el.classList.toggle('on', i === popIndex));
    } else if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); choosePop(popIndex); }
  }, true);

  /* ---------- 模型互调标注（可取消） ---------- */
  if (tauri.event && tauri.event.listen) {
    tauri.event.listen('yanban://model-dispatch', (event) => {
      const payload = event.payload || {}; const record = payload.record || {};
      if (!chat) return;
      let node = $('.t20-dispatch[data-id="' + record.id + '"]');
      if (payload.phase === 'started') {
        node = document.createElement('div'); node.className = 't20-dispatch'; node.dataset.id = record.id;
        node.innerHTML = '<span>' + esc(record.annotation || '子模型派活中') + '（第 ' + record.depth + ' 层）</span><button class="t20-btn btn btn-secondary">取消子任务</button>';
        $('button', node).onclick = async () => { try { await invoke('model_dispatch_cancel', { dispatchId: record.id }); toast('已取消子任务'); } catch (e) { toast(String(e)); } };
        chat.appendChild(node);
      } else if (node) {
        node.innerHTML = '<span>' + esc(record.annotation || '') + ' · ' + (payload.phase === 'done' ? '已完成，用量已分别记账' : payload.phase) + '</span>';
      }
    }).catch(() => {});
  }
  window.__t20 = { openAll, refs };
})();
