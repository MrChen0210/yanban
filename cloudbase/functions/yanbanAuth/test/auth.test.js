'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');
const hasher = require('../lib/hasher');

test('注册使用 argon2id 哈希且登录校验真实密码', async () => {
  const { service, store } = createTestService();
  const session = await ok(service, 'register', { account: 'demo@example.com', password: 'Passw0rd!23', nickname: '研伴用户' });
  assert.ok(session.access_token.length >= 32);
  assert.ok(session.refresh_token.length >= 32);
  const user = Array.from(store.users.values())[0];
  assert.match(user.password_hash, /^\$argon2id\$/);
  assert.notEqual(user.password_hash, 'Passw0rd!23');
  assert.equal(await hasher.verifyPassword('Passw0rd!23', user.password_hash), true);
  const login = await ok(service, 'login_password', { account: 'DEMO@example.com', password: 'Passw0rd!23' });
  assert.equal(login.user.account, 'demo@example.com');
  const wrong = await service.handle({ action: 'login_password', account: 'demo@example.com', password: 'WrongPass1' }, {});
  assert.equal(wrong.ok, false);
  assert.equal(wrong.error.code, 'WRONG_PASSWORD');
  const missing = await service.handle({ action: 'login_password', account: 'missing@example.com', password: 'Passw0rd!23' }, {});
  assert.equal(missing.error.code, 'ACCOUNT_NOT_FOUND');
});

test('令牌只存哈希且 refresh 轮换、logout 失效', async () => {
  const { service, store } = createTestService();
  const session = await ok(service, 'register', { account: 'a@example.com', password: 'Passw0rd!23' });
  const sessionRows = Array.from(store.sessions.values());
  assert.equal(sessionRows.length, 1);
  assert.notEqual(sessionRows[0].access_hash, session.access_token);
  assert.notEqual(sessionRows[0].refresh_hash, session.refresh_token);
  assert.equal(sessionRows[0].access_hash.length, 64);
  const refreshed = await ok(service, 'refresh', { refresh_token: session.refresh_token });
  assert.notEqual(refreshed.refresh_token, session.refresh_token);
  const current = await ok(service, 'session', { access_token: refreshed.access_token });
  assert.equal(current.account, 'a@example.com');
  await ok(service, 'logout', { access_token: refreshed.access_token });
  const afterLogout = await service.handle({ action: 'session', access_token: refreshed.access_token }, {});
  assert.equal(afterLogout.ok, false);
  assert.equal(afterLogout.error.code, 'SESSION_EXPIRED');
});

test('过期访问令牌与过期刷新令牌都如实拒绝', async () => {
  const { service, store } = createTestService();
  const session = await ok(service, 'register', { account: 'expire@example.com', password: 'Passw0rd!23' });
  const row = Array.from(store.sessions.values())[0];
  row.access_expires_at_ms = Date.now() - 1000;
  const expiredAccess = await service.handle({ action: 'session', access_token: session.access_token }, {});
  assert.equal(expiredAccess.error.code, 'SESSION_EXPIRED');
  row.refresh_expires_at_ms = Date.now() - 1000;
  const expiredRefresh = await service.handle({ action: 'refresh', refresh_token: session.refresh_token }, {});
  assert.equal(expiredRefresh.error.code, 'SESSION_EXPIRED');
});
