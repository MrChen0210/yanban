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
  // 豆包后端模型 ID 约定：compatible / preset:<厂商id>:<模型> /
  // magpie:<模型> / cli:<codex|claude|antigravity>:<模型>。
  // /migration/models 返回形状容错解析：字符串数组、对象数组
  // （id/model_id/model/name + available/enabled/status）、包裹对象
  // （models/items/data/channels）。未安装/未登录/停用的条目不进目录，
  // 不显示假模型；chatId 原样保留，发送时原样带回后端。
  const CLI_NAMES = { codex: 'Codex', claude: 'Claude', antigravity: 'Antigravity' };
  function modelEntries(raw) {
    let list = Array.isArray(raw) ? raw : (raw && (raw.models || raw.items || raw.data || raw.channels)) || [];
    if (list && !Array.isArray(list)) list = Object.keys(list).map((k) => ({ id: k }));
    const out = [];
    for (const item of list || []) {
      if (item && Array.isArray(item.models) && (item.id || item.channel_id || item.key)) {
        // 通道包裹形：{id:'magpie', models:[...]} 展开成逐模型条目
        for (const m of item.models) {
          const mid = typeof m === 'string' ? m : (m && (m.id || m.model_id || m.model || m.name));
          if (mid) out.push({ ...(typeof m === 'object' ? m : {}), id: mid, channel: item.id || item.channel_id || item.key });
        }
        continue;
      }
      const id = typeof item === 'string' ? item : (item && (item.id || item.model_id || item.model || item.name));
      if (id) out.push(typeof item === 'object' ? { ...item, id } : { id });
    }
    return out.filter((e) => {
      if (e.available === false || e.enabled === false || e.installed === false || e.logged_in === false) return false;
      const st = String(e.status || '').toLowerCase();
      return !['not_installed', 'not_logged_in', 'unavailable', 'disabled', 'not_found', 'unconfigured'].includes(st);
    });
  }
  function canonEffortId(raw) {
    const s = String(raw == null ? '' : raw).trim().toLowerCase().replace(/\s+/g, '_');
    const alias = { extra_high: 'xhigh', 'extra-high': 'xhigh', x_high: 'xhigh', 'x-high': 'xhigh', ultra: 'max' };
    return alias[s] || s;
  }
  function normEffortItem(item) {
    if (item == null) return null;
    if (typeof item === 'string') return { id: canonEffortId(item), value: canonEffortId(item), zh: item, label: item };
    if (typeof item !== 'object') return null;
    const id = canonEffortId(item.id || item.value || '');
    const value = canonEffortId(item.value || item.id || '');
    if (!id && !value) return null;
    const finalId = id || value;
    return {
      id: finalId, value: value || finalId,
      zh: String(item.zh || item.label || item.name || '').trim(),
      label: String(item.label || item.zh || item.name || '').trim(),
      description: item.description ? String(item.description) : '',
      default: Boolean(item.default),
    };
  }
  function channelForEntry(entry, presetNames) {
    const rawId = String(entry.id);
    const label = entry.display_name || entry.label || (entry.name && entry.name !== rawId ? entry.name : '');
    const rawEfforts = Array.isArray(entry.efforts) && entry.efforts.length ? entry.efforts : (entry.thinking_levels || []);
    const efforts = (rawEfforts || []).map(normEffortItem).filter(Boolean);
    const supported = entry.effort_supported !== false && entry.effortSupported !== false && efforts.length > 0;
    const defaultEffort = canonEffortId(entry.default_effort || entry.defaultEffort || '') ||
      (efforts.find((e) => e.default) || efforts[0] || {}).id || '';
    const mk = (key, name, icon, modelId, chatId) => ({
      key, name, icon, glyph: '', color: '#1F1F1F', enabled: true, status: 'Available',
      models: [{
        name: label || modelId, id: modelId, chatId, efforts: supported ? efforts : [],
        effortSupported: supported, effort_supported: supported,
        effortsSource: entry.efforts_source || '', defaultEffort: supported ? defaultEffort : '',
        default_effort: supported ? defaultEffort : '',
      }],
    });
    if (rawId === 'compatible') return mk('compatible', entry.provider_name || '已配置模型', 'cloud', label || 'compatible', 'compatible');
    let m = rawId.match(/^magpie:(.+)$/);
    if (m) return mk('magpie', 'Magpie', 'magpie', m[1], rawId);
    m = rawId.match(/^preset:([^:]+):(.+)$/);
    if (m) return mk('preset:' + m[1], (presetNames && presetNames[m[1]]) || entry.provider_name || m[1], m[1], m[2], rawId);
    m = rawId.match(/^cli:(codex|claude|antigravity):(.+)$/);
    if (m) return mk(m[1], CLI_NAMES[m[1]], m[1], m[2], rawId);
    // 无前缀的裸模型名：通道字段能认就按通道拼 chatId，否则原样带回。
    const ch = String(entry.channel || entry.channel_id || entry.provider || '');
    if (ch === 'magpie') return mk('magpie', 'Magpie', 'magpie', rawId, 'magpie:' + rawId);
    if (CLI_NAMES[ch]) return mk(ch, CLI_NAMES[ch], ch, rawId, 'cli:' + ch + ':' + rawId);
    if (ch.startsWith('preset:')) return mk(ch, (presetNames && presetNames[ch.slice(7)]) || ch.slice(7), ch.slice(7), rawId, ch + ':' + rawId);
    if (ch && ch !== 'compatible') return mk(ch, entry.provider_name || ch, ch, rawId, rawId);
    return mk('compatible', entry.provider_name || '已配置模型', 'cloud', rawId, 'compatible');
  }
  async function backendModelChannels() {
    let raw;
    try { raw = await req('/migration/models'); } catch { return null; }
    const entries = modelEntries(raw);
    if (!entries.length) return null;
    let presetNames = {};
    try {
      const presets = await req('/migration/provider-presets');
      const list = Array.isArray(presets) ? presets : (presets && (presets.presets || presets.items || presets.data)) || [];
      for (const pr of list) if (pr && pr.id) presetNames[pr.id] = pr.name || pr.id;
    } catch {}
    const byKey = new Map();
    for (const entry of entries) {
      const ch = channelForEntry(entry, presetNames);
      if (!byKey.has(ch.key)) byKey.set(ch.key, ch);
      else {
        const cur = byKey.get(ch.key);
        for (const model of ch.models) {
          if (!cur.models.some((x) => x.chatId === model.chatId)) cur.models.push(model);
        }
      }
    }
    return [...byKey.values()].filter((c) => c.models.length);
  }
  // Magpie 照 Alma 接法：OpenAI 兼容网关，默认本机 127.0.0.1:3425、
  // 密钥 magpie；真读 /v1/models（Go 核心 /migration/magpie-models）。
  // endpoint 可配并记住；key 只留本页内存，不落 localStorage 明文，
  // 没配过就走后端默认/环境变量。通则 available+真实模型，不通
  // unavailable+人话原因，不写假预览。
  let magpieSessionKey = '';
  const magpieConfig = () => store.get('magpie-config', {});
  async function magpieFetch(endpoint, key) {
    const cfg = magpieConfig();
    // 新契约 GET/POST /migration/magpie 优先；形状认不出或没给模型时
    // 回退旧 /migration/magpie-models 真读网关，不凭配置猜可用。
    try {
      const fresh = (endpoint || key)
        ? await req('/migration/magpie', { action: 'models', endpoint: endpoint || cfg.endpoint || '', key: key || magpieSessionKey || '' })
        : await req('/migration/magpie');
      const models = modelEntries(fresh).map((e) => {
        const id = String(e.id).replace(/^magpie:/, '');
        return { id, name: e.display_name || e.name || id, efforts: e.efforts || e.thinking_levels || [] };
      });
      if (models.length && fresh && fresh.available !== false) {
        return { found: true, available: true, status: 'available', base_url: fresh.base_url || fresh.endpoint || cfg.endpoint || 'http://127.0.0.1:3425', models, imported_count: models.length, accounts: fresh.accounts || [], message: fresh.message || '' };
      }
    } catch {}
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
    const [rows, magpie, backendChannels] = await Promise.all([
      req('/migration/cli').catch(() => []),
      magpieFetch(),
      backendModelChannels().catch(() => null),
    ]);
    const backendByKey = Object.fromEntries((backendChannels || []).map((c) => [c.key, c]));
    const byId = Object.fromEntries((rows || []).map((r) => [r.id, r]));
    const enabled = store.get('provider-enabled', {});
    return {
      providers: DEFS.map((d) => {
        if (d.kind === 'magpie') {
          const ok = !!(magpie && magpie.available) || !!((backendByKey.magpie || {}).models || []).length;
          return {
            instance_id: d.kind, kind: d.kind, label: d.label, name: d.name, icon: d.icon,
            accent_color: d.accent_color, version: '', env: [],
            models: ok ? (magpie.models || []).map((m) => ({ ...m, channel_id: 'magpie:' + (m.id || m.name), provider: 'magpie' })) : ((backendByKey.magpie || {}).models || []).map((m) => ({ name: m.name, id: m.id, channel_id: m.chatId, provider: 'magpie' })),
            enabled: enabled[d.kind] !== false,
            status: ok ? 'available' : 'unavailable',
            detail: ok
              ? '已连接本机 Magpie 网关 · ' + ((magpie.models || []).length || ((backendByKey.magpie || {}).models || []).length) + ' 个模型可用'
              : ((magpie && (magpie.detail || magpie.message)) || '连不上 Magpie：请确认 Magpie 已启动后重新检测'),
            executable: (magpie && magpie.base_url) || 'http://127.0.0.1:3425',
            path_source: 'Magpie 网关地址（默认本机 127.0.0.1:3425，可在添加 Magpie 时改远程地址）',
            models_source: ok ? 'Magpie 网关 /v1/models 真实读取' : 'Magpie 未连通，暂无模型',
            failure: null,
          };
        }
        const detected = !!(byId[d.kind] && byId[d.kind].detected);
        // 后端 /migration/models 报告了该 CLI 的模型 = 已安装且已登录，
        // 模型真列出来；没报告就不编模型，状态按检测结果如实显示。
        const cliModels = ((backendByKey[d.kind] || {}).models || []).map((m) => ({
          name: m.name, id: m.id, channel_id: m.chatId, provider: d.kind,
        }));
        return {
          instance_id: d.kind, kind: d.kind, label: d.label, name: d.name, icon: d.icon,
          accent_color: d.accent_color, version: '', env: [], models: cliModels,
          enabled: enabled[d.kind] !== false,
          status: cliModels.length ? 'available' : detected ? 'installed_unchecked' : 'not_found',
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
    extra_endpoints: item.extraEndpoints || '', preset_id: item.preset_id || '',
  });

  async function invoke(cmd, args = {}) {
    switch (cmd) {
      case 'provider_definitions': return DEFS;
      case 'provider_presets': {
        try {
          const raw = await req('/migration/provider-presets');
          const list = Array.isArray(raw) ? raw : (raw && (raw.presets || raw.items || raw.data)) || [];
          const catalog = (list || []).filter((x) => x && x.id && x.endpoint);
          if (catalog.length) return catalog.map((x) => ({ ...x, name: x.name || x.id }));
        } catch {}
        return PRESETS;
      }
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
        return { channels: channels.map((c) => ({ id: c.key, name: c.name, icon: c.icon, enabled: true, status: 'available', models: c.models.map((m) => ({ model_id: m.id, display_name: m.name, chat_id: m.chatId || '', thinking_levels: m.efforts })) })) };
      }
      case 'model_registry': {
        const channels = await modelCatalog();
        return {
          checked_at_ms: Date.now(),
          channels: channels.map((c) => ({
            id: c.key, name: c.name, icon: c.icon, enabled: c.enabled !== false,
            status: c.status || 'Available',
            models: c.models.map((m) => ({ id: m.chatId || m.id, model_id: m.id, chat_id: m.chatId || m.id, name: m.name })),
          })),
        };
      }
      case 'model_select': {
        const prefs = store.get('preferences', {});
        prefs.default_channel = args.provider || ''; prefs.default_model = args.modelId || '';
        if (args.thinkingLevel !== undefined) {
          prefs.default_effort = canonEffortId(args.thinkingLevel) || '';
          if (prefs.default_effort) localStorage.setItem('yb-effort', prefs.default_effort);
        }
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
        // 真接通对话：选了厂商预设先走新契约 provider-presets save
        // （发送时 preset:<id>:<模型>）；后端不认或没选预设时回退旧
        // compatible 保存（首个勾选模型为当前模型）。
        if (models.length) {
          let saved = false;
          if (input.preset_id) {
            try {
              await req('/migration/provider-presets', {
                action: 'save', id: input.preset_id, preset_id: input.preset_id,
                name: input.name, endpoint: input.endpoint, model: models[0], models,
                key: args.apiKey || '', api_key: args.apiKey || '',
              });
              saved = true;
            } catch {}
          }
          if (!saved) {
            await req('/migration/provider', {
              action: 'save', endpoint: chatEndpoint(input.endpoint), model: models[0], key: args.apiKey || '',
            });
            if (input.preset_id) item.preset_id = ''; // 没存进预设通道就不冒充 preset 身份
          }
        }
        const list = customList().filter((x) => x.id !== id);
        list.push(item);
        store.set('custom-providers', list);
        return customView(item);
      }
      case 'custom_provider_remove': {
        const gone = customList().find((x) => x.id === args.id);
        if (gone && gone.preset_id) {
          try { await req('/migration/provider-presets', { action: 'delete', id: gone.preset_id, preset_id: gone.preset_id }); } catch {}
        }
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
      case 'project_role_list':
        return req('/migration/project-roles', { command: 'project_role_list', project_id: args.projectId || '' });
      case 'project_role_set':
        return req('/migration/project-roles', {
          command: 'project_role_set', project_id: args.projectId || '', role: args.role || '',
          provider: args.provider || '', model_id: args.modelId || '', expert_id: args.expertId || '',
        });
      case 'project_role_delete':
        return req('/migration/project-roles', { command: 'project_role_delete', project_id: args.projectId || '', role: args.role || '' });
      case 'project_role_dispatch':
        return req('/migration/project-roles', { command: 'project_role_dispatch', project_id: args.projectId || '', role: args.role || '', task: args.task || '' });
      default:
        throw new Error('「' + cmd + '」尚未迁移到 Go 版');
    }
  }
  window.__yanbanInvoke = invoke;
  window.__yanbanProviderBridge = true;

  // 模型选择器真目录：优先 /migration/models 真数据（后端报告什么显示
  // 什么，未安装/未登录的 CLI 不会出现）；该接口没数据时回退自定义连接
  // + Magpie 网关真读。回退时自定义连接只在后端 chat models 报告
  // compatible（或 preset 通道）时才显示，本地记录不冒充已接通。
  async function modelCatalog() {
    const backend = await backendModelChannels().catch(() => null);
    if (backend && backend.length) return backend;
    const channels = [];
    let chatIds = null;
    try {
      const raw = await req('/migration/chat', { action: 'models' });
      chatIds = modelEntries(raw).map((e) => String(e.id));
    } catch {}
    for (const item of customList()) {
      if (!item.models || !item.models.length) continue;
      const presetKey = item.preset_id ? 'preset:' + item.preset_id : '';
      const reported = !chatIds || chatIds.includes('compatible') ||
        (presetKey && chatIds.some((id) => id.startsWith(presetKey + ':')));
      if (!reported) continue;
      channels.push({ key: presetKey || item.id, name: item.name, icon: item.icon || 'cloud', glyph: '', color: '#1F1F1F', enabled: true, status: 'Available',
        models: item.models.map((id) => ({ name: id, id, chatId: presetKey ? presetKey + ':' + id : 'compatible', efforts: [] })) });
    }
    try {
      const r = await magpieFetch();
      const ids = r && r.available ? (r.models || []) : [];
      const list = ids.map((m) => ({ name: m.name || m.id, id: m.id || m.name, chatId: 'magpie:' + (m.id || m.name), efforts: m.efforts || m.thinking_levels || [] }));
      if (list.length) channels.push({ key: 'magpie', name: 'Magpie', icon: 'magpie', glyph: 'M', color: '#16283F', enabled: true, status: 'Available', models: list });
    } catch {}
    return channels;
  }
  window.__refreshModelCatalog = async function () {
    const channels = await modelCatalog();
    window.T3_PROVIDERS = channels;
    if (channels.length && window.state) {
      const curKey = window.state.provider;
      const matchIn = (c) => c && c.models.find((m) =>
        m.id === window.state.modelId || m.name === window.state.model || m.chatId === window.state.modelId);
      let cur = channels.find((c) => c.key === window.state.provider);
      let model = matchIn(cur);
      if (cur && !model && cur.models.length) { model = cur.models[0]; }
      if (!model) {
        const prefs = store.get('preferences', {});
        cur = channels.find((c) => c.key === prefs.default_channel);
        if (cur) model = cur.models.find((m) => m.id === prefs.default_model || m.chatId === prefs.default_model || m.name === prefs.default_model);
      }
      if (!model) { cur = channels[0]; model = cur.models[0]; }
      if (cur.key !== curKey || model.name !== window.state.model || model.id !== window.state.modelId) {
        window.state.effort = '';
      }
      if (!window.state.effort) {
        const prefs = store.get('preferences', {});
        window.state.effort = prefs.default_effort || model.defaultEffort || '';
      }
      window.state.provider = cur.key; window.state.model = model.name; window.state.modelId = model.id;
    } else if (window.state) {
      window.state.provider = ''; window.state.model = '未接通模型 · 去设置添加'; window.state.modelId = ''; window.state.effort = '';
    }
    window.controlRows = [];
    for (const id of ['homeComposerWrap', 'dockComposerWrap']) {
      const wrap = document.getElementById(id);
      const bar = wrap && wrap.querySelector('.model-wrap');
      const el = bar || document.getElementById(id === 'homeComposerWrap' ? 'homeControls' : 'dockControls');
      if (el && typeof window.buildControls === 'function') {
        el.innerHTML = '';
        if (el === bar) { const holder = document.createElement('div'); el.appendChild(holder); window.buildControls(holder); }
        else window.buildControls(el);
      }
    }
    if (typeof window.syncControls === 'function') window.syncControls();
    return channels;
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => window.__refreshModelCatalog().catch(() => {}));
  else window.__refreshModelCatalog().catch(() => {});
})();
