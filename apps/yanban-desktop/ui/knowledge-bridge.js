// Task 10 knowledge-base page and dialogs. All data comes from real Tauri
// commands backed by the local knowledge store; no sample entries are rendered.
(function () {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const esc = (text) => String(text == null ? '' : text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const state = { status: null, items: [], hits: null, files: [], query: '' };
  window.__yanbanLibraryIds = window.__yanbanLibraryIds || new Set();

  const style = document.createElement('style');
  style.textContent = `
    .kn-page{display:none;flex:1 0 auto;min-width:0;background:var(--main);color:var(--ink)}
    .kn-page.on{display:block}
    .kn-inner{width:min(980px,calc(100% - 48px));margin:0 auto;padding:32px 0 80px}
    .kn-head{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
    .kn-head h1{font-size:28px;font-weight:500;letter-spacing:.2px;margin-right:auto}
    .kn-btn{height:32px;padding:0 13px;border-radius:8px;background:var(--hover);color:var(--ink);font-size:13px;font-weight:500;white-space:nowrap}
    .kn-btn:hover{background:var(--sel)}
    .kn-btn.primary{background:var(--primary);color:var(--on-primary)}
    .kn-btn.primary:hover{background:var(--primary-hover)}
    .kn-btn.danger{color:var(--danger)}
    .kn-status{margin-top:16px;padding:12px 14px;border:1px solid var(--border);background:var(--card);border-radius:12px;font-size:12.5px;line-height:1.7;color:var(--sub)}
    .kn-status b{color:var(--ink);font-weight:600}
    .kn-status .warn{color:#B45309}
    .kn-toolbar{display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:18px}
    .kn-search{flex:1;min-width:220px;height:38px;border:1px solid var(--border);border-radius:10px;background:var(--card);display:flex;align-items:center;gap:8px;padding:0 12px;color:var(--ph)}
    .kn-search:focus-within{border-color:var(--border-strong);box-shadow:0 0 0 3px var(--hover)}
    .kn-search input{border:none;outline:none;background:transparent;flex:1;min-width:0;font:inherit;font-size:14px;color:var(--ink)}
    .kn-vector-label{font-size:12px;color:var(--sub);white-space:nowrap}
    .kn-folders{display:flex;gap:8px;flex-wrap:wrap;margin-top:14px}
    .kn-folder{display:inline-flex;align-items:center;gap:8px;max-width:100%;padding:7px 9px;border:1px solid var(--border);border-radius:10px;background:var(--card);font-size:12.5px;color:var(--sub)}
    .kn-folder b{color:var(--ink);font-weight:500;max-width:360px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
    .kn-folder .kn-x{width:20px;height:20px;border-radius:6px;color:var(--sub);display:inline-flex;align-items:center;justify-content:center}
    .kn-folder .kn-x:hover{background:var(--hover);color:var(--danger)}
    .kn-summary{margin-top:18px;font-size:12.5px;color:var(--sub)}
    .kn-list{margin-top:12px;display:flex;flex-direction:column;gap:8px}
    .kn-item{display:flex;gap:12px;align-items:flex-start;padding:13px 14px;border:1px solid var(--border);border-radius:12px;background:var(--card)}
    .kn-item-main{flex:1;min-width:0}
    .kn-item-title{font-size:14px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .kn-item-title .kn-kind{display:inline-block;margin-left:8px;padding:2px 7px;border-radius:999px;background:var(--hover);color:var(--sub);font-size:11px;font-weight:500;vertical-align:2px}
    .kn-item-meta{margin-top:5px;font-size:12px;color:var(--sub);word-break:break-all}
    .kn-item-snippet{margin-top:6px;font-size:12.5px;line-height:1.65;color:var(--icon2);display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
    .kn-item-actions{display:flex;gap:6px;flex:0 0 auto}
    .kn-hit{padding:14px;border:1px solid var(--border);border-radius:12px;background:var(--card)}
    .kn-hit-head{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
    .kn-hit-name{font-size:14px;font-weight:600;margin-right:auto}
    .kn-score{font-size:11.5px;color:var(--sub);background:var(--hover);border-radius:999px;padding:2px 7px}
    .kn-hit-meta{margin-top:6px;font-size:12px;color:var(--sub)}
    .kn-hit-snippet{margin-top:7px;font-size:13px;line-height:1.7;color:var(--icon2)}
    .kn-empty{padding:40px 0;text-align:center;font-size:13.5px;color:var(--sub)}
    .kn-overlay{position:fixed;inset:0;background:rgba(15,23,42,.45);display:none;align-items:center;justify-content:center;z-index:125;padding:20px}
    .kn-overlay.open{display:flex}
    .kn-modal{position:relative;width:min(620px,100%);max-height:calc(100dvh - 48px);overflow-y:auto;background:var(--card);border-radius:16px;box-shadow:0 24px 64px rgba(0,0,0,.28);padding:22px;color:var(--ink)}
    .kn-modal.wide{width:min(760px,100%)}
    .kn-modal h2{font-size:17px;font-weight:600;padding-right:36px}
    .kn-modal-x{position:absolute;top:14px;right:14px;width:30px;height:30px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;color:var(--sub)}
    .kn-modal-x:hover{background:var(--hover);color:var(--ink)}
    .kn-modal p.kn-sub{margin-top:6px;font-size:13px;color:var(--sub);line-height:1.6}
    .kn-field{margin-top:14px}
    .kn-field label{display:block;font-size:12.5px;color:var(--sub);margin-bottom:6px}
    .kn-field input,.kn-field textarea,.kn-field select{width:100%;border:1px solid var(--border);border-radius:9px;background:var(--card);color:var(--ink);font:inherit;font-size:14px;padding:9px 11px;outline:none}
    .kn-field textarea{min-height:120px;resize:vertical;line-height:1.6}
    .kn-field input:focus,.kn-field textarea:focus,.kn-field select:focus{border-color:var(--border-strong);box-shadow:0 0 0 3px var(--hover)}
    .kn-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:20px}
    .kn-conflict{padding:13px;border:1px solid var(--border);border-radius:12px;margin-top:10px;background:var(--card)}
    .kn-conflict-old{font-size:12.5px;color:var(--sub);text-decoration:line-through;line-height:1.6}
    .kn-conflict-new{font-size:13.5px;font-weight:500;margin-top:7px;line-height:1.65}
    .kn-conflict-meta{font-size:11.5px;color:var(--sub);margin-top:6px}
    .kn-conflict-actions{display:flex;gap:8px;justify-content:flex-end;margin-top:10px}
    .kn-report{padding:13px 14px;border:1px solid var(--border);border-radius:12px;margin-top:10px;background:var(--card)}
    .kn-report h3{font-size:14px;font-weight:600}
    .kn-report p{margin-top:6px;font-size:12.5px;line-height:1.7;color:var(--sub)}
    .kn-report .kn-stats{margin-top:8px;font-size:12px;color:var(--icon2);line-height:1.8;word-break:break-all}
    .kn-embed{display:flex;gap:8px;flex-wrap:wrap;margin-top:10px}
    .kn-embed .kn-folder b{max-width:420px}
    .kn-switch{width:40px;height:22px;border-radius:999px;background:var(--switch-off);position:relative;cursor:pointer;border:none;flex:0 0 40px}
    .kn-switch::after{content:"";position:absolute;left:2px;top:2px;width:18px;height:18px;border-radius:50%;background:#fff;transition:transform .18s ease}
    .kn-switch.on{background:#14C38E}
    .kn-switch.on::after{transform:translateX(18px)}
    .kn-rowline{display:flex;align-items:center;gap:10px;padding:8px 0;font-size:13px;color:var(--ink)}
    .kn-rowline .kn-desc{color:var(--sub);font-size:12px}
    .kn-chip-row{display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-top:8px}
    .kn-time{height:32px;width:100px;border:1px solid var(--border);border-radius:8px;padding:0 8px;background:var(--card);color:var(--ink)}
    .kn-sub{width:100%;font-size:13px;color:var(--sub);margin-top:2px}
    .kn-chips{display:flex;gap:8px;flex-wrap:wrap;margin-top:16px}
    .kn-chip{display:inline-flex;align-items:center;gap:6px;padding:6px 11px;border-radius:999px;background:var(--hover);color:var(--sub);font-size:12.5px}
    .kn-chip b{color:var(--ink);font-weight:600}
    .kn-chip .dot{width:7px;height:7px;border-radius:50%;background:#14C38E}
    .kn-chip.warn .dot{background:#B45309}
    .kn-settings{margin-top:26px;border-top:1px solid var(--border);padding-top:14px}
    .kn-settings summary{cursor:pointer;font-size:13px;color:var(--sub);font-weight:500}
    .kn-settings summary:hover{color:var(--ink)}
    .kn-empty-box{padding:44px 20px;text-align:center;border:1px dashed var(--border);border-radius:14px}
    .kn-empty-box h3{font-size:15px;font-weight:600}
    .kn-empty-box p{margin:8px auto 16px;max-width:420px;font-size:13px;line-height:1.7;color:var(--sub)}
    .kn-empty-actions{display:flex;gap:10px;justify-content:center;flex-wrap:wrap}
  `;
  document.head.appendChild(style);

  const scrollRoot = document.querySelector('#scroll');
  if (!scrollRoot) return;
  const page = document.createElement('section');
  page.className = 'kn-page';
  page.id = 'knowledgePage';
  page.innerHTML = `
    <div class="kn-inner">
      <div class="kn-head">
        <h1>知识库</h1>
        <button class="kn-btn primary btn btn-primary" id="knUpload">上传文档</button>
        <button class="kn-btn btn btn-secondary" id="knAddFolder">添加文件夹</button>
        <button class="kn-btn btn btn-secondary" id="knAddItem">添加条目</button>
        <div class="kn-sub">把文档和约定收进来，对话时研伴会按意思找相近内容并标明出处。资料只存在本机。</div>
      </div>
      <div class="kn-chips" id="knChips"></div>
      <div class="kn-toolbar">
        <label class="kn-search">
          <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg>
          <input id="knSearch" type="text" placeholder="搜索知识库，结果会标明出处" autocomplete="off" aria-label="搜索知识库">
        </label>
        <span class="kn-vector-label" id="knVectorLabel"></span>
      </div>
      <div class="kn-folders" id="knFolders"></div>
      <div class="kn-summary" id="knSummary"></div>
      <div class="kn-list" id="knList"></div>
      <details class="kn-settings" id="knSettings">
        <summary>整理与搜索设置</summary>
        <div class="kn-status" id="knStatus">正在读取…</div>
        <div class="kn-chip-row">
          <button class="kn-btn btn btn-secondary" id="knOrganize">立即整理</button>
          <button class="kn-btn btn btn-secondary" id="knReports">整理报告</button>
          <button class="kn-btn btn btn-secondary" id="knConflicts">待确认冲突 <span id="knConflictBadge">0</span></button>
        </div>
      </details>
    </div>
    <input id="knUploadInput" type="file" multiple hidden accept=".md,.markdown,.txt,.pdf,.docx,.xlsx,.xls,.xlsb,.ods,.pptx,.csv">`;
  scrollRoot.appendChild(page);

  const overlay = document.createElement('div');
  overlay.className = 'kn-overlay';
  overlay.id = 'knOverlay';
  overlay.innerHTML = '<div class="kn-modal" role="dialog" aria-modal="true" aria-labelledby="knModalTitle"><button type="button" class="kn-modal-x" id="knModalClose" aria-label="取消" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button><h2 id="knModalTitle"></h2><div id="knModalBody"></div></div>';
  document.body.appendChild(overlay);

  function openModal(title, bodyHtml, wide) {
    const modal = overlay.querySelector('.kn-modal');
    modal.classList.toggle('wide', Boolean(wide));
    $('#knModalTitle').textContent = title;
    $('#knModalBody').innerHTML = bodyHtml;
    overlay.classList.add('open');
    overlay.setAttribute('aria-hidden', 'false');
  }
  function closeModal() {
    overlay.classList.remove('open');
    overlay.setAttribute('aria-hidden', 'true');
  }
  overlay.addEventListener('click', (event) => { if (event.target === overlay) closeModal(); });
  $('#knModalClose').onclick = closeModal;
  document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && overlay.classList.contains('open')) closeModal(); });

  const KIND_LABEL = { file: '文件', manual: '手动条目', conversation: '对话', memory: '记忆', summary: '摘要' };
  const STATUS_LABEL = { indexed: '已收录', error: '读取失败', ocr_unavailable: '图片文字未识别', unsupported: '暂不支持', pending: '待处理' };

  function plainReason(text) {
    return String(text || '')
      .replace(/SQLite|FTS5|BM25|RRF|ONNX|SHA-?256/gi, '')
      .replace(/向量/g, '语义搜索').replace(/嵌入/g, '语义搜索')
      .replace(/\bskipped\b/gi, '已跳过').replace(/\bfailed\b/gi, '失败')
      .replace(/\bok\b/gi, '完成').replace(/\bpending\b/gi, '待处理')
      .replace(/\s{2,}/g, ' ').replace(/^[\s·:：-]+|[\s·:：-]+$/g, '');
  }
  function timeText(ms) {
    if (!ms) return '时间未知';
    try { return new Date(ms).toLocaleString('zh-CN'); } catch (_) { return String(ms); }
  }

  function openKnowledgePage() {
    if (typeof window.setActiveNav === 'function') window.setActiveNav('library');
    const home = $('#home'); if (home) home.style.display = 'none';
    const placeholder = $('#placeholder'); if (placeholder) placeholder.classList.remove('on');
    const projects = $('#projectsPage'); if (projects) projects.classList.remove('on');
    const plugins = $('#pluginsPage'); if (plugins) plugins.classList.remove('on');
    const artifacts = $('#artifactsPage'); if (artifacts) artifacts.classList.remove('on');
    document.querySelectorAll('.t11-page').forEach((item) => item.classList.remove('on'));
    const chat = $('#chat'); if (chat) chat.classList.remove('on');
    const dock = $('#dock'); if (dock) dock.classList.remove('on');
    page.classList.add('on');
    if (window.state) window.state.view = 'knowledge';
    if (window.innerWidth <= 760) $('#sidebar')?.classList.add('hidden');
    refreshAll().catch((error) => toast(String(error)));
  }
  window.openKnowledgePage = openKnowledgePage;

  const priorOnNav = window.onNav;
  window.onNav = function (nav) {
    if (nav && nav.id === 'library') { openKnowledgePage(); return; }
    page.classList.remove('on');
    return priorOnNav ? priorOnNav.apply(this, arguments) : undefined;
  };
  const priorShowView = window.showView;
  if (typeof priorShowView === 'function') {
    window.showView = function (view) {
      if (view !== 'knowledge') page.classList.remove('on');
      return priorShowView.apply(this, arguments);
    };
  }

  async function refreshAll() {
    const status = await invoke('knowledge_status');
    state.status = status;
    renderStatus(status);
    await Promise.all([loadItems(), loadFolders(), loadFiles()]);
    renderConflictsBadge(status.pending_conflicts);
    invoke('knowledge_extraction_status').then((extraction) => {
      const node = $('#knStatus');
      if (!node) return;
      let line = document.getElementById('knExtractionLine');
      if (!line) {
        line = document.createElement('div');
        line.id = 'knExtractionLine';
        line.className = 'kn-rowline';
        node.appendChild(line);
      }
      line.innerHTML = `<span>自动整理对话</span><span class="kn-desc">${esc(extraction.available ? '已开启，会从对话里整理值得长期保留的内容' : '未开启：' + (plainReason(extraction.reason) || '还没有可用的模型'))}</span>`;
    }).catch(() => {});
  }

  function renderStatus(status) {
    const node = $('#knStatus');
    if (!node) return;
    const fts = status.fts5 ? '<b>全文搜索已开启</b>' : '<b class="warn">全文搜索暂不可用，已改用基础搜索</b>';
    const vector = status.vector_enabled
      ? '<b>语义搜索已开启</b>（能按意思找相近内容，不只匹配原词）'
      : '<b class="warn">语义搜索未开启</b>，下载下方模型后可用' + (plainReason(status.vector_reason) ? '（' + esc(plainReason(status.vector_reason)) + '）' : '');
    const ingest = status.last_ingest_status
      ? `最近自动整理对话：${esc(plainReason(status.last_ingest_status))}${status.last_ingest_reason ? ' · ' + esc(plainReason(status.last_ingest_reason)) : ''}${status.last_ingest_at_ms ? ' · ' + esc(timeText(status.last_ingest_at_ms)) : ''}`
      : '最近自动整理对话：尚无记录';
    const chips = $('#knChips');
    if (chips) chips.innerHTML =
      `<span class="kn-chip">已收录 <b>${status.item_count}</b> 条</span>` +
      `<span class="kn-chip">关注文件 <b>${status.file_count}</b> 个</span>` +
      `<span class="kn-chip">记忆 <b>${status.memory_item_count}</b> 条</span>` +
      `<span class="kn-chip${status.vector_enabled ? '' : ' warn'}"><span class="dot"></span>${status.vector_enabled ? '语义搜索已开启' : '仅全文搜索'}</span>`;
    node.innerHTML = `${fts}<br>${vector}<br>${ingest}`;
    $('#knVectorLabel').textContent = status.vector_enabled ? '全文 + 语义搜索' : '仅全文搜索';
    const auto = status.auto_ingest ? '已开启' : '已关闭';
    const schedule = esc(status.organize_time || '03:00');
    node.innerHTML += `
      <div class="kn-rowline"><span>对话自动收录</span><button class="kn-switch ${status.auto_ingest ? 'on' : ''}" id="knAutoIngest" aria-label="对话自动收录开关"></button><span class="kn-desc">${auto}；关闭后不再从新对话抽取记忆</span></div>
      <div class="kn-rowline"><span>每日自动整理</span><input class="kn-time" id="knOrganizeTime" value="${schedule}" aria-label="每日整理时间"><button class="kn-btn btn btn-secondary" id="knSaveTime">保存时间</button><span class="kn-desc">默认凌晨自动整理，设置会保存在本机</span></div>
      <div class="kn-rowline"><span>语义搜索模型</span><span class="kn-desc">已随安装包内置，开箱可用；也可换用下方其他模型</span></div>
      <div class="kn-embed" id="knEmbed"></div>`;
    const switchNode = $('#knAutoIngest');
    if (switchNode) switchNode.onclick = async () => {
      try {
        const enabled = await invoke('knowledge_set_auto_ingest', { enabled: !state.status.auto_ingest });
        toast(enabled ? '对话自动收录已开启' : '对话自动收录已关闭');
        await refreshAll();
      } catch (error) { toast(String(error)); }
    };
    const saveTime = $('#knSaveTime');
    if (saveTime) saveTime.onclick = async () => {
      try {
        const value = $('#knOrganizeTime').value.trim();
        const saved = await invoke('knowledge_schedule_set', { time: value });
        toast('每日整理时间已保存：' + saved);
        await refreshAll();
      } catch (error) { toast(String(error)); }
    };
    renderEmbedding(status.embedding_models || []);
  }

  function renderEmbedding(models) {
    const root = $('#knEmbed');
    if (!root) return;
    if (!models.length) { root.innerHTML = '<span class="kn-desc">暂时没有可下载的语义搜索模型。</span>'; return; }
    root.innerHTML = models.map((model) => `
      <span class="kn-folder" data-embed="${esc(model.id)}">
        <b title="${esc(model.path)}">${esc(model.name)}</b>
        <span>${esc(model.size_label)} · ${model.downloaded ? '已下载' : '未下载'}</span>
        <button class="kn-btn btn btn-secondary" data-embed-download="${esc(model.id)}">${model.downloaded ? '重新下载' : '下载'}</button>
        ${model.downloaded ? `<button class="kn-btn danger btn btn-danger-soft" data-embed-delete="${esc(model.id)}">删除</button>` : ''}
      </span>`).join('');
    $$('[data-embed-download]', root).forEach((button) => button.onclick = async () => {
      const id = button.dataset.embedDownload;
      button.disabled = true;
      toast('开始下载语义搜索模型（请保持联网）…');
      try {
        await invoke('knowledge_embedding_download', { id });
        toast('模型已下载并校验完整，语义搜索已启用');
        await refreshAll();
      } catch (error) { toast(String(error)); } finally { button.disabled = false; }
    });
    $$('[data-embed-delete]', root).forEach((button) => button.onclick = async () => {
      try { await invoke('knowledge_embedding_delete', { id: button.dataset.embedDelete }); toast('已删除语义搜索模型'); await refreshAll(); }
      catch (error) { toast(String(error)); }
    });
  }

  async function loadFolders() {
    const folders = await invoke('knowledge_folders');
    const root = $('#knFolders');
    if (!root) return;
    root.innerHTML = folders.map((folder) => `
      <span class="kn-folder" title="${esc(folder.path)}">
        <b>${esc(folder.path)}</b>
        <span>${folder.indexed_count}/${folder.file_count} 已收录${folder.error_count ? ' · ' + folder.error_count + ' 异常' : ''}${folder.last_error ? ' · ' + esc(folder.last_error) : ''}</span>
        <button class="kn-x" data-folder-remove="${esc(folder.id)}" title="停止监听（不删除原文件）" aria-label="停止监听 ${esc(folder.path)}">×</button>
      </span>`).join('');
    $$('[data-folder-remove]', root).forEach((button) => button.onclick = async () => {
      try { await invoke('knowledge_remove_folder', { folderId: button.dataset.folderRemove }); toast('已停止监听，原文件未改动'); await refreshAll(); }
      catch (error) { toast(String(error)); }
    });
    const summary = $('#knSummary');
    if (summary) summary.textContent = folders.length ? `关注文件夹 ${folders.length} 个；文件修改、删除会同步更新收录内容，不会删改原文件。` : '尚未添加关注文件夹。文件放入后会自动收录。';
  }

  async function loadFiles() {
    state.files = await invoke('knowledge_files', {});
    const list = $('#knList');
    if (list && !state.query) renderItems(list);
  }

  async function loadItems() {
    state.items = await invoke('knowledge_list', { query: '', limit: 300 });
    const list = $('#knList');
    if (list && !state.query) renderItems(list);
  }

  function kindLabel(kind) { return KIND_LABEL[kind] || kind; }

  function renderItems(root) {
    const items = state.items.filter((item) => item.kind !== 'file' || !state.files.some((file) => file.item_id === item.item_id));
    const abnormal = state.files.filter((file) => file.status !== 'indexed');
    if (!items.length && !abnormal.length) {
      root.innerHTML = '<div class="kn-empty-box"><h3>还没有收录任何资料</h3><p>上传文档、添加一个关注文件夹（放入文件会自动收录），或手动写一条长期约定。收进来之后就能按意思搜索。</p><div class="kn-empty-actions"><button class="kn-btn primary btn btn-primary" data-kn-empty="upload">上传文档</button><button class="kn-btn btn btn-secondary" data-kn-empty="folder">添加文件夹</button><button class="kn-btn btn btn-secondary" data-kn-empty="item">添加条目</button></div></div>';
      $$('[data-kn-empty]', root).forEach((button) => button.onclick = () => {
        const target = { upload: '#knUpload', folder: '#knAddFolder', item: '#knAddItem' }[button.dataset.knEmpty];
        const node = target && $(target); if (node) node.click();
      });
      return;
    }
    root.innerHTML = items.map((item) => `
      <div class="kn-item">
        <div class="kn-item-main">
          <div class="kn-item-title">${esc(item.name)}<span class="kn-kind">${esc(kindLabel(item.kind))}</span></div>
          <div class="kn-item-meta">来源：${esc(item.source || '本地知识库')}${item.path ? ' · ' + esc(item.path) : ''} · 更新 ${esc(timeText(item.updated_at_ms))}${item.kind === 'memory' ? ' · 层级 ' + esc(item.level === 'project' ? '项目' : '用户') : ''}</div>
          <div class="kn-item-snippet">${esc(item.snippet)}</div>
        </div>
        <div class="kn-item-actions"><button class="kn-btn danger btn btn-danger-soft" data-item-delete="${esc(item.item_id)}">删除</button></div>
      </div>`).join('') + abnormal.map((file) => `
      <div class="kn-item">
        <div class="kn-item-main">
          <div class="kn-item-title">${esc(file.rel_path || file.name)}<span class="kn-kind">${esc(STATUS_LABEL[file.status] || file.status)}</span></div>
          <div class="kn-item-meta">${esc(file.ext)} · ${file.size} 字节 · 修改 ${esc(timeText(file.mtime_ms))}</div>
          <div class="kn-item-snippet">${esc(file.error || '这个文件还没收录成功，暂时搜不到它的内容。')}</div>
        </div>
      </div>`).join('');
    $$('[data-item-delete]', root).forEach((button) => button.onclick = async () => {
      try { await invoke('knowledge_delete_item', { itemId: button.dataset.itemDelete }); toast('已删除这条收录，原文件未改动'); await refreshAll(); }
      catch (error) { toast(String(error)); }
    });
  }

  function renderSearch(root, result) {
    if (!result.hits.length) { root.innerHTML = '<div class="kn-empty">没有匹配的知识条目。</div>'; return; }
    root.innerHTML = `<div class="kn-summary">${result.vector_enabled ? '全文 + 语义搜索' : '全文搜索'} · 找到 ${result.hits.length} 条</div>` + result.hits.map((hit) => `
      <div class="kn-hit">
        <div class="kn-hit-head"><span class="kn-hit-name">《${esc(hit.name)}》</span><span class="kn-score">相关度 ${Number(hit.score || 0).toFixed(2)}</span></div>
        <div class="kn-hit-meta">出处：${esc(hit.source || '本地知识库')}${hit.path ? ' · ' + esc(hit.path) : ''} · ${esc(kindLabel(hit.kind))}${hit.source_time_ms ? ' · ' + esc(timeText(hit.source_time_ms)) : ''}</div>
        <div class="kn-hit-snippet">${esc(hit.snippet)}</div>
      </div>`).join('');
  }

  let searchTimer = null;
  $('#knSearch').addEventListener('input', () => {
    clearTimeout(searchTimer);
    searchTimer = setTimeout(async () => {
      const query = $('#knSearch').value.trim();
      state.query = query;
      const root = $('#knList');
      if (!query) {
        renderItems(root);
        return;
      }
      try {
        const result = await invoke('knowledge_search', { query, limit: 20, includeConversation: true });
        renderSearch(root, result);
      } catch (error) { toast(String(error)); }
    }, 220);
  });

  /* ---------- add folder / item ---------- */
  $('#knAddFolder').onclick = () => {
    openModal('添加关注文件夹', `
      <p class="kn-sub">填写本机文件夹的完整路径。放入 Word、Excel、PDF、PPT 或文本文件会自动收录；图片里的文字暂时识别不了，会如实标注；删除或修改文件会同步更新，不会删改原文件。</p>
      <div class="kn-field"><label>文件夹路径</label><input id="knFolderPath" placeholder="例如：D:\\资料\\项目文档"></div>
      <div class="kn-actions"><button class="kn-btn btn btn-secondary" id="knCancel">取消</button><button class="kn-btn primary btn btn-primary" id="knFolderSave">添加并收录</button></div>`);
    $('#knCancel').onclick = closeModal;
    $('#knFolderSave').onclick = async () => {
      const path = $('#knFolderPath').value.trim();
      if (!path) { toast('请填写文件夹路径'); return; }
      try {
        const view = await invoke('knowledge_add_folder', { path });
        toast(`已添加关注文件夹：${view.indexed_count}/${view.file_count} 个文件已收录`);
        closeModal();
        await refreshAll();
      } catch (error) { toast(String(error)); }
    };
    $('#knFolderPath').focus();
  };

  $('#knUpload').onclick = () => $('#knUploadInput').click();
  $('#knUploadInput').onchange = async () => {
    const input = $('#knUploadInput');
    const files = Array.from(input.files || []);
    if (!files.length) return;
    let saved = 0;
    const failures = [];
    for (const file of files) {
      try {
        const bytes = new Uint8Array(await file.arrayBuffer());
        let binary = '';
        const step = 0x8000;
        for (let i = 0; i < bytes.length; i += step) binary += String.fromCharCode.apply(null, bytes.subarray(i, i + step));
        await invoke('knowledge_import_document', { name: file.name, base64: btoa(binary) });
        saved += 1;
      } catch (error) {
        failures.push(file.name + '：' + String(error));
      }
    }
    input.value = '';
    if (saved) toast('已上传并收录 ' + saved + ' 份文档');
    if (failures.length) toast('上传失败：' + failures.slice(0, 2).join('；'));
    await refreshAll();
  };

  $('#knAddItem').onclick = () => {
    openModal('手动添加知识条目', `
      <div class="kn-field"><label>名称</label><input id="knItemName" maxlength="200" placeholder="例如：项目部署约定"></div>
      <div class="kn-field"><label>内容</label><textarea id="knItemContent" placeholder="写入要长期保留的知识或约定"></textarea></div>
      <div class="kn-field"><label>层级</label><select id="knItemLevel"><option value="user">用户级（所有对话可用）</option><option value="project">项目级（指定项目可用）</option></select></div>
      <div class="kn-field"><label>项目 ID（项目级时填写）</label><input id="knItemProject" placeholder="例如：project-1"></div>
      <div class="kn-actions"><button class="kn-btn btn btn-secondary" id="knCancel">取消</button><button class="kn-btn primary btn btn-primary" id="knItemSave">保存</button></div>`);
    $('#knCancel').onclick = closeModal;
    $('#knItemSave').onclick = async () => {
      try {
        await invoke('knowledge_add_item', {
          name: $('#knItemName').value.trim(),
          content: $('#knItemContent').value.trim(),
          level: $('#knItemLevel').value,
          projectId: $('#knItemProject').value.trim()
        });
        toast('知识条目已保存，可以搜索到了');
        closeModal();
        await refreshAll();
      } catch (error) { toast(String(error)); }
    };
    $('#knItemName').focus();
  };

  /* ---------- conflicts ---------- */
  function renderConflictsBadge(count) {
    const badge = $('#knConflictBadge');
    if (badge) badge.textContent = String(count || 0);
  }
  $('#knConflicts').onclick = async () => {
    try {
      const conflicts = await invoke('knowledge_conflicts', { includeResolved: false });
      openModal('待确认冲突', conflicts.length ? conflicts.map((item) => `
        <div class="kn-conflict">
          <div class="kn-conflict-old">旧事实：${esc(item.old_text)}</div>
          <div class="kn-conflict-new">新事实：${esc(item.new_content)}</div>
          <div class="kn-conflict-meta">来源：${esc(item.source)} · 层级：${esc(item.level === 'project' ? '项目' : '用户')} · ${esc(timeText(item.created_at_ms))}</div>
          <div class="kn-conflict-actions">
            <button class="kn-btn btn btn-secondary" data-conflict-old="${item.id}">保留旧</button>
            <button class="kn-btn primary btn btn-primary" data-conflict-new="${item.id}">保留新</button>
          </div>
        </div>`).join('') : '<div class="kn-empty">没有待确认冲突。</div>', true);
      $$('[data-conflict-old]').forEach((button) => button.onclick = async () => {
        try { await invoke('knowledge_resolve_conflict', { id: Number(button.dataset.conflictOld), keepNew: false }); toast('已保留旧事实，新事实未写入'); closeModal(); await refreshAll(); }
        catch (error) { toast(String(error)); }
      });
      $$('[data-conflict-new]').forEach((button) => button.onclick = async () => {
        try { await invoke('knowledge_resolve_conflict', { id: Number(button.dataset.conflictNew), keepNew: true }); toast('已保留新事实并更新记忆'); closeModal(); await refreshAll(); }
        catch (error) { toast(String(error)); }
      });
    } catch (error) { toast(String(error)); }
  };

  /* ---------- reports / organize ---------- */
  function reportHtml(report) {
    const s = report.stats || {};
    return `<div class="kn-report"><h3>${esc(report.trigger)} · ${esc(timeText(report.at_ms))}</h3>
      <p>${esc(report.summary)}</p>
      <div class="kn-stats">去重 ${s.duplicates_removed || 0} · 合并 ${s.merged || 0} · 摘要 ${s.summaries_created || 0} · 实体 ${s.entities_indexed || 0} · 关系 ${s.relations_indexed || 0} · 过期清理 ${s.expired_removed || 0} · 记忆去重 ${s.memories_merged || 0}</div></div>`;
  }
  async function showReports() {
    try {
      const reports = await invoke('knowledge_reports', { limit: 30 });
      openModal('整理报告', reports.length ? reports.map(reportHtml).join('') : '<div class="kn-empty">还没有整理报告。点击「立即整理」生成第一份报告。</div>', true);
    } catch (error) { toast(String(error)); }
  }
  $('#knReports').onclick = showReports;
  $('#knOrganize').onclick = async () => {
    const button = $('#knOrganize');
    button.disabled = true;
    button.textContent = '整理中…';
    try {
      const report = await invoke('knowledge_organize_now');
      toast('整理完成：' + report.summary);
      await refreshAll();
      openModal('整理报告', reportHtml(report), true);
    } catch (error) { toast(String(error)); }
    finally { button.disabled = false; button.textContent = '立即整理'; }
  };

  /* ---------- + 菜单：从资料库选择 ---------- */
  document.addEventListener('click', (event) => {
    const row = event.target.closest('.plus-sub-item');
    if (!row || !row.textContent.includes('从资料库选择')) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    openLibraryPicker();
  }, true);

  async function openLibraryPicker() {
    try {
      const items = await invoke('knowledge_list', { query: '', limit: 300 });
      openModal('从知识库/资料库选择引用', items.length ? items.map((item) => `
        <div class="kn-item">
          <div class="kn-item-main">
            <div class="kn-item-title">${esc(item.name)}<span class="kn-kind">${esc(kindLabel(item.kind))}</span></div>
            <div class="kn-item-meta">来源：${esc(item.source || '本地知识库')}${item.path ? ' · ' + esc(item.path) : ''}</div>
            <div class="kn-item-snippet">${esc(item.snippet)}</div>
          </div>
          <div class="kn-item-actions"><button class="kn-btn primary btn btn-primary" data-pick-item="${esc(item.item_id)}">引用</button></div>
        </div>`).join('') : '<div class="kn-empty">知识库为空，请先添加资料。</div>', true);
      $$('[data-pick-item]').forEach((button) => button.onclick = () => {
        window.__yanbanLibraryIds.add(button.dataset.pickItem);
        closeModal();
        if (typeof window.closePlusMenus === 'function') window.closePlusMenus();
        toast('已引用该资料；发送时自动带上命中片段并标注出处');
      });
    } catch (error) { toast(String(error)); }
  }

  if (tauri.event && tauri.event.listen) {
    tauri.event.listen('yanban://knowledge/changed', () => {
      if (page.classList.contains('on')) refreshAll().catch(() => {});
    }).catch(() => {});
  }

  // Exposed for verification UI scripts.
  window.__yanbanKnowledge = {
    open: openKnowledgePage,
    refresh: refreshAll,
    state: () => state,
    selected: () => Array.from(window.__yanbanLibraryIds)
  };
})();
