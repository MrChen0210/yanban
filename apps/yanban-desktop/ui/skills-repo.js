/* 技能仓库（Go/Wails 版）：真目录 + 启停/自动匹配/选用/调用/预览安装/卸载。
 * 机制参考 skills-manager（市场搜索 → SKILL.md 预览 → 确认安装）与 ZCode 开关样式；
 * 所有状态以 skill_library 回读为准，重启后从 enabled/auto_match 恢复。 */
(() => {
  'use strict';
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  let installed = null;
  let loadError = '';
  let loading = null;
  let pageError = '';
  const busyIds = new Set();
  let market = { q: '', rows: null, error: '', busy: false };
  let marketTimer = null;

  async function eco(action, args) {
    const r = await fetch('/migration/ecosystem', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action }, args || {}))
    });
    const text = await r.text();
    let data = null; try { data = JSON.parse(text); } catch (e) { /* 纯文本错误 */ }
    if (!r.ok) {
      const msg = (data && (data.error || data.message || data.reason)) || text.trim() || ('请求失败 ' + r.status);
      throw new Error(msg + (data && data.error_code ? '（' + data.error_code + '）' : '') + (data && data.next_step ? '；' + data.next_step : ''));
    }
    if (data && data.pending_authorization) throw new Error('操作待授权，尚未执行');
    if (data && data.error && data.ok === false) throw new Error(String(data.error));
    return data;
  }

  function rerender() {
    if (window.state && state.view === 'plugins' &&
        typeof plugState !== 'undefined' && plugState.tab === 'skill' &&
        typeof renderPlugins === 'function') renderPlugins();
  }

  async function load(force) {
    if (loading && !force) return loading;
    if (loading) await loading.catch(() => {});
    loading = (async () => {
      try {
        const data = await eco('skill_library', {});
        installed = data.installed || data.skills || [];
        window.__YANBAN_SKILLS__ = installed;
        loadError = '';
      } catch (e) {
        loadError = String(e && e.message || e);
      } finally { loading = null; rerender(); if (window.__refreshPlusMenus) window.__refreshPlusMenus(); }
    })();
    return loading;
  }
  window.__reloadSkillLibrary = () => load(true);

  function letterIcon(name) {
    const ch = (String(name || '?').trim().charAt(0) || '?').toUpperCase();
    let h = 0; for (const c of String(name || '')) h = (h * 31 + c.codePointAt(0)) % 360;
    return '<span class="plug-icon sk-avatar" style="background:hsl(' + h + ',55%,45%);color:#fff" aria-hidden="true">' +
      esc(ch) + '</span>';
  }
  function sourceLabel(s) {
    if (s.source_kind === 'filesystem') return '本地创建 · ' + (s.scope === 'project' ? '项目级' : '用户级');
    if (s.source) return '来源 ' + s.source;
    return '已安装';
  }
  function switchHtml(id, kind, on, label, disabled) {
    return '<button type="button" class="sk-switch' + (on ? ' on' : '') + '" role="switch" aria-checked="' + (!!on) + '" aria-label="' + esc(label) + '" ' +
      (disabled ? 'disabled ' : '') + 'data-sk-act="' + kind + '" data-sk-id="' + esc(id) + '">' +
      '<span class="sk-knob"></span></button>';
  }
  function installedItem(s) {
    const dis = busyIds.has(s.id);
    const enabled = s.enabled !== false;
    return '<article class="plug-item static sk-card">' + letterIcon(s.name || s.id) +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(s.name || s.id) + '</span>' +
      (s.id && s.name && s.id !== s.name ? '<span class="plug-en">' + esc(s.id) + '</span>' : '') +
      (!enabled ? '<span class="sk-off-tag">已停用</span>' : '') +
      (s.selected ? '<span class="sk-sel-tag">已选用</span>' : '') + '</div>' +
      '<div class="plug-desc">' + esc(s.description || '') + '</div>' +
      '<div class="plug-meta">' + esc(sourceLabel(s)) +
      (s.scripts && s.scripts.length ? ' · 含脚本（默认不启用）' : '') + '</div>' +
      '<div class="sk-ctrl-row">' +
      '<span class="sk-ctrl-item">' + switchHtml(s.id, 'enabled', enabled, (enabled ? '停用' : '启用') + '「' + (s.name || s.id) + '」', dis) + '<small>启用</small></span>' +
      '<span class="sk-ctrl-item">' + switchHtml(s.id, 'auto_match', !!s.auto_match, '自动匹配「' + (s.name || s.id) + '」', dis || !enabled) + '<small>自动匹配</small></span>' +
      '<button type="button" class="btn btn-secondary btn-sm sk-mini-btn" data-sk-act="select" data-sk-id="' + esc(s.id) + '"' + (dis || !enabled ? ' disabled' : '') + '>' + (s.selected ? '取消选用' : '选用') + '</button>' +
      '<button type="button" class="btn btn-secondary btn-sm sk-mini-btn" data-sk-act="invoke" data-sk-id="' + esc(s.id) + '"' + (dis || !enabled ? ' disabled' : '') + '>调用</button>' +
      '</div></div>' +
      '<div class="plug-side"><button class="plug-uninstall btn btn-danger-soft btn-sm" data-sk-act="uninstall" data-sk-id="' + esc(s.id) + '"' + (dis ? ' disabled' : '') + ' aria-label="卸载「' + esc(s.name || s.id) + '」">卸载</button></div></article>';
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
      const text = await r.text();
      let rows = null; try { rows = JSON.parse(text); } catch (e) { /* HTML 404 */ }
      if (!r.ok || !Array.isArray(rows)) {
        throw new Error((rows && rows.error) || (r.status === 404 ? '未连接桌面核心（技能市场接口不可用）' : '暂时连不上技能目录（' + r.status + '），请重试'));
      }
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

  window.renderSkills = function (q) {
    if (!installed) {
      load();
      return '<section><div class="cn-empty">' +
        (loadError ? '技能库读取失败：' + esc(loadError) + '（未连接桌面核心时不会展示假技能）' +
          '<div style="margin-top:10px"><button type="button" class="btn btn-secondary btn-sm" data-sk-act="reload">重新读取</button></div>'
                   : '正在读取技能库…') + '</div></section>';
    }
    const match = (s) => !q ||
      ((s.name || '') + (s.id || '') + (s.description || '') + (s.source || '')).toLowerCase().indexOf(q) !== -1;
    const mine = installed.filter(match);
    let html = '<section><div class="plug-sec-head"><h2>已安装（' + installed.length + '）</h2>' +
      '<button class="plug-sec-action" data-skill-create>' +
      (typeof ICONS !== 'undefined' ? ICONS.plus : '') + '创建技能</button></div>' +
      (pageError ? '<p class="cn-error sk-page-err" role="alert">' + esc(pageError) + '</p>' : '') +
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
    }
    return html;
  };

  async function previewInstall(id, source, btn) {
    btn.disabled = true;
    try {
      const q = new URLSearchParams({ id, source });
      const r = await fetch('/migration/skills/inspect?' + q, { cache: 'no-store' });
      const text = await r.text();
      let data = null; try { data = JSON.parse(text); } catch (e) { /* */ }
      if (!r.ok || !data || typeof data.Text !== 'string') {
        throw new Error((data && (data.error || data.message)) || (r.status === 422 ? '该技能包含不支持的附件或脚本'
          : r.status === 404 ? '未找到支持的技能文件（或未连接桌面核心）' : '暂时读不到技能来源：HTTP ' + r.status));
      }
      openPlugModal(
        '<h3 style="margin:0 32px 4px 0">安装技能「' + esc(id) + '」</h3>' +
        '<p style="margin:0;font-size:13px;opacity:.75">来源 ' + esc(data.Source) +
        ' · 版本 ' + esc(String(data.Revision || '').slice(0, 12)) + '。下面是 SKILL.md 全文，确认后再安装。</p>' +
        '<pre class="sk-preview-pre">' + esc(data.Text) + '</pre>' +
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
          const t2 = await r2.text();
          let j2 = null; try { j2 = JSON.parse(t2); } catch (err) { /* */ }
          if (!r2.ok || (j2 && j2.ok === false)) {
            throw new Error((j2 && (j2.error || j2.message)) || (r2.status === 409 ? '已安装，或来源已变化。请重新搜索' : '安装失败：' + (t2.trim().slice(0, 160) || r2.status)));
          }
          closePlugModal();
          await load(true);
          if (typeof toast === 'function') toast('技能「' + id + '」已安装并落盘');
        } catch (err) {
          go.disabled = false; go.textContent = '确认安装';
          document.getElementById('repoInstallError').textContent = String(err && err.message || err);
        }
      });
    } catch (err) {
      pageError = '安装失败：' + String(err && err.message || err);
      rerender();
      if (typeof toast === 'function') toast(pageError);
    } finally { btn.disabled = false; }
  }

  function invokeSkillInComposer(s) {
    const target = (state.view === 'chat' && typeof dockTa !== 'undefined' && dockTa) || (typeof homeTa !== 'undefined' ? homeTa : null);
    if (!target) { pageError = '找不到输入框，无法填入调用指令'; rerender(); return; }
    const tag = '/' + s.id + ' ';
    if (target.value.indexOf(tag) === -1) target.value = (target.value ? target.value.replace(/\s*$/, '') + ' ' : '') + tag;
    target.dispatchEvent(new Event('input', { bubbles: true }));
    setActiveNav('new'); showView('home'); focusComposer();
    toast('已在输入框填入 ' + tag + '（发送后由后端注入 SKILL.md 正文执行）');
  }

  async function uninstallSkill(id, force, btn) {
    if (!force) {
      const s = (installed || []).find((x) => x.id === id) || {};
      if (!window.confirm('确认卸载技能「' + (s.name || id) + '」？将从本机技能目录删除。')) return;
    }
    btn.disabled = true; pageError = '';
    try {
      await eco('uninstall_skill', { skill_id: id, force: !!force });
      await load(true);
      toast('已卸载技能「' + id + '」');
    } catch (err) {
      const msg = String(err && err.message || err);
      if (!force && /modified|修改/i.test(msg)) {
        if (window.confirm('技能「' + id + '」安装后被修改过。是否强制卸载？（不保留本地改动）')) {
          btn.disabled = false;
          return uninstallSkill(id, true, btn);
        }
      }
      pageError = '卸载「' + id + '」失败：' + msg;
      btn.disabled = false; rerender();
    }
  }

  document.addEventListener('click', async (e) => {
    const ins = e.target.closest && e.target.closest('[data-repo-install]');
    if (ins) { previewInstall(ins.dataset.repoInstall, ins.dataset.repoSource, ins); return; }
    const b = e.target.closest && e.target.closest('[data-sk-act]');
    if (!b) return;
    e.preventDefault(); e.stopPropagation();
    const act = b.dataset.skAct, id = b.dataset.skId;
    if (act === 'reload') { load(true); return; }
    if (act === 'uninstall') { uninstallSkill(id, false, b); return; }
    const s = (installed || []).find((x) => x.id === id);
    if (!s || busyIds.has(id)) return;
    if (act === 'invoke') { invokeSkillInComposer(s); return; }
    pageError = '';
    busyIds.add(id); rerender();
    try {
      if (act === 'enabled' || act === 'auto_match') {
        const next = act === 'enabled' ? !(s.enabled !== false) : !s.auto_match;
        await eco('set_skill_enabled', { skill_id: id, [act]: next });
      } else if (act === 'select') {
        await eco('select_skill', { skill_id: id, selected: !s.selected });
      }
      await load(true);
      if (act === 'select') toast(s.selected ? '已取消选用「' + (s.name || id) + '」' : '已选用「' + (s.name || id) + '」（后端在对话中注入 SKILL.md）');
    } catch (err) {
      pageError = '操作「' + (s.name || id) + '」失败：' + String(err && err.message || err);
      try { await load(true); } catch (_) {}
      rerender();
    } finally { busyIds.delete(id); rerender(); }
  }, true);

  load();
})();
