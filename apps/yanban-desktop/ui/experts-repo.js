/* 专家与专家团（Go/Wails）：读 /migration/experts 真目录，删假「186 万次使用」与假分类。
 * 「填入对话」持久化选择（summon_expert）并把 persona 放入本次消息上下文；
 * 「立即派发模型」走真后端（专家团 start_expert_team，单专家 delegate_task），
 * 展示真实 run_id、成员 task_id、模型输出与错误，不把「已选专家/已组装」冒充执行成功。 */
(() => {
  'use strict';
  const isWails = new URLSearchParams(location.search).get('runtime') === 'wails' || !!window.__YANBAN_WAILS__;
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  let data = null; // {experts, teams}
  let loadError = '';
  let loading = null;
  const expertMap = () => {
    const m = {};
    (data && data.experts || []).forEach((e) => { m[e.id] = e; });
    return m;
  };

  async function post(path, body) {
    const r = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}), cache: 'no-store',
    });
    const text = await r.text();
    let j = null; try { j = JSON.parse(text); } catch (e) { /* text */ }
    if (!r.ok) throw new Error((j && (j.error || j.message || j.reason)) || text.trim().slice(0, 200) || ('请求失败 ' + r.status));
    if (j && j.error && !j.ok && j.status !== 'ready_for_task') throw new Error(String(j.error));
    return j;
  }
  const eco = (action, args) => post('/migration/ecosystem', Object.assign({ action }, args || {}));

  async function load(force) {
    if (loading && !force) return loading;
    if (loading) await loading.catch(() => {});
    loading = (async () => {
      try {
        const r = await post('/migration/experts', { action: 'list' });
        data = { experts: Array.isArray(r.experts) ? r.experts : [], teams: Array.isArray(r.teams) ? r.teams : [] };
        loadError = '';
        window.__YANBAN_EXPERTS__ = data.experts;
      } catch (e) { loadError = String(e && e.message || e); }
      finally { loading = null; rerender(); if (window.__refreshPlusMenus) window.__refreshPlusMenus(); }
    })();
    return loading;
  }
  function rerender() {
    if (window.state && state.view === 'plugins' && typeof plugState !== 'undefined' &&
        plugState.tab === 'expert' && typeof renderPlugins === 'function') renderPlugins();
  }
  window.__reloadExperts = () => load(true);

  function avatar(text, color, extra) {
    return '<span class="expert-avatar" style="background:' + esc(color || '#33465e') + '" aria-hidden="true">' +
      esc(text || '?') + '</span>';
  }
  function cardExpert(e) {
    const meta = [e.department || '通用', e.custom ? '自定义' : (e.remote ? '远程已缓存' : '内置')];
    if (e.use_count > 0) meta.push('本机已用 ' + e.use_count + ' 次');
    return '<article class="plug-item xr-card" data-xr-expert="' + esc(e.id) + '" tabindex="0" role="button" aria-label="查看专家「' + esc(e.name) + '」">' +
      avatar(e.avatar_text || e.name.charAt(0), e.avatar_color) +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(e.name) + '</span>' +
      (e.pinned ? '<span class="xr-pin-tag">置顶</span>' : '') + '</div>' +
      '<div class="plug-desc">' + esc(e.description || '') + '</div>' +
      '<div class="plug-meta">' + esc(meta.join(' · ')) + '</div></div>' +
      '<div class="plug-side"><button type="button" class="xr-pin-btn xr-pin-icon-btn' + (e.pinned ? ' on' : '') + '" data-xr-pin="' + esc(e.id) + '" data-pin-on="' + (!e.pinned) + '" title="' + (e.pinned ? '取消置顶' : '置顶') + '" aria-label="' + (e.pinned ? '取消置顶' : '置顶') + '「' + esc(e.name) + '」"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 16.5V21M9 9.5a2 2 0 0 1-.8 1.6l-2 1.5c-.7.5-1.2 1.2-1.2 2V15h14v-.4c0-.8-.5-1.5-1.2-2l-2-1.5a2 2 0 0 1-.8-1.6V5h1a1.5 1.5 0 0 0 0-3H8a1.5 1.5 0 0 0 0 3h1z"/></svg></button></div></article>';
  }
  function cardTeam(t) {
    const names = (t.members || []).slice(0, 4).map((m) => {
      const ex = expertMap()[m.expert_id];
      return (ex && ex.name) || m.expert_id;
    });
    return '<article class="plug-item xr-card" data-xr-team="' + esc(t.id) + '" tabindex="0" role="button" aria-label="查看专家团「' + esc(t.name) + '」">' +
      avatar(t.avatar_text || t.name.charAt(0), t.avatar_color || '#0e7c6b') +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(t.name) + '</span>' + (t.custom ? '<span class="xr-pin-tag">自定义</span>' : '') + '</div>' +
      '<div class="plug-desc">' + esc(t.description || '') + '</div>' +
      '<div class="plug-meta">' + (t.members || []).length + ' 位成员' + (names.length ? '：' + esc(names.join('、')) + ((t.members || []).length > 4 ? ' 等' : '') : '') + '</div></div>' +
      '<div class="plug-side"><button type="button" class="cn-config-btn xr-arrow-btn" title="查看详情" aria-label="查看专家团详情"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 5 7 7-7 7"/></svg></button></div></article>';
  }

  window.renderExperts = function (q) {
    if (!data) {
      load();
      return '<section><div class="cn-empty">' + (loadError ? '专家目录读取失败：' + esc(loadError) + '（未连接桌面核心时无法读取真实专家）' : '正在读取真实专家目录…') + '</div></section>';
    }
    if (!data.experts.length && !data.teams.length && loadError) {
      return '<section><div class="cn-empty">专家目录读取失败：' + esc(loadError) + '</div></section>';
    }
    const view = (typeof plugState !== 'undefined' && plugState.expertView) || '专家';
    const viewSeg = '<div class="plug-subseg" role="tablist" aria-label="专家视图">' +
      ['专家', '专家团'].map((v) => '<button type="button" class="' + (view === v ? 'active' : '') + '" data-expert-view="' + v + '" role="tab" aria-selected="' + (view === v) + '">' + v + '</button>').join('') + '</div>';
    let items, cards;
    if (view === '专家团') {
      items = data.teams.filter((t) => !q || (t.name + ' ' + (t.description || '') + ' ' + (t.members || []).map((m) => (expertMap()[m.expert_id] || {}).name || m.expert_id).join(' ')).toLowerCase().includes(q));
      cards = items.map(cardTeam).join('');
    } else {
      items = data.experts.slice().sort((a, b) => Number(!!b.pinned) - Number(!!a.pinned) || ((b.pinned_at_ms || b.last_used_at_ms || 0) - (a.pinned_at_ms || a.last_used_at_ms || 0)));
      const dept = (typeof plugState !== 'undefined' && plugState.xrDept) || '全部';
      const depts = ['全部'].concat(Array.from(new Set(items.map((e) => e.department || '通用'))));
      items = items.filter((e) => (dept === '全部' || (e.department || '通用') === dept) &&
        (!q || (e.name + ' ' + (e.description || '') + ' ' + (e.department || '')).toLowerCase().includes(q)));
      cards = items.map(cardExpert).join('') || '<div class="plug-empty">没有找到匹配的专家</div>';
      return '<section>' + '<div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin-bottom:12px">' + viewSeg + '</div>' +
        '<div class="plug-cats-row" role="tablist" aria-label="专家部门">' + depts.map((d) =>
          '<button type="button" class="plug-pill btn btn-secondary' + (d === dept ? ' active' : '') + '" data-xr-dept="' + esc(d) + '">' + esc(d) + '</button>').join('') +
        '</div><div class="plug-grid" style="margin-top:14px">' + cards + '</div></section>';
    }
    return '<section><div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin-bottom:12px">' + viewSeg +
      (window.state && window.state.modelId ? '<button type="button" class="xr-inline-new" id="xrNewTeamBtn">＋ 新建专家团</button>' : '') +
      '</div><div class="plug-grid" style="margin-top:14px">' + (cards || '<div class="plug-empty">没有找到匹配的专家团</div>') + '</div></section>';
  };

  window.openPlugModal = window.openPlugModal;
  function showModal(html, label) {
    if (typeof openPlugModal === 'function') openPlugModal(html, label);
  }
  function modelOptionsHtml(selected) {
    const cur = selected || (typeof selectedChatModelId === 'function' ? selectedChatModelId() : '');
    const opts = [];
    if (typeof T3_PROVIDERS !== 'undefined') {
      T3_PROVIDERS.forEach((p) => {
        if (!p.enabled || p.status !== 'Available') return;
        (p.models || []).forEach((m) => {
          const id = (typeof chatModelIdFor === 'function') ? chatModelIdFor(p.key, m.name, m.id) : (m.chatId || m.id);
          if (id && !opts.some((o) => o.id === id)) opts.push({ id, label: m.name + '（' + p.name + '）' });
        });
      });
    }
    if (cur && !opts.some((o) => o.id === cur)) opts.unshift({ id: cur, label: cur });
    return opts.map((o) => '<option value="' + esc(o.id) + '"' + (o.id === cur ? ' selected' : '') + '>' + esc(o.label) + '</option>').join('');
  }

  function openExpertById(id) {
    const e = (data && data.experts || []).find((x) => x.id === id);
    if (!e) return;
    showModal(
      '<div class="plug-modal-head">' + avatar(e.avatar_text || e.name.charAt(0), e.avatar_color) +
      '<div><h2>' + esc(e.name) + '</h2><div class="plug-modal-meta">' + esc(e.department || '通用') + (e.use_count ? ' · 本机已用 ' + e.use_count + ' 次' : '') + '</div></div></div>' +
      '<p class="plug-modal-desc">' + esc(e.description || '') + '</p>' +
      ((e.deliverables || []).length ? '<div class="xr-dels"><b>期望交付物</b><ul>' + e.deliverables.map((d) => '<li>' + esc(d) + '</li>').join('') + '</ul></div>' : '') +
      (e.persona ? '<details class="xr-persona"><summary>查看角色设定（人设提示词）</summary><pre>' + esc(e.persona) + '</pre></details>' : '') +
      '<div class="xr-run-box"><label for="xrGoalInput">直接给这位专家派一个真实模型任务</label>' +
      '<textarea id="xrGoalInput" rows="3" placeholder="输入要这位专家完成的具体任务…"></textarea>' +
      '<div class="xr-model-row"><span>执行模型</span><select id="xrModelSel">' + modelOptionsHtml() + '</select></div>' +
      '<p class="cn-error" id="xrRunErr" role="alert"></p><div class="xr-run-out" id="xrRunOut"></div></div>' +
      '<div class="plug-modal-actions"><button type="button" class="plug-btn-ghost btn btn-secondary" id="xrFillChat">填入输入框继续对话</button>' +
      '<button type="button" class="plug-btn-primary btn btn-primary" data-plug-primary id="xrRunNow">立即派发执行</button></div>',
      '专家「' + e.name + '」');
    document.getElementById('xrFillChat').onclick = async () => {
      try {
        await eco('summon_expert', { expert_id: e.id });
      } catch (err) {
        if (typeof toast === 'function') toast('选择持久化失败：' + String(err && err.message || err));
        return;
      }
      window.__yanbanActiveExpert = { id: e.id, name: e.name, persona: e.persona || '', deliverables: e.deliverables || [] };
      window.__yanbanTeamChatId = '';
      closePlugModal();
      setActiveNav('new'); showView('home');
      if (typeof homeTa !== 'undefined' && homeTa._addChip) {
        homeTa._addChip(e.name, 'robot', 'expert', e.description || '', { expert_id: e.id, persona: e.persona || '' });
      }
      focusComposer();
      if (typeof toast === 'function') toast('已选用专家「' + e.name + '」，发送时将注入其完整角色设定');
    };
    document.getElementById('xrRunNow').onclick = () => runSingleExpert(e);
  }

  async function runSingleExpert(e) {
    const goalEl = document.getElementById('xrGoalInput'), outEl = document.getElementById('xrRunOut'), errEl = document.getElementById('xrRunErr');
    const model = (document.getElementById('xrModelSel') || {}).value || (typeof selectedChatModelId === 'function' ? selectedChatModelId() : '');
    const goal = goalEl.value.trim();
    errEl.textContent = '';
    if (!goal) { goalEl.focus(); return; }
    if (!isWails) { errEl.textContent = '静态预览未连接桌面核心，无法真实派发模型任务。'; return; }
    if (!model) { errEl.textContent = '未找到已接通的执行模型，请先接通模型。'; return; }
    const btn = document.getElementById('xrRunNow');
    btn.disabled = true; btn.textContent = '模型执行中（最长约 2 分钟）…';
    outEl.innerHTML = '<div class="wq-sub">正在调用模型 ' + esc(model) + '，真实模型返回后在此显示…</div>';
    try {
      const prompt = '你现在的角色是「' + e.name + '」。\n角色设定：' + (e.persona || e.description || '') +
        (e.deliverables && e.deliverables.length ? '\n期望交付物：' + e.deliverables.join('；') : '') +
        '\n\n用户的具体任务：\n' + goal + '\n\n请直接完成该任务并给出真实结果，不要只复述角色说明。';
      const r = await eco('delegate_task', { goal: prompt, main_model: model, max_depth: 0 });
      const run = r.run || {};
      const root = (run.nodes || []).find((n) => n.depth === 0) || {};
      outEl.innerHTML = '<div class="xr-result-meta">运行 ID ' + esc(run.run_id || r.run_id || '') + ' · 状态：' + esc(run.status || r.status || '') +
        ' · Token：' + (run.total_tokens != null ? run.total_tokens : '未返回') + (run.usage_source ? '（' + esc(run.usage_source) + '）' : '') + '</div>' +
        (root.output || run.final_output ? '<div class="xr-output">' + esc(root.output || run.final_output) + '</div>' : '') +
        (run.error ? '<div class="cn-error">' + esc(run.error) + '</div>' : '');
      post('/migration/experts', { action: 'touch', id: e.id }).then(() => { load(true); }).catch(() => {});
    } catch (err) {
      errEl.textContent = '派发失败：' + String(err && err.message || err);
      outEl.innerHTML = '';
    } finally { btn.disabled = false; btn.textContent = '立即派发执行'; }
  }

  function openTeamById(id) {
    const t = (data && data.teams || []).find((x) => x.id === id);
    if (!t) return;
    const map = expertMap();
    const rows = (t.members || []).map((m, i) => {
      const ex = map[m.expert_id] || {};
      return '<div class="team-member"><span class="expert-avatar" style="background:' + esc(ex.avatar_color || '#52687f') + '">' + esc((ex.name || '?').charAt(0)) + '</span>' +
        '<div class="team-member-main"><div class="team-member-name"><span>' + esc(ex.name || m.expert_id) + '</span>' + (i === 0 ? '<span class="team-leader-pill">团长</span>' : '') + '</div>' +
        '<div class="team-member-role">' + esc(m.role || '成员分工') + '</div></div></div>';
    }).join('');
    showModal(
      '<div class="plug-modal-head">' + avatar(t.avatar_text || t.name.charAt(0), t.avatar_color || '#0e7c6b') +
      '<div><h2>' + esc(t.name) + '</h2><div class="plug-modal-meta">' + (t.members || []).length + ' 位成员</div></div></div>' +
      '<p class="plug-modal-desc">' + esc(t.description || '') + '</p>' +
      '<div class="plug-modal-members"><h3>成员与分工</h3>' + (rows || '<p class="wq-sub">暂无成员</p>') + '</div>' +
      '<div class="xr-run-box"><label for="xrTeamGoal">给整个专家团派发真实协作任务</label>' +
      '<textarea id="xrTeamGoal" rows="3" placeholder="输入需要团队共同完成的目标…"></textarea>' +
      '<div class="xr-model-row"><span>统一模型</span><select id="xrTeamModel">' + modelOptionsHtml() + '</select></div>' +
      '<p class="cn-error" id="xrTeamErr" role="alert"></p><div class="xr-run-out" id="xrTeamOut"></div></div>' +
      '<div class="plug-modal-actions"><button type="button" class="plug-btn-ghost btn btn-secondary" id="xrTeamChat">让专家团在对话中回答</button>' +
      '<button type="button" class="plug-btn-primary btn btn-primary" data-plug-primary id="xrTeamGo">开始派发执行</button></div>',
      '专家团「' + t.name + '」');
    document.getElementById('xrTeamChat').onclick = () => {
      window.__yanbanTeamChatId = t.id;
      window.__yanbanActiveExpert = null;
      closePlugModal();
      if (typeof setActiveNav === 'function') setActiveNav('new');
      if (typeof showView === 'function') showView('home');
      focusComposer();
      if (typeof toast === 'function') toast('已选用专家团「' + t.name + '」：发送时由后端注入各成员人设综合回答');
    };
    document.getElementById('xrTeamGo').onclick = async () => {
      const goal = document.getElementById('xrTeamGoal').value.trim();
      const model = document.getElementById('xrTeamModel').value;
      const errEl = document.getElementById('xrTeamErr'), outEl = document.getElementById('xrTeamOut');
      errEl.textContent = '';
      if (!goal) { document.getElementById('xrTeamGoal').focus(); return; }
      if (!isWails) { errEl.textContent = '静态预览未连接桌面核心，无法派发。'; return; }
      const btn = document.getElementById('xrTeamGo');
      btn.disabled = true; btn.textContent = '团队派发中…';
      outEl.innerHTML = '<div class="wq-sub">正在为每位成员创建真实会话并调用模型，完成后在此展示各成员结果…</div>';
      try {
        const r = await eco('start_expert_team', {
          team_id: t.id, goal, model: model || undefined,
          request_id: 'ui-team-' + Date.now(), max_concurrency: 3,
        });
        const run = r.run || r;
        const members = run.members || r.members || [];
        outEl.innerHTML = '<div class="xr-result-meta">运行 ID ' + esc(run.id || run.run_id || r.run_id || '') + ' · 状态：' + esc(run.status || r.status || '') + '</div>' +
          (members.length ? members.map((m) => '<details class="xr-member-res" open><summary>' + esc(m.name || m.expert_id) + ' · ' + esc(m.status || '') + '</summary>' +
            '<div class="xr-output">' + esc(m.output || m.result || m.error || (m.status === 'running' ? '模型执行中…' : '无文本输出')) + '</div></details>').join('') : '<pre class="xr-output">' + esc(JSON.stringify(r, null, 2).slice(0, 4000)) + '</pre>');
      } catch (err) {
        errEl.textContent = '派发失败：' + String(err && err.message || err);
        outEl.innerHTML = '';
      } finally { btn.disabled = false; btn.textContent = '开始派发执行'; }
    };
  }

  function openNewTeamModal() {
    const exps = (data && data.experts) || [];
    const listHtml = exps.map((e, i) => '<label class="xr-mem-check"><input type="checkbox" value="' + esc(e.id) + '" data-name="' + esc(e.name) + '"' + (i === 0 ? ' data-lead="1"' : '') + '> ' + esc(e.name) + '</label>').join('');
    showModal('<h3>新建专家团</h3><p class="plug-modal-desc">勾选至少 2 位成员（第 1 个勾选的默认当团长，可在右侧选团长）。</p>' +
      '<div class="cn-field"><span>团名</span><input id="ntName" placeholder="例如：论文攻坚团"></div>' +
      '<div class="cn-field"><span>简介</span><input id="ntDesc" placeholder="这个团队解决什么问题"></div>' +
      '<div class="cn-field"><span>选择团长</span><select id="ntLead">' + exps.map((e) => '<option value="' + esc(e.id) + '">' + esc(e.name) + '</option>').join('') + '</select></div>' +
      '<div class="xr-mem-list">' + listHtml + '</div><p class="cn-error" id="ntErr"></p>' +
      '<div class="plug-modal-actions"><button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button><button type="button" class="plug-btn-primary btn btn-primary" id="ntSave">创建</button></div>',
      '新建专家团');
    document.getElementById('ntSave').onclick = async () => {
      const name = document.getElementById('ntName').value.trim();
      const desc = document.getElementById('ntDesc').value.trim();
      const leader = document.getElementById('ntLead').value;
      const checked = Array.from(document.querySelectorAll('.xr-mem-check input:checked')).map((x) => x.value).filter((id) => id !== leader);
      if (!name || !leader || !checked.length) { document.getElementById('ntErr').textContent = '团名、团长和至少 1 名其他成员必填'; return; }
      try {
        const btn = document.getElementById('ntSave'); btn.disabled = true;
        await eco('expert_team_create', { name, description: desc, leader, member_names: checked.map((id) => (expertMap()[id] || {}).name || id) });
        await load(true); closePlugModal();
        if (typeof toast === 'function') toast('专家团「' + name + '」已创建并落盘');
      } catch (err) { document.getElementById('ntErr').textContent = String(err && err.message || err); }
    };
  }

  document.addEventListener('click', async (e) => {
    const pin = e.target.closest && e.target.closest('[data-xr-pin]');
    if (pin) {
      e.preventDefault(); e.stopPropagation();
      if (pin.dataset.busy === '1') return;
      const id = pin.dataset.xrPin, toPin = pin.dataset.pinOn === 'true';
      const prev = (data && data.experts || []).find((x) => x.id === id);
      const oldPinned = prev ? !!prev.pinned : !toPin, oldAt = prev ? (prev.pinned_at_ms || 0) : 0;
      pin.dataset.busy = '1';
      if (prev) { prev.pinned = toPin; prev.pinned_at_ms = toPin ? Date.now() : 0; rerender(); }
      try {
        await post('/migration/experts', { action: toPin ? 'pin' : 'unpin', id });
        await load(true);
        if (typeof toast === 'function') toast(toPin ? '已置顶专家' : '已取消置顶');
      } catch (err) {
        if (prev) { prev.pinned = oldPinned; prev.pinned_at_ms = oldAt; rerender(); }
        if (typeof toast === 'function') toast('置顶操作失败：' + (err && err.message || err));
      }
      return;
    }
    const dept = e.target.closest && e.target.closest('[data-xr-dept]');
    if (dept) { plugState.xrDept = dept.dataset.xrDept; e.stopPropagation(); renderPlugins(); return; }
    if (e.target.closest && e.target.closest('#xrNewTeamBtn')) { e.stopPropagation(); openNewTeamModal(); return; }
    const tCard = e.target.closest && e.target.closest('[data-xr-team]');
    if (tCard) { e.preventDefault(); e.stopPropagation(); openTeamById(tCard.dataset.xrTeam); return; }
    const eCard = e.target.closest && e.target.closest('[data-xr-expert]');
    if (eCard) { e.preventDefault(); e.stopPropagation(); openExpertById(eCard.dataset.xrExpert); return; }
  }, true);

  window.openExpertModal = function (idOrName) {
    const e = (data && data.experts || []).find((x) => x.id === idOrName || x.name === idOrName);
    if (e) openExpertById(e.id); else load(true);
  };
  window.openTeamModal = function (idOrName) {
    const t = (data && data.teams || []).find((x) => x.id === idOrName || x.name === idOrName);
    if (t) openTeamById(t.id); else load(true);
  };
  load();
})();
