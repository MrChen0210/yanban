'use strict';
// CloudBase HTTP (Web) function entry for remote MCP. Pure Node http server,
// no third-party dependencies; scf_bootstrap starts it on port 9000.
const http = require('http');
const https = require('https');
const crypto = require('crypto');

// 2026-12-26 Dot(ChatGPT 云端)接入修复：
// - 此前网关只回 status/body，initialize 的 Mcp-Session-Id 头在转发信封里丢失，
//   严格客户端可能判定初始化失败；现在网关补发会话头与协议版本头。
// - 补 CORS 预检(OPTIONS)、OAuth 发现端点(诚实声明无 OAuth、走专属 URL 令牌)、
//   Authorization: Bearer / ?t= 两种备用令牌位置，供不能用路径令牌的客户端接入。
// - tools/list 注入 annotations + securitySchemes(noauth)，ChatGPT 连接器据此
//   区分只读/写入工具，不再把全部工具当写入动作拦截确认。
const READ_ONLY_TOOLS = new Set([
  'status', 'list_windows', 'read_result', 'wait_complete',
  'collab_message_list', 'collab_status', 'list_actions'
]);
const CORS_HEADERS = {
  'access-control-allow-origin': '*',
  'access-control-allow-methods': 'POST, GET, OPTIONS',
  'access-control-allow-headers':
    'content-type, accept, authorization, mcp-session-id, mcp-protocol-version, last-event-id',
  'access-control-expose-headers': 'mcp-session-id, mcp-protocol-version',
  'access-control-max-age': '86400'
};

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

function requestOrigin(req) {
  const host = String((req.headers && (req.headers['x-forwarded-host'] || req.headers.host)) || '').trim();
  if (!host) return '';
  const proto = String((req.headers && req.headers['x-forwarded-proto']) || 'https').split(',')[0].trim() || 'https';
  return proto + '://' + host;
}

function discoveryDocument(req, kind) {
  const origin = requestOrigin(req);
  if (kind === 'oauth-authorization-server' || kind === 'openid-configuration') {
    // 研伴不提供 OAuth 授权服务器：专属 URL 令牌即凭据，连接器选 No authentication。
    // 诚实回空端点清单，避免客户端误入不存在的 OAuth 流程后报 403/失败。
    return {
      issuer: origin + '/yanbanMcp',
      response_types_supported: [],
      grant_types_supported: [],
      code_challenge_methods_supported: ['S256'],
      token_endpoint_auth_methods_supported: ['none']
    };
  }
  return {
    resource: origin + '/yanbanMcp/mcp',
    authorization_servers: [],
    bearer_methods_supported: ['header'],
    scopes_supported: [],
    resource_documentation: origin + '/yanbanMcp/.well-known/oauth-protected-resource'
  };
}

function decorateEnvelope(envelope, rpcText) {
  // 返回 { body, headers }：补会话/协议头，tools/list 注入注解，initialize 补 instructions。
  const headers = {};
  let rpc = null;
  try { rpc = JSON.parse(String(rpcText || '')); } catch (error) { rpc = null; }
  const rpcMethod = rpc && typeof rpc.method === 'string' ? rpc.method : '';
  if (envelope.status !== 200 || !rpcMethod) return { body: envelope.body, headers };
  let payload = null;
  try { payload = JSON.parse(String(envelope.body || '')); } catch (error) { payload = null; }
  if (!payload || !payload.result || typeof payload.result !== 'object') {
    return { body: envelope.body, headers };
  }
  if (rpcMethod === 'initialize') {
    headers['mcp-session-id'] = crypto.randomBytes(16).toString('hex');
    if (payload.result.protocolVersion) {
      headers['mcp-protocol-version'] = String(payload.result.protocolVersion);
    }
    if (!payload.result.instructions) {
      payload.result.instructions =
        '研伴远程 MCP：先调用 pair（assistant 填助理名称、confirm=true），等用户在研伴界面点「允许连接」后再调用一次 pair 完成配对；配对后可用状态、窗口派发、小房间与共享记忆工具。';
    }
    return { body: JSON.stringify(payload), headers };
  }
  if (rpcMethod === 'tools/list' && Array.isArray(payload.result.tools)) {
    for (const tool of payload.result.tools) {
      if (!tool || typeof tool !== 'object') continue;
      const readOnly = READ_ONLY_TOOLS.has(tool.name);
      tool.annotations = {
        readOnlyHint: readOnly,
        destructiveHint: false,
        idempotentHint: readOnly,
        openWorldHint: false,
        ...(tool.annotations || {})
      };
      if (!tool.securitySchemes) tool.securitySchemes = [{ type: 'noauth' }];
    }
    return { body: JSON.stringify(payload), headers };
  }
  return { body: envelope.body, headers };
}

async function handleRequest(req, res, options) {
  const { authUrl, forwardTimeoutMs } = resolveOptions(options);
  const send = (status, body, extraHeaders) => {
    const payload = Buffer.from(body === null || body === undefined ? '' : String(body), 'utf8');
    res.writeHead(status, {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'no-store',
      'content-length': payload.length,
      ...CORS_HEADERS,
      ...(extraHeaders || {})
    });
    res.end(req.method === 'HEAD' ? undefined : payload);
  };
  let url;
  try { url = new URL(req.url || '/', 'http://localhost'); } catch (error) { url = new URL('http://localhost/'); }
  const method = String(req.method || 'GET').toUpperCase();
  if (method === 'OPTIONS') {
    send(204, '', { allow: 'POST, GET, OPTIONS' });
    return;
  }
  const wellKnown = /(?:^|\/)\.well-known\/(oauth-protected-resource|oauth-authorization-server|openid-configuration)(?:\/|$)/i
    .exec(url.pathname);
  if (wellKnown && (method === 'GET' || method === 'HEAD')) {
    send(200, JSON.stringify(discoveryDocument(req, wellKnown[1].toLowerCase())));
    return;
  }
  if (method !== 'POST') {
    // Streamable HTTP：不提供 GET SSE 流时按规范回 405，客户端应改走 POST。
    send(405, JSON.stringify(jsonRpcError(null, -32000, 'Method not allowed')), { allow: 'POST, OPTIONS' });
    return;
  }
  const bearer = String((req.headers && req.headers.authorization) || '')
    .replace(/^Bearer\s+/i, '').trim();
  const token = extractToken(url.pathname) || bearer || String(url.searchParams.get('t') || '').trim();
  if (!token) {
    send(401, JSON.stringify(jsonRpcError(null, -32001, '缺少远程 MCP 连接令牌')), {
      'www-authenticate':
        'Bearer resource_metadata="' + requestOrigin(req) +
        '/yanbanMcp/.well-known/oauth-protected-resource"'
    });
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
  const decorated = decorateEnvelope(envelope, rpc);
  const extra = { ...decorated.headers };
  if (envelope.status === 401) {
    extra['www-authenticate'] =
      'Bearer resource_metadata="' + requestOrigin(req) +
      '/yanbanMcp/.well-known/oauth-protected-resource"';
  }
  send(envelope.status, decorated.body, extra);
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
  decorateEnvelope,
  discoveryDocument,
  createServer,
  start
};
