/* 技能仓库（Go/Wails 版）：参考 skills-manager（xingkongliang/skills-manager，
 * 主人 fork）的机制——中央技能库 + skills.sh 市场关键词搜索 + 预览后安装，
 * 图标按来源区分、没有官方图标用首字彩色头像。
 * 覆盖 index.html 写死的假技能清单（假使用量/假安装量/点安装只改本地状态）：
 * 已安装读后端 skill_library 真目录；市场搜索走 /migration/skills/search，
 * 安装走 inspect 预览 → install 真落盘；卸载走 uninstall_skill 真删除。
 * 创建技能走 skill_create（invokeAsst 已接 Wails ecosystem 通道）。 */
(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  let installed = null;      // skill_library 真目录，null=未读到
  let loadError = '';
  let loading = null;
  let market = { q: '', rows: null, error: '', busy: false };
  let marketTimer = null;

  async function eco(action, args) {
    const r = await fetch('/migration/ecosystem', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action }, args || {}))
    });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* 纯文本错误 */ }
    if (!r.ok) throw new Error((data && (data.error || data.reason)) || text.trim() || ('请求失败 ' + r.status));
    return data;
  }

  function rerender() {
    if (window.state && state.view === 'plugins' &&
        typeof plugState !== 'undefined' && plugState.tab === 'skill' &&
        typeof renderPlugins === 'function') renderPlugins();
  }

  async function load() {
    if (loading) return loading;
    loading = (async () => {
      try {
        const data = await eco('skill_library', {});
        installed = data.installed || data.skills || [];
        loadError = '';
      } catch (e) {
        loadError = String(e && e.message || e);
      } finally { loading = null; rerender(); }
    })();
    return loading;
  }

  // 首字彩色头像：与连接器同一规则，不借别家图标。
  function letterIcon(name) {
    const ch = (String(name || '?').trim().charAt(0) || '?').toUpperCase();
    let h = 0; for (const c of String(name || '')) h = (h * 31 + c.codePointAt(0)) % 360;
    return '<span class="plug-icon" style="background:hsl(' + h + ',55%,45%);color:#fff" aria-hidden="true">' +
      esc(ch) + '</span>';
  }
  function sourceLabel(s) {
    if (s.source_kind === 'filesystem') return '本地创建 · ' + (s.scope === 'project' ? '项目级' : '用户级');
    if (s.source) return '来源 ' + s.source;
    return '已安装';
  }
  function installedItem(s) {
    return '<article class="plug-item static">' + letterIcon(s.name || s.id) +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(s.name || s.id) + '</span>' +
      (s.id && s.name && s.id !== s.name ? '<span class="plug-en">' + esc(s.id) + '</span>' : '') + '</div>' +
      '<div class="plug-desc">' + esc(s.description || '') + '</div>' +
      '<div class="plug-meta">' + esc(sourceLabel(s)) +
      (s.enabled === false ? ' · 已停用' : '') +
      (s.scripts && s.scripts.length ? ' · 含脚本（默认不启用）' : '') + '</div></div>' +
      '<div class="plug-side"><button class="plug-uninstall btn btn-danger-soft btn-sm" ' +
      'data-repo-uninstall="' + esc(s.id) + '" aria-label="卸载「' + esc(s.name || s.id) + '」">卸载</button></div></article>';
  }
  function marketItem(m) {
    const done = (installed || []).some((s) => s.id === m.skillId);
    return '<article class="plug-item static">' + letterIcon(m.skillId) +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(m.skillId) + '</span></div>' +
      '<div class="plug-desc">来源 ' + esc(m.source) + '（skills.sh 市场）</div>' +
      '<div class="plug-meta"><a href="' + esc(m.url) + '" target="_blank" rel="noopener noreferrer">查看来源</a></div></div>' +
      '<div class="plug-side">' + (done
        ? '<button class="plug-install done btn btn-secondary btn-sm" disabled>已安装</button>'
        : '<button class="plug-install btn btn-secondary btn-sm" data-repo-install="' + esc(m.skillId) +
          '" data-repo-source="' + esc(m.source) + '">预览与安装</button>') + '</div></article>';
  }

  async function searchMarket(q) {
    if (market.busy && market.q === q) return;
    market = { q, rows: null, error: '', busy: true };
    try {
      const r = await fetch('/migration/skills/search?' + new URLSearchParams({ q }), { cache: 'no-store' });
      if (!r.ok) throw new Error('暂时连不上技能目录（' + r.status + '），请重试');
      const rows = await r.json();
      if (market.q !== q) return;
      market.rows = (rows || []).filter((m) => {
        try {
          const u = new URL(m.url);
          return u.origin === 'https://skills.sh' && u.pathname === '/' + m.source + '/' + m.skillId;
        } catch (e) { return false; }
      });
    } catch (e) {
      if (market.q === q) market.error = String(e && e.message || e);
    } finally {
      if (market.q === q) { market.busy = false; rerender(); }
    }
  }

  // 覆盖假渲染：已安装=真目录；搜索词≥2 字时同时搜 skills.sh 市场。
  window.renderSkills = function (q) {
    if (!installed) {
      load();
      return '<section><div class="cn-empty">' +
        (loadError ? '技能库读取失败：' + esc(loadError) + '。点其他页签再回来可重试。'
                   : '正在读取技能库…') + '</div></section>';
    }
    const match = (s) => !q ||
      ((s.name || '') + (s.id || '') + (s.description || '') + (s.source || '')).toLowerCase().indexOf(q) !== -1;
    const mine = installed.filter(match);
    let html = '<section><div class="plug-sec-head"><h2>已安装</h2>' +
      '<button class="plug-sec-action" data-skill-create>' +
      (typeof ICONS !== 'undefined' ? ICONS.plus : '') + '创建技能</button></div>' +
      (mine.length
        ? '<div class="plug-grid">' + mine.map(installedItem).join('') + '</div>'
        : '<div class="plug-empty-note">' +
          (q ? '已安装里没有匹配的技能。' : '还没有安装技能。在上方搜索框输入关键词搜技能仓库，或点「创建技能」自己写一个。') +
          '</div>') + '</section>';
    if (q && q.length >= 2) {
      if (market.q !== q) {
        clearTimeout(marketTimer);
        marketTimer = setTimeout(() => searchMarket(q), 350);
      }
      html += '<section><div class="plug-sec-head"><h2>技能仓库（skills.sh）</h2></div>' +
        (market.q === q && market.rows
          ? (market.rows.length
              ? '<div class="plug-grid">' + market.rows.map(marketItem).join('') + '</div>'
              : '<div class="plug-empty">仓库里没有找到匹配的技能，试试其他关键词。</div>')
          : '<div class="cn-empty">' + esc(market.q === q && market.error ? market.error : '正在搜索技能仓库…') + '</div>') +
        '</section>';
    } else if (!q) {
      html += '<section><div class="cn-empty">在上方搜索框输入至少两个字，搜索 skills.sh 技能仓库并安装；' +
        '也可以用右上角添加菜单从文件、文件夹或 Git 仓库安装。</div></section>';
    }
    return html;
  };

  // 预览与安装：先 inspect 读 SKILL.md 全文给主人看，确认后 install 真落盘。
  async function previewInstall(id, source, btn) {
    btn.disabled = true;
    try {
      const q = new URLSearchParams({ id, source });
      const r = await fetch('/migration/skills/inspect?' + q, { cache: 'no-store' });
      if (!r.ok) throw new Error(r.status === 422 ? '该技能包含不支持的附件或脚本'
        : r.status === 404 ? '未找到支持的技能文件' : '暂时读不到技能来源，请重试');
      const data = await r.json();
      if (typeof data.Text !== 'string') throw new Error('技能预览内容为空');
      openPlugModal(
        '<h3 style="margin:0 32px 4px 0">安装技能「' + esc(id) + '」</h3>' +
        '<p style="margin:0;font-size:13px;opacity:.75">来源 ' + esc(data.Source) +
        ' · 版本 ' + esc(String(data.Revision || '').slice(0, 12)) + '。下面是 SKILL.md 全文，确认后再安装。</p>' +
        '<pre style="white-space:pre-wrap;word-break:break-word;max-height:46vh;overflow:auto;' +
        'background:var(--hover);border-radius:10px;padding:12px;font-size:12.5px;line-height:1.6">' +
        esc(data.Text) + '</pre>' +
        '<p class="cn-error" id="repoInstallError" role="alert"></p>' +
        '<div class="plug-modal-actions">' +
        '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
        '<button type="button" class="plug-btn-primary btn btn-primary" data-plug-primary id="repoInstallGo">确认安装</button></div>',
        '安装技能「' + id + '」');
      document.getElementById('repoInstallGo').addEventListener('click', async (e) => {
        const go = e.currentTarget;
        go.disabled = true; go.textContent = '安装中…';
        try {
          const r2 = await fetch('/migration/skills/install', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ Source: data.Source, ID: data.ID, Revision: data.Revision, Digest: data.Digest })
          });
          if (!r2.ok) throw new Error(r2.status === 409 ? '已安装，或来源已变化。请重新搜索'
            : r2.status === 422 ? '该技能包含不支持的附件或脚本' : '安装失败，请重试');
          closePlugModal();
          await load();
          if (typeof toast === 'function') toast('技能「' + id + '」已安装，可在对话里选用');
        } catch (err) {
          go.disabled = false; go.textContent = '确认安装';
          document.getElementById('repoInstallError').textContent = String(err && err.message || err);
        }
      });
    } catch (err) {
      if (typeof toast === 'function') toast('安装失败：' + String(err && err.message || err));
    } finally { btn.disabled = false; }
  }

  document.addEventListener('click', (e) => {
    const ins = e.target.closest && e.target.closest('[data-repo-install]');
    if (ins) { previewInstall(ins.dataset.repoInstall, ins.dataset.repoSource, ins); return; }
    const un = e.target.closest && e.target.closest('[data-repo-uninstall]');
    if (un) {
      const id = un.dataset.repoUninstall;
      un.disabled = true;
      eco('uninstall_skill', { skill_id: id })
        .then(async () => {
          await load();
          if (typeof toast === 'function') toast('已卸载技能「' + id + '」');
        })
        .catch((err) => {
          un.disabled = false;
          if (typeof toast === 'function') toast('卸载失败：' + String(err && err.message || err));
        });
    }
  });

  load();
})();
