'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('crypto');
const { createSesMailService } = require('../lib/service');
const { parseMultipart, parseRawEml } = require('../lib/multipart');

function makeDb() {
  const tables = new Map();
  function table(name) {
    if (!tables.has(name)) tables.set(name, new Map());
    return tables.get(name);
  }
  return {
    _tables: tables,
    collection(name) {
      const t = table(name);
      return {
        doc(id) {
          return {
            async get() { return { data: t.has(id) ? [Object.assign({ _id: id }, t.get(id))] : [] }; },
            async set(doc) { t.set(id, JSON.parse(JSON.stringify(doc))); return { id }; },
            async update(patch) { if (!t.has(id)) throw new Error('not found'); t.set(id, Object.assign({}, t.get(id), patch)); return { updated: 1 }; },
            async remove() { t.delete(id); return { deleted: 1 }; }
          };
        },
        where(cond) {
          let lim = 500, fields = null;
          const q = {
            field(f) { fields = f; return q; },
            limit(n) { lim = n; return q; },
            async get() {
              let arr = Array.from(t.entries()).filter(([, v]) => Object.keys(cond).every((k) => v[k] === cond[k]));
              arr = arr.slice(0, lim).map(([k, v]) => {
                const c = Object.assign({ _id: k }, JSON.parse(JSON.stringify(v)));
                if (fields) for (const key of Object.keys(c)) if (!(key in fields) && key !== '_id') delete c[key];
                return c;
              });
              return { data: arr };
            }
          };
          return q;
        }
      };
    }
  };
}

function buildMultipart(fields, files, boundary) {
  const b = boundary || '----YanbanTestBoundary123';
  const parts = [];
  for (const [k, v] of Object.entries(fields || {})) {
    parts.push(Buffer.concat([
      Buffer.from('--' + b + '\r\nContent-Disposition: form-data; name="' + k + '"\r\n\r\n'),
      Buffer.from(String(v), 'utf8'),
      Buffer.from('\r\n')
    ]));
  }
  for (const [name, f] of Object.entries(files || {})) {
    parts.push(Buffer.concat([
      Buffer.from('--' + b + '\r\nContent-Disposition: form-data; name="' + name + '"; filename="' + f.filename + '"\r\nContent-Type: ' + (f.type || 'application/octet-stream') + '\r\n\r\n'),
      f.data,
      Buffer.from('\r\n')
    ]));
  }
  const end = Buffer.from('--' + b + '--\r\n');
  const buf = Buffer.concat(parts.concat([end]));
  return { buf, contentType: 'multipart/form-data; boundary=' + b };
}

function inboundEvent(key, fields, files, extraHeaders) {
  const { buf, contentType } = buildMultipart(fields, files);
  return {
    httpMethod: 'POST', path: '/yanbanSesMail',
    queryStringParameters: { action: 'inbound', key },
    headers: Object.assign({ 'content-type': contentType, host: 'test.example.com' }, extraHeaders || {}),
    isBase64Encoded: true, body: buf.toString('base64')
  };
}

const TOKEN = 'test-token-' + 'a'.repeat(48);

function parseJson(resp) { return JSON.parse(resp.body); }

test('multipart 二进制安全解析与中文/文件名', () => {
  const { buf, contentType } = buildMultipart({ subject: '你好，研伴', text: '第一行\r\n第二行' }, { attachment: { filename: '报告.txt', data: Buffer.from([0, 13, 10, 45, 45, 255, 128]) } });
  const r = parseMultipart(contentType, buf);
  assert.equal(r.fields.subject, '你好，研伴');
  assert.equal(r.fields.text, '第一行\r\n第二行');
  assert.equal(r.files.attachment[0].filename, '报告.txt');
  assert.deepEqual(Array.from(r.files.attachment[0].buffer), [0, 13, 10, 45, 45, 255, 128]);
});

test('parseRawEml 解析 RFC2047 编码主题与 base64 正文', () => {
  const subj = Buffer.from('测试主题', 'utf8').toString('base64');
  const txt = Buffer.from('这是原始 eml 正文', 'utf8').toString('base64');
  const eml = [
    'From: "Alice" <alice@example.com>',
    'To: inbox@mail.hebiace.xyz',
    'Subject: =?UTF-8?B?' + subj + '?=',
    'MIME-Version: 1.0',
    'Content-Type: text/plain; charset=utf-8',
    'Content-Transfer-Encoding: base64',
    '',
    txt
  ].join('\r\n');
  const r = parseRawEml(Buffer.from(eml, 'utf8'));
  assert.equal(r.subject, '测试主题');
  assert.equal(r.text, '这是原始 eml 正文');
  assert.match(r.from, /alice@example\.com/);
});

test('令牌鉴权：未配置/错令牌拒绝，正确令牌通过', async () => {
  const db = makeDb();
  const noEnv = createSesMailService({ db, env: {} });
  assert.equal((await noEnv.handleApi({ headers: {} }, { action: 'list' })).statusCode, 503);

  const svc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, SES_SECRET_ID: 'id', SES_SECRET_KEY: 'key' } });
  assert.equal((await svc.handleApi({ headers: { authorization: 'Bearer wrong' } }, { action: 'list' })).statusCode, 401);

  const cfg = await svc.handleApi({ headers: { authorization: 'Bearer ' + TOKEN, host: 'example.com' }, path: '/yanbanSesMail' }, { action: 'config' });
  const body = parseJson(cfg);
  assert.equal(body.ok, true);
  assert.equal(body.sesConfigured, true);
  assert.ok(body.callbackUrl.includes('action=inbound&key='));
  assert.ok(body.callbackUrl.length < 256, '回调地址必须小于 256 字符: ' + body.callbackUrl.length);
});

test('收信回调：rawMode=1 入库、sessionId 幂等去重、越权保护、已读与删除', async () => {
  const db = makeDb();
  const svc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, MODE: 'inbound' } });
  const fields = { sessionId: 'sess-001', from: 'Alice <a@b.com>', to: 'inbox@mail.hebiace.xyz', subject: '合作意向', text: '你好，想谈谈合作', rawMode: '1' };
  const r1 = await svc.handle(inboundEvent(TOKEN, fields));
  assert.equal(r1.statusCode, 200, r1.body);
  // 重推同一 sessionId（不同 body 也应被去重到同一文档）
  const r2 = await svc.handle(inboundEvent(TOKEN, fields));
  assert.equal(r2.statusCode, 200);

  // secret-path 模式不依赖 URL key；非 inbound 模式的 API 函数必须拒绝 multipart
  const badKey = await svc.handle(inboundEvent('wrong-key', fields));
  assert.equal(badKey.statusCode, 200);
  const apiSvc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN } });
  assert.equal((await apiSvc.handle(inboundEvent('wrong-key', fields))).statusCode, 403);

  const auth = { headers: { authorization: 'Bearer ' + TOKEN } };
  const list = parseJson(await svc.handleApi(auth, { action: 'list' }));
  assert.equal(list.total, 1);
  assert.equal(list.unread, 1);
  assert.equal(list.items[0].subject, '合作意向');

  // 手动塞一封 tokenHash 不同的邮件验证不会泄露
  const otherHash = crypto.createHash('sha256').update('other-user-token').digest('hex');
  await db.collection('yanban_ses_mails').doc('foreign-doc').set({ tokenHash: otherHash, subject: '别人的邮件', text: 'secret' });
  const foreignRead = await svc.handleApi(auth, { action: 'read', id: 'foreign-doc' });
  assert.equal(foreignRead.statusCode, 404);
  assert.equal(parseJson(foreignRead).error.code, 'NOT_FOUND');

  const read = parseJson(await svc.handleApi(auth, { action: 'read', id: list.items[0].id }));
  assert.equal(read.item.text, '你好，想谈谈合作');
  assert.equal(read.item.read, true);
  const unreadAfter = parseJson(await svc.handleApi(auth, { action: 'list', unread_only: true }));
  assert.equal(unreadAfter.total, 0);

  const del = parseJson(await svc.handleApi(auth, { action: 'delete', ids: [list.items[0].id] }));
  assert.equal(del.updated, 1);
  assert.equal(parseJson(await svc.handleApi(auth, { action: 'list' })).total, 0);
});

test('收信回调：rawMode=0 原始 .eml 附件解析', async () => {
  const db = makeDb();
  const svc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, MODE: 'inbound' } });
  const eml = 'From: bob@example.org\r\nTo: inbox@mail.hebiace.xyz\r\nSubject: EML Test\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello from eml';
  const r = await svc.handle(inboundEvent(TOKEN, { sessionId: 'raw-001', rawMode: '0' }, { email: { filename: 'email.eml', data: Buffer.from(eml, 'utf8') } }));
  assert.equal(r.statusCode, 200, r.body);
  const list = parseJson(await svc.handleApi({ headers: { authorization: 'Bearer ' + TOKEN } }, { action: 'list' }));
  assert.equal(list.items[0].subject, 'EML Test');
});

test('SES 发信：Simple 正确 base64 编码并携带 ReplyToAddresses', async () => {
  const calls = [];
  const fakeFetch = async (url, opts) => {
    calls.push({ url, headers: opts.headers, body: JSON.parse(opts.body) });
    return { json: async () => ({ Response: { RequestId: 'req-1', MessageId: 'msg-1' } }) };
  };
  const db = makeDb();
  const svc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, SES_SECRET_ID: 'sid', SES_SECRET_KEY: 'skey', SES_REGION: 'ap-hongkong' }, fetchImpl: fakeFetch });
  const r = await svc.handleApi({ headers: { authorization: 'Bearer ' + TOKEN } }, {
    action: 'send', to: 'friend@example.com', subject: '测试发信', text: '中文正文 Hello', reply_to: 'inbox@mail.hebiace.xyz'
  });
  const body = parseJson(r);
  assert.equal(r.statusCode, 200, r.body);
  assert.equal(body.accepted, true);
  assert.equal(body.mode, 'simple');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, 'https://ses.tencentcloudapi.com');
  assert.equal(calls[0].headers['X-TC-Action'], 'SendEmail');
  assert.equal(calls[0].headers['X-TC-Region'], 'ap-hongkong');
  assert.match(calls[0].headers['Authorization'], /^TC3-HMAC-SHA256 Credential=sid\//);
  assert.equal(Buffer.from(calls[0].body.Simple.Text, 'base64').toString('utf8'), '中文正文 Hello');
  assert.equal(calls[0].body.ReplyToAddresses, 'inbox@mail.hebiace.xyz');
});

test('SES 发信：Simple 被拒时自动回退通用模板；未配模板给明确指引', async () => {
  const calls = [];
  const fakeFetch = async (url, opts) => {
    const b = JSON.parse(opts.body);
    calls.push(b);
    if (b.Simple) {
      return { json: async () => ({ Response: { Error: { Code: 'FailedOperation.WithOutPermission', Message: '仅支持模板发信' }, RequestId: 'req-denied' } }) };
    }
    return { json: async () => ({ Response: { RequestId: 'req-2', MessageId: 'msg-t' } }) };
  };
  const db = makeDb();
  const withTpl = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, SES_SECRET_ID: 'sid', SES_SECRET_KEY: 'skey', SES_GENERIC_TEMPLATE_ID: '123456' }, fetchImpl: fakeFetch });
  const r1 = await withTpl.handleApi({ headers: { authorization: 'Bearer ' + TOKEN } }, { action: 'send', to: 'a@b.com', subject: 'S', text: '正文内容' });
  assert.equal(r1.statusCode, 200, r1.body);
  assert.equal(parseJson(r1).mode, 'template');
  assert.equal(calls.length, 2);
  assert.equal(calls[1].Template.TemplateID, 123456);
  assert.equal(JSON.parse(calls[1].Template.TemplateData).content, '正文内容');

  const noTpl = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, SES_SECRET_ID: 'sid', SES_SECRET_KEY: 'skey' }, fetchImpl: fakeFetch });
  const r2 = await noTpl.handleApi({ headers: { authorization: 'Bearer ' + TOKEN } }, { action: 'send', to: 'a@b.com', subject: 'S', text: '正文' });
  assert.equal(r2.statusCode, 502);
  assert.equal(parseJson(r2).error.code, 'SES_TEMPLATE_REQUIRED');
});

test('function_v2 网关拍平事件：API 模式与 Inbound 模式严格隔离', async () => {
  const db = makeDb();
  const apiSvc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN } });
  const cfg = await apiSvc.handle({ action: 'config', token: TOKEN });
  assert.equal(cfg.statusCode, 200, cfg.body);
  const fake = await apiSvc.handle({ sessionId: 'spoof-1', subject: '伪造邮件', text: 'bad' });
  assert.notEqual(fake.statusCode, 200);
  const list0 = parseJson(await apiSvc.handle({ action: 'list', token: TOKEN }));
  assert.equal(list0.total, 0);

  const inSvc = createSesMailService({ db, env: { MAIL_ACCESS_TOKEN: TOKEN, MODE: 'inbound', EXPECTED_APP_ID: '1317231487' } });
  const ok = await inSvc.handle({ sessionId: 'flat-1', appId: 1317231487, from: 'x@y.com', to: 'inbox@mail.hebiace.xyz', subject: '平铺回调', text: '正文', rawMode: '1' });
  assert.equal(ok.statusCode, 200, ok.body);
  const wrongApp = await inSvc.handle({ sessionId: 'flat-2', appId: 999999, subject: '别的账号' });
  assert.equal(wrongApp.statusCode, 403);
  const list1 = parseJson(await apiSvc.handle({ action: 'list', token: TOKEN }));
  assert.equal(list1.total, 1);
  assert.equal(list1.items[0].subject, '平铺回调');
});

test('验证码专用发信：显式 code 直走模板 247052，Simple 被拒时自动提取 6 位码回退', async () => {
  const sent = [];
  const mockFetch = async (url, opts) => {
    const b = JSON.parse(opts.body);
    sent.push(b);
    if (b.Simple) {
      return { json: async () => ({ Response: { Error: { Code: 'FailedOperation.WithOutPermission', Message: 'Simple is deprecated, use template only' } } }) };
    }
    return { json: async () => ({ Response: { MessageId: 'mid-' + sent.length, RequestId: 'req-' + sent.length } }) };
  };
  const svc = createSesMailService({
    db: makeDb(),
    fetchImpl: mockFetch,
    env: { MAIL_ACCESS_TOKEN: TOKEN, SES_SECRET_ID: 'AKIDtest', SES_SECRET_KEY: 'sk-test', SES_CODE_TEMPLATE_ID: '247052' }
  });
  // explicit code only
  const r1 = parseJson(await svc.handle({ action: 'send', token: TOKEN, to: 'u@example.com', code: '654321' }));
  assert.equal(r1.ok, true, JSON.stringify(r1));
  assert.equal(r1.mode, 'code-template');
  assert.equal(JSON.parse(sent[0].Template.TemplateData).code, '654321');
  assert.equal(sent[0].Template.TemplateID, 247052);

  // text with 6-digit code, Simple denied -> auto fallback to code template
  sent.length = 0;
  const r2 = parseJson(await svc.handle({ action: 'send', token: TOKEN, to: 'u@example.com', subject: '登录验证码', text: '您的验证码为 882211，5 分钟内有效' }));
  assert.equal(r2.ok, true, JSON.stringify(r2));
  assert.equal(r2.mode, 'code-template');
  assert.equal(JSON.parse(sent[sent.length - 1].Template.TemplateData).code, '882211');
});
