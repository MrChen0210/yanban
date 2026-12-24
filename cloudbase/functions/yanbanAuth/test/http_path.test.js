'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { detectMcpRequest, extractMcpPath } = require('../lib/http_path');

const TOKEN = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN_012345';
const URL_PATH = '/yanbanAuth/mcp/' + TOKEN;

test('MCP 路径提取：event.path / rawPath / requestContext.path / requestContext.http.path', () => {
  const variants = [
    { path: URL_PATH },
    { rawPath: URL_PATH },
    { requestContext: { path: URL_PATH } },
    { requestContext: { http: { path: URL_PATH } } },
    { path: URL_PATH + '/' },
    { path: URL_PATH + '?unused=1' }
  ];
  for (const event of variants) {
    const hit = detectMcpRequest(event);
    assert.equal(hit.isMcp, true, JSON.stringify(event));
    assert.equal(hit.token, TOKEN, JSON.stringify(event));
    assert.equal(hit.source, 'path');
  }
});

test('MCP 路径提取：headers 原始 URL/路径相关头（大小写不敏感）', () => {
  const variants = [
    { headers: { 'x-original-url': 'https://example.test' + URL_PATH } },
    { headers: { 'X-Original-URL': 'https://example.test' + URL_PATH + '?x=1' } },
    { headers: { 'x-rewrite-url': '/yanbanAuth/mcp/' + TOKEN } },
    { headers: { 'x-forwarded-uri': 'https://example.test' + URL_PATH } },
    { headers: { 'x-forwarded-path': URL_PATH } },
    { headers: { 'X-Envoy-Original-Path': URL_PATH } },
    { headers: { 'x-custom-request-path': URL_PATH } }
  ];
  for (const event of variants) {
    const hit = detectMcpRequest(event);
    assert.equal(hit.isMcp, true, JSON.stringify(event));
    assert.equal(hit.token, TOKEN, JSON.stringify(event));
  }
});

test('MCP 路径提取：不扫描鉴权头、不把 query/body 里的 mcp 当路径', () => {
  const ignored = [
    { headers: { authorization: 'Bearer /mcp/' + TOKEN } },
    { headers: { cookie: 'x=/mcp/' + TOKEN } },
    { headers: { 'x-api-token': '/mcp/' + TOKEN } },
    { headers: { referer: 'https://example.test/mcp/' + TOKEN } },
    { path: '/yanbanAuth/foo/mcpbar/' + TOKEN },
    { body: { path: URL_PATH } }
  ];
  for (const event of ignored) {
    const hit = detectMcpRequest(event);
    assert.equal(hit.isMcp, false, JSON.stringify(event));
  }
  assert.equal(extractMcpPath('/yanbanAuth/mcpfoo'), null);
  assert.deepEqual(extractMcpPath('/yanbanAuth/mcp'), { matched: true, token: '' });
  assert.equal(detectMcpRequest({ path: '/yanbanAuth/mcp' }).isMcp, true);
  assert.equal(detectMcpRequest({ path: '/yanbanAuth/mcp' }).token, '');
});

test('MCP 路径提取：percent 编码 token 与路径优先于 query', () => {
  const encoded = '%61' + TOKEN.slice(1);
  const hit = detectMcpRequest({ path: '/yanbanAuth/mcp/' + encoded, queryStringParameters: { mcp: '1', t: 'other' } });
  assert.equal(hit.isMcp, true);
  assert.equal(hit.source, 'path');
  assert.equal(hit.token, TOKEN);
});

test('MCP query 兼容：?mcp=1&t=<token> 仍可触发', () => {
  const hit = detectMcpRequest({ httpMethod: 'POST', queryStringParameters: { mcp: '1', t: TOKEN } });
  assert.equal(hit.isMcp, true);
  assert.equal(hit.token, TOKEN);
  assert.equal(hit.source, 'query');
  const missing = detectMcpRequest({ query: { mcp: '1' } });
  assert.equal(missing.isMcp, true);
  assert.equal(missing.token, '');
  const plain = detectMcpRequest({ path: '/yanbanAuth', queryStringParameters: { action: 'relay_ping' } });
  assert.equal(plain.isMcp, false);
});
