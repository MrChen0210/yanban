// Wails 桌面核心桥：旧 Tauri invoke 命令映射到 Go /migration 真后端。
// 模型页/厂商预设/自定义连接在 Go 版靠它接通，不再报「桌面核心未连接」。
(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const PRESETS = [
    { id: 'openai', name: 'OpenAI', icon: 'openai', endpoint: 'https://api.openai.com/v1', note: '官方 OpenAI 兼容端点', docs: 'https://platform.openai.com/api-keys' },
    { id: 'anthropic', name: 'Anthropic', icon: 'claude', endpoint: 'https://api.anthropic.com/v1', note: '官方端点', docs: 'https://console.anthropic.com' },
    { id: 'gemini', name: 'Gemini', icon: 'gemini', endpoint: 'https://generativelanguage.googleapis.com/v1beta/openai', note: 'Google OpenAI 兼容端点', docs: 'https://aistudio.google.com/apikey' },
    { id: 'deepseek', name: 'DeepSeek', icon: 'deepseek', endpoint: 'https://api.deepseek.com', note: '深度求索官方端点', docs: 'https://platform.deepseek.com' },
    { id: 'kimi', name: 'Kimi', icon: 'kimi', endpoint: 'https://api.moonshot.cn/v1', note: '月之暗面官方端点', docs: 'https://platform.moonshot.cn' },
    { id: 'qwen', name: '通义千问', icon: 'qwen', endpoint: 'https://dashscope.aliyuncs.com/compatible-mode/v1', note: '阿里云百炼兼容端点', docs: 'https://bailian.console.aliyun.com' },
    { id: 'zhipu', name: '智谱 GLM', icon: 'zhipu', endpoint: 'https://open.bigmodel.cn/api/paas/v4', note: '智谱官方端点', docs: 'https://open.bigmodel.cn' },
    { id: 'doubao', name: '豆包', icon: 'doubao', endpoint: 'https://ark.cn-beijing.volces.com/api/v3', note: '火山方舟端点', docs: 'https://console.volcengine.com/ark' },
    { id: 'openrouter', name: 'OpenRouter', icon: 'openrouter', endpoint: 'https://openrouter.ai/api/v1', note: '聚合网关', docs: 'https://openrouter.ai' },
  ];
  const DEFS = [
    { kind: 'codex', name: 'Codex CLI', label: 'Codex CLI', icon: 'codex', accent_color: '#171717' },
    { kind: 'claude', name: 'Claude Code', label: 'Claude Code', icon: 'claude', accent_color: '#D97757' },
    { kind: 'antigravity', name: 'Antigravity CLI', label: 'Antigravity CLI', icon: 'antigravity', accent_color: '#4285F4' },
    { kind: 'magpie', name: 'Magpie', label: 'Magpie', icon: 'magpie', accent_color: '#16283F' },
  ];
  const store = {
    get(k, d) { try { const v = localStorage.getItem('yanban-' + k); return v ? JSON.parse(v) : d; } catch { return d; } },
    set(k, v) { try { localStorage.setItem('yanban-' + k, JSON.stringify(v)); } catch {} },
  };
  async function req(path, body) {
    const r = await fetch(path, body === undefined ? { cache: 'no-store' } : {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), cache: 'no-store',
    });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(data.message || data.error || ('请求失败 HTTP ' + r.status));
    return data;
  }
  const chatEndpoint = (base) => {
    let b = String(base || '').trim().replace(/\/+$/, '');
    if (/\/chat\/completions$/i.test(b)) return b;
    return b + '/chat/completions';
  };
  // Magpie 照 Alma 接法：OpenAI 兼容网关，默认本机 127.0.0.1:3425、
  // 密钥 magpie；真读 /v1/models（Go 核心 /migration/magpie-models）。
  // endpoint 可配并记住；key 只留本页内存，不落 localStorage 明文，
  // 没配过就走后端默认/环境变量。通则 available+真实模型，不通
  // unavailable+人话原因，不写假预览。
  let magpieSessionKey = '';
  const magpieConfig = () => store.get('magpie-config', {});
  async function magpieFetch(endpoint, key) {
    const cfg = magpieConfig();
    try {
      return await req('/migration/magpie-models', {
        endpoint: endpoint || cfg.endpoint || '',
        key: key || magpieSessionKey || '',
      });
    } catch (e) {
      return { found: false, available: false, status: 'unavailable', base_url: endpoint || cfg.endpoint || 'http://127.0.0.1:3425', models: [], imported_count: 0, accounts: [], message: '连不上研伴桌面核心，暂时检测不了 Magpie', detail: '连不上研伴桌面核心，暂时检测不了 Magpie' };
    }
  }
  async function providerSnapshot() {
    const [rows, magpie] = await Promise.all([
      req('/migration/cli').catch(() => []),
      magpieFetch(),
    ]);
    const byId = Object.fromEntries((rows || []).map((r) => [r.id, r]));
    const enabled = store.get('provider-enabled', {});
    return {
      providers: DEFS.map((d) => {
        if (d.kind === 'magpie') {
          const ok = !!(magpie && magpie.available);
          return {
            instance_id: d.kind, kind: d.kind, label: d.label, name: d.name, icon: d.icon,
            accent_color: d.accent_color, version: '', env: [],
            models: ok ? (magpie.models || []) : [],
            enabled: enabled[d.kind] !== false,
            status: ok ? 'available' : 'unavailable',
            detail: (magpie && (magpie.detail || magpie.message)) || '连不上 Magpie：请确认 Magpie 已启动后重新检测',
            executable: (magpie && magpie.base_url) || 'http://127.0.0.1:3425',
            path_source: 'Magpie 网关地址（默认本机 127.0.0.1:3425，可在添加 Magpie 时改远程地址）',
            models_source: ok ? 'Magpie 网关 /v1/models 真实读取' : 'Magpie 未连通，暂无模型',
            failure: null,
          };
        }
        const detected = !!(byId[d.kind] && byId[d.kind].detected);
        return {
          instance_id: d.kind, kind: d.kind, label: d.label, name: d.name, icon: d.icon,
          accent_color: d.accent_color, version: '', env: [], models: [],
          enabled: enabled[d.kind] !== false,
          status: detected ? 'installed_unchecked' : 'not_found',
          failure: null,
        };
      }),
    };
  }
  const customList = () => store.get('custom-providers', []);
  const customView = (item) => ({
    id: item.id, name: item.name, endpoint: item.endpoint, protocol: item.protocol || 'openai_chat',
    protocol_label: 'OpenAI 兼容', icon: item.icon || 'cloud', models: item.models || [],
    usable: !!item.usable, has_key: !!item.has_key, key_masked: item.has_key ? '••••' : '',
    key_name: item.keyName || '', trial_model: item.trialModel || '',
    route_errors: item.routeErrors || 'retry', streaming: item.streaming !== false,
    context_window: item.contextWindow || '128K', context_windows: item.contextWindows || '',
    max_output: item.maxOutput || '8K', price_multiplier: item.priceMultiplier ?? 1,
    recharge_discount: item.rechargeDiscount ?? 10, free_for_me: !!item.freeForMe,
    billing_mode: item.billingMode || 'auto', time_multiplier: item.timeMultiplier || '',
    balance_url: item.balanceUrl || '', balance_method: item.balanceMethod || 'GET',
    extra_endpoints: item.extraEndpoints || '',
  });

  async function invoke(cmd, args = {}) {
    switch (cmd) {
      case 'provider_definitions': return DEFS;
      case 'provider_presets': return PRESETS;
      case 'provider_list':
      case 'provider_probe': return providerSnapshot();
      case 'provider_toggle': {
        const enabled = store.get('provider-enabled', {});
        enabled[args.instanceId] = !!args.enabled;
        store.set('provider-enabled', enabled);
        return providerSnapshot();
      }
      case 'provider_update': return providerSnapshot();
      case 'provider_delete': return providerSnapshot();
      case 'preferences': return store.get('preferences', { favorite_models: [], default_channel: '', default_model: '' });
      case 'save_preferences': store.set('preferences', args.value || {}); return args.value || {};
      case 'cli_probe_all': {
        const rows = await req('/migration/cli');
        return (rows || []).map((r) => ({
          kind: r.id, installed: !!r.detected, login: 'unknown', version: '',
          detail: r.detected ? '已检测到（研伴独立授权）' : '未检测到',
        }));
      }
      case 'cli_install': return req('/migration/cli/install', { id: args.kind || '' });
      case 'cli_login': return req('/migration/cli/login', { id: args.kind || '' });
      case 'cli_login_status': return req('/migration/cli/login/status?id=' + encodeURIComponent(args.id || ''));
      case 'cli_login_input': return req('/migration/cli/login/input', { id: args.id || '', text: args.text || '' });
      case 'cli_login_cancel': return req('/migration/cli/login/cancel', { id: args.id || '' });
      case 'model_catalog':
      case 'model_catalog_refresh': {
        const channels = await modelCatalog();
        return { channels: channels.map((c) => ({ id: c.key, name: c.name, icon: c.icon, enabled: true, status: 'available', models: c.models.map((m) => ({ model_id: m.id, display_name: m.name, thinking_levels: m.efforts })) })) };
      }
      case 'model_select': {
        const prefs = store.get('preferences', {});
        prefs.default_channel = args.provider || ''; prefs.default_model = args.modelId || '';
        store.set('preferences', prefs);
        return true;
      }
      case 'magpie_detect': {
        // 本机检测：没给地址就查本机网关（已配的远程地址不冒充本机）。
        const cfgEndpoint = magpieConfig().endpoint || '';
        const localEndpoint = /127\.0\.0\.1|localhost|\[::1\]/.test(cfgEndpoint) ? cfgEndpoint : 'http://127.0.0.1:3425';
        const r = await magpieFetch(args.endpoint || args.addr || localEndpoint, args.key || '');
        return { found: !!r.available, base_url: r.base_url || 'http://127.0.0.1:3425', models: r.models || [], accounts: r.accounts || [], message: r.message || '' };
      }
      case 'magpie_connect': {
        const r = await magpieFetch(args.addr || args.endpoint || '', args.key || '');
        if (!r.available) throw new Error(r.message || '连不上 Magpie：请确认 Magpie 已启动，或改对地址与密钥后重试');
        if (args.key) magpieSessionKey = args.key;
        store.set('magpie-config', { endpoint: r.base_url || args.addr || '' });
        return { models: r.models || [], imported_count: r.imported_count ?? (r.models || []).length, accounts: r.accounts || [], base_url: r.base_url || '', message: r.message || '' };
      }
      case 'provider_add': {
        if (args.kind !== 'magpie') throw new Error('「provider_add」尚未迁移到 Go 版');
        const cfg = magpieConfig();
        if (!cfg.endpoint) store.set('magpie-config', { endpoint: 'http://127.0.0.1:3425' });
        return providerSnapshot();
      }
      case 'custom_provider_list': return customList().map(customView);
      case 'custom_provider_get': {
        const item = customList().find((x) => x.id === args.id);
        if (!item) throw new Error('自定义供应商不存在');
        return customView(item);
      }
      case 'custom_provider_save': {
        const input = args.provider || {};
        const models = String(input.models || '').split(',').map((s) => s.trim()).filter(Boolean);
        const id = input.id || ('cp-' + Date.now().toString(36));
        const item = { ...input, id, models, has_key: !!(args.apiKey || (customList().find((x) => x.id === id) || {}).has_key), usable: models.length > 0 };
        // 真接通对话：保存到 Go 核心加密配置（首个勾选模型为当前模型）。
        if (models.length) {
          await req('/migration/provider', {
            action: 'save', endpoint: chatEndpoint(input.endpoint), model: models[0], key: args.apiKey || '',
          });
        }
        const list = customList().filter((x) => x.id !== id);
        list.push(item);
        store.set('custom-providers', list);
        return customView(item);
      }
      case 'custom_provider_remove': {
        store.set('custom-providers', customList().filter((x) => x.id !== args.id));
        return true;
      }
      case 'custom_provider_fetch_models': {
        const ids = await req('/migration/provider', {
          action: 'models', endpoint: chatEndpoint(args.baseUrl), model: 'list-only', key: args.apiKey || '',
        });
        return (ids || []).map((id) => ({ id, name: id }));
      }
      case 'custom_provider_detect': {
        try {
          const ids = await req('/migration/provider', {
            action: 'models', endpoint: chatEndpoint(args.baseUrl), model: 'list-only', key: args.apiKey || '',
          });
          return { protocol: 'openai_chat', ok: true, message: 'OpenAI 兼容协议可用，模型 ' + (ids || []).length + ' 个', candidates: [{ protocol: 'openai_chat', ok: true, message: '模型目录可达' }] };
        } catch (e) {
          return { protocol: 'openai_chat', ok: false, message: String(e.message || e), candidates: [{ protocol: 'openai_chat', ok: false, message: String(e.message || e) }] };
        }
      }
      case 'custom_provider_test_models': {
        const results = [];
        for (const model of args.models || []) {
          const t0 = Date.now();
          try {
            await req('/migration/provider', { action: 'test', endpoint: chatEndpoint(args.baseUrl), model, key: args.apiKey || '' });
            results.push({ id: model, ok: true, latency_ms: Date.now() - t0, message: '可用' });
          } catch (e) {
            results.push({ id: model, ok: false, latency_ms: Date.now() - t0, message: String(e.message || e) });
          }
        }
        return results;
      }
      case 'custom_provider_fetch_icon': return { icon: '', source: 'tile', message: '未获取到图标，已用首字母字砖' };
      case 'custom_provider_balance_preview': throw new Error('余额查询尚未接通');
      default:
        throw new Error('「' + cmd + '」尚未迁移到 Go 版');
    }
  }
  window.__yanbanInvoke = invoke;
  window.__yanbanProviderBridge = true;

  // 模型选择器真目录：自定义连接 + Magpie 网关真读；没接通不显示假模型。
  async function modelCatalog() {
    const channels = [];
    for (const item of customList()) {
      if (item.models && item.models.length) {
        channels.push({ key: item.id, name: item.name, icon: item.icon || 'cloud', glyph: '', color: '#1F1F1F', enabled: true, status: 'Available',
          models: item.models.map((id) => ({ name: id, id, efforts: [] })) });
      }
    }
    try {
      const r = await magpieFetch();
      const ids = r && r.available ? (r.models || []) : [];
      const list = ids.map((m) => ({ name: m.name || m.id, id: m.id || m.name, efforts: m.efforts || m.thinking_levels || [] }));
      if (list.length) channels.push({ key: 'magpie', name: 'Magpie', icon: 'magpie', glyph: 'M', color: '#16283F', enabled: true, status: 'Available', models: list });
    } catch {}
    return channels;
  }
  window.__refreshModelCatalog = async function () {
    const channels = await modelCatalog();
    window.T3_PROVIDERS = channels;
    if (channels.length && window.state) {
      const cur = channels.find((c) => c.key === window.state.provider && c.models.some((m) => m.name === window.state.model));
      if (!cur) { window.state.provider = channels[0].key; window.state.model = channels[0].models[0].name; window.state.effort = ''; }
    } else if (window.state) {
      window.state.provider = ''; window.state.model = '未接通模型 · 去设置添加'; window.state.effort = '';
    }
    window.controlRows = [];
    for (const id of ['homeControls', 'dockControls']) {
      const el = document.getElementById(id);
      if (el && typeof window.buildControls === 'function') { el.innerHTML = ''; window.buildControls(el); }
    }
    if (typeof window.syncControls === 'function') window.syncControls();
    return channels;
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => window.__refreshModelCatalog().catch(() => {}));
  else window.__refreshModelCatalog().catch(() => {});
})();
