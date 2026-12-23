'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

test('微信自动建号未设密码前禁止解绑，绑定账号密码后允许并需二次验证', async () => {
  const { service } = createTestService();
  const scene = await ok(service, 'wechat_scene_create', {});
  await ok(service, 'wechat_confirm', { qr_scene: scene.qr_scene, login_code: 'profile-code-1' }, { OPENID: 'openid-profile-code-1' });
  const poll = await ok(service, 'wechat_poll', { qr_scene: scene.qr_scene, poll_token: scene.poll_token });
  const token = poll.session.access_token;
  const blocked = await service.handle({ action: 'wechat_unbind', access_token: token, account: 'x', password: 'whatever8' }, {});
  assert.equal(blocked.ok, false);
  assert.equal(blocked.error.code, 'PASSWORD_NOT_SET');
  const bound = await ok(service, 'account_bind_password', { access_token: token, account: 'bound@example.com', password: 'Passw0rd!23' });
  assert.equal(bound.password_set, true);
  assert.equal(bound.account, 'bound@example.com');
  const wrong = await service.handle({ action: 'wechat_unbind', access_token: token, account: 'bound@example.com', password: 'WrongPass1' }, {});
  assert.equal(wrong.error.code, 'WRONG_PASSWORD');
  const unbound = await ok(service, 'wechat_unbind', { access_token: token, account: 'bound@example.com', password: 'Passw0rd!23' });
  assert.equal(unbound.wechat_bound, false);
});

test('昵称与手机号更新走真实资料接口', async () => {
  const { service } = createTestService();
  const session = await ok(service, 'register', { account: 'profile@example.com', password: 'Passw0rd!23', nickname: '旧昵称' });
  const token = session.access_token;
  const renamed = await ok(service, 'profile_update', { access_token: token, nickname: '新昵称' });
  assert.equal(renamed.nickname, '新昵称');
  const phone = await ok(service, 'phone_change', { access_token: token, phone: '13800138000', password: 'Passw0rd!23' });
  assert.equal(phone.phone_masked, '138****8000');
});
