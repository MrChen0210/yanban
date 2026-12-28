// wails-task-bridge 契约测试：纯计算 + 命令映射（stub fetch/window）。
// 跑法：node ui/wails-task-bridge.test.mjs
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import vm from 'node:vm';
import assert from 'node:assert';

const here = dirname(fileURLToPath(import.meta.url));
const code = readFileSync(join(here, 'wails-task-bridge.js'), 'utf8');

const storage = new Map();
const calls = [];
let routes = {};
const sandbox = {
  console,
  URLSearchParams,
  setTimeout, clearTimeout, Promise, Date, JSON, Math, Map, Set, Number, String, Array, Object,
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
  },
  fetch: async (path, opts) => {
    const body = opts && opts.body ? JSON.parse(opts.body) : undefined;
    calls.push({ path, body });
    const key = path + '|' + ((body && body.action) || '');
    const handler = routes[key] || routes[path];
    const data = typeof handler === 'function' ? handler(body) : handler;
    if (data === undefined) {
      return { ok: false, status: 404, text: async () => JSON.stringify({ error: 'no route ' + key }) };
    }
    return { ok: true, status: 200, text: async () => JSON.stringify(data) };
  },
};
sandbox.window = sandbox;
sandbox.location = { search: '?runtime=wails' };
sandbox.addEventListener = () => {};
sandbox.removeEventListener = () => {};
sandbox.__yanbanInvoke = async (cmd) => { throw new Error('prev:' + cmd); };
vm.createContext(sandbox);
vm.runInContext(code, sandbox);

const bridge = sandbox.__yanbanTaskBridge;
assert.ok(bridge, 'bridge registered');
const t = bridge._test;

// 推荐打分：只推目录里真实命中项，停用技能不推
const recs = t.scoreRecommendations('帮我分析地下水氟数据并画图',
  [{ id: 'e1', name: '水文地质专家', description: '地下水氟与水文地球化学分析', department: '科研' },
   { id: 'e2', name: '法务顾问', description: '合同审查', department: '法务' }],
  [{ id: 's1', name: '科研绘图', description: '数据画图与图表', enabled: true },
   { id: 's2', name: '地下水模拟', description: '地下水氟模拟', enabled: false }], 4);
assert.ok(recs.some((r) => r.id === 'e1'), 'expert hit');
assert.ok(recs.some((r) => r.id === 's1'), 'skill hit');
assert.ok(!recs.some((r) => r.id === 'e2'), 'no fake expert');
assert.ok(!recs.some((r) => r.id === 's2'), 'disabled skill excluded');
assert.deepEqual(t.scoreRecommendations('xyzzy 无关词', [], []), []);

// 记忆整理：只合并精确重复
const plan = t.tidyPlan([
  { id: 1, content: '主人是研二' }, { id: 2, content: '主人是研二 ' },
  { id: 3, content: '主人是研三' }, { id: 4, content: '  ' },
]);
assert.equal(plan.total, 4);
assert.deepEqual(plan.duplicates.map((d) => d.id), [2]);

// 首页个性化：真实标题生成继续推进，空对话为空
assert.equal(t.homePersonalItems([]).length, 0);
const home = t.homePersonalItems([{ title: '氟数据分析' }, { title: 'New conversation' }]);
assert.equal(home.length, 1);
assert.ok(home[0].prompt.includes('氟数据分析'));

// token 估算
assert.ok(t.estimateTokens('地下水氟') >= 4);
assert.ok(t.estimateTokens('hello world') >= 2);

// 用量明细：聚合 + 缓存/推理 null（未报告）
const now = Date.now();
const detail = t.usageDetailFromEvents([
  { at_ms: now, model: 'm1', channel: 'magpie', agent: '方案', task: 't1', input_tokens: 100, output_tokens: 50, success: true },
  { at_ms: now, model: 'm1', channel: 'magpie', agent: '', task: 't1', input_tokens: 10, output_tokens: 5, success: false },
  { at_ms: now - 3 * 86400000, model: 'old', channel: 'x', input_tokens: 999, output_tokens: 999, success: true },
], 'today', now);
assert.equal(detail.requests, 2);
assert.equal(detail.total_tokens, 165);
assert.equal(detail.by_model[0].channel_id, 'magpie');
assert.equal(detail.by_task[0].task_key, 't1');
assert.equal(detail.by_subtask[0].key, '方案');
assert.equal(detail.cache_read_tokens, null);
assert.equal(detail.reasoning_tokens, null);

// 命令映射：记忆整理真删重复并落报告
routes = {
  '/migration/memory|list': { memories: [
    { id: 1, content: 'A 事实', from: 'desktop', at: '2026-12-28T00:00:00Z' },
    { id: 2, content: 'A 事实', from: 'desktop', at: '2026-12-28T00:00:00Z' },
    { id: 3, content: 'B 事实', from: 'desktop', at: '2026-12-28T00:00:00Z' },
  ] },
  '/migration/memory|delete': { ok: true },
};
const report = await bridge.invoke('memory_tidy_run');
assert.equal(report.removed, 1);
assert.ok(calls.some((c) => c.path === '/migration/memory' && c.body.action === 'delete' && c.body.id === 2));
const latest = await bridge.invoke('memory_tidy_latest');
assert.equal(latest.removed, 1);

// 本地模型走真后端 /migration/local-model（mock 路由验证映射与参数透传）
routes['/migration/local-model|local_model_status'] = {
  tier: '2b', state: 'not_downloaded', ready: false, downloaded: false,
  engine_available: false, engine_state: 'not_installed', tiers: [],
};
routes['/migration/local-model|local_model_download'] = (body) => ({
  tier: body.tier, state: 'downloading', percent: 0, ready: false,
});
const lm = await bridge.invoke('local_model_status');
assert.equal(lm.state, 'not_downloaded');
assert.equal(lm.ready, false);
const dl = await bridge.invoke('local_model_download', { tier: '2b' });
assert.equal(dl.state, 'downloading');
assert.ok(calls.some((c) => c.path === '/migration/local-model' && c.body.action === 'local_model_download' && c.body.tier === '2b'));
routes['/migration/ecosystem|follow_recommend_generate'] = { available: false, suggestion: '', reason: '本地模型未就绪' };
const follow = await bridge.invoke('follow_recommend_generate', { taskId: 1 });
assert.equal(follow.available, false);
assert.equal(follow.suggestion, '');

// 文件关联真写偏好（Go 保存后写 HKCU 注册表）
routes['/migration/preferences'] = { file_open: 'all' };
await bridge.invoke('file_assoc_set', { mode: 'all' });
assert.ok(calls.some((c) => c.path === '/migration/preferences' && c.body && c.body.file_open === 'all'));
const assoc = await bridge.invoke('file_assoc_status');
assert.equal(assoc.mode, 'all');

// cancel_task 真停对话流；已结束不报错
routes['/migration/chat|stop'] = { ok: true };
const cancelled = await bridge.invoke('cancel_task', { taskId: 'conv1' });
assert.equal(cancelled.stopped, true);
assert.ok(calls.some((c) => c.path === '/migration/chat' && c.body.action === 'stop' && c.body.id === 'conv1'));

// 电脑操控模式/暂停/窗口走真后端
routes['/migration/computer-control|set_mode'] = { ok: true, state: { mode: 'plan', paused: false } };
const modeState = await bridge.invoke('agent_control_set_mode', { mode: 'plan' });
assert.equal(modeState.mode, 'plan');
routes['/migration/computer-control|resume'] = { ok: true, state: { mode: 'plan', paused: false } };
assert.equal((await bridge.invoke('control_resume')).paused, false);
routes['/migration/computer-control|windows'] = { ok: true, windows: [{ title: '微信', process: 'WeChat', pid: 1 }] };
assert.equal((await bridge.invoke('control_windows'))[0].title, '微信');

// 链接打开：smart 走应用内，非法协议拒绝
routes['/migration/preferences'] = { link_open: 'smart' };
assert.deepEqual(await bridge.invoke('link_open', { url: 'https://example.com' }),
  { action: 'inapp', url: 'https://example.com' });
await assert.rejects(() => bridge.invoke('link_open', { url: 'file:///etc/passwd' }), /只打开/);

// 可靠性：只报 interrupted，不报 stopped
routes['/migration/chat|list'] = [{ id: 'a'.repeat(32), title: '中断对话' }, { id: 'b'.repeat(32), title: '已停止' }];
routes['/migration/chat|get'] = (body) => body.id.startsWith('a')
  ? { id: body.id, title: '中断对话', partial: { 1: 'interrupted' }, messages: [] }
  : { id: body.id, title: '已停止', partial: { 1: 'stopped' }, messages: [] };
const rel = await bridge.invoke('reliability_status');
assert.equal(rel.interrupted.length, 1);
assert.equal(rel.interrupted[0].title, '中断对话');

// 记忆召回：形状 + 删除真调用
const hits = await bridge.invoke('memory_recall', { query: 'A 事实', limit: 2 });
assert.ok(hits.length >= 1 && hits[0].memory.content.includes('A'));
assert.ok(hits[0].reason.includes('注入'));

// 未知命令回退旧桥
await assert.rejects(() => bridge.invoke('nope_cmd'), /prev:nope_cmd/);

console.log('wails-task-bridge.test.mjs: all assertions passed');
