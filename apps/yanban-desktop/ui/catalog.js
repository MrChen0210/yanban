/* 云端目录组件（第 4 项）：桌面与安卓共用。
 * 目录层 + 按需下载 + 注入入口。真正的下载/校验/注入在 Rust（catalog_ipc）。
 * 状态真实：未下载 / 下载中 / 已下载 / 失败+原因；目录不可达时如实报错并可本地导入。
 * 个人包在未接入账号前门控，显示「个人包需登录（待接入微信账号）」。 */
(() => {
  const make = (tag, text, cls) => { const n = document.createElement(tag); if (text !== undefined) n.textContent = text; if (cls) n.className = cls; return n; };
  const fmtSize = n => n >= 1048576 ? (n / 1048576).toFixed(1) + ' MiB' : n >= 1024 ? (n / 1024).toFixed(1) + ' KiB' : (n || 0) + ' B';
  const KIND = { expert: '专家', skill: '技能', connector: '连接器' };
  const STATE = { absent: '未下载', partial: '未完成', downloaded: '已下载', downloading: '下载中', failed: '失败' };
  const ipc = async (cmd, args) => {
    if (!(window.__TAURI__ && window.__TAURI__.core)) throw new Error('当前环境未连接桌面核心');
    return window.__TAURI__.core.invoke(cmd, args || {});
  };

  function section(scope) {
    const root = make('section', undefined, 'cloud-catalog');
    root.dataset.scope = scope || '';
    root.id = 'cloud-catalog-' + (scope || 'all');

    const head = make('div', undefined, 'cc-head');
    const h = make('div');
    h.append(make('h2', '云端目录'), make('p', '按需下载专家/技能/连接器：仅下载所需条目并校验 SHA256，本地缓存；内置作为离线兜底，本地导入始终可用。', 'cc-desc'));
    const actions = make('div', undefined, 'cc-actions');
    const urlInput = make('input'); urlInput.type = 'url'; urlInput.className = 'cc-url';
    urlInput.setAttribute('aria-label', '云端目录地址'); urlInput.placeholder = '云端目录 URL（默认 GitHub Release）';
    const fetchBtn = make('button', '获取目录', 'cc-button'); fetchBtn.type = 'button';
    actions.append(urlInput, fetchBtn); head.append(h, actions);

    const status = make('p', '', 'cc-status'); status.setAttribute('role', 'status');
    const banner = make('div'); banner.hidden = true;
    const list = make('div', undefined, 'cc-list');
    root.append(head, status, banner, list);

    let current = null;
    function setStatus(text, isError) { status.textContent = text || ''; status.classList.toggle('error', !!isError); }
    function showBanner(source, message) {
      banner.className = 'cc-banner';
      if (source === 'cache') { banner.hidden = false; banner.classList.add('cache'); banner.textContent = message || '目录不可达，展示上次缓存。'; }
      else if (source === 'none') { banner.hidden = false; banner.classList.add('none'); banner.textContent = message || '尚无云端目录；可从本地导入。'; }
      else { banner.hidden = true; banner.textContent = ''; }
    }

    function renderErrorCard(message) {
      list.replaceChildren();
      const empty = make('div', undefined, 'cc-empty');
      empty.append(make('p', '目录不可达或无条目：' + message), make('p', '可重试，或直接在下方「本地导入 / 自定义」中使用现有能力。'));
      list.append(empty);
    }

    function render(view) {
      current = view || current;
      if (!current) return;
      showBanner(current.source, current.message);
      if (!current.items || !current.items.length) {
        renderErrorCard(current.message || '暂无条目');
        return;
      }
      list.replaceChildren();
      for (const it of current.items) list.append(card(it));
    }

    function actionBtn(label, fn, ghost) {
      const btn = make('button', label, 'cc-button' + (ghost ? ' ghost' : '')); btn.type = 'button';
      btn.onclick = async () => {
        const old = btn.textContent; btn.disabled = true; btn.textContent = '处理中…';
        try { await fn(); } catch (e) { setStatus(String(e && e.message ? e.message : e), true); }
        finally { btn.disabled = false; btn.textContent = old; }
      };
      return btn;
    }

    function card(it) {
      const box = make('article', undefined, 'cc-card'); box.dataset.id = it.id; box.dataset.kind = it.kind;
      const top = make('div', undefined, 'cc-card-top');
      top.append(make('span', KIND[it.kind] || it.kind, 'cc-kind'), make('span', it.category || '', 'cc-cat'));
      box.append(top, make('h3', it.name), make('p', it.description || '', 'cc-item-desc'));
      const meta = make('div', undefined, 'cc-meta');
      meta.append(make('span', '许可 ' + (it.license || '未知')), make('span', fmtSize(it.size)), make('span', it.visibility === 'personal' ? '个人包' : '公开'));
      box.append(meta);
      box.append(make('span', STATE[it.state] || it.state, 'cc-state ' + (it.state || 'absent')));

      if (it.personal_gated) {
        box.append(make('p', it.reason || '个人包需登录（待接入微信账号）', 'cc-reason'));
        const useBtn = make('button', '使用', 'cc-button'); useBtn.disabled = true; useBtn.type = 'button';
        box.append(useBtn);
        return box;
      }
      const row = make('div', undefined, 'cc-card-actions');
      if (it.state === 'downloaded') {
        row.append(actionBtn('使用', () => use(it)));
        row.append(actionBtn('移除缓存', () => remove(it), true));
      } else {
        row.append(actionBtn(it.state === 'partial' ? '继续下载' : '下载', () => download(it)));
      }
      box.append(row);
      return box;
    }

    async function download(it) {
      it.state = 'downloading'; render(current);
      setStatus('正在下载「' + it.name + '」（流式 + SHA256 校验，支持断点续传）…');
      const view = await ipc('catalog_download', { entryId: it.id });
      render(view); setStatus('已下载「' + it.name + '」到本地缓存');
    }
    async function remove(it) {
      const view = await ipc('catalog_remove', { entryId: it.id });
      render(view); setStatus('已移除「' + it.name + '」缓存');
    }
    async function use(it) {
      setStatus('正在注入「' + it.name + '」…');
      const r = await ipc('catalog_use', { entryId: it.id });
      setStatus(r.message || ('已注入「' + it.name + '」'));
      try { const v = await ipc('catalog_view'); render(v); } catch (_) {}
      window.dispatchEvent(new CustomEvent('catalog-used', { detail: r }));
    }

    async function refresh() {
      try { const v = await ipc('catalog_view'); render(v); if (v.source === 'none') setStatus('尚未获取云端目录。点击「获取目录」，或直接从本地导入。'); }
      catch (e) { setStatus('尚未获取云端目录。点击「获取目录」，或直接从本地导入。'); renderErrorCard('尚未获取目录'); }
    }
    async function fetchCatalog() {
      const url = urlInput.value.trim();
      fetchBtn.disabled = true; const old = fetchBtn.textContent; fetchBtn.textContent = '获取中…';
      setStatus('正在获取目录（含超时与失败重试）…');
      try {
        const v = await ipc('catalog_fetch', { url: url || null });
        render(v);
        setStatus(v.source === 'remote' ? ('目录获取成功，共 ' + v.item_count + ' 条') : (v.message || '已载入缓存'));
      } catch (e) {
        setStatus('目录不可达：' + String(e && e.message ? e.message : e) + '（可从本地导入）', true);
        renderErrorCard(String(e && e.message ? e.message : e));
      } finally { fetchBtn.disabled = false; fetchBtn.textContent = old; }
    }
    fetchBtn.onclick = fetchCatalog;

    async function init() {
      try { const s = await ipc('catalog_settings'); if (!urlInput.value) urlInput.value = s.url || ''; } catch (_) {}
      await refresh();
    }
    init();
    return root;
  }

  window.CloudCatalog = { section, refreshAll() { document.querySelectorAll('.cloud-catalog').forEach(() => {}); } };
})();
