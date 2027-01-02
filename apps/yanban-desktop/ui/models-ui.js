// Model settings, provider page, Magpie connection and the real update indicator.
// Rendering only; CLI probing, provider persistence and secrets live in Go.
(() => {
  'use strict';
  const invoke = window.__yanbanInvoke;
  if (!invoke) return;
  const $ = (selector) => document.querySelector(selector);
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const icon = (key) => (window.lobeIcon && window.LOBE_ICONS && window.LOBE_ICONS[key]) ? window.lobeIcon(key) : '';
  const defsCache = { value: null };

  let providers = [];
  let providerDefs = [];
  let selectedProviderId = '';
  let providerModelQuery = '';
  let providerQuery = '';
  let providerPreferences = null;
  let providerLoading = null;
  let cliLoginFlow = null;
  let lastProvRoot = null;
  let providerPendingTimer = 0;
  let providerPendingAttempts = 0;

  function definitionFor(kind) {
    return providerDefs.find((definition) => definition.kind === kind) || null;
  }
  function providerLogoFrom(definition) {
    const key = definition && (window.LOBE_ICONS && window.LOBE_ICONS[definition.icon] ? definition.icon : definition.kind);
    if (key && window.LOBE_ICONS && window.LOBE_ICONS[key]) return '<span class="prov-logo prov-logo-ico">' + icon(key) + '</span>';
    return '<span class="prov-logo" style="background:' + esc((definition && definition.accent_color) || '#52687F') + '">' + esc((definition && (definition.kind === 'fx' ? 'fx' : definition.name.charAt(0))) || '?') + '</span>';
  }
  function providerLogo(provider) {
    const definition = definitionFor(provider.kind) || provider;
    return providerLogoFrom(definition);
  }
  function statusTextCn(provider) {
    if (!provider.enabled && provider.status !== 'not_found') return '已停用';
    return {
      available: '可用', not_found: '未找到', not_logged_in: '未登录',
      timeout: '检测超时', command_failed: '需要处理',
      installed_unchecked: '已安装 · 未检测登录', unavailable: '不可用',
      unsupported: '不可用', checking: '检测中…', disabled: '已停用'
    }[provider.status] || '需要处理';
  }
  function switchUsable(provider) {
    return provider.status !== 'not_found' && provider.status !== 'unavailable' && provider.status !== 'unsupported';
  }
  function switchHtml(provider) {
    const usable = switchUsable(provider);
    const on = usable && provider.enabled;
    return '<button class="prov-switch' + (on ? ' on' : '') + '" data-provider-switch="' + esc(provider.instance_id) +
      '" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" aria-label="启用 ' + esc(provider.label) + '"' +
      (usable ? '' : ' disabled title="未找到，安装后可启用"') + '></button>';
  }
  function statusClass(provider) {
    if (!provider.enabled && provider.status !== 'not_found') return '';
    if (provider.status === 'available') return 'ok';
    if (provider.status === 'not_record' ) return 'bad';
    if (provider.status === 'not_found' || provider.status === 'unavailable' || provider.status === 'unsupported') return 'bad';
    if (provider.status === 'not_logged_in' || provider.status === 'command_failed' || provider.status === 'timeout' || provider.status === 'installed_unchecked') return 'warn';
    return '';
  }
  function versionLabel(version) {
    if (!version) return '';
    return /^v/i.test(version) ? version : 'v' + version;
  }
  function providerRow(provider) {
    const selected = provider.instance_id === selectedProviderId;
    const dim = !provider.enabled || !switchUsable(provider);
    return '<div class="prov-row' + (selected ? ' sel' : '') + (dim ? ' dim' : '') + '" data-provider-row="' + esc(provider.instance_id) + '" tabindex="0" role="button" aria-label="' + esc(provider.label) + '">' +
      providerLogo(provider) +
      '<div class="prov-row-main"><div class="prov-row-name"><span class="nm">' + esc(provider.label) + '</span>' +
      (provider.early_access ? '<span class="prov-tag">抢先体验</span>' : '') +
      '</div><div class="prov-status"><span class="prov-dot ' + statusClass(provider) + '"></span><span>' + esc(statusTextCn(provider)) + '</span>' +
      (provider.version ? '<span class="prov-ver">' + esc(versionLabel(provider.version)) + '</span>' : '') +
      '</div></div>' + switchHtml(provider) + '</div>';
  }
  function renderProviderList(root) {
    const list = root.querySelector('[data-prov-list]');
    if (!list) return;
    if (!providers.length) {
      const defs = providerDefs.length ? providerDefs : [];
      list.innerHTML = defs.map((definition) => '<div class="prov-row dim" data-provider-row="' + esc(definition.kind) + '">' + providerLogoFrom(definition) +
        '<div class="prov-row-main"><div class="prov-row-name"><span class="nm">' + esc(definition.name) + '</span></div>' +
        '<div class="prov-status"><span class="prov-dot"></span><span>正在检测…</span></div></div><button class="prov-switch" role="switch" aria-checked="false" aria-label="检测中" disabled></button></div>').join('') ||
        '<div class="prov-noconfig" style="padding:18px">正在读取真实提供方状态…</div>';
      return;
    }
    const rank = (p) => (p.enabled && p.status === 'available') ? 0
      : (p.enabled && switchUsable(p)) ? 1 : 2;
    const ordered = providers.map((p, i) => [rank(p), i, p])
      .sort((a, b) => a[0] - b[0] || a[1] - b[1]).map((x) => x[2]);
    // 五分类：本机已检测 CLI / 支持未安装 CLI / Magpie 独立入口
    // （厂商预设与自定义连接在左栏下方区块，见 provPageHtml）
    const q = providerQuery.trim().toLowerCase();
    const match = (p) => !q || (p.label + ' ' + p.kind + ' ' + statusTextCn(p)).toLowerCase().indexOf(q) !== -1;
    const groups = [
      ['本机已检测 CLI', ordered.filter((p) => p.kind !== 'magpie' && switchUsable(p) && match(p))],
      ['支持未安装 CLI', ordered.filter((p) => p.kind !== 'magpie' && !switchUsable(p) && match(p))],
      ['Magpie 独立入口', ordered.filter((p) => p.kind === 'magpie' && match(p))],
    ];
    const shown = groups.filter((g) => g[1].length);
    list.innerHTML = shown.length ? shown
      .map((g) => '<div class="prov-cat-head">' + g[0] + '</div>' + g[1].map(providerRow).join('')).join('')
      : '<div class="prov-models-note" style="padding:16px 14px">未找到提供方</div>';
    root.querySelectorAll('[data-custom-provider]').forEach((row) => {
      row.style.display = (!q || row.textContent.toLowerCase().indexOf(q) !== -1) ? '' : 'none';
    });
  }
  function isFavorite(provider, model) {
    if (!providerPreferences || !model.channel_id) return false;
    return (providerPreferences.favorite_models || []).some((favorite) => favorite.channel_id === model.channel_id && favorite.model === model.id);
  }
  function providerModelRows(provider) {
    const query = providerModelQuery.trim().toLowerCase();
    const models = (provider.models || []).filter((model) => !query || (model.name + ' ' + model.id + ' ' + model.provider).toLowerCase().indexOf(query) !== -1)
      .slice().sort((a, b) => (isFavorite(provider, b) ? 1 : 0) - (isFavorite(provider, a) ? 1 : 0));
    if (!models.length) return '<div class="prov-models-note" style="padding-bottom:16px">' + ((provider.models || []).length ? '没有匹配的模型' : '该提供方尚未报告任何模型') + '</div>';
    return models.map((model) => {
      const brand = window.YanbanModelBadge ? window.YanbanModelBadge.iconHtml(model) : (model.brand_icon && window.LOBE_ICONS[model.brand_icon] ? icon(model.brand_icon) : '');
      const star = isFavorite(provider, model);
      const isDefault = isDefaultModel(model);
      const defaultCtl = !model.channel_id ? ''
        : isDefault ? '<span class="prov-tag prov-tag-default">默认</span>'
        : '<button class="prov-default-btn" data-provider-default="' + esc(model.id) + '">设为默认</button>';
      return '<div class="prov-model-row">' +
        '<button class="prov-star' + (star ? ' on' : '') + '" data-provider-star="' + esc(model.id) + '" title="' + (model.channel_id ? (star ? '取消星标' : '星标') : '该 CLI 尚未接入模型选择器') + '" aria-label="' + (star ? '取消星标 ' : '星标 ') + esc(model.name) + '"' + (model.channel_id ? '' : ' disabled') + '>' +
        '<svg width="15" height="15" viewBox="0 0 24 24" fill="' + (star ? 'currentColor' : 'none') + '" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"><path d="m12 3.5 2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.5 9.7l5.9-.9Z"/></svg></button>' +
        '<span class="prov-ico">' + brand + '</span>' +
        '<div class="prov-model-main"><div class="prov-model-name">' + esc(model.name) + '</div><div class="prov-model-slug">' + esc(model.id) + '</div></div>' +
        defaultCtl + '</div>';
    }).join('');
  }
  function failureDetail(provider) {
    if (!provider.failure) return '';
    const failure = provider.failure;
    if (failure.kind === 'timeout') return '检测超时 · ' + esc(failure.operation || '');
    if (failure.kind === 'command_failed') return '命令执行失败' + (failure.code !== null && failure.code !== undefined ? ' · exit ' + esc(failure.code) : '') + (failure.stderr_summary ? ' · ' + esc(failure.stderr_summary) : '');
    if (failure.kind === 'not_logged_in') return '未登录';
    if (failure.kind === 'not_installed') return '未安装';
    return esc(failure.kind || '');
  }
  const CLI_INSTALLABLE = { codex: '@openai/codex', claude: '@anthropic-ai/claude-code' };
  function providerActionHtml(provider) {
    const kind = provider.kind || '';
    const normKind = window.normalizeCliKind ? window.normalizeCliKind(kind) : kind;
    if (cliLoginFlow && cliLoginFlow.active && cliLoginFlow.kind === normKind) return '';
    if (provider.status === 'not_found' || provider.status === 'unavailable' || provider.status === 'unsupported') {
      if (CLI_INSTALLABLE[kind]) {
        return '<div class="prov-field-row"><div><div class="ft">尚未安装</div><div class="fd">点安装将通过官方 npm 包 ' + esc(CLI_INSTALLABLE[kind]) + ' 自动安装，装好后自动重新检测；未接通前不会出现在模型选择里</div></div>' +
          '<div class="fc"><button class="prov-btn primary btn btn-primary" data-cli-install="' + esc(kind) + '">安装 ' + esc(provider.label) + '</button></div></div>';
      }
      if (kind === 'antigravity') {
        return '<div class="prov-field-row"><div><div class="ft">尚未安装</div><div class="fd">点安装将通过 Google 官方脚本自动安装（后台运行，不弹黑窗），装好后自动重新检测；未接通前不会出现在模型选择里</div></div>' +
          '<div class="fc"><button class="prov-btn primary btn btn-primary" data-cli-install="' + esc(kind) + '">安装 ' + esc(provider.label) + '</button></div></div>';
      }
      return '<div class="prov-field-row"><div><div class="ft">尚未接通</div><div class="fd">完成上方配置或安装后点「重新检测」；未接通前不会出现在模型选择里</div></div>' +
        '<div class="fc"><button class="prov-btn btn btn-secondary" data-cli-redetect>重新检测</button></div></div>';
    }
    if (provider.status === 'not_logged_in' || provider.status === 'installed_unchecked' || provider.status === 'command_failed' || provider.status === 'timeout') {
      return '<div class="prov-field-row"><div><div class="ft">需要登录</div><div class="fd">已安装但未确认登录。点击登录打开官方浏览器授权；部分智能体若给出授权码可按提示粘贴回填，完成后自动回检</div></div>' +
        '<div class="fc"><button class="prov-btn primary btn btn-primary" data-cli-login="' + esc(kind) + '">登录 ' + esc(provider.label) + '</button><button class="prov-btn btn btn-secondary" data-cli-redetect>重新检测</button></div></div>';
    }
    return '';
  }
  function isDefaultModel(model) {
    return Boolean(providerPreferences && model.channel_id &&
      providerPreferences.default_channel === model.channel_id &&
      providerPreferences.default_model === model.id);
  }
  // 每个模型来源的「默认模型」只列它自己的模型（各来源分开显示），不混入其它来源。
  function defaultModelOptions(provider) {
    const options = [];
    if (!provider || !provider.enabled || provider.status !== 'available') return options;
    (provider.models || []).forEach((model) => {
      if (model.channel_id) options.push({ channel: model.channel_id, id: model.id, label: model.name || model.id });
    });
    return options;
  }
  function defaultModelRowHtml(provider) {
    const options = defaultModelOptions(provider);
    if (!options.length) {
      return '<div class="prov-default-row"><div><div class="ft">默认模型</div><div class="fd">先在左侧接通一个 CLI，或添加厂商预设 / 自定义连接</div></div>' +
        '<span class="prov-status-val">暂无可用模型</span></div>';
    }
    const current = providerPreferences
      ? options.find((o) => o.channel === providerPreferences.default_channel && o.id === providerPreferences.default_model)
      : null;
    const opts = options.map((o) => '<option value="' + esc(o.channel) + '|' + esc(o.id) + '"' +
      (current && o.channel === current.channel && o.id === current.id ? ' selected' : '') + '>' + esc(o.label) + '</option>').join('');
    return '<div class="prov-default-row"><div><div class="ft">默认模型</div><div class="fd">新对话默认使用这个模型（仅当前来源的模型）</div></div>' +
      '<select class="prov-input prov-default-select" data-default-model aria-label="默认模型">' +
      '<option value=""' + (current ? '' : ' selected') + '>自动选择</option>' + opts + '</select></div>';
  }
  async function setDefaultModel(root, channel, modelId) {
    if (!channel || !modelId) return;
    try {
      const prefs = providerPreferences || await invoke('preferences');
      providerPreferences = await invoke('save_preferences', {
        value: Object.assign({}, prefs, { default_channel: channel, default_model: modelId })
      });
      renderProviders(root);
      if (typeof window.__refreshModelCatalog === 'function') window.__refreshModelCatalog().catch(() => {});
      toast('已设为默认模型');
    } catch (error) { toast(error); renderProviders(root); }
  }
  async function clearDefaultModel(root) {
    try {
      const prefs = providerPreferences || await invoke('preferences');
      providerPreferences = await invoke('save_preferences', {
        value: Object.assign({}, prefs, { default_channel: '', default_model: '' })
      });
      renderProviders(root);
      if (typeof window.__refreshModelCatalog === 'function') window.__refreshModelCatalog().catch(() => {});
      toast('已恢复自动选择默认模型');
    } catch (error) { toast(error); renderProviders(root); }
  }
  function renderProviderEditor(root) {
    const editor = root.querySelector('[data-prov-editor]');
    if (!editor) return;
    if (!providers.length) { editor.innerHTML = '<div class="prov-noconfig" style="padding:18px">正在探测本机 CLI…</div>'; return; }
    const provider = providers.find((item) => item.instance_id === selectedProviderId) || providers[0];
    if (!provider) { editor.innerHTML = ''; return; }
    selectedProviderId = provider.instance_id;
    const envRows = (provider.env || []).map((entry, index) => '<div class="prov-field-row" data-env-row="' + index + '"><div class="fc" style="flex:1;flex-wrap:wrap">' +
      '<input class="prov-input mono prov-env-key" data-env-key="' + index + '" value="' + esc(entry.key) + '" placeholder="KEY" aria-label="环境变量名">' +
      '<input class="prov-input mono prov-env-val" data-env-val="' + index + '" type="' + (entry.secret ? 'password' : 'text') + '" value="' + esc(entry.value) + '" placeholder="value" aria-label="环境变量值">' +
      '</div><button class="prov-env-x" data-env-del="' + index + '" title="删除" aria-label="删除环境变量">' + ((window.ICONS && window.ICONS.x) || '×') + '</button></div>').join('');
    const modelCount = (provider.models || []).length;
    editor.innerHTML =
      '<div class="prov-sec-head">' + providerLogo(provider) +
      '<div class="prov-sec-title"><h2>' + esc(provider.label) + '</h2>' +
      '<span class="prov-status-pill"><span class="prov-dot ' + statusClass(provider) + '"></span>' + esc(statusTextCn(provider)) +
      (provider.version ? ' · ' + esc(versionLabel(provider.version)) : '') + '</span></div>' +
      '<div class="prov-sec-switch"><span>启用</span>' + switchHtml(provider) + '</div></div>' +
      (provider.detail || failureDetail(provider)
        ? '<div class="prov-detail-note">' + esc(provider.detail || '') + (failureDetail(provider) ? ' · ' + failureDetail(provider) : '') + '</div>' : '') +
      providerActionHtml(provider) + cliLoginSlotHtml(provider) +
      defaultModelRowHtml(provider) +
      '<div class="prov-sub-head">模型 <span class="prov-model-count">' + modelCount + ' 个</span></div>' +
      '<div class="prov-models-tools"><input class="prov-input" data-provider-model-search value="' + esc(providerModelQuery) + '" placeholder="搜索模型" aria-label="搜索模型"></div>' +
      '<div class="prov-model-list">' + providerModelRows(provider) + '</div>' +
      '<details class="prov-advanced"><summary>高级设置</summary>' +
      '<div class="prov-field-row"><div><div class="ft">显示名称</div><div class="fd">在列表与会话中显示的名称</div></div>' +
      '<div class="fc"><input class="prov-input" data-provider-label value="' + esc(provider.label) + '" aria-label="显示名称"></div></div>' +
      '<div class="prov-field-row"><div><div class="ft">可执行文件路径</div><div class="fd">' + esc(provider.path_source || '留空则从 PATH 与已知安装目录查找') + '</div></div>' +
      '<div class="fc"><input class="prov-input mono" data-provider-executable value="' + esc(provider.executable || '') + '" placeholder="自动发现" aria-label="可执行文件路径"></div></div>' +
      '<div class="prov-field-row"><div><div class="ft">版本</div><div class="fd">' + esc(provider.models_source || '真实探测结果') + '</div></div>' +
      '<div class="fc"><span class="prov-status-val">' + esc(provider.version ? versionLabel(provider.version) : '—') + ' · ' + esc(provider.executable_kind || '') + '</span></div></div>' +
      '<div class="prov-sub-head">环境变量</div>' +
      (envRows || '<div class="prov-field-row"><div><div class="ft">环境变量</div><div class="fd">启动提供方进程时注入；密钥类自动进入本机凭据库</div></div><div class="fc"><span class="prov-status-val">未设置</span></div></div>') +
      '<div class="prov-field-row"><button class="prov-add-env" data-env-add>' + ((window.ICONS && window.ICONS.plus) || '+') + '<span>添加环境变量</span></button></div>' +
      '</details>';
  }
  function renderProviders(root) {
    if (root) lastProvRoot = root;
    renderProviderList(root);
    renderProviderEditor(root);
  }
  async function loadProviderDefs() {
    if (!defsCache.value) defsCache.value = await invoke('provider_definitions');
    providerDefs = defsCache.value || [];
    return providerDefs;
  }
  async function loadProviders(force) {
    if (providerLoading) return providerLoading;
    providerLoading = (async () => {
      const snapshot = await invoke(force ? 'provider_probe' : 'provider_list', force ? { force: true } : {});
      providers = snapshot.providers || [];
      // 慢 CLI 仍在后台探测时先渲染已就绪的提供方，稍后自动重取补齐（不阻塞页面）。
      const pendingCli = snapshot && Array.isArray(snapshot.pending_cli) ? snapshot.pending_cli : [];
      if (!pendingCli.length) providerPendingAttempts = 0;
      else if (!providerPendingTimer && providerPendingAttempts < 12) {
        providerPendingTimer = setTimeout(function () {
          providerPendingTimer = 0;
          providerPendingAttempts++;
          loadProviders(true).then(function () {
            if (lastProvRoot && lastProvRoot.isConnected) renderProviders(lastProvRoot);
          }).catch(function () {});
        }, 1000);
      }
      try { await loadProviderDefs(); } catch (error) {}
      const presentKinds = new Set(providers.map((p) => p.kind));
      (providerDefs || []).forEach((d) => {
        if (!presentKinds.has(d.kind)) providers.push({ kind: d.kind, instance_id: d.kind, label: d.name || d.label || d.kind, enabled: false, status: 'not_found', models: [] });
      });
      try { providerPreferences = await invoke('preferences'); } catch (error) { providerPreferences = null; }
      if (!selectedProviderId || !providers.some((provider) => provider.instance_id === selectedProviderId)) {
        selectedProviderId = (providers.find((provider) => provider.enabled && provider.status === 'available') || providers[0] || {}).instance_id || '';
      }
      return providers;
    })();
    try { return await providerLoading; } finally { providerLoading = null; }
  }
  async function saveProviderEnvironment(root, provider) {
    const rows = [...root.querySelectorAll('[data-env-row]')];
    const env = rows.map((row) => ({
      key: (row.querySelector('[data-env-key]') || {}).value || '',
      value: (row.querySelector('[data-env-val]') || {}).value || '',
      secret: false
    })).filter((entry) => entry.key.trim());
    if (env.some((entry) => !entry.key.trim())) return;
    try {
      const snapshot = await invoke('provider_update', { instanceId: provider.instance_id, env });
      providers = snapshot.providers || [];
      renderProviders(root);
      toast('环境变量已保存');
    } catch (error) { toast(error); }
  }
  function cliLoginSlotHtml(provider) {
    if (!cliLoginFlow || !cliLoginFlow.active) return '';
    const kind = provider.kind || '';
    const normKind = window.normalizeCliKind ? window.normalizeCliKind(kind) : kind;
    if (normKind !== cliLoginFlow.kind) return '';
    return '<div class="prov-cli-login-slot" style="margin:10px 0 14px">' +
      window.__cliLoginCardHtml({ kind: normKind, url: cliLoginFlow.url, foldOpen: cliLoginFlow.foldOpen, needsInput: cliLoginFlow.needsInput, statusText: cliLoginFlow.statusText || '自动检测中…' }) +
      '</div>';
  }
  function cancelCliFlow(silent, root) {
    const flow = cliLoginFlow;
    if (!flow) return;
    flow.cancelled = true; flow.active = false;
    cliLoginFlow = null;
    if (flow.sid) invoke('cli_login_cancel', { id: flow.sid }).catch(() => {});
    if (!silent) { if (root && root.isConnected) renderProviders(root); toast('已取消登录'); }
  }
  async function runCliLoginPoll(root, kind, label, sid) {
    const deadline = Date.now() + 300000;
    // 轮询间隔缩到 300ms（首拍 150ms），并且提交授权码/登录码后由 pollWake 立即唤醒，
    // 成功状态一落定就能马上渲染，不再按 1.5 秒一拍慢慢等。
    const sleep = (ms) => new Promise((resolve) => {
      const flow = cliLoginFlow;
      if (!flow || flow.sid !== sid) { resolve(); return; }
      const wake = () => { clearTimeout(t); flow.pollWake = null; resolve(); };
      const t = setTimeout(() => { if (flow.pollWake === wake) flow.pollWake = null; resolve(); }, ms);
      flow.pollWake = wake;
    });
    for (let i = 0; i < 1200 && Date.now() < deadline; i += 1) {
      await sleep(i === 0 ? 150 : 300);
      if (!cliLoginFlow || cliLoginFlow.cancelled || cliLoginFlow.sid !== sid || cliLoginFlow.kind !== kind) return;
      if (!root.isConnected) { cliLoginFlow.active = false; return; }
      if (Date.now() > deadline) break;
      const st = await invoke('cli_login_status', { id: sid }).catch(() => null);
      if (!cliLoginFlow || cliLoginFlow.cancelled || cliLoginFlow.sid !== sid || cliLoginFlow.kind !== kind) return;
      if (!st) continue;
      const card = root.querySelector('.prov-cli-login-slot [data-cli-card]');
      if (st.url || st.login_url) {
        cliLoginFlow.url = st.url || st.login_url;
        if (card) {
          const a = card.querySelector('a.cli-login-reopen');
          if (a) a.setAttribute('href', cliLoginFlow.url);
          else {
            const btn = card.querySelector('button[data-cli-reopen]');
            if (btn) { const link = document.createElement('a'); link.className = 'cli-login-reopen'; link.target = '_blank'; link.rel = 'noreferrer'; link.textContent = '重新打开登录页'; link.href = cliLoginFlow.url; btn.replaceWith(link); }
          }
        }
      }
      if (st.state === 'succeeded') {
        cliLoginFlow = null;
        toast(st.message || (label + ' 登录成功，已接通'));
        await loadProviders(true);
        if (root.isConnected) renderProviders(root);
        if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
        return;
      }
      if (st.state === 'failed' || st.state === 'cancelled') {
        cliLoginFlow = null;
        toast(st.message || (label + ' 登录未完成'));
        await loadProviders(true);
        if (root.isConnected) renderProviders(root);
        return;
      }
      if (card) {
        const stTxt = card.querySelector('.cli-login-status-text');
        if (kind === 'codex') {
          if (st.needs_input && stTxt) stTxt.textContent = '请在浏览器窗口完成登录';
        } else if (kind === 'antigravity') {
          if (st.needs_input === true) {
            cliLoginFlow.needsInput = true;
            const box = card.querySelector('.cli-code-box');
            if (box) box.classList.add('is-needs-input');
            const inp = card.querySelector('.cli-login-code-input');
            if (inp) inp.classList.add('is-highlight');
            if (stTxt) stTxt.textContent = '请粘贴页面授权码';
          } else if (stTxt && !cliLoginFlow.needsInput) {
            stTxt.textContent = st.message ? '自动检测中 · 等待授权' : '自动检测中…';
          }
        } else if (kind === 'claude') {
          if (st.needs_input === true) {
            cliLoginFlow.foldOpen = true;
            const fold = card.querySelector('.login-code-fold');
            if (fold) fold.classList.add('open');
            const fb = card.querySelector('.cli-login-fold-btn');
            if (fb) fb.setAttribute('aria-expanded', 'true');
            if (stTxt) stTxt.textContent = '可粘贴登录码或等待自动检测';
          } else if (stTxt && !card.querySelector('.login-code-fold.open')) {
            stTxt.textContent = '自动检测中…';
          }
        }
      }
    }
    if (cliLoginFlow && cliLoginFlow.sid === sid) {
      cliLoginFlow = null;
      if (root.isConnected) renderProviders(root);
      toast('登录超时未完成，可重新点击登录');
    }
  }
  function askLoginCode(st) {
    return new Promise((resolve) => {
      const overlay = document.createElement('div');
      overlay.className = 'prov-code-overlay';
      overlay.innerHTML =
        '<div class="prov-code-modal" role="dialog" aria-modal="true" aria-labelledby="provCodeTitle">' +
          '<button type="button" class="prov-code-close" data-cancel aria-label="关闭">×</button>' +
          '<h2 class="prov-code-title" id="provCodeTitle">填入浏览器显示的登录码</h2>' +
          '<p class="prov-code-desc">' + esc(st.message || '如果浏览器页面没有自动完成跳转，请把它显示的那串登录码粘贴到这里。') + '</p>' +
          (st.url ? '<a class="prov-code-link" href="' + esc(st.url) + '" target="_blank" rel="noreferrer">浏览器没打开？点这里打开登录页</a>' : '') +
          '<input class="prov-code-input" type="text" autocomplete="one-time-code" spellcheck="false" placeholder="粘贴登录码" aria-label="登录码">' +
          '<p class="prov-code-err" aria-live="polite"></p>' +
          '<div class="prov-code-foot">' +
            '<button type="button" class="prov-btn btn btn-secondary" data-cancel>暂不填写</button>' +
            '<button type="button" class="prov-btn primary btn btn-primary" data-ok>提交代码</button>' +
          '</div>' +
        '</div>';
      document.body.appendChild(overlay);
      const input = overlay.querySelector('.prov-code-input');
      const err = overlay.querySelector('.prov-code-err');
      const done = (v) => { document.removeEventListener('keydown', onKey, true); overlay.remove(); resolve(v); };
      const submit = () => { const v = input.value.trim(); if (!v) { err.textContent = '先粘贴登录码再提交'; input.focus(); return; } done(v); };
      overlay.querySelector('[data-ok]').onclick = submit;
      overlay.querySelectorAll('[data-cancel]').forEach((b) => { b.onclick = () => done(null); });
      overlay.addEventListener('click', (e) => { if (e.target === overlay) done(null); });
      function onKey(e) {
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); done(null); }
        else if (e.key === 'Enter' && document.activeElement === input) { e.preventDefault(); submit(); }
      }
      document.addEventListener('keydown', onKey, true);
      setTimeout(() => input.focus(), 20);
    });
  }
  function initProvUI(root) {
    loadProviderDefs().then(() => { renderProviderList(root); }).catch((error) => toast(error));
    renderProviders(root);
    if (typeof window.refreshCustomProviderSection === 'function') window.refreshCustomProviderSection();
    loadProviders(false).then(() => {
      renderProviders(root);
      // 先显缓存，后台真探测刷新（不阻塞页面）
      loadProviders(true).then(() => {
        renderProviders(root);
        if (typeof window.__refreshModelCatalog === 'function') window.__refreshModelCatalog().catch(() => {});
      }).catch(() => {});
    }).catch((error) => toast(error));
    root.querySelectorAll('[data-prov-plus]').forEach((button) => {
      button.onclick = () => { if (typeof window.openProvModal === 'function') window.openProvModal(root); };
    });
    const refresh = root.querySelector('[data-prov-refresh]');
    if (refresh) {
      refresh.onclick = async () => {
        refresh.classList.add('spinning');
        const label = refresh.querySelector('span');
        if (label) label.textContent = '检查中…';
        providers = providers.map((provider) => ({ ...provider, status: 'checking', status_label: '正在检测提供方状态' }));
        renderProviders(root);
        try {
          await loadProviders(true);
          renderProviders(root);
          if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
          if (label) label.textContent = '刚刚检查';
          toast('已重新探测本机 CLI 与提供方状态');
        } catch (error) { toast(error); }
        finally { refresh.classList.remove('spinning'); }
      };
    }
    root.onclick = async (event) => {
      const foldBtn = event.target.closest('.cli-login-fold-btn');
      if (foldBtn) {
        const fold = foldBtn.closest('.login-code-fold');
        const open = fold.classList.toggle('open');
        foldBtn.setAttribute('aria-expanded', String(open));
        if (cliLoginFlow) cliLoginFlow.foldOpen = open;
        return;
      }
      const submitCodeBtn = event.target.closest('.cli-login-code-submit');
      if (submitCodeBtn) {
        const card = submitCodeBtn.closest('[data-cli-card]');
        const inp = card && card.querySelector('.cli-login-code-input');
        const code = (inp && inp.value || '').trim();
        if (!cliLoginFlow || !cliLoginFlow.active) { toast('登录会话已结束，请重新点登录'); return; }
        if (!code) { toast('先粘贴代码再提交'); if (inp) inp.focus(); return; }
        submitCodeBtn.disabled = true;
        try {
          await invoke('cli_login_input', { id: cliLoginFlow.sid, text: code });
          toast('授权码已提交，正在验证…');
          if (cliLoginFlow && typeof cliLoginFlow.pollWake === 'function') cliLoginFlow.pollWake();
          if (inp) inp.classList.remove('is-highlight');
        } catch (err) { toast('提交没成功：' + (err && err.message || err)); }
        finally { submitCodeBtn.disabled = false; }
        return;
      }
      const cancelBtn = event.target.closest('[data-cli-cancel]');
      if (cancelBtn) { cancelCliFlow(false, root); return; }
      const reopenLink = event.target.closest('a.cli-login-reopen');
      if (reopenLink) {
        event.preventDefault();
        const url = reopenLink.getAttribute('href') || (cliLoginFlow && cliLoginFlow.url) || '';
        if (!url) return;
        const sid = (cliLoginFlow && cliLoginFlow.sid) || '';
        try {
          await invoke('cli_login_open', { id: sid, session_id: sid, url });
          toast('已在系统浏览器打开登录页');
        } catch (err) { window.open(url, '_blank', 'noopener,noreferrer'); }
        return;
      }
      const reopenBtn = event.target.closest('button[data-cli-reopen]');
      if (reopenBtn && cliLoginFlow) {
        const kind = cliLoginFlow.kind, label = cliLoginFlow.label;
        cancelCliFlow(true, null);
        try {
          const session = await invoke('cli_login', { kind });
          const sid = session && session.id;
          if (!sid) throw new Error('未获取到登录会话 ID');
          cliLoginFlow = { kind, label, sid, url: session.url || session.auth_url || session.login_url || '', active: true, cancelled: false, foldOpen: false, needsInput: false, statusText: '自动检测中…' };
          renderProviders(root);
          runCliLoginPoll(root, kind, label, sid);
        } catch (err) { toast(err && err.message || String(err)); }
        return;
      }
      const installBtn = event.target.closest('[data-cli-install]');
      if (installBtn) {
        const kind = installBtn.dataset.cliInstall;
        const label = installBtn.textContent;
        installBtn.disabled = true; installBtn.textContent = '正在安装…（可能需要几分钟）';
        try {
          const probe = await invoke('cli_install', { kind });
          toast(probe && probe.installed ? '已安装，正在重新检测登录状态' : '安装完成，正在重新检测');
          await loadProviders(true); renderProviders(root);
          if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
        } catch (error) { toast(error); installBtn.disabled = false; installBtn.textContent = label; }
        return;
      }
      const loginBtn = event.target.closest('[data-cli-login]');
      if (loginBtn) {
        const provider = providers.find((item) => item.instance_id === selectedProviderId) || providers.find((p) => p.kind === loginBtn.dataset.cliLogin);
        const kind = window.normalizeCliKind ? window.normalizeCliKind(loginBtn.dataset.cliLogin) : loginBtn.dataset.cliLogin;
        const label = (provider && provider.label) || kind;
        if (cliLoginFlow && cliLoginFlow.active) { toast('当前已有正在进行的登录，请先完成或取消'); return; }
        try {
          const session = await invoke('cli_login', { kind });
          const sid = session && session.id;
          if (!sid) throw new Error('未获取到登录会话 ID');
          toast((session && session.message) || '已打开浏览器登录');
          cliLoginFlow = {
            kind, label, sid,
            url: session.url || session.auth_url || session.login_url || '',
            active: true, cancelled: false, foldOpen: false, needsInput: false, statusText: '自动检测中…'
          };
          renderProviders(root);
          runCliLoginPoll(root, kind, label, sid);
        } catch (error) { toast(error && error.message || String(error)); }
        return;
      }
      if (event.target.closest('[data-cli-redetect]')) {
        try {
          await loadProviders(true); renderProviders(root);
          if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
          toast('已重新探测本机 CLI 与提供方状态');
        } catch (error) { toast(error); }
        return;
      }
      const toggle = event.target.closest('[data-provider-switch]');
      if (toggle) {
        event.stopPropagation();
        const id = toggle.dataset.providerSwitch;
        const target = providers.find((provider) => provider.instance_id === id);
        if (!target) return;
        toggle.disabled = true;
        try {
          const snapshot = await invoke('provider_toggle', { instanceId: id, enabled: !target.enabled });
          providers = snapshot.providers || [];
          renderProviders(root);
          if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
          toast(target.label + (!target.enabled ? ' 已启用' : ' 已停用'));
        } catch (error) { toast(error); }
        finally { toggle.disabled = false; }
        return;
      }
      const row = event.target.closest('[data-provider-row]');
      if (row) {
        const targetP = providers.find((p) => String(p.instance_id) === String(row.dataset.providerRow));
        const targetKind = targetP && window.normalizeCliKind ? window.normalizeCliKind(targetP.kind) : (targetP && targetP.kind);
        if (cliLoginFlow && cliLoginFlow.active && targetKind !== cliLoginFlow.kind) cancelCliFlow(true, null);
        selectedProviderId = row.dataset.providerRow;
        providerModelQuery = '';
        renderProviders(root);
        return;
      }
      const defaultBtn = event.target.closest('[data-provider-default]');
      if (defaultBtn) {
        const provider = providers.find((item) => item.instance_id === selectedProviderId);
        const model = provider && (provider.models || []).find((item) => item.id === defaultBtn.dataset.providerDefault);
        if (model && model.channel_id) await setDefaultModel(root, model.channel_id, model.id);
        return;
      }
      const star = event.target.closest('[data-provider-star]');
      if (star) {
        const provider = providers.find((item) => item.instance_id === selectedProviderId);
        const model = provider && (provider.models || []).find((item) => item.id === star.dataset.providerStar);
        if (provider && model && model.channel_id) {
          try {
            providerPreferences = await invoke('model_favorite_toggle', { provider: model.channel_id, modelId: model.id });
            renderProviderEditor(root);
          } catch (error) { toast(error); }
        }
        return;
      }
      if (event.target.closest('[data-env-add]')) {
        const provider = providers.find((item) => item.instance_id === selectedProviderId);
        if (provider) {
          provider.env = (provider.env || []).concat([{ key: '', value: '', secret: false }]);
          renderProviderEditor(root);
          const keys = root.querySelectorAll('[data-env-key]');
          if (keys.length) keys[keys.length - 1].focus();
        }
        return;
      }
      const remove = event.target.closest('[data-env-del]');
      if (remove) {
        const provider = providers.find((item) => item.instance_id === selectedProviderId);
        if (provider) {
          const env = (provider.env || []).slice();
          env.splice(Number(remove.dataset.envDel), 1);
          invoke('provider_update', { instanceId: provider.instance_id, env }).then((snapshot) => {
            providers = snapshot.providers || [];
            renderProviders(root);
            toast('环境变量已删除');
          }).catch((error) => toast(error));
        }
      }
    };
    root.addEventListener('change', async (event) => {
      if (event.target.matches('[data-default-model]')) {
        const raw = String(event.target.value || '');
        if (!raw) { await clearDefaultModel(root); return; }
        const parts = raw.split('|');
        if (parts.length >= 2) await setDefaultModel(root, parts[0], parts.slice(1).join('|'));
        return;
      }
      const provider = providers.find((item) => item.instance_id === selectedProviderId);
      if (!provider) return;
      if (event.target.matches('[data-provider-label]')) {
        const value = event.target.value.trim();
        if (!value) return;
        try {
          const snapshot = await invoke('provider_update', { instanceId: provider.instance_id, label: value });
          providers = snapshot.providers || [];
          renderProviders(root);
        } catch (error) { toast(error); }
      } else if (event.target.matches('[data-provider-executable]')) {
        try {
          const snapshot = await invoke('provider_update', { instanceId: provider.instance_id, executable: event.target.value.trim() });
          providers = snapshot.providers || [];
          await invoke('provider_probe', { instanceId: provider.instance_id, force: true }).then((fresh) => { providers = fresh.providers || []; });
          renderProviders(root);
          toast('binaryPath 已保存并重新探测');
        } catch (error) { toast(error); }
      } else if (event.target.matches('[data-env-key]')) {
        const index = Number(event.target.dataset.envKey);
        if (provider.env && provider.env[index]) provider.env[index].key = event.target.value.trim();
      } else if (event.target.matches('[data-env-val]')) {
        const index = Number(event.target.dataset.envVal);
        const row = event.target.closest('[data-env-row]');
        if (provider.env && provider.env[index]) {
          provider.env[index].key = ((row && row.querySelector('[data-env-key]')) || {}).value || provider.env[index].key;
          provider.env[index].value = event.target.value;
        }
        await saveProviderEnvironment(root, provider);
      }
    });
    root.addEventListener('input', (event) => {
      if (event.target.matches('[data-prov-search]')) {
        providerQuery = event.target.value;
        renderProviderList(root);
        return;
      }
      if (!event.target.matches('[data-provider-model-search]')) return;
      providerModelQuery = event.target.value;
      const editor = root.querySelector('[data-prov-editor]');
      const scroll = editor ? editor.scrollTop : 0;
      renderProviderEditor(root);
      if (editor) editor.scrollTop = scroll;
      const input = root.querySelector('[data-provider-model-search]');
      if (input) { input.focus(); input.setSelectionRange(input.value.length, input.value.length); }
    });
    root.addEventListener('keydown', (event) => {
      if (event.target && event.target.classList && event.target.classList.contains('cli-login-code-input') && event.key === 'Enter') {
        event.preventDefault();
        const card = event.target.closest('[data-cli-card]');
        const sb = card && card.querySelector('.cli-login-code-submit');
        if (sb) sb.click();
        return;
      }
      const row = event.target.closest && event.target.closest('[data-provider-row]');
      if (row && (event.key === 'Enter' || event.key === ' ')) {
        event.preventDefault();
        const targetP = providers.find((p) => String(p.instance_id) === String(row.dataset.providerRow));
        const targetKind = targetP && window.normalizeCliKind ? window.normalizeCliKind(targetP.kind) : (targetP && targetP.kind);
        if (cliLoginFlow && cliLoginFlow.active && targetKind !== cliLoginFlow.kind) cancelCliFlow(true, null);
        selectedProviderId = row.dataset.providerRow;
        providerModelQuery = '';
        renderProviders(root);
      }
    });
  }
  window.initProvUI = initProvUI;
  window.__providerRows = () => providers;

  // ---------- add provider modal ----------
  function magpieStateInit() {
    return { mode: 'local', detect: 'idle', test: 'idle', remoteUrl: '', apiKey: '', detected: null, result: null, enabled: {}, error: '' };
  }
  function effortCount(model) { return (model.thinking_levels || []).length ? (model.thinking_levels || []).length + ' 档思考' : '无思考等级'; }
  function currentMagpieResult(st) { return st.magpie && st.magpie.result ? st.magpie.result : null; }
  function magpieModelPreview(st) {
    const result = currentMagpieResult(st);
    if (!result) return '<div class="mag-models-empty" style="font-size:12.5px;color:var(--sub);padding:8px 2px">测试连接后读取 Magpie 真实模型</div>';
    return result.models.map((model, index) => {
      const on = st.magpie.enabled[index] !== false;
      const brand = window.YanbanModelBadge ? window.YanbanModelBadge.iconHtml(model) : (model.brand_icon && window.LOBE_ICONS[model.brand_icon] ? icon(model.brand_icon) : '');
      return '<div class="mag-model-row' + (model.default_import === false && !on ? ' dup-off' : '') + '"><span class="mag-model-ico">' + brand + '</span>' +
        '<div class="mag-model-main"><div class="mag-model-name">' + esc(model.display_name) + '</div>' +
        '<div class="mag-model-src">' + esc(model.provider) + (model.account_label ? ' · ' + esc(model.account_label) : '') + '</div>' +
        (model.default_import === false ? '<span class="mag-dup-note">' + esc(model.dedupe_note || '与本地 CLI 同账号，默认跳过') + '</span>' : '') + '</div>' +
        '<span class="mag-effort">' + effortCount(model) + '</span>' +
        '<button class="prov-switch' + (on ? ' on' : '') + '" data-mag-model="' + index + '" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" aria-label="导入 ' + esc(model.display_name) + '"></button></div>';
    }).join('');
  }
  function magpieConfigHtml(st) {
    const mg = st.magpie || (st.magpie = magpieStateInit());
    const definition = definitionFor('magpie') || { kind: 'magpie', name: 'Magpie', icon: 'magpie', accent_color: '#16283F' };
    let html = '<div class="mag-intro">' + providerLogoFrom(definition) +
      '<div><div class="mag-intro-t">Magpie 多模型聚合通道</div><p>Magpie 聚合多个上游模型的通道，连接后自动导入全部模型</p></div></div>';
    html += '<div class="mag-label">连接方式</div><div class="mag-seg" role="group" aria-label="连接方式">' +
      '<button class="' + (mg.mode === 'local' ? 'sel' : '') + '" data-mag-mode="local" aria-pressed="' + (mg.mode === 'local') + '">本机 Magpie</button>' +
      '<button class="' + (mg.mode === 'remote' ? 'sel' : '') + '" data-mag-mode="remote" aria-pressed="' + (mg.mode === 'remote') + '">远程地址</button></div>';
    if (mg.mode === 'local') {
      const detection = mg.detected;
      const checking = mg.detect === 'checking';
      const text = checking ? '正在检测本机 Magpie…' : detection && detection.found
        ? '已检测到 Magpie 运行中 · <span class="mono">' + esc(detection.base_url) + '</span> · ' + detection.models.length + ' 个模型'
        : '未检测到本机 Magpie' + (detection && detection.message ? ' · ' + esc(detection.message) : '');
      html += '<div class="mag-detect"><span class="mag-dot' + (checking ? ' checking' : (detection && detection.found ? '' : ' bad')) + '"></span>' +
        '<span class="mag-detect-t">' + text + '</span><button class="prov-btn btn btn-secondary" data-mag-redetect' + (checking ? ' disabled' : '') + '>重新检测</button></div>';
    } else {
      html += '<div class="mag-remote"><div class="prov-form-row"><div><div class="ft">地址</div><div class="fd">远程 Magpie 服务地址（HTTPS）</div></div>' +
        '<input class="prov-input mono" id="magRemoteUrl" value="' + esc(mg.remoteUrl) + '" placeholder="https://magpie.example.com/v1" aria-label="远程 Magpie 地址"></div>' +
        '<div class="prov-form-row"><div><div class="ft">API Key</div><div class="fd">密钥只进入本机凭据库，不落明文</div></div>' +
        '<input class="prov-input mono" id="magApiKey" type="password" value="" placeholder="sk-…" aria-label="API Key" autocomplete="off"></div></div>';
    }
    let testButton;
    if (mg.test === 'testing') testButton = '<button class="prov-btn mag-test btn btn-secondary" data-mag-test disabled><span class="mag-spin"></span>正在测试连接…</button>';
    else if (mg.test === 'ok') testButton = '<button class="prov-btn mag-test ok btn btn-secondary" data-mag-test><span class="mag-check"><svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round"><path d="m4.5 12.5 5 5 10-11"/></svg></span>连接成功，导入 ' + (currentMagpieResult(st) ? currentMagpieResult(st).imported_count : 0) + ' 个模型</button>';
    else if (mg.test === 'fail') testButton = '<button class="prov-btn mag-test btn btn-secondary" data-mag-test>重新测试连接</button><span class="mag-test-hint" style="color:var(--danger)">' + esc(mg.error || '连接失败') + '</span>';
    else testButton = '<button class="prov-btn mag-test btn btn-secondary" data-mag-test>测试连接</button>';
    html += '<div class="mag-test-row">' + testButton + (mg.test === 'ok' ? '<span class="mag-test-hint">真实目录已读取；添加后可在模型选择器使用</span>' : '') + '</div>';
    const count = currentMagpieResult(st) ? currentMagpieResult(st).models.length : 0;
    html += '<div class="mag-models-head"><span class="t">模型预览</span><span class="mag-models-sub">共 ' + count + ' 个模型 · 关闭的模型不会导入 · 与本地同账号 CLI 模型默认跳过</span></div>';
    html += magpieModelPreview(st);
    return html;
  }
  async function runMagpieDetect(st) {
    if (st.magpie.test === 'testing') return;
    st.magpie.detect = 'checking';
    renderProvModal();
    try {
      const detected = await invoke('magpie_detect');
      st.magpie.detected = detected;
      st.magpie.detect = detected.found ? 'ok' : 'fail';
      if (detected.found) {
        st.magpie.result = { models: detected.models, imported_count: detected.models.filter((model) => model.default_import !== false).length, accounts: detected.accounts };
        st.magpie.enabled = {};
        detected.models.forEach((model, index) => { st.magpie.enabled[index] = model.default_import !== false; });
      }
    } catch (error) {
      st.magpie.detect = 'fail';
      st.magpie.error = (error && error.message) || 'Magpie 检测失败，请确认 Magpie 已启动后重试';
    }
    renderProvModal();
  }
  function bindMagpieConfig(body, st) {
    const mg = st.magpie;
    if (!mg) return;
    body.querySelectorAll('[data-mag-mode]').forEach((button) => {
      button.onclick = () => {
        if (mg.mode === button.dataset.magMode) return;
        collectProvModal();
        mg.mode = button.dataset.magMode;
        mg.test = 'idle';
        mg.error = '';
        renderProvModal();
      };
    });
    const redetect = body.querySelector('[data-mag-redetect]');
    if (redetect) redetect.onclick = () => runMagpieDetect(st);
    const url = body.querySelector('#magRemoteUrl');
    const key = body.querySelector('#magApiKey');
    if (url) url.addEventListener('input', () => { mg.remoteUrl = url.value.trim(); });
    if (key) key.addEventListener('input', () => { mg.apiKey = key.value; });
    const test = body.querySelector('[data-mag-test]');
    if (test) test.onclick = async () => {
      mg.test = 'testing';
      mg.error = '';
      renderProvModal();
      try {
        const addr = mg.mode === 'local' ? ((mg.detected && mg.detected.base_url) || 'http://127.0.0.1:3425/v1') : mg.remoteUrl;
        if (!addr) throw new Error('请填写远程 Magpie 地址');
        const result = await invoke('magpie_connect', { addr, key: mg.mode === 'remote' ? mg.apiKey : null });
        mg.result = result;
        mg.test = 'ok';
        mg.enabled = {};
        result.models.forEach((model, index) => { mg.enabled[index] = model.default_import !== false; });
        if (typeof window.__refreshModelCatalog === 'function') window.__refreshModelCatalog().catch(() => {});
      } catch (error) {
        mg.test = 'fail';
        mg.error = (error && error.message) || 'Magpie 连接失败，请检查地址与密钥后重试';
      }
      renderProvModal();
    };
    body.querySelectorAll('[data-mag-model]').forEach((button) => {
      button.onclick = () => {
        const index = Number(button.dataset.magModel);
        mg.enabled[index] = !(mg.enabled[index] !== false);
        renderProvModal();
      };
    });
    if (mg.mode === 'local' && !mg.detected && mg.detect !== 'checking') runMagpieDetect(st);
  }

  let provModalState = null;
  window.provModalState = provModalState;
  function modalDefinitions() {
    const showMore = provModalState && provModalState.showMore;
    return (providerDefs.length ? providerDefs : []).filter((definition) => showMore || !definition.folded);
  }
  function modalSelectedDefinition() {
    return (providerDefs.length ? providerDefs : []).find((definition) => definition.kind === provModalState.defKey) || null;
  }
  function renderProvModal() {
    const st = provModalState;
    if (!st) return;
    window.provModalState = st;
    const steps = $('#provSteps');
    if (steps) steps.innerHTML = ['选择连接方式', '完成连接'].map((name, index) => { const cur = st.step === 0 ? 0 : 1; return '<div class="prov-step' + (index === cur ? ' cur' : index < cur ? ' done' : '') + '"><span class="prov-step-num">' + (index < cur ? '✓' : index + 1) + '</span><span>' + name + '</span></div>'; }).join('');
    const body = $('#provStepBody');
    if (!body) return;
    let html = '';
    if (st.step === 0) {
      const optHtml = (definition) => {
        const selected = definition.kind === st.defKey;
        const existing = providers.find((p) => p.kind === definition.kind);
        return '<button class="prov-opt' + (selected ? ' sel' : '') + '" data-prov-opt="' + esc(definition.kind) + '">' + providerLogoFrom(definition) +
          '<span class="onm">' + esc(definition.name) + '</span>' +
          (existing ? '<span class="prov-tag">' + esc(statusTextCn(existing)) + '</span>' : '') +
          (definition.early_access ? '<span class="prov-tag">抢先体验</span>' : '') +
          '<span class="prov-opt-check"><svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="m4.5 12.5 5 5 10-11"/></svg></span></button>';
      };
      const defs = modalDefinitions();
      const detected = (d) => { const p = providers.find((item) => item.kind === d.kind); return p && switchUsable(p); };
      const catHtml = (title, items) => items.length ? '<div class="prov-opt-cat">' + title + '</div><div class="prov-opt-grid">' + items.map(optHtml).join('') + '</div>' : '';
      html = catHtml('本机已检测 CLI', defs.filter((d) => d.kind !== 'magpie' && detected(d))) +
        catHtml('支持未安装 CLI', defs.filter((d) => d.kind !== 'magpie' && !detected(d))) +
        '<div class="prov-opt-cat">厂商预设（只填 API 密钥）/ 自定义连接</div><div class="prov-opt-grid">' +
        '<button class="prov-opt" data-prov-open-custom="select"><span class="prov-logo" style="background:#52687F">厂</span><span class="onm">厂商预设</span></button>' +
        '<button class="prov-opt" data-prov-open-custom="custom"><span class="prov-logo" style="background:#52687F">+</span><span class="onm">自定义连接</span></button></div>' +
        catHtml('Magpie 独立入口', defs.filter((d) => d.kind === 'magpie'));
      const anyFolded = (providerDefs || []).some((definition) => definition.folded);
      if (anyFolded && !st.showMore) html += '<button class="prov-show-more" data-prov-more>显示更多</button>';
    } else if (st.step === 1) {
      const definition = modalSelectedDefinition();
      html = '<div class="prov-form-row"><div><div class="ft">显示名称</div><div class="fd">这个实例的显示名称</div></div>' +
        '<input class="prov-input" id="provLabel" value="' + esc(st.label || (definition ? definition.name : '')) + '" aria-label="显示名称"></div>' +
        '<div class="prov-form-row"><div><div class="ft">实例标识</div><div class="fd">唯一标识，仅小写字母、数字与连字符</div></div>' +
        '<input class="prov-input mono" id="provInstanceId" value="' + esc(st.instanceId || (definition ? definition.kind : '')) + '" aria-label="实例标识"></div>' +
        '<div class="prov-form-row"><div><div class="ft">标识颜色</div><div class="fd">列表中标识这个实例的颜色</div></div>' +
        '<span class="prov-color-wrap"><input type="color" class="prov-color" id="provColor" value="' + st.color + '" aria-label="标识颜色">' +
        '<input class="prov-input mono" id="provColorHex" value="' + st.color + '" style="width:96px" aria-label="标识颜色十六进制"></span></div>';
    } else {
      const definition = modalSelectedDefinition();
      if (definition && definition.kind === 'magpie') {
        html = magpieConfigHtml(st);
      } else if (definition && definition.cli) {
        html = '<div class="prov-noconfig">' + esc(definition.name) + ' 将自动查找本机安装位置，添加后自动检测登录状态。<br>未安装时可在模型页点「安装」，未登录时点「登录」。</div>' +
          '<details class="prov-advanced"><summary>高级设置</summary>' +
          '<div class="prov-form-row"><div><div class="ft">可执行文件路径</div><div class="fd">留空则从 PATH 与已知安装目录查找</div></div>' +
          '<input class="prov-input mono" id="provBinary" value="' + esc(st.binaryPath) + '" placeholder="' + esc(definition.binary) + '" aria-label="可执行文件路径"></div></details>';
      } else {
        html = '<div class="prov-noconfig">' + esc(definition ? definition.name : '') + ' 无需额外配置。<br>添加后将通过注册表发现可用的模型。</div>';
      }
    }
    body.innerHTML = html;
    const back = $('#provBack');
    if (back) { back.style.display = st.step === 0 ? 'none' : ''; back.textContent = '上一步'; }
    const next = $('#provNext');
    if (next) next.textContent = st.step === 2 ? '添加' : '下一步';
    body.querySelectorAll('[data-prov-opt]').forEach((element) => {
      element.onclick = () => {
        st.defKey = element.dataset.provOpt;
        st.label = '';
        st.instanceId = '';
        st.binaryPath = '';
        st.magpie = magpieStateInit();
        renderProvModal();
      };
    });
    const more = body.querySelector('[data-prov-more]');
    if (more) more.onclick = () => { st.showMore = true; renderProvModal(); };
    body.querySelectorAll('[data-prov-open-custom]').forEach((element) => {
      element.onclick = () => {
        if (typeof window.openCustomProviderForm === 'function') {
          window.closeProvModal();
          window.openCustomProviderForm({ mode: element.dataset.provOpenCustom });
        } else toast('桌面核心未连接，厂商预设/自定义连接暂不可用');
      };
    });
    const color = body.querySelector('#provColor');
    const hex = body.querySelector('#provColorHex');
    if (color && hex) {
      color.addEventListener('input', () => { st.color = color.value; hex.value = color.value; });
      hex.addEventListener('change', () => {
        if (/^#[0-9a-fA-F]{6}$/.test(hex.value.trim())) { st.color = hex.value.trim(); color.value = st.color; }
      });
    }
    if (st.step === 2 && st.defKey === 'magpie') bindMagpieConfig(body, st);
  }
  function collectProvModal() {
    const st = provModalState;
    if (!st) return;
    const label = $('#provLabel');
    const instance = $('#provInstanceId');
    const binary = $('#provBinary');
    if (label) st.label = label.value.trim();
    if (instance) st.instanceId = instance.value.trim();
    if (binary) st.binaryPath = binary.value.trim();
    const url = $('#magRemoteUrl');
    const key = $('#magApiKey');
    if (url && st.magpie) st.magpie.remoteUrl = url.value.trim();
    if (key && st.magpie) st.magpie.apiKey = key.value;
  }
  window.openProvModal = function (root) {
    provModalState = { step: 0, defKey: 'codex', showMore: false, label: '', instanceId: '', color: '#1F1F1F', binaryPath: '', magpie: magpieStateInit(), root };
    window.provModalState = provModalState;
    const overlay = $('#provOverlay');
    if (overlay) overlay.classList.add('open');
    renderProvModal();
  };
  window.closeProvModal = function () {
    const overlay = $('#provOverlay');
    if (overlay) overlay.classList.remove('open');
  };
  window.renderProvModal = renderProvModal;
  window.bindMagpieConfig = bindMagpieConfig;

  const cancelButton = $('#provCancel');
  if (cancelButton) {
    const clone = cancelButton.cloneNode(true);
    cancelButton.replaceWith(clone);
    clone.onclick = () => window.closeProvModal();
  }
  const overlay = $('#provOverlay');
  if (overlay) overlay.addEventListener('click', (event) => { if (event.target === overlay) window.closeProvModal(); });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && overlay && overlay.classList.contains('open')) window.closeProvModal();
  });
  const backButton = $('#provBack');
  if (backButton) {
    const clone = backButton.cloneNode(true);
    backButton.replaceWith(clone);
    clone.onclick = () => {
      collectProvModal();
      if (provModalState && provModalState.step > 0) { provModalState.step = 0; renderProvModal(); }
    };
  }
  const nextButton = $('#provNext');
  if (nextButton) {
    const clone = nextButton.cloneNode(true);
    nextButton.replaceWith(clone);
    clone.onclick = async () => {
      const st = provModalState;
      if (!st) return;
      collectProvModal();
      if (st.step < 2) { st.step = 2; renderProvModal(); return; }
      const definition = modalSelectedDefinition();
      if (!definition) return;
      if (definition.kind === 'magpie' && (!st.magpie.result || st.magpie.test !== 'ok')) {
        toast('请先测试连接，确认 Magpie 真实模型已导入');
        return;
      }
      const label = st.label || definition.name;
      const lower = ((st.instanceId || definition.kind).toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '')) || definition.kind;
      try {
        const snapshot = await invoke('provider_add', {
          kind: definition.kind,
          label,
          instanceId: lower,
          accentColor: st.color,
          executable: definition.kind === 'magpie' ? null : (st.binaryPath || null)
        });
        providers = snapshot.providers || [];
        selectedProviderId = providers.some((provider) => provider.instance_id === lower) ? lower : (providers.find((provider) => provider.kind === definition.kind) || {}).instance_id || '';
        providerModelQuery = '';
        window.closeProvModal();
        const root = st.root;
        if (root) renderProviders(root);
        if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
        toast('已添加提供方「' + label + '」');
      } catch (error) { toast(error); }
    };
  }

  // 更新指示器由 update.js 单独渲染（两行百分比+速度），此处不再重复绑定，避免覆盖。

})();
