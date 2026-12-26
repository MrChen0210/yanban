(() => {
 const $ = id => document.getElementById(id);
 const status = $('artStatus'), list = $('artList');
 const api = async body => {
  const r = await fetch('/migration/artifacts', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  if (!r.ok) throw new Error((await r.text()).trim() || ('请求失败 ' + r.status));
  return r.json();
 };
 const fmt = ms => ms ? new Date(ms).toLocaleString('zh-CN', {hour12:false}) : '—';
 const kindText = {markdown:'Markdown', html:'网页', code:'代码', text:'文本', csv:'表格', json:'JSON'};
 let current = null;
 function preview(a) {
  current = a;
  $('artPreview').hidden = false;
  $('artPreviewTitle').textContent = a.title;
  $('artPreviewMeta').textContent = `${kindText[a.kind] || a.kind} · ${a.versions.length} 个版本 · 更新于 ${fmt(a.updated_at_ms)}`;
  const sel = $('artVersion'); sel.replaceChildren();
  a.versions.forEach((v, i) => {
   const o = document.createElement('option');
   o.value = String(i); o.textContent = `第 ${i + 1} 版 · ${fmt(v.created_at_ms)}`;
   sel.append(o);
  });
  sel.value = String(a.versions.length - 1);
  $('artPreviewBody').textContent = a.versions[a.versions.length - 1].content;
 }
 $('artVersion').addEventListener('change', () => {
  if (current) $('artPreviewBody').textContent = current.versions[Number($('artVersion').value)].content;
 });
 async function load() {
  try {
   const items = await api({action:'list', query:$('artQuery').value.trim(),
    favorite_only:$('artFavOnly').checked, trash:$('artTrash').checked});
   list.replaceChildren();
   if (!items.length) {
    status.textContent = $('artTrash').checked ? '回收站是空的。' : '还没有产物。去「对话」里让研伴生成内容，产物会自动收进这里。';
    $('artPreview').hidden = true; return;
   }
   status.textContent = `共 ${items.length} 个产物`;
   for (const a of items) {
    const li = document.createElement('li');
    const title = document.createElement('strong'); title.textContent = a.title;
    const meta = document.createElement('div');
    meta.textContent = `${kindText[a.kind] || a.kind} · ${a.versions.length} 个版本 · ${fmt(a.updated_at_ms)}${a.favorite ? ' · 已收藏' : ''}`;
    const open = document.createElement('button'); open.type = 'button'; open.textContent = '查看';
    open.addEventListener('click', () => preview(a));
    li.append(title, meta, open);
    if (!a.deleted_at_ms) {
     const fav = document.createElement('button'); fav.type = 'button';
     fav.textContent = a.favorite ? '取消收藏' : '收藏';
     fav.addEventListener('click', async () => { try { await api({action:'favorite', id:a.id}); await load(); }
      catch (e) { status.textContent = '操作失败：' + e.message; } });
     const del = document.createElement('button'); del.type = 'button'; del.textContent = '删除';
     del.addEventListener('click', async () => {
      if (!confirm(`删除产物「${a.title}」？会先进入回收站，保留 30 天。`)) return;
      try { await api({action:'delete', id:a.id}); $('artPreview').hidden = true; await load(); }
      catch (e) { status.textContent = '删除失败：' + e.message; } });
     li.append(fav, del);
    } else {
     const restore = document.createElement('button'); restore.type = 'button'; restore.textContent = '恢复';
     restore.addEventListener('click', async () => { try { await api({action:'restore', id:a.id}); await load(); }
      catch (e) { status.textContent = '恢复失败：' + e.message; } });
     const purge = document.createElement('button'); purge.type = 'button'; purge.textContent = '彻底删除';
     purge.addEventListener('click', async () => {
      if (!confirm(`彻底删除「${a.title}」？无法恢复。`)) return;
      try { await api({action:'purge', id:a.id}); $('artPreview').hidden = true; await load(); }
      catch (e) { status.textContent = '删除失败：' + e.message; } });
     li.append(restore, purge);
    }
    list.append(li);
   }
  } catch (e) { status.textContent = '读取失败：' + e.message; }
 }
 $('artSearch').addEventListener('submit', ev => { ev.preventDefault(); load(); });
 $('artFavOnly').addEventListener('change', load);
 $('artTrash').addEventListener('change', load);
 load();
})();
