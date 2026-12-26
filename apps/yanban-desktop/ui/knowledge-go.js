// 知识库页（Go/Wails 版，重做 2026-12-26）：旧版 kn 样式为底
// （980px 居中、圆角卡片、chips、工具栏、空状态、弹窗），接真后端
// POST /migration/knowledge（wails_knowledge.go）：
// PDF/文本多文件导入（可选分类/标签、拖放、按路径）、分类与标签筛选、
// 关键词+实体关系混合检索（via 标明召回来源）、原文引用打开/复制/收藏、
// 长期记忆条目（添加去重合并、搜索召回）、实体图邻居、立即整理。
// 诚实标注：实体为规则抽取、提问只返回引用不调模型、语义检索未接入。
(() => {
 'use strict';
 if (window.YanbanKnowledgeGo) return;

 const style = document.createElement('style');
 style.textContent = `
  .kgo{width:min(980px,calc(100% - 48px));margin:0 auto;padding:32px 0 80px;
    color:var(--ink,#2c3a4d);font:14px/1.65 var(--font-sans,system-ui,"Microsoft YaHei",sans-serif)}
  .kgo *{box-sizing:border-box}
  .kgo-head{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
  .kgo-head h1{font-size:28px;font-weight:500;letter-spacing:.2px;margin:0 auto 0 0}
  .kgo-sub{width:100%;font-size:13px;color:var(--sub,#5b6b82);margin-top:2px}
  .kgo-btn{height:32px;padding:0 13px;border:1px solid transparent;border-radius:8px;
    background:var(--hover,#eef3fa);color:var(--ink,#2c3a4d);font:inherit;font-size:13px;
    font-weight:500;white-space:nowrap;cursor:pointer}
  .kgo-btn:hover{background:var(--sel,#dfeaf7)}
  .kgo-btn.primary{background:var(--primary,#171717);color:var(--on-primary,#fafafa)}
  .kgo-btn.primary:hover{background:var(--primary-hover,#2a2a2a)}
  .kgo-btn.danger{color:var(--danger,#b42318)}
  .kgo-btn:disabled{opacity:.55;cursor:default}
  .kgo-chips{display:flex;gap:8px;flex-wrap:wrap;margin-top:16px}
  .kgo-chip{display:inline-flex;align-items:center;gap:6px;padding:6px 11px;border-radius:999px;
    background:var(--hover,#eef3fa);color:var(--sub,#5b6b82);font-size:12.5px;border:1px solid transparent}
  .kgo-chip b{color:var(--ink,#2c3a4d);font-weight:600}
  .kgo-chip .dot{width:7px;height:7px;border-radius:50%;background:#14c38e}
  .kgo-chip.warn .dot{background:#b45309}
  button.kgo-chip{cursor:pointer;font:inherit;font-size:12.5px}
  button.kgo-chip.on{background:var(--primary,#171717);color:var(--on-primary,#fafafa)}
  button.kgo-chip.on b{color:inherit}
  .kgo-toolbar{display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:18px}
  .kgo-search{flex:1;min-width:220px;height:38px;border:1px solid var(--border,#d8e2ef);
    border-radius:10px;background:var(--card,#fff);display:flex;align-items:center;gap:8px;
    padding:0 12px;color:var(--ph,#8fa3b8)}
  .kgo-search:focus-within{border-color:var(--border-strong,#bccfe6);box-shadow:0 0 0 3px var(--hover,#eef3fa)}
  .kgo-search input{border:none;outline:none;background:transparent;flex:1;min-width:0;
    font:inherit;font-size:14px;color:var(--ink,#2c3a4d)}
  .kgo select,.kgo input[type="text"],.kgo textarea{border:1px solid var(--border,#d8e2ef);
    border-radius:9px;background:var(--card,#fff);color:var(--ink,#2c3a4d);font:inherit;
    font-size:13.5px;padding:8px 10px;outline:none}
  .kgo select:focus,.kgo input[type="text"]:focus,.kgo textarea:focus{
    border-color:var(--border-strong,#bccfe6);box-shadow:0 0 0 3px var(--hover,#eef3fa)}
  .kgo-import{display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:12px;
    padding:12px 14px;border:1px dashed var(--border,#d8e2ef);border-radius:12px;
    background:var(--card,#fff);font-size:12.5px;color:var(--sub,#5b6b82)}
  .kgo-import.drag{border-color:#2f7fe0;background:var(--hover,#eef3fa)}
  .kgo-import input[type="text"]{flex:1;min-width:180px}
  .kgo-status{font-size:13px;color:var(--sub,#5b6b82);margin:12px 0 0;min-height:20px}
  .kgo-status.err{color:var(--danger,#b42318)}
  .kgo-sec{font-size:15px;font-weight:600;margin:24px 0 10px;display:flex;align-items:center;gap:10px}
  .kgo-sec .sp{margin-left:auto}
  .kgo-list{display:flex;flex-direction:column;gap:8px}
  .kgo-item{display:flex;gap:12px;align-items:flex-start;padding:13px 14px;
    border:1px solid var(--border,#d8e2ef);border-radius:12px;background:var(--card,#fff)}
  .kgo-item.sel{border-color:var(--border-strong,#bccfe6);background:var(--hover,#eef3fa)}
  .kgo-main{flex:1;min-width:0}
  .kgo-title{font-size:14px;font-weight:600;word-break:break-all}
  .kgo-kind{display:inline-block;margin-left:8px;padding:2px 7px;border-radius:999px;
    background:var(--hover,#eef3fa);color:var(--sub,#5b6b82);font-size:11px;font-weight:500;vertical-align:2px}
  .kgo-kind.fail{background:var(--danger-bg,#fdecea);color:var(--danger,#b42318)}
  .kgo-kind.via{background:#e6f4ea;color:#137333}
  .kgo-meta{margin-top:5px;font-size:12px;color:var(--sub,#5b6b82);word-break:break-all}
  .kgo-snippet{margin-top:6px;font-size:12.5px;line-height:1.65;color:var(--icon2,#44546a)}
  .kgo-snippet mark{background:#fff1a8;color:inherit;border-radius:2px;padding:0 1px}
  .kgo-fail{color:var(--danger,#b42318);font-size:13px;margin-top:4px}
  .kgo-warn{color:#b45309;font-size:12.5px;margin-top:4px}
  .kgo-actions{display:flex;gap:6px;flex-wrap:wrap;align-items:center}
  .kgo-actions .kgo-btn{height:30px;padding:0 11px;font-size:12.5px}
  .kgo-ent{display:flex;gap:6px;flex-wrap:wrap;margin-top:8px}
  .kgo-ent button{padding:3px 9px;border-radius:999px;border:1px solid var(--border,#d8e2ef);
    background:var(--card,#fff);color:var(--sub,#5b6b82);font:inherit;font-size:12px;cursor:pointer}
  .kgo-ent button:hover{background:var(--hover,#eef3fa);color:var(--ink,#2c3a4d)}
  .kgo-empty-box{padding:44px 20px;text-align:center;border:1px dashed var(--border,#d8e2ef);border-radius:14px}
  .kgo-empty-box h3{font-size:15px;font-weight:600;margin:0}
  .kgo-empty-box p{margin:8px auto 16px;max-width:460px;font-size:13px;line-height:1.7;color:var(--sub,#5b6b82)}
  .kgo-empty{padding:28px 0;text-align:center;font-size:13.5px;color:var(--sub,#5b6b82)}
  .kgo-cite{margin-top:14px;padding:16px;border:1px solid var(--border-strong,#bccfe6);
    border-radius:12px;background:var(--card,#fff)}
  .kgo-cite pre{white-space:pre-wrap;overflow-wrap:anywhere;margin:10px 0;
    font:13.5px/1.75 inherit;border-top:1px solid var(--border,#d8e2ef);padding-top:12px}
  .kgo-overlay{position:fixed;inset:0;background:rgba(15,23,42,.45);display:none;
    align-items:center;justify-content:center;z-index:125;padding:20px}
  .kgo-overlay.open{display:flex}
  .kgo-modal{position:relative;width:min(620px,100%);max-height:calc(100dvh - 48px);
    overflow-y:auto;background:var(--card,#fff);border-radius:16px;
    box-shadow:0 24px 64px rgba(0,0,0,.28);padding:22px;color:var(--ink,#2c3a4d)}
  .kgo-modal h2{font-size:17px;font-weight:600;margin:0;padding-right:36px}
  .kgo-modal-x{position:absolute;top:14px;right:14px;width:30px;height:30px;border:none;
    border-radius:8px;display:inline-flex;align-items:center;justify-content:center;
    color:var(--sub,#5b6b82);background:transparent;cursor:pointer;font-size:16px}
  .kgo-field{margin-top:14px}
  .kgo-field label{display:block;font-size:12.5px;color:var(--sub,#5b6b82);margin-bottom:6px}
  .kgo-field input,.kgo-field textarea,.kgo-field select{width:100%}
  .kgo-field textarea{min-height:110px;resize:vertical;line-height:1.6}
  .kgo-modal-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:20px}
  .kgo-graph{font-size:13px;line-height:2;color:var(--sub,#5b6b82)}
  .kgo-graph b{color:var(--ink,#2c3a4d)}
 `;
 document.head.append(style);

 const api = async body => {
  let r;
  try {
   r = await fetch('/migration/knowledge', {
    method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body),
   });
  } catch (e) { throw new Error('连不上知识库后端：' + e.message); }
  const text = await r.text();
  let data = null;
  try { data = JSON.parse(text); } catch (_) {}
  if (!r.ok) {
   const err = new Error((data && data.error) || text.trim() ||
    (r.status === 404 ? '知识库后端未接入（/migration/knowledge 返回 404）' : '请求失败 ' + r.status));
   err.code = data && data.code; err.document = data && data.document;
   throw err;
  }
  return data;
 };

 const el = (tag, cls, text) => {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text != null) n.textContent = text;
  return n;
 };
 const btn = (label, cls, fn) => {
  const b = el('button', 'kgo-btn' + (cls ? ' ' + cls : ''), label);
  b.type = 'button';
  if (fn) b.addEventListener('click', fn);
  return b;
 };
 const citeLoc = h => h.page > 0
  ? `第 ${h.page} 页 · 第 ${h.chunk_index + 1} 块` : `第 ${h.chunk_index + 1} 块`;
 const fmtSize = n => n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB'
  : n >= 1024 ? (n / 1024).toFixed(0) + ' KB' : n + ' B';
 const fmtTime = ms => ms ? new Date(ms).toLocaleString('zh-CN') : '';

 function highlight(parent, text, terms) {
  const clean = [...new Set((terms || []).filter(t => t && t.length >= 2))]
   .sort((a, b) => b.length - a.length);
  if (!clean.length) { parent.textContent = text; return; }
  const lower = text.toLowerCase();
  let i = 0;
  while (i < text.length) {
   let best = null, bestAt = -1;
   for (const t of clean) {
    const at = lower.indexOf(t.toLowerCase(), i);
    if (at >= 0 && (bestAt < 0 || at < bestAt)) { best = t; bestAt = at; }
   }
   if (bestAt < 0) { parent.append(document.createTextNode(text.slice(i))); break; }
   if (bestAt > i) parent.append(document.createTextNode(text.slice(i, bestAt)));
   parent.append(el('mark', null, text.slice(bestAt, bestAt + best.length)));
   i = bestAt + best.length;
  }
 }

 function build(root) {
  root.classList.add('kgo');
  root.replaceChildren();
  const state = {category: '', tag: '', overview: null, docs: [], memories: [], query: ''};

  // 头部（旧版 kn-head）
  const head = el('div', 'kgo-head');
  head.append(el('h1', null, '知识库'));
  const fileInput = document.createElement('input');
  fileInput.type = 'file'; fileInput.multiple = true; fileInput.hidden = true;
  fileInput.accept = '.pdf,.txt,.md,.markdown';
  head.append(
   btn('上传文档', 'primary', () => fileInput.click()),
   btn('添加条目', '', () => openMemoryModal()),
   btn('新建分类', '', () => openCategoryModal()),
   el('div', 'kgo-sub',
    '把论文和资料收进来，按关键词与实体关系找相近内容并标明出处；提问只返回原文引用、不会调用模型作答。资料只存在本机。'));
  root.append(head, fileInput);

  const chips = el('div', 'kgo-chips');
  root.append(chips);

  // 搜索工具栏
  const toolbar = el('div', 'kgo-toolbar');
  const searchLabel = el('label', 'kgo-search');
  searchLabel.innerHTML = '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg>';
  const query = document.createElement('input');
  query.type = 'text'; query.placeholder = '搜索知识库，结果会标明出处';
  query.autocomplete = 'off'; query.setAttribute('aria-label', '搜索知识库');
  searchLabel.append(query);
  const modeSel = document.createElement('select');
  modeSel.title = '混合检索会沿实体关系扩展；仅关键词只认字面';
  modeSel.innerHTML = '<option value="hybrid">混合检索</option><option value="keyword">仅关键词</option>';
  const searchBtn = btn('搜索', 'primary');
  const askBtn = btn('提问（检索引用）', '');
  toolbar.append(searchLabel, modeSel, searchBtn, askBtn);
  root.append(toolbar);

  // 分类 / 标签筛选
  const catRow = el('div', 'kgo-chips');
  const tagRow = el('div', 'kgo-chips');
  root.append(catRow, tagRow);

  // 导入条：分类/标签 + 拖放 + 按路径
  const importBar = el('div', 'kgo-import');
  const importCat = document.createElement('select');
  const importTags = document.createElement('input');
  importTags.type = 'text'; importTags.placeholder = '导入标签，逗号分隔（可空）';
  const pathInput = document.createElement('input');
  pathInput.type = 'text'; pathInput.placeholder = '或填写本机路径，如 D:\\论文\\地下水氟.pdf';
  const pathBtn = btn('按路径导入', '');
  importBar.append(el('span', null, '导入到'), importCat, importTags,
   el('span', null, '也可把 PDF 拖到本页'), pathInput, pathBtn);
  root.append(importBar);

  const status = el('p', 'kgo-status');
  status.setAttribute('role', 'status');
  root.append(status);
  const setStatus = (msg, isErr) => {
   status.textContent = msg || '';
   status.classList.toggle('err', !!isErr);
  };

  const resultSec = el('div', 'kgo-sec', '检索结果');
  resultSec.hidden = true;
  const results = el('div', 'kgo-list');
  const citeBox = el('div', 'kgo-cite');
  citeBox.hidden = true;
  root.append(resultSec, results, citeBox);

  const docSec = el('div', 'kgo-sec');
  docSec.append(el('span', null, '已导入文档'));
  const organizeBtn = btn('立即整理', '');
  organizeBtn.classList.add('sp');
  docSec.append(organizeBtn);
  const docList = el('div', 'kgo-list');
  root.append(docSec, docList);

  const memSec = el('div', 'kgo-sec', '长期记忆');
  const memList = el('div', 'kgo-list');
  root.append(memSec, memList);

  const entSec = el('div', 'kgo-sec', '实体与关系');
  const entBox = el('div');
  root.append(entSec, entBox);

  // 弹窗（旧版 kn-modal）
  const overlay = el('div', 'kgo-overlay');
  const modal = el('div', 'kgo-modal');
  modal.setAttribute('role', 'dialog'); modal.setAttribute('aria-modal', 'true');
  const modalX = el('button', 'kgo-modal-x', '×');
  modalX.type = 'button'; modalX.title = '取消';
  const modalTitle = el('h2');
  const modalBody = el('div');
  modal.append(modalX, modalTitle, modalBody);
  overlay.append(modal);
  document.body.append(overlay);
  const closeModal = () => overlay.classList.remove('open');
  modalX.addEventListener('click', closeModal);
  overlay.addEventListener('click', e => { if (e.target === overlay) closeModal(); });
  document.addEventListener('keydown', e => {
   if (e.key === 'Escape' && overlay.classList.contains('open')) closeModal();
  });
  function openModal(title, fields, saveLabel, onSave) {
   modalTitle.textContent = title;
   modalBody.replaceChildren();
   const inputs = {};
   for (const f of fields) {
    const wrap = el('div', 'kgo-field');
    wrap.append(el('label', null, f.label));
    let input;
    if (f.type === 'textarea') input = document.createElement('textarea');
    else if (f.type === 'select') {
     input = document.createElement('select');
     for (const [v, label] of f.options) {
      const o = el('option', null, label); o.value = v; input.append(o);
     }
    } else { input = document.createElement('input'); input.type = 'text'; }
    input.value = f.value || '';
    if (f.placeholder) input.placeholder = f.placeholder;
    inputs[f.key] = input;
    wrap.append(input);
    modalBody.append(wrap);
   }
   const actions = el('div', 'kgo-modal-actions');
   actions.append(btn('取消', '', closeModal),
    btn(saveLabel, 'primary', async () => {
     const values = {};
     for (const k in inputs) values[k] = inputs[k].value.trim();
     try { await onSave(values); closeModal(); }
     catch (e) { setStatus(e.message, true); }
    }));
   modalBody.append(actions);
   overlay.classList.add('open');
   const first = modalBody.querySelector('input,textarea,select');
   if (first) first.focus();
  }
  function openMemoryModal(prefill) {
   openModal('添加长期记忆条目', [
    {key: 'text', label: '内容', type: 'textarea', value: prefill || '',
     placeholder: '写入要长期保留的知识或约定；与已有条目高度相似时会自动合并'},
    {key: 'scope', label: '层级', type: 'select',
     options: [['user', '用户级（所有对话可用）'], ['project', '项目级']]},
    {key: 'tags', label: '标签（逗号分隔，可空）', placeholder: '如：地下水氟, 实验'},
   ], '保存', async v => {
    if (!v.text) throw new Error('先填写记忆内容。');
    const r = await api({action: 'memory_add', text: v.text, scope: v.scope,
     tags: splitTags(v.tags)});
    setStatus(r.merged ? '已与已有记忆合并更新（不重复堆条目）。' : '记忆条目已保存，可以搜索到了。');
    await loadAll();
   });
  }
  function openCategoryModal() {
   openModal('新建分类', [
    {key: 'name', label: '分类名', placeholder: '如：竞赛资料'},
   ], '创建', async v => {
    if (!v.name) throw new Error('先填写分类名。');
    await api({action: 'category_create', name: v.name});
    setStatus(`分类「${v.name}」已创建，导入时可选、文档上可改。`);
    await loadAll();
   });
  }
  const splitTags = s => (s || '').split(/[,，、]/).map(x => x.trim()).filter(Boolean);

  function renderChips() {
   const ov = state.overview;
   chips.replaceChildren();
   if (!ov) return;
   const chip = (label, value, warn) => {
    const c = el('span', 'kgo-chip' + (warn ? ' warn' : ''));
    if (warn != null) c.append(el('span', 'dot'));
    c.append(document.createTextNode(label + ' '), el('b', null, String(value)));
    return c;
   };
   chips.append(
    chip('已收录', ov.ready + ' 份'), chip('文本块', ov.chunks),
    chip('记忆', ov.memories + ' 条'),
    chip('实体', ov.entities + ' · 关系 ' + ov.relations),
    chip('检索', '关键词 + 实体关系', true));
   if (ov.failed) chips.append(chip('导入失败', ov.failed + ' 份'));
  }

  function renderFilters() {
   const ov = state.overview;
   catRow.replaceChildren(); tagRow.replaceChildren();
   if (!ov) return;
   const mk = (label, value, count) => {
    const b = el('button', 'kgo-chip' + (state.category === value ? ' on' : ''));
    b.type = 'button';
    b.append(document.createTextNode(label + ' '), el('b', null, String(count)));
    b.addEventListener('click', () => { state.category = value; loadDocs(); renderFilters(); });
    return b;
   };
   catRow.append(mk('全部', '', ov.documents));
   for (const c of ov.categories) {
    const value = c.id || 'none';
    const b = mk(c.name, value, c.documents);
    if (c.id) {
     b.title = '右键改名/删除分类';
     b.addEventListener('contextmenu', async e => {
      e.preventDefault();
      const choice = prompt(`分类「${c.name}」：输入新名改名，输入「删除」删除（文档回未分类）`, c.name);
      if (choice == null || choice.trim() === c.name) return;
      try {
       if (choice.trim() === '删除') await api({action: 'category_delete', id: c.id});
       else await api({action: 'category_rename', id: c.id, name: choice.trim()});
       if (state.category === c.id) state.category = '';
       await loadAll();
      } catch (err) { setStatus(err.message, true); }
     });
    }
    catRow.append(b);
   }
   for (const t of ov.tags || []) {
    const b = el('button', 'kgo-chip' + (state.tag === t.name ? ' on' : ''));
    b.type = 'button';
    b.append(document.createTextNode('#' + t.name + ' '), el('b', null, String(t.count)));
    b.addEventListener('click', () => {
     state.tag = state.tag === t.name ? '' : t.name;
     loadDocs(); renderFilters();
    });
    tagRow.append(b);
   }
   // 导入分类下拉
   const prev = importCat.value;
   importCat.replaceChildren();
   const auto = el('option', null, '自动分类'); auto.value = '__auto__';
   const none = el('option', null, '未分类'); none.value = 'none';
   importCat.append(auto, none);
   for (const c of ov.categories) {
    if (!c.id) continue;
    const o = el('option', null, c.name); o.value = c.id; importCat.append(o);
   }
   if ([...importCat.options].some(o => o.value === prev)) importCat.value = prev;
  }

  async function openChunk(chunkId, li) {
   try {
    const r = await api({action: 'chunk', chunk_id: chunkId});
    for (const n of results.children) n.classList.remove('sel');
    if (li) li.classList.add('sel');
    citeBox.replaceChildren();
    citeBox.append(el('div', 'kgo-title', r.citation));
    citeBox.append(el('div', 'kgo-meta',
     (r.category_name ? '分类：' + r.category_name + ' · ' : '') + '原文块全文：'));
    citeBox.append(el('pre', null, r.text));
    if ((r.entities || []).length) citeBox.append(entityRow(r.entities));
    const acts = el('div', 'kgo-actions');
    if (r.prev_chunk_id) acts.append(btn('上一块', '', () => openChunk(r.prev_chunk_id, li)));
    if (r.next_chunk_id) acts.append(btn('下一块', '', () => openChunk(r.next_chunk_id, li)));
    acts.append(btn('复制引用', '', async () => {
     try {
      await navigator.clipboard.writeText(r.citation + '\n' + r.text);
      setStatus('引用已复制：' + r.citation);
     } catch (_) { setStatus('复制失败，浏览器未给剪贴板权限。', true); }
    }));
    acts.append(btn('收藏为记忆', '', async () => {
     try {
      const m = await api({action: 'memory_add', text: r.text, chunk_id: chunkId});
      setStatus(m.merged ? '已与已有记忆合并。' : '已收藏为长期记忆，来源 ' + r.citation);
      await loadMemories(); await loadOverview();
     } catch (e) { setStatus('收藏失败：' + e.message, true); }
    }));
    acts.append(btn('关闭', '', () => { citeBox.hidden = true; }));
    citeBox.append(acts);
    if ((r.related || []).length) {
     citeBox.append(el('div', 'kgo-sec', '相关原文（共享实体）'));
     const rel = el('div', 'kgo-list');
     for (const h of r.related) rel.append(hitItem(h, false));
     citeBox.append(rel);
    }
    citeBox.hidden = false;
    citeBox.scrollIntoView({block: 'nearest'});
   } catch (e) { setStatus('打开原文失败：' + e.message, true); }
  }

  function entityRow(entities) {
   const row = el('div', 'kgo-ent');
   for (const name of entities) {
    const b = el('button', null, name);
    b.type = 'button'; b.title = '按此实体搜索并看关系';
    b.addEventListener('click', () => { query.value = name; doSearch(); showGraph(name); });
    row.append(b);
   }
   return row;
  }

  function hitItem(h, numbered) {
   const li = el('div', 'kgo-item');
   const main = el('div', 'kgo-main');
   const title = el('div', 'kgo-title',
    (numbered != null ? `[${numbered + 1}] ` : '') + `《${h.doc_name}》`);
   if (h.via) title.append(el('span', 'kgo-kind via', h.via));
   main.append(title);
   main.append(el('div', 'kgo-meta',
    `${citeLoc(h)} · 相关度 ${h.score}` +
    (h.category_name ? ' · ' + h.category_name : '') +
    ((h.tags || []).length ? ' · #' + h.tags.join(' #') : '')));
   const snip = el('div', 'kgo-snippet');
   highlight(snip, h.snippet, h.matched_terms && h.matched_terms.length
    ? h.matched_terms : [state.query]);
   main.append(snip);
   if ((h.entities || []).length) main.append(entityRow(h.entities.slice(0, 6)));
   li.append(main);
   const acts = el('div', 'kgo-actions');
   acts.append(btn('打开原文', '', () => openChunk(h.chunk_id, li)));
   li.append(acts);
   return li;
  }

  function renderHits(hits, memories, title) {
   resultSec.hidden = false;
   resultSec.textContent = title;
   results.replaceChildren();
   if (!hits.length && !(memories || []).length) {
    results.append(el('div', 'kgo-empty', '没有命中。换个关键词，或先导入相关文档。'));
    return;
   }
   hits.forEach((h, i) => results.append(hitItem(h, i)));
   for (const m of memories || []) {
    const li = el('div', 'kgo-item');
    const main = el('div', 'kgo-main');
    const t = el('div', 'kgo-title', '长期记忆');
    t.append(el('span', 'kgo-kind', m.scope === 'project' ? '项目级' : '用户级'));
    main.append(t, el('div', 'kgo-snippet', m.text),
     el('div', 'kgo-meta', '来源：' + (m.source || '手动添加')));
    li.append(main);
    results.append(li);
   }
  }

  async function doSearch() {
   const q = query.value.trim();
   if (!q) { setStatus('先输入搜索词。', true); return; }
   state.query = q;
   try {
    const r = await api({action: 'search', query: q, limit: 20, mode: modeSel.value,
     category_id: state.category || undefined, tag: state.tag || undefined});
    renderHits(r.hits, r.memories,
     `检索结果（${r.hits.length} 条${r.mode === 'hybrid' ? '，含实体关系扩展' : ''}）`);
    setStatus(`搜索「${q}」命中 ${r.hits.length} 条原文` +
     ((r.memories || []).length ? `、${r.memories.length} 条记忆。` : '。'));
   } catch (e) { setStatus('搜索失败：' + e.message, true); }
  }
  searchBtn.addEventListener('click', doSearch);
  query.addEventListener('keydown', e => { if (e.key === 'Enter') doSearch(); });
  askBtn.addEventListener('click', async () => {
   const q = query.value.trim();
   if (!q) { setStatus('先输入问题。', true); return; }
   state.query = q;
   try {
    const r = await api({action: 'ask', question: q, limit: 5, mode: modeSel.value,
     category_id: state.category || undefined, tag: state.tag || undefined});
    renderHits(r.citations, r.memories, `原文引用（${r.citations.length} 条）`);
    setStatus(r.note);
   } catch (e) { setStatus('提问失败：' + e.message, true); }
  });

  function docItem(d) {
   const li = el('div', 'kgo-item');
   const main = el('div', 'kgo-main');
   const title = el('div', 'kgo-title', d.name);
   title.append(el('span', 'kgo-kind' + (d.status === 'failed' ? ' fail' : ''),
    d.status === 'failed' ? '导入失败' : (d.kind === 'pdf' ? 'PDF' : '文本')));
   const catName = categoryName(d.category_id);
   if (catName) title.append(el('span', 'kgo-kind', catName));
   main.append(title);
   if (d.status === 'ready') {
    main.append(el('div', 'kgo-meta',
     `${d.kind === 'pdf' ? d.pages + ' 页 · ' : ''}${d.chunk_count} 块 · ${d.chars} 字 · ` +
     `${fmtSize(d.size_bytes)} · 可检索 · ${fmtTime(d.created_at_ms)}` +
     ((d.tags || []).length ? ' · #' + d.tags.join(' #') : '')));
    if (d.summary) main.append(el('div', 'kgo-snippet', d.summary));
    for (const wn of d.warnings || []) main.append(el('div', 'kgo-warn', '注意：' + wn));
    if ((d.entities || []).length) main.append(entityRow(d.entities.slice(0, 8)));
   } else {
    main.append(el('div', 'kgo-meta', `${fmtSize(d.size_bytes)} · 不可检索`));
    main.append(el('div', 'kgo-fail', '失败原因：' + (d.error || '未知')));
   }
   li.append(main);
   const acts = el('div', 'kgo-actions');
   if (d.status === 'ready') {
    acts.append(btn('查看原文块', '', () => showDocument(d)));
    const sel = document.createElement('select');
    sel.title = '改分类';
    const none = el('option', null, '未分类'); none.value = 'none'; sel.append(none);
    for (const c of (state.overview ? state.overview.categories : [])) {
     if (!c.id) continue;
     const o = el('option', null, c.name); o.value = c.id; sel.append(o);
    }
    sel.value = d.category_id || 'none';
    sel.addEventListener('change', async () => {
     try {
      await api({action: 'update_doc', id: d.id, category_id: sel.value});
      setStatus(`「${d.name}」已移到${sel.value === 'none' ? '未分类' : '「' + categoryName(sel.value) + '」'}。`);
      await loadAll();
     } catch (e) { setStatus('改分类失败：' + e.message, true); }
    });
    acts.append(sel);
    acts.append(btn('标签', '', () => openModal('编辑标签', [
     {key: 'tags', label: '标签（逗号分隔，清空则移除）', value: (d.tags || []).join(', ')},
    ], '保存', async v => {
     await api({action: 'update_doc', id: d.id, tags: splitTags(v.tags)});
     await loadAll();
    })));
   }
   acts.append(btn('删除', 'danger', async () => {
    if (!confirm(`删除文档「${d.name}」？删除后无法检索它。`)) return;
    try {
     await api({action: 'delete', id: d.id});
     citeBox.hidden = true;
     await loadAll();
    } catch (e) { setStatus('删除失败：' + e.message, true); }
   }));
   li.append(acts);
   return li;
  }
  const categoryName = id => {
   if (!id || !state.overview) return '';
   const c = state.overview.categories.find(x => x.id === id);
   return c ? c.name : '';
  };

  async function showDocument(d) {
   try {
    const r = await api({action: 'document', id: d.id});
    resultSec.hidden = false;
    resultSec.textContent = `《${d.name}》原文块（${(r.document.chunks || []).length} 块）`;
    results.replaceChildren();
    for (const c of r.document.chunks || []) {
     results.append(hitItem({
      doc_name: d.name, chunk_id: c.id, chunk_index: c.index, page: c.page,
      score: '—', snippet: c.text.slice(0, 220), entities: c.entities,
      category_name: r.category_name, tags: d.tags,
     }, null));
    }
    if ((r.related || []).length) {
     const rel = el('div', 'kgo-item');
     const main = el('div', 'kgo-main');
     main.append(el('div', 'kgo-title', '相关文档（共享实体）'));
     main.append(el('div', 'kgo-meta',
      r.related.map(x => `《${x.name}》（${x.shared_entities.join('、')}）`).join('；')));
     rel.append(main);
     results.append(rel);
    }
    results.scrollIntoView({block: 'nearest'});
   } catch (e) { setStatus('打开文档失败：' + e.message, true); }
  }

  async function loadOverview() {
   state.overview = await api({action: 'overview'});
   renderChips(); renderFilters();
  }
  async function loadDocs() {
   const body = {action: 'list'};
   if (state.category) body.category_id = state.category;
   if (state.tag) body.tag = state.tag;
   state.docs = await api(body);
   docList.replaceChildren();
   if (!state.docs.length) {
    if (!state.overview || !state.overview.documents) {
     const box = el('div', 'kgo-empty-box');
     box.append(el('h3', null, '还没有收录任何资料'),
      el('p', null, '上传论文 PDF 或文本，或手动写一条长期记忆。收进来之后就能搜索正文并打开原文引用。'));
     const acts = el('div', 'kgo-actions');
     acts.style.justifyContent = 'center';
     acts.append(btn('上传文档', 'primary', () => fileInput.click()),
      btn('添加条目', '', () => openMemoryModal()));
     box.append(acts);
     docList.append(box);
    } else {
     docList.append(el('div', 'kgo-empty', '这个分类/标签下还没有文档。'));
    }
    return;
   }
   // 全部视图按分类分组显示
   if (!state.category && !state.tag) {
    const groups = new Map();
    for (const d of state.docs) {
     const key = categoryName(d.category_id) || '未分类';
     if (!groups.has(key)) groups.set(key, []);
     groups.get(key).push(d);
    }
    for (const [name, docs] of groups) {
     docList.append(el('div', 'kgo-sec', `${name}（${docs.length}）`));
     for (const d of docs) docList.append(docItem(d));
    }
   } else {
    for (const d of state.docs) docList.append(docItem(d));
   }
  }
  async function loadMemories() {
   const r = await api({action: 'memory_list'});
   state.memories = r.memories;
   memList.replaceChildren();
   if (!state.memories.length) {
    memList.append(el('div', 'kgo-empty', '还没有长期记忆。点「添加条目」，或在原文引用里「收藏为记忆」。'));
    return;
   }
   for (const m of state.memories) {
    const li = el('div', 'kgo-item');
    const main = el('div', 'kgo-main');
    const t = el('div', 'kgo-title', m.text.slice(0, 80));
    t.append(el('span', 'kgo-kind', m.scope === 'project' ? '项目级' : '用户级'));
    main.append(t);
    if (m.text.length > 80) main.append(el('div', 'kgo-snippet', m.text));
    main.append(el('div', 'kgo-meta',
     `来源：${m.source || '手动添加'} · 更新 ${fmtTime(m.updated_at_ms)}` +
     (m.revision > 1 ? ` · 已合并更新 ${m.revision - 1} 次` : '') +
     ((m.tags || []).length ? ' · #' + m.tags.join(' #') : '')));
    li.append(main);
    const acts = el('div', 'kgo-actions');
    if (m.chunk_id) acts.append(btn('打开出处', '', () => openChunk(m.chunk_id, li)));
    acts.append(btn('删除', 'danger', async () => {
     if (!confirm('删除这条长期记忆？')) return;
     try { await api({action: 'memory_delete', id: m.id}); await loadAll(); }
     catch (e) { setStatus('删除失败：' + e.message, true); }
    }));
    li.append(acts);
    memList.append(li);
   }
  }
  async function loadEntities() {
   const r = await api({action: 'entities', limit: 30});
   entBox.replaceChildren();
   if (!r.entities.length) {
    entBox.append(el('div', 'kgo-empty', '导入文档后，这里会显示规则抽取的实体与关系。'));
    return;
   }
   entBox.append(entityRow(r.entities.map(e => e.name)));
   const note = el('div', 'kgo-meta',
    '实体由规则抽取（专名、编号、数值单位、高频词组），同块共现为关系；点实体看邻居并搜索。非模型理解。');
   entBox.append(note);
   const graphBox = el('div', 'kgo-graph');
   graphBox.id = 'kgoGraph';
   entBox.append(graphBox);
  }
  async function showGraph(entity) {
   const box = entBox.querySelector('#kgoGraph');
   if (!box) return;
   try {
    const r = await api({action: 'graph', entity, limit: 30});
    box.replaceChildren();
    if (!r.edges.length) {
     box.textContent = `「${entity}」暂无共现关系。`;
     return;
    }
    box.append(el('b', null, entity + ' 的关系：'));
    box.append(document.createTextNode(' ' + r.edges.map(e =>
     `${e.from === entity ? e.to : e.from}（共现 ${e.weight} 块）`).join('、')));
   } catch (e) { setStatus('读取关系失败：' + e.message, true); }
  }
  async function loadAll() {
   try {
    await loadOverview();
    await Promise.all([loadDocs(), loadMemories(), loadEntities()]);
    const ov = state.overview;
    setStatus(`共 ${ov.documents} 份文档（可检索 ${ov.ready}，导入失败 ${ov.failed}），` +
     `${ov.chunks} 个文本块，${ov.memories} 条记忆。${ov.semantic_note || ''}`);
   } catch (e) { setStatus('读取知识库失败：' + e.message, true); }
  }

  organizeBtn.addEventListener('click', async () => {
   organizeBtn.disabled = true;
   try {
    const r = await api({action: 'organize'});
    setStatus('整理完成：' + r.report.summary);
    await loadAll();
   } catch (e) { setStatus('整理失败：' + e.message, true); }
   finally { organizeBtn.disabled = false; }
  });

  const toBase64 = buf => {
   const bytes = new Uint8Array(buf);
   let bin = '';
   for (let i = 0; i < bytes.length; i += 32768) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 32768));
   }
   return btoa(bin);
  };
  async function importOne(body, label) {
   const r = await api(body);
   if (r.duplicate) {
    return `「${label}」已导入过，未重复添加` +
     (r.classification_updated ? '，分类/标签已按本次选择更新' : '') +
     (r.document.status === 'failed' ? '；上次失败：' + r.document.error : '');
   }
   return `导入成功「${r.document.name}」` +
    (r.document.kind === 'pdf' ? ` ${r.document.pages} 页，` : '，') +
    `${r.document.chunk_count} 块` +
    (r.category_name ? `，分类「${r.category_name}」${r.auto_category ? '（自动）' : ''}` : '，未分类') +
    ((r.document.warnings || []).length ? '；注意：' + r.document.warnings.join('；') : '');
  }
  async function importFiles(files) {
   const list = [...files];
   if (!list.length) return;
   const notes = [];
   let failed = 0;
   for (const [i, f] of list.entries()) {
    setStatus(`正在导入 ${i + 1}/${list.length}「${f.name}」，解析中…`);
    if (f.size > 64 * 1024 * 1024) { notes.push(`「${f.name}」超过 64MB 上限`); failed++; continue; }
    try {
     const buf = await f.arrayBuffer();
     notes.push(await importOne({action: 'import', name: f.name,
      data_base64: toBase64(buf), category_id: importCat.value,
      tags: splitTags(importTags.value)}, f.name));
    } catch (e) { notes.push(`导入失败「${f.name}」— ${e.message}`); failed++; }
   }
   await loadAll();
   setStatus(notes.join('；'), failed === list.length);
  }
  fileInput.addEventListener('change', () => {
   importFiles(fileInput.files);
   fileInput.value = '';
  });
  pathBtn.addEventListener('click', async () => {
   const p = pathInput.value.trim();
   if (!p) { setStatus('先填写本机文件路径。', true); return; }
   setStatus(`正在导入「${p}」，解析中…`);
   try {
    const note = await importOne({action: 'import', path: p,
     category_id: importCat.value, tags: splitTags(importTags.value)}, p);
    await loadAll();
    setStatus(note);
   } catch (e) { await loadAll(); setStatus(`导入失败「${p}」— ${e.message}`, true); }
  });
  for (const ev of ['dragenter', 'dragover']) {
   root.addEventListener(ev, e => { e.preventDefault(); importBar.classList.add('drag'); });
  }
  for (const ev of ['dragleave', 'drop']) {
   root.addEventListener(ev, e => { e.preventDefault(); importBar.classList.remove('drag'); });
  }
  root.addEventListener('drop', e => {
   if (e.dataTransfer && e.dataTransfer.files.length) importFiles(e.dataTransfer.files);
  });

  loadAll();
  return {refresh: loadAll};
 }

 let mounted = null;
 let section = null;
 function ensure() {
  if (mounted) return mounted;
  const host = document.querySelector('[data-knowledge-go], #knowledgeGo');
  if (host) {
   mounted = build(host);
   section = host;
  } else {
   section = document.createElement('section');
   section.id = 'knowledgeGoPage';
   section.hidden = true;
   (document.querySelector('#scroll') || document.querySelector('main') || document.body)
    .append(section);
   mounted = build(section);
  }
  return mounted;
 }

 window.YanbanKnowledgeGo = {
  show() { ensure(); section.hidden = false; mounted.refresh(); },
  hide() { if (section) section.hidden = true; },
  refresh() { ensure(); return mounted.refresh(); },
 };

 if (document.querySelector('[data-knowledge-go], #knowledgeGo') ||
     (document.body && document.body.dataset.ybPage === 'knowledge')) {
  ensure();
  section.hidden = false;
 }
})();
