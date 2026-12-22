// Shared full-field custom provider form used by 设置·模型 and the model onboarding page.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core || !tauri.core.invoke) return;
  const invoke = tauri.core.invoke;
  const $ = (selector) => document.querySelector(selector);
  const esc = window.escHtml || ((text) => String(text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch])));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const PROTOCOLS = [
    ['openai_chat', 'OpenAI 兼容'],
    ['openai_responses', 'OpenAI Responses'],
    ['anthropic', 'Anthropic 兼容'],
    ['gemini', 'Gemini 兼容'],
    ['system_one', 'System One'],
  ];
  const BUILTIN_ICONS = ['cloud', 'star', 'gateway', 'spark', 'grid', 'local', 'orbit', 'codex', 'deepseek', 'openai', 'claude', 'gemini', 'qwen', 'kimi', 'grok', 'doubao'];
  let overlay = null;
  let state = null;
  let presetsLoaded = null;
  function iconHtml(key) {
    if (key && String(key).startsWith('data:image/')) return '<img src="' + esc(key) + '" alt="">';
    if (key && window.lobeIcon && window.LOBE_ICONS && window.LOBE_ICONS[key]) return window.lobeIcon(key);
    return '<span class="cp-builtin-letter">' + esc((key || '?').slice(0, 1).toUpperCase()) + '</span>';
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
  function ensureDom() {
    if (overlay) return;
    overlay = document.createElement('div');
    overlay.className = 'cp-overlay';
    overlay.id = 'cpOverlay';
    overlay.innerHTML =
      '<div class="cp-modal" role="dialog" aria-modal="true" aria-labelledby="cpTitle">' +
      '<header class="cp-head"><div><h2 id="cpTitle">自定义供应商</h2><p class="cp-sub">五协议适配、模型拉取与逐个探活、高级计费与余额查询</p></div><button class="cp-close" id="cpClose" aria-label="关闭">×</button></header>' +
      '<div class="cp-body">' +
      '<div class="cp-preset" id="cpPresetRow" hidden><label>自选提供方<select id="cpPreset"><option value="">选择已有提供方预设…</option></select></label><p class="cp-hint" id="cpPresetNote">选择后自动填入官方 Base URL，仍走同一全字段表单。</p></div>' +
      '<div class="cp-grid">' +
      '<label class="cp-field"><span>名称</span><input id="cpName" maxlength="80" placeholder="例如：我的中转 / Magpie 本机"></label>' +
      '<label class="cp-field"><span>标识（可选，留空自动生成）</span><input id="cpId" maxlength="64" placeholder="my-endpoint"></label>' +
      '</div>' +
      '<div class="cp-field"><span>协议分段</span><div class="cp-seg cp-protocols" role="group" aria-label="协议">' + PROTOCOLS.map((item) => '<button type="button" data-cp-protocol="' + item[0] + '">' + esc(item[1]) + '</button>').join('') + '</div></div>' +
      '<label class="cp-field"><span>Base URL</span><div class="cp-inline"><input id="cpBase" placeholder="https://api.example.com/v1" spellcheck="false"><button type="button" class="cp-btn" id="cpDetect">检测协议</button></div><span class="cp-status" id="cpDetectStatus" role="status"></span></label>' +
      '<div class="cp-detect-list" id="cpDetectList"></div>' +
      '<div class="cp-grid">' +
      '<label class="cp-field"><span>试用模型</span><input id="cpTrial" placeholder="用于检测协议的模型 ID"></label>' +
      '<label class="cp-field"><span>密钥名称（可选）</span><input id="cpKeyName" maxlength="80" placeholder="例如：主账号密钥"></label>' +
      '</div>' +
      '<label class="cp-field"><span>API 密钥</span><div class="cp-inline"><input id="cpKey" type="password" autocomplete="off" placeholder="sk-…（保存后只存本机凭据库）"><button type="button" class="cp-eye" id="cpKeyEye" aria-label="显示密钥">显示</button></div></label>' +
      '<div class="cp-field"><span>图标</span><div class="cp-icon-row"><span class="cp-icon-preview" id="cpIconPreview"></span><select id="cpIconBuiltin" aria-label="内置图标">' + BUILTIN_ICONS.map((key) => '<option value="' + key + '">' + key + '</option>').join('') + '</select><button type="button" class="cp-btn" id="cpIconFile">选择图片</button><button type="button" class="cp-btn" id="cpIconFetch">获取图标</button><input id="cpIconFileInput" type="file" accept="image/*" hidden></div></div>' +
      '<label class="cp-field"><span>模型 ID（逗号或换行分隔）</span><textarea id="cpModels" rows="3" spellcheck="false" placeholder="model-a, model-b"></textarea><div class="cp-inline cp-model-actions"><button type="button" class="cp-btn" id="cpFetchModels">获取模型</button><button type="button" class="cp-btn" id="cpTestModels">逐个检测已选模型</button><span class="cp-status" id="cpModelStatus" role="status"></span></div></label>' +
      '<div class="cp-model-results" id="cpModelResults"></div>' +
      '<details class="cp-advanced" id="cpAdvanced"><summary>高级配置（路由错误、流式、上下文窗口、最大输出、价格倍率、计费方式、时段倍率、余额查询、更多端点）</summary>' +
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
      '<label class="cp-field"><span>余额查询地址</span><div class="cp-inline"><input id="cpBalanceUrl" placeholder="https://api.example.com/user/balance" spellcheck="false"><select id="cpBalanceMethod" aria-label="余额查询方法"><option value="GET">GET</option><option value="POST">POST</option></select><button type="button" class="cp-btn" id="cpBalanceTest">查询余额</button></div><span class="cp-status" id="cpBalanceStatus" role="status"></span></label>' +
      '<label class="cp-field"><span>更多端点（每行 name=path）</span><textarea id="cpExtraEndpoints" rows="2" spellcheck="false" placeholder="models=/models\nchat=/chat/completions"></textarea></label>' +
      '</details>' +
      '</div>' +
      '<footer class="cp-foot"><span class="cp-status" id="cpSaveStatus" role="status"></span><span class="cp-spacer"></span><button type="button" class="cp-btn" id="cpCancel">取消</button><button type="button" class="cp-btn primary" id="cpSave">保存自定义供应商</button></footer>' +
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
        const report = await invoke('custom_provider_detect', { baseUrl: base, apiKey: key || null, trialModel: $('#cpTrial').value.trim() || null });
        $('#cpDetectList').innerHTML = report.attempts.map((attempt) => '<div class="cp-detect-row ' + (attempt.ok ? 'ok' : 'bad') + '"><span class="cp-dot"></span><strong>' + esc(attempt.label) + '</strong><span>' + esc(attempt.message) + '</span><em>' + attempt.latency_ms + ' ms</em></div>').join('');
        if (report.detected) {
          setProtocol(report.detected);
          setStatus('cpDetectStatus', '检测成功：' + (report.detected_label || report.detected), true);
          if (report.models && report.models.length && !$('#cpModels').value.trim()) {
            $('#cpModels').value = report.models.map((model) => model.id).join(', ');
            setStatus('cpModelStatus', '已带入 ' + report.models.length + ' 个真实模型', true);
          }
        } else {
          setStatus('cpDetectStatus', '未检测到可用协议：请核对 Base URL / 密钥 / 试用模型', false);
        }
      } catch (error) { setStatus('cpDetectStatus', String(error), false); }
    };
    $('#cpFetchModels').onclick = async () => {
      const base = $('#cpBase').value.trim();
      if (!base) { setStatus('cpModelStatus', '请先填写 Base URL', false); return; }
      setStatus('cpModelStatus', '正在拉取真实模型列表…');
      try {
        const result = await invoke('custom_provider_fetch_models', { baseUrl: base, protocol: state.protocol, apiKey: $('#cpKey').value.trim() || null });
        $('#cpModels').value = result.models.map((model) => model.id).join(', ');
        setStatus('cpModelStatus', result.message, true);
      } catch (error) { setStatus('cpModelStatus', String(error), false); }
    };
    $('#cpTestModels').onclick = async () => {
      const base = $('#cpBase').value.trim();
      const models = $('#cpModels').value.split(/[,\n，\r]/).map((item) => item.trim()).filter(Boolean);
      if (!base || !models.length) { setStatus('cpModelStatus', '请先填写 Base URL 与模型 ID', false); return; }
      setStatus('cpModelStatus', '正在逐个真实检测 ' + models.length + ' 个模型…');
      $('#cpModelResults').innerHTML = '';
      try {
        const results = await invoke('custom_provider_test_models', { baseUrl: base, protocol: state.protocol, apiKey: $('#cpKey').value.trim() || null, models });
        $('#cpModelResults').innerHTML = results.map((result) => '<div class="cp-detect-row ' + (result.ok ? 'ok' : 'bad') + '"><span class="cp-dot"></span><strong>' + esc(result.model) + '</strong><span>' + esc(result.message) + '</span><em>' + result.latency_ms + ' ms</em></div>').join('');
        const passed = results.filter((result) => result.ok).length;
        setStatus('cpModelStatus', passed + '/' + results.length + ' 个模型真实检测成功', passed === results.length);
      } catch (error) { setStatus('cpModelStatus', String(error), false); }
    };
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
      if (!base) { setStatus('cpSaveStatus', '请先填写 Base URL', false); return; }
      try {
        setIcon(await invoke('custom_provider_fetch_icon', { baseUrl: base }));
        setStatus('cpSaveStatus', '已获取站点图标', true);
      } catch (error) { setStatus('cpSaveStatus', String(error), false); }
    };
    $('#cpBalanceTest').onclick = async () => {
      const url = $('#cpBalanceUrl').value.trim();
      if (!url) { setStatus('cpBalanceStatus', '请先填写余额查询地址', false); return; }
      setStatus('cpBalanceStatus', '正在查询…');
      try {
        const result = await invoke('custom_provider_balance_preview', { url, method: $('#cpBalanceMethod').value, apiKey: $('#cpKey').value.trim() || null });
        setStatus('cpBalanceStatus', result.message, true);
      } catch (error) { setStatus('cpBalanceStatus', String(error), false); }
    };
    overlay.querySelectorAll('[data-cp-context]').forEach((button) => { button.onclick = () => { $('#cpContextWindow').value = button.dataset.cpContext; }; });
    overlay.querySelectorAll('[data-cp-max]').forEach((button) => { button.onclick = () => { $('#cpMaxOutput').value = button.dataset.cpMax; }; });
    $('#cpPreset').onchange = () => {
      const preset = (state.presets || []).find((item) => item.id === $('#cpPreset').value);
      if (!preset) return;
      $('#cpName').value = preset.name;
      $('#cpBase').value = preset.endpoint;
      setProtocol('openai_chat');
      $('#cpPresetNote').textContent = preset.note + ' · ' + preset.docs;
    };
    $('#cpSave').onclick = async () => {
      if (!state) return;
      const name = $('#cpName').value.trim();
      const base = $('#cpBase').value.trim();
      if (!name || !base) { setStatus('cpSaveStatus', '名称与 Base URL 必填', false); return; }
      const modelsText = $('#cpModels').value;
      const input = {
        id: state.provider ? state.provider.id : $('#cpId').value.trim(),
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
        setStatus('cpSaveStatus', '已保存：' + view.name, true);
        if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
        if (typeof window.refreshCustomProviderSection === 'function') window.refreshCustomProviderSection();
        const saved = view;
        const callback = state && state.onSaved;
        close();
        toast('已添加自定义供应商「' + saved.name + '」');
        if (callback) callback(saved);
        if (window.__customProviderOnSaved) window.__customProviderOnSaved(saved);
      } catch (error) { setStatus('cpSaveStatus', String(error), false); }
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
    $('#cpModels').value = (view.models || []).join(', ');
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
    $('#cpKey').value = '';
    $('#cpKey').placeholder = view.has_key ? '已保存密钥 ' + (view.key_masked || '') + '（留空保持不变）' : 'sk-…（保存后只存本机凭据库）';
    setProtocol(view.protocol || 'openai_chat');
    setBilling(view.billing_mode || 'auto');
    setIcon(view.icon || 'cloud');
    $('#cpAdvanced').open = true;
  }
  async function loadPresets() {
    if (!presetsLoaded) presetsLoaded = invoke('provider_presets').catch(() => []);
    state.presets = await presetsLoaded;
    const select = $('#cpPreset');
    while (select.options.length > 1) select.remove(1);
    (state.presets || []).forEach((preset) => {
      const option = document.createElement('option');
      option.value = preset.id;
      option.textContent = preset.name + ' · ' + preset.endpoint;
      select.appendChild(option);
    });
  }
  async function open(options = {}) {
    ensureDom();
    state = { mode: options.mode || 'custom', providerId: options.providerId || '', provider: null, protocol: 'openai_chat', billingMode: 'auto', icon: 'cloud', presets: [], onSaved: options.onSaved || null };
    $('#cpTitle').textContent = options.mode === 'select' ? '自选提供方' : '自定义供应商';
    $('#cpPresetRow').hidden = options.mode !== 'select';
    $('#cpPreset').value = '';
    $('#cpPresetNote').textContent = '选择后自动填入官方 Base URL，仍走同一全字段表单。';
    $('#cpDetectList').innerHTML = '';
    $('#cpModelResults').innerHTML = '';
    setStatus('cpDetectStatus', '');
    setStatus('cpModelStatus', '');
    setStatus('cpBalanceStatus', '');
    setStatus('cpSaveStatus', '');
    $('#cpId').disabled = false;
    $('#cpId').value = '';
    ['cpName', 'cpBase', 'cpTrial', 'cpKeyName', 'cpKey', 'cpModels', 'cpContextWindows', 'cpTimeMultiplier', 'cpBalanceUrl', 'cpExtraEndpoints'].forEach((id) => { $('#' + id).value = ''; });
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
    overlay.classList.add('show');
    if (options.mode === 'select') await loadPresets();
    if (options.providerId) {
      try {
        state.provider = await invoke('custom_provider_get', { id: options.providerId });
        fill(state.provider);
      } catch (error) { setStatus('cpSaveStatus', String(error), false); }
    }
    setTimeout(() => $('#cpName').focus(), 30);
  }
  function close() {
    if (overlay) overlay.classList.remove('show');
    state = null;
  }
  window.openCustomProviderForm = open;
  window.closeCustomProviderForm = close;

  async function refreshCustomProviderSection() {
    const list = document.querySelector('[data-custom-provider-list]');
    if (!list) return;
    try {
      const items = await invoke('custom_provider_list');
      if (!items.length) {
        list.innerHTML = '<div class="prov-models-note">尚未添加自定义供应商</div>';
        return;
      }
      list.innerHTML = items.map((item) => '<div class="prov-row" data-custom-provider="' + esc(item.id) + '" tabindex="0" role="button">' +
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
          if (!window.confirm('删除此自定义供应商？其地址与配置将被移除。')) return;
          try {
            await invoke('custom_provider_remove', { id });
            if (typeof window.__refreshModelCatalog === 'function') await window.__refreshModelCatalog().catch(() => {});
            await refreshCustomProviderSection();
            toast('自定义供应商已删除');
          } catch (error) { toast(error); }
        };
      });
    } catch (error) {
      list.innerHTML = '<div class="prov-models-note">' + esc(String(error)) + '</div>';
    }
  }
  window.refreshCustomProviderSection = refreshCustomProviderSection;
  document.addEventListener('click', (event) => {
    const custom = event.target.closest('[data-prov-custom]');
    if (custom) { event.preventDefault(); open({ mode: 'custom' }); return; }
    const select = event.target.closest('[data-prov-select]');
    if (select) { event.preventDefault(); open({ mode: 'select' }); return; }
  });
  document.addEventListener('DOMContentLoaded', () => setTimeout(refreshCustomProviderSection, 500));
})();
