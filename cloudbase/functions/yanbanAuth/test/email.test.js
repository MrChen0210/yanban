'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

test('邮箱验证状态机：发信 → 未验证前不变 → 点链接生效 → 不能复用', async () => {
  const { service, mailer, store } = createTestService();
  const session = await ok(service, 'register', { account: 'mail@example.com', password: 'Passw0rd!23' });
  const token = session.access_token;
  const requested = await ok(service, 'email_request', { access_token: token, email: 'new@example.com' });
  assert.equal(requested.masked_email, 'n**@example.com');
  assert.equal(mailer.sent.length, 1);
  assert.match(mailer.sent[0].text, /token=/);
  const before = await ok(service, 'session', { access_token: token });
  assert.equal(before.email_masked, '');
  const verifyToken = mailer.sent[0].text.match(/token=([a-f0-9]+)/)[1];
  const confirmed = await ok(service, 'email_confirm', { token: verifyToken });
  assert.equal(confirmed.verified, true);
  assert.equal(confirmed.email_masked, 'n**@example.com');
  const after = await ok(service, 'session', { access_token: token });
  assert.equal(after.email_masked, 'n**@example.com');
  assert.equal(after.email_verified, true);
  const reused = await service.handle({ action: 'email_confirm', token: verifyToken }, {});
  assert.equal(reused.ok, false);
  assert.equal(reused.error.code, 'EMAIL_TOKEN_USED');
  assert.equal(store.emails.size, 1);
});
