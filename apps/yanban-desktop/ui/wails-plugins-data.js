(() => {
 const api = async (path, body) => {
  const r = await fetch(path, {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)});
  const text = await r.text();
  let data = null; try { data = JSON.parse(text); } catch {}
  if (!r.ok) throw new Error((data && (data.error || data.reason)) || text.trim() || ('请求失败 ' + r.status));
  return data;
 };
 const el = (tag, text) => { const n = document.createElement(tag); if (text) n.textContent = text; return n; };

 // 专家 / 专家团
 const expertBox = document.getElementById('expertList');
 const teamBox = document.getElementById('teamList');
 const expertStatus = document.getElementById('expertStatus');
 async function loadExperts(query = '') {
  try {
   const data = await api('/migration/experts', {action: query ? 'search' : 'list', query});
   expertBox.replaceChildren(); teamBox.replaceChildren();
   for (const e of data.experts || []) {
    const li = el('li');
    const avatar = el('span', e.avatar_text || e.name.slice(0, 1));
    avatar.style.cssText = `display:inline-flex;width:34px;height:34px;align-items:center;justify-content:center;border:1px solid var(--yb-line);background:${e.avatar_color || '#e1ebf5'};margin-right:8px`;
    const title = el('strong', e.name);
    const meta = el('div', `${e.department} · 交付：${(e.deliverables || []).join('、')}${e.pinned ? ' · 已置顶' : ''}${e.use_count ? ` · 用过 ${e.use_count} 次` : ''}`);
    const intro = el('p', e.description);
    const pin = el('button', e.pinned ? '取消置顶' : '置顶'); pin.type = 'button';
    pin.addEventListener('click', async () => {
     try { await api('/migration/experts', {action: e.pinned ? 'unpin' : 'pin', id: e.id}); loadExperts(query); }
     catch (err) { expertStatus.textContent = '操作失败：' + err.message; } });
    const use = el('button', '派任务'); use.type = 'button';
    use.addEventListener('click', async () => {
     const input = prompt(`让「${e.name}」做什么？写清要交付的成果。`);
     if (!input) return;
     try {
      const r = await api('/migration/experts', {action:'run', id:e.id, input});
      expertStatus.textContent = r.status === 'ready_for_task'
       ? `任务已组装，等待总控执行。期望交付：${(r.task.expected_deliverables || []).join('、')}`
       : '任务状态：' + r.status;
      loadExperts(query);
     } catch (err) { expertStatus.textContent = '派任务失败：' + err.message; } });
    li.append(avatar, title, meta, intro, pin, use);
    expertBox.append(li);
   }
   const expertNames = {};
   for (const e of data.experts || []) expertNames[e.id] = e.name;
   for (const t of data.teams || []) {
    const li = el('li');
    li.append(el('strong', t.name), el('p', t.description || ''),
     el('div', '成员：' + (t.members || []).map(m => expertNames[m.expert_id] ? `${expertNames[m.expert_id]}（${m.role}）` : m.role).join('、')));
    const use = el('button', '派任务'); use.type = 'button';
    use.addEventListener('click', async () => {
     const input = prompt(`让「${t.name}」做什么？写清要交付的成果。`);
     if (!input) return;
     try {
      const r = await api('/migration/experts', {action:'run', team_id:t.id, input});
      expertStatus.textContent = r.status === 'ready_for_task' ? '专家团任务已组装，等待总控按分工执行。' : '任务状态：' + r.status;
     } catch (err) { expertStatus.textContent = '派任务失败：' + err.message; } });
    li.append(use);
    teamBox.append(li);
   }
   if (!expertBox.children.length) expertStatus.textContent = '没有符合的专家。';
  } catch (err) { expertStatus.textContent = '专家目录读取失败：' + err.message; }
 }
 const searchForm = document.getElementById('expertSearch');
 if (searchForm) searchForm.addEventListener('submit', ev => {
  ev.preventDefault(); loadExperts(document.getElementById('expertQuery').value.trim()); });
 if (expertBox) loadExperts();

 // 连接器
 const connBox = document.getElementById('connectorList');
 const connStatus = document.getElementById('connectorStatus');
 async function loadConnectors() {
  try {
   const data = await api('/migration/connectors', {action:'list'});
   connBox.replaceChildren();
   for (const c of data.connectors || []) {
    const soon = c.availability !== 'available';
    const li = el('li');
    const name = el('span', c.name); name.className = 'cn-name';
    const head = el('div'); head.append(name);
    if (soon) { const badge = el('span', '即将推出'); badge.className = 'cn-soon'; head.append(badge); }
    const desc = el('div', c.description || ''); desc.className = 'cn-desc';
    const hasSaved = Object.values(c.values || {}).some(v => String(v).trim() !== '');
    const meta = el('div', soon
     ? `即将推出 · ${hasSaved ? '已保存配置' : '未配置'}`
     : `${c.configured ? '已配置' : '未配置'} · ${c.enabled ? '已启用' : '未启用'}`);
    meta.className = 'cn-meta';
    li.append(head, desc, meta);
    if (c.availability_note) { const note = el('div', c.availability_note); note.className = 'cn-meta'; li.append(note); }
    const actions = el('div'); actions.className = 'cn-actions';
    const config = el('button', '配置'); config.type = 'button';
    const form = el('form'); form.hidden = true;
    const inputs = {};
    for (const f of c.fields || []) {
     const label = el('label', f.label + (f.required ? '（必填）' : ''));
     const input = document.createElement(f.type === 'select' ? 'select' : 'input');
     if (f.type === 'select') { const blank = el('option', '请选择'); blank.value = ''; input.append(blank); for (const o of f.options || []) {
      const opt = el('option', o); opt.value = o; input.append(opt); } }
     else { input.type = f.secret ? 'password' : (f.type === 'email' ? 'email' : 'text');
      // 即将推出期间后端拒收密钥：直接禁用，不让用户白填
      // （腾讯文档 OAuth client_secret/access_token 后端放行保存除外）。
      const collectable = !soon || (c.id === 'tencent-docs' && (f.key === 'client_secret' || f.key === 'access_token'));
      if (f.secret && !collectable) { input.disabled = true; input.placeholder = '即将推出，暂不收集'; }
      else input.placeholder = f.secret && c.secrets && c.secrets[f.key] && c.secrets[f.key].set
       ? '已设置 ' + c.secrets[f.key].mask + '，留空不改' : (f.placeholder || ''); }
     if (f.secret) input.dataset.cnSecret = '1';
     if (!f.secret && c.values && c.values[f.key]) input.value = c.values[f.key];
     inputs[f.key] = input;
     label.append(input);
     if (f.help) label.append(el('small', f.help));
     form.append(label);
    }
    const save = el('button', '保存配置'); save.type = 'submit';
    form.append(save);
    const saveConfig = async () => {
     const values = {};
     for (const [k, input] of Object.entries(inputs)) {
      if (input.disabled) continue;
      const v = input.value.trim();
      // 密钥留空=不改已存密钥，绝不发空串（后端空串=清除）。
      if (input.dataset.cnSecret && v === '') continue;
      values[k] = v;
     }
     await api('/migration/connectors', {action:'configure', id:c.id, values});
    };
    form.addEventListener('submit', async ev => {
     ev.preventDefault();
     try { await saveConfig();
      connStatus.textContent = soon
       ? `已保存「${c.name}」配置；该连接器即将推出，接通后可启用`
       : `「${c.name}」配置已保存`; loadConnectors(); }
     catch (err) { connStatus.textContent = '保存失败：' + err.message; } });
    // 点卡片直接进配置（点表单/按钮不重复触发）。
    li.addEventListener('click', ev => {
     if (ev.target.closest('form,button')) return;
     form.hidden = false;
     const first = form.querySelector('input:not([disabled]),select');
     if (first) first.focus();
    });
    config.addEventListener('click', () => { form.hidden = !form.hidden; });
    actions.append(config);
    if (!soon) {
     const toggle = el('button', c.enabled ? '停用' : '启用'); toggle.type = 'button';
     if (!c.enabled && !c.configured) { toggle.disabled = true; toggle.title = '先点「配置」填完必填项并保存，才能启用'; }
     toggle.addEventListener('click', async () => {
      try { await api('/migration/connectors', {action:'toggle', id:c.id}); loadConnectors(); }
      catch (err) { connStatus.textContent = '操作失败：' + err.message; } });
     actions.append(toggle);
    }
    if (c.auth_type === 'oauth') {
     const auth = el('button', '去授权'); auth.type = 'button';
     auth.addEventListener('click', async () => {
      try {
       await saveConfig(); // 先存刚填的 Client ID/AppID，授权跳转才用得上
       const r = await api('/migration/connectors', {action:'authorize', id:c.id});
       if (r.authorize_url) {
        connStatus.textContent = '已打开授权页' + (r.note ? '；' + r.note : '');
        window.open(r.authorize_url, '_blank');
       }
      } catch (err) { connStatus.textContent = '还不能授权：' + err.message; form.hidden = false; } });
     actions.append(auth);
    }
    if (c.id === 'rea-reverse') {
     // REA 真检测/真握手：结果逐项列出，缺什么给中文安装引导，不装已连接。
     const reaOut = el('div'); reaOut.className = 'cn-meta'; reaOut.setAttribute('role', 'status');
     const detect = el('button', '检测工具'); detect.type = 'button';
     detect.addEventListener('click', async () => {
      detect.disabled = true; reaOut.textContent = '正在检测本机逆向工具…';
      try {
       const r = await api('/migration/rea', {action:'detect'});
       reaOut.replaceChildren(el('div', `REA ${r.version} · ${r.note}`));
       for (const t of r.tools || []) {
        reaOut.append(el('div', `${t.detected ? '已检测到' : '未检测到'}：${t.name}${t.version ? '（' + t.version + '）' : ''}${t.required ? ' · 必需' : ' · 按目标选装'}`));
        if (!t.detected) reaOut.append(el('div', '安装引导：' + t.hint + '（来源：' + t.source + '）'));
       }
      } catch (err) { reaOut.textContent = '检测失败：' + err.message; }
      finally { detect.disabled = false; } });
     const probe = el('button', '验证 MCP 连接'); probe.type = 'button';
     probe.addEventListener('click', async () => {
      probe.disabled = true;
      reaOut.textContent = '正在启动 REA MCP 并握手（首次运行要下载 rea-agents 包，可能要一两分钟）…';
      try {
       const r = await api('/migration/rea', {action:'mcp-probe'});
       reaOut.textContent = r.ok
        ? `MCP 已真接通：${r.server} ${r.version}，共 ${r.tool_count} 个工具（如 ${(r.sample_tools || []).slice(0, 5).join('、')}）。${r.note}`
        : 'MCP 未接通：' + (r.note || '握手未完成');
      } catch (err) { reaOut.textContent = 'MCP 验证失败：' + err.message; }
      finally { probe.disabled = false; } });
     actions.append(detect, probe);
     li.append(actions, reaOut, form);
    } else {
     li.append(actions, form);
    }
    connBox.append(li);
   }
  } catch (err) { connStatus.textContent = '连接器读取失败：' + err.message; }
 }
 if (connBox) loadConnectors();
 // 已安装技能（与「发现技能」分开显示；为空时明说下一步）
 const installedBox = document.getElementById('installedSkillList');
 const installedStatus = document.getElementById('installedSkillStatus');
 async function loadInstalledSkills() {
  if (!installedBox) return;
  try {
   const r = await fetch('/migration/skills/installed', {cache:'no-store'});
   if (!r.ok) throw new Error('请求失败 ' + r.status);
   const list = await r.json();
   installedBox.replaceChildren();
   if (!list.length) {
    installedStatus.textContent = '还没有已安装技能。在下面「发现技能」里搜索并安装，装好后到「对话」里选用。';
    return;
   }
   installedStatus.textContent = '共 ' + list.length + ' 个已安装技能，在「对话」里选用。';
   for (const s of list) installedBox.append(el('li', s.ID + ' · 来源 ' + s.Source));
  } catch (err) { installedStatus.textContent = '已安装技能读取失败：' + err.message; }
 }
 loadInstalledSkills();
 // 内置 REA 技能：一键装进技能库，装好刷新已安装列表（对话里选用）。
 const reaSkillBtn = document.getElementById('reaSkillInstall');
 const reaSkillStatus = document.getElementById('reaSkillStatus');
 if (reaSkillBtn) reaSkillBtn.addEventListener('click', async () => {
  reaSkillBtn.disabled = true;
  reaSkillStatus.textContent = '正在安装…';
  try {
   const r = await api('/migration/rea', {action:'skill-install'});
   reaSkillStatus.textContent = (r.already_installed ? '已安装过。' : '已安装。') + r.note;
   loadInstalledSkills();
  } catch (err) { reaSkillStatus.textContent = '安装失败：' + err.message; }
  finally { reaSkillBtn.disabled = false; }
 });
})();
