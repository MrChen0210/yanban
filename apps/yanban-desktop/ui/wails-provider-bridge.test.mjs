// 桥契约回归：node ui/wails-provider-bridge.test.mjs
// 真跑 wails-provider-bridge.js，mock fetch 后端，断言表单期望的形状：
// fetch -> {models:[{id,name}],message}；detect -> {attempts,detected,models}；
// test -> [{model,ok}]；结构化/纯文本错误都带人话原因，绝不 undefined。
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import assert from 'node:assert/strict';

const here = dirname(fileURLToPath(import.meta.url));
const code = readFileSync(join(here, 'wails-provider-bridge.js'), 'utf8');

const calls = [];
let responder = () => ({ status: 200, body: {} });
const sandbox = {
  console, URLSearchParams, Date, JSON, Map, Set, Promise, Error, String, Number, Boolean, Array, Object, TextEncoder, btoa,
  location: { search: '?runtime=wails' },
  localStorage: (() => { const m = new Map(); return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, String(v)),
  }; })(),
  document: { readyState: 'complete', getElementById: () => null },
  fetch: async (path, opts = {}) => {
    const body = opts.body ? JSON.parse(opts.body) : undefined;
    calls.push({ path, body });
    const { status, body: respBody, text } = responder(path, body);
    const payload = text !== undefined ? text : JSON.stringify(respBody ?? {});
    return { ok: status >= 200 && status < 300, status, text: async () => payload, json: async () => JSON.parse(payload) };
  },
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
vm.runInContext(code, sandbox);
const invoke = sandbox.__yanbanInvoke;
assert.equal(typeof invoke, 'function', 'bridge invoke exposed');

// 1) DeepSeek 预设获取模型：走结构化接口，返回表单形状。
responder = (path) => {
  if (path === '/migration/custom_provider_fetch_models') {
    return { status: 200, body: { ok: true, provider: 'deepseek', models: ['deepseek-chat', 'deepseek-reasoner'], count: 2 } };
  }
  return { status: 200, body: {} };
};
calls.length = 0;
const fetched = await invoke('custom_provider_fetch_models', {
  baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-test', presetId: 'deepseek', providerId: null,
});
assert.deepEqual(JSON.parse(JSON.stringify(fetched.models)), [
  { id: 'deepseek-chat', name: 'deepseek-chat' },
  { id: 'deepseek-reasoner', name: 'deepseek-reasoner' },
]);
// 1b) 后端附带 model_metas 时界面模型展示名用厂商全称，保存/调用仍用真实 id。
responder = (path) => {
  if (path === '/migration/custom_provider_fetch_models') {
    return { status: 200, body: { ok: true, provider: 'deepseek', models: ['deepseek-flash', 'deepseek-v4-pro'],
      model_metas: [{ id: 'deepseek-flash', name: 'DeepSeek V4.1 Flash' }, { id: 'deepseek-v4-pro', name: 'DeepSeek V4 Pro' }], count: 2 } };
  }
  return { status: 200, body: {} };
};
const fetchedNamed = await invoke('custom_provider_fetch_models', {
  baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-test', presetId: 'deepseek',
});
assert.deepEqual(JSON.parse(JSON.stringify(fetchedNamed.models.map((m) => [m.id, m.name]))), [
  ['deepseek-flash', 'DeepSeek V4.1 Flash'],
  ['deepseek-v4-pro', 'DeepSeek V4 Pro'],
]);
assert.match(fetched.message, /2 个真实模型/);
assert.equal(calls[0].path, '/migration/custom_provider_fetch_models');
assert.equal(calls[0].body.provider, 'deepseek');
assert.equal(calls[0].body.base_url, 'https://api.deepseek.com/v1');
assert.equal(calls[0].body.api_key, 'sk-test');

// 2) 已保存 Key 的预设：不填 Key 也带 preset 身份给后端复用。
calls.length = 0;
await invoke('custom_provider_fetch_models', { baseUrl: 'https://api.deepseek.com/v1', apiKey: null, presetId: 'deepseek' });
assert.equal(calls[0].body.provider, 'deepseek');
assert.equal(calls[0].body.api_key, '');

// 3) 结构化鉴权错误：人话 + 厂商返回 + 下一步，不含 undefined。
responder = () => ({
  status: 401,
  body: {
    ok: false, error_code: 'invalid_api_key',
    error: '鉴权失败（HTTP 401）：API Key 无效、已过期或没有权限',
    upstream_message: 'Authentication Fails',
    next_action: '请到厂商控制台确认 API Key 是否有效',
    models: [],
  },
});
await assert.rejects(
  invoke('custom_provider_fetch_models', { baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-bad', presetId: 'deepseek' }),
  (e) => /鉴权失败/.test(e.message) && /Authentication Fails/.test(e.message) && /厂商控制台/.test(e.message) && !/undefined|\[object Object\]/.test(e.message) && e.code === 'invalid_api_key',
);

// 4) 旧纯文本错误：原样带出，不再只剩 HTTP 状态码。
responder = () => ({ status: 400, text: 'API 密钥不能为空（保存后只加密存储在本机凭据库，不会回显）\n' });
await assert.rejects(
  invoke('custom_provider_fetch_models', { baseUrl: 'https://api.example.com/v1', apiKey: '' }),
  (e) => /API 密钥不能为空/.test(e.message),
);

// 5) 检测协议：attempts/detected/models 形状。
responder = () => ({ status: 200, body: { ok: true, models: ['m1'] } });
const report = await invoke('custom_provider_detect', { baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-x', presetId: 'deepseek' });
assert.equal(report.detected, 'openai_chat');
assert.equal(report.attempts.length, 1);
assert.equal(report.attempts[0].ok, true);
assert.deepEqual(JSON.parse(JSON.stringify(report.models)), [{ id: 'm1', name: 'm1' }]);

responder = () => ({ status: 401, body: { error: '鉴权失败', next_action: '换 Key' } });
const badReport = await invoke('custom_provider_detect', { baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-bad' });
assert.equal(badReport.detected, null);
assert.equal(badReport.attempts[0].ok, false);
assert.match(badReport.attempts[0].message, /鉴权失败/);

// 6) 逐个检测：按 model 对号，失败带原因。
responder = (path, body) => ({ status: 200, body: (body.models || []).map((model) => (model === 'bad-model'
  ? { model, ok: false, message: '模型连接测试失败' }
  : { model, ok: true, message: '可用' })) });
const results = await invoke('custom_provider_test_models', {
  baseUrl: 'https://api.deepseek.com/v1', apiKey: 'sk-x', models: ['deepseek-chat', 'bad-model'],
});
assert.equal(results[0].model, 'deepseek-chat');
assert.equal(results[0].ok, true);
assert.equal(results[1].model, 'bad-model');
assert.equal(results[1].ok, false);
assert.match(results[1].message, /模型连接测试失败/);


// 7) 产物主页面命令映射：list 形状互转（kind->type、favorite->star、版本补 at/size）。
responder = (path, body) => {
  if (path === '/migration/artifacts' && body.action === 'list') {
    return { status: 200, body: [{ id: 'a1', title: '报告', kind: 'markdown', favorite: true, deleted_at_ms: 0, updated_at_ms: 123, in_kb: true, versions: [{ version: 1, content: '氟', created_at_ms: 100, note: '初稿' }] }] };
  }
  if (path === '/migration/artifacts' && body.action === 'root') {
    return { status: 200, body: { base: 'C:\\Yanban', artifacts_dir: 'C:\\Yanban\\Artifacts', configurable: true } };
  }
  if (path === '/migration/artifacts' && body.action === 'create') {
    return { status: 200, body: { ok: true, artifact: { id: 'a2', title: body.title, kind: body.kind, versions: [{ version: 1, content: '# 未命名演示', created_at_ms: 1 }] } } };
  }
  if (path === '/migration/artifacts' && body.action === 'share-enable') {
    return { status: 200, body: { ok: true, enabled: true, url: 'https://example.test/s/x', code: 'AB23' } };
  }
  return { status: 200, body: {} };
};
const artList = await invoke('artifact_list', {});
assert.equal(artList.items[0].type, 'doc');
assert.equal(artList.items[0].star, true);
assert.equal(artList.items[0].inKb, true);
assert.equal(artList.items[0].versions[0].at, 100);
assert.equal(artList.items[0].versions[0].size_bytes, 3);
assert.equal(artList.root.configurable, true);
calls.length = 0;
const createdArt = await invoke('artifact_create', { kind: 'slides', title: '未命名演示文稿' });
assert.equal(createdArt.id, 'a2');
assert.equal(createdArt.type, 'slides');
assert.equal(calls[0].body.action, 'create');
const share = await invoke('artifact_share_enable', { artifactId: 'a2', days: 7, codeOn: true });
assert.equal(share.url, 'https://example.test/s/x');
assert.equal(calls[calls.length - 1].body.code_on, true);

// 8) 模型收藏 toggle 落盘 + 图标真拉 + provider_update 真调 CLI 配置端点。
const fav1 = await invoke('model_favorite_toggle', { provider: 'magpie:deepseek', modelId: 'deepseek' });
assert.deepEqual(JSON.parse(JSON.stringify(fav1.favorite_models)),
  [{ channel_id: 'magpie:deepseek', model: 'deepseek' }]);
const fav2 = await invoke('model_favorite_toggle', { provider: 'magpie:deepseek', modelId: 'deepseek' });
assert.deepEqual(JSON.parse(JSON.stringify(fav2.favorite_models)), []);

responder = (path) => {
  if (path === '/migration/provider-icon') {
    return { status: 200, body: { ok: true, icon: 'data:image/png;base64,iVBORw0KGgo=' } };
  }
  if (path === '/migration/cli/config') return { status: 200, body: { ok: true, providers: {} } };
  if (path === '/migration/cli') return { status: 200, body: [] };
  if (path === '/migration/models') return { status: 200, body: { channels: [] } };
  return { status: 200, body: {} };
};
const icon = await invoke('custom_provider_fetch_icon', { baseUrl: 'https://api.deepseek.com/v1' });
assert.equal(icon.is_tile, false);
assert.match(icon.data_url, /^data:image\/png/);
calls.length = 0;
await invoke('provider_update', { instanceId: 'codex', label: '我的 Codex', env: [{ key: 'FOO', value: 'bar' }] });
assert.ok(calls.some((c) => c.path === '/migration/cli/config' && c.body.id === 'codex' && c.body.label === '我的 Codex'));
await assert.rejects(
  () => invoke('provider_add', { kind: 'codex', instanceId: 'codex-2', label: '二号' }),
  /只支持一个实例/);

// 9) 模型目录展示全称：模型选择器使用 display_name，旧收藏里的模型 id 自动迁到新展示名。
responder = (path) => {
  if (path === '/migration/models') {
    return { status: 200, body: {
      models: [
        { id: 'preset:deepseek:deepseek-flash', model: 'deepseek-flash', name: 'DeepSeek V4.1 Flash', display_name: 'DeepSeek V4.1 Flash', provider: 'preset:deepseek', provider_name: 'DeepSeek', source: 'preset', efforts: [] },
        { id: 'preset:deepseek:deepseek-v4-pro', model: 'deepseek-v4-pro', name: 'DeepSeek V4 Pro', display_name: 'DeepSeek V4 Pro', provider: 'preset:deepseek', provider_name: 'DeepSeek', source: 'preset', efforts: [] },
      ],
      providers: [{ id: 'preset:deepseek', name: 'DeepSeek', source: 'preset', configured: true, available: true, models: ['deepseek-flash', 'deepseek-v4-pro'] }],
    } };
  }
  if (path === '/migration/provider-presets') return { status: 200, body: { presets: [{ id: 'deepseek', name: 'DeepSeek' }] } };
  return { status: 200, body: [] };
};
sandbox.localStorage.setItem('yanban-preferences', JSON.stringify({
  favorite_models: [{ channel_id: 'preset:deepseek', model: 'deepseek-flash' }],
  default_channel: 'preset:deepseek', default_model: 'deepseek-flash',
}));
sandbox.localStorage.setItem('yb-model-efforts-v1', JSON.stringify({ 'preset:deepseek|deepseek-flash': 'high' }));
sandbox.state = { provider: 'preset:deepseek', model: 'deepseek-flash', modelId: 'deepseek-flash', model: 'deepseek-flash', effort: '', favs: {} };
sandbox.toast = () => {};
const channels = await sandbox.__refreshModelCatalog();
const ds = channels.find((c) => c.key === 'preset:deepseek');
assert.equal(ds.models[0].name, 'DeepSeek V4.1 Flash');
assert.equal(ds.models[0].id, 'deepseek-flash');
assert.equal(sandbox.state.model, 'DeepSeek V4.1 Flash');
assert.equal(sandbox.state.modelId, 'deepseek-flash');
const prefs = JSON.parse(sandbox.localStorage.getItem('yanban-preferences'));
assert.equal(prefs.favorite_models[0].model, 'DeepSeek V4.1 Flash');
assert.equal(prefs.default_model, 'deepseek-flash');
assert.equal(sandbox.state.favs['preset:deepseek|DeepSeek V4.1 Flash'], true);
// 每模型思考档位按 modelId 存取，展示全称迁移不得改动其键名
const effMap = JSON.parse(sandbox.localStorage.getItem('yb-model-efforts-v1'));
assert.equal(effMap['preset:deepseek|deepseek-flash'], 'high');
assert.equal(effMap['preset:deepseek|DeepSeek V4.1 Flash'], undefined);

console.log('provider-bridge contract ok');
