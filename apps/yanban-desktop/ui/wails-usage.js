(() => {
 const $ = id => document.getElementById(id);
 const api = async (path, body) => {
  const r = await fetch(path, {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  if (!r.ok) throw new Error((await r.text()).trim() || ('请求失败 ' + r.status));
  return r.json();
 };
 const li = text => { const n = document.createElement('li'); n.textContent = text; return n; };
 // 与 usage-panel 同一归一：POST summary 形与 GET 包裹/别名/映射形都稳。
 function normalizeUsageSummary(raw) {
  const num = (...vals) => { for (const v of vals) { const n = Number(v); if (v != null && Number.isFinite(n)) return n; } return 0; };
  const rows = (value) => {
   const list = Array.isArray(value) ? value
    : value && typeof value === 'object' ? Object.entries(value).map(([name, v]) => ({ name, ...(v || {}) })) : [];
   return list.map((b) => ({
    name: String((b && (b.name || b.model || b.channel || b.id || b.key)) || '未标注'),
    date: b && b.date,
    requests: num(b && b.requests, b && b.count, b && b.request_count),
    total_tokens: num(b && b.total_tokens, b && b.tokens, b && b.total),
   }));
  };
  const src = raw && typeof raw === 'object' && !Array.isArray(raw) ? (raw.summary || raw.data || raw.result || raw) : {};
  return {
   total_tokens: num(src.total_tokens, src.tokens, num(src.input_tokens) + num(src.output_tokens)),
   input_tokens: num(src.input_tokens, src.prompt_tokens),
   output_tokens: num(src.output_tokens, src.completion_tokens),
   total_requests: num(src.total_requests, src.requests, src.request_count, src.total_calls),
   success_requests: num(src.success_requests, src.successful_requests, src.success),
   failed_requests: num(src.failed_requests, src.failure_requests, src.failed, src.errors),
   avg_duration_ms: Math.round(num(src.avg_duration_ms, src.average_duration_ms, src.avg_ms)),
   by_day: rows(src.by_day || src.days).filter((d) => d.date),
   by_model: rows(src.by_model || src.models),
   by_channel: rows(src.by_channel || src.channels),
  };
 }
 async function load() {
  try {
   const rawUsage = await api('/migration/usage', {action:'summary', days:Number($('usageDays').value)});
   const s = normalizeUsageSummary(rawUsage);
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
