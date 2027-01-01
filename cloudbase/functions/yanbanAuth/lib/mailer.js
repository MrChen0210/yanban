'use strict';
// Tencent Cloud SES API mailer (TC3-HMAC-SHA256). Personal-auth accounts
// cannot use SMTP, so verification mail goes through the SES SendEmail API.
const crypto = require('crypto');
function sha256hex(s) { return crypto.createHash('sha256').update(s, 'utf8').digest('hex'); }
function hmac(key, s) { return crypto.createHmac('sha256', key).update(s, 'utf8').digest(); }
function createMailer(env) {
  const secretId = env.SES_SECRET_ID;
  const secretKey = env.SES_SECRET_KEY;
  const region = env.SES_REGION || 'ap-hongkong';
  const from = env.SES_FROM || 'noreply@mail.hebiace.xyz';
  const templateId = env.SES_TEMPLATE_ID;
  if (!secretId || !secretKey) {
    return { configured: false, async send() { throw new Error('SES 未配置（SES_SECRET_ID/SES_SECRET_KEY）'); } };
  }
  return {
    configured: true,
    async send({ to, subject, text, html }) {
      const codeMatch = String(text || html || '').match(/\b(\d{6})\b/);
      const body = templateId && codeMatch
        ? { FromEmailAddress: from, Destination: [to], Subject: subject, Template: { TemplateID: Number(templateId), TemplateData: JSON.stringify({ code: codeMatch[1] }) } }
        : { FromEmailAddress: from, Destination: [to], Subject: subject, Simple: { Html: html || undefined, Text: text || undefined } };
      const payload = JSON.stringify(body);
      const host = 'ses.tencentcloudapi.com'; const service = 'ses';
      const timestamp = Math.floor(Date.now() / 1000);
      const date = new Date(timestamp * 1000).toISOString().slice(0, 10);
      const canonicalHeaders = 'content-type:application/json; charset=utf-8\nhost:' + host + '\n';
      const signedHeaders = 'content-type;host';
      const canonicalRequest = ['POST', '/', '', canonicalHeaders, signedHeaders, sha256hex(payload)].join('\n');
      const credentialScope = date + '/' + service + '/tc3_request';
      const stringToSign = ['TC3-HMAC-SHA256', String(timestamp), credentialScope, sha256hex(canonicalRequest)].join('\n');
      const kSigning = hmac(hmac(hmac('TC3' + secretKey, date), service), 'tc3_request');
      const signature = crypto.createHmac('sha256', kSigning).update(stringToSign, 'utf8').digest('hex');
      const authorization = 'TC3-HMAC-SHA256 Credential=' + secretId + '/' + credentialScope + ', SignedHeaders=' + signedHeaders + ', Signature=' + signature;
      const res = await fetch('https://' + host, { method: 'POST', headers: { 'Content-Type': 'application/json; charset=utf-8', 'Host': host, 'X-TC-Action': 'SendEmail', 'X-TC-Version': '2020-10-02', 'X-TC-Timestamp': String(timestamp), 'X-TC-Region': region, 'Authorization': authorization }, body: payload });
      const data = await res.json().catch(() => ({}));
      const resp = data && data.Response;
      if (!resp || resp.Error) { const msg = resp && resp.Error ? (resp.Error.Code + ': ' + resp.Error.Message) : ('HTTP ' + res.status); throw new Error('SES 发信失败（' + msg + '）'); }
      return resp;
    }
  };
}
module.exports = { createMailer };
