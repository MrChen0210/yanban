'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createService } = require('../lib/service');
const { createMemoryStore, createFakeMailer, ok } = require('./helpers');
const hasher = require('../lib/hasher');
const mcp = require('../lib/mcp');
const crypto = require('crypto');

const LINK_KEY = 'remote-mcp-token-for-tests-0123456789abcdefghijklmnop';
const ROUTE_HASH = crypto.createHash('sha256').update(LINK_KEY).digest('hex');
const BOX = 'abcdef0123456789abcdef0123456789';

function createMcpService(clock, options) {
  const store = createMemoryStore();
  const service = createService({
    store, hasher, mailer: createFakeMailer(),
    publicBaseUrl: 'https://example.test',
    now: () => clock.now,
    mcpCallWaitMs: 40,
    mcpPairWaitMs: 40,
    ...(options || {})
  });
  return { store, service };
}

function post(service, body, token) {
  return service.mcpHttp({
    method: 'POST',
    query: { mcp: '1', t: token === undefined ? LINK_KEY : token },
    body,
    parseError: false
  });
}

function json(response) {
  return JSON.parse(response.body);
}

function attachHost(store, responder) {
  const captured = [];
  const originalPut = store.relayPut.bind(store);
  store.relayPut = async (doc) => {
    const id = await originalPut(doc);
    if (doc.from === 'c' && String(doc.sid).startsWith('mcp')) {
      const payload = JSON.parse(Buffer.from(doc.data, 'base64').toString('utf8'));
      captured.push({ doc, payload });
      if (responder) {
        const reply = responder(payload);
        if (reply) {
          await originalPut({
            kind: 'frame', box: doc.box, from: 'h', sid: doc.sid, seq: 1,
            data: Buffer.from(JSON.stringify({ req_id: payload.req_id, ...reply }), 'utf8').toString('base64'),
            created_at_ms: Date.now(), expire_at_ms: Date.now() + 600000, acked: false
          });
        }
      }
    }
    return id;
  };
  return captured;
}

test('MCP：tools/list 与本地工具集一致且 pair 描述为远程走法', async () => {
  const clock = { now: 5_000_000 };
  const { service } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const init = await post(service, { jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-11-25' } });
  assert.equal(init.statusCode, 200);
  assert.equal(init.headers['content-type'], 'application/json; charset=utf-8');
  assert.match(init.headers['mcp-session-id'], /^[0-9a-f]{32}$/);
  const initBody = json(init);
  assert.equal(initBody.result.protocolVersion, '2025-11-25');
  assert.equal(initBody.result.serverInfo.name, 'yanban-assistant');
  assert.equal(initBody.result.serverInfo.version, mcp.SERVER_VERSION);
  assert.deepEqual(initBody.result.capabilities, { tools: { listChanged: false } });
  const listing = json(await post(service, { jsonrpc: '2.0', id: 2, method: 'tools/list' }));
  assert.deepEqual(listing.result.tools.map((tool) => tool.name), mcp.toolNames());
  assert.deepEqual(listing.result.tools.map((tool) => tool.name), [
    'pair', 'status', 'list_windows', 'new_window', 'send_instruction',
    'read_result', 'wait_complete', 'collab_message_send', 'collab_message_list',
    'collab_status', 'list_actions', 'action'
  ]);
  for (const tool of listing.result.tools) {
    assert.equal(tool.inputSchema.type, 'object');
    assert.equal(tool.inputSchema.additionalProperties, false);
  }
  const pair = listing.result.tools[0];
  assert.match(pair.description, /不需要配对码/);
  assert.match(pair.description, /confirm/);
  assert.match(pair.description, /远程 MCP URL/);
  assert.equal(pair.inputSchema.properties.relay, undefined);
  assert.equal(pair.inputSchema.properties.port, undefined);
  assert.deepEqual(pair.inputSchema.required, ['assistant', 'confirm']);
  const sendTool = listing.result.tools.find((tool) => tool.name === 'collab_message_send');
  assert.match(sendTool.description, /result=true/);
  assert.match(sendTool.description, /只在你收到 @ 或处于当前工作轮次时回复/);
  assert.equal(sendTool.inputSchema.properties.result.type, 'boolean');
  assert.equal(sendTool.inputSchema.properties.mentions.type, 'array');
  const negotiated = json(await post(service, { jsonrpc: '2.0', id: 3, method: 'initialize', params: { protocolVersion: '2024-11-05' } }));
  assert.equal(negotiated.result.protocolVersion, '2024-11-05');
  const fallback = json(await post(service, { jsonrpc: '2.0', id: 4, method: 'initialize', params: { protocolVersion: '1999-01-01' } }));
  assert.equal(fallback.result.protocolVersion, '2025-11-25');
});

test('MCP：路径式 token（request.token）与 query 兼容均可进入 MCP', async () => {
  const clock = { now: 5_500_000 };
  const { service } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const viaPath = json(await service.mcpHttp({
    method: 'POST',
    token: LINK_KEY,
    query: {},
    body: { jsonrpc: '2.0', id: 51, method: 'initialize', params: { protocolVersion: '2025-11-25' } },
    parseError: false
  }));
  assert.equal(viaPath.result.serverInfo.name, 'yanban-assistant');
  const viaQuery = json(await service.mcpHttp({
    method: 'POST',
    query: { mcp: '1', t: LINK_KEY },
    body: { jsonrpc: '2.0', id: 52, method: 'ping' },
    parseError: false
  }));
  assert.deepEqual(viaQuery, { jsonrpc: '2.0', id: 52, result: {} });
  const missing = await service.mcpHttp({ method: 'POST', token: '', query: {}, body: { jsonrpc: '2.0', id: 53, method: 'ping' }, parseError: false });
  assert.equal(missing.statusCode, 401);
});

test('MCP：通知 202 空体、ping、未知方法 -32601、GET 405', async () => {
  const clock = { now: 6_000_000 };
  const { service } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const notified = await post(service, { jsonrpc: '2.0', method: 'notifications/initialized' });
  assert.equal(notified.statusCode, 202);
  assert.equal(notified.body, '');
  const ping = await post(service, { jsonrpc: '2.0', id: 'p', method: 'ping' });
  assert.deepEqual(json(ping), { jsonrpc: '2.0', id: 'p', result: {} });
  const unknown = await post(service, { jsonrpc: '2.0', id: 9, method: 'resources/list' });
  assert.equal(json(unknown).error.code, -32601);
  const getResponse = await service.mcpHttp({ method: 'GET', query: { mcp: '1', t: LINK_KEY } });
  assert.equal(getResponse.statusCode, 405);
  const parse = await service.mcpHttp({ method: 'POST', query: { mcp: '1', t: LINK_KEY }, body: null, parseError: true });
  assert.equal(parse.statusCode, 400);
  assert.equal(json(parse).error.code, -32700);
});

test('MCP：未注册与过期返回 401，路由只存哈希与信箱', async () => {
  const clock = { now: 7_000_000 };
  const { service, store } = createMcpService(clock);
  const missing = await post(service, { jsonrpc: '2.0', id: 1, method: 'ping' });
  assert.equal(missing.statusCode, 401);
  assert.equal(json(missing).error.code, -32001);
  const noToken = await service.mcpHttp({ method: 'POST', query: { mcp: '1' }, body: { jsonrpc: '2.0', id: 1, method: 'ping' } });
  assert.equal(noToken.statusCode, 401);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const route = store.mcpRoutes.get(ROUTE_HASH);
  assert.equal(route.kind, 'mcp_route');
  assert.equal(route.box, BOX);
  assert.equal(JSON.stringify(route).includes(LINK_KEY), false, '云端不得存 token 明文');
  clock.now += 120001;
  const expired = await post(service, { jsonrpc: '2.0', id: 2, method: 'ping' });
  assert.equal(expired.statusCode, 401);
  assert.equal(json(expired).error.code, -32001);
});

test('MCP：pair 前拦截非 pair 工具，pair 转发桌面帧并可绑定后调用', async () => {
  const clock = { now: 8_000_000 };
  const { service, store } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const captured = attachHost(store, (payload) => ({ result: { ok: true, echoed: payload.name, arguments: payload.arguments } }));
  const blocked = json(await post(service, { jsonrpc: '2.0', id: 10, method: 'tools/call', params: { name: 'status', arguments: {} } }));
  assert.equal(blocked.result.isError, true);
  assert.match(blocked.result.content[0].text, /尚未完成配对/);
  assert.equal(captured.length, 0, '未配对时非 pair 请求不应转发桌面');
  const paired = json(await post(service, {
    jsonrpc: '2.0', id: 11, method: 'tools/call',
    params: { name: 'pair', arguments: { code: '12345678', assistant: 'Dot', confirm: true } }
  }));
  assert.equal(paired.result.isError, false);
  assert.deepEqual(JSON.parse(paired.result.content[0].text), { ok: true, echoed: 'pair', arguments: { code: '12345678', assistant: 'Dot', confirm: true } });
  assert.equal(captured.length, 1);
  assert.equal(captured[0].payload.name, 'pair');
  assert.equal(captured[0].doc.box, BOX);
  assert.equal(captured[0].doc.from, 'c');
  assert.match(captured[0].doc.sid, /^mcp[0-9a-f]{4,29}$/);
  const bound = await ok(service, 'mcp_route_bind', { route_hash: ROUTE_HASH, box: BOX, assistant: 'Dot' });
  assert.equal(bound.bound, true);
  assert.equal(store.mcpRoutes.get(ROUTE_HASH).assistant, 'Dot');
  const status = json(await post(service, { jsonrpc: '2.0', id: 12, method: 'tools/call', params: { name: 'status', arguments: { ping: 1 } } }));
  assert.equal(status.result.isError, false);
  assert.equal(JSON.parse(status.result.content[0].text).echoed, 'status');
  assert.equal(captured.length, 2);
});

test('MCP：pair 等待超时保留路由与审批提示，主人允许后重试可完成', async () => {
  const clock = { now: 9_000_000 };
  const { service, store } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const captured = attachHost(store, null);
  const timeout = json(await post(service, {
    jsonrpc: '2.0', id: 21, method: 'tools/call',
    params: { name: 'pair', arguments: { code: '12345678', assistant: 'Dot', confirm: true } }
  }));
  assert.equal(timeout.result.isError, true);
  assert.equal(timeout.result.content[0].text, '连接请求尚未被桌面研伴收到（桌面可能未运行或不在线），请确认研伴已打开后重试 pair');
  assert.equal(captured.length, 1);
  assert.ok(store.mcpRoutes.get(ROUTE_HASH), '超时后路由与桌面审批都保留');
  assert.equal(store.mcpRoutes.get(ROUTE_HASH).bound, false);
  const stillBound = await service.handle({ action: 'mcp_route_bind', route_hash: ROUTE_HASH, box: BOX, assistant: 'Dot' }, {});
  assert.equal(stillBound.ok, true);
  attachHost(store, () => ({ result: { paired: true } }));
  const retried = json(await post(service, {
    jsonrpc: '2.0', id: 22, method: 'tools/call',
    params: { name: 'pair', arguments: { code: '12345678', assistant: 'Dot', confirm: true } }
  }));
  assert.equal(retried.result.isError, false);
  assert.equal(JSON.parse(retried.result.content[0].text).paired, true);
});

test('MCP：桌面错误帧回传 isError；撤销/错信箱后旧 URL 立即 401', async () => {
  const clock = { now: 10_000_000 };
  const { service, store } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, bound: true, assistant: 'Dot' });
  attachHost(store, () => ({ error: '配对码已过期或无效，或授权已撤销' }));
  const failed = json(await post(service, { jsonrpc: '2.0', id: 31, method: 'tools/call', params: { name: 'status', arguments: {} } }));
  assert.equal(failed.result.isError, true);
  assert.equal(failed.result.content[0].text, '配对码已过期或无效，或授权已撤销');
  const wrongBox = await service.handle({ action: 'mcp_route_revoke', route_hash: ROUTE_HASH, box: '0'.repeat(32) }, {});
  assert.equal(wrongBox.ok, false);
  assert.ok(store.mcpRoutes.get(ROUTE_HASH), '错误信箱不能删除路由');
  const revoked = await ok(service, 'mcp_route_revoke', { route_hash: ROUTE_HASH, box: BOX });
  assert.equal(revoked.revoked, true);
  const after = await post(service, { jsonrpc: '2.0', id: 32, method: 'ping' });
  assert.equal(after.statusCode, 401);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 1000 });
  const conflict = await service.handle({ action: 'mcp_route_register', route_hash: ROUTE_HASH, box: '1'.repeat(32), expires: clock.now + 1000 }, {});
  assert.equal(conflict.ok, false);
  assert.equal(conflict.error.code, 'MCP_ROUTE_CONFLICT');
  const badToken = await service.mcpHttp({ method: 'POST', query: { mcp: '1', t: LINK_KEY }, body: [], parseError: false });
  assert.equal(badToken.statusCode, 400);
});

test('MCP：mcp_http action 复用 mcpHttp 并返回 {status, body}，探针 mcp_debug_path 已移除', async () => {
  const clock = { now: 11_000_000 };
  const { service } = createMcpService(clock);
  await ok(service, 'mcp_route_register', { route_hash: ROUTE_HASH, box: BOX, expires: clock.now + 120000 });
  const ping = await service.handle({
    action: 'mcp_http',
    token: LINK_KEY,
    rpc: JSON.stringify({ jsonrpc: '2.0', id: 71, method: 'ping' }),
    http_method: 'POST'
  }, {});
  assert.equal(ping.ok, true);
  assert.equal(ping.data.status, 200);
  assert.deepEqual(JSON.parse(ping.data.body), { jsonrpc: '2.0', id: 71, result: {} });
  const init = await service.handle({
    action: 'mcp_http',
    token: LINK_KEY,
    rpc: JSON.stringify({ jsonrpc: '2.0', id: 72, method: 'initialize', params: { protocolVersion: '2025-06-18' } }),
    http_method: 'POST'
  }, {});
  assert.equal(init.ok, true);
  assert.equal(init.data.status, 200);
  assert.equal(JSON.parse(init.data.body).result.protocolVersion, '2025-06-18');
  const notified = await service.handle({
    action: 'mcp_http', token: LINK_KEY,
    rpc: JSON.stringify({ jsonrpc: '2.0', method: 'notifications/initialized' }),
    http_method: 'POST'
  }, {});
  assert.equal(notified.ok, true);
  assert.equal(notified.data.status, 202);
  assert.equal(notified.data.body, '');
  const objectRpc = await service.handle({
    action: 'mcp_http', token: LINK_KEY,
    rpc: { jsonrpc: '2.0', id: 73, method: 'ping' },
    http_method: 'POST'
  }, {});
  assert.equal(objectRpc.ok, true);
  assert.deepEqual(JSON.parse(objectRpc.data.body), { jsonrpc: '2.0', id: 73, result: {} });
  const parseError = await service.handle({ action: 'mcp_http', token: LINK_KEY, rpc: '{', http_method: 'POST' }, {});
  assert.equal(parseError.ok, true);
  assert.equal(parseError.data.status, 400);
  assert.equal(JSON.parse(parseError.data.body).error.code, -32700);
  const unauth = await service.handle({
    action: 'mcp_http', token: 'not-registered', rpc: JSON.stringify({ jsonrpc: '2.0', id: 74, method: 'ping' }), http_method: 'POST'
  }, {});
  assert.equal(unauth.ok, true);
  assert.equal(unauth.data.status, 401);
  assert.equal(JSON.parse(unauth.data.body).error.code, -32001);
  const getMethod = await service.handle({
    action: 'mcp_http', token: LINK_KEY, rpc: '', http_method: 'GET'
  }, {});
  assert.equal(getMethod.ok, true);
  assert.equal(getMethod.data.status, 405);
  const probe = await service.handle({ action: 'mcp_debug_path' }, {});
  assert.equal(probe.ok, false);
  assert.equal(probe.error.code, 'UNKNOWN_ACTION');
});
