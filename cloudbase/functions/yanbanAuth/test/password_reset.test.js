'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

test('找回密码：发码 → 校验 → 重置 → 新密码可登录、旧密码失效、码不可复用', async () => {
  const { service, mailer, store } = createTestService();
  await ok(service, 'register', { account: 'reset@example.com', password: 'oldPassw0rd1', nickname: '找回测试' });
  const user = Array.from(store.users.values())[0];
  await store.updateUser(user._id, { email: 'reset@example.com', email_verified: true });

  const unknown = await ok(service, 'password_reset_code', { email: 'nobody@example.com' });
  assert.equal(unknown.email_code_sent, true);
  assert.equal(mailer.sent.length, 0);
  const sent = await ok(service, 'password_reset_code', { email: 'Reset@Example.COM' });
  assert.equal(sent.email_code_sent, true);
  assert.equal(mailer.sent.length, 1);
  const code = mailer.sent[0].text.match(/(\d{6})/)[1];

  const wrong = await service.handle({ action: 'password_reset', email: 'reset@example.com', code: '000000', password: 'newPassw0rd2' }, {});
  assert.equal(wrong.ok, false);
  assert.equal(wrong.error.code, 'EMAIL_CODE_INVALID');

  const done = await ok(service, 'password_reset', { email: 'reset@example.com', code, password: 'newPassw0rd2' });
  assert.equal(done.ok, true);

  const oldLogin = await service.handle({ action: 'login_password', account: 'reset@example.com', password: 'oldPassw0rd1' }, {});
  assert.equal(oldLogin.ok, false);
  const newLogin = await ok(service, 'login_password', { account: 'reset@example.com', password: 'newPassw0rd2' });
  assert.ok(newLogin.access_token);

  const again = await service.handle({ action: 'password_reset', email: 'reset@example.com', code, password: 'anotherPassw0rd3' }, {});
  assert.equal(again.ok, false);
  assert.equal(again.error.code, 'EMAIL_CODE_EXPIRED');
});

test('找回密码：弱密码与非法邮箱被拒绝', async () => {
  const { service } = createTestService();
  const badEmail = await service.handle({ action: 'password_reset_code', email: 'not-an-email' }, {});
  assert.equal(badEmail.ok, false);
  assert.equal(badEmail.error.code, 'INVALID_EMAIL');
  const weak = await service.handle({ action: 'password_reset', email: 'a@example.com', code: '123456', password: 'short' }, {});
  assert.equal(weak.ok, false);
  assert.equal(weak.error.code, 'INVALID_PASSWORD');
});
