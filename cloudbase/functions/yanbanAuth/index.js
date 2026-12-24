'use strict';
// CloudBase entry: the same function serves the desktop HTTP trigger and the
// WeChat mini-program `wx.cloud.callFunction` confirmation.
const cloud = require('@cloudbase/node-sdk');
const { createService } = require('./lib/service');
const { createCloudStore } = require('./lib/cloud_store');
const { createMailer } = require('./lib/mailer');
const { detectMcpRequest } = require('./lib/http_path');
const hasher = require('./lib/hasher');

const app = cloud.init({ env: cloud.SYMBOL_CURRENT_ENV });

let service = null;
function getService() {
  if (!service) {
    service = createService({
      store: createCloudStore(app.database(), app),
      hasher,
      mailer: createMailer(process.env),
      publicBaseUrl: process.env.PUBLIC_BASE_URL || ''
    });
  }
  return service;
}

function parseHttpEvent(event) {
  const method = String(event.httpMethod || 'POST').toUpperCase();
  const query = event.queryStringParameters || event.query || {};
  let body = event.body;
  if (event.isBase64Encoded && typeof body === 'string') {
    try { body = Buffer.from(body, 'base64').toString('utf8'); } catch (error) { body = ''; }
  }
  if (typeof body === 'string') {
    try { body = JSON.parse(body); } catch (error) { body = {}; }
  }
  if (!body || typeof body !== 'object') body = {};
  return {
    ...event,
    ...body,
    httpMethod: method,
    action: body.action || query.action || '',
    token: body.token || query.token || ''
  };
}

function shapeHttp(result) {
  const data = result && result.ok ? result.data : null;
  if (data && data.html) {
    return { statusCode: 200, headers: { 'content-type': 'text/html; charset=utf-8' }, body: data.html };
  }
  return {
    statusCode: result && result.ok ? 200 : 400,
    headers: { 'content-type': 'application/json; charset=utf-8' },
    body: JSON.stringify(result)
  };
}

function parsedMcpBody(event) {
  let raw = event.body;
  if (event.isBase64Encoded && typeof raw === 'string') {
    try { raw = Buffer.from(raw, 'base64').toString('utf8'); } catch (error) { raw = ''; }
  }
  if (raw && typeof raw === 'object') return { body: raw, parseError: false };
  if (typeof raw !== 'string' || !raw.trim()) return { body: null, parseError: false };
  try { return { body: JSON.parse(raw), parseError: false }; } catch (error) { return { body: null, parseError: true }; }
}

exports.main = async (event, context) => {
  const isHttp = Boolean(event && (event.httpMethod || event.requestContext));
  if (isHttp) {
    const mcpRequest = detectMcpRequest(event);
    if (mcpRequest.isMcp) {
      const method = String(event.httpMethod || 'POST').toUpperCase();
      const parsed = method === 'POST' ? parsedMcpBody(event) : { body: null, parseError: false };
      return getService().mcpHttp({
        method,
        query: mcpRequest.query,
        token: mcpRequest.token,
        body: parsed.body,
        parseError: parsed.parseError
      });
    }
  }
  const payload = isHttp ? parseHttpEvent(event) : event;
  let wxContext = {};
  try { wxContext = (cloud.getWXContext ? cloud.getWXContext() : {}) || {}; } catch (error) { wxContext = {}; }
  const result = await getService().handle(payload, wxContext);
  if (isHttp) return shapeHttp(result);
  return result;
};
