// Rendering and input only. Ordering, filters, locations and storage are Rust-owned.
(() => {
  let snapshot = null, selectedId = null, busy = false;
  const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text) n.textContent = text; return n; };
  const popupIds = ['task-menu', 'task-submenu', 'recent-popup'];
  function closeMenus() { popupIds.forEach(id => $(id).classList.add('hidden')); ['recent-filter', 'recent-group'].forEach(id => $(id).setAttribute('aria-expanded', 'false')); }
  function place(menu, x, y) {
    menu.classList.remove('hidden');
    const r = menu.getBoundingClientRect();
    menu.style.left = Math.max(8, Math.min(x, innerWidth - r.width - 8)) + 'px';
    menu.style.top = Math.max(8, Math.min(y, innerHeight - r.height - 8)) + 'px';
  }
  function item(menu, label, key, action, cls = '', checked = null) {
    const b = el('button', cls); b.type = 'button'; b.setAttribute('role', checked === null ? 'menuitem' : 'menuitemradio');
    if (checked !== null) b.setAttribute('aria-checked', String(checked));
    b.append(el('span', '', label), el('kbd', '', key)); b.onclick = action; menu.append(b); return b;
  }
  const state = () => snapshot?.recent?.state;
  const taskById = id => snapshot?.tasks.find(t => t.id === id);
  const location = task => {
    const s = state(); const p = s.projects.find(p => p.id === task.project_id)?.name || task.project_id;
    const g = s.groups.find(g => g.id === task.group_id)?.name;
    return g ? p + ' / ' + g : p;
  };
  async function mutate(action) {
    const result = await invoke('recent_action', { action }); renderSession(result, true); return result;
  }
  async function preferences(patch) {
    closeMenus();
    try { await mutate({ kind: 'preferences', preferences: { ...state().preferences, ...patch, utc_offset_minutes: -new Date().getTimezoneOffset() } }); }
    catch (e) { notice(String(e)); render(snapshot); }
  }
  function select(id) { selectedId = id; document.querySelectorAll('.recent-row').forEach(r => r.classList.toggle('selected', Number(r.dataset.id) === id)); }
  function render(s) {
    snapshot = s; if (!s?.recent) return;
    const list = $('task-list'), fragment = document.createDocumentFragment(), st = state(), p = st.preferences;
    $('recent-sort').value = p.sort;
    $('recent-filter').classList.toggle('is-set', p.filter !== 'all' || !!p.project_id);
    $('recent-group').classList.toggle('is-set', p.grouping !== 'none');
    const filters = { all: '全部对话', unread: '未读', pinned: '置顶', archived: '已归档' }, groups = { none: '', project: '按项目', time: '按时间', group: '自定义分组' };
    const summary = [p.filter !== 'all' ? filters[p.filter] : '', p.project_id ? st.projects.find(v => v.id === p.project_id)?.name : '', groups[p.grouping]].filter(Boolean).join(' · ');
    $('recent-summary').textContent = summary; $('recent-summary').classList.toggle('hidden', !summary);
    $('archived-toggle').classList.toggle('hidden', !s.recent.archived_count && p.filter !== 'archived');
    $('archived-toggle').textContent = p.filter === 'archived' ? '返回最近对话' : '已归档（' + s.recent.archived_count + '）';
    const visible = s.recent.sections.flatMap(v => v.task_ids);
    if (!visible.includes(selectedId)) selectedId = visible.includes(s.current_task_id) ? s.current_task_id : null;
    for (const group of s.recent.sections) {
      const section = el('section', 'recent-section'); section.dataset.section = group.id;
      if (group.label) section.append(el('h3', '', group.label));
      for (const id of group.task_ids) {
        const task = taskById(id); if (!task) continue;
        const row = el('div', 'recent-row' + (id === selectedId ? ' selected' : '')); row.dataset.id = id;
        const b = el('button', 'task-item' + (id === s.current_task_id ? ' active' : '') + (task.pinned ? ' pinned' : '') + (task.unread ? ' unread' : '') + (task.depth ? ' subtask' : ''));
        b.dataset.id = id; b.title = task.title + '\n' + location(task) + '\n' + task.channel_id + ' / ' + task.model;
        b.setAttribute('aria-label', task.title + (task.unread ? '，未读' : '') + (task.pinned ? '，置顶' : ''));
        const badge = el('span', 'task-badge', task.state_label); badge.dataset.state = task.state;
        const modelLine = el('span', 'task-model');
        const mk = window.ModelUI?.mark?.(task.channel_id); if (mk) modelLine.append(mk);
        modelLine.append(el('span', 'task-model-text', (task.model || task.channel_id) + (task.reasoning_effort ? ' · ' + task.reasoning_effort : '')));
        b.append(el('span', 'task-text', task.title), badge, modelLine, el('small', 'task-location', location(task)));
        b.onfocus = () => select(id);
        b.onclick = async () => { select(id); closeMenus(); try { renderSession(await invoke('select_task', { taskId: id })); setView(null); notice(); } catch (e) { notice(String(e)); } };
        const more = el('button', 'task-more', '…'); more.id = 'task-more-' + id;
        more.setAttribute('aria-label', task.title + '的更多操作'); more.setAttribute('aria-haspopup', 'menu');
        more.onclick = e => openTaskMenu(e, task); row.oncontextmenu = e => openTaskMenu(e, task);
        row.append(b, more); section.append(row);
      }
      fragment.append(section);
    }
    if (!visible.length) fragment.append(el('p', 'empty-tasks', '没有符合条件的对话'));
    const focusId = list.contains(document.activeElement) ? Number(document.activeElement.closest('.recent-row')?.dataset.id) : null;
    const moreFocused = document.activeElement?.classList.contains('task-more');
    const scroll = list.scrollTop; list.replaceChildren(fragment); list.scrollTop = scroll;
    if (focusId) list.querySelector('[data-id="' + focusId + '"] ' + (moreFocused ? '.task-more' : '.task-item'))?.focus({ preventScroll: true });
    renderProjects();
  }
  function renderProjects() {
    let list = $('recent-projects');
    if (!list) { list = el('div', 'record-list'); list.id = 'recent-projects'; $('panel-projects').append(list); }
    list.replaceChildren();
    for (const p of state().projects) {
      const count = snapshot.tasks.filter(t => t.project_id === p.id && !t.archived).length;
      const archivedCount = snapshot.tasks.filter(t => t.project_id === p.id && t.archived).length;
      const b = el('button', 'project-entry'); b.dataset.recentProject = p.id;
      b.append(el('strong', '', p.name), el('small', '', count + ' 个对话' + (archivedCount ? ' · 已归档 ' + archivedCount : '')));
      b.onclick = async () => { await preferences({ project_id: p.id, filter: 'all', grouping: 'project' }); setView(null); };
      list.append(b);
    }
  }
  function openTaskMenu(e, task) {
    e.preventDefault(); closeMenus(); select(task.id);
    const menu = $('task-menu'); menu.replaceChildren();
    const entries = [['unread', task.unread ? '标记已读' : '标记未读', 'U'], ['pin', task.pinned ? '取消置顶' : '置顶', 'P'], ['rename', '重命名', 'R'], ['project', '添加到项目', '›'], ['group', '移至分组', '›'], ['archive', task.archived ? '取消归档' : '归档', 'A'], ['delete', '删除', 'Backspace']];
    for (const [action, label, key] of entries) {
      const b = item(menu, label, key, () => run(action, task.id), action === 'delete' ? 'danger' : '');
      b.dataset.taskAction = action;
      if (action === 'project' || action === 'group') b.setAttribute('aria-haspopup', 'menu');
    }
    const r = e.currentTarget?.getBoundingClientRect();
    place(menu, e.type === 'contextmenu' ? e.clientX : (r?.right || 180), e.type === 'contextmenu' ? e.clientY : (r?.top || 180));
    menu.querySelector('button').focus();
  }
  async function run(action, id) {
    const task = taskById(id); if (!task || busy) return;
    if (action === 'project' || action === 'group') { submenu(action, task); return; }
    closeMenus(); busy = true;
    try {
      if (action === 'unread') await mutate({ kind: 'unread', task_id: id, unread: !task.unread });
      else if (action === 'pin') renderSession(await invoke('pin_task', { taskId: id, pinned: !task.pinned }), true);
      else if (action === 'rename') {
        const title = await showModal({ title: '重命名对话', input: true, value: task.title, okText: '保存' });
        if (title === null) return; renderSession(await invoke('rename_task', { taskId: id, title }), true);
      } else if (action === 'archive') renderSession(await invoke('archive_task', { taskId: id, archived: !task.archived }), true);
      else if (action === 'delete') {
        const ok = await showModal({ title: '删除对话？', text: '“' + task.title + '”及其消息将从本机删除。此操作无法恢复。', okText: '删除对话', danger: true });
        if (!ok) return; renderSession(await invoke('delete_task', { taskId: id }), true);
      }
      notice(action === 'delete' ? '对话已删除' : '已保存');
    } catch (e) { notice(String(e)); }
    finally { busy = false; $('task-list').querySelector('.recent-row.selected .task-item')?.focus({ preventScroll: true }); }
  }
  function submenu(kind, task) {
    const menu = $('task-submenu'); menu.replaceChildren(); const st = state();
    async function apply(action) { closeMenus(); try { await mutate(action); notice('已保存归属'); } catch (e) { notice(String(e)); } }
    if (kind === 'project') {
      for (const p of st.projects) { const b = item(menu, p.name, task.project_id === p.id ? '✓' : '', () => apply({ kind: 'project', task_id: task.id, project_id: p.id })); b.dataset.projectId = p.id; }
    } else {
      item(menu, '移出分组（保留项目）', '', () => apply({ kind: 'group', task_id: task.id, group_id: null })).dataset.groupId = '';
      for (const g of st.groups) {
        const project = st.projects.find(p => p.id === g.project_id)?.name;
        const b = item(menu, project + ' / ' + g.name, task.group_id === g.id ? '✓' : '', () => apply({ kind: 'group', task_id: task.id, group_id: g.id })); b.dataset.groupId = g.id;
      }
    }
    const add = item(menu, kind === 'project' ? '新建项目…' : '新建分组…', '＋', async () => {
      closeMenus(); const name = await showModal({ title: kind === 'project' ? '新建项目' : '新建分组', input: true, okText: '创建并移动' });
      if (name === null) return; await apply({ kind: kind === 'project' ? 'create_project' : 'create_group', task_id: task.id, name });
    }); add.dataset.create = kind;
    const r = $('task-menu').getBoundingClientRect(); place(menu, r.right + 4, r.top + 65); menu.querySelector('button').focus();
  }
  function optionMenu(kind, button) {
    const wasOpen = button.getAttribute('aria-expanded') === 'true'; closeMenus(); if (wasOpen || !state()) return;
    const menu = $('recent-popup'); menu.replaceChildren(); const p = state().preferences;
    if (kind === 'filter') {
      for (const [value, label] of [['all', '全部对话'], ['unread', '未读'], ['pinned', '置顶'], ['archived', '已归档']]) {
        item(menu, label, '', () => preferences({ filter: value }), '', p.filter === value).dataset.filter = value;
      }
      for (const project of [{ id: null, name: '所有项目' }, ...state().projects]) {
        item(menu, project.name, '', () => preferences({ project_id: project.id }), '', p.project_id === project.id).dataset.projectFilter = project.id || '';
      }
    } else {
      for (const [value, label] of [['none', '不分组'], ['project', '按项目'], ['time', '按时间'], ['group', '自定义分组']]) {
        item(menu, label, '', () => preferences({ grouping: value }), '', p.grouping === value).dataset.grouping = value;
      }
    }
    const r = button.getBoundingClientRect(); place(menu, r.left, r.bottom + 3); button.setAttribute('aria-expanded', 'true'); menu.querySelector('button').focus();
  }
  $('recent-sort').onchange = e => preferences({ sort: e.target.value });
  $('recent-filter').onclick = () => optionMenu('filter', $('recent-filter'));
  $('recent-group').onclick = () => optionMenu('group', $('recent-group'));
  $('archived-toggle').onclick = () => preferences({ filter: state().preferences.filter === 'archived' ? 'all' : 'archived' });
  document.addEventListener('click', e => { const path = e.composedPath(); if (!popupIds.some(id => path.includes($(id))) && !path.includes($('recent-filter')) && !path.includes($('recent-group')) && !path.some(n => n?.classList?.contains('task-more'))) closeMenus(); });
  document.addEventListener('keydown', e => {
    const modal = !$('modal').classList.contains('hidden');
    if (modal) {
      if (e.key === 'Escape') { e.preventDefault(); closeModal($('modal-input').classList.contains('hidden') ? false : null); }
      if (e.key === 'Enter' && e.target === $('modal-input') && !e.isComposing) { e.preventDefault(); $('modal-ok').click(); }
      if (e.key === 'Tab') {
        const controls = [...$('modal').querySelectorAll('input,button')].filter(n => !n.classList.contains('hidden'));
        const i = controls.indexOf(document.activeElement), next = (i + (e.shiftKey ? -1 : 1) + controls.length) % controls.length; e.preventDefault(); controls[next].focus();
      }
      return;
    }
    if (e.key === 'Escape') { closeMenus(); $('task-list').querySelector('.recent-row.selected .task-item')?.focus({ preventScroll: true }); return; }
    const inMenu = popupIds.some(id => $(id).contains(e.target));
    if (inMenu && ['ArrowDown', 'ArrowUp'].includes(e.key)) {
      const list = [...e.target.closest('[role=menu]').querySelectorAll('button')], i = list.indexOf(e.target);
      e.preventDefault(); list[(i + (e.key === 'ArrowDown' ? 1 : -1) + list.length) % list.length]?.focus(); return;
    }
    if (e.defaultPrevented || e.repeat || e.isComposing || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || e.target.closest('input,textarea,select,[contenteditable]:not([contenteditable=false]),[role=textbox]')) return;
    if (!$('settings-overlay')?.classList.contains('hidden') || !$('composer-menu').classList.contains('hidden')) return;
    if (!inMenu && !e.target.closest('#task-list')) return;
    const action = { u: 'unread', p: 'pin', r: 'rename', a: 'archive', Backspace: 'delete' }[e.key.length === 1 ? e.key.toLowerCase() : e.key];
    if (action && selectedId && taskById(selectedId)) { e.preventDefault(); run(action, selectedId); }
  });
  window.RecentUI = { render, openTaskMenu };
  if (current) render(current);
})();
