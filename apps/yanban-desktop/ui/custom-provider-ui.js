// Shared full-field custom provider form used by 设置·模型 and the model onboarding page.
(() => {
  'use strict';
  const invoke = window.__yanbanInvoke;
  if (!invoke) return;
  const $ = (selector) => document.querySelector(selector);
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  // 错误一律提炼成人话：后端结构化错误取 error/message + next_action，
  // 绝不把 undefined / [object Object] / TypeError 原文甩给用户。
  function errText(error) {
    if (!error) return '操作失败，请重试';
    if (typeof error === 'string') {
      const t = error.trim();
      return t && t !== 'undefined' && t !== '[object Object]' ? t.replace(/^Error:\s*/, '') : '操作失败，请重试';
    }
    const parts = [];
    const main = [error.message, error.error, error.detail].find((x) => typeof x === 'string' && x.trim() && x.trim() !== 'undefined' && x.trim() !== '[object Object]');
    if (main) parts.push(main.trim().replace(/^Error:\s*/, ''));
    if (typeof error.next_action === 'string' && error.next_action.trim() && !parts.join(' ').includes(error.next_action.trim())) parts.push(error.next_action.trim());
    if (typeof error.nextAction === 'string' && error.nextAction.trim() && !parts.join(' ').includes(error.nextAction.trim())) parts.push(error.nextAction.trim());
    return parts.length ? parts.join('。') : '操作失败，请检查 Base URL 与 API Key 后重试';
  }
  function currentPresetId() {
    const sel = $('#cpPreset');
    return (sel && sel.value) || (state && state.provider && state.provider.preset_id) || null;
  }
  const PROTOCOLS = [
    ['openai_chat', 'OpenAI 兼容'],
    ['openai_responses', 'OpenAI Responses'],
    ['anthropic', 'Anthropic 兼容'],
    ['gemini', 'Gemini 兼容'],
    ['system_one', 'System One'],
  ];
  const BUILTIN_ICONS = ['cloud', 'star', 'gateway', 'spark', 'grid', 'local', 'orbit', 'codex', 'deepseek', 'openai', 'claude', 'gemini', 'qwen', 'kimi', 'grok', 'doubao'];
  const MODEL_TILE_COLORS = ['#3D5A80', '#2F7A63', '#7A5AA6', '#B45F3C', '#2E6F9E', '#8A6D1F', '#A64D6B', '#4B6B8A', '#3C7A89', '#6A5ACD', '#2F855A', '#9B4F96'];
  const BRAND_RULES = [
    ['claude', /claude|anthropic|opus|sonnet|haiku|fable/],
    ['gemini', /gemini|google|palm/],
    ['deepseek', /deepseek|深度求索/],
    ['kimi', /kimi|moonshot|月之暗面/],
    ['qwen', /qwen|通义|alibaba|dashscope|bailian|百炼/],
    ['grok', /grok|xai/],
    ['doubao', /doubao|豆包|volcengine|火山|bytedance/],
    ['codearts', /codearts|huawei|华为/],
    ['hunyuan', /hunyuan|混元|tencent|(?:^|[^a-z0-9])hy(?![a-z])/],
    ['workbuddy', /workbuddy/],
    ['antigravity', /antigravity|\bagy\b/],
    ['muse', /muse/],
    ['minimax', /minimax/],
    ['zhipu', /zhipu|glm|智谱/],
    ['baidu', /baidu|qianfan|千帆|ernie|百度/],
    ['ollama', /ollama/],
    ['lmstudio', /lm studio|lmstudio/],
    ['magpie', /magpie/],
    ['openai', /openai|chatgpt|\bgpt|codex|\bo1\b|\bo3\b|\bo4\b/],
  ];
  const SOURCE_LABELS = {
    link: '主页图标链接',
    favicon: 'favicon.ico',
    'panel-logo': '面板 /api/status logo',
    'user-url': '手动指定的图标地址',
    tile: '名称首字母字砖',
  };
  let overlay = null;
  let state = null;
  let presetsLoaded = null;
  function iconHtml(key) {
    if (key && String(key).startsWith('data:image/')) return '<img src="' + esc(key) + '" alt="">';
    if (key && window.lobeIcon && window.LOBE_ICONS && window.LOBE_ICONS[key]) return window.lobeIcon(key);
    return '<span class="cp-builtin-letter">' + esc((key || '?').slice(0, 1).toUpperCase()) + '</span>';
  }
  function hashColor(seed) {
    let hash = 0x811c9dc5;
    const text = String(seed || 'yanban').trim().toLowerCase();
    for (let i = 0; i < text.length; i += 1) {
      hash ^= text.charCodeAt(i);
      hash = Math.imul(hash, 0x01000193) >>> 0;
    }
    return MODEL_TILE_COLORS[hash % MODEL_TILE_COLORS.length];
  }
  function localTile(letter, color) {
    const safe = String(letter || '?').slice(0, 1).toUpperCase() || '?';
    const fill = /^#[0-9a-f]{6}$/i.test(color || '') ? color : '#3D5A80';
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64"><rect width="64" height="64" rx="14" fill="' + fill + '"/><text x="32" y="43" text-anchor="middle" font-family="Segoe UI,Arial,sans-serif" font-size="32" font-weight="600" fill="#ffffff">' + esc(safe) + '</text></svg>';
    return 'data:image/svg+xml;base64,' + btoa(unescape(encodeURIComponent(svg)));
  }
  function brandKeyForModel(model) {
    if (model && model.brand_icon && window.LOBE_ICONS && window.LOBE_ICONS[model.brand_icon]) return model.brand_icon;
    const text = [model && model.brand_icon, model && model.id, model && model.name].filter(Boolean).join(' ').toLowerCase();
    for (const [key, pattern] of BRAND_RULES) {
      if (pattern.test(text) && window.LOBE_ICONS && window.LOBE_ICONS[key]) return key;
    }
    return '';
  }
  function modelIconHtml(model) {
    if (window.YanbanModelBadge) return '<span class="cp-model-ico">' + window.YanbanModelBadge.iconHtml(model) + '</span>';
    const key = brandKeyForModel(model);
    if (key && typeof window.lobeIcon === 'function') return '<span class="cp-model-ico">' + window.lobeIcon(key) + '</span>';
    const seed = (model && (model.id || model.name)) || '?';
    const letter = String(seed).trim().slice(0, 1).toUpperCase() || '?';
    return '<span class="cp-model-ico"><span class="cp-model-tile" style="background:' + hashColor(seed) + '">' + esc(letter) + '</span></span>';
  }
  function modelStatusHtml(model) {
    if (model.statusKind === 'checking') return '<span class="cp-model-status checking"><span class="cp-spinner"></span>检测中</span>';
    if (model.statusKind === 'ok') return '<span class="cp-model-status ok" title="' + esc(model.message || '') + '">可用' + (model.latency_ms !== null && model.latency_ms !== undefined ? ' · ' + esc(model.latency_ms) + ' ms' : '') + '</span>';
    if (model.statusKind === 'bad') return '<span class="cp-model-status bad" title="' + esc(model.message || '') + '">失败</span>';
    return '';
  }
  function setProtocol(key) {
    if (!state) return;
    state.protocol = key;
    overlay.querySelectorAll('[data-cp-protocol]').forEach((button) => {
      const selected = button.dataset.cpProtocol === key;
      button.classList.toggle('sel', selected);
      button.setAttribute('aria-pressed', String(selected));
    });
  }
  function setBilling(mode) {
    if (!state) return;
    state.billingMode = mode;
    overlay.querySelectorAll('[data-cp-billing]').forEach((button) => {
      const selected = button.dataset.cpBilling === mode;
      button.classList.toggle('sel', selected);
      button.setAttribute('aria-pressed', String(selected));
    });
  }
  function setIcon(key) {
    if (!state) return;
    state.icon = key || '';
    const preview = $('#cpIconPreview');
    if (preview) preview.innerHTML = iconHtml(state.icon);
    const builtin = $('#cpIconBuiltin');
    if (builtin && !String(state.icon).startsWith('data:image/')) builtin.value = state.icon;
  }
  function setStatus(id, text, ok) {
    const node = $('#' + id);
    if (!node) return;
    node.textContent = text || '';
    node.classList.toggle('ok', ok === true);
    node.classList.toggle('bad', ok === false);
  }
  function newModel(id, name, brandIcon, checked, isNew) {
    return {
      id: String(id || '').trim(),
      name: String(name || id || '').trim() || String(id || '').trim(),
      brand_icon: String(brandIcon || ''),
      checked: checked !== false,
      isNew: isNew === true,
      statusKind: '',
      status: '',
      message: '',
      latency_ms: null,
    };
  }
  function savedModelSet() {
    return new Set((state && state.savedModels ? state.savedModels : []).map((id) => String(id).trim()).filter(Boolean));
  }
  function setModelsFromFetched(fetched) {
    if (!state) return;
    const saved = savedModelSet();
    const hadSaved = saved.size > 0;
    const existing = new Map((state.models || []).map((model) => [model.id, model]));
    const next = [];
    (Array.isArray(fetched) ? fetched : []).forEach((raw) => {
      const id = String(typeof raw === 'string' ? raw : (raw && (raw.id || raw.model_id || raw.model)) || '').trim();
      if (!id) return;
      if (next.some((model) => model.id === id)) return;
      const prev = existing.get(id);
      const name = String((raw && typeof raw === 'object' && raw.name) || id).trim() || id;
      const brandIcon = String((raw && typeof raw === 'object' && raw.brand_icon) || '');
      const isNew = hadSaved && !saved.has(id) && !prev;
      const checked = prev ? prev.checked : (hadSaved ? saved.has(id) : true);
      const model = newModel(id, name, brandIcon, checked, isNew);
      if (prev && prev.statusKind) {
        model.statusKind = prev.statusKind;
        model.status = prev.status;
        model.message = prev.message;
        model.latency_ms = prev.latency_ms;
      }
      next.push(model);
    });
    existing.forEach((model, id) => {
      if (!next.some((item) => item.id === id)) next.push(model);
    });
    state.models = next;
    renderModelList();
  }
  function filteredModels() {
    if (!state) return [];
    const query = String(state.modelSearch || '').trim().toLowerCase();
    return (state.models || []).filter((model) => {
      if (state.onlySelected && !model.checked) return false;
      if (!query) return true;
      return ((model.name || '') + ' ' + (model.id || '')).toLowerCase().indexOf(query) !== -1;
    });
  }
  function renderModelList() {
    if (!state) return;
    const list = $('#cpModelList');
    if (!list) return;
    const models = state.models || [];
    const shown = filteredModels();
    const selectedCount = models.filter((model) => model.checked).length;
    const count = $('#cpModelCount');
    if (count) count.textContent = '显示 ' + models.length + ' 个模型（已启用优先）· 已选 ' + selectedCount;
    if (!models.length) {
      list.innerHTML = '<div class="cp-model-empty">还没有模型：点击「获取模型」自动拉取真实目录，或在上面手动输入模型 ID 加入并勾选。</div>';
      return;
    }
    if (!shown.length) {
      list.innerHTML = '<div class="cp-model-empty">' + (state.onlySelected ? '尚无已选模型，取消「只看已选」可勾选其他模型。' : '没有匹配的模型。') + '</div>';
      return;
    }
    // 已启用（已勾选）优先，与 Alma 模型列表一致
    const orderedShown = shown.slice().sort((a, b) => (b.checked ? 1 : 0) - (a.checked ? 1 : 0));
    list.innerHTML = orderedShown.map((model) => {
      const name = model.name || model.id;
      return '<div class="cp-model-row' + (model.checked ? ' sel' : '') + '" data-cp-model-row="' + esc(model.id) + '" role="listitem">' +
        '<label class="cp-model-check"><input type="checkbox" data-cp-model-check="' + esc(model.id) + '"' + (model.checked ? ' checked' : '') + ' aria-label="选择 ' + esc(name) + '"></label>' +
        modelIconHtml(model) +
        '<div class="cp-model-main"><div class="cp-model-name">' + esc(name) + (model.isNew ? '<span class="cp-new-tag" title="与已保存列表对比的新模型">新模型</span>' : '') + '</div>' +
        '<div class="cp-model-id">' + esc(model.id) + '</div></div>' +
        modelStatusHtml(model) +
        '</div>';
    }).join('');
  }
  function mergeManualModel(raw) {
    if (!state) return false;
    const id = String(raw || '').trim();
    if (!id) return false;
    const existing = (state.models || []).find((model) => model.id === id);
    if (existing) {
      existing.checked = true;
    } else {
      state.models = (state.models || []).concat([newModel(id, id, '', true, false)]);
    }
    renderModelList();
    return true;
  }
  function ensureDom() {
    if (overlay) return;
    overlay = document.createElement('div');
    overlay.className = 'cp-overlay';
    overlay.id = 'cpOverlay';
    overlay.innerHTML =
      '<div class="cp-modal" role="dialog" aria-modal="true" aria-labelledby="cpTitle">' +
      '<header class="cp-head"><div><h2 id="cpTitle">自定义供应商</h2><p class="cp-sub">填好地址和 API 密钥，获取模型并勾选，保存即可使用</p></div><button class="cp-close" id="cpClose" aria-label="关闭">×</button></header>' +
      '<div class="cp-body">' +
      '<div class="cp-preset" id="cpPresetRow" hidden>' +
      '<div class="cp-preset-head"><span class="cp-preset-title">选择厂商</span><span class="cp-preset-count" id="cpPresetCount"></span></div>' +
      '<div class="cp-preset-search"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg><input id="cpPresetSearch" placeholder="搜索厂商名称或域名" spellcheck="false" aria-label="搜索厂商"></div>' +
      '<div class="cp-preset-grid" id="cpPresetGrid" role="listbox" aria-label="厂商预设"></div>' +
      '<select id="cpPreset" hidden aria-hidden="true" tabindex="-1"><option value="">选择厂商预设…</option></select>' +
      '<p class="cp-hint" id="cpPresetNote">选择后自动填入官方 Base URL，只需填 API 密钥，再点「获取模型」勾选要启用的模型。密钥只存本机凭据库，不会上传。</p>' +
      '</div>' +
      '<label class="cp-field" id="cpNameField"><span>名称</span><input id="cpName" maxlength="80" placeholder="例如：我的中转 / DeepSeek"></label>' +
      '<label class="cp-field" id="cpBaseField"><span>Base URL</span><input id="cpBase" placeholder="https://api.example.com/v1" spellcheck="false"></label>' +
      '<label class="cp-field"><span>API 密钥</span><div class="cp-inline"><input id="cpKey" type="password" autocomplete="off" placeholder="sk-…（保存后只存本机凭据库）"><button type="button" class="cp-eye" id="cpKeyEye" aria-label="显示密钥">显示</button></div></label>' +
      '<div class="cp-field cp-model-field"><span>模型（勾选要启用的）</span>' +
      '<div class="cp-inline cp-model-actions"><input id="cpModelSearch" class="cp-model-search" placeholder="搜索模型" spellcheck="false" aria-label="搜索模型"><button type="button" class="cp-btn btn btn-secondary" id="cpFetchModels">获取模型</button><button type="button" class="cp-btn btn btn-secondary" id="cpSelectAll">全选</button><button type="button" class="cp-btn btn btn-secondary" id="cpInvertSelected">反选</button><span class="cp-model-count" id="cpModelCount">已选 0 / 共 0</span><span class="cp-status" id="cpModelStatus" role="status"></span></div>' +
      '<div class="cp-inline cp-model-manual"><input id="cpModelManual" placeholder="手动输入模型 ID（回车或点「加入并勾选」）" spellcheck="false" aria-label="手动输入模型 ID"><button type="button" class="cp-btn btn btn-secondary" id="cpAddModel">加入并勾选</button></div>' +
      '<div class="cp-model-list" id="cpModelList" role="list"></div>' +
      '</div>' +
      '<details class="cp-advanced" id="cpAdvanced"><summary>高级设置（一般不用改）</summary>' +
      '<label class="cp-field"><span>标识（可选，留空自动生成）</span><input id="cpId" maxlength="64" placeholder="my-endpoint"></label>' +
      '<div class="cp-field"><span>协议（不确定时点检测协议自动识别）</span><div class="cp-seg cp-protocols" role="group" aria-label="协议">' + PROTOCOLS.map((item) => '<button type="button" data-cp-protocol="' + item[0] + '">' + esc(item[1]) + '</button>').join('') + '</div></div>' +
      '<div class="cp-inline"><button type="button" class="cp-btn btn btn-secondary" id="cpDetect">检测协议</button><span class="cp-status" id="cpDetectStatus" role="status"></span></div>' +
      '<div class="cp-detect-list" id="cpDetectList"></div>' +
      '<div class="cp-grid">' +
      '<label class="cp-field"><span>试用模型</span><input id="cpTrial" placeholder="用于检测协议的模型 ID"></label>' +
      '<label class="cp-field"><span>密钥名称（可选）</span><input id="cpKeyName" maxlength="80" placeholder="例如：主账号密钥"></label>' +
      '</div>' +
      '<div class="cp-field"><span>图标</span><div class="cp-icon-row"><span class="cp-icon-preview" id="cpIconPreview"></span><select id="cpIconBuiltin" aria-label="内置图标">' + BUILTIN_ICONS.map((key) => '<option value="' + key + '">' + key + '</option>').join('') + '</select><button type="button" class="cp-btn btn btn-secondary" id="cpIconFile">选择图片</button><button type="button" class="cp-btn btn btn-secondary" id="cpIconFetch">获取图标</button><input id="cpIconFileInput" type="file" accept="image/*" hidden></div>' +
      '<div class="cp-inline cp-icon-url-row"><input id="cpIconUrl" placeholder="图标 URL 或官网地址（可选，留空按 Base URL 自动查找）" spellcheck="false" aria-label="图标 URL 或官网地址"><span class="cp-hint" id="cpIconHint">逐级查找主页图标 / favicon / 面板 logo；失败自动用首字母字砖</span></div></div>' +
      '<div class="cp-field"><span>模型工具</span><div class="cp-inline"><label class="cp-check"><input type="checkbox" id="cpOnlySelected"> 只看已选</label><button type="button" class="cp-btn btn btn-secondary" id="cpTestModels">逐个检测已选模型</button><button type="button" class="cp-btn btn btn-secondary" id="cpClearSelected">清空勾选</button></div></div>' +
      '<div class="cp-grid">' +
      '<label class="cp-field"><span>路由错误处理</span><select id="cpRouteErrors"><option value="retry">自动重试一次</option><option value="fail">直接报错</option></select></label>' +
      '<label class="cp-field"><span>流式输出</span><select id="cpStreaming"><option value="true">开启流式</option><option value="false">关闭流式</option></select></label>' +
      '<label class="cp-field"><span>计费方式</span><div class="cp-seg" role="group" aria-label="计费方式"><button type="button" data-cp-billing="auto">自动</button><button type="button" data-cp-billing="package">套餐</button><button type="button" data-cp-billing="paygo">按量付费</button></div></label>' +
      '<label class="cp-field"><span>对我免费</span><select id="cpFree"><option value="false">否</option><option value="true">是</option></select></label>' +
      '</div>' +
      '<div class="cp-field"><span>上下文窗口（快捷）</span><div class="cp-chips" id="cpContextChips">' + ['128K', '200K', '256K', '400K', '512K', '1M'].map((value) => '<button type="button" data-cp-context="' + value + '">' + value + '</button>').join('') + '</div><input id="cpContextWindow" placeholder="默认值，如 128K"><textarea id="cpContextWindows" rows="2" spellcheck="false" placeholder="按模型覆盖：model-id=200K（每行一条）"></textarea></div>' +
      '<div class="cp-field"><span>最大输出（快捷）</span><div class="cp-chips" id="cpMaxChips">' + ['8K', '16K', '32K', '64K', '128K'].map((value) => '<button type="button" data-cp-max="' + value + '">' + value + '</button>').join('') + '</div><input id="cpMaxOutput" placeholder="如 8K"></div>' +
      '<div class="cp-grid">' +
      '<label class="cp-field"><span>价格倍率</span><input id="cpPrice" type="number" min="0" max="1000" step="0.01" value="1"></label>' +
      '<label class="cp-field"><span>充值折扣（1–10 折）</span><input id="cpDiscount" type="number" min="0" max="10" step="0.1" value="10"></label>' +
      '</div>' +
      '<label class="cp-field"><span>时段倍率（每行 HH:mm-HH:mm=倍率）</span><textarea id="cpTimeMultiplier" rows="2" spellcheck="false" placeholder="00:00-08:00=0.8"></textarea></label>' +
      '<label class="cp-field"><span>余额查询地址</span><div class="cp-inline"><input id="cpBalanceUrl" placeholder="https://api.example.com/user/balance" spellcheck="false"><select id="cpBalanceMethod" aria-label="余额查询方法"><option value="GET">GET</option><option value="POST">POST</option></select><button type="button" class="cp-btn btn btn-secondary" id="cpBalanceTest">查询余额</button></div><span class="cp-status" id="cpBalanceStatus" role="status"></span></label>' +
      '<label class="cp-field"><span>更多端点（每行 name=path）</span><textarea id="cpExtraEndpoints" rows="2" spellcheck="false" placeholder="models=/models\nchat=/chat/completions"></textarea></label>' +
      '</details>' +
      '</div>' +
      '<footer class="cp-foot"><span class="cp-status" id="cpSaveStatus" role="status"></span><span class="cp-spacer"></span><button type="button" class="cp-btn btn btn-secondary" id="cpCancel">取消</button><button type="button" class="cp-btn primary btn btn-primary" id="cpSave">保存自定义供应商</button></footer>' +
      '</div>' +
      '</div>';
    document.body.appendChild(overlay);
    overlay.querySelectorAll('[data-cp-protocol]').forEach((button) => {
      button.onclick = () => setProtocol(button.dataset.cpProtocol);
    });
    overlay.querySelectorAll('[data-cp-billing]').forEach((button) => {
      button.onclick = () => setBilling(button.dataset.cpBilling);
    });
    $('#cpClose').onclick = close;
    $('#cpCancel').onclick = close;
    overlay.onclick = (event) => { if (event.target === overlay) close(); };
    document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && overlay.classList.contains('show')) close(); });
    $('#cpKeyEye').onclick = () => {
      const input = $('#cpKey');
      const show = input.type === 'password';
      input.type = show ? 'text' : 'password';
      $('#cpKeyEye').textContent = show ? '隐藏' : '显示';
      $('#cpKeyEye').setAttribute('aria-label', show ? '隐藏密钥' : '显示密钥');
    };
    $('#cpDetect').onclick = async () => {
      const base = $('#cpBase').value.trim();
      const key = $('#cpKey').value.trim();
      if (!base) { setStatus('cpDetectStatus', '请先填写 Base URL', false); return; }
      setStatus('cpDetectStatus', '正在逐个协议真实请求探测…');
      $('#cpDetectList').innerHTML = '';
      try {
        const report = await invoke('custom_provider_detect', { baseUrl: base, apiKey: key || null, providerId: state.providerId || null, presetId: currentPresetId(), trialModel: $('#cpTrial').value.trim() || null });
        const attempts = (report && Array.isArray(report.attempts)) ? report.attempts : [];
        $('#cpDetectList').innerHTML = attempts.map((attempt) => '<div class="cp-detect-row ' + (attempt.ok ? 'ok' : 'bad') + '"><span class="cp-dot"></span><strong>' + esc(attempt.label || 'OpenAI 兼容') + '</strong><span>' + esc(attempt.message || '') + '</span><em>' + (attempt.latency_ms ?? 0) + ' ms</em></div>').join('');
        if (report && report.detected) {
          setProtocol(report.detected);
          setStatus('cpDetectStatus', '检测成功：' + (report.detected_label || report.detected), true);
          if (report.models && report.models.length && !(state.models || []).length) {
            setModelsFromFetched(report.models);
            setStatus('cpModelStatus', '已带入 ' + report.models.length + ' 个真实模型', true);
          }
        } else {
          setStatus('cpDetectStatus', '未检测到可用协议：请核对 Base URL / 密钥 / 试用模型', false);
        }
      } catch (error) { setStatus('cpDetectStatus', errText(error), false); }
    };
    $('#cpFetchModels').onclick = async () => {
      const base = $('#cpBase').value.trim();
      if (!base) {
        const presetOnly = state && state.mode === 'select' && !state.providerId;
        setStatus('cpModelStatus', presetOnly ? '请先在上面选择一家厂商' : '请先填写 Base URL', false);
        const target = presetOnly ? $('#cpPresetSearch') : $('#cpBase');
        if (target) target.focus();
        return;
      }
      setStatus('cpModelStatus', '正在拉取真实模型列表…');
      try {
        const result = await invoke('custom_provider_fetch_models', { baseUrl: base, protocol: state.protocol, apiKey: $('#cpKey').value.trim() || null, providerId: state.providerId || null, presetId: currentPresetId() });
        setModelsFromFetched(Array.isArray(result) ? result : (result && result.models));
        const selected = (state.models || []).filter((model) => model.checked).length;
        setStatus('cpModelStatus', ((result&&result.message)||(selected?'已拉取模型':'没拉到模型：请核对密钥和网络，或手动输入模型 ID')) + ' · 已勾选 ' + selected + ' 个，保存只存已选', !!selected);
      } catch (error) { setStatus('cpModelStatus', errText(error), false); }
    };
    $('#cpTestModels').onclick = async () => {
      const base = $('#cpBase').value.trim();
      const selected = (state.models || []).filter((model) => model.checked);
      if (!base || !selected.length) { setStatus('cpModelStatus', '请先填写 Base URL 并勾选至少一个模型', false); return; }
      selected.forEach((model) => {
        model.statusKind = 'checking';
        model.status = '检测中';
        model.message = '';
        model.latency_ms = null;
      });
      renderModelList();
      setStatus('cpModelStatus', '正在逐个真实检测 ' + selected.length + ' 个已选模型…');
      try {
        const results = await invoke('custom_provider_test_models', { baseUrl: base, protocol: state.protocol, apiKey: $('#cpKey').value.trim() || null, providerId: state.providerId || null, presetId: currentPresetId(), models: selected.map((model) => model.id) });
        const byId = new Map((results || []).map((result) => [result.model || result.id, result]));
        selected.forEach((model) => {
          const result = byId.get(model.id);
          if (result) {
            model.statusKind = result.ok ? 'ok' : 'bad';
            model.status = result.ok ? '可用' : '失败';
            model.message = result.message || '';
            model.latency_ms = result.latency_ms;
          } else {
            model.statusKind = 'bad';
            model.status = '失败';
            model.message = '检测结果未返回该模型';
          }
        });
        const passed = (results || []).filter((result) => result.ok).length;
        setStatus('cpModelStatus', passed + '/' + (results || []).length + ' 个已选模型真实检测成功', passed === (results || []).length);
      } catch (error) {
        selected.forEach((model) => {
          if (model.statusKind === 'checking') {
            model.statusKind = 'bad';
            model.status = '失败';
            model.message = errText(error);
          }
        });
        setStatus('cpModelStatus', errText(error), false);
      }
      renderModelList();
    };
    $('#cpSelectAll').onclick = () => {
      if (!state) return;
      (state.models || []).forEach((model) => { model.checked = true; });
      renderModelList();
      setStatus('cpModelStatus', '已全选 ' + (state.models || []).length + ' 个模型', true);
    };
    $('#cpInvertSelected').onclick = () => {
      if (!state) return;
      (state.models || []).forEach((model) => { model.checked = !model.checked; });
      renderModelList();
      setStatus('cpModelStatus', '已反选，当前已勾选 ' + (state.models || []).filter((model) => model.checked).length + ' 个模型', true);
    };
    $('#cpClearSelected').onclick = () => {
      if (!state) return;
      (state.models || []).forEach((model) => { model.checked = false; });
      renderModelList();
      setStatus('cpModelStatus', '已清空勾选（保存将不包含任何模型）');
    };
    $('#cpModelSearch').oninput = () => {
      if (!state) return;
      state.modelSearch = $('#cpModelSearch').value || '';
      renderModelList();
    };
    $('#cpOnlySelected').onchange = () => {
      if (!state) return;
      state.onlySelected = Boolean($('#cpOnlySelected').checked);
      renderModelList();
    };
    $('#cpAddModel').onclick = () => {
      const input = $('#cpModelManual');
      if (!state || !input) return;
      const parts = String(input.value || '').split(/[,\n，\r]/).map((item) => item.trim()).filter(Boolean);
      if (!parts.length) { setStatus('cpModelStatus', '请先输入模型 ID', false); return; }
      parts.forEach((part) => mergeManualModel(part));
      input.value = '';
      setStatus('cpModelStatus', '已加入并勾选 ' + parts.length + ' 个手动模型 ID', true);
      input.focus();
    };
    $('#cpModelManual').onkeydown = (event) => {
      if (event.key !== 'Enter') return;
      event.preventDefault();
      $('#cpAddModel').click();
    };
    function syncModelSelectionInPlace(model) {
      const list = $('#cpModelList');
      if (!list || !state) return;
      const all = state.models || [];
      const count = $('#cpModelCount');
      const selectedCount = all.filter((m) => m.checked).length;
      if (count) count.textContent = '显示 ' + all.length + ' 个模型（已启用优先）· 已选 ' + selectedCount;
      const row = list.querySelector('[data-cp-model-row="' + CSS.escape(model.id) + '"]');
      if (state.onlySelected && !model.checked) {
        if (row) row.remove();
        if (!list.querySelector('[data-cp-model-row]')) renderModelList();
        return;
      }
      if (row) {
        row.classList.toggle('sel', !!model.checked);
        const cb = row.querySelector('[data-cp-model-check]');
        if (cb && cb.checked !== !!model.checked) cb.checked = !!model.checked;
      }
    }
    $('#cpModelList').addEventListener('change', (event) => {
      const box = event.target.closest('[data-cp-model-check]');
      if (!box || !state) return;
      const model = (state.models || []).find((item) => item.id === box.dataset.cpModelCheck);
      if (!model) return;
      model.checked = box.checked;
      syncModelSelectionInPlace(model);
    });
    $('#cpModelList').addEventListener('click', (event) => {
      if (!state || event.target.closest('input')) return;
      const row = event.target.closest('[data-cp-model-row]');
      if (!row) return;
      const model = (state.models || []).find((item) => item.id === row.dataset.cpModelRow);
      if (!model) return;
      model.checked = !model.checked;
      syncModelSelectionInPlace(model);
    });
    $('#cpIconBuiltin').onchange = () => setIcon($('#cpIconBuiltin').value);
    $('#cpIconFile').onclick = () => $('#cpIconFileInput').click();
    $('#cpIconFileInput').onchange = () => {
      const file = $('#cpIconFileInput').files && $('#cpIconFileInput').files[0];
      if (!file) return;
      if (file.size > 512 * 1024) { setStatus('cpSaveStatus', '图片需小于 512KiB', false); return; }
      const reader = new FileReader();
      reader.onload = () => setIcon(String(reader.result || ''));
      reader.readAsDataURL(file);
    };
    $('#cpIconFetch').onclick = async () => {
      const base = $('#cpBase').value.trim();
      const target = $('#cpIconUrl').value.trim();
      const name = $('#cpName').value.trim();
      if (!base && !target) { setStatus('cpSaveStatus', '请先填写 Base URL，或手动填写图标 URL / 官网地址', false); return; }
      const looksImage = /\.(ico|png|svg|jpe?g|gif|webp|avif|bmp)(\?|#|$)/i.test(target);
      const args = { baseUrl: base, iconUrl: target && looksImage ? target : null, website: target && !looksImage ? target : null, name: name || null };
      setStatus('cpSaveStatus', '正在查找站点图标…');
      try {
        const result = await invoke('custom_provider_fetch_icon', args);
        if (result && result.data_url) {
          setIcon(result.data_url);
          if (result.is_tile) {
            setStatus('cpSaveStatus', result.message || '未找到可用站点图标，已用名称首字母彩色字砖兜底；可手动填写图标 URL 或官网地址重试', null);
            const hint = $('#cpIconHint');
            if (hint) hint.textContent = '已用首字母字砖兜底，可填写图标 URL 或官网地址重新获取';
          } else {
            setStatus('cpSaveStatus', '已获取站点图标（' + (SOURCE_LABELS[result.source] || result.source || '站点') + '）', true);
            const hint = $('#cpIconHint');
            if (hint) hint.textContent = '已从' + (SOURCE_LABELS[result.source] || result.source || '站点') + '获取图标';
          }
        } else {
          setIcon(localTile(name || '?', hashColor(name || base || 'yanban')));
          setStatus('cpSaveStatus', '未获取到图标，已用名称首字母字砖兜底；可手动填写图标 URL 或官网地址重试');
        }
      } catch (error) {
        const letter = (name || base || '?').trim().slice(0, 1).toUpperCase() || '?';
        setIcon(localTile(letter, hashColor(name || base || 'yanban')));
        setStatus('cpSaveStatus', '获取图标失败，已用名称首字母彩色字砖兜底；可手动填写图标 URL 或官网地址重试');
      }
    };
    $('#cpBalanceTest').onclick = async () => {
      const url = $('#cpBalanceUrl').value.trim();
      if (!url) { setStatus('cpBalanceStatus', '请先填写余额查询地址', false); return; }
      setStatus('cpBalanceStatus', '正在查询…');
      try {
        const result = await invoke('custom_provider_balance_preview', { url, method: $('#cpBalanceMethod').value, apiKey: $('#cpKey').value.trim() || null });
        setStatus('cpBalanceStatus', result.message, true);
      } catch (error) { setStatus('cpBalanceStatus', errText(error), false); }
    };
    overlay.querySelectorAll('[data-cp-context]').forEach((button) => { button.onclick = () => { $('#cpContextWindow').value = button.dataset.cpContext; }; });
    overlay.querySelectorAll('[data-cp-max]').forEach((button) => { button.onclick = () => { $('#cpMaxOutput').value = button.dataset.cpMax; }; });
    $('#cpPresetSearch').oninput = () => renderPresetGrid();
    $('#cpPresetSearch').onkeydown = (event) => {
      if (event.key === 'Escape' && event.target.value) {
        event.preventDefault(); event.stopPropagation();
        event.target.value = ''; renderPresetGrid(); return;
      }
      if (event.key === 'Enter') {
        const first = $('#cpPresetGrid').querySelector('[data-cp-preset-id]');
        if (first) { event.preventDefault(); first.click(); }
      }
      if (event.key === 'ArrowDown') {
        const first = $('#cpPresetGrid').querySelector('[data-cp-preset-id]');
        if (first) { event.preventDefault(); first.focus(); }
      }
    };
    $('#cpPresetGrid').addEventListener('keydown', (event) => {
      const card = event.target.closest('[data-cp-preset-id]');
      if (!card || !['ArrowRight', 'ArrowLeft', 'ArrowDown', 'ArrowUp'].includes(event.key)) return;
      const cards = Array.from($('#cpPresetGrid').querySelectorAll('[data-cp-preset-id]'));
      const cols = Math.max(1, Math.round($('#cpPresetGrid').clientWidth / 180));
      const step = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowDown' ? cols : -cols;
      const next = cards[cards.indexOf(card) + step];
      if (next) { event.preventDefault(); next.focus(); }
    });
    $('#cpPresetGrid').addEventListener('click', (event) => {
      const card = event.target.closest('[data-cp-preset-id]');
      if (!card) return;
      const select = $('#cpPreset');
      select.value = card.dataset.cpPresetId;
      select.dispatchEvent(new Event('change'));
    });
    $('#cpPreset').onchange = () => {
      const preset = (state.presets || []).find((item) => item.id === $('#cpPreset').value);
      syncPresetSelection();
      if (!preset) return;
      $('#cpName').value = preset.name;
      $('#cpBase').value = preset.endpoint;
      // 换厂商后清掉上一家的模型勾选，避免把旧模型存到新厂商名下
      state.models = [];
      state.savedModels = [];
      state.modelSearch = '';
      const modelSearch = $('#cpModelSearch'); if (modelSearch) modelSearch.value = '';
      renderModelList();
      setStatus('cpModelStatus', '已选「' + preset.name + '」，填 API 密钥后点「获取模型」');
      setProtocol('openai_chat');
      const brandKey = presetBrandKey(preset);
      if (brandKey) setIcon(brandKey);
      else if (preset.icon && BUILTIN_ICONS.indexOf(preset.icon) !== -1) setIcon(preset.icon);
      const parts = [preset.note, preset.docs].filter(Boolean).map((text) => esc(text));
      if (!parts.length) parts.push('已选「' + esc(preset.name) + '」，官方 Base URL 已填好，只需填 API 密钥，再点「获取模型」勾选要启用的模型。');
      if (preset.key_url && /^https?:\/\//i.test(preset.key_url)) {
        parts.push('<a class="cp-preset-key-link" href="' + esc(preset.key_url) + '" target="_blank" rel="noopener noreferrer">获取 API 密钥 ↗</a>');
      }
      $('#cpPresetNote').innerHTML = parts.join(' · ');
      const keyInput = $('#cpKey');
      if (keyInput) keyInput.focus();
    };
    $('#cpSave').onclick = async () => {
      if (!state) return;
      const name = $('#cpName').value.trim();
      const base = $('#cpBase').value.trim();
      const presetOnly = state.mode === 'select' && !state.providerId;
      if (presetOnly && !($('#cpPreset') && $('#cpPreset').value)) {
        setStatus('cpSaveStatus', '请先选择一家厂商', false);
        const search = $('#cpPresetSearch'); if (search) search.focus();
        return;
      }
      if (!name || !base) {
        setStatus('cpSaveStatus', '名称与 Base URL 必填', false);
        const target = !name ? $('#cpName') : $('#cpBase');
        if (target) target.focus();
        return;
      }
      try {
        const parsed = new URL(base);
        if (!/^https?:$/.test(parsed.protocol)) throw new Error('bad protocol');
      } catch (error) {
        setStatus('cpSaveStatus', 'Base URL 格式不对，请填写 https:// 开头的完整地址', false);
        if (!presetOnly) $('#cpBase').focus();
        return;
      }
      if (presetOnly && !$('#cpKey').value.trim() && !(state.provider && state.provider.has_key)) {
        setStatus('cpSaveStatus', '请填写 API 密钥', false);
        $('#cpKey').focus();
        return;
      }
      if (!(state.models || []).some((model) => model.checked)) {
        setStatus('cpSaveStatus', '还没有勾选模型：点「获取模型」拉取后勾选，或手动输入模型 ID 加入', false);
        const fetchBtn = $('#cpFetchModels'); if (fetchBtn) fetchBtn.focus();
        return;
      }
      const modelsText = (state.models || []).filter((model) => model.checked).map((model) => model.id).join(', ');
      const input = {
        id: state.provider ? state.provider.id : $('#cpId').value.trim(),
        // 厂商预设身份随保存带给后端（preset:<id>:<模型> 通道），
        // 编辑已有连接时沿用它保存过的预设身份。
        preset_id: ($('#cpPreset') && $('#cpPreset').value) || (state.provider && state.provider.preset_id) || '',
        name,
        protocol: state.protocol,
        endpoint: base,
        keyName: $('#cpKeyName').value.trim(),
        icon: state.icon,
        trialModel: $('#cpTrial').value.trim(),
        models: modelsText,
        routeErrors: $('#cpRouteErrors').value,
        streaming: $('#cpStreaming').value === 'true',
        contextWindow: $('#cpContextWindow').value.trim(),
        contextWindows: $('#cpContextWindows').value,
        maxOutput: $('#cpMaxOutput').value.trim(),
        priceMultiplier: Number($('#cpPrice').value || 1),
        rechargeDiscount: Number($('#cpDiscount').value || 10),
        freeForMe: $('#cpFree').value === 'true',
        billingMode: state.billingMode,
        timeMultiplier: $('#cpTimeMultiplier').value,
        balanceUrl: $('#cpBalanceUrl').value.trim(),
        balanceMethod: $('#cpBalanceMethod').value,
        extraEndpoints: $('#cpExtraEndpoints').value,
      };
      const key = $('#cpKey').value.trim();
      $('#cpSave').disabled = true;
      setStatus('cpSaveStatus', '正在保存并真实探测模型目录…');
      try {
        const view = await invoke('custom_provider_save', { provider: input, apiKey: key || null });
        if (view && view.id) deletedCustomIds.delete(view.id);
        const saved = view;
        const callback = state && state.onSaved;
        // 保存成功立即关窗，目录刷新放后台，不让用户等探测（主人 2026-12-24 定）
        close();
        toast('已保存自定义供应商「' + saved.name + '」');
        if (typeof window.refreshCustomProviderSection === 'function') window.refreshCustomProviderSection();
        if (typeof window.__refreshModelCatalog === 'function') window.__refreshModelCatalog().catch(() => {});
        if (callback) callback(saved);
        if (window.__customProviderOnSaved) window.__customProviderOnSaved(saved);
      } catch (error) { setStatus('cpSaveStatus', errText(error), false); }
      finally { $('#cpSave').disabled = false; }
    };
  }
  function fill(view) {
    $('#cpName').value = view.name || '';
    $('#cpId').value = view.id || '';
    $('#cpId').disabled = true;
    $('#cpBase').value = view.endpoint || '';
    $('#cpKeyName').value = view.key_name || '';
    $('#cpTrial').value = view.trial_model || '';
    $('#cpRouteErrors').value = view.route_errors || 'retry';
    $('#cpStreaming').value = view.streaming === false ? 'false' : 'true';
    $('#cpContextWindow').value = view.context_window || '128K';
    $('#cpContextWindows').value = view.context_windows || '';
    $('#cpMaxOutput').value = view.max_output || '8K';
    $('#cpPrice').value = view.price_multiplier === undefined ? 1 : view.price_multiplier;
    $('#cpDiscount').value = view.recharge_discount === undefined ? 10 : view.recharge_discount;
    $('#cpFree').value = view.free_for_me ? 'true' : 'false';
    $('#cpTimeMultiplier').value = view.time_multiplier || '';
    $('#cpBalanceUrl').value = view.balance_url || '';
    $('#cpBalanceMethod').value = view.balance_method || 'GET';
    $('#cpExtraEndpoints').value = view.extra_endpoints || '';
    if (view.preset_id && $('#cpPreset')) $('#cpPreset').value = view.preset_id;
    $('#cpKey').value = '';
    $('#cpKey').placeholder = view.has_key ? '已保存密钥 ' + (view.key_masked || '') + '（留空保持不变）' : 'sk-…（保存后只存本机凭据库）';
    $('#cpIconUrl').value = '';
    $('#cpModelSearch').value = '';
    $('#cpOnlySelected').checked = false;
    $('#cpModelManual').value = '';
    state.modelSearch = '';
    state.onlySelected = false;
    state.savedModels = (view.models || []).slice();
    state.models = state.savedModels.map((id) => newModel(id, id, '', true, false));
    renderModelList();
    setProtocol(view.protocol || 'openai_chat');
    setBilling(view.billing_mode || 'auto');
    setIcon(view.icon || 'cloud');
    $('#cpAdvanced').open = false;
  }
  function presetDomain(endpoint) {
    const text = String(endpoint || '').trim();
    try { return new URL(text).hostname || text; } catch (error) { return text.replace(/^https?:\/\//i, '').split('/')[0]; }
  }
  function presetBrandKey(preset) {
    if (!preset) return '';
    if (preset.icon && window.LOBE_ICONS && window.LOBE_ICONS[preset.icon]) return preset.icon;
    return brandKeyForModel({ id: String(preset.id || '') + ' ' + presetDomain(preset.endpoint), name: preset.name, brand_icon: preset.icon || '' });
  }
  function presetIconHtml(preset) {
    const icon = String((preset && preset.icon) || '');
    if (icon.startsWith('data:image/') || /^https?:\/\//i.test(icon)) return '<img src="' + esc(icon) + '" alt="">';
    const key = presetBrandKey(preset);
    if (key && typeof window.lobeIcon === 'function') return window.lobeIcon(key);
    const seed = (preset && (preset.name || preset.id)) || '?';
    const letter = String(seed).trim().slice(0, 1).toUpperCase() || '?';
    return '<span class="cp-preset-tile" style="background:' + hashColor(seed) + '">' + esc(letter) + '</span>';
  }
  function syncPresetSelection() {
    const grid = $('#cpPresetGrid');
    const select = $('#cpPreset');
    if (!grid || !select) return;
    grid.querySelectorAll('[data-cp-preset-id]').forEach((card) => {
      const selected = card.dataset.cpPresetId === select.value;
      card.classList.toggle('sel', selected);
      card.setAttribute('aria-selected', String(selected));
    });
  }
  function renderPresetGrid() {
    const grid = $('#cpPresetGrid');
    if (!grid || !state) return;
    const presets = state.presets || [];
    const query = String(($('#cpPresetSearch') || {}).value || '').trim().toLowerCase();
    const shown = presets.filter((preset) => {
      if (!query) return true;
      return (String(preset.name || '') + ' ' + String(preset.id || '') + ' ' + presetDomain(preset.endpoint)).toLowerCase().indexOf(query) !== -1;
    });
    const count = $('#cpPresetCount');
    if (count) count.textContent = presets.length ? (query ? shown.length + ' / ' + presets.length + ' 家' : '共 ' + presets.length + ' 家') : '';
    if (!presets.length) {
      grid.innerHTML = '<div class="cp-preset-empty">暂无可用厂商预设，可关闭后改用自定义连接填写地址。</div>';
      return;
    }
    if (!shown.length) {
      grid.innerHTML = '<div class="cp-preset-empty">没有匹配「' + esc(query) + '」的厂商，换个名称或域名试试。</div>';
      return;
    }
    const selectedId = ($('#cpPreset') || {}).value || '';
    grid.innerHTML = shown.map((preset) => {
      const selected = preset.id === selectedId;
      const domain = presetDomain(preset.endpoint);
      return '<button type="button" class="cp-preset-card' + (selected ? ' sel' : '') + '" data-cp-preset-id="' + esc(preset.id) + '" role="option" aria-selected="' + String(selected) + '" title="' + esc(preset.name) + ' · ' + esc(preset.endpoint) + '">' +
        '<span class="cp-preset-ico">' + presetIconHtml(preset) + '</span>' +
        '<span class="cp-preset-main"><span class="cp-preset-name">' + esc(preset.name) + '</span><span class="cp-preset-domain">' + esc(domain) + '</span></span>' +
        '<span class="cp-preset-check" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><path d="m5 13 4 4L19 7"/></svg></span>' +
        '</button>';
    }).join('');
  }
  async function loadPresets() {
    const grid = $('#cpPresetGrid');
    if (grid && !(state.presets || []).length) grid.innerHTML = '<div class="cp-preset-empty">正在加载厂商…</div>';
    if (!presetsLoaded) presetsLoaded = invoke('provider_presets').catch(() => []);
    const loaded = await presetsLoaded;
    state.presets = (Array.isArray(loaded) ? loaded : []).filter((preset) => preset && preset.id && preset.endpoint)
      .map((preset) => Object.assign({}, preset, { name: String(preset.name || preset.id) }));
    const select = $('#cpPreset');
    while (select.options.length > 1) select.remove(1);
    state.presets.forEach((preset) => {
      const option = document.createElement('option');
      option.value = preset.id;
      option.textContent = preset.name + ' · ' + preset.endpoint;
      select.appendChild(option);
    });
    const search = $('#cpPresetSearch');
    if (search) search.value = '';
    renderPresetGrid();
  }
  async function open(options = {}) {
    ensureDom();
    state = {
      mode: options.mode || 'custom',
      providerId: options.providerId || '',
      provider: null,
      protocol: 'openai_chat',
      billingMode: 'auto',
      icon: 'cloud',
      presets: [],
      onSaved: options.onSaved || null,
      models: [],
      savedModels: [],
      modelSearch: '',
      onlySelected: false,
    };
    $('#cpTitle').textContent = options.mode === 'select' ? '厂商预设（只填 API 密钥）' : '自定义连接';
    const presetOnly = options.mode === 'select' && !options.providerId;
    $('#cpNameField').hidden = presetOnly;
    $('#cpBaseField').hidden = presetOnly;
    $('#cpSave').textContent = presetOnly ? '保存' : '保存自定义供应商';
    const sub = overlay.querySelector('.cp-sub');
    if (sub) sub.textContent = presetOnly ? '选厂商，填 API 密钥，获取模型并勾选，保存即可使用' : '填好地址和 API 密钥，获取模型并勾选，保存即可使用';
    $('#cpPresetRow').hidden = options.mode !== 'select';
    $('#cpPreset').value = '';
    $('#cpPresetNote').textContent = '选择后自动填入官方 Base URL，只需填 API 密钥，再点「获取模型」勾选要启用的模型。密钥只存本机凭据库，不会上传。';
    $('#cpDetectList').innerHTML = '';
    setStatus('cpDetectStatus', '');
    setStatus('cpModelStatus', '');
    setStatus('cpBalanceStatus', '');
    setStatus('cpSaveStatus', '');
    $('#cpIconHint').textContent = '逐级查找主页图标 / favicon / 面板 logo；失败自动用首字母字砖';
    $('#cpId').disabled = false;
    $('#cpId').value = '';
    ['cpName', 'cpBase', 'cpTrial', 'cpKeyName', 'cpKey', 'cpModelSearch', 'cpModelManual', 'cpIconUrl', 'cpContextWindows', 'cpTimeMultiplier', 'cpBalanceUrl', 'cpExtraEndpoints'].forEach((id) => { $('#' + id).value = ''; });
    $('#cpOnlySelected').checked = false;
    $('#cpRouteErrors').value = 'retry';
    $('#cpStreaming').value = 'true';
    $('#cpContextWindow').value = '128K';
    $('#cpMaxOutput').value = '8K';
    $('#cpPrice').value = '1';
    $('#cpDiscount').value = '10';
    $('#cpFree').value = 'false';
    $('#cpBalanceMethod').value = 'GET';
    setProtocol('openai_chat');
    setBilling('auto');
    setIcon('cloud');
    renderModelList();
    overlay.classList.add('show');
    if (options.mode === 'select') await loadPresets();
    if (options.providerId) {
      try {
        state.provider = await invoke('custom_provider_get', { id: options.providerId });
        fill(state.provider);
      } catch (error) { setStatus('cpSaveStatus', errText(error), false); }
    }
    setTimeout(() => { const target = presetOnly ? $('#cpPresetSearch') : $('#cpName'); if (target) target.focus(); }, 30);
  }
  function close() {
    if (overlay) overlay.classList.remove('show');
    state = null;
  }
  window.openCustomProviderForm = open;
  window.closeCustomProviderForm = close;

  let customListGeneration = 0;
  const deletedCustomIds = new Set();
  async function refreshCustomProviderSection() {
    const generation = ++customListGeneration;
    const list = document.querySelector('[data-custom-provider-list]');
    if (!list) return;
    try {
      const items = (await invoke('custom_provider_list')).filter((item) => !deletedCustomIds.has(item.id));
      // 并发刷新时只认最后一次，避免删除前的旧列表回写复活已删供应商
      if (generation !== customListGeneration) return;
      if (!items.length) {
        list.innerHTML = '<div class="prov-models-note">尚未添加自定义供应商</div>';
        return;
      }
      const sortedItems = items.slice().sort((a, b) => (a.usable ? 0 : 1) - (b.usable ? 0 : 1));
      list.innerHTML = sortedItems.map((item) => '<div class="prov-row" data-custom-provider="' + esc(item.id) + '" tabindex="0" role="button">' +
        '<span class="prov-logo prov-logo-ico">' + iconHtml(item.icon) + '</span>' +
        '<div class="prov-row-main"><div class="prov-row-name"><span class="nm">' + esc(item.name) + '</span></div>' +
        '<div class="prov-status"><span class="prov-dot ' + (item.usable ? 'ok' : 'bad') + '"></span><span>' + esc(item.protocol_label) + ' · ' + (item.usable ? '可用' : '未探测/不可用') + ' · ' + item.models.length + ' 模型</span></div></div>' +
        '<button class="prov-env-x" data-custom-provider-remove="' + esc(item.id) + '" title="删除" aria-label="删除">×</button></div>').join('');
      list.querySelectorAll('[data-custom-provider]').forEach((row) => {
        row.onclick = (event) => {
          if (event.target.closest('[data-custom-provider-remove]')) return;
          open({ providerId: row.dataset.customProvider });
        };
      });
      list.querySelectorAll('[data-custom-provider-remove]').forEach((button) => {
        button.onclick = async (event) => {
          event.stopPropagation();
          const id = button.dataset.customProviderRemove;
          const row = button.closest('[data-custom-provider]');
          const name = row && row.querySelector('.nm') ? row.querySelector('.nm').textContent : '此自定义供应商';
          const ok = typeof window.showModal === 'function'
            ? await window.showModal({ title: '删除自定义供应商', text: '删除「' + name + '」？其地址与配置将被移除。', okText: '删除', danger: true })
            : false;
          if (!ok) return;
          try {
            deletedCustomIds.add(id);
            customListGeneration += 1;
            document.querySelectorAll('[data-custom-provider="' + id + '"]').forEach((el) => el.remove());
            await invoke('custom_provider_remove', { id });
            await refreshCustomProviderSection();
            if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
            toast('自定义供应商已删除');
          } catch (error) { toast(errText(error)); await refreshCustomProviderSection().catch(() => {}); }
        };
      });
    } catch (error) {
      list.innerHTML = '<div class="prov-models-note">' + esc(errText(error)) + '</div>';
    }
  }
  window.refreshCustomProviderSection = refreshCustomProviderSection;
  window.__customProviderRevive = (id) => deletedCustomIds.delete(id);
  document.addEventListener('click', (event) => {
    const custom = event.target.closest('[data-prov-custom]');
    if (custom) { event.preventDefault(); open({ mode: 'custom' }); return; }
    const select = event.target.closest('[data-prov-select]');
    if (select) { event.preventDefault(); open({ mode: 'select' }); return; }
  });
  document.addEventListener('DOMContentLoaded', () => setTimeout(refreshCustomProviderSection, 500));
})();
