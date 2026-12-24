'use strict';
// Local HTTP end-to-end smoke for the cloud MCP surface (without deploying):
// real HTTP server -> service.mcpHttp -> relay frames -> fake desktop host.
const fs = require('fs');
const http = require('http');
const path = require('path');
const crypto = require('crypto');
const { createService } = require('../cloudbase/functions/yanbanAuth/lib/service');
const { detectMcpRequest } = require('../cloudbase/functions/yanbanAuth/lib/http_path');
const { createMemoryStore, createFakeMailer } = require('../cloudbase/functions/yanbanAuth/test/helpers');
const hasher = require('../cloudbase/functions/yanbanAuth/lib/hasher');

const LINK_KEY = 'local-e2e-' + crypto.randomBytes(24).toString('hex');
const ROUTE_HASH = crypto.createHash('sha256').update(LINK_KEY).digest('hex');
const BOX = crypto.randomBytes(16).toString('hex');
const checks = [];
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
function record(name, ok, detail) {
  checks.push({ name, ok: Boolean(ok), detail: detail === undefined ? null : detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name);
}

(async () => {
  const store = createMemoryStore();
  const service = createService({
    store, hasher, mailer: createFakeMailer(), publicBaseUrl: 'https://example.test',
    mcpCallWaitMs: 1500, mcpPairWaitMs: 1500
  });
  const server = http.createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1');
    const query = Object.fromEntries(url.searchParams.entries());
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', async () => {
      // Simulate CloudBase HTTP: only the path reaches the function (query stripped).
      const detected = detectMcpRequest({ httpMethod: req.method, path: url.pathname, headers: req.headers });
      if (!detected.isMcp) { res.writeHead(404); res.end('not mcp'); return; }
      if (req.method !== 'POST') {
        const out = await service.mcpHttp({ method: req.method, token: detected.token, query: detected.query });
        res.writeHead(out.statusCode, out.headers); res.end(out.body); return;
      }
      const raw = Buffer.concat(chunks).toString('utf8');
      let body = null; let parseError = false;
      try { body = raw ? JSON.parse(raw) : null; } catch (error) { parseError = true; }
      const out = await service.mcpHttp({ method: req.method, token: detected.token, query: detected.query, body, parseError });
      res.writeHead(out.statusCode, out.headers); res.end(out.body);
    });
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  const base = 'http://127.0.0.1:' + server.address().port + '/yanbanMcp/mcp/' + LINK_KEY;
  const call = async (method, body) => {
    const response = await fetch(base, { method, headers: { 'content-type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await response.text();
    return { status: response.status, headers: Object.fromEntries(response.headers.entries()), json: text ? JSON.parse(text) : null };
  };
  const host = setInterval(async () => {
    const docs = await store.relayPoll(BOX, 'h', Date.now());
    for (const doc of docs) {
      if (!String(doc.sid || '').startsWith('mcp')) continue;
      await store.relayAck(BOX, [doc._id]);
      const payload = JSON.parse(Buffer.from(doc.data, 'base64').toString('utf8'));
      const send = async (result) => store.relayPut({
        kind: 'frame', box: BOX, from: 'h', sid: doc.sid, seq: 1,
        data: Buffer.from(JSON.stringify({ req_id: payload.req_id, result }), 'utf8').toString('base64'),
        created_at_ms: Date.now(), expire_at_ms: Date.now() + 600000, acked: false
      });
      if (payload.name === 'pair') {
        setTimeout(async () => {
          await service.handle({ action: 'mcp_route_bind', route_hash: ROUTE_HASH, box: BOX, assistant: payload.arguments.assistant }, {});
          await send({ key: [1, 2, 3], assistant: payload.arguments.assistant, since_ms: Date.now(), active: true });
        }, 60);
      } else {
        await send({ ok: true, tool: payload.name, args: payload.arguments });
      }
    }
  }, 30);

  try {
    const notRegistered = await call('POST', { jsonrpc: '2.0', id: 1, method: 'ping' });
    record('未注册路由 401 JSON-RPC', notRegistered.status === 401 && notRegistered.json.error.code === -32001, { status: notRegistered.status });
    await service.handle({ action: 'mcp_route_register', route_hash: ROUTE_HASH, box: BOX, expires: Date.now() + 120000 }, {});
    const get = await call('GET');
    record('GET 返回 405', get.status === 405, { status: get.status });
    const init = await call('POST', { jsonrpc: '2.0', id: 2, method: 'initialize', params: { protocolVersion: '2025-11-25' } });
    record('initialize 协商版本并返回 Mcp-Session-Id', init.status === 200 && init.headers['mcp-session-id'] && init.json.result.protocolVersion === '2025-11-25' && init.json.result.serverInfo.version === '1.3.10', { status: init.status, session: Boolean(init.headers['mcp-session-id']) });
    const note = await call('POST', { jsonrpc: '2.0', method: 'notifications/initialized' });
    record('notifications/initialized 返回 202 空体', note.status === 202, { status: note.status });
    const list = await call('POST', { jsonrpc: '2.0', id: 3, method: 'tools/list' });
    record('tools/list 返回 9 个工具', list.status === 200 && list.json.result.tools.length === 9 && list.json.result.tools[0].name === 'pair', { count: list.json.result.tools.length });
    const blocked = await call('POST', { jsonrpc: '2.0', id: 4, method: 'tools/call', params: { name: 'status', arguments: {} } });
    record('pair 前非 pair 工具被拦截', blocked.status === 200 && blocked.json.result.isError === true, { isError: blocked.json.result.isError });
    const pair = await call('POST', { jsonrpc: '2.0', id: 5, method: 'tools/call', params: { name: 'pair', arguments: { code: '12345678', assistant: 'Dot', confirm: true } } });
    record('pair 经信箱转发桌面并完成绑定', pair.status === 200 && pair.json.result.isError === false && JSON.parse(pair.json.result.content[0].text).assistant === 'Dot', { isError: pair.json.result.isError });
    const status = await call('POST', { jsonrpc: '2.0', id: 6, method: 'tools/call', params: { name: 'status', arguments: { from: 'local-e2e' } } });
    record('绑定后 status 真转发执行', status.status === 200 && status.json.result.isError === false && JSON.parse(status.json.result.content[0].text).tool === 'status', { isError: status.json.result.isError });
    const wrong = await call('POST', { jsonrpc: '2.0', id: 7, method: 'tools/call', params: { name: 'unknown_tool', arguments: {} } });
    record('未知工具返回 isError', wrong.json.result.isError === true, { isError: wrong.json.result.isError });
    await service.handle({ action: 'mcp_route_revoke', route_hash: ROUTE_HASH, box: BOX }, {});
    const afterRevoke = await call('POST', { jsonrpc: '2.0', id: 8, method: 'ping' });
    record('撤销后旧 URL 立即 401', afterRevoke.status === 401, { status: afterRevoke.status });
  } finally {
    clearInterval(host);
    server.close();
  }
  const out = { ok: checks.every((c) => c.ok), credential: '<masked>', url_format: '<base>/yanbanMcp/mcp/<token>', checks, finished_at: new Date().toISOString() };
  fs.mkdirSync(path.join(__dirname, '..', 'verify140c'), { recursive: true });
  fs.writeFileSync(path.join(__dirname, '..', 'verify140c', 'mcp-local-e2e.json'), JSON.stringify(out, null, 2) + '\n', 'utf8');
  process.exit(out.ok ? 0 : 1);
})().catch((error) => { console.error(error); process.exit(1); });
