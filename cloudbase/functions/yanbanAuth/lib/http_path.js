'use strict';

const HEADER_CANDIDATES = [
  'x-original-url',
  'x-original-uri',
  'x-original-path',
  'x-rewrite-url',
  'x-rewrite-uri',
  'x-forwarded-uri',
  'x-forwarded-url',
  'x-forwarded-path',
  'x-request-uri',
  'x-envoy-original-path',
  'request-uri',
  'x-forwarded-prefix',
  'x-script-name',
  'x-path-info',
  'x-http-path',
  'x-scf-original-url',
  'x-tencent-original-url'
];

function decodeSafe(value) {
  try { return decodeURIComponent(value); } catch (error) { return value; }
}

function extractMcpPath(value) {
  if (typeof value !== 'string') return null;
  let raw = value.trim();
  if (!raw) return null;
  const hash = raw.indexOf('#');
  if (hash >= 0) raw = raw.slice(0, hash);
  const query = raw.indexOf('?');
  if (query >= 0) raw = raw.slice(0, query);
  const withToken = /(?:^|\/)mcp\/([^/\s]+)\/?$/.exec(raw);
  if (withToken) return { matched: true, token: decodeSafe(withToken[1]) };
  if (/(?:^|\/)mcp\/?$/.test(raw)) return { matched: true, token: '' };
  return null;
}

function headerValue(headers, name) {
  if (!headers || typeof headers !== 'object') return null;
  const wanted = name.toLowerCase();
  for (const key of Object.keys(headers)) {
    if (key.toLowerCase() === wanted) {
      const value = headers[key];
      return typeof value === 'string' ? value : null;
    }
  }
  return null;
}

function headerPathCandidates(headers) {
  if (!headers || typeof headers !== 'object') return [];
  const out = [];
  for (const name of HEADER_CANDIDATES) {
    const value = headerValue(headers, name);
    if (value) out.push(value);
  }
  for (const key of Object.keys(headers)) {
    const lower = key.toLowerCase();
    if (lower === 'authorization' || lower === 'cookie' || lower.includes('auth') || lower.includes('secret') || lower.includes('token')) continue;
    if (!/(url|uri|path|original|rewrite|forward|prefix|request)/.test(lower)) continue;
    if (HEADER_CANDIDATES.includes(lower)) continue;
    const value = headers[key];
    if (typeof value === 'string' && value.trim()) out.push(value);
  }
  return out;
}

function pathCandidates(event) {
  const out = [];
  const add = (value) => { if (typeof value === 'string' && value.trim()) out.push(value.trim()); };
  if (!event || typeof event !== 'object') return out;
  add(event.path);
  add(event.rawPath);
  add(event.requestPath);
  add(event.routePath);
  const ctx = event.requestContext && typeof event.requestContext === 'object' ? event.requestContext : null;
  if (ctx) {
    add(ctx.path);
    add(ctx.rawPath);
    if (ctx.http && typeof ctx.http === 'object') {
      add(ctx.http.path);
      add(ctx.http.rawPath);
    }
  }
  for (const value of headerPathCandidates(event.headers)) out.push(value);
  return out;
}

function detectMcpRequest(event) {
  const query = (event && (event.queryStringParameters || event.query)) || {};
  for (const candidate of pathCandidates(event)) {
    const hit = extractMcpPath(candidate);
    if (hit) return { isMcp: true, token: hit.token || String(query.t || '').trim(), query, source: 'path' };
  }
  if (String(query.mcp || '') === '1') {
    return { isMcp: true, token: String(query.t || '').trim(), query, source: 'query' };
  }
  return { isMcp: false, token: '', query, source: '' };
}

module.exports = { detectMcpRequest, extractMcpPath, pathCandidates, HEADER_CANDIDATES };
