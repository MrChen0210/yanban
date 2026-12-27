// 真实用量面板：Magpie 读 Magpie 端口，CLI 读自身会话记录，自定义供应商读余额接口；
// 拿不到数据的来源一律显示「暂无数据」，不编造进度条、百分比或重置时间。
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  const wails = !tauri && new URLSearchParams(location.search).get('runtime') === 'wails';
  if ((!tauri || !tauri.core || !tauri.core.invoke) && !wails) return;
  const invoke = tauri && tauri.core ? tauri.core.invoke : null;
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])));
  const fmt = (value) => value === null || value === undefined ? '暂无数据' : new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 }).format(value);
  const stamp = (value) => value ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '未知';
  const RANGES = [['today', '今天'], ['24h', '24 小时'], ['7d', '7 天'], ['30d', '30 天'], ['all', '全部']];
  const oldButton = document.getElementById('usageBtn');
  const panel = document.getElementById('usagePanel');
  if (!oldButton || !panel) return;
  const button = oldButton.cloneNode(true);
  oldButton.replaceWith(button);
  let data = null;
  let history = null;
  let detail = null;
  let sortBy = 'tokens';
  let busy = false;
  let mode = 'used';
  let range = 'today';
  let open = false;
  let timer = null;

  const groupIcon = (id) => ({ xingchi: 'openai', magpie: 'magpie', 'chatgpt-codex': 'openai', 'cli-codex': 'openai', antigravity: 'antigravity', deepseek: 'deepseek', domestic: 'alibaba', local: 'ollama' })[id] || 'default';
  const icon = (key) => (window.lobeIcon && window.LOBE_ICONS && window.LOBE_ICONS[key]) ? window.lobeIcon(key) : '';
  const percentFor = (bucket) => {
    if (bucket.remaining_percent === null || bucket.remaining_percent === undefined) return null;
    return mode === 'used' ? 100 - bucket.remaining_percent : bucket.remaining_percent;
  };
  const unit = (bucket) => bucket.unit ? ' ' + bucket.unit : '';
  const known = (bucket) => bucket.state === 'known' || bucket.state === 'partial';

  function quota(bucket) {
    const pct = percentFor(bucket);
    const level = pct === null ? '' : pct >= 90 ? 'hot' : pct >= 80 ? 'warn' : '';
    if (!known(bucket) || pct === null) {
      const hasNumber = bucket.used !== null || bucket.remaining !== null || bucket.total !== null;
      const status = bucket.state === 'stale' ? '已过期' : '暂无数据';
      return '<div class="usage-q' + (bucket.label ? '' : ' full') + '">' +
        '<div class="usage-q-top"><span class="usage-q-label">' + icon(bucket.brand_icon) + ' ' + esc(bucket.label) + '</span>' +
        '<span class="usage-q-pct idle">' + status + '</span></div>' +
        (hasNumber ? '<div class="usage-q-value">已用 ' + fmt(bucket.used) + unit(bucket) + ' · 剩余 ' + fmt(bucket.remaining) + unit(bucket) + '</div>' : '') +
        '<div class="usage-q-meta">' + esc(bucket.reason || '来源未提供可核验数据') + '</div></div>';
    }
    return '<div class="usage-q' + (bucket.label ? '' : ' full') + '">' +
      '<div class="usage-q-top"><span class="usage-q-label">' + icon(bucket.brand_icon) + ' ' + esc(bucket.label) + '</span>' +
      '<span class="usage-q-pct ' + level + '">' + (mode === 'used' ? '已用 ' : '剩余 ') + Math.round(pct * 10) / 10 + '%</span></div>' +
      '<div class="usage-q-value">已用 ' + fmt(bucket.used) + unit(bucket) + ' · 剩余 ' + fmt(bucket.remaining) + unit(bucket) + ' · 总量 ' + fmt(bucket.total) + unit(bucket) + '</div>' +
      '<div class="usage-bar"><span class="' + level + '" style="width:' + Math.max(0, Math.min(100, pct)) + '%"></span></div>' +
      '<div class="usage-q-meta">' + (bucket.resets_at_ms ? '重置：' + stamp(bucket.resets_at_ms) : '重置时间：暂无数据') + ' · ' + esc(bucket.reason) + '</div></div>';
  }

  function modelRow(model) {
    const progress = model.remaining_percent === null || model.remaining_percent === undefined ? null : (mode === 'used' ? 100 - model.remaining_percent : model.remaining_percent);
    return '<div class="usage-model" style="display:flex;align-items:center;gap:8px">' +
      '<span class="usage-card-ico" style="width:24px;height:24px;flex-basis:24px">' + icon(model.brand_icon) + '</span>' +
      '<div style="flex:1;min-width:0"><strong style="display:block;font-size:12.5px;color:var(--ink);white-space:nowrap;overflow:hidden;text-overflow:ellipsis">' + esc(model.model) + '</strong>' +
      '<span style="font-size:11.5px;color:var(--sub)">' + (model.requests === null ? '暂无数据' : fmt(model.requests) + ' 请求') + ' · ' + (model.tokens === null ? '暂无数据' : fmt(model.tokens) + ' tokens') + '</span>' +
      (progress === null ? '' : '<div class="usage-bar" style="margin-top:4px"><span style="width:' + Math.max(0, Math.min(100, progress)) + '%"></span></div>') +
      '</div><small style="font-size:11px;color:var(--sub);max-width:140px;text-align:right">' + esc(model.quota_label || model.source) + '</small></div>';
  }

  function historyForGroup(groupId) {
    const rows = (history && history.channels) || [];
    return rows.filter((row) => row.channel_id === groupId || row.channel_id.startsWith(groupId + ':') || (groupId === 'magpie' && row.channel_id.startsWith('magpie')));
  }

  /* 使用情况（照 Magpie 用量页信息组织）：KPI 瓦片 → 时间轴堆叠柱 →
     按通道 / 按模型占比列表。数据全是本机 usage_events 真实聚合，
     缓存/推理来自 usage_detail 明细；没有的维度如实标暂无数据。 */
  function shareRow(name, sub, tokens, total, iconKey) {
    const pct = total > 0 ? Math.max(1.5, 100 * tokens / total) : 0;
    return '<div class="usage-share-row">' +
      '<span class="usage-card-ico" style="width:24px;height:24px;flex-basis:24px">' + icon(iconKey) + '</span>' +
      '<div class="usage-share-who"><strong>' + esc(name) + '</strong><span>' + esc(sub) + '</span></div>' +
      '<div class="usage-share-bar" title="' + (total > 0 ? Math.round(100 * tokens / total) + '% 的 token' : '') + '"><i style="width:' + pct.toFixed(1) + '%"></i></div>' +
      '<div class="usage-share-num"><b>' + fmt(tokens) + '</b></div></div>';
  }
  function channelIcon(channelId) {
    const id = String(channelId || '');
    if (id.startsWith('magpie:')) return id.slice(7) || 'magpie';
    return groupIcon(id);
  }
  function historyCard() {
    if (!history) {
      return '<section class="usage-card"><div class="usage-q-meta">正在读取本机 usage_events…</div></section>';
    }
    const rangeLabel = history.range_label || (RANGES.find((item) => item[0] === range) || ['', range])[1];
    if (!history.has_data) {
      return '<section class="usage-card"><div class="usage-q-meta">该时间范围（' + esc(rangeLabel) + '）内没有真实模型调用记录。经研伴发起的调用会记在这里。</div>' +
        '<div class="usage-q-meta">' + esc(history.source) + '</div></section>';
    }
    const total = Math.max(1, history.total_tokens);
    const cacheRead = detail && detail.cache_read_tokens != null ? detail.cache_read_tokens : null;
    const reasoning = detail ? detail.reasoning_tokens : null;
    // cacheRead===0 是来源明确报告的零命中，不是未报告；只有 null/缺失才标未报告
    const hitRate = cacheRead !== null && (history.input_tokens + cacheRead) > 0
      ? Math.round(1000 * cacheRead / (history.input_tokens + cacheRead)) / 10 : null;
    const cacheSub = cacheRead === null ? '来源未报告缓存'
      : cacheRead === 0 ? '零命中'
      : hitRate === null ? '命中率暂无数据' : '命中率 ' + hitRate + '%';
    const tile = (value, label, sub) =>
      '<div class="usage-kpi"><b>' + value + '</b><span>' + label + '</span>' + (sub ? '<small>' + sub + '</small>' : '') + '</div>';
    let html = '<section class="usage-card usage-overview">' +
      '<div class="usage-kpis">' +
      tile(history.reported_requests ? fmt(history.total_tokens) : '暂无数据', 'Token',
        '输入 ' + fmt(history.input_tokens) + ' · 输出 ' + fmt(history.output_tokens) +
        (history.reported_requests < history.requests ? ' · ' + fmt(history.reported_requests) + '/' + fmt(history.requests) + ' 次报告' : '')) +
      tile(cacheRead === null ? '暂无数据' : fmt(cacheRead), '缓存读', cacheSub) +
      tile(reasoning === null ? '暂无数据' : fmt(reasoning), '推理', '含在输出内') +
      tile(fmt(history.requests), '调用', history.failed ? fmt(history.failed) + ' 次失败' : '全部成功') +
      '</div>';
    // 时间轴：输入（下）+ 输出（上）堆叠柱，今天/24h 按小时、其余按天
    const series = history.series || [];
    if (series.length) {
      const peak = Math.max(1, ...series.map((pt) => pt.total_tokens));
      const every = series.length <= 8 ? 1 : Math.ceil(series.length / 6);
      html += '<div class="usage-chart"><div class="usage-chart-peak">' + fmt(peak) + '</div><div class="usage-bars">' +
        series.map((pt) => {
          const inH = 100 * Math.max(0, pt.total_tokens - pt.output_tokens) / peak;
          const outH = 100 * pt.output_tokens / peak;
          const title = pt.label + ' · ' + fmt(pt.total_tokens) + ' tokens · ' + fmt(pt.requests) + ' 次调用';
          return '<div class="usage-col" title="' + esc(title) + '"><i class="out" style="height:' + outH.toFixed(1) + '%"></i><i class="in" style="height:' + inH.toFixed(1) + '%"></i></div>';
        }).join('') + '</div><div class="usage-chart-labels">' +
        series.map((pt, i) => '<span>' + (i % every === 0 ? esc(pt.label) : '') + '</span>').join('') +
        '</div><div class="usage-chart-legend"><span class="usage-dot" style="background:#2F6BFF"></span>输入<span class="usage-dot" style="background:#9DB9F2;margin-left:10px"></span>输出</div></div>';
    }
    const sortRows = (rows) => rows.slice().sort((a, b) =>
      sortBy === 'requests' ? b.requests - a.requests : b.total_tokens - a.total_tokens);
    html += '<div class="usage-list-head"><span>按智能体 / 通道</span>' +
      '<span class="usage-seg usage-sort" role="group" aria-label="排序">' +
      '<button type="button" data-usage-sort="tokens" class="' + (sortBy === 'tokens' ? 'on' : '') + '">按 Token</button>' +
      '<button type="button" data-usage-sort="requests" class="' + (sortBy === 'requests' ? 'on' : '') + '">按调用</button></span></div>' +
      sortRows(history.channels || []).map((row) => shareRow(
        row.channel_id,
        fmt(row.requests) + ' 次调用' + (row.failed ? ' · ' + fmt(row.failed) + ' 次失败' : '') +
          ' · 输入 ' + fmt(row.input_tokens) + ' · 输出 ' + fmt(row.output_tokens),
        row.total_tokens, total, channelIcon(row.channel_id))).join('');
    // Magpie 用量页下方四个窗口：智能体 / 模型 / 账号 / 网关密钥。
    // 研伴 usage_events 只记录通道与模型，没有账号、密钥维度：
    // 这两个窗口如实显示暂无数据，不造假（见报告）。
    html += '<div class="usage-list-head"><span>按模型</span></div>' +
      ((history.models || []).length
        ? sortRows(history.models).map((row) => shareRow(
            row.model || row.channel_id,
            row.channel_id + ' · ' + fmt(row.requests) + ' 次调用' + (row.failed ? ' · ' + fmt(row.failed) + ' 次失败' : '') +
              ' · 输入 ' + fmt(row.input_tokens) + ' · 输出 ' + fmt(row.output_tokens),
            row.total_tokens, total, channelIcon(row.channel_id))).join('')
        : '<div class="usage-empty">暂无数据</div>');
    html += '<div class="usage-list-head"><span>按账号</span></div>' +
      '<div class="usage-empty">暂无数据 · 本机用量记录不区分账号</div>';
    html += '<div class="usage-list-head"><span>按密钥</span></div>' +
      '<div class="usage-empty">暂无数据 · 本机用量记录不区分密钥</div>';
    if (detail && (detail.by_task || []).length) {
      html += '<div class="usage-list-head"><span>按任务</span></div>' +
        detail.by_task.slice(0, 8).map((row) => shareRow(
          row.task_key, fmt(row.requests) + ' 次调用 · 输入 ' + fmt(row.input_tokens) + ' · 输出 ' + fmt(row.output_tokens),
          row.total_tokens, total, 'magpie')).join('');
    }
    html += '<div class="usage-q-meta">' + esc(history.source) + ' · ' + esc(rangeLabel) + '</div></section>';
    return html;
  }

  function render() {
    if (!data) return;
    const groups = data.groups || [];
    let html = '<div class="usage-head"><div><div class="usage-title">模型用量</div>' +
      '<div class="usage-updated" id="usageUpdated">' + (data.checked_at_ms ? '最近读取 ' + stamp(data.checked_at_ms) + ' · ' + data.elapsed_ms + ' ms' : '尚未读取') + '</div></div>' +
      '<button class="usage-refresh" id="usageRefresh" aria-label="刷新用量" title="刷新"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg></button></div>' +
      '<div class="usage-controls"><div class="usage-seg" role="group" aria-label="时间范围">' +
      RANGES.map(([key, label]) => '<button type="button" data-usage-range="' + key + '" class="' + (range === key ? 'on' : '') + '" aria-pressed="' + (range === key) + '">' + label + '</button>').join('') +
      '</div><div class="usage-seg usage-mode" role="group" aria-label="显示已用或剩余">' +
      '<button type="button" data-usage-mode="used" class="' + (mode === 'used' ? 'on' : '') + '" aria-pressed="' + (mode === 'used') + '">已用</button>' +
      '<button type="button" data-usage-mode="remain" class="' + (mode === 'remain' ? 'on' : '') + '" aria-pressed="' + (mode === 'remain') + '">剩余</button></div></div>';
    html += historyCard();
    if (groups.length) html += '<div class="usage-list-head" style="padding:14px 2px 0"><span>额度与余额</span></div>';
    groups.forEach((group) => {
      const hasData = (group.buckets || []).some((bucket) => known(bucket));
      const measured = historyForGroup(group.id);
      html += '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-ico">' + icon(groupIcon(group.id)) + '</span><span class="usage-card-name">' + esc(group.name) + '</span>' +
        '<span class="usage-card-side"><span class="usage-dot ' + (hasData ? '' : 'gray') + '"></span>' + (hasData ? '来源已读取' : '暂无数据') + '</span></div>' +
        '<div class="usage-acct"><span>' + esc(group.note) + '</span><span>' + group.buckets.length + ' 个窗口</span></div>' +
        '<div class="usage-grid">' + (group.buckets || []).map(quota).join('') + '</div>' +
        (measured.length ? '<div class="usage-q-meta">本期真实调用：' + measured.map((row) => esc(row.channel_id) + ' ' + fmt(row.requests) + ' 次/' + (row.reported_requests ? fmt(row.total_tokens) + ' tokens' : 'token 暂无数据')).join('；') + '</div>' : '') +
        ((group.models || []).length ? '<details class="usage-models" open><summary>模型清单 · ' + group.models.length + ' 个</summary>' + group.models.map(modelRow).join('') + '</details>' : '') +
        '</section>';
    });
    html += '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-name">云端用量上行</span></div>' +
      '<div class="usage-q-meta" id="usage-upload-status" role="status">读取中…</div>' +
      '<button type="button" class="usage-refresh" id="usage-upload-now" style="width:auto;padding:0 10px;margin-top:8px">立即上行</button></section>';
    html += '<div class="usage-foot">Magpie 卡读取 Magpie /v1/magpie/quotas 与 /v1/magpie/usage；CLI 卡读取 CLI 自身会话记录；自定义供应商读取各自余额接口。接口未报告的数字显示「暂无数据」。</div>';
    panel.innerHTML = html;
    panel.removeAttribute('aria-busy');
    fillUploadStatus();
    const refresh = panel.querySelector('#usageRefresh');
    if (refresh) refresh.onclick = (event) => { event.stopPropagation(); refreshData(); };
    panel.querySelectorAll('[data-usage-range]').forEach((item) => {
      item.onclick = async (event) => {
        event.stopPropagation();
        if (range === item.dataset.usageRange) return;
        range = item.dataset.usageRange;
        await loadHistory();
        render();
      };
    });
    panel.querySelectorAll('[data-usage-mode]').forEach((item) => {
      item.onclick = (event) => { event.stopPropagation(); mode = item.dataset.usageMode; render(); };
    });
    panel.querySelectorAll('[data-usage-sort]').forEach((item) => {
      item.onclick = (event) => { event.stopPropagation(); sortBy = item.dataset.usageSort; render(); };
    });
  }

  async function fillUploadStatus() {
    const node = panel.querySelector('#usage-upload-status');
    const button = panel.querySelector('#usage-upload-now');
    if (!node) return;
    try {
      const st = await invoke('usage_upload_status');
      node.textContent = st.last_error
        ? '离线队列 ' + st.pending_events + ' 条 · ' + st.last_error
        : (st.pending_events > 0
          ? '离线队列 ' + st.pending_events + ' 条待上行（云端接口未就绪或未登录时保留本地，不假装成功）'
          : '无待上行记录 · 已上行 ' + st.uploaded_events + ' 条');
    } catch (error) {
      node.textContent = '上行状态读取失败：' + String(error);
    }
    if (button) button.onclick = async (event) => {
      event.stopPropagation(); button.disabled = true;
      try { const r = await invoke('usage_upload_now'); node.textContent = '上行成功：' + r.accepted + ' 条，剩余 ' + r.pending_events + ' 条'; }
      catch (error) { node.textContent = '上行未成功（记录保留离线队列）：' + String(error); }
      finally { button.disabled = false; }
    };
  }

  async function loadHistory() {
    try {
      history = await invoke('usage_history', { range });
    } catch (error) {
      history = null;
    }
    try {
      detail = await invoke('usage_detail', { range });
    } catch (error) {
      detail = null;
    }
  }

  async function refreshData() {
    if (busy) return;
    busy = true;
    fillUploadStatus();
    const refresh = panel.querySelector('#usageRefresh');
    if (refresh) { refresh.classList.add('spinning'); refresh.disabled = true; }
    try {
      data = await invoke('refresh_usage');
      await loadHistory();
      render();
    } catch (error) {
      panel.insertAdjacentHTML('afterbegin', '<div class="usage-note warn-note">用量刷新失败：' + esc(String(error)) + '</div>');
    } finally {
      busy = false;
      const next = panel.querySelector('#usageRefresh');
      if (next) { next.classList.remove('spinning'); next.disabled = false; }
    }
  }


  const WAILS_RANGES = [['today', '今天', 'day'], ['7d', '本周', 'week'], ['30d', '本月', 'month'], ['all', '全部', 'all']];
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
      by_day: Array.isArray(src.by_day) ? src.by_day : [],
    };
  }
  let wailsState = null;
  const fmtPct = (n) => (Math.round(n * 10) / 10).toLocaleString('zh-CN', { maximumFractionDigits: 1 });
  const stampOrRaw = (v) => {
    if (!v) return '';
    const d = new Date(v);
    if (Number.isNaN(d.getTime())) return String(v);
    return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
  };
  async function fetchWailsJson(path, body) {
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
  async function fetchWailsGet(path) {
    const r = await fetch(path, { method: 'GET', cache: 'no-store' });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* text */ }
    if (!r.ok) throw new Error((data && (data.error || data.message)) || String(text || '').trim().slice(0, 120) || ('HTTP ' + r.status));
    if (!data || typeof data !== 'object' || Array.isArray(data)) throw new Error('账本返回格式异常');
    return data;
  }
  function renderWailsQuotaCard(card) {
    const wins = Array.isArray(card.windows) ? card.windows : [];
    return '<div class="wq-card">' +
      '<div class="wq-head"><b>' + esc(card.name || card.provider || '额度账户') + '</b>' +
      (card.plan ? '<span class="wq-plan">' + esc(card.plan) + '</span>' : '') + '</div>' +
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
  function renderWailsPanel() {
    const st = wailsState || { summary: null, sumErr: '', quota: null, quotaErr: '', loading: false };
    const item = WAILS_RANGES.find((x) => x[0] === range) || WAILS_RANGES[0];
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
      WAILS_RANGES.map(([key, label]) => '<button type="button" data-usage-range="' + key + '" class="' + (range === key ? 'on' : '') + '" aria-pressed="' + (range === key) + '">' + label + '</button>').join('') +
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
    }
    html += '<section class="usage-card wu-card"><div class="wu-sec-title">额度与余量<span>Magpie 本地网关 · 单位 %</span></div>';
    if (st.quotaErr) {
      html += '<div class="wu-err">额度余量读取失败：' + esc(st.quotaErr) +
        '<br><button type="button" class="wq-retry" id="wqRetry">重试额度查询</button></div>';
    } else if (st.quota) {
      const cards = Array.isArray(st.quota.cards) ? st.quota.cards : [];
      html += cards.length
        ? '<div class="wq-grid">' + cards.map(renderWailsQuotaCard).join('') + '</div>'
        : '<div class="wq-sub" style="padding:6px 0">Magpie 已响应，但当前没有配置可用额度账户（非 0 余量，是未返回账户卡）。</div>';
    } else {
      html += '<div class="wq-sub" style="padding:6px 0">正在查询 Magpie 额度…</div>';
    }
    html += '</section><div class="usage-foot">Token 与调用次数来自本机 usage 账本；余量来自 Magpie 额度窗口（已用 % 换算为剩余 %）。来源未报告时显示「未提供 / 未返回」，不编造 0。</div>';
    panel.innerHTML = html;
    panel.classList.add('wails-usage');
    panel.removeAttribute('aria-busy');
    const refresh = panel.querySelector('#usageRefresh');
    if (refresh) refresh.onclick = (event) => { event.stopPropagation(); refreshWails(true); };
    const retry = panel.querySelector('#wqRetry');
    if (retry) retry.onclick = (event) => { event.stopPropagation(); refreshWailsQuota(true); };
    panel.querySelectorAll('[data-usage-range]').forEach((btn) => {
      btn.onclick = (event) => { event.stopPropagation(); range = btn.dataset.usageRange; refreshWailsSummary(); };
    });
  }
  async function refreshWailsSummary() {
    const period = (WAILS_RANGES.find((item) => item[0] === range) || WAILS_RANGES[0])[2];
    try {
      const raw = await fetchWailsGet('/migration/usage?period=' + encodeURIComponent(period));
      const sum = normalizeUsageSummary(raw);
      sum.unknown_requests = Number(raw && raw.unknown_requests) || 0;
      if (raw && raw.usage_available === false) sum.usage_available = false;
      sum.usage_complete = raw && raw.usage_complete;
      if (raw && raw.provider_tokens != null) sum.provider_tokens = raw.provider_tokens;
      if (raw && raw.provider_input_tokens != null) sum.provider_input_tokens = raw.provider_input_tokens;
      if (raw && raw.provider_output_tokens != null) sum.provider_output_tokens = raw.provider_output_tokens;
      if (raw && raw.from_ms) sum.from_ms = raw.from_ms;
      wailsState = Object.assign(wailsState || {}, { summary: sum, sumErr: '' });
    } catch (e) {
      // 兼容尚未更新到 stage2 的后端（无 GET /migration/usage 时回落旧 POST summary）
      try {
        const daysMap = { day: 1, week: 7, month: 30, all: 0 };
        const raw = await fetchWailsJson('/migration/usage', { action: 'summary', days: daysMap[period] });
        const sum = normalizeUsageSummary(raw);
        sum.unknown_requests = Number(raw && raw.unknown_requests) || 0;
        if (raw && raw.usage_available === false) sum.usage_available = false;
        if (raw && raw.from_ms) sum.from_ms = raw.from_ms;
        wailsState = Object.assign(wailsState || {}, { summary: sum, sumErr: '' });
      } catch (e2) {
        wailsState = Object.assign(wailsState || {}, { summary: null, sumErr: String(e && e.message || e) });
      }
    }
    renderWailsPanel();
  }
  async function refreshWailsQuota(force) {
    wailsState = Object.assign(wailsState || {}, { quotaErr: '' });
    try {
      const raw = await fetchWailsJson('/migration/magpie-quota', { mode: 'local', refresh: Boolean(force) });
      wailsState.quota = raw || { cards: [] }; wailsState.quotaErr = '';
    } catch (e) {
      wailsState.quota = null;
      wailsState.quotaErr = String(e && e.message || e);
    }
    renderWailsPanel();
  }
  async function refreshWails(force) {
    wailsState = Object.assign(wailsState || {}, { loading: true });
    renderWailsPanel();
    await Promise.all([refreshWailsSummary(), refreshWailsQuota(force)]);
    if (wailsState) wailsState.loading = false;
    renderWailsPanel();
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
    if (wails) { await refreshWails(false); timer = setInterval(() => { if (open) refreshWails(false); }, 60_000); return; }
    try {
      data = await invoke('usage_snapshot');
      await loadHistory();
      render();
    } catch (error) {
      panel.innerHTML = '<div class="usage-head"><div class="usage-title">模型用量</div></div><div class="usage-note warn-note">读取失败：' + esc(String(error)) + '</div>';
    }
    await refreshData();
    timer = setInterval(() => { if (open) refreshData(); }, 60_000);
  }
  window.closeUsagePanel = closePanel;
  button.addEventListener('click', toggle);
  button.addEventListener('keydown', (event) => { if (event.key === 'Enter' || event.key === ' ') toggle(event); });
  document.addEventListener('click', (event) => {
    if (open && !panel.contains(event.target) && !button.contains(event.target)) closePanel();
  });
  document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && open) closePanel(); });
})();
