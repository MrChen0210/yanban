'use strict';
// CloudBase HTTP (Web) function entry for remote MCP. Pure Node http server,
// no third-party dependencies; scf_bootstrap starts it on port 9000.
const http = require('http');
const https = require('https');

const DEFAULT_AUTH_URL = 'https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth';
const FORWARD_TIMEOUT_MS = 55000;
const MAX_BODY_BYTES = 4 * 1024 * 1024;

function jsonRpcError(id, code, message) {
  return { jsonrpc: '2.0', id: id === undefined ? null : id, error: { code, message } };
}

function decodeSafe(value) {
  try { return decodeURIComponent(value); } catch (error) { return value; }
}

function extractToken(pathname) {
  if (typeof pathname !== 'string') return '';
  const clean = pathname.split('?')[0].split('#')[0].trim();
  if (!clean) return '';
  const withMcp = /(?:^|\/)mcp\/([^/]+)\/?$/i.exec(clean);
  if (withMcp) return decodeSafe(withMcp[1]);
  if (/(?:^|\/)mcp\/?$/i.test(clean)) return '';
  const segments = clean.split('/').filter(Boolean);
  if (segments.length === 1) {
    const only = segments[0].toLowerCase();
    if (only === 'mcp' || only === 'yanbanmcp') return '';
    return decodeSafe(segments[0]);
  }
  if (segments.length === 2 && segments[0].toLowerCase() === 'yanbanmcp') {
    if (segments[1].toLowerCase() === 'mcp') return '';
    return decodeSafe(segments[1]);
  }
  return '';
}

function parseAuthEnvelope(text) {
  let value;
  try { value = JSON.parse(String(text || '')); } catch (error) { return null; }
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  let data = null;
  if (value.ok === true && value.data && typeof value.data === 'object') {
    data = value.data;
  } else if (Number.isInteger(value.status) && typeof value.body === 'string') {
    data = value;
  } else if (value.ok === false && value.error && typeof value.error === 'object') {
    // yanbanAuth 业务错误信封：透传真因，不再笼统报上游无效。
    const message = String(value.error.message || value.error.code || '远程 MCP 上游处理失败');
    return { status: 502, body: JSON.stringify(jsonRpcError(null, -32603, message)) };
  } else if (typeof value.errorMessage === 'string' || typeof value.errorCode === 'string') {
    // 平台层错误（如函数超时被杀）：透传平台消息便于定位。
    const message = String(value.errorMessage || value.errorCode || '远程 MCP 上游处理失败');
    return { status: 502, body: JSON.stringify(jsonRpcError(null, -32603, '远程 MCP 上游失败：' + message)) };
  }
  if (!data) return null;
  const status = Number.isInteger(data.status) ? data.status
    : (Number.isInteger(data.statusCode) ? data.statusCode : null);
  if (status === null || status < 100 || status > 599) return null;
  let body;
  if (typeof data.body === 'string') body = data.body;
  else if (data.body === null || data.body === undefined) body = '';
  else body = JSON.stringify(data.body);
  return { status, body };
}

function postJson(targetUrl, payload, timeoutMs) {
  return new Promise((resolve, reject) => {
    let target;
    try { target = new URL(targetUrl); } catch (error) { reject(error); return; }
    const transport = target.protocol === 'http:' ? http : https;
    const body = Buffer.from(JSON.stringify(payload), 'utf8');
    let timer = null;
    let timedOut = false;
    const req = transport.request({
      protocol: target.protocol,
      hostname: target.hostname,
      port: target.port || (target.protocol === 'http:' ? 80 : 443),
      path: target.pathname + target.search,
      method: 'POST',
      headers: {
        'content-type': 'application/json; charset=utf-8',
        'content-length': body.length
      }
    }, (res) => {
      const chunks = [];
      res.on('data', (chunk) => chunks.push(chunk));
      res.on('end', () => {
        if (timer) clearTimeout(timer);
        resolve({ statusCode: res.statusCode || 0, body: Buffer.concat(chunks).toString('utf8') });
      });
    });
    timer = setTimeout(() => {
      timedOut = true;
      req.destroy(new Error('upstream timeout'));
    }, timeoutMs);
    req.on('error', (error) => {
      if (timer) clearTimeout(timer);
      if (timedOut) reject(Object.assign(new Error('upstream timeout'), { timeout: true }));
      else reject(error);
    });
    req.end(body);
  });
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    let failed = false;
    req.on('data', (chunk) => {
      if (failed) return;
      size += chunk.length;
      if (size > MAX_BODY_BYTES) {
        failed = true;
        reject(Object.assign(new Error('payload too large'), { tooLarge: true }));
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => { if (!failed) resolve(Buffer.concat(chunks).toString('utf8')); });
    req.on('error', (error) => { if (!failed) reject(error); });
  });
}

function resolveOptions(options) {
  const opts = options || {};
  const envTimeout = Number(process.env.YANBAN_MCP_FORWARD_TIMEOUT_MS);
  const timeoutMs = Number(opts.forwardTimeoutMs) > 0 ? Number(opts.forwardTimeoutMs)
    : (Number.isFinite(envTimeout) && envTimeout > 0 ? envTimeout : FORWARD_TIMEOUT_MS);
  return {
    authUrl: opts.authUrl || process.env.YANBAN_AUTH_URL || DEFAULT_AUTH_URL,
    forwardTimeoutMs: timeoutMs
  };
}

async function handleRequest(req, res, options) {
  const { authUrl, forwardTimeoutMs } = resolveOptions(options);
  const send = (status, body, extraHeaders) => {
    const payload = Buffer.from(body === null || body === undefined ? '' : String(body), 'utf8');
    res.writeHead(status, {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'no-store',
      'content-length': payload.length,
      ...(extraHeaders || {})
    });
    res.end(req.method === 'HEAD' ? undefined : payload);
  };
  let url;
  try { url = new URL(req.url || '/', 'http://localhost'); } catch (error) { url = new URL('http://localhost/'); }
  const method = String(req.method || 'GET').toUpperCase();
  if (method !== 'POST') {
    send(405, JSON.stringify(jsonRpcError(null, -32000, 'Method not allowed')), { allow: 'POST' });
    return;
  }
  const token = extractToken(url.pathname);
  if (!token) {
    send(401, JSON.stringify(jsonRpcError(null, -32001, '缺少远程 MCP 连接令牌')));
    return;
  }
  let rpc;
  try {
    rpc = await readBody(req);
  } catch (error) {
    if (error && error.tooLarge) {
      send(413, JSON.stringify(jsonRpcError(null, -32600, 'Request body too large')));
    } else {
      send(400, JSON.stringify(jsonRpcError(null, -32700, 'Parse error')));
    }
    return;
  }
  let upstream;
  try {
    upstream = await postJson(authUrl, {
      action: 'mcp_http',
      token,
      rpc,
      http_method: method
    }, forwardTimeoutMs);
  } catch (error) {
    const message = error && error.timeout ? '远程 MCP 上游服务超时' : '远程 MCP 上游服务不可用';
    send(502, JSON.stringify(jsonRpcError(null, -32603, message)));
    return;
  }
  const envelope = parseAuthEnvelope(upstream.body);
  if (!envelope) {
    send(502, JSON.stringify(jsonRpcError(null, -32603, '远程 MCP 上游返回无效')));
    return;
  }
  send(envelope.status, envelope.body);
}

function createServer(options) {
  return http.createServer((req, res) => {
    handleRequest(req, res, options).catch((error) => {
      try {
        const body = JSON.stringify(jsonRpcError(null, -32603, '远程 MCP 网关内部错误'));
        res.writeHead(500, {
          'content-type': 'application/json; charset=utf-8',
          'content-length': Buffer.byteLength(body)
        });
        res.end(body);
      } catch (inner) { /* ignore */ }
    });
  });
}

function start() {
  const port = Number(process.env.PORT) || 9000;
  const server = createServer({});
  server.listen(port, '0.0.0.0', () => {
    console.log('yanbanMcp listening on ' + port);
  });
  return server;
}

if (require.main === module) start();

module.exports = {
  DEFAULT_AUTH_URL,
  FORWARD_TIMEOUT_MS,
  extractToken,
  parseAuthEnvelope,
  createServer,
  start
};
