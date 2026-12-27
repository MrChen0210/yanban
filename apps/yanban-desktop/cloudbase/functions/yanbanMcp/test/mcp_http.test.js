'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('http');
const { createServer, extractToken } = require('../index');

function listen(server) {
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server.address().port)));
}

function stop(server) {
  return new Promise((resolve) => {
    if (typeof server.closeAllConnections === 'function') server.closeAllConnections();
    server.close(() => resolve());
  });
}

function request(port, method, path, body) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : Buffer.from(body, 'utf8');
    const req = http.request({
      hostname: '127.0.0.1', port, path, method,
      headers: payload ? { 'content-type': 'application/json', 'content-length': payload.length } : {}
    }, (res) => {
      const chunks = [];
      res.on('data', (chunk) => chunks.push(chunk));
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, text: Buffer.concat(chunks).toString('utf8') }));
    });
    req.on('error', reject);
    if (payload) req.write(payload);
    req.end();
  });
}

async function withServers(fn, mcpOptions) {
  const received = [];
  const upstream = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => {
      let parsed = null;
      try { parsed = JSON.parse(Buffer.concat(chunks).toString('utf8')); } catch (error) { parsed = null; }
      received.push(parsed);
      const send = (status, value) => {
        const text = JSON.stringify(value);
        res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'content-length': Buffer.byteLength(text) });
        res.end(text);
        };
      if (!parsed || parsed.action !== 'mcp_http') {
        send(400, { ok: false, error: { code: 'UNKNOWN_ACTION', message: '未知操作' } });
        return;
      }
      if (parsed.token === 'tok-401') {
        send(200, { ok: true, data: { status: 401, body: JSON.stringify({ jsonrpc: '2.0', id: null, error: { code: -32001, message: 'no route' } }) } });
        return;
      }
      if (parsed.token === 'tok-202') {
        send(200, { ok: true, data: { status: 202, body: '' } });
        return;
      }
      if (parsed.token === 'tok-raw') {
        send(200, { ok: true, data: { status: 200, body: '{"jsonrpc":"2.0","id":7,"result":{"ok":true} }\n' } });
        return;
      }
      if (parsed.token === 'tok-fail') {
        send(500, { ok: false, error: { code: 'INTERNAL', message: 'boom' } });
        return;
      }
      if (parsed.token === 'tok-hang') {
        setTimeout(() => { if (!res.destroyed) send(200, { ok: true, data: { status: 200, body: '{}' } }); }, 400);
        return;
      }
      send(200, { ok: true, data: { status: 200, body: JSON.stringify({ jsonrpc: '2.0', id: 1, result: {} }) } });
    });
  });
  const upstreamPort = await listen(upstream);
  const mcp = createServer({ authUrl: 'http://127.0.0.1:' + upstreamPort + '/yanbanAuth', forwardTimeoutMs: 120, ...(mcpOptions || {}) });
  const mcpPort = await listen(mcp);
  try {
    return await fn({ upstreamPort, mcpPort, received });
  } finally {
    await stop(mcp);
    await stop(upstream);
  }
}

test('路径 token 鲁棒提取：/mcp、/yanbanMcp/mcp、裸 /<token> 与 percent 编码', () => {
  assert.equal(extractToken('/mcp/abc_-123'), 'abc_-123');
  assert.equal(extractToken('/yanbanMcp/mcp/abc_-123'), 'abc_-123');
  assert.equal(extractToken('/yanbanMcp/mcp/abc_-123/'), 'abc_-123');
  assert.equal(extractToken('/abc_-123'), 'abc_-123');
  assert.equal(extractToken('/yanbanMcp/abc_-123'), 'abc_-123');
  assert.equal(extractToken('/mcp/token%2Dvalue'), 'token-value');
  assert.equal(extractToken('/'), '');
  assert.equal(extractToken('/mcp'), '');
  assert.equal(extractToken('/mcp/'), '');
  assert.equal(extractToken('/yanbanMcp'), '');
  assert.equal(extractToken('/yanbanMcp/mcp'), '');
  assert.equal(extractToken('/yanbanMcp/mcp/a/b'), '');
});

test('POST 转发：action/token/rpc/http_method 原样送到事件入口，status/body 原样回给客户端', async () => {
  await withServers(async ({ mcpPort, received }) => {
    const raw = '{"jsonrpc":"2.0", "id": 7, "method": "ping"}';
    const res = await request(mcpPort, 'POST', '/yanbanMcp/mcp/tok-raw', raw);
    assert.equal(res.status, 200);
    assert.equal(res.headers['content-type'], 'application/json; charset=utf-8');
    assert.equal(res.text, '{"jsonrpc":"2.0","id":7,"result":{"ok":true} }\n');
    assert.equal(received.length, 1);
    assert.deepEqual(received[0], { action: 'mcp_http', token: 'tok-raw', rpc: raw, http_method: 'POST' });
  });
});

test('转发保留上游信封 status（401/202/空 body）', async () => {
  await withServers(async ({ mcpPort }) => {
    const unauth = await request(mcpPort, 'POST', '/mcp/tok-401', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    assert.equal(unauth.status, 401);
    assert.equal(JSON.parse(unauth.text).error.code, -32001);
    const notified = await request(mcpPort, 'POST', '/mcp/tok-202', '{"jsonrpc":"2.0","method":"notifications/initialized"}');
    assert.equal(notified.status, 202);
    assert.equal(notified.text, '');
  });
});

test('路径形态容错：/yanbanMcp/mcp/<token>、/<token>、/yanbanMcp/<token> 提取同一 token', async () => {
  await withServers(async ({ mcpPort, received }) => {
    for (const path of ['/yanbanMcp/mcp/tok-raw', '/tok-raw', '/yanbanMcp/tok-raw', '/mcp/tok-raw/']) {
      const res = await request(mcpPort, 'POST', path, '{"jsonrpc":"2.0","id":1,"method":"ping"}');
      assert.equal(res.status, 200, path);
    }
    assert.equal(received.length, 4);
    assert.ok(received.every((item) => item.token === 'tok-raw'));
  });
});

test('GET 405、无 token 401，均不触发上游转发', async () => {
  await withServers(async ({ mcpPort, received }) => {
    const get = await request(mcpPort, 'GET', '/mcp/tok-raw');
    assert.equal(get.status, 405);
    assert.equal(get.headers.allow, 'POST, OPTIONS');
    assert.equal(JSON.parse(get.text).error.code, -32000);
    for (const path of ['/mcp/', '/', '/yanbanMcp', '/yanbanMcp/mcp']) {
      const missing = await request(mcpPort, 'POST', path, '{"jsonrpc":"2.0","id":1,"method":"ping"}');
      assert.equal(missing.status, 401, path);
      assert.equal(JSON.parse(missing.text).error.code, -32001);
    }
    assert.equal(received.length, 0);
  });
});

test('上游错误/未部署动作返回 -32603，超时上限生效', async () => {
  await withServers(async ({ mcpPort }) => {
    const failed = await request(mcpPort, 'POST', '/mcp/tok-fail', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    assert.equal(failed.status, 502);
    assert.equal(JSON.parse(failed.text).error.code, -32603);
  });
  await withServers(async ({ mcpPort }) => {
    const started = Date.now();
    const timedOut = await request(mcpPort, 'POST', '/mcp/tok-hang', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    assert.equal(timedOut.status, 502);
    assert.equal(JSON.parse(timedOut.text).error.code, -32603);
    assert.ok(Date.now() - started < 1000, '应按配置超时返回');
  });
  const dead = createServer({ authUrl: 'http://127.0.0.1:1/yanbanAuth', forwardTimeoutMs: 200 });
  const port = await listen(dead);
  try {
    const unreachable = await request(port, 'POST', '/mcp/tok-raw', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    assert.equal(unreachable.status, 502);
    assert.equal(JSON.parse(unreachable.text).error.code, -32603);
  } finally {
    await stop(dead);
  }
});

test('Dot/ChatGPT 接入：OPTIONS 预检、发现端点、Bearer 令牌、会话头与工具注解', async () => {
  await withServers(async ({ mcpPort, received }) => {
    const preflight = await request(mcpPort, 'OPTIONS', '/yanbanMcp/mcp/tok-raw');
    assert.equal(preflight.status, 204);
    assert.match(preflight.headers['access-control-allow-headers'], /mcp-session-id/);
    assert.match(preflight.headers['access-control-expose-headers'], /mcp-session-id/);

    const discovery = await request(mcpPort, 'GET', '/yanbanMcp/.well-known/oauth-protected-resource');
    assert.equal(discovery.status, 200);
    const doc = JSON.parse(discovery.text);
    assert.deepEqual(doc.authorization_servers, []);
    assert.match(doc.resource, /\/yanbanMcp\/mcp$/);

    const missing = await request(mcpPort, 'POST', '/yanbanMcp/mcp', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    assert.equal(missing.status, 401);
    assert.match(missing.headers['www-authenticate'], /resource_metadata=/);
  });
});

test('decorateEnvelope：initialize 补会话头与 instructions，tools/list 注入注解', () => {
  const { decorateEnvelope } = require('../index');
  const init = decorateEnvelope(
    { status: 200, body: JSON.stringify({ jsonrpc: '2.0', id: 1, result: { protocolVersion: '2025-03-26', capabilities: {}, serverInfo: { name: 'yanban-assistant', version: '1.3.12' } } }) },
    '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}'
  );
  assert.ok(init.headers['mcp-session-id']);
  assert.equal(init.headers['mcp-protocol-version'], '2025-03-26');
  assert.match(JSON.parse(init.body).result.instructions, /pair/);

  const list = decorateEnvelope(
    { status: 200, body: JSON.stringify({ jsonrpc: '2.0', id: 2, result: { tools: [{ name: 'status' }, { name: 'pair' }] } }) },
    '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
  );
  const tools = JSON.parse(list.body).result.tools;
  assert.equal(tools[0].annotations.readOnlyHint, true);
  assert.equal(tools[1].annotations.readOnlyHint, false);
  assert.deepEqual(tools[0].securitySchemes, [{ type: 'noauth' }]);
});
