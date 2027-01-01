// 真实用量面板：Magpie 读 Magpie 端口，CLI 读自身会话记录，自定义供应商读余额接口；
// 拿不到数据的来源一律显示「暂无数据」，不编造进度条、百分比或重置时间。
(() => {
  'use strict';
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])));
  const fmt = (value) => value === null || value === undefined ? '暂无数据' : new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 }).format(value);
  const fmtPct = (n) => (Math.round(n * 10) / 10).toLocaleString('zh-CN', { maximumFractionDigits: 1 });
  const stampOrRaw = (v) => {
    if (!v) return '';
    const d = new Date(v);
    if (Number.isNaN(d.getTime())) return String(v);
    return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
  };
  // 账号展示脱敏：手机号隐藏中间四位且不显示 +86 前缀（带不带 +86/86、是否已脱敏都归一为
  // 183****2931 这种形式）；邮箱原样显示，非手机号保持原样。
  function maskPhoneAccount(raw) {
    const s = String(raw == null ? '' : raw).trim();
    if (!s) return '';
    const compact = s.replace(/[\s-]/g, '');
    const m = /^(?:\+?86)?(1[3-9]\d)(?:\d{4}|\*{4})(\d{4})$/.exec(compact);
    if (m) return m[1] + '****' + m[2];
    return s;
  }
  // 额度卡账号：优先别名（如已脱敏的手机号），其次登录账号。
  function quotaCardAccount(card) {
    if (!card || typeof card !== 'object') return '';
    return maskPhoneAccount(card.alias || card.user || '');
  }
  function renderQuotaCard(card) {
    const wins = Array.isArray(card.windows) ? card.windows : [];
    const acct = quotaCardAccount(card);
    return '<div class="wq-card">' +
      '<div class="wq-head"><b>' + esc(card.name || card.provider || '额度账户') + '</b>' +
      (card.plan ? '<span class="wq-plan">' + esc(card.plan) + '</span>' : '') + '</div>' +
      (acct ? '<div class="wq-acct" title="登录账号">' + esc(acct) + '</div>' : '') +
      (card.balance ? '<div class="wq-sub">余额：<b>' + esc(card.balance) + '</b></div>' : '') +
      (wins.length ? wins.map((w) => {
        const hasUsed = typeof w.used === 'number' && Number.isFinite(w.used);
        if (w.unlimited) {
          return '<div class="wq-win"><div class="wq-win-top"><span>' + esc(w.name || '窗口') + '</span><span class="wq-tag">不限量</span></div>' +
            (w.text || w.display ? '<div class="wq-sub">' + esc(w.text || w.display) + '</div>' : '') + '</div>';
        }
        if (!hasUsed) {
          return '<div class="wq-win"><div class="wq-win-top"><span>' + esc(w.name || '窗口') + '</span><span class="wq-tag muted">余量未提供</span></div>' +
            (w.text || w.display ? '<div class="wq-sub">' + esc(w.text || w.display) + '</div>' : '<div class="wq-sub">来源未报告百分比，不画进度条</div>') + '</div>';
        }
        const used = Math.max(0, Math.min(100, w.used));
        const remain = Math.max(0, Math.min(100, 100 - used));
        const level = used >= 90 ? 'hot' : used >= 75 ? 'warn' : '';
        return '<div class="wq-win"><div class="wq-win-top"><span>' + esc(w.name || '窗口') + '</span><span class="wq-pct ' + level + '">剩余 ' + fmtPct(remain) + '%</span></div>' +
          '<div class="wq-bar"><i class="' + level + '" style="width:' + used.toFixed(1) + '%"></i></div>' +
          '<div class="wq-sub">已用 ' + fmtPct(used) + '%' +
          (w.resetsAt ? ' · 重置 ' + esc(stampOrRaw(w.resetsAt)) : '') + '</div>' +
          (w.text || w.display ? '<div class="wq-sub">' + esc(w.text || w.display) + '</div>' : '') + '</div>';
      }).join('') : '<div class="wq-sub">该来源未返回额度窗口</div>') +
      (card.asOf ? '<div class="wq-asof">额度更新于 ' + esc(stampOrRaw(card.asOf)) + '</div>' : '') +
      '</div>';
  }
  window.__ybUsageQuota = { maskPhoneAccount: maskPhoneAccount, quotaCardAccount: quotaCardAccount, renderQuotaCard: renderQuotaCard };
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const oldButton = document.getElementById('usageBtn');
  const panel = document.getElementById('usagePanel');
  if (!oldButton || !panel) return;
  const button = oldButton.cloneNode(true);
  oldButton.replaceWith(button);
  let range = 'today';
  let open = false;
  let timer = null;

  const RANGES = [['today', '今天', 'day'], ['7d', '本周', 'week'], ['30d', '本月', 'month'], ['all', '全部', 'all']];
  // 用量返回两种形状都稳：POST {action:'summary',days} 的汇总形
  // {total_tokens,total_requests,by_model:[{name,...}]} 与 GET
  // /migration/usage 可能的包裹/别名字段/对象映射/事件数组形，
  // 统一归一后再渲染，缺字段显示 0/暂无记录，不编造。
  function normalizeUsageSummary(raw) {
    const num = (...vals) => { for (const v of vals) { const n = Number(v); if (v != null && Number.isFinite(n)) return n; } return 0; };
    const rows = (value) => {
      const list = Array.isArray(value) ? value
        : value && typeof value === 'object' ? Object.entries(value).map(([name, v]) => ({ name, ...(v || {}) })) : [];
      return list.map((b) => ({
        name: String((b && (b.name || b.model || b.channel || b.id || b.key)) || '未标注'),
        requests: num(b && b.requests, b && b.count, b && b.request_count),
        total_tokens: num(b && b.total_tokens, b && b.tokens, b && b.total),
      })).filter((b) => b.requests || b.total_tokens);
    };
    let src = raw && typeof raw === 'object' ? (raw.summary || raw.data || raw.result || raw) : {};
    if (Array.isArray(raw)) { // 事件数组形：逐条聚合
      src = { total_requests: raw.length, by_model: {}, by_channel: {} };
      for (const e of raw) {
        const tokens = num(e && e.total_tokens, e && e.tokens, num(e && e.input_tokens) + num(e && e.output_tokens));
        src.total_tokens = num(src.total_tokens) + tokens;
        src.input_tokens = num(src.input_tokens) + num(e && e.input_tokens);
        src.output_tokens = num(src.output_tokens) + num(e && e.output_tokens);
        if (e && (e.success === false || e.failed || e.error)) src.failed_requests = num(src.failed_requests) + 1;
        for (const [field, key] of [['by_model', e && (e.model || e.model_id)], ['by_channel', e && (e.channel || e.channel_id)]]) {
          const name = String(key || '未标注');
          const bucket = src[field][name] || (src[field][name] = { requests: 0, total_tokens: 0 });
          bucket.requests += 1; bucket.total_tokens += tokens;
        }
      }
      src.success_requests = src.total_requests - num(src.failed_requests);
    }
    return {
      total_tokens: num(src.total_tokens, src.tokens, num(src.input_tokens) + num(src.output_tokens)),
      input_tokens: num(src.input_tokens, src.prompt_tokens),
      output_tokens: num(src.output_tokens, src.completion_tokens),
      total_requests: num(src.total_requests, src.requests, src.request_count, src.total_calls, num(src.success_requests) + num(src.failed_requests)),
      success_requests: num(src.success_requests, src.successful_requests, src.success),
      failed_requests: num(src.failed_requests, src.failure_requests, src.failed, src.errors),
      avg_duration_ms: Math.round(num(src.avg_duration_ms, src.average_duration_ms, src.avg_ms, src.mean_duration_ms)),
      by_model: rows(src.by_model || src.models),
      by_channel: rows(src.by_channel || src.channels),
      by_task: rows(src.by_task),
      by_agent: rows(src.by_agent),
      by_day: Array.isArray(src.by_day) ? src.by_day : [],
    };
  }
  let usageState = null;
  async function fetchUsageJson(path, body) {
    const r = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body), cache: 'no-store',
    });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* text error */ }
    if (!r.ok) {
      const detail = (data && (data.error || data.message || data.reason)) || String(text || '').trim().slice(0, 160);
      const nextStep = data && (data.next_step || data.next_action);
      const code = data && (data.error_code || data.reason);
      throw new Error((detail || ('HTTP ' + r.status)) + (code && detail !== code ? '（' + code + '）' : '') + (nextStep && String(nextStep) !== detail ? '；' + nextStep : ''));
    }
    if (data && (data.pending_authorization || data.status === 'waiting_approval')) {
      throw new Error('该操作需要授权/审批，尚未执行完成' + (data.next_step ? '：' + data.next_step : ''));
    }
    return data;
  }
  async function fetchUsageGet(path) {
    const r = await fetch(path, { method: 'GET', cache: 'no-store' });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* text */ }
    if (!r.ok) throw new Error((data && (data.error || data.message)) || String(text || '').trim().slice(0, 120) || ('HTTP ' + r.status));
    if (!data || typeof data !== 'object' || Array.isArray(data)) throw new Error('账本返回格式异常');
    return data;
  }
  function renderPanel() {
    const st = usageState || { summary: null, sumErr: '', quota: null, quotaErr: '', loading: false };
    const item = RANGES.find((x) => x[0] === range) || RANGES[0];
    const s = st.summary;
    const unknownReq = s ? (s.unknown_requests || 0) : 0;
    const noTokens = s && s.usage_available === false;
    const rangeText = s && s.from_ms
      ? ('自 ' + new Date(s.from_ms).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) + ' 起')
      : (item[0] === 'all' ? '全部时间累计' : item[0] === 'today' ? '本机自然日（00:00 起）' : item[0] === '7d' ? '本机自然周（周一 00:00 起）' : '本机自然月（1 日 00:00 起）');
    const bucketRows = (items) => (items && items.length)
      ? items.slice(0, 6).map((b) => '<div class="wu-row"><span title="' + esc(b.name) + '">' + esc(b.name || '未标注') + '</span><span>' +
          fmt(b.requests) + ' 次 · ' + (s && s.usage_available === false ? 'Token 未返回' : fmt(b.total_tokens) + ' Token') + '</span></div>').join('')
      : '<div class="wq-sub" style="padding:6px 0">该周期暂无记录</div>';
    let html = '<div class="usage-head"><div><div class="usage-title">模型用量</div>' +
      '<div class="usage-updated">' + (st.loading ? '正在刷新…' : '读取于 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false })) + '</div></div>' +
      '<button class="usage-refresh" id="usageRefresh" type="button" aria-label="刷新用量" title="重新读取账本与额度"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg></button></div>' +
      '<div class="usage-controls"><div class="usage-seg" role="group" aria-label="统计周期">' +
      RANGES.map(([key, label]) => '<button type="button" data-usage-range="' + key + '" class="' + (range === key ? 'on' : '') + '" aria-pressed="' + (range === key) + '">' + label + '</button>').join('') +
      '</div></div>';
    html += '<section class="usage-card wu-card">' +
      '<div class="wu-sec-title">本机调用账本<span>' + esc(item[1]) + ' · ' + esc(rangeText) + '</span></div>' +
      (st.sumErr
        ? '<div class="wu-err">调用账本读取失败：' + esc(st.sumErr) + '<br><small>未连接桌面核心时无法读取真实账本，不把失败当作 0 用量。</small></div>'
        : (s ? '<div class="usage-kpis wu-kpis">' +
          '<div class="usage-kpi"><b>' + (noTokens ? '未返回' : fmt(s.provider_tokens != null ? s.provider_tokens : s.total_tokens)) + '</b><span>上游 Token</span><small>' + (noTokens ? '上游未回报用量' : '输入 ' + fmt(s.provider_input_tokens != null ? s.provider_input_tokens : s.input_tokens) + ' · 输出 ' + fmt(s.provider_output_tokens != null ? s.provider_output_tokens : s.output_tokens)) + '</small></div>' +
          '<div class="usage-kpi"><b>' + fmt(s.total_requests) + '</b><span>调用次数</span><small>成功 ' + fmt(s.success_requests) + ' · 失败 ' + fmt(s.failed_requests) + '</small></div>' +
          '<div class="usage-kpi"><b>' + fmt(s.avg_duration_ms) + '</b><span>平均耗时 (ms)</span><small>' + (unknownReq ? unknownReq + ' 次未返回 Token' : '单位：次 / Token') + '</small></div>' +
          '</div>' + (!noTokens && s.usage_complete === false ? '<div class="wq-sub" style="margin-top:6px;color:#b25000">部分调用未回报 Token，上方仅为已回报上游合计（非全部估算值）。</div>' : '') + (s.total_requests === 0 ? '<div class="wq-sub" style="margin-top:8px">该周期还没有调用记录，0 为本机账本真实计数。</div>' : '')
          : '<div class="wq-sub">读取中…</div>')) +
      '</section>';
    if (s && !st.sumErr && s.total_requests > 0) {
      html += '<section class="usage-card wu-card"><div class="wu-sec-title">按模型（Token / 次）</div>' + bucketRows(s.by_model) + '</section>';
      if ((s.by_channel || []).length) html += '<section class="usage-card wu-card"><div class="wu-sec-title">按通道（Token / 次）</div>' + bucketRows(s.by_channel) + '</section>';
      if ((s.by_task || []).length) html += '<section class="usage-card wu-card"><div class="wu-sec-title">按任务（Token / 次）</div>' + bucketRows(s.by_task) + '</section>';
      if ((s.by_agent || []).length) html += '<section class="usage-card wu-card"><div class="wu-sec-title">按智能体（Token / 次）</div>' + bucketRows(s.by_agent) + '</section>';
    }
    html += '<section class="usage-card wu-card"><div class="wu-sec-title">额度与余量<span>Magpie 本地网关 · 单位 %</span></div>';
    if (st.quotaErr) {
      html += '<div class="wu-err">额度余量读取失败：' + esc(st.quotaErr) +
        '<br><button type="button" class="wq-retry" id="wqRetry">重试额度查询</button></div>';
    } else if (st.quota) {
      const cards = Array.isArray(st.quota.cards) ? st.quota.cards : [];
      html += cards.length
        ? '<div class="wq-grid">' + cards.map(renderQuotaCard).join('') + '</div>'
        : '<div class="wq-sub" style="padding:6px 0">Magpie 已响应，但当前没有配置可用额度账户（非 0 余量，是未返回账户卡）。</div>';
    } else {
      html += '<div class="wq-sub" style="padding:6px 0">正在查询 Magpie 额度…</div>';
    }
    html += '</section><div class="usage-foot">Token 与调用次数来自本机 usage 账本；余量来自 Magpie 额度窗口（已用 % 换算为剩余 %）。缓存读/写、推理 Token 与首字延迟账本未记录，显示未报告、不编造 0。</div>';
    panel.innerHTML = html;
    panel.classList.add('wails-usage');
    panel.removeAttribute('aria-busy');
    const refresh = panel.querySelector('#usageRefresh');
    if (refresh) refresh.onclick = (event) => { event.stopPropagation(); refreshUsage(true); };
    const retry = panel.querySelector('#wqRetry');
    if (retry) retry.onclick = (event) => { event.stopPropagation(); refreshQuota(true); };
    panel.querySelectorAll('[data-usage-range]').forEach((btn) => {
      btn.onclick = (event) => { event.stopPropagation(); range = btn.dataset.usageRange; refreshSummary(); };
    });
  }
  async function refreshSummary() {
    const period = (RANGES.find((item) => item[0] === range) || RANGES[0])[2];
    try {
      const raw = await fetchUsageGet('/migration/usage?period=' + encodeURIComponent(period));
      const sum = normalizeUsageSummary(raw);
      sum.unknown_requests = Number(raw && raw.unknown_requests) || 0;
      if (raw && raw.usage_available === false) sum.usage_available = false;
      sum.usage_complete = raw && raw.usage_complete;
      if (raw && raw.provider_tokens != null) sum.provider_tokens = raw.provider_tokens;
      if (raw && raw.provider_input_tokens != null) sum.provider_input_tokens = raw.provider_input_tokens;
      if (raw && raw.provider_output_tokens != null) sum.provider_output_tokens = raw.provider_output_tokens;
      if (raw && raw.from_ms) sum.from_ms = raw.from_ms;
      usageState = Object.assign(usageState || {}, { summary: sum, sumErr: '' });
    } catch (e) {
      // 兼容尚未更新到 stage2 的后端（无 GET /migration/usage 时回落旧 POST summary）
      try {
        const daysMap = { day: 1, week: 7, month: 30, all: 0 };
        const raw = await fetchUsageJson('/migration/usage', { action: 'summary', days: daysMap[period] });
        const sum = normalizeUsageSummary(raw);
        sum.unknown_requests = Number(raw && raw.unknown_requests) || 0;
        if (raw && raw.usage_available === false) sum.usage_available = false;
        if (raw && raw.from_ms) sum.from_ms = raw.from_ms;
        usageState = Object.assign(usageState || {}, { summary: sum, sumErr: '' });
      } catch (e2) {
        usageState = Object.assign(usageState || {}, { summary: null, sumErr: String(e && e.message || e) });
      }
    }
    renderPanel();
  }
  async function refreshQuota(force) {
    usageState = Object.assign(usageState || {}, { quotaErr: '' });
    try {
      const raw = await fetchUsageJson('/migration/magpie-quota', { mode: 'local', refresh: Boolean(force) });
      usageState.quota = raw || { cards: [] }; usageState.quotaErr = '';
    } catch (e) {
      usageState.quota = null;
      usageState.quotaErr = String(e && e.message || e);
    }
    renderPanel();
  }
  async function refreshUsage(force) {
    usageState = Object.assign(usageState || {}, { loading: true });
    renderPanel();
    await Promise.all([refreshSummary(), refreshQuota(force)]);
    if (usageState) usageState.loading = false;
    renderPanel();
  }

  function closePanel() {
    open = false;
    panel.classList.remove('open');
    panel.setAttribute('aria-hidden', 'true');
    button.classList.remove('open');
    button.setAttribute('aria-expanded', 'false');
    clearInterval(timer);
  }
  async function toggle(event) {
    event.stopPropagation();
    event.preventDefault();
    if (open) { closePanel(); return; }
    open = true;
    panel.setAttribute('aria-busy', 'true');
    panel.innerHTML = '<div class="usage-head"><div><div class="usage-title">模型用量</div>' +
      '<div class="usage-updated">正在读取本机调用记录…</div></div></div>' +
      '<section class="usage-card"><div class="usage-q-meta">读取中，马上显示真实用量；没有记录会如实显示暂无记录。</div></section>';
    panel.classList.add('open');
    panel.removeAttribute('aria-hidden');
    button.classList.add('open');
    button.setAttribute('aria-expanded', 'true');
    await refreshUsage(false);
    timer = setInterval(() => { if (open) refreshUsage(false); }, 60_000);
  }
  window.closeUsagePanel = closePanel;
  button.addEventListener('click', toggle);
  button.addEventListener('keydown', (event) => { if (event.key === 'Enter' || event.key === ' ') toggle(event); });
  document.addEventListener('click', (event) => {
    if (open && !panel.contains(event.target) && !button.contains(event.target)) closePanel();
  });
  document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && open) closePanel(); });
})();
