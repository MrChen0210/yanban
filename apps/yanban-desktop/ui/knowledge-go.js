// 知识库页（Go/Wails 版）：导入、列表、搜索、问答引用、打开原文。
// 走 POST /migration/knowledge（wails_knowledge.go）；旧 knowledge-bridge.js
// 只认 Tauri，在 Wails 下不工作，本文件是其 Go 版接线。
// 集成方式（二选一）：
//   1) 页面里放 <div data-knowledge-go></div> 再引本脚本，自动挂载显示；
//   2) 只引脚本，调用 window.YanbanKnowledgeGo.show() / hide() / refresh()。
// 失败原因如实显示：导入解析失败（加密/扫描件/损坏等）会留在文档列表里标红。
(() => {
 'use strict';
 if (window.YanbanKnowledgeGo) return;

 const style = document.createElement('style');
 style.textContent = `
  .kgo{max-width:980px;margin:0 auto;padding:28px 24px 72px;color:var(--ink,#1c2430);
    font:14px/1.65 system-ui,"Microsoft YaHei",sans-serif}
  .kgo h1{font-size:24px;font-weight:600;margin:0 0 6px}
  .kgo .kgo-sub{color:var(--sub,#5b6b82);font-size:13px;margin-bottom:18px}
  .kgo .kgo-box{border:1px solid var(--border,#d8dee9);border-radius:2px;
    background:var(--card,#fff);padding:14px 16px;margin-bottom:14px}
  .kgo .kgo-row{display:flex;gap:8px;flex-wrap:wrap;align-items:center}
  .kgo input[type="text"],.kgo input[type="search"]{flex:1;min-width:200px;height:34px;
    border:1px solid var(--border,#d8dee9);border-radius:2px;padding:0 10px;
    background:var(--card,#fff);color:inherit;font:inherit}
  .kgo input:focus{outline:none;border-color:#7aa7e8;box-shadow:0 0 0 2px #e8f0fe}
  .kgo button{height:34px;padding:0 14px;border:1px solid var(--border,#d8dee9);
    border-radius:2px;background:var(--card,#fff);color:inherit;font:inherit;cursor:pointer}
  .kgo button:hover{background:#eef3fa}
  .kgo button.kgo-primary{background:#171717;border-color:#171717;color:#fafafa}
  .kgo button.kgo-primary:hover{background:#2a2a2a}
  .kgo button:disabled{opacity:.55;cursor:default}
  .kgo .kgo-status{font-size:13px;color:var(--sub,#5b6b82);margin:10px 0;min-height:20px}
  .kgo .kgo-status.kgo-err{color:#b42318}
  .kgo ul{list-style:none;margin:0;padding:0;display:flex;flex-direction:column;gap:8px}
  .kgo li{border:1px solid var(--border,#d8dee9);border-radius:2px;
    background:var(--card,#fff);padding:12px 14px}
  .kgo li.kgo-sel{background:#e8f0fe;border-color:#b9d2f5}
  .kgo .kgo-title{font-weight:600;word-break:break-all}
  .kgo .kgo-meta{font-size:12.5px;color:var(--sub,#5b6b82);margin-top:3px}
  .kgo .kgo-fail{color:#b42318;font-size:13px;margin-top:4px}
  .kgo .kgo-warn{color:#b45309;font-size:12.5px;margin-top:4px}
  .kgo .kgo-snippet{margin-top:6px;font-size:13.5px}
  .kgo .kgo-actions{display:flex;gap:8px;margin-top:9px;flex-wrap:wrap}
  .kgo .kgo-actions button{height:30px;padding:0 11px;font-size:13px}
  .kgo .kgo-cite pre{white-space:pre-wrap;overflow-wrap:anywhere;margin:8px 0 0;
    font:13.5px/1.75 inherit;border-top:1px solid var(--border,#d8dee9);padding-top:10px}
  .kgo .kgo-sec{font-size:15px;font-weight:600;margin:20px 0 10px}
  .kgo .kgo-empty{color:var(--sub,#5b6b82);font-size:13.5px;padding:14px 2px}
 `;
 document.head.append(style);

 const api = async body => {
  let r;
  try {
   r = await fetch('/migration/knowledge', {
    method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body),
   });
  } catch (e) {
   throw new Error('连不上知识库后端：' + e.message);
  }
  const text = await r.text();
  let data = null;
  try { data = JSON.parse(text); } catch (_) { /* 非 JSON 时用原文报错 */ }
  if (!r.ok) {
   const err = new Error((data && data.error) || text.trim() ||
    (r.status === 404 ? '知识库后端未接入（/migration/knowledge 返回 404）' : '请求失败 ' + r.status));
   err.code = data && data.code;
   err.document = data && data.document;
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
 const citeLoc = h => h.page > 0
  ? `第 ${h.page} 页 · 第 ${h.chunk_index + 1} 块`
  : `第 ${h.chunk_index + 1} 块`;
 const fmtSize = n => n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB'
  : n >= 1024 ? (n / 1024).toFixed(0) + ' KB' : n + ' B';

 function build(root) {
  root.classList.add('kgo');
  root.replaceChildren();

  root.append(el('h1', null, '知识库'));
  root.append(el('div', 'kgo-sub',
   '导入论文 PDF 或文本，按关键词搜索正文并打开原文引用。提问只返回原文片段、不会调用模型作答；资料只存在本机。'));

  // 导入区
  const importBox = el('div', 'kgo-box');
  const row1 = el('div', 'kgo-row');
  const file = document.createElement('input');
  file.type = 'file';
  file.accept = '.pdf,.txt,.md,.markdown';
  const importBtn = el('button', 'kgo-primary', '导入文件');
  importBtn.type = 'button';
  row1.append(file, importBtn);
  const row2 = el('div', 'kgo-row');
  row2.style.marginTop = '10px';
  const pathInput = document.createElement('input');
  pathInput.type = 'text';
  pathInput.placeholder = '或填写本机文件路径，如 D:\\论文\\地下水氟.pdf';
  const pathBtn = el('button', null, '按路径导入');
  pathBtn.type = 'button';
  row2.append(pathInput, pathBtn);
  importBox.append(row1, row2);
  root.append(importBox);

  const status = el('p', 'kgo-status');
  status.setAttribute('role', 'status');
  root.append(status);
  const setStatus = (msg, isErr) => {
   status.textContent = msg || '';
   status.classList.toggle('kgo-err', !!isErr);
  };

  // 搜索 / 问答区
  const searchBox = el('div', 'kgo-box');
  const srow = el('div', 'kgo-row');
  const query = document.createElement('input');
  query.type = 'search';
  query.placeholder = '搜索正文，或输入问题看原文引用';
  const searchBtn = el('button', 'kgo-primary', '搜索');
  searchBtn.type = 'submit';
  const askBtn = el('button', null, '提问（检索引用）');
  askBtn.type = 'button';
  srow.append(query, searchBtn, askBtn);
  const form = document.createElement('form');
  form.append(srow);
  searchBox.append(form);
  root.append(searchBox);

  const resultSec = el('div', 'kgo-sec', '检索结果');
  resultSec.hidden = true;
  const results = el('ul');
  root.append(resultSec, results);

  // 原文引用面板
  const citeBox = el('div', 'kgo-box kgo-cite');
  citeBox.hidden = true;
  root.append(citeBox);

  root.append(el('div', 'kgo-sec', '已导入文档'));
  const docList = el('ul');
  root.append(docList);

  async function openChunk(chunkId, li) {
   try {
    const r = await api({action: 'chunk', chunk_id: chunkId});
    for (const n of results.children) n.classList.remove('kgo-sel');
    if (li) li.classList.add('kgo-sel');
    citeBox.replaceChildren();
    citeBox.append(el('div', 'kgo-title', `《${r.doc_name}》${citeLoc(r)}`));
    citeBox.append(el('div', 'kgo-meta', '原文块全文：'));
    const pre = el('pre', null, r.text);
    citeBox.append(pre);
    const acts = el('div', 'kgo-actions');
    if (r.prev_chunk_id) {
     const b = el('button', null, '上一块');
     b.type = 'button';
     b.addEventListener('click', () => openChunk(r.prev_chunk_id, li));
     acts.append(b);
    }
    if (r.next_chunk_id) {
     const b = el('button', null, '下一块');
     b.type = 'button';
     b.addEventListener('click', () => openChunk(r.next_chunk_id, li));
     acts.append(b);
    }
    const close = el('button', null, '关闭');
    close.type = 'button';
    close.addEventListener('click', () => { citeBox.hidden = true; });
    acts.append(close);
    citeBox.append(acts);
    citeBox.hidden = false;
    citeBox.scrollIntoView({block: 'nearest'});
   } catch (e) {
    setStatus('打开原文失败：' + e.message, true);
   }
  }

  function renderHits(hits, note) {
   resultSec.hidden = false;
   resultSec.textContent = note || `检索结果（${hits.length} 条）`;
   results.replaceChildren();
   if (!hits.length) {
    results.append(el('li', 'kgo-empty', '没有命中。换个关键词，或先导入相关文档。'));
    return;
   }
   hits.forEach((h, i) => {
    const li = el('li');
    li.append(el('div', 'kgo-title', `[${i + 1}] 《${h.doc_name}》`));
    li.append(el('div', 'kgo-meta', `${citeLoc(h)} · 相关度 ${h.score}`));
    li.append(el('div', 'kgo-snippet', h.snippet));
    const acts = el('div', 'kgo-actions');
    const open = el('button', null, '打开原文');
    open.type = 'button';
    open.addEventListener('click', () => openChunk(h.chunk_id, li));
    acts.append(open);
    li.append(acts);
    results.append(li);
   });
  }

  async function loadDocs() {
   try {
    const [docs, st] = await Promise.all([
     api({action: 'list'}), api({action: 'status'}),
    ]);
    setStatus(`共 ${st.documents} 份文档（可检索 ${st.ready}，导入失败 ${st.failed}），` +
     `${st.chunks} 个文本块。${st.semantic_note || ''}`);
    docList.replaceChildren();
    if (!docs.length) {
     docList.append(el('li', 'kgo-empty', '还没有文档。先导入一篇论文 PDF 试试。'));
     return;
    }
    for (const d of docs) {
     const li = el('li');
     li.append(el('div', 'kgo-title', d.name));
     if (d.status === 'ready') {
      li.append(el('div', 'kgo-meta',
       `${d.kind === 'pdf' ? `PDF · ${d.pages} 页` : '文本'} · ${d.chunk_count} 块 · ` +
       `${d.chars} 字 · ${fmtSize(d.size_bytes)} · 可检索`));
      for (const wn of d.warnings || []) li.append(el('div', 'kgo-warn', '注意：' + wn));
     } else {
      li.append(el('div', 'kgo-meta', `${fmtSize(d.size_bytes)} · 导入失败，不可检索`));
      li.append(el('div', 'kgo-fail', '失败原因：' + (d.error || '未知')));
     }
     const acts = el('div', 'kgo-actions');
     const del = el('button', null, '删除');
     del.type = 'button';
     del.addEventListener('click', async () => {
      if (!confirm(`删除文档「${d.name}」？删除后无法检索它。`)) return;
      try {
       await api({action: 'delete', id: d.id});
       citeBox.hidden = true;
       await loadDocs();
      } catch (e) { setStatus('删除失败：' + e.message, true); }
     });
     acts.append(del);
     li.append(acts);
     docList.append(li);
    }
   } catch (e) {
    setStatus('读取知识库失败：' + e.message, true);
   }
  }

  const toBase64 = buf => {
   const bytes = new Uint8Array(buf);
   let bin = '';
   for (let i = 0; i < bytes.length; i += 32768) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 32768));
   }
   return btoa(bin);
  };

  async function doImport(body, label) {
   importBtn.disabled = pathBtn.disabled = true;
   setStatus(`正在导入「${label}」，解析中…`);
   try {
    const r = await api(body);
    if (r.duplicate) {
     setStatus(`「${label}」已经导入过了（内容相同），没有重复添加。` +
      (r.document.status === 'failed' ? '上次导入失败原因：' + r.document.error : ''),
      r.document.status === 'failed');
    } else {
     setStatus(`导入成功：「${r.document.name}」` +
      (r.document.kind === 'pdf' ? ` ${r.document.pages} 页，` : '，') +
      `${r.document.chunk_count} 个文本块，现在可以搜索。` +
      ((r.document.warnings || []).length ? '注意：' + r.document.warnings.join('；') : ''));
    }
   } catch (e) {
    // 解析失败：后端已留 failed 记录，刷新列表能看到原因
    setStatus(`导入失败：「${label}」— ${e.message}`, true);
   } finally {
    importBtn.disabled = pathBtn.disabled = false;
    await loadDocs();
   }
  }

  importBtn.addEventListener('click', async () => {
   const f = file.files && file.files[0];
   if (!f) { setStatus('先选择一个 PDF / 文本 / Markdown 文件。', true); return; }
   if (f.size > 64 * 1024 * 1024) { setStatus('文件超过 64MB 上限。', true); return; }
   try {
    const buf = await f.arrayBuffer();
    await doImport({action: 'import', name: f.name, data_base64: toBase64(buf)}, f.name);
   } catch (e) { setStatus('读取文件失败：' + e.message, true); }
  });
  pathBtn.addEventListener('click', () => {
   const p = pathInput.value.trim();
   if (!p) { setStatus('先填写本机文件路径。', true); return; }
   doImport({action: 'import', path: p}, p);
  });
  form.addEventListener('submit', async ev => {
   ev.preventDefault();
   const q = query.value.trim();
   if (!q) { setStatus('先输入搜索词。', true); return; }
   try {
    const r = await api({action: 'search', query: q, limit: 20});
    renderHits(r.hits);
    setStatus(`搜索「${q}」命中 ${r.hits.length} 条。`);
   } catch (e) { setStatus('搜索失败：' + e.message, true); }
  });
  askBtn.addEventListener('click', async () => {
   const q = query.value.trim();
   if (!q) { setStatus('先输入问题。', true); return; }
   try {
    const r = await api({action: 'ask', question: q, limit: 5});
    renderHits(r.citations, `原文引用（${r.citations.length} 条）`);
    setStatus(r.note);
   } catch (e) { setStatus('提问失败：' + e.message, true); }
  });

  loadDocs();
  return {refresh: loadDocs};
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

 // 页面里已有挂载点（或独立知识库页）时自动显示
 if (document.querySelector('[data-knowledge-go], #knowledgeGo') ||
     (document.body && document.body.dataset.ybPage === 'knowledge')) {
  ensure();
  section.hidden = false;
 }
})();
