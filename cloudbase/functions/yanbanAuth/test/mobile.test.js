'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

async function register(service, account) {
  const session = await ok(service, 'register', { account, password: 'Passw0rd!23', nickname: '测试用户' });
  return session.access_token;
}

function item(overrides) {
  return Object.assign({
    kind: 'project',
    sync_id: 'project-1',
    payload: JSON.stringify({ name: '示例项目', description: '说明' }),
    updated_at_ms: 1000,
    deleted: false
  }, overrides || {});
}

test('msync_push 上行四类数据、msync_pull 倒序读回并按用户隔离', async () => {
  const { service } = createTestService();
  const tokenA = await register(service, 'mobile-a@example.com');
  const tokenB = await register(service, 'mobile-b@example.com');
  const pushed = await ok(service, 'msync_push', {
    access_token: tokenA,
    items: [
      item({ kind: 'project', sync_id: 'p1', payload: JSON.stringify({ name: '示例项目一' }), updated_at_ms: 1000 }),
      item({ kind: 'conversation', sync_id: 'c1', payload: JSON.stringify({ title: '示例对话', messages: [{ role: 'user', content: '你好', created_at_ms: 1 }] }), updated_at_ms: 3000 }),
      item({ kind: 'artifact', sync_id: 'a1', payload: JSON.stringify({ title: '示例产物', kind: 'doc', version: 1, content: '正文', truncated: false }), updated_at_ms: 2000 }),
      item({ kind: 'device', sync_id: 'desktop-1', payload: JSON.stringify({ name: '本机', platform: 'Windows', app_version: '1.3.10', last_seen_ms: 4000 }), updated_at_ms: 4000 })
    ]
  });
  assert.equal(pushed.accepted, 4);

  const pulled = await ok(service, 'msync_pull', { access_token: tokenA });
  assert.equal(pulled.items.length, 4);
  assert.deepEqual(pulled.items.map((entry) => entry.kind), ['device', 'conversation', 'artifact', 'project']);
  assert.equal(pulled.items[0].updated_at_ms, 4000);
  assert.equal(typeof pulled.items[0].payload, 'string');
  assert.deepEqual(JSON.parse(pulled.items[0].payload).name, '本机');

  const filtered = await ok(service, 'msync_pull', { access_token: tokenA, kinds: ['project', 'artifact'] });
  assert.deepEqual(filtered.items.map((entry) => entry.sync_id), ['a1', 'p1']);
  const since = await ok(service, 'msync_pull', { access_token: tokenA, since_ms: 2000 });
  assert.deepEqual(since.items.map((entry) => entry.sync_id), ['desktop-1', 'c1']);

  const other = await ok(service, 'msync_pull', { access_token: tokenB });
  assert.equal(other.items.length, 0);

  await ok(service, 'msync_push', { access_token: tokenA, items: [item({ kind: 'project', sync_id: 'p1', deleted: true, updated_at_ms: 5000 })] });
  const afterDelete = await ok(service, 'msync_pull', { access_token: tokenA, kinds: ['project'] });
  assert.equal(afterDelete.items.length, 0);
});

test('msync_push 拒绝密钥字段整批、超限与非法载荷', async () => {
  const { service, store } = createTestService();
  const token = await register(service, 'mobile-secret@example.com');
  const secret = await service.handle({
    action: 'msync_push', access_token: token,
    items: [
      item({ sync_id: 'ok-1' }),
      item({ sync_id: 'bad-1', payload: JSON.stringify({ name: 'x', access_token: 'leak' }) })
    ]
  }, {});
  assert.equal(secret.ok, false);
  assert.equal(secret.error.code, 'MSYNC_SECRET_FIELD');
  assert.equal(store.msyncs.size, 0);

  const nested = await service.handle({
    action: 'msync_push', access_token: token,
    items: [item({ kind: 'conversation', payload: JSON.stringify({ title: 'x', messages: [{ role: 'user', content: 'hi', api_key: 'k' }] }) })]
  }, {});
  assert.equal(nested.ok, false);
  assert.equal(nested.error.code, 'MSYNC_SECRET_FIELD');

  const tooMany = await service.handle({
    action: 'msync_push', access_token: token,
    items: Array.from({ length: 101 }, (_, i) => item({ sync_id: 's' + i }))
  }, {});
  assert.equal(tooMany.ok, false);
  assert.equal(tooMany.error.code, 'MSYNC_BATCH_INVALID');

  const tooLarge = await service.handle({
    action: 'msync_push', access_token: token,
    items: [item({ payload: JSON.stringify({ name: 'x'.repeat(128 * 1024) }) })]
  }, {});
  assert.equal(tooLarge.ok, false);
  assert.equal(tooLarge.error.code, 'MSYNC_PAYLOAD_TOO_LARGE');

  const badJson = await service.handle({
    action: 'msync_push', access_token: token, items: [item({ payload: 'not-json' })]
  }, {});
  assert.equal(badJson.ok, false);
  assert.equal(badJson.error.code, 'MSYNC_PAYLOAD_INVALID');

  const badKind = await service.handle({
    action: 'msync_push', access_token: token, items: [item({ kind: 'unknown' })]
  }, {});
  assert.equal(badKind.ok, false);
  assert.equal(badKind.error.code, 'MSYNC_KIND_INVALID');

  const unauth = await service.handle({ action: 'msync_pull' }, {});
  assert.equal(unauth.ok, false);
  assert.equal(unauth.error.code, 'INVALID_TOKEN');
});

test('mtask 创建/列表/原子认领/回传与用户隔离', async () => {
  const { service } = createTestService();
  const tokenA = await register(service, 'task-a@example.com');
  const tokenB = await register(service, 'task-b@example.com');
  const created = await ok(service, 'mtask_create', {
    access_token: tokenA, title: '示例任务', content: '帮我整理会议纪要', project_sync_id: 'p1'
  });
  assert.equal(created.task.status, 'pending');
  assert.ok(created.task.task_id.length >= 16);
  const taskId = created.task.task_id;

  const invalidTitle = await service.handle({ action: 'mtask_create', access_token: tokenA, title: '', content: 'x' }, {});
  assert.equal(invalidTitle.ok, false);
  assert.equal(invalidTitle.error.code, 'MTASK_TITLE_INVALID');
  const tooLong = await service.handle({ action: 'mtask_create', access_token: tokenA, title: 't', content: 'x'.repeat(8001) }, {});
  assert.equal(tooLong.ok, false);
  assert.equal(tooLong.error.code, 'MTASK_CONTENT_TOO_LARGE');

  const listed = await ok(service, 'mtask_list', { access_token: tokenA });
  assert.equal(listed.items.length, 1);
  assert.equal(listed.items[0].status, 'pending');
  const otherList = await ok(service, 'mtask_list', { access_token: tokenB });
  assert.equal(otherList.items.length, 0);

  const firstPoll = await ok(service, 'mtask_poll', { access_token: tokenA, device: '办公室电脑' });
  assert.equal(firstPoll.items.length, 1);
  assert.equal(firstPoll.items[0].status, 'claimed');
  assert.equal(firstPoll.items[0].device, '办公室电脑');
  assert.ok(firstPoll.items[0].claimed_at_ms > 0);
  const secondPoll = await ok(service, 'mtask_poll', { access_token: tokenA, device: '另一台电脑' });
  assert.equal(secondPoll.items.length, 0);

  const otherUpdate = await service.handle({
    action: 'mtask_update', access_token: tokenB, task_id: taskId, status: 'done', result: '越权'
  }, {});
  assert.equal(otherUpdate.ok, false);
  assert.equal(otherUpdate.error.code, 'MTASK_NOT_FOUND');

  await ok(service, 'mtask_update', { access_token: tokenA, task_id: taskId, status: 'running', result: '' });
  const running = await ok(service, 'mtask_list', { access_token: tokenA });
  assert.equal(running.items[0].status, 'running');

  const longResult = '结果'.repeat(1000);
  const done = await ok(service, 'mtask_update', { access_token: tokenA, task_id: taskId, status: 'done', result: longResult });
  assert.equal(done.task.status, 'done');
  const finalList = await ok(service, 'mtask_list', { access_token: tokenA });
  assert.equal(finalList.items[0].status, 'done');
  assert.equal(finalList.items[0].result.length, 2000);

  const tooLarge = await service.handle({
    action: 'mtask_update', access_token: tokenA, task_id: taskId, status: 'done', result: 'x'.repeat(16001)
  }, {});
  assert.equal(tooLarge.ok, false);
  assert.equal(tooLarge.error.code, 'MTASK_RESULT_TOO_LARGE');

  const badStatus = await service.handle({
    action: 'mtask_update', access_token: tokenA, task_id: taskId, status: 'unknown', result: ''
  }, {});
  assert.equal(badStatus.ok, false);
  assert.equal(badStatus.error.code, 'MTASK_STATUS_INVALID');
});

test('wechat_login 按 openid 找/建用户并返回会话，假 code 明确报错', async () => {
  const { service, store } = createTestService();
  const session = await ok(service, 'wechat_login', { login_code: 'wx-login-1' });
  assert.ok(session.access_token.length >= 32);
  assert.equal(session.user.wechat_bound, true);
  assert.equal(session.user.nickname, '微信用户in-1');
  assert.equal(Array.from(store.users.values()).length, 1);
  const again = await ok(service, 'wechat_login', { login_code: 'wx-login-1' });
  assert.equal(again.user.id, session.user.id);
  assert.equal(Array.from(store.users.values()).length, 1);
  const bad = await service.handle({ action: 'wechat_login', login_code: 'invalid-code' }, {});
  assert.equal(bad.ok, false);
  assert.equal(bad.error.code, 'WECHAT_LOGIN_FAILED');
  assert.match(bad.error.message, /微信登录校验失败/);
  const missing = await service.handle({ action: 'wechat_login' }, {});
  assert.equal(missing.ok, false);
  assert.equal(missing.error.code, 'WECHAT_LOGIN_FAILED');
  const passwordUser = await ok(service, 'register', { account: 'nobind@example.com', password: 'Passw0rd!23' });
  assert.equal(passwordUser.user.wechat_bound, false);
});

