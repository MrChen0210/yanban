// 真实用量面板：Magpie 读 Magpie 端口，CLI 读自身会话记录，自定义供应商读余额接口；
// 拿不到数据的来源一律显示「暂无数据」，不编造进度条、百分比或重置时间。
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core || !tauri.core.invoke) return;
  const invoke = tauri.core.invoke;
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

  function historyCard() {
    if (!history) {
      return '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-ico">' + icon('magpie') + '</span><span class="usage-card-name">本期用量</span>' +
        '<span class="usage-card-side"><span class="usage-dot gray"></span>暂无数据</span></div><div class="usage-q-meta">正在读取本机 usage_events…</div></section>';
    }
    const rangeLabel = history.range_label || (RANGES.find((item) => item[0] === range) || ['', range])[1];
    const historyTitle = range === 'today' ? '今日汇总' : '本期用量';
    if (!history.has_data) {
      return '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-ico">' + icon('magpie') + '</span><span class="usage-card-name">' + historyTitle + ' · ' + esc(rangeLabel) + '</span>' +
        '<span class="usage-card-side"><span class="usage-dot gray"></span>暂无数据</span></div>' +
        '<div class="usage-q-meta">本机 usage_events 在该时间范围内没有真实模型调用记录。' + esc(history.source) + '</div></section>';
    }
    const rows = (history.channels || []).map((row) =>
      '<div class="usage-model" style="display:flex;align-items:center;gap:10px"><div style="flex:1;min-width:0"><strong style="display:block;font-size:12.5px;color:var(--ink)">' + esc(row.channel_id) + '</strong>' +
      '<span style="font-size:11.5px;color:var(--sub)">' + fmt(row.requests) + ' 请求 · ' + (row.reported_requests ? fmt(row.total_tokens) + ' tokens' : 'token 暂无数据') + ' · 失败 ' + fmt(row.failed) + '</span></div></div>').join('');
    return '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-ico">' + icon('magpie') + '</span><span class="usage-card-name">' + historyTitle + ' · ' + esc(rangeLabel) + '</span>' +
      '<span class="usage-card-side"><span class="usage-dot"></span>真实记录</span></div>' +
      '<div class="usage-grid" style="margin-top:10px"><div class="usage-q"><div class="usage-q-label">请求</div><div class="usage-q-value">' + fmt(history.requests) + ' 次 · 失败 ' + fmt(history.failed) + '</div></div>' +
      '<div class="usage-q"><div class="usage-q-label">Token</div><div class="usage-q-value">' + (history.reported_requests ? fmt(history.total_tokens) : '暂无数据') + '（' + fmt(history.reported_requests) + '/' + fmt(history.requests) + ' 次报告）</div></div></div>' +
      (rows ? '<details class="usage-models" open><summary>各通道 · ' + history.channels.length + ' 个</summary>' + rows + '</details>' : '<div class="usage-q-meta">没有按通道记录的调用</div>') +
      '<div class="usage-q-meta">' + esc(history.source) + '</div></section>';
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
    if (window.__t21 && window.__t21.renderUsageDetail) { window.__t21.renderUsageDetail(range).then((detailHtml) => { if (open) panel.insertAdjacentHTML('beforeend', detailHtml); }).catch(() => {}); }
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
    panel.classList.add('open');
    panel.removeAttribute('aria-hidden');
    button.classList.add('open');
    button.setAttribute('aria-expanded', 'true');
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
  button.addEventListener('click', toggle);
  button.addEventListener('keydown', (event) => { if (event.key === 'Enter' || event.key === ' ') toggle(event); });
  document.addEventListener('click', (event) => {
    if (open && !panel.contains(event.target) && !button.contains(event.target)) closePanel();
  });
  document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && open) closePanel(); });
})();
