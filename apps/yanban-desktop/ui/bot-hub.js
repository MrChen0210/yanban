/* Bot 工坊：集中创建与配置可复用的 Bot（纯前端存储，进入项目后从工坊勾选导入为项目副本，不改 Go 后端）。
 * 数据源 localStorage['yanban-global-bots-v1']；首次使用自动汇总现有项目 Bot 作为初始模板。 */
(() => {
  'use strict';
  const LS_KEY = 'yanban-global-bots-v1';
  let items = [];
  let seeded = false;
  let section = null;
  const ui = { query: '', role: '全部' };
  const ROLE_PROMPTS = {
    '文献调研': '检索梳理文献，提炼研究进展与引用脉络',
    '科研绘图': '用 Origin 等工具绘制规范科研图表并配图注',
    '数据分析': '清洗与统计建模数据，做显著性检验并解读结果',
    '水文地球化学': '分析水化学指标、同位素组成与溶质运移机制',
    '实验设计': '设计对照实验、变量控制与采样分析流程',
    '代码开发': '编写调试代码，实现数据处理与自动化脚本',
    '论文写作': '起草与润色学术论文段落，规范表达与结构',
  };
  const PERM_TIPS = {
    readonly: '只读取和分析项目文件夹内容，不会改动或新建文件。',
    confirm: '修改或新建文件前先向你确认；查资料无需确认。',
    full: '可直接在项目文件夹内读写文件并执行分析任务。',
  };
  const PERM_SHORT = { readonly: '只读权限', confirm: '修改前先确认', full: '允许直接读写' };
  const svgCheck = '<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 8.4 6.5 11.6 12.8 4.6"/></svg>';

  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const uid = (p) => (p || 'gbot') + '-' + Math.random().toString(36).slice(2, 9) + Date.now().toString(36).slice(-4);
  const pool = () => window.YanbanBotPool || null;
  function toast(msg) { if (typeof window.toast === 'function') window.toast(msg); }

  function normSkillArr(arr) {
    return (Array.isArray(arr) ? arr : []).map((x) => String(x || '').trim()).filter(Boolean).filter((x, i, a) => a.indexOf(x) === i);
  }
  function normalizeTpl(t) {
    const o = Object.assign({}, t || {});
    o.id = String(o.id || uid('gbot'));
    o.role = String(o.role || '').trim();
    o.name = String(o.name || o.role || '未命名 Bot').trim();
    o.permission = ['readonly', 'confirm', 'full'].indexOf(o.permission) >= 0 ? o.permission : 'confirm';
    o.workdir = typeof o.workdir === 'string' ? o.workdir.trim() : '';
    o.soul = o.soul || o.prompt || '';
    o.prompt = o.soul;
    o.tone = Number(o.tone) % 6 || 0;
    o.skills = normSkillArr(o.skills);
    o.expertType = (o.expertType === 'expert' || o.expertType === 'team') && o.expertId ? o.expertType : '';
    if (!o.expertType) { o.expertId = ''; o.expertName = ''; o.expertPersona = ''; }
    if (o.expertType === 'team') o.expertPersona = '';
    o.expertId = String(o.expertId || ''); o.expertName = String(o.expertName || ''); o.expertPersona = String(o.expertPersona || '');
    return o;
  }
  function readLS() {
    try { const a = JSON.parse(localStorage.getItem(LS_KEY) || 'null'); return Array.isArray(a) ? a.map(normalizeTpl) : null; }
    catch (e) { return null; }
  }
  function writeLS() {
    try { localStorage.setItem(LS_KEY, JSON.stringify(items)); return true; }
    catch (e) { toast('本地存储空间不足，Bot 库暂未保存'); return false; }
  }
  function tplFromBot(b) {
    const soul = b.soul || b.prompt || b.role || '';
    return normalizeTpl({
      id: uid('gbot'), name: b.name || b.role || '助手', role: b.role || b.name || '助手',
      agent: b.agent || '', model: b.model || '', providerKey: b.providerKey || '', modelName: b.modelName || '',
      effort: b.effort || '', permission: b.permission || 'confirm',
      workdir: '', // 模板默认跟随每个项目自己的工作目录
      soul, prompt: soul, instructions: soul, tone: b.tone || 0,
      skills: normSkillArr(b.skills), expertType: b.expertType || '', expertId: b.expertId || '', expertName: b.expertName || '', expertPersona: b.expertPersona || '',
      createdAt: Date.now(), updatedAt: Date.now(),
    });
  }
  function ensureStore() {
    if (seeded) return;
    const existing = readLS();
    if (existing) { items = existing; seeded = true; return; }
    const P = pool(), seed = [], seen = {};
    if (P) {
      P.listProjects().forEach((p) => {
        P.projectBots(p).forEach((b) => {
          if (seed.length >= 16) return;
          const nm = String(b.name || b.role || '').trim(); if (!nm) return;
          const key = nm.toLowerCase() + '|' + String(b.role || '').toLowerCase();
          if (seen[key]) return;
          seen[key] = true; seed.push(tplFromBot(b));
        });
      });
    }
    if (!seed.length) {
      seed.push(
        normalizeTpl({ id: uid('gbot'), name: '文献调研', role: '文献调研', soul: ROLE_PROMPTS['文献调研'], tone: 0, permission: 'confirm', skills: [] }),
        normalizeTpl({ id: uid('gbot'), name: '数据分析', role: '数据分析', soul: ROLE_PROMPTS['数据分析'], tone: 2, permission: 'confirm', skills: [] }),
        normalizeTpl({ id: uid('gbot'), name: '代码开发', role: '代码开发', soul: ROLE_PROMPTS['代码开发'], tone: 4, permission: 'confirm', skills: [] })
      );
    }
    items = seed; writeLS(); seeded = true;
  }
  function list() { ensureStore(); return items.slice(); }
  function byId(id) { ensureStore(); return items.find((x) => String(x.id) === String(id)) || null; }

  function usageInfo() {
    const map = {}, P = pool();
    if (!P) return map;
    P.listProjects().forEach((p) => {
      const seenInP = {};
      P.projectBots(p).forEach((b) => {
        const tid = b && b.templateId ? String(b.templateId) : '';
        if (!tid || seenInP[tid]) return;
        seenInP[tid] = true;
        map[tid] = (map[tid] || 0) + 1;
      });
    });
    return map;
  }

  /* ---------- 页面骨架与渲染 ---------- */
  function ensureDom() {
    if (section && section.isConnected) return section;
    section = document.createElement('section');
    section.id = 'botHubPage';
    section.hidden = true;
    section.setAttribute('aria-label', 'Bot 工坊');
    section.innerHTML =
      '<div class="bth-top">' +
        '<div class="bth-title"><h1>Bot 工坊</h1><p>在这里创建并配置好 Bot，进入项目后直接勾选导入使用</p></div>' +
        '<div class="bth-actions">' +
          '<label class="bth-search"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg><input id="bthSearch" type="text" placeholder="搜索名称、角色或技能…" autocomplete="off" aria-label="搜索 Bot"></label>' +
          '<button type="button" class="bth-btn primary" id="bthNewBtn">＋ 新建 Bot</button>' +
        '</div>' +
      '</div>' +
      '<div class="bth-filters" id="bthFilters"></div>' +
      '<div class="bth-scroll"><div class="bth-grid" id="bthGrid"></div></div>';
    const host = document.getElementById('scroll') || document.querySelector('main') || document.body;
    host.appendChild(section);
    section.querySelector('#bthSearch').addEventListener('input', (e) => { ui.query = e.target.value; renderFilters(); renderGrid(); });
    section.querySelector('#bthNewBtn').onclick = () => openEditor('');
    section.addEventListener('click', onPageClick);
    section.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' && e.key !== ' ') return;
      if (e.target.matches('[data-bth-menu]') || e.target.closest('button')) return;
      const card = e.target.closest('[data-bth-card]');
      if (card && e.target === card) { e.preventDefault(); openEditor(card.getAttribute('data-bth-card')); }
    });
    return section;
  }

  function renderFilters() {
    const roles = ['全部'];
    items.forEach((t) => { const r = t.role || '通用'; if (roles.indexOf(r) < 0) roles.push(r); });
    if (roles.indexOf(ui.role) < 0) ui.role = '全部';
    section.querySelector('#bthFilters').innerHTML = roles.map((r) => {
      const cnt = r === '全部' ? items.length : items.filter((t) => (t.role || '通用') === r).length;
      return '<button type="button" class="bth-chip' + (ui.role === r ? ' on' : '') + '" data-bth-role="' + esc(r) + '">' + esc(r) + '<span>' + cnt + '</span></button>';
    }).join('');
  }

  function cardHtml(t, usage) {
    const useCount = usage[t.id] || 0;
    const mTxt = t.modelName || (t.model ? String(t.model).split(':').pop() : '自动分配模型');
    const sk = t.skills.slice(0, 2).map((s) => '<span class="bth-tag">' + esc(s) + '</span>').join('') + (t.skills.length > 2 ? '<span class="bth-tag">+' + (t.skills.length - 2) + '</span>' : '');
    const exp = t.expertName ? '<span class="bth-tag accent">' + esc(t.expertType === 'team' ? '专家团·' : '专家·') + esc(t.expertName) + '</span>' : '';
    return '<article class="bth-card" data-bth-card="' + esc(t.id) + '" tabindex="0">' +
      '<div class="bth-card-head">' +
        '<span class="bth-ava" data-tone="' + (Number(t.tone) % 6 || 0) + '">' + esc(String(t.name || '助').slice(0, 1)) + '</span>' +
        '<div class="bth-card-t"><h3 title="' + esc(t.name) + '">' + esc(t.name) + '</h3><span class="bth-role">' + esc(t.role || '助手') + '</span></div>' +
        '<button type="button" class="bth-more" data-bth-menu="' + esc(t.id) + '" aria-label="更多操作" aria-haspopup="menu" aria-expanded="false">⋯</button>' + // card wrapper keeps position context
      '</div>' +
      '<p class="bth-soul">' + esc(t.soul || t.role || '这位 Bot 还没有填写职责提示词') + '</p>' +
      '<div class="bth-meta"><span>' + esc(mTxt) + '</span>' + (t.effort ? '<span>· ' + esc(t.effort) + '</span>' : '') + '<span>· ' + esc(PERM_SHORT[t.permission] || '改前确认') + '</span></div>' +
      ((sk || exp) ? '<div class="bth-tags">' + sk + exp + '</div>' : '') +
      '<div class="bth-card-foot">' +
        '<span class="bth-used">' + (useCount ? '已导入 ' + useCount + ' 个项目' : '尚未导入项目') + '</span>' +
        '<div class="bth-card-acts"><button type="button" class="bth-btn soft sm" data-bth-edit="' + esc(t.id) + '">编辑配置</button></div>' +
      '</div>' +
    '</article>';
  }

  function renderGrid() {
    const g = section.querySelector('#bthGrid'), usage = usageInfo(), q = ui.query.trim().toLowerCase();
    const shown = items.filter((t) => (ui.role === '全部' || (t.role || '通用') === ui.role) &&
      (!q || (t.name + ' ' + t.role + ' ' + (t.soul || '') + ' ' + t.skills.join(' ')).toLowerCase().indexOf(q) >= 0));
    if (!items.length) {
      g.innerHTML = '<div class="bth-empty"><h3>还没有可复用的 Bot</h3><p>先在 Bot 工坊建好并配置好，之后进入任何项目都能直接勾选导入。</p><button type="button" class="bth-btn primary" id="bthEmptyNew">＋ 新建第一个 Bot</button></div>';
      return;
    }
    if (!shown.length) { g.innerHTML = '<div class="bth-empty"><h3>没有匹配的 Bot</h3><p>换个关键词或角色分类试试。</p></div>'; return; }
    g.innerHTML = shown.map((t) => cardHtml(t, usage)).join('');
  }

  function renderPage() {
    ensureStore(); renderFilters(); renderGrid();
  }

  function menuHtml(id) {
    const used = (usageInfo()[id] || 0) > 0;
    return '<div class="bth-menu" data-bth-menu-box="' + esc(id) + '" role="menu">' +
      '<button type="button" role="menuitem" data-bth-act="edit" data-id="' + esc(id) + '">编辑配置</button>' +
      '<button type="button" role="menuitem" data-bth-act="copy" data-id="' + esc(id) + '">复制一份</button>' +
      (used ? '<button type="button" role="menuitem" data-bth-act="sync" data-id="' + esc(id) + '">同步到已导入的项目</button>' : '') +
      '<button type="button" class="danger" role="menuitem" data-bth-act="del" data-id="' + esc(id) + '">删除此 Bot</button></div>';
  }
  function closeAllMenus() {
    document.querySelectorAll('[data-bth-menu-box]').forEach((m) => m.remove());
    if (section) section.querySelectorAll('[data-bth-menu]').forEach((b) => b.setAttribute('aria-expanded', 'false'));
  }

  function onPageClick(e) {
    const t = e.target;
    const chip = t.closest('[data-bth-role]');
    if (chip) { ui.role = chip.getAttribute('data-bth-role'); renderFilters(); renderGrid(); return; }
    if (t.closest('#bthEmptyNew')) { openEditor(''); return; }
    const menuBtn = t.closest('[data-bth-menu]');
    if (menuBtn) {
      e.stopPropagation();
      const id = menuBtn.getAttribute('data-bth-menu');
      const existed = document.querySelector('body > [data-bth-menu-box="' + CSS.escape(id) + '"]');
      closeAllMenus();
      if (!existed) {
        const wrap = document.createElement('div');
        wrap.innerHTML = menuHtml(id);
        const box = wrap.firstChild;
        positionMenu(box, menuBtn);
        menuBtn.setAttribute('aria-expanded', 'true');
      }
      return;
    }
    const editB = t.closest('[data-bth-edit]');
    if (editB) { openEditor(editB.getAttribute('data-bth-edit')); return; }
    closeAllMenus();
  }

  function positionMenu(box, anchor) {
    box.className = 'bth-menu bth-menu-float';
    box.style.position = 'fixed';
    box.style.zIndex = '1500';
    const r = anchor.getBoundingClientRect(), bw = 178;
    box.style.width = bw + 'px';
    const mh = box.offsetHeight || 160;
    let left = Math.min(window.innerWidth - bw - 10, Math.max(10, r.right - bw));
    let top = r.bottom + 6;
    if (top + mh > window.innerHeight - 10) top = Math.max(10, r.top - mh - 6);
    box.style.left = left + 'px'; box.style.top = top + 'px';
    document.body.appendChild(box);
  }
  function duplicateTpl(id) {
    const t = byId(id); if (!t) return;
    const copy = normalizeTpl(Object.assign({}, t, { id: uid('gbot'), name: (t.name + ' 副本').slice(0, 24), createdAt: Date.now(), updatedAt: Date.now() }));
    items.unshift(copy); writeLS(); renderPage(); toast('已复制为「' + copy.name + '」');
  }

  function removeTpl(id) {
    const t = byId(id); if (!t) return;
    const u = usageInfo()[t.id] || 0;
    const msg = u ? '「' + t.name + '」已从项目中导入使用？从 Bot 工坊删除后，已导入项目的 ' + u + ' 份副本不受影响，仍可正常使用。确定删除？' : '确定从 Bot 工坊删除「' + t.name + '」？';
    if (!window.confirm(msg)) return;
    items = items.filter((x) => String(x.id) !== String(id)); writeLS(); renderPage(); toast('已从 Bot 工坊移除（已导入项目中的副本已保留）');
  }

  function syncTplToProjects(id) {
    const t = byId(id), P = pool(); if (!t || !P) return;
    const projs = P.listProjects(), touched = [];
    projs.forEach((p) => {
      const bots = P.projectBots(p), changed = bots.some((b) => String(b.templateId) === String(t.id));
      if (!changed) return;
      bots.forEach((b) => {
        if (String(b.templateId) !== String(t.id)) return;
        const keepWorkdir = t.workdir ? t.workdir : (b.workdir || '');
        Object.assign(b, {
          name: t.name, role: t.role, model: t.model || '', providerKey: t.providerKey || '', modelName: t.modelName || '',
          agent: t.agent || '', effort: t.effort || '', permission: t.permission || 'confirm', workdir: keepWorkdir,
          soul: t.soul || '', prompt: t.soul || '', skills: t.skills.slice(), expertType: t.expertType || '', expertId: t.expertId || '',
          expertName: t.expertName || '', expertPersona: t.expertPersona || '', tone: t.tone || 0,
        });
      });
      P.saveProjectBots(p); touched.push(p);
    });
    if (touched.length && window.__orchDebug && window.__orchDebug.state && window.__orchDebug.state._project && touched.some((p) => String(p.id) === String(window.__orchDebug.state._project.id))) {
      const openP = window.__orchDebug.state._project;
      const hit = touched.find((p) => String(p.id) === String(openP.id));
      if (hit) openP.bots = hit.bots;
    }
    renderPage();
    toast(touched.length ? '已将最新配置同步到 ' + touched.length + ' 个项目中的对应 Bot' : '还没有项目使用这位 Bot');
  }


  /* ---------- 编辑器弹窗 ---------- */
  function ensureEditor() {
    let ov = document.getElementById('bthEditorOverlay');
    if (ov) return ov;
    ov = document.createElement('div');
    ov.className = 'bth-mask'; ov.id = 'bthEditorOverlay'; ov.hidden = true;
    ov.innerHTML =
      '<div class="bth-modal" role="dialog" aria-modal="true" aria-labelledby="bthEdTitle">' +
        '<div class="bth-m-head"><div><h3 id="bthEdTitle">新建 Bot</h3><p>保存到 Bot 工坊，进入任何项目后可直接勾选导入</p></div><button type="button" class="bth-x" data-bth-close="editor" aria-label="关闭">×</button></div>' +
        '<div class="bth-m-body">' +
          '<div class="bth-g2"><div class="bth-f"><label class="bth-lab" for="bthName">名称</label><input id="bthName" class="bth-inp" maxlength="24" placeholder="默认同角色名"></div>' +
          '<div class="bth-f"><span class="bth-lab">头像色调</span><div id="bthTones" class="bth-tones"></div></div></div>' +
          '<div class="bth-f"><span class="bth-lab">角色</span><div class="bth-chips" id="bthRoleChips">' +
            Object.keys(ROLE_PROMPTS).map((r) => '<button type="button" class="bth-rchip" data-bth-rchip="' + esc(r) + '">' + esc(r === '科研绘图' ? '科研绘图' : r) + '</button>').join('') +
          '</div><input id="bthRole" class="bth-inp" style="margin-top:8px" maxlength="24" placeholder="自定义角色名，或点上方标签填入"></div>' +
          '<div class="bth-g2"><div class="bth-f"><label class="bth-lab" for="bthAgent">执行器 / Agent</label><select id="bthAgent" class="bth-inp"></select></div>' +
          '<div class="bth-f"><label class="bth-lab" for="bthModel">绑定模型</label><select id="bthModel" class="bth-inp"></select></div></div>' +
          '<div class="bth-g2"><div class="bth-f" id="bthEffWrap"></div>' +
          '<div class="bth-f"><label class="bth-lab" for="bthPerm">文件与工具权限</label><select id="bthPerm" class="bth-inp"><option value="readonly">只读分析（不改动文件）</option><option value="confirm">修改前先确认（推荐）</option><option value="full">允许直接读写项目文件夹</option></select></div></div>' +
          '<p class="bth-tip" id="bthPermTip"></p>' +
          '<div class="bth-f"><label class="bth-lab" for="bthWorkdir">默认工作目录（可选）</label><input id="bthWorkdir" class="bth-inp" placeholder="留空：加入哪个项目就跟随哪个项目的文件夹"><p class="bth-tip">建议留空，这样同一个 Bot 在不同项目里会各自使用对应项目的目录</p></div>' +
          '<div class="bth-f"><label class="bth-lab" for="bthSoul">职责 / 人格提示词</label><textarea id="bthSoul" class="bth-inp bth-ta" rows="3" placeholder="说明这位 Bot 负责什么、产出什么格式"></textarea></div>' +
          '<div class="bth-sec"><div class="bth-sec-h"><b>技能</b><span id="bthSkillCnt">已选 0 项</span></div><div class="bth-schips" id="bthSkillChips"></div>' +
            '<button type="button" class="bth-addskill" id="bthAddSkill" aria-expanded="false">＋ 添加技能</button>' +
            '<div class="bth-pop" id="bthSkillPop" hidden><input id="bthSkillSearch" class="bth-inp" placeholder="搜索技能" autocomplete="off"><div class="bth-slist" id="bthSkillList"></div><div class="bth-sfoot"><span data-bth-sk-foot>已选 0 项</span><button type="button" class="bth-btn primary bth-sk-done" id="bthSkillDone">完成</button></div></div></div>' +
          '<div class="bth-sec"><div class="bth-sec-h"><b>专家 / 专家团</b><span>选中后保持展开，可直接换选</span></div>' +
            '<div class="bth-seg" id="bthExpSeg"><button type="button" data-bth-exp-mode="" class="on">不指定</button><button type="button" data-bth-exp-mode="expert">专家</button><button type="button" data-bth-exp-mode="team">专家团</button></div>' +
            '<div id="bthExpBox" hidden><div class="bth-exp-trg" id="bthExpTrg" role="button" tabindex="0" aria-expanded="true"><span id="bthExpTrgTxt">选择…</span><span>▾</span></div><div class="bth-exp-list" id="bthExpList"></div></div>' +
            '<div class="bth-exp-info" id="bthExpInfo"></div></div>' +
        '</div>' +
        '<div class="bth-m-foot"><span>导入到项目的副本可单独微调，不会改动工坊原件</span><div class="bth-m-fr"><button type="button" class="bth-btn ghost" data-bth-close="editor">取消</button><button type="button" class="bth-btn primary" id="bthSave">保存到 Bot 工坊</button></div></div>' +
      '</div>';
    document.body.appendChild(ov);
    ov._draft = null;
    ov.addEventListener('click', onEditorClick);
    ov.addEventListener('change', onEditorChange);
    ov.addEventListener('input', onEditorInput);
    return ov;
  }

  function openEditor(id) {
    ensureStore();
    const ov = ensureEditor(), P = pool(), isEdit = !!id, t = isEdit ? byId(id) : null;
    if (isEdit && !t) return;
    const prevFocus = document.activeElement;
    const draft = t ? JSON.parse(JSON.stringify(t)) : normalizeTpl({
      id: uid('gbot'), name: '', role: '', agent: '', model: '', providerKey: '', modelName: '', effort: '',
      permission: 'confirm', workdir: '', soul: '', tone: items.length % 6, skills: [],
      expertType: '', expertId: '', expertName: '', expertPersona: '',
    });
    if (!isEdit) { draft.name = ''; draft.role = ''; }
    ov._draft = draft; ov._editId = isEdit ? id : ''; ov._expReq = (ov._expReq || 0) + 1; ov._prevFocus = prevFocus;
    ov.querySelector('#bthEdTitle').textContent = isEdit ? '编辑 Bot' : '新建 Bot';
    ov.querySelector('#bthName').value = draft.name || '';
    ov.querySelector('#bthName').dataset.touched = isEdit ? '1' : '';
    ov.querySelector('#bthRole').value = draft.role || '';
    ov.querySelector('#bthSoul').value = draft.soul || '';
    ov.querySelector('#bthSoul').dataset.touched = isEdit ? '1' : '';
    ov.querySelector('#bthWorkdir').value = draft.workdir || '';
    ov.querySelector('#bthPerm').value = draft.permission || 'confirm';
    ov.querySelector('#bthPermTip').textContent = PERM_TIPS[draft.permission || 'confirm'];
    renderBthTones();
    ov.querySelector('#bthAgent').innerHTML = P ? P.agentOptionsHtml(draft.agent || '') : '';
    const ms = ov.querySelector('#bthModel');
    ms.innerHTML = P ? P.modelOptionsFor(draft.model || '', draft.agent || '') : '';
    refreshBthEffort();
    ov.querySelector('#bthSkillPop').hidden = true;
    ov.querySelector('#bthAddSkill').setAttribute('aria-expanded', 'false');
    renderBthSkills(); renderBthExp();
    ov.hidden = false;
    setTimeout(() => { const n = ov.querySelector('#bthName'); if (n) n.focus(); }, 30);
  }

  function renderBthTones() {
    const ov = ensureEditor(), d = ov._draft;
    ov.querySelector('#bthTones').innerHTML = [0, 1, 2, 3, 4, 5].map((i) =>
      '<button type="button" class="bth-tone t' + i + (d.tone === i ? ' on' : '') + '" data-bth-tone="' + i + '" aria-label="色调 ' + (i + 1) + '" aria-pressed="' + (d.tone === i) + '"></button>').join('');
  }
  function refreshBthEffort() {
    const ov = ensureEditor(), P = pool(), d = ov._draft, box = ov.querySelector('#bthEffWrap');
    if (!P) { box.innerHTML = ''; return; }
    const inner = P.effortInnerHtml(d) || '';
    box.innerHTML = '<label class="bth-lab" for="bthEffort">思考档位</label>' + (inner ? '<select id="bthEffort" class="bth-inp">' + inner + '</select>' : '<div class="bth-inp bth-sel-disabled" aria-disabled="true">模型默认档位</div>');
  }
  function renderBthSkills() {
    const ov = ensureEditor(), d = ov._draft;
    ov.querySelector('#bthSkillCnt').textContent = '已选 ' + d.skills.length + ' 项';
    ov.querySelector('#bthSkillChips').innerHTML = d.skills.length
      ? d.skills.map((s) => '<span class="bth-schip">' + esc(s) + '<button type="button" data-bth-skill-del="' + esc(s) + '" aria-label="移除 ' + esc(s) + '">×</button></span>').join('')
      : '<span class="bth-dim">暂未选择技能</span>';
    ov.querySelectorAll('#bthSkillList input[data-bth-sk]').forEach((ck) => { ck.checked = d.skills.indexOf(ck.getAttribute('data-bth-sk')) >= 0; });
    const foot = ov.querySelector('[data-bth-sk-foot]'); if (foot) foot.textContent = '已选 ' + d.skills.length + ' 项';
  }
  function renderBthSkillOpts(q) {
    const ov = ensureEditor(), d = ov._draft, listEl = ov.querySelector('#bthSkillList');
    const query = String(q || '').trim().toLowerCase(), sameQ = listEl._lastQ === query, keepTop = sameQ ? listEl.scrollTop : 0;
    listEl._lastQ = query;
    const opts = (ov._skills || []).filter((o) => !query || (o.name + ' ' + (o.desc || '')).toLowerCase().indexOf(query) >= 0).slice(0, 30);
    listEl.innerHTML = opts.length ? opts.map((o) =>
      '<label class="bth-sopt"><input type="checkbox" data-bth-sk="' + esc(o.name) + '"' + (d.skills.indexOf(o.name) >= 0 ? ' checked' : '') + '><span><b>' + esc(o.name) + '</b><small>' + esc(o.desc || '') + '</small></span></label>'
    ).join('') : '<div class="bth-none">' + (ov._skills && ov._skills.length ? '无匹配技能' : '正在读取技能库…') + '</div>';
    listEl.scrollTop = keepTop;
  }

  function renderBthExp() {
    const ov = ensureEditor(), d = ov._draft;
    ov.querySelectorAll('#bthExpSeg [data-bth-exp-mode]').forEach((b) => b.classList.toggle('on', (b.getAttribute('data-bth-exp-mode') || '') === d.expertType));
    const box = ov.querySelector('#bthExpBox'); box.hidden = !d.expertType;
    ov.querySelector('#bthExpTrgTxt').textContent = d.expertName || (d.expertType === 'team' ? '选择专家团（可展开挑选）' : '选择专家（可展开挑选）');
    ov.querySelector('#bthExpInfo').textContent = d.expertId
      ? ('当前已选：' + (d.expertType === 'team' ? '专家团 · ' : '专家 · ') + d.expertName + '（点击下方其他项直接换选）')
      : (d.expertType ? '暂未指定具体' + (d.expertType === 'team' ? '专家团' : '专家') + '，请从上方列表点选' : '');
  }
  function openBthExpList() {
    const ov = ensureEditor(), d = ov._draft, P = pool(); if (!d.expertType || !P) return;
    const listEl = ov.querySelector('#bthExpList');
    listEl.innerHTML = '<div class="bth-none">正在读取专家库…</div>';
    const seq = ++ov._expReq, mode = d.expertType;
    P.loadExperts().then((data) => {
      if (seq !== ov._expReq || !ov._draft || ov._draft.expertType !== mode || ov.hidden) return;
      const arr = (mode === 'team' ? data.teams : data.experts) || [];
      ov._expOpts = arr;
      if (!arr.length) { listEl.innerHTML = '<div class="bth-none">暂无可用' + (mode === 'team' ? '专家团' : '专家') + '</div>'; return; }
      listEl.innerHTML = arr.map((x) => {
        const id = String(x.id || x.name || ''), nm = String(x.name || x.id || ''), on = d.expertId === id;
        let desc = String(x.description || x.desc || '');
        if (mode === 'team' && Array.isArray(x.members)) desc = x.members.length + ' 位专家' + (desc ? ' · ' + desc : '');
        return '<button type="button" class="bth-eopt' + (on ? ' is-sel' : '') + '" data-bth-eid="' + esc(id) + '" aria-pressed="' + on + '"><span class="bth-eava">' + esc(nm.slice(0, 1) || '专') + '</span><span class="bth-etxt"><b>' + esc(nm) + '</b><small>' + esc(desc) + '</small></span><span class="bth-eside"><span class="bth-etag">' + (mode === 'team' ? '专家团' : '专家') + '</span><span class="bth-echk">' + svgCheck + '</span></span></button>';
      }).join('');
    }).catch(() => { if (seq === ov._expReq) listEl.innerHTML = '<div class="bth-none">专家库读取失败，请稍后重试</div>'; });
  }

  function onEditorClick(e) {
    const ov = ensureEditor(), d = ov._draft, t = e.target;
    if (e.target === ov || t.closest('[data-bth-close="editor"]')) { closeEditor(); return; }
    if (!t.closest('#bthSkillPop') && !t.closest('#bthAddSkill') && !t.closest('#bthSkillChips')) { ov.querySelector('#bthSkillPop').hidden = true; ov.querySelector('#bthAddSkill').setAttribute('aria-expanded', 'false'); }
    if (t.closest('#bthSkillDone')) { ov.querySelector('#bthSkillPop').hidden = true; ov.querySelector('#bthAddSkill').setAttribute('aria-expanded', 'false'); return; }
    const rc = t.closest('[data-bth-rchip]');
    if (rc) {
      const r = rc.getAttribute('data-bth-rchip'), roleEl = ov.querySelector('#bthRole'), nmEl = ov.querySelector('#bthName'), sEl = ov.querySelector('#bthSoul');
      roleEl.value = r;
      if (!nmEl.value.trim() || nmEl.dataset.touched !== '1') nmEl.value = r;
      if (sEl.dataset.touched !== '1' || !sEl.value.trim()) sEl.value = ROLE_PROMPTS[r] || r;
      syncBthRoleChips();
      return;
    }
    const tone = t.closest('[data-bth-tone]');
    if (tone) { d.tone = Number(tone.getAttribute('data-bth-tone')) || 0; renderBthTones(); return; }
    const sd = t.closest('[data-bth-skill-del]');
    if (sd) { const n = sd.getAttribute('data-bth-skill-del'); d.skills = d.skills.filter((x) => x !== n); renderBthSkills(); return; }
    if (t.closest('#bthAddSkill')) {
      const pop = ov.querySelector('#bthSkillPop');
      pop.hidden = !pop.hidden; t.closest('#bthAddSkill').setAttribute('aria-expanded', pop.hidden ? 'false' : 'true');
      if (!pop.hidden) {
        const slEl = ov.querySelector('#bthSkillList'); if (slEl) { slEl._lastQ = null; slEl.scrollTop = 0; }
        renderBthSkillOpts('');
        const P = pool();
        if (P) P.loadSkills().then((arr) => { ov._skills = Array.isArray(arr) ? arr : []; if (!pop.hidden) renderBthSkillOpts(ov.querySelector('#bthSkillSearch').value); });
      }
      return;
    }
    const seg = t.closest('[data-bth-exp-mode]');
    if (seg) {
      const mode = seg.getAttribute('data-bth-exp-mode') || '';
      d.expertType = mode;
      if (!mode) { d.expertId = ''; d.expertName = ''; d.expertPersona = ''; ov._expReq++; renderBthExp(); return; }
      if (d.expertType && d.expertId && d.expertType !== mode) { d.expertId = ''; d.expertName = ''; d.expertPersona = ''; }
      renderBthExp();
      ov.querySelector('#bthExpList').innerHTML = '';
      openBthExpList();
      return;
    }
    if (t.closest('#bthExpTrg')) {
      const box = ov.querySelector('#bthExpBox');
      if (!d.expertType) { d.expertType = 'expert'; renderBthExp(); }
      openBthExpList(); return;
    }
    const eopt = t.closest('[data-bth-eid]');
    if (eopt) {
      const id = eopt.getAttribute('data-bth-eid');
      const item = (ov._expOpts || []).find((x) => String(x.id || x.name) === id) || { id, name: id };
      d.expertId = String(item.id || item.name); d.expertName = String(item.name || item.id); d.expertType = d.expertType || 'expert';
      d.expertPersona = d.expertType === 'expert' ? String(item.persona || item.intro || item.desc || item.description || '').slice(0, 2000) : '';
      renderBthExp();
      // 原地切换选中样式，保持展开与滚动位置
      ov.querySelectorAll('#bthExpList [data-bth-eid]').forEach((btn) => {
        const on = btn.getAttribute('data-bth-eid') === d.expertId;
        btn.classList.toggle('is-sel', on); btn.setAttribute('aria-pressed', on ? 'true' : 'false');
      });
      return;
    }
    if (t.closest('#bthSave')) { saveEditor(); return; }
  }

  function syncBthRoleChips() {
    const ov = ensureEditor(), v = ov.querySelector('#bthRole').value.trim();
    ov.querySelectorAll('[data-bth-rchip]').forEach((c) => c.classList.toggle('on', c.getAttribute('data-bth-rchip') === v));
  }
  function onEditorChange(e) {
    const ov = ensureEditor(), d = ov._draft, t = e.target, P = pool();
    if (t.id === 'bthAgent') {
      const list = P ? P.modelsForAgent(t.value) : [], mSel = list.length ? list[0].chatId : '';
      d.agent = t.value; d.model = mSel;
      const en = P ? P.entryForChatId(mSel) : null;
      d.providerKey = en ? en.providerKey : ''; d.modelName = en ? en.modelName : '';
      const ms = ov.querySelector('#bthModel'); ms.innerHTML = P ? P.modelOptionsFor(mSel, t.value) : ''; ms.value = mSel;
      refreshBthEffort(); return;
    }
    if (t.id === 'bthModel') {
      const en = P ? P.entryForChatId(t.value) : null;
      d.model = t.value || ''; d.providerKey = en ? en.providerKey : ''; d.modelName = en ? en.modelName : '';
      refreshBthEffort(); return;
    }
    if (t.id === 'bthEffort') { d.effort = t.value; return; }
    if (t.id === 'bthPerm') { d.permission = t.value; ov.querySelector('#bthPermTip').textContent = PERM_TIPS[d.permission] || ''; return; }
    if (t.hasAttribute('data-bth-sk')) {
      const n = t.getAttribute('data-bth-sk'), i = d.skills.indexOf(n);
      if (t.checked && i < 0) d.skills.push(n); else if (!t.checked && i >= 0) d.skills.splice(i, 1);
      renderBthSkills(); return;
    }
  }
  function onEditorInput(e) {
    const t = e.target;
    if (t.id === 'bthSkillSearch') { renderBthSkillOpts(t.value); return; }
    if (t.id === 'bthName') t.dataset.touched = '1';
    if (t.id === 'bthSoul') t.dataset.touched = '1';
    if (t.id === 'bthRole') { t.dataset.touched = '1'; syncBthRoleChips(); }
  }
  function saveEditor() {
    const ov = ensureEditor(), d = ov._draft;
    const name = ov.querySelector('#bthName').value.trim() || ov.querySelector('#bthRole').value.trim();
    if (!name) { toast('请填写名称或选择角色'); ov.querySelector('#bthName').focus(); return; }
    d.name = name; d.role = ov.querySelector('#bthRole').value.trim() || name;
    d.soul = ov.querySelector('#bthSoul').value.trim() || ROLE_PROMPTS[d.role] || d.role;
    d.prompt = d.soul; d.instructions = d.soul;
    d.workdir = String(ov.querySelector('#bthWorkdir').value || '').trim().replace(/\\/g, '/');
    d.updatedAt = Date.now();
    d.expertType = d.expertId ? d.expertType : '';
    const clean = normalizeTpl(d);
    if (ov._editId) items = items.map((x) => (String(x.id) === String(ov._editId) ? Object.assign({}, clean, { id: ov._editId, createdAt: x.createdAt }) : x));
    else items.unshift(clean);
    writeLS(); closeEditor(); renderPage();
    toast(ov._editId ? '已更新「' + clean.name + '」' : '已把「' + clean.name + '」保存到 Bot 工坊');
  }
  function closeEditor() {
    const ov = document.getElementById('bthEditorOverlay'); if (!ov) return;
    ov.hidden = true; ov._draft = null; ov._expReq = (ov._expReq || 0) + 1;
    const pf = ov._prevFocus; ov._prevFocus = null;
    if (pf && pf.isConnected && typeof pf.focus === 'function') { try { pf.focus(); } catch (e) {} }
  }

  /* ---------- 全局 Esc 与对外接口 ---------- */
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    const ed = document.getElementById('bthEditorOverlay');
    if (ed && !ed.hidden) {
      e.preventDefault(); e.stopImmediatePropagation();
      const sp = ed.querySelector('#bthSkillPop');
      if (sp && !sp.hidden) { sp.hidden = true; const ab = ed.querySelector('#bthAddSkill'); if (ab) ab.setAttribute('aria-expanded', 'false'); return; }
      closeEditor(); return;
    }
    closeAllMenus();
  }, true);

  function handleMenuAct(act) {
    const id = act.getAttribute('data-id'), kind = act.getAttribute('data-bth-act'), tpl = byId(id);
    closeAllMenus();
    if (!tpl) return;
    if (kind === 'edit') openEditor(id);
    else if (kind === 'copy') duplicateTpl(id);
    else if (kind === 'sync') syncTplToProjects(id);
    else if (kind === 'del') removeTpl(id);
  }
  document.addEventListener('click', (e) => {
    const act = e.target && e.target.closest && e.target.closest('[data-bth-act]');
    if (act && act.closest('[data-bth-menu-box]')) {
      e.preventDefault(); e.stopPropagation(); handleMenuAct(act); return;
    }
    if (!e.target.closest('[data-bth-menu-box]') && !e.target.closest('[data-bth-menu]')) closeAllMenus();
  });
  window.addEventListener('resize', closeAllMenus);

  function show() {
    ensureDom(); ensureStore();
    if (typeof window.setActiveNav === 'function') window.setActiveNav('bots');
    if (typeof window.showView === 'function') window.showView('placeholder');
    const ph = document.getElementById('placeholder'); if (ph) ph.classList.remove('on');
    const lp = document.getElementById('libraryPage'); if (lp) lp.hidden = true;
    section.hidden = false;
    ui.query = ''; section.querySelector('#bthSearch').value = '';
    renderPage();
  }
  function hide() {
    closeAllMenus();
    ['bthEditorOverlay'].forEach((id) => { const el = document.getElementById(id); if (el) el.hidden = true; });
    if (section) section.hidden = true;
  }

  function addFromBots(botsArr) {
    ensureStore(); let added = 0;
    (Array.isArray(botsArr) ? botsArr : []).forEach((b) => {
      const nm = String(b.name || b.role || '').trim(); if (!nm) return;
      if (items.some((t) => String(t.name).toLowerCase() === nm.toLowerCase())) return;
      items.unshift(tplFromBot(b)); added++;
    });
    if (added) { writeLS(); if (section && !section.hidden) renderPage(); }
    return added;
  }

  // 云端同步把 localStorage 改成远端版本后，重新读取内存并重绘（页面开着时立即生效）。
  function reload() {
    const next = readLS();
    if (!next) return false;
    items = next;
    seeded = true;
    if (section && !section.hidden) renderPage();
    return true;
  }

  window.YanbanBotHub = { list, show, hide, showPage: show, openEditor, addFromBots, reload };
})();
