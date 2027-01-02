// Wails 桌面核心桥：invoke 命令映射到 Go /migration 真后端。
// 模型页/厂商预设/自定义连接在 Go 版靠它接通，不再报「桌面核心未连接」。
(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const PRESETS = [
    { id: 'openai', name: 'OpenAI', icon: 'openai', endpoint: 'https://api.openai.com/v1', note: '官方 OpenAI 兼容端点', docs: 'https://platform.openai.com/api-keys' },
    { id: 'anthropic', name: 'Anthropic', icon: 'claude', endpoint: 'https://api.anthropic.com/v1', note: '官方端点', docs: 'https://console.anthropic.com' },
    { id: 'gemini', name: 'Gemini', icon: 'gemini', endpoint: 'https://generativelanguage.googleapis.com/v1beta/openai', note: 'Google OpenAI 兼容端点', docs: 'https://aistudio.google.com/apikey' },
    { id: 'deepseek', name: 'DeepSeek', icon: 'deepseek', endpoint: 'https://api.deepseek.com/v1', note: '深度求索官方端点', docs: 'https://platform.deepseek.com' },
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
  // 后端结构化错误（error/error_code/upstream_message/next_action）与旧纯文本
  // 错误都要原样带到界面：以前纯文本被 r.json() 吞掉，只剩「请求失败 HTTP 400」，
  // 用户根本不知道是 Key、地址还是权限的问题。
  function backendError(data, status, text) {
    const d = data && typeof data === 'object' ? data : {};
    const parts = [];
    const main = [d.error, d.message, d.detail].find((x) => typeof x === 'string' && x.trim() && x.trim() !== 'undefined' && x.trim() !== '[object Object]');
    if (main) parts.push(main.trim());
    else if (text && text.trim() && !text.trim().startsWith('<')) parts.push(text.trim().slice(0, 300));
    if (typeof d.upstream_message === 'string' && d.upstream_message.trim() && !parts.join(' ').includes(d.upstream_message.trim())) {
      parts.push('厂商返回：' + d.upstream_message.trim());
    }
    if (typeof d.next_action === 'string' && d.next_action.trim()) parts.push(d.next_action.trim());
    if (!parts.length) parts.push('请求失败（HTTP ' + status + '），请检查 Base URL 与 API Key 后重试');
    const err = new Error(parts.join('。'));
    err.code = d.error_code || '';
    err.status = status;
    err.nextAction = d.next_action || '';
    err.upstreamMessage = d.upstream_message || '';
    return err;
  }
  async function req(path, body) {
    let r;
    try {
      r = await fetch(path, body === undefined ? { cache: 'no-store' } : {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), cache: 'no-store',
      });
    } catch (e) {
      throw new Error('连不上研伴桌面核心，请确认应用正在运行后重试');
    }
    const text = await r.text().catch(() => '');
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = {}; }
    if (!r.ok) throw backendError(data, r.status, text);
    return data;
  }
  const chatEndpoint = (base) => {
    let b = String(base || '').trim().replace(/\/+$/, '');
    if (/\/chat\/completions$/i.test(b)) return b;
    b = b.replace(/\/models$/i, '');
    return b + '/chat/completions';
  };
  // 厂商预设/自定义统一走后端结构化拉取接口：预设可复用已保存 Key，
  // 成功返回 {models:[{id,name}], message}（表单期望的形状），
  // 失败抛带 next_action 的人话错误。以前桥返回裸数组，表单读
  // result.models 得到 undefined，模型永远拉不出来。
  const BACKEND_PRESET_IDS = ['deepseek', 'kimi', 'zhipu', 'dashscope', 'volcengine', 'minimax', 'qwen', 'doubao'];
  async function fetchModelsViaBackend(args) {
    const presetId = String(args.presetId || args.preset_id || '').trim().toLowerCase();
    const providerId = String(args.providerId || '').trim().toLowerCase();
    const provider = presetId || (BACKEND_PRESET_IDS.includes(providerId) ? providerId : 'custom');
    const protocol = String(args.protocol || 'openai_chat').trim().toLowerCase();
    // OpenAI 兼容走厂商预设结构化拉取（复用已保存 Key）；其余四协议走
    // 五协议后端真拉目录（Anthropic/Gemini 目录形状不同，含思考等级）。
    const data = protocol === 'openai_chat'
      ? await req('/migration/custom_provider_fetch_models', {
        provider, base_url: String(args.baseUrl || '').trim(), api_key: args.apiKey || '',
      })
      : await req('/migration/custom-provider-protocol', {
        action: 'custom_provider_fetch_models', protocol,
        base_url: String(args.baseUrl || '').trim(), api_key: args.apiKey || '',
        preset_id: presetId, provider_id: providerId,
      });
    // 后端 models 为模型 ID 列表（兼容旧形状），model_metas 附带厂商返回的展示全称
    // （如 deepseek-flash → DeepSeek V4.1 Flash）；界面用全称展示，保存/调用仍用真实 ID。
    const raw = Array.isArray(data) ? data : (data && (data.models || data.data || data.items)) || [];
    const metas = data && Array.isArray(data.model_metas) ? data.model_metas : [];
    const metaById = {};
    metas.forEach((m) => { if (m && m.id) metaById[String(m.id)] = m; });
    const models = [];
    for (const item of raw) {
      const id = String(typeof item === 'string' ? item : (item && (item.id || item.model_id || item.model || item.name)) || '').trim();
      if (id && !models.some((m) => m.id === id)) {
        const meta = metaById[id] || (item && typeof item === 'object' ? item : null);
        const shown = (meta && (meta.name || meta.display_name)) || (item && typeof item === 'object' && item.name) || id;
        const model = { id, name: String(shown).trim() || id };
        if (meta && typeof meta === 'object') {
          for (const k of ['brand_icon', 'context_window', 'max_output', 'thinking_levels', 'default_thinking_level']) {
            if (meta[k] !== undefined) model[k] = meta[k];
          }
        }
        models.push(model);
      }
    }
    if (!models.length) {
      throw new Error('厂商返回了空模型列表（没有可用模型）。确认该 API Key 已开通模型权限，或手动填写官方模型 ID');
    }
    return {
      models, count: models.length, provider: (data && data.provider) || provider,
      message: '已拉取 ' + models.length + ' 个真实模型',
    };
  }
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
    const ctxWindow = Number(entry.context_window != null ? entry.context_window : (entry.contextWindow || 0)) || 0;
    const maxInput = Number(entry.max_input_tokens != null ? entry.max_input_tokens : (entry.maxInputTokens || 0)) || 0;
    const rawTiers = Array.isArray(entry.supported_context_windows) ? entry.supported_context_windows
      : (Array.isArray(entry.supportedContextWindows) ? entry.supportedContextWindows : []);
    const tiers = rawTiers.map((n) => Number(n)).filter((n) => isFinite(n) && n >= 4096)
      .filter((n, i, arr) => arr.indexOf(n) === i).sort((a, b) => a - b);
    const supportedWindows = (tiers.length === 2 || tiers.length === 3) ? tiers : [];
    // Codex Fast 加速：service_tiers / additional_speed_tiers / 原始归属 owned_by 原样带给模型选择器。
    const serviceTiers = Array.isArray(entry.service_tiers) ? entry.service_tiers : [];
    const additionalSpeedTiers = Array.isArray(entry.additional_speed_tiers) ? entry.additional_speed_tiers : [];
    const ownedBy = String(entry.owned_by || entry.ownedBy || '');
    const mk = (key, name, icon, modelId, chatId) => ({
      key, name, icon, glyph: '', color: '#1F1F1F', enabled: true, status: 'Available',
      models: [{
        name: label || modelId, id: modelId, chatId, efforts: supported ? efforts : [],
        effortSupported: supported, effort_supported: supported,
        effortsSource: entry.efforts_source || '', defaultEffort: supported ? defaultEffort : '',
        default_effort: supported ? defaultEffort : '',
        service_tiers: serviceTiers.slice(), additional_speed_tiers: additionalSpeedTiers.slice(), owned_by: ownedBy,
        contextWindow: ctxWindow, maxInputTokens: maxInput,
        supportedContextWindows: supportedWindows.slice(),
        supported_context_windows: supportedWindows.slice(),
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
  // CLI 模型目录后台刷新提示：/migration/models 带 pending_cli 时，说明仍有慢 CLI
  //（如 Antigravity 联网取目录）在后台探测；先渲染已就绪的模型（Codex 等），随后自动重取。
  let catalogPendingCli = [];
  let catalogPendingTimer = 0;
  let catalogPendingAttempts = 0;
  function noteCatalogPending(cliIds) {
    catalogPendingCli = Array.isArray(cliIds) ? cliIds.map(String) : [];
    if (!catalogPendingCli.length) { catalogPendingAttempts = 0; return; }
    if (catalogPendingTimer || catalogPendingAttempts >= 12) return;
    catalogPendingTimer = setTimeout(function () {
      catalogPendingTimer = 0;
      catalogPendingAttempts++;
      if (!catalogPendingCli.length || typeof window.__refreshModelCatalog !== 'function') return;
      Promise.resolve().then(function () { return window.__refreshModelCatalog(); }).catch(function () {});
    }, 900);
  }
  async function backendModelChannels() {
    let raw;
    try { raw = await req('/migration/models'); } catch { noteCatalogPending([]); return null; }
    noteCatalogPending(raw && raw.pending_cli);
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
        const item = { id, name: e.display_name || e.name || id, efforts: e.efforts || e.thinking_levels || [] };
        if (e.context_window != null) item.context_window = e.context_window;
        if (e.max_input_tokens != null) item.max_input_tokens = e.max_input_tokens;
        if (Array.isArray(e.supported_context_windows)) item.supported_context_windows = e.supported_context_windows;
        if (e.owned_by != null) item.owned_by = e.owned_by;
        if (Array.isArray(e.service_tiers)) item.service_tiers = e.service_tiers;
        if (Array.isArray(e.additional_speed_tiers)) item.additional_speed_tiers = e.additional_speed_tiers;
        return item;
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
    const [rows, magpie, backendChannels, cliConfigs] = await Promise.all([
      req('/migration/cli').catch(() => []),
      magpieFetch(),
      backendModelChannels().catch(() => null),
      req('/migration/cli/config').then((r) => (r && r.providers) || {}).catch(() => ({})),
    ]);
    const labelOverrides = store.get('provider-labels', {});
    const backendByKey = Object.fromEntries((backendChannels || []).map((c) => [c.key, c]));
    const byId = Object.fromEntries((rows || []).map((r) => [r.id, r]));
    const enabled = store.get('provider-enabled', {});
    return {
      pending_cli: catalogPendingCli.slice(),
      providers: DEFS.map((d) => {
        if (d.kind === 'magpie') {
          const ok = !!(magpie && magpie.available) || !!((backendByKey.magpie || {}).models || []).length;
          return {
            instance_id: d.kind, kind: d.kind, label: labelOverrides.magpie || d.label, name: d.name, icon: d.icon,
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
        const cfg = cliConfigs[d.kind] || {};
        return {
          instance_id: d.kind, kind: d.kind, label: cfg.label || d.label, name: d.name, icon: d.icon,
          accent_color: d.accent_color, version: (byId[d.kind] && byId[d.kind].version) || '',
          env: cfg.env || [], executable: cfg.executable || '',
          path_source: cfg.executable ? '已指定可执行文件路径（探测/登录/对话都用它）' : '留空则从 PATH 与已知安装目录查找',
          models: cliModels,
          enabled: enabled[d.kind] !== false,
          status: cliModels.length ? 'available' : detected ? 'installed_unchecked' : 'not_found',
          failure: null,
        };
      }),
    };
  }
  const customList = () => store.get('custom-providers', []);
  const PROTOCOL_LABELS = {
    openai_chat: 'OpenAI 兼容', openai_responses: 'OpenAI Responses',
    anthropic: 'Anthropic 兼容', gemini: 'Gemini 兼容', system_one: 'System One',
  };
  const customView = (item) => ({
    id: item.id, name: item.name, endpoint: item.endpoint, protocol: item.protocol || 'openai_chat',
    protocol_label: PROTOCOL_LABELS[item.protocol] || 'OpenAI 兼容', icon: item.icon || 'cloud', models: item.models || [],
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

  // 后端 scheduledTask -> task23 定时页期望形状（字段逐个真映射）。
  const scheduleView = (t) => ({
    schedule_id: t.id, name: t.name || '', prompt: t.prompt || '',
    cron: t.kind === 'cron' ? (t.cron_expr || '') : '',
    interval_ms: t.kind === 'interval' ? (t.every_minutes || 0) * 60000 : 0,
    timezone: t.timezone || '', next_run_ms: t.next_run_at_ms || 0,
    last_status: t.last_run_status || '', enabled: !!t.enabled,
  });


  // ---- 产物主页面（artifacts.js）命令映射 ----
  // Go /migration/artifacts 形状与主页面期望形状在此互转：
  // kind markdown/html/csv/json/text -> doc/web/sheet/chart/doc，
  // favorite->star，deleted_at_ms->trashed，版本补 at/note/size_bytes。
  const ART_KIND_TO_UI = { markdown:'doc', text:'doc', html:'web', csv:'sheet', json:'chart', doc:'doc', sheet:'sheet', chart:'chart', web:'web', code:'code', slides:'slides' };
  const artView = (a) => {
    if (!a || typeof a !== 'object') return a;
    return {
      id: a.id, title: a.title, type: ART_KIND_TO_UI[a.kind] || 'doc', kind: a.kind,
      project_id: a.project_id || a.projectId, project_name: a.project_name || a.project,
      window_id: a.window_id || a.windowId, window_name: a.window_name, task_title: a.task_title || a.source_task,
      path: a.path || a.meta?.path, deleted: a.deleted,
      lang: a.lang || '', star: !!a.favorite, trashed: !!(a.deleted_at_ms > 0),
      inKb: !!a.in_kb, source: a.source || (a.conversation_id ? '对话生成' : '手动新建'),
      source_conversation_id: a.conversation_id || '',
      createdAt: a.created_at_ms || 0, updatedAt: a.updated_at_ms || 0,
      shared: !!a.shared, shareUrl: a.share_url || '', shareCode: a.share_code || '',
      shareCodeOn: !!a.share_code_on, shareDays: a.share_days ?? null,
      shareExpiresAt: a.share_expires_at_ms || 0,
      versions: (a.versions || []).map((v, i) => ({
        content: v.content || '', version: v.version || (i + 1),
        at: v.created_at_ms || 0, note: v.note || '',
        size_bytes: new TextEncoder().encode(v.content || '').length,
        source_message_seq: v.source_message_seq ?? null,
      })),
    };
  };
  const artApi = (body) => req('/migration/artifacts', body);
  const artOne = async (body) => {
    const r = await artApi(body);
    return artView((r && r.artifact) || r);
  };

  // 模型选择器星标（state.favs，键 通道key|模型名）与设置页收藏
  // （preferences.favorite_models，channel_id=chatId）双向同步落盘，
  // 重启后都在。
  function selectorKeyFor(channel, model) {
    let m = String(channel).match(/^magpie:(.+)$/);
    if (m) return 'magpie|' + model;
    m = String(channel).match(/^cli:(codex|claude|antigravity):/);
    if (m) return m[1] + '|' + model;
    m = String(channel).match(/^(preset:[^:]+):/);
    if (m) return m[1] + '|' + model;
    return channel + '|' + model;
  }
  function syncSelectorFavs(prefs) {
    if (!window.state) return;
    if (!window.state.favs) window.state.favs = {};
    const wanted = new Set(((prefs && prefs.favorite_models) || [])
      .map((f) => selectorKeyFor(f.channel_id, f.model)));
    for (const key of Object.keys(window.state.favs)) {
      if (!wanted.has(key)) delete window.state.favs[key];
    }
    wanted.forEach((key) => { window.state.favs[key] = true; });
  }
  window.favoriteChanged = function (channelKey, modelName) {
    // index 已先切换 state.favs，这里把结果落盘到同一份收藏表。
    const on = !!(window.state && window.state.favs && window.state.favs[channelKey + '|' + modelName]);
    const prefs = store.get('preferences', { favorite_models: [], default_channel: '', default_model: '' });
    const favs = Array.isArray(prefs.favorite_models) ? prefs.favorite_models : [];
    const at = favs.findIndex((f) => selectorKeyFor(f.channel_id, f.model) === channelKey + '|' + modelName);
    if (on && at < 0) favs.push({ channel_id: channelKey, model: modelName });
    if (!on && at >= 0) favs.splice(at, 1);
    prefs.favorite_models = favs;
    store.set('preferences', prefs);
  };
  syncSelectorFavs(store.get('preferences', { favorite_models: [] }));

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
      // 名称/路径/环境变量真接 Go /migration/cli/config：路径参与
      // 探测/登录/对话命令查找，环境变量注入子进程，密钥加密落盘
      // 且不回显。Magpie 无子进程：名称存本机、路径即网关地址，
      // 环境变量如实拒绝并给下一步。
      case 'provider_update': {
        const id = String(args.instanceId || '');
        if (id === 'magpie') {
          if (args.env && args.env.length) {
            throw new Error('Magpie 是网关连接、没有子进程，环境变量无处注入，未保存；网关密钥请在添加 Magpie 时填写');
          }
          if (args.label !== undefined) {
            const labels = store.get('provider-labels', {});
            const label = String(args.label || '').trim();
            if (!label) throw new Error('显示名称不能为空');
            labels.magpie = label;
            store.set('provider-labels', labels);
          }
          if (args.executable !== undefined) {
            const endpoint = String(args.executable || '').trim();
            if (endpoint && !/^https?:\/\//i.test(endpoint)) {
              throw new Error('Magpie 网关地址须以 http:// 或 https:// 开头');
            }
            store.set('magpie-config', { endpoint: endpoint || 'http://127.0.0.1:3425' });
          }
          return providerSnapshot();
        }
        const patch = { id };
        if (args.label !== undefined) patch.label = args.label;
        if (args.executable !== undefined) patch.executable = args.executable;
        if (args.env !== undefined) patch.env = args.env;
        await req('/migration/cli/config', patch);
        return providerSnapshot();
      }
      case 'provider_delete': {
        // 内置提供方（CLI/Magpie）是单例通道，没有可删的实例；
        // 真动作是停用，界面据此不会再在模型选择里出现。
        const id = String(args.instanceId || '');
        if (!DEFS.some((d) => d.kind === id)) throw new Error('提供方不存在：' + id);
        const enabled = store.get('provider-enabled', {});
        enabled[id] = false;
        store.set('provider-enabled', enabled);
        return providerSnapshot();
      }
      case 'model_favorite_toggle': {
        const prefs = store.get('preferences', { favorite_models: [], default_channel: '', default_model: '' });
        const channel = String(args.provider || '');
        const model = String(args.modelId || '');
        if (!channel || !model) throw new Error('收藏缺少模型标识，未保存');
        const favs = Array.isArray(prefs.favorite_models) ? prefs.favorite_models : [];
        const at = favs.findIndex((f) => f.channel_id === channel && f.model === model);
        if (at >= 0) favs.splice(at, 1);
        else favs.push({ channel_id: channel, model });
        prefs.favorite_models = favs;
        store.set('preferences', prefs);
        syncSelectorFavs(prefs);
        return prefs;
      }
      case 'preferences': return store.get('preferences', { favorite_models: [], default_channel: '', default_model: '' });
      case 'save_preferences': store.set('preferences', args.value || {}); return args.value || {};
      case 'cli_probe_all': {
        const rows = await req('/migration/cli');
        return (rows || []).map((r) => ({
          kind: r.id, installed: !!(r.detected || r.installed),
          login: r.login || (r.logged_in ? 'logged_in' : 'unknown'),
          version: r.version || '',
          detail: r.detail || (r.detected ? '已检测到（研伴独立授权）' : '未检测到'),
        }));
      }
      case 'cli_install': return req('/migration/cli/install', { id: args.kind || '' });
      case 'cli_login': return req('/migration/cli/login', { id: args.kind || '' });
      case 'cli_login_status': return req('/migration/cli/login/status?id=' + encodeURIComponent(args.id || ''));
      case 'cli_login_input': return req('/migration/cli/login/input', { id: args.id || '', text: args.text || '' });
      case 'cli_login_cancel': return req('/migration/cli/login/cancel', { id: args.id || '' });
      case 'cli_login_open': return req('/migration/cli/login/open', { id: args.id || '', session_id: args.session_id || args.id || '', url: args.url || '' });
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
        if (args.kind === 'magpie') {
          const cfg = magpieConfig();
          if (!cfg.endpoint) store.set('magpie-config', { endpoint: 'http://127.0.0.1:3425' });
          if (args.label) {
            const labels = store.get('provider-labels', {});
            labels.magpie = String(args.label).trim();
            store.set('provider-labels', labels);
          }
          const enabled = store.get('provider-enabled', {});
          enabled.magpie = true;
          store.set('provider-enabled', enabled);
          return providerSnapshot();
        }
        // CLI 每种只有一个实例（独立授权目录按 kind 隔离）：添加 =
        // 启用该实例并应用名称/路径；填了别的实例标识如实说明，
        // 不造第二个假实例。
        const kind = String(args.kind || '');
        if (!DEFS.some((d) => d.kind === kind)) throw new Error('不支持的提供方类型：' + kind);
        if (args.instanceId && String(args.instanceId) !== kind) {
          throw new Error('每种 CLI 只支持一个实例（标识固定为 ' + kind + '），不能再建「' + args.instanceId + '」；请把实例标识改回 ' + kind + '，或在现有实例的高级设置里改名称与路径');
        }
        const patch = { id: kind };
        if (args.label) patch.label = args.label;
        if (args.executable) patch.executable = args.executable;
        if (patch.label || patch.executable) await req('/migration/cli/config', patch);
        const enabled = store.get('provider-enabled', {});
        enabled[kind] = true;
        store.set('provider-enabled', enabled);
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
          // 所选协议随保存落盘进后端 provider 配置，聊天按协议分发；
          // 非 OpenAI 协议传 Base URL 原样，不补 /chat/completions。
          const protocol = String(input.protocol || 'openai_chat').trim().toLowerCase();
          item.protocol = protocol;
          let saved = false;
          if (input.preset_id) {
            try {
              await req('/migration/provider-presets', {
                action: 'save', id: input.preset_id, preset_id: input.preset_id,
                name: input.name, endpoint: input.endpoint, model: models[0], models,
                protocol, key: args.apiKey || '', api_key: args.apiKey || '',
              });
              saved = true;
            } catch (e) {
              // 后端认识的厂商预设保存失败要把原因告诉用户，不能悄悄
              // 降级成自定义连接掩盖问题；后端不认识的预设（OpenAI 等）
              // 才回退 compatible 保存。
              if (BACKEND_PRESET_IDS.includes(String(input.preset_id).toLowerCase())) throw e;
            }
          }
          if (!saved) {
            await req('/migration/provider', {
              action: 'save', protocol,
              endpoint: protocol === 'openai_chat' ? chatEndpoint(input.endpoint) : String(input.endpoint || '').trim().replace(/\/+$/, ''),
              model: models[0], key: args.apiKey || '',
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
          // 后端删除失败时不删本地记录，避免模型还在后端却报已删除。
          await req('/migration/provider-presets', { action: 'delete', id: gone.preset_id, preset_id: gone.preset_id });
        }
        store.set('custom-providers', customList().filter((x) => x.id !== args.id));
        return true;
      }
      case 'custom_provider_fetch_models': return fetchModelsViaBackend(args);
      case 'custom_provider_detect': {
        // 五协议逐个真实请求探测（目录 + 试用模型），后端回
        // {attempts:[{protocol,label,ok,message,latency_ms}], detected,
        // detected_label, models}，不再只假装检测 OpenAI 兼容。
        // 归一化兜底：旧形状 {ok,models:[id]} 也补齐 detected/attempts，
        // 请求失败回报告形状而不是抛 undefined，表单总能渲染结果行。
        const normModels = (raw) => (Array.isArray(raw) ? raw : []).map((item) => (
          typeof item === 'string' ? { id: item, name: item } : { ...item, id: item.id || item.model || item.name, name: item.name || item.id || item.model }
        )).filter((item) => item.id);
        try {
          const report = await req('/migration/custom-provider-protocol', {
            action: 'custom_provider_detect',
            base_url: String(args.baseUrl || '').trim(), api_key: args.apiKey || '',
            preset_id: String(args.presetId || ''), provider_id: String(args.providerId || ''),
            trial_model: String(args.trialModel || ''),
          });
          const models = normModels(report && report.models);
          if (report && Array.isArray(report.attempts)) {
            return { ...report, detected: report.detected || null, models };
          }
          const ok = !!(report && (report.ok || models.length));
          return {
            detected: ok ? 'openai_chat' : null,
            detected_label: ok ? 'OpenAI 兼容' : '',
            attempts: [{ protocol: 'openai_chat', label: 'OpenAI 兼容', ok, message: ok ? '目录接口返回 ' + models.length + ' 个模型' : '未检测到可用协议', latency_ms: 0 }],
            models,
          };
        } catch (e) {
          return {
            detected: null, detected_label: '',
            attempts: [{ protocol: 'openai_chat', label: 'OpenAI 兼容', ok: false, message: (e && e.message) || '检测失败', latency_ms: 0 }],
            models: [],
          };
        }
      }
      case 'custom_provider_test_models': {
        // 按所选协议逐模型真实探测；已保存 Key 的厂商预设由后端复用本机
        // Key，不要求重填。结果按 result.model 对号。
        const results = await req('/migration/custom-provider-protocol', {
          action: 'custom_provider_test_models',
          protocol: String(args.protocol || 'openai_chat'),
          base_url: String(args.baseUrl || '').trim(), api_key: args.apiKey || '',
          preset_id: String(args.presetId || ''), provider_id: String(args.providerId || ''),
          models: args.models || [],
        });
        if (!Array.isArray(results)) {
          // 后端旧形状 {ok} 兜底：按请求模型逐个对号，不抛 .map undefined。
          return (args.models || []).map((model) => ({
            model, id: model, ok: !!(results && results.ok),
            message: (results && results.message) || (results && results.ok ? '可用' : '检测失败'),
          }));
        }
        return results.map((r) => ({ ...r, id: r.model }));
      }
      case 'custom_provider_fetch_icon': {
        // 真接 Go /migration/provider-icon：按站点 origin 拉
        // /favicon.ico|png 并校验图片；拿不到回空，界面用首字母字砖兜底。
        const target = String(args.iconUrl || args.website || args.baseUrl || '').trim();
        if (!target) return { icon: '', data_url: '', source: 'tile', is_tile: true, message: '未填写地址，已用首字母字砖' };
        const endpoint = /^https?:\/\//i.test(target) ? target : 'https://' + target;
        try {
          const r = await req('/migration/provider-icon', { endpoint });
          if (r && r.icon) return { icon: r.icon, data_url: r.icon, source: 'favicon', is_tile: false, message: '已获取站点图标' };
        } catch {}
        return { icon: '', data_url: '', source: 'tile', is_tile: true, message: '未获取到图标，已用首字母字砖；可手动填写图标 URL 或官网地址重试' };
      }
      case 'custom_provider_balance_preview':
        return req('/migration/custom-provider-protocol', {
          action: 'custom_provider_balance_preview',
          url: String(args.url || '').trim(), method: String(args.method || 'GET'),
          api_key: args.apiKey || '',
        });
      // 云端目录：目录获取/按需下载/移除/注入走 Go 目录层。
      case 'catalog_settings':
      case 'catalog_view':
        return req('/migration/catalog', { action: cmd });
      case 'catalog_fetch':
        return req('/migration/catalog', { action: cmd, url: String(args.url || '') });
      case 'catalog_download':
      case 'catalog_remove':
      case 'catalog_use':
        return req('/migration/catalog', { action: cmd, entry_id: String(args.entryId || args.entry_id || '') });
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
      // 定时任务设置页（task23）命令映射到 Go /migration/scheduled-tasks
      // 真后端；此前未注册，整页只能报「尚未迁移」。后端只支持
      // daily/weekly/interval/cron，单次如实拒绝不假装已创建。
      case 'list_scheduled_tasks': {
        const rows = await req('/migration/scheduled-tasks', { action: 'list' });
        return (rows || []).map(scheduleView);
      }
      case 'schedule_create_v2': {
        if (args.runAtMs) throw new Error('单次定时尚未接通后端，请改用 cron 或间隔');
        const body = { action: 'create', name: args.name || '', prompt: args.prompt || '', enabled: true };
        if (args.cron) { body.kind = 'cron'; body.cron_expr = args.cron; }
        else if (args.intervalMs) { body.kind = 'interval'; body.every_minutes = Math.max(1, Math.round(args.intervalMs / 60000)); }
        else throw new Error('请选择 cron 或间隔计划');
        const r = await req('/migration/scheduled-tasks', body);
        return scheduleView(r.task || r);
      }
      case 'set_scheduled_task_enabled': {
        const rows = await req('/migration/scheduled-tasks', { action: 'list' });
        const cur = (rows || []).find((t) => t.id === args.scheduleId);
        if (!cur) throw new Error('定时任务不存在');
        const r = await req('/migration/scheduled-tasks', {
          action: 'update', id: cur.id, name: cur.name, prompt: cur.prompt, kind: cur.kind,
          time_of_day: cur.time_of_day || '', weekday: cur.weekday || 0,
          every_minutes: cur.every_minutes || 0, cron_expr: cur.cron_expr || '',
          enabled: !!args.enabled,
        });
        return scheduleView(r.task || r);
      }
      case 'delete_scheduled_task':
        return req('/migration/scheduled-tasks', { action: 'delete', id: args.scheduleId || '' });
      case 'schedule_runs_list': {
        // 后端只持久化最近一次运行状态，如实回这一条，不编造历史。
        const rows = await req('/migration/scheduled-tasks', { action: 'list' });
        const cur = (rows || []).find((t) => t.id === args.scheduleId);
        if (!cur || !cur.last_run_at_ms) return [];
        return [{
          started_at_ms: cur.last_run_at_ms,
          finished_at_ms: cur.last_finished_at_ms || 0,
          status: cur.last_run_status || 'unknown',
          note: cur.last_error || '',
        }];
      }
      // 记忆维护：后端无每日自动维护与 last-run 落盘；手动运行接
      // 知识库真整理（记忆精确去重），状态如实报尚未运行。
      case 'memory_maintenance_status':
        return { last_run_ms: 0, last_result: {} };
      case 'memory_maintenance_run': {
        const r = await req('/migration/knowledge', { action: 'organize' });
        const report = (r && r.report) || {};
        return {
          last_run_ms: Date.now(),
          removed: report.duplicate_memories_removed || 0,
          expired_purged: 0,
        };
      }

      // 产物主页面命令
      case 'artifact_list': {
        const [items, root] = await Promise.all([
          artApi({ action: 'list', all: true }),
          artApi({ action: 'root' }).catch(() => ({ base: '', artifacts_dir: '', configurable: true })),
        ]);
        const rows = Array.isArray(items) ? items : items?.items || items?.list;
        if (!Array.isArray(rows)) throw new Error('无法读取成果列表');
        return { items: rows.filter(Boolean).map(artView), root };
      }
      case 'artifact_create':
        return artOne({ action: 'create', kind: args.kind || 'doc', title: args.title || '未命名产物', content: args.content || '' });
      case 'artifact_save_version':
        return artOne({ action: 'add-version', id: args.artifactId, content: args.content || '', note: args.note || '' });
      case 'artifact_restore_version':
        return artOne({ action: 'restore-version', id: args.artifactId, version: args.version });
      case 'artifact_favorite':
        return artOne({ action: 'favorite', id: args.artifactId, favorite: !!args.favorite });
      case 'artifact_delete':
        return artApi({ action: 'delete', id: args.artifactId });
      case 'artifact_restore':
        return artOne({ action: 'restore', id: args.artifactId });
      case 'artifact_purge':
        return artApi({ action: 'purge', id: args.artifactId });
      case 'artifact_empty_trash':
        return artApi({ action: 'empty-trash' });
      case 'artifact_rename':
        return artOne({ action: 'rename', id: args.artifactId, title: args.title || '' });
      case 'artifact_duplicate':
        return artOne({ action: 'duplicate', id: args.artifactId });
      case 'artifact_reveal':
        return artApi({ action: 'reveal', id: args.artifactId });
      case 'artifact_export_dialog':
        return artApi({ action: 'export-format', id: args.artifactId, format: args.format || '', version: args.version || 0 });
      case 'artifact_root_set':
        return artApi({ action: 'root-set', path: args.path || '' });
      case 'artifact_share_get':
        return artApi({ action: 'share-get', id: args.artifactId });
      case 'artifact_share_enable':
        return artApi({ action: 'share-enable', id: args.artifactId, days: args.days || 0, code_on: !!args.codeOn });
      case 'artifact_share_disable':
        return artApi({ action: 'share-disable', id: args.artifactId });
      case 'artifact_add_to_kb': {
        // 真存入知识库：读产物最新版 -> knowledge import -> 标记 in_kb。
        const items = await artApi({ action: 'list', all: true });
        const a = (Array.isArray(items) ? items : []).find((x) => x.id === args.artifactId);
        if (!a) throw new Error('产物不存在');
        const latest = (a.versions || [])[a.versions.length - 1] || {};
        const ext = { doc:'md', markdown:'md', text:'txt', sheet:'csv', csv:'csv', chart:'json', json:'json', web:'html', html:'html', code:'txt', slides:'md' }[a.kind] || 'md';
        const name = String(a.title || '产物').replace(/[\\/:*?"<>|]/g, '').trim() + '.' + ext;
        const bytes = new TextEncoder().encode(latest.content || '');
        let bin = '';
        bytes.forEach((b) => { bin += String.fromCharCode(b); });
        await req('/migration/knowledge', { action: 'import', name, data_base64: btoa(bin) });
        return artOne({ action: 'mark-kb', id: args.artifactId });
      }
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
    // 设置里停用的提供方（provider_toggle）必须真从目录消失，
    // 不能只存开关、模型照样可选。
    const disabled = store.get('provider-enabled', {});
    const visible = (list) => (list || []).filter((c) => disabled[c.key] !== false);
    const backend = await backendModelChannels().catch(() => null);
    if (backend && backend.length) return visible(backend);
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
      const list = ids.map((m) => {
        const item = { name: m.name || m.id, id: m.id || m.name, chatId: 'magpie:' + (m.id || m.name), efforts: m.efforts || m.thinking_levels || [] };
        if (m.context_window != null) item.context_window = m.context_window;
        if (m.max_input_tokens != null) item.max_input_tokens = m.max_input_tokens;
        if (Array.isArray(m.supported_context_windows)) item.supported_context_windows = m.supported_context_windows;
        if (m.owned_by != null) item.owned_by = m.owned_by;
        if (Array.isArray(m.service_tiers)) item.service_tiers = m.service_tiers;
        if (Array.isArray(m.additional_speed_tiers)) item.additional_speed_tiers = m.additional_speed_tiers;
        return item;
      });
      if (list.length) channels.push({ key: 'magpie', name: 'Magpie', icon: 'magpie', glyph: 'M', color: '#16283F', enabled: true, status: 'Available', models: list });
    } catch {}
    return visible(channels);
  }
  // Antigravity CLI 旧版把思考档位拆成独立模型（gemini-4-neon-high/-medium/…）。
  // 新目录把同一模型合并成一条（档位交给「思考强度」滑杆），这里把旧的默认模型、
  // 收藏与每模型档位记忆迁移到合并后的基础模型，避免升级后收藏与当前选择丢失。
  const AGY_CHANNEL_RE = /^(?:cli:)?antigravity(?::|$)/;
  const AGY_VARIANT_RE = /^(?:cli:antigravity:)?(.+?)-(low|medium|high|xhigh)(?:\s+·.*)?$/;
  function migrateAgyModelPrefs(channels) {
    const result = { effort: '' };
    const ch = (channels || []).find((c) => c.key === 'antigravity');
    if (!ch || !Array.isArray(ch.models) || !ch.models.length) return result;
    const byBase = new Map();
    ch.models.forEach((m) => { if (m && m.id) byBase.set(String(m.id), m); });
    const effortIds = new Set(['low', 'medium', 'high', 'xhigh']);
    for (const key of ['yanban-preferences', 'preferences']) {
      let prefs = null;
      try { prefs = JSON.parse(localStorage.getItem(key) || 'null'); } catch { prefs = null; }
      if (!prefs || typeof prefs !== 'object') continue;
      let changed = false;
      if (typeof prefs.default_model === 'string' && prefs.default_model.trim() && (AGY_CHANNEL_RE.test(String(prefs.default_channel || '')) || !prefs.default_channel)) {
        const hit = AGY_VARIANT_RE.exec(prefs.default_model.trim());
        if (hit && byBase.has(hit[1])) {
          prefs.default_model = hit[1];
          prefs.default_channel = 'antigravity';
          result.effort = hit[2];
          changed = true;
        }
      }
      if (Array.isArray(prefs.favorite_models)) {
        const seen = new Set();
        const next = [];
        for (const f of prefs.favorite_models) {
          if (!f) continue;
          let item = f;
          const chId = String(f.channel_id || '');
          if (AGY_CHANNEL_RE.test(chId)) {
            const hit = AGY_VARIANT_RE.exec(String(f.model || '').trim());
            const target = hit ? byBase.get(hit[1]) : null;
            if (target) {
              item = Object.assign({}, f, { channel_id: 'antigravity', model: target.name });
              changed = true;
            } else {
              const plain = byBase.get(String(f.model || '').trim());
              if (plain && (chId === 'antigravity' || chId === 'cli:antigravity')) {
                item = Object.assign({}, f, { channel_id: 'antigravity', model: plain.name });
                if (item.model !== f.model) changed = true;
              }
            }
          }
          const k = String(item.channel_id || '') + '|' + String(item.model || '');
          if (seen.has(k)) { changed = true; continue; }
          seen.add(k);
          next.push(item);
        }
        if (changed) prefs.favorite_models = next;
      }
      if (changed) {
        try { localStorage.setItem(key, JSON.stringify(prefs)); } catch {}
        if (key === 'yanban-preferences') syncSelectorFavs(prefs);
      }
    }
    // 每模型档位记忆：antigravity|<变体 ID> → antigravity|<基础模型 ID>
    try {
      const raw = JSON.parse(localStorage.getItem('yb-model-efforts-v1') || 'null');
      if (raw && typeof raw === 'object') {
        let changed = false;
        for (const k of Object.keys(raw)) {
          const m = /^antigravity\|(.+?)-(low|medium|high|xhigh)$/.exec(k);
          if (!m || !byBase.has(m[1])) continue;
          const newKey = 'antigravity|' + m[1];
          if (!(newKey in raw)) raw[newKey] = effortIds.has(raw[k]) ? raw[k] : m[2];
          delete raw[k];
          changed = true;
        }
        if (changed) localStorage.setItem('yb-model-efforts-v1', JSON.stringify(raw));
      }
    } catch {}
    return result;
  }

  // Magpie 里与本机已登录 CLI 同账号重复的模型被后端去重后，把指向这些 Magpie 模型的
  // 旧收藏 / 默认模型迁到对应的 CLI 模型，避免收藏和当前选择凭空消失。
  function migrateDedupedMagpiePrefs(channels) {
    const list = Array.isArray(channels) ? channels : [];
    const magpie = list.find((c) => c.key === 'magpie');
    const magModels = new Set(((magpie && magpie.models) || []).map((m) => String(m.name || '').trim()));
    const magIds = new Set(((magpie && magpie.models) || []).map((m) => String(m.id || '').trim()));
    const isMagId = (chId) => /^magpie(:|$)/i.test(String(chId || ''));
    const inMagpie = (chId, model) => {
      const raw = String(model || '').trim();
      if (!raw) return !!magpie;
      if (/^magpie:/i.test(String(chId || ''))) {
        return magIds.has(String(chId).replace(/^magpie:/i, '')) || magIds.has(raw);
      }
      return magModels.has(raw) || magIds.has(raw);
    };
    const idCandidates = (chId, model) => {
      const out = new Set();
      const add = (v) => {
        v = String(v || '').trim();
        if (!v) return;
        out.add(v);
        if (v.includes(':')) out.add(v.slice(v.lastIndexOf(':') + 1));
        if (v.includes('/')) out.add(v.split('/').pop());
      };
      add(model);
      if (/^magpie:/i.test(String(chId || ''))) add(String(chId).replace(/^magpie:/i, ''));
      return out;
    };
    const findTarget = (chId, model) => {
      const raw = String(model || '').trim();
      const ids = idCandidates(chId, raw);
      for (const c of list) {
        if (c.key === 'magpie') continue;
        const hit = (c.models || []).find((m) => {
          const mid = String(m.id || '').trim();
          const mn = String(m.name || '').trim();
          return mn === raw || ids.has(mid) || ids.has(mn);
        });
        if (hit) return { channel: c.key, model: hit.name, id: hit.id };
      }
      return null;
    };
    for (const key of ['yanban-preferences', 'preferences']) {
      let prefs = null;
      try { prefs = JSON.parse(localStorage.getItem(key) || 'null'); } catch { prefs = null; }
      if (!prefs || typeof prefs !== 'object') continue;
      let changed = false;
      if (Array.isArray(prefs.favorite_models)) {
        const seen = new Set();
        const next = [];
        for (const f of prefs.favorite_models) {
          if (!f) continue;
          let item = f;
          if (isMagId(f.channel_id) && !inMagpie(f.channel_id, f.model)) {
            const target = findTarget(f.channel_id, f.model);
            if (target) { item = Object.assign({}, f, { channel_id: target.channel, model: target.model }); changed = true; }
          }
          const k = String(item.channel_id || '') + '|' + String(item.model || '');
          if (seen.has(k)) { changed = true; continue; }
          seen.add(k);
          next.push(item);
        }
        if (changed) prefs.favorite_models = next;
      }
      if (prefs.default_model && isMagId(prefs.default_channel) && !inMagpie(prefs.default_channel, prefs.default_model)) {
        const target = findTarget('magpie:' + String(prefs.default_model || ''), prefs.default_model) || findTarget('magpie', prefs.default_model);
        if (target) { prefs.default_channel = target.channel; prefs.default_model = target.id || target.model; changed = true; }
      }
      if (changed) {
        try { localStorage.setItem(key, JSON.stringify(prefs)); } catch {}
        if (key === 'yanban-preferences') syncSelectorFavs(prefs);
      }
    }
  }

  // 厂商返回展示全称后（如 DeepSeek 的 deepseek-flash → DeepSeek V4.1 Flash），
  // 把旧收藏/每模型档位记忆中的旧名称（等于模型 id）迁到新展示名；默认模型与对话历史存的是
  // modelId/chatId，仍指向真实模型 ID 不受影响。
  function migrateRenamedModelPrefs(channels) {
    const list = Array.isArray(channels) ? channels : [];
    if (!list.length) return;
    const resolveModel = (channelId, oldModel) => {
      const raw = String(oldModel || '').trim();
      if (!raw) return null;
      const chId = String(channelId || '').trim();
      for (const c of list) {
        const models = Array.isArray(c.models) ? c.models : [];
        for (const m of models) {
          const mn = String(m.name || '').trim();
          if (mn && mn === raw) return null; // 已是新展示名，无需迁移
        }
      }
      for (const c of list) {
        const key = String(c.key || '');
        const matchesChannel = !chId || chId === key || chId.startsWith(key + ':') ||
          (String(c.chatId || '') && String(c.chatId) === chId);
        if (!matchesChannel) continue;
        const models = Array.isArray(c.models) ? c.models : [];
        const hit = models.find((m) => {
          const mid = String(m.id || '').trim();
          const cid = String(m.chatId || '').trim();
          if (!mid && !cid) return false;
          if (mid && mid === raw) return true;
          if (cid && cid === raw) return true;
          if (cid && cid.endsWith(':' + raw)) return true;
          return false;
        });
        if (hit && String(hit.name || '').trim()) return { channel: key, model: String(hit.name).trim() };
      }
      return null;
    };
    for (const storeKey of ['yanban-preferences', 'preferences']) {
      let prefs = null;
      try { prefs = JSON.parse(localStorage.getItem(storeKey) || 'null'); } catch { prefs = null; }
      if (!prefs || typeof prefs !== 'object') continue;
      let changed = false;
      if (Array.isArray(prefs.favorite_models)) {
        const seen = new Set();
        const next = [];
        for (const f of prefs.favorite_models) {
          if (!f) continue;
          let item = f;
          const target = resolveModel(f.channel_id, f.model);
          if (target) { item = Object.assign({}, f, { model: target.model }); changed = true; }
          const k = String(item.channel_id || '') + '|' + String(item.model || '');
          if (seen.has(k)) { changed = true; continue; }
          seen.add(k);
          next.push(item);
        }
        if (changed) prefs.favorite_models = next;
      }
      if (changed) {
        try { localStorage.setItem(storeKey, JSON.stringify(prefs)); } catch {}
        if (storeKey === 'yanban-preferences') syncSelectorFavs(prefs);
      }
    }
    try {
      const raw = JSON.parse(localStorage.getItem('yb-model-efforts-v1') || 'null');
      if (raw && typeof raw === 'object') {
        let changed = false;
        for (const k of Object.keys(raw)) {
          const idx = k.indexOf('|');
          if (idx <= 0) continue;
          const chId = k.slice(0, idx), oldModel = k.slice(idx + 1);
          const target = resolveModel(chId, oldModel);
          if (!target) continue;
          const newKey = chId + '|' + target.model;
          if (!(newKey in raw)) raw[newKey] = raw[k];
          delete raw[k];
          changed = true;
        }
        if (changed) localStorage.setItem('yb-model-efforts-v1', JSON.stringify(raw));
      }
    } catch {}
  }

  window.__refreshModelCatalog = async function () {
    const channels = await modelCatalog();
    window.T3_PROVIDERS = channels;
    const agyMig = migrateAgyModelPrefs(channels);
    migrateDedupedMagpiePrefs(channels);
    migrateRenamedModelPrefs(channels);
    if (channels.length && window.state) {
      const curKey = window.state.provider;
      const matchIn = (c) => c && c.models.find((m) =>
        m.id === window.state.modelId || m.name === window.state.model || m.chatId === window.state.modelId);
      let cur = channels.find((c) => c.key === window.state.provider);
      let model = matchIn(cur);
      let migratedEffort = agyMig.effort || '';
      // 内存里还停留在旧版 Antigravity 变体模型时，同样迁移到合并后的基础模型并带出档位。
      if (cur && !model && cur.key === 'antigravity' && window.state.modelId) {
        const hit = AGY_VARIANT_RE.exec(String(window.state.modelId).trim());
        if (hit) {
          const base = cur.models.find((m) => m.id === hit[1]);
          if (base) { model = base; if (!migratedEffort) migratedEffort = hit[2]; }
        }
      }
      // Magpie 里与已登录 CLI 重复的模型被去重后，当前选择若指向它，自动落到对应 CLI 模型。
      if ((!cur || (cur && !model && cur.key === 'magpie')) && window.state && (window.state.model || window.state.modelId)) {
        const wantedName = String(window.state.model || '').trim().toLowerCase();
        const wantedId = String(window.state.modelId || '').trim().toLowerCase();
        const wantedTail = wantedId.includes('/') ? wantedId.split('/').pop() : wantedId;
        for (const c of channels) {
          if (cur && c === cur) continue;
          const hit = (c.models || []).find((m) => (wantedName && String(m.name || '').trim().toLowerCase() === wantedName) ||
            (wantedTail && String(m.id || '').trim().toLowerCase() === wantedTail));
          if (hit) { cur = c; model = hit; break; }
        }
      }
      if (cur && !model && cur.models.length) { model = cur.models[0]; }
      if (!model) {
        const prefs = store.get('preferences', {});
        cur = channels.find((c) => c.key === prefs.default_channel);
        if (cur) model = cur.models.find((m) => m.id === prefs.default_model || m.chatId === prefs.default_model || m.name === prefs.default_model);
        if (!model && prefs.default_model) {
          const pm = String(prefs.default_model).trim();
          const tail = pm.includes('/') ? pm.split('/').pop() : pm;
          for (const c of channels) {
            if (c.key === 'magpie') continue;
            const hit = (c.models || []).find((m) => String(m.id || '').trim() === pm || String(m.name || '').trim() === pm || String(m.id || '').trim() === tail || String(m.name || '').trim() === tail);
            if (hit) { cur = c; model = hit; break; }
          }
        }
      }
      if (!model) { cur = channels[0]; model = cur.models[0]; }
      if (cur.key !== curKey || model.name !== window.state.model || model.id !== window.state.modelId) {
        window.state.effort = '';
      }
      if (!window.state.effort) {
        const prefs = store.get('preferences', {});
        window.state.effort = prefs.default_effort || model.defaultEffort || '';
      }
      if (migratedEffort && Array.isArray(model.efforts) && model.efforts.some((e) => e.id === migratedEffort)) {
        window.state.effort = migratedEffort;
      }
      window.state.provider = cur.key; window.state.model = model.name; window.state.modelId = model.id;
    } else if (window.state) {
      window.state.provider = ''; window.state.model = '未接通模型 · 去设置添加'; window.state.modelId = ''; window.state.effort = '';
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
