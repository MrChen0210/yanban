// Rendering and IPC only. Rust supplies units, ratios, states and measured values.
(() => {
  const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text !== undefined) e.textContent = text; return e; };
  const $ = id => document.getElementById(id);
  const invoke = (...args) => window.__TAURI__.core.invoke(...args);
  const fmt = n => n === null || n === undefined ? '未知' : new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 }).format(n);
  const stamp = n => n ? new Date(n).toLocaleString('zh-CN', { hour12: false }) : '来源未报告';
  const labels = { known: '已读取', partial: '部分已知', unknown: '未知', stale: '已过期' };
  let data, selected = 'all', busy = false, active = false, auto = true, timer, taskId;
  let root, countdownTimer;
  function setup() {
    root = $('panel-usage');
    root.append(el('p', 'panel-eyebrow', '额度与用量'), el('h1', '', '模型额度，一眼掌握'), el('p', 'panel-description', '按通道查看剩余额度与重置时间。接口未报告的数字保持未知。'));
    const toolbar = el('div', 'usage-toolbar');
    const status = el('span', 'usage-refresh-meta', '读取本机状态…'); status.id = 'usage-refresh-meta';
    const label = el('label', 'usage-auto'); const input = el('input'); input.type = 'checkbox'; input.checked = true; input.id = 'usage-auto';
    input.onchange = () => { auto = input.checked; schedule(); };
    label.append(input, '每 60 秒刷新');
    const refresh = el('button', 'text-button primary', '刷新额度'); refresh.id = 'usage-refresh'; refresh.onclick = () => refreshData();
    toolbar.append(status, label, refresh);
    const error = el('p', 'usage-error'); error.id = 'usage-error'; error.setAttribute('role', 'alert');
    const overview = el('div', 'usage-overview'); overview.id = 'usage-overview';
    const filters = el('div', 'usage-filters'); filters.id = 'usage-filters'; filters.setAttribute('aria-label', '按通道查看');
    const groups = el('div', 'usage-groups'); groups.id = 'usage-groups';
    const measured = el('section', 'usage-measured'); measured.id = 'usage-measured';
    root.append(toolbar, error, overview, filters, groups, measured);
    document.addEventListener('visibilitychange', schedule);
  }
  function schedule() { clearTimeout(timer); clearInterval(countdownTimer); if(active && !document.hidden) countdownTimer=setInterval(()=>root.querySelectorAll('[data-reset]').forEach(countdown),1000); if (active && auto && !document.hidden) timer = setTimeout(() => refreshData(), data?.auto_refresh_ms || 60000); }
  function countdown(e) { const ms = Number(e.dataset.reset) - Date.now(); if (ms <= 0) { e.textContent = '已到重置时间 · 等待刷新确认'; return; }
    const secs = Math.ceil(ms / 1000), days = Math.floor(secs / 86400), hours = Math.floor(secs % 86400 / 3600), mins = Math.floor(secs % 3600 / 60);
    e.textContent = '重置倒计时 ' + (days ? days + '天 ' : '') + hours + '时 ' + mins + '分 ' + (secs % 60) + '秒';
  }
  function stat(label, value, note) { const d = el('div', 'usage-stat'); d.append(el('span', '', label), el('strong', '', value), el('small', '', note)); return d; }
  function render() {
    if (!data) return;
    const all = data.groups.flatMap(g => g.buckets), known = all.filter(b => ['known','partial'].includes(b.state)).length;
    const low = all.filter(b => ['critical','warning'].includes(b.severity)).length, stale = all.filter(b => b.state === 'stale').length;
    const overview = $('usage-overview'); overview.replaceChildren();
    const ring = el('div', 'usage-ring'); ring.style.setProperty('--ratio', all.length ? known / all.length * 100 + '%' : '0%');
    const text = el('div'); text.append(el('strong', '', known + '/' + all.length), el('span', '', '已读额度窗口')); ring.append(text);
    overview.append(ring, stat('已接入视图', data.groups.length + ' 个通道组', '各来源独立核对'), stat('额度提醒', low + ' 个', '剩余 ≤20% 提醒 · ≤10% 告警'), stat('待核实窗口', (all.length - known) + ' 个', '含未知与过期 ' + stale + ' 个'));
    $('usage-refresh-meta').textContent = data.checked_at_ms ? '最近检查 ' + stamp(data.checked_at_ms) + ' · ' + data.elapsed_ms + ' ms' : '尚未刷新 · 单来源超时 8 秒';
    const filters = $('usage-filters'); filters.replaceChildren();
    for (const g of [{ id:'all',name:'全部通道' },...data.groups]) { const b = el('button', 'usage-filter' + (selected === g.id ? ' selected' : ''), g.name); b.id = 'usage-filter-' + g.id; b.setAttribute('aria-pressed', String(selected === g.id)); b.onclick = () => {selected = g.id; render();}; filters.append(b); }
    const groups = $('usage-groups'); groups.replaceChildren();
    data.groups.filter(g => selected === 'all' || selected === g.id).forEach(g => {
      const card = el('section', 'usage-channel'); card.id = 'usage-channel-' + g.id;
      const head = el('div', 'usage-channel-head'); const mark = el('span', 'usage-channel-mark', ({ xingchi:'星',magpie:'M','chatgpt-codex':'C',antigravity:'A',deepseek:'D',domestic:'国',local:'本' })[g.id] || '模');
      head.append(mark, el('h2', '', g.name)); card.append(head, el('p', 'usage-channel-note', g.note));
      const buckets = el('div', 'usage-buckets'); g.buckets.forEach(b => buckets.append(bucket(b))); card.append(buckets);
      if (g.models.length) {
        const detail = el('details', 'usage-models'); detail.open = selected !== 'all'; detail.append(el('summary', '', '模型清单与网关用量 · ' + g.models.length + ' 个'));
        detail.append(el('p', 'usage-model-note', '各模型独立额度：未知；账户共享额度见上方窗口。'));
        g.models.forEach(m => { const row = el('div','usage-model'); row.append(el('strong','',m.model),el('span','',fmt(m.requests) + ' 请求 · ' + fmt(m.tokens) + ' tokens'),el('small','',m.source));detail.append(row); });card.append(detail);
      }
      groups.append(card);
    });
    renderMeasured();
  }
  function bucket(b) {
    const row = el('article', 'usage-bucket ' + b.severity); row.dataset.bucket = b.id; row.dataset.state = b.state;
    const title = el('div', 'usage-bucket-title'); title.append(el('h3', '', b.label), el('span', 'usage-badge', labels[b.state])); row.append(title);
    const value = el('div', 'usage-value');
    value.append(el('strong', '', b.remaining_percent === null ? (b.remaining === null ? '—' : fmt(b.remaining)) : fmt(b.remaining_percent) + '%'), el('span', '', b.state === 'stale' ? '历史剩余' : b.remaining_percent === null && b.remaining !== null ? b.unit + ' 余额' : '剩余额度'));
    const bar = el('div', 'usage-bar'); bar.setAttribute('role', 'progressbar'); bar.setAttribute('aria-label', b.label + '剩余额度'); bar.setAttribute('aria-valuemin','0');bar.setAttribute('aria-valuemax','100');
    if (b.remaining_percent !== null) { const fill=el('span');fill.style.width=b.remaining_percent+'%';bar.append(fill);bar.setAttribute('aria-valuenow',String(b.remaining_percent)); }
    else { bar.classList.add('unknown'); bar.setAttribute('aria-valuetext', b.remaining === null ? '未知，来源未报告' : '仅余额已知，总量未知'); }
    const unit = b.unit ? ' ' + b.unit : '';
    const numbers = el('div','usage-numbers');numbers.append(el('span','','已用 '+fmt(b.used)+unit),el('span','','剩余 '+fmt(b.remaining)+unit),el('span','','总量 '+fmt(b.total)+unit));
    row.append(value,bar,numbers);
    if (b.resets_at_ms) { const reset=el('p','usage-reset');reset.dataset.reset=b.resets_at_ms;countdown(reset);reset.title=stamp(b.resets_at_ms);row.append(reset); } else row.append(el('p','usage-reset','重置时间：未知'));
    const reason = el('p','usage-reason', (b.severity==='critical'?'额度偏低 · ':b.severity==='warning'?'请留意额度 · ':'')+b.reason);
    if (b.model) row.append(el('p','usage-model-note','模型：'+b.model));
    const source = el('p','usage-source',b.source); const time=el('p','usage-time','来源更新 '+stamp(b.updated_at_ms)+' · 检查 '+stamp(b.checked_at_ms));
    row.append(reason,source,time);return row;
  }
  function renderMeasured() {
    const box = $('usage-measured');box.replaceChildren(el('h2','','本次应用会话 · 真实请求统计'), el('p','usage-channel-note','自 '+stamp(data.session_started_at_ms)+' 起计量；每次 HTTP 模型请求单独计数，暂停/失败也计入。未返回 usage 的 token 保持未知。'));
    const items = data.measured, requests = items.reduce((s,m)=>s+m.requests,0), covered=items.reduce((s,m)=>s+m.reported_requests,0);
    const stats = el('div','usage-session-stats');stats.append(stat('请求数',fmt(requests),'失败/中止 '+items.reduce((s,m)=>s+m.failed,0)),stat('已报告 token',requests && !covered ? '未知' : fmt(items.reduce((s,m)=>s+m.total_tokens,0)),covered+'/'+requests+' 请求报告 usage'),stat('累计请求耗时',fmt(items.reduce((s,m)=>s+m.duration_ms,0)/1000)+' s','实测 HTTP 持续时间；并发耗时累计'));
    box.append(stats);
    if (taskId) { const task = items.filter(m=>m.task_id===taskId);box.append(el('p','usage-current-task','当前任务 #'+taskId+' · '+task.reduce((s,m)=>s+m.requests,0)+' 请求 · 已报告 '+(task.length && !task.some(m=>m.reported_requests) ? '未知' : fmt(task.reduce((s,m)=>s+m.total_tokens,0)))+' tokens')); }
    items.forEach(m => {const row=el('div','usage-measured-row');row.append(el('strong','',m.channel_id+' · '+m.model),el('span','','任务 #'+m.task_id+' · '+m.requests+' 请求 · '+(m.reported_requests?fmt(m.total_tokens):'未知')+' tokens · '+fmt(m.duration_ms/1000)+' s'),el('small','','来源：本机 HTTP 计数 / 响应 usage · 更新 '+stamp(m.updated_at_ms)));box.append(row);});
  }
  async function refreshData() {
    if (busy) return;busy=true;$('usage-refresh').disabled=true;$('usage-refresh').textContent='正在刷新…';$('usage-error').textContent='';root.setAttribute('aria-busy','true');
    try { data=await invoke('refresh_usage');render(); } catch (_) { $('usage-error').textContent='用量刷新失败；请稍后重试。'; }
    finally {busy=false;$('usage-refresh').disabled=false;$('usage-refresh').textContent='刷新额度';root.setAttribute('aria-busy','false');schedule();}
  }
  window.UsagePage = {
    async enter() { if(!root) setup();active=true;try {data=await invoke('usage_snapshot');render();}catch(_){} await refreshData(); },
    leave() {active=false;clearTimeout(timer);clearInterval(countdownTimer);},
    task(id) {taskId=id;if(active&&data) invoke('usage_snapshot').then(s=>{data=s;renderMeasured();}).catch(()=>{});}
  };
})();
