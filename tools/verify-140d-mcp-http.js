'use strict';
// Local verification for TASK140D: run yanbanMcp HTTP server against a mock
// yanbanAuth event upstream; verify path extraction, 405/401, and exact
// status/body passthrough.
const fs = require('fs');
const http = require('http');
const path = require('path');
const { createServer } = require('../cloudbase/functions/yanbanMcp/index');

const OUT = path.join(__dirname, '..', 'verify140d');
const checks = [];
function record(name, ok, detail) {
  checks.push({ name, ok: Boolean(ok), detail: detail === undefined ? null : detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name);
}
const listen = (server) => new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server.address().port)));
const stop = (server) => new Promise((resolve) => {
  if (typeof server.closeAllConnections === 'function') server.closeAllConnections();
  server.close(() => resolve());
});
function request(port, method, reqPath, body) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : Buffer.from(body, 'utf8');
    const req = http.request({
      hostname: '127.0.0.1', port, path: reqPath, method,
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

(async () => {
  const seen = [];
  const rawReply = '{"jsonrpc":"2.0","id":42,"result":{"ok":true} }\n';
  const upstream = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (chunk) => chunks.push(chunk));
    req.on('end', () => {
      let parsed = null;
      try { parsed = JSON.parse(Buffer.concat(chunks).toString('utf8')); } catch (error) { parsed = null; }
      seen.push(parsed);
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
        send(200, { ok: true, data: { status: 401, body: JSON.stringify({ jsonrpc: '2.0', id: null, error: { code: -32001, message: '未注册' } }) } });
        return;
      }
      if (parsed.token === 'tok-202') {
        send(200, { ok: true, data: { status: 202, body: '' } });
        return;
      }
      if (parsed.token === 'tok-raw') {
        send(200, { ok: true, data: { status: 200, body: rawReply } });
        return;
      }
      send(500, { ok: false, error: { code: 'INTERNAL', message: 'boom' } });
    });
  });
  const upstreamPort = await listen(upstream);
  const mcp = createServer({ authUrl: 'http://127.0.0.1:' + upstreamPort + '/yanbanAuth', forwardTimeoutMs: 120 });
  const port = await listen(mcp);
  try {
    const rawBody = '{"jsonrpc":"2.0", "id": 42, "method":"ping"}';
    const okRes = await request(port, 'POST', '/yanbanMcp/mcp/tok-raw', rawBody);
    record('POST /yanbanMcp/mcp/<token> 转发：status/body 原样', okRes.status === 200 && okRes.text === rawReply, { status: okRes.status });
    record('转发载荷含 action=mcp_http/token/rpc 原样/http_method', seen.length === 1 && seen[0].action === 'mcp_http' && seen[0].token === 'tok-raw' && seen[0].rpc === rawBody && seen[0].http_method === 'POST', seen[0]);
    const slashRes = await request(port, 'POST', '/mcp/tok-401', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    record('转发保留上游 401 信封', slashRes.status === 401 && JSON.parse(slashRes.text).error.code === -32001, { status: slashRes.status });
    const bareRes = await request(port, 'POST', '/tok-202', '{"jsonrpc":"2.0","method":"notifications/initialized"}');
    record('裸 /<token> 容忍且保留 202 空体', bareRes.status === 202 && bareRes.text === '', { status: bareRes.status });
    const getRes = await request(port, 'GET', '/mcp/tok-raw');
    record('GET 返回 405 JSON-RPC', getRes.status === 405 && JSON.parse(getRes.text).error.code === -32000 && getRes.headers.allow === 'POST', { status: getRes.status });
    const noToken = await request(port, 'POST', '/yanbanMcp/mcp/', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    record('无 token 返回 401 JSON-RPC', noToken.status === 401 && JSON.parse(noToken.text).error.code === -32001, { status: noToken.status });
    const failRes = await request(port, 'POST', '/mcp/tok-fail', '{"jsonrpc":"2.0","id":1,"method":"ping"}');
    record('上游错误返回 -32603', failRes.status === 502 && JSON.parse(failRes.text).error.code === -32603, { status: failRes.status });
  } finally {
    await stop(mcp);
    await stop(upstream);
  }
  const out = {
    ok: checks.every((c) => c.ok),
    url_format: '<origin>/yanbanMcp/mcp/<token>',
    checks,
    finished_at: new Date().toISOString()
  };
  fs.mkdirSync(OUT, { recursive: true });
  fs.writeFileSync(path.join(OUT, 'mcp-http-e2e.json'), JSON.stringify(out, null, 2) + '\n', 'utf8');
  console.log('checks ' + checks.filter((c) => c.ok).length + '/' + checks.length);
  process.exit(out.ok ? 0 : 1);
})().catch((error) => { console.error(error); process.exit(1); });
