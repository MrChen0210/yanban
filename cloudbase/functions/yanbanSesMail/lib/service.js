'use strict';
// Core business logic for yanbanSesMail: token auth (SHA-256 hash only on server),
// SES inbound webhook (multipart/form-data, sessionId idempotency) and inbox JSON API.

const crypto = require('crypto');
const { parseMultipart, parseRawEml } = require('./multipart');
const { createMailer, SesError } = require('./ses');

const COLLECTION = 'yanban_ses_mails';
const MAX_TEXT = 64000;
const MAX_HTML = 120000;

function sha256Hex(s) { return crypto.createHash('sha256').update(String(s), 'utf8').digest('hex'); }

function headerValue(headers, name) {
  if (!headers || typeof headers !== 'object') return '';
  const want = name.toLowerCase();
  for (const k of Object.keys(headers)) {
    if (k.toLowerCase() === want) return String(headers[k] || '');
  }
  return '';
}

function queryOf(event) { return (event && (event.queryStringParameters || event.query)) || {}; }

function safeEqualHex(a, b) {
  if (!a || !b || a.length !== b.length) return false;
  try { return crypto.timingSafeEqual(Buffer.from(a, 'hex'), Buffer.from(b, 'hex')); } catch (e) { return false; }
}

function docData(res) {
  const d = res && res.data;
  return Array.isArray(d) ? (d[0] || null) : (d || null);
}

function jsonResp(statusCode, obj) {
  return {
    statusCode,
    headers: { 'content-type': 'application/json; charset=utf-8' },
    body: JSON.stringify(obj)
  };
}

function okResp(obj) { return jsonResp(200, { ok: true, ...obj }); }
function errResp(statusCode, code, message) { return jsonResp(statusCode, { ok: false, error: { code, message } }); }

function deriveBaseUrl(event, env) {
  if (env.PUBLIC_CALLBACK_BASE) return String(env.PUBLIC_CALLBACK_BASE).replace(/\/+$/, '');
  const host = headerValue(event.headers, 'x-forwarded-host') || headerValue(event.headers, 'host');
  const rawPath = event.path || event.rawPath || (event.requestContext && event.requestContext.path) || '';
  const cleanPath = String(rawPath || '/yanbanSesMail').split('?')[0];
  if (host) {
    const proto = headerValue(event.headers, 'x-forwarded-proto') || 'https';
    return proto + '://' + host + cleanPath;
  }
  return 'https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanSesMail';
}

function safeJsonParse(v) {
  if (!v) return null;
  if (typeof v === 'object') return v;
  try { return JSON.parse(String(v)); } catch (e) { return null; }
}

function isCollectionMissing(err) {
  const s = String((err && (err.code || '') + ' ' + err.message) || '');
  return /COLLECTION_NOT_EXIST|ResourceNotFound|collection.*not.*exist|DbErr.*Table.*Not/i.test(s);
}

function createSesMailService({ db, env, fetchImpl }) {
  const cfg = env || process.env;
  const mailer = createMailer(cfg, fetchImpl);
  const expectedHash = cfg.MAIL_ACCESS_TOKEN_SHA256
    ? String(cfg.MAIL_ACCESS_TOKEN_SHA256).trim().toLowerCase().replace(/[-\s]/g, '')
    : (cfg.MAIL_ACCESS_TOKEN ? sha256Hex(String(cfg.MAIL_ACCESS_TOKEN)) : '');

  function verifyToken(token) {
    if (!expectedHash || !token) return false;
    return safeEqualHex(sha256Hex(String(token).trim()), expectedHash);
  }

  async function handleInbound(event, query, isWrapped) {
    const inboundMode = String(cfg.MODE || '') === 'inbound';
    const method = String(event.httpMethod || event.http_method || 'POST').toUpperCase();
    if (method === 'GET') return jsonResp(200, { code: 0, ok: true, status: 'ready' });

    if (!inboundMode) {
      const key = String((query && (query.key || query.k)) || headerValue(event.headers, 'x-mail-key') || '').trim();
      if (!expectedHash || !verifyToken(key)) return jsonResp(403, { code: 403, message: 'invalid inbound key' });
    }

    let fields = {};
    let files = {};
    const contentType = headerValue(event.headers, 'content-type');

    if (!isWrapped) {
      // CloudBase HTTP gateway (function_v2) parses JSON/multipart bodies and passes ONLY fields as flat event keys.
      fields = Object.assign({}, event);
    } else {
      let rawBody;
      if (event.isBase64Encoded && typeof event.body === 'string') rawBody = Buffer.from(event.body, 'base64');
      else if (Buffer.isBuffer(event.body)) rawBody = event.body;
      else rawBody = Buffer.from(String(event.body == null ? '' : event.body), 'utf8');
      try {
        if (/multipart\/form-data/i.test(contentType)) {
          ({ fields, files } = parseMultipart(contentType, rawBody));
        } else if (/application\/json/i.test(contentType)) {
          fields = safeJsonParse(rawBody.toString('utf8')) || {};
        } else {
          fields.rawMode = '0';
          files.email = [{ filename: 'message.eml', contentType: contentType, buffer: rawBody }];
        }
      } catch (e) {
        return jsonResp(200, { code: 0, ok: true, warning: 'unparsed_body' });
      }
    }

    if (cfg.EXPECTED_APP_ID && fields.appId != null && String(fields.appId) !== String(cfg.EXPECTED_APP_ID)) {
      return jsonResp(403, { code: 403, message: 'appId mismatch' });
    }

    let from = String(fields.from || '').trim();
    let to = String(fields.to || '').trim();
    let subject = String(fields.subject || '').trim();
    let text = fields.text != null ? String(fields.text) : '';
    let html = fields.html != null ? String(fields.html) : '';

    // Handle raw eml delivered as file part, flat field, or base64 string.
    const emlBuffers = [];
    for (const f of (files.email || [])) if (f && f.buffer) emlBuffers.push(f.buffer);
    if (typeof fields.email === 'string' && fields.email && !text && !html) {
      const s = fields.email.trim();
      try { emlBuffers.push(/^[A-Za-z0-9+/=\r\n]+$/.test(s) ? Buffer.from(s, 'base64') : Buffer.from(s, 'utf8')); }
      catch (e) { emlBuffers.push(Buffer.from(s, 'utf8')); }
    } else if (fields.email && typeof fields.email === 'object') {
      const b64 = fields.email.base64 || fields.email.content || fields.email.data;
      if (b64) try { emlBuffers.push(Buffer.from(String(b64), 'base64')); } catch (e) {}
    }
    if (emlBuffers.length && (!text && !html || String(fields.rawMode) === '0')) {
      try {
        const parsed = parseRawEml(emlBuffers[0]);
        from = from || parsed.from;
        to = to || parsed.to;
        subject = subject || parsed.subject;
        text = text || parsed.text;
        html = html || parsed.html;
      } catch (e) { /* keep fields */ }
    }

    // Attachments metadata only (filenames/types/sizes); never store large binaries in DB.
    const attachments = [];
    const info = safeJsonParse(fields['attachment-info']);
    if (Array.isArray(info)) {
      for (const it of info.slice(0, 20)) {
        if (it && typeof it === 'object') {
          attachments.push({ name: String(it.name || it.filename || 'attachment').slice(0, 120), type: String(it.type || ''), size: Number(it.size) || 0 });
        }
      }
    }
    for (const list of Object.values(files)) {
      for (const f of list) {
        if (attachments.length < 20 && !(emlBuffers.length === 1 && f === (files.email || [])[0] && String(fields.rawMode) === '0')) {
          attachments.push({ name: f.filename || 'attachment', type: f.contentType || '', size: f.buffer ? f.buffer.length : 0 });
        }
      }
    }

    const envelope = safeJsonParse(fields.envelope) || {};
    const sessionId = String(fields.sessionId || headerValue(event.headers, 'x-mailrecv-sessionid') || '').trim() ||
      'hash:' + sha256Hex(from + '|' + to + '|' + subject + '|' + text.slice(0, 500) + '|' + html.slice(0, 500)).slice(0, 40);
    const id = 'm_' + sha256Hex(expectedHash + ':' + sessionId).slice(0, 40);
    const now = Date.now();
    const doc = {
      sessionId, from, to, subject: subject || '(无主题)',
      text: text.slice(0, MAX_TEXT), html: html.slice(0, MAX_HTML),
      envelope: { from: envelope.from || '', to: Array.isArray(envelope.to) ? envelope.to : (envelope.to ? [envelope.to] : []) },
      attachments, receivedAtMs: now, read: false, tokenHash: expectedHash
    };
    try {
      // Deterministic _id makes duplicate pushes and SES retries naturally idempotent.
      await db.collection(COLLECTION).doc(id).set(doc);
    } catch (e) {
      console.error('yanbanSesMail inbox storage error:', e && e.message || e);
      return jsonResp(500, { code: 500, message: 'inbox storage failed', detail: String(e && (e.message || e.code || e)).slice(0, 300) });
    }
    return jsonResp(200, { code: 0, ok: true, id });
  }

  async function readOwnedDoc(id, ownerTokenHash) {
    const cleanId = String(id || '').trim();
    if (!cleanId || cleanId.length > 128) return null;
    let doc = null;
    try { doc = docData(await db.collection(COLLECTION).doc(cleanId).get()); } catch (e) { return null; }
    if (!doc || doc.tokenHash !== ownerTokenHash) return null;
    return { id: cleanId, doc };
  }

  async function handleApi(event, body) {
    const auth = headerValue(event.headers, 'authorization');
    const token = String((/^Bearer\s+/i.test(auth) ? auth.replace(/^Bearer\s+/i, '') : '') || body.token || body.access_token || event.access_token || '').trim();
    if (!expectedHash) return errResp(503, 'MAIL_TOKEN_NOT_CONFIGURED', '云端未配置邮箱访问令牌环境变量（MAIL_ACCESS_TOKEN 或 MAIL_ACCESS_TOKEN_SHA256）');
    if (!verifyToken(token)) return errResp(401, 'UNAUTHORIZED', '邮箱访问令牌无效或缺失');

    const action = String(body.action || '').trim();
    try {
      if (action === 'config' || action === 'check_connection') {
        let total = 0, unread = 0;
        try {
          const snap = await db.collection(COLLECTION).where({ tokenHash: expectedHash }).field({ read: true }).limit(500).get();
          const list = (snap && snap.data) || [];
          total = list.length;
          unread = list.filter((x) => !x.read).length;
        } catch (e) { if (!isCollectionMissing(e)) throw e; }
        const base = deriveBaseUrl(event, cfg);
        const sep = base.includes('?') ? '&' : '?';
        return okResp({
          configured: true,
          sesConfigured: mailer.configured(),
          from: mailer.fromAddress(),
          genericTemplateConfigured: Boolean(cfg.SES_GENERIC_TEMPLATE_ID),
          region: cfg.SES_REGION || 'ap-hongkong',
          callbackUrl: cfg.PUBLIC_INBOUND_URL || (base + sep + 'action=inbound&key=' + encodeURIComponent(token)),
          stats: { total, unread }
        });
      }

      if (action === 'send') {
        const codeArg = body.code != null ? String(body.code).trim() : '';
        const results = await mailer.send({
          to: body.to,
          code: codeArg || undefined,
          subject: body.subject || (codeArg ? '研伴邮箱验证码' : ''),
          text: body.text != null ? body.text : (body.body != null ? body.body : ''),
          html: body.html || '',
          replyTo: body.reply_to || '',
          from: body.from || '',
          templateId: body.template_id || '',
          templateData: body.template_data || null
        });
        return okResp({ accepted: true, count: results.length, results, messageId: results[0] && results[0].messageId, mode: results[0] && results[0].mode });
      }

      if (action === 'list') {
        let docs = [];
        try {
          const snap = await db.collection(COLLECTION).where({ tokenHash: expectedHash }).limit(500).get();
          docs = (snap && snap.data) || [];
        } catch (e) { if (!isCollectionMissing(e)) throw e; }
        const unreadOnly = body.unread_only === true || body.unread_only === 'true';
        const kw = String(body.keyword || body.query || '').trim().toLowerCase();
        docs.sort((a, b) => Number(b.receivedAtMs || 0) - Number(a.receivedAtMs || 0));
        const unreadCount = docs.filter((d) => !d.read).length;
        const filtered = docs.filter((d) => {
          if (unreadOnly && d.read) return false;
          if (kw) {
            const hay = (String(d.subject || '') + ' ' + String(d.from || '') + ' ' + String(d.text || '')).toLowerCase();
            if (hay.indexOf(kw) === -1) return false;
          }
          return true;
        });
        const limit = Math.min(50, Math.max(1, Number(body.limit) || 20));
        const offset = Math.max(0, Number(body.offset) || 0);
        const items = filtered.slice(offset, offset + limit).map((d) => ({
          id: d._id, from: d.from || '', to: d.to || '', subject: d.subject || '(无主题)',
          snippet: String(d.text || '').replace(/\s+/g, ' ').slice(0, 120),
          receivedAtMs: Number(d.receivedAtMs) || 0, read: Boolean(d.read),
          attachmentCount: Array.isArray(d.attachments) ? d.attachments.length : 0,
          hasHtml: Boolean(d.html)
        }));
        return okResp({ items, total: filtered.length, unread: unreadCount, limit, offset });
      }

      if (action === 'read') {
        const found = await readOwnedDoc(body.id, expectedHash);
        if (!found) return errResp(404, 'NOT_FOUND', '邮件不存在或已被删除');
        if (!found.doc.read) {
          try { await db.collection(COLLECTION).doc(found.id).update({ read: true }); } catch (e) {}
        }
        const d = found.doc;
        return okResp({
          item: {
            id: found.id, from: d.from || '', to: d.to || '', subject: d.subject || '(无主题)',
            text: d.text || '', html: d.html || '', attachments: d.attachments || [],
            receivedAtMs: Number(d.receivedAtMs) || 0, read: true
          }
        });
      }

      if (action === 'mark_read' || action === 'delete') {
        const ids = Array.isArray(body.ids) ? body.ids.slice(0, 50) : (body.id ? [body.id] : []);
        let done = 0;
        for (const rawId of ids) {
          const found = await readOwnedDoc(rawId, expectedHash);
          if (!found) continue;
          try {
            if (action === 'mark_read') await db.collection(COLLECTION).doc(found.id).update({ read: true });
            else await db.collection(COLLECTION).doc(found.id).remove();
            done += 1;
          } catch (e) { /* skip failed single item */ }
        }
        return okResp({ updated: done, count: done });
      }

      return errResp(400, 'UNKNOWN_ACTION', '未知操作：' + action);
    } catch (err) {
      if (err instanceof SesError) return errResp(502, err.code, err.message + (err.requestId ? ' (RequestId: ' + err.requestId + ')' : ''));
      console.error('yanbanSesMail api error:', action, err && err.stack || err);
      return errResp(500, 'INTERNAL', '云端处理失败：' + (err && err.message || String(err)));
    }
  }

  async function handle(event) {
    const isWrapped = Boolean(event && (event.httpMethod || event.body !== undefined || event.headers || event.requestContext));
    const query = queryOf(event);
    const mode = String(cfg.MODE || 'api');

    if (mode === 'inbound') return handleInbound(event || {}, query, isWrapped);

    if (isWrapped && /multipart\/form-data|message\/rfc822/i.test(headerValue(event.headers, 'content-type'))) {
      return errResp(403, 'FORBIDDEN', '此地址仅处理 JSON 邮箱接口');
    }
    let body = {};
    if (isWrapped && typeof event.body === 'string') {
      const rawS = event.isBase64Encoded ? Buffer.from(event.body, 'base64').toString('utf8') : event.body;
      body = safeJsonParse(rawS) || {};
    } else if (event.body && typeof event.body === 'object') body = event.body;
    else if (event && event.action) body = event;
    return handleApi(event || {}, body);
  }

  return { handle, handleInbound, handleApi };
}

module.exports = { createSesMailService, COLLECTION };
