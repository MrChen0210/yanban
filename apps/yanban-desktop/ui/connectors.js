/* 连接器页（Go/Wails 版）：数据与状态全部来自后端 /migration/connectors，
 * 不再用 index.html 里写死的假状态（假「已连接」、900ms 假连接）。
 * 内置五家（GitHub/腾讯文档/QQ 邮箱/CloudBase/REA）后端均已真接通
 * （availability=available）：密钥字段可填、DPAPI 加密保存（留空不改
 * 已存密钥），可启用/停用，能授权的点「去授权」真打开授权页。
 * 后端若把某家标 coming_soon，前端明示「即将推出」、不能启用、
 * 密钥不收集（后端同样拒收）；目录还没读到时只标读取中/读取失败，
 * 不冒充「即将推出」。
 * 尺寸见 connectors.css，与插件页专家/技能同一套。 */
(() => {
  'use strict';
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  const ICON_KEY = { 'github': 'github', 'tencent-docs': 'txdoc', 'qq-mail': 'qqmail', 'tencent-cloudbase': 'cloudbase', 'rea-reverse': 'rea' };
  // REA 图标为研伴自绘（放大镜+二进制），不复制上游 Logo。
  const REA_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="#171717"/><circle cx="10.5" cy="10.5" r="5.5" fill="none" stroke="#fff" stroke-width="2"/><path d="M14.8 14.8 20 20" stroke="#fff" stroke-width="2" stroke-linecap="round"/><text x="10.5" y="13" font-size="6" fill="#fff" text-anchor="middle" font-family="monospace">01</text></svg>';
  // 图标逐个对齐：内置五家用各自品牌图标；自定义连接器没有官方图标时
  // 用名称首字彩色头像，绝不借别家图标张冠李戴、也不留空白。
  const letterIcon = (name) => {
    const ch = (String(name || '?').trim().charAt(0) || '?').toUpperCase();
    let h = 0; for (const c of String(name || '')) h = (h * 31 + c.codePointAt(0)) % 360;
    return '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="hsl(' +
      h + ',55%,45%)"/><text x="12" y="16.5" font-size="11" font-weight="600" fill="#fff" ' +
      'text-anchor="middle" font-family="system-ui,sans-serif">' + esc(ch) + '</text></svg>';
  };
  const iconOf = (c) => c.id === 'tencent-ses' && window.YanbanSesMail ? window.YanbanSesMail.iconSvg
    : c.id === 'rea-reverse' ? REA_ICON
    : ((typeof CONN_ICONS !== 'undefined' && CONN_ICONS[ICON_KEY[c.id] || c.id]) || letterIcon(c.name));
  let cache = null;      // 后端目录（含每项配置状态），null=未读到
  let loadError = '';
  let loading = null;

  async function api(body) {
    const r = await fetch('/migration/connectors', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    });
    const data = await r.json().catch(() => null);
    if (!r.ok) throw new Error((data && (data.error || data.reason)) || ('请求失败 ' + r.status));
    return data;
  }

  function syncPlusMenu() {
    // 输入框 + 菜单里的连接器行同样不许假装已连接/可切换。
    if (typeof PLUS_GROUPS !== 'undefined') {
      PLUS_GROUPS.forEach((g) => {
        if (g.id === 'connector') g.subs.forEach((e) => { e.status = 'connect'; });
      });
    }
    if (typeof refreshConnRows === 'function') refreshConnRows();
  }
  const CONN_ICON_TO_ID = { github: 'github', txdoc: 'tencent-docs', qqmail: 'qq-mail', cloudbase: 'tencent-cloudbase', rea: 'rea-reverse' };
  const CONN_LINK_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 14a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 10a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/></svg>';
  // + 菜单连接器行右侧与开关列表一致：启用中为绿色开关，已配置未启用为灰白开关，未接入为「连接」入口。
  window.connStatusHtml = (entry) => {
    const norm = (s) => String(s || '').replace(/\s+/g, '');
    const iconKey = String((entry && entry.icon) || '');
    const mappedId = CONN_ICON_TO_ID[iconKey] || '';
    const c = (cache || []).find((x) => iconKey && (x.id === iconKey || (mappedId && x.id === mappedId)))
      || (cache || []).find((x) => norm(x.name) === norm(entry && entry.name));
    if (!c) return '<span class="conn-soon">' + (loadError ? '读取失败' : '读取中…') + '</span>';
    if (c.availability !== 'available') return '<span class="conn-soon">即将推出</span>';
    if (isConnected(c)) {
      return '<button type="button" class="conn-switch on" role="switch" aria-checked="true" data-conn-toggle="' + esc(c.id) + '" aria-label="停用「' + esc(c.name) + '」" title="已启用，点击停用"></button>';
    }
    if (c.configured || c.authorized) {
      return '<button type="button" class="conn-switch" role="switch" aria-checked="false" data-conn-toggle="' + esc(c.id) + '" aria-label="启用「' + esc(c.name) + '」" title="已配置未启用，点击启用"></button>';
    }
    return '<button type="button" class="conn-connect" data-conn-connect="' + esc(c.id) + '" title="连接「' + esc(c.name) + '」" aria-label="连接「' + esc(c.name) + '」">' + CONN_LINK_SVG + '<span>连接</span></button>';
  };

  async function load(force) {
    if (loading && !force) return loading;
    if (loading) await loading.catch(() => {});
    loading = (async () => {
      try {
        const data = await api({ action: 'list' });
        cache = data.connectors || [];
        loadError = '';
      } catch (e) {
        loadError = String(e && e.message || e);
      } finally {
        loading = null;
        syncPlusMenu();
        if (window.state && state.view === 'plugins' &&
            typeof plugState !== 'undefined' && plugState.tab === 'connector' &&
            typeof renderPlugins === 'function') renderPlugins();
      }
    })();
    return loading;
  }
  window.__reloadConnectors = () => load(true);

  function hasSavedConfig(c) {
    return Object.values(c.values || {}).some((v) => String(v).trim() !== '');
  }
  function metaText(c) {
    if (c.availability !== 'available') {
      return '即将推出 · ' + (hasSavedConfig(c) ? '已保存配置' : '未配置');
    }
    return c.enabled ? '已连接 · 已启用' : c.configured ? '已配置 · 未启用' : '未配置';
  }

  const PLUS_SVG = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>';
  const REFRESH_SVG = '<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 11a8 8 0 0 0-14.9-3M4 5v4h4"/><path d="M4 13a8 8 0 0 0 14.9 3M20 19v-4h-4"/></svg>';

  function isConnected(c) { return !!(c && c.enabled && c.authorized); }

  // 卡片右侧只放一个主操作：未连接是「+」（点一下走网页授权/极简连接），
  // 已连接是一个绿点（+ 刷新小图标），对齐 WorkBuddy 连接器的简洁样式。
  function cardSideHtml(c) {
    if (c.availability !== 'available') return '<span class="cn-soon">即将推出</span>';
    if (isConnected(c)) {
      return '<span class="cn-dot on" title="已连接" aria-label="已连接"></span>' +
        '<button type="button" class="cn-icon-btn" data-conn-refresh="' + esc(c.id) + '" title="刷新连接状态" aria-label="刷新「' + esc(c.name) + '」连接状态">' + REFRESH_SVG + '</button>';
    }
    return '<button type="button" class="cn-add-btn" data-conn-connect="' + esc(c.id) + '" title="连接「' + esc(c.name) + '」" aria-label="连接「' + esc(c.name) + '」">' + PLUS_SVG + '</button>';
  }

  function cardHtml(c) {
    const icon = iconOf(c);
    return '<article class="plug-item cn-item cn-card-v2' + (isConnected(c) ? ' cn-connected' : '') + '" data-connector-id="' + esc(c.id) +
      '" tabindex="0" role="button" aria-label="' + esc('查看连接器「' + c.name + '」详情') + '">' +
      '<span class="conn-tile" aria-hidden="true">' + icon + '</span>' +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(c.name) + '</span>' +
      (c.custom ? '<span class="cn-soon">自定义</span>' : '') + '</div>' +
      '<div class="plug-desc" title="' + esc(c.description || '') + '">' + esc(c.description || '') + '</div></div>' +
      '<div class="cn-side">' + cardSideHtml(c) + '</div></article>';
  }

  /* ---------- 简化连接：点 + 走网页授权/极简表单，连接后显示绿点 ---------- */
  const toastMsg = (m) => { if (typeof toast === 'function') toast(String(m)); };
  const plugIsOpen = () => { const o = document.getElementById('plugOverlay'); return !!(o && o.classList.contains('open')); };

  // 用系统默认浏览器打开 http/https 链接（WebView 里 window.open 打不开系统浏览器）。
  async function openUrlExternally(url) {
    if (!/^https?:\/\//i.test(String(url || ''))) return false;
    try {
      const r = await fetch('/migration/open-url', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url }), cache: 'no-store'
      });
      return !!(r && r.ok);
    } catch (e) { return false; }
  }

  async function refreshConnector(id) {
    await load(true);
    if (typeof renderPlugins === 'function') renderPlugins();
    const c = find(id);
    toastMsg(c && isConnected(c) ? '「' + c.name + '」已连接' : '已刷新连接状态');
  }

  async function enableConnector(c) {
    await api({ action: 'toggle', id: c.id, enabled: true });
    await load(true);
    const now = find(c.id) || c;
    closePlugModal();
    if (typeof renderPlugins === 'function') renderPlugins();
    toastMsg(isConnected(now) ? '已连接「' + c.name + '」' : '已保存「' + c.name + '」配置');
  }

  // GitHub：Device Flow —— 点一下 + 直接用系统浏览器打开 GitHub 授权页（已预填一次性代码），
  // 在浏览器里点一下 Authorize，后台轮询到令牌后自动变绿点。
  // 用户曾经填过的公开 Client ID 记在本地（不是密钥）：断开后重连或更新后仍能一键授权。
  const GH_CID_KEY = 'yb-gh-oauth-client-id';
  async function githubDeviceConnect(c) {
    let start = null;
    try {
      start = await api({ action: 'oauth_device_start', id: 'github' });
    } catch (e) {
      const msg = String(e && e.message || e);
      if (/client_id|Client ID/i.test(msg)) {
        let cached = '';
        try { cached = String(localStorage.getItem(GH_CID_KEY) || '').trim(); } catch (err) {}
        if (cached) {
          try {
            await api({ action: 'configure', id: 'github', values: { client_id: cached } });
            await load(true);
            start = await api({ action: 'oauth_device_start', id: 'github' });
          } catch (e2) { start = null; }
        }
        if (!start) { openGitHubSetupModal(c); return; }
      } else {
        openQuickForm(c, { github: true, hint: msg });
        return;
      }
    }
    if (!start || !start.device_code || !start.user_code) { toastMsg('GitHub 授权发起失败，请稍后再试'); return; }
    const base = String(start.verification_uri || 'https://github.com/login/device');
    const full = String(start.verification_uri_complete ||
      (base + (base.indexOf('?') >= 0 ? '&' : '?') + 'user_code=' + encodeURIComponent(start.user_code)));
    await openUrlExternally(full);
    openPlugModal(
      '<div class="plug-modal-head"><span class="conn-tile" aria-hidden="true">' + iconOf(find('github') || c) + '</span>' +
      '<div><h2>连接 GitHub</h2><div class="plug-modal-meta">已在浏览器打开授权页，点一下 Authorize 即可自动完成</div></div></div>' +
      '<p class="cn-note" id="cnDeviceState" role="status">正在等待浏览器中的 GitHub 授权…</p>' +
      '<details class="cn-device-fallback"><summary>浏览器没有自动填代码？</summary>' +
      '<div class="cn-device-code" id="cnDeviceCode">' + esc(start.user_code) + '</div>' +
      '<p class="cn-note">在授权页输入上面的代码即可。</p></details>' +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnDeviceReopen">重新打开授权页</button>' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>关闭</button></div>' +
      '<p class="cn-note" style="margin:10px 0 0"><button type="button" class="cn-link-btn" id="cnDeviceAdvanced">改用高级配置（Personal Access Token / 回调 / 测试工具）</button></p>',
      '连接 GitHub');
    const myCodeEl = document.getElementById('cnDeviceCode');
    const reopen = document.getElementById('cnDeviceReopen');
    if (reopen) reopen.addEventListener('click', () => openUrlExternally(full));
    const advanced = document.getElementById('cnDeviceAdvanced');
    if (advanced) advanced.addEventListener('click', () => { closePlugModal(); window.openConnectorModal('github'); });
    const stateEl = () => document.getElementById('cnDeviceState');
    let delay = Math.max(5, Number(start.interval) || 5) * 1000;
    const deadline = Date.now() + Math.min(900, Math.max(60, Number(start.expires_in) || 900)) * 1000;
    let timer = null;
    const stop = () => { if (timer) { clearInterval(timer); timer = null; } };
    const tick = async () => {
      if (!plugIsOpen() || document.getElementById('cnDeviceCode') !== myCodeEl) { stop(); return; }
      if (Date.now() > deadline) { stop(); if (stateEl()) stateEl().textContent = '授权超时，请关闭后重新点 + 连接'; return; }
      try {
        const r = await api({ action: 'oauth_device_poll', id: 'github', device_code: start.device_code });
        if (r && (r.connected || r.authorized)) {
          stop();
          if (stateEl()) stateEl().textContent = '授权成功，正在完成连接…';
          try { await api({ action: 'toggle', id: 'github', enabled: true }); } catch (e) {}
          await load(true);
          closePlugModal();
          if (typeof renderPlugins === 'function') renderPlugins();
          toastMsg('已连接「GitHub」');
          return;
        }
        if (r && r.reason === 'slow_down') {
          const next = Math.max(10, Number(r.interval) || 10) * 1000;
          if (next !== delay) { delay = next; stop(); timer = setInterval(tick, delay); }
        }
      } catch (e) {
        const msg = String(e && e.message || e);
        if (/expired|denied|过期|拒绝|授权失败/i.test(msg)) { stop(); if (stateEl()) stateEl().textContent = msg; }
      }
    };
    timer = setInterval(tick, delay);
  }

  // 首次接入 GitHub 的「一次登记」引导：只填公开的 Client ID 一项，之后永久点一下即可。
  function openGitHubSetupModal(c) {
    const createUrl = 'https://github.com/settings/applications/new?name=' + encodeURIComponent('研伴') +
      '&url=' + encodeURIComponent('https://github.com') + '&callback_url=' + encodeURIComponent('https://github.com');
    openPlugModal(
      '<div class="plug-modal-head"><span class="conn-tile" aria-hidden="true">' + iconOf(c) + '</span>' +
      '<div><h2>连接 GitHub</h2><div class="plug-modal-meta">首次登记一次（约 1 分钟），之后点 + 直接跳授权页</div></div></div>' +
      '<ol class="cn-setup-steps">' +
      '<li><button type="button" class="cn-link-btn" id="cnGhCreate">打开 GitHub 创建应用页</button>（名称已预填），勾选 Enable Device Flow 后点 Register application</li>' +
      '<li>复制页面上的 Client ID，粘贴到下面</li></ol>' +
      '<form id="cnGhSetupForm" class="cn-quick-form">' +
      '<label class="cn-field"><span>GitHub OAuth Client ID</span>' +
      '<input type="text" id="cnGhClientId" placeholder="Iv1.xxxxxxxxxxxxxxxx" autocomplete="off" spellcheck="false"></label>' +
      '<p class="cn-error" id="cnGhSetupErr" role="alert"></p>' +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
      '<button type="submit" class="plug-btn-primary btn btn-primary" id="cnGhSetupSubmit">保存并授权</button></div></form>' +
      '<p class="cn-note">Client ID 是公开标识、不是密钥，只需填这一次。</p>',
      '连接 GitHub');
    const createBtn = document.getElementById('cnGhCreate');
    if (createBtn) createBtn.addEventListener('click', () => { openUrlExternally(createUrl); });
    const form = document.getElementById('cnGhSetupForm');
    if (form) form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const err = document.getElementById('cnGhSetupErr');
      if (err) err.textContent = '';
      const cid = String((document.getElementById('cnGhClientId') || {}).value || '').trim();
      if (!cid) { if (err) err.textContent = '请粘贴 GitHub 创建页上的 Client ID'; return; }
      if (!/^[A-Za-z0-9._-]{6,64}$/.test(cid)) { if (err) err.textContent = 'Client ID 格式看起来不对，应类似 Iv1.xxxxxxxx 或 Ov23li...'; return; }
      const btn = document.getElementById('cnGhSetupSubmit');
      if (btn) btn.disabled = true;
      try {
        try { localStorage.setItem(GH_CID_KEY, cid); } catch (err) {}
        await api({ action: 'configure', id: 'github', values: { client_id: cid } });
        await load(true);
        await githubDeviceConnect(find('github') || c);
      } catch (e) {
        if (err) err.textContent = String(e && e.message || e);
        if (btn) btn.disabled = false;
      }
    });
  }

  // 腾讯文档等 OAuth：打开授权页，授权后把浏览器回调地址粘回来完成连接。
  function openCallbackPasteModal(c, authUrl) {
    openPlugModal(
      '<div class="plug-modal-head"><span class="conn-tile" aria-hidden="true">' + iconOf(c) + '</span>' +
      '<div><h2>连接 ' + esc(c.name) + '</h2><div class="plug-modal-meta">已在浏览器打开授权页</div></div></div>' +
      '<p class="cn-note">在浏览器完成授权后，把跳转后的完整地址（带 code 与 state 的那一串）粘贴到下面，点「完成连接」。</p>' +
      '<form id="cnCbForm" class="cn-quick-form">' +
      '<label class="cn-field"><span>授权后的回调地址</span>' +
      '<input type="url" id="cnCbUrl" placeholder="https://…?code=…&state=…" autocomplete="off" spellcheck="false"></label>' +
      '<p class="cn-error" id="cnCbErr" role="alert"></p>' +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>稍后再填</button>' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnCbReopen">重新打开授权页</button>' +
      '<button type="submit" class="plug-btn-primary btn btn-primary" id="cnCbSubmit">完成连接</button></div></form>',
      '连接「' + c.name + '」');
    const reopenBtn = document.getElementById('cnCbReopen');
    if (reopenBtn) reopenBtn.addEventListener('click', () => openUrlExternally(authUrl));
    document.getElementById('cnCbForm').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const errBox = document.getElementById('cnCbErr');
      errBox.textContent = '';
      const link = String((document.getElementById('cnCbUrl') || {}).value || '').trim();
      if (!link) { errBox.textContent = '请先粘贴浏览器地址栏里的回调链接'; return; }
      const btn = document.getElementById('cnCbSubmit');
      if (btn) btn.disabled = true;
      try {
        await api({ action: 'oauth_callback', id: c.id, redirect_url: link });
        try { await api({ action: 'toggle', id: c.id, enabled: true }); } catch (e) {}
        await load(true);
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        toastMsg('已连接「' + c.name + '」');
      } catch (e) {
        errBox.textContent = String(e && e.message || e);
        if (btn) btn.disabled = false;
      }
    });
  }

  async function startOAuthAuthorize(c) {
    let r;
    try {
      r = await api({ action: 'authorize', id: c.id });
    } catch (e) {
      const msg = String(e && e.message || e);
      if (c.id === 'tencent-docs') { openQuickForm(c, { oauthSetup: true, hint: msg }); return; }
      openQuickForm(c, { github: true, hint: msg });
      return;
    }
    if (!r || !r.authorize_url) { toastMsg('后端没有返回授权地址'); return; }
    if (!(await openUrlExternally(r.authorize_url))) window.open(r.authorize_url, '_blank');
    openCallbackPasteModal(c, r.authorize_url);
  }

  function quickFieldKeys(c, opts) {
    const fields = c.fields || [];
    const pick = (keys) => keys.map((k) => fields.find((f) => f.key === k)).filter(Boolean);
    if (opts.github) return pick(['client_id', 'token']);
    if (opts.oauthSetup) return pick(['app_id', 'auth_url', 'redirect_uri', 'token_url', 'client_secret']);
    const req = fields.filter((f) => f.required);
    return req.length ? req : fields.slice(0, 2);
  }

  // 极简连接弹窗：只列当前连接方式真正需要的字段；其它都收进「高级配置」。
  function openQuickForm(c, opts) {
    opts = opts || {};
    const keys = quickFieldKeys(c, opts);
    const intro = opts.hint ? '<p class="cn-note">' + esc(opts.hint) + '</p>'
      : opts.github ? '<p class="cn-note">填入 GitHub OAuth Client ID 后在浏览器完成授权；也可以只贴 Personal Access Token 直接连接。</p>'
      : opts.oauthSetup ? '<p class="cn-note">填入开放平台应用参数后点「授权」，会打开浏览器授权页。</p>'
      : '<p class="cn-note">填入后用系统凭据库加密保存在本机，点「连接」即可。</p>';
    openPlugModal(
      '<div class="plug-modal-head"><span class="conn-tile" aria-hidden="true">' + iconOf(c) + '</span>' +
      '<div><h2>' + esc(c.name) + '</h2><div class="plug-modal-meta">' + esc(c.description) + '</div></div></div>' +
      intro +
      '<form id="cnQuickForm" class="cn-quick-form">' + keys.map((f) => fieldHtml(c, f)).join('') +
      '<p class="cn-error" id="cnQuickError" role="alert"></p>' +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
      '<button type="button" class="cn-adv-link" data-conn-config="' + esc(c.id) + '">高级配置</button>' +
      '<button type="submit" class="plug-btn-primary btn btn-primary" data-plug-primary id="cnQuickSubmit">' +
      (c.auth_type === 'oauth' ? '授权' : '连接') + '</button></div></form>',
      '连接「' + c.name + '」');
    const form = document.getElementById('cnQuickForm');
    const errBox = document.getElementById('cnQuickError');
    const submit = document.getElementById('cnQuickSubmit');
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      errBox.textContent = '';
      const values = {};
      form.querySelectorAll('[data-cn-field]').forEach((input) => {
        if (input.disabled) return;
        const v = input.value.trim();
        if (input.dataset.cnSecret && v === '') return;
        values[input.dataset.cnField] = v;
      });
      if (submit) submit.disabled = true;
      try {
        const r = await api({ action: 'configure', id: c.id, values });
        const i = cache.findIndex((x) => x.id === c.id);
        const cur = (r && r.connector) || c;
        if (i >= 0) cache[i] = cur;
        if (c.id === 'github') {
          if (values.token && !values.client_id) { await enableConnector(cur); return; }
          closePlugModal();
          await githubDeviceConnect(find(c.id) || cur);
          return;
        }
        if (c.auth_type === 'oauth') { await startOAuthAuthorize(find(c.id) || cur); return; }
        await enableConnector(cur);
      } catch (e2) {
        errBox.textContent = String(e2 && e2.message || e2);
        if (submit) submit.disabled = false;
      }
    });
  }

  async function quickConnect(id) {
    if (!cache) await load();
    const c = find(id);
    if (!c) { toastMsg('连接器目录还没读到，请稍后再试'); return; }
    if (c.availability !== 'available') { toastMsg('「' + c.name + '」即将推出'); return; }
    if (isConnected(c)) { toastMsg('「' + c.name + '」已连接'); return; }
    // 已授权但被手动停用：不重新索要密钥，直接恢复启用；失败再回落到配置表单
    if (c.authorized && !c.enabled) {
      try { await enableConnector(c); }
      catch (err) {
        const msg = String((err && err.message) || err);
        if (/配置|not_configured/.test(msg)) openQuickForm(c, {});
        else toastMsg('启用失败：' + msg);
      }
      return;
    }
    if (c.id === 'tencent-ses' && window.YanbanSesMail) { window.YanbanSesMail.openConnect(c); return; }
    if (c.id === 'github') { await githubDeviceConnect(c); return; }
    if (c.auth_type === 'oauth') { await startOAuthAuthorize(c); return; }
    openQuickForm(c, {});
  }

  const toggleBusy = {};
  async function toggleConnSwitch(id) {
    const c = find(id);
    if (!c || toggleBusy[id]) return;
    toggleBusy[id] = true;
    const targetOn = !isConnected(c);
    try {
      await api({ action: 'toggle', id: c.id, enabled: targetOn });
      await load(true);
      if (typeof renderPlugins === 'function') renderPlugins();
      toastMsg((targetOn ? '已启用「' : '已停用「') + c.name + '」');
    } catch (err) {
      const msg = String((err && err.message) || err);
      if (targetOn && (msg.includes('配置') || msg.includes('not_configured'))) {
        toastMsg('请先完成配置后启用');
        await quickConnect(c.id);
      } else {
        toastMsg('切换失败：' + msg);
        await load(true).catch(() => {});
      }
    } finally {
      toggleBusy[id] = false;
    }
  }

  // 覆盖 index.html 的假渲染：只画后端目录，读不到就如实说读不到。
  window.renderConnectors = function (q) {
    if (!cache) {
      load();
      return '<section><div class="cn-empty">' +
        (loadError ? '连接器目录读取失败：' + esc(loadError) + '。点其他页签再回来可重试。'
                   : '正在读取连接器目录…') + '</div></section>';
    }
    const items = cache.filter((c) =>
      !q || (c.name + c.description + c.id).toLowerCase().indexOf(q) !== -1);
    return '<section><div class="plug-grid">' +
      (items.length ? items.map(cardHtml).join('')
                    : '<div class="plug-empty">没有找到匹配的连接器</div>') +
      '</div></section>';
  };

  function find(idOrName) {
    return (cache || []).find((c) => c.id === idOrName || c.name === idOrName);
  }

  function fieldHtml(c, f) {
    const saved = (c.values || {})[f.key] || '';
    let control;
    if (f.type === 'select') {
      control = '<select data-cn-field="' + esc(f.key) + '">' +
        (saved ? '' : '<option value="">请选择</option>') +
        (f.options || []).map((o) =>
          '<option value="' + esc(o) + '"' + (o === saved ? ' selected' : '') + '>' +
          esc(o) + '</option>').join('') + '</select>';
    } else if (f.secret) {
      // 已真接通的连接器密钥可填（DPAPI 加密保存，留空不改已存密钥）；
      // 即将推出的后端拒收一切密钥（coming_soon_secret），前端同步禁用明说。
      const collectable = c.availability === 'available';
      const st = (c.secrets || {})[f.key];
      control = collectable
        ? '<input type="password" data-cn-field="' + esc(f.key) + '" data-cn-secret="1"' +
          ' placeholder="' + esc(st && st.set ? '已设置 ' + (st.mask || '') + '，留空不改' : '请输入，加密保存在本机') +
          '" autocomplete="off">'
        : '<input type="password" data-cn-field="' + esc(f.key) +
          '" disabled placeholder="即将推出，暂不收集" autocomplete="off">';
    } else {
      const type = f.type === 'email' ? 'email' : 'text';
      control = '<input type="' + type + '" data-cn-field="' + esc(f.key) +
        '" value="' + esc(saved) + '" placeholder="' + esc(f.placeholder || '') +
        '" autocomplete="off" spellcheck="false">';
    }
    return '<label class="cn-field"><span>' + esc(f.label) +
      (f.required ? '（必填）' : '') + '</span>' + control +
      (f.help ? '<small>' + esc(f.help) + '</small>' : '') + '</label>';
  }

  // 点卡片直接进配置：保存真落盘；OAuth 型另有「去授权」真跳转。
  window.openConnectorModal = async function (idOrName) {
    const pm = document.getElementById('plugModal');
    if (pm) pm.classList.remove('ses-wide');
    if (!cache) await load();
    const c = find(idOrName);
    if (!c) { if (typeof toast === 'function') toast('连接器目录还没读到，请稍后再试'); return; }
    const icon = iconOf(c);
    const soon = c.availability !== 'available';
    openPlugModal(
      '<div class="plug-modal-head cn-modal-head"><span class="conn-tile" aria-hidden="true">' +
      icon + '</span><div><h2>' + esc(c.name) +
      (soon ? ' <span class="cn-soon">即将推出</span>' : '') + '</h2>' +
      '<div class="plug-modal-meta">' + esc(metaText(c)) + '</div></div></div>' +
      (c.availability_note ? '<p class="cn-note">' + esc(c.availability_note) + '</p>' : '') +
      (c.id === 'rea-reverse'
        ? '<div class="cn-rea"><button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaDetect">检测工具</button> ' +
          '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaProbe">验证 MCP 连接</button> ' +
          '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaSkillInstall">安装内置技能</button>' +
          '<div class="cn-meta" id="cnReaOut" role="status">先确认用途并保存，再检测工具；只分析自有或已授权软件。</div></div>'
        : '') +
      '<form id="cnConfigForm">' + (c.id === 'qq-mail' && c.configured ? '<p class="cn-note">提示：QQ 邮箱/企业邮箱已可打开专属收发工作台。<button type="button" class="ses-btn" id="cnOpenMailbox" style="margin-left:8px">打开邮箱工作台</button></p>' : '') +
      (c.fields || []).map((f) => fieldHtml(c, f)).join('') +
      '<p class="cn-error" id="cnConfigError" role="alert"></p>' +
      (c.tools && c.tools.length ? '<details class="cn-tools-box" id="cnToolsBox"><summary>测试调用工具（' + c.tools.length + ' 个）</summary>' +
        '<label class="cn-field"><span>选择工具</span><select id="cnToolSel">' +
        c.tools.map((t, i) => '<option value="' + i + '">' + esc(t.name) + '</option>').join('') + '</select></label>' +
        '<p class="cn-note" id="cnToolDesc"></p><div id="cnToolArgs"></div>' +
        '<div style="display:flex;gap:8px;margin:8px 0"><button type="button" class="btn btn-secondary btn-sm" id="cnToolRun">执行工具</button></div>' +
        '<pre class="cn-tool-out" id="cnToolOut" role="status">尚未执行</pre></details>' : '') +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
      (c.enabled || c.configured || hasSavedConfig(c) || Object.values(c.secrets || {}).some((s) => s && s.set)
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary cn-danger-btn" id="cnDisconnect">断开并清除凭据</button>' : '') +
      (c.custom ? '<button type="button" class="plug-btn-ghost btn btn-secondary cn-danger-btn" id="cnDeleteCustom">删除自定义</button>' : '') +
      (c.auth_type === 'oauth'
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnAuthorize">去授权</button>'
        : '') +
      (!soon
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnToggle">' +
          (c.enabled ? '停用' : '启用') + '</button>'
        : '') +
      '<button type="submit" class="plug-btn-primary btn btn-primary" data-plug-primary id="cnSave">保存配置</button>' +
      '</div></form>',
      '连接器「' + c.name + '」配置');
    const form = document.getElementById('cnConfigForm');
    const errBox = document.getElementById('cnConfigError');
    const collect = () => {
      const values = {};
      form.querySelectorAll('[data-cn-field]').forEach((input) => {
        if (input.disabled) return;
        const v = input.value.trim();
        // 密钥留空=不改已存密钥，绝不把空串发给后端（后端空串=清除）。
        if (input.dataset.cnSecret && v === '') return;
        values[input.dataset.cnField] = v;
      });
      return values;
    };
    const save = async () => {
      const r = await api({ action: 'configure', id: c.id, values: collect() });
      const i = cache.findIndex((x) => x.id === c.id);
      if (i >= 0 && r.connector) cache[i] = r.connector;
      return r.connector || c;
    };
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      errBox.textContent = '';
      try {
        await save();
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        if (typeof toast === 'function') {
          toast(soon ? '已保存「' + c.name + '」配置；该连接器即将推出，接通后可启用'
                     : '已保存「' + c.name + '」配置');
        }
      } catch (err) { errBox.textContent = String(err && err.message || err); }
    });
    const authBtn = document.getElementById('cnAuthorize');
    if (authBtn) authBtn.addEventListener('click', async () => {
      errBox.textContent = '';
      authBtn.disabled = true;
      try {
        await save(); // 先存刚填的 Client ID/AppID，授权跳转才用得上
        const r = await api({ action: 'authorize', id: c.id });
        if (!r.authorize_url) throw new Error('后端没有返回授权地址');
        if (!(await openUrlExternally(r.authorize_url))) window.open(r.authorize_url, '_blank');
        if (typeof toast === 'function') {
          toast('已打开「' + c.name + '」授权页' +
            (r.note ? '；' + r.note : ''));
        }
      } catch (err) {
        // 缺 Client ID/AppID 等真实原因直接摆在配置弹窗里，不装已授权。
        errBox.textContent = String(err && err.message || err);
      } finally { authBtn.disabled = false; }
    });
    // 已真接通的连接器可启用/停用；启用前先保存配置（后端校验必填）。
    const toggleBtn = document.getElementById('cnToggle');
    if (toggleBtn) toggleBtn.addEventListener('click', async () => {
      toggleBtn.disabled = true; errBox.textContent = '';
      try {
        await save();
        const r = await api({ action: 'toggle', id: c.id, enabled: !c.enabled });
        const i = cache.findIndex((x) => x.id === c.id);
        if (i >= 0 && r.connector) cache[i] = r.connector;
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        if (typeof toast === 'function') toast(r.connector && r.connector.enabled ? '已启用「' + c.name + '」' : '已停用「' + c.name + '」');
      } catch (err) { errBox.textContent = String(err && err.message || err); toggleBtn.disabled = false; }
    });
    // 断开并清除配置/DPAPI 密钥：后端 action=delete 删除配置与凭据，不删内置定义。
    const discBtn = document.getElementById('cnDisconnect');
    if (discBtn) discBtn.addEventListener('click', async () => {
      if (!window.confirm('确认断开「' + c.name + '」并清除本机已保存的配置与加密凭据？')) return;
      discBtn.disabled = true; errBox.textContent = '';
      try {
        await api({ action: 'delete', id: c.id });
        await load(true);
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        toast('已断开「' + c.name + '」并清除本机凭据');
      } catch (err) { errBox.textContent = '断开失败：' + String(err && err.message || err); discBtn.disabled = false; }
    });
    const delCustomBtn = document.getElementById('cnDeleteCustom');
    if (delCustomBtn) delCustomBtn.addEventListener('click', async () => {
      if (!window.confirm('确认删除自定义连接器「' + c.name + '」及其配置与凭据？')) return;
      delCustomBtn.disabled = true; errBox.textContent = '';
      try {
        const r = await fetch('/migration/ecosystem', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'delete_connector', connector_id: c.id })
        });
        if (!r.ok) throw new Error((await r.text()).trim() || ('HTTP ' + r.status));
        await load(true); closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        toast('已删除自定义连接器「' + c.name + '」');
      } catch (err) { errBox.textContent = '删除失败：' + String(err && err.message || err); delCustomBtn.disabled = false; }
    });
    const openMbBtn = document.getElementById('cnOpenMailbox');
    if (openMbBtn) openMbBtn.addEventListener('click', async (ev) => {
      ev.preventDefault();
      try {
        await save();
        await load(true);
        const fresh = find(c.id) || c;
        if (window.YanbanSesMail) window.YanbanSesMail.openWorkbench(fresh);
      } catch (err) { errBox.textContent = String(err && err.message || err); }
    });
    const toolSel = document.getElementById('cnToolSel');
    if (toolSel) {
      const renderToolFields = () => {
        const t = (c.tools || [])[Number(toolSel.value)] || { params: {} };
        document.getElementById('cnToolDesc').textContent = t.description || '';
        const params = t.params && typeof t.params === 'object' ? Object.entries(t.params) : [];
        document.getElementById('cnToolArgs').innerHTML = params.length
          ? params.map(([k, spec]) => {
              const desc = spec && typeof spec === 'object' ? (spec.description || JSON.stringify(spec)) : String(spec || '');
              return '<label class="cn-field"><span>' + esc(k) + '</span><input type="text" data-ct-arg="' + esc(k) + '" placeholder="' + esc(desc) + '" autocomplete="off"></label>';
            }).join('')
          : '<p class="cn-note">该工具无需参数，可直接执行。</p>';
      };
      toolSel.addEventListener('change', renderToolFields);
      renderToolFields();
      document.getElementById('cnToolRun').addEventListener('click', async (ev) => {
        const runBtn = ev.currentTarget;
        const t = (c.tools || [])[Number(toolSel.value)];
        const args = {};
        document.querySelectorAll('#cnToolArgs [data-ct-arg]').forEach((inp) => {
          if (inp.value.trim() !== '') args[inp.dataset.ctArg] = inp.value;
        });
        runBtn.disabled = true; errBox.textContent = '';
        document.getElementById('cnToolOut').textContent = '正在调用 ' + (t && t.name || '') + '…';
        try {
          const r = await api({ action: 'call_tool', id: c.id, tool: t && t.name, args });
          const status = r && (r.status || '');
          const notDone = r && (r.ok === false || status === 'waiting_approval' || r.executed === false || r.pending_authorization);
          document.getElementById('cnToolOut').textContent =
            (notDone ? '【未执行完成】' : '【后端返回】') + '\n' + JSON.stringify(r, null, 2);
        } catch (err) {
          document.getElementById('cnToolOut').textContent = '调用失败：' + String(err && err.message || err);
        } finally { runBtn.disabled = false; }
      });
    }
    // REA：检测逐项列状态+安装引导；验证真启动 MCP 握手并报工具数。
    const reaOut = document.getElementById('cnReaOut');
    const reaApi = async (action) => {
      const r = await fetch('/migration/rea', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action })
      });
      const data = await r.json().catch(() => null);
      if (!r.ok) throw new Error((data && data.error) || ('请求失败 ' + r.status));
      return data;
    };
    const detectBtn = document.getElementById('cnReaDetect');
    if (detectBtn) detectBtn.addEventListener('click', async () => {
      detectBtn.disabled = true; reaOut.textContent = '正在检测本机逆向工具…';
      try {
        const r = await reaApi('detect');
        reaOut.innerHTML = '<div>REA ' + esc(r.version) + ' · ' + esc(r.note) + '</div>' +
          (r.tools || []).map((t) =>
            '<div>' + (t.detected ? '已检测到' : '未检测到') + '：' + esc(t.name) +
            (t.version ? '（' + esc(t.version) + '）' : '') +
            (t.required ? ' · 必需' : ' · 按目标选装') + '</div>' +
            (t.detected ? '' : '<div>安装引导：' + esc(t.hint) + '（来源：' + esc(t.source) + '）</div>')
          ).join('');
      } catch (err) { reaOut.textContent = '检测失败：' + err.message; }
      finally { detectBtn.disabled = false; }
    });
    // 内置 REA 技能装进技能库（原独立旧页入口迁到这里，旧页已删）。
    const skillBtn = document.getElementById('cnReaSkillInstall');
    if (skillBtn) skillBtn.addEventListener('click', async () => {
      skillBtn.disabled = true; reaOut.textContent = '正在安装内置技能…';
      try {
        const r = await reaApi('skill-install');
        reaOut.textContent = (r.already_installed ? '已安装过。' : '已安装。') + (r.note || '');
      } catch (err) { reaOut.textContent = '安装失败：' + err.message; }
      finally { skillBtn.disabled = false; }
    });
    const probeBtn = document.getElementById('cnReaProbe');
    if (probeBtn) probeBtn.addEventListener('click', async () => {
      probeBtn.disabled = true;
      reaOut.textContent = '正在启动 REA MCP 并握手（首次运行要下载 rea-agents 包，可能要一两分钟）…';
      try {
        await save(); // 先存版本/引擎路径，握手才用得上
        const r = await reaApi('mcp-probe');
        reaOut.textContent = r.ok
          ? 'MCP 已真接通：' + r.server + ' ' + r.version + '，共 ' + r.tool_count +
            ' 个工具（如 ' + (r.sample_tools || []).slice(0, 5).join('、') + '）。' + r.note
          : 'MCP 未接通：' + (r.note || '握手未完成');
      } catch (err) { reaOut.textContent = 'MCP 验证失败：' + err.message; }
      finally { probeBtn.disabled = false; }
    });
  };


  /* ---------- 连接器详情弹窗：图标联动 + 完整描述 + 单一主操作 ---------- */
  let lastDetailTrigger = null;
  window.__cnRestoreDetailFocus = function () {
    const t = lastDetailTrigger;
    lastDetailTrigger = null;
    if (t && document.contains(t)) requestAnimationFrame(() => { if (document.contains(t)) { try { t.focus(); } catch (e) {} } });
  };
  const CN_CLOSE_X = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>';

  async function openConnectorDetailModal(idOrName) {
    if (!cache) await load();
    const c = find(idOrName);
    if (!c) { toastMsg('连接器目录还没读到，请稍后再试'); return; }
    const active = document.activeElement;
    lastDetailTrigger = (active && active !== document.body && active.closest && active.closest('[data-connector-id]'))
      ? active : (document.querySelector('[data-connector-id="' + CSS.escape(c.id) + '"]') || null);

    const logoEl = document.querySelector('.brand-icon');
    const logoSrc = logoEl && logoEl.src ? logoEl.src : '';
    const logoHtml = logoSrc
      ? '<img src="' + esc(logoSrc) + '" alt="研伴">'
      : '<span class="cn-stage-logo-fallback" aria-hidden="true">研</span>';

    let stHtml;
    if (isConnected(c)) stHtml = '<span class="cn-st-pill is-on"><i></i>已连接</span>';
    else if (c.availability !== 'available') stHtml = '<span class="cn-st-pill is-soon">即将推出</span>';
    else if (c.authorized && !c.enabled) stHtml = '<span class="cn-st-pill is-off">已授权 · 已停用</span>';
    else stHtml = '<span class="cn-st-pill is-off">未连接</span>';

    let actHtml = '';
    if (c.availability !== 'available') {
      actHtml = '<button type="button" class="cn-primary-action is-disabled" disabled>即将推出</button>';
    } else if (c.authorized && !c.enabled) {
      actHtml = '<button type="button" class="cn-primary-action" data-plug-primary data-cn-action="enable">启用</button>';
      actHtml += '<button type="button" class="cn-text-link" data-cn-action="manage">管理配置</button>';
    } else if (isConnected(c)) {
      actHtml = '<button type="button" class="cn-primary-action" data-plug-primary data-cn-action="manage">管理配置</button>';
      if ((c.id === 'tencent-ses' || c.id === 'qq-mail') && window.YanbanSesMail) {
        actHtml += '<button type="button" class="cn-text-link" data-cn-action="mailbox">打开邮箱工作台 →</button>';
      }
    } else {
      actHtml = '<button type="button" class="cn-primary-action" data-plug-primary data-cn-action="connect">连接</button>';
      if (c.configured || c.custom || hasSavedConfig(c)) {
        actHtml += '<button type="button" class="cn-text-link" data-cn-action="manage">管理配置' + (c.custom ? '与删除' : '') + '</button>';
      }
    }

    const fullDesc = String(c.description || '').trim() || '连接后可在此与研伴协同调用相关能力。';
    const availNote = (c.availability_note && fullDesc.indexOf(c.availability_note) === -1)
      ? '<p class="cn-avail-note">' + esc(c.availability_note) + '</p>' : '';

    const html =
      '<button type="button" class="cn-modal-close" data-plug-close aria-label="关闭" title="关闭">' + CN_CLOSE_X + '</button>' +
      '<div class="cn-link-stage">' +
      '<span class="cn-stage-logo">' + logoHtml + '</span>' +
      '<span class="cn-link-dots" aria-hidden="true"><i></i><i></i><i></i></span>' +
      '<span class="cn-stage-icon">' + iconOf(c) + '</span>' +
      '</div>' +
      '<h2 class="cn-detail-title">连接 ' + esc(c.name) + '</h2>' +
      '<div class="cn-detail-status">' + stHtml + '</div>' +
      '<p class="cn-detail-desc">' + esc(fullDesc) + '</p>' +
      availNote +
      '<p class="cn-detail-err" id="cnDetailErr" role="alert"></p>' +
      '<div class="cn-detail-actions">' + actHtml + '</div>';

    openPlugModal(html, '连接 ' + c.name);

    const m = document.getElementById('plugModal');
    if (!m) return;
    m.classList.add('plug-modal-cn');
    m.dataset.cnDetailId = c.id;
    const defClose = m.querySelector(':scope > .plug-modal-close');
    if (defClose) defClose.remove();
    const closeBtn = m.querySelector('.cn-modal-close');
    if (closeBtn) closeBtn.addEventListener('click', (e) => { e.preventDefault(); e.stopPropagation(); closePlugModal(); });
    const pri = m.querySelector('[data-plug-primary]');
    if (!pri || pri.disabled) {
      requestAnimationFrame(() => { const cb = m.querySelector('.cn-modal-close'); if (cb) cb.focus(); });
    }

    const errBox = document.getElementById('cnDetailErr');
    const actBox = m.querySelector('.cn-detail-actions');
    if (actBox) actBox.addEventListener('click', async (e) => {
      const btn = e.target.closest && e.target.closest('[data-cn-action]');
      if (!btn) return;
      e.preventDefault();
      e.stopPropagation();
      const act = btn.dataset.cnAction;
      if (act === 'connect') {
        if (btn.disabled) return;
        btn.disabled = true; btn.setAttribute('aria-busy', 'true'); btn.textContent = '连接中…';
        if (errBox) errBox.textContent = '';
        const savedTrigger = lastDetailTrigger;
        lastDetailTrigger = null;
        try { await quickConnect(c.id); }
        catch (err) {
          const msg = '连接失败：' + (err && err.message || err);
          toastMsg(msg);
          if (errBox && m.contains(errBox)) errBox.textContent = msg;
        } finally {
          if (m.dataset.cnDetailId === c.id && m.classList.contains('plug-modal-cn') && document.getElementById('cnQuickForm') === null && m.contains(btn)) {
            btn.disabled = false; btn.removeAttribute('aria-busy'); btn.textContent = '连接';
            lastDetailTrigger = savedTrigger;
            try { btn.focus(); } catch (e) {}
          }
        }
      } else if (act === 'enable') {
        if (btn.disabled) return;
        btn.disabled = true; btn.setAttribute('aria-busy', 'true'); btn.textContent = '启用中…';
        if (errBox) errBox.textContent = '';
        try { await enableConnector(c); }
        catch (err) {
          const msg = '启用失败：' + (err && err.message || err);
          toastMsg(msg);
          if (errBox && m.contains(errBox)) errBox.textContent = msg;
          if (m.contains(btn)) {
            btn.disabled = false; btn.removeAttribute('aria-busy'); btn.textContent = '启用';
            try { btn.focus(); } catch (e) {}
          }
        }
      } else if (act === 'manage') {
        lastDetailTrigger = null;
        try { await window.openConnectorModal(c.id); }
        catch (err) { toastMsg('打开配置失败：' + (err && err.message || err)); }
      } else if (act === 'mailbox') {
        const fresh = find(c.id) || c;
        lastDetailTrigger = null;
        closePlugModal();
        if (window.YanbanSesMail) window.YanbanSesMail.openWorkbench(fresh);
      }
    });
  }
  window.openConnectorDetailModal = openConnectorDetailModal;

  // 捕获阶段拦截：开关/+一键直连/刷新优先；点卡片主体进详情弹窗，避免被假切换先跑。
  document.addEventListener('click', (e) => {
    const connectBtn = e.target.closest && e.target.closest('[data-conn-connect]');
    const toggleBtn = e.target.closest && e.target.closest('[data-conn-toggle]');
    const refreshBtn = e.target.closest && e.target.closest('[data-conn-refresh]');
    const btn = e.target.closest && e.target.closest('[data-conn-config]');
    const card = e.target.closest && e.target.closest('[data-connector-id]');
    const row = e.target.closest && e.target.closest('.conn-item');
    if (!connectBtn && !toggleBtn && !refreshBtn && !btn && !card && !row) return;
    e.preventDefault();
    e.stopPropagation();
    if (toggleBtn) { toggleConnSwitch(toggleBtn.dataset.connToggle); return; }
    if (connectBtn) {
      if (connectBtn.closest('.plus-sub') && typeof closePlusMenus === 'function') closePlusMenus();
      quickConnect(connectBtn.dataset.connConnect);
      return;
    }
    if (refreshBtn) { refreshConnector(refreshBtn.dataset.connRefresh); return; }
    if (row && row.closest('.plus-sub')) {
      const sw = row.querySelector('.conn-switch');
      if (sw) { sw.click(); return; }
      const cb = row.querySelector('[data-conn-connect]');
      if (cb) { cb.click(); return; }
      if (typeof closePlusMenus === 'function') closePlusMenus();
      return;
    }
    if (btn) { window.openConnectorModal(btn.dataset.connConfig); return; }
    if (card || row) {
      const id = card ? card.dataset.connectorId : ((row.querySelector('.conn-name') || {}).textContent);
      openConnectorDetailModal(id);
      return;
    }
  }, true);
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const card = e.target.closest && e.target.closest('[data-connector-id]');
    if (card && e.target === card) {
      e.preventDefault();
      openConnectorDetailModal(card.dataset.connectorId);
    }
  });

  syncPlusMenu();
  load();
})();
