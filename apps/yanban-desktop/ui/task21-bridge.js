// 任务21：可靠性状态、记忆三层召回可见、token 明细、列表缓存预热。
// 样式沿研伴用量面板（纯白卡 + 淡蓝侧栏体系），不另起视觉语言。
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core || !tauri.core.invoke) return;
  const invoke = tauri.core.invoke;
  const esc = window.escHtml || ((t) => String(t).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])));
  const fmt = (n) => new Intl.NumberFormat('zh-CN').format(n || 0);
  window.__t21 = { invoke };

  // 列表本地缓存：启动先预热专家/技能/连接器列表，下次秒开
  invoke('list_cache_warm').then((meta) => { window.__t21.listCache = meta; }).catch(() => {});

  // 启动查断点：有中断任务在对话区上方给出续跑入口（真按钮，真续跑）
  async function showInterrupted() {
    try {
      const status = await invoke('reliability_status');
      window.__t21.reliability = status;
      const list = status.interrupted || [];
      if (!list.length || document.getElementById('t21ResumeBar')) return;
      const bar = document.createElement('div');
      bar.id = 't21ResumeBar';
      bar.style.cssText = 'position:fixed;left:50%;transform:translateX(-50%);top:14px;z-index:90;background:#fff;border:1px solid var(--border,#e5e7eb);border-radius:12px;box-shadow:0 10px 30px rgba(15,35,70,.14);padding:10px 14px;display:flex;gap:10px;align-items:center;font-size:13px;color:var(--ink,#111)';
      bar.innerHTML = '<span>上次有 ' + list.length + ' 个任务中断（' + esc(list[0].title || list[0].task_key) +
        ' · 第 ' + fmt(list[0].step_index) + ' 步 ' + esc(list[0].step_name) + '）</span>' +
        '<button id="t21ResumeBtn" style="background:#111;color:#fff;border:0;border-radius:8px;padding:6px 12px;cursor:pointer">断点续跑</button>' +
        '<button id="t21ResumeDismiss" style="background:transparent;border:0;color:var(--sub,#666);cursor:pointer">稍后</button>';
      document.body.appendChild(bar);
      bar.querySelector('#t21ResumeBtn').onclick = async () => {
        for (const cp of list) await invoke('checkpoint_resume', { taskKey: cp.task_key });
        bar.remove();
      };
      bar.querySelector('#t21ResumeDismiss').onclick = () => bar.remove();
    } catch (e) { /* 后端未就绪时静默，下轮巡检再报 */ }
  }
  setTimeout(showInterrupted, 1200);

  // 看门狗巡检：卡死自动提示卡点
  async function watchdog() {
    try {
      const r = await invoke('watchdog_check');
      (r.triggered || []).forEach((hb) => {
        const note = document.createElement('div');
        note.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:90;background:#fff;border:1px solid #f0c36d;border-radius:12px;padding:10px 14px;font-size:13px;box-shadow:0 10px 30px rgba(15,35,70,.14);max-width:360px';
        note.textContent = hb.note;
        document.body.appendChild(note);
        setTimeout(() => note.remove(), 12000);
      });
    } catch (e) {}
  }
  setInterval(watchdog, 30000);

  // 通道自动切换提示
  if (tauri.event && tauri.event.listen) {
    tauri.event.listen('yanban://channel-switched', (e) => {
      const note = document.createElement('div');
      note.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:90;background:#fff;border:1px solid var(--border,#e5e7eb);border-radius:12px;padding:10px 14px;font-size:13px;box-shadow:0 10px 30px rgba(15,35,70,.14)';
      note.textContent = (e.payload && e.payload.notice) || '已自动切换备用通道';
      document.body.appendChild(note);
      setTimeout(() => note.remove(), 8000);
    }).catch(() => {});
  }

  // 记忆召回可见：对话展开查看用了哪几条，可删改立即生效
  window.__t21.showRecall = async (conversationKey, query) => {
    const hits = await invoke('memory_recall', { conversationKey, query, limit: 8 });
    const box = document.createElement('div');
    box.style.cssText = 'position:fixed;right:16px;top:64px;z-index:91;width:340px;background:#fff;border:1px solid var(--border,#e5e7eb);border-radius:14px;box-shadow:0 16px 44px rgba(15,35,70,.16);padding:14px;font-size:13px;color:var(--ink,#111)';
    box.innerHTML = '<div style="font-weight:600;margin-bottom:8px">本次召回的记忆 · ' + hits.length + ' 条</div>' +
      (hits.length ? hits.map((h) =>
        '<div style="padding:8px 0;border-top:1px solid var(--border,#eee)">' +
        '<div>' + esc(h.memory.content) + '</div>' +
        '<div style="color:var(--sub,#666);font-size:12px;margin-top:2px">' + esc(h.memory.layer_label) +
        ' · 来源 ' + esc(h.memory.source) + ' · ' + new Date(h.memory.updated_at_ms).toLocaleString('zh-CN', { hour12: false }) +
        ' · ' + esc(h.reason) + '</div>' +
        '<button data-del="' + h.memory.id + '" style="margin-top:4px;background:transparent;border:1px solid var(--border,#ddd);border-radius:7px;padding:2px 10px;cursor:pointer">删除这条</button></div>').join('')
        : '<div style="color:var(--sub,#666)">没有召回记忆</div>') +
      '<button id="t21RecallClose" style="margin-top:10px;background:#111;color:#fff;border:0;border-radius:8px;padding:6px 14px;cursor:pointer">关闭</button>';
    document.body.appendChild(box);
    box.querySelector('#t21RecallClose').onclick = () => box.remove();
    box.querySelectorAll('[data-del]').forEach((btn) => {
      btn.onclick = async () => { await invoke('memory_layered_delete', { id: Number(btn.dataset.del) }); btn.closest('div').remove(); };
    });
    return hits;
  };

  // token 明细渲染（供用量面板调用）：每模型 / 每任务 / 每子模型
  window.__t21.renderUsageDetail = async (range) => {
    const d = await invoke('usage_detail', { range: range || 'today' });
    const row = (r, label) => '<div class="usage-model" style="display:flex;align-items:center;gap:10px">' +
      '<div style="flex:1;min-width:0"><strong style="display:block;font-size:12.5px;color:var(--ink);white-space:nowrap;overflow:hidden;text-overflow:ellipsis">' + esc(label) + '</strong>' +
      '<span style="font-size:11.5px;color:var(--sub)">' + fmt(r.requests) + ' 请求 · 输入 ' + fmt(r.input_tokens) +
      ' · 输出 ' + fmt(r.output_tokens) + ' · 缓存读 ' + fmt(r.cache_read_tokens) + ' · 缓存写 ' + fmt(r.cache_write_tokens) +
      ' · 推理 ' + fmt(r.reasoning_tokens) + (r.avg_first_token_ms ? ' · 首字 ' + fmt(r.avg_first_token_ms) + 'ms' : '') + '</span></div>' +
      '<small style="font-size:11px;color:var(--sub)">' + fmt(r.total_tokens) + ' tokens</small></div>';
    return '<section class="usage-card"><div class="usage-card-head"><span class="usage-card-name">Token 明细</span>' +
      '<span class="usage-card-side">' + fmt(d.requests) + ' 请求 · ' + fmt(d.total_tokens) + ' tokens</span></div>' +
      ((d.by_model || []).length ? '<details class="usage-models" open><summary>每模型 · ' + d.by_model.length + '</summary>' +
        d.by_model.map((r) => row(r, r.channel_id + ' / ' + r.model)).join('') + '</details>' : '') +
      ((d.by_task || []).length ? '<details class="usage-models" open><summary>每任务 · ' + d.by_task.length + '</summary>' +
        d.by_task.map((r) => row(r, r.task_key)).join('') + '</details>' : '') +
      ((d.by_subtask || []).length ? '<details class="usage-models" open><summary>每子模型 · ' + d.by_subtask.length + '</summary>' +
        d.by_subtask.map((r) => row(r, r.key + '（' + r.model + '）')).join('') + '</details>' : '') +
      '<div class="usage-q-meta">' + esc(d.source) + '</div></section>';
  };
})();
