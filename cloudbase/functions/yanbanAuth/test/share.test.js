'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

test('产物分享创建/提取码查看/关闭拒绝', async () => {
  const { service } = createTestService();
  const session = await ok(service, 'register', { account: 'share@example.com', password: 'Passw0rd!23' });
  const created = await ok(service, 'share_create', {
    access_token: session.access_token,
    days: 7,
    code: 'AB12',
    artifact: { id: 'art-1', title: '地下水氟分布', kind: 'chart', version: 2, content: '氟含量 1.2 mg/L' }
  });
  assert.match(created.url, /share_view/);
  const needCode = await ok(service, 'share_view', { token: created.token });
  assert.match(needCode.html, /提取码/);
  assert.doesNotMatch(needCode.html, /氟含量/);
  const wrong = await ok(service, 'share_view', { token: created.token, code: 'ZZ99' });
  assert.match(wrong.html, /提取码错误/);
  const view = await ok(service, 'share_view', { token: created.token, code: 'ab12' });
  assert.match(view.html, /氟含量 1.2 mg\/L/);
  await ok(service, 'share_revoke', { access_token: session.access_token, artifact_id: 'art-1' });
  const closed = await ok(service, 'share_view', { token: created.token, code: 'AB12' });
  assert.match(closed.html, /已关闭/);
});

test('产物分享有效期与未登录拒绝', async () => {
  const { service } = createTestService();
  const session = await ok(service, 'register', { account: 'share2@example.com', password: 'Passw0rd!23' });
  const bad = await service.handle({ action: 'share_create', access_token: session.access_token, days: 3, artifact: { id: 'a', content: 'x' } }, {});
  assert.equal(bad.ok, false);
  const anon = await service.handle({ action: 'share_create', days: 7, artifact: { id: 'a', content: 'x' } }, {});
  assert.equal(anon.ok, false);
});
