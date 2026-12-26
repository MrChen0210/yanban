(() => {
 const $ = id => document.getElementById(id);
 const api = async (path, body) => {
  const r = await fetch(path, {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  if (!r.ok) throw new Error((await r.text()).trim() || ('请求失败 ' + r.status));
  return r.json();
 };
 const li = text => { const n = document.createElement('li'); n.textContent = text; return n; };
 async function load() {
  try {
   const s = await api('/migration/usage', {action:'summary', days:Number($('usageDays').value)});
   $('usageStatus').textContent = s.total_requests ? '' : '这段时间还没有调用记录。';
   $('usageKpi').replaceChildren(
    li(`总请求 ${s.total_requests}（成功 ${s.success_requests} · 失败 ${s.failed_requests}）`),
    li(`总 Token ${s.total_tokens}（输入 ${s.input_tokens} · 输出 ${s.output_tokens}）`),
    li(`平均耗时 ${s.avg_duration_ms} ms`));
   const fill = (id, rows) => $(id).replaceChildren(...(rows.length ? rows : [li('暂无记录')]));
   fill('usageByDay', (s.by_day || []).filter(d => d.requests)
    .map(d => li(`${d.date} · ${d.requests} 次 · ${d.total_tokens} Token`)));
   fill('usageByModel', (s.by_model || [])
    .map(b => li(`${b.name} · ${b.requests} 次 · ${b.total_tokens} Token`)));
   fill('usageByChannel', (s.by_channel || [])
    .map(b => li(`${b.name || '未标注通道'} · ${b.requests} 次 · ${b.total_tokens} Token`)));
  } catch (e) { $('usageStatus').textContent = '读取失败：' + e.message; }
 }
 $('usageDays').addEventListener('change', load);
 $('redactRun').addEventListener('click', async () => {
  try {
   const r = await api('/migration/redact', {action:'mask', text:$('redactInput').value});
   $('redactOutput').textContent = r.count
    ? `已替换 ${r.count} 处，发送出去的是：\n${r.masked}`
    : '没有发现需要脱敏的内容，原文发送。';
  } catch (e) { $('redactOutput').textContent = '脱敏失败，已拦下不发送：' + e.message; }
 });
 load();
})();
