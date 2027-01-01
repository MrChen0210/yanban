'use strict';
// Tencent Cloud SES SendEmail client (API v2020-10-02, TC3-HMAC-SHA256).
// - Simple.Html / Simple.Text must be base64 strings per official example.
// - New accounts default to template-only sending: on WithOutPermission/Simple rejection,
//   automatically fall back to a configured generic body template.

const crypto = require('crypto');

function sha256Hex(s) { return crypto.createHash('sha256').update(s, 'utf8').digest('hex'); }
function hmacBuf(key, s) { return crypto.createHmac('sha256', key).update(s, 'utf8').digest(); }

const EMAIL_RE = /^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$/;

class SesError extends Error {
  constructor(code, message, requestId, detail) {
    super(message || code);
    this.name = 'SesError';
    this.code = code || 'SES_ERROR';
    this.requestId = requestId || '';
    this.detail = detail || null;
  }
}

function extractAddress(v) {
  const s = String(v || '').trim();
  const m = /<([^<>]+)>/.exec(s);
  const addr = (m ? m[1] : s).trim();
  if (!EMAIL_RE.test(addr)) throw new SesError('INVALID_EMAIL', '邮箱地址格式不正确：' + s);
  if (/[\r\n]/.test(s)) throw new SesError('INVALID_EMAIL', '邮箱地址不能包含换行符');
  return s;
}

function parseRecipients(input) {
  const list = Array.isArray(input) ? input : String(input || '').split(/[,，;；\s]+/);
  const out = [];
  for (const item of list) {
    const t = String(item || '').trim();
    if (!t) continue;
    const valid = extractAddress(t);
    if (!out.includes(valid)) out.push(valid);
  }
  if (!out.length) throw new SesError('INVALID_EMAIL', '缺少收件人地址 to');
  if (out.length > 20) throw new SesError('TOO_MANY_RECIPIENTS', '单次发送最多支持 20 个收件人（请分批发送）');
  return out;
}

function stripHtml(html) {
  return String(html || '').replace(/<style[\s\S]*?<\/style>/gi, '').replace(/<script[\s\S]*?<\/script>/gi, '')
    .replace(/<br\s*\/?>/gi, '\n').replace(/<\/(p|div|li|h\d)>/gi, '\n').replace(/<[^>]+>/g, '').trim();
}

async function callSesApi(env, action, body, fetchImpl) {
  const secretId = env.SES_SECRET_ID || env.TENCENTCLOUD_SECRETID;
  const secretKey = env.SES_SECRET_KEY || env.TENCENTCLOUD_SECRETKEY;
  const secToken = env.SES_SECURITY_TOKEN || (!env.SES_SECRET_ID ? (env.TENCENTCLOUD_TOKEN || '') : '');
  const region = env.SES_REGION || 'ap-hongkong';
  if (!secretId || !secretKey) throw new SesError('SES_NOT_CONFIGURED', '云端尚未配置 SES_SECRET_ID / SES_SECRET_KEY（且未提供运行角色临时密钥）');
  const payload = JSON.stringify(body);
  const host = 'ses.tencentcloudapi.com';
  const service = 'ses';
  const timestamp = Math.floor(Date.now() / 1000);
  const date = new Date(timestamp * 1000).toISOString().slice(0, 10);
  const canonicalHeaders = 'content-type:application/json; charset=utf-8\nhost:' + host + '\n';
  const signedHeaders = 'content-type;host';
  const canonicalRequest = ['POST', '/', '', canonicalHeaders, signedHeaders, sha256Hex(payload)].join('\n');
  const credentialScope = date + '/' + service + '/tc3_request';
  const stringToSign = ['TC3-HMAC-SHA256', String(timestamp), credentialScope, sha256Hex(canonicalRequest)].join('\n');
  const kDate = hmacBuf('TC3' + secretKey, date);
  const kService = hmacBuf(kDate, service);
  const kSigning = hmacBuf(kService, 'tc3_request');
  const signature = crypto.createHmac('sha256', kSigning).update(stringToSign, 'utf8').digest('hex');
  const authorization = 'TC3-HMAC-SHA256 Credential=' + secretId + '/' + credentialScope +
    ', SignedHeaders=' + signedHeaders + ', Signature=' + signature;
  const f = fetchImpl || globalThis.fetch;
  const headers = {
    'Content-Type': 'application/json; charset=utf-8',
    'Host': host,
    'X-TC-Action': action,
    'X-TC-Version': '2020-10-02',
    'X-TC-Timestamp': String(timestamp),
    'X-TC-Region': region,
    'Authorization': authorization
  };
  if (secToken) headers['X-TC-Token'] = secToken;
  let res;
  try {
    res = await f('https://' + host, {
      method: 'POST',
      headers,
      body: payload
    });
  } catch (e) {
    throw new SesError('NETWORK_ERROR', '无法连接腾讯云 SES：' + (e && e.message || e));
  }
  const data = await res.json().catch(() => ({}));
  const resp = data && data.Response;
  if (!resp || resp.Error) {
    const err = (resp && resp.Error) || {};
    throw new SesError(err.Code || 'HTTP_' + res.status, err.Message || ('SES 请求失败 HTTP ' + res.status), resp && resp.RequestId);
  }
  return resp;
}

// Does an error indicate Simple/free-content is disallowed for this account?
function isSimpleDenied(err) {
  if (!(err instanceof SesError)) return false;
  if (err.code === 'FailedOperation.WithOutPermission') return true;
  const msg = String(err.message || '');
  return /Simple/i.test(msg) && /废弃|不存在|不允许|仅.*模板|template|permission|not.*support/i.test(msg);
}

async function sendOne(env, msg, fetchImpl) {
  const subject = String(msg.subject || '').trim() || '(无主题)';
  if (/[\r\n]/.test(subject)) throw new SesError('INVALID_SUBJECT', '邮件主题不能包含换行符');
  if (subject.length > 200) throw new SesError('INVALID_SUBJECT', '邮件主题过长（上限 200 字）');
  const text = msg.text != null ? String(msg.text) : (msg.html ? stripHtml(msg.html) : '');
  const html = msg.html ? String(msg.html) : '';
  if (Buffer.byteLength(text + html, 'utf8') > 512 * 1024) throw new SesError('BODY_TOO_LARGE', '邮件正文过大（上限 512KB）');
  const from = extractAddress(msg.from || env.SES_FROM || '研伴 <noreply@mail.hebiace.xyz>');
  const replyTo = msg.replyTo || env.SES_REPLY_TO || '';
  if (replyTo) extractAddress(replyTo);

  const buildBase = () => {
    const b = { FromEmailAddress: from, Destination: [msg.to], Subject: subject };
    if (replyTo) b.ReplyToAddresses = replyTo;
    return b;
  };

  const explicitTemplate = msg.templateId || '';
  const genericTemplateId = env.SES_GENERIC_TEMPLATE_ID || '';
  const codeTemplateId = String(msg.codeTemplateId || env.SES_CODE_TEMPLATE_ID || env.SES_TEMPLATE_ID || '').trim();
  const explicitCode = msg.code != null ? String(msg.code).trim() : '';
  const foundCode = (explicitCode.match(/^\d{4,8}$/) && explicitCode) || ((text + ' ' + html).match(/\b(\d{6})\b/) || [])[1] || '';
  if (explicitCode && !foundCode) throw new SesError('INVALID_CODE', '验证码 code 须为 4-8 位数字');
  const sendCodeTemplate = async (codeVal) => {
    const tBody = buildBase();
    const data = Object.assign({}, msg.templateData || {}, { code: codeVal });
    tBody.Template = { TemplateID: Number(codeTemplateId), TemplateData: JSON.stringify(data) };
    const resp = await callSesApi(env, 'SendEmail', tBody, fetchImpl);
    return { messageId: resp.MessageId, requestId: resp.RequestId, mode: 'code-template', to: msg.to, from };
  };
  if (explicitCode && codeTemplateId) {
    return await sendCodeTemplate(explicitCode);
  }
  const templateId = explicitTemplate || (env.SES_DISABLE_SIMPLE === '1' ? genericTemplateId : '');

  if (templateId) {
    const body = buildBase();
    const data = Object.assign({}, msg.templateData || {});
    if (explicitTemplate) {
      if (!Object.keys(data).length && text) data.content = text;
    } else {
      const varName = env.SES_GENERIC_TEMPLATE_VAR || 'content';
      if (data[varName] == null) data[varName] = text || stripHtml(html);
      const titleVar = env.SES_GENERIC_TEMPLATE_TITLE_VAR || '';
      if (titleVar && data[titleVar] == null) data[titleVar] = subject;
    }
    body.Template = { TemplateID: Number(templateId), TemplateData: JSON.stringify(data) };
    const resp = await callSesApi(env, 'SendEmail', body, fetchImpl);
    return { messageId: resp.MessageId, requestId: resp.RequestId, mode: 'template', to: msg.to, from };
  }

  const simpleBody = buildBase();
  simpleBody.Simple = { Text: Buffer.from(text, 'utf8').toString('base64') };
  if (html) simpleBody.Simple.Html = Buffer.from(html, 'utf8').toString('base64');
  try {
    const resp = await callSesApi(env, 'SendEmail', simpleBody, fetchImpl);
    return { messageId: resp.MessageId, requestId: resp.RequestId, mode: 'simple', to: msg.to, from };
  } catch (err) {
    if (!isSimpleDenied(err)) throw err;
    if (codeTemplateId && foundCode) {
      return await sendCodeTemplate(foundCode);
    }
    if (!genericTemplateId) {
      throw new SesError('SES_TEMPLATE_REQUIRED',
        '当前 SES 账号仅允许模板发信（Simple 自由正文被拒：' + err.code + '）。请在 SES 控制台创建通用正文模板并审核通过后，给云函数配置环境变量 SES_GENERIC_TEMPLATE_ID。原始错误：' + err.message,
        err.requestId);
    }
    const tBody = buildBase();
    const varName = env.SES_GENERIC_TEMPLATE_VAR || 'content';
    const data = Object.assign({}, msg.templateData || {});
    if (data[varName] == null) data[varName] = text || stripHtml(html);
    const titleVar = env.SES_GENERIC_TEMPLATE_TITLE_VAR || '';
    if (titleVar && data[titleVar] == null) data[titleVar] = subject;
    tBody.Template = { TemplateID: Number(genericTemplateId), TemplateData: JSON.stringify(data) };
    const resp = await callSesApi(env, 'SendEmail', tBody, fetchImpl);
    return { messageId: resp.MessageId, requestId: resp.RequestId, mode: 'template', to: msg.to, from };
  }
}

function createMailer(env, fetchImpl) {
  const hasCreds = () => Boolean((env.SES_SECRET_ID && env.SES_SECRET_KEY) || (env.TENCENTCLOUD_SECRETID && env.TENCENTCLOUD_SECRETKEY));
  return {
    configured() { return hasCreds(); },
    fromAddress() { return env.SES_FROM || '研伴 <noreply@mail.hebiace.xyz>'; },
    async send(args) {
      const recipients = parseRecipients(args.to);
      const results = [];
      for (const to of recipients) {
        results.push(await sendOne(env, Object.assign({}, args, { to }), fetchImpl));
      }
      return results;
    }
  };
}

module.exports = { createMailer, SesError, parseRecipients, callSesApi };
