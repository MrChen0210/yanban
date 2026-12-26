(() => {
 const $ = id => document.getElementById(id);
 const status = $('schedStatus'), list = $('schedList');
 let editingId = '';
 const api = async body => {
  const r = await fetch('/migration/scheduled-tasks', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  if (!r.ok) throw new Error((await r.text()).trim() || ('请求失败 ' + r.status));
  return r.json();
 };
 const fmt = ms => ms ? new Date(ms).toLocaleString('zh-CN', {hour12:false}) : '—';
 const ruleText = t => t.kind === 'daily' ? `每天 ${t.time_of_day}`
  : t.kind === 'weekly' ? `每周${'日一二三四五六'[t.weekday]} ${t.time_of_day}`
  : `每 ${t.every_minutes} 分钟`;
 function syncKind() {
  const k = $('schedKind').value;
  $('schedTimeWrap').hidden = k === 'interval';
  $('schedWeekdayWrap').hidden = k !== 'weekly';
  $('schedEveryWrap').hidden = k !== 'interval';
 }
 $('schedKind').addEventListener('change', syncKind); syncKind();
 async function load() {
  try {
   const tasks = await api({action:'list'});
   list.replaceChildren();
   if (!tasks.length) { status.textContent = '还没有定时任务，在上面新建一个。'; return; }
   status.textContent = `共 ${tasks.length} 个定时任务`;
   for (const t of tasks) {
    const li = document.createElement('li');
    const title = document.createElement('strong'); title.textContent = t.name;
    const meta = document.createElement('div');
    meta.textContent = `${ruleText(t)} · ${t.enabled ? '已启用' : '已停用'} · 下次 ${fmt(t.next_run_at_ms)} · 上次 ${fmt(t.last_run_at_ms)}`;
    const prompt = document.createElement('p'); prompt.textContent = t.prompt;
    const toggle = document.createElement('button'); toggle.type = 'button';
    toggle.textContent = t.enabled ? '停用' : '启用';
    toggle.addEventListener('click', async () => {
     try { await api({action:'update', id:t.id, name:t.name, prompt:t.prompt, kind:t.kind,
       time_of_day:t.time_of_day || '', weekday:t.weekday || 0, every_minutes:t.every_minutes || 0, enabled:!t.enabled});
      await load(); } catch (e) { status.textContent = '操作失败：' + e.message; }
    });
    const edit = document.createElement('button'); edit.type = 'button'; edit.textContent = '编辑';
    edit.addEventListener('click', () => {
     editingId = t.id;
     $('schedName').value = t.name; $('schedPrompt').value = t.prompt; $('schedKind').value = t.kind;
     $('schedTime').value = t.time_of_day || '09:00'; $('schedWeekday').value = String(t.weekday || 0);
     $('schedEvery').value = t.every_minutes || 60; syncKind();
     $('schedSubmit').textContent = '保存修改'; $('schedCancelEdit').hidden = false;
     $('schedName').focus();
    });
    const del = document.createElement('button'); del.type = 'button'; del.textContent = '删除';
    del.addEventListener('click', async () => {
     if (!confirm(`删除定时任务「${t.name}」？`)) return;
     try { await api({action:'delete', id:t.id}); await load(); }
     catch (e) { status.textContent = '删除失败：' + e.message; }
    });
    li.append(title, meta, prompt, toggle, edit, del);
    list.append(li);
   }
  } catch (e) { status.textContent = '读取失败：' + e.message; }
 }
 $('schedCancelEdit').addEventListener('click', () => {
  editingId = ''; $('schedForm').reset(); $('schedTime').value = '09:00'; syncKind();
  $('schedSubmit').textContent = '新建定时任务'; $('schedCancelEdit').hidden = true;
 });
 $('schedForm').addEventListener('submit', async ev => {
  ev.preventDefault();
  const body = {action: editingId ? 'update' : 'create', id: editingId,
   name: $('schedName').value.trim(), prompt: $('schedPrompt').value,
   kind: $('schedKind').value, time_of_day: $('schedTime').value,
   weekday: Number($('schedWeekday').value), every_minutes: Number($('schedEvery').value), enabled: true};
  try {
   await api(body);
   status.textContent = editingId ? '已保存修改' : '已新建定时任务';
   $('schedCancelEdit').click();
   await load();
  } catch (e) { status.textContent = '保存失败：' + e.message; }
 });
 load();
})();
